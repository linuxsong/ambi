package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	frameSchedRingCap            = 16
	frameSchedBacklogConfirmNeed = 2
	frameSchedMaxConsecutiveSkip = 2
	frameSchedCooldownIntervals  = 4
	frameSchedFeedbackTimeoutMul = 4
	frameSchedMissingFallback    = 4
	frameSchedMaxLatencyMul      = 5
	frameSchedSmoothOldWeight    = 5
	frameSchedSmoothNewWeight    = 3
	frameSchedSmoothDenom        = 8
	frameSchedMaxSample          = time.Second
	frameSchedDefaultInterval    = time.Second / 60
)

type inFlightFrame struct {
	submitID     uint64
	gen          uint64
	target       time.Time
	enqueuedAt   time.Time
	interval     time.Duration
	afterSkip    bool
	presented    bool
	feedbackDone bool
	timedOut     bool
}

// frameScheduler encapsulates presentation-feedback backlog recovery, smoothed
// presentation latency, and monotonic wall-clock tracking for one window.
// All fields are value types with a fixed-capacity in-flight ring so steady-state
// scheduling never allocates on the heap.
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

	lastPresentedID       uint64
	lastPresentedAt       time.Time
	lastPresentedTarget   time.Time
	lastPresentedEnqueued time.Time

	highStreak             int
	backlogPending         bool
	awaitingPostSkipSubmit bool
	cooldownFrameID        uint64
	cooldownUntil          time.Time
	consecutiveSkips       int
	missingStreak          int
	fallbackActive         bool
	contentLostPending     bool

	lastWallNow   time.Time
	frameWallTime time.Time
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
}

func (s *frameScheduler) onDisplayInfo(info platform.FrameInfo) {
	if info.ContentLost {
		s.contentLostPending = true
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
	s.lastPresentedID = 0
	s.lastPresentedAt = time.Time{}
	s.lastPresentedTarget = time.Time{}
	s.lastPresentedEnqueued = time.Time{}
	s.highStreak = 0
	s.backlogPending = false
	s.awaitingPostSkipSubmit = false
	s.cooldownFrameID = 0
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

func (s *frameScheduler) inCooldown(now time.Time) bool {
	if s.cooldownUntil.IsZero() && s.cooldownFrameID == 0 {
		return false
	}
	if !s.cooldownUntil.IsZero() && !now.Before(s.cooldownUntil) {
		s.cooldownUntil = time.Time{}
		s.cooldownFrameID = 0
		return false
	}
	return true
}

func (s *frameScheduler) findIndex(submitID uint64) int {
	if submitID == 0 {
		return -1
	}
	for i := 0; i < s.count; i++ {
		idx := (s.head + i) % len(s.ring)
		if s.ring[idx].submitID == submitID {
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

func (s *frameScheduler) recordSubmit(submitID, gen uint64, target, enqueuedAt time.Time, interval time.Duration) {
	if submitID == 0 {
		return
	}
	s.expireMissing(enqueuedAt)
	if s.count == len(s.ring) {
		s.evictOldest()
	}
	if interval <= 0 {
		interval = s.interval
	}
	entry := inFlightFrame{
		submitID:   submitID,
		gen:        gen,
		target:     target,
		enqueuedAt: enqueuedAt,
		interval:   interval,
	}
	if s.awaitingPostSkipSubmit {
		entry.afterSkip = true
		s.cooldownFrameID = submitID
		s.awaitingPostSkipSubmit = false
	}
	idx := (s.head + s.count) % len(s.ring)
	s.ring[idx] = entry
	s.count++
}

func (s *frameScheduler) cancelSubmit(submitID uint64) {
	idx := s.findIndex(submitID)
	if idx < 0 {
		return
	}
	if s.ring[idx].afterSkip && s.cooldownFrameID == submitID {
		s.cooldownFrameID = 0
		s.awaitingPostSkipSubmit = true
	}
	s.ring[idx].feedbackDone = true
	s.compactHead()
}

func (s *frameScheduler) notePresentedReceipt(submitID uint64, acquireStalled, expectsFeedback bool, now time.Time) {
	s.contentLostPending = false
	if expectsFeedback {
		if idx := s.findIndex(submitID); idx >= 0 {
			s.ring[idx].presented = true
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

func (s *frameScheduler) expireMissing(now time.Time) {
	if now.IsZero() || s.count == 0 {
		return
	}
	for i := 0; i < s.count; i++ {
		e := &s.ring[(s.head+i)%len(s.ring)]
		if e.feedbackDone || e.timedOut || e.enqueuedAt.IsZero() {
			continue
		}
		iv := s.effectiveInterval(e.interval, 0)
		if iv <= 0 {
			continue
		}
		if now.Before(e.enqueuedAt.Add(iv * frameSchedFeedbackTimeoutMul)) {
			continue
		}
		e.timedOut = true
		e.feedbackDone = true
		if e.submitID == s.cooldownFrameID {
			s.cooldownFrameID = 0
			s.cooldownUntil = time.Time{}
		}
		s.lastPresentedID = 0
		s.lastPresentedAt = time.Time{}
		s.noteMissingFeedback()
	}
	s.compactHead()
}

func (s *frameScheduler) onPresented(fb platform.PresentationFeedback, now time.Time) {
	if fb.FrameID == 0 {
		return
	}
	s.expireMissing(now)
	idx := s.findIndex(fb.FrameID)
	if idx < 0 {
		return
	}
	entry := s.ring[idx]
	s.ring[idx].feedbackDone = true
	if fb.FrameID == s.cooldownFrameID {
		s.cooldownFrameID = 0
		s.cooldownUntil = time.Time{}
	}
	if fb.Discarded || fb.PresentedAt.IsZero() {
		if !entry.timedOut {
			s.noteMissingFeedback()
		}
		s.lastPresentedID = 0
		s.lastPresentedAt = time.Time{}
		s.compactHead()
		return
	}
	s.missingStreak = 0
	s.fallbackActive = false
	iv := s.effectiveInterval(entry.interval, fb.RefreshInterval)
	if !s.updateLatencyAndBaseline(entry, fb.PresentedAt, iv, now) {
		s.lastPresentedID = 0
		s.lastPresentedAt = time.Time{}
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
	s.highStreak++
	if !s.inCooldown(now) && s.highStreak >= frameSchedBacklogConfirmNeed {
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
	canCompare := !entry.timedOut && !entry.afterSkip && !s.lastPresentedAt.IsZero() &&
		entry.submitID > s.lastPresentedID && presentedAt.After(s.lastPresentedAt) && iv > 0
	if canCompare {
		delta := s.submissionSpacing(entry)
		continuous := delta >= 0 && delta <= iv*5/4
		if continuous && presentedAt.Sub(s.lastPresentedAt) >= iv*3/2 && !s.inCooldown(now) {
			s.backlogPending = true
		}
	}
	if !entry.timedOut && entry.submitID > s.lastPresentedID {
		s.lastPresentedID = entry.submitID
		s.lastPresentedAt = presentedAt
		s.lastPresentedTarget = entry.target
		s.lastPresentedEnqueued = entry.enqueuedAt
	}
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
	s.expireMissing(now)
	if s.skipBlocked(now, firstFrame) || !s.backlogPending {
		return false
	}
	s.backlogPending = false
	s.highStreak = 0
	s.consecutiveSkips++
	s.awaitingPostSkipSubmit = true
	s.cooldownUntil = now.Add(s.effectiveCooldown())
	return true
}

func (w *windowRuntime) shouldSkipBackloggedFrame() bool {
	if w.trayPanel != nil || !w.needsFrame || w.presented == nil {
		return false
	}
	if w.closed || w.platHidden || w.occluded() || !w.hasRenderSurface() {
		return false
	}
	return w.frameSched.shouldSkipFrame(w.wallNow(), false)
}
