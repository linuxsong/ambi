package ui

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestCalendarKeyboard(t *testing.T) { inModes(t, testCalendarKeyboard) }

func testCalendarKeyboard(t *testing.T, headless func(*testing.T, View) *Headless) {
	selected := DateOf(2026, time.January, 31)
	var months, choices []Date
	view := newView(func(*Cx) Element {
		return Div().Column().Child(
			Calendar("calendar", selected).
				OnVisibleMonthChange(func(_ *Cx, month Date) { months = append(months, month) }).
				OnChange(func(_ *Cx, day Date) {
					selected = day
					choices = append(choices, day)
				}),
			Button("after", "After"),
		)
	})
	h := headless(t, view)
	checkFocus := func(id string) {
		t.Helper()
		if got := h.Focused(); got != id {
			t.Fatalf("focus = %q, want %q", got, id)
		}
	}
	h.Focus("calendar/next")
	must(t, h.Press("tab"))
	checkFocus("calendar/grid/2026-01-31")
	must(t, h.Press("right"))
	checkFocus("calendar/grid/2026-02-01")
	if len(choices) != 0 || !slices.Equal(months, []Date{DateOf(2026, time.February, 1)}) {
		t.Fatalf("after Right choices = %v, months = %v", choices, months)
	}
	must(t, h.Press("shift-pageup"))
	checkFocus("calendar/grid/2025-02-01")
	must(t, h.Press("home"))
	checkFocus("calendar/grid/2025-01-26")
	must(t, h.Press("end"))
	checkFocus("calendar/grid/2025-02-01")
	must(t, h.Press("space"))
	want := DateOf(2025, time.February, 1)
	if !slices.Equal(choices, []Date{want}) {
		t.Fatalf("after Space choices = %v, want %v", choices, []Date{want})
	}
	must(t, h.Press("tab"))
	checkFocus("after")
	must(t, h.Press("shift-tab"))
	checkFocus("calendar/grid/2025-02-01")
	if got := h.Errors(); len(got) != 0 {
		t.Fatalf("headless errors = %v", got)
	}
}

func TestCalendarConstraintsAndAgent(t *testing.T) { inModes(t, testCalendarConstraintsAndAgent) }

func testCalendarConstraintsAndAgent(t *testing.T, headless func(*testing.T, View) *Headless) {
	selected := DateOf(2026, time.January, 3)
	lo, hi := DateOf(2026, time.January, 16), DateOf(2026, time.January, 20)
	var changes int
	view := newView(func(*Cx) Element {
		return Div().Column().LayoutDirection(LayoutDirectionRightToLeft).Child(
			Calendar("dates", selected).Min(lo).Max(hi).
				Unavailable(func(d Date) bool { return d.Day() == 16 }).
				OnChange(func(_ *Cx, value Date) { selected = value; changes++ }),
		)
	})
	h := headless(t, view)
	fitID, blockedID := "dates/grid/2026-01-17", "dates/grid/2026-01-16"
	h.Focus("dates/month") // previous and next are outside the allowed months
	must(t, h.Press("tab"))
	if got := h.Focused(); got != fitID {
		t.Fatalf("initial focus = %q, want %q", got, fitID)
	}
	must(t, h.Press("right")) // backwards in RTL
	if got := h.Focused(); got != blockedID {
		t.Fatalf("RTL Right focus = %q, want unavailable %q", got, blockedID)
	}
	if node := h.Find(blockedID); node == nil || !node.Disabled || !node.Focused ||
		node.Description != "Unavailable" || slices.Contains(node.Actions, agent.OpActivate) {
		t.Fatalf("unavailable day = %+v", node)
	}
	must(t, h.Press("enter"))
	must(t, h.Press("right")) // out of bounds
	if changes != 0 || h.Focused() != blockedID {
		t.Fatalf("unavailable day activated or escaped bounds: changes %d, focus %q", changes, h.Focused())
	}
	interact := hello(t, h, agent.CapInteract)
	mutate := hello(t, h, agent.CapMutate)
	act := func(c *agent.Client, id, op string) error {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: op})
		return err
	}
	var e *agent.Error
	if err := act(interact, fitID, agent.OpActivate); !errors.As(err, &e) || e.Code != agent.ErrDenied {
		t.Fatalf("Interact activate produced %v, want denied", err)
	}
	if err := act(mutate, fitID, agent.OpSelect); !errors.As(err, &e) || e.Code != agent.ErrBadRequest {
		t.Fatalf("calendar select produced %v, want bad_request", err)
	}
	must(t, act(mutate, fitID, agent.OpActivate))
	if changes != 1 || selected != lo.AddDays(1) || h.Focused() != fitID {
		t.Fatalf("Mutate did not choose: changes = %d, selected = %v, focus = %q", changes, selected, h.Focused())
	}
	if got := h.Errors(); len(got) != 0 {
		t.Fatalf("headless errors = %v", got)
	}
}

func TestCalendarGridSemantics(t *testing.T) { inModes(t, testCalendarGridSemantics) }

func testCalendarGridSemantics(t *testing.T, headless func(*testing.T, View) *Headless) {
	day := DateOf(2026, time.January, 31)
	view := newView(func(*Cx) Element {
		return Calendar("calendar", day).Locale(Locale{RegionalFormat: "en-US"}).
			FirstWeekday(time.Monday).
			DayContent(func(_ *Cx, _ Date, state DayState) Element {
				if state.Selected {
					return Text("Decorated date")
				}
				return nil
			})
	})
	h := headless(t, view)
	grid := h.Find("calendar/grid")
	if grid == nil || grid.Role != string(RoleGrid) || grid.RowCount == nil || *grid.RowCount != 7 ||
		grid.ColumnCount == nil || *grid.ColumnCount != 7 || len(grid.Children) != 7 {
		t.Fatalf("calendar grid = %+v", grid)
	}
	for i, row := range grid.Children {
		if row.Role != string(RoleRow) || row.RowIndex == nil || *row.RowIndex != i || len(row.Children) != 7 {
			t.Fatalf("row %d = %+v", i, row)
		}
		for j, cell := range row.Children {
			if cell.RowIndex == nil || *cell.RowIndex != i || cell.ColumnIndex == nil || *cell.ColumnIndex != j {
				t.Fatalf("cell %d/%d = %+v", i, j, cell)
			}
		}
	}
	if first := grid.Children[0].Children[0]; first.Label != "Monday" || first.Role != string(RoleColumnHeader) {
		t.Fatalf("first weekday = %+v", first)
	}
	cell := h.Find("calendar/grid/2026-01-31")
	if cell == nil || cell.Role != string(RoleGridCell) || !cell.Selected || cell.Value != "2026-01-31" ||
		cell.Label != "Saturday, January 31, 2026" || len(cell.Children) != 0 {
		t.Fatalf("selected day = %+v", cell)
	}
	if got := h.Errors(); len(got) != 0 {
		t.Fatalf("headless errors = %v", got)
	}
}

func TestCalendarYearList(t *testing.T) { inModes(t, testCalendarYearList) }

func testCalendarYearList(t *testing.T, headless func(*testing.T, View) *Headless) {
	var months []Date
	view := newView(func(*Cx) Element {
		return Calendar("calendar", DateOf(2026, time.January, 31)).
			OnVisibleMonthChange(func(_ *Cx, month Date) { months = append(months, month) })
	})
	h := headless(t, view)
	must(t, h.Click("calendar/month"))
	if list := h.Find("calendar/years"); list == nil || h.Focused() != list.ID || len(list.Children) >= 40 {
		t.Fatalf("year list = %+v, focus = %s", list, h.Focused())
	}
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	if want := DateOf(2027, time.January, 1); !slices.Equal(months, []Date{want}) {
		t.Fatalf("chosen year months = %v, want %s", months, want)
	}
	if h.Find("calendar/years") != nil || h.Focused() != "calendar/month" {
		t.Fatalf("year list should close and return to title, focus = %s", h.Focused())
	}
	if got := h.Errors(); len(got) != 0 {
		t.Fatalf("headless errors = %v", got)
	}
}

func TestCalendarDateFormatting(t *testing.T) {
	d := DateOf(2026, time.January, 31)
	for _, tt := range []struct {
		locale string
		kind   cldr.DatePattern
		want   string
	}{
		{"en-US", cldr.FullDate, "Saturday, January 31, 2026"},
		{"fr-FR", cldr.FullDate, "samedi 31 janvier 2026"},
		{"zh-TW", cldr.MonthYear, "2026年1月"},
	} {
		if got := formatCalendarDate(d, cldr.DateLocale(tt.locale), tt.kind); got != tt.want {
			t.Errorf("%s format = %q, want %q", tt.locale, got, tt.want)
		}
	}
}

func TestCalendarDefaultYearBoundsAndNoDefaultsAlloc(t *testing.T) {
	// Default window with no Min/Max is fixed 1900..2100.
	if got := calendarYearsBounds(Date{}, Date{}, DateOf(2026, time.January, 1)); got.min != 1900 || got.max != 2100 || got.Len() != 201 {
		t.Fatalf("default calendarYearsBounds = %+v (len %d), want 1900..2100 (201)", got, got.Len())
	}
	// Out-of-range value/anchor/focused/display years expand the default window without truncating.
	if got := calendarYearsBounds(Date{}, Date{}, DateOf(1850, time.June, 1), DateOf(2150, time.June, 1)); got.min != 1850 || got.max != 2150 {
		t.Fatalf("expanded calendarYearsBounds = %+v, want 1850..2150", got)
	}
	// Explicit Min or Max disables implicit default cropping and preserves exact given bounds.
	if got := calendarYearsBounds(DateOf(2020, time.January, 1), Date{}, DateOf(1850, time.January, 1)); got.min != 2020 || got.max != lastDateYear {
		t.Fatalf("explicit Min calendarYearsBounds = %+v, want 2020..9999", got)
	}
	if got := calendarYearsBounds(Date{}, DateOf(2030, time.December, 31), DateOf(2200, time.January, 1)); got.min != 1 || got.max != 2030 {
		t.Fatalf("explicit Max calendarYearsBounds = %+v, want 1..2030", got)
	}
	if got := calendarYearsBounds(DateOf(1700, time.January, 1), DateOf(2300, time.December, 31)); got.min != 1700 || got.max != 2300 {
		t.Fatalf("explicit Min+Max calendarYearsBounds = %+v, want 1700..2300", got)
	}

	// Headless check: historical value 1850-01-15 stays selectable in the year picker, and root avoids extra Style alloc.
	var months []Date
	view := newView(func(*Cx) Element {
		return Calendar("calendar", DateOf(1850, time.January, 15)).
			OnVisibleMonthChange(func(_ *Cx, month Date) { months = append(months, month) })
	})
	h := NewHeadless(view, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	must(t, h.Click("calendar/month"))
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	if want := DateOf(1851, time.January, 1); !slices.Equal(months, []Date{want}) {
		t.Fatalf("historical year picker months = %v, want [%s]", months, want)
	}
	// Verify root typography defaults live directly on root.style (no separate heap Style allocation).
	h.do(func() {
		n := h.w.presented.byID.get("calendar")
		if n == nil || n.style.set[0]&(sFontSize|sWeight|sLineHeight) != sFontSize|sWeight|sLineHeight {
			t.Fatalf("calendar root missing inline typography defaults: %v", n)
		}
	})
	noErrors(t, h)

	// Verify DateField popup dialog also applies typography directly on popup.style.
	dv := newView(func(*Cx) Element {
		return DateField("df", DateOf(2026, time.May, 1)).Locale(Locale{RegionalFormat: "en-US"})
	})
	hd := NewHeadless(dv, HeadlessOptions{Width: 480, Height: 440, verifyIncremental: true})
	defer hd.Close()
	hd.Focus("df/month")
	must(t, hd.Press("alt-down"))
	hd.do(func() {
		pop := hd.w.presented.byID.get("df/calendar-dialog")
		if pop == nil || pop.style.set[0]&(sFontSize|sWeight|sLineHeight) != sFontSize|sWeight|sLineHeight {
			t.Fatalf("date popup missing inline typography defaults: %v", pop)
		}
	})
	noErrors(t, hd)
}
