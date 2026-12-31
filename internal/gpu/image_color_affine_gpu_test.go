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

func renderWithWorkingSpaceRaster(t *testing.T, c *Context, sc *scene.Scene, raster scene.GlyphRasterizer, workingSpace webgpu.SurfaceColorSpace) *image.RGBA {
	t.Helper()
	const format = webgpu.TextureFormatRGBA8Unorm
	w, h := sc.Width, sc.Height
	if err := c.prepare(sc, raster, w, h, format, workingSpace); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	size := webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "color-test",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   size,
		Format: format,
	})
	if tex == 0 {
		t.Fatal("CreateTexture failed")
	}
	defer c.draw.ReleaseTexture(tex)
	view := c.draw.CreateTextureView(tex)
	defer c.draw.ReleaseTextureView(view)
	stride := readbackStride(w)
	bufSize := uint64(stride * h)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "color-readback",
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  bufSize,
	})
	if buf == 0 {
		t.Fatal("CreateBuffer failed")
	}
	defer c.draw.ReleaseBuffer(buf)
	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatal("CreateCommandEncoder failed")
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, format, w, h, sc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(h)}, Buffer: buf},
		size)
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit: %v", err)
	}
	var out *image.RGBA
	var mapErr error
	c.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		if err != nil {
			mapErr = err
			return
		}
		out, mapErr = copyReadbackRGBA(data, w, h, stride, format)
	})
	if mapErr != nil || out == nil {
		t.Fatalf("MapRead failed: err=%v out=%v", mapErr, out)
	}
	return out
}

func renderWithWorkingSpace(t *testing.T, c *Context, sc *scene.Scene, workingSpace webgpu.SurfaceColorSpace) *image.RGBA {
	t.Helper()
	return renderWithWorkingSpaceRaster(t, c, sc, nil, workingSpace)
}

func solidAlphaMask(w, h int) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

type solidGlyphRaster struct{}

func (solidGlyphRaster) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return solidAlphaMask(8, 8), 0, -8, true
}

func srgbToLinGo(c float64) float64 {
	if c <= 0 {
		return 0
	}
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func linToSRGBGo(c float64) float64 {
	if c <= 0 {
		return 0
	}
	if c >= 1 {
		return 1
	}
	if c <= 0.0031308 {
		return c * 12.92
	}
	return 1.055*math.Pow(c, 1.0/2.4) - 0.055
}

func cpuColorXform(px color.RGBA, xform uint8) color.RGBA {
	if xform == imageColorPassthrough || px.A == 0 {
		return px
	}
	a := float64(px.A) / 255.0
	sr := srgbToLinGo((float64(px.R) / 255.0) / a)
	sg := srgbToLinGo((float64(px.G) / 255.0) / a)
	sb := srgbToLinGo((float64(px.B) / 255.0) / a)
	var dr, dg, db float64
	if xform == imageColorSRGBToP3 {
		dr = 0.82246197*sr + 0.17753803*sg
		dg = 0.03319420*sr + 0.96680580*sg
		db = 0.01708263*sr + 0.07239744*sg + 0.91051993*sb
	} else {
		dr = 1.22494018*sr - 0.22494018*sg
		dg = -0.04205695*sr + 1.04205695*sg
		db = -0.01963755*sr - 0.07863605*sg + 1.09827360*sb
	}
	outR := uint8(math.Round(linToSRGBGo(dr) * a * 255.0))
	outG := uint8(math.Round(linToSRGBGo(dg) * a * 255.0))
	outB := uint8(math.Round(linToSRGBGo(db) * a * 255.0))
	return color.RGBA{R: outR, G: outG, B: outB, A: px.A}
}

func runColorSpaceAndAffineGPUSuite(t *testing.T, label string, newCtx func(testing.TB) *Context) {
	t.Helper()
	t.Run(label+"/affine_tiles_no_crack_no_double_blend", func(t *testing.T) {
		refCtx := newCtx(t)
		tiledCtx := newCtx(t)
		// Constant premultiplied translucent texture (a=64 ~= 0.25) makes
		// cracks (a=0) and double-blends (2a-a^2 ~= 112) unmistakably visible.
		constTex := solidTestTileRGBA(600, 300, color.RGBA{R: 64, G: 32, B: 16, A: 64})
		cases := []struct {
			name   string
			origin [2]float32
			size   [2]float32
			affine [4]float32
			w, h   int
		}{
			{"rot45", [2]float32{220, 40}, [2]float32{260, 180}, [4]float32{0.70710677, -0.70710677, 0.70710677, 0.70710677}, 480, 420},
			{"strong_shear_det_neg01", [2]float32{20, 120}, [2]float32{180, 36}, [4]float32{1.0, 10.0, 0.01, 0.0}, 580, 200},
			{"mirror_neg_det", [2]float32{360, 60}, [2]float32{280, 160}, [4]float32{-0.9, -0.25, 0.25, 0.9}, 420, 320},
			{"diag_1000_001", [2]float32{-40, 80.2}, [2]float32{600, 300}, [4]float32{1000, 0, 0, 0.01}, 320, 200},
			{"near_singular_w16000", [2]float32{-20, -20}, [2]float32{16000, 128}, [4]float32{0.72650236, 0.72512656, 0.68716395, 0.68861556}, 320, 240},
			{"cond_1e6_params_w_det", [2]float32{10, 10}, [2]float32{512, 256}, [4]float32{1.37, 1.6303, 1.1371, 1.3531498}, 420, 320},
			{"rot37_skew89_90", [2]float32{10, 10}, [2]float32{512, 200}, makeRotSkewMatrix(37, 89.90), 420, 320},
			{"three_contraction_same_sign_1", [2]float32{-700, -1800}, [2]float32{512, 256}, [4]float32{4.1041484, 4.3014035, 9.108707, 9.546533}, 420, 320},
			{"three_contraction_same_sign_2", [2]float32{10, 10}, [2]float32{512, 256}, [4]float32{0.53770238, 1.0820836, 1.416487, 2.850586}, 420, 320},
			{"rho1_fma_contraction", [2]float32{-350, -1100}, [2]float32{512, 256}, [4]float32{2.5376036, 4.8964205, 5.912582, 11.408692}, 420, 320},
		}
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				img := scene.Image{
					Bounds:    scene.Rect{X: tc.origin[0], Y: tc.origin[1], W: tc.size[0], H: tc.size[1]},
					Src:       constTex,
					Key:       uint64(901 + i),
					Version:   1,
					Affine:    tc.affine,
					HasAffine: true,
					Opacity:   1,
					Filter:    scene.FilterLinear,
				}
				var refSc scene.Scene
				refSc.Reset(tc.w, tc.h, scene.Color{})
				refSc.AddImage(img)
				refOut := renderWithWorkingSpace(t, refCtx, &refSc, webgpu.SurfaceColorSpaceSRGB)

				tiledCtx.cache.maxTexDim = 256
				var tiledSc scene.Scene
				tiledSc.Reset(tc.w, tc.h, scene.Color{})
				tiledSc.AddImage(img)
				before := tiledCtx.Stats().ImageUploads
				tiledOut := renderWithWorkingSpace(t, tiledCtx, &tiledSc, webgpu.SurfaceColorSpaceSRGB)
				uploads := tiledCtx.Stats().ImageUploads - before
				if uploads < 2 || len(tiledCtx.imageData) < 2 {
					t.Fatalf("expected >= 2 uploaded tiles and instances, got uploads=%d instances=%d", uploads, len(tiledCtx.imageData))
				}
				rmse, maxDiff, wx, wy := imageDiffMetrics(refOut, tiledOut)
				// Interior crack/double-blend check against exact expected alpha=64.
				cracks, doubles := 0, 0
				for y := range tc.h {
					for x := range tc.w {
						ra := refOut.RGBAAt(x, y).A
						ga := tiledOut.RGBAAt(x, y).A
						if ra >= 60 && ga < 50 {
							cracks++
						}
						if ra <= 66 && ga >= 85 {
							doubles++
						}
					}
				}
				t.Logf("%s: tiles=%d rmse=%.4f maxDiff=%d at (%d,%d) cracks=%d doubles=%d", tc.name, uploads, rmse, maxDiff, wx, wy, cracks, doubles)
				if cracks > 0 || doubles > 0 || maxDiff > 1 {
					t.Fatalf("%s failed: cracks=%d doubles=%d maxDiff=%d at (%d,%d) ref=%v got=%v",
						tc.name, cracks, doubles, maxDiff, wx, wy, refOut.RGBAAt(wx, wy), tiledOut.RGBAAt(wx, wy))
				}
				if tc.name == "diag_1000_001" && tiledOut.RGBAAt(160, 83).A == 0 {
					t.Fatalf("diag_1000_001 expected non-zero row-1 seam coverage at (160,83), got %v", tiledOut.RGBAAt(160, 83))
				}
			})
		}

		// Verify large-origin whole-image bounds match reconstructed q0..q3 and
		// do not clip opaque interior columns.
		for _, tc := range []struct {
			name string
			rect scene.Rect
			m    [4]float32
			w, h int
			pts  [][2]int
		}{
			{
				name: "whole_clip_large_neg_origin",
				rect: scene.Rect{X: -169999504, Y: 100, W: 100000, H: 200},
				m:    [4]float32{1700, 0, 0, 1.7},
				w:    512, h: 500,
				pts: [][2]int{{10, 200}, {250, 200}, {490, 200}},
			},
			{
				name: "whole_clip_large_pos_origin",
				rect: scene.Rect{X: 1073741824, Y: -536869920, W: 536871232, H: 536870432},
				m:    [4]float32{-1, -1, 0, 1},
				w:    512, h: 512,
				// At y=256 (ly=536870176), x spans [416, 536871648]; at y=500, x spans [172, ...].
				pts: [][2]int{{420, 256}, {460, 256}, {500, 256}, {180, 500}},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				opaque := solidTestTileRGBA(16, 16, color.RGBA{R: 200, G: 100, B: 50, A: 255})
				var sc scene.Scene
				sc.Reset(tc.w, tc.h, scene.Color{})
				sc.AddImage(scene.Image{
					Bounds:    tc.rect,
					Src:       opaque,
					Key:       950 + uint64(tc.w),
					Version:   1,
					Affine:    tc.m,
					HasAffine: true,
					Opacity:   1,
				})
				out := renderWithWorkingSpace(t, refCtx, &sc, webgpu.SurfaceColorSpaceSRGB)
				for _, pt := range tc.pts {
					if got := out.RGBAAt(pt[0], pt[1]); got.A != 255 {
						t.Fatalf("%s clipped opaque interior pixel (%d,%d): got=%v, want A=255", tc.name, pt[0], pt[1], got)
					}
				}
			})
		}

		// Verify outer edge AA support stays strictly within ~0.5 px on strong shear det=-0.1.
		t.Run("strong_shear_outer_aa_support", func(t *testing.T) {
			m := [4]float32{1.0, 10.0, 0.01, 0.0}
			orig := [2]float32{20, 120}
			sz := [2]float32{180, 36}
			img := scene.Image{
				Bounds:    scene.Rect{X: orig[0], Y: orig[1], W: sz[0], H: sz[1]},
				Src:       solidTestTileRGBA(64, 64, color.RGBA{R: 255, G: 255, B: 255, A: 255}),
				Key:       902,
				Version:   1,
				Affine:    m,
				HasAffine: true,
				Opacity:   1,
			}
			var sc scene.Scene
			sc.Reset(580, 200, scene.Color{})
			sc.AddImage(img)
			out := renderWithWorkingSpace(t, refCtx, &sc, webgpu.SurfaceColorSpaceSRGB)
			q0 := [2]float64{float64(orig[0]), float64(orig[1])}
			q1 := [2]float64{q0[0] + float64(m[0]*sz[0]), q0[1] + float64(m[2]*sz[0])}
			q3 := [2]float64{q0[0] + float64(m[1]*sz[1]), q0[1] + float64(m[3]*sz[1])}
			q2 := [2]float64{q1[0] + q3[0] - q0[0], q1[1] + q3[1] - q0[1]}
			segDistGo := func(px, py float64, a, b [2]float64) float64 {
				abx, aby := b[0]-a[0], b[1]-a[1]
				t := ((px-a[0])*abx + (py-a[1])*aby) / (abx*abx + aby*aby)
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
				dx, dy := px-(a[0]+abx*t), py-(a[1]+aby*t)
				return math.Hypot(dx, dy)
			}
			det := float64(m[0]*m[3] - m[1]*m[2])
			s := 1.0
			if det < 0 {
				s = -1.0
			}
			edges := [4][2][2]float64{{q0, q1}, {q1, q2}, {q2, q3}, {q3, q0}}
			leaks := 0
			for y := range 200 {
				for x := range 580 {
					px, py := float64(x)+0.5, float64(y)+0.5
					inside := true
					minD := math.Inf(1)
					for _, e := range edges {
						minD = min(minD, segDistGo(px, py, e[0], e[1]))
						ex, ey := e[1][0]-e[0][0], e[1][1]-e[0][1]
						if s*(ex*(py-e[0][1])-ey*(px-e[0][0])) < 0 {
							inside = false
						}
					}
					if !inside && minD > 0.65 && out.RGBAAt(x, y).A > 0 {
						leaks++
					}
				}
			}
			if leaks > 0 {
				t.Fatalf("strong shear exterior AA leaked %d pixels beyond 0.65 px", leaks)
			}
		})

		// R3: 1e9 large-origin cancellation counterexample must render alpha==0
		// around (352, 543) (pixel center (352.5, 543.5)) while staying opaque inside.
		t.Run("extreme_1e9_outside_zero_alpha", func(t *testing.T) {
			opaque := solidTestTileRGBA(16, 16, color.RGBA{R: 255, G: 64, B: 32, A: 255})
			var sc scene.Scene
			sc.Reset(1024, 1024, scene.Color{})
			sc.AddImage(scene.Image{
				Bounds:    scene.Rect{X: -1e9, Y: -1.05e9, W: 2e6, H: 1246},
				Src:       opaque,
				Key:       970,
				Version:   1,
				Affine:    [4]float32{1000, 33, 1050, 34.7},
				HasAffine: true,
				Opacity:   1,
			})
			out := renderWithWorkingSpace(t, refCtx, &sc, webgpu.SurfaceColorSpaceSRGB)
			for y := 527; y <= 559; y++ {
				for x := 336; x <= 368; x++ {
					if got := out.RGBAAt(x, y); got.A != 0 {
						t.Fatalf("1e9 counterexample leaked at (%d,%d): got=%v, want A=0", x, y, got)
					}
				}
			}
			// Interior anchor point (378, 422) computed in float64 must stay opaque.
			if got := out.RGBAAt(378, 422); got.A != 255 {
				t.Fatalf("1e9 counterexample interior (378,422): got=%v, want A=255", got)
			}
		})

		// R3: 1e-6 x 1e-6 tiny rect must not blow up into a 4x4 block.
		t.Run("tiny_1e6_no_4x4_blowup", func(t *testing.T) {
			opaque := solidTestTileRGBA(16, 16, color.RGBA{R: 255, G: 0, B: 0, A: 255})
			var sc scene.Scene
			sc.Reset(256, 256, scene.Color{})
			sc.AddImage(scene.Image{
				Bounds:    scene.Rect{X: 100, Y: 100, W: 1e-6, H: 1e-6},
				Src:       opaque,
				Key:       971,
				Version:   1,
				Affine:    [4]float32{1, 0, 0, 1},
				HasAffine: true,
				Opacity:   1,
			})
			out := renderWithWorkingSpace(t, refCtx, &sc, webgpu.SurfaceColorSpaceSRGB)
			for y := range 256 {
				for x := range 256 {
					if got := out.RGBAAt(x, y); got.A != 0 {
						t.Fatalf("1e-6 rect blew up at (%d,%d): got=%v, want A=0", x, y, got)
					}
				}
			}
		})

		// R3: high-condition 1x2 mixed mask tiled image matches single-texture ref.
		t.Run("high_cond_1x2_mixed_mask", func(t *testing.T) {
			const w, h = 512, 512
			src := solidTestTileRGBA(512, 128, color.RGBA{R: 64, G: 32, B: 16, A: 64})
			img := scene.Image{
				Bounds:    scene.Rect{X: 10, Y: 10, W: 512, H: 200},
				Src:       src,
				Key:       972,
				Version:   1,
				Affine:    [4]float32{503.77896, -672.14044, 626.1136, -835.35846},
				HasAffine: true,
				Opacity:   1,
				Filter:    scene.FilterLinear,
			}
			var sc scene.Scene
			sc.Reset(w, h, scene.Color{})
			sc.AddImage(img)
			refOut := renderWithWorkingSpace(t, refCtx, &sc, webgpu.SurfaceColorSpaceSRGB)

			tiledCtx.cache.maxTexDim = 256
			before := tiledCtx.Stats().ImageUploads
			tiledOut := renderWithWorkingSpace(t, tiledCtx, &sc, webgpu.SurfaceColorSpaceSRGB)
			uploads := tiledCtx.Stats().ImageUploads - before
			mixed := 0
			for i := range tiledCtx.imageData {
				mMask := uint32(tiledCtx.imageData[i].params[2]) & 0x0f
				if mMask > 0 && mMask < 15 {
					mixed++
				}
			}
			if uploads < 2 || mixed == 0 {
				t.Fatalf("high-cond 1x2 expected >=2 tiles with mixed mask, got uploads=%d mixed=%d", uploads, mixed)
			}
			rmse, maxDiff, wx, wy := imageDiffMetrics(refOut, tiledOut)
			t.Logf("high_cond_1x2_mixed_mask: tiles=%d mixed=%d rmse=%.4f maxDiff=%d at (%d,%d)", uploads, mixed, rmse, maxDiff, wx, wy)
			if maxDiff > 1 {
				t.Fatalf("high-cond 1x2 mismatch: maxDiff=%d at (%d,%d) ref=%v got=%v", maxDiff, wx, wy, refOut.RGBAAt(wx, wy), tiledOut.RGBAAt(wx, wy))
			}
		})

		// R3: 4x4 translucent affine tiling verifies zero cracks/double-blends and 0.5 px corner AA.
		t.Run("affine_4x4_tiles_no_crack_no_double_blend", func(t *testing.T) {
			const w, h = 640, 640
			src := solidTestTileRGBA(1000, 1000, color.RGBA{R: 64, G: 32, B: 16, A: 64})
			img := scene.Image{
				Bounds:    scene.Rect{X: 320, Y: 40, W: 700, H: 700},
				Src:       src,
				Key:       973,
				Version:   1,
				Affine:    [4]float32{0.55, -0.55, 0.55, 0.55},
				HasAffine: true,
				Opacity:   1,
				Filter:    scene.FilterLinear,
			}
			var sc scene.Scene
			sc.Reset(w, h, scene.Color{})
			sc.AddImage(img)
			refOut := renderWithWorkingSpace(t, refCtx, &sc, webgpu.SurfaceColorSpaceSRGB)

			tiledCtx.cache.maxTexDim = 256
			before := tiledCtx.Stats().ImageUploads
			tiledOut := renderWithWorkingSpace(t, tiledCtx, &sc, webgpu.SurfaceColorSpaceSRGB)
			uploads := tiledCtx.Stats().ImageUploads - before
			if uploads != 16 {
				t.Fatalf("expected 4x4=16 uploaded tiles, got %d", uploads)
			}
			cracks, doubles := 0, 0
			for y := range h {
				for x := range w {
					ra := refOut.RGBAAt(x, y).A
					ga := tiledOut.RGBAAt(x, y).A
					if ra >= 60 && ga < 50 {
						cracks++
					}
					if ra <= 66 && ga >= 85 {
						doubles++
					}
				}
			}
			rmse, maxDiff, wx, wy := imageDiffMetrics(refOut, tiledOut)
			t.Logf("affine_4x4: tiles=%d rmse=%.4f maxDiff=%d at (%d,%d) cracks=%d doubles=%d", uploads, rmse, maxDiff, wx, wy, cracks, doubles)
			if cracks > 0 || doubles > 0 || maxDiff > 1 {
				t.Fatalf("affine 4x4 failed: cracks=%d doubles=%d maxDiff=%d at (%d,%d)", cracks, doubles, maxDiff, wx, wy)
			}
			// Check top corner (320, 40): just outside corner by > 0.65 px must be A==0.
			if got := tiledOut.RGBAAt(320, 38); got.A != 0 {
				t.Fatalf("outside top corner (320,38): got=%v, want A=0", got)
			}
			if got := tiledOut.RGBAAt(320, 40); got.A == 0 || got.A >= 64 {
				t.Fatalf("top corner AA pixel (320,40): got=%v, want 0 < A < 64", got)
			}
		})
	})

	t.Run(label+"/color_space_anchors_and_edge_cases", func(t *testing.T) {
		ctx := newCtx(t)
		anchors := []struct {
			name string
			px   color.RGBA
		}{
			{"pure_red", color.RGBA{R: 255, G: 0, B: 0, A: 255}},
			{"pure_green", color.RGBA{R: 0, G: 255, B: 0, A: 255}},
			{"pure_blue", color.RGBA{R: 0, G: 0, B: 255, A: 255}},
			{"mid_gray", color.RGBA{R: 128, G: 128, B: 128, A: 255}},
			{"premul_half_red", color.RGBA{R: 128, G: 0, B: 0, A: 128}},
			{"zero_alpha_poison", color.RGBA{R: 0, G: 0, B: 0, A: 0}},
		}
		for i, a := range anchors {
			src := solidTestTileRGBA(8, 8, a.px)
			// 1. sRGB -> Display P3
			var s2pSc scene.Scene
			s2pSc.Reset(16, 16, scene.Color{})
			s2pSc.AddImage(scene.Image{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Src: src, Key: uint64(1000 + i), Version: 1, Opacity: 1, ColorSpace: scene.ColorSpaceSRGB})
			gotS2P := renderWithWorkingSpace(t, ctx, &s2pSc, webgpu.SurfaceColorSpaceDisplayP3).RGBAAt(8, 8)
			wantS2P := cpuColorXform(a.px, imageColorSRGBToP3)
			if !near(gotS2P, wantS2P, 2) {
				t.Fatalf("%s sRGB->P3: got=%v want=%v", a.name, gotS2P, wantS2P)
			}

			// 2. Display P3 -> sRGB (including clamped out-of-gamut P3 red)
			var p2sSc scene.Scene
			p2sSc.Reset(16, 16, scene.Color{})
			p2sSc.AddImage(scene.Image{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Src: src, Key: uint64(2000 + i), Version: 1, Opacity: 1, ColorSpace: scene.ColorSpaceDisplayP3})
			gotP2S := renderWithWorkingSpace(t, ctx, &p2sSc, webgpu.SurfaceColorSpaceSRGB).RGBAAt(8, 8)
			wantP2S := cpuColorXform(a.px, imageColorP3ToSRGB)
			if !near(gotP2S, wantP2S, 2) {
				t.Fatalf("%s P3->sRGB: got=%v want=%v", a.name, gotP2S, wantP2S)
			}

			// 3. Same-space passthrough exact zero error (sRGB->sRGB & P3->P3)
			gotSRGB := renderWithWorkingSpace(t, ctx, &s2pSc, webgpu.SurfaceColorSpaceSRGB).RGBAAt(8, 8)
			if gotSRGB != a.px {
				t.Fatalf("%s sRGB passthrough: got=%v want=%v", a.name, gotSRGB, a.px)
			}
			gotP3 := renderWithWorkingSpace(t, ctx, &p2sSc, webgpu.SurfaceColorSpaceDisplayP3).RGBAAt(8, 8)
			if gotP3 != a.px {
				t.Fatalf("%s P3 passthrough: got=%v want=%v", a.name, gotP3, a.px)
			}
		}

		// Verify unpremultiply guard returns vec4(0) for alpha==0 poison RGB:
		// zero bleed on transparent canvas, exact background preserved on non-black clear.
		poison := solidTestTileRGBA(8, 8, color.RGBA{R: 255, G: 128, B: 64, A: 0})
		for _, tc := range []struct {
			name string
			src  scene.ColorSpace
			dst  webgpu.SurfaceColorSpace
			bg   scene.Color
			want color.RGBA
		}{
			{"p3_to_srgb_transparent", scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceSRGB, scene.Color{}, color.RGBA{0, 0, 0, 0}},
			{"srgb_to_p3_transparent", scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3, scene.Color{}, color.RGBA{0, 0, 0, 0}},
			{"p3_to_srgb_nonblack_bg", scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceSRGB, scene.Color{R: 0.25, G: 0.5, B: 0.75, A: 1}, color.RGBA{64, 128, 191, 255}},
			{"srgb_to_p3_nonblack_bg", scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3, scene.Color{R: 0.25, G: 0.5, B: 0.75, A: 1}, color.RGBA{86, 126, 187, 255}},
		} {
			var sc scene.Scene
			sc.Reset(16, 16, tc.bg)
			sc.AddImage(scene.Image{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Src: poison, Key: 2999, Version: 1, Opacity: 1, ColorSpace: tc.src})
			got := renderWithWorkingSpace(t, ctx, &sc, tc.dst).RGBAAt(8, 8)
			want := tc.want
			if tc.dst == webgpu.SurfaceColorSpaceDisplayP3 && tc.bg.A > 0 {
				p3bg := colorForWorkingSpace(tc.bg, tc.dst)
				want = color.RGBA{
					R: uint8(math.Round(float64(p3bg.R) * 255)),
					G: uint8(math.Round(float64(p3bg.G) * 255)),
					B: uint8(math.Round(float64(p3bg.B) * 255)),
					A: 255,
				}
			}
			if !near(got, want, 1) {
				t.Fatalf("%s poison pixel = %v, want %v", tc.name, got, want)
			}
		}
	})

	t.Run(label+"/display_p3_vector_primitives_and_nested_layer", func(t *testing.T) {
		ctx := newCtx(t)
		clearCol := scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1}
		quadFill := scene.Color{R: 1, G: 0, B: 0, A: 1}
		quadBorder := scene.Color{R: 0, G: 1, B: 0, A: 1}
		shadowCol := scene.Color{R: 1, G: 0, B: 0, A: 1}
		maskCol := scene.Color{R: 0, G: 0, B: 1, A: 1}
		glyphCol := scene.Color{R: 1, G: 0, B: 0, A: 1}
		gradCol := scene.Color{R: 0.5, G: 0, B: 0, A: 0.5} // premul red a=0.5

		toRGBA := func(c scene.Color) color.RGBA {
			return color.RGBA{
				R: uint8(math.Round(float64(c.R) * 255)),
				G: uint8(math.Round(float64(c.G) * 255)),
				B: uint8(math.Round(float64(c.B) * 255)),
				A: uint8(math.Round(float64(c.A) * 255)),
			}
		}
		var sc scene.Scene
		sc.Reset(96, 64, clearCol)
		// Quad with border
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 20, H: 20}, Fill: quadFill, BorderColor: quadBorder, BorderWidth: 3})
		// Shadow (opaque core under small blur)
		sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 26, Y: 2, W: 20, H: 20}, Blur: 1, Color: shadowCol})
		// Mask
		sc.AddMask(scene.Mask{X: 50, Y: 2, Src: solidAlphaMask(12, 12), Key: 4001, Color: maskCol})
		// Glyph
		sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 65, Size: 12}, X: 68, Y: 14, Color: glyphCol})
		// Premultiplied GradMask over transparent-cleared region? Put over clearCol, check against CPU blend.
		sc.AddGradMask(scene.GradMask{X: 2, Y: 30, Src: solidAlphaMask(16, 16), Key: 4002, T0: 0, GX: 0, GY: 0, Opacity: 1, C0: gradCol, C1: gradCol})
		// Nested offscreen layer holding a red quad (must convert once, never double-convert).
		sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 26, Y: 30, W: 24, H: 24}, Opacity: 1, Scale: 1})
		sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 28, Y: 32, W: 20, H: 20}, Opacity: 1, Scale: 1})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 30, Y: 34, W: 16, H: 16}, Fill: quadFill})
		sc.PopLayer()
		sc.PopLayer()

		out := renderWithWorkingSpaceRaster(t, ctx, &sc, solidGlyphRaster{}, webgpu.SurfaceColorSpaceDisplayP3)
		check := func(name string, x, y int, want color.RGBA) {
			got := out.RGBAAt(x, y)
			if !near(got, want, 2) {
				t.Fatalf("%s at (%d,%d): got=%v want=%v", name, x, y, got, want)
			}
		}
		check("clear", 90, 58, toRGBA(colorForWorkingSpace(clearCol, webgpu.SurfaceColorSpaceDisplayP3)))
		check("quad_fill", 12, 12, toRGBA(colorForWorkingSpace(quadFill, webgpu.SurfaceColorSpaceDisplayP3)))
		check("quad_border", 3, 12, toRGBA(colorForWorkingSpace(quadBorder, webgpu.SurfaceColorSpaceDisplayP3)))
		check("shadow_core", 36, 12, toRGBA(colorForWorkingSpace(shadowCol, webgpu.SurfaceColorSpaceDisplayP3)))
		check("mask", 56, 8, toRGBA(colorForWorkingSpace(maskCol, webgpu.SurfaceColorSpaceDisplayP3)))
		check("glyph", 72, 10, toRGBA(colorForWorkingSpace(glyphCol, webgpu.SurfaceColorSpaceDisplayP3)))
		check("nested_layer_quad", 38, 42, toRGBA(colorForWorkingSpace(quadFill, webgpu.SurfaceColorSpaceDisplayP3)))
		// GradMask premul red (a=0.5) over P3-converted clearCol.
		bgP3 := colorForWorkingSpace(clearCol, webgpu.SurfaceColorSpaceDisplayP3)
		pmP3 := premulColorForWorkingSpace(gradCol, webgpu.SurfaceColorSpaceDisplayP3)
		wantGrad := toRGBA(scene.Color{
			R: pmP3.R + bgP3.R*(1-pmP3.A),
			G: pmP3.G + bgP3.G*(1-pmP3.A),
			B: pmP3.B + bgP3.B*(1-pmP3.A),
			A: 1,
		})
		check("grad_mask_premul", 10, 38, wantGrad)
	})

	t.Run(label+"/nearest_affine_tiled_srcrect_srgb_to_p3", func(t *testing.T) {
		ctx := newCtx(t)
		src := image.NewRGBA(image.Rect(0, 0, 600, 128))
		for y := range 128 {
			for x := range 600 {
				col := color.RGBA{R: 255, G: 0, B: 0, A: 255}
				if x >= 300 {
					col = color.RGBA{R: 0, G: 255, B: 0, A: 255}
				}
				src.SetRGBA(x, y, col)
			}
		}
		img := scene.Image{
			Bounds:     scene.Rect{X: 160, Y: 20, W: 240, H: 80},
			SrcRect:    scene.Rect{X: 100, Y: 10, W: 400, H: 100},
			Src:        src,
			Key:        5100,
			Version:    1,
			Affine:     [4]float32{0.8, -0.6, 0.6, 0.8},
			HasAffine:  true,
			Opacity:    1,
			Filter:     scene.FilterNearest,
			ColorSpace: scene.ColorSpaceSRGB,
		}
		var refSc scene.Scene
		refSc.Reset(400, 320, scene.Color{})
		refSc.AddImage(img)
		refOut := renderWithWorkingSpace(t, ctx, &refSc, webgpu.SurfaceColorSpaceDisplayP3)

		tiledCtx := newCtx(t)
		tiledCtx.cache.maxTexDim = 256
		tiledOut := renderWithWorkingSpace(t, tiledCtx, &refSc, webgpu.SurfaceColorSpaceDisplayP3)
		rmse, maxDiff, wx, wy := imageDiffMetrics(refOut, tiledOut)
		if maxDiff > 1 {
			t.Fatalf("nearest+affine+tiled+SrcRect+P3 mismatch: rmse=%.4f maxDiff=%d at (%d,%d) ref=%v got=%v",
				rmse, maxDiff, wx, wy, refOut.RGBAAt(wx, wy), tiledOut.RGBAAt(wx, wy))
		}
		// Spot-check transformed P3 red pixel inside SrcRect left half (local x=60, y=40).
		lx, ly := 60.0, 40.0
		px := int(math.Floor(160 + 0.8*lx - 0.6*ly))
		py := int(math.Floor(20 + 0.6*lx + 0.8*ly))
		wantRedP3 := cpuColorXform(color.RGBA{R: 255, G: 0, B: 0, A: 255}, imageColorSRGBToP3)
		if got := tiledOut.RGBAAt(px, py); !near(got, wantRedP3, 2) {
			t.Fatalf("transformed P3 red at (%d,%d) = %v, want %v", px, py, got, wantRedP3)
		}
	})

	t.Run(label+"/layer_pool_alternating_srgb_p3_reuse", func(t *testing.T) {
		ctx := newCtx(t)
		build := func() *scene.Scene {
			var sc scene.Scene
			sc.Reset(64, 64, scene.Color{})
			sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 8, Y: 8, W: 32, H: 32}, Opacity: 1, Scale: 1})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 12, Y: 12, W: 24, H: 24}, Fill: scene.Color{R: 1, G: 0, B: 0, A: 1}})
			sc.PopLayer()
			return &sc
		}
		wantSRGB := color.RGBA{R: 255, G: 0, B: 0, A: 255}
		wantP3 := cpuColorXform(wantSRGB, imageColorSRGBToP3)
		for i := range 4 {
			ws := webgpu.SurfaceColorSpaceSRGB
			want := wantSRGB
			if i%2 == 1 {
				ws = webgpu.SurfaceColorSpaceDisplayP3
				want = wantP3
			}
			out := renderWithWorkingSpace(t, ctx, build(), ws)
			if got := out.RGBAAt(24, 24); !near(got, want, 2) {
				t.Fatalf("iter %d ws=%v layer pixel = %v, want %v", i, ws, got, want)
			}
			// Transparent pixel outside the quad must remain zero (no stale pooled residue).
			if got := out.RGBAAt(2, 2); got != (color.RGBA{0, 0, 0, 0}) {
				t.Fatalf("iter %d ws=%v outside pixel = %v, want transparent", i, ws, got)
			}
		}
		if len(ctx.layerPool) != 1 {
			t.Fatalf("layerPool len = %d, want 1 reused format-keyed texture", len(ctx.layerPool))
		}
	})
}

func TestGPUColorSpaceAndAffineTiles(t *testing.T) {
	label := "wgpunative"
	if b := selectedGPUTestBackend(t); b != gpuTestBackendWGPU {
		label = b.String()
	}
	runColorSpaceAndAffineGPUSuite(t, label, newTestContext)
}
