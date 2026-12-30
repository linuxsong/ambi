package dev

import "github.com/linuxsong/ambi/core"

// TextSelection returns a cloned value snapshot of the active read-only text
// selection from h's latest committed SemanticTree, or (zero, false) when
// h is nil, closed, or no selection is active (D4663 #S5, D4665 #S4).
func (h *Headless) TextSelection() (core.TextSelectionSnapshot, bool) {
	if h.isNil() {
		return core.TextSelectionSnapshot{}, false
	}
	return h.SemanticTree().TextSelection()
}

// SelectedText returns the projected selected text for the node with explicit
// ID id from h's latest committed frame, or "" if absent or unselected.
func (h *Headless) SelectedText(id string) string {
	if h.isNil() || id == "" {
		return ""
	}
	info, err := h.handle.Inspect(id)
	if err != nil {
		return ""
	}
	return selectedTextFromHeadless(h.SemanticTree(), core.NodeID(info.NodeID))
}

// SelectedTextPath returns the projected selected text for the node at
// canonical path from h's latest committed frame, or "" if absent or unselected.
func (h *Headless) SelectedTextPath(path string) string {
	if h.isNil() || path == "" {
		return ""
	}
	info, err := h.handle.InspectPath(path)
	if err != nil {
		return ""
	}
	return selectedTextFromHeadless(h.SemanticTree(), core.NodeID(info.NodeID))
}

func selectedTextFromHeadless(tree *core.SemanticTree, nodeID core.NodeID) string {
	if tree == nil || !nodeID.Valid() {
		return ""
	}
	snap, ok := tree.TextSelection()
	if !ok {
		return ""
	}
	for i := range snap.Segments {
		if snap.Segments[i].NodeID == nodeID {
			return snap.Segments[i].Text
		}
	}
	if snap.ScopeNodeID == nodeID {
		return snap.PlainText
	}
	return ""
}
