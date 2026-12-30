package widgets

import (
	"slices"

	"github.com/linuxsong/ambi/core"
)

// CardElement configures a bordered surface container with optional semantic
// elevation and interactive click/focus behavior.
type CardElement struct {
	common      commonConfig
	children    []core.Element
	elevated    bool
	interactive bool
	onClick     func(*core.Cx)
	action      core.ActionCall
	disabled    bool
	label       string
	hasLabel    bool
}

type cardProps struct {
	common      commonConfig
	children    []core.Element
	elevated    bool
	interactive bool
	onClick     func(*core.Cx)
	action      core.ActionCall
	disabled    bool
	label       string
	hasLabel    bool
}

// Card returns a surface container builder containing children.
func Card(children ...core.Element) *CardElement {
	return &CardElement{children: children}
}

// Child appends child elements to the card while preserving all logical slots.
func (e *CardElement) Child(children ...core.Element) *CardElement {
	if e == nil {
		return nil
	}
	e.children = append(e.children, children...)
	return e
}

// Elevated enables or disables semantic raised elevation (core.ElevationRaised).
func (e *CardElement) Elevated(elevated bool) *CardElement {
	if e == nil {
		return nil
	}
	e.elevated = elevated
	return e
}

// Interactive marks the card as focusable with hover and focus highlights even
// without an OnClick or Action handler.
func (e *CardElement) Interactive(interactive bool) *CardElement {
	if e == nil {
		return nil
	}
	e.interactive = interactive
	return e
}

// OnClick attaches a primary click callback, promoting the card to RoleButton
// and making it focusable.
func (e *CardElement) OnClick(fn func(*core.Cx)) *CardElement {
	if e == nil {
		return nil
	}
	e.onClick = fn
	return e
}

// Action attaches a trigger ActionCall, promoting the card to RoleButton and
// making it focusable.
func (e *CardElement) Action(call core.ActionCall) *CardElement {
	if e == nil {
		return nil
	}
	e.action = call
	return e
}

// Disabled disables the card and its descendants.
func (e *CardElement) Disabled(disabled bool) *CardElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Label sets the explicit accessible label on the card.
func (e *CardElement) Label(label string) *CardElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the card root.
func (e *CardElement) Style(styles ...core.Style) *CardElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the card root.
func (e *CardElement) Paint(b core.PaintBindings) *CardElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the card root node.
func (e *CardElement) Ref(r *core.Ref) *CardElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the card root as privacy-sensitive.
func (e *CardElement) Private() *CardElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the card root.
func (e *CardElement) ID(id string) *CardElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the card shell.
func (e *CardElement) ScopeID(scope string) *CardElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the card shell.
func (e *CardElement) Key(key string) *CardElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the card shell.
func (e *CardElement) GlobalKey(key core.GlobalKey) *CardElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the card builder into an immutable core.Element.
func (e *CardElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := cardProps{
		common:      e.common.freeze(),
		children:    slices.Clone(e.children),
		elevated:    e.elevated,
		interactive: e.interactive,
		onClick:     e.onClick,
		action:      e.action,
		disabled:    e.disabled,
		label:       e.label,
		hasLabel:    e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		th := cx.Theme()
		hasActivate := p.onClick != nil || hasActionCall(p.action)
		isInteractive := p.interactive || hasActivate

		sb := core.NewStyle().
			Column().Gap(8).Padding(12).
			Radius(th.Radius).
			Border(1, core.ColorBorder).
			DefaultBackground(core.ColorSurface).
			TextColor(core.ColorText)
		if p.elevated {
			sb.Elevation(core.ElevationRaised)
		}
		if isInteractive {
			if !p.disabled {
				sb.Cursor(core.CursorPointer)
			}
			sb.HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
		}
		d := core.Div(p.children...).Disabled(p.disabled)
		if isInteractive {
			d.Focusable(!p.disabled)
		}
		if p.onClick != nil {
			d.OnClick(p.onClick)
		}
		if hasActionCall(p.action) {
			d.Action(p.action)
		}
		applyRootVisual(d, sb.Build(), p.common)

		if hasActivate {
			sem := core.NewSemantics().Role(core.RoleButton)
			if p.hasLabel {
				sem.Label(p.label)
			}
			return core.WithSemantics(sem.Build(), d)
		}
		if p.label != "" {
			sem := core.NewSemantics().Role(core.RoleGroup).Label(p.label).Build()
			return core.WithSemantics(sem, d)
		}
		return d
	})
	return applyShellIdentity(el, p.common.ident)
}
