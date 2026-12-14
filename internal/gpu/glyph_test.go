//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"math"
	"testing"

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
