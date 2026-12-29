package gpu

import (
	"errors"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

func makeCheckerPattern(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			a := uint8(255)
			if (x/7+y/5)%3 == 0 {
				a = 128
			}
			r := uint8((x*13 + y*5) % 256)
			g := uint8((x*7 + y*19) % 256)
			b := uint8((x*23 + y*11) % 256)
			pm := func(v uint8) uint8 { return uint8((int(v)*int(a) + 127) / 255) }
			img.SetRGBA(x, y, color.RGBA{R: pm(r), G: pm(g), B: pm(b), A: a})
		}
	}
	return img
}

func recordingContextWithMaxTex(t *testing.T, maxTex uint32) (*Context, *webgputest.Device) {
	t.Helper()
	d := webgputest.New()
	d.Strict = true
	d.MaxTextureDimension2D = maxTex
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

func TestValidateSourceImageBudgetsAndOverflow(t *testing.T) {
	const desktopMax = int64(256 << 20)
	const wasmMax = int64(128 << 20)

	cases := []struct {
		name     string
		src      *image.RGBA
		maxBytes int64
		wantErr  bool
	}{
		{name: "empty_zero", src: &image.RGBA{Rect: image.Rect(0, 0, 0, 10)}, maxBytes: desktopMax, wantErr: false},
		{name: "desktop_max_dim_thin", src: image.NewRGBA(image.Rect(0, 0, maxSourceImageDim, 1)), maxBytes: desktopMax, wantErr: false},
		{name: "over_max_dim_width", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim+1, 1), Stride: (maxSourceImageDim + 1) * 4}, maxBytes: desktopMax, wantErr: true},
		{name: "over_max_dim_height", src: &image.RGBA{Rect: image.Rect(0, 0, 1, maxSourceImageDim+1), Stride: 4}, maxBytes: desktopMax, wantErr: true},
		{name: "desktop_256mib_over_by_one_row", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, 2049), Stride: maxSourceImageDim * 4}, maxBytes: desktopMax, wantErr: true},
		{name: "wasm_128mib_over_by_one_row", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, 1025), Stride: maxSourceImageDim * 4}, maxBytes: wasmMax, wantErr: true},
		{name: "32767x32767_int64_no_wrap", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, maxSourceImageDim), Stride: maxSourceImageDim * 4}, maxBytes: desktopMax, wantErr: true},
		{name: "hostile_stride_overflow", src: &image.RGBA{Rect: image.Rect(0, 0, 2, 2), Stride: math.MaxInt, Pix: make([]byte, 16)}, maxBytes: desktopMax, wantErr: true},
		{name: "short_stride", src: &image.RGBA{Rect: image.Rect(0, 0, 4, 2), Stride: 8, Pix: make([]byte, 64)}, maxBytes: desktopMax, wantErr: true},
		{name: "truncated_pix", src: &image.RGBA{Rect: image.Rect(0, 0, 4, 2), Stride: 16, Pix: make([]byte, 20)}, maxBytes: desktopMax, wantErr: true},
		{name: "subimage_valid", src: image.NewRGBA(image.Rect(0, 0, 8, 8)).SubImage(image.Rect(2, 2, 6, 6)).(*image.RGBA), maxBytes: desktopMax, wantErr: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateSourceImage(1, tc.src, tc.maxBytes)
			if tc.wantErr && !errors.Is(err, ErrSceneContent) {
				t.Fatalf("err = %v, want ErrSceneContent", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		})
	}

	// Exact boundary acceptance without allocating 256 MiB: test RenderImage rejects
	// 32767x32767 and >maxSourceImageBytes via ErrSceneContent with a healthy device.
	c, d := recordingContext(t)
	for _, rect := range []image.Rectangle{
		image.Rect(0, 0, maxSourceImageDim, maxSourceImageDim),
		image.Rect(0, 0, maxSourceImageDim, 2049),
	} {
		sc := imageScene(scene.Image{
			Bounds:  scene.Rect{W: 32, H: 32},
			Src:     &image.RGBA{Rect: rect, Stride: rect.Dx() * 4},
			Key:     777,
			Opacity: 1,
		})
		if _, err := c.RenderImage(sc, nil); !errors.Is(err, ErrSceneContent) {
			t.Fatalf("rect %v: err = %v, want ErrSceneContent", rect, err)
		}
	}
	if d.Fault() != nil {
		t.Fatalf("content error poisoned device: %v", d.Fault())
	}
}

func TestTiledImageFastPathVisibleCullLRUAndLifecycle(t *testing.T) {
	c, d := recordingContextWithMaxTex(t, 256)

	// Fast path: <= MaxTextureDimension2D stays single texture, no tiled map allocated.
	small := makeCheckerPattern(256, 128)
	prepareFrame(t, c, imageScene(scene.Image{Bounds: scene.Rect{W: 256, H: 128}, Src: small, Key: 1, Version: 1, Opacity: 1}), nil)
	if c.cache.tiled != nil || c.Stats().ImagesCached != 1 || c.Stats().ImageUploads != 1 {
		t.Fatalf("fast path allocated tiled map or extra uploads: tiled=%v stats=%+v", c.cache.tiled, c.Stats())
	}

	// Device max < 4 cannot fit 1 px gutters on both sides.
	tinyDev, _ := recordingContextWithMaxTex(t, 3)
	tinySc := imageScene(scene.Image{Bounds: scene.Rect{W: 16, H: 4}, Src: makeCheckerPattern(10, 4), Key: 2, Version: 1, Opacity: 1})
	if err := tinyDev.prepare(tinySc, nil, 16, 4, webgpu.TextureFormatRGBA8Unorm); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("maxTex=3 err = %v, want ErrSceneContent", err)
	}

	// Oversized 1020x64 image with maxTex=256 (step=254): 5 columns (ceil(1020/254)=5).
	wide := makeCheckerPattern(1020, 64)
	s0 := c.Stats()
	// Viewport shows only [0, 200) -> only tile 0 is visible and uploaded!
	var vpLeft scene.Scene
	vpLeft.Reset(200, 64, black)
	vpLeft.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1020, H: 64}, Src: wide, Key: 10, Version: 1, Opacity: 1})
	prepareFrame(t, c, &vpLeft, nil)
	s1 := c.Stats()
	if s1.ImageUploads-s0.ImageUploads != 1 {
		t.Fatalf("left viewport uploads = %d, want 1 visible tile", s1.ImageUploads-s0.ImageUploads)
	}
	// Verify tile 0 width is content 254 + 1 px right gutter = 255 <= 256.
	ti := c.cache.tiled[10]
	if ti == nil || len(ti.tiles) != 1 || ti.tiles[0].extent.Width != 255 {
		t.Fatalf("unexpected tile 0 metadata: %+v", ti)
	}

	// Completely offscreen image allocates 0 tiles and 0 uploads.
	var vpOff scene.Scene
	vpOff.Reset(64, 64, black)
	vpOff.AddImage(scene.Image{Bounds: scene.Rect{X: 500, Y: 0, W: 1020, H: 64}, Src: wide, Key: 11, Version: 1, Opacity: 1})
	prepareFrame(t, c, &vpOff, nil)
	if c.cache.tiled[11] != nil || c.Stats().ImageUploads != s1.ImageUploads {
		t.Fatalf("offscreen tiled image uploaded or cached: tiled=%v uploads=%d", c.cache.tiled[11], c.Stats().ImageUploads)
	}

	// Cache hit with Src == nil succeeds when visible tile is cached.
	var vpLeftNoSrc scene.Scene
	vpLeftNoSrc.Reset(200, 64, black)
	vpLeftNoSrc.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1020, H: 64}, Key: 10, Version: 1, Opacity: 1})
	prepareFrame(t, c, &vpLeftNoSrc, nil)
	if c.Stats().ImageUploads != s1.ImageUploads {
		t.Fatalf("cached tile hit uploaded again: %d -> %d", s1.ImageUploads, c.Stats().ImageUploads)
	}

	// Pan to middle tile (x shifted -300 -> shows [300, 500), inside tile 1 [254, 508)).
	var vpMid scene.Scene
	vpMid.Reset(200, 64, black)
	vpMid.AddImage(scene.Image{Bounds: scene.Rect{X: -300, Y: 0, W: 1020, H: 64}, Src: wide, Key: 10, Version: 1, Opacity: 1})
	prepareFrame(t, c, &vpMid, nil)
	s2 := c.Stats()
	if s2.ImageUploads-s1.ImageUploads != 1 || len(ti.tiles) != 2 || ti.tiles[1].extent.Width != 256 {
		t.Fatalf("pan to middle tile: uploads=%d len=%d tile1=%+v", s2.ImageUploads-s1.ImageUploads, len(ti.tiles), ti.tiles[1])
	}

	// Shrink cache budget so only 1 tile fits: drawing tile 1 evicts tile 0 independently
	// without evicting the tiledImage entry or tile 1.
	tile1Bytes := ti.tiles[1].bytes
	c.cache.budget = tile1Bytes
	var vpMidNoSrc scene.Scene
	vpMidNoSrc.Reset(200, 64, black)
	vpMidNoSrc.AddImage(scene.Image{Bounds: scene.Rect{X: -300, Y: 0, W: 1020, H: 64}, Key: 10, Version: 1, Opacity: 1})
	prepareFrame(t, c, &vpMidNoSrc, nil)
	if ti.tiles[0] != nil || ti.tiles[1] == nil || c.cache.entries[1] != nil {
		t.Fatalf("independent tile LRU failed: tile0=%v tile1=%v small=%v", ti.tiles[0], ti.tiles[1], c.cache.entries[1])
	}

	// Requesting evicted tile 0 without Src fails cleanly with ErrSceneContent.
	if err := c.prepare(&vpLeftNoSrc, nil, 200, 64, webgpu.TextureFormatRGBA8Unorm); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("evicted tile with nil Src err = %v, want ErrSceneContent", err)
	}

	// Update() version 2 reuses matching tile 1 texture handle with zero extra texture creation.
	c.cache.budget = imageCacheBudget
	oldTex := ti.tiles[1].texture
	wideV2 := makeCheckerPattern(1020, 64)
	var vpMidV2 scene.Scene
	vpMidV2.Reset(200, 64, black)
	vpMidV2.AddImage(scene.Image{Bounds: scene.Rect{X: -300, Y: 0, W: 1020, H: 64}, Src: wideV2, Key: 10, Version: 2, Opacity: 1})
	prepareFrame(t, c, &vpMidV2, nil)
	ti2 := c.cache.tiled[10]
	if ti2 == nil || ti2.version != 2 || ti2.tiles[1] == nil || ti2.tiles[1].texture != oldTex {
		t.Fatalf("Update() did not reuse tile 1 texture: ti2=%+v oldTex=%d", ti2, oldTex)
	}

	// Switching key 10 from tiled back to a small whole image cleans up tiled entries.
	prepareFrame(t, c, imageScene(scene.Image{Bounds: scene.Rect{W: 32, H: 32}, Src: makeCheckerPattern(32, 32), Key: 10, Version: 3, Opacity: 1}), nil)
	if c.cache.tiled[10] != nil || c.cache.entries[10] == nil {
		t.Fatalf("tiled->whole switch leaked tiled entry: tiled=%v whole=%v", c.cache.tiled[10], c.cache.entries[10])
	}

	// ReleaseImages clears both tiled and whole-image entries cleanly.
	var vpAgain scene.Scene
	vpAgain.Reset(500, 64, black)
	vpAgain.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1020, H: 64}, Src: wideV2, Key: 10, Version: 4, Opacity: 1})
	prepareFrame(t, c, &vpAgain, nil)
	if c.cache.tiled[10] == nil || len(c.cache.tiled[10].tiles) == 0 {
		t.Fatal("expected key 10 tiled again")
	}
	c.ReleaseImages([]uint64{10})
	if c.Stats().ImagesCached != 0 || c.Stats().ImageCacheBytes != 0 || len(c.cache.tiled) != 0 {
		t.Fatalf("ReleaseImages leaked resources: stats=%+v tiled=%d", c.Stats(), len(c.cache.tiled))
	}
	if len(d.Violations) > 0 {
		t.Fatalf("strict webgputest violations: %v", d.Violations)
	}
}

func TestTiledImagePlanInlineCapAndSlowPath(t *testing.T) {
	// Exercise exact inline cap (16 tiles) and cap+1 (17 tiles) so both the
	// stack fast path and slice growth slow path execute and stay within limit.
	c, _ := recordingContextWithMaxTex(t, 256) // step=254
	for _, tc := range []struct {
		name      string
		srcW      int
		wantTiles int
	}{
		{name: "exact_cap_16", srcW: 16 * 254, wantTiles: 16},
		{name: "cap_plus_1_17", srcW: 16*254 + 1, wantTiles: 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := image.NewRGBA(image.Rect(0, 0, tc.srcW, 8))
			var sc scene.Scene
			sc.Reset(4096, 16, black)
			sc.AddImage(scene.Image{Bounds: scene.Rect{W: 4096, H: 8}, Src: src, Key: uint64(tc.srcW), Version: 1, Opacity: 1})
			before := c.Stats().ImageUploads
			prepareFrame(t, c, &sc, nil)
			if got := int(c.Stats().ImageUploads - before); got != tc.wantTiles {
				t.Fatalf("uploaded %d tiles, want %d", got, tc.wantTiles)
			}
			c.ReleaseImages([]uint64{uint64(tc.srcW)})
		})
	}
}

func TestTiledImageCrossTileRadiiDepthLimit(t *testing.T) {
	c, _ := recordingContextWithMaxTex(t, 64) // step=62 so radii=60 spans? use radii=64 > 62
	src := makeCheckerPattern(600, 128)
	var sc scene.Scene
	sc.Reset(600, 128, black)
	// Build a maximal 32-deep non-trivial rounded clip chain whose corners are
	// not culled around the tiled image bounds.
	for i := range scene.MaxClipMaskDepth {
		sc.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 600, H: 128}, scene.UniformRadii(float32(30+i%4)))
	}
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{W: 600, H: 128},
		Src:     src,
		Key:     55,
		Version: 1,
		Radii:   scene.UniformRadii(64),
		Opacity: 1,
	})
	for range scene.MaxClipMaskDepth {
		sc.PopClip()
	}
	oldSkip := disableClipSkip
	disableClipSkip = true
	t.Cleanup(func() { disableClipSkip = oldSkip })
	if err := c.prepare(&sc, nil, 600, 128, webgpu.TextureFormatRGBA8Unorm); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("32-deep clip + cross-tile radii err = %v, want ErrSceneContent", err)
	}
	if c.cache.tiled[55] != nil {
		t.Fatal("failed cross-tile radii left empty tiledImage entry")
	}
}

func TestTiledImageCrossTileRadiiClipMaskAndUnbatched(t *testing.T) {
	c, _ := recordingContextWithMaxTex(t, 256)
	src := makeCheckerPattern(600, 128)
	var sc scene.Scene
	sc.Reset(600, 128, black)
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{W: 600, H: 128},
		Src:     src,
		Key:     66,
		Version: 1,
		Radii:   scene.UniformRadii(64), // spans corner tile (254x128) -> wait, 64 <= 128; make radius > 254? Use maxTex=64!
		Opacity: 1,
	})
	// Use maxTex=64 (step=62) so Radii=64 exceeds corner tile width=62.
	c.cache.maxTexDim = 64
	old := disableBatching
	disableBatching = true
	t.Cleanup(func() { disableBatching = old })
	prepareFrame(t, c, &sc, nil)
	if len(c.clipMasks) != 1 {
		t.Fatalf("cross-tile rounded image produced %d clip masks, want 1 shared mask", len(c.clipMasks))
	}
	// Ensure unbatched path emitted scissor ranges and restored scissor.
	hasScissor := false
	for _, r := range c.ranges {
		if r.kind == cmdScissor {
			hasScissor = true
			break
		}
	}
	if !hasScissor {
		t.Fatal("unbatched tiled draw emitted no cmdScissor ranges")
	}
}

func TestTiledImageAffineVisibleFiltering(t *testing.T) {
	c, _ := recordingContextWithMaxTex(t, 256)
	src := makeCheckerPattern(600, 200)
	var sc scene.Scene
	sc.Reset(300, 300, black)
	sc.AddImage(scene.Image{
		Bounds:    scene.Rect{X: 10, Y: 10, W: 600, H: 200},
		Src:       src,
		Key:       77,
		Version:   1,
		Affine:    [4]float32{0.8, -0.6, 0.6, 0.8},
		HasAffine: true,
		Opacity:   1,
	})
	prepareFrame(t, c, &sc, nil)
	if c.Stats().ImageUploads == 0 || c.Stats().ImageUploads >= 3 {
		t.Fatalf("expected affine visible tile culling to upload subset of 3 tiles, got %d", c.Stats().ImageUploads)
	}
}
