package ui

// GroupBoxVariant selects the visual surface treatment of a GroupBox.
type GroupBoxVariant uint8

const (
	// GroupBoxOutline draws a bordered container without a surface background fill (default).
	GroupBoxOutline GroupBoxVariant = iota
	// GroupBoxFilled draws a bordered container with Theme.Surface background fill.
	GroupBoxFilled
)

// GroupBoxElement is a labeled grouping container with RoleGroup semantics,
// an optional header row (title, description, trailing slot), a bordered body,
// and an optional external footer note. Create it with GroupBox().
type GroupBoxElement struct {
	base
	title          string
	description    string
	footer         string
	headerTrailing Element
	variant        GroupBoxVariant
	children       []Element
}

func (*GroupBoxElement) isElement() {}

// GroupBox returns a grouping container with the given title. A non-empty
// title sets RoleGroup's accessible name.
func GroupBox(title string) *GroupBoxElement {
	return &GroupBoxElement{title: title}
}

// Variant selects GroupBoxOutline (default) or GroupBoxFilled.
func (e *GroupBoxElement) Variant(v GroupBoxVariant) *GroupBoxElement {
	if v != GroupBoxFilled {
		v = GroupBoxOutline
	}
	e.variant = v
	return e
}

// Description sets secondary explanatory text below the title.
func (e *GroupBoxElement) Description(text string) *GroupBoxElement {
	e.description = text
	return e
}

// HeaderTrailing places an element (such as an action button) at the end of
// the header row. Pass nil to clear it.
func (e *GroupBoxElement) HeaderTrailing(el Element) *GroupBoxElement {
	if isNilElement(el) {
		el = nil
	}
	e.headerTrailing = el
	return e
}

// Footer sets muted helper text shown outside and below the bordered body.
func (e *GroupBoxElement) Footer(text string) *GroupBoxElement {
	e.footer = text
	return e
}

// Child appends elements into the GroupBox body; nil elements are skipped.
func (e *GroupBoxElement) Child(children ...Element) *GroupBoxElement {
	for _, c := range children {
		if c != nil && !isNilElement(c) {
			e.children = append(e.children, c)
		}
	}
	return e
}

func (e *GroupBoxElement) lowerGroupBox(b *builder) *DivElement {
	th := b.th
	root := &DivElement{base: e.base}
	root.role = RoleGroup
	if !root.hasLabel && e.title != "" {
		root.label, root.hasLabel = e.title, true
	}
	if e.description != "" && (root.sem == nil || root.sem.description == "") {
		root.ownAttrs().description = e.description
	}
	def := &Style{}
	def.Column().Gap(6).TextColor(th.Text)
	root.defaults = def

	if e.title != "" || e.description != "" || e.headerTrailing != nil {
		header := Div().Row().AlignItems(Center).JustifyContent(SpaceBetween).Gap(8)
		textCol := Div().Column().Gap(2).Grow(1).MinWidth(0)
		if e.title != "" {
			textCol.Child(Text(e.title).Bold())
		}
		if e.description != "" {
			textCol.Child(Text(e.description).TextColor(th.TextMuted).TextRole(TextRoleCaption))
		}
		header.Child(textCol)
		if e.headerTrailing != nil {
			header.Child(e.headerTrailing)
		}
		root.Child(header)
	}

	body := Div().Column().Gap(8).Border(1, th.Border).Radius(th.Radius).Padding(12)
	if e.variant == GroupBoxFilled {
		body.defaults = new(Style).defaultBg(th.Surface)
	}
	body.Child(e.children...)
	root.Child(body)

	if e.footer != "" {
		root.Child(Text(e.footer).TextColor(th.TextMuted).TextRole(TextRoleCaption))
	}
	return root
}
