//go:build !wasm && !android && !ios

package gpu

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func TestAtlasNegativeCacheLimit(t *testing.T) {
	c, _ := recordingContext(t)
	f := newFakeRaster()
	space := func(i int) scene.GlyphKey {
		k := key(' ')
		k.Size = float32(i + 1)
		return k
	}
	var sc scene.Scene
	sc.Reset(16, 16, black)
	for i := range maxEmptyGlyphs {
		sc.AddGlyph(scene.Glyph{Key: space(i), Color: white})
	}
	prepareFrame(t, c, &sc, f)
	prepareFrame(t, c, &sc, f)
	if n := len(c.atlas.entries); n != maxEmptyGlyphs || f.total() != n || c.atlas.texture != 0 {
		t.Fatalf("at cap: entries=%d rasterizations=%d texture=%d", n, f.total(), c.atlas.texture)
	}

	// An oversized mask takes the same budget as a space. Ink must survive
	// independent negative-cache eviction, even when the ring wraps.
	f.solid('X', c.atlas.max+1, 1, 255)
	f.solid('A', 2, 2, 255)
	sc.Reset(16, 16, black)
	for _, k := range []scene.GlyphKey{key('A'), key('X'), space(1)} {
		sc.AddGlyph(scene.Glyph{Key: k, Y: 4, Color: white})
	}
	prepareFrame(t, c, &sc, f)
	prepareFrame(t, c, &sc, f)
	if _, ok := c.atlas.entries[space(0)]; ok || len(c.atlas.entries) != maxEmptyGlyphs+1 ||
		f.calls[space(1)] != 1 || f.calls[key('X')] != 1 || f.calls[key('A')] != 1 {
		t.Fatal("cap+1 did not evict just the oldest empty glyph")
	}
	for i := range maxEmptyGlyphs {
		if _, err := c.glyph(space(maxEmptyGlyphs+i), f); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := c.atlas.entries[key('X')]; ok || len(c.atlas.entries) != maxEmptyGlyphs+1 ||
		!c.atlas.entries[key('A')].ink || c.Stats().GlyphEvictions != 0 {
		t.Fatal("ring wrap evicted ink or retained stale entries")
	}
	c.resetAtlas()
	c.atlas.cacheEmpty(scene.GlyphKey{Size: float32(math.NaN())}, c.cache.frame)
	if len(c.atlas.entries) != 0 || len(c.atlas.emptyKeys) != 0 || c.atlas.nextEmpty != 0 {
		t.Fatal("reset left stale keys or cached an undeletable key")
	}
	prepareFrame(t, c, &sc, f)
	if f.calls[key('X')] != 2 || len(c.atlas.emptyKeys) != 2 {
		t.Fatal("negative cache not rebuilt after reset")
	}
}

func TestAtlasFullAxis(t *testing.T) {
	const n = atlasMaxSize
	for _, size := range [][2]int{{n, 1}, {1, n}, {n + 1, 1}, {1, n + 1}} {
		c, _ := recordingContext(t)
		f := newFakeRaster()
		w, h := size[0], size[1]
		f.solid(1, w, h, 255)
		e, err := c.glyph(key(1), f)
		want := w <= n && h <= n
		if err != nil || e.ink != want || (want && (int(e.w) != w || int(e.h) != h || c.Stats().GlyphBytes != uint64(w*h))) {
			t.Fatalf("mask %dx%d: entry %+v, err %v, want ink %v without truncation", w, h, e, err, want)
		}
	}
}

func TestAtlasFullAxisEviction(t *testing.T) {
	c, _ := recordingContext(t)
	c.atlas.initial, c.atlas.max = 32, 32
	f := newFakeRaster()
	f.solid(1, 32, 15, 255) // With vertical padding this uses exactly half the atlas.
	f.solid(2, 32, 15, 255)
	for _, id := range []uint32{1, 2} {
		if _, err := c.glyph(key(id), f); err != nil {
			t.Fatal(err)
		}
	}
	c.cache.frame++
	if err := c.evictGlyphs(&scene.Scene{}, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.atlas.entries) != 1 || !c.atlas.entries[key(1)].ink || c.atlas.packer.nextY != 16 {
		t.Fatalf("expected one full-width cell after eviction, got %+v", c.atlas.entries)
	}
}

func TestAtlasIconPhaseAtLimit(t *testing.T) {
	check := func(t *testing.T, c *Context, pixels bool) {
		c.atlas.initial, c.atlas.max = 32, 32
		fs := newFonts(t)
		for sub := range uint8(scene.SubpixelPhases) {
			var sc scene.Scene
			sc.Reset(32, 32, black)
			// The mask grows from 31 to 32 pixels at the first fractional phase.
			k := text.IconGlyphKey(text.IconSearch, 30, false)
			sc.AddGlyph(scene.Glyph{Key: k, X: float32(sub) / scene.SubpixelPhases, Color: white})
			k.SubX = sub
			if pixels {
				img := render(t, c, &sc, fs)
				m, _, _, ok := fs.RasterizeGlyph(k)
				if !ok {
					t.Fatalf("phase %d: missing icon mask", sub)
				}
				for y := range sc.Height {
					for x := range sc.Width {
						if img.RGBAAt(x, y) != gray(m.AlphaAt(x, y).A) {
							t.Fatalf("phase %d: pixel (%d,%d) differs from the mask", sub, x, y)
						}
					}
				}
			} else {
				prepareFrame(t, c, &sc, fs)
			}
			if !c.atlas.entries[k].ink || len(c.glyphData) != 1 {
				t.Fatalf("phase %d: icon disappeared", sub)
			}
		}
	}
	c, _ := recordingContext(t)
	check(t, c, false)
	t.Run("pixels", func(t *testing.T) { check(t, newTestContext(t), true) })
}
