package paint

import (
	"image"
	"math"
	"slices"
	"sync"
)

// The union fill samples unionSub sub-scanlines per pixel row and measures
// each one horizontally exactly, in fixed point with unionShift fraction
// bits.
const (
	unionSub   = 4
	unionShift = 16
	unionOne   = 1 << unionShift
	unionFull  = unionSub * unionOne // a fully covered pixel
	// unionSortRun is the most crossings of one sub-scanline sorted by
	// insertion; longer runs use slices.Sort.
	unionSortRun = 24
)

// unionEdge is a polygon edge with y0 < y1 crossing sub-scanlines j0 <= j <
// j1 of the region.
type unionEdge struct {
	x0, y0, slope float64
	j0, j1        int32
	up            int32 // 1 when the edge runs toward -y, else 0
}

// unionScratch holds what CoverageUnion needs, kept across calls. Its slices
// only grow, so after warming up a fill allocates nothing but its mask.
type unionScratch struct {
	edges   []unionEdge
	starts  []int32 // per sub-scanline: index of its first crossing in xs
	xs      []int32 // crossings bucketed by sub-scanline: x<<1 | up
	rowDiff []int32 // per-column coverage deltas of one pixel row
}

var unionScratches = sync.Pool{New: func() any { return new(unionScratch) }}

// CoverageUnion rasterizes s with the nonzero rule, whatever s.FillRule
// says, so overlapping polygons wound the same way count once (ADR-093
// §4.3). The result has bounds (0, 0)-(r.Dx(), r.Dy()); pixel (0, 0) is
// r.Min. It returns nil when r is empty or larger than MaxSize on a side.
//
// Each pixel row is sampled by four sub-scanlines at y = row + (k+0.5)/4
// whose nonzero spans are measured exactly in x, so the result only depends
// on absolute pixel coordinates: rasterizing r in parts gives the same
// pixels. Products are rounded explicitly (D1108) and coverage is summed in
// fixed point, so the result is the same on every architecture.
func CoverageUnion(s *Shape, r image.Rectangle) *image.Alpha {
	w, h := r.Dx(), r.Dy()
	if s == nil || w <= 0 || h <= 0 || w > MaxSize || h > MaxSize {
		return nil
	}
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	sc := unionScratches.Get().(*unionScratch)
	sc.fill(out.Pix, s, r.Min.X, r.Min.Y, w, h)
	unionScratches.Put(sc)
	return out
}

// fill writes the coverage of s over the w×h region at (ox, oy) to pix.
func (sc *unionScratch) fill(pix []byte, s *Shape, ox, oy, w, h int) {
	rows := h * unionSub
	starts := grow(sc.starts, rows+1)
	sc.starts = starts
	clear(starts)
	edges := sc.edges[:0]
	top := float64(oy * unionSub)
	frows := float64(rows)
	for i := range s.Polygons() {
		poly := s.Polygon(i)
		if len(poly) == 0 {
			continue
		}
		prev := poly[len(poly)-1]
		for _, cur := range poly {
			a, b := prev, cur
			prev = cur
			up := int32(0)
			if a.Y > b.Y {
				a, b, up = b, a, 1
			}
			// Also skips NaN.
			if !(a.Y < b.Y) || !finite(a.X) || !finite(b.X) || !finite(a.Y) || !finite(b.Y) {
				continue
			}
			// Sub-scanline j samples y = (j+0.5)/4 in absolute pixels; the
			// edge covers a.Y <= y < b.Y.
			j0 := math.Ceil(float64(a.Y*unionSub)-0.5) - top
			j1 := math.Ceil(float64(b.Y*unionSub)-0.5) - top
			j0, j1 = max(j0, 0), min(j1, frows)
			if !(j0 < j1) {
				continue
			}
			e := unionEdge{x0: a.X, y0: a.Y, slope: (b.X - a.X) / (b.Y - a.Y), j0: int32(j0), j1: int32(j1), up: up}
			edges = append(edges, e)
			starts[e.j0]++
			starts[e.j1]--
		}
	}
	sc.edges = edges
	// Turn the per-row deltas into counts, then into bucket starts.
	n := int32(0)
	for j, live := int32(0), int32(0); j < int32(rows); j++ {
		live += starts[j]
		starts[j] = n
		n += live
	}
	starts[rows] = n
	xs := grow(sc.xs, int(n))
	sc.xs = xs
	// Fill each bucket, advancing starts[j] to its end; buckets are then
	// starts[j-1]:starts[j] with starts[-1] = 0.
	lo, hi := float64(ox)*unionOne, float64(ox+w)*unionOne
	base := int64(ox) << unionShift
	for _, e := range edges {
		for j := e.j0; j < e.j1; j++ {
			y := float64(float64(int64(j)+int64(oy*unionSub))*(1.0/unionSub)) + 0.5/unionSub
			// Guard 0*Inf = NaN when a subnormal dy overflows slope and y == e.y0.
			d := float64((y - e.y0) * e.slope)
			if math.IsNaN(d) {
				d = 0
			}
			x := float64(float64(e.x0+d) * unionOne)
			x = max(lo, min(hi, x))
			q := int64(math.Floor(x+0.5)) - base
			xs[starts[j]] = int32(q<<1) | e.up
			starts[j]++
		}
	}
	rowDiff := grow(sc.rowDiff, w+2)
	sc.rowDiff = rowDiff
	clear(rowDiff)
	end := int32(0)
	for y := range h {
		for k := range unionSub {
			begin := end
			end = starts[y*unionSub+k]
			addSpans(rowDiff, xs[begin:end])
		}
		row := pix[y*w : y*w+w]
		acc := int32(0)
		for x := range row {
			acc += rowDiff[x]
			row[x] = uint8((uint32(acc)*255 + unionFull/2) / unionFull)
		}
		clear(rowDiff)
	}
}

// addSpans sorts the crossings of one sub-scanline and adds its nonzero
// spans to rowDiff, one sub-scanline's weight per covered pixel.
func addSpans(rowDiff []int32, xs []int32) {
	if len(xs) < 2 {
		return
	}
	if len(xs) > unionSortRun {
		slices.Sort(xs)
	} else {
		for i := 1; i < len(xs); i++ {
			v := xs[i]
			j := i
			for ; j > 0 && xs[j-1] > v; j-- {
				xs[j] = xs[j-1]
			}
			xs[j] = v
		}
	}
	wind := int32(0)
	start := int32(0)
	for _, c := range xs {
		x := c >> 1
		was := wind
		wind += (c&1)*2 - 1
		switch {
		case was == 0:
			start = x
		case wind == 0 && x > start:
			i0, f0 := start>>unionShift, start&(unionOne-1)
			i1, f1 := x>>unionShift, x&(unionOne-1)
			rowDiff[i0] += unionOne - f0
			rowDiff[i0+1] += f0
			rowDiff[i1] -= unionOne - f1
			rowDiff[i1+1] -= f1
		}
	}
}

// grow returns s resliced to n, reallocated when its capacity is short.
func grow[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n, n+n/4)
	}
	return s[:n]
}
