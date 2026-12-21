package ui

import (
	"cmp"
	"fmt"
	"time"
)

const (
	lastDateYear       = 9999
	firstEpochDay      = 306     // 0001-01-01 in epochDays()
	lastEpochDay       = 3652364 // 9999-12-31 in epochDays()
	gregorianCycleDays = 146097  // exact days in a 400-year Gregorian cycle
)

var monthDays = [13]uint8{0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

func isLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

func daysInMonth(year int, month uint8) uint8 {
	if month == 2 && isLeapYear(year) {
		return 29
	}
	return monthDays[month]
}

// Date is a day in the proleptic Gregorian calendar, without a time zone.
// The zero Date means no date. Dates can be compared with ==.
type Date struct {
	year       uint16
	month, day uint8
}

// DateOf constructs a date, normalizing out-of-range months and days like
// time.Date. It returns the zero Date if the resulting year is outside 1–9999.
func DateOf(year int, month time.Month, day int) Date {
	// Move whole years and Gregorian cycles out of the month and day before
	// time.Date converts days to seconds. Even at int64 extremes the two
	// quotients leave ample room to check the sum before adding year.
	shift := int64(month/12) + int64(day/gregorianCycleDays)*400
	// The remainders can move the result by at most one year plus one cycle.
	const margin = 1 + 400
	if int64(year) < 1-margin-shift || int64(year) > lastDateYear+margin-shift {
		return Date{}
	}
	return DateFromTime(time.Date(int(int64(year)+shift), month%12, day%gregorianCycleDays, 0, 0, 0, 0, time.UTC))
}

// DateFromTime returns the calendar date in t's own location. Years outside
// 1–9999 return the zero Date.
func DateFromTime(t time.Time) Date {
	year, month, day := t.Date()
	if year < 1 || year > lastDateYear {
		return Date{}
	}
	return Date{year: uint16(year), month: uint8(month), day: uint8(day)}
}

// ParseDate parses an ISO 8601 date in YYYY-MM-DD form, with a year in 1–9999.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, err
	}
	d := DateFromTime(t)
	if d.IsZero() {
		return Date{}, fmt.Errorf("invalid date %q: year must be in 0001–9999", s)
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
// results outside years 1–9999 return the zero Date.
func (d Date) AddDays(n int) Date {
	if d.IsZero() || n <= -366*lastDateYear || n >= 366*lastDateYear {
		return Date{}
	}
	if n == 1 || n == -1 {
		return d.stepDay(n)
	}
	return dateFromEpochDays(d.epochDays() + n)
}

// epochDays returns the proleptic Gregorian day index for a non-zero Date
// (years 1–9999) using Howard Hinnant's civil-to-days algorithm shifted to
// 0000-03-01, without time.Duration overflow.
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
	return era*gregorianCycleDays + doe
}

// dateFromEpochDays converts a proleptic Gregorian day index produced by
// epochDays back to a Date, returning the zero Date outside years 1–9999.
func dateFromEpochDays(z int) Date {
	if z < firstEpochDay || z > lastEpochDay {
		return Date{}
	}
	era := z / gregorianCycleDays
	doe := z - era*gregorianCycleDays
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	day := doy - (153*mp+2)/5 + 1
	month := mp + 3
	if mp >= 10 {
		month = mp - 9
		y++
	}
	return Date{year: uint16(y), month: uint8(month), day: uint8(day)}
}

// stepDay advances or retreats a non-zero Date by exactly one day (+1 or -1)
// using pure integer calendar arithmetic. Returns the zero Date outside 1–9999.
func (d Date) stepDay(step int) Date {
	if d.IsZero() {
		return Date{}
	}
	if step > 0 {
		if d.day < daysInMonth(int(d.year), d.month) {
			return Date{year: d.year, month: d.month, day: d.day + 1}
		}
		if d.month < 12 {
			return Date{year: d.year, month: d.month + 1, day: 1}
		}
		if d.year == lastDateYear {
			return Date{}
		}
		return Date{year: d.year + 1, month: 1, day: 1}
	}
	if step < 0 {
		if d.day > 1 {
			return Date{year: d.year, month: d.month, day: d.day - 1}
		}
		if d.month > 1 {
			m := d.month - 1
			return Date{year: d.year, month: m, day: daysInMonth(int(d.year), m)}
		}
		if d.year == 1 {
			return Date{}
		}
		return Date{year: d.year - 1, month: 12, day: 31}
	}
	return d
}

// AddMonths returns the date n calendar months from d, clamping the day
// of the month to the target month's last day. The zero Date and results
// outside years 1–9999 return the zero Date.
func (d Date) AddMonths(n int) Date {
	if d.IsZero() || n <= -12*lastDateYear || n >= 12*lastDateYear {
		return Date{}
	}
	index := (d.Year()-1)*12 + int(d.Month()-1) + n
	if index < 0 || index >= 12*lastDateYear {
		return Date{}
	}
	year, month := index/12+1, time.Month(index%12+1)
	last := DateOf(year, month+1, 0).Day()
	return DateOf(year, month, min(d.Day(), last))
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
