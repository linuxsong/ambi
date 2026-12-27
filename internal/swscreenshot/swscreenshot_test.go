package swscreenshot

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

type valueGlyphRasterizer struct {
	w, h int
}

func (v valueGlyphRasterizer) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	m := image.NewAlpha(image.Rect(0, 0, v.w, v.h))
	for i := range m.Pix {
		m.Pix[i] = 255
	}
	return m, 0, -v.h, true
}

type ptrGlyphRasterizer struct{}

func (*ptrGlyphRasterizer) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

type funcGlyphRasterizer func(scene.GlyphKey) (*image.Alpha, int, int, bool)

func (f funcGlyphRasterizer) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return f(k)
}

type sliceGlyphRasterizer []byte

func (sliceGlyphRasterizer) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

type mapGlyphRasterizer map[uint32]byte

func (mapGlyphRasterizer) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

type chanGlyphRasterizer chan struct{}

func (chanGlyphRasterizer) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

func srect(x, y, w, h float32) scene.Rect {
	return scene.Rect{X: x, Y: y, W: w, H: h}
}

func makeSolidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func roundTripPNG(t *testing.T, img *image.RGBA) *image.RGBA {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	decoded, err := png.Decode(&buf)
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	b := decoded.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			out.Set(x-b.Min.X, y-b.Min.Y, decoded.At(x, y))
		}
	}
	return out
}

func assertPixelRGBA(t *testing.T, img *image.RGBA, x, y int, want color.RGBA, tol uint8) {
	t.Helper()
	got := img.RGBAAt(x, y)
	diff := func(a, b uint8) uint8 {
		if a > b {
			return a - b
		}
		return b - a
	}
	if diff(got.R, want.R) > tol || diff(got.G, want.G) > tol || diff(got.B, want.B) > tol || diff(got.A, want.A) > tol {
		t.Fatalf("pixel(%d,%d) = %+v, want %+v (tol %d)", x, y, got, want, tol)
	}
}

func TestRasterizerLifecycleAndInvalidInputs(t *testing.T) {
	// nil receiver safety.
	var nilRas *Rasterizer
	if _, err := nilRas.RenderImage(nil, nil); !errors.Is(err, errClosed) {
		t.Fatalf("nil RenderImage err = %v, want errClosed", err)
	}
	nilRas.ReleaseImages([]uint64{1})
	nilRas.Close()

	ras := New()
	defer ras.Close()

	// Invalid scene inputs: untyped nil, wrong type, typed-nil *scene.Scene.
	if _, err := ras.RenderImage(nil, nil); !errors.Is(err, errInvalidScene) {
		t.Fatalf("nil scene err = %v, want errInvalidScene", err)
	}
	if _, err := ras.RenderImage("not-a-scene", nil); !errors.Is(err, errInvalidScene) {
		t.Fatalf("wrong scene type err = %v, want errInvalidScene", err)
	}
	var typedNilScene *scene.Scene
	if _, err := ras.RenderImage(typedNilScene, nil); !errors.Is(err, errInvalidScene) {
		t.Fatalf("typed-nil scene err = %v, want errInvalidScene", err)
	}

	var sc scene.Scene
	sc.Reset(32, 32, scene.Color{R: 1, G: 1, B: 1, A: 1})
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 65, Size: 12}, X: 8, Y: 20, Color: scene.Color{R: 1, A: 1}})

	// Invalid glyph rasterizers: non-interface + typed-nil across nillable Kinds.
	invalidRasters := []struct {
		name string
		val  any
	}{
		{"wrong_type", 123},
		{"typed_nil_pointer", (*ptrGlyphRasterizer)(nil)},
		{"typed_nil_func", funcGlyphRasterizer(nil)},
		{"typed_nil_slice", sliceGlyphRasterizer(nil)},
		{"typed_nil_map", mapGlyphRasterizer(nil)},
		{"typed_nil_chan", chanGlyphRasterizer(nil)},
	}
	for _, tc := range invalidRasters {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ras.RenderImage(&sc, tc.val); !errors.Is(err, errInvalidGlyphRas) {
				t.Fatalf("RenderImage(%s) err = %v, want errInvalidGlyphRas", tc.name, err)
			}
		})
	}

	// Valid value-receiver GlyphRasterizer must be accepted and render visible glyph pixels.
	imgVal, err := ras.RenderImage(&sc, valueGlyphRasterizer{w: 8, h: 10})
	if err != nil {
		t.Fatalf("value-receiver GlyphRasterizer failed: %v", err)
	}
	assertPixelRGBA(t, imgVal, 10, 15, color.RGBA{255, 0, 0, 255}, 2)

	// Valid non-nil pointer GlyphRasterizer and untyped nil on quad-only scene.
	var quadScene scene.Scene
	quadScene.Reset(16, 16, scene.Color{B: 1, A: 1})
	quadScene.AddQuad(scene.Quad{Bounds: srect(2, 2, 10, 10), Fill: scene.Color{G: 1, A: 1}})
	if _, err := ras.RenderImage(&quadScene, &ptrGlyphRasterizer{}); err != nil {
		t.Fatalf("non-nil pointer GlyphRasterizer failed: %v", err)
	}
	imgQuad, err := ras.RenderImage(&quadScene, nil)
	if err != nil {
		t.Fatalf("untyped nil GlyphRasterizer failed: %v", err)
	}
	assertPixelRGBA(t, imgQuad, 5, 5, color.RGBA{0, 255, 0, 255}, 1)

	// ReleaseImages empty + non-empty.
	ras.ReleaseImages(nil)
	ras.ReleaseImages([]uint64{77})

	// Close idempotency and post-close rejection.
	ras.Close()
	ras.Close()
	ras.ReleaseImages([]uint64{77})
	if _, err := ras.RenderImage(&quadScene, nil); !errors.Is(err, errClosed) {
		t.Fatalf("closed RenderImage err = %v, want errClosed", err)
	}
}

func TestRasterizerHostPrivateWarmCacheNoBleed(t *testing.T) {
	ras := New()
	defer ras.Close()

	secretRed := makeSolidRGBA(24, 24, color.RGBA{255, 0, 0, 255})
	publicGreen := makeSolidRGBA(24, 24, color.RGBA{0, 255, 0, 255})

	// Frame 1: warm up renderer image cache for Key=77 Version=1 (public).
	var warm scene.Scene
	warm.Reset(120, 80, scene.Color{R: 1, G: 1, B: 1, A: 1})
	warm.AddImage(scene.Image{Bounds: srect(10, 10, 24, 24), Src: secretRed, Key: 77, Version: 1, Opacity: 1})
	warmImg, err := ras.RenderImage(&warm, nil)
	if err != nil {
		t.Fatalf("warm RenderImage: %v", err)
	}
	assertPixelRGBA(t, warmImg, 20, 20, color.RGBA{255, 0, 0, 255}, 1)

	// Frame 2: same {Key=77, Version=1} marked HostPrivate, plus unmasked nested HostPrivate inside BeginPrivate,
	// plus regular private content + mask, plus a public image.
	var sc scene.Scene
	sc.Reset(120, 80, scene.Color{R: 1, G: 1, B: 1, A: 1})
	sc.AddImage(scene.Image{Bounds: srect(10, 10, 24, 24), Src: secretRed, Key: 77, Version: 1, Opacity: 1, HostPrivate: true})
	sc.AddImage(scene.Image{Bounds: srect(44, 10, 24, 24), Src: publicGreen, Key: 88, Version: 1, Opacity: 1})
	// Nested BeginPrivate -> HostPrivate WITHOUT AddPrivateMask on a colored backdrop.
	sc.AddQuad(scene.Quad{Bounds: srect(78, 10, 24, 24), Fill: scene.Color{B: 1, A: 1}})
	sc.BeginPrivate()
	sc.AddImage(scene.Image{Bounds: srect(78, 10, 24, 24), Src: secretRed, Key: 77, Version: 1, Opacity: 1, HostPrivate: true})
	// Regular private quad with explicit mask.
	sc.AddPrivateMask(srect(10, 44, 24, 24))
	sc.AddQuad(scene.Quad{Bounds: srect(10, 44, 24, 24), Fill: scene.Color{R: 1, A: 1}})
	sc.EndPrivate()

	// 1. RedactHostPrivate: HostPrivate regions become solid black (0 warm-cache red bleed),
	// while regular private quad (10,44) stays red and public image (44,10) stays green.
	hpImg, err := ras.RenderImage(sc.RedactHostPrivate(), nil)
	if err != nil {
		t.Fatalf("RedactHostPrivate RenderImage: %v", err)
	}
	hpPNG := roundTripPNG(t, hpImg)
	assertPixelRGBA(t, hpPNG, 20, 20, color.RGBA{0, 0, 0, 255}, 0)
	assertPixelRGBA(t, hpPNG, 90, 20, color.RGBA{0, 0, 0, 255}, 0)
	assertPixelRGBA(t, hpPNG, 56, 20, color.RGBA{0, 255, 0, 255}, 1)
	assertPixelRGBA(t, hpPNG, 20, 56, color.RGBA{255, 0, 0, 255}, 1)

	// 2. Redacted and RedactHostPrivate().Redacted() must be byte-for-byte identical PNGs.
	redDirect, err := ras.RenderImage(sc.Redacted(), nil)
	if err != nil {
		t.Fatalf("Redacted RenderImage: %v", err)
	}
	redChained, err := ras.RenderImage(sc.RedactHostPrivate().Redacted(), nil)
	if err != nil {
		t.Fatalf("RedactHostPrivate().Redacted() RenderImage: %v", err)
	}
	if !bytes.Equal(redDirect.Pix, redChained.Pix) {
		t.Fatal("RedactHostPrivate().Redacted() pixels differ from Redacted()")
	}
	redPNG := roundTripPNG(t, redDirect)
	assertPixelRGBA(t, redPNG, 20, 20, color.RGBA{0, 0, 0, 255}, 0)
	assertPixelRGBA(t, redPNG, 90, 20, color.RGBA{0, 0, 0, 255}, 0)
	assertPixelRGBA(t, redPNG, 20, 56, color.RGBA{0, 0, 0, 255}, 0)
	assertPixelRGBA(t, redPNG, 56, 20, color.RGBA{0, 255, 0, 255}, 1)
}

func TestRasterizerRedactedClipMaskChainAndSegment(t *testing.T) {
	ras := New()
	defer ras.Close()

	var sc scene.Scene
	sc.Reset(120, 120, scene.Color{R: 1, G: 1, B: 1, A: 1})

	// Push > MaxClipMaskDepth rounded clips to trigger automatic segment layer,
	// with a large radius=30 rounded container at (10,10,100,100).
	for range scene.MaxClipMaskDepth + 2 {
		sc.PushRoundedClip(srect(10, 10, 100, 100), scene.UniformRadii(30))
	}
	sc.BeginPrivate()
	sc.AddPrivateMask(srect(10, 10, 100, 100))
	sc.AddQuad(scene.Quad{Bounds: srect(10, 10, 100, 100), Fill: scene.Color{R: 1, A: 1}})
	sc.EndPrivate()
	for range scene.MaxClipMaskDepth + 2 {
		sc.PopClip()
	}

	img, err := ras.RenderImage(sc.Redacted(), nil)
	if err != nil {
		t.Fatalf("RenderImage: %v", err)
	}
	pngImg := roundTripPNG(t, img)
	// Interior center is solid black.
	assertPixelRGBA(t, pngImg, 60, 60, color.RGBA{0, 0, 0, 255}, 0)
	// Rounded outer corners (12, 12) etc. must remain pure white backdrop (no square black bleed).
	for _, pt := range [][2]int{{12, 12}, {107, 12}, {12, 107}, {107, 107}} {
		assertPixelRGBA(t, pngImg, pt[0], pt[1], color.RGBA{255, 255, 255, 255}, 1)
	}

	// P1-1: oversized corner radii on fractional Rect{0,0,9.001,9.001} normalized before
	// pixelFootprint must preserve r=4.5005 rather than expanding to r=5.0 on snapped 10x10.
	// Compare redacted coverage against the original red pill so every original corner pixel
	// is covered with equal-or-greater opacity (at (2,0) center (2.5,0.5), r=4.5005 yields
	// sdf=-0.028 => gray ~120 vs broken r=5.0 sdf=+0.148 => gray ~165; interior (2,1) is solid black).
	var scPill scene.Scene
	scPill.Reset(16, 16, scene.Color{R: 1, G: 1, B: 1, A: 1})
	scPill.BeginPrivate()
	scPill.AddPrivateRoundedMask(srect(0, 0, 9.001, 9.001), scene.UniformRadii(100))
	scPill.AddQuad(scene.Quad{Bounds: srect(0, 0, 9.001, 9.001), Radii: scene.UniformRadii(100), Fill: scene.Color{R: 1, A: 1}})
	scPill.EndPrivate()
	plainPill, err := ras.RenderImage(&scPill, nil)
	if err != nil {
		t.Fatalf("plain pill RenderImage: %v", err)
	}
	redPill, err := ras.RenderImage(scPill.Redacted(), nil)
	if err != nil {
		t.Fatalf("redacted pill RenderImage: %v", err)
	}
	redPillPNG := roundTripPNG(t, redPill)
	assertPixelRGBA(t, redPillPNG, 2, 1, color.RGBA{0, 0, 0, 255}, 0)
	// At (2,0) original red pill has coverage ~0.528 (plainPill.G ~120); redacted mask must be <= plainPill.G (and <= 125).
	gotEdge := redPillPNG.RGBAAt(2, 0)
	plainEdge := plainPill.RGBAAt(2, 0)
	if gotEdge.R != gotEdge.G || gotEdge.G != gotEdge.B || gotEdge.R > plainEdge.G || gotEdge.R > 125 {
		t.Fatalf("pill edge pixel(2,0) = %+v (plain=%+v), want achromatic <= min(plain.G, 125)", gotEdge, plainEdge)
	}
}

func TestRasterizerRedactedTransformedAndPerspectiveLayers(t *testing.T) {
	ras := New()
	defer ras.Close()

	// 1. 2D rotated & scaled layer containing a Private rect.
	var sc2D scene.Scene
	sc2D.Reset(160, 160, scene.Color{R: 1, G: 1, B: 1, A: 1})
	sc2D.PushLayer(scene.Layer{
		Bounds:   srect(40, 40, 80, 80),
		Opacity:  1,
		Scale:    1.1,
		Rotation: float32(math.Pi / 4),
		Origin:   scene.Point{X: 80, Y: 80},
	})
	sc2D.BeginPrivate()
	sc2D.AddPrivateMask(srect(50, 50, 60, 60))
	sc2D.AddQuad(scene.Quad{Bounds: srect(50, 50, 60, 60), Fill: scene.Color{R: 1, A: 1}})
	sc2D.EndPrivate()
	sc2D.PopLayer()

	img2D, err := ras.RenderImage(sc2D.Redacted(), nil)
	if err != nil {
		t.Fatalf("2D transformed RenderImage: %v", err)
	}
	png2D := roundTripPNG(t, img2D)
	assertPixelRGBA(t, png2D, 80, 80, color.RGBA{0, 0, 0, 255}, 0)
	// P2-2: distinguish rotated diamond geometry from unrotated rect (50..110, 50..110):
	// (80, 42) is outside unrotated box yet inside 45-deg rotated diamond -> opaque black;
	// (52, 52) is inside unrotated box yet rotated outside diamond -> pure white.
	assertPixelRGBA(t, png2D, 80, 42, color.RGBA{0, 0, 0, 255}, 0)
	assertPixelRGBA(t, png2D, 52, 52, color.RGBA{255, 255, 255, 255}, 0)
	// Corner outside the rotated diamond must remain white.
	assertPixelRGBA(t, png2D, 10, 10, color.RGBA{255, 255, 255, 255}, 0)

	// 2. 2.5D perspective PushTransformedLayer containing a Private rect.
	// Construct a real projective matrix: CSS perspective(180px) * rotateY(40deg)
	// via scene.NewLayerTransform so lt.Perspective is true and swrender executes
	// finalizeProjectiveLayer rather than linear fallback.
	var sc3D scene.Scene
	sc3D.Reset(160, 160, scene.Color{R: 1, G: 1, B: 1, A: 1})
	ang := 40.0 * math.Pi / 180.0
	sinA, cosA := math.Sincos(ang)
	const perspD = 180.0
	// Row-major 4x4 product: perspective(180) * rotateY(40deg).
	m := [16]float64{
		cosA, 0, sinA, 0,
		0, 1, 0, 0,
		-sinA, 0, cosA, 0,
		sinA / perspD, 0, -cosA / perspD, 1,
	}
	lt := scene.NewLayerTransform(m, false)
	if !lt.Perspective || lt.Hidden() {
		t.Fatalf("expected visible projective LayerTransform, got %+v", lt)
	}
	sc3D.PushTransformedLayer(scene.Layer{
		Bounds:  srect(40, 40, 80, 80),
		Opacity: 1,
		Scale:   1,
		Origin:  scene.Point{X: 80, Y: 80},
	}, lt)
	sc3D.BeginPrivate()
	sc3D.AddPrivateMask(srect(50, 50, 60, 60))
	sc3D.AddQuad(scene.Quad{Bounds: srect(50, 50, 60, 60), Fill: scene.Color{R: 1, A: 1}})
	sc3D.EndPrivate()
	sc3D.PopLayer()

	img3D, err := ras.RenderImage(sc3D.Redacted(), nil)
	if err != nil {
		t.Fatalf("2.5D perspective RenderImage: %v", err)
	}
	png3D := roundTripPNG(t, img3D)
	assertPixelRGBA(t, png3D, 80, 80, color.RGBA{0, 0, 0, 255}, 0)
	// Near-camera edge (x < 80) foreshortens larger vertically (top expands above y=50 to ~46.4):
	// (60, 48) is outside unrotated [50,110]x[50,110] yet inside projected private mask -> opaque black.
	assertPixelRGBA(t, png3D, 60, 48, color.RGBA{0, 0, 0, 255}, 0)
	// Far-camera edge (x > 80) shrinks vertically (top shrinks below y=50 to ~52.9):
	// (98, 51) is inside unrotated [50,110]x[50,110] yet outside projected trapezoid -> pure white.
	assertPixelRGBA(t, png3D, 98, 51, color.RGBA{255, 255, 255, 255}, 0)
	assertPixelRGBA(t, png3D, 10, 10, color.RGBA{255, 255, 255, 255}, 0)
}

func TestRasterizerRedactedLayerSiblingZOrder(t *testing.T) {
	ras := New()
	defer ras.Close()

	// Enclosing translucent public layer (Opacity 0.5) over white background:
	// Bottom public blue -> Middle private red (masked) -> Top public green badge.
	makeScene := func(secretColor scene.Color) *scene.Scene {
		var sc scene.Scene
		sc.Reset(120, 120, scene.Color{R: 1, G: 1, B: 1, A: 1})
		sc.PushLayer(scene.Layer{Bounds: srect(10, 10, 100, 100), Opacity: 0.5, Scale: 1})
		// Bottom sibling: blue.
		sc.AddQuad(scene.Quad{Bounds: srect(10, 10, 100, 100), Fill: scene.Color{B: 1, A: 1}})
		// Middle private sibling.
		sc.BeginPrivate()
		sc.AddPrivateMask(srect(25, 25, 70, 70))
		sc.AddQuad(scene.Quad{Bounds: srect(25, 25, 70, 70), Fill: secretColor})
		sc.EndPrivate()
		// Top public badge covering center (45,45,30,30) in green.
		sc.AddQuad(scene.Quad{Bounds: srect(45, 45, 30, 30), Fill: scene.Color{G: 1, A: 1}})
		sc.PopLayer()
		return &sc
	}

	s1 := makeScene(scene.Color{R: 1, A: 1})
	s2 := makeScene(scene.Color{R: 0.2, G: 0.9, B: 0.3, A: 1})

	img1, err := ras.RenderImage(s1.Redacted(), nil)
	if err != nil {
		t.Fatalf("RenderImage s1: %v", err)
	}
	img2, err := ras.RenderImage(s2.Redacted(), nil)
	if err != nil {
		t.Fatalf("RenderImage s2: %v", err)
	}
	// Information-theoretic 0-bit leakage: identical redacted pixels despite different secret color.
	if !bytes.Equal(img1.Pix, img2.Pix) {
		t.Fatal("redacted output differed for different secret contents")
	}

	pngImg := roundTripPNG(t, img1)
	// Outside layer: pure white.
	assertPixelRGBA(t, pngImg, 2, 2, color.RGBA{255, 255, 255, 255}, 0)
	// Bottom blue composited at 0.5 over white => (~128, ~128, 255, 255).
	assertPixelRGBA(t, pngImg, 15, 15, color.RGBA{128, 128, 255, 255}, 2)
	// Middle black mask composited at 0.5 over white => (~128, ~128, ~128, 255).
	assertPixelRGBA(t, pngImg, 32, 32, color.RGBA{128, 128, 128, 255}, 2)
	// Top green badge above black mask, composited at 0.5 over white => (~128, 255, ~128, 255).
	assertPixelRGBA(t, pngImg, 60, 60, color.RGBA{128, 255, 128, 255}, 2)
}
