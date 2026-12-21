package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

// RangeDayState describes a RangeCalendar cell passed to DayContent.
type RangeDayState struct {
	DayState
	InRange    bool
	RangeStart bool
	RangeEnd   bool
	Preview    bool // true while anchor is active and range is being previewed
}

// RangeCalendarElement is a multi-month or single-month adaptive Gregorian
// calendar for selecting a DateRange. Create it with RangeCalendar().
type RangeCalendarElement struct {
	base
	value              DateRange
	min, max           Date
	minSpan, maxSpan   int
	months             int
	hasMonths          bool
	pageByVisible      bool
	allowNonContiguous bool
	initialDay         Date
	locale             *Locale
	firstWeekday       *time.Weekday
	readOnly           bool
	unavailable        func(Date) bool
	unavailableRange   func(DateRange) bool
	dayContent         func(*Cx, Date, RangeDayState) Element
	onChange           func(*Cx, DateRange)
	onVisibleMonth     func(*Cx, Date)
	popupAvailWidth    float32
}

func (*RangeCalendarElement) isElement() {}

// RangeCalendar creates a range calendar for value. Pass the committed DateRange
// back from OnChange. By default it renders 2 months side by side and adapts
// automatically to 1 month when the available width is narrow.
func RangeCalendar(id string, value DateRange) *RangeCalendarElement {
	return &RangeCalendarElement{base: base{id: id}, value: value}
}

// OnChange runs fn when the user completes selecting a valid DateRange.
// Picking the first anchor endpoint does not invoke OnChange.
func (e *RangeCalendarElement) OnChange(fn func(cx *Cx, value DateRange)) *RangeCalendarElement {
	e.onChange = fn
	return e
}

// OnVisibleMonthChange runs fn with the first day of the leading visible month
// when navigation changes the visible months.
func (e *RangeCalendarElement) OnVisibleMonthChange(fn func(cx *Cx, month Date)) *RangeCalendarElement {
	e.onVisibleMonth = fn
	return e
}

// Months sets the preferred number of visible months (default 2). The effective
// count falls back toward 1 when available width cannot fit all requested months.
func (e *RangeCalendarElement) Months(n int) *RangeCalendarElement {
	e.months, e.hasMonths = n, true
	return e
}

// PageByVisible controls whether previous/next buttons and PageUp/PageDown step
// by all visible months (true) or by 1 month (false, default).
func (e *RangeCalendarElement) PageByVisible(byVisible bool) *RangeCalendarElement {
	e.pageByVisible = byVisible
	return e
}

// Min sets the earliest date the user can focus or choose. Zero leaves it open.
func (e *RangeCalendarElement) Min(date Date) *RangeCalendarElement {
	e.min = date
	return e
}

// Max sets the latest date the user can focus or choose. Zero leaves it open.
func (e *RangeCalendarElement) Max(date Date) *RangeCalendarElement {
	e.max = date
	return e
}

// MinSpan sets the minimum inclusive day count for a committed range (<= 0 means no minimum).
func (e *RangeCalendarElement) MinSpan(days int) *RangeCalendarElement {
	e.minSpan = days
	return e
}

// MaxSpan sets the maximum inclusive day count for a committed range (<= 0 means no maximum).
func (e *RangeCalendarElement) MaxSpan(days int) *RangeCalendarElement {
	e.maxSpan = days
	return e
}

// Unavailable marks dates that can take keyboard focus but cannot be selected.
// When AllowNonContiguous is false, MaxSpan is unset (<= 0), and
// UnavailableRange is not provided, contiguous single-day scanning stops at
// 400 years (146,097 days); configure MaxSpan, UnavailableRange, or
// AllowNonContiguous(true) for wider spans.
func (e *RangeCalendarElement) Unavailable(fn func(Date) bool) *RangeCalendarElement {
	e.unavailable = fn
	return e
}

// UnavailableRange reports whether r contains any unavailable date.
// When set and AllowNonContiguous is false, range validation calls fn instead
// of scanning every date via Unavailable: clear spans take 1 call, and hover
// clamping locates the nearest blocking date in O(log N) calls (1 full-range
// check plus at most 22 bisection probes across years 0001–9999).
// Keep it consistent with Unavailable, which still drives per-day cell display
// and endpoint availability when set.
func (e *RangeCalendarElement) UnavailableRange(fn func(DateRange) bool) *RangeCalendarElement {
	e.unavailableRange = fn
	return e
}

// AllowNonContiguous allows selecting a range that spans over Unavailable dates
// when both endpoints are available. Default is false.
func (e *RangeCalendarElement) AllowNonContiguous(allow bool) *RangeCalendarElement {
	e.allowNonContiguous = allow
	return e
}

// Locale chooses the regional settings. The default follows SystemLocale.
func (e *RangeCalendarElement) Locale(locale Locale) *RangeCalendarElement {
	locale = locale.clone()
	e.locale = &locale
	return e
}

// FirstWeekday overrides the first day of the calendar week.
func (e *RangeCalendarElement) FirstWeekday(day time.Weekday) *RangeCalendarElement {
	e.firstWeekday = &day
	return e
}

// DayContent replaces each day cell's inner visual content while preserving
// navigation, focus, range bands, and accessibility semantics.
func (e *RangeCalendarElement) DayContent(fn func(cx *Cx, date Date, state RangeDayState) Element) *RangeCalendarElement {
	e.dayContent = fn
	return e
}

// Label sets the semantic name of the range calendar.
func (e *RangeCalendarElement) Label(label string) *RangeCalendarElement {
	e.label, e.hasLabel = label, true
	return e
}

// ReadOnly allows navigating dates and months without altering selection.
func (e *RangeCalendarElement) ReadOnly(readOnly bool) *RangeCalendarElement {
	e.readOnly = readOnly
	return e
}

// Disabled disables interaction with the range calendar.
func (e *RangeCalendarElement) Disabled(disabled bool) *RangeCalendarElement {
	e.disabled = disabled
	return e
}

type rangeScanDirCache struct {
	reached   Date
	blockedAt Date
	capped    bool
}

type rangeScanCache struct {
	anchor    Date
	outputGen uint64
	min, max  Date
	maxSpan   int
	fwd, bwd  rangeScanDirCache
}

type rangeCalendarState struct {
	value         DateRange
	anchor        Date
	suppressHover bool
	focusedDay    Date
	viewMonth     Date
	pickYear      bool
	pickMonthIdx  int
	effMonths     int
	lastReqMonths int
	relayoutGen   uint64
	relayoutCnt   uint8
	scanCache     rangeScanCache
}

func (s *rangeCalendarState) clearAnchor() {
	s.anchor = Date{}
	s.suppressHover = false
	s.scanCache = rangeScanCache{}
}

type rangeCalendarLayoutTask struct {
	node          *node
	parent        *node
	storage       *elemState
	full          string
	reqMonths     int
	cellSize      float32
	explicitWidth float32
	min, max      Date
	inLayer       bool
}

const (
	rangeCalendarMonthGap = float32(16)
	rangeCalendarPadding  = float32(8)
)

func rangeCalendarWidth(months int, cellSize float32) float32 {
	m := max(1, months)
	return rangeCalendarPadding*2 + float32(m)*cellSize*7 + float32(m-1)*rangeCalendarMonthGap
}

func fitRangeCalendarMonths(reqMonths int, cellSize, availWidth float32) int {
	req := max(1, reqMonths)
	if availWidth <= 0 {
		return 1
	}
	for m := req; m >= 1; m-- {
		if rangeCalendarWidth(m, cellSize) <= availWidth+0.5 {
			return m
		}
	}
	return 1
}

func rangeCalendarGridID(mIdx int) string {
	if mIdx == 0 {
		return calendarGridID
	}
	return calendarGridID + "-" + strconv.Itoa(mIdx)
}

func rangeCalendarTitleID(mIdx int) string {
	if mIdx == 0 {
		return calendarTitleID
	}
	return calendarTitleID + "-" + strconv.Itoa(mIdx)
}

func monthDiff(from, to Date) int {
	if from.IsZero() || to.IsZero() {
		return 0
	}
	return (to.Year()-from.Year())*12 + int(to.Month()-from.Month())
}

func isRangeCalendarGridID(seg string, effMonths int) bool {
	if seg == calendarGridID {
		return true
	}
	if effMonths <= 1 || !strings.HasPrefix(seg, calendarGridID+"-") {
		return false
	}
	suffix := seg[len(calendarGridID)+1:]
	if len(suffix) == 0 || suffix[0] == '0' {
		return false
	}
	idx := 0
	for i := range len(suffix) {
		c := suffix[i]
		if c < '0' || c > '9' {
			return false
		}
		idx = idx*10 + int(c-'0')
		if idx >= effMonths {
			return false
		}
	}
	return idx >= 1
}

// hoveredRangeCalendarDay derives the hovered calendar day from the live hover
// chain without per-cell OnPointerMove closures or shadow state.
func hoveredRangeCalendarDay(w *windowRuntime, full string, effMonths int) Date {
	if w == nil || len(w.interact.hover.chain) == 0 {
		return Date{}
	}
	capID := w.captureID()
	prefixLen := len(full)
	for _, id := range w.interact.hover.chain {
		if len(id) <= prefixLen+1 || id[prefixLen] != '/' || !strings.HasPrefix(id, full) {
			continue
		}
		gridSeg, daySeg, ok := strings.Cut(id[prefixLen+1:], "/")
		if !ok || len(daySeg) != 10 || strings.Contains(daySeg, "/") || !isRangeCalendarGridID(gridSeg, effMonths) {
			continue
		}
		if capID != "" && capID != id {
			return Date{}
		}
		d, err := ParseDate(daySeg)
		if err != nil {
			continue
		}
		return d
	}
	return Date{}
}

func rangeCalendarDayID(full string, viewMonth Date, effMonths int, day Date) string {
	if day.IsZero() {
		return ""
	}
	if effMonths <= 1 {
		return joinID(joinID(full, calendarGridID), day.String())
	}
	idx := monthDiff(viewMonth, calendarMonth(day))
	if idx < 0 || idx >= effMonths {
		idx = 0
	}
	return joinID(joinID(full, rangeCalendarGridID(idx)), day.String())
}

func (e *RangeCalendarElement) requestedMonths() int {
	if !e.hasMonths {
		return 2
	}
	return max(1, e.months)
}

func (e *RangeCalendarElement) fits(d Date) bool {
	return dateFits(d, e.min, e.max)
}

func isDateUnavailable(d Date, dayFn func(Date) bool, rangeFn func(DateRange) bool) bool {
	if dayFn != nil {
		return dayFn(d)
	}
	return rangeFn != nil && rangeFn(DateRangeOf(d, d))
}

func dayUnavailableFallback(dayFn func(Date) bool, rangeFn func(DateRange) bool) func(Date) bool {
	if dayFn != nil {
		return dayFn
	}
	if rangeFn == nil {
		return nil
	}
	return func(d Date) bool {
		return rangeFn(DateRangeOf(d, d))
	}
}

func (e *RangeCalendarElement) isDateUnavailable(d Date) bool {
	return isDateUnavailable(d, e.unavailable, e.unavailableRange)
}

func (e *RangeCalendarElement) dayUnavailableFn() func(Date) bool {
	return dayUnavailableFallback(e.unavailable, e.unavailableRange)
}

func (e *RangeCalendarElement) selectable(d Date) bool {
	return e.fits(d) && !e.isDateUnavailable(d)
}

func (e *RangeCalendarElement) years(st rangeCalendarState, refMonth Date) calendarYears {
	return calendarYearsBounds(e.min, e.max, st.value.Start, st.value.End, st.anchor, st.focusedDay, refMonth)
}

func (e *RangeCalendarElement) clamp(d Date) Date {
	return clampDate(d, e.min, e.max)
}

func (e *RangeCalendarElement) entryDay(w *windowRuntime, full string, requested Date) Date {
	return calendarEntryDay(w, full, requested, e.min, e.max, e.dayUnavailableFn())
}

func addMonthsClamped(d Date, months int) Date {
	if d.IsZero() {
		return Date{}
	}
	if res := d.AddMonths(months); !res.IsZero() {
		return res
	}
	if months < 0 {
		return DateOf(1, time.January, min(d.Day(), 31))
	}
	return DateOf(lastDateYear, time.December, min(d.Day(), 31))
}

func clampRangeViewMonth(viewMonth, minDate, maxDate Date, effMonths int) Date {
	if viewMonth.IsZero() {
		viewMonth = DateOf(1, time.January, 1)
	}
	viewMonth = calendarMonth(viewMonth)
	if effMonths > 1 {
		lastMaxStart := DateOf(lastDateYear, time.December, 1).AddMonths(-(effMonths - 1))
		if lastMaxStart.IsZero() {
			lastMaxStart = DateOf(1, time.January, 1)
		}
		if viewMonth.Compare(lastMaxStart) > 0 {
			viewMonth = lastMaxStart
		}
	}
	if !maxDate.IsZero() {
		maxM := calendarMonth(maxDate)
		candidate := maxM
		if effMonths > 1 {
			candidate = maxM.AddMonths(-(effMonths - 1))
			if candidate.IsZero() {
				candidate = DateOf(1, time.January, 1)
			}
		}
		if viewMonth.Compare(candidate) > 0 {
			viewMonth = candidate
		}
	}
	if !minDate.IsZero() {
		minM := calendarMonth(minDate)
		if viewMonth.Compare(minM) < 0 {
			viewMonth = minM
		}
	}
	return viewMonth
}

func (e *RangeCalendarElement) clampViewMonth(viewMonth Date, effMonths int) Date {
	return clampRangeViewMonth(viewMonth, e.min, e.max, effMonths)
}

func (e *RangeCalendarElement) alignViewMonth(state *rangeCalendarState, day Date) (changed bool) {
	before := state.viewMonth
	if state.effMonths <= 1 {
		next := calendarMonth(day)
		if next != state.viewMonth {
			state.viewMonth = e.clampViewMonth(next, 1)
		}
		return state.viewMonth != before
	}
	diff := monthDiff(state.viewMonth, calendarMonth(day))
	if diff < 0 {
		state.viewMonth = e.clampViewMonth(calendarMonth(day), state.effMonths)
	} else if diff >= state.effMonths {
		target := calendarMonth(day).AddMonths(-(state.effMonths - 1))
		if target.IsZero() {
			target = DateOf(1, time.January, 1)
		}
		state.viewMonth = e.clampViewMonth(target, state.effMonths)
	}
	return state.viewMonth != before
}

func (e *RangeCalendarElement) cacheMatches(cache rangeScanCache, anchor Date, outputGen uint64) bool {
	return !e.allowNonContiguous &&
		e.unavailableRange == nil &&
		e.unavailable != nil &&
		cache.anchor == anchor &&
		cache.outputGen == outputGen &&
		cache.min == e.min &&
		cache.max == e.max &&
		cache.maxSpan == e.maxSpan
}

func (e *RangeCalendarElement) exceedsUnboundedScanCap(r DateRange) bool {
	return !e.allowNonContiguous &&
		e.maxSpan <= 0 &&
		e.unavailable != nil &&
		e.unavailableRange == nil &&
		r.Days() > gregorianCycleDays
}

func (e *RangeCalendarElement) contiguousRange(anchor, target Date) (limit Date, blocked bool) {
	limit, blocked, _ = e.contiguousRangeWithCache(anchor, target, rangeScanCache{}, 0, false)
	return limit, blocked
}

func (e *RangeCalendarElement) contiguousRangeWithCache(anchor, target Date, cache rangeScanCache, outputGen uint64, useCache bool) (Date, bool, rangeScanCache) {
	if anchor.IsZero() || target.IsZero() {
		return anchor, false, rangeScanCache{}
	}
	if !e.selectable(anchor) {
		return anchor, true, rangeScanCache{}
	}
	keepCache := func() rangeScanCache {
		if useCache && e.cacheMatches(cache, anchor, outputGen) {
			return cache
		}
		return rangeScanCache{}
	}
	if anchor == target {
		if !e.allowNonContiguous && e.unavailableRange != nil && e.unavailableRange(DateRangeOf(anchor, anchor)) {
			return anchor, true, rangeScanCache{}
		}
		return anchor, false, keepCache()
	}
	if e.allowNonContiguous {
		if !e.selectable(target) {
			return target, true, rangeScanCache{}
		}
		return target, false, rangeScanCache{}
	}
	clamped := e.clamp(target)
	clampedOut := clamped != target
	if clamped == anchor {
		return anchor, clampedOut, keepCache()
	}
	if e.unavailableRange != nil {
		limit, blocked := e.bisectUnavailableRange(anchor, clamped)
		return limit, blocked || clampedOut, rangeScanCache{}
	}
	if e.unavailable == nil {
		return clamped, clampedOut, rangeScanCache{}
	}
	if !useCache {
		limit, blocked, _ := e.scanContiguousDir(anchor, clamped, clampedOut, rangeScanDirCache{})
		return limit, blocked, rangeScanCache{}
	}
	return e.scanContiguousCached(anchor, clamped, clampedOut, cache, outputGen)
}

func (e *RangeCalendarElement) bisectUnavailableRange(anchor, clamped Date) (limit Date, blocked bool) {
	anchorZ, clampedZ := anchor.epochDays(), clamped.epochDays()
	step := 1
	if clampedZ < anchorZ {
		step = -1
	}
	dist := (clampedZ - anchorZ) * step
	if e.maxSpan > 0 && dist > e.maxSpan-1 {
		searchDist := e.maxSpan - 1
		if searchDist <= 0 {
			return clamped, false
		}
		searchEnd := dateFromEpochDays(anchorZ + step*searchDist)
		if !e.unavailableRange(DateRangeOf(anchor, searchEnd)) {
			return clamped, false
		}
		dist = searchDist
	} else if !e.unavailableRange(DateRangeOf(anchor, clamped)) {
		return clamped, false
	}
	lo, hi := 1, dist
	for lo < hi {
		mid := lo + (hi-lo)/2
		probe := dateFromEpochDays(anchorZ + step*mid)
		if e.unavailableRange(DateRangeOf(anchor, probe)) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return dateFromEpochDays(anchorZ + step*(lo-1)), true
}

func (e *RangeCalendarElement) scanContiguousCached(anchor, clamped Date, clampedOut bool, cache rangeScanCache, outputGen uint64) (Date, bool, rangeScanCache) {
	if !e.cacheMatches(cache, anchor, outputGen) {
		cache = rangeScanCache{
			anchor:    anchor,
			outputGen: outputGen,
			min:       e.min,
			max:       e.max,
			maxSpan:   e.maxSpan,
		}
	}
	anchorZ, clampedZ := anchor.epochDays(), clamped.epochDays()
	step := 1
	dir := &cache.fwd
	if clampedZ < anchorZ {
		step = -1
		dir = &cache.bwd
	}
	clampedDist := (clampedZ - anchorZ) * step
	if !dir.blockedAt.IsZero() {
		if !e.selectable(dir.blockedAt) {
			blockedDist := (dir.blockedAt.epochDays() - anchorZ) * step
			if clampedDist >= blockedDist {
				return dir.reached, true, cache
			}
			return clamped, clampedOut, cache
		}
		*dir = rangeScanDirCache{}
	}
	if !dir.reached.IsZero() {
		reachedDist := (dir.reached.epochDays() - anchorZ) * step
		if clampedDist <= reachedDist {
			return clamped, clampedOut, cache
		}
		if dir.capped {
			return dir.reached, true, cache
		}
		if e.maxSpan > 0 && reachedDist >= e.maxSpan-1 {
			return clamped, clampedOut, cache
		}
	}
	limit, blocked, nextDir := e.scanContiguousDir(anchor, clamped, clampedOut, *dir)
	*dir = nextDir
	return limit, blocked, cache
}

func (e *RangeCalendarElement) scanContiguousDir(anchor, clamped Date, clampedOut bool, dir rangeScanDirCache) (Date, bool, rangeScanDirCache) {
	anchorZ, clampedZ := anchor.epochDays(), clamped.epochDays()
	step := 1
	if clampedZ < anchorZ {
		step = -1
	}
	clampedDist := (clampedZ - anchorZ) * step
	maxSteps := clampedDist
	hasCycleCap := false
	if e.maxSpan > 0 {
		maxSteps = min(clampedDist, e.maxSpan-1)
	} else if clampedDist > gregorianCycleDays-1 {
		maxSteps = gregorianCycleDays - 1
		hasCycleCap = true
	}
	prev := anchor
	startStep := 1
	if !dir.reached.IsZero() {
		prev = dir.reached
		startStep = (dir.reached.epochDays()-anchorZ)*step + 1
	}
	d := prev.stepDay(step)
	for s := startStep; s <= maxSteps; s++ {
		if d.IsZero() || !e.selectable(d) {
			dir.reached = prev
			dir.blockedAt = d
			dir.capped = false
			return prev, true, dir
		}
		prev = d
		d = d.stepDay(step)
	}
	dir.reached = prev
	dir.blockedAt = Date{}
	dir.capped = hasCycleCap
	if hasCycleCap {
		return prev, true, dir
	}
	return clamped, clampedOut, dir
}

func (e *RangeCalendarElement) spanAllowed(r DateRange) bool {
	if !r.valid() {
		return false
	}
	days := r.Days()
	if e.minSpan > 0 && days < e.minSpan {
		return false
	}
	if e.maxSpan > 0 && days > e.maxSpan {
		return false
	}
	return true
}

func (e *RangeCalendarElement) lowerControl(b *builder, owner View, scope string, direction LayoutDirection, disabled bool) *DivElement {
	if b.formReadOnly() && !e.readOnly {
		local := *e
		local.readOnly = true
		e = &local
	}
	today := b.calendarToday(owner)
	w, th := b.w, b.th
	full := joinID(scope, e.id)
	direction = e.style.layoutDirection.resolve(direction)
	disabled = disabled || e.disabled

	root := &DivElement{base: e.base}
	root.Role(RoleGroup).Disabled(disabled)
	str := b.appStrings()
	if !root.hasLabel {
		root.Label(str.Calendar)
	}
	metrics := b.controlMetrics(&e.style)
	cellSize := metrics.calendarCellSize

	if e.id == "" {
		b.errorf("RangeCalendar needs an ID")
		return root
	}

	locale := w.app.locale
	if e.locale != nil {
		locale = *e.locale
	}
	if e.firstWeekday != nil {
		locale.FirstWeekday = e.firstWeekday
	}
	firstWeekday := locale.ResolvedFirstWeekday()
	dates := cldr.DateLocale(locale.RegionalFormat)

	storage := b.state(full)
	state, exists := storage.comp.(rangeCalendarState)
	reqMonths := e.requestedMonths()
	ext := e.value.normalized()
	oldDay := state.focusedDay
	oldViewMonth := state.viewMonth
	oldEffMonths := state.effMonths
	if oldEffMonths <= 0 {
		oldEffMonths = reqMonths
	}

	dirtyState := !exists
	if !exists || state.lastReqMonths != reqMonths {
		if e.popupAvailWidth > 0 {
			state.effMonths = fitRangeCalendarMonths(reqMonths, cellSize, e.popupAvailWidth)
		} else {
			state.effMonths = reqMonths
		}
		state.lastReqMonths = reqMonths
		if exists && !state.focusedDay.IsZero() {
			e.alignViewMonth(&state, state.focusedDay)
		}
		dirtyState = true
	}
	if state.effMonths <= 0 {
		state.effMonths = 1
		dirtyState = true
	}
	if clampedIdx := min(max(0, state.pickMonthIdx), state.effMonths-1); clampedIdx != state.pickMonthIdx {
		state.pickMonthIdx = clampedIdx
		dirtyState = true
	}

	if !exists || state.value != ext {
		state.value = ext
		state.clearAnchor()
		state.pickYear = false

		// Preserve current keyboard position when external value echoes a just-committed
		// endpoint inside the visible range, or when an existing calendar is cleared to zero.
		keepPosition := exists && (ext.IsZero() && e.fits(state.focusedDay) ||
			!ext.IsZero() &&
				(state.focusedDay == ext.Start || state.focusedDay == ext.End) &&
				e.fits(state.focusedDay) &&
				monthDiff(state.viewMonth, calendarMonth(state.focusedDay)) >= 0 &&
				monthDiff(state.viewMonth, calendarMonth(state.focusedDay)) < state.effMonths)
		if !keepPosition {
			target := ext.Start
			if !exists && !e.initialDay.IsZero() {
				target = e.initialDay
			}
			if target.IsZero() {
				target = today
			}
			if target.IsZero() {
				target = DateOf(1, time.January, 1)
			}
			state.focusedDay = e.entryDay(w, full, target)
			state.viewMonth = e.clampViewMonth(calendarMonth(state.focusedDay), state.effMonths)
		}
		dirtyState = true
	} else if !e.fits(state.focusedDay) {
		state.focusedDay = e.entryDay(w, full, state.focusedDay)
		e.alignViewMonth(&state, state.focusedDay)
		dirtyState = true
	}
	if (e.readOnly || disabled) && (!state.anchor.IsZero() || state.suppressHover) {
		state.clearAnchor()
		dirtyState = true
	}
	if disabled && state.pickYear {
		state.pickYear = false
		dirtyState = true
	}
	if !state.anchor.IsZero() && !verifyPureValue(w, "range calendar anchor:"+full, func() bool {
		return e.selectable(state.anchor)
	}) {
		state.clearAnchor()
		dirtyState = true
	}
	if state.viewMonth.IsZero() {
		state.viewMonth = e.clampViewMonth(calendarMonth(state.focusedDay), state.effMonths)
		dirtyState = true
	} else if clamped := e.clampViewMonth(state.viewMonth, state.effMonths); clamped != state.viewMonth {
		state.viewMonth = clamped
		dirtyState = true
	}
	if diff := monthDiff(state.viewMonth, calendarMonth(state.focusedDay)); diff < 0 || diff >= state.effMonths {
		if !e.alignViewMonth(&state, state.focusedDay) {
			if cand := e.entryDay(w, full, state.viewMonth); !cand.IsZero() {
				state.focusedDay = cand
			}
		}
		dirtyState = true
	}
	if dirtyState {
		storage.comp = state
	}

	oldFocusID := rangeCalendarDayID(full, oldViewMonth, oldEffMonths, oldDay)
	newFocusID := rangeCalendarDayID(full, state.viewMonth, state.effMonths, state.focusedDay)
	if !disabled && !oldDay.IsZero() && w.focus == oldFocusID && oldFocusID != newFocusID && e.fits(state.focusedDay) {
		w.setFocusID(newFocusID)
		b.focusMoved = true
	} else if !disabled && !exists && onOrIn(w.focus, full) && newFocusID != "" && w.focus != newFocusID {
		w.setFocusID(newFocusID)
		b.focusMoved = true
	}

	effMonths := state.effMonths
	def := &Style{}
	def.Column().Width(rangeCalendarWidth(effMonths, cellSize)).Padding(rangeCalendarPadding).Gap(6).
		AlignSelf(Start).Shrink(0).Background(th.Surface).TextColor(th.Text).Radius(metrics.radius).applyControlBodyDefaults(metrics.fontSize)
	root.defaults = def

	var explicitW float32
	if e.style.set[0]&sWidth != 0 && e.style.width.kind == lenPx {
		explicitW = e.style.width.v
	}
	b.rangeCalendars = append(b.rangeCalendars, rangeCalendarLayoutTask{
		storage:       storage,
		full:          full,
		reqMonths:     reqMonths,
		cellSize:      cellSize,
		explicitWidth: explicitW,
		min:           e.min,
		max:           e.max,
		inLayer:       b.layoutAnchor != nil,
	})

	canPrev := state.viewMonth.Compare(DateOf(1, time.January, 1)) > 0 &&
		(e.min.IsZero() || state.viewMonth.Compare(calendarMonth(e.min)) > 0)
	lastVisible := state.viewMonth.AddMonths(effMonths - 1)
	canNext := !lastVisible.IsZero() && !lastVisible.AddMonths(1).IsZero() &&
		(e.max.IsZero() || lastVisible.Compare(calendarMonth(e.max)) < 0)

	navStep := 1
	if e.pageByVisible {
		navStep = effMonths
	}
	navBtn := func(label, id string, icon IconName, enabled bool, delta int) *ButtonElement {
		return Button(id, "").Icon(icon).Label(label).Width(cellSize).Height(metrics.minHeight).Shrink(0).
			Disabled(!enabled).
			OnClick(func(cx *Cx) {
				st := storage.comp.(rangeCalendarState)
				nextView := st.viewMonth.AddMonths(delta)
				if delta < 0 && (nextView.IsZero() || (!e.min.IsZero() && nextView.Compare(calendarMonth(e.min)) < 0)) {
					nextView = calendarMonth(e.min)
					if nextView.IsZero() {
						nextView = DateOf(1, time.January, 1)
					}
				}
				if delta > 0 {
					maxStart := DateOf(lastDateYear, time.December, 1).AddMonths(-(effMonths - 1))
					if maxStart.IsZero() {
						maxStart = DateOf(1, time.January, 1)
					}
					if !e.max.IsZero() {
						maxBound := calendarMonth(e.max).AddMonths(-(effMonths - 1))
						if maxBound.IsZero() {
							maxBound = DateOf(1, time.January, 1)
						}
						if maxBound.Compare(maxStart) < 0 {
							maxStart = maxBound
						}
					}
					if nextView.IsZero() || nextView.Compare(maxStart) > 0 {
						nextView = maxStart
					}
				}
				nextView = e.clampViewMonth(nextView, effMonths)
				actualDelta := monthDiff(st.viewMonth, nextView)
				if actualDelta == 0 {
					return
				}
				nextDay := st.focusedDay.AddMonths(actualDelta)
				if nextDay.IsZero() {
					nextDay = nextView
				}
				nextDay = e.clamp(nextDay)
				st.viewMonth = nextView
				st.focusedDay = nextDay
				st.pickYear = false
				if !st.anchor.IsZero() {
					st.suppressHover = !cx.w.interact.inputCtx.hasTrigger
				}
				storage.comp = st
				if cx.w.focus == joinID(full, id) {
					stillCan := (delta < 0 && nextView.Compare(DateOf(1, time.January, 1)) > 0 && (e.min.IsZero() || nextView.Compare(calendarMonth(e.min)) > 0)) ||
						(delta > 0 && !nextView.AddMonths(effMonths).IsZero() && (e.max.IsZero() || nextView.AddMonths(effMonths-1).Compare(calendarMonth(e.max)) < 0))
					if !stillCan {
						cx.w.setFocus(rangeCalendarDayID(full, nextView, effMonths, nextDay), cx.w.focusVisible)
					}
				}
				cx.w.markDirty()
				if e.onVisibleMonth != nil {
					e.onVisibleMonth(cx, nextView)
				}
			})
	}

	headerRow := Div().Row().AlignItems(Center)
	headerRow.Child(navBtn(dates.PreviousMonth(), "previous", IconChevronBackward, canPrev, -navStep))
	for mIdx := range effMonths {
		m := state.viewMonth.AddMonths(mIdx)
		if m.IsZero() {
			break
		}
		if mIdx > 0 {
			headerRow.Child(Div().Width(cellSize*2 + rangeCalendarMonthGap).Shrink(0))
		}
		mTitle := formatCalendarDate(m, dates, cldr.MonthYear)
		mID := rangeCalendarTitleID(mIdx)
		idx := mIdx
		titleBtn := Button(mID, mTitle).Width(cellSize*5).Shrink(0).
			OnClick(func(cx *Cx) {
				st := storage.comp.(rangeCalendarState)
				if st.pickYear && st.pickMonthIdx == idx {
					e.closeYears(cx, storage, full)
					return
				}
				st.pickYear = true
				st.pickMonthIdx = idx
				storage.comp = st
				targetMonth := st.viewMonth.AddMonths(idx)
				if targetMonth.IsZero() {
					targetMonth = st.focusedDay
				}
				years := e.years(st, targetMonth)
				yID := joinID(full, calendarYearsID)
				cx.Focus(yID)
				cx.ScrollToIndex(yID, targetMonth.Year()-years.min, ScrollOptions{})
			}).lowerButtonMetrics(th, false, metrics)
		titleBtn.Expanded(state.pickYear && state.pickMonthIdx == idx)
		titleBtn.attrs().live = semanticLivePolite
		headerRow.Child(titleBtn)
	}
	headerRow.Child(navBtn(dates.NextMonth(), "next", IconChevronForward, canNext, navStep))
	root.Child(headerRow)

	if state.pickYear {
		pickIdx := min(max(0, state.pickMonthIdx), effMonths-1)
		refMonth := state.viewMonth.AddMonths(pickIdx)
		if refMonth.IsZero() {
			refMonth = state.focusedDay
		}
		years := e.years(state, refMonth)
		chooseYear := func(cx *Cx, year int) {
			st := storage.comp.(rangeCalendarState)
			idx := min(max(0, st.pickMonthIdx), effMonths-1)
			baseM := st.viewMonth.AddMonths(idx)
			if baseM.IsZero() {
				baseM = st.focusedDay
			}
			deltaMonths := (year - baseM.Year()) * 12
			nextFocused := e.clamp(addMonthsClamped(st.focusedDay, deltaMonths))
			desiredMonth := addMonthsClamped(baseM, deltaMonths)
			nextView := e.clampViewMonth(addMonthsClamped(desiredMonth, -idx), effMonths)
			if diff := monthDiff(nextView, calendarMonth(nextFocused)); diff < 0 || diff >= effMonths {
				if cand := e.clamp(nextView); !cand.IsZero() {
					nextFocused = cand
				}
			}
			beforeView := st.viewMonth
			st.viewMonth = nextView
			st.focusedDay = nextFocused
			st.pickYear = false
			st.pickMonthIdx = idx
			if !st.anchor.IsZero() {
				st.suppressHover = !cx.w.interact.inputCtx.hasTrigger
			}
			storage.comp = st
			cx.Focus(joinID(full, rangeCalendarTitleID(idx)))
			cx.w.markDirty()
			if nextView != beforeView && e.onVisibleMonth != nil {
				e.onVisibleMonth(cx, nextView)
			}
		}
		yList := calendarYearList(calendarYearsID, years, refMonth.Year(), cellSize, str.CalendarYears, chooseYear, func(cx *Cx) {
			e.closeYears(cx, storage, full)
		})
		root.Child(Div().Row().JustifyContent(Center).Child(yList.Width(cellSize * 7)))
		return root
	}

	if !state.anchor.IsZero() && state.suppressHover && !e.readOnly && !disabled {
		// One-shot wakeup while keyboard preview suppresses a stationary pointer.
		// updateHover runs before pointerMoved, and refreshHoverAfterCommit does
		// not emit pointerMoved, so paging under a still cursor stays suppressed.
		root.OnPointerMove(func(cx *Cx, _ PointerEvent) {
			st, ok := storage.comp.(rangeCalendarState)
			if ok && st.suppressHover {
				st.suppressHover = false
				storage.comp = st
				cx.w.markDirty()
			}
		})
	}

	// Compute active range / preview window once per build.
	var (
		hasWindow bool
		winLo     Date
		winHi     Date
		isPreview bool
		spanWarn  bool
	)
	if !state.anchor.IsZero() {
		isPreview = true
		target := state.anchor
		var hovered Date
		if !state.suppressHover && !e.readOnly && !disabled {
			hovered = hoveredRangeCalendarDay(w, full, effMonths)
		}
		if !hovered.IsZero() && e.fits(hovered) {
			target = hovered
		} else if w.focus != "" && onOrIn(w.focus, full) && e.fits(state.focusedDay) {
			target = state.focusedDay
		}
		type spanLimit struct {
			limit   Date
			blocked bool
			cache   rangeScanCache
		}
		outputGen := b.outputPeak(owner)
		res := verifyPureValue(w, "range calendar span:"+full, func() spanLimit {
			l, blocked, next := e.contiguousRangeWithCache(state.anchor, target, state.scanCache, outputGen, true)
			return spanLimit{limit: l, blocked: blocked, cache: next}
		})
		if res.cache != state.scanCache && !w.rechecking && !w.verifying() {
			state.scanCache = res.cache
			storage.comp = state
		}
		previewEnd := res.limit
		if e.allowNonContiguous && res.blocked {
			previewEnd = state.anchor
		}
		r := DateRangeOf(state.anchor, previewEnd)
		if !r.IsZero() {
			hasWindow = true
			winLo, winHi = r.Start, r.End
			spanWarn = !e.spanAllowed(r)
		}
	} else if !state.value.IsZero() {
		hasWindow = true
		winLo, winHi = state.value.Start, state.value.End
	}

	monthsRow := Div().Row().Gap(rangeCalendarMonthGap)
	for mIdx := range effMonths {
		m := state.viewMonth.AddMonths(mIdx)
		if m.IsZero() {
			break
		}
		gridID := rangeCalendarGridID(mIdx)
		mTitle := formatCalendarDate(m, dates, cldr.MonthYear)
		grid := Div().ID(gridID).Column().Role(RoleGrid).Label(mTitle).
			OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
				return e.dayKey(cx, storage, full, firstWeekday, ev)
			})
		grid.attrs().grid = &gridSemantics{rowCount: new(7), columnCount: new(7)}
		grid.Child(calendarWeekdayHeader(th, dates, firstWeekday, cellSize))
		offset := int((m.Weekday() - firstWeekday + 7) % 7)
		for week := range 6 {
			row := Div().Row().Role(RoleRow)
			rowIndex := new(week + 1)
			row.attrs().grid = &gridSemantics{rowIndex: rowIndex}
			for column := range 7 {
				day := m.AddDays(week*7 + column - offset)
				cell := e.dayCell(b, th, str, owner, full, gridID, direction, storage, dates, state, day, today, m, effMonths, cellSize, disabled, hasWindow, winLo, winHi, isPreview, spanWarn)
				cell.attrs().grid = &gridSemantics{rowIndex: rowIndex, columnIndex: new(column)}
				row.Child(cell)
			}
			grid.Child(row)
		}
		monthsRow.Child(grid)
	}
	root.Child(monthsRow)
	return root
}

func (e *RangeCalendarElement) dayCell(
	b *builder, th *Theme, str *Strings, owner View, full, gridID string,
	direction LayoutDirection, storage *elemState, dates cldr.DateData, state rangeCalendarState,
	day, today, month Date, effMonths int, size float32, disabled bool,
	hasWindow bool, winLo, winHi Date, isPreview, spanWarn bool,
) *DivElement {
	w := b.w
	cell := Div().Role(RoleGridCell).Size(size).Shrink(0).AlignItems(Center).JustifyContent(Center).
		Radius(pillRadius).TextColor(th.Text)
	if day.IsZero() || (effMonths > 1 && day.Month() != month.Month()) {
		return cell.Disabled(true).Label("")
	}

	iso := day.String()
	id := joinID(joinID(full, gridID), iso)
	outside := day.Month() != month.Month()
	inRange := !outside && hasWindow && day.Compare(winLo) >= 0 && day.Compare(winHi) <= 0
	rangeStart := inRange && day == winLo
	rangeEnd := inRange && day == winHi
	selected := (!isPreview && inRange) || (isPreview && !outside && day == state.anchor)

	dayState := RangeDayState{
		DayState: DayState{
			Selected:     selected,
			Focused:      w.focus == id && !disabled && e.fits(day),
			Today:        day == today,
			Disabled:     disabled || !e.fits(day),
			OutsideMonth: outside,
		},
		InRange:    inRange,
		RangeStart: rangeStart,
		RangeEnd:   rangeEnd,
		Preview:    isPreview && inRange,
	}
	if !dayState.Disabled && (e.unavailable != nil || e.unavailableRange != nil) {
		dayState.Unavailable = verifyPureValue(w, "range calendar unavailable:"+id, func() bool {
			return e.isDateUnavailable(day)
		})
	}

	cell.ID(iso).Value(iso).Label(formatCalendarDate(day, dates, cldr.FullDate)).
		Selected(dayState.Selected).Disabled(dayState.Disabled)
	cell.attrs().unavailable = dayState.Unavailable
	if day == state.focusedDay && !dayState.Disabled {
		cell.Focusable()
	}

	var desc string
	if dayState.Unavailable {
		desc = str.CalendarUnavailable
		if dayState.Today {
			desc += ", " + dates.Today()
		}
	} else if dayState.Today {
		desc = dates.Today()
	}
	if desc != "" {
		cell.Description(desc)
	}
	if dayState.Today && !rangeStart && !rangeEnd {
		cell.Border(1, th.Accent)
	}

	// Render continuous range band and circular endpoint cap with stable child IDs
	// so dynamic range changes never trigger anonymous-child warnings.
	if inRange {
		bandBg := th.Accent.WithAlpha(0.18)
		capBg := th.AccentFill
		if spanWarn {
			bandBg = th.Danger.WithAlpha(0.18)
			capBg = th.DangerFill
		} else if isPreview && !rangeStart && !rangeEnd {
			bandBg = th.Accent.WithAlpha(0.14)
		} else if isPreview && (rangeStart || rangeEnd) && day != state.anchor {
			capBg = th.AccentFill.WithAlpha(0.82)
		}
		switch {
		case rangeStart && rangeEnd:
			// Single-day range renders the endpoint cap directly on cell so HoverStyle/ActiveStyle stay visible.
		case rangeStart:
			cell.Child(Div().ID("band").Absolute().Top(0).Bottom(0).Width(size / 2).InsetEnd(0).Background(bandBg))
		case rangeEnd:
			cell.Child(Div().ID("band").Absolute().Top(0).Bottom(0).Width(size / 2).InsetStart(0).Background(bandBg))
		default:
			cell.Child(Div().ID("band").Absolute().Inset(0).Background(bandBg))
		}
		if rangeStart || rangeEnd {
			cell.Background(capBg)
		}
	}

	if rangeStart || rangeEnd {
		if spanWarn {
			cell.TextColor(th.DangerText)
		} else {
			cell.TextColor(th.AccentText)
		}
	} else if dayState.OutsideMonth || dayState.Disabled || dayState.Unavailable {
		cell.TextColor(th.TextMuted)
	}

	if !state.anchor.IsZero() && !state.suppressHover && !e.readOnly && !disabled && !dayState.Disabled {
		cell.flags |= divHoverFullFrame
	}
	if !dayState.Disabled && (dayState.Unavailable || !e.readOnly) {
		if !dayState.Unavailable {
			hover, active := th.SurfaceHover, th.SurfaceActive
			switch {
			case spanWarn && (rangeStart || rangeEnd):
				hover, active = th.DangerHover, th.DangerActive
			case spanWarn && inRange:
				hover, active = th.Danger.WithAlpha(0.28), th.Danger.WithAlpha(0.36)
			case rangeStart || rangeEnd:
				hover, active = th.AccentHover, th.AccentActive
			case inRange:
				hover, active = th.Accent.WithAlpha(0.28), th.Accent.WithAlpha(0.36)
			}
			cell.Cursor(CursorPointer).
				HoverStyle(func(s *Style) { s.Background(hover) }).
				ActiveStyle(func(s *Style) { s.Background(active) })
		}
		cell.OnClick(func(cx *Cx) {
			fromPointer := cx.w.interact.inputCtx.hasTrigger
			e.moveDay(cx, storage, full, day, true, !fromPointer)
			if !dayState.Unavailable && !e.readOnly {
				e.pickDay(cx, storage, full, day)
			}
		})
	}

	cell.presentational = true
	if e.dayContent == nil {
		return cell.Child(Text(strconv.Itoa(day.Day())).ID("label"))
	}
	cx := b.scopedCallbackContext(owner, id, direction, th, false)
	content := verifyValue(w, "range calendar day:"+id, func() Element {
		return e.dayContent(cx, day, dayState)
	})
	if content == nil || isNilElement(content) {
		return cell
	}
	return cell.Child(Div().ID("content").AlignItems(Center).JustifyContent(Center).localChild(content))
}

func (e *RangeCalendarElement) pickDay(cx *Cx, storage *elemState, full string, day Date) {
	if !e.selectable(day) {
		return
	}
	st := storage.comp.(rangeCalendarState)
	if st.anchor.IsZero() {
		st.anchor = day
		st.suppressHover = !(cx != nil && cx.w != nil && cx.w.interact.inputCtx.hasTrigger)
		st.scanCache = rangeScanCache{}
		storage.comp = st
		cx.w.markDirty()
		return
	}
	r := DateRangeOf(st.anchor, day)
	if !e.spanAllowed(r) || e.exceedsUnboundedScanCap(r) {
		return
	}
	if st.anchor != day || (!e.allowNonContiguous && e.unavailable != nil && e.unavailableRange != nil) {
		if _, blocked := e.contiguousRange(st.anchor, day); blocked {
			return
		}
	}
	st.clearAnchor()
	st.value = r
	storage.comp = st
	cx.w.markDirty()
	if e.onChange != nil {
		e.onChange(cx, r)
	}
}

func (e *RangeCalendarElement) moveDay(cx *Cx, storage *elemState, full string, next Date, focusDay, keyboard bool) {
	if !e.fits(next) {
		return
	}
	st := storage.comp.(rangeCalendarState)
	if keyboard {
		if !st.anchor.IsZero() {
			st.suppressHover = true
		}
	} else {
		st.suppressHover = false
	}
	st.focusedDay = next
	st.pickYear = false
	monthChanged := e.alignViewMonth(&st, next)
	newView := st.viewMonth
	storage.comp = st
	if focusDay {
		cx.w.setFocus(rangeCalendarDayID(full, st.viewMonth, max(1, st.effMonths), next), keyboard)
	}
	cx.w.markDirty()
	if monthChanged && e.onVisibleMonth != nil {
		e.onVisibleMonth(cx, newView)
	}
}

func (e *RangeCalendarElement) dayKey(cx *Cx, storage *elemState, full string, first time.Weekday, event KeyEvent) bool {
	st := storage.comp.(rangeCalendarState)
	day := st.focusedDay
	key := cx.LayoutDirection().logicalHorizontalKey(event.Key)
	if key == KeyPageUp || key == KeyPageDown {
		if event.Mods != 0 && event.Mods != ModShift {
			return false
		}
		step := 1
		if e.pageByVisible {
			step = max(1, st.effMonths)
		}
		if event.Mods == ModShift {
			step = 12
		}
		if key == KeyPageUp {
			step = -step
		}
		next := e.clamp(addMonthsClamped(day, step))
		if !next.IsZero() && next != day {
			e.moveDay(cx, storage, full, next, true, true)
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
		e.moveDay(cx, storage, full, e.clamp(next), true, true)
		return true
	case KeyEnter, KeySpace:
		n := cx.w.focusedNode()
		return n == nil || !n.pressable()
	default:
		return false
	}
	e.moveDay(cx, storage, full, day.AddDays(delta), true, true)
	return true
}

func (e *RangeCalendarElement) closeYears(cx *Cx, storage *elemState, full string) {
	st := storage.comp.(rangeCalendarState)
	idx := min(max(0, st.pickMonthIdx), max(0, st.effMonths-1))
	st.pickYear = false
	st.pickMonthIdx = idx
	if !st.anchor.IsZero() && cx != nil && cx.w != nil && cx.w.interact.inputCtx.hasTrigger {
		st.suppressHover = false
	}
	storage.comp = st
	cx.Focus(joinID(full, rangeCalendarTitleID(idx)))
	cx.w.markDirty()
}

// escapeRangeCalendar handles Escape inside a RangeCalendar before outer layer dismissal:
// closing the year picker first, or canceling an in-progress anchor selection.
func (w *windowRuntime) escapeRangeCalendar(n *node) bool {
	f := w.presented
	if f == nil {
		return false
	}
	tryNode := func(cur *node) (handled, isCalendar bool) {
		if cur.id == "" {
			return false, false
		}
		storage := w.states[cur.id]
		if storage == nil {
			return false, false
		}
		st, ok := storage.comp.(rangeCalendarState)
		if !ok {
			return false, false
		}
		if st.pickYear {
			idx := min(max(0, st.pickMonthIdx), max(0, st.effMonths-1))
			st.pickYear = false
			st.pickMonthIdx = idx
			storage.comp = st
			w.setFocus(joinID(cur.id, rangeCalendarTitleID(idx)), true)
			w.markDirty()
			return true, true
		}
		if !st.anchor.IsZero() {
			st.clearAnchor()
			storage.comp = st
			w.markDirty()
			return true, true
		}
		return false, true
	}
	for cur := n; cur != nil; cur = f.parent(cur) {
		handled, isCal := tryNode(cur)
		if handled {
			return true
		}
		if isCal {
			break
		}
	}
	if len(f.root.children) > 1 {
		for i := len(f.root.children) - 1; i >= 1; i-- {
			l := f.root.children[i]
			if l.isHidden() || l.layer == nil || l.layer.onDismiss == nil || l.layer.scrim || l.layer.noEscapeDismiss || f.blocked(l) {
				continue
			}
			if n == nil || f.contains(l, n) {
				layerHasCal := false
				var walk func(*node) bool
				walk = func(cur *node) bool {
					if cur.isHidden() {
						return false
					}
					handled, isCal := tryNode(cur)
					if isCal {
						layerHasCal = true
					}
					if handled {
						return true
					}
					for _, c := range cur.children {
						if walk(c) {
							return true
						}
					}
					return false
				}
				if walk(l) {
					return true
				}
				if layerHasCal {
					if parent := f.parent(l); parent != nil && parent.id != "" {
						if pStore := w.states[parent.id]; pStore != nil {
							if drSt, ok := pStore.comp.(dateRangeFieldState); ok && drSt.open && w.runDismiss(l) {
								if l.layer.usesPopoverFocus() && l.id != "" {
									w.markPopoverDismiss(l.id, popoverDismissEsc)
								}
								if drSt.openReturnFocus != "" {
									w.setFocus(drSt.openReturnFocus, true)
								}
								return true
							}
						}
					}
				}
			}
			break
		}
	}
	return false
}

func (b *builder) popupAvailableWidth() float32 {
	// Window-bounded fallback until ADR-087 native popup surfaces supply target display
	// work-area width (and Wayland xdg_popup.configure bounds).
	return b.layerBounds().Width
}

func (b *builder) measureRangeCalendars(final bool) {
	b.measureRangeCalendarsRange(0, final)
}

func (b *builder) measureRangeCalendarsRange(start int, final bool) {
	if start >= len(b.rangeCalendars) {
		return
	}
	for i := start; i < len(b.rangeCalendars); i++ {
		task := b.rangeCalendars[i]
		rc := task.node
		if rc == nil || rc.isHidden() || task.storage == nil {
			continue
		}
		st, ok := task.storage.comp.(rangeCalendarState)
		if !ok {
			continue
		}
		if st.relayoutGen != b.w.gen {
			st.relayoutGen = b.w.gen
			st.relayoutCnt = 0
		}
		var availW float32
		if task.inLayer {
			availW = b.popupAvailableWidth()
			// Account for enclosing Popover padding/border and any sibling preset rail.
			chrome := float32(28)
			if parent := task.parent; parent != nil {
				pLay := b.tree.Layout(parent.lid).Size
				siblingsW := float32(0)
				siblings := 0
				isRow := parent.style.direction == dirRow || parent.style.direction == dirRowReverse
				for _, c := range parent.children {
					if c.isHidden() || c.style.absolute {
						continue
					}
					siblings++
					if c != rc && isRow {
						siblingsW += b.tree.Layout(c.lid).Size.Width + c.style.margin[1] + c.style.margin[3]
					}
				}
				if pLay.Width > 0 && siblings > 1 && isRow {
					chrome += siblingsW + parent.style.gapX*float32(siblings-1)
				}
			}
			availW = max(0, availW-chrome)
			if task.explicitWidth > 0 && task.explicitWidth < availW {
				availW = task.explicitWidth
			}
			if rc.style.set[0]&sMaxW != 0 && rc.style.maxW.kind == lenPx && rc.style.maxW.v < availW {
				availW = max(0, rc.style.maxW.v)
			}
		} else {
			availW = rangeCalendarAvailWidth(b, rc, task.parent, task.explicitWidth)
		}
		fitMonths := fitRangeCalendarMonths(task.reqMonths, task.cellSize, availW)
		if fitMonths != st.effMonths && !final && st.relayoutCnt < 2 {
			oldEff := max(1, st.effMonths)
			oldFocus := rangeCalendarDayID(task.full, st.viewMonth, oldEff, st.focusedDay)
			st.effMonths = fitMonths
			st.pickMonthIdx = min(max(0, st.pickMonthIdx), max(0, fitMonths-1))
			st.relayoutCnt++
			if !st.focusedDay.IsZero() {
				diff := monthDiff(st.viewMonth, calendarMonth(st.focusedDay))
				if diff < 0 {
					st.viewMonth = clampRangeViewMonth(calendarMonth(st.focusedDay), task.min, task.max, fitMonths)
				} else if diff >= fitMonths {
					target := calendarMonth(st.focusedDay).AddMonths(-(fitMonths - 1))
					if target.IsZero() {
						target = DateOf(1, time.January, 1)
					}
					st.viewMonth = clampRangeViewMonth(target, task.min, task.max, fitMonths)
				}
			}
			st.viewMonth = clampRangeViewMonth(st.viewMonth, task.min, task.max, fitMonths)
			task.storage.comp = st
			if b.w.focus == oldFocus {
				newFocus := rangeCalendarDayID(task.full, st.viewMonth, fitMonths, st.focusedDay)
				if newFocus != "" && newFocus != oldFocus {
					b.w.setFocusID(newFocus)
					b.focusMoved = true
				}
			}
			b.relayout = true
		}
	}
}

func rangeCalendarAvailWidth(b *builder, rc, parent *node, explicitWidth float32) float32 {
	rcLay := b.tree.Layout(rc.lid).Size
	selfW := rcLay.Width
	if explicitWidth > 0 {
		return explicitWidth
	}
	var capW float32
	hasCap := false
	if rc.style.set[0]&sMaxW != 0 && rc.style.maxW.kind == lenPx {
		capW, hasCap = rc.style.maxW.v, true
	}
	if parent == nil {
		w := b.w.width - rc.style.margin[1] - rc.style.margin[3]
		if hasCap && capW < w {
			w = capW
		}
		return max(0, w)
	}
	if parent.style.direction == dirGrid || parent.style.overflowX == overflowScroll {
		if hasCap && capW < selfW {
			return max(0, capW)
		}
		return max(0, selfW)
	}
	pLay := b.tree.Layout(parent.lid).Size
	pInner := max(0, pLay.Width-parent.style.padding[1]-parent.style.padding[3]-parent.style.borderW[1]-parent.style.borderW[3])
	budget := pInner - rc.style.margin[1] - rc.style.margin[3]
	if parent.style.direction == dirRow || parent.style.direction == dirRowReverse {
		siblings := 0
		for _, c := range parent.children {
			if c.isHidden() || c.style.absolute {
				continue
			}
			siblings++
			if c == rc || isFlexSpacerNode(c, false) {
				continue
			}
			cLay := b.tree.Layout(c.lid).Size
			budget -= cLay.Width + c.style.margin[1] + c.style.margin[3]
		}
		if siblings > 1 {
			budget -= parent.style.gapX * float32(siblings-1)
		}
	}
	if hasCap && capW < budget {
		budget = capW
	}
	return max(0, budget)
}

func isFlexSpacerNode(n *node, vertical bool) bool {
	if n.role != RoleNone || len(n.children) != 0 || n.id != "" || n.style.grow <= 0 {
		return false
	}
	if vertical {
		return n.style.set[0]&sMinH == 0 && n.style.height.kind == lenAuto
	}
	return n.style.set[0]&sMinW == 0 && n.style.width.kind == lenAuto
}
