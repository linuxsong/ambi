package text

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

// buildFormat12Cmap builds a minimal Unicode Format 12 cmap mapping each sorted
// (rune, gid) pair (supporting both BMP and supplementary-plane code points).
func buildFormat12Cmap(pairs []struct {
	r   rune
	gid uint32
}) []byte {
	be := binary.BigEndian
	subLen := 16 + len(pairs)*12
	out := make([]byte, 12+subLen)
	// cmap header + single (platform=3, encoding=10) Unicode full repertoire record.
	be.PutUint16(out[0:], 0)
	be.PutUint16(out[2:], 1)
	be.PutUint16(out[4:], 3)
	be.PutUint16(out[6:], 10)
	be.PutUint32(out[8:], 12)

	sub := out[12:]
	be.PutUint16(sub[0:], 12)
	be.PutUint16(sub[2:], 0)
	be.PutUint32(sub[4:], uint32(subLen))
	be.PutUint32(sub[8:], 0)
	be.PutUint32(sub[12:], uint32(len(pairs)))
	for i, p := range pairs {
		off := 16 + i*12
		be.PutUint32(sub[off:], uint32(p.r))
		be.PutUint32(sub[off+4:], uint32(p.r))
		be.PutUint32(sub[off+8:], p.gid)
	}
	return out
}

func writeTestFallbackFont(t *testing.T, dir, name string, pairs []struct {
	r   rune
	gid uint32
}, colrLayers bool) string {
	t.Helper()
	tabs := unpackSFNTTables(t, goregular.TTF)
	tabs["cmap"] = buildFormat12Cmap(pairs)
	if colrLayers {
		colr, cpal := testColorTables(0, uint16(pairs[0].gid), uint16(pairs[0].gid))
		tabs["COLR"] = colr
		tabs["CPAL"] = cpal
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buildTestSFNT(tabs), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDWFallbackUTF16EncodingAndInlineCap(t *testing.T) {
	t.Run("RunesInlineAndSlowPath", func(t *testing.T) {
		var dst [dwFallbackInlineUTF16Cap]uint16

		// Ignorable-only input yields empty without heap allocation.
		got, heap := encodeFallbackRunesUTF16(dst[:], []rune{'\u200D', '\uFE0E'})
		if len(got) != 0 || heap {
			t.Fatalf("ignorable-only: got len=%d heap=%v, want 0, false", len(got), heap)
		}

		// Mixed BMP, surrogate pair, and ignorables fit in inline buffer.
		got, heap = encodeFallbackRunesUTF16(dst[:], []rune{'\u200D', 0x13000, '\uFE0E', 'A'})
		want := []uint16{0xD80C, 0xDC00, 'A'}
		if heap || !slices.Equal(got, want) {
			t.Fatalf("mixed: got %x heap=%v, want %x false", got, heap, want)
		}

		// Exact cap (inline fast path): 8 supplementary runes = 16 UTF-16 code units.
		capRunes := make([]rune, dwFallbackInlineUTF16Cap/2)
		for i := range capRunes {
			capRunes[i] = 0x13000 + rune(i)
		}
		gotCap, heapCap := encodeFallbackRunesUTF16(dst[:], capRunes)
		if heapCap || len(gotCap) != dwFallbackInlineUTF16Cap {
			t.Fatalf("cap=%d: got len=%d heap=%v, want %d false", dwFallbackInlineUTF16Cap, len(gotCap), heapCap, dwFallbackInlineUTF16Cap)
		}

		// cap+1 (heap slow path): 16 BMP + 1 BMP = 17 UTF-16 code units.
		overRunes := make([]rune, dwFallbackInlineUTF16Cap+1)
		for i := range overRunes {
			overRunes[i] = 'a' + rune(i%26)
		}
		gotOver, heapOver := encodeFallbackRunesUTF16(dst[:], overRunes)
		if !heapOver || len(gotOver) != dwFallbackInlineUTF16Cap+1 {
			t.Fatalf("cap+1: got len=%d heap=%v, want %d true", len(gotOver), heapOver, dwFallbackInlineUTF16Cap+1)
		}
		for i, r := range overRunes {
			if gotOver[i] != uint16(r) {
				t.Fatalf("cap+1[%d] = %#x, want %#x", i, gotOver[i], r)
			}
		}
	})

	t.Run("LocaleInlineAndSlowPath", func(t *testing.T) {
		var dst [dwFallbackInlineLocaleCap]uint16

		// Empty locale still returns NUL terminator.
		gotEmpty, heapEmpty := encodeLocaleUTF16NUL(dst[:], "")
		if heapEmpty || !slices.Equal(gotEmpty, []uint16{0}) {
			t.Fatalf("empty locale: got %x heap=%v, want [0] false", gotEmpty, heapEmpty)
		}

		// Embedded NUL truncates cleanly.
		gotNUL, heapNUL := encodeLocaleUTF16NUL(dst[:], "zh-Hans\x00ignored")
		wantZH := []uint16{'z', 'h', '-', 'H', 'a', 'n', 's', 0}
		if heapNUL || !slices.Equal(gotNUL, wantZH) {
			t.Fatalf("embedded NUL: got %x heap=%v, want %x false", gotNUL, heapNUL, wantZH)
		}

		// Exact cap (cap-1 ASCII chars + 1 NUL = cap).
		exactLoc := strings.Repeat("a", dwFallbackInlineLocaleCap-1)
		gotExact, heapExact := encodeLocaleUTF16NUL(dst[:], exactLoc)
		if heapExact || len(gotExact) != dwFallbackInlineLocaleCap || gotExact[len(gotExact)-1] != 0 {
			t.Fatalf("locale cap: len=%d heap=%v nul=%d", len(gotExact), heapExact, gotExact[len(gotExact)-1])
		}

		// cap+1 (cap ASCII chars + 1 NUL = cap+1 -> heap slow path).
		overLoc := strings.Repeat("b", dwFallbackInlineLocaleCap)
		gotOver, heapOver := encodeLocaleUTF16NUL(dst[:], overLoc)
		if !heapOver || len(gotOver) != dwFallbackInlineLocaleCap+1 || gotOver[len(gotOver)-1] != 0 {
			t.Fatalf("locale cap+1: len=%d heap=%v nul=%d", len(gotOver), heapOver, gotOver[len(gotOver)-1])
		}
	})

	t.Run("QueryKeyText", func(t *testing.T) {
		if got := fallbackQueryKeyText([]rune{'\u200D', '\uFE0E'}); got != "" {
			t.Fatalf("ignorable-only key = %q, want empty", got)
		}
		if got := fallbackQueryKeyText([]rune{'A', '\u0301'}); got != "A\u0301" {
			t.Fatalf("plain key = %q, want A+combining", got)
		}
		if got := fallbackQueryKeyText([]rune{'\u200D', 0x13000, '\uFE0E'}); got != string(rune(0x13000)) {
			t.Fatalf("stripped key = %q, want U+13000", got)
		}
	})
}

func TestDWTextSourceStateLogicAndAtomicRefs(t *testing.T) {
	// Text with a supplementary-plane surrogate pair (2 units) + BMP (1 unit) = 3 UTF-16 units.
	st := newDWTextSourceState([]rune{0x13000, 'Z'}, "zh-Hans")
	if st.readingDir != dwReadingDirectionLeftToRight {
		t.Fatalf("readingDir = %d, want 0", st.readingDir)
	}

	// GetTextAtPosition across every valid and out-of-range offset.
	wantAt := []struct {
		pos uint32
		u16 []uint16
		ok  bool
	}{
		{0, []uint16{0xD80C, 0xDC00, 'Z'}, true},
		{1, []uint16{0xDC00, 'Z'}, true},
		{2, []uint16{'Z'}, true},
		{3, nil, false},
		{99, nil, false},
	}
	for _, tc := range wantAt {
		got, ok := st.textAtPosition(tc.pos)
		if ok != tc.ok || !slices.Equal(got, tc.u16) {
			t.Errorf("textAtPosition(%d) = (%x, %v), want (%x, %v)", tc.pos, got, ok, tc.u16, tc.ok)
		}
	}

	// GetTextBeforePosition across every boundary including 0 and >len.
	wantBefore := []struct {
		pos uint32
		u16 []uint16
		ok  bool
	}{
		{0, nil, false},
		{1, []uint16{0xD80C}, true},
		{2, []uint16{0xD80C, 0xDC00}, true},
		{3, []uint16{0xD80C, 0xDC00, 'Z'}, true},
		{4, nil, false},
	}
	for _, tc := range wantBefore {
		got, ok := st.textBeforePosition(tc.pos)
		if ok != tc.ok || !slices.Equal(got, tc.u16) {
			t.Errorf("textBeforePosition(%d) = (%x, %v), want (%x, %v)", tc.pos, got, ok, tc.u16, tc.ok)
		}
	}

	// Locale and number-substitution spans.
	for _, tc := range []struct {
		pos     uint32
		wantLen uint32
	}{
		{0, 3},
		{1, 2},
		{2, 1},
		{3, 0},
		{10, 0},
	} {
		nLoc, loc := st.localeAtPosition(tc.pos)
		nNum := st.numberSubstitutionAtPosition(tc.pos)
		if nLoc != tc.wantLen || nNum != tc.wantLen || len(loc) == 0 || loc[len(loc)-1] != 0 {
			t.Errorf("pos=%d: locale=(%d,%x) num=%d, want len=%d", tc.pos, nLoc, loc, nNum, tc.wantLen)
		}
	}

	// Concurrent AddRef/Release stress + single-free transition + underflow guard.
	const workers = 16
	const iters = 200
	var freedCount atomic.Int32
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range iters {
				if n := st.addRef(); n < 2 {
					t.Errorf("addRef returned %d, want >= 2", n)
				}
				if _, freed := st.release(); freed {
					freedCount.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if freedCount.Load() != 0 {
		t.Fatalf("premature free during balanced addRef/release: %d", freedCount.Load())
	}
	rem, freed := st.release()
	if rem != 0 || !freed {
		t.Fatalf("final release = (%d, %v), want (0, true)", rem, freed)
	}
	// Extra releases must never underflow, and addRef must never resurrect a zero refcount.
	for range 4 {
		rem, freed = st.release()
		if rem != 0 || freed {
			t.Fatalf("underflow release = (%d, %v), want (0, false)", rem, freed)
		}
		if n := st.addRef(); n != 0 {
			t.Fatalf("addRef after zero = %d, want 0", n)
		}
	}

	// Int32 max saturation guard and nil safety.
	var maxRef atomic.Int32
	maxRef.Store(math.MaxInt32)
	if got := dwAtomicAddRef(&maxRef); got != math.MaxInt32 {
		t.Fatalf("max ref saturation = %d, want %d", got, math.MaxInt32)
	}
	var nilState *dwTextSourceState
	if nilState.addRef() != 0 {
		t.Fatal("nil addRef != 0")
	}
	if rem, freed := nilState.release(); rem != 0 || freed {
		t.Fatal("nil release != (0, false)")
	}
	if _, ok := nilState.textAtPosition(0); ok {
		t.Fatal("nil textAtPosition returned ok=true")
	}
	if _, ok := nilState.textBeforePosition(1); ok {
		t.Fatal("nil textBeforePosition returned ok=true")
	}
	if n, loc := nilState.localeAtPosition(0); n != 0 || loc != nil {
		t.Fatal("nil localeAtPosition returned non-zero")
	}
	if nilState.numberSubstitutionAtPosition(0) != 0 {
		t.Fatal("nil numberSubstitutionAtPosition returned non-zero")
	}
	if dwAtomicAddRef(nil) != 0 {
		t.Fatal("dwAtomicAddRef(nil) != 0")
	}
	if rem, freed := dwAtomicRelease(nil); rem != 0 || freed {
		t.Fatal("dwAtomicRelease(nil) != (0, false)")
	}
}

func TestDWFallbackBoundedCachesCapAndSlowPath(t *testing.T) {
	t.Run("BoundedKeySetCapAndEviction", func(t *testing.T) {
		const capacity = 4
		s := newBoundedKeySet[int](capacity)

		// Fill up to exact cap: zero evictions.
		for i := range capacity {
			if _, ev := s.add(i); ev {
				t.Fatalf("unexpected eviction at i=%d (cap=%d)", i, capacity)
			}
		}
		if s.len() != capacity {
			t.Fatalf("len = %d, want %d", s.len(), capacity)
		}
		// Duplicate insert at capacity does not evict.
		if _, ev := s.add(2); ev || s.len() != capacity {
			t.Fatalf("duplicate at cap evicted=%v len=%d", ev, s.len())
		}

		// cap+1 through 2*cap+1 exercises FIFO eviction and ring wraparound.
		for i := capacity; i <= capacity*2+1; i++ {
			wantEvict := i - capacity
			evK, ev := s.add(i)
			if !ev || evK != wantEvict {
				t.Fatalf("add(%d): evicted=(%d,%v), want (%d,true)", i, evK, ev, wantEvict)
			}
			if s.has(wantEvict) {
				t.Fatalf("evicted key %d still present", wantEvict)
			}
			if !s.has(i) || s.len() != capacity {
				t.Fatalf("new key %d missing or len=%d != %d", i, s.len(), capacity)
			}
		}

		// Zero capacity is a safe no-op; zero-value struct with positive cap lazily allocates map.
		zero := newBoundedKeySet[int](0)
		if _, ev := zero.add(1); ev || zero.has(1) || zero.len() != 0 {
			t.Fatalf("zero-cap set mutated: has=%v len=%d", zero.has(1), zero.len())
		}
		lazy := boundedKeySet[int]{cap: 2}
		if _, ev := lazy.add(42); ev || !lazy.has(42) || lazy.len() != 1 {
			t.Fatalf("lazy set add failed: has=%v len=%d", lazy.has(42), lazy.len())
		}
	})

	t.Run("BoundedMapCapAndEviction", func(t *testing.T) {
		const capacity = 3
		m := newBoundedMap[string, int](capacity)

		for i, k := range []string{"a", "b", "c"} {
			if _, _, ev := m.put(k, i); ev {
				t.Fatalf("unexpected eviction at %q", k)
			}
		}
		// Updating existing key at cap keeps slot without evicting.
		if _, _, ev := m.put("b", 20); ev || m.len() != capacity {
			t.Fatalf("update at cap evicted=%v len=%d", ev, m.len())
		}
		if v, ok := m.get("b"); !ok || v != 20 {
			t.Fatalf("updated value = (%d,%v), want (20,true)", v, ok)
		}

		// cap+1 evicts "a", then wraparound evicts "b", "c", "d".
		for idx, pair := range []struct {
			k, evict string
			evictVal int
		}{
			{"d", "a", 0},
			{"e", "b", 20},
			{"f", "c", 2},
			{"g", "d", 3},
		} {
			evK, evV, ev := m.put(pair.k, capacity+idx)
			if !ev || evK != pair.evict || evV != pair.evictVal {
				t.Fatalf("put(%q): evicted=(%q,%d,%v), want (%q,%d,true)", pair.k, evK, evV, ev, pair.evict, pair.evictVal)
			}
			if _, ok := m.get(pair.evict); ok {
				t.Fatalf("evicted key %q still present", pair.evict)
			}
			if m.len() != capacity {
				t.Fatalf("len=%d, want %d", m.len(), capacity)
			}
		}

		zero := newBoundedMap[string, int](0)
		if _, _, ev := zero.put("x", 1); ev || zero.len() != 0 {
			t.Fatal("zero-cap map mutated")
		}
		if _, ok := zero.get("x"); ok {
			t.Fatal("zero-cap map returned hit")
		}
		lazy := boundedMap[string, int]{cap: 2}
		if _, _, ev := lazy.put("k", 7); ev || lazy.len() != 1 {
			t.Fatalf("lazy map put failed: len=%d", lazy.len())
		}
		if v, ok := lazy.get("k"); !ok || v != 7 {
			t.Fatalf("lazy map get = (%d,%v), want (7,true)", v, ok)
		}
	})

	t.Run("CanonicalWinFontPath", func(t *testing.T) {
		cases := [][2]string{
			{`C:\Windows\Fonts\SegUIHis.ttf`, `c:\windows\fonts\seguihis.ttf`},
			{`c:/WINDOWS/Fonts//SEGUIHIS.TTF`, `c:\windows\fonts\seguihis.ttf`},
			{`  \\server\share\\Fonts\Custom.OTF `, `\\server\share\fonts\custom.otf`},
			{"   ", ""},
		}
		for _, tc := range cases {
			if got := canonicalWinFontPath(tc[0]); got != tc[1] {
				t.Errorf("canonicalWinFontPath(%q) = %q, want %q", tc[0], got, tc[1])
			}
		}
	})
}

func TestDWFallbackIntegrationDedupCmapColorAndGotextIsolation(t *testing.T) {
	dir := t.TempDir()
	const (
		rareA    = rune(0x13000) // Egyptian Hieroglyph A001 (supplementary plane)
		rareB    = rune(0x13001) // Covered by the same fallback font
		missRune = rune(0x13009) // Never covered by any font
		colrRune = rune(0x1F9E0) // Emoji-range rune for COLRv0 color face test
	)
	rareFont := writeTestFallbackFont(t, dir, "RareScript.ttf", []struct {
		r   rune
		gid uint32
	}{
		{rareA, 36},
		{rareB, 37},
	}, false)
	wrongFont := writeTestFallbackFont(t, dir, "WrongFont.ttf", []struct {
		r   rune
		gid uint32
	}{
		{0x13050, 36},
	}, false)
	colorFont := writeTestFallbackFont(t, dir, "ColorFallback.ttf", []struct {
		r   rune
		gid uint32
	}{
		{colrRune, 36},
	}, true)

	// Use an alternate separator form to verify path canonicalization deduplicates
	// across different spellings of the same file.
	rareFontAlt := filepath.ToSlash(rareFont)

	t.Run("StaticPriorityAndZeroRepeatCOMAndFileLoad", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.directWrite = true
		st := newDWFallbackState()
		st.cache = newDWFallbackCache(4, 3, 4)
		var queried []string
		st.queryFn = func(q dwFallbackQuery) (dwFallbackResult, bool) {
			queried = append(queried, q.locale)
			if len(q.utf16) == 2 && q.utf16[0] == 0xD80C && q.utf16[1] == 0xDC00 {
				return dwFallbackResult{path: rareFont, index: 0}, true
			}
			if len(q.utf16) == 2 && q.utf16[0] == 0xD80C && q.utf16[1] == 0xDC01 {
				return dwFallbackResult{path: rareFontAlt, index: 0}, true
			}
			return dwFallbackResult{}, false
		}
		fs.dwFallback = st

		// 1. Static chain (Go font) handles ASCII with 0 fallback queries.
		_ = fs.Layout("Hello static ASCII", Style{Size: 16}, LayoutOptions{})
		if st.cache.comCalls != 0 || st.cache.fileLoads != 0 {
			t.Fatalf("static chain triggered fallback: comCalls=%d fileLoads=%d", st.cache.comCalls, st.cache.fileLoads)
		}

		// 2. First rare character triggers 1 query and 1 file metadata read.
		p1 := fs.Layout(string(rareA), Style{Size: 16, Lang: "en-US"}, LayoutOptions{})
		if len(p1.Lines) != 1 || len(p1.Lines[0].Glyphs) != 1 || p1.Lines[0].Glyphs[0].ID != 36 {
			t.Fatalf("first rare layout unexpected: %+v", p1.Lines)
		}
		if st.cache.comCalls != 1 || st.cache.fileLoads != 1 {
			t.Fatalf("after first rare: comCalls=%d fileLoads=%d, want 1, 1", st.cache.comCalls, st.cache.fileLoads)
		}

		// 3. Second query for same rune or another rune in the same fallback font
		// hits ch.faces directly with 0 additional COM queries and 0 file loads.
		p2 := fs.Layout(string([]rune{rareA, rareB}), Style{Size: 20, Lang: "en-US"}, LayoutOptions{})
		if len(p2.Lines) != 1 || len(p2.Lines[0].Glyphs) != 2 ||
			p2.Lines[0].Glyphs[0].ID != 36 || p2.Lines[0].Glyphs[1].ID != 37 {
			t.Fatalf("second rare layout unexpected: %+v", p2.Lines)
		}
		if st.cache.comCalls != 1 || st.cache.fileLoads != 1 {
			t.Fatalf("repeat query in same chain caused extra work: comCalls=%d fileLoads=%d", st.cache.comCalls, st.cache.fileLoads)
		}

		// 4. Different family chain hits the cross-chain positive query cache (0 COM, 0 file loads).
		p3 := fs.Layout(string(rareA), Style{Size: 16, Family: FontMonospace, Lang: "en-US"}, LayoutOptions{})
		if len(p3.Lines) != 1 || len(p3.Lines[0].Glyphs) != 1 || p3.Lines[0].Glyphs[0].ID != 36 {
			t.Fatalf("cross-chain layout unexpected: %+v", p3.Lines)
		}
		if st.cache.comCalls != 1 || st.cache.fileLoads != 1 {
			t.Fatalf("cross-chain repeat caused extra work: comCalls=%d fileLoads=%d", st.cache.comCalls, st.cache.fileLoads)
		}

		// 5. Querying rareB on a brand-new weight chain uses alternate path spelling
		// and deduplicates the metadata load via canonicalWinFontPath.
		p4 := fs.Layout(string(rareB), Style{Size: 16, Weight: WeightBold, Lang: "en-US"}, LayoutOptions{})
		if len(p4.Lines) != 1 || len(p4.Lines[0].Glyphs) != 1 || p4.Lines[0].Glyphs[0].ID != 37 {
			t.Fatalf("bold chain layout unexpected: %+v", p4.Lines)
		}
		if st.cache.comCalls != 2 || st.cache.fileLoads != 1 {
			t.Fatalf("canonical path dedup failed: comCalls=%d fileLoads=%d, want 2, 1", st.cache.comCalls, st.cache.fileLoads)
		}
		// Bold chain must synthesize bold when fallback face is Regular (400).
		fs.mu.Lock()
		boldRec := fs.faces[p4.Lines[0].Glyphs[0].Face-1]
		isSynthBold := boldRec != nil && boldRec.syntheticBold
		fs.mu.Unlock()
		if !isSynthBold {
			t.Fatal("expected synthetic bold twin for Regular fallback face in Bold chain")
		}

		// 5b. Italic chain synthesizes oblique when fallback face is upright.
		p5 := fs.Layout(string(rareA), Style{Size: 16, Italic: true, Lang: "en-US"}, LayoutOptions{})
		if len(p5.Lines) != 1 || len(p5.Lines[0].Glyphs) != 1 || p5.Lines[0].Glyphs[0].ID != 36 {
			t.Fatalf("italic chain layout unexpected: %+v", p5.Lines)
		}
		fs.mu.Lock()
		italRec := fs.faces[p5.Lines[0].Glyphs[0].Face-1]
		isOblique := italRec != nil && italRec.oblique && !italRec.italic
		fs.mu.Unlock()
		if !isOblique {
			t.Fatal("expected synthetic oblique twin for upright fallback face in Italic chain")
		}

		// 6. Lock-free GlyphRasterizer renders the dynamically added fallback face cleanly.
		rast := fs.NewGlyphRasterizer()
		defer rast.Close()
		g := p1.Lines[0].Glyphs[0]
		if mask, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); !ok || mask == nil {
			t.Fatal("GlyphRasterizer failed on dynamically resolved fallback face")
		}
	})

	t.Run("CmapGateAndNegativeCacheCap", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.directWrite = true
		st := newDWFallbackState()
		// Small negative cache cap (3) to hit cap and cap+1 eviction through FontSystem.Layout.
		st.cache = newDWFallbackCache(4, 3, 4)
		st.queryFn = func(q dwFallbackQuery) (dwFallbackResult, bool) {
			// Return a font whose cmap does NOT cover missRune to verify the cmap gate.
			if len(q.utf16) == 2 && q.utf16[0] == 0xD80C && q.utf16[1] == 0xDC09 {
				return dwFallbackResult{path: wrongFont, index: 0}, true
			}
			return dwFallbackResult{}, false
		}
		fs.dwFallback = st

		beforeFaces := len(fs.faces)
		// First miss hits queryFn once, fails cmap gate without registering/loading wrongFont.
		p := fs.Layout(string(missRune), Style{Size: 16}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 || p.Lines[0].Glyphs[0].ID != 0 {
			t.Fatalf("uncovered glyph unexpected: %+v", p.Lines)
		}
		if st.cache.comCalls != 1 {
			t.Fatalf("missRune comCalls = %d, want 1", st.cache.comCalls)
		}
		if len(fs.faces) != beforeFaces {
			t.Fatalf("cmap-rejected font registered new face: before=%d after=%d", beforeFaces, len(fs.faces))
		}
		// Repeat query for missRune must hit negative cache (0 COM calls).
		_ = fs.Layout(string(missRune), Style{Size: 20}, LayoutOptions{})
		if st.cache.comCalls != 1 {
			t.Fatalf("repeat missRune bypassed negative cache: comCalls=%d, want 1", st.cache.comCalls)
		}

		// Fill negative cache to cap (3), then push cap+1 to evict missRune.
		_ = fs.Layout(string(rune(0x1300A)), Style{Size: 16}, LayoutOptions{})
		_ = fs.Layout(string(rune(0x1300B)), Style{Size: 16}, LayoutOptions{})
		if st.cache.misses.len() != 3 || st.cache.comCalls != 3 {
			t.Fatalf("at cap: misses=%d comCalls=%d, want 3, 3", st.cache.misses.len(), st.cache.comCalls)
		}
		_ = fs.Layout(string(rune(0x1300C)), Style{Size: 16}, LayoutOptions{})
		if st.cache.misses.len() != 3 || st.cache.comCalls != 4 {
			t.Fatalf("at cap+1: misses=%d comCalls=%d, want 3, 4", st.cache.misses.len(), st.cache.comCalls)
		}
		// After eviction, querying missRune triggers queryFn again (bounded FIFO worked).
		_ = fs.Layout(string(missRune), Style{Size: 24}, LayoutOptions{})
		if st.cache.comCalls != 5 {
			t.Fatalf("evicted missRune did not re-query: comCalls=%d, want 5", st.cache.comCalls)
		}
	})

	t.Run("MissingFileAndRegisteredPathAlignmentAndLazyInit", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.directWrite = true

		// Pre-register rareFont so matchRegisteredPath aligns an alternate path spelling.
		fs.mu.Lock()
		pre := fs.register(&faceRec{family: "RareScript", weight: WeightRegular, width: 5, path: rareFont, index: 0})
		fs.mu.Unlock()

		st := newDWFallbackState()
		missingPath := filepath.Join(dir, "missing-font.ttf")
		st.queryFn = func(q dwFallbackQuery) (dwFallbackResult, bool) {
			if len(q.utf16) == 2 && q.utf16[0] == 0xD80C && q.utf16[1] == 0xDC00 {
				return dwFallbackResult{path: strings.ToUpper(rareFontAlt), index: 0}, true
			}
			return dwFallbackResult{path: missingPath, index: 0}, true
		}
		fs.dwFallback = st

		// Querying an unopenable font file caches the failure and skips repeat opens.
		_ = fs.Layout(string(missRune), Style{Size: 16}, LayoutOptions{})
		if st.cache.fileLoads != 1 {
			t.Fatalf("missing file loads = %d, want 1", st.cache.fileLoads)
		}
		_ = fs.Layout(string(missRune), Style{Size: 20}, LayoutOptions{})
		if st.cache.fileLoads != 1 || st.cache.comCalls != 1 {
			t.Fatalf("repeat missing file did extra work: comCalls=%d fileLoads=%d", st.cache.comCalls, st.cache.fileLoads)
		}

		// Alternate path spelling aligns with the already-registered faceRec path.
		p := fs.Layout(string(rareA), Style{Size: 16}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 || p.Lines[0].Glyphs[0].Face != pre.id {
			t.Fatalf("registered path alignment failed: got %+v, want face %d", p.Lines, pre.id)
		}

		// Lazy ensureDWFallback on a FontSystem without pre-populated dwFallback.
		fsLazy := newGoFS(t)
		fsLazy.directWrite = true
		_ = fsLazy.Layout(string(missRune), Style{Size: 16}, LayoutOptions{})
		fsLazy.mu.Lock()
		lazyInit := fsLazy.dwFallback != nil && fsLazy.dwFallback.cache.misses.len() == 1
		fsLazy.mu.Unlock()
		if !lazyInit {
			t.Fatal("lazy ensureDWFallback did not initialize fallback state and negative cache")
		}
		fsLazy.Close()
		fsLazy.mu.Lock()
		cleared := fsLazy.dwFallback == nil
		fsLazy.mu.Unlock()
		if !cleared {
			t.Fatal("FontSystem.Close did not clear dwFallback")
		}
	})

	t.Run("ColorLayersSkipsDWFaceAndRespectsTextPresentation", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.directWrite = true
		st := newDWFallbackState()
		st.queryFn = func(q dwFallbackQuery) (dwFallbackResult, bool) {
			return dwFallbackResult{path: colorFont, index: 0}, true
		}
		fs.dwFallback = st

		// Explicit text presentation (U+FE0E) sets allowEmoji=false, so a color
		// fallback face must be rejected without poisoning emoji queries.
		pText := fs.Layout(string([]rune{colrRune, 0xFE0E}), Style{Size: 16}, LayoutOptions{})
		if len(pText.Lines) != 1 || len(pText.Lines[0].Glyphs) == 0 {
			t.Fatalf("text presentation layout empty: %+v", pText.Lines)
		}
		if fs.ColorFormat(pText.Lines[0].Glyphs[0].Face) != NoColor {
			t.Fatal("U+FE0E text presentation unexpectedly accepted a color fallback face")
		}

		// Default emoji presentation sets allowEmoji=true: color fallback is accepted
		// with ColorLayers and skips DirectWrite shaping-only loading (canUseDirectWrite==false).
		pEmoji := fs.Layout(string(colrRune), Style{Size: 24}, LayoutOptions{})
		if len(pEmoji.Lines) != 1 || len(pEmoji.Lines[0].Glyphs) != 1 {
			t.Fatalf("emoji layout unexpected: %+v", pEmoji.Lines)
		}
		g := pEmoji.Lines[0].Glyphs[0]
		if fs.ColorFormat(g.Face) != ColorLayers {
			t.Fatalf("ColorFormat = %v, want ColorLayers", fs.ColorFormat(g.Face))
		}
		fs.mu.Lock()
		rec := fs.faces[g.Face-1]
		canDW := fs.canUseDirectWrite(rec)
		hasDW := rec != nil && rec.dw != nil
		hasCOLR := rec != nil && rec.colr != nil
		fs.mu.Unlock()
		if canDW || hasDW {
			t.Fatalf("ColorLayers fallback must skip dwFace: canDW=%v hasDW=%v", canDW, hasDW)
		}
		if !hasCOLR {
			t.Fatal("ColorLayers fallback did not load COLRv0 table")
		}
		if layers := fs.GlyphLayers(g.Face, g.ID); len(layers) == 0 {
			t.Fatal("ColorLayers fallback returned 0 glyph layers")
		}
	})

	t.Run("DisabledDirectWriteGotextIsolation", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.directWrite = false
		st := newDWFallbackState()
		st.queryFn = func(dwFallbackQuery) (dwFallbackResult, bool) {
			t.Fatal("DirectWrite fallback invoked while directWrite is disabled")
			return dwFallbackResult{}, false
		}
		fs.dwFallback = st

		_ = fs.Layout(string(rareA), Style{Size: 16}, LayoutOptions{})
		if st.cache.comCalls != 0 {
			t.Fatalf("comCalls = %d, want 0", st.cache.comCalls)
		}
	})

	t.Run("FallbackLocaleSelection", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.directWrite = true
		fs.langs = []string{"en-US", "ja"}
		chDefault := fs.chainFor(WeightRegular, "", false, "")
		chUrdu := fs.chainFor(WeightRegular, "", false, "ur-PK")
		if chUrdu.key.lang != "ur" {
			t.Fatalf("chainLang(ur-PK) under directWrite = %q, want ur", chUrdu.key.lang)
		}
		if got := fs.fallbackLocaleDW(chDefault, []rune{'\u4E00'}); got != "ja" {
			t.Fatalf("CJK default locale = %q, want ja", got)
		}
		if got := fs.fallbackLocaleDW(chDefault, []rune{rareA}); got != "en-US" {
			t.Fatalf("non-CJK default locale = %q, want en-US", got)
		}
		if got := fs.fallbackLocaleDW(chUrdu, []rune{0x0627}); got != "ur" {
			t.Fatalf("explicit Urdu locale = %q, want ur", got)
		}
		fs.langs = nil
		if got := fs.fallbackLocaleDW(chDefault, []rune{rareA}); got != "" {
			t.Fatalf("no-lang non-CJK locale = %q, want empty", got)
		}
	})

	t.Run("ConcurrentRasterAndCloseRace", func(t *testing.T) {
		for range 10 {
			fs := newGoFS(t)
			fs.directWrite = true
			st := newDWFallbackState()
			st.queryFn = func(dwFallbackQuery) (dwFallbackResult, bool) {
				return dwFallbackResult{path: rareFont, index: 0}, true
			}
			fs.dwFallback = st
			p := fs.Layout(string(rareA), Style{Size: 20}, LayoutOptions{})
			g := p.Lines[0].Glyphs[0]
			key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}
			rast := fs.NewGlyphRasterizer()

			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				<-start
				fs.Close()
				fs.Close()
			})
			wg.Go(func() {
				<-start
				for range 16 {
					_, _, _, _ = rast.RasterizeGlyph(key)
				}
			})
			close(start)
			wg.Wait()
			rast.Close()
		}
	})
}
