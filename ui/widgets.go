package ui

import (
	"math"
	"slices"
)

type buttonEmphasis uint8

const (
	buttonEmphasisDefault buttonEmphasis = iota
	buttonEmphasisSubtle
	buttonEmphasisPrimary
)

// buttonExtra holds infrequently used ButtonElement fields so ButtonElement
// stays at 632 bytes (640 B size class) with tooltip still inline.
type buttonExtra struct {
	menu    menuSpec
	hasMenu bool
	content Element
}

// ButtonElement is a push button. Create it with Button().
type ButtonElement struct {
	base
	text    string
	onClick func(cx *Cx)
	action  ActionCall
	tooltip string
	icon    IconSource
	extra   *buttonExtra // Menu, Content

	onToggle          func(cx *Cx, checked bool)
	emphasis          buttonEmphasis
	destructive       bool
	loading           bool
	isToggle, checked bool // Checked
}

func (*ButtonElement) isElement() {}

func (b *ButtonElement) ensureExtra() *buttonExtra {
	if b.extra == nil {
		b.extra = &buttonExtra{}
	}
	return b.extra
}

func (b *ButtonElement) menuSpec() *menuSpec {
	if b.extra == nil || !b.extra.hasMenu {
		return nil
	}
	return &b.extra.menu
}

func (b *ButtonElement) contentElement() Element {
	if b.extra == nil {
		return nil
	}
	return b.extra.content
}

func (b *ButtonElement) namedByContent() bool { return b.text != "" || b.contentElement() != nil }

// Button returns a button with the given ID and label.
func Button(id, label string) *ButtonElement {
	return &ButtonElement{base: base{id: id}, text: label}
}

// OnClick runs fn when the button is activated.
func (b *ButtonElement) OnClick(fn func(cx *Cx)) *ButtonElement { b.onClick = fn; return b }

// Action dispatches call when the button is activated.
func (b *ButtonElement) Action(call ActionCall) *ButtonElement { b.action = call; return b }

// Disabled makes the button non-interactive.
func (b *ButtonElement) Disabled(disabled bool) *ButtonElement { b.disabled = disabled; return b }

// Icon shows a vector icon (built-in IconName, SVGIcon, or PathIcon) before the
// label. Pass nil (or IconName(0)) to remove it. With an empty label the button
// is a square icon button; give it a Label for Agents and accessibility.
func (b *ButtonElement) Icon(source IconSource) *ButtonElement {
	b.icon = normalizeIconSource(source)
	return b
}

// Content sets a display-only element shown in place of the default icon and
// label text. It replaces any previous content. Pass nil (or a typed nil) to
// restore the default icon and text. The button keeps its RoleButton semantics,
// focus, click, toggle, and menu behavior; supply Label when the content has no
// visible text. A Menu button's chevron is still shown only when the constructor
// label is non-empty, and overflow Toolbar menus use the constructor label or
// Label as the item title. Content must not contain interactive elements or
// input handlers.
func (b *ButtonElement) Content(content Element) *ButtonElement {
	if isNilElement(content) {
		if b.extra != nil {
			b.extra.content = nil
		}
		return b
	}
	b.ensureExtra().content = content
	return b
}

// Checked makes the button a toggle button (a bold or mute button, for
// example) showing whether it is on. Like a Checkbox it does not change by
// itself: handle OnToggle (or Action) and render the new state. Agents and
// accessibility see a button with a checked state and can toggle it.
func (b *ButtonElement) Checked(checked bool) *ButtonElement {
	b.isToggle, b.checked = true, checked
	return b
}

// OnToggle runs fn with the requested state when a toggle button (see
// Checked) is activated.
func (b *ButtonElement) OnToggle(fn func(cx *Cx, checked bool)) *ButtonElement {
	b.onToggle = fn
	return b
}

// Primary uses the accent color.
func (b *ButtonElement) Primary() *ButtonElement { b.emphasis = buttonEmphasisPrimary; return b }

// Subtle gives the button a borderless lightweight appearance with a
// transparent background that highlights on hover, press, or checked state.
// Primary and explicit style setters take precedence.
func (b *ButtonElement) Subtle() *ButtonElement {
	if b.emphasis != buttonEmphasisPrimary {
		b.emphasis = buttonEmphasisSubtle
	}
	return b
}

// Destructive marks an irreversible or dangerous action with the danger palette.
// Outside Subtle(), the button uses a solid danger fill. Combined with Subtle(),
// it renders borderless with danger text and subtle hover/press surfaces. In a
// Toolbar, Destructive() remains solid unless Subtle() is also set.
func (b *ButtonElement) Destructive() *ButtonElement { b.destructive = true; return b }

// Loading shows a spinner, publishes semantic busy state, and blocks
// activation without removing focusability or shifting width for text buttons.
func (b *ButtonElement) Loading(loading bool) *ButtonElement { b.loading = loading; return b }

// Label sets the semantic label (defaults to the visible text).
func (b *ButtonElement) Label(label string) *ButtonElement {
	b.label, b.hasLabel = label, true
	return b
}

// Tooltip shows text after the pointer rests on the button.
func (b *ButtonElement) Tooltip(text string) *ButtonElement { b.tooltip = text; return b }

func (b *ButtonElement) lower(th *Theme) *DivElement {
	return b.lowerButton(th, false)
}

func (b *ButtonElement) lowerButton(th *Theme, inToolbar bool) *DivElement {
	return b.lowerButtonScaled(th, inToolbar, 1)
}

func (b *ButtonElement) lowerButtonScaled(th *Theme, inToolbar bool, heightScale float32) *DivElement {
	return b.lowerButtonMetrics(th, inToolbar, effectiveMetrics(th, ControlSizeRegular, heightScale))
}

func (b *ButtonElement) lowerButtonMetrics(th *Theme, inToolbar bool, m controlMetrics) *DivElement {
	content := b.contentElement()
	d := &DivElement{base: b.base, onClick: b.onClick, action: b.action, focusable: true, tooltip: b.tooltip}
	d.role = RoleButton
	if !d.hasLabel && (b.text != "" || content == nil) {
		d.label, d.hasLabel = b.text, true
	}
	subtle := b.emphasis == buttonEmphasisSubtle || (inToolbar && b.emphasis == buttonEmphasisDefault && !b.destructive)
	solidPrimary := b.emphasis == buttonEmphasisPrimary && !b.destructive
	ctrlH := m.minHeight
	if content == nil && b.icon != nil && b.text == "" {
		ctrlH = m.baseHeight
	}
	def := &Style{}
	def.Row().AlignItems(Center).JustifyContent(Center).
		Radius(m.radius).TextColor(th.Text).applyControlBodyDefaults(m.fontSize).
		Cursor(CursorPointer).Shrink(0)
	if content != nil {
		def.MinHeight(ctrlH)
	} else {
		def.Height(ctrlH)
		if !(b.icon != nil && b.text == "") {
			d.flags |= divSingleLineTextControl
		}
	}
	if subtle {
		def.PaddingX(m.subtlePadX)
	} else {
		def.PaddingX(m.buttonPadX).Border(1, th.Border).Background(th.Surface)
	}
	th.fastTransition(def)
	fgColor := th.Text
	hover, active := th.SurfaceHover, th.SurfaceActive
	switch {
	case b.destructive && !subtle:
		def.Background(th.DangerFill).BorderColor(th.DangerFill).TextColor(th.DangerText)
		fgColor = th.DangerText
		hover, active = th.DangerHover, th.DangerActive
	case b.destructive && subtle:
		def.TextColor(th.Danger)
		fgColor = th.Danger
	case solidPrimary:
		def.Background(th.AccentFill).BorderColor(th.AccentFill).TextColor(th.AccentText)
		fgColor = th.AccentText
		hover, active = th.AccentHover, th.AccentActive
	}
	if b.isToggle {
		d.checkState = 1
		if b.checked {
			d.checkState = 2
			if b.destructive {
				// Composite over an opaque surface so contrast stays >= 4.5:1 inside Selection rows.
				baseSurface := blendColorOver(th.Surface, th.Background)
				if baseSurface.A == 0 {
					baseSurface = White
				}
				def.Background(blendColorOver(th.Danger.WithAlpha(0.12), baseSurface)).TextColor(th.Danger)
				fgColor = th.Danger
				if !subtle {
					def.BorderColor(th.Danger)
				}
				hover, active = blendColorOver(th.Danger.WithAlpha(0.16), baseSurface), th.SurfaceActive
			} else {
				def.Background(th.Selection).TextColor(th.Text)
				fgColor = th.Text
				if !subtle {
					def.BorderColor(th.Accent)
				}
				hover, active = th.Selection, th.SurfaceActive
			}
		}
		if next, onToggle := !b.checked, b.onToggle; onToggle != nil {
			d.toggle = func(cx *Cx) { onToggle(cx, next) }
		}
	}
	d.defaults = def
	if b.loading {
		def.Cursor(CursorDefault)
		d.st.hover = nil
		d.st.active = nil
		d.defStates = stateStyles{
			disabled: []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
		}
		d.ownAttrs().busy = true
	} else {
		d.defStates = stateStyles{
			hover:    []func(*Style){func(s *Style) { s.Background(hover) }},
			active:   []func(*Style){func(s *Style) { s.Background(active) }},
			disabled: []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
		}
	}
	spinColor := fgColor
	if b.style.set[0]&sTextColor != 0 {
		spinColor = b.style.textColor
	}
	loadingSpinner := func() *SpinnerElement {
		sp := Spinner().Size(m.fontSize + 2).TextColor(spinColor)
		sp.attrs().exposure = semanticHidden
		return sp
	}
	d.children = nil
	overlaySpinner := b.loading && (content != nil || b.icon == nil)
	if content != nil {
		wrap := Div().Row().AlignItems(Center).AlignSelf(Stretch).Shrink(1).MinWidth(0).
			OverflowHidden().Child(content)
		wrap.presentational = true
		if b.loading {
			wrap.Opacity(0)
		}
		d.children = append(d.children, wrap)
	} else {
		if b.icon != nil {
			def.Gap(m.gap)
			if b.text == "" {
				def.PaddingX(0).Width(m.baseHeight)
			}
			if b.loading {
				d.children = append(d.children, loadingSpinner())
			} else {
				d.children = append(d.children, Icon(b.icon).FontSize(m.fontSize+2))
			}
		}
		if b.text != "" || b.icon == nil {
			txt := (&TextElement{text: b.text}).Truncate()
			if overlaySpinner {
				txt.Opacity(0)
			}
			d.children = append(d.children, txt)
		}
	}
	if ms := b.menuSpec(); ms != nil {
		d.menu = ms
		if b.text != "" {
			def.Gap(m.gap)
			chevron := Icon(IconChevronDown).FontSize(m.fontSize - 1)
			if fgColor != th.Text || b.style.set[0]&sTextColor != 0 {
				chevron.TextColor(spinColor)
			} else {
				chevron.TextColor(th.TextMuted)
			}
			if overlaySpinner {
				chevron.Opacity(0)
			}
			d.children = append(d.children, chevron)
		}
	}
	if overlaySpinner {
		overlay := Div().Absolute().Inset(0).AlignItems(Center).JustifyContent(Center).Child(loadingSpinner())
		overlay.attrs().exposure = semanticHidden
		d.children = append(d.children, overlay)
	}
	return d
}

// CheckboxElement is a labeled checkbox. Create it with Checkbox().
type CheckboxElement struct {
	base
	checked   bool
	mixed     bool
	text      string
	onToggle  func(cx *Cx, checked bool)
	action    ActionCall
	isSwitch  bool
	wrap      bool
	wrapLines int32
}

func (*CheckboxElement) isElement() {}

func (c *CheckboxElement) namedByContent() bool { return c.text != "" }

// Checkbox returns a checkbox showing the given state. Handle changes with
// OnToggle or Action; the checkbox does not change state by itself.
// Its default minimum height is 20. Set Height to override it or
// MinHeight(0) to let the parent size it below that minimum.
func Checkbox(id string, checked bool) *CheckboxElement {
	return &CheckboxElement{base: base{id: id}, checked: checked}
}

// Text sets the visible label next to the box.
func (c *CheckboxElement) Text(label string) *CheckboxElement { c.text = label; return c }

// Mixed shows the mixed state, a dash, whatever the checked state: some of
// the items the checkbox stands for are checked ("select all" over a
// partly selected list). Toggling it checks it: OnToggle gets true. It is
// reported as checked false with mixed set. A Switch has no mixed state
// and ignores it.
func (c *CheckboxElement) Mixed(mixed bool) *CheckboxElement { c.mixed = mixed; return c }

// OnToggle runs fn with the requested new state when the user toggles.
func (c *CheckboxElement) OnToggle(fn func(cx *Cx, checked bool)) *CheckboxElement {
	c.onToggle = fn
	return c
}

// Action dispatches call when the user toggles.
func (c *CheckboxElement) Action(call ActionCall) *CheckboxElement { c.action = call; return c }

// Disabled makes the checkbox non-interactive.
func (c *CheckboxElement) Disabled(disabled bool) *CheckboxElement { c.disabled = disabled; return c }

// Label sets the semantic label (defaults to the visible text).
func (c *CheckboxElement) Label(label string) *CheckboxElement {
	c.label, c.hasLabel = label, true
	return c
}

// Invalid marks the checkbox (or switch) as having failed validation.
func (c *CheckboxElement) Invalid(invalid bool) *CheckboxElement { c.setInvalid(invalid); return c }

// Wrap lets the label wrap onto multiple lines when constrained in width,
// aligning the indicator with the center of the first line. The label then
// ignores MaxLines set on the control or its ancestors: maxLines alone limits
// it. Without arguments (or with a non-positive first argument) lines are
// unlimited; a positive first argument caps them, ending with an ellipsis.
func (c *CheckboxElement) Wrap(maxLines ...int) *CheckboxElement {
	c.wrap = true
	c.wrapLines = clampWrapLines(maxLines)
	return c
}

func clampWrapLines(maxLines []int) int32 {
	if len(maxLines) == 0 || maxLines[0] <= 0 {
		return 0
	}
	if maxLines[0] > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(maxLines[0])
}

func wrappedLabelText(label string, wrapLines int32) *TextElement {
	el := Text(label).Shrink(1).MinWidth(0)
	el.style.truncate = false
	el.style.set[0] |= sTruncate
	if wrapLines > 0 {
		el.MaxLines(int(wrapLines))
	} else {
		el.MaxLines(0)
	}
	return el
}

func invalidBorderColor(th *Theme, invalid bool) Color {
	if invalid {
		return th.Danger
	}
	return th.Border
}

func inputFocusStates(th *Theme, invalid bool, hover, disabled []func(*Style)) stateStyles {
	st := stateStyles{hover: hover, disabled: disabled}
	if !invalid {
		st.focus = []func(*Style){func(s *Style) { s.BorderColor(th.Accent) }}
	}
	return st
}

func (c *CheckboxElement) lower(th *Theme) *DivElement {
	return c.lowerWithMetrics(th, effectiveMetrics(th, ControlSizeRegular, 1), false)
}

func (c *CheckboxElement) lowerWithMetrics(th *Theme, m controlMetrics, readOnly bool) *DivElement {
	d := &DivElement{base: c.base, focusable: true}
	d.role = RoleCheckbox
	mixed := c.mixed && !c.isSwitch
	d.checkState = 1
	switch {
	case mixed:
		d.checkState = 3
	case c.checked:
		d.checkState = 2
	}
	cursor := CursorPointer
	if readOnly {
		cursor = CursorDefault
		d.ownAttrs().semReadOnly = true
	} else {
		d.action = c.action
		// Without OnToggle the checkbox is driven by its Action alone (and
		// Agents need only that action's capability).
		if next, onToggle := !(c.checked && !mixed), c.onToggle; onToggle != nil {
			d.toggle = func(cx *Cx) { onToggle(cx, next) }
		}
	}
	if !d.hasLabel && c.text != "" {
		d.label, d.hasLabel = c.text, true
	}
	def := &Style{}
	def.Row().AlignItems(Center).Gap(m.gap + 2).MinHeight(m.checkboxMinH).Cursor(cursor).TextColor(th.Text).applyControlBodyDefaults(m.fontSize)
	if c.wrap && c.text != "" {
		def.AlignItems(Start)
	}
	d.defaults = def
	d.defStates = stateStyles{disabled: []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }}}
	invalid := c.isInvalid()
	boxBorder := th.BorderStrong
	if invalid {
		boxBorder = th.Danger
	}
	box := Div().Size(m.checkboxSize).Shrink(0).Radius(th.RadiusSmall).Border(1, boxBorder).Background(th.Surface).
		AlignItems(Center).JustifyContent(Center)
	switch {
	case mixed:
		box.Background(th.AccentFill).BorderColor(th.AccentFill).
			Child(Div().Width(roundControlPx(m.checkboxSize / 2)).Height(2).Radius(pillRadius).Background(th.AccentText))
	case c.checked:
		box.Background(th.AccentFill).BorderColor(th.AccentFill).
			Child(Icon(IconCheck).FontSize(max(10, m.checkboxSize-4)).TextColor(th.AccentText))
	}
	if invalid && (mixed || c.checked) {
		box.BorderColor(th.Danger)
	}
	if c.isSwitch {
		d.role, box = RoleSwitch, switchBoxWithMetrics(th, c.checked, invalid, m.switchWidth, m.switchHeight)
	}
	d.children = []Element{box}
	if c.text != "" {
		if c.wrap {
			d.children = append(d.children, wrappedLabelText(c.text, c.wrapLines))
		} else {
			d.children = append(d.children, Text(c.text).Truncate())
		}
	}
	return d
}

// TextFieldElement is a single-line text input. Create it with TextField().
type TextFieldElement struct {
	base
	value       string
	bind        *fieldBinding
	placeholder string
	onSubmit    func(cx *Cx)
	action      ActionCall
	onChange    func(cx *Cx, value string)
	onPaste     func(cx *Cx, formats DataFormat) bool
	secure      bool
	readOnly    bool
}

func (*TextFieldElement) isElement() {}

// TextField returns a controlled single-line text input showing value. Handle
// OnChange to update the displayed text, or pass "" with Bind(*Value[string])
// for two-way reactive binding. Only committed input is reported (never IME
// preedit composition).
// Its default minimum width is 40. Set Width to override it or
// MinWidth(0) to let the parent size it below that minimum.
func TextField(id, value string) *TextFieldElement {
	return &TextFieldElement{base: base{id: id}, value: value}
}

// Bind connects the field to v for two-way reactive updates anchored to this
// field rather than its enclosing View. Pass "" as the initial value when
// using Bind; setting both a non-empty initial value and Bind is a frame error.
func (t *TextFieldElement) Bind(v *Value[string]) *TextFieldElement {
	if v == nil {
		t.bind = nil
		return t
	}
	if t.bind == nil {
		t.bind = &fieldBinding{el: t, bind: v}
	} else {
		t.bind.bind = v
	}
	return t
}

func (t *TextFieldElement) fieldBind() *fieldBinding { return t.bind }
func (t *TextFieldElement) initialText() string      { return t.value }
func (t *TextFieldElement) fieldKindName() string    { return "TextField" }
func (t *TextFieldElement) lowerResolved(b *builder, _ string, value string, bind *Value[string]) *DivElement {
	return t.lowerWithMetrics(b.th, value, bind, b.controlMetrics(&t.style), b.formReadOnly())
}

// Placeholder sets the hint shown while the value is empty.
func (t *TextFieldElement) Placeholder(s string) *TextFieldElement { t.placeholder = s; return t }

// OnSubmit runs fn when the user presses Enter.
func (t *TextFieldElement) OnSubmit(fn func(cx *Cx)) *TextFieldElement { t.onSubmit = fn; return t }

// Action dispatches call when the user presses Enter.
func (t *TextFieldElement) Action(call ActionCall) *TextFieldElement { t.action = call; return t }

// OnChange runs fn after every committed edit.
func (t *TextFieldElement) OnChange(fn func(cx *Cx, value string)) *TextFieldElement {
	t.onChange = fn
	return t
}

// OnPaste runs fn when the user pastes into the field (mod-v, Edit > Paste),
// before the default text paste, with the formats the clipboard holds.
// Returning true means fn handled the paste and no text is inserted; read
// the content with App.ReadClipboard, for example to attach an image.
func (t *TextFieldElement) OnPaste(fn func(cx *Cx, formats DataFormat) bool) *TextFieldElement {
	t.onPaste = fn
	return t
}

// Disabled makes the field read-only and unfocusable.
func (t *TextFieldElement) Disabled(disabled bool) *TextFieldElement { t.disabled = disabled; return t }

// Label sets the semantic label (defaults to the placeholder).
func (t *TextFieldElement) Label(label string) *TextFieldElement {
	t.label, t.hasLabel = label, true
	return t
}

// Invalid marks the field as having failed validation.
func (t *TextFieldElement) Invalid(invalid bool) *TextFieldElement { t.setInvalid(invalid); return t }

// ReadOnly makes the value unchangeable but, unlike Disabled, keeps the
// field focusable, its text selectable and copyable and its look: for
// values shown in a form that the user cannot edit (an ID, a generated
// key). Keys that would edit fall through to OnKeyDown and key bindings,
// no input method opens, Enter still submits, and Agents get read_only and
// no set_value.
func (t *TextFieldElement) ReadOnly(readOnly bool) *TextFieldElement { t.readOnly = readOnly; return t }

// Secure makes the field a password field. It shows one bullet per
// character instead of the text and does not copy or cut (paste works);
// on macOS, as in its own password fields, secure keyboard input is on
// while it is focused and only Roman input sources are allowed. Its value is never reported to Agents or
// accessibility (the semantic node has Secure set and no Value), and
// Agents need the Sensitive capability to set it. Multi-line secrets are
// not supported: TextArea has no Secure.
func (t *TextFieldElement) Secure() *TextFieldElement { t.secure = true; return t }

type textFieldSpec struct {
	value        string
	bind         *Value[string]
	placeholder  string
	onSubmit     func(cx *Cx)
	onChange     func(cx *Cx, value string)
	onPaste      func(cx *Cx, formats DataFormat) bool
	multiline    bool
	acceptsTab   bool // multi-line Tab indents and Shift-Tab unindents when editable
	secure       bool // password field (single-line only)
	readOnly     bool // selectable and copyable, not editable (drawn everywhere)
	dynamicValue bool // true for framework-internal dynamic drafts and List rows
	rows         int
	maxRows      int
	editor       *editorSpec // Editor: self-drawn everywhere, decorations, completion
	number       *numberSpec // NumberField: self-drawn everywhere
	// onKey sees keys before the editing keys (a searchable Select's
	// search field, a Combobox); a field with one is self-drawn everywhere.
	onKey      func(cx *Cx, e KeyEvent) bool
	onBlur     func(cx *Cx) bool
	combo      *comboSpec // Combobox
	boundaries []fieldBoundary
	propEpoch  uint64
}

func (t *TextFieldElement) lower(th *Theme) *DivElement {
	return t.lowerWith(th, t.value, nil)
}

func (t *TextFieldElement) lowerWith(th *Theme, value string, bind *Value[string]) *DivElement {
	return t.lowerWithScaled(th, value, bind, 1)
}

func (t *TextFieldElement) lowerWithScaled(th *Theme, value string, bind *Value[string], heightScale float32) *DivElement {
	return t.lowerWithMetrics(th, value, bind, effectiveMetrics(th, ControlSizeRegular, heightScale), false)
}

func (t *TextFieldElement) lowerWithMetrics(th *Theme, value string, bind *Value[string], m controlMetrics, formReadOnly bool) *DivElement {
	d := &DivElement{base: t.base, action: t.action, focusable: true}
	d.role = RoleTextField
	if !d.hasLabel {
		d.label, d.hasLabel = t.placeholder, t.placeholder != ""
	}
	d.tf = &textFieldSpec{value: value, bind: bind, placeholder: t.placeholder, onSubmit: t.onSubmit, onChange: t.onChange,
		onPaste: t.onPaste, secure: t.secure, readOnly: t.readOnly || formReadOnly}
	invalid := t.isInvalid()
	def := &Style{}
	def.Height(m.minHeight).PaddingX(m.fieldPadX).Radius(m.radius).Border(1, invalidBorderColor(th, invalid)).Background(th.Surface).
		TextColor(th.Text).applyControlBodyDefaults(m.fontSize).Cursor(CursorText).OverflowHidden().MinWidth(40)
	d.flags |= divSingleLineTextControl
	d.defaults = def
	d.defStates = inputFocusStates(th, invalid, nil, []func(*Style){func(s *Style) { s.Opacity(0.6).Cursor(CursorDefault) }})
	return d
}

// ListModel provides items for List. Key must be unique and stable per item.
type ListModel[T any] interface {
	Len() int         // number of items
	Key(i int) string // ID scope of row i (no "/")
	Item(i int) T     // item i, passed to the row function
}

type sliceModel[T any] struct {
	items []T
	key   func(T) string
}

func (m sliceModel[T]) Len() int         { return len(m.items) }
func (m sliceModel[T]) Key(i int) string { return m.key(m.items[i]) }
func (m sliceModel[T]) Item(i int) T     { return m.items[i] }

// Slice adapts a slice to ListModel using key to identify items.
func Slice[T any](items []T, key func(T) string) ListModel[T] {
	return sliceModel[T]{items: items, key: key}
}

// ListElement is a vertically scrolling, virtualized list. Create it with List().
type ListElement[T any] struct {
	base
	model       ListModel[T]
	row         func(cx *Cx, item T, index int) Element
	rowH        float32
	est         float32
	selected    int
	onSelect    func(cx *Cx, index int)
	selection   *Selection
	onSelChange func(cx *Cx)
	onActivate  func(cx *Cx, index int)
	onKeyDown   func(cx *Cx, e KeyEvent) bool
	onContext   func(cx *Cx, x, y float32)
	onScroll    func(cx *Cx, s ScrollInfo)
	typeahead   func(item T) string
	isHeader    func(index int) bool
	stick       bool
	focusable   bool
	tableRows   bool // this List owns the vertical axis of its Table
	popupMode   bool // rendered in an overlay without stealing focus
	popup       *popupListSpec
	// layoutKey changes when the row layout changes without the list
	// width changing (a table's column widths): measured heights are
	// dropped then.
	layoutKey string
	tree      *treeSpec // set by Tree
}

func (*ListElement[T]) isElement() {}

// List returns a virtualized list: only rows in or near the viewport (plus
// any focused offscreen row) are built. Each row is scoped by its key, so IDs
// inside rows only need to be unique within the row.
//
// Rows stack downward from row 0 after the top padding. With ColumnReverse
// row 0 is at the bottom and the rows stack upward, as the children of a
// ColumnReverse Div do: the list starts at offset 0 showing row 0 and
// scrolls up with negative offsets, and the selection keys move on screen
// (Up selects the row above, Home the top row).
func List[T any](id string, model ListModel[T], row func(cx *Cx, item T, index int) Element) *ListElement[T] {
	return &ListElement[T]{base: base{id: id}, model: model, row: row, selected: -1}
}

// RowHeight sets the uniform row height (default 32). It is ignored with
// EstimatedRowHeight.
func (l *ListElement[T]) RowHeight(h float32) *ListElement[T] { l.rowH = h; return l }

// EstimatedRowHeight gives each row the height of its content instead of
// a uniform RowHeight (chat messages, feeds, wrapped log lines). Rows are
// measured when they are built; rows not measured yet count as h tall.
// Measurements are kept by row key, so inserting or reordering items keeps
// them, and are dropped when the list width changes. When rows above the
// viewport are measured or change height, the first visible row stays in
// place. Rows are still built only near the viewport (plus any focused offscreen
// row). Prefer RowHeight when rows are uniform: it needs no measuring.
func (l *ListElement[T]) EstimatedRowHeight(h float32) *ListElement[T] { l.est = h; return l }

// StickToBottom starts the list at its end and keeps it there while rows
// are added or grow, as long as it was at the end (DivElement.StickToBottom).
func (l *ListElement[T]) StickToBottom() *ListElement[T] { l.stick = true; return l }

// OnScroll runs fn when the list's offset, range or viewport changed
// (DivElement.OnScroll).
func (l *ListElement[T]) OnScroll(fn func(cx *Cx, s ScrollInfo)) *ListElement[T] {
	l.onScroll = fn
	return l
}

// Focusable lets a list without OnSelect take keyboard focus, so that it
// scrolls with the arrow, page and Home/End keys.
func (l *ListElement[T]) Focusable() *ListElement[T] { l.focusable = true; return l }

// Selected highlights row index (-1: none) and marks it selected for
// Agents and accessibility.
func (l *ListElement[T]) Selected(index int) *ListElement[T] { l.selected = index; return l }

// OnSelect makes rows selectable: clicking a row, and Up/Down, Page Up/Down
// and Home/End while the list has keyboard focus, call fn with the new
// index (the list does not change Selected by itself) and keep that row
// scrolled into view. The list takes keyboard focus. Agents select a row
// with activate or select.
func (l *ListElement[T]) OnSelect(fn func(cx *Cx, index int)) *ListElement[T] {
	l.onSelect = fn
	return l
}

// Selection makes rows selectable several at a time, instead of OnSelect
// and Selected: the list keeps the keys (ListModel.Key) of the selected
// rows in sel. A click selects only the row, a Cmd-click (Ctrl-click
// elsewhere) adds or removes it and a Shift-click selects the rows from the
// last one clicked. While the list has keyboard focus the arrow, page and
// Home/End keys move to a row and select only it, with Shift they extend
// the selection, and on Windows and Linux with Ctrl they move without
// selecting; Space adds or removes the row the keyboard is on (marked with
// the focus ring) and Cmd-A (Ctrl-A) selects every row. The list takes
// keyboard focus. Agents use select and deselect on rows.
func (l *ListElement[T]) Selection(sel *Selection) *ListElement[T] { l.selection = sel; return l }

// OnSelectionChange runs fn after the list changed its Selection. The view
// that renders the list is rendered again without it.
func (l *ListElement[T]) OnSelectionChange(fn func(cx *Cx)) *ListElement[T] {
	l.onSelChange = fn
	return l
}

// Typeahead lets typing select the next row whose text, fn(item), starts
// with the letters typed (ignoring case; letters typed within a second of
// each other make one prefix, and repeating a letter cycles through the
// rows starting with it) while the list has focus. It needs OnSelect or
// Selection. The text comes from fn rather than the rows because rows away
// from the viewport are not built.
func (l *ListElement[T]) Typeahead(fn func(item T) string) *ListElement[T] {
	l.typeahead = fn
	return l
}

// SectionHeaders marks rows for which isHeader(index) is true as non-selectable
// section headers. Arrow, Home/End, page and typeahead navigation skip header
// rows; single and multiple selection never include them; header rows report
// RoleHeading while ordinary rows report Index and the list's Count excluding
// headers. isHeader must be deterministic during a frame.
func (l *ListElement[T]) SectionHeaders(isHeader func(index int) bool) *ListElement[T] {
	l.isHeader = isHeader
	return l
}

// OnActivate runs fn for Enter on the row the keyboard is on and for a
// double click on any row. The list takes keyboard focus even without
// OnSelect or Selection. A single click moves the keyboard to that row.
func (l *ListElement[T]) OnActivate(fn func(cx *Cx, index int)) *ListElement[T] {
	l.onActivate = fn
	return l
}

// OnKeyDown handles keys while the list (or a row element) has focus,
// before the built-in selection keys; return true to consume the key.
func (l *ListElement[T]) OnKeyDown(fn func(cx *Cx, e KeyEvent) bool) *ListElement[T] {
	l.onKeyDown = fn
	return l
}

// OnContextMenu runs fn on a right click in the list (rows may have their
// own). Shift-F10 / Menu on a selectable list opens the selected row's
// context menu, or this one.
func (l *ListElement[T]) OnContextMenu(fn func(cx *Cx, x, y float32)) *ListElement[T] {
	l.onContext = fn
	return l
}

// Role sets the semantic role (default "list"; for example RoleTree).
func (l *ListElement[T]) Role(r Role) *ListElement[T] { l.role = r; return l }

// Label sets the semantic label.
func (l *ListElement[T]) Label(label string) *ListElement[T] {
	l.label, l.hasLabel = label, true
	return l
}

// withPopupMode marks the list as a popup companion controlled via an external
// owner (trigger or search field) so pointer clicks and accessibility focus
// never steal focus from ownerID. ownerID must be a full resolved node ID; an
// empty ownerID resolves the owning control from the enclosing overlay layer.
func (l *ListElement[T]) withPopupMode(ownerID string) *ListElement[T] {
	l.popupMode = true
	if ownerID != "" {
		l.popup = &popupListSpec{ownerID: ownerID}
	} else {
		l.popup = nil
	}
	return l
}

func (l *ListElement[T]) withPopupSpec(p *popupListSpec) *ListElement[T] {
	l.popupMode = true
	l.popup = p
	return l
}

// popupSectionCache caches non-header counts and prefix indices for a sectioned
// popup list. It is reused across frames only when backed by an observable
// model whose notifier version matches; otherwise it serves the current build.
type popupSectionCache struct {
	valid        bool
	owner        any
	notifier     *ModelNotifier
	structVer    uint64
	keyChangeVer uint64
	n            int
	itemCount    int
	prefix       []int32 // len == n+1; prefix[i] counts non-header rows in [0, i)
}

func (c *popupSectionCache) clone() *popupSectionCache {
	if c == nil {
		return nil
	}
	cp := *c
	cp.prefix = slices.Clone(c.prefix)
	return &cp
}

func (c *popupSectionCache) matches(owner any, n int, notifier *ModelNotifier) bool {
	if c == nil || !c.valid || c.owner != owner || c.n != n || len(c.prefix) != n+1 {
		return false
	}
	return notifier != nil && c.notifier == notifier &&
		c.structVer == notifier.structVer &&
		c.keyChangeVer == notifier.keyChangeVer
}

func (c *popupSectionCache) equal(other *popupSectionCache) bool {
	if c == nil || other == nil {
		return c == other
	}
	return c.valid == other.valid &&
		c.owner == other.owner &&
		c.notifier == other.notifier &&
		c.structVer == other.structVer &&
		c.keyChangeVer == other.keyChangeVer &&
		c.n == other.n &&
		c.itemCount == other.itemCount &&
		slices.Equal(c.prefix, other.prefix)
}

// popupListSpec holds cold configuration for popup-companion virtual lists so
// listSpec keeps its compact hot layout.
type popupListSpec struct {
	ownerID        string                         // full owner ID when specified explicitly
	activeRow      int                            // highlighted option index (-1 for none)
	hasActiveRow   bool                           // decouples activeRow from committed selected
	customRowStyle bool                           // caller manages row selection/hover visuals
	isDisabled     func(i int) bool               // row-level disabled predicate for options
	rowID          func(i int, key string) string // opaque row node ID builder (nil uses key)
	resolveRowID   func(rowID string) string      // maps opaque row ID back to logical key
	rowLabel       func(i int) string             // explicit semantic label for option rows
	onSelect       func(cx *Cx, i int, key string, want bool)
	cacheOwner     any
	sectionCache   *popupSectionCache
}

type listSpec struct {
	n     int
	model interface{ Len() int }
	key   func(i int) string
	row   func(cx *Cx, i int) Element
	rowH  float32
	// Variable heights (EstimatedRowHeight): est > 0. src identifies the
	// element the model came from; rows holds the measurements and built
	// the rows of the current build pass.
	est       float32
	layoutKey string
	src       any
	rows      *rowHeights
	built     []builtRow
	// Selection and keyboard navigation.
	selected    int
	selectedKey string
	sel         func(cx *Cx, s *listSpec, i int) // moves to and reveals row i, selecting it with OnSelect
	multi       *multiSelect                     // Selection
	activate    func(cx *Cx, i int)
	tree        *treeSpec // a Tree's rows
	grid        *gridSpec // a GridView's cell layout and focus
	isHeader    func(i int) bool
	itemCount   int
	// cursorRow is the keyboard cursor for multiple selection or navigation
	// without selection. Paint rings the row if it is built.
	cursorRow int
	id        string // full list ID and rows per page, set by the build
	page      int
	popup     *popupListSpec
	// heightChanged is set when measurement updated the prefixes after
	// this pass's row boxes were placed.
	heightChanged bool
	selectable    bool
	reverse       bool // ColumnReverse, set by the build
	tableRows     bool
	popupMode     bool
}

func (l *ListElement[T]) lowerList(b *builder, scope string) *DivElement {
	d := &DivElement{base: l.base, onKeyDown: l.onKeyDown, onContext: l.onContext}
	d.onScroll, d.stickBottom, d.focusable = l.onScroll, l.stick, l.focusable && !l.popupMode
	if d.role == RoleNone {
		d.role = RoleList
	}
	m, row := l.model, l.row
	rowH := l.rowH
	if rowH <= 0 {
		rowH = 32 * b.controlHeightScale(&l.style)
	}
	n := 0
	if m != nil {
		n = verifyPureValue(b.w, "List length:"+joinID(scope, l.id), m.Len)
	}
	spec := &listSpec{
		n:         n,
		model:     m,
		key:       func(i int) string { return m.Key(i) }, // m may be nil (no rows)
		row:       func(cx *Cx, i int) Element { return row(cx, m.Item(i), i) },
		rowH:      rowH,
		est:       l.est,
		layoutKey: l.layoutKey,
		src:       l,
		selected:  l.selected,
		activate:  l.onActivate,
		tree:      l.tree,
		isHeader:  l.isHeader,
		cursorRow: -1,
		tableRows: l.tableRows,
		popup:     l.popup,
		popupMode: l.popupMode,
	}
	d.list = spec
	hasPopupSelect := l.popup != nil && l.popup.onSelect != nil
	if l.selection != nil {
		spec.multi = &multiSelect{s: l.selection, change: l.onSelChange, hint: -1}
		spec.selected = -1
	} else if onSelect := l.onSelect; onSelect != nil || hasPopupSelect || spec.activate != nil || l.focusable && spec.tree != nil && spec.tree.expand != nil {
		cur := l.selected
		if spec.isHeaderRow(cur) {
			cur = -1
		}
		var cursor *listCursor
		if onSelect == nil && !hasPopupSelect {
			st := b.state(joinID(scope, l.id))
			cursor, _ = st.comp.(*listCursor)
			if cursor == nil {
				cursor = &listCursor{}
				st.comp = cursor
			} else if cursor.key != "" {
				if idx := spec.indexOf(cursor.key, cursor.hint); !spec.isHeaderRow(idx) {
					cur = idx
				}
			}
			spec.cursorRow = cur
		}
		if cur >= 0 && cur < n && !spec.isHeaderRow(cur) {
			spec.selectedKey = verifyPureValue(b.w, "List selected key:"+joinID(scope, l.id), func() string { return m.Key(cur) })
		}
		spec.sel = func(cx *Cx, s *listSpec, i int) {
			if s.n == 0 {
				return
			}
			i = max(0, min(s.n-1, i))
			if !s.isSelectableRow(i) {
				return
			}
			if s.popup != nil && s.popup.onSelect != nil {
				s.commitRowSelect(cx, i, true)
				return
			}
			// Resolve the key after OnSelect rebuilds the model. Queue first
			// so an explicit scroll in the callback still takes precedence.
			key := s.key(i)
			cx.requestScroll(scrollCommand{id: s.id, kind: scrollCommandIndex, index: i, rowKey: key})
			if cursor != nil {
				if i != s.cursorRow || cursor.key != key || cursor.hint != i {
					cursor.key, cursor.hint = key, i
				}
				return
			}
			if i != spec.selected || i != s.selected {
				onSelect(cx, i)
			}
		}
	}
	spec.selectable = spec.multi != nil || l.onSelect != nil || hasPopupSelect
	if !l.popupMode && (spec.multi != nil || spec.sel != nil) {
		d.focusable = true
		appKeys, typeahead := l.onKeyDown, l.typeahead
		d.onKeyDown = func(cx *Cx, e KeyEvent) bool {
			if appKeys != nil && appKeys(cx, e) {
				return true
			}
			s := spec.liveInput()
			if !s.selectable && cx.w.focus != s.id {
				return false
			}
			cur := s.cursor()
			if s.tree != nil && s.treeKey(cx, e, cur) {
				return true
			}
			if typeahead != nil && s.selectable && cx.w.focus == s.id { // not keys typed in a row's field
				var matchKey string
				if i, ok := cx.w.typeahead(s.id, e, s.n, cur, func(i int) string {
					if i < 0 || i >= m.Len() || s.isHeaderRow(i) {
						return ""
					}
					k := m.Key(i)
					text := typeahead(m.Item(i))
					matchKey = k
					return text
				}); ok {
					if i >= 0 && matchKey != "" {
						s = s.liveInput()
						if at := s.indexOf(matchKey, i); at >= 0 && !s.isHeaderRow(at) {
							s.moveTo(cx, at, pickOnly)
						}
					}
					return true
				}
			}
			return s.navigate(cx, e, cur)
		}
	}
	def := &Style{}
	def.Column().OverflowYScroll()
	d.defaults = def
	return d
}

// reversedKeys mirrors the selection keys of a ColumnReverse list.
var reversedKeys = map[KeyName]KeyName{
	"up": "down", "down": "up", "pageup": "pagedown", "pagedown": "pageup", "home": "end", "end": "home",
}

// lowerable is implemented by control element types.
type lowerable interface {
	lower(th *Theme) *DivElement
}

// frameLowerable is implemented by element types that lower with frame
// context (element state, the frame clock, the previous layout). animates
// reports a running indicator: frames are requested while it is visible.
type frameLowerable interface {
	lowerFrame(b *builder, scope string) (d *DivElement, animates bool)
}

// listLowerable is implemented by ListElement[T] for any T.
type listLowerable interface {
	lowerList(b *builder, scope string) *DivElement
}

// Overlay returns a modal scrim covering its parent (normally the root
// element; add it as the last child) with its children centered. Put a
// dialog card inside it. Its default background is Theme.Scrim and can be
// overridden with Background.
func Overlay(id string) *DivElement {
	d := Div().ID(id).Absolute().Inset(0).
		AlignItems(Center).JustifyContent(Center).Modal()
	d.preset = divPresetOverlay
	return d
}

// Spacer returns an element that grows to fill free space.
func Spacer() *DivElement { return Div().Grow(1) }

// Divider returns a 1px separator line using the theme border color; it is
// horizontal inside columns and vertical inside rows. By default it is purely
// visual and omitted from the semantic tree; call .Role(RoleSeparator) for a
// static thematic break.
func Divider() *DivElement { return Div().divider() }

func (d *DivElement) divider() *DivElement { d.preset = divPresetDivider; return d }

// SectionHeader returns a section heading for grouping form fields or list
// sections. It uses muted bold text at the theme font size, adds top spacing
// in forms (omitted when used as a List section header row, where the row
// height controls spacing), and sets RoleHeading without a heading level.
func SectionHeader(title string) *DivElement {
	d := Div().Role(RoleHeading).Label(title).Child(Text(title))
	d.preset = divPresetSectionHeader
	return d
}
