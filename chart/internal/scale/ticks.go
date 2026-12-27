package scale

import "math"

var (
	e10 = math.Sqrt(50)
	e5  = math.Sqrt(10)
	e2  = math.Sqrt(2)
)

// jsRound rounds half up (towards +Inf) like JavaScript's Math.round.
// Callers pass products through float64() so that Go cannot fuse them with
// the subtraction here into an FMA, which JavaScript never does.
func jsRound(x float64) float64 {
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	return r
}

// floorLog10 returns floor(log10(x)) the way JavaScript computes
// Math.floor(Math.log10(x)). Go's math.Log10 is off by one ulp for some
// exact powers of ten (for example 1e-4), which would shift the result by
// one; values within rounding distance of an integer are snapped to it.
func floorLog10(x float64) float64 {
	l := math.Log10(x)
	if r := math.Round(l); math.Abs(l-r) < 1e-15*math.Max(1, math.Abs(r)) {
		return r
	}
	return math.Floor(l)
}

// pow10 is Math.pow(10, p) for the integer or non-finite p of tickSpec;
// math.Pow10 gives the correctly rounded value for integers.
func pow10(p float64) float64 {
	if math.IsInf(p, 0) || math.IsNaN(p) {
		return math.Pow(10, p)
	}
	return math.Pow10(int(p))
}

// tickSpec is d3-array's tickSpec: tick values are i/(-inc) for i in
// [i1, i2] when inc < 0, otherwise i*inc.
func tickSpec(start, stop, count float64) (i1, i2, inc float64) {
	step := (stop - start) / math.Max(0, count)
	if math.IsInf(step, 1) && count > 0 {
		step = stop/count - start/count
	}
	power := floorLog10(step)
	errv := step / pow10(power)
	factor := 1.0
	switch {
	case errv >= e10:
		factor = 10
	case errv >= e5:
		factor = 5
	case errv >= e2:
		factor = 2
	}
	if power < 0 {
		inc = pow10(-power) / factor
		i1 = jsRound(float64(start * inc))
		i2 = jsRound(float64(stop * inc))
		if i1/inc < start {
			i1++
		}
		if i2/inc > stop {
			i2--
		}
		inc = -inc
	} else {
		inc = pow10(power) * factor
		if math.IsInf(inc, 1) && count > 0 && !math.IsInf(start, 0) && !math.IsInf(stop, 0) {
			inc = 1e308 // largest representable 1/2/5 step
		}
		i1 = jsRound(float64(start / inc))
		i2 = jsRound(float64(stop / inc))
		if i1*inc < start {
			i1++
		}
		if i2*inc > stop {
			i2--
		}
	}
	if i2 < i1 && 0.5 <= count && count < 2 {
		return tickSpec(start, stop, count*2)
	}
	return i1, i2, inc
}

// Ticks returns about count round values (multiples of 1, 2 or 5 times a
// power of ten) between start and stop inclusive, in the order of start and
// stop. It matches d3.ticks.
func Ticks(start, stop, count float64) []float64 {
	if !(count > 0) {
		return nil
	}
	if start == stop {
		return []float64{start}
	}
	reverse := stop < start
	var i1, i2, inc float64
	if reverse {
		i1, i2, inc = tickSpec(stop, start, count)
	} else {
		i1, i2, inc = tickSpec(start, stop, count)
	}
	// d3 also returns no ticks for NaN; non-finite counts (infinite
	// domains) make d3 throw.
	if !(i2 >= i1) || math.IsInf(i2-i1, 0) || math.IsNaN(i2-i1) {
		return nil
	}
	n := int(i2 - i1 + 1)
	ticks := make([]float64, n)
	for i := range n {
		k := i1 + float64(i)
		if reverse {
			k = i2 - float64(i)
		}
		if inc < 0 {
			ticks[i] = k / -inc
		} else {
			ticks[i] = k * inc
		}
	}
	return ticks
}

// TickIncrement is d3.tickIncrement: the tick step if it is at least one,
// otherwise the negated inverse of the step (so that it stays an integer).
// start must not be greater than stop.
func TickIncrement(start, stop, count float64) float64 {
	_, _, inc := tickSpec(start, stop, count)
	return inc
}

// TickStep is d3.tickStep: the signed distance between adjacent ticks.
func TickStep(start, stop, count float64) float64 {
	reverse := stop < start
	var inc float64
	if reverse {
		inc = TickIncrement(stop, start, count)
	} else {
		inc = TickIncrement(start, stop, count)
	}
	if inc < 0 {
		inc = 1 / -inc
	}
	if reverse {
		return -inc
	}
	return inc
}
