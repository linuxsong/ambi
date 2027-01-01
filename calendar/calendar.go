package calendar

import (
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/calendar/internal/gregorian"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

// DayState describes the externally controlled and derived state of one date cell.
type DayState struct {
	Selected     bool
	Focused      bool
	Today        bool
	Disabled     bool
	Unavailable  bool
	OutsideMonth bool
}

// CalendarElement configures a single-month Gregorian calendar.
type CalendarElement struct {
	common               commonConfig
	value                Date
	minimum              Date
	maximum              Date
	unavailable          func(Date) bool
	locale               *core.Locale
	firstWeekday         *time.Weekday
	dayContent           func(*core.Cx, Date, DayState) core.Element
	onChange             func(*core.Cx, Date)
	onVisibleMonthChange func(*core.Cx, Date)
	label                string
	hasLabel             bool
	readOnly             bool
	disabled             bool
}

// Calendar creates a controlled single-month calendar initialized with value.
// Navigation changes only the visible month; selection is reported by OnChange.
func Calendar(value Date) *CalendarElement {
	return &CalendarElement{value: value}
}

// OnChange reports a newly selected, valid, nonzero date.
func (element *CalendarElement) OnChange(fn func(cx *core.Cx, value Date)) *CalendarElement {
	if element == nil {
		return nil
	}
	element.onChange = fn
	return element
}

// OnVisibleMonthChange reports actual visible-month changes caused by user navigation.
func (element *CalendarElement) OnVisibleMonthChange(fn func(cx *core.Cx, month Date)) *CalendarElement {
	if element == nil {
		return nil
	}
	element.onVisibleMonthChange = fn
	return element
}

// Min sets the earliest selectable date. The zero date leaves the lower bound open.
func (element *CalendarElement) Min(minimum Date) *CalendarElement {
	if element == nil {
		return nil
	}
	element.minimum = minimum
	return element
}

// Max sets the latest selectable date. The zero date leaves the upper bound open.
func (element *CalendarElement) Max(maximum Date) *CalendarElement {
	if element == nil {
		return nil
	}
	element.maximum = maximum
	return element
}

// Unavailable marks in-range dates as browsable but not selectable.
func (element *CalendarElement) Unavailable(fn func(Date) bool) *CalendarElement {
	if element == nil {
		return nil
	}
	element.unavailable = fn
	return element
}

// Locale overrides the application locale for this calendar.
func (element *CalendarElement) Locale(locale core.Locale) *CalendarElement {
	if element == nil {
		return nil
	}
	cloned := locale
	cloned.Languages = append([]string(nil), locale.Languages...)
	if locale.FirstWeekday != nil {
		weekday := *locale.FirstWeekday
		cloned.FirstWeekday = &weekday
	}
	element.locale = &cloned
	return element
}

// FirstWeekday overrides the locale's first day of the week. Invalid values clear the override.
func (element *CalendarElement) FirstWeekday(day time.Weekday) *CalendarElement {
	if element == nil {
		return nil
	}
	if day < time.Sunday || day > time.Saturday {
		element.firstWeekday = nil
		return element
	}
	element.firstWeekday = new(time.Weekday)
	*element.firstWeekday = day
	return element
}

// DayContent replaces only the visual content of a date cell. Nil restores the day number.
func (element *CalendarElement) DayContent(fn func(cx *core.Cx, day Date, state DayState) core.Element) *CalendarElement {
	if element == nil {
		return nil
	}
	element.dayContent = fn
	return element
}

// Label sets the semantic name of the calendar group.
func (element *CalendarElement) Label(label string) *CalendarElement {
	if element == nil {
		return nil
	}
	element.label = label
	element.hasLabel = true
	return element
}

// ReadOnly preserves date browsing while preventing selection.
func (element *CalendarElement) ReadOnly(readOnly bool) *CalendarElement {
	if element == nil {
		return nil
	}
	element.readOnly = readOnly
	return element
}

// Disabled disables all physical interaction with the calendar.
func (element *CalendarElement) Disabled(disabled bool) *CalendarElement {
	if element == nil {
		return nil
	}
	element.disabled = disabled
	return element
}

// Style appends custom styles to the calendar root.
func (element *CalendarElement) Style(styles ...core.Style) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.addStyles(styles)
	return element
}

// Paint attaches dynamic paint bindings to the calendar root.
func (element *CalendarElement) Paint(bindings core.PaintBindings) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setPaint(bindings)
	return element
}

// Ref binds ref to the calendar root node.
func (element *CalendarElement) Ref(ref *core.Ref) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setRef(ref)
	return element
}

// Private marks the calendar and all derived date content as privacy-sensitive.
func (element *CalendarElement) Private() *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setPrivate()
	return element
}

// ID sets the explicit external node ID of the calendar root.
func (element *CalendarElement) ID(id string) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setID(id)
	return element
}

// ScopeID establishes a descendant semantic path namespace on the calendar shell.
func (element *CalendarElement) ScopeID(scope string) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setScopeID(scope)
	return element
}

// Key sets the explicit reconciliation key on the calendar shell.
func (element *CalendarElement) Key(key string) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setKey(key)
	return element
}

// GlobalKey sets the cross-parent migration key on the calendar shell.
func (element *CalendarElement) GlobalKey(key core.GlobalKey) *CalendarElement {
	if element == nil {
		return nil
	}
	element.common.setGlobalKey(key)
	return element
}

type calendarProps struct {
	common               commonConfig
	value                Date
	minimum              Date
	maximum              Date
	unavailable          func(Date) bool
	locale               *core.Locale
	firstWeekday         *time.Weekday
	dayContent           func(*core.Cx, Date, DayState) core.Element
	onChange             func(*core.Cx, Date)
	onVisibleMonthChange func(*core.Cx, Date)
	onAccept             func(*core.Cx, Date) bool
	label                string
	hasLabel             bool
	readOnly             bool
	disabled             bool
}

// Element freezes the Calendar builder into an immutable core.Element.
func (element *CalendarElement) Element() core.Element {
	if element == nil {
		return nil
	}
	props := calendarProps{
		common:               element.common.freeze(),
		value:                element.value,
		minimum:              element.minimum,
		maximum:              element.maximum,
		unavailable:          element.unavailable,
		locale:               element.locale,
		firstWeekday:         element.firstWeekday,
		dayContent:           element.dayContent,
		onChange:             element.onChange,
		onVisibleMonthChange: element.onVisibleMonthChange,
		label:                element.label,
		hasLabel:             element.hasLabel,
		readOnly:             element.readOnly,
		disabled:             element.disabled,
	}
	mounted := core.MountWith(props, func(initContext *core.InitContext, source core.ReadSource[calendarProps]) *calendarComp {
		component := &calendarComp{
			props:         source,
			focusedDay:    core.NewState(calendarRequestedDay(props, DateFromTime(sampleClockNow(nil)))),
			mode:          core.NewState(calendarModeGrid),
			yearCursor:    core.NewState(0),
			activeDayRef:  core.NewRef(),
			gridRef:       core.NewRef(),
			previousRef:   core.NewRef(),
			monthRef:      core.NewRef(),
			nextRef:       core.NewRef(),
			yearListRef:   core.NewRef(),
			activeYearRef: core.NewRef(),
			yearScroll:    core.NewScrollController(),
			staticToday:   DateFromTime(sampleClockNow(nil)),
		}
		core.Effect(initContext, component.synchronize)
		return component
	})
	return applyShellIdentity(mounted, props.common.ident)
}

type calendarMode uint8

const (
	calendarModeGrid calendarMode = iota
	calendarModeYears
)

type calendarFocusRequest uint8

const (
	calendarFocusNone calendarFocusRequest = iota
	calendarFocusGrid
	calendarFocusYears
	calendarFocusMonth
)

type calendarObservation struct {
	value   Date
	minimum Date
	maximum Date
}

type calendarComp struct {
	props         core.ReadSource[calendarProps]
	focusedDay    *core.State[Date]
	mode          *core.State[calendarMode]
	yearCursor    *core.State[int]
	boundaryKey   core.Keystroke
	activeDayRef  *core.Ref
	gridRef       *core.Ref
	previousRef   *core.Ref
	monthRef      *core.Ref
	nextRef       *core.Ref
	yearListRef   *core.Ref
	activeYearRef *core.Ref
	yearScroll    *core.ScrollController
	focusRequest  calendarFocusRequest
	initialized   bool
	observed      calendarObservation
	staticToday   Date
}

type calendarNavigation uint8

const (
	calendarNavigateLeft calendarNavigation = iota
	calendarNavigateRight
	calendarNavigateUp
	calendarNavigateDown
	calendarNavigatePreviousMonth
	calendarNavigateNextMonth
	calendarNavigatePreviousYear
	calendarNavigateNextYear
	calendarNavigateHome
	calendarNavigateEnd
)

var (
	calendarFirstDate = DateOf(1, time.January, 1)
	calendarLastDate  = DateOf(9999, time.December, 31)
)

func calendarRequestedDay(props calendarProps, today Date) Date {
	if !props.value.IsZero() {
		return props.value
	}
	if !today.IsZero() {
		return today
	}
	return calendarFirstDate
}

func calendarDateFromEpoch(dayIndex int) Date {
	year, month, day, ok := gregorian.DateFromEpochDays(dayIndex)
	if !ok {
		return Date{}
	}
	return Date{year: year, month: month, day: day}
}

func calendarMonthStart(day Date) Date {
	if day.IsZero() {
		return Date{}
	}
	return DateOf(day.Year(), day.Month(), 1)
}

func calendarInvertedBounds(minimum, maximum Date) bool {
	return !minimum.IsZero() && !maximum.IsZero() && minimum.Compare(maximum) > 0
}

func calendarFitsDay(day Date, minimum, maximum Date) bool {
	return !day.IsZero() && !calendarInvertedBounds(minimum, maximum) &&
		gregorian.FitsDay(day.epochDays(), minimum.epochDays(), maximum.epochDays())
}

func calendarClampDay(day Date, minimum, maximum Date) Date {
	if day.IsZero() || calendarInvertedBounds(minimum, maximum) {
		return day
	}
	return calendarDateFromEpoch(gregorian.ClampDay(day.epochDays(), minimum.epochDays(), maximum.epochDays()))
}

func calendarNavigationDirection(navigation calendarNavigation, rightToLeft bool) int {
	switch navigation {
	case calendarNavigateLeft:
		if rightToLeft {
			return 1
		}
		return -1
	case calendarNavigateRight:
		if rightToLeft {
			return -1
		}
		return 1
	case calendarNavigateUp, calendarNavigatePreviousMonth, calendarNavigatePreviousYear, calendarNavigateHome:
		return -1
	default:
		return 1
	}
}

func calendarMonthTarget(day Date, months int, minimum, maximum Date) Date {
	target := day.AddMonths(months)
	if target.IsZero() {
		if months < 0 {
			target = calendarFirstDate
		} else {
			target = calendarLastDate
		}
	}
	return calendarClampDay(target, minimum, maximum)
}

func calendarNavigationTarget(
	day Date,
	navigation calendarNavigation,
	firstWeekday time.Weekday,
	rightToLeft bool,
	minimum Date,
	maximum Date,
) (Date, int) {
	if day.IsZero() || calendarInvertedBounds(minimum, maximum) {
		return day, 0
	}
	direction := calendarNavigationDirection(navigation, rightToLeft)
	var target Date
	switch navigation {
	case calendarNavigateLeft, calendarNavigateRight:
		target = day.AddDays(direction)
	case calendarNavigateUp:
		target = day.AddDays(-7)
	case calendarNavigateDown:
		target = day.AddDays(7)
	case calendarNavigatePreviousMonth:
		target = day.AddMonths(-1)
	case calendarNavigateNextMonth:
		target = day.AddMonths(1)
	case calendarNavigatePreviousYear:
		target = day.AddMonths(-12)
	case calendarNavigateNextYear:
		target = day.AddMonths(12)
	case calendarNavigateHome:
		offset := (int(day.Weekday()) - int(firstWeekday) + 7) % 7
		target = day.AddDays(-offset)
	case calendarNavigateEnd:
		offset := (int(firstWeekday) + 6 - int(day.Weekday()) + 7) % 7
		target = day.AddDays(offset)
	}
	boundary := 0
	if target.IsZero() {
		boundary = direction
		if direction < 0 {
			target = calendarFirstDate
		} else {
			target = calendarLastDate
		}
	} else if !minimum.IsZero() && target.Compare(minimum) < 0 {
		boundary = -1
	} else if !maximum.IsZero() && target.Compare(maximum) > 0 {
		boundary = 1
	}
	return calendarClampDay(target, minimum, maximum), boundary
}

func calendarGridDate(month Date, firstWeekday time.Weekday, week, column int) Date {
	offset := (int(month.Weekday()) - int(firstWeekday) + 7) % 7
	return month.AddDays(week*7 + column - offset)
}

func calendarYearBounds(props calendarProps, focusedDay Date) gregorian.YearBounds {
	if calendarInvertedBounds(props.minimum, props.maximum) {
		return gregorian.YearBounds{Min: 1, Max: 0}
	}
	return gregorian.ResolveYearBounds(props.minimum.Year(), props.maximum.Year(), focusedDay.Year())
}

func calendarObservationMatches(props calendarProps, observed calendarObservation) bool {
	return props.value == observed.value && props.minimum == observed.minimum && props.maximum == observed.maximum
}

func (component *calendarComp) today(cx *core.Cx) Date {
	environment := core.ReadEnvironment(cx, clockEnvKey)
	if !environment.today.IsZero() {
		return environment.today
	}
	return component.staticToday
}

func (component *calendarComp) entryDay(props calendarProps, requested Date) Date {
	if calendarInvertedBounds(props.minimum, props.maximum) {
		return requested
	}
	var unavailable func(int) bool
	if props.unavailable != nil {
		unavailable = func(dayIndex int) bool {
			day := calendarDateFromEpoch(dayIndex)
			return !day.IsZero() && props.unavailable(day)
		}
	}
	return calendarDateFromEpoch(gregorian.EntryDay(
		requested.epochDays(), props.minimum.epochDays(), props.maximum.epochDays(), unavailable,
	))
}

func (component *calendarComp) coordinateExternal(
	cx *core.Cx,
	props calendarProps,
	focusedDay Date,
	mode calendarMode,
	yearCursor int,
	today Date,
) (Date, calendarMode, int) {
	valueChanged := props.value != component.observed.value
	isInverted := calendarInvertedBounds(props.minimum, props.maximum)
	focusedNode := cx.FocusedNode()
	gridFocused := focusedNode == component.activeDayRef.NodeID() || focusedNode == component.gridRef.NodeID()
	yearsFocused := focusedNode == component.yearListRef.NodeID()
	insideFocused := gridFocused || yearsFocused || focusedNode == component.previousRef.NodeID() ||
		focusedNode == component.monthRef.NodeID() || focusedNode == component.nextRef.NodeID()
	component.observed = calendarObservation{value: props.value, minimum: props.minimum, maximum: props.maximum}
	if valueChanged {
		target := calendarClampDay(calendarRequestedDay(props, today), props.minimum, props.maximum)
		if target != focusedDay {
			component.focusedDay.Set(target)
			focusedDay = target
		}
		if mode != calendarModeGrid {
			component.mode.Set(calendarModeGrid)
			component.yearCursor.Set(0)
			mode = calendarModeGrid
			yearCursor = 0
		}
		if gridFocused || yearsFocused {
			component.focusRequest = calendarFocusGrid
		}
		return focusedDay, mode, yearCursor
	}
	target := calendarClampDay(focusedDay, props.minimum, props.maximum)
	if target != focusedDay {
		component.focusedDay.Set(target)
		focusedDay = target
	}
	if isInverted {
		if mode != calendarModeGrid {
			component.mode.Set(calendarModeGrid)
			component.yearCursor.Set(0)
			mode = calendarModeGrid
			yearCursor = 0
		}
		if insideFocused {
			component.focusRequest = calendarFocusGrid
		}
		return focusedDay, mode, yearCursor
	}
	bounds := calendarYearBounds(props, focusedDay)
	if mode == calendarModeYears {
		clampedCursor := min(max(yearCursor, bounds.Min), bounds.Max)
		if clampedCursor != yearCursor {
			component.yearCursor.Set(clampedCursor)
			yearCursor = clampedCursor
		}
		if yearsFocused {
			component.focusRequest = calendarFocusYears
		}
	}
	return focusedDay, mode, yearCursor
}

func (component *calendarComp) synchronize(cx *core.Cx) func() {
	props := component.props.Get(cx)
	focusedDay := component.focusedDay.Get(cx)
	mode := component.mode.Get(cx)
	yearCursor := component.yearCursor.Get(cx)
	today := component.today(cx)
	if !component.initialized {
		component.initialized = true
		component.observed = calendarObservation{value: props.value, minimum: props.minimum, maximum: props.maximum}
		entry := component.entryDay(props, calendarRequestedDay(props, today))
		if entry != focusedDay {
			component.focusedDay.Set(entry)
			focusedDay = entry
		}
	} else if !calendarObservationMatches(props, component.observed) {
		focusedDay, mode, yearCursor = component.coordinateExternal(cx, props, focusedDay, mode, yearCursor, today)
	}
	if mode == calendarModeYears && !calendarInvertedBounds(props.minimum, props.maximum) {
		bounds := calendarYearBounds(props, focusedDay)
		component.yearScroll.ScrollToIndex(cx, yearCursor-bounds.Min, core.ScrollOptions{})
	}
	switch component.focusRequest {
	case calendarFocusNone:
	case calendarFocusGrid:
		if calendarInvertedBounds(props.minimum, props.maximum) {
			component.gridRef.Focus(cx)
		} else {
			component.activeDayRef.Focus(cx)
		}
	case calendarFocusYears:
		component.yearListRef.Focus(cx)
	case calendarFocusMonth:
		component.monthRef.Focus(cx)
	}
	component.focusRequest = calendarFocusNone
	return nil
}

func (component *calendarComp) reportVisibleMonth(cx *core.Cx, previous, next Date) {
	previousMonth := calendarMonthStart(previous)
	nextMonth := calendarMonthStart(next)
	if previousMonth == nextMonth {
		return
	}
	if callback := component.props.Peek().onVisibleMonthChange; callback != nil {
		callback(cx, nextMonth)
	}
}

func (component *calendarComp) focusDate(cx *core.Cx, day Date, userNavigation bool) {
	previous := component.focusedDay.Peek()
	if previous == day {
		component.boundaryKey = core.Keystroke{}
		return
	}
	component.boundaryKey = core.Keystroke{}
	component.focusedDay.Set(day)
	if userNavigation {
		component.reportVisibleMonth(cx, previous, day)
	}
}

func (component *calendarComp) navigate(cx *core.Cx, navigation calendarNavigation, firstWeekday time.Weekday, rightToLeft bool, moveFocus bool) {
	props := component.props.Peek()
	previous := component.focusedDay.Peek()
	target, boundary := calendarNavigationTarget(previous, navigation, firstWeekday, rightToLeft, props.minimum, props.maximum)
	if target != previous {
		component.boundaryKey = core.Keystroke{}
		component.focusedDay.Set(target)
		component.reportVisibleMonth(cx, previous, target)
		if moveFocus {
			component.focusRequest = calendarFocusGrid
		}
		return
	}
	if moveFocus && boundary != 0 {
		component.announceBoundary(cx, boundary)
	}
}

func (component *calendarComp) announceBoundary(cx *core.Cx, boundary int) {
	strings := readStrings(cx)
	text := strings.calendarEarliestSelectable
	if boundary > 0 {
		text = strings.calendarLatestSelectable
	}
	cx.Announce(text, core.LivePolite)
}

func (component *calendarComp) gridKeyDown(cx *core.Cx, event core.KeyEvent) bool {
	if event.Modifiers != core.ModifierNone &&
		!(event.Modifiers == core.ModifierShift && (event.Key == core.KeyPageUp || event.Key == core.KeyPageDown)) {
		return false
	}
	if event.Key == core.KeyEnter || event.Key == core.KeySpace {
		if !event.Repeat {
			component.trySelect(cx, component.focusedDay.Peek())
		}
		return true
	}
	var navigation calendarNavigation
	switch event.Key {
	case core.KeyLeft:
		navigation = calendarNavigateLeft
	case core.KeyRight:
		navigation = calendarNavigateRight
	case core.KeyUp:
		navigation = calendarNavigateUp
	case core.KeyDown:
		navigation = calendarNavigateDown
	case core.KeyPageUp:
		if event.Modifiers == core.ModifierShift {
			navigation = calendarNavigatePreviousYear
		} else {
			navigation = calendarNavigatePreviousMonth
		}
	case core.KeyPageDown:
		if event.Modifiers == core.ModifierShift {
			navigation = calendarNavigateNextYear
		} else {
			navigation = calendarNavigateNextMonth
		}
	case core.KeyHome:
		navigation = calendarNavigateHome
	case core.KeyEnd:
		navigation = calendarNavigateEnd
	default:
		return false
	}
	props := component.props.Peek()
	previous := component.focusedDay.Peek()
	target, boundary := calendarNavigationTarget(previous, navigation, component.effectiveFirstWeekday(cx, props), cx.LayoutDirection() == core.LayoutDirectionRightToLeft, props.minimum, props.maximum)
	if target == previous && boundary != 0 && !calendarInvertedBounds(props.minimum, props.maximum) {
		keystroke := event.Keystroke()
		if !event.Repeat || component.boundaryKey != keystroke {
			component.navigate(cx, navigation, component.effectiveFirstWeekday(cx, props), cx.LayoutDirection() == core.LayoutDirectionRightToLeft, true)
			component.boundaryKey = keystroke
		}
		return true
	}
	component.navigate(cx, navigation, component.effectiveFirstWeekday(cx, props), cx.LayoutDirection() == core.LayoutDirectionRightToLeft, true)
	return true
}

func (component *calendarComp) trySelect(cx *core.Cx, day Date) bool {
	props := component.props.Peek()
	if props.readOnly || props.disabled || !calendarFitsDay(day, props.minimum, props.maximum) {
		return false
	}
	if props.unavailable != nil && props.unavailable(day) {
		return false
	}
	if props.onAccept != nil && !props.onAccept(cx, day) {
		return false
	}
	if day != props.value && props.onChange != nil {
		props.onChange(cx, day)
	}
	return true
}

func (component *calendarComp) effectiveLocale(cx *core.Cx, props calendarProps) core.Locale {
	if props.locale != nil {
		return *props.locale
	}
	return cx.Locale()
}

func (component *calendarComp) effectiveFirstWeekday(cx *core.Cx, props calendarProps) time.Weekday {
	if props.firstWeekday != nil {
		return *props.firstWeekday
	}
	return component.effectiveLocale(cx, props).ResolvedFirstWeekday()
}

func (component *calendarComp) Build(cx *core.Cx) core.Element {
	props := component.props.Get(cx)
	focusedDay := component.focusedDay.Get(cx)
	mode := component.mode.Get(cx)
	yearCursor := component.yearCursor.Get(cx)
	if calendarInvertedBounds(props.minimum, props.maximum) {
		mode = calendarModeGrid
	}
	locale := component.effectiveLocale(cx, props)
	dates := cldr.DateLocale(locale.RegionalFormat)
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
	dayExtent := max(metrics.minHeight, 22)
	monthTitle := dateformat.FormatDate(focusedDay.Year(), focusedDay.Month(), 1, focusedDay.Weekday(), dates, cldr.MonthYear)
	firstWeekday := component.effectiveFirstWeekday(cx, props)
	rightToLeft := cx.LayoutDirection() == core.LayoutDirectionRightToLeft
	inverted := calendarInvertedBounds(props.minimum, props.maximum)

	previousTarget, _ := calendarNavigationTarget(focusedDay, calendarNavigatePreviousMonth, firstWeekday, rightToLeft, props.minimum, props.maximum)
	nextTarget, _ := calendarNavigationTarget(focusedDay, calendarNavigateNextMonth, firstWeekday, rightToLeft, props.minimum, props.maximum)
	previousDisabled := inverted || calendarMonthStart(previousTarget) == calendarMonthStart(focusedDay)
	nextDisabled := inverted || calendarMonthStart(nextTarget) == calendarMonthStart(focusedDay)
	var header core.Element = core.Row(
		component.buildNavigationButton(props, dates.PreviousMonth(), "‹", "previous", component.previousRef, previousDisabled, calendarNavigatePreviousMonth, firstWeekday, rightToLeft, metrics, dayExtent),
		component.buildMonthButton(props, monthTitle, inverted, focusedDay, metrics, dayExtent),
		component.buildNavigationButton(props, dates.NextMonth(), "›", "next", component.nextRef, nextDisabled, calendarNavigateNextMonth, firstWeekday, rightToLeft, metrics, dayExtent),
	).Style(core.NewStyle().AlignItems(core.Center).Gap(4).Build())
	if props.common.ident.id != "" {
		header = core.WithScopeID(props.common.ident.id, header)
	}

	var body core.Element
	if mode == calendarModeYears {
		body = component.buildYearList(cx, props, focusedDay, yearCursor, dayExtent)
	} else {
		body = component.buildGrid(cx, props, focusedDay, component.today(cx), dates, firstWeekday, metrics, dayExtent)
	}
	root := core.Div(header, body).Disabled(props.disabled)
	rootStyle := core.NewStyle().Column().AlignItems(core.Stretch).Gap(6).Padding(8).
		MinWidth(7*(dayExtent+4)+16).AlignSelf(core.Start).
		Border(1, core.ColorBorder).Radius(metrics.radius).Background(core.ColorSurface).
		TextColor(core.ColorText).FontSize(metrics.fontSize).
		DisabledFunc(func(style *core.StyleBuilder) { style.Opacity(0.5) }).Build()
	applyRootVisual(root, rootStyle, props.common)
	rootLabel := readStrings(cx).calendar
	if props.hasLabel {
		rootLabel = props.label
	}
	semantics := core.NewSemantics().Role(core.RoleGroup).Label(rootLabel).
		ReadOnly(props.readOnly).Disabled(props.disabled)
	return core.WithSemantics(semantics.Build(), root)
}

func (component *calendarComp) buildNavigationButton(
	props calendarProps,
	label string,
	text string,
	identifier string,
	ref *core.Ref,
	disabled bool,
	navigation calendarNavigation,
	firstWeekday time.Weekday,
	rightToLeft bool,
	metrics controlMetrics,
	extent float32,
) core.Element {
	button := core.Div(core.Text(text)).Ref(ref).Focusable(!props.disabled).BlockActivation(disabled)
	if !disabled {
		button.OnClick(func(clickContext *core.Cx) {
			component.navigate(clickContext, navigation, firstWeekday, rightToLeft, false)
		})
	}
	style := core.NewStyle().Row().AlignItems(core.Center).JustifyContent(core.Center).
		Width(extent).Height(extent).Radius(metrics.radius).FontSize(metrics.fontSize).
		TextColor(core.ColorText).Cursor(core.CursorPointer).
		FocusFunc(func(focusStyle *core.StyleBuilder) { focusStyle.Background(core.ColorSelection) })
	if disabled {
		style.Opacity(0.45).Cursor(core.CursorDefault)
	} else {
		style.HoverFunc(func(hoverStyle *core.StyleBuilder) { hoverStyle.Background(core.ColorSurfaceHover) })
	}
	button.Style(style.Build())
	if props.common.ident.id != "" {
		button.ID(identifier)
	}
	semantics := core.NewSemantics().Role(core.RoleButton).Label(label).Disabled(disabled)
	return core.WithSemantics(semantics.Build(), button)
}

func (component *calendarComp) buildMonthButton(props calendarProps, title string, disabled bool, focusedDay Date, metrics controlMetrics, extent float32) core.Element {
	button := core.Div(core.Text(title)).Ref(component.monthRef).Focusable(!props.disabled).BlockActivation(disabled).
		Style(core.NewStyle().Row().Grow(1).AlignItems(core.Center).JustifyContent(core.Center).
			Height(extent).Radius(metrics.radius).FontSize(metrics.fontSize).Bold().
			FocusFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSelection) }).Build())
	if !disabled {
		button.OnClick(func(cx *core.Cx) {
			if component.mode.Peek() == calendarModeYears {
				component.mode.Set(calendarModeGrid)
				component.yearCursor.Set(0)
				return
			}
			component.yearCursor.Set(focusedDay.Year())
			component.mode.Set(calendarModeYears)
			bounds := calendarYearBounds(props, focusedDay)
			component.yearScroll.ScrollToIndex(cx, focusedDay.Year()-bounds.Min, core.ScrollOptions{})
			component.focusRequest = calendarFocusYears
		})
	}
	if props.common.ident.id != "" {
		button.ID("month")
	}
	semantics := core.NewSemantics().Role(core.RoleButton).Label(title).Disabled(disabled).Live(core.LivePolite)
	return core.WithSemantics(semantics.Build(), button)
}

func (component *calendarComp) gridDescription(props calendarProps, dates cldr.DateData, stringSet *stringSetData) string {
	if calendarInvertedBounds(props.minimum, props.maximum) {
		return stringSet.calendarNoSelectableDates
	}
	format := func(day Date) string {
		return dateformat.FormatDate(day.Year(), day.Month(), day.Day(), day.Weekday(), dates, cldr.FullDate)
	}
	switch {
	case !props.minimum.IsZero() && !props.maximum.IsZero():
		description := strings.ReplaceAll(stringSet.calendarSelectableRange, "{min}", format(props.minimum))
		return strings.ReplaceAll(description, "{max}", format(props.maximum))
	case !props.minimum.IsZero():
		return strings.ReplaceAll(stringSet.calendarSelectableFrom, "{min}", format(props.minimum))
	case !props.maximum.IsZero():
		return strings.ReplaceAll(stringSet.calendarSelectableUntil, "{max}", format(props.maximum))
	default:
		return ""
	}
}

func (component *calendarComp) buildGrid(
	cx *core.Cx,
	props calendarProps,
	focusedDay Date,
	today Date,
	dates cldr.DateData,
	firstWeekday time.Weekday,
	metrics controlMetrics,
	extent float32,
) core.Element {
	strings := readStrings(cx)
	month := calendarMonthStart(focusedDay)
	rows := make([]core.Element, 0, 7)
	headers := make([]core.Element, 7)
	for column := range 7 {
		weekday := time.Weekday((int(firstWeekday) + column) % 7)
		header := core.Div(core.Text(dates.WeekdayName(weekday, cldr.Narrow, false))).
			Style(core.NewStyle().Row().Width(extent + 4).Height(extent).AlignItems(core.Center).
				JustifyContent(core.Center).TextColor(core.ColorTextMuted).FontSize(metrics.fontSize).Build())
		semantics := core.NewSemantics().Role(core.RoleColumnHeader).
			Label(dates.WeekdayName(weekday, cldr.Wide, false)).RowIndex(0).ColumnIndex(column).
			PresentationalDescendants(true)
		headers[column] = core.WithSemantics(semantics.Build(), header)
	}
	rows = append(rows, core.WithSemantics(
		core.NewSemantics().Role(core.RoleRow).RowIndex(0).Build(),
		core.Row(headers...),
	))
	inverted := calendarInvertedBounds(props.minimum, props.maximum)
	for week := range 6 {
		cells := make([]core.Element, 7)
		for column := range 7 {
			day := calendarGridDate(month, firstWeekday, week, column)
			cell := component.buildDayCell(cx, props, day, focusedDay, today, dates, week, column, inverted, metrics, extent)
			if props.common.ident.id != "" {
				cell = core.WithScopeID("grid", cell)
			}
			cells[column] = cell
		}
		rows = append(rows, core.WithSemantics(
			core.NewSemantics().Role(core.RoleRow).RowIndex(week+1).Build(),
			core.Row(cells...),
		))
	}
	grid := core.Div(rows...).Ref(component.gridRef).Focusable(inverted && !props.disabled).
		Style(core.NewStyle().Column().AlignItems(core.Stretch).Build())
	if props.common.ident.id != "" {
		grid.ID("grid")
	}
	monthTitle := dateformat.FormatDate(month.Year(), month.Month(), 1, month.Weekday(), dates, cldr.MonthYear)
	semantics := core.NewSemantics().Role(core.RoleGrid).Label(monthTitle).
		Description(component.gridDescription(props, dates, strings)).RowCount(7).ColumnCount(7)
	gridElement := core.WithSemantics(semantics.Build(), grid)
	roving := core.RovingGroup(core.RovingOptions{
		Orientation: core.RovingBoth,
		Boundary:    core.RovingStop,
		HomeEnd:     core.RovingHomeEndDisabled,
		ActiveRef:   component.activeDayRef,
	}, core.OnKeyDown(component.gridKeyDown, gridElement))
	if props.common.ident.id != "" {
		return core.WithScopeID(props.common.ident.id, roving)
	}
	return roving
}

func (component *calendarComp) buildDayCell(
	cx *core.Cx,
	props calendarProps,
	day Date,
	focusedDay Date,
	today Date,
	dates cldr.DateData,
	week int,
	column int,
	inverted bool,
	metrics controlMetrics,
	extent float32,
) core.Element {
	index := week*7 + column
	semantics := core.NewSemantics().Role(core.RoleGridCell).RowIndex(week + 1).ColumnIndex(column).
		PresentationalDescendants(true)
	if day.IsZero() {
		blank := core.Div().Key("blank-" + strconv.Itoa(index)).Style(core.NewStyle().Width(extent + 4).Height(extent).Build())
		if props.common.ident.private && props.common.ident.id != "" {
			blank.ID("cell-" + strconv.Itoa(index))
		}
		return core.WithSemantics(semantics.Build(), blank)
	}
	fits := calendarFitsDay(day, props.minimum, props.maximum)
	disabled := inverted || !fits
	unavailable := false
	if fits {
		unavailable = props.unavailable != nil && props.unavailable(day)
	}
	state := DayState{
		Selected:     day == props.value,
		Focused:      day == focusedDay,
		Today:        day == today,
		Disabled:     disabled,
		Unavailable:  unavailable,
		OutsideMonth: day.Month() != focusedDay.Month() || day.Year() != focusedDay.Year(),
	}
	var content core.Element
	if props.dayContent != nil {
		content = props.dayContent(cx, day, state)
	} else {
		content = core.Text(strconv.Itoa(day.Day()))
	}
	content = core.Div(content).ExcludeFocus(true).Style(core.NewStyle().Row().AlignItems(core.Center).JustifyContent(core.Center).Build())
	cell := core.Div(content).Key(day.String()).Focusable(fits && !props.disabled).BlockActivation(!fits || unavailable || props.readOnly).
		Style(component.dayCellStyle(state, metrics, extent))
	if fits {
		cell.OnFocus(func(focusContext *core.Cx) {
			component.focusDate(focusContext, day, true)
		}).OnBlur(func(*core.Cx) {
			component.boundaryKey = core.Keystroke{}
		})
	}
	if day == focusedDay && fits {
		cell.Ref(component.activeDayRef)
	}
	if props.common.ident.id != "" {
		if props.common.ident.private {
			cell.ID("cell-" + strconv.Itoa(index))
		} else {
			cell.ID(day.String())
		}
	}
	label := dateformat.FormatDate(day.Year(), day.Month(), day.Day(), day.Weekday(), dates, cldr.FullDate)
	descriptions := make([]string, 0, 2)
	if state.Today {
		descriptions = append(descriptions, dates.Today())
	}
	if !fits {
		descriptions = append(descriptions, readStrings(cx).calendarOutOfRange)
	} else if unavailable {
		descriptions = append(descriptions, readStrings(cx).calendarUnavailable)
	}
	semantics.Label(label).Value(day.String()).ValueText(label).Selected(state.Selected).
		Disabled(disabled || unavailable).Description(strings.Join(descriptions, ", "))
	canSelect := fits && !unavailable && !props.readOnly && !props.disabled && (props.onChange != nil || props.onAccept != nil)
	if canSelect {
		cell.OnClick(func(clickContext *core.Cx) {
			component.trySelect(clickContext, day)
		})
		semantics.OnActivate(func(actionContext *core.Cx) {
			component.trySelect(actionContext, day)
		}).OnSelect(func(actionContext *core.Cx, selected bool) {
			if selected {
				component.trySelect(actionContext, day)
			}
		}).OnSetValue(func(actionContext *core.Cx, value string) bool {
			parsed, err := ParseDate(value)
			return err == nil && parsed == day && component.trySelect(actionContext, parsed)
		})
	}
	return core.WithSemantics(semantics.Build(), cell)
}

func (component *calendarComp) dayCellStyle(state DayState, metrics controlMetrics, extent float32) core.Style {
	style := core.NewStyle().Row().Width(extent + 4).Height(extent).AlignItems(core.Center).JustifyContent(core.Center).
		Radius(metrics.radius).FontSize(metrics.fontSize).TextColor(core.ColorText).
		FocusRing(core.FocusRingWithin).FocusFunc(func(focusStyle *core.StyleBuilder) { focusStyle.Background(core.ColorSelection) })
	if state.OutsideMonth || state.Disabled || state.Unavailable {
		style.TextColor(core.ColorTextMuted)
	}
	if state.Disabled || state.Unavailable {
		style.Opacity(0.5).Cursor(core.CursorDefault)
	}
	if state.Today {
		style.Border(1, core.ColorAccent)
	}
	if state.Selected {
		style.Background(core.ColorSelection).Bold()
	}
	return style.Build()
}

func (component *calendarComp) buildYearList(cx *core.Cx, props calendarProps, focusedDay Date, yearCursor int, extent float32) core.Element {
	bounds := calendarYearBounds(props, focusedDay)
	controller := component.yearScroll
	list := core.VirtualScroll(core.VirtualScrollSpec{
		Controller:  controller,
		PinFocused:  true,
		ItemCount:   bounds.Len(),
		ItemExtent:  extent,
		Overscan:    2,
		DataVersion: uint64(yearCursor+1) ^ uint64(bounds.Min)<<16 ^ uint64(bounds.Max)<<32,
		ItemKey: func(index int) string {
			return strconv.Itoa(bounds.Min + index)
		},
		BuildItem: func(_ *core.VirtualScrollContext, index int) core.Element {
			year := bounds.Min + index
			selected := year == yearCursor
			row := core.Div(core.Text(strconv.Itoa(year))).
				Style(core.NewStyle().Row().Height(extent).PaddingX(8).AlignItems(core.Center).
					TextColor(core.ColorText).Cursor(core.CursorPointer).
					Build())
			if selected {
				row.Ref(component.activeYearRef).Style(core.NewStyle().Background(core.ColorSelection).Build())
			}
			semantics := core.NewSemantics().Role(core.RoleOption).Label(strconv.Itoa(year)).Index(index).Selected(selected)
			if !props.disabled {
				row.OnClick(func(cx *core.Cx) {
					component.selectYear(cx, year)
				})
			}
			return core.WithSemantics(semantics.Build(), row)
		},
	}).Focusable(!props.disabled).Disabled(props.disabled).Ref(component.yearListRef).
		Style(core.NewStyle().Width(7 * (extent + 4)).Height(6 * extent).FocusRing(core.FocusRingActiveDescendant).Build())
	if props.common.ident.id != "" {
		list.ID("years")
	}
	if props.common.ident.private {
		list.Private()
	}
	semantics := core.NewSemantics().Role(core.RoleListBox).Label(readStrings(cx).calendarYears).
		Count(bounds.Len()).ActiveDescendant(component.activeYearRef)
	result := core.WithSemantics(semantics.Build(), core.OnKeyDown(component.yearKeyDown, list))
	if props.common.ident.id != "" {
		return core.WithScopeID(props.common.ident.id, result)
	}
	return result
}

func (component *calendarComp) yearKeyDown(cx *core.Cx, event core.KeyEvent) bool {
	if event.Modifiers != core.ModifierNone {
		return false
	}
	if event.Key == core.KeyEscape {
		if !event.Repeat {
			component.mode.Set(calendarModeGrid)
			component.yearCursor.Set(0)
			component.focusRequest = calendarFocusMonth
		}
		return true
	}
	props := component.props.Peek()
	focusedDay := component.focusedDay.Peek()
	bounds := calendarYearBounds(props, focusedDay)
	if bounds.Len() == 0 {
		return true
	}
	cursor := component.yearCursor.Peek()
	var target int
	switch event.Key {
	case core.KeyUp:
		target = cursor - 1
	case core.KeyDown:
		target = cursor + 1
	case core.KeyPageUp:
		target = cursor - 6
	case core.KeyPageDown:
		target = cursor + 6
	case core.KeyHome:
		target = bounds.Min
	case core.KeyEnd:
		target = bounds.Max
	case core.KeyEnter, core.KeySpace:
		if !event.Repeat {
			component.selectYear(cx, cursor)
		}
		return true
	default:
		return false
	}
	target = min(max(target, bounds.Min), bounds.Max)
	if target != cursor {
		component.yearCursor.Set(target)
		component.yearScroll.ScrollToIndex(cx, target-bounds.Min, core.ScrollOptions{})
	}
	return true
}

func (component *calendarComp) selectYear(cx *core.Cx, year int) {
	props := component.props.Peek()
	if props.disabled || calendarInvertedBounds(props.minimum, props.maximum) {
		return
	}
	bounds := calendarYearBounds(props, component.focusedDay.Peek())
	if year < bounds.Min || year > bounds.Max {
		return
	}
	previous := component.focusedDay.Peek()
	target := calendarMonthTarget(previous, (year-previous.Year())*12, props.minimum, props.maximum)
	component.focusedDay.Set(target)
	component.mode.Set(calendarModeGrid)
	component.yearCursor.Set(0)
	component.reportVisibleMonth(cx, previous, target)
	component.focusRequest = calendarFocusGrid
}
