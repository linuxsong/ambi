//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

// blurredBox is the exact coverage at pixel (x, y) of the rectangle r blurred
// by a Gaussian of standard deviation sigma.
func blurredBox(r scene.Rect, sigma float64, x, y int) float64 {
	axis := func(p, lo, hi float64) float64 {
		phi := func(v float64) float64 { return 0.5 * (1 + math.Erf(v/(sigma*math.Sqrt2))) }
		return phi(hi-p) - phi(lo-p)
	}
	px, py := float64(x)+0.5, float64(y)+0.5
	return axis(px, float64(r.X), float64(r.X+r.W)) * axis(py, float64(r.Y), float64(r.Y+r.H))
}

func TestRenderShadow(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(120, 120, white)
	box := scene.Rect{X: 40, Y: 40, W: 40, H: 40}
	sc.AddShadow(scene.Shadow{Bounds: box, Blur: 8, Color: black}) // sigma 4
	before := c.Stats()
	img := render(t, c, &sc, nil)
	if d := c.Stats().Draws - before.Draws; d != 1 {
		t.Errorf("draws = %d, want 1", d)
	}
	// Black over white: the pixel value is 255*(1-coverage).
	worst := 0.0
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			want := 255 * (1 - blurredBox(box, 4, x, y))
			got := img.RGBAAt(x, y)
			if got.R != got.G || got.G != got.B || got.A != 255 {
				t.Fatalf("pixel (%d,%d) = %v, want opaque gray", x, y, got)
			}
			worst = max(worst, math.Abs(float64(got.R)-want))
			if math.Abs(float64(got.R)-want) > 4 {
				t.Errorf("pixel (%d,%d) = %d, exact Gaussian %.1f", x, y, got.R, want)
			}
		}
	}
	t.Logf("largest deviation from the exact Gaussian: %.2f/255", worst)
	// Mirror symmetry about both axes.
	for y := 0; y < 120; y++ {
		for x := 0; x < 60; x++ {
			a, b, v := img.RGBAAt(x, y).R, img.RGBAAt(119-x, y).R, img.RGBAAt(y, 119-x).R
			if d := int(a) - int(b); d < -1 || d > 1 {
				t.Errorf("(%d,%d)=%d vs mirrored x %d", x, y, a, b)
			}
			if d := int(img.RGBAAt(y, x).R) - int(v); d < -1 || d > 1 {
				t.Errorf("(%d,%d)=%d vs mirrored y %d", y, x, img.RGBAAt(y, x).R, v)
			}
		}
	}
	// Smooth falloff along the middle row: darkest inside, monotonically
	// lighter outside the edge, no large steps, untouched beyond the extent.
	prev := img.RGBAAt(60, 60).R
	if prev != 0 {
		t.Errorf("shadow center = %d, want 0", prev)
	}
	for x := 61; x < 120; x++ {
		v := img.RGBAAt(x, 60).R
		if v < prev || v-prev > 30 {
			t.Errorf("row 60: x=%d value %d after %d, want a smooth increase", x, v, prev)
		}
		prev = v
	}
	if v := img.RGBAAt(80, 60).R; v < 110 || v > 170 {
		t.Errorf("just outside the edge = %d, want about half coverage", v)
	}
	for _, x := range []int{93, 100, 119} { // extent is 1.5*Blur = 12px past the box
		if v := img.RGBAAt(x, 60); v != rgba(white) {
			t.Errorf("pixel (%d,60) = %v beyond the shadow extent", x, v)
		}
	}
}

func TestRenderShadowSpreadRadiusAndAlpha(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, white)
	// No blur: a hard shape grown by the spread to [14,50); radius 4+6=10.
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 20, Y: 20, W: 24, H: 24}, Radii: scene.UniformRadii(4), Spread: 6, Color: black})
	// Half-transparent shadow with a negative spread: [4,10) in x.
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 2, Y: 52, W: 10, H: 10}, Spread: -2, Color: scene.Color{A: 0.5}})
	img := render(t, c, &sc, nil)
	K, W := rgba(black), rgba(white)
	expect(t, img, 3, map[[2]int]color.RGBA{
		{14, 32}: K, {49, 32}: K, {32, 14}: K, {32, 49}: K, {13, 32}: W, {50, 32}: W, {32, 50}: W,
		{14, 14}: W, {15, 15}: W, {17, 17}: K, // rounded corner of radius 10
		{4, 54}: gray(128), {9, 59}: gray(128), {3, 56}: W, {10, 56}: W,
	})
	// The CSS spread radius rule keeps square corners square.
	if r := spreadRadius(0, 6); r != 0 {
		t.Errorf("spreadRadius(0, 6) = %v", r)
	}
	if r := spreadRadius(10, -4); r != 6 {
		t.Errorf("spreadRadius(10, -4) = %v", r)
	}
}

func TestRoundedClipMasksEveryKind(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	f.solid(1, 64, 64, 255)
	src := solidImage(64, 64, rgba(white))
	full := scene.Rect{W: 64, H: 64}
	kinds := []struct {
		name string
		draw func(*scene.Scene)
	}{
		{"quad", func(sc *scene.Scene) { sc.AddQuad(scene.Quad{Bounds: full, Fill: white}) }},
		{"glyph", func(sc *scene.Scene) { sc.AddGlyph(scene.Glyph{Key: key(1), Y: 64, Color: white}) }},
		{"shadow", func(sc *scene.Scene) {
			sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: -20, Y: -20, W: 104, H: 104}, Color: white})
		}},
		{"image", func(sc *scene.Scene) { sc.AddImage(scene.Image{Bounds: full, Src: src, Key: 1, Opacity: 1}) }},
	}
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			var sc scene.Scene
			sc.Reset(64, 64, black)
			sc.PushRoundedClip(scene.Rect{X: 16, Y: 16, W: 32, H: 32}, scene.UniformRadii(12))
			k.draw(&sc)
			sc.PopClip()
			img := render(t, c, &sc, f)
			W, K := rgba(white), rgba(black)
			expect(t, img, 0, map[[2]int]color.RGBA{
				// Center and the middle of every straight edge are kept.
				{32, 32}: W, {16, 32}: W, {47, 32}: W, {32, 16}: W, {32, 47}: W, {16, 28}: W,
				// Corners outside the arcs and everything outside the clip are masked.
				{16, 16}: K, {47, 16}: K, {16, 47}: K, {47, 47}: K, {17, 17}: K,
				{15, 32}: K, {48, 32}: K, {32, 15}: K, {0, 0}: K, {63, 63}: K,
			})
			// Pixels on the arcs are anti-aliased, the same at all four corners.
			p := img.RGBAAt(19, 19)
			if p.R < 60 || p.R > 200 || p.R != p.G || p.A != 255 {
				t.Errorf("arc pixel (19,19) = %v, want partial coverage", p)
			}
			for _, q := range [][2]int{{44, 19}, {19, 44}, {44, 44}} {
				if got := img.RGBAAt(q[0], q[1]); !near(got, p, 1) {
					t.Errorf("arc pixel %v = %v, want %v like (19,19)", q, got, p)
				}
			}
		})
	}
}

func TestNestedRoundedClips(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	full := scene.Rect{W: 64, H: 64}
	// A plain clip inside a rounded clip keeps the rounded mask.
	sc.PushRoundedClip(scene.Rect{X: 16, Y: 16, W: 32, H: 32}, scene.UniformRadii(12))
	sc.PushClip(scene.Rect{W: 32, H: 32})
	sc.AddQuad(scene.Quad{Bounds: full, Fill: red})
	sc.PopClip()
	sc.PopClip()
	// After popping, drawing is no longer masked.
	sc.PushClip(scene.Rect{X: 48, W: 16, H: 16})
	sc.AddQuad(scene.Quad{Bounds: full, Fill: green})
	sc.PopClip()
	// Both outer and inner rounded clips apply as a chained intersection mask.
	sc.PushRoundedClip(scene.Rect{Y: 48, W: 64, H: 64}, scene.UniformRadii(30))
	sc.PushRoundedClip(scene.Rect{Y: 48, W: 16, H: 16}, scene.UniformRadii(4))
	sc.AddQuad(scene.Quad{Bounds: full, Fill: blue})
	sc.PopClip()
	sc.PopClip()
	img := render(t, c, &sc, nil)
	R, G, B, K := rgba(red), rgba(green), rgba(blue), rgba(black)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{16, 16}: K, {17, 17}: K, {31, 31}: R, {16, 31}: R, {32, 32}: K, {15, 20}: K,
		{48, 0}: G, {63, 0}: G, {63, 15}: G, {47, 0}: K,
		// (4, 52) is inside the inner r=4 clip but clipped by the outer r=30 arc!
		{0, 48}: K, {4, 52}: K, {8, 63}: B, {15, 56}: B, {15, 63}: K, {16, 60}: K,
	})
}

func TestMixedOrdering(t *testing.T) {
	c := newTestContext(t)
	redImg := solidImage(8, 8, rgba(red))
	var sc scene.Scene
	sc.Reset(64, 64, white)
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 8, Y: 8, W: 40, H: 40}, Color: black})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 16, Y: 16, W: 40, H: 40}, Src: redImg, Key: 7, Opacity: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 24, W: 16, H: 16}, Fill: green})
	before := c.Stats()
	img := render(t, c, &sc, nil)
	if d := c.Stats().Draws - before.Draws; d != 3 {
		t.Errorf("draws = %d, want 3", d)
	}
	R, G, K, W := rgba(red), rgba(green), rgba(black), rgba(white)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{10, 10}: K, {20, 20}: R, {30, 30}: G, {50, 50}: R, {60, 60}: W, {10, 50}: W,
	})

	// The reverse order: a quad, an image over it, then a shadow over both.
	sc.Reset(64, 64, white)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 24, W: 16, H: 16}, Fill: green})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 16, Y: 16, W: 40, H: 40}, Key: 7, Opacity: 1})
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 8, Y: 8, W: 20, H: 20}, Color: black})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Fill: green})
	img = render(t, c, &sc, nil)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{20, 20}: K, {30, 30}: R, {50, 50}: R, {5, 5}: G, {10, 10}: G, {13, 13}: K, {60, 60}: W,
	})
}

func TestRenderDeepNestedRoundedClips(t *testing.T) {
	c := newTestContext(t)
	W, K := rgba(white), rgba(black)

	t.Run("everyKindChainedInsetAndRadii", func(t *testing.T) {
		f := newFakeRaster()
		f.solid(1, 64, 64, 255)
		src := solidImage(64, 64, W)
		alphaMask := image.NewAlpha(image.Rect(0, 0, 64, 64))
		for i := range alphaMask.Pix {
			alphaMask.Pix[i] = 255
		}
		full := scene.Rect{W: 64, H: 64}
		kinds := []struct {
			name string
			draw func(*scene.Scene)
		}{
			{"quad", func(sc *scene.Scene) { sc.AddQuad(scene.Quad{Bounds: full, Fill: white}) }},
			{"glyph", func(sc *scene.Scene) { sc.AddGlyph(scene.Glyph{Key: key(1), Y: 64, Color: white}) }},
			{"shadow", func(sc *scene.Scene) {
				sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: -12, Y: -12, W: 88, H: 88}, Blur: 2, Color: white})
			}},
			{"image", func(sc *scene.Scene) { sc.AddImage(scene.Image{Bounds: full, Src: src, Key: 11, Opacity: 1}) }},
			{"mask", func(sc *scene.Scene) { sc.AddMask(scene.Mask{Key: 12, Src: alphaMask, Color: white}) }},
		}
		for _, k := range kinds {
			t.Run(k.name, func(t *testing.T) {
				var sc scene.Scene
				sc.Reset(64, 64, black)
				// Outer: [4,60)x[4,60) with TL=24 (center 28,28) and BR=30 (center 30,30).
				sc.PushRoundedClip(scene.Rect{X: 4, Y: 4, W: 56, H: 56}, [4]float32{24, 0, 30, 0})
				// Inner box [8,52)x[8,56) with insets (top=4, right=10, bottom=4, left=4)
				// so outer border box is [4,62)x[4,60); TR=20 (semi-axes 10x16 around 42,24)
				// and BL=16 (semi-axes 12x12 around 20,44).
				sc.PushInsetClip(scene.Rect{X: 8, Y: 8, W: 44, H: 48}, [4]float32{0, 20, 0, 16}, [4]float32{4, 10, 4, 4})
				k.draw(&sc)
				sc.PopClip()
				sc.PopClip()
				img := render(t, c, &sc, f)
				expect(t, img, 0, map[[2]int]color.RGBA{
					// Shared interior stays unmasked.
					{32, 32}: W, {20, 28}: W, {40, 36}: W, {28, 16}: W,
					// Inside inner straight corners, but cut by outer TL r=24 and outer BR r=30.
					{9, 9}: K, {51, 54}: K,
					// Inside outer straight corners, but cut by inner bounds and inner TR/BL ellipses.
					{6, 32}: K, {54, 32}: K, {32, 57}: K, {50, 10}: K, {10, 54}: K,
				})
			})
		}
	})

	t.Run("rowGrowthCrossRowParent", func(t *testing.T) {
		// Start with a 1-row mask table and then push > clipMasksPerRow active masks
		// so the data texture grows across multiple rows and chains row 1 -> row 0.
		var initSc scene.Scene
		initSc.Reset(96, 96, black)
		initSc.PushRoundedClip(scene.Rect{W: 32, H: 32}, scene.UniformRadii(4))
		initSc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 32, H: 32}, Fill: white})
		initSc.PopClip()
		_ = render(t, c, &initSc, nil)

		var sc scene.Scene
		sc.Reset(96, 96, black)
		// Outer parent sits in row 0 (TL r=32 around (40,40)).
		sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 80, H: 80}, [4]float32{32, 0, 0, 0})
		for i := range clipMasksPerRow + 2 {
			x := float32(16 + i%8)
			// The quad reaches the clip's corners, so its mask stays in the chain.
			sc.PushRoundedClip(scene.Rect{X: x, Y: 16, W: 16, H: 16}, scene.UniformRadii(2))
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 16, W: 16, H: 16}, Fill: black})
			sc.PopClip()
		}
		// Child mask sits in row >= 1 and chains back to the row 0 parent (BR r=32 around (56,56)).
		sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 80, H: 80}, [4]float32{0, 0, 32, 0})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 96, H: 96}, Fill: white})
		sc.PopClip()
		sc.PopClip()

		img := render(t, c, &sc, nil)
		if s := c.activeSlot(); s.maskTexHeight < 2 {
			t.Fatalf("maskTexHeight = %d, want >= 2 after >%d clip masks", s.maskTexHeight, clipMasksPerRow)
		}
		expect(t, img, 0, map[[2]int]color.RGBA{
			{48, 48}: W, {80, 16}: W, {16, 80}: W,
			{16, 16}: K, // clipped by parent in row 0
			{80, 80}: K, // clipped by child in row >= 1
		})
	})

	t.Run("deepOverflowAutoLayer", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(128, 128, black)
		// Depth 1 (row 0): offset from origin so auto-layer has non-zero (dx, dy), TL r=36 around (56, 52).
		sc.PushRoundedClip(scene.Rect{X: 20, Y: 16, W: 88, H: 88}, [4]float32{36, 0, 0, 0})
		for range scene.MaxClipMaskDepth - 1 {
			sc.PushRoundedClip(scene.Rect{X: 20, Y: 16, W: 88, H: 88}, [4]float32{0, 0, 0, 8})
		}
		// Depth 33 triggers an automatic offscreen layer; TR r=32 around (72, 52).
		sc.PushRoundedClip(scene.Rect{X: 24, Y: 20, W: 80, H: 80}, [4]float32{0, 32, 0, 0})
		// Depth 34 & 35 inside the auto-layer: inner [26,102)x[22,84) with insets (2,2,16,2)
		// -> outer [24,104)x[20,100), BR r=24 (semi-axes 22x8 around (80, 76)).
		sc.PushRoundedClip(scene.Rect{X: 24, Y: 20, W: 80, H: 80}, [4]float32{0, 0, 0, 4})
		sc.PushInsetClip(scene.Rect{X: 26, Y: 22, W: 76, H: 62}, [4]float32{0, 0, 24, 0}, [4]float32{2, 2, 16, 2})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 128, H: 128}, Fill: white})
		for range scene.MaxClipMaskDepth + 3 {
			sc.PopClip()
		}

		before := c.Stats()
		img := render(t, c, &sc, nil)
		after := c.Stats()
		if after.LayerPasses == before.LayerPasses || after.Layers == before.Layers {
			t.Fatalf("expected offscreen layer passes for >%d clip depth, before=%+v after=%+v", scene.MaxClipMaskDepth, before, after)
		}
		expect(t, img, 0, map[[2]int]color.RGBA{
			// 35-layer intersection interior.
			{64, 56}: W, {32, 76}: W,
			// Clipped by depth 1 outer TL r=36 outside inner straight corners.
			{28, 24}: K,
			// Clipped by depth 33 TR r=32 inside depth 1..32 bounds.
			{96, 28}: K,
			// Clipped by depth 35 bottom inset 16 (y >= 84) and BR ellipse.
			{96, 86}: K, {100, 81}: K,
		})
	})

	t.Run("explicitLayerClipTranslation", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		// Outer rounded clip in main pass (TL r=16 around (24, 24)), explicit translated
		// offscreen layer at (8, 8) -> (40, 40), and inner rounded clip inside layer (BR r=16 around (24, 24)).
		sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 32, H: 32}, [4]float32{16, 0, 0, 0})
		sc.PushLayer(plainLayer(scene.Rect{X: 8, Y: 8, W: 32, H: 32}, 1))
		sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 32, H: 32}, [4]float32{0, 0, 16, 0})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 8, W: 32, H: 32}, Fill: white})
		sc.PopClip()
		sc.PopLayer()
		sc.PopClip()
		img := render(t, c, &sc, nil)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{24, 24}: W, {35, 12}: W, {12, 35}: W,
			{10, 10}: K, // outer TL r=16
			{37, 37}: K, // inner BR r=16 translated by layer (dx, dy)
		})
	})
}

func TestShadowWideZeroBlur(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	// One lane of erf2 is near the edge, the other far into saturation.
	for _, x := range []float32{16, 48 - 4096} {
		sc.Reset(64, 32, black)
		sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: x, W: 4096, H: 32}, Color: white})
		img := render(t, c, &sc, nil)
		outer, inner := 15, 16
		if x < 0 {
			outer, inner = 48, 47
		}
		a, b := img.RGBAAt(outer, 16).R, img.RGBAAt(inner, 16).R
		if a < 1 || a > 4 || b < 250 || img.RGBAAt(32, 16).R < 253 {
			t.Fatalf("x=%g: outside=%d inside=%d center=%v", x, a, b, img.RGBAAt(32, 16))
		}
	}
}
