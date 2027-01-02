package widgets

import (
	"math"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

// NumberFieldElement configures a controlled locale-aware numeric input with
// keyboard and pointer steppers and SpinButton semantics.
type NumberFieldElement struct {
	input     textInputConfig
	value     float64
	minVal    float64
	maxVal    float64
	step      float64
	precision int
	onChange  func(*core.Cx, float64)
	locale    *core.Locale
}

// NumberField returns a controlled numeric input displaying value.
// Input accepts locale formatting and falls back to machine decimal format;
// semantic Value and set_value use machine format.
func NumberField(value float64) *NumberFieldElement {
	return &NumberFieldElement{
		value:     value,
		minVal:    math.Inf(-1),
		maxVal:    math.Inf(1),
		step:      1,
		precision: -1,
	}
}

// State selects an external text state; nil restores the mount-owned internal state.
func (e *NumberFieldElement) State(state *core.TextFieldState) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.externalState = state
	return e
}

// Label sets the explicit accessible label, including an explicitly empty label.
func (e *NumberFieldElement) Label(label string) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.label = label
	e.input.hasLabel = true
	return e
}

// Disabled disables interaction and removes the input from focus order.
func (e *NumberFieldElement) Disabled(disabled bool) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.disabled = disabled
	return e
}

// ReadOnly preserves focus, selection, copying, and scrolling while hiding steppers and blocking edits.
func (e *NumberFieldElement) ReadOnly(readOnly bool) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.readOnly = readOnly
	return e
}

// Invalid marks the input as having failed validation.
func (e *NumberFieldElement) Invalid(invalid bool) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.invalid = invalid
	return e
}

// InputFilter sets the filter applied to user text edits.
func (e *NumberFieldElement) InputFilter(filter core.InputFilter) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.inputFilter = filter
	return e
}

// OnChange sets the callback invoked when a numeric value commits or steps to a different number.
func (e *NumberFieldElement) OnChange(fn func(*core.Cx, float64)) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.onChange = fn
	return e
}

// OnSelectionChange sets the selection callback.
func (e *NumberFieldElement) OnSelectionChange(fn func(*core.Cx, core.TextSelection)) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSelectionChange = fn
	return e
}

// OnEditEnd sets the focus-session completion callback.
func (e *NumberFieldElement) OnEditEnd(fn func(*core.Cx, core.EditEndEvent)) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.onEditEnd = fn
	return e
}

// OnPaste sets the paste interceptor.
func (e *NumberFieldElement) OnPaste(fn func(*core.Cx, core.PasteEvent) bool) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.onPaste = fn
	return e
}

// OnSubmit sets the Enter callback, invoked after numeric commit.
func (e *NumberFieldElement) OnSubmit(fn func(*core.Cx)) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSubmit = fn
	return e
}

// Action dispatches call after OnSubmit.
func (e *NumberFieldElement) Action(call core.ActionCall) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.action = call
	return e
}

// ScrollController attaches a controller to the input's horizontal scrolling.
func (e *NumberFieldElement) ScrollController(controller *core.ScrollController) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollController = controller
	return e
}

// OnScroll sets the scroll notification callback.
func (e *NumberFieldElement) OnScroll(fn func(*core.Cx, core.ScrollInfo)) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.onScroll = fn
	return e
}

// ScrollChain sets boundary scroll propagation behavior.
func (e *NumberFieldElement) ScrollChain(behavior core.ScrollChainBehavior) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollChain = behavior
	return e
}

// Min sets the inclusive lower bound (default -Inf). NaN is ignored.
func (e *NumberFieldElement) Min(minVal float64) *NumberFieldElement {
	if e == nil || math.IsNaN(minVal) {
		return e
	}
	e.minVal = minVal
	return e
}

// Max sets the inclusive upper bound (default +Inf). NaN is ignored.
func (e *NumberFieldElement) Max(maxVal float64) *NumberFieldElement {
	if e == nil || math.IsNaN(maxVal) {
		return e
	}
	e.maxVal = maxVal
	return e
}

// Step sets the positive finite step increment (default 1). Non-positive or non-finite values are ignored.
func (e *NumberFieldElement) Step(step float64) *NumberFieldElement {
	if e == nil || !isFinite64(step) || step <= 0 {
		return e
	}
	e.step = step
	return e
}

// Precision sets the number of fractional digits displayed and rounded to
// (default -1 for automatic precision; values < 0 normalize to -1 and > 100 clamp to 100).
func (e *NumberFieldElement) Precision(digits int) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.precision = clampNumberPrecision(digits)
	return e
}

// Locale overrides the locale used for numeric formatting and parsing (default inherits Cx.Locale).
func (e *NumberFieldElement) Locale(locale core.Locale) *NumberFieldElement {
	if e == nil {
		return nil
	}
	cp := cloneLocale(locale)
	e.locale = &cp
	return e
}

// Style appends custom styles onto the input root.
func (e *NumberFieldElement) Style(styles ...core.Style) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the input root.
func (e *NumberFieldElement) Paint(bindings core.PaintBindings) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPaint(bindings)
	return e
}

// Ref binds ref to the input root node.
func (e *NumberFieldElement) Ref(ref *core.Ref) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setRef(ref)
	return e
}

// Private marks the input root as privacy-sensitive.
func (e *NumberFieldElement) Private() *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the input root.
func (e *NumberFieldElement) ID(id string) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the input shell.
func (e *NumberFieldElement) ScopeID(scope string) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the input shell.
func (e *NumberFieldElement) Key(key string) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the input shell.
func (e *NumberFieldElement) GlobalKey(key core.GlobalKey) *NumberFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setGlobalKey(key)
	return e
}

func cloneLocale(l core.Locale) core.Locale {
	if l.Languages != nil {
		l.Languages = slices.Clone(l.Languages)
	}
	if l.FirstWeekday != nil {
		wd := *l.FirstWeekday
		l.FirstWeekday = &wd
	}
	return l
}

// Element freezes the NumberField builder into an immutable core.Element.
func (e *NumberFieldElement) Element() core.Element {
	if e == nil {
		return nil
	}
	cfg := e.input
	cfg.common = cfg.common.freeze()
	effMin := e.minVal
	effMax := e.maxVal
	if effMin > effMax {
		effMax = effMin
	}
	var loc *core.Locale
	if e.locale != nil {
		cp := cloneLocale(*e.locale)
		loc = &cp
	}
	p := numberFieldProps{
		textInputConfig: cfg,
		numValue:        e.value,
		min:             effMin,
		max:             effMax,
		step:            e.step,
		precision:       e.precision,
		numOnChange:     e.onChange,
		locale:          loc,
	}
	return applyShellIdentity(core.MountWith(p, initNumberFieldComponent), p.common.ident)
}

type numberPhase uint8

const (
	numberPhaseSteady numberPhase = iota
	numberPhaseDrafting
	numberPhasePending
	numberPhaseReverting
)

const canonicalNaNBits uint64 = 0x7ff8000000000001

func canonicalFloat64Bits(v float64) uint64 {
	if math.IsNaN(v) {
		return canonicalNaNBits
	}
	if v == 0 {
		return 0
	}
	return math.Float64bits(v)
}

type numberSession struct {
	phase            numberPhase
	baseValueBits    uint64
	baseText         string
	draftState       *core.TextFieldState
	pendingValueBits uint64
	syncSeq          uint64
	opSeq            uint64
	anchorSyncSeq    uint64
	anchorValBits    uint64
}

func (s numberSession) matchesUneditedBase(text string) bool {
	return s.phase == numberPhaseDrafting &&
		s.anchorValBits == s.baseValueBits &&
		text == s.baseText
}

func splitMix64(z uint64) uint64 {
	z += 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func composeNumberEpoch(syncSeq, valBits uint64, locked bool) uint64 {
	var lockedBit uint64
	if locked {
		lockedBit = 1
	}
	h := splitMix64(syncSeq ^ 0x9e3779b97f4a7c15)
	h = splitMix64(h ^ valBits ^ 0xbf58476d1ce4e5b9)
	h = splitMix64(h ^ lockedBit ^ 0x94d049bb133111eb)
	return h
}

func numberDraftInvalidated(s numberSession, p *numberFieldProps, state *core.TextFieldState, locked bool) bool {
	return s.phase == numberPhaseDrafting &&
		(locked || canonicalFloat64Bits(p.numValue) != s.baseValueBits || s.draftState != state)
}

// numberNeedsSync is the Build-phase predicate comparing the incoming frame's
// published p.numValue against the draft's logical baseValueBits.
func numberNeedsSync(s numberSession, p *numberFieldProps, state *core.TextFieldState, locked bool) bool {
	return s.phase == numberPhasePending ||
		s.phase == numberPhaseReverting ||
		numberDraftInvalidated(s, p, state, locked)
}

// numberEventNeedsSync is the event-phase predicate used by commitNumber and
// revertNumberDraft. Because numberSyncAckComponent.OnMount guarantees every
// frame with numberNeedsSync==true returns in steady, any non-steady session
// matching draftState holds an unbroken ec.lastControlled anchor across frames.
func numberEventNeedsSync(s numberSession, state *core.TextFieldState, locked bool) bool {
	return s.phase == numberPhasePending ||
		s.phase == numberPhaseReverting ||
		(s.phase == numberPhaseDrafting && (locked || s.draftState != state))
}

type numberSyncAckProps struct {
	numState *core.State[numberSession]
	opSeq    uint64
}

type numberSyncAckComponent struct {
	numState *core.State[numberSession]
	opSeq    uint64
}

func initNumberSyncAckComponent(_ *core.InitContext, props core.ReadSource[numberSyncAckProps]) *numberSyncAckComponent {
	p := props.Peek()
	return &numberSyncAckComponent{
		numState: p.numState,
		opSeq:    p.opSeq,
	}
}

func (*numberSyncAckComponent) Build(*core.Cx) core.Element { return nil }

// OnMount synchronously transitions the acknowledged non-steady session back to
// steady during commit draining (strictly before post-events / OnEditEnd).
func (a *numberSyncAckComponent) OnMount(*core.Cx) {
	if a.numState == nil {
		return
	}
	cur := a.numState.Peek()
	if cur.opSeq == a.opSeq && cur.phase != numberPhaseSteady {
		a.numState.Set(numberSession{
			phase:   numberPhaseSteady,
			syncSeq: cur.syncSeq,
			opSeq:   cur.opSeq,
		})
	}
}

type numberFieldProps struct {
	textInputConfig
	numValue    float64
	min         float64
	max         float64
	step        float64
	precision   int
	numOnChange func(*core.Cx, float64)
	locale      *core.Locale
}

type numberFieldComponent struct {
	props         core.ReadSource[numberFieldProps]
	internalState *core.TextFieldState
	inputRef      *core.Ref
	numState      *core.State[numberSession]
}

func initNumberFieldComponent(_ *core.InitContext, props core.ReadSource[numberFieldProps]) *numberFieldComponent {
	return &numberFieldComponent{
		props:         props,
		internalState: core.NewTextFieldState(""),
		inputRef:      core.NewRef(),
		numState:      core.NewState(numberSession{}),
	}
}

func resolveNumberFormat(cx *core.Cx, p *numberFieldProps) core.NumberFormat {
	if p.locale != nil {
		return p.locale.ResolvedNumberFormat()
	}
	return cx.Locale().ResolvedNumberFormat()
}

func (c *numberFieldComponent) peekProps(cx *core.Cx) numberFieldProps {
	p := c.props.Peek()
	p.readOnly = fieldReadOnly(cx, p.readOnly)
	return p
}

func captureNumberAnchor(cx *core.Cx, p *numberFieldProps, s numberSession, state *core.TextFieldState) numberSession {
	curValBits := canonicalFloat64Bits(p.numValue)
	if s.phase != numberPhaseSteady && s.draftState == state {
		return s
	}
	curFormat := resolveNumberFormat(cx, p)
	return numberSession{
		baseValueBits: curValBits,
		baseText:      formatNumberDisplay(p.numValue, p.precision, curFormat),
		draftState:    state,
		syncSeq:       s.syncSeq,
		opSeq:         s.opSeq,
		anchorSyncSeq: s.syncSeq,
		anchorValBits: curValBits,
	}
}

func (c *numberFieldComponent) handleNumberTextChange(cx *core.Cx, _ string) {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return
	}
	s := c.numState.Peek()
	state, _ := activeTextInputState(c.internalState, &p.textInputConfig)
	curValBits := canonicalFloat64Bits(p.numValue)

	if s.draftState == state {
		switch s.phase {
		case numberPhaseDrafting:
			return
		case numberPhasePending:
			c.numState.Set(numberSession{
				phase:         numberPhaseDrafting,
				baseValueBits: s.pendingValueBits,
				baseText:      s.baseText,
				draftState:    state,
				syncSeq:       s.syncSeq,
				opSeq:         s.opSeq + 1,
				anchorSyncSeq: s.anchorSyncSeq,
				anchorValBits: s.anchorValBits,
			})
			return
		case numberPhaseReverting:
			c.numState.Set(numberSession{
				phase:         numberPhaseDrafting,
				baseValueBits: s.baseValueBits,
				baseText:      s.baseText,
				draftState:    state,
				syncSeq:       s.syncSeq,
				opSeq:         s.opSeq + 1,
				anchorSyncSeq: s.anchorSyncSeq,
				anchorValBits: s.anchorValBits,
			})
			return
		case numberPhaseSteady:
		}
	}

	curFormat := resolveNumberFormat(cx, &p)
	c.numState.Set(numberSession{
		phase:         numberPhaseDrafting,
		baseValueBits: curValBits,
		baseText:      formatNumberDisplay(p.numValue, p.precision, curFormat),
		draftState:    state,
		syncSeq:       s.syncSeq,
		opSeq:         s.opSeq + 1,
		anchorSyncSeq: s.syncSeq,
		anchorValBits: curValBits,
	})
}

func (c *numberFieldComponent) applyNumberValue(cx *core.Cx, rawVal float64) bool {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return false
	}
	fitted := fitNumber(rawVal, p.min, p.max, p.precision)
	if !isFinite64(fitted) {
		return false
	}
	s := c.numState.Peek()
	state, _ := activeTextInputState(c.internalState, &p.textInputConfig)
	prevBits := canonicalFloat64Bits(p.numValue)
	if s.draftState == state {
		switch s.phase {
		case numberPhasePending:
			prevBits = s.pendingValueBits
		case numberPhaseDrafting, numberPhaseReverting:
			prevBits = s.baseValueBits
		case numberPhaseSteady:
		}
	}
	fittedBits := canonicalFloat64Bits(fitted)
	changed := fittedBits != prevBits

	next := captureNumberAnchor(cx, &p, s, state)
	next.phase = numberPhasePending
	next.pendingValueBits = fittedBits
	next.syncSeq = s.syncSeq + 1
	next.opSeq = s.opSeq + 1
	c.numState.Set(next)

	if changed && p.numOnChange != nil {
		p.numOnChange(cx, fitted)
	}
	return true
}

func resolveNumberStepBase(cx *core.Cx, p *numberFieldProps, s numberSession, state *core.TextFieldState) float64 {
	if s.phase == numberPhasePending && s.draftState == state {
		return math.Float64frombits(s.pendingValueBits)
	}
	if s.phase == numberPhaseReverting {
		if s.draftState == state {
			return math.Float64frombits(s.baseValueBits)
		}
		return p.numValue
	}
	text := state.PeekText()
	if s.matchesUneditedBase(text) {
		return math.Float64frombits(s.baseValueBits)
	}
	curFormat := resolveNumberFormat(cx, p)
	if v, ok := parseLocaleNumber(text, curFormat); ok {
		return v
	}
	if s.phase == numberPhaseDrafting && s.draftState == state {
		return math.Float64frombits(s.baseValueBits)
	}
	return p.numValue
}

func (c *numberFieldComponent) stepNumber(cx *core.Cx, steps float64) {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return
	}
	s := c.numState.Peek()
	state, _ := activeTextInputState(c.internalState, &p.textInputConfig)
	from := resolveNumberStepBase(cx, &p, s, state)
	next := from + steps*p.step
	if !isFinite64(next) {
		return
	}
	dec := max(countFloatDecimals(p.step), countFloatDecimals(from))
	if dec <= maxNumberPrecision {
		next = roundDigits(next, dec)
	}
	c.applyNumberValue(cx, next)
}

func (c *numberFieldComponent) handleIncrement(cx *core.Cx) {
	c.stepNumber(cx, 1)
}

func (c *numberFieldComponent) handleDecrement(cx *core.Cx) {
	c.stepNumber(cx, -1)
}

func (c *numberFieldComponent) revertNumberDraft(cx *core.Cx) {
	p := c.peekProps(cx)
	s := c.numState.Peek()
	state, _ := activeTextInputState(c.internalState, &p.textInputConfig)
	locked := p.disabled || p.readOnly
	if numberEventNeedsSync(s, state, locked) {
		return
	}
	if s.phase == numberPhaseSteady {
		curFormat := resolveNumberFormat(cx, &p)
		if state.PeekText() == formatNumberDisplay(p.numValue, p.precision, curFormat) {
			return
		}
	}
	next := captureNumberAnchor(cx, &p, s, state)
	next.phase = numberPhaseReverting
	next.syncSeq = s.syncSeq + 1
	next.opSeq = s.opSeq + 1
	c.numState.Set(next)
}

func (c *numberFieldComponent) commitNumber(cx *core.Cx) {
	p := c.peekProps(cx)
	locked := p.disabled || p.readOnly
	if locked {
		return
	}
	s := c.numState.Peek()
	state, _ := activeTextInputState(c.internalState, &p.textInputConfig)
	if numberEventNeedsSync(s, state, locked) {
		return
	}
	curFormat := resolveNumberFormat(cx, &p)
	expected := formatNumberDisplay(p.numValue, p.precision, curFormat)
	text := state.PeekText()
	if s.phase == numberPhaseSteady && text == expected {
		return
	}
	if s.matchesUneditedBase(text) {
		if text != expected || s.syncSeq != s.anchorSyncSeq {
			c.revertNumberDraft(cx)
			return
		}
		c.numState.Set(numberSession{
			phase:   numberPhaseSteady,
			syncSeq: s.syncSeq,
			opSeq:   s.opSeq + 1,
		})
		return
	}
	if v, ok := parseLocaleNumber(text, curFormat); ok && c.applyNumberValue(cx, v) {
		return
	}
	c.revertNumberDraft(cx)
}

func (c *numberFieldComponent) handleSelectionChange(cx *core.Cx, selection core.TextSelection) {
	p := c.props.Peek()
	if p.onSelectionChange != nil {
		p.onSelectionChange(cx, selection)
	}
}

func (c *numberFieldComponent) handlePaste(cx *core.Cx, event core.PasteEvent) bool {
	p := c.props.Peek()
	return p.onPaste != nil && p.onPaste(cx, event)
}

func (c *numberFieldComponent) handleScroll(cx *core.Cx, info core.ScrollInfo) {
	p := c.props.Peek()
	if p.onScroll != nil {
		p.onScroll(cx, info)
	}
}

func (c *numberFieldComponent) handleSubmit(cx *core.Cx) {
	c.commitNumber(cx)
	p := c.props.Peek()
	if p.onSubmit != nil {
		p.onSubmit(cx)
	}
	if hasActionCall(p.action) {
		_ = cx.Dispatch(p.action)
	}
}

func (c *numberFieldComponent) handleEditEnd(cx *core.Cx, ev core.EditEndEvent) {
	if ev.Disabled {
		c.revertNumberDraft(cx)
	} else {
		c.commitNumber(cx)
	}
	p := c.props.Peek()
	if p.onEditEnd != nil {
		p.onEditEnd(cx, ev)
	}
}

func (c *numberFieldComponent) handleNumberKey(cx *core.Cx, ev core.KeyEvent) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return false
	}
	switch ev.Key {
	case core.KeyUp:
		c.stepNumber(cx, 1)
		return true
	case core.KeyDown:
		c.stepNumber(cx, -1)
		return true
	case core.KeyPageUp:
		c.stepNumber(cx, 10)
		return true
	case core.KeyPageDown:
		c.stepNumber(cx, -10)
		return true
	case core.KeyHome:
		if !math.IsInf(p.min, 0) {
			c.applyNumberValue(cx, p.min)
			return true
		}
		return false
	case core.KeyEnd:
		if !math.IsInf(p.max, 0) {
			c.applyNumberValue(cx, p.max)
			return true
		}
		return false
	default:
		return false
	}
}

func (c *numberFieldComponent) handleNumberSetValue(cx *core.Cx, raw string) bool {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return false
	}
	v, ok := parseNumberMachine(raw)
	if !ok {
		return false
	}
	return c.applyNumberValue(cx, v)
}

func (c *numberFieldComponent) buildStepper(p *numberFieldProps, metrics controlMetrics) core.Element {
	stepperH := max(float32(18), metrics.minHeight-4)
	stepperW := max(float32(18), roundControlPx(metrics.minHeight*0.65))
	iconSize := max(float32(7), min(float32(11), (stepperH-1)/2-3))
	btnStyle := core.NewStyle().
		Grow(1).MinHeight(0).
		AlignItems(core.Center).JustifyContent(core.Center).
		Cursor(core.CursorPointer).
		HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
		ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
		DisabledFunc(func(s *core.StyleBuilder) { s.Cursor(core.CursorDefault) }).
		Build()

	inc := core.Div(chevronUpCanvas(iconSize)).
		Focusable(false).
		Style(btnStyle).
		OnClick(c.handleIncrement)
	dec := core.Div(chevronDownCanvas(iconSize)).
		Focusable(false).
		Style(btnStyle).
		OnClick(c.handleDecrement)
	if p.common.ident.id != "" {
		inc.ID("increment")
		dec.ID("decrement")
	}
	divider := core.Div().Style(core.NewStyle().Height(1).Shrink(0).Background(core.ColorBorder).Build())
	col := core.Column(inc, divider, dec).Style(core.NewStyle().
		Width(stepperW).Height(stepperH).Shrink(0).
		Radius(max(float32(2), metrics.radius-2)).
		Border(1, core.ColorBorder).
		Build())
	return core.WithSemantics(hiddenSem, col)
}

func (c *numberFieldComponent) buildEditable(
	cx *core.Cx,
	p *numberFieldProps,
	fc FieldContext,
	s numberSession,
	effectiveReadOnly, effectiveInvalid, activeDraft, hasStepper bool,
	state *core.TextFieldState,
	controlled core.ControlledText,
	curFormat core.NumberFormat,
	curDisplay string,
) core.Element {
	opts := textInputEditableOptions{
		cfg:               &p.textInputConfig,
		inputRef:          c.inputRef,
		lineLimits:        core.SingleLine(),
		effectiveReadOnly: effectiveReadOnly,
		state:             state,
		controlled:        controlled,
		hasLeading:        false,
		hasTrailingSlot:   hasStepper,
		onChange:          c.handleNumberTextChange,
		onEditEnd:         c.handleEditEnd,
		onSubmit:          c.handleSubmit,
		onKeyDown:         c.handleNumberKey,
	}
	if p.onSelectionChange != nil {
		opts.onSelectionChange = c.handleSelectionChange
	}
	if p.onPaste != nil {
		opts.onPaste = c.handlePaste
	}
	if p.onScroll != nil {
		opts.onScroll = c.handleScroll
	}
	input := buildTextInputEditable(cx, opts)

	semVal := formatNumberMachine(p.numValue, p.precision)
	semValText := curDisplay
	if activeDraft {
		draftText := state.Text(cx)
		if !s.matchesUneditedBase(draftText) {
			if parsed, ok := parseLocaleNumber(draftText, curFormat); ok {
				semVal = formatNumberMachine(parsed, p.precision)
				semValText = formatNumberDisplay(parsed, p.precision, curFormat)
			}
		}
	}
	semantics := core.NewSemantics().
		Role(core.RoleSpinButton).
		Value(semVal)
	if semValText != semVal {
		semantics.ValueText(semValText)
	}
	if isFinite64(p.min) && isFinite64(p.max) {
		semantics.Range(p.min, p.max)
	}
	if !p.disabled && !effectiveReadOnly {
		semantics.
			OnIncrement(c.handleIncrement).
			OnDecrement(c.handleDecrement).
			OnSetValue(c.handleNumberSetValue)
	}
	applyTextInputFieldSemantics(semantics, &p.textInputConfig, fc, effectiveReadOnly, effectiveInvalid)
	return core.WithSemantics(semantics.Build(), input)
}

func (c *numberFieldComponent) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	fc := ReadFieldContext(cx)
	effectiveReadOnly := fieldReadOnly(cx, p.readOnly)
	effectiveInvalid := p.invalid || fc.Invalid
	state, _ := activeTextInputState(c.internalState, &p.textInputConfig)
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

	s := c.numState.Get(cx)
	locked := p.disabled || effectiveReadOnly
	curFormat := resolveNumberFormat(cx, &p)
	curDisplay := formatNumberDisplay(p.numValue, p.precision, curFormat)
	needsSync := numberNeedsSync(s, &p, state, locked)
	activeDraft := s.phase == numberPhaseDrafting && !needsSync

	declText := curDisplay
	epochSeq := s.syncSeq
	epochValBits := canonicalFloat64Bits(p.numValue)
	if activeDraft {
		declText = s.baseText
		epochSeq = s.anchorSyncSeq
		epochValBits = s.anchorValBits
	}
	controlled := core.ControlledText{
		Mode:  core.ControlledTextExternal,
		Text:  declText,
		Epoch: composeNumberEpoch(epochSeq, epochValBits, locked),
	}

	hasStepper := !effectiveReadOnly
	scopeID := p.common.ident.id
	var children [5]core.Element
	children[1] = wrapTextInputSlot(scopeID, "input",
		c.buildEditable(cx, &p, fc, s, effectiveReadOnly, effectiveInvalid, activeDraft, hasStepper, state, controlled, curFormat, curDisplay))
	if hasStepper {
		children[2] = wrapTextInputSlot(scopeID, "stepper", c.buildStepper(&p, metrics))
	}
	if needsSync {
		// Dedicated transparent internal slot (Build returns nil): 0 layout /
		// 0 Flex Gap / 0 paint / 0 semantics / 0 hit; string key is injective
		// across every non-steady session.
		children[4] = core.Keyed(
			"sync-ack:"+strconv.FormatUint(s.opSeq, 10),
			core.MountWith(numberSyncAckProps{numState: c.numState, opSeq: s.opSeq}, initNumberSyncAckComponent),
		)
	}

	return assembleTextInputRoot(cx, &p.textInputConfig, c.inputRef,
		false, effectiveInvalid, false, hasStepper, children[:]...)
}
