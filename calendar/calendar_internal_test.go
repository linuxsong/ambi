package calendar

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/core"
)

func TestCalendarEntryDayAndInvertedBounds(t *testing.T) {
	minimum := DateOf(2025, time.January, 10)
	maximum := DateOf(2025, time.February, 20)
	requested := DateOf(2025, time.January, 15)
	unavailableCalls := 0
	props := calendarProps{minimum: minimum, maximum: maximum, unavailable: func(Date) bool {
		unavailableCalls++
		return true
	}}
	if got := calendarEntryDay(props, requested); got != requested || unavailableCalls != 0 {
		t.Fatalf("in-range entry = %v calls=%d, want %v and zero calls", got, unavailableCalls, requested)
	}
	below := DateOf(2025, time.January, 1)
	props.unavailable = func(day Date) bool {
		unavailableCalls++
		return day == minimum || day == minimum.AddDays(1)
	}
	if got, want := calendarEntryDay(props, below), minimum.AddDays(2); got != want || unavailableCalls != 3 {
		t.Fatalf("lower clamped entry = %v calls=%d, want %v and 3 calls", got, unavailableCalls, want)
	}
	unavailableCalls = 0
	props.unavailable = func(day Date) bool {
		unavailableCalls++
		return day == maximum
	}
	above := DateOf(2025, time.March, 1)
	if got, want := calendarEntryDay(props, above), maximum.AddDays(-1); got != want || unavailableCalls != 2 {
		t.Fatalf("upper clamped entry = %v calls=%d, want %v and 2 calls", got, unavailableCalls, want)
	}
	unavailableCalls = 0
	props.maximum = DateOf(2026, time.February, 20)
	props.unavailable = func(Date) bool {
		unavailableCalls++
		return true
	}
	if got := calendarEntryDay(props, below); got != minimum || unavailableCalls != 400 {
		t.Fatalf("failed scan entry = %v calls=%d, want boundary %v and 400 calls", got, unavailableCalls, minimum)
	}
	for _, inverted := range []calendarProps{
		{minimum: DateOf(2025, time.December, 31), maximum: DateOf(2025, time.January, 1)},
		{minimum: DateOf(2026, time.January, 1), maximum: DateOf(2025, time.December, 31)},
	} {
		inverted.unavailable = func(Date) bool {
			t.Fatal("inverted bounds must not call Unavailable during entry")
			return false
		}
		if got := calendarEntryDay(inverted, requested); got != requested {
			t.Fatalf("inverted entry moved anchor to %v", got)
		}
		bounds := calendarYearBounds(inverted.minimum, inverted.maximum, requested)
		if bounds.Min != 1 || bounds.Max != 0 || bounds.Len() != 0 {
			t.Fatalf("inverted year bounds = %+v Len=%d, want {1 0} Len=0", bounds, bounds.Len())
		}
	}
	for _, test := range []struct {
		name    string
		props   calendarProps
		day     Date
		minimum int
		maximum int
	}{
		{"default", calendarProps{}, requested, 1900, 2100},
		{"single lower", calendarProps{minimum: DateOf(2200, time.January, 1)}, DateOf(2200, time.January, 1), 2200, 2300},
		{"single upper", calendarProps{maximum: DateOf(1800, time.December, 31)}, DateOf(1800, time.December, 31), 1700, 1800},
		{"explicit both", calendarProps{minimum: DateOf(2020, time.January, 1), maximum: DateOf(2022, time.December, 31)}, requested, 2020, 2022},
		{"included lower year", calendarProps{}, DateOf(1, time.January, 1), 1, 2100},
		{"included upper year", calendarProps{}, DateOf(9999, time.December, 31), 1900, 9999},
	} {
		t.Run(test.name, func(t *testing.T) {
			bounds := calendarYearBounds(test.props.minimum, test.props.maximum, test.day)
			if bounds.Min != test.minimum || bounds.Max != test.maximum {
				t.Fatalf("year bounds = %+v, want %d..%d", bounds, test.minimum, test.maximum)
			}
		})
	}
}

func TestCalendarPrivateYearKeyAndRTLGlyphs(t *testing.T) {
	first := privateYearKey(2025)
	if first != privateYearKey(2025) || first == privateYearKey(2026) || strings.ContainsAny(first, "0123456789") || len(first) != 16 {
		t.Fatalf("private year keys are not stable opaque identifiers: %q", first)
	}
	if previous, next := calendarMonthNavigationGlyphs(false); previous != "‹" || next != "›" {
		t.Fatalf("LTR glyphs = %q %q", previous, next)
	}
	if previous, next := calendarMonthNavigationGlyphs(true); previous != "›" || next != "‹" {
		t.Fatalf("RTL glyphs = %q %q", previous, next)
	}
}

func TestCalendarStringsDataOracle(t *testing.T) {
	defaults := DefaultStrings()
	tests := []struct {
		name         string
		wantDefault  string
		publicValue  func(Strings) string
		privateValue func(*stringSetData) string
		setValue     func(*Strings, string)
	}{
		{"CalendarSelectableRange", "Selectable dates: {min} to {max}", func(value Strings) string { return value.CalendarSelectableRange }, func(value *stringSetData) string { return value.calendarSelectableRange }, func(value *Strings, text string) { value.CalendarSelectableRange = text }},
		{"CalendarSelectableFrom", "Selectable dates: from {min}", func(value Strings) string { return value.CalendarSelectableFrom }, func(value *stringSetData) string { return value.calendarSelectableFrom }, func(value *Strings, text string) { value.CalendarSelectableFrom = text }},
		{"CalendarSelectableUntil", "Selectable dates: until {max}", func(value Strings) string { return value.CalendarSelectableUntil }, func(value *stringSetData) string { return value.calendarSelectableUntil }, func(value *Strings, text string) { value.CalendarSelectableUntil = text }},
		{"CalendarNoSelectableDates", "No selectable dates", func(value Strings) string { return value.CalendarNoSelectableDates }, func(value *stringSetData) string { return value.calendarNoSelectableDates }, func(value *Strings, text string) { value.CalendarNoSelectableDates = text }},
		{"CalendarEarliestSelectable", "Already at the earliest selectable date", func(value Strings) string { return value.CalendarEarliestSelectable }, func(value *stringSetData) string { return value.calendarEarliestSelectable }, func(value *Strings, text string) { value.CalendarEarliestSelectable = text }},
		{"CalendarLatestSelectable", "Already at the latest selectable date", func(value Strings) string { return value.CalendarLatestSelectable }, func(value *stringSetData) string { return value.calendarLatestSelectable }, func(value *Strings, text string) { value.CalendarLatestSelectable = text }},
		{"CalendarOutOfRange", "Outside allowed range", func(value Strings) string { return value.CalendarOutOfRange }, func(value *stringSetData) string { return value.calendarOutOfRange }, func(value *Strings, text string) { value.CalendarOutOfRange = text }},
		{"DateDraftIncomplete", "Incomplete date", func(value Strings) string { return value.DateDraftIncomplete }, func(value *stringSetData) string { return value.dateDraftIncomplete }, func(value *Strings, text string) { value.DateDraftIncomplete = text }},
		{"DateInvalidDay", "{monthYear} does not have {day} days", func(value Strings) string { return value.DateInvalidDay }, func(value *stringSetData) string { return value.dateInvalidDay }, func(value *Strings, text string) { value.DateInvalidDay = text }},
		{"TimeDraftIncomplete", "Incomplete time", func(value Strings) string { return value.TimeDraftIncomplete }, func(value *stringSetData) string { return value.timeDraftIncomplete }, func(value *Strings, text string) { value.TimeDraftIncomplete = text }},
	}
	emptyResolved := NewStrings(Strings{}).resolved()
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.publicValue(defaults); got != test.wantDefault {
				t.Fatalf("DefaultStrings = %q, want %q", got, test.wantDefault)
			}
			if got := test.privateValue(emptyResolved); got != test.wantDefault {
				t.Fatalf("empty fallback = %q, want %q", got, test.wantDefault)
			}
			custom := "custom " + test.name
			var input Strings
			test.setValue(&input, custom)
			if got := test.publicValue(input); got != custom {
				t.Fatalf("public override = %q, want %q", got, custom)
			}
			if got := test.privateValue(NewStrings(input).resolved()); got != custom {
				t.Fatalf("private override = %q, want %q", got, custom)
			}
		})
	}
	var zero StringSet
	if !stringSetEqual(zero, NewStrings(DefaultStrings())) || !stringSetEqual(zero, NewStrings(Strings{})) {
		t.Fatal("zero, default, and all-empty StringSet values must be equivalent")
	}
}

func TestCalendarPrivateAcceptHook(t *testing.T) {
	day := DateOf(2025, time.May, 10)
	props := core.NewCustomState(calendarProps{value: day}, func(calendarProps, calendarProps) bool { return false })
	component := &calendarComp{props: props}
	acceptCalls := 0
	publicCalls := 0
	next := props.Peek()
	next.onAccept = func(_ *core.Cx, accepted Date) bool {
		acceptCalls++
		if accepted != day {
			t.Fatalf("accepted day = %v, want %v", accepted, day)
		}
		return true
	}
	next.onChange = func(*core.Cx, Date) { publicCalls++ }
	props.Set(next)
	if !component.trySelect(nil, day) || acceptCalls != 1 || publicCalls != 0 {
		t.Fatalf("same-day accept: result=true calls=%d public=%d", acceptCalls, publicCalls)
	}
	next.onAccept = func(*core.Cx, Date) bool {
		acceptCalls++
		return false
	}
	props.Set(next)
	newDay := day.AddDays(1)
	if component.trySelect(nil, newDay) || acceptCalls != 2 || publicCalls != 0 {
		t.Fatalf("rejected accept: calls=%d public=%d", acceptCalls, publicCalls)
	}
	next.onAccept = func(_ *core.Cx, accepted Date) bool {
		acceptCalls++
		return accepted == newDay
	}
	props.Set(next)
	if !component.trySelect(nil, newDay) || acceptCalls != 3 || publicCalls != 1 {
		t.Fatalf("changed accept: calls=%d public=%d", acceptCalls, publicCalls)
	}
	next.readOnly = true
	props.Set(next)
	if component.trySelect(nil, day.AddDays(2)) || acceptCalls != 3 || publicCalls != 1 {
		t.Fatal("read-only selection must reject before accept and public callbacks")
	}
	next.readOnly = false
	next.minimum = day.AddDays(10)
	props.Set(next)
	if component.trySelect(nil, day) || acceptCalls != 3 {
		t.Fatal("out-of-range selection must reject before accept")
	}
	next.minimum = Date{}
	next.unavailable = func(Date) bool { return true }
	props.Set(next)
	if component.trySelect(nil, day) || acceptCalls != 3 {
		t.Fatal("unavailable selection must reject before accept")
	}
	invertedMinimum := DateOf(2025, time.December, 31)
	invertedMaximum := DateOf(2025, time.January, 1)
	invertedProps := core.NewCustomState(calendarProps{
		minimum: invertedMinimum, maximum: invertedMaximum,
	}, func(calendarProps, calendarProps) bool { return false })
	yearComponent := &calendarComp{
		props: invertedProps,
		view: core.NewState(calendarView{
			focusedDay: day, mode: calendarModeYears, yearCursor: 2025,
			minimum: invertedMinimum, maximum: invertedMaximum, firstWeekday: time.Sunday,
		}),
	}
	if !yearComponent.yearKeyDown(nil, core.KeyEvent{Key: core.KeyUp}) {
		t.Fatal("empty year window did not consume navigation")
	}
	if yearComponent.yearKeyDown(nil, core.KeyEvent{Key: core.KeyUp, Modifiers: core.ModifierControl}) {
		t.Fatal("modified year navigation must bubble")
	}
	if !yearComponent.yearKeyDown(nil, core.KeyEvent{Key: core.KeyEscape, Repeat: true}) {
		t.Fatal("repeated Escape must remain consumed")
	}
	yearComponent.selectYear(nil, 2025)
	yearComponent.stepMonth(nil, calendarNavigateNextMonth, false)
	yearComponent.toggleYearMode(nil)
	disabledProps := core.NewCustomState(calendarProps{disabled: true}, func(calendarProps, calendarProps) bool { return false })
	yearComponent.props = disabledProps
	yearComponent.view.Set(calendarView{focusedDay: day, mode: calendarModeYears, yearCursor: 2025, firstWeekday: time.Sunday})
	yearComponent.selectYear(nil, 2025)
	yearComponent.stepMonth(nil, calendarNavigateNextMonth, false)
	yearComponent.toggleYearMode(nil)
	normalProps := core.NewCustomState(calendarProps{}, func(calendarProps, calendarProps) bool { return false })
	yearComponent.props = normalProps
	yearComponent.selectYear(nil, -1)
	yearComponent.view.Set(calendarView{focusedDay: day, mode: calendarModeGrid, minimum: day, maximum: day, firstWeekday: time.Sunday})
	yearComponent.stepMonth(nil, calendarNavigateNextMonth, false)
	keyboardAccepts := 0
	weekday := time.Sunday
	keyboardProps := core.NewCustomState(calendarProps{
		value: day, firstWeekday: &weekday,
		onAccept: func(*core.Cx, Date) bool { keyboardAccepts++; return true },
	}, func(calendarProps, calendarProps) bool { return false })
	keyboardComponent := &calendarComp{
		props: keyboardProps,
		view:  core.NewState(calendarView{focusedDay: day, mode: calendarModeGrid, firstWeekday: weekday}),
	}
	if !keyboardComponent.gridKeyDown(nil, core.KeyEvent{Key: core.KeyEnter}) ||
		!keyboardComponent.gridKeyDown(nil, core.KeyEvent{Key: core.KeySpace}) ||
		keyboardAccepts != 0 {
		t.Fatalf("grid Enter/Space must reject while value adoption is pending: accepts=%d", keyboardAccepts)
	}
	keyboardComponent.adoptedValue = day
	if !keyboardComponent.gridKeyDown(nil, core.KeyEvent{Key: core.KeyEnter}) || keyboardAccepts != 1 {
		t.Fatalf("grid Enter handler accepts=%d", keyboardAccepts)
	}
	if !keyboardComponent.gridKeyDown(nil, core.KeyEvent{Key: core.KeySpace}) || keyboardAccepts != 2 {
		t.Fatalf("grid Space handler accepts=%d", keyboardAccepts)
	}
	keyboardComponent.view.Set(calendarView{focusedDay: day, mode: calendarModeYears, yearCursor: 2025, firstWeekday: weekday})
	if !keyboardComponent.gridKeyDown(nil, core.KeyEvent{Key: core.KeyEnter}) ||
		!keyboardComponent.gridKeyDown(nil, core.KeyEvent{Key: core.KeySpace}) ||
		keyboardAccepts != 2 {
		t.Fatalf("grid Enter/Space must reject outside grid mode: accepts=%d", keyboardAccepts)
	}
	jan15 := DateOf(2025, time.January, 15)
	jan1 := DateOf(2025, time.January, 1)
	feb1 := DateOf(2025, time.February, 1)
	validView := calendarView{focusedDay: jan15, mode: calendarModeGrid, minimum: jan1, maximum: DateOf(2025, time.March, 31), firstWeekday: time.Sunday}
	validProps := calendarProps{value: jan15, minimum: jan1, maximum: DateOf(2025, time.March, 31)}
	if !canSelectGridDay(validView, validProps, jan15, jan1, feb1) {
		t.Fatal("valid grid day should pass canSelectGridDay")
	}
	if canSelectGridDay(calendarView{focusedDay: jan15, mode: calendarModeYears}, validProps, jan15, jan1, feb1) ||
		canSelectGridDay(validView, calendarProps{value: jan15, disabled: true}, jan15, jan1, feb1) ||
		canSelectGridDay(calendarView{focusedDay: jan15, minimum: feb1, maximum: jan1}, validProps, jan15, jan1, feb1) ||
		canSelectGridDay(validView, calendarProps{value: feb1, minimum: jan1, maximum: DateOf(2025, time.March, 31)}, jan15, jan1, feb1) ||
		canSelectGridDay(validView, validProps, jan15, feb1, feb1) ||
		canSelectGridDay(calendarView{focusedDay: jan15, minimum: DateOf(2025, time.February, 10)}, validProps, jan15, jan1, feb1) ||
		canSelectGridDay(validView, calendarProps{value: jan15, minimum: DateOf(2025, time.February, 10)}, jan15, jan1, feb1) {
		t.Fatal("invalid mode, disabled, inverted, pending value, stale month, or out-of-range props must be rejected by canSelectGridDay")
	}
	yearView := calendarView{focusedDay: jan15, mode: calendarModeYears, yearCursor: 2025, firstWeekday: time.Sunday}
	if !canInteractYearList(yearView, validProps, jan15) ||
		canInteractYearList(validView, validProps, jan15) ||
		canInteractYearList(yearView, calendarProps{value: jan15, disabled: true}, jan15) ||
		canInteractYearList(yearView, calendarProps{value: feb1}, jan15) {
		t.Fatal("canInteractYearList guard mismatch")
	}
	staleYearComp := &calendarComp{
		props:        core.NewCustomState(calendarProps{value: feb1}, func(calendarProps, calendarProps) bool { return false }),
		view:         core.NewState(yearView),
		adoptedValue: jan15,
	}
	if staleYearComp.yearKeyDown(nil, core.KeyEvent{Key: core.KeyEscape}) ||
		staleYearComp.yearKeyDown(nil, core.KeyEvent{Key: core.KeyDown}) {
		t.Fatal("yearKeyDown must ignore events while controlled value adoption is pending")
	}
	staleYearComp.selectYear(nil, 2026)
	staleYearComp.adoptedValue = feb1
	staleYearComp.view.Set(validView)
	if staleYearComp.yearKeyDown(nil, core.KeyEvent{Key: core.KeyDown}) {
		t.Fatal("yearKeyDown must ignore events outside year mode")
	}
	staleYearComp.selectYear(nil, 2026)
	if got := staleYearComp.view.Peek().focusedDay; got != jan15 {
		t.Fatalf("stale selectYear mutated focusedDay to %v", got)
	}
}

// Budget oracle for single-month Calendar struct layout and zero-allocation helpers (M2.5b-2a1).
func TestCalendarStructAndAllocBudget(t *testing.T) {
	if size := unsafe.Sizeof(Date{}); size != 4 {
		t.Fatalf("Date size = %d, want 4", size)
	}
	if size := unsafe.Sizeof(DayState{}); size != 6 {
		t.Fatalf("DayState size = %d, want 6", size)
	}
	t.Logf("struct sizes: Date=%d DayState=%d calendarProps=%d calendarComp=%d",
		unsafe.Sizeof(Date{}), unsafe.Sizeof(DayState{}), unsafe.Sizeof(calendarProps{}), unsafe.Sizeof(calendarComp{}))
	dayStateType := reflect.TypeFor[DayState]()
	if dayStateType.NumField() != 6 {
		t.Fatalf("DayState field count = %d, want 6", dayStateType.NumField())
	}
	for _, structure := range []reflect.Type{reflect.TypeFor[calendarProps](), reflect.TypeFor[calendarComp](), reflect.TypeFor[calendarView]()} {
		for field := range structure.Fields() {
			if field.Type.Kind() == reflect.Array && field.Type.Len() >= 42 {
				t.Fatalf("%s.%s contains a grid-sized cache", structure.Name(), field.Name)
			}
			for _, forbidden := range []string{"selectedDay", "visibleMonth", "todayState", "focusedNodeID", "ownsNode", "autoFocusOnMount", "onMountHost", "focusDomain", "focusRequest", "yearScrollReq", "observed"} {
				if structure == reflect.TypeFor[calendarProps]() && strings.EqualFold(forbidden, "autoFocusOnMount") {
					continue
				}
				if strings.EqualFold(field.Name, forbidden) {
					t.Fatalf("%s contains forbidden field %s", structure.Name(), field.Name)
				}
			}
		}
	}
	month := DateOf(2025, time.January, 1)
	minimum := DateOf(2024, time.December, 20)
	maximum := DateOf(2025, time.February, 10)
	today := DateOf(2025, time.March, 4)
	if got := calendarRequestedDay(calendarProps{}, today); got != today {
		t.Fatalf("Today entry = %v, want %v", got, today)
	}
	if got := calendarRequestedDay(calendarProps{}, Date{}); got != calendarFirstDate {
		t.Fatalf("fallback entry = %v, want %v", got, calendarFirstDate)
	}
	if got := calendarDateFromEpoch(0); !got.IsZero() {
		t.Fatalf("invalid epoch conversion = %v", got)
	}
	if got := calendarMonthStart(Date{}); !got.IsZero() {
		t.Fatalf("zero month start = %v", got)
	}
	if got := calendarMonthTarget(calendarFirstDate, -1, Date{}, Date{}); got != calendarFirstDate {
		t.Fatalf("lower calendar month endpoint = %v", got)
	}
	if got := calendarMonthTarget(calendarLastDate, 1, Date{}, Date{}); got != calendarLastDate {
		t.Fatalf("upper calendar month endpoint = %v", got)
	}
	if got, boundary := calendarNavigationTarget(Date{}, calendarNavigateLeft, time.Sunday, false, Date{}, Date{}); !got.IsZero() || boundary != 0 {
		t.Fatalf("zero navigation target = %v boundary=%d", got, boundary)
	}
	if got := calendarClampDay(Date{}, minimum, maximum); !got.IsZero() {
		t.Fatalf("zero clamp = %v", got)
	}
	if allocations := testing.AllocsPerRun(100, func() {
		for week := range 6 {
			for column := range 7 {
				_ = calendarGridDate(month, time.Monday, week, column)
			}
		}
	}); allocations != 0 {
		t.Fatalf("grid math allocations = %v, want 0", allocations)
	}
	day := DateOf(2025, time.January, 31)
	if allocations := testing.AllocsPerRun(100, func() {
		_, _ = calendarNavigationTarget(day, calendarNavigateNextMonth, time.Monday, false, minimum, maximum)
		_ = calendarClampDay(day, minimum, maximum)
	}); allocations != 0 {
		t.Fatalf("navigation allocations = %v, want 0", allocations)
	}
	props := calendarProps{minimum: DateOf(2025, time.December, 31), maximum: DateOf(2025, time.January, 1)}
	if allocations := testing.AllocsPerRun(100, func() {
		bounds := calendarYearBounds(props.minimum, props.maximum, day)
		if bounds.Len() != 0 {
			panic("inverted year bounds are not empty")
		}
	}); allocations != 0 {
		t.Fatalf("empty year bounds allocations = %v, want 0", allocations)
	}
	props.minimum = DateOf(2024, time.June, 1)
	props.maximum = DateOf(2026, time.June, 30)
	if allocations := testing.AllocsPerRun(100, func() {
		bounds := calendarYearBounds(props.minimum, props.maximum, day)
		index := day.Year() - bounds.Min
		if bounds.Min+index != day.Year() {
			panic("year index round trip failed")
		}
	}); allocations != 0 {
		t.Fatalf("year index allocations = %v, want 0", allocations)
	}
	view := calendarView{focusedDay: day, mode: calendarModeGrid, minimum: props.minimum, maximum: props.maximum, firstWeekday: time.Monday}
	if allocations := testing.AllocsPerRun(100, func() {
		if _, changed := calendarAdoptedView(props, props.value, view, today, time.Monday); changed {
			panic("unchanged props triggered view change")
		}
	}); allocations != 0 {
		t.Fatalf("unchanged props comparison allocations = %v, want 0", allocations)
	}
}
