//go:build !ambi_metrics

package core

import "github.com/linuxsong/ambi/internal/scene"

func renderSurfaceFrame(surf renderSurface, sc *scene.Scene, raster scene.GlyphRasterizer) error {
	return surf.Render(sc, raster)
}
