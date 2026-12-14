package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestOccludedAndHiddenAnimationThrottleADR012(t *testing.T) {
	t.Run("occluded animation throttles to 250ms while input and notify stay immediate and restore resumes immediately", func(t *testing.T) {
		var target float32
		var anim Animated[float32]
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(320).
				Child(Div().ID("box").Width(10 + anim.Value(cx)).Height(40)).
				Child(Div().ID("marker").Width(target).Height(20))
		})
		h := NewHeadless(v, HeadlessOptions{ManualClock: true})
		defer h.Close()

		var settledCalls int
		h.do(func() {
			w := h.w
			probe := &occlusionFrameProbe{}
			w.plat, w.surface = probe, probe
			defer func() {
				w.stopOcclusionRetries()
				w.stopOccludedAnimTimer()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()

			// 1. Visible animation requests next frame immediately.
			probe.covered = false
			anim.AnimateTo(&Cx{w: w, view: v}, 100, Timing{Duration: 1000 * time.Millisecond, Easing: Linear})
			anim.OnSettled(func(*Cx) { settledCalls++ })
			reqs0 := probe.requests
			w.produceFrame(true)
			if !w.animating || !w.needsFrame || !w.animOnly || probe.requests != reqs0+1 {
				t.Fatalf("visible animating frame should request immediately: animating=%v needs=%v animOnly=%v req=%d->%d",
					w.animating, w.needsFrame, w.animOnly, reqs0, probe.requests)
			}

			// 2. Occlude window: committed animating frame throttles next tick onto 250ms timer (no immediate RequestFrame).
			probe.covered = true
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if w.needsFrame || !w.animThrottledPending || w.animThrottleTimer == nil {
				t.Fatalf("occluded animation should throttle onto timer: needs=%v pending=%v timer=%v",
					w.needsFrame, w.animThrottledPending, w.animThrottleTimer != nil)
			}
			reqsOccluded := probe.requests

			// Advancing < 250ms (e.g. 200ms) fires 0 animation requests.
			*h.app.clock = h.app.clock.Add(200 * time.Millisecond)
			h.app.runTimers()
			if probe.requests != reqsOccluded || w.needsFrame {
				t.Fatalf("below 250ms window fired premature animation frame: req=%d->%d needs=%v",
					reqsOccluded, probe.requests, w.needsFrame)
			}

			// Input / Notify while throttled must bypass throttle immediately without disturbing the 250ms cadence.
			target = 42
			w.invalidate(v)
			if !w.needsFrame || w.animOnly || probe.requests != reqsOccluded+1 {
				t.Fatalf("Notify/invalidate while occluded must request immediately: needs=%v animOnly=%v req=%d->%d",
					w.needsFrame, w.animOnly, reqsOccluded, probe.requests)
			}
			reqsAfterInput := probe.requests
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			// Post-input commit preserves throttled animation timer instead of spinning at 60Hz.
			if w.needsFrame || !w.animThrottledPending || probe.requests != reqsAfterInput {
				t.Fatalf("post-input frame while occluded should keep animation throttled: needs=%v pending=%v req=%d->%d",
					w.needsFrame, w.animThrottledPending, reqsAfterInput, probe.requests)
			}

			// Advancing remaining 50ms completes the 250ms tick -> requests 1 animation frame (4 Hz).
			*h.app.clock = h.app.clock.Add(50 * time.Millisecond)
			h.app.runTimers()
			if !w.needsFrame || !w.animOnly || probe.requests != reqsAfterInput+1 {
				t.Fatalf("250ms tick did not step throttled animation: needs=%v animOnly=%v req=%d->%d",
					w.needsFrame, w.animOnly, reqsAfterInput, probe.requests)
			}

			// Simulate frame delivery while still occluded -> schedules next 250ms tick.
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if w.needsFrame || !w.animThrottledPending {
				t.Fatalf("after 4Hz tick while occluded, expected next 250ms sleep: needs=%v pending=%v",
					w.needsFrame, w.animThrottledPending)
			}

			// 3. Become visible before next 250ms deadline -> cancels throttle and resumes immediately.
			probe.covered = false
			reqsBeforeRestore := probe.requests
			*h.app.clock = h.app.clock.Add(30 * time.Millisecond)
			w.wakeVisual()
			if !w.needsFrame || !w.animOnly || w.animThrottleTimer != nil || w.animThrottledPending || probe.requests != reqsBeforeRestore+1 {
				t.Fatalf("restore visibility did not immediately resume animation: needs=%v animOnly=%v timer=%v pending=%v req=%d->%d",
					w.needsFrame, w.animOnly, w.animThrottleTimer != nil, w.animThrottledPending, reqsBeforeRestore, probe.requests)
			}

			// 4. Advance past wall-clock animation duration while occluded/hidden -> settles cleanly with OnSettled preserved.
			probe.covered = true
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			*h.app.clock = h.app.clock.Add(900 * time.Millisecond)
			h.app.runTimers()
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if w.animating || settledCalls != 1 {
				t.Fatalf("expected animation to settle on wall deadline while occluded: animating=%v settledCalls=%d",
					w.animating, settledCalls)
			}
			if w.animThrottleTimer != nil {
				t.Fatal("leftover throttle timer after animation settled")
			}
		})
	})

	t.Run("hide keeps the pending animation frame and throttles from the next schedule", func(t *testing.T) {
		var anim Animated[float32]
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(320).Child(Div().Width(10 + anim.Value(cx)).Height(20))
		})
		h := NewHeadless(v, HeadlessOptions{ManualClock: true})
		defer h.Close()

		h.do(func() {
			w := h.w
			probe := &webFrameProbe{}
			w.plat, w.surface = probe, probe
			defer func() {
				w.stopOcclusionRetries()
				w.stopOccludedAnimTimer()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()

			anim.AnimateTo(&Cx{w: w, view: v}, 50, Timing{Duration: 800 * time.Millisecond})
			w.produceFrame(true)
			if !w.needsFrame || !w.animOnly {
				t.Fatalf("expected active animOnly frame pending, got needs=%v animOnly=%v", w.needsFrame, w.animOnly)
			}

			// Hiding does not withdraw the frame already asked for.
			(*platformHandler)(w).VisibilityChanged(false)
			if !w.needsFrame || w.animThrottleTimer != nil {
				t.Fatalf("VisibilityChanged(false) changed the pending frame: needs=%v timer=%v",
					w.needsFrame, w.animThrottleTimer != nil)
			}

			// The pending frame commits while hidden; its scheduleAnimation throttles.
			reqs, renders := probe.requests, probe.renders
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if w.needsFrame || w.animThrottleTimer == nil || !w.animThrottledPending || probe.requests != reqs || probe.renders != renders {
				t.Fatalf("hidden commit did not throttle: needs=%v timer=%v pending=%v req=%d->%d renders=%d->%d",
					w.needsFrame, w.animThrottleTimer != nil, w.animThrottledPending, reqs, probe.requests, renders, probe.renders)
			}
			*h.app.clock = h.app.clock.Add(occludedAnimThrottle - time.Millisecond)
			h.app.runTimers()
			if w.needsFrame {
				t.Fatal("hidden animation stepped before 250ms")
			}
			*h.app.clock = h.app.clock.Add(time.Millisecond)
			h.app.runTimers()
			if !w.needsFrame || probe.requests != reqs+1 {
				t.Fatalf("hidden animation did not step at 250ms: needs=%v req=%d->%d", w.needsFrame, reqs, probe.requests)
			}
			(*platformHandler)(w).Frame(platform.FrameInfo{})

			reqsBeforeShow := probe.requests
			(*platformHandler)(w).VisibilityChanged(true)
			if !w.needsFrame || !w.animOnly || w.animThrottleTimer != nil || probe.requests != reqsBeforeShow+1 {
				t.Fatalf("VisibilityChanged(true) did not resume animation immediately: needs=%v animOnly=%v timer=%v req=%d->%d",
					w.needsFrame, w.animOnly, w.animThrottleTimer != nil, reqsBeforeShow, probe.requests)
			}
		})
	})

	t.Run("auto-scroll throttles while occluded", func(t *testing.T) {
		v := newView(func(*Cx) Element { return Div().ID("root").Size(200) })
		h := NewHeadless(v, HeadlessOptions{ManualClock: true})
		defer h.Close()

		h.do(func() {
			w := h.w
			probe := &occlusionFrameProbe{}
			w.plat, w.surface = probe, probe
			defer func() {
				w.stopOcclusionRetries()
				w.stopOccludedAnimTimer()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()

			probe.covered = true
			w.scrollAdvancing = true
			w.scheduleAnimation(&frame{})
			if w.needsFrame || w.animThrottleTimer == nil || !w.animThrottledPending {
				t.Fatalf("scrollAdvancing while occluded did not throttle: needs=%v timer=%v pending=%v",
					w.needsFrame, w.animThrottleTimer != nil, w.animThrottledPending)
			}
		})
	})

	t.Run("Render Animated.Loop with a Spinner keeps rebuilding across hide and restore", func(t *testing.T) {
		var loop Animated[float32]
		var renderCount int
		var lastLoop float32
		v := newView(func(cx *Cx) Element {
			renderCount++
			loop.Loop(cx, Timing{Duration: 400 * time.Millisecond, Easing: Linear}, 0, 100, 0)
			lastLoop = loop.Value(cx)
			return Div().ID("root").Size(320).
				Child(Spinner()).
				Child(Div().ID("bar").Width(10 + lastLoop).Height(20))
		})
		h := NewHeadless(v, HeadlessOptions{ManualClock: true})
		defer h.Close()

		h.do(func() {
			w := h.w
			probe := &occlusionFrameProbe{}
			w.plat, w.surface = probe, probe
			defer func() {
				w.stopOcclusionRetries()
				w.stopOccludedAnimTimer()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()

			*h.app.clock = h.app.clock.Add(50 * time.Millisecond)
			w.stepAnimation()
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if !w.animating || renderCount < 2 || !w.needsFrame || w.repaint {
				t.Fatalf("expected a pending Render rebuild: animating=%v renders=%d needs=%v repaint=%v",
					w.animating, renderCount, w.needsFrame, w.repaint)
			}

			// Hide with the rebuild pending; a paint wake must not turn it into a repaint.
			(*platformHandler)(w).VisibilityChanged(false)
			w.markPaintState("")
			if !w.needsFrame || w.paintOnly || w.repaint {
				t.Fatalf("pending rebuild degraded after hide: needs=%v paintOnly=%v repaint=%v", w.needsFrame, w.paintOnly, w.repaint)
			}
			rendersBeforeHiddenFrame := renderCount
			*h.app.clock = h.app.clock.Add(10 * time.Millisecond)
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if renderCount <= rendersBeforeHiddenFrame || !w.animThrottledPending || w.needsFrame {
				t.Fatalf("hidden frame did not rebuild then throttle: renders %d->%d pending=%v needs=%v",
					rendersBeforeHiddenFrame, renderCount, w.animThrottledPending, w.needsFrame)
			}

			*h.app.clock = h.app.clock.Add(occludedAnimThrottle)
			h.app.runTimers()
			rendersBeforeTick := renderCount
			loopBeforeTick := lastLoop
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if renderCount <= rendersBeforeTick || lastLoop == loopBeforeTick {
				t.Fatalf("throttled tick did not rebuild Animated.Loop: renders %d->%d loop %v->%v",
					rendersBeforeTick, renderCount, loopBeforeTick, lastLoop)
			}

			(*platformHandler)(w).VisibilityChanged(true)
			rendersBeforeShow := renderCount
			*h.app.clock = h.app.clock.Add(40 * time.Millisecond)
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if renderCount <= rendersBeforeShow || w.animThrottledPending || !w.needsFrame {
				t.Fatalf("restore did not resume per-frame rebuilds: renders %d->%d pending=%v needs=%v",
					rendersBeforeShow, renderCount, w.animThrottledPending, w.needsFrame)
			}
		})
	})
}
