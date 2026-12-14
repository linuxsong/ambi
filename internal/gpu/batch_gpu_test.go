//go:build !wasm && !android && !ios

package gpu

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func renderWithModes(t *testing.T, c *Context, sc *scene.Scene, r scene.GlyphRasterizer, batchOff, clipSkipOff bool) (*image.RGBA, uint64) {
	t.Helper()
	prevBatch, prevClip := disableBatching, disableClipSkip
	disableBatching, disableClipSkip = batchOff, clipSkipOff
	defer func() {
		disableBatching, disableClipSkip = prevBatch, prevClip
	}()
	before := c.Stats()
	img := render(t, c, sc, r)
	return img, c.Stats().Draws - before.Draws
}

func assert2x2ZeroPixelDiff(t *testing.T, c *Context, sc *scene.Scene, r scene.GlyphRasterizer) {
	t.Helper()
	baseline, baseDraws := renderWithModes(t, c, sc, r, true, false)
	for _, tc := range []struct {
		name        string
		batchOff    bool
		clipSkipOff bool
	}{
		{"batched_clipSkipOn", false, false},
		{"batched_clipSkipOff", false, true},
		{"unbatched_clipSkipOff", true, true},
	} {
		got, draws := renderWithModes(t, c, sc, r, tc.batchOff, tc.clipSkipOff)
		if !bytes.Equal(baseline.Pix, got.Pix) {
			p, a, b := firstDifference(baseline, got)
			t.Fatalf("%s differs from unbatched_clipSkipOn at %v: want %v, got %v (draws %d vs %d)",
				tc.name, p, a, b, draws, baseDraws)
		}
	}
}

func TestBatchMatchesUnbatched2x2Random(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	for id := uint32(1); id <= 6; id++ {
		f.solid(id, int(4+id), int(5+id), uint8(160+id*15))
	}
	img1 := patternImage(12, 12)
	img2 := solidImage(8, 8, rgba(green))
	mask1 := coverageMask(10, 10)
	mask2 := coverageMask(8, 12)

	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0x6261746368))
			var sc scene.Scene
			const W, H = 256, 256
			sc.Reset(W, H, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})

			clipDepth := 0
			layerDepth := 0
			pushRandClip := func() {
				if clipDepth >= 3 {
					return
				}
				x := float32(rng.IntN(220) - 20)
				y := float32(rng.IntN(220) - 20)
				w := float32(20 + rng.IntN(160))
				h := float32(20 + rng.IntN(160))
				r := scene.Rect{X: x, Y: y, W: w, H: h}
				switch rng.IntN(3) {
				case 0:
					sc.PushClip(r)
				case 1:
					sc.PushRoundedClip(r, [4]float32{float32(rng.IntN(18)), float32(rng.IntN(18)), float32(rng.IntN(18)), float32(rng.IntN(18))})
				case 2:
					sc.PushInsetClip(r, scene.UniformRadii(float32(rng.IntN(12))), [4]float32{2, 3, 2, 3})
				}
				clipDepth++
			}

			for step := range 85 {
				switch rng.IntN(12) {
				case 0:
					pushRandClip()
				case 1:
					if clipDepth > 0 {
						sc.PopClip()
						clipDepth--
					}
				case 2:
					if layerDepth < 2 && step < 75 {
						bx, by := float32(rng.IntN(180)-10), float32(rng.IntN(180)-10)
						bw, bh := float32(24+rng.IntN(72)), float32(24+rng.IntN(72))
						bounds := scene.Rect{X: bx, Y: by, W: bw, H: bh}
						origin := scene.Point{X: bx + bw*0.5, Y: by + bh*0.5}
						switch rng.IntN(3) {
						case 0:
							sc.PushLayer(scene.Layer{Bounds: bounds, Opacity: 0.75, Scale: 0.85, Rotation: 0.15, Origin: origin})
						case 1:
							lt := scene.NewLayerTransform(mul4(perspective4(500), rotateY4(deg(20+float64(rng.IntN(20))))), true)
							sc.PushTransformedLayer(scene.Layer{Bounds: bounds, Opacity: 0.85, Scale: 1, Origin: origin}, lt)
						case 2:
							sc.PushLayer(plainLayer(bounds, 0.7))
						}
						layerDepth++
					}
				case 3:
					if layerDepth > 0 {
						sc.PopLayer()
						layerDepth--
					}
				case 4, 5: // Quad (including translucent, bordered, negative coords, extreme coords)
					x, y := float32(rng.IntN(280)-30), float32(rng.IntN(280)-30)
					w, h := float32(4+rng.IntN(50)), float32(4+rng.IntN(50))
					if rng.IntN(25) == 0 {
						x, y, w, h = -1e10, -1e10, 2e10, 2e10
					}
					sc.AddQuad(scene.Quad{
						Bounds:      scene.Rect{X: x, Y: y, W: w, H: h},
						Fill:        scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.3 + 0.7*rng.Float32()},
						BorderColor: scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.8},
						BorderWidth: float32(rng.IntN(3)),
						Radii:       scene.UniformRadii(float32(rng.IntN(10))),
					})
				case 6: // Shadow
					sc.AddShadow(scene.Shadow{
						Bounds: scene.Rect{X: float32(rng.IntN(240) - 10), Y: float32(rng.IntN(240) - 10), W: float32(8 + rng.IntN(40)), H: float32(8 + rng.IntN(40))},
						Radii:  scene.UniformRadii(float32(rng.IntN(8))),
						Blur:   float32(rng.IntN(10)),
						Spread: float32(rng.IntN(7) - 3),
						Color:  scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.4 + 0.5*rng.Float32()},
					})
				case 7, 8: // Multi-glyph CmdGlyphs span (sometimes dispersed across canvas)
					nGlyphs := 1 + rng.IntN(4)
					col := scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.4 + 0.6*rng.Float32()}
					for range nGlyphs {
						gid := uint32(1 + rng.IntN(6))
						sc.AddGlyph(scene.Glyph{
							Key:   key(gid),
							X:     float32(rng.IntN(260) - 10),
							Y:     float32(rng.IntN(260) - 10),
							Color: col,
						})
					}
				case 9: // Image alternating between 2 keys
					k := uint64(1 + rng.IntN(2))
					src := img1
					if k == 2 {
						src = img2
					}
					sc.AddImage(scene.Image{
						Bounds:  scene.Rect{X: float32(rng.IntN(240) - 10), Y: float32(rng.IntN(240) - 10), W: float32(8 + rng.IntN(28)), H: float32(8 + rng.IntN(28))},
						Src:     src,
						Key:     k,
						Radii:   scene.UniformRadii(float32(rng.IntN(6))),
						Opacity: 0.4 + 0.6*rng.Float32(),
					})
				case 10: // Mask alternating between 2 keys
					k := uint64(10 + rng.IntN(2))
					src := mask1
					if k == 11 {
						src = mask2
					}
					sc.AddMask(scene.Mask{
						X:     float32(rng.IntN(240) - 10),
						Y:     float32(rng.IntN(240) - 10),
						Src:   src,
						Key:   k,
						Color: scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.5 + 0.5*rng.Float32()},
					})
				case 11: // Scaled scene transform block
					sc.SetTransform(scene.Transform{Scale: 0.5 + 0.5*rng.Float32(), X: float32(rng.IntN(20) - 10), Y: float32(rng.IntN(20) - 10)})
					sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(rng.IntN(200)), Y: float32(rng.IntN(200)), W: 24, H: 18}, Fill: scene.Color{R: 0.9, G: 0.4, B: 0.2, A: 0.7}})
					sc.SetTransform(scene.Identity)
				}
			}
			for layerDepth > 0 {
				sc.PopLayer()
				layerDepth--
			}
			for clipDepth > 0 {
				sc.PopClip()
				clipDepth--
			}
			assert2x2ZeroPixelDiff(t, c, &sc, f)
		})
	}
}

func TestBatchConservativeLayersAndExtremeCoordsGPU(t *testing.T) {
	c := newTestContext(t)
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	// 1. P1-1 regression: 64x32 scene recorded first, then rendered to 23x32 target with rounded clip {0,0,60,32} r=4,
	// Origin.X=33554456, and homogeneous shift H={1,0,21, 0,1,0, 0,0,1}. Pixel (22,12) must remain visible red.
	var largeShift scene.Scene
	largeShift.Reset(64, 32, black)
	largeShift.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 60, H: 32}, scene.UniformRadii(4))
	shiftLT := scene.NewLayerTransform([16]float64{
		1, 0, 0, 21,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	largeShift.PushTransformedLayer(scene.Layer{
		Bounds:  scene.Rect{X: 3, Y: 8, W: 12, H: 16},
		Opacity: 1,
		Scale:   1,
		Origin:  scene.Point{X: 33554456, Y: 16},
	}, shiftLT)
	largeShift.AddQuad(scene.Quad{Bounds: scene.Rect{X: 3, Y: 8, W: 12, H: 16}, Fill: red})
	largeShift.PopLayer()
	largeShift.PopClip()
	largeShift.Width, largeShift.Height = 23, 32
	largeShiftImg, _ := renderWithModes(t, c, &largeShift, nil, false, false)
	if got := largeShiftImg.RGBAAt(22, 12); got != rgba(red) {
		t.Fatalf("P1-1 large-origin layer pixel (22,12) = %v, want red %v", got, rgba(red))
	}
	assert2x2ZeroPixelDiff(t, c, &largeShift, nil)

	// 2. 128x32 target with large-origin rotated layer whose output stays visible inside target.
	var bigOrigin scene.Scene
	bigOrigin.Reset(128, 32, black)
	bigOrigin.PushLayer(scene.Layer{
		Bounds:   scene.Rect{X: 8, Y: 4, W: 48, H: 24},
		Opacity:  0.8,
		Scale:    1,
		Rotation: 1e-6,
		Origin:   scene.Point{X: 33554432, Y: 16},
	})
	bigOrigin.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 6, W: 40, H: 20}, Fill: red})
	bigOrigin.PopLayer()
	bigOrigin.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 8, W: 30, H: 16}, Fill: scene.Color{G: 1, A: 0.5}})
	bigOriginImg, _ := renderWithModes(t, c, &bigOrigin, nil, false, false)
	nonBlack := 0
	for i := 0; i < len(bigOriginImg.Pix); i += 4 {
		if bigOriginImg.Pix[i] > 0 || bigOriginImg.Pix[i+1] > 0 || bigOriginImg.Pix[i+2] > 0 {
			nonBlack++
		}
	}
	if nonBlack == 0 {
		t.Fatal("large-origin rotated layer test produced all-black output")
	}
	assert2x2ZeroPixelDiff(t, c, &bigOrigin, nil)

	// 3. Perspective layer genuinely crossing near plane (min w < scene.NearPlane) with both
	// clipped and visible parts + +/-1e10 quad + +/-Inf + NaN primitives.
	var persp scene.Scene
	persp.Reset(128, 128, black)
	persp.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 128, H: 128}, Fill: scene.Color{R: 0.1, G: 0.2, B: 0.4, A: 1}})
	persp.AddQuad(scene.Quad{Bounds: scene.Rect{X: -1e10, Y: -1e10, W: 2e10, H: 2e10}, Fill: scene.Color{R: 0.1, G: 0.2, B: 0.4, A: 0.5}})
	persp.AddQuad(scene.Quad{Bounds: scene.Rect{X: nan, Y: 10, W: 20, H: 20}, Fill: white})
	persp.AddQuad(scene.Quad{Bounds: scene.Rect{X: -inf, Y: 0, W: inf, H: 128}, Fill: scene.Color{B: 0.5, A: 0.2}})
	persp.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 10, Y: 10, W: 20, H: 20}, Blur: inf, Color: white})
	lt := scene.NewLayerTransform(mul4(perspective4(40), rotateY4(deg(65))), true)
	persp.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: 16, Y: 16, W: 96, H: 96}, Opacity: 0.9, Scale: 1, Origin: scene.Point{X: 64, Y: 64}}, lt)
	persp.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 88, H: 88}, Fill: green, Radii: scene.UniformRadii(8)})
	persp.PopLayer()
	persp.AddQuad(scene.Quad{Bounds: scene.Rect{X: 40, Y: 40, W: 32, H: 32}, Fill: scene.Color{R: 1, A: 0.5}})
	perspImg, _ := renderWithModes(t, c, &persp, nil, false, false)
	greenHit, clippedHit := false, false
	for y := range 128 {
		for x := range 128 {
			px := perspImg.RGBAAt(x, y)
			if px.G > 150 && px.R < 50 {
				greenHit = true
			}
			if px.G < 80 && px.B > 60 {
				clippedHit = true
			}
		}
	}
	if !greenHit || !clippedHit {
		t.Fatalf("near-plane perspective test lacked visible/clipped split: greenHit=%v clippedHit=%v", greenHit, clippedHit)
	}
	assert2x2ZeroPixelDiff(t, c, &persp, nil)

	// 4. Subpixel quads/images and translucent adjacent/2px-gapped quads/images.
	var subpix scene.Scene
	subpix.Reset(64, 64, black)
	imgA := solidImage(8, 8, rgba(red))
	imgB := solidImage(8, 8, rgba(green))
	subpix.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10.1, Y: 10.1, W: 0.1, H: 0.1}, Fill: scene.Color{R: 1, G: 0.4, A: 0.8}})
	subpix.AddImage(scene.Image{Bounds: scene.Rect{X: 9.9, Y: 9.9, W: 0.2, H: 0.2}, Src: imgA, Key: 101, Opacity: 0.7})
	subpix.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 10, W: 8, H: 8}, Fill: scene.Color{R: 0.9, G: 0.2, A: 0.6}})
	subpix.AddImage(scene.Image{Bounds: scene.Rect{X: 30, Y: 10, W: 8, H: 8}, Src: imgB, Key: 102, Opacity: 0.6})
	subpix.AddQuad(scene.Quad{Bounds: scene.Rect{X: 28, Y: 10, W: 2, H: 8}, Fill: scene.Color{B: 1, A: 0.5}})
	subpix.AddImage(scene.Image{Bounds: scene.Rect{X: 20, Y: 22, W: 8, H: 8}, Src: imgA, Key: 101, Opacity: 0.5})
	subpix.AddImage(scene.Image{Bounds: scene.Rect{X: 28, Y: 22, W: 8, H: 8}, Src: imgB, Key: 102, Opacity: 0.5})
	assert2x2ZeroPixelDiff(t, c, &subpix, nil)

	// 5. P1-A regression: 64x32 scene with rounded clip {0,0,60,32} r=4 and
	// Quad{Bounds: {24, 0, 1<<30, 32}} rendered to 23x32. float32 vertex math
	// pulls left edge to 0, so (12,16) must render red and match 2x2 bit-for-bit.
	var p1aQuad scene.Scene
	p1aQuad.Reset(64, 32, black)
	p1aQuad.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 60, H: 32}, scene.UniformRadii(4))
	p1aQuad.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 0, W: 1 << 30, H: 32}, Fill: red})
	p1aQuad.PopClip()
	p1aQuad.Width, p1aQuad.Height = 23, 32
	p1aImg, _ := renderWithModes(t, c, &p1aQuad, nil, false, false)
	if got := p1aImg.RGBAAt(12, 16); got.R == 0 || got.G != 0 || got.B != 0 {
		t.Fatalf("P1-A large-quad pixel (12,16) = %v, want non-zero red coverage", got)
	}
	assert2x2ZeroPixelDiff(t, c, &p1aQuad, nil)

	// 6. P1-B regression: high-scale linear layer (!barrier, extraSlack > 1.0)
	// with float64 envelope edge right past target clip scissor must match 2x2 bit-for-bit.
	const a = 250.0 + 44.0/65536.0
	const bCoef = -(250.0 + 1.0/65536.0)
	var p1bLayer scene.Scene
	p1bLayer.Reset(640, 4420, black)
	p1bLayer.PushRoundedClip(scene.Rect{X: 25, Y: 4389, W: 600, H: 20}, scene.UniformRadii(12))
	linLT := scene.NewLayerTransform([16]float64{
		a, bCoef, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	p1bLayer.PushTransformedLayer(scene.Layer{
		Bounds:  scene.Rect{X: 12639, Y: 4391, W: 1, H: 1},
		Opacity: 1,
		Scale:   1,
		Origin:  scene.Point{X: 8278 + 1.0/1024.0, Y: 0},
	}, linLT)
	p1bLayer.AddQuad(scene.Quad{Bounds: scene.Rect{X: 12639, Y: 4391, W: 1, H: 1}, Fill: red})
	p1bLayer.PopLayer()
	p1bLayer.PopClip()
	p1bLayer.Width, p1bLayer.Height = 31, 4420
	assert2x2ZeroPixelDiff(t, c, &p1bLayer, nil)
}

func TestBatchMultilineDispersedTextAndMotionGridGPU(t *testing.T) {
	c := newTestContext(t)

	// 1. Multiline dispersed text scene with interleaved translucent quads.
	fText := newFakeRaster()
	fText.solid('A', 8, 12, 255)
	var ml scene.Scene
	ml.Reset(320, 240, black)
	ml.AddQuad(scene.Quad{Bounds: scene.Rect{X: 100, Y: 90, W: 80, H: 40}, Fill: scene.Color{R: 0.8, G: 0.2, B: 0.2, A: 0.7}})
	ml.AddGlyph(scene.Glyph{Key: key('A'), X: 16, Y: 24, Color: white})
	ml.AddGlyph(scene.Glyph{Key: key('A'), X: 280, Y: 200, Color: white})
	ml.AddQuad(scene.Quad{Bounds: scene.Rect{X: 120, Y: 100, W: 40, H: 20}, Fill: scene.Color{G: 0.8, B: 0.4, A: 0.6}})
	_, mlUnbatchedDraws := renderWithModes(t, c, &ml, fText, true, false)
	_, mlBatchedDraws := renderWithModes(t, c, &ml, fText, false, false)
	t.Logf("GPU multiline dispersed text: Draws %d -> %d", mlUnbatchedDraws, mlBatchedDraws)
	assert2x2ZeroPixelDiff(t, c, &ml, fText)

	// 2. Motion-like 200-tile grid (flat & 30 scale layers) on real GPU.
	for _, layered := range []bool{false, true} {
		sc, f := buildMotionLikeScene(layered)
		_, unbatchedDraws := renderWithModes(t, c, sc, f, true, false)
		_, batchedDraws := renderWithModes(t, c, sc, f, false, false)
		t.Logf("GPU motion-like 200 tiles (layered=%v): Draws %d -> %d", layered, unbatchedDraws, batchedDraws)
		if !layered && batchedDraws > 4 {
			t.Fatalf("flat motion grid GPU draws = %d, want <= 4", batchedDraws)
		}
		if layered && batchedDraws >= 40 {
			t.Fatalf("layered motion grid GPU draws = %d, want < 40", batchedDraws)
		}
		assert2x2ZeroPixelDiff(t, c, sc, f)
	}
}

func TestBatchUnmaskedOversizedFill(t *testing.T) {
	c := newTestContext(t)
	for _, size := range []float32{2 * maxSafeBatchCoord, 2*maxSafeBatchCoord + 1, 1 << 30} {
		var sc scene.Scene
		sc.Reset(64, 32, black)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 8, W: size, H: size}, Fill: red})
		img := render(t, c, &sc, nil)
		for _, p := range [][2]int{{12, 16}, {23, 16}, {32, 7}, {24, 8}, {63, 31}} {
			want := black
			if p[0] >= 24 && p[1] >= 8 {
				want = red
			}
			if got := img.RGBAAt(p[0], p[1]); got != rgba(want) {
				t.Fatalf("size %g, pixel %v = %v, want %v", size, p, got, rgba(want))
			}
		}
		assert2x2ZeroPixelDiff(t, c, &sc, nil)
	}
}
