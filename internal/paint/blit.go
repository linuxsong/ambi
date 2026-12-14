package paint

import (
	"encoding/binary"
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

// AffineSprite is either an 8-bit coverage mask tinted by Color (when Alpha is
// non-nil) or a premultiplied RGBA bitmap (when RGBA is non-nil), mapped from
// bitmap coordinates [0, w)×[0, h) to physical pixels by
// (px, py) = (TX + A*fx + B*fy, TY + C*fx + D*fy).
type AffineSprite struct {
	Alpha              *image.Alpha
	RGBA               *image.RGBA
	Color              scene.Color
	A, B, C, D, TX, TY float64
	// Source optionally restricts RGBA sampling to [X, X+W) x [Y, Y+H) in
	// RGBA pixel coordinates when ClampToSource is true or Source is non-empty.
	Source scene.Rect
	// ClampToSource clamps RGBA filtering to Source (or the full bitmap when
	// Source is empty) and evaluates analytic 1px edge coverage.
	ClampToSource bool
	// Nearest selects nearest-neighbor RGBA sampling instead of bilinear.
	Nearest bool
}

type spriteMap struct {
	x0, y0, x1, y1 int
	tx, ty         float64
	invA, invB     float64
	invC, invD     float64
	nx, ny         int
	sx0, sy0       float64
	sx1, sy1       float64
}

func spriteSourceBounds(sp AffineSprite, bw, bh int) (sx0, sy0, sx1, sy1 float64, ok bool) {
	if bw <= 0 || bh <= 0 {
		return 0, 0, 0, 0, false
	}
	if sp.Source == (scene.Rect{}) {
		return 0, 0, float64(bw), float64(bh), true
	}
	rx, ry, rw, rh := float64(sp.Source.X), float64(sp.Source.Y), float64(sp.Source.W), float64(sp.Source.H)
	if !finite(rx) || !finite(ry) || !finite(rw) || !finite(rh) || rw <= 0 || rh <= 0 {
		return 0, 0, 0, 0, false
	}
	sx0 = max(0, rx)
	sy0 = max(0, ry)
	sx1 = min(float64(bw), rx+rw)
	sy1 = min(float64(bh), ry+rh)
	return sx0, sy0, sx1, sy1, sx1 > sx0 && sy1 > sy0
}

func prepareSpriteMapping(sp AffineSprite, bw, bh int, r image.Rectangle) (spriteMap, bool) {
	sx0, sy0, sx1, sy1, ok := spriteSourceBounds(sp, bw, bh)
	if !ok ||
		!finite(sp.A) || !finite(sp.B) || !finite(sp.C) || !finite(sp.D) || !finite(sp.TX) || !finite(sp.TY) {
		return spriteMap{}, false
	}
	c0 := math.Hypot(sp.A, sp.C)
	c1 := math.Hypot(sp.B, sp.D)
	det := sp.A*sp.D - sp.B*sp.C
	if !(c0 > 0 && c1 > 0) || math.Abs(det) <= 1e-12*max(1.0, c0*c1) {
		return spriteMap{}, false
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, corner := range [4][2]float64{{sx0, sy0}, {sx1, sy0}, {sx1, sy1}, {sx0, sy1}} {
		px := sp.TX + sp.A*corner[0] + sp.B*corner[1]
		py := sp.TY + sp.C*corner[0] + sp.D*corner[1]
		minX, minY = min(minX, px), min(minY, py)
		maxX, maxY = max(maxX, px), max(maxY, py)
	}
	if !finite(minX) || !finite(minY) || !finite(maxX) || !finite(maxY) {
		return spriteMap{}, false
	}
	// Project the bilinear half-texel border onto each destination axis.
	// Keep a one-pixel guard when extreme minification rounds both edges together.
	padX := max(1, 0.5*math.Abs(sp.A)+0.5*math.Abs(sp.B))
	padY := max(1, 0.5*math.Abs(sp.C)+0.5*math.Abs(sp.D))
	w, h := r.Dx(), r.Dy()
	// Clamp bounds in float64 against [r.Min, r.Max] before int conversion so
	// extreme affine scales (e.g. 1e20) do not diverge between amd64 and arm64.
	fMinX, fMaxX := float64(r.Min.X), float64(r.Max.X)
	fMinY, fMaxY := float64(r.Min.Y), float64(r.Max.Y)
	x0 := max(0, int(max(fMinX, min(fMaxX, math.Floor(minX-padX))))-r.Min.X)
	y0 := max(0, int(max(fMinY, min(fMaxY, math.Floor(minY-padY))))-r.Min.Y)
	x1 := min(w, int(max(fMinX, min(fMaxX, math.Ceil(maxX+padX))))-r.Min.X)
	y1 := min(h, int(max(fMinY, min(fMaxY, math.Ceil(maxY+padY))))-r.Min.Y)
	if x0 >= x1 || y0 >= y1 {
		return spriteMap{}, false
	}
	invA, invB := sp.D/det, -sp.B/det
	invC, invD := -sp.C/det, sp.A/det
	if !finite(invA) || !finite(invB) || !finite(invC) || !finite(invD) {
		return spriteMap{}, false
	}
	nx, ny := 1, 1
	if !sp.ClampToSource {
		// When minification maps a target pixel across more than one source texel,
		// supersample across the pixel cell to prevent thin-stroke dropout.
		const maxSub = 8
		nx = clampSubsamples(math.Hypot(invA, invC), maxSub)
		ny = clampSubsamples(math.Hypot(invB, invD), maxSub)
	}
	return spriteMap{
		x0: x0, y0: y0, x1: x1, y1: y1,
		tx: sp.TX, ty: sp.TY,
		invA: invA, invB: invB, invC: invC, invD: invD,
		nx: nx, ny: ny,
		sx0: sx0, sy0: sy0, sx1: sx1, sy1: sy1,
	}, true
}

func clampSubsamples(step float64, maxSub int) int {
	if !(step > 1.05) {
		return 1
	}
	if !finite(step) {
		return maxSub
	}
	return int(max(1, min(float64(maxSub), math.Ceil(step))))
}

func sampleAlphaAt(pix []byte, stride, bw, bh, x, y int) float64 {
	if uint(x) >= uint(bw) || uint(y) >= uint(bh) {
		return 0
	}
	return float64(pix[y*stride+x]) * (1.0 / 255.0)
}

func sampleAlphaBilinear(pix []byte, stride, bw, bh int, fx, fy float64) float64 {
	gx, gy := fx-0.5, fy-0.5
	if !(gx > -1 && gx < float64(bw) && gy > -1 && gy < float64(bh)) {
		return 0
	}
	ix := int(math.Floor(gx))
	iy := int(math.Floor(gy))
	wx, wy := gx-float64(ix), gy-float64(iy)
	v00 := sampleAlphaAt(pix, stride, bw, bh, ix, iy)
	v10 := sampleAlphaAt(pix, stride, bw, bh, ix+1, iy)
	v01 := sampleAlphaAt(pix, stride, bw, bh, ix, iy+1)
	v11 := sampleAlphaAt(pix, stride, bw, bh, ix+1, iy+1)
	return (v00*(1-wx)+v10*wx)*(1-wy) + (v01*(1-wx)+v11*wx)*wy
}

func sampleAlphaPixel(pix []byte, stride, bw, bh int, m *spriteMap, pxBase, pyBase float64) float64 {
	if m.nx == 1 && m.ny == 1 {
		dx, dy := pxBase+0.5-m.tx, pyBase+0.5-m.ty
		return sampleAlphaBilinear(pix, stride, bw, bh, m.invA*dx+m.invB*dy, m.invC*dx+m.invD*dy)
	}
	var sum float64
	invNX, invNY := 1.0/float64(m.nx), 1.0/float64(m.ny)
	for sy := range m.ny {
		dy := pyBase + (float64(sy)+0.5)*invNY - m.ty
		for sx := range m.nx {
			dx := pxBase + (float64(sx)+0.5)*invNX - m.tx
			sum += sampleAlphaBilinear(pix, stride, bw, bh, m.invA*dx+m.invB*dy, m.invC*dx+m.invD*dy)
		}
	}
	return sum * invNX * invNY
}

func sampleRGBAAt(pix []byte, stride, bw, bh, x, y int) (r, g, b, a float64) {
	if uint(x) >= uint(bw) || uint(y) >= uint(bh) {
		return 0, 0, 0, 0
	}
	j := y*stride + x*4
	const unit = 1.0 / 255.0
	return float64(pix[j]) * unit, float64(pix[j+1]) * unit, float64(pix[j+2]) * unit, float64(pix[j+3]) * unit
}

func sampleRGBABilinear(pix []byte, stride, bw, bh int, fx, fy float64) (r, g, b, a float64) {
	gx, gy := fx-0.5, fy-0.5
	if !(gx > -1 && gx < float64(bw) && gy > -1 && gy < float64(bh)) {
		return 0, 0, 0, 0
	}
	ix := int(math.Floor(gx))
	iy := int(math.Floor(gy))
	wx, wy := gx-float64(ix), gy-float64(iy)
	r00, g00, b00, a00 := sampleRGBAAt(pix, stride, bw, bh, ix, iy)
	r10, g10, b10, a10 := sampleRGBAAt(pix, stride, bw, bh, ix+1, iy)
	r01, g01, b01, a01 := sampleRGBAAt(pix, stride, bw, bh, ix, iy+1)
	r11, g11, b11, a11 := sampleRGBAAt(pix, stride, bw, bh, ix+1, iy+1)
	w00, w10, w01, w11 := (1-wx)*(1-wy), wx*(1-wy), (1-wx)*wy, wx*wy
	return r00*w00 + r10*w10 + r01*w01 + r11*w11,
		g00*w00 + g10*w10 + g01*w01 + g11*w11,
		b00*w00 + b10*w10 + b01*w01 + b11*w11,
		a00*w00 + a10*w10 + a01*w01 + a11*w11
}

func clampAxisCenter(v, s0, s1 float64) float64 {
	if s1-s0 <= 1 {
		return (s0 + s1) * 0.5
	}
	lo, hi := s0+0.5, s1-0.5
	if lo > hi {
		return (lo + hi) * 0.5
	}
	return min(max(v, lo), hi)
}

func sampleRGBABilinearClamped(pix []byte, stride, bw, bh int, m *spriteMap, fx, fy float64) (r, g, b, a float64) {
	cx := clampAxisCenter(fx, m.sx0, m.sx1)
	cy := clampAxisCenter(fy, m.sy0, m.sy1)
	return sampleRGBABilinear(pix, stride, bw, bh, cx, cy)
}

func sampleRGBANearestClamped(pix []byte, stride, bw, bh int, m *spriteMap, fx, fy float64) (r, g, b, a float64) {
	minIX := max(0, min(bw-1, int(math.Floor(m.sx0))))
	minIY := max(0, min(bh-1, int(math.Floor(m.sy0))))
	maxLimX := m.sx1
	if maxLimX > m.sx0 && maxLimX == math.Trunc(maxLimX) {
		maxLimX = max(m.sx0, maxLimX-min(1e-3, (m.sx1-m.sx0)*0.25))
	}
	maxLimY := m.sy1
	if maxLimY > m.sy0 && maxLimY == math.Trunc(maxLimY) {
		maxLimY = max(m.sy0, maxLimY-min(1e-3, (m.sy1-m.sy0)*0.25))
	}
	maxIX := max(minIX, min(bw-1, int(math.Floor(maxLimX))))
	maxIY := max(minIY, min(bh-1, int(math.Floor(maxLimY))))
	ix := min(max(int(math.Floor(fx)), minIX), maxIX)
	iy := min(max(int(math.Floor(fy)), minIY), maxIY)
	return sampleRGBAAt(pix, stride, bw, bh, ix, iy)
}

func sampleRGBASourceEdge(m *spriteMap, fx, fy float64) float64 {
	rx := max(math.Hypot(m.invA, m.invB), 1e-12)
	ry := max(math.Hypot(m.invC, m.invD), 1e-12)
	dx := max(m.sx0-fx, fx-m.sx1) / rx
	dy := max(m.sy0-fy, fy-m.sy1) / ry
	dist := math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0)
	return min(1, max(0, 0.5-dist))
}

func sampleRGBAPixel(pix []byte, stride, bw, bh int, sp AffineSprite, m *spriteMap, pxBase, pyBase float64) (r, g, b, a float64) {
	if !sp.ClampToSource && !sp.Nearest {
		if m.nx == 1 && m.ny == 1 {
			dx, dy := pxBase+0.5-m.tx, pyBase+0.5-m.ty
			return sampleRGBABilinear(pix, stride, bw, bh, m.invA*dx+m.invB*dy, m.invC*dx+m.invD*dy)
		}
		var sr, sg, sb, sa float64
		invNX, invNY := 1.0/float64(m.nx), 1.0/float64(m.ny)
		for sy := range m.ny {
			dy := pyBase + (float64(sy)+0.5)*invNY - m.ty
			for sx := range m.nx {
				dx := pxBase + (float64(sx)+0.5)*invNX - m.tx
				pr, pg, pb, pa := sampleRGBABilinear(pix, stride, bw, bh, m.invA*dx+m.invB*dy, m.invC*dx+m.invD*dy)
				sr += pr
				sg += pg
				sb += pb
				sa += pa
			}
		}
		scale := invNX * invNY
		return sr * scale, sg * scale, sb * scale, sa * scale
	}

	sampleOne := func(fx, fy float64) (float64, float64, float64, float64) {
		if sp.Nearest {
			return sampleRGBANearestClamped(pix, stride, bw, bh, m, fx, fy)
		}
		return sampleRGBABilinearClamped(pix, stride, bw, bh, m, fx, fy)
	}
	if m.nx == 1 && m.ny == 1 {
		dx, dy := pxBase+0.5-m.tx, pyBase+0.5-m.ty
		fx, fy := m.invA*dx+m.invB*dy, m.invC*dx+m.invD*dy
		edge := sampleRGBASourceEdge(m, fx, fy)
		if !(edge > 0) {
			return 0, 0, 0, 0
		}
		pr, pg, pb, pa := sampleOne(fx, fy)
		return pr * edge, pg * edge, pb * edge, pa * edge
	}
	var sr, sg, sb, sa float64
	invNX, invNY := 1.0/float64(m.nx), 1.0/float64(m.ny)
	for sy := range m.ny {
		dy := pyBase + (float64(sy)+0.5)*invNY - m.ty
		for sx := range m.nx {
			dx := pxBase + (float64(sx)+0.5)*invNX - m.tx
			fx, fy := m.invA*dx+m.invB*dy, m.invC*dx+m.invD*dy
			if fx < m.sx0 || fx > m.sx1 || fy < m.sy0 || fy > m.sy1 {
				continue
			}
			pr, pg, pb, pa := sampleOne(fx, fy)
			sr += pr
			sg += pg
			sb += pb
			sa += pa
		}
	}
	scale := invNX * invNY
	return sr * scale, sg * scale, sb * scale, sa * scale
}

func spriteCoverageOver(dst byte, cov float64) byte {
	mv := uint32(min(255, int(cov*255+0.5)))
	if mv == 255 || dst == 0 {
		return byte(mv)
	}
	return byte(mv + (uint32(dst)*(255-mv)+127)/255)
}

func blitAlphaSprite(dst *image.Alpha, r image.Rectangle, sp AffineSprite) {
	src := sp.Alpha
	bw, bh := src.Rect.Dx(), src.Rect.Dy()
	m, ok := prepareSpriteMapping(sp, bw, bh, r)
	if !ok {
		return
	}
	srcPix := src.Pix[src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y):]
	stride := src.Stride
	w := r.Dx()
	for y := m.y0; y < m.y1; y++ {
		py := float64(r.Min.Y + y)
		drow := dst.Pix[y*w : y*w+w]
		for x := m.x0; x < m.x1; x++ {
			cov := sampleAlphaPixel(srcPix, stride, bw, bh, &m, float64(r.Min.X+x), py)
			if !(cov > 0) {
				continue
			}
			drow[x] = spriteCoverageOver(drow[x], cov)
		}
	}
}

func blendPremulPixel(px []byte, j int, sr, sg, sb, sa float64) {
	if !(sa > 0) {
		return
	}
	if sa >= 1 {
		px[j] = uint8(to8(float32(sr)))
		px[j+1] = uint8(to8(float32(sg)))
		px[j+2] = uint8(to8(float32(sb)))
		px[j+3] = uint8(to8(float32(sa)))
		return
	}
	invA := (1.0 - sa) / 255.0
	px[j] = uint8(min(255, max(0, int((sr+float64(px[j])*invA)*255+0.5))))
	px[j+1] = uint8(min(255, max(0, int((sg+float64(px[j+1])*invA)*255+0.5))))
	px[j+2] = uint8(min(255, max(0, int((sb+float64(px[j+2])*invA)*255+0.5))))
	px[j+3] = uint8(min(255, max(0, int((sa+float64(px[j+3])*invA)*255+0.5))))
}

func scaleSpritePixel(px []byte, coverage byte) {
	for i := range 4 {
		px[i] = byte((uint32(px[i])*uint32(coverage) + 127) / 255)
	}
}

// Until a different color touches a pixel, dst holds the unscaled tint
// and pending holds its combined glyph coverage. A zero entry means dst
// is already premultiplied with coverage (or empty).
func flushSpriteCoverage(dst, pending []byte, j int) {
	if pending != nil && pending[j/4] != 0 {
		scaleSpritePixel(dst[j:], pending[j/4])
		pending[j/4] = 0
	}
}

func blitSpriteOverRGBA(dst *image.RGBA, r image.Rectangle, sp AffineSprite, pending []byte) {
	if sp.RGBA != nil {
		if !(sp.Color.A > 0) {
			return
		}
		op := float64(min(1, sp.Color.A))
		src := sp.RGBA
		bw, bh := src.Rect.Dx(), src.Rect.Dy()
		m, ok := prepareSpriteMapping(sp, bw, bh, r)
		if !ok {
			return
		}
		srcPix := src.Pix[src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y):]
		stride := src.Stride
		for y := m.y0; y < m.y1; y++ {
			py := float64(r.Min.Y + y)
			rowOff := y * dst.Stride
			for x := m.x0; x < m.x1; x++ {
				sr, sg, sb, sa := sampleRGBAPixel(srcPix, stride, bw, bh, sp, &m, float64(r.Min.X+x), py)
				if !(sa > 0) {
					continue
				}
				j := rowOff + x*4
				flushSpriteCoverage(dst.Pix, pending, j)
				blendPremulPixel(dst.Pix, j, sr*op, sg*op, sb*op, sa*op)
			}
		}
		return
	}
	if sp.Alpha == nil || !(sp.Color.A > 0) {
		return
	}
	pm := premulOf(sp.Color)
	tint := [4]byte{byte(to8(pm[0])), byte(to8(pm[1])), byte(to8(pm[2])), byte(to8(pm[3]))}
	if tint[3] == 0 {
		return
	}
	src := sp.Alpha
	bw, bh := src.Rect.Dx(), src.Rect.Dy()
	m, ok := prepareSpriteMapping(sp, bw, bh, r)
	if !ok {
		return
	}
	srcPix := src.Pix[src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y):]
	stride := src.Stride
	for y := m.y0; y < m.y1; y++ {
		py := float64(r.Min.Y + y)
		rowOff := y * dst.Stride
		for x := m.x0; x < m.x1; x++ {
			cov := sampleAlphaPixel(srcPix, stride, bw, bh, &m, float64(r.Min.X+x), py)
			if !(cov > 0) {
				continue
			}
			j := rowOff + x*4
			px := (*[4]byte)(dst.Pix[j:])
			if px[3] == 0 || (pending[j/4] != 0 && *px == tint) {
				if mv := spriteCoverageOver(pending[j/4], cov); mv != 0 {
					*px, pending[j/4] = tint, mv
				}
				continue
			}
			flushSpriteCoverage(dst.Pix, pending, j)
			blendPremulPixel(dst.Pix, j, float64(pm[0])*cov, float64(pm[1])*cov, float64(pm[2])*cov, float64(pm[3])*cov)
		}
	}
}

func ensureScratchMask(sc *scratch, w, h int) *image.Alpha {
	mask := &sc.mask
	n := w * h
	if cap(mask.Pix) < n {
		mask.Pix = make([]byte, n)
	}
	mask.Pix, mask.Stride, mask.Rect = mask.Pix[:n], w, image.Rect(0, 0, w, h)
	return mask
}

func tightAlphaBounds(mask *image.Alpha) image.Rectangle {
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	minX, minY := w, h
	maxX, maxY := -1, -1
	for y := range h {
		row := mask.Pix[y*w : y*w+w]
		for x := 0; x < w; x++ {
			if x&7 == 0 && x+8 <= w && binary.LittleEndian.Uint64(row[x:]) == 0 {
				x += 7
				continue
			}
			if row[x] != 0 {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
	}
	if maxX < minX || maxY < minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

// Finish pending tints while finding the crop. Before clipping, zero
// means no pending tint. After clipping, zero means fully clipped.
func finishSpriteBounds(img *image.RGBA, coverage []byte, clipped bool) image.Rectangle {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	minX, minY := w, h
	maxX, maxY := -1, -1
	for y := range h {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w; x++ {
			if x&1 == 0 && x+2 <= w && binary.LittleEndian.Uint64(row[x*4:]) == 0 {
				x++
				continue
			}
			j := x * 4
			if coverage != nil {
				if mv := coverage[y*w+x]; mv != 255 && (mv != 0 || clipped) {
					scaleSpritePixel(row[j:], mv)
				}
			}
			if row[j]|row[j+1]|row[j+2]|row[j+3] != 0 {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
	}
	if maxX < minX || maxY < minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

// RasterizeSpritesClipped composites sprites within physical pixel region r,
// intersects coverage with clipPolys (if non-empty), and returns the
// tight-cropped alpha-premultiplied RGBA image together with its physical
// top-left origin. Returns (nil, image.Point{}) when empty or out of bounds.
func RasterizeSpritesClipped(sprites []AffineSprite, r image.Rectangle, clipPolys [][]Pt) (*image.RGBA, image.Point) {
	w, h := r.Dx(), r.Dy()
	if len(sprites) == 0 || w <= 0 || h <= 0 || w > MaxSize || h > MaxSize {
		return nil, image.Point{}
	}
	mono := true
	var monoColor scene.Color
	hasAlpha := false
	for _, sp := range sprites {
		if sp.RGBA != nil {
			mono = false
			continue
		}
		if sp.Alpha == nil || !(sp.Color.A > 0) {
			continue
		}
		if !hasAlpha {
			monoColor = sp.Color
			hasAlpha = true
		} else if sp.Color != monoColor {
			mono = false
			break
		}
	}
	if mono && !hasAlpha {
		return nil, image.Point{}
	}
	var mask *image.Alpha
	var coverage []byte
	if hasAlpha || len(clipPolys) > 0 {
		sc := scratches.Get().(*scratch)
		defer scratches.Put(sc)
		mask = ensureScratchMask(sc, w, h)
		coverage = mask.Pix
		clear(coverage)
	}
	if mono {
		for _, sp := range sprites {
			if sp.Alpha != nil && sp.Color.A > 0 {
				blitAlphaSprite(mask, r, sp)
			}
		}
		if len(clipPolys) > 0 {
			applyClipPolys(mask, clipPolys, r.Min.X, r.Min.Y, w, h)
		}
		sub := tightAlphaBounds(mask)
		if sub.Empty() {
			return nil, image.Point{}
		}
		dst := image.NewRGBA(image.Rect(0, 0, sub.Dx(), sub.Dy()))
		shadeSolidRect(dst, mask, sub, monoColor)
		return dst, r.Min.Add(sub.Min)
	}

	buf := image.NewRGBA(image.Rect(0, 0, w, h))
	for _, sp := range sprites {
		blitSpriteOverRGBA(buf, r, sp, coverage)
	}
	if len(clipPolys) > 0 {
		// Clip pending coverage before tinting, just as in the mono path.
		for i, mv := range mask.Pix {
			if mv == 0 {
				mask.Pix[i] = 255
			}
		}
		applyClipPolys(mask, clipPolys, r.Min.X, r.Min.Y, w, h)
	}
	sub := finishSpriteBounds(buf, coverage, len(clipPolys) > 0)
	if sub.Empty() {
		return nil, image.Point{}
	}
	if sub == buf.Rect {
		return buf, r.Min
	}
	dst := image.NewRGBA(image.Rect(0, 0, sub.Dx(), sub.Dy()))
	for y := range sub.Dy() {
		srcRow := buf.Pix[buf.PixOffset(sub.Min.X, sub.Min.Y+y):][:sub.Dx()*4]
		dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+sub.Dx()*4]
		copy(dstRow, srcRow)
	}
	return dst, r.Min.Add(sub.Min)
}
