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

func solidTestTileRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestClampAxisUVBoundaries(t *testing.T) {
	// Degenerate linear subpixel source region <= 1 texel clamps to midpoint.
	cMin, cMax := clampAxisUV(1.25, 1.75, 4, false)
	if cMin != cMax || math.Abs(float64(cMin)-1.5/4) > 1e-6 {
		t.Fatalf("linear <=1px clamp = [%v, %v], want midpoint %v", cMin, cMax, 1.5/4)
	}

	// Normal linear region >= 2 texels clamps to half-texel centers.
	cMin, cMax = clampAxisUV(0, 2, 4, false)
	if math.Abs(float64(cMin)-0.5/4) > 1e-6 || math.Abs(float64(cMax)-1.5/4) > 1e-6 {
		t.Fatalf("linear [0,2]/4 clamp = [%v, %v], want [%v, %v]", cMin, cMax, 0.5/4, 1.5/4)
	}

	// Nearest exact integer right boundary must stay strictly inside [s0, s1).
	nMin, nMax := clampAxisUV(0, 2, 4, true)
	if nMin < 0 || nMax*4 >= 2.0 || nMax*4 < 1.99 {
		t.Fatalf("nearest [0,2]/4 clamp = [%v, %v] (scaled [%v, %v])", nMin, nMax, nMin*4, nMax*4)
	}
	nMin, nMax = clampAxisUV(1, 2, 3, true)
	if math.Floor(float64(nMin*3)) < 1 || math.Floor(float64(nMax*3)) >= 2 {
		t.Fatalf("nearest [1,2]/3 clamp = [%v, %v] (scaled [%v, %v])", nMin, nMax, nMin*3, nMax*3)
	}
}

func TestGPUImageSamplerFilterAndBatching(t *testing.T) {
	c, _ := recordingContext(t)
	// 40x40 atlas divided into a real 10x10 grid of distinct 4x4 colored tiles.
	atlas := image.NewRGBA(image.Rect(0, 0, 40, 40))
	for ty := range 10 {
		for tx := range 10 {
			col := color.RGBA{
				R: uint8(15 + tx*24),
				G: uint8(15 + ty*24),
				B: uint8(50 + ((tx*3 + ty) % 5 * 40)),
				A: 255,
			}
			for dy := range 4 {
				for dx := range 4 {
					atlas.SetRGBA(tx*4+dx, ty*4+dy, col)
				}
			}
		}
	}

	build100 := func(filter scene.ImageFilter) *scene.Scene {
		var sc scene.Scene
		sc.Reset(400, 400, scene.Color{A: 1})
		for i := range 100 {
			col := i % 10
			row := i / 10
			sx := float32(col * 4)
			sy := float32(row * 4)
			sc.AddImage(scene.Image{
				Bounds:  scene.Rect{X: float32(col * 30), Y: float32(row * 30), W: 24, H: 24},
				SrcRect: scene.Rect{X: sx, Y: sy, W: 4, H: 4},
				Src:     atlas,
				Key:     42,
				Version: 1,
				Opacity: 1,
				Filter:  filter,
			})
		}
		return &sc
	}

	// First frame uploads once and batches all 100 tiles into 1 draw call.
	s0 := c.Stats()
	if _, err := c.RenderImage(build100(scene.FilterLinear), nil); err != nil {
		t.Fatal(err)
	}
	s1 := c.Stats()
	if s1.ImageUploads-s0.ImageUploads != 1 || s1.Draws-s0.Draws != 1 {
		t.Fatalf("100 linear tiles first frame: uploads=%d draws=%d, want 1 upload & 1 draw",
			s1.ImageUploads-s0.ImageUploads, s1.Draws-s0.Draws)
	}

	// Subsequent frame uploads 0 times and batches into 1 draw call.
	if _, err := c.RenderImage(build100(scene.FilterLinear), nil); err != nil {
		t.Fatal(err)
	}
	s2 := c.Stats()
	if s2.ImageUploads-s1.ImageUploads != 0 || s2.Draws-s1.Draws != 1 {
		t.Fatalf("100 linear tiles second frame: uploads=%d draws=%d, want 0 uploads & 1 draw",
			s2.ImageUploads-s1.ImageUploads, s2.Draws-s1.Draws)
	}

	// Switching to FilterNearest shares the same uploaded GPU texture, creating nearest bind group lazily.
	if _, err := c.RenderImage(build100(scene.FilterNearest), nil); err != nil {
		t.Fatal(err)
	}
	s3 := c.Stats()
	if s3.ImageUploads-s2.ImageUploads != 0 || s3.Draws-s2.Draws != 1 {
		t.Fatalf("100 nearest tiles same texture: uploads=%d draws=%d, want 0 uploads & 1 draw",
			s3.ImageUploads-s2.ImageUploads, s3.Draws-s2.Draws)
	}
	e := c.cache.entries[42]
	if e == nil || e.group == 0 || e.nearestGroup == 0 || e.group == e.nearestGroup {
		t.Fatalf("expected distinct cached linear (%v) & nearest (%v) bind groups on same entry", e.group, e.nearestGroup)
	}

	// Overlapping Linear -> Nearest -> Linear must preserve draw order by splitting into 3 draw calls
	// and blend distinct source regions in painter order.
	mixAtlas := image.NewRGBA(image.Rect(0, 0, 12, 4))
	fillMix := func(x0 int, col color.RGBA) {
		for y := range 4 {
			for x := x0; x < x0+4; x++ {
				mixAtlas.SetRGBA(x, y, col)
			}
		}
	}
	fillMix(0, color.RGBA{R: 255, A: 255})
	fillMix(4, color.RGBA{G: 128, A: 128})
	fillMix(8, color.RGBA{B: 128, A: 128})
	var overlap scene.Scene
	overlap.Reset(100, 100, scene.Color{A: 1})
	overlap.AddImage(scene.Image{Bounds: scene.Rect{X: 10, Y: 10, W: 50, H: 50}, SrcRect: scene.Rect{X: 0, Y: 0, W: 4, H: 4}, Src: mixAtlas, Key: 43, Version: 1, Opacity: 1, Filter: scene.FilterLinear})
	overlap.AddImage(scene.Image{Bounds: scene.Rect{X: 25, Y: 25, W: 50, H: 50}, SrcRect: scene.Rect{X: 4, Y: 0, W: 4, H: 4}, Src: mixAtlas, Key: 43, Version: 1, Opacity: 1, Filter: scene.FilterNearest})
	overlap.AddImage(scene.Image{Bounds: scene.Rect{X: 40, Y: 40, W: 50, H: 50}, SrcRect: scene.Rect{X: 8, Y: 0, W: 4, H: 4}, Src: mixAtlas, Key: 43, Version: 1, Opacity: 1, Filter: scene.FilterLinear})
	s4 := c.Stats()
	if _, err := c.RenderImage(&overlap, nil); err != nil {
		t.Fatal(err)
	}
	s5 := c.Stats()
	if s5.ImageUploads-s4.ImageUploads != 1 || s5.Draws-s4.Draws != 3 {
		t.Fatalf("overlapping Linear->Nearest->Linear uploads=%d draws=%d, want 1 upload & 3 draws",
			s5.ImageUploads-s4.ImageUploads, s5.Draws-s4.Draws)
	}
	// Repeat on a real Metal GPU context to verify distinguishable pixel blending across layer regions.
	gc := newTestContext(t)
	gs0 := gc.Stats()
	out := render(t, gc, &overlap, nil)
	gs1 := gc.Stats()
	if gs1.ImageUploads-gs0.ImageUploads != 1 || gs1.Draws-gs0.Draws != 3 {
		t.Fatalf("GPU overlapping Linear->Nearest->Linear uploads=%d draws=%d, want 1 & 3",
			gs1.ImageUploads-gs0.ImageUploads, gs1.Draws-gs0.Draws)
	}
	if got := out.RGBAAt(15, 15); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("layer-1 only (15,15) = %+v, want opaque red", got)
	}
	l12 := out.RGBAAt(30, 30)
	if l12.R < 110 || l12.R > 145 || l12.G < 110 || l12.G > 145 || l12.B != 0 {
		t.Fatalf("layer 1+2 overlap (30,30) = %+v, want blended ~{127,128,0,255}", l12)
	}
	l123 := out.RGBAAt(50, 50)
	if l123.R < 45 || l123.R > 85 || l123.G < 45 || l123.G > 85 || l123.B < 110 || l123.B > 145 {
		t.Fatalf("layer 1+2+3 overlap (50,50) = %+v, want blended ~{63,64,128,255}", l123)
	}
}

func TestGPUImageAtlasLinearClampZeroBleed(t *testing.T) {
	c := newTestContext(t)

	// 4x4 atlas made of four 2x2 solid quadrants:
	// TL: red, TR: green, BL: blue, BR: yellow.
	atlas := image.NewRGBA(image.Rect(0, 0, 4, 4))
	paintQuad := func(x0, y0 int, col color.RGBA) {
		for y := y0; y < y0+2; y++ {
			for x := x0; x < x0+2; x++ {
				atlas.SetRGBA(x, y, col)
			}
		}
	}
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	yellow := color.RGBA{R: 255, G: 255, A: 255}
	paintQuad(0, 0, red)
	paintQuad(2, 0, green)
	paintQuad(0, 2, blue)
	paintQuad(2, 2, yellow)

	var sc scene.Scene
	sc.Reset(100, 100, scene.Color{A: 1})
	// Magnify each 2x2 tile to 40x40 under FilterLinear.
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 5, Y: 5, W: 40, H: 40}, SrcRect: scene.Rect{X: 0, Y: 0, W: 2, H: 2}, Src: atlas, Key: 1001, Version: 1, Opacity: 1, Filter: scene.FilterLinear})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 55, Y: 5, W: 40, H: 40}, SrcRect: scene.Rect{X: 2, Y: 0, W: 2, H: 2}, Src: atlas, Key: 1001, Version: 1, Opacity: 1, Filter: scene.FilterLinear})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 5, Y: 55, W: 40, H: 40}, SrcRect: scene.Rect{X: 0, Y: 2, W: 2, H: 2}, Src: atlas, Key: 1001, Version: 1, Opacity: 1, Filter: scene.FilterLinear})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 55, Y: 55, W: 40, H: 40}, SrcRect: scene.Rect{X: 2, Y: 2, W: 2, H: 2}, Src: atlas, Key: 1001, Version: 1, Opacity: 1, Filter: scene.FilterLinear})

	// Check 100% single batch draw call on real Metal GPU too.
	s0 := c.Stats()
	out := render(t, c, &sc, nil)
	s1 := c.Stats()
	if s1.ImageUploads-s0.ImageUploads != 1 || s1.Draws-s0.Draws != 1 {
		t.Fatalf("4 atlas quadrants: uploads=%d draws=%d, want 1 upload & 1 draw", s1.ImageUploads-s0.ImageUploads, s1.Draws-s0.Draws)
	}

	checkTile := func(rx, ry, rw, rh int, want color.RGBA, name string, allow func(color.RGBA) bool) {
		t.Helper()
		for y := ry; y < ry+rh; y++ {
			for x := rx; x < rx+rw; x++ {
				got := out.RGBAAt(x, y)
				if !allow(got) {
					t.Fatalf("%s outer/corner neighbor bleed at (%d,%d): got %+v, want %+v", name, x, y, got, want)
				}
				if x > rx && x < rx+rw-1 && y > ry && y < ry+rh-1 && got != want {
					t.Fatalf("%s interior mismatch at (%d,%d): got %+v, want %+v", name, x, y, got, want)
				}
			}
		}
	}
	checkTile(5, 5, 40, 40, red, "top-left red", func(g color.RGBA) bool { return g.R > 0 && g.G == 0 && g.B == 0 })
	checkTile(55, 5, 40, 40, green, "top-right green", func(g color.RGBA) bool { return g.G > 0 && g.R == 0 && g.B == 0 })
	checkTile(5, 55, 40, 40, blue, "bottom-left blue", func(g color.RGBA) bool { return g.B > 0 && g.R == 0 && g.G == 0 })
	checkTile(55, 55, 40, 40, yellow, "bottom-right yellow", func(g color.RGBA) bool { return g.R > 0 && g.G > 0 && g.B == 0 })

	// Degenerate 1x1 sub-tile adjacent to green/blue/yellow in a multi-color texture must also clamp with zero bleed across full edges & corners.
	var sc1x1 scene.Scene
	sc1x1.Reset(40, 40, scene.Color{A: 1})
	sc1x1.AddImage(scene.Image{
		Bounds:  scene.Rect{X: 10, Y: 10, W: 20, H: 20},
		SrcRect: scene.Rect{X: 1, Y: 1, W: 1, H: 1},
		Src:     atlas,
		Key:     1001,
		Version: 1,
		Opacity: 1,
		Filter:  scene.FilterLinear,
	})
	out1x1 := render(t, c, &sc1x1, nil)
	for y := 10; y < 30; y++ {
		for x := 10; x < 30; x++ {
			got := out1x1.RGBAAt(x, y)
			if got.G != 0 || got.B != 0 || got.R == 0 {
				t.Fatalf("1x1 sub-tile border/corner bleed at (%d,%d): got %+v, want pure red family", x, y, got)
			}
			if x > 10 && x < 29 && y > 10 && y < 29 && got != red {
				t.Fatalf("1x1 sub-tile interior mismatch at (%d,%d): got %+v, want %+v", x, y, got, red)
			}
		}
	}
}

func TestGPUImageNearestCheckerboardAndAtlasNoBleed(t *testing.T) {
	c := newTestContext(t)

	// Embed a 2x2 black/white checkerboard inside [1,1,2,2] of a 4x4 red-bordered atlas
	// to test both sharp nearest sampling (no gray) and right-edge anti-bleed.
	atlas := solidTestTileRGBA(4, 4, color.RGBA{R: 255, A: 255})
	black := color.RGBA{A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	atlas.SetRGBA(1, 1, black)
	atlas.SetRGBA(2, 1, white)
	atlas.SetRGBA(1, 2, white)
	atlas.SetRGBA(2, 2, black)

	var sc scene.Scene
	sc.Reset(40, 40, scene.Color{R: 0, G: 0, B: 1, A: 1})
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: 10, Y: 10, W: 20, H: 20},
		SrcRect: scene.Rect{X: 1, Y: 1, W: 2, H: 2},
		Src:     atlas,
		Key:     1002,
		Version: 1,
		Opacity: 1,
		Filter:  scene.FilterNearest,
	})
	out := render(t, c, &sc, nil)
	for y := 10; y < 30; y++ {
		for x := 10; x < 30; x++ {
			got := out.RGBAAt(x, y)
			want := black
			if (x >= 20) != (y >= 20) {
				want = white
			}
			// Must be pure black or pure white — zero intermediate gray, zero red border bleed.
			if got != want {
				t.Fatalf("nearest checkerboard at (%d,%d): got %+v, want %+v", x, y, got, want)
			}
		}
	}
}

func TestGPUImageAffineMirrorAndClamp(t *testing.T) {
	c := newTestContext(t)

	// 2x1 texture: left=red, right=blue
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	img.SetRGBA(0, 0, red)
	img.SetRGBA(1, 0, blue)

	var sc scene.Scene
	sc.Reset(40, 40, scene.Color{A: 1})
	// Horizontal mirror at x=[10, 30), y=[10, 30): Bounds origin at x=30, affine [-1, 0, 0, 1].
	// Uses FilterNearest so midpoint texel split is crisp.
	sc.AddImage(scene.Image{
		Bounds:    scene.Rect{X: 30, Y: 10, W: 20, H: 20},
		Src:       img,
		Key:       1003,
		Version:   1,
		Affine:    [4]float32{-1, 0, 0, 1},
		Opacity:   1,
		Filter:    scene.FilterNearest,
		HasAffine: true,
	})
	// Degenerate/singular matrix (det == 0) must skip cleanly without device errors or NaN.
	sc.AddImage(scene.Image{
		Bounds:    scene.Rect{X: 5, Y: 5, W: 10, H: 10},
		Src:       img,
		Key:       1003,
		Version:   1,
		Affine:    [4]float32{0, 0, 0, 1},
		Opacity:   1,
		HasAffine: true,
	})
	out := render(t, c, &sc, nil)
	if got := out.RGBAAt(15, 20); got != blue {
		t.Fatalf("mirrored left half = %+v, want blue %+v", got, blue)
	}
	if got := out.RGBAAt(25, 20); got != red {
		t.Fatalf("mirrored right half = %+v, want red %+v", got, red)
	}
	if got := out.RGBAAt(5, 20); got != (color.RGBA{A: 255}) {
		t.Fatalf("outside mirrored rect = %+v, want clear black", got)
	}

	// Extreme finite affine bounds that overflow WGSL 32-bit vs_image intermediates
	// (e.g. Rotate(pi/4) + 3e38, mirrored 3e38, large translated non-affine) must be rejected cleanly before draw submission.
	cos45 := float32(math.Cos(math.Pi / 4))
	sin45 := float32(math.Sin(math.Pi / 4))
	entry := &imageEntry{extent: webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1}}
	// R2: fs_image fragment overflow cases (Codex mul2 counterexample, 1e-35 tiny sub-UV, 1e20 edge length^2).
	a00, a01 := float64(0.5*(1+0.0005)), float64(0.5*(1-0.0005))
	ce1x, ce1y := a00*2e36, a01*2e36
	ce2x, ce2y := a01*2e36, a00*2e36
	cw, ch := math.Hypot(ce1x, ce1y), math.Hypot(ce2x, ce2y)
	codexAff := [4]float32{float32(ce1x / cw), float32(ce2x / ch), float32(ce1y / cw), float32(ce2y / ch)}
	for _, tc := range []struct {
		name string
		img  scene.Image
	}{
		{"rot45_3e38", scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 3e38, H: 3e38}, Affine: [4]float32{cos45, -sin45, sin45, cos45}, HasAffine: true}},
		{"rotNeg45_3e38", scene.Image{Bounds: scene.Rect{X: -2e38, Y: -2e38, W: 3e38, H: 3e38}, Affine: [4]float32{cos45, sin45, -sin45, cos45}, HasAffine: true}},
		{"mirror_3e38", scene.Image{Bounds: scene.Rect{X: -2e38, Y: -2e38, W: 2e38, H: 2e38}, Affine: [4]float32{-1, 0, 0, -1}, HasAffine: true}},
		{"p11_sum_overflow", scene.Image{Bounds: scene.Rect{X: 3e38, Y: 0, W: 3e37, H: 3e37}, Affine: [4]float32{1, 0.2, -0.2, 1}, HasAffine: true}},
		{"inv_sq_overflow", scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 10, H: 10}, Affine: [4]float32{1e-20, 0, 0, 1e-20}, HasAffine: true}},
		{"codex_r1_mul2_overflow", scene.Image{Bounds: scene.Rect{X: -1e36, Y: -1e36, W: float32(cw), H: float32(ch)}, Affine: codexAff, HasAffine: true}},
		{"codex_r3_ftz_tiny_huge_affine", scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1e-39, H: 1}, Affine: [4]float32{1e6, 1, 0, 1}, HasAffine: true}},
		{"tiny_w_1e-35_rot45", scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1e-35, H: 1e4}, Affine: [4]float32{cos45, -sin45, sin45, cos45}, HasAffine: true}},
		{"len2_1e20_rect", scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 1e20, H: 1e20}}},
		{"rect_overflow", scene.Image{Bounds: scene.Rect{X: 3.4e38, Y: 0, W: 1e38, H: 10}}},
	} {
		if _, _, _, _, _, ok := encodeImageInstance(&tc.img, 0, 0, entry, false, webgpu.SurfaceColorSpaceSRGB, 1024, 1024); ok {
			t.Fatalf("%s: expected encodeImageInstance to reject overflowing float32 vertices", tc.name)
		}
	}
}

func BenchmarkGPUImageAtlas100Tiles(b *testing.B) {
	c := newTestContext(b)
	const w, h = 320, 320
	submit := benchmarkTarget(b, c, w, h)
	atlas := solidTestTileRGBA(64, 64, color.RGBA{R: 255, G: 128, A: 255})
	var sc scene.Scene
	sc.Reset(w, h, scene.Color{A: 1})
	for i := range 100 {
		col := float32(i % 10)
		row := float32(i / 10)
		sx := float32((i % 8) * 8)
		sy := float32(((i / 8) % 8) * 8)
		sc.AddImage(scene.Image{
			Bounds:  scene.Rect{X: col * 30, Y: row * 30, W: 24, H: 24},
			SrcRect: scene.Rect{X: sx, Y: sy, W: 8, H: 8},
			Src:     atlas,
			Key:     9001,
			Version: 1,
			Opacity: 1,
		})
	}
	submit(&sc, nil) // warm upload & pipeline
	before := c.Stats()
	b.ReportAllocs()
	for b.Loop() {
		submit(&sc, nil)
	}
	after := c.Stats()
	b.ReportMetric(float64(after.Draws-before.Draws)/float64(b.N), "draws/op")
}
