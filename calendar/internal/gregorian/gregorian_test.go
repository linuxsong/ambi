package gregorian_test

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/gregorian"
)

func mustEpoch(t *testing.T, y int, m time.Month, d int) int {
	t.Helper()
	ry, rm, rd, ok := gregorian.DateFromYMD(y, m, d)
	if !ok {
		t.Fatalf("DateFromYMD(%d, %v, %d) failed", y, m, d)
	}
	return gregorian.EpochDays(int(ry), rm, rd)
}

func TestGregorianDateArithmetic(t *testing.T) {
	t.Parallel()

	if !gregorian.IsLeapYear(2000) || gregorian.IsLeapYear(1900) || !gregorian.IsLeapYear(2024) || gregorian.IsLeapYear(2026) {
		t.Fatal("IsLeapYear returned unexpected result")
	}
	if got := gregorian.DaysInMonth(2024, 2); got != 29 {
		t.Fatalf("DaysInMonth(2024, 2) = %d, want 29", got)
	}
	if got := gregorian.DaysInMonth(2026, 2); got != 28 {
		t.Fatalf("DaysInMonth(2026, 2) = %d, want 28", got)
	}
	if got := gregorian.DaysInMonth(2026, 0); got != 0 {
		t.Fatalf("DaysInMonth(2026, 0) = %d, want 0", got)
	}
	if got := gregorian.DaysInMonth(2026, 13); got != 0 {
		t.Fatalf("DaysInMonth(2026, 13) = %d, want 0", got)
	}

	// Extreme int64 inputs must return ok=false rather than overflowing.
	if _, _, _, ok := gregorian.DateFromYMD(math.MaxInt, time.January, 1); ok {
		t.Fatal("expected MaxInt year to be rejected")
	}
	if _, _, _, ok := gregorian.DateFromYMD(2026, time.January, math.MinInt); ok {
		t.Fatal("expected MinInt day to be rejected")
	}
	if _, _, _, ok := gregorian.DateFromEpochDays(gregorian.FirstEpochDay - 1); ok {
		t.Fatal("expected day before 0001-01-01 to be rejected")
	}
	if _, _, _, ok := gregorian.DateFromEpochDays(gregorian.LastEpochDay + 1); ok {
		t.Fatal("expected day after 9999-12-31 to be rejected")
	}
	if _, _, _, ok := gregorian.StepDay(0, 1, 1, 1); ok {
		t.Fatal("expected zero year StepDay to fail")
	}
	if y, m, d, ok := gregorian.StepDay(2026, 6, 15, 0); !ok || y != 2026 || m != 6 || d != 15 {
		t.Fatalf("StepDay(0) = (%d,%d,%d,%v)", y, m, d, ok)
	}
	if _, _, _, ok := gregorian.StepDay(9999, 12, 31, 1); ok {
		t.Fatal("expected overflow after 9999-12-31")
	}
	if _, _, _, ok := gregorian.StepDay(1, 1, 1, -1); ok {
		t.Fatal("expected underflow before 0001-01-01")
	}
	if y, m, d, ok := gregorian.StepDay(2024, 3, 1, -1); !ok || y != 2024 || m != 2 || d != 29 {
		t.Fatalf("StepDay leap back = (%d,%d,%d,%v)", y, m, d, ok)
	}
	if y, m, d, ok := gregorian.StepDay(2025, 1, 1, -1); !ok || y != 2024 || m != 12 || d != 31 {
		t.Fatalf("StepDay year back = (%d,%d,%d,%v)", y, m, d, ok)
	}
	if y, m, d, ok := gregorian.AddDays(2024, 12, 31, 1); !ok || y != 2025 || m != 1 || d != 1 {
		t.Fatalf("AddDays year fwd = (%d,%d,%d,%v)", y, m, d, ok)
	}
	if y, m, d, ok := gregorian.AddMonths(2024, 1, 31, 1); !ok || y != 2024 || m != 2 || d != 29 {
		t.Fatalf("AddMonths leap clamp = (%d,%d,%d,%v)", y, m, d, ok)
	}
}

func TestNextMidnightTransitions(t *testing.T) {
	t.Parallel()

	// Standard UTC midnight crossing.
	u := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
	if got, want := gregorian.NextMidnight(u), time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("UTC NextMidnight = %v, want %v", got, want)
	}

	// America/Sao_Paulo historically skipped 00:00 (2018-11-04 00:00 jumped to 01:00).
	sp, err := time.LoadLocation("America/Sao_Paulo")
	if err == nil {
		before := time.Date(2018, time.November, 3, 22, 0, 0, 0, sp)
		next := gregorian.NextMidnight(before)
		y, m, d := next.Date()
		if y != 2018 || m != time.November || d != 4 || !next.After(before) {
			t.Fatalf("Sao Paulo skip midnight = %v", next)
		}
	}

	// America/New_York fall-back (2026-11-01 repeats 01:00-02:00).
	ny, err := time.LoadLocation("America/New_York")
	if err == nil {
		evening := time.Date(2026, time.October, 31, 20, 0, 0, 0, ny)
		next := gregorian.NextMidnight(evening)
		y, m, d := next.Date()
		if y != 2026 || m != time.November || d != 1 || next.Hour() != 0 {
			t.Fatalf("New York fall-back midnight = %v", next)
		}
	}
}

func TestADR125YearBounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		minYear  int
		maxYear  int
		included []int
		want     gregorian.YearBounds
	}{
		{name: "default", want: gregorian.YearBounds{Min: 1900, Max: 2100}},
		{name: "default_includes_outside", included: []int{1850, 2150}, want: gregorian.YearBounds{Min: 1850, Max: 2150}},
		{name: "min_above_default_shifts_max", minYear: 2200, want: gregorian.YearBounds{Min: 2200, Max: 2300}},
		{name: "min_near_9999_clamps_max", minYear: 9950, want: gregorian.YearBounds{Min: 9950, Max: 9999}},
		{name: "max_below_default_shifts_min", maxYear: 1850, want: gregorian.YearBounds{Min: 1750, Max: 1850}},
		{name: "max_near_1_clamps_min", maxYear: 50, want: gregorian.YearBounds{Min: 1, Max: 50}},
		{name: "both_explicit", minYear: 2020, maxYear: 2030, included: []int{1999, 2050}, want: gregorian.YearBounds{Min: 2020, Max: 2030}},
		{name: "both_explicit_inverted", minYear: 2030, maxYear: 2020, want: gregorian.YearBounds{Min: 2030, Max: 2020}},
		{name: "single_max_ignores_above_max_included", maxYear: 2050, included: []int{0, 2099, 1800}, want: gregorian.YearBounds{Min: 1800, Max: 2050}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := gregorian.ResolveYearBounds(tc.minYear, tc.maxYear, tc.included...)
			if got != tc.want {
				t.Fatalf("ResolveYearBounds = %+v, want %+v", got, tc.want)
			}
			if tc.minYear > tc.maxYear && tc.maxYear > 0 && got.Len() != 0 {
				t.Fatalf("inverted Len() = %d, want 0", got.Len())
			}
		})
	}
}

func TestADR125BisectUnavailableRangeMax22Calls(t *testing.T) {
	t.Parallel()

	start := gregorian.FirstEpochDay
	end := gregorian.LastEpochDay
	blockFwd := mustEpoch(t, 5432, time.July, 19)
	blockBwd := mustEpoch(t, 1234, time.March, 5)

	calls := 0
	rules := gregorian.RangeRules{
		UnavailableRange: func(lo, hi int) bool {
			calls++
			return lo <= blockFwd && blockFwd <= hi
		},
	}
	limit, blocked := rules.BisectUnavailableRange(start, end)
	if !blocked || limit != blockFwd-1 {
		t.Fatalf("forward bisect = (%d, %v), want (%d, true)", limit, blocked, blockFwd-1)
	}
	if calls > 23 {
		t.Fatalf("forward bisect used %d calls, want <= 23 (1 full check + <= 22 bisection probes)", calls)
	}

	calls = 0
	rules.UnavailableRange = func(lo, hi int) bool {
		calls++
		return lo <= blockBwd && blockBwd <= hi
	}
	limit, blocked = rules.BisectUnavailableRange(end, start)
	if !blocked || limit != blockBwd+1 {
		t.Fatalf("backward bisect = (%d, %v), want (%d, true)", limit, blocked, blockBwd+1)
	}
	if calls > 23 {
		t.Fatalf("backward bisect used %d calls, want <= 23 (1 full check + <= 22 bisection probes)", calls)
	}

	// Unblocked full range: 1 call for Selectable(anchor) + 1 full-range check when Unavailable is nil.
	calls = 0
	rules.UnavailableRange = func(_, _ int) bool { calls++; return false }
	limit, blocked = rules.ContiguousRange(start, end)
	if blocked || limit != end || calls != 2 {
		t.Fatalf("unblocked range = (%d, %v, calls=%d), want (%d, false, 2)", limit, blocked, calls, end)
	}
	// With Unavailable handling single-day endpoints, full clear span takes strictly 1 UnavailableRange call.
	calls = 0
	rules.Unavailable = func(int) bool { return false }
	limit, blocked = rules.ContiguousRange(start, end)
	if blocked || limit != end || calls != 1 {
		t.Fatalf("unblocked range with day predicate = (%d, %v, calls=%d), want (%d, false, 1)", limit, blocked, calls, end)
	}
	rules.Unavailable = nil

	// MaxSpan caps binary search range.
	calls = 0
	rules.MaxSpan = 10
	rules.UnavailableRange = func(lo, hi int) bool {
		calls++
		return lo <= start+5 && start+5 <= hi
	}
	limit, blocked = rules.BisectUnavailableRange(start, start+50)
	if !blocked || limit != start+4 {
		t.Fatalf("MaxSpan bisect = (%d, %v), want (%d, true)", limit, blocked, start+4)
	}
}

func TestADR125FourHundredYearCapAndAnchorCache(t *testing.T) {
	t.Parallel()

	start := mustEpoch(t, 2000, time.January, 1)
	exactCapEnd := start + gregorian.CycleDays - 1
	overCapEnd := start + gregorian.CycleDays

	calls := 0
	rules := gregorian.RangeRules{
		Unavailable: func(int) bool {
			calls++
			return false
		},
	}
	if rules.ExceedsUnboundedScanCap(start, exactCapEnd) {
		t.Fatal("exact 400-year cycle (146,097 days) must not exceed cap")
	}
	if !rules.ExceedsUnboundedScanCap(start, overCapEnd) {
		t.Fatal("400-year + 1 day (146,098 days) must exceed cap")
	}
	if !rules.AllowsRange(start, exactCapEnd) {
		t.Fatal("exact 146,097-day range should be allowed")
	}
	if rules.AllowsRange(start, overCapEnd) {
		t.Fatal("146,098-day range should be rejected without MaxSpan or UnavailableRange")
	}

	// ContiguousRangeWithCache stops at CycleDays-1 and serves repeated hovers in O(1).
	calls = 0
	limit, blocked, cache := rules.ContiguousRangeWithCache(start, overCapEnd, gregorian.ScanCache{}, 1, true)
	if !blocked || limit != exactCapEnd {
		t.Fatalf("capped scan = (%d, %v), want (%d, true)", limit, blocked, exactCapEnd)
	}
	firstCalls := calls
	// Cached capped hover checks only the anchor once (O(1)) instead of rescanning.
	calls = 0
	limit, blocked, _ = rules.ContiguousRangeWithCache(start, overCapEnd+100, cache, 1, true)
	if !blocked || limit != exactCapEnd || calls != 1 {
		t.Fatalf("cached capped hover = (%d, %v, calls=%d), want (%d, true, 1)", limit, blocked, calls, exactCapEnd)
	}
	// First scan checks anchor (1) plus CycleDays-1 forward days = CycleDays.
	if firstCalls != gregorian.CycleDays {
		t.Fatalf("first capped scan calls = %d, want %d", firstCalls, gregorian.CycleDays)
	}

	// Blocking day cache hits in O(1) and invalidates when predicate flips.
	blockDay := start + 5
	blockedFlag := true
	calls = 0
	rules.Unavailable = func(day int) bool {
		calls++
		return blockedFlag && day == blockDay
	}
	limit, blocked, cache = rules.ContiguousRangeWithCache(start, start+20, gregorian.ScanCache{}, 2, true)
	if !blocked || limit != blockDay-1 {
		t.Fatalf("blocked scan = (%d, %v), want (%d, true)", limit, blocked, blockDay-1)
	}
	// Cached blocked re-hover checks only anchor (1) and cached BlockedAt (1) = 2 calls.
	calls = 0
	limit, blocked, cache = rules.ContiguousRangeWithCache(start, start+30, cache, 2, true)
	if !blocked || limit != blockDay-1 || calls != 2 {
		t.Fatalf("cached blocked re-hover = (%d, %v, calls=%d), want (%d, true, 2)", limit, blocked, calls, blockDay-1)
	}
	// Same-day anchor == target preserves matching cache.
	limit, blocked, kept := rules.ContiguousRangeWithCache(start, start, cache, 2, true)
	if blocked || limit != start || kept.Anchor != start {
		t.Fatalf("anchor==target cache keep failed: limit=%d blocked=%v kept=%+v", limit, blocked, kept)
	}
	// Once blockDay becomes selectable, cache invalidates and advances.
	blockedFlag = false
	limit, blocked, _ = rules.ContiguousRangeWithCache(start, start+10, cache, 2, true)
	if blocked || limit != start+10 {
		t.Fatalf("unblocked after flip = (%d, %v), want (%d, false)", limit, blocked, start+10)
	}
}

func TestADR125EntryDayAndViewMonthHelpers(t *testing.T) {
	t.Parallel()

	minD := mustEpoch(t, 2026, time.May, 1)
	maxD := mustEpoch(t, 2026, time.May, 10)
	requested := mustEpoch(t, 2026, time.April, 20)

	// EntryDay skips unavailable days up to EntryScanLimit.
	got := gregorian.EntryDay(requested, minD, maxD, func(day int) bool {
		return day < minD+3
	})
	if got != minD+3 {
		t.Fatalf("EntryDay = %d, want %d", got, minD+3)
	}

	// If every day within EntryScanLimit is unavailable, return the clamped boundary.
	got = gregorian.EntryDay(requested, minD, 0, func(int) bool { return true })
	if got != minD {
		t.Fatalf("EntryDay all unavailable = %d, want %d", got, minD)
	}

	// ClampRangeViewMonth ensures visibleMonths remain inside [minD, maxD].
	dec2026 := mustEpoch(t, 2026, time.December, 1)
	may2026 := mustEpoch(t, 2026, time.May, 1)
	view := gregorian.ClampRangeViewMonth(dec2026, minD, maxD, 2)
	if view != may2026 {
		t.Fatalf("ClampRangeViewMonth = %d, want %d", view, may2026)
	}
	// When minDay sits in 9999-12, multi-month cap keeps 9999-11..9999-12 valid.
	dec9999 := mustEpoch(t, 9999, time.December, 1)
	nov9999 := mustEpoch(t, 9999, time.November, 1)
	if got := gregorian.ClampRangeViewMonth(dec9999, dec9999, 0, 2); got != nov9999 {
		t.Fatalf("ClampRangeViewMonth 9999-12 (2m) = %d, want 9999-11 (%d)", got, nov9999)
	}
	// FitsDay rejects days outside 0001-01-01..9999-12-31.
	if gregorian.FitsDay(gregorian.FirstEpochDay-1, 0, 0) || gregorian.FitsDay(gregorian.LastEpochDay+1, 0, 0) || gregorian.FitsDay(0, 0, 0) {
		t.Fatal("FitsDay must reject out-of-range epoch days")
	}
	// MonthDiff handles forward, reverse (no uint8 underflow), and cross-year spans.
	if diff := gregorian.MonthDiff(mustEpoch(t, 2026, time.January, 15), mustEpoch(t, 2027, time.March, 1)); diff != 14 {
		t.Fatalf("MonthDiff forward = %d, want 14", diff)
	}
	if diff := gregorian.MonthDiff(mustEpoch(t, 2026, time.March, 1), mustEpoch(t, 2026, time.January, 1)); diff != -2 {
		t.Fatalf("MonthDiff reverse = %d, want -2", diff)
	}
	if diff := gregorian.MonthDiff(mustEpoch(t, 2026, time.December, 31), mustEpoch(t, 2027, time.January, 1)); diff != 1 {
		t.Fatalf("MonthDiff cross-year fwd = %d, want 1", diff)
	}
	if diff := gregorian.MonthDiff(mustEpoch(t, 2027, time.January, 1), mustEpoch(t, 2026, time.December, 31)); diff != -1 {
		t.Fatalf("MonthDiff cross-year rev = %d, want -1", diff)
	}
	nc := gregorian.RangeRules{AllowNonContiguous: true, Unavailable: func(int) bool { return true }}
	if !nc.SpanAllowed(minD, maxD) {
		t.Fatal("SpanAllowed should return true for valid bounds")
	}
}
