package calendar_test

import (
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func calendarTestDate(year int, month time.Month, day int) calendar.Date {
	return calendar.DateOf(year, month, day)
}

func calendarTestHost(t *testing.T, root core.Element, extraOptions ...dev.HeadlessOption) *dev.Headless {
	t.Helper()
	headless := calendarTestUnsettledHost(t, root, extraOptions...)
	headless.Settle()
	return headless
}

func calendarTestUnsettledHost(t *testing.T, root core.Element, extraOptions ...dev.HeadlessOption) *dev.Headless {
	t.Helper()
	options := append([]dev.HeadlessOption{
		dev.WithSize(420, 460),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	}, extraOptions...)
	headless := dev.NewHeadless(root, options...)
	t.Cleanup(headless.Close)
	t.Cleanup(func() {
		if err := headless.VerifyIncremental(); err != nil {
			t.Errorf("incremental verification: %v", err)
		}
		if errors := headless.Errors(); len(errors) != 0 {
			t.Errorf("headless errors: %v", errors)
		}
	})
	return headless
}

func calendarTestNode(t *testing.T, headless *dev.Headless, identifier string) core.SemNode {
	t.Helper()
	node, ok := headless.Find(identifier)
	if !ok {
		t.Fatalf("semantic node %q not found in:\n%s", identifier, headless.SemanticTree().String())
	}
	return node
}

func calendarTestFocus(t *testing.T, headless *dev.Headless, identifier string) core.SemNode {
	t.Helper()
	node := calendarTestNode(t, headless, identifier)
	headless.Focus(node.NodeID())
	headless.Settle()
	if headless.FocusedNode() != node.NodeID() {
		t.Fatalf("focus %q: got node %d, want %d", identifier, headless.FocusedNode(), node.NodeID())
	}
	return node
}

type calendarTestOption struct {
	semantic core.SemNode
	bounds   core.Rect
}

func (option calendarTestOption) Label() string {
	return option.semantic.Label()
}

func (option calendarTestOption) Bounds() core.Rect {
	return option.bounds
}

func (option calendarTestOption) HasAction(want string) bool {
	return option.semantic.HasAction(want)
}

func calendarTestActiveOption(t *testing.T, headless *dev.Headless) calendarTestOption {
	t.Helper()
	const identifier = "calendar/years"
	list := calendarTestNode(t, headless, identifier)
	activeIdentifier := list.ActiveDescendantID()
	if activeIdentifier == "" {
		t.Fatalf("%s has no active descendant", identifier)
	}
	inspection, err := dev.InspectPath(headless, strings.TrimPrefix(activeIdentifier, "__ambi_ad:"))
	if err != nil || inspection.Role != core.RoleOption {
		t.Fatalf("active descendant %q does not resolve to a RoleOption: %+v, %v", activeIdentifier, inspection, err)
	}
	var semantic core.SemNode
	for child := range list.Children() {
		if child.Role() == core.RoleOption && child.NodeID() == inspection.NodeID {
			if semantic.Valid() {
				t.Fatalf("active descendant %q matches multiple RoleOptions", activeIdentifier)
			}
			semantic = child
		}
	}
	if !semantic.Valid() {
		t.Fatalf("active descendant %q has no semantic RoleOption projection", activeIdentifier)
	}
	return calendarTestOption{semantic: semantic, bounds: inspection.Bounds}
}

func TestCalendarGridMathRTLAndYears(t *testing.T) {
	value := core.NewState(calendarTestDate(2025, time.January, 15))
	minimum := core.NewState(calendar.Date{})
	maximum := core.NewState(calendar.Date{})
	var changes []calendar.Date
	var visibleMonths []calendar.Date
	headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
		return calendar.Calendar(value.Get(cx)).ID("calendar").Min(minimum.Get(cx)).Max(maximum.Get(cx)).
			OnChange(func(_ *core.Cx, next calendar.Date) {
				changes = append(changes, next)
				value.Set(next)
			}).OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) {
			visibleMonths = append(visibleMonths, month)
		}).Element()
	}))
	grid := calendarTestNode(t, headless, "calendar/grid")
	if rows, ok := grid.RowCount(); !ok || rows != 7 {
		t.Fatalf("grid rows = %d, %v; want 7", rows, ok)
	}
	if columns, ok := grid.ColumnCount(); !ok || columns != 7 {
		t.Fatalf("grid columns = %d, %v; want 7", columns, ok)
	}
	if grid.ChildCount() != 7 || grid.Child(1).ChildCount() != 7 {
		t.Fatalf("grid shape = %d rows, first date row has %d cells", grid.ChildCount(), grid.Child(1).ChildCount())
	}
	calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
	headless.Press(core.KeyRight)
	focused := calendarTestNode(t, headless, "calendar/grid/2025-01-16")
	if headless.FocusedNode() != focused.NodeID() || len(changes) != 0 {
		t.Fatalf("Right moved focus=%d changes=%v; want %d and no selection", headless.FocusedNode(), changes, focused.NodeID())
	}
	headless.Press(core.KeyEnter)
	if len(changes) != 1 || changes[0] != calendarTestDate(2025, time.January, 16) {
		t.Fatalf("Enter changes = %v", changes)
	}
	if err := headless.ClickPath("calendar/month"); err != nil {
		t.Fatalf("open years: %v", err)
	}
	years := calendarTestNode(t, headless, "calendar/years")
	if years.Role() != core.RoleListBox || years.Label() != "Years" || headless.FocusedNode() != years.NodeID() {
		t.Fatalf("years role=%q label=%q focused=%d node=%d", years.Role(), years.Label(), headless.FocusedNode(), years.NodeID())
	}
	if years.ChildCount() >= 201 {
		t.Fatalf("year list mounted all rows: %d", years.ChildCount())
	}
	headless.Press(core.KeyEnd)
	years = calendarTestNode(t, headless, "calendar/years")
	if headless.FocusedNode() != years.NodeID() || years.ActiveDescendantID() == "" {
		t.Fatalf("End focus=%d list=%d active descendant=%q", headless.FocusedNode(), years.NodeID(), years.ActiveDescendantID())
	}
	headless.Press(core.KeyEscape)
	month := calendarTestNode(t, headless, "calendar/month")
	if headless.FocusedNode() != month.NodeID() {
		t.Fatalf("Escape focus=%d, want month %d", headless.FocusedNode(), month.NodeID())
	}
	if err := headless.ClickPath("calendar/month"); err != nil {
		t.Fatalf("reopen years: %v", err)
	}
	headless.Press(core.KeyDown, core.ModifierControl)
	headless.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
	headless.SendKey(core.KeyEvent{Key: "a"})
	headless.Settle()
	calendarTestNode(t, headless, "calendar/years")
	headless.Press(core.KeyHome)
	if active := calendarTestActiveOption(t, headless); active.Label() != "1900" {
		t.Fatalf("Home year = %q, want 1900", active.Label())
	}
	headless.Press(core.KeyEnd)
	headless.Press(core.KeyPageUp)
	if active := calendarTestActiveOption(t, headless); active.Label() != "2094" {
		t.Fatalf("PageUp year = %q, want 2094", active.Label())
	}
	headless.Press(core.KeyUp)
	if active := calendarTestActiveOption(t, headless); active.Label() != "2093" {
		t.Fatalf("Up year = %q, want 2093", active.Label())
	}
	if err := headless.ClickPath("calendar/month"); err != nil {
		t.Fatalf("close years from title: %v", err)
	}
	calendarTestNode(t, headless, "calendar/grid/2025-01-16")
	if err := headless.ClickPath("calendar/month"); err != nil {
		t.Fatalf("reopen years after title toggle: %v", err)
	}
	headless.Press(core.KeyPageDown)
	years = calendarTestNode(t, headless, "calendar/years")
	if headless.FocusedNode() != years.NodeID() || calendarTestActiveOption(t, headless).Label() != "2031" {
		t.Fatalf("PageDown did not move the virtual year cursor")
	}
	maximum.Set(calendarTestDate(2026, time.December, 31))
	headless.Settle()
	years = calendarTestNode(t, headless, "calendar/years")
	active := calendarTestActiveOption(t, headless)
	if headless.FocusedNode() != years.NodeID() || active.Label() != "2026" || active.HasAction("focus") {
		t.Fatalf("runtime year clamp focus=%d active=%q rowFocus=%v", headless.FocusedNode(), active.Label(), active.HasAction("focus"))
	}
	headless.Press(core.KeyEnter)
	focused = calendarTestNode(t, headless, "calendar/grid/2026-01-16")
	if headless.FocusedNode() != focused.NodeID() || value.Peek() != calendarTestDate(2025, time.January, 16) || len(changes) != 1 {
		t.Fatalf("year selection focus=%d value=%v changes=%v", headless.FocusedNode(), value.Peek(), changes)
	}
	if len(visibleMonths) != 1 || visibleMonths[0] != calendarTestDate(2026, time.January, 1) {
		t.Fatalf("year selection visible-month callbacks = %v", visibleMonths)
	}
	if err := headless.ClickPath("calendar/month"); err != nil {
		t.Fatalf("open years for pointer selection: %v", err)
	}
	active = calendarTestActiveOption(t, headless)
	inspection, err := dev.InspectPath(headless, "calendar/years")
	if err != nil || inspection.Scroll == nil || inspection.Scroll.Offset.Y <= 0 || inspection.Scroll.ContentSize.Height <= inspection.Scroll.Viewport.Height {
		t.Fatalf("active year did not scroll into the virtual viewport: scroll=%+v err=%v", inspection.Scroll, err)
	}
	headless.ClickAt(active.Bounds().Center())
	if _, ok := headless.Find("calendar/grid/2026-01-16"); !ok {
		t.Fatalf("year pointer selection failed: active=%q bounds=%+v focused=%d errors=%v", active.Label(), active.Bounds(), headless.FocusedNode(), headless.Errors())
	}
	calendarTestNode(t, headless, "calendar/grid/2026-01-16")
	if len(visibleMonths) != 1 {
		t.Fatalf("same-month year activation emitted callbacks: %v", visibleMonths)
	}
	t.Run("RTL mirrors horizontal navigation", func(t *testing.T) {
		rightToLeft := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element(), dev.WithDirection(core.LayoutDirectionRightToLeft))
		calendarTestFocus(t, rightToLeft, "calendar/grid/2025-01-15")
		rightToLeft.Press(core.KeyLeft)
		if rightToLeft.FocusedNode() != calendarTestNode(t, rightToLeft, "calendar/grid/2025-01-16").NodeID() {
			t.Fatal("RTL Left did not move to the next date")
		}
		rightToLeft.Press(core.KeyRight)
		if rightToLeft.FocusedNode() != calendarTestNode(t, rightToLeft, "calendar/grid/2025-01-15").NodeID() {
			t.Fatal("RTL Right did not move to the previous date")
		}
	})
	t.Run("leap-day year selection truncates before clamp", func(t *testing.T) {
		var months []calendar.Date
		leap := calendarTestHost(t, calendar.Calendar(calendarTestDate(2024, time.February, 29)).ID("calendar").
			Min(calendarTestDate(2024, time.January, 1)).Max(calendarTestDate(2025, time.February, 15)).
			OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) { months = append(months, month) }).Element())
		if err := leap.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open leap years: %v", err)
		}
		leap.Press(core.KeyDown)
		leap.Press(core.KeyEnter)
		if leap.FocusedNode() != calendarTestNode(t, leap, "calendar/grid/2025-02-15").NodeID() || len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
			t.Fatalf("leap year selection clamp focus=%d months=%v", leap.FocusedNode(), months)
		}
		var lowerMonths []calendar.Date
		lowerClamped := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.June, 15)).ID("calendar").
			Min(calendarTestDate(2024, time.August, 1)).Max(calendarTestDate(2025, time.December, 31)).
			OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) { lowerMonths = append(lowerMonths, month) }).Element())
		if err := lowerClamped.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open lower-clamped years: %v", err)
		}
		lowerClamped.Press(core.KeyUp)
		lowerClamped.Press(core.KeyEnter)
		if lowerClamped.FocusedNode() != calendarTestNode(t, lowerClamped, "calendar/grid/2024-08-01").NodeID() ||
			len(lowerMonths) != 1 || lowerMonths[0] != calendarTestDate(2024, time.August, 1) {
			t.Fatalf("lower-clamped year selection focus=%d months=%v", lowerClamped.FocusedNode(), lowerMonths)
		}
	})
	t.Run("without explicit identity", func(t *testing.T) {
		anonymous := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).Element())
		var monthButton core.SemNode
		for node := range anonymous.SemanticTree().Root().Descendants() {
			if node.Role() == core.RoleGrid {
				if rows, ok := node.RowCount(); !ok || rows != 7 {
					t.Fatal("anonymous grid lost semantics")
				}
			}
			if node.Role() == core.RoleButton && node.Label() == "January 2025" {
				monthButton = node
			}
		}
		if !monthButton.Valid() {
			t.Fatal("anonymous month button not found")
		}
		anonymous.ClickAt(monthButton.Bounds().Center())
		foundYears := false
		for node := range anonymous.SemanticTree().Root().Descendants() {
			if node.Role() == core.RoleListBox && node.Label() == "Years" {
				foundYears = true
			}
		}
		if !foundYears {
			t.Fatal("anonymous year list not found")
		}
	})
}

func calendarTestAssertActions(t *testing.T, node core.SemNode, focus bool) {
	t.Helper()
	if node.HasAction("focus") != focus {
		t.Fatalf("%s focus action = %v, want %v; actions=%v", node.ID(), node.HasAction("focus"), focus, node.ActionCount())
	}
	for _, action := range []string{"activate", "select", "set_value"} {
		if node.HasAction(action) {
			t.Fatalf("%s unexpectedly has %s action", node.ID(), action)
		}
	}
}

func TestCalendarEntryDayAndInvertedBounds(t *testing.T) {
	for _, test := range []struct {
		name           string
		value          calendar.Date
		maximum        calendar.Date
		unavailable    func(calendar.Date) bool
		want           calendar.Date
		wantEntryCalls int
	}{
		{
			name:    "in-range unavailable returns directly",
			value:   calendarTestDate(2025, time.January, 15),
			maximum: calendarTestDate(2025, time.February, 20),
			unavailable: func(day calendar.Date) bool {
				return day == calendarTestDate(2025, time.January, 15)
			},
			want:           calendarTestDate(2025, time.January, 15),
			wantEntryCalls: 0,
		},
		{
			name:    "out-of-range entry scans to an available day",
			value:   calendarTestDate(2025, time.January, 1),
			maximum: calendarTestDate(2025, time.February, 20),
			unavailable: func(day calendar.Date) bool {
				return day == calendarTestDate(2025, time.January, 10)
			},
			want:           calendarTestDate(2025, time.January, 11),
			wantEntryCalls: 2,
		},
		{
			name:           "four hundred unavailable entries retain the clamped boundary",
			value:          calendarTestDate(2025, time.January, 1),
			maximum:        calendarTestDate(2026, time.June, 1),
			unavailable:    func(calendar.Date) bool { return true },
			want:           calendarTestDate(2025, time.January, 10),
			wantEntryCalls: 400,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var firstFrameFocus calendar.Date
			entryCalls := 0
			building := false
			headless := calendarTestUnsettledHost(t, calendar.Calendar(test.value).ID("calendar").
				Min(calendarTestDate(2025, time.January, 10)).Max(test.maximum).
				Unavailable(func(day calendar.Date) bool {
					if !building {
						entryCalls++
					}
					return test.unavailable(day)
				}).DayContent(func(_ *core.Cx, day calendar.Date, state calendar.DayState) core.Element {
				building = true
				if state.Focused {
					firstFrameFocus = day
				}
				return core.Text(day.String())
			}).Element())
			if firstFrameFocus != test.want || entryCalls != test.wantEntryCalls {
				t.Fatalf("first-frame entry = %v entryCalls=%d, want %v and %d", firstFrameFocus, entryCalls, test.want, test.wantEntryCalls)
			}
			for range 4 {
				headless.Press(core.KeyTab)
			}
			entry := calendarTestNode(t, headless, "calendar/grid/"+test.want.String())
			if headless.FocusedNode() != entry.NodeID() || !entry.HasAction("focus") {
				t.Fatalf("Tab entry focus=%d node=%d actions=%d", headless.FocusedNode(), entry.NodeID(), entry.ActionCount())
			}
		})
	}
	t.Run("WithClock zero value uses its clock on the first frame", func(t *testing.T) {
		currentTime := time.Date(2025, time.February, 10, 12, 0, 0, 0, time.UTC)
		var firstFrameFocus calendar.Date
		headless := calendarTestUnsettledHost(t, calendar.WithClock(func() time.Time { return currentTime },
			calendar.Calendar(calendar.Date{}).ID("calendar").
				Min(calendarTestDate(2025, time.January, 1)).Max(calendarTestDate(2025, time.February, 28)).
				DayContent(func(_ *core.Cx, day calendar.Date, state calendar.DayState) core.Element {
					if state.Focused {
						firstFrameFocus = day
					}
					return core.Text(day.String())
				}).Element()))
		want := calendarTestDate(2025, time.February, 10)
		if firstFrameFocus != want {
			t.Fatalf("WithClock first-frame entry = %v, want %v", firstFrameFocus, want)
		}
		for range 4 {
			headless.Press(core.KeyTab)
		}
		if entry := calendarTestNode(t, headless, "calendar/grid/2025-02-10"); headless.FocusedNode() != entry.NodeID() {
			t.Fatalf("WithClock Tab entry focus=%d, want %d", headless.FocusedNode(), entry.NodeID())
		}
	})
	t.Run("same-year inverted bounds disable every date and navigation", func(t *testing.T) {
		monthChanges := 0
		bubbled := 0
		headless := calendarTestHost(t, core.OnKeyDown(func(*core.Cx, core.KeyEvent) bool {
			bubbled++
			return false
		}, calendar.Calendar(calendarTestDate(2025, time.June, 15)).ID("calendar").
			Min(calendarTestDate(2025, time.December, 31)).
			Max(calendarTestDate(2025, time.January, 1)).
			OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()))
		grid := calendarTestNode(t, headless, "calendar/grid")
		if grid.Description() != "No selectable dates" || !grid.HasAction("focus") {
			t.Fatalf("inverted grid description=%q focus=%v", grid.Description(), grid.HasAction("focus"))
		}
		for row := 1; row < grid.ChildCount(); row++ {
			for column := 0; column < grid.Child(row).ChildCount(); column++ {
				cell := grid.Child(row).Child(column)
				if cell.Label() != "" {
					calendarTestAssertActions(t, cell, false)
					if !cell.Disabled() {
						t.Fatalf("inverted cell %s is not disabled", cell.ID())
					}
				}
			}
		}
		for _, identifier := range []string{"calendar/previous", "calendar/month", "calendar/next"} {
			button := calendarTestNode(t, headless, identifier)
			if !button.Disabled() || !button.HasAction("focus") || button.HasAction("activate") {
				t.Fatalf("inverted button %s disabled=%v actions=%d", identifier, button.Disabled(), button.ActionCount())
			}
		}
		calendarTestFocus(t, headless, "calendar/grid")
		for _, key := range []core.KeyName{core.KeyLeft, core.KeyRight, core.KeyUp, core.KeyDown, core.KeyPageUp, core.KeyPageDown, core.KeyHome, core.KeyEnd} {
			headless.Press(key)
		}
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid").NodeID() ||
			calendarTestNode(t, headless, "calendar/month").Label() != "June 2025" ||
			monthChanges != 0 || len(headless.Announcements()) != 0 || bubbled != 0 {
			t.Fatalf("inverted arrow keys focus=%d month=%q months=%d announcements=%v bubbled=%d",
				headless.FocusedNode(), calendarTestNode(t, headless, "calendar/month").Label(),
				monthChanges, headless.Announcements(), bubbled)
		}
	})
}

func TestCalendarNavigationClamp(t *testing.T) {
	t.Run("month arithmetic clamps after end-of-month truncation", func(t *testing.T) {
		value := calendarTestDate(2025, time.January, 31)
		var months []calendar.Date
		var changes int
		headless := calendarTestHost(t, calendar.Calendar(value).ID("calendar").
			Min(calendarTestDate(2025, time.January, 10)).
			Max(calendarTestDate(2025, time.March, 15)).
			OnChange(func(*core.Cx, calendar.Date) { changes++ }).
			OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) { months = append(months, month) }).Element())
		calendarTestFocus(t, headless, "calendar/grid/2025-01-31")
		headless.Press(core.KeyPageDown)
		focused := calendarTestNode(t, headless, "calendar/grid/2025-02-28")
		if headless.FocusedNode() != focused.NodeID() || len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) || changes != 0 {
			t.Fatalf("PageDown focus=%d months=%v changes=%d", headless.FocusedNode(), months, changes)
		}
		headless.Press(core.KeyPageDown)
		focused = calendarTestNode(t, headless, "calendar/grid/2025-03-15")
		if headless.FocusedNode() != focused.NodeID() || len(months) != 2 || changes != 0 {
			t.Fatalf("clamped PageDown focus=%d months=%v changes=%d", headless.FocusedNode(), months, changes)
		}
	})
	t.Run("leap year shift and week navigation", func(t *testing.T) {
		value := calendarTestDate(2024, time.February, 29)
		var bubbled []core.KeyEvent
		headless := calendarTestHost(t, core.Div(calendar.Calendar(value).ID("calendar").FirstWeekday(time.Monday).Element()).
			OnKeyDown(func(_ *core.Cx, event core.KeyEvent) bool {
				bubbled = append(bubbled, event)
				return false
			}))
		calendarTestFocus(t, headless, "calendar/grid/2024-02-29")
		headless.Press(core.KeyRight, core.ModifierControl)
		headless.SendKey(core.KeyEvent{Key: "a"})
		headless.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		headless.Settle()
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2024-02-29").NodeID() {
			t.Fatal("modified, unknown, or repeated discrete key moved the grid")
		}
		if len(bubbled) != 2 || bubbled[0].Key != core.KeyRight || bubbled[0].Modifiers != core.ModifierControl ||
			bubbled[1].Key != "a" || bubbled[1].Modifiers != core.ModifierNone {
			t.Fatalf("parent key bubble events = %+v", bubbled)
		}
		headless.Press(core.KeyPageDown, core.ModifierShift)
		focused := calendarTestNode(t, headless, "calendar/grid/2025-02-28")
		if headless.FocusedNode() != focused.NodeID() {
			t.Fatalf("Shift+PageDown did not truncate leap day")
		}
		headless.Press(core.KeyHome)
		focused = calendarTestNode(t, headless, "calendar/grid/2025-02-24")
		if headless.FocusedNode() != focused.NodeID() {
			t.Fatalf("Home did not use Monday week start")
		}
		headless.Press(core.KeyEnd)
		focused = calendarTestNode(t, headless, "calendar/grid/2025-03-02")
		if headless.FocusedNode() != focused.NodeID() {
			t.Fatalf("End did not use Monday week end")
		}
		headless.Press(core.KeyUp)
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-02-23").NodeID() {
			t.Fatal("Up did not move back one week")
		}
		headless.Press(core.KeyDown)
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-03-02").NodeID() {
			t.Fatal("Down did not move forward one week")
		}
		headless.Press(core.KeyPageUp, core.ModifierShift)
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2024-03-02").NodeID() {
			t.Fatal("Shift+PageUp did not move back one year")
		}
		headless.Press(core.KeyPageUp)
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2024-02-02").NodeID() {
			t.Fatal("PageUp did not move back one month")
		}
	})
	for _, test := range []struct {
		name  string
		value calendar.Date
		key   core.KeyName
		id    string
		valid int
		blank int
	}{
		{"first date", calendarTestDate(1, time.January, 1), core.KeyLeft, "calendar/grid/0001-01-01", 41, 1},
		{"last date", calendarTestDate(9999, time.December, 31), core.KeyRight, "calendar/grid/9999-12-31", 34, 8},
	} {
		t.Run(test.name, func(t *testing.T) {
			contentCalls := 0
			tick := core.NewState(0)
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				_ = tick.Get(cx)
				contentCalls = 0
				return calendar.Calendar(test.value).ID("calendar").
					DayContent(func(_ *core.Cx, day calendar.Date, _ calendar.DayState) core.Element {
						if day.IsZero() {
							t.Fatal("DayContent called for blank endpoint cell")
						}
						contentCalls++
						return core.Text("day")
					}).Element()
			}))
			grid := calendarTestNode(t, headless, "calendar/grid")
			tick.Set(1)
			headless.Frame()
			validCells, blankCells := 0, 0
			for row := 1; row < grid.ChildCount(); row++ {
				for column := 0; column < grid.Child(row).ChildCount(); column++ {
					if grid.Child(row).Child(column).Label() == "" {
						blankCells++
					} else {
						validCells++
					}
				}
			}
			if grid.ChildCount() != 7 || contentCalls != test.valid || validCells != test.valid || blankCells != test.blank {
				t.Fatalf("endpoint grid rows=%d DayContent=%d valid=%d blank=%d", grid.ChildCount(), contentCalls, validCells, blankCells)
			}
			calendarTestFocus(t, headless, test.id)
			headless.Press(test.key)
			if headless.FocusedNode() != calendarTestNode(t, headless, test.id).NodeID() {
				t.Fatalf("endpoint navigation wrapped or moved focus")
			}
		})
	}
}

func TestCalendarSelectionAndReadOnly(t *testing.T) {
	value := core.NewState(calendarTestDate(2025, time.January, 15))
	var changes []calendar.Date
	headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
		return calendar.Calendar(value.Get(cx)).ID("calendar").OnChange(func(_ *core.Cx, next calendar.Date) {
			changes = append(changes, next)
			value.Set(next)
		}).Element()
	}))
	calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
	headless.Press(core.KeyRight)
	if len(changes) != 0 {
		t.Fatal("navigation implicitly selected a date")
	}
	headless.Press(core.KeyEnter)
	headless.Press(core.KeySpace)
	if len(changes) != 1 || changes[0] != calendarTestDate(2025, time.January, 16) {
		t.Fatalf("Enter/Space changes = %v, want one January 16 change", changes)
	}
	if err := headless.ClickPath("calendar/grid/2025-01-17"); err != nil {
		t.Fatalf("click date: %v", err)
	}
	if !headless.PerformAction("calendar/grid/2025-01-18", "activate", "") {
		t.Fatal("semantic activate rejected an available date")
	}
	headless.Settle()
	if len(changes) != 3 || changes[1].Day() != 17 || changes[2].Day() != 18 {
		t.Fatalf("click/AX changes = %v", changes)
	}
	if !headless.PerformAction("calendar/grid/2025-01-19", "select", "") ||
		!headless.PerformAction("calendar/grid/2025-01-20", "set_value", "2025-01-20") {
		t.Fatal("semantic select or set_value rejected an available date")
	}
	headless.Settle()
	if len(changes) != 5 || changes[3].Day() != 19 || changes[4].Day() != 20 {
		t.Fatalf("semantic select/set_value changes = %v", changes)
	}
	if headless.PerformAction("calendar/grid/2025-01-20", "set_value", "not-a-date") ||
		headless.PerformAction("calendar/grid/2025-01-20", "set_value", "2025-01-21") || len(changes) != 5 {
		t.Fatal("semantic set_value accepted invalid or mismatched input")
	}
	t.Run("read only", func(t *testing.T) {
		readOnlyChanges := 0
		readOnly := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			ReadOnly(true).OnChange(func(*core.Cx, calendar.Date) { readOnlyChanges++ }).Element())
		cell := calendarTestFocus(t, readOnly, "calendar/grid/2025-01-15")
		calendarTestAssertActions(t, cell, true)
		readOnly.Press(core.KeyRight)
		if readOnly.FocusedNode() != calendarTestNode(t, readOnly, "calendar/grid/2025-01-16").NodeID() {
			t.Fatal("ReadOnly prevented date browsing")
		}
		readOnly.Press(core.KeyEnter)
		_ = readOnly.ClickPath("calendar/grid/2025-01-17")
		if readOnlyChanges != 0 {
			t.Fatalf("ReadOnly changes = %d", readOnlyChanges)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		disabledChanges := 0
		disabled := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			Disabled(true).OnChange(func(*core.Cx, calendar.Date) { disabledChanges++ }).Element())
		cell := calendarTestNode(t, disabled, "calendar/grid/2025-01-15")
		calendarTestAssertActions(t, cell, false)
		if disabled.PerformAction("calendar/grid/2025-01-15", "focus", "") || disabledChanges != 0 {
			t.Fatal("Disabled calendar accepted focus or selection")
		}
	})
}

func TestCalendarBoundaryAnnouncementRepeat(t *testing.T) {
	var bubbled int
	headless := calendarTestHost(t, core.OnKeyDown(func(*core.Cx, core.KeyEvent) bool {
		bubbled++
		return false
	}, calendar.Calendar(calendarTestDate(2025, time.January, 10)).ID("calendar").
		Min(calendarTestDate(2025, time.January, 10)).
		Max(calendarTestDate(2025, time.January, 20)).Element()))
	calendarTestFocus(t, headless, "calendar/grid/2025-01-10")
	send := func(key core.KeyName, repeat bool) {
		headless.SendKey(core.KeyEvent{Key: key, Repeat: repeat})
		headless.Settle()
	}
	send(core.KeyLeft, false)
	announcements := headless.Announcements()
	if len(announcements) != 1 || announcements[0].Text != "Already at the earliest selectable date" || announcements[0].Politeness != core.LivePolite {
		t.Fatalf("first boundary announcements = %+v", announcements)
	}
	send(core.KeyLeft, true)
	send(core.KeyLeft, true)
	if len(headless.Announcements()) != 1 {
		t.Fatal("same held keystroke repeated the boundary announcement")
	}
	send(core.KeyLeft, false)
	if len(headless.Announcements()) != 2 {
		t.Fatal("new non-repeat keystroke did not re-announce")
	}
	send(core.KeyRight, true)
	send(core.KeyLeft, true)
	send(core.KeyLeft, true)
	if len(headless.Announcements()) != 3 {
		t.Fatalf("first held collision after movement announcements = %+v", headless.Announcements())
	}
	send(core.KeyLeft, true)
	if len(headless.Announcements()) != 3 || bubbled != 0 {
		t.Fatalf("repeat dedup or key consumption failed: announcements=%d bubbled=%d", len(headless.Announcements()), bubbled)
	}
	calendarTestFocus(t, headless, "calendar/grid/2025-01-20")
	send(core.KeyRight, false)
	announcements = headless.Announcements()
	if len(announcements) != 4 || announcements[3].Text != "Already at the latest selectable date" {
		t.Fatalf("latest boundary announcements = %+v", announcements)
	}
}

func TestCalendarRuntimeConstraintFocus(t *testing.T) {
	t.Run("grid clamp and unavailable replacement", func(t *testing.T) {
		minimum := core.NewState(calendarTestDate(2025, time.January, 1))
		maximum := calendarTestDate(2025, time.February, 28)
		value := calendarTestDate(2025, time.January, 15)
		unavailableMode := core.NewState(0)
		monthChanges := 0
		changes := 0
		unavailableCalls := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(value).ID("calendar").Min(minimum.Get(cx)).Max(maximum).
				Unavailable(func(day calendar.Date) bool {
					unavailableCalls++
					if unavailableMode.Get(cx) == 0 {
						return day.Day() == 21
					}
					return day.Day() == 22
				}).
				OnChange(func(*core.Cx, calendar.Date) { changes++ }).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		}))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		minimum.Set(calendarTestDate(2025, time.January, 20))
		headless.Settle()
		focused := calendarTestNode(t, headless, "calendar/grid/2025-01-20")
		if headless.FocusedNode() != focused.NodeID() || monthChanges != 0 || changes != 0 {
			t.Fatalf("runtime clamp focus=%d months=%d changes=%d", headless.FocusedNode(), monthChanges, changes)
		}
		before := headless.FocusedNode()
		unavailableCalls = 0
		unavailableMode.Set(1)
		headless.Settle()
		if headless.FocusedNode() != before || unavailableCalls == 0 || unavailableCalls > 42 || monthChanges != 0 || changes != 0 {
			t.Fatalf("Unavailable replacement focus=%d calls=%d months=%d changes=%d", headless.FocusedNode(), unavailableCalls, monthChanges, changes)
		}
		if !calendarTestNode(t, headless, "calendar/grid/2025-01-22").Disabled() ||
			calendarTestNode(t, headless, "calendar/grid/2025-01-21").Disabled() {
			t.Fatal("visible cells did not use the replacement Unavailable predicate")
		}
	})
	t.Run("header focus is not forcibly moved", func(t *testing.T) {
		minimum := core.NewState(calendarTestDate(2025, time.January, 1))
		monthChanges := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				Min(minimum.Get(cx)).Max(calendarTestDate(2025, time.March, 31)).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		}))
		next := calendarTestFocus(t, headless, "calendar/next")
		minimum.Set(calendarTestDate(2025, time.January, 20))
		headless.Settle()
		if headless.FocusedNode() != next.NodeID() || monthChanges != 0 {
			t.Fatalf("header runtime constraint focus=%d months=%d", headless.FocusedNode(), monthChanges)
		}
	})
	t.Run("enter and leave inverted bounds", func(t *testing.T) {
		minimum := core.NewState(calendarTestDate(2025, time.January, 1))
		maximum := core.NewState(calendarTestDate(2025, time.February, 28))
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				Min(minimum.Get(cx)).Max(maximum.Get(cx)).Element()
		}))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		minimum.Set(calendarTestDate(2025, time.March, 1))
		headless.Settle()
		grid := calendarTestNode(t, headless, "calendar/grid")
		if headless.FocusedNode() != grid.NodeID() || grid.Description() != "No selectable dates" || len(headless.Announcements()) != 0 {
			t.Fatalf("inverted transition focus=%d description=%q announcements=%v", headless.FocusedNode(), grid.Description(), headless.Announcements())
		}
		minimum.Set(calendarTestDate(2025, time.January, 20))
		headless.Settle()
		focused := calendarTestNode(t, headless, "calendar/grid/2025-01-20")
		if headless.FocusedNode() != focused.NodeID() || len(headless.Announcements()) != 0 {
			t.Fatalf("inverted exit focus=%d announcements=%v", headless.FocusedNode(), headless.Announcements())
		}
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years before inverted bounds: %v", err)
		}
		minimum.Set(calendarTestDate(2025, time.March, 1))
		headless.Settle()
		grid = calendarTestNode(t, headless, "calendar/grid")
		if headless.FocusedNode() != grid.NodeID() || grid.Description() != "No selectable dates" {
			t.Fatalf("year-to-inverted transition focus=%d description=%q", headless.FocusedNode(), grid.Description())
		}
	})
}

func TestCalendarMonthButtonsAtBounds(t *testing.T) {
	t.Run("activation into boundary preserves button focus", func(t *testing.T) {
		var months []calendar.Date
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.February, 15)).ID("calendar").
			Min(calendarTestDate(2025, time.January, 1)).Max(calendarTestDate(2025, time.March, 31)).
			OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) { months = append(months, month) }).Element())
		calendarTestFocus(t, headless, "calendar/previous")
		if err := headless.ClickPath("calendar/previous"); err != nil {
			t.Fatalf("previous month: %v", err)
		}
		previous := calendarTestNode(t, headless, "calendar/previous")
		if !previous.Disabled() || !previous.HasAction("focus") || previous.HasAction("activate") || headless.FocusedNode() != previous.NodeID() {
			t.Fatalf("boundary previous disabled=%v actions=%d focus=%d node=%d", previous.Disabled(), previous.ActionCount(), headless.FocusedNode(), previous.NodeID())
		}
		if len(months) != 1 || months[0] != calendarTestDate(2025, time.January, 1) {
			t.Fatalf("previous month callbacks = %v", months)
		}
	})
	t.Run("runtime boundary keeps header focus", func(t *testing.T) {
		maximum := core.NewState(calendarTestDate(2025, time.March, 31))
		monthChanges := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.February, 15)).ID("calendar").
				Min(calendarTestDate(2025, time.January, 1)).Max(maximum.Get(cx)).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		}))
		calendarTestFocus(t, headless, "calendar/next")
		maximum.Set(calendarTestDate(2025, time.February, 20))
		headless.Settle()
		next := calendarTestNode(t, headless, "calendar/next")
		if !next.Disabled() || !next.HasAction("focus") || next.HasAction("activate") || headless.FocusedNode() != next.NodeID() || monthChanges != 0 {
			t.Fatalf("runtime next disabled=%v actions=%d focus=%d months=%d", next.Disabled(), next.ActionCount(), headless.FocusedNode(), monthChanges)
		}
	})
}

func TestCalendarUnavailableFocusable(t *testing.T) {
	changes := 0
	headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
		Unavailable(func(day calendar.Date) bool { return day.Day() == 16 }).
		OnChange(func(*core.Cx, calendar.Date) { changes++ }).Element())
	cell := calendarTestFocus(t, headless, "calendar/grid/2025-01-16")
	if !cell.Disabled() {
		t.Fatal("Unavailable cell is not semantically disabled")
	}
	calendarTestAssertActions(t, cell, true)
	headless.Press(core.KeyEnter)
	_ = headless.ClickPath("calendar/grid/2025-01-16")
	if changes != 0 {
		t.Fatalf("Unavailable selection changes = %d", changes)
	}
}

func TestCalendarOutOfRangeNotFocusable(t *testing.T) {
	changes := 0
	outsideCalls := 0
	outside := calendarTestDate(2025, time.January, 5)
	headless := calendarTestHost(t, calendar.Calendar(outside).ID("calendar").
		Min(calendarTestDate(2025, time.January, 10)).Max(calendarTestDate(2025, time.January, 25)).
		Unavailable(func(day calendar.Date) bool {
			if day == outside {
				outsideCalls++
			}
			return false
		}).OnChange(func(*core.Cx, calendar.Date) { changes++ }).Element())
	cell := calendarTestNode(t, headless, "calendar/grid/2025-01-05")
	if !cell.Disabled() || !cell.Selected() || cell.Description() != "Outside allowed range" || outsideCalls != 0 {
		t.Fatalf("out-of-range cell disabled=%v selected=%v description=%q Unavailable calls=%d", cell.Disabled(), cell.Selected(), cell.Description(), outsideCalls)
	}
	calendarTestAssertActions(t, cell, false)
	for _, action := range []string{"focus", "activate", "select", "set_value"} {
		if headless.PerformAction(cell.ID(), action, "2025-01-05") {
			t.Fatalf("out-of-range %s action succeeded", action)
		}
	}
	_ = headless.ClickPath(cell.ID())
	if changes != 0 {
		t.Fatalf("out-of-range changes = %d", changes)
	}
}

func TestCalendarGridDescriptionAndPrivacy(t *testing.T) {
	minimum := calendarTestDate(2025, time.January, 10)
	maximum := calendarTestDate(2025, time.February, 20)
	for _, test := range []struct {
		name     string
		minimum  calendar.Date
		maximum  calendar.Date
		expected string
	}{
		{"unbounded", calendar.Date{}, calendar.Date{}, ""},
		{"minimum", minimum, calendar.Date{}, "Selectable dates: from Friday, January 10, 2025"},
		{"maximum", calendar.Date{}, maximum, "Selectable dates: until Thursday, February 20, 2025"},
		{"both", minimum, maximum, "Selectable dates: Friday, January 10, 2025 to Thursday, February 20, 2025"},
		{"inverted", maximum, minimum, "No selectable dates"},
	} {
		t.Run(test.name, func(t *testing.T) {
			headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				Min(test.minimum).Max(test.maximum).Element())
			if got := calendarTestNode(t, headless, "calendar/grid").Description(); got != test.expected {
				t.Fatalf("grid description = %q, want %q", got, test.expected)
			}
		})
	}
	t.Run("custom literal replacement", func(t *testing.T) {
		strings := calendar.NewStrings(calendar.Strings{CalendarSelectableRange: "Allowed dates", CalendarOutOfRange: "Blocked"})
		headless := calendarTestHost(t, calendar.WithStrings(strings, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			Min(minimum).Max(maximum).Element()))
		if got := calendarTestNode(t, headless, "calendar/grid").Description(); got != "Allowed dates" {
			t.Fatalf("custom grid description = %q", got)
		}
		if got := calendarTestNode(t, headless, "calendar/grid/2025-01-05").Description(); got != "Blocked" {
			t.Fatalf("custom out-of-range description = %q", got)
		}
	})
	t.Run("private positional identifiers and redaction", func(t *testing.T) {
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("private").
			Min(minimum).Max(maximum).Private().Element())
		ordinary := calendarTestNode(t, headless, "private/grid/cell-17")
		if ordinary.Value() != "2025-01-15" || !strings.Contains(ordinary.Label(), "January 15, 2025") || !ordinary.Selected() {
			t.Fatalf("ordinary private AX value=%q label=%q selected=%v", ordinary.Value(), ordinary.Label(), ordinary.Selected())
		}
		grid := calendarTestNode(t, headless, "private/grid")
		for node := range grid.Descendants() {
			if strings.Contains(node.ID(), "2025-") {
				t.Fatalf("Private identifier leaks a date: %q", node.ID())
			}
		}
		redactedTree := headless.SemanticTree().Redacted()
		redacted, ok := redactedTree.Find("private/grid/cell-17")
		if !ok || redacted.Label() != "" || redacted.Value() != "" || redacted.ValueText() != "" || redacted.Description() != "" {
			t.Fatalf("redacted cell label=%q value=%q valueText=%q description=%q", redacted.Label(), redacted.Value(), redacted.ValueText(), redacted.Description())
		}
		if redacted.Selected() != ordinary.Selected() || strings.Contains(redacted.ID(), "2025-") {
			t.Fatalf("redacted selection/ID projection selected=%v id=%q", redacted.Selected(), redacted.ID())
		}
		redactedGrid, _ := redactedTree.Find("private/grid")
		if redactedGrid.Description() != "" {
			t.Fatalf("redacted range description = %q", redactedGrid.Description())
		}
		if err := headless.ClickPath("private/month"); err != nil {
			t.Fatalf("open private years: %v", err)
		}
		privateYears := calendarTestNode(t, headless, "private/years")
		if !privateYears.Private() {
			t.Fatal("Private year list lost privacy propagation")
		}
		redactedYears, ok := headless.SemanticTree().Redacted().Find("private/years")
		if !ok || redactedYears.Label() != "" {
			t.Fatalf("redacted private years label = %q", redactedYears.Label())
		}
		if activeIdentifier := redactedYears.ActiveDescendantID(); activeIdentifier == "" || strings.Contains(activeIdentifier, "2025") {
			t.Fatalf("redacted active descendant = %q", activeIdentifier)
		}
		for node := range headless.SemanticTree().Redacted().Root().Descendants() {
			for _, value := range []string{node.ID(), node.Label(), node.Value(), node.ValueText(), node.ActiveDescendantID()} {
				if strings.Contains(value, "2025") {
					t.Fatalf("redacted node %q leaks year through %q", node.ID(), value)
				}
			}
			if node.Role() == core.RoleOption {
				if index, present := node.Index(); present {
					t.Fatalf("redacted option %q exposes relative index %d", node.ID(), index)
				}
			}
		}
		nonPrivate := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element())
		calendarTestNode(t, nonPrivate, "calendar/grid/2025-01-15")
		privateEndpoint := calendarTestHost(t, calendar.Calendar(calendarTestDate(1, time.January, 1)).ID("private-end").Private().Element())
		blank := calendarTestNode(t, privateEndpoint, "private-end/grid/cell-0")
		if blank.Value() != "" || blank.HasAction("focus") {
			t.Fatalf("private endpoint blank cell value=%q focus=%v", blank.Value(), blank.HasAction("focus"))
		}
	})
}

func TestCalendarControlledValueAndFocus(t *testing.T) {
	t.Run("same value ABA and external replacement", func(t *testing.T) {
		value := core.NewState(calendarTestDate(2025, time.January, 15))
		tick := core.NewState(0)
		monthChanges := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			return calendar.Calendar(value.Get(cx)).ID("calendar").
				Min(calendarTestDate(2025, time.January, 1)).Max(calendarTestDate(2026, time.December, 31)).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		}))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		headless.Press(core.KeyPageDown)
		if monthChanges != 1 || headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-02-15").NodeID() {
			t.Fatalf("initial user month navigation months=%d", monthChanges)
		}
		tick.Set(1)
		headless.Settle()
		if monthChanges != 1 || headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-02-15").NodeID() {
			t.Fatal("same-value render reset the user visible month")
		}
		value.Set(calendarTestDate(2025, time.April, 20))
		headless.Settle()
		if monthChanges != 1 || headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-04-20").NodeID() {
			t.Fatalf("external value focus=%d months=%d", headless.FocusedNode(), monthChanges)
		}
		value.Set(calendarTestDate(2025, time.January, 15))
		headless.Settle()
		value.Set(calendarTestDate(2025, time.April, 20))
		headless.Settle()
		if monthChanges != 1 || headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-04-20").NodeID() {
			t.Fatal("ABA external value sequence did not coordinate focus")
		}
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years before external value: %v", err)
		}
		value.Set(calendarTestDate(2025, time.May, 25))
		headless.Settle()
		if monthChanges != 1 || headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-05-25").NodeID() {
			t.Fatal("external value did not exit year mode and focus the replacement day")
		}
		value.Set(calendarTestDate(2024, time.December, 15))
		headless.Settle()
		if monthChanges != 1 || headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-01-01").NodeID() || value.Peek() != calendarTestDate(2024, time.December, 15) {
			t.Fatalf("out-of-range external value focus=%d value=%v", headless.FocusedNode(), value.Peek())
		}
	})
	t.Run("Today and Locale do not steal focus or month", func(t *testing.T) {
		currentTime := time.Date(2025, time.February, 10, 23, 59, 0, 0, time.UTC)
		localeTag := core.NewState("en-US")
		monthChanges := 0
		value := calendarTestDate(2025, time.January, 15)
		headless := calendarTestHost(t, calendar.WithClock(func() time.Time { return currentTime }, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(value).ID("calendar").Locale(core.Locale{RegionalFormat: localeTag.Get(cx), Languages: []string{localeTag.Get(cx)}}).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		})))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		headless.Press(core.KeyPageDown)
		focused := calendarTestNode(t, headless, "calendar/grid/2025-02-15")
		if headless.FocusedNode() != focused.NodeID() || monthChanges != 1 {
			t.Fatal("failed to establish non-Today visible month")
		}
		localeTag.Set("de-DE")
		headless.Settle()
		focused = calendarTestNode(t, headless, "calendar/grid/2025-02-15")
		if headless.FocusedNode() != focused.NodeID() || monthChanges != 1 {
			focusedIdentifier := ""
			for node := range calendarTestNode(t, headless, "calendar").Descendants() {
				if node.NodeID() == headless.FocusedNode() {
					focusedIdentifier = node.ID()
				}
			}
			t.Fatalf("Locale changed focus or visible month: focus=%d (%s) want=%d months=%d month=%q", headless.FocusedNode(), focusedIdentifier, focused.NodeID(), monthChanges, calendarTestNode(t, headless, "calendar/month").Label())
		}
		currentTime = currentTime.Add(2 * time.Minute)
		headless.Advance(2 * time.Minute)
		headless.Settle()
		if headless.FocusedNode() != focused.NodeID() || monthChanges != 1 ||
			calendarTestNode(t, headless, "calendar/grid/2025-02-11").Description() == "" {
			t.Fatalf("midnight coordination focus=%d months=%d", headless.FocusedNode(), monthChanges)
		}
	})
}

func TestCalendarExternalCoordination(t *testing.T) {
	t.Run("unfocused external changes never acquire focus", func(t *testing.T) {
		value := core.NewState(calendarTestDate(2025, time.January, 15))
		minimum := core.NewState(calendarTestDate(2025, time.January, 1))
		maximum := core.NewState(calendarTestDate(2025, time.December, 31))
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(value.Get(cx)).ID("calendar").Min(minimum.Get(cx)).Max(maximum.Get(cx)).Element()
		}))
		if headless.FocusedNode() != 0 {
			t.Fatalf("initial focus = %d", headless.FocusedNode())
		}
		value.Set(calendarTestDate(2025, time.February, 20))
		headless.Settle()
		if headless.FocusedNode() != 0 {
			t.Fatalf("external value acquired focus %d", headless.FocusedNode())
		}
		minimum.Set(calendarTestDate(2025, time.March, 1))
		maximum.Set(calendarTestDate(2025, time.February, 28))
		headless.Settle()
		if headless.FocusedNode() != 0 {
			t.Fatalf("inverted bounds acquired focus %d", headless.FocusedNode())
		}
	})
	for _, minimum := range []calendar.Date{
		calendarTestDate(2025, time.February, 15),
		calendarTestDate(2025, time.February, 1),
	} {
		t.Run("cross-month minimum clamp preserves grid focus "+minimum.String(), func(t *testing.T) {
			minimumState := core.NewState(calendarTestDate(2025, time.January, 1))
			monthChanges := 0
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Min(minimumState.Get(cx)).Max(calendarTestDate(2025, time.March, 31)).
					OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			minimumState.Set(minimum)
			headless.Settle()
			focused := calendarTestNode(t, headless, "calendar/grid/"+minimum.String())
			if headless.FocusedNode() != focused.NodeID() || monthChanges != 0 {
				t.Fatalf("cross-month clamp focus=%d want=%d months=%d", headless.FocusedNode(), focused.NodeID(), monthChanges)
			}
		})
	}
	t.Run("leaving inverted bounds clamps across months without losing grid focus", func(t *testing.T) {
		minimum := core.NewState(calendarTestDate(2025, time.March, 1))
		monthChanges := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				Min(minimum.Get(cx)).Max(calendarTestDate(2025, time.February, 28)).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		}))
		calendarTestFocus(t, headless, "calendar/grid")
		minimum.Set(calendarTestDate(2025, time.February, 20))
		headless.Settle()
		focused := calendarTestNode(t, headless, "calendar/grid/2025-02-20")
		if headless.FocusedNode() != focused.NodeID() || monthChanges != 0 {
			t.Fatalf("inverted exit focus=%d want=%d months=%d", headless.FocusedNode(), focused.NodeID(), monthChanges)
		}
	})
}

func TestCalendarAdjacentMonthFocus(t *testing.T) {
	t.Run("pointer selects and retains the clicked adjacent-month day", func(t *testing.T) {
		value := core.NewState(calendarTestDate(2025, time.January, 15))
		var changes []calendar.Date
		var months []calendar.Date
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(value.Get(cx)).ID("calendar").
				OnChange(func(_ *core.Cx, day calendar.Date) {
					changes = append(changes, day)
					value.Set(day)
				}).OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) {
				months = append(months, month)
			}).Element()
		}))
		if err := headless.ClickPath("calendar/grid/2025-02-01"); err != nil {
			t.Fatalf("click adjacent-month day: %v", err)
		}
		focused := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
		if headless.FocusedNode() != focused.NodeID() || len(changes) != 1 || changes[0] != calendarTestDate(2025, time.February, 1) ||
			len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
			t.Fatalf("adjacent click focus=%d want=%d changes=%v months=%v", headless.FocusedNode(), focused.NodeID(), changes, months)
		}
	})
	t.Run("AX focus moves to the adjacent-month day without repeated month navigation", func(t *testing.T) {
		var months []calendar.Date
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			OnVisibleMonthChange(func(_ *core.Cx, month calendar.Date) { months = append(months, month) }).Element())
		if !headless.PerformAction("calendar/grid/2025-02-01", "focus", "") {
			t.Fatal("AX focus rejected adjacent-month day")
		}
		headless.Settle()
		focused := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
		if headless.FocusedNode() != focused.NodeID() || len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) ||
			calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" {
			t.Fatalf("AX adjacent focus=%d want=%d months=%v label=%q", headless.FocusedNode(), focused.NodeID(), months,
				calendarTestNode(t, headless, "calendar/month").Label())
		}
	})
}

func TestCalendarInvertedFocusDomain(t *testing.T) {
	t.Run("external sibling focus is not stolen by a later value change", func(t *testing.T) {
		value := core.NewState(calendarTestDate(2025, time.January, 15))
		headless := calendarTestHost(t, core.Row(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").Element()
			}),
			core.Div(core.Text("outside")).ID("outside").Focusable(true),
		))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		outside := calendarTestFocus(t, headless, "outside")
		value.Set(calendarTestDate(2025, time.February, 20))
		headless.Settle()
		if headless.FocusedNode() != outside.NodeID() {
			t.Fatalf("external value stole sibling focus=%d want=%d", headless.FocusedNode(), outside.NodeID())
		}
	})
	for _, test := range []struct {
		name             string
		initialMinimum   calendar.Date
		initialMaximum   calendar.Date
		invertedMinimum  calendar.Date
		invertedMaximum  calendar.Date
		secondaryMinimum calendar.Date
		secondaryMaximum calendar.Date
	}{
		{
			name: "same year", initialMinimum: calendarTestDate(2025, time.January, 1), initialMaximum: calendarTestDate(2025, time.December, 31),
			invertedMinimum: calendarTestDate(2025, time.December, 31), invertedMaximum: calendarTestDate(2025, time.January, 1),
			secondaryMinimum: calendarTestDate(2025, time.November, 1), secondaryMaximum: calendarTestDate(2025, time.February, 1),
		},
		{
			name: "cross year", initialMinimum: calendarTestDate(2024, time.January, 1), initialMaximum: calendarTestDate(2026, time.December, 31),
			invertedMinimum: calendarTestDate(2026, time.December, 31), invertedMaximum: calendarTestDate(2024, time.January, 1),
			secondaryMinimum: calendarTestDate(2027, time.January, 1), secondaryMaximum: calendarTestDate(2025, time.December, 1),
		},
	} {
		for _, identifier := range []string{"calendar/previous", "calendar/month", "calendar/next"} {
			t.Run(test.name+" "+identifier, func(t *testing.T) {
				minimum := core.NewState(test.initialMinimum)
				maximum := core.NewState(test.initialMaximum)
				headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
						Min(minimum.Get(cx)).Max(maximum.Get(cx)).Element()
				}))
				header := calendarTestFocus(t, headless, identifier)
				minimum.Set(test.invertedMinimum)
				maximum.Set(test.invertedMaximum)
				headless.Settle()
				if headless.FocusedNode() != header.NodeID() {
					t.Fatalf("inverted bounds moved header focus=%d want=%d", headless.FocusedNode(), header.NodeID())
				}
				minimum.Set(test.secondaryMinimum)
				maximum.Set(test.secondaryMaximum)
				headless.Settle()
				if headless.FocusedNode() != header.NodeID() {
					t.Fatalf("secondary inverted bounds moved header focus=%d want=%d", headless.FocusedNode(), header.NodeID())
				}
			})
		}
	}
	t.Run("year focus recovers to grid instead of an external sibling", func(t *testing.T) {
		minimum := core.NewState(calendarTestDate(2025, time.January, 1))
		headless := calendarTestHost(t, core.Row(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Min(minimum.Get(cx)).Max(calendarTestDate(2025, time.February, 28)).Element()
			}),
			core.Div(core.Text("outside")).ID("outside").Focusable(true),
		))
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		minimum.Set(calendarTestDate(2025, time.March, 1))
		headless.Settle()
		grid := calendarTestNode(t, headless, "calendar/grid")
		outside := calendarTestNode(t, headless, "outside")
		if headless.FocusedNode() != grid.NodeID() || headless.FocusedNode() == outside.NodeID() {
			t.Fatalf("year inversion focus=%d grid=%d outside=%d", headless.FocusedNode(), grid.NodeID(), outside.NodeID())
		}
	})
}

func TestCalendarYearScrollAndNavigation(t *testing.T) {
	t.Run("unrelated redraw does not reset a manually scrolled year window", func(t *testing.T) {
		tick := core.NewState(0)
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element()
		}))
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		active := calendarTestActiveOption(t, headless)
		before, err := dev.InspectPath(headless, "calendar/years")
		if err != nil || before.Scroll == nil {
			t.Fatalf("initial year scroll = %+v, %v", before.Scroll, err)
		}
		list := calendarTestNode(t, headless, "calendar/years")
		targetOffset := 50 * active.Bounds().Height
		headless.Scroll(list.Bounds().Center().X, list.Bounds().Center().Y, 0, targetOffset-before.Scroll.Offset.Y)
		scrolled, err := dev.InspectPath(headless, "calendar/years")
		if err != nil || scrolled.Scroll == nil || scrolled.Scroll.Offset.Y != targetOffset {
			t.Fatalf("manual year scroll before=%+v after=%+v err=%v", before.Scroll, scrolled.Scroll, err)
		}
		found1950 := false
		mounted := ""
		for option := range calendarTestNode(t, headless, "calendar/years").Children() {
			found1950 = found1950 || option.Label() == "1950"
			mounted += option.Label() + " "
		}
		if !found1950 {
			t.Fatalf("manual year scroll did not mount 1950: before=%+v after=%+v mounted=%s", before.Scroll, scrolled.Scroll, mounted)
		}
		tick.Set(1)
		headless.Settle()
		after, err := dev.InspectPath(headless, "calendar/years")
		if err != nil || after.Scroll == nil || after.Scroll.Offset.Y != scrolled.Scroll.Offset.Y {
			t.Fatalf("unrelated redraw reset year scroll before=%+v after=%+v err=%v", scrolled.Scroll, after.Scroll, err)
		}
	})
	t.Run("month navigation keeps the year cursor in sync", func(t *testing.T) {
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.December, 15)).ID("calendar").Element())
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		if err := headless.ClickPath("calendar/next"); err != nil {
			t.Fatalf("next month in year mode: %v", err)
		}
		if active := calendarTestActiveOption(t, headless); active.Label() != "2026" ||
			calendarTestNode(t, headless, "calendar/month").Label() != "January 2026" {
			t.Fatalf("next month active year=%q title=%q", active.Label(), calendarTestNode(t, headless, "calendar/month").Label())
		}
		if err := headless.ClickPath("calendar/previous"); err != nil {
			t.Fatalf("previous month in year mode: %v", err)
		}
		if active := calendarTestActiveOption(t, headless); active.Label() != "2025" {
			t.Fatalf("previous month active year=%q", active.Label())
		}
	})
}

func TestCalendarDayContentVisualOnly(t *testing.T) {
	custom := core.NewState(true)
	decorationRef := core.NewRef()
	states := make(map[string]calendar.DayState)
	currentTime := time.Date(2025, time.January, 15, 12, 0, 0, 0, time.UTC)
	headless := calendarTestHost(t, calendar.WithClock(func() time.Time { return currentTime }, core.Func(func(cx *core.Cx) core.Element {
		element := calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			Min(calendarTestDate(2024, time.December, 1)).Max(calendarTestDate(2025, time.February, 28)).
			Unavailable(func(day calendar.Date) bool { return day == calendarTestDate(2025, time.January, 16) })
		if custom.Get(cx) {
			element.DayContent(func(_ *core.Cx, day calendar.Date, state calendar.DayState) core.Element {
				states[day.String()] = state
				decoration := core.Div(core.Text("decor-text")).Focusable(true)
				if day == calendarTestDate(2025, time.January, 15) {
					decoration.Ref(decorationRef)
				}
				return decoration
			})
		}
		return element.Element()
	})))
	selected := states["2025-01-15"]
	unavailable := states["2025-01-16"]
	outside := states["2024-12-31"]
	if !selected.Selected || !selected.Focused || !selected.Today || selected.Disabled || selected.Unavailable {
		t.Fatalf("selected DayState = %+v", selected)
	}
	if !unavailable.Unavailable || unavailable.Disabled || !outside.OutsideMonth || outside.Disabled {
		t.Fatalf("derived DayStates unavailable=%+v outside=%+v", unavailable, outside)
	}
	cell := calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
	if decorationRef.NodeID() == 0 {
		t.Fatal("DayContent decoration did not mount")
	}
	for _, focusTarget := range headless.FocusOrder() {
		if focusTarget == decorationRef.NodeID() {
			t.Fatal("ExcludeFocus allowed DayContent descendant into focus traversal")
		}
	}
	if headless.FocusedNode() != cell.NodeID() {
		t.Fatal("DayContent focus probe moved grid focus")
	}
	headless.Press(core.KeyRight)
	if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-01-16").NodeID() {
		t.Fatal("DayContent intercepted grid keyboard navigation")
	}
	cell = calendarTestNode(t, headless, "calendar/grid/2025-01-16")
	if !strings.Contains(cell.Label(), "January 16, 2025") || cell.Value() != "2025-01-16" || !cell.Disabled() {
		t.Fatalf("DayContent changed cell semantics: label=%q value=%q disabled=%v", cell.Label(), cell.Value(), cell.Disabled())
	}
	custom.Set(false)
	headless.Settle()
	if strings.Contains(headless.SemanticTree().String(), "decor-text") {
		t.Fatal("nil DayContent did not restore default visual content")
	}
	t.Run("decorative OnClick inside DayContent does not intercept cell selection", func(t *testing.T) {
		innerClicks := 0
		var selected []calendar.Date
		host := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			OnChange(func(_ *core.Cx, day calendar.Date) { selected = append(selected, day) }).
			DayContent(func(_ *core.Cx, day calendar.Date, _ calendar.DayState) core.Element {
				return core.Div(core.Text(day.String())).OnClick(func(*core.Cx) { innerClicks++ })
			}).Element())
		if err := host.ClickPath("calendar/grid/2025-01-16"); err != nil {
			t.Fatalf("click decorated cell: %v", err)
		}
		if innerClicks != 0 || len(selected) != 1 || selected[0] != calendarTestDate(2025, time.January, 16) {
			t.Fatalf("DayContent pointer interception: innerClicks=%d selected=%v", innerClicks, selected)
		}
	})
}

func TestCalendarStyleIdentityAndPrivacy(t *testing.T) {
	t.Run("nil receivers", func(t *testing.T) {
		var element *calendar.CalendarElement
		if element.OnChange(nil) != nil || element.OnVisibleMonthChange(nil) != nil ||
			element.Min(calendar.Date{}) != nil || element.Max(calendar.Date{}) != nil ||
			element.Unavailable(nil) != nil || element.Locale(core.Locale{}) != nil ||
			element.FirstWeekday(time.Monday) != nil || element.DayContent(nil) != nil ||
			element.Label("label") != nil || element.ReadOnly(true) != nil || element.Disabled(true) != nil ||
			element.Style(core.Style{}) != nil || element.Paint(core.PaintBindings{}) != nil ||
			element.Ref(nil) != nil || element.Private() != nil || element.ID("id") != nil ||
			element.ScopeID("scope") != nil || element.Key("key") != nil ||
			element.GlobalKey(core.GlobalKey{}) != nil || element.Element() != nil {
			t.Fatal("a Calendar nil receiver method returned a non-nil value")
		}
	})
	t.Run("control sizes and text scale", func(t *testing.T) {
		heights := make(map[core.ControlSize]float32)
		for _, size := range []core.ControlSize{core.ControlSizeCompact, core.ControlSizeRegular, core.ControlSizeLarge} {
			headless := calendarTestHost(t, core.WithControlSize(size, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element()))
			info, err := dev.InspectPath(headless, "calendar/grid/2025-01-15")
			if err != nil {
				t.Fatalf("inspect size %v: %v", size, err)
			}
			heights[size] = info.Bounds.Height
			if size == core.ControlSizeRegular {
				headless.App().SetTextScaleRange(2, 2)
				headless.Settle()
				scaled, err := dev.InspectPath(headless, "calendar/grid/2025-01-15")
				if err != nil || scaled.Bounds.Height <= info.Bounds.Height {
					t.Fatalf("TextScale height before=%v after=%v err=%v", info.Bounds.Height, scaled.Bounds.Height, err)
				}
			}
		}
		if !(heights[core.ControlSizeCompact] < heights[core.ControlSizeRegular] && heights[core.ControlSizeRegular] < heights[core.ControlSizeLarge]) {
			t.Fatalf("control size heights = %v", heights)
		}
	})
	t.Run("style paint ref key and scope", func(t *testing.T) {
		ref := core.NewRef()
		opacity := core.NewState(float32(0.5))
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("styled").ScopeID("scope").
			Label("Custom calendar").Key("calendar-key").GlobalKey(core.NewGlobalKey()).Ref(ref).
			Style(core.NewStyle().Background(core.ColorAccent).Build()).
			Paint(core.PaintBindings{Opacity: opacity}).Element())
		root := calendarTestNode(t, headless, "scope/styled")
		if root.NodeID() != ref.NodeID() || root.Label() != "Custom calendar" {
			t.Fatalf("root ref=%d node=%d", ref.NodeID(), root.NodeID())
		}
		info, err := dev.InspectPath(headless, "scope/styled")
		if err != nil || info.Style.Opacity != 0.5 || info.Style.Background != core.ColorAccent.Resolve(headless.App().Theme()) {
			t.Fatalf("identity inspection = %+v err=%v", info, err)
		}
	})
	t.Run("locale deep copy and weekday fallback", func(t *testing.T) {
		wednesday := time.Wednesday
		languages := []string{"en-US"}
		locale := core.Locale{RegionalFormat: "en-US", Languages: languages, FirstWeekday: &wednesday}
		element := calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Locale(locale).FirstWeekday(time.Weekday(99))
		languages[0] = "ar"
		wednesday = time.Friday
		headless := calendarTestHost(t, element.Element())
		grid := calendarTestNode(t, headless, "calendar/grid")
		if grid.Child(0).Child(0).Label() != "Wednesday" {
			t.Fatalf("Locale deep copy/weekday fallback header = %q", grid.Child(0).Child(0).Label())
		}
		override := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").FirstWeekday(time.Tuesday).Element())
		grid = calendarTestNode(t, override, "calendar/grid")
		if grid.Child(0).Child(0).Label() != "Tuesday" {
			t.Fatalf("FirstWeekday override header = %q", grid.Child(0).Child(0).Label())
		}
	})
}

func TestCalendarTransitionInvariants(t *testing.T) {
	t.Run("cross-month maximum clamp and inverted exit clamp to max", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			minimum calendar.Date
		}{
			{"open minimum", calendar.Date{}},
			{"bounded minimum", calendarTestDate(2025, time.January, 1)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				maximum := core.NewState(calendarTestDate(2025, time.December, 31))
				monthChanges := 0
				headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(calendarTestDate(2025, time.January, 5)).ID("calendar").
						Min(tc.minimum).Max(maximum.Get(cx)).
						OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
				}))
				calendarTestFocus(t, headless, "calendar/grid/2025-01-05")
				headless.Press(core.KeyPageDown)
				headless.Press(core.KeyDown)
				headless.Press(core.KeyDown)
				headless.Press(core.KeyRight)
				if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-02-20").NodeID() {
					t.Fatalf("failed to establish keyboard focus on 2025-02-20")
				}
				monthChanges = 0
				maximum.Set(calendarTestDate(2025, time.January, 10))
				headless.Settle()
				want := calendarTestNode(t, headless, "calendar/grid/2025-01-10")
				if headless.FocusedNode() != want.NodeID() ||
					calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" ||
					monthChanges != 0 {
					t.Fatalf("cross-month Max clamp focus=%d want=%d month=%q months=%d",
						headless.FocusedNode(), want.NodeID(),
						calendarTestNode(t, headless, "calendar/month").Label(), monthChanges)
				}
			})
		}
		t.Run("exit inverted bounds clamping to max", func(t *testing.T) {
			minimum := core.NewState(calendarTestDate(2025, time.March, 1))
			maximum := core.NewState(calendarTestDate(2025, time.January, 10))
			monthChanges := 0
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.March, 20)).ID("calendar").
					Min(minimum.Get(cx)).Max(maximum.Get(cx)).
					OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid")
			minimum.Set(calendarTestDate(2025, time.January, 1))
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-01-10")
			if headless.FocusedNode() != want.NodeID() || monthChanges != 0 {
				t.Fatalf("inverted exit to Max focus=%d want=%d months=%d", headless.FocusedNode(), want.NodeID(), monthChanges)
			}
		})
	})

	t.Run("external focus never hijacked and tab to years stays coupled", func(t *testing.T) {
		t.Run("leaving years to outside sibling or blur never hijacks on external change", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			minimum := core.NewState(calendarTestDate(2025, time.January, 1))
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").Min(minimum.Get(cx)).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("open years: %v", err)
			}
			outside := calendarTestFocus(t, headless, "outside")
			value.Set(calendarTestDate(2025, time.February, 20))
			headless.Settle()
			if headless.FocusedNode() != outside.NodeID() {
				t.Fatalf("external value after leaving years hijacked outside focus=%d want=%d", headless.FocusedNode(), outside.NodeID())
			}
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("reopen years: %v", err)
			}
			headless.Blur()
			headless.Settle()
			minimum.Set(calendarTestDate(2025, time.March, 1))
			headless.Settle()
			if headless.FocusedNode() != 0 {
				t.Fatalf("external Min after blurring years hijacked focus=%d want=0", headless.FocusedNode())
			}
		})
		t.Run("header Tab into years preserves focus across inversion and value change", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			minimum := core.NewState(calendarTestDate(2025, time.January, 1))
			maximum := core.NewState(calendarTestDate(2025, time.February, 28))
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").
						Min(minimum.Get(cx)).Max(maximum.Get(cx)).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("open years: %v", err)
			}
			calendarTestFocus(t, headless, "calendar/next")
			headless.Press(core.KeyTab)
			years := calendarTestNode(t, headless, "calendar/years")
			if headless.FocusedNode() != years.NodeID() {
				t.Fatalf("Tab from next to years focus=%d want=%d", headless.FocusedNode(), years.NodeID())
			}
			minimum.Set(calendarTestDate(2025, time.March, 1))
			headless.Settle()
			grid := calendarTestNode(t, headless, "calendar/grid")
			if headless.FocusedNode() != grid.NodeID() {
				t.Fatalf("inversion after header->Tab->years focus=%d want grid=%d", headless.FocusedNode(), grid.NodeID())
			}
			minimum.Set(calendarTestDate(2025, time.January, 1))
			maximum.Set(calendarTestDate(2025, time.December, 31))
			headless.Settle()
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("reopen years: %v", err)
			}
			calendarTestFocus(t, headless, "calendar/next")
			headless.Press(core.KeyTab)
			years = calendarTestNode(t, headless, "calendar/years")
			if headless.FocusedNode() != years.NodeID() {
				t.Fatalf("Tab from next to years (second) focus=%d want=%d", headless.FocusedNode(), years.NodeID())
			}
			value.Set(calendarTestDate(2025, time.May, 10))
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-05-10")
			if headless.FocusedNode() != want.NodeID() {
				t.Fatalf("value change after header->Tab->years focus=%d want=%d", headless.FocusedNode(), want.NodeID())
			}
		})
		t.Run("Disabled eviction does not leave stale focus domain", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			disabled := core.NewState(false)
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").Disabled(disabled.Get(cx)).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			disabled.Set(true)
			headless.Settle()
			outside := calendarTestFocus(t, headless, "outside")
			disabled.Set(false)
			value.Set(calendarTestDate(2025, time.February, 20))
			headless.Settle()
			if headless.FocusedNode() != outside.NodeID() {
				t.Fatalf("re-enabled calendar stole outside focus=%d want=%d", headless.FocusedNode(), outside.NodeID())
			}
		})
	})

	t.Run("adjacent-month pointer focus chain stays coupled", func(t *testing.T) {
		t.Run("clicking unavailable adjacent-month cell switches month and focuses it", func(t *testing.T) {
			var changes []calendar.Date
			var months []calendar.Date
			headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 10)).ID("calendar").
				Unavailable(func(day calendar.Date) bool { return day == calendarTestDate(2025, time.February, 1) }).
				OnChange(func(_ *core.Cx, d calendar.Date) { changes = append(changes, d) }).
				OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element())
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			if err := headless.ClickPath("calendar/grid/2025-02-01"); err != nil {
				t.Fatalf("click unavailable adjacent cell: %v", err)
			}
			target := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
			if headless.FocusedNode() != target.NodeID() ||
				calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
				len(changes) != 0 ||
				len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
				t.Fatalf("unavailable adjacent click focus=%d want=%d month=%q changes=%v months=%v",
					headless.FocusedNode(), target.NodeID(),
					calendarTestNode(t, headless, "calendar/month").Label(), changes, months)
			}
			headless.Press(core.KeyRight)
			if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-02-02").NodeID() {
				t.Fatalf("Right after unavailable adjacent click moved to wrong cell")
			}
		})
		t.Run("clicking read-only or no-callback adjacent-month cell switches month and focuses it", func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				readOnly bool
				onChange bool
			}{
				{"read-only", true, true},
				{"no callback", false, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					changes := 0
					var months []calendar.Date
					el := calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
						ReadOnly(tc.readOnly).
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) })
					if tc.onChange {
						el.OnChange(func(*core.Cx, calendar.Date) { changes++ })
					}
					headless := calendarTestHost(t, el.Element())
					calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
					if err := headless.ClickPath("calendar/grid/2025-02-01"); err != nil {
						t.Fatalf("click adjacent cell: %v", err)
					}
					target := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
					if headless.FocusedNode() != target.NodeID() ||
						calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
						changes != 0 ||
						len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
						t.Fatalf("non-selectable adjacent click focus=%d want=%d month=%q changes=%d months=%v",
							headless.FocusedNode(), target.NodeID(),
							calendarTestNode(t, headless, "calendar/month").Label(), changes, months)
					}
					headless.Press(core.KeyRight)
					if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-02-02").NodeID() {
						t.Fatalf("Right after non-selectable adjacent click drifted")
					}
				})
			}
		})
		t.Run("clicking non-selectable adjacent-month cell from outside focuses target instead of previous day", func(t *testing.T) {
			for _, tc := range []struct {
				name        string
				readOnly    bool
				unavailable bool
				onChange    bool
			}{
				{"unavailable", false, true, true},
				{"read-only", true, false, true},
				{"no callback", false, false, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					changes := 0
					var months []calendar.Date
					el := calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
						ReadOnly(tc.readOnly).
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) })
					if tc.unavailable {
						el.Unavailable(func(day calendar.Date) bool { return day == calendarTestDate(2025, time.February, 1) })
					}
					if tc.onChange {
						el.OnChange(func(*core.Cx, calendar.Date) { changes++ })
					}
					headless := calendarTestHost(t, core.Row(
						el.Element(),
						core.Div(core.Text("outside")).ID("outside").Focusable(true),
					))
					calendarTestFocus(t, headless, "outside")
					if err := headless.ClickPath("calendar/grid/2025-02-01"); err != nil {
						t.Fatalf("click non-selectable adjacent cell from outside: %v", err)
					}
					target := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
					if headless.FocusedNode() != target.NodeID() ||
						calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
						changes != 0 ||
						len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
						t.Fatalf("outside click on %s adjacent cell: focus=%d want=%d month=%q changes=%d months=%v",
							tc.name, headless.FocusedNode(), target.NodeID(),
							calendarTestNode(t, headless, "calendar/month").Label(), changes, months)
					}
				})
			}
		})
		t.Run("split-frame pointer down then drag-out or cancel leaves no desync", func(t *testing.T) {
			for _, phase := range []core.PointerPhase{core.PointerUp, core.PointerCancel} {
				name := "drag-out-up"
				if phase == core.PointerCancel {
					name = "pointer-cancel"
				}
				t.Run(name, func(t *testing.T) {
					changes := 0
					months := 0
					headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
						OnChange(func(*core.Cx, calendar.Date) { changes++ }).
						OnVisibleMonthChange(func(*core.Cx, calendar.Date) { months++ }).Element())
					calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
					info, err := dev.InspectPath(headless, "calendar/grid/2025-02-01")
					if err != nil {
						t.Fatalf("inspect adjacent cell: %v", err)
					}
					center := info.Bounds.Center()
					headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
					headless.Settle()
					if calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" ||
						headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-01-15").NodeID() {
						t.Fatalf("PointerDown on adjacent cell unexpectedly changed month or focus")
					}
					releasePos := core.Point{X: 1, Y: 1}
					headless.SendPointer(core.PointerEvent{Phase: phase, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: releasePos})
					headless.Settle()
					if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-01-15").NodeID() ||
						calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" ||
						changes != 0 || months != 0 {
						t.Fatalf("cancelled adjacent click focus=%d changes=%d months=%d", headless.FocusedNode(), changes, months)
					}
					headless.Press(core.KeyRight)
					if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-01-16").NodeID() {
						t.Fatalf("Right after cancelled adjacent click drifted")
					}
				})
			}
		})
		t.Run("split-frame pointer down then up on selectable adjacent cell commits cleanly", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			var changes []calendar.Date
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").
					OnChange(func(_ *core.Cx, d calendar.Date) {
						changes = append(changes, d)
						value.Set(d)
					}).
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			info, err := dev.InspectPath(headless, "calendar/grid/2025-02-01")
			if err != nil {
				t.Fatalf("inspect adjacent cell: %v", err)
			}
			center := info.Bounds.Center()
			headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			if calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" {
				t.Fatal("PointerDown prematurely switched month before PointerUp")
			}
			headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
			if headless.FocusedNode() != want.NodeID() ||
				calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
				len(changes) != 1 || changes[0] != calendarTestDate(2025, time.February, 1) ||
				len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
				t.Fatalf("split-frame adjacent click focus=%d want=%d changes=%v months=%v",
					headless.FocusedNode(), want.NodeID(), changes, months)
			}
		})
		t.Run("secondary button on adjacent cell neither focuses nor switches month", func(t *testing.T) {
			headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element())
			info, err := dev.InspectPath(headless, "calendar/grid/2025-02-01")
			if err != nil {
				t.Fatalf("inspect adjacent cell: %v", err)
			}
			headless.RightClickAt(info.Bounds.Center())
			if headless.FocusedNode() != 0 || calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" {
				t.Fatalf("right click on adjacent cell moved focus=%d month=%q",
					headless.FocusedNode(), calendarTestNode(t, headless, "calendar/month").Label())
			}
		})
	})

	t.Run("keyed sibling reorder and removal preserve calendar state", func(t *testing.T) {
		order := core.NewState(0)
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			calA := calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("cal-a").Key("a").Element()
			calB := calendar.Calendar(calendarTestDate(2025, time.February, 15)).ID("cal-b").Key("b").Element()
			switch order.Get(cx) {
			case 0:
				return core.Row(calA, calB)
			case 1:
				return core.Row(calB, calA)
			default:
				return core.Row(calB)
			}
		}), dev.WithSize(900, 460))
		if err := headless.ClickPath("cal-b/next"); err != nil {
			t.Fatalf("advance cal-b once: %v", err)
		}
		if err := headless.ClickPath("cal-b/next"); err != nil {
			t.Fatalf("advance cal-b twice: %v", err)
		}
		if got := calendarTestNode(t, headless, "cal-b/month").Label(); got != "April 2025" {
			t.Fatalf("cal-b initial advanced month = %q, want April 2025", got)
		}
		order.Set(1)
		headless.Settle()
		if got := calendarTestNode(t, headless, "cal-b/month").Label(); got != "April 2025" {
			t.Fatalf("cal-b month after sibling reorder = %q, want April 2025", got)
		}
		order.Set(2)
		headless.Settle()
		if got := calendarTestNode(t, headless, "cal-b/month").Label(); got != "April 2025" {
			t.Fatalf("cal-b month after sibling removal = %q, want April 2025", got)
		}
	})

	t.Run("year mode lower-bound shift scrolls and keeps ActiveDescendant", func(t *testing.T) {
		minimum := core.NewState(calendar.Date{})
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				Min(minimum.Get(cx)).Element()
		}))
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		if active := calendarTestActiveOption(t, headless); active.Label() != "2025" {
			t.Fatalf("initial active year = %q, want 2025", active.Label())
		}
		minimum.Set(calendarTestDate(2000, time.January, 1))
		headless.Settle()
		years := calendarTestNode(t, headless, "calendar/years")
		if headless.FocusedNode() != years.NodeID() || calendarTestActiveOption(t, headless).Label() != "2025" {
			t.Fatalf("narrowed bounds.Min focus=%d active=%q", headless.FocusedNode(), years.ActiveDescendantID())
		}
		minimum.Set(calendar.Date{})
		headless.Settle()
		years = calendarTestNode(t, headless, "calendar/years")
		if headless.FocusedNode() != years.NodeID() || calendarTestActiveOption(t, headless).Label() != "2025" {
			t.Fatalf("widened bounds.Min focus=%d active=%q", headless.FocusedNode(), years.ActiveDescendantID())
		}
		// Manual scroll away followed by Min shift that clamps yearCursor while keeping yearIndex==0.
		headless.Press(core.KeyHome)
		if active := calendarTestActiveOption(t, headless); active.Label() != "1900" {
			t.Fatalf("Home year before clamp = %q, want 1900", active.Label())
		}
		activeOpt := calendarTestActiveOption(t, headless)
		listNode := calendarTestNode(t, headless, "calendar/years")
		headless.Scroll(listNode.Bounds().Center().X, listNode.Bounds().Center().Y, 0, 80*activeOpt.Bounds().Height)
		minimum.Set(calendarTestDate(2005, time.January, 1))
		headless.Settle()
		years = calendarTestNode(t, headless, "calendar/years")
		if headless.FocusedNode() != years.NodeID() || calendarTestActiveOption(t, headless).Label() != "2005" {
			t.Fatalf("clamped bounds.Min after scroll focus=%d active=%q", headless.FocusedNode(), years.ActiveDescendantID())
		}
	})

	t.Run("year mode range clamp never targets unmounted grid cell", func(t *testing.T) {
		maximum := core.NewState(calendarTestDate(2027, time.December, 31))
		value := core.NewState(calendarTestDate(2025, time.June, 15))
		headless := calendarTestHost(t, core.Row(
			core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").
					Min(calendarTestDate(2025, time.January, 1)).Max(maximum.Get(cx)).Element()
			}),
			core.Div(core.Text("outside")).ID("outside").Focusable(true),
		))
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		maximum.Set(calendarTestDate(2025, time.March, 31))
		headless.Settle()
		years := calendarTestNode(t, headless, "calendar/years")
		if headless.FocusedNode() != years.NodeID() ||
			calendarTestActiveOption(t, headless).Label() != "2025" ||
			len(headless.Errors()) != 0 {
			t.Fatalf("year mode Max clamp focus=%d errors=%v", headless.FocusedNode(), headless.Errors())
		}
		outside := calendarTestFocus(t, headless, "outside")
		value.Set(calendarTestDate(2025, time.February, 10))
		headless.Settle()
		if headless.FocusedNode() != outside.NodeID() {
			t.Fatalf("value change after leaving clamped years stole outside focus=%d want=%d", headless.FocusedNode(), outside.NodeID())
		}
	})

	t.Run("AX activating month buttons with grid focus moves cleanly", func(t *testing.T) {
		var months []calendar.Date
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element())
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		headless.Press(core.KeyRight)
		if headless.FocusedNode() != calendarTestNode(t, headless, "calendar/grid/2025-01-16").NodeID() {
			t.Fatal("failed to establish keyboard grid focus on 2025-01-16")
		}
		if !headless.PerformAction("calendar/next", "activate", "") {
			t.Fatal("AX activate rejected calendar/next")
		}
		headless.Settle()
		wantFeb := calendarTestNode(t, headless, "calendar/grid/2025-02-16")
		if calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
			headless.FocusedNode() != wantFeb.NodeID() ||
			len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
			t.Fatalf("AX next month snapped back: label=%q focus=%d want=%d months=%v",
				calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), wantFeb.NodeID(), months)
		}
		if !headless.PerformAction("calendar/previous", "activate", "") {
			t.Fatal("AX activate rejected calendar/previous")
		}
		headless.Settle()
		wantJan := calendarTestNode(t, headless, "calendar/grid/2025-01-16")
		if calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" ||
			headless.FocusedNode() != wantJan.NodeID() ||
			len(months) != 2 || months[1] != calendarTestDate(2025, time.January, 1) {
			t.Fatalf("AX previous month snapped back: label=%q focus=%d want=%d months=%v",
				calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), wantJan.NodeID(), months)
		}
	})

	t.Run("runtime FirstWeekday change keeps focused day without drifting", func(t *testing.T) {
		firstWeekday := core.NewState(time.Sunday)
		monthChanges := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.February, 10)).ID("calendar").
				FirstWeekday(firstWeekday.Get(cx)).
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		}))
		calendarTestFocus(t, headless, "calendar/grid/2025-02-10")
		firstWeekday.Set(time.Saturday)
		headless.Settle()
		grid := calendarTestNode(t, headless, "calendar/grid")
		want := calendarTestNode(t, headless, "calendar/grid/2025-02-10")
		if grid.Child(0).Child(0).Label() != "Saturday" || headless.FocusedNode() != want.NodeID() || monthChanges != 0 {
			t.Fatalf("FirstWeekday change drifted focus: header=%q focus=%d want=%d months=%d",
				grid.Child(0).Child(0).Label(), headless.FocusedNode(), want.NodeID(), monthChanges)
		}
		firstWeekday.Set(time.Monday)
		headless.Settle()
		want = calendarTestNode(t, headless, "calendar/grid/2025-02-10")
		if headless.FocusedNode() != want.NodeID() || monthChanges != 0 {
			t.Fatalf("second FirstWeekday change drifted focus=%d want=%d months=%d", headless.FocusedNode(), want.NodeID(), monthChanges)
		}
	})

	t.Run("cell focus during unadopted external update preserves focus", func(t *testing.T) {
		t.Run("focus another cell in same frame as external value change", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			cellB := calendarTestNode(t, headless, "calendar/grid/2025-01-20")
			value.Set(calendarTestDate(2025, time.April, 20))
			headless.Focus(cellB.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-04-20")
			if headless.FocusedNode() != want.NodeID() {
				t.Fatalf("concurrent OnFocus + value change focus=%d want=%d", headless.FocusedNode(), want.NodeID())
			}
		})
		t.Run("focus active cell from blur in same frame as external value change", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").Element()
			}))
			cellA := calendarTestNode(t, headless, "calendar/grid/2025-01-15")
			value.Set(calendarTestDate(2025, time.April, 20))
			headless.Focus(cellA.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-04-20")
			if headless.FocusedNode() != want.NodeID() {
				t.Fatalf("concurrent active-cell OnFocus + value change focus=%d want=%d", headless.FocusedNode(), want.NodeID())
			}
		})
		t.Run("focus another cell in same frame as FirstWeekday change", func(t *testing.T) {
			firstWeekday := core.NewState(time.Sunday)
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.February, 15)).ID("calendar").
					FirstWeekday(firstWeekday.Get(cx)).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-02-15")
			cellB := calendarTestNode(t, headless, "calendar/grid/2025-02-10")
			firstWeekday.Set(time.Saturday)
			headless.Focus(cellB.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-02-10")
			if headless.FocusedNode() != want.NodeID() {
				t.Fatalf("concurrent OnFocus + FirstWeekday change focus=%d want=%d", headless.FocusedNode(), want.NodeID())
			}
		})
	})

	t.Run("focus request precedes user callbacks so callback Focus wins", func(t *testing.T) {
		outsideRef := core.NewRef()
		headless := calendarTestHost(t, core.Row(
			calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				OnVisibleMonthChange(func(cx *core.Cx, _ calendar.Date) {
					outsideRef.Focus(cx)
				}).Element(),
			core.Div(core.Text("outside")).ID("outside").Ref(outsideRef).Focusable(true),
		))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		headless.Press(core.KeyPageDown)
		outside := calendarTestNode(t, headless, "outside")
		if headless.FocusedNode() != outside.NodeID() {
			t.Fatalf("callback Focus did not win over calendar focus request: focus=%d want=%d", headless.FocusedNode(), outside.NodeID())
		}
	})

	t.Run("clearing controlled value falls back to WithClock today and preserves grid focus", func(t *testing.T) {
		nowTime := time.Date(2025, time.March, 12, 12, 0, 0, 0, time.UTC)
		value := core.NewState(calendarTestDate(2025, time.January, 15))
		tick := core.NewState(0)
		monthChanges := 0
		clockCalls := 0
		headless := calendarTestHost(t, calendar.WithClock(func() time.Time {
			clockCalls++
			return nowTime
		}, core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			return calendar.Calendar(value.Get(cx)).ID("calendar").
				OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element()
		})))
		initialClockCalls := clockCalls
		tick.Set(1)
		headless.Settle()
		if clockCalls != initialClockCalls {
			t.Fatalf("parent redraw re-sampled clock: before=%d after=%d", initialClockCalls, clockCalls)
		}
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		value.Set(calendar.Date{})
		headless.Settle()
		want := calendarTestNode(t, headless, "calendar/grid/2025-03-12")
		if headless.FocusedNode() != want.NodeID() || monthChanges != 0 {
			t.Fatalf("cleared value fallback focus=%d want=%d months=%d", headless.FocusedNode(), want.NodeID(), monthChanges)
		}
	})

	t.Run("AX toggling month button from focused years restores grid focus", func(t *testing.T) {
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element())
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		years := calendarTestNode(t, headless, "calendar/years")
		if headless.FocusedNode() != years.NodeID() {
			t.Fatalf("years did not receive focus")
		}
		if !headless.PerformAction("calendar/month", "activate", "") {
			t.Fatal("AX activate rejected calendar/month in year mode")
		}
		headless.Settle()
		want := calendarTestNode(t, headless, "calendar/grid/2025-01-15")
		if headless.FocusedNode() != want.NodeID() {
			t.Fatalf("AX closing years from focused ListBox focus=%d want=%d", headless.FocusedNode(), want.NodeID())
		}
	})

	t.Run("clearing value while switching custom WithClock adopts new clock date", func(t *testing.T) {
		clockNow := core.NewState(time.Date(2026, time.February, 28, 12, 0, 0, 0, time.UTC))
		value := core.NewState(calendarTestDate(2026, time.January, 15))
		monthChanges := 0
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			now := clockNow.Get(cx)
			return calendar.WithClock(func() time.Time { return now },
				calendar.Calendar(value.Get(cx)).ID("calendar").
					OnVisibleMonthChange(func(*core.Cx, calendar.Date) { monthChanges++ }).Element())
		}))
		calendarTestFocus(t, headless, "calendar/grid/2026-01-15")
		clockNow.Set(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
		value.Set(calendar.Date{})
		headless.Settle()
		want := calendarTestNode(t, headless, "calendar/grid/2026-03-01")
		if calendarTestNode(t, headless, "calendar/month").Label() != "March 2026" ||
			headless.FocusedNode() != want.NodeID() || monthChanges != 0 {
			t.Fatalf("same-frame clock switch + clear value: month=%q focus=%d want=%d months=%d",
				calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), want.NodeID(), monthChanges)
		}
		t.Run("same-frame clear value plus focus another cell adopts live clock", func(t *testing.T) {
			clock2 := core.NewState(time.Date(2026, time.February, 28, 12, 0, 0, 0, time.UTC))
			val2 := core.NewState(calendarTestDate(2026, time.January, 15))
			months2 := 0
			h2 := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				now := clock2.Get(cx)
				return calendar.WithClock(func() time.Time { return now },
					calendar.Calendar(val2.Get(cx)).ID("calendar").
						OnVisibleMonthChange(func(*core.Cx, calendar.Date) { months2++ }).Element())
			}))
			calendarTestFocus(t, h2, "calendar/grid/2026-01-15")
			other := calendarTestNode(t, h2, "calendar/grid/2026-01-20")
			clock2.Set(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
			val2.Set(calendar.Date{})
			h2.Focus(other.NodeID())
			h2.Settle()
			want2 := calendarTestNode(t, h2, "calendar/grid/2026-03-01")
			if calendarTestNode(t, h2, "calendar/month").Label() != "March 2026" ||
				h2.FocusedNode() != want2.NodeID() || months2 != 0 {
				t.Fatalf("concurrent clear+focus+clock switch: month=%q focus=%d want=%d months=%d",
					calendarTestNode(t, h2, "calendar/month").Label(), h2.FocusedNode(), want2.NodeID(), months2)
			}
		})
		t.Run("clearing value under system WithClock(nil) and without WithClock falls back cleanly", func(t *testing.T) {
			for _, withSystemClock := range []bool{true, false} {
				val := core.NewState(calendarTestDate(2020, time.January, 15))
				h := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
					cal := calendar.Calendar(val.Get(cx)).ID("calendar").Element()
					if withSystemClock {
						return calendar.WithClock(nil, cal)
					}
					return cal
				}))
				calendarTestFocus(t, h, "calendar/grid/2020-01-15")
				val.Set(calendar.Date{})
				h.Settle()
				if h.FocusedNode() == 0 || calendarTestNode(t, h, "calendar/month").Label() == "January 2020" {
					t.Fatalf("system/static fallback (withSystemClock=%v) failed: focus=%d month=%q",
						withSystemClock, h.FocusedNode(), calendarTestNode(t, h, "calendar/month").Label())
				}
			}
		})
	})

	t.Run("cell focus pending adoption precision", func(t *testing.T) {
		t.Run("same-frame FirstWeekday or non-clamping Min plus adjacent focus emits visible month once", func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				mutateProp func(firstWeekday *core.State[time.Weekday], minimum *core.State[calendar.Date])
			}{
				{
					name: "FirstWeekday",
					mutateProp: func(firstWeekday *core.State[time.Weekday], _ *core.State[calendar.Date]) {
						firstWeekday.Set(time.Monday)
					},
				},
				{
					name: "non-clamping Min",
					mutateProp: func(_ *core.State[time.Weekday], minimum *core.State[calendar.Date]) {
						minimum.Set(calendarTestDate(2024, time.December, 15))
					},
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					firstWeekday := core.NewState(time.Sunday)
					minimum := core.NewState(calendarTestDate(2024, time.December, 1))
					var months []calendar.Date
					headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
						return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
							FirstWeekday(firstWeekday.Get(cx)).Min(minimum.Get(cx)).
							OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
					}))
					calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
					adjacent := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
					tc.mutateProp(firstWeekday, minimum)
					headless.Focus(adjacent.NodeID())
					headless.Settle()
					want := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
					if calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
						headless.FocusedNode() != want.NodeID() ||
						len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
						t.Fatalf("adjacent focus with pending %s: month=%q focus=%d want=%d months=%v",
							tc.name, calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), want.NodeID(), months)
					}
				})
			}
		})
		t.Run("same-frame FirstWeekday or Min plus pointer click on active day keeps FocusVisible false", func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				mutateProp func(firstWeekday *core.State[time.Weekday], minimum *core.State[calendar.Date])
			}{
				{
					name: "FirstWeekday",
					mutateProp: func(firstWeekday *core.State[time.Weekday], _ *core.State[calendar.Date]) {
						firstWeekday.Set(time.Monday)
					},
				},
				{
					name: "non-clamping Min",
					mutateProp: func(_ *core.State[time.Weekday], minimum *core.State[calendar.Date]) {
						minimum.Set(calendarTestDate(2024, time.December, 15))
					},
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					firstWeekday := core.NewState(time.Sunday)
					minimum := core.NewState(calendarTestDate(2024, time.December, 1))
					headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
						return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
							FirstWeekday(firstWeekday.Get(cx)).Min(minimum.Get(cx)).Element()
					}))
					info, err := dev.InspectPath(headless, "calendar/grid/2025-01-15")
					if err != nil {
						t.Fatalf("inspect active day: %v", err)
					}
					center := info.Bounds.Center()
					headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
					tc.mutateProp(firstWeekday, minimum)
					headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
					headless.Settle()
					active := calendarTestNode(t, headless, "calendar/grid/2025-01-15")
					if headless.FocusedNode() != active.NodeID() || headless.FocusVisible() {
						t.Fatalf("pointer click on active day during %s update: focus=%d want=%d focusVisible=%v",
							tc.name, headless.FocusedNode(), active.NodeID(), headless.FocusVisible())
					}
				})
			}
		})
		t.Run("same-frame value returning to original month plus adjacent focus suppresses OnVisibleMonthChange", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			adjacent := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
			value.Set(calendarTestDate(2025, time.January, 10))
			headless.Focus(adjacent.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-01-10")
			if calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" ||
				headless.FocusedNode() != want.NodeID() || len(months) != 0 {
				t.Fatalf("same-frame value override + adjacent focus: month=%q focus=%d want=%d months=%v",
					calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), want.NodeID(), months)
			}
		})
	})

	t.Run("boundary year scrolled out of viewport scrolls back on boundary key", func(t *testing.T) {
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element())
		if err := headless.ClickPath("calendar/month"); err != nil {
			t.Fatalf("open years: %v", err)
		}
		headless.Press(core.KeyHome)
		active := calendarTestActiveOption(t, headless)
		if active.Label() != "1900" {
			t.Fatalf("Home year = %q, want 1900", active.Label())
		}
		rowHeight := active.Bounds().Height
		list := calendarTestNode(t, headless, "calendar/years")
		headless.Scroll(list.Bounds().Center().X, list.Bounds().Center().Y, 0, 80*rowHeight)
		if id := calendarTestNode(t, headless, "calendar/years").ActiveDescendantID(); id != "" {
			t.Fatalf("1900 should be unmounted after scrolling away, got ActiveDescendant=%q", id)
		}
		headless.Press(core.KeyHome)
		if got := calendarTestActiveOption(t, headless).Label(); got != "1900" {
			t.Fatalf("re-pressing Home did not scroll 1900 back into view: got %q", got)
		}
		headless.Scroll(list.Bounds().Center().X, list.Bounds().Center().Y, 0, 80*rowHeight)
		headless.Press(core.KeyUp)
		if got := calendarTestActiveOption(t, headless).Label(); got != "1900" {
			t.Fatalf("pressing Up at Min boundary did not scroll 1900 back into view: got %q", got)
		}
		headless.Press(core.KeyEnd)
		if got := calendarTestActiveOption(t, headless).Label(); got != "2100" {
			t.Fatalf("End year = %q, want 2100", got)
		}
		headless.Scroll(list.Bounds().Center().X, list.Bounds().Center().Y, 0, -80*rowHeight)
		headless.Press(core.KeyEnd)
		if got := calendarTestActiveOption(t, headless).Label(); got != "2100" {
			t.Fatalf("re-pressing End did not scroll 2100 back into view: got %q", got)
		}
	})

	t.Run("cell focus suppresses OnVisibleMonthChange when bounds change month", func(t *testing.T) {
		t.Run("same-month focus plus cross-month Min clamp suppresses month callback", func(t *testing.T) {
			minimum := core.NewState(calendarTestDate(2025, time.January, 1))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Min(minimum.Get(cx)).
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			sameMonth := calendarTestNode(t, headless, "calendar/grid/2025-01-20")
			minimum.Set(calendarTestDate(2025, time.February, 5))
			headless.Focus(sameMonth.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-02-05")
			if headless.FocusedNode() != want.NodeID() || len(months) != 0 {
				t.Fatalf("same-month focus + cross-month Min: focus=%d want=%d months=%v", headless.FocusedNode(), want.NodeID(), months)
			}
		})
		t.Run("adjacent February focus pushed to March by Min suppresses month callback", func(t *testing.T) {
			minimum := core.NewState(calendarTestDate(2025, time.January, 1))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Min(minimum.Get(cx)).
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			adjacent := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
			minimum.Set(calendarTestDate(2025, time.March, 5))
			headless.Focus(adjacent.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-03-05")
			if headless.FocusedNode() != want.NodeID() || len(months) != 0 {
				t.Fatalf("adjacent Feb focus pushed to Mar: focus=%d want=%d months=%v", headless.FocusedNode(), want.NodeID(), months)
			}
		})
		t.Run("adjacent February focus clamped back to January by Max suppresses month callback", func(t *testing.T) {
			maximum := core.NewState(calendarTestDate(2025, time.December, 31))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Max(maximum.Get(cx)).
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			adjacent := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
			maximum.Set(calendarTestDate(2025, time.January, 25))
			headless.Focus(adjacent.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-01-25")
			if headless.FocusedNode() != want.NodeID() || len(months) != 0 {
				t.Fatalf("adjacent Feb focus clamped back to Jan: focus=%d want=%d months=%v", headless.FocusedNode(), want.NodeID(), months)
			}
		})
		t.Run("adjacent February focus with Min still inside February emits February once", func(t *testing.T) {
			minimum := core.NewState(calendarTestDate(2025, time.January, 1))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Min(minimum.Get(cx)).
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			adjacent := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
			minimum.Set(calendarTestDate(2025, time.February, 5))
			headless.Focus(adjacent.NodeID())
			headless.Settle()
			want := calendarTestNode(t, headless, "calendar/grid/2025-02-05")
			if calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
				headless.FocusedNode() != want.NodeID() ||
				len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
				t.Fatalf("adjacent Feb focus with Min in Feb: month=%q focus=%d want=%d months=%v",
					calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), want.NodeID(), months)
			}
		})
	})

	t.Run("cell selection guards two-frame adoption window and pending value", func(t *testing.T) {
		t.Run("holding adjacent cell while Min narrows across two-frame window ignores stale click cleanly", func(t *testing.T) {
			for _, tc := range []struct {
				name      string
				nextMin   calendar.Date
				wantMonth string
			}{
				{"same-month narrow past clicked day", calendarTestDate(2025, time.February, 10), "February 2025"},
				{"cross-month narrow past clicked day", calendarTestDate(2025, time.March, 10), "March 2025"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					minimum := core.NewState(calendarTestDate(2025, time.January, 1))
					var changes []calendar.Date
					var months []calendar.Date
					headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
						return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
							Min(minimum.Get(cx)).
							OnChange(func(_ *core.Cx, d calendar.Date) { changes = append(changes, d) }).
							OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
					}))
					info, err := dev.InspectPath(headless, "calendar/grid/2025-02-01")
					if err != nil {
						t.Fatalf("inspect adjacent cell: %v", err)
					}
					center := info.Bounds.Center()
					headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
					headless.Settle()
					headless.Blur()
					headless.Settle()
					minimum.Set(tc.nextMin)
					headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
					headless.Settle()
					if calendarTestNode(t, headless, "calendar/month").Label() != tc.wantMonth ||
						headless.FocusedNode() != 0 || len(changes) != 0 || len(months) != 0 || len(headless.Errors()) != 0 {
						t.Fatalf("stale adjacent click after Min narrowing: month=%q focus=%d changes=%v months=%v errors=%v",
							calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), changes, months, headless.Errors())
					}
					for range 4 {
						headless.Press(core.KeyTab)
					}
					want := calendarTestNode(t, headless, "calendar/grid/"+tc.nextMin.String())
					if headless.FocusedNode() != want.NodeID() {
						t.Fatalf("active day after stale click was corrupted: focus=%d want=%d", headless.FocusedNode(), want.NodeID())
					}
				})
			}
		})
		t.Run("same-frame value change plus adjacent cell release suppresses stale month transition", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			var changes []calendar.Date
			var months []calendar.Date
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				return calendar.Calendar(value.Get(cx)).ID("calendar").
					OnChange(func(_ *core.Cx, d calendar.Date) { changes = append(changes, d) }).
					OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
			}))
			info, err := dev.InspectPath(headless, "calendar/grid/2025-02-01")
			if err != nil {
				t.Fatalf("inspect adjacent cell: %v", err)
			}
			center := info.Bounds.Center()
			headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			headless.Blur()
			headless.Settle()
			value.Set(calendarTestDate(2025, time.April, 20))
			headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			calendarTestNode(t, headless, "calendar/grid/2025-04-20")
			if calendarTestNode(t, headless, "calendar/month").Label() != "April 2025" ||
				len(changes) != 0 || len(months) != 0 {
				t.Fatalf("same-frame value + adjacent click: month=%q changes=%v months=%v",
					calendarTestNode(t, headless, "calendar/month").Label(), changes, months)
			}
		})
	})

	t.Run("clock switch to nil and mounted zero-value calendar single-build init", func(t *testing.T) {
		t.Run("switching custom WithClock to nil while clearing value adopts system clock", func(t *testing.T) {
			useCustom := core.NewState(true)
			value := core.NewState(calendarTestDate(2020, time.March, 10))
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				var nowFn func() time.Time
				if useCustom.Get(cx) {
					nowFn = func() time.Time { return time.Date(2020, time.January, 15, 12, 0, 0, 0, time.UTC) }
				}
				return calendar.WithClock(nowFn, calendar.Calendar(value.Get(cx)).ID("calendar").Element())
			}))
			calendarTestFocus(t, headless, "calendar/grid/2020-03-10")
			useCustom.Set(false)
			value.Set(calendar.Date{})
			headless.Settle()
			if headless.FocusedNode() == 0 || calendarTestNode(t, headless, "calendar/month").Label() == "January 2020" {
				t.Fatalf("custom->nil clock switch fell back to stale custom date: focus=%d month=%q",
					headless.FocusedNode(), calendarTestNode(t, headless, "calendar/month").Label())
			}
		})
		t.Run("newly mounted zero-value Calendar under settled WithClock renders target month in single build", func(t *testing.T) {
			current := time.Date(2026, time.February, 28, 23, 59, 0, 0, time.UTC)
			clockNow := core.NewState(current)
			show := core.NewState(false)
			var firstFocus calendar.Date
			dayBuilds := 0
			headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
				now := clockNow.Get(cx)
				var child core.Element = core.Div()
				if show.Get(cx) {
					child = calendar.Calendar(calendar.Date{}).ID("calendar").
						DayContent(func(dcx *core.Cx, day calendar.Date, state calendar.DayState) core.Element {
							if !core.IsVerifyReadOnly(dcx) && state.Focused {
								dayBuilds++
								firstFocus = day
							}
							return core.Text(day.String())
						}).Element()
				}
				return calendar.WithClock(func() time.Time { return now }, child)
			}))
			// Settle WithClock update first (same-frame WithClock swap lag tracked in FOLLOWUPS #156).
			clockNow.Set(time.Date(2026, time.March, 1, 23, 59, 0, 0, time.UTC))
			headless.Settle()
			show.Set(true)
			headless.Frame()
			want := calendarTestDate(2026, time.March, 1)
			if firstFocus != want || dayBuilds != 1 || calendarTestNode(t, headless, "calendar/month").Label() != "March 2026" {
				t.Fatalf("first-frame mounted zero-value calendar: focus=%v builds=%d month=%q",
					firstFocus, dayBuilds, calendarTestNode(t, headless, "calendar/month").Label())
			}
			headless.Settle()
			if dayBuilds != 1 {
				t.Fatalf("extra post-mount rebuild occurred without state change: builds=%d, want 1", dayBuilds)
			}
			for range 4 {
				headless.Press(core.KeyTab)
			}
			if got := headless.FocusedNode(); got != calendarTestNode(t, headless, "calendar/grid/2026-03-01").NodeID() {
				t.Fatalf("mounted zero-value calendar active day focus=%d, want 2026-03-01", got)
			}
		})
	})

	t.Run("stale previous-month click after same-month Min narrowing is ignored", func(t *testing.T) {
		minimum := core.NewState(calendarTestDate(2025, time.January, 1))
		var months []calendar.Date
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(calendarTestDate(2025, time.February, 15)).ID("calendar").
				Min(minimum.Get(cx)).
				OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
		}))
		info, err := dev.InspectPath(headless, "calendar/previous")
		if err != nil {
			t.Fatalf("inspect previous button: %v", err)
		}
		center := info.Bounds.Center()
		headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
		headless.Settle()
		minimum.Set(calendarTestDate(2025, time.February, 5))
		headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
		headless.Settle()
		headless.Press(core.KeyTab)
		headless.Press(core.KeyTab)
		headless.Press(core.KeyTab)
		want := calendarTestNode(t, headless, "calendar/grid/2025-02-15")
		if headless.FocusedNode() != want.NodeID() ||
			calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
			len(months) != 0 {
			t.Fatalf("stale previous button click moved active day: focus=%d want=%d month=%q months=%v",
				headless.FocusedNode(), want.NodeID(), calendarTestNode(t, headless, "calendar/month").Label(), months)
		}
	})

	t.Run("same-row inactive pointer focus and Today description ordering", func(t *testing.T) {
		t.Run("clicking same-month same-row inactive cell keeps FocusVisible false", func(t *testing.T) {
			var changes []calendar.Date
			headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
				OnChange(func(_ *core.Cx, d calendar.Date) { changes = append(changes, d) }).Element())
			info, err := dev.InspectPath(headless, "calendar/grid/2025-01-16")
			if err != nil {
				t.Fatalf("inspect same-row cell: %v", err)
			}
			center := info.Bounds.Center()
			headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			target := calendarTestNode(t, headless, "calendar/grid/2025-01-16")
			if headless.FocusedNode() != target.NodeID() || headless.FocusVisible() {
				t.Fatalf("pointer down on same-row cell: focus=%d want=%d focusVisible=%v",
					headless.FocusedNode(), target.NodeID(), headless.FocusVisible())
			}
			headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			if headless.FocusedNode() != target.NodeID() || headless.FocusVisible() ||
				len(changes) != 1 || changes[0] != calendarTestDate(2025, time.January, 16) {
				t.Fatalf("pointer click on same-row cell: focus=%d focusVisible=%v changes=%v",
					headless.FocusedNode(), headless.FocusVisible(), changes)
			}
		})
		t.Run("Today appears before Unavailable and OutOfRange in combined cell description", func(t *testing.T) {
			todayTime := time.Date(2025, time.January, 15, 12, 0, 0, 0, time.UTC)
			unavailHost := calendarTestHost(t, calendar.WithClock(func() time.Time { return todayTime },
				calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Unavailable(func(d calendar.Date) bool { return d == calendarTestDate(2025, time.January, 15) }).Element()))
			if got := calendarTestNode(t, unavailHost, "calendar/grid/2025-01-15").Description(); got != "today, Unavailable" {
				t.Fatalf("Today+Unavailable description = %q, want %q", got, "today, Unavailable")
			}
			outOfRangeHost := calendarTestHost(t, calendar.WithClock(func() time.Time { return todayTime },
				calendar.Calendar(calendarTestDate(2025, time.January, 20)).ID("calendar").
					Min(calendarTestDate(2025, time.January, 20)).Element()))
			if got := calendarTestNode(t, outOfRangeHost, "calendar/grid/2025-01-15").Description(); got != "today, Outside allowed range" {
				t.Fatalf("Today+OutOfRange description = %q, want %q", got, "today, Outside allowed range")
			}
		})
	})

	t.Run("stale year option interactions during external state adoption are ignored", func(t *testing.T) {
		t.Run("stale year row pointer release after external value exits year mode", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("open years: %v", err)
			}
			headless.Press(core.KeyDown)
			option := calendarTestActiveOption(t, headless)
			if option.Label() != "2026" {
				t.Fatalf("active year option = %q, want 2026", option.Label())
			}
			center := option.Bounds().Center()
			headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			outside := calendarTestFocus(t, headless, "outside")
			value.Set(calendarTestDate(2025, time.May, 20))
			headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			if calendarTestNode(t, headless, "calendar/month").Label() != "May 2025" ||
				headless.FocusedNode() != outside.NodeID() || len(months) != 0 {
				t.Fatalf("stale year pointer release corrupted state: month=%q focus=%d want=%d months=%v",
					calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), outside.NodeID(), months)
			}
			calendarTestNode(t, headless, "calendar/grid/2025-05-20")
		})
		t.Run("stale year row click after external value exits year mode", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("open years: %v", err)
			}
			headless.Press(core.KeyDown)
			option := calendarTestActiveOption(t, headless)
			if option.Label() != "2026" {
				t.Fatalf("active year option = %q, want 2026", option.Label())
			}
			center := option.Bounds().Center()
			outside := calendarTestFocus(t, headless, "outside")
			value.Set(calendarTestDate(2025, time.May, 20))
			headless.ClickAt(center)
			if calendarTestNode(t, headless, "calendar/month").Label() != "May 2025" ||
				headless.FocusedNode() != outside.NodeID() || len(months) != 0 {
				t.Fatalf("stale year ClickAt corrupted state: month=%q focus=%d want=%d months=%v",
					calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), outside.NodeID(), months)
			}
			calendarTestNode(t, headless, "calendar/grid/2025-05-20")
		})
		t.Run("stale year row pointer release after bounds inversion exits year mode", func(t *testing.T) {
			minimum := core.NewState(calendarTestDate(2025, time.January, 1))
			maximum := core.NewState(calendarTestDate(2026, time.December, 31))
			var months []calendar.Date
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
						Min(minimum.Get(cx)).Max(maximum.Get(cx)).
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			if err := headless.ClickPath("calendar/month"); err != nil {
				t.Fatalf("open years: %v", err)
			}
			headless.Press(core.KeyDown)
			option := calendarTestActiveOption(t, headless)
			center := option.Bounds().Center()
			headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			outside := calendarTestFocus(t, headless, "outside")
			minimum.Set(calendarTestDate(2027, time.January, 1))
			headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			grid := calendarTestNode(t, headless, "calendar/grid")
			if grid.Description() != "No selectable dates" ||
				headless.FocusedNode() != outside.NodeID() || len(months) != 0 {
				t.Fatalf("stale year release during inversion: desc=%q focus=%d want=%d months=%v",
					grid.Description(), headless.FocusedNode(), outside.NodeID(), months)
			}
		})
	})

	t.Run("semantic activate select and set_value on adjacent month match pointer navigation", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			action string
			arg    string
		}{
			{"activate", "activate", ""},
			{"select", "select", ""},
			{"set_value", "set_value", "2025-02-01"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				value := core.NewState(calendarTestDate(2025, time.January, 15))
				var changes []calendar.Date
				var months []calendar.Date
				headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").
						OnChange(func(_ *core.Cx, d calendar.Date) {
							changes = append(changes, d)
							value.Set(d)
						}).
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
				}))
				if !headless.PerformAction("calendar/grid/2025-02-01", tc.action, tc.arg) {
					t.Fatalf("semantic %s rejected available adjacent-month day", tc.action)
				}
				headless.Settle()
				want := calendarTestNode(t, headless, "calendar/grid/2025-02-01")
				if calendarTestNode(t, headless, "calendar/month").Label() != "February 2025" ||
					headless.FocusedNode() != want.NodeID() ||
					len(changes) != 1 || changes[0] != calendarTestDate(2025, time.February, 1) ||
					len(months) != 1 || months[0] != calendarTestDate(2025, time.February, 1) {
					t.Fatalf("semantic %s on adjacent day: month=%q focus=%d want=%d changes=%v months=%v",
						tc.action, calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), want.NodeID(), changes, months)
				}
			})
		}
	})

	t.Run("stale month semantic actions and adjacent pointer down during two-frame adoption are ignored", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			action string
			arg    string
		}{
			{"activate", "activate", ""},
			{"select", "select", ""},
			{"set_value", "set_value", "2025-02-01"},
		} {
			t.Run("stale semantic "+tc.name, func(t *testing.T) {
				value := core.NewState(calendarTestDate(2025, time.January, 15))
				var changes []calendar.Date
				var months []calendar.Date
				headless := calendarTestHost(t, core.Row(
					core.Func(func(cx *core.Cx) core.Element {
						return calendar.Calendar(value.Get(cx)).ID("calendar").
							OnChange(func(_ *core.Cx, d calendar.Date) { changes = append(changes, d) }).
							OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
					}),
					core.Div(core.Text("outside")).ID("outside").Focusable(true),
				))
				outside := calendarTestFocus(t, headless, "outside")
				value.Set(calendarTestDate(2025, time.April, 20))
				ok := headless.PerformAction("calendar/grid/2025-02-01", tc.action, tc.arg)
				headless.Settle()
				if tc.action == "set_value" && ok {
					t.Fatal("stale set_value unexpectedly returned true")
				}
				if calendarTestNode(t, headless, "calendar/month").Label() != "April 2025" ||
					headless.FocusedNode() != outside.NodeID() || len(changes) != 0 || len(months) != 0 {
					t.Fatalf("stale semantic %s corrupted state: month=%q focus=%d want=%d changes=%v months=%v",
						tc.action, calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), outside.NodeID(), changes, months)
				}
			})
		}
		t.Run("stale adjacent pointer down does not pull external focus into calendar", func(t *testing.T) {
			value := core.NewState(calendarTestDate(2025, time.January, 15))
			var changes []calendar.Date
			var months []calendar.Date
			headless := calendarTestHost(t, core.Row(
				core.Func(func(cx *core.Cx) core.Element {
					return calendar.Calendar(value.Get(cx)).ID("calendar").
						OnChange(func(_ *core.Cx, d calendar.Date) { changes = append(changes, d) }).
						OnVisibleMonthChange(func(_ *core.Cx, m calendar.Date) { months = append(months, m) }).Element()
				}),
				core.Div(core.Text("outside")).ID("outside").Focusable(true),
			))
			info, err := dev.InspectPath(headless, "calendar/grid/2025-02-01")
			if err != nil {
				t.Fatalf("inspect adjacent cell: %v", err)
			}
			center := info.Bounds.Center()
			outside := calendarTestFocus(t, headless, "outside")
			value.Set(calendarTestDate(2025, time.April, 20))
			headless.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: center})
			headless.Settle()
			if calendarTestNode(t, headless, "calendar/month").Label() != "April 2025" ||
				headless.FocusedNode() != outside.NodeID() || len(changes) != 0 || len(months) != 0 {
				t.Fatalf("stale adjacent pointer down pulled focus: month=%q focus=%d want=%d changes=%v months=%v",
					calendarTestNode(t, headless, "calendar/month").Label(), headless.FocusedNode(), outside.NodeID(), changes, months)
			}
		})
	})

	t.Run("Finnish weekday column headers use standalone CLDR forms", func(t *testing.T) {
		headless := calendarTestHost(t, calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
			Locale(core.Locale{RegionalFormat: "fi-FI", Languages: []string{"fi-FI"}}).Element())
		headerRow := calendarTestNode(t, headless, "calendar/grid").Child(0)
		monday := headerRow.Child(0).Label()
		sunday := headerRow.Child(6).Label()
		if monday != "maanantai" || sunday != "sunnuntai" {
			t.Fatalf("fi-FI weekday column headers = (%q, %q), want (maanantai, sunnuntai)", monday, sunday)
		}
	})

	t.Run("keyboard Enter and Space selection match pointer and semantic selection", func(t *testing.T) {
		value := core.NewState(calendarTestDate(2025, time.January, 15))
		var changes []calendar.Date
		headless := calendarTestHost(t, core.Func(func(cx *core.Cx) core.Element {
			return calendar.Calendar(value.Get(cx)).ID("calendar").
				OnChange(func(_ *core.Cx, d calendar.Date) {
					changes = append(changes, d)
					value.Set(d)
				}).Element()
		}))
		calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
		headless.Press(core.KeyRight)
		headless.Press(core.KeyEnter)
		headless.Press(core.KeyEnter)
		headless.Press(core.KeyRight)
		headless.Press(core.KeySpace)
		if len(changes) != 2 ||
			changes[0] != calendarTestDate(2025, time.January, 16) ||
			changes[1] != calendarTestDate(2025, time.January, 17) {
			t.Fatalf("keyboard Enter/Space changes = %v, want [2025-01-16 2025-01-17]", changes)
		}
	})

	t.Run("keyboard Enter and Space on non-clickable grid routes through grid key handler", func(t *testing.T) {
		t.Run("no callback consumes keys without changing month or focus", func(t *testing.T) {
			bubbled := 0
			headless := calendarTestHost(t, core.Div(
				calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").Element(),
			).OnKeyDown(func(*core.Cx, core.KeyEvent) bool {
				bubbled++
				return true
			}))
			active := calendarTestFocus(t, headless, "calendar/grid/2025-01-15")
			headless.Press(core.KeyEnter)
			headless.Press(core.KeySpace)
			if bubbled != 0 ||
				headless.FocusedNode() != active.NodeID() ||
				calendarTestNode(t, headless, "calendar/month").Label() != "January 2025" {
				t.Fatalf("no-callback grid Enter/Space: bubbled=%d focus=%d want=%d month=%q",
					bubbled, headless.FocusedNode(), active.NodeID(),
					calendarTestNode(t, headless, "calendar/month").Label())
			}
		})
		t.Run("inverted bounds consumes keys without emitting changes", func(t *testing.T) {
			bubbled := 0
			changes := 0
			headless := calendarTestHost(t, core.Div(
				calendar.Calendar(calendarTestDate(2025, time.January, 15)).ID("calendar").
					Min(calendarTestDate(2025, time.February, 1)).
					Max(calendarTestDate(2025, time.January, 1)).
					OnChange(func(*core.Cx, calendar.Date) { changes++ }).Element(),
			).OnKeyDown(func(*core.Cx, core.KeyEvent) bool {
				bubbled++
				return true
			}))
			grid := calendarTestFocus(t, headless, "calendar/grid")
			headless.Press(core.KeyEnter)
			headless.Press(core.KeySpace)
			if bubbled != 0 || changes != 0 || headless.FocusedNode() != grid.NodeID() {
				t.Fatalf("inverted grid Enter/Space: bubbled=%d changes=%d focus=%d want=%d",
					bubbled, changes, headless.FocusedNode(), grid.NodeID())
			}
		})
	})
}

func TestCalendarStandaloneNoAutoFocus(t *testing.T) {
	t.Parallel()

	h := dev.NewHeadless(
		core.Column(
			core.Div().ID("before").Focusable(true).Style(core.NewStyle().Width(24).Height(24).Build()),
			calendar.Calendar(calendarTestDate(2025, time.May, 10)).ID("calendar").Element(),
		),
		dev.WithSize(420, 460),
		dev.WithManualClock(),
	)
	defer h.Close()

	h.Settle()
	if h.FocusedNode() != 0 {
		t.Fatalf("standalone Calendar unexpectedly stole focus on mount: focused=%v", h.FocusedNode())
	}
	before := calendarTestNode(t, h, "before")
	h.Focus(before.NodeID())
	h.Settle()
	if h.FocusedNode() != before.NodeID() {
		t.Fatalf("focus did not stay on sibling button: focused=%v want=%v", h.FocusedNode(), before.NodeID())
	}
}
