package scene

import (
	"image"
	"slices"
	"testing"
)

func TestMarkRewindTransformAndEmptyPopLayer(t *testing.T) {
	xf1 := Transform{Scale: 2, X: 10, Y: -5}
	xf2 := Transform{Scale: 0.5, X: 30, Y: 40}

	var s Scene
	s.Reset(300, 300, Color{})
	if s.Transform() != Identity {
		t.Fatalf("initial transform = %+v, want Identity", s.Transform())
	}

	m0 := s.Mark()
	s.SetTransform(xf1)
	m1 := s.Mark()
	s.SetTransform(xf2)
	m2 := s.Mark()
	s.SetTransform(Identity)

	s.Rewind(m2)
	if got := s.Transform(); got != xf2 {
		t.Fatalf("after Rewind(m2) transform = %+v, want %+v", got, xf2)
	}
	// Repeating Rewind on the same mark keeps the saved transform.
	s.SetTransform(xf1)
	s.Rewind(m2)
	if got := s.Transform(); got != xf2 {
		t.Fatalf("after repeated Rewind(m2) transform = %+v, want %+v", got, xf2)
	}
	s.Rewind(m1)
	if got := s.Transform(); got != xf1 {
		t.Fatalf("after Rewind(m1) transform = %+v, want %+v", got, xf1)
	}
	s.Rewind(m0)
	if got := s.Transform(); got != Identity {
		t.Fatalf("after Rewind(m0) transform = %+v, want Identity", got)
	}

	// Clone isolates transform and mark tracking.
	s.SetTransform(xf1)
	mOrig := s.Mark()
	cloned := s.Clone()
	cloned.SetTransform(xf2)
	mClone := cloned.Mark()
	cloned.SetTransform(Identity)
	cloned.Rewind(mClone)
	if got := cloned.Transform(); got != xf2 {
		t.Fatalf("cloned Rewind transform = %+v, want %+v", got, xf2)
	}
	if got := s.Transform(); got != xf1 {
		t.Fatalf("original transform mutated by clone: %+v", got)
	}
	cloned.ReleaseMark(mOrig)
	if cloned.activeMarkID != 0 {
		t.Fatalf("cloned activeMarkID = %d, want 0", cloned.activeMarkID)
	}
	if s.activeMarkID != mOrig.id {
		t.Fatalf("original activeMarkID mutated by clone: got %d want %d", s.activeMarkID, mOrig.id)
	}
	s.ReleaseMark(mOrig)

	// Empty PopLayer must NOT rewind s.xf (matches non-empty PopLayer).
	s.Reset(300, 300, Color{})
	if s.markSeq != 0 || s.activeMarkID != 0 || s.Transform() != Identity {
		t.Fatalf("Reset did not clear markSeq=%d activeMarkID=%d xf=%+v", s.markSeq, s.activeMarkID, s.Transform())
	}
	s.ReleaseMark(mOrig) // stale mark after Reset with no active mark is a no-op.
	s.SetTransform(xf1)
	s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
	s.SetTransform(xf2)
	s.PopLayer()
	if got := s.Transform(); got != xf2 {
		t.Fatalf("empty PopLayer rewound transform to %+v, want %+v", got, xf2)
	}

	// Non-empty PopLayer also preserves s.xf.
	s.SetTransform(xf1)
	s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
	s.SetTransform(xf2)
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	s.PopLayer()
	if got := s.Transform(); got != xf2 {
		t.Fatalf("non-empty PopLayer transform = %+v, want %+v", got, xf2)
	}
}

func TestReleaseMarkElisionPosGuardAndEmptyLayer(t *testing.T) {
	t.Run("restores tryElideLayer identical to unmarked scene", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body func(*Scene)
		}{
			{
				name: "direct quads without clip",
				body: func(s *Scene) {
					s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
					s.AddQuad(Quad{Bounds: Rect{50, 10, 20, 20}, Fill: Color{G: 1, A: 0.8}})
				},
			},
			{
				name: "inner PushClip and PopClip after Mark",
				body: func(s *Scene) {
					s.PushClip(Rect{0, 0, 120, 120})
					s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
					s.AddQuad(Quad{Bounds: Rect{50, 10, 20, 20}, Fill: Color{G: 1, A: 0.8}})
					s.PopClip()
				},
			},
			{
				name: "balanced PushClip and PopClip before draw drops dead clip slot",
				body: func(s *Scene) {
					s.PushClip(Rect{0, 0, 120, 120})
					s.PopClip()
					s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				build := func(withMark bool) Scene {
					var s Scene
					s.Reset(200, 200, Color{})
					s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
					var m Mark
					if withMark {
						m = s.Mark()
					}
					tc.body(&s)
					if withMark {
						s.ReleaseMark(m)
					}
					s.PopLayer()
					return s
				}
				got := build(true)
				want := build(false)
				if len(got.Layers) != 0 {
					t.Fatalf("layers = %d, want 0 (elided)", len(got.Layers))
				}
				if !slices.Equal(got.Cmds, want.Cmds) || !slices.Equal(got.Quads, want.Quads) || !slices.Equal(got.Clips, want.Clips) {
					t.Fatalf("released mark diverged:\ngot  cmds=%+v quads=%+v clips=%+v\nwant cmds=%+v quads=%+v clips=%+v",
						got.Cmds, got.Quads, got.Clips, want.Cmds, want.Quads, want.Clips)
				}
				if got.mark != (markState{}) || got.posCount != 0 || got.activeMarkID != 0 {
					t.Fatalf("residual mark state: mark=%+v posCount=%d activeMarkID=%d", got.mark, got.posCount, got.activeMarkID)
				}
			})
		}
	})

	t.Run("preserves Pos guard and tail clip protection", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		m := s.Mark()
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.PushClip(Rect{0, 0, 80, 80})
		p := s.Pos()
		s.ReleaseMark(m)
		if s.posCount == 0 || s.mark.clip != p.clips {
			t.Fatalf("ReleaseMark dropped Pos guard: posCount=%d mark.clip=%d want %d", s.posCount, s.mark.clip, p.clips)
		}
		// Subsequent clip selection must not rewrite the entry protected by p.
		s.PushClip(Rect{0, 0, 40, 40})
		if s.Clips[p.clips-1].Rect != (Rect{0, 0, 80, 80}) {
			t.Fatalf("protected clip at Pos was rewritten: %+v", s.Clips[p.clips-1])
		}
		s.PopClip()
		s.PopClip()
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("layers = %d, want 1 (guarded by Pos)", len(s.Layers))
		}
	})

	t.Run("outer Mark survives empty PushLayer inner Mark PopLayer", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		outer := s.Mark()
		s.PushLayer(Layer{Bounds: Rect{0, 0, 100, 100}, Opacity: 0.5, Scale: 1})
		inner := s.Mark()
		s.PushClip(Rect{10, 10, 40, 40})
		s.PopClip()
		s.PopLayer() // removes empty inner layer and ends inner mark
		if s.activeMarkID != outer.id {
			t.Fatalf("activeMarkID after empty PopLayer = %d, want outer %d", s.activeMarkID, outer.id)
		}
		s.ReleaseMark(inner) // ended by empty PopLayer -> no-op
		if s.activeMarkID != outer.id {
			t.Fatalf("releasing ended inner mark corrupted activeMarkID = %d", s.activeMarkID)
		}
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{B: 1, A: 1}})
		s.ReleaseMark(outer)
		s.PopLayer()
		if len(s.Layers) != 0 || len(s.clipUndo) != 0 || len(s.layerUndo) != 0 || s.activeMarkID != 0 {
			t.Fatalf("after outer ReleaseMark+PopLayer: layers=%d clipUndo=%d layerUndo=%d active=%d",
				len(s.Layers), len(s.clipUndo), len(s.layerUndo), s.activeMarkID)
		}
	})
}

func TestReleaseMarkNestedUndoCompactionAndInvalidCalls(t *testing.T) {
	t.Run("nested ReleaseMark keeps outer clipUndo and layerUndo entries", func(t *testing.T) {
		var s Scene
		s.Reset(300, 300, Color{})
		// Clip depth 2, layer depth 2 when m1 is taken.
		s.PushLayer(Layer{Bounds: Rect{0, 0, 300, 300}, Opacity: 0.8, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
		s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.8, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
		m1 := s.Mark()
		m1Clips := slices.Clone(s.clipStack)
		m1LayerDepth := s.LayerDepth()
		m1Cmds := slices.Clone(s.Cmds)
		m1ClipTable := slices.Clone(s.Clips)
		m1Layers := slices.Clone(s.Layers)

		// Deeper clip and layer before m2.
		s.PushLayer(Layer{Bounds: Rect{0, 0, 150, 150}, Opacity: 0.8, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
		s.PushClip(Rect{10, 10, 100, 100})
		m2 := s.Mark()

		// Pop past m1's layer and clip boundaries inside m2.
		s.PopClip()
		s.PopLayer() // pops layer at index 2 (dropped on ReleaseMark(m2))
		s.PopLayer() // pops layer at index 1 (must survive ReleaseMark(m2) for m1)
		s.PushClip(Rect{5, 5, 50, 50})
		s.PopClip()
		s.ReleaseMark(m2)

		if s.activeMarkID != m1.id {
			t.Fatalf("activeMarkID = %d, want m1.id %d", s.activeMarkID, m1.id)
		}
		if s.mark.layerDepth != 1 || len(s.layerUndo) != 1 || s.layerUndo[0].at != 1 {
			t.Fatalf("after ReleaseMark(m2): layerDepth=%d layerUndo=%+v, want depth=1 at=[1]",
				s.mark.layerDepth, s.layerUndo)
		}
		if s.mark.clipDepth != 1 || len(s.clipUndo) != 1 || s.clipUndo[0].at != 1 {
			t.Fatalf("after ReleaseMark(m2): clipDepth=%d clipUndo=%+v, want depth=1 at=[1]",
				s.mark.clipDepth, s.clipUndo)
		}

		// m1 must still rewind accurately.
		s.Rewind(m1)
		if !slices.Equal(s.clipStack, m1Clips) || s.LayerDepth() != m1LayerDepth {
			t.Fatalf("Rewind(m1) stacks mismatch: clips=%+v want %+v layers=%d want %d",
				s.clipStack, m1Clips, s.LayerDepth(), m1LayerDepth)
		}
		if !slices.Equal(s.Cmds, m1Cmds) || !slices.Equal(s.Clips, m1ClipTable) || !slices.Equal(s.Layers, m1Layers) {
			t.Fatalf("Rewind(m1) display list mismatch")
		}
	})

	t.Run("zero repeated rewound and out-of-order ReleaseMark are no-ops", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.ReleaseMark(Mark{}) // zero mark

		s.PushClip(Rect{0, 0, 100, 100})
		m1 := s.Mark()
		s.PushClip(Rect{0, 0, 80, 80})
		m2 := s.Mark()
		s.PopClip()

		// Out-of-order release of m1 must be ignored.
		s.ReleaseMark(m1)
		if s.activeMarkID != m2.id || len(s.clipUndo) != 1 {
			t.Fatalf("out-of-order ReleaseMark(m1) mutated state: active=%d clipUndo=%d", s.activeMarkID, len(s.clipUndo))
		}
		s.ReleaseMark(m2)
		s.ReleaseMark(m2) // repeated release
		if s.activeMarkID != m1.id {
			t.Fatalf("repeated ReleaseMark(m2) changed active=%d want %d", s.activeMarkID, m1.id)
		}
		s.Rewind(m1)
		s.ReleaseMark(m1) // rewound mark
		if s.activeMarkID != 0 || s.mark != (markState{}) || s.ClipDepth() != 1 {
			t.Fatalf("after Rewind+ReleaseMark: active=%d mark=%+v clipDepth=%d", s.activeMarkID, s.mark, s.ClipDepth())
		}
	})

	t.Run("outermost ReleaseMark truncates undo logs across loops", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		for range 16 {
			s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
			s.PushClip(Rect{10, 10, 80, 80})
			m := s.Mark()
			s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
			s.PopClip()
			s.PopLayer()
			s.ReleaseMark(m)
			if len(s.clipUndo) != 0 || len(s.layerUndo) != 0 || s.mark != (markState{}) || s.activeMarkID != 0 {
				t.Fatalf("undo logs leaked after ReleaseMark: clipUndo=%d layerUndo=%d mark=%+v active=%d",
					len(s.clipUndo), len(s.layerUndo), s.mark, s.activeMarkID)
			}
		}
	})

	t.Run("compact helpers ignore out-of-range start", func(t *testing.T) {
		cu := []clipUndoEntry{{at: 1}}
		lu := []layerUndoEntry{{at: 1}}
		if got := compactClipUndo(cu, 2, 1); len(got) != 1 {
			t.Fatalf("compactClipUndo changed slice on from>len: %+v", got)
		}
		if got := compactLayerUndo(lu, 2, 1); len(got) != 1 {
			t.Fatalf("compactLayerUndo changed slice on from>len: %+v", got)
		}
	})
}

func TestExtractRangeBoundariesAndEmpty(t *testing.T) {
	var nilScene *Scene
	if g := nilScene.ExtractRange(Pos{}, Pos{}); g == nil || len(g.Cmds) != 0 || g.Width != 0 || g.Height != 0 {
		t.Fatalf("nil ExtractRange = %+v, want empty zero-sized Scene", g)
	}

	var s Scene
	s.Reset(320, 240, Color{})
	s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(8))
	s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
	p1 := s.Pos()
	s.PushClip(Rect{30, 30, 50, 50})
	p2 := s.Pos()
	// Draw only outside the active clip (culled by AddQuad).
	s.AddQuad(Quad{Bounds: Rect{200, 200, 10, 10}, Fill: Color{G: 1, A: 1}})
	// Empty layer and zero-opacity image leave no drawn primitive.
	s.PushLayer(Layer{Bounds: Rect{}, Opacity: 0.5, Scale: 1})
	s.PopLayer()
	s.AddImage(Image{Bounds: Rect{30, 30, 10, 10}, Opacity: 0})
	p3 := s.Pos()
	s.PopClip()
	s.PopClip()

	cases := []struct {
		name     string
		from, to Pos
	}{
		{"empty zero", Pos{}, Pos{}},
		{"reversed cmds", p2, p1},
		{"reversed quads", Pos{cmds: p1.cmds, quads: 1}, Pos{cmds: p1.cmds, quads: 0}},
		{"negative index", Pos{cmds: -1}, p1},
		{"out of bounds cmds", Pos{}, Pos{cmds: len(s.Cmds) + 1}},
		{"out of bounds quads", Pos{}, Pos{quads: len(s.Quads) + 1}},
		{"malformed clip index at from", Pos{cmds: 1, clips: 0}, Pos{cmds: 1, clips: 0}},
		{"startClip mask beyond to.clipMasks", Pos{cmds: 1, clips: 1, clipMasks: 0}, Pos{cmds: 2, clips: 1, clipMasks: 0}},
		{"clip-only and culled range", p1, p3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := s.ExtractRange(tc.from, tc.to)
			if g.Width != 320 || g.Height != 240 {
				t.Fatalf("size = %dx%d, want 320x240", g.Width, g.Height)
			}
			if len(g.Cmds) != 0 || g.Drawn(Pos{}) || g.ClipDepth() != 0 || g.LayerDepth() != 0 {
				t.Fatalf("expected empty clean Scene, got cmds=%d drawn=%v clipDepth=%d layerDepth=%d",
					len(g.Cmds), g.Drawn(Pos{}), g.ClipDepth(), g.LayerDepth())
			}
		})
	}

	// CopyFrom also safely returns on malformed Pos{cmds: 1, clips: 0} rewritten clip.
	var bad Scene
	bad.Reset(100, 100, Color{})
	bad.PushClip(Rect{10, 10, 50, 50})
	var dst Scene
	dst.Reset(100, 100, Color{})
	dst.CopyFrom(&bad, Pos{cmds: 0, clips: 0}, Pos{cmds: 1, clips: 0}, 0, 0, 1)
	if len(dst.Quads) != 0 {
		t.Fatalf("unexpected quads from malformed CopyFrom: %d", len(dst.Quads))
	}
}

func TestExtractRangeLawAEquivalenceWithCopyFrom(t *testing.T) {
	maskImg := image.NewAlpha(image.Rect(0, 0, 4, 4))
	imgOut := image.NewRGBA(image.Rect(0, 0, 4, 4))
	imgIn := image.NewRGBA(image.Rect(0, 0, 4, 4))

	build := func(startsWithClip bool) (Scene, Pos, Pos) {
		var s Scene
		s.Reset(300, 300, Color{})
		// Out-of-range pixel references that ExtractRange must not retain.
		s.AddImage(Image{Bounds: Rect{0, 0, 8, 8}, Src: imgOut, Key: 1, Opacity: 1})
		s.AddMask(Mask{X: 0, Y: 0, Src: maskImg, Key: 2, Color: Color{A: 1}})
		s.AddGradMask(GradMask{X: 0, Y: 0, Src: maskImg, Key: 3, Opacity: 1, C0: Color{A: 1}})
		if startsWithClip {
			s.PushRoundedClip(Rect{10, 10, 200, 200}, UniformRadii(10))
		}
		from := s.Pos()
		if startsWithClip {
			s.PushClip(Rect{20, 20, 160, 160})
		}
		s.AddBorderQuad(Quad{Bounds: Rect{25, 25, 40, 30}, Fill: Color{R: 1, A: 0.8}, BorderColor: Color{A: 1}}, [4]float32{1, 2, 3, 4})
		s.AddQuad(Quad{Bounds: Rect{70, 25, 20, 20}, Fill: Color{A: 0}, Redact: true})
		s.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 65, Size: 16}, X: 30, Y: 70, Color: Color{G: 1, A: 1}})
		s.AddShadow(Shadow{Bounds: Rect{25, 90, 40, 20}, Blur: 4, Spread: 1, Color: Color{A: 0.5}})
		s.AddImage(Image{Bounds: Rect{80, 90, 16, 16}, Src: imgIn, Key: 99, Opacity: 0.9})
		s.AddMask(Mask{X: 110, Y: 90, Src: maskImg, Key: 100, Color: Color{B: 1, A: 0.7}})
		s.AddGradMask(GradMask{X: 130, Y: 90, Src: maskImg, Key: 101, Opacity: 0.8, C0: Color{R: 1, A: 1}, C1: Color{B: 1, A: 1}})
		// Nested regular layer, transformed layer, and empty layer.
		s.PushLayer(Layer{Bounds: Rect{20, 120, 100, 50}, Opacity: 0.6, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 120, 30, 30}, Fill: Color{R: 0.5, A: 1}})
		s.PopLayer()
		s.PushTransformedLayer(Layer{Bounds: Rect{20, 180, 50, 30}, Opacity: 0.9, Scale: 1}, LayerTransform{H: [9]float32{1, 0, 0, 0, 1, 0, 0, 0, 1}})
		s.AddQuad(Quad{Bounds: Rect{20, 180, 20, 20}, Fill: Color{B: 1, A: 1}})
		s.PopLayer()
		s.PushLayer(Layer{Bounds: Rect{0, 0, 10, 10}, Opacity: 0.5, Scale: 1})
		s.PopLayer()
		if startsWithClip {
			s.PopClip()
		}
		to := s.Pos()
		if startsWithClip {
			s.PopClip()
		}
		return s, from, to
	}

	for _, tc := range []struct {
		name           string
		startsWithClip bool
	}{
		{"no outer clip", false},
		{"starts with CmdClip", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, from, to := build(tc.startsWithClip)
			ghost := src.ExtractRange(from, to)
			if ghost.ClipDepth() != 0 || ghost.LayerDepth() != 0 {
				t.Fatalf("unbalanced ghost: clip=%d layer=%d", ghost.ClipDepth(), ghost.LayerDepth())
			}
			// Out-of-range image must not be retained by ghost.
			for _, img := range ghost.Images {
				if img.Src == imgOut {
					t.Fatalf("ghost retained out-of-range image pointer")
				}
			}
			if !ghost.Redacted().hasRedact || ghost.Redacted() == ghost {
				t.Fatalf("ghost.Redacted() failed to redact placeholder quad")
			}
			for _, rq := range ghost.Redacted().Quads {
				if rq.Redact && rq.Fill.A != 1 {
					t.Fatalf("redacted quad Fill.A = %v, want 1", rq.Fill.A)
				}
			}

			// Mutate src backing arrays to verify ghost has independent storage.
			srcOrigQuads := slices.Clone(ghost.Quads)
			var t1, t2 Scene
			t1.Reset(400, 400, Color{})
			t2.Reset(400, 400, Color{})
			t1.CopyFrom(ghost, Pos{}, ghost.Pos(), 12, -4, 0.5)
			t2.CopyFrom(&src, from, to, 12, -4, 0.5)
			assertScenesEqual(t, &t1, &t2)

			src.Quads[0].Bounds.X = 999
			if !slices.Equal(ghost.Quads, srcOrigQuads) {
				t.Fatalf("ghost shares backing array with src.Quads")
			}
		})
	}
}

func TestExtractRangeLawBOuterClipsAndDeepMaskSegment(t *testing.T) {
	t.Run("preserves outer clip mask without duplication", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			push func(*Scene)
		}{
			{"PushClip", func(s *Scene) { s.PushClip(Rect{10, 10, 100, 100}) }},
			{"PushRoundedClip", func(s *Scene) { s.PushRoundedClip(Rect{10, 10, 100, 100}, UniformRadii(12)) }},
			{"PushInsetClip", func(s *Scene) { s.PushInsetClip(Rect{12, 12, 96, 96}, UniformRadii(12), [4]float32{2, 2, 2, 2}) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var s Scene
				s.Reset(300, 300, Color{})
				tc.push(&s)
				// Draw once before from so the next AddQuad merges into the same CmdQuads before any CmdClip.
				s.AddQuad(Quad{Bounds: Rect{20, 20, 10, 10}, Fill: Color{A: 1}})
				from := s.Pos()
				s.AddQuad(Quad{Bounds: Rect{30, 30, 20, 20}, Fill: Color{R: 1, A: 1}})
				s.PushClip(Rect{25, 25, 40, 40})
				s.AddQuad(Quad{Bounds: Rect{30, 30, 15, 15}, Fill: Color{G: 1, A: 1}})
				s.PopClip()
				s.AddQuad(Quad{Bounds: Rect{80, 80, 15, 15}, Fill: Color{B: 1, A: 1}})
				to := s.Pos()
				s.PopClip()

				wantMasks := len(s.ClipMasks)
				ghost := s.ExtractRange(from, to)
				if ghost.ClipDepth() != 0 || ghost.LayerDepth() != 0 {
					t.Fatalf("unbalanced ghost: clip=%d layer=%d", ghost.ClipDepth(), ghost.LayerDepth())
				}
				if len(ghost.ClipMasks) != wantMasks {
					t.Fatalf("ghost ClipMasks = %d, want %d (no duplicates)", len(ghost.ClipMasks), wantMasks)
				}
				if len(ghost.Cmds) < 6 || ghost.Cmds[0].Kind != CmdClip {
					t.Fatalf("expected leading CmdClip in ghost, got %+v", ghost.Cmds)
				}
				outerClip := ghost.Clips[ghost.Cmds[0].Start]
				innerClip := ghost.Clips[ghost.Cmds[2].Start]
				poppedClip := ghost.Clips[ghost.Cmds[4].Start]
				if poppedClip != outerClip {
					t.Fatalf("PopClip did not restore outerClip: got %+v want %+v", poppedClip, outerClip)
				}
				if innerClip.Rect != (Rect{25, 25, 40, 40}) || innerClip.MaskIndex != outerClip.MaskIndex {
					t.Fatalf("innerClip = %+v, want {25 25 40 40} with mask %d", innerClip, outerClip.MaskIndex)
				}
				if len(ghost.Quads) != 3 {
					t.Fatalf("ghost quads = %d, want 3", len(ghost.Quads))
				}
			})
		}
	})

	t.Run("outer clip right before from without rewrite keeps outer clip", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushRoundedClip(Rect{10, 10, 60, 60}, UniformRadii(6))
		from := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
		to := s.Pos()
		s.PopClip()

		ghost := s.ExtractRange(from, to)
		if len(ghost.ClipMasks) != 1 || ghost.Cmds[0].Kind != CmdClip || ghost.Clips[ghost.Cmds[0].Start].Rect != (Rect{10, 10, 60, 60}) {
			t.Fatalf("lost outer clip before from: cmds=%+v clips=%+v masks=%+v", ghost.Cmds, ghost.Clips, ghost.ClipMasks)
		}
	})

	t.Run("deep rounded outer clip plus extra nested mask creates balanced segment layer", func(t *testing.T) {
		var s Scene
		s.Reset(300, 300, Color{})
		for i := range MaxClipMaskDepth {
			s.PushRoundedClip(Rect{float32(i), float32(i), 260, 260}, UniformRadii(4))
		}
		from := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{50, 50, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.PushRoundedClip(Rect{40, 40, 100, 100}, UniformRadii(6))
		s.AddQuad(Quad{Bounds: Rect{50, 50, 10, 10}, Fill: Color{G: 1, A: 1}})
		s.PopClip()
		s.AddQuad(Quad{Bounds: Rect{60, 60, 10, 10}, Fill: Color{B: 1, A: 1}})
		to := s.Pos()
		for range MaxClipMaskDepth {
			s.PopClip()
		}

		ghost := s.ExtractRange(from, to)
		if ghost.ClipDepth() != 0 || ghost.LayerDepth() != 0 {
			t.Fatalf("unbalanced ghost: clip=%d layer=%d", ghost.ClipDepth(), ghost.LayerDepth())
		}
		if len(ghost.ClipMasks) != MaxClipMaskDepth+1 {
			t.Fatalf("ghost ClipMasks = %d, want %d", len(ghost.ClipMasks), MaxClipMaskDepth+1)
		}
		if len(ghost.Layers) != 1 || !ghost.Layers[0].segment {
			t.Fatalf("expected 1 segment layer, got %+v", ghost.Layers)
		}
		assertBalancedLayers(t, ghost)
	})
}

func TestExtractRangeStackHeapBoundaryAndRewrittenTailClips(t *testing.T) {
	for _, nCmds := range []int{16, 17} {
		t.Run("cmd count boundary", func(t *testing.T) {
			var s Scene
			s.Reset(400, 400, Color{})
			from := s.Pos()
			for i := range nCmds {
				if i%2 == 0 {
					s.PushClip(Rect{float32(i), 0, 300, 300})
				} else {
					s.AddQuad(Quad{Bounds: Rect{float32(i * 4), 10, 10, 10}, Fill: Color{R: 1, A: 1}})
				}
			}
			to := s.Pos()
			for s.ClipDepth() > 0 {
				s.PopClip()
			}
			if to.cmds-from.cmds != nCmds {
				t.Fatalf("built %d cmds, want %d", to.cmds-from.cmds, nCmds)
			}
			ghost := s.ExtractRange(from, to)
			if ghost.ClipDepth() != 0 || ghost.LayerDepth() != 0 {
				t.Fatalf("unbalanced ghost for nCmds=%d", nCmds)
			}
			var t1, t2 Scene
			t1.Reset(400, 400, Color{})
			t2.Reset(400, 400, Color{})
			t1.CopyFrom(ghost, Pos{}, ghost.Pos(), 5, 3, 0.8)
			t2.CopyFrom(&s, from, to, 5, 3, 0.8)
			assertScenesEqual(t, &t1, &t2)
		})
	}

	t.Run("rewritten tail clips at from and to", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushClip(Rect{10, 10, 120, 120})
		from := s.Pos()
		// Rewrites the CmdClip entry that from ends on.
		s.PushClip(Rect{20, 20, 80, 80})
		s.AddQuad(Quad{Bounds: Rect{30, 30, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.PushClip(Rect{25, 25, 40, 40})
		to := s.Pos()
		// Rewrites the CmdClip entry that to ends on.
		s.PushClip(Rect{25, 25, 10, 10})
		s.PopClip()
		s.PopClip()
		s.PopClip()
		s.PopClip()

		ghost := s.ExtractRange(from, to)
		if len(ghost.Cmds) != 2 || ghost.Cmds[0].Kind != CmdClip || ghost.Clips[ghost.Cmds[0].Start].Rect != (Rect{20, 20, 80, 80}) {
			t.Fatalf("rewritten tail clip handling mismatch: cmds=%+v clips=%+v", ghost.Cmds, ghost.Clips)
		}
		if len(ghost.Quads) != 1 {
			t.Fatalf("ghost quads = %d, want 1", len(ghost.Quads))
		}
	})

	t.Run("from and to inside open layer close cleanly", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		from := s.Pos()
		s.PushLayer(Layer{Bounds: Rect{10, 10, 100, 100}, Opacity: 0.7, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
		to := s.Pos()
		s.PopLayer()

		ghost := s.ExtractRange(from, to)
		if ghost.ClipDepth() != 0 || ghost.LayerDepth() != 0 || len(ghost.Layers) != 1 {
			t.Fatalf("ghost layer close mismatch: clip=%d layer=%d layers=%+v", ghost.ClipDepth(), ghost.LayerDepth(), ghost.Layers)
		}
		assertBalancedLayers(t, ghost)
	})
}

func assertScenesEqual(t *testing.T, got, want *Scene) {
	t.Helper()
	if !slices.Equal(got.Cmds, want.Cmds) {
		t.Fatalf("Cmds mismatch:\ngot:  %+v\nwant: %+v", got.Cmds, want.Cmds)
	}
	if !slices.Equal(got.Quads, want.Quads) {
		t.Fatalf("Quads mismatch:\ngot:  %+v\nwant: %+v", got.Quads, want.Quads)
	}
	if !slices.Equal(got.borderEdges, want.borderEdges) {
		t.Fatalf("borderEdges mismatch:\ngot:  %+v\nwant: %+v", got.borderEdges, want.borderEdges)
	}
	if !slices.Equal(got.Glyphs, want.Glyphs) {
		t.Fatalf("Glyphs mismatch:\ngot:  %+v\nwant: %+v", got.Glyphs, want.Glyphs)
	}
	if !slices.Equal(got.Shadows, want.Shadows) {
		t.Fatalf("Shadows mismatch:\ngot:  %+v\nwant: %+v", got.Shadows, want.Shadows)
	}
	if !slices.Equal(got.Images, want.Images) {
		t.Fatalf("Images mismatch:\ngot:  %+v\nwant: %+v", got.Images, want.Images)
	}
	if !slices.Equal(got.Masks, want.Masks) {
		t.Fatalf("Masks mismatch:\ngot:  %+v\nwant: %+v", got.Masks, want.Masks)
	}
	if !slices.Equal(got.GradMasks, want.GradMasks) {
		t.Fatalf("GradMasks mismatch:\ngot:  %+v\nwant: %+v", got.GradMasks, want.GradMasks)
	}
	if !slices.Equal(got.Clips, want.Clips) {
		t.Fatalf("Clips mismatch:\ngot:  %+v\nwant: %+v", got.Clips, want.Clips)
	}
	if !slices.Equal(got.ClipMasks, want.ClipMasks) {
		t.Fatalf("ClipMasks mismatch:\ngot:  %+v\nwant: %+v", got.ClipMasks, want.ClipMasks)
	}
	if !slices.Equal(got.Layers, want.Layers) {
		t.Fatalf("Layers mismatch:\ngot:  %+v\nwant: %+v", got.Layers, want.Layers)
	}
	if !slices.Equal(got.LayerTransforms, want.LayerTransforms) {
		t.Fatalf("LayerTransforms mismatch:\ngot:  %+v\nwant: %+v", got.LayerTransforms, want.LayerTransforms)
	}
	if got.hasRedact != want.hasRedact {
		t.Fatalf("hasRedact = %v, want %v", got.hasRedact, want.hasRedact)
	}
}
