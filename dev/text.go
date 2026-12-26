package dev

// SendText injects a text input event without automatically running a frame.
// Nil, zero-value, and closed handles are safe no-ops.
func (h *Headless) SendText(text string) {
	if h.isNil() {
		return
	}
	h.handle.SendText(text)
}

// Type injects text grapheme-by-grapheme via TypeText and calls Settle once
// without advancing the manual clock. Calling Type from a non-settleable
// context panics; use SendText there.
func (h *Headless) Type(text string) {
	if h.isNil() {
		return
	}
	h.handle.TypeText(text)
	h.Settle()
}

// FieldText returns the text, caret focus byte offset, and selection anchor
// byte offset of the EditableText node with explicit ID id. It returns ok=false
// for nil, closed, missing, non-editable, or redacted nodes.
func (h *Headless) FieldText(id string) (text string, caret, anchor int, ok bool) {
	if h.isNil() {
		return "", 0, 0, false
	}
	return h.handle.FieldText(id)
}

// FieldTextPath returns the text, caret focus byte offset, and selection anchor
// byte offset of the EditableText node at semantic path. It returns ok=false
// for nil, closed, missing, non-editable, or redacted nodes.
func (h *Headless) FieldTextPath(path string) (text string, caret, anchor int, ok bool) {
	if h.isNil() {
		return "", 0, 0, false
	}
	return h.handle.FieldTextPath(path)
}
