//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDeliverFrameConsumesPendingResetPrediction(t *testing.T) {
	rec := &recorder{}
	a := &app{pasteboardReads: 1}
	w := &window{
		app:                    a,
		h:                      rec,
		pendingResetPrediction: true,
	}

	// While pasteboardReads > 0, deliverFrame returns early and retains pendingResetPrediction.
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if !w.pendingResetPrediction {
		t.Fatal("pendingResetPrediction cleared while pasteboardReads > 0")
	}
	if rec.frames != 0 {
		t.Fatalf("Frame delivered while pasteboardReads > 0: frames=%d", rec.frames)
	}

	// Once pasteboardReads returns to 0, deliverFrame sets ResetPrediction and clears the flag.
	a.pasteboardReads = 0
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if w.pendingResetPrediction {
		t.Fatal("pendingResetPrediction not cleared after Frame delivery")
	}
	if rec.frames != 1 || !rec.info.ResetPrediction {
		t.Fatalf("deliverFrame did not forward ResetPrediction: frames=%d info=%+v", rec.frames, rec.info)
	}

	// Subsequent frame delivery leaves ResetPrediction false.
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if rec.frames != 2 || rec.info.ResetPrediction {
		t.Fatalf("subsequent deliverFrame kept ResetPrediction=true: frames=%d info=%+v", rec.frames, rec.info)
	}
}

func TestFrameTimerStateSyncMock(t *testing.T) {
	type mockCall struct {
		op     string
		handle objc.ID
		sec    float64
	}
	now := time.Unix(3000, 0)
	var calls []mockCall
	valid := map[objc.ID]bool{}
	nextHandle := objc.ID(100)
	createReturnsZero := false
	ops := frameTimerOps{
		isValid: func(id objc.ID) bool {
			calls = append(calls, mockCall{op: "isValid", handle: id})
			return valid[id]
		},
		setFireDate: func(id objc.ID, sec float64) {
			calls = append(calls, mockCall{op: "setFireDate", handle: id, sec: sec})
		},
		create: func(sec float64, _ objc.ID) objc.ID {
			calls = append(calls, mockCall{op: "create", sec: sec})
			if createReturnsZero {
				return 0
			}
			h := nextHandle
			nextHandle++
			valid[h] = true
			return h
		},
		invalidate: func(id objc.ID) {
			calls = append(calls, mockCall{op: "invalidate", handle: id})
			valid[id] = false
		},
		release: func(id objc.ID) {
			calls = append(calls, mockCall{op: "release", handle: id})
		},
	}
	resetCalls := func() { calls = nil }
	var s frameTimerState

	// No delegate and no timer: zero native calls.
	s.sync(0, timerFallback, now, ops)
	s.sync(1, timerExtendWatchdog, now, ops)
	if len(calls) != 0 || s.hasTimer() || !s.fireAt.IsZero() {
		t.Fatalf("expected no-op with empty state, calls=%+v state=%+v", calls, s)
	}

	// create returning 0 must leave fireAt zero.
	createReturnsZero = true
	s.sync(1, timerFallback, now, ops)
	if s.hasTimer() || !s.fireAt.IsZero() || len(calls) != 1 || calls[0].op != "create" {
		t.Fatalf("failed create mutated state: calls=%+v state=%+v", calls, s)
	}
	createReturnsZero = false
	resetCalls()

	// Create watchdog timer.
	s.sync(1, timerWatchdog, now, ops)
	if !s.hasTimer() || s.timer != 100 || !s.fireAt.Equal(now.Add(frameWatchdogDuration)) {
		t.Fatalf("watchdog create state=%+v", s)
	}
	resetCalls()

	// Extend when comfortable is a keep.
	s.sync(1, timerExtendWatchdog, now.Add(20*time.Millisecond), ops)
	if len(calls) != 1 || calls[0].op != "isValid" {
		t.Fatalf("expected keep on comfortable extend, calls=%+v", calls)
	}
	resetCalls()

	// Extend when near fire reschedules to now+watchdog.
	later := now.Add(60 * time.Millisecond)
	s.sync(1, timerExtendWatchdog, later, ops)
	if len(calls) != 2 || calls[1].op != "setFireDate" || !s.fireAt.Equal(later.Add(frameWatchdogDuration)) {
		t.Fatalf("expected reschedule on near extend, calls=%+v state=%+v", calls, s)
	}
	resetCalls()

	// Watchdog shortened to fallback.
	s.sync(1, timerFallback, later, ops)
	if len(calls) != 2 || calls[1].op != "setFireDate" || !s.fireAt.Equal(later.Add(frameFallbackDuration)) {
		t.Fatalf("expected shorten to fallback, calls=%+v state=%+v", calls, s)
	}
	resetCalls()

	// Overdue fallback keeps without extending to avoid starvation.
	overdue := later.Add(frameFallbackDuration + 5*time.Millisecond)
	s.sync(1, timerFallback, overdue, ops)
	if len(calls) != 1 || calls[0].op != "isValid" || !s.fireAt.Equal(later.Add(frameFallbackDuration)) {
		t.Fatalf("overdue fallback must not extend, calls=%+v state=%+v", calls, s)
	}
	resetCalls()

	// Invalid timer during extend releases only and never creates.
	valid[100] = false
	s.sync(1, timerExtendWatchdog, overdue, ops)
	if s.hasTimer() || !s.fireAt.IsZero() || len(calls) != 2 || calls[1].op != "release" {
		t.Fatalf("invalid extend should release only, calls=%+v state=%+v", calls, s)
	}
	resetCalls()

	// Invalid timer during fallback with delegate releases old and creates new.
	s.timer = 100
	s.fireAt = now.Add(time.Second)
	s.sync(1, timerFallback, now, ops)
	gotOps := make([]string, len(calls))
	for i, c := range calls {
		gotOps[i] = c.op
	}
	if !slices.Equal(gotOps, []string{"isValid", "release", "create"}) || s.timer != 101 {
		t.Fatalf("invalid fallback should release+create, ops=%v state=%+v", gotOps, s)
	}
	resetCalls()

	// Invalid timer with delegate==0 releases old and does not create.
	valid[101] = false
	s.sync(0, timerFallback, now, ops)
	gotOps = make([]string, len(calls))
	for i, c := range calls {
		gotOps[i] = c.op
	}
	if !slices.Equal(gotOps, []string{"isValid", "release"}) || s.hasTimer() || !s.fireAt.IsZero() {
		t.Fatalf("invalid fallback without delegate should release only, ops=%v state=%+v", gotOps, s)
	}
	resetCalls()

	// onFired releases without invalidating.
	s.sync(1, timerFallback, now, ops)
	resetCalls()
	s.onFired(ops)
	if s.hasTimer() || !s.fireAt.IsZero() || len(calls) != 1 || calls[0].op != "release" {
		t.Fatalf("onFired should release only, calls=%+v state=%+v", calls, s)
	}
	resetCalls()

	// sync(timerCancel) routes to cancel (invalidate + release).
	s.sync(1, timerFallback, now, ops)
	resetCalls()
	s.sync(1, timerCancel, now, ops)
	gotOps = make([]string, len(calls))
	for i, c := range calls {
		gotOps[i] = c.op
	}
	if s.hasTimer() || !s.fireAt.IsZero() || !slices.Equal(gotOps, []string{"invalidate", "release"}) {
		t.Fatalf("timerCancel should invalidate+release, ops=%v state=%+v", gotOps, s)
	}
}

func newOffscreenTimerWindow(rec *recorder) (*window, func(), error) {
	if err := registerClasses(); err != nil {
		return nil, nil, fmt.Errorf("registerClasses: %w", err)
	}
	rect := nsRect{Size: nsSize{W: 320, H: 240}}
	nsWin := send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
		rect, uint64(styleTitled|styleClosable|styleResizable), uint64(backingBuffered), false)
	if nsWin == 0 {
		return nil, nil, errors.New("NSWindow creation failed")
	}
	send(nsWin, "setReleasedWhenClosed:", false)
	view := send(send(objc.ID(clsView), "alloc"), "initWithFrame:", rect)
	delegate := send(objc.ID(clsWindowDelegate), "new")
	var link objc.ID
	if sendBool(view, "respondsToSelector:", sel("displayLinkWithTarget:selector:")) {
		if l := send(view, "displayLinkWithTarget:selector:", delegate, sel("displayLinkTick:")); l != 0 {
			send(l, "retain")
			send(l, "setPaused:", true)
			link = l
		}
	}
	send(nsWin, "setContentView:", view)
	w := &window{
		app:        &app{},
		h:          rec,
		nsWindow:   nsWin,
		view:       view,
		delegate:   delegate,
		link:       link,
		linkPaused: link != 0,
		ready:      true,
		width:      320,
		height:     240,
		scale:      1,
	}
	w.occlusionArgs = [2]uintptr{uintptr(nsWin), uintptr(selOcclusionState)}
	delegateWindows[delegate] = w
	viewWindows[view] = w
	cleanup := func() {
		w.stopFrames()
		delete(delegateWindows, delegate)
		delete(viewWindows, view)
		send(nsWin, "setContentView:", objc.ID(0))
		send(view, "release")
		send(nsWin, "release")
		send(delegate, "release")
	}
	return w, cleanup, nil
}

func TestFrameTimerOffscreenDisplayLinkLifecycle(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	var err error
	var skipMsg string
	onAnyMain(t, func() {
		withPool(func() {
			rec := &recorder{}
			w, cleanup, cerr := newOffscreenTimerWindow(rec)
			if cerr != nil {
				err = cerr
				return
			}
			defer cleanup()
			if w.link == 0 {
				skipMsg = "CADisplayLink unavailable on this macOS version"
				return
			}
			if !w.occluded() {
				skipMsg = "offscreen NSWindow unexpectedly reported visible"
				return
			}

			// Occluded scheduleFrame with active linkFiring creates a watchdog timer.
			w.frameRequested = true
			w.linkFiring = true
			w.scheduleFrame()
			origTimer := w.timer
			if origTimer == 0 || !sendBool(origTimer, "isValid") {
				err = fmt.Errorf("expected valid watchdog timer, got %#x", origTimer)
				return
			}

			// Keep frameRequested true across 20 occluded link ticks; timer handle must stay identical.
			rec.onFrame = func() { w.frameRequested = true }
			for i := range 20 {
				w.linkTick()
				if w.timer != origTimer {
					err = fmt.Errorf("tick %d replaced watchdog timer: got %#x, want %#x", i, w.timer, origTimer)
					return
				}
			}

			// Pulling fireAt inside the extend threshold must hit setFireDate: and push it forward.
			now := time.Now()
			w.fireAt = now.Add(10 * time.Millisecond)
			w.linkTick()
			if w.timer != origTimer || w.fireAt.Sub(now) < frameWatchdogDuration/2 {
				err = fmt.Errorf("near fireAt not extended: timer=%#x (want %#x) delta=%v", w.timer, origTimer, w.fireAt.Sub(now))
				return
			}

			// Manually invalidated timer is released and recreated by scheduleFrame.
			send(origTimer, "invalidate")
			w.scheduleFrame()
			if w.timer == 0 || w.timer == origTimer || !sendBool(w.timer, "isValid") {
				err = fmt.Errorf("invalidated timer not replaced: got %#x old=%#x", w.timer, origTimer)
				return
			}

			// Reentrancy guard in tick() blocks both linkTick and timerFired when inFrame is true.
			framesBefore := rec.frames
			w.inFrame = true
			w.frameRequested = false
			w.linkTick()
			w.timerFired()
			w.inFrame = false
			if rec.frames != framesBefore || w.linkPaused {
				err = fmt.Errorf("reentrant tick ran frame or paused link: frames=%d->%d linkPaused=%v",
					framesBefore, rec.frames, w.linkPaused)
				return
			}

			// Hidden window with armed timer cancels the timer on linkTick.
			rec.onFrame = nil
			w.frameRequested = true
			w.scheduleFrame()
			if w.timer == 0 {
				err = errors.New("expected timer before hidden linkTick")
				return
			}
			hiddenOldTimer := w.timer
			w.hidden = true
			w.linkTick()
			if w.timer != 0 || sendBool(hiddenOldTimer, "isValid") {
				err = fmt.Errorf("hidden linkTick leaked timer %#x (old valid=%v)", w.timer, sendBool(hiddenOldTimer, "isValid"))
				return
			}

			// pauseFrames clears linkFiring and timer.
			w.hidden = false
			w.linkFiring = true
			w.scheduleFrame()
			w.pauseFrames()
			if w.linkFiring || w.timer != 0 || !w.linkPaused {
				err = fmt.Errorf("pauseFrames left dirty state: linkFiring=%v timer=%#x linkPaused=%v",
					w.linkFiring, w.timer, w.linkPaused)
				return
			}

			// Closed window linkTick cancels timer and exits cleanly.
			w.linkPaused = false
			w.scheduleFrame()
			w.closed = true
			w.linkTick()
			if w.timer != 0 {
				err = fmt.Errorf("closed linkTick leaked timer %#x", w.timer)
				return
			}
		})
	})
	if skipMsg != "" {
		t.Skip(skipMsg)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestHandleResizeDeliversRequestedFrame(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	var err error
	onAnyMain(t, func() {
		withPool(func() {
			rec := &recorder{}
			w, cleanup, cerr := newOffscreenTimerWindow(rec)
			if cerr != nil {
				err = cerr
				return
			}
			defer cleanup()
			w.frameRequested = true
			w.width, w.height = 100, 100

			w.handleResize()
			if rec.frames != 1 || w.frameRequested || w.inFrame || w.timer != 0 {
				err = fmt.Errorf("handleResize frame delivery mismatch: frames=%d requested=%v inFrame=%v timer=%#x",
					rec.frames, w.frameRequested, w.inFrame, w.timer)
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}
