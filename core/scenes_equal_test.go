package core

import (
	"image"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func makeTestRGBA(w, h int, seed byte) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = seed + byte(i)
	}
	return img
}

func makeTestAlpha(w, h int, seed byte) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = seed + byte(i)
	}
	return img
}

func makeRichScenePair() (*scene.Scene, *scene.Scene) {
	build := func() *scene.Scene {
		s := &scene.Scene{}
		s.Reset(200, 150, scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1})
		s.SetTransform(scene.Transform{Scale: 2, X: 4, Y: 6})
		s.Cmds = []scene.Cmd{{Kind: scene.CmdQuads, Start: 0, End: 1}}
		s.Quads = []scene.Quad{{
			Bounds:      scene.Rect{X: 1, Y: 2, W: 30, H: 40},
			Fill:        scene.Color{R: 0.5, G: 0.4, B: 0.3, A: 1},
			BorderColor: scene.Color{R: 0.2, G: 0.2, B: 0.2, A: 1},
			BorderWidth: 2,
			Radii:       [4]float32{1, 2, 3, 4},
			Redact:      false,
		}}
		s.Glyphs = []scene.Glyph{{
			Key:   scene.GlyphKey{Face: 1, Glyph: 65, Size: 16, SubX: 1, Tone: 2},
			X:     10,
			Y:     20,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		}}
		s.Shadows = []scene.Shadow{{
			Bounds: scene.Rect{X: 5, Y: 6, W: 20, H: 20},
			Radii:  [4]float32{2, 2, 2, 2},
			Blur:   4,
			Spread: 1,
			Color:  scene.Color{A: 0.5},
		}}
		s.Images = []scene.Image{{
			Bounds:      scene.Rect{X: 1, Y: 2, W: 16, H: 16},
			SrcRect:     scene.Rect{X: 0, Y: 0, W: 4, H: 4},
			Src:         makeTestRGBA(4, 4, 10),
			Key:         11,
			Version:     2,
			Radii:       [4]float32{1, 1, 1, 1},
			Affine:      [4]float32{1, 0, 0, 1},
			Opacity:     0.9,
			Filter:      scene.FilterLinear,
			HasAffine:   false,
			Host:        false,
			HostPrivate: false,
		}}
		s.Masks = []scene.Mask{{
			X:     3,
			Y:     4,
			Src:   makeTestAlpha(4, 4, 20),
			Key:   21,
			Color: scene.Color{R: 0.8, G: 0.1, B: 0.2, A: 1},
		}}
		s.GradMasks = []scene.GradMask{{
			X:       7,
			Y:       8,
			Src:     makeTestAlpha(4, 4, 30),
			Key:     31,
			T0:      0.1,
			GX:      0.02,
			GY:      0.03,
			Opacity: 0.8,
			C0:      scene.Color{R: 1, G: 0, B: 0, A: 1},
			C1:      scene.Color{R: 0, G: 0, B: 1, A: 1},
		}}
		s.Clips = []scene.Clip{{Rect: scene.Rect{X: 0, Y: 0, W: 100, H: 100}, MaskIndex: 0}}
		s.ClipMasks = []scene.ClipMask{{
			Rect:   scene.Rect{X: 0, Y: 0, W: 100, H: 100},
			Radii:  [4]float32{4, 4, 4, 4},
			Insets: [4]float32{1, 1, 1, 1},
			Parent: -1,
		}}
		s.Layers = []scene.Layer{{
			Bounds:           scene.Rect{X: 0, Y: 0, W: 50, H: 50},
			Opacity:          0.75,
			Scale:            1,
			Rotation:         0.25,
			Origin:           scene.Point{X: 25, Y: 25},
			TransformPlusOne: 1,
		}}
		s.LayerTransforms = []scene.LayerTransform{{
			H:              [9]float32{1, 0, 0, 0, 1, 0, 0, 0, 1},
			Perspective:    false,
			BackfaceHidden: false,
			FrontFacing:    true,
			Degenerate:     false,
		}}
		return s
	}
	return build(), build()
}

func TestScenesEqualFieldMutations(t *testing.T) {
	t.Parallel()

	if err := scenesEqual(nil, nil); err != nil {
		t.Fatalf("nil == nil failed: %v", err)
	}
	if err := scenesEqual(&scene.Scene{}, nil); err == nil {
		t.Fatal("non-nil vs nil must mismatch")
	}

	baseA, baseB := makeRichScenePair()
	if err := scenesEqual(baseA, baseB); err != nil {
		t.Fatalf("identical rich scenes must match: %v", err)
	}

	mutations := []struct {
		name   string
		mutate func(b *scene.Scene)
	}{
		{"width", func(b *scene.Scene) { b.Width++ }},
		{"height", func(b *scene.Scene) { b.Height++ }},
		{"clear", func(b *scene.Scene) { b.Clear.R = 0.9 }},
		{"transform_scale", func(b *scene.Scene) { b.SetTransform(scene.Transform{Scale: 3, X: 4, Y: 6}) }},
		{"transform_xy", func(b *scene.Scene) { b.SetTransform(scene.Transform{Scale: 2, X: 5, Y: 6}) }},
		{"cmds", func(b *scene.Scene) { b.Cmds[0].End = 2 }},
		{"quad_len", func(b *scene.Scene) { b.Quads = nil }},
		{"quad_bounds", func(b *scene.Scene) { b.Quads[0].Bounds.W = 31 }},
		{"quad_fill", func(b *scene.Scene) { b.Quads[0].Fill.G = 0.9 }},
		{"quad_border_color", func(b *scene.Scene) { b.Quads[0].BorderColor.A = 0.5 }},
		{"quad_border_width", func(b *scene.Scene) { b.Quads[0].BorderWidth = 3 }},
		{"quad_radii", func(b *scene.Scene) { b.Quads[0].Radii[2] = 9 }},
		{"quad_redact", func(b *scene.Scene) { b.Quads[0].Redact = true }},
		{"glyph_len", func(b *scene.Scene) { b.Glyphs = nil }},
		{"glyph_face", func(b *scene.Scene) { b.Glyphs[0].Key.Face = 2 }},
		{"glyph_id", func(b *scene.Scene) { b.Glyphs[0].Key.Glyph = 66 }},
		{"glyph_size", func(b *scene.Scene) { b.Glyphs[0].Key.Size = 18 }},
		{"glyph_subx", func(b *scene.Scene) { b.Glyphs[0].Key.SubX = 2 }},
		{"glyph_tone", func(b *scene.Scene) { b.Glyphs[0].Key.Tone = 3 }},
		{"glyph_xy", func(b *scene.Scene) { b.Glyphs[0].X = 11 }},
		{"glyph_color", func(b *scene.Scene) { b.Glyphs[0].Color.R = 0.5 }},
		{"shadow_len", func(b *scene.Scene) { b.Shadows = nil }},
		{"shadow_bounds", func(b *scene.Scene) { b.Shadows[0].Bounds.X = 9 }},
		{"shadow_radii", func(b *scene.Scene) { b.Shadows[0].Radii[0] = 5 }},
		{"shadow_blur", func(b *scene.Scene) { b.Shadows[0].Blur = 6 }},
		{"shadow_spread", func(b *scene.Scene) { b.Shadows[0].Spread = 2 }},
		{"shadow_color", func(b *scene.Scene) { b.Shadows[0].Color.A = 0.2 }},
		{"image_len", func(b *scene.Scene) { b.Images = nil }},
		{"image_bounds", func(b *scene.Scene) { b.Images[0].Bounds.W = 17 }},
		{"image_srcrect", func(b *scene.Scene) { b.Images[0].SrcRect.W = 3 }},
		{"image_key", func(b *scene.Scene) { b.Images[0].Key = 12 }},
		{"image_version", func(b *scene.Scene) { b.Images[0].Version = 3 }},
		{"image_radii", func(b *scene.Scene) { b.Images[0].Radii[1] = 2 }},
		{"image_affine", func(b *scene.Scene) { b.Images[0].Affine[1] = 0.5 }},
		{"image_opacity", func(b *scene.Scene) { b.Images[0].Opacity = 0.5 }},
		{"image_filter", func(b *scene.Scene) { b.Images[0].Filter = scene.FilterNearest }},
		{"image_has_affine", func(b *scene.Scene) { b.Images[0].HasAffine = true }},
		{"image_host", func(b *scene.Scene) { b.Images[0].Host = true }},
		{"image_host_private", func(b *scene.Scene) { b.Images[0].HostPrivate = true }},
		{"image_pixel_content", func(b *scene.Scene) { b.Images[0].Src.Pix[0] ^= 0xff }},
		{"image_one_side_nil", func(b *scene.Scene) { b.Images[0].Src = nil }},
		{"mask_len", func(b *scene.Scene) { b.Masks = nil }},
		{"mask_xy", func(b *scene.Scene) { b.Masks[0].Y = 5 }},
		{"mask_key", func(b *scene.Scene) { b.Masks[0].Key = 22 }},
		{"mask_color", func(b *scene.Scene) { b.Masks[0].Color.R = 0.1 }},
		{"mask_pixels", func(b *scene.Scene) { b.Masks[0].Src.Pix[0] ^= 0xff }},
		{"mask_one_side_nil", func(b *scene.Scene) { b.Masks[0].Src = nil }},
		{"gradmask_len", func(b *scene.Scene) { b.GradMasks = nil }},
		{"gradmask_xy", func(b *scene.Scene) { b.GradMasks[0].X = 9 }},
		{"gradmask_key", func(b *scene.Scene) { b.GradMasks[0].Key = 32 }},
		{"gradmask_t0", func(b *scene.Scene) { b.GradMasks[0].T0 = 0.2 }},
		{"gradmask_gx", func(b *scene.Scene) { b.GradMasks[0].GX = 0.05 }},
		{"gradmask_gy", func(b *scene.Scene) { b.GradMasks[0].GY = 0.05 }},
		{"gradmask_opacity", func(b *scene.Scene) { b.GradMasks[0].Opacity = 0.5 }},
		{"gradmask_c0", func(b *scene.Scene) { b.GradMasks[0].C0.R = 0.5 }},
		{"gradmask_c1", func(b *scene.Scene) { b.GradMasks[0].C1.B = 0.5 }},
		{"gradmask_pixels", func(b *scene.Scene) { b.GradMasks[0].Src.Pix[0] ^= 0xff }},
		{"clip_len", func(b *scene.Scene) { b.Clips = nil }},
		{"clip_rect", func(b *scene.Scene) { b.Clips[0].Rect.W = 99 }},
		{"clip_mask_idx", func(b *scene.Scene) { b.Clips[0].MaskIndex = -1 }},
		{"clipmask_len", func(b *scene.Scene) { b.ClipMasks = nil }},
		{"clipmask_rect", func(b *scene.Scene) { b.ClipMasks[0].Rect.H = 99 }},
		{"clipmask_radii", func(b *scene.Scene) { b.ClipMasks[0].Radii[3] = 8 }},
		{"clipmask_insets", func(b *scene.Scene) { b.ClipMasks[0].Insets[0] = 2 }},
		{"clipmask_parent", func(b *scene.Scene) { b.ClipMasks[0].Parent = 0 }},
		{"layer_len", func(b *scene.Scene) { b.Layers = nil }},
		{"layer_bounds", func(b *scene.Scene) { b.Layers[0].Bounds.W = 51 }},
		{"layer_opacity", func(b *scene.Scene) { b.Layers[0].Opacity = 0.5 }},
		{"layer_scale", func(b *scene.Scene) { b.Layers[0].Scale = 2 }},
		{"layer_rotation", func(b *scene.Scene) { b.Layers[0].Rotation = 0.5 }},
		{"layer_origin", func(b *scene.Scene) { b.Layers[0].Origin.X = 10 }},
		{"layer_transform_plus_one", func(b *scene.Scene) { b.Layers[0].TransformPlusOne = 0 }},
		{"layer_transform_len", func(b *scene.Scene) { b.LayerTransforms = nil }},
		{"layer_transform_h", func(b *scene.Scene) { b.LayerTransforms[0].H[4] = 2 }},
		{"layer_transform_perspective", func(b *scene.Scene) { b.LayerTransforms[0].Perspective = true }},
		{"layer_transform_backface", func(b *scene.Scene) { b.LayerTransforms[0].BackfaceHidden = true }},
		{"layer_transform_frontfacing", func(b *scene.Scene) { b.LayerTransforms[0].FrontFacing = false }},
		{"layer_transform_degenerate", func(b *scene.Scene) { b.LayerTransforms[0].Degenerate = true }},
	}

	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, b := makeRichScenePair()
			tc.mutate(b)
			if err := scenesEqual(a, b); err == nil {
				t.Fatalf("mutation %q was not detected by scenesEqual", tc.name)
			}
		})
	}
}

func TestScenesEqualPrivateSceneFlagsAndFloatEdges(t *testing.T) {
	t.Parallel()

	// 1. Scene.HasRedaction() mismatch (even with identical empty Quads slice).
	var s1, s2 scene.Scene
	s1.Reset(100, 100, scene.Color{A: 1})
	s2.Reset(100, 100, scene.Color{A: 1})
	s1.AddQuad(scene.Quad{Bounds: scene.Rect{W: 10, H: 10}, Redact: true})
	s1.Quads = nil
	s1.Cmds = nil
	if !s1.HasRedaction() || s2.HasRedaction() {
		t.Fatalf("expected s1.HasRedaction()=true s2=false")
	}
	if err := scenesEqual(&s1, &s2); err == nil {
		t.Fatal("scenesEqual must detect HasRedaction() mismatch")
	}

	// 2. Layer.IsClipSegment() mismatch.
	var segScene, plainScene scene.Scene
	segScene.Reset(200, 200, scene.Color{})
	for i := range scene.MaxClipMaskDepth + 1 {
		off := float32(i)
		segScene.PushRoundedClip(scene.Rect{X: off, Y: off, W: 100, H: 100}, scene.UniformRadii(4))
	}
	segScene.AddQuad(scene.Quad{Bounds: scene.Rect{X: 40, Y: 40, W: 10, H: 10}, Fill: scene.Color{A: 1}})
	for range scene.MaxClipMaskDepth + 1 {
		segScene.PopClip()
	}
	plainScene = *segScene.Clone()
	segIdx := -1
	for i, l := range segScene.Layers {
		if l.IsClipSegment() {
			segIdx = i
			break
		}
	}
	if segIdx < 0 {
		t.Fatal("expected segment layer")
	}
	// Replace segment layer with an identical-public-field non-segment Layer.
	segLayer := segScene.Layers[segIdx]
	plainScene.Layers[segIdx] = scene.Layer{
		Bounds:           segLayer.Bounds,
		Opacity:          segLayer.Opacity,
		Scale:            segLayer.Scale,
		Rotation:         segLayer.Rotation,
		Origin:           segLayer.Origin,
		TransformPlusOne: segLayer.TransformPlusOne,
	}
	if err := scenesEqual(&segScene, &plainScene); err == nil {
		t.Fatal("scenesEqual must detect Layer.IsClipSegment() mismatch")
	}

	// 3. -0.0 == +0.0 and NaN == NaN in Clear, Transform, and payload fields.
	negZero := float32(math.Copysign(0, -1))
	nan32 := float32(math.NaN())
	a, b := &scene.Scene{}, &scene.Scene{}
	a.Reset(10, 10, scene.Color{R: negZero, G: nan32, A: 1})
	b.Reset(10, 10, scene.Color{R: 0, G: nan32, A: 1})
	a.SetTransform(scene.Transform{Scale: 1, X: negZero, Y: nan32})
	b.SetTransform(scene.Transform{Scale: 1, X: 0, Y: nan32})
	if err := scenesEqual(a, b); err != nil {
		t.Fatalf("-0.0/+0.0 and NaN in Clear/Transform must compare equal: %v", err)
	}
}

func TestScenesEqualPixelEdgeCases(t *testing.T) {
	t.Parallel()

	// 1. Both Image.Src == nil: Key != 0 with matching Key/Version matches; Key == 0 mismatches.
	a, b := &scene.Scene{}, &scene.Scene{}
	a.Images = []scene.Image{{Key: 5, Version: 9, Opacity: 1}}
	b.Images = []scene.Image{{Key: 5, Version: 9, Opacity: 1}}
	if err := scenesEqual(a, b); err != nil {
		t.Fatalf("both nil Src with matching non-zero Key/Version must match: %v", err)
	}
	a.Images[0].Key, b.Images[0].Key = 0, 0
	if err := scenesEqual(a, b); err == nil {
		t.Fatal("both nil Src with Key == 0 must mismatch")
	}

	// 2. Both Mask.Src == nil mismatches (only Image permits cached nil Src).
	ma, mb := &scene.Scene{}, &scene.Scene{}
	ma.Masks = []scene.Mask{{Key: 7}}
	mb.Masks = []scene.Mask{{Key: 7}}
	if err := scenesEqual(ma, mb); err == nil {
		t.Fatal("both nil Mask.Src must mismatch")
	}

	// 3. Zero-area RGBA and Alpha must compare equal without slicing panic.
	za, zb := &scene.Scene{}, &scene.Scene{}
	emptyRect := image.Rect(10, 10, 10, 10)
	za.Images = []scene.Image{{Src: &image.RGBA{Rect: emptyRect}, Key: 1}}
	zb.Images = []scene.Image{{Src: &image.RGBA{Rect: emptyRect}, Key: 1}}
	za.Masks = []scene.Mask{{Src: &image.Alpha{Rect: emptyRect}, Key: 2}}
	zb.Masks = []scene.Mask{{Src: &image.Alpha{Rect: emptyRect}, Key: 2}}
	if err := scenesEqual(za, zb); err != nil {
		t.Fatalf("zero-area RGBA/Alpha must compare equal safely: %v", err)
	}

	// 4. Malformed short Pix / negative Stride / insufficient Stride return mismatch without panic.
	badRGBA := []*image.RGBA{
		{Rect: image.Rect(0, 0, 4, 4), Stride: 16, Pix: make([]byte, 8)},   // short Pix
		{Rect: image.Rect(0, 0, 4, 4), Stride: 8, Pix: make([]byte, 64)},   // Stride < rowBytes
		{Rect: image.Rect(0, 0, 4, 4), Stride: -16, Pix: make([]byte, 64)}, // negative Stride
	}
	goodRGBA := makeTestRGBA(4, 4, 1)
	for i, bad := range badRGBA {
		sa := &scene.Scene{Images: []scene.Image{{Src: bad, Key: 1}}}
		sb := &scene.Scene{Images: []scene.Image{{Src: goodRGBA, Key: 1}}}
		if err := scenesEqual(sa, sb); err == nil {
			t.Fatalf("malformed RGBA[%d] must mismatch without panic", i)
		}
	}
	badAlpha := []*image.Alpha{
		{Rect: image.Rect(0, 0, 4, 4), Stride: 4, Pix: make([]byte, 2)},
		{Rect: image.Rect(0, 0, 4, 4), Stride: 2, Pix: make([]byte, 16)},
		{Rect: image.Rect(0, 0, 4, 4), Stride: -4, Pix: make([]byte, 16)},
	}
	goodAlpha := makeTestAlpha(4, 4, 1)
	for i, bad := range badAlpha {
		sa := &scene.Scene{Masks: []scene.Mask{{Src: bad, Key: 1}}}
		sb := &scene.Scene{Masks: []scene.Mask{{Src: goodAlpha, Key: 1}}}
		if err := scenesEqual(sa, sb); err == nil {
			t.Fatalf("malformed Alpha[%d] must mismatch without panic", i)
		}
	}

	// 5. Non-compact Stride SubImage with dirty trailing row padding must compare equal on active pixels.
	parentA := image.NewAlpha(image.Rect(0, 0, 8, 4))
	parentB := image.NewAlpha(image.Rect(0, 0, 8, 4))
	for y := range 4 {
		for x := range 8 {
			if x >= 2 && x < 5 && y >= 1 && y < 3 {
				parentA.SetAlpha(x, y, parentA.AlphaAt(x, y))
				v := byte(40 + y*10 + x)
				parentA.Pix[parentA.PixOffset(x, y)] = v
				parentB.Pix[parentB.PixOffset(x, y)] = v
			} else {
				// Distinct dirty padding outside sub-image bounds.
				parentA.Pix[parentA.PixOffset(x, y)] = 0xAA
				parentB.Pix[parentB.PixOffset(x, y)] = 0x55
			}
		}
	}
	subA := parentA.SubImage(image.Rect(2, 1, 5, 3)).(*image.Alpha)
	subB := parentB.SubImage(image.Rect(2, 1, 5, 3)).(*image.Alpha)
	sa := &scene.Scene{
		Masks:     []scene.Mask{{Src: subA, Key: 9}},
		GradMasks: []scene.GradMask{{Src: subA, Key: 9}},
	}
	sb := &scene.Scene{
		Masks:     []scene.Mask{{Src: subB, Key: 9}},
		GradMasks: []scene.GradMask{{Src: subB, Key: 9}},
	}
	if err := scenesEqual(sa, sb); err != nil {
		t.Fatalf("non-compact SubImage with differing trailing padding must match: %v", err)
	}
	// Mutating an active pixel inside SubImage must mismatch.
	subB.Pix[subB.PixOffset(3, 2)] ^= 0xff
	if err := scenesEqual(sa, sb); err == nil {
		t.Fatal("mutating active SubImage pixel must mismatch")
	}

	// 6. Rect mismatch on RGBA and Alpha.
	r1 := &scene.Scene{Images: []scene.Image{{Src: makeTestRGBA(2, 2, 1), Key: 1}}}
	r2 := &scene.Scene{Images: []scene.Image{{Src: makeTestRGBA(3, 2, 1), Key: 1}}}
	if err := scenesEqual(r1, r2); err == nil {
		t.Fatal("RGBA rect mismatch must fail")
	}
	a1 := &scene.Scene{Masks: []scene.Mask{{Src: makeTestAlpha(2, 2, 1), Key: 1}}}
	a2 := &scene.Scene{Masks: []scene.Mask{{Src: makeTestAlpha(3, 2, 1), Key: 1}}}
	if err := scenesEqual(a1, a2); err == nil {
		t.Fatal("Alpha rect mismatch must fail")
	}

	// 7. P2-3: Oversized width (w > math.MaxInt/4) and int64 multiplication overflow (h-1)*stride must fail safely without panic.
	hugeW := math.MaxInt/4 + 1
	hugeRGBA := &image.RGBA{Rect: image.Rect(0, 0, hugeW, 2), Stride: math.MaxInt, Pix: make([]byte, 16)}
	if err := scenesEqual(
		&scene.Scene{Images: []scene.Image{{Src: hugeRGBA, Key: 1}}},
		&scene.Scene{Images: []scene.Image{{Src: hugeRGBA, Key: 1}}},
	); err == nil {
		t.Fatal("oversized RGBA width (w > math.MaxInt/4) must mismatch safely")
	}
	overflowRGBA := &image.RGBA{Rect: image.Rect(0, 0, 2, math.MaxInt), Stride: math.MaxInt, Pix: make([]byte, 64)}
	if err := scenesEqual(
		&scene.Scene{Images: []scene.Image{{Src: overflowRGBA, Key: 1}}},
		&scene.Scene{Images: []scene.Image{{Src: overflowRGBA, Key: 1}}},
	); err == nil {
		t.Fatal("RGBA with int64 (h-1)*stride overflow must mismatch safely")
	}
	overflowAlpha := &image.Alpha{Rect: image.Rect(0, 0, 2, math.MaxInt), Stride: math.MaxInt, Pix: make([]byte, 64)}
	if err := scenesEqual(
		&scene.Scene{Masks: []scene.Mask{{Src: overflowAlpha, Key: 1}}},
		&scene.Scene{Masks: []scene.Mask{{Src: overflowAlpha, Key: 1}}},
	); err == nil {
		t.Fatal("Alpha with int64 (h-1)*stride overflow must mismatch safely")
	}
	if pixelBackingValid(16, 8, 10, 1, 8) {
		t.Fatal("pixelBackingValid must reject firstOff+rowBytes > pixLen")
	}
}
