//go:build darwin && !ios && arm64

package darwin

import (
	"slices"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// Full-screen transitions animate for about a second, longer on a busy
// machine.
const fullScreenTimeout = 15 * time.Second

type windowState struct {
	visible, miniaturized, fullScreen, transition, key bool
}

func stateOf(t *testing.T, w *window) (s windowState) {
	t.Helper()
	onMain(t, func() {
		s = windowState{
			visible:      sendBool(w.nsWindow, "isVisible"),
			miniaturized: sendBool(w.nsWindow, "isMiniaturized"),
			fullScreen:   w.inFullScreen(),
			transition:   w.isFullScreenTransition(),
			key:          sendBool(w.nsWindow, "isKeyWindow"),
		}
	})
	return s
}

func waitState(t *testing.T, w *window, what string, timeout time.Duration, cond func(windowState) bool) {
	t.Helper()
	waitFor(t, what, timeout, func() bool { return cond(stateOf(t, w)) })
}

func visibilityOf(rec *recorder) (v []bool) {
	rec.get(func() { v = slices.Clone(rec.visibility) })
	return v
}

func lastFocus(rec *recorder) (focused, ok bool) {
	rec.get(func() {
		if n := len(rec.focus); n > 0 {
			focused, ok = rec.focus[n-1], true
		}
	})
	return focused, ok
}

func waitFocus(t *testing.T, rec *recorder, want bool) {
	t.Helper()
	waitFor(t, "focus report", 3*time.Second, func() bool {
		f, ok := lastFocus(rec)
		return ok && f == want
	})
}

func waitFrame(t *testing.T, w *window, rec *recorder) {
	t.Helper()
	var before int
	rec.get(func() { before = rec.frames })
	onMain(t, w.RequestFrame)
	waitFor(t, "a requested frame", 2*time.Second, func() (ok bool) {
		rec.get(func() { ok = rec.frames > before })
		return
	})
}

// enterFullScreen puts w into native full screen and waits until the
// transition has finished. It leaves full screen again at cleanup.
func enterFullScreen(t *testing.T, w *window) {
	t.Helper()
	onMain(t, func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
	waitState(t, w, "full screen", fullScreenTimeout, func(s windowState) bool { return s.fullScreen && !s.transition })
	t.Cleanup(func() { leaveFullScreen(t, w) })
}

func leaveFullScreen(t *testing.T, w *window) {
	t.Helper()
	waitState(t, w, "no full-screen transition", fullScreenTimeout, func(s windowState) bool { return !s.transition })
	if s := stateOf(t, w); s.fullScreen {
		onMain(t, func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
		waitState(t, w, "out of full screen", fullScreenTimeout, func(s windowState) bool { return !s.fullScreen && !s.transition })
	}
}

func TestGUIHideActivate(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi hide", Width: 240, Height: 140}, rec)
	onMain(t, w.Activate)
	waitFocus(t, rec, true)

	onMain(t, func() { w.Hide(); w.Hide() })
	if s := stateOf(t, w); s.visible {
		t.Fatal("window visible after Hide")
	}
	if v := visibilityOf(rec); !slices.Equal(v, []bool{false}) {
		t.Fatalf("visibility after Hide = %v, want [false]", v)
	}
	waitFocus(t, rec, false)
	// Frames keep coming while hidden (fallback timer).
	waitFrame(t, w, rec)

	onMain(t, func() { w.Activate(); w.Activate() })
	if s := stateOf(t, w); !s.visible {
		t.Fatal("window not visible after Activate")
	}
	if v := visibilityOf(rec); !slices.Equal(v, []bool{false, true}) {
		t.Fatalf("visibility after Activate = %v, want [false true]", v)
	}
	waitFocus(t, rec, true)
	waitState(t, w, "key window", 3*time.Second, func(s windowState) bool { return s.key })
	waitFrame(t, w, rec)

	onMain(t, func() { w.Close(); w.Hide(); w.Activate() }) // closed: no-ops
	rec.get(func() {
		if rec.afterClose != 0 {
			t.Errorf("%d handler calls after Closed", rec.afterClose)
		}
	})
}

// The ui requests a frame when ordering out resigns key (FocusChanged runs
// inside orderOut:); that frame must not wait for the display link, which
// stops firing for the ordered-out window.
func TestGUIHideKeepsRequestedFrame(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi hide frame", Width: 240, Height: 140}, rec)
	onMain(t, w.Activate)
	waitFocus(t, rec, true)
	waitFrame(t, w, rec)
	time.Sleep(500 * time.Millisecond) // idle: the display link is paused
	var before int
	rec.get(func() {
		before = rec.frames
		rec.onFocus = func(focused bool) {
			if !focused {
				w.RequestFrame()
			}
		}
	})
	onMain(t, w.Hide)
	waitFor(t, "the frame requested while ordering out", 2*time.Second, func() (ok bool) {
		rec.get(func() { ok = rec.frames > before })
		return
	})
	waitFrame(t, w, rec)
}

func TestGUIWindowHiddenOption(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi hidden", Width: 260, Height: 150, Hidden: true}, rec)
	var width, height, scale float32
	onMain(t, func() { width, height, scale = w.Size() })
	if !approx(width, 260) || !approx(height, 150) || scale < 1 {
		t.Fatalf("Size of a hidden window = %v,%v,%v", width, height, scale)
	}
	if s := stateOf(t, w); s.visible {
		t.Fatal("window created with Hidden is visible")
	}
	waitFrame(t, w, rec)
	onMain(t, w.Hide) // already hidden: no-op
	if v := visibilityOf(rec); len(v) != 0 {
		t.Fatalf("visibility before Activate = %v, want none", v)
	}

	onMain(t, w.Activate)
	if s := stateOf(t, w); !s.visible {
		t.Fatal("window not visible after Activate")
	}
	if v := visibilityOf(rec); !slices.Equal(v, []bool{true}) {
		t.Fatalf("visibility = %v, want [true]", v)
	}
	waitFocus(t, rec, true)
	waitFrame(t, w, rec)
}

func TestGUIActivateRestoresMiniaturized(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi restore", Width: 220, Height: 120}, rec)
	onMain(t, func() { send(w.nsWindow, "miniaturize:", objc.ID(0)) })
	waitState(t, w, "miniaturized", 5*time.Second, func(s windowState) bool { return s.miniaturized })
	onMain(t, w.Activate)
	waitState(t, w, "restored", 5*time.Second, func(s windowState) bool { return !s.miniaturized && s.visible })
	if v := visibilityOf(rec); len(v) != 0 {
		t.Fatalf("visibility = %v, want none (miniaturized is not hidden)", v)
	}
}

// Hide in full screen leaves full screen first and orders the window out
// afterwards, so no black full-screen Space stays behind.
func TestGUIHideLeavesFullScreen(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi full screen hide", Width: 300, Height: 200, Resizable: true}, rec)
	onMain(t, w.Activate)
	enterFullScreen(t, w)

	var pending bool
	onMain(t, func() { w.Hide(); w.Hide(); pending = w.isHidePending() })
	if !pending {
		t.Fatal("Hide in full screen did not wait for the window to leave it")
	}
	if v := visibilityOf(rec); len(v) != 0 {
		t.Fatalf("visibility reported before leaving full screen: %v", v)
	}
	waitState(t, w, "hidden out of full screen", fullScreenTimeout, func(s windowState) bool {
		return !s.fullScreen && !s.transition && !s.visible
	})
	if v := visibilityOf(rec); !slices.Equal(v, []bool{false}) {
		t.Fatalf("visibility = %v, want [false]", v)
	}

	onMain(t, w.Activate)
	if s := stateOf(t, w); !s.visible || s.fullScreen {
		t.Fatalf("after Activate: %+v, want visible out of full screen", s)
	}
	if v := visibilityOf(rec); !slices.Equal(v, []bool{false, true}) {
		t.Fatalf("visibility = %v, want [false true]", v)
	}
}

// Activate while a Hide waits for the window to leave full screen cancels
// the Hide: the window ends visible, out of full screen.
func TestGUIActivateCancelsFullScreenHide(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi full screen cancel", Width: 300, Height: 200, Resizable: true}, rec)
	onMain(t, w.Activate)
	enterFullScreen(t, w)

	onMain(t, w.Hide)
	var leaving bool
	onMain(t, func() { leaving = w.isFullScreenTransition() || w.inFullScreen(); w.Activate() })
	if !leaving {
		t.Fatal("window left full screen before Activate; the test did not exercise a pending Hide")
	}
	waitState(t, w, "out of full screen", fullScreenTimeout, func(s windowState) bool { return !s.fullScreen && !s.transition })
	time.Sleep(300 * time.Millisecond)
	if s := stateOf(t, w); !s.visible || s.fullScreen {
		t.Fatalf("after cancelled Hide: %+v, want visible out of full screen", s)
	}
	if v := visibilityOf(rec); len(v) != 0 {
		t.Fatalf("visibility = %v, want none", v)
	}
}

// A Hide during the transition into full screen leaves full screen again
// once the window got there, then orders it out.
func TestGUIHideDuringFullScreenEnter(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi full screen enter hide", Width: 300, Height: 200, Resizable: true}, rec)
	onMain(t, w.Activate)
	t.Cleanup(func() { leaveFullScreen(t, w) })
	onMain(t, func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
	hid := false
	waitFor(t, "entering full screen", fullScreenTimeout, func() bool {
		onMain(t, func() {
			if w.isFullScreenTransition() {
				w.Hide()
				hid = true
			}
		})
		return hid
	})
	waitState(t, w, "hidden out of full screen", 2*fullScreenTimeout, func(s windowState) bool {
		return !s.fullScreen && !s.transition && !s.visible
	})
	if v := visibilityOf(rec); !slices.Equal(v, []bool{false}) {
		t.Fatalf("visibility = %v, want [false]", v)
	}
}

// Failed transitions end a pending Hide: a failed exit keeps the window
// shown in full screen, a failed enter leaves it windowed and orders it
// out. AppKit's notifications are sent directly.
func TestGUIFullScreenFailureEndsPendingHide(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi full screen failure", Width: 220, Height: 120, Resizable: true}, rec)
	var pending, visible bool
	onMain(t, func() {
		send(w.delegate, "windowWillExitFullScreen:", objc.ID(0))
		w.Hide()
		send(w.delegate, "windowDidFailToExitFullScreen:", objc.ID(0))
		pending, visible = w.isHidePending(), sendBool(w.nsWindow, "isVisible")
	})
	if pending || !visible || len(visibilityOf(rec)) != 0 {
		t.Fatalf("failed exit: pending=%v visible=%v visibility=%v, want the Hide dropped", pending, visible, visibilityOf(rec))
	}
	onMain(t, func() {
		send(w.delegate, "windowWillEnterFullScreen:", objc.ID(0))
		w.Hide()
		pending = w.isHidePending()
		send(w.delegate, "windowDidFailToEnterFullScreen:", objc.ID(0))
		visible = sendBool(w.nsWindow, "isVisible")
	})
	if !pending || visible || !slices.Equal(visibilityOf(rec), []bool{false}) {
		t.Fatalf("failed enter: pending before=%v visible=%v visibility=%v, want hidden", pending, visible, visibilityOf(rec))
	}
}

// fakeAppHandler is used on the UI thread only.
type fakeAppHandler struct {
	quits, terminates int
	reopens           []bool
	handleReopen      bool
}

func (h *fakeAppHandler) QuitRequested() { h.quits++ }
func (h *fakeAppHandler) Terminate()     { h.terminates++ }
func (h *fakeAppHandler) Reopen(hasVisibleWindows bool) bool {
	h.reopens = append(h.reopens, hasVisibleWindows)
	return h.handleReopen
}
func (h *fakeAppHandler) TrayAvailableChanged(bool) {}

func TestGUIAppHandler(t *testing.T) {
	requireGUI(t)
	h := &fakeAppHandler{}
	onMain(t, func() { gui.SetAppHandler(h) })
	t.Cleanup(func() { onMain(t, func() { gui.SetAppHandler(nil) }) })

	// A quit request goes to the handler; the loop keeps running.
	onMain(t, func() { send(gui.nsApp, "terminate:", objc.ID(0)) })
	time.Sleep(200 * time.Millisecond)
	var quits int
	onMain(t, func() { quits = h.quits })
	if quits != 1 {
		t.Fatalf("QuitRequested calls = %d, want 1", quits)
	}

	reopen := func(visible bool) (ret bool) {
		onMain(t, func() {
			ret = sendBool(gui.delegate, "applicationShouldHandleReopen:hasVisibleWindows:", gui.nsApp, visible)
		})
		return ret
	}
	for _, c := range []struct{ handle, visible bool }{{true, false}, {false, true}, {true, true}, {false, false}} {
		onMain(t, func() { h.handleReopen = c.handle })
		if ret := reopen(c.visible); ret != !c.handle {
			t.Errorf("handled=%v: delegate returned %v, want %v", c.handle, ret, !c.handle)
		}
		var last bool
		onMain(t, func() { last = h.reopens[len(h.reopens)-1] })
		if last != c.visible {
			t.Errorf("Reopen(%v), want Reopen(%v)", last, c.visible)
		}
	}

	var terminates int
	onMain(t, func() {
		send(gui.delegate, "applicationWillTerminate:", objc.ID(0))
		terminates = h.terminates
	})
	if terminates != 1 {
		t.Fatalf("Terminate calls = %d, want 1", terminates)
	}

	// Without a handler reopen keeps AppKit's default.
	onMain(t, func() { gui.SetAppHandler(nil) })
	if !reopen(false) {
		t.Error("without a handler the delegate should return YES")
	}
	onMain(t, func() { send(gui.delegate, "applicationWillTerminate:", objc.ID(0)) })
}

type deferredDestroyHandler struct {
	*recorder
	onClosed func()
}

func (h *deferredDestroyHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
	h.recorder.Closed()
}

func TestGUIDeferredDestroy(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	var (
		w       *window
		release func()
	)
	h := &deferredDestroyHandler{
		recorder: rec,
		onClosed: func() {
			dd, ok := any(w).(platform.DeferredDestroy)
			if !ok {
				t.Error("window does not implement platform.DeferredDestroy")
				return
			}
			release = dd.HoldDestroy()
		},
	}
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi deferred destroy", Width: 200, Height: 140, Hidden: true}, h)
		if err != nil {
			mainFail(err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() {
		if release != nil {
			release()
		}
		onMain(t, w.Close)
	})

	onMain(t, w.Close)
	if release == nil {
		t.Fatal("Closed did not acquire DeferredDestroy hold")
	}
	// Run several main-loop turns while held; native handles must stay alive.
	for range 3 {
		onMain(t, func() {})
	}
	var heldOK bool
	onMain(t, func() {
		heldOK = w.closed && !w.destroyed && w.nsWindow != 0 && w.view != 0 && w.layer != 0
	})
	if !heldOK {
		t.Fatal("window destroyed native handles while DeferredDestroy hold was active")
	}

	// Release twice from a background goroutine; second call must be a no-op.
	done := make(chan struct{})
	go func() {
		defer close(done)
		release()
		release()
	}()
	<-done

	waitFor(t, "deferred finalize", 2*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = w.destroyed && w.nsWindow == 0 && w.view == 0 && w.layer == 0
		})
		return ok
	})
}
