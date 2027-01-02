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

	t.Run("timeline_semaphore_5_pfns", func(t *testing.T) {
		sym := func(name string) uintptr {
			t.Helper()
			p, err := purego.Dlsym(lib, name)
			if err != nil {
				t.Fatalf("dlsym %s: %v", name, err)
			}
			return p
		}
		api := realVKDeviceAPI{
			procs: vkDeviceProcs{
				createSemaphore:          sym("abi_test_create_semaphore"),
				destroySemaphore:         sym("abi_test_destroy_semaphore"),
				waitSemaphores:           sym("abi_test_wait_semaphores"),
				signalSemaphore:          sym("abi_test_signal_semaphore"),
				getSemaphoreCounterValue: sym("abi_test_get_semaphore_counter_value"),
			},
		}
		s, err := newVKABIScratch(64)
		if err != nil {
			t.Fatal(err)
		}
		defer s.free()
		outSem, outSemAddr, err := allocStruct[uint64](s)
		if err != nil {
			t.Fatal(err)
		}
		outVal, outValAddr, err := allocStruct[uint64](s)
		if err != nil {
			t.Fatal(err)
		}
		if res := api.createSemaphore(dev, mem, outSemAddr); res != vkSuccess || *outSem != 0x1122334455667788 {
			t.Fatalf("createSemaphore = (%d, %#x)", res, *outSem)
		}
		if res := api.waitSemaphores(dev, buf, 0xfedcba9876543210); res != vkTimeout {
			t.Fatalf("waitSemaphores = %d, want %d", res, vkTimeout)
		}
		if res := api.signalSemaphore(dev, img); res != vkSuccess {
			t.Fatalf("signalSemaphore = %d", res)
		}
		if res := api.getSemaphoreCounterValue(dev, *outSem, outValAddr); res != vkSuccess || *outVal != 0xa5a55a5a0f0ff0f0 {
			t.Fatalf("getSemaphoreCounterValue = (%d, %#x)", res, *outVal)
		}
		api.destroySemaphore(dev, *outSem)

		mask, _, _ := purego.SyscallN(sym("abi_test_sem_probe_mask"))
		if uint32(mask) != 0x1f {
			t.Fatalf("semaphore ABI probe mask = %#x, want 0x1f", uint32(mask))
		}
	})

	t.Run("wsi_3_pfns_including_6arg_acquire", func(t *testing.T) {
		sym := func(name string) uintptr {
			t.Helper()
			p, err := purego.Dlsym(lib, name)
			if err != nil {
				t.Fatalf("dlsym %s: %v", name, err)
			}
			return p
		}
		instAPI := realVKInstanceAPI{
			procs: vkInstanceProcs{
				createXlibSurfaceKHR:                   sym("abi_test_create_xlib_surface_khr"),
				createWaylandSurfaceKHR:                sym("abi_test_create_wayland_surface_khr"),
				getPhysicalDeviceWaylandPresSupportKHR: sym("abi_test_get_physical_device_wayland_pres_support_khr"),
			},
		}
		devAPI := realVKDeviceAPI{
			procs: vkDeviceProcs{
				acquireNextImageKHR: sym("abi_test_acquire_next_image_khr"),
				queuePresentKHR:     sym("abi_test_queue_present_khr"),
			},
		}
		s, err := newVKABIScratch(64)
		if err != nil {
			t.Fatal(err)
		}
		defer s.free()
		outSurf, outSurfAddr, err := allocStruct[uint64](s)
		if err != nil {
			t.Fatal(err)
		}
		outIdx, outIdxAddr, err := allocStruct[uint32](s)
		if err != nil {
			t.Fatal(err)
		}
		if res := instAPI.createXlibSurfaceKHR(dev, mem, outSurfAddr); res != vkSuccess || *outSurf != 0x2233445566778899 {
			t.Fatalf("createXlibSurfaceKHR = (%d, %#x)", res, *outSurf)
		}
		if res := instAPI.createWaylandSurfaceKHR(dev, mem, outSurfAddr); res != vkSuccess || *outSurf != 0x33445566778899aa {
			t.Fatalf("createWaylandSurfaceKHR = (%d, %#x)", res, *outSurf)
		}
		if sup := instAPI.getPhysicalDeviceWaylandPresentationSupportKHR(dev, 0x05060708, img); sup != vkTrue {
			t.Fatalf("getPhysicalDeviceWaylandPresentationSupportKHR = %d, want %d", sup, vkTrue)
		}
		if res := devAPI.acquireNextImageKHR(dev, 0x0123456789abcdef, 0xfedcba9876543210, 0x1111222233334444, 0x5555666677778888, outIdxAddr); res != vkSuboptimalKHR || *outIdx != 2 {
			t.Fatalf("acquireNextImageKHR = (%d, %d), want (%d, 2)", res, *outIdx, vkSuboptimalKHR)
		}
		if res := devAPI.queuePresentKHR(cmd, buf); res != vkErrorOutOfDateKHR {
			t.Fatalf("queuePresentKHR = %d, want %d", res, vkErrorOutOfDateKHR)
		}
		mask, _, _ := purego.SyscallN(sym("abi_test_wsi_probe_mask"))
		if uint32(mask) != 0x1f {
			t.Fatalf("WSI ABI probe mask = %#x, want 0x1f", uint32(mask))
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
	seenLayouts := make(map[string]bool, layoutCount)
	for _, entry := range layouts {
		name := readCStringBounded(entry.name, 128)
		if seenLayouts[name] {
			t.Errorf("duplicate C layout entry for %s", name)
			continue
		}
		seenLayouts[name] = true
		want, ok := goLayouts[name]
		if !ok {
			t.Errorf("missing Go layout expectation for %s", name)
			continue
		}
		if entry.size != want.size || entry.align != want.align {
			t.Errorf("%s: C(size=%d, align=%d) != Go(size=%d, align=%d)", name, entry.size, entry.align, want.size, want.align)
		}
	}
	if len(seenLayouts) != len(goLayouts) {
		t.Errorf("covered Go layouts = %d, want %d", len(seenLayouts), len(goLayouts))
	}

	offsetCount := int(callUptr("abi_offset_count"))
	offsets := unsafe.Slice((*cFieldOffset)(addrToUnsafePtr(callUptr("abi_offset_entries"))), offsetCount)
	if offsetCount != len(goOffsets) {
		t.Fatalf("offset count = %d, want %d", offsetCount, len(goOffsets))
	}
	seenOffsets := make(map[string]bool, offsetCount)
	for _, entry := range offsets {
		key := readCStringBounded(entry.structName, 128) + "." + readCStringBounded(entry.fieldName, 128)
		if seenOffsets[key] {
			t.Errorf("duplicate C offset entry for %s", key)
			continue
		}
		seenOffsets[key] = true
		want, ok := goOffsets[key]
		if !ok {
			t.Errorf("missing Go offset expectation for %s", key)
			continue
		}
		if entry.offset != want {
			t.Errorf("%s: C offset=%d != Go offset=%d", key, entry.offset, want)
		}
	}
	if len(seenOffsets) != len(goOffsets) {
		t.Errorf("covered Go offsets = %d, want %d", len(seenOffsets), len(goOffsets))
	}

	constCount := int(callUptr("abi_constant_count"))
	consts := unsafe.Slice((*cConstant)(addrToUnsafePtr(callUptr("abi_constant_entries"))), constCount)
	if constCount != len(goConsts) {
		t.Fatalf("constant count = %d, want %d", constCount, len(goConsts))
	}
	seenConsts := make(map[string]bool, constCount)
	for _, entry := range consts {
		name := readCStringBounded(entry.name, 128)
		if seenConsts[name] {
			t.Errorf("duplicate C constant entry for %s", name)
			continue
		}
		seenConsts[name] = true
		want, ok := goConsts[name]
		if !ok {
			t.Errorf("missing Go constant expectation for %s", name)
			continue
		}
		if entry.value != want {
			t.Errorf("%s: C value=%d != Go value=%d", name, entry.value, want)
		}
	}
	if len(seenConsts) != len(goConsts) {
		t.Errorf("covered Go constants = %d, want %d", len(seenConsts), len(goConsts))
	}
}

func expectedVulkanABITables() (map[string]goStructLayout, map[string]uintptr, map[string]int64) {
	layouts := map[string]goStructLayout{
		"VkOffset2D":                                     {unsafe.Sizeof(vkOffset2D{}), unsafe.Alignof(vkOffset2D{})},
		"VkExtent2D":                                     {unsafe.Sizeof(vkExtent2D{}), unsafe.Alignof(vkExtent2D{})},
		"VkRect2D":                                       {unsafe.Sizeof(vkRect2D{}), unsafe.Alignof(vkRect2D{})},
		"VkOffset3D":                                     {unsafe.Sizeof(vkOffset3D{}), unsafe.Alignof(vkOffset3D{})},
		"VkExtent3D":                                     {unsafe.Sizeof(vkExtent3D{}), unsafe.Alignof(vkExtent3D{})},
		"VkComponentMapping":                             {unsafe.Sizeof(vkComponentMapping{}), unsafe.Alignof(vkComponentMapping{})},
		"VkImageSubresourceRange":                        {unsafe.Sizeof(vkImageSubresourceRange{}), unsafe.Alignof(vkImageSubresourceRange{})},
		"VkImageSubresourceLayers":                       {unsafe.Sizeof(vkImageSubresourceLayers{}), unsafe.Alignof(vkImageSubresourceLayers{})},
		"VkClearValue":                                   {unsafe.Sizeof(vkClearValue{}), unsafe.Alignof(vkClearValue{})},
		"VkApplicationInfo":                              {unsafe.Sizeof(vkApplicationInfo{}), unsafe.Alignof(vkApplicationInfo{})},
		"VkInstanceCreateInfo":                           {unsafe.Sizeof(vkInstanceCreateInfo{}), unsafe.Alignof(vkInstanceCreateInfo{})},
		"VkValidationFeaturesEXT":                        {unsafe.Sizeof(vkValidationFeaturesEXT{}), unsafe.Alignof(vkValidationFeaturesEXT{})},
		"VkLayerSettingEXT":                              {unsafe.Sizeof(vkLayerSettingEXT{}), unsafe.Alignof(vkLayerSettingEXT{})},
		"VkLayerSettingsCreateInfoEXT":                   {unsafe.Sizeof(vkLayerSettingsCreateInfoEXT{}), unsafe.Alignof(vkLayerSettingsCreateInfoEXT{})},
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
		"VkPhysicalDeviceMaintenance3Properties":         {unsafe.Sizeof(vkPhysicalDeviceMaintenance3Properties{}), unsafe.Alignof(vkPhysicalDeviceMaintenance3Properties{})},
		"VkPhysicalDeviceFeatures":                       {unsafe.Sizeof(vkPhysicalDeviceFeatures{}), unsafe.Alignof(vkPhysicalDeviceFeatures{})},
		"VkPhysicalDeviceFeatures2":                      {unsafe.Sizeof(vkPhysicalDeviceFeatures2{}), unsafe.Alignof(vkPhysicalDeviceFeatures2{})},
		"VkPhysicalDeviceVulkan12Features":               {unsafe.Sizeof(vkPhysicalDeviceVulkan12Features{}), unsafe.Alignof(vkPhysicalDeviceVulkan12Features{})},
		"VkPhysicalDeviceSamplerYcbcrConversionFeatures": {unsafe.Sizeof(vkPhysicalDeviceSamplerYcbcrConversionFeatures{}), unsafe.Alignof(vkPhysicalDeviceSamplerYcbcrConversionFeatures{})},
		"VkQueueFamilyProperties":                        {unsafe.Sizeof(vkQueueFamilyProperties{}), unsafe.Alignof(vkQueueFamilyProperties{})},
		"VkMemoryType":                                   {unsafe.Sizeof(vkMemoryType{}), unsafe.Alignof(vkMemoryType{})},
		"VkMemoryHeap":                                   {unsafe.Sizeof(vkMemoryHeap{}), unsafe.Alignof(vkMemoryHeap{})},
		"VkPhysicalDeviceMemoryProperties":               {unsafe.Sizeof(vkPhysicalDeviceMemoryProperties{}), unsafe.Alignof(vkPhysicalDeviceMemoryProperties{})},
		"VkMemoryAllocateInfo":                           {unsafe.Sizeof(vkMemoryAllocateInfo{}), unsafe.Alignof(vkMemoryAllocateInfo{})},
		"VkMemoryDedicatedAllocateInfo":                  {unsafe.Sizeof(vkMemoryDedicatedAllocateInfo{}), unsafe.Alignof(vkMemoryDedicatedAllocateInfo{})},
		"VkMemoryRequirements":                           {unsafe.Sizeof(vkMemoryRequirements{}), unsafe.Alignof(vkMemoryRequirements{})},
		"VkMemoryRequirements2":                          {unsafe.Sizeof(vkMemoryRequirements2{}), unsafe.Alignof(vkMemoryRequirements2{})},
		"VkMemoryDedicatedRequirements":                  {unsafe.Sizeof(vkMemoryDedicatedRequirements{}), unsafe.Alignof(vkMemoryDedicatedRequirements{})},
		"VkBufferMemoryRequirementsInfo2":                {unsafe.Sizeof(vkBufferMemoryRequirementsInfo2{}), unsafe.Alignof(vkBufferMemoryRequirementsInfo2{})},
		"VkImageMemoryRequirementsInfo2":                 {unsafe.Sizeof(vkImageMemoryRequirementsInfo2{}), unsafe.Alignof(vkImageMemoryRequirementsInfo2{})},
		"VkMappedMemoryRange":                            {unsafe.Sizeof(vkMappedMemoryRange{}), unsafe.Alignof(vkMappedMemoryRange{})},
		"VkBufferCreateInfo":                             {unsafe.Sizeof(vkBufferCreateInfo{}), unsafe.Alignof(vkBufferCreateInfo{})},
		"VkImageCreateInfo":                              {unsafe.Sizeof(vkImageCreateInfo{}), unsafe.Alignof(vkImageCreateInfo{})},
		"VkImageViewCreateInfo":                          {unsafe.Sizeof(vkImageViewCreateInfo{}), unsafe.Alignof(vkImageViewCreateInfo{})},
		"VkSamplerCreateInfo":                            {unsafe.Sizeof(vkSamplerCreateInfo{}), unsafe.Alignof(vkSamplerCreateInfo{})},
		"VkDescriptorPoolSize":                           {unsafe.Sizeof(vkDescriptorPoolSize{}), unsafe.Alignof(vkDescriptorPoolSize{})},
		"VkDescriptorPoolCreateInfo":                     {unsafe.Sizeof(vkDescriptorPoolCreateInfo{}), unsafe.Alignof(vkDescriptorPoolCreateInfo{})},
		"VkDescriptorSetAllocateInfo":                    {unsafe.Sizeof(vkDescriptorSetAllocateInfo{}), unsafe.Alignof(vkDescriptorSetAllocateInfo{})},
		"VkDescriptorImageInfo":                          {unsafe.Sizeof(vkDescriptorImageInfo{}), unsafe.Alignof(vkDescriptorImageInfo{})},
		"VkDescriptorBufferInfo":                         {unsafe.Sizeof(vkDescriptorBufferInfo{}), unsafe.Alignof(vkDescriptorBufferInfo{})},
		"VkWriteDescriptorSet":                           {unsafe.Sizeof(vkWriteDescriptorSet{}), unsafe.Alignof(vkWriteDescriptorSet{})},
		"VkFramebufferCreateInfo":                        {unsafe.Sizeof(vkFramebufferCreateInfo{}), unsafe.Alignof(vkFramebufferCreateInfo{})},
		"VkRenderPassBeginInfo":                          {unsafe.Sizeof(vkRenderPassBeginInfo{}), unsafe.Alignof(vkRenderPassBeginInfo{})},
		"VkFormatProperties":                             {unsafe.Sizeof(vkFormatProperties{}), unsafe.Alignof(vkFormatProperties{})},
		"VkFormatProperties2":                            {unsafe.Sizeof(vkFormatProperties2{}), unsafe.Alignof(vkFormatProperties2{})},
		"VkDrmFormatModifierPropertiesEXT":               {unsafe.Sizeof(vkDrmFormatModifierPropertiesEXT{}), unsafe.Alignof(vkDrmFormatModifierPropertiesEXT{})},
		"VkDrmFormatModifierPropertiesListEXT":           {unsafe.Sizeof(vkDrmFormatModifierPropertiesListEXT{}), unsafe.Alignof(vkDrmFormatModifierPropertiesListEXT{})},
		"VkPhysicalDeviceImageFormatInfo2":               {unsafe.Sizeof(vkPhysicalDeviceImageFormatInfo2{}), unsafe.Alignof(vkPhysicalDeviceImageFormatInfo2{})},
		"VkImageFormatProperties":                        {unsafe.Sizeof(vkImageFormatProperties{}), unsafe.Alignof(vkImageFormatProperties{})},
		"VkImageFormatProperties2":                       {unsafe.Sizeof(vkImageFormatProperties2{}), unsafe.Alignof(vkImageFormatProperties2{})},
		"VkDeviceQueueCreateInfo":                        {unsafe.Sizeof(vkDeviceQueueCreateInfo{}), unsafe.Alignof(vkDeviceQueueCreateInfo{})},
		"VkDeviceCreateInfo":                             {unsafe.Sizeof(vkDeviceCreateInfo{}), unsafe.Alignof(vkDeviceCreateInfo{})},
		"VkFenceCreateInfo":                              {unsafe.Sizeof(vkFenceCreateInfo{}), unsafe.Alignof(vkFenceCreateInfo{})},
		"VkSemaphoreCreateInfo":                          {unsafe.Sizeof(vkSemaphoreCreateInfo{}), unsafe.Alignof(vkSemaphoreCreateInfo{})},
		"VkSemaphoreTypeCreateInfo":                      {unsafe.Sizeof(vkSemaphoreTypeCreateInfo{}), unsafe.Alignof(vkSemaphoreTypeCreateInfo{})},
		"VkTimelineSemaphoreSubmitInfo":                  {unsafe.Sizeof(vkTimelineSemaphoreSubmitInfo{}), unsafe.Alignof(vkTimelineSemaphoreSubmitInfo{})},
		"VkSemaphoreWaitInfo":                            {unsafe.Sizeof(vkSemaphoreWaitInfo{}), unsafe.Alignof(vkSemaphoreWaitInfo{})},
		"VkSemaphoreSignalInfo":                          {unsafe.Sizeof(vkSemaphoreSignalInfo{}), unsafe.Alignof(vkSemaphoreSignalInfo{})},
		"VkSubmitInfo":                                   {unsafe.Sizeof(vkSubmitInfo{}), unsafe.Alignof(vkSubmitInfo{})},
		"VkCommandPoolCreateInfo":                        {unsafe.Sizeof(vkCommandPoolCreateInfo{}), unsafe.Alignof(vkCommandPoolCreateInfo{})},
		"VkCommandBufferAllocateInfo":                    {unsafe.Sizeof(vkCommandBufferAllocateInfo{}), unsafe.Alignof(vkCommandBufferAllocateInfo{})},
		"VkCommandBufferBeginInfo":                       {unsafe.Sizeof(vkCommandBufferBeginInfo{}), unsafe.Alignof(vkCommandBufferBeginInfo{})},
		"VkMemoryBarrier":                                {unsafe.Sizeof(vkMemoryBarrier{}), unsafe.Alignof(vkMemoryBarrier{})},
		"VkBufferMemoryBarrier":                          {unsafe.Sizeof(vkBufferMemoryBarrier{}), unsafe.Alignof(vkBufferMemoryBarrier{})},
		"VkImageMemoryBarrier":                           {unsafe.Sizeof(vkImageMemoryBarrier{}), unsafe.Alignof(vkImageMemoryBarrier{})},
		"VkBufferImageCopy":                              {unsafe.Sizeof(vkBufferImageCopy{}), unsafe.Alignof(vkBufferImageCopy{})},
		"VkImageCopy":                                    {unsafe.Sizeof(vkImageCopy{}), unsafe.Alignof(vkImageCopy{})},
		"VkViewport":                                     {unsafe.Sizeof(vkViewport{}), unsafe.Alignof(vkViewport{})},
		"VkXlibSurfaceCreateInfoKHR":                     {unsafe.Sizeof(vkXlibSurfaceCreateInfoKHR{}), unsafe.Alignof(vkXlibSurfaceCreateInfoKHR{})},
		"VkWaylandSurfaceCreateInfoKHR":                  {unsafe.Sizeof(vkWaylandSurfaceCreateInfoKHR{}), unsafe.Alignof(vkWaylandSurfaceCreateInfoKHR{})},
		"VkSurfaceCapabilitiesKHR":                       {unsafe.Sizeof(vkSurfaceCapabilitiesKHR{}), unsafe.Alignof(vkSurfaceCapabilitiesKHR{})},
		"VkSurfaceFormatKHR":                             {unsafe.Sizeof(vkSurfaceFormatKHR{}), unsafe.Alignof(vkSurfaceFormatKHR{})},
		"VkSwapchainCreateInfoKHR":                       {unsafe.Sizeof(vkSwapchainCreateInfoKHR{}), unsafe.Alignof(vkSwapchainCreateInfoKHR{})},
		"VkPresentInfoKHR":                               {unsafe.Sizeof(vkPresentInfoKHR{}), unsafe.Alignof(vkPresentInfoKHR{})},
	}

	var (
		off2  vkOffset2D
		ext2  vkExtent2D
		r2d   vkRect2D
		off3  vkOffset3D
		ext   vkExtent3D
		cm    vkComponentMapping
		isr   vkImageSubresourceRange
		isl   vkImageSubresourceLayers
		cvVal vkClearValue
		app   vkApplicationInfo
		ici   vkInstanceCreateInfo
		vf    vkValidationFeaturesEXT
		ls    vkLayerSettingEXT
		lsci  vkLayerSettingsCreateInfoEXT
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
		m3p   vkPhysicalDeviceMaintenance3Properties
		f2    vkPhysicalDeviceFeatures2
		vk12f vkPhysicalDeviceVulkan12Features
		ycbcr vkPhysicalDeviceSamplerYcbcrConversionFeatures
		qfp   vkQueueFamilyProperties
		mt    vkMemoryType
		mh    vkMemoryHeap
		mp    vkPhysicalDeviceMemoryProperties
		mai   vkMemoryAllocateInfo
		mdai  vkMemoryDedicatedAllocateInfo
		mr    vkMemoryRequirements
		mr2   vkMemoryRequirements2
		mdr   vkMemoryDedicatedRequirements
		bmri2 vkBufferMemoryRequirementsInfo2
		imri2 vkImageMemoryRequirementsInfo2
		mmr   vkMappedMemoryRange
		bci   vkBufferCreateInfo
		ici2  vkImageCreateInfo
		ivci  vkImageViewCreateInfo
		sci   vkSamplerCreateInfo
		dps   vkDescriptorPoolSize
		dpci  vkDescriptorPoolCreateInfo
		dsai  vkDescriptorSetAllocateInfo
		dii   vkDescriptorImageInfo
		dbi   vkDescriptorBufferInfo
		wds   vkWriteDescriptorSet
		fbci  vkFramebufferCreateInfo
		rpbi  vkRenderPassBeginInfo
		fp    vkFormatProperties
		fp2   vkFormatProperties2
		dmp   vkDrmFormatModifierPropertiesEXT
		dmpl  vkDrmFormatModifierPropertiesListEXT
		ifi2  vkPhysicalDeviceImageFormatInfo2
		ifp   vkImageFormatProperties
		ifp2  vkImageFormatProperties2
		dqci  vkDeviceQueueCreateInfo
		dci   vkDeviceCreateInfo
		fci   vkFenceCreateInfo
		sci2  vkSemaphoreCreateInfo
		stci  vkSemaphoreTypeCreateInfo
		tssi  vkTimelineSemaphoreSubmitInfo
		swi   vkSemaphoreWaitInfo
		ssi   vkSemaphoreSignalInfo
		si    vkSubmitInfo
		cpci  vkCommandPoolCreateInfo
		cbai  vkCommandBufferAllocateInfo
		cbbi  vkCommandBufferBeginInfo
		mb    vkMemoryBarrier
		bmb   vkBufferMemoryBarrier
		imb   vkImageMemoryBarrier
		bic   vkBufferImageCopy
		icpy  vkImageCopy
		vp    vkViewport
		xsci  vkXlibSurfaceCreateInfoKHR
		wssci vkWaylandSurfaceCreateInfoKHR
		scaps vkSurfaceCapabilitiesKHR
		sfmt  vkSurfaceFormatKHR
		swci  vkSwapchainCreateInfoKHR
		pi    vkPresentInfoKHR
	)

	offsets := map[string]uintptr{
		"VkOffset2D.x": unsafe.Offsetof(off2.x),
		"VkOffset2D.y": unsafe.Offsetof(off2.y),

		"VkExtent2D.width":  unsafe.Offsetof(ext2.width),
		"VkExtent2D.height": unsafe.Offsetof(ext2.height),

		"VkRect2D.offset": unsafe.Offsetof(r2d.offset),
		"VkRect2D.extent": unsafe.Offsetof(r2d.extent),

		"VkOffset3D.x": unsafe.Offsetof(off3.x),
		"VkOffset3D.y": unsafe.Offsetof(off3.y),
		"VkOffset3D.z": unsafe.Offsetof(off3.z),

		"VkExtent3D.width":  unsafe.Offsetof(ext.width),
		"VkExtent3D.height": unsafe.Offsetof(ext.height),
		"VkExtent3D.depth":  unsafe.Offsetof(ext.depth),

		"VkComponentMapping.r": unsafe.Offsetof(cm.r),
		"VkComponentMapping.g": unsafe.Offsetof(cm.g),
		"VkComponentMapping.b": unsafe.Offsetof(cm.b),
		"VkComponentMapping.a": unsafe.Offsetof(cm.a),

		"VkImageSubresourceRange.aspectMask":     unsafe.Offsetof(isr.aspectMask),
		"VkImageSubresourceRange.baseMipLevel":   unsafe.Offsetof(isr.baseMipLevel),
		"VkImageSubresourceRange.levelCount":     unsafe.Offsetof(isr.levelCount),
		"VkImageSubresourceRange.baseArrayLayer": unsafe.Offsetof(isr.baseArrayLayer),
		"VkImageSubresourceRange.layerCount":     unsafe.Offsetof(isr.layerCount),

		"VkImageSubresourceLayers.aspectMask":     unsafe.Offsetof(isl.aspectMask),
		"VkImageSubresourceLayers.mipLevel":       unsafe.Offsetof(isl.mipLevel),
		"VkImageSubresourceLayers.baseArrayLayer": unsafe.Offsetof(isl.baseArrayLayer),
		"VkImageSubresourceLayers.layerCount":     unsafe.Offsetof(isl.layerCount),

		"VkClearValue.color": unsafe.Offsetof(cvVal.color),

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

		"VkValidationFeaturesEXT.sType":                          unsafe.Offsetof(vf.sType),
		"VkValidationFeaturesEXT.pNext":                          unsafe.Offsetof(vf.pNext),
		"VkValidationFeaturesEXT.enabledValidationFeatureCount":  unsafe.Offsetof(vf.enabledValidationFeatureCount),
		"VkValidationFeaturesEXT.pEnabledValidationFeatures":     unsafe.Offsetof(vf.pEnabledValidationFeatures),
		"VkValidationFeaturesEXT.disabledValidationFeatureCount": unsafe.Offsetof(vf.disabledValidationFeatureCount),
		"VkValidationFeaturesEXT.pDisabledValidationFeatures":    unsafe.Offsetof(vf.pDisabledValidationFeatures),

		"VkLayerSettingEXT.pLayerName":   unsafe.Offsetof(ls.pLayerName),
		"VkLayerSettingEXT.pSettingName": unsafe.Offsetof(ls.pSetting),
		"VkLayerSettingEXT.type":         unsafe.Offsetof(ls.settingType),
		"VkLayerSettingEXT.valueCount":   unsafe.Offsetof(ls.valueCount),
		"VkLayerSettingEXT.pValues":      unsafe.Offsetof(ls.pValues),

		"VkLayerSettingsCreateInfoEXT.sType":        unsafe.Offsetof(lsci.sType),
		"VkLayerSettingsCreateInfoEXT.pNext":        unsafe.Offsetof(lsci.pNext),
		"VkLayerSettingsCreateInfoEXT.settingCount": unsafe.Offsetof(lsci.settingCount),
		"VkLayerSettingsCreateInfoEXT.pSettings":    unsafe.Offsetof(lsci.pSettings),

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

		"VkPhysicalDeviceLimits.maxImageDimension1D":                unsafe.Offsetof(lim.maxImageDimension1D),
		"VkPhysicalDeviceLimits.maxImageDimension2D":                unsafe.Offsetof(lim.maxImageDimension2D),
		"VkPhysicalDeviceLimits.maxUniformBufferRange":              unsafe.Offsetof(lim.maxUniformBufferRange),
		"VkPhysicalDeviceLimits.maxStorageBufferRange":              unsafe.Offsetof(lim.maxStorageBufferRange),
		"VkPhysicalDeviceLimits.maxMemoryAllocationCount":           unsafe.Offsetof(lim.maxMemoryAllocationCount),
		"VkPhysicalDeviceLimits.bufferImageGranularity":             unsafe.Offsetof(lim.bufferImageGranularity),
		"VkPhysicalDeviceLimits.maxVertexInputAttributes":           unsafe.Offsetof(lim.maxVertexInputAttributes),
		"VkPhysicalDeviceLimits.maxVertexInputAttributeOffset":      unsafe.Offsetof(lim.maxVertexInputAttributeOffset),
		"VkPhysicalDeviceLimits.maxVertexInputBindingStride":        unsafe.Offsetof(lim.maxVertexInputBindingStride),
		"VkPhysicalDeviceLimits.minUniformBufferOffsetAlignment":    unsafe.Offsetof(lim.minUniformBufferOffsetAlignment),
		"VkPhysicalDeviceLimits.minStorageBufferOffsetAlignment":    unsafe.Offsetof(lim.minStorageBufferOffsetAlignment),
		"VkPhysicalDeviceLimits.maxFramebufferWidth":                unsafe.Offsetof(lim.maxFramebufferWidth),
		"VkPhysicalDeviceLimits.maxFramebufferHeight":               unsafe.Offsetof(lim.maxFramebufferHeight),
		"VkPhysicalDeviceLimits.optimalBufferCopyOffsetAlignment":   unsafe.Offsetof(lim.optimalBufferCopyOffsetAlignment),
		"VkPhysicalDeviceLimits.optimalBufferCopyRowPitchAlignment": unsafe.Offsetof(lim.optimalBufferCopyRowPitchAlignment),
		"VkPhysicalDeviceLimits.nonCoherentAtomSize":                unsafe.Offsetof(lim.nonCoherentAtomSize),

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

		"VkPhysicalDeviceMaintenance3Properties.sType":                   unsafe.Offsetof(m3p.sType),
		"VkPhysicalDeviceMaintenance3Properties.pNext":                   unsafe.Offsetof(m3p.pNext),
		"VkPhysicalDeviceMaintenance3Properties.maxPerSetDescriptors":    unsafe.Offsetof(m3p.maxPerSetDescriptors),
		"VkPhysicalDeviceMaintenance3Properties.maxMemoryAllocationSize": unsafe.Offsetof(m3p.maxMemoryAllocationSize),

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

		"VkMemoryAllocateInfo.sType":           unsafe.Offsetof(mai.sType),
		"VkMemoryAllocateInfo.pNext":           unsafe.Offsetof(mai.pNext),
		"VkMemoryAllocateInfo.allocationSize":  unsafe.Offsetof(mai.allocationSize),
		"VkMemoryAllocateInfo.memoryTypeIndex": unsafe.Offsetof(mai.memoryTypeIndex),

		"VkMemoryDedicatedAllocateInfo.sType":  unsafe.Offsetof(mdai.sType),
		"VkMemoryDedicatedAllocateInfo.pNext":  unsafe.Offsetof(mdai.pNext),
		"VkMemoryDedicatedAllocateInfo.image":  unsafe.Offsetof(mdai.image),
		"VkMemoryDedicatedAllocateInfo.buffer": unsafe.Offsetof(mdai.buffer),

		"VkMemoryRequirements.size":           unsafe.Offsetof(mr.size),
		"VkMemoryRequirements.alignment":      unsafe.Offsetof(mr.alignment),
		"VkMemoryRequirements.memoryTypeBits": unsafe.Offsetof(mr.memoryTypeBits),

		"VkMemoryRequirements2.sType":              unsafe.Offsetof(mr2.sType),
		"VkMemoryRequirements2.pNext":              unsafe.Offsetof(mr2.pNext),
		"VkMemoryRequirements2.memoryRequirements": unsafe.Offsetof(mr2.memoryRequirements),

		"VkMemoryDedicatedRequirements.sType":                       unsafe.Offsetof(mdr.sType),
		"VkMemoryDedicatedRequirements.pNext":                       unsafe.Offsetof(mdr.pNext),
		"VkMemoryDedicatedRequirements.prefersDedicatedAllocation":  unsafe.Offsetof(mdr.prefersDedicatedAllocation),
		"VkMemoryDedicatedRequirements.requiresDedicatedAllocation": unsafe.Offsetof(mdr.requiresDedicatedAllocation),

		"VkBufferMemoryRequirementsInfo2.sType":  unsafe.Offsetof(bmri2.sType),
		"VkBufferMemoryRequirementsInfo2.pNext":  unsafe.Offsetof(bmri2.pNext),
		"VkBufferMemoryRequirementsInfo2.buffer": unsafe.Offsetof(bmri2.buffer),

		"VkImageMemoryRequirementsInfo2.sType": unsafe.Offsetof(imri2.sType),
		"VkImageMemoryRequirementsInfo2.pNext": unsafe.Offsetof(imri2.pNext),
		"VkImageMemoryRequirementsInfo2.image": unsafe.Offsetof(imri2.image),

		"VkMappedMemoryRange.sType":  unsafe.Offsetof(mmr.sType),
		"VkMappedMemoryRange.pNext":  unsafe.Offsetof(mmr.pNext),
		"VkMappedMemoryRange.memory": unsafe.Offsetof(mmr.memory),
		"VkMappedMemoryRange.offset": unsafe.Offsetof(mmr.offset),
		"VkMappedMemoryRange.size":   unsafe.Offsetof(mmr.size),

		"VkBufferCreateInfo.sType":                 unsafe.Offsetof(bci.sType),
		"VkBufferCreateInfo.pNext":                 unsafe.Offsetof(bci.pNext),
		"VkBufferCreateInfo.flags":                 unsafe.Offsetof(bci.flags),
		"VkBufferCreateInfo.size":                  unsafe.Offsetof(bci.size),
		"VkBufferCreateInfo.usage":                 unsafe.Offsetof(bci.usage),
		"VkBufferCreateInfo.sharingMode":           unsafe.Offsetof(bci.sharingMode),
		"VkBufferCreateInfo.queueFamilyIndexCount": unsafe.Offsetof(bci.queueFamilyIndexCount),
		"VkBufferCreateInfo.pQueueFamilyIndices":   unsafe.Offsetof(bci.pQueueFamilyIndices),

		"VkImageCreateInfo.sType":                 unsafe.Offsetof(ici2.sType),
		"VkImageCreateInfo.pNext":                 unsafe.Offsetof(ici2.pNext),
		"VkImageCreateInfo.flags":                 unsafe.Offsetof(ici2.flags),
		"VkImageCreateInfo.imageType":             unsafe.Offsetof(ici2.imageType),
		"VkImageCreateInfo.format":                unsafe.Offsetof(ici2.format),
		"VkImageCreateInfo.extent":                unsafe.Offsetof(ici2.extent),
		"VkImageCreateInfo.mipLevels":             unsafe.Offsetof(ici2.mipLevels),
		"VkImageCreateInfo.arrayLayers":           unsafe.Offsetof(ici2.arrayLayers),
		"VkImageCreateInfo.samples":               unsafe.Offsetof(ici2.samples),
		"VkImageCreateInfo.tiling":                unsafe.Offsetof(ici2.tiling),
		"VkImageCreateInfo.usage":                 unsafe.Offsetof(ici2.usage),
		"VkImageCreateInfo.sharingMode":           unsafe.Offsetof(ici2.sharingMode),
		"VkImageCreateInfo.queueFamilyIndexCount": unsafe.Offsetof(ici2.queueFamilyIndexCount),
		"VkImageCreateInfo.pQueueFamilyIndices":   unsafe.Offsetof(ici2.pQueueFamilyIndices),
		"VkImageCreateInfo.initialLayout":         unsafe.Offsetof(ici2.initialLayout),

		"VkImageViewCreateInfo.sType":            unsafe.Offsetof(ivci.sType),
		"VkImageViewCreateInfo.pNext":            unsafe.Offsetof(ivci.pNext),
		"VkImageViewCreateInfo.flags":            unsafe.Offsetof(ivci.flags),
		"VkImageViewCreateInfo.image":            unsafe.Offsetof(ivci.image),
		"VkImageViewCreateInfo.viewType":         unsafe.Offsetof(ivci.viewType),
		"VkImageViewCreateInfo.format":           unsafe.Offsetof(ivci.format),
		"VkImageViewCreateInfo.components":       unsafe.Offsetof(ivci.components),
		"VkImageViewCreateInfo.subresourceRange": unsafe.Offsetof(ivci.subresourceRange),

		"VkSamplerCreateInfo.sType":                   unsafe.Offsetof(sci.sType),
		"VkSamplerCreateInfo.pNext":                   unsafe.Offsetof(sci.pNext),
		"VkSamplerCreateInfo.flags":                   unsafe.Offsetof(sci.flags),
		"VkSamplerCreateInfo.magFilter":               unsafe.Offsetof(sci.magFilter),
		"VkSamplerCreateInfo.minFilter":               unsafe.Offsetof(sci.minFilter),
		"VkSamplerCreateInfo.mipmapMode":              unsafe.Offsetof(sci.mipmapMode),
		"VkSamplerCreateInfo.addressModeU":            unsafe.Offsetof(sci.addressModeU),
		"VkSamplerCreateInfo.addressModeV":            unsafe.Offsetof(sci.addressModeV),
		"VkSamplerCreateInfo.addressModeW":            unsafe.Offsetof(sci.addressModeW),
		"VkSamplerCreateInfo.mipLodBias":              unsafe.Offsetof(sci.mipLodBias),
		"VkSamplerCreateInfo.anisotropyEnable":        unsafe.Offsetof(sci.anisotropyEnable),
		"VkSamplerCreateInfo.maxAnisotropy":           unsafe.Offsetof(sci.maxAnisotropy),
		"VkSamplerCreateInfo.compareEnable":           unsafe.Offsetof(sci.compareEnable),
		"VkSamplerCreateInfo.compareOp":               unsafe.Offsetof(sci.compareOp),
		"VkSamplerCreateInfo.minLod":                  unsafe.Offsetof(sci.minLod),
		"VkSamplerCreateInfo.maxLod":                  unsafe.Offsetof(sci.maxLod),
		"VkSamplerCreateInfo.borderColor":             unsafe.Offsetof(sci.borderColor),
		"VkSamplerCreateInfo.unnormalizedCoordinates": unsafe.Offsetof(sci.unnormalizedCoordinates),

		"VkDescriptorPoolSize.type":            unsafe.Offsetof(dps.descriptorType),
		"VkDescriptorPoolSize.descriptorCount": unsafe.Offsetof(dps.descriptorCount),

		"VkDescriptorPoolCreateInfo.sType":         unsafe.Offsetof(dpci.sType),
		"VkDescriptorPoolCreateInfo.pNext":         unsafe.Offsetof(dpci.pNext),
		"VkDescriptorPoolCreateInfo.flags":         unsafe.Offsetof(dpci.flags),
		"VkDescriptorPoolCreateInfo.maxSets":       unsafe.Offsetof(dpci.maxSets),
		"VkDescriptorPoolCreateInfo.poolSizeCount": unsafe.Offsetof(dpci.poolSizeCount),
		"VkDescriptorPoolCreateInfo.pPoolSizes":    unsafe.Offsetof(dpci.pPoolSizes),

		"VkDescriptorSetAllocateInfo.sType":              unsafe.Offsetof(dsai.sType),
		"VkDescriptorSetAllocateInfo.pNext":              unsafe.Offsetof(dsai.pNext),
		"VkDescriptorSetAllocateInfo.descriptorPool":     unsafe.Offsetof(dsai.descriptorPool),
		"VkDescriptorSetAllocateInfo.descriptorSetCount": unsafe.Offsetof(dsai.descriptorSetCount),
		"VkDescriptorSetAllocateInfo.pSetLayouts":        unsafe.Offsetof(dsai.pSetLayouts),

		"VkDescriptorImageInfo.sampler":     unsafe.Offsetof(dii.sampler),
		"VkDescriptorImageInfo.imageView":   unsafe.Offsetof(dii.imageView),
		"VkDescriptorImageInfo.imageLayout": unsafe.Offsetof(dii.imageLayout),

		"VkDescriptorBufferInfo.buffer": unsafe.Offsetof(dbi.buffer),
		"VkDescriptorBufferInfo.offset": unsafe.Offsetof(dbi.offset),
		"VkDescriptorBufferInfo.range":  unsafe.Offsetof(dbi.rng),

		"VkWriteDescriptorSet.sType":            unsafe.Offsetof(wds.sType),
		"VkWriteDescriptorSet.pNext":            unsafe.Offsetof(wds.pNext),
		"VkWriteDescriptorSet.dstSet":           unsafe.Offsetof(wds.dstSet),
		"VkWriteDescriptorSet.dstBinding":       unsafe.Offsetof(wds.dstBinding),
		"VkWriteDescriptorSet.dstArrayElement":  unsafe.Offsetof(wds.dstArrayElement),
		"VkWriteDescriptorSet.descriptorCount":  unsafe.Offsetof(wds.descriptorCount),
		"VkWriteDescriptorSet.descriptorType":   unsafe.Offsetof(wds.descriptorType),
		"VkWriteDescriptorSet.pImageInfo":       unsafe.Offsetof(wds.pImageInfo),
		"VkWriteDescriptorSet.pBufferInfo":      unsafe.Offsetof(wds.pBufferInfo),
		"VkWriteDescriptorSet.pTexelBufferView": unsafe.Offsetof(wds.pTexelBufferView),

		"VkFramebufferCreateInfo.sType":           unsafe.Offsetof(fbci.sType),
		"VkFramebufferCreateInfo.pNext":           unsafe.Offsetof(fbci.pNext),
		"VkFramebufferCreateInfo.flags":           unsafe.Offsetof(fbci.flags),
		"VkFramebufferCreateInfo.renderPass":      unsafe.Offsetof(fbci.renderPass),
		"VkFramebufferCreateInfo.attachmentCount": unsafe.Offsetof(fbci.attachmentCount),
		"VkFramebufferCreateInfo.pAttachments":    unsafe.Offsetof(fbci.pAttachments),
		"VkFramebufferCreateInfo.width":           unsafe.Offsetof(fbci.width),
		"VkFramebufferCreateInfo.height":          unsafe.Offsetof(fbci.height),
		"VkFramebufferCreateInfo.layers":          unsafe.Offsetof(fbci.layers),

		"VkRenderPassBeginInfo.sType":           unsafe.Offsetof(rpbi.sType),
		"VkRenderPassBeginInfo.pNext":           unsafe.Offsetof(rpbi.pNext),
		"VkRenderPassBeginInfo.renderPass":      unsafe.Offsetof(rpbi.renderPass),
		"VkRenderPassBeginInfo.framebuffer":     unsafe.Offsetof(rpbi.framebuffer),
		"VkRenderPassBeginInfo.renderArea":      unsafe.Offsetof(rpbi.renderArea),
		"VkRenderPassBeginInfo.clearValueCount": unsafe.Offsetof(rpbi.clearCount),
		"VkRenderPassBeginInfo.pClearValues":    unsafe.Offsetof(rpbi.pClearVals),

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

		"VkFenceCreateInfo.sType": unsafe.Offsetof(fci.sType),
		"VkFenceCreateInfo.pNext": unsafe.Offsetof(fci.pNext),
		"VkFenceCreateInfo.flags": unsafe.Offsetof(fci.flags),

		"VkSemaphoreCreateInfo.sType": unsafe.Offsetof(sci2.sType),
		"VkSemaphoreCreateInfo.pNext": unsafe.Offsetof(sci2.pNext),
		"VkSemaphoreCreateInfo.flags": unsafe.Offsetof(sci2.flags),

		"VkSemaphoreTypeCreateInfo.sType":         unsafe.Offsetof(stci.sType),
		"VkSemaphoreTypeCreateInfo.pNext":         unsafe.Offsetof(stci.pNext),
		"VkSemaphoreTypeCreateInfo.semaphoreType": unsafe.Offsetof(stci.semaphoreType),
		"VkSemaphoreTypeCreateInfo.initialValue":  unsafe.Offsetof(stci.initialValue),

		"VkTimelineSemaphoreSubmitInfo.sType":                     unsafe.Offsetof(tssi.sType),
		"VkTimelineSemaphoreSubmitInfo.pNext":                     unsafe.Offsetof(tssi.pNext),
		"VkTimelineSemaphoreSubmitInfo.waitSemaphoreValueCount":   unsafe.Offsetof(tssi.waitSemaphoreValueCount),
		"VkTimelineSemaphoreSubmitInfo.pWaitSemaphoreValues":      unsafe.Offsetof(tssi.pWaitSemaphoreValues),
		"VkTimelineSemaphoreSubmitInfo.signalSemaphoreValueCount": unsafe.Offsetof(tssi.signalSemaphoreValueCount),
		"VkTimelineSemaphoreSubmitInfo.pSignalSemaphoreValues":    unsafe.Offsetof(tssi.pSignalSemaphoreValues),

		"VkSemaphoreWaitInfo.sType":          unsafe.Offsetof(swi.sType),
		"VkSemaphoreWaitInfo.pNext":          unsafe.Offsetof(swi.pNext),
		"VkSemaphoreWaitInfo.flags":          unsafe.Offsetof(swi.flags),
		"VkSemaphoreWaitInfo.semaphoreCount": unsafe.Offsetof(swi.semaphoreCount),
		"VkSemaphoreWaitInfo.pSemaphores":    unsafe.Offsetof(swi.pSemaphores),
		"VkSemaphoreWaitInfo.pValues":        unsafe.Offsetof(swi.pValues),

		"VkSemaphoreSignalInfo.sType":     unsafe.Offsetof(ssi.sType),
		"VkSemaphoreSignalInfo.pNext":     unsafe.Offsetof(ssi.pNext),
		"VkSemaphoreSignalInfo.semaphore": unsafe.Offsetof(ssi.semaphore),
		"VkSemaphoreSignalInfo.value":     unsafe.Offsetof(ssi.value),

		"VkSubmitInfo.sType":                unsafe.Offsetof(si.sType),
		"VkSubmitInfo.pNext":                unsafe.Offsetof(si.pNext),
		"VkSubmitInfo.waitSemaphoreCount":   unsafe.Offsetof(si.waitSemaphoreCount),
		"VkSubmitInfo.pWaitSemaphores":      unsafe.Offsetof(si.pWaitSemaphores),
		"VkSubmitInfo.pWaitDstStageMask":    unsafe.Offsetof(si.pWaitDstStageMask),
		"VkSubmitInfo.commandBufferCount":   unsafe.Offsetof(si.commandBufferCount),
		"VkSubmitInfo.pCommandBuffers":      unsafe.Offsetof(si.pCommandBuffers),
		"VkSubmitInfo.signalSemaphoreCount": unsafe.Offsetof(si.signalSemaphoreCount),
		"VkSubmitInfo.pSignalSemaphores":    unsafe.Offsetof(si.pSignalSemaphores),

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

		"VkBufferMemoryBarrier.sType":               unsafe.Offsetof(bmb.sType),
		"VkBufferMemoryBarrier.pNext":               unsafe.Offsetof(bmb.pNext),
		"VkBufferMemoryBarrier.srcAccessMask":       unsafe.Offsetof(bmb.srcAccessMask),
		"VkBufferMemoryBarrier.dstAccessMask":       unsafe.Offsetof(bmb.dstAccessMask),
		"VkBufferMemoryBarrier.srcQueueFamilyIndex": unsafe.Offsetof(bmb.srcQueueFamilyIndex),
		"VkBufferMemoryBarrier.dstQueueFamilyIndex": unsafe.Offsetof(bmb.dstQueueFamilyIndex),
		"VkBufferMemoryBarrier.buffer":              unsafe.Offsetof(bmb.buffer),
		"VkBufferMemoryBarrier.offset":              unsafe.Offsetof(bmb.offset),
		"VkBufferMemoryBarrier.size":                unsafe.Offsetof(bmb.size),

		"VkImageMemoryBarrier.sType":               unsafe.Offsetof(imb.sType),
		"VkImageMemoryBarrier.pNext":               unsafe.Offsetof(imb.pNext),
		"VkImageMemoryBarrier.srcAccessMask":       unsafe.Offsetof(imb.srcAccessMask),
		"VkImageMemoryBarrier.dstAccessMask":       unsafe.Offsetof(imb.dstAccessMask),
		"VkImageMemoryBarrier.oldLayout":           unsafe.Offsetof(imb.oldLayout),
		"VkImageMemoryBarrier.newLayout":           unsafe.Offsetof(imb.newLayout),
		"VkImageMemoryBarrier.srcQueueFamilyIndex": unsafe.Offsetof(imb.srcQueueFamilyIndex),
		"VkImageMemoryBarrier.dstQueueFamilyIndex": unsafe.Offsetof(imb.dstQueueFamilyIndex),
		"VkImageMemoryBarrier.image":               unsafe.Offsetof(imb.image),
		"VkImageMemoryBarrier.subresourceRange":    unsafe.Offsetof(imb.subresourceRange),

		"VkBufferImageCopy.bufferOffset":      unsafe.Offsetof(bic.bufferOffset),
		"VkBufferImageCopy.bufferRowLength":   unsafe.Offsetof(bic.bufferRowLength),
		"VkBufferImageCopy.bufferImageHeight": unsafe.Offsetof(bic.bufferImageHeight),
		"VkBufferImageCopy.imageSubresource":  unsafe.Offsetof(bic.imageSubresource),
		"VkBufferImageCopy.imageOffset":       unsafe.Offsetof(bic.imageOffset),
		"VkBufferImageCopy.imageExtent":       unsafe.Offsetof(bic.imageExtent),

		"VkImageCopy.srcSubresource": unsafe.Offsetof(icpy.srcSubresource),
		"VkImageCopy.srcOffset":      unsafe.Offsetof(icpy.srcOffset),
		"VkImageCopy.dstSubresource": unsafe.Offsetof(icpy.dstSubresource),
		"VkImageCopy.dstOffset":      unsafe.Offsetof(icpy.dstOffset),
		"VkImageCopy.extent":         unsafe.Offsetof(icpy.extent),

		"VkViewport.x":        unsafe.Offsetof(vp.x),
		"VkViewport.y":        unsafe.Offsetof(vp.y),
		"VkViewport.width":    unsafe.Offsetof(vp.width),
		"VkViewport.height":   unsafe.Offsetof(vp.height),
		"VkViewport.minDepth": unsafe.Offsetof(vp.minDepth),
		"VkViewport.maxDepth": unsafe.Offsetof(vp.maxDepth),

		"VkXlibSurfaceCreateInfoKHR.sType":  unsafe.Offsetof(xsci.sType),
		"VkXlibSurfaceCreateInfoKHR.pNext":  unsafe.Offsetof(xsci.pNext),
		"VkXlibSurfaceCreateInfoKHR.flags":  unsafe.Offsetof(xsci.flags),
		"VkXlibSurfaceCreateInfoKHR.dpy":    unsafe.Offsetof(xsci.dpy),
		"VkXlibSurfaceCreateInfoKHR.window": unsafe.Offsetof(xsci.window),

		"VkWaylandSurfaceCreateInfoKHR.sType":   unsafe.Offsetof(wssci.sType),
		"VkWaylandSurfaceCreateInfoKHR.pNext":   unsafe.Offsetof(wssci.pNext),
		"VkWaylandSurfaceCreateInfoKHR.flags":   unsafe.Offsetof(wssci.flags),
		"VkWaylandSurfaceCreateInfoKHR.display": unsafe.Offsetof(wssci.display),
		"VkWaylandSurfaceCreateInfoKHR.surface": unsafe.Offsetof(wssci.surface),

		"VkSurfaceCapabilitiesKHR.minImageCount":           unsafe.Offsetof(scaps.minImageCount),
		"VkSurfaceCapabilitiesKHR.maxImageCount":           unsafe.Offsetof(scaps.maxImageCount),
		"VkSurfaceCapabilitiesKHR.currentExtent":           unsafe.Offsetof(scaps.currentExtent),
		"VkSurfaceCapabilitiesKHR.minImageExtent":          unsafe.Offsetof(scaps.minImageExtent),
		"VkSurfaceCapabilitiesKHR.maxImageExtent":          unsafe.Offsetof(scaps.maxImageExtent),
		"VkSurfaceCapabilitiesKHR.maxImageArrayLayers":     unsafe.Offsetof(scaps.maxImageArrayLayers),
		"VkSurfaceCapabilitiesKHR.supportedTransforms":     unsafe.Offsetof(scaps.supportedTransforms),
		"VkSurfaceCapabilitiesKHR.currentTransform":        unsafe.Offsetof(scaps.currentTransform),
		"VkSurfaceCapabilitiesKHR.supportedCompositeAlpha": unsafe.Offsetof(scaps.supportedCompositeAlpha),
		"VkSurfaceCapabilitiesKHR.supportedUsageFlags":     unsafe.Offsetof(scaps.supportedUsageFlags),

		"VkSurfaceFormatKHR.format":     unsafe.Offsetof(sfmt.format),
		"VkSurfaceFormatKHR.colorSpace": unsafe.Offsetof(sfmt.colorSpace),

		"VkSwapchainCreateInfoKHR.sType":                 unsafe.Offsetof(swci.sType),
		"VkSwapchainCreateInfoKHR.pNext":                 unsafe.Offsetof(swci.pNext),
		"VkSwapchainCreateInfoKHR.flags":                 unsafe.Offsetof(swci.flags),
		"VkSwapchainCreateInfoKHR.surface":               unsafe.Offsetof(swci.surface),
		"VkSwapchainCreateInfoKHR.minImageCount":         unsafe.Offsetof(swci.minImageCount),
		"VkSwapchainCreateInfoKHR.imageFormat":           unsafe.Offsetof(swci.imageFormat),
		"VkSwapchainCreateInfoKHR.imageColorSpace":       unsafe.Offsetof(swci.imageColorSpace),
		"VkSwapchainCreateInfoKHR.imageExtent":           unsafe.Offsetof(swci.imageExtent),
		"VkSwapchainCreateInfoKHR.imageArrayLayers":      unsafe.Offsetof(swci.imageArrayLayers),
		"VkSwapchainCreateInfoKHR.imageUsage":            unsafe.Offsetof(swci.imageUsage),
		"VkSwapchainCreateInfoKHR.imageSharingMode":      unsafe.Offsetof(swci.imageSharingMode),
		"VkSwapchainCreateInfoKHR.queueFamilyIndexCount": unsafe.Offsetof(swci.queueFamilyIndexCount),
		"VkSwapchainCreateInfoKHR.pQueueFamilyIndices":   unsafe.Offsetof(swci.pQueueFamilyIndices),
		"VkSwapchainCreateInfoKHR.preTransform":          unsafe.Offsetof(swci.preTransform),
		"VkSwapchainCreateInfoKHR.compositeAlpha":        unsafe.Offsetof(swci.compositeAlpha),
		"VkSwapchainCreateInfoKHR.presentMode":           unsafe.Offsetof(swci.presentMode),
		"VkSwapchainCreateInfoKHR.clipped":               unsafe.Offsetof(swci.clipped),
		"VkSwapchainCreateInfoKHR.oldSwapchain":          unsafe.Offsetof(swci.oldSwapchain),

		"VkPresentInfoKHR.sType":              unsafe.Offsetof(pi.sType),
		"VkPresentInfoKHR.pNext":              unsafe.Offsetof(pi.pNext),
		"VkPresentInfoKHR.waitSemaphoreCount": unsafe.Offsetof(pi.waitSemaphoreCount),
		"VkPresentInfoKHR.pWaitSemaphores":    unsafe.Offsetof(pi.pWaitSemaphores),
		"VkPresentInfoKHR.swapchainCount":     unsafe.Offsetof(pi.swapchainCount),
		"VkPresentInfoKHR.pSwapchains":        unsafe.Offsetof(pi.pSwapchains),
		"VkPresentInfoKHR.pImageIndices":      unsafe.Offsetof(pi.pImageIndices),
		"VkPresentInfoKHR.pResults":           unsafe.Offsetof(pi.pResults),
	}

	consts := map[string]int64{
		"VK_API_VERSION_1_2":                                                  vkAPIVersion12,
		"VK_TRUE":                                                             vkTrue,
		"VK_SUCCESS":                                                          int64(vkSuccess),
		"VK_NOT_READY":                                                        int64(vkNotReady),
		"VK_TIMEOUT":                                                          int64(vkTimeout),
		"VK_INCOMPLETE":                                                       int64(vkIncomplete),
		"VK_ERROR_OUT_OF_HOST_MEMORY":                                         int64(vkErrorOutOfHostMemory),
		"VK_ERROR_OUT_OF_DEVICE_MEMORY":                                       int64(vkErrorOutOfDeviceMemory),
		"VK_ERROR_DEVICE_LOST":                                                int64(vkErrorDeviceLost),
		"VK_ERROR_MEMORY_MAP_FAILED":                                          int64(vkErrorMemoryMapFailed),
		"VK_ERROR_INCOMPATIBLE_DRIVER":                                        int64(vkErrorIncompatibleDriver),
		"VK_ERROR_TOO_MANY_OBJECTS":                                           int64(vkErrorTooManyObjects),
		"VK_ERROR_FORMAT_NOT_SUPPORTED":                                       int64(vkErrorFormatNotSupported),
		"VK_ERROR_FRAGMENTED_POOL":                                            int64(vkErrorFragmentedPool),
		"VK_ERROR_UNKNOWN":                                                    int64(vkErrorUnknown),
		"VK_ERROR_OUT_OF_POOL_MEMORY":                                         int64(vkErrorOutOfPoolMemory),
		"VK_STRUCTURE_TYPE_SUBMIT_INFO":                                       int64(vkStructureTypeSubmitInfo),
		"VK_STRUCTURE_TYPE_FENCE_CREATE_INFO":                                 int64(vkStructureTypeFenceCreateInfo),
		"VK_STRUCTURE_TYPE_SEMAPHORE_CREATE_INFO":                             int64(vkStructureTypeSemaphoreCreateInfo),
		"VK_STRUCTURE_TYPE_SEMAPHORE_TYPE_CREATE_INFO":                        int64(vkStructureTypeSemaphoreTypeCreateInfo),
		"VK_STRUCTURE_TYPE_TIMELINE_SEMAPHORE_SUBMIT_INFO":                    int64(vkStructureTypeTimelineSemaphoreSubmitInfo),
		"VK_STRUCTURE_TYPE_SEMAPHORE_WAIT_INFO":                               int64(vkStructureTypeSemaphoreWaitInfo),
		"VK_STRUCTURE_TYPE_SEMAPHORE_SIGNAL_INFO":                             int64(vkStructureTypeSemaphoreSignalInfo),
		"VK_SEMAPHORE_TYPE_BINARY":                                            int64(vkSemaphoreTypeBinary),
		"VK_SEMAPHORE_TYPE_TIMELINE":                                          int64(vkSemaphoreTypeTimeline),
		"VK_SEMAPHORE_WAIT_ANY_BIT":                                           int64(vkSemaphoreWaitAnyBit),
		"VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO":                            int64(vkStructureTypeImageViewCreateInfo),
		"VK_STRUCTURE_TYPE_SAMPLER_CREATE_INFO":                               int64(vkStructureTypeSamplerCreateInfo),
		"VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO":                       int64(vkStructureTypeDescriptorPoolCreateInfo),
		"VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO":                      int64(vkStructureTypeDescriptorSetAllocateInfo),
		"VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET":                              int64(vkStructureTypeWriteDescriptorSet),
		"VK_STRUCTURE_TYPE_FRAMEBUFFER_CREATE_INFO":                           int64(vkStructureTypeFramebufferCreateInfo),
		"VK_STRUCTURE_TYPE_RENDER_PASS_BEGIN_INFO":                            int64(vkStructureTypeRenderPassBeginInfo),
		"VK_STRUCTURE_TYPE_BUFFER_MEMORY_BARRIER":                             int64(vkStructureTypeBufferMemoryBarrier),
		"VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER":                              int64(vkStructureTypeImageMemoryBarrier),
		"VK_STRUCTURE_TYPE_VALIDATION_FEATURES_EXT":                           int64(vkStructureTypeValidationFeaturesEXT),
		"VK_STRUCTURE_TYPE_LAYER_SETTINGS_CREATE_INFO_EXT":                    int64(vkStructureTypeLayerSettingsCreateInfoEXT),
		"VK_VALIDATION_FEATURE_ENABLE_SYNCHRONIZATION_VALIDATION_EXT":         int64(vkValidationFeatureEnableSynchronizationValidationEXT),
		"VK_LAYER_SETTING_TYPE_BOOL32_EXT":                                    int64(vkLayerSettingTypeBool32EXT),
		"VK_QUEUE_FAMILY_IGNORED":                                             int64(vkQueueFamilyIgnored),
		"VK_IMAGE_VIEW_TYPE_2D":                                               int64(vkImageViewType2D),
		"VK_IMAGE_LAYOUT_GENERAL":                                             int64(vkImageLayoutGeneral),
		"VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL":                                int64(vkImageLayoutTransferSrcOptimal),
		"VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL":                                int64(vkImageLayoutTransferDstOptimal),
		"VK_IMAGE_ASPECT_COLOR_BIT":                                           int64(vkImageAspectColorBit),
		"VK_COMPONENT_SWIZZLE_IDENTITY":                                       int64(vkComponentSwizzleIdentity),
		"VK_FILTER_NEAREST":                                                   int64(vkFilterNearest),
		"VK_FILTER_LINEAR":                                                    int64(vkFilterLinear),
		"VK_SAMPLER_MIPMAP_MODE_NEAREST":                                      int64(vkSamplerMipmapModeNearest),
		"VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE":                               int64(vkSamplerAddressModeClampToEdge),
		"VK_BORDER_COLOR_FLOAT_TRANSPARENT_BLACK":                             int64(vkBorderColorFloatTransparentBlack),
		"VK_BUFFER_USAGE_STORAGE_BUFFER_BIT":                                  int64(vkBufferUsageStorageBufferBit),
		"VK_COMMAND_POOL_CREATE_RESET_COMMAND_BUFFER_BIT":                     int64(vkCommandPoolCreateResetCommandBufferBit),
		"VK_SUBPASS_CONTENTS_INLINE":                                          int64(vkSubpassContentsInline),
		"VK_DESCRIPTOR_TYPE_STORAGE_BUFFER":                                   int64(vkDescriptorTypeStorageBuffer),
		"VK_DESCRIPTOR_POOL_CREATE_FREE_DESCRIPTOR_SET_BIT":                   int64(vkDescriptorPoolCreateFreeDescriptorSetBit),
		"VK_PIPELINE_STAGE_TOP_OF_PIPE_BIT":                                   int64(vkPipelineStageTopOfPipeBit),
		"VK_PIPELINE_STAGE_VERTEX_INPUT_BIT":                                  int64(vkPipelineStageVertexInputBit),
		"VK_PIPELINE_STAGE_VERTEX_SHADER_BIT":                                 int64(vkPipelineStageVertexShaderBit),
		"VK_PIPELINE_STAGE_HOST_BIT":                                          int64(vkPipelineStageHostBit),
		"VK_ACCESS_VERTEX_ATTRIBUTE_READ_BIT":                                 int64(vkAccessVertexAttributeReadBit),
		"VK_ACCESS_UNIFORM_READ_BIT":                                          int64(vkAccessUniformReadBit),
		"VK_ACCESS_HOST_READ_BIT":                                             int64(vkAccessHostReadBit),
		"VK_ACCESS_HOST_WRITE_BIT":                                            int64(vkAccessHostWriteBit),
		"VK_STRUCTURE_TYPE_APPLICATION_INFO":                                  int64(vkStructureTypeApplicationInfo),
		"VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO":                              int64(vkStructureTypeInstanceCreateInfo),
		"VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO":                          int64(vkStructureTypeDeviceQueueCreateInfo),
		"VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO":                                int64(vkStructureTypeDeviceCreateInfo),
		"VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO":                              int64(vkStructureTypeMemoryAllocateInfo),
		"VK_STRUCTURE_TYPE_MAPPED_MEMORY_RANGE":                               int64(vkStructureTypeMappedMemoryRange),
		"VK_STRUCTURE_TYPE_BUFFER_CREATE_INFO":                                int64(vkStructureTypeBufferCreateInfo),
		"VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO":                                 int64(vkStructureTypeImageCreateInfo),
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
		"VK_STRUCTURE_TYPE_MEMORY_DEDICATED_REQUIREMENTS":                     int64(vkStructureTypeMemoryDedicatedRequirements),
		"VK_STRUCTURE_TYPE_MEMORY_DEDICATED_ALLOCATE_INFO":                    int64(vkStructureTypeMemoryDedicatedAllocateInfo),
		"VK_STRUCTURE_TYPE_DEBUG_UTILS_MESSENGER_CREATE_INFO_EXT":             int64(vkStructureTypeDebugUtilsMessengerCreateInfoEXT),
		"VK_STRUCTURE_TYPE_BUFFER_MEMORY_REQUIREMENTS_INFO_2":                 int64(vkStructureTypeBufferMemoryRequirementsInfo2),
		"VK_STRUCTURE_TYPE_IMAGE_MEMORY_REQUIREMENTS_INFO_2":                  int64(vkStructureTypeImageMemoryRequirementsInfo2),
		"VK_STRUCTURE_TYPE_MEMORY_REQUIREMENTS_2":                             int64(vkStructureTypeMemoryRequirements2),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_SAMPLER_YCBCR_CONVERSION_FEATURES": int64(vkStructureTypePhysicalDeviceSamplerYcbcrConversionFeat),
		"VK_STRUCTURE_TYPE_DRM_FORMAT_MODIFIER_PROPERTIES_LIST_EXT":           int64(vkStructureTypeDrmFormatModifierPropertiesListEXT),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_MAINTENANCE_3_PROPERTIES":          int64(vkStructureTypePhysicalDeviceMaintenance3Properties),
		"VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_DRIVER_PROPERTIES":                 int64(vkStructureTypePhysicalDeviceDriverProperties),
		"VK_PHYSICAL_DEVICE_TYPE_OTHER":                                       int64(vkPhysicalDeviceTypeOther),
		"VK_PHYSICAL_DEVICE_TYPE_INTEGRATED_GPU":                              int64(vkPhysicalDeviceTypeIntegratedGPU),
		"VK_PHYSICAL_DEVICE_TYPE_DISCRETE_GPU":                                int64(vkPhysicalDeviceTypeDiscreteGPU),
		"VK_PHYSICAL_DEVICE_TYPE_VIRTUAL_GPU":                                 int64(vkPhysicalDeviceTypeVirtualGPU),
		"VK_PHYSICAL_DEVICE_TYPE_CPU":                                         int64(vkPhysicalDeviceTypeCPU),
		"VK_DRIVER_ID_MESA_LLVMPIPE":                                          int64(vkDriverIDMesaLLVMpipe),
		"VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT":                                 int64(vkMemoryPropertyDeviceLocalBit),
		"VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT":                                 int64(vkMemoryPropertyHostVisibleBit),
		"VK_MEMORY_PROPERTY_HOST_COHERENT_BIT":                                int64(vkMemoryPropertyHostCoherentBit),
		"VK_MEMORY_PROPERTY_HOST_CACHED_BIT":                                  int64(vkMemoryPropertyHostCachedBit),
		"VK_MEMORY_PROPERTY_LAZILY_ALLOCATED_BIT":                             int64(vkMemoryPropertyLazilyAllocatedBit),
		"VK_MEMORY_PROPERTY_PROTECTED_BIT":                                    int64(vkMemoryPropertyProtectedBit),
		"VK_FORMAT_R8_UNORM":                                                  int64(vkFormatR8Unorm),
		"VK_FORMAT_R8G8_UNORM":                                                int64(vkFormatR8G8Unorm),
		"VK_FORMAT_R8G8B8A8_UNORM":                                            int64(vkFormatR8G8B8A8Unorm),
		"VK_FORMAT_B8G8R8A8_UNORM":                                            int64(vkFormatB8G8R8A8Unorm),
		"VK_FORMAT_R16G16B16A16_SFLOAT":                                       int64(vkFormatR16G16B16A16Sfloat),
		"VK_FORMAT_FEATURE_SAMPLED_IMAGE_BIT":                                 int64(vkFormatFeatureSampledImageBit),
		"VK_FORMAT_FEATURE_SAMPLED_IMAGE_FILTER_LINEAR_BIT":                   int64(vkFormatFeatureSampledImageFilterLinearBit),
		"VK_FORMAT_FEATURE_COLOR_ATTACHMENT_BIT":                              int64(vkFormatFeatureColorAttachmentBit),
		"VK_FORMAT_FEATURE_COLOR_ATTACHMENT_BLEND_BIT":                        int64(vkFormatFeatureColorAttachmentBlendBit),
		"VK_FORMAT_FEATURE_TRANSFER_SRC_BIT":                                  int64(vkFormatFeatureTransferSrcBit),
		"VK_FORMAT_FEATURE_TRANSFER_DST_BIT":                                  int64(vkFormatFeatureTransferDstBit),
		"VK_QUEUE_GRAPHICS_BIT":                                               int64(vkQueueGraphicsBit),
		"VK_IMAGE_TYPE_2D":                                                    int64(vkImageType2D),
		"VK_IMAGE_TILING_OPTIMAL":                                             int64(vkImageTilingOptimal),
		"VK_IMAGE_LAYOUT_UNDEFINED":                                           int64(vkImageLayoutUndefined),
		"VK_SHARING_MODE_EXCLUSIVE":                                           int64(vkSharingModeExclusive),
		"VK_SAMPLE_COUNT_1_BIT":                                               int64(vkSampleCount1Bit),
		"VK_BUFFER_USAGE_TRANSFER_SRC_BIT":                                    int64(vkBufferUsageTransferSrcBit),
		"VK_BUFFER_USAGE_TRANSFER_DST_BIT":                                    int64(vkBufferUsageTransferDstBit),
		"VK_BUFFER_USAGE_UNIFORM_BUFFER_BIT":                                  int64(vkBufferUsageUniformBufferBit),
		"VK_BUFFER_USAGE_VERTEX_BUFFER_BIT":                                   int64(vkBufferUsageVertexBufferBit),
		"VK_IMAGE_USAGE_TRANSFER_SRC_BIT":                                     int64(vkImageUsageTransferSrcBit),
		"VK_IMAGE_USAGE_TRANSFER_DST_BIT":                                     int64(vkImageUsageTransferDstBit),
		"VK_IMAGE_USAGE_SAMPLED_BIT":                                          int64(vkImageUsageSampledBit),
		"VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT":                                 int64(vkImageUsageColorAttachmentBit),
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
		"VK_SUBOPTIMAL_KHR":                                                   int64(vkSuboptimalKHR),
		"VK_ERROR_SURFACE_LOST_KHR":                                           int64(vkErrorSurfaceLostKHR),
		"VK_ERROR_NATIVE_WINDOW_IN_USE_KHR":                                   int64(vkErrorNativeWindowInUseKHR),
		"VK_ERROR_OUT_OF_DATE_KHR":                                            int64(vkErrorOutOfDateKHR),
		"VK_STRUCTURE_TYPE_SWAPCHAIN_CREATE_INFO_KHR":                         int64(vkStructureTypeSwapchainCreateInfoKHR),
		"VK_STRUCTURE_TYPE_PRESENT_INFO_KHR":                                  int64(vkStructureTypePresentInfoKHR),
		"VK_STRUCTURE_TYPE_XLIB_SURFACE_CREATE_INFO_KHR":                      int64(vkStructureTypeXlibSurfaceCreateInfoKHR),
		"VK_STRUCTURE_TYPE_WAYLAND_SURFACE_CREATE_INFO_KHR":                   int64(vkStructureTypeWaylandSurfaceCreateInfoKHR),
		"VK_IMAGE_LAYOUT_PRESENT_SRC_KHR":                                     int64(vkImageLayoutPresentSrcKHR),
		"VK_PIPELINE_STAGE_BOTTOM_OF_PIPE_BIT":                                int64(vkPipelineStageBottomOfPipeBit),
		"VK_COLOR_SPACE_SRGB_NONLINEAR_KHR":                                   int64(vkColorSpaceSRGBNonlinearKHR),
		"VK_COLOR_SPACE_DISPLAY_P3_NONLINEAR_EXT":                             int64(vkColorSpaceDisplayP3NonlinearEXT),
		"VK_COLOR_SPACE_EXTENDED_SRGB_LINEAR_EXT":                             int64(vkColorSpaceExtendedSRGBLinearEXT),
		"VK_PRESENT_MODE_IMMEDIATE_KHR":                                       int64(vkPresentModeImmediateKHR),
		"VK_PRESENT_MODE_MAILBOX_KHR":                                         int64(vkPresentModeMailboxKHR),
		"VK_PRESENT_MODE_FIFO_KHR":                                            int64(vkPresentModeFIFOKHR),
		"VK_PRESENT_MODE_FIFO_RELAXED_KHR":                                    int64(vkPresentModeFIFORelaxedKHR),
		"VK_SURFACE_TRANSFORM_IDENTITY_BIT_KHR":                               int64(vkSurfaceTransformIdentityBitKHR),
		"VK_COMPOSITE_ALPHA_OPAQUE_BIT_KHR":                                   int64(vkCompositeAlphaOpaqueBitKHR),
		"VK_COMPOSITE_ALPHA_INHERIT_BIT_KHR":                                  int64(vkCompositeAlphaInheritBitKHR),
		"VK_FORMAT_UNDEFINED":                                                 int64(vkFormatUndefined),
	}

	return layouts, offsets, consts
}
