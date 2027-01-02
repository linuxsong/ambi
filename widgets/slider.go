package widgets

import "github.com/linuxsong/ambi/core"

// SliderElement configures a controlled single-thumb numeric slider in [min, max].
type SliderElement struct {
	common      commonConfig
	value       float32
	min         float32
	max         float32
	step        float32
	vertical    bool
	disabled    bool
	readOnly    bool
	invalid     bool
	label       string
	hasLabel    bool
	onChange    func(*core.Cx, float32)
	onChangeEnd func(*core.Cx, float32)
}

type sliderProps struct {
	common      commonConfig
	value       float32
	min         float32
	max         float32
	step        float32
	vertical    bool
	disabled    bool
	readOnly    bool
	invalid     bool
	label       string
	hasLabel    bool
	onChange    func(*core.Cx, float32)
	onChangeEnd func(*core.Cx, float32)
}

// Slider returns a controlled horizontal slider builder displaying value within
// [minVal, maxVal]. Handle OnChange to store updates.
func Slider(value, minVal, maxVal float32) *SliderElement {
	return &SliderElement{
		value: value,
		min:   minVal,
		max:   maxVal,
	}
}

// Step snaps slider values to multiples of step above min. Hard min/max
// endpoints take precedence when (max-min) is not divisible by step. Zero keeps
// the slider continuous (arrow keys move 1% of the range).
func (e *SliderElement) Step(step float32) *SliderElement {
	if e == nil {
		return nil
	}
	e.step = sanitizeFinite(step)
	return e
}

// Vertical lays the slider out from bottom (min) to top (max).
func (e *SliderElement) Vertical() *SliderElement {
	if e == nil {
		return nil
	}
	e.vertical = true
	return e
}

// OnChange sets the callback invoked with each new value while dragging or
// pressing keys.
func (e *SliderElement) OnChange(fn func(*core.Cx, float32)) *SliderElement {
	if e == nil {
		return nil
	}
	e.onChange = fn
	return e
}

// OnChangeEnd sets the callback invoked when a user gesture completes (on
// release, cancellation, loss of capture, key press, or semantic adjustment),
// even if the value did not change.
func (e *SliderElement) OnChangeEnd(fn func(*core.Cx, float32)) *SliderElement {
	if e == nil {
		return nil
	}
	e.onChangeEnd = fn
	return e
}

// Disabled disables the slider and removes it from focus order.
func (e *SliderElement) Disabled(disabled bool) *SliderElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly keeps the slider focusable while blocking pointer, keyboard, and
// semantic edits.
func (e *SliderElement) ReadOnly(readOnly bool) *SliderElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Invalid marks the slider as having failed validation.
func (e *SliderElement) Invalid(invalid bool) *SliderElement {
	if e == nil {
		return nil
	}
	e.invalid = invalid
	return e
}

// Label sets the explicit accessible label for the slider.
func (e *SliderElement) Label(label string) *SliderElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the slider root.
func (e *SliderElement) Style(styles ...core.Style) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the slider root.
func (e *SliderElement) Paint(b core.PaintBindings) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the slider root node.
func (e *SliderElement) Ref(r *core.Ref) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the slider root as privacy-sensitive.
func (e *SliderElement) Private() *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the slider root.
func (e *SliderElement) ID(id string) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the slider shell.
func (e *SliderElement) ScopeID(scope string) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the slider shell.
func (e *SliderElement) Key(key string) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the slider shell.
func (e *SliderElement) GlobalKey(key core.GlobalKey) *SliderElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type sliderComp struct {
	props     core.ReadSource[sliderProps]
	rootRef   *core.Ref
	drag      pointerDragSession
	dragValue float32
}

func newSliderComp(ic *core.InitContext, props core.ReadSource[sliderProps]) *sliderComp {
	c := &sliderComp{
		props:   props,
		rootRef: core.NewRef(),
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		p := c.props.Get(cx)
		// Read the inherited state before testing the drag so the first run
		// always subscribes to the Field environment.
		readOnly := fieldReadOnly(cx, p.readOnly)
		if (p.disabled || readOnly) && c.drag.active {
			c.finishDrag(cx, &p, c.dragValue)
		}
		return nil
	})
	return c
}

func (c *sliderComp) rootRefFor(p *sliderProps) *core.Ref {
	if p.common.ident.ref != nil {
		return p.common.ident.ref
	}
	return c.rootRef
}

func resolveSliderState(p *sliderProps) (val, lo, hi, step float32) {
	lo, hi = normalizeSliderBounds(p.min, p.max)
	step = normalizeSliderStep(p.step)
	return clampSliderValue(p.value, lo, hi), lo, hi, step
}

func (c *sliderComp) commitValue(cx *core.Cx, p *sliderProps, cur, next float32) {
	if next != cur && p.onChange != nil {
		p.onChange(cx, next)
	}
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, next)
	}
}

// peekProps returns the current props with read-only resolved against the Field
// environment of cx. Every event and effect path reads through it so an
// inherited read-only state takes effect without rebuilding the component.
func (c *sliderComp) peekProps(cx *core.Cx) sliderProps {
	p := c.props.Peek()
	p.readOnly = fieldReadOnly(cx, p.readOnly)
	return p
}

func (c *sliderComp) commitDiscrete(cx *core.Cx, raw float32) {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return
	}
	cur, lo, hi, step := resolveSliderState(&p)
	c.commitValue(cx, &p, cur, snapSliderValue(raw, lo, lo, hi, step))
}

func (c *sliderComp) commitStep(cx *core.Cx, dir int, page bool) {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return
	}
	cur, lo, hi, step := resolveSliderState(&p)
	c.commitValue(cx, &p, cur, sliderStepAdjust(cur, lo, hi, step, dir, page))
}

func (c *sliderComp) finishDrag(cx *core.Cx, p *sliderProps, final float32) {
	c.drag.release(cx)
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, final)
	}
}

func (c *sliderComp) handleLost(cx *core.Cx, tok uint64) {
	if !c.drag.matchesToken(tok) {
		return
	}
	p := c.props.Peek()
	c.finishDrag(cx, &p, c.dragValue)
}

func (c *sliderComp) handlePointer(cx *core.Cx, ev core.PointerEvent, knob float32) bool {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		if c.drag.matchesPointer(ev) {
			c.finishDrag(cx, &p, c.dragValue)
			return true
		}
		return false
	}
	switch ev.Phase {
	case core.PointerDown:
		return c.handlePointerDown(cx, ev, &p, knob)
	case core.PointerMove:
		return c.handlePointerMove(cx, ev, &p, knob)
	case core.PointerUp:
		return c.handlePointerUp(cx, ev, &p, knob)
	case core.PointerCancel:
		return c.handlePointerCancel(cx, ev, &p)
	default:
		return false
	}
}

func (c *sliderComp) handlePointerDown(cx *core.Cx, ev core.PointerEvent, p *sliderProps, knob float32) bool {
	if !shouldStartPrimaryDrag(ev, p.disabled, p.readOnly) || c.drag.active {
		return false
	}
	if !c.drag.begin(cx, ev, c.handleLost) {
		return false
	}
	c.rootRefFor(p).Focus(cx)
	cur, lo, hi, step := resolveSliderState(p)
	next := cur
	if at, span, _ := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob); span > 0 {
		next = snapSliderValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), lo, lo, hi, step)
	}
	c.dragValue = next
	if next != cur && p.onChange != nil {
		p.onChange(cx, next)
	}
	return true
}

func (c *sliderComp) handlePointerMove(cx *core.Cx, ev core.PointerEvent, p *sliderProps, knob float32) bool {
	if !c.drag.matchesPointer(ev) {
		return false
	}
	_, lo, hi, step := resolveSliderState(p)
	at, span, _ := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob)
	if span <= 0 {
		return true
	}
	next := snapSliderValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), lo, lo, hi, step)
	if next == c.dragValue {
		return true
	}
	c.dragValue = next
	if p.onChange != nil {
		p.onChange(cx, next)
	}
	return true
}

func (c *sliderComp) handlePointerUp(cx *core.Cx, ev core.PointerEvent, p *sliderProps, knob float32) bool {
	if !c.drag.matchesPointer(ev) || ev.Button != core.PointerButtonPrimary {
		return false
	}
	prev := c.dragValue
	_, lo, hi, step := resolveSliderState(p)
	final := prev
	if at, span, _ := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob); span > 0 {
		final = snapSliderValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), lo, lo, hi, step)
	}
	c.dragValue = final
	c.drag.release(cx)
	if final != prev && p.onChange != nil {
		p.onChange(cx, final)
	}
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, final)
	}
	return true
}

func (c *sliderComp) handlePointerCancel(cx *core.Cx, ev core.PointerEvent, p *sliderProps) bool {
	if !c.drag.matchesPointer(ev) {
		return false
	}
	c.finishDrag(cx, p, c.dragValue)
	return true
}

func (c *sliderComp) handleKeyDown(cx *core.Cx, ev core.KeyEvent) bool {
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return false
	}
	cur, lo, hi, step := resolveSliderState(&p)
	next, ok := sliderKeyValue(ev, cur, lo, hi, step, p.vertical, cx.LayoutDirection())
	if !ok {
		return false
	}
	c.commitValue(cx, &p, cur, next)
	return true
}

func (c *sliderComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	fc := ReadFieldContext(cx)
	p.readOnly = fieldReadOnly(cx, p.readOnly)
	p.invalid = p.invalid || fc.Invalid
	value, lo, hi, _ := resolveSliderState(&p)
	knobSize, crossSize := sliderMetrics(cx.ControlSize())
	frac := sliderFraction(value, lo, hi)

	trackColor, knobBorder := core.ColorAccent, core.ColorBorderStrong
	if p.invalid {
		trackColor, knobBorder = core.ColorDanger, core.ColorDanger
	}
	knob := core.IgnorePointer(core.Div().Style(buildSliderThumbStyle(knobSize, knobBorder)))
	trackDiv := core.Div(
		buildSliderTrackPart(frac, trackColor, p.vertical, true),
		knob,
		buildSliderTrackPart(1-frac, core.ColorBorder, p.vertical, true),
	).Style(buildSliderTrackBoxStyle(p.vertical, crossSize))
	if !p.disabled && !p.readOnly {
		trackDiv.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			return c.handlePointer(ecx, ev, knobSize)
		})
	}

	d := core.Div(trackDiv).
		Ref(c.rootRef).
		Disabled(p.disabled).
		Focusable(!p.disabled)
	if !p.disabled && p.readOnly {
		d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			if ev.Phase == core.PointerDown && ev.Primary && ev.Button == core.PointerButtonPrimary {
				ecx.Focus(ev.Target)
			}
			return false
		})
	} else if !p.disabled {
		d.OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			return c.handleKeyDown(ecx, ev)
		})
	}
	applyRootVisual(d, buildSliderAxisStyle(p.vertical, crossSize, p.disabled, p.readOnly), p.common)

	sem := core.NewSemantics().
		Role(core.RoleSlider).
		Orientation(sliderOrientation(p.vertical)).
		Value(formatFloat32(value)).
		Range(float64(lo), float64(hi)).
		ReadOnly(p.readOnly).
		Invalid(p.invalid)
	if p.hasLabel {
		sem.Label(p.label)
	}
	fc.ApplyTo(sem, p.hasLabel)
	if !p.disabled && !p.readOnly {
		sem.OnIncrement(func(ecx *core.Cx) {
			c.commitStep(ecx, 1, false)
		})
		sem.OnDecrement(func(ecx *core.Cx) {
			c.commitStep(ecx, -1, false)
		})
		sem.OnSetValue(func(ecx *core.Cx, raw string) bool {
			v, ok := parseSemanticFloat32(raw)
			p := c.peekProps(ecx)
			if !ok || p.disabled || p.readOnly {
				return false
			}
			c.commitDiscrete(ecx, v)
			return true
		})
	}
	return core.WithSemantics(sem.Build(), d)
}

// Element freezes the Slider builder into an immutable core.Element.
func (e *SliderElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := sliderProps{
		common:      e.common.freeze(),
		value:       e.value,
		min:         e.min,
		max:         e.max,
		step:        e.step,
		vertical:    e.vertical,
		disabled:    e.disabled,
		readOnly:    e.readOnly,
		invalid:     e.invalid,
		label:       e.label,
		hasLabel:    e.hasLabel,
		onChange:    e.onChange,
		onChangeEnd: e.onChangeEnd,
	}
	el := core.MountWith(p, newSliderComp)
	return applyShellIdentity(el, p.common.ident)
}
