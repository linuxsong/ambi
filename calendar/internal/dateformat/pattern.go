package dateformat

import (
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/cldr"
)

// SegmentNames maps each CLDR field kind to its canonical semantic path segment.
var SegmentNames = [...]string{
	cldr.Year:   "year",
	cldr.Month:  "month",
	cldr.Day:    "day",
	cldr.Hour:   "hour",
	cldr.Minute: "minute",
	cldr.Second: "second",
	cldr.Period: "dayPeriod",
}

// SegmentToken represents either a literal separator (Width == 0) or an editable
// date/time segment extracted from a CLDR pattern.
type SegmentToken struct {
	Part    cldr.DateField
	Width   int
	Literal string
}

// ParseSegmentPattern tokenizes a CLDR numeric date or time pattern into
// alternating literal and editable segment tokens.
func ParseSegmentPattern(pattern string) []SegmentToken {
	tokens := make([]SegmentToken, 0, 8)
	var literal strings.Builder
	quoted := false
	for i := 0; i < len(pattern); {
		ch := pattern[i]
		if ch == '\'' {
			i++
			if i < len(pattern) && pattern[i] == '\'' {
				literal.WriteByte(ch)
				i++
			} else {
				quoted = !quoted
			}
			continue
		}
		part, ok := segmentLetter(ch)
		if quoted || !ok {
			literal.WriteByte(ch)
			i++
			continue
		}
		if literal.Len() != 0 {
			tokens = append(tokens, SegmentToken{Literal: literal.String()})
			literal.Reset()
		}
		end := i + 1
		for end < len(pattern) && pattern[end] == ch {
			end++
		}
		width := end - i
		if part == cldr.Year {
			width = 4
		}
		tokens = append(tokens, SegmentToken{Part: part, Width: width})
		i = end
	}
	if literal.Len() != 0 {
		tokens = append(tokens, SegmentToken{Literal: literal.String()})
	}
	return tokens
}

func segmentLetter(ch byte) (cldr.DateField, bool) {
	switch ch {
	case 'y':
		return cldr.Year, true
	case 'M', 'L':
		return cldr.Month, true
	case 'd':
		return cldr.Day, true
	case 'h', 'H', 'K', 'k':
		return cldr.Hour, true
	case 'm':
		return cldr.Minute, true
	case 's':
		return cldr.Second, true
	case 'a', 'b', 'B':
		return cldr.Period, true
	default:
		return 0, false
	}
}

// NormalizePasteText strips bidi formatting marks and converts CLDR no-break
// spaces to ordinary ASCII spaces before regional pattern matching.
func NormalizePasteText(text string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u200e', '\u200f', '\u061c':
			return -1
		case '\u00a0', '\u202f':
			return ' '
		default:
			return r
		}
	}, text)
}

// ParsePattern parses text against tokens using localized day period strings
// and part bounds. It returns the parsed integer value per field and whether
// the entire input matched.
func ParsePattern(
	text string,
	tokens []SegmentToken,
	dates cldr.DateData,
	bounds func(part cldr.DateField) (lo, hi, digits int),
) (values [cldr.Period + 1]int, set [cldr.Period + 1]bool, ok bool) {
	rest := strings.ToLower(NormalizePasteText(text))
	for _, token := range tokens {
		var matched bool
		rest, values, set, matched = matchPatternToken(rest, token, dates, bounds, values, set)
		if !matched {
			return [cldr.Period + 1]int{}, [cldr.Period + 1]bool{}, false
		}
	}
	if rest != "" {
		return [cldr.Period + 1]int{}, [cldr.Period + 1]bool{}, false
	}
	return values, set, true
}

func matchPatternToken(
	text string,
	token SegmentToken,
	dates cldr.DateData,
	bounds func(part cldr.DateField) (lo, hi, digits int),
	values [cldr.Period + 1]int,
	set [cldr.Period + 1]bool,
) (string, [cldr.Period + 1]int, [cldr.Period + 1]bool, bool) {
	if token.Width == 0 {
		literal := strings.ToLower(NormalizePasteText(token.Literal))
		rest, ok := strings.CutPrefix(text, literal)
		return rest, values, set, ok
	}
	if token.Part == cldr.Period {
		am := strings.ToLower(NormalizePasteText(dates.DayPeriod(false)))
		pm := strings.ToLower(NormalizePasteText(dates.DayPeriod(true)))
		period, target := 1, am
		if strings.HasPrefix(text, pm) && (!strings.HasPrefix(text, am) || len(pm) > len(am)) {
			period, target = 2, pm
		}
		if target == "" || !strings.HasPrefix(text, target) {
			return text, values, set, false
		}
		values[token.Part] = period
		set[token.Part] = true
		return text[len(target):], values, set, true
	}
	lo, hi, digits := bounds(token.Part)
	i := 0
	for i < len(text) && i < digits && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	if i == 0 {
		return text, values, set, false
	}
	number, err := strconv.Atoi(text[:i])
	if err != nil || number < lo || number > hi {
		return text, values, set, false
	}
	values[token.Part] = number
	set[token.Part] = true
	return text[i:], values, set, true
}
