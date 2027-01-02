//go:build !wasm && !android && !ios

package swrender_test

import (
	"image"
	"image/color"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/swrender"
	"github.com/linuxsong/ambi/internal/text"
)

func makeCheckerTile(w, h int, a, b color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := a
			if (x/4+y/4)%2 == 1 {
				c = b
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func makeCircleMask(size int) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, size, size))
	r := float64(size) * 0.42
	c := float64(size) * 0.5
	for y := range size {
		for x := range size {
			if math.Hypot(float64(x)+0.5-c, float64(y)+0.5-c) <= r {
				img.SetAlpha(x, y, color.Alpha{A: 220})
			}
		}
	}
	return img
}

func imageDiffStats(a, b *image.RGBA) (rmse float64, maxDiff int, maxAt image.Point) {
	bounds := a.Bounds()
	var sumSq float64
	count := float64(bounds.Dx() * bounds.Dy() * 4)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			ca, cb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			diffs := [4]int{
				int(ca.R) - int(cb.R),
				int(ca.G) - int(cb.G),
				int(ca.B) - int(cb.B),
				int(ca.A) - int(cb.A),
			}
			for _, d := range diffs {
				sumSq += float64(d * d)
				ad := d
				if ad < 0 {
					ad = -ad
				}
				if ad > maxDiff {
					maxDiff = ad
					maxAt = image.Pt(x, y)
				}
			}
		}
	}
	return math.Sqrt(sumSq / count), maxDiff, maxAt
}

func localMaxDiff(a, b *image.RGBA, rect image.Rectangle) (int, image.Point) {
	maxDiff := 0
	maxAt := rect.Min
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			ca, cb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			for _, d := range [4]int{int(ca.R) - int(cb.R), int(ca.G) - int(cb.G), int(ca.B) - int(cb.B), int(ca.A) - int(cb.A)} {
				if d < 0 {
					d = -d
				}
				if d > maxDiff {
					maxDiff = d
					maxAt = image.Pt(x, y)
				}
			}
		}
	}
	return maxDiff, maxAt
}

func countNonBackground(img *image.RGBA, bg color.RGBA) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y) != bg {
				n++
			}
		}
	}
	return n
}

func clearToPM8(c scene.Color) color.RGBA {
	clamp := func(v float32) float32 {
		if !(v > 0) {
			return 0
		}
		if v >= 1 {
			return 1
		}
		return v
	}
	a := clamp(c.A)
	toB := func(v float32) uint8 { return uint8(v*255 + 0.5) }
	return color.RGBA{R: toB(clamp(c.R) * a), G: toB(clamp(c.G) * a), B: toB(clamp(c.B) * a), A: toB(a)}
}

type compareCase struct {
	name      string
	maxRMSE   float64
	maxLocal  int
	localRect image.Rectangle
	build     func() *scene.Scene
}

func TestSWRenderMatchesGPU(t *testing.T) {
	gpuCtx := newCompareGPUContext(t)
	sw := swrender.New()
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatalf("text.NewFontSystem: %v", err)
	}
	raster := fs.NewGlyphRasterizer()
	defer raster.Close()

	linearTile := makeCheckerTile(32, 32, color.RGBA{220, 40, 40, 220}, color.RGBA{20, 180, 220, 255})
	nearestTile := makeCheckerTile(8, 8, color.RGBA{30, 240, 90, 255}, color.RGBA{240, 230, 40, 255})
	mask := makeCircleMask(24)

	cases := []compareCase{
		{
			name:      "QuadsBordersCircleAndDiagonal",
			maxRMSE:   2.0,
			maxLocal:  2,
			localRect: image.Rect(0, 0, 160, 120),
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})
				sc.AddBorderQuad(scene.Quad{
					Bounds:      scene.Rect{X: 8, Y: 8, W: 70, H: 46},
					Fill:        scene.Color{R: 0.9, G: 0.25, B: 0.2, A: 0.85},
					BorderColor: scene.Color{R: 0.98, G: 0.92, B: 0.3, A: 1},
					Radii:       [4]float32{12, 4, 16, 8},
				}, [4]float32{2, 5, 3, 6})
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 90, Y: 10, W: 38, H: 38},
					Fill:        scene.Color{R: 0.2, G: 0.75, B: 0.95, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 0.9},
					BorderWidth: 2,
					Radii:       scene.UniformRadii(19),
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 14, Y: 62, W: 100, H: 50},
					Fill:   scene.Color{R: 0.3, G: 0.85, B: 0.4, A: 0.6},
					Radii:  [4]float32{40, 10, 40, 10},
				})
				return &sc
			},
		},
		{
			name:      "ClipMasks4TapAndInset",
			maxRMSE:   2.0,
			maxLocal:  2,
			localRect: image.Rect(6, 6, 40, 40),
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.06, G: 0.08, B: 0.12, A: 1})
				sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 144, H: 104}, scene.UniformRadii(18))
				sc.PushRoundedClip(scene.Rect{X: 14, Y: 12, W: 132, H: 96}, scene.UniformRadii(16))
				sc.PushInsetClip(scene.Rect{X: 20, Y: 18, W: 120, H: 84}, scene.UniformRadii(14), [4]float32{3, 6, 4, 8})
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 160, H: 120}, Fill: scene.Color{R: 0.9, G: 0.4, B: 0.2, A: 0.95}})
				sc.PopClip()
				sc.PopClip()
				sc.PopClip()
				return &sc
			},
		},
		{
			name:     "GlyphsMasksAndGradMasks",
			maxRMSE:  2.0,
			maxLocal: 2,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(180, 96, scene.Color{R: 0.95, G: 0.95, B: 0.92, A: 1})
				para := fs.Layout("Hello ambi!", text.Style{Size: 20}, text.LayoutOptions{})
				for _, line := range para.Lines {
					for _, g := range line.Glyphs {
						sc.AddGlyph(scene.Glyph{
							Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20},
							X:     16 + g.X,
							Y:     36,
							Color: scene.Color{R: 0.1, G: 0.15, B: 0.25, A: 0.95},
						})
					}
				}
				sc.AddMask(scene.Mask{X: 20, Y: 54, Src: mask, Key: 11, Color: scene.Color{R: 0.95, G: 0.3, B: 0.15, A: 0.9}})
				sc.AddGradMask(scene.GradMask{
					X: 60, Y: 54, Src: mask, Key: 11,
					T0: 0, GX: 1.0 / 24.0, GY: 0, Opacity: 0.9,
					C0: scene.Color{R: 0.9, G: 0.1, B: 0.2, A: 1},
					C1: scene.Color{R: 0.1, G: 0.3, B: 0.95, A: 1},
				})
				return &sc
			},
		},
		{
			name:     "ImagesLinearNearestAffine",
			maxRMSE:  2.0,
			maxLocal: 2,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 100, scene.Color{R: 0.12, G: 0.12, B: 0.12, A: 1})
				sc.AddImage(scene.Image{
					Bounds: scene.Rect{X: 8, Y: 10, W: 56, H: 56}, Src: linearTile, Key: 101, Version: 1,
					Radii: scene.UniformRadii(8), Opacity: 0.9, Filter: scene.FilterLinear,
				})
				sc.AddImage(scene.Image{
					Bounds: scene.Rect{X: 72, Y: 10, W: 36, H: 36}, Src: nearestTile, Key: 102, Version: 1,
					Opacity: 1, Filter: scene.FilterNearest,
				})
				cosA, sinA := float32(math.Cos(0.35)), float32(math.Sin(0.35))
				sc.AddImage(scene.Image{
					Bounds: scene.Rect{X: 118, Y: 18, W: 34, H: 34}, Src: linearTile, Key: 101, Version: 1,
					Opacity: 0.85, HasAffine: true, Affine: [4]float32{cosA, -sinA, sinA, cosA},
				})
				return &sc
			},
		},
		{
			name:     "LayersNestedAnd25DPerspective",
			maxRMSE:  2.0,
			maxLocal: 2,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.05, G: 0.06, B: 0.09, A: 1})
				sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 144, H: 104}, scene.UniformRadii(14))
				sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 16, Y: 16, W: 80, H: 60}, Opacity: 0.75, Scale: 1.05, Rotation: 0.1, Origin: scene.Point{X: 56, Y: 46}})
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 64, H: 46}, Fill: scene.Color{R: 0.95, G: 0.45, B: 0.15, A: 1}, Radii: scene.UniformRadii(8)})
				sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 28, Y: 28, W: 44, H: 30}, Opacity: 0.6, Scale: 1})
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 28, Y: 28, W: 44, H: 30}, Fill: scene.Color{R: 0.1, G: 0.85, B: 0.9, A: 1}})
				sc.PopLayer()
				sc.PopLayer()
				xf := scene.NewLayerTransform([16]float64{
					1.0, 0.06, 0, 0,
					-0.05, 0.95, 0, 0,
					0, 0, 1, 0,
					0.002, 0.001, 0, 1,
				}, false)
				sc.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: 70, Y: 35, W: 64, H: 60}, Opacity: 0.88, Scale: 1, Origin: scene.Point{X: 102, Y: 65}}, xf)
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 72, Y: 37, W: 60, H: 56}, Fill: scene.Color{R: 0.4, G: 0.5, B: 1.0, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 1}, BorderWidth: 2, Radii: scene.UniformRadii(6),
				})
				sc.PopLayer()
				sc.PopClip()
				return &sc
			},
		},
		{
			name:      "RoundedShadowsBlurSmallAndLarge",
			maxRMSE:   8.0,
			maxLocal:  7,
			localRect: image.Rect(0, 0, 180, 120),
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(180, 120, scene.Color{R: 0.95, G: 0.95, B: 0.92, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 16, Y: 16, W: 64, H: 40}, Radii: scene.UniformRadii(10),
					Blur: 4, Spread: 1, Color: scene.Color{R: 0.05, G: 0.08, B: 0.15, A: 0.5},
				})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 96, Y: 20, W: 66, H: 72}, Radii: scene.UniformRadii(14),
					Blur: 12, Spread: 2, Color: scene.Color{R: 0.05, G: 0.08, B: 0.15, A: 0.5},
				})
				return &sc
			},
		},
		{
			name:     "RoundedShadowDegenerateBlur601",
			maxRMSE:  8.0,
			maxLocal: 7,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(340, 340, scene.Color{R: 1, G: 1, B: 1, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 20, Y: 20, W: 300, H: 300}, Radii: scene.UniformRadii(150),
					Blur: 6.01, Color: scene.Color{R: 0, G: 0, B: 0, A: 1},
				})
				return &sc
			},
		},
		{
			name:     "RoundedShadowNineGridBlur601",
			maxRMSE:  8.0,
			maxLocal: 7,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(220, 220, scene.Color{R: 1, G: 1, B: 1, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 20, Y: 20, W: 180, H: 180}, Radii: scene.UniformRadii(60),
					Blur: 6.01, Color: scene.Color{R: 0, G: 0, B: 0, A: 1},
				})
				return &sc
			},
		},
		{
			name:     "RoundedShadowW220R100Blur6001",
			maxRMSE:  8.0,
			maxLocal: 7,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(260, 260, scene.Color{R: 1, G: 1, B: 1, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 20, Y: 20, W: 220, H: 220}, Radii: scene.UniformRadii(100),
					Blur: 6.001, Color: scene.Color{R: 0, G: 0, B: 0, A: 1},
				})
				return &sc
			},
		},
		{
			name:     "RoundedShadowW300R140Blur6001",
			maxRMSE:  8.0,
			maxLocal: 7,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(340, 340, scene.Color{R: 1, G: 1, B: 1, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 20, Y: 20, W: 300, H: 300}, Radii: scene.UniformRadii(140),
					Blur: 6.001, Color: scene.Color{R: 0, G: 0, B: 0, A: 1},
				})
				return &sc
			},
		},
		{
			name:     "RoundedShadowWideW420R140Blur8",
			maxRMSE:  8.0,
			maxLocal: 7,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(460, 380, scene.Color{R: 1, G: 1, B: 1, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 20, Y: 20, W: 420, H: 340}, Radii: scene.UniformRadii(140),
					Blur: 8.0, Color: scene.Color{R: 0, G: 0, B: 0, A: 1},
				})
				return &sc
			},
		},
		{
			name:     "RoundedShadowDownsampleCritW240R96Blur8",
			maxRMSE:  8.0,
			maxLocal: 7,
			build: func() *scene.Scene {
				var sc scene.Scene
				sc.Reset(280, 280, scene.Color{R: 1, G: 1, B: 1, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 20, Y: 20, W: 240, H: 240}, Radii: scene.UniformRadii(96),
					Blur: 8.0, Color: scene.Color{R: 0, G: 0, B: 0, A: 1},
				})
				return &sc
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := tc.build()
			gImg, err := gpuCtx.RenderImage(sc, raster)
			if err != nil {
				t.Fatalf("gpu RenderImage: %v", err)
			}
			sImg, err := sw.RenderImage(sc, raster)
			if err != nil {
				t.Fatalf("swrender RenderImage: %v", err)
			}
			bg := clearToPM8(sc.Clear)
			gFG := countNonBackground(gImg, bg)
			sFG := countNonBackground(sImg, bg)
			if gFG == 0 || sFG == 0 {
				t.Fatalf("%s: empty foreground pixels (gpu=%d sw=%d)", tc.name, gFG, sFG)
			}
			rmse, maxD, maxAt := imageDiffStats(gImg, sImg)
			t.Logf("%s: fg=(gpu:%d sw:%d) RMSE=%.3f LSB maxDiff=%d at %v", tc.name, gFG, sFG, rmse, maxD, maxAt)
			if rmse >= tc.maxRMSE {
				t.Fatalf("%s: RMSE %.3f >= %.3f (maxDiff=%d at %v)", tc.name, rmse, tc.maxRMSE, maxD, maxAt)
			}
			if maxD > tc.maxLocal {
				t.Fatalf("%s: full-image maxDiff %d > %d at %v", tc.name, maxD, tc.maxLocal, maxAt)
			}
			if !tc.localRect.Empty() {
				ld, lat := localMaxDiff(gImg, sImg, tc.localRect)
				t.Logf("%s: local%v maxDiff=%d at %v", tc.name, tc.localRect, ld, lat)
				if ld > tc.maxLocal {
					t.Fatalf("%s: local%v maxDiff %d > %d at %v", tc.name, tc.localRect, ld, tc.maxLocal, lat)
				}
			}
		})
	}
}

func buildTestWavyTiles(thickness, amplitude float64, halfWave, halfHeight int) (*paint.Tiles, int) {
	period := 2 * halfWave
	stripW := period
	if period <= paint.TileSize {
		stripW = (paint.TileSize / period) * period
	}
	waves := stripW / halfWave
	h := float64(halfWave)
	cy := float64(halfHeight)
	dy := 4.0 * amplitude / 3.0
	path := paint.NewPathCap(waves+5, 2+(waves+4)*6)
	path.MoveTo(float32(-2.0*h), float32(cy))
	for m := -2; m < waves+2; m++ {
		x0 := float64(m) * h
		ctrlY := cy + dy
		if m&1 != 0 {
			ctrlY = cy - dy
		}
		path.CubicTo(
			float32(x0+h/3.0), float32(ctrlY),
			float32(x0+2.0*h/3.0), float32(ctrlY),
			float32(x0+h), float32(cy),
		)
	}
	op := paint.Operation{
		Path:      &path,
		Transform: paint.Transform{Scale: 1},
		Stroke: &paint.StrokeStyle{
			Width: thickness,
			Cap:   paint.CapButt,
			Join:  paint.JoinRound,
		},
		Tolerance: 0.25,
	}
	shape, ok := op.Shape()
	if !ok {
		panic("wavy shape build failed")
	}
	return paint.NewTilesClipped(shape, image.Rect(0, 0, stripW, 2*halfHeight), nil), stripW
}

func emitTestWavy(sc *scene.Scene, tiles *paint.Tiles, stripW, left, right, top0, halfHeight int, key uint64, col scene.Color) image.Rectangle {
	top, bottom := top0, top0+2*halfHeight
	clip := scene.Rect{X: float32(left), Y: float32(top), W: float32(right - left), H: float32(bottom - top)}
	sc.PushClip(clip)
	kStart := left / stripW
	if left < 0 && left%stripW != 0 {
		kStart--
	}
	kEnd := (right + stripW - 1) / stripW
	for k := kStart; k < kEnd; k++ {
		origin := k * stripW
		localVis := image.Rect(max(left-origin, 0), 0, min(right-origin, stripW), 2*halfHeight)
		tiles.Draw(localVis, func(i int, at image.Point, m *image.Alpha) {
			sc.AddMask(scene.Mask{
				X:     float32(origin + at.X),
				Y:     float32(top0 + at.Y),
				Src:   m,
				Key:   paint.TileKey(key, i),
				Color: col,
			})
		})
	}
	sc.PopClip()
	return image.Rect(left, top, right, bottom)
}

// T28: Cross-backend GPU vs Software parity for WavyUnderline across single-tile,
// multi-tile, translucent, clipped scenes, control diff bounds, and fresh GPU Context reload.
func TestSWRenderMatchesGPUWavyUnderline(t *testing.T) {
	gpuCtx := newCompareGPUContext(t)
	sw := swrender.New()
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatalf("text.NewFontSystem: %v", err)
	}
	raster := fs.NewGlyphRasterizer()
	defer raster.Close()

	singleTiles, singleW := buildTestWavyTiles(2.0, 2.0, 4, 4)   // P=8, W=64, single tile
	multiTiles, multiW := buildTestWavyTiles(24.0, 20.4, 48, 34) // P=96 > 64, multi-tile (2x2)

	type wavyCase struct {
		name      string
		build     func(withWavy bool) (*scene.Scene, image.Rectangle)
		wantTiles int
	}
	cases := []wavyCase{
		{
			name: "SingleTileOpaque",
			build: func(withWavy bool) (*scene.Scene, image.Rectangle) {
				var sc scene.Scene
				sc.Reset(180, 60, scene.Color{R: 0.96, G: 0.96, B: 0.94, A: 1})
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 8, W: 164, H: 14}, Fill: scene.Color{R: 0.2, G: 0.2, B: 0.25, A: 1}})
				var dirty image.Rectangle
				if withWavy {
					dirty = emitTestWavy(&sc, singleTiles, singleW, 12, 168, 30, 4, 1<<62|0x101, scene.Color{R: 0.85, G: 0.12, B: 0.12, A: 1})
				}
				return &sc, dirty
			},
			wantTiles: 1,
		},
		{
			name: "MultiTileTallStrip",
			build: func(withWavy bool) (*scene.Scene, image.Rectangle) {
				var sc scene.Scene
				sc.Reset(240, 120, scene.Color{R: 0.95, G: 0.97, B: 1.0, A: 1})
				var dirty image.Rectangle
				if withWavy {
					dirty = emitTestWavy(&sc, multiTiles, multiW, 16, 224, 24, 34, 1<<62|0x202, scene.Color{R: 0.1, G: 0.35, B: 0.85, A: 1})
				}
				return &sc, dirty
			},
			wantTiles: 2,
		},
		{
			name: "TranslucentOverBackdrop",
			build: func(withWavy bool) (*scene.Scene, image.Rectangle) {
				var sc scene.Scene
				sc.Reset(180, 72, scene.Color{R: 0.92, G: 0.94, B: 0.9, A: 1})
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 20, W: 160, H: 36}, Fill: scene.Color{R: 0.25, G: 0.55, B: 0.35, A: 1}})
				var dirty image.Rectangle
				if withWavy {
					dirty = emitTestWavy(&sc, singleTiles, singleW, 18, 162, 34, 4, 1<<62|0x303, scene.Color{R: 0.95, G: 0.15, B: 0.1, A: 0.55})
				}
				return &sc, dirty
			},
			wantTiles: 1,
		},
		{
			name: "ClippedInsideRoundedAncestor",
			build: func(withWavy bool) (*scene.Scene, image.Rectangle) {
				var sc scene.Scene
				sc.Reset(180, 72, scene.Color{R: 0.98, G: 0.98, B: 0.98, A: 1})
				sc.PushRoundedClip(scene.Rect{X: 24, Y: 12, W: 120, H: 44}, scene.UniformRadii(14))
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 12, W: 120, H: 44}, Fill: scene.Color{R: 0.9, G: 0.92, B: 0.96, A: 1}})
				var dirty image.Rectangle
				if withWavy {
					dirty = emitTestWavy(&sc, singleTiles, singleW, 10, 170, 32, 4, 1<<62|0x404, scene.Color{R: 0.85, G: 0.2, B: 0.1, A: 0.9})
					dirty = dirty.Intersect(image.Rect(24, 12, 144, 56))
				}
				sc.PopClip()
				return &sc, dirty
			},
			wantTiles: 1,
		},
	}

	var reloadScene *scene.Scene
	var reloadRefGPU *image.RGBA
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc, dirty := tc.build(true)
			ctrlSc, _ := tc.build(false)

			// Pre-render assertions: non-empty masks, valid finite coords, non-zero alpha coverage.
			if len(sc.Masks) < tc.wantTiles {
				t.Fatalf("%s: mask count = %d, want >= %d", tc.name, len(sc.Masks), tc.wantTiles)
			}
			for i, m := range sc.Masks {
				if m.Src == nil || math.IsNaN(float64(m.X)) || math.IsNaN(float64(m.Y)) || !(m.Color.A > 0) {
					t.Fatalf("%s: invalid mask[%d]: %+v", tc.name, i, m)
				}
				hasCoverage := false
				for _, a := range m.Src.Pix {
					if a > 0 {
						hasCoverage = true
						break
					}
				}
				if !hasCoverage {
					t.Fatalf("%s: mask[%d] has zero alpha coverage", tc.name, i)
				}
			}

			gImg, err := gpuCtx.RenderImage(sc, raster)
			if err != nil {
				t.Fatalf("gpu RenderImage: %v", err)
			}
			sImg, err := sw.RenderImage(sc, raster)
			if err != nil {
				t.Fatalf("swrender RenderImage: %v", err)
			}
			if !gImg.Bounds().Eq(sImg.Bounds()) {
				t.Fatalf("bounds mismatch: gpu=%v sw=%v", gImg.Bounds(), sImg.Bounds())
			}

			rmse, maxD, maxAt := imageDiffStats(gImg, sImg)
			t.Logf("%s: masks=%d RMSE=%.3f maxDiff=%d at %v", tc.name, len(sc.Masks), rmse, maxD, maxAt)
			if rmse >= 2.0 {
				t.Fatalf("%s: RMSE %.3f >= 2.0 (maxDiff=%d at %v)", tc.name, rmse, maxD, maxAt)
			}
			if maxD > 2 {
				t.Fatalf("%s: maxDiff %d > 2 at %v", tc.name, maxD, maxAt)
			}

			// Control image with wavy disabled: must differ inside dirty union and match byte-for-byte outside.
			ctrlSW, err := sw.RenderImage(ctrlSc, raster)
			if err != nil {
				t.Fatalf("ctrl swrender RenderImage: %v", err)
			}
			ctrlGPU, err := gpuCtx.RenderImage(ctrlSc, raster)
			if err != nil {
				t.Fatalf("ctrl gpu RenderImage: %v", err)
			}
			diffInsideSW := 0
			diffInsideGPU := 0
			b := sImg.Bounds()
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					inDirty := image.Pt(x, y).In(dirty)
					sp, cp := sImg.RGBAAt(x, y), ctrlSW.RGBAAt(x, y)
					gp, cgp := gImg.RGBAAt(x, y), ctrlGPU.RGBAAt(x, y)
					if inDirty {
						if sp != cp {
							diffInsideSW++
						}
						if gp != cgp {
							diffInsideGPU++
						}
					} else {
						if sp != cp {
							t.Fatalf("%s: SW pixel(%d,%d) outside dirty %v changed: got=%+v ctrl=%+v", tc.name, x, y, dirty, sp, cp)
						}
						if gp != cgp {
							t.Fatalf("%s: GPU pixel(%d,%d) outside dirty %v changed: got=%+v ctrl=%+v", tc.name, x, y, dirty, gp, cgp)
						}
					}
				}
			}
			if diffInsideSW == 0 || diffInsideGPU == 0 {
				t.Fatalf("%s: wavy produced no visible difference vs control (sw=%d gpu=%d)", tc.name, diffInsideSW, diffInsideGPU)
			}

			if tc.name == "MultiTileTallStrip" {
				reloadScene = sc
				reloadRefGPU = gImg
			}
		})
	}

	// Device-loss / Context rebuild parity: a brand-new GPU Context starts with an empty maskCache
	// and must re-upload Mask.Src to match the original GPU and SW renders.
	t.Run("FreshGPUContextReupload", func(t *testing.T) {
		gpuCtx2 := newCompareGPUContext(t)
		gImg2, err := gpuCtx2.RenderImage(reloadScene, raster)
		if err != nil {
			t.Fatalf("gpuCtx2 RenderImage: %v", err)
		}
		if !gImg2.Bounds().Eq(reloadRefGPU.Bounds()) {
			t.Fatalf("fresh GPU context bounds mismatch: %v vs %v", gImg2.Bounds(), reloadRefGPU.Bounds())
		}
		if !slices.Equal(gImg2.Pix, reloadRefGPU.Pix) {
			rmse, maxD, maxAt := imageDiffStats(gImg2, reloadRefGPU)
			t.Fatalf("fresh GPU context render diverged from initial GPU context: RMSE=%.3f maxDiff=%d at %v", rmse, maxD, maxAt)
		}
	})
}
