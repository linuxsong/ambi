//go:build ambi_metrics

package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/scene"
)

type measuredRenderSurface interface {
	RenderMeasured(sc *scene.Scene, raster scene.GlyphRasterizer, timing *gpu.RenderTiming) error
}

func renderSurfaceFrame(surf renderSurface, sc *scene.Scene, raster scene.GlyphRasterizer, req renderMetricsSubmit) (renderMetricsReceipt, error) {
	rec := renderMetricsReceipt{
		submitID: req.submitID,
		frameGen: req.frameGen,
	}
	if !req.measure {
		return rec, surf.Render(sc, raster)
	}
	timing := gpu.RenderTiming{
		Trace:    req.trace,
		TraceCtx: req.traceCtx,
	}
	start := time.Now()
	var err error
	if ms, ok := surf.(measuredRenderSurface); ok {
		err = ms.RenderMeasured(sc, raster, &timing)
	} else {
		err = surf.Render(sc, raster)
		if err == nil {
			timing.PresentReturned = time.Now()
		}
	}
	total := max(time.Since(start), 0)
	acq := max(timing.Acquire, 0)
	rec.acquireDur = acq
	rec.renderDur = max(total-acq, 0)
	rec.presentReturned = timing.PresentReturned
	return rec, err
}
