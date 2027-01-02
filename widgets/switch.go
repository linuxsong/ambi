package widgets

import "github.com/linuxsong/ambi/core"

// SwitchElement configures an independent on/off toggle switch control.
type SwitchElement struct {
	common    commonConfig
	checked   bool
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
}

type switchProps struct {
	common    commonConfig
	checked   bool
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
}

// Switch returns a controlled toggle switch builder reflecting checked.
func Switch(checked bool) *SwitchElement {
	return &SwitchElement{checked: checked}
}

// Text sets the visible label displayed beside the switch track.
func (e *SwitchElement) Text(text string) *SwitchElement {
	if e == nil {
		return nil
	}
	e.text = text
	return e
}

// Wrap enables multi-line wrapping for Text, optionally capping visible lines.
func (e *SwitchElement) Wrap(maxLines ...int) *SwitchElement {
	if e == nil {
		return nil
	}
	e.wrap = true
	e.wrapLines = normalizeWrapLines(maxLines)
	return e
}

// OnToggle sets the toggle callback receiving the requested next checked state.
func (e *SwitchElement) OnToggle(fn func(*core.Cx, bool)) *SwitchElement {
	if e == nil {
		return nil
	}
	e.onToggle = fn
	return e
}

// Action attaches a trigger ActionCall invoked after OnToggle.
func (e *SwitchElement) Action(call core.ActionCall) *SwitchElement {
	if e == nil {
		return nil
	}
	e.action = call
	return e
}

// Disabled disables the switch and removes it from focus order.
func (e *SwitchElement) Disabled(disabled bool) *SwitchElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly makes the switch focusable yet blocks physical and semantic toggling.
func (e *SwitchElement) ReadOnly(readOnly bool) *SwitchElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Invalid marks the switch as having failed validation with a danger border.
func (e *SwitchElement) Invalid(invalid bool) *SwitchElement {
	if e == nil {
		return nil
	}
	e.invalid = invalid
	return e
}

// Label sets the explicit accessible label, suppressing collectText even when empty.
func (e *SwitchElement) Label(label string) *SwitchElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the switch root.
func (e *SwitchElement) Style(styles ...core.Style) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the switch root.
func (e *SwitchElement) Paint(b core.PaintBindings) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the switch root node.
func (e *SwitchElement) Ref(r *core.Ref) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the switch root as privacy-sensitive.
func (e *SwitchElement) Private() *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the switch root.
func (e *SwitchElement) ID(id string) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the switch shell.
func (e *SwitchElement) ScopeID(scope string) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the switch shell.
func (e *SwitchElement) Key(key string) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the switch shell.
func (e *SwitchElement) GlobalKey(key core.GlobalKey) *SwitchElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func buildSwitchTrack(m controlMetrics, p *switchProps) core.Element {
	knobSize := m.switchHeight - 4
	knob := core.Div().Style(core.NewStyle().
		Width(knobSize).Height(knobSize).Radius(knobSize / 2).
		Background(core.ColorKnob).Shrink(0).Build())

	sb := core.NewStyle().
		Width(m.switchWidth).Height(m.switchHeight).Shrink(0).
		Radius(m.switchHeight / 2).
		Row().AlignItems(core.Center)
	if p.checked {
		sb.JustifyContent(core.End).Background(core.ColorAccentFill)
	} else {
		sb.JustifyContent(core.Start).Background(core.ColorBorderStrong)
	}
	if p.invalid {
		sb.Padding(1).Border(1, core.ColorDanger)
	} else {
		sb.Padding(2)
	}
	if !p.readOnly {
		if p.checked {
			sb.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive) })
		} else {
			sb.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorTextMuted) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorTextMuted) })
		}
	}
	return core.IgnorePointer(core.Div(knob).InheritInteractionState(true).Style(sb.Build()))
}

// Element freezes the Switch builder into an immutable core.Element.
func (e *SwitchElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := switchProps{
		common:    e.common.freeze(),
		checked:   e.checked,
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
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		// Work on a per-build copy: the effective state derived from the Field
		// environment must never leak into the frozen props captured by closures.
		p := p
		fc := ReadFieldContext(cx)
		p.readOnly = fieldReadOnly(cx, p.readOnly)
		p.invalid = p.invalid || fc.Invalid
		m := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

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

		track := buildSwitchTrack(m, &p)
		var textEl core.Element
		if p.text != "" {
			textEl = buildToggleLabelText(p.text, p.wrap, p.wrapLines)
		}

		d := core.Div(track, textEl).
			Disabled(p.disabled).
			Focusable(!p.disabled).
			InteractionScope(true).
			BlockActivation(p.readOnly)
		if p.onToggle != nil {
			next := !p.checked
			d.OnClick(func(ecx *core.Cx) { p.onToggle(ecx, next) })
		}
		if hasActionCall(p.action) {
			d.Action(p.action)
		}
		applyRootVisual(d, rootSB.Build(), p.common)

		tri := core.TriStateFalse
		if p.checked {
			tri = core.TriStateTrue
		}
		sem := core.NewSemantics().
			Role(core.RoleSwitch).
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
