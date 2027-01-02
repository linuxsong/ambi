//go:build ambi_metrics

package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// inputMetrics holds one frame's attributed native input counts and latency
// measurements. Event timestamps remain until presentation feedback computes
// glass latencies.
type inputMetrics struct {
	Continuous, Discrete                 time.Duration
	ContinuousGlass, DiscreteGlass       time.Duration
	Wait                                 time.Duration
	Events, Fallbacks                    int
	HasContinuous, HasDiscrete           bool
	HasContinuousGlass, HasDiscreteGlass bool
	HasWait                              bool

	continuousAt, discreteAt, firstAt time.Time
}

func (m *inputMetrics) add(in *inputSample) {
	ev := int(in.events)
	if ev <= 0 {
		ev = 1
	}
	m.Events += ev
	m.Fallbacks += int(in.fallbacks)
	if in.discrete {
		m.discreteAt = earlierInput(m.discreteAt, in.at)
	} else {
		m.continuousAt = earlierInput(m.continuousAt, in.at)
	}
	if !in.at.IsZero() && (m.firstAt.IsZero() || in.at.Before(m.firstAt)) {
		m.firstAt = in.at
		m.Wait, m.HasWait = in.wait, in.hasWait
	}
}

func (m *inputMetrics) merge(o *inputMetrics) {
	m.Events += o.Events
	m.Fallbacks += o.Fallbacks
	m.continuousAt = earlierInput(m.continuousAt, o.continuousAt)
	m.discreteAt = earlierInput(m.discreteAt, o.discreteAt)
	if !o.firstAt.IsZero() && (m.firstAt.IsZero() || o.firstAt.Before(m.firstAt)) {
		m.firstAt = o.firstAt
		m.Wait, m.HasWait = o.Wait, o.HasWait
	}
}

func earlierInput(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// dropEffects clears continuous/discrete timestamps for committed frames that
// produced no visual paint so counts and Wait remain while no latency is forged.
func (m *inputMetrics) dropEffects() {
	m.continuousAt, m.discreteAt = time.Time{}, time.Time{}
}

// clearLatencyResults resets computed handoff/glass durations when an unpresented
// frame returns its input to committedInput or pending.Input, keeping raw
// timestamps, counts, and Wait intact.
func (m *inputMetrics) clearLatencyResults() {
	m.Continuous, m.HasContinuous = 0, false
	m.Discrete, m.HasDiscrete = 0, false
	m.ContinuousGlass, m.HasContinuousGlass = 0, false
	m.DiscreteGlass, m.HasDiscreteGlass = 0, false
}

func (m *inputMetrics) handoff(now time.Time) {
	m.Continuous, m.HasContinuous = sinceInput(now, m.continuousAt)
	m.Discrete, m.HasDiscrete = sinceInput(now, m.discreteAt)
}

func (m *inputMetrics) present(at time.Time) {
	m.ContinuousGlass, m.HasContinuousGlass = 0, false
	m.DiscreteGlass, m.HasDiscreteGlass = 0, false
	if at.IsZero() {
		return
	}
	m.ContinuousGlass, m.HasContinuousGlass = sinceInput(at, m.continuousAt)
	m.DiscreteGlass, m.HasDiscreteGlass = sinceInput(at, m.discreteAt)
}

func sinceInput(end, start time.Time) (time.Duration, bool) {
	if start.IsZero() {
		return 0, false
	}
	return max(end.Sub(start), 0), true
}

// pendingInputMetric carries an attributed native input sample across the
// pending input queue while preserving its initial native time and counts.
type pendingInputMetric struct {
	valid     bool
	discrete  bool
	hasWait   bool
	events    uint32
	fallbacks uint32
	at        time.Time
	wait      time.Duration
}

type inputSample struct {
	active     bool
	folded     bool
	queued     bool
	discrete   bool
	hasWait    bool
	sourceKind pendingInputKind
	enterDepth int
	events     uint32
	fallbacks  uint32
	at         time.Time
	wait       time.Duration
	mark       uint64
}

func (in inputSample) toPendingMetric() pendingInputMetric {
	ev := in.events
	if ev == 0 {
		ev = 1
	}
	return pendingInputMetric{
		valid:     true,
		discrete:  in.discrete,
		hasWait:   in.hasWait,
		events:    ev,
		fallbacks: in.fallbacks,
		at:        in.at,
		wait:      in.wait,
	}
}

type savedInputState struct {
	prev              inputSample
	prevInvalidations uint64
	entered           bool
}

const maxSuspendedPreflushSlots = 4

type suspendedInputSlot struct {
	used   bool
	epoch  uint32
	sample inputSample
}

type preflushSuspendToken struct {
	slot  uint8
	epoch uint32
}

type inputMetricsState struct {
	invalidations uint64
	noted         time.Time
	cur           inputSample
	suspended     [maxSuspendedPreflushSlots]suspendedInputSlot
	suspendedLen  uint8
	suspendEpoch  uint32
	activeDepth   uint16
}

func (h *realWindowHandler) NoteInputTime(t time.Time) {
	if h != nil && h.win != nil {
		h.win.metrics.input.noted = t
	}
}

func realHostInputTime(w *Window) time.Time {
	if w == nil {
		return time.Time{}
	}
	return w.metrics.input.cur.at
}

func (w *Window) metricInvalidated() {
	if w != nil {
		w.metrics.input.invalidations++
	}
}

func (w *Window) metricPointerInputBegin(e platform.PointerEvent) savedInputState {
	at := e.Time
	if at.IsZero() && w != nil {
		at = w.metrics.input.noted
	}
	return w.beginInput(inputKindPointer, pointerInputDiscrete(e), at)
}

func (w *Window) metricScrollInputBegin(e platform.ScrollEvent) savedInputState {
	at := e.Time
	if at.IsZero() && w != nil {
		at = w.metrics.input.noted
	}
	return w.beginInput(inputKindWheel, false, at)
}

func (w *Window) metricKeyInputBegin(e platform.KeyEvent) savedInputState {
	at := e.Time
	if at.IsZero() && w != nil {
		at = w.metrics.input.noted
	}
	return w.beginInput(inputKindKey, w.keyEventDiscrete(KeyName(e.Key), mapPlatformModifiers(e.Mods), e.Repeat), at)
}

func (w *Window) metricTextInputBegin() savedInputState {
	var at time.Time
	if w != nil {
		at = w.metrics.input.noted
	}
	return w.beginInput(inputKindText, false, at)
}

func (w *Window) beginInput(kind pendingInputKind, discrete bool, at time.Time) savedInputState {
	if w == nil {
		return savedInputState{}
	}
	s := &w.metrics
	s.input.activeDepth++
	saved := savedInputState{
		prev:              s.input.cur,
		prevInvalidations: s.input.invalidations,
		entered:           true,
	}
	if s.recorder == nil {
		s.input.cur = inputSample{}
		return saved
	}
	now := time.Now()
	in := inputSample{
		active:     true,
		discrete:   discrete,
		sourceKind: kind,
		enterDepth: w.input.dispatchDepth,
		events:     1,
		at:         at,
		mark:       s.input.invalidations,
	}
	if at.IsZero() {
		in.at = now
		in.fallbacks = 1
	} else {
		in.wait = max(now.Sub(at), 0)
		in.hasWait = true
	}
	s.input.cur = in
	return saved
}

func (w *Window) metricInputEnd(saved savedInputState, completed bool) {
	if w == nil {
		return
	}
	s := &w.metrics
	// Unconditionally clear noted timestamp on panic unwind out of outermost
	// dispatch so non-defer backends never leak stale native timestamps.
	if !completed && !saved.prev.active {
		s.input.noted = time.Time{}
	}
	if saved.entered && s.input.activeDepth > 0 {
		s.input.activeDepth--
	}
	in := s.input.cur
	s.input.cur = saved.prev
	if s.input.cur.active {
		s.input.cur.mark += s.input.invalidations - saved.prevInvalidations
	}
	if s.recorder != nil && in.active && !in.folded && !in.queued && s.input.invalidations != in.mark {
		s.pending.Input.add(&in)
	}
	if w.canFinalizeClosedMetrics() {
		w.finalizeClosedMetrics()
	}
}

func (s *metricsState) foldInput(m *frameMetrics) {
	if in := &s.input.cur; in.active && !in.folded && !in.queued && s.input.invalidations != in.mark {
		m.Input.add(in)
		in.folded = true
	}
}

func (w *Window) metricKeyReclassify(ev KeyEvent) {
	if w == nil {
		return
	}
	if in := &w.metrics.input.cur; in.active {
		in.discrete = w.keyEventDiscrete(ev.Key, ev.Modifiers, ev.Repeat)
	}
}

func (w *Window) metricTakeCurForQueue(kind pendingInputKind, existing pendingInputMetric) pendingInputMetric {
	if existing.valid {
		return existing
	}
	if w == nil {
		return pendingInputMetric{}
	}
	in := &w.metrics.input.cur
	if !in.active || in.folded || in.queued || in.sourceKind != kind || in.enterDepth != w.input.dispatchDepth {
		return pendingInputMetric{}
	}
	in.queued = true
	return in.toPendingMetric()
}

func (w *Window) metricResumeQueuedInput(kind pendingInputKind, m pendingInputMetric) savedInputState {
	if w == nil {
		return savedInputState{}
	}
	s := &w.metrics
	s.input.activeDepth++
	saved := savedInputState{
		prev:              s.input.cur,
		prevInvalidations: s.input.invalidations,
		entered:           true,
	}
	if !m.valid || s.recorder == nil {
		s.input.cur = inputSample{}
		return saved
	}
	ev := m.events
	if ev == 0 {
		ev = 1
	}
	s.input.cur = inputSample{
		active:     true,
		discrete:   m.discrete,
		hasWait:    m.hasWait,
		sourceKind: kind,
		enterDepth: w.input.dispatchDepth,
		events:     ev,
		fallbacks:  m.fallbacks,
		at:         m.at,
		wait:       m.wait,
		mark:       s.input.invalidations,
	}
	return saved
}

func (w *Window) metricDiscardQueuedInput(m pendingInputMetric) {
	if w == nil || w.metrics.recorder == nil || !m.valid {
		return
	}
	ev := int(m.events)
	if ev <= 0 {
		ev = 1
	}
	// Preserve firstAt: m.at so merge() retains Wait/HasWait while continuousAt
	// and discreteAt remain zero (count-only, zero forged latency).
	tmp := inputMetrics{
		Events:    ev,
		Fallbacks: int(m.fallbacks),
		Wait:      m.wait,
		HasWait:   m.hasWait,
		firstAt:   m.at,
	}
	w.metrics.committedInput.merge(&tmp)
}

func mergePendingInputMetric(a, b pendingInputMetric) pendingInputMetric {
	if !a.valid {
		return b
	}
	if !b.valid {
		return a
	}
	out := a
	out.events += b.events
	out.fallbacks += b.fallbacks
	out.discrete = a.discrete || b.discrete
	if !b.at.IsZero() && (a.at.IsZero() || b.at.Before(a.at)) {
		out.at = b.at
		out.wait = b.wait
		out.hasWait = b.hasWait
	}
	return out
}

func (w *Window) metricSuspendPendingInputForPreflush() preflushSuspendToken {
	if w == nil {
		return preflushSuspendToken{}
	}
	s := &w.metrics
	in := s.input.cur
	if !in.active || in.folded || in.queued {
		return preflushSuspendToken{}
	}
	s.input.cur = inputSample{}
	if int(s.input.suspendedLen) >= len(s.input.suspended) {
		// Overflow slow path: absorb count-only immediately rather than dropping.
		w.metricDiscardQueuedInput(in.toPendingMetric())
		return preflushSuspendToken{}
	}
	s.input.suspendEpoch++
	if s.input.suspendEpoch == 0 {
		s.input.suspendEpoch = 1
	}
	slot := s.input.suspendedLen
	s.input.suspended[slot] = suspendedInputSlot{
		used:   true,
		epoch:  s.input.suspendEpoch,
		sample: in,
	}
	s.input.suspendedLen++
	return preflushSuspendToken{slot: slot, epoch: s.input.suspendEpoch}
}

func (w *Window) metricFinishPreflushInput(tok preflushSuspendToken, ready bool) {
	if w == nil || tok.epoch == 0 {
		return
	}
	s := &w.metrics
	if tok.slot >= s.input.suspendedLen {
		return
	}
	entry := s.input.suspended[tok.slot]
	if !entry.used || entry.epoch != tok.epoch {
		return
	}
	s.input.suspended[tok.slot] = suspendedInputSlot{}
	for s.input.suspendedLen > 0 && !s.input.suspended[s.input.suspendedLen-1].used {
		s.input.suspendedLen--
	}
	if ready && !w.metricsClosing() {
		restored := entry.sample
		restored.mark = s.input.invalidations
		s.input.cur = restored
		return
	}
	w.metricDiscardQueuedInput(entry.sample.toPendingMetric())
}

func pointerInputDiscrete(e platform.PointerEvent) bool {
	return e.Phase == platform.PointerDown || e.Phase == platform.PointerUp
}

func (w *Window) keyEventDiscrete(key KeyName, mods Modifiers, repeat bool) bool {
	if repeat {
		return false
	}
	switch key {
	case KeyEnter, KeyEscape, KeyTab:
		return true
	default:
	}
	if mods&modKey() != 0 {
		return true
	}
	if w == nil || w.pipeline == nil || w.pipeline.tree == nil {
		return true
	}
	n := w.pipeline.tree.arena.resolve(w.focus.nodeID)
	return n == nil || n.flags&(flagDead|flagDisabled) != 0 || n.kind != kindEditableText
}
