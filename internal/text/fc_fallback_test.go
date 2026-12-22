package text

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestFCLangTagMapping(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"zh", "zh-cn"},
		{"zh-CN", "zh-cn"},
		{"zh-SG", "zh-cn"},
		{"zh-Hans", "zh-cn"},
		{"zh-hans", "zh-cn"},
		{"zh-Hans-CN", "zh-cn"},
		{"zh-Hans-HK", "zh-cn"},
		{"zh-TW", "zh-tw"},
		{"zh-Hant", "zh-tw"},
		{"zh-Hant-TW", "zh-tw"},
		{"zh-HK", "zh-hk"},
		{"zh-MO", "zh-hk"},
		{"zh-Hant-HK", "zh-hk"},
		{"yue", "zh-hk"},
		{"yue-Hans", "zh-cn"},
		{"ZH_tw", "zh-tw"},
		{"zh_CN.UTF-8", "zh-cn"},
		{"ja", "ja"},
		{"JA_jp.UTF-8", "ja"},
		{"ko", "ko"},
		{"ko-KR", "ko"},
		{"ar", "ar"},
		{"he", "he"},
		{"en-US", "en-us"},
		{"pa-PK", "pa-pk"},
		{"pa-IN", "pa-in"},
		{"sr-Latn-RS", "sr-rs"},
		{"sr-Cyrl", "sr"},
		{"zh-Hans\x00ignored", "zh-cn"},
		{"ar\x00fr", "ar"},
		{"\x00zh-TW", ""},
		{"   zh-Hant   ", "zh-tw"},
		{"C", ""},
		{"POSIX", ""},
		{"english", ""},
		{"123", ""},
		{"de_DE@euro", "de-de"},
	}
	for _, tc := range cases {
		if got := fcLangTag(tc.in); got != tc.want {
			t.Errorf("fcLangTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// Verify mapping is idempotent on every emitted Fontconfig tag.
	for _, tc := range cases {
		mapped := fcLangTag(tc.in)
		if again := fcLangTag(mapped); again != mapped {
			t.Errorf("fcLangTag not idempotent: fcLangTag(%q) = %q, want %q", mapped, again, mapped)
		}
	}
}

func TestFCWeightSlantSFNTAndIndex(t *testing.T) {
	weightCases := []struct {
		css  Weight
		want int32
	}{
		{0, fcWeightRegular},
		{50, fcWeightThin},
		{100, fcWeightThin},
		{150, 20},
		{200, fcWeightExtraLight},
		{300, fcWeightLight},
		{350, 65},
		{400, fcWeightRegular},
		{500, fcWeightMedium},
		{600, fcWeightSemiBold},
		{700, fcWeightBold},
		{800, fcWeightExtraBold},
		{900, fcWeightBlack},
		{950, fcWeightBlack},
	}
	for _, tc := range weightCases {
		if got := fcFontWeight(tc.css); got != tc.want {
			t.Errorf("fcFontWeight(%d) = %d, want %d", tc.css, got, tc.want)
		}
	}
	if fcFontSlant(false) != fcSlantRoman || fcFontSlant(true) != fcSlantItalic {
		t.Fatalf("unexpected slant values: roman=%d italic=%d", fcFontSlant(false), fcFontSlant(true))
	}

	for path, want := range map[string]bool{
		"/usr/share/fonts/a.ttf":   true,
		"/usr/share/fonts/a.TTF":   true,
		"/usr/share/fonts/a.ttc":   true,
		"/usr/share/fonts/a.otf":   true,
		"/usr/share/fonts/a.OTF":   true,
		"/usr/share/fonts/a.otc":   true,
		"/usr/share/fonts/a.pfb":   false,
		"/usr/share/fonts/a.pcf":   false,
		"/usr/share/fonts/a.bdf":   false,
		"/usr/share/fonts/a.woff":  false,
		"/usr/share/fonts/a.woff2": false,
		"/usr/share/fonts/README":  false,
		"/usr/share/fonts/a.txt":   false,
		"":                         false,
	} {
		if got := isSFNTFontPath(path); got != want {
			t.Errorf("isSFNTFontPath(%q) = %v, want %v", path, got, want)
		}
	}

	for idx, want := range map[int32]int{
		0:       0,
		2:       2,
		0x10002: 2,
		0x30000: 0,
		0x2ffff: 0xffff,
	} {
		if got := normalizeFCFaceIndex(idx); got != want {
			t.Errorf("normalizeFCFaceIndex(%#x) = %d, want %d", idx, got, want)
		}
	}

	if idx, ok := fcCanAttemptCandidate(fcFallbackCandidate{path: "/tmp/a.ttf", index: -1}, false); ok || idx != 0 {
		t.Fatalf("negative index accepted: idx=%d ok=%v", idx, ok)
	}
	if int64(math.MaxInt) > math.MaxInt32 {
		over := int64(math.MaxInt32) + 1
		if idx, ok := fcCanAttemptCandidate(fcFallbackCandidate{path: "/tmp/a.ttf", index: int(over)}, false); ok || idx != 0 {
			t.Fatalf("overflow index accepted: idx=%d ok=%v", idx, ok)
		}
	}
	if idx, ok := fcCanAttemptCandidate(fcFallbackCandidate{path: "/tmp/a.ttf", index: 0x20003}, false); !ok || idx != 3 {
		t.Fatalf("named-instance TTC index = (%d, %v), want (3, true)", idx, ok)
	}
}

func TestFCFallbackExtractRunesInlineAndSlowPath(t *testing.T) {
	var dst [fcFallbackInlineRunesCap]rune

	got, heap := extractFCFallbackRunes(dst[:], []rune{'\u200D', '\uFE0E'})
	if len(got) != 0 || heap {
		t.Fatalf("ignorable-only input = (%v, %v), want (nil, false)", got, heap)
	}
	got, heap = extractFCFallbackRunes(dst[:], []rune{'\u200D', '\uFE0E', -1, 0x110000})
	if len(got) != 0 || heap {
		t.Fatalf("ignorable/invalid input = (%v, %v), want (nil, false)", got, heap)
	}

	// Duplicates, invalid runes, and ignorables are stripped without heap allocation.
	got, heap = extractFCFallbackRunes(dst[:], []rune{'\u200D', 'A', '\uFE0F', 'A', 0x13000, -5, 'B', 0x13000})
	if heap || !slices.Equal(got, []rune{'A', 0x13000, 'B'}) {
		t.Fatalf("deduped runes = (%x, %v), want ([41 13000 42], false)", got, heap)
	}

	// Exact cap (inline fast path): 16 unique runes stay on the stack buffer.
	exact := make([]rune, fcFallbackInlineRunesCap)
	for i := range exact {
		exact[i] = 0x13000 + rune(i)
	}
	gotExact, heapExact := extractFCFallbackRunes(dst[:], exact)
	if heapExact || len(gotExact) != fcFallbackInlineRunesCap || !slices.Equal(gotExact, exact) {
		t.Fatalf("cap=%d: len=%d heap=%v", fcFallbackInlineRunesCap, len(gotExact), heapExact)
	}

	// cap+1 (heap slow path): 17 unique runes trigger heap growth.
	over := make([]rune, fcFallbackInlineRunesCap+1)
	for i := range over {
		over[i] = 0x13000 + rune(i)
	}
	gotOver, heapOver := extractFCFallbackRunes(dst[:], over)
	if !heapOver || len(gotOver) != fcFallbackInlineRunesCap+1 || !slices.Equal(gotOver, over) {
		t.Fatalf("cap+1: len=%d heap=%v", len(gotOver), heapOver)
	}

	// Double-growth path past 2*cap confirms subsequent appends stay on heap.
	big := make([]rune, fcFallbackInlineRunesCap*2+3)
	for i := range big {
		big[i] = 0x13000 + rune(i)
	}
	gotBig, heapBig := extractFCFallbackRunes(dst[:], big)
	if !heapBig || !slices.Equal(gotBig, big) {
		t.Fatalf("big cluster: len=%d heap=%v", len(gotBig), heapBig)
	}
}

func TestFCFallbackLocaleSelection(t *testing.T) {
	fs := newGoFS(t)
	defer fs.Close()
	fs.system = true
	fs.langs = []string{"en-US", "ja"}
	st := newFCFallbackState()
	st.queryFn = func(fcFallbackQuery) ([]fcFallbackCandidate, bool) { return nil, false }
	fs.fcFallback = st

	chDefault := fs.chainFor(WeightRegular, "", false, "")
	chEnUS := fs.chainFor(WeightRegular, "", false, "en-US")
	chPaPK := fs.chainFor(WeightRegular, "", false, "pa-PK")
	chPaIN := fs.chainFor(WeightRegular, "", false, "pa-IN")
	chZhHans := fs.chainFor(WeightRegular, "", false, "zh-Hans")
	chZhHant := fs.chainFor(WeightRegular, "", false, "zh-TW")
	chZhHK := fs.chainFor(WeightRegular, "", false, "zh-HK")

	if chPaPK.key.lang != "pa-PK" || chPaIN.key.lang != "pa-IN" || chPaPK == chPaIN {
		t.Fatalf("regional chains collided: pa-PK=%q pa-IN=%q same=%v", chPaPK.key.lang, chPaIN.key.lang, chPaPK == chPaIN)
	}
	if chEnUS.key.lang != "en-US" {
		t.Fatalf("chainLang(en-US) = %q, want en-US", chEnUS.key.lang)
	}

	cases := []struct {
		name string
		ch   *chain
		r    rune
		want string
	}{
		{"han_default_preferred_ja", chDefault, '\u4E00', "ja"},
		{"han_explicit_zh_hans", chZhHans, '\u4E00', "zh-cn"},
		{"han_explicit_zh_hant", chZhHant, '\u4E00', "zh-tw"},
		{"han_explicit_zh_hk", chZhHK, '\u4E00', "zh-hk"},
		{"bopomofo_explicit_zh_hant", chZhHant, '\u3105', "zh-tw"},
		{"hiragana_en_defaults_ja", chEnUS, '\u3042', "ja"},
		{"hangul_default_defaults_ko", chDefault, '\uAC00', "ko"},
		{"non_cjk_pa_pk", chPaPK, 0x0627, "pa-pk"},
		{"non_cjk_pa_in", chPaIN, 0x0A05, "pa-in"},
	}
	for _, tc := range cases {
		if got := fs.fallbackLocaleFC(tc.ch, []rune{tc.r}); got != tc.want {
			t.Errorf("%s: fallbackLocaleFC = %q, want %q", tc.name, got, tc.want)
		}
	}

	fs.langs = nil
	if got := fs.fallbackLocaleFC(chDefault, []rune{'\u4E00'}); got != "zh-cn" {
		t.Fatalf("no-lang Han locale = %q, want zh-cn", got)
	}
}

func TestFCFallbackStateMachineAndCaches(t *testing.T) {
	dir := t.TempDir()
	const (
		rareA    = rune(0x13000)
		rareB    = rune(0x13001)
		missRune = rune(0x13009)
		colrRune = rune(0x1F9E0)
		varRune  = rune(0x13020)
	)
	rareFont := writeTestFallbackFont(t, dir, "RareFC.ttf", []struct {
		r   rune
		gid uint32
	}{
		{rareA, 36},
		{rareB, 37},
	}, false)
	wrongFont := writeTestFallbackFont(t, dir, "WrongFC.ttf", []struct {
		r   rune
		gid uint32
	}{
		{0x13050, 36},
	}, false)
	// Broken maxp table lets standalone cmap succeed while fs.load fails,
	// verifying coversAll rejects unloadable faces and moves to the next candidate.
	brokenTabs := unpackSFNTTables(t, goregular.TTF)
	brokenTabs["cmap"] = buildFormat12Cmap([]struct {
		r   rune
		gid uint32
	}{{rareA, 36}})
	brokenTabs["maxp"] = brokenTabs["maxp"][:2]
	brokenFont := filepath.Join(dir, "BrokenMaxpFC.ttf")
	if err := os.WriteFile(brokenFont, buildTestSFNT(brokenTabs), 0o600); err != nil {
		t.Fatal(err)
	}
	colorFont := writeTestFallbackFont(t, dir, "ColorFC.ttf", []struct {
		r   rune
		gid uint32
	}{
		{colrRune, 36},
	}, true)
	colorRareFont := writeTestFallbackFont(t, dir, "ColorRareFC.ttf", []struct {
		r   rune
		gid uint32
	}{
		{rareA, 38},
	}, true)

	// Build a variable font with wght [100..900] covering varRune.
	varTabs := goRegularTablesMap(t)
	varTabs["cmap"] = buildFormat12Cmap([]struct {
		r   rune
		gid uint32
	}{{varRune, 39}})
	varTabs["fvar"] = buildTestFvarTable([]struct {
		tag              ot.Tag
		min, def, maxVal float32
	}{
		{tag: tagWght, min: 100, def: 400, maxVal: 900},
	})
	varFontPath := filepath.Join(dir, "VarFC.ttf")
	if err := os.WriteFile(varFontPath, buildTestSFNT(varTabs), 0o600); err != nil {
		t.Fatal(err)
	}

	boldSrc := cloneSFNTWithOverrides(t, gobold.TTF, fontOverride{weight: uint16(WeightBold)})
	boldFont := writeTestFallbackFontFrom(t, boldSrc, dir, "BoldFC.ttf", []struct {
		r   rune
		gid uint32
	}{{rareA, 40}}, false)
	italFont := writeTestFallbackFontFrom(t, goitalic.TTF, dir, "ItalicFC.ttf", []struct {
		r   rune
		gid uint32
	}{{rareA, 41}}, false)

	t.Run("MultiCandidateFilteringAndZeroRepeat", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.system = true
		st := newFCFallbackState()
		st.cache = newFCFallbackCache(4, 3, 4)
		missingPath := filepath.Join(dir, "does-not-exist.ttf")
		st.queryFn = func(q fcFallbackQuery) ([]fcFallbackCandidate, bool) {
			if slices.Equal(q.runes, []rune{rareA}) {
				return []fcFallbackCandidate{
					{path: filepath.Join(dir, "legacy.pfb"), index: 0},
					{path: filepath.Join(dir, "web.woff2"), index: 0},
					{path: rareFont, index: -1},
					{path: rareFont, index: 0, color: true},
					{path: colorRareFont, index: 0},
					{path: rareFont, index: 0, hasCharset: true, coversAll: false},
					{path: missingPath, index: 0},
					{path: wrongFont, index: 0},
					{path: brokenFont, index: 0, hasCharset: true, coversAll: true},
					{path: rareFont, index: 0x10000, hasCharset: true, coversAll: true},
				}, true
			}
			return nil, true
		}
		fs.fcFallback = st

		// Static Go fonts handle ASCII with zero Fontconfig calls and zero file loads.
		_ = fs.Layout("Static ASCII", Style{Size: 16}, LayoutOptions{})
		if st.cache.fcCalls != 0 || st.cache.fileLoads != 0 {
			t.Fatalf("static ASCII invoked fallback: fcCalls=%d fileLoads=%d", st.cache.fcCalls, st.cache.fileLoads)
		}

		// Candidate chain skips .pfb, .woff2, negative index, color flag, COLRv0 file,
		// non-covering charset, missing file, and wrong cmap, then selects named-instance
		// TTC face 0x10000 unpacked to face index 0.
		p1 := fs.Layout(string(rareA), Style{Size: 16, Lang: "en-US"}, LayoutOptions{})
		if len(p1.Lines) != 1 || len(p1.Lines[0].Glyphs) != 1 || p1.Lines[0].Glyphs[0].ID != 36 {
			t.Fatalf("first rare layout unexpected: %+v", p1.Lines)
		}
		if st.cache.fcCalls != 1 {
			t.Fatalf("fcCalls = %d, want 1", st.cache.fcCalls)
		}
		// Inserted before bundled Go fonts.
		ch := fs.chainFor(WeightRegular, "", false, "en-US")
		if ch.fallbackAt != 1 || ch.faces[0].path != rareFont || !strings.HasPrefix(ch.faces[len(ch.faces)-1].path, "go:") {
			t.Fatalf("chain ordering violated: fallbackAt=%d faces=%v", ch.fallbackAt, ch.faces)
		}

		// Same-chain peer glyph and cross-family query do zero additional Fontconfig or file I/O.
		loadsAfterFirst := st.cache.fileLoads
		p2 := fs.Layout(string([]rune{rareA, rareB}), Style{Size: 20, Lang: "en-US"}, LayoutOptions{})
		p3 := fs.Layout(string(rareA), Style{Size: 16, Family: FontMonospace, Lang: "en-US"}, LayoutOptions{})
		if p2.Lines[0].Glyphs[1].ID != 37 || p3.Lines[0].Glyphs[0].ID != 36 {
			t.Fatalf("cached/peer lookup unexpected: p2=%+v p3=%+v", p2.Lines, p3.Lines)
		}
		if st.cache.fcCalls != 1 || st.cache.fileLoads != loadsAfterFirst {
			t.Fatalf("repeat query did extra work: fcCalls=%d fileLoads %d->%d", st.cache.fcCalls, loadsAfterFirst, st.cache.fileLoads)
		}

		// Lazy ensureFCFallback and nil close safety.
		fsLazy := newGoFS(t)
		var nilFC *fcFallbackState
		nilFC.close()
		fsLazy.mu.Lock()
		lazySt := fsLazy.ensureFCFallback()
		fsLazy.mu.Unlock()
		if lazySt == nil || lazySt.cache == nil {
			t.Fatal("ensureFCFallback did not lazily allocate state")
		}
		fsLazy.Close()
		fsLazy.mu.Lock()
		lazyCleared := fsLazy.fcFallback == nil && lazySt.closed
		fsLazy.mu.Unlock()
		if !lazyCleared {
			t.Fatal("FontSystem.Close did not close and clear lazy fcFallback state")
		}

		// Lock-free GlyphRasterizer renders the dynamic fallback glyph.
		rast := fs.NewGlyphRasterizer()
		defer rast.Close()
		g := p1.Lines[0].Glyphs[0]
		if mask, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); !ok || mask == nil {
			t.Fatal("GlyphRasterizer failed on dynamic fallback glyph")
		}
	})

	t.Run("PositiveNegativeAndMetaCacheBoundedEviction", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.system = true
		st := newFCFallbackState()
		st.cache = newFCFallbackCache(2, 2, 2)
		var callCount uint64
		st.queryFn = func(q fcFallbackQuery) ([]fcFallbackCandidate, bool) {
			callCount++
			if len(q.runes) == 1 && q.runes[0] >= 0x13010 && q.runes[0] <= 0x13012 {
				return nil, true
			}
			if len(q.runes) == 1 && q.runes[0] == missRune {
				return nil, false
			}
			return []fcFallbackCandidate{{path: rareFont, index: 0, hasCharset: true, coversAll: true}}, true
		}
		fs.fcFallback = st

		// Negative cache cap=2 then cap+1 evicts oldest miss.
		_ = fs.Layout(string(missRune), Style{Size: 16}, LayoutOptions{})
		_ = fs.Layout(string(missRune), Style{Size: 20}, LayoutOptions{})
		if st.cache.fcCalls != 1 {
			t.Fatalf("negative cache miss repeated: fcCalls=%d", st.cache.fcCalls)
		}
		_ = fs.Layout(string(rune(0x13010)), Style{Size: 16}, LayoutOptions{})
		_ = fs.Layout(string(rune(0x13011)), Style{Size: 16}, LayoutOptions{})
		if st.cache.misses.len() != 2 || st.cache.fcCalls != 3 {
			t.Fatalf("after cap+1 miss eviction: len=%d fcCalls=%d", st.cache.misses.len(), st.cache.fcCalls)
		}
		_ = fs.Layout(string(missRune), Style{Size: 24}, LayoutOptions{})
		if st.cache.fcCalls != 4 {
			t.Fatalf("evicted missRune did not re-query: fcCalls=%d, want 4", st.cache.fcCalls)
		}

		// Positive cache cap=2 then cap+1 evicts oldest hit (use distinct locales so
		// chains do not short-circuit before hitting the cross-chain cache).
		fcBefore := st.cache.fcCalls
		_ = fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-Hans", Family: FontSansSerif}, LayoutOptions{})
		_ = fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-Hant", Family: FontSansSerif}, LayoutOptions{})
		_ = fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-HK", Family: FontSansSerif}, LayoutOptions{})
		if st.cache.hits.len() != 2 || st.cache.fcCalls != fcBefore+3 {
			t.Fatalf("positive cache cap violated: len=%d fcCalls=%d (base %d)", st.cache.hits.len(), st.cache.fcCalls, fcBefore)
		}
		// zh-Hans was evicted; querying it on a new family re-triggers queryFn.
		_ = fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-Hans", Family: FontMonospace}, LayoutOptions{})
		if st.cache.fcCalls != fcBefore+4 {
			t.Fatalf("evicted positive hit did not re-query: fcCalls=%d, want %d", st.cache.fcCalls, fcBefore+4)
		}
		if callCount != st.cache.fcCalls {
			t.Fatalf("queryFn count=%d != fcCalls=%d", callCount, st.cache.fcCalls)
		}

		// Face metadata cache cap=2 then cap+1 evicts oldest metadata entry.
		f1 := writeTestFallbackFont(t, dir, "Meta1.ttf", []struct {
			r   rune
			gid uint32
		}{{0x13030, 36}}, false)
		f2 := writeTestFallbackFont(t, dir, "Meta2.ttf", []struct {
			r   rune
			gid uint32
		}{{0x13031, 36}}, false)
		f3 := writeTestFallbackFont(t, dir, "Meta3.ttf", []struct {
			r   rune
			gid uint32
		}{{0x13032, 36}}, false)
		fs.mu.Lock()
		_ = fs.resolveFCFallbackMetaLocked(st, f1, 0)
		_ = fs.resolveFCFallbackMetaLocked(st, f2, 0)
		_ = fs.resolveFCFallbackMetaLocked(st, f3, 0)
		metaLen := st.cache.faces.len()
		fs.mu.Unlock()
		if metaLen != 2 {
			t.Fatalf("faces metadata cache len = %d, want 2", metaLen)
		}
	})

	t.Run("VariantsVariableAndColorIsolation", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		fs.system = true
		st := newFCFallbackState()
		var seen []fcFallbackQuery
		st.queryFn = func(q fcFallbackQuery) ([]fcFallbackCandidate, bool) {
			seen = append(seen, fcFallbackQuery{
				runes:      slices.Clone(q.runes),
				locale:     q.locale,
				weight:     q.weight,
				italic:     q.italic,
				allowEmoji: q.allowEmoji,
			})
			switch {
			case slices.Equal(q.runes, []rune{varRune}):
				return []fcFallbackCandidate{{path: varFontPath, index: 0, hasCharset: true, coversAll: true}}, true
			case slices.Equal(q.runes, []rune{colrRune}):
				return []fcFallbackCandidate{{path: colorFont, index: 0, color: true, hasCharset: true, coversAll: true}}, true
			case slices.Equal(q.runes, []rune{rareA}) && q.locale == "zh-cn" && q.weight == WeightBold:
				return []fcFallbackCandidate{{path: boldFont, index: 0, hasCharset: true, coversAll: true}}, true
			case slices.Equal(q.runes, []rune{rareA}) && q.locale == "zh-tw" && q.italic:
				return []fcFallbackCandidate{{path: italFont, index: 0, hasCharset: true, coversAll: true}}, true
			default:
				return []fcFallbackCandidate{{path: rareFont, index: 0, hasCharset: true, coversAll: true}}, true
			}
		}
		fs.fcFallback = st

		// Variable font picks exact CSS weight coordinate.
		pv := fs.Layout(string(varRune), Style{Size: 16, Weight: WeightBold}, LayoutOptions{})
		gv := pv.Lines[0].Glyphs[0]
		fs.mu.Lock()
		vrec := fs.faces[gv.Face-1]
		fs.mu.Unlock()
		if !vrec.variable || vrec.wght != 700 || vrec.syntheticBold {
			t.Fatalf("variable fallback unexpected: variable=%v wght=%v synthBold=%v", vrec.variable, vrec.wght, vrec.syntheticBold)
		}

		// Real bold and real italic faces do not trigger synthesis.
		pb := fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-Hans", Weight: WeightBold}, LayoutOptions{})
		pi := fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-Hant", Italic: true}, LayoutOptions{})
		// Static regular face under bold/italic synthesizes bold and oblique twins.
		psb := fs.Layout(string(rareA), Style{Size: 16, Lang: "zh-HK", Weight: WeightBold}, LayoutOptions{})
		psi := fs.Layout(string(rareA), Style{Size: 16, Lang: "ja", Italic: true}, LayoutOptions{})

		fs.mu.Lock()
		brec := fs.faces[pb.Lines[0].Glyphs[0].Face-1]
		irec := fs.faces[pi.Lines[0].Glyphs[0].Face-1]
		sbrec := fs.faces[psb.Lines[0].Glyphs[0].Face-1]
		sirec := fs.faces[psi.Lines[0].Glyphs[0].Face-1]
		fs.mu.Unlock()
		if brec.path != boldFont || brec.syntheticBold {
			t.Fatalf("real bold unexpected: path=%s synthBold=%v", brec.path, brec.syntheticBold)
		}
		if irec.path != italFont || !irec.italic || irec.oblique {
			t.Fatalf("real italic unexpected: path=%s italic=%v oblique=%v", irec.path, irec.italic, irec.oblique)
		}
		if !sbrec.syntheticBold {
			t.Fatal("expected syntheticBold twin for Regular fallback in bold chain")
		}
		if !sirec.oblique || sirec.italic {
			t.Fatal("expected oblique twin for upright fallback in italic chain")
		}

		// U+FE0E disables allowEmoji so color font is rejected; plain/U+FE0F accepts it.
		pText := fs.Layout(string([]rune{colrRune, 0xFE0E}), Style{Size: 16}, LayoutOptions{})
		if fs.ColorFormat(pText.Lines[0].Glyphs[0].Face) != NoColor {
			t.Fatal("U+FE0E unexpectedly accepted a color fallback face")
		}
		pEmoji := fs.Layout(string(colrRune), Style{Size: 20}, LayoutOptions{})
		if fs.ColorFormat(pEmoji.Lines[0].Glyphs[0].Face) != ColorLayers {
			t.Fatalf("plain emoji ColorFormat = %v, want ColorLayers", fs.ColorFormat(pEmoji.Lines[0].Glyphs[0].Face))
		}
		var sawVS15False, sawPlainTrue bool
		for _, q := range seen {
			if slices.Equal(q.runes, []rune{colrRune}) {
				if !q.allowEmoji {
					sawVS15False = true
				} else {
					sawPlainTrue = true
				}
			}
		}
		if !sawVS15False || !sawPlainTrue {
			t.Fatalf("expected isolated allowEmoji queries: false=%v true=%v", sawVS15False, sawPlainTrue)
		}
	})

	t.Run("ConcurrentCloseDuringUnlockedQuery", func(t *testing.T) {
		fs := newGoFS(t)
		fs.system = true
		entered := make(chan struct{})
		release := make(chan struct{})
		st := newFCFallbackState()
		st.queryFn = func(fcFallbackQuery) ([]fcFallbackCandidate, bool) {
			close(entered)
			<-release
			return []fcFallbackCandidate{{path: rareFont, index: 0, hasCharset: true, coversAll: true}}, true
		}
		fs.fcFallback = st

		var wg sync.WaitGroup
		wg.Go(func() {
			p := fs.Layout(string(rareA), Style{Size: 16}, LayoutOptions{})
			if p == nil {
				t.Error("Layout returned nil after concurrent Close")
			}
		})
		<-entered
		fs.Close()
		close(release)
		wg.Wait()

		fs.mu.Lock()
		closed := fs.closed && fs.fcFallback == nil
		fs.mu.Unlock()
		if !closed {
			t.Fatal("FontSystem.Close did not clear fcFallback state")
		}
	})

	t.Run("ConcurrentSameRuneNoDuplicateInsertAndCloseStress", func(t *testing.T) {
		closeLangs := []string{"de", "fr", "es", "it", "pt", "nl", "sv", "pl"}
		for range 8 {
			fs := newGoFS(t)
			fs.system = true
			st := newFCFallbackState()
			var hits atomic.Int32
			bothEntered := make(chan struct{})
			st.queryFn = func(q fcFallbackQuery) ([]fcFallbackCandidate, bool) {
				if slices.Equal(q.runes, []rune{varRune}) {
					return []fcFallbackCandidate{{path: varFontPath, index: 0, hasCharset: true, coversAll: true}}, true
				}
				if hits.Add(1) == 2 {
					close(bothEntered)
				}
				<-bothEntered
				return []fcFallbackCandidate{{path: rareFont, index: 0, hasCharset: true, coversAll: true}}, true
			}
			fs.fcFallback = st

			start := make(chan struct{})
			var wg sync.WaitGroup
			for range 4 {
				wg.Go(func() {
					<-start
					p := fs.Layout(string(rareA), Style{Size: 16}, LayoutOptions{})
					if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 || p.Lines[0].Glyphs[0].ID != 36 {
						t.Errorf("concurrent worker layout unexpected: %+v", p.Lines)
					}
				})
			}
			close(start)
			wg.Wait()

			if got := hits.Load(); got < 2 {
				t.Fatalf("expected at least 2 concurrent queryFn entries, got %d", got)
			}
			ch := fs.chainFor(WeightRegular, "", false, "")
			seenIDs := map[uint32]int{}
			for _, f := range ch.faces {
				seenIDs[f.id]++
				if seenIDs[f.id] > 1 {
					t.Fatalf("duplicate face id %d inserted into ch.faces", f.id)
				}
			}

			// Race concurrent unlocked Fontconfig query and metadata load (varRune /
			// varFontPath across distinct chains) against FontSystem.Close.
			closeStart := make(chan struct{})
			var closeWG sync.WaitGroup
			closeWG.Go(func() {
				<-closeStart
				fs.Close()
				fs.Close()
			})
			closeWG.Go(func() {
				<-closeStart
				for _, lang := range closeLangs {
					_ = fs.Layout(string(varRune), Style{Size: 16, Lang: lang}, LayoutOptions{})
				}
			})
			close(closeStart)
			closeWG.Wait()
		}
	})
}

func TestFCFallbackPanicReacquiresMutex(t *testing.T) {
	dir := t.TempDir()
	const rareA = rune(0x13000)
	rareFont := writeTestFallbackFont(t, dir, "PanicRecoveryFC.ttf", []struct {
		r   rune
		gid uint32
	}{{rareA, 36}}, false)

	fs := newGoFS(t)
	defer fs.Close()
	fs.system = true
	st := newFCFallbackState()
	const boom = "injected fontconfig query panic"
	st.queryFn = func(fcFallbackQuery) ([]fcFallbackCandidate, bool) {
		panic(boom)
	}
	fs.fcFallback = st

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = fs.Layout(string(rareA), Style{Size: 16}, LayoutOptions{})
	}()
	if recovered != boom {
		t.Fatalf("recovered = %v, want %q", recovered, boom)
	}

	// Subsequent Layout and Close must acquire fs.mu cleanly without deadlocking
	// or aborting on double unlock.
	fs.mu.Lock()
	st.queryFn = func(fcFallbackQuery) ([]fcFallbackCandidate, bool) {
		return []fcFallbackCandidate{{path: rareFont, index: 0, hasCharset: true, coversAll: true}}, true
	}
	fs.mu.Unlock()

	p := fs.Layout(string(rareA), Style{Size: 16}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 || p.Lines[0].Glyphs[0].ID != 36 {
		t.Fatalf("post-panic Layout unexpected: %+v", p.Lines)
	}
	fs.Close()
}
