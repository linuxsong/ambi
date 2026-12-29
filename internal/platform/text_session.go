package platform

// TextInputSession identifies a focused IME session independently of whether
// the field carries an accessibility semantic ID (D4672).
// When FieldKey != 0, FieldKey is authoritative and ID is ignored for equality
// so anonymous fields (ID == "") have a stable identity and dynamically
// assigned accessibility IDs do not spuriously interrupt active compositions.
// When FieldKey == 0, non-empty ID acts as a compatibility fallback for legacy
// callers and tests that do not assign FieldKey.
type TextInputSession struct {
	FieldKey uint64
	ID       string
}

// NewTextInputSession builds the canonical IME session identity from (fieldKey, id).
func NewTextInputSession(fieldKey uint64, id string) TextInputSession {
	if fieldKey != 0 {
		return TextInputSession{FieldKey: fieldKey}
	}
	return TextInputSession{ID: id}
}

// TextInputSessionOf returns the canonical IME session identity for ti.
// A nil ti or one with both FieldKey == 0 and ID == "" yields the zero value.
func TextInputSessionOf(ti *TextInput) TextInputSession {
	if ti == nil {
		return TextInputSession{}
	}
	return NewTextInputSession(ti.FieldKey, ti.ID)
}

// Active reports whether s identifies a focused IME session.
func (s TextInputSession) Active() bool {
	return s.FieldKey != 0 || s.ID != ""
}

// CheckTextInputSession verifies whether (session, id) is still live on h
// between frames. When session.FieldKey != 0, TextInputSessionHandler is
// authoritative; if h does not implement it and id is non-empty,
// TextInputFocusHandler is consulted as a compatibility fallback.
// When session.FieldKey == 0, TextInputFocusHandler is consulted if present.
// checked is false when h implements no applicable verification interface.
func CheckTextInputSession(h Handler, session TextInputSession, id string) (live bool, checked bool) {
	if session.FieldKey != 0 {
		if sh, ok := h.(TextInputSessionHandler); ok {
			return sh.TextInputSessionActive(session.FieldKey), true
		}
		if id != "" {
			if fh, ok := h.(TextInputFocusHandler); ok {
				return fh.TextInputFocused(id), true
			}
		}
		return true, false
	}
	checkID := session.ID
	if checkID == "" {
		checkID = id
	}
	if fh, ok := h.(TextInputFocusHandler); ok {
		return fh.TextInputFocused(checkID), true
	}
	return true, false
}
