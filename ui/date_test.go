package ui

import (
	"math"
	"testing"
	"time"
)

func TestDateConstruction(t *testing.T) {
	for _, tt := range []struct {
		year  int
		month time.Month
		day   int
		want  string
	}{
		{1, time.January, 1, "0001-01-01"},
		{2024, time.January, 32, "2024-02-01"},
		{2024, time.March, 0, "2024-02-29"},
		{2023, 13, 1, "2024-01-01"},
		{0, time.December, 32, "0001-01-01"},
		{10000, time.January, 0, "9999-12-31"},
		{1 - 400, time.January, 146097 + 1, "0001-01-01"},
		{10000 + 400, time.January, -146097, "9999-12-31"},
		{1 - math.MaxInt/12, time.Month(math.MaxInt), 1, "0001-07-01"},
		{2 - math.MinInt/12, time.Month(math.MinInt), 1, "0001-04-01"},
		{1, time.January, 0, ""},
		{9999, time.December, 32, ""},
	} {
		d := DateOf(tt.year, tt.month, tt.day)
		if got := d.String(); got != tt.want {
			t.Errorf("DateOf(%d, %d, %d) = %q, want %q", tt.year, tt.month, tt.day, got, tt.want)
		}
		if tt.want == "" {
			if !d.IsZero() || !d.In(time.UTC).IsZero() {
				t.Errorf("out-of-range date is not zero: %+v", d)
			}
		} else if parsed, err := ParseDate(tt.want); err != nil || parsed != d {
			t.Errorf("ParseDate(%q) = %v, %v, want %v", tt.want, parsed, err, d)
		}
	}
	for _, s := range []string{"", "2024-2-29", "24-02-29", "2024-02-29Z", "2023-02-29", "2024-00-01", "2024-01-00", "0000-01-01", "10000-01-01"} {
		if got, err := ParseDate(s); err == nil || !got.IsZero() {
			t.Errorf("ParseDate(%q) = %v, %v, want zero and an error", s, got, err)
		}
	}
}

func TestDateOfExtremeArguments(t *testing.T) {
	for _, n := range []int{math.MaxInt, math.MinInt} {
		for _, d := range []Date{
			DateOf(n, time.March, 1), DateOf(2024, time.Month(n), 1), DateOf(2024, time.March, n),
			DateOf(n, time.Month(n), n), DateOf(n, time.Month(^n), ^n), DateOf(n, time.Month(n), ^n),
		} {
			if !d.IsZero() {
				t.Errorf("extreme input %d normalized to %s", n, d)
			}
		}
	}
	if period := int64(1) << 57; math.MaxInt >= period {
		for _, delta := range []int{int(period), -int(period)} {
			if d := DateOf(2024, time.March, 1+delta); !d.IsZero() {
				t.Errorf("day offset %d wrapped to %s", delta, d)
			}
		}
	}
}

func TestDateArithmetic(t *testing.T) {
	jan := DateOf(2024, time.January, 31)
	feb := DateOf(2024, time.February, 29)
	if got := jan.AddMonths(1); got != feb {
		t.Errorf("January 31 + one month = %v, want %v", got, feb)
	}
	if got := jan.AddMonths(13); got != DateOf(2025, time.February, 28) {
		t.Errorf("January 31 + 13 months = %v, want 2025-02-28", got)
	}
	if got := DateOf(2024, time.March, 31).AddMonths(-1); got != feb {
		t.Errorf("March 31 - one month = %v, want %v", got, feb)
	}
	if got := jan.AddDays(29); got != feb || got.Weekday() != time.Thursday {
		t.Errorf("January 31 + 29 days = %v (%v), want %v (Thursday)", got, got.Weekday(), feb)
	}
	if jan.Compare(feb) != -1 || feb.Compare(jan) != 1 || feb.Compare(feb) != 0 || (Date{}).Compare(jan) != -1 {
		t.Error("date comparison did not follow chronological order")
	}
	first := DateOf(1, time.January, 1)
	last := DateOf(9999, time.December, 31)
	for _, d := range []Date{
		first.AddDays(-1), last.AddDays(1), first.AddMonths(-1), last.AddMonths(1),
		jan.AddDays(math.MaxInt), jan.AddDays(math.MinInt), jan.AddMonths(math.MaxInt), jan.AddMonths(math.MinInt),
		(Date{}).AddDays(1), (Date{}).AddMonths(1),
	} {
		if !d.IsZero() {
			t.Errorf("out-of-range arithmetic = %v, want zero", d)
		}
	}
}

func TestDateTimeZones(t *testing.T) {
	timestamp := time.Date(2024, time.February, 29, 23, 45, 0, 0, time.UTC)
	for _, tt := range []struct {
		zone  *time.Location
		month time.Month
		day   int
	}{
		{time.FixedZone("west", -8*3600), time.February, 29},
		{time.FixedZone("east", 9*3600), time.March, 1},
	} {
		want := DateOf(2024, tt.month, tt.day)
		got := DateFromTime(timestamp.In(tt.zone))
		if got != want || !got.In(tt.zone).Equal(time.Date(2024, tt.month, tt.day, 0, 0, 0, 0, tt.zone)) {
			t.Errorf("DateFromTime in %v = %v, start = %v, want %v", tt.zone, got, got.In(tt.zone), want)
		}
	}
	zone, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	dst := DateOf(2018, time.November, 4)
	want := time.Date(2018, time.November, 4, 0, 0, 0, 0, zone)
	if got := dst.In(zone); !got.Equal(want) || got.Location() != zone {
		t.Errorf("date on skipped midnight = %v, want time.Date result %v", got, want)
	}
}

func TestDatePureIntegerCalendarRoundTrip(t *testing.T) {
	first := DateOf(1, time.January, 1)
	last := DateOf(lastDateYear, time.December, 31)
	if got := first.epochDays(); got != firstEpochDay {
		t.Fatalf("firstEpochDay = %d, want %d", got, firstEpochDay)
	}
	if got := last.epochDays(); got != lastEpochDay {
		t.Fatalf("lastEpochDay = %d, want %d", got, lastEpochDay)
	}
	if !first.stepDay(-1).IsZero() || !last.stepDay(1).IsZero() || !(Date{}).stepDay(1).IsZero() || !(Date{}).stepDay(-1).IsZero() {
		t.Fatal("stepDay out-of-range did not return zero Date")
	}
	if first.stepDay(0) != first || !dateFromEpochDays(firstEpochDay-1).IsZero() || !dateFromEpochDays(lastEpochDay+1).IsZero() {
		t.Fatal("dateFromEpochDays or zero-step boundary mismatch")
	}
	d := first
	for z := firstEpochDay; z <= lastEpochDay; z++ {
		if d.epochDays() != z {
			t.Fatalf("epochDays(%s) = %d, want %d", d, d.epochDays(), z)
		}
		if got := dateFromEpochDays(z); got != d {
			t.Fatalf("dateFromEpochDays(%d) = %s, want %s", z, got, d)
		}
		if z < lastEpochDay {
			next := d.stepDay(1)
			if back := next.stepDay(-1); back != d {
				t.Fatalf("stepDay round-trip failed at %s -> %s -> %s", d, next, back)
			}
			d = next
		}
	}
	if d != last {
		t.Fatalf("final stepped date = %s, want %s", d, last)
	}
	// Verify calendarEntryDay stops after calendarEntryScanLimit when all days are unavailable.
	calls := 0
	got := calendarEntryDay(&windowRuntime{}, "entry",
		DateOf(100, time.January, 1),
		DateOf(1000, time.January, 1),
		DateOf(lastDateYear, time.December, 31),
		func(Date) bool {
			calls++
			return true
		},
	)
	if calls != calendarEntryScanLimit || got != DateOf(1000, time.January, 1) {
		t.Fatalf("calendarEntryDay cap: calls=%d got=%s, want %d / 1000-01-01", calls, got, calendarEntryScanLimit)
	}
}
