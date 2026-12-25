//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
)

func requireCC(t *testing.T) string {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatalf("cc unavailable with AMBI_REQUIRE_VULKAN=1: %v", err)
		}
		t.Skip("cc unavailable; set AMBI_REQUIRE_VULKAN=1 to require")
	}
	return cc
}

func TestVulkanABICall10ArgsAndViewport(t *testing.T) {
	cc := requireCC(t)
	soPath := filepath.Join(t.TempDir(), "vulkan_abi_call.so")
	if out, err := exec.CommandContext(t.Context(), cc, "-shared", "-fPIC", "-Wall", "-Wextra", "-Werror", "-o", soPath, "testdata/vulkan_abi_call.c").CombinedOutput(); err != nil {
		t.Fatalf("compile vulkan_abi_call.c: %v: %s", err, out)
	}
	lib, err := purego.Dlopen(soPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = purego.Dlclose(lib) }()

	markerSym := func(name string) uintptr {
		t.Helper()
		sym, err := purego.Dlsym(lib, name)
		if err != nil {
			t.Fatalf("dlsym %s: %v", name, err)
		}
		addr, _, _ := purego.SyscallN(sym)
		return addr
	}

	cmd := markerSym("abi_test_marker_cmd")
	dev := markerSym("abi_test_marker_dev")
	mem := markerSym("abi_test_marker_mem")
	buf := markerSym("abi_test_marker_buf")
	img := markerSym("abi_test_marker_img")

	t.Run("cmd_pipeline_barrier_10_args", func(t *testing.T) {
		symBarrier, err := purego.Dlsym(lib, "abi_test_cmd_pipeline_barrier")
		if err != nil {
			t.Fatal(err)
		}
		symOK, err := purego.Dlsym(lib, "abi_test_last_barrier_ok")
		if err != nil {
			t.Fatal(err)
		}
		_, _, _ = purego.SyscallN(
			symBarrier,
			cmd,
			0x11223344,
			0x55667788,
			0x99aabbcc,
			0x01020304,
			mem,
			0x05060708,
			buf,
			0x090a0b0c,
			img,
		)
		ok, _, _ := purego.SyscallN(symOK)
		if uint32(ok) != 1 {
			t.Fatal("10-arg vkCmdPipelineBarrier ABI check failed")
		}
	})

	t.Run("non_dispatchable_u64_handle", func(t *testing.T) {
		s, err := newVKABIScratch(64)
		if err != nil {
			t.Fatal(err)
		}
		defer s.free()
		outPtr, outAddr, err := allocStruct[uint64](s)
		if err != nil {
			t.Fatal(err)
		}
		symFn, err := purego.Dlsym(lib, "abi_test_non_dispatchable_u64")
		if err != nil {
			t.Fatal(err)
		}
		const (
			handle uint64 = 0xfedcba9876543210
			offset uint64 = 0x0123456789abcdef
			size   uint64 = 0xa5a55a5a0f0ff0f0
		)
		ok, _, _ := purego.SyscallN(symFn, dev, uintptr(handle), uintptr(offset), uintptr(size), outAddr)
		if uint32(ok) != 1 || *outPtr != (handle^offset^size) {
			t.Fatalf("u64 handle check failed: ok=%d out=%#x", uint32(ok), *outPtr)
		}
	})

	t.Run("viewport_negative_height_bits", func(t *testing.T) {
		s, err := newVKABIScratch(128)
		if err != nil {
			t.Fatal(err)
		}
		defer s.free()
		vp, vpAddr, err := allocStruct[vkViewport](s)
		if err != nil {
			t.Fatal(err)
		}
		*vp = vkViewport{x: 1.5, y: 720.0, width: 1280.0, height: -720.0, minDepth: 0.0, maxDepth: 1.0}
		outBits, outAddr, err := allocSlice[uint32](s, 6)
		if err != nil {
			t.Fatal(err)
		}
		symFn, err := purego.Dlsym(lib, "abi_test_viewport_neg_height")
		if err != nil {
			t.Fatal(err)
		}
		ok, _, _ := purego.SyscallN(symFn, vpAddr, outAddr)
		if uint32(ok) != 1 {
			t.Fatal("viewport ABI call failed")
		}
		want := [6]uint32{
			math.Float32bits(1.5),
			math.Float32bits(720.0),
			math.Float32bits(1280.0),
			math.Float32bits(-720.0),
			math.Float32bits(0.0),
			math.Float32bits(1.0),
		}
		for i, w := range want {
			if outBits[i] != w {
				t.Errorf("viewport field[%d] bits = %#x, want %#x", i, outBits[i], w)
			}
		}
	})
}

type cStructLayout struct {
	name  uintptr
	size  uintptr
	align uintptr
}

type cFieldOffset struct {
	structName uintptr
	fieldName  uintptr
	offset     uintptr
}

type cConstant struct {
	name  uintptr
	value int64
}

type goStructLayout struct {
	size  uintptr
	align uintptr
}

func TestVulkanABILayoutAgainstHeader(t *testing.T) {
	cc := requireCC(t)

	// Separate header existence probing from fixture compilation so a syntax
	// error in testdata/vulkan_abi_layout.c is never misreported as a missing header.
	probe := exec.CommandContext(t.Context(), cc, "-E", "-x", "c", "-")
	probe.Stdin = bytes.NewBufferString("#include <vulkan/vulkan.h>\n")
	if out, err := probe.CombinedOutput(); err != nil {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatalf("vulkan/vulkan.h unavailable with AMBI_REQUIRE_VULKAN=1: %v: %s", err, out)
		}
		t.Skipf("vulkan/vulkan.h not installed; set AMBI_REQUIRE_VULKAN=1 to require")
	}

	soPath := filepath.Join(t.TempDir(), "vulkan_abi_layout.so")
	if out, err := exec.CommandContext(t.Context(), cc, "-shared", "-fPIC", "-Wall", "-Wextra", "-Werror", "-o", soPath, "testdata/vulkan_abi_layout.c").CombinedOutput(); err != nil {
		t.Fatalf("compile vulkan_abi_layout.c: %v: %s", err, out)
	}
	lib, err := purego.Dlopen(soPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = purego.Dlclose(lib) }()

	callUptr := func(name string) uintptr {
		t.Helper()
		sym, err := purego.Dlsym(lib, name)
		if err != nil {
			t.Fatalf("dlsym %s: %v", name, err)
		}
		v, _, _ := purego.SyscallN(sym)
		return v
	}

	goLayouts, goOffsets, goConsts := expectedVulkanABITables()

	layoutCount := int(callUptr("abi_layout_count"))
	layouts := unsafe.Slice((*cStructLayout)(addrToUnsafePtr(callUptr("abi_layout_entries"))), layoutCount)
	if layoutCount != len(goLayouts) {
		t.Fatalf("layout count = %d, want %d", layoutCount, len(goLayouts))
	}
	for _, entry := range layouts {
		name := readCStringBounded(entry.name, 128)
		want, ok := goLayouts[name]
		if !ok {
			t.Errorf("missing Go layout expectation for %s", name)
			continue
		}
		if entry.size != want.size || entry.align != want.align {
			t.Errorf("%s: C(size=%d, align=%d) != Go(size=%d, align=%d)", name, entry.size, entry.align, want.size, want.align)
		}
	}

	offsetCount := int(callUptr("abi_offset_count"))
	offsets := unsafe.Slice((*cFieldOffset)(addrToUnsafePtr(callUptr("abi_offset_entries"))), offsetCount)
	if offsetCount != len(goOffsets) {
		t.Fatalf("offset count = %d, want %d", offsetCount, len(goOffsets))
	}
	for _, entry := range offsets {
		key := readCStringBounded(entry.structName, 128) + "." + readCStringBounded(entry.fieldName, 128)
		want, ok := goOffsets[key]
		if !ok {
			t.Errorf("missing Go offset expectation for %s", key)
			continue
		}
		if entry.offset != want {
			t.Errorf("%s: C offset=%d != Go offset=%d", key, entry.offset, want)
		}
	}

	constCount := int(callUptr("abi_constant_count"))
	consts := unsafe.Slice((*cConstant)(addrToUnsafePtr(callUptr("abi_constant_entries"))), constCount)
	if constCount != len(goConsts) {
		t.Fatalf("constant count = %d, want %d", constCount, len(goConsts))
	}
	for _, entry := range consts {
		name := readCStringBounded(entry.name, 128)
		want, ok := goConsts[name]
		if !ok {
			t.Errorf("missing Go constant expectation for %s", name)
			continue
		}
		if entry.value != want {
			t.Errorf("%s: C value=%d != Go value=%d", name, entry.value, want)
		}
	}
}

func expectedVulkanABITables() (map[string]goStructLayout, map[string]uintptr, map[string]int64) {
	layouts := map[string]goStructLayout{
		"VkExtent3D":                                     {unsafe.Sizeof(vkExtent3D{}), unsafe.Alignof(vkExtent3D{})},
		"VkApplicationInfo":                              {unsafe.Sizeof(vkApplicationInfo{}), unsafe.Alignof(vkApplicationInfo{})},
		"VkInstanceCreateInfo":                           {unsafe.Sizeof(vkInstanceCreateInfo{}), unsafe.Alignof(vkInstanceCreateInfo{})},
		"VkLayerProperties":                              {unsafe.Sizeof(vkLayerProperties{}), unsafe.Alignof(vkLayerProperties{})},
		"VkExtensionProperties":                          {unsafe.Sizeof(vkExtensionProperties{}), unsafe.Alignof(vkExtensionProperties{})},
		"VkDebugUtilsMessengerCreateInfoEXT":             {unsafe.Sizeof(vkDebugUtilsMessengerCreateInfoEXT{}), unsafe.Alignof(vkDebugUtilsMessengerCreateInfoEXT{})},
		"VkDebugUtilsMessengerCallbackDataEXT":           {unsafe.Sizeof(vkDebugUtilsMessengerCallbackDataEXT{}), unsafe.Alignof(vkDebugUtilsMessengerCallbackDataEXT{})},
		"VkPhysicalDeviceLimits":                         {unsafe.Sizeof(vkPhysicalDeviceLimits{}), unsafe.Alignof(vkPhysicalDeviceLimits{})},
		"VkPhysicalDeviceSparseProperties":               {unsafe.Sizeof(vkPhysicalDeviceSparseProperties{}), unsafe.Alignof(vkPhysicalDeviceSparseProperties{})},
		"VkPhysicalDeviceProperties":                     {unsafe.Sizeof(vkPhysicalDeviceProperties{}), unsafe.Alignof(vkPhysicalDeviceProperties{})},
		"VkPhysicalDeviceProperties2":                    {unsafe.Sizeof(vkPhysicalDeviceProperties2{}), unsafe.Alignof(vkPhysicalDeviceProperties2{})},
		"VkConformanceVersion":                           {unsafe.Sizeof(vkConformanceVersion{}), unsafe.Alignof(vkConformanceVersion{})},
		"VkPhysicalDeviceDriverProperties":               {unsafe.Sizeof(vkPhysicalDeviceDriverProperties{}), unsafe.Alignof(vkPhysicalDeviceDriverProperties{})},
		"VkPhysicalDeviceIDProperties":                   {unsafe.Sizeof(vkPhysicalDeviceIDProperties{}), unsafe.Alignof(vkPhysicalDeviceIDProperties{})},
		"VkPhysicalDeviceFeatures":                       {unsafe.Sizeof(vkPhysicalDeviceFeatures{}), unsafe.Alignof(vkPhysicalDeviceFeatures{})},
		"VkPhysicalDeviceFeatures2":                      {unsafe.Sizeof(vkPhysicalDeviceFeatures2{}), unsafe.Alignof(vkPhysicalDeviceFeatures2{})},
		"VkPhysicalDeviceVulkan12Features":               {unsafe.Sizeof(vkPhysicalDeviceVulkan12Features{}), unsafe.Alignof(vkPhysicalDeviceVulkan12Features{})},
		"VkPhysicalDeviceSamplerYcbcrConversionFeatures": {unsafe.Sizeof(vkPhysicalDeviceSamplerYcbcrConversionFeatures{}), unsafe.Alignof(vkPhysicalDeviceSamplerYcbcrConversionFeatures{})},
		"VkQueueFamilyProperties":                        {unsafe.Sizeof(vkQueueFamilyProperties{}), unsafe.Alignof(vkQueueFamilyProperties{})},
		"VkMemoryType":                                   {unsafe.Sizeof(vkMemoryType{}), unsafe.Alignof(vkMemoryType{})},
		"VkMemoryHeap":                                   {unsafe.Sizeof(vkMemoryHeap{}), unsafe.Alignof(vkMemoryHeap{})},
		"VkPhysicalDeviceMemoryProperties":               {unsafe.Sizeof(vkPhysicalDeviceMemoryProperties{}), unsafe.Alignof(vkPhysicalDeviceMemoryProperties{})},
		"VkFormatProperties":                             {unsafe.Sizeof(vkFormatProperties{}), unsafe.Alignof(vkFormatProperties{})},
		"VkFormatProperties2":                            {unsafe.Sizeof(vkFormatProperties2{}), unsafe.Alignof(vkFormatProperties2{})},
		"VkDrmFormatModifierPropertiesEXT":               {unsafe.Sizeof(vkDrmFormatModifierPropertiesEXT{}), unsafe.Alignof(vkDrmFormatModifierPropertiesEXT{})},
		"VkDrmFormatModifierPropertiesListEXT":           {unsafe.Sizeof(vkDrmFormatModifierPropertiesListEXT{}), unsafe.Alignof(vkDrmFormatModifierPropertiesListEXT{})},
		"VkPhysicalDeviceImageFormatInfo2":               {unsafe.Sizeof(vkPhysicalDeviceImageFormatInfo2{}), unsafe.Alignof(vkPhysicalDeviceImageFormatInfo2{})},
		"VkImageFormatProperties":                        {unsafe.Sizeof(vkImageFormatProperties{}), unsafe.Alignof(vkImageFormatProperties{})},
		"VkImageFormatProperties2":                       {unsafe.Sizeof(vkImageFormatProperties2{}), unsafe.Alignof(vkImageFormatProperties2{})},
		"VkDeviceQueueCreateInfo":                        {unsafe.Sizeof(vkDeviceQueueCreateInfo{}), unsafe.Alignof(vkDeviceQueueCreateInfo{})},
		"VkDeviceCreateInfo":                             {unsafe.Sizeof(vkDeviceCreateInfo{}), unsafe.Alignof(vkDeviceCreateInfo{})},
		"VkCommandPoolCreateInfo":                        {unsafe.Sizeof(vkCommandPoolCreateInfo{}), unsafe.Alignof(vkCommandPoolCreateInfo{})},
		"VkCommandBufferAllocateInfo":                    {unsafe.Sizeof(vkCommandBufferAllocateInfo{}), unsafe.Alignof(vkCommandBufferAllocateInfo{})},
		"VkCommandBufferBeginInfo":                       {unsafe.Sizeof(vkCommandBufferBeginInfo{}), unsafe.Alignof(vkCommandBufferBeginInfo{})},
		"VkMemoryBarrier":                                {unsafe.Sizeof(vkMemoryBarrier{}), unsafe.Alignof(vkMemoryBarrier{})},
		"VkViewport":                                     {unsafe.Sizeof(vkViewport{}), unsafe.Alignof(vkViewport{})},
	}

	var (
		ext   vkExtent3D
		app   vkApplicationInfo
		ici   vkInstanceCreateInfo
		lp    vkLayerProperties
		ep    vkExtensionProperties
		dmci  vkDebugUtilsMessengerCreateInfoEXT
		dmcd  vkDebugUtilsMessengerCallbackDataEXT
		lim   vkPhysicalDeviceLimits
		sp    vkPhysicalDeviceSparseProperties
		pp    vkPhysicalDeviceProperties
		pp2   vkPhysicalDeviceProperties2
		cv    vkConformanceVersion
		dp    vkPhysicalDeviceDriverProperties
		idp   vkPhysicalDeviceIDProperties
		f2    vkPhysicalDeviceFeatures2
		vk12f vkPhysicalDeviceVulkan12Features
		ycbcr vkPhysicalDeviceSamplerYcbcrConversionFeatures
		qfp   vkQueueFamilyProperties
		mt    vkMemoryType
		mh    vkMemoryHeap
		mp    vkPhysicalDeviceMemoryProperties
		fp    vkFormatProperties
		fp2   vkFormatProperties2
		dmp   vkDrmFormatModifierPropertiesEXT
		dmpl  vkDrmFormatModifierPropertiesListEXT
		ifi2  vkPhysicalDeviceImageFormatInfo2
		ifp   vkImageFormatProperties
		ifp2  vkImageFormatProperties2
		dqci  vkDeviceQueueCreateInfo
		dci   vkDeviceCreateInfo
		cpci  vkCommandPoolCreateInfo
		cbai  vkCommandBufferAllocateInfo
		cbbi  vkCommandBufferBeginInfo
		mb    vkMemoryBarrier
		vp    vkViewport
	)

	offsets := map[string]uintptr{
		"VkExtent3D.width":  unsafe.Offsetof(ext.width),
		"VkExtent3D.height": unsafe.Offsetof(ext.height),
		"VkExtent3D.depth":  unsafe.Offsetof(ext.depth),

		"VkApplicationInfo.sType":              unsafe.Offsetof(app.sType),
		"VkApplicationInfo.pNext":              unsafe.Offsetof(app.pNext),
		"VkApplicationInfo.pApplicationName":   unsafe.Offsetof(app.pApplicationName),
		"VkApplicationInfo.applicationVersion": unsafe.Offsetof(app.applicationVersion),
		"VkApplicationInfo.pEngineName":        unsafe.Offsetof(app.pEngineName),
		"VkApplicationInfo.engineVersion":      unsafe.Offsetof(app.engineVersion),
		"VkApplicationInfo.apiVersion":         unsafe.Offsetof(app.apiVersion),

		"VkInstanceCreateInfo.sType":                   unsafe.Offsetof(ici.sType),
		"VkInstanceCreateInfo.pNext":                   unsafe.Offsetof(ici.pNext),
		"VkInstanceCreateInfo.flags":                   unsafe.Offsetof(ici.flags),
		"VkInstanceCreateInfo.pApplicationInfo":        unsafe.Offsetof(ici.pApplicationInfo),
		"VkInstanceCreateInfo.enabledLayerCount":       unsafe.Offsetof(ici.enabledLayerCount),
		"VkInstanceCreateInfo.ppEnabledLayerNames":     unsafe.Offsetof(ici.ppEnabledLayerNames),
		"VkInstanceCreateInfo.enabledExtensionCount":   unsafe.Offsetof(ici.enabledExtensionCount),
		"VkInstanceCreateInfo.ppEnabledExtensionNames": unsafe.Offsetof(ici.ppEnabledExtensionNames),

		"VkLayerProperties.layerName":             unsafe.Offsetof(lp.layerName),
		"VkLayerProperties.specVersion":           unsafe.Offsetof(lp.specVersion),
		"VkLayerProperties.implementationVersion": unsafe.Offsetof(lp.implementationVersion),
		"VkLayerProperties.description":           unsafe.Offsetof(lp.description),

		"VkExtensionProperties.extensionName": unsafe.Offsetof(ep.extensionName),
		"VkExtensionProperties.specVersion":   unsafe.Offsetof(ep.specVersion),

		"VkDebugUtilsMessengerCreateInfoEXT.sType":           unsafe.Offsetof(dmci.sType),
		"VkDebugUtilsMessengerCreateInfoEXT.pNext":           unsafe.Offsetof(dmci.pNext),
		"VkDebugUtilsMessengerCreateInfoEXT.flags":           unsafe.Offsetof(dmci.flags),
		"VkDebugUtilsMessengerCreateInfoEXT.messageSeverity": unsafe.Offsetof(dmci.messageSeverity),
		"VkDebugUtilsMessengerCreateInfoEXT.messageType":     unsafe.Offsetof(dmci.messageType),
		"VkDebugUtilsMessengerCreateInfoEXT.pfnUserCallback": unsafe.Offsetof(dmci.pfnUserCallback),
		"VkDebugUtilsMessengerCreateInfoEXT.pUserData":       unsafe.Offsetof(dmci.pUserData),

		"VkDebugUtilsMessengerCallbackDataEXT.sType":            unsafe.Offsetof(dmcd.sType),
		"VkDebugUtilsMessengerCallbackDataEXT.pNext":            unsafe.Offsetof(dmcd.pNext),
		"VkDebugUtilsMessengerCallbackDataEXT.flags":            unsafe.Offsetof(dmcd.flags),
		"VkDebugUtilsMessengerCallbackDataEXT.pMessageIdName":   unsafe.Offsetof(dmcd.pMessageIdName),
		"VkDebugUtilsMessengerCallbackDataEXT.messageIdNumber":  unsafe.Offsetof(dmcd.messageIdNumber),
		"VkDebugUtilsMessengerCallbackDataEXT.pMessage":         unsafe.Offsetof(dmcd.pMessage),
		"VkDebugUtilsMessengerCallbackDataEXT.queueLabelCount":  unsafe.Offsetof(dmcd.queueLabelCount),
		"VkDebugUtilsMessengerCallbackDataEXT.pQueueLabels":     unsafe.Offsetof(dmcd.pQueueLabels),
		"VkDebugUtilsMessengerCallbackDataEXT.cmdBufLabelCount": unsafe.Offsetof(dmcd.cmdBufLabelCount),
		"VkDebugUtilsMessengerCallbackDataEXT.pCmdBufLabels":    unsafe.Offsetof(dmcd.pCmdBufLabels),
		"VkDebugUtilsMessengerCallbackDataEXT.objectCount":      unsafe.Offsetof(dmcd.objectCount),
		"VkDebugUtilsMessengerCallbackDataEXT.pObjects":         unsafe.Offsetof(dmcd.pObjects),

		"VkPhysicalDeviceLimits.maxImageDimension1D":              unsafe.Offsetof(lim.maxImageDimension1D),
		"VkPhysicalDeviceLimits.maxImageDimension2D":              unsafe.Offsetof(lim.maxImageDimension2D),
		"VkPhysicalDeviceLimits.maxMemoryAllocationCount":         unsafe.Offsetof(lim.maxMemoryAllocationCount),
		"VkPhysicalDeviceLimits.bufferImageGranularity":           unsafe.Offsetof(lim.bufferImageGranularity),
		"VkPhysicalDeviceLimits.optimalBufferCopyOffsetAlignment": unsafe.Offsetof(lim.optimalBufferCopyOffsetAlignment),
		"VkPhysicalDeviceLimits.nonCoherentAtomSize":              unsafe.Offsetof(lim.nonCoherentAtomSize),

		"VkPhysicalDeviceSparseProperties.residencyStandard2DBlockShape":            unsafe.Offsetof(sp.residencyStandard2DBlockShape),
		"VkPhysicalDeviceSparseProperties.residencyStandard2DMultisampleBlockShape": unsafe.Offsetof(sp.residencyStandard2DMultisampleBlockSh),
		"VkPhysicalDeviceSparseProperties.residencyStandard3DBlockShape":            unsafe.Offsetof(sp.residencyStandard3DBlockShape),
		"VkPhysicalDeviceSparseProperties.residencyAlignedMipSize":                  unsafe.Offsetof(sp.residencyAlignedMipSize),
		"VkPhysicalDeviceSparseProperties.residencyNonResidentStrict":               unsafe.Offsetof(sp.residencyNonResidentStrict),

		"VkPhysicalDeviceProperties.apiVersion":        unsafe.Offsetof(pp.apiVersion),
		"VkPhysicalDeviceProperties.driverVersion":     unsafe.Offsetof(pp.driverVersion),
		"VkPhysicalDeviceProperties.vendorID":          unsafe.Offsetof(pp.vendorID),
		"VkPhysicalDeviceProperties.deviceID":          unsafe.Offsetof(pp.deviceID),
		"VkPhysicalDeviceProperties.deviceType":        unsafe.Offsetof(pp.deviceType),
		"VkPhysicalDeviceProperties.deviceName":        unsafe.Offsetof(pp.deviceName),
		"VkPhysicalDeviceProperties.pipelineCacheUUID": unsafe.Offsetof(pp.pipelineCacheUUID),
		"VkPhysicalDeviceProperties.limits":            unsafe.Offsetof(pp.limits),
		"VkPhysicalDeviceProperties.sparseProperties":  unsafe.Offsetof(pp.sparseProperties),

		"VkPhysicalDeviceProperties2.sType":      unsafe.Offsetof(pp2.sType),
		"VkPhysicalDeviceProperties2.pNext":      unsafe.Offsetof(pp2.pNext),
		"VkPhysicalDeviceProperties2.properties": unsafe.Offsetof(pp2.properties),

		"VkConformanceVersion.major":    unsafe.Offsetof(cv.major),
		"VkConformanceVersion.minor":    unsafe.Offsetof(cv.minor),
		"VkConformanceVersion.subminor": unsafe.Offsetof(cv.subminor),
		"VkConformanceVersion.patch":    unsafe.Offsetof(cv.patch),

		"VkPhysicalDeviceDriverProperties.sType":              unsafe.Offsetof(dp.sType),
		"VkPhysicalDeviceDriverProperties.pNext":              unsafe.Offsetof(dp.pNext),
		"VkPhysicalDeviceDriverProperties.driverID":           unsafe.Offsetof(dp.driverID),
		"VkPhysicalDeviceDriverProperties.driverName":         unsafe.Offsetof(dp.driverName),
		"VkPhysicalDeviceDriverProperties.driverInfo":         unsafe.Offsetof(dp.driverInfo),
		"VkPhysicalDeviceDriverProperties.conformanceVersion": unsafe.Offsetof(dp.conformanceVersion),

		"VkPhysicalDeviceIDProperties.sType":           unsafe.Offsetof(idp.sType),
		"VkPhysicalDeviceIDProperties.pNext":           unsafe.Offsetof(idp.pNext),
		"VkPhysicalDeviceIDProperties.deviceUUID":      unsafe.Offsetof(idp.deviceUUID),
		"VkPhysicalDeviceIDProperties.driverUUID":      unsafe.Offsetof(idp.driverUUID),
		"VkPhysicalDeviceIDProperties.deviceLUID":      unsafe.Offsetof(idp.deviceLUID),
		"VkPhysicalDeviceIDProperties.deviceNodeMask":  unsafe.Offsetof(idp.deviceNodeMask),
		"VkPhysicalDeviceIDProperties.deviceLUIDValid": unsafe.Offsetof(idp.deviceLUIDValid),

		"VkPhysicalDeviceFeatures2.sType":    unsafe.Offsetof(f2.sType),
		"VkPhysicalDeviceFeatures2.pNext":    unsafe.Offsetof(f2.pNext),
		"VkPhysicalDeviceFeatures2.features": unsafe.Offsetof(f2.features),

		"VkPhysicalDeviceVulkan12Features.sType":                                              unsafe.Offsetof(vk12f.sType),
		"VkPhysicalDeviceVulkan12Features.pNext":                                              unsafe.Offsetof(vk12f.pNext),
		"VkPhysicalDeviceVulkan12Features.samplerMirrorClampToEdge":                           unsafe.Offsetof(vk12f.samplerMirrorClampToEdge),
		"VkPhysicalDeviceVulkan12Features.drawIndirectCount":                                  unsafe.Offsetof(vk12f.drawIndirectCount),
		"VkPhysicalDeviceVulkan12Features.storageBuffer8BitAccess":                            unsafe.Offsetof(vk12f.storageBuffer8BitAccess),
		"VkPhysicalDeviceVulkan12Features.uniformAndStorageBuffer8BitAccess":                  unsafe.Offsetof(vk12f.uniformAndStorageBuffer8BitAccess),
		"VkPhysicalDeviceVulkan12Features.storagePushConstant8":                               unsafe.Offsetof(vk12f.storagePushConstant8),
		"VkPhysicalDeviceVulkan12Features.shaderBufferInt64Atomics":                           unsafe.Offsetof(vk12f.shaderBufferInt64Atomics),
		"VkPhysicalDeviceVulkan12Features.shaderSharedInt64Atomics":                           unsafe.Offsetof(vk12f.shaderSharedInt64Atomics),
		"VkPhysicalDeviceVulkan12Features.shaderFloat16":                                      unsafe.Offsetof(vk12f.shaderFloat16),
		"VkPhysicalDeviceVulkan12Features.shaderInt8":                                         unsafe.Offsetof(vk12f.shaderInt8),
		"VkPhysicalDeviceVulkan12Features.descriptorIndexing":                                 unsafe.Offsetof(vk12f.descriptorIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderInputAttachmentArrayDynamicIndexing":          unsafe.Offsetof(vk12f.shaderInputAttachmentArrayDynamicIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderUniformTexelBufferArrayDynamicIndexing":       unsafe.Offsetof(vk12f.shaderUniformTexelBufferArrayDynamicIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderStorageTexelBufferArrayDynamicIndexing":       unsafe.Offsetof(vk12f.shaderStorageTexelBufferArrayDynamicIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderUniformBufferArrayNonUniformIndexing":         unsafe.Offsetof(vk12f.shaderUniformBufferArrayNonUniformIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderSampledImageArrayNonUniformIndexing":          unsafe.Offsetof(vk12f.shaderSampledImageArrayNonUniformIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderStorageBufferArrayNonUniformIndexing":         unsafe.Offsetof(vk12f.shaderStorageBufferArrayNonUniformIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderStorageImageArrayNonUniformIndexing":          unsafe.Offsetof(vk12f.shaderStorageImageArrayNonUniformIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderInputAttachmentArrayNonUniformIndexing":       unsafe.Offsetof(vk12f.shaderInputAttachmentArrayNonUniformIndexing),
		"VkPhysicalDeviceVulkan12Features.shaderUniformTexelBufferArrayNonUniformIndexing":    unsafe.Offsetof(vk12f.shaderUniformTexelBufferArrayNonUniformIndexin),
		"VkPhysicalDeviceVulkan12Features.shaderStorageTexelBufferArrayNonUniformIndexing":    unsafe.Offsetof(vk12f.shaderStorageTexelBufferArrayNonUniformIndexin),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingUniformBufferUpdateAfterBind":      unsafe.Offsetof(vk12f.descriptorBindingUniformBufferUpdateAfterBind),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingSampledImageUpdateAfterBind":       unsafe.Offsetof(vk12f.descriptorBindingSampledImageUpdateAfterBind),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingStorageImageUpdateAfterBind":       unsafe.Offsetof(vk12f.descriptorBindingStorageImageUpdateAfterBind),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingStorageBufferUpdateAfterBind":      unsafe.Offsetof(vk12f.descriptorBindingStorageBufferUpdateAfterBind),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingUniformTexelBufferUpdateAfterBind": unsafe.Offsetof(vk12f.descriptorBindingUniformTexelBufferUpdateAfter),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingStorageTexelBufferUpdateAfterBind": unsafe.Offsetof(vk12f.descriptorBindingStorageTexelBufferUpdateAfter),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingUpdateUnusedWhilePending":          unsafe.Offsetof(vk12f.descriptorBindingUpdateUnusedWhilePending),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingPartiallyBound":                    unsafe.Offsetof(vk12f.descriptorBindingPartiallyBound),
		"VkPhysicalDeviceVulkan12Features.descriptorBindingVariableDescriptorCount":           unsafe.Offsetof(vk12f.descriptorBindingVariableDescriptorCount),
		"VkPhysicalDeviceVulkan12Features.runtimeDescriptorArray":                             unsafe.Offsetof(vk12f.runtimeDescriptorArray),
		"VkPhysicalDeviceVulkan12Features.samplerFilterMinmax":                                unsafe.Offsetof(vk12f.samplerFilterMinmax),
		"VkPhysicalDeviceVulkan12Features.scalarBlockLayout":                                  unsafe.Offsetof(vk12f.scalarBlockLayout),
		"VkPhysicalDeviceVulkan12Features.imagelessFramebuffer":                               unsafe.Offsetof(vk12f.imagelessFramebuffer),
		"VkPhysicalDeviceVulkan12Features.uniformBufferStandardLayout":                        unsafe.Offsetof(vk12f.uniformBufferStandardLayout),
		"VkPhysicalDeviceVulkan12Features.shaderSubgroupExtendedTypes":                        unsafe.Offsetof(vk12f.shaderSubgroupExtendedTypes),
		"VkPhysicalDeviceVulkan12Features.separateDepthStencilLayouts":                        unsafe.Offsetof(vk12f.separateDepthStencilLayouts),
		"VkPhysicalDeviceVulkan12Features.hostQueryReset":                                     unsafe.Offsetof(vk12f.hostQueryReset),
		"VkPhysicalDeviceVulkan12Features.timelineSemaphore":                                  unsafe.Offsetof(vk12f.timelineSemaphore),
		"VkPhysicalDeviceVulkan12Features.bufferDeviceAddress":                                unsafe.Offsetof(vk12f.bufferDeviceAddress),
		"VkPhysicalDeviceVulkan12Features.bufferDeviceAddressCaptureReplay":                   unsafe.Offsetof(vk12f.bufferDeviceAddressCaptureReplay),
		"VkPhysicalDeviceVulkan12Features.bufferDeviceAddressMultiDevice":                     unsafe.Offsetof(vk12f.bufferDeviceAddressMultiDevice),
		"VkPhysicalDeviceVulkan12Features.vulkanMemoryModel":                                  unsafe.Offsetof(vk12f.vulkanMemoryModel),
		"VkPhysicalDeviceVulkan12Features.vulkanMemoryModelDeviceScope":                       unsafe.Offsetof(vk12f.vulkanMemoryModelDeviceScope),
		"VkPhysicalDeviceVulkan12Features.vulkanMemoryModelAvailabilityVisibilityChains":      unsafe.Offsetof(vk12f.vulkanMemoryModelAvailabilityVisibilityChains),
		"VkPhysicalDeviceVulkan12Features.shaderOutputViewportIndex":                          unsafe.Offsetof(vk12f.shaderOutputViewportIndex),
		"VkPhysicalDeviceVulkan12Features.shaderOutputLayer":                                  unsafe.Offsetof(vk12f.shaderOutputLayer),
		"VkPhysicalDeviceVulkan12Features.subgroupBroadcastDynamicId":                         unsafe.Offsetof(vk12f.subgroupBroadcastDynamicId),

		"VkPhysicalDeviceSamplerYcbcrConversionFeatures.sType":                  unsafe.Offsetof(ycbcr.sType),
		"VkPhysicalDeviceSamplerYcbcrConversionFeatures.pNext":                  unsafe.Offsetof(ycbcr.pNext),
		"VkPhysicalDeviceSamplerYcbcrConversionFeatures.samplerYcbcrConversion": unsafe.Offsetof(ycbcr.samplerYcbcrConversion),

		"VkQueueFamilyProperties.queueFlags":                  unsafe.Offsetof(qfp.queueFlags),
		"VkQueueFamilyProperties.queueCount":                  unsafe.Offsetof(qfp.queueCount),
		"VkQueueFamilyProperties.timestampValidBits":          unsafe.Offsetof(qfp.timestampValidBits),
		"VkQueueFamilyProperties.minImageTransferGranularity": unsafe.Offsetof(qfp.minImageTransferGranularity),

		"VkMemoryType.propertyFlags": unsafe.Offsetof(mt.propertyFlags),
		"VkMemoryType.heapIndex":     unsafe.Offsetof(mt.heapIndex),

		"VkMemoryHeap.size":  unsafe.Offsetof(mh.size),
		"VkMemoryHeap.flags": unsafe.Offsetof(mh.flags),

		"VkPhysicalDeviceMemoryProperties.memoryTypeCount": unsafe.Offsetof(mp.memoryTypeCount),
		"VkPhysicalDeviceMemoryProperties.memoryTypes":     unsafe.Offsetof(mp.memoryTypes),
		"VkPhysicalDeviceMemoryProperties.memoryHeapCount": unsafe.Offsetof(mp.memoryHeapCount),
		"VkPhysicalDeviceMemoryProperties.memoryHeaps":     unsafe.Offsetof(mp.memoryHeaps),

		"VkFormatProperties.linearTilingFeatures":  unsafe.Offsetof(fp.linearTilingFeatures),
		"VkFormatProperties.optimalTilingFeatures": unsafe.Offsetof(fp.optimalTilingFeatures),
		"VkFormatProperties.bufferFeatures":        unsafe.Offsetof(fp.bufferFeatures),

		"VkFormatProperties2.sType":            unsafe.Offsetof(fp2.sType),
		"VkFormatProperties2.pNext":            unsafe.Offsetof(fp2.pNext),
		"VkFormatProperties2.formatProperties": unsafe.Offsetof(fp2.formatProperties),

		"VkDrmFormatModifierPropertiesEXT.drmFormatModifier":               unsafe.Offsetof(dmp.drmFormatModifier),
		"VkDrmFormatModifierPropertiesEXT.drmFormatModifierPlaneCount":     unsafe.Offsetof(dmp.drmFormatModifierPlaneCount),
		"VkDrmFormatModifierPropertiesEXT.drmFormatModifierTilingFeatures": unsafe.Offsetof(dmp.drmFormatModifierTilingFeatures),

		"VkDrmFormatModifierPropertiesListEXT.sType":                        unsafe.Offsetof(dmpl.sType),
		"VkDrmFormatModifierPropertiesListEXT.pNext":                        unsafe.Offsetof(dmpl.pNext),
		"VkDrmFormatModifierPropertiesListEXT.drmFormatModifierCount":       unsafe.Offsetof(dmpl.drmFormatModifierCount),
		"VkDrmFormatModifierPropertiesListEXT.pDrmFormatModifierProperties": unsafe.Offsetof(dmpl.pDrmFormatModifierProperties),

		"VkPhysicalDeviceImageFormatInfo2.sType":  unsafe.Offsetof(ifi2.sType),
		"VkPhysicalDeviceImageFormatInfo2.pNext":  unsafe.Offsetof(ifi2.pNext),
		"VkPhysicalDeviceImageFormatInfo2.format": unsafe.Offsetof(ifi2.format),
		"VkPhysicalDeviceImageFormatInfo2.type":   unsafe.Offsetof(ifi2.imageType),
		"VkPhysicalDeviceImageFormatInfo2.tiling": unsafe.Offsetof(ifi2.tiling),
		"VkPhysicalDeviceImageFormatInfo2.usage":  unsafe.Offsetof(ifi2.usage),
		"VkPhysicalDeviceImageFormatInfo2.flags":  unsafe.Offsetof(ifi2.flags),

		"VkImageFormatProperties.maxExtent":       unsafe.Offsetof(ifp.maxExtent),
		"VkImageFormatProperties.maxMipLevels":    unsafe.Offsetof(ifp.maxMipLevels),
		"VkImageFormatProperties.maxArrayLayers":  unsafe.Offsetof(ifp.maxArrayLayers),
		"VkImageFormatProperties.sampleCounts":    unsafe.Offsetof(ifp.sampleCounts),
		"VkImageFormatProperties.maxResourceSize": unsafe.Offsetof(ifp.maxResourceSize),

		"VkImageFormatProperties2.sType":                 unsafe.Offsetof(ifp2.sType),
		"VkImageFormatProperties2.pNext":                 unsafe.Offsetof(ifp2.pNext),
		"VkImageFormatProperties2.imageFormatProperties": unsafe.Offsetof(ifp2.imageFormatProperties),

		"VkDeviceQueueCreateInfo.sType":            unsafe.Offsetof(dqci.sType),
		"VkDeviceQueueCreateInfo.pNext":            unsafe.Offsetof(dqci.pNext),
		"VkDeviceQueueCreateInfo.flags":            unsafe.Offsetof(dqci.flags),
		"VkDeviceQueueCreateInfo.queueFamilyIndex": unsafe.Offsetof(dqci.queueFamilyIndex),
		"VkDeviceQueueCreateInfo.queueCount":       unsafe.Offsetof(dqci.queueCount),
		"VkDeviceQueueCreateInfo.pQueuePriorities": unsafe.Offsetof(dqci.pQueuePriorities),

		"VkDeviceCreateInfo.sType":                   unsafe.Offsetof(dci.sType),
		"VkDeviceCreateInfo.pNext":                   unsafe.Offsetof(dci.pNext),
		"VkDeviceCreateInfo.flags":                   unsafe.Offsetof(dci.flags),
		"VkDeviceCreateInfo.queueCreateInfoCount":    unsafe.Offsetof(dci.queueCreateInfoCount),
		"VkDeviceCreateInfo.pQueueCreateInfos":       unsafe.Offsetof(dci.pQueueCreateInfos),
		"VkDeviceCreateInfo.enabledLayerCount":       unsafe.Offsetof(dci.enabledLayerCount),
		"VkDeviceCreateInfo.ppEnabledLayerNames":     unsafe.Offsetof(dci.ppEnabledLayerNames),
		"VkDeviceCreateInfo.enabledExtensionCount":   unsafe.Offsetof(dci.enabledExtensionCount),
		"VkDeviceCreateInfo.ppEnabledExtensionNames": unsafe.Offsetof(dci.ppEnabledExtensionNames),
		"VkDeviceCreateInfo.pEnabledFeatures":        unsafe.Offsetof(dci.pEnabledFeatures),

		"VkCommandPoolCreateInfo.sType":            unsafe.Offsetof(cpci.sType),
		"VkCommandPoolCreateInfo.pNext":            unsafe.Offsetof(cpci.pNext),
		"VkCommandPoolCreateInfo.flags":            unsafe.Offsetof(cpci.flags),
		"VkCommandPoolCreateInfo.queueFamilyIndex": unsafe.Offsetof(cpci.queueFamilyIndex),

		"VkCommandBufferAllocateInfo.sType":              unsafe.Offsetof(cbai.sType),
		"VkCommandBufferAllocateInfo.pNext":              unsafe.Offsetof(cbai.pNext),
		"VkCommandBufferAllocateInfo.commandPool":        unsafe.Offsetof(cbai.commandPool),
		"VkCommandBufferAllocateInfo.level":              unsafe.Offsetof(cbai.level),
		"VkCommandBufferAllocateInfo.commandBufferCount": unsafe.Offsetof(cbai.commandBufferCount),

		"VkCommandBufferBeginInfo.sType":            unsafe.Offsetof(cbbi.sType),
		"VkCommandBufferBeginInfo.pNext":            unsafe.Offsetof(cbbi.pNext),
		"VkCommandBufferBeginInfo.flags":            unsafe.Offsetof(cbbi.flags),
		"VkCommandBufferBeginInfo.pInheritanceInfo": unsafe.Offsetof(cbbi.pInheritanceInfo),

		"VkMemoryBarrier.sType":         unsafe.Offsetof(mb.sType),
		"VkMemoryBarrier.pNext":         unsafe.Offsetof(mb.pNext),
		"VkMemoryBarrier.srcAccessMask": unsafe.Offsetof(mb.srcAccessMask),
		"VkMemoryBarrier.dstAccessMask": unsafe.Offsetof(mb.dstAccessMask),

		"VkViewport.x":        unsafe.Offsetof(vp.x),
		"VkViewport.y":        unsafe.Offsetof(vp.y),
		"VkViewport.width":    unsafe.Offsetof(vp.width),
		"VkViewport.height":   unsafe.Offsetof(vp.height),
		"VkViewport.minDepth": unsafe.Offsetof(vp.minDepth),
		"VkViewport.maxDepth": unsafe.Offsetof(vp.maxDepth),
	}

	consts := map[string]int64{
		"VK_API_VERSION_1_2":                                                  vkAPIVersion12,
		"VK_TRUE":                                                             vkTrue,
		"VK_SUCCESS":                                                          int64(vkSuccess),
		"VK_INCOMPLETE":                                                       int64(vkIncomplete),
		"VK_ERROR_INCOMPATIBLE_DRIVER":                                        int64(vkErrorIncompatibleDriver),
		"VK_ERROR_FORMAT_NOT_SUPPORTED":                                       int64(vkErrorFormatNotSupported),
		"VK_STRUCTURE_TYPE_APPLICATION_INFO":                                  int64(vkStructureTypeApplicationInfo),
		"VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO":                              int64(vkStructureTypeInstanceCreateInfo),
		"VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO":                          int64(vkStructureTypeDeviceQueueCreateInfo),
		"VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO":                                int64(vkStructureTypeDeviceCreateInfo),
		"VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO":                          int64(vkStructureTypeCommandPoolCreateInfo),
		"VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO":                      int64(vkStructureTypeCommandBufferAllocateInfo),
		"VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO":                         int64(vkStructureTypeCommandBufferBeginInfo),
		"VK_STRUCTURE_TYPE_MEMORY_BARRIER":                                    int64(vkStructureTypeMemoryBarrier),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_VULKAN_1_2_FEATURES":               int64(vkStructureTypePhysicalDeviceVulkan12Features),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_FEATURES_2":                        int64(vkStructureTypePhysicalDeviceFeatures2),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PROPERTIES_2":                      int64(vkStructureTypePhysicalDeviceProperties2),
		"VK_STRUCTURE_TYPE_FORMAT_PROPERTIES_2":                               int64(vkStructureTypeFormatProperties2),
		"VK_STRUCTURE_TYPE_IMAGE_FORMAT_PROPERTIES_2":                         int64(vkStructureTypeImageFormatProperties2),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_IMAGE_FORMAT_INFO_2":               int64(vkStructureTypePhysicalDeviceImageFormatInfo2),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_ID_PROPERTIES":                     int64(vkStructureTypePhysicalDeviceIDProperties),
		"VK_STRUCTURE_TYPE_DEBUG_UTILS_MESSENGER_CREATE_INFO_EXT":             int64(vkStructureTypeDebugUtilsMessengerCreateInfoEXT),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_SAMPLER_YCBCR_CONVERSION_FEATURES": int64(vkStructureTypePhysicalDeviceSamplerYcbcrConversionFeat),
		"VK_STRUCTURE_TYPE_DRM_FORMAT_MODIFIER_PROPERTIES_LIST_EXT":           int64(vkStructureTypeDrmFormatModifierPropertiesListEXT),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_DRIVER_PROPERTIES":                 int64(vkStructureTypePhysicalDeviceDriverProperties),
		"VK_FORMAT_R8G8_UNORM":                                                int64(vkFormatR8G8Unorm),
		"VK_FORMAT_R16G16B16A16_SFLOAT":                                       int64(vkFormatR16G16B16A16Sfloat),
		"VK_FORMAT_FEATURE_SAMPLED_IMAGE_BIT":                                 int64(vkFormatFeatureSampledImageBit),
		"VK_QUEUE_GRAPHICS_BIT":                                               int64(vkQueueGraphicsBit),
		"VK_IMAGE_TYPE_2D":                                                    int64(vkImageType2D),
		"VK_IMAGE_TILING_OPTIMAL":                                             int64(vkImageTilingOptimal),
		"VK_IMAGE_USAGE_SAMPLED_BIT":                                          int64(vkImageUsageSampledBit),
		"VK_COMMAND_BUFFER_LEVEL_PRIMARY":                                     int64(vkCommandBufferLevelPrimary),
		"VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT":                         int64(vkCommandBufferUsageOneTime),
		"VK_PIPELINE_STAGE_FRAGMENT_SHADER_BIT":                               int64(vkPipelineStageFragmentShaderBit),
		"VK_PIPELINE_STAGE_TRANSFER_BIT":                                      int64(vkPipelineStageTransferBit),
		"VK_ACCESS_SHADER_READ_BIT":                                           int64(vkAccessShaderReadBit),
		"VK_ACCESS_TRANSFER_WRITE_BIT":                                        int64(vkAccessTransferWriteBit),
		"VK_DEBUG_UTILS_MESSAGE_SEVERITY_WARNING_BIT_EXT":                     int64(vkDebugUtilsMessageSeverityWarningBitEXT),
		"VK_DEBUG_UTILS_MESSAGE_SEVERITY_ERROR_BIT_EXT":                       int64(vkDebugUtilsMessageSeverityErrorBitEXT),
		"VK_DEBUG_UTILS_MESSAGE_TYPE_GENERAL_BIT_EXT":                         int64(vkDebugUtilsMessageTypeGeneralBitEXT),
		"VK_DEBUG_UTILS_MESSAGE_TYPE_VALIDATION_BIT_EXT":                      int64(vkDebugUtilsMessageTypeValidationBitEXT),
		"VK_DEBUG_UTILS_MESSAGE_TYPE_PERFORMANCE_BIT_EXT":                     int64(vkDebugUtilsMessageTypePerformanceBitEXT),
	}

	return layouts, offsets, consts
}
