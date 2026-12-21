//go:build ambi_metrics && ((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64))

package ui

import (
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func (w *contextSurface) renderMeasured(sc *scene.Scene, r scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
	return surfaceRenderError(w.s.RenderMeasured(sc, r, timing))
}
