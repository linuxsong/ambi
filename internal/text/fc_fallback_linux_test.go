//go:build linux && !android

package text

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func requireFontconfigEnabled(t *testing.T) {
	t.Helper()
	if fontconfigFallbackAvailable() {
		return
	}
	if os.Getenv("AMBI_REQUIRE_FONTCONFIG") == "1" {
		t.Fatalf("expected libfontconfig FcFontSort fallback to be available: fcErr=%v fcSortErr=%v", fcErr, fcSortErr)
	}
	t.Skipf("libfontconfig FcFontSort unavailable: fcErr=%v fcSortErr=%v", fcErr, fcSortErr)
}

func newFCOnlyFS(t *testing.T) *FontSystem {
	t.Helper()
	fs := newGoFS(t)
	fs.system = true
	fs.fcFallback = newFCFallbackState()
	return fs
}

func TestFontconfigMissingLibraryAndFallback(t *testing.T) {
	// Missing library path fails cleanly without panicking or mutating globals.
	if _, err := openFontconfigFrom("/nonexistent/libfontconfig.so.999"); err == nil {
		t.Fatal("expected openFontconfigFrom to fail on nonexistent library path")
	}

	// Real shared library without Fontconfig symbols exercises Dlsym failure -> Dlclose.
	if err := probeFontconfigFrom("libc.so.6"); err == nil || !strings.Contains(err.Error(), "FcInit") {
		t.Fatalf("probeFontconfigFrom(libc.so.6) = %v, want missing FcInit symbol error", err)
	}

	// FontSystem works cleanly whether libfontconfig is installed or absent.
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatalf("NewFontSystem failed: %v", err)
	}
	defer fs.Close()
	p := fs.Layout("Hello fallback", Style{Size: 16}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) == 0 {
		t.Fatalf("unexpected layout result: %+v", p)
	}
}

func TestFontconfigDynamicFallbackRealSystem(t *testing.T) {
	requireFontconfigEnabled(t)

	// 1. Direct CJK orth mapping check against installed Noto Sans CJK TTC when present.
	fsCJK := newFCOnlyFS(t)
	defer fsCJK.Close()
	cjkTagsToTest := []struct {
		lang       string
		wantRegion string
	}{
		{"zh-Hans", "Noto Sans CJK SC"},
		{"zh-Hant", "Noto Sans CJK TC"},
		{"zh-HK", "Noto Sans CJK HK"},
		{"ja", "Noto Sans CJK JP"},
		{"ko", "Noto Sans CJK KR"},
	}
	var hanFams = map[string]string{}
	var hanPixels = map[string]string{}
	for _, tc := range cjkTagsToTest {
		p := fsCJK.Layout("直", Style{Size: 32, Lang: tc.lang}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
			t.Fatalf("%s: unexpected Han layout %+v", tc.lang, p.Lines)
		}
		g := p.Lines[0].Glyphs[0]
		fsCJK.mu.Lock()
		rec := fsCJK.faces[g.Face-1]
		fam := rec.family
		path := rec.path
		idx := rec.index
		fsCJK.mu.Unlock()
		hanFams[tc.lang] = fam
		if m, ox, oy, ok := fsCJK.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); ok && m != nil {
			hanPixels[tc.lang] = fmt.Sprintf("%d,%d,%v,%x", ox, oy, m.Rect.Size(), m.Pix)
		}
		t.Logf("CJK %s -> %s (%s[%d]) gid=%d", tc.lang, fam, path, idx, g.ID)
	}
	if strings.HasPrefix(hanFams["ja"], "Noto Sans CJK") {
		for _, tc := range cjkTagsToTest {
			if hanFams[tc.lang] != tc.wantRegion {
				t.Errorf("CJK %s selected %q, want %q", tc.lang, hanFams[tc.lang], tc.wantRegion)
			}
		}
		if hanPixels["zh-Hans"] == "" {
			t.Errorf("zh-Hans failed to rasterize 直 (%s)", hanFams["zh-Hans"])
		}
		if hanPixels["ja"] == "" {
			t.Errorf("ja failed to rasterize 直 (%s)", hanFams["ja"])
		}
		if hanPixels["zh-Hans"] != "" && hanPixels["ja"] != "" && hanPixels["zh-Hans"] == hanPixels["ja"] {
			t.Errorf("zh-Hans and ja rendered identical pixels for 直 (%s vs %s)", hanFams["zh-Hans"], hanFams["ja"])
		}
	}

	// 2. Dynamic script discovery & zero repeat FcFontSort calls on cached hits.
	fs := newFCOnlyFS(t)
	defer fs.Close()
	rast := fs.NewGlyphRasterizer()
	defer rast.Close()

	candidates := []struct {
		name  string
		lang  string
		first rune
		peer  rune
	}{
		{"HanSC", "zh-Hans", '直', '骨'},
		{"Arabic", "ar", 0x0627, 0x0628},
		{"Hebrew", "he", 0x05D0, 0x05D1},
		{"Devanagari", "hi", 0x0905, 0x0906},
		{"Cyrillic", "ru", 0x0416, 0x0417},
		{"Greek", "el", 0x03A9, 0x0394},
		{"Symbols", "en-US", 0x2605, 0x2606},
	}
	matched := 0
	for _, c := range candidates {
		p1 := fs.Layout(string(c.first), Style{Size: 20, Lang: c.lang}, LayoutOptions{})
		if len(p1.Lines) != 1 || len(p1.Lines[0].Glyphs) != 1 {
			t.Fatalf("%s: unexpected layout %+v", c.name, p1.Lines)
		}
		g1 := p1.Lines[0].Glyphs[0]
		if g1.ID == 0 {
			t.Logf("%s (U+%04X): no installed system font", c.name, c.first)
			continue
		}
		fs.mu.Lock()
		rec := fs.faces[g1.Face-1]
		isGo := strings.HasPrefix(rec.path, "go:")
		path := rec.path
		idx := rec.index
		fcBefore := fs.fcFallback.cache.fcCalls
		loadsBefore := fs.fcFallback.cache.fileLoads
		fs.mu.Unlock()
		if isGo {
			continue
		}
		matched++

		if mask, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: g1.Face, Glyph: g1.ID, Size: g1.Size}); !ok || mask == nil {
			t.Fatalf("%s: GlyphRasterizer failed on dynamic Fontconfig face", c.name)
		}

		// Repeat same rune and peer rune plus a cross-family lookup: 0 extra FcFontSort calls.
		_ = fs.Layout(string([]rune{c.first, c.peer}), Style{Size: 24, Lang: c.lang}, LayoutOptions{})
		_ = fs.Layout(string(c.first), Style{Size: 20, Lang: c.lang, Family: FontMonospace}, LayoutOptions{})

		fs.mu.Lock()
		fcAfter := fs.fcFallback.cache.fcCalls
		loadsAfter := fs.fcFallback.cache.fileLoads
		fs.mu.Unlock()
		if fcAfter != fcBefore || loadsAfter != loadsBefore {
			t.Fatalf("%s: repeat queries caused extra work: fcCalls %d->%d fileLoads %d->%d",
				c.name, fcBefore, fcAfter, loadsBefore, loadsAfter)
		}
		t.Logf("%s: resolved %s[%d] gid=%d with 0 repeat FcFontSort calls", c.name, path, idx, g1.ID)
	}
	if matched == 0 {
		t.Fatal("expected at least one installed system script font to resolve via FcFontSort")
	}

	// 3. Uncovered noncharacter enters negative cache (0 repeat FcFontSort calls).
	_ = fs.Layout("\U0010FFFD", Style{Size: 16}, LayoutOptions{})
	fs.mu.Lock()
	missBefore := fs.fcFallback.cache.fcCalls
	fs.mu.Unlock()
	_ = fs.Layout("\U0010FFFD", Style{Size: 22}, LayoutOptions{})
	fs.mu.Lock()
	missAfter := fs.fcFallback.cache.fcCalls
	fs.mu.Unlock()
	if missAfter != missBefore {
		t.Fatalf("repeat uncovered rune bypassed negative cache: fcCalls %d->%d", missBefore, missAfter)
	}
}

func TestFontconfigConcurrentFallbackAndCloseRace(t *testing.T) {
	requireFontconfigEnabled(t)

	const (
		workers = 4
		iters   = 4
	)
	systems := make([]*FontSystem, workers*iters)
	rasts := make([]*GlyphRasterizer, workers*iters)
	for i := range systems {
		systems[i] = newFCOnlyFS(t)
		rasts[i] = systems[i].NewGlyphRasterizer()
	}

	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			for iter := range iters {
				idx := i*iters + iter
				fs := systems[idx]
				rast := rasts[idx]
				lang := []string{"zh-Hans", "zh-Hant", "ja", "ko"}[idx%4]
				start := make(chan struct{})
				var inner sync.WaitGroup
				inner.Go(func() {
					<-start
					p := fs.Layout("直骨", Style{Size: 18, Lang: lang}, LayoutOptions{})
					for _, l := range p.Lines {
						for _, g := range l.Glyphs {
							_, _, _, _ = rast.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
						}
					}
				})
				inner.Go(func() {
					<-start
					fs.Close()
					fs.Close()
				})
				close(start)
				inner.Wait()
				rast.Close()
			}
		})
	}
	wg.Wait()
}
