package calendar

import (
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

// TimeFieldElement edits a local clock time one segment at a time.
type TimeFieldElement struct {
	common      commonConfig
	value       TimeOfDay
	min         TimeOfDay
	max         TimeOfDay
	locale      *core.Locale
	hourCycle   core.HourCycle
	onChange    func(*core.Cx, TimeOfDay)
	label       string
	hasLabel    bool
	readOnly    bool
	disabled    bool
	invalid     bool
	showSeconds bool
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
	common      commonConfig
	value       TimeOfDay
	min         TimeOfDay
	max         TimeOfDay
	locale      *core.Locale
	hourCycle   core.HourCycle
	onChange    func(*core.Cx, TimeOfDay)
	label       string
	hasLabel    bool
	readOnly    bool
	disabled    bool
	invalid     bool
	showSeconds bool
}

// Element freezes the TimeField builder into an immutable core.Element.
func (f *TimeFieldElement) Element() core.Element {
	if f == nil {
		return nil
	}
	props := timeFieldProps{
		common:      f.common.freeze(),
		value:       f.value,
		min:         f.min,
		max:         f.max,
		locale:      f.locale,
		hourCycle:   f.hourCycle,
		onChange:    f.onChange,
		label:       f.label,
		hasLabel:    f.hasLabel,
		readOnly:    f.readOnly,
		disabled:    f.disabled,
		invalid:     f.invalid,
		showSeconds: f.showSeconds,
	}
	el := core.MountWith(props, func(ic *core.InitContext, src core.ReadSource[timeFieldProps]) *timeFieldComp {
		c := &timeFieldComp{props: src}
		c.engine = newSegmentEngine(c.adapter(), segmentConfig{
			external: props.value.String(),
		})
		core.Effect(ic, c.syncExternalEffect)
		return c
	})
	return applyShellIdentity(el, props.common.ident)
}

type timeFieldComp struct {
	props  core.ReadSource[timeFieldProps]
	engine segmentEngine
}

func (c *timeFieldComp) resolveConfig(p timeFieldProps, locale core.Locale) segmentConfig {
	if p.locale != nil {
		locale = *p.locale
	}
	if p.hourCycle != core.HourCycleDefault {
		locale.HourCycle = p.hourCycle
	}
	twelve := locale.ResolvedHourCycle() == core.HourCycle12
	pattern := timePatternKind(twelve, p.showSeconds)
	dates := cldr.DateLocale(locale.RegionalFormat)
	return segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(pattern)),
		twelve:   twelve,
		readOnly: p.readOnly,
		disabled: p.disabled,
		external: p.value.String(),
	}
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
		fromISO:     timeFromISO,
		parsePaste:  c.parsePasteTime,
		partBounds:  timePartBounds,
		convertMode: convertTimeMode,
		evaluate:    c.evaluateTime,
		canEdit: func() bool {
			p := c.props.Peek()
			return !p.readOnly && !p.disabled
		},
	}
}

func (c *timeFieldComp) syncExternalEffect(cx *core.Cx) func() {
	p := c.props.Get(cx)
	cfg := c.resolveConfig(p, cx.Locale())
	c.engine.syncExternal(cfg)
	return nil
}

func (c *timeFieldComp) parsePasteTime(text string, twelve bool) (segmentDraft, bool) {
	t, err := ParseTimeOfDay(text)
	if err != nil {
		return segmentDraft{}, false
	}
	return timeSegments(t, twelve), true
}

func (c *timeFieldComp) evaluateTime(cx *core.Cx, state segmentFieldState, count, needed int, blur bool) segmentFieldState {
	p := c.props.Peek()
	if count != 0 && count != needed || state.pendingPeriodPrefix() != "" {
		state.invalid = blur
		return state
	}
	var clock TimeOfDay
	if count != 0 {
		clock = draftTimeOfDay(state.draft, state.twelve, p.showSeconds)
		if clock.IsZero() {
			state.invalid = true
			return state
		}
	}
	next, ok := c.applyTime(cx, p, state, clock)
	if !ok {
		state.invalid = true
		return state
	}
	return next
}

func (c *timeFieldComp) applyTime(cx *core.Cx, p timeFieldProps, state segmentFieldState, clock TimeOfDay) (segmentFieldState, bool) {
	if p.readOnly || p.disabled {
		return state, false
	}
	if !clock.IsZero() && !p.showSeconds {
		clock = TimeOf(clock.Hour(), clock.Minute(), 0)
	}
	if !allowsTime(clock, p.min, p.max) {
		return state, false
	}
	before := state.committed
	state.draft = timeSegments(clock, state.twelve)
	state.typing = false
	state.invalid = false
	state.typed = ""
	state.committed = clock.String()
	if before != state.committed && p.onChange != nil {
		p.onChange(cx, clock)
	}
	return state, true
}

func (c *timeFieldComp) setWireValue(cx *core.Cx, cfg segmentConfig, value string) bool {
	p := c.props.Peek()
	if p.readOnly || p.disabled {
		return false
	}
	if value == "" {
		state := c.engine.currentState(cfg)
		next, ok := c.applyTime(cx, p, state, TimeOfDay{})
		if ok {
			c.engine.save(next)
		}
		return ok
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
	state := c.engine.currentState(cfg)
	next, ok := c.applyTime(cx, p, state, clock)
	if ok {
		c.engine.save(next)
	}
	return ok
}

func (c *timeFieldComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	cfg := c.resolveConfig(p, cx.Locale())
	rawState := c.engine.state.Get(cx)
	state := reconcileSegmentState(c.engine.baseState(rawState), true, cfg.external, cfg.twelve, c.adapter())
	th := cx.Theme()
	textScale := cx.TextScale()
	m := resolveControlMetrics(th, cx.ControlSize(), textScale)
	str := readStrings(cx)

	invalid := p.invalid || state.invalid
	borderColor := core.ColorBorder
	if invalid {
		borderColor = core.ColorDanger
	}
	rootStyle := core.NewStyle().
		Row().AlignItems(core.Center).Gap(1).PaddingX(4).
		MinHeight(m.minHeight).Radius(m.radius).
		Border(1, borderColor).
		Background(core.ColorSurface).TextColor(core.ColorText).
		FontSize(m.fontSize).
		AlignSelf(core.Start).
		FocusRing(core.FocusRingWithin).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) }).
		Build()

	children := make([]core.Element, 0, len(cfg.tokens))
	for _, tok := range cfg.tokens {
		if tok.Width == 0 {
			sep := core.WithSemantics(
				core.NewSemantics().Hidden(true).Build(),
				core.Div(core.Text(tok.Literal).Style(core.NewStyle().FontSize(m.fontSize).Build())),
			)
			children = append(children, sep)
			continue
		}
		children = append(children, c.buildSegment(th, p, cfg, state, m, textScale, str, tok))
	}

	root := core.Div(children...).Disabled(p.disabled)
	applyRootVisual(root, rootStyle, p.common)

	rootSem := core.NewSemantics().
		Role(core.RoleTimeField).
		Value(timeWireValue(state.committed, p.showSeconds)).
		Invalid(invalid).
		ReadOnly(p.readOnly)
	if p.hasLabel {
		rootSem.Label(p.label)
	}
	if state.committed != "" {
		rootSem.ValueText(formatSegmentDraft(cfg.dates, cfg.tokens, timeFromISO(state.committed, cfg.twelve)))
	}
	if !p.readOnly && !p.disabled {
		rootSem.OnSetValue(func(ecx *core.Cx, val string) bool {
			return c.setWireValue(ecx, cfg, val)
		})
	}
	return core.WithSemantics(rootSem.Build(), root)
}

func (c *timeFieldComp) buildSegment(
	th *core.Theme,
	p timeFieldProps,
	cfg segmentConfig,
	state segmentFieldState,
	m controlMetrics,
	textScale float32,
	str *stringSetData,
	tok dateformat.SegmentToken,
) core.Element {
	part := tok.Part
	lo, hi, digits := timePartBounds(part, cfg.twelve)
	width := segmentWidth(cfg.dates, tok, digits, m.fontSize, textScale)
	segHeightScale := max(float32(1), textScale)

	display := segmentDisplayText(cfg.dates, tok, state)
	textColor := core.ColorText
	if display == "" {
		display = strings.Repeat("–", max(2, tok.Width))
		textColor = core.ColorTextMuted
	}

	style := core.NewStyle().
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		Width(width).MinWidth(0).PaddingX(3).
		Height(roundControlPx((m.baseHeight-4)*segHeightScale)).
		Border(0, core.ColorBorder).
		Background(core.ColorSurface).
		TextColor(textColor).
		FontSize(m.fontSize).
		Radius(th.RadiusSmall).
		FocusRing(core.FocusRingNone).
		FocusFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSelection) }).
		Build()

	label := core.Text(display).Style(core.NewStyle().FontSize(m.fontSize).TextColor(textColor).Build())
	segDiv := core.Div(label).
		Style(style).
		Ref(c.engine.refs[part]).
		Focusable(!p.disabled).
		Disabled(p.disabled).
		OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			return c.engine.keyDown(ecx, cfg, part, ev)
		})
	if !p.readOnly && !p.disabled {
		segDiv.OnTextInput(func(ecx *core.Cx, text string) {
			c.engine.typeText(ecx, cfg, part, text)
		}).OnPaste(func(ecx *core.Cx, ev core.PasteEvent) bool {
			return c.engine.paste(ecx, cfg, ev.Text)
		}).OnBlur(func(ecx *core.Cx) {
			c.engine.blur(ecx, cfg)
		})
		if part == cldr.Period {
			segDiv.OnFocus(func(*core.Cx) {
				c.engine.focus(cfg, part)
			})
		}
	}
	if p.common.ident.id != "" {
		segDiv.ID(dateformat.SegmentNames[part])
	}
	if p.common.ident.private {
		segDiv.Private()
	}

	val := state.draft[part]
	sem := core.NewSemantics().
		Role(core.RoleSpinButton).
		Label(cfg.dates.FieldName(part)).
		Range(float64(lo), float64(hi)).
		ReadOnly(p.readOnly).
		PresentationalDescendants(true)
	if val.set {
		sem.Value(strconv.Itoa(val.number)).ValueText(segmentDisplayValue(cfg.dates, tok, val))
	} else {
		sem.ValueText(str.emptyDate)
	}
	if !p.readOnly && !p.disabled {
		sem.OnSetValue(func(ecx *core.Cx, raw string) bool {
			number, err := strconv.Atoi(raw)
			if err != nil {
				return false
			}
			return c.engine.setPart(ecx, cfg, part, number)
		}).OnIncrement(func(ecx *core.Cx) {
			c.engine.step(ecx, cfg, part, 1)
		}).OnDecrement(func(ecx *core.Cx) {
			c.engine.step(ecx, cfg, part, -1)
		})
	}
	seg := core.WithSemantics(sem.Build(), segDiv)
	if p.common.ident.id != "" {
		return core.WithScopeID(p.common.ident.id, seg)
	}
	return seg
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

func timePartBounds(part cldr.DateField, twelve bool) (lo, hi, digits int) {
	switch part {
	case cldr.Hour:
		if twelve {
			return 1, 12, 2
		}
		return 0, 23, 2
	case cldr.Period:
		return 1, 2, 1
	default: // minute, second
		return 0, 59, 2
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

func timeFromISO(iso string, twelve bool) segmentDraft {
	if iso == "" {
		return segmentDraft{}
	}
	t, _ := ParseTimeOfDay(iso)
	return timeSegments(t, twelve)
}

func convertTimeMode(state segmentFieldState, nextTwelve bool) segmentFieldState {
	var committed TimeOfDay
	if state.committed != "" {
		committed, _ = ParseTimeOfDay(state.committed)
	}
	if state.draft == timeSegments(committed, state.twelve) {
		state.draft = timeSegments(committed, nextTwelve)
	} else if hour := state.draft[cldr.Hour]; hour.set {
		if nextTwelve {
			h, period := twelveHour(hour.number)
			state.draft.set(cldr.Hour, h)
			state.draft[cldr.Period] = period
		} else if period := state.draft[cldr.Period]; period.set {
			state.draft.set(cldr.Hour, hour.number%12+12*(period.number-1))
		}
	}
	if !nextTwelve {
		state.draft[cldr.Period] = segmentValue{}
	}
	state.twelve = nextTwelve
	state.typing = false
	state.typed = ""
	return state
}
