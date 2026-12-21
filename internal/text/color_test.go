package text

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"io"
	"math"
	"runtime"
	"testing"

	"github.com/go-text/typesetting/font"
	"golang.org/x/image/font/gofont/goregular"
)

func glyphPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestDecodePNGLimits(t *testing.T) {
	for _, size := range []image.Point{{maxMask, 1}, {1, maxMask}, {2048, 2048}} {
		got := decodePNG(glyphPNG(t, size.X, size.Y))
		if got == nil || got.Bounds().Size() != size {
			t.Errorf("did not decode glyph at limit %v", size)
		}
	}
	for _, size := range []image.Point{
		{maxMask + 1, 1}, {1, maxMask + 1},
		{1985, 2113}, // 4,194,305 pixels, exactly one above the area limit.
	} {
		got := decodePNGWith(glyphPNG(t, size.X, size.Y), func(io.Reader) (image.Image, error) {
			t.Fatalf("full decode reached for oversized glyph %v", size)
			return nil, nil
		})
		if got != nil {
			t.Errorf("accepted oversized glyph %v", size)
		}
	}
}

func TestDecodePNGFailures(t *testing.T) {
	data := glyphPNG(t, 1, 1)
	if decodePNG(nil) != nil || decodePNG(data[:len(data)-1]) != nil {
		t.Fatal("accepted invalid or truncated glyph PNG")
	}
	if got := decodePNGWith(data, func(io.Reader) (image.Image, error) {
		return image.NewGray(image.Rect(0, 0, 2, 1)), nil
	}); got != nil {
		t.Fatal("accepted decoded bounds different from the PNG header")
	}
	if got := decodePNGWith(data, func(io.Reader) (image.Image, error) {
		panic("decoder failure")
	}); got != nil {
		t.Fatal("got a glyph after decoder panic")
	}
}

func buildTestSBIXFont(t *testing.T) ([]byte, uint32, string) {
	t.Helper()
	const gid = 36
	const sun = '☀' // Color faces are skipped for non-emoji text.
	tabs := unpackSFNTTables(t, goregular.TTF)
	tabs["name"] = buildNameTable("BitmapTest", "BitmapTest", "Regular")
	tabs["cmap"] = buildFormat4CmapNoSpace(sun, gid)
	be := binary.BigEndian
	n := int(be.Uint16(tabs["maxp"][4:]))
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 24, 8))); err != nil {
		t.Fatal(err)
	}
	sbix := []byte{0, 1, 0, 1, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0}
	for i, ppem := range []uint16{16, 32} {
		be.PutUint32(sbix[8+i*4:], uint32(len(sbix)))
		pngBytes := data.Bytes()
		start := 4 + 4*(n+1)
		strike := make([]byte, start+8+len(pngBytes))
		be.PutUint16(strike, ppem)
		be.PutUint16(strike[2:], 72)
		copy(strike[start:], []byte{0xff, 0xfc, 0, 0, 'p', 'n', 'g', ' '})
		copy(strike[start+8:], pngBytes)
		for j := 0; j <= n; j++ {
			if j > gid {
				start = len(strike)
			}
			be.PutUint32(strike[4+4*j:], uint32(start))
		}
		sbix = append(sbix, strike...)
	}
	tabs["sbix"] = sbix
	return buildTestSFNT(tabs), gid, string(sun)
}

func TestSBIXShapeAndColorGlyphUseSameStrike(t *testing.T) {
	// Place the same 24px bitmap at x=-4 in two strikes. Its ink spans
	// twice as many ems in the smaller strike.
	fontBytes, gid, sample := buildTestSBIXFont(t)
	fs := newGoFS(t)
	defer fs.Close()
	if _, err := fs.RegisterFont(fontBytes); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ size, strike float32 }{{16, 16}, {16.25, 32}, {12.5, 16}} {
		p := fs.LayoutRuns(sample, []Run{{End: len(sample), Size: tc.size}}, Style{Family: "BitmapTest", Size: 32}, LayoutOptions{})
		line := p.Lines[0]
		g := line.Glyphs[0]
		rec := fs.faces[g.Face-1]
		if rec.family != "BitmapTest" || fs.ColorFormat(g.Face) != ColorBitmap || g.ID != gid {
			t.Fatalf("size %v: expected BitmapTest glyph %d, got %q glyph %d (format %v)", tc.size, gid, rec.family, g.ID, fs.ColorFormat(g.Face))
		}
		if x, y := rec.face.Ppem(); x != 0 || y != 0 {
			t.Fatalf("shape left the face at ppem (%d, %d)", x, y)
		}
		cg, ok := fs.ColorGlyph(g.Face, g.ID, tc.size)
		if !ok || cg.X != -4*tc.size/tc.strike || cg.W != 24*tc.size/tc.strike {
			t.Fatalf("size %v: wrong bitmap placement %+v (ok=%v)", tc.size, cg, ok)
		}
		left := g.X + float32(math.Floor(float64(cg.X))) - 0.5
		right := g.X + float32(math.Ceil(float64(cg.X+cg.W))) + 0.5
		if line.InkLeft != left || line.InkRight != right {
			t.Errorf("size %v: ink [%v,%v], want [%v,%v]", tc.size, line.InkLeft, line.InkRight, left, right)
		}
	}
}

func TestColorEmoji(t *testing.T) {
	fs := newSystemFS(t)
	if len(fs.emoji) == 0 {
		if runtime.GOOS == "windows" {
			if _, ok := dirFinder(windowsFontDirs())("seguiemj.ttf"); ok {
				t.Fatal("installed Segoe UI Emoji was not discovered")
			}
		}
		t.Skip("no color emoji font on this system")
	}
	p := fs.Layout("a😀", Style{Size: 32}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 2 {
		t.Fatalf("lines %+v", p.Lines)
	}
	a, e := p.Lines[0].Glyphs[0], p.Lines[0].Glyphs[1]
	if fs.IsColorFace(a.Face) || !fs.IsColorFace(e.Face) {
		t.Fatalf("faces: a %d color %v, emoji %d color %v", a.Face, fs.IsColorFace(a.Face), e.Face, fs.IsColorFace(e.Face))
	}
	if fs.ColorFormat(e.Face) == ColorLayers {
		layers := fs.GlyphLayers(e.Face, e.ID)
		if len(layers) < 2 {
			t.Fatalf("emoji has %d layers", len(layers))
		}
		for _, layer := range layers {
			key := sceneKey(e, 32)
			key.Glyph = uint32(layer.Glyph)
			if _, _, _, ok := fs.RasterizeGlyph(key); !ok {
				t.Errorf("emoji layer %d did not rasterize", layer.Glyph)
			}
		}
		return
	}
	cg, ok := fs.ColorGlyph(e.Face, e.ID, 32)
	if !ok || cg.Image == nil {
		t.Fatal("no color bitmap for 😀")
	}
	// About one em square, above the baseline.
	if cg.W < 24 || cg.W > 44 || cg.H < 24 || cg.H > 44 || cg.Y > -16 || cg.Y+cg.H < 0 {
		t.Fatalf("placement %+v", cg)
	}
	colored := 0
	for i := 0; i+3 < len(cg.Image.Pix); i += 4 {
		px := cg.Image.Pix[i : i+4]
		if px[3] > 200 && px[0] > 180 && px[2] < 120 { // yellow-ish
			colored++
		}
	}
	if colored < 50 {
		t.Fatalf("bitmap has %d yellow pixels", colored)
	}
	if _, ok := fs.ColorGlyph(a.Face, a.ID, 32); ok {
		t.Fatal("outline glyph reported as color")
	}
	t.Logf("emoji %+v image %v", cg, cg.Image.Bounds())
}

func TestColorGlyphNonFiniteAndBounds(t *testing.T) {
	fontBytes, gid, sample := buildTestSBIXFont(t)
	fs := newGoFS(t)
	defer fs.Close()
	if _, err := fs.RegisterFont(fontBytes); err != nil {
		t.Fatal(err)
	}
	p := fs.LayoutRuns(sample, []Run{{End: len(sample), Size: 16}}, Style{Family: "BitmapTest", Size: 16}, LayoutOptions{})
	face := p.Lines[0].Glyphs[0].Face
	if fs.ColorFormat(face) != ColorBitmap || p.Lines[0].Glyphs[0].ID != gid {
		t.Fatalf("expected ColorBitmap face for glyph %d, got face=%d format=%v id=%d",
			gid, face, fs.ColorFormat(face), p.Lines[0].Glyphs[0].ID)
	}
	if cg, ok := fs.ColorGlyph(face, gid, 16); !ok || cg.Image == nil {
		t.Fatalf("ColorGlyph failed for valid ColorBitmap size 16: ok=%v img=%v", ok, cg.Image)
	}
	for _, bad := range []float32{
		0, -1, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), maxFontSize + 1,
	} {
		if _, ok := fs.ColorGlyph(face, gid, bad); ok {
			t.Fatalf("ColorGlyph accepted invalid size %v", bad)
		}
	}

	validExt := font.GlyphExtents{XBearing: 0, YBearing: 800, Width: 800, Height: -800}
	if _, _, _, w, h, ok := ctColorGlyphBounds(validExt, 1000, 64); !ok || w <= 0 || h <= 0 {
		t.Fatalf("valid bounds rejected: w=%d h=%d ok=%v", w, h, ok)
	}
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, tc := range []struct {
		name string
		ext  font.GlyphExtents
		upem float64
		ppem uint16
	}{
		{"zero-ppem", validExt, 1000, 0},
		{"zero-upem", validExt, 0, 64},
		{"nan-upem", validExt, math.NaN(), 64},
		{"inf-upem", validExt, math.Inf(1), 64},
		{"nan-xbearing", font.GlyphExtents{XBearing: nan, YBearing: 800, Width: 800, Height: -800}, 1000, 64},
		{"inf-width", font.GlyphExtents{XBearing: 0, YBearing: 800, Width: inf, Height: -800}, 1000, 64},
		{"zero-width", font.GlyphExtents{XBearing: 0, YBearing: 800, Width: 0, Height: -800}, 1000, 64},
		{"negative-width", font.GlyphExtents{XBearing: 0, YBearing: 800, Width: -800, Height: -800}, 1000, 64},
		{"positive-height", font.GlyphExtents{XBearing: 0, YBearing: 800, Width: 800, Height: 800}, 1000, 64},
		{"huge-coord-overflow", font.GlyphExtents{XBearing: 1e30, YBearing: 800, Width: 800, Height: -800}, 1000, 64},
		{"exceeds-max-mask", font.GlyphExtents{XBearing: 0, YBearing: 5000, Width: 5000, Height: -5000}, 1000, 1000},
		{"exceeds-pixel-budget", font.GlyphExtents{XBearing: 0, YBearing: 2100, Width: 2100, Height: -2100}, 1000, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, _, _, ok := ctColorGlyphBounds(tc.ext, tc.upem, tc.ppem); ok {
				t.Fatalf("ctColorGlyphBounds accepted invalid case %+v", tc)
			}
		})
	}
}
