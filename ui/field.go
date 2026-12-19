package ui

// FieldElement is a form field: a visible label above a control, with a
// description or an error below it. Create it with Field().
type FieldElement struct {
	base
	labelText   string
	description string
	errorText   string
	control     Element
	required    bool
}

func (*FieldElement) isElement() {}

// Field returns a form field showing label above control, for any single
// control: TextField, TextArea, Select, Slider, Checkbox, a RadioGroup and
// so on. The field describes the control to Agents and accessibility
// rather than adding nodes of its own: the label names the control unless
// it has a name (Label, or the text of a Checkbox, Radio or Button), the
// shown description or error becomes its description, and Required and
// Error mark it required and invalid. A click on the label focuses the
// control, or the first control in it that takes Tab focus (a RadioGroup's
// selected radio), as an HTML label does; the control needs an ID for that.
//
//	ui.Field("Email", ui.TextField("email", v.email).OnChange(func(cx *ui.Cx, s string) { v.email = s }).Placeholder("name@example.com")).
//		Required().
//		Description("Used to sign in").
//		Error(v.emailError) // shown instead of the description when set
//
// The framework does not validate: the application checks the value and
// sets Error. Style setters apply to the field's column. A Field has no ID
// and takes no Ref; set them on the control.
func Field(label string, control Element) *FieldElement {
	return &FieldElement{labelText: label, control: control}
}

// Required marks the control as required: the label shows an asterisk and
// the control's semantic node has required set.
func (f *FieldElement) Required() *FieldElement { f.required = true; return f }

// Description sets help text shown below the control; it becomes the
// control's description.
func (f *FieldElement) Description(text string) *FieldElement { f.description = text; return f }

// Error sets the validation error shown below the control in place of the
// description; when it is not empty the control is invalid and the error is
// its description. Pass "" when the value is valid.
func (f *FieldElement) Error(text string) *FieldElement { f.errorText = text; return f }

// baseOf returns the shared attributes of an element that has them (every
// framework element but Embed and components).
type baseOf interface{ baseRef() *base }

func (b *base) baseRef() *base { return b }

// lowerField returns the field's container and merges its label, description
// and state into the control's semantic attributes. scope is the scope the
// field is declared in (the control's).
func (f *FieldElement) lowerField(b *builder, scope string) *DivElement {
	if f.ref != nil {
		b.errorf("Field %q takes no Ref: set it on the control", f.labelText)
		return nil
	}
	if b.formLayout() == FormLayoutHorizontal {
		return f.lowerHorizontalField(b, scope)
	}
	th := b.th
	d := &DivElement{base: f.base}
	def := &Style{}
	def.Column().Gap(4) // defaults: the field's own setters (Row, Gap) win
	d.defaults = def
	var labelAttrs *semAttrs
	if f.labelText != "" {
		label := &DivElement{presentational: true}
		label.Row().FontWeight(Medium)
		label.Child(Text(f.labelText))
		if f.required {
			label.Child(Text(" *").TextColor(th.Danger))
		}
		labelAttrs = label.attrs()
		d.Child(label)
	}
	d.Child(f.fieldControl(f.control, scope, labelAttrs))
	if note := f.fieldNote(th); note != nil {
		d.Child(note)
	}
	return d
}

func (f *FieldElement) lowerHorizontalField(b *builder, scope string) *DivElement {
	th := b.th
	m := b.controlMetrics(&f.style)
	d := &DivElement{base: f.base}
	def := &Style{}
	def.Row().AlignItems(Start).Gap(12)
	d.defaults = def

	labelW := b.formLabelWidth()
	var labelAttrs *semAttrs
	labelSlot := &DivElement{presentational: true}
	if f.labelText != "" {
		labelSlot.Row().AlignItems(Center).Width(labelW).Shrink(0).MinHeight(m.minHeight).FontWeight(Medium)
		if f.required {
			labelSlot.Child(Rich(Span(f.labelText), Span(" *").TextColor(th.Danger)).Shrink(1).MinWidth(0))
		} else {
			labelSlot.Child(Text(f.labelText).Shrink(1).MinWidth(0))
		}
		labelAttrs = labelSlot.attrs()
	} else {
		labelSlot.Width(labelW).Shrink(0)
	}
	d.Child(labelSlot)

	right := Div().Column().Gap(4).Grow(1).MinWidth(0)
	right.Child(f.fieldControl(f.control, scope, labelAttrs))
	if note := f.fieldNote(th); note != nil {
		right.Child(note)
	}
	d.Child(right)
	return d
}

func (f *FieldElement) fieldNote(th *Theme) *DivElement {
	text, color := f.description, th.TextMuted
	if text == "" && f.errorText == "" {
		return nil
	}
	if f.errorText != "" {
		text, color = f.errorText, th.Danger
	}
	// Presentational: the text is the control's description already.
	note := &DivElement{presentational: true}
	note.TextColor(color).TextRole(TextRoleCaption)
	note.Child(Text(text))
	return note
}

// Each label owns its attributes for this build. A transparent theme scope
// resolves its target only when the control following the label is built.
func (f *FieldElement) fieldControl(control Element, scope string, label *semAttrs) Element {
	if themed, ok := control.(*themeScopeEl); ok && themed != nil {
		local := *themed
		local.fieldControl = func(root Element) Element { return f.fieldControl(root, scope, label) }
		return &local
	}
	if bo, ok := control.(baseOf); ok && !isNilElement(control) {
		cb := bo.baseRef()
		if !cb.hasLabel && f.labelText != "" && !namedByContent(control) {
			cb.label, cb.hasLabel = f.labelText, true
		}
		a := cb.ownAttrs()
		switch {
		case f.errorText != "":
			a.description = f.errorText
		case f.description != "":
			a.description = f.description
		}
		a.required = a.required || f.required
		a.invalid = a.invalid || f.errorText != ""
		if label != nil && cb.id != "" {
			label.labelFor = joinID(scope, cb.id)
		}
	}
	return control
}

// contentNamed is implemented by controls that may be named by their own
// visible text or content rather than an enclosing Field's label.
type contentNamed interface {
	namedByContent() bool
}

// namedByContent reports whether control is named by the text it shows.
func namedByContent(control Element) bool {
	if c, ok := control.(contentNamed); ok {
		return c.namedByContent()
	}
	return false
}

// labelTarget returns the control a press on hit focuses through a Field
// label (see Field), or nil.
func labelTarget(f *frame, hit *node) *node {
	for n := hit; n != nil; n = f.parent(n) {
		if n.attrs == nil || n.attrs.labelFor == "" {
			if n.isBusy() || n.layer != nil {
				return nil
			}
			continue
		}
		c := f.byID.get(n.attrs.labelFor)
		switch {
		case c == nil || c.disabled || c.isHidden() || f.blocked(c):
			return nil
		case c.takesFocus():
			return c
		case c.sub&subFocus == 0:
			return nil
		}
		var first *node
		f.eachFocusIn(c, rovingFilter{}, nil, func(m *node) bool { first = m; return false })
		return first
	}
	return nil
}
