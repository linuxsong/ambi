package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

func TestDateFieldDrafts(t *testing.T) { inModes(t, testDateFieldDrafts) }

func testDateFieldDrafts(t *testing.T, headless func(*testing.T, View) *Headless) {
	var date Date
	var changes int
	view := newView(func(*Cx) Element {
		return Div().Column().Child(
			Field("Start date", DateField("date", date).Locale(Locale{RegionalFormat: "en-US"}).
				OnChange(func(_ *Cx, value Date) { date = value; changes++ })).Required(),
			Button("after", "After"),
		)
	})
	h := headless(t, view)
	if node := h.Find("date"); node.Role != string(RoleDateField) || node.Value != "" || !node.Required || node.Label != "Start date" {
		t.Fatalf("empty field = %+v", node)
	}
	if node := h.Find("date/month"); node.Role != string(RoleSpinButton) || node.Value != "" || node.ValueText != "Empty" ||
		node.Min == nil || *node.Min != 1 || node.Max == nil || *node.Max != 12 {
		t.Fatalf("empty month = %+v", node)
	}
	h.Focus("date/month")
	h.Type("02")
	if h.Focused() != "date/day" {
		t.Fatalf("month entry focus = %q", h.Focused())
	}
	h.Focus("after")
	if node := h.Find("date"); !node.Invalid || changes != 0 || node.Value != "" {
		t.Fatalf("incomplete field = %+v, changes = %d", node, changes)
	}
	if node := h.Find("date/month"); node.Value != "2" || node.ValueText != "February" {
		t.Fatalf("unfinished draft month = %+v", node)
	}

	h.Focus("date/day")
	h.Type("30")
	if h.Focused() != "date/year" {
		t.Fatalf("day entry focus = %q", h.Focused())
	}
	h.Type("2026")
	if changes != 0 {
		t.Fatalf("nonexistent date committed before blur: %v", date)
	}
	h.Focus("after")
	if node := h.Find("date"); node.Invalid || node.Value != "2026-02-28" || changes != 1 {
		t.Fatalf("clamped field = %+v, changes = %d", node, changes)
	}

	h.Focus("date/year")
	must(t, h.Press("delete"))
	h.Type("27")
	h.Focus("after")
	if node := h.Find("date"); node.Value != "0027-02-28" || node.Invalid || changes != 2 {
		t.Fatalf("two-digit year field = %+v, changes = %d", node, changes)
	}
	if shown, _, _ := h.FieldText("date/year"); shown != "0027" {
		t.Fatalf("year displays %q", shown)
	}

	h.Focus("date/month")
	must(t, h.Press("delete"))
	h.Focus("date/day")
	must(t, h.Press("delete"))
	h.Focus("date/year")
	must(t, h.Press("delete"))
	if node := h.Find("date"); node.Invalid || node.Value != "" || changes != 3 {
		t.Fatalf("cleared field = %+v, changes = %d", node, changes)
	}
	if got := h.Errors(); len(got) != 0 {
		t.Fatalf("headless errors = %v", got)
	}
}

func TestDateSegmentBackspacePrefix(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		date := DateOf(2024, time.May, 10)
		clock := TimeOf(14, 34, 0)
		h := headless(t, newView(func(*Cx) Element {
			return Column(
				DateField("date", date).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, v Date) { date = v }),
				TimeField("clock", clock).HourCycle(HourCycle24).
					OnChange(func(_ *Cx, v TimeOfDay) { clock = v }),
			)
		}))
		h.Focus("date/year")
		must(t, h.Press("backspace"))
		if date != DateOf(202, time.May, 10) {
			t.Fatalf("valid shortened year was not reported: %v", date)
		}
		h.Type("5")
		h.Focus("clock/minute")
		if date != DateOf(2025, time.May, 10) {
			t.Errorf("replacing the last year digit gave %v", date)
		}
		must(t, h.Press("backspace"))
		h.Type("5")
		h.Focus("date/year")
		if clock != TimeOf(14, 35, 0) {
			t.Errorf("replacing the last minute digit gave %v", clock)
		}
		must(t, h.Press("backspace"))
		h.Focus("clock/minute")
		h.Focus("date/year")
		h.Type("7")
		h.Focus("clock/minute")
		if date != DateOf(7, time.May, 10) {
			t.Errorf("typing after refocus extended the old prefix: %v", date)
		}
		noErrors(t, h)
	})
}

func TestDateFieldPasteAndConstraints(t *testing.T) { inModes(t, testDateFieldPasteAndConstraints) }

func testDateFieldPasteAndConstraints(t *testing.T, headless func(*testing.T, View) *Headless) {
	date := DateOf(2026, time.May, 1)
	view := newView(func(*Cx) Element {
		return Field("Start", DateField("date", date).Locale(Locale{RegionalFormat: "de-DE"}).
			Min(DateOf(2026, time.May, 1)).Max(DateOf(2026, time.June, 30)).
			Unavailable(func(d Date) bool { return d.Day() == 7 }).
			OnChange(func(_ *Cx, value Date) { date = value })).Description("Delivery date")
	})
	h := headless(t, view)
	root := h.Find("date")
	for i, expected := range []string{"date/day", "date/month", "date/year"} {
		if root.Children[i].ID != expected {
			t.Fatalf("German segment %d = %q, want %q", i, root.Children[i].ID, expected)
		}
	}
	h.Focus("date/day")
	paste := func(text string) {
		t.Helper()
		h.SetClipboardData(TextPackage(text))
		must(t, h.Press("mod-v"))
	}
	paste("05.06.2026")
	if node := h.Find("date"); node.Value != "2026-06-05" || node.Invalid || node.Description != "Delivery date" {
		t.Fatalf("German paste = %+v", node)
	}
	paste("07.06.2026")
	if node := h.Find("date"); node.Value != "2026-06-05" || !node.Invalid || h.Find("date/day").Value != "7" {
		t.Fatalf("unavailable paste = %+v, day = %+v", node, h.Find("date/day"))
	}
	paste("bad date")
	if node := h.Find("date"); node.Value != "2026-06-05" || !node.Invalid {
		t.Fatalf("bad paste altered draft: %+v", node)
	}
	paste("2026-05-06")
	if node := h.Find("date"); node.Value != "2026-05-06" || node.Invalid {
		t.Fatalf("ISO paste = %+v", node)
	}
}

func TestDateFieldCalendarButtonBlur(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var value Date
		changes := 0
		h := headless(t, newView(func(*Cx) Element {
			return Div().Column().Child(
				DateField("date", value).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, next Date) { value, changes = next, changes+1 }),
				Button("after", "After"),
			)
		}))
		h.Focus("date/year")
		h.Type("2026")
		must(t, h.Press("tab"))
		if n := h.Find("date/choose-date"); !n.Focused || n.Min != nil || n.Max != nil || h.Find("date").Invalid {
			t.Fatalf("tab to calendar button: %+v, field=%+v", n, h.Find("date"))
		}
		must(t, h.Press("enter"))
		if h.Find("date/calendar-dialog") == nil {
			t.Fatal("calendar did not open")
		}
		must(t, h.Press("escape"))
		if h.Focused() != "date/year" || h.Find("date").Invalid || h.Find("date/year").Value != "2026" {
			t.Fatalf("escape changed draft or focus: %+v", h.Find("date"))
		}
		must(t, h.Press("tab"))
		must(t, h.Press("tab"))
		if h.Focused() != "after" || !h.Find("date").Invalid || changes != 0 {
			t.Fatalf("partial draft after tab: %+v changes=%d", h.Find("date"), changes)
		}
		h.Focus("date/month")
		h.Type("02")
		h.Type("30")
		// Both focus moves can precede the next frame.
		h.do(func() { h.w.moveFocus(1); h.w.moveFocus(1) })
		if h.Focused() != "after" || value != DateOf(2026, time.February, 28) || changes != 1 || h.Find("date").Invalid {
			t.Fatalf("month-end blur: %+v value=%v changes=%d", h.Find("date"), value, changes)
		}
		noErrors(t, h)
	})
}

func TestTimeFieldHourCyclePreservesDraftAndHiddenSeconds(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		clock, cycle, changes := TimeOf(13, 25, 47), HourCycle12, 0
		view := newView(func(*Cx) Element {
			return Div().Column().Child(
				TimeField("clock", clock).HourCycle(cycle).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, next TimeOfDay) { clock, changes = next, changes+1 }),
				Button("after", "After"),
			)
		})
		h := headless(t, view)
		for _, next := range []HourCycle{HourCycle24, HourCycle12} {
			h.Focus("clock/minute")
			update(h, view, func() { cycle = next })
			if hasPeriod := h.Find("clock/dayPeriod") != nil; hasPeriod != (next == HourCycle12) {
				t.Fatalf("cycle %v has period = %v", next, hasPeriod)
			}
			h.Focus("after")
			if clock != TimeOf(13, 25, 47) || changes != 0 {
				t.Fatalf("cycle %v blurred without edits: clock=%v changes=%d", next, clock, changes)
			}
		}
		h.Focus("clock/minute")
		must(t, h.Press("delete"))
		update(h, view, func() { cycle = HourCycle24 })
		h.Focus("after")
		if !h.Find("clock").Invalid || h.Find("clock/hour").Value != "13" || h.Find("clock/minute").Value != "" || changes != 0 {
			t.Fatalf("partial draft after switching: %+v changes=%d", h.Find("clock"), changes)
		}
		h.do(func() {
			if h.w.states["clock"].comp.(segmentFieldState).draft[cldr.Period].set {
				t.Error("24-hour draft retained a day period")
			}
		})
		noErrors(t, h)
	})
}

func TestTimeFieldEditing(t *testing.T) { inModes(t, testTimeFieldEditing) }

func testTimeFieldEditing(t *testing.T, headless func(*testing.T, View) *Headless) {
	clock := TimeOf(12, 59, 45)
	view := newView(func(*Cx) Element {
		return Div().Column().Child(
			TimeField("clock", clock).Locale(Locale{RegionalFormat: "en-US"}).
				OnChange(func(_ *Cx, value TimeOfDay) { clock = value }),
			Button("after", "After"),
		)
	})
	h := headless(t, view)
	h.Focus("clock/minute")
	h.Focus("after")
	if clock != TimeOf(12, 59, 45) {
		t.Fatalf("blur without edits dropped seconds: %v", clock)
	}
	h.Focus("clock/minute")
	must(t, h.Press("up"))
	if clock != TimeOf(12, 0, 0) || h.Find("clock").Value != "12:00" {
		t.Fatalf("minute wrap = %v, semantic = %+v", clock, h.Find("clock"))
	}
	h.Focus("clock/dayPeriod")
	h.Type("a")
	if clock != TimeOf(0, 0, 0) || h.Find("clock").Value != "00:00" {
		t.Fatalf("AM prefix = %v, semantic = %+v", clock, h.Find("clock"))
	}
	h.SetClipboardData(TextPackage("2:30 PM"))
	must(t, h.Press("mod-v"))
	if clock != TimeOf(14, 30, 0) || h.Find("clock").Value != "14:30" {
		t.Fatalf("regional paste = %v", clock)
	}
}

func TestTimeFieldReadOnlyAndSeconds(t *testing.T) { inModes(t, testTimeFieldReadOnlyAndSeconds) }

func testTimeFieldReadOnlyAndSeconds(t *testing.T, headless func(*testing.T, View) *Headless) {
	var changes int
	view := newView(func(*Cx) Element {
		return Field("Clock", TimeField("clock", TimeOf(2, 5, 8)).
			HourCycle(HourCycle24).ShowSeconds(true).ReadOnly(true).
			OnChange(func(_ *Cx, _ TimeOfDay) { changes++ })).Error("Server error")
	})
	h := headless(t, view)
	h.Focus("clock/hour")
	h.Type("9")
	must(t, h.Press("up"))
	h.SetClipboardData(TextPackage("10:20:30"))
	must(t, h.Press("mod-v"))
	must(t, h.Press("right"))
	if h.Focused() != "clock/minute" || changes != 0 {
		t.Fatalf("read-only focus = %q, changes = %d", h.Focused(), changes)
	}
	if n := h.Find("clock"); !n.ReadOnly || !n.Invalid || n.Description != "Server error" || n.Value != "02:05:08" {
		t.Fatalf("read-only semantic node = %+v", n)
	}
}
