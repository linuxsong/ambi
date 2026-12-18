//go:build !ambi_metrics

package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

const frameMetricsEnabled = false

// Empty embedded state and constant-guarded hooks leave no counting, clocks,
// argument evaluation, or owner pointers in production builds.
type metricsState struct{}
type metricsOwner struct{}
type metricsHitTimer struct{}
type renderMetricsSubmit struct{}
type renderMetricsReceipt struct{}
type executorMetricsState struct{}
type frameIDSurface struct{}

func (renderMetricsSubmit) submitIDValue() uint64                  { return 0 }
func (renderMetricsReceipt) submitIDValue() uint64                 { return 0 }
func (renderMetricsSubmit) revokeReceipt() renderMetricsReceipt    { return renderMetricsReceipt{} }
func (*renderMetricsSubmit) applyAsyncPrepare(renderMetricsSubmit) {}
func (*windowRuntime) metricSubmissionInit() renderMetricsSubmit   { return renderMetricsSubmit{} }
func (*windowRuntime) metricRevokeSubmission(uint64, renderMetricsSubmit, renderOutcome) {
}
func metricBeginSurfaceFrame(any, renderMetricsSubmit) frameIDSurface { return frameIDSurface{} }
func metricEndSurfaceFrame(frameIDSurface)                            {}

func (*windowRuntime) metricCount(metricKind, int)  {}
func (*windowRuntime) metricFrameStart(bool)        {}
func (*windowRuntime) metricFrameOutput(*frame)     {}
func (*windowRuntime) metricFrameCommit(*frame)     {}
func (*windowRuntime) metricConsumeCommittedInput() {}
func (*windowRuntime) metricSubmissionRejected()    {}
func (*windowRuntime) metricFrameHandoff()          {}
func (*windowRuntime) metricHasPendingInput() bool  { return false }
func (*windowRuntime) metricResubmitStart(uint64)   {}
func (*windowRuntime) metricFrameEnd()              {}
func (*windowRuntime) metricLap(framePhase)         {}
func (*metricsOwner) metricBind(*windowRuntime)     {}
func (*metricsOwner) metricCount(metricKind, int)   {}
func (*metricsOwner) metricHitStart() metricsHitTimer {
	return metricsHitTimer{}
}
func (metricsHitTimer) candidate() {}
func (metricsHitTimer) finish()    {}

func (*windowRuntime) metricFallback(repaintFallback)   {}
func (*windowRuntime) metricPaintBlocked()              {}
func (*windowRuntime) metricStyleFallback(Style, Style) {}
func (*windowRuntime) metricColorRepaint()              {}
func (*metricsOwner) metricHazard(repaintFallback)      {}
func (*metricsOwner) metricNodeHazards(*node)           {}

type componentMetrics struct{}

func valueCauseID(any) string                                { return "" }
func (*componentMetrics) metricValueSet(string, renderCause) {}

type viewMetrics struct{}
type metricsRun struct{}

func (metricsRun) stop() metricsRun                                           { return metricsRun{} }
func (*windowRuntime) metricCause(renderCause, string)                        {}
func (*windowRuntime) metricDirty(*viewEntry)                                 {}
func (*windowRuntime) metricWasted() bool                                     { return false }
func (*windowRuntime) metricRenderStart(*viewEntry) metricsRun                { return metricsRun{} }
func (*windowRuntime) metricRenderEnd(*viewEntry, metricsRun, bool)           {}
func (*windowRuntime) metricBuildEnd(View, Element, string, metricsRun, bool) {}
func (*windowRuntime) metricBuildStart(*viewEntry, Element, string, LayoutDirection, *Theme, bool) metricsRun {
	return metricsRun{}
}

func (*valueDomain) noteDerivedCompute(bool) {}
func (*windowRuntime) clearDerivedMetrics()  {}

type derivedDomainMetrics struct{}

func (*valueDomain) countKeySelectorMetric(keySelectorMetric, int) {}

func (*valueDomain) noteShortCircuitDerivedRequest(*derivedNode) {}

func (*valueDomain) setDerivedMetricsWindow(*windowRuntime) {}

func (*windowRuntime) metricRenderTiming() *gpu.RenderTiming { return nil }
func (*windowRuntime) metricSurfaceEnd(*gpu.RenderTiming, uint64, time.Time, error) {
}
func (*windowRuntime) renderMeasuredSurface(*scene.Scene, *gpu.RenderTiming) error { return nil }

func (*metricsState) setFrameSignal(time.Time)   {}
func (*metricsState) takeFrameSignal() time.Time { return time.Time{} }

func (*windowRuntime) metricPrepareAsyncSubmit() renderMetricsSubmit       { return renderMetricsSubmit{} }
func (*windowRuntime) metricMarkAsyncSubmission(uint64, uint64, time.Time) {}
func (*windowRuntime) metricFrameReceipt(uint64, uint64, renderOutcome, renderMetricsReceipt) firstFrameStartupMetrics {
	return firstFrameStartupMetrics{}
}
func (*windowRuntime) metricInlineReceipt(*gpu.RenderTiming, renderMetricsSubmit, renderOutcome) renderMetricsReceipt {
	return renderMetricsReceipt{}
}
func (renderMetricsReceipt) presentTime() time.Time                             { return time.Time{} }
func (*windowRuntime) metricNoteResubmit(uint64)                                {}
func (*windowRuntime) metricFlushPending()                                      {}
func (*windowRuntime) metricCloseWindow()                                       {}
func (*windowRuntime) stopFeedbackExpireTimer()                                 {}
func (*windowRuntime) metricPresentationFeedback(platform.PresentationFeedback) {}
func (*App) finishProfile()                                                     {}
func (*threadedRenderExecutor) metricStartRender(renderMetricsSubmit, gpuSurface) time.Time {
	return time.Time{}
}
func (*threadedRenderExecutor) metricFinishRender(renderMetricsSubmit, time.Time) renderMetricsReceipt {
	return renderMetricsReceipt{}
}

// Compile-time references keeping zero-sized build-tag stub types and fields alive.
var _ = func(d *valueDomain, e *viewEntry, ex *threadedRenderExecutor) {
	_ = d.derivedDomainMetrics
	_ = e.viewMetrics
	_ = ex.metrics
}

func (e *threadedRenderExecutor) renderSceneMeasured(slot *renderWindowSlot, surf gpuSurface, sc *scene.Scene, hasExitGhosts bool, _ renderMetricsSubmit) error {
	return e.renderScene(slot, surf, sc, hasExitGhosts)
}
