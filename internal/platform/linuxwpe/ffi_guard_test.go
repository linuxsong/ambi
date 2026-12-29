package linuxwpe

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGuardedGetPreeditZeroesOutputsOnPanicAndTrip(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	text := new(uintptr)
	underlines := new(uintptr)
	cursor := new(uint32)
	var pinner runtime.Pinner
	pinner.Pin(text)
	pinner.Pin(underlines)
	pinner.Pin(cursor)
	defer pinner.Unpin()

	*text, *underlines, *cursor = 0xDEADBEEF, 0xCAFEBABE, 99
	guardedGetPreedit(
		uintptr(unsafe.Pointer(text)),
		uintptr(unsafe.Pointer(underlines)),
		uintptr(unsafe.Pointer(cursor)),
		func() {
			*text = 0x1111
			*underlines = 0x2222
			*cursor = 7
			panic("preedit-boom")
		},
	)
	if *text != 0 || *underlines != 0 || *cursor != 0 {
		t.Fatalf("outputs after panic: text=%#x underlines=%#x cursor=%d, want all 0", *text, *underlines, *cursor)
	}
	if !g.Tripped() || g.Fatal().Value != "preedit-boom" {
		t.Fatalf("fatal = %#v, want preedit-boom", g.Fatal())
	}

	*text, *underlines, *cursor = 0xAAAA, 0xBBBB, 42
	ran := false
	guardedGetPreedit(
		uintptr(unsafe.Pointer(text)),
		uintptr(unsafe.Pointer(underlines)),
		uintptr(unsafe.Pointer(cursor)),
		func() { ran = true },
	)
	if ran {
		t.Fatal("getPreedit body ran after trip")
	}
	if *text != 0 || *underlines != 0 || *cursor != 0 {
		t.Fatalf("outputs after trip: text=%#x underlines=%#x cursor=%d, want all 0", *text, *underlines, *cursor)
	}
}

func TestGuardedWPECapturesPanicAndShortCircuits(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	if got := guardedWPE(func() uintptr { panic("wpe-boom") }); got != 0 {
		t.Fatalf("guardedWPE panic return = %#x, want 0", got)
	}
	if !g.Tripped() || g.Fatal().Value != "wpe-boom" {
		t.Fatalf("fatal = %#v, want wpe-boom", g.Fatal())
	}
	ran := false
	if got := guardedWPE(func() uintptr { ran = true; return 1 }); ran || got != 0 {
		t.Fatalf("tripped guardedWPE ran=%v got=%#x, want false/0", ran, got)
	}
}
