//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"errors"
	"image"
	"image/color"
	"math"
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func newVulkanTestContext(tb testing.TB) *Context {
	tb.Helper()
	dev, err := vulkannative.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			tb.Fatalf("AMBI_REQUIRE_VULKAN=1, but vulkannative.Open failed: %v", err)
		}
		tb.Skipf("Vulkan unavailable: %v", err)
	}
	if err != nil {
		tb.Fatalf("vulkannative.Open failed: %v", err)
	}
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("newContext(vulkan) failed: %v", err)
	}
	tb.Cleanup(func() {
		if err := c.DeviceError(); err != nil {
			tb.Errorf("vulkan device error: %v", err)
		}
		c.Close()
		if os.Getenv("AMBI_VK_VALIDATION") == "1" {
			enabled, syncValEnabled, errs, warns, detail := dev.ValidationSummary()
			if !enabled || !syncValEnabled || errs != 0 || warns != 0 {
				tb.Errorf("vulkan validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s",
					enabled, syncValEnabled, errs, warns, detail)
			}
		}
	})
	return c
}

func openVulkanTestContext(tb testing.TB) *Context {
	tb.Helper()
	dev, err := vulkannative.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			tb.Fatalf("AMBI_REQUIRE_VULKAN=1, but vulkannative.Open failed: %v", err)
		}
		tb.Skipf("Vulkan unavailable: %v", err)
	}
	if err != nil {
		tb.Fatalf("vulkannative.Open failed: %v", err)
	}
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("newContext(vulkan) failed: %v", err)
	}
	tb.Cleanup(func() {
		c.Close()
		if os.Getenv("AMBI_VK_VALIDATION") == "1" {
			enabled, syncValEnabled, errs, warns, detail := dev.ValidationSummary()
			if !enabled || !syncValEnabled || errs != 0 || warns != 0 {
				tb.Errorf("vulkan validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s",
					enabled, syncValEnabled, errs, warns, detail)
			}
		}
	})
	return c
}

type vkSynthRaster struct {
	w, h int
}

func (r vkSynthRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	img := image.NewAlpha(image.Rect(0, 0, r.w, r.h))
	id := k.Glyph
	for y := range r.h {
		for x := range r.w {
			v := uint8(64 + ((x*7 + y*13 + int(id)*37 + int(k.SubX)*19) % 191))
			img.SetAlpha(x, y, color.Alpha{A: v})
		}
	}
	return img, 0, r.h, true
}

func makeVKCheckerRGBA(w, h int, a, b color.RGBA) *image.RGBA {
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

func buildVulkanComparisonScenes(t *testing.T) []struct {
	name   string
	tol    int
	build  func(t *testing.T) *scene.Scene
	raster scene.GlyphRasterizer
} {
	t.Helper()
	fonts := newFonts(t)
	fontRaster := fonts.NewGlyphRasterizer()
	linearTile := makeVKCheckerRGBA(32, 32, color.RGBA{220, 40, 40, 220}, color.RGBA{20, 180, 220, 255})
	nearestTile := makeVKCheckerRGBA(8, 8, color.RGBA{30, 240, 90, 255}, color.RGBA{240, 230, 40, 255})

	return []struct {
		name   string
		tol    int
		build  func(t *testing.T) *scene.Scene
		raster scene.GlyphRasterizer
	}{
		{
			name: "QuadsBorderCircleClipAndScissor",
			tol:  1,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 8, Y: 8, W: 70, H: 46},
					Fill:        scene.Color{R: 0.9, G: 0.25, B: 0.2, A: 0.85},
					BorderColor: scene.Color{R: 0.98, G: 0.92, B: 0.3, A: 1},
					BorderWidth: 3,
					Radii:       [4]float32{12, 4, 16, 8},
				})
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 90, Y: 10, W: 38, H: 38},
					Fill:        scene.Color{R: 0.2, G: 0.75, B: 0.95, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 0.9},
					BorderWidth: 2,
					Radii:       [4]float32{19, 19, 19, 19},
				})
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
			build: func(_ *testing.T) *scene.Scene {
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
			build: func(_ *testing.T) *scene.Scene {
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
				for y := range 24 {
					for x := range 24 {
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
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.05, G: 0.06, B: 0.09, A: 1})
				for d := range 8 {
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
				for range 8 {
					sc.PopClip()
				}
				return &sc
			},
		},
		{
			name: "OddSize13x17Readback",
			tol:  1,
			build: func(_ *testing.T) *scene.Scene {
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

func TestVulkanMatchesWGPUOffscreenPixels(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	vkCtx := newVulkanTestContext(t)

	for _, scSpec := range buildVulkanComparisonScenes(t) {
		t.Run(scSpec.name, func(t *testing.T) {
			sc := scSpec.build(t)
			wgpuImg, err := wgpuCtx.RenderImage(sc, scSpec.raster)
			if err != nil {
				t.Fatalf("wgpu RenderImage: %v", err)
			}
			vkImg, err := vkCtx.RenderImage(sc, scSpec.raster)
			if err != nil {
				t.Fatalf("vulkan RenderImage: %v", err)
			}
			d, at := maxDiff(wgpuImg, vkImg)
			t.Logf("%s: max per-channel diff = %d at %v", scSpec.name, d, at)
			if d > scSpec.tol {
				p, wa, va := firstDifference(wgpuImg, vkImg)
				t.Fatalf("%s pixel diff %d > %d at %v (first diff at %v: wgpu=%+v vulkan=%+v)",
					scSpec.name, d, scSpec.tol, at, p, wa, va)
			}
		})
	}
}

func TestVulkanMatchesWGPUMaxClipDepth32(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	vkCtx := newVulkanTestContext(t)

	var sc scene.Scene
	sc.Reset(96, 96, scene.Color{R: 0.05, G: 0.05, B: 0.05, A: 1})
	for i := range scene.MaxClipMaskDepth {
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
	for range scene.MaxClipMaskDepth {
		sc.PopClip()
	}

	wgpuImg, err := wgpuCtx.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("wgpu RenderImage(depth=32): %v", err)
	}
	vkImg, err := vkCtx.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("vulkan RenderImage(depth=32): %v", err)
	}
	d, at := maxDiff(wgpuImg, vkImg)
	t.Logf("MaxClipDepth32: max per-channel diff = %d at %v", d, at)
	if d > 1 {
		t.Fatalf("depth=32 pixel diff %d > 1 at %v", d, at)
	}
}

func TestVulkanMatchesWGPUBGRATargetFormat(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	vkCtx := newVulkanTestContext(t)

	var sc scene.Scene
	sc.Reset(64, 64, scene.Color{R: 0.15, G: 0.25, B: 0.55, A: 1})
	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 10, Y: 10, W: 44, H: 44},
		Fill:        scene.Color{R: 0.9, G: 0.2, B: 0.3, A: 0.85},
		BorderColor: scene.Color{R: 0.2, G: 0.95, B: 0.4, A: 1},
		BorderWidth: 3,
		Radii:       [4]float32{8, 8, 8, 8},
	})
	wImg, err := wgpuCtx.renderImage(&sc, nil, webgpu.TextureFormatBGRA8Unorm)
	if err != nil {
		t.Fatalf("wgpu renderImage(BGRA8Unorm): %v", err)
	}
	vImg, err := vkCtx.renderImage(&sc, nil, webgpu.TextureFormatBGRA8Unorm)
	if err != nil {
		t.Fatalf("vulkan renderImage(BGRA8Unorm): %v", err)
	}
	d, at := maxDiff(wImg, vImg)
	t.Logf("BGRA8Unorm: max per-channel diff = %d at %v", d, at)
	if d > 1 {
		t.Fatalf("BGRA8Unorm pixel diff %d > 1 at %v", d, at)
	}
}

func TestVulkanBatchMatchesUnbatched2x2(t *testing.T) {
	c := newVulkanTestContext(t)
	fonts := newFonts(t)
	r := fonts.NewGlyphRasterizer()

	var sc scene.Scene
	sc.Reset(160, 120, scene.Color{R: 0.1, G: 0.12, B: 0.16, A: 1})
	sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 144, H: 104}, [4]float32{8, 8, 8, 8})
	for i := range 6 {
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

func TestVulkanAtlasGrowthEvictionAndMatchesWGPU(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	vkCtx := newVulkanTestContext(t)
	raster := vkSynthRaster{w: 400, h: 400}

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

	first := drawBatch(vkCtx, 1, 1)
	uploads := vkCtx.Stats().GlyphUploads
	_ = drawBatch(vkCtx, 1, 1)
	if vkCtx.Stats().GlyphUploads != uploads {
		t.Fatalf("cached glyph frame re-uploaded: %d -> %d", uploads, vkCtx.Stats().GlyphUploads)
	}
	for batchStart := uint32(2); batchStart < 120; batchStart += 10 {
		vImg := drawBatch(vkCtx, batchStart, batchStart+9)
		wImg := drawBatch(wgpuCtx, batchStart, batchStart+9)
		if d, at := maxDiff(wImg, vImg); d > 1 {
			t.Fatalf("atlas batch %d..%d wgpu vs vulkan diff = %d at %v", batchStart, batchStart+9, d, at)
		}
	}
	st := vkCtx.Stats()
	if st.AtlasGrowths == 0 || st.AtlasEvictions == 0 {
		t.Fatalf("expected AtlasGrowths and AtlasEvictions > 0, got %+v", st)
	}
	reImg := drawBatch(vkCtx, 1, 1)
	if d, at := maxDiff(first, reImg); d != 0 {
		t.Fatalf("post-eviction redraw of glyph 1 diff = %d at %v, want 0", d, at)
	}
}

func TestVulkanAtlasIconPhaseAtLimit(t *testing.T) {
	c := newVulkanTestContext(t)
	c.atlas.initial, c.atlas.max = 32, 32
	fs := newFonts(t)
	for sub := range uint8(scene.SubpixelPhases) {
		var sc scene.Scene
		sc.Reset(32, 32, black)
		// The icon mask grows from 31 to 32 pixels at the first fractional phase.
		k := text.IconGlyphKey(text.IconSearch, 30, false)
		sc.AddGlyph(scene.Glyph{Key: k, X: float32(sub) / scene.SubpixelPhases, Color: white})
		k.SubX = sub
		img, err := c.RenderImage(&sc, fs)
		if err != nil {
			t.Fatalf("phase %d RenderImage: %v", sub, err)
		}
		m, _, _, ok := fs.RasterizeGlyph(k)
		if !ok {
			t.Fatalf("phase %d: missing icon mask", sub)
		}
		for y := range sc.Height {
			for x := range sc.Width {
				if img.RGBAAt(x, y) != gray(m.AlphaAt(x, y).A) {
					t.Fatalf("phase %d: pixel (%d,%d) differs from the mask", sub, x, y)
				}
			}
		}
	}
}

func TestVulkanMultipleOffscreenCommitsSameContext(t *testing.T) {
	c := newVulkanTestContext(t)
	var sc scene.Scene
	for frame := range 10 {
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
}

func TestVulkanSceneContentErrorRecovery(t *testing.T) {
	c := newVulkanTestContext(t)
	validTile := makeVKCheckerRGBA(8, 8, color.RGBA{240, 60, 40, 255}, color.RGBA{30, 120, 240, 255})

	var bad scene.Scene
	bad.Reset(32, 32, scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1})
	bad.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 8, H: 8}, Src: validTile, Key: 7001, Version: 1, Opacity: 1})
	bad.AddImage(scene.Image{Bounds: scene.Rect{X: 10, Y: 0, W: 8, H: 8}, Src: nil, Key: 7002, Version: 1, Opacity: 1})

	if _, err := c.RenderImage(&bad, nil); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("RenderImage(bad) err = %v, want ErrSceneContent", err)
	}
	if err := c.DeviceError(); err != nil {
		t.Fatalf("Context faulted after ErrSceneContent flush: %v", err)
	}

	var good scene.Scene
	good.Reset(16, 16, scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1})
	good.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 12, H: 12}, Fill: scene.Color{R: 1, G: 0.5, B: 0.25, A: 1}})
	img, err := c.RenderImage(&good, nil)
	if err != nil {
		t.Fatalf("recovery RenderImage failed: %v", err)
	}
	if got := img.RGBAAt(8, 8); got.R < 250 || got.G < 120 || got.A != 255 {
		t.Fatalf("recovery pixel = %+v, want ~(255,128,64,255)", got)
	}
}

func TestVulkanRejectsInferredLayoutAndChecksMinSize(t *testing.T) {
	t.Run("inferred_layout_rejected", func(t *testing.T) {
		c := openVulkanTestContext(t)
		sm := c.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "explicit_only", Code: shaderSource})
		defer c.draw.ReleaseShaderModule(sm)
		pipe := c.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Label: "inferred_quad", Module: sm, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
			ArrayStride: quadStride, Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
			Attributes: []webgpu.VertexAttribute{
				{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
				{Offset: 48, ShaderLocation: 3}, {Offset: 64, ShaderLocation: 4}, {Offset: 80, ShaderLocation: 5},
			},
		})
		if pipe != 0 {
			c.draw.ReleaseRenderPipeline(pipe)
			t.Fatal("accepted Layout==0")
		}
		if err := c.DeviceError(); err == nil {
			t.Fatal("expected DeviceError for Layout==0")
		}
	})

	t.Run("atlas_copy_min_size_check", func(t *testing.T) {
		c := openVulkanTestContext(t)
		sm := c.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "atlas_min_size", Code: shaderSource})
		defer c.draw.ReleaseShaderModule(sm)
		bgl0 := c.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
			},
		})
		defer c.draw.ReleaseBindGroupLayout(bgl0)
		bgl1 := c.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
			},
		})
		defer c.draw.ReleaseBindGroupLayout(bgl1)
		pl := c.draw.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2,
			BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl0, bgl1},
		})
		defer c.draw.ReleasePipelineLayout(pl)
		pipe := c.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
			ArrayStride: glyphStride, Format: webgpu.TextureFormatR8Unorm,
			SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
			Attributes: []webgpu.VertexAttribute{
				{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
			},
		})
		if pipe == 0 {
			t.Fatalf("create fs_atlas pipeline with unused (0,1) sampler failed: %v", c.DeviceError())
		}
		defer c.draw.ReleaseRenderPipeline(pipe)

		dstTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatR8Unorm,
		})
		defer c.draw.ReleaseTexture(dstTex)
		dstView := c.draw.CreateTextureView(dstTex)
		defer c.draw.ReleaseTextureView(dstView)
		srcTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
			Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatR8Unorm,
		})
		defer c.draw.ReleaseTexture(srcTex)
		srcView := c.draw.CreateTextureView(srcTex)
		defer c.draw.ReleaseTextureView(srcView)
		vpBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer c.draw.ReleaseBuffer(vpBuf)
		samp := c.draw.CreateSampler(webgpu.SamplerDescriptor{})
		defer c.draw.ReleaseSampler(samp)
		shortBG0 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl0, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: vpBuf, Offset: 0, Size: 8},
				{Binding: 1, Sampler: samp},
			},
		})
		defer c.draw.ReleaseBindGroup(shortBG0)
		bg1 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl1, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: srcView}},
		})
		defer c.draw.ReleaseBindGroup(bg1)
		instBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: glyphStride})
		defer c.draw.ReleaseBuffer(instBuf)

		enc := c.draw.CreateCommandEncoder()
		rp := c.draw.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: dstView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		c.draw.SetPipeline(rp, pipe)
		c.draw.SetBindGroup(rp, 0, shortBG0)
		c.draw.SetBindGroup(rp, 1, bg1)
		c.draw.SetVertexBuffer(rp, 0, instBuf, 0, glyphStride)
		c.draw.Draw(rp, 6, 1, 0, 0)
		c.draw.EndRenderPass(rp)
		c.draw.ReleaseCommandEncoder(enc)
		if err := c.DeviceError(); err == nil {
			t.Fatal("expected DeviceError when viewport uniform size (8) < 16")
		}
	})
}
