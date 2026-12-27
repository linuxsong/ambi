package scene

import (
	"image"
	"math"
	"reflect"
	"slices"
	"testing"
	"unsafe"
)

func makeOpaqueTestRGBA(w, h int, r, g, b uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			off := img.PixOffset(x, y)
			img.Pix[off+0] = r
			img.Pix[off+1] = g
			img.Pix[off+2] = b
			img.Pix[off+3] = 255
		}
	}
	return img
}

func makeAlphaMask(w, h int, v uint8) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	for i := range m.Pix {
		m.Pix[i] = v
	}
	return m
}

func assertPrivacySync(t *testing.T, s *Scene) {
	t.Helper()
	if len(s.cmdPrivacy) != 0 && len(s.cmdPrivacy) != len(s.Cmds) {
		t.Fatalf("cmdPrivacy desync: len(cmdPrivacy)=%d != len(Cmds)=%d", len(s.cmdPrivacy), len(s.Cmds))
	}
}

func TestScenePrivacyStructSizesAndNilSafety(t *testing.T) {
	var nilScene *Scene
	nilScene.BeginPrivate()
	nilScene.EndPrivate()
	if nilScene.PrivateDepth() != 0 {
		t.Fatalf("nil PrivateDepth = %d, want 0", nilScene.PrivateDepth())
	}
	nilScene.AddPrivateMask(Rect{0, 0, 10, 10})
	nilScene.AddPrivateRoundedMask(Rect{0, 0, 10, 10}, UniformRadii(4))
	if nilScene.HasRedaction() || nilScene.HasHostPrivate() {
		t.Fatal("nil Scene must report false for HasRedaction and HasHostPrivate")
	}
	if nilScene.RedactHostPrivate() != nil || nilScene.Redacted() != nil {
		t.Fatal("nil Scene redaction must return nil")
	}
	if !nilScene.CmdPrivacyEqual(nil) {
		t.Fatal("nil.CmdPrivacyEqual(nil) must be true")
	}
	var nonNil Scene
	if nilScene.CmdPrivacyEqual(&nonNil) || nonNil.CmdPrivacyEqual(nilScene) {
		t.Fatal("nil vs non-nil CmdPrivacyEqual must be false")
	}

	t.Run("StructSizes64Bit", func(t *testing.T) {
		if unsafe.Sizeof(uintptr(0)) != 8 {
			t.Skip("64-bit struct size guard")
		}
		if got := unsafe.Sizeof(Scene{}); got != 576 {
			t.Fatalf("sizeof(Scene) = %d, want 576 (+32 B over 544 B baseline)", got)
		}
		if got := unsafe.Sizeof(Mark{}); got != 192 {
			t.Fatalf("sizeof(Mark) = %d, want 192 (+8 B over 184 B baseline)", got)
		}
		if got := unsafe.Sizeof(Cmd{}); got != 24 {
			t.Fatalf("sizeof(Cmd) = %d, want 24 (+0 B)", got)
		}
	})
}

func TestScenePrivateExtendRangeBreakAndNesting(t *testing.T) {
	var s Scene
	s.Reset(200, 200, Color{})
	// Mismatched EndPrivate at depth 0 is a safe no-op.
	s.EndPrivate()
	if s.PrivateDepth() != 0 {
		t.Fatalf("PrivateDepth = %d, want 0", s.PrivateDepth())
	}

	// Default 1x zero Transform (s.xf.Scale == 0) must still emit masks cleanly.
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
	s.AddPrivateMask(Rect{1.2, 2.3, 10.4, 12.2})
	s.AddPrivateRoundedMask(Rect{20.5, 30.2, 15.3, 16.4}, UniformRadii(6))
	// Skipped invalid/empty/clipped masks must not emit commands.
	s.AddPrivateMask(Rect{float32(math.NaN()), 0, 10, 10})
	s.AddPrivateMask(Rect{0, 0, 0, 10})
	s.AddPrivateMask(Rect{500, 500, 10, 10})

	// Nested BeginPrivate + break across cmdPublic / cmdPrivateMask / cmdPrivateContent / cmdHostPrivate.
	s.BeginPrivate()
	s.BeginPrivate()
	if s.PrivateDepth() != 2 {
		t.Fatalf("PrivateDepth = %d, want 2", s.PrivateDepth())
	}
	s.AddQuad(Quad{Bounds: Rect{40, 40, 10, 10}, Fill: Color{G: 1, A: 1}})
	// Mask inside BeginPrivate must remain exclusively cmdPrivateMask, never OR'd.
	s.AddPrivateMask(Rect{40, 40, 10, 10})
	s.EndPrivate()
	if s.PrivateDepth() != 1 {
		t.Fatalf("PrivateDepth = %d, want 1", s.PrivateDepth())
	}
	s.AddQuad(Quad{Bounds: Rect{60, 40, 10, 10}, Fill: Color{B: 1, A: 1}})
	s.EndPrivate()
	if s.PrivateDepth() != 0 {
		t.Fatalf("PrivateDepth = %d, want 0", s.PrivateDepth())
	}
	// Back to public quad.
	s.AddQuad(Quad{Bounds: Rect{80, 40, 10, 10}, Fill: Color{R: 1, G: 1, A: 1}})

	// Scaled transform maps mask bounds and radii properly.
	s.SetTransform(Transform{Scale: 2, X: 5, Y: 7})
	s.AddPrivateRoundedMask(Rect{10.1, 10.2, 5.2, 6.3}, [4]float32{2, 3, -1, float32(math.NaN())})
	s.SetTransform(Identity)
	// P1-1: oversized corner radii must normalize against pre-snap phys bounds before pixelFootprint.
	s.AddPrivateRoundedMask(Rect{0, 0, 9.001, 9.001}, UniformRadii(100))

	// HostPrivate image must never merge with public image.
	img := makeOpaqueTestRGBA(4, 4, 255, 0, 0)
	s.AddImage(Image{Bounds: Rect{0, 80, 10, 10}, Src: img, Key: 1, Opacity: 1})
	s.AddImage(Image{Bounds: Rect{20, 80, 10, 10}, Src: img, Key: 2, Opacity: 1, HostPrivate: true})
	s.AddImage(Image{Bounds: Rect{40, 80, 10, 10}, Src: img, Key: 3, Opacity: 1})

	assertPrivacySync(t, &s)
	wantPriv := []cmdPrivacy{
		cmdPublic,         // quad 0
		cmdPrivateMask,    // masks 1,2 merged
		cmdPrivateContent, // private quad 3
		cmdPrivateMask,    // exclusive mask inside BeginPrivate
		cmdPrivateContent, // private quad 5
		cmdPublic,         // public quad 6
		cmdPrivateMask,    // scaled rounded mask 7 + pre-snap normalized mask 8
		cmdPublic,         // public image 0
		cmdHostPrivate,    // host-private image 1
		cmdPublic,         // public image 2
	}
	if !reflect.DeepEqual(s.cmdPrivacy, wantPriv) {
		t.Fatalf("cmdPrivacy = %v, want %v", s.cmdPrivacy, wantPriv)
	}
	// Verify pixelFootprint snapping and scaled radii.
	if got := s.Quads[1].Bounds; got != (Rect{1, 2, 11, 13}) {
		t.Fatalf("snapped mask 1 = %+v, want {1 2 11 13}", got)
	}
	if got := s.Quads[2].Radii; got != UniformRadii(6) {
		t.Fatalf("1x rounded mask radii = %+v, want %v", got, UniformRadii(6))
	}
	if got := s.Quads[7].Radii; got != ([4]float32{4, 6, 0, 0}) {
		t.Fatalf("2x rounded mask radii = %+v, want [4 6 0 0]", got)
	}
	if got := s.Quads[8]; got.Bounds != (Rect{0, 0, 10, 10}) || got.Radii[0] > 4.500501 || got.Radii[0] < 4.5 {
		t.Fatalf("pre-snap normalized rounded mask = %+v, want Bounds {0 0 10 10} and Radii <= 4.5005", got)
	}

	// Reset and reuse backing array of cmdPrivacy (hits cap(s.cmdPrivacy) >= n branch).
	s.Reset(200, 200, Color{})
	if s.HasRedaction() || s.HasHostPrivate() || s.PrivateDepth() != 0 || len(s.cmdPrivacy) != 0 {
		t.Fatal("Reset did not clear privacy state")
	}
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	if len(s.cmdPrivacy) != 0 {
		t.Fatal("public-only draws after Reset must keep len(cmdPrivacy) == 0")
	}
	s.BeginPrivate()
	s.AddQuad(Quad{Bounds: Rect{10, 0, 10, 10}, Fill: Color{A: 1}})
	s.EndPrivate()
	assertPrivacySync(t, &s)
	if !reflect.DeepEqual(s.cmdPrivacy, []cmdPrivacy{cmdPublic, cmdPrivateContent}) {
		t.Fatalf("reused cmdPrivacy = %v, want [0 1]", s.cmdPrivacy)
	}
}

func TestScenePrivateMarkRewindSetClipAndErrorUnwind(t *testing.T) {
	var s Scene
	s.Reset(200, 200, Color{})

	// 1. Empty BeginPrivate with only PushClip/PopClip stays 0-alloc and public.
	s.PushClip(Rect{0, 0, 150, 150})
	m0 := s.Mark()
	s.BeginPrivate()
	s.PushClip(Rect{10, 10, 80, 80}) // overwrites trailing CmdClip slot
	s.PopClip()
	s.EndPrivate()
	if s.HasRedaction() || len(s.cmdPrivacy) != 0 {
		t.Fatalf("clip-only private scope leaked privacy state: has=%v len=%d", s.HasRedaction(), len(s.cmdPrivacy))
	}
	s.Rewind(m0)
	assertPrivacySync(t, &s)

	// 2. Empty layer popOneLayer preserves live privateDepth (both directions).
	s.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
	s.BeginPrivate()
	s.PopLayer() // empty layer rewinds without resetting privateDepth
	if s.PrivateDepth() != 1 {
		t.Fatalf("empty layer pop reset live PrivateDepth = %d, want 1", s.PrivateDepth())
	}
	s.AddQuad(Quad{Bounds: Rect{5, 5, 10, 10}, Fill: Color{R: 1, A: 1}})
	if s.cmdPrivacyAt(len(s.Cmds)-1) != cmdPrivateContent {
		t.Fatal("quad after empty layer pop inside BeginPrivate lost cmdPrivateContent")
	}
	s.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
	s.EndPrivate()
	s.PopLayer() // empty layer must NOT revive privateDepth back to 1
	if s.PrivateDepth() != 0 {
		t.Fatalf("empty layer pop revived PrivateDepth = %d, want 0", s.PrivateDepth())
	}
	s.AddQuad(Quad{Bounds: Rect{20, 5, 10, 10}, Fill: Color{G: 1, A: 1}})
	if s.cmdPrivacyAt(len(s.Cmds)-1) != cmdPublic {
		t.Fatal("quad after EndPrivate + empty layer pop was wrongly tagged private")
	}

	// 3. ErrorBoundary-style unwind restores privateDepth, cmdPrivacy, and flags.
	s.Reset(200, 200, Color{})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
	mPub := s.Mark()
	s.BeginPrivate()
	s.AddQuad(Quad{Bounds: Rect{10, 0, 10, 10}, Fill: Color{G: 1, A: 1}})
	s.AddImage(Image{Bounds: Rect{20, 0, 10, 10}, Src: makeOpaqueTestRGBA(2, 2, 1, 2, 3), Key: 9, Opacity: 1, HostPrivate: true})
	// Simulate panic inside private subtree without calling EndPrivate.
	s.Rewind(mPub)
	assertPrivacySync(t, &s)
	if s.PrivateDepth() != 0 || s.HasRedaction() || s.HasHostPrivate() || len(s.cmdPrivacy) != 0 {
		t.Fatalf("rewind to public mark leaked state: depth=%d red=%v host=%v lenPriv=%d",
			s.PrivateDepth(), s.HasRedaction(), s.HasHostPrivate(), len(s.cmdPrivacy))
	}

	// 4. Rewind when prefix already has private commands retains prefix tags.
	s.BeginPrivate()
	s.AddQuad(Quad{Bounds: Rect{0, 20, 10, 10}, Fill: Color{R: 1, A: 1}})
	s.EndPrivate()
	mAfterPriv := s.Mark()
	s.BeginPrivate()
	s.AddPrivateMask(Rect{30, 20, 10, 10})
	s.Rewind(mAfterPriv)
	assertPrivacySync(t, &s)
	if !s.HasRedaction() || s.PrivateDepth() != 0 || len(s.cmdPrivacy) != len(s.Cmds) {
		t.Fatalf("rewind with private prefix corrupted state: has=%v depth=%d len=%d/%d",
			s.HasRedaction(), s.PrivateDepth(), len(s.cmdPrivacy), len(s.Cmds))
	}

	// 5. Automatic segment layer (> MaxClipMaskDepth) stays cmdPublic even inside BeginPrivate.
	s.Reset(200, 200, Color{})
	s.BeginPrivate()
	for i := range MaxClipMaskDepth + 2 {
		s.PushRoundedClip(Rect{float32(i), float32(i), 100, 100}, UniformRadii(4))
	}
	s.AddQuad(Quad{Bounds: Rect{40, 40, 10, 10}, Fill: Color{R: 1, A: 1}})
	for range MaxClipMaskDepth + 2 {
		s.PopClip()
	}
	s.EndPrivate()
	assertPrivacySync(t, &s)
	foundSeg := false
	for i, c := range s.Cmds {
		if c.Kind == CmdLayer && s.Layers[c.Start].segment {
			foundSeg = true
			if s.cmdPrivacyAt(i) != cmdPublic {
				t.Fatalf("automatic segment CmdLayer tagged %v, want cmdPublic", s.cmdPrivacyAt(i))
			}
		}
	}
	if !foundSeg {
		t.Fatal("expected automatic segment layer")
	}
}

func TestScenePrivateLayerElisionGuardAndSync(t *testing.T) {
	// 1. Private prefix + elidable public translucent layer across all 3 tryElideLayer paths.
	t.Run("ElidePublicLayersAfterPrivatePrefix", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		s.BeginPrivate()
		s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.EndPrivate()

		// Path A: trailing balanced PushClip/PopClip (truncateCmds) + opening clip == outer (spliceCmds(cmdAt, cmdAt+2)).
		s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{20, 0, 10, 10}, Fill: Color{G: 1, A: 1}})
		s.PushClip(Rect{20, 0, 50, 50})
		s.PopClip()
		s.PopLayer()
		assertPrivacySync(t, &s)
		if len(s.Layers) != 0 {
			t.Fatalf("Path A expected layer elision, got %d layers", len(s.Layers))
		}

		// Path B: tighter layer bounds (spliceCmds(cmdAt, cmdAt+1) + setClip(outer)).
		s.PushLayer(Layer{Bounds: Rect{40, 0, 30, 30}, Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{45, 5, 10, 10}, Fill: Color{B: 1, A: 1}})
		s.PopLayer()
		assertPrivacySync(t, &s)
		if len(s.Layers) != 0 {
			t.Fatalf("Path B expected layer elision, got %d layers", len(s.Layers))
		}

		// Path C: intermediate tighter clip inside layer (spliceCmds(cmdAt, cmdAt+1) + setClip(outer)).
		s.PushLayer(Layer{Bounds: Rect{0, 0, 200, 200}, Opacity: 0.5, Scale: 1})
		s.PushClip(Rect{80, 0, 30, 30})
		s.AddQuad(Quad{Bounds: Rect{85, 5, 10, 10}, Fill: Color{R: 1, G: 1, A: 1}})
		s.PopClip()
		s.PopLayer()
		assertPrivacySync(t, &s)
		if len(s.Layers) != 0 {
			t.Fatalf("Path C expected layer elision, got %d layers", len(s.Layers))
		}

		// Append private suffix and ensure Redacted omits prefix/suffix while keeping elided public quads.
		s.BeginPrivate()
		s.AddQuad(Quad{Bounds: Rect{120, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.EndPrivate()
		assertPrivacySync(t, &s)

		r := s.Redacted()
		if len(r.Quads) != 3 {
			t.Fatalf("Redacted kept %d quads, want 3 elided public quads", len(r.Quads))
		}
		for i, q := range r.Quads {
			if q.Fill.A != 0.5 {
				t.Fatalf("elided quad %d alpha = %v, want 0.5", i, q.Fill.A)
			}
		}
	})

	// 2. Refuse elision for private scope, private mask, and HostPrivate image.
	t.Run("RefuseElisionForPrivateAndHostPrivate", func(t *testing.T) {
		var s Scene
		s.Reset(200, 200, Color{})
		// Private scope active around layer.
		s.BeginPrivate()
		s.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
		s.AddQuad(Quad{Bounds: Rect{5, 5, 10, 10}, Fill: Color{R: 1, A: 1}})
		s.PopLayer()
		s.EndPrivate()
		if len(s.Layers) != 1 {
			t.Fatalf("private layer must not elide, got %d layers", len(s.Layers))
		}

		// Public layer containing an AddPrivateMask.
		s.PushLayer(Layer{Bounds: Rect{60, 0, 50, 50}, Opacity: 0.5, Scale: 1})
		s.AddPrivateMask(Rect{65, 5, 10, 10})
		s.PopLayer()
		if len(s.Layers) != 2 {
			t.Fatalf("layer with private mask must not elide, got %d layers", len(s.Layers))
		}

		// Public layer containing a HostPrivate image.
		s.PushLayer(Layer{Bounds: Rect{120, 0, 50, 50}, Opacity: 0.5, Scale: 1})
		s.AddImage(Image{Bounds: Rect{125, 5, 10, 10}, Src: makeOpaqueTestRGBA(4, 4, 255, 0, 0), Key: 42, Opacity: 1, HostPrivate: true})
		s.PopLayer()
		if len(s.Layers) != 3 {
			t.Fatalf("layer with HostPrivate image must not elide, got %d layers", len(s.Layers))
		}

		// Defense-in-depth: collectElidePrimitives also rejects HostPrivate directly.
		var sc Scene
		sc.Reset(100, 100, Color{})
		sc.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
		sc.Images = append(sc.Images, Image{Bounds: Rect{5, 5, 10, 10}, Src: makeOpaqueTestRGBA(2, 2, 1, 2, 3), Opacity: 1, HostPrivate: true})
		sc.extendRangeWithPrivacy(CmdImages, 0, 1, cmdPublic)
		var prims [maxElidePrimitives]elidePrim
		if _, ok := sc.collectElidePrimitives(sc.layerStack[0], Rect{0, 0, 50, 50}, &prims); ok {
			t.Fatal("collectElidePrimitives must reject HostPrivate image")
		}
		sc.PopLayer()
	})
}

func TestScenePrivateCopyFromExtractRangeAndClone(t *testing.T) {
	img := makeOpaqueTestRGBA(4, 4, 255, 0, 0)
	alphaMask := makeAlphaMask(4, 4, 200)

	// Build a rich source covering all 6 primitive types, nonuniform border,
	// rounded private mask, regular + transformed + segment layers, and >16 cmds
	// to hit the heap fallback in copyFrom.
	var src Scene
	src.Reset(300, 300, Color{})

	pPubStart := src.Pos()
	src.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
	src.AddBorderQuad(Quad{Bounds: Rect{12, 0, 10, 10}, Fill: Color{G: 1, A: 1}, BorderColor: Color{B: 1, A: 1}}, [4]float32{1, 2, 3, 4})
	src.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 65, Size: 12}, X: 25, Y: 10, Color: Color{A: 1}})
	src.AddGlyphs([]Glyph{{Key: GlyphKey{Face: 1, Glyph: 66, Size: 12}, X: 30, Y: 10, Color: Color{A: 1}}})
	src.AddShadow(Shadow{Bounds: Rect{35, 0, 10, 10}, Blur: 4, Color: Color{A: 0.5}})
	src.AddImage(Image{Bounds: Rect{50, 0, 10, 10}, Src: img, Key: 1, Opacity: 1})
	src.AddMask(Mask{X: 65, Y: 0, Src: alphaMask, Key: 10, Color: Color{R: 1, A: 1}})
	src.AddGradMask(GradMask{X: 75, Y: 0, Src: alphaMask, Key: 11, Opacity: 1, C0: Color{R: 1, A: 1}, C1: Color{B: 1, A: 1}})
	pPubEnd := src.Pos()

	// Direction 1: Public source -> Private destination must synthesize cmdPrivateContent.
	var dstPubToPriv Scene
	dstPubToPriv.Reset(300, 300, Color{})
	dstPubToPriv.BeginPrivate()
	dstPubToPriv.CopyFrom(&src, pPubStart, pPubEnd, 10, 10, 0.8)
	dstPubToPriv.EndPrivate()
	assertPrivacySync(t, &dstPubToPriv)
	rPubToPriv := dstPubToPriv.Redacted()
	if len(rPubToPriv.Quads) != 0 || len(rPubToPriv.Glyphs) != 0 || len(rPubToPriv.Shadows) != 0 ||
		len(rPubToPriv.Images) != 0 || len(rPubToPriv.Masks) != 0 || len(rPubToPriv.GradMasks) != 0 {
		t.Fatalf("public->private CopyFrom leaked primitives after Redacted: %+v", rPubToPriv)
	}

	// Build a private source with >16 commands, layers, segment layer, private mask, and HostPrivate.
	pPrivStart := src.Pos()
	src.BeginPrivate()
	src.AddPrivateRoundedMask(Rect{5, 30, 20, 20}, UniformRadii(5))
	src.PushLayer(Layer{Bounds: Rect{0, 25, 100, 50}, Opacity: 0.6, Scale: 1})
	src.AddQuad(Quad{Bounds: Rect{5, 30, 10, 10}, Fill: Color{R: 1, A: 1}})
	src.AddPrivateMask(Rect{5, 30, 10, 10})
	src.PopLayer()
	src.PushTransformedLayer(Layer{Bounds: Rect{0, 80, 40, 40}, Opacity: 0.8, Scale: 1}, LayerTransform{H: [9]float32{1, 0, 0, 0, 1, 0, 0, 0, 1}})
	src.AddQuad(Quad{Bounds: Rect{5, 85, 10, 10}, Fill: Color{G: 1, A: 1}})
	src.PopLayer()
	// >16 cmds to exercise copyFrom heap fallback + segment layer.
	for i := range 10 {
		src.PushClip(Rect{0, 0, float32(250 - i), 250})
		src.AddQuad(Quad{Bounds: Rect{float32(i * 5), 130, 4, 4}, Fill: Color{B: 1, A: 1}})
		src.PopClip()
	}
	for range MaxClipMaskDepth + 1 {
		src.PushRoundedClip(Rect{0, 0, 250, 250}, UniformRadii(2))
	}
	src.AddQuad(Quad{Bounds: Rect{10, 150, 8, 8}, Fill: Color{R: 1, A: 1}})
	for range MaxClipMaskDepth + 1 {
		src.PopClip()
	}
	src.AddImage(Image{Bounds: Rect{40, 150, 10, 10}, Src: img, Key: 77, Opacity: 1, HostPrivate: true})
	src.EndPrivate()
	pPrivEnd := src.Pos()

	// Direction 2: Private source -> Public destination, including clipped-out empty private layer
	// that triggers popOneLayer rewind without leaking privateDepth.
	var dstPrivToPub Scene
	dstPrivToPub.Reset(300, 300, Color{})
	dstPrivToPub.PushClip(Rect{0, 0, 10, 10}) // clips out private layer at y=25..120
	dstPrivToPub.CopyFrom(&src, pPrivStart, pPrivEnd, 0, 0, 1)
	dstPrivToPub.PopClip()
	if dstPrivToPub.PrivateDepth() != 0 {
		t.Fatalf("empty clipped private layer copy leaked PrivateDepth = %d, want 0", dstPrivToPub.PrivateDepth())
	}
	dstPrivToPub.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{G: 1, A: 1}})
	if dstPrivToPub.cmdPrivacyAt(len(dstPrivToPub.Cmds)-1) != cmdPublic {
		t.Fatal("public quad after clipped private layer copy was wrongly tagged private")
	}

	// Full unclipped private->public copy + alpha==0 ghost mask skip + alpha>0 rounded mask retention.
	var dstFull Scene
	dstFull.Reset(300, 300, Color{})
	dstFull.CopyFrom(&src, pPrivStart, pPrivEnd, 5, 5, 1)
	assertPrivacySync(t, &dstFull)
	if !dstFull.HasRedaction() || !dstFull.HasHostPrivate() || dstFull.PrivateDepth() != 0 {
		t.Fatalf("private->public CopyFrom lost flags: red=%v host=%v depth=%d",
			dstFull.HasRedaction(), dstFull.HasHostPrivate(), dstFull.PrivateDepth())
	}
	rFull := dstFull.Redacted()
	if len(rFull.Images) != 0 {
		t.Fatalf("Redacted retained %d images, want 0", len(rFull.Images))
	}
	foundRoundedMask := false
	for _, q := range rFull.Quads {
		if q.Radii == UniformRadii(5) && q.Fill == (Color{0, 0, 0, 1}) {
			foundRoundedMask = true
		}
	}
	if !foundRoundedMask {
		t.Fatal("CopyFrom lost rounded radii on materialized private mask")
	}

	// alpha == 0 with groups == 0 must skip top-level cmdPrivateMask (no phantom black quad).
	var srcMaskOnly Scene
	srcMaskOnly.Reset(100, 100, Color{})
	pm0 := srcMaskOnly.Pos()
	srcMaskOnly.AddPrivateMask(Rect{10, 10, 20, 20})
	pm1 := srcMaskOnly.Pos()

	var dstZeroAlpha Scene
	dstZeroAlpha.Reset(100, 100, Color{})
	dstZeroAlpha.CopyFrom(&srcMaskOnly, pm0, pm1, 0, 0, 0)
	if dstZeroAlpha.HasRedaction() || len(dstZeroAlpha.Quads) != 0 {
		t.Fatalf("alpha==0 top-level CopyFrom emitted phantom mask: quads=%d has=%v", len(dstZeroAlpha.Quads), dstZeroAlpha.HasRedaction())
	}

	// Direction 3: Private destination <- HostPrivate source synthesizes cmdPrivateContent|cmdHostPrivate.
	var srcHost Scene
	srcHost.Reset(100, 100, Color{})
	ph0 := srcHost.Pos()
	srcHost.AddImage(Image{Bounds: Rect{10, 10, 20, 20}, Src: img, Key: 88, Opacity: 1, HostPrivate: true})
	ph1 := srcHost.Pos()

	var dstPrivHost Scene
	dstPrivHost.Reset(100, 100, Color{})
	dstPrivHost.BeginPrivate()
	dstPrivHost.CopyFrom(&srcHost, ph0, ph1, 0, 0, 1)
	dstPrivHost.EndPrivate()
	foundHostImg := false
	for i, c := range dstPrivHost.Cmds {
		if c.Kind == CmdImages {
			foundHostImg = true
			if got := dstPrivHost.cmdPrivacyAt(i); got != (cmdPrivateContent | cmdHostPrivate) {
				t.Fatalf("priv dst <- host src tag = %v, want %v", got, cmdPrivateContent|cmdHostPrivate)
			}
		}
	}
	if !foundHostImg {
		t.Fatal("expected CmdImages in dstPrivHost")
	}
	for _, snap := range []*Scene{dstPrivHost.RedactHostPrivate(), dstPrivHost.Redacted()} {
		if len(snap.Images) != 0 || len(snap.Quads) != 1 || snap.Quads[0].Fill != (Color{0, 0, 0, 1}) {
			t.Fatalf("HostPrivate copy snapshot failed: imgs=%d quads=%+v", len(snap.Images), snap.Quads)
		}
	}

	// ExtractRange: public range with layer-end trailing clip clears cmdPrivacy to nil;
	// private range & HostPrivate range recompute flags; trailing clip truncated.
	var extSrc Scene
	extSrc.Reset(200, 200, Color{})
	ep0 := extSrc.Pos()
	extSrc.PushLayer(Layer{Bounds: Rect{0, 0, 50, 50}, Opacity: 0.5, Scale: 1})
	extSrc.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
	extSrc.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 5, Y: 15, Color: Color{A: 1}})
	extSrc.PopLayer() // leaves trailing CmdClip restored by PopLayer
	ep1 := extSrc.Pos()
	extSrc.BeginPrivate()
	extSrc.AddQuad(Quad{Bounds: Rect{20, 0, 10, 10}, Fill: Color{G: 1, A: 1}})
	extSrc.EndPrivate()
	ep2 := extSrc.Pos()
	extSrc.AddImage(Image{Bounds: Rect{40, 0, 10, 10}, Src: img, Key: 99, Opacity: 1, HostPrivate: true})
	ep3 := extSrc.Pos()

	extPub := extSrc.ExtractRange(ep0, ep1)
	if extPub.HasRedaction() || extPub.cmdPrivacy != nil {
		t.Fatalf("ExtractRange public kept privacy: has=%v priv=%v", extPub.HasRedaction(), extPub.cmdPrivacy)
	}
	extPriv := extSrc.ExtractRange(ep1, ep2)
	if !extPriv.HasRedaction() || extPriv.HasHostPrivate() {
		t.Fatalf("ExtractRange private flags wrong: has=%v host=%v", extPriv.HasRedaction(), extPriv.HasHostPrivate())
	}
	extHost := extSrc.ExtractRange(ep2, ep3)
	if !extHost.HasHostPrivate() || !extHost.HasRedaction() {
		t.Fatalf("ExtractRange host flags wrong: has=%v host=%v", extHost.HasRedaction(), extHost.HasHostPrivate())
	}

	// Clone deep-copies cmdPrivacy.
	cl := extPriv.Clone()
	extPriv.Reset(200, 200, Color{})
	if !cl.HasRedaction() || len(cl.cmdPrivacy) == 0 {
		t.Fatal("Clone shared cmdPrivacy with mutated original")
	}
}

func TestSceneRedactedStructureAndLegacyCompat(t *testing.T) {
	img := makeOpaqueTestRGBA(4, 4, 255, 0, 0)
	alphaMask := makeAlphaMask(4, 4, 255)

	// 1. 0-alloc fast path on public scene.
	var pub Scene
	pub.Reset(100, 100, Color{})
	pub.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}})
	if pub.Redacted() != &pub || pub.RedactHostPrivate() != &pub {
		t.Fatal("public scene must return self")
	}
	if allocs := testing.AllocsPerRun(50, func() { _ = pub.Redacted(); _ = pub.RedactHostPrivate() }); allocs != 0 {
		t.Fatalf("public fast path allocs = %v, want 0", allocs)
	}

	// 2. Legacy-only Quad.Redact preserves exact fast path, clones structural slices,
	// and zeroes privateDepth on snapshot isolation even with an unclosed empty BeginPrivate.
	var leg Scene
	leg.Reset(100, 100, Color{})
	leg.PushRoundedClip(Rect{0, 0, 80, 80}, UniformRadii(6))
	leg.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{G: 1, A: 0}, Redact: true})
	leg.PopClip()
	leg.BeginPrivate() // empty open scope: still legacy-only since no private commands recorded
	rLeg := leg.Redacted()
	if rLeg == &leg || !rLeg.Quads[0].Redact || rLeg.Quads[0].Fill.A != 1 || leg.Quads[0].Fill.A != 0 {
		t.Fatalf("legacy redact mismatch: orig=%+v red=%+v", leg.Quads, rLeg.Quads)
	}
	if rLeg.PrivateDepth() != 0 {
		t.Fatalf("legacy snapshot leaked PrivateDepth = %d, want 0", rLeg.PrivateDepth())
	}
	legClips := slices.Clone(rLeg.Clips)
	legCmds := slices.Clone(rLeg.Cmds)
	leg.Reset(10, 10, Color{})
	if !reflect.DeepEqual(rLeg.Clips, legClips) || !reflect.DeepEqual(rLeg.Cmds, legCmds) {
		t.Fatal("Reset on legacy Scene mutated redactLegacyOnly snapshot slices")
	}

	// 3. Full mixed scene testing all 6 primitive types, nonuniform borderEdges remapping,
	// private visible & zero-opacity layers, rounded private mask, and snapshot immutability.
	var s Scene
	s.Reset(200, 200, Color{})
	s.extractedOuterMaskPlusOne = 1
	s.PushRoundedClip(Rect{0, 0, 200, 200}, UniformRadii(8))
	s.AddBorderQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{R: 1, A: 1}}, [4]float32{1, 1, 1, 1})
	s.AddQuad(Quad{Bounds: Rect{12, 0, 10, 10}, Fill: Color{G: 1, A: 0}, Redact: true})
	s.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 25, Y: 10, Color: Color{A: 1}})
	s.AddShadow(Shadow{Bounds: Rect{35, 0, 10, 10}, Blur: 4, Color: Color{A: 0.5}})
	s.AddImage(Image{Bounds: Rect{50, 0, 10, 10}, Src: img, Key: 1, Opacity: 1})
	s.AddMask(Mask{X: 65, Y: 0, Src: alphaMask, Key: 1, Color: Color{A: 1}})
	s.AddGradMask(GradMask{X: 75, Y: 0, Src: alphaMask, Key: 2, Opacity: 1, C0: Color{A: 1}, C1: Color{A: 1}})

	s.BeginPrivate()
	s.PushLayer(Layer{Bounds: Rect{0, 20, 80, 40}, Opacity: 0.4, Scale: 1})
	s.AddPrivateRoundedMask(Rect{5, 25, 20, 20}, UniformRadii(4))
	s.AddBorderQuad(Quad{Bounds: Rect{5, 25, 20, 20}, Fill: Color{R: 1, A: 1}}, [4]float32{2, 2, 2, 2})
	s.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 2, Size: 12}, X: 10, Y: 35, Color: Color{A: 1}})
	s.AddShadow(Shadow{Bounds: Rect{5, 25, 20, 20}, Blur: 4, Color: Color{A: 0.5}})
	s.AddImage(Image{Bounds: Rect{30, 25, 10, 10}, Src: img, Key: 2, Opacity: 1})
	s.AddMask(Mask{X: 45, Y: 25, Src: alphaMask, Key: 3, Color: Color{A: 1}})
	s.AddGradMask(GradMask{X: 55, Y: 25, Src: alphaMask, Key: 4, Opacity: 1, C0: Color{A: 1}, C1: Color{A: 1}})
	s.PopLayer()
	// Zero-opacity private layer must remain Opacity 0 (not raised to 1).
	s.PushLayer(Layer{Bounds: Rect{0, 70, 20, 20}, Opacity: 0, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{2, 72, 10, 10}, Fill: Color{R: 1, A: 1}})
	s.PopLayer()
	s.EndPrivate()

	s.AddBorderQuad(Quad{Bounds: Rect{90, 0, 10, 10}, Fill: Color{B: 1, A: 1}}, [4]float32{3, 4, 5, 6})
	s.PopClip()

	r := s.Redacted()
	if r.extractedOuterMaskPlusOne != 1 {
		t.Fatalf("extractedOuterMaskPlusOne = %d, want 1", r.extractedOuterMaskPlusOne)
	}
	if len(r.Glyphs) != 1 || len(r.Shadows) != 1 || len(r.Images) != 1 || len(r.Masks) != 1 || len(r.GradMasks) != 1 {
		t.Fatalf("private primitives leaked: glyphs=%d shadows=%d images=%d masks=%d gradMasks=%d",
			len(r.Glyphs), len(r.Shadows), len(r.Images), len(r.Masks), len(r.GradMasks))
	}
	if r.Layers[0].Opacity != 1 {
		t.Fatalf("visible private layer Opacity = %v, want 1", r.Layers[0].Opacity)
	}
	if r.Layers[1].Opacity != 0 {
		t.Fatalf("zero-opacity private layer Opacity = %v, want 0", r.Layers[1].Opacity)
	}
	// Verify remapped borderEdges on last surviving public quad.
	lastQuadIdx := len(r.Quads) - 1
	gotW, ok := r.BorderWidths(lastQuadIdx)
	if !ok || gotW != ([4]float32{3, 4, 5, 6}) {
		t.Fatalf("remapped borderWidths[%d] = %v (%v), want [3 4 5 6]", lastQuadIdx, gotW, ok)
	}
	// Verify legacy public Redact quad was materialized and retained flag.
	if !r.Quads[1].Redact || r.Quads[1].Fill.A != 1 {
		t.Fatalf("legacy public quad in mixed scene = %+v", r.Quads[1])
	}
	// Verify materialized rounded private mask retained Radii.
	if r.Quads[2].Radii != UniformRadii(4) || r.Quads[2].Fill != (Color{0, 0, 0, 1}) {
		t.Fatalf("materialized rounded mask = %+v", r.Quads[2])
	}

	// Mutating / resetting source scene must NOT corrupt redacted snapshot slices.
	clipsBefore := slices.Clone(r.Clips)
	masksBefore := slices.Clone(r.ClipMasks)
	layersBefore := slices.Clone(r.Layers)
	s.Reset(10, 10, Color{})
	if !reflect.DeepEqual(r.Clips, clipsBefore) || !reflect.DeepEqual(r.ClipMasks, masksBefore) || !reflect.DeepEqual(r.Layers, layersBefore) {
		t.Fatal("Reset on source Scene mutated redacted snapshot slices")
	}

	// CmdPrivacyEqual full branch matrix.
	var a, b Scene
	a.Reset(50, 50, Color{})
	b.Reset(50, 50, Color{})
	a.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	b.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	if !a.CmdPrivacyEqual(&a) || !a.CmdPrivacyEqual(&b) {
		t.Fatal("identical public scenes must have equal CmdPrivacy")
	}
	b.BeginPrivate()
	b.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 10, Y: 10, Color: Color{A: 1}})
	b.EndPrivate()
	if a.CmdPrivacyEqual(&b) {
		t.Fatal("different Cmd lengths must not be equal")
	}
	a.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 10, Y: 10, Color: Color{A: 1}})
	if a.CmdPrivacyEqual(&b) {
		t.Fatal("same-length public vs private command must not be equal")
	}
	var c Scene
	c.Reset(50, 50, Color{})
	c.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{A: 1}})
	c.BeginPrivate()
	c.AddGlyph(Glyph{Key: GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 10, Y: 10, Color: Color{A: 1}})
	c.EndPrivate()
	if !b.CmdPrivacyEqual(&c) {
		t.Fatal("identical private scenes must have equal CmdPrivacy")
	}
}

func TestSceneHostPrivateRedactionAndCacheStrip(t *testing.T) {
	secretImg := makeOpaqueTestRGBA(8, 8, 255, 0, 0)
	pubImg := makeOpaqueTestRGBA(8, 8, 0, 255, 0)

	var s Scene
	s.Reset(200, 200, Color{})
	// Public quad + legacy Quad.Redact + public image + public HostPrivate image.
	s.AddQuad(Quad{Bounds: Rect{0, 0, 10, 10}, Fill: Color{B: 1, A: 1}})
	s.AddQuad(Quad{Bounds: Rect{12, 0, 10, 10}, Fill: Color{G: 1, A: 0}, Redact: true})
	s.AddImage(Image{Bounds: Rect{0, 20, 20, 20}, Src: pubImg, Key: 10, Version: 1, Opacity: 1})
	s.AddImage(Image{Bounds: Rect{30, 20, 20, 20}, Src: secretImg, Key: 77, Version: 1, Opacity: 1, HostPrivate: true})
	// Direct BeginPrivate -> AddImage(HostPrivate) -> EndPrivate WITHOUT AddPrivateMask!
	// Also includes a translucent private layer, a private mask, a private non-host image,
	// and a degenerate Opacity==0 HostPrivate image (injected directly into Images for guard coverage).
	s.BeginPrivate()
	s.PushLayer(Layer{Bounds: Rect{0, 50, 120, 50}, Opacity: 0.5, Scale: 1})
	s.AddImage(Image{Bounds: Rect{10, 55, 20, 20}, Src: secretImg, Key: 78, Version: 2, Opacity: 1, HostPrivate: true})
	s.AddImage(Image{Bounds: Rect{40, 55, 20, 20}, Src: pubImg, Key: 11, Version: 1, Opacity: 1})
	s.AddPrivateMask(Rect{70, 55, 20, 20})
	s.AddQuad(Quad{Bounds: Rect{70, 55, 20, 20}, Fill: Color{R: 1, A: 1}})
	s.PopLayer()
	s.EndPrivate()

	// Also inject a mixed CmdImages slot with a degenerate Opacity==0 HostPrivate entry
	// to verify the img.Opacity > 0 guard skips emitting a black quad for invisible entries.
	s.Images = append(s.Images, Image{Bounds: Rect{100, 100, 10, 10}, Src: secretImg, Key: 79, Opacity: 0, HostPrivate: true})
	s.extendRangeWithPrivacy(CmdImages, len(s.Images)-1, len(s.Images), cmdHostPrivate)

	// 1. RedactHostPrivate strips all HostPrivate images and preserves non-Host privacy tags.
	hp := s.RedactHostPrivate()
	if hp.HasHostPrivate() {
		t.Fatal("RedactHostPrivate must clear HasHostPrivate")
	}
	if !hp.HasRedaction() || !hp.hasPrivateCmds || !hp.hasRedact {
		t.Fatalf("RedactHostPrivate dropped non-Host privacy metadata: has=%v priv=%v leg=%v",
			hp.HasRedaction(), hp.hasPrivateCmds, hp.hasRedact)
	}
	if hp.Layers[0].Opacity != 0.5 {
		t.Fatalf("RedactHostPrivate altered private layer Opacity = %v, want 0.5", hp.Layers[0].Opacity)
	}
	for _, img := range hp.Images {
		if img.HostPrivate || img.Key == 77 || img.Key == 78 || img.Key == 79 {
			t.Fatalf("HostPrivate image leaked into RedactHostPrivate.Images: %+v", img)
		}
	}
	// Idempotent 0-alloc second call.
	if hp.RedactHostPrivate() != hp {
		t.Fatal("second RedactHostPrivate must return self")
	}
	if allocs := testing.AllocsPerRun(50, func() { _ = hp.RedactHostPrivate() }); allocs != 0 {
		t.Fatalf("second RedactHostPrivate allocs = %v, want 0", allocs)
	}

	// 2. Algebraic closure: s.RedactHostPrivate().Redacted() == s.Redacted() command-for-command!
	rDirect := s.Redacted()
	rChained := hp.Redacted()

	for _, r := range []*Scene{rDirect, rChained} {
		if r.HasHostPrivate() {
			t.Fatal("Redacted must clear HasHostPrivate")
		}
		if len(r.Images) != 1 || r.Images[0].Key != 10 {
			t.Fatalf("Redacted Images = %+v, want only public image Key=10", r.Images)
		}
		if r.Layers[0].Opacity != 1 {
			t.Fatalf("Redacted private layer Opacity = %v, want 1", r.Layers[0].Opacity)
		}
		// Must contain black quads for: public HostPrivate (30,20), nested unmasked HostPrivate (10,55),
		// and private mask (70,55). Invisible HostPrivate (100,100) must NOT emit a black quad.
		wantBlacks := []Rect{{30, 20, 20, 20}, {10, 55, 20, 20}, {70, 55, 20, 20}}
		var gotBlacks []Rect
		for _, q := range r.Quads {
			if q.Fill == (Color{0, 0, 0, 1}) && !q.Redact {
				gotBlacks = append(gotBlacks, q.Bounds)
			}
		}
		if !reflect.DeepEqual(gotBlacks, wantBlacks) {
			t.Fatalf("materialized black quads = %+v, want %+v", gotBlacks, wantBlacks)
		}
	}

	if !reflect.DeepEqual(rChained.Cmds, rDirect.Cmds) ||
		!reflect.DeepEqual(rChained.Quads, rDirect.Quads) ||
		!reflect.DeepEqual(rChained.Images, rDirect.Images) ||
		!reflect.DeepEqual(rChained.Layers, rDirect.Layers) ||
		!reflect.DeepEqual(rChained.Clips, rDirect.Clips) ||
		!reflect.DeepEqual(rChained.ClipMasks, rDirect.ClipMasks) ||
		!rChained.CmdPrivacyEqual(rDirect) {
		t.Fatalf("algebraic closure broken:\nchained Cmds=%+v Quads=%+v\ndirect  Cmds=%+v Quads=%+v",
			rChained.Cmds, rChained.Quads, rDirect.Cmds, rDirect.Quads)
	}
}
