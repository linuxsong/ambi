package scene

import (
	"image"
	"math"
	"slices"
	"testing"
	"unsafe"
)

func TestBatchingAndClip(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}})
	s.AddQuad(Quad{Bounds: Rect{10, 0, 10, 10}})
	s.AddGlyph(Glyph{X: 1, Y: 1})
	s.PushClip(Rect{0, 0, 50, 50})
	s.PushClip(Rect{40, 40, 50, 50})
	if got := s.CurrentClip(); got != (Rect{40, 40, 10, 10}) {
		t.Fatalf("nested clip = %+v", got)
	}
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}}) // fully clipped: dropped
	s.AddQuad(Quad{Bounds: Rect{45, 45, 2, 2}})
	s.PopClip()
	s.PopClip()
	want := []Cmd{{CmdQuads, 0, 2}, {CmdGlyphs, 0, 1}, {CmdClip, 0, 1}, {CmdQuads, 2, 3}, {CmdClip, 1, 2}}
	checkCmds(t, &s, want)
	if s.Clips[0] != (Clip{Rect: Rect{40, 40, 10, 10}, MaskIndex: -1}) || s.Clips[1] != (Clip{Rect: Rect{0, 0, 100, 100}, MaskIndex: -1}) {
		t.Fatalf("clips = %+v", s.Clips)
	}
}

func checkCmds(t *testing.T, s *Scene, want []Cmd) {
	t.Helper()
	if len(s.Cmds) != len(want) {
		t.Fatalf("cmds = %+v, want %+v", s.Cmds, want)
	}
	for i := range want {
		if s.Cmds[i] != want[i] {
			t.Fatalf("cmd %d = %+v, want %+v (all %+v)", i, s.Cmds[i], want[i], s.Cmds)
		}
	}
}

func TestRoundedClipStack(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	outer := Rect{10, 10, 60, 60}
	s.PushRoundedClip(outer, UniformRadii(8))
	s.AddQuad(Quad{Bounds: Rect{0, 0, 100, 100}})
	// A plain clip narrows the scissor and keeps the rounded mask.
	s.PushClip(Rect{50, 50, 50, 50})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 100, 100}})
	// A nested rounded clip chains onto the enclosing mask; the scissor intersects.
	s.PushRoundedClip(Rect{40, 40, 40, 40}, UniformRadii(4))
	s.AddQuad(Quad{Bounds: Rect{0, 0, 100, 100}})
	// A non-positive radius behaves like PushClip.
	s.PushRoundedClip(Rect{55, 55, 10, 10}, [4]float32{})
	if s.ClipDepth() != 4 || s.CurrentClip() != (Rect{55, 55, 10, 10}) {
		t.Fatalf("depth %d clip %+v", s.ClipDepth(), s.CurrentClip())
	}
	s.AddQuad(Quad{Bounds: Rect{0, 0, 100, 100}})
	s.PopClip()
	s.PopClip()
	s.PopClip()
	s.AddQuad(Quad{Bounds: Rect{0, 0, 100, 100}})
	s.PopClip()
	s.PopClip() // unbalanced pop is ignored
	wantMasks := []ClipMask{
		{Rect: outer, Radii: UniformRadii(8), Parent: -1},
		{Rect: Rect{40, 40, 40, 40}, Radii: UniformRadii(4), Parent: 0},
	}
	if !slices.Equal(s.ClipMasks, wantMasks) {
		t.Fatalf("clipMasks = %+v, want %+v", s.ClipMasks, wantMasks)
	}
	want := []Clip{
		{Rect: outer, MaskIndex: 0},
		{Rect: Rect{50, 50, 20, 20}, MaskIndex: 0},
		{Rect: Rect{50, 50, 20, 20}, MaskIndex: 1},
		{Rect: Rect{55, 55, 10, 10}, MaskIndex: 1},
		{Rect: outer, MaskIndex: 0},
		{Rect: Rect{0, 0, 100, 100}, MaskIndex: -1},
	}
	if len(s.Clips) != len(want) {
		t.Fatalf("clips = %+v", s.Clips)
	}
	for i := range want {
		if s.Clips[i] != want[i] {
			t.Errorf("clip %d = %+v, want %+v", i, s.Clips[i], want[i])
		}
	}
	checkCmds(t, &s, []Cmd{
		{CmdClip, 0, 1}, {CmdQuads, 0, 1}, {CmdClip, 1, 2}, {CmdQuads, 1, 2}, {CmdClip, 2, 3}, {CmdQuads, 2, 3},
		{CmdClip, 3, 4}, {CmdQuads, 3, 4}, {CmdClip, 4, 5}, {CmdQuads, 4, 5}, {CmdClip, 5, 6},
	})
}

func TestShadowsAndImages(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	s.AddShadow(Shadow{Bounds: Rect{10, 10, 20, 20}, Blur: 8})
	s.AddShadow(Shadow{Bounds: Rect{40, 10, 20, 20}, Blur: 8, Spread: 2})
	s.AddImage(Image{Bounds: Rect{10, 40, 20, 20}, Src: src, Key: 1, Opacity: 1})
	s.AddImage(Image{Bounds: Rect{40, 40, 20, 20}, Key: 1, Opacity: 0.5})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}})
	s.AddShadow(Shadow{Bounds: Rect{0, 0, 5, 5}})
	s.PushClip(Rect{0, 0, 50, 50})
	// The blurred extent of a shadow reaches 1.5*Blur+Spread past Bounds.
	s.AddShadow(Shadow{Bounds: Rect{62, 10, 10, 10}, Blur: 8})            // extent starts at 50: dropped
	s.AddShadow(Shadow{Bounds: Rect{60, 10, 10, 10}, Blur: 8, Spread: 1}) // extent starts at 47: kept
	s.AddShadow(Shadow{Bounds: Rect{10, 10, 10, 10}, Spread: -5})         // empty after spread: dropped
	s.AddImage(Image{Bounds: Rect{50, 0, 10, 10}, Key: 2, Opacity: 1})    // clipped: dropped
	s.AddImage(Image{Bounds: Rect{0, 0, 10, 10}, Key: 2})                 // zero opacity: dropped
	s.PopClip()
	checkCmds(t, &s, []Cmd{
		{CmdShadows, 0, 2}, {CmdImages, 0, 2}, {CmdQuads, 0, 1}, {CmdShadows, 2, 3},
		{CmdClip, 0, 1}, {CmdShadows, 3, 4}, {CmdClip, 1, 2},
	})
	if e := (Shadow{Bounds: Rect{10, 10, 20, 20}, Blur: 4, Spread: 2}).Extent(); e != (Rect{2, 2, 36, 36}) {
		t.Errorf("extent = %+v", e)
	}

	// Reset keeps storage but drops the pixel references.
	images := s.Images[:cap(s.Images)]
	s.Reset(10, 10, Color{})
	if len(s.Shadows) != 0 || len(s.Images) != 0 || len(s.Cmds) != 0 || len(s.Clips) != 0 || s.ClipDepth() != 0 {
		t.Fatalf("Reset left %+v", s)
	}
	for i, img := range images {
		if img.Src != nil {
			t.Errorf("image %d still references its pixels after Reset", i)
		}
	}
}

func TestMasks(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	src := image.NewAlpha(image.Rect(0, 0, 10, 10))
	s.SetTransform(Transform{Scale: 1, X: 5})
	s.AddMask(Mask{X: 10, Y: 20, Src: src, Key: 1, Color: Color{A: 1}})
	s.SetTransform(Identity)
	s.AddMask(Mask{X: 30, Y: 20, Src: src, Key: 1, Color: Color{A: 0.5}})
	s.PushClip(Rect{0, 0, 50, 50})
	s.AddMask(Mask{X: 50, Y: 0, Src: src, Key: 2, Color: Color{A: 1}})                           // clipped: dropped
	s.AddMask(Mask{X: 41, Y: 0, Src: src, Key: 2, Color: Color{A: 1}})                           // overlaps the clip: kept
	s.AddMask(Mask{X: 0, Y: 0, Src: src, Key: 2})                                                // transparent: dropped
	s.AddMask(Mask{X: 0, Y: 0, Key: 2, Color: Color{A: 1}})                                      // no pixels: dropped
	s.AddMask(Mask{X: 0, Y: 0, Src: image.NewAlpha(image.Rect(0, 0, 0, 3)), Color: Color{A: 1}}) // empty: dropped
	from := s.Pos()
	s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}})
	s.AddMask(Mask{X: 1, Y: 2, Src: src, Key: 3, Color: Color{A: 0.8}})
	to := s.Pos()
	s.PopClip()
	checkCmds(t, &s, []Cmd{{CmdMasks, 0, 2}, {CmdClip, 0, 1}, {CmdMasks, 2, 3}, {CmdQuads, 0, 1}, {CmdMasks, 3, 4}, {CmdClip, 1, 2}})
	if m := s.Masks[0]; m.X != 15 || m.Y != 20 {
		t.Errorf("offset mask at %v,%v", m.X, m.Y)
	}
	s.CopyTranslated(from, to, 10, 20, 0.5)
	if m := s.Masks[len(s.Masks)-1]; len(s.Masks) != 5 || m.X != 11 || m.Y != 22 || m.Color.A != 0.4 || m.Key != 3 || m.Src != src {
		t.Errorf("copied mask %+v of %d", m, len(s.Masks))
	}
	if c := s.Clone(); &c.Masks[0] == &s.Masks[0] || c.Masks[0] != s.Masks[0] {
		t.Error("Clone shares or changes masks")
	}
	masks := s.Masks[:cap(s.Masks)]
	s.Reset(10, 10, Color{})
	if len(s.Masks) != 0 {
		t.Fatal("Reset kept masks")
	}
	for i, m := range masks {
		if m.Src != nil {
			t.Errorf("mask %d still references its pixels after Reset", i)
		}
	}
}

func TestSnapGlyphX(t *testing.T) {
	cases := []struct {
		x     float32
		whole float32
		sub   uint8
	}{
		// Whole pixels keep their position and phase 0.
		{0, 0, 0}, {10, 10, 0}, {-3, -3, 0}, {4096, 4096, 0},
		// Exact quarters.
		{10.25, 10, 1}, {10.5, 10, 2}, {10.75, 10, 3},
		// Nearest quarter; halfway rounds up, and the last eighth carries to
		// the next whole pixel.
		{10.1, 10, 0}, {10.125, 10, 1}, {10.3, 10, 1}, {10.4, 10, 2}, {10.6, 10, 2},
		{10.7, 10, 3}, {10.85, 10, 3}, {10.875, 11, 0}, {10.9, 11, 0},
		// Negative positions use the same grid.
		{-0.3, -1, 3}, {-0.5, -1, 2}, {-0.1, 0, 0}, {-2.6, -3, 2},
	}
	for _, c := range cases {
		whole, sub := SnapGlyphX(c.x)
		if whole != c.whole || sub != c.sub {
			t.Errorf("SnapGlyphX(%v) = %v, %d; want %v, %d", c.x, whole, sub, c.whole, c.sub)
		}
	}
	// The snapped position is within 1/8 px of the input for every phase.
	for i := -200; i <= 200; i++ {
		x := float32(i) * 0.0371
		whole, sub := SnapGlyphX(x)
		if sub >= SubpixelPhases {
			t.Fatalf("SnapGlyphX(%v) phase %d", x, sub)
		}
		if d := whole + float32(sub)/SubpixelPhases - x; d > 0.125+1e-5 || d < -0.125-1e-5 {
			t.Errorf("SnapGlyphX(%v) = %v + %d/4, off by %v", x, whole, sub, d)
		}
	}
	for _, x := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		if _, sub := SnapGlyphX(x); sub != 0 {
			t.Errorf("SnapGlyphX(%v) phase %d, want 0", x, sub)
		}
	}
}

func TestSnapGlyphWholeX(t *testing.T) {
	negZero := float32(math.Copysign(0, -1))
	cases := []struct {
		name string
		x    float32
		want float32
	}{
		{"zero", 0, 0},
		{"neg_zero", negZero, 0},
		{"pos_int", 10, 10},
		{"neg_int", -3, -3},
		{"large_int", 4096, 4096},
		{"at_2_24", 1 << 24, 1 << 24},
		{"pos_quarter", 10.25, 10},
		{"pos_below_half", math.Nextafter32(10.5, 10), 10},
		{"pos_exact_half", 10.5, 11},
		{"pos_three_quarters", 10.75, 11},
		{"pos_seven_eighths", 10.87, 11},
		{"neg_quarter", -0.25, 0},
		{"neg_exact_half", -0.5, 0},
		{"neg_below_half", math.Nextafter32(-0.5, -1), -1},
		{"neg_one_half", -1.5, -1},
		{"neg_two_three_quarters", -2.75, -3},
	}
	for _, tc := range cases {
		got := SnapGlyphWholeX(tc.x)
		if math.Float32bits(got) != math.Float32bits(tc.want) {
			t.Errorf("%s: SnapGlyphWholeX(%v) = %v (bits %#08x), want %v (bits %#08x)",
				tc.name, tc.x, got, math.Float32bits(got), tc.want, math.Float32bits(tc.want))
		}
	}

	// Translation invariance f(x+1) == f(x)+1 and unbiased error x - snapped in [-0.5, +0.5).
	var errSum float64
	const samples = 4000
	for i := -samples / 2; i < samples/2; i++ {
		x := float32(i) * 0.03125
		s := SnapGlyphWholeX(x)
		if sNext := SnapGlyphWholeX(x + 1); sNext != s+1 {
			t.Fatalf("translation invariance failed at x=%v: f(x)=%v f(x+1)=%v", x, s, sNext)
		}
		d := float64(x) - float64(s)
		if d < -0.5 || d >= 0.5 {
			t.Fatalf("SnapGlyphWholeX(%v) = %v: error %v outside [-0.5, +0.5)", x, s, d)
		}
		errSum += d
	}
	// Uniform grid over exact 1/32 steps has mean error -1/64 (exact discrete midpoint);
	// verify zero leftward -0.375 px bias.
	if mean := errSum / samples; math.Abs(mean) > 0.02 {
		t.Errorf("mean snapping error = %v, want near 0", mean)
	}

	// Non-finite inputs pass through unchanged for downstream renderer guards.
	if got := SnapGlyphWholeX(float32(math.NaN())); !math.IsNaN(float64(got)) {
		t.Errorf("SnapGlyphWholeX(NaN) = %v, want NaN", got)
	}
	if got := SnapGlyphWholeX(float32(math.Inf(1))); !math.IsInf(float64(got), 1) {
		t.Errorf("SnapGlyphWholeX(+Inf) = %v, want +Inf", got)
	}
	if got := SnapGlyphWholeX(float32(math.Inf(-1))); !math.IsInf(float64(got), -1) {
		t.Errorf("SnapGlyphWholeX(-Inf) = %v, want -Inf", got)
	}
}

func TestSnapGlyphSize(t *testing.T) {
	t.Run("boundary_values", func(t *testing.T) {
		negZero := float32(math.Copysign(0, -1))
		cases := []struct {
			name string
			in   float32
			want float32
		}{
			{"zero", 0, 0},
			{"neg_zero", negZero, 0},
			{"negative", -14.5, 0},
			{"neg_max_float32", -math.MaxFloat32, 0},
			{"nan", float32(math.NaN()), 0},
			{"pos_inf", float32(math.Inf(1)), 0},
			{"neg_inf", float32(math.Inf(-1)), 0},
			{"smallest_nonzero", math.SmallestNonzeroFloat32, 0},
			{"below_half_step", float32(1.0/128.0) - 1e-6, 0},
			{"exact_half_step", float32(1.0 / 128.0), float32(1.0 / 64.0)},
			{"exact_step", float32(1.0 / 64.0), float32(1.0 / 64.0)},
			{"below_2_24", math.Nextafter32(1<<24, 0), math.Nextafter32(1<<24, 0)},
			{"at_2_24", 1 << 24, 1 << 24},
			{"above_2_24", (1 << 24) + 2, (1 << 24) + 2},
			{"large_power", 1 << 30, 1 << 30},
			{"max_float32", math.MaxFloat32, math.MaxFloat32},
		}
		for _, tc := range cases {
			got := SnapGlyphSize(tc.in)
			if math.Float32bits(got) != math.Float32bits(tc.want) {
				t.Errorf("%s: SnapGlyphSize(%v) = %v (bits %#08x), want %v (bits %#08x)",
					tc.name, tc.in, got, math.Float32bits(got), tc.want, math.Float32bits(tc.want))
			}
		}
	})

	t.Run("norm_size_bitwise_alignment", func(t *testing.T) {
		// Reference formula matching text.normSize on [0, 4096].
		normRef := func(v float32) float32 {
			if !(v > 0) {
				return 0
			}
			return float32(math.Round(float64(v)*64) / 64)
		}
		samples := []float32{
			0, 0.001, 0.0078124, 0.0078125, 0.015625, 0.0234375,
			1, 9.99, 10, 12.333333, 13.75, 14.5, 21.000002, 20.999998,
			24.125, 31.992188, 32.007812, 63.99, 64, 128.75, 512.333, 4095.99, 4096,
		}
		for i := range 500 {
			samples = append(samples, float32(i)*0.137+0.003)
		}
		for _, v := range samples {
			got := SnapGlyphSize(v)
			want := normRef(v)
			if math.Float32bits(got) != math.Float32bits(want) {
				t.Fatalf("SnapGlyphSize(%v) = %v (%#08x), want %v (%#08x)",
					v, got, math.Float32bits(got), want, math.Float32bits(want))
			}
			// Idempotence: snapping an already snapped size is a no-op.
			if again := SnapGlyphSize(got); math.Float32bits(again) != math.Float32bits(got) {
				t.Fatalf("SnapGlyphSize(%v) not idempotent: %v (%#08x)", got, again, math.Float32bits(again))
			}
		}
	})

	t.Run("ulp_round_trip_convergence", func(t *testing.T) {
		logicalSizes := []float32{10, 12, 13, 14, 16, 20}
		scales := []float32{1, 1.25, 1.5, 1.75, 2, 2.625, 3, float32(140) / 120, float32(160) / 120, float32(200) / 120}
		driftCount := 0
		for _, logical := range logicalSizes {
			for _, scale := range scales {
				gSize := SnapGlyphSize(logical * scale)
				invScale := float32(1) / scale
				roundTrip := (gSize * invScale) * scale
				if roundTrip != gSize {
					driftCount++
				}
				got := SnapGlyphSize(roundTrip)
				if math.Float32bits(got) != math.Float32bits(gSize) {
					t.Errorf("logical=%v scale=%v: gSize=%v roundTrip=%v snapped=%v (bits %#08x vs %#08x)",
						logical, scale, gSize, roundTrip, got, math.Float32bits(got), math.Float32bits(gSize))
				}
				for _, drifted := range []float32{math.Nextafter32(gSize, float32(math.Inf(1))), math.Nextafter32(gSize, 0)} {
					if near := SnapGlyphSize(drifted); math.Float32bits(near) != math.Float32bits(gSize) {
						t.Errorf("1-ULP neighbor of %v (%v) snapped to %v", gSize, drifted, near)
					}
				}
			}
		}
		if driftCount == 0 {
			t.Fatal("expected at least one scale/size pair to exhibit ULP round-trip drift")
		}
		// Concrete ULP drift cases at 1.5x (14 -> 14.000001, 28 -> 28.000002)
		// and 1.75x (12 lp -> 21 -> 21.000002), plus +/-1 ULP around 21 px.
		for _, tc := range []struct {
			size  float32
			scale float32
		}{
			{14, 1.5},
			{28, 1.5},
			{21, 1.75},
		} {
			inv := float32(1) / tc.scale
			drifted := (tc.size * inv) * tc.scale
			if drifted == tc.size {
				t.Fatalf("expected size=%v @ %vx round-trip to drift, got exact %v", tc.size, tc.scale, drifted)
			}
			if got := SnapGlyphSize(drifted); math.Float32bits(got) != math.Float32bits(tc.size) {
				t.Fatalf("SnapGlyphSize(%v) = %v, want %v", drifted, got, tc.size)
			}
		}
		if got := SnapGlyphSize(math.Nextafter32(21, float32(math.Inf(1)))); math.Float32bits(got) != math.Float32bits(21) {
			t.Fatalf("SnapGlyphSize(nextafter(21, +Inf)) = %v, want 21", got)
		}
	})
}

func TestCopyTranslated(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 0.5}})
	from := s.Pos()
	s.AddQuad(Quad{Bounds: Rect{1, 1, 2, 2}, Fill: Color{A: 0.5}}) // merges into the command before the mark
	s.PushClip(Rect{10, 10, 20, 20})
	s.AddQuad(Quad{Bounds: Rect{10, 10, 5, 5}, Fill: Color{A: 0.5}})
	s.AddGlyph(Glyph{X: 12, Y: 14, Color: Color{A: 0.8}})
	s.PopClip()
	to := s.Pos()
	nq := len(s.Quads)
	s.CopyTranslated(from, to, 50, 40, 2)
	if got := len(s.Quads) - nq; got != 2 {
		t.Fatalf("copied %d quads, want 2 (not the one before the mark)", got)
	}
	if q := s.Quads[nq]; q.Bounds != (Rect{51, 41, 2, 2}) {
		t.Fatalf("first copied quad %+v", q)
	}
	q := s.Quads[len(s.Quads)-1]
	g := s.Glyphs[len(s.Glyphs)-1]
	if q.Bounds != (Rect{60, 50, 5, 5}) || q.Fill.A != 1 || g.X != 62 || g.Y != 54 || g.Color.A != 1 {
		t.Fatalf("copy: quad %+v glyph %+v", q, g)
	}
	if s.CurrentClip() != (Rect{0, 0, 100, 100}) {
		t.Fatalf("clip after copy %v", s.CurrentClip())
	}
	// The copied quad is drawn under the moved clip.
	var clip Rect
	for _, c := range s.Cmds {
		if c.Kind == CmdClip {
			clip = s.Clips[c.Start].Rect
		}
		if c.Kind == CmdQuads && c.End == len(s.Quads) {
			break
		}
	}
	if clip != (Rect{60, 50, 20, 20}) {
		t.Fatalf("copied quad clipped to %v", clip)
	}
}

// A clip selected before the mark (the trailing command when the range
// starts with draws) is not part of the range: the copy is drawn under the
// current clip, as for a range that does not start right after a clip.
func TestCopyTranslatedIgnoresClipBeforeMark(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{0, 0, 20, 20})
	from := s.Pos()
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	to := s.Pos()
	s.PopClip()
	s.CopyTranslated(from, to, 50, 50, 1)
	var clip Rect
	for _, c := range s.Cmds {
		if c.Kind == CmdClip {
			clip = s.Clips[c.Start].Rect
		}
		if c.Kind == CmdQuads && c.End == len(s.Quads) {
			break
		}
	}
	if clip != (Rect{0, 0, 100, 100}) {
		t.Fatalf("copied quad clipped to %v, want the current clip", clip)
	}
}

// ui's endExit takes a Pos and checkCulled then marks and rewinds at the
// same position: the clip entry the Pos ends on stays kept after Rewind, so
// a clip selected after the Pos is part of the copy.
func TestPosKeepsClipAcrossRewindAtSamePosition(t *testing.T) {
	var src Scene
	src.Reset(200, 200, Color{})
	src.PushClip(Rect{0, 0, 150, 150})
	src.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	src.PushClip(Rect{0, 0, 120, 120}) // the tail command is a clip
	p := src.Pos()
	m := src.Mark()
	src.PushClip(Rect{60, 60, 30, 30})
	src.Rewind(m)
	src.PushClip(Rect{20, 20, 30, 30})
	src.AddQuad(Quad{Bounds: Rect{25, 25, 10, 10}, Fill: Color{A: 1}})
	q := src.Pos()
	if got := src.Clips[p.clips-1].Rect; got != (Rect{0, 0, 120, 120}) {
		t.Fatalf("the clip entry the Pos ends on became %v", got)
	}
	var dst Scene
	dst.Reset(200, 200, Color{})
	dst.CopyFrom(&src, p, q, 0, 0, 1)
	var clip Rect
	for _, c := range dst.Cmds {
		if c.Kind == CmdClip {
			clip = dst.Clips[c.Start].Rect
		}
		if c.Kind == CmdQuads && c.End == len(dst.Quads) {
			break
		}
	}
	if len(dst.Quads) != 1 || clip != (Rect{20, 20, 30, 30}) {
		t.Fatalf("copied %d quads clipped to %v, want 1 under the clip selected after the Pos", len(dst.Quads), clip)
	}
}

func TestOffset(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{0, 0, 50, 50})
	s.SetTransform(Identity.Translate(30, 0))
	// Clips are reported in the moved coordinates: x 30..50 is -30..20.
	if c := s.CurrentClip(); c != (Rect{-30, 0, 50, 50}) {
		t.Fatalf("clip under offset %v", c)
	}
	s.AddQuad(Quad{Bounds: Rect{25, 0, 10, 10}, Fill: Color{A: 1}}) // moved out: culled
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	s.AddGlyph(Glyph{X: 1, Y: 2})
	s.PushClip(Rect{0, 0, 5, 5})
	if c := s.current().Rect; c != (Rect{30, 0, 5, 5}) {
		t.Fatalf("pushed clip %v, want moved", c)
	}
	s.PopClip()
	s.SetTransform(Identity)
	s.PopClip()
	if len(s.Quads) != 1 || s.Quads[0].Bounds != (Rect{30, 0, 10, 10}) || s.Glyphs[0].X != 31 {
		t.Fatalf("quads %+v glyphs %+v", s.Quads, s.Glyphs)
	}
}

func TestScaleTransform(t *testing.T) {
	var s Scene
	if s.Transform() != Identity {
		t.Fatalf("zero scene transform %+v", s.Transform())
	}
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{0, 0, 60, 60})
	// Twice the size about (10, 10), then 2 px right: p -> 2p - (8, 10).
	xf := Identity.Translate(2, 0).ScaleAbout(2, Point{10, 10})
	if xf != (Transform{2, -8, -10}) {
		t.Fatalf("composed %+v", xf)
	}
	s.SetTransform(xf)
	if c := s.CurrentClip(); c != (Rect{4, 5, 30, 30}) {
		t.Fatalf("clip under the transform %v", c)
	}
	box := Rect{10, 10, 5, 5}
	want := Rect{12, 10, 10, 10}
	s.AddQuad(Quad{Bounds: box, Fill: Color{A: 1}, BorderWidth: 1, Radii: [4]float32{3, 2, 1, 0}})
	s.AddGlyph(Glyph{Key: GlyphKey{Size: 8}, X: 10, Y: 20})
	s.AddShadow(Shadow{Bounds: box, Radii: [4]float32{1, 2, 0, 3}, Blur: 2, Spread: 1, Color: Color{A: 1}})
	s.AddImage(Image{Bounds: box, Radii: [4]float32{1, 0, 2, 3}, Opacity: 1})
	src := image.NewAlpha(image.Rect(0, 0, 4, 4))
	s.AddMask(Mask{X: 10, Y: 10, Src: src, Color: Color{A: 1}})
	s.PushRoundedClip(box, [4]float32{2, 1, 0, 3})
	if c := s.current(); c.MaskIndex != 0 || c.Rect != want || s.ClipMasks[0] != (ClipMask{Rect: want, Radii: [4]float32{4, 2, 0, 6}, Parent: -1}) {
		t.Fatalf("rounded clip %+v masks=%+v", c, s.ClipMasks)
	}
	s.PopClip()
	s.PushLayer(Layer{Bounds: box, Opacity: 1, Scale: 1.5, Origin: Point{15, 15}})
	s.AddQuad(Quad{Bounds: box, Fill: Color{A: 1}})
	s.PopLayer()
	if s.Transform() != xf {
		t.Fatalf("transform %+v, want %+v", s.Transform(), xf)
	}
	if q := s.Quads[0]; q.Bounds != want || q.BorderWidth != 2 || q.Radii != ([4]float32{6, 4, 2, 0}) {
		t.Errorf("quad %+v", q)
	}
	if g := s.Glyphs[0]; g.X != 12 || g.Y != 30 || g.Key.Size != 16 {
		t.Errorf("glyph %+v", g)
	}
	if sh := s.Shadows[0]; sh.Bounds != want || sh.Radii != ([4]float32{2, 4, 0, 6}) || sh.Blur != 4 || sh.Spread != 2 {
		t.Errorf("shadow %+v", sh)
	}
	if img := s.Images[0]; img.Bounds != want || img.Radii != ([4]float32{2, 0, 4, 6}) {
		t.Errorf("image %+v", img)
	}
	if m := s.Masks[0]; m.X != 12 || m.Y != 10 || m.Src != src {
		t.Errorf("mask %+v, want moved and unscaled", m)
	}
	if l := s.Layers[0]; l.Origin != (Point{22, 20}) || l.Scale != 1.5 || l.Bounds.Intersect(want) != l.Bounds {
		t.Errorf("layer %+v, want its origin mapped and its bounds within %v", l, want)
	}
	if s.SetTransform(Identity); s.xf != (Transform{}) {
		t.Errorf("restored identity stored as %+v, want the zero Transform", s.xf)
	}
	s.Reset(100, 100, Color{})
	if s.Transform() != Identity {
		t.Errorf("Reset kept the transform %+v", s.Transform())
	}
	// A zero Scale stands for 1: the translation still applies.
	s.SetTransform(Transform{X: 5})
	if got, want := s.CurrentClip(), (Rect{X: -5, W: 100, H: 100}); got != want {
		t.Errorf("clip under a translation with zero Scale %+v, want %+v", got, want)
	}
	if got := s.Transform(); got != (Transform{Scale: 1, X: 5}) {
		t.Errorf("transform %+v, want Scale 1", got)
	}
}

func TestAddGlyphs(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.AddGlyph(Glyph{X: 1})
	// Full, Glyphs grows as appending a glyph would.
	grown := cap(append(s.Glyphs[:1:1], Glyph{}))
	gs := s.GlyphBuffer()
	if len(gs) != 0 || len(s.Glyphs)+cap(gs) != grown {
		t.Fatalf("buffer len %d cap %d after 1 glyph, want room up to %d", len(gs), cap(gs), grown)
	}
	gs = append(gs, Glyph{X: 2})
	s.AddGlyphs(gs)
	s.AddGlyphs([]Glyph{{X: 3}})
	s.SetTransform(Transform{Scale: 2, X: 10})
	s.AddGlyphs(append(s.GlyphBuffer(), Glyph{Key: GlyphKey{Size: 4}, X: 4, Y: 1}))
	if g := s.Glyphs[3]; len(s.Glyphs) != 4 || s.Glyphs[1].X != 2 || s.Glyphs[2].X != 3 || g.X != 18 || g.Y != 2 || g.Key.Size != 8 {
		t.Errorf("glyphs %+v, want the last one transformed", s.Glyphs)
	}
	s.AddGlyphs(nil)
	s.AddQuad(Quad{Bounds: Rect{0, 0, 1, 1}, Fill: Color{A: 1}})
	s.AddGlyphs([]Glyph{{X: 5}, {X: 6}})
	want := []Cmd{{Kind: CmdGlyphs, Start: 0, End: 4}, {Kind: CmdQuads, Start: 0, End: 1}, {Kind: CmdGlyphs, Start: 4, End: 6}}
	if !slices.Equal(s.Cmds, want) {
		t.Errorf("cmds %+v, want %+v", s.Cmds, want)
	}
}

func TestCopyFromOtherScene(t *testing.T) {
	var src, dst Scene
	src.Reset(100, 100, Color{})
	from := src.Pos()
	src.PushClip(Rect{10, 10, 20, 20})
	src.AddQuad(Quad{Bounds: Rect{10, 10, 5, 5}, Fill: Color{A: 1}})
	src.PopClip()
	to := src.Pos()
	dst.Reset(100, 100, Color{})
	dst.PushClip(Rect{0, 0, 40, 40})
	xf := Transform{Scale: 2, X: 5}
	dst.SetTransform(xf) // the copy is in scene space already: not applied
	dst.CopyFrom(&src, from, to, 20, 0, 0.5)
	if len(dst.Quads) != 1 || dst.Quads[0].Bounds != (Rect{30, 10, 5, 5}) || dst.Quads[0].Fill.A != 0.5 {
		t.Fatalf("copied %+v", dst.Quads)
	}
	// The moved clip stays inside the clip current at the copy.
	var clip Rect
	for _, c := range dst.Cmds {
		if c.Kind == CmdClip {
			clip = dst.Clips[c.Start].Rect
		}
		if c.Kind == CmdQuads {
			break
		}
	}
	if clip != (Rect{30, 10, 10, 20}) {
		t.Fatalf("copied quad clipped to %v", clip)
	}
	if dst.Transform() != xf {
		t.Fatal("CopyFrom changed the transform")
	}
}

func TestRedacted(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	if s.Redacted() != &s {
		t.Fatal("a scene without placeholders is returned as is")
	}
	from := s.Pos()
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{G: 1}, Redact: true})
	to := s.Pos()
	s.CopyTranslated(from, to, 20, 0, 0.9) // a drag ghost keeps the placeholder
	r := s.Redacted()
	if r == &s || len(r.Quads) != 4 || len(r.Cmds) != len(s.Cmds) {
		t.Fatalf("copy: %+v", r)
	}
	for i, q := range r.Quads {
		want := s.Quads[i].Fill
		if q.Redact {
			want.A = 1
		}
		if q.Fill != want || s.Quads[i].Redact && s.Quads[i].Fill.A != 0 {
			t.Errorf("quad %d: %+v (original %+v)", i, q, s.Quads[i])
		}
	}
	if !r.Quads[3].Redact {
		t.Error("translated copy lost the placeholder")
	}
}

func TestRedactedSceneCopiesAndReuse(t *testing.T) {
	var src, dst Scene
	src.Reset(100, 100, Color{})
	dst.Reset(100, 100, Color{})
	start := src.Pos()
	src.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}})
	middle := src.Pos()
	src.AddBorderQuad(Quad{Bounds: Rect{10, 0, 10, 10}, Redact: true}, [4]float32{1, 2, 3, 4})
	end := src.Pos()
	dst.CopyFrom(&src, start, middle, 0, 0, 1)
	dst.CopyInOuterClip(&src, middle, end, 100, 0, 1, 0) // fully clipped
	if dst.Redacted() != &dst || testing.AllocsPerRun(100, func() { dst.Redacted() }) != 0 {
		t.Fatal("a public range must keep the allocation-free fast path")
	}
	public := dst.Mark()
	dst.CopyFrom(&src, middle, end, 0, 0, 1)
	private := dst.Mark()
	dst.AddQuad(Quad{Bounds: Rect{30, 0, 10, 10}})
	dst.Rewind(private)
	clone := dst.Clone()
	dst.Rewind(public)
	if dst.Redacted() != &dst {
		t.Fatal("rewinding past the last placeholder must restore the fast path")
	}
	dst.CopyInOuterClip(&src, middle, end, 0, 0, 1, 0)
	for _, s := range []*Scene{&src, clone, &dst} {
		if r := s.Redacted(); r == s || len(r.Quads) != 2 || r.Quads[1].Fill.A != 1 || s.Quads[1].Fill.A != 0 {
			t.Fatalf("missing or mutated placeholder: %+v", s.Quads)
		}
		s.Reset(100, 100, Color{})
		if s.Redacted() != s {
			t.Fatal("reset retained the redaction flag")
		}
	}
}

func TestLayerCommands(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushRoundedClip(Rect{0, 0, 60, 60}, UniformRadii(4))
	s.SetTransform(Transform{Scale: 1, X: 10})
	s.PushLayer(Layer{Bounds: Rect{0, 0, 30, 30}, Opacity: 0.5, Scale: 1, Origin: Point{15, 15}})
	if s.LayerDepth() != 1 {
		t.Fatalf("depth %d", s.LayerDepth())
	}
	// Inside the layer only its bounds clip; the rounded clip applies when
	// the layer is composited.
	if c := s.current(); c != (Clip{Rect: Rect{10, 0, 30, 30}, MaskIndex: -1}) {
		t.Fatalf("clip inside the layer %+v", c)
	}
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	s.PushLayer(Layer{Bounds: Rect{5, 5, 10, 10}, Opacity: 0.5, Scale: 1})
	s.AddGlyph(Glyph{Key: GlyphKey{Size: 4}, X: 6, Y: 6, Color: Color{A: 1}})
	s.PushClip(Rect{0, 0, 8, 8}) // left pushed: PopLayer drops it
	s.PopLayer()
	s.PopLayer()
	s.SetTransform(Identity)
	if s.LayerDepth() != 0 || s.ClipDepth() != 1 {
		t.Fatalf("depths after pop: layers %d clips %d", s.LayerDepth(), s.ClipDepth())
	}
	// Moved by the offset, and shrunk to what is drawn, grown by a pixel:
	// the quad and the nested layer.
	if l := s.Layers[0]; l.Bounds != (Rect{10, 0, 16, 16}) || l.Origin != (Point{25, 15}) {
		t.Fatalf("outer layer %+v", l)
	}
	if l := s.Layers[1]; l.Bounds != (Rect{15, 5, 10, 10}) {
		t.Fatalf("nested layer %+v", l)
	}
	want := []Cmd{
		{CmdClip, 0, 1}, {CmdLayer, 0, 1}, {CmdClip, 1, 2}, {CmdQuads, 0, 1},
		{CmdLayer, 1, 2}, {CmdClip, 2, 3}, {CmdGlyphs, 0, 1}, {CmdClip, 3, 4}, {CmdLayerEnd, 1, 2},
		{CmdClip, 4, 5}, {CmdLayerEnd, 0, 1}, {CmdClip, 5, 6},
	}
	checkCmds(t, &s, want)
	if s.Clips[4] != (Clip{Rect: Rect{10, 0, 30, 30}, MaskIndex: -1}) || s.Clips[5] != s.Clips[0] {
		t.Fatalf("restored clips %+v", s.Clips)
	}
	c := s.Clone()
	if len(c.Layers) != 2 || &c.Layers[0] == &s.Layers[0] {
		t.Fatal("Clone shares or drops layers")
	}
}

// A layer that gets no primitive leaves no trace, nested or not.
func TestEmptyLayerRemoved(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{0, 0, 50, 50})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	before := s.Clone()
	s.PushLayer(Layer{Bounds: Rect{0, 0, 20, 20}, Opacity: 0.5, Scale: 1})
	s.PushLayer(Layer{Bounds: Rect{0, 0, 10, 10}, Opacity: 0.5, Scale: 1})
	s.PushClip(Rect{2, 2, 5, 5})
	s.AddQuad(Quad{Bounds: Rect{30, 30, 5, 5}, Fill: Color{A: 1}}) // outside the layer: culled
	s.PopClip()
	s.PopLayer()
	s.PopLayer()
	if len(s.Layers) != 0 || len(s.Quads) != 1 || s.current() != before.current() {
		t.Fatalf("layers %+v quads %+v clip %+v", s.Layers, s.Quads, s.current())
	}
	checkCmds(t, &s, before.Cmds)
	if s.Clips[len(s.Clips)-1] != before.Clips[len(before.Clips)-1] {
		t.Fatalf("trailing clip %+v, want %+v", s.Clips, before.Clips)
	}
}

// Copying a range with layers copies the layers; alpha multiplies what is
// outside them, the outermost layers' opacity included, and nothing inside.
func TestCopyFromLayers(t *testing.T) {
	var src, dst Scene
	src.Reset(100, 100, Color{})
	from := src.Pos()
	src.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 0.8}})
	src.PushLayer(Layer{Bounds: Rect{10, 10, 20, 20}, Opacity: 0.8, Scale: 0.9, Rotation: 1, Origin: Point{20, 20}})
	src.AddQuad(Quad{Bounds: Rect{10, 10, 5, 5}, Fill: Color{A: 0.8}})
	src.PushLayer(Layer{Bounds: Rect{12, 12, 5, 5}, Opacity: 0.8, Scale: 1})
	src.PushRoundedClip(Rect{12, 12, 5, 5}, UniformRadii(2))
	src.AddImage(Image{Bounds: Rect{12, 12, 5, 5}, Opacity: 0.8, Src: image.NewRGBA(image.Rect(0, 0, 1, 1))})
	src.PopClip()
	src.PopLayer()
	src.PushClip(Rect{11, 11, 4, 4})
	src.AddGlyph(Glyph{Key: GlyphKey{Size: 2}, X: 11, Y: 11, Color: Color{A: 0.8}})
	src.PopClip()
	src.PopLayer()
	to := src.Pos()

	dst.Reset(100, 100, Color{})
	dst.PushClip(Rect{0, 0, 90, 90})
	dst.CopyFrom(&src, from, to, 50, 0, 0.5)
	if dst.LayerDepth() != 0 || dst.ClipDepth() != 1 {
		t.Fatalf("depths after copy: layers %d clips %d", dst.LayerDepth(), dst.ClipDepth())
	}
	if len(dst.Layers) != 2 {
		t.Fatalf("layers %+v", dst.Layers)
	}
	outer, inner := dst.Layers[0], dst.Layers[1]
	if outer.Bounds != (Rect{60, 10, 8, 8}) || outer.Origin != (Point{70, 20}) || outer.Opacity != 0.4 ||
		outer.Scale != 0.9 || outer.Rotation != 1 {
		t.Fatalf("outer layer %+v", outer)
	}
	if inner.Opacity != 0.8 {
		t.Fatalf("nested layer opacity %v, want unchanged", inner.Opacity)
	}
	if dst.Quads[0].Fill.A != 0.4 || dst.Quads[1].Fill.A != 0.8 || dst.Images[0].Opacity != 0.8 || dst.Glyphs[0].Color.A != 0.8 {
		t.Fatalf("alphas: quads %+v image %v glyph %v", dst.Quads, dst.Images[0].Opacity, dst.Glyphs[0].Color.A)
	}
	var kinds []CmdKind
	for _, c := range dst.Cmds {
		if c.Kind != CmdClip {
			kinds = append(kinds, c.Kind)
		}
	}
	wantKinds := []CmdKind{CmdQuads, CmdLayer, CmdQuads, CmdLayer, CmdImages, CmdLayerEnd, CmdGlyphs, CmdLayerEnd}
	if !slices.Equal(kinds, wantKinds) {
		t.Fatalf("command kinds %v, want %v", kinds, wantKinds)
	}
	// The glyph's clip is the copied clip, inside the copied layer.
	var clip Rect
	for _, c := range dst.Cmds {
		if c.Kind == CmdClip {
			clip = dst.Clips[c.Start].Rect
		}
		if c.Kind == CmdGlyphs {
			break
		}
	}
	if clip != (Rect{61, 11, 4, 4}) {
		t.Fatalf("glyph clipped to %v", clip)
	}
}

// A range that starts or ends inside a layer copies the part inside it
// without that layer's commands, and the copy is balanced.
func TestCopyFromPartOfLayer(t *testing.T) {
	var src Scene
	src.Reset(100, 100, Color{})
	src.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
	from := src.Pos()
	src.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
	src.PopLayer()
	src.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 0.8})
	src.AddQuad(Quad{Bounds: Rect{10, 0, 5, 5}, Fill: Color{A: 1}})
	to := src.Pos()
	src.PopLayer()

	var dst Scene
	dst.Reset(100, 100, Color{})
	dst.CopyFrom(&src, from, to, 0, 50, 0.5)
	if dst.LayerDepth() != 0 || len(dst.Layers) != 1 {
		t.Fatalf("depth %d layers %+v", dst.LayerDepth(), dst.Layers)
	}
	if dst.Quads[0].Fill.A != 0.5 || dst.Quads[1].Fill.A != 1 {
		t.Fatalf("quads %+v: the first is outside any copied layer", dst.Quads)
	}
	var kinds []CmdKind
	for _, c := range dst.Cmds {
		if c.Kind != CmdClip {
			kinds = append(kinds, c.Kind)
		}
	}
	if want := []CmdKind{CmdQuads, CmdLayer, CmdQuads, CmdLayerEnd}; !slices.Equal(kinds, want) {
		t.Fatalf("command kinds %v, want %v", kinds, want)
	}
	if dst.current() != (Clip{Rect: Rect{0, 0, 100, 100}, MaskIndex: -1}) {
		t.Fatalf("clip after copy %+v", dst.current())
	}
}

// A copied layer whose content is all clipped out is removed, and the clip
// selected before it is kept.
func TestCopyFromDropsEmptyLayer(t *testing.T) {
	var src Scene
	src.Reset(100, 100, Color{})
	from := src.Pos()
	src.PushClip(Rect{0, 0, 30, 30})
	src.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
	src.PushLayer(Layer{Bounds: Rect{20, 20, 10, 10}, Opacity: 0.5, Scale: 1})
	src.AddQuad(Quad{Bounds: Rect{20, 20, 5, 5}, Fill: Color{A: 1}})
	src.PopLayer()
	src.AddQuad(Quad{Bounds: Rect{1, 1, 5, 5}, Fill: Color{A: 1}})
	src.PopClip()
	to := src.Pos()

	var dst Scene
	dst.Reset(100, 100, Color{})
	dst.PushClip(Rect{0, 0, 20, 20}) // the layer's copy falls outside
	dst.CopyFrom(&src, from, to, 0, 0, 1)
	if len(dst.Layers) != 0 || len(dst.Quads) != 2 {
		t.Fatalf("layers %+v quads %+v", dst.Layers, dst.Quads)
	}
	var clip Rect
	for _, c := range dst.Cmds {
		if c.Kind == CmdLayer || c.Kind == CmdLayerEnd {
			t.Fatalf("layer command left: %+v", dst.Cmds)
		}
		if c.Kind == CmdClip {
			clip = dst.Clips[c.Start].Rect
		}
		if c.Kind == CmdQuads && c.End == 2 {
			break
		}
	}
	if clip != (Rect{0, 0, 20, 20}) {
		t.Fatalf("quad after the dropped layer clipped to %v", clip)
	}
}

// A transformed layer keeps the content whose composited image can show
// inside the clip; a layer scaled to nothing is removed.
func TestTransformedLayerBounds(t *testing.T) {
	l := Layer{Scale: 1, Rotation: math.Pi / 2, Origin: Point{50, 50}}
	// Clockwise with y down: right of the origin goes below it.
	if p := l.Map(Point{60, 50}); math.Abs(float64(p.X-50)) > 1e-4 || math.Abs(float64(p.Y-60)) > 1e-4 {
		t.Fatalf("Map = %+v, want (50, 60)", p)
	}
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{0, 0, 60, 100})
	l.Bounds = Rect{0, 0, 100, 100}
	s.PushLayer(l)
	// Content (x, y) lands at (100-y, x): x' <= 60 keeps y >= 40
	// plus one texel for filtering, limited by the explicit bounds.
	if b := s.Layers[0].Bounds; b != (Rect{0, 39, 100, 61}) {
		t.Fatalf("rotated layer bounds %+v, want {0 39 100 61}", b)
	}
	s.PopLayer()

	n := len(s.Cmds)
	s.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 1, Scale: 0})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	s.PopLayer()
	if len(s.Cmds) != n || len(s.Quads) != 0 || len(s.Layers) != 0 {
		t.Fatalf("zero-scale layer left %+v", s.Cmds[n:])
	}
}

func TestScaledLayerEdgeSampling(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		layer         Layer
		want          Rect
	}{
		{100, 100, Layer{Scale: 2, Opacity: 0.5, Origin: Point{50, 50}}, Rect{24, 24, 52, 52}},
		{128, 96, Layer{Scale: 3, Opacity: 1, Origin: Point{64, 48}, Bounds: Rect{32, 24, 64, 48}}, Rect{41, 31, 46, 34}},
	} {
		var s Scene
		s.Reset(tc.width, tc.height, Color{})
		s.PushLayer(tc.layer)
		clip := s.CurrentClip()
		s.AddQuad(Quad{Bounds: Rect{0, 0, float32(tc.width), float32(tc.height)}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()
		l := s.Layers[0]
		if clip != tc.want || l.Bounds != tc.want {
			t.Errorf("scale %g: source clip %+v, final bounds %+v, want %+v", l.Scale, clip, l.Bounds, tc.want)
		}

		// On a solid scanline bilinear filtering reduces to two horizontal
		// taps. Only texels drawn inside both the clip and page contribute.
		drawn := clip.Intersect(l.Bounds).Intersect(s.Quads[0].Bounds)
		width, origin := float64(tc.width), float64(l.Origin.X)
		for _, x := range []float64{0.5, 1.5, width - 1.5, width - 0.5} {
			u := origin + (x-origin)/float64(l.Scale)
			left := math.Floor(u-0.5) + 0.5
			var alpha float64
			for _, center := range []float64{left, left + 1} {
				if center >= float64(drawn.X) && center < float64(drawn.X+drawn.W) {
					alpha += (1 - math.Abs(center-u)) * float64(l.Opacity)
				}
			}
			if alpha != float64(tc.layer.Opacity) {
				t.Errorf("scale %g at x=%g (source %g): alpha %g, want %g", l.Scale, x, u, alpha, tc.layer.Opacity)
			}
		}
	}
}

func TestMinifiedLayerSourceClip(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{30.25, 32.125, 36.5, 32.5})
	l := Layer{Scale: 0.5, Opacity: 1, Origin: Point{50, 50}}
	s.PushLayer(l)
	// The inverse clip is [10.5,83.5) x [14.25,79.25).
	if got := s.CurrentClip(); got != (Rect{9, 13, 76, 68}) {
		t.Fatalf("minified source clip %+v", got)
	}
	s.PopLayer()
	l.Bounds = Rect{9.5, 0, 100, 80.5}
	s.PushLayer(l)
	if got := s.CurrentClip(); got != (Rect{9.5, 13, 75.5, 67.5}) {
		t.Fatalf("explicit bounds lost after expansion: %+v", got)
	}
	s.PopLayer()
	s.PushClip(Rect{90, 90, 5, 5})
	l.Bounds = Rect{}
	s.PushLayer(l)
	if got := s.CurrentClip(); !got.Empty() {
		t.Fatalf("empty clip grew to %+v", got)
	}
}

// A layer with zero Bounds takes the clip, and PopLayer shrinks every
// layer to what it draws, grown by a pixel: primitives within their clips,
// glyphs two font sizes around their origin, and nested layers where they
// are composited. A layer whose content all hides keeps its commands, with
// empty bounds, and copies skip it.
func TestLayerShrinksToContent(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushClip(Rect{10, 10, 80, 80})
	s.PushLayer(Layer{Opacity: 1, Scale: 1})
	if b := s.Layers[0].Bounds; b != (Rect{10, 10, 80, 80}) {
		t.Fatalf("zero bounds became %+v, want the clip", b)
	}
	s.AddQuad(Quad{Bounds: Rect{20, 20, 5, 5}, Fill: Color{A: 1}})
	s.PushClip(Rect{0, 0, 22, 100})
	s.AddQuad(Quad{Bounds: Rect{12, 50, 30, 5}, Fill: Color{A: 1}}) // clipped to x < 22
	s.PopClip()
	s.AddGlyph(Glyph{Key: GlyphKey{Size: 3}, X: 40, Y: 40, Color: Color{A: 1}})
	// Scaled 2× about (60, 60): content [59, 66] lands on [58, 72].
	s.PushLayer(Layer{Opacity: 1, Scale: 2, Origin: Point{60, 60}})
	s.AddQuad(Quad{Bounds: Rect{60, 60, 5, 5}, Fill: Color{A: 1}})
	s.PopLayer()
	s.PopLayer()
	if b := s.Layers[1].Bounds; b != (Rect{59, 59, 7, 7}) {
		t.Fatalf("nested layer %+v", b)
	}
	if b := s.Layers[0].Bounds; b != (Rect{11, 19, 62, 54}) {
		t.Fatalf("outer layer %+v, want {11 19 62 54}", b)
	}

	from := s.Pos()
	s.PushLayer(Layer{Opacity: 1, Scale: 1})
	s.PushLayer(Layer{Opacity: 0, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{20, 20, 5, 5}, Fill: Color{A: 1}})
	s.PopLayer()
	s.PopLayer()
	if len(s.Layers) != 4 || !s.Layers[2].Bounds.Empty() || len(s.Quads) != 4 {
		t.Fatalf("hidden content: layers %+v", s.Layers)
	}
	s.AddQuad(Quad{Bounds: Rect{30, 30, 5, 5}, Fill: Color{A: 1}})
	var c Scene
	c.Reset(100, 100, Color{})
	c.CopyFrom(&s, from, s.Pos(), 0, 0, 1)
	if len(c.Layers) != 0 || len(c.Quads) != 1 || c.Quads[0].Bounds != (Rect{30, 30, 5, 5}) {
		t.Fatalf("copy of a hidden layer: layers %+v quads %+v", c.Layers, c.Quads)
	}
}

func TestNonuniformBorderSceneLifetime(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	from := s.Mark()
	q := Quad{Bounds: Rect{2, 3, 14, 17}, Radii: [4]float32{2, 4, 1, 3}}
	raw := [4]float32{1, 0, 3, 2}
	s.SetTransform(Transform{Scale: 2})
	s.AddBorderQuad(q, raw)
	s.PushInsetClip(Rect{4, 4, 12, 13}, q.Radii, raw)
	s.AddQuad(q)
	s.PopClip()
	s.SetTransform(Identity)
	to := s.Pos()
	original := s.Clone()
	s.CopyTranslated(from.Pos(), to, 10, 15, 1)
	for _, index := range []int{0, 2} {
		if widths, ok := s.BorderWidths(index); !ok || widths != [4]float32{2, 0, 6, 4} {
			t.Fatalf("quad %d widths %v recorded %t", index, widths, ok)
		}
	}
	if len(original.Quads) != 2 || len(s.Quads) != 4 {
		t.Fatalf("original and copied quad counts %d, %d", len(original.Quads), len(s.Quads))
	}
	s.Rewind(from)
	s.AddQuad(q)
	if _, ok := s.BorderWidths(0); ok {
		t.Fatal("rewound edge widths survived index reuse")
	}
	if widths, ok := original.BorderWidths(0); !ok || widths != [4]float32{2, 0, 6, 4} {
		t.Fatal("rewinding changed the original scene")
	}
}

func TestNormalizeAndScaleRadii(t *testing.T) {
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	nan := float32(math.NaN())
	cases := []struct {
		name string
		r    Rect
		in   [4]float32
		want [4]float32
	}{
		{"zero", Rect{W: 100, H: 40}, [4]float32{}, [4]float32{}},
		{"empty_rect", Rect{W: 0, H: 40}, [4]float32{8, 8, 8, 8}, [4]float32{}},
		{"neg_rect", Rect{W: -10, H: 40}, [4]float32{8, 8, 8, 8}, [4]float32{}},
		{"nan_rect", Rect{W: nan, H: 40}, [4]float32{8, 8, 8, 8}, [4]float32{}},
		{"inf_rect", Rect{W: inf, H: 40}, [4]float32{8, 8, 8, 8}, [4]float32{}},
		{"no_overlap", Rect{W: 100, H: 100}, [4]float32{80, 20, 0, 0}, [4]float32{80, 20, 0, 0}},
		{"css_proportional_scale", Rect{W: 100, H: 100}, [4]float32{80, 80, 20, 20}, [4]float32{50, 50, 12.5, 12.5}},
		{"height_constrains_all", Rect{W: 200, H: 40}, [4]float32{30, 10, 10, 50}, [4]float32{15, 5, 5, 25}},
		{"pill_all_inf", Rect{W: 100, H: 40}, UniformRadii(inf), UniformRadii(20)},
		{"circle_all_inf", Rect{W: 32, H: 32}, UniformRadii(inf), UniformRadii(16)},
		{"top_pill_inf", Rect{W: 100, H: 40}, [4]float32{inf, inf, 0, 0}, [4]float32{40, 40, 0, 0}},
		{"top_pill_narrow_inf", Rect{W: 60, H: 40}, [4]float32{inf, inf, 0, 0}, [4]float32{30, 30, 0, 0}},
		{"invalid_mixed", Rect{W: 100, H: 100}, [4]float32{-5, nan, negInf, inf}, [4]float32{0, 0, 0, 100}},
		{"float32_max_no_overflow", Rect{W: 100, H: 60}, [4]float32{3e38, 3e38, 0, 0}, [4]float32{50, 50, 0, 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeRadii(tc.r, tc.in)
			for i := range 4 {
				if math.IsNaN(float64(got[i])) || math.IsInf(float64(got[i]), 0) {
					t.Fatalf("NormalizeRadii(%v, %v)[%d] = %v (non-finite)", tc.r, tc.in, i, got[i])
				}
				if math.Abs(float64(got[i]-tc.want[i])) > 1e-4 {
					t.Fatalf("NormalizeRadii(%v, %v) = %v, want %v", tc.r, tc.in, got, tc.want)
				}
			}
		})
	}

	// Normalization commutes with positive scaling (logical vs physical pixels).
	rect := Rect{W: 120, H: 50}
	in := [4]float32{inf, 30, 90, 15}
	for _, k := range []float32{0.5, 1.5, 2, 3} {
		a := ScaleRadii(NormalizeRadii(rect, in), k)
		b := NormalizeRadii(Rect{W: rect.W * k, H: rect.H * k}, ScaleRadii(in, k))
		for i := range 4 {
			if math.Abs(float64(a[i]-b[i])) > 1e-3 {
				t.Errorf("scale=%v corner %d: k*norm=%v vs norm(k*r)=%v", k, i, a[i], b[i])
			}
		}
	}

	// ScaleRadii prevents 0 * +Inf = NaN and strips invalid inputs.
	if got := ScaleRadii([4]float32{inf, 10, -3, nan}, 0); got != ([4]float32{}) {
		t.Fatalf("ScaleRadii(..., 0) = %v, want zero", got)
	}
	if got := ScaleRadii([4]float32{inf, 10, -3, nan}, 2); got != ([4]float32{inf, 20, 0, 0}) {
		t.Fatalf("ScaleRadii(..., 2) = %v, want [+Inf 20 0 0]", got)
	}
}

func TestPushRoundedClipSanitizesDirtyRadiiForCopy(t *testing.T) {
	nan := float32(math.NaN())
	dirty := [4]float32{nan, 10, -3, 0}
	want := [4]float32{0, 10, 0, 0}

	for _, tc := range []struct {
		name string
		push func(s *Scene)
	}{
		{
			name: "rounded_clip",
			push: func(s *Scene) { s.PushRoundedClip(Rect{10, 10, 80, 80}, dirty) },
		},
		{
			name: "inset_clip",
			push: func(s *Scene) { s.PushInsetClip(Rect{12, 12, 76, 76}, dirty, [4]float32{2, 2, 2, 2}) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Scene
			s.Reset(200, 200, Color{})
			tc.push(&s)
			if len(s.Clips) == 0 || s.Clips[len(s.Clips)-1].MaskIndex != 0 || len(s.ClipMasks) == 0 {
				t.Fatal("expected pushed clip mask")
			}
			got := s.ClipMasks[s.Clips[len(s.Clips)-1].MaskIndex].Radii
			if got != want {
				t.Fatalf("clip Radii = %v, want %v (must strip NaN/negative on identity transform)", got, want)
			}

			// Mark inside the ancestor rounded clip, draw a quad, and copy
			// via CopyFrom and CopyTranslated. If NaN remained in Clip or
			// ClipMask, ancestor rounded masks could leak across the copy.
			from := s.Pos()
			s.AddQuad(Quad{Bounds: Rect{20, 20, 30, 30}, Fill: Color{R: 1, A: 1}})
			to := s.Pos()
			s.PopClip()

			var dst Scene
			dst.Reset(200, 200, Color{})
			dst.CopyFrom(&s, from, to, 15, 5, 1)
			if len(dst.Quads) != 1 || dst.Quads[0].Bounds != (Rect{35, 25, 30, 30}) {
				t.Fatalf("CopyFrom quads = %+v, want translated quad at (35,25,30,30)", dst.Quads)
			}
			if len(dst.ClipMasks) != 0 {
				t.Fatalf("CopyFrom leaked ancestor clip masks = %+v", dst.ClipMasks)
			}
			for i, cl := range dst.Clips {
				if cl.MaskIndex != -1 {
					t.Fatalf("CopyFrom leaked ancestor rounded clip[%d] = %+v", i, cl)
				}
			}

			clipsBefore := len(s.Clips)
			masksBefore := len(s.ClipMasks)
			s.CopyTranslated(from, to, 40, 10, 1)
			if len(s.Quads) != 2 || s.Quads[1].Bounds != (Rect{60, 30, 30, 30}) {
				t.Fatalf("CopyTranslated quads = %+v, want translated quad at (60,30,30,30)", s.Quads)
			}
			if len(s.ClipMasks) != masksBefore {
				t.Fatalf("CopyTranslated leaked ancestor clip masks: before=%d after=%d", masksBefore, len(s.ClipMasks))
			}
			for i := clipsBefore; i < len(s.Clips); i++ {
				if s.Clips[i].MaskIndex != -1 {
					t.Fatalf("CopyTranslated leaked ancestor rounded clip[%d] = %+v", i, s.Clips[i])
				}
			}
		})
	}
}

func assertBalancedLayers(t *testing.T, s *Scene) {
	t.Helper()
	var stack []int
	for i, cmd := range s.Cmds {
		switch cmd.Kind {
		case CmdLayer:
			stack = append(stack, cmd.Start)
		case CmdLayerEnd:
			if len(stack) == 0 || stack[len(stack)-1] != cmd.Start {
				t.Fatalf("cmd %d unbalanced CmdLayerEnd %d (stack=%v)", i, cmd.Start, stack)
			}
			stack = stack[:len(stack)-1]
		case CmdClip:
			cl := s.Clips[cmd.Start]
			if cl.MaskIndex < -1 || int(cl.MaskIndex) >= len(s.ClipMasks) {
				t.Fatalf("cmd %d invalid mask index %d (masks=%d)", i, cl.MaskIndex, len(s.ClipMasks))
			}
			depth := 0
			for idx := cl.MaskIndex; idx >= 0; {
				depth++
				if depth > MaxClipMaskDepth {
					t.Fatalf("cmd %d mask chain depth > %d", i, MaxClipMaskDepth)
				}
				p := s.ClipMasks[idx].Parent
				if p >= idx || p < -1 {
					t.Fatalf("mask %d has invalid parent %d", idx, p)
				}
				idx = p
			}
		}
	}
	if len(stack) != 0 {
		t.Fatalf("unended layers: %v", stack)
	}
}

func TestRoundedClipMaskChainDepthBoundary(t *testing.T) {
	// 1. Exact cap (MaxClipMaskDepth = 32): no automatic compositing layer.
	var s Scene
	s.Reset(400, 400, Color{})
	for i := range MaxClipMaskDepth {
		if i%2 == 0 {
			s.PushRoundedClip(Rect{float32(i), float32(i), 300 - float32(i), 300 - float32(i)}, UniformRadii(8))
		} else {
			s.PushInsetClip(Rect{float32(i) + 1, float32(i) + 1, 298 - float32(i), 298 - float32(i)}, UniformRadii(8), [4]float32{1, 1, 1, 1})
		}
	}
	if s.ClipDepth() != MaxClipMaskDepth || s.LayerDepth() != 0 || len(s.Layers) != 0 || len(s.ClipMasks) != MaxClipMaskDepth {
		t.Fatalf("at cap=%d: clipDepth=%d layerDepth=%d layers=%d masks=%d",
			MaxClipMaskDepth, s.ClipDepth(), s.LayerDepth(), len(s.Layers), len(s.ClipMasks))
	}
	if s.ClipMasks[0].Parent != -1 || s.ClipMasks[MaxClipMaskDepth-1].Parent != MaxClipMaskDepth-2 {
		t.Fatalf("unexpected chain parents: [0]=%d [%d]=%d", s.ClipMasks[0].Parent, MaxClipMaskDepth-1, s.ClipMasks[MaxClipMaskDepth-1].Parent)
	}
	// Plain PushClip at cap=32 must not trigger an automatic layer.
	s.PushClip(Rect{20, 20, 100, 100})
	if s.LayerDepth() != 0 || len(s.Layers) != 0 || s.current().MaskIndex != MaxClipMaskDepth-1 {
		t.Fatalf("plain PushClip at cap triggered layer or lost mask: layerDepth=%d cur=%+v", s.LayerDepth(), s.current())
	}
	s.AddQuad(Quad{Bounds: Rect{20, 20, 50, 50}, Fill: Color{R: 1, A: 1}})
	s.PopClip()

	// 2. An empty cap+1 (33rd) rounded clip closes its segment layer, which
	// stays with empty bounds (drawn as nothing) so marks inside stay valid;
	// rewinding past it removes it.
	beforeEmpty := s.Mark()
	s.PushRoundedClip(Rect{40, 40, 80, 80}, UniformRadii(6))
	if s.LayerDepth() != 1 || s.ClipDepth() != MaxClipMaskDepth+1 {
		t.Fatalf("at empty cap+1: layerDepth=%d clipDepth=%d", s.LayerDepth(), s.ClipDepth())
	}
	s.PopClip()
	if s.LayerDepth() != 0 || len(s.Layers) != 1 || !s.Layers[0].segment || !s.Layers[0].Bounds.Empty() ||
		len(s.ClipMasks) != MaxClipMaskDepth+1 || s.current().MaskIndex != MaxClipMaskDepth-1 {
		t.Fatalf("after empty cap+1 pop: layerDepth=%d layers=%+v masks=%d cur=%+v",
			s.LayerDepth(), s.Layers, len(s.ClipMasks), s.current())
	}
	assertBalancedLayers(t, &s)
	s.Rewind(beforeEmpty)
	if s.LayerDepth() != 0 || len(s.Layers) != 0 || len(s.ClipMasks) != MaxClipMaskDepth || s.current().MaskIndex != MaxClipMaskDepth-1 {
		t.Fatalf("after Rewind past the empty segment: layerDepth=%d layers=%d masks=%d cur=%+v",
			s.LayerDepth(), len(s.Layers), len(s.ClipMasks), s.current())
	}

	// 3. cap+1 through 2*cap+1 (65th): splits into two automatic layers and pops cleanly in reverse order.
	for i := MaxClipMaskDepth; i < 2*MaxClipMaskDepth+1; i++ {
		if i == 2*MaxClipMaskDepth {
			s.PushInsetClip(Rect{60, 60, 60, 60}, UniformRadii(6), [4]float32{2, 2, 2, 2})
		} else {
			s.PushRoundedClip(Rect{50, 50, 100, 100}, UniformRadii(5))
		}
		if i == MaxClipMaskDepth && s.LayerDepth() != 1 {
			t.Fatalf("at depth %d: layerDepth=%d, want 1", i+1, s.LayerDepth())
		}
		if i == 2*MaxClipMaskDepth-1 && s.LayerDepth() != 1 {
			t.Fatalf("at depth %d: layerDepth=%d, want 1", i+1, s.LayerDepth())
		}
		if i == 2*MaxClipMaskDepth && s.LayerDepth() != 2 {
			t.Fatalf("at depth %d: layerDepth=%d, want 2", i+1, s.LayerDepth())
		}
	}
	if s.ClipDepth() != 2*MaxClipMaskDepth+1 || len(s.ClipMasks) != 2*MaxClipMaskDepth+1 {
		t.Fatalf("at 2*cap+1: clipDepth=%d masks=%d", s.ClipDepth(), len(s.ClipMasks))
	}
	if s.ClipMasks[MaxClipMaskDepth].Parent != -1 || s.ClipMasks[2*MaxClipMaskDepth].Parent != -1 {
		t.Fatalf("overflow roots must reset Parent to -1: [%d]=%d [%d]=%d",
			MaxClipMaskDepth, s.ClipMasks[MaxClipMaskDepth].Parent,
			2*MaxClipMaskDepth, s.ClipMasks[2*MaxClipMaskDepth].Parent)
	}
	// Mixing a plain PushClip inside the 2nd auto layer must NOT prematurely pop the layer on its PopClip.
	s.PushClip(Rect{62, 62, 30, 30})
	s.AddQuad(Quad{Bounds: Rect{62, 62, 20, 20}, Fill: Color{G: 1, A: 1}})
	s.PopClip()
	if s.LayerDepth() != 2 {
		t.Fatalf("plain PushClip pop inside auto layer dropped layerDepth to %d", s.LayerDepth())
	}
	for i := 2*MaxClipMaskDepth + 1; i > 0; i-- {
		s.PopClip()
		switch i - 1 {
		case 2 * MaxClipMaskDepth:
			if s.LayerDepth() != 1 || s.current().MaskIndex != 2*MaxClipMaskDepth-1 {
				t.Fatalf("after popping 65th clip: layerDepth=%d cur=%+v", s.LayerDepth(), s.current())
			}
		case MaxClipMaskDepth:
			if s.LayerDepth() != 0 || s.current().MaskIndex != MaxClipMaskDepth-1 {
				t.Fatalf("after popping 33rd clip: layerDepth=%d cur=%+v", s.LayerDepth(), s.current())
			}
		}
	}
	if s.ClipDepth() != 0 || s.LayerDepth() != 0 || s.current().MaskIndex != -1 {
		t.Fatalf("after popping all: clipDepth=%d layerDepth=%d cur=%+v", s.ClipDepth(), s.LayerDepth(), s.current())
	}
	assertBalancedLayers(t, &s)

	// 4. Cross-frame Reset reuse must leave no stale layer/mask state and hit overflow cleanly again.
	s.Reset(300, 300, Color{})
	if len(s.ClipMasks) != 0 || s.LayerDepth() != 0 || s.ClipDepth() != 0 || s.current().MaskIndex != -1 {
		t.Fatalf("after Reset: masks=%d layers=%d clips=%d cur=%+v", len(s.ClipMasks), s.LayerDepth(), s.ClipDepth(), s.current())
	}
	for range MaxClipMaskDepth + 2 {
		s.PushRoundedClip(Rect{10, 10, 200, 200}, UniformRadii(10))
	}
	s.AddQuad(Quad{Bounds: Rect{20, 20, 50, 50}, Fill: Color{B: 1, A: 1}})
	for range MaxClipMaskDepth + 2 {
		s.PopClip()
	}
	if s.LayerDepth() != 0 || s.ClipDepth() != 0 || len(s.Layers) != 1 {
		t.Fatalf("reused frame mismatch: layerDepth=%d clipDepth=%d layers=%d", s.LayerDepth(), s.ClipDepth(), len(s.Layers))
	}
	assertBalancedLayers(t, &s)
}

func TestDeepClipUnpairedPopLayer(t *testing.T) {
	// 1. Explicit PushLayer followed by 33+ rounded clips and an early unpaired PopLayer
	// must cascade-pop all top automatic overflow layers together with the explicit layer.
	var s Scene
	s.Reset(300, 300, Color{})
	s.PushRoundedClip(Rect{0, 0, 300, 300}, UniformRadii(12))
	s.PushLayer(Layer{Bounds: Rect{10, 10, 280, 280}, Opacity: 0.75, Scale: 1})
	for i := range 2*MaxClipMaskDepth + 1 {
		s.PushRoundedClip(Rect{10, 10, 200 - float32(i), 200 - float32(i)}, UniformRadii(4))
	}
	s.PushClip(Rect{20, 20, 100, 100})
	s.AddQuad(Quad{Bounds: Rect{20, 20, 40, 40}, Fill: Color{R: 1, A: 1}})
	if s.LayerDepth() != 3 {
		t.Fatalf("expected 1 explicit + 2 auto layers, got %d", s.LayerDepth())
	}
	// Early unpaired PopLayer without popping internal clips first:
	s.PopLayer()
	if s.LayerDepth() != 0 || s.ClipDepth() != 1 || s.current().MaskIndex != 0 {
		t.Fatalf("after unpaired PopLayer: layerDepth=%d clipDepth=%d cur=%+v", s.LayerDepth(), s.ClipDepth(), s.current())
	}
	s.PopClip()
	assertBalancedLayers(t, &s)

	// 2. Outer 33rd clip (auto1) -> explicit PushLayer -> inner 33rd clip (auto2) -> early PopLayer
	// must only unwind auto2 + explicit layer, preserving outer auto1 until outer PopClip.
	s.Reset(300, 300, Color{})
	for range MaxClipMaskDepth + 1 {
		s.PushRoundedClip(Rect{0, 0, 280, 280}, UniformRadii(6))
	}
	if s.LayerDepth() != 1 {
		t.Fatalf("outer auto1 depth = %d, want 1", s.LayerDepth())
	}
	// Spurious PopLayer when no explicit layer exists must be a no-op so outer auto1 stays intact.
	s.PopLayer()
	if s.LayerDepth() != 1 || s.ClipDepth() != MaxClipMaskDepth+1 {
		t.Fatalf("spurious PopLayer corrupted outer auto1: layerDepth=%d clipDepth=%d", s.LayerDepth(), s.ClipDepth())
	}
	s.PushLayer(Layer{Bounds: Rect{10, 10, 200, 200}, Opacity: 0.5, Scale: 1})
	for range MaxClipMaskDepth + 1 {
		s.PushRoundedClip(Rect{10, 10, 180, 180}, UniformRadii(4))
	}
	s.AddQuad(Quad{Bounds: Rect{20, 20, 30, 30}, Fill: Color{G: 1, A: 1}})
	if s.LayerDepth() != 3 {
		t.Fatalf("expected auto1 + explicit + auto2 = 3, got %d", s.LayerDepth())
	}
	s.PopLayer()
	if s.LayerDepth() != 1 || s.ClipDepth() != MaxClipMaskDepth+1 {
		t.Fatalf("after inner unpaired PopLayer: layerDepth=%d clipDepth=%d", s.LayerDepth(), s.ClipDepth())
	}
	for range MaxClipMaskDepth + 1 {
		s.PopClip()
	}
	if s.LayerDepth() != 0 || s.ClipDepth() != 0 {
		t.Fatalf("after popping outer clips: layerDepth=%d clipDepth=%d", s.LayerDepth(), s.ClipDepth())
	}
	assertBalancedLayers(t, &s)

	// 3. Unpaired PopLayer when inner auto layer drew nothing rewinds cleanly.
	s.Reset(200, 200, Color{})
	s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
	for range MaxClipMaskDepth + 1 {
		s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(4))
	}
	s.PopLayer()
	if s.LayerDepth() != 0 || s.ClipDepth() != 0 || len(s.Layers) != 0 || len(s.ClipMasks) != 0 {
		t.Fatalf("empty unpaired PopLayer left state: layers=%d masks=%d", len(s.Layers), len(s.ClipMasks))
	}
	assertBalancedLayers(t, &s)
}

func TestCopyFromClipMaskChainAndTailSelection(t *testing.T) {
	// 1. CopyFrom remaps and translates Parent chain onto dst's active clip mask,
	// without copying masks inside skipped empty layers or post-`to` rewrites.
	var src Scene
	src.Reset(300, 300, Color{})
	src.PushRoundedClip(Rect{0, 0, 300, 300}, UniformRadii(20)) // src mask 0 (ancestor before mark)
	from := src.Pos()
	src.PushRoundedClip(Rect{10, 10, 100, 100}, [4]float32{12, 0, 8, 4})                     // src mask 1
	src.PushInsetClip(Rect{14, 14, 92, 92}, [4]float32{12, 0, 8, 4}, [4]float32{4, 4, 4, 4}) // src mask 2
	src.AddQuad(Quad{Bounds: Rect{0, 0, 120, 120}, Fill: Color{R: 1, A: 1}})
	// An empty layer (rewound by PopLayer? No, this one draws inside bounds outside dst clip) vs truly empty layer:
	src.PushLayer(Layer{Bounds: Rect{220, 220, 20, 20}, Opacity: 0.5, Scale: 1})
	src.PushRoundedClip(Rect{220, 220, 20, 20}, UniformRadii(4)) // src mask 3 (empty bounds -> skipped)
	src.AddQuad(Quad{Bounds: Rect{220, 220, 10, 10}, Fill: Color{G: 1, A: 1}})
	src.PopClip()
	src.PopLayer()
	src.PopClip()
	src.PopClip()
	to := src.Pos()
	// Tail clip rewrite after `to` must NOT leak into CopyFrom(from, to).
	src.PushRoundedClip(Rect{99, 99, 50, 50}, UniformRadii(9))
	src.PopClip()

	var dst Scene
	dst.Reset(400, 400, Color{})
	dst.PushRoundedClip(Rect{5, 5, 220, 220}, UniformRadii(16)) // dst mask 0
	dst.CopyFrom(&src, from, to, 20, 30, 1)
	// Active inherited ancestor chain (src[0] -> src[1] -> src[2]) is faithfully mapped onto dst[0];
	// skipped empty layer mask src[3], unconsumed trailing PopClip, and post-to mask are omitted.
	if len(dst.ClipMasks) != 4 {
		t.Fatalf("dst ClipMasks len = %d, want 4 (dst[0] + inherited src[0]->src[1]->src[2]); masks=%+v",
			len(dst.ClipMasks), dst.ClipMasks)
	}
	if dst.ClipMasks[1].Parent != 0 || dst.ClipMasks[1].Rect != (Rect{20, 30, 300, 300}) {
		t.Fatalf("copied ancestor mask[1] = %+v", dst.ClipMasks[1])
	}
	if dst.ClipMasks[2].Parent != 1 || dst.ClipMasks[2].Rect != (Rect{30, 40, 100, 100}) {
		t.Fatalf("copied mask[2] = %+v", dst.ClipMasks[2])
	}
	if dst.ClipMasks[3].Parent != 2 || dst.ClipMasks[3].Rect != (Rect{30, 40, 100, 100}) || dst.ClipMasks[3].Insets != ([4]float32{4, 4, 4, 4}) {
		t.Fatalf("copied mask[3] = %+v", dst.ClipMasks[3])
	}
	if dst.current().MaskIndex != 0 || dst.current().Rect != (Rect{5, 5, 220, 220}) {
		t.Fatalf("dst current clip after CopyFrom = %+v", dst.current())
	}
	dst.PopClip()
	assertBalancedLayers(t, &dst)

	// 2. Deep copy: src holds 35 nested masks (32 plus a 3-mask segment), dst
	// already has 20. The 32-mask src chain cannot extend dst's 20, so the
	// copy continues in a segment layer bounded by dst's clip whose composite
	// applies dst's chain; src's own segment is copied as a segment.
	var srcDeep Scene
	srcDeep.Reset(200, 200, Color{})
	fromDeep := srcDeep.Pos()
	for i := range 35 {
		srcDeep.PushRoundedClip(Rect{float32(i), float32(i), 100, 100}, UniformRadii(6))
	}
	srcDeep.AddQuad(Quad{Bounds: Rect{40, 40, 40, 40}, Fill: Color{B: 1, A: 1}})
	for range 35 {
		srcDeep.PopClip()
	}
	toDeep := srcDeep.Pos()
	if len(srcDeep.Layers) != 1 || !srcDeep.Layers[0].segment {
		t.Fatalf("src layers = %+v, want one segment", srcDeep.Layers)
	}

	dst.Reset(300, 300, Color{})
	for i := range 20 {
		dst.PushRoundedClip(Rect{float32(i), float32(i), 260, 260}, UniformRadii(8))
	}
	dst.CopyFrom(&srcDeep, fromDeep, toDeep, 10, 10, 0.5)
	if len(dst.Layers) != 2 || dst.LayerDepth() != 0 || dst.ClipDepth() != 20 || dst.current().MaskIndex != 19 {
		t.Fatalf("deep CopyFrom state: layers=%d layerDepth=%d clipDepth=%d cur=%+v",
			len(dst.Layers), dst.LayerDepth(), dst.ClipDepth(), dst.current())
	}
	for i, l := range dst.Layers {
		if !l.segment || l.Opacity != 1 {
			t.Fatalf("dst layer %d = %+v, want an opaque segment", i, l)
		}
	}
	if want := (Rect{19, 19, 241, 241}); dst.Layers[0].Bounds != want {
		t.Fatalf("wrapping segment bounds = %+v, want dst clip %+v", dst.Layers[0].Bounds, want)
	}
	if len(dst.ClipMasks) != 55 || dst.ClipMasks[20].Parent != -1 || dst.ClipMasks[51].Parent != 50 || dst.ClipMasks[52].Parent != -1 {
		t.Fatalf("deep CopyFrom masks len=%d [20].Parent=%d [51].Parent=%d [52].Parent=%d",
			len(dst.ClipMasks), dst.ClipMasks[20].Parent, dst.ClipMasks[51].Parent, dst.ClipMasks[52].Parent)
	}
	// Alpha passes through both segments to the copied quad.
	if len(dst.Quads) != 1 || dst.Quads[0].Fill.A != 0.5 {
		t.Fatalf("copied quads = %+v, want alpha 0.5", dst.Quads)
	}
	for range 20 {
		dst.PopClip()
	}
	assertBalancedLayers(t, &dst)
}

func TestCopyFromEdgeCasesAndMarkedClips(t *testing.T) {
	// A. Same-value overwrite right after `from` (overwriting trailing CmdClip without an intervening draw)
	// must NOT be mistaken for a clip selected before `from`.
	var src Scene
	src.Reset(300, 300, Color{})
	src.PushClip(Rect{10, 10, 80, 80}) // identical Rect value to what follows `from`!
	from := src.Pos()
	src.PushClip(Rect{10, 10, 80, 80}) // the trailing CmdClip the mark ends on takes a new entry
	src.AddQuad(Quad{Bounds: Rect{0, 0, 100, 100}, Fill: Color{R: 1, A: 1}})
	src.PopClip()
	to := src.Pos()

	var dst Scene
	dst.Reset(300, 300, Color{})
	dst.PushClip(Rect{0, 0, 300, 300})
	dst.CopyFrom(&src, from, to, 100, 50, 1)
	foundTranslatedClip := false
	for _, cl := range dst.Clips {
		if cl.Rect == (Rect{110, 60, 80, 80}) {
			foundTranslatedClip = true
			break
		}
	}
	if !foundTranslatedClip {
		t.Fatalf("same-value clip overwrite after from was wrongly skipped; dst.Clips=%+v", dst.Clips)
	}

	// B. Empty range followed immediately by a trailing clip rewrite after `to` leaves dst clip intact.
	src.Reset(300, 300, Color{})
	src.PushRoundedClip(Rect{0, 0, 200, 200}, UniformRadii(10))
	emptyFrom := src.Pos()
	emptyTo := src.Pos()
	src.PushClip(Rect{40, 40, 20, 20}) // rewrites CmdClip after emptyTo
	dst.Reset(300, 300, Color{})
	dst.PushRoundedClip(Rect{20, 20, 150, 150}, UniformRadii(8))
	dst.CopyFrom(&src, emptyFrom, emptyTo, 10, 10, 1)
	if len(dst.Quads) != 0 || dst.current().MaskIndex != 0 || dst.current().Rect != (Rect{20, 20, 150, 150}) {
		t.Fatalf("empty range + post-to rewrite mutated dst: quads=%d cur=%+v", len(dst.Quads), dst.current())
	}

	// C. Non-empty range where trailing clip at `to` is rewritten afterwards (different clip after `to`, plus Rewind and Clone).
	src.Reset(300, 300, Color{})
	src.PushClip(Rect{0, 0, 300, 300})
	fromC := src.Pos()
	src.PushClip(Rect{10, 10, 50, 50})
	src.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{G: 1, A: 1}})
	src.PopClip()
	toC := src.Pos()
	beforeRewrite := src.Mark()
	src.PushRoundedClip(Rect{5, 5, 10, 10}, UniformRadii(3)) // overwrites CmdClip at toC-1 in place

	cloned := src.Clone()
	cloned.Rewind(beforeRewrite)
	if len(cloned.ClipMasks) != 0 {
		t.Fatalf("Rewind after post-mark PushRoundedClip kept %d ClipMasks", len(cloned.ClipMasks))
	}
	lastCmd := cloned.Cmds[len(cloned.Cmds)-1]
	if lastCmd.Kind != CmdClip || cloned.Clips[lastCmd.Start].MaskIndex != -1 || cloned.Clips[lastCmd.Start].Rect != (Rect{0, 0, 300, 300}) {
		t.Fatalf("Rewind failed to restore trailing clip snapshot: lastCmd=%+v clip=%+v", lastCmd, cloned.Clips[lastCmd.Start])
	}
	if len(cloned.Clips) != beforeRewrite.pos.clips || lastCmd.Start != beforeRewrite.pos.clips-1 {
		t.Fatalf("Rewind left %d clips (want %d) and points the trailing command at %d", len(cloned.Clips), beforeRewrite.pos.clips, lastCmd.Start)
	}

	// Also verify empty PushLayer -> PopLayer rewind preserves the trailing clip and cmds.
	layerMark := cloned.Mark()
	cloned.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
	cloned.PopLayer()
	if len(cloned.Clips) != layerMark.pos.clips || len(cloned.Cmds) != layerMark.pos.cmds {
		t.Fatalf("empty PushLayer/PopLayer did not restore clips/cmds: clips=%d/%d cmds=%d/%d",
			len(cloned.Clips), layerMark.pos.clips, len(cloned.Cmds), layerMark.pos.cmds)
	}

	dst.Reset(300, 300, Color{})
	dst.CopyFrom(&src, fromC, toC, 0, 0, 1)
	if len(dst.ClipMasks) != 0 {
		t.Fatalf("CopyFrom leaked post-to ClipMask into dst: %+v", dst.ClipMasks)
	}
	for _, cl := range dst.Clips {
		if cl.Rect == (Rect{5, 5, 10, 10}) {
			t.Fatalf("CopyFrom leaked post-to clip {5,5,10,10}: %+v", dst.Clips)
		}
	}

	// D. CopyFrom when src has an active ancestor and dst already has an outer rounded clip chain;
	// also test reversed mark (to < from) and cross-explicit-layer copy (starting inside layer & containing empty+nonempty layers).
	src.Reset(400, 400, Color{})
	src.PushRoundedClip(Rect{0, 0, 400, 400}, UniformRadii(20)) // mask 0
	src.PushLayer(Layer{Bounds: Rect{10, 10, 300, 300}, Opacity: 0.5, Scale: 1})
	src.PushRoundedClip(Rect{20, 20, 200, 200}, UniformRadii(10)) // mask 1
	midLayerFrom := src.Pos()
	src.AddQuad(Quad{Bounds: Rect{25, 25, 30, 30}, Fill: Color{R: 1, A: 1}})
	src.PopClip()
	src.PopLayer()
	// Empty explicit layer inside copied span (rewound by PopLayer) + non-empty explicit layer:
	src.PushLayer(Layer{Bounds: Rect{100, 100, 50, 50}, Opacity: 0.4, Scale: 1})
	src.PopLayer()
	src.PushLayer(Layer{Bounds: Rect{150, 150, 80, 80}, Opacity: 0.8, Scale: 1})
	src.PushRoundedClip(Rect{155, 155, 70, 70}, UniformRadii(6))
	src.AddQuad(Quad{Bounds: Rect{160, 160, 20, 20}, Fill: Color{B: 1, A: 1}})
	src.PopClip()
	src.PopLayer()
	midLayerTo := src.Pos()
	src.PopClip()

	dst.Reset(500, 500, Color{})
	dst.PushRoundedClip(Rect{5, 5, 480, 480}, UniformRadii(12)) // dst mask 0
	// Reversed mark must be a no-op:
	dst.CopyFrom(&src, midLayerTo, midLayerFrom, 0, 0, 1)
	if len(dst.Quads) != 0 {
		t.Fatalf("CopyFrom with to < from emitted %d quads", len(dst.Quads))
	}
	dst.CopyFrom(&src, midLayerFrom, midLayerTo, 10, 20, 0.5)
	if len(dst.Layers) != 1 || dst.LayerDepth() != 0 {
		t.Fatalf("cross-layer CopyFrom layers=%d depth=%d", len(dst.Layers), dst.LayerDepth())
	}
	if len(dst.ClipMasks) != 3 || dst.ClipMasks[1].Parent != 0 || dst.ClipMasks[2].Parent != -1 {
		t.Fatalf("cross-layer ClipMasks = %+v, want [dst0, outerSrc0(Parent=0), layerMask(Parent=-1)]", dst.ClipMasks)
	}
	dst.PopClip()
	assertBalancedLayers(t, &dst)

	// E. Self-copy via CopyTranslated both inside the clip stack and after popping
	// preserves the active ancestor mask chain faithfully.
	var self Scene
	self.Reset(400, 400, Color{})
	self.PushRoundedClip(Rect{10, 10, 200, 200}, UniformRadii(10)) // mask 0
	fSelf := self.Pos()
	self.PushRoundedClip(Rect{20, 20, 100, 100}, UniformRadii(6)) // mask 1
	self.AddQuad(Quad{Bounds: Rect{25, 25, 40, 40}, Fill: Color{R: 1, A: 1}})
	self.PopClip()
	tSelf := self.Pos()
	self.CopyTranslated(fSelf, tSelf, 50, 50, 0.5) // while mask 0 is still active
	if len(self.ClipMasks) != 4 || self.ClipMasks[2].Parent != 0 || self.ClipMasks[3].Parent != 2 {
		t.Fatalf("self-copy inside stack: ClipMasks=%+v", self.ClipMasks)
	}
	self.PopClip()
	self.CopyTranslated(fSelf, tSelf, 120, 10, 0.5) // after popping mask 0
	if len(self.ClipMasks) != 6 || self.ClipMasks[4].Parent != -1 || self.ClipMasks[5].Parent != 4 {
		t.Fatalf("self-copy outside stack: ClipMasks=%+v", self.ClipMasks)
	}
	assertBalancedLayers(t, &self)
}

func TestRewindRestoresActiveClipMaskStack(t *testing.T) {
	// P1-1: PushRoundedClip(A) -> Mark -> PopClip -> PushRoundedClip(B) -> Rewind
	// at equal clip depth must restore clipStack back to A (not leave dangling B index).
	var s Scene
	s.Reset(300, 300, Color{})
	s.PushRoundedClip(Rect{0, 0, 200, 200}, UniformRadii(12)) // mask 0 (A)
	m := s.Mark()
	s.PopClip()
	s.PushRoundedClip(Rect{10, 10, 120, 120}, UniformRadii(8)) // mask 1 (B)
	s.Rewind(m)

	if s.ClipDepth() != 1 || len(s.ClipMasks) != 1 || s.current().MaskIndex != 0 {
		t.Fatalf("after same-depth Rewind: depth=%d masks=%d cur=%+v",
			s.ClipDepth(), len(s.ClipMasks), s.current())
	}
	// Continuing with new rounded clips reuses index 1 cleanly with Parent=0 (never Parent==self).
	s.PushRoundedClip(Rect{20, 20, 100, 100}, UniformRadii(6)) // mask 1 (C)
	if len(s.ClipMasks) != 2 || s.ClipMasks[1].Parent != 0 || s.current().MaskIndex != 1 {
		t.Fatalf("after subsequent PushRoundedClip: masks=%+v cur=%+v", s.ClipMasks, s.current())
	}
	s.AddQuad(Quad{Bounds: Rect{20, 20, 60, 60}, Fill: Color{R: 1, A: 1}})
	s.PopClip()
	s.PopClip()
	assertBalancedLayers(t, &s)

	// Multi-level unwind + plain PushClip + nested empty layer followed by deeper Rewind.
	s.Reset(300, 300, Color{})
	s.PushRoundedClip(Rect{0, 0, 250, 250}, UniformRadii(16))  // mask 0
	s.PushRoundedClip(Rect{10, 10, 200, 200}, UniformRadii(8)) // mask 1
	m2 := s.Mark()
	s.PopClip()
	s.PopClip()
	s.PushRoundedClip(Rect{30, 30, 80, 80}, UniformRadii(4)) // mask 2
	s.PushLayer(Layer{Bounds: Rect{40, 40, 20, 20}, Opacity: 0.5, Scale: 1})
	s.PushRoundedClip(Rect{40, 40, 20, 20}, UniformRadii(2)) // mask 3
	s.Rewind(m2)
	if s.ClipDepth() != 2 || s.LayerDepth() != 0 || len(s.ClipMasks) != 2 || s.current().MaskIndex != 1 {
		t.Fatalf("after multi-level Rewind: clipDepth=%d layerDepth=%d masks=%d cur=%+v",
			s.ClipDepth(), s.LayerDepth(), len(s.ClipMasks), s.current())
	}
	s.PushRoundedClip(Rect{20, 20, 150, 150}, UniformRadii(6))
	s.AddQuad(Quad{Bounds: Rect{25, 25, 40, 40}, Fill: Color{G: 1, A: 1}})
	s.PopClip()
	s.PopClip()
	s.PopClip()
	assertBalancedLayers(t, &s)
}

func TestCopyFromAncestorReselectionAndInherit(t *testing.T) {
	// P1-2: src pushes Outer -> A -> B, takes `from`, pops B to re-select A,
	// draws Q1 directly under A, then pushes plain PushClip inheriting A and draws Q2.
	// CopyFrom into both an unrounded dst and a rounded dst must preserve translated Outer -> A.
	var src Scene
	src.Reset(300, 300, Color{})
	src.PushRoundedClip(Rect{0, 0, 260, 260}, UniformRadii(24))   // mask 0: Outer
	src.PushRoundedClip(Rect{10, 10, 200, 200}, UniformRadii(18)) // mask 1: A
	src.PushRoundedClip(Rect{20, 20, 100, 100}, UniformRadii(8))  // mask 2: B
	from := src.Pos()
	src.PopClip()                                                            // re-selects A (mask 1)
	src.AddQuad(Quad{Bounds: Rect{10, 10, 80, 80}, Fill: Color{R: 1, A: 1}}) // Q1 under A
	src.PushClip(Rect{15, 15, 70, 70})                                       // plain PushClip inheriting A
	src.AddQuad(Quad{Bounds: Rect{15, 15, 70, 70}, Fill: Color{G: 1, A: 1}}) // Q2 under plain∩A
	src.PopClip()
	to := src.Pos()
	src.PopClip()
	src.PopClip()

	// Case 1: unrounded dst (base.MaskIndex == -1) must reconstruct translated Outer -> A once and reuse for Q1 & Q2.
	var dst Scene
	dst.Reset(400, 400, Color{})
	dst.CopyFrom(&src, from, to, 50, 60, 1)
	if len(dst.ClipMasks) != 2 {
		t.Fatalf("expected 2 remapped ancestor masks (Outer, A) reused across Q1&Q2, got %d (%+v)", len(dst.ClipMasks), dst.ClipMasks)
	}
	if dst.ClipMasks[0].Parent != -1 || dst.ClipMasks[0].Rect != (Rect{50, 60, 260, 260}) || dst.ClipMasks[0].Radii != UniformRadii(24) {
		t.Fatalf("remapped Outer = %+v", dst.ClipMasks[0])
	}
	if dst.ClipMasks[1].Parent != 0 || dst.ClipMasks[1].Rect != (Rect{60, 70, 200, 200}) || dst.ClipMasks[1].Radii != UniformRadii(18) {
		t.Fatalf("remapped A = %+v", dst.ClipMasks[1])
	}
	// Verify both Quad draws reference MaskIndex 1 (not -1!).
	quadClips := make([]int32, 0, 2)
	var curMask int32 = -1
	for _, c := range dst.Cmds {
		switch c.Kind {
		case CmdClip:
			curMask = dst.Clips[c.Start].MaskIndex
		case CmdQuads:
			quadClips = append(quadClips, curMask)
		}
	}
	if len(quadClips) != 2 || quadClips[0] != 1 || quadClips[1] != 1 {
		t.Fatalf("quad clip masks = %v, want [1 1]", quadClips)
	}
	assertBalancedLayers(t, &dst)

	// Case 2: rounded dst chains translated Outer -> A onto dst's own outer mask, while
	// draws strictly BEFORE any in-range CmdClip still inherit dst's own mask only.
	var srcPre Scene
	srcPre.Reset(300, 300, Color{})
	srcPre.PushRoundedClip(Rect{0, 0, 260, 260}, UniformRadii(24))   // mask 0
	srcPre.PushRoundedClip(Rect{10, 10, 200, 200}, UniformRadii(18)) // mask 1
	from2 := srcPre.Pos()
	srcPre.AddQuad(Quad{Bounds: Rect{20, 20, 40, 40}, Fill: Color{B: 1, A: 1}}) // BEFORE any CmdClip in [from2, to2]
	srcPre.PopClip()                                                            // selects mask 0
	srcPre.AddQuad(Quad{Bounds: Rect{10, 10, 50, 50}, Fill: Color{R: 1, A: 1}}) // AFTER in-range re-selection of mask 0
	to2 := srcPre.Pos()
	srcPre.PopClip()

	dst.Reset(400, 400, Color{})
	dst.PushRoundedClip(Rect{2, 2, 390, 390}, UniformRadii(10)) // dst mask 0
	dst.CopyFrom(&srcPre, from2, to2, 20, 30, 1)
	if len(dst.ClipMasks) != 2 || dst.ClipMasks[1].Parent != 0 {
		t.Fatalf("Case 2 ClipMasks = %+v, want [dst0, copiedSrc0(Parent=0)]", dst.ClipMasks)
	}
	var qMasks []int32
	curMask = -1
	for _, c := range dst.Cmds {
		switch c.Kind {
		case CmdClip:
			curMask = dst.Clips[c.Start].MaskIndex
		case CmdQuads:
			qMasks = append(qMasks, curMask)
		}
	}
	if len(qMasks) != 2 || qMasks[0] != 0 || qMasks[1] != 1 {
		t.Fatalf("Case 2 pre/post CmdClip masks = %v, want [0 1]", qMasks)
	}
	dst.PopClip()
	assertBalancedLayers(t, &dst)
}

func TestRewindRestoresClosedLayerAndBounds(t *testing.T) {
	// P1-1: PushLayer(A) -> Mark -> AddQuad -> PopLayer -> Rewind -> PopLayer must restore
	// A onto layerStack AND restore A's pre-PopLayer Bounds so subsequent draws/PopLayer stay valid.
	var s Scene
	s.Reset(200, 200, Color{})
	s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 1, Scale: 1})
	m := s.Mark()
	s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
	s.PopLayer()
	if s.LayerDepth() != 0 {
		t.Fatalf("after first PopLayer: layerDepth = %d, want 0", s.LayerDepth())
	}

	s.Rewind(m)
	if s.LayerDepth() != 1 || len(s.Layers) != 1 {
		t.Fatalf("after Rewind: layerDepth=%d len(Layers)=%d, want (1, 1)", s.LayerDepth(), len(s.Layers))
	}
	if s.Layers[0].Bounds != (Rect{0, 0, 200, 200}) {
		t.Fatalf("after Rewind: Layers[0].Bounds = %+v, want restored {0 0 200 200}", s.Layers[0].Bounds)
	}

	// Drawing outside the previously shrunk Bounds must now expand Layers[0].Bounds cleanly.
	s.AddQuad(Quad{Bounds: Rect{80, 90, 40, 30}, Fill: Color{G: 1, A: 1}})
	s.PopLayer()
	assertBalancedLayers(t, &s)
	// drawnExtent grows by 1px margin around {80, 90, 40, 30} -> {79, 89, 42, 32}.
	want := Rect{79, 89, 42, 32}
	if s.Layers[0].Bounds != want {
		t.Fatalf("after post-Rewind PopLayer: Bounds = %+v, want %+v", s.Layers[0].Bounds, want)
	}

	// Deeper Rewind before PushLayer/PopLayer pair must unwind without out-of-bounds panic.
	m0 := s.Mark()
	s.PushLayer(Layer{Bounds: Rect{0, 0, 100, 100}, Opacity: 0.5, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{5, 5, 10, 10}, Fill: Color{B: 1, A: 1}})
	s.AddQuad(Quad{Bounds: Rect{8, 8, 10, 10}, Fill: Color{R: 1, A: 1}})
	s.PopLayer()
	s.Rewind(m0)
	if s.LayerDepth() != 0 || len(s.Layers) != 1 || len(s.Quads) != 1 {
		t.Fatalf("after deeper Rewind: depth=%d layers=%d quads=%d", s.LayerDepth(), len(s.Layers), len(s.Quads))
	}
	assertBalancedLayers(t, &s)
}

func TestCopyFromSiblingExitLinearTimeAndAllocs(t *testing.T) {
	const count = 1000
	buildBatch := func(withRoundedClips bool) (Scene, [][2]Pos) {
		var src Scene
		src.Reset(2000, 2000, Color{})
		marks := make([][2]Pos, count)
		for i := range count {
			marks[i][0] = src.Pos()
			r := Rect{X: float32(i % 50 * 20), Y: float32(i / 50 * 20), W: 16, H: 16}
			if withRoundedClips {
				src.PushRoundedClip(r, UniformRadii(4))
			} else {
				src.PushClip(r)
			}
			src.AddQuad(Quad{Bounds: r, Fill: Color{R: 1, A: 1}})
			src.PopClip()
			marks[i][1] = src.Pos()
		}
		return src, marks
	}

	srcUnclipped, marksUnclipped := buildBatch(false)
	var dst Scene
	dst.Reset(2000, 2000, Color{})
	// Warm once so destination display-list capacity reaches steady state.
	for i := range count {
		dst.CopyFrom(&srcUnclipped, marksUnclipped[i][0], marksUnclipped[i][1], 10, 10, 0.5)
	}
	allocsUnclipped := testing.AllocsPerRun(5, func() {
		dst.Reset(2000, 2000, Color{})
		for i := range count {
			dst.CopyFrom(&srcUnclipped, marksUnclipped[i][0], marksUnclipped[i][1], 10, 10, 0.5)
		}
	})
	if allocsUnclipped != 0 {
		t.Fatalf("1000 unrounded CopyFrom allocations = %v, want 0", allocsUnclipped)
	}

	srcClipped, marksClipped := buildBatch(true)
	var coldDst Scene
	allocsCold := testing.AllocsPerRun(1, func() {
		coldDst = Scene{
			Quads:     make([]Quad, 0, count),
			Clips:     make([]Clip, 0, count*2),
			ClipMasks: make([]ClipMask, 0, count),
			Cmds:      make([]Cmd, 0, count*2),
		}
		coldDst.Reset(2000, 2000, Color{})
		for i := range count {
			coldDst.CopyFrom(&srcClipped, marksClipped[i][0], marksClipped[i][1], 10, 10, 0.5)
		}
	})
	if len(coldDst.ClipMasks) != count || len(coldDst.Quads) != count {
		t.Fatalf("copied %d masks and %d quads, want %d each", len(coldDst.ClipMasks), len(coldDst.Quads), count)
	}
	// On cold copyMaskMap, exponential growth is logarithmic (~10 allocs across 1000 calls, never Theta(N^2)).
	if allocsCold > 20 {
		t.Fatalf("1000 rounded CopyFrom cold allocations = %v, expected <= 20 (amortized O(1))", allocsCold)
	}
	dst.Reset(2000, 2000, Color{})
	for i := range count {
		dst.CopyFrom(&srcClipped, marksClipped[i][0], marksClipped[i][1], 10, 10, 0.5)
	}
	allocsWarm := testing.AllocsPerRun(5, func() {
		dst.Reset(2000, 2000, Color{})
		for i := range count {
			dst.CopyFrom(&srcClipped, marksClipped[i][0], marksClipped[i][1], 10, 10, 0.5)
		}
	})
	if allocsWarm != 0 {
		t.Fatalf("1000 rounded CopyFrom steady-state allocations = %v, want 0", allocsWarm)
	}
}

func BenchmarkCopyFrom1000ClippedSiblings(b *testing.B) {
	const count = 1000
	var src, dst Scene
	src.Reset(2000, 2000, Color{})
	marks := make([][2]Pos, count)
	for i := range count {
		marks[i][0] = src.Pos()
		r := Rect{X: float32(i % 50 * 20), Y: float32(i / 50 * 20), W: 16, H: 16}
		src.PushRoundedClip(r, UniformRadii(4))
		src.AddQuad(Quad{Bounds: r, Fill: Color{R: 1, A: 1}})
		src.PopClip()
		marks[i][1] = src.Pos()
	}
	// Warm display list once.
	dst.Reset(2000, 2000, Color{})
	for i := range count {
		dst.CopyFrom(&src, marks[i][0], marks[i][1], 10, 10, 0.5)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		dst.Reset(2000, 2000, Color{})
		for i := range count {
			dst.CopyFrom(&src, marks[i][0], marks[i][1], 10, 10, 0.5)
		}
	}
}

func TestRewindMergedCmdEndClampInLayer(t *testing.T) {
	// P1-1: AddPrim -> Mark -> AddPrim -> PopLayer -> Rewind(m) extends the
	// command before Mark in place via extendRange; Rewind must clamp last.End
	// back to the rewound primitive slice length across every merged primitive kind.
	red := Color{R: 1, A: 1}
	green := Color{G: 1, A: 1}
	blue := Color{B: 1, A: 1}

	type primCase struct {
		name string
		kind CmdKind
		emit func(s *Scene, step int)
	}
	cases := []primCase{
		{
			name: "quads",
			kind: CmdQuads,
			emit: func(s *Scene, step int) {
				c := [3]Color{red, green, blue}[step]
				s.AddQuad(Quad{Bounds: Rect{X: float32(10 + step*20), Y: 10, W: 12, H: 12}, Fill: c})
			},
		},
		{
			name: "glyphs",
			kind: CmdGlyphs,
			emit: func(s *Scene, step int) {
				c := [3]Color{red, green, blue}[step]
				s.AddGlyph(Glyph{X: float32(10 + step*20), Y: 20, Color: c})
			},
		},
		{
			name: "shadows",
			kind: CmdShadows,
			emit: func(s *Scene, step int) {
				c := [3]Color{red, green, blue}[step]
				s.AddShadow(Shadow{Bounds: Rect{X: float32(10 + step*20), Y: 10, W: 12, H: 12}, Color: c, Blur: 4})
			},
		},
		{
			name: "images",
			kind: CmdImages,
			emit: func(s *Scene, step int) {
				src := image.NewRGBA(image.Rect(0, 0, 2, 2))
				s.AddImage(Image{Src: src, Key: uint64(step + 1), Bounds: Rect{X: float32(10 + step*20), Y: 10, W: 12, H: 12}, Opacity: 1})
			},
		},
		{
			name: "masks",
			kind: CmdMasks,
			emit: func(s *Scene, step int) {
				c := [3]Color{red, green, blue}[step]
				src := image.NewAlpha(image.Rect(0, 0, 4, 4))
				s.AddMask(Mask{Src: src, Key: uint64(step + 1), X: float32(10 + step*20), Y: 20, Color: c})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var s Scene
			s.Reset(200, 200, Color{})
			s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 1, Scale: 1})
			tc.emit(&s, 0)
			m := s.Mark()
			tc.emit(&s, 1)
			s.PopLayer()
			s.Rewind(m)

			var merged *Cmd
			for i := len(s.Cmds) - 1; i >= 0; i-- {
				if s.Cmds[i].Kind == tc.kind {
					merged = &s.Cmds[i]
					break
				}
			}
			if merged == nil {
				t.Fatalf("missing command kind %v after Rewind", tc.kind)
			}
			if merged.Start != 0 || merged.End != 1 {
				t.Fatalf("after Rewind: cmd %+v, want [0, 1) (unclamped End regression)", *merged)
			}

			tc.emit(&s, 2)
			s.PopLayer()
			assertBalancedLayers(t, &s)

			var totalSpan int
			for _, cmd := range s.Cmds {
				if cmd.Kind == tc.kind {
					totalSpan += cmd.End - cmd.Start
				}
			}
			if totalSpan != 2 {
				t.Fatalf("after post-Rewind emit+PopLayer: cmd span = %d, want 2 (%+v)", totalSpan, s.Cmds)
			}
			if tc.kind == CmdQuads && (len(s.Quads) != 2 || s.Quads[0].Fill != red || s.Quads[1].Fill != blue) {
				t.Fatalf("unexpected quads after Rewind+PopLayer: %+v", s.Quads)
			}
		})
	}
}

func TestCopyFromCommandStackBoundary16And17(t *testing.T) {
	// P2-5: CopyFrom uses a 16-entry stack buffer for [max(0, from.cmds-1), to.cmds)
	// and falls back to heap slices starting at 17 commands. Exercise exact boundary
	// counts 16 and 17 under active nested rounded clips.
	for _, wantNCmds := range []int{16, 17} {
		name := "stack_16"
		if wantNCmds == 17 {
			name = "heap_17"
		}
		t.Run(name, func(t *testing.T) {
			var src Scene
			src.Reset(400, 400, Color{})
			src.PushRoundedClip(Rect{X: 0, Y: 0, W: 400, H: 400}, UniformRadii(12))
			// Emit one command before Mark so first = max(0, from.cmds-1) includes that
			// preceding command plus (wantNCmds - 1) commands between from and to.
			src.AddQuad(Quad{Bounds: Rect{X: 0, Y: 0, W: 8, H: 8}, Fill: Color{A: 1}})
			from := src.Pos()
			if wantNCmds == 17 {
				// Distinct CmdKind adds 1 command before the layer + clip/quad sequence.
				src.AddShadow(Shadow{Bounds: Rect{X: 4, Y: 4, W: 8, H: 8}, Blur: 2, Color: Color{A: 1}})
			}
			// Explicit layer with 4 nested rounded clips plus a post-layer rounded clip
			// yields exactly 15 commands inside [from, to) -> 16 total with [from.cmds-1].
			src.PushLayer(Layer{Bounds: Rect{X: 0, Y: 0, W: 400, H: 400}, Opacity: 0.9, Scale: 1})
			for i := range 4 {
				r := Rect{X: float32(10 + i*10), Y: 10, W: 20, H: 20}
				src.PushRoundedClip(r, UniformRadii(4))
				src.AddQuad(Quad{Bounds: r, Fill: Color{R: float32(i+1) / 10, A: 1}})
				src.PopClip()
			}
			src.PopLayer()
			rTail := Rect{X: 90, Y: 10, W: 20, H: 20}
			src.PushRoundedClip(rTail, UniformRadii(4))
			src.AddQuad(Quad{Bounds: rTail, Fill: Color{B: 1, A: 1}})
			src.PopClip()
			src.AddQuad(Quad{Bounds: Rect{X: 60, Y: 10, W: 20, H: 20}, Fill: Color{G: 1, A: 1}})
			to := src.Pos()
			if gotNCmds := to.cmds - max(0, from.cmds-1); gotNCmds != wantNCmds {
				t.Fatalf("constructed nCmds = %d, want %d (from=%d to=%d)", gotNCmds, wantNCmds, from.cmds, to.cmds)
			}
			src.PopClip()

			var dst Scene
			dst.Reset(400, 400, Color{})
			dst.PushRoundedClip(Rect{X: 0, Y: 0, W: 400, H: 400}, UniformRadii(20))
			dst.CopyFrom(&src, from, to, 12, 8, 1)
			dst.PopClip()

			assertBalancedLayers(t, &dst)
			if len(dst.Layers) != 1 {
				t.Fatalf("dst.Layers = %d, want 1", len(dst.Layers))
			}
			if len(dst.Quads) != 6 {
				t.Fatalf("dst.Quads = %d, want 6", len(dst.Quads))
			}
			wantShadows := 0
			if wantNCmds == 17 {
				wantShadows = 1
			}
			if len(dst.Shadows) != wantShadows {
				t.Fatalf("dst.Shadows = %d, want %d", len(dst.Shadows), wantShadows)
			}
			// Outer dst mask (1) + 4 layer-local inner masks + 1 inherited src ancestor + 1 post-layer inner mask.
			if len(dst.ClipMasks) != 7 {
				t.Fatalf("dst.ClipMasks = %d, want 7", len(dst.ClipMasks))
			}
			for i, m := range dst.ClipMasks {
				if m.Parent >= int32(i) || m.Parent < -1 {
					t.Fatalf("invalid ClipMasks[%d].Parent = %d", i, m.Parent)
				}
			}
			if dst.Quads[0].Bounds.X != 22 {
				t.Fatalf("translated X = %v, want 22", dst.Quads[0].Bounds.X)
			}
		})
	}
}

// pushNested pushes n rounded clips shrinking by one pixel per level.
func pushNested(s *Scene, n int, outer Rect) {
	for i := range n {
		d := float32(i) * 0.25
		s.PushRoundedClip(Rect{outer.X + d, outer.Y + d, outer.W - 2*d, outer.H - 2*d}, UniformRadii(6))
	}
}

func TestSegmentBoundsFollowClip(t *testing.T) {
	var s Scene
	s.Reset(256, 128, Color{})
	pushNested(&s, MaxClipMaskDepth, Rect{0, 0, 256, 128})
	s.PushRoundedClip(Rect{8, 8, 200, 100}, UniformRadii(4)) // cap+1
	// A glyph whose ink reaches far beyond two font sizes from its origin
	// still draws inside the segment: its bounds are the clip, not an
	// estimate of what the content draws.
	s.AddGlyph(Glyph{Key: GlyphKey{Size: 4}, X: 10, Y: 104, Color: Color{A: 1}})
	s.PopClip()
	if len(s.Layers) != 1 || !s.Layers[0].segment {
		t.Fatalf("layers = %+v, want one segment", s.Layers)
	}
	if want := (Rect{8, 8, 200, 100}); s.Layers[0].Bounds != want {
		t.Fatalf("segment bounds = %+v, want the clip %+v", s.Layers[0].Bounds, want)
	}
	// Inside a layer the segment stays within the layer's bounds.
	s.PushLayer(Layer{Bounds: Rect{0, 0, 100, 60}, Opacity: 1, Scale: 1})
	pushNested(&s, MaxClipMaskDepth+1, Rect{0, 0, 256, 128})
	s.AddQuad(Quad{Bounds: Rect{10, 10, 4, 4}, Fill: Color{A: 1}})
	for range MaxClipMaskDepth + 1 {
		s.PopClip()
	}
	s.PopLayer()
	if len(s.Layers) != 3 || !s.Layers[2].segment || s.Layers[2].Bounds != (Rect{8, 8, 92, 52}) {
		t.Fatalf("nested segment = %+v, want the clip within the layer {8 8 92 52}", s.Layers[2])
	}
	// The enclosing user layer still shrinks to what its content draws,
	// which includes the whole segment.
	if u := s.Layers[1]; u.segment || u.Bounds.Intersect(s.Layers[2].Bounds) != s.Layers[2].Bounds || u.Bounds.Intersect(Rect{0, 0, 100, 60}) != u.Bounds || u.Bounds == (Rect{0, 0, 100, 60}) {
		t.Fatalf("user layer = %+v", u)
	}
	for range MaxClipMaskDepth {
		s.PopClip()
	}
	assertBalancedLayers(t, &s)
}

func TestCopyFromWrapDepthBoundary(t *testing.T) {
	// dst depth + copied src depth == cap stays in one chain; cap+1 opens a
	// segment layer around the rest of the copy.
	for _, srcDepth := range []int{MaxClipMaskDepth - 20, MaxClipMaskDepth - 19} {
		var src Scene
		src.Reset(200, 200, Color{})
		from := src.Pos()
		pushNested(&src, srcDepth, Rect{0, 0, 200, 200})
		src.AddQuad(Quad{Bounds: Rect{20, 20, 40, 40}, Fill: Color{R: 1, A: 1}})
		for range srcDepth {
			src.PopClip()
		}
		to := src.Pos()

		var dst Scene
		dst.Reset(300, 300, Color{})
		pushNested(&dst, 20, Rect{0, 0, 300, 300})
		dst.CopyFrom(&src, from, to, 5, 5, 1)
		wantLayers := 0
		if 20+srcDepth > MaxClipMaskDepth {
			wantLayers = 1
		}
		if len(dst.Layers) != wantLayers || dst.LayerDepth() != 0 || dst.current().MaskIndex != 19 {
			t.Fatalf("src depth %d: layers=%d layerDepth=%d cur=%+v, want %d layers",
				srcDepth, len(dst.Layers), dst.LayerDepth(), dst.current(), wantLayers)
		}
		root := int32(19)
		if wantLayers == 1 {
			root = -1
		}
		if got := dst.ClipMasks[20].Parent; got != root {
			t.Fatalf("src depth %d: first copied mask parent = %d, want %d", srcDepth, got, root)
		}
		for range 20 {
			dst.PopClip()
		}
		assertBalancedLayers(t, &dst)
	}
}

func TestCopyFromSegmentAlphaPassThrough(t *testing.T) {
	// Drag previews multiply every primitive by alpha. A segment layer in the
	// copied range is not an opacity group, so its content still gets alpha
	// once, while a user layer inside it gets it on its opacity only.
	var s Scene
	s.Reset(200, 200, Color{})
	from := s.Pos()
	pushNested(&s, MaxClipMaskDepth+1, Rect{0, 0, 120, 120})
	s.AddQuad(Quad{Bounds: Rect{20, 20, 40, 40}, Fill: Color{R: 1, A: 1}})
	s.AddQuad(Quad{Bounds: Rect{30, 30, 40, 40}, Fill: Color{G: 1, A: 0.8}})
	s.PushLayer(Layer{Bounds: Rect{40, 40, 30, 30}, Opacity: 0.6, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{40, 40, 10, 10}, Fill: Color{B: 1, A: 1}})
	s.AddQuad(Quad{Bounds: Rect{42, 42, 10, 10}, Fill: Color{B: 1, A: 1}})
	s.PopLayer()
	for range MaxClipMaskDepth + 1 {
		s.PopClip()
	}
	to := s.Pos()
	quads, layers := len(s.Quads), len(s.Layers)
	s.CopyTranslated(from, to, 100, 50, 0.5)
	if len(s.Layers) != 2*layers || s.LayerDepth() != 0 {
		t.Fatalf("layers = %d (depth %d), want %d", len(s.Layers), s.LayerDepth(), 2*layers)
	}
	seg, user := s.Layers[layers], s.Layers[layers+1]
	if !seg.segment || seg.Opacity != 1 || seg.Bounds != (Rect{108, 58, 92, 104}) {
		t.Fatalf("copied segment = %+v", seg)
	}
	if user.segment || user.Opacity != 0.3 {
		t.Fatalf("copied user layer = %+v, want opacity 0.3", user)
	}
	got := s.Quads[quads:]
	if len(got) != 4 || got[0].Fill.A != 0.5 || got[1].Fill.A != 0.4 || got[2].Fill.A != 1 || got[3].Fill.A != 1 {
		t.Fatalf("copied quads = %+v, want alphas 0.5, 0.4, 1, 1", got)
	}
	assertBalancedLayers(t, &s)
}

func TestRewindAcrossSegment(t *testing.T) {
	var s Scene
	s.Reset(200, 200, Color{})
	pushNested(&s, MaxClipMaskDepth, Rect{0, 0, 200, 200})
	m := s.Mark()
	s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(5))
	s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
	s.PopClip()
	if len(s.Layers) != 1 || s.LayerDepth() != 0 {
		t.Fatalf("segment not closed by PopClip: layers=%d depth=%d", len(s.Layers), s.LayerDepth())
	}
	s.Rewind(m)
	if len(s.Layers) != 0 || s.LayerDepth() != 0 || s.ClipDepth() != MaxClipMaskDepth ||
		len(s.ClipMasks) != MaxClipMaskDepth || s.current().MaskIndex != MaxClipMaskDepth-1 {
		t.Fatalf("after Rewind: layers=%d layerDepth=%d clipDepth=%d masks=%d cur=%+v",
			len(s.Layers), s.LayerDepth(), s.ClipDepth(), len(s.ClipMasks), s.current())
	}
	// Rewinding to a mark inside the segment reopens it.
	s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(5))
	inside := s.Mark()
	s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
	s.PopClip()
	s.Rewind(inside)
	if s.LayerDepth() != 1 || s.ClipDepth() != MaxClipMaskDepth+1 || !s.layerStack[0].auto {
		t.Fatalf("after Rewind inside: layerDepth=%d clipDepth=%d", s.LayerDepth(), s.ClipDepth())
	}
	s.AddQuad(Quad{Bounds: Rect{12, 12, 20, 20}, Fill: Color{A: 1}})
	s.PopClip()
	if s.LayerDepth() != 0 || len(s.Layers) != 1 {
		t.Fatalf("segment not closed after Rewind: layerDepth=%d layers=%d", s.LayerDepth(), len(s.Layers))
	}
	for range MaxClipMaskDepth {
		s.PopClip()
	}
	assertBalancedLayers(t, &s)
}

// A copied clip chain that overflows the current one continues in a segment
// layer composited under the current chain, not under the clip the copy
// selected last.
func TestCopyFromWrapCompositesUnderCurrentChain(t *testing.T) {
	var src Scene
	src.Reset(200, 100, Color{})
	from := src.Pos()
	src.PushRoundedClip(Rect{0, 0, 40, 40}, UniformRadii(4))
	src.AddQuad(Quad{Bounds: Rect{0, 0, 40, 40}, Fill: Color{R: 1, A: 1}}) // A, left
	src.PopClip()
	pushNested(&src, MaxClipMaskDepth, Rect{100, 0, 40, 40})
	src.AddQuad(Quad{Bounds: Rect{100, 0, 40, 40}, Fill: Color{G: 1, A: 1}}) // B, right
	for range MaxClipMaskDepth {
		src.PopClip()
	}
	to := src.Pos()

	var dst Scene
	dst.Reset(200, 100, Color{})
	dst.PushRoundedClip(Rect{0, 0, 200, 100}, UniformRadii(8))
	dst.CopyFrom(&src, from, to, 0, 0, 1)
	dst.PopClip()
	assertBalancedLayers(t, &dst)
	sel := Clip{MaskIndex: -2}
	for _, c := range dst.Cmds {
		switch c.Kind {
		case CmdClip:
			sel = dst.Clips[c.Start]
		case CmdLayer:
			if sel.MaskIndex != 0 || sel.Rect != (Rect{0, 0, 200, 100}) {
				t.Fatalf("segment composited under %+v, want the current chain (mask 0, full rect)", sel)
			}
			return
		}
	}
	t.Fatal("no segment layer")
}

// A mark taken inside a segment layer that is then closed empty stays valid:
// Rewind reopens the segment, as it reopens the clip below the cap.
func TestRewindIntoClosedEmptySegment(t *testing.T) {
	var s Scene
	s.Reset(200, 200, Color{})
	pushNested(&s, MaxClipMaskDepth+1, Rect{0, 0, 200, 200})
	m := s.Mark()
	bounds := s.Layers[0].Bounds
	s.PopClip() // closes the empty segment
	if s.Layers[0].Bounds != (Rect{}) {
		t.Fatalf("closed empty segment bounds = %+v, want empty", s.Layers[0].Bounds)
	}
	s.Rewind(m)
	if s.LayerDepth() != 1 || s.ClipDepth() != MaxClipMaskDepth+1 {
		t.Fatalf("after Rewind: layerDepth=%d clipDepth=%d, want 1 and %d", s.LayerDepth(), s.ClipDepth(), MaxClipMaskDepth+1)
	}
	if s.Layers[0].Bounds != bounds || bounds == (Rect{}) {
		t.Fatalf("segment bounds after Rewind = %+v, want %+v", s.Layers[0].Bounds, bounds)
	}
	s.AddQuad(Quad{Bounds: Rect{20, 20, 40, 40}, Fill: Color{A: 1}})
	for range MaxClipMaskDepth + 1 {
		s.PopClip()
	}
	if s.LayerDepth() != 0 || s.ClipDepth() != 0 {
		t.Fatalf("after popping: layerDepth=%d clipDepth=%d", s.LayerDepth(), s.ClipDepth())
	}
	assertBalancedLayers(t, &s)
}

// Without marks nothing is logged for Rewind, and a clip command is
// rewritten in place; after a mark, the command the mark ends on keeps its
// entry and pops of what the mark saw are logged.
func TestMarkScopedLogging(t *testing.T) {
	var s Scene
	s.Reset(200, 200, Color{})
	for i := range 20 {
		s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
		s.PushRoundedClip(Rect{float32(i), 0, 100, 100}, UniformRadii(4))
		s.PushClip(Rect{0, 0, 50, 50})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
		s.PopClip()
		s.PopClip()
		s.PopLayer()
	}
	if len(s.clipUndo) != 0 || len(s.layerUndo) != 0 {
		t.Fatalf("logged %d clip and %d layer pops without a mark", len(s.clipUndo), len(s.layerUndo))
	}
	clips := len(s.Clips)
	s.PushClip(Rect{1, 1, 5, 5}) // rewrites the trailing clip command
	if len(s.Clips) != clips {
		t.Fatalf("unmarked clip selection added an entry: %d -> %d", clips, len(s.Clips))
	}
	m := s.Mark()
	s.PushClip(Rect{2, 2, 5, 5})
	if len(s.Clips) != clips+1 || s.Clips[m.pos.clips-1].Rect != (Rect{1, 1, 5, 5}) {
		t.Fatalf("selection after a mark rewrote the marked entry: %+v", s.Clips[clips-1:])
	}
	s.PushClip(Rect{3, 3, 5, 5}) // its own entry now: rewritten in place
	if len(s.Clips) != clips+1 {
		t.Fatalf("second selection after the mark added an entry")
	}
	s.PopClip() // above the mark: not logged
	s.PopClip()
	s.PopClip() // the entry the mark saw: logged
	s.PushClip(Rect{6, 6, 5, 5})
	s.PopClip() // in its slot, but pushed after the mark: not logged
	if len(s.clipUndo) != 1 {
		t.Fatalf("clipUndo = %+v, want the one pop below the mark", s.clipUndo)
	}
	s.Rewind(m)
	if s.ClipDepth() != 1 || s.current().Rect != (Rect{1, 1, 5, 5}) || len(s.Clips) != m.pos.clips {
		t.Fatalf("after Rewind: depth %d current %+v clips %d", s.ClipDepth(), s.current(), len(s.Clips))
	}
	// Rewind ends the mark: the scene is as if it had not been taken, so
	// that verification's mark-and-rewind leaves no trace.
	if s.mark != (markState{}) {
		t.Fatalf("mark state after Rewind = %+v, want none", s.mark)
	}
	s.PushClip(Rect{4, 4, 5, 5})
	if len(s.Clips) != m.pos.clips {
		t.Fatalf("selection after Rewind added an entry")
	}

	s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	m = s.Mark()
	s.PopLayer() // the layer the mark saw: logged
	s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	s.PopLayer() // pushed after the mark: not logged
	if len(s.layerUndo) != 1 {
		t.Fatalf("layerUndo has %d entries, want the one pop below the mark", len(s.layerUndo))
	}
	s.Rewind(m)
	if s.LayerDepth() != 1 || s.mark != (markState{}) {
		t.Fatalf("after Rewind: layer depth %d, mark state %+v", s.LayerDepth(), s.mark)
	}

	// A Pos keeps the clip entry it ends on for CopyFrom but logs nothing.
	s.Reset(200, 200, Color{})
	s.PushClip(Rect{1, 1, 5, 5})
	p := s.Pos()
	s.PushClip(Rect{2, 2, 5, 5})
	if len(s.Clips) != p.clips+1 || s.Clips[p.clips-1].Rect != (Rect{1, 1, 5, 5}) {
		t.Fatalf("selection after a Pos rewrote its entry: %+v", s.Clips)
	}
	s.PopClip()
	s.PopClip()
	if len(s.clipUndo) != 0 || s.mark.clipDepth != 0 {
		t.Fatalf("a Pos started a log: %d entries, mark state %+v", len(s.clipUndo), s.mark)
	}

	// Exit animations keep two positions per removed element every frame.
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(Pos{}) != 80 {
		t.Fatalf("Pos is %d bytes, want 80", unsafe.Sizeof(Pos{}))
	}
}

// TestRewindRandomOperations checks Rewind against snapshots taken at every
// mark, over random clip, layer and draw operations, including pops below
// the marks and rewinds to older marks.
func TestRewindRandomOperations(t *testing.T) {
	type snapshot struct {
		m      Mark
		clips  []Clip
		layers []openLayer
		bounds []Rect
		// The display list's commands, clip table and layers at the mark,
		// which includes the trailing clip command and the clip it selects.
		cmds       []Cmd
		clipTable  []Clip
		layerTable []Layer
	}
	// pos is a Pos and the clip entry it ends on, which must not change
	// while it is valid: until a Rewind to a mark taken before it.
	type pos struct {
		p     Pos
		clip  Clip
		marks int // marks taken before it
	}
	segmentSeeds := 0
	for seed := range 200 {
		rng := uint64(seed)*0x9e3779b97f4a7c15 + 1
		next := func(n int) int {
			rng ^= rng << 13
			rng ^= rng >> 7
			rng ^= rng << 17
			return int(rng % uint64(n))
		}
		var s Scene
		s.Reset(400, 400, Color{})
		var marks []snapshot
		var positions []pos
		segments := false
		take := func() {
			sn := snapshot{
				m: s.Mark(), clips: slices.Clone(s.clipStack), layers: slices.Clone(s.layerStack),
				cmds: slices.Clone(s.Cmds), clipTable: slices.Clone(s.Clips), layerTable: slices.Clone(s.Layers),
			}
			for _, o := range s.layerStack {
				sn.bounds = append(sn.bounds, s.Layers[o.mark.pos.layers].Bounds)
			}
			marks = append(marks, sn)
		}
		for step := range 300 {
			switch op := next(13); {
			case op < 2:
				x := float32(next(100))
				s.PushRoundedClip(Rect{x, x, 300 - x, 300 - x}, UniformRadii(float32(1+next(8))))
			case op < 3:
				s.PushClip(Rect{float32(next(50)), 0, 300, 300})
			case op < 5:
				// Balanced: not past the clip a user layer pushed. A
				// segment layer ends when its first clip is popped.
				floor := 0
				if n := len(s.layerStack); n > 0 {
					floor = s.layerStack[n-1].clips
					if !s.layerStack[n-1].auto {
						floor++
					}
				}
				if s.ClipDepth() > floor {
					s.PopClip()
				}
			case op < 6:
				s.PushLayer(Layer{Bounds: Rect{0, 0, 400, 400}, Opacity: 0.5, Scale: 1})
				// Never empty (every clip here contains [100,300)²): marks
				// taken inside an empty layer end with it.
				s.AddQuad(Quad{Bounds: Rect{150, 150, 20, 20}, Fill: Color{A: 1}})
			case op < 7:
				s.PopLayer()
			case op < 8:
				s.AddQuad(Quad{Bounds: Rect{float32(next(300)), float32(next(300)), 30, 30}, Fill: Color{A: 1}})
			case op < 10:
				take()
			case op < 11:
				if len(marks) == 0 {
					continue
				}
				i := next(len(marks))
				sn := marks[i]
				s.Rewind(sn.m)
				marks = marks[:i] // Rewind ends the mark and the later ones
				positions = slices.DeleteFunc(positions, func(p pos) bool { return p.marks > i })
				if !slices.Equal(s.clipStack, sn.clips) || !slices.Equal(s.layerStack, sn.layers) {
					t.Fatalf("seed %d step %d: Rewind to mark %d: clips %+v want %+v; layers %d want %d",
						seed, step, i, s.clipStack, sn.clips, len(s.layerStack), len(sn.layers))
				}
				for j, o := range s.layerStack {
					if got := s.Layers[o.mark.pos.layers].Bounds; got != sn.bounds[j] {
						t.Fatalf("seed %d step %d: layer %d bounds %+v, want %+v", seed, step, j, got, sn.bounds[j])
					}
				}
				if len(s.Cmds) != len(sn.cmds) || len(s.Clips) != len(sn.clipTable) {
					t.Fatalf("seed %d step %d: Rewind to mark %d: %d commands, %d clips; want %d, %d",
						seed, step, i, len(s.Cmds), len(s.Clips), len(sn.cmds), len(sn.clipTable))
				}
				if n := len(s.Cmds); n > 0 && s.Cmds[n-1].Kind == CmdClip && s.Clips[s.Cmds[n-1].Start] != sn.clipTable[sn.cmds[n-1].Start] {
					t.Fatalf("seed %d step %d: Rewind to mark %d: trailing clip %+v, want %+v",
						seed, step, i, s.Clips[s.Cmds[n-1].Start], sn.clipTable[sn.cmds[n-1].Start])
				}
				if !slices.Equal(s.Cmds, sn.cmds) || !slices.Equal(s.Clips, sn.clipTable) || !slices.Equal(s.Layers, sn.layerTable) {
					t.Fatalf("seed %d step %d: Rewind to mark %d: display list differs from the mark", seed, step, i)
				}
			case op < 12:
				p := pos{p: s.Pos(), marks: len(marks)}
				if p.p.clips > 0 {
					p.clip = s.Clips[p.p.clips-1]
				}
				positions = append(positions, p)
			default:
				// Deep enough that the chain continues in segment layers,
				// with a mark somewhere among the pushes.
				at := next(MaxClipMaskDepth + 8)
				for k := range MaxClipMaskDepth + 1 + next(8) {
					if k == at {
						take()
					}
					x := float32(next(100))
					s.PushRoundedClip(Rect{x, x, 300 - x, 300 - x}, UniformRadii(float32(1+next(8))))
				}
				for _, o := range s.layerStack {
					segments = segments || s.Layers[o.mark.pos.layers].segment
				}
			}
			for j, p := range positions {
				if p.p.clips > 0 && s.Clips[p.p.clips-1] != p.clip {
					t.Fatalf("seed %d step %d: the clip entry Pos %d ends on became %+v, was %+v", seed, step, j, s.Clips[p.p.clips-1], p.clip)
				}
			}
		}
		if segments {
			segmentSeeds++
		}
		// PopLayer ends user layers; segment layers end with their clip.
		for n := s.LayerDepth(); n > 0; n = s.LayerDepth() {
			if s.layerStack[n-1].auto {
				s.PopClip()
			} else {
				s.PopLayer()
			}
		}
		for s.ClipDepth() > 0 {
			s.PopClip()
		}
		assertBalancedLayers(t, &s)
	}
	if segmentSeeds < 100 {
		t.Fatalf("%d of 200 seeds opened segment layers, want most", segmentSeeds)
	}
}

// Removing an empty layer ends the marks taken inside it, as Rewind would,
// and keeps the marks taken before it.
func TestEmptyLayerEndsInnerMarks(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	s.PushLayer(Layer{Bounds: Rect{0, 0, 100, 100}, Opacity: 0.5, Scale: 1})
	s.Mark()
	s.PopLayer()
	if s.mark != (markState{}) {
		t.Fatalf("mark state after removing the layer = %+v, want none", s.mark)
	}

	s.PushClip(Rect{10, 10, 50, 50})
	outer := s.Mark()
	want := s.mark
	s.PushLayer(Layer{Bounds: Rect{0, 0, 100, 100}, Opacity: 0.5, Scale: 1})
	s.PushClip(Rect{20, 20, 10, 10})
	s.Mark()
	s.PopClip()
	s.PopLayer()
	if s.mark != want {
		t.Fatalf("mark state after removing the layer = %+v, want %+v", s.mark, want)
	}
	s.PopClip()
	s.Rewind(outer)
	if s.ClipDepth() != 1 || s.current().Rect != (Rect{10, 10, 50, 50}) || s.LayerDepth() != 0 {
		t.Fatalf("Rewind to the outer mark: clip depth %d current %+v layers %d", s.ClipDepth(), s.current(), s.LayerDepth())
	}
}

func TestPopLayerZeroOffscreenElision(t *testing.T) {
	t.Run("N=1 single quad fill and uniform border elides", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{
			Bounds:      Rect{10, 10, 80, 40},
			Fill:        Color{R: 1, A: 0.8},
			BorderColor: Color{B: 1, A: 1},
			BorderWidth: 2,
		})
		s.PopLayer()
		if len(s.Layers) != 0 {
			t.Fatalf("layers = %d, want 0 (elided)", len(s.Layers))
		}
		if q := s.Quads[0]; q.Fill.A != 0.4 || q.BorderColor.A != 0.5 {
			t.Fatalf("quad alphas fill=%v border=%v, want 0.4 and 0.5", q.Fill.A, q.BorderColor.A)
		}
		assertBalancedLayers(t, &s)
	})

	t.Run("CmdGlyphs falls back to offscreen layer", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddGlyphs([]Glyph{
			{Key: GlyphKey{Glyph: 1, Size: 12}, X: 10, Y: 20, Color: Color{A: 1}},
			{Key: GlyphKey{Glyph: 2, Size: 12}, X: 18, Y: 20, Color: Color{A: 0.8}},
			{Key: GlyphKey{Glyph: 3, Size: 12}, X: 26, Y: 20, Color: Color{A: 0.6}},
		})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Layers[0].Opacity != 0.5 {
			t.Fatalf("layers = %+v, want 1 offscreen layer with opacity 0.5", s.Layers)
		}
		if s.Glyphs[0].Color.A != 1 || s.Glyphs[1].Color.A != 0.8 || s.Glyphs[2].Color.A != 0.6 {
			t.Fatalf("glyph alphas modified = %v, %v, %v", s.Glyphs[0].Color.A, s.Glyphs[1].Color.A, s.Glyphs[2].Color.A)
		}
	})

	t.Run("N=1 single image elides", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))
		s.PushLayer(Layer{Opacity: 0.25, Scale: 1})
		s.AddImage(Image{Bounds: Rect{0, 0, 20, 20}, Src: img, Key: 1, Opacity: 0.8})
		s.PopLayer()
		if len(s.Layers) != 0 {
			t.Fatalf("layers = %d, want 0", len(s.Layers))
		}
		if s.Images[0].Opacity != 0.2 {
			t.Fatalf("image opacity = %v, want 0.2", s.Images[0].Opacity)
		}
	})

	t.Run("N=8 disjoint cap elides", func(t *testing.T) {
		var s Scene
		s.Reset(400, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		for i := range maxElidePrimitives {
			s.AddQuad(Quad{Bounds: Rect{float32(i * 30), 10, 20, 20}, Fill: Color{R: 1, A: 1}})
		}
		s.PopLayer()
		if len(s.Layers) != 0 {
			t.Fatalf("N=%d layers = %d, want 0", maxElidePrimitives, len(s.Layers))
		}
		for i, q := range s.Quads {
			if q.Fill.A != 0.5 {
				t.Fatalf("quad %d alpha = %v, want 0.5", i, q.Fill.A)
			}
		}
	})

	t.Run("N=9 cap+1 falls back to layer", func(t *testing.T) {
		var s Scene
		s.Reset(400, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		for i := range maxElidePrimitives + 1 {
			s.AddQuad(Quad{Bounds: Rect{float32(i * 30), 10, 20, 20}, Fill: Color{R: 1, A: 1}})
		}
		s.PopLayer()
		if len(s.Layers) != 1 || s.Layers[0].Opacity != 0.5 {
			t.Fatalf("N=%d layers = %+v, want 1 layer", maxElidePrimitives+1, s.Layers)
		}
		for i, q := range s.Quads {
			if q.Fill.A != 1 {
				t.Fatalf("quad %d alpha = %v, want 1", i, q.Fill.A)
			}
		}
	})

	t.Run("N=2 overlapping quads fall back", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 30, 30}, Fill: Color{R: 1, A: 1}})
		s.AddQuad(Quad{Bounds: Rect{30, 30, 30, 30}, Fill: Color{G: 1, A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("layers = %d, want 1", len(s.Layers))
		}
		if s.Quads[0].Fill.A != 1 || s.Quads[1].Fill.A != 1 {
			t.Fatalf("overlapping quads alphas modified: %+v", s.Quads)
		}
	})

	t.Run("mixed quad and glyph fall back without mutating quad", func(t *testing.T) {
		var s Scene
		s.Reset(800, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.AddGlyph(Glyph{Key: GlyphKey{Glyph: 1, Size: 10}, X: 100, Y: 50, Color: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 || s.Glyphs[0].Color.A != 1 {
			t.Fatalf("quad+glyph fallback: layers=%d quadA=%v glyphA=%v", len(s.Layers), s.Quads[0].Fill.A, s.Glyphs[0].Color.A)
		}
	})

	t.Run("nonuniform border quad falls back", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddBorderQuad(Quad{Bounds: Rect{10, 10, 40, 40}, Fill: Color{R: 1, A: 1}, BorderColor: Color{B: 1, A: 1}}, [4]float32{1, 2, 3, 4})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 {
			t.Fatalf("nonuniform border elided unexpectedly: layers=%d alpha=%v", len(s.Layers), s.Quads[0].Fill.A)
		}
	})

	t.Run("Redact quad falls back", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 40, 40}, Fill: Color{A: 0}, Redact: true})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("Redact quad layer elided: layers=%d", len(s.Layers))
		}
	})

	t.Run("transformed rotation scale fall back", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		lt := NewLayerTransform(rotateY4(0.3), false)
		s.PushTransformedLayer(Layer{Bounds: Rect{0, 0, 100, 100}, Opacity: 0.5, Scale: 1}, lt)
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("PushTransformedLayer elided: layers=%d", len(s.Layers))
		}

		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1, Rotation: 0.25})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("rotated layer elided: layers=%d", len(s.Layers))
		}

		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 0.8})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("scaled layer elided: layers=%d", len(s.Layers))
		}
	})

	t.Run("outer PushRoundedClip preserved with default and tighter bounds", func(t *testing.T) {
		// Case 1: layer inherits outer rect -> both layer and clip stripped, outer rounded mask stays active.
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(12))
		outerClip := s.current()
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 100, 100}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()
		s.PopClip()
		if len(s.Layers) != 0 {
			t.Fatalf("default bounds under PushRoundedClip: layers=%d, want 0", len(s.Layers))
		}
		if s.Quads[0].Fill.A != 0.5 {
			t.Fatalf("quad alpha = %v, want 0.5", s.Quads[0].Fill.A)
		}
		if got := s.Cmds[1]; got.Kind != CmdQuads {
			t.Fatalf("cmd after outer clip = %+v, want direct CmdQuads", got)
		}
		if len(s.Clips) != 2 || s.Clips[0] != outerClip {
			t.Fatalf("clips = %+v, want outer clip[0] == %+v", s.Clips, outerClip)
		}

		// Case 2: tighter explicit l.Bounds -> tightened rect + outer MaskIndex preserved, then outer clip restored.
		s.Reset(200, 200, Color{})
		s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(12))
		outerMask := s.current().MaskIndex
		s.PushLayer(Layer{Bounds: Rect{20, 20, 60, 60}, Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 100, 100}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()
		if got := s.current(); got.MaskIndex != outerMask || got.Rect != (Rect{10, 10, 100, 100}) {
			t.Fatalf("current clip after PopLayer = %+v, want outer %+v", got, outerClip)
		}
		s.PopClip()
		if len(s.Layers) != 0 || s.Quads[0].Fill.A != 0.5 {
			t.Fatalf("tighter bounds: layers=%d alpha=%v", len(s.Layers), s.Quads[0].Fill.A)
		}
		var drawClipIdx = -1
		for i, c := range s.Cmds {
			if c.Kind == CmdQuads {
				drawClipIdx = s.Cmds[i-1].Start
				break
			}
		}
		if drawClipIdx < 0 || s.Clips[drawClipIdx] != (Clip{Rect: Rect{20, 20, 60, 60}, MaskIndex: outerMask}) {
			t.Fatalf("draw clip = %+v, want tightened bounds with outer MaskIndex %d", s.Clips[drawClipIdx], outerMask)
		}
	})

	t.Run("Pos and Mark inside open layer prevent elision", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		from := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{10, 10, 30, 30}, Fill: Color{R: 1, A: 1}})
		to := s.Pos()
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 {
			t.Fatalf("Pos inside layer allowed elision: layers=%d alpha=%v", len(s.Layers), s.Quads[0].Fill.A)
		}
		s.CopyTranslated(from, to, 50, 0, 0.9)
		if got := s.Quads[1].Fill.A; got != 0.9 {
			t.Fatalf("copied drag ghost quad alpha = %v, want 0.9", got)
		}
	})

	t.Run("cross-frame Reset reuse cleans posCount", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{A: 1}})
		_ = s.Pos()
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("frame 1 layers = %d, want 1", len(s.Layers))
		}

		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 0 || s.posCount != 0 || s.Quads[0].Fill.A != 0.5 {
			t.Fatalf("frame 2 after Reset: layers=%d posCount=%d alpha=%v", len(s.Layers), s.posCount, s.Quads[0].Fill.A)
		}
	})

	t.Run("images overlap cap+1 shadow mask and empty bounds fall back", func(t *testing.T) {
		var s Scene
		s.Reset(400, 200, Color{})
		img := image.NewRGBA(image.Rect(0, 0, 2, 2))
		// 9 disjoint images -> cap+1 slow path.
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		for i := range maxElidePrimitives + 1 {
			s.AddImage(Image{Bounds: Rect{float32(i * 30), 10, 20, 20}, Src: img, Key: uint64(i + 1), Opacity: 1})
		}
		s.PopLayer()
		if len(s.Layers) != 1 || s.Images[0].Opacity != 1 {
			t.Fatalf("9 images: layers=%d opacity=%v", len(s.Layers), s.Images[0].Opacity)
		}

		// 2 overlapping images -> slow path.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddImage(Image{Bounds: Rect{10, 10, 30, 30}, Src: img, Key: 1, Opacity: 1})
		s.AddImage(Image{Bounds: Rect{25, 25, 30, 30}, Src: img, Key: 2, Opacity: 1})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Images[0].Opacity != 1 {
			t.Fatalf("overlapping images: layers=%d opacity=%v", len(s.Layers), s.Images[0].Opacity)
		}

		// Shadow inside opacity layer -> slow path.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddShadow(Shadow{Bounds: Rect{20, 20, 40, 40}, Blur: 4, Color: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Shadows[0].Color.A != 1 {
			t.Fatalf("shadow layer: layers=%d alpha=%v", len(s.Layers), s.Shadows[0].Color.A)
		}

		// Rewind drops glyphs added after the mark so the remaining quad elides cleanly.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{A: 1}})
		m := s.Mark()
		s.AddGlyph(Glyph{Key: GlyphKey{Glyph: 2, Size: 10}, X: 100, Y: 20, Color: Color{A: 1}})
		s.Rewind(m)
		if s.posCount != 0 {
			t.Fatalf("after Rewind: posCount=%d, want 0", s.posCount)
		}
		s.PopLayer()
		if len(s.Layers) != 0 || s.Quads[0].Fill.A != 0.5 {
			t.Fatalf("PopLayer after Rewind: layers=%d alpha=%v, want 0 and 0.5", len(s.Layers), s.Quads[0].Fill.A)
		}

		// Leaving an active Mark inside an open layer prevents elision.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
		_ = s.Mark()
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 {
			t.Fatalf("active Mark inside open layer allowed elision: layers=%d alpha=%v", len(s.Layers), s.Quads[0].Fill.A)
		}

		// Cold GlyphBufferN emits one CmdGlyphs batch and keeps offscreen layer.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		gs := s.GlyphBufferN(5)
		for i := range 5 {
			gs = append(gs, Glyph{Key: GlyphKey{Glyph: uint32(i + 1), Size: 10}, X: float32(10 + i*8), Y: 20, Color: Color{A: 1}})
		}
		s.AddGlyphs(gs)
		s.PopLayer()
		if len(s.Layers) != 1 || len(s.Glyphs) != 5 || s.Glyphs[4].Color.A != 1 {
			t.Fatalf("GlyphBufferN cold run: layers=%d glyphs=%d alpha=%v", len(s.Layers), len(s.Glyphs), s.Glyphs[4].Color.A)
		}
	})

	t.Run("disjoint masks elide up to cap and overlap or cap+1 fall back", func(t *testing.T) {
		tile := image.NewAlpha(image.Rect(0, 0, 64, 64))

		// N=8 abutting masks under balanced PushClip/PopClip (Canvas pattern) elide cleanly.
		var s Scene
		s.Reset(600, 100, Color{})
		s.PushRoundedClip(Rect{0, 0, 600, 100}, UniformRadii(8))
		outerMask := s.current().MaskIndex
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.PushClip(Rect{0, 0, 600, 100})
		for i := range maxElidePrimitives {
			s.AddMask(Mask{X: float32(i * 64), Y: 0, Src: tile, Key: uint64(i + 1), Color: Color{R: 1, A: 1}})
		}
		s.PopClip()
		s.PopLayer()
		s.PopClip()
		if len(s.Layers) != 0 || len(s.Masks) != maxElidePrimitives {
			t.Fatalf("N=%d disjoint masks: layers=%d masks=%d", maxElidePrimitives, len(s.Layers), len(s.Masks))
		}
		for i, m := range s.Masks {
			if m.Color.A != 0.5 {
				t.Fatalf("mask %d alpha=%v, want 0.5", i, m.Color.A)
			}
		}
		if len(s.Clips) != 2 || s.Clips[0].MaskIndex != outerMask {
			t.Fatalf("expected outer MaskIndex %d preserved with stripped inner clips, clips=%+v", outerMask, s.Clips)
		}

		// N=9 masks -> cap+1 falls back to offscreen layer.
		s.Reset(700, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		for i := range maxElidePrimitives + 1 {
			s.AddMask(Mask{X: float32(i * 64), Y: 0, Src: tile, Key: uint64(i + 1), Color: Color{R: 1, A: 1}})
		}
		s.PopLayer()
		if len(s.Layers) != 1 || s.Masks[0].Color.A != 1 {
			t.Fatalf("N=%d masks: layers=%d alpha=%v, want 1 and 1", maxElidePrimitives+1, len(s.Layers), s.Masks[0].Color.A)
		}

		// Subpixel rounding causing 1px overlap ([1,65) vs [64,128)) falls back to offscreen layer.
		s.Reset(200, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddMask(Mask{X: 0.6, Y: 0, Src: tile, Key: 1, Color: Color{R: 1, A: 1}})
		s.AddMask(Mask{X: 64.4, Y: 0, Src: tile, Key: 2, Color: Color{G: 1, A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Masks[0].Color.A != 1 {
			t.Fatalf("subpixel overlapping masks: layers=%d alpha=%v", len(s.Layers), s.Masks[0].Color.A)
		}
	})

	t.Run("inner rectangular clips preserve outer mask while inner rounded or unclosed clips fall back", func(t *testing.T) {
		// Intermediate rect PushClip/PopClip inside layer keeps outer MaskIndex and restores outer clip.
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushRoundedClip(Rect{0, 0, 200, 200}, UniformRadii(10))
		outer := s.current()
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.PushClip(Rect{50, 50, 40, 40})
		s.AddQuad(Quad{Bounds: Rect{50, 50, 40, 40}, Fill: Color{G: 1, A: 1}})
		s.PopClip()
		s.AddQuad(Quad{Bounds: Rect{120, 10, 20, 20}, Fill: Color{B: 1, A: 1}})
		s.PopLayer()
		if s.current() != outer {
			t.Fatalf("current clip = %+v, want outer %+v", s.current(), outer)
		}
		s.PopClip()
		if len(s.Layers) != 0 {
			t.Fatalf("intermediate rect clips: layers=%d, want 0", len(s.Layers))
		}
		for i, q := range s.Quads {
			if q.Fill.A != 0.5 {
				t.Fatalf("quad %d alpha=%v, want 0.5", i, q.Fill.A)
			}
		}
		for i, c := range s.Clips {
			if i < len(s.Clips)-1 && c.MaskIndex != outer.MaskIndex {
				t.Fatalf("clip %d MaskIndex=%d, want %d", i, c.MaskIndex, outer.MaskIndex)
			}
		}

		// Inner PushRoundedClip allocates a ClipMask -> must fall back to layer.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.PushRoundedClip(Rect{10, 10, 80, 80}, UniformRadii(8))
		s.AddQuad(Quad{Bounds: Rect{10, 10, 80, 80}, Fill: Color{R: 1, A: 1}})
		s.PopClip()
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 {
			t.Fatalf("inner PushRoundedClip: layers=%d alpha=%v, want 1 and 1", len(s.Layers), s.Quads[0].Fill.A)
		}

		// Unclosed PushClip inside layer relies on PopLayer clip rewind -> falls back to layer.
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.PushClip(Rect{10, 10, 80, 80})
		s.AddQuad(Quad{Bounds: Rect{10, 10, 80, 80}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 {
			t.Fatalf("unclosed PushClip: layers=%d alpha=%v, want 1 and 1", len(s.Layers), s.Quads[0].Fill.A)
		}
	})

	t.Run("pixelFootprint guards fractional seam, image opacity bounds, and nil mask Src", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))

		// Integer abutting quads & images still elide.
		var s Scene
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.AddQuad(Quad{Bounds: Rect{10, 0, 10, 10}, Fill: Color{G: 1, A: 1}})
		s.AddImage(Image{Bounds: Rect{0, 20, 10, 10}, Src: img, Key: 1, Opacity: 1})
		s.AddImage(Image{Bounds: Rect{10, 20, 10, 10}, Src: img, Key: 2, Opacity: 1})
		s.PopLayer()
		if len(s.Layers) != 0 || s.Quads[0].Fill.A != 0.5 || s.Images[0].Opacity != 0.5 {
			t.Fatalf("integer abutting quads/images: layers=%d quadA=%v imgA=%v", len(s.Layers), s.Quads[0].Fill.A, s.Images[0].Opacity)
		}

		// Fractional abutting quads sharing pixel x=10 fall back to layer.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 10.5, 10}, Fill: Color{R: 1, A: 1}})
		s.AddQuad(Quad{Bounds: Rect{10.5, 0, 9.5, 10}, Fill: Color{G: 1, A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Quads[0].Fill.A != 1 || s.Quads[1].Fill.A != 1 {
			t.Fatalf("fractional abutting quads: layers=%d fills=%+v", len(s.Layers), s.Quads)
		}

		// Fractional abutting images sharing pixel x=10 fall back to layer.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddImage(Image{Bounds: Rect{0, 0, 10.5, 10}, Src: img, Key: 1, Opacity: 1})
		s.AddImage(Image{Bounds: Rect{10.5, 0, 9.5, 10}, Src: img, Key: 2, Opacity: 1})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Images[0].Opacity != 1 || s.Images[1].Opacity != 1 {
			t.Fatalf("fractional abutting images: layers=%d imgs=%+v", len(s.Layers), s.Images)
		}

		// Image.Opacity outside [0, 1] (> 1, negative, NaN) falls back safely.
		for _, op := range []float32{1.5, -0.25, float32(math.NaN())} {
			s.Reset(100, 100, Color{})
			s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
			s.Images = append(s.Images, Image{Bounds: Rect{0, 0, 10, 10}, Src: img, Key: 1, Opacity: op})
			s.Cmds = append(s.Cmds, Cmd{Kind: CmdImages, Start: 0, End: 1})
			s.PopLayer()
			if len(s.Layers) != 1 {
				t.Fatalf("out-of-range image opacity %v elided unexpectedly", op)
			}
		}

		// Hand-built Mask with Src == nil inside CmdMasks falls back without panicking.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.Masks = append(s.Masks, Mask{X: 0, Y: 0, Src: nil, Key: 1, Color: Color{R: 1, A: 1}})
		s.Cmds = append(s.Cmds, Cmd{Kind: CmdMasks, Start: 0, End: 1})
		s.PopLayer()
		if len(s.Layers) != 1 || s.Masks[0].Color.A != 1 {
			t.Fatalf("nil-Src mask: layers=%d color=%+v", len(s.Layers), s.Masks[0].Color)
		}

		// Hand-built clipped-empty quad alongside valid quad still exercises empty pixelFootprint cleanly.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.Quads = append(s.Quads, Quad{Bounds: Rect{200, 200, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.Cmds = append(s.Cmds, Cmd{Kind: CmdQuads, Start: 0, End: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 20, 20}, Fill: Color{G: 1, A: 1}})
		s.PopLayer()
		if len(s.Layers) != 0 || s.Quads[1].Fill.A != 0.5 {
			t.Fatalf("empty-intersect quad + valid quad: layers=%d alpha=%v", len(s.Layers), s.Quads[1].Fill.A)
		}
	})
}

func TestCopyFromPreservesGuardedLayerAndOuterClipSkip(t *testing.T) {
	t.Run("CopyFrom does not re-elide Pos-guarded offscreen layer on integer shift", func(t *testing.T) {
		var src, dst Scene
		src.Reset(200, 200, Color{})
		from := src.Pos()
		src.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		src.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
		src.AddQuad(Quad{Bounds: Rect{10, 0, 10, 10}, Fill: Color{G: 1, A: 1}})
		_ = src.Pos()
		src.PopLayer()
		to := src.Pos()
		if len(src.Layers) != 1 || src.Quads[0].Fill.A != 1 || src.Quads[1].Fill.A != 1 {
			t.Fatalf("src setup = layers:%d quads:%+v", len(src.Layers), src.Quads)
		}

		dst.Reset(200, 200, Color{})
		dst.CopyFrom(&src, from, to, 10, 0, 1)
		if len(dst.Layers) != 1 {
			t.Fatalf("dst layers = %d, want 1 preserved offscreen layer", len(dst.Layers))
		}
		if dst.Quads[0].Fill.A != 1 || dst.Quads[1].Fill.A != 1 || dst.Quads[0].Bounds.X != 10 {
			t.Fatalf("dst quads = %+v, want unelided Fill.A=1 shifted by 10", dst.Quads)
		}
		assertBalancedLayers(t, &dst)
	})

	t.Run("CopyInOuterClip skips enclosing ancestor masks while keeping intermediate wrapper mask", func(t *testing.T) {
		var src, dst Scene
		src.Reset(300, 300, Color{})
		src.PushRoundedClip(Rect{0, 0, 300, 300}, UniformRadii(24))   // root mask 0
		src.PushRoundedClip(Rect{10, 10, 240, 240}, UniformRadii(16)) // anchor mask 1
		src.PushRoundedClip(Rect{20, 20, 120, 120}, UniformRadii(10)) // anonymous wrapper mask 2
		from := src.Pos()
		src.PushClip(Rect{30, 30, 80, 80})                                       // inherits wrapper mask 2
		src.PushRoundedClip(Rect{35, 35, 60, 60}, UniformRadii(6))               // child mask 3 (Parent: 2)
		src.AddQuad(Quad{Bounds: Rect{35, 35, 60, 60}, Fill: Color{R: 1, A: 1}}) // under mask 3
		src.PopClip()
		src.PopClip()
		to := src.Pos()
		src.PopClip()
		src.PopClip()
		src.PopClip()

		dst.Reset(300, 300, Color{})
		dst.PushRoundedClip(Rect{0, 0, 300, 300}, UniformRadii(24))   // dst root mask 0
		dst.PushRoundedClip(Rect{10, 10, 240, 240}, UniformRadii(16)) // dst anchor mask 1
		dst.CopyInOuterClip(&src, from, to, 15, 0, 1, dst.ActiveMaskDepth())
		// Only wrapper (dst[2], Parent=1) and child (dst[3], Parent=2) are copied; root/anchor skipped.
		if len(dst.ClipMasks) != 4 {
			t.Fatalf("dst ClipMasks = %d (%+v), want 4 (2 outer + wrapper + child)", len(dst.ClipMasks), dst.ClipMasks)
		}
		if dst.ClipMasks[2].Parent != 1 || dst.ClipMasks[2].Radii != UniformRadii(10) || dst.ClipMasks[2].Rect != (Rect{35, 20, 120, 120}) {
			t.Fatalf("wrapper mask = %+v", dst.ClipMasks[2])
		}
		if dst.ClipMasks[3].Parent != 2 || dst.ClipMasks[3].Radii != UniformRadii(6) || dst.ClipMasks[3].Rect != (Rect{50, 35, 60, 60}) {
			t.Fatalf("child mask = %+v", dst.ClipMasks[3])
		}
		dst.PopClip()
		dst.PopClip()
		assertBalancedLayers(t, &dst)
	})
}

func TestEnclosingLayerOpacity(t *testing.T) {
	var nilScene *Scene
	if got := nilScene.ActiveLayerDepth(); got != 0 {
		t.Fatalf("nil ActiveLayerDepth = %d, want 0", got)
	}
	if got := nilScene.EnclosingLayerOpacity(Pos{}, 0); got != 1 {
		t.Fatalf("nil EnclosingLayerOpacity = %v, want 1", got)
	}

	buildDepth := func(t *testing.T, userLayers int, withSegment bool) (Scene, Pos, float64) {
		t.Helper()
		var s Scene
		s.Reset(400, 400, Color{})
		// Closed sibling layer before pos must be popped and excluded.
		s.PushLayer(Layer{Opacity: 0.25, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()

		want := 1.0
		for i := range userLayers {
			op := float32(0.9) - float32(i%3)*0.1
			s.PushLayer(Layer{Opacity: op, Scale: 1})
			want *= float64(op)
			if withSegment && i == 1 {
				// Past MaxClipMaskDepth opens an automatic segment layer (Opacity=1, segment=true).
				pushNested(&s, MaxClipMaskDepth+1, Rect{10, 10, 200, 200})
			}
		}
		if got, wantTotal := s.ActiveLayerDepth(), userLayers; got != wantTotal {
			t.Fatalf("ActiveLayerDepth = %d, want %d (LayerDepth=%d)", got, wantTotal, s.LayerDepth())
		}
		if withSegment && userLayers >= 2 && s.LayerDepth() != userLayers+1 {
			t.Fatalf("LayerDepth with segment = %d, want %d", s.LayerDepth(), userLayers+1)
		}
		pos := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{20, 20, 40, 40}, Fill: Color{G: 1, A: 1}})
		if withSegment && userLayers >= 2 {
			for range MaxClipMaskDepth + 1 {
				s.PopClip()
			}
		}
		for range userLayers {
			s.PopLayer()
		}
		return s, pos, want
	}

	t.Run("nested non-segment and outerDepth truncation", func(t *testing.T) {
		s, pos, _ := buildDepth(t, 3, true) // opacities: 0.9, 0.8, segment(skipped), 0.7
		cases := []struct {
			name       string
			pos        Pos
			outerDepth int
			want       float64
		}{
			{"all layers", pos, 0, 0.9 * 0.8 * 0.7},
			{"negative outerDepth treated as 0", pos, -2, 0.9 * 0.8 * 0.7},
			{"skip outermost 1", pos, 1, 0.8 * 0.7},
			{"skip outermost 2 (segment not counted)", pos, 2, 0.7},
			{"outerDepth >= depth returns 1", pos, 3, 1},
			{"negative pos.cmds guarded", Pos{cmds: -1}, 0, 1},
			{"pos after all PopLayer returns 1", s.Pos(), 0, 1},
		}
		for _, tc := range cases {
			got := float64(s.EnclosingLayerOpacity(tc.pos, tc.outerDepth))
			if math.Abs(got-tc.want) > 1e-5 {
				t.Fatalf("%s: EnclosingLayerOpacity = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("empty enclosing layer bounds returns 0 unless excluded by outerDepth", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.8, Scale: 1})
		s.PushClip(Rect{100, 100, 20, 20})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1, Bounds: Rect{0, 0, 10, 10}})
		pos := s.Pos()
		if got := s.EnclosingLayerOpacity(pos, 0); got != 0 {
			t.Fatalf("empty bounds enclosing opacity = %v, want 0", got)
		}
		if got := s.EnclosingLayerOpacity(pos, 1); got != 0 {
			t.Fatalf("empty inner bounds with outerDepth=1 = %v, want 0", got)
		}
		// If outerDepth skips both layers (including empty one), returns 1.
		if got := s.EnclosingLayerOpacity(pos, 2); got != 1 {
			t.Fatalf("all skipped = %v, want 1", got)
		}
		s.PopLayer()
		s.PopClip()
		s.PopLayer()
		assertBalancedLayers(t, &s)
	})

	t.Run("inline cap=8 vs cap+1=9 heap spill and cross-frame Reset reuse", func(t *testing.T) {
		s8, pos8, want8 := buildDepth(t, 8, false)
		if got := float64(s8.EnclosingLayerOpacity(pos8, 0)); math.Abs(got-want8) > 1e-5 {
			t.Fatalf("cap=8 opacity = %v, want %v", got, want8)
		}
		alloc8 := testing.AllocsPerRun(5, func() {
			if got := s8.EnclosingLayerOpacity(pos8, 0); got <= 0 {
				t.Fatalf("unexpected alpha %v", got)
			}
		})
		if alloc8 != 0 {
			t.Fatalf("cap=8 inline stack allocs = %v, want 0", alloc8)
		}

		// cap+1=9 user layers plus 1 interleaved segment => 10 CmdLayer entries (>8 inline cap).
		s9, pos9, want9 := buildDepth(t, 9, true)
		if got := float64(s9.EnclosingLayerOpacity(pos9, 0)); math.Abs(got-want9) > 1e-5 {
			t.Fatalf("cap+1=9 opacity = %v, want %v", got, want9)
		}
		if got := float64(s9.EnclosingLayerOpacity(pos9, 9)); got != 1 {
			t.Fatalf("cap+1=9 with outerDepth=9 = %v, want 1", got)
		}
		alloc9 := testing.AllocsPerRun(5, func() {
			if got := s9.EnclosingLayerOpacity(pos9, 0); got <= 0 {
				t.Fatalf("unexpected alpha %v", got)
			}
		})
		if alloc9 == 0 {
			t.Fatalf("cap+1=9 spill expected heap allocation, got 0")
		}

		// Cross-frame Reset reuse clears Cmds and Layers cleanly.
		s9.Reset(200, 200, Color{})
		if got := s9.EnclosingLayerOpacity(pos9, 0); got != 1 {
			t.Fatalf("after Reset EnclosingLayerOpacity(stale pos) = %v, want 1", got)
		}
	})
}

func TestShadowMinimumPhysicalExtent(t *testing.T) {
	for _, blur := range []float32{-1, 0, 0.39, 0.4, 0.41} {
		sh := Shadow{Bounds: Rect{10, 10, 20, 20}, Spread: 1, Blur: blur}
		want := sh.Bounds.Inset(-(1 + max(float32(0.6), 1.5*blur)))
		if got := sh.Extent(); got != want {
			t.Fatalf("blur %g: extent %v, want %v", blur, got, want)
		}
	}
	var s Scene
	s.Reset(16, 16, Color{})
	s.SetTransform(Transform{Scale: 2})
	for _, x := range []float32{8.25, 8.5} {
		s.AddShadow(Shadow{Bounds: Rect{x, 0, 8, 8}, Color: Color{A: 1}})
	}
	if len(s.Shadows) != 1 || s.Shadows[0].Bounds.X != 16.5 {
		t.Fatalf("minimum outer margin should be 0.6 physical pixels: %+v", s.Shadows)
	}
}

func TestCopyTranslatedMarkedOpacityGroup(t *testing.T) {
	var s Scene
	s.Reset(64, 32, Color{})
	from := s.Pos()
	s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
	for _, x := range []float32{0, 10} {
		s.AddQuad(Quad{Bounds: Rect{x, 0, 10, 10}, Fill: Color{A: 1}})
	}
	// A recorder must protect the group before PopLayer folds its alpha
	// into the two integer-aligned quads. They will share a pixel on replay.
	_ = s.Pos()
	s.PopLayer()
	to := s.Pos()
	s.CopyTranslated(from, to, 24.5, 0, 0.9)
	if len(s.Layers) != 2 || len(s.Quads) != 4 || s.Layers[1].Opacity != 0.45 ||
		s.Quads[2].Fill.A != 1 || s.Quads[3].Fill.A != 1 || s.Quads[3].Bounds.X != 34.5 {
		t.Fatalf("translated opacity group: layers=%+v quads=%+v", s.Layers, s.Quads)
	}
}

func TestImageRectAndAffineSafeBounds(t *testing.T) {
	// Independent gate tests for ImageRectSafe: coord > 2^31, size < 2^-24, size > 2^31, NaN/Inf.
	for _, tc := range []struct {
		name string
		b    Rect
	}{
		{"coord_x_gt_2p31", Rect{X: 0x1p31 + 256, Y: 0, W: 10, H: 10}},
		{"coord_x1_gt_2p31", Rect{X: 0x1p31 - 512, Y: 0, W: 1024, H: 10}},
		{"coord_neg_y_gt_2p31", Rect{X: 0, Y: -0x1p31 - 256, W: 10, H: 10}},
		{"size_w_lt_min", Rect{X: 0, Y: 0, W: 0x1p-25, H: 1}},
		{"size_h_lt_min", Rect{X: 0, Y: 0, W: 1, H: 0x1p-25}},
		{"size_w_gt_max", Rect{X: -0x1p30, Y: 0, W: 0x1p31 + 256, H: 1}},
		{"tiny_sub_uv_w_1e35", Rect{X: 0, Y: 0, W: 1e-35, H: 10}},
		{"tiny_sub_uv_w_zero", Rect{X: 0, Y: 0, W: 1e-39, H: 10}},
		{"len2_square", Rect{X: 0, Y: 0, W: 1e20, H: 1e20}},
	} {
		if ImageRectSafe(tc.b) {
			t.Fatalf("ImageRectSafe(%s=%+v) = true, want false", tc.name, tc.b)
		}
	}

	// Codex R1 counterexample:
	// Translate(-1e36,-1e36) -> Rotate(pi/4) -> Scale(1, 0.0005) -> Rotate(-pi/4), 2e36 x 2e36.
	a00, a01 := 0.5*(1+0.0005), 0.5*(1-0.0005)
	e1x, e1y := a00*2e36, a01*2e36
	e2x, e2y := a01*2e36, a00*2e36
	w, h := math.Hypot(e1x, e1y), math.Hypot(e2x, e2y)
	codexB := Rect{X: -1e36, Y: -1e36, W: float32(w), H: float32(h)}
	codexM := [4]float32{float32(e1x / w), float32(e2x / h), float32(e1y / w), float32(e2y / h)}
	cos45, sin45 := float32(math.Cos(math.Pi/4)), float32(math.Sin(math.Pi/4))

	// Codex R2 counterexample:
	// Translate(1.50004,1.50004) -> Scale(1, 0.125) -> Rotate(pi/4), 1.87021875e-38 x 2e-6.
	c64, s64 := math.Cos(math.Pi/4), math.Sin(math.Pi/4)
	r2e1x, r2e1y := c64*1.87021875e-38, 0.125*s64*1.87021875e-38
	r2e2x, r2e2y := -s64*2e-6, 0.125*c64*2e-6
	r2w, r2h := math.Hypot(r2e1x, r2e1y), math.Hypot(r2e2x, r2e2y)
	codexR2B := Rect{X: 1.50004, Y: 1.50004, W: float32(r2w), H: float32(r2h)}
	codexR2M := [4]float32{float32(r2e1x / r2w), float32(r2e2x / r2h), float32(r2e1y / r2w), float32(r2e2y / r2h)}

	// Codex R3 FMA counterexample:
	// Rotate(pi/4) -> Scale(1, 1e-10) -> Rotate(-pi/4) on 20x20.
	fa00, fa01 := 0.5*(1+1e-10), 0.5*(1-1e-10)
	fe1x, fe1y := fa00*20, fa01*20
	fe2x, fe2y := fa01*20, fa00*20
	fw, fh := math.Hypot(fe1x, fe1y), math.Hypot(fe2x, fe2y)
	codexR3FMA := Rect{X: 0, Y: 0, W: float32(fw), H: float32(fh)}
	codexR3FMAM := [4]float32{float32(fe1x / fw), float32(fe2x / fh), float32(fe1y / fw), float32(fe2y / fh)}

	// Independent gate tests for ImageAffineSafe: each isolates a single guard.
	for _, tc := range []struct {
		name string
		b    Rect
		m    [4]float32
	}{
		{"gate_coord_p10_gt_2p31", Rect{X: 0x1p31 - 512, Y: 0, W: 1024, H: 10}, [4]float32{1, 0, 0, 1}},
		{"gate_coord_p11_neg_gt_2p31", Rect{X: -0x1p31 + 512, Y: -0x1p31 + 512, W: 1024, H: 1024}, [4]float32{-1, 0, 0, -1}},
		{"gate_size_w_lt_2p_24", Rect{X: 0, Y: 0, W: 0x1p-25, H: 1}, [4]float32{1, 0, 0, 1}},
		{"gate_size_h_lt_2p_24", Rect{X: 0, Y: 0, W: 1, H: 0x1p-25}, [4]float32{1, 0, 0, 1}},
		{"gate_size_gt_2p31", Rect{X: -0x1p30, Y: 0, W: 0x1p31 + 256, H: 1}, [4]float32{1, 0, 0, 1}},
		{"gate_affine_m0_gt_1e4", Rect{X: 0, Y: 0, W: 1, H: 1}, [4]float32{1e4 + 1, 0, 0, 1}},
		{"gate_affine_m2_gt_1e4", Rect{X: 0, Y: 0, W: 1, H: 1}, [4]float32{1, 0, -1e4 - 1, 1}},
		{"gate_det_rel_lt_2p_21", Rect{X: 0, Y: 0, W: 10, H: 10}, [4]float32{1, 1, 1, 1 + 0x1p-22}},
		{"gate_det_rel_scaled_lt_2p_21", Rect{X: 0, Y: 0, W: 10, H: 10}, [4]float32{1000, 1000, 1000, 1000 + 1e-4}},
		{"codex_r1_mul2_overflow", codexB, codexM},
		{"codex_r2_tiny_w", codexR2B, codexR2M},
		{"codex_r3_fma_near_singular", codexR3FMA, codexR3FMAM},
		{"codex_r3_ftz_tiny_huge_affine", Rect{X: 0, Y: 0, W: 1e-39, H: 1}, [4]float32{1e6, 1, 0, 1}},
	} {
		if ImageAffineSafe(tc.b, tc.m) {
			t.Fatalf("ImageAffineSafe(%s=%+v, m=%v) = true, want false", tc.name, tc.b, tc.m)
		}
	}

	// Codex pre-review positive case: Scale(512, 1/512) -> Rotate(pi/4) on 16x16 must pass.
	pe1x, pe1y := 512*c64*16, (s64/512)*16
	pe2x, pe2y := -512*s64*16, (c64/512)*16
	pw, ph := math.Hypot(pe1x, pe1y), math.Hypot(pe2x, pe2y)
	posB := Rect{X: 0, Y: 0, W: float32(pw), H: float32(ph)}
	posM := [4]float32{float32(pe1x / pw), float32(pe2x / ph), float32(pe1y / pw), float32(pe2y / ph)}
	if !ImageAffineSafe(posB, posM) {
		t.Fatalf("ImageAffineSafe falsely rejected Scale(512,1/512)+Rotate(pi/4): b=%+v m=%v", posB, posM)
	}
	// Baseline barrier width (1 << 30) from gpu/batch_test.go must stay safely within 0x1p31.
	if !ImageRectSafe(Rect{X: 24, Y: 0, W: 1 << 30, H: 16}) {
		t.Fatalf("ImageRectSafe falsely rejected 1<<30 barrier rect")
	}

	// D4007 Layer 2 exact domain must pass unconditionally: coords ±65536, scale [1/1024, 1024], size >= 1e-3 px.
	for _, b := range []Rect{
		{X: -65536, Y: -65536, W: 1e-3, H: 1e-3},
		{X: 65536, Y: 65536, W: 65536, H: 65536},
		{X: -65536 * 1024, Y: 65536 * 1024, W: 65536 * 1024, H: 1024},
		{X: 0, Y: 0, W: 1e-3 / 1024, H: 1e-3 / 1024},
	} {
		if !ImageRectSafe(b) {
			t.Fatalf("ImageRectSafe falsely rejected D4007 Layer 2 rect %+v", b)
		}
		for _, m := range [][4]float32{
			{1, 0, 0, 1},
			{-1, 0, 0, 1},
			{cos45, -sin45, sin45, cos45},
			{-cos45, sin45, -sin45, -cos45},
		} {
			if !ImageAffineSafe(b, m) {
				t.Fatalf("ImageAffineSafe falsely rejected D4007 Layer 2 rect %+v m=%v", b, m)
			}
		}
	}
}

func TestGlyphKeySize(t *testing.T) {
	if got := unsafe.Sizeof(GlyphKey{}); got != 16 {
		t.Fatalf("sizeof(GlyphKey) = %d, want 16", got)
	}
}

func TestHasRedactionAndIsClipSegment(t *testing.T) {
	var nilScene *Scene
	if nilScene.HasRedaction() {
		t.Fatal("nil Scene must report HasRedaction() == false")
	}

	var s Scene
	s.Reset(200, 200, Color{})
	if s.HasRedaction() {
		t.Fatal("empty Scene must report HasRedaction() == false")
	}
	s.AddQuad(Quad{Bounds: Rect{X: 0, Y: 0, W: 10, H: 10}, Fill: Color{A: 1}})
	if s.HasRedaction() {
		t.Fatal("ordinary quad must not set HasRedaction()")
	}
	s.AddQuad(Quad{Bounds: Rect{X: 0, Y: 0, W: 10, H: 10}, Redact: true})
	if !s.HasRedaction() {
		t.Fatal("redaction quad must set HasRedaction() == true")
	}

	s.Reset(200, 200, Color{})
	s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{X: 0, Y: 0, W: 20, H: 20}, Fill: Color{A: 1}})
	s.AddQuad(Quad{Bounds: Rect{X: 5, Y: 5, W: 20, H: 20}, Fill: Color{R: 1, A: 1}})
	s.PopLayer()
	if len(s.Layers) != 1 || s.Layers[0].IsClipSegment() {
		t.Fatalf("explicit opacity layer must report IsClipSegment() == false, layers=%+v", s.Layers)
	}

	s.Reset(200, 200, Color{})
	for i := range MaxClipMaskDepth + 1 {
		off := float32(i)
		s.PushRoundedClip(Rect{X: off, Y: off, W: 100, H: 100}, UniformRadii(4))
	}
	s.AddQuad(Quad{Bounds: Rect{X: 40, Y: 40, W: 20, H: 20}, Fill: Color{A: 1}})
	for range MaxClipMaskDepth + 1 {
		s.PopClip()
	}
	foundSegment := false
	for _, l := range s.Layers {
		if l.IsClipSegment() {
			foundSegment = true
			break
		}
	}
	if !foundSegment {
		t.Fatalf("expected clip mask overflow past MaxClipMaskDepth to emit a segment layer, got %+v", s.Layers)
	}
}
