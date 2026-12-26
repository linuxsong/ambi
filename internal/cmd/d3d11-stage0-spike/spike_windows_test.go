//go:build windows && (amd64 || arm64)

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"unsafe"
	"weak"
)

type testHeapPayload struct {
	magic uint64
	pad   [56]byte
}

type testCallbackObj struct {
	vtable uintptr
}

var (
	testHeapEscapeSink atomic.Pointer[any]
	testActiveWeak     weak.Pointer[testHeapPayload]
	testCallbackInAddr uintptr
	testCallbackAlive  bool
	testCallbackRan    bool
)

const (
	testInputMagic  uint64 = 0x5A17_C0DE_1234_5678
	testOutputMagic uint64 = 0xCAFE_BABE_8765_4321
)

//go:noinline
func allocGuaranteedHeap[T any](v T) *T {
	p := new(T)
	*p = v
	var boxed any = p
	testHeapEscapeSink.Store(&boxed)
	testHeapEscapeSink.Store(nil)
	return p
}

//go:noinline
func consumeStack64K(depth int, salt byte) byte {
	var buf [4096]byte
	buf[0] = salt
	buf[len(buf)-1] = byte(depth)
	if depth <= 0 {
		return buf[0] ^ buf[len(buf)-1]
	}
	return buf[0] ^ consumeStack64K(depth-1, salt+1)
}

var testCallbackStubVtable = sync.OnceValue(func() *[4]uintptr {
	cb := syscall.NewCallback(func(this, inAddr, outAddr uintptr) uintptr {
		runtime.GC()
		_ = consumeStack64K(20, 0x33)
		testCallbackRan = true
		testCallbackInAddr = inAddr
		testCallbackAlive = testActiveWeak.Value() != nil
		in := (*testHeapPayload)(foreignPtr(inAddr))
		if in.magic == testInputMagic {
			out := (*uint64)(foreignPtr(outAddr))
			*out = testOutputMagic
		}
		return 0
	})
	tbl := &[4]uintptr{cb, cb, cb, cb}
	var boxed any = tbl
	testHeapEscapeSink.Store(&boxed)
	testHeapEscapeSink.Store(nil)
	return tbl
})

// checkptrForcesUnsafeAddrEscape reports whether -d=checkptr=2 instrumentation
// forced unsafe.Pointer(&local) inside foreignPtr to heap-allocate.
func checkptrForcesUnsafeAddrEscape() bool {
	return testing.AllocsPerRun(5, func() {
		var x uintptr
		_ = foreignPtr(x)
	}) > 0
}

//go:noinline
func stackSlotAddr(p *uint64) uintptr {
	return uintptr(unsafe.Pointer(p))
}

func TestD3D11SyscallNZeroAllocAndGCStackSafety(t *testing.T) {
	checkptrHeapified := checkptrForcesUnsafeAddrEscape()
	t.Logf("checkptrForcesUnsafeAddrEscape=%v", checkptrHeapified)

	t.Run("zero_alloc_non_reentrant_native_path", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		api := &winSpikeAPI{rt: newProbeRuntime()}
		report := &SpikeReport{}
		devHandle, err := selectAndCreateDevice(api, report)
		if err != nil {
			t.Fatalf("selectAndCreateDevice: %v", err)
		}
		defer devHandle.release()

		wd := devHandle.(*winDevice)
		var stackFmtSupport uint32
		var stackOpts d3d11FeatureDataOptions
		heapFmtSupport := allocGuaranteedHeap[uint32](0)
		heapOpts := allocGuaranteedHeap[d3d11FeatureDataOptions](d3d11FeatureDataOptions{})

		allocs := testing.AllocsPerRun(100, func() {
			if fl := wd.rt.devGetFeatureLevel(wd.dev); fl < d3dFeatureLevel110 {
				t.Fatalf("unexpected feature level %#x", fl)
			}
			_ = wd.rt.devCheckFormatSupport(wd.dev, dxgiFormatB8G8R8A8Unorm, &stackFmtSupport)
			_ = wd.rt.devCheckFormatSupport(wd.dev, dxgiFormatB8G8R8A8Unorm, heapFmtSupport)
			_ = wd.rt.devCheckFeatureSupport(wd.dev, d3d11FeatureOptions, unsafe.Pointer(&stackOpts), uint32(unsafe.Sizeof(stackOpts)))
			_ = wd.rt.devCheckFeatureSupport(wd.dev, d3d11FeatureOptions, unsafe.Pointer(heapOpts), uint32(unsafe.Sizeof(*heapOpts)))
		})
		if checkptrHeapified {
			t.Logf("checkptr=2 heapifies unsafe.Pointer(&addr) inside foreignPtr; observed %v allocs/op (0 allocs/op enforced on non-checkptr build)", allocs)
		} else if allocs != 0 {
			t.Fatalf("expected 0 allocs/op on native SyscallN hot path, got %v", allocs)
		}
	})

	t.Run("sync_callback_gc_and_copystack_heap_safety", func(t *testing.T) {
		var (
			wp          weak.Pointer[testHeapPayload]
			origInAddr  uintptr
			stackBefore uintptr
			stackAfter  uintptr
			outVal      uint64
		)
		done := make(chan struct{})
		go func() {
			defer close(done)
			wp, origInAddr, stackBefore, stackAfter, outVal = runCallbackGCStackStep()
		}()
		<-done

		if !testCallbackRan {
			t.Fatal("callback stub did not execute")
		}
		if !testCallbackAlive {
			t.Fatal("weak.Value() became nil inside synchronous SyscallN callback")
		}
		if testCallbackInAddr != origInAddr {
			t.Fatalf("heap object address changed across copystack: got %#x want %#x", testCallbackInAddr, origInAddr)
		}
		if checkptrHeapified {
			t.Logf("checkptr=2 heapifies stackMarker (%#x -> %#x); copystack address movement enforced on non-checkptr build", stackBefore, stackAfter)
		} else if stackBefore == stackAfter {
			t.Fatalf("stack marker address did not move after >=64 KiB growth (%#x)", stackBefore)
		}
		if outVal != testOutputMagic {
			t.Fatalf("output sentinel mismatch: got %#x want %#x", outVal, testOutputMagic)
		}

		testActiveWeak = weak.Pointer[testHeapPayload]{}
		collected := false
		for range 12 {
			runtime.GC()
			if wp.Value() == nil {
				collected = true
				break
			}
		}
		if !collected {
			t.Fatal("weak.Value() remained non-nil after releasing all strong references")
		}
	})
}

//go:noinline
func runCallbackGCStackStep() (wp weak.Pointer[testHeapPayload], origInAddr, stackBefore, stackAfter uintptr, outVal uint64) {
	var stackMarker uint64 = 0x1122334455667788
	stackBefore = stackSlotAddr(&stackMarker)

	inObj := allocGuaranteedHeap(testHeapPayload{magic: testInputMagic})
	outCell := allocGuaranteedHeap[uint64](0)
	stubObj := allocGuaranteedHeap(testCallbackObj{vtable: uintptr(unsafe.Pointer(&testCallbackStubVtable()[0]))})

	origInAddr = uintptr(unsafe.Pointer(inObj))
	wp = weak.Make(inObj)
	testActiveWeak = wp
	testCallbackRan = false
	testCallbackAlive = false
	testCallbackInAddr = 0

	// Inline uintptr(unsafe.Pointer(...)) directly at the syscall.SyscallN call site
	// so Go's uintptrkeepalive keeps inObj, outCell, and stubObj live across callback GC.
	fn := comVtableFn(uintptr(unsafe.Pointer(stubObj)), 0)
	_, _, _ = syscall.SyscallN(fn, uintptr(unsafe.Pointer(stubObj)), uintptr(unsafe.Pointer(inObj)), uintptr(unsafe.Pointer(outCell)))

	stackAfter = stackSlotAddr(&stackMarker)
	outVal = *outCell
	return wp, origInAddr, stackBefore, stackAfter, outVal
}

func TestD3D11Stage0EndToEndOnVM(t *testing.T) {
	requireDComp := os.Getenv("AMBI_GUI_TESTS") == "1"
	report, err := runPlatformSpike(requireDComp)
	if err != nil {
		t.Fatalf("runPlatformSpike(requireDComp=%v): %v", requireDComp, err)
	}
	if err := validateRequiredSlotHits(report, requireDComp); err != nil {
		t.Fatalf("validateRequiredSlotHits: %v", err)
	}
	if len(report.DXBCModules) != 13 {
		t.Fatalf("DXBCModules len=%d, want 13", len(report.DXBCModules))
	}
	if len(report.PipelineDraws) != 7 {
		t.Fatalf("PipelineDraws len=%d, want 7", len(report.PipelineDraws))
	}

	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if artDir := os.Getenv("AMBI_VM_ARTIFACTS"); artDir != "" {
		if err := os.MkdirAll(artDir, 0o755); err != nil {
			t.Fatalf("mkdir AMBI_VM_ARTIFACTS: %v", err)
		}
		outPath := filepath.Join(artDir, "d3d11-stage0-report-"+runtime.GOARCH+".json")
		if err := os.WriteFile(outPath, append(raw, '\n'), 0o644); err != nil {
			t.Fatalf("write artifact %s: %v", outPath, err)
		}
		t.Logf("wrote Stage 0 report artifact: %s", outPath)
	}
	t.Logf("D3D11 Stage 0 PASS: adapter=%q luid=%s warp=%v fl=%#x dcomp=%s compiler=%s dxbc=13 draws=7 slots=%d",
		report.AdapterName, report.AdapterLUID, report.UsedWARP, report.FeatureLevel,
		report.DCompPath, report.D3DCompilerVersion, len(report.SlotHits))
}
