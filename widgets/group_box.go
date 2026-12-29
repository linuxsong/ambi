package widgets

import (
	"slices"

	"github.com/linuxsong/ambi/core"
)

// GroupBoxVariant selects the visual surface treatment of a GroupBox body.
type GroupBoxVariant uint8

const (
	// GroupBoxOutline draws a bordered container without a surface fill (default).
	GroupBoxOutline GroupBoxVariant = iota
	// GroupBoxFilled draws a bordered container backed by ColorSurface.
	GroupBoxFilled
)

var (
	groupBoxRootStyle      = core.NewStyle().Column().Gap(6).TextColor(core.ColorText).Build()
	groupBoxHeaderRowStyle = core.NewStyle().Row().AlignItems(core.Center).JustifyContent(core.SpaceBetween).Gap(8).Build()
	groupBoxTextColStyle   = core.NewStyle().Column().Gap(2).Grow(1).MinWidth(0).Build()
	groupBoxTitleStyle     = core.NewStyle().Bold().Build()
	groupBoxMutedCaption   = core.NewStyle().TextColor(core.ColorTextMuted).TextRole(core.TextRoleCaption).Build()
)

// GroupBoxElement configures a labeled grouping container with RoleGroup
// semantics, an optional header row, a bordered body, and an optional footer.
type GroupBoxElement struct {
	common         commonConfig
	title          string
	description    string
	footer         string
	headerTrailing core.Element
	variant        GroupBoxVariant
	children       []core.Element
	label          string
	hasLabel       bool
}

type groupBoxProps struct {
	common            commonConfig
	title             string
	description       string
	footer            string
	headerTrailing    core.Element
	hasHeaderTrailing bool
	variant           GroupBoxVariant
	children          []core.Element
	label             string
	hasLabel          bool
}

// GroupBox returns a grouping container builder with title and body children.
func GroupBox(title string, children ...core.Element) *GroupBoxElement {
	return &GroupBoxElement{
		title:    title,
		children: children,
	}
}

// Variant selects GroupBoxOutline (default) or GroupBoxFilled.
func (e *GroupBoxElement) Variant(v GroupBoxVariant) *GroupBoxElement {
	if e == nil {
		return nil
	}
	if v != GroupBoxFilled {
		v = GroupBoxOutline
	}
	e.variant = v
	return e
}

// Description sets secondary explanatory text below the title.
func (e *GroupBoxElement) Description(text string) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.description = text
	return e
}

// HeaderTrailing places a single element at the trailing end of the header row.
func (e *GroupBoxElement) HeaderTrailing(el core.Element) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.headerTrailing = el
	return e
}

// Footer sets muted helper text rendered below the bordered body.
func (e *GroupBoxElement) Footer(text string) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.footer = text
	return e
}

// Child appends elements into the GroupBox body while preserving all logical slots.
func (e *GroupBoxElement) Child(children ...core.Element) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.children = append(e.children, children...)
	return e
}

// Label sets the explicit accessible label for the RoleGroup root, overriding title.
func (e *GroupBoxElement) Label(label string) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the GroupBox root.
func (e *GroupBoxElement) Style(styles ...core.Style) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the GroupBox root.
func (e *GroupBoxElement) Paint(b core.PaintBindings) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the GroupBox root node.
func (e *GroupBoxElement) Ref(r *core.Ref) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the GroupBox root as privacy-sensitive.
func (e *GroupBoxElement) Private() *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the GroupBox root.
func (e *GroupBoxElement) ID(id string) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the GroupBox shell.
func (e *GroupBoxElement) ScopeID(scope string) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the GroupBox shell.
func (e *GroupBoxElement) Key(key string) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the GroupBox shell.
func (e *GroupBoxElement) GlobalKey(key core.GlobalKey) *GroupBoxElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the GroupBox builder into an immutable core.Element.
func (e *GroupBoxElement) Element() core.Element {
	if e == nil {
		return nil
	}
	trailing, hasTrailing := core.SingleSlot(e.headerTrailing)
	p := groupBoxProps{
		common:            e.common.freeze(),
		title:             e.title,
		description:       e.description,
		footer:            e.footer,
		headerTrailing:    trailing,
		hasHeaderTrailing: hasTrailing,
		variant:           e.variant,
		children:          slices.Clone(e.children),
		label:             e.label,
		hasLabel:          e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		m := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

		var header core.Element
		if p.title != "" || p.description != "" || p.hasHeaderTrailing {
			var titleEl, descEl core.Element
			if p.title != "" {
				titleEl = core.WithSemantics(hiddenSem, core.Text(p.title).Style(groupBoxTitleStyle))
			}
			if p.description != "" {
				descEl = core.WithSemantics(hiddenSem, core.Text(p.description).Style(groupBoxMutedCaption))
			}
			textCol := core.Div(titleEl, descEl).Style(groupBoxTextColStyle)
			var trailEl core.Element
			if p.hasHeaderTrailing {
				trailEl = p.headerTrailing
			}
			header = core.Div(textCol, trailEl).Style(groupBoxHeaderRowStyle)
		}

		bodySB := core.NewStyle().Column().Gap(8).
			Border(1, core.ColorBorder).
			Radius(m.radius).
			Padding(12)
		if p.variant == GroupBoxFilled {
			bodySB.DefaultBackground(core.ColorSurface)
		}
		body := core.Div(p.children...).Style(bodySB.Build())

		var footerEl core.Element
		if p.footer != "" {
			footerEl = core.Text(p.footer).Style(groupBoxMutedCaption)
		}

		root := core.Div(header, body, footerEl)
		applyRootVisual(root, groupBoxRootStyle, p.common)

		sem := core.NewSemantics().Role(core.RoleGroup)
		name := p.title
		if p.hasLabel {
			name = p.label
		}
		if name != "" {
			sem.Label(name)
		}
		if p.description != "" {
			sem.Description(p.description)
		}
		return core.WithSemantics(sem.Build(), root)
	})
	return applyShellIdentity(el, p.common.ident)
}
