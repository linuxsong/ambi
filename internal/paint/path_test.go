package paint

import (
	"math"
	"testing"
)

func TestConformalRelativeScale(t *testing.T) {
	for _, scale := range []float64{1e-200, 1e-12, 1, 1e200} {
		for _, tc := range []struct {
			a, b, c, d float64
			want       bool
		}{
			{0.6, -0.8, 0.8, 0.6, true},
			{0.6, 0.8, 0.8, -0.6, true},
			{1, 0, 0, 0, false},
			{1, 1, 1, 1, false},
			{1, 0, 0, 2, false},
			{1, 0, 0, 1 + 1e-10, false},
			{1, 1e-10, 0, 1, false},
		} {
			tr := AffineTransform(tc.a*scale, tc.b*scale, tc.c*scale, tc.d*scale, 0, 0)
			if got, ok := tr.IsConformal(); ok != tc.want || ok && math.Abs(got/scale-1) > 1e-14 {
				t.Errorf("%+v: scale=%g conformal=%t, want %g, %t", tr, got, ok, scale, tc.want)
			}
		}
	}
}

func TestMaxScaleShear(t *testing.T) {
	for _, scale := range []float64{1e-200, 1, 1e200} {
		tr := AffineTransform(scale, 2*scale, 0, scale, 0, 0)
		if got := tr.MaxScale() / scale; math.Abs(got-(1+math.Sqrt2)) > 1e-14 {
			t.Errorf("normalized maximum stretch = %g, want 1+sqrt(2)", got)
		}
	}
}

func TestAffineTransformNormalizesNegativeZero(t *testing.T) {
	negZero := math.Copysign(0, -1)

	uniform := AffineTransform(2, negZero, negZero, 2, negZero, negZero)
	a, b, c, d, tx, ty := uniform.Matrix()
	for name, v := range map[string]float64{"a": a, "b": b, "c": c, "d": d, "tx": tx, "ty": ty} {
		if math.Signbit(v) {
			t.Fatalf("uniform %s retained -0.0 sign bit", name)
		}
	}

	general := AffineTransform(negZero, 1, negZero, negZero, negZero, negZero)
	a, b, c, d, tx, ty = general.Matrix()
	for name, v := range map[string]float64{"a": a, "b": b, "c": c, "d": d, "tx": tx, "ty": ty} {
		if math.Signbit(v) {
			t.Fatalf("general %s retained -0.0 sign bit", name)
		}
	}
}
