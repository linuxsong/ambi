package ui

import (
	"slices"
	"strconv"
	"strings"
)

// RoleComboBox is the semantic role of Select.
const RoleComboBox Role = "combobox"

// OptionState describes a Select option or an editable field suggestion.
type OptionState struct {
	// Selected reports whether the option is the Select's current value.
	// It is always false for Combobox and SearchField suggestions.
	Selected bool
	// Highlighted reports whether the keyboard highlight is on this option.
	// In an open non-searchable Select it follows Selected. The Select
	// trigger's content is never highlighted.
	Highlighted bool
}

// SelectElement is a dropdown choosing one of several options. Create it with
// Select().
type SelectElement struct {
	base
	options       []string
	selected      int
	searchable    bool
	onChange      func(cx *Cx, index int)
	optionContent func(cx *Cx, index int, state OptionState) Element
	valueContent  func(cx *Cx, index int, state OptionState) Element
}

func (*SelectElement) isElement() {}

// Select returns a dropdown showing options[selected]. Handle the user's
// choice in OnChange; the element does not change selection by itself.
// Pressing an open Select closes the dropdown immediately.
// While it has focus, Up and Down choose the option before or after, and
// typing letters chooses the next option starting with them (letters typed
// within a second of each other make one prefix).
// Its default minimum width is 80. Set Width to override it or
// MinWidth(0) to let the parent size it below that minimum.
func Select(id string, options []string, selected int) *SelectElement {
	return &SelectElement{base: base{id: id}, options: options, selected: selected}
}

// OnChange runs fn with the chosen option index.
func (s *SelectElement) OnChange(fn func(cx *Cx, index int)) *SelectElement {
	s.onChange = fn
	return s
}

// OptionContent sets a display-only content builder for dropdown rows.
// The string options still supply labels, search text, and typeahead.
// The builder also supplies the trigger's value unless ValueContent is set.
// Pass nil to restore the default row text.
func (s *SelectElement) OptionContent(fn func(cx *Cx, index int, state OptionState) Element) *SelectElement {
	s.optionContent = fn
	return s
}

// ValueContent sets the display-only content builder for the trigger's value.
// It runs only when there is a current option. Pass nil to use OptionContent
// or the default value text.
func (s *SelectElement) ValueContent(fn func(cx *Cx, index int, state OptionState) Element) *SelectElement {
	s.valueContent = fn
	return s
}

// Searchable puts a search field above the options when the list opens; it
// takes focus, and typing filters the options to those containing the text
// (ignoring case). Up and Down move the highlight among them, Enter chooses
// the highlighted one and Escape closes the list. For long option lists.
func (s *SelectElement) Searchable() *SelectElement { s.searchable = true; return s }

// Disabled makes the select non-interactive.
func (s *SelectElement) Disabled(disabled bool) *SelectElement { s.disabled = disabled; return s }

// Label sets the semantic label.
func (s *SelectElement) Label(label string) *SelectElement {
	s.label, s.hasLabel = label, true
	return s
}

// Invalid marks the select as having failed validation.
func (s *SelectElement) Invalid(invalid bool) *SelectElement { s.setInvalid(invalid); return s }

type selectSpec struct {
	options  []string
	onChange func(cx *Cx, index int)
	close    func()
}

// selectState is an open searchable Select's search text and highlighted
// option (an index of options, -1 for none).
type selectState struct {
	query  string
	active int
}

func (s *SelectElement) current() string {
	if s.selected >= 0 && s.selected < len(s.options) {
		return s.options[s.selected]
	}
	return ""
}

// optionMatch returns where query (lowercase) is in option ignoring case:
// the byte range in option, ok false when it is not. The range is empty
// when it cannot be mapped back (lowercasing changed the length).
func optionMatch(option, query string) (TextRange, bool) {
	if query == "" {
		return TextRange{}, true
	}
	lower := strings.ToLower(option)
	i := strings.Index(lower, query)
	if i < 0 {
		return TextRange{}, false
	}
	if len(lower) != len(option) {
		return TextRange{}, true
	}
	return TextRange{i, i + len(query)}, true
}

// lowerSelect builds the trigger button and, when open, the option layer.
// The open state lives in the element state of the select's full ID.
func (s *SelectElement) lowerSelect(b *builder, owner View, scope string, direction LayoutDirection) *DivElement {
	th, w := b.th, b.w
	full := joinID(scope, s.id)
	var st *elemState
	var ss *selectState
	if s.id != "" {
		// Select dispatch disables reuse before lowering; open state and handlers rebuild together.
		st = b.w.state(full)
		ss, _ = st.comp.(*selectState)
		if s.searchable && ss == nil {
			ss = &selectState{active: -1}
			st.comp = ss
		}
	}
	readOnly := b.formReadOnly()
	if readOnly && st != nil && st.open {
		st.setOpen(false)
		if w.focus != full && onOrIn(w.focus, full) {
			w.setFocus(full, false)
		}
	}
	searching := !readOnly && s.searchable && st != nil && st.open && !s.disabled
	// closeList closes the list; focus inside it (the search field) returns
	// to the trigger.
	closeList := func(keyboard bool) {
		st.setOpen(false)
		w.markDirty()
		if w.focus != full && onOrIn(w.focus, full) {
			w.setFocus(full, keyboard)
		}
	}
	d := &DivElement{base: s.base, focusable: true}
	d.role = RoleComboBox
	if readOnly {
		d.ownAttrs().semReadOnly = true
	} else {
		d.sel = &selectSpec{options: s.options, onChange: s.onChange}
		if st != nil {
			d.Expanded(st.open && !s.disabled)
			d.sel.close = func() { closeList(false) }
			d.onClick = func(cx *Cx) {
				if st.open {
					closeList(false)
					return
				}
				st.setOpen(true)
				w.markDirty()
				if ss != nil {
					ss.query, ss.active = "", s.selected
					cx.Focus(joinID(full, "search"))
				}
			}
		}
		// Up/Down and letters change the selection directly, like a native
		// popup button.
		cur, n, onChange, options := s.selected, len(s.options), s.onChange, s.options
		d.onKeyDown = func(cx *Cx, e KeyEvent) bool {
			if cx.w.focus != full || onChange == nil || n == 0 {
				return false // keys typed in the search field bubble here
			}
			var next int
			switch {
			case e.Mods == 0 && (e.Key == "up" || e.Key == "down"):
				next = cur + 1
				if e.Key == "up" {
					next = cur - 1
				}
			default:
				i, ok := cx.w.typeahead(full, e, n, cur, func(i int) string { return options[i] })
				if !ok {
					return false
				}
				next = i
			}
			if next >= 0 && next < n && next != cur {
				onChange(cx, next)
				if st != nil && st.open && !s.searchable {
					cx.ScrollIntoView(joinID(full, "options/opt"+strconv.Itoa(next)), ScrollOptions{})
				}
			}
			return true
		}
	}
	invalid := s.isInvalid()
	metrics := b.controlMetrics(&s.style)
	cursor := CursorPointer
	var hoverStates []func(*Style)
	if readOnly {
		cursor = CursorDefault
	} else {
		hoverStates = []func(*Style){func(s *Style) { s.Background(th.SurfaceHover) }}
	}
	def := &Style{}
	def.Row().AlignItems(Center).JustifyContent(SpaceBetween).Gap(metrics.gap+2).Height(metrics.minHeight).PaddingX(metrics.selectPadX).Radius(metrics.radius).
		Border(1, invalidBorderColor(th, invalid)).Background(th.Surface).TextColor(th.Text).applyControlBodyDefaults(metrics.fontSize).Cursor(cursor).
		MinWidth(80)
	th.fastTransition(def)
	d.defaults = def
	d.flags |= divSingleLineTextControl
	d.defStates = inputFocusStates(th, invalid,
		hoverStates,
		[]func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
	)
	// The value's box follows the control's start edge, while the text
	// inside it keeps its paragraph's base direction.
	var cx *Cx
	if s.optionContent != nil || s.valueContent != nil {
		cx = b.scopedCallbackContext(owner, "", s.style.layoutDirection.resolve(direction), th, false)
	}
	content := s.valueContent
	if content == nil {
		content = s.optionContent
	}
	var value Element
	if content != nil && s.selected >= 0 && s.selected < len(s.options) {
		box := Div().Row().AlignItems(Center).AlignSelf(Stretch).Shrink(1).MinWidth(0).OverflowHidden()
		box.presentational = true
		box.localChild(verifyValue(w, "select value:"+full, func() Element {
			return content(cx, s.selected, OptionState{Selected: true})
		}))
		value = box
	} else {
		value = (&TextElement{text: s.current()}).Truncate().MinWidth(0)
	}
	if readOnly {
		d.children = []Element{value}
		return d
	}
	d.children = []Element{value, Icon(IconChevronDown).FontSize(metrics.fontSize).TextColor(th.TextMuted).Shrink(0)}
	if st == nil || !st.open || s.disabled {
		return d
	}
	choose := func(cx *Cx, i int, keyboard bool) {
		closeList(keyboard)
		if searching && w.focus == "" {
			w.setFocus(full, keyboard) // the press on the option took it from the search field
		}
		if s.onChange != nil {
			s.onChange(cx, i)
		}
	}
	query := ""
	if searching {
		query = strings.ToLower(strings.TrimSpace(ss.query))
		if s.optionContent != nil {
			// Resolve the implicit first match before passing the highlight
			// to content builders, so it matches what Enter would choose.
			activeMatches := false
			if ss.active >= 0 && ss.active < len(s.options) {
				_, activeMatches = optionMatch(s.options[ss.active], query)
			}
			if !activeMatches {
				ss.active = slices.IndexFunc(s.options, func(option string) bool {
					_, matches := optionMatch(option, query)
					return matches
				})
			}
		}
	}
	list := Div().Column().PaddingY(4).MaxHeight(280).ID("options").OverflowYScroll()
	var shown []int // option indexes in the list
	for i, opt := range s.options {
		m, ok := optionMatch(opt, query)
		if !ok {
			continue
		}
		shown = append(shown, i)
		i := i
		id := "opt" + strconv.Itoa(i)
		selected := i == s.selected
		row := Div().ID(id).Row().AlignItems(Center).PaddingX(metrics.selectPadX).
			Role(RoleButton).Selected(selected).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) { choose(cx, i, false) })
		if s.optionContent != nil {
			state := OptionState{Selected: selected, Highlighted: selected}
			if searching {
				state.Highlighted = i == ss.active
			}
			row.MinHeight(metrics.menuRowMinH).Shrink(0).Label(opt)
			row.presentational = true
			row.localChild(verifyValue(w, "select option:"+full+"/"+id, func() Element {
				return s.optionContent(cx, i, state)
			}))
		} else {
			label := Text(opt)
			if m.End > m.Start {
				label = Rich(MatchedSpans(opt, []TextRange{m}, func(s TextSpan) TextSpan { return s.FontWeight(Semibold) })...)
			}
			row.MinHeight(metrics.menuRowMinH).Child(label.Truncate())
		}
		if selected {
			row.TextColor(th.Accent).Bold()
		}
		if searching && i == ss.active {
			row.Background(th.SurfaceHover)
		}
		list.Child(row)
	}
	var popup *DivElement
	if !searching {
		popup = list.Background(th.Surface).Border(1, th.Border).Radius(metrics.radius)
	} else {
		str := b.appStrings()
		if len(shown) == 0 {
			list.Child(Div().Row().AlignItems(Center).PaddingX(metrics.selectPadX).MinHeight(metrics.menuRowMinH).
				Child(Text(str.NoMatches).TextColor(th.TextMuted)))
		}
		if !slices.Contains(shown, ss.active) {
			ss.active = -1
			if len(shown) > 0 {
				ss.active = shown[0]
			}
		}
		search := (&TextFieldElement{base: base{id: "search"}, value: ss.query, placeholder: str.SearchPlaceholder,
			onChange: func(cx *Cx, v string) {
				ss.query = v
				ss.active = -1
				cx.w.markDirty()
			}}).lowerWithMetrics(th, ss.query, nil, metrics, false) // the first match, at the next build
		search.tf.dynamicValue = true
		search.Margin(4).Shrink(0)
		search.tf.onKey = func(cx *Cx, e KeyEvent) bool {
			if e.Key == KeyTab && e.Mods&^ModShift == 0 {
				closeList(true)
				w.tabFromSelect(full, e.Mods == ModShift)
				return true
			}
			if e.Mods != 0 {
				return false
			}
			at := slices.Index(shown, ss.active)
			switch e.Key {
			case "down", "up":
				if len(shown) == 0 {
					return true
				}
				if e.Key == "down" {
					at = min(at+1, len(shown)-1)
				} else {
					at = max(at-1, 0)
				}
				ss.active = shown[at]
				cx.ScrollIntoView(joinID(full, "options/opt"+strconv.Itoa(ss.active)), ScrollOptions{})
			case "enter":
				if at >= 0 {
					choose(cx, ss.active, true)
				}
			default:
				return false
			}
			return true
		}
		popup = Div().Column().Background(th.Surface).Border(1, th.Border).Radius(metrics.radius).Child(search, list)
	}
	popup.defaults = new(Style).applyControlBodyDefaults(metrics.fontSize)
	popupMotion(popup, th)
	layer := Anchored(popup).MatchWidth().OnDismiss(func(cx *Cx) { closeList(true) })
	layer.popup, layer.triggerID = true, full
	if searching {
		// The wrapper's animation identity must not change the search
		// field or option paths (D1129).
		layer.motionID = "select-popup"
		popup.attrs().exposure = semanticChildrenOnly
	}
	d.children = append(d.children, layer)
	return d
}

// The presented order still contains the closing search field. Move from
// the trigger without focusing the field again, even when wrapping around.
func (w *windowRuntime) tabFromSelect(full string, reverse bool) {
	if w.closed || w.focus != full {
		return
	}
	defer w.refAsk.userMovedFocus()
	f := w.presented
	trigger := f.byID.get(full)
	order := f.focusOrderWith(w.toolbarFocus)
	at := slices.Index(order, trigger)
	if at < 0 {
		if group := f.rovingTabOwner(trigger); group != nil {
			at = slices.IndexFunc(order, func(n *node) bool { return f.rovingTabOwner(n) == group })
		}
	}
	delta := 1
	if reverse {
		delta = -1
		at = max(at, 0)
	}
	all := w.app.effectiveFullKeyboardAccess()
	for step := 1; step <= len(order); step++ {
		target := order[(at+step*delta+len(order))%len(order)]
		if !f.contains(trigger, target) && (all || partialKeyboardFocusTarget(target)) {
			w.moveFocusTo(target)
			return
		}
	}
}
