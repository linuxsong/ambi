package paint

import "math"

// FillRule controls how overlapping or nested contours determine the filled
// interior.
type FillRule uint8

const (
	// FillNonZero fills points with a nonzero winding number (default).
	FillNonZero FillRule = iota
	// FillEvenOdd fills points with an odd crossing number.
	FillEvenOdd
)

// Shape is a set of closed polygons filled together with FillRule (nonzero by
// default). Polygon i is Pts[Ends[i-1]:Ends[i]] (from 0 for i == 0).
type Shape struct {
	Pts      []Pt
	Ends     []int
	FillRule FillRule
}

// Polygons returns the number of polygons.
func (s *Shape) Polygons() int { return len(s.Ends) }

// Polygon returns polygon i.
func (s *Shape) Polygon(i int) []Pt {
	start := 0
	if i > 0 {
		start = s.Ends[i-1]
	}
	return s.Pts[start:s.Ends[i]]
}

// add appends a polygon as given.
func (s *Shape) add(pts ...Pt) {
	s.Pts = append(s.Pts, pts...)
	s.Ends = append(s.Ends, len(s.Pts))
}

// area returns twice the signed area of a polygon, positive when it winds
// clockwise on screen.
func area(pts []Pt) float64 {
	var a float64
	for i := range pts {
		p, q := pts[i], pts[(i+1)%len(pts)]
		a += p.X*q.Y - q.X*p.Y
	}
	return a
}

// FillShape returns the fill area of contours with FillNonZero: each contour
// becomes a polygon (closed implicitly), keeping its winding.
func FillShape(cs []Contour) *Shape {
	return FillShapeWithRule(cs, FillNonZero)
}

// FillShapeWithRule returns the fill area of contours with rule: each contour
// becomes a polygon (closed implicitly), keeping its winding.
func FillShapeWithRule(cs []Contour, rule FillRule) *Shape {
	s := &Shape{FillRule: rule}
	for _, c := range cs {
		if len(c.Pts) >= 3 {
			s.add(c.Pts...)
		}
	}
	return s
}

// Cap is the shape at the ends of open subpaths and dashes.
type Cap uint8

// Line caps, as in SVG.
const (
	CapButt Cap = iota
	CapRound
	CapSquare
)

// Join is the shape where two segments meet.
type Join uint8

// Line joins, as in SVG. Miter joins sharper than MiterLimit allows are
// beveled.
const (
	JoinMiter Join = iota
	JoinRound
	JoinBevel
)

// MiterLimit is the largest ratio of miter length to stroke width (SVG's
// stroke-miterlimit default); sharper corners are beveled.
const MiterLimit = 4

// StrokeStyle describes a stroke in physical pixels.
type StrokeStyle struct {
	Width float64
	Cap   Cap
	Join  Join
	// Dash alternates dash and gap lengths, starting with a dash. An odd
	// count is repeated to make it even. Patterns with a negative or
	// non-finite length, or a zero total, draw a solid line.
	Dash []float64
	// DashOffset shifts the starting phase of Dash along each subpath.
	DashOffset float64
	// MiterLimit bounds miter join length relative to Width; non-positive or
	// non-finite values use the default MiterLimit (4).
	MiterLimit float64
}

func (st *StrokeStyle) effectiveMiterLimit() float64 {
	if st.MiterLimit > 0 && !math.IsInf(st.MiterLimit, 0) {
		return st.MiterLimit
	}
	return MiterLimit
}

// maxDashes bounds the dashes of one stroke; finer patterns draw solid.
const maxDashes = 100000

// Stroke returns the outline of contours stroked with st as closed polygons
// following SVG stroke semantics (ADR-093 §4.2), to be filled with
// FillNonZero. Round joins, caps and zero-length subpaths are flattened within
// tol pixels. A width that is not positive and finite strokes nothing.
func Stroke(cs []Contour, st StrokeStyle, tol float64) *Shape {
	return strokeWithEps(cs, nil, st, tol, 0)
}

func strokeWithEps(cs []Contour, dashSkips []float64, st StrokeStyle, tol, eps float64) *Shape {
	s := &Shape{}
	if !(st.Width > 0) || math.IsInf(st.Width, 0) {
		return s
	}
	n := 0
	for _, c := range cs {
		n += len(c.Pts)
	}
	if n > 0 {
		capPts := 4*n + 16
		if st.Join == JoinRound || st.Cap == CapRound {
			capPts = 7*n + 16
		}
		s.Pts = make([]Pt, 0, capPts)
		s.Ends = make([]int, 0, 2*len(cs)+4)
	}
	strokeOutline(s, cs, dashSkips, st, tol, eps)
	return s
}

// inlineDashEntries is the stack buffer capacity for normalizing odd-length
// dash patterns by repetition before falling back to a heap allocation.
const inlineDashEntries = 32

// hasValidDash reports whether d defines a valid non-empty dash pattern
// (non-negative finite entries with a positive total) without allocating.
func hasValidDash(d []float64) bool {
	if len(d) == 0 {
		return false
	}
	var sum float64
	for _, v := range d {
		if !(v >= 0) || math.IsInf(v, 0) {
			return false
		}
		sum += v
	}
	return sum > 0
}

// dashPattern validates d and normalizes odd-length patterns by repeating them
// once to an even period. When an odd pattern's doubled length fits in inline,
// inline is used directly so common dash arrays require zero heap allocations.
func dashPattern(d []float64, inline *[inlineDashEntries]float64) []float64 {
	if !hasValidDash(d) {
		return nil
	}
	if len(d)%2 == 0 {
		return d
	}
	n := len(d)
	need := n * 2
	var dst []float64
	if inline != nil && need <= len(inline) {
		dst = inline[:need]
	} else {
		dst = make([]float64, need)
	}
	copy(dst, d)
	copy(dst[n:], d)
	return dst
}

func dashStart(pat []float64, period, offset float64) (idx int, remain float64, on bool) {
	return dashStartWithSkip(pat, period, offset, 0)
}

func dashStartWithSkip(pat []float64, period, offset, skip float64) (idx int, remain float64, on bool) {
	off := offset
	if finite(period) {
		off = math.Mod(offset, period)
		if skip != 0 {
			off = math.Mod(off+math.Mod(skip, period), period)
		}
	} else if skip != 0 {
		off += skip
	}
	// SVG starts at the first cumulative length >= the offset. Keep a
	// zero remainder: a dash there can still paint both of its caps.
	if off > 0 && finite(off) {
		for i, d := range pat {
			if off <= d {
				return i, d - off, i%2 == 0
			}
			off -= d
		}
	} else if off < 0 && finite(off) {
		for i, back := len(pat)-1, -off; i >= 0; i-- {
			if back < pat[i] {
				return i, back, i%2 == 0
			}
			back -= pat[i]
		}
	}
	return 0, pat[0], true
}
