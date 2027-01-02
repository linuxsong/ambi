package paint

import "math"

// arcInterval is a contiguous parameter interval [s0, s1] along an arc's sweep
// (measured from a0 along dir), classified as inside or outside the clip box.
type arcInterval struct {
	s0, s1  float64
	visible bool
}

// arcSpec describes a circular or affine-transformed elliptical arc
// P(a0 + dir*s) = c + u*cos(a) + v*sin(a) for s in [0, span].
type arcSpec struct {
	c          Pt
	ux, uy     float64
	vx, vy     float64
	rEff       float64
	a0         float64
	sweep      float64
	span       float64
	dir        float64
	isCircle   bool
	radius     float64
	fullCircle bool
	startPt    Pt
}

func newCircleArcSpec(c Pt, r, a0, sweep float64, startPt Pt) arcSpec {
	dir := 1.0
	if sweep < 0 {
		dir = -1.0
	}
	span := math.Abs(sweep)
	return arcSpec{
		c:          c,
		ux:         r,
		vy:         r,
		rEff:       r,
		a0:         a0,
		sweep:      sweep,
		span:       span,
		dir:        dir,
		isCircle:   true,
		radius:     r,
		fullCircle: span == 2*math.Pi,
		startPt:    startPt,
	}
}

func newAffineArcSpec(c Pt, ux, uy, vx, vy, rEff, a0, sweep float64, startPt Pt) arcSpec {
	dir := 1.0
	if sweep < 0 {
		dir = -1.0
	}
	span := math.Abs(sweep)
	return arcSpec{
		c:          c,
		ux:         ux,
		uy:         uy,
		vx:         vx,
		vy:         vy,
		rEff:       rEff,
		a0:         a0,
		sweep:      sweep,
		span:       span,
		dir:        dir,
		fullCircle: span == 2*math.Pi,
		startPt:    startPt,
	}
}

func (a *arcSpec) pointAt(s float64) Pt {
	if s <= 0 || (a.fullCircle && s >= a.span) {
		return a.startPt
	}
	ang := a.a0 + a.dir*s
	sn, cs := math.Sincos(ang)
	if a.isCircle {
		return Pt{a.c.X + a.radius*cs, a.c.Y + a.radius*sn}
	}
	return Pt{a.c.X + a.ux*cs + a.vx*sn, a.c.Y + a.uy*cs + a.vy*sn}
}

func (a *arcSpec) endPoint() Pt {
	return a.pointAt(a.span)
}

func boxValid(b box) bool {
	return finite(b.x0) && finite(b.y0) && finite(b.x1) && finite(b.y1) && b.x1 > b.x0 && b.y1 > b.y0
}

func (b box) containsPt(p Pt) bool {
	return p.X >= b.x0 && p.X <= b.x1 && p.Y >= b.y0 && p.Y <= b.y1
}

// arcStepAngle returns the maximum angular step (radians) whose chord sag
// stays within tol pixels, using the half-angle form 4*asin(sqrt(...)) to
// avoid catastrophic cancellation in 1 - tol/r for multi-million-pixel radii.
func arcStepAngle(r, tol, hw float64) float64 {
	if hw > 0 {
		rStep := r + hw
		if !(rStep < math.MaxFloat64-tol) {
			return 0
		}
		ratio := tol / (2 * (rStep + tol))
		if ratio >= 1 {
			return 2 * math.Pi
		}
		return 4 * math.Asin(math.Sqrt(ratio))
	}
	if !(r > tol/2) {
		return 2 * math.Pi
	}
	ratio := tol / (2 * r)
	if ratio >= 1 {
		return 2 * math.Pi
	}
	return 4 * math.Asin(math.Sqrt(ratio))
}

func arcExceedsSegmentCap(r, sweep, tol, hw float64) bool {
	span := math.Abs(sweep)
	if !(span > 0) || !finite(span) {
		return false
	}
	step := arcStepAngle(r, tol, hw)
	if !(step > 0) || !finite(step) {
		return true
	}
	return math.Ceil(span/step) > maxCurveSegments
}

func arcSubSegments(subSpan, step float64) int {
	n := maxCurveSegments
	if step > 0 && finite(step) {
		n = segments(subSpan / step)
	}
	minQuad := int(math.Ceil(subSpan / (math.Pi / 2)))
	return min(max(n, minQuad), maxCurveSegments)
}

// appendLineRoots solves a*cos(theta) + b*sin(theta) = k and appends any roots
// falling strictly inside (0, span) along direction dir from a0 into cuts.
func appendLineRoots(cuts []float64, a, b, k, a0, dir, span float64) []float64 {
	r := math.Hypot(a, b)
	if !(r > 0) || !finite(r) || !finite(k) {
		return cuts
	}
	q := k / r
	absQ := math.Abs(q)
	if absQ > 1+1e-12 || math.IsNaN(q) {
		return cuts
	}
	var delta float64
	if absQ >= 1 {
		if q < 0 {
			delta = math.Pi
		}
	} else if absQ >= 0.5 {
		d := max(0, r-math.Abs(k))
		alpha := 2 * math.Asin(math.Sqrt(min(1, d/(2*r))))
		if q >= 0 {
			delta = alpha
		} else {
			delta = math.Pi - alpha
		}
	} else {
		delta = math.Acos(q)
	}
	phi := math.Atan2(b, a)
	cuts = appendAngleCut(cuts, phi+delta, a0, dir, span)
	if delta > 0 && delta < math.Pi {
		cuts = appendAngleCut(cuts, phi-delta, a0, dir, span)
	}
	return cuts
}

func appendAngleCut(cuts []float64, theta, a0, dir, span float64) []float64 {
	s := math.Mod((theta-a0)*dir, 2*math.Pi)
	if s < 0 {
		s += 2 * math.Pi
	}
	if s > 1e-12 && s < span-1e-12 {
		cuts = append(cuts, s)
	}
	return cuts
}

// visibleIntervals partitions [0, a.span] at every intersection with the four
// infinite boundary lines of clip, classifies each sub-interval at its
// midpoint, and coalesces adjacent intervals with identical visibility.
func (a *arcSpec) visibleIntervals(clip box) ([10]arcInterval, int) {
	var cutBuf [12]float64
	cuts := cutBuf[:0]
	cuts = append(cuts, 0, a.span)
	cuts = appendLineRoots(cuts, a.ux, a.vx, clip.x0-a.c.X, a.a0, a.dir, a.span)
	cuts = appendLineRoots(cuts, a.ux, a.vx, clip.x1-a.c.X, a.a0, a.dir, a.span)
	cuts = appendLineRoots(cuts, a.uy, a.vy, clip.y0-a.c.Y, a.a0, a.dir, a.span)
	cuts = appendLineRoots(cuts, a.uy, a.vy, clip.y1-a.c.Y, a.a0, a.dir, a.span)

	sortFloat64s(cuts)
	m := 0
	for _, s := range cuts {
		if m == 0 || s-cuts[m-1] > 1e-12 {
			cuts[m] = s
			m++
		}
	}
	if m > 0 {
		cuts[m-1] = a.span
	}
	cuts = cuts[:m]

	var out [10]arcInterval
	n := 0
	var cur arcInterval
	hasCur := false
	for i := 0; i+1 < len(cuts); i++ {
		s0, s1 := cuts[i], cuts[i+1]
		if !(s1 > s0) {
			continue
		}
		vis := clip.containsPt(a.pointAt(0.5 * (s0 + s1)))
		if hasCur && cur.visible == vis {
			cur.s1 = s1
			continue
		}
		if hasCur && n < len(out) {
			out[n] = cur
			n++
		}
		cur = arcInterval{s0: s0, s1: s1, visible: vis}
		hasCur = true
	}
	if hasCur && n < len(out) {
		out[n] = cur
		n++
	}
	return out, n
}

func (a *arcSpec) subdivideInterval(out []Pt, s0, s1, step float64) ([]Pt, bool) {
	subSpan := s1 - s0
	if !(subSpan > 0) {
		return out, true
	}
	n := arcSubSegments(subSpan, step)
	for i := 1; i <= n; i++ {
		s := s1
		if i < n {
			s = s0 + subSpan*float64(i)/float64(n)
		}
		pt := a.pointAt(s)
		if !finite(pt.X) || !finite(pt.Y) {
			return nil, false
		}
		out = append(out, pt)
	}
	return out, true
}

func wrapPi(ang float64) float64 {
	ang = math.Mod(ang, 2*math.Pi)
	if ang > math.Pi {
		ang -= 2 * math.Pi
	} else if ang <= -math.Pi {
		ang += 2 * math.Pi
	}
	return ang
}

func normAngle2Pi(ang float64) float64 {
	ang = math.Mod(ang, 2*math.Pi)
	if ang < 0 {
		ang += 2 * math.Pi
	}
	return ang
}

// centerInsideEllipse reports whether p lies strictly inside the full ellipse
// defined by a, together with the ellipse's orientation sign (+1 or -1).
func (a *arcSpec) centerInsideEllipse(p Pt) (inside bool, orientSign float64) {
	dx, dy := p.X-a.c.X, p.Y-a.c.Y
	if a.isCircle {
		if !(a.radius > 0) || !finite(dx) || !finite(dy) {
			return false, 1
		}
		return math.Hypot(dx, dy) < a.radius, 1
	}
	ux, uy, vx, vy, s1, s2, detUV, ok := normalizeMatrix2x2(a.ux, a.vx, a.uy, a.vy)
	if !ok {
		return false, 1
	}
	xi := ((vy*dx - vx*dy) / detUV) / s1
	eta := ((-uy*dx + ux*dy) / detUV) / s2
	if !finite(xi) || !finite(eta) {
		return false, 1
	}
	sign := 1.0
	if detUV < 0 {
		sign = -1.0
	}
	return math.Hypot(xi, eta) < 1, sign
}

// invisibleWindingDelta computes the exact continuous angle swept around
// clip's center by an invisible arc interval [s0, s1] lying outside int(clip).
func (a *arcSpec) invisibleWindingDelta(clip box, s0, s1 float64) (float64, bool) {
	ox, oy := 0.5*(clip.x0+clip.x1), 0.5*(clip.y0+clip.y1)
	p0, p1 := a.pointAt(s0), a.pointAt(s1)
	if !finite(p0.X) || !finite(p0.Y) || !finite(p1.X) || !finite(p1.Y) {
		return 0, false
	}
	subSpan := s1 - s0
	inside, orientSign := a.centerInsideEllipse(Pt{ox, oy})
	if inside {
		sigma := a.dir * orientSign
		if subSpan >= 2*math.Pi-1e-12 {
			return sigma * 2 * math.Pi, true
		}
		psi0 := math.Atan2(p0.Y-oy, p0.X-ox)
		psi1 := math.Atan2(p1.Y-oy, p1.X-ox)
		delta := math.Mod((psi1-psi0)*sigma, 2*math.Pi)
		if delta < 0 {
			delta += 2 * math.Pi
		}
		if delta < 1e-9 && subSpan > math.Pi {
			delta = 2 * math.Pi
		} else if delta > 2*math.Pi-1e-9 && subSpan < math.Pi {
			delta = 0
		}
		return sigma * delta, true
	}
	// When O is on or outside the convex ellipse, the arc lies inside an open
	// half-plane as seen from O; summing the two half-steps via the midpoint
	// avoids ±pi sign flips when p0 and p1 are nearly opposite across O.
	pMid := a.pointAt(0.5 * (s0 + s1))
	if !finite(pMid.X) || !finite(pMid.Y) {
		return 0, false
	}
	psi0 := math.Atan2(p0.Y-oy, p0.X-ox)
	psiMid := math.Atan2(pMid.Y-oy, pMid.X-ox)
	psi1 := math.Atan2(p1.Y-oy, p1.X-ox)
	return wrapPi(psiMid-psi0) + wrapPi(psi1-psiMid), true
}

// projectToBoxBoundary intersects the ray from b's center through p with b's
// boundary. Because b is convex, the segment from p to its projection stays
// entirely outside int(b) whenever p is outside int(b).
func projectToBoxBoundary(b box, p Pt) Pt {
	ox, oy := 0.5*(b.x0+b.x1), 0.5*(b.y0+b.y1)
	hx, hy := 0.5*(b.x1-b.x0), 0.5*(b.y1-b.y0)
	dx, dy := p.X-ox, p.Y-oy
	ax, ay := math.Abs(dx), math.Abs(dy)
	scale := max(ax, ay)
	if scale == 0 || !finite(scale) {
		return Pt{b.x1, oy}
	}
	ndx, ndy := dx/scale, dy/scale
	nax, nay := ax/scale, ay/scale
	if nax*hy >= nay*hx {
		x := b.x1
		if ndx < 0 {
			x = b.x0
		}
		return Pt{x, oy + ndy*(hx/nax)}
	}
	y := b.y1
	if ndy < 0 {
		y = b.y0
	}
	return Pt{ox + ndx*(hy/nay), y}
}

// appendBoxBridge replaces an invisible arc segment [p0 -> p1] (lying outside
// int(clip)) with a polyline along clip's exterior and boundary that has the
// exact same winding angle dpsi around clip's center, preserving both nonzero
// and even-odd fill rules inside clip.
func appendBoxBridge(out []Pt, clip box, p0, p1 Pt, dpsi float64) ([]Pt, bool) {
	if !finite(p0.X) || !finite(p0.Y) || !finite(p1.X) || !finite(p1.Y) || !finite(dpsi) {
		return nil, false
	}
	ox, oy := 0.5*(clip.x0+clip.x1), 0.5*(clip.y0+clip.y1)
	hx, hy := 0.5*(clip.x1-clip.x0), 0.5*(clip.y1-clip.y0)
	q0 := projectToBoxBoundary(clip, p0)
	q1 := projectToBoxBoundary(clip, p1)
	if q0 != p0 {
		out = append(out, q0)
	}
	alpha := math.Atan2(hy, hx)
	cornerAngles := [4]float64{alpha, math.Pi - alpha, math.Pi + alpha, 2*math.Pi - alpha}
	corners := [4]Pt{
		{clip.x1, clip.y1},
		{clip.x0, clip.y1},
		{clip.x0, clip.y0},
		{clip.x1, clip.y0},
	}
	psi0 := normAngle2Pi(math.Atan2(q0.Y-oy, q0.X-ox))
	if dpsi > 1e-12 {
		out = appendClockwiseCorners(out, corners, cornerAngles, psi0, psi0+dpsi)
	} else if dpsi < -1e-12 {
		out = appendCounterClockwiseCorners(out, corners, cornerAngles, psi0, psi0+dpsi)
	}
	if q1 != p1 && (len(out) == 0 || out[len(out)-1] != q1) {
		out = append(out, q1)
	}
	if len(out) == 0 || out[len(out)-1] != p1 {
		out = append(out, p1)
	}
	return out, true
}

func appendClockwiseCorners(out []Pt, corners [4]Pt, angles [4]float64, start, end float64) []Pt {
	idx := 0
	base := 0.0
	for idx < 4 && angles[idx] <= start+1e-12 {
		idx++
	}
	if idx == 4 {
		idx = 0
		base = 2 * math.Pi
	}
	for range 4 {
		ang := base + angles[idx]
		if ang >= end-1e-12 {
			break
		}
		out = append(out, corners[idx])
		idx++
		if idx == 4 {
			idx = 0
			base += 2 * math.Pi
		}
	}
	return out
}

func appendCounterClockwiseCorners(out []Pt, corners [4]Pt, angles [4]float64, start, end float64) []Pt {
	idx := -1
	for i, ang := range angles {
		if ang < start-1e-12 {
			idx = i
		}
	}
	base := 0.0
	if idx < 0 {
		idx = len(angles) - 1
		base = -2 * math.Pi
	}
	for range 4 {
		ang := base + angles[idx]
		if ang <= end+1e-12 {
			break
		}
		out = append(out, corners[idx])
		idx--
		if idx < 0 {
			idx = len(angles) - 1
			base -= 2 * math.Pi
		}
	}
	return out
}

// emitClippedArcFill emits an oversized arc for a filled path: visible sub-arcs
// are flattened to tolerance while invisible sub-arcs are replaced by exterior
// box-boundary bridges preserving exact winding numbers inside clip.
func (a *arcSpec) emitClippedFill(out []Pt, clip box, tol float64) ([]Pt, bool) {
	intervals, n := a.visibleIntervals(clip)
	step := arcStepAngle(a.rEff, tol, 0)
	for i := range n {
		iv := intervals[i]
		if iv.visible {
			var ok bool
			out, ok = a.subdivideInterval(out, iv.s0, iv.s1, step)
			if !ok {
				return nil, false
			}
			continue
		}
		dpsi, ok := a.invisibleWindingDelta(clip, iv.s0, iv.s1)
		if !ok {
			return nil, false
		}
		out, ok = appendBoxBridge(out, clip, a.pointAt(iv.s0), a.pointAt(iv.s1), dpsi)
		if !ok {
			return nil, false
		}
	}
	if a.fullCircle && len(out) > 0 {
		out[len(out)-1] = a.startPt
	}
	return out, true
}

// 8-point Gauss-Legendre positive nodes and weights on [-1, 1].
var gl8Nodes = [4]float64{
	0.18343464249564980493947614236018,
	0.52553240991632898581773904918925,
	0.79666647741362673959155393647583,
	0.96028985649753623168356086856947,
}

var gl8Weights = [4]float64{
	0.36268378337836198296515044927720,
	0.31370664587788728733796220198660,
	0.22238103445337447054435599442624,
	0.10122853629037625915253135430996,
}

// arcLength returns the exact arc length of [s0, s1] in the space of a
// (closed-form for circles and conformal ellipses; high-accuracy adaptive
// Gauss-Legendre quadrature after principal-axis reduction for affine ellipses).
func (a *arcSpec) arcLength(s0, s1 float64) float64 {
	subSpan := s1 - s0
	if !(subSpan > 0) {
		return 0
	}
	if a.isCircle {
		return a.radius * subSpan
	}
	return ellipseArcLength(a.ux, a.uy, a.vx, a.vy, a.a0, a.dir, s0, s1)
}

func ellipseArcLength(ux, uy, vx, vy, a0, dir, s0, s1 float64) float64 {
	scale := max(math.Abs(ux), math.Abs(uy), math.Abs(vx), math.Abs(vy))
	if !(scale > 0) || !finite(scale) {
		return 0
	}
	nux, nuy := ux/scale, uy/scale
	nvx, nvy := vx/scale, vy/scale
	e := nux*nux + nuy*nuy
	g := nvx*nvx + nvy*nvy
	f := nux*nvx + nuy*nvy
	avg := 0.5 * (e + g)
	c1 := 0.5 * (g - e)
	c2 := -f
	rc := math.Hypot(c1, c2)
	aMax2 := avg + rc
	if !(aMax2 > 0) {
		return 0
	}
	if rc <= 1e-15*avg {
		return scale * math.Sqrt(aMax2) * (s1 - s0)
	}
	det := nux*nvy - nuy*nvx
	bMin2 := (det * det) / aMax2
	theta0 := 0.5 * math.Atan2(c2, c1)
	phi0 := a0 + dir*s0 - theta0
	phi1 := a0 + dir*s1 - theta0
	if phi0 > phi1 {
		phi0, phi1 = phi1, phi0
	}
	if bMin2 <= 0 {
		return scale * math.Sqrt(aMax2) * integrateAbsCos(phi0, phi1)
	}
	return scale * integrateEllipseSpeed(aMax2, bMin2, phi0, phi1)
}

// integrateAbsCos computes the exact integral of |cos(phi)| over [lo, hi].
func integrateAbsCos(lo, hi float64) float64 {
	// Split at zeros of cos(phi) = pi/2 + k*pi (at most 3 points over <= 2*pi).
	k := math.Ceil((lo - math.Pi/2) / math.Pi)
	sum := 0.0
	cur := lo
	for range 4 {
		cut := math.Pi/2 + k*math.Pi
		if cut >= hi {
			break
		}
		if cut > cur {
			sum += math.Abs(math.Sin(cut) - math.Sin(cur))
			cur = cut
		}
		k++
	}
	return sum + math.Abs(math.Sin(hi)-math.Sin(cur))
}

func gl8EllipseSpeed(a2, b2, lo, hi float64) float64 {
	mid := 0.5 * (lo + hi)
	half := 0.5 * (hi - lo)
	sum := 0.0
	for i := range gl8Nodes {
		d := half * gl8Nodes[i]
		sn1, cs1 := math.Sincos(mid - d)
		sn2, cs2 := math.Sincos(mid + d)
		v1 := math.Sqrt(a2*cs1*cs1 + b2*sn1*sn1)
		v2 := math.Sqrt(a2*cs2*cs2 + b2*sn2*sn2)
		sum += gl8Weights[i] * (v1 + v2)
	}
	return half * sum
}

func adaptiveEllipseSpeed(a2, b2, lo, hi, whole, tol float64, depth int) float64 {
	mid := 0.5 * (lo + hi)
	left := gl8EllipseSpeed(a2, b2, lo, mid)
	right := gl8EllipseSpeed(a2, b2, mid, hi)
	combined := left + right
	if depth == 0 || math.Abs(combined-whole) <= tol {
		return combined
	}
	return adaptiveEllipseSpeed(a2, b2, lo, mid, left, 0.5*tol, depth-1) +
		adaptiveEllipseSpeed(a2, b2, mid, hi, right, 0.5*tol, depth-1)
}

func integrateEllipseSpeed(a2, b2, lo, hi float64) float64 {
	// Split at speed minima phi = pi/2 + k*pi so steep curvature cusps on
	// high-eccentricity ellipses sit at sub-interval endpoints.
	k := math.Ceil((lo - math.Pi/2) / math.Pi)
	var cuts [6]float64
	n := 0
	cuts[n] = lo
	n++
	for range 4 {
		cut := math.Pi/2 + k*math.Pi
		if cut >= hi {
			break
		}
		if cut > cuts[n-1] {
			cuts[n] = cut
			n++
		}
		k++
	}
	cuts[n] = hi
	n++

	sum := 0.0
	for i := 0; i+1 < n; i++ {
		s0, s1 := cuts[i], cuts[i+1]
		whole := gl8EllipseSpeed(a2, b2, s0, s1)
		tol := max(1e-14, 1e-13*whole)
		sum += adaptiveEllipseSpeed(a2, b2, s0, s1, whole, tol, 12)
	}
	return sum
}

func polylineLength(pts []Pt) float64 {
	var total float64
	for i := 1; i < len(pts); i++ {
		total += segmentLength(pts[i-1], pts[i])
	}
	return total
}
