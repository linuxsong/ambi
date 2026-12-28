package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// AccessibilityNode is a public read-only mirror of the platform accessibility
// tree snapshot exported for a Headless window. Bounds uses full-word core.Rect
// (X/Y/Width/Height, per ADR-002).
type AccessibilityNode struct {
	ID                      string
	Role                    core.SemanticRole
	Label                   string
	Value                   string
	ValueText               string
	Min, Max                *float64
	Bounds                  core.Rect
	ShiftX, ShiftY          float32
	Scroller                bool
	Checked                 core.TriState
	Disabled                bool
	ReadOnly                bool
	Focused                 bool
	Selected                bool
	Secure                  bool
	Description             string
	Modal                   bool
	Busy                    bool
	Placeholder             string
	Required                bool
	Invalid                 bool
	Orientation             core.SemanticOrientation
	SortDirection           core.SortDirection
	Editable                bool
	Multiline               bool
	HighlightableSuggestion bool
	Live                    core.LivePoliteness
	LiveAtomic              bool
	ActiveDescendantID      string
	LabelledBy              []string // explicit IDs and opaque AX aliases matching AccessibilityNode.ID
	DescribedBy             []string // explicit IDs and opaque AX aliases matching AccessibilityNode.ID
	Expanded                *bool
	HasPopup                core.PopupKind
	Level                   int
	Index, Count            *int
	GridView                bool
	Multiselectable         bool
	RowCount, ColumnCount   *int
	RowIndex, ColumnIndex   *int
	Actions                 []string
	Children                []*AccessibilityNode
}

// Find searches the subtree rooted at n in preorder DFS for a node with id.
// It returns nil if n is nil, id is empty, or no node matches.
func (n *AccessibilityNode) Find(id string) *AccessibilityNode {
	if n == nil || id == "" {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, ch := range n.Children {
		if found := ch.Find(id); found != nil {
			return found
		}
	}
	return nil
}

// Announcement records an imperative accessibility announcement captured by a
// Headless window.
type Announcement struct {
	Text       string
	Politeness core.LivePoliteness
}

// SemanticTree returns the latest committed immutable SemanticTree snapshot for
// h, or nil for nil, zero-value, or closed handles.
func (h *Headless) SemanticTree() *core.SemanticTree {
	if h.isNil() {
		return nil
	}
	st, _ := h.handle.SemanticTree().(*core.SemanticTree)
	return st
}

// Find looks up id in h's latest committed SemanticTree. It returns
// (core.SemNode{}, false) when h is nil, closed, has no tree, or id is empty or
// absent.
func (h *Headless) Find(id string) (core.SemNode, bool) {
	if h.isNil() || id == "" {
		return core.SemNode{}, false
	}
	return h.SemanticTree().Find(id)
}

// AccessibilityTree returns an independent read-only AccessibilityNode mirror
// of the platform accessibility tree for h's latest committed frame, or nil for
// nil, zero-value, or closed handles.
func (h *Headless) AccessibilityTree() *AccessibilityNode {
	if h.isNil() {
		return nil
	}
	return mapBridgeAccessibilityNode(h.handle.AccessibilityTree())
}

// Announcements returns a copy of all imperative accessibility announcements
// recorded on h since creation or the last ClearAnnouncements call.
func (h *Headless) Announcements() []Announcement {
	if h.isNil() {
		return nil
	}
	src := h.handle.Announcements()
	if len(src) == 0 {
		return nil
	}
	out := make([]Announcement, len(src))
	for i, a := range src {
		out[i] = Announcement{
			Text:       a.Text,
			Politeness: mapBridgeLivePoliteness(a.Politeness),
		}
	}
	return out
}

// ClearAnnouncements clears all recorded imperative announcements on h.
func (h *Headless) ClearAnnouncements() {
	if h.isNil() {
		return
	}
	h.handle.ClearAnnouncements()
}

func mapBridgeTriState(v uint8) core.TriState {
	switch v {
	case corebridge.TriStateFalse:
		return core.TriStateFalse
	case corebridge.TriStateTrue:
		return core.TriStateTrue
	case corebridge.TriStateMixed:
		return core.TriStateMixed
	default:
		return core.TriStateUnset
	}
}

func mapBridgePopupKind(v uint8) core.PopupKind {
	switch v {
	case corebridge.PopupMenu:
		return core.PopupMenu
	case corebridge.PopupListbox:
		return core.PopupListbox
	case corebridge.PopupDialog:
		return core.PopupDialog
	default:
		return core.PopupNone
	}
}

func mapBridgeSortDirection(v uint8) core.SortDirection {
	switch v {
	case corebridge.SortAscending:
		return core.SortAscending
	case corebridge.SortDescending:
		return core.SortDescending
	default:
		return core.SortNone
	}
}

func mapBridgeLivePoliteness(v uint8) core.LivePoliteness {
	switch v {
	case corebridge.LiveOff:
		return core.LiveOff
	case corebridge.LivePolite:
		return core.LivePolite
	case corebridge.LiveAssertive:
		return core.LiveAssertive
	default:
		return core.LiveUnset
	}
}

func mapBridgeOrientation(v uint8) core.SemanticOrientation {
	switch v {
	case corebridge.OrientationHorizontal:
		return core.OrientationHorizontal
	case corebridge.OrientationVertical:
		return core.OrientationVertical
	default:
		return core.OrientationUnset
	}
}

func mapBridgeAccessibilityNode(src *corebridge.AccessibilityNode) *AccessibilityNode {
	if src == nil {
		return nil
	}
	out := &AccessibilityNode{
		ID:                      src.ID,
		Role:                    core.SemanticRole(src.Role),
		Label:                   src.Label,
		Value:                   src.Value,
		ValueText:               src.ValueText,
		Min:                     src.Min,
		Max:                     src.Max,
		Bounds:                  fromBridgeRect(src.Bounds),
		ShiftX:                  src.ShiftX,
		ShiftY:                  src.ShiftY,
		Scroller:                src.Scroller,
		Checked:                 mapBridgeTriState(src.Checked),
		Disabled:                src.Disabled,
		ReadOnly:                src.ReadOnly,
		Focused:                 src.Focused,
		Selected:                src.Selected,
		Secure:                  src.Secure,
		Description:             src.Description,
		Modal:                   src.Modal,
		Busy:                    src.Busy,
		Placeholder:             src.Placeholder,
		Required:                src.Required,
		Invalid:                 src.Invalid,
		Orientation:             mapBridgeOrientation(src.Orientation),
		SortDirection:           mapBridgeSortDirection(src.SortDirection),
		Editable:                src.Editable,
		Multiline:               src.Multiline,
		HighlightableSuggestion: src.HighlightableSuggestion,
		Live:                    mapBridgeLivePoliteness(src.Live),
		LiveAtomic:              src.LiveAtomic,
		ActiveDescendantID:      src.ActiveDescendantID,
		LabelledBy:              src.LabelledBy,
		DescribedBy:             src.DescribedBy,
		Expanded:                src.Expanded,
		HasPopup:                mapBridgePopupKind(src.HasPopup),
		Level:                   src.Level,
		Index:                   src.Index,
		Count:                   src.Count,
		GridView:                src.GridView,
		Multiselectable:         src.Multiselectable,
		RowCount:                src.RowCount,
		ColumnCount:             src.ColumnCount,
		RowIndex:                src.RowIndex,
		ColumnIndex:             src.ColumnIndex,
		Actions:                 src.Actions,
	}
	if len(src.Children) > 0 {
		out.Children = make([]*AccessibilityNode, len(src.Children))
		for i, ch := range src.Children {
			out.Children[i] = mapBridgeAccessibilityNode(ch)
		}
	}
	return out
}
