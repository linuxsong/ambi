package calendar

import (
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
	"github.com/linuxsong/ambi/widgets"
)

// TimeFieldElement edits a local clock time one segment at a time.
type TimeFieldElement struct {
	common        commonConfig
	value         TimeOfDay
	min           TimeOfDay
	max           TimeOfDay
	locale        *core.Locale
	hourCycle     core.HourCycle
	onChange      func(*core.Cx, TimeOfDay)
	onDraftChange func(*core.Cx, bool)
	label         string
	hasLabel      bool
	readOnly      bool
	disabled      bool
	invalid       bool
	showSeconds   bool
}

// TimeField creates a segmented time input initialized with value.
// Render the new value reported by OnChange. A zero value shows empty segments.
func TimeField(value TimeOfDay) *TimeFieldElement {
	return &TimeFieldElement{value: value}
}

// OnChange reports a valid time or a cleared field.
func (f *TimeFieldElement) OnChange(fn func(cx *core.Cx, value TimeOfDay)) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.onChange = fn
	return f
}

// OnDraftChange reports transitions in whether the visible draft differs from
// the committed value.
func (f *TimeFieldElement) OnDraftChange(fn func(cx *core.Cx, pending bool)) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.onDraftChange = fn
	return f
}

// ShowSeconds adds the seconds segment. Edits without that segment set seconds to zero.
func (f *TimeFieldElement) ShowSeconds(show bool) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.showSeconds = show
	return f
}

// HourCycle overrides the locale's clock convention.
func (f *TimeFieldElement) HourCycle(c core.HourCycle) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.hourCycle = c
	return f
}

// Min sets the earliest permitted time. Zero leaves the limit open.
// If Min is after Max, the allowed range is empty and all non-zero times are rejected.
func (f *TimeFieldElement) Min(t TimeOfDay) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.min = t
	return f
}

// Max sets the latest permitted time. Zero leaves the limit open.
// If Min is after Max, the allowed range is empty and all non-zero times are rejected.
func (f *TimeFieldElement) Max(t TimeOfDay) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.max = t
	return f
}

// Locale overrides the effective application locale for this field.
func (f *TimeFieldElement) Locale(l core.Locale) *TimeFieldElement {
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

// Label sets the semantic name of the field.
func (f *TimeFieldElement) Label(label string) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.label = label
	f.hasLabel = true
	return f
}

// ReadOnly keeps the segments selectable without allowing edits.
func (f *TimeFieldElement) ReadOnly(readOnly bool) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.readOnly = readOnly
	return f
}

// Disabled disables interaction with the field.
func (f *TimeFieldElement) Disabled(disabled bool) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.disabled = disabled
	return f
}

// Invalid marks the time field as having failed validation.
func (f *TimeFieldElement) Invalid(invalid bool) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.invalid = invalid
	return f
}

// Style appends custom styles onto the time field root.
func (f *TimeFieldElement) Style(styles ...core.Style) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.addStyles(styles)
	return f
}

// Paint attaches dynamic paint-only bindings onto the time field root.
func (f *TimeFieldElement) Paint(b core.PaintBindings) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setPaint(b)
	return f
}

// Ref binds r to the time field root node.
func (f *TimeFieldElement) Ref(r *core.Ref) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setRef(r)
	return f
}

// Private marks the time field root and segments as privacy-sensitive.
func (f *TimeFieldElement) Private() *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setPrivate()
	return f
}

// ID sets the explicit external node ID on the time field root.
func (f *TimeFieldElement) ID(id string) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setID(id)
	return f
}

// ScopeID establishes a descendant semantic path namespace on the time field shell.
func (f *TimeFieldElement) ScopeID(scope string) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setScopeID(scope)
	return f
}

// Key sets the explicit reconciliation key on the time field shell.
func (f *TimeFieldElement) Key(key string) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setKey(key)
	return f
}

// GlobalKey sets the cross-parent migration key on the time field shell.
func (f *TimeFieldElement) GlobalKey(key core.GlobalKey) *TimeFieldElement {
	if f == nil {
		return nil
	}
	f.common.setGlobalKey(key)
	return f
}

type timeFieldProps struct {
	common        commonConfig
	value         TimeOfDay
	min           TimeOfDay
	max           TimeOfDay
	locale        *core.Locale
	hourCycle     core.HourCycle
	onChange      func(*core.Cx, TimeOfDay)
	onDraftChange func(*core.Cx, bool)
	label         string
	hasLabel      bool
	readOnly      bool
	disabled      bool
	invalid       bool
	showSeconds   bool
}

// Element freezes the TimeField builder into an immutable core.Element.
func (f *TimeFieldElement) Element() core.Element {
	if f == nil {
		return nil
	}
	props := timeFieldProps{
		common:        f.common.freeze(),
		value:         f.value,
		min:           f.min,
		max:           f.max,
		locale:        f.locale,
		hourCycle:     f.hourCycle,
		onChange:      f.onChange,
		onDraftChange: f.onDraftChange,
		label:         f.label,
		hasLabel:      f.hasLabel,
		readOnly:      f.readOnly,
		disabled:      f.disabled,
		invalid:       f.invalid,
		showSeconds:   f.showSeconds,
	}
	return applyShellIdentity(core.Func(func(cx *core.Cx) core.Element {
		initialCfg := resolveTimeConfig(props, cx.Locale(), widgets.InheritedReadOnly(cx))
		return core.MountWith(props, func(ic *core.InitContext, src core.ReadSource[timeFieldProps]) *timeFieldComp {
			c := &timeFieldComp{props: src}
			c.engine = newSegmentEngine(c.adapter(), initialCfg)
			core.Effect(ic, c.reconcileEffect)
			return c
		})
	}), props.common.ident)
}

type timeFieldComp struct {
	props  core.ReadSource[timeFieldProps]
	engine segmentEngine
}

func resolveTimeConfig(p timeFieldProps, locale core.Locale, inheritedRO bool) segmentConfig {
	if p.locale != nil {
		locale = *p.locale
	}
	if p.hourCycle != core.HourCycleDefault {
		locale.HourCycle = p.hourCycle
	}
	twelve := locale.ResolvedHourCycle() == core.HourCycle12
	pattern := timePatternKind(twelve, p.showSeconds)
	dates := cldr.DateLocale(locale.RegionalFormat)
	mode := segmentAppliedMode{
		twelve:      twelve,
		showSeconds: p.showSeconds,
	}
	if twelve {
		mode.amText = dates.DayPeriod(false)
		mode.pmText = dates.DayPeriod(true)
	}
	return segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(pattern)),
		mode:     mode,
		readOnly: p.readOnly || inheritedRO,
		disabled: p.disabled,
		external: p.value.String(),
	}
}

func (c *timeFieldComp) resolveConfig(cx *core.Cx) segmentConfig {
	return resolveTimeConfig(c.props.Peek(), cx.Locale(), widgets.InheritedReadOnly(cx))
}

func timePatternKind(twelve, seconds bool) cldr.DatePattern {
	switch {
	case twelve && seconds:
		return cldr.Time12Seconds
	case twelve:
		return cldr.Time12
	case seconds:
		return cldr.Time24Seconds
	default:
		return cldr.Time24
	}
}

func (c *timeFieldComp) adapter() segmentAdapter {
	return segmentAdapter{
		fromISO:          timeFromISO,
		parsePaste:       parsePasteTime,
		partBounds:       timePartBounds,
		convertHourCycle: convertTimeHourCycle,
		convertSeconds:   convertTimeSeconds,
		evaluate:         c.evaluateTime,
		onCommit:         c.commitTime,
		onDraftChange:    c.notifyDraftChange,
		resolveConfig:    c.resolveConfig,
	}
}

func (c *timeFieldComp) reconcileEffect(cx *core.Cx) func() {
	p := c.props.Get(cx)
	locale := cx.Locale()
	inheritedRO := widgets.InheritedReadOnly(cx)
	cfg := resolveTimeConfig(p, locale, inheritedRO)
	c.engine.reconcileEffect(cx, cfg)
	return nil
}

func parsePasteTime(text string, mode segmentAppliedMode) (segmentDraft, bool) {
	t, err := ParseTimeOfDay(text)
	if err != nil {
		return segmentDraft{}, false
	}
	return timeSegments(t, mode.twelve), true
}

func (c *timeFieldComp) evaluateTime(cfg segmentConfig, state segmentFieldState, exposeIncomplete bool) evaluation {
	p := c.props.Peek()
	summary := inspectVisibleDraft(cfg, state, timePartBounds)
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
	clock := draftTimeOfDay(state.draft, cfg.mode.twelve, cfg.mode.showSeconds)
	if clock.IsZero() {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidOutOfRange}
	}
	if !cfg.mode.showSeconds {
		clock = TimeOf(clock.Hour(), clock.Minute(), 0)
	}
	if !p.min.IsZero() && !p.max.IsZero() && p.min.Compare(p.max) > 0 {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidInvertedRange}
	}
	if !allowsTime(clock, p.min, p.max) {
		return evaluation{outcome: outcomeInvalid, invalidReason: invalidOutOfRange}
	}
	return evaluation{outcome: outcomeValid, canonicalWire: clock.String()}
}

func (c *timeFieldComp) commitTime(cx *core.Cx, canonicalWire string) {
	p := c.props.Peek()
	if p.onChange == nil {
		return
	}
	var clock TimeOfDay
	if canonicalWire != "" {
		clock, _ = ParseTimeOfDay(canonicalWire)
	}
	p.onChange(cx, clock)
}

func (c *timeFieldComp) notifyDraftChange(cx *core.Cx, pending bool) {
	if fn := c.props.Peek().onDraftChange; fn != nil {
		fn(cx, pending)
	}
}

func (c *timeFieldComp) handleBlur(ecx *core.Cx) {
	c.engine.invalidateEnterRepeat()
	cfg := c.resolveConfig(ecx)
	if !c.engine.editable(cfg) {
		return
	}
	if c.engine.containsNode(cfg, ecx.FocusedNode()) {
		c.engine.blurToSegment(ecx, cfg)
		return
	}
	c.engine.settleBlur(ecx, cfg)
}

func (c *timeFieldComp) setWireValue(cx *core.Cx, value string) bool {
	p := c.props.Peek()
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
		ev := c.evaluateTime(cfg, next, false)
		c.engine.commitEvaluated(cx, cfg, cur, next, ev, false, true)
		return true
	}
	wantLen := len("15:04")
	if p.showSeconds {
		wantLen = len(time.TimeOnly)
	}
	if len(value) != wantLen {
		return false
	}
	clock, err := ParseTimeOfDay(value)
	if err != nil {
		return false
	}
	next.draft = timeSegments(clock, cfg.mode.twelve)
	ev := c.evaluateTime(cfg, next, false)
	if ev.outcome != outcomeValid {
		return false
	}
	c.engine.commitEvaluated(cx, cfg, cur, next, ev, false, true)
	return true
}

func timeInvalidReasonText(reason draftInvalidReason, str *stringSetData) string {
	switch reason {
	case invalidIncomplete:
		return str.timeDraftIncomplete
	case invalidOutOfRange, invalidInvertedRange:
		return str.calendarOutOfRange
	default:
		return ""
	}
}

func (c *timeFieldComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	locale := cx.Locale()
	fieldCtx := widgets.ReadFieldContext(cx)
	inheritedRO := widgets.InheritedReadOnly(cx)
	effectiveRO := inheritedRO || p.readOnly
	editable := !p.disabled && !effectiveRO
	cfg := resolveTimeConfig(p, locale, inheritedRO)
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
		onKeyDown: func(ecx *core.Cx, part cldr.DateField, ev core.KeyEvent) bool {
			return c.engine.keyDown(ecx, c.resolveConfig(ecx), part, ev)
		},
		onBlur:        c.handleBlur,
		resolveConfig: c.resolveConfig,
	})

	root := core.Div(children...).Disabled(p.disabled)
	applyRootVisual(root, rootStyle, p.common)

	rootSem := core.NewSemantics().
		Role(core.RoleTimeField).
		Value(timeWireValue(state.committed, p.showSeconds)).
		Invalid(invalid).
		ReadOnly(effectiveRO)
	if p.hasLabel {
		rootSem.Label(p.label)
	}
	if vt := formatFieldRootValueText(&c.engine, cfg, state, timeInvalidReasonText(state.invalidReason, str)); vt != "" {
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

func timeWireValue(committed string, showSeconds bool) string {
	if !showSeconds && len(committed) == len(time.TimeOnly) {
		return committed[:5]
	}
	return committed
}

func allowsTime(t, minTime, maxTime TimeOfDay) bool {
	if t.IsZero() {
		return true
	}
	if !minTime.IsZero() && t.Compare(minTime) < 0 {
		return false
	}
	return maxTime.IsZero() || t.Compare(maxTime) <= 0
}

func timePartBounds(part cldr.DateField, mode segmentAppliedMode) (lo, hi, digits int) {
	switch part {
	case cldr.Hour:
		if mode.twelve {
			return 1, 12, 2
		}
		return 0, 23, 2
	case cldr.Minute, cldr.Second:
		return 0, 59, 2
	case cldr.Period:
		return 1, 2, 1
	default:
		return 0, 0, 0
	}
}

func draftTimeOfDay(d segmentDraft, twelve, showSeconds bool) TimeOfDay {
	hour := d[cldr.Hour].number
	minute := d[cldr.Minute].number
	second := 0
	if showSeconds {
		second = d[cldr.Second].number
	}
	if twelve {
		period := d[cldr.Period].number
		if hour < 1 || hour > 12 || period < 1 || period > 2 {
			return TimeOfDay{}
		}
		hour = hour%12 + 12*(period-1)
	}
	return TimeOf(hour, minute, second)
}

func timeSegments(clock TimeOfDay, twelve bool) segmentDraft {
	var draft segmentDraft
	if clock.IsZero() {
		return draft
	}
	hour := clock.Hour()
	if twelve {
		h, period := twelveHour(hour)
		hour = h
		draft[cldr.Period] = period
	}
	draft.set(cldr.Hour, hour)
	draft.set(cldr.Minute, clock.Minute())
	draft.set(cldr.Second, clock.Second())
	return draft
}

func twelveHour(hour int) (int, segmentValue) {
	return (hour+11)%12 + 1, segmentValue{number: hour/12 + 1, set: true}
}

func timeFromISO(iso string, mode segmentAppliedMode) segmentDraft {
	if iso == "" {
		return segmentDraft{}
	}
	t, _ := ParseTimeOfDay(iso)
	return timeSegments(t, mode.twelve)
}

func convertTimeHourCycle(state segmentFieldState, cfg segmentConfig) segmentFieldState {
	if !cfg.mode.twelve {
		return convertTime12To24(state)
	}
	return convertTime24To12(state)
}

func convertTime12To24(state segmentFieldState) segmentFieldState {
	// Revoke any leading-zero fallback copy on Hour before inspecting set state.
	if isLeadingZeroFallback(state, cldr.Hour, 1, 2) {
		state.draft.clear(cldr.Hour)
	}
	hour := state.draft[cldr.Hour]
	period := state.draft[cldr.Period]
	switch {
	case period.set:
		if hour.set {
			state.draft.set(cldr.Hour, hour.number%12+12*(period.number-1))
			if state.activeBuf.part == cldr.Hour {
				state.activeBuf = activeBuffer{}
			}
		}
	case state.committed != "":
		if hour.set {
			committed, _ := ParseTimeOfDay(state.committed)
			periodNum := 1
			if committed.Hour() >= 12 {
				periodNum = 2
			}
			state.draft.set(cldr.Hour, hour.number%12+12*(periodNum-1))
			if state.activeBuf.part == cldr.Hour {
				state.activeBuf = activeBuffer{}
			}
		}
	default:
		state.draft.clear(cldr.Hour)
		if state.activeBuf.part == cldr.Hour {
			state.activeBuf = activeBuffer{}
		}
	}
	state.draft.clear(cldr.Period)
	if state.activeBuf.part == cldr.Period {
		state.activeBuf = activeBuffer{}
	}
	state.appliedMode.twelve = false
	return state
}

func convertTime24To12(state segmentFieldState) segmentFieldState {
	if hour := state.draft[cldr.Hour]; hour.set {
		h12, period := twelveHour(hour.number)
		state.draft.set(cldr.Hour, h12)
		state.draft[cldr.Period] = period
		if state.activeBuf.part == cldr.Hour || state.activeBuf.part == cldr.Period {
			state.activeBuf = activeBuffer{}
		}
	} else {
		state.draft.clear(cldr.Period)
		if state.activeBuf.part == cldr.Period {
			state.activeBuf = activeBuffer{}
		}
	}
	state.appliedMode.twelve = true
	return state
}

func convertTimeSeconds(state segmentFieldState, cfg segmentConfig) segmentFieldState {
	base := timeFromISO(state.committed, cfg.mode)
	state.draft[cldr.Second] = base[cldr.Second]
	if state.activeBuf.part == cldr.Second {
		state.activeBuf = activeBuffer{}
	}
	state.appliedMode.showSeconds = cfg.mode.showSeconds
	return state
}
