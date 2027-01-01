package gpu

import (
	"errors"
	"image"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

type externalUploadCall struct {
	src       webgpu.ExternalBitmapCopy
	dst       webgpu.Texture
	dstOrigin webgpu.Origin3D
	size      webgpu.Extent3D
}

type externalUploadDevice struct {
	*webgputest.Device
	uploads  []externalUploadCall
	released []webgpu.ExternalBitmap
	failAt   int
}

func (d *externalUploadDevice) UploadExternalBitmap(src webgpu.ExternalBitmapCopy, dst webgpu.Texture, dstOrigin webgpu.Origin3D, size webgpu.Extent3D) error {
	d.uploads = append(d.uploads, externalUploadCall{src: src, dst: dst, dstOrigin: dstOrigin, size: size})
	if d.failAt > 0 && len(d.uploads) == d.failAt {
		return errors.New("injected external upload failure")
	}
	return nil
}

func (d *externalUploadDevice) ReleaseExternalBitmap(bitmap webgpu.ExternalBitmap) {
	d.released = append(d.released, bitmap)
}

func externalRecordingContext(t *testing.T) (*Context, *externalUploadDevice) {
	t.Helper()
	d := &externalUploadDevice{Device: webgputest.New()}
	d.Strict = true
	c, err := NewContextWithQuota(d, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		if len(d.Violations) > 0 {
			t.Errorf("device contract violations: %v", d.Violations)
		}
	})
	return c, d
}

func externalTextureUsage(t *testing.T, d *webgputest.Device, texture webgpu.Texture) webgpu.TextureUsage {
	t.Helper()
	for _, call := range d.Calls {
		if call.Method == "CreateTexture" && call.Handle == uint64(texture) {
			return call.Descriptor.(webgpu.TextureDescriptor).Usage
		}
	}
	t.Fatalf("CreateTexture for handle %d not found", texture)
	return 0
}

func TestPreuploadExternalImageRequiresUploader(t *testing.T) {
	c, _ := recordingContext(t)
	err := c.PreuploadExternalImage(1, 2, webgpu.ExternalBitmapInfo{Bitmap: 3, Width: 4, Height: 4}, scene.ColorSpaceSRGB)
	if !errors.Is(err, ErrExternalImageNeedsFallback) {
		t.Fatalf("error = %v, want ErrExternalImageNeedsFallback", err)
	}
}

func TestPreuploadExternalImageWholeReuseAndReplacement(t *testing.T) {
	c, d := externalRecordingContext(t)
	info := webgpu.ExternalBitmapInfo{Bitmap: 11, Width: 8, Height: 6}
	if err := c.PreuploadExternalImage(7, 1, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	first := c.cache.entries[7]
	if first == nil || !first.externalUploadable || !c.HasCachedImage(7, 1) {
		t.Fatalf("first entry = %+v, cached=%v", first, c.HasCachedImage(7, 1))
	}
	wantUsage := webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment
	if got := externalTextureUsage(t, d.Device, first.texture); got != wantUsage {
		t.Fatalf("texture usage = %#x, want %#x", got, wantUsage)
	}
	if len(d.uploads) != 1 || d.uploads[0].src.Bitmap != info.Bitmap || !d.uploads[0].src.Premultiply {
		t.Fatalf("uploads = %+v", d.uploads)
	}
	if len(d.released) != 1 || d.released[0] != info.Bitmap {
		t.Fatalf("released = %v, want [%d]", d.released, info.Bitmap)
	}

	info.Bitmap = 12
	if err := c.PreuploadExternalImage(7, 2, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.cache.entries[7] != first || first.texture == 0 || len(d.uploads) != 2 {
		t.Fatalf("matching external texture was not reused: entry=%p first=%p uploads=%d", c.cache.entries[7], first, len(d.uploads))
	}

	info.Bitmap, info.Width = 13, 4
	if err := c.PreuploadExternalImage(7, 3, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	resized := c.cache.entries[7]
	if resized == first || resized.extent.Width != 4 || !resized.externalUploadable {
		t.Fatalf("extent mismatch did not recreate texture: %+v", resized)
	}

	img := scene.Image{Key: 9, Version: 1, Src: image.NewRGBA(image.Rect(0, 0, 4, 4))}
	cpuEntry, err := c.image(&img)
	if err != nil {
		t.Fatal(err)
	}
	if got := externalTextureUsage(t, d.Device, cpuEntry.texture); got&webgpu.TextureUsageRenderAttachment != 0 {
		t.Fatalf("CPU image unexpectedly has render attachment usage: %#x", got)
	}
	if err := c.PreuploadExternalImage(9, 2, webgpu.ExternalBitmapInfo{Bitmap: 14, Width: 4, Height: 4}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.cache.entries[9] == cpuEntry || !c.cache.entries[9].externalUploadable {
		t.Fatal("CPU texture was not evicted and recreated for external upload")
	}
}

func TestPreuploadExternalImageValidationAndColorSpace(t *testing.T) {
	c, d := externalRecordingContext(t)
	tests := []webgpu.ExternalBitmapInfo{
		{Width: 1, Height: 1},
		{Bitmap: 1},
		{Bitmap: 1, Width: maxSourceImageDim + 1, Height: 1},
		{Bitmap: 1, Width: maxSourceImageDim, Height: uint32(maxSourceImageBytes/(maxSourceImageDim*4) + 1)},
	}
	for _, info := range tests {
		if err := c.PreuploadExternalImage(1, 1, info, scene.ColorSpaceSRGB); err == nil {
			t.Fatalf("invalid info %+v succeeded", info)
		}
	}
	if len(d.uploads) != 0 {
		t.Fatalf("invalid inputs issued uploads: %+v", d.uploads)
	}
	info := webgpu.ExternalBitmapInfo{Bitmap: 99, Width: 2, Height: 2}
	if err := c.PreuploadExternalImage(1, 1, info, scene.ColorSpaceDisplayP3); err != nil {
		t.Fatal(err)
	}
	if got := d.uploads[0].src.ColorSpace; got != webgpu.SurfaceColorSpaceDisplayP3 {
		t.Fatalf("color space = %v, want DisplayP3", got)
	}
}

func TestPreuploadExternalImageTiledOriginsAndRender(t *testing.T) {
	c, d := externalRecordingContext(t)
	d.MaxTextureDimension2D = 16
	c.cache.maxTexDim = 16
	info := webgpu.ExternalBitmapInfo{Bitmap: 21, Width: 30, Height: 30}
	if err := c.PreuploadExternalImage(11, 4, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	ti := c.findTiledVersion(11, 4)
	if ti == nil || ti.step != 14 || ti.cols != 3 || ti.rows != 3 || len(ti.tiles) != 9 {
		t.Fatalf("tiled grid = %+v", ti)
	}
	if !c.HasCachedImage(11, 4) || c.HasCachedImage(11, 5) {
		t.Fatal("tiled HasCachedImage mismatch")
	}
	if len(d.uploads) != 9 {
		t.Fatalf("upload count = %d, want 9", len(d.uploads))
	}
	xStarts, yStarts := []uint32{0, 13, 27}, []uint32{0, 13, 27}
	widths, heights := []uint32{15, 16, 3}, []uint32{15, 16, 3}
	for _, upload := range d.uploads {
		index := -1
		for cy := range 3 {
			for cx := range 3 {
				if upload.src.Origin.X == xStarts[cx] && upload.src.Origin.Y == yStarts[cy] {
					index = cy*3 + cx
					if upload.size.Width != widths[cx] || upload.size.Height != heights[cy] {
						t.Errorf("tile %d size = %+v", index, upload.size)
					}
				}
			}
		}
		if index < 0 {
			t.Fatalf("unexpected source origin %+v", upload.src.Origin)
		}
		e := ti.tiles[index]
		if e == nil || upload.dst != e.texture || upload.dstOrigin != (webgpu.Origin3D{}) || !e.externalUploadable {
			t.Errorf("tile %d upload = %+v, entry = %+v", index, upload, e)
		}
	}
	d.MaxTextureDimension2D = 0
	frame := scene.Scene{}
	frame.Reset(30, 30, scene.Color{})
	frame.AddImage(scene.Image{Bounds: scene.Rect{W: 30, H: 30}, Key: 11, Version: 4, Opacity: 1})
	prepareFrame(t, c, &frame, nil)
}

func TestPreuploadExternalImageTiledFallbackAndCleanup(t *testing.T) {
	t.Run("tile_cap", func(t *testing.T) {
		c, d := externalRecordingContext(t)
		c.cache.maxTexDim = 3
		err := c.PreuploadExternalImage(1, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 4, Height: 4}, scene.ColorSpaceSRGB)
		if !errors.Is(err, ErrExternalImageNeedsFallback) || len(d.uploads) != 0 {
			t.Fatalf("error=%v uploads=%d", err, len(d.uploads))
		}
	})
	t.Run("budget", func(t *testing.T) {
		c, d := externalRecordingContext(t)
		c.cache.maxTexDim = 4
		c.cache.budget = 1
		err := c.PreuploadExternalImage(1, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 5, Height: 5}, scene.ColorSpaceSRGB)
		if !errors.Is(err, ErrExternalImageNeedsFallback) || len(d.uploads) != 0 || c.Stats().ImagesCached != 0 {
			t.Fatalf("error=%v uploads=%d stats=%+v", err, len(d.uploads), c.Stats())
		}
	})
	t.Run("partial_upload", func(t *testing.T) {
		c, d := externalRecordingContext(t)
		c.cache.maxTexDim = 4
		d.failAt = 2
		err := c.PreuploadExternalImage(1, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 5, Height: 5}, scene.ColorSpaceSRGB)
		if err == nil || c.HasCachedImage(1, 1) || c.Stats().ImagesCached != 0 {
			t.Fatalf("error=%v cached=%v stats=%+v", err, c.HasCachedImage(1, 1), c.Stats())
		}
	})
	t.Run("whole_upload", func(t *testing.T) {
		c, d := externalRecordingContext(t)
		d.failAt = 1
		err := c.PreuploadExternalImage(1, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 4, Height: 4}, scene.ColorSpaceSRGB)
		if err == nil || c.HasCachedImage(1, 1) || c.Stats().ImagesCached != 0 {
			t.Fatalf("error=%v cached=%v stats=%+v", err, c.HasCachedImage(1, 1), c.Stats())
		}
	})
}
