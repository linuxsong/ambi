package widgets

import (
	"fmt"
	"math"
	"slices"

	"github.com/linuxsong/ambi/core"
)

type radioGroupBinding interface {
	equalRadioBinding(other radioGroupBinding) bool
}

var (
	radioGroupEnvKey = core.NewCustomEnvironmentKey[radioGroupBinding](
		nil,
		func(a, b radioGroupBinding) bool {
			return a != nil && b != nil && a.equalRadioBinding(b)
		},
	)
	radioContentWrapStyle = core.NewStyle().Shrink(1).MinWidth(0).Build()
)

func float64EqualNaN(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

func isSelfEqual[T comparable](v T) bool {
	u := v
	return v == u
}

func radioSelectedEqual[T comparable](a, b T) bool {
	if a == b {
		return true
	}
	// Values entering radioGroupEnvKey are already verified comparable by RadioGroup.Build;
	// only NaN-bearing values can fail self-equality.
	if isSelfEqual(a) || isSelfEqual(b) {
		return false
	}
	switch va := any(a).(type) {
	case float32:
		vb, ok := any(b).(float32)
		return ok && math.IsNaN(float64(va)) && math.IsNaN(float64(vb))
	case float64:
		vb, ok := any(b).(float64)
		return ok && math.IsNaN(va) && math.IsNaN(vb)
	case complex64:
		vb, ok := any(b).(complex64)
		return ok && float64EqualNaN(float64(real(va)), float64(real(vb))) &&
			float64EqualNaN(float64(imag(va)), float64(imag(vb)))
	case complex128:
		vb, ok := any(b).(complex128)
		return ok && float64EqualNaN(real(va), real(vb)) &&
			float64EqualNaN(imag(va), imag(vb))
	default:
		return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b)
	}
}

type typedRadioBinding[T comparable] struct {
	comp        *radioGroupComp[T]
	selected    T
	hasOnSelect bool
	action      *core.ActionOf[T]
	disabled    bool
	readOnly    bool
	invalid     bool
}

func (a typedRadioBinding[T]) equalRadioBinding(other radioGroupBinding) bool {
	b, ok := other.(typedRadioBinding[T])
	return ok &&
		a.comp == b.comp &&
		a.hasOnSelect == b.hasOnSelect &&
		a.action == b.action &&
		a.disabled == b.disabled &&
		a.readOnly == b.readOnly &&
		a.invalid == b.invalid &&
		radioSelectedEqual(a.selected, b.selected)
}

type radioGroupProps[T comparable] struct {
	common   commonConfig
	selected T
	children []core.Element
	onSelect func(*core.Cx, T)
	action   *core.ActionOf[T]
	disabled bool
	readOnly bool
	invalid  bool
	label    string
	hasLabel bool
}

type radioGroupComp[T comparable] struct {
	props core.ReadSource[radioGroupProps[T]]
}

func newRadioGroupComp[T comparable](_ *core.InitContext, props core.ReadSource[radioGroupProps[T]]) *radioGroupComp[T] {
	return &radioGroupComp[T]{props: props}
}

func (c *radioGroupComp[T]) selectOption(cx *core.Cx, value T) {
	p := c.props.Peek()
	if p.onSelect != nil {
		p.onSelect(cx, value)
	}
}

func (c *radioGroupComp[T]) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	if !core.IsComparable(p.selected) {
		return core.Fail(ErrRadioUncomparableValue)
	}
	m := resolveControlMetrics(cx.Theme(), cx.ControlSize())

	d := core.Div(p.children...).Disabled(p.disabled)
	if p.action != nil && p.action.Name() != "" {
		d.DeclareAction(p.action)
	}
	defStyle := core.NewStyle().Column().Gap(m.gap).TextColor(core.ColorText).Build()
	applyRootVisual(d, defStyle, p.common)

	sem := core.NewSemantics().
		Role(core.RoleRadioGroup).
		ReadOnly(p.readOnly).
		Invalid(p.invalid)
	if p.hasLabel {
		sem.Label(p.label)
	}

	roving := core.RovingGroup(core.RovingOptions{
		Orientation:    core.RovingBoth,
		Boundary:       core.RovingWrap,
		HomeEnd:        core.RovingHomeEndEnabled,
		ActivateOnMove: true,
	}, core.WithSemantics(sem.Build(), d))

	binding := typedRadioBinding[T]{
		comp:        c,
		selected:    p.selected,
		hasOnSelect: p.onSelect != nil,
		action:      p.action,
		disabled:    p.disabled,
		readOnly:    p.readOnly,
		invalid:     p.invalid,
	}
	return core.WithEnvironment[radioGroupBinding](radioGroupEnvKey, binding, roving)
}

// RadioGroupElement configures a roving-focus group of mutually exclusive Radio[T] options.
type RadioGroupElement[T comparable] struct {
	common   commonConfig
	selected T
	children []core.Element
	onSelect func(*core.Cx, T)
	action   *core.ActionOf[T]
	disabled bool
	readOnly bool
	invalid  bool
	label    string
	hasLabel bool
}

// RadioGroup returns a controlled radio group builder for selected value and children.
func RadioGroup[T comparable](selected T, children ...core.Element) *RadioGroupElement[T] {
	return &RadioGroupElement[T]{
		selected: selected,
		children: children,
	}
}

// Child appends elements into the radio group while preserving all logical slots.
func (e *RadioGroupElement[T]) Child(children ...core.Element) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.children = append(e.children, children...)
	return e
}

// OnSelect sets the selection callback invoked with the chosen option value.
func (e *RadioGroupElement[T]) OnSelect(fn func(*core.Cx, T)) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.onSelect = fn
	return e
}

// Action attaches a typed *core.ActionOf[T] dispatched with the chosen value after OnSelect.
func (e *RadioGroupElement[T]) Action(act *core.ActionOf[T]) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.action = act
	return e
}

// Disabled disables the radio group and all descendant Radio options.
func (e *RadioGroupElement[T]) Disabled(disabled bool) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly makes radio options focusable while blocking physical and semantic selection changes.
func (e *RadioGroupElement[T]) ReadOnly(readOnly bool) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Invalid marks the radio group and its option circles as having failed validation.
func (e *RadioGroupElement[T]) Invalid(invalid bool) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.invalid = invalid
	return e
}

// Label sets the explicit accessible label for the RoleRadioGroup container.
func (e *RadioGroupElement[T]) Label(label string) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the radio group root.
func (e *RadioGroupElement[T]) Style(styles ...core.Style) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the radio group root.
func (e *RadioGroupElement[T]) Paint(b core.PaintBindings) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the radio group root node.
func (e *RadioGroupElement[T]) Ref(r *core.Ref) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the radio group root as privacy-sensitive.
func (e *RadioGroupElement[T]) Private() *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the radio group root.
func (e *RadioGroupElement[T]) ID(id string) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the radio group shell.
func (e *RadioGroupElement[T]) ScopeID(scope string) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the radio group shell.
func (e *RadioGroupElement[T]) Key(key string) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the radio group shell.
func (e *RadioGroupElement[T]) GlobalKey(key core.GlobalKey) *RadioGroupElement[T] {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the RadioGroup builder into a stateful retained core.Element.
func (e *RadioGroupElement[T]) Element() core.Element {
	if e == nil {
		return nil
	}
	p := radioGroupProps[T]{
		common:   e.common.freeze(),
		selected: e.selected,
		children: slices.Clone(e.children),
		onSelect: e.onSelect,
		action:   e.action,
		disabled: e.disabled,
		readOnly: e.readOnly,
		invalid:  e.invalid,
		label:    e.label,
		hasLabel: e.hasLabel,
	}
	m := core.MountWith(p, newRadioGroupComp[T])
	if p.common.ident.hasKey {
		m = m.Key(p.common.ident.key)
	}
	if p.common.ident.globalKey.Valid() {
		m = m.GlobalKey(p.common.ident.globalKey)
	}
	if p.common.ident.scopeID != "" {
		m = m.ScopeID(p.common.ident.scopeID)
	}
	return m
}

// RadioElement configures one selectable option inside an enclosing RadioGroup[T].
type RadioElement[T comparable] struct {
	common      commonConfig
	value       T
	text        string
	content     core.Element
	wrap        bool
	wrapLines   int
	disabled    bool
	label       string
	hasLabel    bool
	circleStyle core.PartStyle
}

type radioProps[T comparable] struct {
	common      commonConfig
	value       T
	text        string
	content     core.Element
	hasContent  bool
	wrap        bool
	wrapLines   int
	disabled    bool
	label       string
	hasLabel    bool
	circleStyle core.PartStyle
}

// Radio returns a radio option builder representing value inside an enclosing RadioGroup[T].
func Radio[T comparable](value T) *RadioElement[T] {
	return &RadioElement[T]{value: value}
}

// Text sets the visible label displayed beside the radio circle.
func (e *RadioElement[T]) Text(text string) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.text = text
	return e
}

// Content sets a presentational single-slot body element replacing Text.
// Descendants inside Content are pointer-ignored, focus-excluded, and
// semantically pruned via PresentationalDescendants(true).
func (e *RadioElement[T]) Content(el core.Element) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.content = el
	return e
}

// Wrap enables multi-line wrapping for Text, optionally capping visible lines.
func (e *RadioElement[T]) Wrap(maxLines ...int) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.wrap = true
	e.wrapLines = normalizeWrapLines(maxLines)
	return e
}

// Disabled disables this individual radio option.
func (e *RadioElement[T]) Disabled(disabled bool) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Label sets the explicit accessible label, suppressing collectText even when empty.
func (e *RadioElement[T]) Label(label string) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// CircleStyle customizes the internal radio circle via core.PartStyle.
func (e *RadioElement[T]) CircleStyle(style core.PartStyle) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.circleStyle = style
	return e
}

// Style appends custom styles onto the radio option root.
func (e *RadioElement[T]) Style(styles ...core.Style) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the radio option root.
func (e *RadioElement[T]) Paint(b core.PaintBindings) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the radio option root node.
func (e *RadioElement[T]) Ref(r *core.Ref) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the radio option root as privacy-sensitive.
func (e *RadioElement[T]) Private() *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the radio option root.
func (e *RadioElement[T]) ID(id string) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the radio option shell.
func (e *RadioElement[T]) ScopeID(scope string) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the radio option shell.
func (e *RadioElement[T]) Key(key string) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the radio option shell.
func (e *RadioElement[T]) GlobalKey(key core.GlobalKey) *RadioElement[T] {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func buildRadioCircle(cx *core.Cx, m controlMetrics, checked, readOnly, invalid bool, inst core.PartStyle) core.Element {
	sb := core.NewStyle().
		Width(m.checkboxSize).Height(m.checkboxSize).Shrink(0).
		Radius(m.checkboxSize/2).
		Border(1, core.ColorBorderStrong).
		DefaultBackground(core.ColorSurface).
		Row().AlignItems(core.Center).JustifyContent(core.Center)
	if checked {
		sb.Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText)
	}
	if !readOnly {
		if checked {
			sb.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) })
		} else {
			sb.HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) })
		}
	}
	sb.FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) })

	var flags core.PartStyleFlags
	if checked {
		flags |= core.PartChecked
	}
	if readOnly {
		flags |= core.PartSkipHoverActive
	}
	partStyle := core.PreparePartStyle(cx.ComponentStyles().Options().RadioCircle, inst, flags)

	var dot core.Element
	if checked {
		dot = radioDotCanvas(m.checkboxSize)
	}
	circle := core.Div(dot).InheritInteractionState(true).Style(sb.Build(), partStyle)
	if invalid {
		circle.Style(core.NewStyle().BorderColor(core.ColorDanger).Build())
	}
	return circle
}

func buildRadioItem[T comparable](cx *core.Cx, p *radioProps[T], binding typedRadioBinding[T]) core.Element {
	m := resolveControlMetrics(cx.Theme(), cx.ControlSize())
	checked := p.value == binding.selected
	effDisabled := p.disabled || binding.disabled
	readOnly := binding.readOnly

	cursor := core.CursorPointer
	if readOnly || effDisabled {
		cursor = core.CursorDefault
	}
	rootSB := core.NewStyle().
		Row().AlignItems(core.Center).Gap(m.gap + 2).
		MinHeight(m.checkboxMinH).
		Cursor(cursor).TextColor(core.ColorText).FontSize(m.fontSize).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	if p.wrap && !p.hasContent && p.text != "" {
		rootSB.AlignItems(core.Start)
	}

	circle := buildRadioCircle(cx, m, checked, readOnly, binding.invalid, p.circleStyle)
	var body core.Element
	if p.hasContent {
		body = core.IgnorePointer(core.Div(p.content).ExcludeFocus(true).Style(radioContentWrapStyle))
	} else if p.text != "" {
		body = buildToggleLabelText(p.text, p.wrap, p.wrapLines)
	}

	d := core.Div(circle, body).
		Disabled(effDisabled).
		Focusable(!effDisabled).
		InteractionScope(true).
		BlockActivation(readOnly)
	val := p.value
	if binding.hasOnSelect {
		d.OnClick(func(ecx *core.Cx) { binding.comp.selectOption(ecx, val) })
	}
	if binding.action != nil && binding.action.Name() != "" {
		d.Action(binding.action.With(val))
	}
	applyRootVisual(d, rootSB.Build(), p.common)

	tri := core.TriStateFalse
	if checked {
		tri = core.TriStateTrue
	}
	sem := core.NewSemantics().
		Role(core.RoleRadio).
		Checked(tri).
		ReadOnly(readOnly).
		Invalid(binding.invalid)
	if p.hasContent {
		sem.PresentationalDescendants(true)
	}
	if p.hasLabel {
		sem.Label(p.label)
	} else if !p.hasContent && p.text != "" {
		sem.Label(p.text)
	}

	out := core.WithSemantics(sem.Build(), d)
	if checked {
		return core.RovingActive(out)
	}
	return out
}

// Element freezes the Radio builder into an immutable core.Element.
func (e *RadioElement[T]) Element() core.Element {
	if e == nil {
		return nil
	}
	content, hasContent := core.SingleSlot(e.content)
	p := radioProps[T]{
		common:      e.common.freeze(),
		value:       e.value,
		text:        e.text,
		content:     content,
		hasContent:  hasContent,
		wrap:        e.wrap,
		wrapLines:   e.wrapLines,
		disabled:    e.disabled,
		label:       e.label,
		hasLabel:    e.hasLabel,
		circleStyle: e.circleStyle,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		raw := core.ReadEnvironment(cx, radioGroupEnvKey)
		if raw == nil {
			return core.Fail(ErrRadioOutsideGroup)
		}
		binding, ok := raw.(typedRadioBinding[T])
		if !ok {
			return core.Fail(ErrRadioTypeMismatch)
		}
		if !core.IsComparable(p.value) {
			return core.Fail(ErrRadioUncomparableValue)
		}
		return buildRadioItem(cx, &p, binding)
	})
	return applyShellIdentity(el, p.common.ident)
}
