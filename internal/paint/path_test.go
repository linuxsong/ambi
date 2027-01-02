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

func TestFlattenCurveSmoothFlags(t *testing.T) {
	t.Run("public_flatten_and_untracked_leave_smooth_nil", func(t *testing.T) {
		var p Path
		p.MoveTo(0, 0)
		p.CubicTo(40, 0, 40, 40, 0, 40)
		p.QuadTo(-40, 20, 0, 0)
		p.Close()

		csPub, ok := Flatten(&p, Transform{Scale: 1}, 0.25)
		if !ok || len(csPub) != 1 || csPub[0].Smooth != nil {
			t.Fatalf("Flatten populated Smooth unexpectedly: ok=%v len=%d smooth=%v", ok, len(csPub), csPub[0].Smooth)
		}
		csNoTrack, ok := flatten(&p, Transform{Scale: 1}, 0.25, 4, false)
		if !ok || len(csNoTrack) != 1 || csNoTrack[0].Smooth != nil {
			t.Fatalf("untracked flatten populated Smooth unexpectedly: ok=%v len=%d", ok, len(csNoTrack))
		}
	})

	t.Run("polyline_and_mixed_subpaths_keep_zero_alloc_nil_smooth", func(t *testing.T) {
		var p Path
		// Subpath 0: pure polyline.
		p.MoveTo(0, 0)
		p.LineTo(20, 0)
		p.LineTo(20, 20)
		p.Close()
		// Subpath 1: curve followed by trailing LineTo (exercises flush tail padding).
		p.MoveTo(0, 40)
		p.QuadTo(40, 0, 80, 40)
		p.LineTo(100, 40)
		// Subpath 2: degenerate single-segment curve (no interior samples) stays nil.
		p.MoveTo(0, 80)
		p.QuadTo(5, 80, 10, 80)

		cs, ok := flatten(&p, Transform{Scale: 1}, 0.25, 4, true)
		if !ok || len(cs) != 3 {
			t.Fatalf("flatten mixed path failed: ok=%v contours=%d", ok, len(cs))
		}
		if cs[0].Smooth != nil {
			t.Errorf("pure polyline subpath allocated Smooth (len=%d)", len(cs[0].Smooth))
		}
		if cs[1].Smooth == nil || len(cs[1].Smooth) != len(cs[1].Pts) {
			t.Fatalf("curve subpath Smooth invalid: len=%d pts=%d", len(cs[1].Smooth), len(cs[1].Pts))
		}
		n1 := len(cs[1].Pts)
		// Endpoints: MoveTo(0), QuadTo end(n1-2), trailing LineTo(n1-1) must all be false.
		if cs[1].Smooth[0] || cs[1].Smooth[n1-2] || cs[1].Smooth[n1-1] {
			t.Errorf("curve+line explicit vertices marked smooth: first=%v quadEnd=%v lineEnd=%v",
				cs[1].Smooth[0], cs[1].Smooth[n1-2], cs[1].Smooth[n1-1])
		}
		for i := 1; i < n1-2; i++ {
			if !cs[1].Smooth[i] {
				t.Errorf("quad interior sample %d/%d not marked smooth", i, n1)
			}
		}
		if cs[2].Smooth != nil {
			t.Errorf("single-segment straight quad allocated Smooth (len=%d)", len(cs[2].Smooth))
		}
	})

	t.Run("cubic_quad_uniform_arc_and_affine_arc_endpoints_and_interiors", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			tr   Transform
		}{
			{"uniform", Transform{Scale: 1}},
			{"affine", AffineTransform(1.5, 0.25, -0.1, 0.8, 5, 5)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var p Path
				p.MoveTo(10, 10)
				p.CubicTo(60, 0, 60, 50, 10, 40)
				p.LineTo(30, 50)
				p.QuadTo(70, 50, 70, 90)
				p.Arc(100, 90, 20, 0, math.Pi)
				p.Close()

				cs, ok := flatten(&p, tc.tr, 0.25, 3, true)
				if !ok || len(cs) != 1 {
					t.Fatalf("flatten failed: ok=%v contours=%d", ok, len(cs))
				}
				c := cs[0]
				if len(c.Smooth) != len(c.Pts) {
					t.Fatalf("Smooth len %d != Pts len %d", len(c.Smooth), len(c.Pts))
				}
				if c.Smooth[0] || c.Smooth[len(c.Smooth)-1] {
					t.Errorf("start or close seam vertex marked smooth: first=%v last=%v", c.Smooth[0], c.Smooth[len(c.Smooth)-1])
				}
				smoothCount, sharpCount := 0, 0
				for _, s := range c.Smooth {
					if s {
						smoothCount++
					} else {
						sharpCount++
					}
				}
				// Explicit command vertices: MoveTo, Cubic end, LineTo, Quad end, Arc start, Arc end = 6.
				if sharpCount != 6 {
					t.Errorf("explicit sharp vertex count = %d, want 6 (total pts=%d)", sharpCount, len(c.Pts))
				}
				if smoothCount < 10 {
					t.Errorf("smooth interior sample count = %d, want >= 10", smoothCount)
				}
			})
		}
	})

	t.Run("grow_smooth_in_place_reuse_and_already_sized", func(t *testing.T) {
		buf := make([]bool, 2, 8)
		buf[0], buf[1] = false, true
		// Already sized: len >= n returns slice unchanged.
		same := growSmooth(buf, 2, 8)
		if len(same) != 2 || !same[1] {
			t.Fatalf("growSmooth len>=n altered slice: %v", same)
		}
		// In-place grow within existing capacity clears newly exposed tail.
		backing := buf[:8]
		backing[3] = true
		grown := growSmooth(buf, 5, 5)
		if len(grown) != 5 || cap(grown) != 8 || !grown[1] || grown[2] || grown[3] || grown[4] {
			t.Fatalf("growSmooth in-place tail not cleared: %v", grown)
		}
	})
}
