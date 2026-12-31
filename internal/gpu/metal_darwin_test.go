//go:build darwin && arm64 && !ios

package gpu

import (
	"errors"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/metalnative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func newMetalTestContext(t testing.TB) *Context {
	t.Helper()
	dev, err := metalnative.Open()
	if err != nil {
		t.Fatalf("metalnative.Open failed: %v", err)
	}
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatalf("newContext(metal) failed: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

type synthRaster struct {
	w, h int
}

func (r synthRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	img := image.NewAlpha(image.Rect(0, 0, r.w, r.h))
	id := k.Glyph
	for y := 0; y < r.h; y++ {
		for x := 0; x < r.w; x++ {
			v := uint8(64 + ((x*7 + y*13 + int(id)*37 + int(k.SubX)*19) % 191))
			img.SetAlpha(x, y, color.Alpha{A: v})
		}
	}
	return img, 0, r.h, true
}

func makeCheckerRGBA(w, h int, a, b color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := a
			if (x/4+y/4)%2 == 1 {
				c = b
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func buildComparisonScenes(t *testing.T) []struct {
	name   string
	tol    int
	build  func(t *testing.T, r *scene.GlyphRasterizer) *scene.Scene
	raster scene.GlyphRasterizer
} {
	t.Helper()
	fonts := newFonts(t)
	fontRaster := fonts.NewGlyphRasterizer()
	linearTile := makeCheckerRGBA(32, 32, color.RGBA{220, 40, 40, 220}, color.RGBA{20, 180, 220, 255})
	nearestTile := makeCheckerRGBA(8, 8, color.RGBA{30, 240, 90, 255}, color.RGBA{240, 230, 40, 255})

	return []struct {
		name   string
		tol    int
		build  func(t *testing.T, r *scene.GlyphRasterizer) *scene.Scene
		raster scene.GlyphRasterizer
	}{
		{
			name: "QuadsBorderCircleClipAndScissor",
			tol:  1,
			build: func(t *testing.T, _ *scene.GlyphRasterizer) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})
				// Rounded box with gradient border overlap
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 8, Y: 8, W: 70, H: 46},
					Fill:        scene.Color{R: 0.9, G: 0.25, B: 0.2, A: 0.85},
					BorderColor: scene.Color{R: 0.98, G: 0.92, B: 0.3, A: 1},
					BorderWidth: 3,
					Radii:       [4]float32{12, 4, 16, 8},
				})
				// Analytic circle mode (uniform radii == half width)
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 90, Y: 10, W: 38, H: 38},
					Fill:        scene.Color{R: 0.2, G: 0.75, B: 0.95, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 0.9},
					BorderWidth: 2,
					Radii:       [4]float32{19, 19, 19, 19},
				})
				// Clipped quad exercising SetScissorRect on hardware
				sc.PushClip(scene.Rect{X: 20, Y: 62, W: 110, H: 42})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 5, Y: 50, W: 150, H: 66},
					Fill:   scene.Color{R: 0.3, G: 0.85, B: 0.4, A: 0.75},
					Radii:  [4]float32{10, 10, 10, 10},
				})
				sc.PushClip(scene.Rect{X: 40, Y: 70, W: 50, H: 24})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 0, Y: 0, W: 160, H: 120},
					Fill:   scene.Color{R: 1, G: 0.1, B: 0.7, A: 0.6},
				})
				sc.PopClip()
				sc.PopClip()
				return &sc
			},
		},
		{
			name:   "GlyphsAndShadows",
			tol:    1,
			raster: fontRaster,
			build: func(t *testing.T, _ *scene.GlyphRasterizer) *scene.Scene {
				var sc scene.Scene
				sc.Reset(180, 96, scene.Color{R: 0.95, G: 0.95, B: 0.92, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 16, Y: 14, W: 140, H: 54},
					Radii:  [4]float32{10, 10, 10, 10},
					Blur:   10,
					Spread: 2,
					Color:  scene.Color{R: 0.05, G: 0.08, B: 0.15, A: 0.45},
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 16, Y: 14, W: 140, H: 54},
					Fill:   scene.Color{R: 1, G: 1, B: 1, A: 1},
					Radii:  [4]float32{10, 10, 10, 10},
				})
				for i := uint32(1); i <= 14; i++ {
					sc.AddGlyph(scene.Glyph{
						Key:   scene.GlyphKey{Face: 0, Glyph: i + 10, Size: 20},
						X:     22 + float32(i)*8.25,
						Y:     46,
						Color: scene.Color{R: 0.1, G: 0.15, B: 0.25, A: 0.95},
					})
				}
				return &sc
			},
		},
		{
			name: "ImagesLinearNearestAffine",
			tol:  1,
			build: func(t *testing.T, _ *scene.GlyphRasterizer) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 100, scene.Color{R: 0.12, G: 0.12, B: 0.12, A: 1})
				sc.AddImage(scene.Image{
					Bounds:  scene.Rect{X: 8, Y: 10, W: 56, H: 56},
					Src:     linearTile,
					Key:     101,
					Version: 1,
					Radii:   [4]float32{8, 8, 8, 8},
					Opacity: 0.9,
					Filter:  scene.FilterLinear,
				})
				sc.AddImage(scene.Image{
					Bounds:  scene.Rect{X: 72, Y: 10, W: 36, H: 36},
					Src:     nearestTile,
					Key:     102,
					Version: 1,
					Opacity: 1,
					Filter:  scene.FilterNearest,
				})
				angle := float64(0.35)
				cosA, sinA := float32(math.Cos(angle)), float32(math.Sin(angle))
				sc.AddImage(scene.Image{
					Bounds:    scene.Rect{X: 118, Y: 18, W: 34, H: 34},
					Src:       linearTile,
					Key:       101,
					Version:   1,
					Radii:     [4]float32{4, 4, 4, 4},
					Opacity:   0.85,
					HasAffine: true,
					Affine:    [4]float32{cosA, -sinA, sinA, cosA},
				})
				maskImg := image.NewAlpha(image.Rect(0, 0, 24, 24))
				for y := 0; y < 24; y++ {
					for x := 0; x < 24; x++ {
						if (x-12)*(x-12)+(y-12)*(y-12) <= 100 {
							maskImg.SetAlpha(x, y, color.Alpha{A: 220})
						}
					}
				}
				sc.AddMask(scene.Mask{
					X:     76,
					Y:     56,
					Src:   maskImg,
					Key:   9001,
					Color: scene.Color{R: 1.0, G: 0.4, B: 0.2, A: 0.9},
				})
				return &sc
			},
		},
		{
			name: "LayersNestedPerspectiveAndDeepClip",
			tol:  1,
			build: func(t *testing.T, _ *scene.GlyphRasterizer) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.05, G: 0.06, B: 0.09, A: 1})

				// Build a nested layer with rounded clips (8 levels) and group opacity.
				for d := 0; d < 8; d++ {
					inset := float32(d * 2)
					sc.PushRoundedClip(
						scene.Rect{X: 6 + inset, Y: 6 + inset, W: 148 - inset*2, H: 108 - inset*2},
						[4]float32{14, 14, 14, 14},
					)
				}
				sc.PushLayer(scene.Layer{
					Bounds:   scene.Rect{X: 16, Y: 16, W: 90, H: 70},
					Opacity:  0.75,
					Scale:    1.1,
					Rotation: 0.15,
					Origin:   scene.Point{X: 50, Y: 50},
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 18, Y: 18, W: 70, H: 50},
					Fill:   scene.Color{R: 0.95, G: 0.45, B: 0.15, A: 1},
					Radii:  [4]float32{8, 8, 8, 8},
				})
				sc.PushLayer(scene.Layer{
					Bounds:  scene.Rect{X: 28, Y: 28, W: 48, H: 36},
					Opacity: 0.6,
					Scale:   1,
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 28, Y: 28, W: 48, H: 36},
					Fill:   scene.Color{R: 0.1, G: 0.85, B: 0.9, A: 1},
				})
				sc.PopLayer()
				sc.PopLayer()

				// Perspective transformed layer exercising homogeneous NEAR_PLANE path.
				xf := scene.NewLayerTransform([16]float64{
					1.0, 0.08, 0, 0,
					-0.06, 0.95, 0, 0,
					0, 0, 1, 0,
					0.002, 0.001, 0, 1,
				}, false)
				sc.PushTransformedLayer(scene.Layer{
					Bounds:  scene.Rect{X: 70, Y: 35, W: 64, H: 60},
					Opacity: 0.88,
					Scale:   1,
					Origin:  scene.Point{X: 102, Y: 65},
				}, xf)
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 72, Y: 37, W: 60, H: 56},
					Fill:        scene.Color{R: 0.4, G: 0.5, B: 1.0, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 1},
					BorderWidth: 2,
					Radii:       [4]float32{6, 6, 6, 6},
				})
				sc.PopLayer()

				for d := 0; d < 8; d++ {
					sc.PopClip()
				}
				return &sc
			},
		},
		{
			name: "OddSize13x17Readback",
			tol:  1,
			build: func(t *testing.T, _ *scene.GlyphRasterizer) *scene.Scene {
				var sc scene.Scene
				sc.Reset(13, 17, scene.Color{R: 0.2, G: 0.3, B: 0.4, A: 1})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 2, Y: 3, W: 9, H: 11},
					Fill:   scene.Color{R: 0.9, G: 0.6, B: 0.1, A: 0.8},
					Radii:  [4]float32{2, 2, 2, 2},
				})
				return &sc
			},
		},
	}
}

func TestMetalMatchesWGPUOffscreenPixels(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	metalCtx := newMetalTestContext(t)

	scenarios := buildComparisonScenes(t)
	for _, scSpec := range scenarios {
		t.Run(scSpec.name, func(t *testing.T) {
			r := scSpec.raster
			sc := scSpec.build(t, &r)

			wgpuImg, err := wgpuCtx.RenderImage(sc, r)
			if err != nil {
				t.Fatalf("wgpu RenderImage: %v", err)
			}
			metalImg, err := metalCtx.RenderImage(sc, r)
			if err != nil {
				t.Fatalf("metal RenderImage: %v", err)
			}

			d, at := maxDiff(wgpuImg, metalImg)
			t.Logf("%s: max per-channel diff = %d at %v", scSpec.name, d, at)
			if d > scSpec.tol {
				p, wa, ma := firstDifference(wgpuImg, metalImg)
				t.Fatalf("%s pixel diff %d > %d at %v (first diff at %v: wgpu=%+v metal=%+v)",
					scSpec.name, d, scSpec.tol, at, p, wa, ma)
			}
		})
	}
}

func TestMetalMatchesWGPUMaxClipDepth32(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	metalCtx := newMetalTestContext(t)

	var sc scene.Scene
	sc.Reset(96, 96, scene.Color{R: 0.05, G: 0.05, B: 0.05, A: 1})
	for i := 0; i < scene.MaxClipMaskDepth; i++ {
		off := float32(i) * 0.75
		sc.PushRoundedClip(
			scene.Rect{X: 4 + off, Y: 4 + off, W: 88 - off*2, H: 88 - off*2},
			[4]float32{10, 10, 10, 10},
		)
	}
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 0, Y: 0, W: 96, H: 96},
		Fill:   scene.Color{R: 0.85, G: 0.3, B: 0.9, A: 1},
	})
	for i := 0; i < scene.MaxClipMaskDepth; i++ {
		sc.PopClip()
	}

	wgpuImg, err := wgpuCtx.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("wgpu RenderImage(depth=32): %v", err)
	}
	metalImg, err := metalCtx.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("metal RenderImage(depth=32): %v", err)
	}
	d, at := maxDiff(wgpuImg, metalImg)
	t.Logf("MaxClipDepth32: max per-channel diff = %d at %v", d, at)
	if d > 1 {
		t.Fatalf("depth=32 pixel diff %d > 1 at %v", d, at)
	}
}

func TestMetalRenderDeviceRejectsNewSurface(t *testing.T) {
	c := newMetalTestContext(t)
	surf, err := c.NewSurface(platform.SurfaceTarget{})
	if surf != nil || err == nil {
		t.Fatalf("NewSurface on RenderDevice-only metal context = (%v, %v), want StageSurface error", surf, err)
	}
	if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
		t.Fatalf("NewSurface error stage = (%v, %v), want StageSurface (err=%v)", st, ok, err)
	}
}

func TestMetalAtlasGrowthEvictionAndReset(t *testing.T) {
	c := newMetalTestContext(t)
	// Use large 400x400 glyphs so initial atlas grows quickly and hits maxAtlasSize (4096).
	raster := synthRaster{w: 400, h: 400}

	drawBatch := func(ctx *Context, from, to uint32) *image.RGBA {
		var sc scene.Scene
		sc.Reset(420, 420, scene.Color{R: 0, G: 0, B: 0, A: 1})
		for id := from; id <= to; id++ {
			sc.AddGlyph(scene.Glyph{
				Key:   scene.GlyphKey{Glyph: id, Size: 64},
				X:     4,
				Y:     404,
				Color: scene.Color{R: 0.9, G: 0.8, B: 0.2, A: 1},
			})
		}
		img, err := ctx.RenderImage(&sc, raster)
		if err != nil {
			t.Fatalf("RenderImage glyphs [%d..%d]: %v", from, to, err)
		}
		return img
	}

	// Draw glyph 1 and repeat to confirm zero duplicate uploads on cache hit.
	firstImg := drawBatch(c, 1, 1)
	uploadsAfterFirst := c.Stats().GlyphUploads
	if uploadsAfterFirst == 0 {
		t.Fatal("expected initial glyph upload")
	}
	_ = drawBatch(c, 1, 1)
	if got := c.Stats().GlyphUploads; got != uploadsAfterFirst {
		t.Fatalf("GlyphUploads on cached frame increased from %d to %d", uploadsAfterFirst, got)
	}

	// Grow atlas beyond initial size.
	_ = drawBatch(c, 2, 10)
	if c.Stats().AtlasGrowths == 0 {
		t.Fatalf("expected AtlasGrowths > 0, stats=%+v", c.Stats())
	}

	// Push total unique live glyphs well past 4096x4096 capacity, driving atlasCopy eviction.
	for batchStart := uint32(11); batchStart < 150; batchStart += 10 {
		_ = drawBatch(c, batchStart, batchStart+9)
	}
	st := c.Stats()
	if st.AtlasEvictions == 0 {
		t.Fatalf("expected AtlasEvictions > 0, stats=%+v", st)
	}

	// Re-drawing glyph 1 after eviction must re-rasterize and yield identical pixels.
	reImg := drawBatch(c, 1, 1)
	if d, at := maxDiff(firstImg, reImg); d != 0 {
		t.Fatalf("post-eviction redraw of glyph 1 diff = %d at %v, want 0", d, at)
	}
}

func TestMetalMatchesWGPUAtlasEviction(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	metalCtx := newMetalTestContext(t)
	raster := synthRaster{w: 400, h: 400}

	drawBatch := func(ctx *Context, from, to uint32) *image.RGBA {
		var sc scene.Scene
		sc.Reset(420, 420, scene.Color{R: 0, G: 0, B: 0, A: 1})
		for id := from; id <= to; id++ {
			sc.AddGlyph(scene.Glyph{
				Key:   scene.GlyphKey{Glyph: id, Size: 64},
				X:     4,
				Y:     404,
				Color: scene.Color{R: 0.9, G: 0.8, B: 0.2, A: 1},
			})
		}
		img, err := ctx.RenderImage(&sc, raster)
		if err != nil {
			t.Fatalf("RenderImage glyphs [%d..%d]: %v", from, to, err)
		}
		return img
	}

	for batchStart := uint32(1); batchStart < 120; batchStart += 10 {
		mImg := drawBatch(metalCtx, batchStart, batchStart+9)
		wImg := drawBatch(wgpuCtx, batchStart, batchStart+9)
		if d, at := maxDiff(wImg, mImg); d > 1 {
			t.Fatalf("batch %d..%d wgpu vs metal diff = %d at %v", batchStart, batchStart+9, d, at)
		}
	}
	if metalCtx.Stats().AtlasEvictions == 0 {
		t.Fatalf("expected AtlasEvictions > 0, stats=%+v", metalCtx.Stats())
	}
}

func TestMetalMatchesWGPUBGRATargetFormat(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	metalCtx := newMetalTestContext(t)

	var sc scene.Scene
	sc.Reset(64, 64, scene.Color{R: 0.15, G: 0.25, B: 0.55, A: 1})
	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 10, Y: 10, W: 44, H: 44},
		Fill:        scene.Color{R: 0.9, G: 0.2, B: 0.3, A: 0.85},
		BorderColor: scene.Color{R: 0.2, G: 0.95, B: 0.4, A: 1},
		BorderWidth: 3,
		Radii:       [4]float32{8, 8, 8, 8},
	})

	renderBGRA := func(c *Context) *image.RGBA {
		img, err := c.renderImage(&sc, nil, webgpu.TextureFormatBGRA8Unorm)
		if err != nil {
			t.Fatalf("c.renderImage(BGRA8Unorm): %v", err)
		}
		return img
	}

	wImg := renderBGRA(wgpuCtx)
	mImg := renderBGRA(metalCtx)
	d, at := maxDiff(wImg, mImg)
	t.Logf("BGRA8Unorm: max per-channel diff = %d at %v", d, at)
	if d > 1 {
		t.Fatalf("BGRA8Unorm pixel diff %d > 1 at %v", d, at)
	}
}

func TestMetalBatchMatchesUnbatched2x2(t *testing.T) {
	c := newMetalTestContext(t)
	fonts := newFonts(t)
	r := fonts.NewGlyphRasterizer()

	var sc scene.Scene
	sc.Reset(160, 120, scene.Color{R: 0.1, G: 0.12, B: 0.16, A: 1})
	sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 144, H: 104}, [4]float32{8, 8, 8, 8})
	for i := 0; i < 6; i++ {
		f := float32(i)
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: 14 + f*18, Y: 16 + f*6, W: 30, H: 24},
			Fill:   scene.Color{R: 0.2 + f*0.1, G: 0.6, B: 0.9 - f*0.1, A: 0.8},
			Radii:  [4]float32{4, 4, 4, 4},
		})
	}
	sc.PopClip()

	assert2x2ZeroPixelDiff(t, c, &sc, r)
}

func TestMetalMultipleOffscreenCommitsSameContext(t *testing.T) {
	c := newMetalTestContext(t)
	var sc scene.Scene
	for frame := 0; frame < 10; frame++ {
		sc.Reset(64, 64, scene.Color{R: float32(frame) / 10, G: 0.2, B: 0.4, A: 1})
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: float32(frame * 3), Y: 8, W: 20, H: 20},
			Fill:   scene.Color{R: 1, G: 1, B: 1, A: 0.9},
			Radii:  [4]float32{5, 5, 5, 5},
		})
		img, err := c.RenderImage(&sc, nil)
		if err != nil {
			t.Fatalf("frame %d RenderImage: %v", frame, err)
		}
		if got := img.RGBAAt(0, 0); got.A != 255 {
			t.Fatalf("frame %d background alpha = %d, want 255", frame, got.A)
		}
	}
	if err := c.DeviceError(); err != nil {
		t.Fatalf("unexpected DeviceError: %v", err)
	}
}

func TestMetalRejectsInferredPipelineLayout(t *testing.T) {
	c := newMetalTestContext(t)
	sm := c.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "explicit_only", Code: shaderSource})
	if sm == 0 {
		t.Fatalf("CreateShaderModule failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseShaderModule(sm)

	quadPipe := c.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label: "inferred_quad", Module: sm, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: quadStride, Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
		Attributes: []webgpu.VertexAttribute{
			{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
			{Offset: 48, ShaderLocation: 3}, {Offset: 64, ShaderLocation: 4}, {Offset: 80, ShaderLocation: 5},
		},
	})
	if quadPipe != 0 {
		c.draw.ReleaseRenderPipeline(quadPipe)
		t.Fatal("CreateRenderPipeline with Layout==0 succeeded, want explicit layout rejection")
	}
	if err := c.DeviceError(); err == nil {
		t.Fatal("expected DeviceError after CreateRenderPipeline with Layout==0")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
	}
}

func TestMetalSceneContentErrorAfterUploadKeepsContextHealthy(t *testing.T) {
	c := newMetalTestContext(t)
	validTile := makeCheckerRGBA(8, 8, color.RGBA{240, 60, 40, 255}, color.RGBA{30, 120, 240, 255})

	var bad scene.Scene
	bad.Reset(32, 32, scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1})
	bad.AddImage(scene.Image{
		Bounds:  scene.Rect{X: 0, Y: 0, W: 8, H: 8},
		Src:     validTile,
		Key:     7001,
		Version: 1,
		Opacity: 1,
	})
	// Second image triggers ErrSceneContent after the first image already queued a texture upload,
	// forcing Context.prepare to flush writes via Submit(0).
	bad.AddImage(scene.Image{
		Bounds:  scene.Rect{X: 10, Y: 0, W: 8, H: 8},
		Src:     nil,
		Key:     7002,
		Version: 1,
		Opacity: 1,
	})

	if _, err := c.RenderImage(&bad, nil); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("RenderImage(bad) err = %v, want ErrSceneContent", err)
	}
	if err := c.DeviceError(); err != nil {
		t.Fatalf("Context faulted after ErrSceneContent write flush: %v", err)
	}
	if st := c.Stats(); st.WriteFlushes == 0 || st.ImageUploads == 0 {
		t.Fatalf("expected ImageUploads > 0 and WriteFlushes > 0, got %+v", st)
	}

	var good scene.Scene
	good.Reset(16, 16, scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1})
	good.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 2, Y: 2, W: 12, H: 12},
		Fill:   scene.Color{R: 1, G: 0.5, B: 0.25, A: 1},
	})
	img, err := c.RenderImage(&good, nil)
	if err != nil {
		t.Fatalf("subsequent healthy RenderImage failed: %v", err)
	}
	if got := img.RGBAAt(8, 8); got.R < 250 || got.G < 120 || got.A != 255 {
		t.Fatalf("subsequent healthy pixel = %+v, want ~(255,128,64,255)", got)
	}
	if err := c.DeviceError(); err != nil {
		t.Fatalf("unexpected DeviceError after healthy recovery frame: %v", err)
	}
}

func TestMetalAtlasCopyAllowsUnrelatedUnusedSlot01AndChecksMinSize(t *testing.T) {
	c := newMetalTestContext(t)
	sm := c.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "atlas_unused_slot", Code: shaderSource})
	if sm == 0 {
		t.Fatalf("CreateShaderModule failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseShaderModule(sm)

	// vs_glyph/fs_atlas only uses @group(0) @binding(0) and @group(1) @binding(0).
	// Placing an unrelated sampler at unused @group(0) @binding(1) must be accepted
	// and never bound to a conflicting Metal texture slot.
	bgl0 := c.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "g0_with_unused_sampler",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	defer c.draw.ReleaseBindGroupLayout(bgl0)
	bgl1 := c.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "g1_atlas_tex",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer c.draw.ReleaseBindGroupLayout(bgl1)
	pl := c.draw.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		Label:                "pl_atlas_unused_slot",
		BindGroupLayoutCount: 2,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl0, bgl1},
	})
	defer c.draw.ReleasePipelineLayout(pl)

	pipe := c.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label: "atlas_copy_unused_01", Layout: pl, Module: sm,
		VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
		ArrayStride: glyphStride, Format: webgpu.TextureFormatR8Unorm,
		SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
		Attributes: []webgpu.VertexAttribute{
			{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
		},
	})
	if pipe == 0 {
		t.Fatalf("CreateRenderPipeline(fs_atlas with unused sampler at (0,1)) failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseRenderPipeline(pipe)

	srcTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	defer c.draw.ReleaseTexture(srcTex)
	srcView := c.draw.CreateTextureView(srcTex)
	defer c.draw.ReleaseTextureView(srcView)

	var srcPixels [64]byte
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			srcPixels[(1+y)*8+(2+x)] = uint8(40 + y*31 + x*17)
		}
	}
	c.draw.WriteTexture(webgpu.TextureCopy{Texture: srcTex}, srcPixels[:],
		webgpu.TextureDataLayout{BytesPerRow: 8, RowsPerImage: 8},
		webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1})

	dstTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	defer c.draw.ReleaseTexture(dstTex)
	dstView := c.draw.CreateTextureView(dstTex)
	defer c.draw.ReleaseTextureView(dstView)

	vpBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination,
		Size:  16,
	})
	defer c.draw.ReleaseBuffer(vpBuf)
	vpData := [4]float32{8, 8, 0, 0}
	c.draw.WriteBuffer(vpBuf, 0, bytesOf(vpData[:]))

	samp := c.draw.CreateSampler(webgpu.SamplerDescriptor{})
	defer c.draw.ReleaseSampler(samp)

	bg0 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: 16},
			{Binding: 1, Sampler: samp},
		},
	})
	defer c.draw.ReleaseBindGroup(bg0)
	bg1 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl1, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: srcView}},
	})
	defer c.draw.ReleaseBindGroup(bg1)

	instBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination,
		Size:  glyphStride,
	})
	defer c.draw.ReleaseBuffer(instBuf)
	inst := [1]glyphInstance{{
		rect:  [4]float32{3, 2, 4, 4},
		uv:    [4]float32{2, 1, -1, 0},
		color: [4]float32{1, 1, 1, 1},
	}}
	c.draw.WriteBuffer(instBuf, 0, bytesOf(inst[:]))

	readBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  8 * 256,
	})
	defer c.draw.ReleaseBuffer(readBuf)

	enc := c.draw.CreateCommandEncoder()
	rp := c.draw.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: dstView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
		},
	})
	c.draw.SetPipeline(rp, pipe)
	c.draw.SetBindGroup(rp, 0, bg0)
	c.draw.SetBindGroup(rp, 1, bg1)
	c.draw.SetVertexBuffer(rp, 0, instBuf, 0, glyphStride)
	c.draw.Draw(rp, 6, 1, 0, 0)
	c.draw.EndRenderPass(rp)
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: dstTex},
		webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 8}},
		webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
	)
	cb := c.draw.Finish(enc)
	c.draw.ReleaseCommandEncoder(enc)
	c.draw.Submit(cb)
	c.draw.ReleaseCommandBuffer(cb)

	c.draw.MapRead(readBuf, 0, 8*256, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("MapRead R8 atlas copy failed: %v", err)
		}
		for y := 0; y < 8; y++ {
			for x := 0; x < 8; x++ {
				got := data[y*256+x]
				var want uint8
				if x >= 3 && x < 7 && y >= 2 && y < 6 {
					want = srcPixels[(1+y-2)*8+(2+x-3)]
				}
				if got != want {
					t.Fatalf("dst(%d,%d) = %d, want %d", x, y, got, want)
				}
			}
		}
	})
	if err := c.DeviceError(); err != nil {
		t.Fatalf("unexpected DeviceError after atlas copy with unused (0,1) sampler: %v", err)
	}

	// Binding a viewport uniform smaller than 16 bytes (Size: 8) must be rejected at Draw.
	shortBG0 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: 8},
			{Binding: 1, Sampler: samp},
		},
	})
	if shortBG0 == 0 {
		t.Fatalf("CreateBindGroup(size=8) failed unexpectedly: %v", c.DeviceError())
	}
	defer c.draw.ReleaseBindGroup(shortBG0)

	enc2 := c.draw.CreateCommandEncoder()
	rp2 := c.draw.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: dstView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
		},
	})
	c.draw.SetPipeline(rp2, pipe)
	c.draw.SetBindGroup(rp2, 0, shortBG0)
	c.draw.SetBindGroup(rp2, 1, bg1)
	c.draw.SetVertexBuffer(rp2, 0, instBuf, 0, glyphStride)
	c.draw.Draw(rp2, 6, 1, 0, 0)
	c.draw.EndRenderPass(rp2)
	c.draw.ReleaseCommandEncoder(enc2)
	if err := c.DeviceError(); err == nil {
		t.Fatal("expected DeviceError when viewport uniform binding size (8) < required 16")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("short uniform stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
	}
}
