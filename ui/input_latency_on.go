//go:build ambi_metrics

package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// Input latency (D1166-D1168) runs from a native input's time to the handoff
// of the first frame that contains its effect, and on to its presentation
// when the platform reports one. An input counts only when its dispatch
// requested a content frame; each frame keeps the earliest continuous and the
// earliest discrete input, so it has at most one sample of each class.

// inputMetrics is one frame's attributed input. The event times stay after
// handoff so presentation feedback can complete the glass latencies.
type inputMetrics struct {
	// Continuous and Discrete run from the earliest input of the class to
	// the frame's handoff; the glass latencies run to its presentation.
	Continuous, Discrete           time.Duration
	ContinuousGlass, DiscreteGlass time.Duration
	// Wait runs from the earliest input's native time to its dispatch; it is
	// unknown when that input fell back to its dispatch time.
	Wait time.Duration
	// Events counts the inputs attributed to the frame, Fallbacks those that
	// fell back to their dispatch time.
	Events, Fallbacks                    int
	HasContinuous, HasDiscrete           bool
	HasContinuousGlass, HasDiscreteGlass bool
	HasWait                              bool

	continuousAt, discreteAt, firstAt time.Time
}

func (m *inputMetrics) add(in *inputSample) {
	m.Events++
	if in.fallback {
		m.Fallbacks++
	}
	if in.discrete {
		m.discreteAt = earlierInput(m.discreteAt, in.at)
	} else {
		m.continuousAt = earlierInput(m.continuousAt, in.at)
	}
	if m.firstAt.IsZero() || in.at.Before(m.firstAt) {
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
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// dropEffects forgets the event times of a frame that was not handed off
// (D202 or a failed build): its inputs had no visible effect, so they keep
// their count but have no latency and do not move to a later frame.
func (m *inputMetrics) dropEffects() {
	m.continuousAt, m.discreteAt = time.Time{}, time.Time{}
}

func (m *inputMetrics) handoff(now time.Time) {
	m.Continuous, m.HasContinuous = sinceInput(now, m.continuousAt)
	m.Discrete, m.HasDiscrete = sinceInput(now, m.discreteAt)
}

// present records the frame's presentation time; zero leaves it unknown.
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

// inputSample is the input being dispatched.
type inputSample struct {
	active          bool
	folded          bool // already attributed to a frame produced during dispatch
	discrete        bool
	fallback        bool
	hasWait         bool
	at              time.Time
	wait            time.Duration
	mark            uint64         // inputState.invalidations at dispatch
	derived         uint64         // inputState.derivedRequests at dispatch
	prevInputWindow *windowRuntime // previous derivedDomainMetrics.inputWindow
}

type inputSampleState struct {
	cur           inputSample
	invalidations uint64
	derived       uint64
	inputWindow   *windowRuntime
}

func (w *windowRuntime) metricSuspendInput() inputSampleState {
	s := &w.metricsState.input
	st := inputSampleState{
		cur:           s.cur,
		invalidations: s.invalidations,
		derived:       s.derivedRequests,
	}
	if w != nil && w.app != nil && w.app.values != nil {
		st.inputWindow = w.app.values.derivedDomainMetrics.inputWindow
		w.app.values.derivedDomainMetrics.inputWindow = nil
	}
	s.cur = inputSample{}
	return st
}

func (w *windowRuntime) metricResumeInput(st inputSampleState) {
	s := &w.metricsState.input
	if st.cur.active {
		st.cur.mark += s.invalidations - st.invalidations
		st.cur.derived += s.derivedRequests - st.derived
	}
	s.cur = st.cur
	if w != nil && w.app != nil && w.app.values != nil {
		w.app.values.derivedDomainMetrics.inputWindow = st.inputWindow
	}
}

// metricKeyReclassify updates the active key input's discrete class after a
// pre-dispatch discrete flush replaces w.presented and w.focusedNode().
func (w *windowRuntime) metricKeyReclassify(e platform.KeyEvent) {
	if in := &w.metricsState.input.cur; in.active {
		in.discrete = w.keyInputDiscrete(e)
	}
}

// inputState follows one window's input dispatch between frames.
type inputState struct {
	// invalidations counts content frame requests, including those made
	// while a frame is already pending.
	invalidations uint64
	// derivedRequests counts the Derived recomputations queued for this
	// window; derivedInvalidations counts the content frame requests made
	// while they ran.
	derivedRequests, derivedInvalidations uint64
	// parked holds the inputs whose dispatch only queued Derived work, until
	// it runs and either invalidates the window (after parkedMark) or not.
	parked     inputMetrics
	parkedMark uint64
	// noted is the native time of the event whose callback is delivering
	// text (platform.NoteInputTime).
	noted time.Time
	cur   inputSample
}

func (h *platformHandler) NoteInputTime(t time.Time) { h.rt().metricsState.input.noted = t }

func (w *windowRuntime) metricInvalidated() {
	s := &w.metricsState.input
	s.invalidations++
	if w.app != nil && w.app.values != nil && w.app.values.stabilizing {
		s.derivedInvalidations++
	}
}

func (w *windowRuntime) metricDerivedRequested() { w.metricsState.input.derivedRequests++ }

// metricDerivedSettled attributes the parked inputs once the Derived queue
// is drained: to the next frame if the recomputation invalidated this window,
// to none otherwise.
func (w *windowRuntime) metricDerivedSettled() {
	s := &w.metricsState
	if s.input.parked.Events == 0 || w.app.values.hasPendingDerived() {
		return
	}
	if s.input.derivedInvalidations != s.input.parkedMark && s.recorder != nil {
		s.pending.Input.merge(&s.input.parked)
	}
	s.input.parked = inputMetrics{}
}

// metricInputBegin starts measuring an input whose native time is at (zero
// when unknown). It returns the enclosing dispatch's sample for
// metricInputEnd to restore.
func (w *windowRuntime) metricInputBegin(discrete bool, at time.Time) inputSample {
	return w.beginInput(discrete, at, true)
}

// metricInputBeginAction starts measuring an input that has no native time by
// nature, such as an accessibility action: it starts at its dispatch and is
// not a fallback.
func (w *windowRuntime) metricInputBeginAction() inputSample {
	return w.beginInput(true, time.Time{}, false)
}

// metricKeyInputBegin starts measuring a key. A key synthesized without an
// event struct time takes the noted time of the native event behind it.
func (w *windowRuntime) metricKeyInputBegin(e platform.KeyEvent) inputSample {
	at := e.Time
	if at.IsZero() {
		at = w.metricsState.input.noted
	}
	return w.beginInput(w.keyInputDiscrete(e), at, true)
}

// metricTextInputBegin starts measuring text delivered by the native event
// whose time the backend noted.
func (w *windowRuntime) metricTextInputBegin() inputSample {
	return w.beginInput(false, w.metricsState.input.noted, true)
}

func (w *windowRuntime) beginInput(discrete bool, at time.Time, timed bool) inputSample {
	s := &w.metricsState
	var d *valueDomain
	if w != nil && w.app != nil {
		d = w.app.values
	}
	prev := s.input.cur
	if d != nil {
		prev.prevInputWindow = d.derivedDomainMetrics.inputWindow
	}
	if s.recorder == nil {
		s.input.cur = inputSample{}
		if d != nil {
			d.derivedDomainMetrics.inputWindow = nil
		}
		return prev
	}
	now := time.Now()
	in := inputSample{active: true, discrete: discrete, at: at, mark: s.input.invalidations, derived: s.input.derivedRequests}
	if at.IsZero() {
		in.at, in.fallback = now, timed
	} else {
		in.wait, in.hasWait = max(now.Sub(at), 0), true
	}
	s.input.cur = in
	if d != nil {
		d.derivedDomainMetrics.inputWindow = w
	}
	return prev
}

// metricInputEnd attributes the input to the next frame if its dispatch
// requested one and no frame produced during the dispatch took it. An input
// that only queued Derived work waits for metricDerivedSettled.
func (w *windowRuntime) metricInputEnd(prev inputSample) {
	s := &w.metricsState
	in := s.input.cur
	if w != nil && w.app != nil && w.app.values != nil {
		w.app.values.derivedDomainMetrics.inputWindow = prev.prevInputWindow
	}
	prev.prevInputWindow = nil
	s.input.cur = prev
	switch {
	case !in.active || in.folded:
	case s.input.invalidations != in.mark:
		s.pending.Input.add(&in)
	case s.input.derivedRequests != in.derived:
		if s.input.parked.Events == 0 {
			s.input.parkedMark = s.input.derivedInvalidations
		}
		s.input.parked.add(&in)
	}
}

// foldInput attributes the input being dispatched to a frame produced during
// its dispatch, such as a synchronous resize frame.
func (s *metricsState) foldInput(m *frameMetrics) {
	if in := &s.input.cur; in.active && !in.folded && s.input.invalidations != in.mark {
		m.Input.add(in)
		in.folded = true
	}
}

func pointerInputDiscrete(e platform.PointerEvent) bool {
	return e.Phase == platform.PointerDown || e.Phase == platform.PointerUp
}

// keyInputDiscrete classifies a key by how the user perceives it (D1168):
// auto-repeat, and typing or caret movement in a text field without the
// primary shortcut modifier, are continuous; other keys are discrete.
func (w *windowRuntime) keyInputDiscrete(e platform.KeyEvent) bool {
	if e.Repeat {
		return false
	}
	switch KeyName(e.Key) {
	case KeyEnter, KeyEscape, KeyTab:
		return true
	}
	if Modifiers(e.Mods)&modKey() != 0 {
		return true
	}
	n := w.focusedNode()
	return n == nil || n.kind != kindTextField || n.disabled
}
