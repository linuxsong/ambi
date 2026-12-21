package ui

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestListMultipleSelection(t *testing.T) { inModes(t, testListMultipleSelection) }

func testListMultipleSelection(t *testing.T, headless func(*testing.T, View) *Headless) {
	items := []string{"a", "b", "c", "d", "e", "f"}
	var sel Selection
	changes, activated, menu := 0, "", ""
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("files", Slice(items, func(s string) string { return s }), func(cx *Cx, s string, i int) Element {
				return Div().ID("c").Child(Text(s)).OnContextMenu(func(cx *Cx, x, y float32) { menu = s })
			}).
				Selection(&sel).OnSelectionChange(func(cx *Cx) { changes++ }).
				OnActivate(func(cx *Cx, i int) { activated = items[i] }).Height(250),
		)
	})
	h := headless(t, v)
	want := func(what string, keys ...string) {
		t.Helper()
		if got := sel.Keys(); !slices.Equal(got, keys) {
			t.Fatalf("%s: selection %v, want %v", what, got, keys)
		}
		for _, k := range items {
			if r := h.Find("root/files/" + k); r == nil || r.Selected != slices.Contains(keys, k) {
				t.Fatalf("%s: row %s %+v", what, k, r)
			}
		}
	}
	l := h.Find("root/files")
	if !l.Multiselectable || l.Count == nil || *l.Count != 6 {
		t.Fatalf("list %+v", l)
	}
	if r := h.Find("root/files/b"); r.Role != "row" || r.Index == nil || *r.Index != 1 ||
		!slices.Contains(r.Actions, agent.OpSelect) || !slices.Contains(r.Actions, agent.OpDeselect) {
		t.Fatalf("row %+v", r)
	}

	// Pointer: a click selects only the row, Cmd/Ctrl-click toggles one,
	// Shift-click selects a range from the last row clicked.
	must(t, h.Click("root/files/b"))
	want("click", "b")
	must(t, h.ClickWith("root/files/d", modKey()))
	want("toggle click", "b", "d")
	must(t, h.ClickWith("root/files/f", ModShift))
	want("shift click", "d", "e", "f")
	must(t, h.ClickWith("root/files/b", ModShift))
	want("shift click back", "b", "c", "d")
	must(t, h.ClickWith("root/files/c", modKey()))
	want("toggle off", "b", "d")
	if changes != 5 {
		t.Fatalf("%d changes, want 5", changes)
	}

	// Keyboard: the arrows select one row, Shift extends, Space toggles.
	must(t, h.Press("down")) // the cursor is on c
	want("down", "d")
	must(t, h.Press("shift-down"))
	must(t, h.Press("shift-down"))
	want("shift-down", "d", "e", "f")
	must(t, h.Press("shift-up"))
	want("shift-up", "d", "e")
	must(t, h.Press("space"))
	want("space", "d")
	if runtime.GOOS != "darwin" {
		// Ctrl+arrows move without selecting.
		must(t, h.Press("ctrl-up"))
		must(t, h.Press("ctrl-up"))
		want("ctrl-up", "d")
		must(t, h.Press("ctrl-space"))
		want("ctrl-space", "c", "d")
	}
	must(t, h.Press("mod-a"))
	want("select all", items...)
	// The keyboard opens the menu of the row it is on.
	must(t, h.Press("shift-f10"))
	if want := map[bool]string{true: "c", false: "e"}[runtime.GOOS != "darwin"]; menu != want {
		t.Fatalf("context menu of %q, want %q", menu, want)
	}
	before := changes
	must(t, h.Press("mod-a"))
	if changes != before {
		t.Fatal("selecting all again changed the selection")
	}
	must(t, h.Press("end"))
	must(t, h.Press("enter"))
	want("end", "f")
	if activated != "f" {
		t.Fatalf("Enter activated %q", activated)
	}
	// The row the keyboard is on has a focus ring, inside the list's.
	var row Rect
	var rings []Rect
	found := false
	h.do(func() {
		f := h.w.app.theme.Focus
		if n := h.w.presented.byID.get("root/files/f"); n != nil {
			row, found = n.bounds, true
		}
		for _, q := range h.w.presented.scene.Quads {
			if c := q.BorderColor; q.BorderWidth > 0 && c.R == f.R && c.G == f.G && c.B == f.B && c.A > 0 {
				s := h.w.scale
				rings = append(rings, Rect{q.Bounds.X / s, q.Bounds.Y / s, q.Bounds.W / s, q.Bounds.H / s})
			}
		}
	})
	inside := func(r Rect) bool {
		return r.X >= row.X && r.Y >= row.Y && r.X+r.Width <= row.X+row.Width && r.Y+r.Height <= row.Y+row.Height
	}
	if !found || len(rings) != 2 || !inside(rings[0]) || inside(rings[1]) {
		t.Fatalf("focus rings %v, cursor row %v (found %v)", rings, row, found)
	}

	// Agents select and deselect rows; both are idempotent.
	c, rev := agentHello(t, h, agent.CapInteract)
	before = changes
	for _, op := range []string{agent.OpSelect, agent.OpSelect} {
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/files/b", Op: op}); err != nil {
			t.Fatal(err)
		}
		rev = h.Rev()
	}
	want("agent select", "b", "f")
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/files/f", Op: agent.OpDeselect}); err != nil {
		t.Fatal(err)
	}
	want("agent deselect", "b")
	if changes != before+2 {
		t.Fatalf("Agent ops made %d changes, want 2", changes-before)
	}
	// The application changes the selection.
	sel.Set("a", "e")
	h.do(func() { h.w.invalidate(h.w.root) })
	want("Set", "a", "e")
	noErrors(t, h)
}

func TestListSingleSelectAgent(t *testing.T) { inModes(t, testListSingleSelectAgent) }

func testListSingleSelectAgent(t *testing.T, headless func(*testing.T, View) *Headless) {
	items := []string{"a", "b", "c"}
	selected := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("files", Slice(items, func(s string) string { return s }), func(cx *Cx, s string, i int) Element { return Text(s) }).
				Selected(selected).OnSelect(func(cx *Cx, i int) { selected = i }).Height(150),
			Div().ID("plain").Child(Text("x")),
		)
	})
	h := headless(t, v)
	if l := h.Find("root/files"); l.Multiselectable || l.Count == nil || *l.Count != 3 {
		t.Fatalf("list %+v", l)
	}
	if r := h.Find("root/files/c"); !slices.Contains(r.Actions, agent.OpSelect) || slices.Contains(r.Actions, agent.OpDeselect) {
		t.Fatalf("row actions %v", r.Actions)
	}
	c, rev := agentHello(t, h, agent.CapInteract)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/files/c", Op: agent.OpSelect}); err != nil || selected != 2 {
		t.Fatalf("select: %v, selected %d", err, selected)
	}
	rev = h.Rev()
	for _, target := range []string{"root/files/c", "root/plain"} {
		op := agent.OpDeselect
		if target == "root/plain" {
			op = agent.OpSelect
		}
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: target, Op: op}); err == nil || !strings.Contains(err.Error(), "cannot") {
			t.Fatalf("%s %s: %v", op, target, err)
		}
	}
	noErrors(t, h)
}

func TestTableSelection(t *testing.T) { inModes(t, testTableSelection) }

func testTableSelection(t *testing.T, headless func(*testing.T, View) *Headless) {
	type file struct{ name, kind string }
	files := []file{{"a.go", "Go"}, {"b.md", "Markdown"}, {"c.go", "Go"}, {"d.txt", "Text"}}
	var sel Selection
	cells := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Table("table", Slice(files, func(f file) string { return f.name }),
				TextCol("name", "Name", func(f file) string { return f.name }),
				TextCol("kind", "Kind", func(f file) string { return f.kind })).
				Selection(&sel).OnCellClick(func(cx *Cx, row int, columnID string) { cells++ }).Height(200),
		)
	})
	h := headless(t, v)
	if l := h.Find("root/table/rows"); !l.Multiselectable {
		t.Fatalf("rows %+v", l)
	}
	must(t, h.Click("root/table/rows/a.go/kind"))
	must(t, h.ClickWith("root/table/rows/c.go/name", ModShift))
	if got := sel.Keys(); !slices.Equal(got, []string{"a.go", "b.md", "c.go"}) || cells != 2 {
		t.Fatalf("selection %v, %d cell clicks", got, cells)
	}
	must(t, h.ClickWith("root/table/rows/b.md/name", modKey()))
	if got := sel.Keys(); !slices.Equal(got, []string{"a.go", "c.go"}) {
		t.Fatalf("after a toggle click: %v", got)
	}
	noErrors(t, h)
}

type treeItem struct {
	name     string
	children []*treeItem
}

type treeView struct {
	roots    []*treeItem
	expanded map[string]bool
	selected string
	sel      *Selection
	expands  []string
}

func (v *treeView) Render(cx *Cx) Element {
	model := TreeOf(v.roots, func(it *treeItem) string { return it.name }, func(it *treeItem) []*treeItem { return it.children })
	tr := Tree("tree", model, func(cx *Cx, it *treeItem) Element { return Text(it.name) }).
		Expanded(func(key string) bool { return v.expanded[key] }).
		OnExpand(func(cx *Cx, key string, open bool) {
			v.expanded[key] = open
			v.expands = append(v.expands, key)
		}).
		Typeahead(func(it *treeItem) string { return it.name }).Height(280)
	if v.sel != nil {
		tr.Selection(v.sel)
	} else {
		tr.Selected(v.selected).OnSelect(func(cx *Cx, key string) { v.selected = key })
	}
	return Div().ID("root").Column().Child(tr)
}

func newTreeView() *treeView {
	leaf := func(name string) *treeItem { return &treeItem{name: name} }
	return &treeView{
		roots: []*treeItem{
			{name: "docs", children: []*treeItem{leaf("a.md"), leaf("b.md")}},
			{name: "src", children: []*treeItem{{name: "ui", children: []*treeItem{leaf("x.go")}}, leaf("main.go")}},
			leaf("readme"),
		},
		expanded: map[string]bool{},
	}
}

// visibleRows returns the keys of the tree's rows.
func visibleRows(h *Headless) []string {
	var keys []string
	for _, r := range h.Find("root/tree").Children {
		if r.Role == "treeitem" {
			keys = append(keys, strings.TrimPrefix(r.ID, "root/tree/"))
		}
	}
	return keys
}

func TestTree(t *testing.T) { inModes(t, testTree) }

func testTree(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := newTreeView()
	h := headless(t, v)
	rows := func(what string, keys ...string) {
		t.Helper()
		if got := visibleRows(h); !slices.Equal(got, keys) {
			t.Fatalf("%s: rows %v, want %v", what, got, keys)
		}
		if n := h.Find("root/tree"); n.Role != "tree" || n.Count == nil || *n.Count != len(keys) {
			t.Fatalf("%s: tree %+v", what, n)
		}
	}
	rows("initially", "docs", "src", "readme")
	docs := h.Find("root/tree/docs")
	if docs.Label != "docs" || docs.Level != 1 || docs.Expanded == nil || *docs.Expanded || !slices.Contains(docs.Actions, agent.OpExpand) {
		t.Fatalf("docs %+v", docs)
	}
	if r := h.Find("root/tree/readme"); r.Label != "readme" || r.Expanded != nil || slices.Contains(r.Actions, agent.OpExpand) || *r.Index != 2 {
		t.Fatalf("readme %+v", r)
	}
	if h.Find("root/tree/docs/disclosure") != nil {
		t.Fatal("the arrow is in the semantic tree")
	}

	// A click on the arrow expands the item.
	must(t, h.Click("root/tree/docs/disclosure"))
	rows("arrow click", "docs", "a.md", "b.md", "src", "readme")
	if r := h.Find("root/tree/b.md"); r.Level != 2 || *r.Index != 2 || r.Expanded != nil {
		t.Fatalf("b.md %+v", r)
	}
	ax := presentAX(t, h)
	if r := findAX(ax, "root/tree/b.md"); r == nil || r.Level != 2 || r.Index == nil || *r.Index != 2 {
		t.Fatalf("accessibility row %+v", r)
	}
	if tr := findAX(ax, "root/tree"); tr == nil || tr.Count == nil || *tr.Count != 5 {
		t.Fatalf("accessibility tree %+v", tr)
	}

	// Keys: Right expands or goes to the first child, Left collapses or
	// goes to the parent, * expands the siblings.
	must(t, h.Click("root/tree/docs"))
	must(t, h.Press("right"))
	if v.selected != "a.md" {
		t.Fatalf("Right on an expanded item selected %q", v.selected)
	}
	must(t, h.Press("left"))
	if v.selected != "docs" {
		t.Fatalf("Left on a child selected %q", v.selected)
	}
	must(t, h.Press("left"))
	rows("Left", "docs", "src", "readme")
	must(t, h.Press("left")) // a top-level item: nothing to do
	must(t, h.Press("down"))
	must(t, h.Press("right"))
	rows("Right", "docs", "src", "ui", "main.go", "readme")
	must(t, h.Press("right"))
	must(t, h.Press("right"))
	rows("Right on ui", "docs", "src", "ui", "x.go", "main.go", "readme")
	if v.selected != "ui" {
		t.Fatalf("selected %q", v.selected)
	}
	must(t, h.Press("left")) // collapses ui
	must(t, h.Press("left")) // goes to src
	if v.selected != "src" {
		t.Fatalf("selected %q", v.selected)
	}
	rows("Left on ui", "docs", "src", "ui", "main.go", "readme")
	must(t, h.Press("left"))
	must(t, h.Press("*"))
	rows("*", "docs", "a.md", "b.md", "src", "ui", "main.go", "readme")
	must(t, h.Press("end"))
	if v.selected != "readme" {
		t.Fatalf("End selected %q", v.selected)
	}

	// Agents expand and collapse items; both are idempotent.
	c, rev := agentHello(t, h, agent.CapInteract)
	v.expands = nil
	for _, op := range []string{agent.OpExpand, agent.OpExpand, agent.OpCollapse, agent.OpCollapse} {
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/tree/ui", Op: op}); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		rev = h.Rev()
	}
	if !slices.Equal(v.expands, []string{"ui", "ui"}) || v.expanded["ui"] {
		t.Fatalf("expands %v, expanded %v", v.expands, v.expanded)
	}
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/tree/readme", Op: agent.OpExpand}); err == nil {
		t.Fatal("expanded a leaf")
	}
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/tree/a.md", Op: agent.OpSelect}); err != nil || v.selected != "a.md" {
		t.Fatalf("select: %v, selected %q", err, v.selected)
	}
	noErrors(t, h)
}

func TestTreeFocusableExpansionOnly(t *testing.T) {
	v := newTreeView()
	model := TreeOf(v.roots, func(it *treeItem) string { return it.name }, func(it *treeItem) []*treeItem { return it.children })
	var field string
	h := headless(t, newView(func(*Cx) Element {
		return Tree("tree", model, func(_ *Cx, it *treeItem) Element {
			if it.name == "readme" {
				return TextField("field", field).OnChange(func(_ *Cx, s string) { field = s })
			}
			return Text(it.name)
		}).Focusable().Expanded(func(key string) bool { return v.expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { v.expanded[key] = open })
	}))
	must(t, h.Press("tab"))
	must(t, h.Press("*"))
	if h.Focused() != "tree" || !v.expanded["docs"] || !v.expanded["src"] || v.expanded["ui"] {
		t.Fatalf("top-level expansion: focus %q, expanded %v", h.Focused(), v.expanded)
	}
	must(t, h.Press("home"))
	must(t, h.Press("left"))
	if v.expanded["docs"] {
		t.Fatal("Left did not collapse the current branch")
	}
	must(t, h.Press("right"))
	if !v.expanded["docs"] {
		t.Fatal("Right did not expand the current branch")
	}
	h.Focus("tree/readme/field")
	must(t, h.Press("*"))
	if field != "*" {
		t.Fatal("tree intercepted the field's key")
	}
	noErrors(t, h)
}

func TestTreeSelection(t *testing.T) { inModes(t, testTreeSelection) }

func testTreeSelection(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := newTreeView()
	v.sel = &Selection{}
	v.expanded["docs"] = true
	h := headless(t, v)
	if n := h.Find("root/tree"); !n.Multiselectable {
		t.Fatalf("tree %+v", n)
	}
	must(t, h.Click("root/tree/a.md"))
	must(t, h.ClickWith("root/tree/src", ModShift))
	if got := v.sel.Keys(); !slices.Equal(got, []string{"a.md", "b.md", "src"}) {
		t.Fatalf("selection %v", got)
	}
	// Left goes to the parent, selecting only it.
	must(t, h.Click("root/tree/b.md"))
	must(t, h.Press("left"))
	if got := v.sel.Keys(); !slices.Equal(got, []string{"docs"}) {
		t.Fatalf("after Left: %v", got)
	}
	noErrors(t, h)
}

func TestExpandDisclosure(t *testing.T) { inModes(t, testExpandDisclosure) }

func testExpandDisclosure(t *testing.T, headless func(*testing.T, View) *Headless) {
	open, clicks := false, 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("more").Role(RoleButton).Label("More").Expanded(open).
				OnClick(func(cx *Cx) { open = !open; clicks++ }),
		)
	})
	h := headless(t, v)
	if n := h.Find("root/more"); !slices.Contains(n.Actions, agent.OpExpand) || !slices.Contains(n.Actions, agent.OpCollapse) {
		t.Fatalf("actions %v", n.Actions)
	}
	c, rev := agentHello(t, h, agent.CapInteract)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/more", Op: agent.OpExpand}); err == nil {
		t.Fatal("expand activated the node with CapInteract")
	}
	c, rev = agentHello(t, h, agent.CapMutate)
	for _, op := range []string{agent.OpExpand, agent.OpExpand, agent.OpCollapse} {
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/more", Op: op}); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		rev = h.Rev()
	}
	if open || clicks != 2 {
		t.Fatalf("open %v after %d clicks", open, clicks)
	}
	noErrors(t, h)
}

func TestCollectionKeysInRowField(t *testing.T) { inModes(t, testCollectionKeysInRowField) }

// Space and * typed in a row's field are the field's.
func testCollectionKeysInRowField(t *testing.T, headless func(*testing.T, View) *Headless) {
	names := map[string]*string{"a": new(string), "b": new(string), "a1": new(string)}
	var sel Selection
	sel.Set("a")
	expanded := map[string]bool{}
	field := func(k string) Element {
		return TextField("name", *names[k]).OnChange(func(_ *Cx, s string) { *names[k] = s })
	}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice([]string{"a", "b"}, func(s string) string { return s }), func(cx *Cx, s string, i int) Element { return field(s) }).
				Selection(&sel).Height(100),
			Tree("tree", TreeOf([]string{"a", "b"}, func(s string) string { return s }, func(s string) []string {
				if s == "a" {
					return []string{"a1"}
				}
				return nil
			}), func(cx *Cx, s string) Element { return field(s) }).
				Expanded(func(k string) bool { return expanded[k] }).
				OnExpand(func(cx *Cx, k string, open bool) { expanded[k] = open }).
				OnSelect(func(cx *Cx, k string) {}).Height(100),
		)
	})
	h := headless(t, v)
	h.Focus("root/list/b/name")
	must(t, h.Press("space"))
	if *names["b"] != " " || !slices.Equal(sel.Keys(), []string{"a"}) {
		t.Fatalf("list field %q, selection %v", *names["b"], sel.Keys())
	}
	h.Focus("root/tree/a/name")
	must(t, h.Press("*"))
	if *names["a"] != "*" || expanded["a"] {
		t.Fatalf("tree field %q, expanded %v", *names["a"], expanded)
	}
	// The tree takes * when it has focus.
	h.Focus("root/tree")
	must(t, h.Press("*"))
	if !expanded["a"] {
		t.Fatalf("* on the tree: expanded %v", expanded)
	}
	noErrors(t, h)
}

func TestCollectionRowLabels(t *testing.T) { inModes(t, testCollectionRowLabels) }

func testCollectionRowLabels(t *testing.T, headless func(*testing.T, View) *Headless) {
	items := []string{"alpha", "secret", "multi"}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
				switch s {
				case "secret":
					return Text("private item").Private()
				case "multi":
					return Div().Row().Child(Text("Title"), Text("hidden").Hidden(true), Text("ghost").Opacity(0), Text("Detail"))
				default:
					return Text("Alpha")
				}
			}).Height(120),
			GridView("grid", Slice([]string{"g0", "g1"}, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
				return Text(s)
			}).CellSize(60, 30).Width(140).Height(60),
		)
	})
	h := headless(t, v)
	if n := h.Find("root/list/alpha"); n == nil || n.Label != "Alpha" || n.Private {
		t.Fatalf("alpha row = %+v", n)
	}
	if n := h.Find("root/list/multi"); n == nil || n.Label != "Title Detail" || n.Private {
		t.Fatalf("multi row = %+v", n)
	}
	if n := h.Find("root/list/secret"); n == nil || n.Label != "private item" || !n.Private {
		t.Fatalf("secret row = %+v", n)
	}
	if pub := h.w.presented.publicSem().Find("root/list/secret"); pub == nil || pub.Label != "" || !pub.Private {
		t.Fatalf("public secret row leaked label: %+v", pub)
	}
	if g := h.Find("root/grid"); g == nil || len(g.Children) != 1 || g.Children[0].Role != string(RoleRow) || g.Children[0].Label != "" {
		t.Fatalf("anonymous grid row unexpectedly labelled: %+v", g)
	}
	noErrors(t, h)
}

func TestListAndTableKeyDownLiveModelAndTypeahead(t *testing.T) {
	inModes(t, testListAndTableKeyDownLiveModelAndTypeahead)
}

func testListAndTableKeyDownLiveModelAndTypeahead(t *testing.T, headless func(*testing.T, View) *Headless) {
	keyFn := func(s string) string { return s }

	for _, kind := range []string{"list-multi", "list-single", "table-multi", "table-single"} {
		t.Run(kind, func(t *testing.T) {
			isTable := strings.HasPrefix(kind, "table-")
			isMulti := strings.HasSuffix(kind, "-multi")
			focusID := "root/col"
			rowPrefix := "root/col/"
			if isTable {
				focusID = "root/col/rows"
				rowPrefix = "root/col/rows/"
			}
			// Initial model [alpha, beta, charlie].
			model := NewModel(keyFn, "alpha", "beta", "charlie")
			var sel Selection
			selected := 1 // "beta" for single-select
			var selIndices []int
			selChanges := 0
			var activated []string
			var onKey func(*Cx, KeyEvent) bool

			v := newView(func(cx *Cx) Element {
				keyDown := func(cx *Cx, e KeyEvent) bool {
					if onKey != nil {
						return onKey(cx, e)
					}
					return false
				}
				if isTable {
					tb := Table("col", model, TextCol("name", "Name", keyFn)).
						OnKeyDown(keyDown).
						OnActivate(func(_ *Cx, i int) { activated = append(activated, model.Item(i)) }).
						Height(160)
					if isMulti {
						tb.Selection(&sel).OnSelectionChange(func(*Cx) { selChanges++ })
					} else {
						tb.Selected(selected).OnSelect(func(_ *Cx, i int) {
							selected = i
							selIndices = append(selIndices, i)
						})
					}
					return Div().ID("root").Column().Child(tb)
				}
				lst := List("col", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
					Typeahead(keyFn).
					OnKeyDown(keyDown).
					OnActivate(func(_ *Cx, i int) { activated = append(activated, model.Item(i)) }).
					Height(160)
				if isMulti {
					lst.Selection(&sel).OnSelectionChange(func(*Cx) { selChanges++ })
				} else {
					lst.Selected(selected).OnSelect(func(_ *Cx, i int) {
						selected = i
						selIndices = append(selIndices, i)
					})
				}
				return Div().ID("root").Column().Child(lst)
			})
			h := headless(t, v)
			if isMulti {
				must(t, h.Click(rowPrefix+"beta"))
			} else {
				h.Focus(focusID)
			}

			// 1. Remove preceding row ("alpha") in OnKeyDown before built-in Enter/navigation:
			// "beta" moves from index 1 to 0.
			onKey = func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyEnter && model.Len() == 3 {
					model.Remove(0, 1) // [beta, charlie]
				}
				return false
			}
			must(t, h.Press("enter"))
			if !slices.Equal(activated, []string{"beta"}) {
				t.Fatalf("after removing preceding row, Enter activated %v, want [beta]", activated)
			}

			// Restore [alpha, beta, charlie] and select "beta" (index 1).
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				if isMulti {
					sel.Set("beta")
					sel.anchor, sel.cursor = "beta", "beta"
				} else {
					selected = 1
				}
				activated = nil
				selIndices = nil
			})
			h.Focus(focusID)

			// 2. Remove preceding row ("alpha") in OnKeyDown before built-in Down:
			// "beta" moves from 1 -> 0, so Down must move to "charlie" (index 1), not stay stuck at 1!
			onKey = func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyDown && model.Len() == 3 {
					model.Remove(0, 1) // [beta, charlie]
					if !isMulti {
						selected = 0 // keep app single selection aligned with "beta"
					}
				}
				return false
			}
			must(t, h.Press("down"))
			if isMulti {
				if !slices.Equal(sel.Keys(), []string{"charlie"}) {
					t.Fatalf("after removing preceding row + Down, multi selection = %v, want [charlie]", sel.Keys())
				}
			} else if selected != 1 || !slices.Equal(selIndices, []int{1}) {
				t.Fatalf("after removing preceding row + Down, selected=%d calls=%v, want 1 [1]", selected, selIndices)
			}

			// 3. Equal-length Swap in OnKeyDown before built-in Enter/Down:
			// [alpha, beta, charlie], cursor on "beta" (1) -> Swap(0, 1) -> [beta, alpha, charlie] (len unchanged = 3).
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				if isMulti {
					sel.Set("beta")
					sel.anchor, sel.cursor = "beta", "beta"
				} else {
					selected = 1
				}
				activated = nil
				selIndices = nil
			})
			h.Focus(focusID)
			onKey = func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyDown || e.Key == KeyEnter {
					model.Swap(0, 1) // "beta" moves from index 1 -> 0
				}
				return false
			}
			must(t, h.Press("enter"))
			if !slices.Equal(activated, []string{"beta"}) {
				t.Fatalf("after Swap + Enter, activated %v, want [beta]", activated)
			}
			// Now reset and test Down after Swap(0,1): must move from "beta"(0) to "alpha"(1), NOT "charlie"(2).
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				if isMulti {
					sel.Set("beta")
					sel.anchor, sel.cursor = "beta", "beta"
				} else {
					selected = 1
				}
				selIndices = nil
			})
			h.Focus(focusID)
			must(t, h.Press("down"))
			if isMulti {
				if !slices.Equal(sel.Keys(), []string{"alpha"}) {
					t.Fatalf("after Swap + Down, multi selection = %v, want [alpha]", sel.Keys())
				}
			} else if selected != 1 || !slices.Equal(selIndices, []int{1}) {
				// Note: selected was 1 ("beta" moved to 0), Down moves to index 1 ("alpha").
				t.Fatalf("after Swap + Down, selected=%d calls=%v, want 1 [1]", selected, selIndices)
			}

			// 3b. P1-3: Single-select Home after Swap(0,1) or Remove(0,1) when app still holds old Selected(1):
			// relocated s.selected==0 must NOT suppress OnSelect(0), because spec.selected==1 differs.
			if !isMulti {
				for _, mutateOp := range []string{"swap", "remove-before"} {
					update(h, v, func() {
						model.Reset([]string{"alpha", "beta", "charlie"})
						selected = 1
						selIndices = nil
					})
					h.Focus(focusID)
					onKey = func(_ *Cx, e KeyEvent) bool {
						if e.Key == KeyHome && model.Len() == 3 {
							if mutateOp == "swap" {
								model.Swap(0, 1) // [beta, alpha, charlie]
							} else {
								model.Remove(0, 1) // [beta, charlie]
							}
						}
						return false
					}
					must(t, h.Press("home"))
					if selected != 0 || !slices.Equal(selIndices, []int{0}) {
						t.Fatalf("after %s + Home: selected=%d calls=%v, want 0 [0]", mutateOp, selected, selIndices)
					}
					if b := h.Find(rowPrefix + "beta"); b == nil || !b.Selected {
						t.Fatalf("after %s + Home: beta row not highlighted: %+v", mutateOp, b)
					}
					otherKey := "alpha"
					if mutateOp == "remove-before" {
						otherKey = "charlie"
					}
					if o := h.Find(rowPrefix + otherKey); o == nil || o.Selected {
						t.Fatalf("after %s + Home: stale row %s still highlighted: %+v", mutateOp, otherKey, o)
					}
				}
			}

			// 4. Delete target row ("beta") in OnKeyDown before Enter: must not activate the replacement row at index 1.
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				if isMulti {
					sel.Set("beta")
					sel.anchor, sel.cursor = "beta", "beta"
				} else {
					selected = 1
				}
				activated = nil
			})
			h.Focus(focusID)
			onKey = func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyEnter {
					model.Remove(1, 1) // remove "beta" -> [alpha, charlie]
				}
				return false
			}
			must(t, h.Press("enter"))
			if len(activated) != 0 {
				t.Fatalf("deleted target still activated %v", activated)
			}

			// 5. Typeahead after OnKeyDown removes preceding rows (must not out-of-bounds panic, jumps to relocated match).
			update(h, v, func() {
				model.Reset([]string{"alpha", "beta", "charlie"})
				if isMulti {
					sel.Set("alpha")
					sel.anchor, sel.cursor = "alpha", "alpha"
				} else {
					selected = 0
				}
				selIndices = nil
			})
			h.Focus(focusID)
			onKey = func(_ *Cx, e KeyEvent) bool {
				if e.Text == "c" && model.Len() == 3 {
					model.Remove(0, 2) // [charlie]
				}
				return false
			}
			must(t, h.Press("c"))
			if isMulti {
				if !slices.Equal(sel.Keys(), []string{"charlie"}) {
					t.Fatalf("typeahead after shrink: selection %v, want [charlie]", sel.Keys())
				}
			} else if selected != 0 || !slices.Equal(selIndices, []int{0}) {
				t.Fatalf("typeahead after shrink: selected=%d calls=%v, want 0 [0]", selected, selIndices)
			}

			// 6. P2-1: Clear entire model in OnKeyDown before each key independently (restoring non-empty state per key):
			// zero panic, zero selection/activation callbacks.
			clears := 0
			for idx, k := range []string{"shift-up", "down", "end", "enter", "z"} {
				update(h, v, func() {
					model.Reset([]string{"alpha", "beta", "charlie"})
					if isMulti {
						sel.Set("beta")
						sel.anchor, sel.cursor = "beta", "beta"
					} else {
						selected = 1
					}
					selIndices = nil
					selChanges = 0
					activated = nil
				})
				h.Focus(focusID)
				onKey = func(_ *Cx, _ KeyEvent) bool {
					if model.Len() > 0 {
						clears++
						model.Clear()
					}
					return false
				}
				must(t, h.Press(k))
				if clears != idx+1 {
					t.Fatalf("key %q clear count=%d, want %d", k, clears, idx+1)
				}
				if len(selIndices) != 0 || selChanges != 0 || len(activated) != 0 {
					t.Fatalf("key %q on cleared model fired callbacks: sel=%v changes=%d act=%v", k, selIndices, selChanges, activated)
				}
			}
			noErrors(t, h)
		})
	}

	// P1-1: Typeahead callback mutating model mid-scan (appended row removed before next iteration, or matched row swapped).
	t.Run("list-typeahead-mid-scan-mutation", func(t *testing.T) {
		for _, multi := range []bool{false, true} {
			mode := "single"
			if multi {
				mode = "multi"
			}
			t.Run(mode, func(t *testing.T) {
				model := NewModel(keyFn, "alpha")
				var sel Selection
				selected := -1
				var selIndices []int
				appends, removes := 0, 0
				var visited []string
				taAction := ""
				v := newView(func(*Cx) Element {
					lst := List("col", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
						OnKeyDown(func(_ *Cx, e KeyEvent) bool {
							if taAction == "shrink" && e.Text == "b" && model.Len() == 1 {
								appends++
								model.Append("bravo") // model grows to [alpha, bravo] before typeahead loop starts with len 2
							}
							return false
						}).
						Typeahead(func(s string) string {
							visited = append(visited, s)
							if taAction == "shrink" && s == "alpha" && model.Len() == 2 {
								removes++
								model.Remove(1, 1) // removes "bravo" mid-scan before iteration 1 reads m.Item(1)
							}
							if taAction == "swap" && s == "bravo" && model.Len() == 3 {
								model.Swap(1, 2) // [alpha, charlie, bravo] during matching item's label() call
							}
							return s
						}).Height(120)
					if multi {
						lst.Selection(&sel)
					} else {
						lst.Selected(selected).OnSelect(func(_ *Cx, i int) {
							selected = i
							selIndices = append(selIndices, i)
						})
					}
					return Div().ID("root").Column().Child(lst)
				})
				h := headless(t, v)

				// Case A: Mid-scan shrink does not panic on m.Item(1).
				taAction = "shrink"
				h.Focus("root/col")
				must(t, h.Press("b"))
				if appends != 1 || removes != 1 || !slices.Equal(visited, []string{"alpha"}) {
					t.Fatalf("mid-scan shrink execution: appends=%d removes=%d visited=%v, want 1 1 [alpha]", appends, removes, visited)
				}
				if model.Len() != 1 || len(selIndices) != 0 || len(sel.Keys()) != 0 {
					t.Fatalf("mid-scan shrink: len=%d selIndices=%v sel=%v", model.Len(), selIndices, sel.Keys())
				}

				// Case B: Mid-scan Swap on matching item selects relocated "bravo" at index 2, not replacement "charlie" at index 1.
				update(h, v, func() {
					model.Reset([]string{"alpha", "bravo", "charlie"})
					sel.Clear()
					sel.anchor, sel.cursor = "", ""
					selected = -1
					selIndices = nil
					visited = nil
					taAction = "swap"
				})
				h.Focus("root/col")
				// Advance past typeaheadDelay so 'b' starts a fresh prefix after previous 'b'.
				h.do(func() { h.w.typed = typeahead{} })
				must(t, h.Press("b"))
				if model.Len() != 3 || model.Key(2) != "bravo" {
					t.Fatalf("mid-scan swap model state: len=%d key(2)=%q, want 3 bravo", model.Len(), model.Key(2))
				}
				if multi {
					if !slices.Equal(sel.Keys(), []string{"bravo"}) {
						t.Fatalf("mid-scan swap typeahead: selection=%v, want [bravo]", sel.Keys())
					}
				} else if selected != 2 || !slices.Equal(selIndices, []int{2}) {
					t.Fatalf("mid-scan swap typeahead: selected=%d calls=%v, want 2 [2]", selected, selIndices)
				}
				noErrors(t, h)
			})
		}
	})
}

type reversedWrappedModel struct{ *Model[string] }

func (w reversedWrappedModel) Len() int         { return w.Model.Len() }
func (w reversedWrappedModel) Key(i int) string { return w.Model.Key(w.Model.Len() - 1 - i) }
func (w reversedWrappedModel) Item(i int) string {
	return w.Model.Item(w.Model.Len() - 1 - i)
}

type prefixedWrappedModel struct{ *Model[string] }

func (w prefixedWrappedModel) Len() int          { return w.Model.Len() }
func (w prefixedWrappedModel) Key(i int) string  { return "p:" + w.Model.Key(i) }
func (w prefixedWrappedModel) Item(i int) string { return w.Model.Item(i) }

type sideEffectIndexOfModel struct {
	ModelNotifier
	items        []string
	indexOfCalls int
}

func (m *sideEffectIndexOfModel) Len() int          { return len(m.items) }
func (m *sideEffectIndexOfModel) Key(i int) string  { return m.items[i] }
func (m *sideEffectIndexOfModel) Item(i int) string { return m.items[i] }
func (m *sideEffectIndexOfModel) IndexOf(string) int {
	m.indexOfCalls++
	m.items = nil // would corrupt backing storage if invoked via duck typing
	return -1
}

// TestWrappedModelIndexOfVerification ensures modelIndexOf verifies IndexOf
// results against keyAt and falls back to linear key scanning for wrapper models.
func TestWrappedModelIndexOfVerification(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		keyFn := func(s string) string { return s }

		t.Run("reversed-wrapper", func(t *testing.T) {
			inner := NewModel(keyFn, "alpha", "beta", "charlie", "delta") // wrapper order: [delta, charlie, beta, alpha]
			model := reversedWrappedModel{inner}
			var sel Selection
			var activated []int
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					List("files", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
						Selection(&sel).
						OnActivate(func(_ *Cx, i int) { activated = append(activated, i) }).
						Height(160),
				)
			})
			h := headless(t, v)
			// In reversed order, "alpha" is at index 3 while embedded inner.IndexOf("alpha") returns 0.
			must(t, h.Click("root/files/alpha"))
			if !slices.Equal(sel.Keys(), []string{"alpha"}) {
				t.Fatalf("reversed click selected %v, want [alpha]", sel.Keys())
			}
			// Mutate inner so "alpha" moves from wrapped index 3 -> 2 (inner: [beta, alpha, charlie, delta] -> wrapped: [delta, charlie, alpha, beta]).
			// DoubleClick via PointerEvent re-resolves key "alpha" -> wrapped 2 (distinct from old hint 3 and inner 1).
			p, err := h.center("root/files/alpha")
			if err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				inner.Swap(0, 1) // inner: [beta, alpha, charlie, delta] -> wrapper: [delta, charlie, alpha, beta] ("alpha" at 2)
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
			})
			if !slices.Equal(activated, []int{2}) {
				t.Fatalf("reversed double-click activated %v, want [2]", activated)
			}
			// AX action on "alpha" resolves wrapped index 0, distinct from inner index 3 and stale hints 2/3.
			h.do(func() {
				inner.Swap(1, 3) // inner: [beta, delta, charlie, alpha] -> wrapper: [alpha, charlie, delta, beta] ("alpha" at 0)
				(*platformHandler)(h.w).AXAction("root/files/alpha", "press")
			})
			if !slices.Equal(activated, []int{2, 0}) {
				t.Fatalf("reversed AX press activated %v, want [2 0]", activated)
			}
			noErrors(t, h)
		})

		t.Run("prefixed-wrapper", func(t *testing.T) {
			inner := NewModel(keyFn, "alpha", "beta", "charlie")
			model := prefixedWrappedModel{inner}
			var sel Selection
			var activated []int
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					List("files", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
						Selection(&sel).
						OnActivate(func(_ *Cx, i int) { activated = append(activated, i) }).
						Height(120),
				)
			})
			h := headless(t, v)
			// Key is "p:beta"; embedded inner.IndexOf("p:beta") returns -1 and must fall back to scan.
			must(t, h.Click("root/files/p:beta"))
			if !slices.Equal(sel.Keys(), []string{"p:beta"}) {
				t.Fatalf("prefixed click selected %v, want [p:beta]", sel.Keys())
			}
			p, err := h.center("root/files/p:beta")
			if err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				inner.Remove(0, 1) // "p:beta" moves 1 -> 0
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
			})
			if !slices.Equal(activated, []int{0}) {
				t.Fatalf("prefixed double-click activated %v, want [0]", activated)
			}
			noErrors(t, h)
		})

		t.Run("custom-model-no-duck-typed-IndexOf", func(t *testing.T) {
			model := &sideEffectIndexOfModel{items: []string{"alpha", "beta", "charlie"}}
			var sel Selection
			var activated []int
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					List("files", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
						Selection(&sel).
						OnActivate(func(_ *Cx, i int) { activated = append(activated, i) }).
						Height(120),
				)
			})
			h := headless(t, v)
			must(t, h.Click("root/files/alpha"))
			if !slices.Equal(sel.Keys(), []string{"alpha"}) || model.indexOfCalls != 0 {
				t.Fatalf("click selected=%v indexOfCalls=%d, want [alpha] 0", sel.Keys(), model.indexOfCalls)
			}
			p, err := h.center("root/files/alpha")
			if err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				model.items[0], model.items[1] = model.items[1], model.items[0] // [beta, alpha, charlie]
				model.NotifyMoved(0, 1)
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
			})
			if !slices.Equal(activated, []int{1}) || model.indexOfCalls != 0 {
				t.Fatalf("double-click activated=%v indexOfCalls=%d, want [1] 0", activated, model.indexOfCalls)
			}
			h.do(func() {
				model.items[1], model.items[2] = model.items[2], model.items[1] // [beta, charlie, alpha]
				model.NotifyMoved(1, 2)
				(*platformHandler)(h.w).AXAction("root/files/alpha", "press")
				(*platformHandler)(h.w).AXAction("root/files/charlie", "select")
			})
			if !slices.Equal(activated, []int{1, 2}) || !slices.Equal(sel.Keys(), []string{"alpha", "charlie"}) ||
				model.indexOfCalls != 0 || model.Len() != 3 {
				t.Fatalf("AX post-reorder: activated=%v sel=%v indexOfCalls=%d len=%d, want [1 2] [alpha charlie] 0 3",
					activated, sel.Keys(), model.indexOfCalls, model.Len())
			}
			noErrors(t, h)
		})
	})
}

func TestListDoubleClickAndBlurLiveModelRelocation(t *testing.T) {
	inModes(t, testListDoubleClickAndBlurLiveModelRelocation)
}

func testListDoubleClickAndBlurLiveModelRelocation(t *testing.T, headless func(*testing.T, View) *Headless) {
	keyFn := func(s string) string { return s }

	t.Run("double-click-relocate-and-delete", func(t *testing.T) {
		model := NewModel(keyFn, "alpha", "beta", "charlie")
		selected := -1
		var activated []int
		swapOnSelect, deleteOnSelect := false, false
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				List("files", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
					Selected(selected).
					OnSelect(func(_ *Cx, i int) {
						selected = i
						if swapOnSelect {
							model.Swap(1, 2) // beta: 1 -> 2
						} else if deleteOnSelect {
							model.Remove(i, 1)
						}
					}).
					OnActivate(func(_ *Cx, i int) { activated = append(activated, i) }).
					Height(160),
			)
		})
		h := headless(t, v)
		doubleClickAt := func(id string) {
			t.Helper()
			p, err := h.center(id)
			if err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
			})
		}

		// Swap during OnSelect on double click: OnActivate receives relocated index 2 (beta).
		swapOnSelect = true
		doubleClickAt("root/files/beta")
		if !slices.Equal(activated, []int{2}) {
			t.Fatalf("double-click after swap: activated=%v, want [2]", activated)
		}

		// Delete target during OnSelect on double click: OnActivate is canceled.
		update(h, v, func() {
			model.Reset([]string{"alpha", "beta", "charlie"})
			selected = -1
			swapOnSelect = false
			deleteOnSelect = true
			activated = nil
		})
		doubleClickAt("root/files/beta")
		if len(activated) != 0 {
			t.Fatalf("double-click after target delete: activated=%v, want empty", activated)
		}
		noErrors(t, h)
	})

	t.Run("activation-only-cursor-key-relocation", func(t *testing.T) {
		model := NewModel(keyFn, "alpha", "beta", "charlie")
		var activated []string
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				List("files", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
					Selected(1).
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == KeyEnter && model.Len() == 3 {
							model.Remove(0, 1) // beta moves 1 -> 0
						}
						return false
					}).
					OnActivate(func(_ *Cx, i int) { activated = append(activated, model.Item(i)) }).
					Height(160),
			)
		})
		h := headless(t, v)
		h.Focus("root/files")
		must(t, h.Press("enter"))
		if !slices.Equal(activated, []string{"beta"}) {
			t.Fatalf("activation-only after shrink: activated=%v, want [beta]", activated)
		}

		// P1-5: Activation-only list with Selected(0) whose cursor moved to "beta", then "beta" becomes a section header:
		// cursor falls back to "alpha" (index 0), focus ring paints on "alpha", AX focus/Enter open "alpha".
		headerBeta := false
		model2 := NewModel(keyFn, "alpha", "beta")
		var act2 []string
		v2 := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				List("files", model2, func(_ *Cx, s string, _ int) Element { return Text(s) }).
					Selected(0).
					SectionHeaders(func(i int) bool { return headerBeta && i == 1 }).
					OnActivate(func(_ *Cx, i int) { act2 = append(act2, model2.Item(i)) }).
					Height(120),
			)
		})
		h2 := headless(t, v2)
		h2.Focus("root/files")
		must(t, h2.Press("down")) // moves internal listCursor to "beta" (index 1)
		var specCursor int
		var specKey string
		h2.do(func() {
			if ln := h2.w.presented.byID.get("root/files"); ln != nil && ln.list != nil {
				specCursor = ln.list.cursorRow
				specKey = ln.list.selectedKey
			}
		})
		if specCursor != 1 || specKey != "beta" {
			t.Fatalf("down cursorRow=%d selectedKey=%q, want 1 beta", specCursor, specKey)
		}

		update(h2, v2, func() { headerBeta = true })
		axRoot := presentAX(t, h2)
		if n := findAX(axRoot, "root/files/alpha"); n == nil || !n.Focused {
			t.Fatalf("AX focus after cursor row became header: alpha=%+v, want Focused=true", n)
		}
		if n := findAX(axRoot, "root/files/beta"); n == nil || n.Focused {
			t.Fatalf("AX focus after cursor row became header: beta=%+v, want Focused=false", n)
		}

		var alphaBounds Rect
		var rings []Rect
		h2.do(func() {
			f := h2.w.app.theme.Focus
			if n := h2.w.presented.byID.get("root/files/alpha"); n != nil {
				alphaBounds = n.bounds
			}
			if ln := h2.w.presented.byID.get("root/files"); ln != nil && ln.list != nil {
				specCursor = ln.list.cursorRow
				specKey = ln.list.selectedKey
			}
			for _, q := range h2.w.presented.scene.Quads {
				if c := q.BorderColor; q.BorderWidth > 0 && c.R == f.R && c.G == f.G && c.B == f.B && c.A > 0 {
					s := h2.w.scale
					rings = append(rings, Rect{q.Bounds.X / s, q.Bounds.Y / s, q.Bounds.W / s, q.Bounds.H / s})
				}
			}
		})
		if specCursor != 0 || specKey != "alpha" {
			t.Fatalf("fallback cursorRow=%d selectedKey=%q, want 0 alpha", specCursor, specKey)
		}
		inside := func(r Rect) bool {
			return r.X >= alphaBounds.X && r.Y >= alphaBounds.Y && r.X+r.Width <= alphaBounds.X+alphaBounds.Width && r.Y+r.Height <= alphaBounds.Y+alphaBounds.Height
		}
		if len(rings) != 1 || !inside(rings[0]) {
			t.Fatalf("cursor focus ring %v not inside fallback row alpha %v", rings, alphaBounds)
		}
		must(t, h2.Press("enter"))
		if !slices.Equal(act2, []string{"alpha"}) {
			t.Fatalf("Enter after cursor row became header: activated=%v, want [alpha]", act2)
		}
		// AX focus on "alpha" also leaves the cursor on "alpha" and activates "alpha".
		h2.do(func() { (*platformHandler)(h2.w).AXAction("root/files/alpha", "focus") })
		must(t, h2.Press("enter"))
		if !slices.Equal(act2, []string{"alpha", "alpha"}) {
			t.Fatalf("AX focus + Enter after fallback: activated=%v, want [alpha alpha]", act2)
		}
		noErrors(t, h)
		noErrors(t, h2)
	})

	t.Run("row-click-after-blur-callback-mutates-model", func(t *testing.T) {
		model := NewModel(keyFn, "alpha", "beta", "charlie")
		num := 1.0
		var sel Selection
		var actErr error
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("qty", num).OnChange(func(_ *Cx, n float64) {
					num = n
					if model.Len() == 3 {
						model.Remove(0, 1) // removes "alpha", "beta" moves 1 -> 0
					}
				}),
				List("files", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
					Selection(&sel).Height(120),
			)
		})
		h := headless(t, v)
		h.Focus("root/qty")
		h.Type("5") // dirty NumberField pending blur commit
		client := hello(t, h, agent.CapInteract)
		rev := h.Rev()
		// Activate row "beta" directly (calls row.OnClick -> cx.Focus("root/files") -> blur commits NumberField and deletes "alpha").
		_, actErr = client.Act(agent.ActParams{Target: "root/files/beta", Rev: rev, Op: agent.OpActivate})
		if actErr != nil {
			t.Fatalf("agent activate beta after blur mutation: %v", actErr)
		}
		if !slices.Equal(sel.Keys(), []string{"beta"}) {
			t.Fatalf("selection after blur mutation = %v, want [beta]", sel.Keys())
		}

		// Also verify blur deleting the clicked row cancels selection cleanly without panic or wrong row.
		update(h, v, func() {
			model.Reset([]string{"alpha", "beta", "charlie"})
			sel.Clear()
			num = 1.0
		})
		model2 := model
		var deletedTarget Selection
		blurCalls := 0
		h2 := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("qty", num).OnChange(func(_ *Cx, _ float64) {
					blurCalls++
					model2.Remove(1, 1) // removes "beta"
				}),
				List("files", model2, func(_ *Cx, s string, _ int) Element { return Text(s) }).
					Selection(&deletedTarget).Height(120),
			)
		}))
		h2.Focus("root/qty")
		h2.Type("9")
		c2 := hello(t, h2, agent.CapInteract)
		rev2 := h2.Rev()
		if _, err := c2.Act(agent.ActParams{Target: "root/files/beta", Rev: rev2, Op: agent.OpActivate}); err != nil {
			t.Fatalf("agent activate beta with blur delete: %v", err)
		}
		if blurCalls != 1 || len(deletedTarget.Keys()) != 0 {
			t.Fatalf("blur deleted target row: blurCalls=%d keys=%v, want 1 []", blurCalls, deletedTarget.Keys())
		}
		noErrors(t, h)
		noErrors(t, h2)
	})
}
