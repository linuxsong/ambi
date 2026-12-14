package scale

import "math"

// Linear maps a continuous domain to a continuous range like
// d3.scaleLinear with a two-value domain and range and clamping off.
type Linear struct {
	Domain [2]float64
	Range  [2]float64
}

// NewLinear returns the scale mapping [d0, d1] to [r0, r1].
func NewLinear(d0, d1, r0, r1 float64) Linear {
	return Linear{Domain: [2]float64{d0, d1}, Range: [2]float64{r0, r1}}
}

// Map returns the range value of v (extrapolating outside the domain). A
// zero-width domain maps everything to the middle of the range; NaN maps
// to NaN.
func (s Linear) Map(v float64) float64 { return bimap(s.Domain, s.Range, v) }

// Invert returns the domain value of the range value px.
func (s Linear) Invert(px float64) float64 { return bimap(s.Range, s.Domain, px) }

// bimap is d3-scale's bimap with interpolateNumber.
func bimap(d, r [2]float64, x float64) float64 {
	d0, d1, r0, r1 := d[0], d[1], r[0], r[1]
	if d1 < d0 {
		d0, d1, r0, r1 = d1, d0, r1, r0
	}
	var t float64
	switch b := d1 - d0; {
	case math.IsNaN(x):
		return math.NaN()
	case math.IsInf(b, 0):
		// Opposite finite endpoints can span more than MaxFloat64.
		t = (x/2 - d0/2) / (d1/2 - d0/2)
	case b != 0 && !math.IsNaN(b):
		t = (x - d0) / b
	case math.IsNaN(b):
		t = math.NaN()
	default:
		t = 0.5
	}
	// Explicit conversions keep Go from fusing into FMA, which rounds
	// differently from JavaScript.
	return float64(r0*(1-t)) + float64(r1*t)
}

// Ticks returns about count round values inside the domain (d3 ticks).
func (s Linear) Ticks(count int) []float64 {
	return Ticks(s.Domain[0], s.Domain[1], float64(count))
}

// Nice returns a copy whose domain is extended to round values so that
// Ticks(count) starts and ends at the domain bounds (d3 linear.nice).
func (s Linear) Nice(count int) Linear {
	c := float64(count)
	i0, i1 := 0, 1
	start, stop := s.Domain[0], s.Domain[1]
	if stop < start {
		start, stop = stop, start
		i0, i1 = 1, 0
	}
	prestep := math.NaN()
	for range 10 {
		if math.IsInf(start, 0) || math.IsInf(stop, 0) {
			return s // rounding outwards exceeded the finite domain
		}
		step := TickIncrement(start, stop, c)
		switch {
		case step == prestep:
			s.Domain[i0], s.Domain[i1] = start, stop
			return s
		case step > 0:
			start = math.Floor(start/step) * step
			stop = math.Ceil(stop/step) * step
		case step < 0:
			start = math.Ceil(start*step) / step
			stop = math.Floor(stop*step) / step
		default:
			return s
		}
		prestep = step
	}
	return s
}

// TickFormat returns the label formatter for Ticks(count); see
// NumberTickFormat.
func (s Linear) TickFormat(count int) func(float64) string {
	return NumberTickFormat(TickStep(s.Domain[0], s.Domain[1], float64(count)))
}
