package text

import (
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/go-text/typesetting/bidi"
)

// Bidirectional text (UAX #9, ADR-018). go-text's bidi package resolves
// embedding levels per paragraph; this file adds what it leaves to the
// caller: a precheck that keeps left-to-right text off that path, splitting
// text into bidi paragraphs, and the per-line rules L1 and L2.

// bidiPara is a bidi paragraph of a shaped text: its runes end before end,
// and level is its base embedding level (odd: right to left). reorder
// reports a nonzero level in the paragraph: its lines may be drawn out of
// reading order.
type bidiPara struct {
	end     int32
	level   int8
	reorder bool
}

// rtlCandidate reports whether r can give a paragraph whose base direction
// is left to right or automatic a nonzero embedding level: right-to-left
// letters (Bidi_Class R, AL), Arabic numbers (AN) and explicit directional
// formatting characters. It works on code point ranges and over-reports
// (combining marks, digits and punctuation inside these ranges); a test
// checks every code point against go-text's data.
func rtlCandidate(r rune) bool {
	switch {
	case r < 0x0590:
		return false
	case r <= 0x08FF:
		return true
	case r < 0x200F:
		return false
	case r == 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return true
	case r < 0xFB1D:
		return false
	case r <= 0xFDFF, r >= 0xFE70 && r <= 0xFEFF:
		return true
	case r < 0x10800:
		return false
	case r <= 0x10FFF, r >= 0x1E800 && r <= 0x1EFFF:
		return true
	}
	return false
}

// paragraphSeparator reports characters of Bidi_Class B, which end a bidi
// paragraph (P1). CR LF ends two: the LF forms an empty one.
func paragraphSeparator(r rune) bool {
	switch r {
	case '\n', '\r', 0x1C, 0x1D, 0x1E, 0x85, 0x2029:
		return true
	}
	return false
}

// trailingNeutral reports the characters that L1 resets to the paragraph
// level at the end of a line: whitespace (WS), segment and paragraph
// separators (S, B), isolate and embedding formatting characters, and
// boundary neutrals (BN), which X9 removes. The set matches go-text's L1
// (a test checks every code point).
func trailingNeutral(r rune) bool {
	switch {
	case r <= 0x20, r >= 0x7F && r <= 0x9F, r == 0xAD:
		return true
	case r < 0x1680:
		return false
	case r == 0x1680, r == 0x180E,
		r >= 0x2000 && r <= 0x200D, r >= 0x2028 && r <= 0x202E, r >= 0x205F && r <= 0x206F,
		r == 0x3000:
		return true
	case r < 0xFDD0:
		return false
	case r <= 0xFDEF, r == 0xFEFF, r >= 0xFFF0 && r <= 0xFFF8:
		return true
	case r&0xFFFE == 0xFFFE: // noncharacters of every plane
		return true
	case r >= 0x1BCA0 && r <= 0x1BCA3, r >= 0x1D173 && r <= 0x1D17A:
		return true
	case r >= 0xE0000 && r <= 0xE0FFF:
		return r < 0xE0100 || r > 0xE01EF // variation selectors are NSM
	}
	return false
}

// bidiLevels resolves the embedding levels of runes paragraph by paragraph
// with base direction dir (bidi.Neutral: from the first strong character,
// P2 and P3, with HL1 fallbackRTL for a neutral paragraph). L1 is applied
// at the end of each paragraph. It returns nil when
// every level is 0, which the precheck decides without running the
// algorithm for text without right-to-left candidates.
func strongLTR(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= 0x4E00 && r <= 0x9FFF)
}

func allParagraphsStrongLTR(runes []rune) bool {
	if len(runes) == 0 {
		return true
	}
	hasLTR := false
	for _, r := range runes {
		if rtlCandidate(r) {
			return false
		}
		if paragraphSeparator(r) {
			if !hasLTR {
				return false
			}
			hasLTR = false
			continue
		}
		if strongLTR(r) {
			hasLTR = true
		}
	}
	return paragraphSeparator(runes[len(runes)-1]) || hasLTR
}

func (fs *FontSystem) bidiLevels(runes []rune, dir bidi.Direction, fallbackRTL bool) ([]int8, []bidiPara) {
	needsResolution := dir == bidi.RightToLeft || dir == bidi.Neutral && fallbackRTL
	if !needsResolution && !slices.ContainsFunc(runes, rtlCandidate) {
		return nil, nil
	}
	if dir == bidi.Neutral && fallbackRTL && allParagraphsStrongLTR(runes) {
		return nil, nil
	}
	levels := make([]int8, len(runes))
	var paras []bidiPara
	nonzero := false
	for a := 0; a < len(runes); {
		b, cand, hasLTR := a, false, false
		for b < len(runes) {
			r := runes[b]
			b++
			cand = cand || rtlCandidate(r)
			hasLTR = hasLTR || strongLTR(r)
			if paragraphSeparator(r) {
				break
			}
		}
		var level int8
		reorder := false
		switch {
		case dir == bidi.RightToLeft:
			level = fs.paragraphLevels(runes[a:b], levels[a:b], dir, false)
			reorder = level != 0 || slices.ContainsFunc(levels[a:b], func(l int8) bool { return l != 0 })
		case cand:
			level = fs.paragraphLevels(runes[a:b], levels[a:b], dir, fallbackRTL)
			reorder = level != 0 || slices.ContainsFunc(levels[a:b], func(l int8) bool { return l != 0 })
		case dir == bidi.Neutral && fallbackRTL && !hasLTR:
			level = fs.paragraphLevels(runes[a:b], levels[a:b], dir, true)
			reorder = level != 0 || slices.ContainsFunc(levels[a:b], func(l int8) bool { return l != 0 })
		}
		nonzero = nonzero || reorder
		paras = append(paras, bidiPara{int32(b), level, reorder})
		a = b
	}
	if !nonzero {
		return nil, nil
	}
	return levels, paras
}

// RightToLeft reports whether the first bidi paragraph of s has a
// right-to-left base direction, as reported by Layout. P2/P3 decide from
// the first strong character; a neutral paragraph takes fallbackRTL.
func (fs *FontSystem) RightToLeft(s string, fallbackRTL bool) bool {
	end, hasRTL, hasLTR, asciiOnly := len(s), false, false, true
	for i, r := range s {
		if r >= 0x80 {
			asciiOnly = false
		}
		if paragraphSeparator(r) {
			end = i + utf8.RuneLen(r)
			break
		}
		hasRTL = hasRTL || rtlCandidate(r)
		hasLTR = hasLTR || strongLTR(r)
	}
	if !hasRTL {
		if !fallbackRTL || hasLTR {
			return false
		}
		if asciiOnly {
			return true
		}
	}
	p := []rune(s[:end])
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fallbackRTL {
		return fs.baseWithRTLFallback(p) == bidi.RightToLeft
	}
	return fs.paragraphLevels(p, nil, bidi.Neutral, false)&1 != 0
}

// baseWithRTLFallback asks go-text's P2/P3 resolver about the top-level
// text followed by a strong RTL mark. The mark wins exactly when P2 found
// no strong character. Removing isolate sequences also handles unterminated
// isolates. This probe is separate from the real paragraph: injecting a mark
// into the text being shaped would change the levels of adjacent neutrals.
func (fs *FontSystem) baseWithRTLFallback(p []rune) bidi.Direction {
	probe := fs.bidiText[:0]
	depth := 0
	hasRTL, hasLTR, asciiOnly := false, false, true
	for _, r := range p {
		switch {
		case paragraphSeparator(r):
			// The caller passes a single paragraph, including its separator.
		case r >= '\u2066' && r <= '\u2068':
			hasRTL = true
			asciiOnly = false
			depth++
		case r == '\u2069':
			hasRTL = true
			asciiOnly = false
			depth = max(0, depth-1)
		case depth == 0:
			if r >= 0x80 {
				asciiOnly = false
			}
			if rtlCandidate(r) {
				hasRTL = true
			} else if strongLTR(r) {
				hasLTR = true
			}
			probe = append(probe, r)
		}
	}
	if !hasRTL {
		if hasLTR {
			return bidi.LeftToRight
		}
		if asciiOnly {
			return bidi.RightToLeft
		}
	}
	probe = append(probe, '\u200f', ' ')
	fs.bidiText = probe
	runs := fs.bidiPara.Segment(fs.bidiText, bidi.Neutral)
	// L1 resets the trailing space to the paragraph level.
	if runs.Run(runs.NumRuns()-1).Level&1 == 0 {
		return bidi.LeftToRight
	}
	return bidi.RightToLeft
}

// paragraphLevels fills levels with the embedding levels of the paragraph p
// and returns its base level. go-text does not report the base level, but
// L1 resets trailing whitespace and a final paragraph separator to it, so a
// paragraph without a separator is resolved with a space appended.
func (fs *FontSystem) paragraphLevels(p []rune, levels []int8, dir bidi.Direction, fallbackRTL bool) int8 {
	if dir == bidi.Neutral && fallbackRTL {
		dir = fs.baseWithRTLFallback(p)
	}
	in := p
	if !paragraphSeparator(p[len(p)-1]) {
		fs.bidiText = append(append(fs.bidiText[:0], p...), ' ')
		in = fs.bidiText
	}
	runs := fs.bidiPara.Segment(in, dir)
	var level int8
	for i := 0; i < runs.NumRuns(); i++ {
		r := runs.Run(i)
		level = int8(r.Level)
		for j := r.Start; j < min(r.End, len(levels)); j++ {
			levels[j] = level
		}
	}
	return level
}

// para returns the bidi paragraph holding rune i (the zero value after the
// last one or when the text has no bidi paragraphs).
func (sh *shaped) para(i int) bidiPara {
	k := sort.Search(len(sh.paras), func(k int) bool { return int(sh.paras[k].end) > i })
	if k == len(sh.paras) {
		return bidiPara{}
	}
	return sh.paras[k]
}

// reorders reports whether a line starting at rune i may be drawn out of
// reading order (bidiPara.reorder).
func (sh *shaped) reorders(i int) bool {
	return sh.paras != nil && sh.para(i).reorder
}

// lineLevels returns the levels of runes [a, b) of a line after L1: the
// trailing neutrals at the line end take the paragraph level (go-text has
// already reset them before paragraph and segment separators). It returns
// nil when the line needs no reordering: every level is 0.
func (sh *shaped) lineLevels(a, b int, para int8) []int8 {
	if para == 0 && !slices.ContainsFunc(sh.levels[a:b], func(l int8) bool { return l != 0 }) {
		return nil
	}
	lv := slices.Clone(sh.levels[a:b])
	for i := b - 1; i >= a && trailingNeutral(sh.runes[i]); i-- {
		lv[i-a] = para
	}
	if para == 0 && !slices.ContainsFunc(lv, func(l int8) bool { return l != 0 }) {
		return nil
	}
	return lv
}

// visualOrder returns the visual order, left to right, of items with the
// given embedding levels in logical order (L2): from the highest level down
// to the lowest odd level, every maximal sequence of items at that level or
// higher is reversed.
func visualOrder(levels []int8) []int {
	order := make([]int, len(levels))
	hi, lo := int8(0), int8(127)
	for i, l := range levels {
		order[i] = i
		hi, lo = max(hi, l), min(lo, l)
	}
	lo |= 1
	for lvl := hi; lvl >= lo; lvl-- {
		for i := 0; i < len(order); {
			if levels[order[i]] < lvl {
				i++
				continue
			}
			j := i + 1
			for j < len(order) && levels[order[j]] >= lvl {
				j++
			}
			slices.Reverse(order[i:j])
			i = j
		}
	}
	return order
}
