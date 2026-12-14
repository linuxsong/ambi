package scale

import "math"

// Band divides a continuous range into N equal bands for categories
// 0..N-1, like d3.scaleBand without rounding. PaddingInner (capped at 1)
// and PaddingOuter are fractions of the step; Align (clamped to [0, 1])
// distributes the outer space, 0.5 centering the bands.
type Band struct {
	N            int
	Range        [2]float64
	PaddingInner float64
	PaddingOuter float64
	Align        float64
}

// NewBand returns a centered band scale without padding.
func NewBand(n int, r0, r1 float64) Band {
	return Band{N: n, Range: [2]float64{r0, r1}, Align: 0.5}
}

// layout returns the position of band 0 (the lowest one, before applying a
// reversed range), the step and the bandwidth.
func (b Band) layout() (start, step, bandwidth float64) {
	inner := math.Min(1, b.PaddingInner)
	align := math.Max(0, math.Min(1, b.Align))
	n := float64(max(b.N, 0))
	start, stop := b.Range[0], b.Range[1]
	if stop < start {
		start, stop = stop, start
	}
	step = (stop - start) / math.Max(1, n-inner+b.PaddingOuter*2)
	// float64 conversions prevent FMA fusion (JavaScript rounds each step).
	start += float64((stop - start - float64(step*(n-inner))) * align)
	return start, step, step * (1 - inner)
}

func (b Band) reversed() bool { return b.Range[1] < b.Range[0] }

// Step returns the distance between the starts of adjacent bands.
func (b Band) Step() float64 { _, step, _ := b.layout(); return step }

// Bandwidth returns the width of each band.
func (b Band) Bandwidth() float64 { _, _, bw := b.layout(); return bw }

// Map returns the start (the lower coordinate) of band i, or NaN when i is
// out of range. With a reversed range band 0 is at the high end.
func (b Band) Map(i int) float64 {
	if i < 0 || i >= b.N {
		return math.NaN()
	}
	start, step, _ := b.layout()
	if b.reversed() {
		i = b.N - 1 - i
	}
	return start + float64(step*float64(i))
}

// Index returns the band at coordinate px. Each band owns its own width
// plus half of the inner padding on either side, so the slots of adjacent
// bands meet in the middle of the gap; the outer padding beyond that half
// gap belongs to no band (ok is false), and so do coordinates outside the
// range.
func (b Band) Index(px float64) (i int, ok bool) {
	if b.N <= 0 || math.IsNaN(px) {
		return 0, false
	}
	start, step, bw := b.layout()
	if !(step > 0) {
		return 0, false
	}
	half := (step - bw) / 2
	pos := (px - start + half) / step
	if pos < 0 || pos >= float64(b.N) {
		return 0, false
	}
	lo, hi := b.Range[0], b.Range[1]
	if hi < lo {
		lo, hi = hi, lo
	}
	if px < lo || px > hi {
		return 0, false
	}
	i = int(pos)
	if b.reversed() {
		i = b.N - 1 - i
	}
	return i, true
}
