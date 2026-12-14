package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

func TestDateRangeConstructionAndNormalization(t *testing.T) {
	jan1 := DateOf(2026, time.January, 1)
	jan10 := DateOf(2026, time.January, 10)
	feb29 := DateOf(2024, time.February, 29)
	mar1 := DateOf(2024, time.March, 1)

	if !(DateRange{}).IsZero() || (DateRange{}).String() != "" || (DateRange{}).Days() != 0 {
		t.Fatal("zero DateRange should be empty")
	}
	if r := DateRangeOf(jan1, Date{}); !r.IsZero() {
		t.Fatalf("DateRangeOf(jan1, zero) = %+v, want zero", r)
	}
	if r := DateRangeOf(Date{}, jan10); !r.IsZero() {
		t.Fatalf("DateRangeOf(zero, jan10) = %+v, want zero", r)
	}
	if r := DateRangeOf(jan10, jan1); r.Start != jan1 || r.End != jan10 || r.String() != "2026-01-01/2026-01-10" {
		t.Fatalf("DateRangeOf reversed = %+v (%q)", r, r.String())
	}
	if r := DateRangeOf(jan1, jan1); r.Days() != 1 || !r.Contains(jan1) || r.Contains(jan1.AddDays(1)) {
		t.Fatalf("single-day DateRange = %+v, days=%d", r, r.Days())
	}
	if r := DateRangeOf(feb29, mar1); r.Days() != 2 || !r.Contains(feb29) || !r.Contains(mar1) {
		t.Fatalf("leap transition range = %+v, days=%d", r, r.Days())
	}

	// Unnormalized literal values never panic and behave safely as empty/invalid.
	half := DateRange{Start: jan1}
	reversed := DateRange{Start: jan10, End: jan1}
	for _, bad := range []DateRange{half, {End: jan10}, reversed} {
		if bad.IsZero() {
			t.Fatalf("non-zero fields reported IsZero: %+v", bad)
		}
		if bad.Contains(jan1) || bad.Contains(jan10) || bad.Days() != 0 || bad.String() != "" {
			t.Fatalf("invalid literal %+v behaved as valid", bad)
		}
	}
	if n := reversed.normalized(); n != DateRangeOf(jan1, jan10) {
		t.Fatalf("reversed.normalized() = %+v", n)
	}
	if n := half.normalized(); !n.IsZero() {
		t.Fatalf("half.normalized() = %+v, want zero", n)
	}
}

func TestDateRangeDaysAcrossCenturiesAndEpochs(t *testing.T) {
	// Verify epochDays step consistency across leap years, century boundaries, and full 0001-9999 span.
	for _, start := range []Date{
		DateOf(1, time.January, 1),
		DateOf(1900, time.February, 27),
		DateOf(2000, time.February, 27),
		DateOf(2024, time.February, 28),
		DateOf(2100, time.February, 27),
		DateOf(9999, time.December, 25),
	} {
		for offset := range 10 {
			end := start.AddDays(offset)
			if end.IsZero() {
				continue
			}
			r := DateRangeOf(start, end)
			if got := r.Days(); got != offset+1 {
				t.Fatalf("DateRangeOf(%s, %s).Days() = %d, want %d", start, end, got, offset+1)
			}
			// Compare against time.Date delta (safe for 10-day span).
			want := int(end.In(time.UTC).Sub(start.In(time.UTC))/(24*time.Hour)) + 1
			if got := r.Days(); got != want {
				t.Fatalf("Days mismatch vs time.Sub for %s: %d != %d", r, got, want)
			}
		}
	}
	// Full 9999-year span must not overflow time.Duration.
	full := DateRangeOf(DateOf(1, time.January, 1), DateOf(9999, time.December, 31))
	if got := full.Days(); got != 3652059 {
		t.Fatalf("full 0001..9999 Days() = %d, want 3652059", got)
	}
}

func TestParseDateRangeAndDisplay(t *testing.T) {
	if got, err := ParseDateRange(""); err != nil || !got.IsZero() {
		t.Fatalf("ParseDateRange(\"\") = %+v, %v", got, err)
	}
	if got, err := ParseDateRange("2026-05-01/2026-05-10"); err != nil ||
		got.Start != DateOf(2026, time.May, 1) || got.End != DateOf(2026, time.May, 10) ||
		got.String() != "2026-05-01/2026-05-10" {
		t.Fatalf("ParseDateRange valid = %+v, %v", got, err)
	}
	for _, bad := range []string{
		"2026-05-01",
		"2026-05-10/2026-05-01", // reversed must fail
		"2026-05-01/",
		"/2026-05-10",
		"2026-05-01/2026-05-10/2026-05-12",
		"2026-02-30/2026-03-01",
		"2026-05-01 / 2026-05-10",
		"not-a-range",
	} {
		if got, err := ParseDateRange(bad); err == nil || !got.IsZero() {
			t.Errorf("ParseDateRange(%q) = %+v, %v, want error", bad, got, err)
		}
	}
	r := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 10))
	if got := r.formatDisplay(cldr.DateLocale("en-US")); got != "5/1/2026 – 5/10/2026" {
		t.Fatalf("en-US display = %q, want %q", got, "5/1/2026 – 5/10/2026")
	}
	if got := r.formatDisplay(cldr.DateLocale("de-DE")); got != "1.5.2026 – 10.5.2026" {
		t.Fatalf("de-DE display = %q, want %q", got, "1.5.2026 – 10.5.2026")
	}
}
