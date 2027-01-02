package widgets

import "github.com/linuxsong/ambi/core"

// TextAreaElement configures a controlled multi-line text input.
type TextAreaElement struct {
	input      textInputConfig
	rows       int
	maxRows    int
	acceptsTab bool
}

// TextArea returns a controlled multi-line text input displaying value.
func TextArea(value string) *TextAreaElement {
	e := &TextAreaElement{rows: 3}
	e.input.value = value
	return e
}

// State selects an external text state; nil restores the mount-owned strict state.
func (e *TextAreaElement) State(state *core.TextFieldState) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.externalState = state
	return e
}

// Placeholder sets the hint shown while the input is empty.
func (e *TextAreaElement) Placeholder(placeholder string) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.placeholder = placeholder
	return e
}

// Label sets the explicit accessible label, including an explicitly empty label.
func (e *TextAreaElement) Label(label string) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.label = label
	e.input.hasLabel = true
	return e
}

// Disabled disables interaction and removes the input from focus order.
func (e *TextAreaElement) Disabled(disabled bool) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.disabled = disabled
	return e
}

// ReadOnly preserves focus, selection, copying, and scrolling while blocking edits.
func (e *TextAreaElement) ReadOnly(readOnly bool) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.readOnly = readOnly
	return e
}

// Invalid marks the input as having failed validation.
func (e *TextAreaElement) Invalid(invalid bool) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.invalid = invalid
	return e
}

// InputFilter sets the filter applied to user and native semantic edits.
func (e *TextAreaElement) InputFilter(filter core.InputFilter) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.inputFilter = filter
	return e
}

// OnChange sets the callback for each committed input edit.
func (e *TextAreaElement) OnChange(fn func(*core.Cx, string)) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.onChange = fn
	return e
}

// OnSelectionChange sets the selection callback.
func (e *TextAreaElement) OnSelectionChange(fn func(*core.Cx, core.TextSelection)) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.onSelectionChange = fn
	return e
}

// OnEditEnd sets the focus-session completion callback.
func (e *TextAreaElement) OnEditEnd(fn func(*core.Cx, core.EditEndEvent)) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.onEditEnd = fn
	return e
}

// OnPaste sets the paste interceptor.
func (e *TextAreaElement) OnPaste(fn func(*core.Cx, core.PasteEvent) bool) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.onPaste = fn
	return e
}

// OnSubmit sets the Mod+Enter callback.
func (e *TextAreaElement) OnSubmit(fn func(*core.Cx)) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.onSubmit = fn
	return e
}

// Action dispatches call after OnSubmit.
func (e *TextAreaElement) Action(call core.ActionCall) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.action = call
	return e
}

// ScrollController attaches a controller to the input's vertical scrolling.
func (e *TextAreaElement) ScrollController(controller *core.ScrollController) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.scrollController = controller
	return e
}

// OnScroll sets the scroll notification callback.
func (e *TextAreaElement) OnScroll(fn func(*core.Cx, core.ScrollInfo)) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.onScroll = fn
	return e
}

// ScrollChain sets boundary scroll propagation behavior.
func (e *TextAreaElement) ScrollChain(behavior core.ScrollChainBehavior) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.scrollChain = behavior
	return e
}

// Rows sets the minimum visible rows, clamped to at least one.
func (e *TextAreaElement) Rows(rows int) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.rows = max(1, rows)
	return e
}

// MaxRows sets the growth limit; values at or below Rows keep a fixed height.
func (e *TextAreaElement) MaxRows(maxRows int) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.maxRows = maxRows
	return e
}

// AcceptsTab controls whether Tab edits indentation instead of moving focus.
func (e *TextAreaElement) AcceptsTab(acceptsTab bool) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.acceptsTab = acceptsTab
	return e
}

// Style appends custom styles onto the input root.
func (e *TextAreaElement) Style(styles ...core.Style) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the input root.
func (e *TextAreaElement) Paint(bindings core.PaintBindings) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setPaint(bindings)
	return e
}

// Ref binds ref to the input root node.
func (e *TextAreaElement) Ref(ref *core.Ref) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setRef(ref)
	return e
}

// Private marks the input root as privacy-sensitive.
func (e *TextAreaElement) Private() *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the input root.
func (e *TextAreaElement) ID(id string) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the input shell.
func (e *TextAreaElement) ScopeID(scope string) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the input shell.
func (e *TextAreaElement) Key(key string) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the input shell.
func (e *TextAreaElement) GlobalKey(key core.GlobalKey) *TextAreaElement {
	if e == nil {
		return nil
	}
	e.input.common.setGlobalKey(key)
	return e
}

// Element freezes the TextArea builder into an immutable core.Element.
func (e *TextAreaElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := e.input.freeze(textInputKindArea)
	p.rows = e.rows
	p.maxRows = e.maxRows
	p.acceptsTab = e.acceptsTab
	return mountTextInput(p)
}
