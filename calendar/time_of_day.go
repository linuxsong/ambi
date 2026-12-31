package calendar

import (
	"cmp"
	"fmt"
	"time"
)

// TimeOfDay is a wall-clock time without a date or time zone. The zero
// TimeOfDay means no time. Midnight is TimeOf(0, 0, 0).
type TimeOfDay struct {
	secondsPlusOne uint32
}

// TimeOf constructs a time from an hour in 0-23 and a minute and second
// in 0-59. An out-of-range component returns the zero TimeOfDay.
func TimeOf(hour, minute, second int) TimeOfDay {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 59 {
		return TimeOfDay{}
	}
	return TimeOfDay{secondsPlusOne: uint32(hour*3600 + minute*60 + second + 1)}
}

// TimeOfDayFromTime returns the wall-clock time in t's own location,
// rounded down to a second.
func TimeOfDayFromTime(t time.Time) TimeOfDay {
	return TimeOf(t.Clock())
}

// ParseTimeOfDay parses an ISO 8601 time in HH:MM or HH:MM:SS form.
func ParseTimeOfDay(s string) (TimeOfDay, error) {
	layout := "15:04"
	switch len(s) {
	case len(time.TimeOnly):
		layout = time.TimeOnly
	case len("15:04"):
	default:
		return TimeOfDay{}, fmt.Errorf("invalid time of day %q: expected HH:MM or HH:MM:SS", s)
	}
	if s[2] != ':' || (len(s) == len(time.TimeOnly) && s[5] != ':') {
		return TimeOfDay{}, fmt.Errorf("invalid time of day %q: expected HH:MM or HH:MM:SS", s)
	}
	parsed, err := time.Parse(layout, s)
	if err != nil {
		return TimeOfDay{}, err
	}
	return TimeOfDayFromTime(parsed), nil
}

// IsZero reports whether t represents no time.
func (t TimeOfDay) IsZero() bool { return t.secondsPlusOne == 0 }

func (t TimeOfDay) seconds() int { return max(0, int(t.secondsPlusOne)-1) }

// Hour returns the hour, or zero for the zero TimeOfDay.
func (t TimeOfDay) Hour() int { return t.seconds() / 3600 }

// Minute returns the minute, or zero for the zero TimeOfDay.
func (t TimeOfDay) Minute() int { return t.seconds() / 60 % 60 }

// Second returns the second, or zero for the zero TimeOfDay.
func (t TimeOfDay) Second() int { return t.seconds() % 60 }

// Compare returns -1 if t is earlier than u, 1 if t is later, or 0 if
// they are equal. The zero TimeOfDay sorts before every nonzero TimeOfDay.
func (t TimeOfDay) Compare(u TimeOfDay) int { return cmp.Compare(t.secondsPlusOne, u.secondsPlusOne) }

// On returns t on d in loc, normalized like time.Date when the clock
// changes. It returns the zero time.Time if t or d is zero.
func (t TimeOfDay) On(d Date, loc *time.Location) time.Time {
	if t.IsZero() || d.IsZero() {
		return time.Time{}
	}
	return time.Date(d.Year(), d.Month(), d.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
}

// String returns t as HH:MM:SS, or the empty string for the zero TimeOfDay.
func (t TimeOfDay) String() string {
	if t.IsZero() {
		return ""
	}
	hour, minute, second := byte(t.Hour()), byte(t.Minute()), byte(t.Second())
	text := [8]byte{
		'0' + hour/10, '0' + hour%10, ':',
		'0' + minute/10, '0' + minute%10, ':',
		'0' + second/10, '0' + second%10,
	}
	return string(text[:])
}
