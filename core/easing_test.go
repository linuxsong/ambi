package core

import (
	"math"
	"testing"
)

func TestEasingEvalContractMatrix(t *testing.T) {
	t.Parallel()
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	// Endpoints and non-finite inputs across all presets.
	presets := []struct {
		name string
		ease Easing
	}{
		{"zero", Easing{}},
		{"EaseOut", EaseOut},
		{"EaseIn", EaseIn},
		{"EaseInOut", EaseInOut},
		{"Linear", Linear},
		{"Spring", Spring},
		{"SpringCritical", SpringBounce(0)},
		{"BezierEase", CubicBezier(0.25, 0.1, 0.25, 1)},
	}
	for _, tc := range presets {
		for _, lo := range []float32{-1, 0, nan, negInf} {
			if got := tc.ease.eval(lo); got != 0 {
				t.Fatalf("%s.eval(%v) = %v, want 0", tc.name, lo, got)
			}
		}
		for _, hi := range []float32{1, 2, posInf} {
			if got := tc.ease.eval(hi); got != 1 {
				t.Fatalf("%s.eval(%v) = %v, want 1", tc.name, hi, got)
			}
		}
	}

	// Exact analytic checks on presets.
	approx := func(name string, got, want, tol float32) {
		t.Helper()
		if math.Abs(float64(got-want)) > float64(tol) {
			t.Fatalf("%s = %g, want %g (±%g)", name, got, want, tol)
		}
	}
	approx("Linear(0.35)", Linear.eval(0.35), 0.35, 1e-6)
	approx("EaseIn(0.5)", EaseIn.eval(0.5), 0.125, 1e-6)
	approx("EaseOut(0.5)", EaseOut.eval(0.5), 0.875, 1e-6)
	approx("Zero(0.5)", (Easing{}).eval(0.5), 0.875, 1e-6)
	approx("EaseInOut(0.25)", EaseInOut.eval(0.25), 0.0625, 1e-6)
	approx("EaseInOut(0.5)", EaseInOut.eval(0.5), 0.5, 1e-6)
	approx("EaseInOut(0.75)", EaseInOut.eval(0.75), 0.9375, 1e-6)

	// CSS cubic-bezier known points, bisection fallback (zero initial/final slope),
	// y overshoot, x clamping, and non-finite fallback to EaseOut.
	cssEase := CubicBezier(0.25, 0.1, 0.25, 1)
	approx("cssEase(0.5)", cssEase.eval(0.5), 0.8024, 1e-3)
	approx("CubicBezierLinear(0.3)", CubicBezier(0, 0, 1, 1).eval(0.3), 0.3, 1e-5)

	// Steep/flat slopes trigger bisectCubicBezierU fallback cleanly.
	for _, b := range []Easing{
		CubicBezier(0, 0, 0, 1),
		CubicBezier(1, 0, 0, 1),
		CubicBezier(1, 0, 1, 0),
	} {
		prev := float32(0)
		for _, x := range []float32{0.001, 0.05, 0.5, 0.95, 0.999} {
			y := b.eval(x)
			if !isFinite(y) || y < prev-1e-5 {
				t.Fatalf("bezier(%v) non-monotonic/non-finite: prev=%v got=%v", x, prev, y)
			}
			prev = y
		}
	}
	// Y overshoot allowed on CubicBezier.
	overshoot := CubicBezier(0.3, 1.8, 0.7, 1.8)
	if got := overshoot.eval(0.5); got <= 1.0 {
		t.Fatalf("CubicBezier overshoot eval(0.5) = %v, want > 1", got)
	}
	// Non-finite arguments fall back to EaseOut.
	for _, bad := range []Easing{
		CubicBezier(nan, 0, 1, 1),
		CubicBezier(0, posInf, 1, 1),
		CubicBezier(0, 0, negInf, 1),
		CubicBezier(0, 0, 1, nan),
	} {
		if bad != EaseOut {
			t.Fatalf("non-finite CubicBezier did not fall back to EaseOut")
		}
	}

	// Spring critical damping (bounce=0), underdamped Spring (bounce=0.25 ~3% overshoot),
	// continuity near bounce=0, high bounce overshoot, and invalid damping fallback.
	if Spring != SpringBounce(0.25) {
		t.Fatal("Spring must equal SpringBounce(0.25)")
	}
	crit := SpringBounce(0)
	prev := float32(0)
	for i := 1; i < 100; i++ {
		v := crit.eval(float32(i) / 100)
		if v < prev-1e-6 || v > 1.0+1e-6 {
			t.Fatalf("SpringBounce(0) must be monotonic without overshoot: i=%d prev=%v v=%v", i, prev, v)
		}
		prev = v
	}
	nearCrit := SpringBounce(0.0005)
	approx("SpringBounce continuity near 0", nearCrit.eval(0.4), crit.eval(0.4), 1e-3)

	maxSpring := float32(0)
	for i := 1; i < 100; i++ {
		if v := Spring.eval(float32(i) / 100); v > maxSpring {
			maxSpring = v
		}
	}
	if maxSpring <= 1.01 || maxSpring >= 1.06 {
		t.Fatalf("Spring peak = %v, want ~1.03 overshoot", maxSpring)
	}
	// Out-of-range SpringBounce clamps to [0, 0.9] and NaN -> 0.
	if SpringBounce(-0.5) != SpringBounce(0) || SpringBounce(nan) != SpringBounce(0) || SpringBounce(5) != SpringBounce(0.9) {
		t.Fatal("SpringBounce clamping mismatch")
	}
	// Direct defensive bounds on evalSpringNormalized & default easingKind fallback.
	approx("evalSpringNormalized(<=0)", float32(evalSpringNormalized(0, 0.5)), Spring.eval(0.5), 1e-5)
	approx("evalSpringNormalized(>1)", float32(evalSpringNormalized(2, 0.5)), crit.eval(0.5), 1e-5)
	unknown := makeEasing(easingSpec{kind: easingKind(99)})
	approx("unknown easingKind fallback", unknown.eval(0.5), EaseOut.eval(0.5), 1e-6)
}
