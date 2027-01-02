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
	"sync"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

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
	t.Run("free_without_reset_releases_overflow_blocks", func(t *testing.T) {
		var blocks [3][64]byte
		var allocated []uintptr
		var freed []uintptr
		ops := cHeapOps{
			calloc: func(_, _ uintptr) uintptr {
				idx := len(allocated)
				if idx >= len(blocks) {
					return 0
				}
				p := uintptr(unsafe.Pointer(&blocks[idx][0]))
				allocated = append(allocated, p)
				return p
			},
			free: func(p uintptr) {
				freed = append(freed, p)
			},
		}
		s, err := newVKABIScratchWith(32, ops)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.alloc(32); err != nil {
			t.Fatal(err)
		}
		// Trigger two overflow blocks and skip reset() so free() must release them directly.
		if _, _, err := s.alloc(16); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.alloc(16); err != nil {
			t.Fatal(err)
		}
		if len(allocated) != 3 || len(s.overflow) != 2 {
			t.Fatalf("allocated=%d overflow=%d, want 3 and 2", len(allocated), len(s.overflow))
		}
		s.free()
		s.free()
		if len(freed) != len(allocated) {
			t.Fatalf("freed %d blocks (%v), want %d (%v)", len(freed), freed, len(allocated), allocated)
		}
		for _, want := range allocated {
			if !slices.Contains(freed, want) {
				t.Fatalf("block %#x was not freed (freed=%v)", want, freed)
			}
		}
	})
}

func TestLoadVulkanErrors(t *testing.T) {
	t.Run("missing_library", func(t *testing.T) {
		if _, err := loadVulkan("/nonexistent/libvulkan_missing_stage0a.so"); err == nil {
			t.Fatal("loadVulkan(missing) succeeded, want error")
		}
	})

	t.Run("proc_table_resolution", func(t *testing.T) {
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
		if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{}, s); err != nil {
			t.Fatalf("loadInstanceProcsWith(validation=false) rejected missing debug sym: %v", err)
		}
		if _, err := loadInstanceProcsWith(getter, 1, true, wsiInstanceExts{}, s); err == nil || !strings.Contains(err.Error(), missingSym) {
			t.Fatalf("loadInstanceProcsWith(validation=true) err = %v, want missing %s", err, missingSym)
		}
		missingSym = "vkCreateXlibSurfaceKHR"
		if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{}, s); err != nil {
			t.Fatalf("loadInstanceProcsWith(xlibWSI=false) rejected missing WSI sym: %v", err)
		}
		if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{wayland: true}, s); err != nil {
			t.Fatalf("loadInstanceProcsWith(wayland-only) resolved disabled Xlib sym: %v", err)
		}
		if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{xlib: true}, s); err == nil || !strings.Contains(err.Error(), missingSym) {
			t.Fatalf("loadInstanceProcsWith(xlibWSI=true) err = %v, want missing %s", err, missingSym)
		}
		for _, wlSym := range []string{
			"vkDestroySurfaceKHR",
			"vkCreateWaylandSurfaceKHR",
			"vkGetPhysicalDeviceWaylandPresentationSupportKHR",
		} {
			missingSym = wlSym
			if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{}, s); err != nil {
				t.Fatalf("loadInstanceProcsWith(wsi=none, missing %s) err = %v", wlSym, err)
			}
			if wlSym != "vkDestroySurfaceKHR" {
				if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{xlib: true}, s); err != nil {
					t.Fatalf("loadInstanceProcsWith(xlib-only, missing %s) resolved disabled Wayland sym: %v", wlSym, err)
				}
			}
			if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{wayland: true}, s); err == nil || !strings.Contains(err.Error(), wlSym) {
				t.Fatalf("loadInstanceProcsWith(waylandWSI=true, missing %s) err = %v, want missing %s", wlSym, err, wlSym)
			}
		}
		missingSym = "vkCreateDevice"
		if _, err := loadInstanceProcsWith(getter, 1, false, wsiInstanceExts{}, s); err == nil || !strings.Contains(err.Error(), missingSym) {
			t.Fatalf("loadInstanceProcsWith(required missing) err = %v, want missing %s", err, missingSym)
		}
		missingSym = "vkCmdPipelineBarrier"
		if _, err := loadDeviceProcsWith(getter, 1, false, s); err == nil || !strings.Contains(err.Error(), missingSym) {
			t.Fatalf("loadDeviceProcsWith err = %v, want missing %s", err, missingSym)
		}
		missingSym = "vkQueueWaitIdle"
		if _, err := loadDeviceProcsWith(getter, 1, false, s); err == nil || !strings.Contains(err.Error(), missingSym) {
			t.Fatalf("loadDeviceProcsWith(missing vkQueueWaitIdle) err = %v", err)
		}
		for _, semSym := range []string{
			"vkCreateSemaphore",
			"vkDestroySemaphore",
			"vkWaitSemaphores",
			"vkSignalSemaphore",
			"vkGetSemaphoreCounterValue",
		} {
			missingSym = semSym
			if _, err := loadDeviceProcsWith(getter, 1, false, s); err == nil || !strings.Contains(err.Error(), semSym) {
				t.Fatalf("loadDeviceProcsWith(missing %s) err = %v, want missing %s", semSym, err, semSym)
			}
		}
		for _, wsiSym := range []string{
			"vkCreateSwapchainKHR",
			"vkDestroySwapchainKHR",
			"vkGetSwapchainImagesKHR",
			"vkAcquireNextImageKHR",
			"vkQueuePresentKHR",
		} {
			missingSym = wsiSym
			if _, err := loadDeviceProcsWith(getter, 1, false, s); err != nil {
				t.Fatalf("loadDeviceProcsWith(swapchain=false, missing %s) err = %v", wsiSym, err)
			}
			if _, err := loadDeviceProcsWith(getter, 1, true, s); err == nil || !strings.Contains(err.Error(), wsiSym) {
				t.Fatalf("loadDeviceProcsWith(swapchain=true, missing %s) err = %v, want missing %s", wsiSym, err, wsiSym)
			}
		}
	})

	t.Run("synthetic_shared_libraries", func(t *testing.T) {
		cc := requireCC(t)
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
	})
}

func TestRealLoadCleanupOnPartialFailure(t *testing.T) {
	s, err := newVKABIScratch(2048)
	if err != nil {
		t.Fatal(err)
	}
	defer s.free()

	var (
		destroyInstCalls int
		destroyedInst    uintptr
		destroyedInstAlc uintptr
		missingInstSym   string
	)
	destroyInstCB := purego.NewCallback(func(inst, alloc uintptr) uintptr {
		destroyInstCalls++
		destroyedInst = inst
		destroyedInstAlc = alloc
		return 0
	})
	instGetter := purego.NewCallback(func(_ uintptr, namePtr uintptr) uintptr {
		name := readCStringBounded(namePtr, 128)
		if name == missingInstSym {
			return 0
		}
		if name == "vkDestroyInstance" {
			return destroyInstCB
		}
		return 0x1000
	})
	probeAPI := realVKProbeAPI{loader: &vkLoader{getInstanceProcAddr: instGetter}}

	missingInstSym = "vkCreateDevice"
	if api, err := probeAPI.loadInstance(0xabc1, false, wsiInstanceExts{}, s); api != nil || err == nil || !strings.Contains(err.Error(), missingInstSym) {
		t.Fatalf("loadInstance(missing required) = (%v, %v), want nil and %s", api, err, missingInstSym)
	}
	if destroyInstCalls != 1 || destroyedInst != 0xabc1 || destroyedInstAlc != 0 {
		t.Fatalf("destroyInstance calls=%d inst=%#x alloc=%#x, want 1/0xabc1/0", destroyInstCalls, destroyedInst, destroyedInstAlc)
	}

	missingInstSym = "vkCreateDebugUtilsMessengerEXT"
	if api, err := probeAPI.loadInstance(0xabc2, true, wsiInstanceExts{}, s); api != nil || err == nil || !strings.Contains(err.Error(), missingInstSym) {
		t.Fatalf("loadInstance(missing debug) = (%v, %v), want nil and %s", api, err, missingInstSym)
	}
	if destroyInstCalls != 2 || destroyedInst != 0xabc2 || destroyedInstAlc != 0 {
		t.Fatalf("destroyInstance calls=%d inst=%#x alloc=%#x, want 2/0xabc2/0", destroyInstCalls, destroyedInst, destroyedInstAlc)
	}

	missingInstSym = "vkDestroyInstance"
	if api, err := probeAPI.loadInstance(0xabc3, false, wsiInstanceExts{}, s); api != nil || err == nil || !strings.Contains(err.Error(), missingInstSym) {
		t.Fatalf("loadInstance(missing destroy) = (%v, %v), want nil and %s", api, err, missingInstSym)
	}
	if destroyInstCalls != 2 {
		t.Fatalf("destroyInstance called %d times, want 2 when destroy symbol is missing", destroyInstCalls)
	}

	var (
		destroyDevCalls int
		destroyedDev    uintptr
		destroyedDevAlc uintptr
		missingDevSym   string
	)
	destroyDevCB := purego.NewCallback(func(dev, alloc uintptr) uintptr {
		destroyDevCalls++
		destroyedDev = dev
		destroyedDevAlc = alloc
		return 0
	})
	devGetter := purego.NewCallback(func(_ uintptr, namePtr uintptr) uintptr {
		name := readCStringBounded(namePtr, 128)
		if name == missingDevSym {
			return 0
		}
		if name == "vkDestroyDevice" {
			return destroyDevCB
		}
		return 0x2000
	})
	instAPI := realVKInstanceAPI{procs: vkInstanceProcs{getDeviceProcAddr: devGetter}}

	missingDevSym = "vkCmdPipelineBarrier"
	if api, err := instAPI.loadDevice(0xdef1, false, s); api != nil || err == nil || !strings.Contains(err.Error(), missingDevSym) {
		t.Fatalf("loadDevice(missing required) = (%v, %v), want nil and %s", api, err, missingDevSym)
	}
	if destroyDevCalls != 1 || destroyedDev != 0xdef1 || destroyedDevAlc != 0 {
		t.Fatalf("destroyDevice calls=%d dev=%#x alloc=%#x, want 1/0xdef1/0", destroyDevCalls, destroyedDev, destroyedDevAlc)
	}

	missingDevSym = "vkDestroyDevice"
	if api, err := instAPI.loadDevice(0xdef2, false, s); api != nil || err == nil || !strings.Contains(err.Error(), missingDevSym) {
		t.Fatalf("loadDevice(missing destroy) = (%v, %v), want nil and %s", api, err, missingDevSym)
	}
	if destroyDevCalls != 1 {
		t.Fatalf("destroyDevice called %d times, want 1 when destroy symbol is missing", destroyDevCalls)
	}
}

type fakeDebugMsg struct {
	severity uint32
	msgTypes uint32
	idName   string
	message  string
}

type fakeVulkanState struct {
	mu     sync.Mutex
	cond   *sync.Cond
	events []string

	instanceVersion       uint32
	layers                []string
	layerCalls            int
	layerIncomplete       int
	instanceExts          []string
	instExtCalls          int
	instExtIncomp         int
	failInstExtEnum       int32
	maxAllocSize          uint64
	memTypeFlags          uint32
	heapSize              uint64
	nonCoherentAtom       uint64
	nextMem               uint64
	nextBuf               uint64
	nextImg               uint64
	nextHandle            uint64
	failAllocMem          int32
	failMapMem            int32
	failCreateBuffer      int32
	failBindBuffer        int32
	failCreateImage       int32
	failBindImage         int32
	failFlush             int32
	failInvalidate        int32
	failQueueSubmit       int32
	failWaitForFences     int32
	failResetFences       int32
	semManual             bool
	semValues             map[uint64]uint64
	failCreateSem         int32
	failCreateSemN        int
	createSemCalls        int
	destroySemCalls       int
	failWaitSem           int32
	waitSemCalls          int
	waitSemHook           func(sem, target uint64) (int32, bool)
	failSignalSem         int32
	signalSemCalls        int
	signalSemHook         func(sem, val uint64) (int32, bool)
	failGetSemVal         int32
	getSemValCalls        int
	getSemValHook         func(sem uint64) (uint64, int32, bool)
	lastSubmitSignalSem   uint64
	lastSubmitSignalVal   uint64
	failAllocDescSetN     int
	allocDescSetCalls     int
	allocDescSetErr       int32
	freeDescSetCalls      int
	freeCBCalls           int
	destroyPipeCalls      int
	destroyBGCount        int
	destroyViewCalls      int
	destroyFBCalls        int
	destroyPoolCalls      int
	destroyBufferCalls    int
	destroyImageCalls     int
	resetFencesCalls      int
	cmdEndRenderPassCalls int
	boundDescSets         []uint32
	destroyDeviceCalls    int
	destroyInstCalls      int
	freeMemCalls          int
	flushCalls            int
	invalidateCalls       int
	dedicatedReq          bool
	driverIDZero          bool
	bufReqSize            uint64
	lastAllocHasDed       bool
	lastDedBuffer         uint64
	lastDedImage          uint64
	observedDbgPNext      uintptr
	observedValFeatCnt    uint32
	observedExtCount      uint32
	props2Calls           map[uintptr]int
	feats2Calls           map[uintptr]int
	mappedAddrs           map[uint64]uintptr
	waitIdleCalls         int
	waitIdleHook          func() (int32, bool)
	recordWaitIdleEvent   bool
	createDevCalls        int
	failCreateDevN        int
	createDevErr          int32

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
	failAllocCBN             int
	allocCBCalls             int
	failBeginCB              int32
	failEndCB                int32
	failWaitIdle             int32
	imgFormatResult          int32
	formatFeaturesHook       func(format uint32) uint32
	observedImageFormatInfos []vkPhysicalDeviceImageFormatInfo2
	createRenderPassHook     func(format, finalLayout uint32) int32
	createdRenderPasses      map[renderPassKey]uint64
	destroyedRenderPasses    []uint64
	drmModifiers             []vkDrmFormatModifierPropertiesEXT
	observedFormat2PNext     []uintptr
	observedFormat2ModPtrs   []uintptr
	observedMessageTypes     []uint32
	injectCallbackMsg        *fakeDebugMsg
	injectOnDestroyInstance  *fakeDebugMsg
	lastCollectorToken       uintptr

	// WSI fake hooks and recorded observations.
	observedInstExts         []string
	observedDevExts          []string
	observedWaitDstStages    []uint32
	observedWaitSemVals      []uint64
	observedSigSemVals       []uint64
	observedBarriers         []vkImageMemoryBarrier
	observedCopyRegions      []vkBufferImageCopy
	observedSwapchainInfos   []vkSwapchainCreateInfoKHR
	observedSubmitCBCounts   []uint32
	observedCreateDevFam     uint32
	surfaceCaps              vkSurfaceCapabilitiesKHR
	surfaceFormats           []vkSurfaceFormatKHR
	surfacePresentModes      []uint32
	surfaceSupport           map[uint32]bool
	surfaceSupportFunc       func(phys uintptr, family uint32, surface uint64) (uint32, int32)
	waylandPresSupportFunc   func(phys uintptr, family uint32, display uintptr) uint32
	waylandPresSupportCalls  int
	failCreateXlibSurface    int32
	failCreateWaylandSurface int32
	createWaylandSurfCalls   int
	failSurfaceCaps          int32
	surfaceCapsHook          func() int32
	failSurfaceFormats       int32
	failSurfaceModes         int32
	failCreateSwapchain      int32
	createSwapchainHook      func() int32
	failGetSwapchainImgs     int32
	swapchainImgCount        int
	swapchainImages          []uint64
	failQueueWaitIdle        int32
	queueWaitIdleHook        func() int32
	failAcquireNextImage     int32
	acquireNextImageHook     func(sem, fence uint64) (uint32, int32)
	acquireImageIdx          uint32
	failQueuePresent         int32
	queuePresentHook         func() int32
	waitForFencesHook        func(fence uint64) int32
	resetFencesHook          func(fence uint64) int32
	createFenceHook          func(h uint64) int32
	createBinarySemHook      func(h uint64) int32
	destroySurfaceCalls      int
	destroySwapchainCalls    int
	destroyFenceCalls        int
	queueWaitIdleCalls       int
	waitForFencesCalls       int
	acquireCalls             int
	presentCalls             int
	presentModesCalls        int
	surfaceCapsCalls         int
	wsiBinarySems            map[uint64]bool
}

type fakePhysDevice struct {
	handle            uintptr
	name              string
	apiVersion        uint32
	driverID          uint32
	timelineSemaphore bool
	queueFlags        uint32
	queueFamilyFlags  []uint32
	extensions        []string
	extIncomplete     int
	extCalls          int
}

func newDefaultFakeVulkan() *fakeVulkanState {
	f := &fakeVulkanState{
		instanceVersion: vkAPIVersion12,
		layers:          []string{vkValidationLayerName},
		instanceExts:    []string{vkExtDebugUtilsName, vkExtValidationFeaturesName},
		maxAllocSize:    1 << 30,
		memTypeFlags:    vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit,
		heapSize:        64 << 20,
		nonCoherentAtom: 64,
		nextMem:         1,
		nextBuf:         1,
		nextImg:         1,
		nextHandle:      1000,
		semValues:       make(map[uint64]uint64),
		props2Calls:     make(map[uintptr]int),
		feats2Calls:     make(map[uintptr]int),
		mappedAddrs:     make(map[uint64]uintptr),
		drmModifiers: []vkDrmFormatModifierPropertiesEXT{
			{drmFormatModifier: 0, drmFormatModifierPlaneCount: 1, drmFormatModifierTilingFeatures: vkFormatFeatureSampledImageBit},
			{drmFormatModifier: 1, drmFormatModifierPlaneCount: 2, drmFormatModifierTilingFeatures: 0x00000004},
		},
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
	f.cond = sync.NewCond(&f.mu)
	return f
}

func (f *fakeVulkanState) ensureCondLocked() {
	if f.cond == nil {
		f.cond = sync.NewCond(&f.mu)
	}
	if f.semValues == nil {
		f.semValues = make(map[uint64]uint64)
	}
}

func (f *fakeVulkanState) appendEvent(ev string) {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
}

func (f *fakeVulkanState) advanceSemaphore(sem, val uint64) {
	f.mu.Lock()
	f.ensureCondLocked()
	if val > f.semValues[sem] {
		f.semValues[sem] = val
	}
	f.cond.Broadcast()
	f.mu.Unlock()
}

func (f *fakeVulkanState) setFailWaitIdle(code int32) {
	f.mu.Lock()
	f.failWaitIdle = code
	f.mu.Unlock()
}

func (f *fakeVulkanState) setWaitIdleHook(fn func() (int32, bool)) {
	f.mu.Lock()
	f.waitIdleHook = fn
	f.mu.Unlock()
}

func (f *fakeVulkanState) signalSemCallCount() int {
	f.mu.Lock()
	n := f.signalSemCalls
	f.mu.Unlock()
	return n
}

func (f *fakeVulkanState) waitSemCallCount() int {
	f.mu.Lock()
	n := f.waitSemCalls
	f.mu.Unlock()
	return n
}

func (f *fakeVulkanState) setWaitSemHook(fn func(sem, target uint64) (int32, bool)) {
	f.mu.Lock()
	f.waitSemHook = fn
	f.mu.Unlock()
}

func (f *fakeVulkanState) setGetSemValHook(fn func(sem uint64) (uint64, int32, bool)) {
	f.mu.Lock()
	f.getSemValHook = fn
	f.mu.Unlock()
}

func (f *fakeVulkanState) setFailWaitSem(code int32) {
	f.mu.Lock()
	f.ensureCondLocked()
	f.failWaitSem = code
	f.cond.Broadcast()
	f.mu.Unlock()
}

func (f *fakeVulkanState) setFailGetSemVal(code int32) {
	f.mu.Lock()
	f.failGetSemVal = code
	f.mu.Unlock()
}

func (f *fakeVulkanState) setFailSignalSem(code int32) {
	f.mu.Lock()
	f.failSignalSem = code
	f.mu.Unlock()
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

func (f *fakeVulkanState) enumerateInstanceExtensionProperties(_ uintptr, countAddr, propsAddr uintptr) int32 {
	if f.failInstExtEnum != 0 {
		return f.failInstExtEnum
	}
	if propsAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.instanceExts))
		return vkSuccess
	}
	f.instExtCalls++
	if f.instExtCalls <= f.instExtIncomp {
		return vkIncomplete
	}
	dst := unsafe.Slice((*vkExtensionProperties)(addrToUnsafePtr(propsAddr)), len(f.instanceExts))
	for i, name := range f.instanceExts {
		copy(dst[i].extensionName[:], name)
	}
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.instanceExts))
	return vkSuccess
}

func (f *fakeVulkanState) injectMsg(msg *fakeDebugMsg) {
	if msg == nil || f.lastCollectorToken == 0 {
		return
	}
	debugRegistry.mu.Lock()
	c := debugRegistry.active[f.lastCollectorToken]
	debugRegistry.mu.Unlock()
	if c != nil {
		c.record(msg.severity, msg.msgTypes, msg.idName, msg.message)
	}
}

func (f *fakeVulkanState) createInstance(infoAddr, _ uintptr, outInstanceAddr uintptr) int32 {
	f.appendEvent("createInstance")
	info := (*vkInstanceCreateInfo)(addrToUnsafePtr(infoAddr))
	f.observedExtCount = info.enabledExtensionCount
	f.observedInstExts = readCStringArray(info.ppEnabledExtensionNames, int(info.enabledExtensionCount))
	if info.pNext != 0 {
		vf := (*vkValidationFeaturesEXT)(addrToUnsafePtr(info.pNext))
		if vf.sType == vkStructureTypeValidationFeaturesEXT {
			f.observedValFeatCnt = vf.enabledValidationFeatureCount
			if vf.pNext != 0 {
				dbg := (*vkDebugUtilsMessengerCreateInfoEXT)(addrToUnsafePtr(vf.pNext))
				f.observedDbgPNext = dbg.pNext
				f.lastCollectorToken = dbg.pUserData
				f.observedMessageTypes = append(f.observedMessageTypes, dbg.messageType)
			}
		} else {
			dbg := (*vkDebugUtilsMessengerCreateInfoEXT)(addrToUnsafePtr(info.pNext))
			f.observedDbgPNext = dbg.pNext
			f.lastCollectorToken = dbg.pUserData
			f.observedMessageTypes = append(f.observedMessageTypes, dbg.messageType)
		}
	}
	if f.failCreateInstance != 0 {
		return f.failCreateInstance
	}
	*(*uintptr)(addrToUnsafePtr(outInstanceAddr)) = 0x100
	return vkSuccess
}

func (f *fakeVulkanState) loadInstance(instance uintptr, _ bool, _ wsiInstanceExts, _ *vkABIScratch) (vkInstanceAPI, error) {
	if f.failLoadInstance != nil {
		f.destroyInstance(instance)
		return nil, f.failLoadInstance
	}
	return f, nil
}

func (f *fakeVulkanState) destroyInstance(_ uintptr) {
	f.destroyInstCalls++
	f.appendEvent("destroyInstance")
	f.injectMsg(f.injectOnDestroyInstance)
}

func (f *fakeVulkanState) createDebugUtilsMessengerEXT(_, infoAddr, outAddr uintptr) int32 {
	f.appendEvent("createDebugMessenger")
	dbg := (*vkDebugUtilsMessengerCreateInfoEXT)(addrToUnsafePtr(infoAddr))
	f.lastCollectorToken = dbg.pUserData
	f.observedMessageTypes = append(f.observedMessageTypes, dbg.messageType)
	if f.failCreateDebugMessenger != 0 {
		return f.failCreateDebugMessenger
	}
	*(*uint64)(addrToUnsafePtr(outAddr)) = 0x200
	return vkSuccess
}

func (f *fakeVulkanState) destroyDebugUtilsMessengerEXT(_ uintptr, _ uint64) {
	f.appendEvent("destroyDebugMessenger")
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
	if f.props2Calls == nil {
		f.props2Calls = make(map[uintptr]int)
	}
	f.props2Calls[phys]++
	d := f.findPhys(phys)
	p2 := (*vkPhysicalDeviceProperties2)(addrToUnsafePtr(props2Addr))
	p2.properties.apiVersion = d.apiVersion
	p2.properties.deviceType = vkPhysicalDeviceTypeCPU
	copy(p2.properties.deviceName[:], d.name)
	p2.properties.limits.maxMemoryAllocationCount = 4096
	p2.properties.limits.nonCoherentAtomSize = f.nonCoherentAtom
	if p2.pNext != 0 {
		drv := (*vkPhysicalDeviceDriverProperties)(addrToUnsafePtr(p2.pNext))
		if f.driverIDZero {
			drv.driverID = 0
		} else if d.driverID != 0 {
			drv.driverID = d.driverID
		} else {
			drv.driverID = vkDriverIDMesaLLVMpipe
		}
		copy(drv.driverName[:], "llvmpipe")
		if drv.pNext != 0 {
			idp := (*vkPhysicalDeviceIDProperties)(addrToUnsafePtr(drv.pNext))
			idp.deviceUUID[0] = 0xab
			if idp.pNext != 0 {
				m3 := (*vkPhysicalDeviceMaintenance3Properties)(addrToUnsafePtr(idp.pNext))
				m3.maxMemoryAllocationSize = f.maxAllocSize
			}
		}
	}
}

func (f *fakeVulkanState) getPhysicalDeviceFeatures2(phys, feats2Addr uintptr) {
	if f.feats2Calls == nil {
		f.feats2Calls = make(map[uintptr]int)
	}
	f.feats2Calls[phys]++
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
	mp.memoryTypes[0] = vkMemoryType{propertyFlags: f.memTypeFlags, heapIndex: 0}
	mp.memoryHeapCount = 1
	mp.memoryHeaps[0] = vkMemoryHeap{size: f.heapSize}
}

func (f *fakeVulkanState) getPhysicalDeviceQueueFamilyProperties(phys, countAddr, propsAddr uintptr) {
	d := f.findPhys(phys)
	if len(d.queueFamilyFlags) > 0 {
		if propsAddr == 0 {
			*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(d.queueFamilyFlags))
			return
		}
		dst := unsafe.Slice((*vkQueueFamilyProperties)(addrToUnsafePtr(propsAddr)), len(d.queueFamilyFlags))
		for i, flags := range d.queueFamilyFlags {
			dst[i] = vkQueueFamilyProperties{queueCount: 1, queueFlags: flags}
		}
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(d.queueFamilyFlags))
		return
	}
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

func (f *fakeVulkanState) getPhysicalDeviceFormatProperties(_ uintptr, format uint32, propsAddr uintptr) {
	p := (*vkFormatProperties)(addrToUnsafePtr(propsAddr))
	p.optimalTilingFeatures = 1
	if f.formatFeaturesHook != nil {
		p.optimalTilingFeatures = f.formatFeaturesHook(format)
	}
}

func (f *fakeVulkanState) getPhysicalDeviceFormatProperties2(_ uintptr, _ uint32, props2Addr uintptr) {
	p2 := (*vkFormatProperties2)(addrToUnsafePtr(props2Addr))
	f.observedFormat2PNext = append(f.observedFormat2PNext, p2.pNext)
	if p2.pNext == 0 {
		return
	}
	mod := (*vkDrmFormatModifierPropertiesListEXT)(addrToUnsafePtr(p2.pNext))
	f.observedFormat2ModPtrs = append(f.observedFormat2ModPtrs, mod.pDrmFormatModifierProperties)
	if mod.pDrmFormatModifierProperties == 0 {
		mod.drmFormatModifierCount = uint32(len(f.drmModifiers))
		return
	}
	n := min(int(mod.drmFormatModifierCount), len(f.drmModifiers))
	dst := unsafe.Slice((*vkDrmFormatModifierPropertiesEXT)(addrToUnsafePtr(mod.pDrmFormatModifierProperties)), n)
	copy(dst, f.drmModifiers[:n])
	mod.drmFormatModifierCount = uint32(n)
}

func (f *fakeVulkanState) getPhysicalDeviceImageFormatProperties2(_, infoAddr, _ uintptr) int32 {
	info := (*vkPhysicalDeviceImageFormatInfo2)(addrToUnsafePtr(infoAddr))
	f.observedImageFormatInfos = append(f.observedImageFormatInfos, *info)
	return f.imgFormatResult
}

func (f *fakeVulkanState) createDevice(_, infoAddr, outDevAddr uintptr) int32 {
	f.appendEvent("createDevice")
	if infoAddr != 0 {
		di := (*vkDeviceCreateInfo)(addrToUnsafePtr(infoAddr))
		f.observedDevExts = readCStringArray(di.ppEnabledExtensionNames, int(di.enabledExtensionCount))
		if di.queueCreateInfoCount > 0 && di.pQueueCreateInfos != 0 {
			qi := (*vkDeviceQueueCreateInfo)(addrToUnsafePtr(di.pQueueCreateInfos))
			f.observedCreateDevFam = qi.queueFamilyIndex
		}
	}
	f.createDevCalls++
	if f.failCreateDevN > 0 && f.createDevCalls == f.failCreateDevN {
		return f.createDevErr
	}
	if f.failCreateDevice != 0 {
		return f.failCreateDevice
	}
	*(*uintptr)(addrToUnsafePtr(outDevAddr)) = 0x300
	return vkSuccess
}

func (f *fakeVulkanState) loadDevice(device uintptr, _ bool, _ *vkABIScratch) (vkDeviceAPI, error) {
	if f.failLoadDevice != nil {
		f.destroyDevice(device)
		return nil, f.failLoadDevice
	}
	return f, nil
}

func (f *fakeVulkanState) destroyDevice(_ uintptr) {
	f.destroyDeviceCalls++
	f.appendEvent("destroyDevice")
}

func (f *fakeVulkanState) queueSubmit(_ uintptr, submitCount uint32, submitsAddr uintptr, _ uint64) int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureCondLocked()
	f.events = append(f.events, "queueSubmit")
	if f.failQueueSubmit != 0 {
		return f.failQueueSubmit
	}
	if submitCount == 0 || submitsAddr == 0 {
		return vkSuccess
	}
	si := (*vkSubmitInfo)(addrToUnsafePtr(submitsAddr))
	f.observedSubmitCBCounts = append(f.observedSubmitCBCounts, si.commandBufferCount)
	if si.waitSemaphoreCount > 0 && si.pWaitDstStageMask != 0 {
		stages := unsafe.Slice((*uint32)(addrToUnsafePtr(si.pWaitDstStageMask)), si.waitSemaphoreCount)
		f.observedWaitDstStages = append(f.observedWaitDstStages, stages...)
	}
	if si.signalSemaphoreCount == 0 || si.pSignalSemaphores == 0 || si.pNext == 0 {
		return vkSuccess
	}
	tl := (*vkTimelineSemaphoreSubmitInfo)(addrToUnsafePtr(si.pNext))
	if tl.sType != vkStructureTypeTimelineSemaphoreSubmitInfo || tl.signalSemaphoreValueCount == 0 || tl.pSignalSemaphoreValues == 0 {
		return vkSuccess
	}
	if tl.waitSemaphoreValueCount > 0 && tl.pWaitSemaphoreValues != 0 {
		f.observedWaitSemVals = append([]uint64(nil), unsafe.Slice((*uint64)(addrToUnsafePtr(tl.pWaitSemaphoreValues)), tl.waitSemaphoreValueCount)...)
	} else {
		f.observedWaitSemVals = nil
	}
	f.observedSigSemVals = append([]uint64(nil), unsafe.Slice((*uint64)(addrToUnsafePtr(tl.pSignalSemaphoreValues)), tl.signalSemaphoreValueCount)...)
	sem := *(*uint64)(addrToUnsafePtr(si.pSignalSemaphores))
	val := *(*uint64)(addrToUnsafePtr(tl.pSignalSemaphoreValues))
	f.lastSubmitSignalSem = sem
	f.lastSubmitSignalVal = val
	if !f.semManual {
		if val > f.semValues[sem] {
			f.semValues[sem] = val
		}
		f.cond.Broadcast()
	}
	return vkSuccess
}

func (f *fakeVulkanState) nextObjHandleLocked() uint64 {
	if f.nextHandle == 0 {
		f.nextHandle = 1000
	}
	h := f.nextHandle
	f.nextHandle++
	return h
}

func (f *fakeVulkanState) nextObjHandle() uint64 {
	f.mu.Lock()
	h := f.nextObjHandleLocked()
	f.mu.Unlock()
	return h
}

func (f *fakeVulkanState) getDeviceQueue(_ uintptr, _, _ uint32, outQueueAddr uintptr) {
	*(*uintptr)(addrToUnsafePtr(outQueueAddr)) = 0x400
}

func (f *fakeVulkanState) createCommandPool(_, _, outPoolAddr uintptr) int32 {
	f.appendEvent("createCommandPool")
	if f.failCreatePool != 0 {
		return f.failCreatePool
	}
	*(*uint64)(addrToUnsafePtr(outPoolAddr)) = 0x500
	return vkSuccess
}

func (f *fakeVulkanState) destroyCommandPool(_ uintptr, _ uint64) {
	f.appendEvent("destroyCommandPool")
}

func (f *fakeVulkanState) allocateCommandBuffers(_, _, outCBAddr uintptr) int32 {
	f.allocCBCalls++
	if f.failAllocCB != 0 && (f.failAllocCBN == 0 || f.allocCBCalls == f.failAllocCBN) {
		return f.failAllocCB
	}
	*(*uintptr)(addrToUnsafePtr(outCBAddr)) = uintptr(f.nextObjHandle())
	return vkSuccess
}

func (f *fakeVulkanState) freeCommandBuffers(_ uintptr, _ uint64, _ uint32, _ uintptr) {
	f.freeCBCalls++
	f.appendEvent("freeCommandBuffers")
}

func (f *fakeVulkanState) createImageView(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyImageView(_ uintptr, _ uint64) {
	f.destroyViewCalls++
	f.appendEvent("destroyImageView")
}

func (f *fakeVulkanState) createSampler(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroySampler(_ uintptr, _ uint64) {
	f.appendEvent("destroySampler")
}

func (f *fakeVulkanState) createShaderModule(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyShaderModule(_ uintptr, _ uint64) {}

func (f *fakeVulkanState) createDescriptorSetLayout(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyDescriptorSetLayout(_ uintptr, _ uint64) {
	f.appendEvent("destroyDescriptorSetLayout")
}

func (f *fakeVulkanState) createPipelineLayout(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyPipelineLayout(_ uintptr, _ uint64) {
	f.appendEvent("destroyPipelineLayout")
}

func (f *fakeVulkanState) createDescriptorPool(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyDescriptorPool(_ uintptr, _ uint64) {
	f.destroyPoolCalls++
	f.appendEvent("destroyDescriptorPool")
}

func (f *fakeVulkanState) allocateDescriptorSets(_, _, outAddr uintptr) int32 {
	f.allocDescSetCalls++
	if f.failAllocDescSetN > 0 && f.allocDescSetCalls == f.failAllocDescSetN {
		return f.allocDescSetErr
	}
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) freeDescriptorSets(_ uintptr, _ uint64, _ uint32, _ uintptr) int32 {
	f.freeDescSetCalls++
	f.destroyBGCount++
	f.appendEvent("freeDescriptorSets")
	return vkSuccess
}

func (f *fakeVulkanState) updateDescriptorSets(_ uintptr, _ uint32, _ uintptr, _ uint32, _ uintptr) {}

func (f *fakeVulkanState) createRenderPass(_, infoAddr, outAddr uintptr) int32 {
	info := (*vkRenderPassCreateInfo)(addrToUnsafePtr(infoAddr))
	attachment := (*vkAttachmentDescription)(addrToUnsafePtr(info.pAttachments))
	key := renderPassKey{format: attachment.format, finalLayout: attachment.finalLayout}
	if f.createRenderPassHook != nil {
		if result := f.createRenderPassHook(key.format, key.finalLayout); result != vkSuccess {
			return result
		}
	}
	handle := f.nextObjHandle()
	*(*uint64)(addrToUnsafePtr(outAddr)) = handle
	if f.createdRenderPasses == nil {
		f.createdRenderPasses = make(map[renderPassKey]uint64)
	}
	f.createdRenderPasses[key] = handle
	return vkSuccess
}

func (f *fakeVulkanState) destroyRenderPass(_ uintptr, pass uint64) {
	f.destroyedRenderPasses = append(f.destroyedRenderPasses, pass)
	f.appendEvent("destroyRenderPass")
}

func (f *fakeVulkanState) createFramebuffer(_, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyFramebuffer(_ uintptr, _ uint64) {
	f.destroyFBCalls++
	f.appendEvent("destroyFramebuffer")
}

func (f *fakeVulkanState) createGraphicsPipelines(_ uintptr, _ uint64, _ uint32, _, outAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroyPipeline(_ uintptr, _ uint64) {
	f.destroyPipeCalls++
	f.appendEvent("destroyPipeline")
}

func (f *fakeVulkanState) createFence(_, _, outAddr uintptr) int32 {
	h := f.nextObjHandle()
	if f.createFenceHook != nil {
		if res := f.createFenceHook(h); res != vkSuccess {
			return res
		}
	}
	*(*uint64)(addrToUnsafePtr(outAddr)) = h
	return vkSuccess
}

func (f *fakeVulkanState) destroyFence(_ uintptr, _ uint64) {
	f.destroyFenceCalls++
	f.appendEvent("destroyFence")
}

func (f *fakeVulkanState) waitForFences(_ uintptr, count uint32, fencesAddr uintptr, _ uint32, _ uint64) int32 {
	f.waitForFencesCalls++
	f.appendEvent("waitForFences")
	var fence uint64
	if count > 0 && fencesAddr != 0 {
		fence = *(*uint64)(addrToUnsafePtr(fencesAddr))
	}
	if f.waitForFencesHook != nil {
		return f.waitForFencesHook(fence)
	}
	return f.failWaitForFences
}

func (f *fakeVulkanState) resetFences(_ uintptr, count uint32, fencesAddr uintptr) int32 {
	f.resetFencesCalls++
	var fence uint64
	if count > 0 && fencesAddr != 0 {
		fence = *(*uint64)(addrToUnsafePtr(fencesAddr))
	}
	if f.resetFencesHook != nil {
		return f.resetFencesHook(fence)
	}
	return f.failResetFences
}

func (f *fakeVulkanState) getFenceStatus(_ uintptr, _ uint64) int32 { return vkSuccess }

func (f *fakeVulkanState) createSemaphore(_, infoAddr, outAddr uintptr) int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureCondLocked()
	f.createSemCalls++
	if f.failCreateSemN > 0 && f.createSemCalls == f.failCreateSemN {
		return f.failCreateSem
	}
	if f.failCreateSem != 0 && f.failCreateSemN == 0 {
		return f.failCreateSem
	}
	if infoAddr == 0 {
		return vkErrorUnknown
	}
	info := (*vkSemaphoreCreateInfo)(addrToUnsafePtr(infoAddr))
	if info.sType != vkStructureTypeSemaphoreCreateInfo {
		return vkErrorUnknown
	}
	if info.pNext == 0 {
		h := f.nextObjHandleLocked()
		if f.createBinarySemHook != nil {
			if res := f.createBinarySemHook(h); res != vkSuccess {
				return res
			}
		}
		if f.wsiBinarySems == nil {
			f.wsiBinarySems = make(map[uint64]bool)
		}
		f.wsiBinarySems[h] = true
		*(*uint64)(addrToUnsafePtr(outAddr)) = h
		return vkSuccess
	}
	ti := (*vkSemaphoreTypeCreateInfo)(addrToUnsafePtr(info.pNext))
	if ti.sType != vkStructureTypeSemaphoreTypeCreateInfo || ti.semaphoreType != vkSemaphoreTypeTimeline {
		return vkErrorUnknown
	}
	initVal := ti.initialValue
	h := f.nextObjHandleLocked()
	f.semValues[h] = initVal
	*(*uint64)(addrToUnsafePtr(outAddr)) = h
	return vkSuccess
}

func (f *fakeVulkanState) destroySemaphore(_ uintptr, sem uint64) {
	f.mu.Lock()
	f.destroySemCalls++
	delete(f.semValues, sem)
	f.events = append(f.events, "destroySemaphore")
	f.mu.Unlock()
}

func (f *fakeVulkanState) waitSemaphores(_, waitInfoAddr uintptr, timeout uint64) int32 {
	wi := (*vkSemaphoreWaitInfo)(addrToUnsafePtr(waitInfoAddr))
	sems := unsafe.Slice((*uint64)(addrToUnsafePtr(wi.pSemaphores)), wi.semaphoreCount)
	vals := unsafe.Slice((*uint64)(addrToUnsafePtr(wi.pValues)), wi.semaphoreCount)
	var primarySem, primaryVal uint64
	if len(sems) > 0 {
		primarySem, primaryVal = sems[0], vals[0]
	}

	f.mu.Lock()
	f.ensureCondLocked()
	f.waitSemCalls++
	hook := f.waitSemHook
	failCode := f.failWaitSem
	f.mu.Unlock()

	if hook != nil {
		if res, handled := hook(primarySem, primaryVal); handled {
			return res
		}
	}
	if failCode != 0 {
		return failCode
	}

	waitAny := wi.flags&vkSemaphoreWaitAnyBit != 0
	f.mu.Lock()
	defer f.mu.Unlock()
	for {
		if f.failWaitSem != 0 {
			return f.failWaitSem
		}
		if f.semWaitSatisfiedLocked(sems, vals, waitAny) {
			return vkSuccess
		}
		if timeout == 0 {
			return vkTimeout
		}
		f.cond.Wait()
	}
}

func (f *fakeVulkanState) semWaitSatisfiedLocked(sems, vals []uint64, waitAny bool) bool {
	if len(sems) == 0 {
		return true
	}
	if waitAny {
		for i := range sems {
			if f.semValues[sems[i]] >= vals[i] {
				return true
			}
		}
		return false
	}
	for i := range sems {
		if f.semValues[sems[i]] < vals[i] {
			return false
		}
	}
	return true
}

func (f *fakeVulkanState) signalSemaphore(_, signalInfoAddr uintptr) int32 {
	si := (*vkSemaphoreSignalInfo)(addrToUnsafePtr(signalInfoAddr))
	f.mu.Lock()
	f.ensureCondLocked()
	f.signalSemCalls++
	hook := f.signalSemHook
	failCode := f.failSignalSem
	f.mu.Unlock()

	if hook != nil {
		if res, handled := hook(si.semaphore, si.value); handled {
			return res
		}
	}
	if failCode != 0 {
		return failCode
	}
	f.mu.Lock()
	if si.value > f.semValues[si.semaphore] {
		f.semValues[si.semaphore] = si.value
	}
	f.cond.Broadcast()
	f.mu.Unlock()
	return vkSuccess
}

func (f *fakeVulkanState) getSemaphoreCounterValue(_ uintptr, sem uint64, outValAddr uintptr) int32 {
	f.mu.Lock()
	f.ensureCondLocked()
	f.getSemValCalls++
	hook := f.getSemValHook
	failCode := f.failGetSemVal
	val := f.semValues[sem]
	f.mu.Unlock()

	if hook != nil {
		if hv, hres, handled := hook(sem); handled {
			if hres == vkSuccess {
				*(*uint64)(addrToUnsafePtr(outValAddr)) = hv
			}
			return hres
		}
	}
	if failCode != 0 {
		return failCode
	}
	*(*uint64)(addrToUnsafePtr(outValAddr)) = val
	return vkSuccess
}

func (f *fakeVulkanState) cmdCopyBufferToImage(_ uintptr, _, _ uint64, _, _ uint32, _ uintptr) {}
func (f *fakeVulkanState) cmdCopyImageToBuffer(_ uintptr, _ uint64, _ uint32, _ uint64, regionCount uint32, regionsAddr uintptr) {
	if regionCount > 0 && regionsAddr != 0 {
		regs := unsafe.Slice((*vkBufferImageCopy)(addrToUnsafePtr(regionsAddr)), regionCount)
		f.observedCopyRegions = append(f.observedCopyRegions, regs...)
	}
}
func (f *fakeVulkanState) cmdCopyImage(_ uintptr, _ uint64, _ uint32, _ uint64, _, _ uint32, _ uintptr) {
}
func (f *fakeVulkanState) cmdBeginRenderPass(_, _ uintptr, _ uint32) {}
func (f *fakeVulkanState) cmdEndRenderPass(_ uintptr) {
	f.cmdEndRenderPassCalls++
}
func (f *fakeVulkanState) cmdBindPipeline(_ uintptr, _ uint32, _ uint64) {}
func (f *fakeVulkanState) cmdBindDescriptorSets(_ uintptr, _ uint32, _ uint64, firstSet, _ uint32, _ uintptr, _ uint32, _ uintptr) {
	f.boundDescSets = append(f.boundDescSets, firstSet)
}
func (f *fakeVulkanState) cmdBindVertexBuffers(_ uintptr, _, _ uint32, _, _ uintptr) {}
func (f *fakeVulkanState) cmdSetViewport(_ uintptr, _, _ uint32, _ uintptr)          {}
func (f *fakeVulkanState) cmdSetScissor(_ uintptr, _, _ uint32, _ uintptr)           {}
func (f *fakeVulkanState) cmdDraw(_ uintptr, _, _, _, _ uint32)                      {}

func (f *fakeVulkanState) beginCommandBuffer(_, _ uintptr) int32 {
	return f.failBeginCB
}

func (f *fakeVulkanState) endCommandBuffer(_ uintptr) int32 {
	f.injectMsg(f.injectCallbackMsg)
	return f.failEndCB
}

func (f *fakeVulkanState) cmdPipelineBarrier(_ uintptr, _, _, _, _ uint32, _ uintptr, _ uint32, _ uintptr, imgCount uint32, imgAddr uintptr) {
	if imgCount > 0 && imgAddr != 0 {
		bars := unsafe.Slice((*vkImageMemoryBarrier)(addrToUnsafePtr(imgAddr)), imgCount)
		f.observedBarriers = append(f.observedBarriers, bars...)
	}
}

func readCStringArray(arrAddr uintptr, count int) []string {
	if arrAddr == 0 || count <= 0 {
		return nil
	}
	ptrs := unsafe.Slice((*uintptr)(addrToUnsafePtr(arrAddr)), count)
	out := make([]string, count)
	for i, p := range ptrs {
		out[i] = readCStringBounded(p, 128)
	}
	return out
}

func (f *fakeVulkanState) destroySurfaceKHR(_ uintptr, _ uint64) {
	f.destroySurfaceCalls++
	f.appendEvent("destroySurfaceKHR")
}

func (f *fakeVulkanState) getPhysicalDeviceSurfaceSupportKHR(phys uintptr, queueFamily uint32, surface uint64, outSupportedAddr uintptr) int32 {
	if f.surfaceSupportFunc != nil {
		sup, res := f.surfaceSupportFunc(phys, queueFamily, surface)
		*(*uint32)(addrToUnsafePtr(outSupportedAddr)) = sup
		return res
	}
	if f.surfaceSupport != nil {
		if f.surfaceSupport[queueFamily] {
			*(*uint32)(addrToUnsafePtr(outSupportedAddr)) = vkTrue
		} else {
			*(*uint32)(addrToUnsafePtr(outSupportedAddr)) = 0
		}
		return vkSuccess
	}
	*(*uint32)(addrToUnsafePtr(outSupportedAddr)) = vkTrue
	return vkSuccess
}

func (f *fakeVulkanState) getPhysicalDeviceSurfaceCapabilitiesKHR(_ uintptr, _ uint64, outCapsAddr uintptr) int32 {
	f.surfaceCapsCalls++
	if f.surfaceCapsHook != nil {
		if res := f.surfaceCapsHook(); res != vkSuccess {
			return res
		}
	}
	if f.failSurfaceCaps != 0 {
		return f.failSurfaceCaps
	}
	*(*vkSurfaceCapabilitiesKHR)(addrToUnsafePtr(outCapsAddr)) = f.surfaceCaps
	return vkSuccess
}

func (f *fakeVulkanState) getPhysicalDeviceSurfaceFormatsKHR(_ uintptr, _ uint64, countAddr, formatsAddr uintptr) int32 {
	if f.failSurfaceFormats != 0 {
		return f.failSurfaceFormats
	}
	if formatsAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.surfaceFormats))
		return vkSuccess
	}
	n := min(int(*(*uint32)(addrToUnsafePtr(countAddr))), len(f.surfaceFormats))
	dst := unsafe.Slice((*vkSurfaceFormatKHR)(addrToUnsafePtr(formatsAddr)), n)
	copy(dst, f.surfaceFormats[:n])
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(n)
	return vkSuccess
}

func (f *fakeVulkanState) getPhysicalDeviceSurfacePresentModesKHR(_ uintptr, _ uint64, countAddr, modesAddr uintptr) int32 {
	f.presentModesCalls++
	if f.failSurfaceModes != 0 {
		return f.failSurfaceModes
	}
	if modesAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(f.surfacePresentModes))
		return vkSuccess
	}
	n := min(int(*(*uint32)(addrToUnsafePtr(countAddr))), len(f.surfacePresentModes))
	dst := unsafe.Slice((*uint32)(addrToUnsafePtr(modesAddr)), n)
	copy(dst, f.surfacePresentModes[:n])
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(n)
	return vkSuccess
}

func (f *fakeVulkanState) createXlibSurfaceKHR(_, _, outSurfaceAddr uintptr) int32 {
	f.appendEvent("createXlibSurfaceKHR")
	if f.failCreateXlibSurface != 0 {
		return f.failCreateXlibSurface
	}
	*(*uint64)(addrToUnsafePtr(outSurfaceAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) createWaylandSurfaceKHR(_, _, outSurfaceAddr uintptr) int32 {
	f.createWaylandSurfCalls++
	f.appendEvent("createWaylandSurfaceKHR")
	if f.failCreateWaylandSurface != 0 {
		return f.failCreateWaylandSurface
	}
	*(*uint64)(addrToUnsafePtr(outSurfaceAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) getPhysicalDeviceWaylandPresentationSupportKHR(phys uintptr, queueFamily uint32, display uintptr) uint32 {
	f.waylandPresSupportCalls++
	if f.waylandPresSupportFunc != nil {
		return f.waylandPresSupportFunc(phys, queueFamily, display)
	}
	return vkTrue
}

func (f *fakeVulkanState) queueWaitIdle(_ uintptr) int32 {
	f.queueWaitIdleCalls++
	f.appendEvent("queueWaitIdle")
	if f.queueWaitIdleHook != nil {
		return f.queueWaitIdleHook()
	}
	return f.failQueueWaitIdle
}

func (f *fakeVulkanState) createSwapchainKHR(_, infoAddr, outSwapchainAddr uintptr) int32 {
	f.appendEvent("createSwapchainKHR")
	if infoAddr != 0 {
		f.observedSwapchainInfos = append(f.observedSwapchainInfos, *(*vkSwapchainCreateInfoKHR)(addrToUnsafePtr(infoAddr)))
	}
	if f.createSwapchainHook != nil {
		if res := f.createSwapchainHook(); res != vkSuccess {
			return res
		}
	}
	if f.failCreateSwapchain != 0 {
		return f.failCreateSwapchain
	}
	*(*uint64)(addrToUnsafePtr(outSwapchainAddr)) = f.nextObjHandle()
	return vkSuccess
}

func (f *fakeVulkanState) destroySwapchainKHR(_ uintptr, _ uint64) {
	f.destroySwapchainCalls++
	f.appendEvent("destroySwapchainKHR")
}

func (f *fakeVulkanState) getSwapchainImagesKHR(_ uintptr, _ uint64, countAddr, imagesAddr uintptr) int32 {
	if f.failGetSwapchainImgs != 0 {
		return f.failGetSwapchainImgs
	}
	imgs := f.swapchainImages
	if len(imgs) == 0 && f.swapchainImgCount > 0 {
		imgs = make([]uint64, f.swapchainImgCount)
		for i := range imgs {
			imgs[i] = uint64(0x9000 + i)
		}
	}
	if imagesAddr == 0 {
		*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(len(imgs))
		return vkSuccess
	}
	n := min(int(*(*uint32)(addrToUnsafePtr(countAddr))), len(imgs))
	dst := unsafe.Slice((*uint64)(addrToUnsafePtr(imagesAddr)), n)
	copy(dst, imgs[:n])
	*(*uint32)(addrToUnsafePtr(countAddr)) = uint32(n)
	return vkSuccess
}

func (f *fakeVulkanState) acquireNextImageKHR(_ uintptr, _, _, sem, fence uint64, outImageIndexAddr uintptr) int32 {
	f.acquireCalls++
	f.appendEvent("acquireNextImageKHR")
	if f.acquireNextImageHook != nil {
		idx, res := f.acquireNextImageHook(sem, fence)
		*(*uint32)(addrToUnsafePtr(outImageIndexAddr)) = idx
		return res
	}
	if f.failAcquireNextImage != 0 {
		return f.failAcquireNextImage
	}
	*(*uint32)(addrToUnsafePtr(outImageIndexAddr)) = f.acquireImageIdx
	return vkSuccess
}

func (f *fakeVulkanState) queuePresentKHR(_, _ uintptr) int32 {
	f.presentCalls++
	f.appendEvent("queuePresentKHR")
	if f.queuePresentHook != nil {
		return f.queuePresentHook()
	}
	return f.failQueuePresent
}

func (f *fakeVulkanState) allocateMemory(_, infoAddr, outMemAddr uintptr) int32 {
	f.appendEvent("allocateMemory")
	f.lastAllocHasDed = false
	f.lastDedBuffer = 0
	f.lastDedImage = 0
	if infoAddr != 0 {
		info := (*vkMemoryAllocateInfo)(addrToUnsafePtr(infoAddr))
		if info.pNext != 0 {
			ded := (*vkMemoryDedicatedAllocateInfo)(addrToUnsafePtr(info.pNext))
			f.lastAllocHasDed = true
			f.lastDedBuffer = ded.buffer
			f.lastDedImage = ded.image
		}
	}
	if f.failAllocMem != 0 {
		return f.failAllocMem
	}
	if f.nextMem == 0 {
		f.nextMem = 1
	}
	mem := f.nextMem
	f.nextMem++
	*(*uint64)(addrToUnsafePtr(outMemAddr)) = mem
	return vkSuccess
}

func (f *fakeVulkanState) freeMemory(_ uintptr, _ uint64) {
	f.freeMemCalls++
	f.appendEvent("freeMemory")
}

func (f *fakeVulkanState) mapMemory(_ uintptr, mem, _, size uint64, _ uint32, outDataAddr uintptr) int32 {
	if f.failMapMem != 0 {
		return f.failMapMem
	}
	if size == 0 {
		return vkErrorMemoryMapFailed
	}
	syms, err := defaultLibcAlloc()
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	addr := syms.ops().calloc(1, uintptr(size))
	if addr == 0 {
		return vkErrorOutOfHostMemory
	}
	if f.mappedAddrs == nil {
		f.mappedAddrs = make(map[uint64]uintptr)
	}
	f.mappedAddrs[mem] = addr
	*(*uintptr)(addrToUnsafePtr(outDataAddr)) = addr
	return vkSuccess
}

func (f *fakeVulkanState) unmapMemory(_ uintptr, mem uint64) {
	addr, ok := f.mappedAddrs[mem]
	if !ok {
		return
	}
	delete(f.mappedAddrs, mem)
	if syms, err := defaultLibcAlloc(); err == nil {
		syms.ops().free(addr)
	}
}

func (f *fakeVulkanState) freeAllMapped() {
	syms, err := defaultLibcAlloc()
	if err != nil {
		return
	}
	for mem, addr := range f.mappedAddrs {
		delete(f.mappedAddrs, mem)
		syms.ops().free(addr)
	}
}

func (f *fakeVulkanState) flushMappedMemoryRanges(_ uintptr, _ uint32, _ uintptr) int32 {
	f.flushCalls++
	return f.failFlush
}

func (f *fakeVulkanState) invalidateMappedMemoryRanges(_ uintptr, _ uint32, _ uintptr) int32 {
	f.invalidateCalls++
	return f.failInvalidate
}

func (f *fakeVulkanState) createBuffer(_, _, outBufAddr uintptr) int32 {
	f.appendEvent("createBuffer")
	if f.failCreateBuffer != 0 {
		return f.failCreateBuffer
	}
	if f.nextBuf == 0 {
		f.nextBuf = 1
	}
	h := f.nextBuf
	f.nextBuf++
	*(*uint64)(addrToUnsafePtr(outBufAddr)) = h
	return vkSuccess
}

func (f *fakeVulkanState) destroyBuffer(_ uintptr, _ uint64) {
	f.destroyBufferCalls++
	f.appendEvent("destroyBuffer")
}

func (f *fakeVulkanState) getBufferMemoryRequirements2(_, _, reqAddr uintptr) {
	req2 := (*vkMemoryRequirements2)(addrToUnsafePtr(reqAddr))
	size := f.bufReqSize
	if size == 0 {
		size = 256
	}
	req2.memoryRequirements = vkMemoryRequirements{size: size, alignment: 64, memoryTypeBits: 1}
	if f.dedicatedReq && req2.pNext != 0 {
		ded := (*vkMemoryDedicatedRequirements)(addrToUnsafePtr(req2.pNext))
		ded.requiresDedicatedAllocation = vkTrue
	}
}

func (f *fakeVulkanState) bindBufferMemory(_ uintptr, _, _, _ uint64) int32 {
	return f.failBindBuffer
}

func (f *fakeVulkanState) createImage(_, _, outImgAddr uintptr) int32 {
	f.appendEvent("createImage")
	if f.failCreateImage != 0 {
		return f.failCreateImage
	}
	if f.nextImg == 0 {
		f.nextImg = 1
	}
	h := f.nextImg
	f.nextImg++
	*(*uint64)(addrToUnsafePtr(outImgAddr)) = h
	return vkSuccess
}

func (f *fakeVulkanState) destroyImage(_ uintptr, _ uint64) {
	f.destroyImageCalls++
	f.appendEvent("destroyImage")
}

func (f *fakeVulkanState) getImageMemoryRequirements2(_, _, reqAddr uintptr) {
	req2 := (*vkMemoryRequirements2)(addrToUnsafePtr(reqAddr))
	req2.memoryRequirements = vkMemoryRequirements{size: 512, alignment: 256, memoryTypeBits: 1}
	if f.dedicatedReq && req2.pNext != 0 {
		ded := (*vkMemoryDedicatedRequirements)(addrToUnsafePtr(req2.pNext))
		ded.prefersDedicatedAllocation = vkTrue
	}
}

func (f *fakeVulkanState) bindImageMemory(_ uintptr, _, _, _ uint64) int32 {
	return f.failBindImage
}

func (f *fakeVulkanState) deviceWaitIdle(_ uintptr) int32 {
	f.mu.Lock()
	f.ensureCondLocked()
	f.waitIdleCalls++
	if f.recordWaitIdleEvent {
		f.events = append(f.events, "deviceWaitIdle")
	}
	hook := f.waitIdleHook
	res := f.failWaitIdle
	f.mu.Unlock()
	if hook != nil {
		if hres, handled := hook(); handled {
			return hres
		}
	}
	f.mu.Lock()
	if res == vkSuccess && !f.semManual && f.lastSubmitSignalSem != 0 {
		if f.lastSubmitSignalVal > f.semValues[f.lastSubmitSignalSem] {
			f.semValues[f.lastSubmitSignalSem] = f.lastSubmitSignalVal
		}
		f.cond.Broadcast()
	}
	f.mu.Unlock()
	return res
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
		if fake.props2Calls[0x11] != 0 || fake.feats2Calls[0x11] != 0 {
			t.Fatalf("Vulkan 1.1 device must not be queried with 2-family procs: props2=%d feats2=%d",
				fake.props2Calls[0x11], fake.feats2Calls[0x11])
		}
		wantMsgType := vkDebugUtilsMessageTypeValidationBitEXT | vkDebugUtilsMessageTypePerformanceBitEXT
		if len(fake.observedMessageTypes) != 2 || fake.observedMessageTypes[0] != wantMsgType || fake.observedMessageTypes[1] != wantMsgType {
			t.Fatalf("observedMessageTypes = %v, want [%#x %#x]", fake.observedMessageTypes, wantMsgType, wantMsgType)
		}
		if len(fake.observedFormat2PNext) != 4 || slices.Contains(fake.observedFormat2PNext, 0) {
			t.Fatalf("expected 4 non-nil VkDrmFormatModifierPropertiesListEXT pNext calls, got %v", fake.observedFormat2PNext)
		}
		if len(fake.observedFormat2ModPtrs) != 4 || fake.observedFormat2ModPtrs[0] != 0 || fake.observedFormat2ModPtrs[1] == 0 || fake.observedFormat2ModPtrs[2] != 0 || fake.observedFormat2ModPtrs[3] == 0 {
			t.Fatalf("expected two-phase modifier queries [0, ptr, 0, ptr], got %v", fake.observedFormat2ModPtrs)
		}
		wantFeatures := vkFormatFeatureSampledImageBit | uint32(0x00000004)
		for _, f := range snap.channelBFormats {
			if f.imageSupported || !f.drmModifierLinked || f.drmModifierCount != 2 || f.drmModifierFeatures != wantFeatures || !f.drmModifierSampled {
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

	t.Run("driver_id_zero_uses_name_fallback", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.driverIDZero = true
		snap, err := probeRuntimeWith(fake, false)
		if err != nil {
			t.Fatal(err)
		}
		if snap.adapterInfo.Type != webgpu.AdapterTypeSoftware || !snap.adapterInfo.Software || snap.adapterInfo.Virtual {
			t.Fatalf("driverID=0 llvmpipe classified as %+v, want software", snap.adapterInfo)
		}
	})

	t.Run("channel_b_drm_modifier_features_aggregation", func(t *testing.T) {
		t.Run("without_sampled_image_bit", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.drmModifiers = []vkDrmFormatModifierPropertiesEXT{
				{drmFormatModifier: 0, drmFormatModifierPlaneCount: 1, drmFormatModifierTilingFeatures: 0x00000002},
				{drmFormatModifier: 1, drmFormatModifierPlaneCount: 2, drmFormatModifierTilingFeatures: 0x00000008},
			}
			snap, err := probeRuntimeWith(fake, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range snap.channelBFormats {
				if f.drmModifierCount != 2 || f.drmModifierFeatures != 0x0000000a || f.drmModifierSampled {
					t.Fatalf("unexpected format probe without SAMPLED_IMAGE_BIT: %+v", f)
				}
			}
		})

		t.Run("with_sampled_image_bit", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.drmModifiers = []vkDrmFormatModifierPropertiesEXT{
				{drmFormatModifier: 0, drmFormatModifierPlaneCount: 1, drmFormatModifierTilingFeatures: 0x00000002},
				{drmFormatModifier: 1, drmFormatModifierPlaneCount: 2, drmFormatModifierTilingFeatures: vkFormatFeatureSampledImageBit | 0x00000010},
			}
			snap, err := probeRuntimeWith(fake, false)
			if err != nil {
				t.Fatal(err)
			}
			wantFeatures := vkFormatFeatureSampledImageBit | uint32(0x00000012)
			for _, f := range snap.channelBFormats {
				if f.drmModifierCount != 2 || f.drmModifierFeatures != wantFeatures || !f.drmModifierSampled {
					t.Fatalf("unexpected format probe with SAMPLED_IMAGE_BIT: %+v", f)
				}
			}
		})
	})

	t.Run("incompatible_driver_maps_to_no_adapter", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.failCreateInstance = vkErrorIncompatibleDriver
		_, err := probeRuntimeWith(fake, false)
		if !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("err = %v, want ErrNoAdapter", err)
		}
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
			t.Fatalf("stage = (%v, %v), want StageAdapter", st, ok)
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
		fake.instanceExts = nil
		if _, err := probeRuntimeWith(fake, true); !errors.Is(err, errDebugUtilsExtUnavailable) {
			t.Fatalf("err = %v, want errDebugUtilsExtUnavailable", err)
		}

		fake = newDefaultFakeVulkan()
		fake.instanceExts = []string{vkExtDebugUtilsName}
		if _, err := probeRuntimeWith(fake, true); !errors.Is(err, errValidationFeaturesUnavailable) {
			t.Fatalf("err = %v, want errValidationFeaturesUnavailable", err)
		}

		fake = newDefaultFakeVulkan()
		fake.physIncomplete = maxIncompleteRetries + 1
		if _, err := probeRuntimeWith(fake, false); err == nil || !strings.Contains(err.Error(), "VK_INCOMPLETE") {
			t.Fatalf("err = %v, want VK_INCOMPLETE retry limit", err)
		}
	})

	t.Run("validation_message_severity_and_subscription", func(t *testing.T) {
		// Any callback message delivered under the narrowed subscription must
		// be counted strictly by severity with zero GENERAL_BIT bypass.
		fake := newDefaultFakeVulkan()
		fake.injectCallbackMsg = &fakeDebugMsg{
			severity: vkDebugUtilsMessageSeverityErrorBitEXT,
			msgTypes: vkDebugUtilsMessageTypeGeneralBitEXT,
			idName:   "GeneralError",
			message:  "must not be bypassed",
		}
		snap, err := probeRuntimeWith(fake, true)
		if err == nil || snap == nil || snap.validationErrors != 1 || !strings.Contains(err.Error(), "GeneralError") {
			t.Fatalf("expected GENERAL_BIT ERROR to fail probe, got snap=%+v err=%v", snap, err)
		}

		fake = newDefaultFakeVulkan()
		fake.injectCallbackMsg = &fakeDebugMsg{
			severity: vkDebugUtilsMessageSeverityErrorBitEXT,
			msgTypes: vkDebugUtilsMessageTypeValidationBitEXT,
			idName:   "VUID-test",
			message:  "injected validation error",
		}
		snap, err = probeRuntimeWith(fake, true)
		if err == nil || snap == nil || snap.validationErrors != 1 || !strings.Contains(err.Error(), "VUID-test") {
			t.Fatalf("expected validation error summary, got snap=%+v err=%v", snap, err)
		}

		fake = newDefaultFakeVulkan()
		fake.injectCallbackMsg = &fakeDebugMsg{
			severity: vkDebugUtilsMessageSeverityWarningBitEXT,
			msgTypes: vkDebugUtilsMessageTypePerformanceBitEXT,
			idName:   "PERF-warn",
			message:  "injected warning",
		}
		snap, err = probeRuntimeWith(fake, true)
		if err == nil || snap == nil || snap.validationWarnings != 1 || snap.validationErrors != 0 || !strings.Contains(err.Error(), "1 warning(s)") || !strings.Contains(err.Error(), "PERF-warn") {
			t.Fatalf("expected validation warning failure, got snap=%+v err=%v", snap, err)
		}

		fake = newDefaultFakeVulkan()
		fake.failEndCB = -1
		fake.injectCallbackMsg = &fakeDebugMsg{
			severity: vkDebugUtilsMessageSeverityErrorBitEXT,
			msgTypes: vkDebugUtilsMessageTypeValidationBitEXT,
			idName:   "VUID-combined",
			message:  "error alongside endCommandBuffer failure",
		}
		_, err = probeRuntimeWith(fake, true)
		if err == nil || !strings.Contains(err.Error(), "vkEndCommandBuffer") || !strings.Contains(err.Error(), "VUID-combined") {
			t.Fatalf("expected combined retErr + vErr, got %v", err)
		}

		fake = newDefaultFakeVulkan()
		fake.injectOnDestroyInstance = &fakeDebugMsg{
			severity: vkDebugUtilsMessageSeverityErrorBitEXT,
			msgTypes: vkDebugUtilsMessageTypeValidationBitEXT,
			idName:   "VUID-destroy-time",
			message:  "captured during vkDestroyInstance",
		}
		snap, err = probeRuntimeWith(fake, true)
		if err == nil || snap == nil || snap.validationErrors != 1 || !strings.Contains(err.Error(), "VUID-destroy-time") {
			t.Fatalf("expected destroy-time validation error to be captured, got snap=%+v err=%v", snap, err)
		}
	})

	t.Run("failure_paths_unwind_in_reverse_order", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*fakeVulkanState)
			want   []string
		}{
			{
				name:   "load_instance",
				mutate: func(f *fakeVulkanState) { f.failLoadInstance = errors.New("injected loadInstance failure") },
				want:   []string{"createInstance", "destroyInstance"},
			},
			{
				name:   "create_debug_messenger",
				mutate: func(f *fakeVulkanState) { f.failCreateDebugMessenger = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "destroyInstance"},
			},
			{
				name:   "enum_physical_devices",
				mutate: func(f *fakeVulkanState) { f.failEnumPhys = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "destroyDebugMessenger", "destroyInstance"},
			},
			{
				name:   "create_device",
				mutate: func(f *fakeVulkanState) { f.failCreateDevice = -1 },
				want:   []string{"createInstance", "createDebugMessenger", "createDevice", "destroyDebugMessenger", "destroyInstance"},
			},
			{
				name:   "load_device",
				mutate: func(f *fakeVulkanState) { f.failLoadDevice = errors.New("injected loadDevice failure") },
				want:   []string{"createInstance", "createDebugMessenger", "createDevice", "destroyDevice", "destroyDebugMessenger", "destroyInstance"},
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
			{
				name:   "wait_idle",
				mutate: func(f *fakeVulkanState) { f.failWaitIdle = -1 },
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

func skipOrFailNoVulkanAdapter(t *testing.T, err error, requireValidation bool) {
	t.Helper()
	mustFail := os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_REQUIRE_VULKAN") == "1" ||
		(requireValidation && os.Getenv("AMBI_VK_VALIDATION") == "1")
	if mustFail {
		t.Fatalf("Vulkan 1.2 ICD/device required but unavailable: %v", err)
	}
	t.Skipf("Vulkan 1.2 ICD/device unavailable; set AMBI_REQUIRE_VULKAN=1 to require")
}

func TestProbeRuntimeLavapipe(t *testing.T) {
	requireVulkanLoaderForTest(t, false)
	if !Available() {
		t.Fatal("Available() = false after loader succeeded")
	}
	snap, err := probeRuntime(false)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, false)
	}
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
	t.Logf("Lavapipe probe OK: device=%q driver=%q(%d) api=%#x uuid=%x drmModExt=%v formats=%+v",
		snap.deviceName, snap.driverName, snap.driverID, snap.apiVersion, snap.deviceUUID, snap.hasDrmFormatModifier, snap.channelBFormats)
}

func TestProbeRuntimeValidationLayer(t *testing.T) {
	loader := requireVulkanLoaderForTest(t, true)
	snap, err := probeRuntime(true)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, true)
	}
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

	// Negative self-test: deliberately record an invalid vkCmdPipelineBarrier
	// (srcStageMask == 0) and verify the debug utils collector captures a real error.
	s, err := newVKABIScratch(defaultScratchCap)
	if err != nil {
		t.Fatal(err)
	}
	negSnap, negErr := probeRuntimeCore(realVKProbeAPI{loader: loader}, s, true, true)
	if negSnap == nil || negSnap.validationErrors <= 0 {
		t.Fatalf("negative validation probe did not record validationErrors > 0 (snap=%+v, err=%v)", negSnap, negErr)
	}
	if negErr == nil || !strings.Contains(negErr.Error(), "VUID-vkCmdPipelineBarrier") {
		t.Fatalf("negative validation probe error missing VUID-vkCmdPipelineBarrier: %v", negErr)
	}
	t.Logf("negative validation self-test captured expected error: %v", negErr)
}

func TestRGBA16FloatCapabilityAndFormat(t *testing.T) {
	const required = vkFormatFeatureSampledImageBit |
		vkFormatFeatureSampledImageFilterLinearBit |
		vkFormatFeatureColorAttachmentBit |
		vkFormatFeatureColorAttachmentBlendBit |
		vkFormatFeatureTransferSrcBit |
		vkFormatFeatureTransferDstBit
	tests := []struct {
		name           string
		features       uint32
		imageSupported bool
		want           bool
	}{
		{"missing", 0, true, false},
		{"sampled_only", vkFormatFeatureSampledImageBit, true, false},
		{"without_transfer", required &^ (vkFormatFeatureTransferSrcBit | vkFormatFeatureTransferDstBit), true, false},
		{"image_unsupported", required, false, false},
		{"complete", required, true, true},
	}
	for _, feature := range []struct {
		name string
		bit  uint32
	}{
		{"sampled", vkFormatFeatureSampledImageBit},
		{"sampled_filter_linear", vkFormatFeatureSampledImageFilterLinearBit},
		{"color_attachment", vkFormatFeatureColorAttachmentBit},
		{"color_attachment_blend", vkFormatFeatureColorAttachmentBlendBit},
		{"transfer_src", vkFormatFeatureTransferSrcBit},
		{"transfer_dst", vkFormatFeatureTransferDstBit},
	} {
		tests = append(tests, struct {
			name           string
			features       uint32
			imageSupported bool
			want           bool
		}{"without_" + feature.name, required &^ feature.bit, true, false})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := probeSnapshot{channelBFormats: []formatProbeResult{{
				format: vkFormatR16G16B16A16Sfloat, optimalFeatures: tc.features, imageSupported: tc.imageSupported,
			}}}
			if got := snapshot.rgba16FloatSupported(); got != tc.want {
				t.Fatalf("rgba16FloatSupported=%v, want %v", got, tc.want)
			}
		})
	}
	fake := newDefaultFakeVulkan()
	scratch, err := newVKABIScratch(defaultScratchCap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := probeSingleFormat(fake, 0x33, vkFormatR16G16B16A16Sfloat, false, scratch); err != nil {
		t.Fatal(err)
	}
	if len(fake.observedImageFormatInfos) != 1 {
		t.Fatalf("image format probes = %d, want 1", len(fake.observedImageFormatInfos))
	}
	wantUsage := uint32(vkImageUsageSampledBit | vkImageUsageColorAttachmentBit | vkImageUsageTransferSrcBit | vkImageUsageTransferDstBit)
	if got := fake.observedImageFormatInfos[0].usage; got != wantUsage {
		t.Fatalf("RGBA16Float image usage = %#x, want %#x", got, wantUsage)
	}
	format, bpp, ok := toVKTextureFormat(webgpu.TextureFormatRGBA16Float)
	if !ok || format != vkFormatR16G16B16A16Sfloat || bpp != 8 {
		t.Fatalf("toVKTextureFormat=(%d,%d,%v)", format, bpp, ok)
	}
}
