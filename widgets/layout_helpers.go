package widgets

import "github.com/linuxsong/ambi/core"

var (
	spacerStyle = core.NewStyle().Grow(1).Shrink(1).Basis(0).Build()
	sepHoriz    = core.NewStyle().Height(1).AlignSelf(core.Stretch).Background(core.ColorBorder).Shrink(0).Build()
	sepVert     = core.NewStyle().Width(1).AlignSelf(core.Stretch).Background(core.ColorBorder).Shrink(0).Build()
)

// Spacer returns a flexible empty element that expands to fill remaining space
// along its parent flex container's main axis.
func Spacer() core.Element {
	return core.Div().Style(spacerStyle)
}

// SectionHeader returns a muted bold section heading carrying RoleHeading
// without a HeadingLevel (ADR-060).
func SectionHeader(title string) core.Element {
	return core.Func(func(cx *core.Cx) core.Element {
		m := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
		st := core.NewStyle().TextColor(core.ColorTextMuted).Bold().FontSize(m.fontSize).Build()
		sem := core.NewSemantics().Role(core.RoleHeading).Label(title).Build()
		return core.WithSemantics(sem, core.Text(title).Style(st))
	})
}

// SeparatorOrientation selects whether a Separator divides vertical or
// horizontal content.
type SeparatorOrientation uint8

const (
	// SeparatorHorizontal draws a 1 px horizontal divider (default).
	SeparatorHorizontal SeparatorOrientation = iota
	// SeparatorVertical draws a 1 px vertical divider.
	SeparatorVertical
)

// SeparatorElement configures a horizontal or vertical divider line.
type SeparatorElement struct {
	common      commonConfig
	orientation SeparatorOrientation
	semantic    bool
	label       string
}

type separatorProps struct {
	common      commonConfig
	orientation SeparatorOrientation
	semantic    bool
	label       string
}

// Separator returns a horizontal decorative divider builder.
func Separator() *SeparatorElement {
	return &SeparatorElement{}
}

// Vertical sets the separator orientation to SeparatorVertical.
func (e *SeparatorElement) Vertical() *SeparatorElement {
	if e == nil {
		return nil
	}
	e.orientation = SeparatorVertical
	return e
}

// Orientation sets the separator orientation; unknown values normalize to
// SeparatorHorizontal.
func (e *SeparatorElement) Orientation(o SeparatorOrientation) *SeparatorElement {
	if e == nil {
		return nil
	}
	if o != SeparatorVertical {
		o = SeparatorHorizontal
	}
	e.orientation = o
	return e
}

// Semantic controls whether the separator exports RoleSeparator to the
// semantic tree (default false: visually visible, semantically hidden).
func (e *SeparatorElement) Semantic(v bool) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.semantic = v
	return e
}

// Label sets the accessible label of the separator. A non-empty label also
// promotes the separator to semantic RoleSeparator.
func (e *SeparatorElement) Label(label string) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.label = label
	return e
}

// Style appends custom styles onto the separator root.
func (e *SeparatorElement) Style(styles ...core.Style) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the separator root.
func (e *SeparatorElement) Paint(b core.PaintBindings) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the separator root node.
func (e *SeparatorElement) Ref(r *core.Ref) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the separator root as privacy-sensitive.
func (e *SeparatorElement) Private() *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the separator root.
func (e *SeparatorElement) ID(id string) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the separator shell.
func (e *SeparatorElement) ScopeID(scope string) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the separator shell.
func (e *SeparatorElement) Key(key string) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the separator shell.
func (e *SeparatorElement) GlobalKey(key core.GlobalKey) *SeparatorElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the builder into an immutable core.Element.
func (e *SeparatorElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := separatorProps{
		common:      e.common.freeze(),
		orientation: e.orientation,
		semantic:    e.semantic,
		label:       e.label,
	}
	el := core.Func(func(*core.Cx) core.Element {
		defStyle := sepHoriz
		semOrient := core.OrientationHorizontal
		if p.orientation == SeparatorVertical {
			defStyle = sepVert
			semOrient = core.OrientationVertical
		}
		d := applyRootVisual(core.Div(), defStyle, p.common)
		if !p.semantic && p.label == "" {
			return core.WithSemantics(hiddenSem, d)
		}
		sb := core.NewSemantics().Role(core.RoleSeparator).Orientation(semOrient)
		if p.label != "" {
			sb.Label(p.label)
		}
		return core.WithSemantics(sb.Build(), d)
	})
	return applyShellIdentity(el, p.common.ident)
}
