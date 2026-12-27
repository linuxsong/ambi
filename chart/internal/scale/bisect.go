package scale

import "math"

// Nearest returns the index of the value in xs closest to x, using d3's
// bisector(...).center: xs must be sorted ascending and contain no NaN;
// when x is exactly between two values the higher one wins, and among
// equal values the one next to x (the last if they are below x, otherwise
// the first). x beyond either end snaps to the end. It returns -1 for an
// empty xs or a NaN x.
//
// Missing data is expressed in the y values, not in xs: hovering snaps to
// the nearest x even if every series is NaN there, and the caller shows
// the missing values as such. For unsorted xs or xs with NaN use
// NearestScan; Nearest's result is then unspecified (it is d3's, which
// is not necessarily the nearest).
func Nearest(xs []float64, x float64) int {
	if len(xs) == 0 || math.IsNaN(x) {
		return -1
	}
	// bisector.left over xs[:len-1].
	lo, hi := 0, len(xs)-1
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if xs[mid] < x {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo > 0 && lo < len(xs) && xs[lo-1]-x > -(xs[lo]-x) {
		return lo - 1
	}
	return lo
}

// NearestScan is the linear-time version of Nearest for xs in any order:
// NaN values are skipped, ties in distance go to the higher x, and among
// equal values to the last index if they are below x and the first
// otherwise, which agrees with Nearest on sorted input. It returns -1
// if x is NaN or xs has no non-NaN value.
func NearestScan(xs []float64, x float64) int {
	best := -1
	if math.IsNaN(x) {
		return best
	}
	bestD := math.Inf(1)
	bestV := 0.0
	for i, v := range xs {
		if math.IsNaN(v) {
			continue
		}
		d := math.Abs(v - x)
		if best < 0 || d < bestD || (d == bestD && (v > bestV || (v == bestV && v < x))) {
			best, bestD, bestV = i, d, v
		}
	}
	return best
}
