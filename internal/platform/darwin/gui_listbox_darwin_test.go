//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIAccessibilityListBoxAndOption(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi listbox AX", Width: 320, Height: 240, Hidden: true}, &recorder{})
	emptyBox := &platform.AXNode{ID: "empty", Role: "listbox", Label: "Empty", Checked: -1}
	h1 := &platform.AXNode{ID: "box/h1", Role: "heading", Label: "Group", Checked: -1}
	opt1 := &platform.AXNode{ID: "box/o1", Role: "option", Label: "Alpha", Index: new(0), Selected: true, Checked: -1, Actions: []string{"press", "select"}}
	opt2 := &platform.AXNode{ID: "box/o2", Role: "option", Label: "Beta", Index: new(1), Checked: -1, Actions: []string{"press", "select"}}
	box := &platform.AXNode{
		ID:       "box",
		Role:     "listbox",
		Label:    "Choices",
		Count:    new(2),
		Checked:  -1,
		Children: []*platform.AXNode{h1, opt1, opt2},
	}

	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{emptyBox, box}})

		emptyEl := w.ax.nodes[axKey{id: "empty"}].el
		if got := goString(send(emptyEl, "accessibilityRole")); got != "AXList" {
			t.Errorf("empty listbox role = %q, want AXList", got)
		}
		boxEl := w.ax.nodes[axKey{id: "box"}].el
		if got := goString(send(boxEl, "accessibilityRole")); got != "AXList" {
			t.Errorf("listbox role = %q, want AXList", got)
		}
		h1El := w.ax.nodes[axKey{id: "box/h1"}].el
		if got := goString(send(h1El, "accessibilityRole")); got != "AXHeading" {
			t.Errorf("heading role = %q, want AXHeading", got)
		}
		opt1El := w.ax.nodes[axKey{id: "box/o1"}].el
		opt2El := w.ax.nodes[axKey{id: "box/o2"}].el
		if got := goString(send(opt1El, "accessibilityRole")); got != "AXRow" {
			t.Errorf("option 1 role = %q, want AXRow", got)
		}
		if got := goString(send(opt2El, "accessibilityRole")); got != "AXRow" {
			t.Errorf("option 2 role = %q, want AXRow", got)
		}
		if got := axArray(send(boxEl, "accessibilitySelectedChildren")); len(got) != 1 || got[0] != opt1El {
			t.Errorf("listbox AXSelectedChildren = %v, want [%#x]", got, opt1El)
		}
	})
}
