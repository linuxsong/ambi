package calendar

import (
	"cmp"
	"fmt"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/gregorian"
)

// Date is a day in the proleptic Gregorian calendar, without a time zone.
// The zero Date means no date. Dates can be compared with ==.
type Date struct {
	year       uint16
	month, day uint8
}

// DateOf constructs a date, normalizing out-of-range months and days like
// time.Date. It returns the zero Date if the resulting year is outside 1-9999.
func DateOf(year int, month time.Month, day int) Date {
	y, m, d, ok := gregorian.DateFromYMD(year, month, day)
	if !ok {
		return Date{}
	}
	return Date{year: y, month: m, day: d}
}

// DateFromTime returns the calendar date in t's own location. Years outside
// 1-9999 return the zero Date.
func DateFromTime(t time.Time) Date {
	year, month, day := t.Date()
	if year < 1 || year > gregorian.LastDateYear {
		return Date{}
	}
	return Date{year: uint16(year), month: uint8(month), day: uint8(day)}
}

// ParseDate parses an ISO 8601 date in YYYY-MM-DD form, with a year in 1-9999.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, err
	}
	d := DateFromTime(t)
	if d.IsZero() {
		return Date{}, fmt.Errorf("invalid date %q: year must be in 0001-9999", s)
	}
	return d, nil
}

// IsZero reports whether d represents no date.
func (d Date) IsZero() bool { return d.year == 0 }

// Year returns the calendar year, or zero for the zero Date.
func (d Date) Year() int { return int(d.year) }

// Month returns the calendar month, or zero for the zero Date.
func (d Date) Month() time.Month { return time.Month(d.month) }

// Day returns the day of the month, or zero for the zero Date.
func (d Date) Day() int { return int(d.day) }

// Weekday returns the day of the week. For the zero Date it returns Monday,
// like the zero time.Time.
func (d Date) Weekday() time.Weekday { return d.In(time.UTC).Weekday() }

// AddDays returns the date n calendar days from d. The zero Date and
// results outside years 1-9999 return the zero Date.
func (d Date) AddDays(n int) Date {
	y, m, day, ok := gregorian.AddDays(d.year, d.month, d.day, n)
	if !ok {
		return Date{}
	}
	return Date{year: y, month: m, day: day}
}

// AddMonths returns the date n calendar months from d, clamping the day
// of the month to the target month's last day. The zero Date and results
// outside years 1-9999 return the zero Date.
func (d Date) AddMonths(n int) Date {
	y, m, day, ok := gregorian.AddMonths(d.year, d.month, d.day, n)
	if !ok {
		return Date{}
	}
	return Date{year: y, month: m, day: day}
}

// Compare returns -1 if d is earlier than e, 1 if d is later, or 0 if
// they are equal. The zero Date sorts before every nonzero Date.
func (d Date) Compare(e Date) int {
	if order := cmp.Compare(d.year, e.year); order != 0 {
		return order
	}
	if order := cmp.Compare(d.month, e.month); order != 0 {
		return order
	}
	return cmp.Compare(d.day, e.day)
}

// In returns the start of d in loc, normalized like time.Date. The zero
// Date returns the zero time.Time.
func (d Date) In(loc *time.Location) time.Time {
	if d.IsZero() {
		return time.Time{}
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
}

// String returns d as YYYY-MM-DD, or the empty string for the zero Date.
func (d Date) String() string {
	if d.IsZero() {
		return ""
	}
	return d.In(time.UTC).Format(time.DateOnly)
}

func (d Date) epochDays() int {
	if d.IsZero() {
		return 0
	}
	return gregorian.EpochDays(int(d.year), d.month, d.day)
}
