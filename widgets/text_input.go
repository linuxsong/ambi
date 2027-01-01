package widgets

import "github.com/linuxsong/ambi/core"

type textInputKind uint8

const (
	textInputKindField textInputKind = iota
	textInputKindSearch
	textInputKindArea
)

type textInputConfig struct {
	common            commonConfig
	value             string
	externalState     *core.TextFieldState
	placeholder       string
	label             string
	hasLabel          bool
	disabled          bool
	readOnly          bool
	invalid           bool
	inputFilter       core.InputFilter
	onChange          func(*core.Cx, string)
	onSelectionChange func(*core.Cx, core.TextSelection)
	onEditEnd         func(*core.Cx, core.EditEndEvent)
	onPaste           func(*core.Cx, core.PasteEvent) bool
	onSubmit          func(*core.Cx)
	action            core.ActionCall
	scrollController  *core.ScrollController
	onScroll          func(*core.Cx, core.ScrollInfo)
	scrollChain       core.ScrollChainBehavior
}

type textInputProps struct {
	textInputConfig
	kind        textInputKind
	leading     core.Element
	hasLeading  bool
	trailing    core.Element
	hasTrailing bool
	clearable   bool
	rows        int
	maxRows     int
	acceptsTab  bool
}

func (c textInputConfig) freeze(kind textInputKind) textInputProps {
	c.common = c.common.freeze()
	return textInputProps{textInputConfig: c, kind: kind}
}

type textInputComponent struct {
	props         core.ReadSource[textInputProps]
	internalState *core.TextFieldState
	inputRef      *core.Ref
}

func initTextInputComponent(_ *core.InitContext, props core.ReadSource[textInputProps]) *textInputComponent {
	return &textInputComponent{
		props:         props,
		internalState: core.NewTextFieldState(""),
		inputRef:      core.NewRef(),
	}
}

func (c *textInputComponent) activeState(p *textInputProps) (*core.TextFieldState, core.ControlledText) {
	if p.externalState != nil {
		return p.externalState, core.ControlledText{
			Mode: core.ControlledTextExternal,
			Text: p.value,
		}
	}
	return c.internalState, core.ControlledText{
		Mode: core.ControlledTextStrict,
		Text: p.value,
	}
}

func (c *textInputComponent) handleChange(cx *core.Cx, text string) {
	p := c.props.Peek()
	if p.onChange != nil {
		p.onChange(cx, text)
	}
}

func (c *textInputComponent) handleSelectionChange(cx *core.Cx, selection core.TextSelection) {
	p := c.props.Peek()
	if p.onSelectionChange != nil {
		p.onSelectionChange(cx, selection)
	}
}

func (c *textInputComponent) handleEditEnd(cx *core.Cx, event core.EditEndEvent) {
	p := c.props.Peek()
	if p.onEditEnd != nil {
		p.onEditEnd(cx, event)
	}
}

func (c *textInputComponent) handlePaste(cx *core.Cx, event core.PasteEvent) bool {
	p := c.props.Peek()
	return p.onPaste != nil && p.onPaste(cx, event)
}

func (c *textInputComponent) handleScroll(cx *core.Cx, info core.ScrollInfo) {
	p := c.props.Peek()
	if p.onScroll != nil {
		p.onScroll(cx, info)
	}
}

func (c *textInputComponent) handleSubmit(cx *core.Cx) {
	p := c.props.Peek()
	if p.onSubmit != nil {
		p.onSubmit(cx)
	}
	if hasActionCall(p.action) {
		_ = cx.Dispatch(p.action)
	}
}

func (c *textInputComponent) executeClear(cx *core.Cx) {
	p := c.props.Peek()
	if p.disabled || p.readOnly {
		return
	}
	state, _ := c.activeState(&p)
	text := state.PeekText()
	if text == "" {
		return
	}
	if p.externalState != nil {
		state.Replace(core.TextRange{Start: 0, End: len(text)}, "")
	}
	if p.onChange != nil {
		p.onChange(cx, "")
	}
}

func (c *textInputComponent) handleClearPointer(cx *core.Cx, event core.PointerEvent) bool {
	if event.Phase != core.PointerDown || !event.Primary || event.Button != core.PointerButtonPrimary {
		return false
	}
	inputID := c.inputRef.NodeID()
	wasFocused := inputID.Valid() && cx.FocusedNode() == inputID
	c.executeClear(cx)
	if !wasFocused {
		c.inputRef.Focus(cx)
	}
	return true
}

func (c *textInputComponent) handleSearchKey(cx *core.Cx, event core.KeyEvent) bool {
	if event.Key != core.KeyEscape || event.Modifiers != core.ModifierNone {
		return false
	}
	p := c.props.Peek()
	if p.disabled || p.readOnly {
		return false
	}
	if event.Repeat {
		return true
	}
	state, _ := c.activeState(&p)
	if state.PeekText() == "" {
		return false
	}
	c.executeClear(cx)
	return true
}

func textInputLineLimits(p *textInputProps) core.LineLimits {
	if p.kind != textInputKindArea {
		return core.SingleLine()
	}
	rows := max(1, p.rows)
	if p.maxRows <= rows {
		return core.MultiLine(rows, rows)
	}
	return core.MultiLine(rows, p.maxRows)
}

func textInputRootStyle(cx *core.Cx, p *textInputProps) core.Style {
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
	borderColor := core.ColorBorder
	if p.invalid {
		borderColor = core.ColorDanger
	}
	return core.NewStyle().
		Row().AlignItems(core.Center).
		MinHeight(metrics.minHeight).MinWidth(60).
		Radius(metrics.radius).
		Border(1, borderColor).
		Background(core.ColorSurface).
		TextColor(core.ColorText).
		FontSize(metrics.fontSize).
		FocusRing(core.FocusRingWithin).
		DisabledFunc(func(style *core.StyleBuilder) {
			style.Opacity(0.5).Cursor(core.CursorDefault)
		}).
		Build()
}

func textInputEditableStyle(cx *core.Cx) core.Style {
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
	style := core.NewStyle().
		Grow(1).MinWidth(0).
		PaddingX(metrics.buttonPadX).PaddingY(6).
		FocusRing(core.FocusRingNone).
		ScrollbarVisibility(core.ScrollbarVisibilityAutomatic)
	return style.Build()
}

func (c *textInputComponent) buildEditable(cx *core.Cx, p *textInputProps, state *core.TextFieldState, controlled core.ControlledText) core.Element {
	spec := core.EditableTextSpec{
		State:            state,
		LineLimits:       textInputLineLimits(p),
		ReadOnly:         p.readOnly,
		AcceptsTab:       p.acceptsTab,
		Placeholder:      p.placeholder,
		InputFilter:      p.inputFilter,
		ScrollController: p.scrollController,
		ScrollChain:      p.scrollChain,
		Controlled:       controlled,
	}
	if p.onChange != nil {
		spec.OnChange = c.handleChange
	}
	if p.onSelectionChange != nil {
		spec.OnSelectionChange = c.handleSelectionChange
	}
	if p.onEditEnd != nil {
		spec.OnEditEnd = c.handleEditEnd
	}
	if p.onPaste != nil {
		spec.OnPaste = c.handlePaste
	}
	if p.onScroll != nil {
		spec.OnScroll = c.handleScroll
	}
	if p.onSubmit != nil || hasActionCall(p.action) {
		spec.OnSubmit = c.handleSubmit
	}
	input := core.EditableText(spec).
		Ref(c.inputRef).
		Disabled(p.disabled).
		Style(textInputEditableStyle(cx))
	if p.common.ident.id != "" {
		input.ID("input")
	}
	if p.kind == textInputKindSearch {
		input.OnKeyDown(c.handleSearchKey)
	}
	role := core.RoleTextField
	if p.kind == textInputKindSearch {
		role = core.RoleSearchBox
	}
	semantics := core.NewSemantics().
		Role(role).
		ReadOnly(p.readOnly).
		Invalid(p.invalid).
		Disabled(p.disabled)
	if p.hasLabel {
		semantics.Label(p.label)
	} else if p.placeholder != "" {
		semantics.Label(p.placeholder)
	}
	return core.Keyed("input", core.WithSemantics(semantics.Build(), input))
}

func (c *textInputComponent) buildClearButton(cx *core.Cx, p *textInputProps, iconSize float32) core.Element {
	label := readStrings(cx).clear
	if p.kind == textInputKindSearch {
		label = readStrings(cx).clearSearch
	}
	button := core.Div(clearIconCanvas(iconSize)).
		Focusable(false).
		Style(core.NewStyle().
			Width(24).Height(24).Shrink(0).
			AlignItems(core.Center).JustifyContent(core.Center).
			Radius(4).Cursor(core.CursorPointer).
			HoverFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceActive) }).
			Build()).
		OnPointer(c.handleClearPointer)
	if p.common.ident.id != "" {
		button.ID("clear")
	}
	semantics := core.NewSemantics().
		Role(core.RoleButton).
		Label(label).
		OnActivate(func(ecx *core.Cx) { c.executeClear(ecx) })
	return core.Keyed("clear", core.WithSemantics(semantics.Build(), button))
}

func (c *textInputComponent) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	state, controlled := c.activeState(&p)
	currentText := state.Text(cx)
	if p.externalState == nil {
		currentText = p.value
	}
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

	children := make([]core.Element, 0, 4)
	leading := p.leading
	hasLeading := p.hasLeading
	if p.kind == textInputKindSearch {
		leading = searchIconCanvas(metrics.fontSize)
		hasLeading = true
	}
	if hasLeading {
		children = append(children, core.Keyed("leading", core.IgnorePointer(leading)))
	}
	children = append(children, c.buildEditable(cx, &p, state, controlled))
	if p.clearable && !p.disabled && !p.readOnly && currentText != "" {
		children = append(children, c.buildClearButton(cx, &p, metrics.fontSize))
	}
	if p.hasTrailing {
		children = append(children, core.Keyed("trailing", core.IgnorePointer(p.trailing)))
	}

	root := core.Div(children...).Disabled(p.disabled)
	if !p.disabled {
		root.OnPointer(func(ecx *core.Cx, event core.PointerEvent) bool {
			if event.Phase != core.PointerDown || !event.Primary || event.Button != core.PointerButtonPrimary {
				return false
			}
			if bounds, ok := ecx.NodeBounds(c.inputRef.NodeID()); ok && bounds.Contains(event.Position) {
				return false
			}
			c.inputRef.Focus(ecx)
			return false
		})
	}
	applyRootVisual(root, textInputRootStyle(cx, &p), p.common)
	if p.common.ident.id != "" {
		return core.WithScopeID(p.common.ident.id, root)
	}
	return root
}

func mountTextInput(p textInputProps) core.Element {
	return applyShellIdentity(core.MountWith(p, initTextInputComponent), p.common.ident)
}
