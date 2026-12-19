package ui

import (
	"slices"
	"strconv"
	"testing"
)

func TestTreeControlledExpansionSameElement(t *testing.T) {
	v := newTreeView()
	model := &treeOf[*treeItem]{roots: v.roots, key: func(i *treeItem) string { return i.name }, children: func(i *treeItem) []*treeItem { return i.children }}
	tree := Tree("tree", model, func(_ *Cx, i *treeItem) Element { return Text(i.name) }).
		Expanded(func(key string) bool { return v.expanded[key] }).Height(280)
	view := newView(func(*Cx) Element { return Div().ID("root").Column().Child(tree) })
	h := headless(t, view)
	for _, open := range []bool{false, true, false, true} {
		update(h, view, func() { v.expanded["src"], v.expanded["ui"] = open, open })
		want := []string{"docs", "src", "readme"}
		if open {
			want = []string{"docs", "src", "ui", "x.go", "main.go", "readme"}
		}
		if got := visibleRows(h); !slices.Equal(got, want) {
			t.Fatalf("expanded=%v, got %v, want %v", open, got, want)
		}
	}
	noErrors(t, h)
}

func expandedTreeFixture() (*TreeElement[*treeItem], *builder) {
	root := &treeItem{name: "root"}
	for i := range 10000 {
		root.children = append(root.children, &treeItem{name: strconv.Itoa(i)})
	}
	model := TreeOf([]*treeItem{root}, func(i *treeItem) string { return i.name }, func(i *treeItem) []*treeItem { return i.children })
	tree := Tree("tree", model, func(_ *Cx, i *treeItem) Element { return Text(i.name) }).
		Expanded(func(string) bool { return true }).Selected("9999").RowHeight(20)
	return tree, &builder{w: &windowRuntime{}, th: LightTheme()}
}

func TestTreeExpandedStorage(t *testing.T) {
	tree, build := expandedTreeFixture()
	const count = 10001
	for _, hint := range []int{0, count - 1, count} {
		rows, meta, selected := flattenTree(tree.model, tree.expanded, tree.selected, hint)
		if len(rows) != count || len(meta) != count || selected != count-1 || rows[selected].key != "9999" ||
			!meta[0].open || meta[selected].parent != 0 || meta[selected].level != 2 {
			t.Fatalf("hint %d: rows %d, metadata %d, selected %d", hint, len(rows), len(meta), selected)
		}
	}
	// The old append-per-item and metadata copy took 31 allocations.
	allocs := testing.AllocsPerRun(10, func() { tree.lowerList(build, "") })
	if allocs >= 25 {
		t.Fatalf("lowering %d visible rows took %.0f allocations", count, allocs)
	}
}

func BenchmarkTreeLowerExpanded(b *testing.B) {
	tree, build := expandedTreeFixture()
	b.ReportAllocs()
	for b.Loop() {
		tree.lowerList(build, "")
	}
}
