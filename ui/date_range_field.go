package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

const (
	dateRangePopupDialog  = "popover"
	dateRangePopupCal     = "calendar"
	dateRangePopupPresets = "preset"
	dateRangePopupButton  = "choose-range"
	dateRangeClearButton  = "clear"
	dateRangePresetWidth  = float32(136)
)

// DateRangePreset defines a named shortcut range shown in DateRangeField's popup.
type DateRangePreset struct {
	Label string
	Range DateRange
}

// DateRangeFieldElement is a segmented start/end date range input with a
// Popover RangeCalendar and optional shortcut presets. Create it with DateRangeField().
type DateRangeFieldElement struct {
	base
	value              DateRange
	onChange           func(*Cx, DateRange)
	placeholder        string
	hasPlaceholder     bool
	hideCalendar       bool
	clearable          bool
	months             int
	hasMonths          bool
	presets            []DateRangePreset
	min, max           Date
	minSpan, maxSpan   int
	unavailable        func(Date) bool
	unavailableRange   func(DateRange) bool
	allowNonContiguous bool
	locale             *Locale
	firstWeekday       *time.Weekday
	readOnly           bool
}

func (*DateRangeFieldElement) isElement() {}

// DateRangeField creates a segmented start/end date range input.
// Render the new DateRange reported by OnChange.
func DateRangeField(id string, value DateRange) *DateRangeFieldElement {
	return &DateRangeFieldElement{base: base{id: id}, value: value}
}

// OnChange runs fn when the user commits a valid range or clears the field.
func (e *DateRangeFieldElement) OnChange(fn func(cx *Cx, value DateRange)) *DateRangeFieldElement {
	e.onChange = fn
	return e
}

// Placeholder sets the empty-range hint displayed when no dates are entered
// (defaults to Strings.DateRangePlaceholder).
func (e *DateRangeFieldElement) Placeholder(text string) *DateRangeFieldElement {
	e.placeholder, e.hasPlaceholder = text, true
	return e
}

// CalendarButton controls whether the calendar popup button is shown (default true).
func (e *DateRangeFieldElement) CalendarButton(show bool) *DateRangeFieldElement {
	e.hideCalendar = !show
	return e
}

// Clearable controls whether a clear button appears when the range is non-empty.
func (e *DateRangeFieldElement) Clearable(clearable bool) *DateRangeFieldElement {
	e.clearable = clearable
	return e
}

// Months sets the preferred month count in the popup RangeCalendar (default 2).
func (e *DateRangeFieldElement) Months(n int) *DateRangeFieldElement {
	e.months, e.hasMonths = n, true
	return e
}

// Presets configures shortcut range buttons inside the popup.
func (e *DateRangeFieldElement) Presets(presets ...DateRangePreset) *DateRangeFieldElement {
	e.presets = presets
	return e
}

// Min sets the earliest selectable date. Zero leaves it open.
func (e *DateRangeFieldElement) Min(date Date) *DateRangeFieldElement { e.min = date; return e }

// Max sets the latest selectable date. Zero leaves it open.
func (e *DateRangeFieldElement) Max(date Date) *DateRangeFieldElement { e.max = date; return e }

// MinSpan sets the minimum inclusive day count (<= 0 means no minimum).
func (e *DateRangeFieldElement) MinSpan(days int) *DateRangeFieldElement { e.minSpan = days; return e }

// MaxSpan sets the maximum inclusive day count (<= 0 means no maximum).
func (e *DateRangeFieldElement) MaxSpan(days int) *DateRangeFieldElement { e.maxSpan = days; return e }

// Unavailable marks dates the user cannot select.
// When AllowNonContiguous is false, MaxSpan is unset (<= 0), and
// UnavailableRange is not provided, contiguous single-day scanning is capped at
// 400 years (146,097 days); wider spans are rejected as invalid. Configure
// MaxSpan, UnavailableRange, or AllowNonContiguous(true) for wider spans.
func (e *DateRangeFieldElement) Unavailable(fn func(Date) bool) *DateRangeFieldElement {
	e.unavailable = fn
	return e
}

// UnavailableRange reports whether r contains any unavailable date.
// When set and AllowNonContiguous is false, range validation calls fn directly
// instead of scanning every date via Unavailable, and the popup calendar uses
// binary search for hover clamping. Keep it consistent with Unavailable, which
// still drives per-day cell display and endpoint availability when set.
func (e *DateRangeFieldElement) UnavailableRange(fn func(DateRange) bool) *DateRangeFieldElement {
	e.unavailableRange = fn
	return e
}

// AllowNonContiguous allows ranges spanning Unavailable dates when endpoints are available.
func (e *DateRangeFieldElement) AllowNonContiguous(allow bool) *DateRangeFieldElement {
	e.allowNonContiguous = allow
	return e
}

// Locale overrides the system locale for this field.
func (e *DateRangeFieldElement) Locale(locale Locale) *DateRangeFieldElement {
	locale = locale.clone()
	e.locale = &locale
	return e
}

// FirstWeekday overrides the first weekday of the popup calendar.
func (e *DateRangeFieldElement) FirstWeekday(day time.Weekday) *DateRangeFieldElement {
	e.firstWeekday = &day
	return e
}

// Label sets the semantic name of the field.
func (e *DateRangeFieldElement) Label(label string) *DateRangeFieldElement {
	e.label, e.hasLabel = label, true
	return e
}

// Invalid marks the date range field as having failed validation.
func (e *DateRangeFieldElement) Invalid(invalid bool) *DateRangeFieldElement {
	e.setInvalid(invalid)
	return e
}

// ReadOnly keeps segments selectable without allowing edits.
func (e *DateRangeFieldElement) ReadOnly(readOnly bool) *DateRangeFieldElement {
	e.readOnly = readOnly
	return e
}

// Disabled disables interaction with the field.
func (e *DateRangeFieldElement) Disabled(disabled bool) *DateRangeFieldElement {
	e.disabled = disabled
	return e
}

type dateRangeFieldState struct {
	external        DateRange
	committed       DateRange
	invalid         bool
	open            bool
	openInitialDay  Date
	openReturnFocus string
}

func (e *DateRangeFieldElement) dayUnavailableFn() func(Date) bool {
	return dayUnavailableFallback(e.unavailable, e.unavailableRange)
}

func (e *DateRangeFieldElement) allowsEndpoint(d Date) bool {
	return dateFits(d, e.min, e.max) && !isDateUnavailable(d, e.unavailable, e.unavailableRange)
}

func (e *DateRangeFieldElement) allowsRange(r DateRange) bool {
	if !r.valid() || !e.allowsEndpoint(r.Start) || !e.allowsEndpoint(r.End) {
		return false
	}
	days := r.Days()
	if e.minSpan > 0 && days < e.minSpan {
		return false
	}
	if e.maxSpan > 0 && days > e.maxSpan {
		return false
	}
	if e.allowNonContiguous {
		return true
	}
	if e.unavailableRange != nil {
		return !e.unavailableRange(r)
	}
	if e.unavailable == nil {
		return true
	}
	if e.maxSpan <= 0 && days > gregorianCycleDays {
		return false
	}
	endZ := r.End.epochDays()
	for d, z := r.Start.stepDay(1), r.Start.epochDays()+1; !d.IsZero() && z < endZ; d, z = d.stepDay(1), z+1 {
		if e.unavailable(d) {
			return false
		}
	}
	return true
}

func (e *DateRangeFieldElement) lowerControl(b *builder, owner View, scope string, dir LayoutDirection, disabled bool) *DivElement {
	if b.formReadOnly() && !e.readOnly {
		local := *e
		local.readOnly = true
		e = &local
	}
	th := b.th
	str := b.appStrings()
	full := joinID(scope, e.id)
	disabled = disabled || e.disabled

	root := &DivElement{base: e.base}
	root.Role(RoleDateRangeField).Disabled(disabled)
	if e.id == "" {
		b.errorf("DateRangeField needs an ID")
		return root
	}

	locale := b.w.app.locale
	if e.locale != nil {
		locale = *e.locale
	}
	dates := cldr.DateLocale(locale.RegionalFormat)
	tokens := segmentPattern(dates.Pattern(cldr.NumericDate))

	rootStorage := b.state(full)
	startFull := joinID(full, "start")
	endFull := joinID(full, "end")
	startStorage := b.state(startFull)
	endStorage := b.state(endFull)

	ext := e.value.normalized()
	rootSt, exists := rootStorage.comp.(dateRangeFieldState)
	if !exists || rootSt.external != ext {
		if !exists || rootSt.committed != ext {
			rootSt.committed = ext
			rootSt.invalid = false
			syncSegmentStorage(startStorage, ext.Start)
			syncSegmentStorage(endStorage, ext.End)
		}
		rootSt.external = ext
		rootStorage.comp = rootSt
	}
	if e.readOnly || disabled {
		if rootSt.open {
			rootSt.open = false
			rootStorage.comp = rootSt
		}
	}

	placeholder := str.DateRangePlaceholder
	if e.hasPlaceholder {
		placeholder = e.placeholder
	}

	m := b.controlMetrics(&e.style)
	segFontSize := resolveStaticFontSizeWithDefault(&e.style, th, m.fontSize)
	segTextScale := b.controlTextScale(&e.style)
	startSeg := &segmentedField{
		full: startFull, dates: dates, tokens: tokens,
		readOnly: e.readOnly, disabled: disabled, rangeRoot: full, fontSize: segFontSize, textScale: segTextScale, metrics: m,
	}
	endSeg := &segmentedField{
		full: endFull, dates: dates, tokens: tokens,
		readOnly: e.readOnly, disabled: disabled, rangeRoot: full, fontSize: segFontSize, textScale: segTextScale, metrics: m,
	}

	firstSegID := firstSegmentID(startSeg)
	lastStartSegID := lastSegmentID(startSeg)
	firstEndSegID := firstSegmentID(endSeg)

	startSeg.rangeStepGroup = func(cx *Cx, delta int) {
		if delta > 0 && firstEndSegID != "" {
			cx.Focus(firstEndSegID)
		}
	}
	endSeg.rangeStepGroup = func(cx *Cx, delta int) {
		if delta < 0 && lastStartSegID != "" {
			cx.Focus(lastStartSegID)
		}
	}
	hasOnChange := func() bool { return e.onChange != nil }
	rangeCommitted := func() string { return rootStorage.comp.(dateRangeFieldState).committed.String() }
	startSeg.rangeHasOnChange = hasOnChange
	endSeg.rangeHasOnChange = hasOnChange
	startSeg.rangeCommitted = rangeCommitted
	endSeg.rangeCommitted = rangeCommitted

	evaluateBoth := func(cx *Cx, blur bool, dst *[]postCommitEvent) bool {
		return e.evaluateSegments(cx, full, rootStorage, startStorage, endStorage, startSeg, endSeg, blur, dst)
	}
	startSeg.rangeChange = func(cx *Cx, _ Date, _ bool, blur bool, dst *[]postCommitEvent) bool {
		return evaluateBoth(cx, blur, dst)
	}
	endSeg.rangeChange = func(cx *Cx, _ Date, _ bool, blur bool, dst *[]postCommitEvent) bool {
		return evaluateBoth(cx, blur, dst)
	}

	pasteRange := func(cx *Cx, raw string) bool {
		raw = strings.TrimSpace(raw)
		if !strings.Contains(raw, "/") {
			return false
		}
		sStr, eStr, ok := strings.Cut(raw, "/")
		if !ok || strings.Contains(eStr, "/") {
			return false
		}
		d1, err1 := ParseDate(strings.TrimSpace(sStr))
		d2, err2 := ParseDate(strings.TrimSpace(eStr))
		if err1 != nil || err2 != nil {
			return false
		}
		r := DateRange{Start: d1, End: d2}
		if !e.allowsRange(r) {
			setSegmentDraftStorage(startStorage, d1, !e.allowsEndpoint(d1))
			setSegmentDraftStorage(endStorage, d2, !e.allowsEndpoint(d2))
			st := rootStorage.comp.(dateRangeFieldState)
			st.invalid = true
			rootStorage.comp = st
			cx.w.markDirty()
			return true
		}
		e.setRange(cx, full, rootStorage, startStorage, endStorage, r)
		return true
	}
	startSeg.rangePaste = pasteRange
	endSeg.rangePaste = pasteRange

	startSt, _ := startStorage.comp.(segmentFieldState)
	endSt, _ := endStorage.comp.(segmentFieldState)
	_, startHas, _ := segmentStateSummary(startSeg, startSt, false)
	_, endHas, _ := segmentStateSummary(endSeg, endSt, false)
	focusedInSegs := onOrIn(b.w.focus, startFull) || onOrIn(b.w.focus, endFull)
	showPlaceholder := rootSt.committed.IsZero() && !startHas && !endHas && !focusedInSegs && placeholder != ""
	if showPlaceholder {
		startSeg.hideEmptyHint = true
		endSeg.hideEmptyHint = true
	}

	invalid := root.isInvalid() || rootSt.invalid
	attrs := root.ownAttrs()
	attrs.value = rootSt.committed.String()
	if !rootSt.committed.IsZero() {
		attrs.valueText = rootSt.committed.formatDisplay(dates)
	} else if placeholder != "" {
		attrs.valueText = placeholder
	}
	attrs.invalid = invalid
	attrs.semReadOnly = e.readOnly

	open := rootSt.open && !e.readOnly && !disabled
	if !e.readOnly && !disabled {
		root.Expanded(open)
		attrs.valueActions = &valueActions{
			set: func(cx *Cx, raw string) bool {
				parsed, err := ParseDateRange(raw)
				if err != nil {
					return false
				}
				return e.setRange(cx, full, rootStorage, startStorage, endStorage, parsed)
			},
		}
	}

	segHeightScale := max(float32(1), segTextScale)
	def := &Style{}
	def.Row().AlignItems(Center).Gap(4).PaddingX(4).
		MinHeight(m.minHeight).Radius(m.radius).Border(1, invalidBorderColor(th, invalid)).
		Background(th.Surface).TextColor(th.Text).AlignSelf(Start).applyControlBodyDefaults(m.fontSize)
	root.defaults = def
	root.defStates = inputFocusStates(th, invalid, nil, []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }})

	startEl := startSeg.lower(b, base{id: "start"}, RoleGroup, ext.Start.String())
	endEl := endSeg.lower(b, base{id: "end"}, RoleGroup, ext.End.String())
	b.finishDateBlur(owner, dir, full, startSeg, endSeg)

	sepColor := th.TextMuted
	if showPlaceholder {
		sepColor = Transparent
	}
	sep := Div().Child(Text("–").TextColor(sepColor))
	sep.attrs().exposure = semanticHidden

	segmentsBox := Div().Row().AlignItems(Center).Gap(2)
	if showPlaceholder {
		ph := Div().ID("placeholder").Absolute().Inset(0).AlignItems(Center).PaddingX(4).
			Child(Text(placeholder).TextColor(th.TextMuted).Truncate())
		ph.attrs().exposure = semanticHidden
		segmentsBox.Child(ph)
	}
	segmentsBox.Child(startEl, sep, endEl)
	root.Child(segmentsBox)

	popFull := joinID(full, dateRangePopupDialog)
	calFull := joinID(popFull, dateRangePopupCal)

	closePopup := func(cx *Cx, restoreFocus bool) {
		st := rootStorage.comp.(dateRangeFieldState)
		if !st.open {
			return
		}
		st.open = false
		retFocus := st.openReturnFocus
		rootStorage.comp = st
		if live := cx.w.states[calFull]; live != nil {
			if rc, ok := live.comp.(rangeCalendarState); ok {
				rc.clearAnchor()
				rc.pickYear = false
				live.comp = rc
			}
		}
		cx.w.markDirty()
		if restoreFocus {
			target := retFocus
			if target == "" {
				target = firstSegID
			}
			if target != "" {
				cx.w.setFocus(target, cx.w.focusVisible)
			}
		}
	}

	openPopup := func(cx *Cx) {
		st := rootStorage.comp.(dateRangeFieldState)
		if st.open {
			return
		}
		initDay := initialRangePopupDate(cx.w.app, st.committed, startStorage.comp.(segmentFieldState))
		initDay = calendarEntryDay(cx.w, calFull, initDay, e.min, e.max, e.dayUnavailableFn())
		if !dateFits(initDay, e.min, e.max) {
			return
		}
		retFocus := cx.w.focus
		if retFocus == "" || !onOrIn(retFocus, full) {
			retFocus = firstSegID
		}
		st.open = true
		st.openInitialDay = initDay
		st.openReturnFocus = retFocus
		rootStorage.comp = st

		effMonths := e.requestedMonths()
		if live := cx.w.states[calFull]; live != nil {
			if prev, ok := live.comp.(rangeCalendarState); ok && prev.effMonths > 0 {
				effMonths = prev.effMonths
			}
		}
		viewMonth := clampRangeViewMonth(calendarMonth(initDay), e.min, e.max, effMonths)
		if live := cx.w.states[calFull]; live != nil {
			live.comp = rangeCalendarState{
				value:         st.committed,
				focusedDay:    initDay,
				viewMonth:     viewMonth,
				effMonths:     effMonths,
				lastReqMonths: e.requestedMonths(),
			}
		}
		cx.w.markDirty()
		cx.Focus(rangeCalendarDayID(calFull, viewMonth, effMonths, initDay))
	}

	if !e.readOnly && !disabled {
		root.OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
			if ev.Key == KeyDown && ev.Mods == ModAlt {
				openPopup(cx)
				return true
			}
			return false
		})
	}

	if e.clearable && (!rootSt.committed.IsZero() || startHas || endHas) && !e.readOnly && !disabled {
		clearBtn := Div().ID(dateRangeClearButton).Role(RoleButton).Label(str.Clear).
			Width(20).Height(20).Shrink(0).Radius(th.RadiusSmall).
			AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			ActiveStyle(func(s *Style) { s.Background(th.SurfaceActive) }).
			OnClick(func(cx *Cx) {
				closePopup(cx, false)
				e.setRange(cx, full, rootStorage, startStorage, endStorage, DateRange{})
				if cx.w.focus != "" && onOrIn(cx.w.focus, full) && firstSegID != "" {
					cx.w.setFocus(firstSegID, cx.w.focusVisible)
				}
			}).
			Child(Icon(IconClose).FontSize(12).TextColor(th.TextMuted))
		root.Child(clearBtn)
	}

	if !e.hideCalendar && !e.readOnly {
		btn := Button(dateRangePopupButton, "").Label(str.ChooseDate).Icon(IconCalendar).
			Width(m.baseHeight).Height(roundControlPx((m.baseHeight - 4) * segHeightScale)).Disabled(disabled)
		if !disabled {
			btn.OnClick(func(cx *Cx) {
				if rootStorage.comp.(dateRangeFieldState).open {
					closePopup(cx, true)
				} else {
					openPopup(cx)
				}
			})
		}
		root.Child(btn.lowerButtonMetrics(th, false, m).Expanded(open))
	}

	if open {
		popLabel := e.label
		if popLabel == "" {
			popLabel = str.ChooseDate
		}
		cellSize := m.calendarCellSize
		popBudget := max(float32(0), b.popupAvailableWidth()-28)
		reqMonths := e.requestedMonths()
		sideBySide := len(e.presets) > 0 && popBudget >= rangeCalendarWidth(reqMonths, cellSize)+dateRangePresetWidth+12

		rcAvail := popBudget
		if sideBySide {
			rcAvail = popBudget - dateRangePresetWidth - 12
		}

		rc := RangeCalendar(dateRangePopupCal, rootSt.committed).
			Months(reqMonths).
			Min(e.min).Max(e.max).
			MinSpan(e.minSpan).MaxSpan(e.maxSpan).
			Unavailable(e.unavailable).
			UnavailableRange(e.unavailableRange).
			AllowNonContiguous(e.allowNonContiguous).
			OnChange(func(cx *Cx, r DateRange) {
				if e.setRange(cx, full, rootStorage, startStorage, endStorage, r) {
					closePopup(cx, true)
				}
			})
		rc.initialDay = rootSt.openInitialDay
		rc.locale, rc.firstWeekday = e.locale, e.firstWeekday
		rc.popupAvailWidth = rcAvail

		var content Element = rc
		if len(e.presets) > 0 {
			presetGroup := Div().ID(dateRangePopupPresets).Role(RoleGroup)
			if sideBySide {
				presetGroup.Column().Width(dateRangePresetWidth).Gap(4).Shrink(0)
			} else {
				fitM := fitRangeCalendarMonths(reqMonths, cellSize, popBudget)
				presetGroup.Row().FlexWrap().Gap(6).MaxWidth(rangeCalendarWidth(fitM, cellSize))
			}
			for i, p := range e.presets {
				preset := p
				norm := preset.Range.normalized()
				selected := !rootSt.committed.IsZero() && rootSt.committed == norm
				btn := Button(strconv.Itoa(i), preset.Label)
				if sideBySide {
					btn.AlignSelf(Stretch)
				}
				if selected {
					btn.Background(th.Selection).TextColor(th.Accent)
				}
				presetAllowed := verifyPureValue(b.w, "date range preset:"+full+"/"+strconv.Itoa(i), func() bool {
					return e.allowsRange(norm)
				})
				if !presetAllowed {
					btn.Disabled(true)
				} else {
					btn.OnClick(func(cx *Cx) {
						if e.setRange(cx, full, rootStorage, startStorage, endStorage, norm) {
							closePopup(cx, true)
						}
					})
				}
				presetGroup.Child(btn.lowerButtonMetrics(th, false, m).Selected(selected))
			}
			wrap := Div()
			if sideBySide {
				wrap.Row().AlignItems(Start).Gap(12)
			} else {
				wrap.Column().AlignItems(Start).Gap(8)
			}
			wrap.Child(presetGroup, rc)
			content = wrap
		}

		pop := Popover(dateRangePopupDialog).Label(popLabel).FocusOnOpen(true).
			FontSize(m.fontSize).FontWeight(Regular).LineHeight(0).
			OnDismiss(func(cx *Cx) {
				closePopup(cx, false)
			}).
			Content(content)
		root.Child(pop)
	}
	return root
}

func (e *DateRangeFieldElement) requestedMonths() int {
	if !e.hasMonths {
		return 2
	}
	return max(1, e.months)
}

func (e *DateRangeFieldElement) emitChangeTo(cx *Cx, full string, r DateRange, dst *[]postCommitEvent) {
	if e.onChange == nil {
		return
	}
	if full == "" {
		full = e.id
	}
	onChange := e.onChange
	cx.w.enqueueOrRunDateChange(cx, full, dst, func(callCx *Cx) { onChange(callCx, r) })
}

func (e *DateRangeFieldElement) evaluateSegments(
	cx *Cx,
	full string,
	rootStorage, startStorage, endStorage *elemState,
	startSeg, endSeg *segmentedField,
	blur bool,
	dst *[]postCommitEvent,
) bool {
	rootSt := rootStorage.comp.(dateRangeFieldState)
	startSt := startStorage.comp.(segmentFieldState)
	endSt := endStorage.comp.(segmentFieldState)
	if blur {
		startSt.typing, endSt.typing = false, false
		startSt.periodPrefix, endSt.periodPrefix = "", ""
		startSt.pendingBlur, endSt.pendingBlur = false, false
		startStorage.comp, endStorage.comp = startSt, endSt
	}

	sDate, sHas, sInc := segmentStateSummary(startSeg, startSt, blur)
	eDate, eHas, eInc := segmentStateSummary(endSeg, endSt, blur)

	if !sHas && !eHas {
		rootSt.invalid = false
		startSt.invalid, endSt.invalid = false, false
		startSt.draft, endSt.draft = segmentDraft{}, segmentDraft{}
		startSt.committed, endSt.committed = "", ""
		before := rootSt.committed
		rootSt.committed = DateRange{}
		rootStorage.comp = rootSt
		startStorage.comp = startSt
		endStorage.comp = endSt
		cx.w.markDirty()
		if !before.IsZero() {
			e.emitChangeTo(cx, full, DateRange{}, dst)
		}
		return true
	}

	if sInc || eInc {
		rootSt.invalid = blur
		rootStorage.comp = rootSt
		cx.w.markDirty()
		return !blur
	}

	if !sHas || !eHas {
		endpointBad := (sHas && !e.allowsEndpoint(sDate)) || (eHas && !e.allowsEndpoint(eDate))
		rootSt.invalid = blur || endpointBad
		rootStorage.comp = rootSt
		cx.w.markDirty()
		return !rootSt.invalid
	}

	r := DateRange{Start: sDate, End: eDate}
	if !e.allowsRange(r) {
		endpointBad := !e.allowsEndpoint(sDate) || !e.allowsEndpoint(eDate)
		rootSt.invalid = blur || endpointBad
		rootStorage.comp = rootSt
		cx.w.markDirty()
		return !rootSt.invalid
	}

	rootSt.invalid = false
	startSt.invalid, endSt.invalid = false, false
	if startDraft := dateSegments(sDate); blur || startSt.draft != startDraft {
		startSt.draft = startDraft
	}
	if endDraft := dateSegments(eDate); blur || endSt.draft != endDraft {
		endSt.draft = endDraft
	}
	startSt.committed, endSt.committed = sDate.String(), eDate.String()
	before := rootSt.committed
	rootSt.committed = r
	rootStorage.comp = rootSt
	startStorage.comp = startSt
	endStorage.comp = endSt
	cx.w.markDirty()
	if before != r {
		e.emitChangeTo(cx, full, r, dst)
	}
	return true
}

func (e *DateRangeFieldElement) setRange(
	cx *Cx,
	full string,
	rootStorage, startStorage, endStorage *elemState,
	r DateRange,
) bool {
	if e.readOnly || e.disabled {
		return false
	}
	if !r.IsZero() && !e.allowsRange(r) {
		return false
	}
	rootSt := rootStorage.comp.(dateRangeFieldState)
	before := rootSt.committed
	rootSt.committed = r
	rootSt.invalid = false
	rootStorage.comp = rootSt

	syncSegmentStorage(startStorage, r.Start)
	syncSegmentStorage(endStorage, r.End)

	cx.w.markDirty()
	if before != r {
		e.emitChangeTo(cx, full, r, nil)
	}
	return true
}

func syncSegmentStorage(storage *elemState, d Date) {
	st, _ := storage.comp.(segmentFieldState)
	st.draft = dateSegments(d)
	st.typing, st.invalid, st.pendingBlur = false, false, false
	st.periodPrefix = ""
	st.committed = d.String()
	storage.comp = st
}

func setSegmentDraftStorage(storage *elemState, d Date, invalid bool) {
	st, _ := storage.comp.(segmentFieldState)
	st.draft = dateSegments(d)
	st.typing = false
	st.invalid = invalid
	st.periodPrefix = ""
	storage.comp = st
}

func segmentStateSummary(f *segmentedField, st segmentFieldState, normalizeDay bool) (date Date, hasInput, incomplete bool) {
	count, needed := 0, 0
	for _, token := range f.tokens {
		if token.width == 0 {
			continue
		}
		needed++
		if st.draft[token.part].set {
			count++
		}
	}
	if count == 0 {
		return Date{}, false, false
	}
	if count < needed {
		return Date{}, true, true
	}
	d := f.draftDate(st.draft, normalizeDay)
	if d.IsZero() {
		return Date{}, true, true
	}
	return d, true, false
}

func firstSegmentID(f *segmentedField) string {
	for _, token := range f.tokens {
		if token.width != 0 {
			return f.segmentID(token.part)
		}
	}
	return ""
}

func lastSegmentID(f *segmentedField) string {
	for i := len(f.tokens) - 1; i >= 0; i-- {
		if f.tokens[i].width != 0 {
			return f.segmentID(f.tokens[i].part)
		}
	}
	return ""
}

func initialRangePopupDate(app *App, selection DateRange, startState segmentFieldState) Date {
	if !selection.IsZero() {
		return selection.Start
	}
	return initialPopupDate(app, Date{}, startState)
}
