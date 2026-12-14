//go:build windows

package win32

import (
	"fmt"
	"slices"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32TitleBarArea(t *testing.T) {
	all := []platform.WindowControl{
		platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose,
	}
	fixed := []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlClose}
	wantStyle := windowControlStyleForBuild(windows.RtlGetVersion().BuildNumber)
	runHarness(t, func(h *harness) {
		for _, tc := range []struct {
			name      string
			style     platform.TitleBarStyle
			height    platform.TitleBarHeightOption
			custom    float32
			resizable bool
			placed    bool
			area      platform.TitleBarArea
			right     []platform.WindowControl
		}{
			{name: "Standard", resizable: true},
			{name: "Overlay", style: platform.TitleBarOverlay, resizable: true, area: platform.TitleBarArea{Height: 32, RightInset: 138}, right: all},
			{name: "Tall", style: platform.TitleBarOverlay, height: platform.TitleBarHeightTall, resizable: true, area: platform.TitleBarArea{Height: 48, RightInset: 138}, right: all},
			{name: "Custom", style: platform.TitleBarOverlay, custom: 60, resizable: true, area: platform.TitleBarArea{Height: 60, RightInset: 138}, right: all},
			{name: "Minimum", style: platform.TitleBarOverlay, custom: 12, area: platform.TitleBarArea{Height: 32, RightInset: 92}, right: fixed},
			{name: "App-placed", style: platform.TitleBarOverlay, resizable: true, placed: true, area: platform.TitleBarArea{Height: 32}, right: all},
		} {
			w := h.open(platform.WindowOptions{
				Width: 240, Height: 100, Hidden: true, Resizable: tc.resizable,
				TitleBar: tc.style, TitleBarHeight: tc.height, TitleBarCustomHeight: tc.custom,
				PlaceWindowControls: tc.placed,
			}, &recorder{})
			h.do(func() {
				var bar platform.TitleBarWindow = w
				if got := bar.TitleBarArea(); got != tc.area {
					t.Errorf("%s: area %+v, want %+v", tc.name, got, tc.area)
				}
				left, right, style := bar.DrawnControls()
				if len(left) != 0 || !slices.Equal(right, tc.right) {
					t.Errorf("%s: left %v, right %v, want empty left and right %v", tc.name, left, right, tc.right)
				}
				if len(right) != 0 && style != wantStyle {
					t.Errorf("%s: got control style %d, want %d", tc.name, style, wantStyle)
				}
				w.SetTitleBarDirection(true)
				wantRTL := tc.area
				wantRTL.LeftInset, wantRTL.RightInset = wantRTL.RightInset, wantRTL.LeftInset
				left, right, style = bar.DrawnControls()
				if got := bar.TitleBarArea(); got != wantRTL || !slices.Equal(left, tc.right) || len(right) != 0 ||
					len(left) != 0 && style != wantStyle {
					t.Errorf("%s RTL: area %+v, controls %v / %v (%v), want area %+v and controls %v / []",
						tc.name, got, left, right, style, wantRTL, tc.right)
				}
				l, r := bar.NativeControlBounds()
				if l != (platform.Rect{}) || r != (platform.Rect{}) {
					t.Errorf("%s: native control bounds %v, %v", tc.name, l, r)
				}
				w.Close()
			})
		}
	})
}

func clientOnScreen(w *window) rect {
	c := clientRect(w.hwnd)
	var origin point
	call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
	return rect{origin.x, origin.y, origin.x + c.width(), origin.y + c.height()}
}

func sendHitTest(w *window, pt point) uintptr {
	return sendMessage(w.hwnd, wmNCHitTest, 0, uintptr(uint16(pt.x))|uintptr(uint16(pt.y))<<16)
}

func TestWin32OverlayGeometryAndHitTest(t *testing.T) {
	runHarness(t, func(h *harness) {
		opts := platform.WindowOptions{
			Title: "Overlay geometry", Width: 420, Height: 230, Resizable: true, TitleBar: platform.TitleBarOverlay,
			MinWidth: 420, MinHeight: 230,
		}
		r := &recorder{}
		w := h.open(opts, r)
		h.place(w, 100, 100)

		h.do(func() {
			screen, client := windowRect(w.hwnd), clientOnScreen(w)
			if screen.top != client.top || screen.left >= client.left || screen.right <= client.right || screen.bottom <= client.bottom {
				t.Errorf("restored outer %v, client %v: expected only left, right and bottom borders", screen, client)
			}
			s := w.scale()
			if client.width() != physical(opts.Width, s) || client.height() != physical(opts.Height, s) {
				t.Errorf("client %v, want %v × %v physical pixels", client, physical(opts.Width, s), physical(opts.Height, s))
			}
			if width, height, _ := w.Size(); !near(width, opts.Width) || !near(height, opts.Height) {
				t.Errorf("Size = %v × %v, want %v × %v logical pixels", width, height, opts.Width, opts.Height)
			}
			var limits minMaxInfo
			sendMessage(w.hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&limits)))
			if limits.minTrackSize != (point{screen.width(), screen.height()}) {
				t.Errorf("minimum outer dimensions %v for client %v, want %v", limits.minTrackSize, client, screen)
			}

			w.SetTitleBarDirection(true)
			r.regionAt = func(float32, float32) platform.WindowRegion {
				t.Error("resize hit queried the handler")
				return platform.WindowRegionClient
			}
			x, y := (screen.left+screen.right)/2, (screen.top+screen.bottom)/2
			for _, tc := range []struct {
				pt   point
				want uintptr
			}{
				{point{x, screen.top + 1}, htTop},
				{point{screen.left + 1, screen.top + 1}, htTopLeft},
				{point{screen.right - 2, screen.top + 1}, htTopRight},
				{point{screen.left + 1, y}, htLeft},
				{point{screen.right - 2, y}, htRight},
				{point{x, screen.bottom - 2}, htBottom},
			} {
				if got := sendHitTest(w, tc.pt); got != tc.want {
					t.Errorf("restored hit at %v = %d, want %d", tc.pt, got, tc.want)
				}
			}

			for _, tc := range []struct {
				region platform.WindowRegion
				want   uintptr
			}{
				{platform.WindowRegionClient, htClient},
				{platform.WindowRegionMove, htCaption},
				{platform.WindowRegionMinimize, htMinButton},
				{platform.WindowRegionMaximize, htMaxButton},
				{platform.WindowRegionClose, htClose},
			} {
				var queried bool
				r.regionAt = func(x, y float32) platform.WindowRegion {
					queried = true
					if !near(x, 170) || !near(y, 22) {
						t.Errorf("WindowRegionAt(%v, %v), want logical point (170, 22)", x, y)
					}
					return tc.region
				}
				pt := point{client.left + physical(170, s), client.top + physical(22, s)}
				if got := sendHitTest(w, pt); !queried || got != tc.want {
					t.Errorf("hit at %v = %d, want %d, queried handler %v", pt, got, tc.want, queried)
				}
			}
			r.regionAt = nil

			area, changes := w.TitleBarArea(), r.titleBarChanges
			w.ToggleMaximize()
			if !w.Maximized() || w.TitleBarArea() != area || r.titleBarChanges <= changes {
				t.Errorf("maximize: state %v, area %+v, notifications %d (was %d)", w.Maximized(), w.TitleBarArea(), r.titleBarChanges, changes)
			}
			m := call(procMonitorFromWindow, w.hwnd, monitorNearest)
			mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
			client = clientOnScreen(w)
			if call(procGetMonitorInfoW, m, uintptr(unsafe.Pointer(&mi))) == 0 || client.intersect(mi.work) != client {
				t.Errorf("maximized client %v is outside work area %v", client, mi.work)
			}
			r.regionAt = func(float32, float32) platform.WindowRegion { return platform.WindowRegionMove }
			for _, x := range []int32{client.left, (client.left + client.right) / 2, client.right - 1} {
				pt := point{x, client.top}
				if got := sendHitTest(w, pt); got != htCaption {
					t.Errorf("maximized hit at %v = %d, want HTCAPTION", pt, got)
				}
			}
			r.regionAt = nil

			changes = r.titleBarChanges
			w.ToggleMaximize()
			if w.Maximized() || w.TitleBarArea() != area || r.titleBarChanges <= changes {
				t.Errorf("restore: state %v, area %+v, notifications %d (was %d)", w.Maximized(), w.TitleBarArea(), r.titleBarChanges, changes)
			}

			// Exercise the DPI message even on a single-monitor VM.
			dpi := w.dpi
			higher := dpi * 3 / 2
			s = scaleForDPI(higher)
			outer := rect{right: physical(opts.Width, s), bottom: physical(opts.Height, s)}
			call(procAdjustWindowRectExForDpi, uintptr(unsafe.Pointer(&outer)), w.style, 0, 0, uintptr(higher))
			suggested := rect{screen.left, screen.top, screen.left + outer.width(), screen.top + outer.bottom}
			changes = r.titleBarChanges
			sendMessage(w.hwnd, wmDPIChanged, uintptr(higher|higher<<16), uintptr(unsafe.Pointer(&suggested)))
			sendMessage(w.hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&limits)))
			if windowRect(w.hwnd) != suggested || limits.minTrackSize != (point{suggested.width(), suggested.height()}) {
				t.Errorf("DPI %d: outer %v, minimum %v, want %v", higher, windowRect(w.hwnd), limits.minTrackSize, suggested)
			}
			if w.TitleBarArea() != area || r.titleBarChanges <= changes {
				t.Errorf("DPI %d: area %+v, notifications %d (was %d)", higher, w.TitleBarArea(), r.titleBarChanges, changes)
			}
			sendMessage(w.hwnd, wmDPIChanged, uintptr(dpi|dpi<<16), uintptr(unsafe.Pointer(&screen)))
		})

		// Negative screen coordinates must be sign-extended before converting
		// to client coordinates. Sending the message lets a single-monitor
		// configuration exercise part of the window outside its display.
		h.place(w, -90, -60)
		h.do(func() {
			client, s := clientOnScreen(w), w.scale()
			pt := point{client.left + physical(30, s), client.top + physical(20, s)}
			if pt.x >= 0 || pt.y >= 0 {
				t.Errorf("test window did not reach negative screen coordinates: %v", pt)
			}
			r.regionAt = func(x, y float32) platform.WindowRegion {
				if !near(x, 30) || !near(y, 20) {
					t.Errorf("WindowRegionAt(%v, %v), want logical point (30, 20)", x, y)
				}
				return platform.WindowRegionMove
			}
			if got := sendHitTest(w, pt); got != htCaption {
				t.Errorf("hit at negative screen point %v = %d, want HTCAPTION", pt, got)
			}
			r.regionAt = nil
		})
	})
}

func TestWin32OverlayPointer(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{regionAt: func(x, y float32) platform.WindowRegion {
			if y >= 32 || x < 0 || x >= 420 {
				return platform.WindowRegionClient
			}
			switch {
			case x >= 374:
				return platform.WindowRegionClose
			case x >= 328:
				return platform.WindowRegionMaximize
			case x >= 282:
				return platform.WindowRegionMinimize
			default:
				return platform.WindowRegionMove
			}
		}}
		w := h.open(platform.WindowOptions{Title: "Overlay pointer", Width: 420, Height: 230, Resizable: true, TitleBar: platform.TitleBarOverlay}, r)
		h.place(w, 100, 100)
		h.activate(w)

		dump := func() string {
			var cursor point
			call(procGetCursorPos, uintptr(unsafe.Pointer(&cursor)))
			return fmt.Sprintf("pointer at %v over %s, events %+v; %s", cursor, describe(windowFromPoint(cursor)), r.pointers, h.threadState())
		}
		move := func(x, y float32) {
			h.moveTo(h.screen(w, x, y))
			h.waitFor(fmt.Sprintf("move to (%.0f, %.0f)", x, y), func() bool {
				e := lastPointer(r)
				return e.Phase == platform.PointerMove && near(e.X, x) && near(e.Y, y)
			}, dump)
		}
		h.moveTo(outside)
		move(60, 60)
		h.do(func() { r.pointers = nil })
		move(60, 22)  // client to caption
		move(61, 60)  // caption back to client
		move(300, 22) // client to a drawn button
		h.do(func() {
			for _, e := range r.pointers {
				if e.Phase == platform.PointerLeave {
					t.Errorf("leave while crossing the client and non-client boundary: %s", dump())
					break
				}
			}
		})

		defer h.button(platform.PointerButtonPrimary, false)
		for _, x := range []float32{300, 350, 395} {
			move(x, 22)
			h.do(func() { r.pointers = nil })
			h.button(platform.PointerButtonPrimary, true)
			h.waitFor(fmt.Sprintf("caption button down at x %.0f", x), func() bool {
				return slices.Equal(buttonLog(r.pointers), []string{"down1x1"}) && call(procGetCapture) == w.hwnd
			}, dump)
			if x == 300 {
				h.moveTo(outside)
				h.waitFor("move under caption button capture", func() bool {
					e := lastPointer(r)
					return e.Phase == platform.PointerMove && e.X < 0 && e.Y < 0
				}, dump)
			}
			h.button(platform.PointerButtonPrimary, false)
			h.waitFor("caption button up", func() bool {
				return len(buttonLog(r.pointers)) >= 2 && call(procGetCapture) == 0
			}, dump)
			if x == 300 {
				h.waitFor("leave after release outside the window", func() bool {
					return lastPointer(r).Phase == platform.PointerLeave
				}, dump)
			}
			h.do(func() {
				if got := buttonLog(r.pointers); !slices.Equal(got, []string{"down1x1", "up1x1"}) {
					t.Errorf("button at x %.0f: events %v", x, got)
				}
				for _, e := range r.pointers {
					switch e.Phase {
					case platform.PointerDown:
						if !near(e.X, x) || !near(e.Y, 22) {
							t.Errorf("button at x %.0f: down at (%v, %v)", x, e.X, e.Y)
						}
					case platform.PointerUp:
						if x == 300 && (e.X >= 0 || e.Y >= 0) || x != 300 && (!near(e.X, x) || !near(e.Y, 22)) {
							t.Errorf("button at x %.0f: release at (%v, %v)", x, e.X, e.Y)
						}
					}
				}
				if call(procIsIconic, w.hwnd) != 0 || w.Maximized() || r.closeRequests != 0 {
					t.Error("caption buttons invoked native window commands")
				}
			})
		}

		move(80, 22)
		h.do(func() { r.pointers = nil })
		h.click(platform.PointerButtonSecondary)
		h.waitFor("caption right click", func() bool { return len(buttonLog(r.pointers)) >= 2 }, dump)
		h.do(func() {
			if got := buttonLog(r.pointers); !slices.Equal(got, []string{"down2x1", "up2x1"}) || h.menuMode() {
				t.Errorf("caption right click: events %v, native menu open %v", got, h.menuMode())
			}
		})
		h.moveTo(outside)
		h.waitFor("leave from caption", func() bool { return lastPointer(r).Phase == platform.PointerLeave }, dump)
	})
}

func TestWin32OverlayDragAndDoubleClick(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{regionAt: func(_, y float32) platform.WindowRegion {
			if y < 32 {
				return platform.WindowRegionMove
			}
			return platform.WindowRegionClient
		}}
		w := h.open(platform.WindowOptions{Title: "Overlay drag", Width: 300, Height: 180, Resizable: true, TitleBar: platform.TitleBarOverlay}, r)
		h.place(w, 100, 100)
		h.do(func() {
			// Keep other windows off the caption if the window loses the
			// foreground during the mouse-only test (see ensureForeground).
			call(procSetWindowPos, w.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		})
		h.activate(w)
		var initial rect
		h.do(func() { initial = windowRect(w.hwnd) })

		moveToCaption := func(x float32) point {
			pt := h.screen(w, x, 20)
			h.moveTo(pt)
			h.waitFor("pointer over the caption", func() bool {
				e := lastPointer(r)
				return e.Phase == platform.PointerMove && near(e.X, x) && near(e.Y, 20)
			}, h.threadState)
			return pt
		}
		start := moveToCaption(90)
		h.ensureForeground(w)
		h.button(platform.PointerButtonPrimary, true)
		defer h.button(platform.PointerButtonPrimary, false)
		h.moveTo(point{start.x + 60, start.y + 30})
		if !h.poll(5*time.Second, func() bool { return w.inSizeMove }) {
			var held bool
			h.do(func() { held = holdsForeground(w) })
			if held {
				h.fatalf("timed out waiting for caption move loop\n%s", h.threadState())
			}
			// The press went elsewhere because the window lost the
			// foreground before it arrived (see ensureForeground). This
			// test is about the move loop, so press once more in front.
			t.Logf("no caption move loop and the window lost the foreground; pressing again; %s", h.threadState())
			keepTrace()
			h.button(platform.PointerButtonPrimary, false)
			h.activate(w)
			start = moveToCaption(90)
			h.button(platform.PointerButtonPrimary, true)
			h.moveTo(point{start.x + 60, start.y + 30})
			h.waitFor("caption move loop after pressing again", func() bool { return w.inSizeMove }, h.threadState)
		}
		h.do(w.RequestFrame)
		h.waitFor("frame inside the caption move loop", func() bool { return w.inSizeMove && len(r.frames) > 0 })
		h.moveTo(point{start.x + 90, start.y + 40})
		h.button(platform.PointerButtonPrimary, false)
		h.waitFor("moved window", func() bool { return !w.inSizeMove && windowRect(w.hwnd) != initial })

		moveToCaption(140)
		// DefWindowProc captures the first press for drag detection. Let
		// it finish tracking that click before injecting the next press.
		doubleClickTime := time.Duration(call(procGetDoubleClickTime)) * time.Millisecond
		gap := min(35*time.Millisecond, doubleClickTime/5)
		h.button(platform.PointerButtonPrimary, true)
		time.Sleep(gap)
		h.button(platform.PointerButtonPrimary, false)
		if !h.poll(doubleClickTime/2, func() bool { return call(procGetCapture) == 0 }) {
			h.fatalf("caption kept the capture after the first click")
		}
		time.Sleep(gap)
		h.click(platform.PointerButtonPrimary)
		h.waitFor("caption double-click maximized the window", w.Maximized, h.threadState)
		h.do(func() {
			if got := buttonLog(r.pointers); len(got) != 0 {
				t.Errorf("native caption left-button events forwarded to UI: %v", got)
			}
		})
	})
}

func TestWin32OverlayMenuPolicy(t *testing.T) {
	runHarness(t, func(h *harness) {
		opts := platform.WindowOptions{Width: 420, Height: 180, Hidden: true, TitleBar: platform.TitleBarOverlay}
		first := h.open(opts, &recorder{})
		assertNoMenu := func(w *window) {
			if menu := call(testGetMenu, w.hwnd); menu != 0 || w.HasNativeMenuBar() {
				t.Errorf("Overlay menu policy: HMENU %#x, HasNativeMenuBar %v", menu, w.HasNativeMenuBar())
			}
		}
		h.do(func() {
			assertNoMenu(first)
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{{ID: "open", Title: "Open"}}}}, nil)
			assertNoMenu(first)
		})
		second := h.open(opts, &recorder{})
		h.do(func() { assertNoMenu(second) })
	})
}

func TestWin32OverlaySystemMenu(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "Overlay system menu", Width: 300, Height: 180, Resizable: true, TitleBar: platform.TitleBarOverlay}, r)
		h.place(w, 100, 100)
		h.activate(w)

		show := func() uintptr {
			h.p.Post(func() { w.TitleBarGesture(platform.TitleBarSecondaryClick, 50, 20) })
			return h.waitWindow("Overlay system menu", classMenu, 0)
		}
		checkCommands := func(maximized bool) {
			const (
				restore  = 0xf120
				move     = 0xf010
				size     = 0xf000
				minimize = 0xf020
				maximize = 0xf030
				byCmd    = 0
				disabled = 3 // MF_GRAYED | MF_DISABLED
			)
			menu := call(procGetSystemMenu, w.hwnd, 0)
			for command, want := range map[uintptr]bool{
				restore: maximized, move: !maximized, size: !maximized, minimize: true, maximize: !maximized,
			} {
				state := call(procGetMenuState, menu, command, byCmd)
				if got := state&disabled == 0; got != want || uint32(state) == ^uint32(0) {
					t.Errorf("menu command %#x: state %#x, want enabled %v", command, state, want)
				}
			}
		}

		popup := show()
		h.do(func() {
			checkCommands(false)
			r.onFrame = func() {
				if !h.menuMode() {
					t.Error("frame was delivered after the native menu loop")
				}
			}
			w.RequestFrame()
		})
		h.waitFor("frame while the system menu is open", func() bool { return len(r.frames) > 0 })
		var closeItem rect
		h.do(func() {
			const closeCommand = 0xf060 // SC_CLOSE
			menu := sendMessage(popup, mnGetHMenu, 0, 0)
			for i := range int(int32(call(procGetMenuItemCount, menu))) {
				if call(testGetMenuItemID, menu, uintptr(i))&0xfff0 == closeCommand {
					call(testGetMenuItemRect, 0, menu, uintptr(i), uintptr(unsafe.Pointer(&closeItem)))
					break
				}
			}
		})
		if closeItem.width() <= 0 || closeItem.height() <= 0 {
			h.fatalf("system menu Close command has no clickable rectangle: %v", closeItem)
		}
		h.moveTo(point{(closeItem.left + closeItem.right) / 2, (closeItem.top + closeItem.bottom) / 2})
		h.click(platform.PointerButtonPrimary)
		h.waitFor("system Close command", func() bool { return r.closeRequests == 1 }, h.threadState)
		h.do(func() {
			r.onFrame = nil
			w.ToggleMaximize()
		})
		show()
		h.do(func() { checkCommands(true) })
		h.press(vkEscape)
		h.waitFor("system menu dismissal", func() bool { return !h.menuMode() })
		h.sentinel(r)
	})
}

func TestWin32OverlayAlt(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{consume: map[string]bool{"x": true, "alt": true}}
		w := h.open(platform.WindowOptions{Title: "Overlay Alt", Width: 300, Height: 180, TitleBar: platform.TitleBarOverlay}, r)
		h.place(w, 100, 100)
		h.activate(w)
		// Activation may restore the system's previous input layout for this
		// window. Select the test layout once the window has the focus.
		h.useLayout(layoutUS)
		h.press(vkF12)
		if !h.poll(time.Second, r.f12Released) {
			var sawF12 bool
			h.do(func() {
				sawF12 = slices.ContainsFunc(r.keys, func(e platform.KeyEvent) bool { return e.Key == "f12" })
			})
			if sawF12 {
				h.fatalf("startup F12 press reached the window without its release; %s", h.threadState())
			}
			// Retry the neutral probe if the desktop swallowed both
			// messages. The actual Alt gestures are each sent once.
			t.Logf("startup F12 did not reach the test window; refocusing; %s", h.threadState())
			keepTrace()
			h.activate(w)
			h.useLayout(layoutUS)
			h.sentinel(r)
		}

		// layout is the keyboard layout the checks expect; activating the
		// window again may switch it back to the system's previous one.
		layout := layoutUS
		useLayout := func(id string) { layout = id; h.useLayout(id) }
		check := func(label string, want []string, input func()) {
			for attempt := 1; ; attempt++ {
				if h.ensureForeground(w) {
					h.useLayout(layout)
				}
				h.do(func() { r.keys = nil })
				input()
				if h.sentinelOrLost(w, r) {
					break
				}
				// The keys after the switch went to the other window:
				// repeat the step once with the test window in front.
				if attempt == 2 {
					h.fatalf("%s: the test window lost the foreground during the step again; %s", label, h.threadState())
				}
				t.Logf("%s: the test window lost the foreground during the step; repeating it; %s", label, h.threadState())
				keepTrace()
			}
			h.do(func() {
				var altAndF10 []platform.KeyEvent
				for _, e := range r.keys {
					if e.Key == "alt" || e.Key == "f10" {
						altAndF10 = append(altAndF10, e)
					}
				}
				if got := keyLog(altAndF10); !slices.Equal(got, want) || h.menuMode() {
					t.Errorf("%s: Alt/F10 events %v, want %v; all keys %v, menu mode %v", label, got, want, keyLog(r.keys), h.menuMode())
				}
			})
		}
		check("standalone Alt", []string{"+alt"}, func() { h.press(vkLMenu) })
		check("right Alt on the US layout", []string{"+alt"}, func() { h.press(vkRMenu) })
		check("unhandled Alt+letter", nil, func() { h.press('Y', vkLMenu) })
		check("handled Alt+letter", nil, func() { h.press('X', vkLMenu) })
		h.moveTo(h.screen(w, 60, 60))
		check("Alt+click", nil, func() {
			h.send(keyInput(vkLMenu, true), mouseRecord(mouseLeftDown, 0), mouseRecord(mouseLeftUp, 0), keyInput(vkLMenu, false))
		})
		check("Alt+numpad", nil, func() {
			six, five := uint16(vkNumpad0+6), uint16(vkNumpad0+5)
			h.send(keyInput(vkLMenu, true), keyInput(six, true), keyInput(six, false),
				keyInput(five, true), keyInput(five, false), keyInput(vkLMenu, false))
		})
		const altContext = 1 << 29
		check("IME processed key", nil, func() {
			h.send(keyInput(vkLMenu, true))
			h.waitFor("Alt held during IME input", func() bool { return keyDown(vkMenu) })
			h.do(func() { sendMessage(w.hwnd, wmSysKeyDown, vkProcess, altContext) })
			h.send(keyInput(vkLMenu, false))
		})
		check("orphan Alt release", nil, func() {
			h.do(func() { sendMessage(w.hwnd, wmSysKeyUp, vkMenu, 1<<31|kfRepeat|altContext) })
		})
		check("unhandled F10", []string{"+f10", "-f10"}, func() { h.press(vkF10) })
		h.do(func() { r.consume["f10"] = true })
		check("handled F10", []string{"+f10", "-f10"}, func() { h.press(vkF10) })

		if !onWine() {
			useLayout(layoutDE)
			check("AltGr", nil, func() { h.press(vkRMenu) })
			check("AltGr+Q", nil, func() { h.press('Q', vkRMenu) })
			useLayout(layoutUS)

			otherRecorder := &recorder{}
			other := h.open(platform.WindowOptions{Title: "Another top-level window", Width: 200, Height: 120}, otherRecorder)
			h.activate(other)
			h.activate(w)
			useLayout(layoutUS)
			h.do(func() { otherRecorder.keys = nil })
			check("Alt+Tab followed by an orphaned Alt release", nil, func() {
				h.send(keyInput(vkLMenu, true))
				h.press(vkTab)
				time.Sleep(100 * time.Millisecond) // Let Explorer process Tab before accepting the switch.
				h.send(keyInput(vkLMenu, false))
				h.waitFor("Alt+Tab switched away", func() bool {
					return !w.focused && call(procGetForegroundWindow) != w.hwnd
				}, h.threadState)

				// The shell may choose the console as the next window.
				// Return to our window while Alt is already held, so it
				// receives the release without receiving the press.
				h.send(keyInput(vkLMenu, true))
				defer h.send(keyInput(vkLMenu, false))
				time.Sleep(50 * time.Millisecond)
				h.do(w.Activate)
				h.waitFor("focus restored with Alt held", func() bool {
					return w.focused && call(procGetForegroundWindow) == w.hwnd
				}, h.threadState)
			})
			useLayout(layoutUS)
			h.do(func() {
				if keys := keyLog(otherRecorder.keys); slices.Contains(keys, "+alt") {
					t.Errorf("Alt+Tab switch reported standalone Alt to the second window: %v", keys)
				}
			})
		}
		check("standalone Alt after other gestures", []string{"+alt"}, func() { h.press(vkLMenu) })
		h.press(vkSpace, vkLMenu)
		h.waitWindow("Alt+Space system menu", classMenu, 0)
		h.press(vkEscape)
		h.waitFor("Alt+Space popup dismissal", func() bool { return h.threadWindow(classMenu, 0) == 0 }, h.threadState)
		if h.menuMode() {
			// Escape may leave the native menu focused on the system icon.
			h.press(vkEscape)
		}
		h.waitFor("Alt+Space menu dismissal", func() bool { return !h.menuMode() }, h.threadState)
		// Windows can activate the other top-level window on dismissal.
		// Deliver the sentinel to the recorder that this test is reading.
		h.activate(w)
		h.sentinel(r)
	})
}
