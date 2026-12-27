package text

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func newSystemFS(t *testing.T) *FontSystem {
	t.Helper()
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []struct {
		w            Weight
		mono, italic bool
	}{{400, false, false}, {700, false, false}, {400, true, false}, {700, true, false}, {400, false, true}, {400, true, true}} {
		fam := FontSansSerif
		if k.mono {
			fam = FontMonospace
		}
		t.Logf("chain weight=%d mono=%v italic=%v:", k.w, k.mono, k.italic)
		for _, s := range fs.describeChain(k.w, fam, k.italic) {
			t.Logf("  %s", s)
		}
	}
	return fs
}

// cjkFace returns the face drawing CJK text in the regular style, or nil
// when that is a bundled Go font (no CJK system font).
func (fs *FontSystem) cjkFace() *faceRec {
	g := fs.Layout("中", Style{Size: 14}, LayoutOptions{}).Lines[0].Glyphs[0]
	fs.mu.Lock()
	defer fs.mu.Unlock()
	r := fs.faces[g.Face-1]
	if g.ID == 0 || strings.HasPrefix(r.path, "go:") {
		return nil
	}
	return r
}

func TestSystemFontsLayout(t *testing.T) {
	fs := newSystemFS(t)
	p := fs.Layout("Hello, World", Style{Size: 14}, LayoutOptions{})
	if p.Width <= 0 || len(p.Lines[0].Glyphs) != 12 {
		t.Fatalf("system layout %+v", p)
	}
	g := p.Lines[0].Glyphs[0]
	if _, _, _, ok := fs.RasterizeGlyph(sceneKey(g, 14)); !ok {
		t.Error("system font glyph did not rasterize")
	}
	b := fs.Layout("Hello, World", Style{Size: 14, Weight: WeightBold}, LayoutOptions{})
	bg := b.Lines[0].Glyphs[0]
	if runtime.GOOS == "js" {
		// js/wasm ships only Go Regular and Go Mono, so bold uses syntheticBold
		// which preserves shaping advances and widens rasterized ink.
		brec := testFaceByID(fs, bg.Face)
		if bg.Face == g.Face || brec == nil || !brec.syntheticBold {
			t.Errorf("bold face %d (%+v), regular face %d", bg.Face, brec, g.Face)
		}
		regMask, _, _, regOK := fs.RasterizeGlyph(sceneKey(g, 14))
		boldMask, _, _, boldOK := fs.RasterizeGlyph(sceneKey(bg, 14))
		if !regOK || !boldOK || boldMask.Rect.Dx() <= regMask.Rect.Dx() {
			t.Errorf("synthetic bold mask ok=%v width=%d, regular ok=%v width=%d", boldOK, rectWidth(boldMask), regOK, rectWidth(regMask))
		}
	} else if bg.Face == g.Face || b.Width <= p.Width {
		// Variable-font instances share one parsed font; each must still shape
		// with its own weight.
		t.Errorf("bold face %d width %v, regular face %d width %v", bg.Face, b.Width, g.Face, p.Width)
	}
}

func TestSystemCJKFallbackAndWrap(t *testing.T) {
	fs := newSystemFS(t)
	cjk := fs.cjkFace()
	if cjk == nil {
		t.Skip("no CJK system font")
	}
	st := Style{Size: 14}
	const mixed = "Hello 中文"
	l := fs.Layout(mixed, st, LayoutOptions{}).Lines[0]
	if l.Glyphs[0].Face == cjk.id || l.Glyphs[len(l.Glyphs)-1].Face != cjk.id {
		t.Errorf("mixed faces %+v (cjk face %d)", l.Glyphs, cjk.id)
	}
	if m := fs.Metrics(st); l.Ascent < m.Ascent || l.Descent < m.Descent {
		t.Errorf("line ascent/descent %v/%v below primary %+v", l.Ascent, l.Descent, m)
	}
	g := l.Glyphs[len(l.Glyphs)-1]
	if _, _, _, ok := fs.RasterizeGlyph(sceneKey(g, 14)); !ok {
		t.Error("CJK glyph did not rasterize")
	}

	const s = "中文字符测试换行"
	for _, size := range []float32{14, 17.5, 28} {
		st := Style{Size: size}
		three := fs.Layout("中文字", st, LayoutOptions{}).Width
		p := fs.Layout(s, st, LayoutOptions{MaxWidth: three + 0.5*size, Wrap: true})
		if got, want := lineTexts(p, s), []string{"中文字", "符测试", "换行"}; !slices.Equal(got, want) {
			t.Errorf("size %v: lines %q, want %q", size, got, want)
		}
		for i := range p.Lines {
			if !Fits(&p.Lines[i], three+0.5*size) {
				t.Errorf("size %v: line %d does not fit", size, i)
			}
		}
		// Min-content of CJK text equals the widest single character (including padded ink).
		one := fs.Layout("中", st, LayoutOptions{}).Width
		var wantOne float32
		for _, r := range s {
			wantOne = max(wantOne, fs.Layout(string(r), st, LayoutOptions{}).Width)
		}
		if wantOne < one || wantOne > one+2 {
			t.Errorf("size %v: widest CJK char %v outside [%v, %v]", size, wantOne, one, one+2)
		}
		// Allow 1 LSB of 26.6 fixed-point rounding when glyphs accumulate mid-run.
		if mc := fs.Layout(s, st, LayoutOptions{MaxWidth: 1, Wrap: true}); len(mc.Lines) != 8 || mc.Width < wantOne-1.0/64 || mc.Width > wantOne+1.0/64 {
			t.Errorf("size %v: CJK min-content %v lines, width %v (want %v +/- 1/64, one char %v)", size, len(mc.Lines), mc.Width, wantOne, one)
		}
	}
}

func TestLinuxDiscovery(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, data []byte) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Go fonts stand in for DejaVu: discovery only reads names and weights
	// (Go Bold declares weight 600).
	regular := write("truetype/dejavu/DejaVuSans.ttf", goregular.TTF)
	write("truetype/dejavu/DejaVuSans-Bold.ttf", gobold.TTF)
	write("truetype/dejavu/DejaVuSansMono.ttf", gomono.TTF)
	write("truetype/other/README", []byte("not a font"))
	write("truetype/broken/LiberationSans-Regular.ttf", []byte("garbage"))

	fs := newGoFS(t)
	fs.discoverWith(linuxFonts(), walkFinder([]string{root, filepath.Join(root, "missing")}))
	if len(fs.sans) != 2 || fs.sans[0].weight != 400 || fs.sans[1].weight <= 500 || fs.sans[0].path != regular {
		for _, r := range fs.sans {
			t.Logf("sans %d %s %q", r.weight, r.path, r.family)
		}
		t.Fatalf("sans family %d faces, want regular+bold at %s", len(fs.sans), regular)
	}
	if len(fs.mono) != 1 || len(fs.cjk[cjkSC]) != 0 {
		t.Fatalf("mono %d cjk %d", len(fs.mono), len(fs.cjk[cjkSC]))
	}
	if len(fs.symbols) != 1 || fs.symbols[0] != fs.sans[0] {
		t.Errorf("symbols family not shared with sans: %+v", fs.symbols)
	}
	ch := fs.chainFor(WeightRegular, FontSansSerif, false, "")
	if len(ch.faces) != 2 || ch.primary != fs.sans[0] || ch.faces[1] != fs.goSans[0] {
		t.Errorf("chain %v", fs.describeChain(WeightRegular, FontSansSerif, false))
	}
	if ch := fs.chainFor(WeightBold, FontSansSerif, false, ""); ch.primary != fs.sans[1] {
		t.Errorf("bold primary %+v", ch.primary)
	}
	if p := fs.Layout("ok", Style{Size: 14}, LayoutOptions{}); p.Lines[0].Glyphs[0].Face != fs.sans[0].id {
		t.Error("layout did not use the discovered face")
	}
}

func TestWindowsDiscovery(t *testing.T) {
	root := t.TempDir()
	write := func(dir, name string, data []byte) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("WINDIR", filepath.Join(root, "Windows"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Local"))
	system, user := filepath.Join(root, "Windows", "Fonts"), filepath.Join(root, "Local", "Microsoft", "Windows", "Fonts")
	// Go fonts stand in for the Windows ones: their family name matches no
	// collection family, so the collections fall back to face 0.
	write(system, "segoeui.ttf", goregular.TTF)
	write(system, "segoeuib.ttf", gobold.TTF)
	write(system, "segoeuii.ttf", goitalic.TTF)
	write(system, "consola.ttf", gomono.TTF)
	write(system, "msyh.ttc", goregular.TTF)
	write(user, "malgun.ttf", goregular.TTF) // installed for the user only

	fs := newGoFS(t)
	fs.discoverWith(windowsFonts(), dirFinder(windowsFontDirs()))
	if len(fs.sans) != 2 || filepath.Base(fs.sans[0].path) != "segoeui.ttf" || len(fs.mono) != 1 {
		t.Fatalf("sans %d faces, mono %d", len(fs.sans), len(fs.mono))
	}
	sc := fs.cjk[cjkSC]
	if len(sc) != 1 || filepath.Base(sc[0].path) != "msyh.ttc" || sc[0].index != 0 {
		t.Fatalf("SC family %+v", sc)
	}
	// No TC or Hong Kong font: both borrow SC; Japanese too.
	for _, loc := range []cjkLocale{cjkTC, cjkHK, cjkJP} {
		if len(fs.cjk[loc]) != 1 || fs.cjk[loc][0] != sc[0] {
			t.Errorf("Han convention %d did not borrow SC: %+v", loc, fs.cjk[loc])
		}
	}
	kr := fs.cjk[cjkKR]
	if len(kr) != 1 || filepath.Dir(kr[0].path) != user || len(fs.korean) != 1 || fs.korean[0] != kr[0] {
		t.Errorf("Korean %+v, Han KR %+v", fs.korean, kr)
	}
	if len(fs.symbols) != 0 || len(fs.emoji) != 0 {
		t.Errorf("symbols %+v emoji %+v", fs.symbols, fs.emoji)
	}

	write(system, "SegUIVar.ttf", goregular.TTF)
	write(user, "CascadiaMono.ttf", gomono.TTF)
	write(system, "Nirmala.ttf", goregular.TTF)
	write(system, "Nirmalab.ttf", gobold.TTF)
	write(system, "Leelawui.ttf", goregular.TTF)
	write(system, "seguisym.ttf", goregular.TTF)
	colr, cpal := testColorTables(0, 10, 20)
	write(system, "seguiemj.ttf", testColorFont(t, colr, cpal))
	fs = newGoFS(t)
	fs.discoverWith(windowsFonts(), dirFinder(windowsFontDirs()))
	fs.cjkI[cjkSC] = fs.obliques(fs.cjk[cjkSC])
	fs.koreanI = fs.obliques(fs.korean)
	fs.symbolsI = fs.obliques(fs.symbols)
	if len(fs.scripts) != 2 || len(fs.scripts[0]) != 2 || len(fs.scriptsI) != 2 || !fs.scriptsI[0][0].oblique {
		t.Fatalf("script families %v, italics %v", fs.scripts, fs.scriptsI)
	}
	check := func(mono, italic bool, primary, last string) {
		t.Helper()
		fam := FontSansSerif
		if mono {
			fam = FontMonospace
		}
		ch := fs.chainFor(WeightRegular, fam, italic, "th")
		got := make([]string, 0, len(ch.faces))
		for _, r := range ch.faces {
			name := r.path
			if r.data == nil {
				name = filepath.Base(name)
			}
			got = append(got, name)
		}
		want := []string{primary, "msyh.ttc", "malgun.ttf", "Nirmala.ttf", "Leelawui.ttf", "seguiemj.ttf", "seguisym.ttf", last}
		if !slices.Equal(got, want) || ch.fallbackAt != len(want)-1 || ch.primary != ch.faces[0] {
			t.Errorf("mono=%v italic=%v: chain %v, fallbackAt %d, want %v", mono, italic, got, ch.fallbackAt, want)
		}
	}
	check(false, false, "SegUIVar.ttf", "go:Go")
	if runtime.GOOS == "js" {
		check(false, true, "segoeuii.ttf", "go:Go")
		ch := fs.chainFor(WeightRegular, FontSansSerif, true, "th")
		if last := ch.faces[len(ch.faces)-1]; last.path != "go:Go" || !last.oblique {
			t.Errorf("js italic fallback = %+v, want path=go:Go oblique=true", last)
		}
	} else {
		check(false, true, "segoeuii.ttf", "go:Go Italic")
	}
	check(true, false, "CascadiaMono.ttf", "go:Go Mono")
	if fs.sansI[0].oblique || !fs.sansI[0].italic {
		t.Fatal("preferred upright replaced the real italic")
	}
	if r := fs.emoji.pick(WeightRegular); r == nil || r.color != ColorLayers || fs.ColorFormat(r.id) != ColorLayers || !fs.IsColorFace(r.id) {
		t.Fatalf("emoji slot %+v colorFormat=%v", r, fs.ColorFormat(r.id))
	}
	if got := prepareEmoji(fs.emoji, false); len(got) != 0 {
		t.Fatal("COLR-only emoji became a Linux candidate")
	}
}

// TestFallbackCoverageReadsCmap checks that the fallback chain finds the
// face covering a grapheme without loading the faces before it, and loads
// none for a grapheme no face covers (D1345). A face whose character map
// covers the grapheme but which fails to load is still skipped.
func TestFallbackCoverageReadsCmap(t *testing.T) {
	root := t.TempDir()
	system := filepath.Join(root, "Windows", "Fonts")
	t.Setenv("WINDIR", filepath.Join(root, "Windows"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Local"))
	if err := os.MkdirAll(system, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(system, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ld, err := ot.NewLoader(bytes.NewReader(hebrewTTF))
	if err != nil {
		t.Fatal(err)
	}
	tabs := map[string][]byte{}
	for _, tag := range ld.Tables() {
		if tabs[tag.String()], err = ld.RawTable(tag); err != nil {
			t.Fatal(err)
		}
	}
	tabs["maxp"] = tabs["maxp"][:2] // go-text rejects the font, not its cmap
	write("segoeui.ttf", goregular.TTF)
	write("Nirmala.ttf", buildTestSFNT(tabs))
	write("Leelawui.ttf", hebrewTTF)
	write("Ebrima.ttf", arabicTTF)
	write("seguisym.ttf", goregular.TTF)

	fs := newGoFS(t)
	fs.discoverWith(windowsFonts(), dirFinder(windowsFontDirs()))
	if len(fs.scripts) != 3 {
		t.Fatalf("script families %v", fs.scripts)
	}
	broken, hebrew, arabic := fs.scripts[0][0], fs.scripts[1][0], fs.scripts[2][0]
	faceOf := func(s string) uint32 {
		t.Helper()
		return fs.Layout(s, Style{Size: 14}, LayoutOptions{}).Lines[0].Glyphs[0].Face
	}
	loaded := func(want ...*faceRec) {
		t.Helper()
		for _, r := range []*faceRec{broken, hebrew, arabic, fs.symbols[0]} {
			if r.loaded != slices.Contains(want, r) {
				t.Errorf("%s: loaded %v", filepath.Base(r.path), r.loaded)
			}
		}
	}

	if got := faceOf("\U0010FFFD"); got != fs.sans[0].id {
		t.Errorf("uncovered character face %d, want primary %d", got, fs.sans[0].id)
	}
	loaded()
	if got := faceOf("ب"); got != arabic.id {
		t.Errorf("Arabic face %d, want %d", got, arabic.id)
	}
	loaded(arabic)
	if broken.cmap == nil || broken.cmap.cm == nil {
		t.Fatal("did not read the character map of the unparsable font")
	}
	if got := faceOf("א"); got != hebrew.id || broken.face != nil {
		t.Errorf("Hebrew face %d, want %d (broken face %v)", got, hebrew.id, broken.face)
	}
	loaded(arabic, broken, hebrew)
	if broken.cmap.cm != nil {
		t.Error("kept the character map read alone after parsing failed")
	}
}

// TestWindowsSystemFonts checks the list against a real installation (the
// Windows VM, D921): every listed file present is used with the expected
// family, so a family name that no longer matches is caught.
func TestWindowsSystemFonts(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows font discovery")
	}
	fs := newSystemFS(t)
	installed := dirFinder(windowsFontDirs())
	sansFile, sansFamily := "segoeui.ttf", "Segoe UI"
	if _, ok := installed("SegUIVar.ttf"); ok {
		sansFile, sansFamily = "SegUIVar.ttf", "Segoe UI Variable"
		primary := fs.chainFor(WeightRegular, FontSansSerif, false, "").primary
		if primary == nil || !primary.variable || primary.wght != 400 || primary.omax <= primary.omin ||
			primary.family != sansFamily {
			t.Errorf("sans chain primary %+v, want Segoe UI Variable with wght and opsz", primary)
		} else if fs.instance(primary, 12) == fs.instance(primary, 32) {
			t.Error("12 and 32 logical px selected the same optical instance")
		}
	}
	monoFile, monoFamily := "consola.ttf", "Consolas"
	if _, ok := installed("CascadiaMono.ttf"); ok {
		monoFile, monoFamily = "CascadiaMono.ttf", "Cascadia Mono"
	}
	if _, ok := installed("segoeuii.ttf"); ok {
		italic := fs.chainFor(WeightRegular, FontSansSerif, true, "").primary
		if italic == nil || !strings.EqualFold(filepath.Base(italic.path), "segoeuii.ttf") || italic.oblique {
			t.Errorf("italic chain primary %+v, want real Segoe UI Italic", italic)
		}
	}
	for _, c := range []struct {
		slot   string
		fam    family
		file   string
		family string
	}{
		{"sans", fs.sans, sansFile, sansFamily},
		{"mono", fs.mono, monoFile, monoFamily},
		{"emoji", fs.emoji, "seguiemj.ttf", "Segoe UI Emoji"},
		{"Han SC", fs.cjk[cjkSC], "msyh.ttc", "Microsoft YaHei UI"},
		{"Han TC", fs.cjk[cjkTC], "msjh.ttc", "Microsoft JhengHei UI"},
		{"Han HK", fs.cjk[cjkHK], "msjh.ttc", "Microsoft JhengHei UI"},
		{"Han JP", fs.cjk[cjkJP], "YuGothR.ttc", "Yu Gothic UI"},
		{"Han KR", fs.cjk[cjkKR], "malgun.ttf", "Malgun Gothic"},
		{"Korean", fs.korean, "malgun.ttf", "Malgun Gothic"},
		{"symbols", fs.symbols, "seguisym.ttf", "Segoe UI Symbol"},
	} {
		if _, ok := installed(c.file); !ok {
			t.Logf("%s: %s is not installed", c.slot, c.file)
			continue
		}
		r := c.fam.pick(WeightRegular)
		if r == nil || !strings.EqualFold(filepath.Base(r.path), c.file) || r.family != c.family {
			t.Errorf("%s: %+v, want %q from %s", c.slot, r, c.family, c.file)
		}
	}
	for _, c := range []struct {
		slot string
		fam  family
	}{{"sans", fs.sans}, {"mono", fs.mono}, {"Han SC", fs.cjk[cjkSC]}} {
		if len(c.fam) == 0 {
			continue
		}
		if b := c.fam.pick(WeightBold); b.weight < 600 {
			t.Errorf("%s has no bold face: %+v", c.slot, b)
		}
	}
}

func TestFamilyPick(t *testing.T) {
	f := family{}
	for _, w := range []Weight{300, 600, 300} {
		f = f.add(&faceRec{weight: w})
	}
	if len(f) != 2 {
		t.Fatalf("family %v", len(f))
	}
	for w, want := range map[Weight]Weight{100: 300, 400: 300, 450: 300, 500: 300, 700: 600, 900: 600} {
		if got := f.pick(w).weight; got != want {
			t.Errorf("pick(%d) = %d, want %d", w, got, want)
		}
	}
	if (family{}).pick(400) != nil {
		t.Error("empty family picked a face")
	}
}
