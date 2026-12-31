// Package gregorian implements pure proleptic Gregorian calendar arithmetic,
// local midnight transition detection, and bounded range algorithms used by
// the calendar package.
package gregorian

import "time"

const (
	// LastDateYear is the maximum supported proleptic Gregorian year (ISO 8601).
	LastDateYear = 9999
	// FirstEpochDay is 0001-01-01 in EpochDays coordinates.
	FirstEpochDay = 306
	// LastEpochDay is 9999-12-31 in EpochDays coordinates.
	LastEpochDay = 3652364
	// CycleDays is the exact number of days in a 400-year Gregorian cycle (ADR-125).
	CycleDays = 146097
)

var monthDays = [13]uint8{0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

// IsLeapYear reports whether year is a leap year in the proleptic Gregorian calendar.
func IsLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

// DaysInMonth returns the number of days in month (1-12) of year.
func DaysInMonth(year int, month uint8) uint8 {
	if month < 1 || month > 12 {
		return 0
	}
	if month == 2 && IsLeapYear(year) {
		return 29
	}
	return monthDays[month]
}

// DateFromYMD normalizes year, month, and day like time.Date and returns the
// resulting Gregorian triple. If the normalized year falls outside 1..9999,
// ok is false.
func DateFromYMD(year int, month time.Month, day int) (y uint16, m, d uint8, ok bool) {
	// Move whole years and Gregorian cycles out of month and day before
	// time.Date converts days to seconds. Even at int64 extremes the two
	// quotients leave ample room to check the sum before adding year.
	shift := int64(month/12) + int64(day/CycleDays)*400
	const margin = 1 + 400
	if int64(year) < 1-margin-shift || int64(year) > LastDateYear+margin-shift {
		return 0, 0, 0, false
	}
	ry, rm, rd := time.Date(int(int64(year)+shift), month%12, day%CycleDays, 0, 0, 0, 0, time.UTC).Date()
	if ry < 1 || ry > LastDateYear {
		return 0, 0, 0, false
	}
	return uint16(ry), uint8(rm), uint8(rd), true
}

// EpochDays returns the proleptic Gregorian day index for a valid date (years
// 1..9999) using Howard Hinnant's civil-to-days algorithm shifted to 0000-03-01.
func EpochDays(year int, month, day uint8) int {
	y := year
	m := int(month)
	if m <= 2 {
		y--
	}
	era := y / 400
	yoe := y - era*400
	mShift := m + 9
	if m > 2 {
		mShift = m - 3
	}
	doy := (153*mShift+2)/5 + int(day) - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*CycleDays + doe
}

// DateFromEpochDays converts a day index produced by EpochDays back into a
// Gregorian triple. Out-of-range indices return ok=false.
func DateFromEpochDays(z int) (year uint16, month, day uint8, ok bool) {
	if z < FirstEpochDay || z > LastEpochDay {
		return 0, 0, 0, false
	}
	era := z / CycleDays
	doe := z - era*CycleDays
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d := doy - (153*mp+2)/5 + 1
	m := mp + 3
	if mp >= 10 {
		m = mp - 9
		y++
	}
	return uint16(y), uint8(m), uint8(d), true
}

// StepDay advances or retreats a valid Gregorian date by exactly one day
// (+1 or -1) using pure integer arithmetic. Returns ok=false outside 1..9999.
func StepDay(year uint16, month, day uint8, step int) (y uint16, m, d uint8, ok bool) {
	if year == 0 {
		return 0, 0, 0, false
	}
	if step > 0 {
		return stepDayForward(year, month, day)
	}
	if step < 0 {
		return stepDayBackward(year, month, day)
	}
	return year, month, day, true
}

func stepDayForward(year uint16, month, day uint8) (uint16, uint8, uint8, bool) {
	if day < DaysInMonth(int(year), month) {
		return year, month, day + 1, true
	}
	if month < 12 {
		return year, month + 1, 1, true
	}
	if year == LastDateYear {
		return 0, 0, 0, false
	}
	return year + 1, 1, 1, true
}

func stepDayBackward(year uint16, month, day uint8) (uint16, uint8, uint8, bool) {
	if day > 1 {
		return year, month, day - 1, true
	}
	if month > 1 {
		prev := month - 1
		return year, prev, DaysInMonth(int(year), prev), true
	}
	if year == 1 {
		return 0, 0, 0, false
	}
	return year - 1, 12, 31, true
}

// AddDays shifts a valid date by n calendar days. Results outside 1..9999
// return ok=false.
func AddDays(year uint16, month, day uint8, n int) (uint16, uint8, uint8, bool) {
	if year == 0 || n <= -366*LastDateYear || n >= 366*LastDateYear {
		return 0, 0, 0, false
	}
	if n == 1 || n == -1 {
		return StepDay(year, month, day, n)
	}
	return DateFromEpochDays(EpochDays(int(year), month, day) + n)
}

// AddMonths shifts a valid date by n calendar months, clamping the day of the
// month to the target month's last day. Results outside 1..9999 return ok=false.
func AddMonths(year uint16, month, day uint8, n int) (uint16, uint8, uint8, bool) {
	if year == 0 || n <= -12*LastDateYear || n >= 12*LastDateYear {
		return 0, 0, 0, false
	}
	index := (int(year)-1)*12 + int(month-1) + n
	if index < 0 || index >= 12*LastDateYear {
		return 0, 0, 0, false
	}
	targetYear := index/12 + 1
	targetMonth := uint8(index%12 + 1)
	last := DaysInMonth(targetYear, targetMonth)
	return uint16(targetYear), targetMonth, min(day, last), true
}

// NextMidnight finds the first instant after now at which the local calendar
// date in now.Location() changes. DST transitions may skip midnight or repeat
// the preceding day.
func NextMidnight(now time.Time) time.Time {
	year, month, day := now.Date()
	wall := time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	loc := now.Location()
	for at := now; ; {
		_, offset := at.Zone()
		midnight := wall.Add(-time.Duration(offset) * time.Second)
		_, end := at.ZoneBounds()
		if !end.IsZero() && !end.After(at) {
			// For extrapolated rules Go approximates some bounds with 365-day
			// years; advance to the next UTC year boundary when needed.
			end = time.Date(at.UTC().Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC).In(loc)
		}
		if end.IsZero() || midnight.Before(end) {
			return midnight.In(loc)
		}
		if y, m, d := end.Date(); y != year || m != month || d != day {
			return end
		}
		at = end
	}
}
