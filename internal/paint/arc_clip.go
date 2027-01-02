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

// boxCenterHalf computes b's center and half-extents without overflowing on
// boxes spanning extreme finite coordinates such as [-1e308, +1e308].
func boxCenterHalf(b box) (ox, oy, hx, hy float64) {
	ox = 0.5*b.x0 + 0.5*b.x1
	oy = 0.5*b.y0 + 0.5*b.y1
	hx = 0.5*b.x1 - 0.5*b.x0
	hy = 0.5*b.y1 - 0.5*b.y0
	return ox, oy, hx, hy
}

func angleFrom(ox, oy float64, p Pt) float64 {
	dx, dy := p.X-ox, p.Y-oy
	if !finite(dx) || !finite(dy) {
		dx = 0.5*p.X - 0.5*ox
		dy = 0.5*p.Y - 0.5*oy
	}
	return math.Atan2(dy, dx)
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
	if absQ < 0.5 {
		// Use asin(q) with quarter-turn rotated atan2 bases so roots near 0 or pi
		// suffer no pi/2 cancellation even at radii >= 2^50.
		alpha := math.Asin(q)
		cuts = appendAngleCut(cuts, math.Atan2(a, -b)-alpha, a0, dir, span)
		cuts = appendAngleCut(cuts, math.Atan2(-a, b)+alpha, a0, dir, span)
		return cuts
	}
	var delta float64
	if absQ >= 1 {
		if q < 0 {
			delta = math.Pi
		}
	} else {
		d := max(0, r-math.Abs(k))
		alpha := 2 * math.Asin(math.Sqrt(min(1, d/(2*r))))
		if q >= 0 {
			delta = alpha
		} else {
			delta = math.Pi - alpha
		}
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
	if s > 0 && s < span {
		cuts = append(cuts, s)
	}
	return cuts
}

// visibleIntervals partitions [0, a.span] at every intersection with the four
// infinite boundary lines of clip, classifies each sub-interval at its
// midpoint, and coalesces adjacent intervals with identical visibility.
func (a *arcSpec) visibleIntervals(clip box) ([10]arcInterval, int) {
	var cutBuf [10]float64
	cuts := cutBuf[:0]
	cuts = append(cuts, 0, a.span)
	cuts = appendLineRoots(cuts, a.ux, a.vx, clip.x0-a.c.X, a.a0, a.dir, a.span)
	cuts = appendLineRoots(cuts, a.ux, a.vx, clip.x1-a.c.X, a.a0, a.dir, a.span)
	cuts = appendLineRoots(cuts, a.uy, a.vy, clip.y0-a.c.Y, a.a0, a.dir, a.span)
	cuts = appendLineRoots(cuts, a.uy, a.vy, clip.y1-a.c.Y, a.a0, a.dir, a.span)

	sortFloat64s(cuts)
	m := 0
	for _, s := range cuts {
		if m == 0 || s > cuts[m-1] {
			cuts[m] = s
			m++
		}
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

// centerInUnitCircle maps p into the parameter unit-circle coordinates (qx, qy)
// of a, reporting whether p lies strictly inside the ellipse, whether the
// ellipse matrix is non-singular (invertible), and the orientation sign (+1/-1).
// Unlike normalizeMatrix2x2 for gradients, it accepts any non-zero finite
// determinant so high-shear but non-degenerate ellipses keep exact topology.
func (a *arcSpec) centerInUnitCircle(p Pt) (inside, invertible bool, orientSign, qx, qy float64) {
	dx, dy := p.X-a.c.X, p.Y-a.c.Y
	scale := 1.0
	if !finite(dx) || !finite(dy) {
		dx = 0.5*p.X - 0.5*a.c.X
		dy = 0.5*p.Y - 0.5*a.c.Y
		scale = 0.5
		if !finite(dx) || !finite(dy) {
			return false, false, 1, 0, 0
		}
	}
	if a.isCircle {
		r := a.radius * scale
		if !(r > 0) || !finite(r) {
			return false, false, 1, 0, 0
		}
		qx, qy = dx/r, dy/r
		if !finite(qx) || !finite(qy) {
			return false, true, 1, qx, qy
		}
		return math.Hypot(qx, qy) < 1, true, 1, qx, qy
	}
	s1, s2 := math.Hypot(a.ux, a.uy), math.Hypot(a.vx, a.vy)
	if !(s1 > 0) || !(s2 > 0) || !finite(s1) || !finite(s2) {
		return false, false, 1, 0, 0
	}
	ux, uy := a.ux/s1, a.uy/s1
	vx, vy := a.vx/s2, a.vy/s2
	detUV := ux*vy - uy*vx
	if detUV == 0 || !finite(detUV) {
		return false, false, 1, 0, 0
	}
	sign := 1.0
	if detUV < 0 {
		sign = -1.0
	}
	s1s, s2s := s1*scale, s2*scale
	if !(s1s > 0) || !(s2s > 0) {
		return false, true, sign, math.Inf(1), math.Inf(1)
	}
	// Divide dx, dy by each column norm first so large coordinates do not
	// overflow before dividing by detUV.
	qx = (vy*(dx/s1s) - vx*(dy/s1s)) / detUV
	qy = (-uy*(dx/s2s) + ux*(dy/s2s)) / detUV
	if !finite(qx) || !finite(qy) {
		return false, true, sign, qx, qy
	}
	return math.Hypot(qx, qy) < 1, true, sign, qx, qy
}

// unitCircleAntipodeSpan returns the forward parameter distance sOpp in (0, 2*pi)
// along dir from theta0 to the opposite intersection of the chord through
// interior point Q = (qx, qy) with the unit circle.
func unitCircleAntipodeSpan(theta0, dir, qx, qy float64) float64 {
	sn0, cs0 := math.Sincos(theta0)
	dx, dy := qx-cs0, qy-sn0
	dl := math.Hypot(dx, dy)
	if !(dl > 0) || !finite(dl) {
		return math.Pi
	}
	udx, udy := dx/dl, dy/dl
	dot := cs0*udx + sn0*udy
	oppX := cs0 - 2*dot*udx
	oppY := sn0 - 2*dot*udy
	thetaOpp := math.Atan2(oppY, oppX)
	return normAngle2Pi((thetaOpp - theta0) * dir)
}

// invisibleWindingDelta computes the exact continuous angle swept around
// clip's center by an invisible arc interval [s0, s1] lying outside int(clip).
func (a *arcSpec) invisibleWindingDelta(clip box, s0, s1 float64) (float64, bool) {
	ox, oy, _, _ := boxCenterHalf(clip)
	p0, p1 := a.pointAt(s0), a.pointAt(s1)
	if !finite(p0.X) || !finite(p0.Y) || !finite(p1.X) || !finite(p1.Y) {
		return 0, false
	}
	subSpan := s1 - s0
	inside, invertible, orientSign, qx, qy := a.centerInUnitCircle(Pt{ox, oy})
	if !invertible {
		// Degenerate zero-area ellipse (line segment): invisible sub-arc
		// contributes zero net winding around clip's center.
		return 0, true
	}
	if inside {
		sigma := a.dir * orientSign
		if subSpan == 2*math.Pi {
			return sigma * 2 * math.Pi, true
		}
		psi0 := angleFrom(ox, oy, p0)
		psi1 := angleFrom(ox, oy, p1)
		delta := normAngle2Pi((psi1 - psi0) * sigma)
		sOpp := unitCircleAntipodeSpan(a.a0+a.dir*s0, a.dir, qx, qy)
		if sOpp < subSpan {
			// True winding angle lies in (pi, 2*pi]; resolve wrap-around near 2*pi.
			if delta < math.Pi/2 {
				delta = 2 * math.Pi
			}
		} else if delta > 1.5*math.Pi {
			// True winding angle lies in [0, pi]; resolve wrap-around near 0.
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
	psi0 := angleFrom(ox, oy, p0)
	psiMid := angleFrom(ox, oy, pMid)
	psi1 := angleFrom(ox, oy, p1)
	return wrapPi(psiMid-psi0) + wrapPi(psi1-psiMid), true
}

// projectToBoxBoundary intersects the ray from b's center through p with b's
// boundary. Because b is convex, the segment from p to its projection stays
// entirely outside int(b) whenever p is outside int(b).
func projectToBoxBoundary(b box, p Pt) Pt {
	ox, oy, hx, hy := boxCenterHalf(b)
	dx, dy := p.X-ox, p.Y-oy
	if !finite(dx) || !finite(dy) {
		dx = 0.5*p.X - 0.5*ox
		dy = 0.5*p.Y - 0.5*oy
	}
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
		return Pt{x, oy + (ndy/nax)*hx}
	}
	y := b.y1
	if ndy < 0 {
		y = b.y0
	}
	return Pt{ox + (ndx/nay)*hy, y}
}

// appendBoxBridge replaces an invisible arc segment [p0 -> p1] (lying outside
// int(clip)) with a polyline along clip's exterior and boundary that has the
// exact same winding angle dpsi around clip's center, preserving both nonzero
// and even-odd fill rules inside clip.
func appendBoxBridge(out []Pt, clip box, p0, p1 Pt, dpsi float64) ([]Pt, bool) {
	if !finite(p0.X) || !finite(p0.Y) || !finite(p1.X) || !finite(p1.Y) || !finite(dpsi) {
		return nil, false
	}
	ox, oy, hx, hy := boxCenterHalf(clip)
	if !finite(ox) || !finite(oy) || !finite(hx) || !finite(hy) {
		return nil, false
	}
	q0 := projectToBoxBoundary(clip, p0)
	q1 := projectToBoxBoundary(clip, p1)
	if !finite(q0.X) || !finite(q0.Y) || !finite(q1.X) || !finite(q1.Y) {
		return nil, false
	}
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
	psi0 := normAngle2Pi(angleFrom(ox, oy, q0))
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
// (closed-form for circles and conformal ellipses; high-accuracy hyperbolic-
// substituted Gauss-Legendre quadrature after principal-axis reduction for
// affine ellipses).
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
	aMax := math.Sqrt(aMax2)
	if rc <= 1e-15*avg {
		return scale * aMax * (s1 - s0)
	}
	eps := math.Abs(nux*nvy-nuy*nvx) / aMax2
	// Center psi around a speed minimum (2*thetaMin = atan2(-c2, -c1)) so
	// axis-aligned high-eccentricity ellipses (c1 < 0, c2 = 0) have thetaMin = 0
	// and suffer zero pi/2 cancellation on narrow cusp sub-intervals.
	thetaMin := 0.5 * math.Atan2(-c2, -c1)
	psi0 := a0 + dir*s0 - thetaMin
	psi1 := a0 + dir*s1 - thetaMin
	if psi0 > psi1 {
		psi0, psi1 = psi1, psi0
	}
	if !(eps > 0) || !finite(1.0/eps) {
		return scale * aMax * integrateAbsSin(psi0, psi1)
	}
	return scale * aMax * integrateEllipseQuadrants(eps, psi0, psi1)
}

// integrateAbsSin computes the exact integral of |sin(psi)| over [lo, hi].
func integrateAbsSin(lo, hi float64) float64 {
	k := math.Ceil(lo / math.Pi)
	sum := 0.0
	cur := lo
	for range 4 {
		cut := k * math.Pi
		if cut >= hi {
			break
		}
		if cut > cur {
			sum += math.Abs(math.Cos(cur) - math.Cos(cut))
			cur = cut
		}
		k++
	}
	return sum + math.Abs(math.Cos(cur)-math.Cos(hi))
}

// integrateEllipseQuadrants splits [lo, hi] at quarter-turns k*pi/2, maps each
// piece to distance t in [0, pi/2] from its nearest speed minimum (sin(psi)=0),
// and evaluates integral sqrt(sin^2(t) + eps^2*cos^2(t)) dt via smooth
// hyperbolic substitution t = eps*sinh(w).
func integrateEllipseQuadrants(eps, lo, hi float64) float64 {
	const qTurn = math.Pi / 2
	k := int(math.Floor(lo / qTurn))
	cur := lo
	sum := 0.0
	for range 6 {
		if !(cur < hi) {
			break
		}
		qEnd := float64(k+1) * qTurn
		segHi := min(hi, qEnd)
		if segHi > cur {
			var t0, t1 float64
			if k&1 == 0 {
				// Speed minimum (sin(psi) = 0) sits at left endpoint k*qTurn.
				qStart := float64(k) * qTurn
				t0 = max(0, cur-qStart)
				t1 = min(qTurn, segHi-qStart)
			} else {
				// Speed minimum (sin(psi) = 0) sits at right endpoint qEnd.
				t0 = max(0, qEnd-segHi)
				t1 = min(qTurn, qEnd-cur)
			}
			sum += integrateQuadrantHyperbolic(eps, t0, t1)
			cur = segHi
		}
		k++
	}
	return sum
}

func integrateQuadrantHyperbolic(eps, t0, t1 float64) float64 {
	if !(t1 > t0) {
		return 0
	}
	w0 := math.Asinh(t0 / eps)
	w1 := math.Asinh(t1 / eps)
	if !(w1 > w0) || !finite(w0) || !finite(w1) {
		return 0
	}
	// Partition [w0, w1] into initial chunks of width <= 2 so exponential growth
	// of cosh(w) on extreme aspect ratios (e.g., eps = 1e-15 -> w1 ~ 36) cannot
	// cause premature convergence on a single wide panel.
	panels := max(1, int(math.Ceil((w1-w0)/2.0)))
	dw := (w1 - w0) / float64(panels)
	sum := 0.0
	for i := range panels {
		a := w0 + float64(i)*dw
		b := w1
		if i+1 < panels {
			b = w0 + float64(i+1)*dw
		}
		whole := gl8Hyperbolic(eps, a, b)
		tol := 1e-14 * whole
		sum += adaptiveHyperbolic(eps, a, b, whole, tol, 12)
	}
	return sum
}

func evalHyperbolicIntegrand(eps, w float64) float64 {
	t := eps * math.Sinh(w)
	sn, cs := math.Sincos(t)
	return math.Hypot(sn, eps*cs) * (eps * math.Cosh(w))
}

func gl8Hyperbolic(eps, lo, hi float64) float64 {
	mid := 0.5 * (lo + hi)
	half := 0.5 * (hi - lo)
	sum := 0.0
	for i := range gl8Nodes {
		d := half * gl8Nodes[i]
		sum += gl8Weights[i] * (evalHyperbolicIntegrand(eps, mid-d) + evalHyperbolicIntegrand(eps, mid+d))
	}
	return half * sum
}

func adaptiveHyperbolic(eps, lo, hi, whole, tol float64, depth int) float64 {
	mid := 0.5 * (lo + hi)
	left := gl8Hyperbolic(eps, lo, mid)
	right := gl8Hyperbolic(eps, mid, hi)
	combined := left + right
	if depth == 0 || math.Abs(combined-whole) <= tol {
		return combined
	}
	return adaptiveHyperbolic(eps, lo, mid, left, 0.5*tol, depth-1) +
		adaptiveHyperbolic(eps, mid, hi, right, 0.5*tol, depth-1)
}

func polylineLength(pts []Pt) float64 {
	var total float64
	for i := 1; i < len(pts); i++ {
		total += segmentLength(pts[i-1], pts[i])
	}
	return total
}
