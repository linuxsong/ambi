package core

// SelectionScopeElement is a zero-RenderNode transparent wrapper that enables
// continuous read-only text selection across participating descendants of child.
// It introduces no layout box and intentionally exposes no concrete node methods
// (no Style/ID/Key/Ref). Opting a scope host into Tab order is done on the
// wrapped concrete element (e.g. SelectionScope(Div(...).Focusable(true))).
type SelectionScopeElement struct {
	child Element
}

// SelectionScope wraps child in a read-only text selection scope without
// creating an extra RenderNode (D4663 #S6, D4665 #S6-entry).
// Always returns a non-nil *SelectionScopeElement so ADR-131 empty-slot
// occupancy is preserved.
func SelectionScope(child Element) *SelectionScopeElement {
	return &SelectionScopeElement{child: child}
}

func (*SelectionScopeElement) isElement() {}

func (s *SelectionScopeElement) isNilElem() bool { return s == nil }

func (s *SelectionScopeElement) wrappedChild() Element {
	if s == nil {
		return nil
	}
	return s.child
}

type selectionExcludedElement struct {
	child Element
}

func (*selectionExcludedElement) isElement() {}

func (e *selectionExcludedElement) isNilElem() bool { return e == nil }

func (e *selectionExcludedElement) wrappedChild() Element {
	if e == nil {
		return nil
	}
	return e.child
}

// SelectionExcluded excludes child and its subtree from any enclosing
// SelectionScope without creating a RenderNode. Empty single-slot subtrees
// return emptySlotSingleton with zero allocations (D4663 #S6, D4665 #S6-entry).
func SelectionExcluded(child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &selectionExcludedElement{child: child}
}

var (
	_ Element            = (*SelectionScopeElement)(nil)
	_ nilCheckable       = (*SelectionScopeElement)(nil)
	_ transparentWrapper = (*SelectionScopeElement)(nil)

	_ Element            = (*selectionExcludedElement)(nil)
	_ nilCheckable       = (*selectionExcludedElement)(nil)
	_ transparentWrapper = (*selectionExcludedElement)(nil)
)

// TextSelectionBoundary addresses a UTF-8 byte offset inside a participating node (D4663 #S3).
type TextSelectionBoundary struct {
	NodeID NodeID
	Offset int
}

// TextSelectionEndpoint identifies one directed endpoint (Anchor or Focus) of a
// read-only text selection in UTF-8 byte offsets (D4665 #S5-naming, D4663 #S5).
type TextSelectionEndpoint struct {
	NodeID           NodeID
	SemanticID       string
	ParticipantIndex int
	Offset           int
	Redacted         bool
}

// SelectedTextSegment describes the selected slice of one participating text node (D4663 #S5).
type SelectedTextSegment struct {
	NodeID           NodeID
	SemanticID       string
	ParticipantIndex int
	Start            int    // inclusive source UTF-8 byte offset (0 when Redacted)
	End              int    // exclusive source UTF-8 byte offset (0 when Redacted)
	Text             string // projected text with ADR-105 AlternativeText ("" when Redacted)
	Full             bool
	Private          bool
	Redacted         bool
}

// TextSelectionSnapshot is a value snapshot of the active read-only text selection.
// Redacted and HasPrivate coexist orthogonally (D4663 #S5). Public accessors
// always clone Segments via slices.Clone (D4473 #RICH-1).
type TextSelectionSnapshot struct {
	ScopeNodeID     NodeID
	ScopeSemanticID string
	Anchor          TextSelectionEndpoint
	Focus           TextSelectionEndpoint
	PlainText       string
	Segments        []SelectedTextSegment
	HasPrivate      bool
	Redacted        bool
}
