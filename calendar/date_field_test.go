package calendar_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestDateFieldSegmentRawStateMachine(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2025, time.May, 10))
	var changes []calendar.Date
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return core.Div(
				calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					OnChange(func(_ *core.Cx, next calendar.Date) {
						changes = append(changes, next)
						val.Set(next)
					}).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(24).Height(24).Build()),
			).Style(core.NewStyle().Column().Gap(8).Build())
		}),
		dev.WithSize(360, 140),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	// Year 1..3 digits ("2", "20", "202") stay unparsed raw and never commit.
	focusByID(t, h, "df/year")
	h.Type("2")
	assertSegRawValueText(t, h, "df/year", "2")
	h.Type("0")
	assertSegRawValueText(t, h, "df/year", "20")
	h.Type("2")
	assertSegRawValueText(t, h, "df/year", "202")
	if len(changes) != 0 || val.Peek() != calendar.DateOf(2025, time.May, 10) {
		t.Fatalf("1..3 digit year committed prematurely: changes=%v val=%v", changes, val.Peek())
	}

	// Moving to Month preserves Year raw "202"; returning to Year and typing "6" commits 2026-05-10.
	focusByID(t, h, "df/month")
	assertSegRawValueText(t, h, "df/year", "202")
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("internal move to month must not expose Incomplete")
	}
	focusByID(t, h, "df/year")
	h.Type("6")
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("year reentry '202'+'6' committed %v, want 2026-05-10", val.Peek())
	}

	// Year 0001 Backspace uses 4-digit zero-padded text -> "000" (unparsed).
	val.Set(calendar.DateOf(1, time.May, 10))
	h.Settle()
	focusByID(t, h, "df/year")
	h.Press(core.KeyBackspace)
	h.Settle()
	assertSegRawValueText(t, h, "df/year", "000")

	// Typing "0" completes "0000": retains verbatim "0000" and marks OutOfRange (no double-zero clear).
	h.Type("0")
	h.Settle()
	assertSegRawValueText(t, h, "df/year", "0000")
	root, _ := h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "Outside allowed range") {
		t.Fatalf("year 0000 root invalid=%v vt=%q, want OutOfRange", root.Invalid(), root.ValueText())
	}
	// Extra digit after full-width illegal "0000" is rejected with zero change.
	h.Type("5")
	h.Settle()
	assertSegRawValueText(t, h, "df/year", "0000")

	// Independent cross-segment raw: Year stays "0000" while Month holds leading zero "0".
	focusByID(t, h, "df/month")
	h.Type("0")
	h.Settle()
	assertSegRawValueText(t, h, "df/year", "0000")
	assertSegRawValueText(t, h, "df/month", "0")
}

func TestDateFieldInvalidCalendarDateDraft(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.January, 15))
	var changes []calendar.Date
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				OnChange(func(_ *core.Cx, next calendar.Date) {
					changes = append(changes, next)
					val.Set(next)
				}).
				Element()
		}),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	// Enter Feb 30, 2026: must NOT clamp to Feb 28; keeps draft 02/30/2026 and old committed.
	focusByID(t, h, "df/month")
	h.Type("02")
	h.Settle()
	focusByID(t, h, "df/day")
	h.Type("30")
	h.Settle()
	assertSegValueText(t, h, "df/month", "2")
	assertSegValueText(t, h, "df/day", "30")
	if val.Peek() != calendar.DateOf(2026, time.February, 15) {
		t.Fatalf("committed after Feb 30 = %v, want 2026-02-15", val.Peek())
	}
	root, _ := h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "February 2026 does not have 30 days") {
		t.Fatalf("Feb 30 root invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}

	// April 31, 2026 also stays unclamped with localized DateInvalidDay text.
	focusByID(t, h, "df/month")
	h.Type("04")
	h.Settle()
	focusByID(t, h, "df/day")
	h.Type("31")
	h.Settle()
	root, _ = h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "April 2026 does not have 31 days") {
		t.Fatalf("Apr 31 root invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}

	// Leap year 2024-02-29 commits cleanly; non-leap 2025-02-29 stays invalid.
	val.Set(calendar.DateOf(2024, time.February, 28))
	h.Settle()
	focusByID(t, h, "df/day")
	h.Press(core.KeyUp)
	h.Settle()
	if val.Peek() != calendar.DateOf(2024, time.February, 29) {
		t.Fatalf("leap Feb 29 committed %v, want 2024-02-29", val.Peek())
	}
	focusByID(t, h, "df/year")
	h.Press(core.KeyUp)
	h.Settle()
	if val.Peek() != calendar.DateOf(2024, time.February, 29) {
		t.Fatalf("non-leap 2025-02-29 erroneously committed %v", val.Peek())
	}
	if root, _ := h.Find("df"); !root.Invalid() || !strings.Contains(root.ValueText(), "February 2025 does not have 29 days") {
		t.Fatalf("2025-02-29 root invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}
	if len(changes) == 0 {
		t.Fatal("expected valid transitions to invoke OnChange")
	}
}

func TestDateFieldMonthStepPreservesInvalidDay(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.January, 31))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	focusByID(t, h, "df/month")
	// 01-31 -> 02-31 keeps invalid draft without clamping day 31.
	h.Press(core.KeyUp)
	h.Settle()
	assertSegValueText(t, h, "df/month", "2")
	assertSegValueText(t, h, "df/day", "31")
	if val.Peek() != calendar.DateOf(2026, time.January, 31) {
		t.Fatalf("02-31 mutated committed to %v", val.Peek())
	}
	if root, _ := h.Find("df"); !root.Invalid() {
		t.Fatal("02-31 draft must be marked invalid")
	}

	// Stepping month again reaches 03-31 which commits cleanly with zero cachedDay.
	h.Press(core.KeyUp)
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.March, 31) {
		t.Fatalf("03-31 committed %v, want 2026-03-31", val.Peek())
	}
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("03-31 valid commit must clear invalid")
	}
}

func TestDateAndTimeFieldEmptySentinel(t *testing.T) {
	t.Parallel()

	t.Run("date_field_clear_under_inverted_min_max", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.DateOf(2026, time.May, 10))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					Min(calendar.DateOf(2026, time.December, 31)).
					Max(calendar.DateOf(2026, time.January, 1)).
					OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
					Element()
			}),
			dev.WithSize(360, 120),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		// Clearing every visible segment commits zero Date even under Min > Max.
		for _, seg := range []string{"df/month", "df/day", "df/year"} {
			focusByID(t, h, seg)
			h.Press(core.KeyDelete)
			h.Settle()
		}
		if !val.Peek().IsZero() {
			t.Fatalf("segment-by-segment clear under Min>Max left %v", val.Peek())
		}

		// Root set_value("") also clears under Min > Max.
		val.Set(calendar.DateOf(2026, time.May, 10))
		h.Settle()
		if !h.PerformAction("df", "set_value", "") || !val.Peek().IsZero() {
			t.Fatalf("root set_value(\"\") failed under Min>Max: val=%v", val.Peek())
		}
	})

	t.Run("time_field_clear_clears_hidden_seconds_and_bypasses_inverted_bounds", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(12, 30, 45))
		showSec := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					ShowSeconds(showSec.Get(cx)).
					Min(calendar.TimeOf(18, 0, 0)).
					Max(calendar.TimeOf(8, 0, 0)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		focusByID(t, h, "tf/hour")
		h.Press(core.KeyDelete)
		h.Settle()
		focusByID(t, h, "tf/minute")
		h.Press(core.KeyDelete)
		h.Settle()
		if !val.Peek().IsZero() {
			t.Fatalf("TimeField clear under Min>Max left %q", val.Peek().String())
		}
		// Showing seconds must not resurrect old hidden 45s.
		showSec.Set(true)
		h.Settle()
		assertSegRawValueText(t, h, "tf/second", "Empty")
	})
}

func TestDateAndTimeFieldSetPartFourWayContract(t *testing.T) {
	t.Parallel()

	t.Run("date_field_four_way_set_part", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.DateOf(2026, time.February, 10))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					calendar.DateField(val.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						Min(calendar.DateOf(2026, time.February, 5)).
						OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
						Element(),
					core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(20).Height(20).Build()),
				).Style(core.NewStyle().Column().Gap(8).Build())
			}),
			dev.WithSize(360, 140),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		// 1. Entry reject (non-numeric / out-of-part-bounds).
		if h.PerformAction("df/day", "set_value", "abc") || h.PerformAction("df/day", "set_value", "32") {
			t.Fatal("invalid entry setPart must return false")
		}
		// 2. Complete illegal (Feb 30, or Feb 2 < Min) -> rejectNoSave returns false with zero mutation.
		if h.PerformAction("df/day", "set_value", "30") {
			t.Fatal("Feb 30 setPart must return false")
		}
		if h.PerformAction("df/day", "set_value", "2") {
			t.Fatal("out-of-range Feb 2 setPart must return false")
		}
		if val.Peek() != calendar.DateOf(2026, time.February, 10) {
			t.Fatalf("rejected setPart mutated value to %v", val.Peek())
		}
		if root, _ := h.Find("df"); root.Invalid() {
			t.Fatal("rejected setPart must not mark field invalid")
		}
		// 3. Complete legal -> accepts and commits.
		if !h.PerformAction("df/day", "set_value", "15") || val.Peek() != calendar.DateOf(2026, time.February, 15) {
			t.Fatalf("valid setPart(15) got %v", val.Peek())
		}
		// 4. Incomplete draft -> accepts partial without exposing Incomplete.
		val.Set(calendar.Date{})
		h.Settle()
		if !h.PerformAction("df/day", "set_value", "30") {
			t.Fatal("incomplete setPart(30) on empty DateField must return true")
		}
		h.Settle()
		assertSegValueText(t, h, "df/day", "30")
		if root, _ := h.Find("df"); root.Invalid() {
			t.Fatal("incomplete setPart must not expose Incomplete")
		}
	})

	t.Run("time_field_four_way_set_part_reject_keeps_raw_untouched", func(t *testing.T) {
		t.Parallel()

		val := core.NewState(calendar.TimeOf(10, 30, 0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.TimeField(val.Get(cx)).
					ID("tf").
					HourCycle(core.HourCycle24).
					Min(calendar.TimeOf(9, 0, 0)).
					OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { val.Set(next) }).
					Element()
			}),
			dev.WithSize(320, 120),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		// Create raw "0" in 12h or partial state? Here test complete illegal hour=8 < Min=9:00 returns false and keeps 10:30 intact.
		if h.PerformAction("tf/hour", "set_value", "8") {
			t.Fatal("complete illegal TimeField setPart(8) must return false")
		}
		assertSegValueText(t, h, "tf/hour", "10")
		if !h.PerformAction("tf/hour", "set_value", "11") || val.Peek() != calendar.TimeOf(11, 30, 0) {
			t.Fatalf("valid TimeField setPart(11) got %q", val.Peek().String())
		}
	})
}

func TestDateAndTimeFieldZeroChangeRejection(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	changes := 0
	draftChanges := 0
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				Min(calendar.DateOf(2026, time.May, 1)).
				OnChange(func(_ *core.Cx, next calendar.Date) {
					changes++
					val.Set(next)
				}).
				OnDraftChange(func(_ *core.Cx, _ bool) { draftChanges++ }).
				Element()
		}),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	focusByID(t, h, "df/month")
	// Non-digit, overflow digit ("1" then "5" -> 15 > 12), illegal paste, and complete illegal setPart all produce zero change.
	h.Type("x")
	h.Settle()
	if err := h.SetClipboardText("2025-01-01"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if err := h.SetClipboardText("not-a-date"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if h.PerformAction("df/year", "set_value", "2020") {
		t.Fatal("out-of-range setPart must return false")
	}
	if changes != 0 || draftChanges != 0 || val.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("zero-change rejections emitted side effects: changes=%d drafts=%d val=%v", changes, draftChanges, val.Peek())
	}
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("zero-change rejections must not mark field invalid")
	}
	// Overflow second digit on Month ("1" then "5" > 12) rejects "5" without mutating draft beyond "1".
	h.Type("1")
	h.Settle()
	draftsBeforeOverflow := draftChanges
	h.Type("5")
	h.Settle()
	assertSegValueText(t, h, "df/month", "1")
	if draftChanges != draftsBeforeOverflow {
		t.Fatalf("overflow digit emitted draft change: before=%d after=%d", draftsBeforeOverflow, draftChanges)
	}
}

func TestDateFieldDynamicConstraintsRevalidateOnly(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 15))
	minDate := core.NewState(calendar.DateOf(2026, time.May, 10))
	maxDate := core.NewState(calendar.DateOf(2026, time.May, 20))
	blockDay := core.NewState(calendar.Date{})
	unavailCalls := 0
	changes := 0

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			blocked := blockDay.Get(cx)
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				Min(minDate.Get(cx)).
				Max(maxDate.Get(cx)).
				Unavailable(func(d calendar.Date) bool {
					unavailCalls++
					return !blocked.IsZero() && d == blocked
				}).
				OnChange(func(_ *core.Cx, next calendar.Date) {
					changes++
					val.Set(next)
				}).
				Element()
		}),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	if unavailCalls != 0 {
		t.Fatalf("clean Build/mount must never call Unavailable: got %d calls", unavailCalls)
	}

	// Edit day to 05 (< Min 10): invalidOutOfRange, committed stays 2026-05-15.
	focusByID(t, h, "df/day")
	h.Type("05")
	h.Settle()
	root, _ := h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "Outside allowed range") {
		t.Fatalf("day 05 below Min: invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}

	// Relax Min to 2026-05-01: draft becomes valid -> clears Invalid, ValueText has NO comma,
	// committed and OnChange stay unchanged!
	minDate.Set(calendar.DateOf(2026, time.May, 1))
	h.Settle()
	root, _ = h.Find("df")
	if root.Invalid() || strings.Contains(root.ValueText(), ",") || changes != 0 || val.Peek() != calendar.DateOf(2026, time.May, 15) {
		t.Fatalf("after Min relax: invalid=%v vt=%q changes=%d committed=%v", root.Invalid(), root.ValueText(), changes, val.Peek())
	}

	// Narrow with Unavailable(2026-05-05): reason updates to Unavailable without committing.
	blockDay.Set(calendar.DateOf(2026, time.May, 5))
	h.Settle()
	root, _ = h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "Unavailable") || changes != 0 {
		t.Fatalf("after Unavailable narrow: invalid=%v vt=%q changes=%d", root.Invalid(), root.ValueText(), changes)
	}

	// Narrow with inverted Min > Max: reason updates to No selectable dates.
	minDate.Set(calendar.DateOf(2026, time.June, 1))
	h.Settle()
	root, _ = h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "No selectable dates") {
		t.Fatalf("after inverted Min>Max: invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected headless errors: %v", errs)
	}
}

func TestDateFieldDraftChange(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	var drafts []bool
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
				OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
				OnDraftChange(func(_ *core.Cx, pending bool) { drafts = append(drafts, pending) }).
				Element()
		}),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	if len(drafts) != 0 {
		t.Fatalf("initial clean mount emitted drafts=%v", drafts)
	}
	// First dirty edit emits true; further dirty edits do not duplicate true.
	focusByID(t, h, "df/year")
	h.Type("2")
	h.Settle()
	h.Type("0")
	h.Settle()
	if !slices.Equal(drafts, []bool{true}) {
		t.Fatalf("dirty edits emitted drafts=%v, want [true]", drafts)
	}
	// Authoritative external replacement clears draft and emits false.
	val.Set(calendar.DateOf(2026, time.June, 1))
	h.Settle()
	if !slices.Equal(drafts, []bool{true, false}) {
		t.Fatalf("external replacement emitted drafts=%v, want [true false]", drafts)
	}

	// Same-value echo retains dirty draft and does not double-emit.
	focusByID(t, h, "df/year")
	h.Type("202")
	h.Settle()
	if !slices.Equal(drafts, []bool{true, false, true}) {
		t.Fatalf("second dirty edit emitted drafts=%v", drafts)
	}
	// Complete year to 2026 -> commits cleanly and emits false.
	h.Type("6")
	h.Settle()
	if !slices.Equal(drafts, []bool{true, false, true, false}) {
		t.Fatalf("clean commit emitted drafts=%v, want [true false true false]", drafts)
	}
}

func TestDateFieldSetValueReceipt(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.DateOf(2026, time.May, 10))
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return calendar.DateField(val.Get(cx)).
				ID("df").
				Min(calendar.DateOf(2026, time.May, 1)).
				Max(calendar.DateOf(2026, time.May, 31)).
				Unavailable(func(d calendar.Date) bool { return d == calendar.DateOf(2026, time.May, 15) }).
				OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
				Element()
		}),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	for _, bad := range []string{
		"2026-5-12",
		"2026-05-12T00:00:00Z",
		" 2026-05-12 ",
		"2026-02-30",
		"2026-06-01",
		"2026-05-15",
		"not-a-date",
	} {
		if h.PerformAction("df", "set_value", bad) {
			t.Fatalf("root set_value(%q) unexpectedly returned true", bad)
		}
		if val.Peek() != calendar.DateOf(2026, time.May, 10) {
			t.Fatalf("rejected root set_value(%q) mutated value to %v", bad, val.Peek())
		}
	}
	if !h.PerformAction("df", "set_value", "2026-05-20") || val.Peek() != calendar.DateOf(2026, time.May, 20) {
		t.Fatalf("valid root set_value(2026-05-20) got %v", val.Peek())
	}
	if !h.PerformAction("df", "set_value", "") || !val.Peek().IsZero() {
		t.Fatalf("empty root set_value(\"\") got %v", val.Peek())
	}
}

func TestDateFieldBlurPasteAndConstraints(t *testing.T) {
	t.Parallel()

	val := core.NewState(calendar.Date{})
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return core.Div(
				calendar.DateField(val.Get(cx)).
					ID("df").
					Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
					Min(calendar.DateOf(2026, time.January, 1)).
					Max(calendar.DateOf(2026, time.December, 31)).
					OnChange(func(_ *core.Cx, next calendar.Date) { val.Set(next) }).
					Element(),
				core.Div().ID("outside").Focusable(true).Style(core.NewStyle().Width(24).Height(24).Build()),
			).Style(core.NewStyle().Column().Gap(8).Build())
		}),
		dev.WithSize(360, 140),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	focusByID(t, h, "df/month")
	// Short localized en-US paste (non-10-char) falls through ISO check to ParsePattern and commits 2026-07-04.
	if err := h.SetClipboardText("7/4/2026"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.July, 4) {
		t.Fatalf("localized paste committed %v, want 2026-07-04", val.Peek())
	}

	// ISO paste commits 2026-08-19.
	if err := h.SetClipboardText("2026-08-19"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.August, 19) {
		t.Fatalf("ISO paste committed %v, want 2026-08-19", val.Peek())
	}

	// Illegal paste (Feb 30) is consumed without mutating value or invalid state.
	if err := h.SetClipboardText("02/30/2026"); err != nil {
		t.Fatal(err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: modKeyForOS()})
	h.Settle()
	if val.Peek() != calendar.DateOf(2026, time.August, 19) {
		t.Fatalf("illegal paste mutated value to %v", val.Peek())
	}
	if root, _ := h.Find("df"); root.Invalid() {
		t.Fatal("illegal paste must not mark field invalid")
	}

	// Deleting one segment and blurring outside exposes Incomplete date.
	focusByID(t, h, "df/day")
	h.Press(core.KeyDelete)
	h.Settle()
	focusByID(t, h, "outside")
	root, _ := h.Find("df")
	if !root.Invalid() || !strings.Contains(root.ValueText(), "Incomplete date") {
		t.Fatalf("blur on incomplete date: invalid=%v vt=%q", root.Invalid(), root.ValueText())
	}
}

func TestDateAndTimeFieldFormFieldIntegration(t *testing.T) {
	t.Parallel()

	dateVal := core.NewState(calendar.DateOf(2026, time.May, 10))
	timeVal := core.NewState(calendar.TimeOf(10, 30, 0))
	fieldRO := core.NewState(false)
	fieldInvalid := core.NewState(false)
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			ro := fieldRO.Get(cx)
			inv := fieldInvalid.Get(cx)
			return core.Column(
				widgets.Field("Start date",
					calendar.DateField(dateVal.Get(cx)).
						ID("df").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						OnChange(func(_ *core.Cx, next calendar.Date) { dateVal.Set(next) }).
						Element(),
				).Note("Use Gregorian date").Required(true).Invalid(inv).ReadOnly(ro).Element(),
				widgets.Field("Override date",
					calendar.DateField(dateVal.Get(cx)).
						ID("df-empty-label").
						Label("").
						Locale(core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}).
						Element(),
				).Element(),
				widgets.Field("Start time",
					calendar.TimeField(timeVal.Get(cx)).
						ID("tf").
						HourCycle(core.HourCycle24).
						OnChange(func(_ *core.Cx, next calendar.TimeOfDay) { timeVal.Set(next) }).
						Element(),
				).Error("Required time").Required(true).ReadOnly(ro).Element(),
			)
		}),
		dev.WithSize(420, 320),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	ax := h.AccessibilityTree()
	dfAX := ax.Find("df")
	if dfAX == nil || len(dfAX.LabelledBy) == 0 || len(dfAX.DescribedBy) == 0 || !dfAX.Required || dfAX.Invalid {
		t.Fatalf("DateField FieldContext AX mismatch: %+v", dfAX)
	}
	// Explicit empty Label("") blocks Field LabelledBy override.
	dfEmpty := ax.Find("df-empty-label")
	if dfEmpty == nil || len(dfEmpty.LabelledBy) != 0 {
		t.Fatalf("explicit empty Label(\"\") should block Field LabelledBy: %+v", dfEmpty)
	}
	tfAX := ax.Find("tf")
	if tfAX == nil || len(tfAX.LabelledBy) == 0 || len(tfAX.DescribedBy) == 0 || !tfAX.Required || !tfAX.Invalid {
		t.Fatalf("TimeField FieldContext AX mismatch: %+v", tfAX)
	}

	// Dynamic Field.Invalid and Field.ReadOnly propagate immediately and block edits.
	fieldInvalid.Set(true)
	fieldRO.Set(true)
	h.Settle()
	dfNode, _ := h.Find("df")
	tfNode, _ := h.Find("tf")
	if !dfNode.Invalid() || !dfNode.ReadOnly() || dfNode.HasAction("set_value") {
		t.Fatalf("DateField dynamic Field.ReadOnly/Invalid failed: inv=%v ro=%v hasSet=%v", dfNode.Invalid(), dfNode.ReadOnly(), dfNode.HasAction("set_value"))
	}
	if !tfNode.ReadOnly() || tfNode.HasAction("set_value") {
		t.Fatalf("TimeField dynamic Field.ReadOnly failed: ro=%v hasSet=%v", tfNode.ReadOnly(), tfNode.HasAction("set_value"))
	}
	focusByID(t, h, "df/day")
	h.Press(core.KeyUp)
	h.Settle()
	if dateVal.Peek() != calendar.DateOf(2026, time.May, 10) {
		t.Fatalf("inherited Field.ReadOnly failed to block DateField edit: %v", dateVal.Peek())
	}
}

func TestDateFieldAPINilLocaleAndButtonContracts(t *testing.T) {
	t.Parallel()

	var nilField *calendar.DateFieldElement
	if nilField.OnChange(nil) != nil ||
		nilField.OnDraftChange(nil) != nil ||
		nilField.CalendarButton(false) != nil ||
		nilField.Min(calendar.Date{}) != nil ||
		nilField.Max(calendar.Date{}) != nil ||
		nilField.Unavailable(nil) != nil ||
		nilField.Locale(core.Locale{}) != nil ||
		nilField.FirstWeekday(time.Monday) != nil ||
		nilField.Label("x") != nil ||
		nilField.ReadOnly(true) != nil ||
		nilField.Disabled(true) != nil ||
		nilField.Invalid(true) != nil ||
		nilField.Style() != nil ||
		nilField.Paint(core.PaintBindings{}) != nil ||
		nilField.Ref(nil) != nil ||
		nilField.Private() != nil ||
		nilField.ID("x") != nil ||
		nilField.ScopeID("x") != nil ||
		nilField.Key("x") != nil ||
		nilField.GlobalKey(core.GlobalKey{}) != nil ||
		nilField.Element() != nil {
		t.Fatal("nil *DateFieldElement methods must all be nil-safe")
	}

	// Locale deep-copies Languages and FirstWeekday pointer against external mutation,
	// and invalid FirstWeekday(99) clears override back to CLDR.
	langs := []string{"en-US"}
	wd := time.Monday
	loc := core.Locale{RegionalFormat: "en-US", Languages: langs, FirstWeekday: &wd}
	ref := core.NewRef()
	gk := core.NewGlobalKey()
	field := calendar.DateField(calendar.DateOf(2026, time.May, 10)).
		ID("df").
		ScopeID("scope").
		Key("k").
		GlobalKey(gk).
		Ref(ref).
		Style(core.NewStyle().PaddingX(6).Build()).
		Paint(core.PaintBindings{}).
		Locale(loc).
		FirstWeekday(time.Wednesday).
		FirstWeekday(time.Weekday(99)).
		CalendarButton(false)
	langs[0] = "ja-JP"
	wd = time.Friday

	h := dev.NewHeadless(field.Element(), dev.WithSize(360, 120), dev.WithManualClock())
	defer h.Close()

	h.Settle()
	if _, ok := h.Find("scope/df"); !ok {
		t.Fatal("DateField with ScopeID/ID/Key/GlobalKey/Ref did not mount")
	}
	if _, ok := h.Find("scope/df/calendar"); ok {
		t.Fatal("CalendarButton(false) must hide the calendar trigger button")
	}
	// en-US segment order is month / day / year (unaffected by external slice mutation to ja-JP).
	assertSegValueText(t, h, "scope/df/month", "5")
	assertSegValueText(t, h, "scope/df/day", "10")
	assertSegValueText(t, h, "scope/df/year", "2026")

	// Hiding the calendar button does NOT disable Alt+Down popup opening.
	focusByID(t, h, "scope/df/day")
	h.Press(core.KeyDown, core.ModifierAlt)
	h.Settle()
	if _, ok := h.Find("scope/df/popup"); !ok {
		t.Fatal("Alt+Down must still open popup when CalendarButton(false)")
	}

	// Anonymous DateField (no ID, no OnChange, Invalid(true)) mounts cleanly with default calendar button.
	anon := dev.NewHeadless(
		calendar.DateField(calendar.DateOf(2026, time.May, 10)).Invalid(true).Element(),
		dev.WithSize(360, 120),
		dev.WithManualClock(),
	)
	defer anon.Close()
	anon.Settle()
	if errs := anon.Errors(); len(errs) != 0 {
		t.Fatalf("anonymous DateField errors: %v", errs)
	}
}
