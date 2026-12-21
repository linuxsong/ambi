//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestX11ReadTitleBarSettings(t *testing.T) {
	got := readTitleBarSettings(encodeXSettings(binary.LittleEndian,
		xsetting{"Gtk/DecorationLayout", ""},
		xsetting{"Gtk/TitlebarDoubleClick", "toggle-maximize-horizontally"},
		xsetting{"Gtk/TitlebarMiddleClick", "lower"},
		xsetting{"Gtk/TitlebarRightClick", "minimize"},
	))
	want := linuxdesktop.TitleBarSettings{
		HasLayout:   true,
		DoubleClick: linuxdesktop.TitleBarActionToggleMaximize,
		MiddleClick: linuxdesktop.TitleBarActionLower,
		RightClick:  linuxdesktop.TitleBarActionMinimize,
	}
	if got != want {
		t.Errorf("XSETTINGS = %+v, want %+v", got, want)
	}
}

func TestX11TitleBarFullscreenControls(t *testing.T) {
	p := &plat{titleBarSettings: linuxdesktop.TitleBarSettings{
		HasLayout: true, Layout: "maximize,minimize:close,maximize,maximize",
	}}
	r := &chromeRecorder{}
	w := &window{p: p, h: r, resizable: true, decoration: &windowDecoration{height: platform.LinuxTitleBarTallHeight}}
	w.updateDecorationControls()
	check := func(left, right []platform.WindowControl) {
		t.Helper()
		l, r, style := w.DrawnControls()
		if !slices.Equal(l, left) || !slices.Equal(r, right) || style != platform.WindowControlStyleGNOME {
			t.Fatalf("controls = %v / %v, style %v, want %v / %v, GNOME", l, r, style, left, right)
		}
		want := platform.TitleBarArea{Height: platform.LinuxTitleBarTallHeight}
		if !w.decoration.placeControls {
			want.LeftInset = float32(len(left)) * style.ButtonWidth()
			want.RightInset = float32(len(right)) * style.ButtonWidth()
		}
		if got := w.TitleBarArea(); got != want {
			t.Fatalf("TitleBarArea = %+v, want %+v", got, want)
		}
	}
	minimize, maximize, closeButton := platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose
	left, right := []platform.WindowControl{maximize, minimize}, []platform.WindowControl{closeButton, maximize, maximize}
	check(left, right)
	w.observed.wmFullscreen = true
	w.syncDerivedState(false)
	check([]platform.WindowControl{minimize}, []platform.WindowControl{closeButton})
	w.SetTitleBarDirection(true)
	check([]platform.WindowControl{closeButton}, []platform.WindowControl{minimize})
	w.decoration.placeControls = true
	check([]platform.WindowControl{closeButton}, []platform.WindowControl{minimize})
	w.decoration.placeControls = false
	w.observed.wmFullscreen = false
	w.syncDerivedState(false)
	check(right, left)
	if r.changes != 2 {
		t.Fatalf("TitleBarChanged called %d times, want 2", r.changes)
	}
}

func TestX11TitleBarFallback(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("requires a private X server without a window manager")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		opts := platform.WindowOptions{TitleBar: platform.TitleBarOverlay, Resizable: true}
		assertFallback := func() {
			w := h.open(opts, &recorder{})
			h.do(func() {
				left, right, _ := w.DrawnControls()
				if w.TitleBarArea() != (platform.TitleBarArea{}) || len(left)+len(right) != 0 || w.WindowDecoration().Border {
					t.Errorf("Overlay did not fall back: area %+v, controls %v / %v, decoration %+v",
						w.TitleBarArea(), left, right, w.WindowDecoration())
				}
			})
			if _, typ := tx.property(w.id, p.atoms.motifWMHints); typ != 0 {
				t.Error("fallback window advertised _MOTIF_WM_HINTS")
			}
			h.do(w.Close)
		}
		assertFallback()

		owner := tx.wmSupportWindow(p, p.atoms.netWMMoveResize)
		defer tx.clearWMSupport(p)
		tx.x.destroyWindow(tx.dpy, owner)
		tx.sync()
		assertFallback() // stale supporting window and a live _NET_SUPPORTED

		tx.wmSupportWindow(p, p.atoms.gtkWindowMenu)
		assertFallback() // valid supporting window, no _NET_WM_MOVERESIZE
	})
}

func TestX11TitleBarMenuMessage(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("advertises test window-manager capabilities on a private X server")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		tx.wmSupportWindow(p, p.atoms.netWMMoveResize, p.atoms.gtkWindowMenu)
		defer tx.clearWMSupport(p)
		tx.x.selectInput(tx.dpy, tx.root, maskSubstructureNotify)
		r := &chromeRecorder{}
		w := h.open(platform.WindowOptions{TitleBar: platform.TitleBarOverlay, Width: 300, Height: 200, Resizable: true}, r)
		h.do(func() { r.w = w })
		x, y := tx.origin(w.id)
		clickX, clickY := x+80, y+20
		tx.motion(clickX, clickY)
		tx.click(3)

		var message xClientMessageEvent
		h.waitFor("window menu client message", func() bool {
			var ev xEvent
			for tx.x.checkTypedEvent(tx.dpy, evClientMessage, &ev) != 0 {
				e := eventAs[xClientMessageEvent](&ev)
				if e.MessageType == p.atoms.gtkWindowMenu {
					message = *e
					return true
				}
			}
			return false
		})
		t.Logf("menu message device %d", message.Data[0])
		if message.Window != w.id || message.Format != 32 || message.Data[1] != int64(clickX) || message.Data[2] != int64(clickY) {
			t.Errorf("window menu message = %+v, want window %v at (%v, %v)", message, w.id, clickX, clickY)
		}
	})
}

func TestX11TitleBarWithWM(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") != "1" {
		t.Skip("requires Openbox on the private X server (scripts/linux/x11-test.sh)")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		h.do(func() {
			supported := p.windowManagerSupport()
			for _, atom := range []uint64{p.atoms.netWMMoveResize, p.atoms.netWMState,
				p.atoms.netMaximizedHorz, p.atoms.netMaximizedVert, p.atoms.netFullscreen} {
				if !slices.Contains(supported, atom) {
					t.Errorf("Openbox did not advertise atom %#x", atom)
				}
			}
			t.Logf("WM advertises _NET_WM_MOVERESIZE, maximize and fullscreen; _GTK_SHOW_WINDOW_MENU=%v",
				slices.Contains(supported, p.atoms.gtkWindowMenu))
		})
		const winWidth, winHeight = 320, 220
		r := &chromeRecorder{}
		opts := platform.WindowOptions{TitleBar: platform.TitleBarOverlay, Width: winWidth, Height: winHeight, Resizable: true}
		w := h.open(opts, r)
		h.do(func() {
			r.w = w
			if w.decoration == nil {
				t.Error("X11 Overlay did not enable client-side decorations")
			}
		})
		if t.Failed() {
			return
		}
		two := &chromeRecorder{}
		standard := h.open(platform.WindowOptions{Width: winWidth, Height: winHeight, Resizable: true}, two)
		verifyFrames := func() bool {
			prop := tx.x.internAtom(tx.dpy, "_NET_FRAME_EXTENTS", 0)
			csd, csdType := tx.property(w.id, prop)
			ssd, ssdType := tx.property(standard.id, prop)
			return csdType == xaCardinal && ssdType == xaCardinal &&
				slices.Equal(longs(csd), []int64{0, 0, 0, 0}) && len(ssd) == 32 && longs(ssd)[2] > 0
		}
		h.waitFor("different frame extents on Overlay and Standard", verifyFrames)
		if data, typ := tx.property(w.id, p.atoms.motifWMHints); typ != p.atoms.motifWMHints ||
			!slices.Equal(longs(data), []int64{2, 0, 0, 0, 0}) {
			t.Errorf("Overlay _MOTIF_WM_HINTS = %v (type %v)", longs(data), typ)
		}
		if _, typ := tx.property(standard.id, p.atoms.motifWMHints); typ != 0 {
			t.Error("Standard overrides Motif decorations")
		}
		h.do(func() { standard.Close() })

		owner, writeSettings := tx.titleBarSettings(p, "minimize:close,maximize", "minimize")
		h.waitFor("initial XSETTINGS on the Overlay window", func() bool { return p.xsettingsOwner == owner && r.changes == 1 })
		assertChrome := func(left, right []platform.WindowControl, height float32, border bool) {
			h.do(func() {
				gotLeft, gotRight, style := w.DrawnControls()
				if !slices.Equal(gotLeft, left) || !slices.Equal(gotRight, right) || style != platform.WindowControlStyleGNOME {
					t.Errorf("controls = %v / %v (%v), want %v / %v (GNOME)", gotLeft, gotRight, style, left, right)
				}
				width := platform.WindowControlStyleGNOME.ButtonWidth()
				want := platform.TitleBarArea{Height: height, LeftInset: float32(len(left)) * width, RightInset: float32(len(right)) * width}
				if got := w.TitleBarArea(); got != want {
					t.Errorf("title bar area = %+v, want %+v", got, want)
				}
				if w.WindowDecoration().Border != border {
					t.Errorf("border = %v, want %v", w.WindowDecoration().Border, border)
				}
				if two.changes != 0 {
					t.Error("Standard window received a decoration update")
				}
			})
		}
		min, max, closeButton := platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose
		assertChrome([]platform.WindowControl{min}, []platform.WindowControl{closeButton, max}, platform.LinuxTitleBarStandardHeight, true)
		h.do(func() { w.SetTitleBarDirection(true) })
		assertChrome([]platform.WindowControl{closeButton, max}, []platform.WindowControl{min}, platform.LinuxTitleBarStandardHeight, true)
		writeSettings("close,minimize:maximize", "minimize")
		h.waitFor("live button layout change", func() bool { return r.changes == 2 })
		assertChrome([]platform.WindowControl{max}, []platform.WindowControl{closeButton, min}, platform.LinuxTitleBarStandardHeight, true)
		h.do(func() { w.SetTitleBarDirection(false) })
		assertChrome([]platform.WindowControl{closeButton, min}, []platform.WindowControl{max}, platform.LinuxTitleBarStandardHeight, true)

		// A fixed window skips maximize. App-placed controls do not reserve
		// insets, and a custom height below Standard is clamped.
		h.do(func() {
			placed := opts
			placed.Resizable, placed.Hidden, placed.PlaceWindowControls = false, true, true
			placed.TitleBarHeight, placed.TitleBarCustomHeight = platform.TitleBarHeightTall, 10
			pw, err := p.NewWindow(placed, &recorder{})
			if err != nil {
				t.Error(err)
				return
			}
			child := pw.(*window)
			left, right, _ := child.DrawnControls()
			if want := (platform.TitleBarArea{Height: platform.LinuxTitleBarStandardHeight}); child.TitleBarArea() != want ||
				!slices.Equal(left, []platform.WindowControl{closeButton, min}) || len(right) != 0 || child.resizeEdgeAt(1, 1) != 0 {
				t.Errorf("app placement on a fixed window: area %+v, controls %v / %v", child.TitleBarArea(), left, right)
			}
			pw.Close()

			placed.TitleBarCustomHeight = 0
			pw, err = p.NewWindow(placed, &recorder{})
			if err != nil {
				t.Error(err)
				return
			}
			if got := pw.(*window).TitleBarArea().Height; got != platform.LinuxTitleBarTallHeight {
				t.Errorf("Tall height = %v", got)
			}
			pw.Close()
		})
		h.testTitleBarDrag(w, r)
		h.testTitleBarResize(w, r)

		doubleClick := func(want int) {
			h.pointAt(w, r, 100, 20)
			tx.click(primaryXButton)
			tx.click(primaryXButton)
			h.waitFor("double click in the drag region", func() bool { return r.doubleClicks == want })
		}
		doubleClick(1)
		h.waitFor("minimize action to unmap the window", func() bool { return !w.isMapped() })
		h.do(w.Activate)
		h.waitFor("restore the minimized window", func() bool { return w.isMapped() })
		// The next double click must start a fresh sequence.
		h.do(func() { w.clicks.reset() })
		writeSettings("close,minimize:maximize", "none")
		h.waitFor("live double-click setting change", func() bool { return p.titleBarSettings.DoubleClick == linuxdesktop.TitleBarActionNone })
		doubleClick(2)
		h.do(func() {
			if !w.isMapped() || w.Maximized() {
				t.Error("disabled double-click action changed window state")
			}
		})

		h.do(w.ToggleMaximize)
		h.waitFor("_NET_WM_STATE maximized", func() bool { return w.Maximized() })
		h.do(func() {
			if w.WindowDecoration().Border || w.resizeEdgeAt(1, w.logical(int32(w.currentSize.h))-1) != 0 {
				t.Error("maximized window kept resize edge or border")
			}
			w.ToggleMaximize()
		})
		h.waitFor("restore border", func() bool { return !w.Maximized() && w.WindowDecoration().Border })
		h.do(func() {
			w.sendWindowManagerMessage(p.atoms.netWMState, [5]int64{1, int64(p.atoms.netFullscreen), 0, 1})
		})
		h.waitFor("fullscreen state and no border", func() bool {
			return w.decoration.fullscreen && !w.WindowDecoration().Border && w.resizeEdgeAt(1, 1) == 0
		})
	})
}

func (h *harness) testTitleBarDrag(w *window, r *chromeRecorder) {
	h.t.Helper()
	tx := h.tx
	x, y := tx.origin(w.id)
	startX, startY := x+100, y+20
	h.pointAt(w, r, 100, 20)
	tx.button(primaryXButton, true)
	defer h.releaseWMGrab()
	h.waitFor("primary press arms move", func() bool { return r.moveArmed })
	tx.motion(startX+16, startY+12)
	h.waitFor("threshold activates system move", func() bool { return w.decoration.moveResize })
	const minDistance = 20
	tries := int32(0)
	h.waitFor("window manager moves the window", func() bool {
		tries++
		tx.motion(startX+56+tries%8, startY+42)
		wx, wy := tx.origin(w.id)
		return wx-x >= minDistance && wy-y >= minDistance
	}, func() string {
		wx, wy := tx.origin(w.id)
		return fmt.Sprintf("origin from (%d, %d) to (%d, %d)", x, y, wx, wy)
	})
}

func (h *harness) testTitleBarResize(w *window, r *chromeRecorder) {
	h.t.Helper()
	tx := h.tx
	x, y := tx.origin(w.id)
	width, height := tx.size(w.id)
	startX, startY := x+int32(width)-2, y+int32(height)-2
	h.pointAt(w, r, int32(width)-2, int32(height)-2)
	h.do(func() {
		if w.decoration.resizeEdge != linuxdesktop.ResizeEdgeBottomRight {
			h.t.Error("bottom right cursor missing on normal hover")
		}
	})
	h.do(func() { r.forceControl = true })
	tx.motion(startX-1, startY)
	h.waitFor("button hit takes precedence over resize", func() bool { return w.decoration.resizeEdge == 0 })
	h.do(func() { r.forceControl = false })
	tx.motion(startX, startY)
	h.waitFor("bottom right cursor restored", func() bool { return w.decoration.resizeEdge == linuxdesktop.ResizeEdgeBottomRight })
	presses := 0
	h.do(func() { presses = r.primaryPresses })
	tx.button(primaryXButton, true)
	defer h.releaseWMGrab()
	h.waitFor("resize press is handed to window manager", func() bool { return w.decoration.moveResize })
	tries := int32(0)
	h.waitFor("window manager resizes the window", func() bool {
		tries++
		tx.motion(startX+46+tries%8, startY+38)
		return w.currentSize.w >= width+16 && w.currentSize.h >= height+16
	}, func() string {
		return fmt.Sprintf("size from %dx%d to %dx%d", width, height, w.currentSize.w, w.currentSize.h)
	})
	h.do(func() {
		if r.primaryPresses != presses {
			h.t.Error("resize press was also sent to the UI")
		}
	})
}

// releaseWMGrab releases the primary button that holds a system move or
// resize and waits until the window manager has handled the release and
// dropped its pointer grab. Until then Openbox folds later MotionNotify
// events on its grab window into the pending move or resize, even across
// the ButtonRelease, so the next pointAt would move or resize the window
// again (D3406). An active pointer grab has one holder at a time, so the
// test connection taking one shows that the window manager's grab has
// ended. That brief grab sends the window a Leave(Grab) and Enter(Ungrab)
// pair; later steps aim the pointer with pointAt and do not count
// crossings. After an earlier failure it only releases the button.
func (h *harness) releaseWMGrab() {
	h.t.Helper()
	h.tx.button(primaryXButton, false)
	if h.t.Failed() {
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	for !h.tx.tryGrabPointer() {
		if time.Now().After(deadline) {
			h.fatalf("window manager did not release its pointer grab within 2s after the button release")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// pointAt waits for motion to reach the client, including when a previous
// system move or resize is still releasing its independent Xorg grab.
func (h *harness) pointAt(w *window, r *chromeRecorder, x, y int32) {
	h.t.Helper()
	h.waitFor("pointer motion over the window", func() bool {
		rootX, rootY := h.tx.origin(w.id)
		h.tx.motion(rootX+x, rootY+y)
		if len(r.pointers) == 0 {
			return false
		}
		e := r.pointers[len(r.pointers)-1]
		return e.Phase == platform.PointerMove && e.X == w.logical(x) && e.Y == w.logical(y)
	})
}

// chromeRecorder mirrors the UI's routing at the platform boundary. Its
// own input classification is deliberately simple; the UI exercises its
// hit testing and drag threshold separately in the headless title bar tests.
type chromeRecorder struct {
	recorder
	w              *window
	changes        int
	primaryPresses int
	doubleClicks   int
	moveArmed      bool
	moveX, moveY   float32
	forceControl   bool
}

func (r *chromeRecorder) TitleBarChanged() { r.changes++ }

func (r *chromeRecorder) WindowRegionAt(_ float32, y float32) platform.WindowRegion {
	if r.forceControl {
		return platform.WindowRegionClose
	}
	if r.w != nil && y >= 0 && y < r.w.TitleBarArea().Height {
		return platform.WindowRegionMove
	}
	return platform.WindowRegionClient
}

func (r *chromeRecorder) Pointer(e platform.PointerEvent) {
	r.recorder.Pointer(e)
	switch e.Phase {
	case platform.PointerDown:
		if e.Button == platform.PointerButtonPrimary {
			r.primaryPresses++
		}
		if r.WindowRegionAt(e.X, e.Y) != platform.WindowRegionMove {
			return
		}
		switch e.Button {
		case platform.PointerButtonSecondary:
			r.w.TitleBarGesture(platform.TitleBarSecondaryClick, e.X, e.Y)
		case platform.PointerButtonPrimary:
			if e.Clicks == 2 {
				r.moveArmed = false
				r.doubleClicks++
				r.w.TitleBarGesture(platform.TitleBarDoubleClick, e.X, e.Y)
			} else {
				r.moveArmed, r.moveX, r.moveY = true, e.X, e.Y
			}
		}
	case platform.PointerMove:
		const dragThreshold = 4
		dx, dy := e.X-r.moveX, e.Y-r.moveY
		if r.moveArmed && dx*dx+dy*dy >= dragThreshold*dragThreshold {
			r.moveArmed = false
			r.w.BeginMove()
		}
	case platform.PointerUp:
		if e.Button == platform.PointerButtonPrimary {
			r.moveArmed = false
		}
	}
}

func (tx *testX) wmSupportWindow(p *plat, atoms ...uint64) uint64 {
	owner := tx.x.createWindow(tx.dpy, tx.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, 0, nil)
	write := func(w, property, typ uint64, values []uint64) {
		tx.x.changeProperty(tx.dpy, w, property, typ, 32, propModeReplace,
			(*byte)(unsafe.Pointer(&values[0])), int32(len(values)))
	}
	write(tx.root, p.atoms.netWMSupport, xaWindow, []uint64{owner})
	write(owner, p.atoms.netWMSupport, xaWindow, []uint64{owner})
	write(tx.root, p.atoms.netSupported, xaAtom, atoms)
	tx.sync()
	return owner
}

func (tx *testX) clearWMSupport(p *plat) {
	tx.x.deleteProperty(tx.dpy, tx.root, p.atoms.netWMSupport)
	tx.x.deleteProperty(tx.dpy, tx.root, p.atoms.netSupported)
	tx.sync()
}

func (tx *testX) titleBarSettings(p *plat, layout, doubleClick string) (uint64, func(string, string)) {
	owner := tx.x.createWindow(tx.dpy, tx.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, 0, nil)
	write := func(layout, doubleClick string) {
		data := encodeXSettings(binary.LittleEndian,
			xsetting{"Gtk/DecorationLayout", layout},
			xsetting{"Gtk/TitlebarDoubleClick", doubleClick},
		)
		tx.x.changeProperty(tx.dpy, owner, p.atoms.xsettingsSettings, p.atoms.xsettingsSettings, 8, propModeReplace, &data[0], int32(len(data)))
		tx.sync()
	}
	write(layout, doubleClick)
	tx.x.setSelectionOwner(tx.dpy, p.atoms.xsettings, owner, 0)
	var ev xEvent
	cm := eventAs[xClientMessageEvent](&ev)
	cm.Type, cm.Window, cm.MessageType, cm.Format = evClientMessage, tx.root, p.atoms.manager, 32
	cm.Data[1], cm.Data[2] = int64(p.atoms.xsettings), int64(owner)
	tx.x.sendEvent(tx.dpy, tx.root, 0, maskStructure, &ev)
	tx.sync()
	return owner, write
}

func TestBeginMoveClearsPrimaryButtonMask(t *testing.T) {
	h := &recorder{}
	ungrabbed := 0
	sent := 0
	p := &plat{
		dpy:  1,
		root: 2,
		x: &xlibAPI{
			ungrabPointer: func(uintptr, uint64) int32 { ungrabbed++; return 1 },
			sendEvent:     func(uintptr, uint64, int32, int64, *xEvent) int32 { sent++; return 1 },
			flush:         func(uintptr) int32 { return 1 },
		},
	}
	w := &window{
		p:          p,
		h:          h,
		id:         10,
		buttons:    platform.PointerButtonsPrimary | platform.PointerButtonsSecondary,
		decoration: &windowDecoration{primaryHeld: true},
	}
	w.BeginMove()
	if ungrabbed != 1 || sent != 1 || !w.decoration.moveResize {
		t.Fatalf("BeginMove state: ungrab=%d sent=%d moveResize=%v", ungrabbed, sent, w.decoration.moveResize)
	}
	if w.buttons != platform.PointerButtonsSecondary {
		t.Fatalf("w.buttons after BeginMove = %v, want only Secondary", w.buttons)
	}
	w.pointerMove(30, 40, 0, time.Unix(1, 0))
	if len(h.pointers) != 1 || h.pointers[0].Buttons != platform.PointerButtonsSecondary {
		t.Fatalf("post-BeginMove motion carried stale primary mask: %+v", h.pointers)
	}
}

func TestX11ResetPointerButtonsAndGrabLeaveCancel(t *testing.T) {
	h := &recorder{}
	p := &plat{
		dpy:   1,
		root:  2,
		scale: 1,
		x: &xlibAPI{
			ungrabPointer:        func(uintptr, uint64) int32 { return 1 },
			translateCoordinates: func(uintptr, uint64, uint64, int32, int32, *int32, *int32, *uint64) int32 { return 1 },
			sendEvent:            func(uintptr, uint64, int32, int64, *xEvent) int32 { return 1 },
			flush:                func(uintptr) int32 { return 1 },
		},
	}
	w := &window{
		p:          p,
		h:          h,
		id:         10,
		buttons:    platform.PointerButtonsPrimary | platform.PointerButtonsBack,
		decoration: &windowDecoration{primaryHeld: true, windowMenu: true},
	}

	// Normal LeaveNotify while dragging out of the window must preserve held mask and skip Cancel.
	var normalLeave xEvent
	nl := eventAs[xCrossingEvent](&normalLeave)
	nl.Type, nl.Window, nl.Detail, nl.Mode = evLeaveNotify, w.id, notifyNormal, notifyNormal
	w.handle(&normalLeave)
	if w.buttons != (platform.PointerButtonsPrimary|platform.PointerButtonsBack) || len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerLeave {
		t.Fatalf("normal leave mutated buttons=%#x ptrs=%+v", w.buttons, h.pointers)
	}

	// Grab LeaveNotify clears buttons and emits whole-stream PointerCancel followed by PointerLeave(Buttons: 0).
	h.pointers = nil
	var grabLeave xEvent
	gl := eventAs[xCrossingEvent](&grabLeave)
	gl.Type, gl.Window, gl.Detail, gl.Mode = evLeaveNotify, w.id, notifyNormal, notifyGrab
	w.handle(&grabLeave)
	if w.buttons != 0 || w.decoration.primaryHeld || len(h.pointers) != 2 ||
		h.pointers[0].Phase != platform.PointerCancel || h.pointers[0].Button != platform.PointerButtonNone || h.pointers[0].Buttons != 0 ||
		h.pointers[1].Phase != platform.PointerLeave || h.pointers[1].Buttons != 0 {
		t.Fatalf("grab leave buttons=%#x primaryHeld=%v ptrs=%+v", w.buttons, w.decoration.primaryHeld, h.pointers)
	}

	// SetModalBlocked(true) and showWindowMenu both clear held buttons and primaryHeld.
	w.buttons = platform.PointerButtonsSecondary
	w.decoration.primaryHeld = true
	w.SetModalBlocked(true)
	if w.buttons != 0 || w.decoration.primaryHeld {
		t.Fatalf("SetModalBlocked(true) retained buttons=%#x primaryHeld=%v", w.buttons, w.decoration.primaryHeld)
	}
	w.SetModalBlocked(false)
	w.buttons = platform.PointerButtonsPrimary
	w.decoration.primaryHeld = true
	w.showWindowMenu(10, 10)
	if w.buttons != 0 || w.decoration.primaryHeld {
		t.Fatalf("showWindowMenu retained buttons=%#x primaryHeld=%v", w.buttons, w.decoration.primaryHeld)
	}

	// Hide synchronously clears held buttons, primaryHeld, and click tracking before withdrawing.
	p.x.defaultScreen = func(uintptr) int32 { return 0 }
	p.x.withdrawWindow = func(uintptr, uint64, int32) int32 { return 1 }
	p.x.setWMNormalHints = func(uintptr, uint64, *xSizeHints) {}
	p.x.changeProperty = func(uintptr, uint64, uint64, uint64, int32, int32, *byte, int32) int32 { return 1 }
	w.buttons = platform.PointerButtonsPrimary | platform.PointerButtonsBack
	w.downClicks[0] = 2
	w.clicks.valid = true
	w.decoration.primaryHeld = true
	w.Hide()
	if w.buttons != 0 || w.decoration.primaryHeld || w.downClicks != ([platform.PointerButtonCount]int{}) || w.clicks.valid {
		t.Fatalf("Hide retained pointer state: buttons=%#x primaryHeld=%v downClicks=%v clicksValid=%v",
			w.buttons, w.decoration.primaryHeld, w.downClicks, w.clicks.valid)
	}
}
