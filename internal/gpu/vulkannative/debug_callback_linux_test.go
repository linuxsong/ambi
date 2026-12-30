//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestVKDebugUtilsCallbackGuardsFFIPanic(t *testing.T) {
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	origHook := testDebugCallbackHook
	testDebugCallbackHook = func() {
		panic("vk-debug-ffi-boom")
	}
	defer func() { testDebugCallbackHook = origHook }()

	if got := vkDebugUtilsCallback(0, 0, 0, 0); got != 0 {
		t.Fatalf("vkDebugUtilsCallback = %d, want 0", got)
	}
	if !g.Tripped() || g.Fatal().Value != "vk-debug-ffi-boom" {
		t.Fatalf("vkDebugUtilsCallback guard fatal = %#v, want vk-debug-ffi-boom", g.Fatal())
	}

	// Once tripped, subsequent debug callbacks short-circuit before running hook/body.
	var calledAfterTrip bool
	testDebugCallbackHook = func() { calledAfterTrip = true }
	if got := vkDebugUtilsCallback(0, 0, 0, 0); got != 0 || calledAfterTrip {
		t.Fatalf("post-trip vkDebugUtilsCallback = (%d, called=%v), want (0, false)", got, calledAfterTrip)
	}
}
