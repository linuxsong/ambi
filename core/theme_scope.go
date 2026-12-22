package core

type themeScopeElement struct {
	theme *Theme
	child Element
}

func (*themeScopeElement) isElement() {}

func (t *themeScopeElement) isNilElem() bool { return t == nil }

func (t *themeScopeElement) wrappedChild() Element {
	if t == nil {
		return nil
	}
	return t.child
}

// WithTheme overrides the active Theme for descendants of child without creating a RenderNode.
// When th is nil, no override is applied. Valid empty single-slot subtrees return
// emptySlotSingleton with zero allocation; non-empty subtrees (including multi-element
// control flow) are validated during reconciliation via reconcileSingleRoot.
func WithTheme(th *Theme, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &themeScopeElement{
		theme: th,
		child: child,
	}
}

var (
	_ Element            = (*themeScopeElement)(nil)
	_ nilCheckable       = (*themeScopeElement)(nil)
	_ transparentWrapper = (*themeScopeElement)(nil)
)
