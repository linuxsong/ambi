package calendar_test

import (
	"testing"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type stringsChildComp struct {
	builds *int
}

func (c *stringsChildComp) Build(cx *core.Cx) core.Element {
	if !core.IsVerifyReadOnly(cx) {
		*c.builds++
	}
	return core.Column(
		calendar.TimeField(calendar.TimeOfDay{}).
			ID("tf").
			HourCycle(core.HourCycle24).
			Element(),
		calendar.Calendar(calendar.DateOf(2025, 1, 15)).
			ID("calendar-probe").
			Min(calendar.DateOf(2025, 1, 1)).
			Element(),
	)
}

func TestCalendarStringsScopeAndOracle(t *testing.T) {
	t.Parallel()

	def := calendar.DefaultStrings()
	if def.Calendar != "Calendar" ||
		def.CalendarYears != "Years" ||
		def.CalendarUnavailable != "Unavailable" ||
		def.CalendarSelectableRange != "Selectable dates: {min} to {max}" ||
		def.CalendarSelectableFrom != "Selectable dates: from {min}" ||
		def.CalendarSelectableUntil != "Selectable dates: until {max}" ||
		def.CalendarNoSelectableDates != "No selectable dates" ||
		def.CalendarEarliestSelectable != "Already at the earliest selectable date" ||
		def.CalendarLatestSelectable != "Already at the latest selectable date" ||
		def.CalendarOutOfRange != "Outside allowed range" ||
		def.DateDraftIncomplete != "Incomplete date" ||
		def.DateInvalidDay != "{monthYear} does not have {day} days" ||
		def.TimeDraftIncomplete != "Incomplete time" ||
		def.ChooseDate != "Choose date" ||
		def.EmptyDate != "Empty" ||
		def.DateRangePlaceholder != "Start date – End date" ||
		def.Clear != "Clear" ||
		def.Now != "Now" ||
		def.Done != "Done" {
		t.Fatalf("unexpected DefaultStrings: %+v", def)
	}

	mode := core.NewState(0)
	tick := core.NewState(0)
	builds := 0
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			var set calendar.StringSet
			switch mode.Get(cx) {
			case 0:
				set = calendar.StringSet{}
			case 1:
				set = calendar.NewStrings(calendar.DefaultStrings())
			case 2:
				set = calendar.NewStrings(calendar.Strings{})
			case 3:
				set = calendar.NewStrings(calendar.Strings{
					EmptyDate: "Unset", Calendar: "Agenda", CalendarYears: "Choose year",
					CalendarSelectableFrom: "Available from {min}",
				})
			case 4:
				set = calendar.NewStrings(calendar.Strings{
					EmptyDate: "None", Calendar: "Planner", CalendarYears: "Pick year",
					CalendarSelectableFrom: "Start {min}",
				})
			}
			return core.Column(
				calendar.WithStrings(set, core.Mount(func(*core.InitContext) *stringsChildComp {
					return &stringsChildComp{builds: &builds}
				})),
				calendar.WithStrings(set, nil),
			)
		}),
		dev.WithSize(420, 460),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	assertEmptyText := func(want string) {
		t.Helper()
		h.Settle()
		seg, ok := h.Find("tf/hour")
		if !ok || seg.ValueText() != want {
			t.Fatalf("tf/hour ValueText = %q (ok=%v), want %q", seg.ValueText(), ok, want)
		}
	}

	assertEmptyText("Empty")
	calendarRoot, ok := h.Find("calendar-probe")
	if !ok || calendarRoot.Label() != "Calendar" {
		t.Fatalf("default Calendar root label = %q (ok=%v)", calendarRoot.Label(), ok)
	}
	calendarGrid, ok := h.Find("calendar-probe/grid")
	if !ok || calendarGrid.Description() != "Selectable dates: from Wednesday, January 1, 2025" {
		t.Fatalf("default Calendar grid description = %q (ok=%v)", calendarGrid.Description(), ok)
	}
	if err := h.ClickPath("calendar-probe/month"); err != nil {
		t.Fatalf("open default years: %v", err)
	}
	years, ok := h.Find("calendar-probe/years")
	if !ok || years.Label() != "Years" {
		t.Fatalf("default years label = %q (ok=%v)", years.Label(), ok)
	}
	h.Press(core.KeyEscape)
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}
	baseBuilds := builds

	// Equivalent zero / default / empty sets must not trigger rebuilds.
	for _, m := range []int{1, 2} {
		mode.Set(m)
		h.Frame()
		assertEmptyText("Empty")
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("mode %d VerifyIncremental: %v", m, err)
		}
	}
	tick.Set(1)
	h.Frame()
	if builds != baseBuilds {
		t.Fatalf("default StringSet rebuilt child: got %d, want %d", builds, baseBuilds)
	}

	// Custom EmptyDate updates descendant TimeField immediately.
	mode.Set(3)
	h.Frame()
	assertEmptyText("Unset")
	calendarRoot, _ = h.Find("calendar-probe")
	calendarGrid, _ = h.Find("calendar-probe/grid")
	if calendarRoot.Label() != "Agenda" || calendarGrid.Description() != "Available from Wednesday, January 1, 2025" {
		t.Fatalf("custom Calendar probes: label=%q description=%q", calendarRoot.Label(), calendarGrid.Description())
	}
	if err := h.ClickPath("calendar-probe/month"); err != nil {
		t.Fatalf("open custom years: %v", err)
	}
	years, _ = h.Find("calendar-probe/years")
	if years.Label() != "Choose year" {
		t.Fatalf("custom years label = %q", years.Label())
	}
	h.Press(core.KeyEscape)
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 3 VerifyIncremental: %v", err)
	}
	mode.Set(4)
	h.Frame()
	assertEmptyText("None")
	calendarRoot, _ = h.Find("calendar-probe")
	calendarGrid, _ = h.Find("calendar-probe/grid")
	if calendarRoot.Label() != "Planner" || calendarGrid.Description() != "Start Wednesday, January 1, 2025" {
		t.Fatalf("second custom Calendar probes: label=%q description=%q", calendarRoot.Label(), calendarGrid.Description())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 4 VerifyIncremental: %v", err)
	}
}
