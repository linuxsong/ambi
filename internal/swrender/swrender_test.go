package swrender

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

type stubGlyphRasterizer struct {
	calls int
	fn    func(key scene.GlyphKey) (*image.Alpha, int, int, bool)
}

func (s *stubGlyphRasterizer) RasterizeGlyph(key scene.GlyphKey) (*image.Alpha, int, int, bool) {
	s.calls++
	if s.fn != nil {
		return s.fn(key)
	}
	return nil, 0, 0, false
}

type toneStubRasterizer struct {
	stubGlyphRasterizer
	bucketFaces map[uint32]bool
}

func (t *toneStubRasterizer) GlyphToneBuckets(face uint32) bool {
	return t.bucketFaces[face]
}

func solidAlpha(w, h int, v uint8) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetAlpha(x, y, color.Alpha{A: v})
		}
	}
	return img
}

func nearRGBA(a, b color.RGBA, tol int) bool {
	diff := func(x, y uint8) bool {
		d := int(x) - int(y)
		return d >= -tol && d <= tol
	}
	return diff(a.R, b.R) && diff(a.G, b.G) && diff(a.B, b.B) && diff(a.A, b.A)
}

func TestQuadsAnalyticBorderAndDiagonalCorners(t *testing.T) {
	r := New()
	var sc scene.Scene
	sc.Reset(160, 120, scene.Color{R: 0, G: 0, B: 0, A: 1})

	// Non-uniform border widths via AddBorderQuad.
	sc.AddBorderQuad(scene.Quad{
		Bounds:      scene.Rect{X: 8, Y: 8, W: 40, H: 30},
		Fill:        scene.Color{R: 0, G: 1, B: 0, A: 1},
		BorderColor: scene.Color{R: 1, G: 0, B: 0, A: 1},
	}, [4]float32{2, 6, 4, 8})

	// Analytic circle (all 5 conditions satisfied).
	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 60, Y: 10, W: 30, H: 30},
		Fill:        scene.Color{R: 0.2, G: 0.6, B: 1, A: 1},
		BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 1},
		BorderWidth: 3,
		Radii:       scene.UniformRadii(15),
	})

	// Diagonal large asymmetric corners [80, 20, 80, 20] with translucent fill:
	// interior must be blended strictly once (no overlap double-draw).
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 10, Y: 50, W: 100, H: 60},
		Fill:   scene.Color{R: 1, G: 0, B: 0, A: 0.5},
		Radii:  [4]float32{80, 20, 80, 20},
	})

	img, err := r.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}

	// Non-uniform borders: top=2, right=6, bottom=4, left=8.
	if got := img.RGBAAt(12, 20); !nearRGBA(got, color.RGBA{255, 0, 0, 255}, 1) {
		t.Fatalf("left border pixel (12,20) = %v, want red", got)
	}
	if got := img.RGBAAt(18, 20); !nearRGBA(got, color.RGBA{0, 255, 0, 255}, 1) {
		t.Fatalf("inside fill pixel (18,20) = %v, want green", got)
	}
	if got := img.RGBAAt(45, 20); !nearRGBA(got, color.RGBA{255, 0, 0, 255}, 1) {
		t.Fatalf("right border pixel (45,20) = %v, want red", got)
	}
	if got := img.RGBAAt(25, 11); !nearRGBA(got, color.RGBA{0, 255, 0, 255}, 1) {
		t.Fatalf("top inside pixel (25,11) = %v, want green", got)
	}
	if got := img.RGBAAt(25, 36); !nearRGBA(got, color.RGBA{255, 0, 0, 255}, 1) {
		t.Fatalf("bottom border pixel (25,36) = %v, want red", got)
	}

	// Analytic circle center is fill color, rim is white, outside corner is black.
	if got := img.RGBAAt(75, 25); !nearRGBA(got, color.RGBA{51, 153, 255, 255}, 1) {
		t.Fatalf("circle center = %v, want blue fill", got)
	}
	if got := img.RGBAAt(75, 11); !nearRGBA(got, color.RGBA{255, 255, 255, 255}, 1) {
		t.Fatalf("circle border = %v, want white", got)
	}
	if got := img.RGBAAt(60, 10); !nearRGBA(got, color.RGBA{0, 0, 0, 255}, 0) {
		t.Fatalf("circle outer corner = %v, want black", got)
	}

	// Translucent asymmetric rounded quad must have uniform single-pass red=128 inside.
	for _, pt := range [][2]int{{60, 80}, {45, 80}, {75, 80}, {60, 65}, {60, 95}} {
		got := img.RGBAAt(pt[0], pt[1])
		if !nearRGBA(got, color.RGBA{128, 0, 0, 255}, 1) {
			t.Fatalf("asymmetric quad interior %v = %v, want single-pass {128,0,0,255}", pt, got)
		}
	}

	// Outer anti-aliased edge of a translucent fill over opaque border must not darken/bleed.
	var bleed scene.Scene
	bleed.Reset(32, 32, scene.Color{R: 0, G: 0, B: 0, A: 1})
	bleed.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 4.3, Y: 4.3, W: 20, H: 20},
		Fill:        scene.Color{R: 1, G: 0, B: 0, A: 1},
		BorderColor: scene.Color{R: 0, G: 0, B: 1, A: 1},
		BorderWidth: 2,
		Radii:       scene.UniformRadii(6),
	})
	bimg, err := r.RenderImage(&bleed, nil)
	if err != nil {
		t.Fatalf("bleed scene failed: %v", err)
	}
	if got := bimg.RGBAAt(14, 4); got.R != 0 || got.B == 0 {
		t.Fatalf("top border AA pixel (14,4) = %v, want pure blue AA with zero red bleed", got)
	}
}

func TestGlyphsMasksAndGradMasks(t *testing.T) {
	r := New()
	var seenKeys []scene.GlyphKey
	raster := &toneStubRasterizer{
		bucketFaces: map[uint32]bool{1: true},
		stubGlyphRasterizer: stubGlyphRasterizer{
			fn: func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
				seenKeys = append(seenKeys, k)
				if k.Glyph == 99 {
					return solidAlpha(maxGlyphDim+1, 2, 255), 0, 0, true
				}
				// Sub-image with non-zero Rect.Min and wider Stride.
				base := image.NewAlpha(image.Rect(0, 0, 10, 10))
				for y := 2; y < 6; y++ {
					for x := 3; x < 7; x++ {
						base.SetAlpha(x, y, color.Alpha{A: 255})
					}
				}
				return base.SubImage(image.Rect(3, 2, 7, 6)).(*image.Alpha), 2, -4, true
			},
		},
	}

	var sc scene.Scene
	sc.Reset(80, 60, scene.Color{A: 1})
	// Producer supplies wrong SubX and Tone; renderer must overwrite SubX via SnapGlyphX
	// and Tone only when GlyphToneBuckets(face) is true.
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 1, Glyph: 1, Size: 16, SubX: 3, Tone: 0},
		X:     10.25,
		Y:     20.4,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 2, Glyph: 2, Size: 16, SubX: 2, Tone: 3},
		X:     24.75,
		Y:     20.4,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	// Oversized glyph (> 4096) becomes cached empty negative entry.
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 2, Glyph: 99, Size: 16},
		X:     40,
		Y:     20,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	// NaN glyph key size is safely skipped without poisoning the cache.
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 2, Glyph: 3, Size: float32(math.NaN())},
		X:     10,
		Y:     10,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})

	// Shared Mask + GradMask cache key space: Mask uploads key 500, GradMask reuses key 500 with Src==nil.
	tile := solidAlpha(10, 10, 255)
	sc.AddMask(scene.Mask{
		X:     4,
		Y:     30,
		Src:   tile,
		Key:   500,
		Color: scene.Color{R: 0, G: 1, B: 0, A: 1},
	})
	gmIdx := len(sc.GradMasks)
	sc.GradMasks = append(sc.GradMasks, scene.GradMask{
		X:       24,
		Y:       30,
		Src:     nil,
		Key:     500,
		T0:      0,
		GX:      0.1,
		GY:      0,
		Opacity: 1,
		C0:      scene.Color{R: 1, G: 0, B: 0, A: 1},
		C1:      scene.Color{R: 0, G: 0, B: 1, A: 1},
	})
	// Invisible/non-finite GradMask must short-circuit even with Src==nil.
	sc.GradMasks = append(sc.GradMasks, scene.GradMask{
		X:       40,
		Y:       30,
		Src:     nil,
		Key:     501,
		Opacity: 0,
		C0:      scene.Color{R: 1, A: 1},
	})
	sc.GradMasks = append(sc.GradMasks, scene.GradMask{
		X:       40,
		Y:       30,
		Src:     nil,
		Key:     502,
		T0:      float32(math.NaN()),
		Opacity: 1,
		C0:      scene.Color{R: 1, A: 1},
	})
	sc.Cmds = append(sc.Cmds, scene.Cmd{Kind: scene.CmdGradMasks, Start: gmIdx, End: len(sc.GradMasks)})

	img, err := r.RenderImage(&sc, raster)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}
	if len(seenKeys) != 3 {
		t.Fatalf("seenKeys = %v, want 3 calls", seenKeys)
	}
	if seenKeys[0].SubX != 1 || seenKeys[0].Tone != 3 {
		t.Fatalf("face 1 key = %+v, want SubX=1 Tone=3", seenKeys[0])
	}
	if seenKeys[1].SubX != 3 || seenKeys[1].Tone != 0 {
		t.Fatalf("face 2 key = %+v, want SubX=3 Tone=0", seenKeys[1])
	}
	// Glyph 1 placed at (whole=10 + offsetX=2, round(20.4)=20 + offsetY=-4) = (12, 16).
	if got := img.RGBAAt(12, 16); got != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("glyph 1 origin (12,16) = %v, want white", got)
	}
	// Shared mask key 500 drew green mask and half-pixel linear gradient.
	if got := img.RGBAAt(6, 32); got != (color.RGBA{0, 255, 0, 255}) {
		t.Fatalf("mask pixel (6,32) = %v, want green", got)
	}
	// At lx=0, t = (0 + 0.5) * 0.1 = 0.05 -> R≈242, B≈13.
	if got := img.RGBAAt(24, 32); !nearRGBA(got, color.RGBA{242, 0, 13, 255}, 1) {
		t.Fatalf("gradMask lx=0 = %v, want {242,0,13,255}", got)
	}
	// Repeating frame hits negative cache for oversized glyph 99 (no extra RasterizeGlyph calls).
	callsBefore := raster.calls
	if _, err := r.RenderImage(&sc, raster); err != nil {
		t.Fatalf("second RenderImage failed: %v", err)
	}
	if raster.calls != callsBefore {
		t.Fatalf("expected 0 extra RasterizeGlyph calls on warm cache, got %d", raster.calls-callsBefore)
	}
}

func TestValidationCore(t *testing.T) {
	r := New()
	if _, err := r.RenderImage(nil, nil); err == nil {
		t.Fatal("expected error for nil scene")
	}
	// Oversized dimensions must fail before allocating any buffer.
	var big scene.Scene
	big.Width, big.Height = 16385, 1
	if _, err := r.RenderImage(&big, nil); err == nil {
		t.Fatal("expected error for width > 16384")
	}
	big.Width, big.Height = 9000, 9000
	if _, err := r.RenderImage(&big, nil); err == nil {
		t.Fatal("expected error for pixel count > 64M")
	}
	if r.frame != 0 {
		t.Fatalf("failed validation bumped r.frame to %d", r.frame)
	}
	// Invalid clip parent (-2) and forward parent.
	var badClip scene.Scene
	badClip.Reset(16, 16, scene.Color{A: 1})
	badClip.ClipMasks = []scene.ClipMask{{Parent: -2}}
	if _, err := r.RenderImage(&badClip, nil); err == nil {
		t.Fatal("expected error for Parent=-2")
	}
	badClip.ClipMasks = []scene.ClipMask{{Parent: 0}}
	if _, err := r.RenderImage(&badClip, nil); err == nil {
		t.Fatal("expected error for forward/self Parent")
	}
	// Glyphs without rasterizer.
	var gsc scene.Scene
	gsc.Reset(16, 16, scene.Color{A: 1})
	gsc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 1, Size: 12}, X: 2, Y: 12, Color: scene.Color{R: 1, A: 1}})
	if _, err := r.RenderImage(&gsc, nil); err == nil {
		t.Fatal("expected error for glyphs with nil rasterizer")
	}
}
