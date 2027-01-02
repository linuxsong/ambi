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

func activeTextInputState(internalState *core.TextFieldState, cfg *textInputConfig) (*core.TextFieldState, core.ControlledText) {
	if cfg.externalState != nil {
		return cfg.externalState, core.ControlledText{
			Mode: core.ControlledTextExternal,
			Text: cfg.value,
		}
	}
	return internalState, core.ControlledText{
		Mode: core.ControlledTextStrict,
		Text: cfg.value,
	}
}

func (c *textInputComponent) activeState(p *textInputProps) (*core.TextFieldState, core.ControlledText) {
	return activeTextInputState(c.internalState, &p.textInputConfig)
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
	if p.disabled || fieldReadOnly(cx, p.readOnly) {
		return
	}
	state, _ := c.activeState(&p)
	text := state.PeekText()
	if text == "" {
		return
	}
	var oldSel core.TextSelection
	if p.externalState != nil {
		oldSel = state.PeekSelection()
		state.Replace(core.TextRange{Start: 0, End: len(text)}, "")
	}
	if p.onChange != nil {
		p.onChange(cx, "")
	}
	if p.externalState != nil {
		nextP := c.props.Peek()
		if newSel := state.PeekSelection(); newSel != oldSel && nextP.onSelectionChange != nil {
			nextP.onSelectionChange(cx, newSel)
		}
	}
}

func (c *textInputComponent) handleClearPointer(cx *core.Cx, event core.PointerEvent) bool {
	if event.Phase != core.PointerDown || !event.Primary || event.Button != core.PointerButtonPrimary {
		return false
	}
	p := c.props.Peek()
	if p.disabled || fieldReadOnly(cx, p.readOnly) {
		return false
	}
	inputID := c.inputRef.NodeID()
	wasFocused := inputID.Valid() && cx.FocusedNode() == inputID
	if !wasFocused {
		c.inputRef.Focus(cx)
	}
	c.executeClear(cx)
	return true
}

func (c *textInputComponent) handleSearchKey(cx *core.Cx, event core.KeyEvent) bool {
	if event.Key != core.KeyEscape || event.Modifiers != core.ModifierNone {
		return false
	}
	p := c.props.Peek()
	if p.disabled || fieldReadOnly(cx, p.readOnly) {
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

func textInputRootStyle(cx *core.Cx, stretchAlign, effectiveInvalid, hasLeading, hasTrailingSlot bool) core.Style {
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())
	borderColor := core.ColorBorder
	if effectiveInvalid {
		borderColor = core.ColorDanger
	}
	align := core.Center
	if stretchAlign {
		align = core.Stretch
	}
	style := core.NewStyle().
		Row().AlignItems(align).
		Gap(metrics.gap).
		MinHeight(metrics.minHeight).MinWidth(60).
		Radius(metrics.radius).
		Border(1, borderColor).
		DefaultBackground(core.ColorSurface).
		TextColor(core.ColorText).
		FontSize(metrics.fontSize).
		FocusRing(core.FocusRingWithin).
		DisabledFunc(func(s *core.StyleBuilder) {
			s.Opacity(0.5).Cursor(core.CursorDefault)
		})
	if hasLeading {
		style.PaddingStart(metrics.subtlePadX)
	}
	if hasTrailingSlot {
		style.PaddingEnd(metrics.subtlePadX)
	}
	return style.Build()
}

func textInputVerticalPadding(size core.ControlSize) float32 {
	switch size {
	case core.ControlSizeCompact:
		return 2
	case core.ControlSizeLarge:
		return 6
	default:
		return 4
	}
}

func textInputEditableStyle(cx *core.Cx, hasLeading, hasTrailingSlot bool) core.Style {
	size := cx.ControlSize()
	metrics := resolveControlMetrics(cx.Theme(), size, cx.TextScale())
	padStart := metrics.buttonPadX
	if hasLeading {
		padStart = 0
	}
	padEnd := metrics.buttonPadX
	if hasTrailingSlot {
		padEnd = 0
	}
	style := core.NewStyle().
		Grow(1).MinWidth(0).
		PaddingStart(padStart).PaddingEnd(padEnd).
		PaddingY(textInputVerticalPadding(size)).
		FocusRing(core.FocusRingNone).
		ScrollbarVisibility(core.ScrollbarVisibilityAutomatic)
	return style.Build()
}

type textInputEditableOptions struct {
	cfg               *textInputConfig
	inputRef          *core.Ref
	lineLimits        core.LineLimits
	acceptsTab        bool
	secure            bool
	revealText        bool
	private           bool
	effectiveReadOnly bool
	state             *core.TextFieldState
	controlled        core.ControlledText
	hasLeading        bool
	hasTrailingSlot   bool
	onChange          func(*core.Cx, string)
	onSelectionChange func(*core.Cx, core.TextSelection)
	onEditEnd         func(*core.Cx, core.EditEndEvent)
	onPaste           func(*core.Cx, core.PasteEvent) bool
	onScroll          func(*core.Cx, core.ScrollInfo)
	onSubmit          func(*core.Cx)
	onKeyDown         core.KeyHandler
}

func buildTextInputEditable(cx *core.Cx, opts textInputEditableOptions) *core.EditableTextElement {
	spec := core.EditableTextSpec{
		State:             opts.state,
		LineLimits:        opts.lineLimits,
		ReadOnly:          opts.effectiveReadOnly,
		AcceptsTab:        opts.acceptsTab,
		Placeholder:       opts.cfg.placeholder,
		InputFilter:       opts.cfg.inputFilter,
		ScrollController:  opts.cfg.scrollController,
		ScrollChain:       opts.cfg.scrollChain,
		Secure:            opts.secure,
		RevealText:        opts.revealText,
		Controlled:        opts.controlled,
		OnChange:          opts.onChange,
		OnSelectionChange: opts.onSelectionChange,
		OnEditEnd:         opts.onEditEnd,
		OnPaste:           opts.onPaste,
		OnScroll:          opts.onScroll,
		OnSubmit:          opts.onSubmit,
	}
	input := core.EditableText(spec).
		Ref(opts.inputRef).
		Disabled(opts.cfg.disabled).
		Style(textInputEditableStyle(cx, opts.hasLeading, opts.hasTrailingSlot))
	if opts.private {
		input.Private()
	}
	if opts.cfg.common.ident.id != "" {
		input.ID("input")
	}
	if opts.onKeyDown != nil {
		input.OnKeyDown(opts.onKeyDown)
	}
	return input
}

func applyTextInputFieldSemantics(semantics *core.SemanticsBuilder, cfg *textInputConfig, fc FieldContext, effectiveReadOnly, effectiveInvalid bool) {
	semantics.ReadOnly(effectiveReadOnly).Invalid(effectiveInvalid)
	if cfg.hasLabel {
		semantics.Label(cfg.label)
	} else if fc.LabelRef == nil && cfg.placeholder != "" {
		semantics.Label(cfg.placeholder)
	}
	fc.ApplyTo(semantics, cfg.hasLabel)
}

func assembleTextInputRoot(
	cx *core.Cx,
	cfg *textInputConfig,
	inputRef *core.Ref,
	stretchAlign, effectiveInvalid, hasLeading, hasTrailingSlot bool,
	children ...core.Element,
) core.Element {
	root := core.Div(children...).Disabled(cfg.disabled)
	if !cfg.disabled {
		root.FocusDelegate(inputRef)
	}
	if hasActionCall(cfg.action) {
		root.DeclareAction(cfg.action)
	}
	applyRootVisual(root, textInputRootStyle(cx, stretchAlign, effectiveInvalid, hasLeading, hasTrailingSlot), cfg.common)
	return root
}

func (c *textInputComponent) buildEditable(cx *core.Cx, p *textInputProps, fc FieldContext, effectiveReadOnly, effectiveInvalid bool, state *core.TextFieldState, controlled core.ControlledText, hasLeading, hasTrailingSlot bool) core.Element {
	opts := textInputEditableOptions{
		cfg:               &p.textInputConfig,
		inputRef:          c.inputRef,
		lineLimits:        textInputLineLimits(p),
		acceptsTab:        p.acceptsTab,
		effectiveReadOnly: effectiveReadOnly,
		state:             state,
		controlled:        controlled,
		hasLeading:        hasLeading,
		hasTrailingSlot:   hasTrailingSlot,
	}
	if p.onChange != nil {
		opts.onChange = c.handleChange
	}
	if p.onSelectionChange != nil {
		opts.onSelectionChange = c.handleSelectionChange
	}
	if p.onEditEnd != nil {
		opts.onEditEnd = c.handleEditEnd
	}
	if p.onPaste != nil {
		opts.onPaste = c.handlePaste
	}
	if p.onScroll != nil {
		opts.onScroll = c.handleScroll
	}
	if p.onSubmit != nil || hasActionCall(p.action) {
		opts.onSubmit = c.handleSubmit
	}
	if p.kind == textInputKindSearch {
		opts.onKeyDown = c.handleSearchKey
	}
	input := buildTextInputEditable(cx, opts)
	role := core.RoleTextField
	if p.kind == textInputKindSearch {
		role = core.RoleSearchBox
	}
	semantics := core.NewSemantics().Role(role)
	applyTextInputFieldSemantics(semantics, &p.textInputConfig, fc, effectiveReadOnly, effectiveInvalid)
	return core.WithSemantics(semantics.Build(), input)
}

func (c *textInputComponent) buildClearButton(cx *core.Cx, p *textInputProps, metrics controlMetrics) core.Element {
	label := readStrings(cx).clear
	if p.kind == textInputKindSearch {
		label = readStrings(cx).clearSearch
	}
	buttonSize := min(float32(24), max(float32(16), metrics.minHeight-4))
	button := core.Div(clearIconCanvas(metrics.fontSize)).
		Focusable(false).
		Style(core.NewStyle().
			Width(buttonSize).Height(buttonSize).Shrink(0).
			AlignItems(core.Center).JustifyContent(core.Center).
			Radius(4).Cursor(core.CursorPointer).
			HoverFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceActive) }).
			DisabledFunc(func(style *core.StyleBuilder) { style.Cursor(core.CursorDefault) }).
			Build()).
		OnPointer(c.handleClearPointer)
	if p.common.ident.id != "" {
		button.ID("clear")
	}
	semantics := core.NewSemantics().
		Role(core.RoleButton).
		Label(label).
		OnActivate(func(ecx *core.Cx) { c.executeClear(ecx) })
	return core.WithSemantics(semantics.Build(), button)
}

func wrapTextInputSlot(scopeID, key string, child core.Element) core.Element {
	if scopeID != "" {
		child = core.WithScopeID(scopeID, child)
	}
	return core.Keyed(key, child)
}

func wrapUserAccessorySlot(scopeID, slotName string, child core.Element) core.Element {
	child = ClearFieldContext(child)
	if scopeID != "" {
		child = core.WithScopeID(scopeID, child)
	}
	return core.Keyed(slotName, core.Fragment(child))
}

func (c *textInputComponent) shouldShowClear(cx *core.Cx, p *textInputProps, effectiveReadOnly bool) bool {
	if !p.clearable || p.disabled || effectiveReadOnly {
		return false
	}
	if p.externalState != nil {
		return p.externalState.Text(cx) != ""
	}
	return p.value != ""
}

func (c *textInputComponent) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	fc := ReadFieldContext(cx)
	effectiveReadOnly := fieldReadOnly(cx, p.readOnly)
	effectiveInvalid := p.invalid || fc.Invalid
	state, controlled := c.activeState(&p)
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

	hasLeading := p.hasLeading || p.kind == textInputKindSearch
	hasClear := c.shouldShowClear(cx, &p, effectiveReadOnly)
	hasTrailingSlot := hasClear || p.hasTrailing
	scopeID := p.common.ident.id

	var children [4]core.Element
	if p.kind == textInputKindSearch {
		children[0] = wrapTextInputSlot(scopeID, "leading", searchIconCanvas(metrics.fontSize))
	} else if p.hasLeading {
		children[0] = wrapUserAccessorySlot(scopeID, "leading", p.leading)
	}
	children[1] = wrapTextInputSlot(scopeID, "input",
		c.buildEditable(cx, &p, fc, effectiveReadOnly, effectiveInvalid, state, controlled, hasLeading, hasTrailingSlot))
	if hasClear {
		children[2] = wrapTextInputSlot(scopeID, "clear", c.buildClearButton(cx, &p, metrics))
	}
	if p.hasTrailing {
		children[3] = wrapUserAccessorySlot(scopeID, "trailing", p.trailing)
	}

	return assembleTextInputRoot(cx, &p.textInputConfig, c.inputRef,
		p.kind == textInputKindArea, effectiveInvalid, hasLeading, hasTrailingSlot, children[:]...)
}

func mountTextInput(p textInputProps) core.Element {
	return applyShellIdentity(core.MountWith(p, initTextInputComponent), p.common.ident)
}
