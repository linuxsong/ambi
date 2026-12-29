//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// renderWholeImageClipMaskRef renders img as one un-tiled texture with zero
// instance radii, outer edges expanded by 1 px (srcUV shifted in lockstep,
// clampUV unchanged), and the rounded contour applied by a single clipMaskGPU.
// This matches the exact shader path used by the cross-tile rounded slow path.
func renderWholeImageClipMaskRef(t *testing.T, c *Context, targetW, targetH int, bg scene.Color, img scene.Image) *image.RGBA {
	t.Helper()
	var sc scene.Scene
	sc.Reset(targetW, targetH, bg)
	sc.PushRoundedClip(img.Bounds, img.Radii)
	noRadii := img
	noRadii.Radii = [4]float32{}
	sc.AddImage(noRadii)
	sc.PopClip()
	if err := c.prepare(&sc, nil, targetW, targetH, webgpu.TextureFormatRGBA8Unorm); err != nil {
		t.Fatal(err)
	}
	if len(c.imageData) != 1 || len(c.clipMasks) != 1 {
		t.Fatalf("expected 1 image instance and 1 clip mask, got %d and %d", len(c.imageData), len(c.clipMasks))
	}
	inst := &c.imageData[0]
	b := img.Bounds
	sw, sh := float64(img.Src.Rect.Dx()), float64(img.Src.Rect.Dy())
	u0, v0 := -1.0/float64(b.W), -1.0/float64(b.H)
	u1, v1 := 1.0+1.0/float64(b.W), 1.0+1.0/float64(b.H)
	inst.rect = [4]float32{b.X - 1, b.Y - 1, b.W + 2, b.H + 2}
	inst.srcUV = [4]float32{float32(u0), float32(v0), float32(u1), float32(v1)}
	inst.clampUV = [4]float32{float32(0.5 / sw), float32(0.5 / sh), float32((sw - 0.5) / sw), float32((sh - 0.5) / sh)}
	s := c.activeSlot()
	c.draw.WriteBuffer(s.images.buffer, 0, bytesOf(c.imageData))
	if c.batch.active {
		if c.batch.usedSorted[batchImage] {
			c.batch.sortedImageData[0] = *inst
			c.draw.WriteBuffer(s.images.buffer, 0, bytesOf(c.batch.sortedImageData))
		}
		// Match cross-tile rounded slow path: no hard scissor at Bounds edges,
		// so clipMaskGPU owns the entire 4-tap RGSS contour including the bottom seam.
		for i := range c.batch.drawBatches {
			c.batch.drawBatches[i].scissor = [4]uint32{0, 0, uint32(targetW), uint32(targetH)}
		}
	}
	size := webgpu.Extent3D{Width: uint32(targetW), Height: uint32(targetH), DepthOrArrayLayers: 1}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label: "ref_offscreen", Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size: size, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer c.draw.ReleaseTexture(tex)
	view := c.draw.CreateTextureView(tex)
	defer c.draw.ReleaseTextureView(view)
	stride := readbackStride(targetW)
	bufSize := uint64(stride * targetH)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "ref_readback", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: bufSize,
	})
	defer c.draw.ReleaseBuffer(buf)
	enc := c.draw.CreateCommandEncoder()
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, targetW, targetH, &sc); err != nil {
		t.Fatal(err)
	}
	c.draw.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(targetH)}, Buffer: buf}, size)
	if err := c.submit(enc); err != nil {
		t.Fatal(err)
	}
	var out *image.RGBA
	var mapErr error
	c.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		if err != nil {
			mapErr = err
			return
		}
		out, mapErr = copyReadbackRGBA(data, targetW, targetH, stride, webgpu.TextureFormatRGBA8Unorm)
	})
	if mapErr != nil {
		t.Fatal(mapErr)
	}
	return out
}

func imageDiffMetrics(a, b *image.RGBA) (rmse float64, maxDiff uint8, worstX, worstY int) {
	bounds := a.Bounds()
	if bounds != b.Bounds() {
		return math.Inf(1), 255, -1, -1
	}
	var sumSq float64
	var samples float64
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pa := a.RGBAAt(x, y)
			pb := b.RGBAAt(x, y)
			for _, pair := range [4][2]uint8{{pa.R, pb.R}, {pa.G, pb.G}, {pa.B, pb.B}, {pa.A, pb.A}} {
				d := int(pair[0]) - int(pair[1])
				if d < 0 {
					d = -d
				}
				if uint8(d) > maxDiff {
					maxDiff = uint8(d)
					worstX, worstY = x, y
				}
				sumSq += float64(d * d)
				samples++
			}
		}
	}
	if samples == 0 {
		return 0, 0, -1, -1
	}
	return math.Sqrt(sumSq / samples), maxDiff, worstX, worstY
}

func makeRichGradientImage(w, h int, translucent bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			a := uint8(255)
			if translucent {
				a = uint8(96 + ((x*3 + y*5) % 160))
			}
			r := uint8((math.Sin(float64(x)*0.07)*0.5 + 0.5) * 255)
			g := uint8((math.Cos(float64(y)*0.09)*0.5 + 0.5) * 255)
			b := uint8(((x*5 + y*11) % 256))
			pm := func(v uint8) uint8 { return uint8((int(v)*int(a) + 127) / 255) }
			img.SetRGBA(x, y, color.RGBA{R: pm(r), G: pm(g), B: pm(b), A: a})
		}
	}
	return img
}

func TestGPUTiledImagePixelEquivalence(t *testing.T) {
	refCtx := newTestContext(t)
	tiledCtx := newTestContext(t)

	opaqueSrc := makeRichGradientImage(600, 320, false)
	alphaSrc := makeRichGradientImage(600, 320, true)

	cases := []struct {
		name         string
		maxTex       int
		targetW      int
		targetH      int
		img          scene.Image
		useClipRef   bool
		maxRMSE      float64
		maxPixelDiff uint8
	}{
		{
			name:    "opaque_fractional_scale_translate_max256",
			maxTex:  256,
			targetW: 480,
			targetH: 260,
			img: scene.Image{
				Bounds:  scene.Rect{X: 12.35, Y: 7.65, W: 441.3, H: 235.7},
				Src:     opaqueSrc,
				Key:     101,
				Version: 1,
				Opacity: 1,
				Filter:  scene.FilterLinear,
			},
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "translucent_opacity_lt1_max256",
			maxTex:  256,
			targetW: 420,
			targetH: 240,
			img: scene.Image{
				Bounds:  scene.Rect{X: 8.4, Y: 10.6, W: 391.2, H: 211.8},
				Src:     alphaSrc,
				Key:     102,
				Version: 1,
				Opacity: 0.65,
				Filter:  scene.FilterLinear,
			},
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "nearest_subrect_max256",
			maxTex:  256,
			targetW: 360,
			targetH: 200,
			img: scene.Image{
				Bounds:  scene.Rect{X: 5.5, Y: 6.25, W: 320.5, H: 180.5},
				SrcRect: scene.Rect{X: 100.25, Y: 50.5, W: 380.5, H: 220.25},
				Src:     opaqueSrc,
				Key:     103,
				Version: 1,
				Opacity: 1,
				Filter:  scene.FilterNearest,
			},
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "fast_path_corner_radii_max512",
			maxTex:  512,
			targetW: 640,
			targetH: 360,
			img: scene.Image{
				Bounds:  scene.Rect{X: 16, Y: 16, W: 600, H: 320},
				Src:     opaqueSrc,
				Key:     104,
				Version: 1,
				Radii:   scene.UniformRadii(32),
				Opacity: 1,
				Filter:  scene.FilterLinear,
			},
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "cross_tile_large_radii_max256",
			maxTex:  256,
			targetW: 640,
			targetH: 360,
			img: scene.Image{
				Bounds:  scene.Rect{X: 16.5, Y: 12.5, W: 320, H: 220},
				Src:     alphaSrc,
				Key:     105,
				Version: 1,
				Radii:   scene.UniformRadii(105),
				Opacity: 0.85,
				Filter:  scene.FilterLinear,
			},
			useClipRef:   true,
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "unbatched_seamless_max256",
			maxTex:  256,
			targetW: 400,
			targetH: 220,
			img: scene.Image{
				Bounds:  scene.Rect{X: 4.3, Y: 5.7, W: 380.4, H: 204.6},
				Src:     alphaSrc,
				Key:     106,
				Version: 1,
				Opacity: 0.7,
				Filter:  scene.FilterLinear,
			},
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "unbatched_seamless_max256" {
				old := disableBatching
				disableBatching = true
				t.Cleanup(func() { disableBatching = old })
			}
			bg := scene.Color{R: 0.12, G: 0.28, B: 0.55, A: 1}
			var refOut *image.RGBA
			if tc.useClipRef {
				refOut = renderWholeImageClipMaskRef(t, refCtx, tc.targetW, tc.targetH, bg, tc.img)
			} else {
				var refSc scene.Scene
				refSc.Reset(tc.targetW, tc.targetH, bg)
				refSc.AddImage(tc.img)
				refOut = render(t, refCtx, &refSc, nil)
			}

			tiledCtx.cache.maxTexDim = tc.maxTex
			var tiledSc scene.Scene
			tiledSc.Reset(tc.targetW, tc.targetH, bg)
			tiledSc.AddImage(tc.img)
			before := tiledCtx.Stats()
			tiledOut := render(t, tiledCtx, &tiledSc, nil)
			after := tiledCtx.Stats()

			if after.ImageUploads-before.ImageUploads <= 1 {
				t.Fatalf("expected multi-tile upload, got %d", after.ImageUploads-before.ImageUploads)
			}
			rmse, maxDiff, wx, wy := imageDiffMetrics(refOut, tiledOut)
			t.Logf("%s: tiles=%d rmse=%.4f maxDiff=%d at (%d,%d) ref=%v got=%v",
				tc.name, after.ImageUploads-before.ImageUploads, rmse, maxDiff, wx, wy,
				refOut.RGBAAt(max(wx, 0), max(wy, 0)), tiledOut.RGBAAt(max(wx, 0), max(wy, 0)))
			if rmse > tc.maxRMSE || maxDiff > tc.maxPixelDiff {
				t.Fatalf("%s mismatch: rmse=%.4f (limit %.2f) maxDiff=%d (limit %d) at (%d,%d)",
					tc.name, rmse, tc.maxRMSE, maxDiff, tc.maxPixelDiff, wx, wy)
			}
		})
	}

	// Verify 4096 device limit automatically tiles an 8200x64 banner seamlessly.
	t.Run("banner_8200_at_max4096", func(t *testing.T) {
		banner := makeRichGradientImage(8200, 64, false)
		tiledCtx.cache.maxTexDim = 4096
		var sc scene.Scene
		sc.Reset(1024, 64, black)
		sc.AddImage(scene.Image{Bounds: scene.Rect{W: 1024, H: 64}, Src: banner, Key: 200, Version: 1, Opacity: 1, Filter: scene.FilterNearest})
		before := tiledCtx.Stats()
		out := render(t, tiledCtx, &sc, nil)
		uploads := tiledCtx.Stats().ImageUploads - before.ImageUploads
		if uploads != 5 { // tileCap=min(4096,2048)=2048, step=2046, ceil(8200/2046)=5
			t.Fatalf("8200x64 @ max4096 uploaded %d tiles, want 5", uploads)
		}
		// Spot-check exact texels across all tile seams using nearest sampling.
		for _, tx := range []int{10, 255, 256, 511, 512, 767, 768, 1000} {
			sx := int((float64(tx) + 0.5) / 1024.0 * 8200.0)
			want := banner.RGBAAt(sx, 32)
			got := out.RGBAAt(tx, 32)
			if got != want {
				t.Fatalf("banner pixel (%d,32) = %v, want %v (src x=%d)", tx, got, want, sx)
			}
		}
	})

	// Verify exact maxSourceImageDim (32767x1) renders on real GPU via automatic tiling.
	t.Run("max_source_dim_32767x1", func(t *testing.T) {
		strip := makeRichGradientImage(maxSourceImageDim, 1, false)
		tiledCtx.cache.maxTexDim = 4096
		var sc scene.Scene
		sc.Reset(256, 8, black)
		sc.AddImage(scene.Image{Bounds: scene.Rect{W: 256, H: 8}, Src: strip, Key: 201, Version: 1, Opacity: 1})
		out := render(t, tiledCtx, &sc, nil)
		if p := out.RGBAAt(128, 4); p.A != 255 {
			t.Fatalf("32767x1 center pixel alpha = %d, want 255", p.A)
		}
	})

	// Verify wgpunative reports true created WGPUDevice limit (8192) instead of
	// higher adapter limit (16384 on Apple Silicon) when requiredLimits is nil.
	t.Run("wgpunative_device_limit_matches_default_8192", func(t *testing.T) {
		got := refCtx.Adapter().MaxTextureDimension2D
		if got == 0 || got > 8192 {
			t.Fatalf("wgpunative AdapterInfo().MaxTextureDimension2D = %d, want in (0, 8192]", got)
		}
		t.Logf("wgpunative true device MaxTextureDimension2D = %d", got)
	})
}
