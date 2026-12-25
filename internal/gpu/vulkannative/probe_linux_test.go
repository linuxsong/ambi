//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestOpenLinuxStage0A(t *testing.T) {
	dev, err := Open()
	if dev != nil || !errors.Is(err, ErrUnsupported) || !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("Open() = (%v, %v), want ErrNoAdapter/ErrUnsupported", dev, err)
	}
	_, rep, err := OpenWithOptions(OpenOptions{AdapterOverride: "lavapipe", MaxInFlight: 2})
	if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
		t.Fatalf("stage = (%v, %v), want StageAdapter", st, ok)
	}
	if rep == nil || rep.Backend != webgpu.BackendVulkan || rep.AdapterFilter != "lavapipe" || rep.MaxInFlight != 2 {
		t.Fatalf("unexpected OpenReport: %+v", rep)
	}
}

func TestVKABIScratch(t *testing.T) {
	t.Run("real_libc_alignment_overflow_reset_free", func(t *testing.T) {
		s, err := newVKABIScratch(32)
		if err != nil {
			t.Fatal(err)
		}
		if s.cap != 32 {
			t.Fatalf("cap = %d, want 32", s.cap)
		}
		// alloc(0) normalizes to a safe 16-byte slot.
		p0, a0, err := s.alloc(0)
		if err != nil || a0%16 != 0 || p0 == nil {
			t.Fatalf("alloc(0) = (%v, %#x, %v)", p0, a0, err)
		}
		// Fill the exact remaining capacity (16 bytes -> used == cap).
		p1, a1, err := s.alloc(16)
		if err != nil || a1 != a0+16 || s.used != s.cap || len(s.overflow) != 0 {
			t.Fatalf("alloc(16) = (%v, %#x, %v) used=%d overflow=%d", p1, a1, err, s.used, len(s.overflow))
		}
		*(*uint64)(p1) = 0xdeadbeefcafebabe

		// cap+1 triggers the stable overflow block without moving existing pointers.
		p2, a2, err := s.alloc(1)
		if err != nil || a2%16 != 0 || len(s.overflow) != 1 || *(*uint64)(p1) != 0xdeadbeefcafebabe {
			t.Fatalf("overflow alloc(1) = (%v, %#x, %v) overflow=%d", p2, a2, err, len(s.overflow))
		}
		*(*byte)(p2) = 0x7f

		// Second overflow block also stays independent.
		_, a3, err := s.alloc(24)
		if err != nil || a3%16 != 0 || len(s.overflow) != 2 || *(*byte)(p2) != 0x7f {
			t.Fatalf("overflow alloc(24) failed: a3=%#x err=%v overflow=%d", a3, err, len(s.overflow))
		}

		// Negative and integer-overflow sizes must fail cleanly.
		if _, _, err := s.alloc(-1); err == nil {
			t.Fatal("alloc(-1) succeeded, want error")
		}
		if _, _, err := s.alloc(math.MaxInt); err == nil {
			t.Fatal("alloc(MaxInt) succeeded, want overflow error")
		}

		// reset clears [0:used] and frees overflow blocks.
		s.reset()
		if s.used != 0 || len(s.overflow) != 0 {
			t.Fatalf("after reset: used=%d overflow=%d", s.used, len(s.overflow))
		}
		if *(*uint64)(unsafe.Add(s.base, 16)) != 0 {
			t.Fatal("reset did not zero primary scratch memory")
		}

		// free is idempotent and blocks subsequent allocations.
		s.free()
		s.free()
		if _, _, err := s.alloc(16); err == nil {
			t.Fatal("alloc after free succeeded, want error")
		}
	})

	t.Run("calloc_oom_and_free_accounting", func(t *testing.T) {
		var freed []uintptr
		failOps := cHeapOps{
			calloc: func(_, _ uintptr) uintptr { return 0 },
			free:   func(p uintptr) { freed = append(freed, p) },
		}
		if _, err := newVKABIScratchWith(32, failOps); err == nil {
			t.Fatal("newVKABIScratchWith OOM succeeded, want error")
		}

		var buf [64]byte
		calls := 0
		overflowFailOps := cHeapOps{
			calloc: func(_, _ uintptr) uintptr {
				calls++
				if calls == 1 {
					return uintptr(unsafe.Pointer(&buf[0]))
				}
				return 0
			},
			free: func(p uintptr) { freed = append(freed, p) },
		}
		s, err := newVKABIScratchWith(32, overflowFailOps)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.alloc(32); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.alloc(1); err == nil {
			t.Fatal("overflow calloc OOM succeeded, want error")
		}
		s.free()
		s.free()
		if len(freed) != 1 {
			t.Fatalf("freed count = %d, want 1", len(freed))
		}
	})
}

func TestLoadVulkanErrors(t *testing.T) {
	if _, err := loadVulkan("/nonexistent/libvulkan_missing_stage0a.so"); err == nil {
		t.Fatal("loadVulkan(missing) succeeded, want error")
	}

	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("cc unavailable for synthetic symbol test")
	}
	dir := t.TempDir()

	// Empty library: missing vkGetInstanceProcAddr.
	emptyC := filepath.Join(dir, "empty.c")
	emptySO := filepath.Join(dir, "empty.so")
	if err := os.WriteFile(emptyC, []byte("int unrelated_sym(void) { return 1; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-shared", "-fPIC", "-o", emptySO, emptyC).CombinedOutput(); err != nil {
		t.Fatalf("compile empty.so: %v: %s", err, out)
	}
	if _, err := loadVulkan(emptySO); err == nil || !strings.Contains(err.Error(), "vkGetInstanceProcAddr") {
		t.Fatalf("loadVulkan(empty.so) err = %v, want missing vkGetInstanceProcAddr", err)
	}

	// Stub library: vkGetInstanceProcAddr always returns NULL -> missing global entry point.
	stubC := filepath.Join(dir, "stub.c")
	stubSO := filepath.Join(dir, "stub.so")
	if err := os.WriteFile(stubC, []byte("void *vkGetInstanceProcAddr(void *inst, const char *name) { (void)inst; (void)name; return 0; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-shared", "-fPIC", "-o", stubSO, stubC).CombinedOutput(); err != nil {
		t.Fatalf("compile stub.so: %v: %s", err, out)
	}
	if _, err := loadVulkan(stubSO); err == nil || !strings.Contains(err.Error(), "vkEnumerateInstanceVersion") {
		t.Fatalf("loadVulkan(stub.so) err = %v, want missing vkEnumerateInstanceVersion", err)
	}

	// Verify conditional resolution of debug utils symbols.
	s, err := newVKABIScratch(2048)
	if err != nil {
		t.Fatal(err)
	}
	defer s.free()
	var missingSym string
	getter := purego.NewCallback(func(_ uintptr, namePtr uintptr) uintptr {
		name := readCStringBounded(namePtr, 128)
		if name == missingSym {
			return 0
		}
		return 0x1000
	})
	missingSym = "vkCreateDebugUtilsMessengerEXT"
	if _, err := loadInstanceProcsWith(getter, 1, false, s); err != nil {
		t.Fatalf("loadInstanceProcsWith(validation=false) rejected missing debug sym: %v", err)
	}
	if _, err := loadInstanceProcsWith(getter, 1, true, s); err == nil || !strings.Contains(err.Error(), missingSym) {
		t.Fatalf("loadInstanceProcsWith(validation=true) err = %v, want missing %s", err, missingSym)
	}
	missingSym = "vkCreateDevice"
	if _, err := loadInstanceProcsWith(getter, 1, false, s); err == nil || !strings.Contains(err.Error(), missingSym) {
		t.Fatalf("loadInstanceProcsWith(required missing) err = %v, want missing %s", err, missingSym)
	}
	missingSym = "vkCmdPipelineBarrier"
	if _, err := loadDeviceProcsWith(getter, 1, s); err == nil || !strings.Contains(err.Error(), missingSym) {
		t.Fatalf("loadDeviceProcsWith err = %v, want missing %s", err, missingSym)
	}
}

type fakeVulkanState struct {
	events []string

	instanceVersion uint32
	layers          []string
	layerCalls      int
	layerIncomplete int

	failCreateInstance       int32
	failLoadInstance         error
	failCreateDebugMessenger int32
	failEnumPhys             int32
	physIncomplete           int
	physDevices              []fakePhysDevice
	failCreateDevice         int32
	failLoadDevice           error
	failCreatePool           int32
	failAllocCB              int32
	failBeginCB              int32
	failEndCB                int32
	failWaitIdle             int32
	imgFormatResult          int32
	observedFormat2PNext     []uintptr
	injectCallbackMsg        *struct {
		severity uint32
		msgTypes uint32
		idName   string
		message  string
	}
	lastCollectorToken uintptr
}

type fakePhysDevice struct {
	handle            uintptr
	name              string
	apiVersion        uint32
	timelineSemaphore bool
	queueFlags        uint32
	extensions        []string
	extIncomplete     int
	extCalls          int
}

func newDefaultFakeVulkan() *fakeVulkanState {
	return &fakeVulkanState{
		instanceVersion: vkAPIVersion12,
		layers:          []string{vkValidationLayerName},
		physDevices: []fakePhysDevice{
			{
				handle:            0x11,
				name:              "old-1.1",
				apiVersion:        (1 << 22) | (1 << 12),
				timelineSemaphore: true,
				queueFlags:        vkQueueGraphicsBit,
			},
			{
				handle:            0x22,
				name:              "no-timeline",
				apiVersion:        vkAPIVersion12,
				timelineSemaphore: false,
				queueFlags:        vkQueueGraphicsBit,
			},
			{
				handle:            0x33,
				name:              "valid-1.2",
				apiVersion:        vkAPIVersion12,
				timelineSemaphore: true,
				queueFlags:        vkQueueGraphicsBit,
				extensions:        []string{vkExtImageDrmFormatModifierName, vkKhrExternalMemoryFdName},
			},
		},
	}
}

func (f *fakeVulkanState) enumerateInstanceVersion(outAddr uintptr) int32 {
	*(*uint32)(addrToUnsafePtr(outAddr)) = f.instanceVersion
	return vkSuccess
}

func (f *fakeVulkanState) enumerateInstanceLayerProperties(countAddr, propsAddr uintptr) int32 {
	if propsAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.layers))
		return vkSuccess
	}
	f.layerCalls++
	if f.layerCalls <= f.layerIncomplete {
		return vkIncomplete
	}
	dst := unsafe.Slice((*vkLayerProperties)(addrToUnsafePtr(propsAddr)), len(f.layers))
	for i, name := range f.layers {
		copy(dst[i].layerName[:], name)
	}
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.layers))
	return vkSuccess
}

func (f *fakeVulkanState) createInstance(infoAddr, _ uintptr, outInstanceAddr uintptr) int32 {
	f.events = append(f.events, "createInstance")
	info := (*vkInstanceCreateInfo)(addrToUnsafePtr(infoAddr))
	if info.pNext != 0 {
		dbg := (*vkDebugUtilsMessengerCreateInfoEXT)(addrToUnsafePtr(info.pNext))
		f.lastCollectorToken = dbg.pUserData
	}
	if f.failCreateInstance != 0 {
		return f.failCreateInstance
	}
	*(*uintptr)(addrToUnsafePtr(outInstanceAddr)) = 0x100
	return vkSuccess
}

func (f *fakeVulkanState) loadInstance(_ uintptr, _ bool, _ *vkABIScratch) (vkInstanceAPI, error) {
	if f.failLoadInstance != nil {
		return nil, f.failLoadInstance
	}
	return f, nil
}

func (f *fakeVulkanState) destroyInstance(_ uintptr) {
	f.events = append(f.events, "destroyInstance")
}

func (f *fakeVulkanState) createDebugUtilsMessengerEXT(_, infoAddr, outAddr uintptr) int32 {
	f.events = append(f.events, "createDebugMessenger")
	dbg := (*vkDebugUtilsMessengerCreateInfoEXT)(addrToUnsafePtr(infoAddr))
	f.lastCollectorToken = dbg.pUserData
	if f.failCreateDebugMessenger != 0 {
		return f.failCreateDebugMessenger
	}
	*(*uint64)(addrToUnsafePtr(outAddr)) = 0x200
	return vkSuccess
}

func (f *fakeVulkanState) destroyDebugUtilsMessengerEXT(_ uintptr, _ uint64) {
	f.events = append(f.events, "destroyDebugMessenger")
}

func (f *fakeVulkanState) enumeratePhysicalDevices(_, countAddr, devsAddr uintptr) int32 {
	if f.failEnumPhys != 0 {
		return f.failEnumPhys
	}
	if devsAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.physDevices))
		return vkSuccess
	}
	if f.physIncomplete > 0 {
		f.physIncomplete--
		return vkIncomplete
	}
	dst := unsafe.Slice((*uintptr)(addrToUnsafePtr(devsAddr)), len(f.physDevices))
	for i, d := range f.physDevices {
		dst[i] = d.handle
	}
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.physDevices))
	return vkSuccess
}

func (f *fakeVulkanState) findPhys(h uintptr) *fakePhysDevice {
	for i := range f.physDevices {
		if f.physDevices[i].handle == h {
			return &f.physDevices[i]
		}
	}
	return nil
}

func (f *fakeVulkanState) getPhysicalDeviceProperties(phys, propsAddr uintptr) {
	d := f.findPhys(phys)
	p := (*vkPhysicalDeviceProperties)(addrToUnsafePtr(propsAddr))
	p.apiVersion = d.apiVersion
	copy(p.deviceName[:], d.name)
}

func (f *fakeVulkanState) getPhysicalDeviceProperties2(phys, props2Addr uintptr) {
	d := f.findPhys(phys)
	p2 := (*vkPhysicalDeviceProperties2)(addrToUnsafePtr(props2Addr))
	p2.properties.apiVersion = d.apiVersion
	copy(p2.properties.deviceName[:], d.name)
	p2.properties.limits.maxMemoryAllocationCount = 4096
	p2.properties.limits.nonCoherentAtomSize = 64
	if p2.pNext != 0 {
		drv := (*vkPhysicalDeviceDriverProperties)(addrToUnsafePtr(p2.pNext))
		drv.driverID = 13
		copy(drv.driverName[:], "llvmpipe")
		if drv.pNext != 0 {
			idp := (*vkPhysicalDeviceIDProperties)(addrToUnsafePtr(drv.pNext))
			idp.deviceUUID[0] = 0xab
		}
	}
}

func (f *fakeVulkanState) getPhysicalDeviceFeatures2(phys, feats2Addr uintptr) {
	d := f.findPhys(phys)
	f2 := (*vkPhysicalDeviceFeatures2)(addrToUnsafePtr(feats2Addr))
	if f2.pNext != 0 {
		vk12 := (*vkPhysicalDeviceVulkan12Features)(addrToUnsafePtr(f2.pNext))
		if d.timelineSemaphore {
			vk12.timelineSemaphore = vkTrue
		}
		if vk12.pNext != 0 {
			ycbcr := (*vkPhysicalDeviceSamplerYcbcrConversionFeatures)(addrToUnsafePtr(vk12.pNext))
			ycbcr.samplerYcbcrConversion = vkTrue
		}
	}
}

func (f *fakeVulkanState) getPhysicalDeviceMemoryProperties(_, memPropsAddr uintptr) {
	mp := (*vkPhysicalDeviceMemoryProperties)(addrToUnsafePtr(memPropsAddr))
	mp.memoryTypeCount = 1
	mp.memoryHeapCount = 1
}

func (f *fakeVulkanState) getPhysicalDeviceQueueFamilyProperties(phys, countAddr, propsAddr uintptr) {
	d := f.findPhys(phys)
	if propsAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = 1
		return
	}
	q := (*vkQueueFamilyProperties)(addrToUnsafePtr(propsAddr))
	q.queueCount = 1
	q.queueFlags = d.queueFlags
}

func (f *fakeVulkanState) enumerateDeviceExtensionProperties(phys, _, countAddr, propsAddr uintptr) int32 {
	d := f.findPhys(phys)
	if propsAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(d.extensions))
		return vkSuccess
	}
	d.extCalls++
	if d.extCalls <= d.extIncomplete {
		return vkIncomplete
	}
	dst := unsafe.Slice((*vkExtensionProperties)(addrToUnsafePtr(propsAddr)), len(d.extensions))
	for i, name := range d.extensions {
		copy(dst[i].extensionName[:], name)
	}
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(d.extensions))
	return vkSuccess
}

func (f *fakeVulkanState) getPhysicalDeviceFormatProperties(_ uintptr, _ uint32, propsAddr uintptr) {
	p := (*vkFormatProperties)(addrToUnsafePtr(propsAddr))
	p.optimalTilingFeatures = 1
}

func (f *fakeVulkanState) getPhysicalDeviceFormatProperties2(_ uintptr, _ uint32, props2Addr uintptr) {
	p2 := (*vkFormatProperties2)(addrToUnsafePtr(props2Addr))
	f.observedFormat2PNext = append(f.observedFormat2PNext, p2.pNext)
	if p2.pNext != 0 {
		mod := (*vkDrmFormatModifierPropertiesListEXT)(addrToUnsafePtr(p2.pNext))
		mod.drmFormatModifierCount = 2
	}
}

func (f *fakeVulkanState) getPhysicalDeviceImageFormatProperties2(_, _, _ uintptr) int32 {
	return f.imgFormatResult
}

func (f *fakeVulkanState) createDevice(_, _, outDevAddr uintptr) int32 {
	f.events = append(f.events, "createDevice")
	if f.failCreateDevice != 0 {
		return f.failCreateDevice
	}
	*(*uintptr)(addrToUnsafePtr(outDevAddr)) = 0x300
	return vkSuccess
}

func (f *fakeVulkanState) loadDevice(_ uintptr, _ *vkABIScratch) (vkDeviceAPI, error) {
	if f.failLoadDevice != nil {
		return nil, f.failLoadDevice
	}
	return f, nil
}

func (f *fakeVulkanState) destroyDevice(_ uintptr) {
	f.events = append(f.events, "destroyDevice")
}

func (f *fakeVulkanState) getDeviceQueue(_ uintptr, _, _ uint32, outQueueAddr uintptr) {
	*(*uintptr)(addrToUnsafePtr(outQueueAddr)) = 0x400
}

func (f *fakeVulkanState) createCommandPool(_, _, outPoolAddr uintptr) int32 {
	f.events = append(f.events, "createCommandPool")
	if f.failCreatePool != 0 {
		return f.failCreatePool
	}
	*(*uint64)(addrToUnsafePtr(outPoolAddr)) = 0x500
	return vkSuccess
}

func (f *fakeVulkanState) destroyCommandPool(_ uintptr, _ uint64) {
	f.events = append(f.events, "destroyCommandPool")
}

func (f *fakeVulkanState) allocateCommandBuffers(_, _, outCBAddr uintptr) int32 {
	if f.failAllocCB != 0 {
		return f.failAllocCB
	}
	*(*uintptr)(addrToUnsafePtr(outCBAddr)) = 0x600
	return vkSuccess
}

func (f *fakeVulkanState) beginCommandBuffer(_, _ uintptr) int32 {
	return f.failBeginCB
}

func (f *fakeVulkanState) endCommandBuffer(_ uintptr) int32 {
	if f.injectCallbackMsg != nil && f.lastCollectorToken != 0 {
		debugRegistry.mu.Lock()
		c := debugRegistry.active[f.lastCollectorToken]
		debugRegistry.mu.Unlock()
		if c != nil {
			c.record(f.injectCallbackMsg.severity, f.injectCallbackMsg.msgTypes, f.injectCallbackMsg.idName, f.injectCallbackMsg.message)
		}
	}
	return f.failEndCB
}

func (f *fakeVulkanState) cmdPipelineBarrier(_ uintptr, _, _, _, _ uint32, _ uintptr, _ uint32, _ uintptr, _ uint32, _ uintptr) {
}

func (f *fakeVulkanState) deviceWaitIdle(_ uintptr) int32 {
	return f.failWaitIdle
}

func TestProbeRuntimeWithFakeAPI(t *testing.T) {
	t.Run("success_skips_1_1_retries_incomplete_links_drm_modifier", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.layerIncomplete = 1
		fake.physIncomplete = 1
		fake.physDevices[2].extIncomplete = 1
		fake.imgFormatResult = vkErrorFormatNotSupported
		before := activeDebugCollectorCount()

		snap, err := probeRuntimeWith(fake, true)
		if err != nil {
			t.Fatalf("probeRuntimeWith failed: %v", err)
		}
		if snap.deviceName != "valid-1.2" || !snap.timelineSemaphore || !snap.hasDrmFormatModifier {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}
		if len(fake.observedFormat2PNext) != 2 || fake.observedFormat2PNext[0] == 0 || fake.observedFormat2PNext[1] == 0 {
			t.Fatalf("expected non-nil VkDrmFormatModifierPropertiesListEXT pNext, got %v", fake.observedFormat2PNext)
		}
		for _, f := range snap.channelBFormats {
			if f.imageSupported || !f.drmModifierLinked || f.drmModifierCount != 2 {
				t.Fatalf("unexpected format probe %+v", f)
			}
		}
		wantOrder := []string{
			"createInstance", "createDebugMessenger", "createDevice", "createCommandPool",
			"destroyCommandPool", "destroyDevice", "destroyDebugMessenger", "destroyInstance",
		}
		if !slices.Equal(fake.events, wantOrder) {
			t.Fatalf("events = %v, want %v", fake.events, wantOrder)
		}
		if activeDebugCollectorCount() != before {
			t.Fatalf("leaked debug collector: before=%d after=%d", before, activeDebugCollectorCount())
		}
	})

	t.Run("channel_b_without_drm_modifier_keeps_pnext_nil", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.physDevices[2].extensions = nil
		snap, err := probeRuntimeWith(fake, false)
		if err != nil {
			t.Fatal(err)
		}
		if snap.hasDrmFormatModifier {
			t.Fatal("expected hasDrmFormatModifier=false")
		}
		for _, pNext := range fake.observedFormat2PNext {
			if pNext != 0 {
				t.Fatalf("expected nil pNext without extension, got %#x", pNext)
			}
		}
		for _, f := range snap.channelBFormats {
			if f.drmModifierLinked {
				t.Fatalf("expected drmModifierLinked=false, got %+v", f)
			}
		}
	})

	t.Run("version_and_layer_guards", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.instanceVersion = (1 << 22) | (1 << 12)
		if _, err := probeRuntimeWith(fake, false); err == nil {
			t.Fatal("expected error for Vulkan 1.1 instance")
		}

		fake = newDefaultFakeVulkan()
		fake.layers = nil
		if _, err := probeRuntimeWith(fake, true); !errors.Is(err, errValidationLayerUnavailable) {
			t.Fatalf("err = %v, want errValidationLayerUnavailable", err)
		}

		fake = newDefaultFakeVulkan()
		fake.physIncomplete = maxIncompleteRetries + 1
		if _, err := probeRuntimeWith(fake, false); err == nil || !strings.Contains(err.Error(), "VK_INCOMPLETE") {
			t.Fatalf("err = %v, want VK_INCOMPLETE retry limit", err)
		}
	})

	t.Run("validation_message_fails_probe_and_general_is_diagnostic_only", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.injectCallbackMsg = &struct {
			severity uint32
			msgTypes uint32
			idName   string
			message  string
		}{
			severity: vkDebugUtilsMessageSeverityErrorBitEXT,
			msgTypes: vkDebugUtilsMessageTypeGeneralBitEXT,
			idName:   "Loader Message",
			message:  "unusable ICD skipped",
		}
		snap, err := probeRuntimeWith(fake, true)
		if err != nil {
			t.Fatalf("GENERAL_BIT message should not fail probe, got %v", err)
		}
		if snap.generalMessages != 1 || snap.validationErrors != 0 || snap.validationWarnings != 0 {
			t.Fatalf("unexpected counts: %+v", snap)
		}

		fake = newDefaultFakeVulkan()
		fake.injectCallbackMsg = &struct {
			severity uint32
			msgTypes uint32
			idName   string
			message  string
		}{
			severity: vkDebugUtilsMessageSeverityErrorBitEXT,
			msgTypes: vkDebugUtilsMessageTypeValidationBitEXT,
			idName:   "VUID-test",
			message:  "injected validation error",
		}
		_, err = probeRuntimeWith(fake, true)
		if err == nil || !strings.Contains(err.Error(), "VUID-test") {
			t.Fatalf("expected validation error summary, got %v", err)
		}
	})

	t.Run("failure_paths_unwind_in_reverse_order", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*fakeVulkanState)
			want   []string
		}{
			{
				name:   "create_debug_messenger",
				mutate: func(f *fakeVulkanState) { f.failCreateDebugMessenger = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "destroyInstance"},
			},
			{
				name:   "create_device",
				mutate: func(f *fakeVulkanState) { f.failCreateDevice = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "createDevice", "destroyDebugMessenger", "destroyInstance"},
			},
			{
				name:   "create_command_pool",
				mutate: func(f *fakeVulkanState) { f.failCreatePool = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "createDevice", "createCommandPool", "destroyDevice", "destroyDebugMessenger", "destroyInstance"},
			},
			{
				name:   "alloc_command_buffers",
				mutate: func(f *fakeVulkanState) { f.failAllocCB = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "createDevice", "createCommandPool", "destroyCommandPool", "destroyDevice", "destroyDebugMessenger", "destroyInstance"},
			},
			{
				name:   "begin_command_buffer",
				mutate: func(f *fakeVulkanState) { f.failBeginCB = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "createDevice", "createCommandPool", "destroyCommandPool", "destroyDevice", "destroyDebugMessenger", "destroyInstance"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				before := activeDebugCollectorCount()
				fake := newDefaultFakeVulkan()
				tc.mutate(fake)
				if _, err := probeRuntimeWith(fake, true); err == nil {
					t.Fatalf("%s unexpectedly succeeded", tc.name)
				}
				if !slices.Equal(fake.events, tc.want) {
					t.Fatalf("events = %v, want %v", fake.events, tc.want)
				}
				if activeDebugCollectorCount() != before {
					t.Fatalf("leaked debug collector: before=%d after=%d", before, activeDebugCollectorCount())
				}
			})
		}
	})
}

func requireVulkanLoaderForTest(t *testing.T, requireValidation bool) *vkLoader {
	t.Helper()
	loader, err := defaultVulkanLoader()
	if err == nil {
		return loader
	}
	mustFail := os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_REQUIRE_VULKAN") == "1" ||
		(requireValidation && os.Getenv("AMBI_VK_VALIDATION") == "1")
	if mustFail {
		t.Fatalf("Vulkan loader required but unavailable: %v", err)
	}
	t.Skipf("libvulkan.so.1 not installed; set AMBI_REQUIRE_VULKAN=1 to require")
	return nil
}

func TestProbeRuntimeLavapipe(t *testing.T) {
	requireVulkanLoaderForTest(t, false)
	if !Available() {
		t.Fatal("Available() = false after loader succeeded")
	}
	snap, err := probeRuntime(false)
	if err != nil {
		t.Fatalf("probeRuntime(false): %v", err)
	}
	if snap.apiVersion < vkAPIVersion12 || !snap.timelineSemaphore {
		t.Fatalf("unexpected Vulkan 1.2 snapshot: %+v", snap)
	}
	var zeroUUID [vkUUIDSize]byte
	if snap.deviceUUID == zeroUUID {
		t.Fatalf("deviceUUID is all zeros: %+v", snap)
	}
	if len(snap.channelBFormats) != 2 {
		t.Fatalf("channelBFormats count = %d, want 2", len(snap.channelBFormats))
	}
	t.Logf("Lavapipe probe OK: device=%q driver=%q(%d) api=%#x uuid=%x drmModExt=%v",
		snap.deviceName, snap.driverName, snap.driverID, snap.apiVersion, snap.deviceUUID, snap.hasDrmFormatModifier)
}

func TestProbeRuntimeValidationLayer(t *testing.T) {
	loader := requireVulkanLoaderForTest(t, true)
	snap, err := probeRuntime(true)
	if errors.Is(err, errValidationLayerUnavailable) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" || os.Getenv("AMBI_VK_VALIDATION") == "1" {
			t.Fatalf("VK_LAYER_KHRONOS_validation required but missing: %v", err)
		}
		t.Skipf("VK_LAYER_KHRONOS_validation not installed; set AMBI_REQUIRE_VULKAN=1 to require")
	}
	if err != nil {
		t.Fatalf("probeRuntime(true) failed: %v", err)
	}
	if snap.validationErrors != 0 || snap.validationWarnings != 0 {
		t.Fatalf("expected 0 validation errors/warnings, got %+v", snap)
	}
	if snap.generalMessages > 0 {
		t.Logf("ignored %d non-validation GENERAL_BIT diagnostic message(s)", snap.generalMessages)
	}

	// Negative self-test: deliberately record an invalid vkCmdPipelineBarrier
	// (srcStageMask == 0) and verify the debug utils collector captures a real error.
	s, err := newVKABIScratch(defaultScratchCap)
	if err != nil {
		t.Fatal(err)
	}
	negSnap, negErr := probeRuntimeCore(realVKProbeAPI{loader: loader}, s, true, true)
	if negErr == nil {
		t.Fatalf("negative validation probe unexpectedly passed (snap=%+v)", negSnap)
	}
	if !strings.Contains(negErr.Error(), "error(s)") {
		t.Fatalf("negative validation probe error did not come from debug collector: %v", negErr)
	}
	t.Logf("negative validation self-test captured expected error: %v", negErr)
}
