package gpu

import (
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	affineBasePad            = 2.0
	affineSeamPadBase        = 0.05
	affineRasterPad          = 0.5
	affineTangentCapPad      = 16.0
	affineEdgeInactiveMargin = 2.0
	affineF32Eps             = 0x1p-24
)

type pt64 struct {
	x, y float64
}

// affineWholeGeom holds float64 whole-image canonical geometry anchored at a
// viewport-local point shared bitwise across every tile of a tiled image.
type affineWholeGeom struct {
	q0             pt64
	eu             pt64
	ev             pt64
	w              float64
	h              float64
	inv            [4]float64
	anchor         [2]float32
	anchor64       pt64
	n0_64          pt64
	n1_64          pt64
	t0_64          pt64
	t1_64          pt64
	n0_32          [2]float32
	n1_32          [2]float32
	dWhole         [4]float32
	hWhole         [4][2]float32
	edgeActiveMask uint8
	degenerate     bool
	targetPad      float64
	viewMinX       float64
	viewMinY       float64
	viewMaxX       float64
	viewMaxY       float64
}

func finite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func finite32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func dot64(a, b pt64) float64 {
	return a.x*b.x + a.y*b.y
}

func sub64(a, b pt64) pt64 {
	return pt64{a.x - b.x, a.y - b.y}
}

func floorF32(v float64) float32 {
	f := float32(v)
	if float64(f) > v {
		return math.Nextafter32(f, float32(math.Inf(-1)))
	}
	return f
}

func ceilF32(v float64) float32 {
	f := float32(v)
	if float64(f) < v {
		return math.Nextafter32(f, float32(math.Inf(1)))
	}
	return f
}

func affineTargetPad(targetW, targetH int) float64 {
	maxCoord := max(float64(max(targetW, 0)), float64(max(targetH, 0)))
	return max(affineBasePad, 0.02+64*affineF32Eps*maxCoord)
}

func clipPolyAxis64(dst, src []pt64, bound float64, isY, keepGE bool) []pt64 {
	dst = dst[:0]
	n := len(src)
	if n == 0 {
		return dst
	}
	inside := func(p pt64) bool {
		v := p.x
		if isY {
			v = p.y
		}
		if keepGE {
			return v >= bound
		}
		return v <= bound
	}
	intersect := func(a, b pt64) pt64 {
		if isY {
			t := (bound - a.y) / (b.y - a.y)
			return pt64{a.x + t*(b.x-a.x), bound}
		}
		t := (bound - a.x) / (b.x - a.x)
		return pt64{bound, a.y + t*(b.y-a.y)}
	}
	prev := src[n-1]
	prevIn := inside(prev)
	for _, cur := range src {
		curIn := inside(cur)
		if curIn {
			if !prevIn {
				dst = append(dst, intersect(prev, cur))
			}
			dst = append(dst, cur)
		} else if prevIn {
			dst = append(dst, intersect(prev, cur))
		}
		prev, prevIn = cur, curIn
	}
	return dst
}

// clipPolyToRect64 clips a convex quad against [x0, x1] x [y0, y1] using stack
// buffers (zero heap allocation).
func clipPolyToRect64(quad [4]pt64, x0, y0, x1, y1 float64) (buf [16]pt64, count int) {
	var tmp [16]pt64
	copy(buf[:4], quad[:])
	s := clipPolyAxis64(tmp[:0], buf[:4], x0, false, true)
	s = clipPolyAxis64(buf[:0], s, x1, false, false)
	s = clipPolyAxis64(tmp[:0], s, y0, true, true)
	s = clipPolyAxis64(buf[:0], s, y1, true, false)
	return buf, len(s)
}

func clampTangentInterval(tA, tB, capLo, capHi float64) [2]float32 {
	lo, hi := min(tA, tB), max(tA, tB)
	if lo >= capHi {
		v := float32(capHi)
		return [2]float32{v, v}
	}
	if hi <= capLo {
		v := float32(capLo)
		return [2]float32{v, v}
	}
	return [2]float32{float32(max(lo, capLo)), float32(min(hi, capHi))}
}

func viewTangentRange(vx0, vy0, vx1, vy1 float64, anchor pt64, tan pt64) (lo, hi float64) {
	corners := [4]pt64{
		{vx0, vy0}, {vx1, vy0}, {vx0, vy1}, {vx1, vy1},
	}
	lo = math.Inf(1)
	hi = math.Inf(-1)
	for _, c := range corners {
		t := dot64(tan, sub64(c, anchor))
		lo = min(lo, t)
		hi = max(hi, t)
	}
	return lo - affineTangentCapPad, hi + affineTangentCapPad
}

func computeEdgeActiveMask(n0_32, n1_32 [2]float32, dWhole [4]float32, anchor pt64, vx0, vy0, vx1, vy1 float64) uint8 {
	corners := [4]pt64{
		{vx0, vy0}, {vx1, vy0}, {vx0, vy1}, {vx1, vy1},
	}
	minIn := [4]float64{math.Inf(1), math.Inf(1), math.Inf(1), math.Inf(1)}
	n0x, n0y := float64(n0_32[0]), float64(n0_32[1])
	n1x, n1y := float64(n1_32[0]), float64(n1_32[1])
	d0, d1, d2, d3 := float64(dWhole[0]), float64(dWhole[1]), float64(dWhole[2]), float64(dWhole[3])
	for _, c := range corners {
		dx, dy := c.x-anchor.x, c.y-anchor.y
		s0 := n0x*dx + n0y*dy
		s1 := n1x*dx + n1y*dy
		minIn[0] = min(minIn[0], s0-d0)
		minIn[1] = min(minIn[1], d1-s0)
		minIn[2] = min(minIn[2], s1-d2)
		minIn[3] = min(minIn[3], d3-s1)
	}
	var mask uint8
	for i := range 4 {
		if !(minIn[i] >= affineEdgeInactiveMargin) {
			mask |= 1 << uint(i)
		}
	}
	return mask
}

// newAffineWholeGeom constructs canonical float64 geometry anchored at the
// rounded centroid of wholeQuad intersected with the padded viewport. It
// returns ok=false if the image is invalid or completely outside the viewport.
func newAffineWholeGeom(wholeRect, m [4]float32, targetW, targetH int) (affineWholeGeom, bool) {
	if !scene.ImageAffineSafe(scene.Rect{X: wholeRect[0], Y: wholeRect[1], W: wholeRect[2], H: wholeRect[3]}, m) {
		return affineWholeGeom{}, false
	}
	a, b, c, d := float64(m[0]), float64(m[1]), float64(m[2]), float64(m[3])
	w, h := float64(wholeRect[2]), float64(wholeRect[3])
	det := a*d - b*c
	if !finite64(det) || det == 0 {
		return affineWholeGeom{}, false
	}
	q0 := pt64{float64(wholeRect[0]), float64(wholeRect[1])}
	eu := pt64{a * w, c * w}
	ev := pt64{b * h, d * h}
	q1 := pt64{q0.x + eu.x, q0.y + eu.y}
	q3 := pt64{q0.x + ev.x, q0.y + ev.y}
	q2 := pt64{q1.x + ev.x, q1.y + ev.y}
	if !finite64(q1.x) || !finite64(q1.y) || !finite64(q2.x) || !finite64(q2.y) || !finite64(q3.x) || !finite64(q3.y) {
		return affineWholeGeom{}, false
	}

	pad := affineTargetPad(targetW, targetH)
	vx0, vy0 := -pad, -pad
	vx1, vy1 := float64(max(targetW, 0))+pad, float64(max(targetH, 0))+pad
	poly, n := clipPolyToRect64([4]pt64{q0, q1, q2, q3}, vx0, vy0, vx1, vy1)
	if n == 0 {
		return affineWholeGeom{}, false
	}
	var sumX, sumY float64
	for i := range n {
		sumX += poly[i].x
		sumY += poly[i].y
	}
	ax := float32(math.Round(sumX / float64(n)))
	ay := float32(math.Round(sumY / float64(n)))
	a64 := pt64{float64(ax), float64(ay)}

	g := affineWholeGeom{
		q0: q0, eu: eu, ev: ev, w: w, h: h,
		inv:       [4]float64{d / det, -b / det, -c / det, a / det},
		anchor:    [2]float32{ax, ay},
		anchor64:  a64,
		targetPad: pad,
		viewMinX:  vx0, viewMinY: vy0, viewMaxX: vx1, viewMaxY: vy1,
	}

	lenV := math.Hypot(ev.x, ev.y)
	lenU := math.Hypot(eu.x, eu.y)
	if !(lenU > 0 && lenV > 0 && finite64(lenU) && finite64(lenV)) {
		g.degenerate = true
		g.edgeActiveMask = 0x0f
		return g, true
	}
	n0 := pt64{-ev.y / lenV, ev.x / lenV}
	if dot64(n0, eu) < 0 {
		n0 = pt64{-n0.x, -n0.y}
	}
	n1 := pt64{-eu.y / lenU, eu.x / lenU}
	if dot64(n1, ev) < 0 {
		n1 = pt64{-n1.x, -n1.y}
	}
	g.n0_64, g.n1_64 = n0, n1
	g.t0_64 = pt64{-n0.y, n0.x}
	g.t1_64 = pt64{-n1.y, n1.x}
	g.n0_32 = [2]float32{float32(n0.x), float32(n0.y)}
	g.n1_32 = [2]float32{float32(n1.x), float32(n1.y)}

	// Compute edge offsets with unquantized float64 normals before rounding once
	// to float32 so large-coordinate offsets do not inherit quantized-normal drift.
	d0_64 := dot64(n0, sub64(q0, a64))
	d1_64 := dot64(n0, sub64(q1, a64))
	d2_64 := dot64(n1, sub64(q0, a64))
	d3_64 := dot64(n1, sub64(q3, a64))
	g.dWhole = [4]float32{float32(d0_64), float32(d1_64), float32(d2_64), float32(d3_64)}
	thick0 := d1_64 - d0_64
	thick1 := d3_64 - d2_64
	if !(thick0 > 0 && thick1 > 0 && math.Abs(det)*w*h > 0) {
		g.degenerate = true
		g.edgeActiveMask = 0x0f
	} else {
		g.edgeActiveMask = computeEdgeActiveMask(g.n0_32, g.n1_32, g.dWhole, a64, vx0, vy0, vx1, vy1)
	}

	cap0Lo, cap0Hi := viewTangentRange(vx0, vy0, vx1, vy1, a64, g.t0_64)
	cap1Lo, cap1Hi := viewTangentRange(vx0, vy0, vx1, vy1, a64, g.t1_64)
	g.hWhole = [4][2]float32{
		clampTangentInterval(dot64(g.t0_64, sub64(q0, a64)), dot64(g.t0_64, sub64(q3, a64)), cap0Lo, cap0Hi),
		clampTangentInterval(dot64(g.t0_64, sub64(q1, a64)), dot64(g.t0_64, sub64(q2, a64)), cap0Lo, cap0Hi),
		clampTangentInterval(dot64(g.t1_64, sub64(q0, a64)), dot64(g.t1_64, sub64(q1, a64)), cap1Lo, cap1Hi),
		clampTangentInterval(dot64(g.t1_64, sub64(q3, a64)), dot64(g.t1_64, sub64(q2, a64)), cap1Lo, cap1Hi),
	}
	return g, true
}

// clipPolyHalfPlane64 clips a convex polygon against nx*p.x + ny*p.y >= d.
func clipPolyHalfPlane64(dst, src []pt64, nx, ny, d float64) []pt64 {
	dst = dst[:0]
	n := len(src)
	if n == 0 {
		return dst
	}
	prev := src[n-1]
	prevD := nx*prev.x + ny*prev.y - d
	prevIn := prevD >= 0
	for _, cur := range src {
		curD := nx*cur.x + ny*cur.y - d
		curIn := curD >= 0
		if curIn {
			if !prevIn {
				t := prevD / (prevD - curD)
				dst = append(dst, pt64{prev.x + t*(cur.x-prev.x), prev.y + t*(cur.y-prev.y)})
			}
			dst = append(dst, cur)
		} else if prevIn {
			t := prevD / (prevD - curD)
			dst = append(dst, pt64{prev.x + t*(cur.x-prev.x), prev.y + t*(cur.y-prev.y)})
		}
		prev, prevD, prevIn = cur, curD, curIn
	}
	return dst
}

// seamSplits computes the shared float32 seam offsets for clipped edges while
// leaving unclipped outer edges at their whole-image offsets.
func (g *affineWholeGeom) seamSplits(localBounds [4]float32, clipEdgeMask uint8) [4]float32 {
	d := g.dWhole
	if clipEdgeMask&imageClipLeft != 0 {
		fx := float64(localBounds[0]) / g.w
		p := pt64{g.q0.x + g.eu.x*fx, g.q0.y + g.eu.y*fx}
		d[0] = float32(dot64(g.n0_64, sub64(p, g.anchor64)))
	}
	if clipEdgeMask&imageClipRight != 0 {
		fx := float64(localBounds[2]) / g.w
		p := pt64{g.q0.x + g.eu.x*fx, g.q0.y + g.eu.y*fx}
		d[1] = float32(dot64(g.n0_64, sub64(p, g.anchor64)))
	}
	if clipEdgeMask&imageClipTop != 0 {
		fy := float64(localBounds[1]) / g.h
		p := pt64{g.q0.x + g.ev.x*fy, g.q0.y + g.ev.y*fy}
		d[2] = float32(dot64(g.n1_64, sub64(p, g.anchor64)))
	}
	if clipEdgeMask&imageClipBottom != 0 {
		fy := float64(localBounds[3]) / g.h
		p := pt64{g.q0.x + g.ev.x*fy, g.q0.y + g.ev.y*fy}
		d[3] = float32(dot64(g.n1_64, sub64(p, g.anchor64)))
	}
	return d
}

// clipTileScreenBox intersects the padded viewport in anchor-local coordinates
// with the whole-image AA-expanded half-planes and this tile's half-open seam
// half-planes (using the exact float32 normals sent to fs_image). Clipping
// directly against those half-planes guarantees acute sheared outer-edge AA
// wedges are never cut off while keeping offscreen tiles culled.
func (g *affineWholeGeom) clipTileScreenBox(localBounds [4]float32, clipEdgeMask uint8) (box [4]float32, visible bool) {
	if g.degenerate {
		return [4]float32{g.anchor[0], g.anchor[1], g.anchor[0], g.anchor[1]}, true
	}
	ax, ay := g.anchor64.x, g.anchor64.y
	x0, y0 := g.viewMinX-ax, g.viewMinY-ay
	x1, y1 := g.viewMaxX-ax, g.viewMaxY-ay
	var bufA, bufB [24]pt64
	copy(bufA[:4], []pt64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}})
	cur := bufA[:4]
	next := bufB[:0]

	n0x, n0y := float64(g.n0_32[0]), float64(g.n0_32[1])
	n1x, n1y := float64(g.n1_32[0]), float64(g.n1_32[1])
	aaPad := max(1.0, g.targetPad-0.5)
	seamPad := max(affineSeamPadBase, 64*affineF32Eps*max(math.Abs(x1-x0), math.Abs(y1-y0)))
	step := func(nx, ny, d float64) bool {
		if len(cur) == 0 {
			return false
		}
		res := clipPolyHalfPlane64(next, cur, nx, ny, d)
		next = cur[:0]
		cur = res
		return len(cur) > 0
	}

	// Whole-image outer AA-expanded half-planes.
	if !step(n0x, n0y, float64(g.dWhole[0])-aaPad) ||
		!step(-n0x, -n0y, -(float64(g.dWhole[1])+aaPad)) ||
		!step(n1x, n1y, float64(g.dWhole[2])-aaPad) ||
		!step(-n1x, -n1y, -(float64(g.dWhole[3])+aaPad)) {
		return box, false
	}

	// Active tile seam half-planes (with tiny margin for float32 dot rounding).
	d := g.seamSplits(localBounds, clipEdgeMask)
	seams := [4]struct {
		bit        uint8
		nx, ny, dd float64
	}{
		{imageClipLeft, n0x, n0y, float64(d[0]) - seamPad},
		{imageClipRight, -n0x, -n0y, -(float64(d[1]) + seamPad)},
		{imageClipTop, n1x, n1y, float64(d[2]) - seamPad},
		{imageClipBottom, -n1x, -n1y, -(float64(d[3]) + seamPad)},
	}
	for _, s := range seams {
		if clipEdgeMask&s.bit != 0 && !step(s.nx, s.ny, s.dd) {
			return box, false
		}
	}
	minX, maxX := cur[0].x, cur[0].x
	minY, maxY := cur[0].y, cur[0].y
	for i := 1; i < len(cur); i++ {
		minX = min(minX, cur[i].x)
		maxX = max(maxX, cur[i].x)
		minY = min(minY, cur[i].y)
		maxY = max(maxY, cur[i].y)
	}
	return [4]float32{
		floorF32(ax + minX - affineRasterPad),
		floorF32(ay + minY - affineRasterPad),
		ceilF32(ax + maxX + affineRasterPad),
		ceilF32(ay + maxY + affineRasterPad),
	}, true
}

// encodeTile builds a 144 B affine imageInstance using the whole image's shared
// anchor, normals, and split offsets so adjacent tiles partition pixels with
// bitwise popcount == 1.
func (g *affineWholeGeom) encodeTile(localBounds [4]float32, clipEdgeMask uint8, srcUV, clampUV [4]float32, opacity float32, nearest bool, colorXform uint8) (inst imageInstance, box clipBox, extraSlack float64, barrier, ok bool) {
	rectOrBox, vis := g.clipTileScreenBox(localBounds, clipEdgeMask)
	if !vis {
		return inst, box, 0, false, false
	}
	du := float64(srcUV[2]) - float64(srcUV[0])
	dv := float64(srcUV[3]) - float64(srcUV[1])
	ad := sub64(g.anchor64, g.q0)
	laX := g.inv[0]*ad.x + g.inv[1]*ad.y
	laY := g.inv[2]*ad.x + g.inv[3]*ad.y
	uA := float32(float64(srcUV[0]) + (laX/g.w)*du)
	vA := float32(float64(srcUV[1]) + (laY/g.h)*dv)
	duDx := float32((g.inv[0] / g.w) * du)
	duDy := float32((g.inv[1] / g.w) * du)
	dvDx := float32((g.inv[2] / g.h) * dv)
	dvDy := float32((g.inv[3] / g.h) * dv)
	if !finite32(uA) || !finite32(vA) || !finite32(duDx) || !finite32(duDy) || !finite32(dvDx) || !finite32(dvDy) {
		return inst, box, 0, false, false
	}

	d := g.seamSplits(localBounds, clipEdgeMask)
	h := g.hWhole
	// Inner seam edges override d[i] with the shared split scalar while storing
	// the whole-image outer edge offset in h[i][0] so ultra-thin tiled images
	// keep exact outer clipping and edge distance.
	for i := range 4 {
		if clipEdgeMask&(1<<uint(i)) != 0 {
			h[i] = [2]float32{g.dWhole[i], 0}
		}
	}

	flags := encodeAffineImageFlags(clipEdgeMask, nearest, colorXform, g.edgeActiveMask, g.degenerate)
	inst = imageInstance{
		rectOrBox: rectOrBox,
		edge0:     [4]float32{g.n0_32[0], g.n0_32[1], g.n1_32[0], g.n1_32[1]},
		edge1:     [4]float32{d[0], h[0][0], h[0][1], d[1]},
		edge2:     [4]float32{h[1][0], h[1][1], d[2], h[2][0]},
		edge3:     [4]float32{h[2][1], d[3], h[3][0], h[3][1]},
		params:    [4]float32{min(opacity, 1), -1, flags, 0},
		uvAnchor:  [4]float32{uA, vA, g.anchor[0], g.anchor[1]},
		clampUV:   clampUV,
		uvGrad:    [4]float32{duDx, duDy, dvDx, dvDy},
	}
	box = clipBox{
		x0: float64(rectOrBox[0]),
		y0: float64(rectOrBox[1]),
		x1: float64(rectOrBox[2]),
		y1: float64(rectOrBox[3]),
	}
	barrier = !boxCoordsSafe(box.x0, box.y0, box.x1, box.y1)
	return inst, box, 1.0, barrier, true
}
