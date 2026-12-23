package swrender

import (
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

type compiledQuad struct {
	x0, y0, x1, y1 float64
	w, h           float64
	cx, cy         float64
	fillR, fillG   float32
	fillB, fillA   float32
	brdR, brdG     float32
	brdB, brdA     float32
	fillR8, fillG8 uint8
	fillB8, fillA8 uint8
	radii          [4]float32
	edges          [4]float32
	hasBorder      bool
	analyticCircle bool
	hasRadii       bool
	hasPureInner   bool
	innerX0        int
	innerY0        int
	innerX1        int
	innerY1        int
	clipHead       int32
	scissor        intRect
}

func compileQuad(sc *scene.Scene, quadIdx int, dx, dy float32, scissor intRect, clipHead int32, clips []compiledClipMask) (compiledQuad, intRect, bool) {
	q := sc.Quads[quadIdx]
	if q.Bounds.Empty() || !rectAllFinite(q.Bounds) {
		return compiledQuad{}, intRect{}, false
	}
	edges, hasBorder := resolveQuadBorders(sc, quadIdx, q.BorderWidth)
	fr, fg, fb, fa := straightToPM(q.Fill)
	br, bg, bb, ba := straightToPM(q.BorderColor)
	if !(fa > 0) && (!hasBorder || !(ba > 0)) {
		return compiledQuad{}, intRect{}, false
	}
	x0 := float64(q.Bounds.X) + float64(dx)
	y0 := float64(q.Bounds.Y) + float64(dy)
	w, h := float64(q.Bounds.W), float64(q.Bounds.H)
	x1, y1 := x0+w, y0+h
	sx0, sx1, okX := clampSpan(x0-1, x1+1, scissor.x0, scissor.x1)
	if !okX {
		return compiledQuad{}, intRect{}, false
	}
	sy0, sy1, okY := clampSpan(y0-1, y1+1, scissor.y0, scissor.y1)
	if !okY {
		return compiledQuad{}, intRect{}, false
	}
	cbox := clipBox{x0 - 1, y0 - 1, x1 + 1, y1 + 1}
	reducedHead, shown := reduceClipForBox(clips, clipHead, cbox)
	if !shown {
		return compiledQuad{}, intRect{}, false
	}
	radii := scene.NormalizeRadii(q.Bounds, q.Radii)
	cq := compiledQuad{
		x0: x0, y0: y0, x1: x1, y1: y1, w: w, h: h,
		cx: x0 + w*0.5, cy: y0 + h*0.5,
		fillR: fr, fillG: fg, fillB: fb, fillA: fa,
		brdR: br, brdG: bg, brdB: bb, brdA: ba,
		fillR8: unitToByte(fr), fillG8: unitToByte(fg), fillB8: unitToByte(fb), fillA8: unitToByte(fa),
		radii:          radii,
		edges:          edges,
		hasBorder:      hasBorder,
		analyticCircle: isAnalyticCircle(q, edges, radii),
		hasRadii:       radii[0] > 0 || radii[1] > 0 || radii[2] > 0 || radii[3] > 0,
		clipHead:       reducedHead,
		scissor:        intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1},
	}
	initQuadPureInner(&cq)
	return cq, cq.scissor, true
}

func resolveQuadBorders(sc *scene.Scene, quadIdx int, uniform float32) ([4]float32, bool) {
	if raw, ok := sc.BorderWidths(quadIdx); ok {
		edges := sanitizeNonNegFinite4(raw)
		return edges, edges[0] > 0 || edges[1] > 0 || edges[2] > 0 || edges[3] > 0
	}
	if uniform > 0 && finite32(uniform) {
		return [4]float32{uniform, uniform, uniform, uniform}, true
	}
	return [4]float32{}, false
}

func isAnalyticCircle(q scene.Quad, edges, radii [4]float32) bool {
	if q.Bounds.W != q.Bounds.H || !finite32(edges[0]) {
		return false
	}
	if edges[0] != edges[1] || edges[1] != edges[2] || edges[2] != edges[3] {
		return false
	}
	r := q.Bounds.W * 0.5
	return r > 0 && radii == [4]float32{r, r, r, r}
}

func initQuadPureInner(cq *compiledQuad) {
	bTop, bRight, bBot, bLeft := float64(cq.edges[0]), float64(cq.edges[1]), float64(cq.edges[2]), float64(cq.edges[3])
	rTL, rTR, rBR, rBL := float64(cq.radii[0]), float64(cq.radii[1]), float64(cq.radii[2]), float64(cq.radii[3])
	// Conservative strictly interior region where outer == 1 and inner == 1.
	ix0 := math.Ceil(cq.x0 + max(rTL, rBL, bLeft) + 0.5)
	ix1 := math.Floor(cq.x1 - max(rTR, rBR, bRight) - 0.5)
	iy0 := math.Ceil(cq.y0 + max(rTL, rTR, bTop) + 0.5)
	iy1 := math.Floor(cq.y1 - max(rBL, rBR, bBot) - 0.5)
	if !finite64(ix0) || !finite64(ix1) || !finite64(iy0) || !finite64(iy1) || !(ix0 < ix1 && iy0 < iy1) {
		return
	}
	i0, i1, okX := clampSpan(ix0, ix1, cq.scissor.x0, cq.scissor.x1)
	j0, j1, okY := clampSpan(iy0, iy1, cq.scissor.y0, cq.scissor.y1)
	if !okX || !okY {
		return
	}
	cq.hasPureInner = true
	cq.innerX0, cq.innerX1 = i0, i1
	cq.innerY0, cq.innerY1 = j0, j1
}

func rasterQuad(dst *image.RGBA, q *compiledQuad, clips []compiledClipMask, bandY0, bandY1 int) {
	y0 := max(q.scissor.y0, bandY0)
	y1 := min(q.scissor.y1, bandY1)
	if y1 <= y0 || q.scissor.x1 <= q.scissor.x0 {
		return
	}
	if q.analyticCircle {
		rasterQuadCircle(dst, q, clips, y0, y1)
		return
	}
	rasterQuadBox(dst, q, clips, y0, y1)
}

func rasterQuadCircle(dst *image.RGBA, q *compiledQuad, clips []compiledClipMask, y0, y1 int) {
	r := q.w * 0.5
	bw := float64(q.edges[0])
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		rowOff := y * dst.Stride
		for x := q.scissor.x0; x < q.scissor.x1; x++ {
			px := float64(x) + 0.5
			outerD := circleSDF(px-q.cx, py-q.cy, r)
			outer := clamp01(float32(0.5 - outerD))
			if outer <= 0 {
				continue
			}
			inner := float32(1)
			if q.hasBorder {
				covered := float32(0)
				if r-bw > 0 {
					covered = clamp01(float32(0.5 - (outerD + bw)))
				}
				inner = min(outer, covered) / max(outer, 1e-8)
			}
			blendQuadPixel(dst.Pix, rowOff+x*4, q, clips, float32(px), float32(py), outer, inner)
		}
	}
}

func circleSDF(dx, dy, r float64) float64 {
	adx, ady := math.Abs(dx), math.Abs(dy)
	a, b := max(adx, ady), min(adx, ady)
	if a <= 0 {
		return -r
	}
	return (a - r) + (b*b)/(math.Sqrt(a*a+b*b)+a)
}

func rasterQuadBox(dst *image.RGBA, q *compiledQuad, clips []compiledClipMask, y0, y1 int) {
	for y := y0; y < y1; y++ {
		if q.hasPureInner && y >= q.innerY0 && y < q.innerY1 {
			rasterQuadOuterSpan(dst, q, clips, y, q.scissor.x0, min(q.scissor.x1, q.innerX0))
			rasterQuadInnerSpan(dst, q, clips, y, max(q.scissor.x0, q.innerX0), min(q.scissor.x1, q.innerX1))
			rasterQuadOuterSpan(dst, q, clips, y, max(q.scissor.x0, q.innerX1), q.scissor.x1)
			continue
		}
		rasterQuadOuterSpan(dst, q, clips, y, q.scissor.x0, q.scissor.x1)
	}
}

func rasterQuadInnerSpan(dst *image.RGBA, q *compiledQuad, clips []compiledClipMask, y, x0, x1 int) {
	if x1 <= x0 || !(q.fillA > 0) {
		return
	}
	if q.clipHead < 0 {
		fillRowPM8(dst.Pix, dst.Stride, y, x0, x1, q.fillR8, q.fillG8, q.fillB8, q.fillA8)
		return
	}
	py := float32(float64(y) + 0.5)
	rowOff := y * dst.Stride
	for x := x0; x < x1; x++ {
		cov := evalClipChain(clips, q.clipHead, float32(float64(x)+0.5), py)
		if cov <= 0 {
			continue
		}
		blendPixelPMFloat(dst.Pix, rowOff+x*4, q.fillR*cov, q.fillG*cov, q.fillB*cov, q.fillA*cov)
	}
}

func rasterQuadOuterSpan(dst *image.RGBA, q *compiledQuad, clips []compiledClipMask, y, x0, x1 int) {
	if x1 <= x0 {
		return
	}
	py := float64(y) + 0.5
	pty := py - q.y0
	rowOff := y * dst.Stride
	for x := x0; x < x1; x++ {
		px := float64(x) + 0.5
		ptx := px - q.x0
		outer := clamp01(float32(0.5 - sdRoundRect4(ptx, pty, q.w, q.h, q.radii)))
		if outer <= 0 {
			continue
		}
		inner := float32(1)
		if q.hasBorder {
			covered := clamp01(float32(0.5 - innerSDFLocal(ptx, pty, q.w, q.h, q.radii, q.edges)))
			inner = min(outer, covered) / max(outer, 1e-8)
		}
		blendQuadPixel(dst.Pix, rowOff+x*4, q, clips, float32(px), float32(py), outer, inner)
	}
}

func blendQuadPixel(pix []byte, off int, q *compiledQuad, clips []compiledClipMask, px, py, outer, inner float32) {
	pmR := q.brdR + (q.fillR-q.brdR)*inner
	pmG := q.brdG + (q.fillG-q.brdG)*inner
	pmB := q.brdB + (q.fillB-q.brdB)*inner
	a := q.brdA + (q.fillA-q.brdA)*inner
	cover := outer
	if q.clipHead >= 0 {
		cover *= evalClipChain(clips, q.clipHead, px, py)
	}
	if !(a*cover > 0) {
		return
	}
	blendPixelPMFloat(pix, off, pmR*cover, pmG*cover, pmB*cover, a*cover)
}
