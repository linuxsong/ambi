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

func renderWithWorkingSpace(t *testing.T, c *Context, sc *scene.Scene, workingSpace webgpu.SurfaceColorSpace) *image.RGBA {
	t.Helper()
	const format = webgpu.TextureFormatRGBA8Unorm
	w, h := sc.Width, sc.Height
	if err := c.prepare(sc, nil, w, h, format, workingSpace); err != nil {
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

		// Verify unpremultiply guard handles nonzero RGB with alpha==0 without NaN.
		poison := solidTestTileRGBA(8, 8, color.RGBA{R: 255, G: 128, B: 64, A: 0})
		var sc scene.Scene
		sc.Reset(16, 16, scene.Color{})
		sc.AddImage(scene.Image{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Src: poison, Key: 2999, Version: 1, Opacity: 1, ColorSpace: scene.ColorSpaceDisplayP3})
		got := renderWithWorkingSpace(t, ctx, &sc, webgpu.SurfaceColorSpaceSRGB).RGBAAt(8, 8)
		if got.A != 0 {
			t.Fatalf("alpha==0 poison leaked alpha=%d, want 0", got.A)
		}
	})
}

func TestGPUColorSpaceAndAffineTiles(t *testing.T) {
	runColorSpaceAndAffineGPUSuite(t, "wgpunative", newTestContext)
}
