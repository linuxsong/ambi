//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func waitGeometryState(t *testing.T, w *window, what string, timeout time.Duration, want platform.WindowState) {
	t.Helper()
	waitFor(t, what, timeout, func() bool {
		var got platform.WindowState
		onMain(t, func() { got = w.State() })
		return got == want
	})
}

func TestWindowMaxSizeDarwinHidden(t *testing.T) {
	requireGUI(t)

	t.Run("single axis MaxWidth leaves height unconstrained", func(t *testing.T) {
		rec := &recorder{}
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin max-w",
			Width:     400,
			Height:    300,
			MaxWidth:  520,
			Resizable: true,
			Hidden:    true,
		}, rec)
		var maxSz nsSize
		var sw, sh float32
		var nw, nh float32
		onMain(t, func() {
			maxSz = msgSize(w.nsWindow, sel("contentMaxSize"))
			w.SetSize(900, 720)
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
		})
		if !approx(float32(maxSz.W), 520) || maxSz.H < 1e30 {
			t.Fatalf("contentMaxSize = %+v, want {520, >=1e30}", maxSz)
		}
		if !approx(sw, 520) || !approx(sh, 720) {
			t.Fatalf("Size after SetSize(900, 720) = %vx%v, want 520x720", sw, sh)
		}
		if !approx(nw, 520) || !approx(nh, 720) {
			t.Fatalf("NormalSize = %vx%v, want 520x720", nw, nh)
		}
	})

	t.Run("single axis MaxHeight leaves width unconstrained", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin max-h",
			Width:     400,
			Height:    300,
			MaxHeight: 380,
			Resizable: true,
			Hidden:    true,
		}, &recorder{})
		var maxSz nsSize
		var sw, sh float32
		onMain(t, func() {
			maxSz = msgSize(w.nsWindow, sel("contentMaxSize"))
			w.SetSize(820, 700)
			sw, sh, _ = w.Size()
		})
		if maxSz.W < 1e30 || !approx(float32(maxSz.H), 380) {
			t.Fatalf("contentMaxSize = %+v, want {>=1e30, 380}", maxSz)
		}
		if !approx(sw, 820) || !approx(sh, 380) {
			t.Fatalf("Size after SetSize(820, 700) = %vx%v, want 820x380", sw, sh)
		}
	})

	t.Run("Max below Min raises Max to Min and SetSize clamps", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin max<min",
			Width:     600,
			Height:    500,
			MinWidth:  420,
			MaxWidth:  300,
			MinHeight: 180,
			MaxHeight: 400,
			Resizable: true,
			Hidden:    true,
		}, &recorder{})
		var sw, sh float32
		onMain(t, func() {
			sw, sh, _ = w.Size()
			if !approx(sw, 420) || !approx(sh, 400) {
				t.Errorf("initial clamped size = %vx%v, want 420x400", sw, sh)
			}
			w.SetSize(200, 120)
			sw, sh, _ = w.Size()
		})
		if !approx(sw, 420) || !approx(sh, 180) {
			t.Fatalf("SetSize(200, 120) = %vx%v, want 420x180", sw, sh)
		}
	})

	t.Run("SetSize preserves top-left corner and works on FixedSize", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin fixed setsize",
			Width:     360,
			Height:    240,
			MinWidth:  200,
			MaxWidth:  500,
			Resizable: false,
			Hidden:    true,
			TitleBar:  platform.TitleBarOverlay,
		}, &recorder{})
		var before, after nsRect
		var sw, sh float32
		onMain(t, func() {
			before = msgRect(w.nsWindow, sel("frame"))
			w.SetSize(600, 340)
			after = msgRect(w.nsWindow, sel("frame"))
			sw, sh, _ = w.Size()
		})
		if !approx(sw, 500) || !approx(sh, 340) {
			t.Fatalf("FixedSize SetSize(600, 340) = %vx%v, want 500x340", sw, sh)
		}
		if !approx(float32(before.Origin.X), float32(after.Origin.X)) ||
			!approx(float32(before.Origin.Y+before.Size.H), float32(after.Origin.Y+after.Size.H)) {
			t.Fatalf("top-left moved: before=%+v after=%+v", before, after)
		}
	})

	t.Run("Hidden ignores state requests and keeps Placement empty", func(t *testing.T) {
		rec := &recorder{}
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin hidden state",
			Width:     320,
			Height:    240,
			Resizable: true,
			Hidden:    true,
			State:     platform.WindowStateMaximized,
		}, rec)
		var st platform.WindowState
		var placement string
		onMain(t, func() {
			w.SetMaximized(true)
			w.SetFullScreen(true)
			st = w.State()
			placement = w.Placement()
		})
		if st != platform.WindowStateNormal || placement != "" {
			t.Fatalf("hidden initial state=%v placement=%q, want Normal and empty", st, placement)
		}
		rec.get(func() {
			if rec.stateChanges != 0 {
				t.Fatalf("stateChanges while hidden = %d, want 0", rec.stateChanges)
			}
		})

		// Foreign backend and malformed placements are discarded on Hidden creation too.
		wForeign := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin hidden foreign placement",
			Width:     320,
			Height:    240,
			Resizable: true,
			Hidden:    true,
			Placement: "win32:v1 l=0 t=0 r=800 b=600 dev=QQ mx=0 my=0 mw=1920 mh=1080 dpi=96",
		}, &recorder{})
		onMain(t, func() {
			if wForeign.pendingPlacement != "" || wForeign.Placement() != "" {
				mainFatalf("foreign placement kept on hidden window: pending=%q placement=%q", wForeign.pendingPlacement, wForeign.Placement())
			}
		})
	})
}

func TestWindowStateDarwinVisible(t *testing.T) {
	requireVisibleGUI(t)

	t.Run("SetMaximized idempotency, NormalSize, Minimize/Activate and Moved", func(t *testing.T) {
		rec := &recorder{}
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin state transitions",
			Width:     420,
			Height:    280,
			Resizable: true,
		}, rec)
		onMain(t, w.Activate)

		var st platform.WindowState
		var nw, nh float32
		onMain(t, func() {
			st = w.State()
			nw, nh = w.NormalSize()
		})
		if st != platform.WindowStateNormal || !approx(nw, 420) || !approx(nh, 280) {
			t.Fatalf("initial state=%v normal=%vx%v", st, nw, nh)
		}

		// SetMaximized(true) twice is idempotent and preserves NormalSize.
		var beforeChanges int
		rec.get(func() { beforeChanges = rec.stateChanges })
		onMain(t, func() {
			w.SetMaximized(true)
			w.SetMaximized(true)
		})
		waitGeometryState(t, w, "maximized", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() {
			// SetSize while Maximized is ignored.
			w.SetSize(510, 390)
			nw, nh = w.NormalSize()
			if !w.Maximized() {
				t.Error("Maximized() = false while State() == WindowStateMaximized")
			}
		})
		if !approx(nw, 420) || !approx(nh, 280) {
			t.Fatalf("NormalSize while maximized = %vx%v, want 420x280", nw, nh)
		}
		rec.get(func() {
			if rec.stateChanges != beforeChanges+1 {
				t.Errorf("stateChanges after duplicate SetMaximized(true) = %d (was %d)", rec.stateChanges, beforeChanges)
			}
		})

		// Minimize from Maximized reports Minimized, ignores state changes, and Activate restores Maximized.
		onMain(t, w.Minimize)
		waitGeometryState(t, w, "minimized", 3*time.Second, platform.WindowStateMinimized)
		onMain(t, func() {
			w.SetSize(500, 350)
			w.SetMaximized(false)
			w.SetFullScreen(true)
			if w.Maximized() {
				t.Error("Maximized() = true while minimized")
			}
		})
		if got := func() platform.WindowState {
			var s platform.WindowState
			onMain(t, func() { s = w.State() })
			return s
		}(); got != platform.WindowStateMinimized {
			t.Fatalf("state after ignored requests while minimized = %v", got)
		}
		onMain(t, w.Activate)
		waitGeometryState(t, w, "restored from minimize to maximized", 3*time.Second, platform.WindowStateMaximized)

		// Unmaximize back to Normal.
		onMain(t, func() {
			w.SetMaximized(false)
			w.SetMaximized(false)
		})
		waitGeometryState(t, w, "unmaximized", 2*time.Second, platform.WindowStateNormal)
		var sw, sh float32
		onMain(t, func() { sw, sh, _ = w.Size() })
		if !approx(sw, 420) || !approx(sh, 280) {
			t.Fatalf("Size after unmaximize = %vx%v, want 420x280", sw, sh)
		}

		// Moving window emits Moved.
		var movesBefore int
		rec.get(func() { movesBefore = rec.moves })
		onMain(t, func() {
			f := msgRect(w.nsWindow, sel("frame"))
			send(w.nsWindow, "setFrameOrigin:", nsPoint{X: f.Origin.X + 25, Y: f.Origin.Y + 15})
		})
		waitFor(t, "Moved callback", 2*time.Second, func() bool {
			var m int
			rec.get(func() { m = rec.moves })
			return m > movesBefore
		})

		// Close preserves final State and NormalSize for post-Close Geometry reads.
		onMain(t, func() {
			w.SetMaximized(true)
		})
		waitGeometryState(t, w, "maximized before close", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() {
			w.Close()
			if w.State() != platform.WindowStateMaximized {
				t.Errorf("State after Close = %v, want Maximized", w.State())
			}
			cw, ch := w.NormalSize()
			if !approx(cw, 420) || !approx(ch, 280) {
				t.Errorf("NormalSize after Close = %vx%v, want 420x280", cw, ch)
			}
		})
	})

	t.Run("FullScreen relaxes MaxWidth/MaxHeight, clears overlay TitleBarArea and restores on exit", func(t *testing.T) {
		rec := &recorder{}
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin fullscreen limits",
			Width:     400,
			Height:    300,
			MaxWidth:  500,
			MaxHeight: 360,
			Resizable: true,
			TitleBar:  platform.TitleBarOverlay,
		}, rec)
		onMain(t, w.Activate)
		t.Cleanup(func() { leaveFullScreen(t, w) })

		onMain(t, func() { w.SetFullScreen(true) })
		waitGeometryState(t, w, "entered full screen", fullScreenTimeout, platform.WindowStateFullScreen)

		var fsW, fsH float32
		var nw, nh float32
		var fsArea platform.TitleBarArea
		onMain(t, func() {
			fsW, fsH, _ = w.Size()
			nw, nh = w.NormalSize()
			fsArea = w.TitleBarArea()
			// SetFullScreen(true) and SetMaximized(false) are idempotent no-ops in full screen.
			w.SetFullScreen(true)
			w.SetMaximized(false)
		})
		if fsW <= 500 || fsH <= 360 {
			t.Fatalf("full-screen size %vx%v was clamped by MaxWidth/MaxHeight (500x360)", fsW, fsH)
		}
		if !approx(nw, 400) || !approx(nh, 300) {
			t.Fatalf("NormalSize in full screen = %vx%v, want 400x300", nw, nh)
		}
		if fsArea != (platform.TitleBarArea{}) {
			t.Fatalf("TitleBarArea in full screen = %+v, want zero", fsArea)
		}

		onMain(t, func() { w.SetFullScreen(false) })
		waitGeometryState(t, w, "exited full screen", fullScreenTimeout, platform.WindowStateNormal)

		var restW, restH float32
		var maxSz nsSize
		var restArea platform.TitleBarArea
		onMain(t, func() {
			restW, restH, _ = w.Size()
			maxSz = msgSize(w.nsWindow, sel("contentMaxSize"))
			restArea = w.TitleBarArea()
			w.SetSize(700, 600)
			fsW, fsH, _ = w.Size()
		})
		if !approx(restW, 400) || !approx(restH, 300) {
			t.Fatalf("restored Size = %vx%v, want 400x300", restW, restH)
		}
		if !approx(float32(maxSz.W), 500) || !approx(float32(maxSz.H), 360) {
			t.Fatalf("contentMaxSize after leaving full screen = %+v, want {500, 360}", maxSz)
		}
		if !approx(fsW, 500) || !approx(fsH, 360) {
			t.Fatalf("SetSize after leaving full screen = %vx%v, want 500x360", fsW, fsH)
		}
		if restArea.Height <= 0 {
			t.Fatalf("TitleBarArea not restored after full screen: %+v", restArea)
		}

		// Standalone queued SetFullScreen(false) during entry transition returns to Normal.
		onMain(t, func() { w.SetFullScreen(true) })
		queued := false
		waitFor(t, "entering full screen before standalone exit", fullScreenTimeout, func() bool {
			onMain(t, func() {
				if w.phase == phaseEnteringFullScreen {
					w.SetFullScreen(false)
					queued = true
				}
			})
			return queued
		})
		waitGeometryState(t, w, "standalone queued exit full screen -> Normal", 2*fullScreenTimeout, platform.WindowStateNormal)

		// Queued SetFullScreen(true) during exit transition re-enters FullScreen unless cancelled before Post runs.
		onMain(t, func() { w.SetFullScreen(true) })
		waitGeometryState(t, w, "fs before queued re-enter", fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, func() { w.SetFullScreen(false) })
		queued = false
		waitFor(t, "exiting full screen before queued re-enter", fullScreenTimeout, func() bool {
			onMain(t, func() {
				if w.phase == phaseExitingFullScreen || w.phase == phaseRestoringAfterExit {
					w.SetFullScreen(true)
					queued = true
				}
			})
			return queued
		})
		waitGeometryState(t, w, "queued re-enter full screen", 2*fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, func() { w.SetFullScreen(false) })
		waitGeometryState(t, w, "settled normal after queued re-enter", fullScreenTimeout, platform.WindowStateNormal)

		// Entering FullScreen -> SetFullScreen(false) -> SetFullScreen(true) consumes
		// the satisfied pendingEnterFullScreen on didEnter so later native exit stays Normal.
		onMain(t, func() { w.SetFullScreen(true) })
		queued = false
		waitFor(t, "entering full screen before false->true override", fullScreenTimeout, func() bool {
			onMain(t, func() {
				if w.phase == phaseEnteringFullScreen {
					w.SetFullScreen(false)
					w.SetFullScreen(true)
					queued = true
				}
			})
			return queued
		})
		waitGeometryState(t, w, "entered full screen after false->true override", 2*fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, func() {
			if w.pendingAction != pendingNone {
				mainFatalf("pendingAction after didEnter with EnterFullScreen queued = %v, want pendingNone", w.pendingAction)
			}
			send(w.nsWindow, "toggleFullScreen:", objc.ID(0))
		})
		waitGeometryState(t, w, "native exit settles in Normal", 2*fullScreenTimeout, platform.WindowStateNormal)
		time.Sleep(150 * time.Millisecond)
		onMain(t, func() {
			if w.phase != phaseIdle || w.pendingAction != pendingNone || w.State() != platform.WindowStateNormal {
				mainFatalf("after native exit: phase=%v pending=%v state=%v, want idle/none/Normal",
					w.phase, w.pendingAction, w.State())
			}
		})

		// Regression: scheduleFullScreenExitTail(0) finalizes when native full-screen bit is clear.
		onMain(t, func() {
			w.phase = phaseRestoringAfterExit
			w.pendingAction = pendingNone
			w.beforeFullScreenFrame = optionalRect{rect: msgRect(w.nsWindow, sel("frame")), valid: true}
			w.temporarilyRelaxMaxSize()
			w.scheduleFullScreenExitTail(0)
		})
		waitFor(t, "exit tail finishes when native bit is clear", time.Second, func() bool {
			done := false
			onMain(t, func() { done = w.phase == phaseIdle })
			return done
		})
		onMain(t, func() {
			maxSz := msgSize(w.nsWindow, sel("contentMaxSize"))
			if w.beforeFullScreenFrame.valid || w.State() != platform.WindowStateNormal ||
				!approx(float32(maxSz.W), 500) || !approx(float32(maxSz.H), 360) {
				mainFatalf("after exit tail finish: beforeFS=%v state=%v maxSz=%+v, want false/Normal/{500,360}",
					w.beforeFullScreenFrame.valid, w.State(), maxSz)
			}
		})

		// Maximized -> FullScreen -> SetFullScreen(false) returns to Maximized (and test narrow NormalSize preservation).
		onMain(t, func() { w.SetMaximized(true) })
		waitGeometryState(t, w, "maximized before fs", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() { w.SetFullScreen(true) })
		waitGeometryState(t, w, "fs from maximized", fullScreenTimeout, platform.WindowStateFullScreen)

		// Regression: scheduleFullScreenExitTail(0) with native full-screen bit still set
		// settles back into FullScreen and drops pending actions instead of misreporting Normal.
		onMain(t, func() {
			w.phase = phaseRestoringAfterExit
			w.pendingAction = pendingUnmaximize
			w.scheduleFullScreenExitTail(0)
		})
		waitFor(t, "exit tail settles back to FullScreen when native bit stays set", time.Second, func() bool {
			done := false
			onMain(t, func() { done = w.phase == phaseFullScreen })
			return done
		})
		onMain(t, func() {
			maxSz := msgSize(w.nsWindow, sel("contentMaxSize"))
			if w.phase != phaseFullScreen || w.pendingAction != pendingNone ||
				w.State() != platform.WindowStateFullScreen ||
				!w.beforeFullScreenFrame.valid || !w.restoreFrame.valid ||
				maxSz.W <= 500 || maxSz.H <= 360 {
				mainFatalf("after failed exit tail: phase=%v pending=%v state=%v beforeFS=%v restore=%v maxSz=%+v",
					w.phase, w.pendingAction, w.State(), w.beforeFullScreenFrame.valid, w.restoreFrame.valid, maxSz)
			}
		})

		onMain(t, func() { w.SetFullScreen(false) })
		waitGeometryState(t, w, "back to maximized after fs", fullScreenTimeout, platform.WindowStateMaximized)
	})

	t.Run("FullScreen transition queues last request and Hide exits full screen", func(t *testing.T) {
		rec := &recorder{}
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin fs queue",
			Width:     380,
			Height:    260,
			Resizable: true,
		}, rec)
		onMain(t, w.Activate)
		t.Cleanup(func() { leaveFullScreen(t, w) })

		onMain(t, func() { w.SetFullScreen(true) })
		queued := false
		waitFor(t, "entering full screen transition", fullScreenTimeout, func() bool {
			onMain(t, func() {
				if w.phase == phaseEnteringFullScreen {
					// Last request wins: exit full screen then maximize.
					w.SetFullScreen(false)
					w.SetMaximized(true)
					queued = true
				}
			})
			return queued
		})
		waitGeometryState(t, w, "queued maximize after full-screen transition", 2*fullScreenTimeout, platform.WindowStateMaximized)
		onMain(t, func() { w.SetMaximized(false) })
		waitGeometryState(t, w, "back to normal before fs hide", 2*time.Second, platform.WindowStateNormal)

		// Hide while in FullScreen exits full screen to Normal before ordering out.
		onMain(t, func() { w.SetFullScreen(true) })
		waitGeometryState(t, w, "fs before hide", fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, w.Hide)
		waitState(t, w, "hidden normal out of fs", fullScreenTimeout, func(s windowState) bool {
			return !s.fullScreen && !s.transition && !s.visible
		})
		onMain(t, w.Activate)
		waitGeometryState(t, w, "activated normal after fs hide", 2*time.Second, platform.WindowStateNormal)
		if !slices.Equal(visibilityOf(rec), []bool{false, true}) {
			t.Fatalf("visibility = %v, want [false true]", visibilityOf(rec))
		}

		// Maximized -> FullScreen -> Hide clears frozen restoreFrame so Activate lands in Normal.
		onMain(t, func() { w.SetMaximized(true) })
		waitGeometryState(t, w, "maximized before fs hide", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() { w.SetFullScreen(true) })
		waitGeometryState(t, w, "fs from maximized before hide", fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, w.Hide)
		waitState(t, w, "hidden normal out of maximized fs", fullScreenTimeout, func(s windowState) bool {
			return !s.fullScreen && !s.transition && !s.visible
		})
		onMain(t, w.Activate)
		waitGeometryState(t, w, "activated normal after maximized fs hide", 2*time.Second, platform.WindowStateNormal)
	})

	t.Run("initial State Maximized/FullScreen and Hidden reveal", func(t *testing.T) {
		wMax := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin init max",
			Width:     360,
			Height:    240,
			Resizable: true,
			State:     platform.WindowStateMaximized,
		}, &recorder{})
		var st platform.WindowState
		var nw, nh float32
		onMain(t, func() {
			st = wMax.State()
			nw, nh = wMax.NormalSize()
		})
		if st != platform.WindowStateMaximized || !approx(nw, 360) || !approx(nh, 240) {
			t.Fatalf("initial maximized: state=%v normal=%vx%v", st, nw, nh)
		}

		wHiddenMax := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin init hidden max",
			Width:     340,
			Height:    220,
			Resizable: true,
			Hidden:    true,
			State:     platform.WindowStateMaximized,
		}, &recorder{})
		onMain(t, func() {
			if wHiddenMax.State() != platform.WindowStateNormal {
				mainFatalf("hidden initial state = %v, want Normal", wHiddenMax.State())
			}
			wHiddenMax.Activate()
		})
		waitGeometryState(t, wHiddenMax, "hidden initial maximized applied on Activate", 2*time.Second, platform.WindowStateMaximized)

		wFS := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin init fs",
			Width:     360,
			Height:    240,
			Resizable: true,
			State:     platform.WindowStateFullScreen,
		}, &recorder{})
		t.Cleanup(func() { leaveFullScreen(t, wFS) })
		waitGeometryState(t, wFS, "initial full screen entered after show", fullScreenTimeout, platform.WindowStateFullScreen)
	})

	t.Run("Zoom then restore then SetSize to standard frame does not shrink back on SetMaximized", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin directional zoom regression",
			Width:     320,
			Height:    220,
			MaxWidth:  520,
			MaxHeight: 380,
			Resizable: true,
		}, &recorder{})
		onMain(t, w.Activate)

		onMain(t, func() { w.SetMaximized(true) })
		waitGeometryState(t, w, "first maximize", 2*time.Second, platform.WindowStateMaximized)
		var sw, sh, nw, nh float32
		onMain(t, func() {
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
		})
		if !approx(sw, 520) || !approx(sh, 380) || !approx(nw, 320) || !approx(nh, 220) {
			t.Fatalf("first maximize size=%vx%v normal=%vx%v, want 520x380 / 320x220", sw, sh, nw, nh)
		}

		onMain(t, func() { w.SetMaximized(false) })
		waitGeometryState(t, w, "restore to normal", 2*time.Second, platform.WindowStateNormal)

		// Now resize to match the standard frame (native isZoomed becomes true in AppKit).
		onMain(t, func() {
			w.SetSize(520, 380)
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
		})
		if !approx(sw, 520) || !approx(sh, 380) || !approx(nw, 520) || !approx(nh, 380) {
			t.Fatalf("after SetSize(520,380): size=%vx%v normal=%vx%v", sw, sh, nw, nh)
		}

		// SetMaximized(true) must establish Maximized in-place rather than zooming back to 320x220.
		onMain(t, func() {
			w.SetMaximized(true)
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
			if w.State() != platform.WindowStateMaximized || !w.Maximized() {
				t.Errorf("in-place SetMaximized(true): state=%v maximized=%v", w.State(), w.Maximized())
			}
		})
		if !approx(sw, 520) || !approx(sh, 380) || !approx(nw, 520) || !approx(nh, 380) {
			t.Fatalf("in-place SetMaximized(true) shrunk unexpectedly: size=%vx%v normal=%vx%v", sw, sh, nw, nh)
		}

		onMain(t, func() {
			w.SetMaximized(false)
			sw, sh, _ = w.Size()
			if w.State() != platform.WindowStateNormal {
				t.Errorf("SetMaximized(false) after in-place = %v, want Normal", w.State())
			}
		})
		if !approx(sw, 520) || !approx(sh, 380) {
			t.Fatalf("SetMaximized(false) after in-place altered size: %vx%v", sw, sh)
		}
	})

	t.Run("native windowShouldZoom delegate routes through directional entry without recursion", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin performZoom",
			Width:     320,
			Height:    220,
			MaxWidth:  520,
			MaxHeight: 380,
			Resizable: true,
		}, &recorder{})
		onMain(t, w.Activate)

		onMain(t, func() { send(w.nsWindow, "performZoom:", objc.ID(0)) })
		waitGeometryState(t, w, "performZoom maximize", 2*time.Second, platform.WindowStateMaximized)
		var sw, sh, nw, nh float32
		onMain(t, func() {
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
		})
		if !approx(sw, 520) || !approx(sh, 380) || !approx(nw, 320) || !approx(nh, 220) {
			t.Fatalf("performZoom maximize size=%vx%v normal=%vx%v", sw, sh, nw, nh)
		}

		onMain(t, func() { send(w.nsWindow, "performZoom:", objc.ID(0)) })
		waitGeometryState(t, w, "performZoom restore", 2*time.Second, platform.WindowStateNormal)

		// Even after SetSize matches the standard frame, performZoom must not shrink back.
		onMain(t, func() {
			w.SetSize(520, 380)
			send(w.nsWindow, "performZoom:", objc.ID(0))
		})
		waitGeometryState(t, w, "performZoom in-place at standard frame", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() { sw, sh, _ = w.Size() })
		if !approx(sw, 520) || !approx(sh, 380) {
			t.Fatalf("performZoom at standard frame shrunk to %vx%v", sw, sh)
		}
	})

	t.Run("Hide preserves Maximized, live-resize/move/tiling boundaries and Dialog rejection", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin live resize and tiling",
			Width:     340,
			Height:    240,
			MaxWidth:  540,
			MaxHeight: 400,
			Resizable: true,
		}, &recorder{})
		onMain(t, w.Activate)

		onMain(t, func() { w.SetMaximized(true) })
		waitGeometryState(t, w, "maximized before hide and move", 2*time.Second, platform.WindowStateMaximized)

		// Hide while Maximized preserves Maximized across Activate.
		onMain(t, w.Hide)
		onMain(t, func() {
			if w.State() != platform.WindowStateMaximized {
				t.Errorf("State while hidden from Maximized = %v, want Maximized", w.State())
			}
			w.Activate()
			if w.State() != platform.WindowStateMaximized {
				t.Errorf("State after Activate from hidden Maximized = %v, want Maximized", w.State())
			}
		})

		// Moving or starting/ending live resize without size change keeps Maximized.
		onMain(t, func() {
			f := msgRect(w.nsWindow, sel("frame"))
			send(w.nsWindow, "setFrameOrigin:", nsPoint{X: f.Origin.X + 15, Y: f.Origin.Y + 10})
			w.startLiveResize()
			w.endLiveResize()
			if w.State() != platform.WindowStateMaximized {
				t.Errorf("move or no-delta live resize cleared Maximized: %v", w.State())
			}
		})

		// Real live resize size delta exits Maximized and updates NormalSize.
		onMain(t, func() {
			w.startLiveResize()
			cur := msgRect(w.nsWindow, sel("frame"))
			desired := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
				nsRect{Size: nsSize{W: 410, H: 290}})
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), macFrameKeepingTopLeft(cur, desired.Size), true)
			w.endLiveResize()
			nw, nh := w.NormalSize()
			if w.State() != platform.WindowStateNormal || !approx(nw, 410) || !approx(nh, 290) {
				t.Errorf("after real live resize: state=%v normal=%vx%v, want Normal 410x290", w.State(), nw, nh)
			}
		})

		// External resize to standard frame without Zoom source does NOT promote to Maximized.
		onMain(t, func() {
			cur := msgRect(w.nsWindow, sel("frame"))
			desired := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
				nsRect{Size: nsSize{W: 540, H: 400}})
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), macFrameKeepingTopLeft(cur, desired.Size), true)
			if w.State() != platform.WindowStateNormal {
				t.Errorf("external resize promoted to Maximized without Zoom: %v", w.State())
			}
		})

		// External layout shrink from Maximized (simulating macOS 15+ tiling) clears Maximized.
		onMain(t, func() { w.SetMaximized(true) })
		waitGeometryState(t, w, "re-maximized before external tile", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() {
			cur := msgRect(w.nsWindow, sel("frame"))
			desired := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
				nsRect{Size: nsSize{W: 300, H: 400}})
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), macFrameKeepingTopLeft(cur, desired.Size), true)
			if w.State() != platform.WindowStateNormal {
				t.Errorf("external tiling shrink did not clear Maximized: %v", w.State())
			}
		})

		// Dialog ignores Maximized/FullScreen/performZoom.
		dlg := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin dialog state",
			Width:     260,
			Height:    180,
			Resizable: true,
			Kind:      platform.WindowKindDialog,
			State:     platform.WindowStateFullScreen,
		}, &recorder{})
		onMain(t, dlg.Activate)
		onMain(t, func() {
			dlg.SetMaximized(true)
			dlg.SetFullScreen(true)
			send(dlg.nsWindow, "performZoom:", objc.ID(0))
			if dlg.State() != platform.WindowStateNormal {
				t.Errorf("dialog state = %v, want Normal", dlg.State())
			}
		})
	})

	t.Run("narrow normal window Maximized -> FullScreen -> Maximized preserves NormalSize", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin narrow max-fs-max",
			Width:     260,
			Height:    160,
			MaxWidth:  540,
			MaxHeight: 400,
			Resizable: true,
		}, &recorder{})
		onMain(t, w.Activate)
		t.Cleanup(func() { leaveFullScreen(t, w) })

		onMain(t, func() { w.SetMaximized(true) })
		waitGeometryState(t, w, "narrow window maximized", 2*time.Second, platform.WindowStateMaximized)
		onMain(t, func() {
			w.SetFullScreen(true)
		})
		waitGeometryState(t, w, "narrow window entered full screen", fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, func() { w.SetFullScreen(false) })
		waitGeometryState(t, w, "narrow window returned to maximized", fullScreenTimeout, platform.WindowStateMaximized)

		var sw, sh, nw, nh float32
		onMain(t, func() {
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
		})
		if !approx(sw, 540) || !approx(sh, 400) || !approx(nw, 260) || !approx(nh, 160) {
			t.Fatalf("after Max->FS->Max: size=%vx%v normal=%vx%v, want 540x400 normal 260x160", sw, sh, nw, nh)
		}

		onMain(t, func() { w.SetMaximized(false) })
		waitGeometryState(t, w, "narrow window restored to normal", 2*time.Second, platform.WindowStateNormal)
		onMain(t, func() {
			sw, sh, _ = w.Size()
			nw, nh = w.NormalSize()
		})
		if !approx(sw, 260) || !approx(sh, 160) || !approx(nw, 260) || !approx(nh, 160) {
			t.Fatalf("after SetMaximized(false): size=%vx%v normal=%vx%v, want 260x160", sw, sh, nw, nh)
		}
	})
}

func TestWindowPlacementDarwinVisible(t *testing.T) {
	requireVisibleGUI(t)

	var displays []platform.DisplayInfo
	var primaryH float64
	onMain(t, func() {
		displays, primaryH, _ = queryMacDisplays(0)
	})
	if len(displays) == 0 || primaryH <= 0 {
		t.Fatalf("queryMacDisplays returned %d displays (primaryH=%v)", len(displays), primaryH)
	}
	if displays[0].ID == "" || strings.HasPrefix(displays[0].ID, "cg:") {
		t.Logf("note: display 0 UUID fallback id=%q", displays[0].ID)
	}
	work := displays[0].WorkArea

	t.Run("capture, move, close snapshot and restore round-trip", func(t *testing.T) {
		rec := &recorder{}
		w1 := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin placement save",
			Width:     360,
			Height:    260,
			Resizable: true,
		}, rec)
		onMain(t, w1.Activate)

		var pl1 string
		var f1 platform.Rect
		onMain(t, func() {
			pl1 = w1.Placement()
			f1 = appKitRectToTopLeft(msgRect(w1.nsWindow, sel("frame")), primaryH)
		})
		dec1, ok := decodeMacPlacement(pl1)
		if !ok {
			t.Fatalf("initial Placement() invalid: %q", pl1)
		}
		if math.Abs(float64(dec1.X-f1.X)) > 2 || math.Abs(float64(dec1.Y-f1.Y)) > 2 {
			t.Fatalf("decoded origin (%v,%v) != frame origin (%v,%v)", dec1.X, dec1.Y, f1.X, f1.Y)
		}

		// Move explicitly inside work area and verify Placement + Close snapshot update.
		targetTL := platform.Rect{X: work.X + 45, Y: work.Y + 35, W: f1.W, H: f1.H}
		onMain(t, func() {
			msgSetFrame(w1.nsWindow, sel("setFrame:display:"), topLeftRectToAppKit(targetTL, primaryH), true)
		})
		waitFor(t, "Moved callback updates placement", 2*time.Second, func() bool {
			var cur macSavedPlacement
			var ok bool
			onMain(t, func() { cur, ok = decodeMacPlacement(w1.Placement()) })
			return ok && math.Abs(float64(cur.X-targetTL.X)) <= 2 && math.Abs(float64(cur.Y-targetTL.Y)) <= 2
		})

		var savedPl string
		var savedW, savedH float32
		onMain(t, func() {
			w1.Close()
			savedPl = w1.Placement()
			savedW, savedH = w1.NormalSize()
		})
		if savedPl == "" || !approx(savedW, 360) || !approx(savedH, 260) {
			t.Fatalf("post-Close placement=%q size=%vx%v", savedPl, savedW, savedH)
		}

		// Restore onto a second window and verify coordinates and size match.
		w2 := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin placement restore",
			Width:     savedW,
			Height:    savedH,
			Resizable: true,
			Placement: savedPl,
		}, &recorder{})
		onMain(t, w2.Activate)
		var f2 platform.Rect
		var gotW, gotH float32
		onMain(t, func() {
			f2 = appKitRectToTopLeft(msgRect(w2.nsWindow, sel("frame")), primaryH)
			gotW, gotH, _ = w2.Size()
		})
		if math.Abs(float64(f2.X-targetTL.X)) > 2 || math.Abs(float64(f2.Y-targetTL.Y)) > 2 ||
			!approx(gotW, 360) || !approx(gotH, 260) {
			t.Fatalf("restored frame=%+v size=%vx%v, want origin (%v,%v) size 360x260",
				f2, gotW, gotH, targetTL.X, targetTL.Y)
		}
	})

	t.Run("off-screen placement clamps into work area and unplugged display drops position", func(t *testing.T) {
		offscreen := encodeMacPlacement(macSavedPlacement{
			X:             work.X + work.W + 500,
			Y:             work.Y - 400,
			W:             380,
			H:             300,
			DisplayID:     displays[0].ID,
			DisplayBounds: displays[0].Bounds,
		})
		wClamp := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin placement clamp",
			Width:     380,
			Height:    280,
			Resizable: true,
			Placement: offscreen,
		}, &recorder{})
		onMain(t, wClamp.Activate)
		var f platform.Rect
		onMain(t, func() {
			f = appKitRectToTopLeft(msgRect(wClamp.nsWindow, sel("frame")), primaryH)
		})
		if f.X < work.X-1 || f.Y < work.Y-1 || f.X+f.W > work.X+work.W+1 || f.Y+f.H > work.Y+work.H+1 {
			t.Fatalf("clamped frame %+v falls outside work area %+v", f, work)
		}

		// Unplugged display keeps size and initial Maximized, dropping position to system placement.
		unplugged := encodeMacPlacement(macSavedPlacement{
			X:             9999,
			Y:             9999,
			W:             400,
			H:             300,
			DisplayID:     "nonexistent-display-uuid",
			DisplayBounds: platform.Rect{X: 8000, Y: 0, W: 2560, H: 1440},
		})
		wUnplug := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin unplugged placement max",
			Width:     400,
			Height:    300,
			Resizable: true,
			State:     platform.WindowStateMaximized,
			Placement: unplugged,
		}, &recorder{})
		onMain(t, wUnplug.Activate)
		var st platform.WindowState
		var nw, nh float32
		onMain(t, func() {
			st = wUnplug.State()
			nw, nh = wUnplug.NormalSize()
		})
		if st != platform.WindowStateMaximized || !approx(nw, 400) || !approx(nh, 300) {
			t.Fatalf("unplugged maximized state=%v normal=%vx%v, want Maximized 400x300", st, nw, nh)
		}
	})

	t.Run("Maximized and FullScreen restore normal frame at saved position and Hidden activates there", func(t *testing.T) {
		targetX := work.X + 60
		targetY := work.Y + 50
		pl := encodeMacPlacement(macSavedPlacement{
			X:             targetX,
			Y:             targetY,
			W:             360,
			H:             270,
			DisplayID:     displays[0].ID,
			DisplayBounds: displays[0].Bounds,
		})

		// Initial Maximized places normal frame first, then maximizes, and unmaximize returns there.
		wMax := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin placement init max",
			Width:     360,
			Height:    250,
			Resizable: true,
			State:     platform.WindowStateMaximized,
			Placement: pl,
		}, &recorder{})
		onMain(t, wMax.Activate)
		onMain(t, func() { wMax.SetMaximized(false) })
		waitGeometryState(t, wMax, "unmaximized to saved normal frame", 2*time.Second, platform.WindowStateNormal)
		var fMax platform.Rect
		onMain(t, func() {
			fMax = appKitRectToTopLeft(msgRect(wMax.nsWindow, sel("frame")), primaryH)
		})
		if math.Abs(float64(fMax.X-targetX)) > 2 || math.Abs(float64(fMax.Y-targetY)) > 2 {
			t.Fatalf("unmaximized frame origin (%v,%v), want (%v,%v)", fMax.X, fMax.Y, targetX, targetY)
		}

		// Initial FullScreen places normal frame first, then enters fullscreen, and exits back there.
		wFS := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin placement init fs",
			Width:     360,
			Height:    250,
			Resizable: true,
			State:     platform.WindowStateFullScreen,
			Placement: pl,
		}, &recorder{})
		t.Cleanup(func() { leaveFullScreen(t, wFS) })
		waitGeometryState(t, wFS, "initial fullscreen from placement", fullScreenTimeout, platform.WindowStateFullScreen)
		onMain(t, func() { wFS.SetFullScreen(false) })
		waitGeometryState(t, wFS, "exit fullscreen to saved normal frame", fullScreenTimeout, platform.WindowStateNormal)
		var fFS platform.Rect
		onMain(t, func() {
			fFS = appKitRectToTopLeft(msgRect(wFS.nsWindow, sel("frame")), primaryH)
		})
		if math.Abs(float64(fFS.X-targetX)) > 2 || math.Abs(float64(fFS.Y-targetY)) > 2 {
			t.Fatalf("exited fullscreen frame origin (%v,%v), want (%v,%v)", fFS.X, fFS.Y, targetX, targetY)
		}

		// Hidden window with valid placement defers positioning until first Activate while keeping Hidden SetSize.
		wHid := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin hidden placement",
			Width:     320,
			Height:    220,
			Resizable: true,
			Hidden:    true,
			Placement: pl,
		}, &recorder{})
		onMain(t, func() {
			if wHid.Placement() != "" {
				mainFatalf("hidden window before first show Placement() = %q, want empty", wHid.Placement())
			}
			wHid.SetSize(380, 260)
			wHid.Activate()
		})
		var fHid platform.Rect
		var sw, sh float32
		var plHid string
		onMain(t, func() {
			fHid = appKitRectToTopLeft(msgRect(wHid.nsWindow, sel("frame")), primaryH)
			sw, sh, _ = wHid.Size()
			plHid = wHid.Placement()
		})
		if math.Abs(float64(fHid.X-targetX)) > 2 || math.Abs(float64(fHid.Y-targetY)) > 2 ||
			!approx(sw, 380) || !approx(sh, 260) || plHid == "" {
			t.Fatalf("hidden first Activate: frame=%+v size=%vx%v pl=%q, want origin (%v,%v) size 380x260",
				fHid, sw, sh, plHid, targetX, targetY)
		}
	})

	t.Run("MinSize exceeding workarea does not override workarea clamp in AppKit", func(t *testing.T) {
		wMin := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin min > workarea",
			Width:     600,
			Height:    400,
			MinWidth:  10000,
			MinHeight: 10000,
			Resizable: true,
		}, &recorder{})
		var frame, work platform.Rect
		onMain(t, func() {
			displays, ph, idx := queryMacDisplays(send(wMin.nsWindow, "screen"))
			frame = appKitRectToTopLeft(msgRect(wMin.nsWindow, sel("frame")), ph)
			work = displays[idx].WorkArea
		})
		if frame.W > work.W+1 || frame.H > work.H+1 {
			t.Fatalf("MinSize > workarea overflowed frame %+v beyond work %+v", frame, work)
		}
	})

	t.Run("Activate reentrant Hide and Close abort cleanly without stale state", func(t *testing.T) {
		// 1. Reentrant Hide() during FocusChanged(true) from makeKeyAndOrderFront: is not swallowed,
		// preserves pendingPlacement, and does not leak savedPlacement before first show completes.
		focusPl := encodeMacPlacement(macSavedPlacement{
			X:             work.X + 36,
			Y:             work.Y + 42,
			W:             340,
			H:             240,
			DisplayID:     displays[0].ID,
			DisplayBounds: displays[0].Bounds,
		})
		recFocus := &recorder{}
		var wFocus *window
		blockFocusHide := true
		recFocus.onFocus = func(focused bool) {
			if focused && blockFocusHide && wFocus != nil {
				wFocus.Hide()
			}
		}
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{
				Title:     "ambi darwin reenter hide focus",
				Width:     340,
				Height:    240,
				Resizable: true,
				Hidden:    true,
				State:     platform.WindowStateMaximized,
				Placement: focusPl,
			}, recFocus)
			if err != nil {
				panic(err)
			}
			wFocus = pw.(*window)
		})
		t.Cleanup(func() { onMain(t, wFocus.Close) })
		onMain(t, wFocus.Activate)
		var hidden, visible bool
		var st platform.WindowState
		var gotFocusPl, gotPendingPl string
		onMain(t, func() {
			hidden = wFocus.hidden
			visible = sendBool(wFocus.nsWindow, "isVisible")
			st = wFocus.State()
			gotFocusPl = wFocus.Placement()
			gotPendingPl = wFocus.pendingPlacement
		})
		var visEvents []bool
		recFocus.get(func() { visEvents = slices.Clone(recFocus.visibility) })
		if !hidden || visible || st != platform.WindowStateNormal || slices.Contains(visEvents, true) ||
			gotFocusPl != "" || gotPendingPl != focusPl {
			t.Fatalf("reentrant Hide in FocusChanged failed: hidden=%v visible=%v state=%v vis=%v pl=%q pending=%q",
				hidden, visible, st, visEvents, gotFocusPl, gotPendingPl)
		}
		// Subsequent Activate after clearing reentrancy restores from preserved pendingPlacement.
		onMain(t, func() {
			blockFocusHide = false
			wFocus.Activate()
		})
		var fAfter platform.Rect
		var shownPl string
		onMain(t, func() {
			fAfter = appKitRectToTopLeft(msgRect(wFocus.nsWindow, sel("frame")), primaryH)
			shownPl = wFocus.Placement()
		})
		if math.Abs(float64(fAfter.X-(work.X+36))) > 2 || math.Abs(float64(fAfter.Y-(work.Y+42))) > 2 || shownPl == "" {
			t.Fatalf("second Activate after aborted first show = frame %+v pl=%q, want origin (%v,%v)",
				fAfter, shownPl, work.X+36, work.Y+42)
		}
		onMain(t, wFocus.Hide)
		var frozenPl string
		onMain(t, func() { frozenPl = wFocus.Placement() })
		if frozenPl == "" || frozenPl != shownPl {
			t.Fatalf("stage-2 Hide Placement() = %q, want frozen %q", frozenPl, shownPl)
		}

		// 2. Reentrant Close() inside applyRestorePlacementBeforeShow (via Resized) aborts Activate.
		resizePl := encodeMacPlacement(macSavedPlacement{
			X:             work.X + 40,
			Y:             work.Y + 40,
			W:             380,
			H:             260,
			DisplayID:     displays[0].ID,
			DisplayBounds: displays[0].Bounds,
		})
		recResize := &recorder{}
		var wClose *window
		recResize.onResized = func() {
			if wClose != nil && !wClose.closed {
				wClose.Close()
			}
		}
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{
				Title:     "ambi darwin reenter close resize",
				Width:     300,
				Height:    200,
				Resizable: true,
				Hidden:    true,
				Placement: resizePl,
			}, recResize)
			if err != nil {
				panic(err)
			}
			wClose = pw.(*window)
			// Simulate screen shrinking before Activate so applyRestorePlacementBeforeShow resizes and fires Resized.
			wClose.normalWidth = float64(work.W + 400)
		})
		onMain(t, wClose.Activate)
		var closed bool
		var closedPl string
		onMain(t, func() {
			closed = wClose.closed
			closedPl = wClose.Placement()
		})
		var visClose []bool
		recResize.get(func() { visClose = slices.Clone(recResize.visibility) })
		if !closed || len(visClose) != 0 || closedPl != "" {
			t.Fatalf("reentrant Close in applyRestorePlacementBeforeShow: closed=%v vis=%v pl=%q", closed, visClose, closedPl)
		}

		// 2b. Reentrant Hide() inside applyRestorePlacementBeforeShow Resized preserves pendingPlacement & empty Placement.
		recResHide := &recorder{}
		var wResHide *window
		blockResHide := true
		recResHide.onResized = func() {
			if blockResHide && wResHide != nil && !wResHide.closed && !wResHide.hidden {
				wResHide.Hide()
			}
		}
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{
				Title:     "ambi darwin reenter hide resize",
				Width:     300,
				Height:    200,
				Resizable: true,
				Hidden:    true,
				Placement: resizePl,
			}, recResHide)
			if err != nil {
				panic(err)
			}
			wResHide = pw.(*window)
			wResHide.normalWidth = float64(work.W + 400)
		})
		t.Cleanup(func() { onMain(t, wResHide.Close) })
		onMain(t, wResHide.Activate)
		var resHidHidden, resHidHidden2, resHidInit bool
		var resHidPl, resHidPending, resHidPl2, resHidPending2 string
		var resHidPhase darwinGeometryPhase
		onMain(t, func() {
			resHidHidden = wResHide.hidden
			resHidPl = wResHide.Placement()
			resHidPending = wResHide.pendingPlacement
			resHidPhase = wResHide.phase
			resHidInit = wResHide.isInitializingGeometry()
		})
		if !resHidHidden || resHidPl != "" || resHidPending != resizePl || resHidPhase != phaseIdle || resHidInit {
			t.Fatalf("reentrant Hide in Resized leaked state: hidden=%v pl=%q pending=%q phase=%v init=%v",
				resHidHidden, resHidPl, resHidPending, resHidPhase, resHidInit)
		}
		onMain(t, func() {
			blockResHide = false
			wResHide.Activate()
			resHidHidden2 = wResHide.hidden
			resHidPl2 = wResHide.Placement()
			resHidPending2 = wResHide.pendingPlacement
		})
		if resHidHidden2 || resHidPl2 == "" || resHidPending2 != "" {
			t.Fatalf("retry Activate after Resized-Hide failed: hidden=%v pl=%q pending=%q",
				resHidHidden2, resHidPl2, resHidPending2)
		}

		// 3. Reentrant Hide() inside VisibilityChanged(true) skips pendingMaximize.
		vr := &macVisReentryRecorder{recorder: &recorder{}}
		var wVis *window
		vr.onVis = func(v bool) {
			if v && wVis != nil {
				wVis.Hide()
			}
		}
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{
				Title:     "ambi darwin reenter hide vis",
				Width:     320,
				Height:    220,
				Resizable: true,
				Hidden:    true,
				State:     platform.WindowStateMaximized,
			}, vr)
			if err != nil {
				panic(err)
			}
			wVis = pw.(*window)
		})
		t.Cleanup(func() { onMain(t, wVis.Close) })
		onMain(t, wVis.Activate)
		var visHidden bool
		var visState platform.WindowState
		onMain(t, func() {
			visHidden = wVis.hidden
			visState = wVis.State()
		})
		if !visHidden || visState != platform.WindowStateNormal {
			t.Fatalf("reentrant Hide in VisibilityChanged did not abort pendingMaximize: hidden=%v state=%v",
				visHidden, visState)
		}
	})

	t.Run("windowDidChangeScreen during phaseFullScreen preserves relaxed contentMaxSize", func(t *testing.T) {
		wFS := openWindow(t, platform.WindowOptions{
			Title:     "ambi darwin fs screen change",
			Width:     360,
			Height:    240,
			MaxWidth:  520,
			MaxHeight: 400,
			Resizable: true,
			State:     platform.WindowStateFullScreen,
		}, &recorder{})
		t.Cleanup(func() { leaveFullScreen(t, wFS) })
		waitGeometryState(t, wFS, "enter fullscreen for screen-change test", fullScreenTimeout, platform.WindowStateFullScreen)
		var maxSz nsSize
		onMain(t, func() {
			del := send(wFS.nsWindow, "delegate")
			send(del, "windowDidChangeScreen:", objc.ID(0))
			maxSz = msgSize(wFS.nsWindow, sel("contentMaxSize"))
		})
		if maxSz.W < 1e30 || maxSz.H < 1e30 {
			t.Fatalf("windowDidChangeScreen in phaseFullScreen re-locked contentMaxSize = %+v, want >=1e30", maxSz)
		}
	})
}

type macVisReentryRecorder struct {
	*recorder
	onVis func(bool)
}

func (r *macVisReentryRecorder) VisibilityChanged(v bool) {
	r.recorder.VisibilityChanged(v)
	if r.onVis != nil {
		r.onVis(v)
	}
}

func TestDarwinCanEmitMovedCallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		win  *window
		want bool
	}{
		{"idle", &window{phase: phaseIdle}, true},
		{"fullscreen", &window{phase: phaseFullScreen}, true},
		{"entering", &window{phase: phaseEnteringFullScreen}, false},
		{"exiting", &window{phase: phaseExitingFullScreen}, false},
		{"restoring", &window{phase: phaseRestoringAfterExit}, false},
		{"applying-zoom", &window{phase: phaseIdle, applyingTarget: optionalRect{valid: true}}, false},
		{"first-show", &window{phase: phaseIdle, firstShow: darwinFirstShowScope{seq: 1, active: 1}}, false},
	} {
		if got := tc.win.canEmitMovedCallback(); got != tc.want {
			t.Errorf("%s: canEmitMovedCallback() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
