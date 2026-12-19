package scene

import (
	"image"
	"math"
	"testing"
	"unsafe"
)

func testAlpha(w, h int, v uint8) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = v
	}
	return img
}

func TestGradMaskSizeAndAddFiltering(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(GradMask{}) != 72 {
		t.Fatalf("GradMask is %d bytes, want 72", unsafe.Sizeof(GradMask{}))
	}

	var s Scene
	s.Reset(100, 100, Color{})
	src := testAlpha(8, 8, 255)
	base := GradMask{
		X: 10, Y: 20, Src: src, Key: 42,
		T0: 0.25, GX: 0.05, GY: -0.02, Opacity: 0.8,
		C0: Color{R: 1, A: 1}, C1: Color{}, // color -> transparent is allowed
	}

	// Skipped inputs.
	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))
	skipped := []struct {
		name string
		mod  func(*GradMask)
	}{
		{"nil src", func(m *GradMask) { m.Src = nil }},
		{"empty src", func(m *GradMask) { m.Src = image.NewAlpha(image.Rectangle{}) }},
		{"zero opacity", func(m *GradMask) { m.Opacity = 0 }},
		{"negative opacity", func(m *GradMask) { m.Opacity = -0.1 }},
		{"nan opacity", func(m *GradMask) { m.Opacity = nan32 }},
		{"both transparent", func(m *GradMask) { m.C0.A, m.C1.A = 0, 0 }},
		{"non-finite T0", func(m *GradMask) { m.T0 = inf32 }},
		{"non-finite GX", func(m *GradMask) { m.GX = nan32 }},
		{"non-finite GY", func(m *GradMask) { m.GY = -inf32 }},
		{"non-finite X", func(m *GradMask) { m.X = nan32 }},
		{"non-finite Y", func(m *GradMask) { m.Y = inf32 }},
		{"non-finite C0", func(m *GradMask) { m.C0.R = nan32 }},
		{"non-finite C1", func(m *GradMask) { m.C1.B = inf32 }},
		{"clipped out", func(m *GradMask) { m.X = 120 }},
	}
	for _, tc := range skipped {
		m := base
		tc.mod(&m)
		s.AddGradMask(m)
		if len(s.GradMasks) != 0 || len(s.Cmds) != 0 {
			t.Fatalf("%s: expected skipped, got masks=%d cmds=%d", tc.name, len(s.GradMasks), len(s.Cmds))
		}
	}

	// Transform moves (X, Y) without scaling pixels or altering T0/GX/GY.
	s.SetTransform(Transform{Scale: 2, X: 5, Y: 7})
	s.AddGradMask(base)
	if len(s.GradMasks) != 1 || len(s.Cmds) != 1 || s.Cmds[0] != (Cmd{Kind: CmdGradMasks, Start: 0, End: 1}) {
		t.Fatalf("unexpected scene after AddGradMask: masks=%d cmds=%+v", len(s.GradMasks), s.Cmds)
	}
	got := s.GradMasks[0]
	if got.X != 25 || got.Y != 47 || got.T0 != base.T0 || got.GX != base.GX || got.GY != base.GY {
		t.Fatalf("transform altered mask incorrectly: got=%+v", got)
	}
	// Adjacent GradMasks merge into one CmdGradMasks command.
	s.AddGradMask(base)
	checkCmds(t, &s, []Cmd{{CmdGradMasks, 0, 2}})
}

func TestGradMaskLifecycleCloneResetPosRewind(t *testing.T) {
	var s Scene
	s.Reset(100, 100, Color{})
	src := testAlpha(10, 6, 200)
	gm := GradMask{
		X: 12, Y: 18, Src: src, Key: 7,
		T0: 0.1, GX: 0.02, GY: 0.03, Opacity: 1,
		C0: Color{R: 1, A: 1}, C1: Color{B: 1, A: 1},
	}

	p0 := s.Pos()
	m0 := s.Mark()
	s.AddGradMask(gm)
	if !s.Drawn(p0) {
		t.Fatal("Drawn returned false after adding GradMask")
	}

	// Clone creates an independent GradMasks slice.
	cloned := s.Clone()
	cloned.GradMasks[0].Opacity = 0.25
	if s.GradMasks[0].Opacity != 1 {
		t.Fatal("Clone aliased GradMasks backing slice")
	}

	// Mark + append + Rewind clears popped Src pointers and truncates trailing CmdGradMasks.End.
	m1 := s.Mark()
	s.AddGradMask(GradMask{X: 30, Y: 18, Src: src, Key: 8, GX: 0.1, Opacity: 1, C0: Color{A: 1}})
	checkCmds(t, &s, []Cmd{{CmdGradMasks, 0, 2}})
	s.Rewind(m1)
	if len(s.GradMasks) != 1 {
		t.Fatalf("after Rewind(m1): len(GradMasks)=%d, want 1", len(s.GradMasks))
	}
	checkCmds(t, &s, []Cmd{{CmdGradMasks, 0, 1}})
	if raw := s.GradMasks[:2]; raw[1].Src != nil {
		t.Fatal("Rewind did not clear truncated GradMasks[1].Src")
	}

	// Rewind to m0 removes the command completely.
	s.Rewind(m0)
	if len(s.GradMasks) != 0 || len(s.Cmds) != 0 || s.Drawn(p0) {
		t.Fatalf("after Rewind(m0): masks=%d cmds=%d drawn=%v", len(s.GradMasks), len(s.Cmds), s.Drawn(p0))
	}

	// Reset drops retained Src pointers while keeping capacity.
	s.AddGradMask(gm)
	s.Reset(100, 100, Color{})
	if len(s.GradMasks) != 0 || s.GradMasks[:1][0].Src != nil {
		t.Fatal("Reset did not clear GradMasks backing storage")
	}
}

func TestGradMaskLayerExtentElisionCopyAndRedact(t *testing.T) {
	src := testAlpha(10, 10, 255)
	mk := func(x, y, opacity float32) GradMask {
		return GradMask{
			X: x, Y: y, Src: src, Key: 9,
			T0: 0.2, GX: 0.04, GY: 0.01, Opacity: opacity,
			C0: Color{R: 0.5, A: 0.5}, C1: Color{B: 1, A: 1},
		}
	}

	t.Run("drawnExtent_includes_grad_mask_and_skips_nil", func(t *testing.T) {
		var s Scene
		s.Reset(120, 120, Color{})
		s.PushLayer(Layer{Opacity: 1, Scale: 1})
		s.AddGradMask(mk(20, 30, 1))
		s.GradMasks = append(s.GradMasks, GradMask{X: 90, Y: 90})
		s.Cmds[len(s.Cmds)-1].End = len(s.GradMasks)
		s.PopLayer()
		want := Rect{X: 19, Y: 29, W: 12, H: 12}
		if len(s.Layers) != 1 || s.Layers[0].Bounds != want {
			t.Fatalf("layer bounds = %+v, want %+v", s.Layers[0].Bounds, want)
		}
	})

	t.Run("elide_non_overlapping_and_reject_invalid_or_overlap", func(t *testing.T) {
		var s Scene
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddGradMask(mk(0, 0, 0.8))
		s.AddGradMask(mk(10, 0, 0.6)) // abutting whole pixels stay disjoint
		s.PopLayer()
		if len(s.Layers) != 0 {
			t.Fatalf("expected abutting GradMasks layer to elide, got %d layers", len(s.Layers))
		}
		if math.Abs(float64(s.GradMasks[0].Opacity-0.4)) > 1e-6 || math.Abs(float64(s.GradMasks[1].Opacity-0.3)) > 1e-6 {
			t.Fatalf("unexpected folded opacities: %v, %v", s.GradMasks[0].Opacity, s.GradMasks[1].Opacity)
		}

		// Overlapping footprints must keep the layer.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddGradMask(mk(0, 0, 1))
		s.AddGradMask(mk(5, 0, 1))
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("expected overlapping GradMasks to retain layer, got %d", len(s.Layers))
		}

		// Opacity > 1 must keep the layer.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.AddGradMask(mk(0, 0, 1.5))
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("expected Opacity>1 GradMask to retain layer, got %d", len(s.Layers))
		}

		// Hand-built Src == nil must keep the layer without panicking.
		s.Reset(100, 100, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.GradMasks = append(s.GradMasks, GradMask{X: 0, Y: 0, Opacity: 1, C0: Color{A: 1}})
		s.Cmds = append(s.Cmds, Cmd{Kind: CmdGradMasks, Start: 0, End: 1})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("expected nil-Src GradMask to retain layer, got %d", len(s.Layers))
		}
	})

	t.Run("copyFrom_translates_and_respects_groups", func(t *testing.T) {
		var srcScene, dstScene Scene
		srcScene.Reset(100, 100, Color{})
		from := srcScene.Pos()
		srcScene.AddGradMask(mk(4, 6, 0.8))
		srcScene.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		srcScene.AddGradMask(mk(20, 6, 0.9))
		srcScene.AddGradMask(mk(25, 6, 0.9)) // overlap keeps layer
		srcScene.PopLayer()
		to := srcScene.Pos()

		dstScene.Reset(100, 100, Color{})
		dstScene.CopyFrom(&srcScene, from, to, 10, 5, 0.5)
		if len(dstScene.GradMasks) != 3 {
			t.Fatalf("copied GradMasks = %d, want 3", len(dstScene.GradMasks))
		}
		g0 := dstScene.GradMasks[0]
		if g0.X != 14 || g0.Y != 11 || g0.T0 != 0.2 || g0.GX != 0.04 || g0.GY != 0.01 || math.Abs(float64(g0.Opacity-0.4)) > 1e-6 {
			t.Fatalf("top-level copied GradMask wrong: %+v", g0)
		}
		g1 := dstScene.GradMasks[1]
		if g1.X != 30 || g1.Y != 11 || math.Abs(float64(g1.Opacity-0.9)) > 1e-6 {
			t.Fatalf("grouped copied GradMask should not double-multiply opacity: %+v", g1)
		}
		if math.Abs(float64(dstScene.Layers[0].Opacity-0.25)) > 1e-6 {
			t.Fatalf("copied layer opacity = %v, want 0.25", dstScene.Layers[0].Opacity)
		}
	})

	t.Run("redacted_preserves_original_and_covers_grad_mask", func(t *testing.T) {
		var s Scene
		s.Reset(64, 64, Color{})
		s.AddGradMask(mk(4, 4, 1))
		s.AddQuad(Quad{Bounds: Rect{0, 0, 20, 20}, Fill: Color{R: 1, A: 0}, Redact: true})
		red := s.Redacted()
		if red == &s || len(red.GradMasks) != 1 || red.Quads[0].Fill.A != 1 || s.Quads[0].Fill.A != 0 {
			t.Fatalf("Redacted mismatch: origA=%v redA=%v redGradMasks=%d", s.Quads[0].Fill.A, red.Quads[0].Fill.A, len(red.GradMasks))
		}
	})
}
