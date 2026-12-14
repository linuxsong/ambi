package text

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/go-text/typesetting/language"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestCanonLang(t *testing.T) {
	for in, want := range map[string]string{
		"":                "",
		"ja":              "ja",
		"JA":              "ja",
		"zh_tw":           "zh-TW",
		"zh-hant-hk":      "zh-Hant-HK",
		"zh-Hans":         "zh-Hans",
		"ja_JP.UTF-8":     "ja-JP",
		"de_DE@euro":      "de-DE",
		"es-419":          "es-419",
		"en-US-u-ca-greg": "en-US",
		"sr-Latn-RS-x-y":  "sr-Latn-RS",
		"C":               "",
		"POSIX":           "",
		"english":         "",
		"zh--TW":          "zh",
	} {
		if got := canonLang(in); got != want {
			t.Errorf("canonLang(%q) = %q, want %q", in, got, want)
		}
	}
	if n := testing.AllocsPerRun(100, func() { canonLang("zh-Hant-HK") }); n != 0 {
		t.Errorf("canonical tag allocates %v times", n)
	}
}

// The first set variable decides, as in the C library; C and POSIX are
// unknown rather than skipped.
func TestEnvRegionalFormat(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"LANG": "en_GB.UTF-8"}, "en-GB"},
		{map[string]string{"LANG": "en_US.UTF-8", "LC_NUMERIC": "de_DE.UTF-8"}, "de-DE"},
		{map[string]string{"LANG": "en_US.UTF-8", "LC_NUMERIC": "de_DE.UTF-8", "LC_TIME": "fr_FR.UTF-8"}, "fr-FR"},
		{map[string]string{"LC_TIME": "fr_FR.UTF-8", "LC_ALL": "sr_RS@latin"}, "sr-RS"},
		{map[string]string{"LANG": "zh_CN.UTF-8", "LC_ALL": "C.UTF-8"}, ""},
		{map[string]string{"LANG": "zh_CN.UTF-8", "LC_TIME": "POSIX"}, ""},
		{map[string]string{"LANG": "zh_CN.UTF-8", "LC_ALL": " "}, "zh-CN"},
		{map[string]string{"LANGUAGE": "ja:en", "LC_MESSAGES": "ja_JP.UTF-8"}, ""},
	} {
		if got := EnvRegionalFormat(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("EnvRegionalFormat(%v) = %q, want %q", c.env, got, c.want)
		}
	}
}

func TestEnvNumericFormat(t *testing.T) {
	for _, c := range []struct {
		env     map[string]string
		wantTag string
		wantSet bool
	}{
		{nil, "", false},
		{map[string]string{"LC_TIME": "de_DE.UTF-8"}, "", false},
		{map[string]string{"LANG": "en_GB.UTF-8"}, "en-GB", true},
		{map[string]string{"LANG": "en_US.UTF-8", "LC_TIME": "fr_FR.UTF-8"}, "en-US", true},
		{map[string]string{"LANG": "en_US.UTF-8", "LC_TIME": "en_US.UTF-8", "LC_NUMERIC": "de_DE.UTF-8"}, "de-DE", true},
		{map[string]string{"LC_NUMERIC": "de_DE.UTF-8", "LC_ALL": "fr_FR.UTF-8"}, "fr-FR", true},
		{map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": "C"}, "", true},
		{map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": "POSIX"}, "", true},
		{map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": "C.UTF-8"}, "", true},
		{map[string]string{"LC_NUMERIC": "de_DE.UTF-8", "LC_ALL": "POSIX"}, "", true},
		{map[string]string{"LANG": "zh_CN.UTF-8", "LC_NUMERIC": " "}, "zh-CN", true},
		{map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": " ", "LANG": "C"}, "", true},
	} {
		if got, gotSet := EnvNumericFormat(func(k string) string { return c.env[k] }); got != c.wantTag || gotSet != c.wantSet {
			t.Errorf("EnvNumericFormat(%v) = (%q, %v), want (%q, %v)", c.env, got, gotSet, c.wantTag, c.wantSet)
		}
	}
}

func TestCJKOf(t *testing.T) {
	for tag, want := range map[string]cjkLocale{
		"zh": cjkSC, "zh-CN": cjkSC, "zh-SG": cjkSC, "zh-Hans": cjkSC, "zh-Hans-HK": cjkSC,
		"zh-TW": cjkTC, "zh-Hant": cjkTC, "zh-Hant-TW": cjkTC,
		"zh-HK": cjkHK, "zh-MO": cjkHK, "zh-Hant-HK": cjkHK, "yue": cjkHK, "yue-Hans": cjkSC,
		"ja": cjkJP, "ja-JP": cjkJP, "ko": cjkKR, "ko-KR": cjkKR,
		"en": cjkNone, "": cjkNone, "vi": cjkNone,
	} {
		if got := cjkOf(tag); got != want {
			t.Errorf("cjkOf(%q) = %v, want %v", tag, got, want)
		}
	}
}

func TestLayoutRunsLanguageInheritance(t *testing.T) {
	fs := newGoFS(t)
	// Two distinct glyphs for the same Han character, independent of
	// installed CJK fonts. "C" explicitly requests the default (SC).
	for locale, gid := range map[cjkLocale]uint16{cjkJP: 36, cjkSC: 37} {
		tabs := unpackSFNTTables(t, goregular.TTF)
		tabs["cmap"] = buildFormat4CmapNoSpace('直', gid)
		fs.cjk[locale] = family{fs.register(&faceRec{data: buildTestSFNT(tabs), weight: WeightRegular})}
	}
	checkRunInheritance(t, fs, "直直直", Style{Size: 17, Lang: "ja"}, Run{Lang: "C"})
}

func TestShapingLanguage(t *testing.T) {
	fs, err := NewFontSystem(Options{Languages: []string{"en-US", "ja_JP"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		s    language.Script
		tag  string
		want string
	}{
		{language.Han, "", "ja"},   // first CJK preferred language
		{language.Han, "en", "ja"}, // non-CJK text: same
		{language.Han, "zh-TW", "zh-hant"},
		{language.Hangul, "en", "ko"},
		{language.Katakana, "zh-Hans", "zh-hans"},
		{language.Latin, "", "en-us"}, // first preferred language
		{language.Latin, "tr", "tr"},  // Turkish dotted i (locl)
	} {
		if got := fs.shapingLanguage(c.s, c.tag); string(got) != c.want {
			t.Errorf("shapingLanguage(%v, %q) = %q, want %q", c.s, c.tag, got, c.want)
		}
	}
	none, _ := NewFontSystem(Options{})
	if got := none.shapingLanguage(language.Han, ""); got != language.NewLanguage("zh-Hans") {
		t.Errorf("default Han language %q", got)
	}
	if got := none.shapingLanguage(language.Latin, ""); got != langEN {
		t.Errorf("default Latin language %q", got)
	}
}

// hanFamily returns the family of the face drawing 直 (whose design
// differs between the Han conventions) for a language.
func hanFamily(fs *FontSystem, base, run string) string {
	var p *Paragraph
	if run == "-" {
		p = fs.Layout("直", Style{Size: 14, Lang: base}, LayoutOptions{})
	} else {
		p = fs.LayoutRuns("直直", []Run{{End: len("直"), Lang: run}}, Style{Size: 14, Lang: base}, LayoutOptions{})
	}
	g := p.Lines[0].Glyphs[0]
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.faces[g.Face-1].family
}

// TestLangSelectsCJKFace checks that the language picks the Noto Sans CJK
// face of its Han convention on Linux.
func TestLangSelectsCJKFace(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux font discovery")
	}
	fs, err := NewFontSystem(Options{System: true, Languages: []string{"en-US"}})
	if err != nil {
		t.Fatal(err)
	}
	if f := hanFamily(fs, "ja", "-"); !strings.HasPrefix(f, "Noto Sans CJK") {
		t.Skipf("no Noto Sans CJK collection (got %q)", f)
	}
	for _, c := range []struct{ base, run, want string }{
		{"", "-", "Noto Sans CJK SC"},
		{"en", "-", "Noto Sans CJK SC"},
		{"zh-CN", "-", "Noto Sans CJK SC"},
		{"zh-TW", "-", "Noto Sans CJK TC"},
		{"zh-HK", "-", "Noto Sans CJK HK"},
		{"ja", "-", "Noto Sans CJK JP"},
		{"ko", "-", "Noto Sans CJK KR"},
		{"zh-Hans", "ja", "Noto Sans CJK JP"}, // run overrides the paragraph
		{"ja", "", "Noto Sans CJK JP"},        // run inherits
	} {
		if got := hanFamily(fs, c.base, c.run); got != c.want {
			t.Errorf("lang %q run %q: %q, want %q", c.base, c.run, got, c.want)
		}
	}
	// Text without a language follows the preferred languages.
	jp, err := NewFontSystem(Options{System: true, Languages: []string{"en", "ja"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := hanFamily(jp, "", "-"); got != "Noto Sans CJK JP" {
		t.Errorf("preferred ja: %q", got)
	}
}

// TestLangChangesGlyphShapes rasterizes Han characters under each language
// and checks that traditional Chinese, Hong Kong and Japanese each draw some
// of them differently from simplified Chinese, so the language reaches the
// pixels and not only the font name.
func TestLangChangesGlyphShapes(t *testing.T) {
	fs, err := NewFontSystem(Options{System: true, Languages: []string{"en-US"}})
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{"zh-Hans", "zh-Hant", "zh-HK", "ja", "ko"}
	fams := map[string]string{}
	for _, tag := range tags {
		fams[tag] = hanFamily(fs, tag, "-")
	}
	if fams["zh-Hans"] == fams["zh-Hant"] {
		t.Skipf("no per-convention Han fonts: %v", fams)
	}
	draw := func(tag string, r rune) string {
		g := fs.Layout(string(r), Style{Size: 48, Lang: tag}, LayoutOptions{}).Lines[0].Glyphs[0]
		m, x, y, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
		if !ok {
			t.Fatalf("%s %c: no mask", tag, r)
		}
		return fmt.Sprintf("%d,%d,%v,%x", x, y, m.Rect.Size(), m.Pix)
	}
	const sample = "直骨次化遍写角今令关"
	base := map[rune]string{}
	for _, r := range sample {
		base[r] = draw("zh-Hans", r)
	}
	for _, tag := range tags[1:] {
		var diff []rune
		for _, r := range sample {
			if draw(tag, r) != base[r] {
				diff = append(diff, r)
			}
		}
		t.Logf("%s (%s): %d of %d differ from zh-Hans (%s): %s", tag, fams[tag], len(diff), len([]rune(sample)), fams["zh-Hans"], string(diff))
		if len(diff) == 0 && tag != "ko" {
			t.Errorf("%s draws every sample like zh-Hans", tag)
		}
	}
}

func TestPreferredLanguageDirection(t *testing.T) {
	for _, c := range []struct {
		tags []string
		rtl  bool
	}{
		{nil, false}, {[]string{"ſa", "Ko", "i-Klingon", "ar"}, true}, {[]string{"C", "POSIX", "ar"}, true}, {[]string{"en--US", "en-!", "qaa", "he"}, true},
		{[]string{"und", "fa"}, true}, {[]string{"und-Arab"}, true}, {[]string{"und-EG"}, true}, {[]string{"und-US", "ar"}, false},
		{[]string{"fas", "en"}, true}, {[]string{"per"}, true}, {[]string{"ara"}, true}, {[]string{"heb"}, true},
		{[]string{"uzn-AF"}, true}, {[]string{"urd-Latn"}, false}, {[]string{"uz-004"}, true}, {[]string{"i-lux", "ar"}, false},
		{[]string{"az-Arab", "en"}, true}, {[]string{"aZ-lAtN", "ar"}, false},
		{[]string{"az-IR"}, true}, {[]string{"az-AZ", "ar"}, false}, {[]string{"sd-IN"}, false},
		{[]string{"pa-PK"}, true}, {[]string{"pa-IN"}, false}, {[]string{"he-u-ca-hebrew"}, true},
		{[]string{"en-u-nu-arab", "ar"}, false}, {[]string{"ff-Adlm"}, true}, {[]string{"qaa-Unknown", "yi"}, true},
		{[]string{"qaa-Zxxx", "iw"}, true}, {[]string{"en-Hebr-US"}, true}, {[]string{"ar-Latn"}, false},
	} {
		if got := PreferredRightToLeft(c.tags); got != c.rtl {
			t.Errorf("PreferredRightToLeft(%v) = %v, want %v", c.tags, got, c.rtl)
		}
	}
}
