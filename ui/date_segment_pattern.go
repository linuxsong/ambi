package ui

import (
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/cldr"
)

var segmentNames = [...]string{
	cldr.Year: "year", cldr.Month: "month", cldr.Day: "day",
	cldr.Hour: "hour", cldr.Minute: "minute", cldr.Second: "second", cldr.Period: "dayPeriod",
}

type segmentToken struct {
	part    cldr.DateField
	width   int // a literal has zero width
	literal string
}

func segmentPattern(pattern string) []segmentToken {
	tokens := make([]segmentToken, 0, 8)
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
			tokens = append(tokens, segmentToken{literal: literal.String()})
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
		tokens = append(tokens, segmentToken{part: part, width: width})
		i = end
	}
	if literal.Len() != 0 {
		tokens = append(tokens, segmentToken{literal: literal.String()})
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

func (f *segmentedField) displayValue(token segmentToken, value segmentValue) string {
	if !value.set {
		return ""
	}
	if token.part == cldr.Period {
		return f.dates.DayPeriod(value.number == 2)
	}
	var buf [8]byte
	return string(appendCalendarNumber(buf[:0], value.number, token.width))
}

func (f *segmentedField) format(draft segmentDraft) string {
	var text strings.Builder
	for _, token := range f.tokens {
		if token.width == 0 {
			text.WriteString(token.literal)
		} else {
			text.WriteString(f.displayValue(token, draft[token.part]))
		}
	}
	return text.String()
}

// A pasted regional value can come from bidi text in another application.
// Ignore bidi formatting marks and treat the CLDR no-break spaces as spaces.
func datePasteText(text string) string {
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

func (f *segmentedField) paste(cx *Cx, text string) {
	text = strings.TrimSpace(text)
	var draft segmentDraft
	if f.isDateKind() {
		if d, err := ParseDate(text); err == nil {
			draft = dateSegments(d)
		}
	} else if t, err := ParseTimeOfDay(text); err == nil {
		draft = timeSegments(t, f.twelve)
	}
	if draft == (segmentDraft{}) {
		var ok bool
		draft, ok = f.parsePattern(text)
		if !ok {
			return
		}
	}
	if f.isDateKind() && f.draftDate(draft, false).IsZero() ||
		f.clock != nil && f.draftTime(draft).IsZero() {
		return
	}
	state := f.state()
	state.draft, state.typing = draft, false
	state.periodPrefix = ""
	f.evaluate(cx, state, false, nil)
}

func (f *segmentedField) parsePattern(text string) (segmentDraft, bool) {
	var draft segmentDraft
	text = strings.ToLower(datePasteText(text))
	for _, token := range f.tokens {
		switch {
		case token.width == 0:
			literal := strings.ToLower(datePasteText(token.literal))
			rest, ok := strings.CutPrefix(text, literal)
			if !ok {
				return segmentDraft{}, false
			}
			text = rest
		case token.part == cldr.Period:
			am := strings.ToLower(datePasteText(f.dates.DayPeriod(false)))
			pm := strings.ToLower(datePasteText(f.dates.DayPeriod(true)))
			period := 1
			if strings.HasPrefix(text, pm) && (!strings.HasPrefix(text, am) || len(pm) > len(am)) {
				period, am = 2, pm
			}
			if am == "" || !strings.HasPrefix(text, am) {
				return segmentDraft{}, false
			}
			text = text[len(am):]
			draft.set(token.part, period)
		default:
			lo, hi, digits := f.partBounds(token.part)
			i := 0
			for i < len(text) && i < digits && text[i] >= '0' && text[i] <= '9' {
				i++
			}
			if i == 0 {
				return segmentDraft{}, false
			}
			number, _ := strconv.Atoi(text[:i])
			if number < lo || number > hi {
				return segmentDraft{}, false
			}
			text = text[i:]
			draft.set(token.part, number)
		}
	}
	return draft, text == ""
}
