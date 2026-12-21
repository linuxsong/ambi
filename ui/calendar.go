package ui

import (
	"strconv"
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

// CalendarElement is a Gregorian month calendar with a single chosen date.
type CalendarElement struct {
	id, label          string
	hasLabel           bool
	value, min, max    Date
	initialDay         Date
	locale             *Locale
	firstWeekday       *time.Weekday
	readOnly, disabled bool
	controlSize        ControlSize
	unavailable        func(Date) bool
	dayContent         func(*Cx, Date, DayState) Element
	onChange           func(*Cx, Date)
	onVisibleMonth     func(*Cx, Date)
}

// Calendar shows a month and lets the user choose a day. Pass the chosen date
// back on the next render from OnChange. A zero value starts on today's month.
// Direction keys move focus independently of the chosen value.
func Calendar(id string, value Date) *CalendarElement {
	return &CalendarElement{id: id, value: value}
}

func (*CalendarElement) isElement() {}

// OnChange runs fn when the user chooses a day.
func (c *CalendarElement) OnChange(fn func(cx *Cx, value Date)) *CalendarElement {
	c.onChange = fn
	return c
}

// OnVisibleMonthChange runs fn with the first day when the user changes the
// visible month.
func (c *CalendarElement) OnVisibleMonthChange(fn func(cx *Cx, month Date)) *CalendarElement {
	c.onVisibleMonth = fn
	return c
}

// Min sets the earliest day the user can focus or choose. Zero means no limit.
func (c *CalendarElement) Min(d Date) *CalendarElement { c.min = d; return c }

// Max sets the latest day the user can focus or choose. Zero means no limit.
func (c *CalendarElement) Max(d Date) *CalendarElement { c.max = d; return c }

// Unavailable marks days that can take focus but cannot be chosen. The
// predicate is evaluated during construction of the displayed month.
func (c *CalendarElement) Unavailable(fn func(d Date) bool) *CalendarElement {
	c.unavailable = fn
	return c
}

// Locale chooses the regional settings. The default follows SystemLocale.
func (c *CalendarElement) Locale(l Locale) *CalendarElement {
	l = l.clone()
	c.locale = &l
	return c
}

// FirstWeekday overrides the first day of the calendar week.
func (c *CalendarElement) FirstWeekday(d time.Weekday) *CalendarElement {
	c.firstWeekday = &d
	return c
}

// DayContent replaces a day's visual content. The calendar retains the
// day's label, focus and selection behavior.
func (c *CalendarElement) DayContent(fn func(cx *Cx, day Date, state DayState) Element) *CalendarElement {
	c.dayContent = fn
	return c
}

// Label sets the semantic name of the calendar.
func (c *CalendarElement) Label(label string) *CalendarElement {
	c.label, c.hasLabel = label, true
	return c
}

// ReadOnly allows browsing dates without choosing one.
func (c *CalendarElement) ReadOnly(readOnly bool) *CalendarElement { c.readOnly = readOnly; return c }

// Disabled disables all interaction.
func (c *CalendarElement) Disabled(disabled bool) *CalendarElement { c.disabled = disabled; return c }

// ControlSize sets the local control density for the calendar and its controls.
// ControlSizeInherit restores inheritance from the enclosing ancestor.
func (c *CalendarElement) ControlSize(size ControlSize) *CalendarElement {
	if size > ControlSizeLarge {
		size = ControlSizeInherit
	}
	c.controlSize = size
	return c
}

// DayState describes a calendar cell passed to DayContent.
type DayState struct {
	Selected, Focused, Today bool
	Disabled                 bool
	Unavailable              bool
	OutsideMonth             bool
}

// Context-dependent controls use the same dynamic dispatch as the other
// lowerable elements, with the owning view and inherited input available.
type contextLowerable interface {
	lowerControl(b *builder, owner View, scope string, direction LayoutDirection, disabled bool) *DivElement
}

type calendarState struct {
	value    Date
	day      Date
	pickYear bool
}

const calendarGridID = "grid"
const calendarTitleID = "month"
const calendarYearsID = "years"

func calendarMonth(d Date) Date { return DateOf(d.Year(), d.Month(), 1) }

func calendarDayID(full string, day Date) string {
	return joinID(joinID(full, calendarGridID), day.String())
}

func dateFits(d, minDate, maxDate Date) bool {
	return !d.IsZero() && (minDate.IsZero() || d.Compare(minDate) >= 0) && (maxDate.IsZero() || d.Compare(maxDate) <= 0)
}

func clampDate(d, minDate, maxDate Date) Date {
	if !minDate.IsZero() && d.Compare(minDate) < 0 {
		return minDate
	}
	if !maxDate.IsZero() && d.Compare(maxDate) > 0 {
		return maxDate
	}
	return d
}

// calendarEntryDay normally uses the requested date, even when it is unavailable.
// A date outside the bounds instead starts on the nearest selectable date within
// calendarEntryScanLimit days of the clamped boundary.
const calendarEntryScanLimit = 400

func calendarEntryDay(w *windowRuntime, key string, requested, minDate, maxDate Date, unavailable func(Date) bool) Date {
	boundary := clampDate(requested, minDate, maxDate)
	if boundary == requested || unavailable == nil || !dateFits(boundary, minDate, maxDate) {
		return boundary
	}
	return verifyPureValue(w, "calendar entry:"+key, func() Date {
		step := 1
		if requested.Compare(boundary) > 0 {
			step = -1
		}
		day := boundary
		for steps := 0; steps < calendarEntryScanLimit && dateFits(day, minDate, maxDate); steps++ {
			if !unavailable(day) {
				return day
			}
			day = day.stepDay(step)
		}
		return boundary
	})
}

func monthInBounds(month, minDate, maxDate Date) bool {
	return !month.IsZero() &&
		(minDate.IsZero() || month.Compare(calendarMonth(minDate)) >= 0) &&
		(maxDate.IsZero() || month.Compare(calendarMonth(maxDate)) <= 0) &&
		(minDate.IsZero() || maxDate.IsZero() || minDate.Compare(maxDate) <= 0)
}

func (c *CalendarElement) fits(d Date) bool { return dateFits(d, c.min, c.max) }

func (c *CalendarElement) clamp(d Date) Date { return clampDate(d, c.min, c.max) }

func (c *CalendarElement) entryDay(w *windowRuntime, full string, requested Date) Date {
	return calendarEntryDay(w, full, requested, c.min, c.max, c.unavailable)
}

func (c *CalendarElement) includesMonth(month Date) bool {
	return monthInBounds(month, c.min, c.max)
}

func (c *CalendarElement) lowerControl(b *builder, owner View, scope string, direction LayoutDirection, disabled bool) *DivElement {
	if b.formReadOnly() && !c.readOnly {
		local := *c
		local.readOnly = true
		c = &local
	}
	if c.controlSize != ControlSizeInherit {
		prevCtx := b.ctx
		b.ctx = b.withControlSize(c.controlSize)
		defer func() { b.ctx = prevCtx }()
	}
	today := b.calendarToday(owner)
	w, th := b.w, b.th
	full := joinID(scope, c.id)
	if c.id == "" {
		b.errorf("Calendar needs an ID")
		return Div()
	}
	locale := w.app.locale
	if c.locale != nil {
		locale = *c.locale
	}
	if c.firstWeekday != nil {
		locale.FirstWeekday = c.firstWeekday
	}
	firstWeekday := locale.ResolvedFirstWeekday()
	dates := cldr.DateLocale(locale.RegionalFormat)
	disabled = disabled || c.disabled

	storage := b.state(full)
	state, exists := storage.comp.(calendarState)
	oldDay := state.day
	if !exists || state.value != c.value {
		state.value, state.day = c.value, c.value
		if !exists && !c.initialDay.IsZero() {
			state.day = c.initialDay
		}
		if state.day.IsZero() {
			state.day = today
		}
		if state.day.IsZero() {
			state.day = DateOf(1, time.January, 1)
		}
		state.day = c.entryDay(w, full, state.day)
		state.pickYear = false
		storage.comp = state
	} else if !c.fits(state.day) {
		state.day = c.entryDay(w, full, state.day)
		storage.comp = state
	}
	if !disabled && oldDay != state.day && !oldDay.IsZero() &&
		w.focus == calendarDayID(full, oldDay) && c.fits(state.day) {
		// An external change can remove the focused day. As with a menu
		// closing while lowering, rebuild styles with the new focus.
		w.setFocusID(calendarDayID(full, state.day))
		b.focusMoved = true
	}

	str := b.appStrings()
	month := calendarMonth(state.day)
	title := formatCalendarDate(month, dates, cldr.MonthYear)
	m := b.controlMetrics(nil)
	cellSize := m.calendarCellSize
	label := c.label
	if !c.hasLabel {
		label = str.Calendar
	}
	root := Div().ID(c.id).Role(RoleGroup).Label(label).Disabled(disabled).
		Column().Width(cellSize*7 + 16).Padding(8).Gap(4).AlignSelf(Start).
		Background(th.Surface).TextColor(th.Text).Radius(m.radius)
	if c.controlSize != ControlSizeInherit {
		root.ControlSize(c.controlSize)
	}
	root.style.applyControlBodyDefaults(m.fontSize)

	pickYear := Button(calendarTitleID, title).Grow(1).MinWidth(0).
		OnClick(func(cx *Cx) {
			state := storage.comp.(calendarState)
			if state.pickYear {
				c.closeYears(cx, storage, full)
				return
			}
			state.pickYear = true
			storage.comp = state
			years := c.years(state.day)
			id := joinID(full, calendarYearsID)
			cx.Focus(id)
			cx.ScrollToIndex(id, state.day.Year()-years.min, ScrollOptions{})
		}).lowerButtonMetrics(th, false, m)
	pickYear.Expanded(state.pickYear)
	pickYear.attrs().live = semanticLivePolite

	nav := func(label, id string, icon IconName, delta int) *ButtonElement {
		return Button(id, "").Icon(icon).Label(label).Width(cellSize).Height(m.minHeight).
			Disabled(!c.includesMonth(month.AddMonths(delta))).
			OnClick(func(cx *Cx) {
				state := storage.comp.(calendarState)
				next := state.day.AddMonths(delta)
				if !c.includesMonth(calendarMonth(next)) {
					return
				}
				next = c.clamp(next)
				focusDay := cx.w.focus == joinID(full, id) && !c.includesMonth(calendarMonth(next).AddMonths(delta))
				c.moveDay(cx, storage, full, next, focusDay, cx.w.focusVisible)
			})
	}
	root.Child(Div().Row().AlignItems(Center).Gap(4).Child(
		nav(dates.PreviousMonth(), "previous", IconChevronBackward, -1),
		pickYear,
		nav(dates.NextMonth(), "next", IconChevronForward, 1),
	))
	if state.pickYear {
		root.Child(c.yearList(storage, full, state.day, cellSize, str.CalendarYears))
		return root
	}

	grid := Div().ID(calendarGridID).Column().Role(RoleGrid).Label(title).
		OnKeyDown(func(cx *Cx, e KeyEvent) bool {
			return c.dayKey(cx, storage, full, firstWeekday, e)
		})
	grid.attrs().grid = &gridSemantics{rowCount: new(7), columnCount: new(7)}
	grid.Child(calendarWeekdayHeader(th, dates, firstWeekday, cellSize))
	offset := int((month.Weekday() - firstWeekday + 7) % 7)
	for week := range 6 {
		row := Div().Row().Role(RoleRow)
		rowIndex := new(week + 1)
		row.attrs().grid = &gridSemantics{rowIndex: rowIndex}
		for column := range 7 {
			day := month.AddDays(week*7 + column - offset)
			cell := c.dayCell(b, th, str, owner, full, direction, storage, dates, state, day, today, month, cellSize, disabled)
			cell.attrs().grid = &gridSemantics{rowIndex: rowIndex, columnIndex: new(column)}
			row.Child(cell)
		}
		grid.Child(row)
	}
	root.Child(grid)
	return root
}

func (c *CalendarElement) dayCell(b *builder, th *Theme, str *Strings, owner View, full string,
	direction LayoutDirection, storage *elemState, dates cldr.DateData, state calendarState,
	day, today, month Date, size float32, disabled bool) *DivElement {
	w := b.w
	cell := Div().Role(RoleGridCell).Size(size).Shrink(0).AlignItems(Center).JustifyContent(Center).
		Radius(pillRadius).TextColor(th.Text)
	if day.IsZero() {
		return cell.Disabled(true).Label("")
	}

	iso := day.String()
	id := joinID(joinID(full, calendarGridID), iso)
	dayState := DayState{
		Selected:     day == c.value,
		Focused:      w.focus == id && !disabled && c.fits(day),
		Today:        day == today,
		Disabled:     disabled || !c.fits(day),
		OutsideMonth: day.Month() != month.Month(),
	}
	if !dayState.Disabled && c.unavailable != nil {
		dayState.Unavailable = verifyPureValue(w, "calendar unavailable:"+id, func() bool {
			return c.unavailable(day)
		})
	}
	cell.ID(iso).Value(iso).Label(formatCalendarDate(day, dates, cldr.FullDate)).
		Selected(dayState.Selected).Disabled(dayState.Disabled)
	cell.attrs().unavailable = dayState.Unavailable
	if day == state.day && !dayState.Disabled {
		cell.Focusable()
	}
	if dayState.Today {
		cell.Description(dates.Today()).Border(1, th.Accent)
	}
	if dayState.Unavailable {
		description := str.CalendarUnavailable
		if dayState.Today {
			description += ", " + dates.Today()
		}
		cell.Description(description)
	}
	if dayState.Selected {
		cell.Background(th.AccentFill).TextColor(th.AccentText)
	} else if dayState.OutsideMonth || dayState.Disabled || dayState.Unavailable {
		cell.TextColor(th.TextMuted)
	}
	if !dayState.Disabled && (dayState.Unavailable || !c.readOnly && c.onChange != nil) {
		if !dayState.Unavailable {
			hover, active := th.SurfaceHover, th.SurfaceActive
			if dayState.Selected {
				hover, active = th.AccentHover, th.AccentActive
			}
			cell.Cursor(CursorPointer).
				HoverStyle(func(s *Style) { s.Background(hover) }).
				ActiveStyle(func(s *Style) { s.Background(active) })
		}
		cell.OnClick(func(cx *Cx) {
			c.moveDay(cx, storage, full, day, true, cx.w.focusVisible)
			if !dayState.Unavailable && !c.readOnly && c.onChange != nil {
				c.onChange(cx, day)
			}
		})
	}

	// DayContent changes only the cell's presentation, following the same
	// no-nested-input rule as other controls with caller-supplied content.
	cell.presentational = true
	if c.dayContent == nil {
		return cell.Child(Text(strconv.Itoa(day.Day())))
	}
	cx := b.scopedCallbackContext(owner, id, direction, th, false)
	return cell.localChild(verifyValue(w, "calendar day:"+id, func() Element {
		return c.dayContent(cx, day, dayState)
	}))
}

func (c *CalendarElement) moveDay(cx *Cx, storage *elemState, full string, next Date, focusDay, keyboard bool) {
	state := storage.comp.(calendarState)
	if !c.fits(next) {
		return
	}
	before := calendarMonth(state.day)
	state.day, state.pickYear = next, false
	storage.comp = state
	if focusDay {
		cx.w.setFocus(calendarDayID(full, next), keyboard)
	}
	cx.w.markDirty()
	if month := calendarMonth(next); month != before && c.onVisibleMonth != nil {
		c.onVisibleMonth(cx, month)
	}
}

func (c *CalendarElement) dayKey(cx *Cx, storage *elemState, full string, first time.Weekday, event KeyEvent) bool {
	state := storage.comp.(calendarState)
	day := state.day
	key := cx.LayoutDirection().logicalHorizontalKey(event.Key)
	if key == KeyPageUp || key == KeyPageDown {
		if event.Mods != 0 && event.Mods != ModShift {
			return false
		}
		delta := 1
		if key == KeyPageUp {
			delta = -1
		}
		if event.Mods == ModShift {
			delta *= 12
		}
		next := day.AddMonths(delta)
		if c.includesMonth(calendarMonth(next)) {
			c.moveDay(cx, storage, full, c.clamp(next), true, true)
		}
		return true
	}
	if event.Mods != 0 {
		return false
	}
	var delta int
	switch key {
	case KeyLeft:
		delta = -1
	case KeyRight:
		delta = 1
	case KeyUp:
		delta = -7
	case KeyDown:
		delta = 7
	case KeyHome, KeyEnd:
		weekday := int((day.Weekday() - first + 7) % 7)
		delta = -weekday
		if key == KeyEnd {
			delta += 6
		}
		next := day.AddDays(delta)
		if next.IsZero() {
			next = DateOf(1, time.January, 1)
			if delta > 0 {
				next = DateOf(lastDateYear, time.December, 31)
			}
		}
		c.moveDay(cx, storage, full, c.clamp(next), true, true)
		return true
	case KeyEnter, KeySpace:
		// Unavailable cells are navigable, but pressing their keys just
		// consumes the key. Read-only cells similarly never choose a day.
		n := cx.w.focusedNode()
		return n == nil || !n.pressable()
	default:
		return false
	}
	c.moveDay(cx, storage, full, day.AddDays(delta), true, true)
	return true
}

type calendarYears struct{ min, max int }

func (m calendarYears) Len() int         { return max(0, m.max-m.min+1) }
func (m calendarYears) Key(i int) string { return strconv.Itoa(m.Item(i)) }
func (m calendarYears) Item(i int) int   { return m.min + i }

func calendarWeekdayHeader(th *Theme, dates cldr.DateData, firstWeekday time.Weekday, cellSize float32) *DivElement {
	header := Div().Row().Role(RoleRow)
	header.attrs().grid = &gridSemantics{rowIndex: new(0)}
	for column := range 7 {
		weekday := (firstWeekday + time.Weekday(column)) % 7
		cell := Div().Role(RoleColumnHeader).Label(dates.WeekdayName(weekday, cldr.Wide, true)).
			Size(cellSize).Shrink(0).AlignItems(Center).JustifyContent(Center).
			TextColor(th.TextMuted).Child(Text(dates.WeekdayName(weekday, cldr.Short, true)).Truncate())
		cell.attrs().grid = &gridSemantics{rowIndex: new(0), columnIndex: new(column)}
		header.Child(cell)
	}
	return header
}

const (
	defaultCalendarMinYear  = 1900
	defaultCalendarMaxYear  = 2100
	defaultCalendarYearSpan = 100
)

func (c *CalendarElement) years(day Date) calendarYears {
	return calendarYearsBounds(c.min, c.max, c.value, day)
}

func calendarYearsBounds(minDate, maxDate Date, included ...Date) calendarYears {
	if !minDate.IsZero() && !maxDate.IsZero() {
		return calendarYears{min: minDate.Year(), max: maxDate.Year()}
	}
	lo := defaultCalendarMinYear
	if !minDate.IsZero() {
		lo = minDate.Year()
	} else if !maxDate.IsZero() && maxDate.Year() < defaultCalendarMinYear {
		lo = max(1, maxDate.Year()-defaultCalendarYearSpan)
	}
	hi := defaultCalendarMaxYear
	if !maxDate.IsZero() {
		hi = maxDate.Year()
	} else if !minDate.IsZero() && minDate.Year() > defaultCalendarMaxYear {
		hi = min(lastDateYear, minDate.Year()+defaultCalendarYearSpan)
	}
	for _, d := range included {
		if d.IsZero() {
			continue
		}
		y := d.Year()
		if minDate.IsZero() && y < lo && (maxDate.IsZero() || y <= maxDate.Year()) {
			lo = y
		}
		if maxDate.IsZero() && y > hi && (minDate.IsZero() || y >= minDate.Year()) {
			hi = y
		}
	}
	return calendarYears{min: lo, max: hi}
}

func (c *CalendarElement) closeYears(cx *Cx, storage *elemState, full string) {
	state := storage.comp.(calendarState)
	state.pickYear = false
	storage.comp = state
	cx.Focus(joinID(full, calendarTitleID))
	cx.w.markDirty()
}

func calendarYearList(id string, years calendarYears, selectedYear int, size float32, label string, choose func(*Cx, int), closeFn func(*Cx)) *ListElement[int] {
	list := List(id, years, func(_ *Cx, year, _ int) Element {
		return Div().ID("choose").Role(RoleButton).Row().PaddingX(8).AlignSelf(Stretch).AlignItems(Center).
			OnClick(func(cx *Cx) { choose(cx, year) }).Child(Text(strconv.Itoa(year)))
	})
	return list.Label(label).Height(size * 7).RowHeight(size).Selected(selectedYear - years.min).
		OnActivate(func(cx *Cx, index int) { choose(cx, years.Item(index)) }).
		OnKeyDown(func(cx *Cx, e KeyEvent) bool {
			if e.Key != KeyEscape || e.Mods != 0 {
				return false
			}
			closeFn(cx)
			return true
		})
}

func (c *CalendarElement) yearList(storage *elemState, full string, day Date, size float32, label string) *ListElement[int] {
	years := c.years(day)
	choose := func(cx *Cx, year int) {
		state := storage.comp.(calendarState)
		next := state.day.AddMonths((year - state.day.Year()) * 12)
		c.moveDay(cx, storage, full, c.clamp(next), false, false)
		c.closeYears(cx, storage, full)
	}
	return calendarYearList(calendarYearsID, years, day.Year(), size, label, choose, func(cx *Cx) {
		c.closeYears(cx, storage, full)
	})
}
