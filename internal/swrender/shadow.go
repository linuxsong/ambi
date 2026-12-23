package swrender

import (
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	erfLUTMaxArg         = 4.0
	minShadowSigma       = 0.2
	shadowDownBlurMin    = 8.0
	shadowDownRadiusCoef = 6.0
	invSqrt2             = 0.7071067811865476
	sqrt2Pi              = 2.5066282746310002
)

type compiledShadow struct {
	x0, y0, x1, y1 float64
	halfX, halfY   float64
	cx, cy         float64
	sigma          float64
	invSqrt2Sigma  float64
	blur           float32
	radii          [4]float32
	hasRadii       bool
	downsample     bool
	useNineGrid    bool
	ix0, iy0       int
	ix1, iy1       int
	sr, sg, sb, sa float32
	clipHead       int32
	scissor        intRect
}

func evalErf(lut *[erfLUTSize]float32, x float64) float64 {
	if math.IsNaN(x) || x == 0 {
		return 0
	}
	neg := x < 0
	a := x
	if neg {
		a = -a
	}
	if a >= erfLUTMaxArg {
		if neg {
			return -1
		}
		return 1
	}
	f := a * (float64(erfLUTSize-1) / erfLUTMaxArg)
	i := int(f)
	if i >= erfLUTSize-1 {
		v := float64(lut[erfLUTSize-1])
		if neg {
			return -v
		}
		return v
	}
	frac := f - float64(i)
	v := float64(lut[i]) + (float64(lut[i+1])-float64(lut[i]))*frac
	if neg {
		return -v
	}
	return v
}

// spreadRadius matches GPU/CSS corner radius growth under spread.
func spreadRadius(r, spread float32) float32 {
	if spread <= 0 || r >= spread {
		return max(r+spread, 0)
	}
	q := r/spread - 1
	return r + spread*(1+q*q*q)
}

func compileShadow(sh *scene.Shadow, dx, dy float32, scissor intRect, clipHead int32, clips []compiledClipMask) (compiledShadow, intRect, bool) {
	sr, sg, sb, sa := straightToPM(sh.Color)
	if !(sa > 0) || !rectAllFinite(sh.Bounds) || !finite32(sh.Blur) || !finite32(sh.Spread) {
		return compiledShadow{}, intRect{}, false
	}
	r := sh.Bounds.Inset(-sh.Spread)
	if r.Empty() || !rectAllFinite(r) {
		return compiledShadow{}, intRect{}, false
	}
	baseR := scene.NormalizeRadii(sh.Bounds, sh.Radii)
	var spreadR [4]float32
	for i, v := range baseR {
		spreadR[i] = spreadRadius(v, sh.Spread)
	}
	spreadR = scene.NormalizeRadii(r, spreadR)
	sigma := float64(max(sh.Blur*0.5, minShadowSigma))
	if !finite64(sigma) {
		return compiledShadow{}, intRect{}, false
	}
	margin := 3*sigma + 1
	x0 := float64(r.X) + float64(dx)
	y0 := float64(r.Y) + float64(dy)
	x1 := x0 + float64(r.W)
	y1 := y0 + float64(r.H)
	sx0, sx1, okX := clampSpan(x0-margin, x1+margin, scissor.x0, scissor.x1)
	if !okX {
		return compiledShadow{}, intRect{}, false
	}
	sy0, sy1, okY := clampSpan(y0-margin, y1+margin, scissor.y0, scissor.y1)
	if !okY {
		return compiledShadow{}, intRect{}, false
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{x0 - margin, y0 - margin, x1 + margin, y1 + margin})
	if !shown {
		return compiledShadow{}, intRect{}, false
	}
	hasRadii := spreadR[0] > 0 || spreadR[1] > 0 || spreadR[2] > 0 || spreadR[3] > 0
	cs := compiledShadow{
		x0: x0, y0: y0, x1: x1, y1: y1,
		halfX: float64(r.W) * 0.5, halfY: float64(r.H) * 0.5,
		cx: x0 + float64(r.W)*0.5, cy: y0 + float64(r.H)*0.5,
		sigma:         sigma,
		invSqrt2Sigma: invSqrt2 / sigma,
		blur:          sh.Blur,
		radii:         spreadR,
		hasRadii:      hasRadii,
		sr:            sr, sg: sg, sb: sb, sa: sa,
		clipHead: reduced,
		scissor:  intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1},
	}
	initShadowSafeGrid(&cs)
	// Downsample the four safe corners of a non-degenerate 9-grid shadow only
	// when vertical blur slope is wide enough (Blur >= 8) and corner curvature
	// relative to sigma keeps 2px bilinear interpolation ripple within 3% (7 LSB).
	maxR := float64(max(max(spreadR[0], spreadR[1]), max(spreadR[2], spreadR[3])))
	cs.downsample = cs.useNineGrid && sh.Blur >= shadowDownBlurMin && maxR <= shadowDownRadiusCoef*sigma*sigma
	return cs, cs.scissor, true
}

func initShadowSafeGrid(cs *compiledShadow) {
	if !cs.hasRadii {
		return
	}
	rad3 := 3.0 * cs.sigma
	inL := cs.x0 + max(float64(cs.radii[0]), float64(cs.radii[3])) + rad3
	inR := cs.x1 - max(float64(cs.radii[1]), float64(cs.radii[2])) - rad3
	inT := cs.y0 + max(float64(cs.radii[0]), float64(cs.radii[1])) + rad3
	inB := cs.y1 - max(float64(cs.radii[3]), float64(cs.radii[2])) - rad3
	if !(inL < inR && inT < inB) {
		return
	}
	fx0 := max(math.Ceil(inL-0.5), float64(cs.scissor.x0))
	fx1 := min(math.Floor(inR-0.5)+1, float64(cs.scissor.x1))
	fy0 := max(math.Ceil(inT-0.5), float64(cs.scissor.y0))
	fy1 := min(math.Floor(inB-0.5)+1, float64(cs.scissor.y1))
	if !finite64(fx0) || !finite64(fx1) || !finite64(fy0) || !finite64(fy1) || !(fx0 < fx1 && fy0 < fy1) {
		return
	}
	ix0, ix1 := int(fx0), int(fx1)
	iy0, iy1 := int(fy0), int(fy1)
	if ix1 <= ix0 || iy1 <= iy0 {
		return
	}
	cs.useNineGrid = true
	cs.ix0, cs.ix1 = ix0, ix1
	cs.iy0, cs.iy1 = iy0, iy1
}

func rasterShadow(dst *image.RGBA, lut *[erfLUTSize]float32, sh *compiledShadow, clips []compiledClipMask, bandY0, bandY1 int, ws *bandScratch) {
	y0 := max(sh.scissor.y0, bandY0)
	y1 := min(sh.scissor.y1, bandY1)
	if y1 <= y0 || sh.scissor.x1 <= sh.scissor.x0 {
		return
	}
	if !sh.hasRadii {
		rasterShadowRectSeparable(dst, lut, sh, clips, sh.scissor.x0, y0, sh.scissor.x1, y1, ws)
		return
	}
	if !sh.useNineGrid {
		rasterRoundedShadowRegion(dst, lut, sh, clips, sh.scissor.x0, y0, sh.scissor.x1, y1, ws)
		return
	}
	// Nine non-overlapping partitions strictly constrained inside [y0, y1).
	rasterShadowRowBand(dst, lut, sh, clips, y0, min(y1, sh.iy0), true, ws)
	rasterShadowRowBand(dst, lut, sh, clips, max(y0, sh.iy0), min(y1, sh.iy1), false, ws)
	rasterShadowRowBand(dst, lut, sh, clips, max(y0, sh.iy1), y1, true, ws)
}

func rasterShadowRowBand(dst *image.RGBA, lut *[erfLUTSize]float32, sh *compiledShadow, clips []compiledClipMask, y0, y1 int, cornerRows bool, ws *bandScratch) {
	if y1 <= y0 {
		return
	}
	if cornerRows {
		rasterRoundedShadowRegion(dst, lut, sh, clips, sh.scissor.x0, y0, sh.ix0, y1, ws)
		rasterShadowRectSeparable(dst, lut, sh, clips, sh.ix0, y0, sh.ix1, y1, ws)
		rasterRoundedShadowRegion(dst, lut, sh, clips, sh.ix1, y0, sh.scissor.x1, y1, ws)
		return
	}
	rasterShadowRectSeparable(dst, lut, sh, clips, sh.scissor.x0, y0, sh.ix0, y1, ws)
	rasterShadowSolidInterior(dst, sh, clips, sh.ix0, y0, sh.ix1, y1)
	rasterShadowRectSeparable(dst, lut, sh, clips, sh.ix1, y0, sh.scissor.x1, y1, ws)
}

func rasterShadowSolidInterior(dst *image.RGBA, sh *compiledShadow, clips []compiledClipMask, x0, y0, x1, y1 int) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	if sh.clipHead < 0 {
		r8, g8, b8, a8 := unitToByte(sh.sr), unitToByte(sh.sg), unitToByte(sh.sb), unitToByte(sh.sa)
		for y := y0; y < y1; y++ {
			fillRowPM8(dst.Pix, dst.Stride, y, x0, x1, r8, g8, b8, a8)
		}
		return
	}
	for y := y0; y < y1; y++ {
		py := float32(float64(y) + 0.5)
		rowOff := y * dst.Stride
		for x := x0; x < x1; x++ {
			cov := evalClipChain(clips, sh.clipHead, float32(float64(x)+0.5), py)
			if cov > 0 {
				blendPixelPMFloat(dst.Pix, rowOff+x*4, sh.sr*cov, sh.sg*cov, sh.sb*cov, sh.sa*cov)
			}
		}
	}
}

func rasterShadowRectSeparable(dst *image.RGBA, lut *[erfLUTSize]float32, sh *compiledShadow, clips []compiledClipMask, x0, y0, x1, y1 int, ws *bandScratch) {
	spanW := x1 - x0
	if spanW <= 0 || y1 <= y0 {
		return
	}
	if cap(ws.xBuf) < spanW {
		ws.xBuf = make([]float64, spanW)
	}
	ax := ws.xBuf[:spanW]
	for i := range spanW {
		px := float64(x0+i) + 0.5
		v := 0.5 * (evalErf(lut, (px-sh.x0)*sh.invSqrt2Sigma) - evalErf(lut, (px-sh.x1)*sh.invSqrt2Sigma))
		ax[i] = clamp01f64(v)
	}
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		ay := clamp01f64(0.5 * (evalErf(lut, (py-sh.y0)*sh.invSqrt2Sigma) - evalErf(lut, (py-sh.y1)*sh.invSqrt2Sigma)))
		if ay <= 0 {
			continue
		}
		rowOff := y * dst.Stride
		py32 := float32(py)
		for i := range spanW {
			a := float32(ax[i] * ay)
			if a <= 0 {
				continue
			}
			if sh.clipHead >= 0 {
				a *= evalClipChain(clips, sh.clipHead, float32(float64(x0+i)+0.5), py32)
			}
			if a > 0 {
				blendPixelPMFloat(dst.Pix, rowOff+(x0+i)*4, sh.sr*a, sh.sg*a, sh.sb*a, sh.sa*a)
			}
		}
	}
}

func rasterRoundedShadowRegion(dst *image.RGBA, lut *[erfLUTSize]float32, sh *compiledShadow, clips []compiledClipMask, x0, y0, x1, y1 int, ws *bandScratch) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	if sh.downsample {
		rasterRoundedShadowDownsampled(dst, lut, sh, clips, x0, y0, x1, y1, ws)
		return
	}
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		py32 := float32(py)
		rowOff := y * dst.Stride
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			a := evalRoundedShadow(lut, sh, px, py)
			if a <= 0 {
				continue
			}
			if sh.clipHead >= 0 {
				a *= evalClipChain(clips, sh.clipHead, float32(px), py32)
			}
			if a > 0 {
				blendPixelPMFloat(dst.Pix, rowOff+x*4, sh.sr*a, sh.sg*a, sh.sb*a, sh.sa*a)
			}
		}
	}
}

// rasterRoundedShadowDownsampled anchors the 1/2 coarse grid to global even
// coordinates (gx = x &^ 1, gy = y &^ 1) so band boundaries produce byte-identical
// pixels regardless of worker count. Clip masks remain full-resolution.
func rasterRoundedShadowDownsampled(dst *image.RGBA, lut *[erfLUTSize]float32, sh *compiledShadow, clips []compiledClipMask, x0, y0, x1, y1 int, ws *bandScratch) {
	gx0 := x0 &^ 1
	gx1 := ((x1 - 1) &^ 1) + 2
	gy0 := y0 &^ 1
	gy1 := ((y1 - 1) &^ 1) + 2
	cw := (gx1-gx0)/2 + 1
	ch := (gy1-gy0)/2 + 1
	need := cw * ch
	if cap(ws.shadowCoarse) < need {
		ws.shadowCoarse = make([]float32, need)
	}
	coarse := ws.shadowCoarse[:need]
	for cy := range ch {
		py := float64(gy0+cy*2) + 0.5
		row := cy * cw
		for cx := range cw {
			px := float64(gx0+cx*2) + 0.5
			coarse[row+cx] = evalRoundedShadow(lut, sh, px, py)
		}
	}
	for y := y0; y < y1; y++ {
		py32 := float32(float64(y) + 0.5)
		ry := y - gy0
		iy := ry >> 1
		oddY := (ry & 1) != 0
		row0 := iy * cw
		row1 := (iy + 1) * cw
		rowOff := y * dst.Stride
		for x := x0; x < x1; x++ {
			rx := x - gx0
			ix := rx >> 1
			oddX := (rx & 1) != 0
			a := bilerpCoarse(coarse, row0, row1, ix, oddX, oddY)
			if a <= 0 {
				continue
			}
			if sh.clipHead >= 0 {
				a *= evalClipChain(clips, sh.clipHead, float32(float64(x)+0.5), py32)
			}
			if a > 0 {
				blendPixelPMFloat(dst.Pix, rowOff+x*4, sh.sr*a, sh.sg*a, sh.sb*a, sh.sa*a)
			}
		}
	}
}

func bilerpCoarse(coarse []float32, row0, row1, ix int, oddX, oddY bool) float32 {
	c00 := coarse[row0+ix]
	if !oddX && !oddY {
		return c00
	}
	if oddX && !oddY {
		return 0.5 * (c00 + coarse[row0+ix+1])
	}
	if !oddX && oddY {
		return 0.5 * (c00 + coarse[row1+ix])
	}
	return 0.25 * (c00 + coarse[row0+ix+1] + coarse[row1+ix] + coarse[row1+ix+1])
}

func evalRoundedShadow(lut *[erfLUTSize]float32, sh *compiledShadow, px, py float64) float32 {
	lx := px - sh.cx
	ly := py - sh.cy
	low := ly - sh.halfY
	high := ly + sh.halfY
	start := min(max(-3*sh.sigma, low), high)
	end := min(max(3*sh.sigma, low), high)
	step := (end - start) * 0.25
	if !(step > 0) {
		return 0
	}
	invNorm := 1.0 / (sqrt2Pi * sh.sigma)
	inv2Var := -0.5 / (sh.sigma * sh.sigma)
	var sum float64
	for i := range 4 {
		y := start + step*(float64(i)+0.5)
		g := math.Exp(y*y*inv2Var) * invNorm
		sum += shadowX(lut, lx, ly-y, sh) * g * step
	}
	return clamp01(float32(sum))
}

func shadowEdgeInset(dyTop, dyBot, rTop, rBot float64) float64 {
	if dyTop < rTop {
		d := rTop - dyTop
		return rTop - math.Sqrt(max(0, rTop*rTop-d*d))
	}
	if dyBot < rBot {
		d := rBot - dyBot
		return rBot - math.Sqrt(max(0, rBot*rBot-d*d))
	}
	return 0
}

func shadowX(lut *[erfLUTSize]float32, x, rowY float64, sh *compiledShadow) float64 {
	dyTop := rowY + sh.halfY
	dyBot := sh.halfY - rowY
	left := -sh.halfX + shadowEdgeInset(dyTop, dyBot, float64(sh.radii[0]), float64(sh.radii[3]))
	right := sh.halfX - shadowEdgeInset(dyTop, dyBot, float64(sh.radii[1]), float64(sh.radii[2]))
	if right <= left {
		return 0
	}
	return 0.5 * (evalErf(lut, (x-left)*sh.invSqrt2Sigma) - evalErf(lut, (x-right)*sh.invSqrt2Sigma))
}
