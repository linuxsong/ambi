//go:build windows && amd64

package ui

import (
	"math"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWin32WindowDirectionHitTest(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	t.Setenv("AMBI_AGENT", "")
	user32 := windows.NewLazySystemDLL("user32.dll")
	clientToScreen := user32.NewProc("ClientToScreen")
	sendMessage := user32.NewProc("SendMessageW")
	getWindowLong := user32.NewProc("GetWindowLongPtrW")
	const (
		wmNCHitTest = 0x0084
		htCaption   = 2
		gwlExStyle  = ^uintptr(19)
	)
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	root := func() View {
		return newView(func(cx *Cx) Element {
			area := cx.TitleBarArea()
			return Div().ID("bar").Row().PaddingLeft(area.LeftInset).PaddingRight(area.RightInset).
				Child(Div().ID("start").Size(12))
		})
	}
	err := Run(AppOptions{}, func(a *App) {
		defer a.Quit()
		a.OnError(func(err error) { t.Error(err) })
		a.SetLayoutDirection(ltr)
		opts := WindowOptions{Width: 420, Height: 230, Hidden: true}
		standard := a.OpenWindow(opts, root()).rt
		opts.TitleBar = TitleBarOverlay
		overlay := a.OpenWindow(opts, root()).rt
		if standard.plat == nil || overlay.plat == nil {
			t.Error("opening test windows failed")
			return
		}
		standardHandle, overlayHandle := standard.plat.Target().Win32Window, overlay.plat.Target().Win32Window
		hit := func(x float64) uintptr {
			scale := float64(overlay.scale)
			p := struct{ x, y int32 }{int32(math.Round(x * scale)), int32(math.Round(16 * scale))}
			if ok, _, err := clientToScreen.Call(overlayHandle, uintptr(unsafe.Pointer(&p))); ok == 0 {
				t.Errorf("ClientToScreen: %v", err)
				return 0
			}
			code, _, _ := sendMessage.Call(overlayHandle, wmNCHitTest, 0, uintptr(uint16(p.x))|uintptr(uint16(p.y))<<16)
			return code
		}
		standardStyle, _, _ := getWindowLong.Call(standardHandle, gwlExStyle)
		overlay.produceFrame(true)
		if got := overlay.titleBar.area(); got != (TitleBarArea{Height: 32, RightInset: 138}) {
			t.Errorf("LTR overlay area = %+v", got)
		}
		a.SetLayoutDirection(rtl)
		if got := hit(23); got != htCaption {
			t.Errorf("left slot before frame = %d, want HTCAPTION", got)
		}
		overlay.produceFrame(true)
		standard.produceFrame(true)
		if got := overlay.titleBar.area(); got != (TitleBarArea{Height: 32, LeftInset: 138}) {
			t.Errorf("RTL overlay area = %+v", got)
		}
		if n := overlay.presented.byID.get("bar/start"); n == nil || n.bounds.X != overlay.width-12 || n.ts.layoutDirection != rtl {
			t.Errorf("content did not switch in the same frame: %+v", n)
		}
		for i, want := range []uintptr{20, 9, 8, htCaption} { // HTCLOSE, HTMAXBUTTON, HTMINBUTTON, HTCAPTION
			if got := hit(float64(i*46 + 23)); got != want {
				t.Errorf("RTL hit in slot %d = %d, want %d", i, got, want)
			}
		}
		if got, _, _ := getWindowLong.Call(standardHandle, gwlExStyle); got != standardStyle ||
			standard.titleBar != nil || standard.presented.root.ts.layoutDirection != rtl {
			t.Error("standard window did not retain native decorations with RTL content")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}
