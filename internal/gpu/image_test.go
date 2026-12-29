//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"image/color"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// patternImage has opaque and half-transparent (premultiplied) pixels.
func patternImage(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := 255
			if (x+y)%3 == 0 {
				a = 128
			}
			pm := func(v int) uint8 { return uint8((v*a + 127) / 255) }
			m.SetRGBA(x, y, color.RGBA{pm(x * 30), pm(y * 40), pm(200), uint8(a)})
		}
	}
	return m
}

func TestRenderImageExactPixels(t *testing.T) {
	c := newTestContext(t)
	src := patternImage(8, 6)
	var sc scene.Scene
	sc.Reset(32, 32, black)
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 10, Y: 20, W: 8, H: 6}, Src: src, Key: 1, Opacity: 1})
	before := c.Stats()
	img := render(t, c, &sc, nil)
	s := c.Stats()
	if s.ImageUploads-before.ImageUploads != 1 || s.ImageBytes-before.ImageBytes != 8*6*4 || s.Draws-before.Draws != 1 {
		t.Errorf("uploads %d bytes %d draws %d, want 1, 192, 1",
			s.ImageUploads-before.ImageUploads, s.ImageBytes-before.ImageBytes, s.Draws-before.Draws)
	}
	// Premultiplied over opaque black: the color is the texel, alpha is 1.
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			want := rgba(black)
			if x >= 10 && x < 18 && y >= 20 && y < 26 {
				want = src.RGBAAt(x-10, y-20)
				want.A = 255
			}
			if got := img.RGBAAt(x, y); !near(got, want, 1) {
				t.Errorf("pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}
}

func TestRenderImageScaledAndOpacity(t *testing.T) {
	c := newTestContext(t)
	checker := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			if (x+y)%2 == 0 {
				checker.SetRGBA(x, y, rgba(white))
			} else {
				checker.SetRGBA(x, y, rgba(black))
			}
		}
	}
	var sc scene.Scene
	sc.Reset(64, 64, blue)
	// Scale 5: the pixel at the center of each 5x5 cell samples one texel.
	sc.AddImage(scene.Image{Bounds: scene.Rect{W: 20, H: 20}, Src: checker, Key: 1, Opacity: 1})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 32, Y: 32, W: 16, H: 16}, Src: solidImage(2, 2, rgba(white)), Key: 2, Opacity: 0.5})
	img := render(t, c, &sc, nil)
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			want := checker.RGBAAt(x, y)
			if got := img.RGBAAt(x*5+2, y*5+2); got != want {
				t.Errorf("cell (%d,%d) center = %v, want %v", x, y, got, want)
			}
		}
	}
	// Linear filtering blends neighbors between cell centers.
	if p := img.RGBAAt(4, 2); p.R < 40 || p.R > 215 {
		t.Errorf("between cells (4,2) = %v, want a blend", p)
	}
	// Half-opaque white over blue.
	expect(t, img, 1, map[[2]int]color.RGBA{{40, 40}: {128, 128, 255, 255}, {31, 40}: rgba(blue), {48, 40}: rgba(blue)})
}

func TestRenderImageRoundedCornersAndSubImage(t *testing.T) {
	c := newTestContext(t)
	// A sub-image whose stride is wider than its rows.
	big := solidImage(16, 16, rgba(blue))
	for y := 4; y < 9; y++ {
		for x := 4; x < 10; x++ {
			big.SetRGBA(x, y, rgba(red))
		}
	}
	sub := big.SubImage(image.Rect(4, 4, 10, 9)).(*image.RGBA)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 16, Y: 16, W: 32, H: 32}, Src: solidImage(4, 4, rgba(white)), Key: 1, Radii: scene.UniformRadii(12), Opacity: 1})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 50, Y: 2, W: 6, H: 5}, Src: sub, Key: 2, Opacity: 1})
	img := render(t, c, &sc, nil)
	W, K, R := rgba(white), rgba(black), rgba(red)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{32, 32}: W, {16, 32}: W, {47, 32}: W, {32, 16}: W, {32, 47}: W,
		{16, 16}: K, {47, 16}: K, {16, 47}: K, {47, 47}: K, {15, 32}: K, {48, 32}: K,
		{50, 2}: R, {55, 6}: R, {49, 2}: K, {56, 6}: K, {50, 7}: K,
	})
	if p := img.RGBAAt(19, 19); p.R < 60 || p.R > 200 || p.A != 255 {
		t.Errorf("arc pixel (19,19) = %v, want partial coverage", p)
	}
}

func TestImageCacheHits(t *testing.T) {
	c := newTestContext(t)
	src := solidImage(16, 16, rgba(red))
	at := func(x float32, key uint64, src *image.RGBA) scene.Image {
		return scene.Image{Bounds: scene.Rect{X: x, W: 8, H: 8}, Src: src, Key: key, Opacity: 1}
	}
	// One texture drawn three times in a row: one upload, one draw.
	s0 := c.Stats()
	render(t, c, imageScene(at(0, 1, src), at(10, 1, src), at(20, 1, src)), nil)
	s1 := c.Stats()
	if s1.ImageUploads-s0.ImageUploads != 1 || s1.Draws-s0.Draws != 1 || s1.ImagesCached != 1 || s1.ImageCacheBytes != 16*16*4 {
		t.Errorf("frame 1: uploads %d draws %d cached %d (%d bytes)", s1.ImageUploads-s0.ImageUploads, s1.Draws-s0.Draws, s1.ImagesCached, s1.ImageCacheBytes)
	}
	// The second frame hits the cache, even without pixels; disjoint A/B/A images batch into 2 draws.
	img := render(t, c, imageScene(at(0, 1, nil), at(10, 2, solidImage(2, 2, rgba(green))), at(20, 1, nil)), nil)
	s2 := c.Stats()
	if s2.ImageUploads-s1.ImageUploads != 1 || s2.Draws-s1.Draws != 2 {
		t.Errorf("frame 2: uploads %d draws %d, want 1 (key 2) and 2", s2.ImageUploads-s1.ImageUploads, s2.Draws-s1.Draws)
	}
	expect(t, img, 0, map[[2]int]color.RGBA{{4, 4}: rgba(red), {14, 4}: rgba(green), {24, 4}: rgba(red)})
	render(t, c, imageScene(at(0, 1, src), at(10, 2, nil)), nil)
	if s := c.Stats(); s.ImageUploads != s2.ImageUploads {
		t.Errorf("frame 3 uploaded %d images, want 0", s.ImageUploads-s2.ImageUploads)
	}

	// An unknown key without pixels fails the frame; the Context stays usable.
	if _, err := c.RenderImage(imageScene(at(0, 99, nil)), nil); err == nil {
		t.Error("uncached key without pixels: no error")
	}
	if _, err := c.RenderImage(imageScene(at(0, 98, image.NewRGBA(image.Rect(0, 0, maxSourceImageDim+1, 1)))), nil); err == nil {
		t.Error("oversized image: no error")
	}
	img = render(t, c, imageScene(at(0, 1, nil)), nil)
	expect(t, img, 0, map[[2]int]color.RGBA{{4, 4}: rgba(red)})
}

// TestImagePixelsAfterEviction samples a re-uploaded texture and the
// textures that share its frame, including a frame over the cache budget.
func TestImagePixelsAfterEviction(t *testing.T) {
	c := newTestContext(t)
	c.cache.budget = 2 * 16 * 16 * 4
	colors := []scene.Color{red, green, blue}
	var images []scene.Image
	for i, col := range colors {
		key := uint64(i + 1)
		images = append(images, scene.Image{Bounds: scene.Rect{X: float32(key) * 16, W: 16, H: 16}, Src: solidImage(16, 16, rgba(col)), Key: key, Opacity: 1})
		render(t, c, imageScene(images[i]), nil)
	}
	render(t, c, imageScene(images[0]), nil)
	out := render(t, c, imageScene(images...), nil)
	expect(t, out, 0, map[[2]int]color.RGBA{{20, 8}: rgba(red), {36, 8}: rgba(green), {52, 8}: rgba(blue)})
}

// A window surface (BGRA) and screenshots (RGBA) share one Context and shared
// explicit layouts: each cached texture reuses one @group(1) bind group across formats.
func TestImageTexturesServeBothFormats(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	f.solid(1, 6, 6, 255)
	var sc scene.Scene
	sc.Reset(48, 48, white)
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 6, Y: 6, W: 30, H: 30}, Radii: scene.UniformRadii(6), Blur: 6, Color: scene.Color{A: 0.6}})
	sc.PushRoundedClip(scene.Rect{X: 4, Y: 4, W: 40, H: 40}, scene.UniformRadii(10))
	sc.AddImage(scene.Image{Bounds: scene.Rect{W: 48, H: 48}, Src: patternImage(12, 12), Key: 5, Radii: scene.UniformRadii(4), Opacity: 0.8})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 20, Y: 30, Color: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 30, Y: 30, W: 10, H: 10}, Fill: green, Radii: scene.UniformRadii(3)})
	sc.PopClip()
	rgbaImg := render(t, c, &sc, f)
	bgraImg, err := c.renderImage(&sc, f, webgpu.TextureFormatBGRA8Unorm)
	if err != nil {
		t.Fatal(err)
	}
	if string(rgbaImg.Pix) != string(bgraImg.Pix) {
		t.Error("BGRA rendering differs from RGBA rendering")
	}
	e := c.cache.entries[5]
	if e == nil || e.group == 0 || c.Stats().ImageUploads != 1 {
		t.Errorf("texture entry %+v, uploads %d; want one upload with one shared bind group", e, c.Stats().ImageUploads)
	}
}

func TestImageTextureReusedAcrossUpdates(t *testing.T) {
	c := newTestContext(t)
	colors := [2]color.RGBA{rgba(red), rgba(blue)}
	pixels := [2]*image.RGBA{solidImage(4, 4, colors[0]), solidImage(4, 4, colors[1])}
	var sc scene.Scene
	img := scene.Image{Bounds: scene.Rect{W: 4, H: 4}, Key: 1, Opacity: 1}
	var first *imageEntry
	for i := range 1000 {
		sc.Reset(8, 4, black)
		img.Version, img.Src = uint64(i+1), pixels[i%2]
		img.Bounds.X = 0
		sc.AddImage(img)
		img.Bounds.X = 4
		sc.AddImage(img)
		out := render(t, c, &sc, nil)
		for _, x := range []int{1, 5} {
			if got := out.RGBAAt(x, 1); got != colors[i%2] {
				t.Fatalf("update %d pixel at x=%d: %v, want %v", i+1, x, got, colors[i%2])
			}
		}
		if i == 0 {
			first = c.cache.entries[1]
		}
		stats := c.Stats()
		if c.cache.entries[1] != first || stats.ImagesCached != 1 || stats.ImageCacheBytes != 64 || stats.ImageUploads != uint64(i+1) {
			t.Fatalf("update %d did not reuse one texture with one upload: %+v", i+1, stats)
		}
	}

	// Different dimensions with the same byte count still require a new
	// texture, and the old texture should be released in this frame.
	img.Version++
	img.Src = solidImage(2, 8, rgba(green))
	out := render(t, c, imageScene(img), nil)
	if got := out.RGBAAt(5, 1); got != rgba(green) {
		t.Errorf("resized image pixel: %v, want %v", got, rgba(green))
	}
	if stats := c.Stats(); c.cache.entries[1] == first || stats.ImagesCached != 1 || stats.ImageCacheBytes != 64 || stats.ImageUploads != 1001 {
		t.Errorf("size change did not replace one texture: %+v", stats)
	}

	sc.Reset(8, 4, black)
	c.ReleaseImages([]uint64{img.Key})
	render(t, c, &sc, nil)
	if stats := c.Stats(); stats.ImagesCached != 0 || stats.ImageCacheBytes != 0 {
		t.Errorf("texture survived its release frame: %+v", stats)
	}
}

func TestImageVersionsDrawnTogether(t *testing.T) {
	c := newTestContext(t)
	old := scene.Image{Bounds: scene.Rect{W: 8, H: 8}, Src: solidImage(4, 4, rgba(red)), Key: 1, Version: 1, Opacity: 1}
	next := old
	next.Bounds.X, next.Src, next.Version = 10, solidImage(4, 4, rgba(blue)), 2
	// One retained drawing and one current drawing reference the same
	// logical image. Neither version may overwrite the other before submit.
	laterOld := old
	laterOld.Bounds.X = 20
	out := render(t, c, imageScene(old, next, laterOld), nil)
	expect(t, out, 0, map[[2]int]color.RGBA{{4, 4}: rgba(red), {14, 4}: rgba(blue), {24, 4}: rgba(red)})
	if stats := c.Stats(); stats.ImagesCached != 2 || stats.ImageUploads != 2 {
		t.Fatalf("two versions drawn together should upload once each: %+v", stats)
	}

	// An exact cache hit still works after the draw. A release drops
	// every texture under the key, not just the current version.
	next.Src = nil
	out = render(t, c, imageScene(next), nil)
	expect(t, out, 0, map[[2]int]color.RGBA{{14, 4}: rgba(blue)})
	if stats := c.Stats(); stats.ImageUploads != 2 {
		t.Fatalf("drawing the same version uploaded it again: %+v", stats)
	}
	c.ReleaseImages([]uint64{1})
	if stats := c.Stats(); stats.ImagesCached != 0 || stats.ImageCacheBytes != 0 {
		t.Errorf("texture survived release between renders: %+v", stats)
	}
}
