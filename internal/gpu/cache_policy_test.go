package gpu

import (
	"image"
	"image/color"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

func recordingContext(t *testing.T) (*Context, *webgputest.Device) {
	t.Helper()
	return recordingContextWithQuota(t, NewAbandonedQuota())
}

func recordingContextWithQuota(t *testing.T, quota *AbandonedQuota) (*Context, *webgputest.Device) {
	t.Helper()
	d := webgputest.New()
	d.Strict = true
	c, err := NewContextWithQuota(d, quota)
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

func (c *Context) setDeviceForTest(d webgpu.Device) {
	if d == nil {
		c.draw = nil
		c.surface = nil
		return
	}
	c.draw = d
	c.surface = d
}

func prepareFrame(t *testing.T, c *Context, frame *scene.Scene, raster scene.GlyphRasterizer) {
	t.Helper()
	if err := c.prepare(frame, raster, frame.Width, frame.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceAtlasGrowth(t *testing.T) {
	c, d := recordingContext(t)
	c.atlas.initial, c.atlas.max = 16, 64
	raster := newFakeRaster()
	frame := gridScene(raster, 0, 20)
	prepareFrame(t, c, frame, raster)
	var copies []webgputest.Call
	for _, call := range d.Calls {
		if call.Method == "CopyTextureToTexture" {
			copies = append(copies, call)
		}
	}
	if len(copies) != 2 {
		t.Fatalf("growth issued %d texture copies, want 2", len(copies))
	}
	for i, call := range copies {
		width := uint64(16 << i)
		if call.Arguments[2] != width || call.Arguments[3] != width {
			t.Errorf("copy %d extent %v", i, call.Arguments[2:])
		}
	}
	if copies[0].Arguments[1] != copies[1].Arguments[0] || copies[1].Arguments[1] != uint64(c.atlas.texture) {
		t.Error("copies do not connect the three generations")
	}
	if s := c.Stats(); s.AtlasGrowths != 2 || s.AtlasSize != 64 || s.AtlasResets != 0 || s.AtlasEvictions != 0 || s.GlyphUploads != 20 {
		t.Fatalf("growth: %+v", s)
	}
	prepareFrame(t, c, frame, raster)
	if c.Stats().GlyphUploads != 20 {
		t.Fatal("cache miss after growth")
	}
}

func TestDeviceAtlasEvictsLeastRecentlyUsed(t *testing.T) {
	c, _ := recordingContext(t)
	c.atlas.initial, c.atlas.max = 32, 32 // nine 9x9 cells; an eviction keeps at most six
	f := newFakeRaster()
	all := ids(0, 9)
	prepareFrame(t, c, listScene(f, all...), f)
	s0 := c.Stats()
	if s0.GlyphUploads != 9 || s0.AtlasEvictions != 0 {
		t.Fatalf("filling frame: %d uploads, %d evictions", s0.GlyphUploads, s0.AtlasEvictions)
	}

	// Glyph 20 is new and comes first, so the full atlas stops the frame
	// before it reaches glyphs 6-8. They are kept anyway, moved on the GPU
	// with three of the older glyphs, and not uploaded again.
	w1, w2 := []uint32{20, 6, 7, 8}, []uint32{21, 6, 7, 8}
	prepareFrame(t, c, listScene(f, w1...), f)
	s1 := c.Stats()
	if s1.AtlasEvictions != 1 || s1.AtlasResets != 0 || s1.GlyphEvictions != 3 || s1.GlyphUploads-s0.GlyphUploads != 1 {
		t.Fatalf("eviction frame: %d evictions, %d resets, %d glyphs evicted, %d uploads; want 1, 0, 3, 1",
			s1.AtlasEvictions, s1.AtlasResets, s1.GlyphEvictions, s1.GlyphUploads-s0.GlyphUploads)
	}
	kept := 0
	for _, id := range ids(0, 6) {
		if _, ok := c.atlas.entries[key(id)]; ok {
			kept++
		}
	}
	if kept != 3 {
		t.Errorf("%d of the older glyphs kept, want 3", kept)
	}
	// Reusing the kept older glyphs must not upload them again.
	older := []uint32{0, 1, 2}
	prepareFrame(t, c, listScene(f, older...), f)

	// Glyph 21 goes into the free space without another eviction.
	prepareFrame(t, c, listScene(f, w2...), f)
	s2 := c.Stats()
	if s2.AtlasEvictions != 1 || s2.GlyphUploads-s1.GlyphUploads != 1 {
		t.Fatalf("after glyph 21: %d evictions, %d uploads; want 1, 1", s2.AtlasEvictions, s2.GlyphUploads-s1.GlyphUploads)
	}
	// The working set now fits: alternating frames neither rasterize nor
	// upload anything.
	calls := f.total()
	for i := 0; i < 6; i++ {
		w := w1
		if i%2 == 1 {
			w = w2
		}
		prepareFrame(t, c, listScene(f, w...), f)
	}
	if s3 := c.Stats(); s3.GlyphUploads != s2.GlyphUploads || s3.AtlasEvictions != 1 || f.total() != calls {
		t.Errorf("steady state: %d uploads, %d evictions, %d rasterizations",
			s3.GlyphUploads-s2.GlyphUploads, s3.AtlasEvictions-1, f.total()-calls)
	}
}

func TestDeviceAtlasScrollingUploadsOnlyNewGlyphs(t *testing.T) {
	c, _ := recordingContext(t)
	c.atlas.initial, c.atlas.max = 32, 32 // nine 9x9 cells
	f := newFakeRaster()
	const window = 4
	// Scroll through 30 distinct glyphs, one per frame: the atlas fills every
	// few frames, but each frame uploads only the glyph that scrolled in.
	prev := c.Stats()
	top := uint32(100)
	for ; top < 130; top++ {
		w := ids(top, top+window)
		prepareFrame(t, c, listScene(f, w...), f)
		s := c.Stats()
		want := uint64(1)
		if top == 100 {
			want = window
		}
		if got := s.GlyphUploads - prev.GlyphUploads; got != want {
			t.Errorf("top %d: %d uploads, want %d", top, got, want)
		}
		prev = s
	}
	if prev.AtlasEvictions < 5 || prev.AtlasResets != 0 {
		t.Errorf("%d evictions and %d resets, want at least 5 and 0", prev.AtlasEvictions, prev.AtlasResets)
	}
	// Scrolling back finds the glyphs that just scrolled out still cached.
	for back := uint32(1); back <= 2; back++ {
		w := ids(top-1-back, top-1-back+window)
		prepareFrame(t, c, listScene(f, w...), f)
	}
	if s := c.Stats(); s.GlyphUploads != prev.GlyphUploads {
		t.Errorf("scrolling back uploaded %d glyphs", s.GlyphUploads-prev.GlyphUploads)
	}
}

func TestDeviceAtlasResetsWhenEvictionIsNotEnough(t *testing.T) {
	c, _ := recordingContext(t)
	c.atlas.initial, c.atlas.max = 16, 32 // 32x32 holds nine 9x9 cells
	f := newFakeRaster()
	a, b := gridScene(f, 0, 9), gridScene(f, 20, 29)
	prepareFrame(t, c, a, f)
	s0 := c.Stats()
	if s0.AtlasEvictions != 0 || s0.AtlasResets != 0 || s0.AtlasSize != 32 {
		t.Fatalf("after frame 1: %d evictions, %d resets, size %d", s0.AtlasEvictions, s0.AtlasResets, s0.AtlasSize)
	}
	// Nine new glyphs need the whole atlas, more than an eviction frees: the
	// atlas is cleared and rebuilt from this frame's glyphs.
	prepareFrame(t, c, b, f)
	s1 := c.Stats()
	if s1.AtlasEvictions != 1 || s1.AtlasResets != 1 || s1.AtlasSize != 32 {
		t.Fatalf("after frame 2: %d evictions, %d resets, size %d; want 1, 1, 32", s1.AtlasEvictions, s1.AtlasResets, s1.AtlasSize)
	}
	// The eviction dropped three of nine glyphs; the reset dropped the six
	// kept ones and the three of this frame placed before it.
	if s1.GlyphEvictions != 3+9 {
		t.Errorf("glyphs evicted %d, want 12", s1.GlyphEvictions)
	}

	// One frame that cannot fit even in an empty maximum-size atlas fails...
	if err := c.prepare(gridScene(f, 40, 50), f, 64, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
		t.Fatal("frame with 10 glyphs fit in a 9-glyph atlas")
	}
	// ...and the Context stays usable.
	prepareFrame(t, c, a, f)
}
func TestDeviceImageCacheEviction(t *testing.T) {
	c, _ := recordingContext(t)
	const size = 16 * 16 * 4
	c.cache.budget = 2 * size
	colors := map[uint64]color.RGBA{1: rgba(red), 2: rgba(green), 3: rgba(blue)}
	img := func(key uint64) scene.Image {
		return scene.Image{Bounds: scene.Rect{X: float32(key) * 16, W: 16, H: 16}, Src: solidImage(16, 16, colors[key]), Key: key, Opacity: 1}
	}
	cached := func(keys ...uint64) {
		t.Helper()
		if len(c.cache.entries) != len(keys) {
			t.Errorf("cached %d textures, want keys %v", len(c.cache.entries), keys)
		}
		for _, k := range keys {
			if c.cache.entries[k] == nil {
				t.Errorf("key %d not cached, want keys %v", k, keys)
			}
		}
	}
	s0 := c.Stats()
	prepareFrame(t, c, imageScene(img(1)), nil)
	prepareFrame(t, c, imageScene(img(2)), nil)
	cached(1, 2)
	prepareFrame(t, c, imageScene(img(3)), nil) // over budget: least recently used key 1 goes
	cached(2, 3)
	prepareFrame(t, c, imageScene(img(1)), nil) // uploaded again; key 2 goes
	cached(3, 1)
	// One frame may exceed the budget; nothing it draws is evicted or uploaded twice.
	prepareFrame(t, c, imageScene(img(1), img(2), img(3)), nil)
	cached(1, 2, 3)
	s := c.Stats()
	if s.ImageUploads-s0.ImageUploads != 5 || s.ImageEvictions-s0.ImageEvictions != 2 || s.ImageCacheBytes != 3*size {
		t.Errorf("uploads %d evictions %d cache bytes %d, want 5, 2, %d",
			s.ImageUploads-s0.ImageUploads, s.ImageEvictions-s0.ImageEvictions, s.ImageCacheBytes, 3*size)
	}
	prepareFrame(t, c, imageScene(img(3)), nil) // back within budget: key 1 goes
	cached(2, 3)

	// Textures not drawn for more than maxIdle frames are released.
	c.cache.budget, c.cache.maxIdle = imageCacheBudget, 2
	empty := imageScene()
	prepareFrame(t, c, empty, nil) // key 2 idle for 2 frames, key 3 for 1
	cached(2, 3)
	prepareFrame(t, c, empty, nil)
	cached(3)
	prepareFrame(t, c, empty, nil)
	cached()
	if s := c.Stats(); s.ImagesCached != 0 || s.ImageCacheBytes != 0 {
		t.Errorf("after idle frames: %d cached, %d bytes", s.ImagesCached, s.ImageCacheBytes)
	}

	// Consecutive error frames that upload a new valid image before hitting an
	// oversized image must still enforce the LRU image budget on healthy exits.
	c.cache.budget = 2 * size
	for k := uint64(10); k < 16; k++ {
		bad := scene.Image{Bounds: scene.Rect{W: 16, H: 16}, Src: solidImage(maxSourceImageDim+1, 1, rgba(red)), Key: k + 100, Opacity: 1}
		valid := scene.Image{Bounds: scene.Rect{W: 16, H: 16}, Src: solidImage(16, 16, rgba(red)), Key: k, Opacity: 1}
		if err := c.prepare(imageScene(valid, bad), nil, 64, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
			t.Fatalf("error frame k=%d unexpectedly succeeded", k)
		}
		if got := c.Stats().ImageCacheBytes; got > uint64(2*size) {
			t.Fatalf("error frame k=%d leaked image cache beyond budget: bytes=%d > %d", k, got, 2*size)
		}
	}
}

func TestDeviceMaskPageBudget(t *testing.T) {
	c, _ := recordingContext(t)
	c.maskCache.budget, c.maskCache.max = 1, 2
	dot := image.NewAlpha(image.Rect(0, 0, 1, 1))
	dot.Pix[0] = 255
	keys := func(from, to int) *scene.Scene {
		sc := maskScene()
		for k := from; k < to; k++ {
			sc.AddMask(scene.Mask{X: float32(k % 64), Y: float32(k / 64 % 64), Src: dot, Key: uint64(k), Color: white})
		}
		return sc
	}
	var last Stats
	frame := func(step string, sc *scene.Scene, uploads uint64, pages, cached int) {
		t.Helper()
		prepareFrame(t, c, sc, nil)
		s := c.Stats()
		if s.MaskUploads-last.MaskUploads != uploads || s.MaskPages != pages || s.MasksCached != cached {
			t.Errorf("%s: %d uploads, %d pages, %d cached; want %d, %d, %d", step, s.MaskUploads-last.MaskUploads, s.MaskPages, s.MasksCached, uploads, pages, cached)
		}
		last = s
	}
	const n = maskPageSlots
	frame("full page", keys(0, n), n, 1, n)
	// No free slot: a second page; afterwards the four least recently used
	// masks make room in the first.
	frame("new masks", keys(n, n+4), 4, 2, n)
	if c.maskCache.entries[3] != nil || c.maskCache.entries[4] == nil {
		t.Error("evicted other than the least recently used masks")
	}
	// The evicted masks come back into the freed slots, without evicting
	// masks drawn later in the frame.
	frame("old masks", keys(0, n+1), 4, 2, n+1)
	// The second page goes once its mask is not drawn.
	frame("one mask", keys(0, 1), 0, 1, n-1)
	// More masks than max pages hold fail the frame.
	c.maskCache.max = 1
	if err := c.prepare(keys(0, maskPageSlots+1), nil, 64, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
		t.Error("masks beyond max pages: no error")
	}
	// Context remains usable under unchanged max=1 when a subsequent scene draws
	// a valid fresh mask: historical masks must be reclaimed cleanly.
	prepareFrame(t, c, keys(maskPageSlots+10, maskPageSlots+11), nil)
	// Masks not drawn for more than maxIdle frames are released.
	c.maskCache.max, c.maskCache.maxIdle = 2, 1
	prepareFrame(t, c, maskScene(), nil)
	prepareFrame(t, c, maskScene(), nil)
	if s := c.Stats(); s.MasksCached != 0 {
		t.Errorf("%d masks cached after idle frames", s.MasksCached)
	}
}
