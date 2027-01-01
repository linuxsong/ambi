package widgets

import "github.com/linuxsong/ambi/core"

// SearchFieldElement configures a controlled single-line search input.
type SearchFieldElement struct {
	input textInputConfig
}

// SearchField returns a controlled search input with search and clear accessories.
func SearchField(value string) *SearchFieldElement {
	e := &SearchFieldElement{}
	e.input.value = value
	return e
}

// State selects an external text state; nil restores the mount-owned strict state.
func (e *SearchFieldElement) State(state *core.TextFieldState) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.externalState = state
	return e
}

// Placeholder sets the hint shown while the query is empty.
func (e *SearchFieldElement) Placeholder(placeholder string) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.placeholder = placeholder
	return e
}

// Label sets the explicit accessible label, including an explicitly empty label.
func (e *SearchFieldElement) Label(label string) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.label = label
	e.input.hasLabel = true
	return e
}

// Disabled disables interaction and removes the input from focus order.
func (e *SearchFieldElement) Disabled(disabled bool) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.disabled = disabled
	return e
}

// ReadOnly preserves focus, selection, copying, scrolling, and submission while blocking edits.
func (e *SearchFieldElement) ReadOnly(readOnly bool) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.readOnly = readOnly
	return e
}

// Invalid marks the input as having failed validation.
func (e *SearchFieldElement) Invalid(invalid bool) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.invalid = invalid
	return e
}

// InputFilter sets the filter applied to user and native semantic edits.
func (e *SearchFieldElement) InputFilter(filter core.InputFilter) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.inputFilter = filter
	return e
}

// OnChange sets the callback for each committed input edit.
func (e *SearchFieldElement) OnChange(fn func(*core.Cx, string)) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.onChange = fn
	return e
}

// OnSelectionChange sets the selection callback.
func (e *SearchFieldElement) OnSelectionChange(fn func(*core.Cx, core.TextSelection)) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSelectionChange = fn
	return e
}

// OnEditEnd sets the focus-session completion callback.
func (e *SearchFieldElement) OnEditEnd(fn func(*core.Cx, core.EditEndEvent)) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.onEditEnd = fn
	return e
}

// OnPaste sets the paste interceptor.
func (e *SearchFieldElement) OnPaste(fn func(*core.Cx, core.PasteEvent) bool) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.onPaste = fn
	return e
}

// OnSubmit sets the Enter callback, including submission of an empty query.
func (e *SearchFieldElement) OnSubmit(fn func(*core.Cx)) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.onSubmit = fn
	return e
}

// Action dispatches call after OnSubmit.
func (e *SearchFieldElement) Action(call core.ActionCall) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.action = call
	return e
}

// ScrollController attaches a controller to the input's horizontal scrolling.
func (e *SearchFieldElement) ScrollController(controller *core.ScrollController) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollController = controller
	return e
}

// OnScroll sets the scroll notification callback.
func (e *SearchFieldElement) OnScroll(fn func(*core.Cx, core.ScrollInfo)) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.onScroll = fn
	return e
}

// ScrollChain sets boundary scroll propagation behavior.
func (e *SearchFieldElement) ScrollChain(behavior core.ScrollChainBehavior) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.scrollChain = behavior
	return e
}

// Style appends custom styles onto the input root.
func (e *SearchFieldElement) Style(styles ...core.Style) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the input root.
func (e *SearchFieldElement) Paint(bindings core.PaintBindings) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPaint(bindings)
	return e
}

// Ref binds ref to the input root node.
func (e *SearchFieldElement) Ref(ref *core.Ref) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setRef(ref)
	return e
}

// Private marks the input root as privacy-sensitive.
func (e *SearchFieldElement) Private() *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the input root.
func (e *SearchFieldElement) ID(id string) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the input shell.
func (e *SearchFieldElement) ScopeID(scope string) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the input shell.
func (e *SearchFieldElement) Key(key string) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the input shell.
func (e *SearchFieldElement) GlobalKey(key core.GlobalKey) *SearchFieldElement {
	if e == nil {
		return nil
	}
	e.input.common.setGlobalKey(key)
	return e
}

// Element freezes the SearchField builder into an immutable core.Element.
func (e *SearchFieldElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := e.input.freeze(textInputKindSearch)
	p.clearable = true
	return mountTextInput(p)
}
