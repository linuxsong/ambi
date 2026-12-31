package calendar_test

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar"
)

func TestDateValueType(t *testing.T) {
	t.Parallel()

	var zero calendar.Date
	if !zero.IsZero() || zero.Year() != 0 || zero.Month() != 0 || zero.Day() != 0 || zero.String() != "" {
		t.Fatalf("unexpected zero Date: %+v %q", zero, zero.String())
	}
	if zero.Weekday() != time.Monday {
		t.Fatalf("zero Date weekday = %v, want Monday", zero.Weekday())
	}
	if !zero.In(time.UTC).IsZero() || !zero.AddDays(1).IsZero() || !zero.AddMonths(1).IsZero() {
		t.Fatal("operations on zero Date must remain zero")
	}

	d := calendar.DateOf(2026, time.January, 32)
	if d.String() != "2026-02-01" {
		t.Fatalf("normalized DateOf = %q, want 2026-02-01", d.String())
	}
	if !calendar.DateOf(0, time.December, 31).IsZero() || !calendar.DateOf(10000, time.January, 1).IsZero() {
		t.Fatal("out-of-range years must return zero Date")
	}
	if !calendar.DateOf(math.MaxInt, time.January, 1).IsZero() {
		t.Fatal("overflow DateOf must return zero Date")
	}

	// DateFromTime respects t's own location instead of converting to UTC.
	west := time.FixedZone("UTC-5", -5*3600)
	instant := time.Date(2026, time.December, 30, 22, 0, 0, 0, west)
	if got := calendar.DateFromTime(instant).String(); got != "2026-12-30" {
		t.Fatalf("DateFromTime(west) = %q, want 2026-12-30", got)
	}
	if !calendar.DateFromTime(time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		t.Fatal("year 0 time must produce zero Date")
	}

	parsed, err := calendar.ParseDate("2026-12-30")
	if err != nil || parsed.Year() != 2026 || parsed.Month() != time.December || parsed.Day() != 30 {
		t.Fatalf("ParseDate = (%v, %v)", parsed, err)
	}
	if _, err := calendar.ParseDate("0000-01-01"); err == nil {
		t.Fatal("expected year 0000 to fail ParseDate")
	}
	if _, err := calendar.ParseDate("not-a-date"); err == nil {
		t.Fatal("expected malformed string to fail ParseDate")
	}

	jan31 := calendar.DateOf(2024, time.January, 31)
	if got := jan31.AddMonths(1).String(); got != "2024-02-29" {
		t.Fatalf("AddMonths leap = %q, want 2024-02-29", got)
	}
	if got := jan31.AddDays(1).String(); got != "2024-02-01" {
		t.Fatalf("AddDays(1) = %q, want 2024-02-01", got)
	}
	same := calendar.DateOf(d.Year(), d.Month(), d.Day())
	if zero.Compare(d) >= 0 || d.Compare(zero) <= 0 || d.Compare(same) != 0 {
		t.Fatal("Date.Compare ordering mismatch")
	}
	if got := d.In(west); got.Hour() != 0 || got.Location() != west {
		t.Fatalf("Date.In = %v", got)
	}
}

func TestDateRangeValueType(t *testing.T) {
	t.Parallel()

	d1 := calendar.DateOf(2026, time.May, 1)
	d2 := calendar.DateOf(2026, time.May, 10)
	var zero calendar.DateRange
	if !zero.IsZero() || zero.Days() != 0 || zero.String() != "" || zero.Contains(d1) {
		t.Fatal("zero DateRange invariants failed")
	}
	if !calendar.DateRangeOf(calendar.Date{}, d1).IsZero() {
		t.Fatal("half-zero DateRangeOf must return zero DateRange")
	}
	r := calendar.DateRangeOf(d2, d1)
	if r.Start != d1 || r.End != d2 || r.Days() != 10 || r.String() != "2026-05-01/2026-05-10" {
		t.Fatalf("DateRangeOf reversed = %+v days=%d str=%q", r, r.Days(), r.String())
	}
	if !r.Contains(d1) || !r.Contains(d2) || r.Contains(d2.AddDays(1)) || r.Contains(calendar.Date{}) {
		t.Fatal("DateRange.Contains mismatch")
	}
	if got, err := calendar.ParseDateRange(""); err != nil || !got.IsZero() {
		t.Fatalf("ParseDateRange empty = (%v, %v)", got, err)
	}
	if got, err := calendar.ParseDateRange("2026-05-01/2026-05-10"); err != nil || got != r {
		t.Fatalf("ParseDateRange = (%v, %v)", got, err)
	}
	for _, bad := range []string{
		"2026-05-01",
		"2026-05-01/2026-05-02/2026-05-03",
		"bad/2026-05-02",
		"2026-05-01/bad",
		"2026-05-10/2026-05-01",
	} {
		if _, err := calendar.ParseDateRange(bad); err == nil {
			t.Fatalf("expected %q to fail ParseDateRange", bad)
		}
	}
}

func TestTimeOfDayValueType(t *testing.T) {
	t.Parallel()

	var zero calendar.TimeOfDay
	midnight := calendar.TimeOf(0, 0, 0)
	if !zero.IsZero() || zero.String() != "" || midnight.IsZero() || midnight.String() != "00:00:00" {
		t.Fatalf("zero/midnight invariant failed: zero=%v midnight=%v", zero.String(), midnight.String())
	}
	if !calendar.TimeOf(-1, 0, 0).IsZero() || !calendar.TimeOf(24, 0, 0).IsZero() || !calendar.TimeOf(0, 60, 0).IsZero() || !calendar.TimeOf(0, 0, 60).IsZero() {
		t.Fatal("out-of-range TimeOf must return zero TimeOfDay")
	}
	if zero.Compare(midnight) >= 0 || midnight.Compare(calendar.TimeOf(0, 0, 1)) >= 0 {
		t.Fatal("TimeOfDay.Compare ordering mismatch")
	}
	tm, err := calendar.ParseTimeOfDay("14:30")
	if err != nil || tm.Hour() != 14 || tm.Minute() != 30 || tm.Second() != 0 {
		t.Fatalf("ParseTimeOfDay(HH:MM) = (%v, %v)", tm, err)
	}
	tm, err = calendar.ParseTimeOfDay("14:30:45")
	if err != nil || tm.String() != "14:30:45" {
		t.Fatalf("ParseTimeOfDay(HH:MM:SS) = (%v, %v)", tm, err)
	}
	for _, bad := range []string{"", "1:02", "14-30", "14:30-45", "25:00", "14:60:00"} {
		if _, err := calendar.ParseTimeOfDay(bad); err == nil {
			t.Fatalf("expected %q to fail ParseTimeOfDay", bad)
		}
	}
	d := calendar.DateOf(2026, time.December, 30)
	if !zero.On(d, time.UTC).IsZero() || !tm.On(calendar.Date{}, time.UTC).IsZero() {
		t.Fatal("On with zero operand must return zero time.Time")
	}
	if got := tm.On(d, time.UTC); got != time.Date(2026, 12, 30, 14, 30, 45, 0, time.UTC) {
		t.Fatalf("TimeOfDay.On = %v", got)
	}
}
