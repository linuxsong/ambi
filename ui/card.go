package ui

// CardElement is a lightweight surface container with optional semantic
// elevation and interactive click/focus behavior. Create it with Card().
type CardElement struct {
	base
	elevated    bool
	interactive bool
	onClick     func(cx *Cx)
	children    []Element
}

func (*CardElement) isElement() {}

// Card returns a flat surface container backed by Theme.Surface with a border,
// corner radius, and padding.
func Card() *CardElement {
	return &CardElement{}
}

// ID sets the card's element ID. Interactive cards using OnClick require an ID.
func (e *CardElement) ID(id string) *CardElement {
	e.id = id
	return e
}

// Elevated enables or disables semantic raised elevation (ElevationRaised).
// When false, the card uses an opaque built-in Theme.Surface background.
// Explicit Style.Elevation, Style.Background, or Style.Shadow overrides win.
func (e *CardElement) Elevated(elevated bool) *CardElement {
	e.elevated = elevated
	return e
}

// Interactive marks the card as focusable with hover and focus border
// highlighting even without an OnClick handler.
func (e *CardElement) Interactive(interactive bool) *CardElement {
	e.interactive = interactive
	return e
}

// OnClick makes the card clickable and focusable (defaulting to RoleButton)
// and runs fn when activated. Pair it with ID.
func (e *CardElement) OnClick(fn func(cx *Cx)) *CardElement {
	e.onClick = fn
	return e
}

// Child appends child elements to the card; nil elements are skipped.
func (e *CardElement) Child(children ...Element) *CardElement {
	for _, c := range children {
		if c != nil && !isNilElement(c) {
			e.children = append(e.children, c)
		}
	}
	return e
}

func (e *CardElement) lowerCard(b *builder) *DivElement {
	if (e.onClick != nil || e.interactive) && e.id == "" {
		b.errorf("interactive Card needs an ID")
		return nil
	}
	th := b.th
	d := &DivElement{base: e.base, onClick: e.onClick}
	def := &Style{}
	def.Column().Gap(8).Padding(12).Radius(th.Radius).Border(1, th.Border).
		defaultBg(th.Surface).TextColor(th.Text)
	if e.elevated {
		def.Elevation(ElevationRaised)
	}
	if e.onClick != nil || e.interactive {
		d.focusable = true
		if e.onClick != nil && d.role == RoleNone {
			d.role = RoleButton
		}
		def.Cursor(CursorPointer)
		th.fastTransition(def)
		d.defStates = stateStyles{
			hover:    []func(*Style){func(s *Style) { s.BorderColor(th.Accent) }},
			focus:    []func(*Style){func(s *Style) { s.BorderColor(th.Accent) }},
			active:   []func(*Style){func(s *Style) { s.BorderColor(th.AccentActive) }},
			disabled: []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
		}
	}
	d.defaults = def
	d.children = e.children
	return d
}
