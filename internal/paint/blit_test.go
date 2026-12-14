package paint

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestAffineTextDisjointColorGlyph(t *testing.T) {
	r := image.Rect(-2, -1, 10, 5)
	src := image.NewAlpha(image.Rect(0, 0, 3, 2))
	copy(src.Pix, []byte{64, 171, 255, 0, 128, 255})
	text := AffineSprite{Alpha: src, Color: scene.Color{R: 1, A: 0.5}, A: -1, D: 1, TX: 3}
	bitmap := image.NewRGBA(image.Rect(0, 0, 1, 1))
	green := color.RGBA{G: 255, A: 255}
	bitmap.SetRGBA(0, 0, green)
	glyph := AffineSprite{RGBA: bitmap, Color: scene.Color{A: 1}, A: 1, D: 1, TX: 7}
	offscreen := glyph
	offscreen.TX = 50
	transparent := glyph
	transparent.RGBA, transparent.TX = image.NewRGBA(bitmap.Rect), 0

	// Compare in physical coordinates since a visible glyph changes the crop.
	for _, clip := range [][][]Pt{nil, {{{-2, -1}, {9, -1}, {9, 4}, {2, 4}}}} {
		base, origin := RasterizeSpritesClipped([]AffineSprite{text, text}, r, clip)
		if base == nil || base.RGBAAt(-origin.X, -origin.Y) != (color.RGBA{R: 128, A: 128}) {
			t.Fatal("expected one application of the half-transparent tint at (0,0)")
		}
		for _, extra := range []AffineSprite{glyph, offscreen, transparent} {
			got, at := RasterizeSpritesClipped([]AffineSprite{text, extra, text}, r, clip)
			if got == nil {
				t.Fatal("missing mixed glyph image")
			}
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					want := base.RGBAAt(x-origin.X, y-origin.Y)
					if extra == glyph && x == 7 && y == 0 {
						want = green
					}
					if px := got.RGBAAt(x-at.X, y-at.Y); px != want {
						t.Fatalf("glyph at %g, clip %v: pixel (%d,%d) = %v, want %v", extra.TX, clip, x, y, px, want)
					}
				}
			}
		}
	}

	// A color glyph touching the text must still respect painter's order.
	glyph.TX = 0
	got, at := RasterizeSpritesClipped([]AffineSprite{text, glyph, text}, r, nil)
	if got == nil || got.RGBAAt(-at.X, -at.Y) != (color.RGBA{R: 128, G: 128, A: 255}) {
		t.Fatal("expected half-transparent red over opaque green")
	}

	// A differently tinted mask also has to resolve partial coverage
	// underneath it before blending. At x=1 the red coverage is 171/255.
	blue := AffineSprite{Alpha: src, Color: scene.Color{B: 1, A: 0.5}, A: -1, D: 1, TX: 4}
	got, at = RasterizeSpritesClipped([]AffineSprite{text, blue}, r, nil)
	if got == nil || got.RGBAAt(1-at.X, -at.Y) != (color.RGBA{R: 43, B: 128, A: 171}) {
		t.Fatal("expected half-transparent blue over partially covered red")
	}
}

func TestAffineSpriteBilinearSupport(t *testing.T) {
	mask := image.NewAlpha(image.Rect(0, 0, 1, 1))
	mask.Pix[0] = 255
	rgba := image.NewRGBA(mask.Rect)
	rgba.Pix[0], rgba.Pix[3] = 255, 255
	r := image.Rect(-12, -12, 24, 24)
	for _, sp := range []AffineSprite{{A: 8, D: 6}, {A: 6, B: 8, C: -2, D: 4}} {
		sp.Color = scene.Color{R: 1, A: 1}
		for _, colorGlyph := range []bool{false, true} {
			if colorGlyph {
				sp.Alpha, sp.RGBA = nil, rgba
			} else {
				sp.Alpha = mask
			}
			img, origin := RasterizeSpritesClipped([]AffineSprite{sp}, r, nil)
			if img == nil {
				t.Fatal("empty sprite")
			}
			// One opaque texel has a separable triangular filter centered at (0.5, 0.5).
			det := sp.A*sp.D - sp.B*sp.C
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					px, py := float64(x)+0.5, float64(y)+0.5
					u := (sp.D*px - sp.B*py) / det
					v := (sp.A*py - sp.C*px) / det
					want := 255 * max(0, 1-math.Abs(u-0.5)) * max(0, 1-math.Abs(v-0.5))
					got := img.RGBAAt(x-origin.X, y-origin.Y).A
					if math.Abs(float64(got)-want) > 0.501 {
						t.Fatalf("color=%v shear=%g at (%d,%d): alpha=%d, want %.3f", colorGlyph, sp.B, x, y, got, want)
					}
				}
			}
		}
	}
}

func TestAffineSpriteSourceClampAndNearest(t *testing.T) {
	// 4x4 atlas: TL 2x2 red, TR 2x2 green, BL 2x2 blue, BR 2x2 yellow.
	atlas := image.NewRGBA(image.Rect(0, 0, 4, 4))
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	yellow := color.RGBA{R: 255, G: 255, A: 255}
	fill := func(x0, y0 int, col color.RGBA) {
		for y := y0; y < y0+2; y++ {
			for x := x0; x < x0+2; x++ {
				atlas.SetRGBA(x, y, col)
			}
		}
	}
	fill(0, 0, red)
	fill(2, 0, green)
	fill(0, 2, blue)
	fill(2, 2, yellow)

	// Linear ClampToSource on TL [0,0,2,2] magnified 10x must have zero green/blue bleed.
	dst, orig := RasterizeSpritesClipped([]AffineSprite{{
		RGBA:          atlas,
		Color:         scene.Color{A: 1},
		A:             10,
		D:             10,
		Source:        scene.Rect{X: 0, Y: 0, W: 2, H: 2},
		ClampToSource: true,
	}}, image.Rect(0, 0, 20, 20), nil)
	if dst == nil {
		t.Fatal("expected clamped bilinear sprite")
	}
	for y := 1; y < 19; y++ {
		for x := 1; x < 19; x++ {
			if got := dst.RGBAAt(x-orig.X, y-orig.Y); got != red {
				t.Fatalf("linear clamp bleed at (%d,%d): got %+v want %+v", x, y, got, red)
			}
		}
	}

	// Nearest sampling on [0,0,2,2] with TL=red, TR=green, BL=blue, BR=yellow -> 1px/quadrant.
	checkImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	checkImg.SetRGBA(0, 0, red)
	checkImg.SetRGBA(1, 0, green)
	checkImg.SetRGBA(0, 1, blue)
	checkImg.SetRGBA(1, 1, yellow)
	ndst, norig := RasterizeSpritesClipped([]AffineSprite{{
		RGBA:          checkImg,
		Color:         scene.Color{A: 1},
		A:             10,
		D:             10,
		Source:        scene.Rect{X: 0, Y: 0, W: 2, H: 2},
		ClampToSource: true,
		Nearest:       true,
	}}, image.Rect(0, 0, 20, 20), nil)
	if ndst == nil {
		t.Fatal("expected nearest sprite")
	}
	if got := ndst.RGBAAt(9-norig.X, 9-norig.Y); got != red {
		t.Fatalf("nearest TL(9,9)=%+v, want red", got)
	}
	if got := ndst.RGBAAt(10-norig.X, 9-norig.Y); got != green {
		t.Fatalf("nearest TR(10,9)=%+v, want green", got)
	}
	if got := ndst.RGBAAt(9-norig.X, 10-norig.Y); got != blue {
		t.Fatalf("nearest BL(9,10)=%+v, want blue", got)
	}
	if got := ndst.RGBAAt(10-norig.X, 10-norig.Y); got != yellow {
		t.Fatalf("nearest BR(10,10)=%+v, want yellow", got)
	}

	// Minification (A=1/3, D=1/3) + anisotropic scaling under ClampToSource must
	// evaluate single pixel-center samples (matching GPU fs_image) rather than
	// box-averaging high-frequency stripes into gray, for both Linear and Nearest.
	stripes := image.NewRGBA(image.Rect(0, 0, 18, 18))
	palette := [3]color.RGBA{red, green, blue}
	for y := range 18 {
		for x := range 18 {
			stripes.SetRGBA(x, y, palette[x%3])
		}
	}
	for _, nearest := range []bool{false, true} {
		// Center of each target pixel x+0.5 maps to (x+0.5)*3 = 3x+1.5 -> stripe 1 (pure green).
		mdst, morig := RasterizeSpritesClipped([]AffineSprite{{
			RGBA:          stripes,
			Color:         scene.Color{A: 1},
			A:             1.0 / 3.0,
			D:             1.0 / 3.0,
			Source:        scene.Rect{X: 0, Y: 0, W: 18, H: 18},
			ClampToSource: true,
			Nearest:       nearest,
		}}, image.Rect(0, 0, 6, 6), nil)
		if mdst == nil {
			t.Fatalf("nearest=%v 1/3 minified sprite nil", nearest)
		}
		for y := 1; y < 5; y++ {
			for x := 1; x < 5; x++ {
				if got := mdst.RGBAAt(x-morig.X, y-morig.Y); got != green {
					t.Fatalf("nearest=%v 1/3 minification at (%d,%d): got %+v, want pure green %+v (must not average to gray)",
						nearest, x, y, got, green)
				}
			}
		}

		// Anisotropic (A=1/3, D=2) + rotated diamond clip polygon must match pixel centers inside the clip.
		rotClip := [][]Pt{{{6, 0}, {12, 12}, {6, 24}, {0, 12}}}
		adst, aorig := RasterizeSpritesClipped([]AffineSprite{{
			RGBA:          stripes,
			Color:         scene.Color{A: 1},
			A:             1.0 / 3.0,
			D:             2.0,
			Source:        scene.Rect{X: 0, Y: 0, W: 18, H: 18},
			ClampToSource: true,
			Nearest:       nearest,
		}}, image.Rect(0, 0, 12, 24), rotClip)
		if adst == nil {
			t.Fatalf("nearest=%v anisotropic clipped sprite nil", nearest)
		}
		if got := adst.RGBAAt(3-aorig.X, 12-aorig.Y); got != green {
			t.Fatalf("nearest=%v anisotropic interior (3,12): got %+v, want pure green %+v", nearest, got, green)
		}
		if got := adst.RGBAAt(1-aorig.X, 2-aorig.Y); got != (color.RGBA{}) {
			t.Fatalf("nearest=%v anisotropic outside rotated clip (1,2): got %+v, want transparent", nearest, got)
		}
	}
}
