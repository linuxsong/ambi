//go:build ambi_metrics

package ui

import (
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func (w *testGPUSurface) renderMeasured(sc *scene.Scene, r scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
	return surfaceRenderError(w.s.RenderMeasured(sc, r, timing))
}
