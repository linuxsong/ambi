package swrender

import (
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

type compiledCoverage struct {
	x0, y0     int
	w, h       int
	pix        []byte
	sr, sg, sb float32
	sa         float32
	clipHead   int32
	scissor    intRect
}

type compiledGradMask struct {
	x0, y0   int
	w, h     int
	pix      []byte
	t0       float64
	gx, gy   float64
	opacity  float32
	c0, c1   scene.Color
	clipHead int32
	scissor  intRect
}

func glyphTone(c scene.Color) uint8 {
	lum := 0.2126*float64(clamp01(c.R)) + 0.7152*float64(clamp01(c.G)) + 0.0722*float64(clamp01(c.B))
	switch {
	case lum < 0.25:
		return 0
	case lum < 0.50:
		return 1
	case lum < 0.75:
		return 2
	default:
		return 3
	}
}

func compileGlyph(
	r *Renderer,
	fp *framePlan,
	g *scene.Glyph,
	raster scene.GlyphRasterizer,
	bucketizer scene.GlyphToneBucketizer,
	phaser scene.GlyphSubpixelPhaser,
	dx, dy float32,
	scissor intRect,
	clipHead int32,
	clips []compiledClipMask,
) (compiledCoverage, intRect, bool, error) {
	if !finite32(g.X) || !finite32(g.Y) || !(clamp01(g.Color.A) > 0) || g.Key.Size != g.Key.Size {
		return compiledCoverage{}, intRect{}, false, nil
	}
	k := g.Key
	k.Size = scene.SnapGlyphSize(g.Key.Size)
	var whole float32
	if phaser != nil && !phaser.GlyphSubpixelPhases(k.Face) {
		whole = scene.SnapGlyphWholeX(g.X)
		k.SubX = 0
	} else {
		whole, k.SubX = scene.SnapGlyphX(g.X)
	}
	if bucketizer != nil && bucketizer.GlyphToneBuckets(k.Face) {
		k.Tone = glyphTone(g.Color)
	} else {
		k.Tone = 0
	}
	e, err := r.resolveGlyph(fp, k, raster)
	if err != nil {
		return compiledCoverage{}, intRect{}, false, err
	}
	if e.empty {
		return compiledCoverage{}, intRect{}, false, nil
	}
	fx := float64(whole) + float64(dx) + float64(e.offsetX)
	fy := math.Floor(float64(g.Y)+0.5) + float64(dy) + float64(e.offsetY)
	ix, okX := clampWholeOrigin(fx)
	iy, okY := clampWholeOrigin(fy)
	if !okX || !okY {
		return compiledCoverage{}, intRect{}, false, nil
	}
	dstRect := scissor.intersect(intRect{x0: ix, y0: iy, x1: ix + e.w, y1: iy + e.h})
	if dstRect.empty() {
		return compiledCoverage{}, intRect{}, false, nil
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{fx, fy, fx + float64(e.w), fy + float64(e.h)})
	if !shown {
		return compiledCoverage{}, intRect{}, false, nil
	}
	sr, sg, sb, sa := clamp01(g.Color.R), clamp01(g.Color.G), clamp01(g.Color.B), clamp01(g.Color.A)
	return compiledCoverage{
		x0: ix, y0: iy, w: e.w, h: e.h, pix: e.pix,
		sr: sr, sg: sg, sb: sb, sa: sa,
		clipHead: reduced, scissor: dstRect,
	}, dstRect, true, nil
}

func compileMask(
	r *Renderer,
	fp *framePlan,
	m *scene.Mask,
	dx, dy float32,
	scissor intRect,
	clipHead int32,
	clips []compiledClipMask,
) (compiledCoverage, intRect, bool, error) {
	if !(clamp01(m.Color.A) > 0) || !finite32(m.X) || !finite32(m.Y) {
		return compiledCoverage{}, intRect{}, false, nil
	}
	e, ok, err := r.resolveMask(fp, m.Key, m.Src)
	if err != nil || !ok {
		return compiledCoverage{}, intRect{}, false, err
	}
	fx := math.Floor(float64(m.X)+0.5) + float64(dx)
	fy := math.Floor(float64(m.Y)+0.5) + float64(dy)
	ix, okX := clampWholeOrigin(fx)
	iy, okY := clampWholeOrigin(fy)
	if !okX || !okY {
		return compiledCoverage{}, intRect{}, false, nil
	}
	dstRect := scissor.intersect(intRect{x0: ix, y0: iy, x1: ix + e.w, y1: iy + e.h})
	if dstRect.empty() {
		return compiledCoverage{}, intRect{}, false, nil
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{fx, fy, fx + float64(e.w), fy + float64(e.h)})
	if !shown {
		return compiledCoverage{}, intRect{}, false, nil
	}
	sr, sg, sb, sa := clamp01(m.Color.R), clamp01(m.Color.G), clamp01(m.Color.B), clamp01(m.Color.A)
	return compiledCoverage{
		x0: ix, y0: iy, w: e.w, h: e.h, pix: e.pix,
		sr: sr, sg: sg, sb: sb, sa: sa,
		clipHead: reduced, scissor: dstRect,
	}, dstRect, true, nil
}

func gradMaskFinite(m *scene.GradMask) bool {
	return finite32(m.X) && finite32(m.Y) &&
		finite32(m.T0) && finite32(m.GX) && finite32(m.GY) && finite32(m.Opacity) &&
		finite32(m.C0.R) && finite32(m.C0.G) && finite32(m.C0.B) && finite32(m.C0.A) &&
		finite32(m.C1.R) && finite32(m.C1.G) && finite32(m.C1.B) && finite32(m.C1.A)
}

func compileGradMask(
	r *Renderer,
	fp *framePlan,
	m *scene.GradMask,
	dx, dy float32,
	scissor intRect,
	clipHead int32,
	clips []compiledClipMask,
) (compiledGradMask, intRect, bool, error) {
	if !(m.Opacity > 0) || !(m.C0.A > 0 || m.C1.A > 0) || !gradMaskFinite(m) {
		return compiledGradMask{}, intRect{}, false, nil
	}
	e, ok, err := r.resolveMask(fp, m.Key, m.Src)
	if err != nil || !ok {
		return compiledGradMask{}, intRect{}, false, err
	}
	fx := math.Floor(float64(m.X)+0.5) + float64(dx)
	fy := math.Floor(float64(m.Y)+0.5) + float64(dy)
	ix, okX := clampWholeOrigin(fx)
	iy, okY := clampWholeOrigin(fy)
	if !okX || !okY {
		return compiledGradMask{}, intRect{}, false, nil
	}
	dstRect := scissor.intersect(intRect{x0: ix, y0: iy, x1: ix + e.w, y1: iy + e.h})
	if dstRect.empty() {
		return compiledGradMask{}, intRect{}, false, nil
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{fx, fy, fx + float64(e.w), fy + float64(e.h)})
	if !shown {
		return compiledGradMask{}, intRect{}, false, nil
	}
	return compiledGradMask{
		x0: ix, y0: iy, w: e.w, h: e.h, pix: e.pix,
		t0: float64(m.T0), gx: float64(m.GX), gy: float64(m.GY),
		opacity: min(m.Opacity, 1),
		c0:      m.C0, c1: m.C1,
		clipHead: reduced, scissor: dstRect,
	}, dstRect, true, nil
}

func rasterCoverage(dst *image.RGBA, m *compiledCoverage, clips []compiledClipMask, bandY0, bandY1 int) {
	y0 := max(m.scissor.y0, bandY0)
	y1 := min(m.scissor.y1, bandY1)
	if y1 <= y0 || m.scissor.x1 <= m.scissor.x0 {
		return
	}
	for y := y0; y < y1; y++ {
		ly := y - m.y0
		srcRow := ly * m.w
		dstRow := y * dst.Stride
		py := float32(float64(y) + 0.5)
		for x := m.scissor.x0; x < m.scissor.x1; x++ {
			cov8 := m.pix[srcRow+(x-m.x0)]
			if cov8 == 0 {
				continue
			}
			cov := float32(cov8) / 255.0
			if m.clipHead >= 0 {
				cov *= evalClipChain(clips, m.clipHead, float32(float64(x)+0.5), py)
			}
			a := m.sa * cov
			if !(a > 0) {
				continue
			}
			blendPixelPMFloat(dst.Pix, dstRow+x*4, m.sr*a, m.sg*a, m.sb*a, a)
		}
	}
}

func rasterGradMask(dst *image.RGBA, m *compiledGradMask, clips []compiledClipMask, bandY0, bandY1 int) {
	y0 := max(m.scissor.y0, bandY0)
	y1 := min(m.scissor.y1, bandY1)
	if y1 <= y0 || m.scissor.x1 <= m.scissor.x0 {
		return
	}
	for y := y0; y < y1; y++ {
		ly := y - m.y0
		srcRow := ly * m.w
		dstRow := y * dst.Stride
		py := float32(float64(y) + 0.5)
		// Anchor t from absolute y per row (no cross-row float accumulation).
		t := m.t0 + (float64(m.scissor.x0-m.x0)+0.5)*m.gx + (float64(ly)+0.5)*m.gy
		for x := m.scissor.x0; x < m.scissor.x1; x++ {
			cov8 := m.pix[srcRow+(x-m.x0)]
			if cov8 != 0 {
				tc := float32(clamp01f64(t))
				weight := (float32(cov8) / 255.0) * m.opacity
				if m.clipHead >= 0 {
					weight *= evalClipChain(clips, m.clipHead, float32(float64(x)+0.5), py)
				}
				if weight > 0 {
					sr := (m.c0.R + (m.c1.R-m.c0.R)*tc) * weight
					sg := (m.c0.G + (m.c1.G-m.c0.G)*tc) * weight
					sb := (m.c0.B + (m.c1.B-m.c0.B)*tc) * weight
					sa := (m.c0.A + (m.c1.A-m.c0.A)*tc) * weight
					blendPixelPMFloat(dst.Pix, dstRow+x*4, sr, sg, sb, sa)
				}
			}
			t += m.gx
		}
	}
}
