package widgets

import "github.com/linuxsong/ambi/core"

type checkboxState uint8

const (
	checkboxUnchecked checkboxState = iota
	checkboxChecked
	checkboxMixed
)

func normalizeWrapLines(maxLines []int) int {
	if len(maxLines) == 0 || maxLines[0] <= 0 {
		return 0
	}
	return maxLines[0]
}

func buildToggleLabelText(text string, wrap bool, wrapLines int) core.Element {
	if !wrap {
		return core.Text(text).Style(btnTextTruncateStyle)
	}
	return core.Text(text).Style(core.NewStyle().Shrink(1).MinWidth(0).MaxLines(wrapLines).Build())
}

// CheckboxElement configures a controlled two- or three-state checkbox.
type CheckboxElement struct {
	common        commonConfig
	checked       bool
	indeterminate bool
	text          string
	wrap          bool
	wrapLines     int
	onToggle      func(*core.Cx, bool)
	action        core.ActionCall
	disabled      bool
	readOnly      bool
	invalid       bool
	label         string
	hasLabel      bool
	boxStyle      core.PartStyle
}

type checkboxProps struct {
	common    commonConfig
	state     checkboxState
	text      string
	wrap      bool
	wrapLines int
	onToggle  func(*core.Cx, bool)
	action    core.ActionCall
	disabled  bool
	readOnly  bool
	invalid   bool
	label     string
	hasLabel  bool
	boxStyle  core.PartStyle
}

// Checkbox returns a controlled checkbox builder reflecting checked.
func Checkbox(checked bool) *CheckboxElement {
	return &CheckboxElement{checked: checked}
}

// Text sets the visible label displayed beside the checkbox indicator.
func (e *CheckboxElement) Text(text string) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.text = text
	return e
}

// Indeterminate sets the mixed/indeterminate state, overriding checked when true.
func (e *CheckboxElement) Indeterminate(indeterminate bool) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.indeterminate = indeterminate
	return e
}

// Wrap enables multi-line wrapping for Text, optionally capping visible lines.
func (e *CheckboxElement) Wrap(maxLines ...int) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.wrap = true
	e.wrapLines = normalizeWrapLines(maxLines)
	return e
}

// OnToggle sets the toggle callback receiving the requested next checked value
// (Unchecked -> true, Checked -> false, Mixed -> true).
func (e *CheckboxElement) OnToggle(fn func(*core.Cx, bool)) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.onToggle = fn
	return e
}

// Action attaches a trigger ActionCall invoked after OnToggle.
func (e *CheckboxElement) Action(call core.ActionCall) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.action = call
	return e
}

// Disabled disables the checkbox and removes it from focus order.
func (e *CheckboxElement) Disabled(disabled bool) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly makes the checkbox focusable yet blocks physical and semantic toggling.
func (e *CheckboxElement) ReadOnly(readOnly bool) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Invalid marks the checkbox as having failed validation with a danger border.
func (e *CheckboxElement) Invalid(invalid bool) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.invalid = invalid
	return e
}

// Label sets the explicit accessible label, suppressing collectText even when empty.
func (e *CheckboxElement) Label(label string) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// BoxStyle customizes the internal checkbox box via core.PartStyle.
func (e *CheckboxElement) BoxStyle(style core.PartStyle) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.boxStyle = style
	return e
}

// Style appends custom styles onto the checkbox root.
func (e *CheckboxElement) Style(styles ...core.Style) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the checkbox root.
func (e *CheckboxElement) Paint(b core.PaintBindings) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the checkbox root node.
func (e *CheckboxElement) Ref(r *core.Ref) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the checkbox root as privacy-sensitive.
func (e *CheckboxElement) Private() *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the checkbox root.
func (e *CheckboxElement) ID(id string) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the checkbox shell.
func (e *CheckboxElement) ScopeID(scope string) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the checkbox shell.
func (e *CheckboxElement) Key(key string) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the checkbox shell.
func (e *CheckboxElement) GlobalKey(key core.GlobalKey) *CheckboxElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func buildCheckboxBox(cx *core.Cx, th *core.Theme, m controlMetrics, p *checkboxProps) core.Element {
	isOn := p.state != checkboxUnchecked
	sb := core.NewStyle().
		Width(m.checkboxSize).Height(m.checkboxSize).Shrink(0).
		Radius(th.RadiusSmall).
		Border(1, core.ColorBorderStrong).
		DefaultBackground(core.ColorSurface).
		Row().AlignItems(core.Center).JustifyContent(core.Center)
	if isOn {
		sb.Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText)
	}
	if !p.readOnly {
		if isOn {
			sb.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) })
		} else {
			sb.HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) })
		}
	}
	sb.FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) })

	var flags core.PartStyleFlags
	if isOn {
		flags |= core.PartChecked
	}
	if p.readOnly {
		flags |= core.PartSkipHoverActive
	}
	partStyle := core.PreparePartStyle(cx.ComponentStyles().Options().CheckboxBox, p.boxStyle, flags)

	var glyph core.Element
	switch p.state {
	case checkboxUnchecked:
	case checkboxChecked:
		glyph = checkmarkCanvas(m.checkboxSize)
	case checkboxMixed:
		glyph = minusDashCanvas(m.checkboxSize)
	}

	box := core.Div(glyph).InheritInteractionState(true).Style(sb.Build(), partStyle)
	if p.invalid {
		box.Style(core.NewStyle().BorderColor(core.ColorDanger).Build())
	}
	return core.IgnorePointer(box)
}

// Element freezes the Checkbox builder into an immutable core.Element.
func (e *CheckboxElement) Element() core.Element {
	if e == nil {
		return nil
	}
	st := checkboxUnchecked
	switch {
	case e.indeterminate:
		st = checkboxMixed
	case e.checked:
		st = checkboxChecked
	}
	p := checkboxProps{
		common:    e.common.freeze(),
		state:     st,
		text:      e.text,
		wrap:      e.wrap,
		wrapLines: e.wrapLines,
		onToggle:  e.onToggle,
		action:    e.action,
		disabled:  e.disabled,
		readOnly:  e.readOnly,
		invalid:   e.invalid,
		label:     e.label,
		hasLabel:  e.hasLabel,
		boxStyle:  e.boxStyle,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		// Work on a per-build copy: the effective state derived from the Field
		// environment must never leak into the frozen props captured by closures.
		p := p
		fc := ReadFieldContext(cx)
		p.readOnly = fieldReadOnly(cx, p.readOnly)
		p.invalid = p.invalid || fc.Invalid
		th := cx.Theme()
		m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())

		cursor := core.CursorPointer
		if p.readOnly || p.disabled {
			cursor = core.CursorDefault
		}
		rootSB := core.NewStyle().
			Row().AlignItems(core.Center).Gap(m.gap + 2).
			MinHeight(m.checkboxMinH).
			Cursor(cursor).TextColor(core.ColorText).FontSize(m.fontSize).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
		if p.wrap && p.text != "" {
			rootSB.AlignItems(core.Start)
		}

		box := buildCheckboxBox(cx, th, m, &p)
		var textEl core.Element
		if p.text != "" {
			textEl = buildToggleLabelText(p.text, p.wrap, p.wrapLines)
		}

		d := core.Div(box, textEl).
			Disabled(p.disabled).
			Focusable(!p.disabled).
			InteractionScope(true).
			BlockActivation(p.readOnly)
		if p.onToggle != nil {
			next := p.state != checkboxChecked
			d.OnClick(func(ecx *core.Cx) { p.onToggle(ecx, next) })
		}
		if hasActionCall(p.action) {
			d.Action(p.action)
		}
		applyRootVisual(d, rootSB.Build(), p.common)

		var tri core.TriState
		switch p.state {
		case checkboxUnchecked:
			tri = core.TriStateFalse
		case checkboxChecked:
			tri = core.TriStateTrue
		case checkboxMixed:
			tri = core.TriStateMixed
		}
		sem := core.NewSemantics().
			Role(core.RoleCheckbox).
			Checked(tri).
			ReadOnly(p.readOnly).
			Invalid(p.invalid)
		if p.hasLabel {
			sem.Label(p.label)
		} else if p.text != "" {
			sem.Label(p.text)
		}
		fc.ApplyTo(sem, p.hasLabel || p.text != "")
		return core.WithSemantics(sem.Build(), d)
	})
	return applyShellIdentity(el, p.common.ident)
}
