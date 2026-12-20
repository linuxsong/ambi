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

	// Pool retention caps for unionScratch buffers.
	maxPooledUnionEdges   = 16384
	maxPooledUnionStarts  = MaxSize*unionSub + 1
	maxPooledUnionCrosses = 65536
	maxPooledUnionRowDiff = MaxSize + 2
)

// unionEdge is a polygon edge with y0 < y1 (in region-relative coordinates)
// crossing sub-scanlines j0 <= j < j1 of the region.
type unionEdge struct {
	x0, y0, x1, y1, slope float64
	j0, j1                int32
	up                    int32 // 1 when the edge runs toward -y, else 0
}

// unionScratch holds what CoverageUnion needs, kept across calls. Its slices
// are trimmed to pool caps on return so extreme fills release excess backing
// memory to GC.
type unionScratch struct {
	edges   []unionEdge
	starts  []int32 // per sub-scanline: index of its first crossing in xs
	xs      []int32 // crossings bucketed by sub-scanline: x<<1 | up
	rowDiff []int32 // per-column coverage deltas of one pixel row
}

func (sc *unionScratch) trim() {
	if sc == nil {
		return
	}
	sc.edges = capScratchSlice(sc.edges, maxPooledUnionEdges)
	sc.starts = capScratchSlice(sc.starts, maxPooledUnionStarts)
	sc.xs = capScratchSlice(sc.xs, maxPooledUnionCrosses)
	sc.rowDiff = capScratchSlice(sc.rowDiff, maxPooledUnionRowDiff)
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
	defer func() {
		sc.trim()
		unionScratches.Put(sc)
	}()
	sc.fill(out.Pix, s, r.Min.X, r.Min.Y, w, h)
	return out
}

// fill writes the coverage of s over the w×h region at (ox, oy) to pix.
// All arithmetic is shifted into region-relative coordinates so arbitrarily
// large integer origins never overflow integer multiplications or shifts.
func (sc *unionScratch) fill(pix []byte, s *Shape, ox, oy, w, h int) {
	rows := h * unionSub
	starts := growBounded(sc.starts, rows+1, maxPooledUnionStarts)
	sc.starts = starts
	clear(starts)
	edges := sc.edges[:0]
	fox, foy := float64(ox), float64(oy)
	fw, fh := float64(w), float64(h)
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
			ax, ay := a.X-fox, a.Y-foy
			bx, by := b.X-fox, b.Y-foy
			if !finite(ax) || !finite(ay) || !finite(bx) || !finite(by) || by <= 0 || ay >= fh {
				continue
			}
			// Sub-scanline j samples y = (j+0.5)/4 relative to oy; the edge
			// covers ay <= y < by. Clamp endpoints before multiplying by unionSub
			// so extreme world coordinates cannot overflow float64.
			j0 := 0.0
			if ay > 0 {
				j0 = math.Ceil(float64(ay*unionSub) - 0.5)
			}
			j1 := frows
			if by < fh {
				j1 = math.Ceil(float64(by*unionSub) - 0.5)
			}
			j0, j1 = max(j0, 0), min(j1, frows)
			if !(j0 < j1) {
				continue
			}
			e := unionEdge{
				x0: ax, y0: ay, x1: bx, y1: by,
				slope: (bx - ax) / (by - ay),
				j0:    int32(j0), j1: int32(j1), up: up,
			}
			edges = append(edges, e)
			starts[e.j0]++
			starts[e.j1]--
		}
	}
	sc.edges = edges
	// Turn the per-row deltas into counts, then into bucket starts, guarding
	// against int32 overflow on pathological edge counts.
	var n int64
	for j, live := 0, int64(0); j < rows; j++ {
		live += int64(starts[j])
		if n > math.MaxInt32-live {
			clear(pix)
			return
		}
		starts[j] = int32(n)
		n += live
	}
	starts[rows] = int32(n)
	xs := growBounded(sc.xs, int(n), maxPooledUnionCrosses)
	sc.xs = xs
	// Fill each bucket, advancing starts[j] to its end; buckets are then
	// starts[j-1]:starts[j] with starts[-1] = 0.
	for _, e := range edges {
		badSlope := !finite(e.slope) || !finite(e.y1-e.y0)
		for j := e.j0; j < e.j1; j++ {
			y := float64(float64(j)*(1.0/unionSub)) + 0.5/unionSub
			var xRel float64
			if badSlope {
				xRel = interpClamped(e.y0, e.x0, e.y1, e.x1, y)
			} else {
				// Guard 0*Inf = NaN when a subnormal dy overflows slope and y == e.y0.
				d := float64((y - e.y0) * e.slope)
				if math.IsNaN(d) {
					d = 0
				}
				xRel = e.x0 + d
			}
			if !(xRel > 0) {
				xRel = 0
			} else if xRel > fw {
				xRel = fw
			}
			x := float64(xRel * unionOne)
			q := int64(math.Floor(x + 0.5))
			xs[starts[j]] = int32(q<<1) | e.up
			starts[j]++
		}
	}
	rowDiff := growBounded(sc.rowDiff, w+2, maxPooledUnionRowDiff)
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

// growBounded returns s resliced to n, reallocating when its capacity is short.
// When n fits within maxCap, over-allocation is capped at maxCap so valid
// regions never overshoot pool retention caps and trigger trim churn.
func growBounded[T any](s []T, n, maxCap int) []T {
	if cap(s) >= n {
		return s[:n]
	}
	newCap := n + n/4
	if maxCap > 0 && n <= maxCap && newCap > maxCap {
		newCap = maxCap
	}
	return make([]T, n, newCap)
}
