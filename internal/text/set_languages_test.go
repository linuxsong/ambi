package text

import (
	"slices"
	"sync"
	"testing"
	"testing/fstest"

	"golang.org/x/image/font/gofont/goregular"
)

func newSyntheticCJKFS(t *testing.T, langs []string) (*FontSystem, map[cjkLocale]uint32) {
	t.Helper()
	fs := newGoFS(t)
	fs.langs = canonLangs(langs)
	ids := map[cjkLocale]uint32{}
	for locale, gid := range map[cjkLocale]uint16{cjkSC: 36, cjkJP: 37, cjkTC: 38} {
		tabs := unpackSFNTTables(t, goregular.TTF)
		tabs["cmap"] = buildFormat4CmapNoSpace('直', gid)
		r := fs.register(&faceRec{data: buildTestSFNT(tabs), weight: WeightRegular})
		fs.cjk[locale] = family{r}
		ids[locale] = r.id
	}
	return fs, ids
}

func TestFontSystemSetLanguagesInvalidationAndAtomicGeneration(t *testing.T) {
	// 1. Nil receiver guards.
	var nilFS *FontSystem
	if nilFS.SetLanguages([]string{"ja"}) {
		t.Fatal("nil.SetLanguages must return false")
	}
	if got := nilFS.Generation(); got != 0 {
		t.Fatalf("nil.Generation() = %d, want 0", got)
	}

	// 2. Initial en-US lays out 直 with cjkSC, populating chains/shapes/layouts;
	// switching to ja clears caches, advances Generation() by 1, and selects cjkJP.
	fs, ids := newSyntheticCJKFS(t, []string{"en-US"})
	st := Style{Size: 14}
	opt := LayoutOptions{}
	p0 := fs.Layout("直", st, opt)
	if got := p0.Lines[0].Glyphs[0].Face; got != ids[cjkSC] {
		t.Fatalf("initial en-US face = %d, want cjkSC %d", got, ids[cjkSC])
	}
	fs.mu.Lock()
	if len(fs.chains) == 0 || fs.shapes.len() == 0 || fs.layouts.len() == 0 {
		fs.mu.Unlock()
		t.Fatal("expected chains, shapes, and layouts caches to be populated")
	}
	fs.mu.Unlock()

	gen0 := fs.Generation()
	if !fs.SetLanguages([]string{"ja"}) {
		t.Fatal("SetLanguages([ja]) = false, want true")
	}
	if gotGen := fs.Generation(); gotGen != gen0+1 {
		t.Fatalf("Generation() = %d, want %d", gotGen, gen0+1)
	}
	fs.mu.Lock()
	if len(fs.chains) != 0 || fs.shapes.len() != 0 || fs.layouts.len() != 0 {
		fs.mu.Unlock()
		t.Fatal("expected chains, shapes, and layouts caches to be cleared after SetLanguages")
	}
	fs.mu.Unlock()

	p1 := fs.Layout("直", st, opt)
	if got := p1.Lines[0].Glyphs[0].Face; got != ids[cjkJP] {
		t.Fatalf("after SetLanguages([ja]) face = %d, want cjkJP %d", got, ids[cjkJP])
	}

	// 3. Non-empty canonical-equivalent inputs short-circuit without advancing Generation() or clearing caches.
	gen1 := fs.Generation()
	if fs.SetLanguages([]string{"JA", " ja ", "ja.UTF-8", "ja@euro", "C", "invalid"}) {
		t.Fatal("canonical-equivalent [ja] list must return false")
	}
	if fs.Generation() != gen1 {
		t.Fatalf("Generation() changed on no-op [ja]: got %d want %d", fs.Generation(), gen1)
	}
	if hot := fs.Layout("直", st, opt); hot != p1 {
		t.Fatal("no-op SetLanguages unexpectedly evicted layout cache")
	}

	if !fs.SetLanguages([]string{"ja-JP"}) {
		t.Fatal("SetLanguages([ja-JP]) = false, want true")
	}
	gen2 := fs.Generation()
	if gen2 != gen1+1 {
		t.Fatalf("Generation() = %d, want %d", gen2, gen1+1)
	}
	if fs.SetLanguages([]string{"JA_jp.UTF-8", "ja-jp", "C", "invalid"}) {
		t.Fatal("canonical-equivalent [ja-JP] list must return false")
	}
	if fs.Generation() != gen2 {
		t.Fatalf("Generation() changed on no-op [ja-JP]: got %d want %d", fs.Generation(), gen2)
	}

	// 4. Clearing from non-empty is a real change; subsequent empty/invalid calls are idempotent no-ops.
	if !fs.SetLanguages(nil) {
		t.Fatal("SetLanguages(nil) from non-empty must return true")
	}
	gen3 := fs.Generation()
	if gen3 != gen2+1 {
		t.Fatalf("Generation() = %d, want %d", gen3, gen2+1)
	}
	if got := fs.Layout("直", st, opt).Lines[0].Glyphs[0].Face; got != ids[cjkSC] {
		t.Fatalf("after SetLanguages(nil) face = %d, want cjkSC %d", got, ids[cjkSC])
	}
	for _, empty := range [][]string{nil, {}, {"C", "POSIX", "invalid"}} {
		if fs.SetLanguages(empty) {
			t.Fatalf("empty SetLanguages(%v) when already empty must return false", empty)
		}
		if fs.Generation() != gen3 {
			t.Fatalf("Generation() changed on empty no-op %v", empty)
		}
	}

	// 5. Reordering triggers invalidation and input slice mutation does not alias fs.langs.
	in := []string{"ja", "zh-TW"}
	if !fs.SetLanguages(in) {
		t.Fatal("SetLanguages([ja zh-TW]) = false, want true")
	}
	in[0] = "ko"
	fs.mu.Lock()
	if !slices.Equal(fs.langs, []string{"ja", "zh-TW"}) {
		fs.mu.Unlock()
		t.Fatalf("fs.langs aliased caller slice: %v", fs.langs)
	}
	fs.mu.Unlock()
	if !fs.SetLanguages([]string{"zh-TW", "ja"}) {
		t.Fatal("reordering preferred languages must return true")
	}
	if got := fs.Layout("直", st, opt).Lines[0].Glyphs[0].Face; got != ids[cjkTC] {
		t.Fatalf("after reordering to [zh-TW ja] face = %d, want cjkTC %d", got, ids[cjkTC])
	}

	// 6. Blocks 5 generation-checked paths: ExtractEditSpan, Update, SetOptions, SetStyle, rebuildLocked.
	b := fs.NewBlocks("直\n直", nil, st, opt)
	if _, _, _, ok := b.ExtractEditSpan(0, len("直")); !ok {
		t.Fatal("ExtractEditSpan at matching generation = false, want true")
	}
	b.Update("直!\n直", nil, len("直"), len("直"), len("直!"))
	b.SetOptions(opt)
	b.SetStyle(st)

	// ExtractEditSpan mismatch.
	if !fs.SetLanguages([]string{"ja"}) {
		t.Fatal("SetLanguages([ja]) for ExtractEditSpan = false, want true")
	}
	if _, _, _, ok := b.ExtractEditSpan(0, len("直")); ok {
		t.Fatal("ExtractEditSpan at stale generation = true, want false")
	}
	// Update mismatch triggers rebuildLocked.
	b.Update("直?\n直", nil, len("直"), len("直!"), len("直?"))
	if p, _, _ := b.Paragraph(0); p.Lines[0].Glyphs[0].Face != ids[cjkJP] {
		t.Fatalf("Blocks.Update stale gen did not rebuild with cjkJP")
	}
	// SetOptions mismatch triggers rebuildLocked.
	if !fs.SetLanguages([]string{"zh-TW"}) {
		t.Fatal("SetLanguages([zh-TW]) for SetOptions = false, want true")
	}
	b.SetOptions(opt)
	if p, _, _ := b.Paragraph(0); p.Lines[0].Glyphs[0].Face != ids[cjkTC] {
		t.Fatalf("Blocks.SetOptions stale gen did not rebuild with cjkTC")
	}
	// SetStyle mismatch triggers rebuildLocked.
	if !fs.SetLanguages([]string{"ja"}) {
		t.Fatal("SetLanguages([ja]) for SetStyle = false, want true")
	}
	b.SetStyle(st)
	if p, _, _ := b.Paragraph(0); p.Lines[0].Glyphs[0].Face != ids[cjkJP] {
		t.Fatalf("Blocks.SetStyle stale gen did not rebuild with cjkJP")
	}

	// 7. Closed terminal state freezes Generation() and makes SetLanguages a no-op.
	frozen := fs.Generation()
	fs.Close()
	if fs.SetLanguages([]string{"zh-TW"}) {
		t.Fatal("closed.SetLanguages must return false")
	}
	if got := fs.Generation(); got != frozen {
		t.Fatalf("closed.Generation() = %d, want frozen %d", got, frozen)
	}

	// 8. Reentrant SetLanguages inside RegisterFontFS lazy Open hits chain (fonts.go:1202),
	// shapeRunsCached (shape.go:124), layoutMiss (text.go:809), and Blocks.aggregate (blocks.go:359).
	t.Run("reentrant_set_languages", func(t *testing.T) {
		chainData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "ReentrantChainLang"})
		rfs := newGoFS(t)
		switched := false
		files := &reentrantFontFS{MapFS: fstest.MapFS{"c.ttf": {Data: chainData}}}
		files.callback = func() {
			if !rfs.mu.TryLock() {
				t.Fatal("filesystem called with FontSystem.mu held")
			}
			rfs.mu.Unlock()
			_ = rfs.Generation()
			if switched {
				switched = false
				rfs.SetLanguages([]string{"ja"})
			}
		}
		if _, err := rfs.RegisterFontFS(files, "*.ttf"); err != nil {
			t.Fatal(err)
		}
		switched = true
		rfs.Layout(" ", Style{Size: 14, Family: "ReentrantChainLang"}, LayoutOptions{})
		if switched {
			t.Fatal("expected reentrant chain build callback to fire")
		}

		// Second instance hits Blocks.aggregate stale-generation rebuild.
		blockData := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "ReentrantBlockLang"})
		bfs := newGoFS(t)
		bswitched := false
		bfiles := &reentrantFontFS{MapFS: fstest.MapFS{"b.ttf": {Data: blockData}}}
		bfiles.callback = func() {
			if !bfs.mu.TryLock() {
				t.Fatal("filesystem called with FontSystem.mu held")
			}
			bfs.mu.Unlock()
			_ = bfs.Generation()
			if bswitched {
				bswitched = false
				bfs.SetLanguages([]string{"zh-TW"})
			}
		}
		if _, err := bfs.RegisterFontFS(bfiles, "*.ttf"); err != nil {
			t.Fatal(err)
		}
		bswitched = true
		blk := bfs.NewBlocks("A\nB", []Run{{End: 1}, {End: 3, Family: "ReentrantBlockLang"}}, Style{Size: 14}, LayoutOptions{})
		if bswitched {
			t.Fatal("expected reentrant blocks callback to fire")
		}
		if blk.gen != bfs.Generation() {
			t.Fatalf("blocks gen %d != FontSystem gen %d", blk.gen, bfs.Generation())
		}
	})

	// 9. Concurrent SetLanguages, lock-free Generation(), Layout, and per-goroutine Blocks under -race.
	t.Run("concurrent_race", func(t *testing.T) {
		cfs, _ := newSyntheticCJKFS(t, []string{"zh-Hans"})
		var wg sync.WaitGroup
		langSets := [][]string{{"zh-Hans"}, {"ja"}, {"zh-TW"}, nil}
		for g := range 6 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				// Each goroutine owns its own *Blocks instance (blocks.go:34).
				local := cfs.NewBlocks("直\n直", nil, Style{Size: 14}, LayoutOptions{})
				for i := range 30 {
					_ = cfs.Generation()
					if (id+i)%3 == 0 {
						cfs.SetLanguages(langSets[(id+i)%len(langSets)])
					}
					_ = cfs.Layout("直", Style{Size: 14}, LayoutOptions{})
					local.Update("直!\n直", nil, len("直"), len("直"), len("直!"))
					local.Update("直\n直", nil, len("直"), len("直!"), len("直"))
				}
			}(g)
		}
		wg.Wait()
	})
}

func TestFallbackLocaleCT(t *testing.T) {
	langSets := [][]string{
		{"en-US", "ja"},
		{"ur", "ja"},
		nil,
	}
	chainLangs := []string{"", "zh-Hant", "zh-Hans", "en", "ur", "sr-Latn"}
	samples := []rune{'直', 'ㄅ', 'あ', 'ア', '한', 'ا', 'A'}

	fs := newGoFS(t)
	for _, langs := range langSets {
		fs.SetLanguages(langs)
		fs.mu.Lock()
		for _, cl := range chainLangs {
			ch := &chain{key: chainKey{lang: cl}}
			for _, r := range samples {
				g := []rune{r}
				got := fs.fallbackLocaleCT(ch, g)
				want := fs.scriptLocaleTag(graphemeScript(g), cl)
				if got != want {
					t.Errorf("langs=%v ch.lang=%q rune=%q: fallbackLocaleCT=%q, want scriptLocaleTag=%q", langs, cl, r, got, want)
				}
			}
		}
		fs.mu.Unlock()
	}

	// Verify dynamic switch on the same empty-lang chain key.
	ch := &chain{key: chainKey{lang: ""}}
	fs.SetLanguages([]string{"en-US", "ja"})
	fs.mu.Lock()
	if got := fs.fallbackLocaleCT(ch, []rune{'直'}); got != "ja" {
		t.Fatalf("with [en-US ja], fallbackLocaleCT(empty, '直') = %q, want ja", got)
	}
	fs.mu.Unlock()
	fs.SetLanguages([]string{"zh-Hant"})
	fs.mu.Lock()
	if got := fs.fallbackLocaleCT(ch, []rune{'直'}); got != "zh-Hant" {
		t.Fatalf("with [zh-Hant], fallbackLocaleCT(empty, '直') = %q, want zh-Hant", got)
	}
	fs.mu.Unlock()
	fs.SetLanguages(nil)
	fs.mu.Lock()
	if got := fs.fallbackLocaleCT(ch, []rune{'直'}); got != "zh-Hans" {
		t.Fatalf("with nil langs, fallbackLocaleCT(empty, '直') = %q, want zh-Hans", got)
	}
	fs.mu.Unlock()
}
