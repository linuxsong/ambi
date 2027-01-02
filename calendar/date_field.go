package calendar

import (
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/calendar/internal/gregorian"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
	"github.com/linuxsong/ambi/widgets"
)

// DateFieldElement edits a proleptic Gregorian calendar date one segment at a
// time with an optional non-modal calendar popover.
type DateFieldElement struct {
	common         commonConfig
	value          Date
	min            Date
	max            Date
	unavailable    func(Date) bool
	locale         *core.Locale
	firstWeekday   *time.Weekday
	onChange       func(*core.Cx, Date)
	onDraftChange  func(*core.Cx, bool)
	label          string
	hasLabel       bool
	readOnly       bool
	disabled       bool
	invalid        bool
	calendarButton bool
}

// DateField creates a segmented date input initialized with value.
// Render the new value reported by OnChange. A zero value shows empty segments.
func DateField(value Date) *DateFieldElement {
	return &DateFieldElement{
		value:          value,
		calendarButton: true,
	}
}

// OnChange reports a valid date or a cleared field.
func (f *DateFieldElement) OnChange(fn func(cx *core.Cx, value Date)) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.onChange = fn
	return f
}

// OnDraftChange reports transitions in whether the visible draft differs from
// the committed value.
func (f *DateFieldElement) OnDraftChange(fn func(cx *core.Cx, pending bool)) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.onDraftChange = fn
	return f
}

// CalendarButton controls whether the trailing calendar trigger button is
// rendered (default true). Hiding the button does not disable Alt+Down.
func (f *DateFieldElement) CalendarButton(show bool) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.calendarButton = show
	return f
}

// Min sets the earliest permitted date. Zero leaves the lower bound open.
// If Min is after Max, all non-zero dates are rejected while clearing remains allowed.
func (f *DateFieldElement) Min(d Date) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.min = d
	return f
}

// Max sets the latest permitted date. Zero leaves the upper bound open.
// If Min is after Max, all non-zero dates are rejected while clearing remains allowed.
func (f *DateFieldElement) Max(d Date) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.max = d
	return f
}

// Unavailable marks otherwise in-range dates as unselectable.
func (f *DateFieldElement) Unavailable(fn func(Date) bool) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.unavailable = fn
	return f
}

// Locale overrides the effective application locale for this field.
func (f *DateFieldElement) Locale(l core.Locale) *DateFieldElement {
	if f == nil {
		return nil
	}
	cp := l
	cp.Languages = append([]string(nil), l.Languages...)
	if l.FirstWeekday != nil {
		wd := *l.FirstWeekday
		cp.FirstWeekday = &wd
	}
	f.locale = &cp
	return f
}

// FirstWeekday overrides the locale's first day of the week in the calendar
// popover. Invalid weekday values clear the override and fall back to CLDR.
func (f *DateFieldElement) FirstWeekday(day time.Weekday) *DateFieldElement {
	if f == nil {
		return nil
	}
	if day < time.Sunday || day > time.Saturday {
		f.firstWeekday = nil
		return f
	}
	wd := day
	f.firstWeekday = &wd
	return f
}

// Label sets the semantic name of the field.
func (f *DateFieldElement) Label(label string) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.label = label
	f.hasLabel = true
	return f
}

// ReadOnly keeps the segments selectable without allowing edits.
func (f *DateFieldElement) ReadOnly(readOnly bool) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.readOnly = readOnly
	return f
}

// Disabled disables physical interaction with the field.
func (f *DateFieldElement) Disabled(disabled bool) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.disabled = disabled
	return f
}

// Invalid marks the date field as having failed validation.
func (f *DateFieldElement) Invalid(invalid bool) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.invalid = invalid
	return f
}

// Style appends custom styles onto the date field root.
func (f *DateFieldElement) Style(styles ...core.Style) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.addStyles(styles)
	return f
}

// Paint attaches dynamic paint-only bindings onto the date field root.
func (f *DateFieldElement) Paint(b core.PaintBindings) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setPaint(b)
	return f
}

// Ref binds r to the date field root node.
func (f *DateFieldElement) Ref(r *core.Ref) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setRef(r)
	return f
}

// Private marks the date field root, segments, and popup content as privacy-sensitive.
func (f *DateFieldElement) Private() *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setPrivate()
	return f
}

// ID sets the explicit external node ID on the date field root.
func (f *DateFieldElement) ID(id string) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setID(id)
	return f
}

// ScopeID establishes a descendant semantic path namespace on the date field shell.
func (f *DateFieldElement) ScopeID(scope string) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setScopeID(scope)
	return f
}

// Key sets the explicit reconciliation key on the date field shell.
func (f *DateFieldElement) Key(key string) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setKey(key)
	return f
}

// GlobalKey sets the cross-parent migration key on the date field shell.
func (f *DateFieldElement) GlobalKey(key core.GlobalKey) *DateFieldElement {
	if f == nil {
		return nil
	}
	f.common.setGlobalKey(key)
	return f
}

type dateFieldProps struct {
	common         commonConfig
	value          Date
	min            Date
	max            Date
	unavailable    func(Date) bool
	locale         *core.Locale
	firstWeekday   *time.Weekday
	onChange       func(*core.Cx, Date)
	onDraftChange  func(*core.Cx, bool)
	label          string
	hasLabel       bool
	readOnly       bool
	disabled       bool
	invalid        bool
	calendarButton bool
}

// Element freezes the DateField builder into an immutable core.Element.
func (f *DateFieldElement) Element() core.Element {
	if f == nil {
		return nil
	}
	props := dateFieldProps{
		common:         f.common.freeze(),
		value:          f.value,
		min:            f.min,
		max:            f.max,
		unavailable:    f.unavailable,
		locale:         f.locale,
		firstWeekday:   f.firstWeekday,
		onChange:       f.onChange,
		onDraftChange:  f.onDraftChange,
		label:          f.label,
		hasLabel:       f.hasLabel,
		readOnly:       f.readOnly,
		disabled:       f.disabled,
		invalid:        f.invalid,
		calendarButton: f.calendarButton,
	}
	return applyShellIdentity(core.Func(func(cx *core.Cx) core.Element {
		initialCfg := resolveDateConfig(props, cx.Locale(), widgets.InheritedReadOnly(cx))
		return core.MountWith(props, func(ic *core.InitContext, src core.ReadSource[dateFieldProps]) *dateFieldComp {
			c := &dateFieldComp{
				props:             src,
				open:              core.NewState(false),
				fieldAnchorRef:    core.NewRef(),
				calendarButtonRef: core.NewRef(),
			}
			c.engine = newSegmentEngine(c.adapter(), initialCfg)
			core.Effect(ic, c.reconcileEffect)
			return c
		})
	}), props.common.ident)
}

type dateFieldComp struct {
	props               core.ReadSource[dateFieldProps]
	engine              segmentEngine
	open                *core.State[bool]
	fieldAnchorRef      *core.Ref
	calendarButtonRef   *core.Ref
	actualOpenSourceRef *core.Ref
}

func resolveDateConfig(p dateFieldProps, locale core.Locale, inheritedRO bool) segmentConfig {
	if p.locale != nil {
		locale = *p.locale
	}
	dates := cldr.DateLocale(locale.RegionalFormat)
	return segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(cldr.NumericDate)),
		readOnly: p.readOnly || inheritedRO,
		disabled: p.disabled,
		external: p.value.String(),
	}
}

func (c *dateFieldComp) resolveConfig(cx *core.Cx) segmentConfig {
	return resolveDateConfig(c.props.Peek(), cx.Locale(), widgets.InheritedReadOnly(cx))
}

func (c *dateFieldComp) adapter() segmentAdapter {
	return segmentAdapter{
		fromISO:            dateFromISO,
		parsePaste:         parsePasteDate,
		partBounds:         datePartBounds,
		evaluate:           c.evaluateDate,
		onCommit:           c.commitDate,
		onDraftChange:      c.notifyDraftChange,
		onBeforeAcceptEdit: c.closePopup,
		resolveConfig:      c.resolveConfig,
	}
}

func (c *dateFieldComp) reconcileEffect(cx *core.Cx) func() {
	p := c.props.Get(cx)
	locale := cx.Locale()
	inheritedRO := widgets.InheritedReadOnly(cx)
	cfg := resolveDateConfig(p, locale, inheritedRO)
	c.engine.reconcileEffect(cx, cfg)
	if !c.engine.editable(cfg) && c.open.Peek() {
		c.open.Set(false)
	}
	return nil
}

func parsePasteDate(text string, _ segmentAppliedMode) (segmentDraft, bool) {
	if len(text) != len(time.DateOnly) {
		return segmentDraft{}, false
	}
	d, err := ParseDate(text)
	if err != nil || d.IsZero() {
		return segmentDraft{}, false
	}
	return dateSegments(d), true
}

func (c *dateFieldComp) evaluateDate(cfg segmentConfig, state segmentFieldState, exposeIncomplete bool) evaluation {
	p := c.props.Peek()
	return evaluateDateDraft(cfg, state, p.min, p.max, p.unavailable, exposeIncomplete)
}

func evaluateDateDraft(
	cfg segmentConfig,
	state segmentFieldState,
	minDate Date,
	maxDate Date,
	unavailable func(Date) bool,
	exposeIncomplete bool,
) evaluation {
	summary := inspectVisibleDraft(cfg, state, datePartBounds)
	if summary.setCount == 0 && !summary.anyUnresolved {
		return evaluation{outcome: outcomeEmpty}
	}
	if summary.fullWidthOutOfRange {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidOutOfRange}
	}
	if summary.anyUnresolved || summary.setCount != summary.needed {
		reason := invalidNone
		if exposeIncomplete {
			reason = invalidIncomplete
		}
		return evaluation{outcome: outcomeIncomplete, invalidReason: reason}
	}
	y := state.draft[cldr.Year].number
	m := state.draft[cldr.Month].number
	d := state.draft[cldr.Day].number
	if y < 1 || y > gregorian.LastDateYear || m < 1 || m > 12 {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidDate}
	}
	if d < 1 || d > int(gregorian.DaysInMonth(y, uint8(m))) {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidDate}
	}
	day := DateOf(y, time.Month(m), d)
	if day.IsZero() || day.Year() != y || int(day.Month()) != m || day.Day() != d {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidDate}
	}
	if calendarInvertedBounds(minDate, maxDate) {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidInvertedRange}
	}
	if !calendarFitsDay(day, minDate, maxDate) {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidOutOfRange}
	}
	if unavailable != nil && unavailable(day) {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidUnavailable}
	}
	return evaluation{outcome: outcomeValid, canonicalWire: day.String()}
}

func (c *dateFieldComp) commitDate(cx *core.Cx, canonicalWire string) {
	p := c.props.Peek()
	if p.onChange == nil {
		return
	}
	var day Date
	if canonicalWire != "" {
		day, _ = ParseDate(canonicalWire)
	}
	p.onChange(cx, day)
}

func (c *dateFieldComp) notifyDraftChange(cx *core.Cx, pending bool) {
	if fn := c.props.Peek().onDraftChange; fn != nil {
		fn(cx, pending)
	}
}

func (c *dateFieldComp) setWireValue(cx *core.Cx, value string) bool {
	cfg := c.resolveConfig(cx)
	if !c.engine.editable(cfg) {
		return false
	}
	cur := c.engine.currentState(cfg)
	next := cur
	next.activeBuf = activeBuffer{}
	next.invalidReason = invalidNone
	if value == "" {
		next.draft = segmentDraft{}
		ev := c.evaluateDate(cfg, next, false)
		c.engine.commitEvaluated(cx, cfg, cur, next, ev, true, true)
		return true
	}
	if len(value) != len(time.DateOnly) {
		return false
	}
	parsed, err := ParseDate(value)
	if err != nil || parsed.IsZero() {
		return false
	}
	next.draft = dateSegments(parsed)
	ev := c.evaluateDate(cfg, next, false)
	if ev.outcome != outcomeValid {
		return false
	}
	c.engine.commitEvaluated(cx, cfg, cur, next, ev, true, true)
	return true
}

func dateInvalidReasonText(reason draftInvalidReason, state segmentFieldState, dates cldr.DateData, str *stringSetData) string {
	switch reason {
	case invalidIncomplete:
		return str.dateDraftIncomplete
	case invalidDate:
		y := state.draft[cldr.Year]
		m := state.draft[cldr.Month]
		d := state.draft[cldr.Day]
		if y.set && m.set && d.set &&
			y.number >= 1 && y.number <= gregorian.LastDateYear &&
			m.number >= 1 && m.number <= 12 {
			monthStart := DateOf(y.number, time.Month(m.number), 1)
			monthYear := dateformat.FormatDate(monthStart.Year(), monthStart.Month(), 1, monthStart.Weekday(), dates, cldr.MonthYear)
			text := strings.ReplaceAll(str.dateInvalidDay, "{monthYear}", monthYear)
			return strings.ReplaceAll(text, "{day}", strconv.Itoa(d.number))
		}
		return str.calendarOutOfRange
	case invalidOutOfRange:
		return str.calendarOutOfRange
	case invalidInvertedRange:
		return str.calendarNoSelectableDates
	case invalidUnavailable:
		return str.calendarUnavailable
	default:
		return ""
	}
}

func (c *dateFieldComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	locale := cx.Locale()
	fieldCtx := widgets.ReadFieldContext(cx)
	inheritedRO := widgets.InheritedReadOnly(cx)
	effectiveRO := inheritedRO || p.readOnly
	editable := !p.disabled && !effectiveRO
	expanded := c.open.Get(cx) && editable
	cfg := resolveDateConfig(p, locale, inheritedRO)
	rawState := c.engine.state.Get(cx)
	state := c.engine.reconcileConfig(rawState, cfg)
	th := cx.Theme()
	textScale := cx.TextScale()
	m := resolveControlMetrics(th, cx.ControlSize(), textScale)
	str := readStrings(cx)

	invalid := p.invalid || fieldCtx.Invalid || state.invalidReason != invalidNone
	rootStyle := segmentFieldRootStyle(m, invalid)
	children := buildSegmentElements(segmentViewSpec{
		engine:      &c.engine,
		cfg:         cfg,
		state:       state,
		metrics:     m,
		theme:       th,
		textScale:   textScale,
		strings:     str,
		ident:       p.common.ident,
		effectiveRO: effectiveRO,
		disabled:    p.disabled,
		onKeyDown:   c.handleSegmentKeyDown,
		onBlur: func(ecx *core.Cx) {
			c.handleFieldBlur(ecx, false)
		},
		resolveConfig: c.resolveConfig,
	})
	if p.calendarButton {
		children = append(children, c.buildCalendarButton(p, m, textScale, th, str, effectiveRO, editable, expanded))
	}

	anchorRef := c.anchorRefFor(p)
	rootCommon := p.common
	rootCommon.ident.ref = nil
	root := core.Div(children...).Disabled(p.disabled).Ref(anchorRef)
	applyRootVisual(root, rootStyle, rootCommon)
	if pop := c.buildCalendarPopover(p, state, anchorRef, str, expanded); pop != nil {
		root.Child(pop)
	}

	rootSem := core.NewSemantics().
		Role(core.RoleDateField).
		Value(state.committed).
		Invalid(invalid).
		ReadOnly(effectiveRO)
	if p.hasLabel {
		rootSem.Label(p.label)
	}
	reasonText := dateInvalidReasonText(state.invalidReason, state, cfg.dates, str)
	if vt := formatFieldRootValueText(&c.engine, cfg, state, reasonText); vt != "" {
		rootSem.ValueText(vt)
	}
	if editable {
		rootSem.OnSetValue(func(ecx *core.Cx, val string) bool {
			return c.setWireValue(ecx, val)
		})
	}
	fieldCtx.ApplyTo(rootSem, p.hasLabel)
	return core.WithSemantics(rootSem.Build(), root)
}

func datePartBounds(part cldr.DateField, _ segmentAppliedMode) (lo, hi, digits int) {
	switch part {
	case cldr.Year:
		return 1, gregorian.LastDateYear, 4
	case cldr.Month:
		return 1, 12, 2
	case cldr.Day:
		return 1, 31, 2
	default:
		return 0, 0, 0
	}
}

func dateSegments(day Date) segmentDraft {
	var draft segmentDraft
	if day.IsZero() {
		return draft
	}
	draft.set(cldr.Year, day.Year())
	draft.set(cldr.Month, int(day.Month()))
	draft.set(cldr.Day, day.Day())
	return draft
}

func dateFromISO(iso string, _ segmentAppliedMode) segmentDraft {
	if iso == "" {
		return segmentDraft{}
	}
	d, err := ParseDate(iso)
	if err != nil || d.IsZero() {
		return segmentDraft{}
	}
	return dateSegments(d)
}
