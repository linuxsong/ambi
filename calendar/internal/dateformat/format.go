// Package dateformat formats Gregorian dates and tokenizes CLDR segment
// patterns for the calendar controls.
package dateformat

import (
	"strconv"
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

// FormatDate formats a Gregorian date using the CLDR pattern identified by kind.
func FormatDate(year int, month time.Month, day int, weekday time.Weekday, dates cldr.DateData, kind cldr.DatePattern) string {
	pattern := dates.Pattern(kind)
	var buf [96]byte
	out := buf[:0]
	quoted := false
	for i := 0; i < len(pattern); {
		ch := pattern[i]
		i++
		if ch == '\'' {
			if i < len(pattern) && pattern[i] == '\'' {
				out = append(out, ch)
				i++
			} else {
				quoted = !quoted
			}
			continue
		}
		if quoted {
			out = append(out, ch)
			continue
		}
		j := i
		for j < len(pattern) && pattern[j] == ch {
			j++
		}
		out = appendPatternToken(out, ch, j-i+1, pattern[i-1:j], year, month, day, weekday, dates, kind)
		i = j
	}
	return string(out)
}

func appendPatternToken(
	out []byte,
	ch byte,
	width int,
	raw string,
	year int,
	month time.Month,
	day int,
	weekday time.Weekday,
	dates cldr.DateData,
	kind cldr.DatePattern,
) []byte {
	switch ch {
	case 'y':
		if width == 2 {
			year %= 100
		}
		return AppendNumber(out, year, width)
	case 'd':
		return AppendNumber(out, day, width)
	case 'M', 'L':
		if width < 3 {
			return AppendNumber(out, int(month), width)
		}
		standAlone := ch == 'L' || kind == cldr.MonthYear
		return append(out, dates.MonthName(month, nameWidth(width), standAlone)...)
	case 'E', 'c':
		return append(out, dates.WeekdayName(weekday, nameWidth(width), ch == 'c')...)
	case 'G':
		return append(out, dates.EraName(nameWidth(width))...)
	default:
		return append(out, raw...)
	}
}

func nameWidth(width int) cldr.NameWidth {
	switch width {
	case 4:
		return cldr.Wide
	case 5:
		return cldr.Narrow
	case 6:
		return cldr.Short
	default:
		return cldr.Abbreviated
	}
}

// AppendNumber appends number formatted in base 10, left-padded with '0' to width.
func AppendNumber(out []byte, number, width int) []byte {
	var buf [20]byte
	digits := strconv.AppendInt(buf[:0], int64(number), 10)
	for count := len(digits); count < width; count++ {
		out = append(out, '0')
	}
	return append(out, digits...)
}
