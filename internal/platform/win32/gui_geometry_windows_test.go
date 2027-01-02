//go:build windows

package win32

import (
	"fmt"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const gwlWndProc = ^uintptr(3)

var (
	procCallWindowProcW = user32.NewProc("CallWindowProcW")
	reentryOrigProc     uintptr
	reentryOnNCCalc     func()
	reentryOnMsg        func(m uint32)
	reentrySubclassProc = windows.NewCallback(func(hwnd, m, wParam, lParam uintptr) uintptr {
		if reentryOnMsg != nil {
			reentryOnMsg(uint32(m))
		}
		if m == wmNCCalcSize && reentryOnNCCalc != nil {
			cb := reentryOnNCCalc
			reentryOnNCCalc = nil
			cb()
		}
		return call(procCallWindowProcW, reentryOrigProc, hwnd, m, wParam, lParam)
	})
)

func testMonitorInfo(hwnd uintptr) (monitorInfo, bool) {
	mon := call(procMonitorFromWindow, hwnd, monitorNearest)
	mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if mon == 0 || call(procGetMonitorInfoW, mon, uintptr(unsafe.Pointer(&mi))) == 0 {
		return monitorInfo{}, false
	}
	return mi, true
}

type focusReentryRecorder struct {
	recorder
	onFocus        func(bool)
	onStateChanged func()
	onVisibility   func(bool)
}

func (r *focusReentryRecorder) FocusChanged(f bool) {
	r.recorder.FocusChanged(f)
	if r.onFocus != nil {
		r.onFocus(f)
	}
}

func (r *focusReentryRecorder) StateChanged() {
	r.recorder.StateChanged()
	if r.onStateChanged != nil {
		r.onStateChanged()
	}
}

func (r *focusReentryRecorder) VisibilityChanged(v bool) {
	r.recorder.VisibilityChanged(v)
	if r.onVisibility != nil {
		r.onVisibility(v)
	}
}

func queryMinMaxInfo(t *testing.T, w *window) (monitorInfo, minMaxInfo) {
	t.Helper()
	mi, ok := testMonitorInfo(w.hwnd)
	if !ok {
		t.Fatal("GetMonitorInfoW failed")
	}
	mmi := minMaxInfo{
		maxTrackSize: point{
			x: max(3840, mi.monitor.width()),
			y: max(2160, mi.monitor.height()),
		},
	}
	sendMessage(w.hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&mmi)))
	return mi, mmi
}

func TestWindowMaxSizeWin32(t *testing.T) {
	runHarness(t, func(h *harness) {
		// MaxWidth only: X is clamped, Y stays open in WM_GETMINMAXINFO and SetSize.
		maxWOnly := h.open(platform.WindowOptions{
			Title:     "max-width-only",
			Width:     320,
			Height:    220,
			MinWidth:  160,
			MinHeight: 120,
			MaxWidth:  420,
			Resizable: true,
			Hidden:    true,
		}, &recorder{})
		h.do(func() {
			defer maxWOnly.Close()
			mi, mmi := queryMinMaxInfo(t, maxWOnly)
			s := maxWOnly.scale()
			wantMaxX := maxWOnly.outer(physical(420, s), physical(220, s)).width()
			if mmi.maxTrackSize.x != wantMaxX {
				t.Errorf("maxTrackSize.x = %d, want %d", mmi.maxTrackSize.x, wantMaxX)
			}
			if mmi.maxTrackSize.y < mi.monitor.height() {
				t.Errorf("unconstrained maxTrackSize.y = %d, want >= monitor height %d", mmi.maxTrackSize.y, mi.monitor.height())
			}

			maxWOnly.SetSize(600, 380)
			gotW, gotH, _ := maxWOnly.Size()
			normW, normH := maxWOnly.NormalSize()
			if !near(gotW, 420) || !near(gotH, 380) || !near(normW, 420) || !near(normH, 380) {
				t.Errorf("MaxWidth only SetSize(600,380): size=(%v,%v) normal=(%v,%v), want (420,380)",
					gotW, gotH, normW, normH)
			}
		})

		// MaxHeight only: Y is clamped, X stays open.
		maxHOnly := h.open(platform.WindowOptions{
			Title:     "max-height-only",
			Width:     260,
			Height:    200,
			MaxHeight: 280,
			Resizable: true,
			Hidden:    true,
		}, &recorder{})
		h.do(func() {
			defer maxHOnly.Close()
			mi, mmi := queryMinMaxInfo(t, maxHOnly)
			s := maxHOnly.scale()
			wantMaxY := maxHOnly.outer(physical(260, s), physical(280, s)).height()
			if mmi.maxTrackSize.y != wantMaxY {
				t.Errorf("maxTrackSize.y = %d, want %d", mmi.maxTrackSize.y, wantMaxY)
			}
			if mmi.maxTrackSize.x < mi.monitor.width() {
				t.Errorf("unconstrained maxTrackSize.x = %d, want >= monitor width %d", mmi.maxTrackSize.x, mi.monitor.width())
			}

			maxHOnly.SetSize(480, 500)
			gotW, gotH, _ := maxHOnly.Size()
			if !near(gotW, 480) || !near(gotH, 280) {
				t.Errorf("MaxHeight only SetSize(480,500): size=(%v,%v), want (480,280)", gotW, gotH)
			}
		})

		// Both limits with Max < Min: Min takes precedence, SetSize keeps top-left fixed.
		clamped := h.open(platform.WindowOptions{
			Title:     "clamped-top-left",
			Width:     300,
			Height:    240,
			MinWidth:  220,
			MinHeight: 180,
			MaxWidth:  180,
			MaxHeight: 300,
			Resizable: true,
			Hidden:    true,
		}, &recorder{})
		h.do(func() {
			defer clamped.Close()
			initW, initH, _ := clamped.Size()
			if !near(initW, 220) || !near(initH, 240) {
				t.Errorf("MaxWidth < MinWidth initial size=(%v,%v), want (220,240)", initW, initH)
			}
			before := windowRect(clamped.hwnd)
			clamped.SetSize(250, 420)
			after := windowRect(clamped.hwnd)
			gotW, gotH, _ := clamped.Size()
			if !near(gotW, 220) || !near(gotH, 300) {
				t.Errorf("clamped SetSize(250,420) = (%v,%v), want (220,300)", gotW, gotH)
			}
			if after.left != before.left || after.top != before.top {
				t.Errorf("SetSize moved top-left corner from (%d,%d) to (%d,%d)",
					before.left, before.top, after.left, after.top)
			}
		})

		// Fixed-size window without Min/Max: user drag disabled via WS_THICKFRAME=0,
		// programmatic SetSize allowed without locking WM_GETMINMAXINFO track bounds.
		fixed := h.open(platform.WindowOptions{
			Title:     "fixed-setsize",
			Width:     280,
			Height:    180,
			Resizable: false,
			Hidden:    true,
		}, &recorder{})
		h.do(func() {
			defer fixed.Close()
			if style := call(procGetWindowLongPtrW, fixed.hwnd, gwlStyle); style&wsThickFrame != 0 {
				t.Errorf("fixed-size style unexpectedly includes WS_THICKFRAME: %#x", style)
			}
			fixed.SetSize(360, 260)
			gotW, gotH, _ := fixed.Size()
			normW, normH := fixed.NormalSize()
			if !near(gotW, 360) || !near(gotH, 260) || !near(normW, 360) || !near(normH, 260) {
				t.Errorf("fixed SetSize(360,260): size=(%v,%v) normal=(%v,%v), want (360,260)",
					gotW, gotH, normW, normH)
			}
			mi, mmi := queryMinMaxInfo(t, fixed)
			if mmi.minTrackSize != (point{}) || mmi.maxTrackSize.x < mi.monitor.width() || mmi.maxTrackSize.y < mi.monitor.height() {
				t.Errorf("fixed without Min/Max modified WM_GETMINMAXINFO: min=%+v max=%+v", mmi.minTrackSize, mmi.maxTrackSize)
			}
		})

		// Hidden window opened with WindowStateMaximized applies it on first Activate.
		recHidden := &recorder{}
		hiddenMax := h.open(platform.WindowOptions{
			Title:     "hidden-init-maximized",
			Width:     280,
			Height:    200,
			Resizable: true,
			Hidden:    true,
			State:     platform.WindowStateMaximized,
		}, recHidden)
		h.do(func() {
			if hiddenMax.State() != platform.WindowStateNormal || call(procIsWindowVisible, hiddenMax.hwnd) != 0 {
				t.Errorf("hidden window before Activate: state=%v visible=%v",
					hiddenMax.State(), call(procIsWindowVisible, hiddenMax.hwnd) != 0)
			}
			if got := hiddenMax.Placement(); got != "" {
				t.Errorf("Placement() before first Activate = %q, want empty", got)
			}
			hiddenMax.Activate()
		})
		h.waitFor("hidden initial maximized state", func() bool {
			return hiddenMax.State() == platform.WindowStateMaximized && call(procIsZoomed, hiddenMax.hwnd) != 0
		})
		h.do(func() {
			defer hiddenMax.Close()
			if recHidden.stateChanges == 0 {
				t.Errorf("StateChanged count = %d, want >= 1 after Activate", recHidden.stateChanges)
			}
			normW, normH := hiddenMax.NormalSize()
			if !near(normW, 280) || !near(normH, 200) {
				t.Errorf("NormalSize while maximized = (%v,%v), want (280,200)", normW, normH)
			}
		})
	})
}

func TestWindowStateWin32(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{
			Title:     "state-standard",
			Width:     320,
			Height:    220,
			MinWidth:  200,
			MinHeight: 150,
			MaxWidth:  500,
			MaxHeight: 400,
			Resizable: true,
		}, r)
		h.activate(w)
		defer h.do(func() { h.p.SetMenus(nil, nil) })

		var monitorRect rect
		var normalOuterCapped point
		movesBefore := 0
		h.do(func() {
			if got := w.State(); got != platform.WindowStateNormal {
				t.Fatalf("initial State() = %v, want Normal", got)
			}
			if got := w.Placement(); got == "" {
				t.Errorf("initial Placement() is empty on shown window")
			} else if _, ok := decodeWin32Placement(got); !ok {
				t.Errorf("initial Placement() invalid: %q", got)
			}

			// Attach a native menu bar so borderless full-screen verifies HMENU detach/restore.
			h.p.SetMenus([]platform.Menu{{
				Title: "File",
				Items: []platform.MenuItem{{ID: "open", Title: "Open"}},
			}}, nil)
			if call(testGetMenu, w.hwnd) == 0 {
				t.Fatal("expected native menu bar to be attached")
			}

			movesBefore = r.moves
		})
		h.place(w, 80, 80)
		h.do(func() {
			if r.moves <= movesBefore {
				t.Errorf("Moved callbacks = %d (was %d) after moving window", r.moves, movesBefore)
			}

			w.SetSize(360, 250)
			gotW, gotH, _ := w.Size()
			normW, normH := w.NormalSize()
			if !near(gotW, 360) || !near(gotH, 250) || !near(normW, 360) || !near(normH, 250) {
				t.Fatalf("Normal SetSize(360,250): size=(%v,%v) normal=(%v,%v)", gotW, gotH, normW, normH)
			}

			mi, mmi := queryMinMaxInfo(t, w)
			normalOuterCapped = mmi.maxTrackSize
			monitorRect = mi.monitor

			// Normal -> Maximized (idempotent) -> Normal.
			sc := r.stateChanges
			w.SetMaximized(true)
			if w.State() != platform.WindowStateMaximized || call(procIsZoomed, w.hwnd) == 0 {
				t.Fatalf("after SetMaximized(true): state=%v zoomed=%v", w.State(), call(procIsZoomed, w.hwnd) != 0)
			}
			if r.stateChanges <= sc {
				t.Errorf("SetMaximized(true) did not fire StateChanged")
			}
			if normW, normH := w.NormalSize(); !near(normW, 360) || !near(normH, 250) {
				t.Errorf("Maximized NormalSize = (%v,%v), want (360,250)", normW, normH)
			}
			sc = r.stateChanges
			w.SetMaximized(true) // idempotent
			w.SetSize(240, 180)  // ignored while not Normal
			if r.stateChanges != sc || w.State() != platform.WindowStateMaximized {
				t.Errorf("idempotent SetMaximized / SetSize in Maximized altered state: sc=%d->%d state=%v",
					sc, r.stateChanges, w.State())
			}

			w.SetMaximized(false)
			if w.State() != platform.WindowStateNormal || call(procIsZoomed, w.hwnd) != 0 {
				t.Fatalf("after SetMaximized(false): state=%v", w.State())
			}
			if gw, gh, _ := w.Size(); !near(gw, 360) || !near(gh, 250) {
				t.Errorf("restored Normal size = (%v,%v), want (360,250)", gw, gh)
			}

			// Normal -> FullScreen: detaches HMENU, relaxes MaxSize, covers rcMonitor.
			sc = r.stateChanges
			w.SetFullScreen(true)
			if w.State() != platform.WindowStateFullScreen {
				t.Fatalf("after SetFullScreen(true): state=%v, want FullScreen", w.State())
			}
			if r.stateChanges <= sc {
				t.Errorf("SetFullScreen(true) did not fire StateChanged")
			}
			if call(testGetMenu, w.hwnd) != 0 {
				t.Errorf("HMENU remained attached during borderless full-screen")
			}
			if st := call(procGetWindowLongPtrW, w.hwnd, gwlStyle); st&(wsOverlappedWindow|wsMaximize) != 0 {
				t.Errorf("full-screen style still has overlapped/maximize bits: %#x", st)
			}
			if wr := windowRect(w.hwnd); wr != monitorRect {
				t.Errorf("full-screen outer rect = %+v, want monitor %+v", wr, monitorRect)
			}
			if cr := clientRect(w.hwnd); cr.width() != monitorRect.width() || cr.height() != monitorRect.height() {
				t.Errorf("full-screen client size = %dx%d, want monitor %dx%d",
					cr.width(), cr.height(), monitorRect.width(), monitorRect.height())
			}
			_, fsMMI := queryMinMaxInfo(t, w)
			if fsMMI.maxTrackSize.x <= normalOuterCapped.x || fsMMI.maxTrackSize.y <= normalOuterCapped.y {
				t.Errorf("full-screen maxTrackSize = %+v, expected larger than capped %+v",
					fsMMI.maxTrackSize, normalOuterCapped)
			}

			sc = r.stateChanges
			w.SetFullScreen(true) // idempotent
			w.SetSize(300, 200)   // ignored while FullScreen
			if r.stateChanges != sc || w.State() != platform.WindowStateFullScreen {
				t.Errorf("idempotent SetFullScreen / SetSize in FullScreen altered state")
			}

			// WM_MOVE (displacement without size change) resyncs full-screen window to rcMonitor.
			call(procSetWindowPos, w.hwnd, 0, uintptr(monitorRect.left+20), uintptr(monitorRect.top+20), 0, 0,
				swpNoSize|swpNoZOrder|swpNoActivate)
			if wr := windowRect(w.hwnd); wr != monitorRect {
				t.Errorf("full-screen after WM_MOVE = %+v, want %+v", wr, monitorRect)
			}

			// WM_DISPLAYCHANGE resyncs full-screen size when changed without moving origin.
			call(procSetWindowPos, w.hwnd, 0, 0, 0, 400, 300,
				swpNoMove|swpNoZOrder|swpNoActivate)
			if wr := windowRect(w.hwnd); wr == monitorRect {
				t.Errorf("expected SWP_NOMOVE resize to alter rect before WM_DISPLAYCHANGE")
			}
			sendMessage(h.p.helper, wmDisplayChange, 0, 0)
			if wr := windowRect(w.hwnd); wr != monitorRect {
				t.Errorf("full-screen after WM_DISPLAYCHANGE = %+v, want %+v", wr, monitorRect)
			}

			// FullScreen -> Minimize -> ignore Maximized/exitFullScreen/displayChange -> Activate restores FullScreen.
			movesBeforeMin := r.moves
			w.Minimize()
			if w.State() != platform.WindowStateMinimized || call(procIsIconic, w.hwnd) == 0 {
				t.Fatalf("after Minimize in FullScreen: state=%v iconic=%v",
					w.State(), call(procIsIconic, w.hwnd) != 0)
			}
			if r.moves != movesBeforeMin {
				t.Errorf("Minimize delivered unexpected Moved events: %d -> %d", movesBeforeMin, r.moves)
			}
			w.SetMaximized(true)
			w.SetFullScreen(false)
			sendMessage(h.p.helper, wmDisplayChange, 0, 0)
			if w.State() != platform.WindowStateMinimized || call(procIsIconic, w.hwnd) == 0 {
				t.Errorf("state changed while minimized: %v", w.State())
			}
			w.Activate()
			if w.State() != platform.WindowStateFullScreen || call(procIsIconic, w.hwnd) != 0 {
				t.Fatalf("Activate from minimized full-screen: state=%v iconic=%v",
					w.State(), call(procIsIconic, w.hwnd) != 0)
			}
			if wr := windowRect(w.hwnd); wr != monitorRect {
				t.Errorf("restored full-screen rect = %+v, want %+v", wr, monitorRect)
			}

			// Exit full-screen back to Normal: restores HMENU, limits, and size.
			w.SetFullScreen(false)
			if w.State() != platform.WindowStateNormal {
				t.Fatalf("after SetFullScreen(false): state=%v, want Normal", w.State())
			}
			if call(testGetMenu, w.hwnd) == 0 {
				t.Errorf("HMENU not restored after leaving full-screen")
			}
			if gw, gh, _ := w.Size(); !near(gw, 360) || !near(gh, 250) {
				t.Errorf("size after leaving full-screen = (%v,%v), want (360,250)", gw, gh)
			}
			_, restoredMMI := queryMinMaxInfo(t, w)
			if restoredMMI.maxTrackSize != normalOuterCapped {
				t.Errorf("restored maxTrackSize = %+v, want %+v", restoredMMI.maxTrackSize, normalOuterCapped)
			}

			// Maximized -> FullScreen -> SetFullScreen(false) returns to Maximized.
			w.SetMaximized(true)
			if w.State() != platform.WindowStateMaximized {
				t.Fatalf("SetMaximized before FullScreen = %v", w.State())
			}
			w.SetFullScreen(true)
			if w.State() != platform.WindowStateFullScreen {
				t.Fatalf("Maximized -> FullScreen = %v", w.State())
			}
			w.SetFullScreen(false)
			if w.State() != platform.WindowStateMaximized || call(procIsZoomed, w.hwnd) == 0 {
				t.Fatalf("Maximized -> FullScreen -> SetFullScreen(false) = %v (zoomed=%v), want Maximized",
					w.State(), call(procIsZoomed, w.hwnd) != 0)
			}
			w.SetMaximized(false)

			// FullScreen -> Hide exits full-screen first so subsequent Activate lands in Normal.
			w.SetFullScreen(true)
			w.Hide()
			if w.geomPhase.isFullScreen() || w.State() != platform.WindowStateNormal || call(procIsWindowVisible, w.hwnd) != 0 {
				t.Errorf("after Hide from FullScreen: phase=%v state=%v visible=%v",
					w.geomPhase, w.State(), call(procIsWindowVisible, w.hwnd) != 0)
			}
			w.Activate()
			if w.State() != platform.WindowStateNormal || call(procIsWindowVisible, w.hwnd) == 0 {
				t.Errorf("after Activate following Hide from FullScreen: state=%v visible=%v",
					w.State(), call(procIsWindowVisible, w.hwnd) != 0)
			}
			w.Close()
		})

		// Overlay titlebar: Maximized() derived from State, TitleBarArea and DrawnControls zero in FullScreen,
		// and Close preserves last State and NormalSize for Handler.Closed.
		overlayRec := &recorder{}
		overlay := h.open(platform.WindowOptions{
			Title:     "state-overlay",
			Width:     320,
			Height:    220,
			Resizable: true,
			TitleBar:  platform.TitleBarOverlay,
		}, overlayRec)
		var stateAtClose platform.WindowState
		var normalWAtClose, normalHAtClose float32
		overlayRec.onClosed = func() {
			stateAtClose = overlay.State()
			normalWAtClose, normalHAtClose = overlay.NormalSize()
		}
		h.do(func() {
			if overlay.Maximized() {
				t.Errorf("initial overlay Maximized() = true, want false")
			}
			overlay.SetMaximized(true)
			if overlay.State() != platform.WindowStateMaximized || !overlay.Maximized() {
				t.Errorf("overlay maximized: State=%v Maximized()=%v", overlay.State(), overlay.Maximized())
			}

			overlay.SetFullScreen(true)
			if overlay.State() != platform.WindowStateFullScreen || overlay.Maximized() {
				t.Errorf("overlay fullscreen: State=%v Maximized()=%v, want FullScreen and false",
					overlay.State(), overlay.Maximized())
			}
			if area := overlay.TitleBarArea(); area != (platform.TitleBarArea{}) {
				t.Errorf("overlay TitleBarArea in fullscreen = %+v, want zero", area)
			}
			if left, right, _ := overlay.DrawnControls(); len(left) != 0 || len(right) != 0 {
				t.Errorf("overlay DrawnControls in fullscreen = %v / %v, want empty", left, right)
			}
			if overlay.overlayActive() {
				t.Errorf("overlay.overlayActive() = true in fullscreen")
			}
			overlay.trackingNonClient = true
			sendMessage(overlay.hwnd, wmNCMouseLeave, 0, 0)
			if overlay.trackingNonClient {
				t.Errorf("WM_NCMOUSELEAVE in fullscreen left trackingNonClient=true")
			}

			overlay.SetFullScreen(false)
			if overlay.State() != platform.WindowStateMaximized || !overlay.Maximized() {
				t.Errorf("overlay exit fullscreen: State=%v Maximized()=%v, want Maximized and true",
					overlay.State(), overlay.Maximized())
			}
			if area := overlay.TitleBarArea(); area.Height <= 0 {
				t.Errorf("overlay TitleBarArea after leaving fullscreen = %+v, want Height > 0", area)
			}

			overlay.Close()
			if stateAtClose != platform.WindowStateMaximized {
				t.Errorf("State() inside Handler.Closed = %v, want Maximized snapshot", stateAtClose)
			}
			if !near(normalWAtClose, 320) || !near(normalHAtClose, 220) {
				t.Errorf("NormalSize() inside Handler.Closed = (%v,%v), want (320,220)",
					normalWAtClose, normalHAtClose)
			}
		})

		// Dialog window rejects initial and runtime Maximized / FullScreen transitions.
		dlg := h.open(platform.WindowOptions{
			Title:     "dialog-state",
			Width:     240,
			Height:    160,
			Resizable: true,
			Kind:      platform.WindowKindDialog,
			State:     platform.WindowStateFullScreen,
		}, &recorder{})
		h.do(func() {
			defer dlg.Close()
			if dlg.State() != platform.WindowStateNormal {
				t.Errorf("dialog initial State() = %v, want Normal", dlg.State())
			}
			dlg.SetMaximized(true)
			dlg.SetFullScreen(true)
			if dlg.State() != platform.WindowStateNormal {
				t.Errorf("dialog after SetMaximized/SetFullScreen = %v, want Normal", dlg.State())
			}
		})

		// Synchronous WM_SETFOCUS -> FocusChanged re-entry during win32PhaseExitingFullScreen:
		// (1) SetFullScreen(true) defers re-entry until exitFullScreen finishes;
		// (2) SetFullScreen(true) -> SetFullScreen(false) cancels re-entry so state stays Maximized.
		fr := &focusReentryRecorder{}
		var pw platform.Window
		var openErr error
		h.do(func() {
			pw, openErr = h.p.NewWindow(platform.WindowOptions{
				Title:     "reentry-fullscreen",
				Width:     300,
				Height:    200,
				Resizable: true,
			}, fr)
		})
		if openErr != nil {
			h.fatalf("NewWindow reentry: %v", openErr)
		}
		rw := pw.(*window)
		h.activate(rw)
		h.do(func() {
			defer rw.Close()
			runSubclassed := func(target *window, focusCb func(), action func()) {
				reentryOrigProc = call(procSetWindowLongPtrW, target.hwnd, gwlWndProc, reentrySubclassProc)
				if reentryOrigProc == 0 {
					t.Fatalf("SetWindowLongPtrW(GWLP_WNDPROC) failed")
				}
				origProc := reentryOrigProc
				defer func() {
					reentryOnNCCalc = nil
					reentryOnMsg = nil
					if target.hwnd != 0 && call(procIsWindow, target.hwnd) != 0 {
						call(procSetWindowLongPtrW, target.hwnd, gwlWndProc, origProc)
					}
				}()
				reentryOnNCCalc = focusCb
				action()
			}
			runSubclassedExit := func(focusCb func()) {
				runSubclassed(rw, focusCb, func() { rw.SetFullScreen(false) })
			}

			rw.SetMaximized(true)
			rw.SetFullScreen(true)
			savedBefore := rw.savedRestore
			if !savedBefore.wasMaximized() {
				t.Fatalf("expected pre-fullscreen savedRestore.wasMaximized() == true")
			}

			// (1) Single SetFullScreen(true) re-entry during SetFullScreen(false) re-enters after restore.
			rw.handle(wmKillFocus, 0, 0)
			fr.onFocus = func(active bool) {
				if active {
					rw.SetFullScreen(true)
				}
			}
			stateBeforeExit := fr.stateChanges
			resizedBeforeExit := len(fr.resized)
			fired := false
			runSubclassedExit(func() {
				fired = true
				if fr.stateChanges != stateBeforeExit || len(fr.resized) != resizedBeforeExit {
					t.Fatalf("callbacks leaked during win32PhaseExitingFullScreen: state=%d->%d resized=%d->%d",
						stateBeforeExit, fr.stateChanges, resizedBeforeExit, len(fr.resized))
				}
				rw.handle(wmSetFocus, 0, 0)
				if rw.geomPhase != win32PhaseExitingFullScreen || rw.pendingGeom != win32PendingReenterFullScreen || rw.savedRestore != savedBefore {
					t.Fatalf("single re-entry during exit: phase=%v pending=%v, savedRestore mutated=%v",
						rw.geomPhase, rw.pendingGeom, rw.savedRestore != savedBefore)
				}
			})
			fr.onFocus = nil
			if !fired || rw.State() != platform.WindowStateFullScreen || !rw.savedRestore.wasMaximized() {
				t.Fatalf("after deferred re-entry: fired=%v state=%v wasMax=%v",
					fired, rw.State(), rw.savedRestore.wasMaximized())
			}

			// (2) SetFullScreen(true) -> SetFullScreen(false) in the same synchronous callback cancels re-entry.
			rw.handle(wmKillFocus, 0, 0)
			fr.onFocus = func(active bool) {
				if active {
					rw.SetFullScreen(true)
					rw.SetFullScreen(false)
				}
			}
			fired = false
			runSubclassedExit(func() {
				fired = true
				rw.handle(wmSetFocus, 0, 0)
				if rw.geomPhase != win32PhaseExitingFullScreen || rw.pendingGeom != win32PendingNone || rw.savedRestore != savedBefore {
					t.Fatalf("cancelled re-entry during exit: phase=%v pending=%v, savedRestore mutated=%v",
						rw.geomPhase, rw.pendingGeom, rw.savedRestore != savedBefore)
				}
			})
			fr.onFocus = nil
			if !fired || rw.State() != platform.WindowStateMaximized || call(procIsZoomed, rw.hwnd) == 0 ||
				rw.geomPhase != win32PhaseIdle || rw.pendingGeom != win32PendingNone || rw.savedRestore.hasPlacement() {
				t.Fatalf("cancelled re-entry final state: fired=%v state=%v zoomed=%v phase=%v pending=%v hasPlacement=%v",
					fired, rw.State(), call(procIsZoomed, rw.hwnd) != 0, rw.geomPhase, rw.pendingGeom, rw.savedRestore.hasPlacement())
			}

			// (3) SetFullScreen(false) inside synchronous StateChanged() cancels pending reenter fullscreen.
			rw.SetFullScreen(true)
			rw.handle(wmKillFocus, 0, 0)
			fr.onFocus = func(active bool) {
				if active {
					rw.SetFullScreen(true)
				}
			}
			stateCbFired := false
			fr.onStateChanged = func() {
				fr.onStateChanged = nil
				stateCbFired = true
				if rw.State() != platform.WindowStateMaximized || rw.geomPhase != win32PhaseIdle ||
					rw.pendingGeom != win32PendingReenterFullScreen || rw.savedRestore.hasPlacement() {
					t.Fatalf("StateChanged during pending re-entry: state=%v phase=%v pending=%v hasPlacement=%v",
						rw.State(), rw.geomPhase, rw.pendingGeom, rw.savedRestore.hasPlacement())
				}
				rw.SetFullScreen(false)
			}
			fired = false
			runSubclassedExit(func() {
				fired = true
				rw.handle(wmSetFocus, 0, 0)
			})
			fr.onFocus = nil
			fr.onStateChanged = nil
			if !fired || !stateCbFired || rw.State() != platform.WindowStateMaximized || call(procIsZoomed, rw.hwnd) == 0 ||
				rw.geomPhase != win32PhaseIdle || rw.pendingGeom != win32PendingNone || rw.savedRestore.hasPlacement() {
				t.Fatalf("StateChanged SetFullScreen(false) cancel final: fired=%v stateCb=%v state=%v zoomed=%v phase=%v pending=%v hasPlacement=%v",
					fired, stateCbFired, rw.State(), call(procIsZoomed, rw.hwnd) != 0, rw.geomPhase, rw.pendingGeom, rw.savedRestore.hasPlacement())
			}

			// (4) SetMaximized(false) inside synchronous StateChanged() overrides pending reenter fullscreen to Normal.
			rw.SetFullScreen(true)
			rw.handle(wmKillFocus, 0, 0)
			fr.onFocus = func(active bool) {
				if active {
					rw.SetFullScreen(true)
				}
			}
			stateCbFired = false
			fr.onStateChanged = func() {
				fr.onStateChanged = nil
				stateCbFired = true
				if rw.State() != platform.WindowStateMaximized || rw.geomPhase != win32PhaseIdle || rw.pendingGeom != win32PendingReenterFullScreen {
					t.Fatalf("StateChanged before SetMaximized(false): state=%v phase=%v pending=%v",
						rw.State(), rw.geomPhase, rw.pendingGeom)
				}
				rw.SetMaximized(false)
			}
			fired = false
			runSubclassedExit(func() {
				fired = true
				rw.handle(wmSetFocus, 0, 0)
			})
			fr.onFocus = nil
			fr.onStateChanged = nil
			if !fired || !stateCbFired || rw.State() != platform.WindowStateNormal || call(procIsZoomed, rw.hwnd) != 0 ||
				rw.geomPhase != win32PhaseIdle || rw.pendingGeom != win32PendingNone || rw.savedRestore.hasPlacement() {
				t.Fatalf("StateChanged SetMaximized(false) override final: fired=%v stateCb=%v state=%v zoomed=%v phase=%v pending=%v hasPlacement=%v",
					fired, stateCbFired, rw.State(), call(procIsZoomed, rw.hwnd) != 0, rw.geomPhase, rw.pendingGeom, rw.savedRestore.hasPlacement())
			}

			// (5) Reentrant Close() during exitFullScreen converges geomPhase/pendingGeom
			// and aborts before issuing trailing SetWindowPos/sync calls.
			rw.SetFullScreen(true)
			fired = false
			afterClose := false
			postCloseNCCalc := 0
			stateAtClose, resizedAtClose, titleBarAtClose := 0, 0, 0
			reentryOnMsg = func(m uint32) {
				if afterClose && m == wmNCCalcSize {
					postCloseNCCalc++
				}
			}
			runSubclassedExit(func() {
				fired = true
				rw.SetFullScreen(true)
				rw.Close()
				stateAtClose = fr.stateChanges
				resizedAtClose = len(fr.resized)
				titleBarAtClose = fr.titleBarChanges
				afterClose = true
			})
			if !fired || !rw.closed || rw.geomPhase != win32PhaseIdle || rw.pendingGeom != win32PendingNone ||
				rw.savedRestore.hasPlacement() || postCloseNCCalc != 0 ||
				fr.stateChanges != stateAtClose || len(fr.resized) != resizedAtClose || fr.titleBarChanges != titleBarAtClose {
				t.Fatalf("reentrant Close during exitFullScreen: fired=%v closed=%v phase=%v pending=%v hasPlacement=%v postCloseNCCalc=%d cbDelta=(%d,%d,%d)",
					fired, rw.closed, rw.geomPhase, rw.pendingGeom, rw.savedRestore.hasPlacement(),
					postCloseNCCalc, fr.stateChanges-stateAtClose, len(fr.resized)-resizedAtClose, fr.titleBarChanges-titleBarAtClose)
			}

			// (6) Reentrant Close() during enterFullScreen converges geomPhase and pendingGeom cleanly.
			pwEnter, enterErr := h.p.NewWindow(platform.WindowOptions{
				Title:     "reentry-enter-close",
				Width:     300,
				Height:    200,
				Resizable: true,
			}, &recorder{})
			if enterErr != nil {
				t.Fatalf("NewWindow enter-close: %v", enterErr)
			}
			rwEnter := pwEnter.(*window)
			defer rwEnter.Close()
			fired = false
			runSubclassed(rwEnter, func() {
				fired = true
				rwEnter.Close()
			}, func() {
				rwEnter.SetFullScreen(true)
			})
			if !fired || !rwEnter.closed || rwEnter.geomPhase != win32PhaseIdle || rwEnter.pendingGeom != win32PendingNone || rwEnter.savedRestore.hasPlacement() {
				t.Fatalf("reentrant Close during enterFullScreen: fired=%v closed=%v phase=%v pending=%v hasPlacement=%v",
					fired, rwEnter.closed, rwEnter.geomPhase, rwEnter.pendingGeom, rwEnter.savedRestore.hasPlacement())
			}

			// (7) Reentrant Close() inside legacyOverlayFrame DWM call during enterFullScreen
			// aborts before SetWindowLongPtrW / SetWindowPos.
			const (
				wmShowWindow        = 0x0018
				wmWindowPosChanging = 0x0046
				wmStyleChanging     = 0x007c
			)
			pwDwmEnter, dwmEnterErr := h.p.NewWindow(platform.WindowOptions{
				Title:     "reentry-dwm-enter-close",
				Width:     300,
				Height:    200,
				Resizable: true,
				TitleBar:  platform.TitleBarOverlay,
			}, &recorder{})
			if dwmEnterErr != nil {
				t.Fatalf("NewWindow dwm-enter-close: %v", dwmEnterErr)
			}
			rwDwmEnter := pwDwmEnter.(*window)
			defer rwDwmEnter.Close()
			rwDwmEnter.legacyOverlayFrame = true
			dwmEnterCalled := false
			dwmEnterAfterClose := false
			dwmEnterPostCloseMsgs := 0
			origDwmFn := dwmExtendFrameIntoClientAreaFn
			defer func() { dwmExtendFrameIntoClientAreaFn = origDwmFn }()
			dwmExtendFrameIntoClientAreaFn = func(hwnd uintptr, margins *[4]int32) {
				if hwnd == rwDwmEnter.hwnd && !dwmEnterCalled {
					dwmEnterCalled = true
					rwDwmEnter.Close()
					dwmEnterAfterClose = true
					return
				}
				origDwmFn(hwnd, margins)
			}
			reentryOnMsg = func(m uint32) {
				if dwmEnterAfterClose && (m == wmStyleChanging || m == wmNCCalcSize || m == wmWindowPosChanging) {
					dwmEnterPostCloseMsgs++
				}
			}
			runSubclassed(rwDwmEnter, nil, func() {
				rwDwmEnter.SetFullScreen(true)
			})
			dwmExtendFrameIntoClientAreaFn = origDwmFn
			if !dwmEnterCalled || !rwDwmEnter.closed || rwDwmEnter.geomPhase != win32PhaseIdle ||
				rwDwmEnter.pendingGeom != win32PendingNone || rwDwmEnter.savedRestore.hasPlacement() ||
				dwmEnterPostCloseMsgs != 0 || call(procGetWindowLongPtrW, rwDwmEnter.hwnd, gwlStyle)&wsOverlappedWindow == 0 {
				t.Fatalf("reentrant Close in legacyOverlayFrame enterFullScreen DWM: called=%v closed=%v phase=%v pending=%v hasPlacement=%v postMsgs=%d style=%#x",
					dwmEnterCalled, rwDwmEnter.closed, rwDwmEnter.geomPhase, rwDwmEnter.pendingGeom,
					rwDwmEnter.savedRestore.hasPlacement(), dwmEnterPostCloseMsgs, call(procGetWindowLongPtrW, rwDwmEnter.hwnd, gwlStyle))
			}

			// (8) Reentrant Close() inside legacyOverlayFrame DWM call during exitFullScreen
			// aborts before SetWindowPlacement / ShowWindow / SetWindowPos / DrawMenuBar.
			pwDwmExit, dwmExitErr := h.p.NewWindow(platform.WindowOptions{
				Title:     "reentry-dwm-exit-close",
				Width:     300,
				Height:    200,
				Resizable: true,
				TitleBar:  platform.TitleBarOverlay,
			}, &recorder{})
			if dwmExitErr != nil {
				t.Fatalf("NewWindow dwm-exit-close: %v", dwmExitErr)
			}
			rwDwmExit := pwDwmExit.(*window)
			defer rwDwmExit.Close()
			rwDwmExit.SetFullScreen(true)
			rwDwmExit.legacyOverlayFrame = true
			dwmExitCalled := false
			dwmExitAfterClose := false
			dwmExitPostCloseMsgs := 0
			dwmExtendFrameIntoClientAreaFn = func(hwnd uintptr, margins *[4]int32) {
				if hwnd == rwDwmExit.hwnd && !dwmExitCalled {
					dwmExitCalled = true
					rwDwmExit.SetFullScreen(true)
					rwDwmExit.Close()
					dwmExitAfterClose = true
					return
				}
				origDwmFn(hwnd, margins)
			}
			reentryOnMsg = func(m uint32) {
				if dwmExitAfterClose && (m == wmNCCalcSize || m == wmWindowPosChanging || m == wmShowWindow) {
					dwmExitPostCloseMsgs++
				}
			}
			runSubclassed(rwDwmExit, nil, func() {
				rwDwmExit.SetFullScreen(false)
			})
			dwmExtendFrameIntoClientAreaFn = origDwmFn
			if !dwmExitCalled || !rwDwmExit.closed || rwDwmExit.geomPhase != win32PhaseIdle ||
				rwDwmExit.pendingGeom != win32PendingNone || rwDwmExit.savedRestore.hasPlacement() ||
				dwmExitPostCloseMsgs != 0 {
				t.Fatalf("reentrant Close in legacyOverlayFrame exitFullScreen DWM: called=%v closed=%v phase=%v pending=%v hasPlacement=%v postMsgs=%d",
					dwmExitCalled, rwDwmExit.closed, rwDwmExit.geomPhase, rwDwmExit.pendingGeom,
					rwDwmExit.savedRestore.hasPlacement(), dwmExitPostCloseMsgs)
			}
		})
	})
}

func TestWindowPlacementWin32(t *testing.T) {
	runHarness(t, func(h *harness) {
		var displays []win32Display
		h.do(func() {
			displays = queryWin32Displays()
		})
		if len(displays) == 0 {
			t.Fatal("queryWin32Displays returned empty list")
		}
		primary := displays[0]
		for _, d := range displays {
			if d.primary {
				primary = d
				break
			}
		}

		// 1. Capture, move, Close snapshot and restore round-trip.
		w1 := h.open(platform.WindowOptions{
			Title:     "win32-placement-save",
			Width:     360,
			Height:    260,
			Resizable: true,
		}, &recorder{})
		h.activate(w1)

		targetX := primary.work.left + 48
		targetY := primary.work.top + 36
		h.place(w1, targetX, targetY)

		var savedPl string
		var savedW, savedH float32
		var wr1 rect
		h.do(func() {
			wr1 = windowRect(w1.hwnd)
			w1.Close()
			savedPl = w1.Placement()
			savedW, savedH = w1.NormalSize()
		})
		dec1, ok := decodeWin32Placement(savedPl)
		if !ok {
			t.Fatalf("post-Close Placement() invalid: %q", savedPl)
		}
		wantWS := win32ScreenToWorkspace(wr1, primary.bounds, primary.work)
		if dec1.normal != wantWS {
			t.Fatalf("saved normalPosition = %+v, want %+v", dec1.normal, wantWS)
		}

		w2 := h.open(platform.WindowOptions{
			Title:     "win32-placement-restore",
			Width:     savedW,
			Height:    savedH,
			Resizable: true,
			Placement: savedPl,
		}, &recorder{})
		h.do(func() {
			defer w2.Close()
			wr2 := windowRect(w2.hwnd)
			if wr2 != wr1 {
				t.Fatalf("restored windowRect = %+v, want %+v", wr2, wr1)
			}
		})

		// 2. Off-screen placement clamps into target work area; foreign tag is discarded.
		offscreen := encodeWin32Placement(win32SavedPlacement{
			normal:  rect{primary.work.right + 400, primary.work.top - 500, primary.work.right + 800, primary.work.top - 100},
			device:  primary.device,
			monitor: primary.bounds,
			dpi:     primary.dpi,
		})
		wClamp := h.open(platform.WindowOptions{
			Title:     "win32-placement-clamp",
			Width:     360,
			Height:    240,
			Resizable: true,
			Placement: offscreen,
		}, &recorder{})
		h.do(func() {
			defer wClamp.Close()
			wr := windowRect(wClamp.hwnd)
			if wr.left < primary.work.left || wr.top < primary.work.top ||
				wr.right > primary.work.right || wr.bottom > primary.work.bottom {
				t.Fatalf("clamped windowRect %+v exceeds work area %+v", wr, primary.work)
			}
		})

		wForeign := h.open(platform.WindowOptions{
			Title:     "win32-placement-foreign",
			Width:     340,
			Height:    220,
			Resizable: true,
			Hidden:    true,
			Placement: "darwin:v1 x=10 y=20 w=400 h=300 dx=0 dy=0 dw=1920 dh=1080",
		}, &recorder{})
		h.do(func() {
			defer wForeign.Close()
			if wForeign.pendingPlacement != "" || wForeign.Placement() != "" {
				t.Fatalf("foreign placement kept on hidden window: pending=%q pl=%q",
					wForeign.pendingPlacement, wForeign.Placement())
			}
		})

		// 3. Initial Maximized & FullScreen restore exact normal position, and Hidden applies on first Activate.
		wsInit := win32ScreenToWorkspace(rect{targetX, targetY, targetX + 380, targetY + 280}, primary.bounds, primary.work)
		initPl := encodeWin32Placement(win32SavedPlacement{
			normal:  wsInit,
			device:  primary.device,
			monitor: primary.bounds,
			dpi:     primary.dpi,
		})
		wMax := h.open(platform.WindowOptions{
			Title:     "win32-placement-init-max",
			Width:     360,
			Height:    240,
			Resizable: true,
			State:     platform.WindowStateMaximized,
			Placement: initPl,
		}, &recorder{})
		h.do(func() {
			defer wMax.Close()
			if wMax.State() != platform.WindowStateMaximized {
				t.Fatalf("initial State() = %v, want Maximized", wMax.State())
			}
			wMax.SetMaximized(false)
			wr := windowRect(wMax.hwnd)
			if wr.left != targetX || wr.top != targetY {
				t.Fatalf("unmaximized origin = (%d,%d), want (%d,%d)", wr.left, wr.top, targetX, targetY)
			}
		})

		wFS := h.open(platform.WindowOptions{
			Title:     "win32-placement-init-fs",
			Width:     360,
			Height:    240,
			Resizable: true,
			State:     platform.WindowStateFullScreen,
			Placement: initPl,
		}, &recorder{})
		h.do(func() {
			defer wFS.Close()
			if wFS.State() != platform.WindowStateFullScreen || wFS.Placement() == "" {
				t.Fatalf("initial FullScreen state=%v pl=%q, want FullScreen / non-empty placement",
					wFS.State(), wFS.Placement())
			}
			wFS.SetFullScreen(false)
			wr := windowRect(wFS.hwnd)
			if wr.left != targetX || wr.top != targetY {
				t.Fatalf("exited fullscreen origin = (%d,%d), want (%d,%d)", wr.left, wr.top, targetX, targetY)
			}
		})

		wMin := h.open(platform.WindowOptions{
			Title:     "win32-placement-huge-min",
			Width:     600,
			Height:    400,
			MinWidth:  10000,
			MinHeight: 10000,
			Resizable: true,
		}, &recorder{})
		h.do(func() {
			defer wMin.Close()
			wr := windowRect(wMin.hwnd)
			if wr.width() > primary.work.width() || wr.height() > primary.work.height() {
				t.Fatalf("MinSize > workarea overflowed rect %+v vs work %+v", wr, primary.work)
			}
		})

		wHid := h.open(platform.WindowOptions{
			Title:     "win32-placement-hidden",
			Width:     320,
			Height:    220,
			Resizable: true,
			Hidden:    true,
			Placement: initPl,
		}, &recorder{})
		var hidErr string
		h.do(func() {
			if pl := wHid.Placement(); pl != "" {
				hidErr = fmt.Sprintf("hidden initial Placement() = %q, want empty", pl)
				return
			}
			wHid.SetSize(380, 260)
			if pl := wHid.Placement(); pl != "" {
				hidErr = fmt.Sprintf("hidden SetSize leaked Placement() = %q, want empty", pl)
				return
			}
			wHid.Activate()
			wr := windowRect(wHid.hwnd)
			gotW, gotH, _ := wHid.Size()
			shownPl := wHid.Placement()
			if wr.left != targetX || wr.top != targetY || !near(gotW, 380) || !near(gotH, 260) || shownPl == "" {
				hidErr = fmt.Sprintf("hidden first Activate: rect=%+v size=%vx%v pl=%q, want (%d,%d) 380x260",
					wr, gotW, gotH, shownPl, targetX, targetY)
				return
			}
			wHid.Hide()
			if gotFrozen := wHid.Placement(); gotFrozen != shownPl || gotFrozen == "" {
				hidErr = fmt.Sprintf("stage-2 Hide Placement() = %q, want frozen %q", gotFrozen, shownPl)
				return
			}
		})
		if hidErr != "" {
			h.fatalf("%s", hidErr)
		}

		// 4. Synchronous reentrant Hide() / Close() inside Activate() must
		// abort first show without leaking savedPlacement.
		defer h.do(wHid.Close)
		var reenterErr string
		h.do(func() {
			failf := func(format string, args ...any) {
				if reenterErr == "" {
					reenterErr = fmt.Sprintf(format, args...)
				}
			}

			var wFocusHide *window
			frHide := &focusReentryRecorder{}
			blockFocusHide := true
			frHide.onFocus = func(f bool) {
				if f && blockFocusHide && wFocusHide != nil {
					wFocusHide.Hide()
				}
			}
			pw, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-reenter-hide", Width: 320, Height: 220, Resizable: true, Hidden: true,
				State: platform.WindowStateMaximized, Placement: initPl,
			}, frHide)
			if err != nil {
				failf("NewWindow reenter-hide: %v", err)
				return
			}
			wFocusHide = pw.(*window)
			defer wFocusHide.Close()
			wFocusHide.Activate()
			if !wFocusHide.hidden || call(procIsWindowVisible, wFocusHide.hwnd) != 0 ||
				wFocusHide.State() != platform.WindowStateNormal || wFocusHide.pendingGeom != win32PendingNone ||
				wFocusHide.isInitializingGeometry() ||
				slices.Contains(frHide.visibility, true) ||
				wFocusHide.Placement() != "" || wFocusHide.pendingPlacement != initPl {
				failf("reentrant Hide in Activate leaked state: hidden=%v vis=%v events=%v state=%v phase=%v pending=%v init=%v pl=%q pendingPl=%q",
					wFocusHide.hidden, call(procIsWindowVisible, wFocusHide.hwnd) != 0, frHide.visibility,
					wFocusHide.State(), wFocusHide.geomPhase, wFocusHide.pendingGeom, wFocusHide.isInitializingGeometry(),
					wFocusHide.Placement(), wFocusHide.pendingPlacement)
				return
			}
			// Retrying Activate after clearing reentrant Hide consumes preserved pendingPlacement.
			blockFocusHide = false
			wFocusHide.Activate()
			wrRetry := windowRect(wFocusHide.hwnd)
			if wrRetry.left != targetX || wrRetry.top != targetY || wFocusHide.Placement() == "" || wFocusHide.pendingPlacement != "" {
				failf("retry Activate after reentrant Hide: rect=%+v pl=%q pending=%q, want (%d,%d)",
					wrRetry, wFocusHide.Placement(), wFocusHide.pendingPlacement, targetX, targetY)
				return
			}

			// Reentrant Hide() followed immediately by Activate() inside first-show Activate()
			// invalidates the outer geomInit token so only the inner Activate emits VisibilityChanged(true).
			wFocusHide.Activate()
			var wHideReactivate *window
			hideReactivateFired := false
			frHideReactivate := &focusReentryRecorder{}
			frHideReactivate.onFocus = func(f bool) {
				if f && !hideReactivateFired && wHideReactivate != nil {
					hideReactivateFired = true
					wHideReactivate.Hide()
					wHideReactivate.Activate()
				}
			}
			pwHR, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-reenter-hide-activate", Width: 320, Height: 220, Resizable: true, Hidden: true,
				State: platform.WindowStateMaximized, Placement: initPl,
			}, frHideReactivate)
			if err != nil {
				failf("NewWindow reenter-hide-activate: %v", err)
				return
			}
			wHideReactivate = pwHR.(*window)
			defer wHideReactivate.Close()
			wHideReactivate.Activate()
			visTrue, visFalse := 0, 0
			for _, v := range frHideReactivate.visibility {
				if v {
					visTrue++
				} else {
					visFalse++
				}
			}
			if !hideReactivateFired || wHideReactivate.closed || wHideReactivate.hidden ||
				call(procIsWindowVisible, wHideReactivate.hwnd) == 0 ||
				wHideReactivate.isInitializingGeometry() ||
				wHideReactivate.pendingGeom != win32PendingNone ||
				wHideReactivate.pendingPlacement != "" || wHideReactivate.Placement() == "" ||
				wHideReactivate.State() != platform.WindowStateNormal ||
				visTrue != 1 || visFalse != 1 {
				failf("reentrant Hide+Activate in first Activate: fired=%v closed=%v hidden=%v visible=%v init=%v pending=%v pendingPl=%q pl=%q state=%v vis=%v",
					hideReactivateFired, wHideReactivate.closed, wHideReactivate.hidden,
					call(procIsWindowVisible, wHideReactivate.hwnd) != 0,
					wHideReactivate.isInitializingGeometry(), wHideReactivate.pendingGeom,
					wHideReactivate.pendingPlacement, wHideReactivate.Placement(),
					wHideReactivate.State(), frHideReactivate.visibility)
				return
			}

			// Calling Hide() on an already-hidden window cancels deferred initial Maximized/FullScreen
			// so the subsequent first Activate() lands in Normal.
			for _, initState := range []platform.WindowState{platform.WindowStateMaximized, platform.WindowStateFullScreen} {
				ok := func() bool {
					frHiddenCancel := &focusReentryRecorder{}
					pwHCancel, err := h.p.NewWindow(platform.WindowOptions{
						Title: "win32-hidden-hide-cancels-pending", Width: 320, Height: 220, Resizable: true, Hidden: true,
						State: initState, Placement: initPl,
					}, frHiddenCancel)
					if err != nil {
						failf("NewWindow hidden-cancel(%v): %v", initState, err)
						return false
					}
					wCancel := pwHCancel.(*window)
					defer wCancel.Close()
					if !wCancel.hidden || wCancel.pendingGeom != win32InitialPendingAction(initState) {
						failf("hidden-cancel(%v) initial state: hidden=%v pending=%v", initState, wCancel.hidden, wCancel.pendingGeom)
						return false
					}
					wCancel.Hide()
					if !wCancel.hidden || wCancel.pendingGeom != win32PendingNone || len(frHiddenCancel.visibility) != 0 {
						failf("Hide() on hidden window(%v): hidden=%v pending=%v vis=%v", initState, wCancel.hidden, wCancel.pendingGeom, frHiddenCancel.visibility)
						return false
					}
					wCancel.Activate()
					if wCancel.hidden || call(procIsWindowVisible, wCancel.hwnd) == 0 ||
						wCancel.State() != platform.WindowStateNormal || call(procIsZoomed, wCancel.hwnd) != 0 ||
						wCancel.geomPhase.isFullScreen() || wCancel.pendingGeom != win32PendingNone {
						failf("Activate() after hidden Hide(%v): hidden=%v visible=%v state=%v zoomed=%v phase=%v pending=%v",
							initState, wCancel.hidden, call(procIsWindowVisible, wCancel.hwnd) != 0,
							wCancel.State(), call(procIsZoomed, wCancel.hwnd) != 0, wCancel.geomPhase, wCancel.pendingGeom)
						return false
					}
					return true
				}()
				if !ok {
					return
				}
			}

			// First-show Activate() while geomPhase is already FullScreen still arms geomInit,
			// so reentrant Hide()+Activate() aborts the outer call and emits VisibilityChanged(true) once.
			wFocusHide.Activate()
			var wHidFS *window
			hidFSFired := false
			frHidFS := &focusReentryRecorder{}
			frHidFS.onFocus = func(f bool) {
				if f && !hidFSFired && wHidFS != nil {
					hidFSFired = true
					wHidFS.Hide()
					wHidFS.Activate()
				}
			}
			pwHFS, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-hidden-fullscreen-reenter", Width: 320, Height: 220, Resizable: true, Hidden: true,
				Placement: initPl,
			}, frHidFS)
			if err != nil {
				failf("NewWindow hidden-fullscreen-reenter: %v", err)
				return
			}
			wHidFS = pwHFS.(*window)
			defer wHidFS.Close()
			wpHFS := windowPlacement{length: uint32(unsafe.Sizeof(windowPlacement{}))}
			call(procGetWindowPlacement, wHidFS.hwnd, uintptr(unsafe.Pointer(&wpHFS)))
			wHidFS.savedRestore = win32SavedRestore{
				style:     call(procGetWindowLongPtrW, wHidFS.hwnd, gwlStyle),
				placement: wpHFS,
			}
			wHidFS.geomPhase = win32PhaseFullScreen
			wHidFS.Activate()
			fsVisTrue, fsVisFalse := 0, 0
			for _, v := range frHidFS.visibility {
				if v {
					fsVisTrue++
				} else {
					fsVisFalse++
				}
			}
			if !hidFSFired || wHidFS.closed || wHidFS.hidden ||
				call(procIsWindowVisible, wHidFS.hwnd) == 0 ||
				wHidFS.isInitializingGeometry() || wHidFS.geomPhase != win32PhaseIdle ||
				wHidFS.pendingGeom != win32PendingNone || wHidFS.Placement() == "" ||
				fsVisTrue != 1 || fsVisFalse != 1 {
				failf("hidden-fullscreen first Activate Hide+Activate: fired=%v closed=%v hidden=%v visible=%v init=%v phase=%v pending=%v pl=%q vis=%v",
					hidFSFired, wHidFS.closed, wHidFS.hidden, call(procIsWindowVisible, wHidFS.hwnd) != 0,
					wHidFS.isInitializingGeometry(), wHidFS.geomPhase, wHidFS.pendingGeom, wHidFS.Placement(), frHidFS.visibility)
				return
			}

			// Reentrant SetFullScreen(true) inside first-show Activate() suppresses callbacks during
			// geomInit and reconciles StateChanged + overlay TitleBarChanged once geomInit ends.
			wFocusHide.Activate()
			var wReenterFS *window
			reenterFSFired := false
			reenterFSSuppressedOK := false
			frReenterFS := &focusReentryRecorder{}
			frReenterFS.onFocus = func(f bool) {
				if f && !reenterFSFired && wReenterFS != nil {
					reenterFSFired = true
					stateBefore := frReenterFS.stateChanges
					barBefore := frReenterFS.titleBarChanges
					wReenterFS.SetFullScreen(true)
					reenterFSSuppressedOK = wReenterFS.isInitializingGeometry() &&
						frReenterFS.stateChanges == stateBefore &&
						frReenterFS.titleBarChanges == barBefore
				}
			}
			pwRFS, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-reenter-fullscreen-overlay", Width: 320, Height: 220, Resizable: true, Hidden: true,
				TitleBar: platform.TitleBarOverlay, Placement: initPl,
			}, frReenterFS)
			if err != nil {
				failf("NewWindow reenter-fullscreen-overlay: %v", err)
				return
			}
			wReenterFS = pwRFS.(*window)
			defer wReenterFS.Close()
			wReenterFS.Activate()
			if !reenterFSFired || !reenterFSSuppressedOK ||
				wReenterFS.State() != platform.WindowStateFullScreen ||
				wReenterFS.reportedState != platform.WindowStateFullScreen ||
				wReenterFS.reportedTitleBar != win32TitleBarFullScreen ||
				frReenterFS.stateChanges != 1 || frReenterFS.titleBarChanges != 1 ||
				!slices.Equal(frReenterFS.visibility, []bool{true}) {
				failf("reentrant SetFullScreen during first Activate: fired=%v suppressed=%v state=%v reported=%v bar=%v stateCbs=%d barCbs=%d vis=%v",
					reenterFSFired, reenterFSSuppressedOK, wReenterFS.State(), wReenterFS.reportedState, wReenterFS.reportedTitleBar,
					frReenterFS.stateChanges, frReenterFS.titleBarChanges, frReenterFS.visibility)
				return
			}
			wReenterFS.SetFullScreen(false)
			if wReenterFS.State() != platform.WindowStateNormal ||
				wReenterFS.reportedState != platform.WindowStateNormal ||
				wReenterFS.reportedTitleBar != win32TitleBarNormal ||
				frReenterFS.stateChanges != 2 || frReenterFS.titleBarChanges != 2 {
				failf("exit FullScreen after reentrant first Activate: state=%v reported=%v bar=%v stateCbs=%d barCbs=%d",
					wReenterFS.State(), wReenterFS.reportedState, wReenterFS.reportedTitleBar, frReenterFS.stateChanges, frReenterFS.titleBarChanges)
				return
			}

			// Non-first Activate() (wasHidden=true, firstShow=false) reentering SetFullScreen(true)
			// inside FocusChanged emits TitleBarChanged once via idempotent reportedTitleBar.
			wReenterFS.Hide()
			wFocusHide.Activate()
			nonFirstFSFired := false
			barBeforeNonFirst := frReenterFS.titleBarChanges
			stateBeforeNonFirst := frReenterFS.stateChanges
			frReenterFS.onFocus = func(f bool) {
				if f && !nonFirstFSFired {
					nonFirstFSFired = true
					wReenterFS.SetFullScreen(true)
				}
			}
			wReenterFS.Activate()
			frReenterFS.onFocus = nil
			if !nonFirstFSFired || wReenterFS.State() != platform.WindowStateFullScreen ||
				wReenterFS.reportedTitleBar != win32TitleBarFullScreen ||
				frReenterFS.titleBarChanges-barBeforeNonFirst != 1 ||
				frReenterFS.stateChanges-stateBeforeNonFirst != 1 {
				failf("non-first Activate reentrant SetFullScreen: fired=%v state=%v bar=%v barDelta=%d stateDelta=%d",
					nonFirstFSFired, wReenterFS.State(), wReenterFS.reportedTitleBar,
					frReenterFS.titleBarChanges-barBeforeNonFirst, frReenterFS.stateChanges-stateBeforeNonFirst)
				return
			}

			// First-show Activate() reentering SetFullScreen(true) inside post-geomInit Resized()
			// emits TitleBarChanged exactly once without duplicate emission in Activate's tail.
			wFocusHide.Activate()
			var wResFS *window
			resFSFired := false
			frResFS := &focusReentryRecorder{}
			frResFS.onResized = func() {
				if !resFSFired && wResFS != nil {
					resFSFired = true
					wResFS.SetFullScreen(true)
				}
			}
			pwResFS, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-resized-reenter-fullscreen", Width: 320, Height: 220, Resizable: true, Hidden: true,
				TitleBar: platform.TitleBarOverlay, Placement: initPl,
			}, frResFS)
			if err != nil {
				failf("NewWindow resized-reenter-fullscreen: %v", err)
				return
			}
			wResFS = pwResFS.(*window)
			defer wResFS.Close()
			wResFS.reported = [3]float32{1, 1, 1} // force post-geomInit reportSize() to invoke Resized()
			wResFS.Activate()
			if !resFSFired || wResFS.State() != platform.WindowStateFullScreen ||
				wResFS.reportedTitleBar != win32TitleBarFullScreen ||
				frResFS.titleBarChanges != 1 || frResFS.stateChanges != 1 {
				failf("post-geomInit Resized reentrant SetFullScreen: fired=%v state=%v bar=%v barCbs=%d stateCbs=%d",
					resFSFired, wResFS.State(), wResFS.reportedTitleBar, frResFS.titleBarChanges, frResFS.stateChanges)
				return
			}

			// First-show Activate() reentering SetFullScreen(true) inside post-geomInit StateChanged()
			// emits TitleBarChanged exactly once without duplicate emission in Activate's tail.
			wFocusHide.Activate()
			var wStateFS *window
			stateFSMaxTriggered := false
			stateFSFired := false
			frStateFS := &focusReentryRecorder{}
			frStateFS.onFocus = func(f bool) {
				if f && !stateFSMaxTriggered && wStateFS != nil {
					stateFSMaxTriggered = true
					wStateFS.SetMaximized(true)
				}
			}
			frStateFS.onStateChanged = func() {
				if !stateFSFired && wStateFS != nil {
					stateFSFired = true
					wStateFS.SetFullScreen(true)
				}
			}
			pwStateFS, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-state-reenter-fullscreen", Width: 320, Height: 220, Resizable: true, Hidden: true,
				TitleBar: platform.TitleBarOverlay, Placement: initPl,
			}, frStateFS)
			if err != nil {
				failf("NewWindow state-reenter-fullscreen: %v", err)
				return
			}
			wStateFS = pwStateFS.(*window)
			defer wStateFS.Close()
			wStateFS.Activate()
			if !stateFSMaxTriggered || !stateFSFired ||
				wStateFS.State() != platform.WindowStateFullScreen ||
				wStateFS.reportedState != platform.WindowStateFullScreen ||
				wStateFS.reportedTitleBar != win32TitleBarFullScreen ||
				frStateFS.titleBarChanges != 1 {
				failf("post-geomInit StateChanged reentrant SetFullScreen: maxTrig=%v fired=%v state=%v reported=%v bar=%v barCbs=%d",
					stateFSMaxTriggered, stateFSFired, wStateFS.State(), wStateFS.reportedState, wStateFS.reportedTitleBar, frStateFS.titleBarChanges)
				return
			}

			// Reentrant SetMaximized(true) inside first-show Activate() suppresses callbacks during
			// geomInit and reconciles StateChanged + overlay TitleBarChanged once geomInit ends.
			wFocusHide.Activate()
			var wReenterMax *window
			reenterMaxFired := false
			reenterMaxSuppressedOK := false
			frReenterMax := &focusReentryRecorder{}
			frReenterMax.onFocus = func(f bool) {
				if f && !reenterMaxFired && wReenterMax != nil {
					reenterMaxFired = true
					stateBefore := frReenterMax.stateChanges
					barBefore := frReenterMax.titleBarChanges
					wReenterMax.SetMaximized(true)
					reenterMaxSuppressedOK = wReenterMax.isInitializingGeometry() &&
						frReenterMax.stateChanges == stateBefore &&
						frReenterMax.titleBarChanges == barBefore
				}
			}
			pwRMax, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-reenter-maximized-overlay", Width: 320, Height: 220, Resizable: true, Hidden: true,
				TitleBar: platform.TitleBarOverlay, Placement: initPl,
			}, frReenterMax)
			if err != nil {
				failf("NewWindow reenter-maximized-overlay: %v", err)
				return
			}
			wReenterMax = pwRMax.(*window)
			defer wReenterMax.Close()
			wReenterMax.Activate()
			if !reenterMaxFired || !reenterMaxSuppressedOK ||
				wReenterMax.State() != platform.WindowStateMaximized ||
				wReenterMax.reportedState != platform.WindowStateMaximized ||
				wReenterMax.reportedTitleBar != win32TitleBarMaximized ||
				frReenterMax.stateChanges != 1 || frReenterMax.titleBarChanges != 1 ||
				!slices.Equal(frReenterMax.visibility, []bool{true}) {
				failf("reentrant SetMaximized during first Activate: fired=%v suppressed=%v state=%v reported=%v bar=%v stateCbs=%d barCbs=%d vis=%v",
					reenterMaxFired, reenterMaxSuppressedOK, wReenterMax.State(), wReenterMax.reportedState,
					wReenterMax.reportedTitleBar, frReenterMax.stateChanges, frReenterMax.titleBarChanges, frReenterMax.visibility)
				return
			}
			wReenterMax.SetMaximized(false)
			if wReenterMax.State() != platform.WindowStateNormal ||
				wReenterMax.reportedState != platform.WindowStateNormal ||
				wReenterMax.reportedTitleBar != win32TitleBarNormal ||
				frReenterMax.stateChanges != 2 || frReenterMax.titleBarChanges != 2 {
				failf("restore Normal after reentrant maximized first Activate: state=%v reported=%v bar=%v stateCbs=%d barCbs=%d",
					wReenterMax.State(), wReenterMax.reportedState, wReenterMax.reportedTitleBar,
					frReenterMax.stateChanges, frReenterMax.titleBarChanges)
				return
			}

			// Synchronous Close() inside SW_HIDE blur callback during first-show Hide() keeps
			// geomInit active across ShowWindow(swHide) so retire() cannot write dirty savedPlacement.
			wFocusHide.Activate()
			var wHideClose *window
			hideTriggered := false
			blurCloseTriggered := false
			frHideClose := &focusReentryRecorder{}
			frHideClose.onFocus = func(f bool) {
				if wHideClose == nil {
					return
				}
				if f && !hideTriggered {
					hideTriggered = true
					wHideClose.Hide()
				} else if !f && hideTriggered && !wHideClose.hidden && !wHideClose.closed {
					blurCloseTriggered = true
					wHideClose.Close()
				}
			}
			pwHC, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-hide-swhide-close", Width: 320, Height: 220, Resizable: true, Hidden: true,
				State: platform.WindowStateMaximized, Placement: initPl,
			}, frHideClose)
			if err != nil {
				failf("NewWindow hide-swhide-close: %v", err)
				return
			}
			wHideClose = pwHC.(*window)
			defer wHideClose.Close()
			wHideClose.Activate()
			if !hideTriggered || !blurCloseTriggered || !wHideClose.closed ||
				slices.Contains(frHideClose.visibility, true) || wHideClose.Placement() != "" {
				failf("first-show Hide()->SW_HIDE->Close() leaked state: hide=%v blurClose=%v closed=%v vis=%v pl=%q",
					hideTriggered, blurCloseTriggered, wHideClose.closed, frHideClose.visibility, wHideClose.Placement())
				return
			}

			var wVisClose *window
			frClose := &focusReentryRecorder{}
			frClose.onVisibility = func(v bool) {
				if v && wVisClose != nil {
					wVisClose.Close()
				}
			}
			pw2, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-reenter-close", Width: 320, Height: 220, Resizable: true, Hidden: true,
				State: platform.WindowStateMaximized,
			}, frClose)
			if err != nil {
				failf("NewWindow reenter-close: %v", err)
				return
			}
			wVisClose = pw2.(*window)
			wVisClose.Activate()
			if !wVisClose.closed {
				wVisClose.Close()
				failf("reentrant Close in VisibilityChanged did not stay closed")
				return
			}

			// Reentrant Hide() inside Resized() before VisibilityChanged(true) skips VisibilityChanged(true) and maximize.
			var wResHide *window
			frRes := &focusReentryRecorder{}
			frRes.onResized = func() {
				if wResHide != nil && !wResHide.hidden {
					wResHide.Hide()
				}
			}
			pw3, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-activate-reenter-resized", Width: 320, Height: 220, Resizable: true, Hidden: true,
				State: platform.WindowStateMaximized,
			}, frRes)
			if err != nil {
				failf("NewWindow reenter-resized: %v", err)
				return
			}
			wResHide = pw3.(*window)
			defer wResHide.Close()
			wResHide.normalWidth = 420 // trigger reportSize() inside Activate()
			wResHide.Activate()
			if !wResHide.hidden || slices.Contains(frRes.visibility, true) ||
				!slices.Contains(frRes.visibility, false) || wResHide.State() != platform.WindowStateNormal {
				failf("reentrant Hide in Resized: hidden=%v vis=%v state=%v",
					wResHide.hidden, frRes.visibility, wResHide.State())
				return
			}

			// rollbackPlacement restores origRect on a live HWND, re-reads DPI/client area, and returns zeroed plan/false.
			if wHid.closed {
				failf("wHid unexpectedly closed before rollbackPlacement check")
				return
			}
			wHid.Activate()
			orig := windowRect(wHid.hwnd)
			if orig.width() <= 0 || orig.height() <= 0 {
				failf("wHid live orig rect invalid: %+v", orig)
				return
			}
			moved := rect{orig.left + 30, orig.top + 20, orig.right + 80, orig.bottom + 60}
			wHid.setWindowRect(moved, swpNoZOrder|swpNoActivate|swpFrameChanged)
			rbPlan, rbOK := wHid.rollbackPlacement(orig)
			afterRB := windowRect(wHid.hwnd)
			if rbOK || rbPlan != (win32RestorePlan{}) || afterRB != orig {
				failf("rollbackPlacement = (%+v, %v) rect=%+v, want zero/false rect=%+v", rbPlan, rbOK, afterRB, orig)
				return
			}

			// Non-minimized WM_SIZE recovers full client width from GetClientRect when 16-bit lParam wraps to 0.
			crExpected := clientRect(wHid.hwnd)
			wHid.resized(sizeRestored, uintptr(0)|uintptr(crExpected.height())<<16)
			if wHid.width != crExpected.width() || wHid.height != crExpected.height() {
				failf("WM_SIZE 16-bit wrap recovery = %dx%d, want %dx%d",
					wHid.width, wHid.height, crExpected.width(), crExpected.height())
				return
			}

			// Hidden oversized window with wrapped multi-row menu preserves 66-B pre-clamped NormalSize
			// (not overwritten by NewWindow:219) and runs menu-wrap height shrinkage even while Hidden: true.
			wideMenu := make([]platform.Menu, 16)
			for i := range wideMenu {
				wideMenu[i] = platform.Menu{
					Title: fmt.Sprintf("MenuSection%02d", i),
					Items: []platform.MenuItem{{ID: fmt.Sprintf("item-%d", i), Title: "Item"}},
				}
			}
			h.p.SetMenus(wideMenu, nil)
			defer h.p.SetMenus(nil, nil)
			pwBigHid, err := h.p.NewWindow(platform.WindowOptions{
				Title:     "win32-hidden-66b-no-overwrite",
				Width:     300,
				Height:    10000,
				Resizable: true,
				Hidden:    true,
			}, &recorder{})
			if err != nil {
				failf("NewWindow hidden oversized: %v", err)
				return
			}
			wBigHid := pwBigHid.(*window)
			defer wBigHid.Close()
			if wBigHid.Placement() != "" {
				failf("hidden oversized Placement() = %q, want empty", wBigHid.Placement())
				return
			}
			measuredBig := wBigHid.outer(physical(wBigHid.normalWidth, wBigHid.scale()), physical(wBigHid.normalHeight, wBigHid.scale()))
			if measuredBig.width() > primary.work.width() || measuredBig.height() > primary.work.height() {
				failf("hidden oversized wrapped-menu outer %+v overflowed workarea %+v", measuredBig, primary.work)
				return
			}
		})
		if reenterErr != "" {
			t.Error(reenterErr)
		}

		// 5. NewWindow posts opening focus after the caller owns the handle.
		// By then the maximized window has been shown, so Hide freezes its placement.
		var wInitMax *window
		var firstPlacement, initErr string
		fr := &focusReentryRecorder{}
		fr.onFocus = func(f bool) {
			if f && wInitMax != nil {
				wInitMax.Hide()
			}
		}
		h.do(func() {
			pw, err := h.p.NewWindow(platform.WindowOptions{
				Title: "win32-initmax-reenter-hide", Width: 320, Height: 220, Resizable: true,
				State: platform.WindowStateMaximized, Placement: initPl,
			}, fr)
			if err != nil {
				initErr = fmt.Sprintf("NewWindow init-max: %v", err)
				return
			}
			wInitMax = pw.(*window)
			firstPlacement = wInitMax.Placement()
			_, valid := decodeWin32Placement(firstPlacement)
			visible := call(procIsWindowVisible, wInitMax.hwnd) != 0
			if len(fr.focus) != 0 || !visible || wInitMax.State() != platform.WindowStateMaximized || !valid {
				initErr = fmt.Sprintf("at NewWindow return: focus=%v visible=%v state=%v pl=%q",
					fr.focus, visible, wInitMax.State(), firstPlacement)
			}
		})
		if wInitMax != nil {
			defer h.do(wInitMax.Close)
		}
		if initErr != "" {
			h.fatalf("%s", initErr)
		}
		h.waitFor("deferred opening focus to hide the maximized window and freeze placement", func() bool {
			return slices.Contains(fr.focus, true) && wInitMax.hidden && call(procIsWindowVisible, wInitMax.hwnd) == 0 &&
				slices.Contains(fr.visibility, false) && wInitMax.Placement() == firstPlacement
		}, func() string {
			return fmt.Sprintf("focus=%v hidden=%v visible=%v events=%v pl=%q want=%q", fr.focus, wInitMax.hidden,
				call(procIsWindowVisible, wInitMax.hwnd) != 0, fr.visibility, wInitMax.Placement(), firstPlacement)
		})
	})
}
