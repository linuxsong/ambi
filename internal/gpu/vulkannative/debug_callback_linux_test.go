//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestVKDebugUtilsCallbackGuardsFFIPanic(t *testing.T) {
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	defer platform.ResetProcessFFIFatalForTest()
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
}
