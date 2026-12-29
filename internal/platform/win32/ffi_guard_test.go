package win32

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGuardedQueryInterfaceClearsOutAndReturnsNoInterface(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	out := new(uintptr)
	var pinner runtime.Pinner
	pinner.Pin(out)
	defer pinner.Unpin()

	*out = 0xDEADBEEF
	hr := guardedQueryInterface(uintptr(unsafe.Pointer(out)), func() uintptr {
		*out = 0xCAFEBABE
		panic("qi-boom")
	})
	if hr != ffiHRNoInterface {
		t.Fatalf("QI panic hr = %#x, want E_NOINTERFACE (%#x)", hr, ffiHRNoInterface)
	}
	if *out != 0 {
		t.Fatalf("QI panic out = %#x, want 0", *out)
	}
	if !g.Tripped() || g.Fatal().Value != "qi-boom" {
		t.Fatalf("fatal = %#v, want qi-boom", g.Fatal())
	}

	*out = 0x12345678
	ran := false
	hr = guardedQueryInterface(uintptr(unsafe.Pointer(out)), func() uintptr {
		ran = true
		return 0
	})
	if ran {
		t.Fatal("QI body ran after guard tripped")
	}
	if hr != ffiHRNoInterface || *out != 0 {
		t.Fatalf("tripped QI hr=%#x out=%#x, want E_NOINTERFACE/0", hr, *out)
	}
}

func TestGuardedHRESULTReturnsEFailNeverSOK(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	hr := guardedHRESULT(func() uintptr {
		panic("com-invoke-boom")
	})
	if hr != hrFail {
		t.Fatalf("HRESULT panic return = %#x, want E_FAIL (%#x)", hr, hrFail)
	}
	if !g.Tripped() || g.Fatal().Value != "com-invoke-boom" {
		t.Fatalf("fatal = %#v, want com-invoke-boom", g.Fatal())
	}

	ran := false
	hr = guardedHRESULT(func() uintptr {
		ran = true
		return 0
	})
	if ran || hr != hrFail {
		t.Fatalf("tripped HRESULT ran=%v hr=%#x, want false/E_FAIL", ran, hr)
	}
}

func TestGuardedUintptrReturnsFallbackAndShortCircuits(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	if got := guardedUintptr(77, func() uintptr { panic("enum-boom") }); got != 77 {
		t.Fatalf("guardedUintptr panic = %d, want 77", got)
	}
	ran := false
	if got := guardedUintptr(0, func() uintptr { ran = true; return 1 }); ran || got != 0 {
		t.Fatalf("tripped guardedUintptr ran=%v got=%d, want false/0", ran, got)
	}
}
