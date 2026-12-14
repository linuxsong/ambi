package ui

import (
	"fmt"
	"strings"

	"github.com/linuxsong/ambi/internal/cldr"
)

// DateRange represents an inclusive calendar date range [Start, End].
// The zero value is empty. Start <= End holds for every value built by DateRangeOf,
// ParseDateRange, or emitted by RangeCalendar / DateRangeField.
type DateRange struct {
	Start Date
	End   Date
}

// DateRangeOf returns an inclusive DateRange covering start through end.
// If either date is zero, it returns the zero DateRange. If start is after end,
// the endpoints are swapped so Start <= End holds.
func DateRangeOf(start, end Date) DateRange {
	if start.IsZero() || end.IsZero() {
		return DateRange{}
	}
	if start.Compare(end) > 0 {
		return DateRange{Start: end, End: start}
	}
	return DateRange{Start: start, End: end}
}

// ParseDateRange parses an ISO 8601 date interval in "YYYY-MM-DD/YYYY-MM-DD" form.
// An empty string returns the zero DateRange. Reverse ranges (start after end)
// and malformed strings return an error.
func ParseDateRange(s string) (DateRange, error) {
	if s == "" {
		return DateRange{}, nil
	}
	startStr, endStr, ok := strings.Cut(s, "/")
	if !ok || strings.Contains(endStr, "/") {
		return DateRange{}, fmt.Errorf("invalid date range %q: want YYYY-MM-DD/YYYY-MM-DD", s)
	}
	start, err := ParseDate(startStr)
	if err != nil {
		return DateRange{}, fmt.Errorf("invalid date range %q: %w", s, err)
	}
	end, err := ParseDate(endStr)
	if err != nil {
		return DateRange{}, fmt.Errorf("invalid date range %q: %w", s, err)
	}
	if start.Compare(end) > 0 {
		return DateRange{}, fmt.Errorf("invalid date range %q: start date after end date", s)
	}
	return DateRange{Start: start, End: end}, nil
}

// IsZero reports whether both endpoints of r are zero.
func (r DateRange) IsZero() bool {
	return r.Start.IsZero() && r.End.IsZero()
}

func (r DateRange) valid() bool {
	return !r.Start.IsZero() && !r.End.IsZero() && r.Start.Compare(r.End) <= 0
}

func (r DateRange) normalized() DateRange {
	return DateRangeOf(r.Start, r.End)
}

// Contains reports whether d falls within [Start, End] inclusive.
// Incomplete or reversed ranges contain no dates.
func (r DateRange) Contains(d Date) bool {
	if d.IsZero() || !r.valid() {
		return false
	}
	return d.Compare(r.Start) >= 0 && d.Compare(r.End) <= 0
}

// Days returns the inclusive number of calendar days in r, or 0 if r is empty,
// incomplete, or reversed.
func (r DateRange) Days() int {
	if !r.valid() {
		return 0
	}
	return r.End.epochDays() - r.Start.epochDays() + 1
}

// String formats r as "YYYY-MM-DD/YYYY-MM-DD", or "" when r is empty,
// incomplete, or reversed.
func (r DateRange) String() string {
	if !r.valid() {
		return ""
	}
	return r.Start.String() + "/" + r.End.String()
}

func (r DateRange) formatDisplay(dates cldr.DateData) string {
	if !r.valid() {
		return ""
	}
	return formatCalendarDate(r.Start, dates, cldr.NumericDate) + " – " + formatCalendarDate(r.End, dates, cldr.NumericDate)
}

// epochDays returns the proleptic Gregorian day index for a non-zero Date (years 1–9999)
// using Howard Hinnant's civil-to-days algorithm without time.Duration overflow.
func (d Date) epochDays() int {
	y := int(d.year)
	m := int(d.month)
	if m <= 2 {
		y--
	}
	era := y / 400
	yoe := y - era*400
	mShift := m + 9
	if m > 2 {
		mShift = m - 3
	}
	doy := (153*mShift+2)/5 + int(d.day) - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe
}
