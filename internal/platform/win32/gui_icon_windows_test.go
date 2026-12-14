//go:build windows

package win32

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32WindowWithoutIconResource(t *testing.T) {
	runHarness(t, func(h *harness) {
		w := h.open(platform.WindowOptions{Title: "No icon resource", Width: 200, Height: 150}, &recorder{})
		h.do(func() {
			const wmGetIcon = 0x007f
			check := func() {
				t.Helper()
				for _, kind := range []uintptr{iconSmall, iconBig} {
					if icon := sendMessage(w.hwnd, wmGetIcon, kind, 0); icon != 0 {
						t.Errorf("WM_GETICON(%d) = %#x, want the class default", kind, icon)
					}
				}
			}
			check()
			// Go test binaries have no application icon group. A change
			// of DPI should leave the default alone too.
			bounds := windowRect(w.hwnd)
			dpi := uintptr(w.dpi * 3 / 2)
			sendMessage(w.hwnd, wmDPIChanged, dpi|dpi<<16, uintptr(unsafe.Pointer(&bounds)))
			check()
		})
	})
}
