//go:build !wasm && !android && !ios

package gpu

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

func renderRGBA16FloatTestScene(t *testing.T, c *Context, sc *scene.Scene, raster scene.GlyphRasterizer) []byte {
	t.Helper()
	width, height := sc.Width, sc.Height
	if err := c.prepare(sc, raster, width, height, webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
		t.Fatalf("prepare RGBA16Float: %v", err)
	}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "RGBA16Float test target",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA16Float,
	})
	if tex == 0 {
		t.Fatalf("create RGBA16Float target: %v", c.DeviceError())
	}
	defer c.draw.ReleaseTexture(tex)
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("create RGBA16Float target view: %v", c.DeviceError())
	}
	defer c.draw.ReleaseTextureView(view)
	stride := readbackStrideFor(width, 8)
	bufferSize := uint64(stride * height)
	buffer := c.draw.CreateBuffer(webgpu.BufferDescriptor{Label: "RGBA16Float test readback", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: bufferSize})
	if buffer == 0 {
		t.Fatalf("create RGBA16Float readback buffer: %v", c.DeviceError())
	}
	defer c.draw.ReleaseBuffer(buffer)
	encoder := c.draw.CreateCommandEncoder()
	if encoder == 0 {
		t.Fatalf("create RGBA16Float encoder: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(encoder)
	if err := c.encode(encoder, view, webgpu.TextureFormatRGBA16Float, width, height, sc); err != nil {
		t.Fatalf("encode RGBA16Float: %v", err)
	}
	c.draw.CopyTextureToBuffer(encoder,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(height)}, Buffer: buffer},
		webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1})
	if err := c.submit(encoder); err != nil {
		t.Fatalf("submit RGBA16Float: %v", err)
	}
	var result []byte
	var mapErr error
	c.draw.MapRead(buffer, 0, bufferSize, func(data []byte, err error) {
		if err != nil {
			mapErr = err
			return
		}
		result = slices.Clone(data)
	})
	if mapErr != nil {
		t.Fatalf("map RGBA16Float readback: %v", mapErr)
	}
	if result == nil {
		t.Fatal("RGBA16Float synchronous readback unavailable")
	}
	return result
}

func TestRGBA16FloatOffscreenHDRReadback(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(2, 1, scene.Color{R: -0.5, G: 2, B: 0.25, A: 1})
	data := renderRGBA16FloatTestScene(t, c, &sc, nil)
	want := []uint16{0xb2d9, 0x44f4, 0x2a83, 0x3c00}
	for channel, expected := range want {
		if got := binary.LittleEndian.Uint16(data[channel*2:]); got != expected {
			t.Errorf("channel %d raw half=%#04x, want %#04x", channel, got, expected)
		}
	}
}

func TestRGBA16FloatNestedLayerComposition(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(8, 8, scene.Color{})
	bounds := scene.Rect{W: 8, H: 8}
	sc.PushLayer(scene.Layer{Bounds: bounds, Opacity: 0.5, Scale: 1})
	sc.PushLayer(scene.Layer{Bounds: bounds, Opacity: 1, Scale: 1})
	sc.AddQuad(scene.Quad{Bounds: bounds, Fill: white})
	sc.PopLayer()
	sc.PopLayer()
	data := renderRGBA16FloatTestScene(t, c, &sc, nil)
	for channel := range 4 {
		if got := binary.LittleEndian.Uint16(data[channel*2:]); got != 0x3800 {
			t.Errorf("channel %d raw half=%#04x, want 0x3800", channel, got)
		}
	}
	if got := c.Stats().LayerPasses; got != 2 {
		t.Fatalf("LayerPasses=%d, want 2", got)
	}
	for _, page := range c.pages {
		if page.tex.format != webgpu.TextureFormatRGBA16Float {
			t.Fatalf("layer page format=%d", page.tex.format)
		}
	}
}

// maxDiff returns the largest channel difference between a and b and where
// it is.
func maxDiff(a, b *image.RGBA) (d int, at image.Point) {
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x++ {
			p, q := a.RGBAAt(x, y), b.RGBAAt(x, y)
			for _, v := range [4]int{int(p.R) - int(q.R), int(p.G) - int(q.G), int(p.B) - int(q.B), int(p.A) - int(q.A)} {
				if v < 0 {
					v = -v
				}
				if v > d {
					d, at = v, image.Pt(x, y)
				}
			}
		}
	}
	return d, at
}

// TestLayerMatchesDirectDrawing checks that an opaque untransformed layer
// composites texel for texel: every primitive kind, a rounded clip inside
// the layer and a rounded clip around it look as if drawn directly.
func TestLayerMatchesDirectDrawing(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	f.solid(1, 6, 8, 255)
	f.solid(2, 5, 5, 140)
	pattern := patternImage(9, 7)
	mask := coverageMask(10, 6)
	bounds := scene.Rect{X: 3.5, Y: 2.25, W: 70, H: 58}
	build := func(layered bool) *scene.Scene {
		var sc scene.Scene
		sc.Reset(80, 64, scene.Color{R: 0.2, G: 0.3, B: 0.4, A: 1})
		sc.PushRoundedClip(scene.Rect{X: 1, Y: 1, W: 78, H: 62}, scene.UniformRadii(12))
		if layered {
			sc.PushLayer(plainLayer(bounds, 1))
		} else {
			sc.PushClip(bounds)
		}
		sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 8, Y: 8, W: 24, H: 16}, Radii: scene.UniformRadii(4), Blur: 6, Color: scene.Color{A: 0.6}})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 8, W: 24, H: 16}, Fill: white, BorderColor: blue, BorderWidth: 1.5, Radii: scene.UniformRadii(4)})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 36.3, Y: 6.7, W: 20.4, H: 10.2}, Fill: scene.Color{R: 1, G: 0.5, A: 0.5}, Radii: scene.UniformRadii(3)})
		sc.AddImage(scene.Image{Bounds: scene.Rect{X: 40, Y: 24, W: 18, H: 14}, Src: pattern, Key: 7, Opacity: 1, Radii: scene.UniformRadii(2)})
		sc.AddGlyph(scene.Glyph{Key: key(1), X: 10.4, Y: 40.6, Color: red})
		sc.AddGlyph(scene.Glyph{Key: key(2), X: 20, Y: 40, Color: scene.Color{G: 1, A: 0.7}})
		sc.AddMask(scene.Mask{X: 60, Y: 44, Src: mask, Key: 3, Color: green})
		sc.PushRoundedClip(scene.Rect{X: 4, Y: 44, W: 40, H: 14}, scene.UniformRadii(6))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 40, W: 80, H: 24}, Fill: scene.Color{R: 0.9, G: 0.9, A: 1}})
		sc.PopClip()
		if layered {
			sc.PopLayer()
		} else {
			sc.PopClip()
		}
		sc.PopClip()
		return &sc
	}
	direct := render(t, c, build(false), f)
	before := c.Stats()
	layered := render(t, c, build(true), f)
	st := c.Stats()
	if d := st.Layers - before.Layers; d != 1 {
		t.Errorf("layers composited = %d, want 1", d)
	}
	if d := st.LayerPasses - before.LayerPasses; d != 1 {
		t.Errorf("layer passes = %d, want 1", d)
	}
	if d, at := maxDiff(direct, layered); d > 1 {
		t.Errorf("layered differs from direct by %d at %v: %v vs %v", d, at, layered.RGBAAt(at.X, at.Y), direct.RGBAAt(at.X, at.Y))
	}
}

// TestLayerGroupOpacity checks that a layer fades its content as a group:
// overlapping primitives do not show through each other.
func TestLayerGroupOpacity(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(48, 48, white)
	sc.PushLayer(plainLayer(scene.Rect{W: 48, H: 48}, 0.5))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 20, H: 20}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 14, Y: 14, W: 20, H: 20}, Fill: green})
	sc.PopLayer()
	img := render(t, c, &sc, nil)
	expect(t, img, 1, map[[2]int]color.RGBA{
		{8, 8}:   {255, 128, 128, 255}, // red alone
		{18, 18}: {128, 255, 128, 255}, // overlap: only green, at half opacity
		{30, 30}: {128, 255, 128, 255},
		{40, 40}: rgba(white),
	})
}

func TestNestedLayers(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(48, 48, black)
	sc.PushLayer(plainLayer(scene.Rect{W: 48, H: 48}, 0.5))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 16, H: 48}, Fill: white})
	sc.PushLayer(plainLayer(scene.Rect{X: 16, W: 32, H: 48}, 0.5))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 0, W: 32, H: 48}, Fill: white})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 0, W: 28, H: 48}, Fill: white})
	sc.PopLayer()
	sc.PopLayer()
	before := c.Stats()
	img := render(t, c, &sc, nil)
	expect(t, img, 1, map[[2]int]color.RGBA{{8, 8}: gray(128), {30, 30}: gray(64)})
	st := c.Stats()
	if d := st.LayerPasses - before.LayerPasses; d != 2 {
		t.Errorf("layer passes = %d, want 2 (one page per depth)", d)
	}
	if d := st.Layers - before.Layers; d != 2 {
		t.Errorf("layers composited = %d, want 2", d)
	}
}

// TestRotatedLayer turns a red-left, green-right bar a quarter turn
// clockwise about its center, so red ends up on top.
func TestRotatedLayer(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.SetTransform(scene.Transform{Scale: 1, X: 4, Y: 4})
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 16, Y: 21, W: 20, H: 10}, Opacity: 1, Scale: 1,
		Rotation: math.Pi / 2, Origin: scene.Point{X: 26, Y: 26}})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 21, W: 10, H: 10}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 26, Y: 21, W: 10, H: 10}, Fill: green})
	sc.PopLayer()
	img := render(t, c, &sc, nil)
	// The bar spans x 20..40, y 25..35 before the turn about (30, 30).
	expect(t, img, 1, map[[2]int]color.RGBA{
		{30, 22}: rgba(red), {27, 26}: rgba(red), {30, 38}: rgba(green), {32, 33}: rgba(green),
		{22, 30}: rgba(black), {38, 30}: rgba(black), {30, 18}: rgba(black), {30, 42}: rgba(black),
	})
}

func TestScaledLayer(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(48, 48, black)
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 10, Y: 10, W: 10, H: 10}, Opacity: 1, Scale: 2, Origin: scene.Point{X: 10, Y: 10}})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 10, H: 10}, Fill: white})
	sc.PopLayer()
	img := render(t, c, &sc, nil)
	// The square covers 10..30. Its edges are filtered like any magnified
	// texture: each edge texel spreads over the two pixels on either side.
	expect(t, img, 1, map[[2]int]color.RGBA{
		{11, 11}: rgba(white), {20, 20}: rgba(white), {28, 12}: rgba(white),
		{8, 15}: rgba(black), {31, 15}: rgba(black), {15, 31}: rgba(black),
		{9, 15}: gray(64), {10, 15}: gray(191), {29, 15}: gray(191), {30, 15}: gray(64),
	})
}

// TestLayerUnderClip checks that the clip around a layer, rounded corners
// included, applies to the composited layer, transformed or not.
func TestLayerUnderClip(t *testing.T) {
	c := newTestContext(t)
	for _, rot := range []float32{0, 0.3} {
		var sc scene.Scene
		sc.Reset(48, 48, black)
		sc.PushRoundedClip(scene.Rect{X: 4, Y: 4, W: 40, H: 40}, scene.UniformRadii(16))
		sc.PushLayer(scene.Layer{Bounds: scene.Rect{W: 48, H: 48}, Opacity: 1, Scale: 1, Rotation: rot, Origin: scene.Point{X: 24, Y: 24}})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: -20, Y: -20, W: 88, H: 88}, Fill: white})
		sc.PopLayer()
		sc.PopClip()
		img := render(t, c, &sc, nil)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{24, 24}: rgba(white), {24, 5}: rgba(white), {5, 24}: rgba(white),
			{5, 5}: rgba(black), {42, 42}: rgba(black), {2, 24}: rgba(black), {45, 24}: rgba(black),
		})
	}
}

// TestManyLayersShareAPage draws twelve layers of one depth: they are
// packed into one page drawn in one pass.
func TestManyLayersShareAPage(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(128, 72, black)
	colors := make([]scene.Color, 12)
	for i := range colors {
		colors[i] = scene.Color{R: float32(i) / 11, G: 1 - float32(i)/11, B: 0.5, A: 1}
		x, y := float32(i%4*32), float32(i/4*24)
		sc.PushLayer(plainLayer(scene.Rect{X: x + 1, Y: y + 1, W: 30, H: 22}, 1))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: y, W: 32, H: 24}, Fill: colors[i]})
		sc.PopLayer()
	}
	before := c.Stats()
	img := render(t, c, &sc, nil)
	st := c.Stats()
	if d := st.LayerPasses - before.LayerPasses; d != 1 {
		t.Errorf("layer passes = %d, want 1", d)
	}
	if d := st.Layers - before.Layers; d != 12 {
		t.Errorf("layers composited = %d, want 12", d)
	}
	for i, col := range colors {
		x, y := i%4*32, i/4*24
		expect(t, img, 1, map[[2]int]color.RGBA{
			{x + 1, y + 1}: rgba(col), {x + 30, y + 22}: rgba(col), {x + 15, y + 12}: rgba(col),
			{x, y + 12}: rgba(black), {x + 31, y + 12}: rgba(black), {x + 15, y}: rgba(black), {x + 15, y + 23}: rgba(black),
		})
	}
}

func TestLayerBGRA(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(32, 32, black)
	sc.PushLayer(plainLayer(scene.Rect{W: 32, H: 32}, 0.5))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 12, H: 12}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 16, W: 12, H: 12}, Fill: blue})
	sc.PopLayer()
	want := render(t, c, &sc, nil)
	got, err := c.renderImage(&sc, nil, webgpu.TextureFormatBGRA8Unorm)
	if err != nil {
		t.Fatal(err)
	}
	if d, at := maxDiff(want, got); d > 0 {
		t.Errorf("BGRA differs by %d at %v", d, at)
	}
	expect(t, got, 1, map[[2]int]color.RGBA{{8, 8}: {128, 0, 0, 255}, {20, 20}: {0, 0, 128, 255}})
	if n := len(c.layerPool); n != 2 {
		t.Errorf("pooled page textures = %d, want one per format", n)
	}
}

// TestElidedLayerMatchesOffscreenLayer checks pixel equivalence between PopLayer
// zero-offscreen elision and forced offscreen layer compositing, and verifies
// subpixel-abutting quads fall back to an offscreen layer so their seam is
// not double-blended.
func TestElidedLayerMatchesOffscreenLayer(t *testing.T) {
	c := newTestContext(t)
	pattern := patternImage(10, 10)
	mask := coverageMask(10, 10)

	t.Run("rounded bordered quad and disjoint mixed primitives match offscreen", func(t *testing.T) {
		build := func(forceOffscreen bool) *scene.Scene {
			var sc scene.Scene
			sc.Reset(64, 48, scene.Color{R: 0.2, G: 0.3, B: 0.4, A: 1})
			sc.PushLayer(plainLayer(scene.Rect{W: 64, H: 48}, 0.5))
			if forceOffscreen {
				// Recording Pos prevents elision without emitting extra primitives.
				_ = sc.Pos()
			}
			sc.AddQuad(scene.Quad{
				Bounds:      scene.Rect{X: 4, Y: 4, W: 22, H: 18},
				Fill:        scene.Color{R: 0.9, G: 0.2, B: 0.1, A: 0.8},
				BorderColor: scene.Color{R: 0.1, G: 0.3, B: 0.9, A: 0.7},
				BorderWidth: 2,
				Radii:       scene.UniformRadii(5),
			})
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: 26, Y: 4, W: 14, H: 18},
				Fill:   scene.Color{G: 0.8, A: 1},
			})
			sc.AddImage(scene.Image{
				Bounds:  scene.Rect{X: 4, Y: 26, W: 10, H: 10},
				Src:     pattern,
				Key:     11,
				Opacity: 0.8,
			})
			sc.AddMask(scene.Mask{
				X:     14,
				Y:     26,
				Src:   mask,
				Key:   12,
				Color: scene.Color{R: 1, G: 0.9, B: 0.2, A: 0.75},
			})
			sc.PopLayer()
			return &sc
		}

		elidedScene := build(false)
		if len(elidedScene.Layers) != 0 {
			t.Fatalf("expected elided scene to have 0 layers, got %d", len(elidedScene.Layers))
		}
		refScene := build(true)
		if len(refScene.Layers) != 1 {
			t.Fatalf("expected reference scene to have 1 layer, got %d", len(refScene.Layers))
		}

		b0 := c.Stats()
		got := render(t, c, elidedScene, nil)
		b1 := c.Stats()
		if d := b1.Layers - b0.Layers; d != 0 {
			t.Fatalf("elided render composited %d GPU layers, want 0", d)
		}
		want := render(t, c, refScene, nil)
		b2 := c.Stats()
		if d := b2.Layers - b1.Layers; d != 1 {
			t.Fatalf("reference render composited %d GPU layers, want 1", d)
		}
		// Hardware GPUs blend in floating point, so one-pass elision and
		// two-pass RGBA8Unorm offscreen compositing stay within 1 LSB. Software
		// rasterizers such as Mesa llvmpipe pre-quantize fragment outputs to
		// UNORM8 and blend in 8-bit fixed point, where an opacity=0.5 offscreen
		// pass can accumulate up to 2 LSB relative to single-pass elision.
		tol := 1
		if c.Adapter().Software {
			tol = 2
		}
		if d, at := maxDiff(got, want); d > tol {
			t.Fatalf("elided vs offscreen maxDiff=%d (limit %d) at %v (got=%v want=%v)", d, tol, at, got.RGBAAt(at.X, at.Y), want.RGBAAt(at.X, at.Y))
		}
		// Anchor single-pass elision directly against exact continuous math
		// (Clear={0.2,0.3,0.4,1}, layer opacity=0.5) so relaxing offscreen
		// comparison on software adapters cannot hide elision drift.
		for _, anchor := range []struct {
			name string
			at   image.Point
			want color.RGBA
		}{
			{"quad1", image.Pt(15, 13), color.RGBA{R: 122, G: 66, B: 71, A: 255}},
			{"quad2", image.Pt(33, 13), color.RGBA{R: 26, G: 140, B: 51, A: 255}},
			{"mask", image.Pt(15, 32), color.RGBA{R: 70, G: 90, B: 97, A: 255}},
		} {
			p := got.RGBAAt(anchor.at.X, anchor.at.Y)
			for _, diff := range [4]int{
				int(p.R) - int(anchor.want.R),
				int(p.G) - int(anchor.want.G),
				int(p.B) - int(anchor.want.B),
				int(p.A) - int(anchor.want.A),
			} {
				if diff < -1 || diff > 1 {
					t.Fatalf("elided %s at %v = %v, want continuous truth %v (±1)", anchor.name, anchor.at, p, anchor.want)
				}
			}
		}
	})

	t.Run("subpixel abutting quads stay layered without seam darkening", func(t *testing.T) {
		build := func(forceOffscreen bool) *scene.Scene {
			var sc scene.Scene
			sc.Reset(32, 24, black)
			sc.PushLayer(plainLayer(scene.Rect{W: 32, H: 24}, 0.5))
			if forceOffscreen {
				_ = sc.Pos()
			}
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 4, W: 10.5, H: 12}, Fill: white})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10.5, Y: 4, W: 9.5, H: 12}, Fill: white})
			sc.PopLayer()
			return &sc
		}

		sc := build(false)
		if len(sc.Layers) != 1 {
			t.Fatalf("fractional abutting quads elided unexpectedly: layers=%d", len(sc.Layers))
		}
		ref := build(true)

		b0 := c.Stats()
		got := render(t, c, sc, nil)
		b1 := c.Stats()
		if d := b1.Layers - b0.Layers; d != 1 {
			t.Fatalf("subpixel seam Stats().Layers delta = %d, want 1", d)
		}
		want := render(t, c, ref, nil)
		if d, at := maxDiff(got, want); d > 0 {
			t.Fatalf("subpixel seam differs from offscreen ref by %d at %v", d, at)
		}
		// Inside the offscreen layer (transparent black), both rects hit x=10.5 (pixel center 10.5 -> SDF=0,
		// coverage=0.5), compositing source-over to 1 - 0.5*0.5 = 0.75 before multiplying by layer Opacity 0.5
		// onto black: 0.375*255 ~= 96 (whereas elided double-blend would shift to 0.4375*255 ~= 112).
		if p := got.RGBAAt(10, 10); p.R < 94 || p.R > 98 {
			t.Fatalf("seam pixel (10,10) = %v, want 94..98 (distinct from non-elided double-blend ~112)", p)
		}
	})

	t.Run("overlapping identical opaque glyphs in single AddGlyphs keep offscreen layer", func(t *testing.T) {
		f := newFakeRaster()
		f.solid(1, 8, 8, 255)
		build := func(forceOffscreen bool) *scene.Scene {
			var sc scene.Scene
			sc.Reset(32, 32, black)
			sc.PushLayer(plainLayer(scene.Rect{W: 32, H: 32}, 0.5))
			if forceOffscreen {
				_ = sc.Pos()
			}
			sc.AddGlyphs([]scene.Glyph{
				{Key: key(1), X: 8, Y: 20, Color: white},
				{Key: key(1), X: 8, Y: 20, Color: white},
			})
			sc.PopLayer()
			return &sc
		}

		sc := build(false)
		if len(sc.Layers) != 1 || sc.Glyphs[0].Color.A != 1 || sc.Glyphs[1].Color.A != 1 {
			t.Fatalf("overlapping glyphs in single AddGlyphs elided: layers=%d alphas=%v,%v",
				len(sc.Layers), sc.Glyphs[0].Color.A, sc.Glyphs[1].Color.A)
		}
		ref := build(true)

		b0 := c.Stats()
		got := render(t, c, sc, f)
		b1 := c.Stats()
		if d := b1.Layers - b0.Layers; d != 1 {
			t.Fatalf("overlapping glyphs Stats().Layers delta = %d, want 1", d)
		}
		want := render(t, c, ref, f)
		if d, at := maxDiff(got, want); d > 0 {
			t.Fatalf("overlapping glyphs differ from offscreen ref by %d at %v", d, at)
		}
		// Offscreen layer composites 1.0 over 1.0 = 1.0, then applies Opacity 0.5 (~128 on black),
		// whereas per-glyph alpha elision would blend 0.5 over 0.5 = 0.75 (~191).
		if p := got.RGBAAt(12, 16); p.R < 126 || p.R > 130 {
			t.Fatalf("overlap pixel (12,16) = %v, want 126..130 (~0.5, not ~0.75=191)", p)
		}
	})
}

// TestLayerTexturesPooled checks that page textures are reused across
// frames, also for smaller layers, and released after being idle.
func TestLayerTexturesPooled(t *testing.T) {
	c := newTestContext(t)
	frame := func(w, h float32) {
		var sc scene.Scene
		sc.Reset(300, 300, black)
		if w > 0 {
			sc.PushLayer(plainLayer(scene.Rect{W: w, H: h}, 0.5))
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: w / 2, H: h / 2}, Fill: white})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: w, H: h}, Fill: white})
			sc.PopLayer()
		}
		img := render(t, c, &sc, nil)
		if w > 0 {
			expect(t, img, 1, map[[2]int]color.RGBA{{int(w) - 1, int(h) - 1}: gray(128), {int(w), int(h)}: rgba(black)})
		}
	}
	frame(280, 200)
	if len(c.layerPool) != 1 {
		t.Fatalf("pooled page textures = %d, want 1", len(c.layerPool))
	}
	tex := c.layerPool[0]
	for _, size := range [][2]float32{{280, 200}, {40, 30}, {260, 220}} {
		frame(size[0], size[1])
		if len(c.layerPool) != 1 || c.layerPool[0] != tex {
			t.Fatalf("after a %v layer: pool %v, want the first texture reused", size, c.layerPool)
		}
	}
	st := c.Stats()
	if st.LayerTextures != 1 || st.LayerTextureBytes != uint64(tex.width*tex.height*4) {
		t.Errorf("stats: %d textures, %d bytes; want 1, %d", st.LayerTextures, st.LayerTextureBytes, tex.width*tex.height*4)
	}
	c.cache.frame += layerMaxIdleFrames
	frame(0, 0)
	if n := c.Stats().LayerTextures; n != 0 {
		t.Errorf("pooled page textures after idle frames = %d, want 0", n)
	}
}

// TestHiddenLayers checks that layers that cannot show anything are not
// drawn, nor are the layers inside them.
func TestHiddenLayers(t *testing.T) {
	c := newTestContext(t)
	for name, l := range map[string]scene.Layer{
		"transparent": plainLayer(scene.Rect{W: 32, H: 32}, 0),
		"zero scale":  {Bounds: scene.Rect{W: 32, H: 32}, Opacity: 1},
		"NaN angle":   {Bounds: scene.Rect{W: 32, H: 32}, Opacity: 1, Scale: 1, Rotation: float32(math.NaN())},
		// Empty between pixel edges: PopLayer's bounds when nothing shows.
		"empty": plainLayer(scene.Rect{X: 10.5, Y: 10.5, H: 4}, 1),
	} {
		var sc scene.Scene
		sc.Reset(32, 32, black)
		sc.Layers = append(sc.Layers, l, plainLayer(scene.Rect{W: 32, H: 32}, 1))
		sc.Quads = append(sc.Quads, scene.Quad{Bounds: scene.Rect{W: 32, H: 32}, Fill: white})
		sc.Cmds = append(sc.Cmds,
			scene.Cmd{Kind: scene.CmdLayer, Start: 0, End: 1},
			scene.Cmd{Kind: scene.CmdLayer, Start: 1, End: 2},
			scene.Cmd{Kind: scene.CmdQuads, Start: 0, End: 1},
			scene.Cmd{Kind: scene.CmdLayerEnd, Start: 1, End: 2},
			scene.Cmd{Kind: scene.CmdLayerEnd, Start: 0, End: 1},
			scene.Cmd{Kind: scene.CmdQuads, Start: 0, End: 0})
		before := c.Stats()
		img := render(t, c, &sc, nil)
		st := c.Stats()
		if st.Layers != before.Layers || st.LayerPasses != before.LayerPasses || st.Draws != before.Draws {
			t.Errorf("%s: drew %d layers in %d passes with %d draws, want none", name,
				st.Layers-before.Layers, st.LayerPasses-before.LayerPasses, st.Draws-before.Draws)
		}
		expect(t, img, 0, map[[2]int]color.RGBA{{16, 16}: rgba(black)})
	}
}

func TestRenderRejectsInvalidLayers(t *testing.T) {
	c := newTestContext(t)
	l := plainLayer(scene.Rect{W: 4, H: 4}, 1)
	begin := func(i int) scene.Cmd { return scene.Cmd{Kind: scene.CmdLayer, Start: i, End: i + 1} }
	end := func(i int) scene.Cmd { return scene.Cmd{Kind: scene.CmdLayerEnd, Start: i, End: i + 1} }
	cases := map[string][]scene.Cmd{
		"unended":      {begin(0)},
		"end only":     {end(0)},
		"wrong end":    {begin(0), begin(1), end(0), end(1)},
		"out of range": {begin(2), end(2)},
		"repeated":     {begin(0), end(0), begin(0), end(0)},
		"out of order": {begin(1), end(1), begin(0), end(0)},
	}
	for name, cmds := range cases {
		sc := &scene.Scene{Width: 4, Height: 4, Layers: []scene.Layer{l, l}, Cmds: cmds}
		if _, err := c.RenderImage(sc, nil); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestPlanLayers checks page assignment without a GPU: pages by increasing
// depth, overflow into a new page of the same depth, and nothing planned
// inside a layer that is not drawn.
func TestPlanLayers(t *testing.T) {
	big := plainLayer(scene.Rect{W: 6000, H: 5000}, 1)
	small := plainLayer(scene.Rect{X: 0.5, Y: 0.5, W: 10, H: 10}, 1)
	var sc scene.Scene
	sc.Layers = []scene.Layer{big, small, big, big, plainLayer(scene.Rect{W: 10, H: 10}, 0), small}
	cmd := func(k scene.CmdKind, i int) scene.Cmd { return scene.Cmd{Kind: k, Start: i, End: i + 1} }
	sc.Cmds = []scene.Cmd{
		cmd(scene.CmdLayer, 0), cmd(scene.CmdLayer, 1), cmd(scene.CmdLayerEnd, 1), cmd(scene.CmdLayerEnd, 0),
		cmd(scene.CmdLayer, 2), cmd(scene.CmdLayerEnd, 2),
		cmd(scene.CmdLayer, 3), cmd(scene.CmdLayerEnd, 3),
		cmd(scene.CmdLayer, 4), cmd(scene.CmdLayer, 5), cmd(scene.CmdLayerEnd, 5), cmd(scene.CmdLayerEnd, 4),
	}
	var c Context
	c.planLayers(&sc)
	depths := make([]int, len(c.pages))
	for i, pg := range c.pages {
		depths[i] = pg.depth
		if pg.width > maxLayerTexture || pg.height > maxLayerTexture || pg.width%layerTextureStep != 0 || pg.height%layerTextureStep != 0 {
			t.Errorf("page %d is %dx%d", i, pg.width, pg.height)
		}
	}
	// Three 6002×5002 layers need three pages of at most 8192 a side.
	if want := []int{1, 1, 1, 2}; !slices.Equal(depths, want) {
		t.Fatalf("page depths %v, want %v", depths, want)
	}
	if p := c.layerPlans[1]; p.page != 3 || p.x != 0 || p.y != 0 || p.w != 11 || p.h != 11 {
		t.Errorf("small nested layer plan %+v, want page 3 with pixels 0,0 11x11", p)
	}
	if c.layerPlans[4].page != -1 || c.layerPlans[5].page != -1 {
		t.Errorf("hidden layer plans %+v %+v, want not drawn", c.layerPlans[4], c.layerPlans[5])
	}
	seen := map[int32]bool{}
	for _, i := range []int{0, 2, 3} {
		seen[c.layerPlans[i].page] = true
	}
	if len(seen) != 3 {
		t.Errorf("big layers share pages: %+v %+v %+v", c.layerPlans[0], c.layerPlans[2], c.layerPlans[3])
	}
}

// BenchmarkLayerComposite prepares, encodes and submits a frame with 60
// quads, drawn directly or in a 400×300 layer that fades and turns from
// frame to frame, to an 800×600 target without readback or window pacing.
func BenchmarkLayerComposite(b *testing.B) {
	for _, layered := range []bool{false, true} {
		name := "direct"
		if layered {
			name = "layer"
		}
		b.Run(name, func(b *testing.B) {
			c := newTestContext(b)
			const w, h = 800, 600
			tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment,
				Size:   webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			if tex == 0 {
				b.Fatal(c.faultOr("gpu: benchmark render target creation failed"))
			}
			defer c.draw.ReleaseTexture(tex)
			view := c.draw.CreateTextureView(tex)
			if view == 0 {
				b.Fatal(c.faultOr("gpu: benchmark render target view creation failed"))
			}
			defer c.draw.ReleaseTextureView(view)
			var sc scene.Scene
			draw := func(i int) {
				sc.Reset(w, h, black)
				box := scene.Rect{X: 200, Y: 150, W: 400, H: 300}
				if layered {
					t := float32(i%60) / 60
					sc.PushLayer(scene.Layer{Bounds: box, Opacity: 0.5 + t/2, Scale: 0.95 + t/20, Rotation: t / 10,
						Origin: scene.Point{X: 400, Y: 300}})
				}
				for j := range 60 {
					x, y := float32(200+j%10*40), float32(150+j/10*50)
					sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x + 2, Y: y + 2, W: 36, H: 46}, Fill: white, BorderColor: blue, BorderWidth: 1, Radii: scene.UniformRadii(4)})
				}
				if layered {
					sc.PopLayer()
				}
				if err := c.prepare(&sc, nil, w, h, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
					b.Fatal(err)
				}
				enc := c.draw.CreateCommandEncoder()
				if enc == 0 {
					b.Fatal(c.faultOr("gpu: benchmark command encoder creation failed"))
				}
				err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, w, h, &sc)
				if err == nil {
					err = c.submit(enc)
				}
				c.draw.ReleaseCommandEncoder(enc)
				if err != nil {
					b.Fatal(err)
				}
			}
			draw(0)
			b.ReportAllocs()
			for i := 1; b.Loop(); i++ {
				draw(i)
			}
			c.draw.WaitIdle()
		})
	}
}
