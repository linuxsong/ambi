package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

type countingFrameWindow struct {
	fakeThreadedWindow
	frameRequests int
}

func (w *countingFrameWindow) RequestFrame() {
	w.frameRequests++
}

func TestFrameSchedulerRingCapAndWraparound(t *testing.T) {
	base := time.Unix(2000, 0)
	const iv = 10 * time.Millisecond
	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv})

	// Fill exactly up to ring capacity: no eviction yet.
	for i := uint64(1); i <= frameSchedRingCap; i++ {
		at := base.Add(time.Duration(i) * time.Millisecond)
		s.recordSubmit(i, i, at, at, iv)
	}
	if s.count != frameSchedRingCap || s.ringEvictions != 0 {
		t.Fatalf("at cap: count=%d evictions=%d, want count=%d evictions=0", s.count, s.ringEvictions, frameSchedRingCap)
	}

	// Submitting cap+1 wraps and evicts the oldest entry (submitID 1).
	at := base.Add((frameSchedRingCap + 1) * time.Millisecond)
	s.recordSubmit(frameSchedRingCap+1, frameSchedRingCap+1, at, at, iv)
	if s.count != frameSchedRingCap || s.ringEvictions != 1 {
		t.Fatalf("at cap+1: count=%d evictions=%d, want count=%d evictions=1", s.count, s.ringEvictions, frameSchedRingCap)
	}
	if got := s.findIndex(1); got != -1 {
		t.Fatalf("evicted submitID 1 remained in ring at index %d", got)
	}
	for i := uint64(2); i <= frameSchedRingCap+1; i++ {
		if got := s.findIndex(i); got < 0 {
			t.Fatalf("submitID %d missing after wraparound", i)
		}
	}

	// Zero submitID and unknown ID lookups are no-ops.
	s.recordSubmit(0, 99, at, at, iv)
	s.cancelSubmit(0)
	s.cancelSubmit(999)
	s.onPresented(platform.PresentationFeedback{FrameID: 0}, at)
	s.onPresented(platform.PresentationFeedback{FrameID: 999}, at)
	if s.count != frameSchedRingCap {
		t.Fatalf("count changed after ignored operations: %d", s.count)
	}

	// Verify steady-state submit + feedback incurs zero heap allocations.
	var allocSched frameScheduler
	allocSched.onDisplayInfo(platform.FrameInfo{Interval: iv})
	id := uint64(1)
	allocs := testing.AllocsPerRun(100, func() {
		now := base.Add(time.Duration(id) * time.Millisecond)
		allocSched.recordSubmit(id, id, now, now, iv)
		allocSched.onPresented(platform.PresentationFeedback{
			FrameID:         id,
			PresentedAt:     now.Add(25 * time.Millisecond),
			RefreshInterval: iv,
		}, now.Add(25*time.Millisecond))
		id++
	})
	if allocs != 0 {
		t.Fatalf("frameScheduler steady-state allocated %.1f allocs/run, want 0", allocs)
	}
}

func TestFrameSchedulerBaselineAndGapTriggers(t *testing.T) {
	base := time.Unix(2000, 0)
	const iv = 10 * time.Millisecond
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }

	t.Run("relative baseline requires sustained 0.5T excess", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})

		// Seed baseline at 25ms.
		s.recordSubmit(1, 1, ms(0), ms(0), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(25)}, ms(25))
		// Gradual +3ms drift stays below 1.5T gap (13ms < 15ms) and below +0.5T excess.
		s.recordSubmit(2, 2, ms(10), ms(10), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: ms(38)}, ms(38))
		if s.backlogPending || s.highStreak != 0 {
			t.Fatalf("below-threshold drift triggered: pending=%v streak=%d", s.backlogPending, s.highStreak)
		}
		// Single +6ms excess (delay 31ms, gap 13ms < 15ms) must not trigger backlog alone.
		s.recordSubmit(3, 3, ms(20), ms(20), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: ms(51)}, ms(51))
		if s.backlogPending || s.highStreak != 1 {
			t.Fatalf("single high-latency frame triggered or missed streak: pending=%v streak=%d", s.backlogPending, s.highStreak)
		}
		// Back near baseline clears streak; negative and >1s samples are ignored.
		s.recordSubmit(4, 4, ms(30), ms(30), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 4, PresentedAt: ms(57)}, ms(57))
		if s.highStreak != 0 {
			t.Fatalf("highStreak = %d, want 0", s.highStreak)
		}
		s.recordSubmit(5, 5, ms(40), ms(40), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 5, PresentedAt: ms(39)}, ms(58))
		s.recordSubmit(6, 6, ms(50), ms(50), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 6, PresentedAt: ms(1200)}, ms(59))

		// Ramp back up with sub-1.5T spacing, then sustain two consecutive >=0.5T samples.
		s.recordSubmit(7, 7, ms(60), ms(60), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 7, PresentedAt: ms(88)}, ms(70))
		s.recordSubmit(8, 8, ms(70), ms(70), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 8, PresentedAt: ms(101)}, ms(80))
		if s.backlogPending || s.highStreak != 1 {
			t.Fatalf("first sustained high sample state: pending=%v streak=%d", s.backlogPending, s.highStreak)
		}
		s.recordSubmit(9, 9, ms(80), ms(80), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 9, PresentedAt: ms(111)}, ms(90))
		if !s.backlogPending {
			t.Fatal("two consecutive >=0.5T samples must trigger backlog")
		}
		if !s.shouldSkipFrame(ms(91), false) {
			t.Fatal("expected skip after sustained baseline excess")
		}
	})

	t.Run("presented gap triggers only for continuous submissions and ignores post-skip gap", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})

		s.recordSubmit(1, 1, ms(0), ms(0), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(25)}, ms(25))

		// Idle gap (target delta 30ms > 1.25T) must not trigger.
		s.recordSubmit(2, 2, ms(30), ms(30), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: ms(55)}, ms(55))
		if s.backlogPending {
			t.Fatal("idle gap triggered presentation gap detector")
		}

		// Continuous submission with presented spacing 15ms == 1.5T triggers.
		s.recordSubmit(3, 3, ms(40), ms(40), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: ms(70)}, ms(60))
		if !s.backlogPending {
			t.Fatal("continuous 1.5T presentation gap failed to trigger backlog")
		}
		if !s.shouldSkipFrame(ms(61), false) {
			t.Fatal("expected skip after presentation gap")
		}

		// Post-skip submission naturally produces a 2T gap and must NOT re-trigger.
		s.recordSubmit(4, 4, ms(50), ms(50), iv)
		s.onPresented(platform.PresentationFeedback{FrameID: 4, PresentedAt: ms(90)}, ms(75))
		if s.backlogPending {
			t.Fatal("post-skip frame gap falsely re-triggered backlog")
		}

		// Zero target falls back to enqueuedAt spacing (60ms - 50ms == 10ms <= 1.25T).
		s.recordSubmit(5, 5, time.Time{}, ms(60), 0)
		s.onPresented(platform.PresentationFeedback{FrameID: 5, PresentedAt: ms(105), RefreshInterval: iv}, ms(90))
		if !s.backlogPending {
			t.Fatal("enqueuedAt-based 1.5T gap failed to trigger backlog")
		}
	})
}

func TestFrameSchedulerCooldownConsecutiveCapAndGuards(t *testing.T) {
	base := time.Unix(3000, 0)
	const iv = 10 * time.Millisecond
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }

	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv})
	s.recordSubmit(1, 1, ms(0), ms(0), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(20)}, ms(10))

	// First frame and content-lost recovery are never skipped.
	s.backlogPending = true
	if s.shouldSkipFrame(ms(10), true) {
		t.Fatal("first frame must never be skipped")
	}
	s.noteContentLost()
	if s.shouldSkipFrame(ms(10), false) {
		t.Fatal("content-lost recovery frame must never be skipped")
	}
	s.notePresentedReceipt(1, false, true, ms(10))

	// Skip #1 enters cooldown (4T) and tracks the first post-skip submission.
	if !s.shouldSkipFrame(ms(20), false) {
		t.Fatal("expected skip #1")
	}
	s.recordSubmit(2, 2, ms(30), ms(30), iv) // pre-skip/canceled frame
	s.cancelSubmit(2)
	if !s.awaitingPostSkipSubmit || s.cooldownFrameID != 0 {
		t.Fatalf("cancelSubmit of post-skip frame failed to re-arm awaitingPostSkipSubmit: %+v", s)
	}
	s.recordSubmit(3, 3, ms(35), ms(35), iv)
	if s.cooldownFrameID != 3 {
		t.Fatalf("cooldownFrameID = %d, want 3", s.cooldownFrameID)
	}

	// Stale high-latency feedback for an earlier frame during cooldown cannot trigger skip #2.
	s.recordSubmit(4, 4, ms(40), ms(40), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 4, PresentedAt: ms(75)}, ms(45))
	s.backlogPending = true
	if s.shouldSkipFrame(ms(45), false) {
		t.Fatal("cooldown failed to suppress skip from stale feedback")
	}

	// Feedback for cooldownFrameID releases cooldown immediately.
	s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: ms(65)}, ms(46))
	s.backlogPending = true
	if !s.shouldSkipFrame(ms(47), false) {
		t.Fatal("expected skip #2 once post-skip frame feedback arrived")
	}

	// 4T cooldown timeout also releases cooldown even without post-skip feedback.
	s.backlogPending = true
	if s.shouldSkipFrame(ms(86), false) {
		t.Fatal("expected cooldown to remain active before 4T")
	}
	if s.shouldSkipFrame(ms(87), false) {
		t.Fatal("consecutive skip cap (2) failed to block skip #3")
	}

	// Healthy feedback clears consecutiveSkips so future recovery works.
	s.recordSubmit(5, 5, ms(90), ms(90), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 5, PresentedAt: ms(110)}, ms(95))
	if s.consecutiveSkips != 0 {
		t.Fatalf("consecutiveSkips = %d after healthy sample, want 0", s.consecutiveSkips)
	}
	s.backlogPending = true
	if !s.shouldSkipFrame(ms(100), false) {
		t.Fatal("expected skip to work again after healthy feedback cleared cap")
	}
}

func TestFrameSchedulerMissingTimeoutAndFallback(t *testing.T) {
	base := time.Unix(4000, 0)
	const iv = 10 * time.Millisecond
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }

	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv})
	s.recordSubmit(1, 1, ms(0), ms(0), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(25)}, ms(10))

	// Timeout of cooldown frame clears cooldown and increments missing streak once.
	s.backlogPending = true
	if !s.shouldSkipFrame(ms(10), false) {
		t.Fatal("expected initial skip")
	}
	s.recordSubmit(2, 2, ms(20), ms(20), iv)
	s.expireMissing(ms(60)) // 4T timeout for frame 2
	if s.missingStreak != 1 || s.fallbackActive || s.cooldownFrameID != 0 {
		t.Fatalf("after 1 timeout: missing=%d fallback=%v cooldownID=%d", s.missingStreak, s.fallbackActive, s.cooldownFrameID)
	}
	// Late Discarded for already timed-out frame must not double count.
	s.recordSubmit(3, 3, ms(60), ms(60), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 2, Discarded: true}, ms(61))
	// Frame 2 was compacted on timeout, so missingStreak stays 1.
	if s.missingStreak != 1 {
		t.Fatalf("late discard double-counted missingStreak: %d", s.missingStreak)
	}

	// Three more missing/discarded frames hit fallback threshold (4).
	s.onPresented(platform.PresentationFeedback{FrameID: 3, Discarded: true}, ms(62))
	s.recordSubmit(4, 4, ms(70), ms(70), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 4}, ms(72)) // zero PresentedAt (unknown)
	s.recordSubmit(5, 5, ms(80), ms(80), iv)
	s.expireMissing(ms(120))
	if !s.fallbackActive || s.hasLatency || s.smoothedLatency() != 0 {
		t.Fatalf("expected fallbackActive with zero latency: fallback=%v hasLat=%v lat=%v",
			s.fallbackActive, s.hasLatency, s.smoothedLatency())
	}
	s.backlogPending = true
	if s.shouldSkipFrame(ms(121), false) {
		t.Fatal("fallback mode must never skip frames")
	}

	// Valid feedback restores normal scheduling.
	s.recordSubmit(6, 6, ms(130), ms(130), iv)
	s.onPresented(platform.PresentationFeedback{FrameID: 6, PresentedAt: ms(155)}, ms(140))
	if s.fallbackActive || s.missingStreak != 0 || !s.hasLatency {
		t.Fatalf("valid feedback failed to exit fallback: fallback=%v missing=%d hasLat=%v",
			s.fallbackActive, s.missingStreak, s.hasLatency)
	}
}

func TestFrameSchedulerLinkResetAndLatencySmoothing(t *testing.T) {
	base := time.Unix(5000, 0)
	const iv120 = 8333333 * time.Nanosecond
	const iv60 = 16666667 * time.Nanosecond

	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv120})
	// Latency sample clamped at 5T.
	s.recordSubmit(1, 1, base, base, iv120)
	s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: base.Add(8 * iv120)}, base.Add(iv120))
	if got, want := s.smoothedLatency(), 5*iv120; got != want {
		t.Fatalf("clamped initial latency = %v, want %v", got, want)
	}

	// Jitter <= 5% does not reset baseline/latency.
	s.onDisplayInfo(platform.FrameInfo{Interval: iv120 + iv120/50})
	if !s.hasBaseline || !s.hasLatency {
		t.Fatal("small interval jitter unexpectedly reset link state")
	}

	// Switch to 60Hz (>5%) then back to 120Hz (>5%) resets link state and drops in-flight frames.
	s.recordSubmit(2, 2, base.Add(iv120), base.Add(iv120), iv120)
	s.onDisplayInfo(platform.FrameInfo{Interval: iv60})
	if s.hasBaseline || s.hasLatency || s.count != 0 {
		t.Fatalf("refresh switch failed to reset state: baseline=%v latency=%v count=%d", s.hasBaseline, s.hasLatency, s.count)
	}
	s.onDisplayInfo(platform.FrameInfo{Interval: iv120})
	s.onDisplayInfo(platform.FrameInfo{Interval: iv60})
	s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: base.Add(5 * iv120)}, base.Add(2*iv120))
	if s.hasBaseline || s.hasLatency {
		t.Fatal("stale frame feedback polluted new refresh-rate link")
	}
	if got := s.effectiveInterval(0, 0); got != iv60 {
		t.Fatalf("effectiveInterval(0,0) = %v, want %v", got, iv60)
	}

	// ResetPrediction resets state even with zero Interval.
	s.recordSubmit(3, 3, base, base, iv60)
	s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: base.Add(3 * iv60)}, base.Add(iv60))
	s.onDisplayInfo(platform.FrameInfo{ResetPrediction: true})
	if s.hasBaseline || s.hasLatency || s.interval != 0 {
		t.Fatalf("ResetPrediction failed to reset state: %+v", s)
	}

	// Verify GTK 4 smoothing (5*old + 3*new)/8 during 4T -> 3T drop keeps dt > 0 every frame.
	w := &windowRuntime{}
	w.frameSched.onDisplayInfo(platform.FrameInfo{Interval: iv120})
	w.frameSched.recordSubmit(10, 10, base, base, iv120)
	w.frameSched.onPresented(platform.PresentationFeedback{FrameID: 10, PresentedAt: base.Add(4 * iv120)}, base.Add(iv120))
	prev := w.nextFrameTime(base)
	for i := 1; i <= 8; i++ {
		target := base.Add(time.Duration(i) * iv120)
		w.display = platform.FrameInfo{Target: target, Interval: iv120}
		id := uint64(10 + i)
		w.frameSched.recordSubmit(id, id, target, target, iv120)
		w.frameSched.onPresented(platform.PresentationFeedback{FrameID: id, PresentedAt: target.Add(3 * iv120)}, target.Add(iv120))
		cur := w.nextFrameTime(target)
		dt := cur.Sub(prev)
		if dt <= 0 {
			t.Fatalf("step %d produced non-positive dt=%v during 4T->3T fall (prev=%v cur=%v)", i, dt, prev, cur)
		}
		w.frameTime = cur
		prev = cur
	}
	if lat := w.frameSched.smoothedLatency(); lat <= 3*iv120 || lat >= 3*iv120+iv120/2 {
		t.Fatalf("smoothed latency after 8 steps = %v, want smoothly approaching 3T (%v)", lat, 3*iv120)
	}

	// Monotonic wall clock helper clamps backward raw reads.
	t1 := base.Add(10 * time.Millisecond)
	t0 := base.Add(5 * time.Millisecond)
	if got := s.monotonicWallNow(t1); !got.Equal(t1) {
		t.Fatalf("monotonicWallNow(t1) = %v, want %v", got, t1)
	}
	if got := s.monotonicWallNow(t0); !got.Equal(t1) {
		t.Fatalf("monotonicWallNow(t0) went backwards to %v, want %v", got, t1)
	}

	// Default cooldown when interval is unknown.
	var zeroIV frameScheduler
	if got, want := zeroIV.effectiveCooldown(), frameSchedDefaultInterval*frameSchedCooldownIntervals; got != want {
		t.Fatalf("zero-interval cooldown = %v, want %v", got, want)
	}
}

func TestFrameSchedulerFrameBodySkipAndDiscreteFlush(t *testing.T) {
	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)
	pw := &countingFrameWindow{}
	pw.target = platform.SurfaceTarget{Binder: binder}

	count := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("btn").Width(100).Height(40).OnClick(func(*Cx) {
			count++
		})
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
	defer h.Close()

	h.do(func() {
		w := h.w
		w.plat = pw
		var err error
		w.surface, err = backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := w.surface.Configure(200, 120); err != nil {
			t.Fatal(err)
		}
		defer w.surface.Close()

		const iv = 10 * time.Millisecond
		start := *w.app.clock
		ph := (*platformHandler)(w)

		// First frame must never be skipped even when backlogPending is set.
		w.presented = nil
		w.needsFrame = true
		w.frameSched.backlogPending = true
		ph.Frame(platform.FrameInfo{Target: start.Add(iv), Interval: iv})
		if w.presented == nil {
			t.Fatal("first frame was skipped")
		}
		rendersAfterFirst := w.renders

		// Normal dirty frame hits skip: does not call produceFrame, preserves needsFrame, requests next frame.
		w.markDirty()
		w.frameSched.backlogPending = true
		reqsBefore := pw.frameRequests
		ph.Frame(platform.FrameInfo{Target: start.Add(2 * iv), Interval: iv})
		if w.renders != rendersAfterFirst {
			t.Fatalf("backlogged frame invoked produceFrame: renders %d -> %d", rendersAfterFirst, w.renders)
		}
		if !w.needsFrame {
			t.Fatal("skip cleared w.needsFrame")
		}
		if pw.frameRequests != reqsBefore+1 {
			t.Fatalf("skip requested %d frames, want %d", pw.frameRequests-reqsBefore, reqsBefore+1)
		}

		// Discrete input arriving while skipped still flushes logically without losing updates.
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: 20, Y: 20})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: 20, Y: 20})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: 20, Y: 20})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: 20, Y: 20})
		if count != 2 {
			t.Fatalf("discrete clicks lost during skip: count=%d, want 2", count)
		}

		// ContentLost overrides skip (and survives re-entrant noteContentLost).
		w.frameSched.backlogPending = true
		w.frameSched.cooldownUntil = time.Time{}
		w.frameSched.cooldownFrameID = 0
		w.markDirty()
		ph.Frame(platform.FrameInfo{Target: start.Add(3 * iv), Interval: iv, ContentLost: true})
		if w.renders <= rendersAfterFirst {
			t.Fatal("ContentLost frame was skipped")
		}

		// Tray panel Presented callbacks never touch the window scheduler.
		beforeLat := w.frameSched.smoothedLatency()
		w.trayPanel = &trayPanel{}
		ph.Presented(platform.PresentationFeedback{FrameID: 1, PresentedAt: start.Add(500 * time.Millisecond)})
		w.trayPanel = nil
		if w.frameSched.smoothedLatency() != beforeLat {
			t.Fatal("tray panel feedback polluted scheduler latency")
		}
	})
}

func TestFrameSchedulerAcquireStalledFallback(t *testing.T) {
	base := time.Unix(6000, 0)
	const iv = 10 * time.Millisecond
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }

	// Without a PresentationBinder, acquireStalled shares cooldown and skip cap without triggering missing-feedback fallback.
	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv})
	for i := range 10 {
		s.notePresentedReceipt(0, false, false, ms(i*10))
	}
	if s.fallbackActive || s.missingStreak != 0 || s.smoothedLatency() != 0 {
		t.Fatalf("fallback backend triggered feedback timeout: %+v", s)
	}

	s.notePresentedReceipt(0, true, false, ms(100))
	if !s.shouldSkipFrame(ms(101), false) {
		t.Fatal("acquireStalled did not trigger skip #1")
	}
	// During 4T cooldown, repeated acquireStalled receipts do not trigger skip #2.
	s.notePresentedReceipt(0, true, false, ms(110))
	if s.shouldSkipFrame(ms(120), false) {
		t.Fatal("cooldown failed to suppress acquireStalled skip #2")
	}
	// After cooldown, a second stalled receipt triggers skip #2, then cap blocks #3.
	s.notePresentedReceipt(0, true, false, ms(150))
	if !s.shouldSkipFrame(ms(151), false) {
		t.Fatal("expected acquireStalled skip #2 after cooldown")
	}
	s.notePresentedReceipt(0, true, false, ms(200))
	if s.shouldSkipFrame(ms(201), false) {
		t.Fatal("consecutive skip cap failed to block acquireStalled skip #3")
	}
	// Healthy receipt after cooldown clears consecutiveSkips.
	s.notePresentedReceipt(0, false, false, ms(250))
	if s.consecutiveSkips != 0 {
		t.Fatalf("consecutiveSkips = %d after healthy fallback receipt, want 0", s.consecutiveSkips)
	}

	// Verify windowRuntime.acquireStallThreshold enables only when Binder is nil and Interval > 0.
	w := &windowRuntime{plat: &fakeThreadedWindow{}, display: platform.FrameInfo{Interval: iv}}
	if got := w.acquireStallThreshold(); got != iv/2 {
		t.Fatalf("acquireStallThreshold without Binder = %v, want %v", got, iv/2)
	}
	w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: &spyPresentationBinder{}}}
	if got := w.acquireStallThreshold(); got != 0 {
		t.Fatalf("acquireStallThreshold with Binder = %v, want 0", got)
	}
}

func TestFrameDualClockDomainSeparation(t *testing.T) {
	t.Run("outside-frame Cx.Now advances with wall clock when latency is 30ms", func(t *testing.T) {
		var frameRead time.Time
		v := newView(func(cx *Cx) Element {
			frameRead = cx.Now()
			return Div().Size(80)
		})
		h := NewHeadless(v, HeadlessOptions{})
		defer h.Close()

		h.do(func() {
			w := h.w
			const iv = 10 * time.Millisecond
			now := time.Now()
			target := now.Add(10 * time.Millisecond)
			w.frameSched.onDisplayInfo(platform.FrameInfo{Interval: iv})
			w.frameSched.recordSubmit(1, 1, target, now, iv)
			// Seed 30ms smoothed presentation latency (~3T).
			w.frameSched.onPresented(platform.PresentationFeedback{
				FrameID:     1,
				PresentedAt: target.Add(30 * time.Millisecond),
			}, now)

			w.invalidate(v)
			(*platformHandler)(w).Frame(platform.FrameInfo{Target: target, Interval: iv})
			wantFrame := target.Add(30 * time.Millisecond)
			if !frameRead.Equal(wantFrame) {
				t.Fatalf("in-frame Cx.Now = %v, want Target+latency %v", frameRead, wantFrame)
			}

			wall1 := (&Cx{w: w, view: v}).Now()
			if !wall1.Before(wantFrame.Add(-15 * time.Millisecond)) {
				t.Fatalf("outside-frame Cx.Now frozen at future presentation clock: wall=%v frame=%v", wall1, wantFrame)
			}
			time.Sleep(5 * time.Millisecond)
			wall2 := (&Cx{w: w, view: v}).Now()
			if !wall2.After(wall1) {
				t.Fatalf("outside-frame Cx.Now did not advance with wall clock: wall1=%v wall2=%v", wall1, wall2)
			}
		})
	})

	t.Run("Animated Delay and OnSettled use wall clock while sampling uses presentation clock", func(t *testing.T) {
		var anim Animated[float32]
		var sampled float32
		v := newView(func(cx *Cx) Element {
			sampled = anim.Value(cx)
			return Div().Size(80)
		})
		h := NewHeadless(v, HeadlessOptions{})
		defer h.Close()
		setTestMotionMode(h, platform.MotionFull)

		h.do(func() {
			w := h.w
			w.app.instantHeadless = false
			wallStart := time.Now()
			// Simulate frame fixed 30ms ahead of wall clock.
			w.frameTime = wallStart.Add(30 * time.Millisecond)
			w.frameFixed = true
			cx := &Cx{w: w, view: v}
			anim.AnimateTo(cx, 100, Timing{Duration: 200 * time.Millisecond, Delay: 50 * time.Millisecond, Easing: Linear})
			w.frameFixed = false

			if diff := anim.ch.start.Sub(wallStart.Add(50 * time.Millisecond)); diff < -10*time.Millisecond || diff > 10*time.Millisecond {
				t.Fatalf("Animated Delay start skewed from wall clock by %v (expected ~0ms, not +30ms)", diff)
			}
			if diff := anim.ch.end.Sub(wallStart.Add(250 * time.Millisecond)); diff < -10*time.Millisecond || diff > 10*time.Millisecond {
				t.Fatalf("Animated end skewed from wall clock by %v (expected ~0ms, not +30ms)", diff)
			}

			// Keyframes also anchors start/end on wall clock.
			wallK := time.Now()
			w.frameTime = wallK.Add(30 * time.Millisecond)
			w.frameFixed = true
			anim.Keyframes(cx, Timing{Duration: 120 * time.Millisecond}, 0, 50, 100)
			w.frameFixed = false
			if diff := anim.ch.end.Sub(wallK.Add(120 * time.Millisecond)); diff < -10*time.Millisecond || diff > 10*time.Millisecond {
				t.Fatalf("Keyframes end skewed from wall clock by %v", diff)
			}

			// Sampling with presentation clock at wallK+30ms reports non-zero visual progress.
			w.frameTime = wallK.Add(30 * time.Millisecond)
			w.frameFixed = true
			sampled = anim.Value(cx)
			w.frameFixed = false
			if sampled <= 0 {
				t.Fatalf("presentation-clock sampling at +30ms = %v, want > 0", sampled)
			}
		})
	})

	t.Run("scrollbar auto-hide deadline uses wall clock (800ms) instead of 800ms+3T", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("scroll").Column().Width(100).Height(100).Shrink(0).OverflowYScroll().Child(Div().Width(100).Height(400).Shrink(0))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100})
		defer h.Close()

		var deadline time.Time
		var wallBefore, wallAfter time.Time
		h.do(func() {
			w := h.w
			w.app.scrollbarPolicyKnown = true
			w.app.scrollbarPreference = platform.ScrollbarAutoHide
			wallBefore = time.Now()
			target := wallBefore.Add(30 * time.Millisecond)
			w.frameSched.onDisplayInfo(platform.FrameInfo{Interval: 10 * time.Millisecond})
			w.invalidate(v)
			(*platformHandler)(w).Frame(platform.FrameInfo{Target: target, Interval: 10 * time.Millisecond})
			wallAfter = time.Now()
			if w.presented == nil || w.presented.scrollbars == nil {
				t.Fatalf("expected auto-hide scrollbar state on presented frame (presented=%v errors=%v)", w.presented != nil, h.Errors())
			}
			deadline = w.presented.scrollbars.axes["scroll"].vertical.deadline
		})
		minWant := wallBefore.Add(scrollbarIdle)
		maxWant := wallAfter.Add(scrollbarIdle)
		if deadline.Before(minWant) || deadline.After(maxWant) {
			t.Fatalf("scrollbar deadline = %v, want within [%v, %v] (offset %v from wallBefore)",
				deadline, minWant, maxWant, deadline.Sub(wallBefore))
		}
	})
}
