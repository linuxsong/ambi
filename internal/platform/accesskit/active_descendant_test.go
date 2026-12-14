package accesskit

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestSuggestingFieldActiveDescendant(t *testing.T) {
	for _, role := range []string{"searchbox", "combobox"} {
		t.Run(role, func(t *testing.T) {
			var m mapper
			field := editField("query", false)
			field.Role, field.Editable, field.Value = role, role == "combobox", "Pa"
			field.ActiveDescendantID = "Paris"
			popup := &platform.AXNode{ID: "suggestions", Role: "list", Children: []*platform.AXNode{
				{ID: "Paris", Role: "row", Label: "Paris", Selected: true, Actions: []string{"press"}},
				{ID: "Palermo", Role: "row", Label: "Palermo", HighlightableSuggestion: true, Actions: []string{"press"}},
			}}
			snapshot := platform.AccessibleText{ID: field.ID, Text: field.Value, Anchor: 0, Caret: 2,
				Lines: []platform.TextLine{{End: 2, Clusters: []int{1, 1}, WordStarts: []int{0}}}}
			check := func(field, popup *platform.AXNode, want string) {
				t.Helper()
				update := m.updateSnapshot(windowTree(field, popup), snapshot)
				id := m.id(field.ID)
				if update.focus != id {
					t.Fatalf("tree focus moved to %d, want the input %d", update.focus, id)
				}
				var target uint64
				if want != "" {
					target = m.id(want)
				}
				editor := nodeWithID(t, update, id)
				if editor.activeDescendant != target {
					t.Fatalf("active descendant = %d, want %d", editor.activeDescendant, target)
				}
				count := 0
				for _, n := range update.nodes {
					if n.id == id {
						count++
					}
				}
				if count != 1 {
					t.Fatalf("input appears %d times in the update", count)
				}
				if role == "searchbox" && (editor.selection == nil || len(editor.children) != 1 || editor.value != snapshot.Text) {
					t.Fatalf("active descendant lost editor data: %+v", editor)
				}
			}
			check(field, popup, "Paris")
			if op, ok := m.action(actionRequest{target: m.id("Palermo"), action: actionClick}); !ok || op.name != "highlight_suggestion" {
				t.Fatalf("native click committed the suggestion: %+v, %v", op, ok)
			}
			next := *field
			next.ActiveDescendantID = "Palermo"
			check(&next, popup, "Palermo") // popup subtree is shared
			check(&next, nil, "")          // stale target was retired even with a shared field
			check(&next, popup, "Palermo")
			closed := next
			closed.ActiveDescendantID = ""
			check(&closed, nil, "")
		})
	}
}

func TestCollectionActiveDescendant(t *testing.T) {
	for _, tc := range []struct {
		name     string
		role     string
		itemRole string
	}{
		{"list", "list", "row"},
		{"tree", "tree", "treeitem"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m mapper
			item := func(id string, selected bool) *platform.AXNode {
				return &platform.AXNode{ID: id, Role: tc.itemRole, Label: id, Selected: selected, Actions: []string{"focus", "select"}}
			}
			check := func(focused bool, activeID string, items ...*platform.AXNode) {
				t.Helper()
				col := &platform.AXNode{
					ID:                 "col",
					Role:               tc.role,
					Label:              "Items",
					Focused:            focused,
					ActiveDescendantID: activeID,
					Children:           items,
				}
				u := m.update(windowTree(col), nil)
				id := m.id("col")
				if focused && u.focus != id || !focused && u.focus == id {
					t.Fatalf("keyboard focus = %d, collection = %d, focused = %t", u.focus, id, focused)
				}
				var want uint64
				if focused && activeID != "" {
					if target := m.byKey[nodeKey{id: activeID}]; target != nil {
						want = target.node.id
					}
				}
				if got := m.byID[id].node.activeDescendant; got != want {
					t.Fatalf("active descendant = %d, want %d", got, want)
				}
			}
			a, b := item("a", true), item("b", false)
			check(true, "a", a, b)
			check(true, "b", item("a", false), item("b", true))
			// Multi-select keeps active descendant on the cursor item even when two rows are selected.
			check(true, "b", item("a", true), item("b", true))
			// Target scrolled out of realized children clears active descendant.
			check(true, "missing", item("a", true))
			// Explicitly cleared ActiveDescendantID clears active descendant.
			check(true, "", item("a", true), item("b", false))
			// Unfocused collection clears active descendant.
			check(true, "a", a, b)
			check(false, "", a, b)
		})
	}
}
