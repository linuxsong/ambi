//go:build !ambi_metrics

package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const frameMetricsEnabled = false

// Zero-sized stubs guarantee 0 B layout overhead and zero linked symbols in
// default builds.
type metricsState struct{}
type renderMetricsSubmit struct{}
type renderMetricsReceipt struct{}
type savedActiveFrame struct{}

func (*Window) metricSetHasPresentationBinder(bool)              {}
func (*Window) metricManagedFrameBegin(time.Time, time.Duration) {}
func (*Window) metricManagedFrameEnd()                           {}
func (*Window) metricFrameBegin(bool) savedActiveFrame           { return savedActiveFrame{} }
func (*Window) metricFrameEndRestore(bool, savedActiveFrame)     {}
func (*Window) metricFrameCommit(bool)                           {}
func (*Window) metricFrameHandoff()                              {}
func (*Window) metricPipelineFinish(bool)                        {}
func (*Window) metricLap(metricPhase)                            {}
func (*Window) metricResubmitStart(uint64)                       {}
func (*Window) metricPrepareInlineSubmit(uint64, uint64, bool) renderMetricsSubmit {
	return renderMetricsSubmit{}
}
func (*Window) metricApplyInlineRenderTiming(renderMetricsReceipt) {}
func (*Window) metricInlineSurfaceSucceeded(renderMetricsReceipt)  {}
func (*Window) metricSnapshotRenderSubmit(uint64, uint64) renderMetricsSubmit {
	return renderMetricsSubmit{}
}
func (*Window) metricCommitAsyncSubmit(uint64, bool)                           {}
func (*Window) metricAsyncFramePresented(uint64, renderMetricsReceipt)         {}
func (*Window) metricAsyncFrameUnpresented(uint64, renderMetricsReceipt, bool) {}
func (*Window) metricSubmissionRejected()                                      {}
func (*Window) metricPresentationFeedback(platform.PresentationFeedback)       {}
func (*Window) metricFlushPending()                                            {}
