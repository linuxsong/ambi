//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/ebitengine/purego/objc"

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
		h1El := w.ax.nodes[axKey{id: "box/h1"}].el
		opt1El := w.ax.nodes[axKey{id: "box/o1"}].el
		opt2El := w.ax.nodes[axKey{id: "box/o2"}].el

		// Shallow copies bypass Ax node pointer-reuse fast path to verify sentinel 99 survives republishing.
		send(h1El, "setAccessibilityIndex:", int64(99))
		h1Next := *h1
		boxNext := *box
		boxNext.Children = []*platform.AXNode{&h1Next, opt1, opt2}
		w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{emptyBox, &boxNext}})
		if got := int(send(h1El, "accessibilityIndex")); got != 99 {
			t.Errorf("heading AXIndex = %d, sentinel 99 overwritten", got)
		}
		if send(h1El, "isAccessibilitySelected")&1 != 0 {
			t.Error("heading unexpectedly reported selected")
		}

		if got := goString(send(boxEl, "accessibilityRole")); got != "AXList" {
			t.Errorf("listbox role = %q, want AXList", got)
		}
		if got := int(send(boxEl, "accessibilityRowCount")); got != 2 {
			t.Errorf("listbox AXRowCount = %d, want 2", got)
		}
		if got := goString(send(h1El, "accessibilityRole")); got != "AXHeading" {
			t.Errorf("heading role = %q, want AXHeading", got)
		}
		for _, tc := range []struct {
			name    string
			el      objc.ID
			wantIdx int
			wantSel bool
		}{
			{"opt1", opt1El, 0, true},
			{"opt2", opt2El, 1, false},
		} {
			if got := goString(send(tc.el, "accessibilityRole")); got != "AXRow" {
				t.Errorf("%s role = %q, want AXRow", tc.name, got)
			}
			if got := int(send(tc.el, "accessibilityIndex")); got != tc.wantIdx {
				t.Errorf("%s AXIndex = %d, want %d", tc.name, got, tc.wantIdx)
			}
			if sel := send(tc.el, "isAccessibilitySelected")&1 != 0; sel != tc.wantSel {
				t.Errorf("%s selected = %v, want %v", tc.name, sel, tc.wantSel)
			}
		}
		if got := axArray(send(boxEl, "accessibilitySelectedChildren")); len(got) != 1 || got[0] != opt1El {
			t.Errorf("listbox AXSelectedChildren = %v, want [%#x]", got, opt1El)
		}
	})
}
