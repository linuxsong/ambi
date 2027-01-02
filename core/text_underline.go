package core

import (
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

const (
	wavyUnderlineHashTag  uint64  = 0x574156595f554c31 // "WAVY_UL1"
	wavyUnderlineMaxCoord float64 = (1 << 24) - paint.TileSize
	wavyUnderlineMaxSpan  float64 = 1 << 24
	wavyUnderlineRelPad   float32 = 1.0 / (1 << 20)
)

type wavyUnderlineGeometry struct {
	thickness, amplitude float64
	halfWave, halfHeight int
}

func (g wavyUnderlineGeometry) period() int {
	return 2 * g.halfWave
}

func (g wavyUnderlineGeometry) stripWidth() int {
	p := g.period()
	if p <= paint.TileSize {
		return (paint.TileSize / p) * p
	}
	return p
}

func (g wavyUnderlineGeometry) stripHeight() int {
	return 2 * g.halfHeight
}

type wavyUnderlineInkOffsets struct {
	top, bottom, side float32
}

func normalizedWavyFontSize(rawFontSize, textScale, layoutScale float32) (float32, bool) {
	raw := rawFontSize
	if !(raw > 0) || !isFinite(raw) {
		raw = defaultFontSize
	}
	ts := normalizeScale(textScale)
	l := normalizeScale(layoutScale)
	px64 := float64(raw) * float64(ts) * float64(l)
	if math.IsNaN(px64) || math.IsInf(px64, 0) || px64 > canvasMaxFontSize {
		px64 = canvasMaxFontSize
	}
	px64 = math.Round(px64*64) / 64
	if !(px64 > 0) || math.IsInf(px64, 0) || math.IsNaN(px64) {
		return 0, false
	}
	f := float32(px64 / float64(l))
	if !(f > 0) || !isFinite(f) || !isFinite(3*f) {
		return 0, false
	}
	return f, true
}

func wavyUnderlineGeometryFor(fontSize, scale float32) (wavyUnderlineGeometry, bool) {
	if !(fontSize > 0) || !isFinite(fontSize) || !(scale > 0) || !isFinite(scale) {
		return wavyUnderlineGeometry{}, false
	}
	f := float64(fontSize)
	s := float64(scale)
	if f*s < 2 {
		return wavyUnderlineGeometry{}, false
	}
	tL := max(1.0, f/14.0)
	aL := max(1.0, 0.85*tL)
	hL := 2.0 * tL
	sg := min(s, 512.0/tL)
	t := max(1.0/16.0, math.Round(tL*sg*16.0)/16.0)
	a := max(1.0/16.0, math.Round(aL*sg*16.0)/16.0)
	h := max(2, int(math.Round(hL*sg)))
	r := int(math.Ceil(a+t*0.5)) + 1
	return wavyUnderlineGeometry{
		thickness:  t,
		amplitude:  a,
		halfWave:   h,
		halfHeight: r,
	}, true
}

// wavyUnderlineVerticalOffsets expects a normalized fontSize returned with
// ok == true from normalizedWavyFontSize (which guarantees 3*fontSize is finite).
func wavyUnderlineVerticalOffsets(fontSize float32) wavyUnderlineInkOffsets {
	f := float64(fontSize)
	tL := max(1.0, f/14.0)
	aL := max(1.0, 0.85*tL)
	center := max(1.5, 0.12*f) + tL*0.5
	half := aL + tL*0.5
	pad := 2.0 * f
	return wavyUnderlineInkOffsets{
		top:    float32(center - half - pad),
		bottom: float32(center + half + pad),
		side:   float32(pad),
	}
}

func richWavyUnderlineOffsets(tc *textCold) (wavyUnderlineInkOffsets, bool) {
	if tc == nil || tc.rich == nil || tc.redacted {
		return wavyUnderlineInkOffsets{}, false
	}
	rc := tc.rich
	n := min(len(rc.spans), len(rc.resolved))
	if n == 0 {
		return wavyUnderlineInkOffsets{}, false
	}
	ts := tc.lastEnv.effectiveTextScale
	ls := tc.lastScale
	var out wavyUnderlineInkOffsets
	hasWavy := false
	hasAny := false
	mergeSize := func(raw float32) {
		f, ok := normalizedWavyFontSize(raw, ts, ls)
		if !ok {
			return
		}
		off := wavyUnderlineVerticalOffsets(f)
		if !hasAny {
			out = off
			hasAny = true
			return
		}
		out.top = min(out.top, off.top)
		out.bottom = max(out.bottom, off.bottom)
		out.side = max(out.side, off.side)
	}
	for i := range n {
		if rc.resolved[i].underline != UnderlineWavy {
			continue
		}
		hasWavy = true
		if rc.spans[i].size > 0 {
			mergeSize(rc.spans[i].size)
		}
	}
	if !hasWavy {
		return wavyUnderlineInkOffsets{}, false
	}
	// Include host font size whenever any wavy span exists, covering spans
	// inheriting the host size and tiny spans that quantize to zero and fall
	// back to hostFontSize during paint.
	mergeSize(tc.fontSize)
	return out, hasAny
}

func wavyUnderlineLineInk(
	line *text.Line,
	originX, baseY, invScale float32,
	offsets wavyUnderlineInkOffsets,
) Rect {
	if line == nil || !allFinite32(originX, baseY, invScale, offsets.top, offsets.bottom, offsets.side) || !(invScale > 0) {
		return Rect{}
	}
	x0 := originX + min(0, line.InkLeft, line.GlyphLeft)*invScale
	x1 := originX + max(line.Width, line.InkRight, line.GlyphRight)*invScale
	if len(line.Glyphs) > 0 {
		gx0, gx1 := glyphSliceSpanX(line.Glyphs, originX, invScale)
		x0 = min(x0, gx0)
		x1 = max(x1, gx1)
	}
	if !(x1 > x0) {
		return Rect{}
	}
	x0 -= offsets.side
	x1 += offsets.side
	y0 := baseY + offsets.top
	y1 := baseY + offsets.bottom
	rx := max(absFloat32(x0), absFloat32(x1)) * wavyUnderlineRelPad
	ry := max(absFloat32(y0), absFloat32(y1)) * wavyUnderlineRelPad
	x0 -= rx
	x1 += rx
	y0 -= ry
	y1 += ry
	w := x1 - x0
	h := y1 - y0
	if !allFinite32(x0, y0, x1, y1, w, h) || !(w > 0) || !(h > 0) {
		return Rect{}
	}
	return Rect{X: x0, Y: y0, Width: w, Height: h}
}

func plainTextWavyInkBounds(n *RenderNode, tc *textCold, baseInk Rect) Rect {
	if tc == nil || tc.rich != nil || tc.redacted || tc.para == nil || tc.underline != UnderlineWavy {
		return baseInk
	}
	f, ok := normalizedWavyFontSize(tc.fontSize, tc.lastEnv.effectiveTextScale, tc.lastScale)
	if !ok {
		return baseInk
	}
	offsets := wavyUnderlineVerticalOffsets(f)
	invScale := 1 / normalizeScale(tc.lastScale)
	contentX, contentY, availW := textContentBox(n)
	ink := baseInk
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		lineW := line.Width * invScale
		originX := contentX + alignedLineOffsetX(availW, lineW, tc.textAlign, line.RightToLeft)
		baseY := contentY + line.Baseline*invScale
		ink = ink.Union(wavyUnderlineLineInk(line, originX, baseY, invScale, offsets))
	}
	return ink
}

func floorDiv(a, b int) int {
	q := a / b
	r := a % b
	if r != 0 && (r < 0) != (b < 0) {
		q--
	}
	return q
}

func ceilDiv(a, b int) int {
	return -floorDiv(-a, b)
}

func wavyUnderlineCacheKey(g wavyUnderlineGeometry) uint64 {
	var h canvasHash
	h.word(wavyUnderlineHashTag)
	h.word(uint64(math.Round(g.thickness * 16)))
	h.word(uint64(math.Round(g.amplitude * 16)))
	h.word(uint64(g.halfWave))
	return pathKeyBit | (h.sum() & (pathKeyBit - 1))
}

func buildWavyUnderlineShape(g wavyUnderlineGeometry) (*paint.Shape, bool) {
	h := float64(g.halfWave)
	w := g.stripWidth()
	waves := w / g.halfWave
	halfWaves := waves + 4
	path := paint.NewPathCap(halfWaves+1, 2+halfWaves*6)
	cy := float64(g.halfHeight)
	dy := 4.0 * g.amplitude / 3.0
	path.MoveTo(float32(-2.0*h), float32(cy))
	for m := -2; m < waves+2; m++ {
		x0 := float64(m) * h
		ctrlY := cy + dy
		if m&1 != 0 {
			ctrlY = cy - dy
		}
		path.CubicTo(
			float32(x0+h/3.0), float32(ctrlY),
			float32(x0+2.0*h/3.0), float32(ctrlY),
			float32(x0+h), float32(cy),
		)
	}
	op := paint.Operation{
		Path:      &path,
		Transform: paint.Transform{Scale: 1},
		Stroke: &paint.StrokeStyle{
			Width: g.thickness,
			Cap:   paint.CapButt,
			Join:  paint.JoinRound,
		},
		Tolerance: flattenTolerance,
	}
	return op.Shape()
}

func (p *framePipeline) recordWavyTileRaster(c *pathCache, e *pathEntry, n int, rebuilt bool) {
	if rebuilt {
		c.outlines++
		c.gridRebuilds++
	}
	if n > 0 || rebuilt {
		if n > 0 {
			c.rasters += n
			c.tileRasters += n
			if !p.verifyOnly {
				p.counters.PathRasterizations += uint64(n)
			}
		}
		c.touchGrid(e)
		c.resize(e)
	}
}

func (p *framePipeline) paintWavyUnderline(
	sc *scene.Scene,
	phaseX, x0, x1, baseY, rawFontSize, textScale, layoutScale float32,
	col scene.Color,
) Rect {
	if p == nil || sc == nil {
		return Rect{}
	}
	xf := sc.Transform()
	if !xf.Valid() ||
		!allFinite32(phaseX, x0, x1, baseY, col.R, col.G, col.B, col.A) ||
		!(x1 > x0) || !(col.A > 0) {
		return Rect{}
	}

	f, ok := normalizedWavyFontSize(rawFontSize, textScale, layoutScale)
	if !ok {
		return Rect{}
	}
	g, ok := wavyUnderlineGeometryFor(f, xf.Scale)
	if !ok {
		return Rect{}
	}
	f64 := float64(f)
	tL := max(1.0, f64/14.0)
	yL := float64(baseY) + max(1.5, 0.12*f64)
	cyL := yL + tL*0.5
	if !finite64(yL, cyL) {
		return Rect{}
	}

	s64 := float64(xf.Scale)
	tx64 := float64(xf.X)
	ty64 := float64(xf.Y)
	pF := math.Floor(float64(phaseX)*s64 + tx64 + 0.5)
	cyF := math.Floor(cyL*s64 + ty64 + 0.5)
	leftF := math.Ceil(float64(x0)*s64 + tx64 - 0.5)
	rightF := math.Ceil(float64(x1)*s64 + tx64 - 0.5)
	rF := float64(g.halfHeight)
	topF := cyF - rF
	bottomF := cyF + rF
	if !finite64(pF, cyF, leftF, rightF, topF, bottomF) || !(rightF > leftF) || !(bottomF > topF) {
		return Rect{}
	}

	sc.SetTransform(scene.Identity)
	defer sc.SetTransform(xf)

	clip := sc.CurrentClip()
	clipRight32 := clip.X + clip.W
	clipBottom32 := clip.Y + clip.H
	if !allFinite32(clip.X, clip.Y, clip.W, clip.H, clipRight32, clipBottom32) ||
		!(clip.W > 0) || !(clip.H > 0) {
		return Rect{}
	}
	clipLeftF := math.Ceil(float64(clip.X) - 0.5)
	clipTopF := math.Ceil(float64(clip.Y) - 0.5)
	clipRightF := math.Ceil(float64(clipRight32) - 0.5)
	clipBottomF := math.Ceil(float64(clipBottom32) - 0.5)
	if !finite64(clipLeftF, clipTopF, clipRightF, clipBottomF) {
		return Rect{}
	}

	leftF = max(leftF, clipLeftF, -wavyUnderlineMaxCoord)
	rightF = min(rightF, clipRightF, wavyUnderlineMaxCoord)
	topF = max(topF, clipTopF, -wavyUnderlineMaxCoord)
	bottomF = min(bottomF, clipBottomF, wavyUnderlineMaxCoord)
	if !(rightF > leftF) || !(bottomF > topF) ||
		rightF-leftF > wavyUnderlineMaxSpan ||
		bottomF-topF > wavyUnderlineMaxSpan ||
		cyF < -wavyUnderlineMaxCoord-rF || cyF > wavyUnderlineMaxCoord+rF {
		return Rect{}
	}

	left := int(leftF)
	right := int(rightF)
	top := int(topF)
	bottom := int(bottomF)
	top0 := int(cyF - rF)

	period := g.period()
	rem := math.Mod(pF, float64(period))
	if rem < 0 {
		rem += float64(period)
	}
	q := int(math.Round(rem)) % period

	c := p.ensurePathCache()
	key := wavyUnderlineCacheKey(g)
	w := g.stripWidth()
	e := c.get(key)
	if e != nil {
		if e.tiles == nil {
			return Rect{}
		}
	} else {
		s, ok := buildWavyUnderlineShape(g)
		if !ok {
			return Rect{}
		}
		c.outlines++
		e = c.put(&pathEntry{
			key:   key,
			tiles: paint.NewTilesClipped(s, image.Rect(0, 0, w, g.stripHeight()), nil),
		})
	}

	clipRect := scene.Rect{
		X: float32(left),
		Y: float32(top),
		W: float32(right - left),
		H: float32(bottom - top),
	}
	sc.PushClip(clipRect)

	kStart := floorDiv(left-q, w)
	kEnd := ceilDiv(right-q, w)
	var origin int
	rebuild := func() (*paint.Shape, [][]paint.Pt, bool) {
		s, ok := buildWavyUnderlineShape(g)
		if !ok {
			return nil, nil, false
		}
		return s, nil, true
	}
	emit := func(i int, at image.Point, m *image.Alpha) {
		sc.AddMask(scene.Mask{
			X:     float32(origin + at.X),
			Y:     float32(top0 + at.Y),
			Src:   m,
			Key:   paint.TileKey(key, i),
			Color: col,
		})
	}
	for k := kStart; k < kEnd; k++ {
		origin = q + k*w
		localVis := image.Rect(
			max(left-origin, 0),
			top-top0,
			min(right-origin, w),
			bottom-top0,
		)
		n, rebuilt := e.tiles.DrawOrRebuild(localVis, rebuild, emit)
		p.recordWavyTileRaster(c, e, n, rebuilt)
	}

	sc.PopClip()
	return fromSceneRect(xf.InverseRect(clipRect))
}
