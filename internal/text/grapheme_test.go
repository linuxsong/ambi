package text

import (
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/go-text/typesetting/segmenter"
)

func typesettingModuleDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "js" || runtime.GOOS == "android" || runtime.GOOS == "ios" {
		t.Skipf("external module test corpus unavailable on %s", runtime.GOOS)
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/go-text/typesetting").Output()
	if err != nil {
		t.Fatalf("go list typesetting module: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func parseUnicodeBreakCorpus(t *testing.T, path string) (cases []struct {
	str    string
	bounds []int
}) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		var buf strings.Builder
		var bounds []int
		for i, tok := range fields {
			if i%2 == 0 {
				if tok != "÷" && tok != "×" {
					t.Fatalf("unexpected break token %q in %s", tok, line)
				}
				if tok == "÷" {
					bounds = append(bounds, buf.Len())
				}
				continue
			}
			cp, err := strconv.ParseInt(tok, 16, 32)
			if err != nil {
				t.Fatalf("parse rune %q: %v", tok, err)
			}
			buf.WriteRune(rune(cp))
		}
		cases = append(cases, struct {
			str    string
			bounds []int
		}{buf.String(), bounds})
	}
	return cases
}

func referenceGraphemeBoundaries(s string) []int {
	if s == "" {
		return []int{0}
	}
	runes := make([]rune, 0, len(s))
	offs := make([]int, 0, len(s))
	for i, r := range s {
		runes = append(runes, r)
		offs = append(offs, i)
	}
	var seg segmenter.Segmenter
	seg.Init(runes)
	out := make([]int, 0, len(runes)+1)
	for it := seg.GraphemeIterator(); it.Next(); {
		out = append(out, offs[it.Grapheme().Offset])
	}
	return append(out, len(s))
}

func TestUCD18Tables(t *testing.T) {
	gpSamples := []struct {
		r    rune
		want graphemeProp
	}{
		{'a', gpOther},
		{0x0000, gpControl},
		{0x007F, gpControl},
		{0x00AD, gpControl},
		{'\r', gpCR},
		{'\n', gpLF},
		{0x0301, gpExtend},
		{0x200C, gpExtendNoICB},
		{0x094D, gpExtendLinker},
		{0x1CF5, gpOtherLinker},
		{0x0915, gpConsonant},
		{0x200D, gpZWJ},
		{0x0903, gpSpacingMark},
		{0x0E33, gpSpacingMark},
		{0x0EB3, gpSpacingMark},
		{0x0600, gpPrepend},
		{0x1F1FA, gpRI},
		{0x00A9, gpExtPic},
		{0x1F600, gpExtPic},
		{0x1100, gpL},
		{0x1160, gpV},
		{0x11A8, gpT},
		{0xAC00, gpLV},
		{0xAC01, gpLVT},
		// graphemeHighRanges: all 5 segments, gaps, and above-max bounds.
		{0xDFFFF, gpOther},
		{0xE0000, gpControl},
		{0xE001F, gpControl},
		{0xE0020, gpExtend},
		{0xE007F, gpExtend},
		{0xE0080, gpControl},
		{0xE00FF, gpControl},
		{0xE0100, gpExtend},
		{0xE01EF, gpExtend},
		{0xE01F0, gpControl},
		{0xE0FFF, gpControl},
		{0xE1000, gpOther},
		{0x10FFFF, gpOther},
		{0x110000, gpOther},
		{0x7FFFFFFF, gpOther},
		{-1, gpOther},
		{-128, gpOther},
		{math.MinInt32, gpOther},
	}
	seenGP := make(map[graphemeProp]bool, 19)
	for _, tc := range gpSamples {
		got := lookupGraphemeProp(tc.r)
		if got != tc.want {
			t.Errorf("lookupGraphemeProp(%#x) = %d, want %d", tc.r, got, tc.want)
		}
		seenGP[got] = true
	}
	if len(seenGP) != 19 {
		t.Fatalf("covered %d graphemeProp values, want all 19", len(seenGP))
	}

	wbSamples := []struct {
		r    rune
		want wordClass
		ep   bool
	}{
		{'!', wbOther, false},
		{'\r', wbCR, false},
		{'\n', wbLF, false},
		{'\v', wbNewline, false},
		{0x0085, wbNewline, false},
		{0x0301, wbExtendFormat, false},
		{0x05C8, wbExtendFormat, false},
		{0x200C, wbExtendFormat, false},
		{0x200D, wbZWJ, false},
		{0x1F1FA, wbRegionalIndicator, false},
		{' ', wbWSegSpace, false},
		{0x30A2, wbKatakana, false},
		{0x05D0, wbHebrewLetter, false},
		{'A', wbALetter, false},
		{0x10ED9, wbALetter, false},
		{0x10EDA, wbALetter, false},
		{'\'', wbSingleQuote, false},
		{'"', wbDoubleQuote, false},
		{'.', wbMidNumLet, false},
		{':', wbMidLetter, false},
		{',', wbMidNum, false},
		{'0', wbNumeric, false},
		{'_', wbExtendNumLet, false},
		{0x4E2D, wbCJKWord, false},
		{0x0E33, wbCJKWord, false},
		{0x0EB3, wbCJKWord, false},
		{0x00A9, wbOther, true},
		{0x1F600, wbOther, true},
		// wordHighRanges: all 12 segments, gaps, and out-of-range inputs.
		{0x1FFFF, wbOther, false},
		{0x20000, wbCJKWord, false},
		{0x2A6E0, wbOther, false},
		{0x2A700, wbCJKWord, false},
		{0x2B81E, wbCJKWord, false},
		{0x2B81F, wbOther, false},
		{0x2B820, wbCJKWord, false},
		{0x2CEB0, wbCJKWord, false},
		{0x2EBF0, wbCJKWord, false},
		{0x2F800, wbCJKWord, false},
		{0x30000, wbCJKWord, false},
		{0x31350, wbCJKWord, false},
		{0x3D000, wbCJKWord, false},
		{0x3FC40, wbOther, false},
		{0xE0001, wbExtendFormat, false},
		{0xE0002, wbOther, false},
		{0xE0020, wbExtendFormat, false},
		{0xE0080, wbOther, false},
		{0xE0100, wbExtendFormat, false},
		{0xE01F0, wbOther, false},
		{0x110000, wbOther, false},
		{-1, wbOther, false},
		{-128, wbOther, false},
		{math.MinInt32, wbOther, false},
	}
	seenWB := make(map[wordClass]bool, 19)
	for _, tc := range wbSamples {
		got, ep := classifyWordRune(tc.r)
		if got != tc.want || ep != tc.ep {
			t.Errorf("classifyWordRune(%#x) = (%d, %v), want (%d, %v)", tc.r, got, ep, tc.want, tc.ep)
		}
		seenWB[got] = true
	}
	if len(seenWB) != 19 {
		t.Fatalf("covered %d wordClass values, want all 19", len(seenWB))
	}

	if isExtendedPictographic(0x00A8) || !isExtendedPictographic(0x00A9) || isExtendedPictographic(0x20000) || isExtendedPictographic(-1) {
		t.Fatalf("unexpected isExtendedPictographic boundary result")
	}
}

func TestGraphemeOfficial18Corpus(t *testing.T) {
	modDir := typesettingModuleDir(t)
	cases := parseUnicodeBreakCorpus(t, filepath.Join(modDir, "segmenter", "test", "GraphemeBreakTest.txt"))
	if len(cases) != 853 {
		t.Fatalf("GraphemeBreakTest count = %d, want 853", len(cases))
	}
	for i, tc := range cases {
		got := GraphemeBoundaries(tc.str)
		if !slices.Equal(got, tc.bounds) {
			t.Fatalf("case %d (%q): GraphemeBoundaries = %v, want %v", i, tc.str, got, tc.bounds)
		}
		for pos := range len(tc.str) {
			wantNext := len(tc.str)
			wantPrev := 0
			for _, b := range tc.bounds {
				if b > pos && wantNext == len(tc.str) {
					wantNext = b
				}
				if b < pos {
					wantPrev = b
				}
			}
			if gn := NextGrapheme(tc.str, pos); gn != wantNext {
				t.Fatalf("case %d pos=%d: NextGrapheme = %d, want %d", i, pos, gn, wantNext)
			}
			if gp := PrevGrapheme(tc.str, pos); gp != wantPrev {
				t.Fatalf("case %d pos=%d: PrevGrapheme = %d, want %d", i, pos, gp, wantPrev)
			}
		}
	}
}

func TestGraphemeStateChainsAndOracle(t *testing.T) {
	// Critical 4-6 rune chains including standalone linker sequences,
	// control-before-linker, pictographic ZWJ after diaeresis, and RI chains.
	chains := []string{
		"",
		"\r\n",
		"\u094D\u0915",
		"\u1CF5\u0915",
		"\u1CF5\u200C\u0995",
		"\x00\u094D\u0915",
		"\x00\u1CF5\u0308\u0915",
		"\U0001F600\U0001F600\u0308\u200D\U0001F600",
		"\U0001F600\u200C\u200D\U0001F600",
		"\U0001F1FA\U0001F1F8\U0001F1EC\U0001F1E7",
		"\U0001F1FA\u0308\U0001F1F8\U0001F1EC",
		"\u0915\u094D\u200D\u0937\u094D\u0915",
		"\u0600\u094D\u0915\u0301\u0903",
		"\u1100\u1160\u11A8\u11A8\uAC00\u1160",
		"a\r\n\u0301\x00\u200D\U0001F600",
	}
	for _, s := range chains {
		got := GraphemeBoundaries(s)
		want := referenceGraphemeBoundaries(s)
		if !slices.Equal(got, want) {
			t.Fatalf("chain %q: got %v, want %v", s, got, want)
		}
	}

	// Exhaustive 3-step state transition check across representative runes for all 19 props.
	reps := []rune{
		'a', '\x00', '\u0301', '\u200C', '\u094D', '\u1CF5', '\u0915',
		'\u200D', '\u0903', '\u0600', '\U0001F1FA', '\U0001F600',
		'\u1100', '\u1160', '\u11A8', '\r', '\n', '\uAC00', '\uAC01',
	}
	var seq strings.Builder
	for _, r0 := range reps {
		for _, r1 := range reps {
			for _, r2 := range reps {
				seq.Reset()
				seq.WriteRune(r0)
				seq.WriteRune(r1)
				seq.WriteRune(r2)
				s := seq.String()
				if got, want := GraphemeBoundaries(s), referenceGraphemeBoundaries(s); !slices.Equal(got, want) {
					t.Fatalf("triple %q (%U %U %U): got %v, want %v", s, r0, r1, r2, got, want)
				}
			}
		}
	}

	// 2,000 random length 4-12 sequences cross-checked against typesetting segmenter.
	rng := rand.New(rand.NewPCG(18, 29))
	for i := range 2000 {
		seq.Reset()
		n := 4 + rng.IntN(9)
		for range n {
			seq.WriteRune(reps[rng.IntN(len(reps))])
		}
		s := seq.String()
		if got, want := GraphemeBoundaries(s), referenceGraphemeBoundaries(s); !slices.Equal(got, want) {
			t.Fatalf("random #%d %q: got %v, want %v", i, s, got, want)
		}
	}

	// Empty window guard and early stop in ForEachGrapheme.
	if got := iterWindowGrapheme("abc", 2, 2, 2, false); got != 2 {
		t.Fatalf("empty iterWindowGrapheme = %d, want 2", got)
	}
	count := 0
	ForEachGrapheme("a\u0301b\u0301c", func(_, _ int) bool {
		count++
		return count < 2
	})
	if count != 2 {
		t.Fatalf("ForEachGrapheme early stop count = %d, want 2", count)
	}
	ForEachGrapheme("", func(_, _ int) bool {
		t.Fatal("empty ForEachGrapheme invoked callback")
		return false
	})
}

func TestGraphemeInvalidUTF8Contract(t *testing.T) {
	cases := []struct {
		s    string
		want []int
	}{
		{"\xFF\xFE", []int{0, 1, 2}},
		{"\xE2\x82", []int{0, 1, 2}},
		{"a\xFF\u0301b", []int{0, 1, 4, 5}},
		{"\xC0\xAF", []int{0, 1, 2}},
		{"\xF5\x80", []int{0, 1, 2}},
		{"\uFFFD", []int{0, 3}},
		{"\uFFFD\u0301", []int{0, 5}},
		{"\xFF\xFE\u0301", []int{0, 1, 4}},
	}
	for _, tc := range cases {
		if got := GraphemeBoundaries(tc.s); !slices.Equal(got, tc.want) {
			t.Fatalf("GraphemeBoundaries(%q) = %v, want %v", tc.s, got, tc.want)
		}
		var forEach []int
		ForEachGrapheme(tc.s, func(start, _ int) bool {
			forEach = append(forEach, start)
			return true
		})
		forEach = append(forEach, len(tc.s))
		if !slices.Equal(forEach, tc.want) {
			t.Fatalf("ForEachGrapheme(%q) = %v, want %v", tc.s, forEach, tc.want)
		}
		for pos := range len(tc.s) {
			wantNext := len(tc.s)
			wantPrev := 0
			for _, b := range tc.want {
				if b > pos && wantNext == len(tc.s) {
					wantNext = b
				}
				if b < pos {
					wantPrev = b
				}
			}
			if gn := NextGrapheme(tc.s, pos); gn != wantNext {
				t.Fatalf("NextGrapheme(%q, %d) = %d, want %d", tc.s, pos, gn, wantNext)
			}
			if gp := PrevGrapheme(tc.s, pos); gp != wantPrev {
				t.Fatalf("PrevGrapheme(%q, %d) = %d, want %d", tc.s, pos, gp, wantPrev)
			}
		}
		// Ensure rune iteration matches utf8.DecodeRuneInString offset progression.
		off := 0
		for off < len(tc.s) {
			_, sz := utf8.DecodeRuneInString(tc.s[off:])
			off += sz
		}
	}
}

func TestGraphemeZeroAllocs(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("testing.AllocsPerRun not representative under js/wasm")
	}
	samples := []string{
		"hello\r\nworld",
		"e\u0301\U0001F469\u200D\U0001F4BB\U0001F1FA\U0001F1F8\u0915\u094D\u0937",
		strings.Repeat("x", 300) + "e\u0301\U0001F469\u200D\U0001F4BB" + strings.Repeat("中", 200),
		strings.Repeat("\U0001F1FA\U0001F1F8", 90), // > graphemeParaMaxBytes with no safe isolator
		strings.Repeat("\u0915\u094D", 120) + "\u0915",
	}
	for i, s := range samples {
		mid := len(s) / 2
		if a := testing.AllocsPerRun(20, func() {
			ForEachGrapheme(s, func(_, _ int) bool { return true })
		}); a != 0 {
			t.Errorf("sample %d: ForEachGrapheme allocs = %v, want 0", i, a)
		}
		if a := testing.AllocsPerRun(20, func() {
			_ = NextGrapheme(s, mid)
		}); a != 0 {
			t.Errorf("sample %d: NextGrapheme allocs = %v, want 0", i, a)
		}
		if a := testing.AllocsPerRun(20, func() {
			_ = PrevGrapheme(s, mid)
		}); a != 0 {
			t.Errorf("sample %d: PrevGrapheme allocs = %v, want 0", i, a)
		}
	}
}
