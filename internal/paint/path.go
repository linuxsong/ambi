// Package paint turns vector paths into anti-aliased RGBA pixels. It
// flattens curves and arcs into polylines, builds stroke outlines (caps,
// joins, dashes), rasterizes shapes with the nonzero or even-odd fill rule and
// colors the coverage with a solid color or a linear gradient. All of it is
// pure computation in physical pixels; the ui package draws the results as
// scene images (ADR-006).
package paint

import (
	"math"
	"slices"
)

// Pt is a point in physical pixels.
type Pt struct{ X, Y float64 }

type verb uint8

const (
	vMove verb = iota
	vLine
	vQuad
	vCubic
	vArc
	vClose
)

// Path records drawing commands in user units. The zero value is an empty
// path. Commands other than MoveTo without a current point start a new
// subpath at their first point.
type Path struct {
	verbs []verb
	args  []float32
}

// MoveTo starts a new subpath at (x, y).
func (p *Path) MoveTo(x, y float32) {
	p.verbs = append(p.verbs, vMove)
	p.args = append(p.args, x, y)
}

// LineTo adds a straight segment to (x, y).
func (p *Path) LineTo(x, y float32) {
	p.verbs = append(p.verbs, vLine)
	p.args = append(p.args, x, y)
}

// QuadTo adds a quadratic Bézier segment with control point (cx, cy).
func (p *Path) QuadTo(cx, cy, x, y float32) {
	p.verbs = append(p.verbs, vQuad)
	p.args = append(p.args, cx, cy, x, y)
}

// CubicTo adds a cubic Bézier segment with control points (c1x, c1y) and
// (c2x, c2y).
func (p *Path) CubicTo(c1x, c1y, c2x, c2y, x, y float32) {
	p.verbs = append(p.verbs, vCubic)
	p.args = append(p.args, c1x, c1y, c2x, c2y, x, y)
}

// Arc adds a circular arc around (cx, cy) with radius r from angle start to
// angle end (radians; 0 points right and angles grow clockwise on screen,
// since y points down). It is joined to the current point with a straight
// segment, or starts a new subpath when there is none. The sweep end-start
// is limited to one full turn; a negative sweep runs counterclockwise. A
// negative radius is treated as 0.
func (p *Path) Arc(cx, cy, r, start, end float32) {
	p.verbs = append(p.verbs, vArc)
	p.args = append(p.args, cx, cy, r, start, end)
}

// Close closes the current subpath with a straight segment to its start.
func (p *Path) Close() { p.verbs = append(p.verbs, vClose) }

// Empty reports whether the path has no commands.
func (p *Path) Empty() bool { return len(p.verbs) == 0 }

// NewPathCap returns an empty Path with preallocated backing capacity.
func NewPathCap(verbsCap, argsCap int) Path {
	var p Path
	if verbsCap > 0 {
		p.verbs = make([]verb, 0, verbsCap)
	}
	if argsCap > 0 {
		p.args = make([]float32, 0, argsCap)
	}
	return p
}

// CommandCount returns the number of commands recorded in p.
func (p *Path) CommandCount() int {
	if p == nil {
		return 0
	}
	return len(p.verbs)
}

// Clone returns an independent deep copy of p.
func (p *Path) Clone() Path {
	if p == nil {
		return Path{}
	}
	return Path{
		verbs: slices.Clone(p.verbs),
		args:  slices.Clone(p.args),
	}
}

// Transform maps user units to physical pixels.
// When hasMatrix is false, it applies a uniform scale followed by a
// translation: (x*Scale+DX, y*Scale+DY).
// When hasMatrix is true, it applies the full 2D affine matrix:
// (a*x + b*y + DX, c*x + d*y + DY).
type Transform struct {
	Scale, DX, DY float64
	hasMatrix     bool
	a, b, c, d    float64
}

// AffineTransform returns a 2D affine transform mapping (x, y) to
// (a*x + b*y + tx, c*x + d*y + ty). Pure uniform positive scale + translation
// is normalized to the fast Scale/DX/DY representation.
func AffineTransform(a, b, c, d, tx, ty float64) Transform {
	a, b, c, d, tx, ty = normZero(a), normZero(b), normZero(c), normZero(d), normZero(tx), normZero(ty)
	if b == 0 && c == 0 && a == d && a > 0 {
		return Transform{Scale: a, DX: tx, DY: ty}
	}
	return Transform{
		Scale:     max(math.Hypot(a, c), math.Hypot(b, d)),
		DX:        tx,
		DY:        ty,
		hasMatrix: true,
		a:         a,
		b:         b,
		c:         c,
		d:         d,
	}
}

// Matrix returns the full 2D affine coefficients [a b tx; c d ty].
func (t Transform) Matrix() (a, b, c, d, tx, ty float64) {
	if !t.hasMatrix {
		return t.Scale, 0, 0, t.Scale, t.DX, t.DY
	}
	return t.a, t.b, t.c, t.d, t.DX, t.DY
}

// IsUniformScale reports whether t is a pure uniform positive scale plus
// translation (no rotation, reflection, or skew).
func (t Transform) IsUniformScale() (scale, dx, dy float64, ok bool) {
	a, b, c, d, tx, ty := t.Matrix()
	if b == 0 && c == 0 && a == d && a > 0 {
		return a, tx, ty, true
	}
	return 0, 0, 0, false
}

// IsConformal reports whether t is a uniform positive/reflected similarity
// transform (uniform scale plus rotation/reflection, without anisotropic
// stretch or skew), returning the uniform scale factor.
func (t Transform) IsConformal() (scale float64, ok bool) {
	a, b, c, d, _, _ := t.Matrix()
	scale = math.Hypot(a, c)
	if !(scale > 0) || !finite(scale) {
		return 0, false
	}
	// The second column must be a quarter turn of the first in either
	// direction. Compare components to avoid underflow in dot products.
	eps := 1e-12 * scale
	if math.Abs(a-d) <= eps && math.Abs(b+c) <= eps ||
		math.Abs(a+d) <= eps && math.Abs(b-c) <= eps {
		return scale, true
	}
	return 0, false
}

// Apply maps user coordinates (x, y) to physical pixels.
func (t Transform) Apply(x, y float64) Pt {
	if !t.hasMatrix {
		return Pt{x*t.Scale + t.DX, y*t.Scale + t.DY}
	}
	return Pt{t.a*x + t.b*y + t.DX, t.c*x + t.d*y + t.DY}
}

// LinearRadii returns the physical x and y half-extents of a unit circle
// transformed by t's linear part: (hypot(a, b), hypot(c, d)).
func (t Transform) LinearRadii() (rx, ry float64) {
	if !t.hasMatrix {
		s := math.Abs(t.Scale)
		return s, s
	}
	return math.Hypot(t.a, t.b), math.Hypot(t.c, t.d)
}

// MaxScale returns the largest singular value of t's linear matrix.
func (t Transform) MaxScale() float64 {
	if !t.hasMatrix {
		return math.Abs(t.Scale)
	}
	// Normalize before taking sums so even the intermediate values fit.
	s := max(math.Abs(t.a), math.Abs(t.b), math.Abs(t.c), math.Abs(t.d))
	if s == 0 {
		return 0
	}
	a, b, c, d := t.a/s, t.b/s, t.c/s, t.d/s
	return (math.Hypot(a+d, b-c) + math.Hypot(a-d, b+c)) * 0.5 * s
}

// Finite reports whether all matrix components of t are finite.
func (t Transform) Finite() bool {
	a, b, c, d, tx, ty := t.Matrix()
	return finite(a) && finite(b) && finite(c) && finite(d) && finite(tx) && finite(ty)
}

// Contour is one flattened subpath. Pts has at least two points (possibly
// equal: a zero-length subpath); a subpath that is only a MoveTo is
// dropped.
//
// Smooth is optional: when nil, every vertex is treated as an explicit corner;
// when non-nil, len(Smooth) == len(Pts) and Smooth[i] is true for interior
// samples generated while flattening curves or arcs (explicit command vertices
// such as MoveTo, LineTo, curve/arc endpoints, command junctions and Close
// seams are false).
type Contour struct {
	Pts    []Pt
	Smooth []bool
	Closed bool
}

// maxCurveSegments bounds the segments one curve or arc is flattened to, so
// huge coordinates cannot make flattening slow.
const maxCurveSegments = 1024

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Flatten converts p to polylines in physical pixels, with curves and arcs
// approximated within tol pixels. ok is false, and nothing is returned,
// when a coordinate, radius or angle is NaN or infinite.
func Flatten(p *Path, t Transform, tol float64) (cs []Contour, ok bool) {
	return flatten(p, t, tol, 0, false)
}

// growSmooth ensures len(s) >= n, padding new entries with false.
func growSmooth(s []bool, n, capHint int) []bool {
	if len(s) >= n {
		return s
	}
	if cap(s) < n {
		grown := make([]bool, n, max(n, capHint))
		copy(grown, s)
		return grown
	}
	prev := len(s)
	s = s[:n]
	clear(s[prev:n])
	return s
}

// markCurveSmooth marks newly flattened interior curve vertices in
// [startLen, endLen-1) as smooth while keeping the explicit endpoint false.
func markCurveSmooth(s []bool, startLen, endLen, capHint int, track bool) []bool {
	if !track || endLen <= startLen+1 {
		return s
	}
	s = growSmooth(s, endLen, capHint)
	for i := startLen; i < endLen-1; i++ {
		s[i] = true
	}
	return s
}

type flattenOptions struct {
	tol         float64
	hw          float64
	trackSmooth bool
	stroke      bool
	trackDash   bool
}

func flatten(p *Path, t Transform, tol, hw float64, trackSmooth bool) (cs []Contour, ok bool) {
	cs, _, ok = flattenClipped(p, t, flattenOptions{tol: tol, hw: hw, trackSmooth: trackSmooth}, nil)
	return cs, ok
}

type flattener struct {
	t            Transform
	opts         flattenOptions
	clip         box
	hasClip      bool
	strokeCosH   float64
	strokeCosS   float64
	cs           []Contour
	dashSkips    []float64
	cur          []Pt
	curSmooth    []bool
	start, pen   Pt
	have         bool
	subpathSplit bool
	headContour  int
	subpathDist  float64
	curDashSkip  float64
}

func badPt(p Pt) bool { return !finite(p.X) || !finite(p.Y) }

func (fl *flattener) resetSubpath() {
	fl.subpathSplit = false
	fl.headContour = -1
	fl.subpathDist = 0
	fl.curDashSkip = 0
}

func (fl *flattener) flush(closed bool) {
	if len(fl.cur) >= 2 {
		if fl.curSmooth != nil {
			fl.curSmooth = growSmooth(fl.curSmooth, len(fl.cur), len(fl.cur))
		}
		if fl.opts.trackDash && fl.hasClip {
			fl.subpathDist += polylineLength(fl.cur)
		}
		fl.cs = append(fl.cs, Contour{
			Pts:    fl.cur,
			Smooth: fl.curSmooth,
			Closed: closed,
		})
		if fl.curDashSkip != 0 || fl.dashSkips != nil {
			if len(fl.dashSkips) < len(fl.cs)-1 {
				grown := make([]float64, len(fl.cs))
				copy(grown, fl.dashSkips)
				fl.dashSkips = grown
			} else {
				fl.dashSkips = append(fl.dashSkips, 0)
			}
			fl.dashSkips[len(fl.cs)-1] = fl.curDashSkip
		}
	}
	fl.cur = nil
	fl.curSmooth = nil
}

// begin makes sure a subpath is open, starting it at q if there is no
// current point.
func (fl *flattener) begin(q Pt) {
	if !fl.have {
		fl.start, fl.pen, fl.have = q, q, true
		fl.resetSubpath()
	}
	if fl.cur == nil {
		fl.cur = []Pt{fl.pen}
		fl.curDashSkip = fl.subpathDist
	}
}

func (fl *flattener) addArc(cx, cy, r, a0, a1 float64) bool {
	if !finite(cx) || !finite(cy) || !finite(r) || !finite(a0) || !finite(a1) {
		return false
	}
	c := fl.t.Apply(cx, cy)
	if badPt(c) {
		return false
	}
	r = max(r, 0)
	sweep := max(-2*math.Pi, min(2*math.Pi, a1-a0))
	if !fl.t.hasMatrix && fl.t.Scale >= 0 {
		pr := r * fl.t.Scale
		if !finite(pr) {
			return false
		}
		s := Pt{c.X + pr*math.Cos(a0), c.Y + pr*math.Sin(a0)}
		if badPt(s) {
			return false
		}
		if fl.hasClip && pr > 0 && arcExceedsSegmentCap(pr, sweep, fl.opts.tol, fl.opts.hw) {
			spec := newCircleArcSpec(c, pr, a0, sweep, s)
			return fl.emitClippedArc(&spec)
		}
		fl.begin(s)
		fl.cur = append(fl.cur, s)
		startLen := len(fl.cur)
		fl.cur = arc(fl.cur, c, pr, a0, a1, fl.opts.tol, fl.opts.hw)
		fl.curSmooth = markCurveSmooth(fl.curSmooth, startLen, len(fl.cur), cap(fl.cur), fl.opts.trackSmooth)
		fl.pen = fl.cur[len(fl.cur)-1]
		return true
	}
	ta, tb, tc, td, _, _ := fl.t.Matrix()
	ux, uy := ta*r, tc*r
	vx, vy := tb*r, td*r
	rEff := math.Hypot(math.Hypot(ux, uy), math.Hypot(vx, vy))
	if !finite(ux) || !finite(uy) || !finite(vx) || !finite(vy) || !finite(rEff) {
		return false
	}
	s := Pt{c.X + ux*math.Cos(a0) + vx*math.Sin(a0), c.Y + uy*math.Cos(a0) + vy*math.Sin(a0)}
	if badPt(s) {
		return false
	}
	if fl.hasClip && rEff > 0 && arcExceedsSegmentCap(rEff, sweep, fl.opts.tol, fl.opts.hw) {
		spec := newAffineArcSpec(c, ux, uy, vx, vy, rEff, a0, sweep, s)
		return fl.emitClippedArc(&spec)
	}
	fl.begin(s)
	fl.cur = append(fl.cur, s)
	startLen := len(fl.cur)
	fl.cur = affineArc(fl.cur, c, ux, uy, vx, vy, rEff, a0, a1, fl.opts.tol, fl.opts.hw)
	fl.curSmooth = markCurveSmooth(fl.curSmooth, startLen, len(fl.cur), cap(fl.cur), fl.opts.trackSmooth)
	fl.pen = fl.cur[len(fl.cur)-1]
	return true
}

func (fl *flattener) emitClippedArc(spec *arcSpec) bool {
	if !fl.opts.stroke {
		fl.begin(spec.startPt)
		fl.cur = append(fl.cur, spec.startPt)
		startLen := len(fl.cur)
		var ok bool
		fl.cur, ok = spec.emitClippedFill(fl.cur, fl.clip, fl.opts.tol)
		if !ok {
			return false
		}
		fl.curSmooth = markCurveSmooth(fl.curSmooth, startLen, len(fl.cur), cap(fl.cur), fl.opts.trackSmooth)
		fl.pen = fl.cur[len(fl.cur)-1]
		return true
	}
	return fl.emitClippedStrokeArc(spec)
}

func (fl *flattener) emitClippedStrokeArc(spec *arcSpec) bool {
	if !fl.have {
		fl.start, fl.pen, fl.have = spec.startPt, spec.startPt, true
		fl.resetSubpath()
	} else {
		if fl.cur == nil {
			fl.cur = []Pt{fl.pen}
			fl.curDashSkip = fl.subpathDist
		}
		if fl.cur[len(fl.cur)-1] != spec.startPt {
			fl.cur = append(fl.cur, spec.startPt)
		}
	}
	intervals, n := spec.visibleIntervals(fl.clip)
	step := arcStepAngle(spec.rEff, fl.opts.tol, fl.opts.hw)
	for i := range n {
		iv := intervals[i]
		if !iv.visible {
			fl.skipInvisibleStrokeInterval(spec, iv.s0, iv.s1)
			continue
		}
		if fl.cur == nil {
			p0 := spec.pointAt(iv.s0)
			if badPt(p0) {
				return false
			}
			fl.cur = []Pt{p0}
			fl.curDashSkip = fl.subpathDist
		}
		startLen := len(fl.cur)
		var ok bool
		fl.cur, ok = spec.subdivideInterval(fl.cur, iv.s0, iv.s1, step)
		if !ok {
			return false
		}
		fl.curSmooth = markCurveSmooth(fl.curSmooth, startLen, len(fl.cur), cap(fl.cur), fl.opts.trackSmooth)
	}
	endPt := spec.endPoint()
	if badPt(endPt) {
		return false
	}
	fl.pen = endPt
	if spec.fullCircle && len(fl.cur) > 0 {
		fl.cur[len(fl.cur)-1] = spec.startPt
	}
	return true
}

func (fl *flattener) skipInvisibleStrokeInterval(spec *arcSpec, s0, s1 float64) {
	if len(fl.cur) >= 2 {
		recordHead := !fl.subpathSplit && fl.headContour < 0 && fl.cur[0] == fl.start
		fl.flush(false)
		if recordHead {
			fl.headContour = len(fl.cs) - 1
		}
	}
	fl.cur = nil
	fl.curSmooth = nil
	fl.subpathSplit = true
	if fl.opts.trackDash {
		fl.subpathDist += spec.arcLength(s0, s1)
	}
}

func (fl *flattener) closeSubpath() {
	if !fl.subpathSplit {
		if fl.cur != nil {
			fl.flush(true)
		}
		fl.pen = fl.start
		fl.resetSubpath()
		return
	}
	if !fl.opts.trackDash && fl.headContour >= 0 {
		fl.mergeSplitClose()
	} else {
		if fl.pen != fl.start {
			if fl.cur == nil {
				fl.cur = []Pt{fl.pen, fl.start}
				fl.curDashSkip = fl.subpathDist
			} else {
				fl.cur = append(fl.cur, fl.start)
			}
		}
		fl.flush(false)
	}
	fl.pen = fl.start
	fl.resetSubpath()
}

func (fl *flattener) mergeSplitClose() {
	head := &fl.cs[fl.headContour]
	if fl.cur == nil {
		if fl.pen != fl.start {
			head.Pts = append([]Pt{fl.pen}, head.Pts...)
			if head.Smooth != nil {
				head.Smooth = append([]bool{false}, head.Smooth...)
			}
		}
		return
	}
	headPts, headSmooth := head.Pts, head.Smooth
	if fl.pen == fl.start && len(headPts) > 0 {
		headPts = headPts[1:]
		if len(headSmooth) > 0 {
			headSmooth = headSmooth[1:]
		}
	}
	mergedPts := make([]Pt, 0, len(fl.cur)+len(headPts))
	mergedPts = append(mergedPts, fl.cur...)
	mergedPts = append(mergedPts, headPts...)
	var mergedSmooth []bool
	if fl.curSmooth != nil || head.Smooth != nil {
		mergedSmooth = make([]bool, len(mergedPts))
		copy(mergedSmooth, fl.curSmooth)
		copy(mergedSmooth[len(fl.cur):], headSmooth)
	}
	head.Pts = mergedPts
	head.Smooth = mergedSmooth
	fl.cur = nil
	fl.curSmooth = nil
}

func flattenClipped(p *Path, t Transform, opts flattenOptions, clip *box) (cs []Contour, dashSkips []float64, ok bool) {
	if p == nil || !t.Finite() {
		return nil, nil, false
	}
	if !(opts.tol > 0) {
		opts.tol = 0.25
	}
	if !(opts.hw > 0) || !finite(opts.hw) {
		opts.hw = 0
	}
	fl := flattener{t: t, opts: opts, headContour: -1}
	if clip != nil && boxValid(*clip) {
		fl.clip = *clip
		fl.hasClip = true
	}
	if opts.hw > 0 {
		fl.strokeCosH = arcHalfCosMax
		if opts.hw < math.MaxFloat64-opts.tol {
			fl.strokeCosH = min(arcHalfCosMax, max(arcHalfCosMin, opts.hw/(opts.hw+opts.tol)))
		}
		fl.strokeCosS = 2*fl.strokeCosH*fl.strokeCosH - 1
	}
	a := p.args
	for _, v := range p.verbs {
		switch v {
		case vMove:
			fl.flush(false)
			q := t.Apply(float64(a[0]), float64(a[1]))
			a = a[2:]
			if badPt(q) {
				return nil, nil, false
			}
			fl.start, fl.pen, fl.have = q, q, true
			fl.resetSubpath()
			fl.cur = []Pt{q}
		case vLine:
			q := t.Apply(float64(a[0]), float64(a[1]))
			a = a[2:]
			if badPt(q) {
				return nil, nil, false
			}
			fl.begin(q)
			fl.cur = append(fl.cur, q)
			fl.pen = q
		case vQuad:
			c, q := t.Apply(float64(a[0]), float64(a[1])), t.Apply(float64(a[2]), float64(a[3]))
			a = a[4:]
			if badPt(c) || badPt(q) {
				return nil, nil, false
			}
			fl.begin(c)
			startLen := len(fl.cur)
			fl.cur = quad(fl.cur, fl.pen, c, q, opts.tol, fl.strokeCosS, opts.hw > 0)
			fl.curSmooth = markCurveSmooth(fl.curSmooth, startLen, len(fl.cur), cap(fl.cur), opts.trackSmooth)
			fl.pen = q
		case vCubic:
			c1 := t.Apply(float64(a[0]), float64(a[1]))
			c2 := t.Apply(float64(a[2]), float64(a[3]))
			q := t.Apply(float64(a[4]), float64(a[5]))
			a = a[6:]
			if badPt(c1) || badPt(c2) || badPt(q) {
				return nil, nil, false
			}
			fl.begin(c1)
			startLen := len(fl.cur)
			fl.cur = cubic(fl.cur, fl.pen, c1, c2, q, opts.tol, fl.strokeCosH, opts.hw > 0)
			fl.curSmooth = markCurveSmooth(fl.curSmooth, startLen, len(fl.cur), cap(fl.cur), opts.trackSmooth)
			fl.pen = q
		case vArc:
			ok := fl.addArc(float64(a[0]), float64(a[1]), float64(a[2]), float64(a[3]), float64(a[4]))
			a = a[5:]
			if !ok {
				return nil, nil, false
			}
		case vClose:
			fl.closeSubpath()
		}
	}
	fl.flush(false)
	return fl.cs, fl.dashSkips, true
}

func segments(n float64) int {
	if !(n >= 1) {
		return 1
	}
	return int(min(math.Ceil(n), maxCurveSegments))
}

// quad appends the flattened quadratic p0-c-p1 (without p0). Uniform steps
// keep the chord error |p0-2c+p1|/(4n²) within tol.
func quad(out []Pt, p0, c, p1 Pt, tol, cosStep float64, stroke bool) []Pt {
	if stroke {
		return quadStroke(out, p0, c, p1, tol, cosStep, 10)
	}
	dd := math.Hypot(p0.X-2*c.X+p1.X, p0.Y-2*c.Y+p1.Y)
	n := segments(math.Sqrt(dd / (4 * tol)))
	for i := 1; i < n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		out = append(out, Pt{u*u*p0.X + 2*u*t*c.X + t*t*p1.X, u*u*p0.Y + 2*u*t*c.Y + t*t*p1.Y})
	}
	return append(out, p1)
}

// cubic appends the flattened cubic (without p0). Its second derivative is
// at most 6*max(|p0-2c1+c2|, |c1-2c2+p1|), so n uniform steps err by at
// most that over 8n².
func cubic(out []Pt, p0, c1, c2, p1 Pt, tol, cosHalf float64, stroke bool) []Pt {
	if stroke {
		return cubicStroke(out, p0, c1, c2, p1, tol, cosHalf, 10)
	}
	d1 := math.Hypot(p0.X-2*c1.X+c2.X, p0.Y-2*c1.Y+c2.Y)
	d2 := math.Hypot(c1.X-2*c2.X+p1.X, c1.Y-2*c2.Y+p1.Y)
	n := segments(math.Sqrt(0.75 * max(d1, d2) / tol))
	for i := 1; i < n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		a, b, cc, d := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
		out = append(out, Pt{a*p0.X + b*c1.X + cc*c2.X + d*p1.X, a*p0.Y + b*c1.Y + cc*c2.Y + d*p1.Y})
	}
	return append(out, p1)
}

func midPt(a, b Pt) Pt { return Pt{0.5*a.X + 0.5*b.X, 0.5*a.Y + 0.5*b.Y} }

// polyTurnOK reports whether consecutive non-zero control edges turn within acos(cosLim).
func polyTurnOK(cosLim float64, pts [4]Pt, n int) bool {
	var prev Pt
	have := false
	for i := 1; i < n; i++ {
		dx, dy := pts[i].X-pts[i-1].X, pts[i].Y-pts[i-1].Y
		l := math.Hypot(dx, dy)
		if !(l > 0) || math.IsInf(l, 0) {
			continue
		}
		u := Pt{dx / l, dy / l}
		if have && float64(prev.X*u.X)+float64(prev.Y*u.Y) < cosLim {
			return false
		}
		prev, have = u, true
	}
	return true
}

func quadStroke(out []Pt, p0, c, p1 Pt, tol, cosStep float64, depth int) []Pt {
	if depth == 0 || (math.Hypot(p0.X-2*c.X+p1.X, p0.Y-2*c.Y+p1.Y) <= 4*tol && polyTurnOK(cosStep, [4]Pt{p0, c, p1}, 3)) {
		return append(out, p1)
	}
	m0, m1 := midPt(p0, c), midPt(c, p1)
	mid := midPt(m0, m1)
	out = quadStroke(out, p0, m0, mid, tol, cosStep, depth-1)
	return quadStroke(out, mid, m1, p1, tol, cosStep, depth-1)
}

func cubicStroke(out []Pt, p0, c1, c2, p1 Pt, tol, cosHalf float64, depth int) []Pt {
	d1 := math.Hypot(p0.X-2*c1.X+c2.X, p0.Y-2*c1.Y+c2.Y)
	d2 := math.Hypot(c1.X-2*c2.X+p1.X, c1.Y-2*c2.Y+p1.Y)
	if depth == 0 || (0.75*max(d1, d2) <= tol && polyTurnOK(cosHalf, [4]Pt{p0, c1, c2, p1}, 4)) {
		return append(out, p1)
	}
	p01, p12, p23 := midPt(p0, c1), midPt(c1, c2), midPt(c2, p1)
	p012, p123 := midPt(p01, p12), midPt(p12, p23)
	mid := midPt(p012, p123)
	out = cubicStroke(out, p0, p01, p012, mid, tol, cosHalf, depth-1)
	return cubicStroke(out, mid, p123, p23, p1, tol, cosHalf, depth-1)
}

func arcSteps(r, sweep, tol, hw float64) int {
	n := 1
	if hw > 0 {
		rStep := r + hw
		if rStep < math.MaxFloat64-tol {
			step := 2 * math.Acos(max(-1, rStep/(rStep+tol)))
			n = segments(math.Abs(sweep) / step)
		} else {
			n = maxCurveSegments
		}
	} else if r > tol/2 {
		// A chord spanning step radians sags r(1-cos(step/2)) <= tol.
		step := 2 * math.Acos(max(-1, 1-tol/r))
		n = segments(math.Abs(sweep) / step)
	}
	return max(n, int(math.Ceil(math.Abs(sweep)/(math.Pi/2)))) // at least 4 per turn
}

// arc appends the points of an arc after its start point.
func arc(out []Pt, c Pt, r, a0, a1, tol, hw float64) []Pt {
	if !finite(c.X) || !finite(c.Y) || !finite(r) || !(r > 0) || !finite(a0) || !finite(a1) {
		return out
	}
	sweep := max(-2*math.Pi, min(2*math.Pi, a1-a0))
	if !finite(sweep) || sweep == 0 {
		return out
	}
	n := arcSteps(r, sweep, tol, hw)
	start := len(out)
	for i := 1; i <= n; i++ {
		a := a0 + sweep*float64(i)/float64(n)
		pt := Pt{c.X + r*math.Cos(a), c.Y + r*math.Sin(a)}
		if !finite(pt.X) || !finite(pt.Y) {
			return out[:start]
		}
		out = append(out, pt)
	}
	if math.Abs(sweep) == 2*math.Pi && start > 0 {
		out[len(out)-1] = out[start-1]
	}
	return out
}

// affineArc appends the points of an affine-transformed arc (elliptical arc)
// after its start point.
func affineArc(out []Pt, c Pt, ux, uy, vx, vy, rEff, a0, a1, tol, hw float64) []Pt {
	if !finite(c.X) || !finite(c.Y) || !finite(ux) || !finite(uy) || !finite(vx) || !finite(vy) ||
		!finite(rEff) || !(rEff > 0) || !finite(a0) || !finite(a1) {
		return out
	}
	sweep := max(-2*math.Pi, min(2*math.Pi, a1-a0))
	if !finite(sweep) || sweep == 0 {
		return out
	}
	n := arcSteps(rEff, sweep, tol, hw)
	start := len(out)
	for i := 1; i <= n; i++ {
		a := a0 + sweep*float64(i)/float64(n)
		cs, sn := math.Cos(a), math.Sin(a)
		pt := Pt{c.X + ux*cs + vx*sn, c.Y + uy*cs + vy*sn}
		if !finite(pt.X) || !finite(pt.Y) {
			return out[:start]
		}
		out = append(out, pt)
	}
	if math.Abs(sweep) == 2*math.Pi && start > 0 {
		out[len(out)-1] = out[start-1]
	}
	return out
}
