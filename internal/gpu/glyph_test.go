//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// newFonts returns a font system with the bundled Go fonts only, so glyph
// masks are identical on every machine.
func newFonts(t *testing.T) *text.FontSystem {
	t.Helper()
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

// centroidX is the coverage-weighted mean x of the pixel centers of a
// white-on-black image.
func centroidX(img *image.RGBA) float64 {
	var sum, total float64
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			v := float64(img.RGBAAt(x, y).R)
			sum += v * (float64(x) + 0.5)
			total += v
		}
	}
	return sum / total
}

func TestRenderGlyphSubpixelPhases(t *testing.T) {
	c := newTestContext(t)
	fs := newFonts(t)
	const size = 28
	g := fs.Layout("o", text.Style{Size: size}, text.LayoutOptions{}).Lines[0].Glyphs[0]
	k := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size}
	xs := []float32{10, 10.25, 10.5, 10.75, 11}
	imgs := make([]*image.RGBA, len(xs))
	cx := make([]float64, len(xs))
	var sc scene.Scene
	for i, x := range xs {
		sc.Reset(64, 48, black)
		// The fractional baseline snaps to the whole pixel 30.
		sc.AddGlyph(scene.Glyph{Key: k, X: x, Y: 30.4, Color: white})
		img := render(t, c, &sc, fs)
		imgs[i], cx[i] = img, centroidX(img)

		// White over black stores the coverage itself: every pixel must be the
		// mask of the position's phase, drawn at its whole pixel. At x=10 this
		// is the unshifted mask at the same place as before subpixel phases.
		whole, sub := scene.SnapGlyphX(x)
		pk := k
		pk.SubX = sub
		mask, ox, oy, ok := fs.RasterizeGlyph(pk)
		if !ok {
			t.Fatalf("x=%v: no mask", x)
		}
		at := image.Pt(int(whole)+ox, 30+oy)
		for py := 0; py < sc.Height; py++ {
			for px := 0; px < sc.Width; px++ {
				want := uint8(0)
				if p := image.Pt(px, py).Sub(at); p.In(mask.Rect) {
					want = mask.AlphaAt(p.X, p.Y).A
				}
				if got := img.RGBAAt(px, py); got != gray(want) {
					t.Fatalf("x=%v (pixel %v, phase %d): (%d,%d) = %v, want coverage %d", x, whole, sub, px, py, got, want)
				}
			}
		}
	}
	if string(imgs[0].Pix) == string(imgs[2].Pix) {
		t.Error("x=10 and x=10.5 render the same pixels")
	}
	if d := cx[2] - cx[0]; math.Abs(d-0.5) > 0.06 {
		t.Errorf("coverage centroid moved %.3f px from x=10 to x=10.5, want 0.5", d)
	}
	for i := 1; i < len(xs); i++ {
		if d := cx[i] - cx[i-1]; math.Abs(d-0.25) > 0.06 {
			t.Errorf("coverage centroid moved %.3f px from x=%v to x=%v, want 0.25", d, xs[i-1], xs[i])
		}
	}
	// x=11 is x=10 moved by exactly one pixel.
	for py := 0; py < 48; py++ {
		for px := 1; px < 64; px++ {
			if a, b := imgs[0].RGBAAt(px-1, py), imgs[4].RGBAAt(px, py); a != b {
				t.Fatalf("x=11 pixel (%d,%d) = %v, x=10 pixel (%d,%d) = %v", px, py, b, px-1, py, a)
			}
		}
	}
}

// countingRaster counts rasterizations per key.
type countingRaster struct {
	scene.GlyphRasterizer
	calls map[scene.GlyphKey]int
}

func (r *countingRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	r.calls[k]++
	return r.GlyphRasterizer.RasterizeGlyph(k)
}

func TestRepeatedSubpixelFramesUploadNothing(t *testing.T) {
	c := newTestContext(t)
	fs := newFonts(t)
	r := &countingRaster{GlyphRasterizer: fs, calls: map[scene.GlyphKey]int{}}
	const size = 13
	line := fs.Layout("Subpixel iiii llll 0123", text.Style{Size: size}, text.LayoutOptions{}).Lines[0]
	var sc scene.Scene
	sc.Reset(200, 64, white)
	for row, origin := range []float32{3, 3.3, 3.55, 3.8} {
		for _, g := range line.Glyphs {
			sc.AddGlyph(scene.Glyph{
				Key: scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size},
				X:   origin + g.X, Y: float32(14+row*14) + g.Y, Color: black,
			})
		}
	}
	before := c.Stats()
	first := render(t, c, &sc, r)
	s1 := c.Stats()
	inked, phases := 0, map[uint8]bool{}
	for k, n := range r.calls {
		if n != 1 {
			t.Errorf("key %+v rasterized %d times in one frame", k, n)
		}
		if _, _, _, ok := fs.RasterizeGlyph(k); ok {
			inked++
		}
		phases[k.SubX] = true
	}
	if len(phases) != scene.SubpixelPhases {
		t.Errorf("phases used: %v, want all %d", phases, scene.SubpixelPhases)
	}
	if got := s1.GlyphUploads - before.GlyphUploads; got != uint64(inked) {
		t.Errorf("first frame uploaded %d masks, want %d (one per inked key and phase)", got, inked)
	}
	calls := len(r.calls)
	for i := 0; i < 3; i++ {
		if img := render(t, c, &sc, r); string(img.Pix) != string(first.Pix) {
			t.Fatalf("frame %d differs from the first frame", i+2)
		}
	}
	s2 := c.Stats()
	if s2.GlyphUploads != s1.GlyphUploads || s2.GlyphBytes != s1.GlyphBytes || len(r.calls) != calls {
		t.Errorf("repeated frames uploaded %d masks (%d bytes) and rasterized %d new keys",
			s2.GlyphUploads-s1.GlyphUploads, s2.GlyphBytes-s1.GlyphBytes, len(r.calls)-calls)
	}
	for k, n := range r.calls {
		if n != 1 {
			t.Errorf("key %+v rasterized %d times over four frames", k, n)
		}
	}
}

// TestAtlasEvictionPixels samples glyphs moved by eviction, including glyphs
// from the working set and older glyphs kept at new atlas coordinates.
func TestAtlasEvictionPixels(t *testing.T) {
	c := newTestContext(t)
	c.atlas.initial, c.atlas.max = 32, 32
	f := newFakeRaster()
	draw := func(keys []uint32) { checkList(t, render(t, c, listScene(f, keys...), f), keys...) }
	draw(ids(0, 9))
	first, second := []uint32{20, 6, 7, 8}, []uint32{21, 6, 7, 8}
	draw(first)
	draw([]uint32{0, 1, 2})
	draw(second)
	for range 3 {
		draw(first)
		draw(second)
	}
}

func TestAtlasScrollingPixels(t *testing.T) {
	c := newTestContext(t)
	c.atlas.initial, c.atlas.max = 32, 32
	f := newFakeRaster()
	draw := func(top uint32) {
		keys := ids(top, top+4)
		checkList(t, render(t, c, listScene(f, keys...), f), keys...)
	}
	for top := uint32(100); top < 130; top++ {
		draw(top)
	}
	draw(128)
	draw(127)
}

func TestAtlasResetPixels(t *testing.T) {
	c := newTestContext(t)
	c.atlas.initial, c.atlas.max = 16, 32
	f := newFakeRaster()
	a, b := gridScene(f, 0, 9), gridScene(f, 20, 29)
	checkGrid(t, render(t, c, a, f), 0, 9)
	checkGrid(t, render(t, c, b, f), 20, 29)
	if _, err := c.RenderImage(gridScene(f, 40, 50), f); err == nil {
		t.Fatal("oversized frame succeeded")
	}
	checkGrid(t, render(t, c, a, f), 0, 9)
}

func TestAtlasToneBucketsMixedFaces(t *testing.T) {
	c := newTestContext(t)
	c.atlas.initial, c.atlas.max = 64, 128
	base := newFakeRaster()
	base.solid(1, 8, 8, 255)
	r := &toneRaster{
		fakeRaster: base,
		allowFace:  map[uint32]bool{1: true},
	}
	sc := scene.Scene{}
	sc.Reset(100, 100, scene.Color{})
	// Face 1 allows tone buckets: black (0) and white (3) occupy distinct slots.
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 16}, X: 10, Y: 20, Color: scene.Color{R: 0, G: 0, B: 0, A: 1}})
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 16}, X: 20, Y: 20, Color: scene.Color{R: 1, G: 1, B: 1, A: 1}})
	// Face 2 disallows tone buckets: black and white share Tone=0.
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 1, Size: 16}, X: 30, Y: 20, Color: scene.Color{R: 0, G: 0, B: 0, A: 1}})
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 1, Size: 16}, X: 40, Y: 20, Color: scene.Color{R: 1, G: 1, B: 1, A: 1}})
	if err := c.prepare(&sc, r, 100, 100, webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(c.atlas.entries) != 3 {
		t.Fatalf("atlas entries = %d, want 3 (face1 tone 0+3, face2 tone 0): %+v", len(c.atlas.entries), c.atlas.entries)
	}
	kF1T0 := scene.GlyphKey{Face: 1, Glyph: 1, Size: 16, Tone: 0}
	kF1T3 := scene.GlyphKey{Face: 1, Glyph: 1, Size: 16, Tone: 3}
	kF2T0 := scene.GlyphKey{Face: 2, Glyph: 1, Size: 16, Tone: 0}
	for _, k := range []scene.GlyphKey{kF1T0, kF1T3, kF2T0} {
		if _, ok := c.atlas.entries[k]; !ok {
			t.Fatalf("missing expected atlas entry %+v", k)
		}
	}
	// Add a stale glyph and force eviction using the same mixed bucketizer.
	stale := scene.GlyphKey{Face: 1, Glyph: 99, Size: 16, Tone: 3}
	c.atlas.entries[stale] = atlasEntry{w: 16, h: 16, ink: true, used: c.cache.frame - 1}
	c.atlas.size = 32
	c.cache.frame++
	if err := c.evictGlyphsMode(&sc, r, nil, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("evictGlyphsMode: %v", err)
	}
	if _, ok := c.atlas.entries[kF1T3]; !ok {
		t.Fatal("evictGlyphsMode dropped active Tone=3 entry")
	}
	if _, ok := c.atlas.entries[kF2T0]; !ok {
		t.Fatal("evictGlyphsMode dropped active Tone=0 disallowed-face entry")
	}
}

type toneRaster struct {
	*fakeRaster
	allowFace map[uint32]bool
}

func (r *toneRaster) GlyphToneBuckets(face uint32) bool {
	return r.allowFace[face]
}

func TestGlyphKeyToneBuckets(t *testing.T) {
	if bucketizer, ok := scene.GlyphRasterizer(newFakeRaster()).(scene.GlyphToneBucketizer); ok && bucketizer.GlyphToneBuckets(1) {
		t.Fatal("default rasterizer unexpectedly enabled tone buckets")
	}
	bucketizer := &toneRaster{allowFace: map[uint32]bool{1: true}}

	nan := float32(math.NaN())
	negInf := float32(math.Inf(-1))
	posInf := float32(math.Inf(1))
	cases := []struct {
		name  string
		color scene.Color
		want  uint8
	}{
		{"black", scene.Color{R: 0, G: 0, B: 0, A: 1}, 0},
		{"below_0.25", scene.Color{R: 0.24, G: 0.24, B: 0.24, A: 1}, 0},
		{"at_0.25", scene.Color{R: 0.25, G: 0.25, B: 0.25, A: 1}, 1},
		{"below_0.50", scene.Color{R: 0.49, G: 0.49, B: 0.49, A: 1}, 1},
		{"at_0.50", scene.Color{R: 0.50, G: 0.50, B: 0.50, A: 1}, 2},
		{"below_0.75", scene.Color{R: 0.74, G: 0.74, B: 0.74, A: 1}, 2},
		{"at_0.75", scene.Color{R: 0.75, G: 0.75, B: 0.75, A: 1}, 3},
		{"white", scene.Color{R: 1, G: 1, B: 1, A: 1}, 3},
		{"red_0.2126", scene.Color{R: 1, G: 0, B: 0, A: 1}, 0},
		{"green_0.7152", scene.Color{R: 0, G: 1, B: 0, A: 1}, 2},
		{"blue_0.0722", scene.Color{R: 0, G: 0, B: 1, A: 1}, 0},
		{"negative_and_nan", scene.Color{R: -1, G: nan, B: negInf, A: 1}, 0},
		{"overbright_and_inf", scene.Color{R: 2, G: posInf, B: 3, A: 1}, 3},
	}
	for _, tc := range cases {
		gOff := &scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 7, Size: 16, Tone: 2}, X: 3.25, Color: tc.color}
		off, _ := glyphKey(gOff, bucketizer, nil, webgpu.SurfaceColorSpaceSRGB)
		if off.Tone != 0 {
			t.Errorf("%s: disallowed face produced Tone=%d, want 0", tc.name, off.Tone)
		}
		gNil, _ := glyphKey(gOff, nil, nil, webgpu.SurfaceColorSpaceSRGB)
		if gNil.Tone != 0 {
			t.Errorf("%s: nil bucketizer produced Tone=%d, want 0", tc.name, gNil.Tone)
		}
		gOn := &scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 7, Size: 16, Tone: 2}, X: 3.25, Color: tc.color}
		on, _ := glyphKey(gOn, bucketizer, nil, webgpu.SurfaceColorSpaceSRGB)
		if on.Tone != tc.want {
			t.Errorf("%s: allowed face produced Tone=%d, want %d", tc.name, on.Tone, tc.want)
		}
		if on.SubX != 1 {
			t.Errorf("%s: SubX=%d, want 1", tc.name, on.SubX)
		}
		lin, _ := glyphKey(gOn, bucketizer, nil, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
		if lin.Tone != 0 {
			t.Errorf("%s: linear working space produced Tone=%d, want 0", tc.name, lin.Tone)
		}
		if lin.SubX != 1 {
			t.Errorf("%s: linear working space SubX=%d, want 1", tc.name, lin.SubX)
		}
	}
}

type phaserRaster struct {
	*fakeRaster
	subpixel map[uint32]bool
	tone     map[uint32]bool
}

func (r *phaserRaster) GlyphSubpixelPhases(face uint32) bool {
	if allow, ok := r.subpixel[face]; ok {
		return allow
	}
	return true
}

func (r *phaserRaster) GlyphToneBuckets(face uint32) bool {
	return r.tone[face]
}

// TestGlyphSubpixelPhaserReuseAndEviction verifies D2937 fixed-bitmap SubX
// normalization (single SubX=0 cache entry and upload, whole-pixel floor(x+0.5)
// placement, and eviction parity for mixed SFNT + fixed-bitmap faces across
// encoded and linear-light working spaces).
func TestGlyphSubpixelPhaserReuseAndEviction(t *testing.T) {
	t.Run("fixed_bitmap_single_entry_and_unbiased_snap", func(t *testing.T) {
		c, _ := recordingContext(t)
		base := newFakeRaster()
		base.solid(7, 6, 8, 255)
		r := &phaserRaster{
			fakeRaster: base,
			subpixel:   map[uint32]bool{1: false},
		}

		xs := []float32{10.0, 10.25, 10.5, 10.75, 10.87}
		wantX := []float32{10, 10, 11, 11, 11}
		var sc scene.Scene
		sc.Reset(64, 64, black)
		for _, x := range xs {
			sc.AddGlyph(scene.Glyph{
				Key:   scene.GlyphKey{Face: 1, Glyph: 7, Size: 16, SubX: 3},
				X:     x,
				Y:     20,
				Color: white,
			})
		}

		before := c.Stats()
		if err := c.prepare(&sc, r, 64, 64, webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("prepare: %v", err)
		}
		after := c.Stats()

		wantKey := scene.GlyphKey{Face: 1, Glyph: 7, Size: 16, SubX: 0}
		if len(c.atlas.entries) != 1 {
			t.Fatalf("atlas entries = %d, want 1 (%+v)", len(c.atlas.entries), c.atlas.entries)
		}
		if _, ok := c.atlas.entries[wantKey]; !ok {
			t.Fatalf("missing SubX=0 entry %+v in %+v", wantKey, c.atlas.entries)
		}
		if got := after.GlyphUploads - before.GlyphUploads; got != 1 {
			t.Fatalf("GlyphUploads = %d, want 1", got)
		}
		if len(base.calls) != 1 || base.calls[wantKey] != 1 {
			t.Fatalf("rasterizer calls = %+v, want single SubX=0 call", base.calls)
		}
		if len(c.glyphData) != len(xs) {
			t.Fatalf("glyphData len = %d, want %d", len(c.glyphData), len(xs))
		}
		for i, want := range wantX {
			if got := c.glyphData[i].rect[0]; got != want {
				t.Errorf("x=%v placed at rect.x=%v, want %v", xs[i], got, want)
			}
		}
	})

	t.Run("mixed_faces_eviction_preserves_both_srgb_and_linear", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			format webgpu.TextureFormat
			space  webgpu.SurfaceColorSpace
		}{
			{"srgb", webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB},
			{"extended_linear_srgb", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := recordingContext(t)
				c.atlas.initial, c.atlas.max = 32, 32
				base := newFakeRaster()
				for id := uint32(1); id <= 6; id++ {
					base.solid(id, 14, 14, 255)
				}
				r := &phaserRaster{
					fakeRaster: base,
					subpixel:   map[uint32]bool{1: true, 2: false},
					tone:       map[uint32]bool{1: true, 2: false},
				}

				// Fill the 32x32 atlas across two frames so glyph 1 (SFNT, SubX=3) and
				// glyph 2 (fixed-bitmap, SubX=0) have older used=frame1 stamps while
				// glyph 3 and glyph 4 have newer used=frame2 stamps filling the entire
				// 50% stale keep budget (2 * 15*15 = 450 <= 512).
				var warm1 scene.Scene
				warm1.Reset(64, 64, black)
				warm1.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 10.75, Y: 20, Color: white})
				warm1.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 2, Size: 14}, X: 10.75, Y: 20, Color: white})
				if err := c.prepare(&warm1, r, 64, 64, tc.format, tc.space); err != nil {
					t.Fatalf("warm1 prepare: %v", err)
				}
				var warm2 scene.Scene
				warm2.Reset(64, 64, black)
				warm2.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 3, Size: 14}, X: 2, Y: 20, Color: black})
				warm2.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 4, Size: 14}, X: 18, Y: 20, Color: black})
				if err := c.prepare(&warm2, r, 64, 64, tc.format, tc.space); err != nil {
					t.Fatalf("warm2 prepare: %v", err)
				}

				wantSFNTTone := uint8(3)
				if tc.space == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
					wantSFNTTone = 0
				}
				kSFNT := scene.GlyphKey{Face: 1, Glyph: 1, Size: 14, SubX: 3, Tone: wantSFNTTone}
				kFixed := scene.GlyphKey{Face: 2, Glyph: 2, Size: 14, SubX: 0, Tone: 0}
				sfntCallsBefore := base.calls[kSFNT]
				fixedCallsBefore := base.calls[kFixed]

				// Place overflowing glyph 5 FIRST so buildCommands hits errAtlasFull
				// before visiting glyph 1 and glyph 2; their used stamps remain at
				// frame 1, forcing evictGlyphsMode to re-derive keys with phaser +
				// bucketizer + workingSpace to protect them from eviction.
				var next scene.Scene
				next.Reset(64, 64, black)
				next.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 5, Size: 14}, X: 20.5, Y: 20, Color: black})
				next.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 10.75, Y: 20, Color: white})
				next.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 2, Size: 14}, X: 10.75, Y: 20, Color: white})
				if err := c.prepare(&next, r, 64, 64, tc.format, tc.space); err != nil {
					t.Fatalf("evicting prepare: %v", err)
				}
				if c.Stats().AtlasEvictions == 0 {
					t.Fatal("expected atlas eviction to trigger")
				}
				if _, ok := c.atlas.entries[kSFNT]; !ok {
					t.Fatalf("eviction dropped active SFNT glyph %+v", kSFNT)
				}
				if _, ok := c.atlas.entries[kFixed]; !ok {
					t.Fatalf("eviction dropped active fixed-bitmap glyph %+v", kFixed)
				}
				if base.calls[kSFNT] != sfntCallsBefore || base.calls[kFixed] != fixedCallsBefore {
					t.Fatalf("active glyphs were re-rasterized across eviction: sfnt %d->%d fixed %d->%d",
						sfntCallsBefore, base.calls[kSFNT], fixedCallsBefore, base.calls[kFixed])
				}
				if tc.space == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
					// Linear-light contrast (D4684) must remain intact on black 14px glyph 5 (index 0).
					if got := c.glyphData[0].uv[3]; got != 1 {
						t.Fatalf("linear black glyph contrast uv[3] = %v, want 1", got)
					}
				}
			})
		}
	})
}
