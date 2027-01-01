package gpu

import (
	"errors"
	"image"
	"testing"
	"time"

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
	// failTextureAt fails the n-th (one-based) CreateTexture call with a zero
	// handle; zero disables the injection.
	failTextureAt int
	textures      int
}

func (d *externalUploadDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	d.textures++
	if d.failTextureAt > 0 && d.textures == d.failTextureAt {
		return 0
	}
	return d.Device.CreateTexture(desc)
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

func TestPreuploadExternalImageNilAndClosedContext(t *testing.T) {
	var nilCtx *Context
	if err := nilCtx.PreuploadExternalImage(1, 1, webgpu.ExternalBitmapInfo{Bitmap: 5, Width: 4, Height: 4}, scene.ColorSpaceSRGB); !errors.Is(err, ErrClosed) {
		t.Fatalf("nil Context PreuploadExternalImage err = %v, want ErrClosed", err)
	}
	if nilCtx.HasCachedImage(1, 1) {
		t.Fatal("nil Context HasCachedImage = true, want false")
	}

	c, d := externalRecordingContext(t)
	if err := c.PreuploadExternalImage(1, 1, webgpu.ExternalBitmapInfo{Bitmap: 10, Width: 4, Height: 4}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if !c.HasCachedImage(1, 1) {
		t.Fatal("expected cached image before Close")
	}
	c.Close()
	if c.HasCachedImage(1, 1) {
		t.Fatal("closed Context HasCachedImage = true, want false")
	}
	releasedBefore := len(d.released)
	err := c.PreuploadExternalImage(1, 2, webgpu.ExternalBitmapInfo{Bitmap: 42, Width: 4, Height: 4}, scene.ColorSpaceSRGB)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("closed Context PreuploadExternalImage err = %v, want ErrClosed", err)
	}
	if got := len(d.released) - releasedBefore; got != 1 || d.released[len(d.released)-1] != 42 {
		t.Fatalf("closed Context released = %v (delta %d), want bitmap 42 released once", d.released, got)
	}

	plainCtx, _ := recordingContext(t)
	plainCtx.Close()
	if err := plainCtx.PreuploadExternalImage(1, 2, webgpu.ExternalBitmapInfo{Bitmap: 43, Width: 4, Height: 4}, scene.ColorSpaceSRGB); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed non-uploader Context err = %v, want ErrClosed", err)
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

func TestPreuploadExternalImageTileZeroCreateFailureDoesNotLeakEmptySet(t *testing.T) {
	c, d := externalRecordingContext(t)
	c.cache.maxTexDim = 4
	d.failTextureAt = 1
	err := c.PreuploadExternalImage(5, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 5, Height: 5}, scene.ColorSpaceSRGB)
	if err == nil {
		t.Fatal("tile 0 creation failure succeeded")
	}
	if c.cache.tiled[5] != nil {
		t.Fatalf("empty tiled set stayed linked: %+v", c.cache.tiled[5])
	}
	done := make(chan struct{})
	go func() {
		c.ReleaseImages([]uint64{5})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ReleaseImages did not terminate")
	}
	if c.HasCachedImage(5, 1) {
		t.Fatal("failed image is cached")
	}
}

func TestPreuploadExternalImageWholeToTiledSameVersionWithoutFrameAdvance(t *testing.T) {
	c, d := externalRecordingContext(t)
	c.cache.maxTexDim = 16
	if err := c.PreuploadExternalImage(3, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 8, Height: 8}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if err := c.PreuploadExternalImage(3, 1, webgpu.ExternalBitmapInfo{Bitmap: 2, Width: 30, Height: 30}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.cache.entries[3] != nil {
		t.Fatalf("stale whole image shadows the tiled set: %+v", c.cache.entries[3])
	}
	if ti := c.findTiledVersion(3, 1); ti == nil || len(ti.tiles) != 9 || c.cache.tiled[3].next != nil {
		t.Fatalf("tiled sets = %+v", c.cache.tiled[3])
	}
	// And back: tiled -> whole must drop the tiled set.
	if err := c.PreuploadExternalImage(3, 1, webgpu.ExternalBitmapInfo{Bitmap: 3, Width: 8, Height: 8}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.cache.tiled[3] != nil || c.cache.entries[3] == nil || c.cache.entries[3].next != nil {
		t.Fatalf("tiled->whole left stale state: tiled=%+v whole=%+v", c.cache.tiled[3], c.cache.entries[3])
	}
	if len(d.released) != 3 {
		t.Fatalf("released = %v", d.released)
	}
}

func TestPreuploadExternalImageTiledVersionReuseWithoutFrameAdvance(t *testing.T) {
	c, d := externalRecordingContext(t)
	c.cache.maxTexDim = 16
	info := webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 30, Height: 30}
	if err := c.PreuploadExternalImage(4, 1, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	v1 := c.findTiledVersion(4, 1)
	tiles := map[int]webgpu.Texture{}
	for i, e := range v1.tiles {
		tiles[i] = e.texture
	}
	created := d.textures
	info.Bitmap = 2
	if err := c.PreuploadExternalImage(4, 2, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if d.textures != created {
		t.Fatalf("tiled v2 created %d new textures instead of reusing v1 tiles", d.textures-created)
	}
	v2 := c.findTiledVersion(4, 2)
	if v2 == nil || len(v2.tiles) != 9 || c.findTiledVersion(4, 1) != nil || c.cache.tiled[4].next != nil {
		t.Fatalf("tiled sets after v2 = %+v", c.cache.tiled[4])
	}
	for i, e := range v2.tiles {
		if e.texture != tiles[i] || e.version != 2 {
			t.Errorf("tile %d texture %d version %d, want reused %d version 2", i, e.texture, e.version, tiles[i])
		}
	}
}

func TestPreuploadExternalImageWholeDoesNotLeaveDuplicateVersion(t *testing.T) {
	c, _ := externalRecordingContext(t)
	if err := c.PreuploadExternalImage(6, 1, webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 4, Height: 4}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	// A CPU entry of version 2 is linked behind the external v1 entry.
	cpu, err := c.makeImage(6, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, -1, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	cpu.version = 2
	if err := c.PreuploadExternalImage(6, 2, webgpu.ExternalBitmapInfo{Bitmap: 2, Width: 4, Height: 4}, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	count := 0
	for e := c.cache.entries[6]; e != nil; e = e.next {
		if e.version == 2 {
			count++
			if !e.externalUploadable {
				t.Error("version 2 entry is not external uploadable")
			}
		}
	}
	if count != 1 {
		t.Fatalf("version 2 entries = %d, want 1", count)
	}
}

func TestPreuploadExternalImageWholeExactReuseAndCreateFailure(t *testing.T) {
	c, d := externalRecordingContext(t)
	info := webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 4, Height: 4}
	if err := c.PreuploadExternalImage(8, 1, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	first := c.cache.entries[8]
	created := d.textures
	info.Bitmap = 2
	if err := c.PreuploadExternalImage(8, 1, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.cache.entries[8] != first || c.cache.entries[8].next != nil || d.textures != created {
		t.Fatalf("same (key, version) and extent was not overwritten in place: entry=%p first=%p textures=%d->%d", c.cache.entries[8], first, created, d.textures)
	}
	d.failTextureAt = d.textures + 1
	if err := c.PreuploadExternalImage(9, 1, webgpu.ExternalBitmapInfo{Bitmap: 3, Width: 4, Height: 4}, scene.ColorSpaceSRGB); err == nil {
		t.Fatal("whole texture creation failure succeeded")
	}
	if c.HasCachedImage(9, 1) {
		t.Fatal("failed whole image is cached")
	}
}

func TestPreuploadExternalImageTiledEvictsSupersededSets(t *testing.T) {
	c, d := externalRecordingContext(t)
	c.cache.maxTexDim = 16
	info := webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 30, Height: 30}
	if err := c.PreuploadExternalImage(10, 1, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	// A second, stray tiled set of the same key with one tile.
	stray := &tiledImage{key: 10, version: 7, srcW: 30, srcH: 30, step: 14, cols: 3, rows: 3, tiles: map[int]*imageEntry{}}
	c.linkTiled(stray)
	extent := webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}
	tile, err := c.makeImage(10, extent, 0, stray, true)
	if err != nil {
		t.Fatal(err)
	}
	stray.tiles[0] = tile
	strayBytes := c.cache.bytes

	// Different geometry: some tiles keep their extent (reused), the rest are
	// recreated; every older set disappears without advancing the frame.
	info.Bitmap, info.Width, info.Height = 2, 20, 20
	if err := c.PreuploadExternalImage(10, 2, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	head := c.cache.tiled[10]
	if head == nil || head.next != nil || head.version != 2 || len(head.tiles) != 4 {
		t.Fatalf("tiled sets after v2 = %+v", head)
	}
	if c.cache.bytes >= strayBytes {
		t.Fatalf("superseded tiles were not released: bytes %d -> %d", strayBytes, c.cache.bytes)
	}
	if len(d.Violations) != 0 {
		t.Fatalf("violations: %v", d.Violations)
	}
}

func TestPreuploadExternalImageTiledFailureDiscardsDonorToo(t *testing.T) {
	c, d := externalRecordingContext(t)
	c.cache.maxTexDim = 16
	info := webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 30, Height: 30}
	if err := c.PreuploadExternalImage(12, 1, info, scene.ColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	d.failAt = len(d.uploads) + 2
	info.Bitmap = 2
	if err := c.PreuploadExternalImage(12, 2, info, scene.ColorSpaceSRGB); err == nil {
		t.Fatal("injected tile upload failure succeeded")
	}
	if c.cache.tiled[12] != nil || c.Stats().ImagesCached != 0 {
		t.Fatalf("failed preupload left tiled state: %+v stats=%+v", c.cache.tiled[12], c.Stats())
	}
}

func TestPreuploadExternalImageWholeEvictsSupersededEntries(t *testing.T) {
	small := webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}
	tests := []struct {
		name     string
		external bool // whether the pre-existing entries can be reused in place
		info     webgpu.ExternalBitmapInfo
	}{
		{name: "reused_entry_evicts_the_other", external: true, info: webgpu.ExternalBitmapInfo{Bitmap: 1, Width: 4, Height: 4}},
		{name: "new_entry_evicts_incompatible_old_ones", external: false, info: webgpu.ExternalBitmapInfo{Bitmap: 2, Width: 4, Height: 4}},
		{name: "new_entry_evicts_other_extent", external: true, info: webgpu.ExternalBitmapInfo{Bitmap: 3, Width: 8, Height: 8}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c, d := externalRecordingContext(t)
			for version := uint64(1); version <= 2; version++ {
				e, err := c.makeImage(5, small, -1, nil, test.external)
				if err != nil {
					t.Fatal(err)
				}
				e.version = version
			}
			if err := c.PreuploadExternalImage(5, 9, test.info, scene.ColorSpaceSRGB); err != nil {
				t.Fatal(err)
			}
			head := c.cache.entries[5]
			if head == nil || head.next != nil || head.version != 9 || !head.externalUploadable {
				t.Fatalf("whole entries after preupload = %+v, want exactly one external version 9", head)
			}
			if got := c.Stats().ImagesCached; got != 1 {
				t.Fatalf("ImagesCached = %d, want 1", got)
			}
			if len(d.Violations) != 0 {
				t.Fatalf("violations: %v", d.Violations)
			}
		})
	}
}
