package swrender

import (
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

// intRect is a half-open integer pixel rectangle [x0, x1) x [y0, y1).
type intRect struct {
	x0, y0, x1, y1 int
}

func (r intRect) empty() bool {
	return r.x1 <= r.x0 || r.y1 <= r.y0
}

func (r intRect) intersect(o intRect) intRect {
	return intRect{
		x0: max(r.x0, o.x0),
		y0: max(r.y0, o.y0),
		x1: min(r.x1, o.x1),
		y1: min(r.y1, o.y1),
	}
}

func finite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func finite32(v float32) bool {
	return finite64(float64(v))
}

func rectHasNaN(r [4]float32) bool {
	return math.IsNaN(float64(r[0])) || math.IsNaN(float64(r[1])) ||
		math.IsNaN(float64(r[2])) || math.IsNaN(float64(r[3]))
}

func rectAllFinite(r scene.Rect) bool {
	return finite32(r.X) && finite32(r.Y) && finite32(r.W) && finite32(r.H)
}

func sanitizeNonNegFinite4(v [4]float32) [4]float32 {
	for i, x := range v {
		if !(x > 0) || math.IsInf(float64(x), 0) {
			v[i] = 0
		}
	}
	return v
}

func clamp01(v float32) float32 {
	if !(v > 0) { // maps NaN and -Inf to 0
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func clamp01f64(v float64) float64 {
	if !(v > 0) {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func unitToByte(v float32) uint8 {
	return uint8(clamp01(v)*255 + 0.5)
}

func straightToPM(c scene.Color) (r, g, b, a float32) {
	a = clamp01(c.A)
	return clamp01(c.R) * a, clamp01(c.G) * a, clamp01(c.B) * a, a
}

func straightToPM8(c scene.Color) (r, g, b, a uint8) {
	pr, pg, pb, pa := straightToPM(c)
	return unitToByte(pr), unitToByte(pg), unitToByte(pb), unitToByte(pa)
}

// computeScissor matches internal/gpu's scissorRect: it keeps exactly the
// pixels whose centers lie inside r, clamped to [0, width) x [0, height).
func computeScissor(r scene.Rect, width, height int) intRect {
	x0 := scissorBound(r.X, width)
	y0 := scissorBound(r.Y, height)
	x1 := scissorBound(r.X+r.W, width)
	y1 := scissorBound(r.Y+r.H, height)
	if x1 <= x0 || y1 <= y0 {
		return intRect{}
	}
	return intRect{x0: x0, y0: y0, x1: x1, y1: y1}
}

func scissorBound(v float32, limit int) int {
	f := math.Ceil(float64(v) - 0.5)
	if math.IsNaN(f) || f <= 0 {
		return 0
	}
	if f >= float64(limit) {
		return limit
	}
	return int(f)
}

// clampSpan converts a float64 coordinate span [minV, maxV] to a half-open
// integer pixel range [floor(minV), ceil(maxV)) clamped to [lo, hi]. It
// rejects NaN inputs so amd64 and arm64 never diverge on float-to-int casts.
func clampSpan(minV, maxV float64, lo, hi int) (int, int, bool) {
	if math.IsNaN(minV) || math.IsNaN(maxV) || lo >= hi {
		return 0, 0, false
	}
	flo := float64(lo)
	fhi := float64(hi)
	a := math.Floor(minV)
	b := math.Ceil(maxV)
	if b <= flo || a >= fhi || b <= a {
		return 0, 0, false
	}
	i0 := lo
	if a > flo {
		i0 = int(a)
	}
	i1 := hi
	if b < fhi {
		i1 = int(b)
	}
	if i1 <= i0 {
		return 0, 0, false
	}
	return i0, i1, true
}

// clampWholeOrigin converts a finite whole-pixel coordinate to int safely
// against float-to-int overflow on any architecture.
func clampWholeOrigin(v float64, minBound, maxBound int) (int, bool) {
	if !finite64(v) {
		return 0, false
	}
	if v < float64(minBound) || v > float64(maxBound) {
		return 0, false
	}
	return int(v), true
}

// blendPixelPM8 composites premultiplied 8-bit RGBA source over pix[off:off+4]
// in non-sRGB space using fixed-point SrcOver.
func blendPixelPM8(pix []byte, off int, sr, sg, sb, sa uint8) {
	if sa == 0 {
		return
	}
	if sa == 255 {
		pix[off] = sr
		pix[off+1] = sg
		pix[off+2] = sb
		pix[off+3] = 255
		return
	}
	inv := uint32(255 - sa)
	pix[off] = srcOverChan(sr, pix[off], inv)
	pix[off+1] = srcOverChan(sg, pix[off+1], inv)
	pix[off+2] = srcOverChan(sb, pix[off+2], inv)
	pix[off+3] = srcOverChan(sa, pix[off+3], inv)
}

func srcOverChan(src, dst uint8, invAlpha uint32) uint8 {
	t := uint32(dst)*invAlpha + 128
	out := uint32(src) + ((t + (t >> 8)) >> 8)
	if out > 255 {
		return 255
	}
	return uint8(out)
}

func blendPixelPMFloat(pix []byte, off int, sr, sg, sb, sa float32) {
	a8 := unitToByte(sa)
	if a8 == 0 {
		return
	}
	blendPixelPM8(pix, off, unitToByte(sr), unitToByte(sg), unitToByte(sb), a8)
}

func fillRowPM8(pix []byte, stride, y, x0, x1 int, sr, sg, sb, sa uint8) {
	if sa == 0 || x1 <= x0 {
		return
	}
	rowOff := y * stride
	if sa == 255 {
		for x := x0; x < x1; x++ {
			off := rowOff + x*4
			pix[off] = sr
			pix[off+1] = sg
			pix[off+2] = sb
			pix[off+3] = 255
		}
		return
	}
	inv := uint32(255 - sa)
	for x := x0; x < x1; x++ {
		off := rowOff + x*4
		pix[off] = srcOverChan(sr, pix[off], inv)
		pix[off+1] = srcOverChan(sg, pix[off+1], inv)
		pix[off+2] = srcOverChan(sb, pix[off+2], inv)
		pix[off+3] = srcOverChan(sa, pix[off+3], inv)
	}
}

func fillBandClear(dst *image.RGBA, y0, y1 int, sr, sg, sb, sa uint8) {
	if sr == 0 && sg == 0 && sb == 0 && sa == 0 {
		return
	}
	w := dst.Rect.Dx()
	for y := y0; y < y1; y++ {
		rowOff := y * dst.Stride
		for x := range w {
			off := rowOff + x*4
			dst.Pix[off] = sr
			dst.Pix[off+1] = sg
			dst.Pix[off+2] = sb
			dst.Pix[off+3] = sa
		}
	}
}
