package widgets

import "github.com/linuxsong/ambi/core"

// TextFieldElement configures a controlled single-line text input.
type TextFieldElement struct {
	input     textInputConfig
	leading   core.Element
	trailing  core.Element
	clearable bool
}

// TextField returns a controlled single-line text input displaying value.
func TextField(value string) *TextFieldElement {
	e := &TextFieldElement{}
	e.input.value = value
	return e
}

// State selects an external text state; nil restores the mount-owned strict state.
func (e *TextFieldElement) State(state *core.TextFieldState) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.externalState = state
	return e
}

// Placeholder sets the hint shown while the input is empty.
func (e *TextFieldElement) Placeholder(placeholder string) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.placeholder = placeholder
	return e
}

// Label sets the explicit accessible label, including an explicitly empty label.
func (e *TextFieldElement) Label(label string) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.label = label
	e.input.hasLabel = true
	return e
}

// Disabled disables interaction and removes the input from focus order.
func (e *TextFieldElement) Disabled(disabled bool) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.disabled = disabled
	return e
}

// ReadOnly preserves focus, selection, copying, and scrolling while blocking edits.
func (e *TextFieldElement) ReadOnly(readOnly bool) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.readOnly = readOnly
	return e
}

// Invalid marks the input as having failed validation.
func (e *TextFieldElement) Invalid(invalid bool) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.invalid = invalid
	return e
}

// InputFilter sets the filter applied to user and native semantic edits.
func (e *TextFieldElement) InputFilter(filter core.InputFilter) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.inputFilter = filter
	return e
}

// OnChange sets the callback for each committed input edit.
func (e *TextFieldElement) OnChange(fn func(*core.Cx, string)) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.onChange = fn
	return e
}

// OnSelectionChange sets the selection callback.
func (e *TextFieldElement) OnSelectionChange(fn func(*core.Cx, core.TextSelection)) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSelectionChange = fn
	return e
}

// OnEditEnd sets the focus-session completion callback.
func (e *TextFieldElement) OnEditEnd(fn func(*core.Cx, core.EditEndEvent)) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.onEditEnd = fn
	return e
}

// OnPaste sets the paste interceptor.
func (e *TextFieldElement) OnPaste(fn func(*core.Cx, core.PasteEvent) bool) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.onPaste = fn
	return e
}

// OnSubmit sets the Enter callback.
func (e *TextFieldElement) OnSubmit(fn func(*core.Cx)) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSubmit = fn
	return e
}

// Action dispatches call after OnSubmit.
func (e *TextFieldElement) Action(call core.ActionCall) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.action = call
	return e
}

// ScrollController attaches a controller to the input's horizontal scrolling.
func (e *TextFieldElement) ScrollController(controller *core.ScrollController) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollController = controller
	return e
}

// OnScroll sets the scroll notification callback.
func (e *TextFieldElement) OnScroll(fn func(*core.Cx, core.ScrollInfo)) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.onScroll = fn
	return e
}

// ScrollChain sets boundary scroll propagation behavior.
func (e *TextFieldElement) ScrollChain(behavior core.ScrollChainBehavior) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollChain = behavior
	return e
}

// Leading sets the stable leading accessory slot.
func (e *TextFieldElement) Leading(element core.Element) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.leading = element
	return e
}

// Trailing sets the stable trailing accessory slot.
func (e *TextFieldElement) Trailing(element core.Element) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.trailing = element
	return e
}

// Clearable enables the built-in clear button for nonempty editable text.
func (e *TextFieldElement) Clearable(clearable bool) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.clearable = clearable
	return e
}

// Style appends custom styles onto the input root.
func (e *TextFieldElement) Style(styles ...core.Style) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the input root.
func (e *TextFieldElement) Paint(bindings core.PaintBindings) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPaint(bindings)
	return e
}

// Ref binds ref to the input root node.
func (e *TextFieldElement) Ref(ref *core.Ref) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setRef(ref)
	return e
}

// Private marks the input root as privacy-sensitive.
func (e *TextFieldElement) Private() *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the input root.
func (e *TextFieldElement) ID(id string) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the input shell.
func (e *TextFieldElement) ScopeID(scope string) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the input shell.
func (e *TextFieldElement) Key(key string) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the input shell.
func (e *TextFieldElement) GlobalKey(key core.GlobalKey) *TextFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setGlobalKey(key)
	return e
}

// Element freezes the TextField builder into an immutable core.Element.
func (e *TextFieldElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := e.input.freeze(textInputKindField)
	p.leading, p.hasLeading = core.SingleSlot(e.leading)
	p.trailing, p.hasTrailing = core.SingleSlot(e.trailing)
	p.clearable = e.clearable
	return mountTextInput(p)
}
