package widgets

import "github.com/linuxsong/ambi/core"

// RangeSliderElement configures a controlled dual-thumb numeric range slider in [min, max].
type RangeSliderElement struct {
	common      commonConfig
	start       float32
	end         float32
	min         float32
	max         float32
	step        float32
	minGap      float32
	vertical    bool
	disabled    bool
	readOnly    bool
	invalid     bool
	label       string
	hasLabel    bool
	startLabel  string
	endLabel    string
	onChange    func(*core.Cx, float32, float32)
	onChangeEnd func(*core.Cx, float32, float32)
}

type rangeSliderProps struct {
	common      commonConfig
	start       float32
	end         float32
	min         float32
	max         float32
	step        float32
	minGap      float32
	vertical    bool
	disabled    bool
	readOnly    bool
	invalid     bool
	label       string
	hasLabel    bool
	startLabel  string
	endLabel    string
	onChange    func(*core.Cx, float32, float32)
	onChangeEnd func(*core.Cx, float32, float32)
}

// RangeSlider returns a controlled horizontal dual-thumb range slider builder
// showing [start, end] within [minVal, maxVal].
func RangeSlider(start, end, minVal, maxVal float32) *RangeSliderElement {
	return &RangeSliderElement{
		start: start,
		end:   end,
		min:   minVal,
		max:   maxVal,
	}
}

// Step snaps each thumb to multiples of step above min. Zero keeps dragging
// continuous while arrow keys move 1% of the range.
func (e *RangeSliderElement) Step(step float32) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.step = finiteOrFloat32(step, e.step)
	return e
}

// MinGap sets the minimum distance maintained between start and end thumbs.
// Negative or non-finite values normalize to 0; values larger than max-min
// clamp to max-min.
func (e *RangeSliderElement) MinGap(gap float32) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.minGap = finiteOrFloat32(gap, e.minGap)
	return e
}

// Vertical lays the range slider out from bottom (min) to top (max).
func (e *RangeSliderElement) Vertical() *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.vertical = true
	return e
}

// OnChange sets the callback invoked with the new [start, end] range during
// drags, key presses, or semantic adjustments.
func (e *RangeSliderElement) OnChange(fn func(*core.Cx, float32, float32)) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.onChange = fn
	return e
}

// OnChangeEnd sets the callback invoked when a user gesture completes.
func (e *RangeSliderElement) OnChangeEnd(fn func(*core.Cx, float32, float32)) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.onChangeEnd = fn
	return e
}

// Disabled disables both thumbs and removes them from focus order.
func (e *RangeSliderElement) Disabled(disabled bool) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly keeps both thumbs focusable while blocking user edits.
func (e *RangeSliderElement) ReadOnly(readOnly bool) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Invalid marks the range slider as having failed validation.
func (e *RangeSliderElement) Invalid(invalid bool) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.invalid = invalid
	return e
}

// Label sets the semantic label for the enclosing group and prefixes default
// thumb labels when ThumbLabels is empty.
func (e *RangeSliderElement) Label(label string) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// ThumbLabels overrides the accessible labels of the start and end thumbs.
// Empty values fall back to localized RangeSliderStart / RangeSliderEnd strings.
func (e *RangeSliderElement) ThumbLabels(start, end string) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.startLabel = start
	e.endLabel = end
	return e
}

// Style appends custom styles onto the range slider root.
func (e *RangeSliderElement) Style(styles ...core.Style) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the range slider root.
func (e *RangeSliderElement) Paint(b core.PaintBindings) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the range slider root node.
func (e *RangeSliderElement) Ref(r *core.Ref) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the range slider root as privacy-sensitive.
func (e *RangeSliderElement) Private() *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the range slider root.
func (e *RangeSliderElement) ID(id string) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the range slider shell.
func (e *RangeSliderElement) ScopeID(scope string) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the range slider shell.
func (e *RangeSliderElement) Key(key string) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the range slider shell.
func (e *RangeSliderElement) GlobalKey(key core.GlobalKey) *RangeSliderElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type rangeThumbPick uint8

const (
	rangeThumbNone rangeThumbPick = iota
	rangeThumbStart
	rangeThumbEnd
	rangeThumbUndecided
)

type rangeSliderComp struct {
	props      core.ReadSource[rangeSliderProps]
	thumbRefs  [2]*core.Ref
	drag       pointerDragSession
	dragPicked rangeThumbPick
	dragValues [2]float32
}

func newRangeSliderComp(_ *core.InitContext, props core.ReadSource[rangeSliderProps]) *rangeSliderComp {
	return &rangeSliderComp{
		props:     props,
		thumbRefs: [2]*core.Ref{core.NewRef(), core.NewRef()},
	}
}

func normalizeRangeState(p *rangeSliderProps) (vals [2]float32, lo, hi, step, gap float32) {
	lo, hi = normalizeSliderBounds(p.min, p.max)
	step = normalizeSliderStep(p.step)
	gap = sanitizeFinite(p.minGap)
	if gap < 0 {
		gap = 0
	}
	if span := float32(sliderSpan(lo, hi)); gap > span {
		gap = span
	}
	s := clampSliderValue(p.start, lo, hi)
	e := clampSliderValue(p.end, lo, hi)
	if s > e {
		s, e = e, s
	}
	if e-s < gap {
		e = clampSliderValue(s+gap, lo, hi)
		if e-s < gap {
			s = clampSliderValue(e-gap, lo, hi)
		}
	}
	return [2]float32{s, e}, lo, hi, step, gap
}

func snapRangeThumbValue(v float32, idx int, cur [2]float32, lo, hi, step, gap float32) float32 {
	if idx == 0 {
		limit := max(lo, cur[1]-gap)
		return snapRangeGridClamped(v, lo, lo, limit, step, false)
	}
	limit := min(hi, cur[0]+gap)
	return snapRangeGridClamped(v, lo, limit, hi, step, true)
}

func pickRangeThumbWithKnob(at, startCenter, endCenter, knob float32) rangeThumbPick {
	ds := at - startCenter
	if ds < 0 {
		ds = -ds
	}
	de := at - endCenter
	if de < 0 {
		de = -de
	}
	switch {
	case ds < de:
		return rangeThumbStart
	case de < ds:
		return rangeThumbEnd
	case at < startCenter-knob/2:
		return rangeThumbStart
	case at > endCenter+knob/2:
		return rangeThumbEnd
	default:
		return rangeThumbUndecided
	}
}

func (c *rangeSliderComp) focusThumb(cx *core.Cx, picked rangeThumbPick) {
	if picked != rangeThumbStart && picked != rangeThumbEnd {
		return
	}
	ref := c.thumbRefs[picked-rangeThumbStart]
	if ref != nil && ref.NodeID().Valid() {
		ref.Focus(cx)
	}
}

func (c *rangeSliderComp) syncOppositeFromProps(cur [2]float32) {
	switch c.dragPicked {
	case rangeThumbStart:
		c.dragValues[1] = cur[1]
	case rangeThumbEnd:
		c.dragValues[0] = cur[0]
	default:
		c.dragValues = cur
	}
}

func (c *rangeSliderComp) commitThumbDiscrete(cx *core.Cx, idx int, raw float32) {
	p := c.props.Peek()
	if p.disabled || p.readOnly {
		return
	}
	cur, lo, hi, step, gap := normalizeRangeState(&p)
	next := cur
	next[idx] = snapRangeThumbValue(raw, idx, cur, lo, hi, step, gap)
	if next[idx] != cur[idx] && p.onChange != nil {
		p.onChange(cx, next[0], next[1])
	}
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, next[0], next[1])
	}
}

func (c *rangeSliderComp) finishDrag(cx *core.Cx, p *rangeSliderProps, final [2]float32) {
	c.drag.finish()
	c.dragPicked = rangeThumbNone
	if p.onChangeEnd != nil {
		p.onChangeEnd(cx, final[0], final[1])
	}
}

func (c *rangeSliderComp) handleLost(cx *core.Cx, tok uint64) {
	if !c.drag.matchesToken(tok) {
		return
	}
	p := c.props.Peek()
	c.finishDrag(cx, &p, c.dragValues)
}

func (c *rangeSliderComp) handlePointer(cx *core.Cx, ev core.PointerEvent, knob float32) bool {
	p := c.props.Peek()
	if p.disabled || p.readOnly {
		if c.drag.matchesPointer(ev) {
			c.finishDrag(cx, &p, c.dragValues)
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

func (c *rangeSliderComp) applyDragPosition(
	cx *core.Cx,
	p *rangeSliderProps,
	cur [2]float32,
	at, span, axisDelta, lo, hi, step, gap, knob float32,
) {
	c.syncOppositeFromProps(cur)
	if c.dragPicked == rangeThumbUndecided {
		switch {
		case axisDelta < 0:
			c.dragPicked = rangeThumbStart
			c.focusThumb(cx, rangeThumbStart)
		case axisDelta > 0:
			c.dragPicked = rangeThumbEnd
			c.focusThumb(cx, rangeThumbEnd)
		default:
			return
		}
	}
	if (c.dragPicked != rangeThumbStart && c.dragPicked != rangeThumbEnd) || span <= 0 {
		return
	}
	idx := int(c.dragPicked - rangeThumbStart)
	raw := sliderPointerValueWithKnob(at, span, lo, hi, knob)
	nextVal := snapRangeThumbValue(raw, idx, c.dragValues, lo, hi, step, gap)
	if nextVal == c.dragValues[idx] {
		return
	}
	c.dragValues[idx] = nextVal
	if p.onChange != nil {
		p.onChange(cx, c.dragValues[0], c.dragValues[1])
	}
}

func (c *rangeSliderComp) handlePointerDown(cx *core.Cx, ev core.PointerEvent, p *rangeSliderProps, knob float32) bool {
	if !shouldStartPrimaryDrag(ev, p.disabled, p.readOnly) || c.drag.active {
		return false
	}
	if !c.drag.begin(cx, ev, c.handleLost) {
		return false
	}
	cur, lo, hi, step, gap := normalizeRangeState(p)
	at, span, axisDelta := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob)
	picked := rangeThumbNone
	if span > 0 && hi > lo {
		fs := sliderFraction(cur[0], lo, hi)
		fe := sliderFraction(cur[1], lo, hi)
		picked = pickRangeThumbWithKnob(at, knob/2+fs*span, knob/2+fe*span, knob)
	}
	c.dragPicked = picked
	c.dragValues = cur
	if picked == rangeThumbStart || picked == rangeThumbEnd {
		c.focusThumb(cx, picked)
		c.applyDragPosition(cx, p, cur, at, span, axisDelta, lo, hi, step, gap, knob)
	}
	return true
}

func (c *rangeSliderComp) handlePointerMove(cx *core.Cx, ev core.PointerEvent, p *rangeSliderProps, knob float32) bool {
	if !c.drag.matchesPointer(ev) {
		return false
	}
	cur, lo, hi, step, gap := normalizeRangeState(p)
	at, span, axisDelta := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob)
	c.applyDragPosition(cx, p, cur, at, span, axisDelta, lo, hi, step, gap, knob)
	return true
}

func (c *rangeSliderComp) handlePointerUp(cx *core.Cx, ev core.PointerEvent, p *rangeSliderProps, knob float32) bool {
	if !c.drag.matchesPointer(ev) || ev.Button != core.PointerButtonPrimary {
		return false
	}
	cur, lo, hi, step, gap := normalizeRangeState(p)
	at, span, axisDelta := sliderAxisWithKnob(ev.LocalPosition, ev.TargetSize, ev.Delta, p.vertical, cx.LayoutDirection(), knob)
	c.applyDragPosition(cx, p, cur, at, span, axisDelta, lo, hi, step, gap, knob)
	c.finishDrag(cx, p, c.dragValues)
	return true
}

func (c *rangeSliderComp) handlePointerCancel(cx *core.Cx, ev core.PointerEvent, p *rangeSliderProps) bool {
	if !c.drag.matchesPointer(ev) {
		return false
	}
	c.finishDrag(cx, p, c.dragValues)
	return true
}

func (c *rangeSliderComp) buildThumb(
	idx int,
	p *rangeSliderProps,
	vals [2]float32,
	lo, hi, step, gap, knobSize float32,
	thumbLabel string,
	knobBorder core.Color,
) core.Element {
	thumbLo, thumbHi := lo, max(lo, vals[1]-gap)
	if idx == 1 {
		thumbLo, thumbHi = min(hi, vals[0]+gap), hi
	}
	sb := core.NewStyle().
		Width(knobSize).Height(knobSize).Shrink(0).
		Radius(sliderPillRadius).
		Background(core.ColorKnob).
		Border(1, knobBorder).
		Elevation(core.ElevationRaised).
		FocusRing(core.FocusRingAuto)
	if idx == 1 {
		if p.vertical {
			sb.MarginBottom(-knobSize)
		} else {
			sb.MarginStart(-knobSize)
		}
	}
	thumb := core.Div().
		Ref(c.thumbRefs[idx]).
		Disabled(p.disabled).
		Focusable(!p.disabled).
		Style(sb.Build())
	if !p.disabled && !p.readOnly {
		thumb.OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			cur := c.props.Peek()
			curVals, curLo, curHi, curStep, _ := normalizeRangeState(&cur)
			next, ok := sliderKeyValue(ev, curVals[idx], curLo, curHi, curStep, cur.vertical, ecx.LayoutDirection())
			if !ok {
				return false
			}
			c.commitThumbDiscrete(ecx, idx, next)
			return true
		})
	}
	sem := core.NewSemantics().
		Role(core.RoleSlider).
		Label(thumbLabel).
		Orientation(sliderOrientation(p.vertical)).
		Value(formatFloat32(vals[idx])).
		Range(float64(thumbLo), float64(thumbHi)).
		ReadOnly(p.readOnly).
		Invalid(p.invalid)
	if !p.disabled && !p.readOnly {
		stepSz := sliderStepSize(lo, hi, step)
		sem.OnIncrement(func(ecx *core.Cx) {
			cur := c.props.Peek()
			curVals, _, _, _, _ := normalizeRangeState(&cur)
			c.commitThumbDiscrete(ecx, idx, curVals[idx]+stepSz)
		})
		sem.OnDecrement(func(ecx *core.Cx) {
			cur := c.props.Peek()
			curVals, _, _, _, _ := normalizeRangeState(&cur)
			c.commitThumbDiscrete(ecx, idx, curVals[idx]-stepSz)
		})
		sem.OnSetValue(func(ecx *core.Cx, raw string) {
			if v, ok := parseSemanticFloat32(raw); ok {
				c.commitThumbDiscrete(ecx, idx, v)
			}
		})
	}
	return core.WithSemantics(sem.Build(), core.IgnorePointer(thumb))
}

func (c *rangeSliderComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	vals, lo, hi, step, gap := normalizeRangeState(&p)
	knobSize, crossSize := sliderMetrics(cx.ControlSize())
	fs := sliderFraction(vals[0], lo, hi)
	fe := sliderFraction(vals[1], lo, hi)

	str := readStrings(cx)
	startLabel, endLabel := p.startLabel, p.endLabel
	if startLabel == "" {
		startLabel = str.rangeSliderStart(p.label)
	}
	if endLabel == "" {
		endLabel = str.rangeSliderEnd(p.label)
	}
	fillColor, knobBorder := core.ColorAccent, core.ColorBorderStrong
	if p.invalid {
		fillColor, knobBorder = core.ColorDanger, core.ColorDanger
	}
	startThumb := c.buildThumb(0, &p, vals, lo, hi, step, gap, knobSize, startLabel, knobBorder)
	endThumb := c.buildThumb(1, &p, vals, lo, hi, step, gap, knobSize, endLabel, knobBorder)

	d := core.Div(
		buildSliderTrackPart(fs, core.ColorBorder, p.vertical, true),
		startThumb,
		buildSliderTrackPart(fe-fs, fillColor, p.vertical, false),
		endThumb,
		buildSliderTrackPart(1-fe, core.ColorBorder, p.vertical, true),
	).Disabled(p.disabled)
	if !p.disabled && !p.readOnly {
		d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			return c.handlePointer(ecx, ev, knobSize)
		})
	}
	applyRootVisual(d, buildSliderAxisStyle(p.vertical, crossSize, p.disabled, p.readOnly), p.common)

	sem := core.NewSemantics().
		Role(core.RoleGroup).
		ReadOnly(p.readOnly).
		Invalid(p.invalid)
	if p.hasLabel {
		sem.Label(p.label)
	}
	return core.WithSemantics(sem.Build(), d)
}

// Element freezes the RangeSlider builder into an immutable core.Element.
func (e *RangeSliderElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := rangeSliderProps{
		common:      e.common.freeze(),
		start:       e.start,
		end:         e.end,
		min:         e.min,
		max:         e.max,
		step:        e.step,
		minGap:      e.minGap,
		vertical:    e.vertical,
		disabled:    e.disabled,
		readOnly:    e.readOnly,
		invalid:     e.invalid,
		label:       e.label,
		hasLabel:    e.hasLabel,
		startLabel:  e.startLabel,
		endLabel:    e.endLabel,
		onChange:    e.onChange,
		onChangeEnd: e.onChangeEnd,
	}
	el := core.MountWith(p, newRangeSliderComp)
	return applyShellIdentity(el, p.common.ident)
}
