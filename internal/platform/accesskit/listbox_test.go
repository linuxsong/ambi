package accesskit

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestListBoxAndOptionRoles(t *testing.T) {
	cases := []struct {
		name       string
		node       platform.AXNode
		collection role
		want       role
	}{
		{
			name: "explicit empty listbox",
			node: platform.AXNode{Role: "listbox"},
			want: roleListBox,
		},
		{
			name: "listbox with heading only",
			node: platform.AXNode{Role: "listbox", Children: []*platform.AXNode{{Role: "heading", Label: "Group"}}},
			want: roleListBox,
		},
		{
			name: "standalone option",
			node: platform.AXNode{Role: "option"},
			want: roleListBoxOption,
		},
		{
			name:       "option in listbox",
			node:       platform.AXNode{Role: "option"},
			collection: roleListBox,
			want:       roleListBoxOption,
		},
		{
			name:       "legacy row in listbox",
			node:       platform.AXNode{Role: "row"},
			collection: roleListBox,
			want:       roleListBoxOption,
		},
		{
			name:       "static listitem in listbox stays listitem",
			node:       platform.AXNode{Role: "listitem"},
			collection: roleListBox,
			want:       roleListItem,
		},
		{
			name: "inferred list with interactive row stays listbox",
			node: platform.AXNode{Role: "list", Children: []*platform.AXNode{{Role: "row", Actions: []string{"press"}}}},
			want: roleListBox,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := nodeRole(&tc.node, tc.collection); got != tc.want {
				t.Fatalf("nodeRole(%+v, %v) = %d, want %d", tc.node, tc.collection, got, tc.want)
			}
		})
	}

	var m mapper
	emptyBox := &platform.AXNode{ID: "empty-box", Role: "listbox", Label: "Empty", Checked: -1}
	heading := &platform.AXNode{ID: "box/h", Role: "heading", Label: "Fruits", Checked: -1}
	optA := &platform.AXNode{ID: "box/a", Role: "option", Label: "Apple", Index: new(0), Count: new(2), Selected: false, Checked: -1, Actions: []string{"press", "select"}}
	optB := &platform.AXNode{ID: "box/b", Role: "option", Label: "Banana", Index: new(1), Count: new(2), Selected: true, Checked: -1, Actions: []string{"press", "select"}}
	box := &platform.AXNode{
		ID:       "box",
		Role:     "listbox",
		Label:    "Fruits",
		Count:    new(2),
		Checked:  -1,
		Children: []*platform.AXNode{heading, optA, optB},
	}
	standaloneOpt := &platform.AXNode{ID: "solo-opt", Role: "option", Label: "Solo", Checked: -1}

	update := m.update(windowTree(emptyBox, box, standaloneOpt), nil)
	if n := nodeWithID(t, update, m.id("empty-box")); n.role != roleListBox {
		t.Fatalf("empty listbox role = %d, want %d", n.role, roleListBox)
	}
	gotBox := nodeWithID(t, update, m.id("box"))
	if gotBox.role != roleListBox || gotBox.setSize == nil || *gotBox.setSize != 2 {
		t.Fatalf("box = %+v, want roleListBox setSize=2", gotBox)
	}
	gotHeading := nodeWithID(t, update, m.id("box/h"))
	if gotHeading.role != roleHeading || gotHeading.positionInSet != nil || gotHeading.selected != nil {
		t.Fatalf("section heading = %+v, want roleHeading without selection or position", gotHeading)
	}
	gotA := nodeWithID(t, update, m.id("box/a"))
	if gotA.role != roleListBoxOption || gotA.selected == nil || *gotA.selected ||
		gotA.positionInSet == nil || *gotA.positionInSet != 0 ||
		gotA.setSize == nil || *gotA.setSize != 2 || !slices.Contains(gotA.actions, actionClick) {
		t.Fatalf("optA = %+v, want unselected roleListBoxOption index=0 setSize=2 click", gotA)
	}
	gotB := nodeWithID(t, update, m.id("box/b"))
	if gotB.role != roleListBoxOption || gotB.selected == nil || !*gotB.selected ||
		gotB.positionInSet == nil || *gotB.positionInSet != 1 ||
		gotB.setSize == nil || *gotB.setSize != 2 {
		t.Fatalf("optB = %+v, want selected roleListBoxOption index=1 setSize=2", gotB)
	}
	gotSolo := nodeWithID(t, update, m.id("solo-opt"))
	if gotSolo.role != roleListBoxOption || gotSolo.selected == nil || *gotSolo.selected {
		t.Fatalf("standalone option = %+v, want unselected roleListBoxOption", gotSolo)
	}
}

func TestListBoxActiveDescendantAndMultiSelect(t *testing.T) {
	var m mapper
	makeTree := func(activeID string, open bool) *platform.AXNode {
		trig := &platform.AXNode{
			ID:                 "trigger",
			Role:               "button",
			Label:              "Choose tags",
			Focused:            true,
			HasPopup:           "listbox",
			Expanded:           new(open),
			ActiveDescendantID: activeID,
			Checked:            -1,
			Actions:            []string{"press", "focus"},
		}
		if !open {
			return windowTree(trig)
		}
		popup := &platform.AXNode{
			ID:              "popup-list",
			Role:            "listbox",
			Label:           "Tags",
			Multiselectable: true,
			Count:           new(2),
			Checked:         -1,
			Children: []*platform.AXNode{
				{ID: "popup-list/0", Role: "option", Label: "Go", Index: new(0), Selected: true, Checked: -1, Actions: []string{"press", "select", "deselect"}},
				{ID: "popup-list/1", Role: "option", Label: "Rust", Index: new(1), Selected: false, Checked: -1, Actions: []string{"press", "select", "deselect"}},
			},
		}
		return windowTree(trig, popup)
	}

	u1 := m.update(makeTree("popup-list/1", true), nil)
	trigID := m.id("trigger")
	if u1.focus != trigID {
		t.Fatalf("focus = %d, want trigger %d", u1.focus, trigID)
	}
	trig := nodeWithID(t, u1, trigID)
	if trig.activeDescendant != m.id("popup-list/1") {
		t.Fatalf("trigger activeDescendant = %d, want %d", trig.activeDescendant, m.id("popup-list/1"))
	}
	popup := nodeWithID(t, u1, m.id("popup-list"))
	if popup.role != roleListBox || !popup.multiselectable {
		t.Fatalf("popup = %+v, want multiselectable roleListBox", popup)
	}
	opt0 := nodeWithID(t, u1, m.id("popup-list/0"))
	opt1 := nodeWithID(t, u1, m.id("popup-list/1"))
	if opt0.role != roleListBoxOption || opt0.selected == nil || !*opt0.selected {
		t.Fatalf("opt0 = %+v, want selected roleListBoxOption", opt0)
	}
	if opt1.role != roleListBoxOption || opt1.selected == nil || *opt1.selected {
		t.Fatalf("opt1 = %+v, want unselected roleListBoxOption", opt1)
	}

	u2 := m.update(makeTree("popup-list/0", true), nil)
	if got := nodeWithID(t, u2, trigID).activeDescendant; got != m.id("popup-list/0") {
		t.Fatalf("updated activeDescendant = %d, want %d", got, m.id("popup-list/0"))
	}

	u3 := m.update(makeTree("", false), nil)
	if got := nodeWithID(t, u3, trigID).activeDescendant; got != 0 {
		t.Fatalf("closed activeDescendant = %d, want 0", got)
	}
}
