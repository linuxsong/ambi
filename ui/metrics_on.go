//go:build ambi_metrics

package ui

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"reflect"
	"runtime/metrics"
	"runtime/trace"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

const frameMetricsEnabled = true

const (
	feedbackWaitTimeout      = 250 * time.Millisecond
	feedbackOutOfOrderFrames = 2
	maxStagedFeedbackQueue   = 32
)

// frameMetrics describes one produceFrame attempt. Node counters count visits,
// including hidden nodes rejected at a phase's entry. Built counts fresh
// construction records; Reused counts nodes taken from an earlier frame
// (shared nodes, kept view roots and path copies). SemanticNodes counts the
// window and the nodes whose semantic output was computed, not the reused
// ones; SemanticsBuilds counts semantic tree builds.
// Restyled counts nodes of reused builds whose state style was resolved
// again (ADR-095); StyleOverlays counts the frame's style overlay entries.
// Restarts counts kept-subtree and PaintStyle restarts, excluding repaints
// that fall back directly to a full build.
// CommitStates and CommitViews count the entries commit examined for release:
// its candidates, or the whole maps when it scans them (commitLiveness).
// Output counts describe the final
// display list. Verification's independent runtime has no recorder.
type frameMetrics struct {
	Gen                                             uint64
	Produced, Repainted, Committed, DiscreteFlush   bool
	ColorRepaint                                    bool
	Fallback                                        repaintFallback
	Built, Reused, Placed, Summarized, Painted      int
	Restyled, StyleOverlays                         int
	PlaceSkipped, Rechecked                         int
	SemanticNodes, SemanticsBuilds, Computes        int
	BuildPasses, Restarts                           int
	DerivedComputes, DerivedCutoffs                 int
	HitCandidates, HitTests                         int
	CommitStates, CommitViews, CommitComponentViews int
	CommitComponents, CommitKeyed, LayoutSlots      int
	MemoSkips, MemoRebuilds                         int
	ObservedSkips, ObservedRebuilds                 int
	ObservedMutableKeyed                            int
	PaintBindings                                   int
	OutputQuads, OutputGlyphs, OutputShadows        int
	OutputImages, OutputMasks, OutputLayers         int
	OutputClips, OutputCommands                     int
	// FrameTime measures UI work through handoff, including logical commit
	// and verification when enabled.
	// HitTestTime includes input hits before produceFrame; InputHitTestTime is
	// that portion and is not included in FrameTime. For a combined diagnostic
	// fraction use HitTestTime / (FrameTime + InputHitTestTime).
	FrameTime, HitTestTime, InputHitTestTime time.Duration
	// UI phases divide FrameTime. Acquire and render are recorded separately.
	Phases [phaseCount]time.Duration
	// Latency spans the platform refresh signal through Present's return.
	// GlassLatency spans the refresh signal through hardware presentation.
	// QueueLatency spans Present's return through hardware presentation.
	Latency, GlassLatency, QueueLatency          time.Duration
	HasLatency, HasGlassLatency, HasQueueLatency bool
	// NoFeedback reports a committed frame on a presentation-feedback-capable
	// surface whose asynchronous presentation feedback was discarded or never arrived.
	NoFeedback bool
	// Input is the native input attributed to the frame (D1168).
	Input inputMetrics
	// Allocation counters are process-wide readings of runtime/metrics
	// taken outside FrameTime. The runtime counts small allocations when a
	// P's cached span is refilled, so one frame's AllocBytes and
	// AllocObjects are approximate (to about a span per size class); means
	// over many frames are reliable, and benchmarks give exact counts.
	// GCCycle is the number of completed GC cycles at the frame's end;
	// GCPauses counts the GC stop-the-world pauses (a cycle's start or end)
	// during the frame.
	AllocBytes, AllocObjects, GCCycle, GCPauses        uint64
	GPUImageUploads, GPUImageBytes, GPUImageCacheBytes uint64
	IdleImageBytes                                     uint64
}

// metricsRecorder and all its methods run on the window's UI thread. Drain
// returns value snapshots, so later input or frames cannot change old results.
// A recorder with a profile streams its frames there instead of keeping them.
type metricsRecorder struct {
	frames  []frameMetrics
	views   []viewRuns
	profile *profileSession
	samples [len(frameAllocMetrics)]metrics.Sample
}

func (r *metricsRecorder) Drain() []frameMetrics {
	frames := r.frames
	r.frames = nil
	return frames
}

// DrainViews returns the Render and Build runs of the frames recorded since
// the last call, each frame's in viewRuns order.
func (r *metricsRecorder) DrainViews() []viewRuns {
	views := r.views
	r.views = nil
	return views
}

// frameAllocMetrics are read at each frame's start and end, in frameAlloc's
// order.
var frameAllocMetrics = [...]string{
	"/gc/heap/allocs:bytes",
	"/gc/heap/allocs:objects",
	"/gc/cycles/total:gc-cycles",
	"/sched/pauses/total/gc:seconds",
}

type frameAlloc struct{ bytes, objects, gcCycles, gcPauses uint64 }

func newMetricsRecorder(p *profileSession) *metricsRecorder {
	r := &metricsRecorder{profile: p}
	for i, name := range frameAllocMetrics {
		r.samples[i].Name = name
	}
	r.readAlloc() // allocates the histogram, so frames do not
	return r
}

// readAlloc does not allocate: the histogram's counts are reused after the
// first reading.
func (r *metricsRecorder) readAlloc() frameAlloc {
	metrics.Read(r.samples[:])
	return frameAlloc{
		bytes: r.samples[0].Value.Uint64(), objects: r.samples[1].Value.Uint64(),
		gcCycles: r.samples[2].Value.Uint64(), gcPauses: histogramCount(r.samples[3].Value.Float64Histogram()),
	}
}

func histogramCount(h *metrics.Float64Histogram) uint64 {
	var n uint64
	for _, c := range h.Counts {
		n += c
	}
	return n
}

var nextPresentationSubmitID atomic.Uint64

type frameIDSurface interface {
	SetNextFrame(uint64)
}

func metricBeginSurfaceFrame(surf any, m renderMetricsSubmit) frameIDSurface {
	if m.submitID == 0 {
		return nil
	}
	fs, ok := surf.(frameIDSurface)
	if !ok {
		return nil
	}
	fs.SetNextFrame(m.submitID)
	return fs
}

func metricEndSurfaceFrame(fs frameIDSurface) {
	if fs != nil {
		fs.SetNextFrame(0)
	}
}

type renderMetricsSubmit struct {
	submitID uint64
	measure  bool
	traceCtx context.Context
}

func (m renderMetricsSubmit) submitIDValue() uint64 { return m.submitID }

func (m renderMetricsSubmit) revokeReceipt() renderMetricsReceipt {
	return renderMetricsReceipt{submitID: m.submitID}
}

func (m *renderMetricsSubmit) applyAsyncPrepare(prepared renderMetricsSubmit) {
	m.measure = prepared.measure
	m.traceCtx = prepared.traceCtx
}

func (w *windowRuntime) metricSubmissionInit() renderMetricsSubmit {
	if w == nil || (w.metricsState.recorder == nil && os.Getenv("AMBI_PRESENT_PROBE") == "") {
		return renderMetricsSubmit{}
	}
	return renderMetricsSubmit{submitID: nextPresentationSubmitID.Add(1)}
}

func (w *windowRuntime) metricRevokeSubmission(gen uint64, m renderMetricsSubmit, outcome renderOutcome) {
	if gen != 0 || m.submitID != 0 {
		w.metricFrameReceipt(gen, m.submitID, outcome, renderMetricsReceipt{})
	}
}

type renderMetricsReceipt struct {
	submitID           uint64
	measured           bool
	acquire            time.Duration
	render             time.Duration
	presentReturned    time.Time
	gpuImageMeasured   bool
	gpuImageUploads    uint64
	gpuImageBytes      uint64
	gpuImageCacheBytes uint64
}

func (mr renderMetricsReceipt) submitIDValue() uint64 { return mr.submitID }

func (mr renderMetricsReceipt) presentTime() time.Time { return mr.presentReturned }

func (*windowRuntime) metricInlineReceipt(timing *gpu.RenderTiming, sub renderMetricsSubmit, outcome renderOutcome) renderMetricsReceipt {
	rec := renderMetricsReceipt{submitID: sub.submitID}
	if timing != nil && outcome == renderPresented {
		rec.presentReturned = timing.PresentReturned
	}
	return rec
}

type executorMetricsState struct {
	timing        gpu.RenderTiming
	imageGPU      imageGPUStatsReader
	imageGPUStart imageGPUStats
}

type stagedFrameMetric struct {
	used              bool
	ready             bool
	awaiting          bool
	expectsFeedback   bool
	awaitingFeedback  bool
	hasFeedback       bool
	feedbackDiscarded bool
	submitID          uint64
	feedbackAt        time.Time
	presentReturned   time.Time
	feedbackQueuedAt  time.Time
	frame             frameMetrics
	started           time.Time
	signal            time.Time
	task              *trace.Task
}

func (e *stagedFrameMetric) feedbackKey() uint64 {
	if e.submitID != 0 {
		return e.submitID
	}
	return e.frame.Gen
}

// metricsState keeps the frame being recorded in place: a frame allocates
// nothing for its metrics, which a profile would otherwise count.
type imageGPUStats struct {
	uploads, bytes, cacheBytes uint64
}

type imageGPUStatsReader interface {
	imageGPUStats() imageGPUStats
}

type metricsState struct {
	recorder               *metricsRecorder
	pending                frameMetrics
	committedInput         inputMetrics // discrete-flushed inputs committed to w.presented, awaiting final submit
	frame                  frameMetrics
	active                 *frameMetrics // &frame while a frame is recorded
	started                time.Time
	lap                    time.Time
	handedOff              bool
	allocStart             frameAlloc
	imageGPU               imageGPUStatsReader
	imageGPUStart          imageGPUStats
	region                 *trace.Region // slow-frame tracing only
	task                   *trace.Task
	taskCtx                context.Context
	renderTiming           gpu.RenderTiming
	frameSignal            time.Time
	asyncSubmitted         bool
	asyncGen               uint64
	asyncSubmitID          uint64
	asyncSignal            time.Time
	inlineSignal           time.Time
	inlinePresentReturned  time.Time
	inlinePresented        bool
	inlineSubmitID         uint64
	earlyFeedback          [8]platform.PresentationFeedback
	earlyFeedbackHead      int
	earlyFeedbackCount     int
	staged                 [2]stagedFrameMetric
	stagedCount            int
	stagedOverflow         []stagedFrameMetric
	feedbackExpireTimer    func()
	feedbackExpireDeadline time.Time

	lastPresentedGen     uint64
	lastPresentedMetrics firstFrameStartupMetrics

	input inputState

	cause    renderCause // recorded by the invalidation in progress (invalidateBy)
	causeID  string
	wasted   bool // AMBI_PROFILE_WASTED: count wasted runs (twins, verify_notify.go)
	runs     []viewRuns
	runIndex map[viewRunsKey]int // into runs
}

// viewMetrics is what a view entry keeps for ambi_metrics: the cause of
// its last invalidation, which its next Render reports.
type viewMetrics struct {
	cause   renderCause
	causeID string
}

// A zero-value source has no creation site. Its address identifies it across
// all of its readers in this process without requiring a public name.
func valueCauseID(source any) string { return fmt.Sprintf("%p", source) }

type componentMetrics struct {
	valueID    string
	valueCause renderCause
}

func (m *componentMetrics) metricValueSet(id string, cause renderCause) {
	m.valueID, m.valueCause = id, cause
}

func (m componentMetrics) metricBuildCause(r metricsRun) metricsRun {
	if m.valueCause != causeOther || m.valueID != "" {
		r.cause, r.id = m.valueCause, m.valueID
	}
	return r
}

// viewRuns counts one frame's runs of one view's Render, or of one
// component's Build, by cause (views.csv, metricsRecorder.DrainViews).
// Wasted counts the runs whose output equals the previous output of the
// same view, or of the component built at the same place (same view,
// scope, type and order), closures aside; only AMBI_PROFILE_WASTED counts
// them. Time is spent in Render or Build alone: the views a Render embeds
// and the components it returns run later.
type viewRuns struct {
	Gen       uint64
	Component bool
	Type      reflect.Type // the view's or the component's
	Owner     reflect.Type // a component's view
	Scope     string
	Cause     renderCause
	CauseID   string
	Runs      int
	Wasted    int
	Time      time.Duration
}

type viewRunsKey struct {
	component  bool
	typ, owner reflect.Type
	scope      string
	cause      renderCause
	id         string
}

// metricsRun is a Render or Build being recorded.
type metricsRun struct {
	cause renderCause
	id    string
	start time.Time // zero when no frame is recorded
	time  time.Duration
}

func (r metricsRun) stop() metricsRun {
	if !r.start.IsZero() {
		r.time = time.Since(r.start)
	}
	return r
}

func (w *windowRuntime) metricCause(c renderCause, id string) {
	w.metricsState.cause, w.metricsState.causeID = c, id
}

func (w *windowRuntime) metricDirty(e *viewEntry) {
	e.cause, e.causeID = w.metricsState.cause, w.metricsState.causeID
}

func (w *windowRuntime) metricWasted() bool { return w.metricsState.wasted }

// metricRenderStart starts recording e's Render; it runs before Render
// clears e.dirty.
func (w *windowRuntime) metricRenderStart(e *viewEntry) metricsRun {
	r := metricsRun{cause: e.cause, id: e.causeID}
	e.cause, e.causeID = causeOther, ""
	switch {
	case e.rendered == 0:
		r.cause, r.id = causeNew, ""
	case !e.dirty:
		r.cause, r.id = causeNilOutput, ""
	}
	if w.metricsState.active != nil {
		r.start = time.Now()
	}
	return r
}

func (w *windowRuntime) metricRenderEnd(e *viewEntry, r metricsRun, wasted bool) {
	w.metricRuns(viewRunsKey{typ: reflect.TypeOf(e.view), scope: e.scope, cause: r.cause, id: r.id}, r, wasted)
}

// metricBuildStart starts recording component c's Build in view e, which
// missed the cache; it runs before Build's result replaces c's entry.
func (w *windowRuntime) metricBuildStart(e *viewEntry, c Element, scope string, direction LayoutDirection, th *Theme, cache bool) metricsRun {
	if w.metricsState.active == nil {
		return metricsRun{}
	}
	r := metricsRun{cause: causeNew}
	if !cache {
		r.cause = causeUncached
	} else if old, ok := e.comps[c]; ok {
		r.cause = causeDirection
		if old.readTheme && !themesEqual(old.theme, th) {
			r.cause = causeTheme
		}
		r = old.metricBuildCause(r)
		if old.parentOutput != e.output && e.rendered == w.gen {
			r.cause, r.id = causeOwner, ""
		} else if old.scope != scope {
			r.cause, r.id = causeScope, ""
		}
	} else if e.rendered == w.gen {
		r.cause = causeOwner
	}
	r.start = time.Now()
	return r
}

func (w *windowRuntime) metricBuildEnd(owner View, c Element, scope string, r metricsRun, wasted bool) {
	if alias, ok := c.(*componentSite); ok {
		c = alias.componentElement
	}
	w.metricRuns(viewRunsKey{component: true, typ: reflect.TypeOf(c), owner: reflect.TypeOf(owner), scope: scope, cause: r.cause, id: r.id}, r, wasted)
}

func (w *windowRuntime) metricRuns(k viewRunsKey, r metricsRun, wasted bool) {
	s := &w.metricsState
	if s.active == nil {
		return
	}
	i, ok := s.runIndex[k]
	if !ok {
		if s.runIndex == nil {
			s.runIndex = map[viewRunsKey]int{}
		}
		i = len(s.runs)
		s.runIndex[k] = i
		s.runs = append(s.runs, viewRuns{Component: k.component, Type: k.typ, Owner: k.owner, Scope: k.scope, Cause: k.cause, CauseID: k.id})
	}
	v := &s.runs[i]
	v.Runs++
	if wasted {
		v.Wasted++
	}
	v.Time += r.time
}

// compareViewRuns orders a frame's runs: views, then components, by scope,
// type, owner, cause and cause ID.
func compareViewRuns(a, b viewRuns) int {
	if a.Component != b.Component {
		if a.Component {
			return 1
		}
		return -1
	}
	return cmp.Or(strings.Compare(a.Scope, b.Scope), strings.Compare(typeName(a.Type), typeName(b.Type)),
		strings.Compare(typeName(a.Owner), typeName(b.Owner)), cmp.Compare(a.Cause, b.Cause), strings.Compare(a.CauseID, b.CauseID))
}

// metricsOwner is immutable after construction. Recording a hit on a presented
// frame changes only the runtime accumulator, never the frame or its nodes.
type metricsOwner struct {
	metricWindow  *windowRuntime
	metricHazards uint32
}

func (w *windowRuntime) enableMetrics() *metricsRecorder {
	r := newMetricsRecorder(nil)
	w.metricsState = metricsState{recorder: r}
	return r
}

// enableWasted counts the wasted runs of views and components
// (AMBI_PROFILE_WASTED), after enableMetrics or enableProfile.
func (w *windowRuntime) enableWasted() {
	w.metricsState.wasted, w.twins = true, true
}

func (o *metricsOwner) metricBind(w *windowRuntime) { o.metricWindow = w }

func (o *metricsOwner) metricCount(kind metricKind, n int) {
	if o.metricWindow != nil {
		o.metricWindow.metricCount(kind, n)
	}
}

func (w *windowRuntime) metricCount(kind metricKind, n int) {
	m := w.metricsState.active
	if m == nil {
		return
	}
	switch kind {
	case metricBuilt:
		m.Built += n
	case metricReused:
		m.Reused += n
	case metricPlaced:
		m.Placed += n
	case metricPlaceSkipped:
		m.PlaceSkipped += n
	case metricRechecked:
		m.Rechecked += n
	case metricSummarized:
		m.Summarized += n
	case metricPainted:
		m.Painted += n
	case metricSemanticNodes:
		m.SemanticNodes += n
	case metricSemanticsBuilds:
		m.SemanticsBuilds += n
	case metricComputes:
		m.Computes += n
	case metricBuildPasses:
		m.BuildPasses += n
	case metricRestarts:
		m.Restarts += n
	case metricCommitStates:
		m.CommitStates += n
	case metricCommitViews:
		m.CommitViews += n
	case metricCommitComponentViews:
		m.CommitComponentViews += n
	case metricCommitComponents:
		m.CommitComponents += n
	case metricCommitKeyed:
		m.CommitKeyed += n
	case metricLayoutSlots:
		m.LayoutSlots += n
	case metricMemoSkips:
		m.MemoSkips += n
	case metricMemoRebuilds:
		m.MemoRebuilds += n
	case metricObservedSkips:
		m.ObservedSkips += n
	case metricObservedRebuilds:
		m.ObservedRebuilds += n
	case metricObservedMutableKeyed:
		m.ObservedMutableKeyed += n
	case metricPaintBindings:
		m.PaintBindings += n
	case metricRestyled:
		m.Restyled += n
	}
}

func (w *windowRuntime) beginFrameMetrics(fallback repaintFallback) *frameMetrics {
	s := &w.metricsState
	if s.recorder == nil {
		return nil
	}
	s.frame = s.pending
	s.pending = frameMetrics{}
	m := &s.frame
	s.foldInput(m)
	m.Fallback = fallback
	s.active = m
	s.asyncSubmitted = false
	s.asyncGen = 0
	s.asyncSubmitID = 0
	s.asyncSignal = time.Time{}
	s.inlineSignal = time.Time{}
	s.inlinePresentReturned = time.Time{}
	s.inlinePresented = false
	s.inlineSubmitID = 0
	s.allocStart = s.recorder.readAlloc()
	if w.app.executor == nil || !w.app.executor.deferConfigure() {
		s.imageGPU, _ = w.surface.(imageGPUStatsReader)
		if s.imageGPU != nil {
			s.imageGPUStart = s.imageGPU.imageGPUStats()
		}
	} else {
		s.imageGPU = nil
	}
	if p := s.recorder.profile; p != nil {
		p.noteRefresh(w.display.Interval)
		if p.flight != nil {
			s.taskCtx, s.task = trace.NewTask(context.Background(), "ambi.frame")
			s.region = trace.StartRegion(s.taskCtx, "ambi.frame")
		}
	}
	s.started = time.Now()
	s.lap = s.started
	s.handedOff = false
	return m
}

func (w *windowRuntime) metricFrameStart(discreteFlush bool) {
	m := w.beginFrameMetrics(fallbackInvalidation)
	if m == nil {
		return
	}
	m.DiscreteFlush = discreteFlush
	if w.pendingPaintRequests() {
		m.Fallback = fallbackPendingRequest
	} else if p := w.presented; p == nil || p.width != w.width || p.height != w.height || p.scale != w.scale {
		m.Fallback = fallbackEnvironment
	}
	// A color tick can be routed to the full path before produceFrame when
	// its retained frame fails the safety gate. Keep that cause visible.
	if w.animOnly && !w.paintOnly && w.presented != nil && len(w.presented.colorTargets) != 0 && !w.canPaintFrame() {
		w.metricPaintBlocked()
	}
}

func (w *windowRuntime) metricFrameOutput(f *frame) {
	m := w.metricsState.active
	if m == nil || f == nil {
		return
	}
	m.Gen, m.Produced, m.Repainted = f.gen, true, f.repainted
	m.StyleOverlays = len(f.paintOverrides)
	if f.repainted {
		m.Fallback = fallbackNone
	}
	if sc := f.scene; sc != nil {
		m.OutputQuads, m.OutputGlyphs, m.OutputShadows = len(sc.Quads), len(sc.Glyphs), len(sc.Shadows)
		m.OutputImages, m.OutputMasks, m.OutputLayers = len(sc.Images), len(sc.Masks), len(sc.Layers)
		m.OutputClips, m.OutputCommands = len(sc.Clips), len(sc.Cmds)
	}
}

func (w *windowRuntime) metricFrameCommit(f *frame) {
	s := &w.metricsState
	m := s.active
	if m == nil {
		return
	}
	m.Committed = true
	if m.Input.Events > 0 {
		s.committedInput.merge(&m.Input)
		m.Input = inputMetrics{}
	}
}

func (w *windowRuntime) metricConsumeCommittedInput() {
	s := &w.metricsState
	m := s.active
	if m == nil || s.committedInput.Events == 0 {
		return
	}
	merged := s.committedInput
	merged.merge(&m.Input)
	m.Input = merged
	s.committedInput = inputMetrics{}
}

func (w *windowRuntime) metricSubmissionRejected() {
	s := &w.metricsState
	m := s.active
	if m == nil || m.Input.Events == 0 {
		return
	}
	m.Input.Continuous, m.Input.HasContinuous = 0, false
	m.Input.Discrete, m.Input.HasDiscrete = 0, false
	s.committedInput.merge(&m.Input)
	m.Input = inputMetrics{}
}

func (w *windowRuntime) metricLap(phase framePhase) {
	s := &w.metricsState
	if m := s.active; m != nil {
		now := time.Now()
		m.Phases[phase] += now.Sub(s.lap)
		s.lap = now
	}
}

func (w *windowRuntime) metricFrameHandoff() {
	s := &w.metricsState
	if m := s.active; m != nil && !s.handedOff {
		now := time.Now()
		m.Phases[phaseOther] += now.Sub(s.lap)
		m.FrameTime = now.Sub(s.started) - m.Phases[phaseAcquire] - m.Phases[phaseRender]
		m.Input.handoff(now)
		s.handedOff = true
	}
}

func (w *windowRuntime) metricHasPendingInput() bool {
	s := &w.metricsState
	return s.recorder != nil && (s.pending.Input.Events > 0 || s.committedInput.Events > 0)
}

func (w *windowRuntime) metricResubmitStart(gen uint64) {
	if m := w.beginFrameMetrics(fallbackNone); m != nil {
		w.metricNoteResubmit(gen)
		m.Gen = gen
	}
}

// metricRenderTiming keeps the sink on the window so the optional surface
// interface does not allocate a timing record on each frame.
func (w *windowRuntime) metricRenderTiming() *gpu.RenderTiming {
	s := &w.metricsState
	if s.active == nil {
		return nil
	}
	s.renderTiming = gpu.RenderTiming{Trace: s.region != nil}
	s.lap = time.Now()
	return &s.renderTiming
}

func (w *windowRuntime) renderMeasuredSurface(sc *scene.Scene, timing *gpu.RenderTiming) error {
	if surface, ok := w.surface.(interface {
		renderMeasured(*scene.Scene, scene.GlyphRasterizer, *gpu.RenderTiming) error
	}); ok {
		return surface.renderMeasured(sc, w.app.fonts, timing)
	}
	return w.surface.Render(sc, w.app.fonts)
}

// Only the Frame callback supplies a signal, immediately before produceFrame
// consumes it. A resize or later attempt must not reuse it.
func (s *metricsState) setFrameSignal(signal time.Time) { s.frameSignal = signal }

func (s *metricsState) takeFrameSignal() time.Time {
	signal := s.frameSignal
	s.frameSignal = time.Time{}
	return signal
}

func (w *windowRuntime) metricSurfaceEnd(timing *gpu.RenderTiming, submitID uint64, signal time.Time, err error) {
	w.metricLap(phaseRender)
	m := w.metricsState.active
	if m == nil {
		return
	}
	s := &w.metricsState
	s.inlineSignal = signal
	s.inlinePresentReturned = time.Time{}
	s.inlinePresented = false
	s.inlineSubmitID = submitID
	if timing != nil {
		m.Phases[phaseAcquire] += timing.Acquire
		m.Phases[phaseRender] -= timing.Acquire
		if err == nil && (m.Produced || m.Input.Events > 0) && !timing.PresentReturned.IsZero() {
			s.inlinePresentReturned = timing.PresentReturned
			s.inlinePresented = true
			if !signal.IsZero() {
				m.Latency = timing.PresentReturned.Sub(signal)
				m.HasLatency = true
			}
		}
	}
}

func (w *windowRuntime) metricNoteResubmit(gen uint64) {
	s := &w.metricsState
	if s.recorder == nil || s.recorder.profile == nil || gen == 0 {
		return
	}
	p := s.recorder.profile
	if w.id == p.firstWindow && p.firstSubmit.IsZero() {
		s.lastPresentedGen = gen
		s.lastPresentedMetrics = firstFrameStartupMetrics{started: time.Now()}
	}
}

func (w *windowRuntime) metricPrepareAsyncSubmit() renderMetricsSubmit {
	s := &w.metricsState
	if s.recorder == nil || s.active == nil {
		return renderMetricsSubmit{}
	}
	if s.region != nil {
		s.region.End()
		s.region = nil
	}
	return renderMetricsSubmit{measure: true, traceCtx: s.taskCtx}
}

func (w *windowRuntime) metricMarkAsyncSubmission(gen, submitID uint64, signal time.Time) {
	s := &w.metricsState
	if s.recorder == nil || s.active == nil {
		return
	}
	s.asyncSubmitted = true
	s.asyncGen = gen
	s.asyncSubmitID = submitID
	s.asyncSignal = signal
}

func (w *windowRuntime) metricCancelAsyncSubmit() {
	w.metricsState.asyncSubmitted = false
	w.metricsState.asyncGen = 0
	w.metricsState.asyncSubmitID = 0
	w.metricsState.asyncSignal = time.Time{}
}

func (w *windowRuntime) metricFrameEnd() {
	s := &w.metricsState
	m := s.active
	if m == nil {
		return
	}
	if !s.handedOff {
		m.Input.dropEffects()
	}
	w.metricFrameHandoff() // finalize failed builds and attempts without output
	if w.app.images != nil {
		m.IdleImageBytes = uint64(w.app.images.bytes)
	}
	if s.imageGPU != nil {
		stats := s.imageGPU.imageGPUStats()
		m.GPUImageUploads = stats.uploads - s.imageGPUStart.uploads
		m.GPUImageBytes = stats.bytes - s.imageGPUStart.bytes
		m.GPUImageCacheBytes = stats.cacheBytes
		s.imageGPU = nil
	}
	if s.region != nil {
		s.region.End()
		s.region = nil
	}
	end := s.recorder.readAlloc()
	m.AllocBytes, m.AllocObjects = end.bytes-s.allocStart.bytes, end.objects-s.allocStart.objects
	m.GCCycle, m.GCPauses = end.gcCycles, end.gcPauses-s.allocStart.gcPauses
	if len(s.runs) != 0 {
		for i := range s.runs {
			s.runs[i].Gen = m.Gen
		}
		slices.SortFunc(s.runs, compareViewRuns)
		if p := s.recorder.profile; p != nil {
			p.writeViews(w.id, s.runs, s.started)
		} else {
			s.recorder.views = append(s.recorder.views, s.runs...)
		}
		clear(s.runIndex)
		clear(s.runs) // keeps no strings or types alive
		s.runs = s.runs[:0]
	}
	expectsFeedback := !m.DiscreteFlush && w.expectsPresentationFeedback()
	if !s.asyncSubmitted && (!expectsFeedback || !s.inlinePresented || (s.inlineSubmitID == 0 && m.Gen == 0)) && s.stagedCount == 0 && len(s.stagedOverflow) == 0 {
		if s.task != nil {
			s.task.End()
			s.task = nil
			s.taskCtx = nil
		}
		s.emitFrame(w.id, m, s.started)
		s.active = nil
		s.inlineSubmitID = 0
		s.inlineSignal = time.Time{}
		s.inlinePresentReturned = time.Time{}
		s.inlinePresented = false
		return
	}
	entry := stagedFrameMetric{
		used:            true,
		ready:           !s.asyncSubmitted,
		awaiting:        s.asyncSubmitted,
		expectsFeedback: expectsFeedback,
		submitID:        s.inlineSubmitID,
		frame:           *m,
		started:         s.started,
		signal:          s.asyncSignal,
		task:            s.task,
	}
	if s.asyncSubmitted {
		entry.submitID = s.asyncSubmitID
		if s.asyncGen != 0 {
			entry.frame.Gen = s.asyncGen
		}
	}
	if !s.asyncSubmitted && expectsFeedback && s.inlinePresented && entry.feedbackKey() != 0 {
		entry.signal = s.inlineSignal
		entry.presentReturned = s.inlinePresentReturned
		if fb, ok := s.takeEarlyFeedback(entry.feedbackKey()); ok {
			recordEntryFeedback(&entry, fb)
			applyFeedbackToEntry(&entry)
		} else {
			entry.awaitingFeedback = true
			entry.feedbackQueuedAt = w.nowForMetrics()
		}
	}
	if entry.ready && entry.task != nil {
		entry.task.End()
		entry.task = nil
	}
	s.active = nil
	s.task = nil
	s.taskCtx = nil
	s.asyncSubmitted = false
	s.asyncGen = 0
	s.asyncSubmitID = 0
	s.asyncSignal = time.Time{}
	s.inlineSignal = time.Time{}
	s.inlinePresentReturned = time.Time{}
	s.inlinePresented = false
	s.inlineSubmitID = 0
	s.enqueueStaged(entry)
	s.expireStagedFeedback(w.nowForMetrics())
	s.flushReadyMetrics(w.id)
	w.scheduleFeedbackExpireTimer()
}

func (s *metricsState) emitFrame(windowID string, m *frameMetrics, started time.Time) {
	if p := s.recorder.profile; p != nil {
		p.writeFrame(windowID, m, started)
	} else {
		s.recorder.frames = append(s.recorder.frames, *m)
	}
}

func (s *metricsState) enqueueStaged(entry stagedFrameMetric) {
	if s.stagedCount < len(s.staged) {
		s.staged[s.stagedCount] = entry
		s.stagedCount++
		return
	}
	s.stagedOverflow = append(s.stagedOverflow, entry)
}

func (s *metricsState) popHeadStaged() (stagedFrameMetric, bool) {
	if s.stagedCount == 0 {
		return stagedFrameMetric{}, false
	}
	head := s.staged[0]
	if s.stagedCount == 2 {
		s.staged[0] = s.staged[1]
	} else {
		s.staged[0] = stagedFrameMetric{}
	}
	s.staged[1] = stagedFrameMetric{}
	if len(s.stagedOverflow) > 0 {
		s.staged[1] = s.stagedOverflow[0]
		copy(s.stagedOverflow, s.stagedOverflow[1:])
		s.stagedOverflow[len(s.stagedOverflow)-1] = stagedFrameMetric{}
		s.stagedOverflow = s.stagedOverflow[:len(s.stagedOverflow)-1]
	} else {
		s.stagedCount--
	}
	return head, true
}

func (s *metricsState) flushReadyMetrics(windowID string) {
	for s.stagedCount > 0 && s.staged[0].used && s.staged[0].ready && !s.staged[0].awaitingFeedback {
		head, ok := s.popHeadStaged()
		if !ok {
			break
		}
		if head.task != nil {
			head.task.End()
			head.task = nil
		}
		s.emitFrame(windowID, &head.frame, head.started)
	}
}

func (w *windowRuntime) metricFrameReceipt(gen, submitID uint64, outcome renderOutcome, mr renderMetricsReceipt) firstFrameStartupMetrics {
	s := &w.metricsState
	if s.recorder == nil || (gen == 0 && submitID == 0) {
		return firstFrameStartupMetrics{}
	}
	var presented firstFrameStartupMetrics
	apply := func(e *stagedFrameMetric) bool {
		if !e.used || !e.awaiting {
			return false
		}
		if submitID != 0 && e.submitID != 0 {
			if e.submitID != submitID {
				return false
			}
		} else if e.frame.Gen != gen {
			return false
		}
		if mr.measured {
			e.frame.Phases[phaseAcquire] += mr.acquire
			e.frame.Phases[phaseRender] += mr.render
			e.presentReturned = mr.presentReturned
			if outcome == renderPresented && (e.frame.Produced || e.frame.Input.Events > 0) && !e.signal.IsZero() && !mr.presentReturned.IsZero() {
				e.frame.Latency = mr.presentReturned.Sub(e.signal)
				e.frame.HasLatency = true
			}
			if mr.gpuImageMeasured {
				e.frame.GPUImageUploads = mr.gpuImageUploads
				e.frame.GPUImageBytes = mr.gpuImageBytes
				e.frame.GPUImageCacheBytes = mr.gpuImageCacheBytes
			}
		}
		if e.task != nil {
			e.task.End()
			e.task = nil
		}
		if outcome == renderPresented {
			presented = captureFirstFrameMetrics(e.started, &e.frame)
		}
		e.awaiting = false
		e.ready = true
		if outcome == renderPresented && (e.frame.Produced || e.frame.Input.Events > 0) && e.feedbackKey() != 0 && e.expectsFeedback {
			if !e.hasFeedback {
				if fb, ok := s.takeEarlyFeedback(e.feedbackKey()); ok {
					recordEntryFeedback(e, fb)
				}
			}
			if e.hasFeedback {
				applyFeedbackToEntry(e)
				e.awaitingFeedback = false
			} else {
				e.awaitingFeedback = true
				e.feedbackQueuedAt = w.nowForMetrics()
			}
		} else {
			e.awaitingFeedback = false
		}
		return true
	}
	matched := false
	for i := 0; i < s.stagedCount; i++ {
		if apply(&s.staged[i]) {
			matched = true
			break
		}
	}
	if !matched {
		for i := range s.stagedOverflow {
			if apply(&s.stagedOverflow[i]) {
				matched = true
				break
			}
		}
	}
	if matched {
		s.expireStagedFeedback(w.nowForMetrics())
		s.flushReadyMetrics(w.id)
		w.scheduleFeedbackExpireTimer()
	}
	return presented
}

func (w *windowRuntime) expectsPresentationFeedback() bool {
	return w != nil && w.plat != nil && w.plat.Target().Binder != nil
}

func (w *windowRuntime) nowForMetrics() time.Time {
	if w != nil && w.app != nil {
		return w.app.now()
	}
	return time.Now()
}

func recordEntryFeedback(e *stagedFrameMetric, fb platform.PresentationFeedback) {
	e.hasFeedback = true
	e.feedbackAt = fb.PresentedAt
	e.feedbackDiscarded = fb.Discarded || fb.PresentedAt.IsZero()
}

func applyFeedbackToEntry(e *stagedFrameMetric) {
	e.frame.QueueLatency = 0
	e.frame.HasQueueLatency = false
	e.frame.GlassLatency = 0
	e.frame.HasGlassLatency = false
	e.frame.NoFeedback = false
	if e.feedbackDiscarded || e.feedbackAt.IsZero() {
		e.frame.NoFeedback = true
		e.frame.Input.present(time.Time{})
		return
	}
	e.frame.Input.present(e.feedbackAt)
	if !e.signal.IsZero() {
		if g := e.feedbackAt.Sub(e.signal); g >= 0 {
			e.frame.GlassLatency = g
			e.frame.HasGlassLatency = true
		}
	}
	if !e.presentReturned.IsZero() {
		if q := e.feedbackAt.Sub(e.presentReturned); q >= 0 {
			e.frame.QueueLatency = q
			e.frame.HasQueueLatency = true
		}
	}
	if !e.frame.HasQueueLatency && !e.frame.HasGlassLatency {
		e.frame.NoFeedback = true
	}
}

func (s *metricsState) pushEarlyFeedback(fb platform.PresentationFeedback) {
	if len(s.earlyFeedback) == 0 || fb.FrameID == 0 {
		return
	}
	// Replace an existing slot for the same frame if present.
	for i := 0; i < s.earlyFeedbackCount; i++ {
		idx := (s.earlyFeedbackHead + i) % len(s.earlyFeedback)
		if s.earlyFeedback[idx].FrameID == fb.FrameID {
			s.earlyFeedback[idx] = fb
			return
		}
	}
	if s.earlyFeedbackCount < len(s.earlyFeedback) {
		idx := (s.earlyFeedbackHead + s.earlyFeedbackCount) % len(s.earlyFeedback)
		s.earlyFeedback[idx] = fb
		s.earlyFeedbackCount++
		return
	}
	s.earlyFeedback[s.earlyFeedbackHead] = fb
	s.earlyFeedbackHead = (s.earlyFeedbackHead + 1) % len(s.earlyFeedback)
}

func (s *metricsState) takeEarlyFeedback(frameID uint64) (platform.PresentationFeedback, bool) {
	for i := 0; i < s.earlyFeedbackCount; i++ {
		idx := (s.earlyFeedbackHead + i) % len(s.earlyFeedback)
		if s.earlyFeedback[idx].FrameID == frameID {
			fb := s.earlyFeedback[idx]
			for j := i + 1; j < s.earlyFeedbackCount; j++ {
				dst := (s.earlyFeedbackHead + j - 1) % len(s.earlyFeedback)
				src := (s.earlyFeedbackHead + j) % len(s.earlyFeedback)
				s.earlyFeedback[dst] = s.earlyFeedback[src]
			}
			last := (s.earlyFeedbackHead + s.earlyFeedbackCount - 1) % len(s.earlyFeedback)
			s.earlyFeedback[last] = platform.PresentationFeedback{}
			s.earlyFeedbackCount--
			return fb, true
		}
	}
	return platform.PresentationFeedback{}, false
}

func updateTopTwoFeedbackIDs(e *stagedFrameMetric, validCount, awaitingCount *int, max1, max2 *uint64) {
	if e.used && e.ready && e.awaitingFeedback {
		*awaitingCount++
	}
	if !e.used || !e.ready || !e.hasFeedback || e.feedbackDiscarded {
		return
	}
	id := e.feedbackKey()
	if id == 0 {
		return
	}
	*validCount++
	if id > *max1 {
		*max2, *max1 = *max1, id
	} else if id > *max2 && id < *max1 {
		*max2 = id
	}
}

func expireFeedbackEntry(e *stagedFrameMetric, awaitingPos *int, excess int, now time.Time, validCount int, max2 uint64) {
	if !e.used || !e.ready || !e.awaitingFeedback {
		return
	}
	timedOut := !now.IsZero() && !e.feedbackQueuedAt.IsZero() && now.Sub(e.feedbackQueuedAt) >= feedbackWaitTimeout
	skipped := validCount >= feedbackOutOfOrderFrames && e.feedbackKey() < max2
	overflowed := *awaitingPos < excess
	*awaitingPos++
	if timedOut || skipped || overflowed {
		e.awaitingFeedback = false
		e.frame.NoFeedback = true
	}
}

func (s *metricsState) expireStagedFeedback(now time.Time) {
	if s.stagedCount+len(s.stagedOverflow) == 0 {
		return
	}
	var validCount, awaitingCount, awaitingPos int
	var max1, max2 uint64
	for i := 0; i < s.stagedCount; i++ {
		updateTopTwoFeedbackIDs(&s.staged[i], &validCount, &awaitingCount, &max1, &max2)
	}
	for i := range s.stagedOverflow {
		updateTopTwoFeedbackIDs(&s.stagedOverflow[i], &validCount, &awaitingCount, &max1, &max2)
	}
	excess := max(awaitingCount-maxStagedFeedbackQueue, 0)
	for i := 0; i < s.stagedCount; i++ {
		expireFeedbackEntry(&s.staged[i], &awaitingPos, excess, now, validCount, max2)
	}
	for i := range s.stagedOverflow {
		expireFeedbackEntry(&s.stagedOverflow[i], &awaitingPos, excess, now, validCount, max2)
	}
}

func (s *metricsState) findStagedByFeedbackID(frameID uint64) *stagedFrameMetric {
	var fallback *stagedFrameMetric
	for i := 0; i < s.stagedCount; i++ {
		e := &s.staged[i]
		if e.used && e.expectsFeedback && e.feedbackKey() == frameID {
			if e.awaitingFeedback || (e.awaiting && e.expectsFeedback) {
				return e
			}
			if fallback == nil {
				fallback = e
			}
		}
	}
	for i := range s.stagedOverflow {
		e := &s.stagedOverflow[i]
		if e.used && e.expectsFeedback && e.feedbackKey() == frameID {
			if e.awaitingFeedback || (e.awaiting && e.expectsFeedback) {
				return e
			}
			if fallback == nil {
				fallback = e
			}
		}
	}
	return fallback
}

func (w *windowRuntime) stopFeedbackExpireTimer() {
	s := &w.metricsState
	if s.feedbackExpireTimer != nil {
		s.feedbackExpireTimer()
		s.feedbackExpireTimer = nil
	}
	s.feedbackExpireDeadline = time.Time{}
}

func (w *windowRuntime) scheduleFeedbackExpireTimer() {
	if w == nil || w.closed || w.app == nil {
		if w != nil {
			w.stopFeedbackExpireTimer()
		}
		return
	}
	s := &w.metricsState
	if s.recorder == nil || s.stagedCount == 0 {
		w.stopFeedbackExpireTimer()
		return
	}
	var earliest time.Time
	check := func(e *stagedFrameMetric) {
		if !e.used || !e.ready || !e.awaitingFeedback || e.feedbackQueuedAt.IsZero() {
			return
		}
		dl := e.feedbackQueuedAt.Add(feedbackWaitTimeout)
		if earliest.IsZero() || dl.Before(earliest) {
			earliest = dl
		}
	}
	for i := 0; i < s.stagedCount; i++ {
		check(&s.staged[i])
	}
	for i := range s.stagedOverflow {
		check(&s.stagedOverflow[i])
	}
	if earliest.IsZero() {
		w.stopFeedbackExpireTimer()
		return
	}
	if s.feedbackExpireTimer != nil && earliest.Equal(s.feedbackExpireDeadline) {
		return
	}
	w.stopFeedbackExpireTimer()
	now := w.nowForMetrics()
	delay := max(0, earliest.Sub(now))
	s.feedbackExpireDeadline = earliest
	s.feedbackExpireTimer = w.app.after(delay, func() {
		s.feedbackExpireTimer = nil
		s.feedbackExpireDeadline = time.Time{}
		w.metricExpireFeedback()
	})
}

func (w *windowRuntime) metricPresentationFeedback(fb platform.PresentationFeedback) {
	s := &w.metricsState
	if s.recorder == nil || fb.FrameID == 0 {
		return
	}
	if e := s.findStagedByFeedbackID(fb.FrameID); e != nil {
		if !e.expectsFeedback {
			return
		}
		recordEntryFeedback(e, fb)
		if e.ready && e.awaitingFeedback {
			applyFeedbackToEntry(e)
			e.awaitingFeedback = false
		}
	} else {
		s.pushEarlyFeedback(fb)
	}
	s.expireStagedFeedback(w.nowForMetrics())
	s.flushReadyMetrics(w.id)
	w.scheduleFeedbackExpireTimer()
}

func (w *windowRuntime) metricExpireFeedback() {
	s := &w.metricsState
	if s.recorder == nil || w.closed {
		w.stopFeedbackExpireTimer()
		return
	}
	s.expireStagedFeedback(w.nowForMetrics())
	s.flushReadyMetrics(w.id)
	w.scheduleFeedbackExpireTimer()
}

func (w *windowRuntime) metricFlushPending() {
	if w == nil {
		return
	}
	w.stopFeedbackExpireTimer()
	s := &w.metricsState
	if s.recorder == nil {
		return
	}
	if s.active != nil {
		s.asyncSubmitted = false
		w.metricFrameEnd()
		w.stopFeedbackExpireTimer()
	}
	for s.stagedCount > 0 {
		head, ok := s.popHeadStaged()
		if !ok {
			break
		}
		if head.task != nil {
			head.task.End()
			head.task = nil
		}
		if head.used {
			if head.awaitingFeedback {
				head.frame.NoFeedback = true
			}
			s.emitFrame(w.id, &head.frame, head.started)
		}
	}
	s.earlyFeedback = [8]platform.PresentationFeedback{}
	s.earlyFeedbackHead = 0
	s.earlyFeedbackCount = 0
}

func (w *windowRuntime) metricFinishCommittedInput() {
	if w == nil {
		return
	}
	s := &w.metricsState
	if s.recorder == nil || s.committedInput.Events == 0 {
		return
	}
	m := frameMetrics{Input: inputMetrics{
		Events:    s.committedInput.Events,
		Fallbacks: s.committedInput.Fallbacks,
		Wait:      s.committedInput.Wait,
		HasWait:   s.committedInput.HasWait,
	}}
	s.emitFrame(w.id, &m, time.Now())
	s.committedInput = inputMetrics{}
}

func (w *windowRuntime) metricCloseWindow() {
	w.metricFlushPending()
	w.metricFinishCommittedInput()
}

func (a *App) finishProfile() {
	if a == nil {
		return
	}
	a.eachRuntime(func(w *windowRuntime) {
		w.metricCloseWindow()
	})
	a.stopProfile()
}

func (e *threadedRenderExecutor) metricStartRender(m renderMetricsSubmit, surf gpuSurface) time.Time {
	if !m.measure {
		return time.Time{}
	}
	e.metrics.timing = gpu.RenderTiming{Trace: m.traceCtx != nil, TraceCtx: m.traceCtx}
	e.metrics.imageGPU, _ = surf.(imageGPUStatsReader)
	if e.metrics.imageGPU != nil {
		e.metrics.imageGPUStart = e.metrics.imageGPU.imageGPUStats()
	}
	return time.Now()
}

func (e *threadedRenderExecutor) renderSceneMeasured(slot *renderWindowSlot, surf gpuSurface, sc *scene.Scene, hasExitGhosts bool, m renderMetricsSubmit) error {
	if !m.measure {
		return e.renderScene(slot, surf, sc, hasExitGhosts)
	}
	timing := &e.metrics.timing
	return e.renderSceneWith(slot, surf, sc, hasExitGhosts, func() error {
		if ms, ok := surf.(interface {
			renderMeasured(*scene.Scene, scene.GlyphRasterizer, *gpu.RenderTiming) error
		}); ok {
			return ms.renderMeasured(sc, e.raster, timing)
		}
		return surf.Render(sc, e.raster)
	})
}

func (e *threadedRenderExecutor) metricFinishRender(m renderMetricsSubmit, start time.Time) renderMetricsReceipt {
	if !m.measure || start.IsZero() {
		return renderMetricsReceipt{submitID: m.submitID}
	}
	total := time.Since(start)
	acquire := e.metrics.timing.Acquire
	render := max(total-acquire, 0)
	rec := renderMetricsReceipt{
		submitID:        m.submitID,
		measured:        true,
		acquire:         acquire,
		render:          render,
		presentReturned: e.metrics.timing.PresentReturned,
	}
	if e.metrics.imageGPU != nil {
		stats := e.metrics.imageGPU.imageGPUStats()
		rec.gpuImageMeasured = true
		rec.gpuImageUploads = stats.uploads - e.metrics.imageGPUStart.uploads
		rec.gpuImageBytes = stats.bytes - e.metrics.imageGPUStart.bytes
		rec.gpuImageCacheBytes = stats.cacheBytes
		e.metrics.imageGPU = nil
	}
	return rec
}

// kind names the path that produced the frame, if any.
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

type metricsHitTimer struct {
	metrics *frameMetrics
	started time.Time
	input   bool
}

func (o *metricsOwner) metricHitStart() metricsHitTimer {
	w := o.metricWindow
	if w == nil || w.metricsState.recorder == nil {
		return metricsHitTimer{}
	}
	m := w.metricsState.active
	input := m == nil
	if input {
		m = &w.metricsState.pending
	}
	m.HitTests++
	return metricsHitTimer{metrics: m, started: time.Now(), input: input}
}

func (t metricsHitTimer) candidate() {
	if t.metrics != nil {
		t.metrics.HitCandidates++
	}
}

func (t metricsHitTimer) finish() {
	if t.metrics != nil {
		d := time.Since(t.started)
		t.metrics.HitTestTime += d
		if t.input {
			t.metrics.InputHitTestTime += d
		}
	}
}

func (r repaintFallback) String() string {
	switch r {
	case fallbackNone:
		return "none"
	case fallbackInvalidation:
		return "other-invalidation"
	case fallbackEnvironment:
		return "environment"
	case fallbackPendingRequest:
		return "pending-request"
	case fallbackListViewport:
		return "list-viewport"
	case fallbackFocusMoved:
		return "focus-moved"
	case fallbackImage:
		return "Image"
	case fallbackCanvas:
		return "Canvas"
	case fallbackWebView:
		return "WebView"
	case fallbackMotion:
		return "motion"
	case fallbackUnsupported:
		return "unsupported-target"
	case fallbackTextColor:
		return "text-color"
	case fallbackStyle:
		return "other-style"
	case fallbackCapacity:
		return "overlay-capacity"
	default:
		return "unknown"
	}
}

func (w *windowRuntime) metricFallback(reason repaintFallback) {
	if m := w.metricsState.active; m != nil {
		m.Fallback = reason
	}
}

func (w *windowRuntime) metricColorRepaint() {
	if m := w.metricsState.active; m != nil {
		m.ColorRepaint = true
	}
}

func (o *metricsOwner) metricHazard(reason repaintFallback) {
	o.metricHazards |= 1 << reason
}

// Retained only in diagnostic builds, this mask explains the existing global
// safety gate without adding a second node walk or changing its behavior.
func (o *metricsOwner) metricNodeHazards(n *node) {
	switch n.kind {
	case kindWebView:
		o.metricHazard(fallbackWebView)
	}
	if n.canvas != nil {
		o.metricHazard(fallbackCanvas)
	}
	if n.fading || n.style.set[0]&(sLayoutAnim|sEnter|sExit) != 0 {
		o.metricHazard(fallbackMotion)
	}
}

func (w *windowRuntime) pendingPaintRequests() bool {
	return w.focusAsked != "" || w.focusWant != "" || w.revealFocus || len(w.scrollAsk) != 0 ||
		w.refAsk.pending()
}

func (w *windowRuntime) metricPaintBlocked() {
	if w.metricsState.active == nil {
		return
	}
	f := w.presented
	switch {
	case f == nil || f.width != w.width || f.height != w.height || f.scale != w.scale:
		w.metricFallback(fallbackEnvironment)
	case w.pendingPaintRequests():
		w.metricFallback(fallbackPendingRequest)
	case len(f.colorTargets) > maxPaintOverrides:
		w.metricFallback(fallbackCapacity)
	case len(w.animViews) != 0 || w.autoScrolling() || (w.interact.dnd != nil && w.interact.dnd.active) || len(f.exitGhosts()) != 0:
		w.metricFallback(fallbackMotion)
	default:
		// Fixed priority keeps totals exclusive when a frame has several
		// hazards; fixing one gate may reveal another on the next run.
		for _, reason := range [...]repaintFallback{fallbackCanvas, fallbackWebView, fallbackMotion, fallbackUnsupported} {
			if f.metricHazards&(1<<reason) != 0 {
				w.metricFallback(reason)
				return
			}
		}
		w.metricFallback(fallbackUnsupported)
	}
}

func (w *windowRuntime) metricStyleFallback(a, b Style) {
	if a.textColor != b.textColor || (a.set[0]^b.set[0])&sTextColor != 0 {
		w.metricFallback(fallbackTextColor)
	} else {
		w.metricFallback(fallbackStyle)
	}
}

type derivedDomainMetrics struct {
	window      *windowRuntime
	inputWindow *windowRuntime
	keySelector *keySelectorMetrics
}

func (d *valueDomain) noteShortCircuitDerivedRequest(n *derivedNode) {
	iw := d.derivedDomainMetrics.inputWindow
	if iw == nil || !iw.metricsState.input.cur.active ||
		iw.metricsState.input.derivedRequests != iw.metricsState.input.cur.derived {
		return
	}
	if n.reachesDerivedWindow(iw) {
		iw.metricDerivedRequested()
	}
}

func (s *valueSource) anyReader(fn func(*valueReader) bool) bool {
	if s.first != nil && fn(s.first) {
		return true
	}
	for _, edge := range s.others {
		if edge.reader != nil && fn(edge.reader) {
			return true
		}
	}
	return false
}

func (n *derivedNode) reachesDerivedWindow(target *windowRuntime) bool {
	var visited map[*derivedNode]struct{}
	var walk func(*derivedNode) bool
	walk = func(cur *derivedNode) bool {
		return cur.source.anyReader(func(r *valueReader) bool {
			if r.phase != valueDerived {
				return r.w == target
			}
			next, _ := r.target.(*derivedNode)
			if next == nil || !next.source.hasReaders() {
				return false
			}
			if visited == nil {
				visited = map[*derivedNode]struct{}{n: {}}
			}
			if _, seen := visited[next]; seen {
				return false
			}
			visited[next] = struct{}{}
			return walk(next)
		})
	}
	return walk(n)
}

func (d *valueDomain) countKeySelectorMetric(metric keySelectorMetric, n int) {
	if m := d.derivedDomainMetrics.keySelector; m != nil {
		m[metric] += n
	}
}

func (d *valueDomain) setDerivedMetricsWindow(w *windowRuntime) { d.derivedDomainMetrics.window = w }

func (d *valueDomain) noteDerivedCompute(changed bool) {
	if w := d.derivedDomainMetrics.window; w != nil && w.metricsState.recorder != nil {
		m := w.metricsState.active
		if m == nil {
			m = &w.metricsState.pending
		}
		m.DerivedComputes++
		if !changed {
			m.DerivedCutoffs++
		}
	}
}

func (w *windowRuntime) clearDerivedMetrics() {
	w.metricsState.pending.DerivedComputes = 0
	w.metricsState.pending.DerivedCutoffs = 0
}
