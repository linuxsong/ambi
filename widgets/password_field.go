package widgets

import "github.com/linuxsong/ambi/core"

// PasswordFieldElement configures a controlled single-line password input with
// durable secret protection and an optional visual reveal toggle.
type PasswordFieldElement struct {
	input        textInputConfig
	revealToggle bool
}

// PasswordField returns a controlled single-line password input displaying value.
// RevealToggle defaults to true.
func PasswordField(value string) *PasswordFieldElement {
	e := &PasswordFieldElement{revealToggle: true}
	e.input.value = value
	return e
}

// State selects an external text state; nil restores the mount-owned strict state.
func (e *PasswordFieldElement) State(state *core.TextFieldState) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.externalState = state
	return e
}

// Placeholder sets the hint shown while the input is empty.
func (e *PasswordFieldElement) Placeholder(placeholder string) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.placeholder = placeholder
	return e
}

// Label sets the explicit accessible label, including an explicitly empty label.
func (e *PasswordFieldElement) Label(label string) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.label = label
	e.input.hasLabel = true
	return e
}

// Disabled disables interaction and removes the input and toggle from focus order.
func (e *PasswordFieldElement) Disabled(disabled bool) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.disabled = disabled
	return e
}

// ReadOnly preserves focus, selection, scrolling, and visual reveal while blocking edits.
func (e *PasswordFieldElement) ReadOnly(readOnly bool) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.readOnly = readOnly
	return e
}

// Invalid marks the input as having failed validation.
func (e *PasswordFieldElement) Invalid(invalid bool) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.invalid = invalid
	return e
}

// InputFilter sets the filter applied to user and native semantic edits.
func (e *PasswordFieldElement) InputFilter(filter core.InputFilter) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.inputFilter = filter
	return e
}

// OnChange sets the callback for each committed input edit.
func (e *PasswordFieldElement) OnChange(fn func(*core.Cx, string)) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.onChange = fn
	return e
}

// OnSelectionChange sets the selection callback.
func (e *PasswordFieldElement) OnSelectionChange(fn func(*core.Cx, core.TextSelection)) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSelectionChange = fn
	return e
}

// OnEditEnd sets the focus-session completion callback.
func (e *PasswordFieldElement) OnEditEnd(fn func(*core.Cx, core.EditEndEvent)) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.onEditEnd = fn
	return e
}

// OnPaste sets the paste interceptor.
func (e *PasswordFieldElement) OnPaste(fn func(*core.Cx, core.PasteEvent) bool) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.onPaste = fn
	return e
}

// OnSubmit sets the Enter callback.
func (e *PasswordFieldElement) OnSubmit(fn func(*core.Cx)) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSubmit = fn
	return e
}

// Action dispatches call after OnSubmit.
func (e *PasswordFieldElement) Action(call core.ActionCall) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.action = call
	return e
}

// ScrollController attaches a controller to the input's horizontal scrolling.
func (e *PasswordFieldElement) ScrollController(controller *core.ScrollController) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollController = controller
	return e
}

// OnScroll sets the scroll notification callback.
func (e *PasswordFieldElement) OnScroll(fn func(*core.Cx, core.ScrollInfo)) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.onScroll = fn
	return e
}

// ScrollChain sets boundary scroll propagation behavior.
func (e *PasswordFieldElement) ScrollChain(behavior core.ScrollChainBehavior) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollChain = behavior
	return e
}

// RevealToggle controls whether the trailing visibility toggle button is shown.
// Hiding the toggle synchronously resets visual reveal back to masked mode.
func (e *PasswordFieldElement) RevealToggle(show bool) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.revealToggle = show
	return e
}

// Style appends custom styles onto the input root.
func (e *PasswordFieldElement) Style(styles ...core.Style) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the input root.
func (e *PasswordFieldElement) Paint(bindings core.PaintBindings) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPaint(bindings)
	return e
}

// Ref binds ref to the input root node.
func (e *PasswordFieldElement) Ref(ref *core.Ref) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setRef(ref)
	return e
}

// Private marks the input root as privacy-sensitive.
func (e *PasswordFieldElement) Private() *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the input root.
func (e *PasswordFieldElement) ID(id string) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the input shell.
func (e *PasswordFieldElement) ScopeID(scope string) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the input shell.
func (e *PasswordFieldElement) Key(key string) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the input shell.
func (e *PasswordFieldElement) GlobalKey(key core.GlobalKey) *PasswordFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setGlobalKey(key)
	return e
}

// Element freezes the PasswordField builder into an immutable core.Element.
func (e *PasswordFieldElement) Element() core.Element {
	if e == nil {
		return nil
	}
	cfg := e.input
	cfg.common = cfg.common.freeze()
	p := passwordFieldProps{
		textInputConfig: cfg,
		revealToggle:    e.revealToggle,
	}
	return applyShellIdentity(core.MountWith(p, initPasswordFieldComponent), p.common.ident)
}

type passwordFieldProps struct {
	textInputConfig
	revealToggle bool
}

type passwordFieldComponent struct {
	props         core.ReadSource[passwordFieldProps]
	internalState *core.TextFieldState
	inputRef      *core.Ref
	revealed      *core.State[bool]
}

func initPasswordFieldComponent(_ *core.InitContext, props core.ReadSource[passwordFieldProps]) *passwordFieldComponent {
	return &passwordFieldComponent{
		props:         props,
		internalState: core.NewTextFieldState(""),
		inputRef:      core.NewRef(),
		revealed:      core.NewState(false),
	}
}

func (c *passwordFieldComponent) handleChange(cx *core.Cx, text string) {
	p := c.props.Peek()
	if p.onChange != nil {
		p.onChange(cx, text)
	}
}

func (c *passwordFieldComponent) handleSelectionChange(cx *core.Cx, selection core.TextSelection) {
	p := c.props.Peek()
	if p.onSelectionChange != nil {
		p.onSelectionChange(cx, selection)
	}
}

func (c *passwordFieldComponent) handleEditEnd(cx *core.Cx, event core.EditEndEvent) {
	p := c.props.Peek()
	if p.onEditEnd != nil {
		p.onEditEnd(cx, event)
	}
}

func (c *passwordFieldComponent) handlePaste(cx *core.Cx, event core.PasteEvent) bool {
	p := c.props.Peek()
	return p.onPaste != nil && p.onPaste(cx, event)
}

func (c *passwordFieldComponent) handleScroll(cx *core.Cx, info core.ScrollInfo) {
	p := c.props.Peek()
	if p.onScroll != nil {
		p.onScroll(cx, info)
	}
}

func (c *passwordFieldComponent) handleSubmit(cx *core.Cx) {
	p := c.props.Peek()
	if p.onSubmit != nil {
		p.onSubmit(cx)
	}
	if hasActionCall(p.action) {
		_ = cx.Dispatch(p.action)
	}
}

func (c *passwordFieldComponent) buildEditable(
	cx *core.Cx,
	p *passwordFieldProps,
	fc FieldContext,
	effectiveReadOnly, effectiveInvalid, effectiveRevealed bool,
	state *core.TextFieldState,
	controlled core.ControlledText,
) core.Element {
	opts := textInputEditableOptions{
		cfg:               &p.textInputConfig,
		inputRef:          c.inputRef,
		lineLimits:        core.SingleLine(),
		secure:            true,
		revealText:        effectiveRevealed,
		private:           true,
		effectiveReadOnly: effectiveReadOnly,
		state:             state,
		controlled:        controlled,
		hasLeading:        false,
		hasTrailingSlot:   p.revealToggle,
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
	input := buildTextInputEditable(cx, opts)
	semantics := core.NewSemantics().
		Role(core.RoleTextField).
		Secure(true)
	applyTextInputFieldSemantics(semantics, &p.textInputConfig, fc, effectiveReadOnly, effectiveInvalid)
	return core.WithSemantics(semantics.Build(), input)
}

func (c *passwordFieldComponent) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	fc := ReadFieldContext(cx)
	effectiveReadOnly := fieldReadOnly(cx, p.readOnly)
	effectiveInvalid := p.invalid || fc.Invalid
	state, controlled := activeTextInputState(c.internalState, &p.textInputConfig)
	metrics := resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale())

	effectiveRevealed := false
	if p.revealToggle {
		effectiveRevealed = c.revealed.Get(cx)
	}

	scopeID := p.common.ident.id
	var children [3]core.Element
	children[1] = wrapTextInputSlot(scopeID, "input",
		c.buildEditable(cx, &p, fc, effectiveReadOnly, effectiveInvalid, effectiveRevealed, state, controlled))
	if p.revealToggle {
		children[2] = wrapTextInputSlot(scopeID, "toggle", core.MountWith(passwordToggleProps{
			revealedState: c.revealed,
			hasID:         scopeID != "",
			disabled:      p.disabled,
			revealed:      effectiveRevealed,
			metrics:       metrics,
		}, initPasswordToggleComponent))
	}

	return assembleTextInputRoot(cx, &p.textInputConfig, c.inputRef,
		false, effectiveInvalid, false, p.revealToggle, children[:]...)
}

type passwordToggleProps struct {
	revealedState *core.State[bool]
	hasID         bool
	disabled      bool
	revealed      bool
	metrics       controlMetrics
}

type passwordToggleComponent struct {
	props         core.ReadSource[passwordToggleProps]
	revealedState *core.State[bool]
}

func initPasswordToggleComponent(_ *core.InitContext, props core.ReadSource[passwordToggleProps]) *passwordToggleComponent {
	p := props.Peek()
	return &passwordToggleComponent{
		props:         props,
		revealedState: p.revealedState,
	}
}

// OnUnmount synchronously resets revealed to false during commit draining
// whenever the toggle unmounts (e.g., RevealToggle(false) or parent unmount).
func (t *passwordToggleComponent) OnUnmount() {
	if t.revealedState != nil && t.revealedState.Peek() {
		t.revealedState.Set(false)
	}
}

func (t *passwordToggleComponent) toggleReveal(_ *core.Cx) {
	p := t.props.Peek()
	if p.disabled || t.revealedState == nil {
		return
	}
	t.revealedState.Set(!t.revealedState.Peek())
}

func (t *passwordToggleComponent) handlePointer(cx *core.Cx, ev core.PointerEvent) bool {
	if ev.Phase != core.PointerDown || ev.Button != core.PointerButtonPrimary {
		return false
	}
	p := t.props.Peek()
	if p.disabled {
		return false
	}
	// Consume every primary-button PointerDown (including non-primary touch
	// and chorded presses) so input routing cannot arm clickEligible or
	// synthesize OnClick, and default pointer focus does not steal focus.
	if ev.Primary && ev.Buttons == core.PointerButtonsPrimary {
		t.toggleReveal(cx)
	}
	return true
}

func (t *passwordToggleComponent) Build(cx *core.Cx) core.Element {
	p := t.props.Get(cx)
	strs := readStrings(cx)
	icon := eyeIconCanvas(p.metrics.fontSize)
	label := strs.showPassword
	if p.revealed {
		icon = eyeOffIconCanvas(p.metrics.fontSize)
		label = strs.hidePassword
	}
	buttonSize := min(float32(24), max(float32(16), p.metrics.minHeight-4))
	button := core.Div(icon).
		Focusable(!p.disabled).
		Style(core.NewStyle().
			Width(buttonSize).Height(buttonSize).Shrink(0).
			AlignItems(core.Center).JustifyContent(core.Center).
			Radius(4).Cursor(core.CursorPointer).
			HoverFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(style *core.StyleBuilder) { style.Background(core.ColorSurfaceActive) }).
			DisabledFunc(func(style *core.StyleBuilder) { style.Cursor(core.CursorDefault) }).
			Build()).
		OnClick(t.toggleReveal).
		OnPointer(t.handlePointer)
	if p.hasID {
		button.ID("toggle")
	}
	semantics := core.NewSemantics().
		Role(core.RoleButton).
		Label(label).
		OnActivate(t.toggleReveal)
	return core.WithSemantics(semantics.Build(), button)
}
