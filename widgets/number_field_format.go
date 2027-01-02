package widgets

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/core"
)

const maxNumberPrecision = 100

func clampNumberPrecision(digits int) int {
	if digits < 0 {
		return -1
	}
	if digits > maxNumberPrecision {
		return maxNumberPrecision
	}
	return digits
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func normalizeZero64(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}

func formatNumberMachine(v float64, precision int) string {
	return strconv.FormatFloat(normalizeZero64(v), 'f', clampNumberPrecision(precision), 64)
}

func formatNumberDisplay(v float64, precision int, nf core.NumberFormat) string {
	s := formatNumberMachine(v, precision)
	if nf.DecimalSeparator == "" || nf.DecimalSeparator == "." || !isFinite64(v) {
		return s
	}
	return strings.Replace(s, ".", nf.DecimalSeparator, 1)
}

func roundDigits(v float64, digits int) float64 {
	if !isFinite64(v) {
		return v
	}
	if digits < 0 {
		return normalizeZero64(v)
	}
	if digits > maxNumberPrecision {
		digits = maxNumberPrecision
	}
	pow := math.Pow10(digits)
	scaled := v * pow
	if isFinite64(pow) && isFinite64(scaled) {
		return normalizeZero64(math.Round(scaled) / pow)
	}
	parsed, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', digits, 64), 64)
	if err != nil || !isFinite64(parsed) {
		return normalizeZero64(v)
	}
	return normalizeZero64(parsed)
}

func countFloatDecimals(v float64) int {
	if !isFinite64(v) {
		return 0
	}
	s := strconv.FormatFloat(normalizeZero64(v), 'f', -1, 64)
	idx := strings.IndexByte(s, '.')
	if idx < 0 {
		return 0
	}
	return len(s) - idx - 1
}

func fitNumber(v, minVal, maxVal float64, precision int) float64 {
	if !isFinite64(v) {
		return math.NaN()
	}
	if precision >= 0 {
		v = roundDigits(v, precision)
		if !isFinite64(v) {
			return math.NaN()
		}
	}
	if v < minVal {
		v = minVal
	}
	if v > maxVal {
		v = maxVal
	}
	return normalizeZero64(v)
}

func unicodeDecimalDigit(r rune) (byte, bool) {
	if r >= '0' && r <= '9' {
		return byte(r), true
	}
	if r < 0x80 {
		return 0, false
	}
	if r <= 0xffff {
		u := uint16(r)
		r16 := unicode.Nd.R16
		idx := sort.Search(len(r16), func(i int) bool { return r16[i].Hi >= u })
		if idx < len(r16) && u >= r16[idx].Lo {
			offset := u - r16[idx].Lo
			if r16[idx].Stride <= 1 || offset%r16[idx].Stride == 0 {
				return byte('0' + (offset/max(uint16(1), r16[idx].Stride))%10), true
			}
		}
		return 0, false
	}
	u := uint32(r)
	r32 := unicode.Nd.R32
	idx := sort.Search(len(r32), func(i int) bool { return r32[i].Hi >= u })
	if idx < len(r32) && u >= r32[idx].Lo {
		offset := u - r32[idx].Lo
		if r32[idx].Stride <= 1 || offset%r32[idx].Stride == 0 {
			return byte('0' + (offset/max(uint32(1), r32[idx].Stride))%10), true
		}
	}
	return 0, false
}

func hasNonASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

func matchPreservedCustomSeparator(s string, nf core.NumberFormat) int {
	best := 0
	if hasNonASCII(nf.DecimalSeparator) && strings.HasPrefix(s, nf.DecimalSeparator) {
		best = len(nf.DecimalSeparator)
	}
	if hasNonASCII(nf.GroupingSeparator) && strings.HasPrefix(s, nf.GroupingSeparator) && len(nf.GroupingSeparator) > best {
		best = len(nf.GroupingSeparator)
	}
	return best
}

// normalizeNumberInput trims leading and trailing whitespace ONLY (preserving all
// internal whitespace as grouping tokens per ADR-062), strips bidi direction marks,
// converts Unicode Nd digits to ASCII, folds U+2212 and fullwidth signs/punctuation,
// and preserves multi-character or non-ASCII locale separators verbatim.
func normalizeNumberInput(text string, nf core.NumberFormat) (string, bool) {
	s := strings.TrimSpace(text)
	if s == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(s))
	preservedCustom := false
	for i := 0; i < len(s); {
		if sepLen := matchPreservedCustomSeparator(s[i:], nf); sepLen > 0 {
			b.WriteString(s[i : i+sepLen])
			preservedCustom = true
			i += sepLen
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '\u200e' || r == '\u200f' || r == '\u061c' {
			continue
		}
		if d, ok := unicodeDecimalDigit(r); ok {
			b.WriteByte(d)
			continue
		}
		switch r {
		case '\u2212', '\uff0d':
			b.WriteByte('-')
		case '\uff0b':
			b.WriteByte('+')
		case '\uff0e':
			b.WriteByte('.')
		case '\uff0c':
			b.WriteByte(',')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String()), preservedCustom
}

type localeSepKind uint8

const (
	localeSepNone localeSepKind = iota
	localeSepDecimal
	localeSepGrouping
)

func matchLocaleSeparator(s string, nf core.NumberFormat) (localeSepKind, int) {
	bestKind := localeSepNone
	bestLen := 0
	consider := func(kind localeSepKind, sep string) {
		if sep == "" || !strings.HasPrefix(s, sep) {
			return
		}
		if len(sep) > bestLen || (len(sep) == bestLen && kind == localeSepDecimal) {
			bestKind = kind
			bestLen = len(sep)
		}
	}

	consider(localeSepDecimal, nf.DecimalSeparator)
	consider(localeSepDecimal, "\u066b")

	consider(localeSepGrouping, nf.GroupingSeparator)
	consider(localeSepGrouping, " ")
	consider(localeSepGrouping, "\u00a0")
	consider(localeSepGrouping, "\u202f")
	consider(localeSepGrouping, "\u2009")
	consider(localeSepGrouping, "\u066c")

	if !nf.Grouping.Disabled() && (nf.GroupingSeparator == "'" || nf.GroupingSeparator == "\u2019") {
		consider(localeSepGrouping, "'")
		consider(localeSepGrouping, "\u2019")
	}
	return bestKind, bestLen
}

func matchesFixedGroup3(groups []int) bool {
	if len(groups) < 2 {
		return false
	}
	if groups[0] < 1 || groups[0] > 3 {
		return false
	}
	for i := 1; i < len(groups); i++ {
		if groups[i] != 3 {
			return false
		}
	}
	return true
}

func matchesGroupingPattern(groups []int, g core.NumberGrouping) bool {
	if len(groups) < 2 || g.Disabled() {
		return false
	}
	if g.IsDefault() {
		return matchesFixedGroup3(groups)
	}
	count := g.GroupCount()
	repeat := g.RepeatLast()
	// Check non-leftmost groups from right to left (rtlIdx 0 .. len(groups)-2).
	for rtlIdx := range len(groups) - 1 {
		got := groups[len(groups)-1-rtlIdx]
		if rtlIdx < count {
			if got != g.GroupSize(rtlIdx) {
				return false
			}
			continue
		}
		if !repeat || got != g.GroupSize(count-1) {
			return false
		}
	}
	// Check leftmost group.
	left := groups[0]
	if left < 1 {
		return false
	}
	leftRTL := len(groups) - 1
	if leftRTL < count {
		return left <= g.GroupSize(leftRTL)
	}
	if repeat {
		return left <= g.GroupSize(count-1)
	}
	// Finite pattern exhausted: leftmost group holds all remaining high digits.
	return leftRTL == count
}

func isCLDR32Pattern(nf core.NumberFormat) bool {
	return !nf.CustomGrouping &&
		nf.Grouping.RepeatLast() &&
		nf.Grouping.GroupCount() == 2 &&
		nf.Grouping.GroupSize(0) == 3 &&
		nf.Grouping.GroupSize(1) == 2
}

func validGroupLengths(groups []int, nf core.NumberFormat) bool {
	if nf.Grouping.Disabled() {
		return false
	}
	if matchesGroupingPattern(groups, nf.Grouping) {
		return true
	}
	if isCLDR32Pattern(nf) {
		return matchesFixedGroup3(groups)
	}
	return false
}

func parseWithNumberFormat(norm string, nf core.NumberFormat) (float64, bool) {
	if norm == "" {
		return 0, false
	}
	var cleanBuf [64]byte
	cleanLen := 0
	var cleanHeap []byte
	pushClean := func(b byte) {
		if cleanHeap != nil {
			cleanHeap = append(cleanHeap, b)
			return
		}
		if cleanLen < len(cleanBuf) {
			cleanBuf[cleanLen] = b
			cleanLen++
			return
		}
		cleanHeap = make([]byte, cleanLen+1, len(cleanBuf)*2)
		copy(cleanHeap, cleanBuf[:cleanLen])
		cleanHeap[cleanLen] = b
	}

	var groupBuf [16]int
	groupCount := 0
	var overflowGroups []int
	pushGroupLen := func(n int) {
		if overflowGroups != nil {
			overflowGroups = append(overflowGroups, n)
			return
		}
		if groupCount < len(groupBuf) {
			groupBuf[groupCount] = n
			groupCount++
			return
		}
		overflowGroups = make([]int, groupCount+1, len(groupBuf)*2)
		copy(overflowGroups, groupBuf[:groupCount])
		overflowGroups[groupCount] = n
	}

	i := 0
	if norm[0] == '+' || norm[0] == '-' {
		pushClean(norm[0])
		i = 1
	}

	inFrac := false
	sawDigits := false
	hasGrouping := false
	curGroupDigits := 0

	for i < len(norm) {
		if norm[i] >= '0' && norm[i] <= '9' {
			pushClean(norm[i])
			sawDigits = true
			if !inFrac {
				curGroupDigits++
			}
			i++
			continue
		}
		kind, width := matchLocaleSeparator(norm[i:], nf)
		switch kind {
		case localeSepDecimal:
			if inFrac || (hasGrouping && curGroupDigits == 0) {
				return 0, false
			}
			if hasGrouping {
				pushGroupLen(curGroupDigits)
			}
			inFrac = true
			pushClean('.')
			i += width
		case localeSepGrouping:
			if inFrac || nf.Grouping.Disabled() || curGroupDigits == 0 {
				return 0, false
			}
			hasGrouping = true
			pushGroupLen(curGroupDigits)
			curGroupDigits = 0
			i += width
		case localeSepNone:
			return 0, false
		}
	}

	if !sawDigits {
		return 0, false
	}
	if hasGrouping {
		if !inFrac {
			if curGroupDigits == 0 {
				return 0, false
			}
			pushGroupLen(curGroupDigits)
		}
		groups := groupBuf[:groupCount]
		if overflowGroups != nil {
			groups = overflowGroups
		}
		if !validGroupLengths(groups, nf) {
			return 0, false
		}
	}

	clean := cleanBuf[:cleanLen]
	if cleanHeap != nil {
		clean = cleanHeap
	}
	v, err := strconv.ParseFloat(string(clean), 64)
	if err != nil || !isFinite64(v) {
		return 0, false
	}
	return normalizeZero64(v), true
}

func parseNumberMachine(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	for i := range len(s) {
		c := s[i]
		if (c >= '0' && c <= '9') || c == '.' || c == '+' || c == '-' || c == 'e' || c == 'E' {
			continue
		}
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !isFinite64(v) {
		return 0, false
	}
	return normalizeZero64(v), true
}

func parseLocaleNumber(text string, nf core.NumberFormat) (float64, bool) {
	norm, preservedCustom := normalizeNumberInput(text, nf)
	if norm == "" {
		return 0, false
	}
	if v, ok := parseWithNumberFormat(norm, nf); ok {
		return v, true
	}
	if preservedCustom {
		norm, _ = normalizeNumberInput(text, core.NumberFormat{})
	}
	return parseNumberMachine(norm)
}
