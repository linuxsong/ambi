//go:build darwin && arm64 && !ios

package gpu

import (
	"bytes"
	"fmt"
	"image"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func renderMetalTargetReadback(t *testing.T, c *Context, width, height int, sc *scene.Scene, raster scene.GlyphRasterizer) *image.RGBA {
	t.Helper()
	if err := c.prepare(sc, raster, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	size := webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "metal slot readback target",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   size,
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		t.Fatalf("CreateTexture failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseTexture(tex)
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseTextureView(view)

	stride := (width*4 + 255) &^ 255
	bufSize := uint64(stride * height)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "metal slot readback buf",
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  bufSize,
	})
	if buf == 0 {
		t.Fatalf("CreateBuffer failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseBuffer(buf)

	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(height)}, Buffer: buf},
		size)
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit: %v", err)
	}

	var img *image.RGBA
	var mapErr error
	c.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		mapErr = err
		if err != nil {
			return
		}
		img = image.NewRGBA(image.Rect(0, 0, width, height))
		for y := range height {
			copy(img.Pix[y*img.Stride:y*img.Stride+width*4], data[y*stride:])
		}
	})
	if mapErr != nil {
		t.Fatalf("MapRead: %v", mapErr)
	}
	return img
}

func submitMetalContinuousFrame(t *testing.T, c *Context, view webgpu.TextureView, width, height int, sc *scene.Scene, raster scene.GlyphRasterizer) {
	t.Helper()
	if err := c.prepare(sc, raster, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit: %v", err)
	}
}

func TestMetalUploadSlotsContinuousRenderParity(t *testing.T) {
	const width, height = 160, 128
	const frames = 20

	f := newFakeRaster()
	registerDynamicGlyphGroups(f)
	var imgs [8]*image.RGBA
	for v := range 8 {
		size := 24
		if v >= 4 {
			size = 32
		}
		imgs[v] = dynamicImageVersion(size, size, v)
	}

	renderLoop := func(t *testing.T, k int) []*image.RGBA {
		t.Helper()
		c, dev := newMetalContextWithInFlight(t, k)
		if c.slotCount != k {
			t.Fatalf("slotCount = %d, want %d", c.slotCount, k)
		}
		configureDynamicCacheBudgets(c)
		targets := make([]struct {
			tex  webgpu.Texture
			view webgpu.TextureView
			buf  webgpu.Buffer
		}, frames)
		stride := (width*4 + 255) &^ 255
		bufSize := uint64(stride * height)
		size := webgpu.Extent3D{Width: width, Height: height, DepthOrArrayLayers: 1}
		for i := range frames {
			tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
				Size:   size,
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			view := c.draw.CreateTextureView(tex)
			buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
				Size:  bufSize,
			})
			targets[i].tex, targets[i].view, targets[i].buf = tex, view, buf
		}
		defer func() {
			c.draw.WaitIdle()
			for i := range frames {
				c.draw.ReleaseBuffer(targets[i].buf)
				c.draw.ReleaseTextureView(targets[i].view)
				c.draw.ReleaseTexture(targets[i].tex)
			}
		}()

		// Submit all frames back-to-back without per-frame WaitIdle.
		for i := range frames {
			sc := buildDynamicAlternatingFrame(imgs, i, width, height)
			if err := c.prepare(sc, f, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
				t.Fatalf("frame %d prepare: %v", i, err)
			}
			enc := c.draw.CreateCommandEncoder()
			if enc == 0 {
				t.Fatalf("frame %d CreateCommandEncoder failed: %v", i, c.DeviceError())
			}
			if err := c.encode(enc, targets[i].view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
				c.draw.ReleaseCommandEncoder(enc)
				t.Fatalf("frame %d encode: %v", i, err)
			}
			c.draw.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: targets[i].tex},
				webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: height}, Buffer: targets[i].buf},
				size)
			err := c.submit(enc)
			c.draw.ReleaseCommandEncoder(enc)
			if err != nil {
				t.Fatalf("frame %d submit: %v", i, err)
			}
		}

		out := make([]*image.RGBA, frames)
		for i := range frames {
			var mapErr error
			c.draw.MapRead(targets[i].buf, 0, bufSize, func(data []byte, err error) {
				mapErr = err
				if err != nil {
					return
				}
				img := image.NewRGBA(image.Rect(0, 0, width, height))
				for y := range height {
					copy(img.Pix[y*img.Stride:y*img.Stride+width*4], data[y*stride:])
				}
				out[i] = img
			})
			if mapErr != nil {
				t.Fatalf("frame %d MapRead: %v", i, mapErr)
			}
		}
		if dev.CompletedSeq() != dev.LastSubmittedSeq() {
			t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
		}
		if st := c.Stats(); st.AtlasGrowths == 0 || st.AtlasEvictions == 0 || st.MaskEvictions == 0 {
			t.Fatalf("K=%d expected atlas growth/eviction and mask eviction; stats=%+v", k, st)
		}
		return out
	}

	want := renderLoop(t, 1)
	for _, k := range []int{3, 4} {
		t.Run(fmt.Sprintf("K=%d", k), func(t *testing.T) {
			got := renderLoop(t, k)
			for i := range frames {
				if !bytes.Equal(got[i].Pix, want[i].Pix) {
					pt, a, b := firstDifference(got[i], want[i])
					t.Fatalf("K=%d frame %d differs from K=1 at %v: got=%v want=%v", k, i, pt, a, b)
				}
			}
		})
	}
}

func TestMetalUploadSlotsRedrawAtlasSameFrameNoConflict(t *testing.T) {
	run := func(t *testing.T, k int) *image.RGBA {
		t.Helper()
		c, dev := newMetalContextWithInFlight(t, k)
		if c.slotCount != k {
			t.Fatalf("slotCount = %d, want %d", c.slotCount, k)
		}
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()

		size := webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1}
		tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment,
			Size:   size,
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := c.draw.CreateTextureView(tex)
		defer func() {
			c.draw.WaitIdle()
			c.draw.ReleaseTextureView(view)
			c.draw.ReleaseTexture(tex)
		}()

		// Prime atlas to full capacity without waiting between submissions.
		submitMetalContinuousFrame(t, c, view, 64, 64, gridScene(f, 0, 9), f)
		slotBefore := c.slotIdx
		img := renderMetalTargetReadback(t, c, 64, 64, listScene(f, 20, 6, 7, 8), f)
		verifyAtlasPixelGrid(t, img, []uint32{20, 6, 7, 8})
		if c.Stats().AtlasEvictions != 1 {
			t.Fatalf("K=%d AtlasEvictions = %d, want 1", k, c.Stats().AtlasEvictions)
		}
		if k > 1 {
			wantSlot := (slotBefore + 2) % k
			if c.slotIdx != wantSlot {
				t.Fatalf("K=%d slotIdx = %d, want %d (redrawAtlas + main submit)", k, c.slotIdx, wantSlot)
			}
		}
		if dev.CompletedSeq() != dev.LastSubmittedSeq() {
			t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
		}
		return img
	}

	want := run(t, 1)
	got := run(t, 3)
	if !bytes.Equal(got.Pix, want.Pix) {
		pt, a, b := firstDifference(got, want)
		t.Fatalf("K=3 redrawAtlas pixel mismatch at %v: got=%v want=%v", pt, a, b)
	}
}

func TestMetalUploadSlotsMaskTexGrowthIsolation(t *testing.T) {
	buildBigClipScene := func() *scene.Scene {
		var sc scene.Scene
		sc.Reset(160, 128, black)
		sc.PushLayer(plainLayer(scene.Rect{W: 120, H: 100}, 0.8))
		for i := range clipMasksPerRow + 2 {
			x := float32(i % 10 * 10)
			sc.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
			sc.PopClip()
		}
		sc.PopLayer()
		return &sc
	}

	small, smallRaster := buildAllResourcesScene()
	big := buildBigClipScene()

	run := func(t *testing.T, k int) (*image.RGBA, *image.RGBA) {
		t.Helper()
		c, dev := newMetalContextWithInFlight(t, k)
		size := webgpu.Extent3D{Width: 160, Height: 128, DepthOrArrayLayers: 1}
		tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment,
			Size:   size,
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := c.draw.CreateTextureView(tex)
		defer func() {
			c.draw.WaitIdle()
			c.draw.ReleaseTextureView(view)
			c.draw.ReleaseTexture(tex)
		}()

		for range max(3, k) {
			submitMetalContinuousFrame(t, c, view, 160, 128, small, smallRaster)
		}
		// Trigger maskTex growth on the next slot, then verify subsequent slot output.
		bigImg := renderMetalTargetReadback(t, c, 160, 128, big, nil)
		smallImg := renderMetalTargetReadback(t, c, 160, 128, small, smallRaster)
		if dev.CompletedSeq() != dev.LastSubmittedSeq() {
			t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
		}
		return bigImg, smallImg
	}

	wantBig, wantSmall := run(t, 1)
	gotBig, gotSmall := run(t, 3)
	if !bytes.Equal(gotBig.Pix, wantBig.Pix) {
		pt, a, b := firstDifference(gotBig, wantBig)
		t.Fatalf("K=3 big clip mismatch at %v: got=%v want=%v", pt, a, b)
	}
	if !bytes.Equal(gotSmall.Pix, wantSmall.Pix) {
		pt, a, b := firstDifference(gotSmall, wantSmall)
		t.Fatalf("K=3 post-growth small scene mismatch at %v: got=%v want=%v", pt, a, b)
	}
}
