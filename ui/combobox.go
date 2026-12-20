package ui

import (
	"slices"
	"strconv"
	"strings"
)

// ComboboxElement is a text field suggesting values while the user types.
// Create it with Combobox().
type ComboboxElement struct {
	base
	value       string
	bind        *fieldBinding
	suggestions []string
	placeholder string
	readOnly    bool
	onChange    func(cx *Cx, value string)
	onSelect    func(cx *Cx, index int)
	onSubmit    func(cx *Cx)

	suggestionContent func(cx *Cx, index int, state OptionState) Element
}

func (*ComboboxElement) isElement() {}

// Combobox returns a controlled text field showing value with suggestions
// listed below it (autocomplete). Handle OnChange to update the text, or pass
// "" with Bind(*Value[string]). The app filters suggestions: compute them from
// the current text in Render, or fetch them in a task. The list shows while
// the field has focus, once the user typed or pressed Down, when suggestions
// is not empty. Up and Down highlight a suggestion; Enter or a click puts it
// in the field, calling OnChange and then OnSelect with its index in
// suggestions. Escape closes the list. Focus stays in the field (the APG
// combobox pattern), and the text need not be a suggestion.
//
// To Agents and accessibility it is an editable combobox: the value is the
// text and the options are the suggestions; set_value takes any text and
// also selects the suggestion equal to it.
func Combobox(id, value string, suggestions []string) *ComboboxElement {
	return &ComboboxElement{base: base{id: id}, value: value, suggestions: suggestions}
}

// Bind connects the combobox to v for two-way reactive updates anchored to
// this field rather than its enclosing View. Pass "" as the initial value when
// using Bind; setting both a non-empty initial value and Bind is a frame error.
func (c *ComboboxElement) Bind(v *Value[string]) *ComboboxElement {
	if v == nil {
		c.bind = nil
		return c
	}
	if c.bind == nil {
		c.bind = &fieldBinding{el: c, bind: v}
	} else {
		c.bind.bind = v
	}
	return c
}

func (c *ComboboxElement) fieldBind() *fieldBinding { return c.bind }
func (c *ComboboxElement) initialText() string      { return c.value }
func (c *ComboboxElement) fieldKindName() string    { return "Combobox" }
func (c *ComboboxElement) lowerResolved(b *builder, scope, value string, bind *Value[string]) *DivElement {
	b.noViewReuse()
	return c.lowerFrameWith(b, scope, value, bind)
}

// Placeholder sets the hint shown while the field is empty.
func (c *ComboboxElement) Placeholder(text string) *ComboboxElement { c.placeholder = text; return c }

// SuggestionContent sets a display-only builder for suggestion rows. The
// suggestion strings still label the rows and are written to the field when
// chosen. Pass nil to restore the default text.
func (c *ComboboxElement) SuggestionContent(fn func(cx *Cx, index int, state OptionState) Element) *ComboboxElement {
	c.suggestionContent = fn
	return c
}

// OnChange runs fn when the text changes: typed, or a suggestion chosen.
func (c *ComboboxElement) OnChange(fn func(cx *Cx, value string)) *ComboboxElement {
	c.onChange = fn
	return c
}

// OnSelect runs fn with the index in suggestions of the suggestion chosen,
// after OnChange.
func (c *ComboboxElement) OnSelect(fn func(cx *Cx, index int)) *ComboboxElement {
	c.onSelect = fn
	return c
}

// OnSubmit runs fn on Enter when no suggestion is highlighted.
func (c *ComboboxElement) OnSubmit(fn func(cx *Cx)) *ComboboxElement { c.onSubmit = fn; return c }

// ReadOnly shows the text selectable and copyable but not editable, without
// suggestions.
func (c *ComboboxElement) ReadOnly(readOnly bool) *ComboboxElement { c.readOnly = readOnly; return c }

// Disabled makes the field non-interactive.
func (c *ComboboxElement) Disabled(disabled bool) *ComboboxElement { c.disabled = disabled; return c }

// Label sets the semantic label.
func (c *ComboboxElement) Label(label string) *ComboboxElement {
	c.label, c.hasLabel = label, true
	return c
}

// Invalid marks the combobox as having failed validation.
func (c *ComboboxElement) Invalid(invalid bool) *ComboboxElement { c.setInvalid(invalid); return c }

// comboSpec makes a text field a combobox.
type comboSpec struct {
	options  []string                   // immutable snapshot, shared while the results stay equal
	revision uint64                     // distinguishes replacement rows in an open popup
	onChange func(cx *Cx, value string) // the app's
	onSelect func(cx *Cx, index int)
	state    *comboState
	content  func(cx *Cx, index int, state OptionState) Element
	// activeDescendant is the ID of the built highlight, frozen for this frame.
	activeDescendant string
}

// comboState is whether a combobox's list is open and its highlighted
// suggestion (-1: none).
type comboState struct {
	open   bool
	active int
}

// comboRows is the number of suggestions the list shows without scrolling.
const comboRows = 8

func (c *ComboboxElement) lowerFrameWith(b *builder, scope, value string, bind *Value[string]) *DivElement {
	m := b.controlMetrics(&c.style)
	d := (&TextFieldElement{base: c.base, value: value, placeholder: c.placeholder, readOnly: c.readOnly,
		onSubmit: c.onSubmit, onChange: c.onChange}).lowerWithMetrics(b.th, value, bind, m, b.formReadOnly())
	d.role = RoleComboBox
	b.suggestingField(d, scope, c.suggestions, c.onSelect, c.suggestionContent)
	return d
}

func (s *comboState) close() { s.open, s.active = false, -1 }

// suggestingField connects an editor to its window-local suggestion list.
func (b *builder) suggestingField(d *DivElement, scope string, options []string, onSelect func(*Cx, int),
	content func(*Cx, int, OptionState) Element) {
	full := joinID(scope, d.id)
	var cs *comboState
	if d.id != "" {
		st := b.state(full)
		cs, _ = st.comp.(*comboState)
		if cs == nil {
			cs = &comboState{active: -1}
			st.comp = cs
		}
	} else {
		cs = &comboState{active: -1}
	}
	if b.w.focus != full || d.tf.readOnly || d.disabled {
		cs.close()
	}
	spec := &comboSpec{onChange: d.tf.onChange, onSelect: onSelect, state: cs, content: content}
	var previous *comboSpec
	n := b.w.presentedNode(full)
	if n != nil && n.tf != nil {
		previous = n.tf.combo
	}
	changed := previous == nil || !slices.Equal(previous.options, options)
	if changed {
		spec.options = slices.Clone(options)
		cs.active = -1
	} else {
		spec.options = previous.options
	}
	if previous != nil && cs.open && n.expanded == 2 {
		spec.revision = previous.revision
		if changed {
			// Pointer capture follows an ID across commits. Retire the old
			// rows so releasing a press cannot pick a replacement by index.
			spec.revision++
		}
	}
	d.tf.onChange = func(cx *Cx, v string) {
		cs.open, cs.active = true, -1
		if spec.onChange != nil {
			spec.onChange(cx, v)
		}
	}
	d.Expanded(false)
	d.tf.combo = spec
	if !d.tf.readOnly {
		d.tf.onKey = func(cx *Cx, e KeyEvent) bool { return spec.key(cx, full, e) }
	}
}

func (c *comboSpec) rowID(i int) string {
	id := strconv.Itoa(i)
	if c.revision != 0 {
		id += "-" + strconv.FormatUint(c.revision, 10)
	}
	return id
}

// key handles the list keys of combobox full.
func (c *comboSpec) key(cx *Cx, full string, e KeyEvent) bool {
	cs, n := c.state, len(c.options)
	if e.Mods != 0 {
		return false
	}
	switch e.Key {
	case "down", "up", "pagedown", "pageup":
		if n == 0 {
			return e.Key == "down" || e.Key == "up" // the caret stays
		}
		switch {
		case !cs.open || cs.active < 0:
			cs.active = 0
			if e.Key == "up" || e.Key == "pageup" {
				cs.active = n - 1
			}
		case e.Key == "down":
			cs.active = min(cs.active+1, n-1)
		case e.Key == "up":
			cs.active = max(cs.active-1, 0)
		case e.Key == "pagedown":
			cs.active = min(cs.active+comboRows, n-1)
		default:
			cs.active = max(cs.active-comboRows, 0)
		}
		cs.open = true
		cx.ScrollIntoView(joinID(full, "suggestions/"+c.rowID(cs.active)), ScrollOptions{})
		return true
	case "enter":
		if cs.open && cs.active >= 0 && cs.active < n {
			c.accept(cx, full, cs.active)
			return true
		}
		if field := cx.w.presented.byID.get(full); field.role != RoleSearchBox {
			cs.close()
		}
	}
	return false
}

// highlightSuggestion moves the highlight for a native request while the
// editing focus stays in the field.
func (w *windowRuntime) highlightSuggestion(row *node) {
	a := row.attrs
	if a == nil || a.suggestionFor == "" || a.suggestionFor != w.focus || w.composing {
		return
	}
	field := w.focusedNode()
	if field == nil || field.tf == nil || field.tf.combo == nil {
		return
	}
	combo, index := field.tf.combo, a.index
	if !combo.state.open || index < 0 || index >= len(combo.options) || combo.state.active == index {
		return
	}
	combo.state.active = index
	cx := w.nodeContext(field)
	cx.ScrollIntoView(row.id, ScrollOptions{})
	cx.Notify()
}

// accept puts suggestion i in the field.
func (c *comboSpec) accept(cx *Cx, full string, i int) {
	if i < 0 || i >= len(c.options) {
		return
	}
	text := c.options[i]
	field := cx.w.presented.byID.get(full)
	if field == nil || field.tf == nil || field.tf.combo != c {
		return
	}
	if field.role == RoleSearchBox {
		cx.w.replaceSearch(field, text)
		cx.w.submitField(field)
		return
	}
	c.state.close()
	var after func(cx *Cx)
	if c.onSelect != nil {
		after = func(cx *Cx) { c.onSelect(cx, i) }
	}
	cx.w.commitFieldText(field, text, causeEvent, true, after)
	cx.w.markDirty()
}

// comboLayer adds the open suggestion list of focused combobox n to the
// frame's layers, below the field and at least as wide.
func (b *builder) comboLayer(n *node, owner View) {
	c, w := n.tf.combo, b.w
	if c == nil {
		return
	}
	if n.disabled || n.isHidden() {
		c.state.close() // includes disabling or hiding an ancestor
		return
	}
	if n.id == "" || w.focus != n.id || !c.state.open || len(c.options) == 0 || w.composing {
		return
	}
	n.expanded = 2 // Publish expanded only when this frame actually shows the list.
	th, full := b.th, n.id
	m := b.controlMetricsForNode(n)
	list := Div().ID("suggestions").Column().PaddingY(4).Background(th.Surface).Border(1, th.Border).Radius(m.radius).
		Shadow(shadowMdPreset).MaxHeight(comboRows*m.menuRowMinH+10).OverflowYScroll().Role(RoleList).Label(b.appStrings().Suggestions).
		Enter(popupEnter).EffectOrigin(0.5, 0).
		EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter})
	var cx *Cx
	query := ""
	if c.content != nil {
		cx = b.buildNodeContext(n)
	} else {
		query = strings.ToLower(strings.TrimSpace(n.value))
	}
	for i, opt := range c.options {
		i := i
		id := c.rowID(i)
		highlighted := i == c.state.active
		row := Div().ID(id).Row().AlignItems(Center).PaddingX(m.selectPadX).Shrink(0).
			Role(RoleRow).Label(opt).Selected(highlighted).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) { c.accept(cx, full, i) })
		if c.content != nil {
			row.MinHeight(m.menuRowMinH)
			row.presentational = true
			row.localChild(verifyValue(w, "suggestion content:"+full+"/"+id, func() Element {
				return c.content(cx, i, OptionState{Highlighted: highlighted})
			}))
		} else {
			label := Text(opt)
			if match, ok := optionMatch(opt, query); ok && match.End > match.Start {
				label = Rich(MatchedSpans(opt, []TextRange{match}, func(s TextSpan) TextSpan { return s.FontWeight(Semibold) })...)
			}
			row.MinHeight(m.menuRowMinH).Child(label.Truncate().Grow(1))
		}
		a := row.attrs()
		a.suggestionFor, a.index = full, i
		if highlighted {
			c.activeDescendant = joinID(full, "suggestions/"+id)
			row.Background(th.Selection).HoverStyle(func(s *Style) { s.Background(th.Selection) })
		}
		list.Child(row)
	}
	layer := Anchored(list).MatchWidth().Gap(2).OnDismiss(func(cx *Cx) {
		c.state.close()
		cx.w.markDirty()
	})
	ts := textStyle{color: th.Text, size: m.fontSize, weight: Regular, family: th.FontFamily.id, layoutDirection: n.ts.layoutDirection, lang: n.ts.lang, fixedTextScale: n.ts.fixedTextScale}
	b.deferLayer(deferredLayer{el: layer, anchor: n, owner: owner, scope: n.id, ts: ts})
}
