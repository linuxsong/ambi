package text

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/linuxsong/ambi/internal/scene"
	"golang.org/x/image/font/gofont/goregular"
)

// buildTestTTC packs multiple SFNT blobs into a valid version 1 OpenType
// font collection in memory for multi-face resource coverage tests.
func buildTestTTC(t *testing.T, fonts ...[]byte) []byte {
	t.Helper()
	headerSize := 12 + 4*len(fonts)
	off := headerSize
	offsets := make([]int, len(fonts))
	total := headerSize
	for i, f := range fonts {
		offsets[i] = off
		padded := (len(f) + 3) &^ 3
		off += padded
		total += padded
	}
	out := make([]byte, total)
	copy(out[0:4], "ttcf")
	binary.BigEndian.PutUint32(out[4:8], 0x00010000)
	binary.BigEndian.PutUint32(out[8:12], uint32(len(fonts)))
	for i, f := range fonts {
		binary.BigEndian.PutUint32(out[12+4*i:16+4*i], uint32(offsets[i]))
		copy(out[offsets[i]:], f)
		// OpenType TTC stores TableRecord offsets relative to byte 0 of the
		// collection file rather than the embedded SFNT header.
		numTables := int(binary.BigEndian.Uint16(f[4:6]))
		for j := range numTables {
			pos := offsets[i] + 12 + 16*j + 8
			oldOff := binary.BigEndian.Uint32(out[pos : pos+4])
			binary.BigEndian.PutUint32(out[pos:pos+4], oldOff+uint32(offsets[i]))
		}
	}
	return out
}

// encodeCmapFormat12 encodes a Windows Unicode full-repertoire (platform 3,
// encoding 10) format 12 cmap mapping every rune in runes to glyphID.
func encodeCmapFormat12(runes []rune, glyphID uint32) []byte {
	sorted := slices.Clone(runes)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	subLen := 16 + 12*len(sorted)
	out := make([]byte, 12+subLen)
	// cmap table header
	binary.BigEndian.PutUint16(out[0:2], 0)
	binary.BigEndian.PutUint16(out[2:4], 1)
	// EncodingRecord: platform 3, encoding 10, offset 12
	binary.BigEndian.PutUint16(out[4:6], 3)
	binary.BigEndian.PutUint16(out[6:8], 10)
	binary.BigEndian.PutUint32(out[8:12], 12)
	// format 12 subtable
	sub := out[12:]
	binary.BigEndian.PutUint16(sub[0:2], 12)
	binary.BigEndian.PutUint16(sub[2:4], 0)
	binary.BigEndian.PutUint32(sub[4:8], uint32(subLen))
	binary.BigEndian.PutUint32(sub[8:12], 0)
	binary.BigEndian.PutUint32(sub[12:16], uint32(len(sorted)))
	for i, r := range sorted {
		g := sub[16+12*i:]
		binary.BigEndian.PutUint32(g[0:4], uint32(r))
		binary.BigEndian.PutUint32(g[4:8], uint32(r))
		binary.BigEndian.PutUint32(g[8:12], glyphID)
	}
	return out
}

// buildColorEmojiTestTTF returns a synthetic COLRv0 font whose cmap maps every
// rune in runes to glyph 1 so non-emoji gating tests can prove the shaper skips
// reading its cmap even though the font technically covers ASCII and CJK/Arabic.
func buildColorEmojiTestTTF(t *testing.T, runes []rune) []byte {
	t.Helper()
	colr, cpal := testColorTables(0, 1, 2)
	ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	tabs := map[string][]byte{"COLR": colr, "CPAL": cpal}
	for _, tag := range ld.Tables() {
		tabs[tag.String()], err = ld.RawTable(tag)
		if err != nil {
			t.Fatal(err)
		}
	}
	tabs["cmap"] = encodeCmapFormat12(runes, 1)
	return buildTestSFNT(tabs)
}

func paragraphUsesFace(p *Paragraph, faceID uint32) bool {
	for _, line := range p.Lines {
		for _, g := range line.Glyphs {
			if g.Face == faceID {
				return true
			}
		}
	}
	return false
}

// TestByteFontCoverageReadsCmapWithoutLoad checks that in-memory byte faces
// (both single-face TTF and multi-face TTC collections) screen fallback
// candidates via readCmapFromResource without triggering full face parsing.
func TestByteFontCoverageReadsCmapWithoutLoad(t *testing.T) {
	t.Run("single-face", func(t *testing.T) {
		fs := newGoFS(t)
		fs.sans = fs.goSans
		hebrew := fs.register(&faceRec{family: "Heb", weight: WeightRegular, path: "test:heb.ttf", data: hebrewTTF})
		arabic := fs.register(&faceRec{family: "Arab", weight: WeightRegular, path: "test:arab.ttf", data: arabicTTF})
		fs.korean = family{hebrew}
		fs.symbols = family{arabic}

		p := fs.Layout("عرب", Style{Size: 16}, LayoutOptions{})
		if !paragraphUsesFace(p, arabic.id) {
			t.Fatalf("expected Arabic face %d to be selected", arabic.id)
		}
		if hebrew.cmap == nil || hebrew.cmap.cm == nil {
			t.Fatalf("expected non-matching byte face cmap to be cached via readCmapFromResource")
		}
		if hebrew.loaded || hebrew.face != nil || hebrew.err != nil {
			t.Fatalf("non-matching byte face must stay unloaded: loaded=%v face=%v err=%v", hebrew.loaded, hebrew.face != nil, hebrew.err)
		}
		if !arabic.loaded || arabic.face == nil {
			t.Fatalf("matched byte face must be loaded")
		}
		if arabic.cmap == nil || arabic.cmap.cm == nil || arabic.cmap != fs.cmaps[fontKey{"test:arab.ttf", 0}] {
			t.Fatalf("matched byte face cmap cache should hold parsed font.Cmap")
		}
		gCmap, okCmap := arabic.cmap.cm.Lookup('ع')
		gFace, okFace := arabic.face.NominalGlyph('ع')
		if !okCmap || !okFace || gCmap != gFace {
			t.Fatalf("cmap Lookup('ع')=(%v,%v) != NominalGlyph=(%v,%v)", gCmap, okCmap, gFace, okFace)
		}

		// A second face sharing a fontKey parsed directly (without prior coverage)
		// reuses parsedFont.ft.Cmap when its coverage is queried.
		direct := fs.register(&faceRec{family: "ArabDirect", weight: WeightRegular, path: "test:arab-direct.ttf", data: arabicTTF})
		twin := fs.register(&faceRec{family: "ArabDirect", weight: WeightRegular, path: "test:arab-direct.ttf", data: arabicTTF, oblique: true})
		fs.mu.Lock()
		if fs.load(direct) == nil {
			fs.mu.Unlock()
			t.Fatalf("failed to load direct byte face")
		}
		cm := fs.coverage(twin)
		fs.mu.Unlock()
		if cm == nil || twin.loaded || twin.face != nil {
			t.Fatalf("twin reuse failed: cm=%v loaded=%v face=%v", cm != nil, twin.loaded, twin.face != nil)
		}
	})

	t.Run("multi-face-ttc", func(t *testing.T) {
		fs := newGoFS(t)
		fs.sans = fs.goSans
		ttc := buildTestTTC(t, hebrewTTF, arabicTTF)
		ttc0 := fs.register(&faceRec{family: "TTCHeb", weight: WeightRegular, path: "test:combo.ttc", index: 0, data: ttc})
		ttc1 := fs.register(&faceRec{family: "TTCArab", weight: WeightRegular, path: "test:combo.ttc", index: 1, data: ttc})
		fs.korean = family{ttc0}
		fs.symbols = family{ttc1}

		p := fs.Layout("عرب", Style{Size: 16}, LayoutOptions{})
		if !paragraphUsesFace(p, ttc1.id) {
			t.Fatalf("expected TTC face index 1 (%d) to be selected", ttc1.id)
		}
		if ttc0.cmap == nil || ttc0.cmap.cm == nil {
			t.Fatalf("expected TTC face index 0 cmap to be pre-read")
		}
		if ttc0.loaded || ttc0.face != nil {
			t.Fatalf("TTC face index 0 must remain unloaded after coverage miss")
		}
		if !ttc1.loaded || ttc1.face == nil {
			t.Fatalf("TTC face index 1 must be parsed and loaded on hit")
		}
		if fs.cmaps[fontKey{"test:combo.ttc", 0}] == fs.cmaps[fontKey{"test:combo.ttc", 1}] {
			t.Fatalf("TTC face indices must keep distinct cmap cache entries")
		}
	})
}

// TestAnonymousByteFacesDoNotCollide ensures pathless in-memory faces (path == "")
// are isolated per faceRec across registration, coverage, and font parsing caches.
func TestAnonymousByteFacesDoNotCollide(t *testing.T) {
	fs := newGoFS(t)
	heb := fs.register(&faceRec{family: "AnonHeb", weight: WeightRegular, data: hebrewTTF})
	arab := fs.register(&faceRec{family: "AnonArab", weight: WeightRegular, data: arabicTTF})

	if heb == arab || heb.id == arab.id {
		t.Fatalf("anonymous byte faces collided during registration: id1=%d id2=%d", heb.id, arab.id)
	}
	if !fs.mapsRune(heb, 'א') || fs.mapsRune(heb, 'ع') {
		t.Fatalf("anonymous Hebrew coverage unexpected: maps(א)=%v maps(ع)=%v", fs.mapsRune(heb, 'א'), fs.mapsRune(heb, 'ع'))
	}
	if !fs.mapsRune(arab, 'ع') || fs.mapsRune(arab, 'א') {
		t.Fatalf("anonymous Arabic coverage unexpected: maps(ع)=%v maps(א)=%v", fs.mapsRune(arab, 'ع'), fs.mapsRune(arab, 'א'))
	}
	if heb.loaded || heb.face != nil || arab.loaded || arab.face != nil {
		t.Fatalf("coverage check must not load anonymous byte faces")
	}
	if _, ok := fs.cmaps[fontKey{}]; ok {
		t.Fatalf("fs.cmaps must not key anonymous byte faces under empty fontKey")
	}
	if _, ok := fs.fonts[fontKey{}]; ok {
		t.Fatalf("fs.fonts must not key anonymous byte faces under empty fontKey")
	}

	arabFace := fs.load(arab)
	if arabFace == nil || !arab.loaded || heb.loaded || heb.face != nil {
		t.Fatalf("loading anonymous Arabic face unexpectedly affected anonymous Hebrew face")
	}
	if _, ok := fs.fonts[fontKey{}]; ok {
		t.Fatalf("fs.fonts must stay clean of empty fontKey after load")
	}
	hebFace := fs.load(heb)
	if hebFace == nil || !heb.loaded {
		t.Fatalf("failed to load anonymous Hebrew face: err=%v", heb.err)
	}
	if _, ok := hebFace.NominalGlyph('א'); !ok {
		t.Fatalf("anonymous Hebrew face does not contain Hebrew glyph")
	}
	if _, ok := arabFace.NominalGlyph('א'); ok {
		t.Fatalf("anonymous Arabic face unexpectedly contains Hebrew glyph")
	}
}

func TestEmojiGateBlocksNonEmojiAndTextSelector(t *testing.T) {
	cases := []struct {
		name       string
		grapheme   string
		wantPrefer bool
		wantAllow  bool
	}{
		{"empty", "", false, false},
		{"ignorable-fe0f", "\uFE0F", false, false},
		{"ignorable-zwj", "\u200D", false, false},
		{"latin", "A", false, false},
		{"han", "中", false, false},
		{"arabic", "ع", false, false},
		{"ascii-zero", "0", false, false},
		{"ascii-nine", "9", false, false},
		{"ascii-hash", "#", false, false},
		{"ascii-star", "*", false, false},
		{"keycap-fe0f", "#\uFE0F\u20E3", true, true},
		{"keycap-bare", "#\u20E3", false, true},
		{"keycap-isolated-mark", "\u20E3", false, false},
		{"keycap-non-base", "中\u20E3", false, false},
		{"text-selector-smp", "😀\uFE0E", false, false},
		{"text-selector-keycap-base", "#\uFE0E", false, false},
		{"text-selector-coffee", "☕\uFE0E", false, false},
		{"text-selector-copyright", "©\uFE0E", false, false},
		{"emoji-selector-hash", "#\uFE0F", true, true},
		{"emoji-selector-smile", "☺\uFE0F", true, true},
		{"bmp-copyright", "©", false, true},
		{"bmp-registered", "®", false, true},
		{"bmp-first-range", "\u203C", false, true},
		{"bmp-non-emoji-neighbor", "\u203B", false, false},
		{"bmp-coffee", "☕", false, true},
		{"bmp-check", "✅", false, true},
		{"bmp-3297", "㊗", false, true},
		{"bmp-3299", "㊙", false, true},
		{"smp-grinning", "😀", true, true},
		{"smp-heart-hands", "🫶", true, true},
		{"smp-pua-out-of-range", "\U0010FFFD", false, false},
	}
	for _, tc := range cases {
		t.Run("classify/"+tc.name, func(t *testing.T) {
			prefer, allow := classifyEmoji([]rune(tc.grapheme))
			if prefer != tc.wantPrefer || allow != tc.wantAllow {
				t.Fatalf("classifyEmoji(%q) = (%v, %v), want (%v, %v)", tc.grapheme, prefer, allow, tc.wantPrefer, tc.wantAllow)
			}
		})
	}

	// Build a FontSystem where the primary family covers only Hebrew so every
	// non-Hebrew non-emoji grapheme reaches the emoji fallback slot in ch.faces.
	emojiTTF := buildColorEmojiTestTTF(t, []rune{'0', '#', '*', 'A', '中', 'ع', '©', '☕', '😀', '\u20E3'})
	setup := func(t *testing.T) (*FontSystem, *faceRec) {
		t.Helper()
		fs := newGoFS(t)
		heb := fs.register(&faceRec{family: "HebOnly", weight: WeightRegular, path: "test:heb-primary", data: hebrewTTF})
		emojiRec := fs.register(&faceRec{
			family: "SyntheticColorEmoji",
			weight: WeightRegular,
			path:   "test:synth-emoji.ttf",
			data:   emojiTTF,
			color:  ColorLayers,
		})
		fs.sans = family{heb}
		fs.goSans = family{heb}
		fs.emoji = family{emojiRec}
		clear(fs.chains)
		return fs, emojiRec
	}

	fs, emojiRec := setup(t)
	nonEmoji := "\uFE0F \u20E3 中\u20E3 中 ع 0 # * A \U0010FFFD 😀\uFE0E #\uFE0E ☕\uFE0E ©\uFE0E"
	fs.Layout(nonEmoji, Style{Size: 16}, LayoutOptions{})
	if emojiRec.loaded || emojiRec.face != nil || emojiRec.cmap != nil {
		t.Fatalf("non-emoji layout touched emoji face: loaded=%v face=%v cmap=%v", emojiRec.loaded, emojiRec.face != nil, emojiRec.cmap != nil)
	}
	if fs.cmaps[fontKey{emojiRec.path, emojiRec.index}] != nil {
		t.Fatalf("non-emoji layout populated fs.cmaps entry for emoji face")
	}

	// Now verify real emoji, bare/fe0f keycap, and non-ASCII BMP emoji reach it.
	for _, seq := range []string{"😀", "#\uFE0F\u20E3", "#\u20E3", "☕", "©"} {
		t.Run("allow/"+seq, func(t *testing.T) {
			fs2, e2 := setup(t)
			p := fs2.Layout(seq, Style{Size: 16}, LayoutOptions{})
			if !paragraphUsesFace(p, e2.id) {
				t.Fatalf("expected emoji sequence %q to select color emoji face %d", seq, e2.id)
			}
			if !e2.loaded || e2.cmap == nil {
				t.Fatalf("expected emoji sequence %q to load emoji face and populate cmap", seq)
			}
		})
	}

	// Verify an uncovered preferEmoji grapheme checks emoji cmap once, stores
	// triedEmoji deduplication, and leaves the emoji face unloaded.
	t.Run("uncovered-preferEmoji-stays-unloaded", func(t *testing.T) {
		fs3, e3 := setup(t)
		fs3.Layout("🫶", Style{Size: 16}, LayoutOptions{})
		if e3.cmap == nil || e3.cmap.cm == nil {
			t.Fatalf("expected uncovered preferEmoji to read cmap once")
		}
		if e3.loaded || e3.face != nil {
			t.Fatalf("uncovered preferEmoji must keep emoji face unloaded")
		}
	})
}

// TestCoverageRespectsNoHalfLoadInvariantAndConcurrentAccess verifies ADR-053
// §7.3 invariants: coverage probes leave faces completely unloaded (no half-loaded
// state), and concurrent shaping + color/raster queries pass cleanly under -race.
func TestCoverageRespectsNoHalfLoadInvariantAndConcurrentAccess(t *testing.T) {
	fs := newGoFS(t)
	fs.sans = fs.goSans
	filePath := filepath.Join(t.TempDir(), "arabic.ttf")
	if err := os.WriteFile(filePath, arabicTTF, 0o600); err != nil {
		t.Fatal(err)
	}
	fileRec := fs.register(&faceRec{family: "DiskArab", weight: WeightRegular, path: filePath})
	byteRec := fs.register(&faceRec{family: "MemHeb", weight: WeightRegular, path: "test:mem-heb", data: hebrewTTF})
	fs.korean = family{byteRec}
	fs.symbols = family{fileRec}

	fs.mu.Lock()
	_ = fs.mapsRune(fileRec, 'A')
	_ = fs.mapsRune(byteRec, 'A')
	fs.mu.Unlock()

	for _, rec := range []*faceRec{fileRec, byteRec} {
		if rec.cmap == nil || rec.cmap.cm == nil {
			t.Fatalf("coverage probe failed to read cmap for %q", rec.family)
		}
		if rec.loaded || rec.face != nil || rec.ct != nil || rec.err != nil || rec.colr != nil || rec.spec != nil || fs.rasterSpecs.get(rec.id) != nil {
			t.Fatalf("coverage probe left half-loaded state on %q: loaded=%v face=%v ct=%v err=%v colr=%v spec=%v published=%v",
				rec.family, rec.loaded, rec.face != nil, rec.ct != nil, rec.err, rec.colr != nil, rec.spec != nil, fs.rasterSpecs.get(rec.id) != nil)
		}
	}

	const workers = 6
	const iters = 24
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := range workers {
		go func(id int) {
			defer wg.Done()
			texts := []string{"Hello ASCII", "עברית", "عرب", "Hello ARAB עברית"}
			for i := range iters {
				txt := texts[(id+i)%len(texts)]
				p := fs.Layout(txt, Style{Size: 16}, LayoutOptions{})
				for _, line := range p.Lines {
					for _, g := range line.Glyphs {
						_ = fs.ColorFormat(g.Face)
						_ = fs.IsColorFace(g.Face)
						fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
					}
				}
			}
		}(w)
	}
	wg.Wait()
}

// TestReadCmapBoundariesAndFallback covers boundary inputs and slow-path
// fallbacks for readCmapFromResource, coverage, and parseFont.
func TestReadCmapBoundariesAndFallback(t *testing.T) {
	ttc := buildTestTTC(t, hebrewTTF, arabicTTF)
	for _, idx := range []int{-1, 2} {
		if _, err := readCmapFromResource(ot.NewSlicedResource(ttc), idx); err == nil {
			t.Fatalf("readCmapFromResource(ttc, %d) expected out-of-range error", idx)
		}
	}
	if _, err := readCmapFromResource(ot.NewSlicedResource([]byte("not an sfnt")), 0); err == nil {
		t.Fatalf("readCmapFromResource(corrupt) expected error")
	}

	// Build an SFNT without a cmap table to cover readCmapFromLoader RawTable error.
	ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	tabs := map[string][]byte{}
	for _, tag := range ld.Tables() {
		if tag.String() == "cmap" {
			continue
		}
		tabs[tag.String()], err = ld.RawTable(tag)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readCmapFromResource(ot.NewSlicedResource(buildTestSFNT(tabs)), 0); err == nil {
		t.Fatalf("readCmapFromResource(missing cmap) expected error")
	}

	fs := newGoFS(t)
	emptyRec := &faceRec{}
	if cm := fs.coverage(emptyRec); cm != nil {
		t.Fatalf("coverage(emptyRec) = %v, want nil", cm)
	}

	missingPath := filepath.Join(t.TempDir(), "does-not-exist.ttf")
	missingRec := fs.register(&faceRec{path: missingPath})
	if cm := fs.coverage(missingRec); cm != nil {
		t.Fatalf("coverage(missingPath) = %v, want nil", cm)
	}
	if missingRec.loaded || missingRec.err != nil {
		t.Fatalf("coverage failure must not mark face loaded or errored")
	}
	if f := fs.load(missingRec); f != nil || !missingRec.loaded || missingRec.err == nil {
		t.Fatalf("load(missingPath) expected clean load error: f=%v loaded=%v err=%v", f, missingRec.loaded, missingRec.err)
	}

	if _, err := parseFont(&faceRec{path: "test:oob", data: ttc, index: 5}); err == nil {
		t.Fatalf("parseFont(data OOB index) expected error")
	}
	if _, err := parseFont(&faceRec{path: "test:bad", data: []byte("bad font bytes")}); err == nil {
		t.Fatalf("parseFont(corrupt bytes) expected error")
	}
}

func BenchmarkCoverageColdBytes(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		cm, err := readCmapFromResource(ot.NewSlicedResource(arabicTTF), 0)
		if err != nil || cm == nil {
			b.Fatalf("readCmapFromResource(arabicTTF, 0) = %v, %v", cm, err)
		}
	}
}

func BenchmarkCoverageHotBytes(b *testing.B) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		b.Fatal(err)
	}
	rec := fs.register(&faceRec{family: "Arab", weight: WeightRegular, path: "bench:arab", data: arabicTTF})
	if fs.coverage(rec) == nil {
		b.Fatal("nil cmap")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !fs.mapsRune(rec, 'ع') {
			b.Fatal("expected coverage hit")
		}
	}
}
