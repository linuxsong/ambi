package text

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func collectWordSegments(s string) (segs []string, words []string) {
	var st wordParserState
	scanSegmentsForward(s, 0, st, func(a, b int, w bool) bool {
		segs = append(segs, s[a:b])
		if w {
			words = append(words, s[a:b])
		}
		return false
	})
	return segs, words
}

func TestUAX29WordSegments(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantSegs  []string
		wantWords []string
	}{
		{
			name:      "empty",
			input:     "",
			wantSegs:  nil,
			wantWords: nil,
		},
		{
			name:      "english_contraction_and_dot",
			input:     "don't foo.bar, end.",
			wantSegs:  []string{"don't", " ", "foo.bar", ",", " ", "end", "."},
			wantWords: []string{"don't", "foo.bar", "end"},
		},
		{
			name:      "numbers_decimal_thousands",
			input:     "3.14 and 1,000 items",
			wantSegs:  []string{"3.14", " ", "and", " ", "1,000", " ", "items"},
			wantWords: []string{"3.14", "and", "1,000", "items"},
		},
		{
			name:      "underscores_extend_num_let",
			input:     "foo_bar_123 _priv_",
			wantSegs:  []string{"foo_bar_123", " ", "_priv_"},
			wantWords: []string{"foo_bar_123", "_priv_"},
		},
		{
			name:      "combining_marks_mn_and_indic_mc",
			input:     "café cafe\u0301 हिन्दी क्\u200dष",
			wantSegs:  []string{"café", " ", "cafe\u0301", " ", "हिन्दी", " ", "क्\u200dष"},
			wantWords: []string{"café", "cafe\u0301", "हिन्दी", "क्\u200dष"},
		},
		{
			name:      "zwj_emoji_and_skin_tone",
			input:     "hi 👩‍💻 👩🏽‍💻ok",
			wantSegs:  []string{"hi", " ", "👩‍💻", " ", "👩🏽‍💻", "ok"},
			wantWords: []string{"hi", "👩‍💻", "👩🏽‍💻", "ok"},
		},
		{
			name:      "regional_indicator_flags",
			input:     "🇯🇵🇨🇳🇦🇧🇨",
			wantSegs:  []string{"🇯🇵", "🇨🇳", "🇦🇧", "🇨"},
			wantWords: []string{"🇯🇵", "🇨🇳", "🇦🇧", "🇨"},
		},
		{
			name:      "cjk_han_hiragana_katakana",
			input:     "你好世界！東京タワーこれはテスト",
			wantSegs:  []string{"你", "好", "世", "界", "！", "東", "京", "タワー", "こ", "れ", "は", "テスト"},
			wantWords: []string{"你", "好", "世", "界", "東", "京", "タワー", "こ", "れ", "は", "テスト"},
		},
		{
			name:      "mixed_cjk_english_numbers",
			input:     "Hello世界123",
			wantSegs:  []string{"Hello", "世", "界", "123"},
			wantWords: []string{"Hello", "世", "界", "123"},
		},
		{
			name:      "hebrew_and_rtl_quotes",
			input:     `שלום עולם ג' ג'ו ו"ה`,
			wantSegs:  []string{"שלום", " ", "עולם", " ", "ג'", " ", "ג'ו", " ", `ו"ה`},
			wantWords: []string{"שלום", "עולם", "ג'", "ג'ו", `ו"ה`},
		},
		{
			name:      "crlf_and_newline_extend",
			input:     "a\r\n\u0301b\n  c",
			wantSegs:  []string{"a", "\r\n", "\u0301", "b", "\n", "  ", "c"},
			wantWords: []string{"a", "b", "c"},
		},
		{
			name:      "wsegspace_separated_by_extend",
			input:     "a \u0301 b",
			wantSegs:  []string{"a", " \u0301", " ", "b"},
			wantWords: []string{"a", "b"},
		},
		{
			name:      "isolated_quotes_not_merged",
			input:     "'hello' \"world\" a..b 3.",
			wantSegs:  []string{"'", "hello", "'", " ", "\"", "world", "\"", " ", "a", ".", ".", "b", " ", "3", "."},
			wantWords: []string{"hello", "world", "a", "b", "3"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotSegs, gotWords := collectWordSegments(tc.input)
			if !slices.Equal(gotSegs, tc.wantSegs) {
				t.Fatalf("segments = %q, want %q", gotSegs, tc.wantSegs)
			}
			if !slices.Equal(gotWords, tc.wantWords) {
				t.Fatalf("words = %q, want %q", gotWords, tc.wantWords)
			}
		})
	}
}

func TestWordNavigationAndAround(t *testing.T) {
	s := "don't 3.14 foo_bar हिन्दी 你好 👩‍💻 🇯🇵🇨🇳 שלום"
	// Check NextWordEnd stepping from 0 collects every word end in order.
	var gotForward []string
	pos := 0
	for pos < len(s) {
		next := NextWordEnd(s, pos)
		if next <= pos {
			t.Fatalf("NextWordEnd(%d) did not advance: %d", pos, next)
		}
		a := PrevWordStart(s, next)
		if _, b, w := WordAt(s, a); w && b == next {
			gotForward = append(gotForward, s[a:next])
		}
		pos = next
	}
	wantWords := []string{"don't", "3.14", "foo_bar", "हिन्दी", "你", "好", "👩‍💻", "🇯🇵", "🇨🇳", "שלום"}
	if !slices.Equal(gotForward, wantWords) {
		t.Fatalf("forward walk = %q, want %q", gotForward, wantWords)
	}

	// Check PrevWordStart stepping backwards from len(s) collects every word start in reverse.
	var gotBackward []string
	pos = len(s)
	for pos > 0 {
		prev := PrevWordStart(s, pos)
		if prev >= pos {
			t.Fatalf("PrevWordStart(%d) did not move back: %d", pos, prev)
		}
		a, b, w := WordAt(s, prev)
		if w {
			gotBackward = append(gotBackward, s[a:b])
		}
		pos = prev
	}
	slices.Reverse(gotBackward)
	if !slices.Equal(gotBackward, wantWords) {
		t.Fatalf("backward walk = %q, want %q", gotBackward, wantWords)
	}

	// Double-click inside mid-letter/mid-num/underscore/combining-mark selects whole word.
	for _, probe := range []struct {
		needle string
		offset int
		want   string
	}{
		{"don't", 3, "don't"}, // on '\''
		{"3.14", 1, "3.14"},   // on '.'
		{"foo_bar", 3, "foo_bar"},
		{"हिन्दी", len("हि"), "हिन्दी"}, // on Mc vowel sign
		{"👩‍💻", len("👩"), "👩‍💻"},
		{"🇯🇵🇨🇳", len("🇯🇵"), "🇨🇳"},
	} {
		idx := strings.Index(s, probe.needle) + probe.offset
		a, b, ok := WordAround(s, idx)
		if !ok || s[a:b] != probe.want {
			t.Errorf("WordAround(%q at +%d) = (%d,%d,%v) %q, want %q", probe.needle, probe.offset, a, b, ok, s[a:b], probe.want)
		}
	}

	// WordAround on spaces/punctuation returns (i, i, false), while at end of word before space returns word.
	if a, b, ok := WordAround("alpha  beta", 6); ok || a != 6 || b != 6 {
		t.Fatalf("WordAround in middle of spaces = (%d,%d,%v), want (6,6,false)", a, b, ok)
	}
	if a, b, ok := WordAround("alpha beta", 5); !ok || sSlice("alpha beta", a, b) != "alpha" {
		t.Fatalf("WordAround at word end = (%d,%d,%v)", a, b, ok)
	}
}

func sSlice(s string, a, b int) string { return s[a:b] }

func TestWordGraphemeUnits(t *testing.T) {
	for _, unit := range []string{"กำ", "ก่ำ", "ກຳ", "ກ່ຳ", "ក្ក", "က္က"} {
		t.Run(unit, func(t *testing.T) {
			s := "中" + unit + "文"
			a, b := len("中"), len("中")+len(unit)
			bounds := GraphemeBoundaries(s)
			if !slices.Equal(bounds, []int{0, a, b, len(s)}) {
				t.Fatalf("graphemes = %v", bounds)
			}
			if got := AppendWordStarts(s, 0, bounds, nil); !slices.Equal(got, []int{0, 1, 2}) {
				t.Fatalf("accessible word starts = %v", got)
			}
			for i := a; i < b; i++ {
				if lo, hi, word := WordAt(s, i); !word || lo != a || hi != b {
					t.Fatalf("WordAt(%d) = (%d, %d, %v), want [%d, %d)", i, lo, hi, word, a, b)
				}
				if lo, hi, word := WordAround(s, i); !word || lo != a || hi != b {
					t.Fatalf("WordAround(%d) = (%d, %d, %v)", i, lo, hi, word)
				}
			}
			if got := s[:PrevWordStart(s, b)] + s[b:]; got != "中文" {
				t.Errorf("backward deletion left %q", got)
			}
			if got := s[:a] + s[NextWordEnd(s, a):]; got != "中文" {
				t.Errorf("forward deletion left %q", got)
			}
		})
	}
}

func TestWordBoundariesRespectGraphemes(t *testing.T) {
	for _, s := range []string{
		"กำກຳ ก่ำ ກ່ຳ", "a\u0600:1 က္က ក្ក 👩🏽‍💻 🇯🇵🇨🇳", strings.Repeat("กำກຳ", 100),
		"ก" + strings.Repeat("ำ", wordWindowBytes) + "文",
		strings.Repeat("က္", wordWindowBytes) + "က文",
	} {
		bounds := GraphemeBoundaries(s)
		var starts []int
		for i := 0; i < len(s); {
			a, b, word := WordAt(s, i)
			idx, ok := slices.BinarySearch(bounds, a)
			if !ok || a != i || b <= i || !slices.Contains(bounds, b) {
				t.Fatalf("WordAt(%d) = [%d, %d) splits a grapheme", i, a, b)
			}
			if word {
				starts = append(starts, idx)
				if lo, hi := PrevWordStart(s, b), NextWordEnd(s, a); lo != a || hi != b {
					t.Fatalf("navigation [%d, %d), want [%d, %d)", lo, hi, a, b)
				}
			}
			i = b
		}
		if got := AppendWordStarts(s, 0, bounds, nil); !slices.Equal(got, starts) {
			t.Fatalf("accessible starts = %v, editor = %v", got, starts)
		}
	}
}

func TestWordWindowCapAndSlowPathEquivalence(t *testing.T) {
	// Exercise <= wordWindowBytes, wordWindowBytes, wordWindowBytes+1,
	// space-safe window cut, newline-terminated runs, and unbreakable long runs.
	cases := []struct {
		name string
		text string
	}{
		{
			name: "exact_cap_and_plus_one",
			text: strings.Repeat("a", wordWindowBytes) + " " + strings.Repeat("b", wordWindowBytes+1),
		},
		{
			name: "long_line_with_spaces_and_multi_script",
			text: strings.Repeat("don't 3.14 हिन्दी 你好 👩‍💻 🇯🇵🇨🇳 ", 80) + "tail_word",
		},
		{
			name: "long_unspaced_run_fallback_to_para_start",
			text: "prefix\n" + strings.Repeat("x", wordWindowBytes+150) + "\n" + strings.Repeat("   ", 500) + "end",
		},
		{
			name: "many_newlines_before_spaces",
			text: "head" + strings.Repeat("\n", 20) + strings.Repeat(" ", wordWindowBytes+50),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.text
			// Reference full-string segmentation from offset 0.
			var refSegs []struct {
				a, b int
				w    bool
			}
			scanSegmentsForward(s, 0, wordParserState{}, func(a, b int, w bool) bool {
				refSegs = append(refSegs, struct {
					a, b int
					w    bool
				}{a, b, w})
				return false
			})

			// Sample offsets including near 0, wordWindowBytes, wordWindowBytes+1, and tail.
			offsets := []int{0, 1, wordWindowBytes - 1, wordWindowBytes, wordWindowBytes + 1, len(s) / 2, len(s) - 1, len(s)}
			for off := 0; off <= len(s); off += max(1, len(s)/47) {
				offsets = append(offsets, off)
			}
			for _, raw := range offsets {
				i := min(max(0, raw), len(s))
				for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
					i--
				}

				// Compare WordAt
				gotA, gotB, gotW := WordAt(s, i)
				var wantA, wantB int
				var wantW bool
				if i >= len(s) {
					wantA, wantB, wantW = len(s), len(s), false
				} else {
					for _, seg := range refSegs {
						if seg.a <= i && i < seg.b {
							wantA, wantB, wantW = seg.a, seg.b, seg.w
							break
						}
					}
				}
				if gotA != wantA || gotB != wantB || gotW != wantW {
					t.Fatalf("offset %d: WordAt=(%d,%d,%v), full scan=(%d,%d,%v)", i, gotA, gotB, gotW, wantA, wantB, wantW)
				}

				// Compare NextWordEnd
				wantNext := len(s)
				for _, seg := range refSegs {
					if seg.b > i && seg.w {
						wantNext = seg.b
						break
					}
				}
				if gotNext := NextWordEnd(s, i); gotNext != wantNext {
					t.Fatalf("offset %d: NextWordEnd=%d, want %d", i, gotNext, wantNext)
				}

				// Compare PrevWordStart
				wantPrev := 0
				for _, seg := range refSegs {
					if seg.a < i && seg.w {
						wantPrev = seg.a
					}
				}
				if gotPrev := PrevWordStart(s, i); gotPrev != wantPrev {
					t.Fatalf("offset %d: PrevWordStart=%d, want %d", i, gotPrev, wantPrev)
				}
			}
		})
	}
}

func TestWordPrefixStateSoftWrapEquivalence(t *testing.T) {
	doc := "don't foo.bar\r\n" + strings.Repeat("longword", 8) + " 🇯🇵🇨🇳क्‍ष👩‍💻 हिन्दी 你好世界"
	fullBounds := GraphemeBoundaries(doc)
	fullStarts := AppendWordStarts(doc, 0, fullBounds, nil)
	fullOffsetSet := make(map[int]bool, len(fullStarts))
	for _, idx := range fullStarts {
		fullOffsetSet[fullBounds[idx]] = true
	}

	// Cut doc at every grapheme boundary (simulating arbitrary soft wraps) and
	// verify AppendWordStarts with WordPrefixState matches full-document starts.
	for cutIdx := 1; cutIdx < len(fullBounds)-1; cutIdx++ {
		cut := fullBounds[cutIdx]
		left, right := doc[:cut], doc[cut:]
		leftBounds := GraphemeBoundaries(left)
		rightBounds := GraphemeBoundaries(right)

		var got []int
		for _, idx := range AppendWordStarts(left, 0, leftBounds, nil) {
			got = append(got, leftBounds[idx])
		}
		prefix := WordPrefixState(doc, cut)
		for _, idx := range AppendWordStarts(right, prefix, rightBounds, nil) {
			got = append(got, cut+rightBounds[idx])
		}

		var want []int
		for _, idx := range fullStarts {
			want = append(want, fullBounds[idx])
		}
		if !slices.Equal(got, want) {
			t.Fatalf("cut at byte %d (%q | %q): got word offsets %v, want %v", cut, left, right, got, want)
		}
	}
}

func TestUAX29ZeroWidthSpaceAndCfFormatExclusions(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantSegs  []string
		wantWords []string
	}{
		{
			name:      "zwsp_breaks_word",
			input:     "foo\u200bbar",
			wantSegs:  []string{"foo", "\u200b", "bar"},
			wantWords: []string{"foo", "bar"},
		},
		{
			name:      "zwsp_breaks_numbers_and_cjk",
			input:     "12\u200b34 你\u200b好",
			wantSegs:  []string{"12", "\u200b", "34", " ", "你", "\u200b", "好"},
			wantWords: []string{"12", "34", "你", "好"},
		},
		{
			name:      "real_wb_format_does_not_break_words",
			input:     "foo\u00adbar baz\u2060qux مرحبا\u061cبكم",
			wantSegs:  []string{"foo\u00adbar", " ", "baz\u2060qux", " ", "مرحبا\u061cبكم"},
			wantWords: []string{"foo\u00adbar", "baz\u2060qux", "مرحبا\u061cبكم"},
		},
		{
			name:      "pcm_aletter_and_numeric_uax29_table3",
			input:     "\u0600123 \u0601\u0661\u0662 \u06dd12 \U000110bd45 \u070fab \u070f:a \u0600:1 \u0600,1",
			wantSegs:  []string{"\u0600123", " ", "\u0601\u0661\u0662", " ", "\u06dd12", " ", "\U000110bd45", " ", "\u070fab", " ", "\u070f:a", " ", "\u0600", ":", "1", " ", "\u0600,1"},
			wantWords: []string{"\u0600123", "\u0601\u0661\u0662", "\u06dd12", "\U000110bd45", "\u070fab", "\u070f:a", "\u0600", "1", "\u0600,1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotSegs, gotWords := collectWordSegments(tc.input)
			if !slices.Equal(gotSegs, tc.wantSegs) {
				t.Fatalf("segments = %q, want %q", gotSegs, tc.wantSegs)
			}
			if !slices.Equal(gotWords, tc.wantWords) {
				t.Fatalf("words = %q, want %q", gotWords, tc.wantWords)
			}
		})
	}

	// Verify every Prepended_Concatenation_Mark code point matches UAX #29 Table 3.
	pcmCount := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !unicode.Is(unicode.Prepended_Concatenation_Mark, r) {
			continue
		}
		pcmCount++
		cls, _ := classifyWordRune(r)
		if r == 0x070F {
			if cls != wbALetter {
				t.Fatalf("classifyWordRune(U+%04X) = %v, want wbALetter", r, cls)
			}
		} else if cls != wbNumeric {
			t.Fatalf("classifyWordRune(U+%04X) = %v, want wbNumeric", r, cls)
		}
	}
	if pcmCount != 13 {
		t.Fatalf("Prepended_Concatenation_Mark count = %d, want 13", pcmCount)
	}
	if cls, _ := classifyWordRune(0x200B); cls != wbOther {
		t.Fatalf("classifyWordRune(U+200B) = %v, want wbOther", cls)
	}
}

func TestWordWindowNonASCIIAndLinearComplexity(t *testing.T) {
	// 1. Verify wordWindowStart cuts within a bounded window on non-ASCII texts
	//    (unspaced CJK, spaced CJK, Arabic, Devanagari, Cyrillic) instead of
	//    falling back to offset 0.
	nonASCII := []struct {
		name string
		text string
	}{
		{"cjk_unspaced", strings.Repeat("今天天气真不错我们一起去散步吧", 400)},
		{"cjk_spaced", strings.Repeat("你好 世界 早上好 ", 600)},
		{"arabic_spaced", strings.Repeat("مرحبا بكم في اختبار تقسيم الكلمات ", 400)},
		{"indic_spaced", strings.Repeat("नमस्ते दुनिया हिन्दी परीक्षण ", 400)},
		{"cyrillic_spaced", strings.Repeat("привет мир проверка границ слов ", 400)},
	}
	for _, tc := range nonASCII {
		t.Run(tc.name, func(t *testing.T) {
			target := len(tc.text) - 10
			for target > 0 && !utf8.RuneStart(tc.text[target]) {
				target--
			}
			winStart, st := wordWindowStart(tc.text, target, 0)
			if winStart == 0 {
				t.Fatalf("wordWindowStart(%s, %d) fell back to 0", tc.name, target)
			}
			if gap := target - winStart; gap > wordWindowBytes+128 {
				t.Fatalf("wordWindowStart(%s, %d) window gap = %d, want <= %d", tc.name, target, gap, wordWindowBytes+128)
			}
			// State from window must match WordPrefixState from 0 and segment boundaries.
			cur := NewWordCursor(tc.text)
			if got, want := WordPrefixState(tc.text, target), cur.StateAt(target); got != want {
				t.Fatalf("WordPrefixState=%#x != WordCursor.StateAt=%#x at %d", got, want, target)
			}
			_ = st
		})
	}

	// 2. Verify PrevWordStart and WordAt on long non-word streams (both with
	//    and without newlines, ASCII and multi-byte UTF-8) run in deterministic
	//    O(N) / O(1) scanned bytes.
	for _, tc := range []struct {
		name string
		s    string
		want int
	}{
		{"dash_nl_with_word", "word " + strings.Repeat("-\n", 10000), 0},
		{"dash_nl_pure", strings.Repeat("-\n", 10000), 0},
		{"dash_no_nl_pure", strings.Repeat("-", 20000), 0},
		{"dash_no_nl_with_word", "word " + strings.Repeat("-", 20000), 0},
		{"ideographic_period_no_nl", strings.Repeat("。", 20000), 0},
		{"ideographic_period_no_nl_with_word", "word" + strings.Repeat("。", 20000), 0},
	} {
		t.Run("linear_"+tc.name, func(t *testing.T) {
			got, backscan, forward := prevWordStartMeasured(tc.s, len(tc.s))
			if got != tc.want {
				t.Fatalf("prevWordStartMeasured = %d, want %d", got, tc.want)
			}
			if pub := PrevWordStart(tc.s, len(tc.s)); pub != tc.want {
				t.Fatalf("PrevWordStart = %d, want %d", pub, tc.want)
			}
			if work := backscan + forward; work > 2*len(tc.s) {
				t.Fatalf("PrevWordStart(%s) scanned %d bytes (back=%d fwd=%d), want <= %d (O(N))",
					tc.name, work, backscan, forward, 2*len(tc.s))
			}
			probe := len(tc.s) - 1
			for probe > 0 && !utf8.RuneStart(tc.s[probe]) {
				probe--
			}
			winStart, _, winBackscan := wordWindowStartMeasured(tc.s, probe, 0)
			if gap := probe - winStart; gap > wordWindowBytes+8 {
				t.Fatalf("wordWindowStart(%s, %d) = %d (gap %d > %d)", tc.name, probe, winStart, gap, wordWindowBytes+8)
			}
			if winBackscan > 16 {
				t.Fatalf("wordWindowStart(%s, %d) backscan = %d, want <= 16", tc.name, probe, winBackscan)
			}
			a, b, w, atBackscan, atForward := wordAtMeasured(tc.s, probe)
			if w || a != probe || b != len(tc.s) {
				t.Fatalf("wordAtMeasured(%s, %d) = (%d,%d,%v), want (%d,%d,false)", tc.name, probe, a, b, w, probe, len(tc.s))
			}
			if pa, pb, pw := WordAt(tc.s, probe); pa != a || pb != b || pw != w {
				t.Fatalf("WordAt(%s, %d) = (%d,%d,%v), want (%d,%d,%v)", tc.name, probe, pa, pb, pw, a, b, w)
			}
			if atWork := atBackscan + atForward; atWork > wordWindowBytes+64 {
				t.Fatalf("WordAt(%s, %d) scanned %d bytes (back=%d fwd=%d), want <= %d (O(1))",
					tc.name, probe, atWork, atBackscan, atForward, wordWindowBytes+64)
			}
		})
	}

	// Verify linear scaling between 20K and 100K without newlines (scanned-byte ratio ~5x, not ~25x).
	smallNoNL := strings.Repeat("-", 20000)
	largeNoNL := strings.Repeat("-", 100000)
	smallGot, smallBack, smallFwd := prevWordStartMeasured(smallNoNL, len(smallNoNL))
	if smallGot != 0 {
		t.Fatalf("prevWordStartMeasured(smallNoNL) = %d, want 0", smallGot)
	}
	largeGot, largeBack, largeFwd := prevWordStartMeasured(largeNoNL, len(largeNoNL))
	if largeGot != 0 {
		t.Fatalf("prevWordStartMeasured(largeNoNL) = %d, want 0", largeGot)
	}
	smallWork := smallBack + smallFwd
	largeWork := largeBack + largeFwd
	if smallWork <= 0 || smallWork > 2*len(smallNoNL) || largeWork > 2*len(largeNoNL) || largeWork > 6*smallWork {
		t.Fatalf("PrevWordStart scaling small=%d (back=%d fwd=%d) large=%d (back=%d fwd=%d) (suspected quadratic regression)",
			smallWork, smallBack, smallFwd, largeWork, largeBack, largeFwd)
	}

	// 3. Verify WordCursor matches WordPrefixState bit-for-bit across every rune
	//    boundary on a multi-script string exceeding wordWindowBytes.
	torture := "don't\r\n" +
		strings.Repeat("a", wordWindowBytes+20) + " \u0301 " +
		strings.Repeat("你好\u200b世界", 200) + "\r" +
		strings.Repeat("مرحبا بكم ", 150) +
		"1,000.50 'q' \"hi\" 🇯🇵🇨🇳 👩‍💻 हिन्दी"
	cur := NewWordCursor(torture)
	for pos := 0; pos <= len(torture); {
		want := WordPrefixState(torture, pos)
		got := cur.StateAt(pos)
		if got != want {
			t.Fatalf("byte %d: WordCursor.StateAt=%#x, WordPrefixState=%#x", pos, got, want)
		}
		if pos == len(torture) {
			break
		}
		_, sz := utf8.DecodeRuneInString(torture[pos:])
		pos += sz
	}
}

func TestWordCursorAndBoundaryBranches(t *testing.T) {
	emptyCur := NewWordCursor("")
	for _, pos := range []int{-5, 0, 10} {
		if got, want := emptyCur.StateAt(pos), WordPrefixState("", pos); got != want {
			t.Fatalf("empty StateAt(%d) = %#x, want %#x", pos, got, want)
		}
	}

	sample := "don't\r\n" + strings.Repeat("a", wordWindowBytes+128) + "\nbeta \xff\xfe gamma 你好"
	cur := NewWordCursor(sample)
	// Clamp negative and out-of-range offsets, and exercise out-of-order rewind (start < cur.pos).
	offsets := []int{-3, len(sample) + 50, len(sample), len(sample) - 8, wordWindowBytes + 10, 6, 5, 1, 0, len(sample) - 1, 3}
	for _, off := range offsets {
		if got, want := cur.StateAt(off), WordPrefixState(sample, off); got != want {
			t.Fatalf("rewind StateAt(%d) = %#x, want %#x", off, got, want)
		}
	}

	// Invalid UTF-8 bytes and paragraph/window boundaries inside wordWindowStart and PrevWordStart.
	bad := "prefix\n" + strings.Repeat("\xff", 64) + "   " + strings.Repeat("x", wordWindowBytes+64) + "\n\xff word1   word2   "
	badCur := NewWordCursor(bad)
	for pos := 0; pos <= len(bad); pos += 17 {
		if got, want := WordPrefixState(bad, pos), badCur.StateAt(pos); got != want {
			t.Fatalf("bad utf8 pos=%d: WordPrefixState=%#x, WordCursor=%#x", pos, got, want)
		}
	}

	// Verify PrevWordStart stops promptly at real words and hits 0 past leading non-words.
	wordsStr := "  \xff  alpha   \xff   beta   gamma"
	var starts []int
	for pos := len(wordsStr); pos > 0; {
		prev := PrevWordStart(wordsStr, pos)
		if prev >= pos {
			t.Fatalf("PrevWordStart(%d) did not make progress: %d", pos, prev)
		}
		if _, _, isWord := WordAt(wordsStr, prev); isWord {
			starts = append(starts, prev)
		}
		pos = prev
	}
	wantStarts := []int{
		strings.Index(wordsStr, "gamma"),
		strings.Index(wordsStr, "beta"),
		strings.Index(wordsStr, "alpha"),
	}
	if !slices.Equal(starts, wantStarts) {
		t.Fatalf("PrevWordStart(%q) = %v, want %v", wordsStr, starts, wantStarts)
	}

	// Verify WordCursor.StateAt newline fast paths, CRLF split, and >wordWindowBytes jump boundaries.
	jumpDoc := "a\r\nb\rc\n" + strings.Repeat("x", wordWindowBytes+10) + "\n" +
		strings.Repeat("y", wordWindowBytes+20) + " " + strings.Repeat("z", wordWindowBytes+5)
	jumpCur := NewWordCursor(jumpDoc)
	checkCursor := func(pos int) {
		t.Helper()
		if got, want := jumpCur.StateAt(pos), WordPrefixState(jumpDoc, pos); got != want {
			t.Fatalf("jumpDoc StateAt(%d) = %#x, want %#x", pos, got, want)
		}
	}
	// Exercise '\r' followed by '\n' (offset 2, must preserve wbCR), right after '\n' (3),
	// standalone '\r' (5), long unbroken run > wordWindowBytes, and cap / cap+1 forward jumps.
	for _, off := range []int{0, 1, 2, 3, 4, 5, 7 + wordWindowBytes, 7 + wordWindowBytes + 1,
		7 + wordWindowBytes + 11, 7 + wordWindowBytes + 11 + wordWindowBytes + 10, len(jumpDoc) - 3, len(jumpDoc)} {
		checkCursor(off)
	}
	// Forward jump across > wordWindowBytes from 0 directly to near end, and backwards onto '\n' start.
	jumpCur2 := NewWordCursor(jumpDoc)
	if got, want := jumpCur2.StateAt(len(jumpDoc)-3), WordPrefixState(jumpDoc, len(jumpDoc)-3); got != want {
		t.Fatalf("direct long jump StateAt = %#x, want %#x", got, want)
	}
	if got := jumpCur2.StateAt(3); got != 0 {
		t.Fatalf("rewind to LF start StateAt(3) = %#x, want 0", got)
	}
	if got, want := jumpCur2.StateAt(4), WordPrefixState(jumpDoc, 4); got != want {
		t.Fatalf("after rewind StateAt(4) = %#x, want %#x", got, want)
	}
	// Leading invalid UTF-8 continuation bytes hitting pos == 0 in wordWindowStart.
	invalidHead := "\x80\x80" + strings.Repeat("a", wordWindowBytes)
	if ws, _ := wordWindowStart(invalidHead, wordWindowBytes+1, 0); ws != 0 {
		t.Fatalf("wordWindowStart(invalidHead) = %d, want 0", ws)
	}
	// Paragraph newline farther back than wordWindowBytes triggers rPrev == '\n' fast return in backward scan.
	farNL := "prevword\n" + strings.Repeat("a", wordWindowBytes+40)
	if ws, _ := wordWindowStart(farNL, len(farNL), 0); ws != len("prevword\n") {
		t.Fatalf("wordWindowStart(farNL) = %d, want %d", ws, len("prevword\n"))
	}
}

func buildLinearWordPrefixStates(s string) []WordState {
	states := make([]WordState, len(s)+1)
	var st wordParserState
	for pos := 0; pos < len(s); {
		r, sz := utf8.DecodeRuneInString(s[pos:])
		if r == '\n' || (r == '\r' && (pos+sz == len(s) || s[pos+sz] != '\n')) {
			st = wordParserState{}
		} else {
			cls, extPic := classifyWordRune(r)
			st.step(s, pos, pos+sz, cls, extPic)
		}
		packed := st.pack()
		for k := pos + 1; k <= pos+sz; k++ {
			states[k] = packed
		}
		pos += sz
	}
	return states
}

func TestWordCursorLargeStrideLinearComplexityAndEquivalence(t *testing.T) {
	// 1. Deterministic O(N) total work bound (backscan + forward bytes <= 2*len(s))
	//    on 64 KiB+ and 256 KiB unbroken runs queried with monotonic strides > wordWindowBytes.
	//    Covers ASCII, multibyte letters, Regional Indicators, ZWJ emoji chains,
	//    MidLetter/MidNumLet runs (a'b.a'b...), and Extend/Format combining mark runs.
	const unbreakableBytes = 64 << 10
	unbrokenCases := []struct {
		name   string
		text   string
		stride int
	}{
		{"ascii_64k_cap_plus_1", strings.Repeat("a", unbreakableBytes), wordWindowBytes + 1},
		{"ascii_64k_stride_1500", strings.Repeat("a", unbreakableBytes), 1500},
		{"ascii_256k_cap_plus_1", strings.Repeat("a", 256<<10), wordWindowBytes + 1},
		{"cyrillic_64k_cap_plus_1", strings.Repeat("я", unbreakableBytes/2), wordWindowBytes + 2},
		{"regional_indicator_64k", strings.Repeat("🇦", unbreakableBytes/4), wordWindowBytes + 4},
		{"zwj_emoji_chain_70k", strings.Repeat("👩\u200d", 10000) + "💻", ((wordWindowBytes / 7) + 1) * 7},
		{"midletter_midnumlet_64k", strings.Repeat("a'b.", unbreakableBytes/4) + "a", wordWindowBytes + 1},
		{"extend_format_65k", "a" + strings.Repeat("\u0301\u2060", 13000) + "b", ((wordWindowBytes / 5) + 1) * 5},
	}

	for _, tc := range unbrokenCases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.text
			cur := NewWordCursor(s)
			var ref wordParserState
			refPos := 0
			totalBackscan := 0
			totalForward := 0
			prevPos := 0
			for target := tc.stride; target <= len(s); target += tc.stride {
				got, backscan, forward := cur.stateAtMeasured(target)
				if maxStepBackscan := target - wordWindowBytes - prevPos; backscan > maxStepBackscan+4 {
					t.Fatalf("target=%d minPos=%d: backscan=%d > bounded %d", target, prevPos, backscan, maxStepBackscan+4)
				}
				totalBackscan += backscan
				totalForward += forward
				for refPos < target {
					r, sz := utf8.DecodeRuneInString(s[refPos:])
					cls, extPic := classifyWordRune(r)
					ref.step(s, refPos, refPos+sz, cls, extPic)
					refPos += sz
				}
				if want := ref.pack(); got != want {
					t.Fatalf("target=%d: WordCursor.StateAt=%#x, full-pass=%#x", target, got, want)
				}
				prevPos = cur.pos
			}
			// Bounded by minPos: total backscan <= len(s), total forward <= len(s),
			// and total work <= 2*len(s) deterministically (no wall-clock threshold).
			if totalBackscan > len(s) || totalForward > len(s) || totalBackscan+totalForward > 2*len(s) {
				t.Fatalf("non-linear cursor work on len=%d: backscan=%d forward=%d (want <= len each, sum <= 2*len)",
					len(s), totalBackscan, totalForward)
			}

			// Cross-check public WordCursor.StateAt against WordPrefixState at bounded
			// start and end checkpoints without redundant multi-pass scans.
			startProbe := tc.stride
			for startProbe > 0 && startProbe < len(s) && !utf8.RuneStart(s[startProbe]) {
				startProbe--
			}
			probeCur := NewWordCursor(s)
			if got, want := probeCur.StateAt(startProbe), WordPrefixState(s, startProbe); got != want {
				t.Fatalf("startProbe=%d: WordCursor.StateAt=%#x, WordPrefixState=%#x", startProbe, got, want)
			}
			// End of string must also match WordPrefixState on 64 KiB inputs.
			if len(s) <= 80<<10 {
				if got, want := cur.StateAt(len(s)), WordPrefixState(s, len(s)); got != want {
					t.Fatalf("end=%d: WordCursor.StateAt=%#x, WordPrefixState=%#x", len(s), got, want)
				}
			}
		})
	}

	// 2. Verify equivalence across every rune boundary and diverse large strides
	//    (wordWindowBytes, wordWindowBytes+1, wordWindowBytes+13) plus O(N) total
	//    work on a multi-script document mixing unbroken runs, CRLF, standalone CR,
	//    RI pairs, ZWJ emoji, MidLetter/MidNumLet, Extend/Format marks, and invalid UTF-8.
	mixed := "don't\r\n" +
		strings.Repeat("a", wordWindowBytes+300) + "\r" +
		strings.Repeat("🇦", 300) + " " +
		strings.Repeat("👩\u200d", 200) + "💻 " +
		strings.Repeat("a'b.", 320) + "a " +
		"e" + strings.Repeat("\u0301\u2060", 260) + "x " +
		strings.Repeat("b", wordWindowBytes+250) + " \xff\xfe " +
		strings.Repeat("你好世界", 300) + "\n" +
		strings.Repeat("x", wordWindowBytes+200)
	refStates := buildLinearWordPrefixStates(mixed)

	// 2a. Every rune boundary monotonically (no mid-rune rewinds).
	{
		cur := NewWordCursor(mixed)
		totalBackscan := 0
		totalForward := 0
		for pos := 0; pos <= len(mixed); {
			got, backscan, forward := cur.stateAtMeasured(pos)
			totalBackscan += backscan
			totalForward += forward
			if want := refStates[pos]; got != want {
				t.Fatalf("rune-step pos=%d: WordCursor.StateAt=%#x, ref=%#x", pos, got, want)
			}
			if pos == len(mixed) {
				break
			}
			_, sz := utf8.DecodeRuneInString(mixed[pos:])
			pos += sz
		}
		if totalBackscan+totalForward > 2*len(mixed) {
			t.Fatalf("rune-step total work backscan=%d + forward=%d > 2*len=%d",
				totalBackscan, totalForward, 2*len(mixed))
		}
	}

	// 2b. Large strides (including arbitrary mid-rune landing offsets).
	for _, stride := range []int{wordWindowBytes, wordWindowBytes + 1, wordWindowBytes + 13} {
		cur := NewWordCursor(mixed)
		totalBackscan := 0
		totalForward := 0
		for pos := 0; pos <= len(mixed); pos += stride {
			got, backscan, forward := cur.stateAtMeasured(pos)
			totalBackscan += backscan
			totalForward += forward
			if want := refStates[pos]; got != want {
				t.Fatalf("stride=%d pos=%d: WordCursor.StateAt=%#x, ref=%#x", stride, pos, got, want)
			}
		}
		gotEnd, endBack, endFwd := cur.stateAtMeasured(len(mixed))
		totalBackscan += endBack
		totalForward += endFwd
		if want := refStates[len(mixed)]; gotEnd != want {
			t.Fatalf("stride=%d end: WordCursor.StateAt=%#x, ref=%#x", stride, gotEnd, want)
		}
		if totalBackscan+totalForward > 2*len(mixed) {
			t.Fatalf("stride=%d total work backscan=%d + forward=%d > 2*len=%d",
				stride, totalBackscan, totalForward, 2*len(mixed))
		}
	}

	// 2c. Cross-check refStates directly against WordPrefixState at sampled boundary
	//     offsets (including CRLF split, standalone CR, mid-rune bytes, and transitions).
	probes := []int{0, 1, 5, 6, 7, wordWindowBytes, wordWindowBytes + 1, len(mixed) - 1, len(mixed)}
	for _, needle := range []string{"🇦", "👩\u200d", "a'b.", "\u0301\u2060", "你好", "\xff"} {
		if idx := strings.Index(mixed, needle); idx >= 0 {
			probes = append(probes, idx, idx+1)
		}
	}
	for off := 0; off <= len(mixed); off += max(1, len(mixed)/19) {
		probes = append(probes, off)
	}
	for _, probe := range probes {
		if probe > len(mixed) {
			continue
		}
		if got, want := WordPrefixState(mixed, probe), refStates[probe]; got != want {
			t.Fatalf("WordPrefixState(mixed, %d) = %#x, want ref %#x", probe, got, want)
		}
	}

	// 3. Direct minPos boundary checks: negative clamp, minPos >= target, UTF-8
	//    continuation bytes hitting minPos, and finding a safe cut > minPos.
	if pos, _, scanned := wordWindowStartMeasured("abcdef", 4, -5); pos != 0 || scanned != 0 {
		t.Fatalf("negative minPos = (%d, %d), want (0, 0)", pos, scanned)
	}
	if pos, _, scanned := wordWindowStartMeasured("abcdef", 4, 4); pos != 4 || scanned != 0 {
		t.Fatalf("minPos == target = (%d, %d), want (4, 0)", pos, scanned)
	}
	if pos, _, scanned := wordWindowStartMeasured("abcdef", 4, 10); pos != 10 || scanned != 0 {
		t.Fatalf("minPos > target = (%d, %d), want (10, 0)", pos, scanned)
	}
	contAfterMin := strings.Repeat("a", 16) + "\x80\x80" + strings.Repeat("b", wordWindowBytes)
	if pos, _, _ := wordWindowStartMeasured(contAfterMin, len(contAfterMin)-1, 16); pos != 16 {
		t.Fatalf("continuation bytes hitting minPos = %d, want 16", pos)
	}
	// Large jump over a safe cut > minPos still jumps directly to the safe cut.
	withCut := strings.Repeat("a", 2000) + " " + strings.Repeat("b", 2000)
	if pos, _, scanned := wordWindowStartMeasured(withCut, 3500, 1025); pos != 2001 || scanned > 600 {
		t.Fatalf("large jump with safe cut > minPos: pos=%d scanned=%d, want pos=2001 scanned<=600", pos, scanned)
	}
}

func TestWordOfficial18CorpusAndNewCodepoints(t *testing.T) {
	// Unicode 18.0.0 Arabic ALetter pair (U+10ED9 U+10EDA) stays one word [0, 8).
	const u18Pair = "\U00010ED9\U00010EDA"
	if a, b, w := WordAt(u18Pair, 0); !w || a != 0 || b != len(u18Pair) {
		t.Fatalf("WordAt(U+10ED9 U+10EDA) = (%d, %d, %v), want (0, 8, true)", a, b, w)
	}

	modDir := typesettingModuleDir(t)
	cases := parseUnicodeBreakCorpus(t, filepath.Join(modDir, "segmenter", "test", "WordBreakTest.txt"))
	if len(cases) != 1944 {
		t.Fatalf("WordBreakTest count = %d, want 1944", len(cases))
	}
	for i, tc := range cases {
		var got []int
		var st wordParserState
		scanSegmentsForward(tc.str, 0, st, func(a, _ int, _ bool) bool {
			got = append(got, a)
			return false
		})
		got = append(got, len(tc.str))
		if !slices.Equal(got, tc.bounds) {
			t.Fatalf("case %d (%q): word segments = %v, want %v", i, tc.str, got, tc.bounds)
		}
	}
}

func TestWordWindowGraphemeCutAndScanChains(t *testing.T) {
	if simpleWordCut("\r\n", 1) {
		t.Fatal("simpleWordCut accepted CRLF boundary")
	}

	// End-to-end window scans with Thai/Lao Sara Am (WB=Other/wbCJKWord, GB=SpacingMark)
	// legitimately penetrate isWordWindowSafeCut and trigger wordWindowGraphemeCut's
	// 2-rune rejection path under unified Unicode 18.0.0 tables.
	for _, s := range []string{
		"ก" + strings.Repeat("ำ", wordWindowBytes) + "文",
		"あ" + strings.Repeat("ำ", wordWindowBytes+1) + "文",
		"ก" + strings.Repeat("\u0EB3", wordWindowBytes) + "文",
	} {
		target := len(s) - len("文")
		ws, _ := wordWindowStart(s, target, 0)
		if ws != 0 {
			t.Fatalf("wordWindowStart(%q..., %d) = %d, want 0 (must not split GB9a chain)", s[:12], target, ws)
		}
		if a, b, w := WordAt(s, 0); !w || a != 0 || b != target {
			t.Fatalf("WordAt chain = (%d, %d, %v), want (0, %d, true)", a, b, w, target)
		}
	}

	// Direct white-box checks covering all 7 stateful grapheme left classes plus
	// GB9a rejection and clean Thai-consonant separation.
	statefulLeft := []rune{0x0301, 0x200C, 0x094D, 0x1CF5, 0x200D, 0x0600, 0x1F1FA}
	for _, r := range statefulLeft {
		s := string(r) + "x"
		if wordWindowGraphemeCut(s, utf8.RuneLen(r), utf8.RuneLen(r)) {
			t.Errorf("wordWindowGraphemeCut allowed stateful left %U", r)
		}
	}
	if wordWindowGraphemeCut("ก\u0E33", len("ก"), len("ก")) {
		t.Error("wordWindowGraphemeCut allowed splitting GB9a Sara Am")
	}
	if !wordWindowGraphemeCut("กข", len("ก"), len("ก")) {
		t.Error("wordWindowGraphemeCut rejected clean non-stateful boundary")
	}

	// Stateful chains crossing word-break boundaries inside scanWordUnits must
	// never split a grapheme cluster because gState is preserved across breaks.
	chains := []string{
		"\x00\u094D\u0915",
		"\U0001F600\U0001F600\u0308\u200D\U0001F600",
		"\U0001F1FA\U0001F1F8\U0001F1EC\U0001F1E7",
		"\U0001F1FA\u0308\U0001F1F8\U0001F1EC",
		"a\u0301\x00\u094D\u0915b",
	}
	for _, s := range chains {
		bounds := GraphemeBoundaries(s)
		for i := 0; i < len(s); {
			a, b, _ := WordAt(s, i)
			if a != i || b <= i || !slices.Contains(bounds, b) {
				t.Fatalf("chain %q: WordAt(%d) = [%d, %d) splits grapheme bounds %v", s, i, a, b, bounds)
			}
			i = b
		}
	}
}

func TestWordZeroAllocs(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("testing.AllocsPerRun not representative under js/wasm")
	}
	samples := []string{
		"don't 3.14 foo_bar हिन्दी 你好 👩‍💻 🇯🇵🇨🇳 שלום",
		strings.Repeat("alpha ", 220) + "👩‍💻 " + strings.Repeat("beta ", 220),
		"ก" + strings.Repeat("ำ", wordWindowBytes+10) + "文",
		strings.Repeat("က္", wordWindowBytes+10) + "က文",
	}
	for i, s := range samples {
		mid := len(s) / 2
		for mid > 0 && !utf8.RuneStart(s[mid]) {
			mid--
		}
		if a := testing.AllocsPerRun(20, func() { _, _, _ = WordAt(s, mid) }); a != 0 {
			t.Errorf("sample %d: WordAt allocs = %v, want 0", i, a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _, _ = WordAround(s, mid) }); a != 0 {
			t.Errorf("sample %d: WordAround allocs = %v, want 0", i, a)
		}
		if a := testing.AllocsPerRun(20, func() { _ = NextWordEnd(s, mid) }); a != 0 {
			t.Errorf("sample %d: NextWordEnd allocs = %v, want 0", i, a)
		}
		if a := testing.AllocsPerRun(20, func() { _ = PrevWordStart(s, mid) }); a != 0 {
			t.Errorf("sample %d: PrevWordStart allocs = %v, want 0", i, a)
		}
	}
}
