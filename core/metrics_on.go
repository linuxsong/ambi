//go:build ambi_metrics

package core

import (
	"context"
	"runtime/metrics"
	"runtime/trace"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const frameMetricsEnabled = true

const (
	feedbackWaitTimeout      = 250 * time.Millisecond
	feedbackOutOfOrderFrames = 2
	maxStagedFeedbackQueue   = 32
	maxEarlyFeedbackSlots    = 8
	metricsFeedbackTimerKey  = uint64(1)
)

// frameMetrics describes one frame execution or resubmission.
type frameMetrics struct {
	Gen                                           uint64
	Produced, Repainted, Committed, DiscreteFlush bool
	ColorRepaint                                  bool
	Built, Reused, Restyled, StyleOverlays        int
	DerivedComputes, DerivedCutoffs, Computes     int
	FrameTime                                     time.Duration
	Phases                                        [metricPhaseCount]time.Duration
	Latency, GlassLatency, QueueLatency           time.Duration
	HasLatency, HasGlassLatency, HasQueueLatency  bool
	NoFeedback                                    bool
	Input                                         inputMetrics
	AllocBytes, AllocObjects, GCCycle, GCPauses   uint64
	GPUImageUploads, GPUImageBytes                uint64
	GPUImageCacheBytes, IdleImageBytes            uint64
}

func (m *frameMetrics) kind() string {
	switch {
	case m.ColorRepaint:
		return "color"
	case m.Repainted:
		return "repaint"
	case m.Produced:
		return "build"
	default:
		return "none"
	}
}

func explicitUIPhasesSum(m *frameMetrics) time.Duration {
	return m.Phases[metricPhaseBuild] +
		m.Phases[metricPhaseLayout] +
		m.Phases[metricPhaseSummarize] +
		m.Phases[metricPhasePaint] +
		m.Phases[metricPhaseSemantics] +
		m.Phases[metricPhaseCommit]
}

var frameAllocMetricNames = [...]string{
	"/gc/heap/allocs:bytes",
	"/gc/heap/allocs:objects",
	"/gc/cycles/total:gc-cycles",
	"/sched/pauses/total/gc:seconds",
}

type allocSnapshot struct {
	bytes, objects, gcCycles, gcPauses uint64
}

func subClampedU64(end, start uint64) uint64 {
	if end >= start {
		return end - start
	}
	return 0
}

func diffAlloc(end, start allocSnapshot) allocSnapshot {
	return allocSnapshot{
		bytes:    subClampedU64(end.bytes, start.bytes),
		objects:  subClampedU64(end.objects, start.objects),
		gcCycles: end.gcCycles,
		gcPauses: subClampedU64(end.gcPauses, start.gcPauses),
	}
}

func addAlloc(a, b allocSnapshot) allocSnapshot {
	return allocSnapshot{
		bytes:    a.bytes + b.bytes,
		objects:  a.objects + b.objects,
		gcPauses: a.gcPauses + b.gcPauses,
	}
}

func subAllocClamped(a, b allocSnapshot) allocSnapshot {
	return allocSnapshot{
		bytes:    subClampedU64(a.bytes, b.bytes),
		objects:  subClampedU64(a.objects, b.objects),
		gcCycles: a.gcCycles,
		gcPauses: subClampedU64(a.gcPauses, b.gcPauses),
	}
}

func histogramCount(h *metrics.Float64Histogram) uint64 {
	var n uint64
	for _, c := range h.Counts {
		n += c
	}
	return n
}

// metricsRecorder runs on the window's UI thread. When profile is nil it keeps
// recorded frames in memory for tests; when profile is non-nil it streams them
// directly to frames.csv with zero per-frame allocation.
type metricsRecorder struct {
	frames  []frameMetrics
	profile *profileSession
	samples [len(frameAllocMetricNames)]metrics.Sample
}

func newMetricsRecorder(p *profileSession) *metricsRecorder {
	r := &metricsRecorder{profile: p}
	for i, name := range frameAllocMetricNames {
		r.samples[i].Name = name
	}
	r.readAlloc() // pre-allocate histogram backing slice once
	return r
}

func (r *metricsRecorder) readAlloc() allocSnapshot {
	metrics.Read(r.samples[:])
	return allocSnapshot{
		bytes:    r.samples[0].Value.Uint64(),
		objects:  r.samples[1].Value.Uint64(),
		gcCycles: r.samples[2].Value.Uint64(),
		gcPauses: histogramCount(r.samples[3].Value.Float64Histogram()),
	}
}

func (r *metricsRecorder) Drain() []frameMetrics {
	frames := r.frames
	r.frames = nil
	return frames
}

type renderMetricsSubmit struct {
	submitID uint64
	frameGen uint64
	measure  bool
	trace    bool
	traceCtx context.Context
}

type renderMetricsReceipt struct {
	submitID        uint64
	frameGen        uint64
	presentReturned time.Time
	acquireDur      time.Duration
	renderDur       time.Duration
}

type stagedFrameMetric struct {
	used              bool
	ready             bool
	awaitingFeedback  bool
	hasFeedback       bool
	feedbackDiscarded bool
	tookCommitted     bool
	submitID          uint64
	presentReturned   time.Time
	feedbackQueuedAt  time.Time
	frame             frameMetrics
	started           time.Time
	signal            time.Time
	task              *trace.Task
}

// activeFrameState holds strictly per-frame transient state, physically
// separated from cross-frame window state so nested DiscreteFlush frames can
// suspend/restore by stack value with 0 heap allocations.
type activeFrameState struct {
	frame              frameMetrics
	active             *frameMetrics
	rawStarted         time.Time
	rawAllocStart      allocSnapshot
	lap                time.Time
	excludedDur        time.Duration
	excludedAlloc      allocSnapshot
	uiPausedAt         time.Time
	uiPausedAlloc      allocSnapshot
	handedOff          bool
	tookCommittedInput bool
	inlinePresented    bool
	asyncSubmitted     bool
	asyncSubmitID      uint64
	inlineSubmit       renderMetricsSubmit
	inlineReceipt      renderMetricsReceipt
	inlineSignal       time.Time
	frameSignal        time.Time
	task               *trace.Task
	taskCtx            context.Context
	region             *trace.Region
}

type savedActiveFrame struct {
	valid bool
	state activeFrameState
}

type framePendingState struct {
	Input inputMetrics
}

// metricsState owns a window's cross-frame metrics queues, input attribution
// state, and active frame slot.
type metricsState struct {
	recorder              *metricsRecorder
	windowID              string
	hasPresentationBinder bool
	realWindowManaged     bool
	flushPending          bool
	managedSignal         time.Time

	staged      [maxStagedFeedbackQueue]stagedFrameMetric
	stagedHead  int
	stagedCount int

	earlyFeedback [maxEarlyFeedbackSlots]platform.PresentationFeedback
	earlyHead     int
	earlyCount    int

	input          inputMetricsState
	pending        framePendingState
	committedInput inputMetrics

	lastPresentedGen     uint64
	lastPresentedMetrics firstFrameStartupMetrics

	cur activeFrameState
}

// bindRecorder binds rec and preformatted windowID in place without overwriting
// other window-level fields such as hasPresentationBinder.
func (s *metricsState) bindRecorder(rec *metricsRecorder, windowID string) {
	s.recorder = rec
	s.windowID = windowID
	s.flushPending = false
}

func (w *Window) enableMetrics() *metricsRecorder {
	r := newMetricsRecorder(nil)
	w.metrics.bindRecorder(r, "w"+strconv.FormatUint(w.id, 10))
	return r
}

func (w *Window) metricWindowID() string {
	if w.metrics.windowID != "" {
		return w.metrics.windowID
	}
	return "w" + strconv.FormatUint(w.id, 10)
}

func (w *Window) metricSetHasPresentationBinder(has bool) {
	if w != nil {
		w.metrics.hasPresentationBinder = has
	}
}

func (w *Window) expectsPresentationFeedback() bool {
	return w != nil && w.metrics.hasPresentationBinder
}

func (w *Window) nowForMetrics() time.Time {
	if w != nil && w.pipeline != nil && w.pipeline.manualClock {
		return w.pipeline.now
	}
	return time.Now()
}

func (w *Window) beginActiveFrame(gen uint64, discreteFlush, absorbPending bool, signal time.Time) {
	s := &w.metrics
	if s.recorder == nil {
		return
	}
	s.cur = activeFrameState{}
	m := &s.cur.frame
	if absorbPending {
		m.Input = s.pending.Input
		s.pending.Input = inputMetrics{}
		s.foldInput(m)
	}
	m.Gen = gen
	m.DiscreteFlush = discreteFlush
	s.cur.active = m
	s.cur.frameSignal = signal
	s.cur.rawAllocStart = s.recorder.readAlloc()
	if (s.recorder.profile != nil && s.recorder.profile.flight != nil) || trace.IsEnabled() {
		taskCtx, task := trace.NewTask(context.Background(), "ambi.frame")
		s.cur.taskCtx = taskCtx //nolint:fatcontext // frame-scoped trace task context passed to gpu.RenderTiming and cleared in finishActiveFrame.
		s.cur.task = task
		s.cur.region = trace.StartRegion(taskCtx, "ambi.frame")
	}
	now := time.Now()
	s.cur.rawStarted = now
	s.cur.lap = now
}

func (w *Window) metricManagedFrameBegin(signal time.Time, refreshInterval time.Duration) {
	if w == nil {
		return
	}
	s := &w.metrics
	if s.recorder != nil && s.recorder.profile != nil {
		s.recorder.profile.noteRefresh(refreshInterval)
	}
	s.realWindowManaged = true
	s.managedSignal = signal
}

func (w *Window) metricFrameBegin(skipPaint bool) savedActiveFrame {
	if w == nil || w.metrics.recorder == nil {
		return savedActiveFrame{}
	}
	s := &w.metrics
	var saved savedActiveFrame
	if s.cur.active != nil {
		saved = savedActiveFrame{valid: true, state: s.cur}
	}
	if skipPaint {
		w.beginActiveFrame(0, true, true, time.Time{})
		return saved
	}
	var sig time.Time
	if s.realWindowManaged {
		sig = s.managedSignal
	}
	var gen uint64
	if w.pipeline != nil {
		gen = w.pipeline.frameGen
	}
	w.beginActiveFrame(gen, false, true, sig)
	return saved
}

func (w *Window) metricPauseManagedUI() {
	if w == nil {
		return
	}
	s := &w.metrics
	if !s.realWindowManaged || s.cur.active == nil || !s.cur.uiPausedAt.IsZero() {
		return
	}
	s.cur.uiPausedAt = time.Now()
	if s.recorder != nil {
		s.cur.uiPausedAlloc = s.recorder.readAlloc()
	}
}

func (w *Window) metricPipelineFinish(skipPaint bool) {
	if w == nil || skipPaint {
		return
	}
	if w.metrics.realWindowManaged {
		w.metricPauseManagedUI()
		return
	}
	w.metricFrameHandoff()
}

func (s *metricsState) resumePausedUIAt(now time.Time) {
	if s.cur.uiPausedAt.IsZero() {
		return
	}
	s.cur.excludedDur += max(now.Sub(s.cur.uiPausedAt), 0)
	if s.recorder != nil {
		s.cur.excludedAlloc = addAlloc(s.cur.excludedAlloc, diffAlloc(s.recorder.readAlloc(), s.cur.uiPausedAlloc))
	}
	s.cur.lap = now
	s.cur.uiPausedAt = time.Time{}
	s.cur.uiPausedAlloc = allocSnapshot{}
}

func (s *metricsState) freezeFrameTime(now time.Time) {
	m := s.cur.active
	if m == nil || s.cur.handedOff {
		return
	}
	s.resumePausedUIAt(now)
	uiGross := now.Sub(s.cur.rawStarted)
	m.FrameTime = max(uiGross-s.cur.excludedDur-m.Phases[metricPhaseAcquire]-m.Phases[metricPhaseRender], 0)
	m.Phases[metricPhaseOther] = max(m.FrameTime-explicitUIPhasesSum(m), 0)
	s.cur.lap = now
	s.cur.handedOff = true
}

func (w *Window) metricLap(phase metricPhase) {
	if w == nil {
		return
	}
	s := &w.metrics
	if m := s.cur.active; m != nil {
		now := time.Now()
		m.Phases[phase] += max(now.Sub(s.cur.lap), 0)
		s.cur.lap = now
	}
}

func (w *Window) metricFrameCommit(painted bool) {
	if w == nil {
		return
	}
	s := &w.metrics
	m := s.cur.active
	if m == nil {
		return
	}
	m.Committed = true
	switch {
	case m.DiscreteFlush:
		if m.Input.Events > 0 {
			s.committedInput.merge(&m.Input)
			m.Input = inputMetrics{}
		}
	case painted:
		m.Produced = true
		if s.committedInput.Events > 0 {
			merged := s.committedInput
			merged.merge(&m.Input)
			m.Input = merged
			s.committedInput = inputMetrics{}
			s.cur.tookCommittedInput = true
		}
	default:
		m.Produced = false
		m.Input.dropEffects()
	}
}

func (w *Window) metricFrameHandoff() {
	if w == nil {
		return
	}
	s := &w.metrics
	m := s.cur.active
	if m == nil || s.cur.handedOff {
		return
	}
	now := time.Now()
	s.freezeFrameTime(now)
	m.Input.handoff(now)
}

func (w *Window) metricResubmitStart(gen uint64) {
	if w == nil {
		return
	}
	s := &w.metrics
	if s.recorder == nil || s.cur.active != nil {
		return
	}
	var sig time.Time
	if s.realWindowManaged {
		sig = s.managedSignal
	}
	w.beginActiveFrame(gen, false, false, sig)
}

func (w *Window) metricPreparePresentHandoff(visualStale bool) {
	if w == nil {
		return
	}
	s := &w.metrics
	m := s.cur.active
	if m == nil {
		return
	}
	if !m.Produced && !visualStale && s.committedInput.Events > 0 {
		merged := s.committedInput
		merged.merge(&m.Input)
		m.Input = merged
		s.committedInput = inputMetrics{}
		s.cur.tookCommittedInput = true
	}
	w.metricFrameHandoff()
}

func (w *Window) buildRenderMetricsSubmit(subID, frameGen uint64) renderMetricsSubmit {
	s := &w.metrics
	if s.cur.active == nil {
		return renderMetricsSubmit{submitID: subID, frameGen: frameGen}
	}
	return renderMetricsSubmit{
		submitID: subID,
		frameGen: frameGen,
		measure:  true,
		trace:    s.cur.region != nil,
		traceCtx: s.cur.taskCtx,
	}
}

func (w *Window) metricPrepareInlineSubmit(subID, frameGen uint64, visualStale bool) renderMetricsSubmit {
	if w == nil {
		return renderMetricsSubmit{submitID: subID, frameGen: frameGen}
	}
	w.metricPreparePresentHandoff(visualStale)
	return w.buildRenderMetricsSubmit(subID, frameGen)
}

func (w *Window) metricApplyInlineRenderTiming(rec renderMetricsReceipt) {
	if w == nil || w.metrics.cur.active == nil {
		return
	}
	w.metrics.cur.active.Phases[metricPhaseAcquire] += rec.acquireDur
	w.metrics.cur.active.Phases[metricPhaseRender] += rec.renderDur
}

func (w *Window) metricInlineSurfaceSucceeded(rec renderMetricsReceipt) {
	if w == nil {
		return
	}
	w.metricSurfaceSucceeded(rec.submitID, rec.presentReturned)
}

// metricSnapshotRenderSubmit builds a read-only renderMetricsSubmit snapshot
// before L3 acceptance without mutating s.cur, handedOff, or committedInput.
func (w *Window) metricSnapshotRenderSubmit(subID, frameGen uint64) renderMetricsSubmit {
	if w == nil {
		return renderMetricsSubmit{submitID: subID, frameGen: frameGen}
	}
	return w.buildRenderMetricsSubmit(subID, frameGen)
}

// metricCommitAsyncSubmit commits handoff and marks s.cur as asynchronously
// submitted only after threadedRenderExecutor accepts the submission under L3.
func (w *Window) metricCommitAsyncSubmit(subID uint64, visualStale bool) {
	if w == nil {
		return
	}
	w.metricPreparePresentHandoff(visualStale)
	if w.metrics.cur.active != nil {
		w.metrics.cur.asyncSubmitted = true
		w.metrics.cur.asyncSubmitID = subID
	}
}

func (s *metricsState) findStagedByPendingReceipt(frameID uint64) *stagedFrameMetric {
	if frameID == 0 {
		return nil
	}
	for i := 0; i < s.stagedCount; i++ {
		e := s.stagedAt(i)
		if e.used && !e.ready && e.submitID == frameID {
			return e
		}
	}
	return nil
}

func (s *metricsState) returnStagedUnpresentedInput(e *stagedFrameMetric, replacedByNewer bool) {
	if e == nil || e.frame.Input.Events == 0 {
		return
	}
	switch {
	case e.frame.Produced || e.tookCommitted:
		e.frame.Input.clearLatencyResults()
		if replacedByNewer && s.cur.active != nil && s.cur.asyncSubmitted {
			s.cur.active.Input.merge(&e.frame.Input)
			s.cur.active.Input.handoff(s.cur.lap)
			s.cur.tookCommittedInput = true
		} else {
			s.committedInput.merge(&e.frame.Input)
		}
		e.frame.Input = inputMetrics{}
		e.tookCommitted = false
	case !e.frame.Committed:
		e.frame.Input.clearLatencyResults()
		s.pending.Input.merge(&e.frame.Input)
		e.frame.Input = inputMetrics{}
	}
}

func (s *metricsState) isActiveAsyncFrame(frameID uint64) bool {
	return s.cur.active != nil && s.cur.asyncSubmitted && s.cur.asyncSubmitID == frameID
}

func (w *Window) metricAsyncFramePresented(frameID uint64, rec renderMetricsReceipt) {
	if w == nil || frameID == 0 {
		return
	}
	s := &w.metrics
	if s.isActiveAsyncFrame(frameID) {
		s.cur.asyncSubmitted = false
		s.cur.active.Phases[metricPhaseAcquire] += rec.acquireDur
		s.cur.active.Phases[metricPhaseRender] += rec.renderDur
		w.metricSurfaceSucceeded(frameID, rec.presentReturned)
		return
	}
	e := s.findStagedByPendingReceipt(frameID)
	if e == nil {
		return
	}
	e.frame.Phases[metricPhaseAcquire] += rec.acquireDur
	e.frame.Phases[metricPhaseRender] += rec.renderDur
	e.presentReturned = rec.presentReturned
	if !e.signal.IsZero() && !e.presentReturned.IsZero() {
		e.frame.Latency = max(e.presentReturned.Sub(e.signal), 0)
		e.frame.HasLatency = true
	}
	if e.frame.Produced || e.frame.Input.Events > 0 {
		s.lastPresentedGen = e.frame.Gen
		s.lastPresentedMetrics = captureFirstFrameMetrics(e.started, &e.frame)
	}
	e.ready = true
	if !e.frame.DiscreteFlush && w.expectsPresentationFeedback() && e.submitID != 0 {
		if fb, ok := s.takeEarlyFeedback(e.submitID); ok {
			e.hasFeedback = true
			e.feedbackDiscarded = fb.Discarded || fb.PresentedAt.IsZero()
			applyFeedbackToFrame(&e.frame, e.signal, e.presentReturned, fb)
			e.awaitingFeedback = false
		} else {
			e.awaitingFeedback = true
			e.feedbackQueuedAt = w.nowForMetrics()
		}
	}
	s.expireStagedFeedback(w.nowForMetrics())
	s.flushReadyMetrics(w.metricWindowID())
	w.scheduleFeedbackExpireTimer()
}

func (w *Window) metricAsyncFrameUnpresented(frameID uint64, rec renderMetricsReceipt, replacedByNewer bool) {
	if w == nil || frameID == 0 {
		return
	}
	s := &w.metrics
	if s.isActiveAsyncFrame(frameID) {
		s.cur.asyncSubmitted = false
		s.cur.active.Phases[metricPhaseAcquire] += rec.acquireDur
		s.cur.active.Phases[metricPhaseRender] += rec.renderDur
		s.returnUnpresentedInput()
		return
	}
	e := s.findStagedByPendingReceipt(frameID)
	if e == nil {
		return
	}
	e.frame.Phases[metricPhaseAcquire] += rec.acquireDur
	e.frame.Phases[metricPhaseRender] += rec.renderDur
	s.returnStagedUnpresentedInput(e, replacedByNewer)
	e.ready = true
	e.awaitingFeedback = false
	s.flushReadyMetrics(w.metricWindowID())
	w.scheduleFeedbackExpireTimer()
}

// metricSurfaceSucceeded is the sole write point recording a successful GPU
// render submission, invoked strictly inside withSurfaceOp on renderErr == nil
// before defer pc.CompletePresent so cleanup panics cannot lose presentation state.
func (w *Window) metricSurfaceSucceeded(subID uint64, presentReturned time.Time) {
	if w == nil {
		return
	}
	s := &w.metrics
	m := s.cur.active
	if m == nil {
		return
	}
	signal := s.cur.frameSignal
	if signal.IsZero() {
		signal = s.managedSignal
	}
	s.cur.inlinePresented = true
	s.cur.inlineSubmit = renderMetricsSubmit{submitID: subID}
	s.cur.inlineReceipt = renderMetricsReceipt{submitID: subID, presentReturned: presentReturned}
	s.cur.inlineSignal = signal
	if !signal.IsZero() && !presentReturned.IsZero() {
		m.Latency = max(presentReturned.Sub(signal), 0)
		m.HasLatency = true
	}
	if m.Produced || m.Input.Events > 0 {
		s.lastPresentedGen = m.Gen
		s.lastPresentedMetrics = captureFirstFrameMetrics(s.cur.rawStarted, m)
	}
}

// returnUnpresentedInput idempotently returns attributed inputs from an
// unpresented frame according to causal ownership without altering frozen FrameTime.
func (s *metricsState) returnUnpresentedInput() {
	m := s.cur.active
	if m == nil || m.Input.Events == 0 {
		return
	}
	switch {
	case m.Produced || s.cur.tookCommittedInput:
		m.Input.clearLatencyResults()
		s.committedInput.merge(&m.Input)
		m.Input = inputMetrics{}
		s.cur.tookCommittedInput = false
	case !m.Committed:
		m.Input.clearLatencyResults()
		s.pending.Input.merge(&m.Input)
		m.Input = inputMetrics{}
	}
}

func (w *Window) metricSubmissionRejected() {
	if w == nil {
		return
	}
	w.metrics.returnUnpresentedInput()
}

func (w *Window) metricFrameEndRestore(skipPaint bool, saved savedActiveFrame) {
	if w == nil {
		return
	}
	if !skipPaint && w.metrics.realWindowManaged {
		return
	}
	w.finishActiveFrame(saved, false)
}

func (w *Window) metricManagedFrameEnd() {
	if w == nil {
		return
	}
	s := &w.metrics
	wasManaged := s.realWindowManaged
	s.realWindowManaged = false
	s.managedSignal = time.Time{}
	w.finishActiveFrame(savedActiveFrame{}, wasManaged)
}

func (w *Window) metricFrameEnd() {
	if w == nil {
		return
	}
	w.finishActiveFrame(savedActiveFrame{}, false)
}

func (w *Window) finishActiveFrame(saved savedActiveFrame, managed bool) {
	s := &w.metrics
	m := s.cur.active
	if m == nil {
		if saved.valid {
			s.cur = saved.state
			if s.cur.active != nil {
				s.cur.active = &s.cur.frame
			}
			return
		}
		if w.canFinalizeClosedMetrics() && s.recorder != nil {
			w.finalizeClosedMetrics()
		}
		return
	}

	endNow := time.Now()
	if !s.cur.inlinePresented && !s.cur.asyncSubmitted && (!s.cur.handedOff || managed) {
		s.returnUnpresentedInput()
	}
	if !s.cur.handedOff {
		s.freezeFrameTime(endNow)
	}

	var endAlloc allocSnapshot
	if s.recorder != nil {
		endAlloc = s.recorder.readAlloc()
	}
	grossDur := max(endNow.Sub(s.cur.rawStarted), 0)
	grossAlloc := diffAlloc(endAlloc, s.cur.rawAllocStart)
	ownAlloc := subAllocClamped(grossAlloc, s.cur.excludedAlloc)
	m.AllocBytes = ownAlloc.bytes
	m.AllocObjects = ownAlloc.objects
	m.GCCycle = endAlloc.gcCycles
	m.GCPauses = ownAlloc.gcPauses

	if s.cur.region != nil {
		s.cur.region.End()
		s.cur.region = nil
	}

	if s.recorder != nil {
		w.emitOrStageActiveFrame(m)
	}

	// Unconditionally release trace resources and clear activeFrameState even
	// when metricDetachProfile cleared s.recorder during unwind.
	if s.cur.task != nil {
		s.cur.task.End()
	}
	s.cur = activeFrameState{}

	if saved.valid {
		s.cur = saved.state
		if s.cur.active != nil {
			s.cur.active = &s.cur.frame
		}
		if s.cur.uiPausedAt.IsZero() {
			s.cur.excludedDur += grossDur
			s.cur.excludedAlloc = addAlloc(s.cur.excludedAlloc, grossAlloc)
			s.cur.lap = s.cur.lap.Add(grossDur)
		}
		return
	}
	if w.canFinalizeClosedMetrics() {
		w.finalizeClosedMetrics()
	}
}

func (w *Window) emitOrStageActiveFrame(m *frameMetrics) {
	s := &w.metrics
	wid := w.metricWindowID()
	if s.cur.asyncSubmitted {
		if w.metricsClosing() {
			s.returnUnpresentedInput()
			s.emitFrame(wid, m, s.cur.rawStarted)
			return
		}
		entry := stagedFrameMetric{
			used:          true,
			ready:         false,
			tookCommitted: s.cur.tookCommittedInput,
			submitID:      s.cur.asyncSubmitID,
			frame:         *m,
			started:       s.cur.rawStarted,
			signal:        s.cur.frameSignal,
			task:          s.cur.task,
		}
		s.cur.task = nil
		s.enqueueStaged(wid, entry)
		s.expireStagedFeedback(w.nowForMetrics())
		s.flushReadyMetrics(wid)
		w.scheduleFeedbackExpireTimer()
		return
	}
	awaitingFeedback := !m.DiscreteFlush && w.expectsPresentationFeedback() && s.cur.inlinePresented && s.cur.inlineSubmit.submitID != 0
	var hasFeedback, feedbackDiscarded bool
	if awaitingFeedback {
		if fb, ok := s.takeEarlyFeedback(s.cur.inlineReceipt.submitID); ok {
			hasFeedback = true
			feedbackDiscarded = fb.Discarded || fb.PresentedAt.IsZero()
			applyFeedbackToFrame(m, s.cur.inlineSignal, s.cur.inlineReceipt.presentReturned, fb)
			awaitingFeedback = false
		}
	}
	if w.metricsClosing() {
		if awaitingFeedback {
			m.NoFeedback = true
		}
		s.emitFrame(wid, m, s.cur.rawStarted)
		return
	}
	if !awaitingFeedback && s.stagedCount == 0 {
		s.emitFrame(wid, m, s.cur.rawStarted)
		return
	}
	now := w.nowForMetrics()
	entry := stagedFrameMetric{
		used:              true,
		ready:             true,
		awaitingFeedback:  awaitingFeedback,
		hasFeedback:       hasFeedback,
		feedbackDiscarded: feedbackDiscarded,
		submitID:          s.cur.inlineReceipt.submitID,
		presentReturned:   s.cur.inlineReceipt.presentReturned,
		frame:             *m,
		started:           s.cur.rawStarted,
		signal:            s.cur.inlineSignal,
		task:              s.cur.task,
	}
	if awaitingFeedback {
		entry.feedbackQueuedAt = now
	} else if entry.task != nil {
		entry.task.End()
		entry.task = nil
	}
	s.cur.task = nil
	s.enqueueStaged(wid, entry)
	s.expireStagedFeedback(now)
	s.flushReadyMetrics(wid)
	w.scheduleFeedbackExpireTimer()
}

func (s *metricsState) emitFrame(windowID string, m *frameMetrics, started time.Time) {
	if s.recorder == nil {
		return
	}
	if p := s.recorder.profile; p != nil {
		p.writeFrame(windowID, m, started)
	} else {
		s.recorder.frames = append(s.recorder.frames, *m)
	}
}

func (s *metricsState) stagedAt(offset int) *stagedFrameMetric {
	idx := (s.stagedHead + offset) % len(s.staged)
	return &s.staged[idx]
}

func (s *metricsState) popHeadStaged() (stagedFrameMetric, bool) {
	if s.stagedCount == 0 {
		return stagedFrameMetric{}, false
	}
	head := s.staged[s.stagedHead]
	s.staged[s.stagedHead] = stagedFrameMetric{}
	s.stagedHead = (s.stagedHead + 1) % len(s.staged)
	s.stagedCount--
	return head, true
}

func (s *metricsState) enqueueStaged(windowID string, entry stagedFrameMetric) {
	if s.stagedCount == len(s.staged) {
		head, ok := s.popHeadStaged()
		if ok {
			if !head.ready {
				s.returnStagedUnpresentedInput(&head, false)
			} else if head.awaitingFeedback {
				if fb, found := s.takeEarlyFeedback(head.submitID); found {
					applyFeedbackToFrame(&head.frame, head.signal, head.presentReturned, fb)
					head.awaitingFeedback = false
				} else {
					head.frame.NoFeedback = true
				}
			}
			if head.task != nil {
				head.task.End()
				head.task = nil
			}
			s.emitFrame(windowID, &head.frame, head.started)
		}
	}
	tail := (s.stagedHead + s.stagedCount) % len(s.staged)
	s.staged[tail] = entry
	s.stagedCount++
}

func (s *metricsState) flushReadyMetrics(windowID string) {
	for s.stagedCount > 0 {
		head := s.stagedAt(0)
		if !head.used || !head.ready || head.awaitingFeedback {
			break
		}
		entry, _ := s.popHeadStaged()
		if entry.task != nil {
			entry.task.End()
			entry.task = nil
		}
		s.emitFrame(windowID, &entry.frame, entry.started)
	}
}

func applyFeedbackToFrame(m *frameMetrics, signal, presentReturned time.Time, fb platform.PresentationFeedback) {
	m.QueueLatency = 0
	m.HasQueueLatency = false
	m.GlassLatency = 0
	m.HasGlassLatency = false
	m.NoFeedback = false
	if fb.Discarded || fb.PresentedAt.IsZero() {
		m.NoFeedback = true
		m.Input.present(time.Time{})
		return
	}
	if !signal.IsZero() {
		if g := fb.PresentedAt.Sub(signal); g >= 0 {
			m.GlassLatency = g
			m.HasGlassLatency = true
		}
	}
	if !presentReturned.IsZero() {
		if q := fb.PresentedAt.Sub(presentReturned); q >= 0 {
			m.QueueLatency = q
			m.HasQueueLatency = true
		}
	}
	if !m.HasQueueLatency && !m.HasGlassLatency {
		m.NoFeedback = true
		m.Input.present(time.Time{})
		return
	}
	m.Input.present(fb.PresentedAt)
}

func (s *metricsState) pushEarlyFeedback(fb platform.PresentationFeedback) {
	if fb.FrameID == 0 {
		return
	}
	for i := 0; i < s.earlyCount; i++ {
		idx := (s.earlyHead + i) % len(s.earlyFeedback)
		if s.earlyFeedback[idx].FrameID == fb.FrameID {
			s.earlyFeedback[idx] = fb
			return
		}
	}
	if s.earlyCount < len(s.earlyFeedback) {
		idx := (s.earlyHead + s.earlyCount) % len(s.earlyFeedback)
		s.earlyFeedback[idx] = fb
		s.earlyCount++
		return
	}
	s.earlyFeedback[s.earlyHead] = fb
	s.earlyHead = (s.earlyHead + 1) % len(s.earlyFeedback)
}

func (s *metricsState) takeEarlyFeedback(frameID uint64) (platform.PresentationFeedback, bool) {
	for i := 0; i < s.earlyCount; i++ {
		idx := (s.earlyHead + i) % len(s.earlyFeedback)
		if s.earlyFeedback[idx].FrameID == frameID {
			fb := s.earlyFeedback[idx]
			for j := i + 1; j < s.earlyCount; j++ {
				dst := (s.earlyHead + j - 1) % len(s.earlyFeedback)
				src := (s.earlyHead + j) % len(s.earlyFeedback)
				s.earlyFeedback[dst] = s.earlyFeedback[src]
			}
			last := (s.earlyHead + s.earlyCount - 1) % len(s.earlyFeedback)
			s.earlyFeedback[last] = platform.PresentationFeedback{}
			s.earlyCount--
			return fb, true
		}
	}
	return platform.PresentationFeedback{}, false
}

func (s *metricsState) clearEarlyFeedback() {
	s.earlyFeedback = [maxEarlyFeedbackSlots]platform.PresentationFeedback{}
	s.earlyHead = 0
	s.earlyCount = 0
}

func (s *metricsState) expireStagedFeedback(now time.Time) {
	if s.stagedCount == 0 {
		return
	}
	var validCount int
	var max1, max2 uint64
	for i := 0; i < s.stagedCount; i++ {
		e := s.stagedAt(i)
		if !e.used || !e.ready || !e.hasFeedback || e.feedbackDiscarded || e.submitID == 0 {
			continue
		}
		validCount++
		if e.submitID > max1 {
			max2, max1 = max1, e.submitID
		} else if e.submitID > max2 && e.submitID < max1 {
			max2 = e.submitID
		}
	}
	for i := 0; i < s.stagedCount; i++ {
		e := s.stagedAt(i)
		if !e.used || !e.ready || !e.awaitingFeedback {
			continue
		}
		timedOut := !now.IsZero() && !e.feedbackQueuedAt.IsZero() && now.Sub(e.feedbackQueuedAt) >= feedbackWaitTimeout
		skipped := validCount >= feedbackOutOfOrderFrames && e.submitID < max2
		if timedOut || skipped {
			e.awaitingFeedback = false
			e.frame.NoFeedback = true
		}
	}
}

func (s *metricsState) findStagedByFeedbackID(frameID uint64) *stagedFrameMetric {
	for i := 0; i < s.stagedCount; i++ {
		e := s.stagedAt(i)
		if e.used && e.awaitingFeedback && e.submitID == frameID {
			return e
		}
	}
	return nil
}

func metricExpireFeedbackTimerCallback(w *Window) {
	if w != nil {
		w.metricExpireFeedback()
	}
}

func (w *Window) cancelFeedbackExpireTimer() {
	if w != nil {
		w.timers.cancelInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey)
	}
}

func (w *Window) scheduleFeedbackExpireTimer() {
	if w == nil || w.metricsClosing() {
		w.cancelFeedbackExpireTimer()
		return
	}
	s := &w.metrics
	if s.recorder == nil || s.stagedCount == 0 {
		w.cancelFeedbackExpireTimer()
		return
	}
	var earliest time.Time
	for i := 0; i < s.stagedCount; i++ {
		e := s.stagedAt(i)
		if !e.used || !e.ready || !e.awaitingFeedback || e.feedbackQueuedAt.IsZero() {
			continue
		}
		dl := e.feedbackQueuedAt.Add(feedbackWaitTimeout)
		if earliest.IsZero() || dl.Before(earliest) {
			earliest = dl
		}
	}
	if earliest.IsZero() {
		w.cancelFeedbackExpireTimer()
		return
	}
	w.timers.scheduleInternalTimer(w, internalTimerMetricsFeedback, metricsFeedbackTimerKey, earliest, 0, metricExpireFeedbackTimerCallback)
}

func (w *Window) metricPresentationFeedback(fb platform.PresentationFeedback) {
	if w == nil {
		return
	}
	s := &w.metrics
	if s.recorder != nil && s.recorder.profile != nil {
		s.recorder.profile.noteRefresh(fb.RefreshInterval)
	}
	if s.recorder == nil || fb.FrameID == 0 || w.metricsClosing() {
		return
	}
	if e := s.findStagedByFeedbackID(fb.FrameID); e != nil {
		e.hasFeedback = true
		e.feedbackDiscarded = fb.Discarded || fb.PresentedAt.IsZero()
		applyFeedbackToFrame(&e.frame, e.signal, e.presentReturned, fb)
		e.awaitingFeedback = false
	} else {
		s.pushEarlyFeedback(fb)
	}
	now := w.nowForMetrics()
	s.expireStagedFeedback(now)
	s.flushReadyMetrics(w.metricWindowID())
	w.scheduleFeedbackExpireTimer()
}

func (w *Window) metricExpireFeedback() {
	if w == nil {
		return
	}
	s := &w.metrics
	if s.recorder == nil || w.metricsClosing() {
		w.cancelFeedbackExpireTimer()
		return
	}
	s.expireStagedFeedback(w.nowForMetrics())
	s.flushReadyMetrics(w.metricWindowID())
	w.scheduleFeedbackExpireTimer()
}

func (w *Window) flushStagedForCloseOrDetach() {
	s := &w.metrics
	wid := w.metricWindowID()
	for s.stagedCount > 0 {
		head, _ := s.popHeadStaged()
		if head.used {
			if !head.ready {
				s.returnStagedUnpresentedInput(&head, false)
			} else if head.awaitingFeedback {
				if fb, ok := s.takeEarlyFeedback(head.submitID); ok {
					applyFeedbackToFrame(&head.frame, head.signal, head.presentReturned, fb)
					head.awaitingFeedback = false
				} else {
					head.frame.NoFeedback = true
				}
			}
			s.emitFrame(wid, &head.frame, head.started)
		}
		if head.task != nil {
			head.task.End()
			head.task = nil
		}
	}
}

func (w *Window) metricFinishCommittedInput() {
	if w == nil {
		return
	}
	s := &w.metrics
	if s.recorder == nil {
		return
	}
	var merged inputMetrics
	if s.pending.Input.Events > 0 {
		merged.merge(&s.pending.Input)
		s.pending.Input = inputMetrics{}
	}
	if s.committedInput.Events > 0 {
		merged.merge(&s.committedInput)
		s.committedInput = inputMetrics{}
	}
	if merged.Events == 0 {
		return
	}
	m := frameMetrics{
		Input: inputMetrics{
			Events:    merged.Events,
			Fallbacks: merged.Fallbacks,
			Wait:      merged.Wait,
			HasWait:   merged.HasWait,
		},
	}
	s.emitFrame(w.metricWindowID(), &m, time.Now())
}

func (w *Window) flushProfileRecorder() {
	if w != nil && w.metrics.recorder != nil && w.metrics.recorder.profile != nil {
		w.metrics.recorder.profile.flush()
	}
}

func (w *Window) metricsClosing() bool {
	return w.closed || w.metrics.flushPending
}

func (w *Window) canFinalizeClosedMetrics() bool {
	s := &w.metrics
	return w.metricsClosing() && s.cur.active == nil && s.input.activeDepth == 0
}

func (w *Window) finalizeClosedMetrics() {
	s := &w.metrics
	s.flushPending = false
	s.clearEarlyFeedback()
	w.cancelFeedbackExpireTimer()
	if s.recorder != nil {
		w.metricFinishCommittedInput()
		w.flushProfileRecorder()
		s.recorder = nil
	}
}

// metricFlushPending performs close phase 1: cancel timer, clear noted input
// time, count-only absorb queued & pre-flush suspended inputs, and flush staged
// frames. If an active frame is still unwinding on the stack, earlyFeedback and
// recorder are preserved for phase 2 in finishActiveFrame.
func (w *Window) metricFlushPending() {
	if w == nil {
		return
	}
	w.cancelFeedbackExpireTimer()
	s := &w.metrics
	s.input.noted = time.Time{}

	// Absorb remaining queued pending inputs and pre-flush suspended samples.
	for i := w.input.queue.head; i < len(w.input.queue.events); i++ {
		if w.input.queue.events[i].metric.valid {
			w.metricDiscardQueuedInput(w.input.queue.events[i].metric)
			w.input.queue.events[i].metric = pendingInputMetric{}
		}
	}
	for i := uint8(0); i < s.input.suspendedLen; i++ {
		if s.input.suspended[i].used {
			w.metricDiscardQueuedInput(s.input.suspended[i].sample.toPendingMetric())
			s.input.suspended[i] = suspendedInputSlot{}
		}
	}
	s.input.suspendedLen = 0

	if s.recorder == nil {
		return
	}
	s.flushPending = true
	w.flushStagedForCloseOrDetach()
	if w.canFinalizeClosedMetrics() {
		w.finalizeClosedMetrics()
	}
}

// metricDetachProfile detaches w from profile session p before p closes its
// file handles (e.g. during panic unwind). Any active frame remaining on stack
// will still end its trace region/task and zero s.cur upon unwinding.
func (w *Window) metricDetachProfile(p *profileSession) {
	if w == nil || p == nil {
		return
	}
	s := &w.metrics
	if s.recorder == nil || s.recorder.profile != p {
		return
	}
	w.cancelFeedbackExpireTimer()
	w.flushStagedForCloseOrDetach()
	if s.cur.active == nil {
		w.metricFinishCommittedInput()
	}
	s.flushPending = false
	s.clearEarlyFeedback()
	s.recorder = nil
}
