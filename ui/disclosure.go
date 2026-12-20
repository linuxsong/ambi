package ui

// DisclosureElement is a single collapsible section with a clickable header
// button and controlled content. Create it with Disclosure().
type DisclosureElement struct {
	base
	title    string
	expanded bool
	content  Element
	onToggle func(cx *Cx, expanded bool)
}

func (*DisclosureElement) isElement() {}

// Disclosure returns a disclosure control showing title and, when expanded is
// true, its content. Like Checkbox and Tree it does not change state by itself:
// handle OnToggle and pass the updated expanded value on the next render.
//
// Lowering produces a Column whose header button has ID "title" (role button,
// Expanded state) and whose expanded content is wrapped in a Div with ID
// "content" (<id>/title and <id>/content/<childID>). Collapsed content is not
// lowered into the node or semantic trees. Agents and accessibility use expand
// and collapse on the header button.
func Disclosure(id, title string, expanded bool) *DisclosureElement {
	return &DisclosureElement{base: base{id: id}, title: title, expanded: expanded}
}

// OnToggle runs fn with the requested state when the user activates the header
// button via click, Enter, Space, Agent expand/collapse, or accessibility.
func (d *DisclosureElement) OnToggle(fn func(cx *Cx, expanded bool)) *DisclosureElement {
	d.onToggle = fn
	return d
}

// Content sets the element shown when expanded. Setting it replaces any
// previous content; passing nil (or a typed nil) clears it.
func (d *DisclosureElement) Content(content Element) *DisclosureElement {
	if isNilElement(content) {
		content = nil
	}
	d.content = content
	return d
}

// Disabled makes the disclosure control and its expanded content
// non-interactive.
func (d *DisclosureElement) Disabled(disabled bool) *DisclosureElement {
	d.disabled = disabled
	return d
}

func (d *DisclosureElement) lower(th *Theme) *DivElement {
	return d.lowerWithMetrics(th, effectiveMetrics(th, ControlSizeRegular, 1))
}

func (d *DisclosureElement) lowerDisclosure(b *builder) *DivElement {
	return d.lowerWithMetrics(b.th, b.controlMetrics(&d.style))
}

func (d *DisclosureElement) lowerWithMetrics(th *Theme, m controlMetrics) *DivElement {
	root := &DivElement{base: d.base}
	def := &Style{}
	def.Column().Gap(4).TextColor(th.Text).applyControlBodyDefaults(m.fontSize)
	root.defaults = def
	root.defStates = stateStyles{disabled: []func(*Style){func(s *Style) { s.Opacity(0.5) }}}

	icon := IconChevronForward
	if d.expanded {
		icon = IconChevronDown
	}
	title := Div().ID("title").Expanded(d.expanded).
		Child(Icon(icon).FontSize(max(10, m.fontSize-2)).TextColor(th.TextMuted).Shrink(0), Text(d.title).Truncate())
	title.role = RoleButton
	title.label, title.hasLabel = d.title, true
	title.focusable, title.presentational = true, true
	titleDef := &Style{}
	titleDef.Row().AlignItems(Center).Gap(m.gap).MinHeight(m.minHeight).PaddingX(m.fieldPadX).
		Radius(m.radius).TextColor(th.Text).Cursor(CursorPointer).Shrink(0)
	th.fastTransition(titleDef)
	title.defaults = titleDef
	title.defStates = stateStyles{
		hover:    []func(*Style){func(s *Style) { s.Background(th.SurfaceHover) }},
		active:   []func(*Style){func(s *Style) { s.Background(th.SurfaceActive) }},
		disabled: []func(*Style){func(s *Style) { s.Cursor(CursorDefault) }},
	}
	if expanded, onToggle := d.expanded, d.onToggle; onToggle != nil {
		title.onClick = func(cx *Cx) { onToggle(cx, !expanded) }
	}
	root.children = append(root.children, title)

	if d.expanded && d.content != nil {
		body := Div().ID("content").Column().
			Enter(Fade).EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter}).
			Exit(Fade).ExitTiming(Timing{Duration: th.durationFast(), Easing: th.EasingExit}).
			Child(d.content)
		root.children = append(root.children, body)
	}
	return root
}
