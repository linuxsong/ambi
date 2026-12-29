//go:build !wasm && !android && !ios

package accesskit

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGuardedFactoryReturnsMinimalUpdateOnTripAndPanic(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	var minimalCalls int
	var lib Library
	stubCommonProcedures(&lib.common)
	origUpdateNew := lib.common.updateNew
	lib.common.updateNew = func(capN uintptr, focus uint64) uintptr {
		minimalCalls++
		if origUpdateNew != nil {
			return origUpdateNew(capN, focus)
		}
		return 0xBEEF
	}

	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	// Panic inside factory must return non-zero minimalUpdate and trip guard.
	got := guardedFactory(&lib, 7, func(uintptr) uintptr {
		panic("factory-boom")
	})
	if got == 0 {
		t.Fatal("factory panic returned 0, want non-zero owned minimalUpdate")
	}
	if !g.Tripped() || g.Fatal().Value != "factory-boom" {
		t.Fatalf("guard fatal = %#v, want factory-boom", g.Fatal())
	}
	if minimalCalls != 1 {
		t.Fatalf("minimalUpdate calls = %d, want 1", minimalCalls)
	}

	// Re-entrant factory call after trip must short-circuit body and still return minimalUpdate.
	bodyRan := false
	got = guardedFactory(&lib, 7, func(uintptr) uintptr {
		bodyRan = true
		return 0xDEAD
	})
	if bodyRan {
		t.Fatal("factory body executed after guard tripped")
	}
	if got == 0 || got == 0xDEAD {
		t.Fatalf("tripped factory return = %#x, want non-zero minimalUpdate", got)
	}
	if minimalCalls != 2 {
		t.Fatalf("minimalUpdate calls = %d, want 2", minimalCalls)
	}
}

func TestGuardedFactoryHandlesNilLibraryGracefully(t *testing.T) {
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	if got := guardedFactory(nil, 1, func(uintptr) uintptr { panic("nil-lib") }); got != 0 {
		t.Fatalf("nil-lib factory return = %#x, want 0", got)
	}
}

func TestGuardedActionDoesNotDoubleFreeAndShortCircuits(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	var frees int
	req := &nativeActionRequest{}
	guardedVoidAction(req, 1, func(*nativeActionRequest, uintptr) {
		frees++
		panic("void-action-boom")
	})
	if frees != 1 || !g.Tripped() || g.Fatal().Value != "void-action-boom" {
		t.Fatalf("frees=%d fatal=%#v", frees, g.Fatal())
	}

	bodyRan := false
	guardedVoidAction(req, 1, func(*nativeActionRequest, uintptr) {
		bodyRan = true
		frees++
	})
	if bodyRan || frees != 1 {
		t.Fatalf("void action re-entered after trip: ran=%v frees=%d", bodyRan, frees)
	}

	// Windows uintptr action path.
	platform.EndActiveFFIGuard(g)
	g.DisarmWatchdog()
	platform.ResetProcessFFIFatalForTest()
	defer platform.ResetProcessFFIFatalForTest()
	g2 := platform.NewFFIGuard(nil)
	defer g2.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g2)
	defer platform.EndActiveFFIGuard(g2)

	frees = 0
	if ret := guardedUintptrAction(req, 2, func(*nativeActionRequest, uintptr) uintptr {
		frees++
		panic("win-action-boom")
	}); ret != 0 {
		t.Fatalf("win action panic return = %#x, want 0", ret)
	}
	if frees != 1 || !g2.Tripped() || g2.Fatal().Value != "win-action-boom" {
		t.Fatalf("frees=%d fatal=%#v", frees, g2.Fatal())
	}
	if ret := guardedUintptrAction(req, 2, func(*nativeActionRequest, uintptr) uintptr {
		frees++
		return 99
	}); ret != 0 || frees != 1 {
		t.Fatalf("win action re-entered: ret=%#x frees=%d", ret, frees)
	}
}

func TestGuardedLifecycleCallbacks(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	if ret := guardedUintptrCallback(3, func(uintptr) uintptr { panic("activate-boom") }); ret != 0 {
		t.Fatalf("activation panic return = %#x, want 0", ret)
	}
	if !g.Tripped() || g.Fatal().Value != "activate-boom" {
		t.Fatalf("fatal = %#v, want activate-boom", g.Fatal())
	}
	ran := false
	guardedVoidCallback(3, func(uintptr) { ran = true })
	if ran {
		t.Fatal("void callback ran after trip")
	}
	if ret := guardedUintptrCallback(3, func(uintptr) uintptr { ran = true; return 5 }); ret != 0 || ran {
		t.Fatalf("activation ran after trip: ret=%#x ran=%v", ret, ran)
	}

	platform.EndActiveFFIGuard(g)
	g.DisarmWatchdog()
	platform.ResetProcessFFIFatalForTest()
	defer platform.ResetProcessFFIFatalForTest()
	g2 := platform.NewFFIGuard(nil)
	defer g2.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g2)
	defer platform.EndActiveFFIGuard(g2)
	guardedVoidCallback(4, func(uintptr) { panic("deactivate-boom") })
	if !g2.Tripped() || g2.Fatal().Value != "deactivate-boom" {
		t.Fatalf("fatal = %#v, want deactivate-boom", g2.Fatal())
	}
}
