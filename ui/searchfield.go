package ui

import "github.com/linuxsong/ambi/internal/layout"

// RoleSearchBox is the semantic role of a SearchField.
const RoleSearchBox Role = "searchbox"

// SearchFieldElement is a single-line search input. Create it with SearchField.
// It supports the editing and styling methods of TextField except Secure.
// For passwords use TextField().Secure(); Private redacts a search from Agents.
type SearchFieldElement struct {
	base
	value       string
	bind        *fieldBinding
	placeholder string
	readOnly    bool
	onChange    func(cx *Cx, value string)
	onSubmit    func(cx *Cx)
	onPaste     func(cx *Cx, formats DataFormat) bool
	action      ActionCall

	suggestions       []string
	hasSuggestions    bool
	suggestionContent func(cx *Cx, index int, state OptionState) Element
}

func (*SearchFieldElement) isElement() {}

// SearchField returns a controlled search field showing value. Handle OnChange
// to update the query, or pass "" with Bind(*Value[string]). Enter submits the
// current query, including an empty query. Escape first dismisses suggestions,
// then clears a nonempty editable query. Escape on an empty or read-only field
// reaches its enclosing window.
func SearchField(id, value string) *SearchFieldElement {
	return &SearchFieldElement{base: base{id: id}, value: value}
}

// Bind connects the search field to v for two-way reactive updates anchored to
// this field rather than its enclosing View. Pass "" as the initial value when
// using Bind; setting both a non-empty initial value and Bind is a frame error.
func (s *SearchFieldElement) Bind(v *Value[string]) *SearchFieldElement {
	if v == nil {
		s.bind = nil
		return s
	}
	if s.bind == nil {
		s.bind = &fieldBinding{el: s, bind: v}
	} else {
		s.bind.bind = v
	}
	return s
}

func (s *SearchFieldElement) fieldBind() *fieldBinding { return s.bind }
func (s *SearchFieldElement) initialText() string      { return s.value }
func (s *SearchFieldElement) fieldKindName() string    { return "SearchField" }
func (s *SearchFieldElement) lowerResolved(b *builder, scope, value string, bind *Value[string]) *DivElement {
	b.noViewReuse()
	return s.lowerFrameWith(b, scope, value, bind)
}

// Suggestions sets the application's current matches. Typing or pressing Down
// opens the list when matches exist. Accepting one changes the query, then submits it.
func (s *SearchFieldElement) Suggestions(options []string) *SearchFieldElement {
	s.suggestions, s.hasSuggestions = options, true
	return s
}

// SuggestionContent sets a display-only builder for the rows from Suggestions.
// The suggestion strings still label the rows and are written to the query
// when chosen. Pass nil to restore the default text.
func (s *SearchFieldElement) SuggestionContent(fn func(cx *Cx, index int, state OptionState) Element) *SearchFieldElement {
	s.suggestionContent = fn
	return s
}

// Placeholder sets the hint shown while the query is empty.
func (s *SearchFieldElement) Placeholder(text string) *SearchFieldElement {
	s.placeholder = text
	return s
}

// Label sets the semantic label.
func (s *SearchFieldElement) Label(label string) *SearchFieldElement {
	s.label, s.hasLabel = label, true
	return s
}

// Invalid marks the search field as having failed validation.
func (s *SearchFieldElement) Invalid(invalid bool) *SearchFieldElement {
	s.setInvalid(invalid)
	return s
}

// Disabled makes the search field non-interactive.
func (s *SearchFieldElement) Disabled(disabled bool) *SearchFieldElement {
	s.disabled = disabled
	return s
}

// ReadOnly keeps the query selectable and submittable while preventing edits.
func (s *SearchFieldElement) ReadOnly(readOnly bool) *SearchFieldElement {
	s.readOnly = readOnly
	return s
}

// OnChange runs fn immediately after each committed edit.
func (s *SearchFieldElement) OnChange(fn func(cx *Cx, value string)) *SearchFieldElement {
	s.onChange = fn
	return s
}

// OnSubmit runs fn when the user submits a query.
func (s *SearchFieldElement) OnSubmit(fn func(cx *Cx)) *SearchFieldElement { s.onSubmit = fn; return s }

// Action dispatches call when the user submits a query.
func (s *SearchFieldElement) Action(call ActionCall) *SearchFieldElement { s.action = call; return s }

// OnPaste runs fn before a paste. Returning true replaces the default text paste.
func (s *SearchFieldElement) OnPaste(fn func(cx *Cx, formats DataFormat) bool) *SearchFieldElement {
	s.onPaste = fn
	return s
}

func (s *SearchFieldElement) lowerFrameWith(b *builder, scope, value string, bind *Value[string]) *DivElement {
	m := b.controlMetrics(&s.style)
	d := (&TextFieldElement{base: s.base, value: value, placeholder: s.placeholder, readOnly: s.readOnly,
		onChange: s.onChange, onSubmit: s.onSubmit, onPaste: s.onPaste, action: s.action}).lowerWithMetrics(b.th, value, bind, m, b.formReadOnly())
	d.role = RoleSearchBox
	// Row places the icon at the field’s inline start and clear at its end.
	d.defaults.Row().AlignItems(Center).Gap(4)
	if s.hasSuggestions {
		b.suggestingField(d, scope, s.suggestions, nil, s.suggestionContent)
	} else if d.id != "" {
		if cs, ok := b.state(joinID(scope, d.id)).comp.(*comboState); ok {
			cs.close()
		}
	}
	return d
}

// layoutSearchField places the editing area between the field's accessories.
// Its actual bounds are shared by painting, pointer input and the input method.
func (b *builder) layoutSearchField(n *node) {
	fieldID := n.id
	iconSize := b.controlMetrics(nil).fontSize
	children := []Element{
		Icon(IconSearch).FontSize(iconSize).Shrink(0).TextColor(b.th.TextMuted),
		Div().Width(160).MinWidth(0).Grow(1).AlignSelf(Stretch),
	}
	if n.value != "" && !n.disabled && !n.tf.readOnly {
		th := b.th
		clear := Div().ID("clear").Role(RoleButton).Label(b.appStrings().ClearSearch).Width(22).Shrink(0).
			AlignSelf(Stretch).AlignItems(Center).JustifyContent(Center).Radius(th.Radius).
			Cursor(CursorPointer).HoverStyle(func(style *Style) { style.Background(th.SurfaceHover) }).
			ActiveStyle(func(style *Style) { style.Background(th.SurfaceActive) }).
			OnClick(func(cx *Cx) {
				if field := cx.w.presented.byID.get(fieldID); field != nil && cx.w.setFocus(fieldID, false) {
					cx.w.clearSearch(field)
				}
			}).Child(Icon(IconClose).FontSize(iconSize))
		children = append(children, clear)
	}
	kids := make([]layout.NodeID, 0, len(children))
	for _, child := range children {
		c := b.build(child, n, n.owner, n.scope, n.ts, n.disabled)
		if c == nil {
			return
		}
		n.children = append(n.children, c)
		kids = append(kids, c.lid)
	}
	n.lid = b.layoutNode(n, toLayoutStyle(&n.style, n.ts.layoutDirection), nil, kids...)
}

// fieldBox returns the area available for the editable text. In a search
// field this is the flex item between the leading icon and the clear button.
func (n *node) fieldBox() Rect {
	if n.role == RoleSearchBox {
		return n.children[1].bounds
	}
	return n.contentBox()
}

// replaceSearch writes a user edit, preserving both the old text and its
// selection in the single-line editor's undo history.
func (w *windowRuntime) replaceSearch(n *node, value string) {
	ed := w.fieldEdit(n)
	if ed == nil {
		return
	}
	v := sanitizeLine(value)
	if v == ed.text {
		return
	}
	ed.record(editOther)
	ed.selectAll()
	ed.insert(v)
	w.fieldChanged(n, ed)
}

func (w *windowRuntime) clearSearch(n *node) {
	// A click within the focused field leaves the input method composing.
	if w.composing {
		return
	}
	w.replaceSearch(n, "")
	if n.tf.combo != nil {
		n.tf.combo.state.close()
	}
}

// escapeSearch handles the field's Escape steps before window-level dismissals.
func (w *windowRuntime) escapeSearch(n *node) bool {
	if n == nil || n.role != RoleSearchBox || n.tf == nil || n.disabled || n.tf.readOnly {
		return false
	}
	if c := n.tf.combo; c != nil && c.state.open && len(c.options) > 0 {
		c.state.close()
		w.refreshField(n, causeEvent)
		return true
	}
	if ed := w.fieldEdit(n); ed != nil && ed.text != "" {
		w.clearSearch(n)
		return true
	}
	return false
}
