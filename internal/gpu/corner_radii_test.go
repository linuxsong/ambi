//go:build !wasm && !android && !ios

package gpu

import (
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestRenderCornerRadii(t *testing.T) {
	c := newTestContext(t)

	t.Run("distinct_corners", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		// 48x48 box at (8,8): TL=20, TR=0, BR=12, BL=6.
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: 8, Y: 8, W: 48, H: 48},
			Fill:   white,
			Radii:  [4]float32{20, 0, 12, 6},
		})
		img := render(t, c, &sc, nil)
		W, K := rgba(white), rgba(black)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{32, 32}: W, // center
			{8, 8}:   K, // TL corner outside r=20 arc
			{12, 12}: K, // TL corner still outside (dist from (28,28) is ~22.6 > 20)
			{16, 16}: W, // TL corner inside (dist from (28,28) is ~16.3 < 20)
			{55, 8}:  W, // TR sharp corner (r=0)
			{55, 55}: K, // BR outside r=12 arc
			{48, 48}: W, // BR inside r=12 arc (dist from (44,44) is ~6.4 < 12)
			{8, 55}:  K, // BL outside r=6 arc
			{11, 52}: W, // BL inside r=6 arc (dist from (14,50) is ~3.6 < 6)
		})
	})

	t.Run("large_asymmetric_no_midline_seam", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(100, 100, black)
		// CSS-valid 100x100 with TL=80, TR=20 (80+20==100): TL arc spans past
		// the x=50 and y=50 midlines all the way to x=80 and y=80.
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: 0, Y: 0, W: 100, H: 100},
			Fill:   white,
			Radii:  [4]float32{80, 20, 0, 0},
		})
		img := render(t, c, &sc, nil)
		// Along the TL arc around x=50: circle center is (80, 80), r=80.
		// At x=50.5: dx = 29.5, arc y = 80 - sqrt(80^2 - 29.5^2) ≈ 5.638.
		// Pixel (50, 2) is clearly outside the TL arc; pixel (50, 10) is inside.
		// A midline pt<half bug would switch to TR=20 at x=50 and fill (50, 2) white!
		W, K := rgba(white), rgba(black)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{49, 2}:  K,
			{50, 2}:  K,
			{51, 2}:  K,
			{49, 10}: W,
			{50, 10}: W,
			{51, 10}: W,
			{2, 49}:  K,
			{2, 50}:  K,
			{2, 51}:  K,
			{10, 50}: W,
			{99, 0}:  K, // TR r=20 corner outside
			{99, 99}: W, // BR sharp
			{0, 99}:  W, // BL sharp
		})
		// Check continuity across x=49..51 along the arc transition rows (y=4..7).
		for y := 4; y <= 7; y++ {
			a := int(img.RGBAAt(49, y).R)
			b := int(img.RGBAAt(50, y).R)
			d := int(img.RGBAAt(51, y).R)
			// Arc slopes down toward left: coverage increases with x.
			if a > b+2 || b > d+2 {
				t.Errorf("row y=%d non-monotonic across x=50 midline: (49)=%d (50)=%d (51)=%d", y, a, b, d)
			}
			// Compare directly against exact SDF coverage at x=50.5, y+0.5.
			dx := 80.0 - 50.5
			dy := 80.0 - (float64(y) + 0.5)
			dist := math.Hypot(dx, dy) - 80.0
			want := int(math.Round(255 * max(0, min(1, 0.5-dist))))
			if math.Abs(float64(b-want)) > 3 {
				t.Errorf("pixel (50,%d) = %d, want ~%d (exact SDF dist=%.3f)", y, b, want, dist)
			}
		}
	})

	t.Run("uniform_border_concentric_large_corner", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(40, 40, black)
		// 20x20 box at (10,10), bw=4, TL=18, TR=0, BR=0, BL=0.
		// Outer TL center is at (28, 28) with r=18; inner TL arc must stay
		// centered at (28, 28) with r=14 (not clamped to inner half-size 6!).
		sc.AddQuad(scene.Quad{
			Bounds:      scene.Rect{X: 10, Y: 10, W: 20, H: 20},
			Fill:        green,
			BorderColor: red,
			BorderWidth: 4,
			Radii:       [4]float32{18, 0, 0, 0},
		})
		img := render(t, c, &sc, nil)
		K, R, G := rgba(black), rgba(red), rgba(green)
		// Check points along the diagonal from outer corner (10,10) to center (28,28):
		// (14,14) dist to (28,28) is 13.5*sqrt(2) = 19.09 > 18 -> black (outside)
		// (16,16) dist to (28,28) is 11.5*sqrt(2) = 16.26 in (14, 18) -> red (border)
		// (20,20) dist to (28,28) is 7.5*sqrt(2) = 10.61 < 14 -> green (fill)
		// Near the inner top-right (24, 15): dist to (28,28) is hypot(3.5, 12.5) = 12.98 < 14 -> green!
		// (If inner radius were clamped to 6, center would shift to (20,20) and (19,15) would be wrong.)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{14, 14}: K,
			{16, 16}: R,
			{20, 20}: G,
			{24, 15}: G,
			{28, 11}: R, // top-right sharp border
			{25, 25}: G, // inside bottom-right fill
			{28, 28}: R, // bottom-right sharp border
		})
	})

	t.Run("nonuniform_border_and_inset_clip_asymmetric", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(100, 100, blue)
		// 80x80 at (10,10), TL=60, TR=20, BR=0, BL=10, edges T=2, R=4, B=6, L=8.
		bounds := scene.Rect{X: 10, Y: 10, W: 80, H: 80}
		radii := [4]float32{60, 20, 0, 10}
		edges := [4]float32{2, 4, 6, 8}
		inner := scene.Rect{X: 18, Y: 12, W: 68, H: 72}
		sc.AddBorderQuad(scene.Quad{Bounds: bounds, BorderColor: red, Radii: radii}, edges)
		sc.PushInsetClip(inner, radii, edges)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 100, H: 100}, Fill: green})
		sc.PopClip()
		img := render(t, c, &sc, nil)
		B, R, G := rgba(blue), rgba(red), rgba(green)
		// At x=50.5 (past box midline x=50!): TL center is (70, 70), outer r=60,
		// inner ellipse semi-axes are rx=60-8=52, ry=60-2=58.
		// At x=50.5 (dx=19.5):
		//   outer arc y = 70 - sqrt(60^2 - 19.5^2) = 13.26
		//   inner arc y = 70 - 58*sqrt(1 - (19.5/52)^2) = 16.25
		// So (50, 11) is blue, (50, 14) is red (border), (50, 18) is green (clipped interior)!
		expect(t, img, 0, map[[2]int]color.RGBA{
			{50, 11}: B,
			{50, 14}: R,
			{50, 18}: G,
			{88, 11}: B, // TR outside r=20
			{85, 83}: G, // BR sharp interior
			{88, 88}: R, // BR sharp border
			{10, 89}: B, // BL outside r=10
		})
	})

	t.Run("image_and_rounded_clip_per_corner", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		src := solidImage(8, 8, rgba(white))
		sc.AddImage(scene.Image{
			Bounds:  scene.Rect{X: 8, Y: 8, W: 48, H: 48},
			Src:     src,
			Key:     99,
			Radii:   [4]float32{24, 0, 16, 0},
			Opacity: 1,
		})
		img := render(t, c, &sc, nil)
		W, K := rgba(white), rgba(black)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{8, 8}:   K, // TL rounded
			{55, 8}:  W, // TR sharp
			{55, 55}: K, // BR rounded
			{8, 55}:  W, // BL sharp
			{32, 32}: W,
		})

		// Per-corner rounded clip on a full quad.
		sc.Reset(64, 64, black)
		sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 48, H: 48}, [4]float32{0, 20, 0, 12})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: red})
		sc.PopClip()
		img = render(t, c, &sc, nil)
		R := rgba(red)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{8, 8}:   R, // TL sharp
			{55, 8}:  K, // TR rounded
			{55, 55}: R, // BR sharp
			{8, 55}:  K, // BL rounded
			{32, 32}: R,
		})
	})

	// P1-1 / B-P2-4: uniform border + large asymmetric corner (100x100, bw=10, TL=100)
	// clipped via PushInsetClip keeps the green image strictly inside the concentric inner arc.
	t.Run("image_uniform_border_large_corner_no_bleed", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(100, 100, black)
		src := solidImage(16, 16, rgba(green))
		bounds := scene.Rect{X: 0, Y: 0, W: 100, H: 100}
		inner := scene.Rect{X: 10, Y: 10, W: 80, H: 80}
		radii := [4]float32{100, 0, 0, 0}
		edges := [4]float32{10, 10, 10, 10}
		sc.AddQuad(scene.Quad{Bounds: bounds, BorderColor: red, BorderWidth: 10, Radii: radii})
		sc.PushInsetClip(inner, radii, edges)
		sc.AddImage(scene.Image{Bounds: inner, Src: src, Key: 101, Opacity: 1})
		sc.PopClip()
		img := render(t, c, &sc, nil)
		K, R, G := rgba(black), rgba(red), rgba(green)
		// Outer center=(100,100), outer r=100, inner r=90.
		// At x=50.5: outer arc y=13.11, inner arc y=24.84.
		expect(t, img, 0, map[[2]int]color.RGBA{
			{50, 10}: K, // outside outer arc
			{50, 22}: R, // inside border ring (would bleed green if re-clamped to r=80!)
			{50, 30}: G, // inside concentric inner arc
			{95, 5}:  R, // TR sharp border
			{85, 15}: G, // TR sharp interior
			{5, 95}:  R, // BL sharp border
			{15, 85}: G, // BL sharp interior
			{95, 95}: R, // BR sharp border
			{85, 85}: G, // BR sharp interior
		})
	})

	// B-P2-4: Layer compositing and Glyphs under an asymmetric 4-corner rounded clip.
	t.Run("layer_and_glyph_asymmetric_rounded_clip", func(t *testing.T) {
		f := newFakeRaster()
		f.solid(1, 64, 64, 255)
		clipRect := scene.Rect{X: 8, Y: 8, W: 48, H: 48}
		clipRadii := [4]float32{24, 0, 16, 8}
		W, K, G := rgba(white), rgba(black), rgba(green)

		// Glyph masked by asymmetric per-corner rounded clip.
		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.PushRoundedClip(clipRect, clipRadii)
		sc.AddGlyph(scene.Glyph{Key: key(1), Y: 64, Color: white})
		sc.PopClip()
		img := render(t, c, &sc, f)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{32, 32}: W, // center
			{8, 8}:   K, // TL rounded (r=24)
			{14, 14}: K, // TL still outside (dist from (32,32) is 24.7 > 24)
			{20, 20}: W, // TL inside
			{55, 8}:  W, // TR sharp (r=0)
			{55, 55}: K, // BR rounded (r=16)
			{46, 46}: W, // BR inside
			{8, 55}:  K, // BL rounded (r=8)
			{13, 50}: W, // BL inside
		})

		// Composited offscreen Layer masked by asymmetric per-corner rounded clip.
		sc.Reset(64, 64, black)
		sc.PushRoundedClip(clipRect, clipRadii)
		sc.PushLayer(plainLayer(scene.Rect{W: 64, H: 64}, 1))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: green})
		sc.PopLayer()
		sc.PopClip()
		img = render(t, c, &sc, nil)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{32, 32}: G,
			{8, 8}:   K, // TL rounded (r=24)
			{14, 14}: K,
			{20, 20}: G,
			{55, 8}:  G, // TR sharp
			{55, 55}: K, // BR rounded (r=16)
			{46, 46}: G,
			{8, 55}:  K, // BL rounded (r=8)
			{13, 50}: G,
		})
	})

	// B-P2-1 / B-P2-2 / B-P2-4 / R2-P2-1: dirty radii (neg, NaN, +Inf), empty/negative quad bounds,
	// and representable float32 tiny positive inner ellipse radii (0 < er <= 1e-5 with toward > 0)
	// must render cleanly without NaN.
	t.Run("dirty_inputs_and_tiny_ellipse_radius", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		nan := float32(math.NaN())
		inf := float32(math.Inf(1))
		// Empty and negative-sized quads should be skipped cleanly.
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 0, H: 20}, Fill: red, Radii: [4]float32{nan, -5, inf, 10}})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: -4, H: -4}, Fill: red, Radii: [4]float32{10, 10, 10, 10}})
		// Quad with dirty radii: TL=NaN->0, TR=-5->0, BR=+Inf->capped, BL=0.
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: 4, Y: 4, W: 24, H: 24},
			Fill:   green,
			Radii:  [4]float32{nan, -5, inf, 0},
		})
		// Case 1: representable float32 er = (4+1e-6) - 4 ≈ 9.54e-7 in (0, 1e-5] with toward > 0 at (37,7).
		rTiny1 := float32(4 + 1e-6)
		if !(rTiny1-4 > 0 && rTiny1-4 <= 1e-5) {
			t.Fatalf("rTiny1 - 4 = %g, want in (0, 1e-5]", rTiny1-4)
		}
		sc.AddBorderQuad(scene.Quad{
			Bounds:      scene.Rect{X: 34, Y: 4, W: 24, H: 24},
			Fill:        blue,
			BorderColor: red,
			Radii:       [4]float32{rTiny1, rTiny1, rTiny1, rTiny1},
		}, [4]float32{4, 4, 4, 4})
		// Case 2: representable float32 er = 2e-22 - 1e-22 = 1e-22, placed at (34.6, 34.6) so
		// pixel (34,34) center (34.5,34.5) has pt=(-0.1,-0.1) and toward≈(0.1,0.1)>0.
		// Without the 1e-5 guard, q=toward/er≈(1e21,1e21) overflows length(q)=+Inf and
		// length(q/er)=+Inf, producing (+Inf*+Inf)/+Inf = NaN.
		rTiny2, bwTiny2 := float32(2e-22), float32(1e-22)
		if !(rTiny2-bwTiny2 > 0 && rTiny2-bwTiny2 <= 1e-5) {
			t.Fatalf("rTiny2 - bwTiny2 = %g, want in (0, 1e-5]", rTiny2-bwTiny2)
		}
		sc.AddBorderQuad(scene.Quad{
			Bounds:      scene.Rect{X: 34.6, Y: 34.6, W: 24, H: 24},
			Fill:        blue,
			BorderColor: red,
			Radii:       [4]float32{rTiny2, rTiny2, rTiny2, rTiny2},
		}, [4]float32{bwTiny2, bwTiny2, bwTiny2, bwTiny2})
		img := render(t, c, &sc, nil)
		K, G, R, B := rgba(black), rgba(green), rgba(red), rgba(blue)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{4, 4}:   G, // TL NaN -> 0 (sharp)
			{26, 5}:  G, // TR -5 -> 0 (sharp; note (27,4) is 0.495px from BR r=24 arc -> G=254)
			{27, 27}: K, // BR +Inf -> normalized r=24 (outside)
			{5, 26}:  G, // BL 0 (sharp)
			{16, 16}: G, // center
			{34, 4}:  K, // Case 1: outside r=4
			{37, 7}:  R, // Case 1: pt=(3.5,3.5) has toward=(0.5,0.5)>0 with er=9.54e-7 (no NaN)
			{38, 8}:  B, // Case 1: inner sharp corner
			{46, 16}: B, // Case 1: center
			{46, 5}:  R, // Case 1: top border
			{46, 46}: B, // Case 2: center
		})
		// Case 2: pixel (34,34) has pt=(-0.1,-0.1): outer coverage = 0.5-hypot(0.1,0.1) ≈ 0.3586
		// and guarded inner coverage = 0.4 >= outer, yielding clean blue B ≈ 91 (R=0, G=0, A=255).
		if p := img.RGBAAt(34, 34); p.A != 255 || p.R != 0 || p.G != 0 || p.B < 85 || p.B > 98 {
			t.Errorf("Case 2 tiny er=1e-22 corner pixel (34,34) = %v, want clean blue B≈91 (no NaN)", p)
		}
		// Corner pixels (27,4) and (4,27) touch the BR r=24 arc at d=-0.495 (coverage ~254/255).
		expect(t, img, 2, map[[2]int]color.RGBA{
			{27, 4}: G,
			{4, 27}: G,
		})
	})
}

func TestRenderShadowCornerRadii(t *testing.T) {
	c := newTestContext(t)

	t.Run("hard_per_corner_and_spread", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(80, 80, white)
		// Zero blur (minShadowSigma=0.2) gives a crisp shape to verify per-corner
		// geometry and CSS spread rules: sharp corners stay sharp (spreadRadius(0, s)=0),
		// rounded corners grow with spread.
		// Bounds 32x32 at (24,24), Spread=6 -> 44x44 at (18,18).
		// TL=14 -> 20, TR=0 -> 0, BR=8 -> 14, BL=0 -> 0.
		sc.AddShadow(scene.Shadow{
			Bounds: scene.Rect{X: 24, Y: 24, W: 32, H: 32},
			Radii:  [4]float32{14, 0, 8, 0},
			Spread: 6,
			Color:  black,
		})
		img := render(t, c, &sc, nil)
		K, W := rgba(black), rgba(white)
		expect(t, img, 3, map[[2]int]color.RGBA{
			{40, 40}: K, // center
			{19, 19}: W, // TL rounded (r=20)
			{61, 19}: K, // TR sharp (r=0 stayed 0 despite spread=6)
			{61, 61}: W, // BR rounded (r=14)
			{19, 61}: K, // BL sharp (r=0 stayed 0)
		})
	})

	t.Run("blurred_asymmetric_continuous_across_midline", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(140, 140, white)
		// 100x100 at (20,20) with TL=80, TR=0, BR=0, BL=20 and Blur=8 (sigma=4).
		// TL arc extends past y=70 (vertical midline) down to y=100; left edge
		// must stay smooth across y=70 and x=70 without any midline step.
		sc.AddShadow(scene.Shadow{
			Bounds: scene.Rect{X: 20, Y: 20, W: 100, H: 100},
			Radii:  [4]float32{80, 0, 0, 20},
			Blur:   8,
			Color:  black,
		})
		img := render(t, c, &sc, nil)
		// Corner contrast: TL (24, 24) is far outside the r=80 arc so nearly white;
		// TR (115, 25) and BR (115, 115) are sharp corners well away from the rounded
		// corners, so they must match the exact Gaussian blurred box within 4/255.
		if tl := img.RGBAAt(24, 24).R; tl < 245 {
			t.Errorf("TL outer corner (24,24) R=%d, want near white (>245)", tl)
		}
		box := scene.Rect{X: 20, Y: 20, W: 100, H: 100}
		for _, pt := range [][2]int{{115, 25}, {115, 115}} {
			want := 255 * (1 - blurredBox(box, 4, pt[0], pt[1]))
			got := img.RGBAAt(pt[0], pt[1]).R
			if math.Abs(float64(got)-want) > 4 {
				t.Errorf("sharp corner (%d,%d) R=%d, exact blurredBox=%.1f", pt[0], pt[1], got, want)
			}
		}
		// B-P2-4: verify BL rounded corner (r=20) is noticeably lighter than the mirrored sharp BR corner.
		bl := img.RGBAAt(22, 117).R
		br := img.RGBAAt(117, 117).R
		if int(bl)-int(br) < 40 {
			t.Errorf("BL rounded corner (22,117) R=%d should be much lighter than sharp BR (117,117) R=%d", bl, br)
		}
		// Check no midline discontinuity along the vertical midline (y=68..72 at x=30)
		// and horizontal midline (x=68..72 at y=28).
		for y := 68; y < 72; y++ {
			a, b := int(img.RGBAAt(30, y).R), int(img.RGBAAt(30, y+1).R)
			if diff := a - b; diff < -20 || diff > 20 {
				t.Errorf("vertical midline jump at x=30 y=%d->%d: %d -> %d", y, y+1, a, b)
			}
		}
		for x := 68; x < 72; x++ {
			a, b := int(img.RGBAAt(x, 28).R), int(img.RGBAAt(x+1, 28).R)
			if diff := a - b; diff < -20 || diff > 20 {
				t.Errorf("horizontal midline jump at y=28 x=%d->%d: %d -> %d", x, x+1, a, b)
			}
		}
	})
}
