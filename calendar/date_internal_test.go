package calendar

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestDateFieldInternalEvaluationAndFormatting(t *testing.T) {
	t.Parallel()

	dates := cldr.DateLocale("en-US")
	cfg := segmentConfig{
		dates:  dates,
		tokens: dateformat.ParseSegmentPattern(dates.Pattern(cldr.NumericDate)),
	}
	str := DefaultStrings()
	strData := NewStrings(str).resolved()

	// 1. Empty sentinel bypasses inverted Min > Max and never calls Unavailable.
	unavailCalls := 0
	unavail := func(Date) bool {
		unavailCalls++
		return true
	}
	ev := evaluateDateDraft(cfg, segmentFieldState{}, DateOf(2026, time.December, 31), DateOf(2026, time.January, 1), unavail, true)
	if ev.outcome != outcomeEmpty || ev.invalidReason != invalidNone || unavailCalls != 0 {
		t.Fatalf("empty sentinel = %+v calls=%d, want outcomeEmpty/None/0", ev, unavailCalls)
	}

	// 2. Full-width out-of-range raw (Year "0000") yields invalidOutOfRange even if other parts empty.
	zeroYear := segmentFieldState{activeBuf: activeBuffer{part: cldr.Year, text: "0000"}}
	ev = evaluateDateDraft(cfg, zeroYear, Date{}, Date{}, unavail, false)
	if ev.outcome != outcomeInvalid || ev.invalidReason != invalidOutOfRange || unavailCalls != 0 {
		t.Fatalf("year 0000 = %+v calls=%d, want invalidOutOfRange/0", ev, unavailCalls)
	}

	// 3. Structural incomplete respects exposeIncomplete flag.
	partial := segmentFieldState{draft: segmentDraft{cldr.Year: {number: 2026, set: true}}}
	evNoExpose := evaluateDateDraft(cfg, partial, Date{}, Date{}, unavail, false)
	evExpose := evaluateDateDraft(cfg, partial, Date{}, Date{}, unavail, true)
	if evNoExpose.outcome != outcomeIncomplete || evNoExpose.invalidReason != invalidNone {
		t.Fatalf("partial(false) = %+v, want outcomeIncomplete/None", evNoExpose)
	}
	if evExpose.outcome != outcomeIncomplete || evExpose.invalidReason != invalidIncomplete {
		t.Fatalf("partial(true) = %+v, want outcomeIncomplete/Incomplete", evExpose)
	}

	// 4. Calendar invalidity (Feb 30, Apr 31, non-leap Feb 29, out-of-bounds month/year) never clamps.
	for _, bad := range []struct {
		name  string
		y, m  int
		d     int
		valid bool
	}{
		{"feb_30", 2026, 2, 30, false},
		{"apr_31", 2026, 4, 31, false},
		{"non_leap_feb_29", 2025, 2, 29, false},
		{"leap_feb_29", 2024, 2, 29, true},
		{"month_13", 2026, 13, 1, false},
	} {
		var draft segmentDraft
		draft.set(cldr.Year, bad.y)
		draft.set(cldr.Month, bad.m)
		draft.set(cldr.Day, bad.d)
		res := evaluateDateDraft(cfg, segmentFieldState{draft: draft}, Date{}, Date{}, nil, false)
		if bad.valid {
			if res.outcome != outcomeValid || res.canonicalWire != "2024-02-29" {
				t.Fatalf("%s = %+v, want valid 2024-02-29", bad.name, res)
			}
		} else if res.outcome != outcomeInvalid || res.invalidReason != invalidDate {
			t.Fatalf("%s = %+v, want invalidDate", bad.name, res)
		}
	}

	// 5. Inverted bounds, out-of-range, and Unavailable ordering (Unavailable runs last once).
	validState := segmentFieldState{draft: dateSegments(DateOf(2026, time.May, 10))}
	ev = evaluateDateDraft(cfg, validState, DateOf(2026, time.June, 1), DateOf(2026, time.April, 1), unavail, false)
	if ev.outcome != outcomeInvalid || ev.invalidReason != invalidInvertedRange || unavailCalls != 0 {
		t.Fatalf("inverted = %+v calls=%d", ev, unavailCalls)
	}
	ev = evaluateDateDraft(cfg, validState, DateOf(2026, time.May, 15), Date{}, unavail, false)
	if ev.outcome != outcomeInvalid || ev.invalidReason != invalidOutOfRange || unavailCalls != 0 {
		t.Fatalf("out of range = %+v calls=%d", ev, unavailCalls)
	}
	ev = evaluateDateDraft(cfg, validState, DateOf(2026, time.May, 1), DateOf(2026, time.May, 31), unavail, false)
	if ev.outcome != outcomeInvalid || ev.invalidReason != invalidUnavailable || unavailCalls != 1 {
		t.Fatalf("unavailable = %+v calls=%d, want invalidUnavailable/1", ev, unavailCalls)
	}

	// 6. All 6 invalidReason text mappings including malformed month fallback.
	feb30 := segmentFieldState{draft: segmentDraft{
		cldr.Year:  {number: 2026, set: true},
		cldr.Month: {number: 2, set: true},
		cldr.Day:   {number: 30, set: true},
	}}
	if got := dateInvalidReasonText(invalidDate, feb30, dates, strData); !strings.Contains(got, "2026") || !strings.Contains(got, "30") {
		t.Fatalf("invalidDate text = %q, want localized monthYear + day 30", got)
	}
	badMonth := segmentFieldState{draft: segmentDraft{
		cldr.Year:  {number: 2026, set: true},
		cldr.Month: {number: 13, set: true},
		cldr.Day:   {number: 1, set: true},
	}}
	if got := dateInvalidReasonText(invalidDate, badMonth, dates, strData); got != strData.calendarOutOfRange {
		t.Fatalf("malformed invalidDate fallback = %q, want %q", got, strData.calendarOutOfRange)
	}
	if got := dateInvalidReasonText(invalidIncomplete, segmentFieldState{}, dates, strData); got != strData.dateDraftIncomplete {
		t.Fatalf("invalidIncomplete text = %q", got)
	}
	if got := dateInvalidReasonText(invalidOutOfRange, segmentFieldState{}, dates, strData); got != strData.calendarOutOfRange {
		t.Fatalf("invalidOutOfRange text = %q", got)
	}
	if got := dateInvalidReasonText(invalidInvertedRange, segmentFieldState{}, dates, strData); got != strData.calendarNoSelectableDates {
		t.Fatalf("invalidInvertedRange text = %q", got)
	}
	if got := dateInvalidReasonText(invalidUnavailable, segmentFieldState{}, dates, strData); got != strData.calendarUnavailable {
		t.Fatalf("invalidUnavailable text = %q", got)
	}
	if got := dateInvalidReasonText(invalidNone, segmentFieldState{}, dates, strData); got != "" {
		t.Fatalf("invalidNone text = %q, want empty", got)
	}
	if lo, hi, digits := datePartBounds(cldr.Hour, segmentAppliedMode{}); lo != 0 || hi != 0 || digits != 0 {
		t.Fatalf("datePartBounds(Hour) = (%d,%d,%d), want (0,0,0)", lo, hi, digits)
	}
}

func TestDateFieldInternalAllocBudget(t *testing.T) {
	forbidden := []string{"synced", "hasSynced", "baseState", "rev", "settledDraftRev", "cachedDay", "calendarComp"}
	for field := range reflect.TypeFor[dateFieldComp]().Fields() {
		for _, bad := range forbidden {
			if strings.EqualFold(field.Name, bad) {
				t.Fatalf("dateFieldComp contains forbidden field %s", field.Name)
			}
		}
	}

	dates := cldr.DateLocale("en-US")
	cfg := segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(cldr.NumericDate)),
		external: "2026-05-10",
	}
	eng := newSegmentEngine(segmentAdapter{
		fromISO:    dateFromISO,
		partBounds: datePartBounds,
		evaluate: func(c segmentConfig, s segmentFieldState, expose bool) evaluation {
			return evaluateDateDraft(c, s, Date{}, Date{}, nil, expose)
		},
	}, cfg)
	state := eng.state.Peek()

	if allocs := testing.AllocsPerRun(100, func() {
		if eng.isPending(state, cfg) {
			panic("clean date state reported pending")
		}
	}); allocs != 0 {
		t.Fatalf("DateField isPending allocations = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		s := inspectVisibleDraft(cfg, state, datePartBounds)
		if s.setCount != 3 || s.needed != 3 || s.anyUnresolved {
			panic("unexpected date visible draft summary")
		}
	}); allocs != 0 {
		t.Fatalf("DateField inspectVisibleDraft allocations = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if got := eng.reconcileConfig(state, cfg); got != state {
			panic("unchanged DateField reconcileConfig mutated state")
		}
	}); allocs != 0 {
		t.Fatalf("DateField reconcileConfig allocations = %v, want 0", allocs)
	}
}
