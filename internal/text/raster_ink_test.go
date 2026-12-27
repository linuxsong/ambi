package text

import (
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestFontSystemGlyphInkBoundsCoversRasterizedMask(t *testing.T) {
	// 1. nil receiver and invalid queries.
	var nilFS *FontSystem
	if _, _, _, _, ok := nilFS.GlyphInkBounds(scene.GlyphKey{Face: 1, Glyph: 1, Size: 16}); ok {
		t.Fatal("nil FontSystem must return ok=false")
	}

	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: 0, Glyph: 1, Size: 16}); ok {
		t.Fatal("Face=0 must return ok=false")
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: 0, Glyph: 1, Size: 16}); ok {
		t.Fatal("RasterizeGlyph(Face=0) must return ok=false")
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: 999999, Glyph: 1, Size: 16}); ok {
		t.Fatal("out-of-range Face must return ok=false")
	}

	// 2. Built-in icon faces (valid + invalid parameters) must tightly cover RasterizeGlyph.
	iconCases := []struct {
		name   string
		key    scene.GlyphKey
		wantOK bool
	}{
		{"icon_valid", scene.GlyphKey{Face: IconFace, Glyph: uint32(IconCheck), Size: 16}, true},
		{"icon_invalid_id", scene.GlyphKey{Face: IconFace, Glyph: 0, Size: 16}, false},
		{"icon_invalid_size", scene.GlyphKey{Face: IconFace, Glyph: uint32(IconCheck), Size: 0}, false},
		{"caption_valid", scene.GlyphKey{Face: CaptionIconFace, Glyph: uint32(IconWindows10Close-IconWindows10Minimize) | (6 << 3), Size: 16}, true},
		{"caption_invalid_size", scene.GlyphKey{Face: CaptionIconFace, Glyph: 0, Size: 0}, false},
		{"gnome_valid", scene.GlyphKey{Face: gnomeCaptionIconFace, Glyph: 0, Size: 16}, true},
		{"gnome_invalid_id", scene.GlyphKey{Face: gnomeCaptionIconFace, Glyph: 99, Size: 16}, false},
	}
	for _, tc := range iconCases {
		t.Run(tc.name, func(t *testing.T) {
			x0, y0, x1, y1, ok := fs.GlyphInkBounds(tc.key)
			if ok != tc.wantOK {
				t.Fatalf("GlyphInkBounds(%+v) ok=%v, want %v", tc.key, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			for sub := range uint8(scene.SubpixelPhases) {
				k := tc.key
				k.SubX = sub
				m, ox, oy, rok := fs.RasterizeGlyph(k)
				if !rok || m == nil {
					t.Fatalf("RasterizeGlyph(%+v) failed", k)
				}
				rx0, ry0 := ox, oy
				rx1, ry1 := ox+m.Bounds().Dx(), oy+m.Bounds().Dy()
				if x0 > rx0 || y0 > ry0 || x1 < rx1 || y1 < ry1 {
					t.Fatalf("icon bounds [%d,%d)x[%d,%d) did not cover rasterized [%d,%d)x[%d,%d)",
						x0, x1, y0, y1, rx0, rx1, ry0, ry1)
				}
			}
		})
	}

	// 3. Regular, bold/synthetic-bold, italic/oblique, and space glyphs across all subpixel phases.
	styles := []Style{
		{Size: 16},
		{Size: 22, Weight: WeightBold},
		{Size: 18, Italic: true},
		{Size: 24, Weight: WeightBold, Italic: true},
	}
	var sampleGlyph scene.GlyphKey
	var spaceGlyph scene.GlyphKey
	for _, st := range styles {
		para := fs.Layout("AWgjpqM ", st, LayoutOptions{MaxWidth: 400})
		for _, line := range para.Lines {
			for _, g := range line.Glyphs {
				key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}
				bx0, by0, bx1, by1, bok := fs.GlyphInkBounds(key)
				for sub := range uint8(scene.SubpixelPhases) {
					k := key
					k.SubX = sub
					m, ox, oy, rok := fs.RasterizeGlyph(k)
					if !rok {
						if spaceGlyph.Face == 0 {
							spaceGlyph = key
						}
						continue
					}
					if sampleGlyph.Face == 0 {
						sampleGlyph = key
					}
					if !bok {
						t.Fatalf("GlyphInkBounds returned ok=false for rasterizable glyph %+v", k)
					}
					rx0, ry0 := ox, oy
					rx1, ry1 := ox+m.Bounds().Dx(), oy+m.Bounds().Dy()
					if bx0 > rx0 || by0 > ry0 || bx1 < rx1 || by1 < ry1 {
						t.Fatalf("GlyphInkBounds [%d,%d)x[%d,%d) failed to cover sub=%d mask [%d,%d)x[%d,%d) for %+v",
							bx0, bx1, by0, by1, sub, rx0, rx1, ry0, ry1, k)
					}
				}
			}
		}
	}
	if sampleGlyph.Face == 0 || spaceGlyph.Face == 0 {
		t.Fatalf("failed to collect sample (%+v) and space (%+v) glyphs", sampleGlyph, spaceGlyph)
	}

	// Space glyph has no ink -> ok=false.
	if _, _, _, _, ok := fs.GlyphInkBounds(spaceGlyph); ok {
		t.Fatalf("space glyph %+v must return ok=false", spaceGlyph)
	}

	// Zero-alloc check on warm loaded face.
	if allocs := testing.AllocsPerRun(50, func() {
		_, _, _, _, _ = fs.GlyphInkBounds(sampleGlyph)
	}); allocs != 0 {
		t.Fatalf("warm GlyphInkBounds allocated %v allocs/op, want 0", allocs)
	}

	// 4. Pure rasterizer expansion logic (P1-2: native DW/FreeType 1px grid-fit & small-size syntheticBold floor)
	// plus direct synthetic bold expansion verified against RasterizeGlyph at both normal and small (<24px) sizes.
	baseBox := box{x0: 1, y0: -10, x1: 9, y1: 2}
	if x0, y0, x1, y1 := expandGlyphInkBoxForRasterizer(baseBox, 16, false, false); x0 != 1 || y0 != -10 || x1 != 10 || y1 != 2 {
		t.Fatalf("plain expansion = (%d,%d,%d,%d), want (1,-10,10,2)", x0, y0, x1, y1)
	}
	if x0, y0, x1, y1 := expandGlyphInkBoxForRasterizer(baseBox, 16, true, false); x0 != 0 || y0 != -11 || x1 != 11 || y1 != 3 {
		t.Fatalf("nativeGridFit expansion = (%d,%d,%d,%d), want (0,-11,11,3)", x0, y0, x1, y1)
	}
	if x0, y0, x1, y1 := expandGlyphInkBoxForRasterizer(baseBox, 12, false, true); x0 != 0 || y0 != -11 || x1 != 11 || y1 != 3 {
		t.Fatalf("small syntheticBold expansion = (%d,%d,%d,%d), want (0,-11,11,3)", x0, y0, x1, y1)
	}
	if x0, y0, x1, y1 := expandGlyphInkBoxForRasterizer(baseBox, 12, true, true); x0 != -1 || y0 != -12 || x1 != 12 || y1 != 4 {
		t.Fatalf("nativeGridFit + small syntheticBold expansion = (%d,%d,%d,%d), want (-1,-12,12,4)", x0, y0, x1, y1)
	}
	if x0, y0, x1, y1 := expandGlyphInkBoxForRasterizer(baseBox, 28, false, true); x0 != 1 || y0 != -10 || x1 != 10 || y1 != 2 {
		t.Fatalf("large syntheticBold expansion = (%d,%d,%d,%d), want (1,-10,10,2)", x0, y0, x1, y1)
	}

	fs.mu.Lock()
	origRec := fs.faces[sampleGlyph.Face-1]
	origBold := origRec.syntheticBold
	origRec.syntheticBold = true
	if origRec.spec != nil {
		origRec.spec.syntheticBold = true
	}
	fs.mu.Unlock()
	for _, sz := range []float32{sampleGlyph.Size, 12} {
		probe := sampleGlyph
		probe.Size = sz
		bx0, by0, bx1, by1, bok := fs.GlyphInkBounds(probe)
		if !bok {
			t.Fatalf("synthetic bold size=%v GlyphInkBounds returned ok=false", sz)
		}
		for sub := range uint8(scene.SubpixelPhases) {
			k := probe
			k.SubX = sub
			m, ox, oy, rok := fs.RasterizeGlyph(k)
			if !rok {
				t.Fatalf("synthetic bold RasterizeGlyph(%+v) failed", k)
			}
			if bx0 > ox || by0 > oy || bx1 < ox+m.Bounds().Dx() || by1 < oy+m.Bounds().Dy() {
				t.Fatalf("synthetic bold size=%v bounds [%d,%d)x[%d,%d) missed mask [%d,%d)x[%d,%d)",
					sz, bx0, bx1, by0, by1, ox, ox+m.Bounds().Dx(), oy, oy+m.Bounds().Dy())
			}
		}
	}
	fs.mu.Lock()
	origRec.syntheticBold = origBold
	if origRec.spec != nil {
		origRec.spec.syntheticBold = origBold
	}
	fs.mu.Unlock()

	// 5. LRU eviction fallback via rasterSpecs (r == nil), including valid glyph, space glyph, and missing spec.
	fs.mu.Lock()
	saved := fs.faces[sampleGlyph.Face-1]
	fs.faces[sampleGlyph.Face-1] = nil
	fs.mu.Unlock()

	ex0, ey0, ex1, ey1, eok := fs.GlyphInkBounds(sampleGlyph)
	if !eok || ex1 <= ex0 || ey1 <= ey0 {
		t.Fatalf("evicted rasterSpecs fallback failed: (%d,%d,%d,%d,%v)", ex0, ey0, ex1, ey1, eok)
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: sampleGlyph.Face, Glyph: spaceGlyph.Glyph, Size: spaceGlyph.Size}); ok {
		t.Fatal("evicted rasterSpecs space glyph must return ok=false")
	}

	// Evicted face with no published spec returns ok=false.
	fs.mu.Lock()
	fs.faces = append(fs.faces, nil)
	noSpecFaceID := uint32(len(fs.faces))
	// Unloadable faceRec (corrupt font bytes) triggers fs.load(r) == nil path.
	badRec := &faceRec{id: uint32(len(fs.faces) + 1), data: []byte("not-a-font")}
	fs.faces = append(fs.faces, badRec)
	badFaceID := badRec.id
	fs.faces[sampleGlyph.Face-1] = saved
	fs.mu.Unlock()

	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: noSpecFaceID, Glyph: 1, Size: 16}); ok {
		t.Fatal("evicted face without spec must return ok=false")
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: badFaceID, Glyph: 1, Size: 16}); ok {
		t.Fatal("unloadable faceRec must return ok=false")
	}

	// 6. Closed FontSystem returns ok=false.
	fs.Close()
	if _, _, _, _, ok := fs.GlyphInkBounds(sampleGlyph); ok {
		t.Fatal("closed FontSystem must return ok=false")
	}
}
