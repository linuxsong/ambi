package ui

import (
	"math"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	frameSchedRingCap            = 16
	frameSchedBacklogConfirmNeed = 2
	frameSchedMaxConsecutiveSkip = 2
	frameSchedCooldownIntervals  = 4
	frameSchedFeedbackTimeoutMul = 8
	frameSchedMinFeedbackTimeout = 120 * time.Millisecond
	frameSchedOrphanTimeout      = 2 * time.Second
	frameSchedMissingFallback    = 4
	frameSchedMaxLatencyMul      = 5
	frameSchedSmoothOldWeight    = 5
	frameSchedSmoothNewWeight    = 3
	frameSchedSmoothDenom        = 8
	frameSchedMaxSample          = time.Second
	frameSchedDefaultInterval    = time.Second / 60
)

var nextPresentationSubmitSeq atomic.Uint32

// nextNonZeroSubmitSeq returns a process-global monotonic uint32 sequence
// skipping zero so zero always represents "no submission ID".
func nextNonZeroSubmitSeq() uint32 {
	for {
		cur := nextPresentationSubmitSeq.Load()
		next := cur + 1
		if next == 0 {
			next = 1
		}
		if nextPresentationSubmitSeq.CompareAndSwap(cur, next) {
			return next
		}
	}
}

// seqAfter reports whether a is strictly newer than b in wraparound uint32 space.
func seqAfter(a, b uint32) bool {
	return a != 0 && b != 0 && int32(a-b) > 0
}

type inFlightFrame struct {
	submitSeq    uint32
	gen          uint64
	target       time.Time
	enqueuedAt   time.Time
	presentedAt  time.Time
	interval     time.Duration
	syncResize   bool
	feedbackDone bool
	timedOut     bool
}

// frameScheduler encapsulates presentation-feedback backlog recovery, smoothed
// presentation latency, content-lost tracking, and monotonic wall-clock state
// for one window. All fields are value types with a fixed-capacity in-flight
// ring so steady-state scheduling never allocates on the heap.
type frameScheduler struct {
	ring          [frameSchedRingCap]inFlightFrame
	head          int
	count         int
	ringEvictions uint64

	interval    time.Duration
	baseline    time.Duration
	hasBaseline bool
	latency     time.Duration
	hasLatency  bool

	lastSubmitSeq         uint32
	lastPresentedSeq      uint32
	lastPresentedAt       time.Time
	lastPresentedTarget   time.Time
	lastPresentedEnqueued time.Time

	highStreak         int
	backlogPending     bool
	skipCutoffSeq      uint32
	cooldownUntil      time.Time
	consecutiveSkips   int
	missingStreak      int
	fallbackActive     bool
	contentLostPending bool
	contentLostCutoff  uint32

	lastWallNow   time.Time
	frameWallTime time.Time
	freshTarget   time.Time
}

func (s *frameScheduler) setFreshTarget(target time.Time) {
	s.freshTarget = target
}

func (s *frameScheduler) clearFreshTarget() {
	s.freshTarget = time.Time{}
}

func (s *frameScheduler) monotonicWallNow(raw time.Time) time.Time {
	if raw.Before(s.lastWallNow) {
		return s.lastWallNow
	}
	s.lastWallNow = raw
	return raw
}

func (s *frameScheduler) smoothedLatency() time.Duration {
	if !s.hasLatency || s.fallbackActive || s.latency <= 0 {
		return 0
	}
	return s.latency
}

func (s *frameScheduler) noteContentLost() {
	s.contentLostPending = true
	s.contentLostCutoff = s.lastSubmitSeq
}

func (s *frameScheduler) noteSubmitSeq(seq uint32) {
	if seq != 0 {
		s.lastSubmitSeq = seq
	}
}

func (s *frameScheduler) onDisplayInfo(info platform.FrameInfo) {
	if info.ContentLost {
		s.noteContentLost()
	}
	if info.ResetPrediction {
		s.resetLink()
		if info.Interval > 0 {
			s.interval = info.Interval
		}
		return
	}
	if info.Interval <= 0 {
		return
	}
	if s.interval > 0 && intervalChanged(s.interval, info.Interval) {
		s.resetLink()
	}
	s.interval = info.Interval
}

func intervalChanged(prev, next time.Duration) bool {
	diff := next - prev
	if diff < 0 {
		diff = -diff
	}
	// Tolerate <= 5% jitter while resetting across real refresh rate switches.
	return diff*20 > prev
}

func (s *frameScheduler) resetLink() {
	s.ring = [frameSchedRingCap]inFlightFrame{}
	s.head = 0
	s.count = 0
	s.interval = 0
	s.baseline = 0
	s.hasBaseline = false
	s.latency = 0
	s.hasLatency = false
	s.lastPresentedSeq = 0
	s.lastPresentedAt = time.Time{}
	s.lastPresentedTarget = time.Time{}
	s.lastPresentedEnqueued = time.Time{}
	s.highStreak = 0
	s.backlogPending = false
	s.skipCutoffSeq = 0
	s.cooldownUntil = time.Time{}
	s.consecutiveSkips = 0
	s.missingStreak = 0
	s.fallbackActive = false
}

func (s *frameScheduler) effectiveInterval(entryInterval, feedbackInterval time.Duration) time.Duration {
	if entryInterval > 0 {
		return entryInterval
	}
	if feedbackInterval > 0 {
		return feedbackInterval
	}
	return s.interval
}

func (s *frameScheduler) effectiveCooldown() time.Duration {
	iv := s.interval
	if iv <= 0 {
		iv = frameSchedDefaultInterval
	}
	return iv * frameSchedCooldownIntervals
}

func (s *frameScheduler) feedbackTimeout(iv time.Duration) time.Duration {
	if iv <= 0 {
		return frameSchedMinFeedbackTimeout
	}
	return max(iv*frameSchedFeedbackTimeoutMul, frameSchedMinFeedbackTimeout)
}

func (s *frameScheduler) inCooldown(now time.Time) bool {
	if s.cooldownUntil.IsZero() {
		return false
	}
	if !now.Before(s.cooldownUntil) {
		s.cooldownUntil = time.Time{}
		return false
	}
	return true
}

func (s *frameScheduler) isPreSkipSeq(seq uint32) bool {
	return s.skipCutoffSeq != 0 && !seqAfter(seq, s.skipCutoffSeq)
}

func (s *frameScheduler) clearLastPresentedIfNotNewer(seq uint32) {
	if !seqAfter(s.lastPresentedSeq, seq) {
		s.lastPresentedSeq = 0
		s.lastPresentedAt = time.Time{}
		s.lastPresentedTarget = time.Time{}
		s.lastPresentedEnqueued = time.Time{}
	}
}

func (s *frameScheduler) findIndex(submitSeq uint32) int {
	if submitSeq == 0 {
		return -1
	}
	for i := 0; i < s.count; i++ {
		idx := (s.head + i) % len(s.ring)
		if !s.ring[idx].feedbackDone && s.ring[idx].submitSeq == submitSeq {
			return idx
		}
	}
	return -1
}

func (s *frameScheduler) evictOldest() {
	s.ring[s.head] = inFlightFrame{}
	s.head = (s.head + 1) % len(s.ring)
	s.count--
	s.ringEvictions++
}

func (s *frameScheduler) compactHead() {
	for s.count > 0 && s.ring[s.head].feedbackDone {
		s.ring[s.head] = inFlightFrame{}
		s.head = (s.head + 1) % len(s.ring)
		s.count--
	}
}

func (s *frameScheduler) recordSubmit(submitSeq uint32, gen uint64, target, enqueuedAt time.Time, interval time.Duration, syncResize bool) {
	if submitSeq == 0 {
		return
	}
	s.noteSubmitSeq(submitSeq)
	s.expireMissingExcept(enqueuedAt, 0)
	if s.count == len(s.ring) {
		s.evictOldest()
	}
	if interval <= 0 {
		interval = s.interval
	}
	idx := (s.head + s.count) % len(s.ring)
	s.ring[idx] = inFlightFrame{
		submitSeq:  submitSeq,
		gen:        gen,
		target:     target,
		enqueuedAt: enqueuedAt,
		interval:   interval,
		syncResize: syncResize,
	}
	s.count++
}

func (s *frameScheduler) cancelSubmit(submitSeq uint32) {
	idx := s.findIndex(submitSeq)
	if idx < 0 {
		return
	}
	s.ring[idx].feedbackDone = true
	s.compactHead()
}

func (s *frameScheduler) notePresentedReceipt(submitSeq uint32, acquireStalled, expectsFeedback bool, now time.Time) {
	if s.contentLostPending && (s.contentLostCutoff == 0 || seqAfter(submitSeq, s.contentLostCutoff)) {
		s.contentLostPending = false
		s.contentLostCutoff = 0
	}
	if expectsFeedback {
		if idx := s.findIndex(submitSeq); idx >= 0 && s.ring[idx].presentedAt.IsZero() {
			s.ring[idx].presentedAt = now
		}
		return
	}
	if acquireStalled {
		s.recordAcquireStalled(now)
		return
	}
	if !s.inCooldown(now) {
		s.consecutiveSkips = 0
	}
}

func (s *frameScheduler) recordAcquireStalled(now time.Time) {
	if s.inCooldown(now) || s.consecutiveSkips >= frameSchedMaxConsecutiveSkip {
		return
	}
	s.backlogPending = true
}

func (s *frameScheduler) noteMissingFeedback() {
	s.missingStreak++
	if s.missingStreak < frameSchedMissingFallback {
		return
	}
	s.fallbackActive = true
	s.backlogPending = false
	s.highStreak = 0
	s.latency = 0
	s.hasLatency = false
}

func (s *frameScheduler) expireMissingExcept(now time.Time, keepSeq uint32) {
	if now.IsZero() || s.count == 0 {
		return
	}
	for i := 0; i < s.count; i++ {
		e := &s.ring[(s.head+i)%len(s.ring)]
		if e.feedbackDone || e.timedOut || (keepSeq != 0 && e.submitSeq == keepSeq) {
			continue
		}
		if e.presentedAt.IsZero() {
			// Reclaim entries whose receipt never arrived without penalizing
			// the feedback link health.
			if !e.enqueuedAt.IsZero() && now.Sub(e.enqueuedAt) >= frameSchedOrphanTimeout {
				e.feedbackDone = true
			}
			continue
		}
		iv := s.effectiveInterval(e.interval, 0)
		if now.Before(e.presentedAt.Add(s.feedbackTimeout(iv))) {
			continue
		}
		e.timedOut = true
		e.feedbackDone = true
		s.clearLastPresentedIfNotNewer(e.submitSeq)
		s.noteMissingFeedback()
	}
	s.compactHead()
}

func (s *frameScheduler) onPresented(fb platform.PresentationFeedback, now time.Time) {
	if fb.FrameID == 0 || fb.FrameID > math.MaxUint32 {
		return
	}
	seq := uint32(fb.FrameID)
	s.expireMissingExcept(now, seq)
	idx := s.findIndex(seq)
	if idx < 0 {
		return
	}
	entry := s.ring[idx]
	s.ring[idx].feedbackDone = true
	if fb.Discarded || fb.PresentedAt.IsZero() {
		s.clearLastPresentedIfNotNewer(seq)
		s.noteMissingFeedback()
		s.compactHead()
		return
	}
	s.missingStreak = 0
	s.fallbackActive = false
	if s.lastPresentedSeq != 0 && !seqAfter(entry.submitSeq, s.lastPresentedSeq) {
		s.compactHead()
		return
	}
	if s.skipCutoffSeq != 0 && seqAfter(entry.submitSeq, s.skipCutoffSeq) {
		s.cooldownUntil = time.Time{}
	}
	iv := s.effectiveInterval(entry.interval, fb.RefreshInterval)
	if !s.updateLatencyAndBaseline(entry, fb.PresentedAt, iv, now) {
		s.clearLastPresentedIfNotNewer(entry.submitSeq)
		s.compactHead()
		return
	}
	s.detectPresentationGap(entry, fb.PresentedAt, iv, now)
	s.compactHead()
}

func (s *frameScheduler) updateLatencyAndBaseline(entry inFlightFrame, presentedAt time.Time, iv time.Duration, now time.Time) bool {
	if entry.target.IsZero() {
		return true
	}
	sample := presentedAt.Sub(entry.target)
	if sample < 0 || sample > frameSchedMaxSample {
		return false
	}
	s.updateSmoothedLatency(sample, iv)
	if !s.hasBaseline || sample < s.baseline {
		s.baseline = sample
		s.hasBaseline = true
		s.highStreak = 0
		s.consecutiveSkips = 0
		return true
	}
	if iv <= 0 || sample-s.baseline < iv/2 {
		s.highStreak = 0
		s.consecutiveSkips = 0
		return true
	}
	if s.isPreSkipSeq(entry.submitSeq) || s.inCooldown(now) {
		return true
	}
	s.highStreak++
	if s.highStreak >= frameSchedBacklogConfirmNeed {
		s.backlogPending = true
	}
	return true
}

func (s *frameScheduler) updateSmoothedLatency(sample, iv time.Duration) {
	clamped := sample
	if iv > 0 && clamped > iv*frameSchedMaxLatencyMul {
		clamped = iv * frameSchedMaxLatencyMul
	}
	if !s.hasLatency {
		s.latency = clamped
		s.hasLatency = true
		return
	}
	s.latency = (s.latency*frameSchedSmoothOldWeight + clamped*frameSchedSmoothNewWeight) / frameSchedSmoothDenom
}

func (s *frameScheduler) detectPresentationGap(entry inFlightFrame, presentedAt time.Time, iv time.Duration, now time.Time) {
	postSkipBoundary := s.skipCutoffSeq != 0 && !seqAfter(s.lastPresentedSeq, s.skipCutoffSeq)
	canCompare := !entry.syncResize && !postSkipBoundary && !s.lastPresentedAt.IsZero() &&
		seqAfter(entry.submitSeq, s.lastPresentedSeq) && presentedAt.After(s.lastPresentedAt) && iv > 0
	if canCompare && !s.isPreSkipSeq(entry.submitSeq) && !s.inCooldown(now) {
		delta := s.submissionSpacing(entry)
		continuous := delta >= 0 && delta <= iv*5/4
		if continuous && presentedAt.Sub(s.lastPresentedAt) >= iv*3/2 {
			s.backlogPending = true
		}
	}
	s.lastPresentedSeq = entry.submitSeq
	s.lastPresentedAt = presentedAt
	s.lastPresentedTarget = entry.target
	s.lastPresentedEnqueued = entry.enqueuedAt
}

func (s *frameScheduler) submissionSpacing(entry inFlightFrame) time.Duration {
	if !entry.target.IsZero() && !s.lastPresentedTarget.IsZero() {
		return entry.target.Sub(s.lastPresentedTarget)
	}
	return entry.enqueuedAt.Sub(s.lastPresentedEnqueued)
}

func (s *frameScheduler) skipBlocked(now time.Time, firstFrame bool) bool {
	return firstFrame || s.contentLostPending || s.fallbackActive ||
		s.consecutiveSkips >= frameSchedMaxConsecutiveSkip || s.inCooldown(now)
}

func (s *frameScheduler) shouldSkipFrame(now time.Time, firstFrame bool) bool {
	s.expireMissingExcept(now, 0)
	if s.skipBlocked(now, firstFrame) || !s.backlogPending {
		return false
	}
	s.backlogPending = false
	s.highStreak = 0
	s.consecutiveSkips++
	s.skipCutoffSeq = s.lastSubmitSeq
	s.cooldownUntil = now.Add(s.effectiveCooldown())
	return true
}

func (w *windowRuntime) shouldSkipBackloggedFrame() bool {
	if w.trayPanel != nil || !w.needsFrame || w.presented == nil || w.awaitingRecoveryPresent || w.syncResizePending {
		return false
	}
	if w.closed || w.platHidden || w.occluded() || !w.hasRenderSurface() {
		return false
	}
	return w.frameSched.shouldSkipFrame(w.wallNow(), false)
}
