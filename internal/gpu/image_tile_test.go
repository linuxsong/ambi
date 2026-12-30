package gpu

import (
	"errors"
	"image"
	"image/color"
	"math"
	"strings"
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
		name      string
		src       *image.RGBA
		maxBytes  int64
		wantErr   bool
		wantSub   string
		wantEmpty bool
	}{
		{name: "empty_zero", src: &image.RGBA{Rect: image.Rect(0, 0, 0, 10)}, maxBytes: desktopMax, wantEmpty: true},
		{name: "reversed_extreme_rect_empty", src: &image.RGBA{Rect: image.Rectangle{Min: image.Pt(math.MaxInt, 0), Max: image.Pt(math.MinInt, 10)}}, maxBytes: desktopMax, wantEmpty: true},
		{name: "forward_extreme_rect_no_wrap", src: &image.RGBA{Rect: image.Rectangle{Min: image.Pt(math.MinInt, 0), Max: image.Pt(math.MaxInt, 1)}}, maxBytes: desktopMax, wantErr: true, wantSub: "larger than"},
		{name: "desktop_max_dim_thin", src: image.NewRGBA(image.Rect(0, 0, maxSourceImageDim, 1)), maxBytes: desktopMax},
		{name: "over_max_dim_width", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim+1, 1), Stride: (maxSourceImageDim + 1) * 4}, maxBytes: desktopMax, wantErr: true, wantSub: "pixels per side"},
		{name: "over_max_dim_height", src: &image.RGBA{Rect: image.Rect(0, 0, 1, maxSourceImageDim+1), Stride: 4}, maxBytes: desktopMax, wantErr: true, wantSub: "pixels per side"},
		{name: "desktop_256mib_over_by_one_row", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, 2049), Stride: maxSourceImageDim * 4}, maxBytes: desktopMax, wantErr: true, wantSub: "byte limit"},
		{name: "wasm_128mib_over_by_one_row", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, 1025), Stride: maxSourceImageDim * 4}, maxBytes: wasmMax, wantErr: true, wantSub: "byte limit"},
		{name: "32767x32767_int64_no_wrap", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, maxSourceImageDim), Stride: maxSourceImageDim * 4}, maxBytes: desktopMax, wantErr: true, wantSub: "byte limit"},
		{name: "hostile_stride_overflow", src: &image.RGBA{Rect: image.Rect(0, 0, 2, 2), Stride: math.MaxInt, Pix: make([]byte, 16)}, maxBytes: desktopMax, wantErr: true, wantSub: "malformed"},
		{name: "short_stride", src: &image.RGBA{Rect: image.Rect(0, 0, 4, 2), Stride: 8, Pix: make([]byte, 64)}, maxBytes: desktopMax, wantErr: true, wantSub: "malformed"},
		{name: "truncated_pix", src: &image.RGBA{Rect: image.Rect(0, 0, 4, 2), Stride: 16, Pix: make([]byte, 20)}, maxBytes: desktopMax, wantErr: true, wantSub: "malformed"},
		{name: "subimage_valid", src: image.NewRGBA(image.Rect(0, 0, 8, 8)).SubImage(image.Rect(2, 2, 6, 6)).(*image.RGBA), maxBytes: desktopMax},
		// Exact platform maxSourceImageBytes passes budget check and reaches Pix length check.
		{name: "exact_platform_budget_passes_budget_gate", src: &image.RGBA{Rect: image.Rect(0, 0, 16384, int(maxSourceImageBytes/(16384*4))), Stride: 16384 * 4}, maxBytes: maxSourceImageBytes, wantErr: true, wantSub: "malformed"},
		{name: "platform_budget_plus_one_row_rejected", src: &image.RGBA{Rect: image.Rect(0, 0, maxSourceImageDim, int(maxSourceImageBytes/(maxSourceImageDim*4))+1), Stride: maxSourceImageDim * 4}, maxBytes: maxSourceImageBytes, wantErr: true, wantSub: "byte limit"},
	}
	if (^uint(0) >> 63) != 0 {
		// On 64-bit platforms, h==1 with Stride=(1<<32)+4 would truncate uint32(Stride) to 4.
		cases = append(cases, struct {
			name      string
			src       *image.RGBA
			maxBytes  int64
			wantErr   bool
			wantSub   string
			wantEmpty bool
		}{
			name:     "h1_stride_over_uint32_max",
			src:      &image.RGBA{Rect: image.Rect(0, 0, 4, 1), Stride: int((int64(1) << 32) + 4), Pix: make([]byte, 16)},
			maxBytes: desktopMax,
			wantErr:  true,
			wantSub:  "malformed",
		})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := validateSourceImage(1, tc.src, tc.maxBytes)
			if tc.wantErr {
				if !errors.Is(err, ErrSceneContent) {
					t.Fatalf("err = %v, want ErrSceneContent", err)
				}
				if tc.wantSub != "" && !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if tc.wantEmpty && (v.w != 0 || v.h != 0) {
				t.Fatalf("got %dx%d, want empty", v.w, v.h)
			}
		})
	}

	// RenderImage rejects oversized source images via ErrSceneContent without poisoning device.
	c, d := recordingContext(t)
	for _, rect := range []image.Rectangle{
		image.Rect(0, 0, maxSourceImageDim, maxSourceImageDim),
		image.Rect(0, 0, maxSourceImageDim, int(maxSourceImageBytes/(maxSourceImageDim*4))+1),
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

func TestTileClampUVGlobalClosedIntervalAndQuantizeClamp(t *testing.T) {
	// Cross-split SrcRect of width <= 1 (0.8 px straddling split 254): both tiles
	// must clamp to the exact same global midpoint 254.0 in their own local coords.
	u0Min, u0Max := tileClampAxisUV(253.6, 254.4, 0, 255, false)
	u1Min, u1Max := tileClampAxisUV(253.6, 254.4, 253, 508, false)
	g0 := float64(u0Min)*255.0 + 0.0
	g1 := float64(u1Min)*255.0 + 253.0
	if u0Min != u0Max || u1Min != u1Max {
		t.Fatalf("width<=1 clamp must collapse to single point: t0=[%v,%v] t1=[%v,%v]", u0Min, u0Max, u1Min, u1Max)
	}
	if math.Abs(g0-254.0) > 1e-4 || math.Abs(g1-254.0) > 1e-4 {
		t.Fatalf("cross-split global midpoints differ: t0=%v t1=%v, want 254.0", g0, g1)
	}

	// s1-s0 > 1 whose interval lies beyond a tile's texMax hits gMax < gMin branch
	// and clamps cleanly to the tile's nearest valid texel center (254.5).
	oMin, oMax := tileClampAxisUV(254.8, 256.2, 0, 255, false)
	if oMin != oMax || math.Abs(float64(oMin)*255.0-254.5) > 1e-4 {
		t.Fatalf("disjoint >1px clamp = [%v, %v] (global %v), want 254.5", oMin, oMax, float64(oMin)*255.0)
	}

	// planTileAxisSpans clamps quantized inner splits to [dstOrigin, dstOrigin+dstLen],
	// preserving exact [0.2, 0.6] outer AA bounds when outer empty tiles are dropped.
	spans := planTileAxisSpans(600, 254, 0, 600, 0.2, 0.4, 0, 10, true, nil)
	if len(spans) != 1 || math.Abs(spans[0].dstL-0.2) > 1e-9 || math.Abs(spans[0].dstR-0.6) > 1e-9 {
		t.Fatalf("small-width spans = %+v, want single span [0.2, 0.6]", spans)
	}
	if spans[0].scissor0 != 0 || spans[0].scissor1 != 10 {
		t.Fatalf("small-width outer scissor = [%d, %d), want [0, 10)", spans[0].scissor0, spans[0].scissor1)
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
	if err := tinyDev.prepare(tinySc, nil, 16, 4, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("maxTex=3 err = %v, want ErrSceneContent", err)
	}

	// Oversized 1020x64 image with maxTex=256 (step=254): 5 columns (ceil(1020/254)=5).
	wide := makeCheckerPattern(1020, 64)
	s0 := c.Stats()
	// Viewport shows only [0, 200) -> only tile 0 is visible and uploaded.
	var vpLeft scene.Scene
	vpLeft.Reset(200, 64, black)
	vpLeft.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1020, H: 64}, Src: wide, Key: 10, Version: 1, Opacity: 1})
	prepareFrame(t, c, &vpLeft, nil)
	s1 := c.Stats()
	if s1.ImageUploads-s0.ImageUploads != 1 {
		t.Fatalf("left viewport uploads = %d, want 1 visible tile", s1.ImageUploads-s0.ImageUploads)
	}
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

	// Shrink cache budget so only 1 tile fits: drawing tile 1 evicts tile 0 independently.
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
	if err := c.prepare(&vpLeftNoSrc, nil, 200, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("evicted tile with nil Src err = %v, want ErrSceneContent", err)
	}

	// Update() version 2 reuses matching tile 1 texture handle.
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

func TestTiledImageRoundedAtMaxClipDepthAndScrolledMidTile(t *testing.T) {
	// Keep device limit >= clipMaskTexWidth (256) and lower cache.maxTexDim to 64
	// (step=62) so radii=64 spans multiple tiles while clip mask allocation succeeds.
	c, _ := recordingContextWithMaxTex(t, 256)
	c.cache.maxTexDim = 64
	src := makeCheckerPattern(600, 128)
	var sc scene.Scene
	sc.Reset(600, 128, black)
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
	prepareFrame(t, c, &sc, nil)
	if len(c.clipMasks) != scene.MaxClipMaskDepth {
		t.Fatalf("32-deep clip + rounded tiled image produced %d clip masks, want exactly %d", len(c.clipMasks), scene.MaxClipMaskDepth)
	}

	// Scrolling so only a middle non-corner tile is visible still uses native
	// fs_image radii with 0 clipMaskGPU allocations.
	disableClipSkip = false
	var midSc scene.Scene
	midSc.Reset(60, 128, black)
	midSc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: -200, Y: 0, W: 600, H: 128},
		Src:     src,
		Key:     56,
		Version: 1,
		Radii:   scene.UniformRadii(64),
		Opacity: 1,
	})
	prepareFrame(t, c, &midSc, nil)
	if len(c.clipMasks) != 0 || len(c.imageData) == 0 {
		t.Fatalf("scrolled middle rounded tile: clipMasks=%d imageData=%d, want 0 and >0", len(c.clipMasks), len(c.imageData))
	}
	wantRadii := scene.NormalizeRadii(scene.Rect{X: -200, Y: 0, W: 600, H: 128}, scene.UniformRadii(64))
	if c.imageData[0].edge0 != wantRadii {
		t.Fatalf("scrolled middle tile radii = %v, want %v", c.imageData[0].edge0, wantRadii)
	}
}

func TestTiledImageRoundedNativeRadiiAndUnbatchedRestore(t *testing.T) {
	c, _ := recordingContextWithMaxTex(t, 256)
	c.cache.maxTexDim = 64
	src := makeCheckerPattern(600, 128)
	var sc scene.Scene
	sc.Reset(600, 128, black)
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{W: 600, H: 128},
		Src:     src,
		Key:     66,
		Version: 1,
		Radii:   scene.UniformRadii(64),
		Opacity: 1,
	})
	old := disableBatching
	disableBatching = true
	t.Cleanup(func() { disableBatching = old })
	prepareFrame(t, c, &sc, nil)
	if len(c.clipMasks) != 0 {
		t.Fatalf("native rounded tiled image produced %d clip masks, want 0", len(c.clipMasks))
	}
	if len(c.ranges) == 0 || c.ranges[len(c.ranges)-1].kind != cmdScissor {
		t.Fatalf("unbatched tiled draw must end by restoring scissor, got %+v", c.ranges)
	}
	restored := c.scissors[c.ranges[len(c.ranges)-1].start]
	wantSc := [4]uint32{0, 0, 600, 128}
	if restored != wantSc {
		t.Fatalf("restored unbatched scissor = %v, want %v", restored, wantSc)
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
