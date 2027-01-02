//go:build !ambi_metrics

package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

const frameMetricsEnabled = false

// Zero-sized stubs guarantee 0 B layout overhead and zero linked symbols in
// default builds.
type metricsState struct{}
type renderMetricsSubmit struct{}
type renderMetricsReceipt struct{}
type savedActiveFrame struct{}

func (*Window) metricSetHasPresentationBinder(bool)                      {}
func (*Window) metricManagedFrameBegin(time.Time, time.Duration)         {}
func (*Window) metricManagedFrameEnd()                                   {}
func (*Window) metricFrameBegin(bool) savedActiveFrame                   { return savedActiveFrame{} }
func (*Window) metricFrameEndRestore(bool, savedActiveFrame)             {}
func (*Window) metricFrameCommit(bool)                                   {}
func (*Window) metricFrameHandoff()                                      {}
func (*Window) metricPipelineFinish(bool)                                {}
func (*Window) metricLap(metricPhase)                                    {}
func (*Window) metricResubmitStart(uint64)                               {}
func (*Window) metricPreparePresentHandoff(bool)                         {}
func (*Window) metricSurfaceSucceeded(uint64, time.Time)                 {}
func (*Window) metricSubmissionRejected()                                {}
func (*Window) metricPresentationFeedback(platform.PresentationFeedback) {}
func (*Window) metricFlushPending()                                      {}

func (wh *realWindowHost) renderSurfaceWithMetrics(surf renderSurface, sc *scene.Scene, raster scene.GlyphRasterizer) (time.Time, error) {
	return time.Time{}, surf.Render(sc, raster)
}
