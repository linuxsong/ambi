//go:build !wasm && !android && !ios

package gpu

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// D3D11 allows 8-bit (1/256 texel) sub-texel linear filtering precision; on
// the WARP software rasterizer, combining that quantization with the sawtooth
// wrap-around in makeRichGradientImage and translucent blending can produce
// isolated 2 LSB blue-channel deltas between full-image and tiled UVs.
// Mirror Chromium's cc::FuzzyPixelComparator three-axis gate (maxDiff, RMSE,
// and outlier pixel fraction) strictly for D3D11 WARP + FilterLinear.
const d3d11WARPLinearMaxGT1Ratio = 0.001

type imageDiffStats struct {
	rmse        float64
	maxDiff     uint8
	worstX      int
	worstY      int
	gt1Pixels   int
	totalPixels int
}

func (s imageDiffStats) gt1Ratio() float64 {
	if s.totalPixels == 0 {
		return 0
	}
	return float64(s.gt1Pixels) / float64(s.totalPixels)
}

type tilePixelTolerance struct {
	maxRMSE     float64
	maxDiff     uint8
	maxGT1Ratio float64
}

func resolveTilePixelTolerance(adapter webgpu.AdapterInfo, filter scene.ImageFilter, maxRMSE float64, maxDiff uint8) tilePixelTolerance {
	tol := tilePixelTolerance{maxRMSE: maxRMSE, maxDiff: maxDiff, maxGT1Ratio: 0}
	if adapter.Backend == webgpu.BackendD3D11 && adapter.Software && filter == scene.FilterLinear {
		tol.maxDiff = max(tol.maxDiff, 2)
		tol.maxGT1Ratio = d3d11WARPLinearMaxGT1Ratio
	}
	return tol
}

func checkTilePixelTolerance(stats imageDiffStats, tol tilePixelTolerance) error {
	if stats.totalPixels <= 0 || stats.gt1Pixels < 0 || stats.gt1Pixels > stats.totalPixels ||
		stats.rmse < 0 || tol.maxRMSE < 0 || tol.maxGT1Ratio < 0 ||
		!(stats.rmse <= tol.maxRMSE) || stats.maxDiff > tol.maxDiff || !(stats.gt1Ratio() <= tol.maxGT1Ratio) {
		return fmt.Errorf(
			"rmse=%.4f (limit %.2f) maxDiff=%d (limit %d) gt1=%d/%d (%.4f%%, limit %.4f%%) at (%d,%d)",
			stats.rmse, tol.maxRMSE, stats.maxDiff, tol.maxDiff,
			stats.gt1Pixels, stats.totalPixels, stats.gt1Ratio()*100, tol.maxGT1Ratio*100,
			stats.worstX, stats.worstY,
		)
	}
	return nil
}

func measureImageDiff(a, b *image.RGBA) imageDiffStats {
	bounds := a.Bounds()
	if bounds != b.Bounds() {
		return imageDiffStats{rmse: math.Inf(1), maxDiff: 255, worstX: -1, worstY: -1}
	}
	var sumSq float64
	var samples float64
	stats := imageDiffStats{worstX: -1, worstY: -1}
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			stats.totalPixels++
			pa := a.RGBAAt(x, y)
			pb := b.RGBAAt(x, y)
			pixelGT1 := false
			for _, pair := range [4][2]uint8{{pa.R, pb.R}, {pa.G, pb.G}, {pa.B, pb.B}, {pa.A, pb.A}} {
				d := int(pair[0]) - int(pair[1])
				if d < 0 {
					d = -d
				}
				if d > 1 {
					pixelGT1 = true
				}
				if uint8(d) > stats.maxDiff {
					stats.maxDiff = uint8(d)
					stats.worstX, stats.worstY = x, y
				}
				sumSq += float64(d * d)
				samples++
			}
			if pixelGT1 {
				stats.gt1Pixels++
			}
		}
	}
	if samples == 0 {
		return stats
	}
	stats.rmse = math.Sqrt(sumSq / samples)
	return stats
}

func imageDiffMetrics(a, b *image.RGBA) (rmse float64, maxDiff uint8, worstX, worstY int) {
	s := measureImageDiff(a, b)
	return s.rmse, s.maxDiff, s.worstX, s.worstY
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
	bg := scene.Color{R: 0.12, G: 0.28, B: 0.55, A: 1}

	cases := []struct {
		name         string
		maxTex       int
		targetW      int
		targetH      int
		img          scene.Image
		maxRMSE      float64
		maxPixelDiff uint8
		unbatched    bool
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
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "cross_tile_large_radii_subrect_max256",
			maxTex:  256,
			targetW: 480,
			targetH: 280,
			img: scene.Image{
				Bounds:  scene.Rect{X: 10.5, Y: 8.5, W: 360, H: 220},
				SrcRect: scene.Rect{X: 60.5, Y: 30.25, W: 480.5, H: 260.5},
				Src:     opaqueSrc,
				Key:     108,
				Version: 1,
				Radii:   scene.UniformRadii(95),
				Opacity: 0.9,
				Filter:  scene.FilterLinear,
			},
			maxRMSE:      0.5,
			maxPixelDiff: 1,
		},
		{
			name:    "small_width_outer_aa_max256",
			maxTex:  256,
			targetW: 16,
			targetH: 16,
			img: scene.Image{
				Bounds:  scene.Rect{X: 0.2, Y: 1, W: 0.4, H: 10},
				Src:     opaqueSrc,
				Key:     107,
				Version: 1,
				Opacity: 1,
				Filter:  scene.FilterLinear,
			},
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
			unbatched:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unbatched {
				old := disableBatching
				disableBatching = true
				t.Cleanup(func() { disableBatching = old })
			}
			var refSc scene.Scene
			refSc.Reset(tc.targetW, tc.targetH, bg)
			refSc.AddImage(tc.img)
			refOut := render(t, refCtx, &refSc, nil)

			tiledCtx.cache.maxTexDim = tc.maxTex
			var tiledSc scene.Scene
			tiledSc.Reset(tc.targetW, tc.targetH, bg)
			tiledSc.AddImage(tc.img)
			before := tiledCtx.Stats()
			tiledOut := render(t, tiledCtx, &tiledSc, nil)
			after := tiledCtx.Stats()

			wantMinTiles := uint64(2)
			if tc.name == "small_width_outer_aa_max256" {
				wantMinTiles = 1
			}
			if after.ImageUploads-before.ImageUploads < wantMinTiles {
				t.Fatalf("expected >= %d tile uploads, got %d", wantMinTiles, after.ImageUploads-before.ImageUploads)
			}
			stats := measureImageDiff(refOut, tiledOut)
			tol := resolveTilePixelTolerance(refCtx.Adapter(), tc.img.Filter, tc.maxRMSE, tc.maxPixelDiff)
			t.Logf("%s: tiles=%d rmse=%.4f maxDiff=%d gt1=%d/%d (%.4f%%) at (%d,%d) ref=%v got=%v",
				tc.name, after.ImageUploads-before.ImageUploads, stats.rmse, stats.maxDiff,
				stats.gt1Pixels, stats.totalPixels, stats.gt1Ratio()*100, stats.worstX, stats.worstY,
				refOut.RGBAAt(max(stats.worstX, 0), max(stats.worstY, 0)), tiledOut.RGBAAt(max(stats.worstX, 0), max(stats.worstY, 0)))
			if err := checkTilePixelTolerance(stats, tol); err != nil {
				t.Fatalf("%s mismatch: %v", tc.name, err)
			}
		})
	}

	// Verify 32-deep rounded clip chain + cross-tile rounded tiled image renders
	// identically to the single-texture reference without hitting MaxClipMaskDepth.
	t.Run("max_clip_depth_32_with_cross_tile_radii", func(t *testing.T) {
		build := func() *scene.Scene {
			var sc scene.Scene
			sc.Reset(640, 360, bg)
			for i := range scene.MaxClipMaskDepth {
				sc.PushRoundedClip(scene.Rect{X: 16, Y: 12, W: 320, H: 220}, scene.UniformRadii(float32(40+i%3)))
			}
			sc.AddImage(scene.Image{
				Bounds:  scene.Rect{X: 16.5, Y: 12.5, W: 320, H: 220},
				Src:     alphaSrc,
				Key:     109,
				Version: 1,
				Radii:   scene.UniformRadii(105),
				Opacity: 0.9,
				Filter:  scene.FilterLinear,
			})
			for range scene.MaxClipMaskDepth {
				sc.PopClip()
			}
			return &sc
		}
		oldSkip := disableClipSkip
		disableClipSkip = true
		t.Cleanup(func() { disableClipSkip = oldSkip })
		refOut := render(t, refCtx, build(), nil)
		tiledCtx.cache.maxTexDim = 256
		tiledOut := render(t, tiledCtx, build(), nil)
		if len(tiledCtx.clipMasks) != scene.MaxClipMaskDepth {
			t.Fatalf("clipMasks=%d, want %d", len(tiledCtx.clipMasks), scene.MaxClipMaskDepth)
		}
		stats := measureImageDiff(refOut, tiledOut)
		tol := resolveTilePixelTolerance(refCtx.Adapter(), scene.FilterLinear, 0.5, 1)
		t.Logf("max_clip_depth_32_with_cross_tile_radii: rmse=%.4f maxDiff=%d gt1=%d/%d (%.4f%%) at (%d,%d)",
			stats.rmse, stats.maxDiff, stats.gt1Pixels, stats.totalPixels, stats.gt1Ratio()*100, stats.worstX, stats.worstY)
		if err := checkTilePixelTolerance(stats, tol); err != nil {
			t.Fatalf("mismatch: %v", err)
		}
	})

	// Multi-row linear affine image catches axis-swap bugs (e.g. contentY0 vs contentX0).
	// Seam hard-cut AA is Phase 3 (D4700), so compare pixels well inside each tile.
	t.Run("multirow_affine_linear_interior_max256", func(t *testing.T) {
		affSrc := makeRichGradientImage(600, 300, false)
		img := scene.Image{
			Bounds:    scene.Rect{X: 220, Y: 40, W: 360, H: 180},
			Src:       affSrc,
			Key:       110,
			Version:   1,
			Affine:    [4]float32{0.8, -0.6, 0.6, 0.8},
			HasAffine: true,
			Opacity:   1,
			Filter:    scene.FilterLinear,
		}
		var refSc scene.Scene
		refSc.Reset(640, 500, bg)
		refSc.AddImage(img)
		refOut := render(t, refCtx, &refSc, nil)

		tiledCtx.cache.maxTexDim = 256
		var tiledSc scene.Scene
		tiledSc.Reset(640, 500, bg)
		tiledSc.AddImage(img)
		tiledOut := render(t, tiledCtx, &tiledSc, nil)

		// Sample interior points inside every tile row/col away from diagonal seams.
		step := 254.0
		sxScale := img.Bounds.W / float32(affSrc.Rect.Dx())
		syScale := img.Bounds.H / float32(affSrc.Rect.Dy())
		m := img.Affine
		for _, sy := range []float64{60, 275} {
			for _, sx := range []float64{60, 380, 550} {
				if sx >= step-10 && sx <= step+10 {
					continue
				}
				lx := float64(sxScale) * sx
				ly := float64(syScale) * sy
				px := int(math.Floor(float64(img.Bounds.X) + float64(m[0])*lx + float64(m[1])*ly))
				py := int(math.Floor(float64(img.Bounds.Y) + float64(m[2])*lx + float64(m[3])*ly))
				r := refOut.RGBAAt(px, py)
				g := tiledOut.RGBAAt(px, py)
				if !near(r, g, 1) {
					t.Fatalf("affine interior src(%v,%v)->dst(%d,%d): ref=%v got=%v", sx, sy, px, py, r, g)
				}
			}
		}
	})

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
		requireWGPUBackend(t)
		got := refCtx.Adapter().MaxTextureDimension2D
		if got == 0 || got > 8192 {
			t.Fatalf("wgpunative AdapterInfo().MaxTextureDimension2D = %d, want in (0, 8192]", got)
		}
		t.Logf("wgpunative true device MaxTextureDimension2D = %d", got)
	})
}

func TestTilePixelTolerance(t *testing.T) {
	warpD3D11 := webgpu.AdapterInfo{Backend: webgpu.BackendD3D11, Software: true}
	hwD3D11 := webgpu.AdapterInfo{Backend: webgpu.BackendD3D11, Software: false}
	hwMetal := webgpu.AdapterInfo{Backend: webgpu.BackendMetal, Software: false}
	swVulkan := webgpu.AdapterInfo{Backend: webgpu.BackendVulkan, Software: true}

	cases := []struct {
		name      string
		adapter   webgpu.AdapterInfo
		filter    scene.ImageFilter
		stats     imageDiffStats
		maxRMSE   float64
		hasCustom bool
		wantErr   bool
	}{
		{
			name:    "warp_linear_allows_isolated_2lsb",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.0521, maxDiff: 2, gt1Pixels: 10, totalPixels: 100000},
		},
		{
			name:    "warp_linear_exact_ratio_cap_passes",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.05, maxDiff: 2, gt1Pixels: 1, totalPixels: 1000},
		},
		{
			name:    "warp_linear_rejects_gt1_ratio_over_cap",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.05, maxDiff: 2, gt1Pixels: 101, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "warp_linear_rejects_maxdiff_3",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.01, maxDiff: 3, gt1Pixels: 1, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "warp_linear_rejects_rmse_over_limit",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.51, maxDiff: 1, gt1Pixels: 0, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "warp_nearest_rejects_maxdiff_2",
			adapter: warpD3D11,
			filter:  scene.FilterNearest,
			stats:   imageDiffStats{rmse: 0.01, maxDiff: 2, gt1Pixels: 1, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "d3d11_hardware_linear_rejects_maxdiff_2",
			adapter: hwD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.01, maxDiff: 2, gt1Pixels: 1, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "metal_hardware_linear_rejects_maxdiff_2",
			adapter: hwMetal,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.01, maxDiff: 2, gt1Pixels: 1, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "vulkan_software_linear_rejects_maxdiff_2",
			adapter: swVulkan,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0.01, maxDiff: 2, gt1Pixels: 1, totalPixels: 100000},
			wantErr: true,
		},
		{
			name:    "nan_rmse_rejected",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: math.NaN(), maxDiff: 0, gt1Pixels: 0, totalPixels: 1000},
			wantErr: true,
		},
		{
			name:      "nan_tolerance_rejected",
			adapter:   warpD3D11,
			filter:    scene.FilterLinear,
			stats:     imageDiffStats{rmse: 0.01, maxDiff: 0, gt1Pixels: 0, totalPixels: 1000},
			maxRMSE:   math.NaN(),
			hasCustom: true,
			wantErr:   true,
		},
		{
			name:    "empty_image_rejected",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0, maxDiff: 0, gt1Pixels: 0, totalPixels: 0},
			wantErr: true,
		},
		{
			name:    "inconsistent_gt1_without_pixels_rejected",
			adapter: warpD3D11,
			filter:  scene.FilterLinear,
			stats:   imageDiffStats{rmse: 0, maxDiff: 2, gt1Pixels: 1, totalPixels: 0},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			maxRMSE := 0.5
			if tc.hasCustom {
				maxRMSE = tc.maxRMSE
			}
			tol := resolveTilePixelTolerance(tc.adapter, tc.filter, maxRMSE, 1)
			err := checkTilePixelTolerance(tc.stats, tol)
			if tc.wantErr && err == nil {
				t.Fatalf("expected tolerance error for stats=%+v tol=%+v, got nil", tc.stats, tol)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected tolerance error for stats=%+v tol=%+v: %v", tc.stats, tol, err)
			}
		})
	}

	// Verify measureImageDiff counts pixels with any channel diff > 1 and handles
	// empty and mismatched bounds.
	a := image.NewRGBA(image.Rect(0, 0, 2, 2))
	b := image.NewRGBA(image.Rect(0, 0, 2, 2))
	b.SetRGBA(0, 0, color.RGBA{B: 1})
	b.SetRGBA(1, 0, color.RGBA{R: 2, B: 2}) // single pixel with two channels > 1 counts once
	got := measureImageDiff(a, b)
	if got.totalPixels != 4 || got.gt1Pixels != 1 || got.maxDiff != 2 || got.worstX != 1 || got.worstY != 0 {
		t.Fatalf("measureImageDiff = %+v, want total=4 gt1=1 maxDiff=2 at (1,0)", got)
	}
	if empty := measureImageDiff(image.NewRGBA(image.Rect(0, 0, 0, 0)), image.NewRGBA(image.Rect(0, 0, 0, 0))); empty.gt1Ratio() != 0 || empty.totalPixels != 0 {
		t.Fatalf("empty measureImageDiff = %+v, want total=0 gt1Ratio=0", empty)
	}
	if mismatch := measureImageDiff(a, image.NewRGBA(image.Rect(0, 0, 1, 1))); !math.IsInf(mismatch.rmse, 1) || mismatch.maxDiff != 255 {
		t.Fatalf("mismatch measureImageDiff = %+v, want +Inf rmse and maxDiff=255", mismatch)
	}
}
