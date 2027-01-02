package widgets

import "github.com/linuxsong/ambi/core"

var headerTitleTruncateStyle = core.NewStyle().Truncate().Shrink(1).MinWidth(0).Build()

// DisclosureElement configures a controlled collapsible section with a clickable
// header trigger button and optional expandable content.
type DisclosureElement struct {
	common   commonConfig
	title    string
	expanded bool
	content  core.Element
	onToggle func(cx *core.Cx, expanded bool)
	disabled bool
	label    string
	hasLabel bool
}

type disclosureProps struct {
	common     commonConfig
	title      string
	expanded   bool
	content    core.Element
	hasContent bool
	onToggle   func(cx *core.Cx, expanded bool)
	disabled   bool
	label      string
	hasLabel   bool
}

// Disclosure returns a controlled disclosure builder displaying title and, when
// expanded is true, its content.
func Disclosure(title string, expanded bool) *DisclosureElement {
	return &DisclosureElement{
		title:    title,
		expanded: expanded,
	}
}

// OnToggle registers a callback invoked with the requested expanded state when
// the user activates the header button via click, Enter, Space, or semantic
// expand/collapse actions.
func (e *DisclosureElement) OnToggle(fn func(cx *core.Cx, expanded bool)) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.onToggle = fn
	return e
}

// Content sets the single-slot element displayed when expanded. Setting it
// replaces any previous content; nil or core.Empty clears it.
func (e *DisclosureElement) Content(content core.Element) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.content = content
	return e
}

// Disabled disables only the disclosure header trigger button without physically
// disabling expanded Content. To disable the entire subtree including Content,
// disable Content or wrap Disclosure in a disabled container (e.g. core.Div(...).Disabled(true)).
func (e *DisclosureElement) Disabled(disabled bool) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Label sets an explicit accessible label on the disclosure header button.
// Passing "" suppresses the title fallback.
func (e *DisclosureElement) Label(label string) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the disclosure root.
func (e *DisclosureElement) Style(styles ...core.Style) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the disclosure root.
func (e *DisclosureElement) Paint(b core.PaintBindings) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the disclosure root node.
func (e *DisclosureElement) Ref(r *core.Ref) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the disclosure root as privacy-sensitive.
func (e *DisclosureElement) Private() *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the disclosure root and establishes
// the descendant path namespace for its title and content containers.
func (e *DisclosureElement) ID(id string) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the disclosure shell.
func (e *DisclosureElement) ScopeID(scope string) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the disclosure shell.
func (e *DisclosureElement) Key(key string) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the disclosure shell.
func (e *DisclosureElement) GlobalKey(key core.GlobalKey) *DisclosureElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func buildDisclosureTitleStyle(th *core.Theme, m controlMetrics, disabled bool) core.Style {
	sb := core.NewStyle().
		Row().AlignItems(core.Center).Gap(m.gap).
		MinHeight(m.minHeight).MinWidth(0).PaddingX(m.subtlePadX).
		Radius(m.radius).TextColor(core.ColorText).Shrink(0).
		FocusRing(core.FocusRingAuto).Transition(th.DurationFast)
	if disabled {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) })
	}
	sb.DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	return sb.Build()
}

func buildFadePanelStyle(th *core.Theme) core.Style {
	return core.NewStyle().
		Column().
		Enter(core.Fade).
		EnterTiming(core.Timing{}.Duration(th.DurationFast).Ease(th.EasingEnter)).
		Exit(core.Fade).
		ExitTiming(core.Timing{}.Duration(th.DurationFast).Ease(th.EasingExit)).
		Build()
}

// Element freezes the disclosure builder into an immutable core.Element.
func (e *DisclosureElement) Element() core.Element {
	if e == nil {
		return nil
	}
	content, hasContent := core.SingleSlot(e.content)
	p := disclosureProps{
		common:     e.common.freeze(),
		title:      e.title,
		expanded:   e.expanded,
		content:    content,
		hasContent: hasContent,
		onToggle:   e.onToggle,
		disabled:   e.disabled,
		label:      e.label,
		hasLabel:   e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		th := cx.Theme()
		m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
		idScope := p.common.ident.id

		chevronSize := max(float32(10), m.fontSize-2)
		chevron := chevronForwardCanvas(chevronSize)
		if p.expanded {
			chevron = menuChevronDownCanvas(chevronSize)
		}
		chevronWrap := core.Div(chevron).Style(
			core.NewStyle().Row().AlignItems(core.Center).TextColor(core.ColorTextMuted).Shrink(0).Build(),
		)

		titleDiv := core.Div(chevronWrap, core.Text(p.title).Style(headerTitleTruncateStyle)).
			Disabled(p.disabled).
			Focusable(!p.disabled).
			Style(buildDisclosureTitleStyle(th, m, p.disabled))
		if idScope != "" {
			titleDiv.ID("title")
		}
		if !p.disabled && p.onToggle != nil {
			titleDiv.OnClick(func(ecx *core.Cx) {
				p.onToggle(ecx, !p.expanded)
			})
		}

		sem := core.NewSemantics().
			Role(core.RoleButton).
			Expanded(p.expanded).
			PresentationalDescendants(true)
		if p.hasLabel {
			sem.Label(p.label)
		} else if p.title != "" {
			sem.Label(p.title)
		}
		titleEl := core.WithSemantics(sem.Build(), titleDiv)
		if idScope != "" {
			titleEl = core.WithScopeID(idScope, titleEl)
		}

		children := make([]core.Element, 1, 2)
		children[0] = titleEl
		if p.expanded && p.hasContent {
			contentChild := p.content
			if idScope != "" {
				contentChild = core.WithScopeID("content", contentChild)
			}
			contentDiv := core.Div(contentChild).Style(buildFadePanelStyle(th))
			var contentEl core.Element = contentDiv
			if idScope != "" {
				contentDiv.ID("content")
				contentEl = core.WithScopeID(idScope, contentDiv)
			}
			children = append(children, contentEl)
		}

		rootStyle := core.NewStyle().
			Column().Gap(4).
			TextColor(core.ColorText).FontSize(m.fontSize).
			Build()
		root := core.Div(children...)
		return applyRootVisual(root, rootStyle, p.common)
	})
	return applyShellIdentity(el, p.common.ident)
}
