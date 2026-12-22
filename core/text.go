package core

// TextElement describes a text leaf node produced by Text.
type TextElement struct {
	content   string
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey GlobalKey
	private   bool
}

func (*TextElement) isElement() {}

func (t *TextElement) isNilElem() bool { return t == nil }

// Text constructs a text element displaying content.
func Text(content string) *TextElement {
	return &TextElement{content: content}
}

// Style appends immutable styles left-to-right onto t, skipping zero styles.
func (t *TextElement) Style(styles ...Style) *TextElement {
	if t == nil {
		return nil
	}
	for _, s := range styles {
		t.style.appendStyle(s)
	}
	return t
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (t *TextElement) Paint(b PaintBindings) *TextElement {
	if t == nil {
		return nil
	}
	if b.isEmpty() {
		t.paint = nil
		return t
	}
	cp := b
	t.paint = &cp
	return t
}

// Ref binds r to the reconciled NodeID of this text element.
func (t *TextElement) Ref(r *Ref) *TextElement {
	if t == nil {
		return nil
	}
	t.ref = r
	return t
}

// Private marks this text element as privacy-sensitive.
func (t *TextElement) Private() *TextElement {
	if t == nil {
		return nil
	}
	t.private = true
	return t
}

// ID sets the explicit external node ID of this text element.
func (t *TextElement) ID(id string) *TextElement {
	if t == nil {
		return nil
	}
	t.id = id
	return t
}

// ScopeID establishes a descendant semantic path namespace on this text element.
func (t *TextElement) ScopeID(scope string) *TextElement {
	if t == nil {
		return nil
	}
	t.scopeID = scope
	return t
}

// Key sets the explicit reconciliation key (allowing '/') of this text element.
func (t *TextElement) Key(key string) *TextElement {
	if t == nil {
		return nil
	}
	t.key = key
	t.hasKey = true
	return t
}

// GlobalKey sets the cross-parent migration key of this text element.
func (t *TextElement) GlobalKey(key GlobalKey) *TextElement {
	if t == nil {
		return nil
	}
	t.globalKey = key
	return t
}

var (
	_ Element      = (*TextElement)(nil)
	_ nilCheckable = (*TextElement)(nil)
)
