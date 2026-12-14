package ui

import (
	"strconv"

	"github.com/linuxsong/ambi/internal/cldr"
)

// formatCalendarDate formats the Gregorian names and numbers in the CLDR
// patterns shipped for month headings and full dates.
func formatCalendarDate(day Date, dates cldr.DateData, kind cldr.DatePattern) string {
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
		width := j - i + 1
		switch ch {
		case 'y':
			year := day.Year()
			if width == 2 {
				year %= 100
			}
			out = appendCalendarNumber(out, year, width)
		case 'd':
			out = appendCalendarNumber(out, day.Day(), width)
		case 'M', 'L':
			if width < 3 {
				out = appendCalendarNumber(out, int(day.Month()), width)
			} else {
				standAlone := ch == 'L' || kind == cldr.MonthYear
				out = append(out, dates.MonthName(day.Month(), calendarNameWidth(width), standAlone)...)
			}
		case 'E', 'c':
			out = append(out, dates.WeekdayName(day.Weekday(), calendarNameWidth(width), ch == 'c')...)
		case 'G':
			out = append(out, dates.EraName(calendarNameWidth(width))...)
		default:
			out = append(out, pattern[i-1:j]...)
		}
		i = j
	}
	return string(out)
}

func calendarNameWidth(width int) cldr.NameWidth {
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

func appendCalendarNumber(out []byte, number, width int) []byte {
	var buf [20]byte
	digits := strconv.AppendInt(buf[:0], int64(number), 10)
	for count := len(digits); count < width; count++ {
		out = append(out, '0')
	}
	return append(out, digits...)
}
