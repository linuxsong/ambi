package widgets

import "github.com/linuxsong/ambi/core"

// SliderElement configures a single-thumb numeric slider in [min, max].
type SliderElement struct {
	common      commonConfig
	value       float32
	bound       *core.State[float32]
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
	bound       *core.State[float32]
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

// Slider returns a horizontal slider builder displaying value within [minVal, maxVal].
// Pass OnChange (or Bind) to update the value.
func Slider(value, minVal, maxVal float32) *SliderElement {
	return &SliderElement{
		value: value,
		min:   minVal,
		max:   maxVal,
	}
}

// Bind connects the slider directly to a reactive State[float32]. When set,
// Build reads state.Get(cx) and user changes update state before invoking
// OnChange and OnChangeEnd.
func (e *SliderElement) Bind(state *core.State[float32]) *SliderElement {
	if e == nil {
		return nil
	}
	e.bound = state
	return e
}

// Step snaps slider values to multiples of step above min. Zero keeps the
// slider continuous (arrow keys move 1% of the range).
func (e *SliderElement) Step(step float32) *SliderElement {
	if e == nil {
		return nil
	}
	e.step = finiteOrFloat32(step, e.step)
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
// release, cancellation, key press, or semantic adjustment), even if the value
// did not change.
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

type sliderDragSession struct {
	active    bool
	seq       uint64
	handle    core.CaptureHandle
	pointerID core.PointerID
	value     float32
}

type sliderComp struct {
	props   core.ReadSource[sliderProps]
	dragSeq uint64
	drag    sliderDragSession
}

func newSliderComp(_ *core.InitContext, props core.ReadSource[sliderProps]) *sliderComp {
	return &sliderComp{props: props}
}

func (c *sliderComp) resolvedState(cx *core.Cx, p *sliderProps) (val, lo, hi, step float32) {
	lo, hi = normalizeSliderBounds(p.min, p.max)
	step = normalizeSliderStep(p.step)
	raw := p.value
	if p.bound != nil {
		if cx != nil {
			raw = p.bound.Get(cx)
		} else {
			raw = p.bound.Peek()
		}
	}
	return clampSliderValue(raw, lo, hi), lo, hi, step
}

func (c *sliderComp) commitDiscrete(cx *core.Cx, raw float32) {
	p := c.props.Peek()
	if p.disabled || p.readOnly {
		return
	}
	cur, lo, hi, step := c.resolvedState(nil, &p)
	next := snapSliderValue(raw, lo, lo, hi, step)
	changed := next != cur
	if changed && p.bound != nil {
		p.bound.Set(next)
	}
	if changed && p.onChange != nil {
		p.onChange(cx, next)
	}
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, next)
	}
}

func (c *sliderComp) handleLost(cx *core.Cx, tok uint64) {
	if !c.drag.active || c.drag.seq != tok {
		return
	}
	final := c.drag.value
	c.drag = sliderDragSession{}
	p := c.props.Peek()
	if !p.disabled && !p.readOnly && p.onChangeEnd != nil {
		p.onChangeEnd(cx, final)
	}
}

func (c *sliderComp) handlePointer(cx *core.Cx, ev core.PointerEvent, knob float32) bool {
	p := c.props.Peek()
	if p.disabled || p.readOnly {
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
	if !shouldStartPrimaryDrag(ev, p.disabled, p.readOnly) {
		return false
	}
	cur, lo, hi, step := c.resolvedState(nil, p)
	next := cur
	if at, span, _ := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob); span > 0 {
		next = snapSliderValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), lo, lo, hi, step)
	}
	c.dragSeq++
	tok := c.dragSeq
	h := cx.CapturePointer(ev.Target, ev.PointerID, func(ecx *core.Cx) {
		c.handleLost(ecx, tok)
	})
	if h.Valid() {
		c.drag = sliderDragSession{
			active:    true,
			seq:       tok,
			handle:    h,
			pointerID: ev.PointerID,
			value:     next,
		}
	}
	if next != cur {
		if p.bound != nil {
			p.bound.Set(next)
		}
		if p.onChange != nil {
			p.onChange(cx, next)
		}
	}
	return true
}

func (c *sliderComp) handlePointerMove(cx *core.Cx, ev core.PointerEvent, p *sliderProps, knob float32) bool {
	if !c.drag.active || ev.PointerID != c.drag.pointerID {
		return false
	}
	_, lo, hi, step := c.resolvedState(nil, p)
	at, span, _ := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob)
	if span <= 0 {
		return true
	}
	next := snapSliderValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), lo, lo, hi, step)
	if next == c.drag.value {
		return true
	}
	c.drag.value = next
	if p.bound != nil {
		p.bound.Set(next)
	}
	if p.onChange != nil {
		p.onChange(cx, next)
	}
	return true
}

func (c *sliderComp) handlePointerUp(cx *core.Cx, ev core.PointerEvent, p *sliderProps, knob float32) bool {
	if !c.drag.active || ev.PointerID != c.drag.pointerID || ev.Button != core.PointerButtonPrimary {
		return false
	}
	prev := c.drag.value
	c.drag = sliderDragSession{}
	_, lo, hi, step := c.resolvedState(nil, p)
	final := prev
	if at, span, _ := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob); span > 0 {
		final = snapSliderValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), lo, lo, hi, step)
	}
	if final != prev {
		if p.bound != nil {
			p.bound.Set(final)
		}
		if p.onChange != nil {
			p.onChange(cx, final)
		}
	}
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, final)
	}
	return true
}

func (c *sliderComp) handlePointerCancel(cx *core.Cx, ev core.PointerEvent, p *sliderProps) bool {
	if !c.drag.active || ev.PointerID != c.drag.pointerID {
		return false
	}
	final := c.drag.value
	c.drag = sliderDragSession{}
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, final)
	}
	return true
}

func (c *sliderComp) handleKeyDown(cx *core.Cx, ev core.KeyEvent) bool {
	p := c.props.Peek()
	if p.disabled || p.readOnly {
		return false
	}
	cur, lo, hi, step := c.resolvedState(nil, &p)
	next, ok := sliderKeyValue(ev, cur, lo, hi, step, p.vertical, cx.LayoutDirection())
	if !ok {
		return false
	}
	c.commitDiscrete(cx, next)
	return true
}

func (c *sliderComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	value, lo, hi, step := c.resolvedState(cx, &p)
	knobSize, crossSize := sliderMetrics(cx.ControlSize())
	frac := sliderFraction(value, lo, hi)

	trackColor, knobBorder := core.ColorAccent, core.ColorBorderStrong
	if p.invalid {
		trackColor, knobBorder = core.ColorDanger, core.ColorDanger
	}
	knob := core.IgnorePointer(core.Div().Style(buildSliderThumbStyle(knobSize, knobBorder)))
	d := core.Div(
		buildSliderTrackPart(frac, trackColor, p.vertical, true),
		knob,
		buildSliderTrackPart(1-frac, core.ColorBorder, p.vertical, true),
	).Disabled(p.disabled).Focusable(!p.disabled)

	if !p.disabled && !p.readOnly {
		d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			return c.handlePointer(ecx, ev, knobSize)
		})
		d.OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			return c.handleKeyDown(ecx, ev)
		})
	}
	defStyle := buildSliderAxisStyle(p.vertical, crossSize, p.disabled, p.readOnly)
	applyRootVisual(d, defStyle, p.common)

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
	if !p.disabled && !p.readOnly {
		stepSz := sliderStepSize(lo, hi, step)
		sem.OnIncrement(func(ecx *core.Cx) {
			curP := c.props.Peek()
			cur, _, _, _ := c.resolvedState(nil, &curP)
			c.commitDiscrete(ecx, cur+stepSz)
		})
		sem.OnDecrement(func(ecx *core.Cx) {
			curP := c.props.Peek()
			cur, _, _, _ := c.resolvedState(nil, &curP)
			c.commitDiscrete(ecx, cur-stepSz)
		})
		sem.OnSetValue(func(ecx *core.Cx, raw string) {
			if v, ok := parseSemanticFloat32(raw); ok {
				c.commitDiscrete(ecx, v)
			}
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
		bound:       e.bound,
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
