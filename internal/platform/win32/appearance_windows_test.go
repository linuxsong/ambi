//go:build windows

package win32

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDarkTitleBarAppearance(t *testing.T) {
	for _, systemDark := range []bool{false, true} {
		for _, test := range []struct {
			appearance platform.WindowAppearance
			dark       bool
		}{
			{platform.WindowAppearanceSystem, systemDark},
			{platform.WindowAppearanceLight, false},
			{platform.WindowAppearanceDark, true},
		} {
			if got := darkTitleBar(test.appearance, systemDark); got != test.dark {
				t.Errorf("darkTitleBar(%v, %v) = %v, want %v", test.appearance, systemDark, got, test.dark)
			}
		}
	}
}

func TestGUIWindowAppearance(t *testing.T) {
	runHarness(t, func(h *harness) {
		var systemDark bool
		h.do(func() { systemDark = h.p.DarkAppearance() })
		override, opposite := platform.WindowAppearanceDark, platform.WindowAppearanceLight
		if systemDark {
			override, opposite = opposite, override
		}
		w := h.open(platform.WindowOptions{
			Title: "ambi window appearance", Width: 320, Height: 240, Appearance: override,
		}, &recorder{})
		check := func(what string, dark bool) {
			t.Helper()
			var value uint32
			result := call(procDwmGetWindowAttribute, w.hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
			if result != 0 || (value != 0) != dark {
				t.Errorf("%s: DWM dark mode = %v, want %v (HRESULT %#x)", what, value, dark, result)
			}
		}
		h.do(func() {
			check("after creation", !systemDark)
			w.SetAppearance(opposite)
			check("after SetAppearance", systemDark)
			w.SetAppearance(override)
			h.p.appearanceChanged()
			check("after a system event with a fixed appearance", !systemDark)
			w.SetAppearance(platform.WindowAppearanceSystem)
			check("after following the system", systemDark)
			h.p.appearanceChanged()
			check("after a system event with System", systemDark)
		})
	})
}
