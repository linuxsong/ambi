package shape

import (
	"math"
	"sort"
)

const tau = 2 * math.Pi

// Order is the drawing order of pie slices.
type Order int

const (
	// Unsorted draws slices in input order (d3 pie.sort(null)).
	Unsorted Order = iota
	// Descending draws the largest value first (d3's default
	// sortValues(d3.descending)); equal values keep input order.
	Descending
	// Ascending draws the smallest value first.
	Ascending
)

// Slice is the layout of one pie value. Angles are in radians, clockwise
// from 12 o'clock. Index is the slice's position in drawing order.
type Slice struct {
	Index      int
	Value      float64
	StartAngle float64
	EndAngle   float64
	PadAngle   float64
}

// Pie lays out values between the angles start and end (d3.pie with
// startAngle, endAngle, padAngle and the given order). Each slice spans an
// angle proportional to its value plus the pad angle; values that are not
// positive (including NaN) get only the pad. The sweep is clamped to one
// full turn, the pad to the sweep divided by the slice count. The result
// is in input order. With Descending or Ascending, NaN values sort last
// (d3 leaves their order unspecified).
func Pie(values []float64, start, end, pad float64, order Order) []Slice {
	n := len(values)
	out := make([]Slice, n)
	if n == 0 {
		return out
	}
	da := math.Min(tau, math.Max(-tau, end-start))
	p := math.Min(math.Abs(da)/float64(n), pad)
	pa := p
	if da < 0 {
		pa = -p
	}
	sum := 0.0
	index := make([]int, n)
	for i, v := range values {
		index[i] = i
		if v > 0 && finite(v) {
			sum += v
		}
	}
	// Preserve d3 rounding for ordinary sums. Rescale only the weights,
	// never the values returned to the caller.
	unit := 1.0
	if math.IsInf(sum, 1) {
		unit, sum = 1e308, 0
		for _, v := range values {
			if v > 0 && finite(v) {
				sum += v / unit
			}
		}
	}
	if order != Unsorted {
		sort.SliceStable(index, func(a, b int) bool {
			va, vb := values[index[a]], values[index[b]]
			if math.IsNaN(vb) {
				return !math.IsNaN(va)
			}
			if order == Descending {
				return va > vb
			}
			return va < vb
		})
	}
	k := 0.0
	if sum != 0 {
		k = (da - float64(float64(n)*pa)) / sum
	}
	a0 := start
	for i, j := range index {
		v := values[j]
		vk := 0.0
		if v > 0 && finite(v) {
			vk = float64(v / unit * k) // no FMA, as in JavaScript
		}
		a1 := a0 + vk + pa
		out[j] = Slice{Index: i, Value: v, StartAngle: a0, EndAngle: a1, PadAngle: p}
		a0 = a1
	}
	return out
}
