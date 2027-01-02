package calendar

import (
	"crypto/rand"
	"encoding/binary"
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
	autoFocusOnMount     bool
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
	return mountCalendar(props)
}

func mountCalendar(props calendarProps) core.Element {
	return applyShellIdentity(core.Func(func(cx *core.Cx) core.Element {
		environment := core.ReadEnvironment(cx, clockEnvKey)
		firstWeekday := resolveFirstWeekday(cx, props)
		return core.MountWith(props, func(initContext *core.InitContext, source core.ReadSource[calendarProps]) *calendarComp {
			initialToday := environment.today
			if initialToday.IsZero() {
				initialToday = DateFromTime(sampleClockNow(environment.now))
			}
			requestedDay := calendarRequestedDay(props, initialToday)
			component := &calendarComp{
				props: source,
				view: core.NewState(calendarView{
					focusedDay:   calendarEntryDay(props, requestedDay),
					mode:         calendarModeGrid,
					minimum:      props.minimum,
					maximum:      props.maximum,
					firstWeekday: firstWeekday,
				}),
				adoptedValue:  props.value,
				hostRef:       core.NewRef(),
				monthRef:      core.NewRef(),
				activeYearRef: core.NewRef(),
				yearScroll:    core.NewScrollController(),
				staticToday:   initialToday,
			}
			core.Effect(initContext, component.synchronize)
			return component
		})
	}), props.common.ident)
}

type calendarMode uint8

const (
	calendarModeGrid calendarMode = iota
	calendarModeYears
)

type calendarView struct {
	focusedDay   Date
	mode         calendarMode
	yearCursor   int
	minimum      Date
	maximum      Date
	firstWeekday time.Weekday
}

type calendarHostKey struct {
	mode       calendarMode
	inverted   bool
	focusedDay Date
	weekRow    int
}

func calendarDayWeekRow(day Date, firstWeekday time.Weekday) int {
	month := calendarMonthStart(day)
	offset := (int(month.Weekday()) - int(firstWeekday) + 7) % 7
	return (day.Day() - 1 + offset) / 7
}

func (view calendarView) inverted() bool {
	return calendarInvertedBounds(view.minimum, view.maximum)
}

func (view calendarView) hostKey() calendarHostKey {
	if view.mode == calendarModeYears {
		return calendarHostKey{mode: calendarModeYears}
	}
	if view.inverted() {
		return calendarHostKey{mode: calendarModeGrid, inverted: true}
	}
	return calendarHostKey{
		mode:       calendarModeGrid,
		focusedDay: view.focusedDay,
		weekRow:    calendarDayWeekRow(view.focusedDay, view.firstWeekday),
	}
}

func (view calendarView) yearBounds() gregorian.YearBounds {
	return calendarYearBounds(view.minimum, view.maximum, view.focusedDay)
}

func (view calendarView) yearIndex() int {
	return view.yearCursor - view.yearBounds().Min
}

func calendarYearIndexChanged(previous, next calendarView) bool {
	if next.mode != calendarModeYears {
		return false
	}
	if previous.mode != calendarModeYears {
		return true
	}
	return previous.yearCursor != next.yearCursor || previous.yearIndex() != next.yearIndex()
}

type calendarComp struct {
	props         core.ReadSource[calendarProps]
	view          *core.State[calendarView]
	adoptedValue  Date
	boundaryKey   core.Keystroke
	hostRef       *core.Ref
	monthRef      *core.Ref
	activeYearRef *core.Ref
	yearScroll    *core.ScrollController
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
	calendarYearSalt  = func() uint64 {
		var bytes [8]byte
		_, _ = rand.Read(bytes[:])
		return binary.LittleEndian.Uint64(bytes[:])
	}()
)

func privateYearKey(year int) string {
	value := calendarYearSalt ^ (uint64(year) + 0x9e3779b97f4a7c15)
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	value ^= value >> 31
	var encoded [16]byte
	for index := range encoded {
		encoded[index] = 'a' + byte((value>>(index*4))&0xf)
	}
	return string(encoded[:])
}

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

func calendarMonthNavigationGlyphs(rightToLeft bool) (string, string) {
	if rightToLeft {
		return "›", "‹"
	}
	return "‹", "›"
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

func calendarYearBounds(minimum, maximum, focusedDay Date) gregorian.YearBounds {
	if calendarInvertedBounds(minimum, maximum) {
		return gregorian.YearBounds{Min: 1, Max: 0}
	}
	return gregorian.ResolveYearBounds(minimum.Year(), maximum.Year(), focusedDay.Year())
}

func calendarEntryDay(props calendarProps, requested Date) Date {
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

func resolveLocale(cx *core.Cx, props calendarProps) core.Locale {
	if props.locale != nil {
		return *props.locale
	}
	return cx.Locale()
}

func resolveFirstWeekday(cx *core.Cx, props calendarProps) time.Weekday {
	if props.firstWeekday != nil {
		return *props.firstWeekday
	}
	return resolveLocale(cx, props).ResolvedFirstWeekday()
}

func nodeMatchesRef(focused core.NodeID, ref *core.Ref) bool {
	id := ref.NodeID()
	return focused.Valid() && id.Valid() && focused == id
}

func calendarAdoptedView(
	props calendarProps,
	adoptedValue Date,
	previous calendarView,
	today Date,
	firstWeekday time.Weekday,
) (calendarView, bool) {
	valueChanged := props.value != adoptedValue
	boundsChanged := props.minimum != previous.minimum || props.maximum != previous.maximum
	weekdayChanged := firstWeekday != previous.firstWeekday
	if !valueChanged && !boundsChanged && !weekdayChanged {
		return previous, false
	}
	next := previous
	next.minimum = props.minimum
	next.maximum = props.maximum
	next.firstWeekday = firstWeekday
	if valueChanged {
		next.focusedDay = calendarClampDay(calendarRequestedDay(props, today), props.minimum, props.maximum)
		next.mode = calendarModeGrid
		next.yearCursor = 0
		return next, next != previous
	}
	next.focusedDay = calendarClampDay(previous.focusedDay, props.minimum, props.maximum)
	if next.inverted() {
		next.mode = calendarModeGrid
		next.yearCursor = 0
		return next, next != previous
	}
	if next.mode == calendarModeYears {
		bounds := next.yearBounds()
		next.yearCursor = min(max(previous.yearCursor, bounds.Min), bounds.Max)
	}
	return next, next != previous
}

func (component *calendarComp) today(cx *core.Cx) Date {
	environment := core.ReadEnvironment(cx, clockEnvKey)
	if !environment.today.IsZero() {
		return environment.today
	}
	return component.staticToday
}

func (component *calendarComp) fallbackToday(cx *core.Cx) Date {
	environment := core.ReadEnvironment(cx, clockEnvKey)
	if environment.now != nil {
		return DateFromTime(sampleClockNow(environment.now))
	}
	return component.staticToday
}

func (component *calendarComp) transition(cx *core.Cx, next calendarView, force bool) {
	previous := component.view.Peek()
	focused := nodeMatchesRef(cx.FocusedNode(), component.hostRef)
	component.view.Set(next)
	if force || (focused && previous.hostKey() != next.hostKey()) {
		component.hostRef.Focus(cx)
	}
	if calendarYearIndexChanged(previous, next) {
		component.yearScroll.ScrollToIndex(cx, next.yearIndex(), core.ScrollOptions{})
	}
}

func (component *calendarComp) OnMount(cx *core.Cx) {
	if component.props.Peek().autoFocusOnMount {
		component.hostRef.Focus(cx)
	}
}

func (component *calendarComp) synchronize(cx *core.Cx) func() {
	props := component.props.Get(cx)
	previous := component.view.Peek()
	var today Date
	if props.value != component.adoptedValue && props.value.IsZero() {
		today = component.fallbackToday(cx)
	}
	firstWeekday := resolveFirstWeekday(cx, props)
	next, changed := calendarAdoptedView(props, component.adoptedValue, previous, today, firstWeekday)
	component.adoptedValue = props.value
	if changed {
		component.transition(cx, next, false)
	}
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

func (component *calendarComp) focusCell(cx *core.Cx, day Date) {
	previous := component.view.Peek()
	component.boundaryKey = core.Keystroke{}
	next := previous
	next.focusedDay = day
	if next == previous {
		return
	}
	props := component.props.Peek()
	var today Date
	if props.value != component.adoptedValue && props.value.IsZero() {
		today = component.fallbackToday(cx)
	}
	effective, _ := calendarAdoptedView(props, component.adoptedValue, next, today, resolveFirstWeekday(cx, props))
	crossMonth := calendarMonthStart(previous.focusedDay) != calendarMonthStart(day)
	force := crossMonth || effective.hostKey() != next.hostKey()
	component.transition(cx, next, force)
	if crossMonth && props.value == component.adoptedValue && !effective.inverted() &&
		calendarMonthStart(effective.focusedDay) == calendarMonthStart(day) {
		component.reportVisibleMonth(cx, previous.focusedDay, day)
	}
}

func canSelectGridDay(view calendarView, props calendarProps, adoptedValue, renderedMonth, day Date) bool {
	return view.mode == calendarModeGrid && !props.disabled && !view.inverted() &&
		props.value == adoptedValue &&
		renderedMonth == calendarMonthStart(view.focusedDay) &&
		calendarFitsDay(day, view.minimum, view.maximum) &&
		calendarFitsDay(day, props.minimum, props.maximum)
}

func (component *calendarComp) selectCell(cx *core.Cx, renderedMonth, day Date) bool {
	previous := component.view.Peek()
	props := component.props.Peek()
	if !canSelectGridDay(previous, props, component.adoptedValue, renderedMonth, day) {
		return false
	}
	if props.onAccept != nil {
		return component.trySelect(cx, day)
	}
	component.boundaryKey = core.Keystroke{}
	next := previous
	next.focusedDay = day
	if next != previous {
		crossMonth := calendarMonthStart(previous.focusedDay) != calendarMonthStart(day)
		component.transition(cx, next, crossMonth)
		component.reportVisibleMonth(cx, previous.focusedDay, day)
	}
	return component.trySelect(cx, day)
}

func (component *calendarComp) stepMonth(cx *core.Cx, navigation calendarNavigation, rightToLeft bool) {
	previous := component.view.Peek()
	if previous.inverted() || component.props.Peek().disabled {
		return
	}
	target, _ := calendarNavigationTarget(
		previous.focusedDay, navigation, previous.firstWeekday, rightToLeft, previous.minimum, previous.maximum,
	)
	if calendarMonthStart(target) == calendarMonthStart(previous.focusedDay) {
		return
	}
	component.boundaryKey = core.Keystroke{}
	next := previous
	next.focusedDay = target
	if next.mode == calendarModeYears {
		bounds := next.yearBounds()
		next.yearCursor = min(max(target.Year(), bounds.Min), bounds.Max)
	}
	component.transition(cx, next, false)
	component.reportVisibleMonth(cx, previous.focusedDay, target)
}

func (component *calendarComp) toggleYearMode(cx *core.Cx) {
	previous := component.view.Peek()
	if previous.inverted() || component.props.Peek().disabled {
		return
	}
	next := previous
	if previous.mode == calendarModeYears {
		next.mode = calendarModeGrid
		next.yearCursor = 0
		component.transition(cx, next, false)
		return
	}
	bounds := previous.yearBounds()
	next.mode = calendarModeYears
	next.yearCursor = min(max(previous.focusedDay.Year(), bounds.Min), bounds.Max)
	component.transition(cx, next, true)
}

func (component *calendarComp) announceBoundary(cx *core.Cx, boundary int) {
	stringSet := readStrings(cx)
	text := stringSet.calendarEarliestSelectable
	if boundary > 0 {
		text = stringSet.calendarLatestSelectable
	}
	cx.Announce(text, core.LivePolite)
}

func calendarGridNavigationForEvent(event core.KeyEvent) (calendarNavigation, bool) {
	switch event.Key {
	case core.KeyLeft:
		return calendarNavigateLeft, true
	case core.KeyRight:
		return calendarNavigateRight, true
	case core.KeyUp:
		return calendarNavigateUp, true
	case core.KeyDown:
		return calendarNavigateDown, true
	case core.KeyPageUp:
		if event.Modifiers == core.ModifierShift {
			return calendarNavigatePreviousYear, true
		}
		return calendarNavigatePreviousMonth, true
	case core.KeyPageDown:
		if event.Modifiers == core.ModifierShift {
			return calendarNavigateNextYear, true
		}
		return calendarNavigateNextMonth, true
	case core.KeyHome:
		return calendarNavigateHome, true
	case core.KeyEnd:
		return calendarNavigateEnd, true
	default:
		return 0, false
	}
}

func (component *calendarComp) gridKeyDown(cx *core.Cx, event core.KeyEvent) bool {
	if event.Modifiers != core.ModifierNone &&
		!(event.Modifiers == core.ModifierShift && (event.Key == core.KeyPageUp || event.Key == core.KeyPageDown)) {
		return false
	}
	if event.Key == core.KeyEnter || event.Key == core.KeySpace {
		if !event.Repeat {
			day := component.view.Peek().focusedDay
			component.selectCell(cx, calendarMonthStart(day), day)
		}
		return true
	}
	navigation, ok := calendarGridNavigationForEvent(event)
	if !ok {
		return false
	}
	previous := component.view.Peek()
	rightToLeft := cx.LayoutDirection() == core.LayoutDirectionRightToLeft
	target, boundary := calendarNavigationTarget(
		previous.focusedDay, navigation, previous.firstWeekday, rightToLeft, previous.minimum, previous.maximum,
	)
	if target != previous.focusedDay {
		component.boundaryKey = core.Keystroke{}
		next := previous
		next.focusedDay = target
		component.transition(cx, next, true)
		component.reportVisibleMonth(cx, previous.focusedDay, target)
		return true
	}
	if boundary != 0 && !previous.inverted() {
		keystroke := event.Keystroke()
		if !event.Repeat || component.boundaryKey != keystroke {
			component.announceBoundary(cx, boundary)
			component.boundaryKey = keystroke
		}
	}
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

func (component *calendarComp) Build(cx *core.Cx) core.Element {
	props := component.props.Get(cx)
	view := component.view.Get(cx)
	locale := resolveLocale(cx, props)
	dates := cldr.DateLocale(locale.RegionalFormat)
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
	dayExtent := max(metrics.minHeight, 22)
	month := calendarMonthStart(view.focusedDay)
	monthTitle := dateformat.FormatDate(month.Year(), month.Month(), 1, month.Weekday(), dates, cldr.MonthYear)
	rightToLeft := cx.LayoutDirection() == core.LayoutDirectionRightToLeft
	inverted := view.inverted()

	previousTarget, _ := calendarNavigationTarget(view.focusedDay, calendarNavigatePreviousMonth, view.firstWeekday, rightToLeft, view.minimum, view.maximum)
	nextTarget, _ := calendarNavigationTarget(view.focusedDay, calendarNavigateNextMonth, view.firstWeekday, rightToLeft, view.minimum, view.maximum)
	previousDisabled := inverted || calendarMonthStart(previousTarget) == month
	nextDisabled := inverted || calendarMonthStart(nextTarget) == month
	previousGlyph, nextGlyph := calendarMonthNavigationGlyphs(rightToLeft)
	var header core.Element = core.Row(
		component.buildNavigationButton(props, dates.PreviousMonth(), previousGlyph, "previous", previousDisabled, calendarNavigatePreviousMonth, rightToLeft, metrics, dayExtent),
		component.buildMonthButton(props, monthTitle, inverted, metrics, dayExtent),
		component.buildNavigationButton(props, dates.NextMonth(), nextGlyph, "next", nextDisabled, calendarNavigateNextMonth, rightToLeft, metrics, dayExtent),
	).Style(core.NewStyle().AlignItems(core.Center).Gap(4).Build())
	if props.common.ident.id != "" {
		header = core.WithScopeID(props.common.ident.id, header)
	}

	var body core.Element
	if view.mode == calendarModeYears {
		body = component.buildYearList(cx, props, view, dayExtent)
	} else {
		body = component.buildGrid(cx, props, view, component.today(cx), dates, monthTitle, metrics, dayExtent)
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
	disabled bool,
	navigation calendarNavigation,
	rightToLeft bool,
	metrics controlMetrics,
	extent float32,
) core.Element {
	button := core.Div(core.Text(text)).Focusable(!props.disabled).BlockActivation(disabled)
	if !disabled {
		button.OnClick(func(clickContext *core.Cx) {
			component.stepMonth(clickContext, navigation, rightToLeft)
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

func (component *calendarComp) buildMonthButton(props calendarProps, title string, disabled bool, metrics controlMetrics, extent float32) core.Element {
	button := core.Div(core.Text(title)).Ref(component.monthRef).Focusable(!props.disabled).BlockActivation(disabled)
	style := core.NewStyle().Row().Grow(1).AlignItems(core.Center).JustifyContent(core.Center).
		Height(extent).Radius(metrics.radius).FontSize(metrics.fontSize).Bold().
		FocusFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSelection) })
	if disabled {
		style.Opacity(0.45).Cursor(core.CursorDefault)
	} else {
		style.Cursor(core.CursorPointer).HoverFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceHover) })
		button.OnClick(component.toggleYearMode)
	}
	button.Style(style.Build())
	if props.common.ident.id != "" {
		button.ID("month")
	}
	semantics := core.NewSemantics().Role(core.RoleButton).Label(title).Disabled(disabled).Live(core.LivePolite)
	return core.WithSemantics(semantics.Build(), button)
}

func (component *calendarComp) gridDescription(minimum, maximum Date, dates cldr.DateData, stringSet *stringSetData) string {
	if calendarInvertedBounds(minimum, maximum) {
		return stringSet.calendarNoSelectableDates
	}
	format := func(day Date) string {
		return dateformat.FormatDate(day.Year(), day.Month(), day.Day(), day.Weekday(), dates, cldr.FullDate)
	}
	switch {
	case !minimum.IsZero() && !maximum.IsZero():
		description := strings.ReplaceAll(stringSet.calendarSelectableRange, "{min}", format(minimum))
		return strings.ReplaceAll(description, "{max}", format(maximum))
	case !minimum.IsZero():
		return strings.ReplaceAll(stringSet.calendarSelectableFrom, "{min}", format(minimum))
	case !maximum.IsZero():
		return strings.ReplaceAll(stringSet.calendarSelectableUntil, "{max}", format(maximum))
	default:
		return ""
	}
}

func (component *calendarComp) buildGrid(
	cx *core.Cx,
	props calendarProps,
	view calendarView,
	today Date,
	dates cldr.DateData,
	monthTitle string,
	metrics controlMetrics,
	extent float32,
) core.Element {
	stringSet := readStrings(cx)
	month := calendarMonthStart(view.focusedDay)
	rows := make([]core.Element, 0, 7)
	headers := make([]core.Element, 7)
	for column := range 7 {
		weekday := time.Weekday((int(view.firstWeekday) + column) % 7)
		header := core.Div(core.Text(dates.WeekdayName(weekday, cldr.Narrow, true))).
			Style(core.NewStyle().Row().Width(extent + 4).Height(extent).AlignItems(core.Center).
				JustifyContent(core.Center).TextColor(core.ColorTextMuted).FontSize(metrics.fontSize).Build())
		semantics := core.NewSemantics().Role(core.RoleColumnHeader).
			Label(dates.WeekdayName(weekday, cldr.Wide, true)).RowIndex(0).ColumnIndex(column).
			PresentationalDescendants(true)
		headers[column] = core.WithSemantics(semantics.Build(), header)
	}
	rows = append(rows, core.WithSemantics(
		core.NewSemantics().Role(core.RoleRow).RowIndex(0).Build(),
		core.Row(headers...),
	))
	inverted := view.inverted()
	for week := range 6 {
		cells := make([]core.Element, 7)
		for column := range 7 {
			day := calendarGridDate(month, view.firstWeekday, week, column)
			cell := component.buildDayCell(cx, props, view, day, today, dates, week, column, inverted, metrics, extent)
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
	grid := core.Div(rows...).Focusable(inverted && !props.disabled).
		Style(core.NewStyle().Column().AlignItems(core.Stretch).Build())
	if inverted {
		grid.Ref(component.hostRef)
	} else if props.onAccept != nil && !props.disabled {
		grid.FocusDelegate(component.hostRef)
	}
	if props.common.ident.id != "" {
		grid.ID("grid")
	}
	semantics := core.NewSemantics().Role(core.RoleGrid).Label(monthTitle).
		Description(component.gridDescription(view.minimum, view.maximum, dates, stringSet)).RowCount(7).ColumnCount(7)
	gridElement := core.WithSemantics(semantics.Build(), grid)
	roving := core.RovingGroup(core.RovingOptions{
		Orientation: core.RovingBoth,
		Boundary:    core.RovingStop,
		HomeEnd:     core.RovingHomeEndDisabled,
		ActiveRef:   component.hostRef,
	}, core.OnKeyDown(component.gridKeyDown, gridElement))
	if props.common.ident.id != "" {
		return core.WithScopeID(props.common.ident.id, roving)
	}
	return roving
}

func (component *calendarComp) buildDayCell(
	cx *core.Cx,
	props calendarProps,
	view calendarView,
	day Date,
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
	fits := calendarFitsDay(day, view.minimum, view.maximum)
	disabled := inverted || !fits
	unavailable := fits && props.unavailable != nil && props.unavailable(day)
	state := DayState{
		Selected:     day == props.value,
		Focused:      day == view.focusedDay,
		Today:        day == today,
		Disabled:     disabled,
		Unavailable:  unavailable,
		OutsideMonth: day.Month() != view.focusedDay.Month() || day.Year() != view.focusedDay.Year(),
	}
	var content core.Element
	if props.dayContent != nil {
		content = props.dayContent(cx, day, state)
	} else {
		content = core.Text(strconv.Itoa(day.Day()))
	}
	content = core.IgnorePointer(core.Div(content).ExcludeFocus(true).Style(core.NewStyle().Row().AlignItems(core.Center).JustifyContent(core.Center).Build()))
	canSelect := fits && !unavailable && !props.readOnly && !props.disabled && (props.onChange != nil || props.onAccept != nil)
	cellFocusable := fits && !props.disabled && !(props.onAccept != nil && state.OutsideMonth && canSelect)
	cell := core.Div(content).Key(day.String()).Focusable(cellFocusable).BlockActivation(!fits || unavailable || props.readOnly).
		Style(component.dayCellStyle(state, metrics, extent))
	renderedMonth := calendarMonthStart(view.focusedDay)
	if fits {
		cell.OnFocus(func(focusContext *core.Cx) {
			component.focusCell(focusContext, day)
		}).OnBlur(func(*core.Cx) {
			component.boundaryKey = core.Keystroke{}
		})
	}
	if fits && !props.disabled && state.OutsideMonth {
		cell.OnPointer(func(pointerContext *core.Cx, event core.PointerEvent) bool {
			if event.Phase == core.PointerDown && event.Primary && event.Button == core.PointerButtonPrimary {
				if !canSelectGridDay(component.view.Peek(), component.props.Peek(), component.adoptedValue, renderedMonth, day) {
					return true
				}
				if canSelect && props.onAccept == nil {
					component.hostRef.Focus(pointerContext)
				}
			}
			return false
		})
	}
	if day == view.focusedDay && fits {
		cell.Ref(component.hostRef)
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
	if canSelect {
		cell.OnClick(func(clickContext *core.Cx) {
			component.selectCell(clickContext, renderedMonth, day)
		})
		semantics.OnActivate(func(actionContext *core.Cx) {
			component.selectCell(actionContext, renderedMonth, day)
		}).OnSelect(func(actionContext *core.Cx, selected bool) {
			if selected {
				component.selectCell(actionContext, renderedMonth, day)
			}
		}).OnSetValue(func(actionContext *core.Cx, value string) bool {
			parsed, err := ParseDate(value)
			return err == nil && parsed == day && component.selectCell(actionContext, renderedMonth, parsed)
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

func (component *calendarComp) buildYearList(cx *core.Cx, props calendarProps, view calendarView, extent float32) core.Element {
	bounds := view.yearBounds()
	list := core.VirtualScroll(core.VirtualScrollSpec{
		Controller:  component.yearScroll,
		ItemCount:   bounds.Len(),
		ItemExtent:  extent,
		Overscan:    2,
		DataVersion: uint64(view.yearCursor+1) ^ uint64(bounds.Min)<<16 ^ uint64(bounds.Max)<<32,
		ItemKey: func(index int) string {
			year := bounds.Min + index
			if props.common.ident.private {
				return privateYearKey(year)
			}
			return strconv.Itoa(year)
		},
		BuildItem: func(_ *core.VirtualScrollContext, index int) core.Element {
			year := bounds.Min + index
			selected := year == view.yearCursor
			row := core.Div(core.Text(strconv.Itoa(year))).
				Style(core.NewStyle().Row().Height(extent).PaddingX(8).AlignItems(core.Center).
					TextColor(core.ColorText).Cursor(core.CursorPointer).
					Build())
			if selected {
				row.Ref(component.activeYearRef).Style(core.NewStyle().Background(core.ColorSelection).Build())
			}
			semantics := core.NewSemantics().Role(core.RoleOption).Label(strconv.Itoa(year)).Selected(selected)
			if !props.common.ident.private {
				semantics.Index(index)
			}
			if !props.disabled {
				row.OnClick(func(cx *core.Cx) {
					component.selectYear(cx, year)
				})
			}
			return core.WithSemantics(semantics.Build(), row)
		},
	}).Focusable(!props.disabled).Disabled(props.disabled).Ref(component.hostRef).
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

func canInteractYearList(view calendarView, props calendarProps, adoptedValue Date) bool {
	return view.mode == calendarModeYears && !props.disabled && props.value == adoptedValue
}

func (component *calendarComp) yearKeyDown(cx *core.Cx, event core.KeyEvent) bool {
	if event.Modifiers != core.ModifierNone {
		return false
	}
	previous := component.view.Peek()
	props := component.props.Peek()
	if !canInteractYearList(previous, props, component.adoptedValue) {
		return false
	}
	if event.Key == core.KeyEscape {
		if !event.Repeat {
			next := previous
			next.mode = calendarModeGrid
			next.yearCursor = 0
			component.transition(cx, next, false)
			component.monthRef.Focus(cx)
		}
		return true
	}
	bounds := previous.yearBounds()
	if bounds.Len() == 0 {
		return true
	}
	var target int
	switch event.Key {
	case core.KeyUp:
		target = previous.yearCursor - 1
	case core.KeyDown:
		target = previous.yearCursor + 1
	case core.KeyPageUp:
		target = previous.yearCursor - 6
	case core.KeyPageDown:
		target = previous.yearCursor + 6
	case core.KeyHome:
		target = bounds.Min
	case core.KeyEnd:
		target = bounds.Max
	case core.KeyEnter, core.KeySpace:
		if !event.Repeat {
			component.selectYear(cx, previous.yearCursor)
		}
		return true
	default:
		return false
	}
	target = min(max(target, bounds.Min), bounds.Max)
	if target != previous.yearCursor {
		next := previous
		next.yearCursor = target
		component.transition(cx, next, false)
	} else {
		component.yearScroll.ScrollToIndex(cx, target-bounds.Min, core.ScrollOptions{})
	}
	return true
}

func (component *calendarComp) selectYear(cx *core.Cx, year int) {
	props := component.props.Peek()
	previous := component.view.Peek()
	if !canInteractYearList(previous, props, component.adoptedValue) || previous.inverted() {
		return
	}
	bounds := previous.yearBounds()
	if year < bounds.Min || year > bounds.Max {
		return
	}
	target := calendarMonthTarget(previous.focusedDay, (year-previous.focusedDay.Year())*12, previous.minimum, previous.maximum)
	next := previous
	next.focusedDay = target
	next.mode = calendarModeGrid
	next.yearCursor = 0
	component.transition(cx, next, true)
	component.reportVisibleMonth(cx, previous.focusedDay, target)
}
