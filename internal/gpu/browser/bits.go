package browser

import "math"

func float64ToBits(f float64) uint64 {
	return math.Float64bits(f)
}
