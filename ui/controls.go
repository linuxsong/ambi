package ui

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"sync"
)

// Roles of the controls in this file.
const (
	RoleSwitch     Role = "switch"
	RoleRadio      Role = "radio"
	RoleRadioGroup Role = "radiogroup"
	RoleSlider     Role = "slider"
)

// Switch shows the checkbox as an on/off switch (role "switch"); it
// behaves exactly like a checkbox, including the default minimum height of 20.
// Set Height to override it or MinHeight(0) to let the parent size it below that minimum.
func (c *CheckboxElement) Switch() *CheckboxElement { c.isSwitch = true; return c }

// switchBox reserves the track box. Paint draws the track and knob together.
func switchBox(th *Theme, on, invalid bool) *DivElement {
	return switchBoxWithMetrics(th, on, invalid, 32, 18)
}

func switchBoxWithMetrics(th *Theme, on, invalid bool, width, height float32) *DivElement {
	track := Div().Width(width).Height(height).Shrink(0).Radius(pillRadius).Padding(2).Row().AlignItems(Center).
		Background(th.BorderStrong)
	if on {
		track.Background(th.AccentFill)
	}
	if invalid {
		// Border 1 + Padding 1 keeps the inner knob box unchanged.
		track.Padding(1).Border(1, th.Danger)
	}
	return track
}

const (
	radioFlagUngrouped uint8 = 1 << iota
	radioFlagDuplicate
)

var (
	radioDisabledStyles = []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }}
	radioCheckedNoop    = func(*Cx) {}
	radioTypeBadCache   sync.Map // map[reflect.Type]bool
)

func typeHasInterface(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Array:
		return typeHasInterface(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if typeHasInterface(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

func radioTypeContainsInterface[T comparable]() bool {
	t := reflect.TypeFor[T]()
	if v, ok := radioTypeBadCache.Load(t); ok {
		return v.(bool)
	}
	bad := typeHasInterface(t)
	radioTypeBadCache.Store(t, bad)
	return bad
}

func radioFullID(scope, id string) string {
	if id == "" {
		return ""
	}
	return joinID(scope, id)
}

type radioSelectTarget interface {
	invokeSelect(cx *Cx, value any)
}

type radioGroupElement interface {
	Element
	radioSelectTarget
	buildRadioGroup(b *builder, parent *node, owner View, scope string, ts textStyle, disabled bool) *node
	sameSelected(other radioGroupElement) bool
}

type radioItemElement interface {
	Element
	lowerRadio(b *builder, scope string) (*DivElement, float32)
	sameValue(other radioItemElement) bool
	radioValueKey() any
}

type frameRadioTarget struct {
	build  *nodeBuild
	target radioSelectTarget
}

type radioGroupCtx struct {
	scope       string
	localID     string
	valueType   reflect.Type
	invalidType bool
	invalidGrp  bool
	hasOnSelect bool
	controlSize ControlSize
	actionMeta  *actionMeta
	group       radioGroupElement
	viewDepth   int
	seenStart   int
	seenCount   int
	seenMap     map[any]int
}

// addSeen records item's value in ctx and returns the index (>= seenStart) of
// its first occurrence when it duplicates an earlier choice, or -1 if new.
func (ctx *radioGroupCtx) addSeen(rs *radioBuildScratch, item radioItemElement) int {
	if ctx.seenMap != nil {
		key := item.radioValueKey()
		if first, exists := ctx.seenMap[key]; exists {
			return first
		}
		ctx.seenMap[key] = ctx.seenStart + ctx.seenCount
		ctx.seenCount++
		return -1
	}
	seen := rs.seen[ctx.seenStart:]
	for i, prev := range seen {
		if item.sameValue(prev) {
			return ctx.seenStart + i
		}
	}
	if len(seen) >= 32 {
		m := make(map[any]int, len(seen)+1)
		for i, prev := range seen {
			m[prev.radioValueKey()] = ctx.seenStart + i
		}
		m[item.radioValueKey()] = ctx.seenStart + len(seen)
		ctx.seenMap = m
		ctx.seenCount = len(seen) + 1
		return -1
	}
	rs.seen = append(rs.seen, item)
	ctx.seenCount++
	return -1
}

// hasSeen reports whether item's value is already recorded in ctx.
func (ctx *radioGroupCtx) hasSeen(rs *radioBuildScratch, item radioItemElement) bool {
	if ctx.seenMap != nil {
		_, exists := ctx.seenMap[item.radioValueKey()]
		return exists
	}
	for _, prev := range rs.seen[ctx.seenStart:] {
		if item.sameValue(prev) {
			return true
		}
	}
	return false
}

// RadioElement is one choice of a RadioGroup. Create it with Radio().
type RadioElement[T comparable] struct {
	base
	value     T
	text      string
	content   Element
	wrap      bool
	wrapLines int32
}

func (*RadioElement[T]) isElement() {}

func (r *RadioElement[T]) namedByContent() bool { return r.text != "" || r.content != nil }

func (r *RadioElement[T]) sameValue(other radioItemElement) bool {
	o, ok := other.(*RadioElement[T])
	return ok && r.value == o.value
}

func (r *RadioElement[T]) radioValueKey() any { return r.value }

// Radio returns a radio button declaring value within its enclosing RadioGroup.
// The group compares its selected value against each Radio's value to decide
// which choice is checked, and handles selection with OnSelect or Action.
//
//	ui.RadioGroup("size", v.size).Label("Size").
//		OnSelect(func(cx *ui.Cx, size int) { v.size = size }).
//		Child(
//			ui.Radio("small", 0).Text("Small"),
//			ui.Radio("large", 1).Text("Large"),
//		)
//
// Content replaces the default button and text, for choices shown as cards
// or previews. The radio button is the container; style it like a Div.
// With the default button and text, the minimum height is 20. Set Height
// to override it or MinHeight(0) to let the parent size it below that minimum.
func Radio[T comparable](id string, value T) *RadioElement[T] {
	return &RadioElement[T]{base: base{id: id}, value: value}
}

// Text sets the visible label next to the button. With Content it is not
// shown and only labels the choice.
func (r *RadioElement[T]) Text(label string) *RadioElement[T] { r.text = label; return r }

// Content sets the display-only element shown instead of the default button
// and text. It replaces any previous content. Pass nil to restore the default.
// Agents and accessibility see a single radio button, labeled by Label, Text
// or the text in the content. The content must not take input.
func (r *RadioElement[T]) Content(content Element) *RadioElement[T] {
	if isNilElement(content) {
		content = nil
	}
	r.content = content
	return r
}

// Disabled makes the radio button non-interactive.
func (r *RadioElement[T]) Disabled(disabled bool) *RadioElement[T] {
	r.disabled = disabled
	return r
}

// Label sets the semantic label (defaults to the visible text).
func (r *RadioElement[T]) Label(label string) *RadioElement[T] {
	r.label, r.hasLabel = label, true
	return r
}

// Wrap lets the label wrap onto multiple lines when constrained in width,
// aligning the radio button with the center of the first line. The label then
// ignores MaxLines set on the control or its ancestors: maxLines alone limits
// it. Without arguments (or with a non-positive first argument) lines are
// unlimited; a positive first argument caps them, ending with an ellipsis.
// Wrap is ignored when Content is set.
func (r *RadioElement[T]) Wrap(maxLines ...int) *RadioElement[T] {
	r.wrap = true
	r.wrapLines = clampWrapLines(maxLines)
	return r
}

func (r *RadioElement[T]) lowerRadio(b *builder, scope string) (*DivElement, float32) {
	th := b.th
	d := &DivElement{base: r.base, focusable: true, presentational: true}
	d.role = RoleRadio
	d.checkState = 1
	if !d.hasLabel && r.text != "" {
		d.label, d.hasLabel = r.text, true
	}

	checked := false
	invalidRadio := false
	readOnly := b.formReadOnly()
	rs := b.radio
	if rs == nil || len(rs.groups) == 0 {
		b.recordRadioOutsideGroup()
		b.addRadioError(fmt.Errorf("ui: Radio %q is not inside a RadioGroup", radioFullID(scope, r.id)))
		d.ownAttrs().radioFlags |= radioFlagUngrouped
	} else {
		ctx := &rs.groups[len(rs.groups)-1]
		b.recordRadioOuterGroup(ctx)
		grp, ok := ctx.group.(*RadioGroupElement[T])
		switch {
		case !ok:
			b.addRadioError(fmt.Errorf("ui: Radio %q: value type %s, RadioGroup %q expects %s",
				radioFullID(scope, r.id), reflect.TypeFor[T](), radioFullID(ctx.scope, ctx.localID), ctx.valueType))
			d.ownAttrs().radioFlags |= radioFlagUngrouped
		case ctx.invalidType:
			// Interface value type: the group already reported the error;
			// leave the whole group unchecked without using ==.
		default:
			invalidRadio = ctx.invalidGrp
			firstIdx := ctx.addSeen(rs, r)
			dup := firstIdx >= 0
			if dup {
				for i := ctx.viewDepth; i < len(b.viewBuilds); i++ {
					if i < len(rs.viewSeenAt) && firstIdx < rs.viewSeenAt[i] {
						b.viewBuilds[i].ensureRadio().dep.hadOuterDup = true
					}
				}
				b.addRadioError(fmt.Errorf("ui: Radio %q: duplicate value %v in RadioGroup %q",
					radioFullID(scope, r.id), r.value, radioFullID(ctx.scope, ctx.localID)))
				d.ownAttrs().radioFlags |= radioFlagDuplicate
			} else {
				for i := ctx.viewDepth; i < len(b.viewBuilds); i++ {
					rc := b.viewBuilds[i].ensureRadio()
					rc.vals = append(rc.vals, r)
				}
			}
			matched := r.value == grp.selected
			checked = matched && !dup
			if checked {
				d.checkState = 2
			}
			if !readOnly && (grp.onSelect != nil || grp.action != nil) {
				if matched {
					if grp.onSelect != nil {
						d.onClick = radioCheckedNoop
					}
					if grp.action != nil {
						if !dup {
							d.action = grp.action.With(r.value)
						} else if grp.onSelect == nil {
							d.onClick = radioCheckedNoop
						}
					}
				} else {
					if grp.onSelect != nil {
						fallback, val := grp.onSelect, r.value
						d.onClick = func(cx *Cx) {
							if cx.radioTarget != nil {
								cx.radioTarget.invokeSelect(cx, val)
								return
							}
							fallback(cx, val)
						}
					}
					if grp.action != nil {
						d.action = grp.action.With(r.value)
					}
				}
			}
		}
	}

	m := b.controlMetrics(&r.style)
	cursor := CursorPointer
	if readOnly {
		cursor = CursorDefault
		d.ownAttrs().semReadOnly = true
	}
	def := &Style{}
	def.Cursor(cursor).TextColor(th.Text)
	if rs == nil || len(rs.groups) == 0 || b.resolveControlSize(&r.style) != rs.groups[len(rs.groups)-1].controlSize {
		def.applyControlBodyDefaults(m.fontSize)
	}
	d.defaults = def
	d.defStates = stateStyles{disabled: radioDisabledStyles}
	if r.content != nil {
		d.Child(r.content)
		return d, 0
	}
	def.Row().AlignItems(Center).Gap(m.gap + 2).MinHeight(m.checkboxMinH)
	if r.wrap && r.text != "" {
		def.AlignItems(Start)
	}
	dotBorder := th.BorderStrong
	if invalidRadio {
		dotBorder = th.Danger
	}
	dot := Div().Size(m.checkboxSize).Shrink(0).Radius(pillRadius).Border(1, dotBorder).Background(th.Surface).
		AlignItems(Center).JustifyContent(Center)
	if checked {
		checkedBorder := th.AccentFill
		if invalidRadio {
			checkedBorder = th.Danger
		}
		innerDot := max(4, m.checkboxSize-10)
		dot.Background(th.AccentFill).BorderColor(checkedBorder).Child(Div().Size(innerDot).Radius(pillRadius).Background(th.AccentText))
	}
	d.children = []Element{dot}
	var wrapBoxH float32
	if r.text != "" {
		if r.wrap {
			d.children = append(d.children, wrappedLabelText(r.text, r.wrapLines))
			wrapBoxH = m.checkboxSize
		} else {
			d.children = append(d.children, Text(r.text).Truncate())
		}
	}
	return d, wrapBoxH
}

// RadioGroupElement is a controlled container for Radio buttons choosing one
// value of type T. Create it with RadioGroup().
type RadioGroupElement[T comparable] struct {
	div      DivElement
	selected T
	onSelect func(cx *Cx, value T)
	action   *ActionOf[T]
}

func (*RadioGroupElement[T]) isElement() {}

func (g *RadioGroupElement[T]) baseRef() *base       { return &g.div.base }
func (g *RadioGroupElement[T]) styleRef() *Style     { return &g.div.style }
func (g *RadioGroupElement[T]) states() *stateStyles { return &g.div.st }
func (g *RadioGroupElement[T]) markPrivate()         { g.div.markPrivate() }
func (g *RadioGroupElement[T]) setRef(r *Ref)        { g.div.setRef(r) }

func (g *RadioGroupElement[T]) invokeSelect(cx *Cx, value any) {
	if g.onSelect != nil {
		g.onSelect(cx, value.(T))
	}
}

func (g *RadioGroupElement[T]) sameSelected(other radioGroupElement) bool {
	o, ok := other.(*RadioGroupElement[T])
	return ok && g.selected == o.selected
}

// RadioGroup returns a column (Gap 8) for the Radio buttons of one choice,
// with the role RoleRadioGroup; label it with Label or Field. The group holds
// the currently selected value; each Radio within it declares its own value
// and is checked when that value equals selected. The group is one Tab stop:
// the checked radio, else the first enabled one. Arrow keys (Up and Left,
// Down and Right) move to the previous or next enabled radio of the group,
// wrapping, and request selecting it, as on the desktop and in ARIA.
//
//	ui.RadioGroup("size", v.size).Label("Size").Row().
//		OnSelect(func(cx *ui.Cx, size int) { v.size = size }).
//		Child(ui.Radio("small", 0).Text("Small"), ui.Radio("large", 1).Text("Large"))
func RadioGroup[T comparable](id string, selected T) *RadioGroupElement[T] {
	g := &RadioGroupElement[T]{selected: selected}
	g.div.id = id
	g.div.role = RoleRadioGroup
	g.div.style.Column().Gap(8)
	return g
}

// Child appends children; nil elements are skipped.
func (g *RadioGroupElement[T]) Child(children ...Element) *RadioGroupElement[T] {
	g.div.Child(children...)
	return g
}

// Label sets the semantic label of the radio group.
func (g *RadioGroupElement[T]) Label(label string) *RadioGroupElement[T] {
	g.div.Label(label)
	return g
}

// Disabled makes the group and every Radio inside it non-interactive.
func (g *RadioGroupElement[T]) Disabled(disabled bool) *RadioGroupElement[T] {
	g.div.Disabled(disabled)
	return g
}

// Invalid marks the radio group as having failed validation.
func (g *RadioGroupElement[T]) Invalid(invalid bool) *RadioGroupElement[T] {
	g.div.setInvalid(invalid)
	return g
}

// OnSelect runs fn when the user picks an unchecked Radio in this group.
func (g *RadioGroupElement[T]) OnSelect(fn func(cx *Cx, value T)) *RadioGroupElement[T] {
	g.onSelect = fn
	return g
}

// Action dispatches a.With(value) when the user picks an unchecked Radio in
// this group. When both OnSelect and Action are set, OnSelect runs first.
func (g *RadioGroupElement[T]) Action(a *ActionOf[T]) *RadioGroupElement[T] {
	g.action = a
	return g
}

func (g *RadioGroupElement[T]) buildRadioGroup(b *builder, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	invalid := radioTypeContainsInterface[T]()
	if invalid {
		b.addRadioError(fmt.Errorf("ui: RadioGroup %q: value type %s contains an interface",
			radioFullID(scope, g.div.id), reflect.TypeFor[T]()))
	}
	rs := b.radioScratch()
	seenStart := len(rs.seen)
	var actMeta *actionMeta
	if g.action != nil {
		actMeta = g.action.meta
	}
	div := g.div
	groupSize := b.resolveControlSize(&div.style)
	rs.groups = append(rs.groups, radioGroupCtx{
		scope:       scope,
		localID:     div.id,
		valueType:   reflect.TypeFor[T](),
		invalidType: invalid,
		invalidGrp:  div.isInvalid(),
		hasOnSelect: g.onSelect != nil,
		controlSize: groupSize,
		actionMeta:  actMeta,
		group:       g,
		viewDepth:   len(b.viewBuilds),
		seenStart:   seenStart,
	})
	m := b.controlMetrics(&div.style)
	if div.defaults == nil || div.defaults.fontSize != m.fontSize {
		def := &Style{}
		def.applyControlBodyDefaults(m.fontSize)
		div.defaults = def
	}
	if b.formReadOnly() {
		div.ownAttrs().semReadOnly = true
	}
	n := b.buildDiv(&div, parent, owner, scope, ts, disabled)
	rs.groups = rs.groups[:len(rs.groups)-1]
	clear(rs.seen[seenStart:])
	rs.seen = rs.seen[:seenStart]
	if n != nil && !n.hidden && actMeta != nil {
		b.mountActionMeta(actMeta)
	}
	if n != nil && g.onSelect != nil {
		b.recordRadioTarget(n.nodeBuild, g)
	}
	return n
}

// SliderElement picks a number in a range. Create it with Slider().
type SliderElement struct {
	base
	value, min, max, step float32
	vertical              bool
	onChange              func(cx *Cx, value float32)
	onChangeEnd           func(cx *Cx, value float32)
}

func (*SliderElement) isElement() {}

// Slider returns a horizontal slider (see Vertical) showing value in
// [min, max]. Handle OnChange; it does not change by itself. It follows
// drags and clicks on the track, arrow keys (Page Up/Down for tenths,
// Home/End), Agent set_value with a number and assistive technologies'
// increment and decrement.
// The default minimum is 60 on the track axis. Set Width (Height for a
// vertical slider) to override it, or MinWidth(0) (MinHeight(0) for a
// vertical slider) to let the parent size it below that minimum.
func Slider(id string, value, min, max float32) *SliderElement {
	return &SliderElement{base: base{id: id}, value: value, min: min, max: max}
}

// Step snaps values to multiples of step above min (0: continuous, with
// arrow keys moving 1% of the range).
func (s *SliderElement) Step(step float32) *SliderElement {
	s.step = finiteOr(step, s.step)
	return s
}

// Vertical lays the slider out from bottom (min) to top (max).
func (s *SliderElement) Vertical() *SliderElement { s.vertical = true; return s }

// OnChange runs fn with each new value while the user drags or presses keys.
func (s *SliderElement) OnChange(fn func(cx *Cx, value float32)) *SliderElement {
	s.onChange = fn
	return s
}

// OnChangeEnd runs fn with the value when the user ends a change: on
// release after pressing the slider, and after each key press, Agent
// set_value or assistive-technology step. It runs even if the value did
// not change, so it suits work too slow for every OnChange, such as saving
// or a search.
func (s *SliderElement) OnChangeEnd(fn func(cx *Cx, value float32)) *SliderElement {
	s.onChangeEnd = fn
	return s
}

// Disabled makes the slider non-interactive.
func (s *SliderElement) Disabled(disabled bool) *SliderElement { s.disabled = disabled; return s }

// Label sets the semantic label.
func (s *SliderElement) Label(label string) *SliderElement {
	s.label, s.hasLabel = label, true
	return s
}

// Invalid marks the slider as having failed validation.
func (s *SliderElement) Invalid(invalid bool) *SliderElement { s.setInvalid(invalid); return s }

func sliderOrient(vertical bool) semanticOrientation {
	if vertical {
		return semanticOrientationVertical
	}
	return semanticOrientationHorizontal
}

// sliderSpec describes a range control (slider, split divider) for Agents
// and assistive technologies.
type sliderSpec struct {
	value, min, max, step float32
	// set applies an absolute value or a signed number of steps, then
	// ends the change.
	set func(cx *Cx, value float32, relative bool)
	// onEndSingle and onEndRange carry the latest committed frame's
	// OnChangeEnd callback for cancellation freeze without mutating active
	// drag state during candidate builds.
	onEndSingle func(*Cx, float32)
	onEndRange  func(*Cx, float32, float32)
	// layoutMax omits a maximum that depends on layout from semantics.
	// A split samples both neighboring panes when handling an adjustment.
	layoutMax bool
	// singleSlider distinguishes SliderElement from Split and ColorPicker nodes
	// that also attach a sliderSpec.
	singleSlider bool
	// rangeThumb marks RangeSlider's synthesized thumb nodes so commit
	// distinguishes RangeSlider from an ordinary RoleGroup with OnDrag.
	rangeThumb bool
}

// snap keeps both endpoints reachable even when step does not divide the range.
func (sp *sliderSpec) snap(v float32) float32 {
	return snapSliderValue(v, sp.min, sp.min, sp.max, sp.step)
}

// RangeSlider limits each thumb independently but shares one grid origin.
func snapSliderValue(v, origin, lo, hi, step float32) float32 {
	if step > 0 && v > lo && v < hi {
		o, s := float64(origin), float64(step)
		v = float32(o + math.Round((float64(v)-o)/s)*s)
	}
	return max(lo, min(hi, v))
}

// Bind handlers to the same drag across rebuilds of a captured slider.
// A replacement can take over elemState.comp before the old handler gets
// its cancellation. Retain the drag itself, never the node or its builder.
func sliderDragFor(b *builder, id string, isRange bool) *sliderDragState {
	if tok := b.w.interact.activeTokenFor(id); tok != 0 {
		if drag, ok := b.state(id).comp.(*sliderDragState); ok && drag.rangeSlider == isRange && drag.token == tok {
			return drag
		}
	}
	return &sliderDragState{rangeSlider: isRange}
}

const sliderKnob = 16

// Even with finite endpoints, their difference can overflow float32.
func sliderSpan(lo, hi float32) float64 { return float64(hi) - float64(lo) }

func sliderFraction(v, lo, hi float32) float32 {
	if hi <= lo {
		return 0
	}
	return float32(sliderSpan(lo, v) / sliderSpan(lo, hi))
}

func sliderPointerValue(at, span, lo, hi float32) float32 {
	return sliderPointerValueWithKnob(at, span, lo, hi, sliderKnob)
}

func sliderPointerValueWithKnob(at, span, lo, hi, knob float32) float32 {
	fraction := (float64(at) - float64(knob)/2) / float64(span)
	return float32(float64(lo) + fraction*sliderSpan(lo, hi))
}

// sliderAxis returns where a drag event is along a slider's value axis,
// the length of the axis less one knob (the knob's center travels that
// far) and the move toward greater values: from the start edge, or from
// the bottom when vertical.
func sliderAxis(e DragEvent, vertical bool, direction LayoutDirection) (at, span, delta float32) {
	return sliderAxisWithKnob(e, vertical, direction, sliderKnob)
}

func sliderAxisWithKnob(e DragEvent, vertical bool, direction LayoutDirection, knob float32) (at, span, delta float32) {
	if vertical {
		return e.Height - e.LocalY, e.Height - knob, -e.DY
	}
	if direction == LayoutDirectionRightToLeft {
		return e.Width - e.LocalX, e.Width - knob, -e.DX
	}
	return e.LocalX, e.Width - knob, e.DX
}

// sliderStyle returns the default style of a slider's row of track parts
// and knobs: from the start edge, or (column-reverse) from the bottom.
func sliderStyle(vertical bool) *Style {
	return sliderStyleWithCross(vertical, 20, false)
}

func sliderStyleWithCross(vertical bool, cross float32, readOnly bool) *Style {
	def := &Style{}
	if vertical {
		def.ColumnReverse().AlignItems(Center).Width(cross).MinHeight(60)
	} else {
		def.Row().AlignItems(Center).Height(cross).MinWidth(60)
	}
	if readOnly {
		return def.Cursor(CursorDefault)
	}
	return def.Cursor(CursorPointer)
}

// sliderTrack returns a part of a slider's track taking the share grow of
// the free length.
func sliderTrack(grow float32, color Color, vertical bool) *DivElement {
	d := Div().Grow(grow).Basis(0).Background(color)
	if vertical {
		return d.Width(4)
	}
	return d.Height(4)
}

func (s *SliderElement) sliderDragHandler(full string, drag *sliderDragState, spec *sliderSpec, value, lo, hi, knob float32) func(cx *Cx, e DragEvent) {
	return func(cx *Cx, e DragEvent) {
		st := cx.w.state(full)
		var dragState *sliderDragState
		var tok gestureToken
		switch e.Phase {
		case DragStart:
			tok = cx.w.interact.activeTokenFor(full)
			drag.token = tok
			drag.values[0] = value
			drag.onEndSingle = s.onChangeEnd
			st.comp = drag
			cx.w.interact.bindSliderUnlock(tok, drag, false)
			dragState = drag
		case DragEnd:
			if upDrag, _, upTok, ok := cx.w.interact.normalUpSlider(full); ok && upDrag == drag {
				dragState, tok = upDrag, upTok
			} else if st.comp == drag {
				dragState, tok = drag, drag.token
				st.clearSliderDrag()
			} else {
				return
			}
			if !canContinueControlGesture(cx.w, tok) {
				return
			}
		default:
			if st.comp != drag || !canContinueControlGesture(cx.w, drag.token) {
				return
			}
			dragState, tok = drag, drag.token
			dragState.onEndSingle = s.onChangeEnd
		}
		if at, span, _ := sliderAxisWithKnob(e, s.vertical, cx.LayoutDirection(), knob); span > 0 {
			v := spec.snap(sliderPointerValueWithKnob(at, span, lo, hi, knob))
			if v != dragState.values[0] {
				dragState.values[0] = v
				if s.onChange != nil {
					s.onChange(cx, v)
				}
			}
		}
		if e.Phase == DragEnd {
			if !canContinueControlGesture(cx.w, tok) {
				return
			}
			final := dragState.values[0]
			if s.onChangeEnd != nil {
				s.onChangeEnd(cx, final)
			}
		}
	}
}

func (s *SliderElement) lowerSlider(b *builder, scope string) *DivElement {
	th, full := b.th, joinID(scope, s.id)
	readOnly := b.formReadOnly()
	m := b.controlMetrics(&s.style)
	knobSize, crossSize := m.sliderKnob, m.sliderCross
	lo, hi := s.min, max(s.min, s.max)
	value := max(lo, min(hi, s.value))
	spec := &sliderSpec{value: value, min: lo, max: hi, step: s.step, singleSlider: true}
	d := &DivElement{base: s.base, focusable: true, slider: spec}
	d.role = RoleSlider
	attrs := d.ownAttrs()
	attrs.orientation = sliderOrient(s.vertical)
	if readOnly {
		attrs.semReadOnly = true
	} else {
		spec.onEndSingle = s.onChangeEnd
		spec.set = func(cx *Cx, v float32, relative bool) {
			if relative {
				v = value + v*sliderStep(lo, hi, s.step)
			}
			v = spec.snap(v)
			if v != value && s.onChange != nil {
				s.onChange(cx, v)
			}
			if s.onChangeEnd != nil {
				s.onChangeEnd(cx, v)
			}
		}
		drag := sliderDragFor(b, full, false)
		d.onDrag = s.sliderDragHandler(full, drag, spec, value, lo, hi, knobSize)
		d.onKeyDown = func(cx *Cx, e KeyEvent) bool {
			v, ok := sliderKey(e, value, lo, hi, s.step, s.vertical, cx.LayoutDirection())
			if ok {
				spec.set(cx, v, false)
			}
			return ok
		}
	}
	frac := sliderFraction(value, lo, hi)
	d.defaults = sliderStyleWithCross(s.vertical, crossSize, readOnly)
	d.defStates = stateStyles{
		disabled: []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
	}
	invalid := s.isInvalid()
	trackColor, knobBorder := th.Accent, th.BorderStrong
	if invalid {
		trackColor, knobBorder = th.Danger, th.Danger
	}
	knob := Div().Size(knobSize).Shrink(0).Radius(pillRadius).Background(th.Knob).Border(1, knobBorder).Shadow(shadowSmPreset)
	// The knob splits the track: filled and empty parts share the free
	// length in proportion to the value.
	d.children = []Element{
		sliderTrack(frac, trackColor, s.vertical).Radius(pillRadius),
		knob,
		sliderTrack(1-frac, th.Border, s.vertical).Radius(pillRadius),
	}
	return d
}

func sliderStep(lo, hi, step float32) float32 {
	if step <= 0 {
		return float32(sliderSpan(lo, hi) / 100)
	}
	return step
}

// sliderKey returns the value a slider key moves v in [lo, hi] to, before
// snapping: arrows by step (1% of the range for 0), Page Up/Down by a
// tenth, Home/End to the ends. ok is false for other keys.
func sliderKey(e KeyEvent, v, lo, hi, step float32, vertical bool, direction LayoutDirection) (_ float32, ok bool) {
	step = sliderStep(lo, hi, step)
	page := max(step, float32(sliderSpan(lo, hi)/10))
	if !vertical {
		e.Key = direction.logicalHorizontalKey(e.Key)
	}
	switch {
	case e.Mods != 0:
		return v, false
	case e.Key == "left" || e.Key == "down":
		v -= step
	case e.Key == "right" || e.Key == "up":
		v += step
	case e.Key == "pagedown":
		v -= page
	case e.Key == "pageup":
		v += page
	case e.Key == "home":
		v = lo
	case e.Key == "end":
		v = hi
	default:
		return v, false
	}
	return v, true
}

// formatValue renders a slider value for semantics.
func formatValue(v float32) string { return strconv.FormatFloat(float64(v), 'f', -1, 32) }
