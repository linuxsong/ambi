//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// BenchmarkImageUpdateRender submits a frame after each image update, to a
// fixed-size render target without readback or window pacing.
func BenchmarkImageUpdateRender(b *testing.B) {
	c := newTestContext(b)
	const w, h = 320, 240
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
	pixels := [2]*image.RGBA{solidImage(w, h, rgba(red)), solidImage(w, h, rgba(blue))}
	img := scene.Image{Bounds: scene.Rect{W: w, H: h}, Key: 1, Opacity: 1}
	var sc scene.Scene
	draw := func(i uint64) {
		sc.Reset(w, h, black)
		img.Version, img.Src = i+1, pixels[i%2]
		sc.AddImage(img)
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
	for i := uint64(1); b.Loop(); i++ {
		draw(i)
	}
}

// benchmarkTarget returns a frame submitter for a persistent offscreen target.
func benchmarkTarget(b *testing.B, c *Context, width, height int) func(*scene.Scene, scene.GlyphRasterizer) {
	b.Helper()
	texture := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if texture == 0 {
		b.Fatal(c.faultOr("gpu: benchmark texture creation failed"))
	}
	b.Cleanup(func() { c.draw.ReleaseTexture(texture) })
	view := c.draw.CreateTextureView(texture)
	if view == 0 {
		b.Fatal(c.faultOr("gpu: benchmark texture view creation failed"))
	}
	b.Cleanup(func() { c.draw.ReleaseTextureView(view) })
	return func(frame *scene.Scene, raster scene.GlyphRasterizer) {
		if err := c.prepare(frame, raster, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			b.Fatal(err)
		}
		encoder := c.draw.CreateCommandEncoder()
		if encoder == 0 {
			b.Fatal(c.faultOr("gpu: benchmark command encoder creation failed"))
		}
		err := c.encode(encoder, view, webgpu.TextureFormatRGBA8Unorm, width, height, frame)
		if err == nil {
			err = c.submit(encoder)
		}
		c.draw.ReleaseCommandEncoder(encoder)
		if err != nil {
			b.Fatal(err)
		}
	}
}
