//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestOutputClock(t *testing.T) {
	const a, b uintptr = 3, 7
	all := map[uintptr]*output{a: {refresh: 60000}, b: {refresh: 144000}}
	entered := map[uintptr]bool{a: true}
	var c outputClock
	c.changeOutputs(entered, all)
	if !c.reset || c.interval != time.Second/60 {
		t.Fatalf("enter 60Hz = %+v", c)
	}
	c.reset = false
	entered[b] = true
	c.changeOutputs(entered, all)
	if !c.reset || c.interval != 0 {
		t.Fatalf("ambiguous output = %+v", c)
	}
	c.reset = false
	c.presented(b, 6944444, entered)
	if !c.reset || c.output != b || c.interval != 6944444 {
		t.Fatalf("presented at 144Hz = %+v", c)
	}
	c.reset = false
	c.presented(b, 6944444, entered)
	if c.reset {
		t.Fatal("unchanged feedback invalidated the clock")
	}
	c.presented(b, 16666667, entered)
	if !c.reset || c.interval != 16666667 {
		t.Fatalf("refresh change = %+v", c)
	}
	c.reset = false
	c.discarded()
	if !c.reset {
		t.Fatal("discard did not invalidate prediction")
	}
	delete(entered, a)
	c.changeOutputs(entered, all)
	if c.output != b || c.interval != time.Second/144 {
		t.Fatalf("leave old output = %+v", c)
	}
	c.reset = false
	c.presented(a, 12345, entered)
	if c.reset || c.output != b || c.interval != time.Second/144 {
		t.Fatalf("stale feedback from old output = %+v", c)
	}
	delete(entered, b)
	c.changeOutputs(entered, all)
	if !c.reset || c.output != 0 || c.interval != 0 {
		t.Fatalf("left last output = %+v", c)
	}
}

func TestOutputClockSwitchAndUnknownRefresh(t *testing.T) {
	const slow, fast = time.Second / 60, time.Second / 120
	entered := map[uintptr]bool{1: true, 2: true}
	now := time.Unix(100, 0)
	var c outputClock
	c.presentedAt(1, uint32(slow), now, entered)
	if got := c.nextTarget(now); got != now.Add(slow) {
		t.Fatalf("60 Hz target = %v", got)
	}
	c.reset = false
	c.presentedAt(2, uint32(fast), now, entered)
	if !c.reset || c.interval != fast || c.nextTarget(now) != now.Add(fast) {
		t.Fatalf("120 Hz target clamped to previous output: %+v", c)
	}
	c.reset = false
	c.presentedAt(2, 0, now.Add(fast), entered)
	if !c.reset || c.interval != 0 || !c.lastPresented.IsZero() || !c.nextTarget(now).IsZero() {
		t.Fatalf("unknown refresh kept a prediction: %+v", c)
	}
	c.presented(2, uint32(fast), entered)
	if !c.nextTarget(now).IsZero() {
		t.Fatal("interval alone revived the old phase")
	}
	c.presentedAt(2, uint32(fast), now.Add(2*fast), entered)
	if got := c.nextTarget(now.Add(2 * fast)); got != now.Add(3*fast) {
		t.Fatalf("new sample target = %v", got)
	}
}

func TestFramePacingDeadlineAndRecovery(t *testing.T) {
	now := time.Unix(0, 0)
	var f framePacing
	if f.allowed() || !f.next(now).IsZero() {
		t.Fatal("new surface may present or has an idle timer")
	}
	f.request(now)
	f.request(now.Add(time.Millisecond))
	if f.deliver(now) || !f.deliver(now.Add(logicalInterval)) || f.pending || f.allowed() {
		t.Fatal("configure wait did not coalesce into a logical frame")
	}
	f.configure(now, false)
	if !f.allowed() || !f.deliver(now) || f.deliver(now) {
		t.Fatal("first configure did not authorize a single initial frame")
	}
	f.callbackDue = now.Add(callbackLimit)
	f.request(now)
	if f.deliver(f.callbackDue.Add(-1)) || f.next(now) != f.callbackDue {
		t.Fatal("new work bypassed an outstanding callback")
	}
	if !f.deliver(f.callbackDue) || f.allowed() || !f.reset || f.deliver(f.callbackDue) {
		t.Fatal("missing callback did not yield exactly one logical frame at deadline")
	}
	f.reset = false
	now = f.callbackDue.Add(10 * time.Millisecond)
	f.request(now)
	if !f.deliver(now.Add(logicalInterval)) || f.allowed() || f.reset || !f.next(now).IsZero() {
		t.Fatal("stalled timer fallback is not bounded or remains active when idle")
	}
	f.done(now)
	if !f.allowed() || !f.deliver(now) || f.deliver(now) {
		t.Fatal("late callback did not authorize exactly one repaint")
	}
	f.configure(now, true)
	f.request(now)
	if f.allowed() || !f.reset || !f.deliver(now.Add(logicalInterval)) {
		t.Fatal("suspended surface lost its logical wake")
	}
	f.recover(now)
	if f.allowed() {
		t.Fatal("input overrode active suspended state")
	}
	f.configure(now, false)
	if !f.allowed() || !f.deliver(now) || f.deliver(now) {
		t.Fatal("unsuspend did not repaint once")
	}
	f.callbackDue = now.Add(callbackLimit)
	f.done(now)
	if f.deliver(now) || !f.next(now).IsZero() {
		t.Fatal("callback with no work woke a frame")
	}
	f.unmap()
	if f.allowed() || !f.next(now).IsZero() {
		t.Fatal("unmap retained a permit or timer")
	}
}

func TestUnsuspendWithOutstandingCallback(t *testing.T) {
	now := time.Unix(0, 0)
	f := framePacing{configured: true, callbackDue: now.Add(callbackLimit)}
	f.configure(now, true)
	now = now.Add(2 * callbackLimit)
	f.configure(now, false)
	if !f.deliver(now) || !f.allowed() || f.callbackDue != now.Add(callbackLimit) {
		t.Fatalf("unsuspend lost its repaint: %+v", f)
	}
}

type contentLostFrameHandler struct {
	platform.Handler
	got []platform.FrameInfo
}

func (h *contentLostFrameHandler) Frame(info platform.FrameInfo) {
	h.got = append(h.got, info)
}

func TestFramePredictionAfterPermitLoss(t *testing.T) {
	for _, cause := range []string{"suspended", "callback timeout"} {
		t.Run(cause, func(t *testing.T) {
			h := &contentLostFrameHandler{}
			w := &window{handler: h, outputs: map[uintptr]bool{1: true}}
			now := time.Unix(100, 0)
			const interval = time.Second / 60
			w.pacing.configure(now, false)
			w.clock.presentedAt(1, uint32(interval), now, w.outputs)
			w.tick(now)
			if len(h.got) != 1 || h.got[0].Target != now.Add(interval) {
				t.Fatalf("initial prediction = %+v", h.got)
			}

			w.pacing.request(now)
			w.pacing.callbackDue = now.Add(callbackLimit)
			if cause == "suspended" {
				w.pacing.configure(now, true)
				now = now.Add(logicalInterval)
			} else {
				now = w.pacing.callbackDue
			}
			w.tick(now)
			if !w.Occluded() || len(h.got) != 2 || !h.got[1].ResetPrediction || !h.got[1].Target.IsZero() || !w.clock.lastPresented.IsZero() {
				t.Fatalf("first logical frame = %+v, clock = %+v", h.got, w.clock)
			}
			w.pacing.request(now)
			// Expiry of an outstanding callback during suspension is not a
			// second loss of the same permit.
			now = now.Add(callbackLimit)
			w.tick(now)
			if len(h.got) != 3 || h.got[2].ResetPrediction || !h.got[2].Target.IsZero() {
				t.Fatalf("second logical frame = %+v", h.got)
			}
			if cause == "suspended" {
				w.pacing.configure(now, false)
			}
			w.pacing.done(now)
			w.tick(now)
			if w.Occluded() || len(h.got) != 4 || !h.got[3].Target.IsZero() {
				t.Fatalf("recovery without presentation = %+v", h.got)
			}
			w.clock.presentedAt(1, uint32(interval), now, w.outputs)
			w.pacing.request(now)
			// Non-committing recovery tick armed lastNoCommit, so same-instant next tick waits 1 interval.
			w.tick(now)
			if len(h.got) != 4 || w.pacing.next(now) != now.Add(interval) {
				t.Fatalf("expected post-recovery rate limit at %v, got events=%+v next=%v", now, h.got, w.pacing.next(now))
			}
			now = now.Add(interval)
			w.tick(now)
			if len(h.got) != 5 || h.got[4].Target != now.Add(interval) {
				t.Fatalf("recovery with new sample = %+v", h.got)
			}
		})
	}

	t.Run("idle timeout with late feedback", func(t *testing.T) {
		mc := newMockWaylandClient()
		p, w, _ := newTestWaylandWindow(mc)
		defer w.cancelFeedback()
		h := &contentLostFrameHandler{}
		w.handler = h
		p.hasPresentationClockID = true
		p.clockNow = func(int32) (int64, error) { return 10_000_000_000, nil }
		now := time.Now()
		const interval = uint32(time.Second / 60)
		w.clock.presentedAt(40, interval, now, w.outputs)
		w.tick(now)
		frame := w.PreparePresent()
		frame.BeforePresent()
		w.CompletePresent(frame, true)
		now = w.pacing.callbackDue
		w.tick(now)
		if !w.Occluded() || !w.clock.lastPresented.IsZero() || len(h.got) != 1 || len(w.feedback) != 1 {
			t.Fatalf("idle timeout: frames=%+v clock=%+v feedback=%v", h.got, w.clock, w.feedback)
		}
		for fb := range w.feedback {
			mc.enqueue(fb, 0, 40)
			mc.enqueue(fb, 1, 0, 10, 0, uintptr(interval), 0, 0, 0)
		}
		mc.enqueue(w.callback, 0, 1)
		p.client.dispatchQueuePending(p.display, p.feedbackQueue)
		w.tick(now)
		if len(w.feedback) != 0 || len(h.got) != 2 || !h.got[1].ResetPrediction || !h.got[1].Target.IsZero() {
			t.Fatalf("late feedback on recovery: frames=%+v feedback=%v", h.got, w.feedback)
		}

		// Renewing without committing right after recovery must be rate-limited by 1 effective interval
		// and emit zero extra surface commits or requests.
		mc.mu.Lock()
		mc.calls = nil
		mc.mu.Unlock()
		w.pacing.request(now)
		w.pacing.interval = w.pacingInterval()
		if got, want := w.pacing.next(now), now.Add(time.Duration(interval)); !got.Equal(want) {
			t.Fatalf("post-recovery renewal next = %v, want %v", got, want)
		}
		w.tick(now)
		if len(h.got) != 2 {
			t.Fatalf("same-instant renewal bypassed rate limit: got %d frames", len(h.got))
		}
		now = now.Add(time.Duration(interval))
		w.tick(now)
		if len(h.got) != 3 {
			t.Fatalf("post-recovery renewal did not run after 1 interval: got %d frames", len(h.got))
		}
		mc.mu.Lock()
		recoveryNoCommitCalls := len(mc.calls)
		mc.mu.Unlock()
		if recoveryNoCommitCalls != 0 {
			t.Fatalf("post-recovery no-commit renewal emitted %d wayland calls, want 0", recoveryNoCommitCalls)
		}
	})
}

func TestWindowContentLostWaitsForConfigure(t *testing.T) {
	h := &contentLostFrameHandler{}
	w := &window{handler: h, contentLost: true}
	now := time.Unix(0, 0)
	w.pacing.request(now)
	w.tick(now.Add(logicalInterval))
	if len(h.got) != 1 || h.got[0].ContentLost || !w.contentLost {
		t.Fatalf("logical occluded tick consumed contentLost prematurely: got=%+v contentLost=%v", h.got, w.contentLost)
	}
	w.pacing.configure(now.Add(logicalInterval), false)
	w.tick(now.Add(logicalInterval))
	if len(h.got) != 2 || !h.got[1].ContentLost || w.contentLost {
		t.Fatalf("first configured frame missing ContentLost: got=%+v contentLost=%v", h.got, w.contentLost)
	}
}

func TestWaylandOcclusionRevokesPresentationOnce(t *testing.T) {
	for _, cause := range []string{"suspended", "stalled", "stalled during protocol drain"} {
		t.Run(cause, func(t *testing.T) {
			_, w, _ := newTestWaylandWindow(newMockWaylandClient())
			h := &contentLostFrameHandler{Handler: &geomHandlerRecorder{}}
			w.handler = h
			now := time.Unix(1, 0)
			w.pacing.repaint = false
			w.inFlightPresents = 1
			w.clock.presentedAt(40, 16_666_667, now, w.outputs)
			if cause == "suspended" {
				w.applyConfigure(wlConfigureState{suspended: true})
				w.applyConfigure(wlConfigureState{suspended: true})
			} else {
				if cause == "stalled during protocol drain" {
					w.initialSent, w.top, w.maxIntent = true, 10, wlMaxQueuedEnter
					w.pacing.request(now)
				}
				w.pacing.callbackDue = now.Add(callbackLimit)
				if due := w.nextFrame(); due != w.pacing.callbackDue {
					t.Fatalf("lost callback deadline: %v", due)
				}
				w.tick(w.pacing.callbackDue.Add(-1))
				if len(h.got) != 0 {
					t.Fatal("revoked before the callback deadline")
				}
				w.tick(w.pacing.callbackDue)
			}
			w.tick(now.Add(time.Second))
			if len(h.got) != 1 || !h.got[0].ContentLost || !h.got[0].ResetPrediction ||
				!h.got[0].Target.IsZero() || !w.Occluded() || !w.nextFrame().IsZero() {
				t.Fatalf("occlusion events=%+v pacing=%+v", h.got, w.pacing)
			}
			if w.PreparePresent() != nil || w.inFlightPresents != 1 {
				t.Fatal("occluded window issued another present")
			}
			w.inFlightPresents = 0
			if cause == "suspended" {
				w.applyConfigure(wlConfigureState{})
			} else {
				w.pacing.done(now)
			}
			w.tick(now)
			w.tick(now)
			if len(h.got) != 2 || w.Occluded() || w.PreparePresent() == nil {
				t.Fatalf("recovery events=%+v pacing=%+v", h.got, w.pacing)
			}
		})
	}
}

func TestFramePacingNoCommitRateLimitAndCompositorRecovery(t *testing.T) {
	t.Run("144Hz output rate-limits no-commit renewal and never spins", func(t *testing.T) {
		now := time.Unix(100, 0)
		var f framePacing
		f.interval = time.Second / 144
		f.configure(now, false)
		// Consume initial configure repaint so subsequent steps model idle no-commit callbacks.
		if !f.deliver(now) {
			t.Fatal("initial configure repaint did not deliver")
		}
		if f.repaint || !f.callbackDue.IsZero() || f.lastNoCommit != now || !f.next(now).IsZero() {
			t.Fatalf("post-configure state dirty: %+v", f)
		}

		// Non-committing initial repaint paces immediate renewal at now+interval; once interval passes,
		// idle request fires immediately and successive renewals keep pacing cleanly.
		f.request(now)
		wantNext := now.Add(f.interval)
		if got := f.next(now); !got.Equal(wantNext) || f.deliver(now) {
			t.Fatalf("same-instant renewal after non-committing configure = (%v, %v), want paced at %v", got, f.deliver(now), wantNext)
		}
		// Repeated input recover() or configured resize must NOT reset lastNoCommit.
		f.recover(now)
		f.configure(now, false)
		if f.repaint {
			t.Fatalf("same-state configure unexpectedly set repaint: %+v", f)
		}
		if got := f.next(now); !got.Equal(wantNext) || f.deliver(now) {
			t.Fatalf("recover/configured resize reset no-commit pacing: next=%v want %v deliver=%v", got, wantNext, f.deliver(now))
		}
		now = wantNext
		if got := f.next(now); !got.Equal(now) {
			t.Fatalf("idle first response at interval boundary = %v, want %v", got, now)
		}
		if !f.deliver(now) {
			t.Fatal("first no-commit deliver returned false")
		}
		f.request(now)
		if got, want := f.next(now), now.Add(f.interval); !got.Equal(want) {
			t.Fatalf("renewed no-commit next = %v, want %v (must not spin at now)", got, want)
		}
		if f.deliver(now.Add(f.interval).Add(-time.Nanosecond)) {
			t.Fatal("no-commit callback delivered before interval deadline")
		}

		// Advance 300ms simulating continuous renewal without PreparePresent/CompletePresent.
		cur := now
		end := now.Add(300 * time.Millisecond)
		ticks := 1 // already delivered initial tick at now
		for {
			due := f.next(cur)
			if due.IsZero() {
				t.Fatal("pending no-commit callback returned zero deadline")
			}
			if !due.After(cur) {
				t.Fatalf("no-commit next(%v) did not advance: got %v", cur, due)
			}
			if due.After(end) {
				break
			}
			cur = due
			if !f.deliver(cur) {
				t.Fatalf("deliver(%v) returned false at computed deadline", cur)
			}
			ticks++
			if ticks > 100 {
				t.Fatalf("excessive no-commit ticks (>100 in 300ms): spin detected")
			}
			f.request(cur)
		}
		// 300ms at 144Hz is ~43 intervals (+ initial tick at t=0 -> 44 ticks).
		if ticks < 40 || ticks > 46 {
			t.Fatalf("144Hz no-commit ticks in 300ms = %d, want [40, 46]", ticks)
		}

		// Stop renewing: deliver final pending tick and assert zero idle timer.
		if !f.deliver(f.next(cur)) {
			t.Fatal("final tick did not deliver")
		}
		if due := f.next(cur.Add(f.interval)); !due.IsZero() {
			t.Fatalf("stopped no-commit pacing left non-zero timer %v", due)
		}
	})

	t.Run("unknown output refresh falls back to 60Hz logicalInterval", func(t *testing.T) {
		now := time.Unix(200, 0)
		var f framePacing
		f.configure(now, false)
		f.deliver(now)

		f.request(now)
		if got, want := f.next(now), now.Add(logicalInterval); !got.Equal(want) || f.deliver(now) {
			t.Fatalf("same-instant fallback next = %v, want %v", got, want)
		}
		now = now.Add(logicalInterval)
		if !f.deliver(now) {
			t.Fatal("first fallback deliver failed")
		}
		f.request(now)
		if got, want := f.next(now), now.Add(logicalInterval); !got.Equal(want) {
			t.Fatalf("fallback no-commit next = %v, want %v", got, want)
		}
		cur := now
		end := now.Add(300 * time.Millisecond)
		ticks := 1
		for {
			due := f.next(cur)
			if due.IsZero() || !due.After(cur) {
				t.Fatalf("fallback no-commit next(%v) did not advance: got %v", cur, due)
			}
			if due.After(end) {
				break
			}
			cur = due
			if !f.deliver(cur) {
				t.Fatalf("fallback deliver(%v) failed", cur)
			}
			ticks++
			if ticks > 50 {
				t.Fatalf("excessive fallback no-commit ticks (>50 in 300ms): spin detected")
			}
			f.request(cur)
		}
		if ticks < 17 || ticks > 21 {
			t.Fatalf("60Hz fallback ticks in 300ms = %d, want [17, 21]", ticks)
		}
	})

	t.Run("dynamic refresh rate switch recalculates noCommitDeadline both ways", func(t *testing.T) {
		const i144 = time.Second / 144
		const i60 = time.Second / 60

		// 144Hz -> 60Hz: deadline expands from lastNoCommit + 1/144 to lastNoCommit + 1/60.
		now := time.Unix(250, 0)
		var f framePacing
		f.interval = i144
		f.configure(now, false)
		f.deliver(now)
		now = now.Add(i144)
		f.request(now)
		if !f.deliver(now) {
			t.Fatal("initial 144Hz deliver failed")
		}
		f.request(now)
		f.interval = i60
		if got, want := f.next(now), now.Add(i60); !got.Equal(want) {
			t.Fatalf("144Hz->60Hz next = %v, want %v", got, want)
		}
		if f.deliver(now.Add(i144)) {
			t.Fatal("144Hz->60Hz delivered early at old 144Hz interval")
		}
		if !f.deliver(now.Add(i60)) {
			t.Fatal("144Hz->60Hz did not deliver at expanded 60Hz deadline")
		}

		// 60Hz -> 144Hz: deadline tightens dynamically from lastNoCommit + 1/60 to lastNoCommit + 1/144.
		now = now.Add(i60)
		f.request(now)
		f.interval = i144
		if got, want := f.next(now), now.Add(i144); !got.Equal(want) {
			t.Fatalf("60Hz->144Hz next = %v, want %v", got, want)
		}
		if !f.deliver(now.Add(i144)) {
			t.Fatal("60Hz->144Hz did not deliver at tightened 144Hz deadline")
		}
	})

	t.Run("no empty surface commit during no-commit loop and seamless switch to wl_surface.frame on real present", func(t *testing.T) {
		mc := newMockWaylandClient()
		p, w, _ := newTestWaylandWindow(mc)
		defer w.cancelFeedback()
		h := &contentLostFrameHandler{}
		w.handler = h

		now := time.Unix(300, 0)
		const interval120 = time.Second / 120
		w.clock.presentedAt(40, uint32(interval120), now, w.outputs)
		w.tick(now) // consume initial configure repaint (sets lastNoCommit = now)

		mc.mu.Lock()
		mc.calls = nil
		mc.mu.Unlock()

		// Simulate 4 no-commit OnNextFrame ticks: each paces by at least 1 effective interval.
		cur := now
		for i := range 4 {
			w.pacing.request(cur)
			w.pacing.interval = w.pacingInterval()
			due := w.pacing.next(cur)
			if !due.After(cur) {
				t.Fatalf("tick %d did not rate-limit: cur=%v due=%v", i, cur, due)
			}
			cur = due
			w.tick(cur)
		}
		if len(h.got) != 5 {
			t.Fatalf("expected 1 configure + 4 no-commit ticks, got %d", len(h.got))
		}
		mc.mu.Lock()
		noCommitCalls := len(mc.calls)
		mc.mu.Unlock()
		if noCommitCalls != 0 {
			t.Fatalf("no-commit frame loop emitted %d wayland requests/commits, want 0", noCommitCalls)
		}

		// Failed CompletePresent(false) keeps lastNoCommit rate-limit intact (does not reset to tight loop).
		w.pacing.request(cur)
		cur = cur.Add(w.pacingInterval())
		w.tick(cur)
		badFrame := w.PreparePresent()
		badFrame.BeforePresent()
		w.CompletePresent(badFrame, false)
		w.pacing.request(cur)
		if w.pacing.lastNoCommit.IsZero() {
			t.Fatal("failed CompletePresent(false) cleared lastNoCommit prematurely")
		}
		w.pacing.interval = w.pacingInterval()
		if got := w.pacing.next(cur); !got.After(cur) {
			t.Fatalf("after failed present, next(%v)=%v must still rate-limit", cur, got)
		}

		// Real commit via CompletePresent(true) clears lastNoCommit and switches back to wl_surface.frame callbackDue.
		goodFrame := w.PreparePresent()
		goodFrame.BeforePresent()
		w.CompletePresent(goodFrame, true)
		if !w.pacing.lastNoCommit.IsZero() || w.pacing.callbackDue.IsZero() || w.callback == 0 {
			t.Fatalf("real CompletePresent(true) did not restore hardware callback pacing: lastNoCommit=%v callbackDue=%v cb=%d",
				w.pacing.lastNoCommit, w.pacing.callbackDue, w.callback)
		}

		// Compositor wl_callback.done completes and clears callbackDue/lastNoCommit cleanly.
		mc.enqueue(w.callback, 0, 1)
		p.client.dispatchQueuePending(p.display, p.feedbackQueue)
		if !w.pacing.callbackDue.IsZero() || !w.pacing.lastNoCommit.IsZero() {
			t.Fatalf("after wl_callback.done: callbackDue=%v lastNoCommit=%v, want both zero",
				w.pacing.callbackDue, w.pacing.lastNoCommit)
		}
	})
}
