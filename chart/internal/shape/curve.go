package shape

import "math"

// Curve selects how consecutive points are joined.
type Curve int

const (
	// Linear joins points with straight segments (d3.curveLinear).
	Linear Curve = iota
	// MonotoneX is a cubic spline that preserves monotonicity in y when x
	// is monotonic (d3.curveMonotoneX, Steffen 1990).
	MonotoneX
	// StepAfter holds each y until the next x (d3.curveStepAfter).
	StepAfter
)

// curve is d3-shape's curve protocol. line follows d3's _line: NaN for a
// plain line, 0 for an area's top line and 1 for its reversed baseline.
type curve interface {
	areaStart()
	areaEnd()
	lineStart()
	lineEnd()
	point(x, y float64)
}

func newCurve(c Curve, p *path) curve {
	switch c {
	case MonotoneX:
		return &monotoneX{p: p, line: math.NaN()}
	case StepAfter:
		return &step{p: p, line: math.NaN(), t: 1}
	default:
		return &linear{p: p, line: math.NaN()}
	}
}

// truthy is JavaScript truthiness for numbers.
func truthy(v float64) bool { return v != 0 && !math.IsNaN(v) }

// closeSegment is d3's lineEnd test: an area's baseline closes the
// polygon, and an isolated point of a plain line becomes "M x,y Z".
func closeSegment(p *path, line float64, n int) {
	if truthy(line) || (line != 0 && n == 1) {
		p.close()
	}
}

type linear struct {
	p    *path
	line float64
	n    int
}

func (c *linear) areaStart() { c.line = 0 }
func (c *linear) areaEnd()   { c.line = math.NaN() }
func (c *linear) lineStart() { c.n = 0 }
func (c *linear) lineEnd() {
	closeSegment(c.p, c.line, c.n)
	c.line = 1 - c.line
}
func (c *linear) point(x, y float64) {
	if c.n == 0 && !truthy(c.line) {
		c.p.moveTo(x, y)
	} else {
		c.p.lineTo(x, y)
	}
	c.n = min(c.n+1, 2)
}

type step struct {
	p    *path
	line float64
	t    float64 // 1 for step-after; flips to 0 for an area's baseline
	n    int
	x, y float64
}

func (c *step) areaStart() { c.line = 0; c.t = 1 }
func (c *step) areaEnd()   { c.line = math.NaN() }
func (c *step) lineStart() { c.x, c.y, c.n = math.NaN(), math.NaN(), 0 }
func (c *step) lineEnd() {
	if 0 < c.t && c.t < 1 && c.n == 2 {
		c.p.lineTo(c.x, c.y)
	}
	closeSegment(c.p, c.line, c.n)
	if c.line >= 0 {
		c.t, c.line = 1-c.t, 1-c.line
	}
}
func (c *step) point(x, y float64) {
	if c.n == 0 {
		c.n = 1
		if truthy(c.line) {
			c.p.lineTo(x, y)
		} else {
			c.p.moveTo(x, y)
		}
	} else {
		c.n = 2
		if c.t <= 0 {
			c.p.lineTo(c.x, y)
			c.p.lineTo(x, y)
		} else {
			x1 := float64(c.x*(1-c.t)) + float64(x*c.t) // no FMA, as in JavaScript
			c.p.lineTo(x1, c.y)
			c.p.lineTo(x1, y)
		}
	}
	c.x, c.y = x, y
}

type monotoneX struct {
	p              *path
	line           float64
	n              int
	x0, y0, x1, y1 float64
	t0             float64
}

func (c *monotoneX) areaStart() { c.line = 0 }
func (c *monotoneX) areaEnd()   { c.line = math.NaN() }
func (c *monotoneX) lineStart() {
	nan := math.NaN()
	c.x0, c.x1, c.y0, c.y1, c.t0 = nan, nan, nan, nan, nan
	c.n = 0
}
func (c *monotoneX) lineEnd() {
	switch c.n {
	case 2:
		c.p.lineTo(c.x1, c.y1)
	case 3:
		c.hermite(c.t0, c.slope2(c.t0))
	}
	closeSegment(c.p, c.line, c.n)
	c.line = 1 - c.line
}
func (c *monotoneX) point(x, y float64) {
	if x == c.x1 && y == c.y1 {
		return // coincident points are ignored
	}
	t1 := math.NaN()
	switch c.n {
	case 0:
		c.n = 1
		if truthy(c.line) {
			c.p.lineTo(x, y)
		} else {
			c.p.moveTo(x, y)
		}
	case 1:
		c.n = 2
	case 2:
		c.n = 3
		t1 = c.slope3(x, y)
		c.hermite(c.slope2(t1), t1)
	default:
		t1 = c.slope3(x, y)
		c.hermite(c.t0, t1)
	}
	c.x0, c.x1 = c.x1, x
	c.y0, c.y1 = c.y1, y
	c.t0 = t1
}

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

// orZero is JavaScript's (h || other < 0 && -0) used as a divisor: h, or a
// signed zero when h is 0 or NaN.
func orZero(h, other float64) float64 {
	if truthy(h) {
		return h
	}
	if other < 0 {
		return math.Copysign(0, -1)
	}
	return 0
}

// slope3 is the Steffen tangent at (x1, y1) given the next point.
func (c *monotoneX) slope3(x2, y2 float64) float64 {
	h0 := c.x1 - c.x0
	h1 := x2 - c.x1
	s0 := (c.y1 - c.y0) / orZero(h0, h1)
	s1 := (y2 - c.y1) / orZero(h1, h0)
	p := (float64(s0*h1) + float64(s1*h0)) / (h0 + h1) // no FMA, as in JavaScript
	r := (sign(s0) + sign(s1)) * math.Min(math.Min(math.Abs(s0), math.Abs(s1)), 0.5*math.Abs(p))
	if !truthy(r) {
		return 0
	}
	return r
}

// slope2 is the one-sided tangent at an end point.
func (c *monotoneX) slope2(t float64) float64 {
	if h := c.x1 - c.x0; truthy(h) {
		return (3*(c.y1-c.y0)/h - t) / 2
	}
	return t
}

// hermite emits the Bézier segment from (x0, y0) to (x1, y1) with tangents
// t0 and t1.
func (c *monotoneX) hermite(t0, t1 float64) {
	dx := (c.x1 - c.x0) / 3
	// The conversions prevent FMA fusion so results match JavaScript.
	c.p.cubicTo(c.x0+dx, c.y0+float64(dx*t0), c.x1-dx, c.y1-float64(dx*t1), c.x1, c.y1)
}
