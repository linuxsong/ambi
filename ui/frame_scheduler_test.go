package ui

import (
	"math"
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
	for i := uint32(1); i <= frameSchedRingCap; i++ {
		at := base.Add(time.Duration(i) * time.Millisecond)
		s.recordSubmit(i, uint64(i), at, at, iv, false)
	}
	if s.count != frameSchedRingCap || s.ringEvictions != 0 {
		t.Fatalf("at cap: count=%d evictions=%d, want count=%d evictions=0", s.count, s.ringEvictions, frameSchedRingCap)
	}

	// Submitting cap+1 wraps and evicts the oldest entry (submitSeq 1).
	at := base.Add((frameSchedRingCap + 1) * time.Millisecond)
	s.recordSubmit(frameSchedRingCap+1, frameSchedRingCap+1, at, at, iv, false)
	if s.count != frameSchedRingCap || s.ringEvictions != 1 {
		t.Fatalf("at cap+1: count=%d evictions=%d, want count=%d evictions=1", s.count, s.ringEvictions, frameSchedRingCap)
	}
	if got := s.findIndex(1); got != -1 {
		t.Fatalf("evicted submitSeq 1 remained in ring at index %d", got)
	}
	for i := uint32(2); i <= frameSchedRingCap+1; i++ {
		if got := s.findIndex(i); got < 0 {
			t.Fatalf("submitSeq %d missing after wraparound", i)
		}
	}

	// Zero submitSeq and unknown ID lookups are no-ops.
	s.recordSubmit(0, 99, at, at, iv, false)
	s.cancelSubmit(0)
	s.cancelSubmit(999)
	s.onPresented(platform.PresentationFeedback{FrameID: 0}, at)
	s.onPresented(platform.PresentationFeedback{FrameID: 999}, at)
	s.onPresented(platform.PresentationFeedback{FrameID: math.MaxUint32 + 1}, at)
	if s.count != frameSchedRingCap {
		t.Fatalf("count changed after ignored operations: %d", s.count)
	}

	// Verify steady-state submit + receipt + feedback incurs zero heap allocations.
	var allocSched frameScheduler
	allocSched.onDisplayInfo(platform.FrameInfo{Interval: iv})
	seq := uint32(1)
	allocs := testing.AllocsPerRun(100, func() {
		now := base.Add(time.Duration(seq) * time.Millisecond)
		allocSched.recordSubmit(seq, uint64(seq), now, now, iv, false)
		allocSched.notePresentedReceipt(seq, false, true, now.Add(time.Millisecond))
		allocSched.onPresented(platform.PresentationFeedback{
			FrameID:         uint64(seq),
			PresentedAt:     now.Add(25 * time.Millisecond),
			RefreshInterval: iv,
		}, now.Add(25*time.Millisecond))
		seq++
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
		s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(25)}, ms(25))
		// Gradual +3ms drift stays below 1.5T gap (13ms < 15ms) and below +0.5T excess.
		s.recordSubmit(2, 2, ms(10), ms(10), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: ms(38)}, ms(38))
		if s.backlogPending || s.highStreak != 0 {
			t.Fatalf("below-threshold drift triggered: pending=%v streak=%d", s.backlogPending, s.highStreak)
		}
		// Single +6ms excess (delay 31ms, gap 13ms < 15ms) must not trigger backlog alone.
		s.recordSubmit(3, 3, ms(20), ms(20), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: ms(51)}, ms(51))
		if s.backlogPending || s.highStreak != 1 {
			t.Fatalf("single high-latency frame triggered or missed streak: pending=%v streak=%d", s.backlogPending, s.highStreak)
		}
		// Back near baseline clears streak; negative and >1s samples are ignored.
		s.recordSubmit(4, 4, ms(30), ms(30), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 4, PresentedAt: ms(57)}, ms(57))
		if s.highStreak != 0 {
			t.Fatalf("highStreak = %d, want 0", s.highStreak)
		}
		s.recordSubmit(5, 5, ms(40), ms(40), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 5, PresentedAt: ms(39)}, ms(58))
		s.recordSubmit(6, 6, ms(50), ms(50), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 6, PresentedAt: ms(1200)}, ms(59))

		// Ramp back up with sub-1.5T spacing, then sustain two consecutive >=0.5T samples.
		s.recordSubmit(7, 7, ms(60), ms(60), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 7, PresentedAt: ms(88)}, ms(70))
		s.recordSubmit(8, 8, ms(70), ms(70), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 8, PresentedAt: ms(101)}, ms(80))
		if s.backlogPending || s.highStreak != 1 {
			t.Fatalf("first sustained high sample state: pending=%v streak=%d", s.backlogPending, s.highStreak)
		}
		s.recordSubmit(9, 9, ms(80), ms(80), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 9, PresentedAt: ms(111)}, ms(90))
		if !s.backlogPending {
			t.Fatal("two consecutive >=0.5T samples must trigger backlog")
		}
		if !s.shouldSkipFrame(ms(91), false) {
			t.Fatal("expected skip after sustained baseline excess")
		}
	})

	t.Run("presented gap triggers only for continuous non-resize submissions and ignores post-skip gap", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})

		s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(25)}, ms(25))

		// Idle gap (target delta 30ms > 1.25T) must not trigger.
		s.recordSubmit(2, 2, ms(30), ms(30), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: ms(55)}, ms(55))
		if s.backlogPending {
			t.Fatal("idle gap triggered presentation gap detector")
		}

		// SyncResize frame gap (2T) is exempt from gap detection.
		s.recordSubmit(3, 3, ms(40), ms(40), iv, true)
		s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: ms(75)}, ms(60))
		if s.backlogPending {
			t.Fatal("syncResize frame triggered presentation gap detector")
		}

		// Continuous submission with presented spacing 15ms == 1.5T triggers.
		s.recordSubmit(4, 4, ms(50), ms(50), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 4, PresentedAt: ms(90)}, ms(70))
		if !s.backlogPending {
			t.Fatal("continuous 1.5T presentation gap failed to trigger backlog")
		}
		if !s.shouldSkipFrame(ms(71), false) {
			t.Fatal("expected skip after presentation gap")
		}

		// Post-skip submission naturally produces a 2T gap and must NOT re-trigger.
		s.recordSubmit(5, 5, ms(60), ms(60), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 5, PresentedAt: ms(110)}, ms(85))
		if s.backlogPending {
			t.Fatal("post-skip frame gap falsely re-triggered backlog")
		}

		// Zero target falls back to enqueuedAt spacing (70ms - 60ms == 10ms <= 1.25T).
		s.recordSubmit(6, 6, time.Time{}, ms(70), 0, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 6, PresentedAt: ms(125), RefreshInterval: iv}, ms(95))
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
	s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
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
	// Pre-cutoff receipt (seq 1 <= cutoff 1) must not clear contentLostPending.
	s.notePresentedReceipt(1, false, true, ms(10))
	if !s.contentLostPending {
		t.Fatal("stale receipt cleared contentLostPending")
	}
	// Post-cutoff receipt (seq 2 > cutoff 1) clears contentLostPending.
	s.recordSubmit(2, 1, ms(10), ms(10), iv, false)
	s.notePresentedReceipt(2, false, true, ms(12))
	if s.contentLostPending {
		t.Fatal("post-cutoff receipt failed to clear contentLostPending")
	}
	s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: ms(30)}, ms(15))

	// Skip #1 enters cooldown (4T) with skipCutoffSeq == lastSubmitSeq (2).
	if !s.shouldSkipFrame(ms(20), false) {
		t.Fatal("expected skip #1")
	}
	if s.skipCutoffSeq != 2 {
		t.Fatalf("skipCutoffSeq = %d, want 2", s.skipCutoffSeq)
	}

	// Canceled post-skip frame does not release cooldown.
	s.recordSubmit(3, 3, ms(30), ms(30), iv, false)
	s.cancelSubmit(3)
	s.recordSubmit(4, 4, ms(35), ms(35), iv, false)

	// Pre-skip feedback (<= cutoff 2) cannot release cooldown or re-trigger skip.
	s.backlogPending = true
	if s.shouldSkipFrame(ms(45), false) {
		t.Fatal("cooldown failed to suppress skip before post-skip feedback")
	}

	// First post-skip feedback (seq 4 > cutoff 2) releases cooldown immediately.
	s.onPresented(platform.PresentationFeedback{FrameID: 4, PresentedAt: ms(65)}, ms(46))
	s.backlogPending = true
	if !s.shouldSkipFrame(ms(47), false) {
		t.Fatal("expected skip #2 once post-skip frame feedback arrived")
	}

	// 4T cooldown timeout also releases cooldown, then consecutive skip cap (2) blocks skip #3.
	s.backlogPending = true
	if s.shouldSkipFrame(ms(86), false) {
		t.Fatal("expected cooldown to remain active before 4T")
	}
	if s.shouldSkipFrame(ms(87), false) {
		t.Fatal("consecutive skip cap (2) failed to block skip #3")
	}

	// Healthy feedback clears consecutiveSkips so future recovery works.
	s.recordSubmit(5, 5, ms(90), ms(90), iv, false)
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

	t.Run("orphan without receipt is reclaimed without missingStreak penalty", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})
		s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
		s.expireMissingExcept(ms(2500), 0)
		if s.count != 0 || s.missingStreak != 0 || s.fallbackActive {
			t.Fatalf("orphan reclamation state: count=%d missing=%d fallback=%v", s.count, s.missingStreak, s.fallbackActive)
		}
	})

	t.Run("four missing timeouts then healthy fifth frame avoids fallback and preserves lastPresentedSeq", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})
		s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
		s.notePresentedReceipt(1, false, true, ms(2))
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(20)}, ms(10))

		// Submit 4 frames whose receipts arrived at t=10..13ms, plus a 5th frame arriving healthy at timeout boundary.
		for seq := uint32(2); seq <= 5; seq++ {
			at := ms(int(seq) * 5)
			s.recordSubmit(seq, uint64(seq), at, at, iv, false)
			s.notePresentedReceipt(seq, false, true, at.Add(time.Millisecond))
		}
		// Feedback timeout is max(8*10ms, 120ms) = 120ms from presentedAt.
		s.recordSubmit(6, 6, ms(100), ms(100), iv, false)
		s.notePresentedReceipt(6, false, true, ms(101))
		// At ms(200), frames 2..5 have all timed out (>=120ms since presentedAt).
		s.onPresented(platform.PresentationFeedback{FrameID: 6, PresentedAt: ms(120)}, ms(200))
		if s.fallbackActive || s.missingStreak != 0 {
			t.Fatalf("healthy 5th frame after 4 timeouts entered fallback: fallback=%v missing=%d", s.fallbackActive, s.missingStreak)
		}
		if s.lastPresentedSeq != 6 {
			t.Fatalf("lastPresentedSeq = %d, want 6", s.lastPresentedSeq)
		}

		// Also verify keepSeq exempts the arriving frame itself even past its own deadline.
		s.recordSubmit(7, 7, ms(200), ms(200), iv, false)
		s.notePresentedReceipt(7, false, true, ms(201))
		s.onPresented(platform.PresentationFeedback{FrameID: 7, PresentedAt: ms(220)}, ms(400))
		if s.fallbackActive || s.missingStreak != 0 || s.lastPresentedSeq != 7 {
			t.Fatalf("arriving frame past deadline was evicted by expireMissingExcept: fallback=%v missing=%d last=%d",
				s.fallbackActive, s.missingStreak, s.lastPresentedSeq)
		}
	})

	t.Run("timeout and discard hit fallback then valid feedback recovers", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})
		s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
		s.notePresentedReceipt(1, false, true, ms(2))
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(25)}, ms(10))

		// Frame 2 receipt at ms(20) times out at ms(140) (120ms min timeout).
		s.recordSubmit(2, 2, ms(20), ms(20), iv, false)
		s.notePresentedReceipt(2, false, true, ms(20))
		s.expireMissingExcept(ms(139), 0)
		if s.missingStreak != 0 {
			t.Fatalf("expired before 120ms timeout: missing=%d", s.missingStreak)
		}
		s.expireMissingExcept(ms(140), 0)
		if s.missingStreak != 1 || s.fallbackActive {
			t.Fatalf("after 1 timeout: missing=%d fallback=%v", s.missingStreak, s.fallbackActive)
		}
		// Late Discarded for already timed-out frame must not double count.
		s.onPresented(platform.PresentationFeedback{FrameID: 2, Discarded: true}, ms(141))
		if s.missingStreak != 1 {
			t.Fatalf("late discard double-counted missingStreak: %d", s.missingStreak)
		}

		// Three more missing/discarded frames hit fallback threshold (4).
		s.recordSubmit(3, 3, ms(145), ms(145), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 3, Discarded: true}, ms(146))
		s.recordSubmit(4, 4, ms(150), ms(150), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 4}, ms(152)) // zero PresentedAt
		s.recordSubmit(5, 5, ms(160), ms(160), iv, false)
		s.notePresentedReceipt(5, false, true, ms(160))
		s.expireMissingExcept(ms(280), 0)
		if !s.fallbackActive || s.hasLatency || s.smoothedLatency() != 0 {
			t.Fatalf("expected fallbackActive with zero latency: fallback=%v hasLat=%v lat=%v",
				s.fallbackActive, s.hasLatency, s.smoothedLatency())
		}
		s.backlogPending = true
		if s.shouldSkipFrame(ms(281), false) {
			t.Fatal("fallback mode must never skip frames")
		}

		// Valid feedback restores normal scheduling.
		s.recordSubmit(6, 6, ms(290), ms(290), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: 6, PresentedAt: ms(315)}, ms(300))
		if s.fallbackActive || s.missingStreak != 0 || !s.hasLatency {
			t.Fatalf("valid feedback failed to exit fallback: fallback=%v missing=%d hasLat=%v",
				s.fallbackActive, s.missingStreak, s.hasLatency)
		}
	})
}

func TestFrameSchedulerOutOfOrderAndSeqWraparound(t *testing.T) {
	base := time.Unix(4500, 0)
	const iv = 10 * time.Millisecond
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }

	t.Run("out-of-order late feedback does not pollute latency, highStreak, or consecutiveSkips", func(t *testing.T) {
		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})
		s.recordSubmit(1, 1, ms(0), ms(0), iv, false)
		s.recordSubmit(2, 2, ms(10), ms(10), iv, false)

		// Frame 2 presents healthy first.
		s.onPresented(platform.PresentationFeedback{FrameID: 2, PresentedAt: ms(30)}, ms(25))
		latAfter2 := s.smoothedLatency()
		s.highStreak = 0
		s.consecutiveSkips = 1

		// Stale frame 1 arrives late with huge latency (40ms excess) and missing/fallback cleared only.
		s.missingStreak = 2
		s.fallbackActive = true
		s.onPresented(platform.PresentationFeedback{FrameID: 1, PresentedAt: ms(80)}, ms(26))
		if s.missingStreak != 0 || s.fallbackActive {
			t.Fatalf("late valid feedback failed to clear missing/fallback: missing=%d fallback=%v", s.missingStreak, s.fallbackActive)
		}
		if s.smoothedLatency() != latAfter2 || s.highStreak != 0 || s.consecutiveSkips != 1 || s.backlogPending {
			t.Fatalf("out-of-order frame polluted scheduler: lat=%v(want %v) highStreak=%d skips=%d pending=%v",
				s.smoothedLatency(), latAfter2, s.highStreak, s.consecutiveSkips, s.backlogPending)
		}
	})

	t.Run("uint32 submitSeq wraps across MaxUint32 to 1 skipping zero", func(t *testing.T) {
		saved := nextPresentationSubmitSeq.Load()
		defer nextPresentationSubmitSeq.Store(saved)

		nextPresentationSubmitSeq.Store(math.MaxUint32 - 1)
		s1 := nextNonZeroSubmitSeq()
		s2 := nextNonZeroSubmitSeq()
		s3 := nextNonZeroSubmitSeq()
		if s1 != math.MaxUint32 || s2 != 1 || s3 != 2 {
			t.Fatalf("wrap sequence = [%d %d %d], want [%d 1 2]", s1, s2, s3, uint32(math.MaxUint32))
		}
		if !seqAfter(s2, s1) || seqAfter(s1, s2) || seqAfter(0, s1) || seqAfter(s1, 0) {
			t.Fatalf("seqAfter wrap checks failed for s1=%d s2=%d", s1, s2)
		}

		var s frameScheduler
		s.onDisplayInfo(platform.FrameInfo{Interval: iv})
		s.recordSubmit(s1, 1, ms(0), ms(0), iv, false)
		s.onPresented(platform.PresentationFeedback{FrameID: uint64(s1), PresentedAt: ms(20)}, ms(10))

		// ContentLost at MaxUint32 is not cleared by MaxUint32, and IS cleared by 1.
		s.noteContentLost()
		s.notePresentedReceipt(s1, false, true, ms(11))
		if !s.contentLostPending {
			t.Fatal("pre-wrap receipt cleared contentLostPending")
		}
		s.recordSubmit(s2, 1, ms(10), ms(10), iv, false)
		s.notePresentedReceipt(s2, false, true, ms(12))
		if s.contentLostPending {
			t.Fatal("post-wrap receipt failed to clear contentLostPending")
		}

		// Cooldown cutoff at MaxUint32 treats 1 as strictly newer.
		s.backlogPending = true
		s.lastSubmitSeq = s1
		if !s.shouldSkipFrame(ms(15), false) {
			t.Fatal("expected skip across wrap boundary")
		}
		if !s.isPreSkipSeq(s1) || s.isPreSkipSeq(s2) {
			t.Fatalf("isPreSkipSeq wrap check failed: cutoff=%d", s.skipCutoffSeq)
		}
		s.onPresented(platform.PresentationFeedback{FrameID: uint64(s2), PresentedAt: ms(35)}, ms(20))
		if !s.cooldownUntil.IsZero() {
			t.Fatalf("post-wrap feedback failed to release cooldown: %v", s.cooldownUntil)
		}
	})
}

func TestFrameSchedulerLinkResetAndLatencySmoothing(t *testing.T) {
	base := time.Unix(5000, 0)
	const iv120 = 8333333 * time.Nanosecond
	const iv60 = 16666667 * time.Nanosecond

	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv120})
	// Latency sample clamped at 5T.
	s.recordSubmit(1, 1, base, base, iv120, false)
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
	s.recordSubmit(2, 2, base.Add(iv120), base.Add(iv120), iv120, false)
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

	// ResetPrediction resets state even when refresh interval stays identical.
	s.recordSubmit(3, 3, base, base, iv60, false)
	s.onPresented(platform.PresentationFeedback{FrameID: 3, PresentedAt: base.Add(3 * iv60)}, base.Add(iv60))
	s.onDisplayInfo(platform.FrameInfo{ResetPrediction: true, Interval: iv60})
	if s.hasBaseline || s.hasLatency || s.interval != iv60 {
		t.Fatalf("same-refresh ResetPrediction failed to reset baseline/latency: %+v", s)
	}

	// Verify GTK 4 smoothing (5*old + 3*new)/8 during 4T -> 3T drop keeps dt > 0 every frame.
	w := &windowRuntime{}
	w.frameSched.onDisplayInfo(platform.FrameInfo{Interval: iv120})
	w.frameSched.recordSubmit(10, 10, base, base, iv120, false)
	w.frameSched.onPresented(platform.PresentationFeedback{FrameID: 10, PresentedAt: base.Add(4 * iv120)}, base.Add(iv120))
	prev := w.nextFrameTime(base)
	for i := uint32(1); i <= 8; i++ {
		target := base.Add(time.Duration(i) * iv120)
		w.display = platform.FrameInfo{Target: target, Interval: iv120}
		id := 10 + i
		w.frameSched.recordSubmit(id, uint64(id), target, target, iv120, false)
		w.frameSched.onPresented(platform.PresentationFeedback{FrameID: uint64(id), PresentedAt: target.Add(3 * iv120)}, target.Add(iv120))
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

func TestFrameSchedulerFrameBodySkipDiscreteFlushAndContentLost(t *testing.T) {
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 20})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: 20, Y: 20})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 20, Y: 20})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: 20, Y: 20})
		if count != 2 {
			t.Fatalf("discrete clicks lost during skip: count=%d, want 2", count)
		}

		// Same-gen ContentLost resubmission must not be cleared by an older receipt.
		oldSeq := w.frameSched.lastSubmitSeq
		if oldSeq == 0 {
			t.Fatal("expected non-zero lastSubmitSeq after first frame")
		}
		w.frameSched.noteContentLost()
		w.applyRenderReceipt(renderReceipt{
			window:     w,
			generation: w.presented.gen,
			submitSeq:  oldSeq,
			outcome:    renderPresented,
		}, false)
		if !w.frameSched.contentLostPending {
			t.Fatal("old receipt for same gen cleared contentLostPending")
		}
		w.frameSched.backlogPending = true
		w.frameSched.cooldownUntil = time.Time{}
		w.frameSched.skipCutoffSeq = 0
		w.markDirty()
		ph.Frame(platform.FrameInfo{Target: start.Add(3 * iv), Interval: iv, ContentLost: true})
		if w.renders <= rendersAfterFirst {
			t.Fatal("ContentLost frame was skipped")
		}
		if w.frameSched.contentLostPending {
			t.Fatal("new ContentLost frame submission receipt did not clear contentLostPending")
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

func TestFrameSchedulerAcquireStalledFallbackAndContentLostNoBinder(t *testing.T) {
	base := time.Unix(6000, 0)
	const iv = 10 * time.Millisecond
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }

	// Without a PresentationBinder, acquireStalled shares cooldown and skip cap without triggering missing-feedback fallback.
	var s frameScheduler
	s.onDisplayInfo(platform.FrameInfo{Interval: iv})
	for i := range 10 {
		s.notePresentedReceipt(uint32(i+1), false, false, ms(i*10))
	}
	if s.fallbackActive || s.missingStreak != 0 || s.smoothedLatency() != 0 {
		t.Fatalf("fallback backend triggered feedback timeout: %+v", s)
	}

	// Same-gen ContentLost without Binder tracks lastSubmitSeq via noteSubmitSeq.
	s.noteSubmitSeq(10)
	s.noteContentLost()
	s.notePresentedReceipt(10, false, false, ms(95))
	if !s.contentLostPending {
		t.Fatal("no-binder old receipt cleared contentLostPending")
	}
	s.noteSubmitSeq(11)
	s.notePresentedReceipt(11, false, false, ms(98))
	if s.contentLostPending {
		t.Fatal("no-binder new receipt failed to clear contentLostPending")
	}

	s.notePresentedReceipt(12, true, false, ms(100))
	if !s.shouldSkipFrame(ms(101), false) {
		t.Fatal("acquireStalled did not trigger skip #1")
	}
	// During 4T cooldown, repeated acquireStalled receipts do not trigger skip #2.
	s.notePresentedReceipt(13, true, false, ms(110))
	if s.shouldSkipFrame(ms(120), false) {
		t.Fatal("cooldown failed to suppress acquireStalled skip #2")
	}
	// After cooldown, a second stalled receipt triggers skip #2, then cap blocks #3.
	s.notePresentedReceipt(14, true, false, ms(150))
	if !s.shouldSkipFrame(ms(151), false) {
		t.Fatal("expected acquireStalled skip #2 after cooldown")
	}
	s.notePresentedReceipt(15, true, false, ms(200))
	if s.shouldSkipFrame(ms(201), false) {
		t.Fatal("consecutive skip cap failed to block acquireStalled skip #3")
	}
	// Healthy receipt after cooldown clears consecutiveSkips.
	s.notePresentedReceipt(16, false, false, ms(250))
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
			w.frameSched.recordSubmit(1, 1, target, now, iv, false)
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

	t.Run("Animated full loop uses presentation sampling, wall wakes, no after(0) storm, and snaps on settled", func(t *testing.T) {
		var anim Animated[float32]
		var settledVal float32
		var settledAnimating bool
		settledCh := make(chan struct{}, 1)
		v := newView(func(cx *Cx) Element {
			_ = anim.Value(cx)
			return Div().Size(80)
		})
		h := NewHeadless(v, HeadlessOptions{})
		defer h.Close()
		setTestMotionMode(h, platform.MotionFull)

		h.do(func() {
			w := h.w
			w.app.instantHeadless = false
			wallStart := time.Now()
			// Simulate presentation clock fixed 30ms ahead of wall clock.
			w.frameTime = wallStart.Add(30 * time.Millisecond)
			w.frameSched.frameWallTime = wallStart
			w.frameFixed = true
			cx := &Cx{w: w, view: v, valuePhase: valueRender}
			anim.AnimateTo(cx, 100, Timing{Duration: 150 * time.Millisecond, Delay: 50 * time.Millisecond, Easing: Linear})
			// Immediately sampling in the same frame starts at 0 and schedules wake on wall clock (~50ms, not 80ms).
			startVal := anim.Value(cx)
			wakeWall := anim.wakeAt
			w.frameFixed = false
			w.frameSched.frameWallTime = time.Time{}

			if startVal != 0 {
				t.Fatalf("initial in-frame Value = %v, want 0", startVal)
			}
			if diff := wakeWall.Sub(wallStart.Add(50 * time.Millisecond)); diff < -10*time.Millisecond || diff > 10*time.Millisecond {
				t.Fatalf("Animated wakeAt skewed from wall clock by %v (want ~50ms)", diff)
			}
			if diff := anim.settleAt.Sub(wallStart.Add(200 * time.Millisecond)); diff < -10*time.Millisecond || diff > 10*time.Millisecond {
				t.Fatalf("Animated settleAt skewed from wall clock by %v (want ~200ms)", diff)
			}

			// Outside-frame read must not step backwards into Delay or trigger a zero-delay wake storm.
			if got := anim.Value(cx); got != 0 {
				t.Fatalf("outside-frame Value during delay = %v, want 0", got)
			}
			if !anim.wakeAt.After(wallStart.Add(40 * time.Millisecond)) {
				t.Fatalf("outside-frame read collapsed wakeAt to %v (wallStart=%v)", anim.wakeAt, wallStart)
			}

			// Simulate latency dropping to 0 before OnSettled runs: callback must still observe Target and !Animating.
			anim.OnSettled(func(scx *Cx) {
				settledVal = anim.Value(scx)
				settledAnimating = anim.Animating(scx)
				settledCh <- struct{}{}
			})
			w.frameTime = wallStart
			w.frameFixed = false
			anim.settled()
		})
		select {
		case <-settledCh:
		default:
			t.Fatal("OnSettled did not invoke callback")
		}
		if settledVal != 100 || settledAnimating {
			t.Fatalf("inside OnSettled: value=%v animating=%v, want 100/false", settledVal, settledAnimating)
		}

		// Also verify Keyframes anchors settleAt on wall clock and samples progress on presentation clock.
		h.do(func() {
			w := h.w
			wallK := time.Now()
			w.frameTime = wallK.Add(30 * time.Millisecond)
			w.frameSched.frameWallTime = wallK
			w.frameFixed = true
			cx := &Cx{w: w, view: v, valuePhase: valueRender}
			anim.Keyframes(cx, Timing{Duration: 120 * time.Millisecond}, 0, 50, 100)
			if diff := anim.settleAt.Sub(wallK.Add(120 * time.Millisecond)); diff < -10*time.Millisecond || diff > 10*time.Millisecond {
				t.Fatalf("Keyframes settleAt skewed from wall clock by %v", diff)
			}
			// Advance presentation clock by +30ms (still inside frame): non-zero progress.
			w.frameTime = wallK.Add(60 * time.Millisecond)
			got := anim.Value(cx)
			w.frameFixed = false
			w.frameSched.frameWallTime = time.Time{}
			if got <= 0 {
				t.Fatalf("Keyframes presentation-clock sample = %v, want > 0", got)
			}
		})
	})

	t.Run("Style.Delay wakes on wall clock and scrollbar fade avoids first-frame jump", func(t *testing.T) {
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

			// Verify builder.noteDelayWake converts presentation-domain wake into wall-clock delayWakeAt.
			var wf frame
			b := &builder{w: w, f: &wf, now: wallBefore.Add(30 * time.Millisecond)}
			w.frameSched.frameWallTime = wallBefore
			w.frameFixed = true
			b.noteDelayWake(wallBefore.Add(110 * time.Millisecond))
			w.frameFixed = false
			w.frameSched.frameWallTime = time.Time{}
			wantWake := wallBefore.Add(80 * time.Millisecond)
			if !wf.delayWakeAt.Equal(wantWake) {
				t.Fatalf("delayWakeAt = %v, want wall-clock %v", wf.delayWakeAt, wantWake)
			}

			// Verify scrollbar fade start at wallNow == deadline with presentation clock +30ms starts at opacity 1 (no jump).
			sf := frame{scrollbars: &scrollbarFrame{}}
			sb := &builder{w: w, f: &sf, th: w.app.theme, now: deadline.Add(30 * time.Millisecond), motionMode: platform.MotionFull}
			prevAxis := w.presented.scrollbars.axes["scroll"].vertical
			faded := sb.sampleScrollbar(prevAxis, false, false, true, deadline)
			if faded.opacity < 0.99 {
				t.Fatalf("scrollbar fade first frame jumped to opacity=%v, want >= 0.99", faded.opacity)
			}
		})
		minWant := wallBefore.Add(scrollbarIdle)
		maxWant := wallAfter.Add(scrollbarIdle)
		if deadline.Before(minWant) || deadline.After(maxWant) {
			t.Fatalf("scrollbar deadline = %v, want within [%v, %v] (offset %v from wallBefore)",
				deadline, minWant, maxWant, deadline.Sub(wallBefore))
		}
	})
}
