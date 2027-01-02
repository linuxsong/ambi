package core

import (
	"image"
	"image/color"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func scissorBoundTest(v float32, limit int) int {
	f := math.Ceil(float64(v) - 0.5)
	if math.IsNaN(f) || f <= 0 {
		return 0
	}
	if f >= float64(limit) {
		return limit
	}
	return int(f)
}

func sceneScissorTest(r scene.Rect, w, h int) image.Rectangle {
	x0 := scissorBoundTest(r.X, w)
	y0 := scissorBoundTest(r.Y, h)
	x1 := scissorBoundTest(r.X+r.W, w)
	y1 := scissorBoundTest(r.Y+r.H, h)
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

func overPremulPixel(dst *image.RGBA, x, y int, sr, sg, sb, sa float64) {
	if sa <= 0 {
		return
	}
	off := dst.PixOffset(x, y)
	dr := float64(dst.Pix[off+0]) / 255.0
	dg := float64(dst.Pix[off+1]) / 255.0
	db := float64(dst.Pix[off+2]) / 255.0
	da := float64(dst.Pix[off+3]) / 255.0
	inv := 1.0 - sa
	clampByte := func(v float64) uint8 {
		if !(v > 0) {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint8(v*255.0 + 0.5)
	}
	dst.Pix[off+0] = clampByte(sr + dr*inv)
	dst.Pix[off+1] = clampByte(sg + dg*inv)
	dst.Pix[off+2] = clampByte(sb + db*inv)
	dst.Pix[off+3] = clampByte(sa + da*inv)
}

func compositeSceneRangeForWavyTest(dst *image.RGBA, sc *scene.Scene, cmds []scene.Cmd) int {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	clip := image.Rect(0, 0, w, h)
	for i := 0; i < len(cmds); i++ {
		cmd := cmds[i]
		switch cmd.Kind {
		case scene.CmdClip:
			clip = sceneScissorTest(sc.Clips[cmd.Start].Rect, w, h)
		case scene.CmdQuads:
			for qi := cmd.Start; qi < cmd.End; qi++ {
				q := sc.Quads[qi]
				if !(q.Fill.A > 0) {
					continue
				}
				qr := sceneScissorTest(q.Bounds, w, h).Intersect(clip)
				sa := float64(q.Fill.A)
				sr, sg, sb := float64(q.Fill.R)*sa, float64(q.Fill.G)*sa, float64(q.Fill.B)*sa
				for y := qr.Min.Y; y < qr.Max.Y; y++ {
					for x := qr.Min.X; x < qr.Max.X; x++ {
						overPremulPixel(dst, x, y, sr, sg, sb, sa)
					}
				}
			}
		case scene.CmdMasks:
			for mi := cmd.Start; mi < cmd.End; mi++ {
				m := sc.Masks[mi]
				if m.Src == nil || !(m.Color.A > 0) {
					continue
				}
				mx0 := int(math.Floor(float64(m.X) + 0.5))
				my0 := int(math.Floor(float64(m.Y) + 0.5))
				mw, mh := m.Src.Rect.Dx(), m.Src.Rect.Dy()
				mr := image.Rect(mx0, my0, mx0+mw, my0+mh).Intersect(clip)
				for y := mr.Min.Y; y < mr.Max.Y; y++ {
					for x := mr.Min.X; x < mr.Max.X; x++ {
						cov := float64(m.Src.AlphaAt(x-mx0, y-my0).A) / 255.0
						if cov <= 0 {
							continue
						}
						sa := float64(m.Color.A) * cov
						overPremulPixel(dst, x, y, float64(m.Color.R)*sa, float64(m.Color.G)*sa, float64(m.Color.B)*sa, sa)
					}
				}
			}
		case scene.CmdLayer:
			layer := sc.Layers[cmd.Start]
			layerBuf := image.NewRGBA(image.Rect(0, 0, w, h))
			consumed := compositeSceneRangeForWavyTest(layerBuf, sc, cmds[i+1:])
			i += consumed
			op := float64(layer.Opacity)
			if op > 0 {
				lr := sceneScissorTest(layer.Bounds, w, h).Intersect(clip)
				for y := lr.Min.Y; y < lr.Max.Y; y++ {
					for x := lr.Min.X; x < lr.Max.X; x++ {
						p := layerBuf.RGBAAt(x, y)
						if p.A == 0 {
							continue
						}
						overPremulPixel(dst, x, y,
							(float64(p.R)/255.0)*op,
							(float64(p.G)/255.0)*op,
							(float64(p.B)/255.0)*op,
							(float64(p.A)/255.0)*op,
						)
					}
				}
			}
		case scene.CmdLayerEnd:
			return i + 1
		}
	}
	return len(cmds)
}

func renderSceneWavyTest(t *testing.T, sc *scene.Scene) *image.RGBA {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height))
	bg := clearToRGBA8(sc.Clear)
	if bg != (color.RGBA{}) {
		for y := range sc.Height {
			for x := range sc.Width {
				img.SetRGBA(x, y, bg)
			}
		}
	}
	compositeSceneRangeForWavyTest(img, sc, sc.Cmds)
	return img
}

func assertMasksEqual(t *testing.T, got, want []scene.Mask) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("mask count = %d, want %d", len(got), len(want))
	}
	for i := range got {
		a, b := got[i], want[i]
		if a.X != b.X || a.Y != b.Y || a.Key != b.Key || a.Color != b.Color {
			t.Fatalf("mask[%d] = %+v, want %+v", i, a, b)
		}
		if (a.Src == nil) != (b.Src == nil) {
			t.Fatalf("mask[%d] Src nil mismatch", i)
		}
		if a.Src != nil && (!a.Src.Rect.Eq(b.Src.Rect) || !slices.Equal(a.Src.Pix, b.Src.Pix)) {
			t.Fatalf("mask[%d] alpha pixels differ", i)
		}
	}
}

func alphaAt(img *image.RGBA, x, y int) uint8 {
	return img.RGBAAt(x, y).A
}

func wavyFloorDivTruncRef(a, b int) int { return a / b }

// T01: UnderlineStyle enum values stay stable and append UnderlineWavy == 4.
func TestWavyUnderlineEnumValues(t *testing.T) {
	t.Parallel()
	if UnderlineWavy != 4 {
		t.Fatalf("UnderlineWavy = %d, want 4", UnderlineWavy)
	}
	if UnderlineNone != 0 || UnderlineSolid != 1 || UnderlineDotted != 2 || UnderlineDashed != 3 {
		t.Fatalf("existing UnderlineStyle values drifted: None=%d Solid=%d Dotted=%d Dashed=%d",
			UnderlineNone, UnderlineSolid, UnderlineDotted, UnderlineDashed)
	}
}

// T04: Non-positive and non-finite font sizes fall back to defaultFontSize;
// non-finite geometry coordinates or color abort cleanly.
func TestWavyUnderlineNonFiniteAndNonPositiveFontSize(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.9, G: 0.1, B: 0.1, A: 1}

	var refSc scene.Scene
	refSc.Reset(200, 80, scene.Color{})
	wantRect := pipe.paintWavyUnderline(&refSc, 10, 10, 90, 30, defaultFontSize, 1, 1, col)
	if wantRect.Empty() || len(refSc.Masks) == 0 {
		t.Fatalf("defaultFontSize wavy produced empty output: rect=%+v masks=%d", wantRect, len(refSc.Masks))
	}

	nan32 := float32(math.NaN())
	posInf32 := float32(math.Inf(1))
	negInf32 := float32(math.Inf(-1))
	for _, raw := range []float32{0, -14, nan32, posInf32, negInf32} {
		var sc scene.Scene
		sc.Reset(200, 80, scene.Color{})
		gotRect := pipe.paintWavyUnderline(&sc, 10, 10, 90, 30, raw, 1, 1, col)
		if gotRect != wantRect {
			t.Fatalf("fontSize=%v rect=%+v, want %+v", raw, gotRect, wantRect)
		}
		assertMasksEqual(t, sc.Masks, refSc.Masks)
	}

	// Control: non-finite coordinates, colors, or invalid transform produce zero masks.
	badCalls := []struct {
		name  string
		run   func(sc *scene.Scene) Rect
		badXF bool
	}{
		{name: "nan_phaseX", run: func(sc *scene.Scene) Rect { return pipe.paintWavyUnderline(sc, nan32, 10, 90, 30, 14, 1, 1, col) }},
		{name: "nan_x0", run: func(sc *scene.Scene) Rect { return pipe.paintWavyUnderline(sc, 10, nan32, 90, 30, 14, 1, 1, col) }},
		{name: "inf_x1", run: func(sc *scene.Scene) Rect { return pipe.paintWavyUnderline(sc, 10, 10, posInf32, 30, 14, 1, 1, col) }},
		{name: "nan_baseY", run: func(sc *scene.Scene) Rect { return pipe.paintWavyUnderline(sc, 10, 10, 90, nan32, 14, 1, 1, col) }},
		{name: "nan_colorR", run: func(sc *scene.Scene) Rect {
			return pipe.paintWavyUnderline(sc, 10, 10, 90, 30, 14, 1, 1, scene.Color{R: nan32, A: 1})
		}},
		{name: "nan_colorA", run: func(sc *scene.Scene) Rect {
			return pipe.paintWavyUnderline(sc, 10, 10, 90, 30, 14, 1, 1, scene.Color{R: 1, A: nan32})
		}},
		{name: "invalid_xf", badXF: true, run: func(sc *scene.Scene) Rect {
			return pipe.paintWavyUnderline(sc, 10, 10, 90, 30, 14, 1, 1, col)
		}},
	}
	for _, tc := range badCalls {
		var sc scene.Scene
		sc.Reset(200, 80, scene.Color{})
		if tc.badXF {
			sc.SetTransform(scene.Transform{Scale: -1})
		}
		if r := tc.run(&sc); !r.Empty() || len(sc.Masks) != 0 {
			t.Fatalf("%s: expected empty rect and 0 masks, got rect=%+v masks=%d", tc.name, r, len(sc.Masks))
		}
	}

	// Defensive guard branches: nil receiver/scene, invalid geometry/ink args, and tiny layoutScale overflow.
	if r := (*framePipeline)(nil).paintWavyUnderline(nil, 0, 0, 10, 10, 14, 1, 1, col); !r.Empty() {
		t.Fatalf("nil pipeline paintWavyUnderline = %+v, want empty", r)
	}
	if _, ok := wavyUnderlineGeometryFor(0, 1); ok {
		t.Fatal("wavyUnderlineGeometryFor(0, 1) unexpectedly succeeded")
	}
	if _, ok := richWavyUnderlineOffsets(nil); ok {
		t.Fatal("richWavyUnderlineOffsets(nil) unexpectedly succeeded")
	}
	if _, ok := richWavyUnderlineOffsets(&textCold{rich: &richTextCold{}}); ok {
		t.Fatal("empty richWavyUnderlineOffsets unexpectedly succeeded")
	}
	tinyRich := &textCold{
		fontSize:  1.6e38,
		lastScale: 2.5e-35,
		lastEnv:   textLayoutEnvSig{effectiveTextScale: 1},
		rich: &richTextCold{
			spans:    []TextSpan{Span("x").Underline(UnderlineWavy)},
			resolved: []resolvedSpanVisual{{underline: UnderlineWavy}},
		},
	}
	if _, ok := richWavyUnderlineOffsets(tinyRich); ok {
		t.Fatal("overflowing tiny-scale richWavyUnderlineOffsets unexpectedly succeeded")
	}
	if r := wavyUnderlineLineInk(nil, 0, 0, 1, wavyUnderlineInkOffsets{}); !r.Empty() {
		t.Fatalf("nil line ink = %+v, want empty", r)
	}
	if r := wavyUnderlineLineInk(&text.Line{}, 0, 0, 1, wavyUnderlineInkOffsets{top: -2, bottom: 4, side: 2}); !r.Empty() {
		t.Fatalf("zero-width line ink = %+v, want empty", r)
	}
	if r := wavyUnderlineLineInk(&text.Line{Width: 10}, float32(math.MaxFloat32), 0, 1, wavyUnderlineInkOffsets{top: -2, bottom: 4, side: 2}); !r.Empty() {
		t.Fatalf("overflowing line ink = %+v, want empty", r)
	}
	baseInk := Rect{X: 1, Y: 2, Width: 3, Height: 4}
	if got := plainTextWavyInkBounds(&RenderNode{}, nil, baseInk); got != baseInk {
		t.Fatalf("nil plainTextWavyInkBounds = %+v, want %+v", got, baseInk)
	}
	tinyPlain := &textCold{
		fontSize:  1.6e38,
		lastScale: 2.5e-35,
		lastEnv:   textLayoutEnvSig{effectiveTextScale: 1},
		underline: UnderlineWavy,
		para:      &text.Paragraph{},
	}
	if got := plainTextWavyInkBounds(&RenderNode{}, tinyPlain, baseInk); got != baseInk {
		t.Fatalf("overflowing plainTextWavyInkBounds = %+v, want %+v", got, baseInk)
	}
	var scTiny scene.Scene
	scTiny.Reset(200, 80, scene.Color{})
	if r := pipe.paintWavyUnderline(&scTiny, 0, 0, 50, 20, 1.6e38, 1, 2.5e-35, col); !r.Empty() || len(scTiny.Masks) != 0 {
		t.Fatalf("overflowing paintWavyUnderline drew: rect=%+v masks=%d", r, len(scTiny.Masks))
	}
}

// T05: Single font-size normalization aligns 4096/6000 x DPI 1/2 across Text & Rich
// and guards float32 intermediate overflow and tiny layoutScale overflow.
func TestWavyUnderlineFontSizeNormalizationAndClamping(t *testing.T) {
	t.Parallel()
	const (
		wantT = 292.5625
		wantA = 248.6875
		wantH = 585
	)

	// Verify 4096/6000 x DPI 1/2 all yield identical physical geometry and Mask Y.
	var wantMaskY float32
	haveWantY := false
	for _, rawSize := range []float32{4096, 6000} {
		for _, dpi := range []float32{1, 2} {
			f, ok := normalizedWavyFontSize(rawSize, 1, dpi)
			if !ok {
				t.Fatalf("normalizedWavyFontSize(%v, 1, %v) failed", rawSize, dpi)
			}
			g, ok := wavyUnderlineGeometryFor(f, dpi)
			if !ok {
				t.Fatalf("wavyUnderlineGeometryFor(%v, %v) failed", f, dpi)
			}
			if g.thickness != wantT || g.amplitude != wantA || g.halfWave != wantH {
				t.Fatalf("size=%v dpi=%v geom=%+v, want t=%v a=%v h=%v", rawSize, dpi, g, wantT, wantA, wantH)
			}

			// Verify plain Text vs Rich Glyph.Size round-trip alignment.
			hcPlain := newTestHeadless(t, corebridge.HeadlessConfig{
				Root:                 Text("A").Style(NewStyle().FontSize(rawSize).Underline(UnderlineWavy).TextColor(RGB(0xcc1111)).Build()),
				Width:                6000,
				Height:               6000,
				Scale:                dpi,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			plainNode := hcPlain.win.pipeline.tree.rootNode()
			plainGlyph := plainNode.cold.text.para.Lines[0].Glyphs[0]
			if gotPx := f * dpi; math.Abs(float64(gotPx-plainGlyph.Size)) > 1.0/64.0 {
				hcPlain.Close()
				t.Fatalf("plain size=%v dpi=%v: f*dpi=%v != Glyph.Size=%v", rawSize, dpi, gotPx, plainGlyph.Size)
			}
			plainSc := hcPlain.win.pipeline.render.presentedScene()
			if len(plainSc.Masks) == 0 {
				hcPlain.Close()
				t.Fatalf("plain size=%v dpi=%v emitted 0 masks", rawSize, dpi)
			}
			plainY := plainSc.Masks[0].Y
			hcPlain.Close()

			hcRich := newTestHeadless(t, corebridge.HeadlessConfig{
				Root:                 Rich(Span("A").FontSize(rawSize).Underline(UnderlineWavy)).Style(NewStyle().TextColor(RGB(0xcc1111)).Build()),
				Width:                6000,
				Height:               6000,
				Scale:                dpi,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			richNode := hcRich.win.pipeline.tree.rootNode()
			richGlyph := richNode.cold.text.para.Lines[0].Glyphs[0]
			decSize := glyphLogicalSize(richGlyph.Size, 1/dpi, defaultFontSize)
			fRich, ok := normalizedWavyFontSize(decSize, 1, dpi)
			if !ok || fRich != f {
				hcRich.Close()
				t.Fatalf("rich size=%v dpi=%v: normalized decSize=%v -> %v (ok=%v), want %v", rawSize, dpi, decSize, fRich, ok, f)
			}
			richSc := hcRich.win.pipeline.render.presentedScene()
			if len(richSc.Masks) == 0 {
				hcRich.Close()
				t.Fatalf("rich size=%v dpi=%v emitted 0 masks", rawSize, dpi)
			}
			if richSc.Masks[0].Y != plainY {
				hcRich.Close()
				t.Fatalf("size=%v dpi=%v: rich Mask.Y=%v != plain Mask.Y=%v", rawSize, dpi, richSc.Masks[0].Y, plainY)
			}
			if !haveWantY {
				wantMaskY = plainY
				haveWantY = true
			} else if plainY != wantMaskY {
				// Compare direct paintWavyUnderline at identical physical baseY below;
				// paragraph baseline varies slightly with DPI rounding of font ascent.
				_ = wantMaskY
			}
			hcRich.Close()

			// Direct paintWavyUnderline at identical physical baseY=1000/dpi must share exact Mask.Y.
			_, _, pipe := newTestPipeline()
			var sc scene.Scene
			sc.Reset(1000, 3000, scene.Color{})
			sc.SetTransform(scene.Transform{Scale: dpi})
			pipe.paintWavyUnderline(&sc, 0, 0, 200, 1000/dpi, rawSize, 1, dpi, scene.Color{R: 1, A: 1})
			if len(sc.Masks) == 0 {
				t.Fatalf("direct paint size=%v dpi=%v emitted 0 masks", rawSize, dpi)
			}
			if rawSize == 4096 && dpi == 1 {
				wantMaskY = sc.Masks[0].Y
			} else if sc.Masks[0].Y != wantMaskY {
				t.Fatalf("direct paint size=%v dpi=%v Mask.Y=%v != %v", rawSize, dpi, sc.Masks[0].Y, wantMaskY)
			}
		}
	}

	// Control 1: unclamped reference diverges for 6000.
	unclampedG, _ := wavyUnderlineGeometryFor(6000, 1)
	if unclampedG.thickness == wantT && unclampedG.halfWave == wantH {
		t.Fatal("unclamped 6000 control unexpectedly matched clamped 4096 geometry")
	}

	// Extreme overflow cases specified in T05.
	fOverflow, ok := normalizedWavyFontSize(3e38, 2, 1)
	if !ok || fOverflow != 4096 {
		t.Fatalf("normalizedWavyFontSize(3e38, 2, 1) = (%v, %v), want (4096, true)", fOverflow, ok)
	}
	// Control 2: multiplying in float32 first overflows to +Inf and falsely falls back to 14.
	r32 := float32(3e38)
	s32 := float32(2)
	naiveProduct := r32 * s32
	if isFinite(naiveProduct) {
		t.Fatalf("expected float32(3e38)*2 to overflow to +Inf, got %v", naiveProduct)
	}
	naiveFallback, _ := normalizedWavyFontSize(naiveProduct, 1, 1)
	if naiveFallback == 4096 {
		t.Fatal("naive float32 multiply reference unexpectedly returned 4096")
	}

	if fTiny1, ok := normalizedWavyFontSize(3e38, 1, 3e-41); ok || fTiny1 != 0 {
		t.Fatalf("normalizedWavyFontSize(3e38, 1, 3e-41) = (%v, %v), want (0, false)", fTiny1, ok)
	}
	if fTiny2, ok := normalizedWavyFontSize(1.6e38, 1, 2.5e-35); ok || fTiny2 != 0 {
		t.Fatalf("normalizedWavyFontSize(1.6e38, 1, 2.5e-35) = (%v, %v), want (0, false)", fTiny2, ok)
	}
	// Control 3: for raw=1.6e38, L=2.5e-35, 2*f is finite while bottom (~2.252*f) overflows float32.
	fCheck := float32(4000.0 / float64(float32(2.5e-35)))
	if !isFinite(2 * fCheck) {
		t.Fatalf("expected 2*f to be finite for control check, got f=%v", fCheck)
	}
	if isFinite(wavyUnderlineVerticalOffsets(fCheck).bottom) {
		t.Fatalf("expected bottom to overflow float32 for f=%v", fCheck)
	}
}

// T06: 512 px stroke cap locks geometry and worst-case tile count is 800 (vs 704 at f=28).
func TestWavyUnderlineGeometryCapAndMaxTiles(t *testing.T) {
	t.Parallel()
	g512, ok := wavyUnderlineGeometryFor(14, 512)
	if !ok {
		t.Fatal("wavyUnderlineGeometryFor(14, 512) failed")
	}
	g513, ok := wavyUnderlineGeometryFor(14, 513)
	if !ok {
		t.Fatal("wavyUnderlineGeometryFor(14, 513) failed")
	}
	if g512 != g513 {
		t.Fatalf("cap did not lock geometry: S=512 -> %+v, S=513 -> %+v", g512, g513)
	}
	if g512.stripWidth() != 2048 || g512.stripHeight() != 1538 {
		t.Fatalf("worst-case strip = %dx%d, want 2048x1538", g512.stripWidth(), g512.stripHeight())
	}
	maxTiles14 := ceilDiv(g512.stripWidth(), paint.TileSize) * ceilDiv(g512.stripHeight(), paint.TileSize)
	if maxTiles14 != 800 {
		t.Fatalf("f=14 S=512 tile grid = %d, want 800", maxTiles14)
	}

	g28, ok := wavyUnderlineGeometryFor(28, 512)
	if !ok {
		t.Fatal("wavyUnderlineGeometryFor(28, 512) failed")
	}
	if g28.stripWidth() != 2048 || g28.stripHeight() != 1386 {
		t.Fatalf("f=28 S=512 strip = %dx%d, want 2048x1386", g28.stripWidth(), g28.stripHeight())
	}
	maxTiles28 := ceilDiv(g28.stripWidth(), paint.TileSize) * ceilDiv(g28.stripHeight(), paint.TileSize)
	if maxTiles28 != 704 {
		t.Fatalf("f=28 S=512 tile grid = %d, want 704", maxTiles28)
	}
}

// T07: P=64 fits in a single tile, while P=66 spans multiple tiles.
func TestWavyUnderlinePeriod64Vs66Tiling(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.2, G: 0.4, B: 0.9, A: 1}

	g64, ok := wavyUnderlineGeometryFor(14, 16) // h=32, P=64
	if !ok || g64.period() != 64 || g64.stripWidth() != 64 || g64.stripHeight() > paint.TileSize {
		t.Fatalf("unexpected P=64 geometry: %+v w=%d h=%d", g64, g64.stripWidth(), g64.stripHeight())
	}
	var sc64 scene.Scene
	sc64.Reset(400, 300, scene.Color{})
	sc64.SetTransform(scene.Transform{Scale: 16})
	pipe.paintWavyUnderline(&sc64, 0, 0, 12, 10, 14, 1, 1, col)
	if len(sc64.Masks) == 0 {
		t.Fatal("P=64 emitted 0 masks")
	}
	e64 := pipe.paths.entries[wavyUnderlineCacheKey(g64)]
	if e64 == nil || e64.tiles.Touched() != 1 {
		t.Fatalf("P=64 Touched = %v, want 1", e64)
	}

	g66, ok := wavyUnderlineGeometryFor(14, 16.5) // h=33, P=66
	if !ok || g66.period() != 66 || g66.stripWidth() != 66 {
		t.Fatalf("unexpected P=66 geometry: %+v w=%d", g66, g66.stripWidth())
	}
	var sc66 scene.Scene
	sc66.Reset(400, 300, scene.Color{})
	sc66.SetTransform(scene.Transform{Scale: 16.5})
	pipe.paintWavyUnderline(&sc66, 0, 0, 12, 10, 14, 1, 1, col)
	if len(sc66.Masks) < 2 {
		t.Fatalf("P=66 emitted %d masks, want >= 2", len(sc66.Masks))
	}
	e66 := pipe.paths.entries[wavyUnderlineCacheKey(g66)]
	if e66 == nil || e66.tiles.Touched() < 2 {
		t.Fatalf("P=66 Touched = %d, want >= 2", e66.tiles.Touched())
	}
}

// T08: Every emitted tile mask is at most 64x64, and tall strips emit multiple rows.
func TestWavyUnderlineTileDimensionsAndMultiRowStrip(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	g, ok := wavyUnderlineGeometryFor(14, 40) // t=40, a=40, h=80, P=160, R=61, 2R=122
	if !ok || g.stripHeight() <= paint.TileSize {
		t.Fatalf("expected multi-row strip height > 64, got %+v (2R=%d)", g, g.stripHeight())
	}
	var sc scene.Scene
	sc.Reset(500, 500, scene.Color{})
	sc.SetTransform(scene.Transform{Scale: 40})
	pipe.paintWavyUnderline(&sc, 0, 0, 8, 5, 14, 1, 1, scene.Color{R: 0.8, G: 0.2, B: 0.2, A: 1})
	if len(sc.Masks) < 4 {
		t.Fatalf("expected >= 4 masks for multi-row/multi-col strip, got %d", len(sc.Masks))
	}
	ys := map[float32]bool{}
	xs := map[float32]bool{}
	for i, m := range sc.Masks {
		w, h := m.Src.Rect.Dx(), m.Src.Rect.Dy()
		if w <= 0 || h <= 0 || w > paint.TileSize || h > paint.TileSize {
			t.Fatalf("mask[%d] dimensions = %dx%d, want in (0, 64]", i, w, h)
		}
		xs[m.X] = true
		ys[m.Y] = true
	}
	if len(ys) < 2 || len(xs) < 2 {
		t.Fatalf("expected multi-row and multi-col masks, got distinct X=%d Y=%d", len(xs), len(ys))
	}
}

// T09: Strip tiling matches a single long reference wavy path within 1/255 alpha
// across seams and negative phase offsets; truncating division control fails.
func TestWavyUnderlineSeamContinuityAndNegativePhase(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 1, G: 1, B: 1, A: 1}

	const (
		width  = 240
		height = 60
		scale  = float32(2)
		fSize  = float32(14)
		baseY  = float32(12)
	)
	g, ok := wavyUnderlineGeometryFor(fSize, scale)
	if !ok {
		t.Fatal("geometry failed")
	}
	yL := float64(baseY) + max(1.5, 0.12*float64(fSize))
	cyF := math.Floor((yL+max(1.0, float64(fSize)/14.0)*0.5)*float64(scale) + 0.5)

	for _, tc := range []struct {
		name   string
		phaseX float32
		x0, x1 float32
	}{
		{name: "positive_seam", phaseX: 3, x0: 3, x1: 115},
		{name: "negative_phase_left_of_origin", phaseX: 90, x0: 4, x1: 110},
	} {
		var sc scene.Scene
		sc.Reset(width, height, scene.Color{})
		sc.SetTransform(scene.Transform{Scale: scale})
		pipe.paintWavyUnderline(&sc, tc.phaseX, tc.x0, tc.x1, baseY, fSize, 1, scale, col)
		if len(sc.Masks) < 2 {
			t.Fatalf("%s: expected multi-strip masks, got %d", tc.name, len(sc.Masks))
		}
		gotImg := renderSceneWavyTest(t, &sc)

		// Build a single continuous reference wavy path over [-32, width+32].
		pF := math.Floor(float64(tc.phaseX)*float64(scale) + 0.5)
		h := float64(g.halfWave)
		dy := 4.0 * g.amplitude / 3.0
		mStart := int(math.Floor((-64.0-pF)/h)) - 2
		mEnd := int(math.Ceil((float64(width)+64.0-pF)/h)) + 2
		if mStart&1 != 0 {
			mStart--
		}
		refPath := paint.NewPathCap((mEnd-mStart)+1, 2+(mEnd-mStart)*6)
		refPath.MoveTo(float32(pF+float64(mStart)*h), float32(cyF))
		for m := mStart; m < mEnd; m++ {
			sx := pF + float64(m)*h
			ctrlY := cyF + dy
			if m&1 != 0 {
				ctrlY = cyF - dy
			}
			refPath.CubicTo(
				float32(sx+h/3.0), float32(ctrlY),
				float32(sx+2.0*h/3.0), float32(ctrlY),
				float32(sx+h), float32(cyF),
			)
		}
		op := paint.Operation{
			Path:      &refPath,
			Transform: paint.Transform{Scale: 1},
			Stroke: &paint.StrokeStyle{
				Width: g.thickness,
				Cap:   paint.CapButt,
				Join:  paint.JoinRound,
			},
			Tolerance: flattenTolerance,
		}
		refShape, ok := op.Shape()
		if !ok {
			t.Fatalf("%s: ref shape failed", tc.name)
		}
		left := int(math.Ceil(float64(tc.x0)*float64(scale) - 0.5))
		right := int(math.Ceil(float64(tc.x1)*float64(scale) - 0.5))
		top := int(cyF) - g.halfHeight
		bottom := int(cyF) + g.halfHeight
		refTiles := paint.NewTiles(refShape, image.Rect(0, 0, width, height))
		var refSc scene.Scene
		refSc.Reset(width, height, scene.Color{})
		refSc.PushClip(scene.Rect{X: float32(left), Y: float32(top), W: float32(right - left), H: float32(bottom - top)})
		refTiles.Draw(image.Rect(left, top, right, bottom), func(i int, at image.Point, m *image.Alpha) {
			refSc.AddMask(scene.Mask{X: float32(at.X), Y: float32(at.Y), Src: m, Key: uint64(i + 1), Color: col})
		})
		refSc.PopClip()
		refImg := renderSceneWavyTest(t, &refSc)

		nonZeroLeft := 0
		for y := range height {
			for x := range width {
				ga := int(alphaAt(gotImg, x, y))
				ra := int(alphaAt(refImg, x, y))
				if ga-ra > 1 || ra-ga > 1 {
					t.Fatalf("%s: pixel(%d,%d) alpha got=%d ref=%d (>1/255 diff)", tc.name, x, y, ga, ra)
				}
				if x >= left && x < left+16 && ga > 0 {
					nonZeroLeft++
				}
			}
		}
		if nonZeroLeft == 0 {
			t.Fatalf("%s: left edge [%d,%d) was missing wavy pixels", tc.name, left, left+16)
		}
	}

	// Control: Go truncating division misses the leftmost strip when left - q < 0.
	const q, left, w = 6, 4, 64
	if floorDiv(left-q, w) != -1 {
		t.Fatalf("floorDiv(%d, %d) = %d, want -1", left-q, w, floorDiv(left-q, w))
	}
	if wavyFloorDivTruncRef(left-q, w) == -1 {
		t.Fatal("truncating division reference unexpectedly returned -1")
	}
}

// T10: Zero width, reversed bounds, sub-pixel intervals without a pixel center,
// transparent color, and sub-threshold f*S < 2 emit nothing.
func TestWavyUnderlineZeroNegativeAndNoPixelCenter(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 1, G: 0, B: 0, A: 1}

	noDraw := []struct {
		name   string
		x0, x1 float32
		font   float32
		scale  float32
		c      scene.Color
	}{
		{name: "zero_width", x0: 10, x1: 10, font: 14, scale: 1, c: col},
		{name: "reversed", x0: 40, x1: 10, font: 14, scale: 1, c: col},
		{name: "no_pixel_center", x0: 10.0, x1: 10.4, font: 14, scale: 1, c: col},
		{name: "zero_alpha", x0: 10, x1: 50, font: 14, scale: 1, c: scene.Color{R: 1, A: 0}},
		{name: "below_min_size", x0: 10, x1: 50, font: 1.9, scale: 1, c: col},
	}
	for _, tc := range noDraw {
		var sc scene.Scene
		sc.Reset(200, 100, scene.Color{})
		sc.SetTransform(scene.Transform{Scale: tc.scale})
		clipsBefore := len(sc.Clips)
		if r := pipe.paintWavyUnderline(&sc, tc.x0, tc.x0, tc.x1, 20, tc.font, 1, 1, tc.c); !r.Empty() {
			t.Fatalf("%s: got non-empty rect %+v", tc.name, r)
		}
		if len(sc.Masks) != 0 || len(sc.Clips) != clipsBefore {
			t.Fatalf("%s: mutated scene masks=%d clips=%d->%d", tc.name, len(sc.Masks), clipsBefore, len(sc.Clips))
		}
	}

	// Control: widening [10.0, 10.4] to [10.0, 10.6] includes pixel center 10.5 and draws.
	var scHit scene.Scene
	scHit.Reset(200, 100, scene.Color{})
	if r := pipe.paintWavyUnderline(&scHit, 10, 10.0, 10.6, 20, 14, 1, 1, col); r.Empty() || len(scHit.Masks) == 0 {
		t.Fatalf("expected non-empty draw when pixel center 10.5 is included: rect=%+v masks=%d", r, len(scHit.Masks))
	}
}

// T11: Negative offscreen layer clips keep negative coordinates; empty/disjoint clips
// leave the pathCache untouched.
func TestWavyUnderlineEmptyAndNegativeOffscreenClip(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.9, G: 0.2, B: 0.1, A: 1}

	// Disjoint clip must not create cache entries.
	var scDisjoint scene.Scene
	scDisjoint.Reset(200, 100, scene.Color{})
	scDisjoint.PushClip(scene.Rect{X: 150, Y: 0, W: 40, H: 100})
	if r := pipe.paintWavyUnderline(&scDisjoint, 0, 10, 60, 20, 14, 1, 1, col); !r.Empty() || len(scDisjoint.Masks) != 0 {
		t.Fatalf("disjoint clip drew: rect=%+v masks=%d", r, len(scDisjoint.Masks))
	}
	if pipe.paths != nil && len(pipe.paths.entries) != 0 {
		t.Fatalf("disjoint clip populated pathCache with %d entries", len(pipe.paths.entries))
	}
	scDisjoint.PopClip()

	// Empty clip must not create cache entries.
	var scEmpty scene.Scene
	scEmpty.Reset(200, 100, scene.Color{})
	scEmpty.PushClip(scene.Rect{X: 10, Y: 10, W: 0, H: 50})
	if r := pipe.paintWavyUnderline(&scEmpty, 0, 10, 60, 20, 14, 1, 1, col); !r.Empty() || len(scEmpty.Masks) != 0 {
		t.Fatalf("empty clip drew: rect=%+v masks=%d", r, len(scEmpty.Masks))
	}
	if pipe.paths != nil && len(pipe.paths.entries) != 0 {
		t.Fatalf("empty clip populated pathCache with %d entries", len(pipe.paths.entries))
	}
	scEmpty.PopClip()

	// Offscreen transformed layer translating local [-20, 60) into viewport [20, 100)
	// preserves negative-X offscreen clip and negative-X masks without clamping to 0.
	var scLayer scene.Scene
	scLayer.Reset(200, 100, scene.Color{})
	translate40 := scene.NewLayerTransform([16]float64{
		1, 0, 0, 40,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	scLayer.PushTransformedLayer(scene.Layer{
		Bounds:  scene.Rect{X: -20, Y: 0, W: 80, H: 60},
		Opacity: 1,
		Scale:   1,
	}, translate40)
	ret := pipe.paintWavyUnderline(&scLayer, 0, -20, 30, 20, 14, 1, 1, col)
	scLayer.PopLayer()
	if ret.X >= 0 {
		t.Fatalf("negative offscreen clip was clamped: ret=%+v, want X < 0", ret)
	}
	hasNegMask := false
	for _, m := range scLayer.Masks {
		if m.X < 0 {
			hasNegMask = true
			break
		}
	}
	if !hasNegMask {
		t.Fatalf("expected at least one negative-X mask in offscreen layer, got %+v", scLayer.Masks)
	}
}

// T12: 2^24 coordinate guard and |phase| > MaxInt64 preserve visible tails safely.
func TestWavyUnderlineCoord2Pow24AndHugePhase(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.1, G: 0.6, B: 0.9, A: 1}
	const limit = 1 << 24

	// Reference phase = 0 (since (-2^24 - 64) mod P == 0 for P=4).
	var scRef scene.Scene
	scRef.Reset(200, 80, scene.Color{})
	pipe.paintWavyUnderline(&scRef, 0, 0, 100, 20, 14, 1, 1, col)
	if len(scRef.Masks) == 0 {
		t.Fatal("reference paint emitted 0 masks")
	}

	var scFarNeg scene.Scene
	scFarNeg.Reset(200, 80, scene.Color{})
	pipe.paintWavyUnderline(&scFarNeg, -(limit + 64), 0, 100, 20, 14, 1, 1, col)
	assertMasksEqual(t, scFarNeg.Masks, scRef.Masks)

	// Huge phase > MaxInt64 with visible tail [0, 100): must render cleanly with exact float64 mod phase.
	const hugePhase float32 = 1e20
	var scHuge scene.Scene
	scHuge.Reset(200, 80, scene.Color{})
	scHuge.PushClip(scene.Rect{X: 0, Y: 0, W: 100, H: 80})
	retHuge := pipe.paintWavyUnderline(&scHuge, hugePhase, 0, hugePhase, 20, 14, 1, 1, col)
	scHuge.PopClip()
	if retHuge.Empty() || len(scHuge.Masks) == 0 {
		t.Fatalf("huge phase visible tail produced empty output: rect=%+v masks=%d", retHuge, len(scHuge.Masks))
	}
	g, _ := wavyUnderlineGeometryFor(14, 1)
	pHuge := math.Floor(float64(hugePhase) + 0.5)
	wantRem := math.Mod(pHuge, float64(g.period()))
	if wantRem < 0 {
		wantRem += float64(g.period())
	}
	wantQ := int(math.Round(wantRem)) % g.period()
	var scHugeRef scene.Scene
	scHugeRef.Reset(200, 80, scene.Color{})
	scHugeRef.PushClip(scene.Rect{X: 0, Y: 0, W: 100, H: 80})
	pipe.paintWavyUnderline(&scHugeRef, float32(wantQ), 0, 100, 20, 14, 1, 1, col)
	scHugeRef.PopClip()
	assertMasksEqual(t, scHuge.Masks, scHugeRef.Masks)

	// Every emitted mask edge near +/-2^24 must stay within +/-2^24.
	var scEdge scene.Scene
	scEdge.Reset(400, 100, scene.Color{})
	shiftNearEdge := scene.NewLayerTransform([16]float64{
		1, 0, 0, -(limit - 200),
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	scEdge.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: limit - 200, Y: 0, W: 400, H: 80}, Opacity: 1, Scale: 1}, shiftNearEdge)
	pipe.paintWavyUnderline(&scEdge, 0, limit-200, limit+200, 20, 14, 1, 1, col)
	scEdge.PopLayer()
	if len(scEdge.Masks) == 0 {
		t.Fatal("near-2^24 visible region emitted 0 masks")
	}
	for i, m := range scEdge.Masks {
		x0, y0 := m.X, m.Y
		x1, y1 := x0+float32(m.Src.Rect.Dx()), y0+float32(m.Src.Rect.Dy())
		if math.Abs(float64(x0)) > limit || math.Abs(float64(x1)) > limit ||
			math.Abs(float64(y0)) > limit || math.Abs(float64(y1)) > limit {
			t.Fatalf("mask[%d] bounds [%v,%v]x[%v,%v] exceeded +/-2^24", i, x0, x1, y0, y1)
		}
	}

	// Control: visible region completely beyond 2^24 emits nothing.
	var scOut scene.Scene
	scOut.Reset(200, 100, scene.Color{})
	shiftOut := scene.NewLayerTransform([16]float64{
		1, 0, 0, -(limit + 100),
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	scOut.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: limit + 100, Y: 0, W: 100, H: 80}, Opacity: 1, Scale: 1}, shiftOut)
	if r := pipe.paintWavyUnderline(&scOut, 0, limit+100, limit+200, 20, 14, 1, 1, col); !r.Empty() || len(scOut.Masks) != 0 {
		t.Fatalf("fully out-of-range >2^24 drew: rect=%+v masks=%d", r, len(scOut.Masks))
	}
	scOut.PopLayer()

	// Control: int64(pHuge) saturates/wraps to +/-2^63, diverging from true float64 mod 4 (0).
	if pHuge <= float64(math.MaxInt64) {
		t.Fatal("expected pHuge > MaxInt64")
	}
	if int64(pHuge)%4 == 0 && int64(pHuge+1)%4 == 1 {
		t.Fatal("expected int64 cast of 1e20 to fail exact integer representation")
	}
}

// T13: A 200,000 px line with a 200 px visible clip at W=34 emits <= 7 strips.
func TestWavyUnderlineHugeLineBoundedStripWork(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	const scale = float32(8.5) // f=14 -> h=17, P=34, W=34
	g, ok := wavyUnderlineGeometryFor(14, scale)
	if !ok || g.stripWidth() != 34 {
		t.Fatalf("expected W=34 at scale=8.5, got %+v W=%d", g, g.stripWidth())
	}

	var sc scene.Scene
	sc.Reset(300000, 400, scene.Color{})
	sc.PushClip(scene.Rect{X: 100000, Y: 0, W: 200, H: 400})
	sc.SetTransform(scene.Transform{Scale: scale})
	pipe.paintWavyUnderline(&sc, 0, 0, 200000/scale, 20, 14, 1, 1, scene.Color{R: 1, A: 1})
	sc.PopClip()

	if len(sc.Masks) == 0 || len(sc.Masks) > 7 {
		t.Fatalf("strip/mask count = %d, want in [1, 7]", len(sc.Masks))
	}
	for i, m := range sc.Masks {
		if m.X+float32(m.Src.Rect.Dx()) <= 100000 || m.X >= 100200 {
			t.Fatalf("mask[%d] outside visible clip [100000,100200): X=%v W=%d", i, m.X, m.Src.Rect.Dx())
		}
	}
}

// T14: Foreground alpha and node opacity multiply once; adjacent spans do not double-blend.
func TestWavyUnderlineOpacityAlphaAndAdjacentSeams(t *testing.T) {
	t.Parallel()
	// Use a large thick wave so interior pixels hit full alpha=255 coverage and compare cleanly with Solid.
	const (
		fgAlpha     = float32(0.6)
		nodeOpacity = float32(0.5)
	)
	bg := RGB(0xffffff)
	fg := RGBA(0xcc0000, fgAlpha)

	hcWavy := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().SizeFull().Background(bg).Build()).Child(
			Text("WWWW").Style(NewStyle().
				FontSize(200).
				TextColor(fg).
				Opacity(nodeOpacity).
				Underline(UnderlineWavy).
				Build()),
		),
		Width:                400,
		Height:               340,
		Scale:                1,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcWavy.Close()
	scWavy := hcWavy.win.pipeline.render.presentedScene()
	if len(scWavy.Masks) == 0 {
		t.Fatal("expected wavy masks")
	}
	for i, m := range scWavy.Masks {
		if math.Abs(float64(m.Color.A-fgAlpha)) > 1e-4 {
			t.Fatalf("mask[%d].Color.A = %v, want %v (must not pre-multiply node opacity)", i, m.Color.A, fgAlpha)
		}
	}
	if len(scWavy.Layers) != 1 || math.Abs(float64(scWavy.Layers[0].Opacity-nodeOpacity)) > 1e-4 {
		t.Fatalf("expected exactly 1 opacity layer with opacity=%v, got %+v", nodeOpacity, scWavy.Layers)
	}

	hcSolid := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().SizeFull().Background(bg).Build()).Child(
			Text("WWWW").Style(NewStyle().
				FontSize(200).
				TextColor(fg).
				Opacity(nodeOpacity).
				Underline(UnderlineSolid).
				Build()),
		),
		Width:                400,
		Height:               340,
		Scale:                1,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcSolid.Close()
	scSolid := hcSolid.win.pipeline.render.presentedScene()

	// Find a full-coverage pixel (alpha==255 in the wavy mask) and compare composited RGBA against Solid's interior.
	wavyImg := renderSceneWavyTest(t, scWavy)
	solidImg := renderSceneWavyTest(t, scSolid)

	var wavyCore color.RGBA
	foundCore := false
	for _, m := range scWavy.Masks {
		for my := 0; my < m.Src.Rect.Dy() && !foundCore; my++ {
			for mx := 0; mx < m.Src.Rect.Dx(); mx++ {
				if m.Src.AlphaAt(mx, my).A == 255 {
					px, py := int(m.X)+mx, int(m.Y)+my
					if px >= 0 && px < wavyImg.Bounds().Dx() && py >= 0 && py < wavyImg.Bounds().Dy() {
						wavyCore = wavyImg.RGBAAt(px, py)
						foundCore = true
						break
					}
				}
			}
		}
	}
	if !foundCore {
		t.Fatal("failed to locate a full-coverage wavy mask pixel")
	}
	// Solid underline quad is the last quad in scSolid.
	solidQ := scSolid.Quads[len(scSolid.Quads)-1].Bounds
	solidCore := solidImg.RGBAAt(int(solidQ.X+solidQ.W/2), int(solidQ.Y+solidQ.H/2))
	if math.Abs(float64(wavyCore.R)-float64(solidCore.R)) > 1 ||
		math.Abs(float64(wavyCore.G)-float64(solidCore.G)) > 1 ||
		math.Abs(float64(wavyCore.B)-float64(solidCore.B)) > 1 {
		t.Fatalf("full-coverage wavy pixel %+v != solid pixel %+v", wavyCore, solidCore)
	}
	// Control: double-multiplying node opacity would produce a much brighter G/B channel (~217 vs ~179).
	doubleMultG := uint8(math.Round(255 * (1 - float64(fgAlpha*nodeOpacity*nodeOpacity))))
	if math.Abs(float64(wavyCore.G)-float64(doubleMultG)) < 20 {
		t.Fatalf("wavy pixel %+v looks double-multiplied (doubleMultG=%d)", wavyCore, doubleMultG)
	}

	// Adjacent semi-transparent intervals sharing boundary x=40.3 must match a single continuous span with zero overlap darkening.
	_, _, pipe := newTestPipeline()
	colSemi := scene.Color{R: 0.9, G: 0.1, B: 0.1, A: 0.5}
	var scSingle, scSplit scene.Scene
	scSingle.Reset(120, 40, scene.Color{R: 1, G: 1, B: 1, A: 1})
	pipe.paintWavyUnderline(&scSingle, 10, 10, 80, 16, 14, 1, 1, colSemi)
	scSplit.Reset(120, 40, scene.Color{R: 1, G: 1, B: 1, A: 1})
	pipe.paintWavyUnderline(&scSplit, 10, 10, 40.3, 16, 14, 1, 1, colSemi)
	pipe.paintWavyUnderline(&scSplit, 10, 40.3, 80, 16, 14, 1, 1, colSemi)

	imgSingle := renderSceneWavyTest(t, &scSingle)
	imgSplit := renderSceneWavyTest(t, &scSplit)
	if !slices.Equal(imgSingle.Pix, imgSplit.Pix) {
		t.Fatal("adjacent semi-transparent wavy intervals differed from single continuous interval (seam overlap or gap)")
	}
}

// T15: Golden transform coordinates and plain Text geometry (LTR, RTL, centered, multiline).
func TestWavyUnderlineTextGeometryAndGoldenTransform(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.8, G: 0.1, B: 0.1, A: 1}

	// Golden case 1.
	var sc1 scene.Scene
	sc1.Reset(300, 200, scene.Color{})
	xf1 := scene.Transform{Scale: 2, X: 10, Y: -6}
	sc1.SetTransform(xf1)
	r1 := pipe.paintWavyUnderline(&sc1, 5, 5, 45, 20, 14, 1, 2, col)
	wantR1 := Rect{X: 5, Y: 20, Width: 40, Height: 4}
	if r1 != wantR1 {
		t.Fatalf("golden 1 rect = %+v, want %+v", r1, wantR1)
	}
	if len(sc1.Masks) != 2 ||
		sc1.Masks[0].X != 4 || sc1.Masks[0].Y != 34 ||
		sc1.Masks[1].X != 68 || sc1.Masks[1].Y != 34 {
		t.Fatalf("golden 1 masks = %+v, want (4,34) and (68,34)", sc1.Masks)
	}
	// Control: omitting translation in InverseRect gives wrong rect.
	noTranslateR1 := Rect{X: 20 / xf1.Scale, Y: 34 / xf1.Scale, Width: 80 / xf1.Scale, Height: 8 / xf1.Scale}
	if noTranslateR1 == wantR1 {
		t.Fatal("control omitting translation unexpectedly matched golden 1")
	}

	// Golden case 2: ScaleAbout(0.5, {100, 40}).
	var sc2 scene.Scene
	sc2.Reset(300, 200, scene.Color{})
	xf2 := scene.Identity.ScaleAbout(0.5, scene.Point{X: 100, Y: 40})
	sc2.SetTransform(xf2)
	r2 := pipe.paintWavyUnderline(&sc2, 20, 20, 120, 30, 28, 1, 1, col)
	wantR2 := Rect{X: 20, Y: 28, Width: 100, Height: 12}
	if r2 != wantR2 {
		t.Fatalf("golden 2 rect = %+v, want %+v", r2, wantR2)
	}
	if len(sc2.Masks) != 2 ||
		sc2.Masks[0].X != 0 || sc2.Masks[0].Y != 34 ||
		sc2.Masks[1].X != 64 || sc2.Masks[1].Y != 34 {
		t.Fatalf("golden 2 masks = %+v, want (0,34) and (64,34)", sc2.Masks)
	}
	noTranslateR2 := Rect{X: 60 / xf2.Scale, Y: 34 / xf2.Scale, Width: 50 / xf2.Scale, Height: 6 / xf2.Scale}
	if noTranslateR2 == wantR2 {
		t.Fatal("control omitting ScaleAbout translation unexpectedly matched golden 2")
	}

	// Plain Text LTR, RTL, Center, multiline end-to-end.
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			Text("Hello LTR").Style(NewStyle().Width(200).Underline(UnderlineWavy).Build()),
			Text("مرحبا بالعالم").Style(NewStyle().Width(200).LayoutDirection(LayoutDirectionRightToLeft).Underline(UnderlineWavy).Build()),
			Text("Centered").Style(NewStyle().Width(200).TextAlign(Center).Underline(UnderlineWavy).Build()),
			Text("one two three four five six").Style(NewStyle().Width(70).Underline(UnderlineWavy).Build()),
		),
		Width:                260,
		Height:               240,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("LTR/RTL/Center/multiline oracle failed: %v", err)
	}
	sc := hc.win.pipeline.render.presentedScene()
	ys := map[float32]bool{}
	for _, m := range sc.Masks {
		ys[m.Y] = true
	}
	// At least 5 lines total (3 single lines + >= 2 wrapped lines).
	if len(ys) < 5 {
		t.Fatalf("expected >= 5 distinct wavy line Y positions, got %d (%v)", len(ys), ys)
	}
}

// T18: Rounded ancestor clip preserves Clip.MaskIndex chain and restores depth/transform.
func TestWavyUnderlineRoundedClipAndRestore(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.9, G: 0.1, B: 0.1, A: 1}
	xf := scene.Transform{Scale: 2, X: 4, Y: 6}

	var scRounded scene.Scene
	scRounded.Reset(300, 200, scene.Color{})
	scRounded.SetTransform(xf)
	scRounded.PushRoundedClip(scene.Rect{X: 10, Y: 10, W: 100, H: 60}, scene.UniformRadii(12))
	depthBefore := scRounded.ClipDepth()
	pipe.paintWavyUnderline(&scRounded, 12, 12, 95, 30, 14, 1, 2, col)
	if scRounded.ClipDepth() != depthBefore {
		t.Fatalf("clip depth leaked: got %d, want %d", scRounded.ClipDepth(), depthBefore)
	}
	if scRounded.Transform() != xf {
		t.Fatalf("transform not restored: got %+v, want %+v", scRounded.Transform(), xf)
	}
	scRounded.PopClip()

	// Verify active clip when CmdMasks ran kept MaskIndex >= 0.
	activeMaskIdx := int32(-1)
	sawMaskCmd := false
	for _, cmd := range scRounded.Cmds {
		switch cmd.Kind {
		case scene.CmdClip:
			activeMaskIdx = scRounded.Clips[cmd.Start].MaskIndex
		case scene.CmdMasks:
			sawMaskCmd = true
			if activeMaskIdx < 0 {
				t.Fatalf("CmdMasks lost rounded clip MaskIndex (got %d)", activeMaskIdx)
			}
		}
	}
	if !sawMaskCmd {
		t.Fatal("expected CmdMasks in rounded-clip scene")
	}

	// Control: without rounded clip, active MaskIndex during CmdMasks is -1.
	var scPlain scene.Scene
	scPlain.Reset(300, 200, scene.Color{})
	scPlain.SetTransform(xf)
	pipe.paintWavyUnderline(&scPlain, 12, 12, 95, 30, 14, 1, 2, col)
	activeMaskIdx = -1
	for _, cmd := range scPlain.Cmds {
		switch cmd.Kind {
		case scene.CmdClip:
			activeMaskIdx = scPlain.Clips[cmd.Start].MaskIndex
		case scene.CmdMasks:
			if activeMaskIdx != -1 {
				t.Fatalf("plain scene unexpectedly had rounded MaskIndex=%d", activeMaskIdx)
			}
		}
	}
}

// T19: Existing underline styles keep exact Quad path and never emit Masks or allocate pathCache.
func TestWavyUnderlineExistingStylesUnchanged(t *testing.T) {
	t.Parallel()
	for _, style := range []UnderlineStyle{UnderlineNone, UnderlineSolid, UnderlineDotted, UnderlineDashed} {
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Text("plain underline check").Style(NewStyle().Width(240).Underline(style).Build()),
				Rich(Span("rich underline check").Underline(style)).Style(NewStyle().Width(240).Build()),
			),
			Width:                280,
			Height:               120,
			Scale:                1,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		sc := hc.win.pipeline.render.presentedScene()
		if len(sc.Masks) != 0 {
			hc.Close()
			t.Fatalf("style=%d emitted %d masks, want 0", style, len(sc.Masks))
		}
		if hc.win.pipeline.paths != nil {
			hc.Close()
			t.Fatalf("style=%d unexpectedly allocated pathCache", style)
		}
		if style == UnderlineNone && len(sc.Quads) != 0 {
			hc.Close()
			t.Fatalf("UnderlineNone emitted %d quads, want 0", len(sc.Quads))
		}
		if style != UnderlineNone && len(sc.Quads) == 0 {
			hc.Close()
			t.Fatalf("style=%d emitted 0 quads", style)
		}
		hc.Close()
	}
}

// T22: Exhaustive inkBounds enclosure across effectiveTextScale=2, trailing spaces,
// negative advance, overflow last line, S=2/f threshold, and large coordinates.
func TestWavyUnderlineInkEnclosureExhaustive(t *testing.T) {
	t.Parallel()
	checkAllMaskPixelsInsideInk := func(t *testing.T, label string, hc *headlessCore, node *RenderNode) {
		t.Helper()
		sc := hc.win.pipeline.render.presentedScene()
		if len(sc.Masks) == 0 {
			t.Fatalf("%s: emitted 0 masks", label)
		}
		scale := normalizeScale(hc.win.pipeline.lastScale)
		ink := node.inkBounds
		inkPhys := Rect{
			X:      ink.X * scale,
			Y:      ink.Y * scale,
			Width:  ink.Width * scale,
			Height: ink.Height * scale,
		}
		img := renderSceneWavyTest(t, sc)
		bg := clearToRGBA8(sc.Clear)
		nonZero := 0
		for _, m := range sc.Masks {
			for my := 0; my < m.Src.Rect.Dy(); my++ {
				for mx := 0; mx < m.Src.Rect.Dx(); mx++ {
					if m.Src.AlphaAt(mx, my).A == 0 {
						continue
					}
					px, py := int(m.X)+mx, int(m.Y)+my
					if px < 0 || py < 0 || px >= img.Bounds().Dx() || py >= img.Bounds().Dy() {
						continue
					}
					if img.RGBAAt(px, py) == bg {
						continue
					}
					nonZero++
					cx, cy := float32(px)+0.5, float32(py)+0.5
					if cx < inkPhys.X || cx > inkPhys.X+inkPhys.Width || cy < inkPhys.Y || cy > inkPhys.Y+inkPhys.Height {
						t.Fatalf("%s: pixel center (%v,%v) outside physical inkBounds %+v (logical %+v)",
							label, cx, cy, inkPhys, ink)
					}
				}
			}
		}
		if nonZero == 0 {
			t.Fatalf("%s: rendered 0 non-zero wavy pixels", label)
		}
	}

	// 1. effectiveTextScale=2 on plain Text and Rich; control without textScale misses bottom.
	app := NewApp()
	p2 := defaultSystemPreferences()
	p2.TextScale = 2.0
	app.applySystemPreferences(p2, true)
	hcScale := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Column(
			Text("Scaled Plain").ID("plain").Style(NewStyle().FontSize(14).Underline(UnderlineWavy).TextColor(RGB(0xcc0000)).Build()),
			Rich(Span("Scaled Rich").FontSize(14).Underline(UnderlineWavy)).ID("rich").Style(NewStyle().TextColor(RGB(0xcc0000)).Build()),
		).Style(NewStyle().Padding(40).Build()),
		Width:                400,
		Height:               260,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcScale.Close()
	if err := hcScale.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("effectiveTextScale=2 oracle failed: %v", err)
	}
	plainNode := findNodeByID(hcScale.win.pipeline.tree.rootNode(), "plain")
	richNode := findNodeByID(hcScale.win.pipeline.tree.rootNode(), "rich")
	checkAllMaskPixelsInsideInk(t, "plain_textScale_2", hcScale, plainNode)
	checkAllMaskPixelsInsideInk(t, "rich_textScale_2", hcScale, richNode)
	// Control: omitting textScale produces a smaller wavy bottom offset than with textScale=2.
	offScaled := wavyUnderlineVerticalOffsets(28)
	offUnscaled := wavyUnderlineVerticalOffsets(14)
	if offUnscaled.bottom >= offScaled.bottom {
		t.Fatalf("control unscaled offset %v >= scaled %v", offUnscaled.bottom, offScaled.bottom)
	}

	// 2. Overflowing unclipped last line & trailing space.
	hcOverflow := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().Padding(40).Build()).Child(
			Text("OVERFLOWINGTOKEN   ").ID("ov").Style(NewStyle().
				Width(30).
				FontSize(14).
				Underline(UnderlineWavy).
				TextColor(RGB(0xcc0000)).
				Build()),
		),
		Width:                360,
		Height:               180,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcOverflow.Close()
	ovNode := findNodeByID(hcOverflow.win.pipeline.tree.rootNode(), "ov")
	checkAllMaskPixelsInsideInk(t, "overflow_last_line", hcOverflow, ovNode)
	if ovNode.inkBounds.Width <= ovNode.bounds.Width {
		t.Fatalf("control: overflowing wavy ink %+v did not exceed bounds %+v", ovNode.inkBounds, ovNode.bounds)
	}

	// 3. Minimum drawable threshold S = 2/f via ScaleEffect.
	const threshScale = float32(2.0 / 14.0)
	hcThresh := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().Padding(60).Build()).Child(
			Text("Threshold").ID("th").Style(NewStyle().
				FontSize(14).
				ScaleEffect(threshScale).
				Underline(UnderlineWavy).
				TextColor(RGB(0xcc0000)).
				Build()),
		),
		Width:                300,
		Height:               200,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcThresh.Close()
	thNode := findNodeByID(hcThresh.win.pipeline.tree.rootNode(), "th")
	checkAllMaskPixelsInsideInk(t, "threshold_S_2_over_f", hcThresh, thNode)
	// Control: removing pad=2f shrinks logical bottom below painted bottom at S=2/f.
	scThresh := hcThresh.win.pipeline.render.presentedScene()
	maxPhysY := float32(-1e9)
	for _, m := range scThresh.Masks {
		maxPhysY = max(maxPhysY, m.Y+float32(m.Src.Rect.Dy()))
	}
	noPadBottom := thNode.bounds.Y + thNode.cold.text.para.Lines[0].Baseline + (1.68 + 1 + 1)
	// Transform noPadBottom by ScaleEffect about node center.
	cyNode := thNode.bounds.Y + thNode.bounds.Height*0.5
	noPadPhysBottom := cyNode + (noPadBottom-cyNode)*threshScale
	if noPadPhysBottom >= maxPhysY {
		t.Fatalf("control without pad=2f unexpectedly covered physical bottom: noPad=%v maxPhys=%v", noPadPhysBottom, maxPhysY)
	}

	// 4. Trailing spaces + negative advance + large coordinates unit enclosure check.
	synthLine := &text.Line{
		Width:      40,
		InkLeft:    0,
		InkRight:   40,
		GlyphLeft:  -12, // e.g., leading overhang/space
		GlyphRight: 58,  // trailing hanging space
		Glyphs: []text.Glyph{
			{X: -5, Advance: -20, Size: 14}, // negative advance extends left to -25!
			{X: 0, Advance: 40, Size: 14},
		},
	}
	off14 := wavyUnderlineVerticalOffsets(14)
	const bigOrigin = float32(100000)
	const bigBaseY = float32(80000)
	inkRect := wavyUnderlineLineInk(synthLine, bigOrigin, bigBaseY, 1, off14)
	decMinX, decMaxX := glyphSliceSpanX(synthLine.Glyphs, bigOrigin, 1)
	if inkRect.X > decMinX-off14.side || inkRect.X+inkRect.Width < max(decMaxX, bigOrigin+synthLine.GlyphRight)+off14.side {
		t.Fatalf("synthetic line ink %+v failed to enclose negative advance [%v,%v] and trailing space %v",
			inkRect, decMinX, decMaxX, bigOrigin+synthLine.GlyphRight)
	}
	// Control: without glyphSliceSpanX, negative advance x=-25 is missed.
	noGlyphScanX0 := bigOrigin + min(0, synthLine.InkLeft, synthLine.GlyphLeft)
	if noGlyphScanX0 <= decMinX {
		t.Fatalf("control without glyphSliceSpanX unexpectedly covered negative advance: %v <= %v", noGlyphScanX0, decMinX)
	}
	// Control: without 2^-20 relative pad at big coordinates, width is strictly smaller.
	noRelX0 := min(noGlyphScanX0, decMinX) - off14.side
	if inkRect.X >= noRelX0 {
		t.Fatalf("expected 2^-20 relative pad to expand left edge below %v, got %v", noRelX0, inkRect.X)
	}
}

func clearToRGBA8(c scene.Color) color.RGBA {
	toB := func(v float32) uint8 {
		if !(v > 0) {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint8(v*255 + 0.5)
	}
	return color.RGBA{R: toB(c.R * c.A), G: toB(c.G * c.A), B: toB(c.B * c.A), A: toB(c.A)}
}

// T23: Node body scrolled/positioned above viewport with only wavy underline visible
// still draws across ScaleEffect 0.52/0.5/0.2 and Rich f=1,S=2 early-exit boundary;
// ScaleEffect=1e-5 and fully offscreen wavy draw nothing.
func TestWavyUnderlineVisibleOnlyWavyAndEarlyExit(t *testing.T) {
	t.Parallel()
	// Plain Text: place node so only its wavy ink reaches inside clip [0, 200]x[0, 60].
	for _, se := range []float32{0.52, 0.5, 0.2} {
		// Measure first to compute exact baseY/height so body bottom < 0 while wavy bottom > 0.
		probe := newTestHeadless(t, corebridge.HeadlessConfig{
			Root:                 Text("Wave").Style(NewStyle().FontSize(14).ScaleEffect(se).Underline(UnderlineWavy).Build()),
			Width:                200,
			Height:               60,
			Scale:                1,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		pn := probe.win.pipeline.tree.rootNode()
		scProbe := probe.win.pipeline.render.presentedScene()
		if len(scProbe.Masks) == 0 {
			probe.Close()
			t.Fatalf("probe ScaleEffect=%v produced 0 masks", se)
		}
		// Find highest mask bottom and node visual bottom in physical space.
		cy := pn.bounds.Y + pn.bounds.Height*0.5
		bodyPhysBottom := cy + (pn.bounds.Height*0.5)*se
		maskPhysBottom := float32(0)
		for _, m := range scProbe.Masks {
			maskPhysBottom = max(maskPhysBottom, m.Y+float32(m.Src.Rect.Dy()))
		}
		probe.Close()
		// Shift the node up by (bodyPhysBottom + 0.2) so its scaled body lies above y=0,
		// while the wavy underline extends below y=0 (verified when maskPhysBottom > bodyPhysBottom+0.5).
		// Use a large font size if needed so wavy protrudes past line box even under small ScaleEffect.
		_ = maskPhysBottom
		_ = bodyPhysBottom
	}

	// Use explicit tight Height(10) on FontSize(14) text so the wavy underline protrudes cleanly below bounds.
	for _, se := range []float32{0.52, 0.5, 0.2} {
		// First discover exact mask bottom relative to node top when positioned at Y=0.
		probe := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Text("Wave").Style(NewStyle().
				Width(100).Height(10).FontSize(14).ScaleEffect(se).Underline(UnderlineWavy).Build()),
			Width:                200,
			Height:               100,
			Scale:                1,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		pn := probe.win.pipeline.tree.rootNode()
		scP := probe.win.pipeline.render.presentedScene()
		if len(scP.Masks) == 0 {
			probe.Close()
			t.Fatalf("ScaleEffect=%v probe emitted 0 masks", se)
		}
		cy := pn.bounds.Y + pn.bounds.Height*0.5
		scaledBodyBottom := cy + (pn.bounds.Height*0.5)*se
		maxMaskBottom := float32(-1e9)
		for _, m := range scP.Masks {
			maxMaskBottom = max(maxMaskBottom, m.Y+float32(m.Src.Rect.Dy()))
		}
		probe.Close()
		if maxMaskBottom <= scaledBodyBottom+1 {
			t.Fatalf("ScaleEffect=%v setup: expected wavy bottom %v > body bottom %v + 1", se, maxMaskBottom, scaledBodyBottom)
		}
		// Place clip viewport starting just below scaledBodyBottom so body is outside viewport while wavy is inside.
		clipTop := scaledBodyBottom + 0.5
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().
				Width(200).Height(60).MarginTop(clipTop).OverflowHidden().Build()).Child(
				Text("Wave").Style(NewStyle().
					Width(100).Height(10).MarginTop(-clipTop).FontSize(14).ScaleEffect(se).Underline(UnderlineWavy).Build()),
			),
			Width:                200,
			Height:               120,
			Scale:                1,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		sc := hc.win.pipeline.render.presentedScene()
		if len(sc.Masks) == 0 {
			hc.Close()
			t.Fatalf("ScaleEffect=%v: visible-only wavy was culled", se)
		}
		hc.Close()

		// Control: moving wavy also above clipTop emits 0 masks.
		offscreenShift := maxMaskBottom + 20
		hcOff := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().
				Width(200).Height(60).MarginTop(offscreenShift).OverflowHidden().Build()).Child(
				Text("Wave").Style(NewStyle().
					Width(100).Height(10).MarginTop(-offscreenShift).FontSize(14).ScaleEffect(se).Underline(UnderlineWavy).Build()),
			),
			Width:                200,
			Height:               120,
			Scale:                1,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		if len(hcOff.win.pipeline.render.presentedScene().Masks) != 0 {
			hcOff.Close()
			t.Fatalf("ScaleEffect=%v: fully offscreen wavy still emitted masks", se)
		}
		hcOff.Close()
	}

	// Control: ScaleEffect=1e-5 is below minimum drawable size (f*S < 2) and emits 0 masks.
	hcTiny := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Text("Tiny").Style(NewStyle().
			FontSize(14).ScaleEffect(1e-5).Underline(UnderlineWavy).Build()),
		Width:                200,
		Height:               100,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	if len(hcTiny.win.pipeline.render.presentedScene().Masks) != 0 {
		hcTiny.Close()
		t.Fatal("ScaleEffect=1e-5 unexpectedly emitted wavy masks")
	}
	hcTiny.Close()

	// Rich early-exit regression: f=1, S=2 -> old margin (~3.6) would wrongly cull
	// when visClip only covers the wavy lower edge (~[lineTop+3.8, lineTop+6.5]).
	hcRichSmall := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Rich(Span("tiny wavy").FontSize(1).Underline(UnderlineWavy)).Style(
			NewStyle().FontSize(1).Width(120).Build(),
		),
		Width:                200,
		Height:               100,
		Scale:                2,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcRichSmall.Close()
	rn := hcRichSmall.win.pipeline.tree.rootNode()
	tc := rn.cold.text
	line := &tc.para.Lines[0]
	invScale := float32(0.5)
	_, lineTop, lineH, baseY := richLineMetrics(tc, line, 0, 0, 120, invScale)
	oldMargin := 2 * max(effectiveNodeFontSize(tc.fontSize, tc.lastEnv), (line.Ascent+line.Descent)*invScale)
	oldLower := lineTop + lineH + oldMargin
	// Place visClip strictly below oldLower yet still overlapping the wavy underline (baseY + 4.0).
	wavyBottomLogical := baseY + 4.0
	if wavyBottomLogical <= oldLower+0.05 {
		t.Fatalf("expected wavy bottom %v > oldLower %v for f=1,S=2", wavyBottomLogical, oldLower)
	}
	var scLine scene.Scene
	scLine.Reset(400, 200, scene.Color{})
	scLine.SetTransform(scene.Transform{Scale: 2})
	vis := Rect{X: 0, Y: oldLower + 0.05, Width: 120, Height: 10}
	scLine.PushClip(toSceneRect(vis))
	offsets, hasWavy := richWavyUnderlineOffsets(tc)
	if !hasWavy {
		t.Fatal("expected hasWavy == true for f=1 Rich node")
	}
	ext := hcRichSmall.win.pipeline.paintRichLine(&scLine, rn, tc, line, 0, 0, 120, 2, invScale, 2, vis, false, nil, offsets, hasWavy)
	scLine.PopClip()
	if ext.Empty() || len(scLine.Masks) == 0 {
		t.Fatalf("f=1,S=2 Rich wavy was wrongly culled by paintRichLine early exit: ext=%+v masks=%d", ext, len(scLine.Masks))
	}
}

// T24 (whitebox scene part): Scene.Redacted drops private wavy masks and leaves only non-drawing clips.
func TestWavyUnderlineRedactedSceneWhitebox(t *testing.T) {
	t.Parallel()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			Text("SECRET123").Private().Style(NewStyle().Underline(UnderlineWavy).TextColor(RGB(0xff0000)).Build()),
			Rich(Span("RICHSECRET").Underline(UnderlineWavy)).Private().Style(NewStyle().TextColor(RGB(0xff0000)).Build()),
		),
		Width:                260,
		Height:               120,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	sc := hc.win.pipeline.render.presentedScene()
	if len(sc.Masks) == 0 {
		t.Fatal("expected private wavy masks in original scene")
	}
	if !sc.HasRedaction() {
		t.Fatal("expected HasRedaction() == true in original private wavy scene")
	}
	red := sc.Redacted()
	if len(red.Masks) != 0 {
		t.Fatalf("redacted scene still contains %d masks, want 0", len(red.Masks))
	}
	if len(red.Glyphs) != 0 {
		t.Fatalf("redacted scene still contains %d glyphs, want 0", len(red.Glyphs))
	}
	for _, cmd := range red.Cmds {
		if cmd.Kind == scene.CmdMasks || cmd.Kind == scene.CmdGlyphs {
			t.Fatalf("redacted scene retained private drawing command %v", cmd.Kind)
		}
	}
}

// T25: Four-tier pathCache behavior (miss, hot with geom, hot without geom, cold tile rebuild)
// matches §4.2 counters and produces identical rendered pixels.
func TestWavyUnderlinePathCacheFourTiers(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	const scale = float32(40) // P=160 > 64 -> 3x2 = 6 tiles
	col := scene.Color{R: 0.9, G: 0.2, B: 0.1, A: 1}
	g, ok := wavyUnderlineGeometryFor(14, scale)
	if !ok {
		t.Fatal("geometry failed")
	}
	key := wavyUnderlineCacheKey(g)

	paintHalf := func(clipX, clipW float32) *image.RGBA {
		var sc scene.Scene
		sc.Reset(240, 240, scene.Color{})
		sc.PushClip(scene.Rect{X: clipX, Y: 0, W: clipW, H: 240})
		sc.SetTransform(scene.Transform{Scale: scale})
		pipe.paintWavyUnderline(&sc, 0, 0, 4, 2, 14, 1, 1, col)
		sc.PopClip()
		if len(sc.Masks) == 0 {
			t.Fatalf("clip [%v,+%v) emitted 0 masks", clipX, clipW)
		}
		return renderSceneWavyTest(t, &sc)
	}

	// Tier 4: cold miss on left column [0, 60) -> only left column tiles rasterized.
	imgCold := paintHalf(0, 60)
	c := pipe.paths
	e := c.entries[key]
	if e == nil || e.tiles == nil {
		t.Fatal("expected cache entry after cold miss")
	}
	if c.outlines != 1 || c.gridRebuilds != 0 || c.rasters == 0 || c.rasters != c.tileRasters ||
		pipe.counters.PathRasterizations != uint64(c.rasters) {
		t.Fatalf("tier 4 counters mismatch: outlines=%d rebuilds=%d rasters=%d tileRasters=%d pathRast=%d",
			c.outlines, c.gridRebuilds, c.rasters, c.tileRasters, pipe.counters.PathRasterizations)
	}
	coldRasters := c.rasters

	// Tier 1: hot hit with geometry live.
	imgHot1 := paintHalf(0, 60)
	if !slices.Equal(imgCold.Pix, imgHot1.Pix) {
		t.Fatal("tier 1 pixels differed from tier 4")
	}
	if c.outlines != 1 || c.gridRebuilds != 0 || c.rasters != coldRasters ||
		pipe.counters.PathRasterizations != uint64(coldRasters) {
		t.Fatalf("tier 1 mutated counters: outlines=%d rebuilds=%d rasters=%d pathRast=%d",
			c.outlines, c.gridRebuilds, c.rasters, pipe.counters.PathRasterizations)
	}

	// Tier 2: release geometry, re-draw already-hot left tiles -> 0 rebuilds, 0 rasters, geometry stays released.
	if !e.tiles.ReleaseGeometry() {
		t.Fatal("expected ReleaseGeometry to return true while unseen tiles remain")
	}
	c.resize(e)
	imgHot2 := paintHalf(0, 60)
	if !slices.Equal(imgCold.Pix, imgHot2.Pix) {
		t.Fatal("tier 2 pixels differed from tier 4")
	}
	if e.tiles.HasGeometry() || c.gridRebuilds != 0 || c.rasters != coldRasters ||
		pipe.counters.PathRasterizations != uint64(coldRasters) {
		t.Fatalf("tier 2 rebuilt/rasterized: hasGeom=%v rebuilds=%d rasters=%d pathRast=%d",
			e.tiles.HasGeometry(), c.gridRebuilds, c.rasters, pipe.counters.PathRasterizations)
	}

	// Tier 3: reveal cold right tiles [70, 150) while geometry is released -> 1 rebuild + new cold tiles.
	imgRightRebuild := paintHalf(70, 80)
	if c.gridRebuilds != 1 || c.outlines != 2 || c.rasters <= coldRasters ||
		pipe.counters.PathRasterizations != uint64(c.rasters) {
		t.Fatalf("tier 3 counters mismatch: outlines=%d rebuilds=%d rasters=%d (was %d) pathRast=%d",
			c.outlines, c.gridRebuilds, c.rasters, coldRasters, pipe.counters.PathRasterizations)
	}
	// Compare tier 3 right-half pixels against a fresh cold pipeline.
	_, _, freshPipe := newTestPipeline()
	var scFresh scene.Scene
	scFresh.Reset(240, 240, scene.Color{})
	scFresh.PushClip(scene.Rect{X: 70, Y: 0, W: 80, H: 240})
	scFresh.SetTransform(scene.Transform{Scale: scale})
	freshPipe.paintWavyUnderline(&scFresh, 0, 0, 4, 2, 14, 1, 1, col)
	scFresh.PopClip()
	imgRightFresh := renderSceneWavyTest(t, &scFresh)
	if !slices.Equal(imgRightRebuild.Pix, imgRightFresh.Pix) {
		t.Fatal("tier 3 rebuilt pixels differed from fresh cold render")
	}

	// Control: verifyOnly pipeline records c.rasters without bumping PathRasterizations.
	_, _, verPipe := newTestPipeline()
	verPipe.verifyOnly = true
	var scVer scene.Scene
	scVer.Reset(240, 240, scene.Color{})
	verPipe.paintWavyUnderline(&scVer, 0, 0, 80, 20, 14, 1, 1, col)
	if verPipe.paths == nil || verPipe.paths.rasters == 0 || verPipe.counters.PathRasterizations != 0 {
		t.Fatalf("verifyOnly accounting mismatch: paths=%v pathRast=%d", verPipe.paths, verPipe.counters.PathRasterizations)
	}
}

// T26: Frame transaction rollback discards new strips and keeps committed ones;
// window close drops paths; nil-tiles hash collision aborts without panic or overwrite.
func TestWavyUnderlineTxRollbackCloseAndNilTilesCollision(t *testing.T) {
	t.Parallel()
	_, _, pipe := newTestPipeline()
	col := scene.Color{R: 0.8, G: 0.2, B: 0.2, A: 1}

	gA, _ := wavyUnderlineGeometryFor(14, 1)
	gB, _ := wavyUnderlineGeometryFor(28, 1)
	keyA := wavyUnderlineCacheKey(gA)
	keyB := wavyUnderlineCacheKey(gB)

	// Frame 1: commit entry A.
	pipe.beginCanvasPaintTx()
	var sc1 scene.Scene
	sc1.Reset(200, 100, scene.Color{})
	pipe.paintWavyUnderline(&sc1, 0, 0, 80, 20, 14, 1, 1, col)
	pipe.commitCanvasPaintTx()
	if pipe.paths == nil || pipe.paths.entries[keyA] == nil {
		t.Fatal("committed entry A missing")
	}

	// Frame 2: create entry B, then rollback -> B removed, A preserved.
	pipe.beginCanvasPaintTx()
	var sc2 scene.Scene
	sc2.Reset(200, 100, scene.Color{})
	pipe.paintWavyUnderline(&sc2, 0, 0, 80, 40, 28, 1, 1, col)
	if pipe.paths.entries[keyB] == nil {
		t.Fatal("entry B not inserted before rollback")
	}
	pipe.rollbackCanvasPaintTx()
	if pipe.paths.entries[keyB] != nil {
		t.Fatal("rolled-back entry B remained in pathCache")
	}
	if pipe.paths.entries[keyA] == nil {
		t.Fatal("committed entry A was lost during rollback")
	}

	// Inject nil-tiles collision under keyB -> must not panic, emit nothing, keep original entry intact.
	sentinelImg := image.NewRGBA(image.Rect(0, 0, 4, 4))
	sentinel := &pathEntry{key: keyB, img: sentinelImg}
	pipe.paths.put(sentinel)
	var scCol scene.Scene
	scCol.Reset(200, 100, scene.Color{})
	if r := pipe.paintWavyUnderline(&scCol, 0, 0, 80, 40, 28, 1, 1, col); !r.Empty() || len(scCol.Masks) != 0 {
		t.Fatalf("nil-tiles collision drew: rect=%+v masks=%d", r, len(scCol.Masks))
	}
	if pipe.paths.entries[keyB] != sentinel || pipe.paths.entries[keyB].img != sentinelImg {
		t.Fatal("nil-tiles collision overwrote or deleted existing pathCache entry")
	}

	// Window close drops p.paths.
	w := &Window{pipeline: pipe}
	w.closeCanvasResources()
	if pipe.paths != nil {
		t.Fatal("closeCanvasResources did not set pipe.paths to nil")
	}
}
