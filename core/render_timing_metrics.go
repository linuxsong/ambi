//go:build ambi_metrics

package core

import (
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/scene"
)

type measuredRenderSurface interface {
	RenderMeasured(sc *scene.Scene, raster scene.GlyphRasterizer, timing *gpu.RenderTiming) error
}

func renderSurfaceFrame(surf renderSurface, sc *scene.Scene, raster scene.GlyphRasterizer) error {
	if ms, ok := surf.(measuredRenderSurface); ok {
		var timing gpu.RenderTiming
		return ms.RenderMeasured(sc, raster, &timing)
	}
	return surf.Render(sc, raster)
}
