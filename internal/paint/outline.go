package paint

import (
	"math"
	"sync"
)

// Bounds of cos(α/2) for the step angle α of round joins, caps and dots: at
// most a quarter turn per step, and at least 0.0126 rad so that one half
// turn takes at most 249 steps however wide the stroke.
const (
	arcHalfCosMin = 0.7071067811865476 // cos(π/4)
	arcHalfCosMax = 1 - 2e-5
	maxArcSteps   = 1024 // loop guard; the bounds above stop arcs first

	// Pool retention caps for outliner scratch buffers.
	maxPooledOutlinerPts    = 8192
	maxPooledOutlinerSmooth = 8192
)

// outliner builds stroke outlines; see StrokeOutline. Its slices are
// scratch reused through outliners and trimmed to pool caps on return.
type outliner struct {
	s           *Shape
	hw          float64 // half width
	cap         Cap
	join        Join
	miter2      float64 // squared miter limit
	cosA, sinA  float64 // rotation by the round step angle α
	arcLim      float64 // about hw²·cos α: arcs stop within α of their end
	eps         float64 // vertex deduplication threshold
	pts         []Pt    // deduplicated contour
	smooth      []bool  // per-vertex smooth flags aligned with pts (nil when all sharp)
	dirs        []Pt    // unit direction of each segment of pts
	piece       []Pt    // current dash
	pieceSmooth []bool  // per-vertex smooth flags aligned with piece (nil when all sharp)
}

func (o *outliner) trim() {
	if o == nil {
		return
	}
	o.s = nil
	o.pts = capScratchSlice(o.pts, maxPooledOutlinerPts)
	o.dirs = capScratchSlice(o.dirs, maxPooledOutlinerPts)
	o.piece = capScratchSlice(o.piece, maxPooledOutlinerPts)
	o.smooth = capScratchSlice(o.smooth, maxPooledOutlinerSmooth)
	o.pieceSmooth = capScratchSlice(o.pieceSmooth, maxPooledOutlinerSmooth)
}

var outliners = sync.Pool{New: func() any { return new(outliner) }}

// StrokeOutline appends to dst the outline of cs stroked with st, following
// SVG's stroke semantics (ADR-093 §4.2). Each open subpath becomes one
// polygon: along one side, the end cap, back along the other side and the
// start cap. Each closed subpath becomes an outer and an inner ring. Inner
// joins pass through the vertex instead of intersecting offset lines, so the
// outline overlaps itself; it is the sum of positively wound pieces (segment
// rectangles, outer joins and caps), and CoverageUnion covers the stroke
// area exactly once. Round joins, caps and zero-length subpaths are
// flattened so that chords sag at most tol pixels. Caps, joins, the miter
// limit, zero-length subpaths and dashes behave as in Stroke.
//
// No trigonometric function is used and every product is rounded
// explicitly (D1108), so the outline is the same on every architecture. A
// width that is not positive and finite strokes nothing. dst.FillRule is
// left unchanged. Under standard IEEE-754 float64 arithmetic without prior
// viewport clipping, stroke offsets and dash phases rely on representable local
// ULP resolution around the contour vertices (paths placed at ±1e308 where 1
// ULP far exceeds pixel width or dash periods collapse normal/dash deltas
// without distorting ordinary finite coordinates).
func StrokeOutline(dst *Shape, cs []Contour, st StrokeStyle, tol float64) {
	strokeOutline(dst, cs, nil, st, tol, 0)
}

func strokeOutline(dst *Shape, cs []Contour, dashSkips []float64, st StrokeStyle, tol, eps float64) {
	if !(st.Width > 0) || !finite(st.Width) {
		return
	}
	o := outliners.Get().(*outliner)
	o.init(dst, st, tol, eps)
	var dashInline [inlineDashEntries]float64
	dash := dashPattern(st.Dash, &dashInline)
	budget := maxDashes
	for i, c := range cs {
		var cSmooth []bool
		if o.join != JoinRound {
			cSmooth = c.Smooth
		}
		pts, smooth := o.dedup(c.Pts, cSmooth, c.Closed)
		if dash != nil && budget > 0 && len(pts) > 0 {
			np, ne := len(dst.Pts), len(dst.Ends)
			var dashSkip float64
			if i < len(dashSkips) {
				dashSkip = dashSkips[i]
			}
			budget = o.dashed(pts, smooth, c.Closed, dash, st.DashOffset, dashSkip, budget)
			if budget >= 0 {
				continue
			}
			// Discard only this contour's partial dashes and draw solid from here on.
			dst.Pts, dst.Ends = dst.Pts[:np], dst.Ends[:ne]
			dash = nil
		}
		o.solid(pts, smooth, c.Closed)
	}
	o.trim()
	outliners.Put(o)
}

func (o *outliner) init(dst *Shape, st StrokeStyle, tol, eps float64) {
	if !(eps > 0) {
		eps = 1e-9
	}
	o.s = dst
	o.hw = st.Width / 2
	o.cap, o.join = st.Cap, st.Join
	o.eps = eps
	l := st.effectiveMiterLimit()
	o.miter2 = float64(l * l)
	// A chord of angle α sags hw·(1-cos(α/2)) from the arc.
	c := 1 - tol/o.hw
	if !(c <= arcHalfCosMax) {
		c = arcHalfCosMax
	}
	if !(c >= arcHalfCosMin) {
		c = arcHalfCosMin
	}
	cc := float64(c * c)
	o.cosA = float64(2*cc) - 1
	o.sinA = float64(2*c) * math.Sqrt(1-cc)
	// A remaining turn within rounding of α takes no extra step. Leave arcLim
	// NaN when hw² overflows so arc compares normalized unit vectors instead.
	if hw2 := float64(o.hw * o.hw); finite(hw2) {
		o.arcLim = float64(hw2 * (o.cosA - 1e-9))
	} else {
		o.arcLim = math.NaN()
	}
}

// dedup copies finite pts without repeated points (and, for closed contours, a
// last point equal to the first) into o.pts. When smooth has the same length as
// pts, it writes aligned flags into o.smooth and conservatively ANDs flags
// whenever vertices collapse so explicit corners are never swallowed by
// adjacent curve samples.
func (o *outliner) dedup(pts []Pt, smooth []bool, closed bool) ([]Pt, []bool) {
	if cap(o.pts) < len(pts) {
		o.pts = make([]Pt, 0, len(pts))
	}
	out := o.pts[:0]
	track := len(smooth) == len(pts) && len(pts) > 0
	var outSmooth []bool
	if track {
		if cap(o.smooth) < len(pts) {
			o.smooth = make([]bool, 0, len(pts))
		}
		outSmooth = o.smooth[:0]
	}
	for i, p := range pts {
		if !finite(p.X) || !finite(p.Y) {
			continue
		}
		if n := len(out); n > 0 && o.near(out[n-1], p) {
			if track {
				outSmooth[n-1] = outSmooth[n-1] && smooth[i]
			}
			continue
		}
		out = append(out, p)
		if track {
			outSmooth = append(outSmooth, smooth[i])
		}
	}
	if closed && len(out) > 1 && o.near(out[0], out[len(out)-1]) {
		if track {
			outSmooth[0] = outSmooth[0] && outSmooth[len(out)-1]
			outSmooth = outSmooth[:len(out)-1]
		}
		out = out[:len(out)-1]
	}
	o.pts = out
	if track {
		o.smooth = outSmooth
	}
	return out, outSmooth
}

// directions sets o.dirs[i] to the unit direction from pts[i] to the next
// point, wrapping around when closed.
func (o *outliner) directions(pts []Pt, closed bool) []Pt {
	need := len(pts)
	if !closed && need > 0 {
		need--
	}
	if cap(o.dirs) < need {
		o.dirs = make([]Pt, 0, need)
	}
	d := o.dirs[:0]
	limit := len(pts)
	if closed && limit > 0 {
		limit++
	}
	for i := 1; i < limit; i++ {
		a := pts[i-1]
		b := pts[0]
		if i < len(pts) {
			b = pts[i]
		}
		dx, dy := b.X-a.X, b.Y-a.Y
		l := math.Sqrt(float64(dx*dx) + float64(dy*dy))
		if l > 0 && l-l == 0 {
			d = append(d, Pt{dx / l, dy / l})
		} else {
			d = append(d, directionSlow(a, b, dx, dy))
		}
	}
	o.dirs = d
	return d
}

//go:noinline
func directionSlow(a, b Pt, dx, dy float64) Pt {
	if !finite(dx) || !finite(dy) {
		dx = float64(0.5*b.X) - float64(0.5*a.X)
		dy = float64(0.5*b.Y) - float64(0.5*a.Y)
	}
	l := math.Hypot(dx, dy)
	if l == 0 {
		return Pt{}
	}
	if math.IsInf(l, 0) {
		dx, dy = 0.5*dx, 0.5*dy
		l = math.Hypot(dx, dy)
	}
	return Pt{dx / l, dy / l}
}

func segmentLength(a, b Pt) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	l := math.Sqrt(float64(dx*dx) + float64(dy*dy))
	if l > 0 && l-l == 0 {
		return l
	}
	if dx == 0 && dy == 0 {
		return 0
	}
	return segmentLengthSlow(dx, dy)
}

//go:noinline
func segmentLengthSlow(dx, dy float64) float64 {
	return math.Hypot(dx, dy)
}

func isSmoothAt(smooth []bool, i int) bool {
	return i < len(smooth) && smooth[i]
}

func appendSmooth(s []bool, track, v bool) []bool {
	if !track {
		return s
	}
	return append(s, v)
}

func (o *outliner) solid(pts []Pt, smooth []bool, closed bool) {
	switch {
	case len(pts) == 0:
	case len(pts) == 1:
		o.dot(pts[0], Pt{X: 1})
	case closed:
		o.ring(pts, smooth)
	default:
		o.open(pts, smooth)
	}
}

// open adds the outline of an open polyline of distinct consecutive
// points as one polygon.
func (o *outliner) open(pts []Pt, smooth []bool) {
	d := o.directions(pts, false)
	n := len(pts)
	o.emit(o.offset(pts[0], d[0]))
	for i := 1; i < n-1; i++ {
		o.joinAt(pts[i], d[i-1], d[i], isSmoothAt(smooth, i))
	}
	o.emit(o.offset(pts[n-1], d[n-2]))
	o.capAt(pts[n-1], d[n-2])
	o.emit(o.offset(pts[n-1], neg(d[n-2])))
	for i := n - 2; i >= 1; i-- {
		o.joinAt(pts[i], neg(d[i]), neg(d[i-1]), isSmoothAt(smooth, i))
	}
	o.emit(o.offset(pts[0], neg(d[0])))
	o.capAt(pts[0], neg(d[0]))
	o.end()
}

// ring adds the two rings of a closed polygon: its left side forward and
// its left side backward, one of which winds the other way and makes the
// hole.
func (o *outliner) ring(pts []Pt, smooth []bool) {
	d := o.directions(pts, true)
	n := len(pts)
	o.joinAt(pts[0], d[n-1], d[0], isSmoothAt(smooth, 0))
	for i := 1; i < n; i++ {
		o.joinAt(pts[i], d[i-1], d[i], isSmoothAt(smooth, i))
	}
	o.end()
	for i := n - 1; i >= 1; i-- {
		o.joinAt(pts[i], neg(d[i]), neg(d[i-1]), isSmoothAt(smooth, i))
	}
	o.joinAt(pts[0], neg(d[0]), neg(d[n-1]), isSmoothAt(smooth, 0))
	o.end()
}

func neg(d Pt) Pt { return Pt{-d.X, -d.Y} }

// offset returns p moved hw to the left of direction d (up for d pointing
// right, with y down). Walking a path along its left side and back along
// the left side of the reversed path winds clockwise on screen.
func (o *outliner) offset(p, d Pt) Pt {
	return Pt{p.X + float64(o.hw*d.Y), p.Y - float64(o.hw*d.X)}
}

func (o *outliner) emit(p Pt) { o.s.Pts = append(o.s.Pts, p) }

func (o *outliner) end() { o.s.Ends = append(o.s.Ends, len(o.s.Pts)) }

// joinAt adds the left side of the join at p from direction d0 to d1. The
// left side is outer when the path turns clockwise on screen (cross > 0);
// for a reversal both sides count as outer. Interior flattened curve samples
// (smooth == true) use a local round join instead of o.join so high-curvature
// curves never emit miter spikes or beveled facets.
func (o *outliner) joinAt(p, d0, d1 Pt, smooth bool) {
	n0 := Pt{float64(o.hw * d0.Y), -float64(o.hw * d0.X)}
	n1 := Pt{float64(o.hw * d1.Y), -float64(o.hw * d1.X)}
	o0 := Pt{p.X + n0.X, p.Y + n0.Y}
	o1 := Pt{p.X + n1.X, p.Y + n1.Y}
	if float64(d0.X*d1.Y)-float64(d0.Y*d1.X) < 0 {
		o.s.Pts = append(o.s.Pts, o0, p, o1)
		return
	}
	join := o.join
	if smooth {
		join = JoinRound
	}
	switch join {
	case JoinRound:
		o.emit(o0)
		o.arc(p, n0, n1)
		o.emit(o1)
		return
	case JoinMiter:
		// The miter reaches hw/cos(turn/2) from p; cos²(turn/2) = (1+dot)/2.
		// Allow a few ULPs for normalization at the inclusive SVG limit.
		dot := float64(d0.X*d1.X) + float64(d0.Y*d1.Y)
		within := (!math.IsInf(o.miter2, 0) && float64((1+dot)*o.miter2) >= 2-0x1p-48) ||
			(math.IsInf(o.miter2, 0) && 1+dot > 0)
		if within {
			f := 1 / (1 + dot)
			m := Pt{p.X + float64((n0.X+n1.X)*f), p.Y + float64((n0.Y+n1.Y)*f)}
			if finite(m.X) && finite(m.Y) {
				o.s.Pts = append(o.s.Pts, o0, m, o1)
				return
			}
		}
	case JoinBevel:
	}
	o.s.Pts = append(o.s.Pts, o0, o1)
}

// arc adds the points strictly between p+v and p+v1 on the circle of radius
// hw around p, turning clockwise on screen by at most half a turn, spaced by
// the step angle α (the last step is shorter).
func (o *outliner) arc(p, v, v1 Pt) {
	scaled := math.IsNaN(o.arcLim)
	cosLim := o.cosA - 1e-9
	for range maxArcSteps {
		if scaled {
			if !(float64((v.X/o.hw)*(v1.X/o.hw))+float64((v.Y/o.hw)*(v1.Y/o.hw)) < cosLim) {
				return
			}
		} else if !(float64(v.X*v1.X)+float64(v.Y*v1.Y) < o.arcLim) {
			return
		}
		v = Pt{
			float64(v.X*o.cosA) - float64(v.Y*o.sinA),
			float64(v.X*o.sinA) + float64(v.Y*o.cosA),
		}
		o.emit(Pt{p.X + v.X, p.Y + v.Y})
	}
}

// capAt adds the points of the cap at end point p of a line arriving in
// direction d, between its left offset and its right offset.
func (o *outliner) capAt(p, d Pt) {
	switch o.cap {
	case CapRound:
		n := Pt{float64(o.hw * d.Y), -float64(o.hw * d.X)}
		o.arc(p, n, neg(n))
	case CapSquare:
		a, b := o.offset(p, d), o.offset(p, neg(d))
		ex, ey := float64(o.hw*d.X), float64(o.hw*d.Y)
		o.s.Pts = append(o.s.Pts, Pt{a.X + ex, a.Y + ey}, Pt{b.X + ex, b.Y + ey})
	}
}

// dot strokes a zero-length subpath: a disc or square for round and square
// caps (as in SVG), nothing for butt caps.
func (o *outliner) dot(p, tangent Pt) {
	h := o.hw
	switch o.cap {
	case CapRound:
		v := Pt{h, 0}
		o.emit(Pt{p.X + h, p.Y})
		o.arc(p, v, neg(v))
		o.emit(Pt{p.X - h, p.Y})
		o.arc(p, neg(v), v)
		o.end()
	case CapSquare:
		o.capAt(p, tangent)
		o.capAt(p, neg(tangent))
		o.end()
	}
}

// dashed restarts the pattern and returns the stroke's remaining budget
// of dashes and gaps, or -1 if this contour must be drawn solid.
func (o *outliner) dashed(pts []Pt, smooth []bool, closed bool, pat []float64, offset, dashSkip float64, budget int) int {
	track := len(smooth) == len(pts) && len(pts) > 0
	walk := pts
	walkSmooth := smooth
	if closed {
		walk = append(walk, pts[0])
		o.pts = walk
		if track {
			walkSmooth = append(walkSmooth, smooth[0])
			o.smooth = walkSmooth
		}
	}
	var total, period float64
	for i := 1; i < len(walk); i++ {
		total += segmentLength(walk[i-1], walk[i])
	}
	for _, v := range pat {
		period += v
	}
	// Reject clearly excessive lengths before emitting any geometry. A
	// partial period depends on the phase and the individual dash lengths.
	if budget == 0 || !finite(total) || (finite(period) && total/period > math.Ceil(float64(budget)/float64(len(pat)))) {
		return -1
	}
	idx, remain, on := dashStartWithSkip(pat, period, offset, dashSkip)
	budget-- // The initial interval counts even if the contour ends inside it.
	if len(pts) == 1 {
		if on {
			o.dot(pts[0], Pt{X: 1})
		}
		return budget
	}
	piece := o.piece[:0]
	var pieceSmooth []bool
	if track {
		pieceSmooth = o.pieceSmooth[:0]
	}
	if on {
		piece = append(piece, walk[0])
		pieceSmooth = appendSmooth(pieceSmooth, track, isSmoothAt(walkSmooth, 0))
	}
	for i := 1; i < len(walk); i++ {
		a, b := walk[i-1], walk[i]
		l := segmentLength(a, b)
		pos := 0.0
		for l-pos > remain {
			// A partial period can have many zero entries. Count actual
			// transitions and discard this contour on overflow.
			if budget == 0 {
				o.piece = piece[:0]
				if track {
					o.pieceSmooth = pieceSmooth[:0]
				}
				return -1
			}
			budget--
			pos += remain
			t := pos / l
			q := Pt{a.X + float64((b.X-a.X)*t), a.Y + float64((b.Y-a.Y)*t)}
			if on {
				piece = append(piece, q)
				pieceSmooth = appendSmooth(pieceSmooth, track, false)
				o.dash(piece, pieceSmooth, a, b)
				piece, pieceSmooth = piece[:0], pieceSmooth[:0]
			} else {
				piece = append(piece[:0], q)
				pieceSmooth = appendSmooth(pieceSmooth[:0], track, false)
			}
			on = !on
			idx = (idx + 1) % len(pat)
			remain = pat[idx]
		}
		remain -= l - pos
		if on {
			piece = append(piece, b)
			pieceSmooth = appendSmooth(pieceSmooth, track, isSmoothAt(walkSmooth, i))
		}
	}
	if on && len(piece) > 1 {
		o.dash(piece, pieceSmooth, walk[len(walk)-2], walk[len(walk)-1])
	}
	o.piece = piece[:0]
	if track {
		o.pieceSmooth = pieceSmooth[:0]
	}
	return budget
}

// dash strokes one dash, deduplicating it in place.
func (o *outliner) dash(piece []Pt, pieceSmooth []bool, a, b Pt) {
	if len(pieceSmooth) != len(piece) {
		pieceSmooth = nil
	}
	n := 0
	for i, p := range piece {
		if n > 0 && o.near(piece[n-1], p) {
			if n-1 < len(pieceSmooth) && i < len(pieceSmooth) {
				pieceSmooth[n-1] = pieceSmooth[n-1] && pieceSmooth[i]
			}
			continue
		}
		piece[n] = p
		if n < len(pieceSmooth) && i < len(pieceSmooth) {
			pieceSmooth[n] = pieceSmooth[i]
		}
		n++
	}
	if n == 1 {
		o.dot(piece[0], directionSlow(a, b, b.X-a.X, b.Y-a.Y))
		return
	}
	if len(pieceSmooth) > 0 {
		o.open(piece[:n], pieceSmooth[:n])
		return
	}
	o.open(piece[:n], nil)
}

func (o *outliner) near(a, b Pt) bool {
	return math.Abs(a.X-b.X) < o.eps && math.Abs(a.Y-b.Y) < o.eps
}

func near(a, b Pt) bool { return math.Abs(a.X-b.X) < 1e-9 && math.Abs(a.Y-b.Y) < 1e-9 }
