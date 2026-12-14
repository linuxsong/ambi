package ui

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FilterCompletions returns the items whose Label matches query, best
// matches first, with Matched set to the matching parts of the label. It
// is optional: a Complete function may filter its items itself.
//
// From best to worst, a label matches when it
//   - equals query;
//   - starts with query;
//   - has query's characters as the first letters of its first words ("gb"
//     matches "GROUP BY", "ad" matches "approx_distinct"); a word starts at
//     the beginning, at a letter or digit after any other character and at
//     an upper-case letter after a lower-case one;
//   - contains query;
//   - contains query's characters in order with gaps, for a query of three
//     or more characters.
//
// Case is ignored (Unicode simple folding), but within each kind of match
// labels matching in the same case come first. Otherwise items keep their
// order, so pass more important items first. A one-character query only
// matches labels starting with it. An empty query returns items unchanged.
func FilterCompletions(query string, items []Completion) []Completion {
	if query == "" {
		return items
	}
	q := []rune(query)
	// Share one KMP prefix table across all labels. Both the table and
	// the search compare runes under the same simple folding relation.
	prefix := make([]int, len(q))
	for i := 1; i < len(q); i++ {
		prefix[i] = advanceFolded(q, prefix, prefix[i-1], q[i])
	}
	type scored struct {
		it    Completion
		score int
	}
	var found []scored
	for _, it := range items {
		if score, matched := matchLabel(q, prefix, query, it.Label); score > 0 {
			it.Matched = matched
			found = append(found, scored{it, score})
		}
	}
	slices.SortStableFunc(found, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	out := make([]Completion, len(found))
	for i, f := range found {
		out[i] = f.it
	}
	return out
}

// Kinds of label matches, worst first. A match scores twice its kind, plus
// one when the case matches too.
const (
	matchGaps = iota + 1
	matchContains
	matchWords
	matchPrefix
	matchEqual
)

// matchLabel scores how label matches the query q (the runes of query)
// and returns the matching parts; score 0 means no match.
func matchLabel(q []rune, prefix []int, query, label string) (score int, matched []TextRange) {
	rs := make([]rune, 0, len(label))
	at := make([]int, 0, len(label)+1) // byte offset of each rune, then len(label)
	for i, r := range label {
		rs, at = append(rs, r), append(at, i)
	}
	at = append(at, len(label))
	n := len(q)
	if len(rs) < n {
		return 0, nil
	}
	scoreOf := func(kind int, sameCase bool) int {
		if sameCase {
			return 2*kind + 1
		}
		return 2 * kind
	}
	if ok, same := runesMatch(rs[:n], q); ok {
		kind := matchPrefix
		if len(rs) == n {
			kind = matchEqual
		}
		return scoreOf(kind, same), []TextRange{{0, at[n]}}
	}
	if n == 1 {
		return 0, nil
	}
	if ws := wordStarts(rs, n); len(ws) == n {
		firsts := make([]rune, n)
		for k, i := range ws {
			firsts[k] = rs[i]
		}
		if ok, same := runesMatch(firsts, q); ok {
			return scoreOf(matchWords, same), runeRanges(at, ws)
		}
	}
	if i := strings.Index(label, query); i >= 0 {
		return scoreOf(matchContains, true), []TextRange{{i, i + len(query)}}
	}
	for i, k := 1, 0; i < len(rs); i++ {
		k = advanceFolded(q, prefix, k, rs[i])
		if k == n {
			return scoreOf(matchContains, false), []TextRange{{at[i+1-n], at[i+1]}}
		}
	}
	if n < 3 {
		return 0, nil
	}
	pos := make([]int, 0, n)
	same := true
	for i := 0; i < len(rs) && len(pos) < n; i++ {
		if c := q[len(pos)]; rs[i] == c || foldEqual(rs[i], c) {
			same = same && rs[i] == c
			pos = append(pos, i)
		}
	}
	if len(pos) < n {
		return 0, nil
	}
	return scoreOf(matchGaps, same), runeRanges(at, pos)
}

// advanceFolded extends a match of q[:k] by r, falling back to the
// longest matching proper prefix on each mismatch.
func advanceFolded(q []rune, prefix []int, k int, r rune) int {
	for !foldEqual(q[k], r) {
		if k == 0 {
			return 0
		}
		k = prefix[k-1]
	}
	return k + 1
}

// runesMatch reports whether a and b (as long as a) are equal ignoring
// case, and whether their case is the same too.
func runesMatch(a, b []rune) (ok, sameCase bool) {
	sameCase = true
	for i, c := range b {
		if a[i] != c {
			if !foldEqual(a[i], c) {
				return false, false
			}
			sameCase = false
		}
	}
	return true, sameCase
}

// foldEqual reports whether a and b are equal under Unicode simple case
// folding.
func foldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

// wordStarts returns the indexes of the first n word starts of rs: the
// first rune, a letter or digit after any other rune, and an upper-case
// letter after a lower-case one.
func wordStarts(rs []rune, n int) []int {
	isWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	var ws []int
	for i := 0; i < len(rs) && len(ws) < n; i++ {
		if i == 0 || isWord(rs[i]) && !isWord(rs[i-1]) || unicode.IsUpper(rs[i]) && unicode.IsLower(rs[i-1]) {
			ws = append(ws, i)
		}
	}
	return ws
}

// runeRanges turns rune indexes, ascending, into merged byte ranges (at
// holds the byte offset of each rune, then the text length).
func runeRanges(at, idx []int) []TextRange {
	var out []TextRange
	for _, i := range idx {
		if k := len(out) - 1; k >= 0 && out[k].End == at[i] {
			out[k].End = at[i+1]
			continue
		}
		out = append(out, TextRange{at[i], at[i+1]})
	}
	return out
}

// MatchedSpans splits label into rich text spans for a CompletionRow:
// the parts in matched styled by style, the rest plain. Ranges out of
// label or splitting a character are ignored and overlapping ones merged.
// style must not be nil; to look like the default rows use
//
//	func(s ui.TextSpan) ui.TextSpan { return s.TextColor(th.Accent).FontWeight(ui.Semibold) }
func MatchedSpans(label string, matched []TextRange, style func(TextSpan) TextSpan) []TextSpan {
	ms, _ := cleanMatched(label, matched)
	var spans []TextSpan
	pos := 0
	for _, m := range ms {
		if m.Start > pos {
			spans = append(spans, Span(label[pos:m.Start]))
		}
		spans = append(spans, style(Span(label[m.Start:m.End])))
		pos = m.End
	}
	if pos < len(label) || len(spans) == 0 {
		spans = append(spans, Span(label[pos:]))
	}
	return spans
}

// cleanMatched returns the ranges of label in ms sorted and merged,
// without empty ones and, reporting bad, those out of label or splitting a
// character.
func cleanMatched(label string, ms []TextRange) (out []TextRange, bad bool) {
	boundary := func(i int) bool { return i == len(label) || utf8.RuneStart(label[i]) }
	for _, m := range ms {
		switch {
		case m.Start == m.End:
		case m.Start < 0 || m.Start > m.End || m.End > len(label) || !boundary(m.Start) || !boundary(m.End):
			bad = true
		default:
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b TextRange) int { return cmp.Compare(a.Start, b.Start) })
	merged := out[:0]
	for _, m := range out {
		if k := len(merged) - 1; k >= 0 && m.Start <= merged[k].End {
			merged[k].End = max(merged[k].End, m.End)
			continue
		}
		merged = append(merged, m)
	}
	return merged, bad
}
