package shape

import "math"

const (
	arcEpsilon  = 1e-12 // d3-shape's epsilon
	pathEpsilon = 1e-6  // d3-path's epsilon
)

// Sector returns the outline of an annular sector centered at (cx, cy)
// like d3.arc() without corner radius: radii inner and outer (swapped if
// inner > outer; inner 0 gives a pie wedge), angles in radians clockwise
// from 12 o'clock, and the pad angle of a Slice. Padding keeps a gap of
// roughly constant width between slices: both edges move inward by the
// pad angle measured at the pad radius sqrt(inner²+outer²), so the inner
// edge loses a larger angle and collapses to a point when too narrow. A
// sweep of a full turn gives a circle or a ring (outer clockwise, inner
// counter-clockwise, for the nonzero fill rule). Circular arcs are cubic
// Béziers of at most 90 degrees each (radial error below 0.03% of the
// radius).
func Sector(cx, cy, inner, outer, start, end, pad float64) []Cmd {
	p := &path{}
	r0, r1 := inner, outer
	a0, a1 := start-math.Pi/2, end-math.Pi/2
	da := math.Abs(a1 - a0)
	cw := a1 > a0
	if r1 < r0 {
		r0, r1 = r1, r0
	}
	switch {
	case !(r1 > arcEpsilon): // a point
		p.moveTo(0, 0)
	case da > tau-arcEpsilon: // a circle or ring
		p.moveTo(r1*math.Cos(a0), r1*math.Sin(a0))
		p.arc(r1, a0, a1, !cw)
		if r0 > arcEpsilon {
			p.moveTo(r0*math.Cos(a1), r0*math.Sin(a1))
			p.arc(r0, a1, a0, cw)
		}
	default: // a circular or annular sector
		a01, a11, a00, a10 := a0, a1, a0, a1
		da0, da1 := da, da
		ap := pad / 2
		rp := 0.0
		if ap > arcEpsilon {
			rp = math.Sqrt(float64(r0*r0) + float64(r1*r1)) // no FMA, as in JavaScript
		}
		if rp > arcEpsilon {
			p0 := asin(rp / r0 * math.Sin(ap))
			p1 := asin(rp / r1 * math.Sin(ap))
			if da0 -= float64(p0 * 2); da0 > arcEpsilon {
				if !cw {
					p0 = -p0
				}
				a00 += p0
				a10 -= p0
			} else {
				da0 = 0
				a00 = (a0 + a1) / 2
				a10 = a00
			}
			if da1 -= float64(p1 * 2); da1 > arcEpsilon {
				if !cw {
					p1 = -p1
				}
				a01 += p1
				a11 -= p1
			} else {
				da1 = 0
				a01 = (a0 + a1) / 2
				a11 = a01
			}
		}
		x01, y01 := r1*math.Cos(a01), r1*math.Sin(a01)
		x10, y10 := r0*math.Cos(a10), r0*math.Sin(a10)
		p.moveTo(x01, y01)
		if da1 > arcEpsilon { // otherwise the sector collapsed to a line
			p.arc(r1, a01, a11, !cw)
		}
		if !(r0 > arcEpsilon) || !(da0 > arcEpsilon) {
			p.lineTo(x10, y10)
		} else {
			p.arc(r0, a10, a00, cw)
		}
	}
	p.close()
	if cx != 0 || cy != 0 {
		for i := range p.cmds {
			c := &p.cmds[i]
			c.P.X, c.P.Y = c.P.X+cx, c.P.Y+cy
			c.C1.X, c.C1.Y = c.C1.X+cx, c.C1.Y+cy
			c.C2.X, c.C2.Y = c.C2.X+cx, c.C2.Y+cy
		}
	}
	return p.cmds
}

// asin is d3-shape's clamped asin.
func asin(x float64) float64 {
	switch {
	case x >= 1:
		return math.Pi / 2
	case x <= -1:
		return -math.Pi / 2
	}
	return math.Asin(x)
}

// arc is d3-path's arc centered at the origin, in standard angles (0 along
// +x, increasing towards +y), with the elliptical arcs replaced by cubic
// Béziers. It moves or lines to the arc's start first.
func (p *path) arc(r, a0, a1 float64, ccw bool) {
	dx, dy := r*math.Cos(a0), r*math.Sin(a0)
	da := a1 - a0
	if ccw {
		da = a0 - a1
	}
	if !p.has {
		p.moveTo(dx, dy)
	} else if math.Abs(p.cur.X-dx) > pathEpsilon || math.Abs(p.cur.Y-dy) > pathEpsilon {
		p.lineTo(dx, dy)
	}
	if r == 0 {
		return
	}
	if da < 0 {
		da = math.Mod(da, tau) + tau
	}
	dir := 1.0
	if ccw {
		dir = -1
	}
	switch {
	case da > tau-pathEpsilon: // a full circle, drawn as two halves
		p.arcCubics(r, a0, dir*math.Pi, Point{-dx, -dy})
		p.arcCubics(r, a0+dir*math.Pi, dir*math.Pi, Point{dx, dy})
	case da > pathEpsilon:
		p.arcCubics(r, a0, dir*da, Point{r * math.Cos(a1), r * math.Sin(a1)})
	}
}

// arcCubics appends cubic Béziers approximating the arc of radius r from
// angle a by the signed sweep, ending exactly at end.
func (p *path) arcCubics(r, a, sweep float64, end Point) {
	n := max(1, int(math.Ceil(math.Abs(sweep)/(math.Pi/2)-1e-9)))
	th := sweep / float64(n)
	k := 4.0 / 3.0 * math.Tan(th/4) * r
	for i := range n {
		b := a + th
		ca, sa := math.Cos(a), math.Sin(a)
		cb, sb := math.Cos(b), math.Sin(b)
		e := Point{r * cb, r * sb}
		if i == n-1 {
			e = end
		}
		p.cubicTo(p.cur.X-k*sa, p.cur.Y+k*ca, e.X+k*sb, e.Y-k*cb, e.X, e.Y)
		a = b
	}
}
