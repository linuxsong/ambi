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
	seqBeforeReset := s.markSeq
	s.Reset(300, 300, Color{})
	if s.markSeq != seqBeforeReset || s.activeMarkID != 0 || s.Transform() != Identity {
		t.Fatalf("Reset unexpected state: markSeq=%d (want %d) activeMarkID=%d xf=%+v",
			s.markSeq, seqBeforeReset, s.activeMarkID, s.Transform())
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

	t.Run("trailing and inner released Mark clip compaction keeps outer sibling unclipped", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			markOpen bool
		}{
			{"trailing mark only", false},
			{"open and trailing marks", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var s Scene
				s.Reset(300, 300, Color{})
				s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
				if tc.markOpen {
					mo := s.Mark()
					s.PushClip(Rect{0, 0, 200, 200})
					s.PopClip()
					s.ReleaseMark(mo)
				}
				s.PushClip(Rect{0, 0, 50, 50})
				s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
				s.PopClip()
				mt := s.Mark()
				s.PushClip(Rect{0, 0, 80, 80})
				s.PopClip()
				s.ReleaseMark(mt)
				s.PopLayer()
				if len(s.Layers) != 0 {
					t.Fatalf("layers = %d, want 0 (elided)", len(s.Layers))
				}
				// Sibling outside Rect{0,0,50,50} must not be clipped by the layer's inner clip.
				s.AddQuad(Quad{Bounds: Rect{120, 120, 20, 20}, Fill: Color{B: 1, A: 1}})
				if len(s.Quads) != 2 {
					t.Fatalf("outer sibling quad was clipped: quads=%+v cmds=%+v clips=%+v", s.Quads, s.Cmds, s.Clips)
				}
				if got := s.Clips[len(s.Clips)-1]; got != (Clip{Rect: Rect{W: 300, H: 300}, MaskIndex: -1}) {
					t.Fatalf("tail clip after elision = %+v, want full viewport", got)
				}
			})
		}
	})

	t.Run("Mark ReleaseMark Pos before PopLayer has no posCount ABA", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		m := s.Mark()
		s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
		s.ReleaseMark(m)
		p := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()
		if len(s.Layers) != 1 {
			t.Fatalf("layers = %d, want 1 (guarded by Pos after ReleaseMark)", len(s.Layers))
		}
		if !s.Drawn(p) {
			t.Fatalf("Pos p invalidated by PopLayer")
		}
	})

	t.Run("ReleaseMark before empty PopLayer does not resurrect mark or skew undo offsets", func(t *testing.T) {
		var s Scene
		s.Reset(300, 300, Color{})
		s.PushClip(Rect{0, 0, 250, 250})
		s.PushClip(Rect{0, 0, 200, 200})
		outer := s.Mark()
		outerClips := slices.Clone(s.clipStack)
		s.PushClip(Rect{0, 0, 150, 150})
		m := s.Mark()
		s.PopClip() // logs at=2
		s.PopClip() // logs at=1 (must stay for outer)
		s.PushLayer(Layer{Bounds: Rect{0, 0, 120, 120}, Opacity: 0.5, Scale: 1})
		s.ReleaseMark(m)
		if s.activeMarkID != outer.id || len(s.clipUndo) != 1 || s.clipUndo[0].at != 1 {
			t.Fatalf("after ReleaseMark(m): active=%d want %d, clipUndo=%+v", s.activeMarkID, outer.id, s.clipUndo)
		}
		s.PopLayer() // empty layer: must NOT resurrect m
		if s.activeMarkID != outer.id {
			t.Fatalf("empty PopLayer resurrected released mark: active=%d want %d", s.activeMarkID, outer.id)
		}
		s.ReleaseMark(m) // still inactive
		s.Rewind(outer)
		if !slices.Equal(s.clipStack, outerClips) {
			t.Fatalf("Rewind(outer) clipStack = %+v, want %+v", s.clipStack, outerClips)
		}

		// Also verify layerUndo offset compaction across an open empty layer and outer ReleaseMark.
		s.Reset(300, 300, Color{})
		s.PushLayer(Layer{Bounds: Rect{0, 0, 300, 300}, Opacity: 0.8, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
		s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.8, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
		outerL := s.Mark()
		s.PushLayer(Layer{Bounds: Rect{0, 0, 150, 150}, Opacity: 0.8, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
		mL := s.Mark()
		s.PopLayer() // logs at=2
		s.PopLayer() // logs at=1 (kept for outerL)
		s.PushLayer(Layer{Bounds: Rect{0, 0, 100, 100}, Opacity: 0.8, Scale: 1})
		s.ReleaseMark(mL)
		s.PopLayer() // empty layer
		if s.activeMarkID != outerL.id || len(s.layerUndo) != 1 || s.layerUndo[0].at != 1 {
			t.Fatalf("after empty PopLayer: active=%d layerUndo=%+v", s.activeMarkID, s.layerUndo)
		}
		s.Rewind(outerL)
		if s.LayerDepth() != 2 {
			t.Fatalf("Rewind(outerL) layer depth = %d, want 2", s.LayerDepth())
		}

		// Same-posCount PushLayer after Mark keeps outer tail clip protection on empty PopLayer.
		s.Reset(200, 200, Color{})
		s.PushClip(Rect{0, 0, 100, 100})
		p0 := s.Pos()
		mTail := s.Mark()
		s.PushLayer(Layer{Bounds: Rect{0, 0, 80, 80}, Opacity: 0.5, Scale: 1})
		s.ReleaseMark(mTail)
		s.PopLayer() // empty layer
		if s.mark.clip != p0.clips {
			t.Fatalf("empty PopLayer lost p0 tail clip: got %d want %d", s.mark.clip, p0.clips)
		}
		s.PushClip(Rect{0, 0, 40, 40})
		if s.Clips[p0.clips-1].Rect != (Rect{0, 0, 100, 100}) {
			t.Fatalf("p0 protected clip was rewritten: %+v", s.Clips[p0.clips-1])
		}
	})

	t.Run("Reset keeps markSeq monotonic so old marks cannot release new marks", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		old := s.Mark()
		s.Reset(200, 200, Color{})
		s.PushClip(Rect{10, 10, 80, 80})
		live := s.Mark()
		if live.id == old.id {
			t.Fatalf("mark id reused across Reset: %d", live.id)
		}
		s.PopClip()
		s.ReleaseMark(old)
		if s.activeMarkID != live.id || len(s.clipUndo) != 1 {
			t.Fatalf("old mark affected live mark after Reset: active=%d clipUndo=%d", s.activeMarkID, len(s.clipUndo))
		}
		s.Rewind(live)
		if s.ClipDepth() != 1 || s.current().Rect != (Rect{10, 10, 80, 80}) {
			t.Fatalf("Rewind(live) failed: depth=%d current=%+v", s.ClipDepth(), s.current())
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

	t.Run("countKept helpers handle maxDepth zero", func(t *testing.T) {
		cu := []clipUndoEntry{{at: 1}}
		lu := []layerUndoEntry{{at: 1}}
		if got := countKeptClipUndo(cu, 0, 1, 0); got != 0 {
			t.Fatalf("countKeptClipUndo(maxDepth=0) = %d, want 0", got)
		}
		if got := countKeptLayerUndo(lu, 0, 1, 0); got != 0 {
			t.Fatalf("countKeptLayerUndo(maxDepth=0) = %d, want 0", got)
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

	// ExtractRange rejects inconsistent mask and layer indices inside [from, to].
	var badRange Scene
	badRange.Reset(200, 200, Color{})
	pStart := badRange.Pos()
	badRange.PushRoundedClip(Rect{10, 10, 80, 80}, UniformRadii(8))
	badRange.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
	pEnd := badRange.Pos()
	badRange.PopClip()
	badMaskTo := pEnd
	badMaskTo.clipMasks = 0
	if g := badRange.ExtractRange(pStart, badMaskTo); len(g.Cmds) != 0 || g.Width != 200 || g.Height != 200 {
		t.Fatalf("expected empty scene for inconsistent clipMasks, got %+v", g)
	}
	var badLayer Scene
	badLayer.Reset(200, 200, Color{})
	plStart := badLayer.Pos()
	badLayer.PushLayer(Layer{Bounds: Rect{10, 10, 80, 80}, Opacity: 0.5, Scale: 1})
	badLayer.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
	plEnd := badLayer.Pos()
	badLayer.PopLayer()
	badLayerTo := plEnd
	badLayerTo.layers = 0
	if g := badLayer.ExtractRange(plStart, badLayerTo); len(g.Cmds) != 0 || g.Width != 200 || g.Height != 200 {
		t.Fatalf("expected empty scene for inconsistent layers, got %+v", g)
	}

	// ExtractRange does not reject a range whose first clip is culled only by the outer viewport in a scaled layer.
	var scaled Scene
	scaled.Reset(100, 100, Color{})
	scaled.PushLayer(Layer{Scale: 0.5, Opacity: 1})
	sf := scaled.Pos()
	scaled.AddQuad(Quad{Bounds: Rect{120, 140, 20, 20}, Fill: Color{R: 1, A: 1}})
	st := scaled.Pos()
	scaled.PopLayer()
	sg := scaled.ExtractRange(sf, st)
	if len(sg.Quads) != 1 || sg.Width != 100 || sg.Height != 100 {
		t.Fatalf("ExtractRange dropped scaled-layer quad outside [0,W]x[0,H]: quads=%+v size=%dx%d", sg.Quads, sg.Width, sg.Height)
	}
	var st1, st2 Scene
	st1.Reset(100, 100, Color{})
	st2.Reset(100, 100, Color{})
	st1.PushLayer(Layer{Scale: 0.5, Opacity: 1})
	st2.PushLayer(Layer{Scale: 0.5, Opacity: 1})
	st1.CopyInOuterClip(sg, Pos{}, sg.Pos(), 5, -3, 0.8, 0)
	st2.CopyInOuterClip(&scaled, sf, st, 5, -3, 0.8, 0)
	assertScenesEqual(t, &st1, &st2)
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

func TestExtractRangeGoldenEquivalenceWithCopyInOuterClip(t *testing.T) {
	t.Run("matches CopyInOuterClip with outer clips and mask skipping", func(t *testing.T) {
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
				s.PushRoundedClip(Rect{0, 0, 300, 300}, UniformRadii(20)) // outer root mask 0
				tc.push(&s)
				// Draw once before from so the next AddQuad merges into the same CmdQuads before any CmdClip.
				s.AddQuad(Quad{Bounds: Rect{20, 20, 10, 10}, Fill: Color{A: 1}})
				from := s.Pos()
				s.AddQuad(Quad{Bounds: Rect{30, 30, 20, 20}, Fill: Color{R: 1, A: 1}})
				s.PushClip(Rect{25, 25, 40, 40})
				s.PushRoundedClip(Rect{30, 30, 30, 30}, UniformRadii(6))
				s.AddQuad(Quad{Bounds: Rect{30, 30, 15, 15}, Fill: Color{G: 1, A: 1}})
				s.PopClip()
				s.PopClip()
				s.AddQuad(Quad{Bounds: Rect{80, 80, 15, 15}, Fill: Color{B: 1, A: 1}})
				to := s.Pos()
				s.PopClip()
				s.PopClip()

				ghost := s.ExtractRange(from, to)
				if ghost.ClipDepth() != 0 || ghost.LayerDepth() != 0 {
					t.Fatalf("unbalanced ghost: clip=%d layer=%d", ghost.ClipDepth(), ghost.LayerDepth())
				}
				if len(ghost.Cmds) == 0 || ghost.Cmds[0].Kind != CmdQuads {
					t.Fatalf("expected no injected outer CmdClip at ghost.Cmds[0], got %+v", ghost.Cmds)
				}
				for _, outerDepth := range []int{0, 1, 2} {
					var t1, t2 Scene
					t1.Reset(400, 400, Color{})
					t2.Reset(400, 400, Color{})
					t1.PushRoundedClip(Rect{5, 5, 250, 250}, UniformRadii(14))
					t2.PushRoundedClip(Rect{5, 5, 250, 250}, UniformRadii(14))
					t1.CopyInOuterClip(ghost, Pos{}, ghost.Pos(), 15, -7, 0.7, outerDepth)
					t2.CopyInOuterClip(&s, from, to, 15, -7, 0.7, outerDepth)
					assertScenesEqual(t, &t1, &t2)
				}
			})
		}
	})

	t.Run("unmasked draws under outer rounded clip do not copy outer mask", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.PushRoundedClip(Rect{10, 10, 60, 60}, UniformRadii(6))
		from := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
		to := s.Pos()
		s.PopClip()

		ghost := s.ExtractRange(from, to)
		if len(ghost.ClipMasks) != 0 || ghost.extractedOuterMaskPlusOne != 0 || ghost.Cmds[0].Kind != CmdQuads {
			t.Fatalf("unexpected outer clip baked into ghost: cmds=%+v clips=%+v masks=%+v outerPlusOne=%d",
				ghost.Cmds, ghost.Clips, ghost.ClipMasks, ghost.extractedOuterMaskPlusOne)
		}
		var t1, t2 Scene
		t1.Reset(200, 200, Color{})
		t2.Reset(200, 200, Color{})
		t1.CopyInOuterClip(ghost, Pos{}, ghost.Pos(), 40, 10, 1, 1)
		t2.CopyInOuterClip(&s, from, to, 40, 10, 1, 1)
		assertScenesEqual(t, &t1, &t2)
	})

	t.Run("deep rounded outer clip plus extra nested mask matches CopyInOuterClip", func(t *testing.T) {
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
		for _, outerDepth := range []int{0, 1, MaxClipMaskDepth} {
			var t1, t2 Scene
			t1.Reset(400, 400, Color{})
			t2.Reset(400, 400, Color{})
			t1.CopyInOuterClip(ghost, Pos{}, ghost.Pos(), 8, 4, 0.6, outerDepth)
			t2.CopyInOuterClip(&s, from, to, 8, 4, 0.6, outerDepth)
			assertScenesEqual(t, &t1, &t2)
		}
	})

	t.Run("range ending with CmdLayerEnd strips trailing drawless CmdClip", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		from := s.Pos()
		s.PushLayer(Layer{Bounds: Rect{10, 10, 100, 100}, Opacity: 0.7, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
		s.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 65, Size: 14}, X: 24, Y: 40, Color: Color{A: 1}})
		s.PopLayer()
		to := s.Pos()

		ghost := s.ExtractRange(from, to)
		if len(ghost.Cmds) == 0 || ghost.Cmds[len(ghost.Cmds)-1].Kind != CmdLayerEnd {
			t.Fatalf("expected trailing CmdLayerEnd with drawless CmdClip stripped, got %+v", ghost.Cmds)
		}
		assertBalancedLayers(t, ghost)
		var t1, t2 Scene
		t1.Reset(200, 200, Color{})
		t2.Reset(200, 200, Color{})
		t1.CopyFrom(ghost, Pos{}, ghost.Pos(), 5, 5, 0.5)
		t2.CopyFrom(&s, from, to, 5, 5, 0.5)
		assertScenesEqual(t, &t1, &t2)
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

	t.Run("nested rotated and transformed layers preserve bounds without double clipping", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		from := s.Pos()
		s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Scale: 1, Opacity: 1})
		s.PushLayer(Layer{Scale: 1, Rotation: 0.4, Opacity: 1})
		s.AddQuad(Quad{Bounds: Rect{0, 31, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.AddQuad(Quad{Bounds: Rect{50, 40, 10, 10}, Fill: Color{G: 1, A: 1}})
		s.PopLayer()
		s.PopLayer()
		to := s.Pos()

		ghost := s.ExtractRange(from, to)
		var t1, t2 Scene
		t1.Reset(200, 200, Color{})
		t2.Reset(200, 200, Color{})
		t1.CopyFrom(ghost, Pos{}, ghost.Pos(), 0, 0, 1)
		t2.CopyFrom(&s, from, to, 0, 0, 1)
		assertScenesEqual(t, &t1, &t2)
		if len(t1.Quads) != 2 {
			t.Fatalf("nested rotated layer dropped quad: got %d want 2", len(t1.Quads))
		}

		// Nested transformed layer with coordinates outside the nominal viewport.
		var st Scene
		st.Reset(100, 100, Color{})
		stFrom := st.Pos()
		st.PushLayer(Layer{Scale: 0.5, Opacity: 1})
		st.PushTransformedLayer(
			Layer{Bounds: Rect{120, 140, 40, 40}, Scale: 1, Opacity: 1},
			LayerTransform{H: [9]float32{1, 0, 0, 0, 1, 0, 0, 0, 1}},
		)
		st.AddQuad(Quad{Bounds: Rect{125, 145, 20, 20}, Fill: Color{B: 1, A: 1}})
		st.PopLayer()
		st.PopLayer()
		stTo := st.Pos()

		stGhost := st.ExtractRange(stFrom, stTo)
		var tt1, tt2 Scene
		tt1.Reset(100, 100, Color{})
		tt2.Reset(100, 100, Color{})
		tt1.CopyFrom(stGhost, Pos{}, stGhost.Pos(), 0, 0, 1)
		tt2.CopyFrom(&st, stFrom, stTo, 0, 0, 1)
		assertScenesEqual(t, &tt1, &tt2)
		if len(tt1.Quads) != 1 {
			t.Fatalf("nested transformed layer dropped quad: got %d want 1", len(tt1.Quads))
		}
	})

	t.Run("cross-layer mask order preserves CopyInOuterClip stopMask and double extract", func(t *testing.T) {
		var s Scene
		s.Reset(300, 300, Color{})
		s.PushRoundedClip(Rect{0, 0, 260, 260}, UniformRadii(30)) // mask 0 (outer)
		// Unreferenced sibling mask 1 to verify unused masks are omitted cleanly.
		s.PushRoundedClip(Rect{5, 5, 100, 100}, UniformRadii(7))
		s.PopClip()
		s.PushLayer(Layer{Bounds: Rect{10, 10, 200, 200}, Scale: 1, Opacity: 1})
		s.PushRoundedClip(Rect{10, 10, 180, 180}, UniformRadii(5)) // mask 2 (independent inner)
		from := s.Pos()
		s.AddQuad(Quad{Bounds: Rect{20, 20, 30, 30}, Fill: Color{R: 1, A: 1}})
		s.PopClip()
		s.PopLayer()
		s.AddQuad(Quad{Bounds: Rect{40, 40, 30, 30}, Fill: Color{G: 1, A: 1}}) // back under outer mask 0
		to := s.Pos()
		s.PopClip()

		ghost := s.ExtractRange(from, to)
		if len(ghost.ClipMasks) != 2 {
			t.Fatalf("ghost ClipMasks = %d, want 2 (outer + inner without unused sibling)", len(ghost.ClipMasks))
		}
		if ghost.ClipMasks[0].Radii != UniformRadii(30) || ghost.ClipMasks[1].Radii != UniformRadii(5) {
			t.Fatalf("ghost ClipMasks lost ascending source order: %+v", ghost.ClipMasks)
		}
		for _, outerDepth := range []int{0, 1} {
			var t1, t2, t3 Scene
			t1.Reset(300, 300, Color{})
			t2.Reset(300, 300, Color{})
			t3.Reset(300, 300, Color{})
			t1.PushRoundedClip(Rect{0, 0, 280, 280}, UniformRadii(12))
			t2.PushRoundedClip(Rect{0, 0, 280, 280}, UniformRadii(12))
			t3.PushRoundedClip(Rect{0, 0, 280, 280}, UniformRadii(12))
			t1.CopyInOuterClip(ghost, Pos{}, ghost.Pos(), 6, 4, 0.9, outerDepth)
			t2.CopyInOuterClip(&s, from, to, 6, 4, 0.9, outerDepth)
			assertScenesEqual(t, &t1, &t2)

			// Re-extracting ghost must stay idempotent and keep extractedOuterMaskPlusOne.
			ghost2 := ghost.ExtractRange(Pos{}, ghost.Pos())
			if ghost2.extractedOuterMaskPlusOne != ghost.extractedOuterMaskPlusOne {
				t.Fatalf("double ExtractRange lost outerMask: got %d want %d", ghost2.extractedOuterMaskPlusOne, ghost.extractedOuterMaskPlusOne)
			}
			t3.CopyInOuterClip(ghost2, Pos{}, ghost2.Pos(), 6, 4, 0.9, outerDepth)
			assertScenesEqual(t, &t3, &t2)
		}

		// Deep outer chain with cross-layer segment keeps ascending order.
		var sd Scene
		sd.Reset(300, 300, Color{})
		for i := range MaxClipMaskDepth {
			sd.PushRoundedClip(Rect{float32(i), float32(i), 260, 260}, UniformRadii(4))
		}
		sd.PushRoundedClip(Rect{20, 20, 160, 160}, UniformRadii(9)) // opens segment layer, mask 32
		sdFrom := sd.Pos()
		sd.AddQuad(Quad{Bounds: Rect{30, 30, 20, 20}, Fill: Color{R: 1, A: 1}})
		sd.PopClip() // closes segment, returns to mask 31
		sd.AddQuad(Quad{Bounds: Rect{50, 50, 20, 20}, Fill: Color{B: 1, A: 1}})
		sdTo := sd.Pos()
		for range MaxClipMaskDepth {
			sd.PopClip()
		}
		sdGhost := sd.ExtractRange(sdFrom, sdTo)
		var dt1, dt2 Scene
		dt1.Reset(300, 300, Color{})
		dt2.Reset(300, 300, Color{})
		dt1.CopyInOuterClip(sdGhost, Pos{}, sdGhost.Pos(), 0, 0, 1, 1)
		dt2.CopyInOuterClip(&sd, sdFrom, sdTo, 0, 0, 1, 1)
		assertScenesEqual(t, &dt1, &dt2)
	})

	t.Run("non-trailing CmdClip with Start>=to.clips is rejected", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		from := s.Pos()
		s.PushClip(Rect{10, 10, 80, 80})
		s.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{R: 1, A: 1}})
		to := s.Pos()
		to.clips = 0 // malformed: non-trailing CmdClip references clip 0 >= to.clips

		g := s.ExtractRange(from, to)
		if len(g.Cmds) != 0 || g.Width != 200 || g.Height != 200 {
			t.Fatalf("expected empty scene for malformed non-trailing to.clips, got %+v", g)
		}
	})
}

func TestMaskTopologyBoundsAndExtractDefenses(t *testing.T) {
	t.Run("maskDepth stops on self-loop and forward parent", func(t *testing.T) {
		selfLoop := []ClipMask{{Rect: Rect{0, 0, 10, 10}, Parent: 0}}
		if got := maskDepth(selfLoop, 0, 0, len(selfLoop)); got != 1 {
			t.Fatalf("maskDepth(self-loop) = %d, want 1", got)
		}
		forwardCycle := []ClipMask{
			{Rect: Rect{0, 0, 10, 10}, Parent: 1},
			{Rect: Rect{0, 0, 10, 10}, Parent: 0},
		}
		if got := maskDepth(forwardCycle, 0, 0, len(forwardCycle)); got != 1 {
			t.Fatalf("maskDepth(forward parent) = %d, want 1", got)
		}
		if got := maskDepth(forwardCycle, 1, 0, len(forwardCycle)); got != 2 {
			t.Fatalf("maskDepth(1->0->1) = %d, want 2", got)
		}
	})

	t.Run("mapMask bounded iteration matches 32 and truncates 33 self-loop forward and million-node chain", func(t *testing.T) {
		makeChain := func(depth int) Scene {
			var s Scene
			s.Reset(200, 200, Color{})
			s.ClipMasks = make([]ClipMask, depth)
			for i := range depth {
				s.ClipMasks[i] = ClipMask{Rect: Rect{0, 0, 100, 100}, Radii: UniformRadii(4), Parent: int32(i - 1)}
			}
			s.Clips = []Clip{{Rect: Rect{0, 0, 100, 100}, MaskIndex: int32(depth - 1)}}
			s.Quads = []Quad{{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}}}
			s.Cmds = []Cmd{
				{Kind: CmdClip, Start: 0, End: 1},
				{Kind: CmdQuads, Start: 0, End: 1},
			}
			return s
		}

		// Exact MaxClipMaskDepth copies all 32 masks and passes ExtractRange.
		s32 := makeChain(MaxClipMaskDepth)
		var dst32 Scene
		dst32.Reset(200, 200, Color{})
		dst32.CopyFrom(&s32, Pos{}, s32.Pos(), 0, 0, 1)
		if len(dst32.ClipMasks) != MaxClipMaskDepth {
			t.Fatalf("CopyFrom(depth=32) masks = %d, want %d", len(dst32.ClipMasks), MaxClipMaskDepth)
		}
		if g32 := s32.ExtractRange(Pos{}, s32.Pos()); len(g32.ClipMasks) != MaxClipMaskDepth || len(g32.Quads) != 1 {
			t.Fatalf("ExtractRange(depth=32) = masks:%d quads:%d", len(g32.ClipMasks), len(g32.Quads))
		}

		// Depth 33 truncates to MaxClipMaskDepth in CopyFrom and is rejected by ExtractRange.
		s33 := makeChain(MaxClipMaskDepth + 1)
		var dst33 Scene
		dst33.Reset(200, 200, Color{})
		dst33.CopyFrom(&s33, Pos{}, s33.Pos(), 0, 0, 1)
		if len(dst33.ClipMasks) != MaxClipMaskDepth || dst33.ClipMasks[0].Parent != -1 {
			t.Fatalf("CopyFrom(depth=33) = masks:%d rootParent:%d, want %d and -1",
				len(dst33.ClipMasks), dst33.ClipMasks[0].Parent, MaxClipMaskDepth)
		}
		if g33 := s33.ExtractRange(Pos{}, s33.Pos()); len(g33.Cmds) != 0 || g33.Width != 200 || g33.Height != 200 {
			t.Fatalf("ExtractRange(depth=33) expected empty scene, got cmds=%d", len(g33.Cmds))
		}

		// One-million-node acyclic chain terminates in O(MaxClipMaskDepth) steps.
		const million = 1_000_000
		sMillion := makeChain(million)
		var dstMillion Scene
		dstMillion.Reset(200, 200, Color{})
		dstMillion.CopyFrom(&sMillion, Pos{}, sMillion.Pos(), 0, 0, 1)
		if len(dstMillion.ClipMasks) != MaxClipMaskDepth {
			t.Fatalf("CopyFrom(depth=1M) masks = %d, want %d", len(dstMillion.ClipMasks), MaxClipMaskDepth)
		}
		if gMillion := sMillion.ExtractRange(Pos{}, sMillion.Pos()); len(gMillion.Cmds) != 0 {
			t.Fatalf("ExtractRange(depth=1M) expected empty scene, got cmds=%d", len(gMillion.Cmds))
		}

		// Malformed self-loop and forward parent truncate cleanly in CopyFrom and reject in ExtractRange.
		for _, tc := range []struct {
			name   string
			masks  []ClipMask
			active int32
		}{
			{"self-loop", []ClipMask{{Rect: Rect{0, 0, 100, 100}, Parent: 0}}, 0},
			{"forward parent", []ClipMask{{Rect: Rect{0, 0, 100, 100}, Parent: 1}, {Rect: Rect{0, 0, 100, 100}, Parent: -1}}, 0},
			{"parent below -1", []ClipMask{{Rect: Rect{0, 0, 100, 100}, Parent: -2}}, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sc := Scene{
					Width: 200, Height: 200,
					ClipMasks: tc.masks,
					Clips:     []Clip{{Rect: Rect{0, 0, 100, 100}, MaskIndex: tc.active}},
					Quads:     []Quad{{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}}},
					Cmds:      []Cmd{{Kind: CmdClip, Start: 0, End: 1}, {Kind: CmdQuads, Start: 0, End: 1}},
				}
				var dst Scene
				dst.Reset(200, 200, Color{})
				dst.CopyFrom(&sc, Pos{}, sc.Pos(), 0, 0, 1)
				if len(dst.ClipMasks) != 1 || dst.ClipMasks[0].Parent != -1 {
					t.Fatalf("CopyFrom(%s) masks = %+v, want 1 root mask", tc.name, dst.ClipMasks)
				}
				if g := sc.ExtractRange(Pos{}, sc.Pos()); len(g.Cmds) != 0 {
					t.Fatalf("ExtractRange(%s) expected empty scene, got cmds=%d", tc.name, len(g.Cmds))
				}
			})
		}
	})

	t.Run("premapExtractMasks rejects merged depth > MaxClipMaskDepth and handles outerMask=-1", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.ClipMasks = make([]ClipMask, MaxClipMaskDepth+1)
		for i := range s.ClipMasks {
			s.ClipMasks[i] = ClipMask{Rect: Rect{0, 0, 100, 100}, Radii: UniformRadii(4), Parent: int32(i - 1)}
		}
		// outerMask = 30 (depth 31), range clip = 32 (32->31->30, merged depth 33 > 32).
		s.Clips = []Clip{
			{Rect: Rect{0, 0, 100, 100}, MaskIndex: MaxClipMaskDepth - 2},
			{Rect: Rect{0, 0, 100, 100}, MaskIndex: MaxClipMaskDepth},
		}
		s.Quads = []Quad{{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}}}
		s.Cmds = []Cmd{
			{Kind: CmdClip, Start: 0, End: 1},
			{Kind: CmdClip, Start: 1, End: 2},
			{Kind: CmdQuads, Start: 0, End: 1},
		}
		from := Pos{cmds: 1, clips: 1, clipMasks: MaxClipMaskDepth - 1}
		to := s.Pos()
		if g := s.ExtractRange(from, to); len(g.Cmds) != 0 {
			t.Fatalf("expected empty scene for merged mask depth 33, got cmds=%d", len(g.Cmds))
		}

		// outerMask == -1 with a masked clip inside the range succeeds and keeps the mask.
		var s2 Scene
		s2.Reset(200, 200, Color{})
		from2 := s2.Pos()
		s2.PushRoundedClip(Rect{10, 10, 80, 80}, UniformRadii(6))
		s2.AddQuad(Quad{Bounds: Rect{20, 20, 20, 20}, Fill: Color{G: 1, A: 1}})
		to2 := s2.Pos()
		s2.PopClip()
		g2 := s2.ExtractRange(from2, to2)
		if len(g2.ClipMasks) != 1 || g2.extractedOuterMaskPlusOne != 0 {
			t.Fatalf("ExtractRange(outerMask=-1) = masks:%d outerPlusOne:%d", len(g2.ClipMasks), g2.extractedOuterMaskPlusOne)
		}
	})

	t.Run("ExtractRange and snapshotCopyClips guard negative masks orphaned masks and layer bounds", func(t *testing.T) {
		// startClip.MaskIndex < -1
		badStart := Scene{
			Width: 200, Height: 200,
			Clips: []Clip{{Rect: Rect{0, 0, 100, 100}, MaskIndex: -2}},
			Quads: []Quad{{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}}},
			Cmds:  []Cmd{{Kind: CmdClip, Start: 0, End: 1}, {Kind: CmdQuads, Start: 0, End: 1}},
		}
		if g := badStart.ExtractRange(Pos{cmds: 1, clips: 1}, badStart.Pos()); len(g.Cmds) != 0 {
			t.Fatalf("expected empty scene for startClip.MaskIndex < -1, got cmds=%d", len(g.Cmds))
		}

		// In-range clip MaskIndex < -1
		badInRange := Scene{
			Width: 200, Height: 200,
			Clips: []Clip{{Rect: Rect{0, 0, 100, 100}, MaskIndex: -2}},
			Quads: []Quad{{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}}},
			Cmds:  []Cmd{{Kind: CmdClip, Start: 0, End: 1}, {Kind: CmdQuads, Start: 0, End: 1}},
		}
		if g := badInRange.ExtractRange(Pos{}, badInRange.Pos()); len(g.Cmds) != 0 {
			t.Fatalf("expected empty scene for in-range MaskIndex < -1, got cmds=%d", len(g.Cmds))
		}

		// Outer mask referenced only by a stripped trailing CmdClip leaves no orphaned ClipMasks.
		var orphan Scene
		orphan.Reset(200, 200, Color{})
		orphan.PushRoundedClip(Rect{0, 0, 180, 180}, UniformRadii(12))
		of := orphan.Pos()
		orphan.PushLayer(Layer{Bounds: Rect{10, 10, 100, 100}, Opacity: 0.8, Scale: 1})
		orphan.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 65, Size: 14}, X: 20, Y: 40, Color: Color{A: 1}})
		orphan.PopLayer() // emits trailing CmdClip restoring outer mask
		ot := orphan.Pos()
		orphan.PopClip()
		og := orphan.ExtractRange(of, ot)
		if og.ClipMasks != nil || og.extractedOuterMaskPlusOne != 0 {
			t.Fatalf("orphaned masks retained after stripping tail CmdClip: masks=%+v outerPlusOne=%d",
				og.ClipMasks, og.extractedOuterMaskPlusOne)
		}
		if !og.Drawn(Pos{}) || og.Cmds[len(og.Cmds)-1].Kind != CmdLayerEnd {
			t.Fatalf("expected drawn layer ending with CmdLayerEnd, got %+v", og.Cmds)
		}

		// Out-of-bounds TransformPlusOne rejected by both CopyFrom and ExtractRange.
		badTransform := Scene{
			Width: 200, Height: 200,
			Clips:  []Clip{{Rect: Rect{0, 0, 100, 100}, MaskIndex: -1}},
			Layers: []Layer{{Bounds: Rect{0, 0, 100, 100}, Opacity: 1, Scale: 1, TransformPlusOne: 1}},
			Quads:  []Quad{{Bounds: Rect{10, 10, 20, 20}, Fill: Color{R: 1, A: 1}}},
			Cmds: []Cmd{
				{Kind: CmdLayer, Start: 0, End: 1},
				{Kind: CmdClip, Start: 0, End: 1},
				{Kind: CmdQuads, Start: 0, End: 1},
				{Kind: CmdLayerEnd, Start: 0, End: 1},
			},
		}
		var dstBad Scene
		dstBad.Reset(200, 200, Color{})
		dstBad.CopyFrom(&badTransform, Pos{}, badTransform.Pos(), 0, 0, 1)
		if len(dstBad.Layers) != 0 || len(dstBad.Quads) != 0 {
			t.Fatalf("CopyFrom accepted out-of-bounds TransformPlusOne: layers=%d quads=%d", len(dstBad.Layers), len(dstBad.Quads))
		}
		if g := badTransform.ExtractRange(Pos{}, badTransform.Pos()); len(g.Cmds) != 0 {
			t.Fatalf("ExtractRange accepted out-of-bounds TransformPlusOne: cmds=%d", len(g.Cmds))
		}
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
