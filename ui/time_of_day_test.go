package ui

import (
	"testing"
	"time"
)

func TestTimeOfDayConstruction(t *testing.T) {
	empty, midnight := TimeOfDay{}, TimeOf(0, 0, 0)
	if !empty.IsZero() || empty.String() != "" || midnight.IsZero() || midnight.String() != "00:00:00" ||
		empty.Compare(midnight) >= 0 || midnight.Compare(empty) <= 0 || midnight.Compare(midnight) != 0 {
		t.Fatal("empty and midnight must be distinct")
	}
	for _, parts := range [][3]int{{-1, 0, 0}, {24, 0, 0}, {0, -1, 0}, {0, 60, 0}, {0, 0, -1}, {0, 0, 60}} {
		if got := TimeOf(parts[0], parts[1], parts[2]); !got.IsZero() {
			t.Errorf("TimeOf%v = %v, want zero", parts, got)
		}
	}
}

func TestTimeOfDayParsing(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  TimeOfDay
	}{
		{"00:00", TimeOf(0, 0, 0)},
		{"00:00:00", TimeOf(0, 0, 0)},
		{"08:09", TimeOf(8, 9, 0)},
		{"13:27:09", TimeOf(13, 27, 9)},
		{"23:59:59", TimeOf(23, 59, 59)},
	} {
		got, err := ParseTimeOfDay(tt.input)
		if err != nil || got != tt.want {
			t.Errorf("ParseTimeOfDay(%q) = %v, %v, want %v", tt.input, got, err, tt.want)
		}
		if roundTrip, err := ParseTimeOfDay(got.String()); err != nil || roundTrip != got {
			t.Errorf("round trip for %q = %v, %v", tt.input, roundTrip, err)
		}
	}
	for _, input := range []string{"", "7:05", "07:5", "07:05:3", "07:05:003", "07:05:03.2", "07:05Z", "07:05:03Z", "24:00", "09:60", "00:00:60"} {
		if got, err := ParseTimeOfDay(input); err == nil || !got.IsZero() {
			t.Errorf("ParseTimeOfDay(%q) = %v, %v, want zero and an error", input, got, err)
		}
	}
}

func TestTimeOfDayOnDate(t *testing.T) {
	loc := time.FixedZone("east", 9*3600)
	instant := time.Date(2026, time.November, 26, 15, 12, 34, 567, time.UTC).In(loc)
	wall := TimeOfDayFromTime(instant)
	if wall.Hour() != 0 || wall.Minute() != 12 || wall.Second() != 34 ||
		!wall.On(DateFromTime(instant), loc).Equal(instant.Truncate(time.Second)) ||
		!wall.On(Date{}, loc).IsZero() || !(TimeOfDay{}).On(DateFromTime(instant), loc).IsZero() {
		t.Fatalf("wall-clock conversion returned %v", wall)
	}
}
