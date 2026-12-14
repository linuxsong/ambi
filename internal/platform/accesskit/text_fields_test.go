package accesskit

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type textFieldFixture struct {
	focus, value  string
	secretLength  int
	anchor, caret int
}

func (f *textFieldFixture) TextLines(id string) (platform.AccessibleText, bool) {
	if id != f.focus || id != "edit" {
		return platform.AccessibleText{}, false
	}
	line := fixtureTextLine(f.value)
	line.X, line.Y, line.Height, line.Width = 1, 1, 10, float32(len(line.Clusters))*5
	for i := range line.Clusters {
		line.ClusterX = append(line.ClusterX, line.X+float32(i)*5)
		line.ClusterWidth = append(line.ClusterWidth, 5)
	}
	return platform.AccessibleText{ID: id, Text: f.value, Anchor: f.anchor, Caret: f.caret, Lines: []platform.TextLine{line}}, true
}

func (f *textFieldFixture) UnfocusedTextLines(id string, previous platform.UnfocusedText) (platform.UnfocusedText, bool) {
	value := f.value
	switch id {
	case "secret":
		return platform.UnfocusedText{MaskedLength: f.secretLength}, true
	case "read":
		value = "read only"
	case "combo":
		value = "Choice"
	case "edit":
	default:
		return platform.UnfocusedText{}, false
	}
	if previous.Source != nil && previous.Text == value {
		return previous, true
	}
	line := fixtureTextLine(value)
	if id == "edit" {
		line.ID = 0 // the unfocused source need not have hard-line IDs yet
	}
	return platform.UnfocusedText{Text: value, Source: &platform.TextLineSource{Count: 1, At: func(int) platform.TextLine { return line }}}, true
}

func fixtureTextLine(value string) platform.TextLine {
	line := platform.TextLine{ID: 1, End: len(value)}
	var start int
	for end := range value {
		if end > 0 {
			line.Clusters = append(line.Clusters, end-start)
			start = end
		}
	}
	if value != "" {
		line.Clusters = append(line.Clusters, len(value)-start)
		line.WordStarts = []int{0}
	}
	return line
}

func (f *textFieldFixture) root() *platform.AXNode {
	return windowTree(
		&platform.AXNode{ID: "edit", Role: "textfield", Label: "Editor", Value: f.value, Focused: f.focus == "edit", X: 1, Y: 1, W: 100, H: 20, Checked: -1, Actions: []string{"focus", "set_value"}},
		&platform.AXNode{ID: "read", Role: "textfield", Label: "Read Only", Value: "read only", Checked: -1, Actions: []string{"focus"}},
		&platform.AXNode{ID: "secret", Role: "textfield", Label: "Password", Secure: true, Checked: -1, Actions: []string{"focus", "set_value"}},
		&platform.AXNode{ID: "combo", Role: "combobox", Editable: true, Label: "Choice", Checked: -1, Actions: []string{"focus", "set_value"}},
	)
}

func TestUnixMappedTextFields(t *testing.T) {
	f := &textFieldFixture{value: "你🌱z", secretLength: 2}
	var m mapper
	tree := make(map[uint64]node)
	merge := func(update treeUpdate) {
		t.Helper()
		seen := make(map[uint64]bool)
		for _, n := range update.nodes {
			if seen[n.id] {
				t.Fatalf("duplicate update ID %d", n.id)
			}
			seen[n.id], tree[n.id] = true, n
		}
	}
	field := func(name string) node { return tree[m.byKey[nodeKey{id: name}].node.id] }
	root := f.root()
	merge(m.updateUnix(root, f, f))
	ed, read, password := field("edit"), field("read"), field("secret")
	for _, check := range []struct {
		field node
		value string
	}{{ed, f.value}, {read, "read only"}, {password, "••"}, {field("combo"), "Choice"}} {
		n := check.field
		if len(n.children) != 1 || n.selection != nil || slices.Contains(n.actions, actionSetValue) ||
			slices.Contains(n.actions, actionSetTextSelection) {
			t.Fatalf("unfocused text field published incorrect actions or children: %+v", n)
		}
		run := tree[n.children[0]]
		if run.value != check.value || run.bounds != (rect{}) || len(run.text.positions) != 0 {
			t.Fatalf("unfocused run has wrong text or geometry: %+v", run)
		}
		if _, ok := m.action(actionRequest{target: n.id, action: actionSetValue, value: "changed"}); ok {
			t.Fatal("unfocused field accepted a write")
		}
	}
	if password.value != "" || len(tree[password.children[0]].text.words) != 0 {
		t.Fatal("published password metadata beyond masked text")
	}
	if same := m.updateUnix(root, f, f); len(same.nodes) != 0 {
		t.Fatal("unchanged text republished")
	}
	f.secretLength++ // Changing a password does not change the AXNode value.
	merge(m.updateUnix(root, f, f))
	if tree[password.children[0]].value != "•••" {
		t.Fatal("password change was lost with an unchanged semantic tree")
	}
	f.focus, f.anchor, f.caret = "edit", len("你🌱"), len("你")
	merge(m.updateUnix(f.root(), f, f))
	focused := field("edit")
	if !slices.Equal(ed.children, focused.children) || focused.selection == nil ||
		!slices.Contains(focused.actions, actionSetValue) || len(tree[focused.children[0]].text.positions) != 3 {
		t.Fatal("focusing did not reuse the text runs and attach selection and geometry")
	}
	request := actionRequest{action: actionSetTextSelection, target: focused.id, selection: focused.selection}
	if op, ok := m.action(request); !ok || op.anchor != f.anchor || op.caret != f.caret {
		t.Fatalf("wrong focused UTF-8 selection decoded: %+v, %t", op, ok)
	}
	f.focus = ""
	merge(m.updateUnix(f.root(), f, f))
	if n := field("edit"); n.selection != nil || !slices.Equal(n.children, focused.children) ||
		len(tree[n.children[0]].text.positions) != 0 {
		t.Fatal("blur lost text or retained selection or geometry")
	}
	if _, ok := m.action(request); ok {
		t.Fatal("blurred field accepted an old selection")
	}
	merge(m.updateUnix(windowTree(), f, f))
	if len(m.textFields) != 0 || m.editor.field != 0 {
		t.Fatal("retired fields retained their text state")
	}
}
