package text

import (
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/go-text/typesetting/language"
)

// Language-aware glyph selection (ADR-010). Text has a language: a BCP 47
// tag in Style.Lang or Run.Lang, "" meaning the system default (the
// preferred languages of the FontSystem). It selects the fallback font for
// characters shared by several languages (Han characters are drawn
// differently in Simplified and Traditional Chinese, Hong Kong Chinese,
// Japanese and Korean) and the OpenType language system HarfBuzz applies
// (locl). Han text whose language is not Chinese, Japanese or Korean uses
// the first such language among the preferred ones, else Simplified
// Chinese, as browsers do.

// cjkLocale is one of the regional Han typographic conventions fonts
// provide separate designs for.
type cjkLocale uint8

const (
	cjkNone cjkLocale = iota
	cjkSC             // Simplified Chinese (mainland China, Singapore)
	cjkTC             // Traditional Chinese (Taiwan)
	cjkHK             // Traditional Chinese (Hong Kong, Macau)
	cjkJP             // Japanese
	cjkKR             // Korean
	numCJK
)

// cjkTags are the language tags of the locales, used for fallback queries
// and as HarfBuzz languages.
var cjkTags = [numCJK]string{"", "zh-Hans", "zh-Hant", "zh-HK", "ja", "ko"}

// canonLang returns tag reduced to language[-Script][-REGION] in canonical
// case ("zh_tw" gives "zh-TW", "zh-hant-hk" gives "zh-Hant-HK"). POSIX
// locale names ("ja_JP.UTF-8") are accepted. Variants and extensions are
// dropped. It returns "" for "" and for tags without a 2-3 letter language
// subtag (including "C" and "POSIX"). A tag that is already canonical is
// returned without allocating.
func canonLang(tag string) string {
	if tag == "" {
		return ""
	}
	if i := strings.IndexAny(tag, ".@"); i >= 0 {
		tag = tag[:i]
	}
	var buf [16]byte
	n := 0
	part := 0 // 0: language, 1: script or region, 2: region
	for start := 0; start <= len(tag); {
		end := start
		for end < len(tag) && tag[end] != '-' && tag[end] != '_' {
			end++
		}
		sub := tag[start:end]
		start = end + 1
		switch {
		case part == 0:
			if (len(sub) != 2 && len(sub) != 3) || !alpha(sub) {
				return ""
			}
			n += copy(buf[n:], sub)
			lowerASCII(buf[:n])
			part = 1
		case part == 1 && len(sub) == 4 && alpha(sub):
			buf[n] = '-'
			copy(buf[n+1:], sub)
			lowerASCII(buf[n+1 : n+5])
			buf[n+1] -= 'a' - 'A'
			n += 5
			part = 2
		case part <= 2 && ((len(sub) == 2 && alpha(sub)) || (len(sub) == 3 && digits(sub))):
			buf[n] = '-'
			copy(buf[n+1:], sub)
			upperASCII(buf[n+1 : n+1+len(sub)])
			n += 1 + len(sub)
			part = 3
		default:
			// Variants, extensions and private use: stop.
			start = len(tag) + 1
		}
	}
	if string(buf[:n]) == tag {
		return tag
	}
	return string(buf[:n])
}

func alpha(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func lowerASCII(b []byte) {
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
}

func upperASCII(b []byte) {
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - ('a' - 'A')
		}
	}
}

// langParts splits a canonical tag into its language, script and region.
func langParts(tag string) (lang, script, region string) {
	lang, rest, _ := strings.Cut(tag, "-")
	if len(rest) >= 4 && rest[0] >= 'A' && rest[0] <= 'Z' && (len(rest) == 4 || rest[4] == '-') {
		script, rest = rest[:4], strings.TrimPrefix(rest[4:], "-")
	}
	return lang, script, rest
}

// cjkOf returns the Han convention a canonical tag asks for, or cjkNone for
// languages other than Chinese, Japanese and Korean. Chinese follows the
// script subtag, then the region: TW gives Traditional, HK and MO Hong Kong
// Traditional, others Simplified. Cantonese defaults to Hong Kong.
func cjkOf(tag string) cjkLocale {
	lang, script, region := langParts(tag)
	switch lang {
	case "ja":
		return cjkJP
	case "ko":
		return cjkKR
	case "zh", "cmn", "yue":
	default:
		return cjkNone
	}
	hk := region == "HK" || region == "MO"
	switch script {
	case "Hans":
		return cjkSC
	case "Hant":
		if hk {
			return cjkHK
		}
		return cjkTC
	}
	switch {
	case hk:
		return cjkHK
	case region == "TW":
		return cjkTC
	case lang == "yue" && region == "":
		return cjkHK
	}
	return cjkSC
}

// hanLocale returns the Han convention for text of a canonical tag: the
// tag's own, else the first among the preferred languages, else
// Simplified Chinese.
func (fs *FontSystem) hanLocale(tag string) cjkLocale {
	if c := cjkOf(tag); c != cjkNone {
		return c
	}
	for _, l := range fs.langs {
		if c := cjkOf(l); c != cjkNone {
			return c
		}
	}
	return cjkSC
}

// chainLang reduces a canonical tag to what selects fallback fonts, so
// texts that would pick the same fonts share a chain. Chinese, Japanese
// and Korean map to their Han convention. With DirectWrite or Fontconfig
// dynamic fallback, non-CJK tags keep their full canonical form (including
// region, such as "pa-PK" vs "pa-IN" or "en-US") so fallback queries preserve
// regional script selection; with CoreText the language[-script] subtags are
// kept; elsewhere only the Han convention matters, and other languages share
// the default chain.
func (fs *FontSystem) chainLang(tag string) string {
	if tag == "" {
		return ""
	}
	if c := cjkOf(tag); c != cjkNone {
		return cjkTags[c]
	}
	if fs.directWrite {
		return tag
	}
	if fs.coreText {
		lang, script, _ := langParts(tag)
		if script != "" {
			return lang + "-" + script
		}
		return lang
	}
	if fs.fcFallbackEnabled() {
		return tag
	}
	return ""
}

// SetLanguages updates the preferred languages used when Style.Lang and
// Run.Lang are empty (ADR-010, ADR-025, D4476). Tags are canonicalized,
// deduplicated, and copied; invalid tags are dropped. Passing nil, an empty
// slice, or only invalid tags clears preferred languages (returning true when
// previously non-empty). When the canonical list changes, it clears cached
// fallback chains, shaped runs, and layouts, advances Generation(), and
// returns true. Calling SetLanguages on a nil or closed FontSystem, or with a
// list canonicalizing to the current preferred languages, is a no-op and
// returns false.
func (fs *FontSystem) SetLanguages(langs []string) bool {
	if fs == nil {
		return false
	}
	next := canonLangs(langs)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed || slices.Equal(fs.langs, next) {
		return false
	}
	fs.langs = next
	fs.invalidateAfterRegisterLocked()
	return true
}

// scriptLocaleTag resolves the BCP 47 locale tag for script s under tag:
// Han and Bopomofo use the run's Han convention, kana defaults to "ja" and
// Hangul defaults to "ko" unless tag explicitly requests a CJK convention,
// and other scripts use tag or fall back to the first preferred language
// ("" when unset).
func (fs *FontSystem) scriptLocaleTag(s language.Script, tag string) string {
	switch s {
	case language.Han, language.Bopomofo:
		return cjkTags[fs.hanLocale(tag)]
	case language.Hiragana, language.Katakana:
		if c := cjkOf(tag); c != cjkNone {
			return cjkTags[c]
		}
		return "ja"
	case language.Hangul:
		if c := cjkOf(tag); c != cjkNone {
			return cjkTags[c]
		}
		return "ko"
	}
	if tag == "" && len(fs.langs) > 0 {
		return fs.langs[0]
	}
	return tag
}

// shapingLanguage returns the language HarfBuzz shapes a run with: for Han
// and Bopomofo the run's Han convention, for kana Japanese and for Hangul
// Korean unless the text is Chinese, Japanese or Korean, and for other
// scripts the text's language (the first preferred one when unset, else
// English).
func (fs *FontSystem) shapingLanguage(s language.Script, tag string) language.Language {
	resolved := fs.scriptLocaleTag(s, tag)
	switch resolved {
	case "":
		return langEN
	case "ja":
		return langJA
	case "ko":
		return langKO
	}
	return fs.hbLang(resolved)
}

// hbLang converts a canonical tag to a HarfBuzz language, memoized.
func (fs *FontSystem) hbLang(tag string) language.Language {
	if l, ok := fs.hbLangs[tag]; ok {
		return l
	}
	l := language.NewLanguage(tag)
	if fs.hbLangs == nil {
		fs.hbLangs = map[string]language.Language{}
	}
	if len(fs.hbLangs) < maxLangs {
		fs.hbLangs[tag] = l
	}
	return l
}

// maxLangs bounds the memoized HarfBuzz languages.
const maxLangs = 256

// SystemLanguages returns the user's preferred languages, most preferred
// first, as canonical BCP 47 tags: on macOS the system's preferred
// languages, on Windows the user's preferred UI languages, elsewhere
// LANGUAGE, LC_ALL, LC_MESSAGES and LANG.
func SystemLanguages() []string {
	if l := ctPreferredLanguages(); len(l) > 0 {
		return canonLangs(l)
	}
	if l := windowsPreferredLanguages(); len(l) > 0 {
		return canonLangs(l)
	}
	var raw []string
	if v := os.Getenv("LANGUAGE"); v != "" {
		raw = append(raw, strings.Split(v, ":")...)
	}
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			raw = append(raw, v)
		}
	}
	return canonLangs(raw)
}

// SystemRegionalFormat returns the locale the user formats dates, times
// and numbers with (the "Region" or "Regional format" setting), as a
// canonical BCP 47 tag, "" when unknown (ADR-025): on macOS the AppleLocale
// preference, on Windows the user default locale, elsewhere the first set
// of LC_ALL, LC_TIME, LC_NUMERIC and LANG.
func SystemRegionalFormat() string {
	if f := ctRegionalFormat(); f != "" {
		return canonLang(f)
	}
	if f := windowsRegionalFormat(); f != "" {
		return canonLang(f)
	}
	return EnvRegionalFormat(os.Getenv)
}

// SystemNumericFormat returns the locale the user formats numbers with on
// Linux (the first set of LC_ALL, LC_NUMERIC and LANG) as a canonical BCP 47
// tag and reports whether one of those variables was explicitly set (including
// C/POSIX, which yields ("", true)) (ADR-062). Returns ("", false) when unset
// or on non-Linux platforms. It does not override SystemRegionalFormat.
func SystemNumericFormat() (string, bool) {
	if runtime.GOOS != "linux" {
		return "", false
	}
	return EnvNumericFormat(os.Getenv)
}

// EnvRegionalFormat follows the C library: the first set variable decides,
// so LC_ALL=C gives "" without looking at LANG.
func EnvRegionalFormat(getenv func(string) string) string {
	tag, _ := firstEnvTag(getenv, "LC_ALL", "LC_TIME", "LC_NUMERIC", "LANG")
	return tag
}

// EnvNumericFormat returns the numeric formatting locale from LC_ALL,
// LC_NUMERIC and LANG and reports whether any of those variables was explicitly
// set (so LC_NUMERIC=C/POSIX returns ("", true) rather than looking unset).
func EnvNumericFormat(getenv func(string) string) (string, bool) {
	return firstEnvTag(getenv, "LC_ALL", "LC_NUMERIC", "LANG")
}

func firstEnvTag(getenv func(string) string, keys ...string) (string, bool) {
	for _, k := range keys {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return canonLang(v), true
		}
	}
	return "", false
}

// CanonicalLanguages canonicalizes BCP 47 language tags, dropping invalid tags
// and duplicates using the exact same rules as FontSystem.SetLanguages.
func CanonicalLanguages(tags []string) []string {
	return canonLangs(tags)
}

// canonLangs canonicalizes tags, dropping invalid ones and duplicates.
func canonLangs(tags []string) []string {
	var out []string
	for _, t := range tags {
		if c := canonLang(strings.TrimSpace(t)); c != "" && !contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
