package gpu

import (
	"math"
	"strings"
	"testing"
)

func TestShadowErfSaturation(t *testing.T) {
	if !strings.Contains(shaderSource, "min(abs(v), vec2<f32>(8.0))") {
		t.Fatal("erf2 must bound both lanes before evaluating the polynomial")
	}
	for _, v := range []float32{0, 1, 7.99, 8, 9, 4096, math.MaxFloat32} {
		a := min(v, 8)
		r := 1 + (0.278393+(0.230389+(0.000972+0.078108*a)*a)*a)*a
		square := r * r
		den := square * square
		got := 1 - 1/den
		if !(den <= math.MaxFloat32) || math.Abs(float64(got)-math.Erf(float64(v))) > 5e-4 || (v >= 8 && got != 1) {
			t.Fatalf("erf(%g) = %g, denominator %g", v, got, den)
		}
	}
}
