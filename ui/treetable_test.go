package ui

import (
	"fmt"
	"math/rand"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

type ttItem struct {
	key      string
	name     string
	kind     string
	size     int
	branch   bool
	children []*ttItem
}

type countingTreeModel struct {
	roots        []*ttItem
	childrenHits map[string]int
}

func newCountingTreeModel(roots []*ttItem) *countingTreeModel {
	return &countingTreeModel{
		roots:        roots,
		childrenHits: make(map[string]int),
	}
}

func (m *countingTreeModel) Roots() []*ttItem           { return m.roots }
func (m *countingTreeModel) Key(item *ttItem) string    { return item.key }
func (m *countingTreeModel) HasChildren(i *ttItem) bool { return i.branch || len(i.children) > 0 }
func (m *countingTreeModel) Children(item *ttItem) []*ttItem {
	m.childrenHits[item.key]++
	return item.children
}

func sampleTreeRoots() []*ttItem {
	return []*ttItem{
		{
			key: "rootA", name: "rootA", kind: "Folder", size: 10, branch: true,
			children: []*ttItem{
				{key: "a0", name: "a0", kind: "File", size: 1},
				{
					key: "a1", name: "a1", kind: "Folder", size: 2, branch: true,
					children: []*ttItem{
						{key: "a1x", name: "a1x", kind: "File", size: 3},
					},
				},
			},
		},
		{
			key: "rootB", name: "rootB", kind: "Folder", size: 20, branch: true,
			children: []*ttItem{
				{key: "b0", name: "b0", kind: "File", size: 4},
			},
		},
		{key: "leafC", name: "leafC", kind: "File", size: 30},
	}
}

func sampleTreeColumns() []*TableColumn[*ttItem] {
	return []*TableColumn[*ttItem]{
		TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(140).Sortable(),
		TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(90).Sortable(),
		TextCol("size", "Size", func(i *ttItem) string { return strconv.Itoa(i.size) }).Width(70).Align(End).Sortable(),
	}
}

func TestTreeTableLazyExpansionAndCollapseStopsChildren(t *testing.T) {
	model := newCountingTreeModel(sampleTreeRoots())
	expanded := map[string]bool{}
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", model, sampleTreeColumns()...).
			Label("Project").Height(240).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open })
	}))
	noErrors(t, h)
	if model.childrenHits["rootA"] != 0 || model.childrenHits["rootB"] != 0 {
		t.Fatalf("collapsed branches called Children: %+v", model.childrenHits)
	}
	if n := h.Find("tt/rows/rootA"); n == nil || n.Expanded == nil || *n.Expanded {
		t.Fatalf("rootA expanded = %+v, want false", n)
	}
	if n := h.Find("tt/rows/leafC"); n == nil || n.Expanded != nil {
		t.Fatalf("leafC must omit Expanded, got %+v", n)
	}
	if slices.Contains(h.Find("tt/rows/leafC").Actions, agent.OpExpand) {
		t.Fatalf("leafC must not advertise expand action")
	}
	if h.Find("tt/rows/rootA/name/disclosure") != nil {
		t.Fatal("disclosure arrow must remain hidden from semantics")
	}
	must(t, h.Click("tt/rows/rootA/name/disclosure"))
	if !expanded["rootA"] || h.Find("tt/rows/a0") == nil || h.Find("tt/rows/a1") == nil {
		t.Fatalf("rootA did not expand: expanded=%v", expanded)
	}
	hitsAfterOpen := model.childrenHits["rootA"]
	if hitsAfterOpen == 0 || model.childrenHits["a1"] != 0 {
		t.Fatalf("unexpected lazy Children hits: %+v", model.childrenHits)
	}
	must(t, h.Click("tt/rows/rootA/name/disclosure"))
	hitsAfterCollapse := model.childrenHits["rootA"]
	h.do(func() {
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	if model.childrenHits["rootA"] != hitsAfterCollapse {
		t.Fatalf("collapsed rootA called Children again: %d -> %d", hitsAfterCollapse, model.childrenHits["rootA"])
	}
	if h.Find("tt/rows/a0") != nil {
		t.Fatal("collapsed child still present")
	}
}

func TestTreeTableVirtualization10k(t *testing.T) {
	const count = 10000
	children := make([]*ttItem, count-1)
	for i := range children {
		children[i] = &ttItem{key: fmt.Sprintf("c%d", i), name: fmt.Sprintf("Item %d", i), kind: "File", size: i}
	}
	root := &ttItem{key: "root", name: "Root", kind: "Folder", branch: true, children: children}
	model := TreeOf([]*ttItem{root}, func(i *ttItem) string { return i.key }, func(i *ttItem) []*ttItem { return i.children })
	h := NewHeadless(newView(func(*Cx) Element {
		return TreeTable("tt", model, sampleTreeColumns()...).
			Height(300).RowHeight(24).Expanded(func(string) bool { return true })
	}), HeadlessOptions{Width: 480, Height: 340})
	defer h.Close()
	noErrors(t, h)
	rowsNode := h.Find("tt/rows")
	if rowsNode == nil {
		t.Fatal("missing tt/rows node")
	}
	if got := len(rowsNode.Children); got >= 35 {
		t.Fatalf("10k expanded TreeTable realized %d rows, want < 35", got)
	}
	must(t, h.Scroll("tt/rows", 12000))
	if got := len(h.Find("tt/rows").Children); got >= 35 {
		t.Fatalf("scrolled 10k TreeTable realized %d rows, want < 35", got)
	}
	if h.Find("tt/rows/root") != nil {
		t.Fatal("offscreen root row remained realized after scroll")
	}
}

func TestTreeTableSemanticsAndSiblingPositions(t *testing.T) {
	expanded := map[string]bool{"rootA": true, "a1": true}
	var sel Selection
	selected := ""
	multi := false
	h := headless(t, newView(func(*Cx) Element {
		tt := TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Label("Files").Height(260).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			OnCellClick(func(*Cx, string, string) {})
		if multi {
			tt.Selection(&sel)
		} else {
			tt.Selected(selected).OnSelect(func(_ *Cx, key string) { selected = key })
		}
		return tt
	}))
	noErrors(t, h)

	root := h.Find("tt")
	if root == nil || root.Role != string(RoleTreeGrid) || root.Multiselectable {
		t.Fatalf("root = %+v, want RoleTreeGrid single-select", root)
	}
	if root.RowCount == nil || *root.RowCount != 7 || root.ColumnCount == nil || *root.ColumnCount != 3 {
		t.Fatalf("dimensions = (%v,%v), want (7,3)", root.RowCount, root.ColumnCount)
	}
	hdr := h.Find("tt/header")
	if hdr == nil || hdr.Role != string(RoleRow) || hdr.RowIndex == nil || *hdr.RowIndex != 0 {
		t.Fatalf("header = %+v, want RoleRow rowIndex=0", hdr)
	}
	for ci, colID := range []string{"name", "kind", "size"} {
		hc := h.Find("tt/header/" + colID)
		if hc == nil || hc.Role != string(RoleColumnHeader) || hc.ColumnIndex == nil || *hc.ColumnIndex != ci {
			t.Fatalf("header %s = %+v, want columnIndex=%d", colID, hc, ci)
		}
	}

	checks := []struct {
		key       string
		level     int
		rowIndex  int
		setIndex  int
		setCount  int
		hasExpand bool
		isOpen    bool
	}{
		{"rootA", 1, 1, 0, 3, true, true},
		{"a0", 2, 2, 0, 2, false, false},
		{"a1", 2, 3, 1, 2, true, true},
		{"a1x", 3, 4, 0, 1, false, false},
		{"rootB", 1, 5, 1, 3, true, false},
		{"leafC", 1, 6, 2, 3, false, false},
	}
	for _, tc := range checks {
		row := h.Find("tt/rows/" + tc.key)
		if row == nil || row.Role != string(RoleRow) {
			t.Fatalf("row %s = %+v, want RoleRow", tc.key, row)
		}
		if row.Level != tc.level || row.RowIndex == nil || *row.RowIndex != tc.rowIndex ||
			row.Index == nil || *row.Index != tc.setIndex || row.Count == nil || *row.Count != tc.setCount {
			t.Fatalf("row %s semantics mismatch: level=%d rowIndex=%v index=%v count=%v",
				tc.key, row.Level, row.RowIndex, row.Index, row.Count)
		}
		if (row.Expanded != nil) != tc.hasExpand || (tc.hasExpand && *row.Expanded != tc.isOpen) {
			t.Fatalf("row %s expanded=%v, want has=%v open=%v", tc.key, row.Expanded, tc.hasExpand, tc.isOpen)
		}
		cell := h.Find("tt/rows/" + tc.key + "/name")
		if cell == nil || cell.Role != string(RoleGridCell) || cell.RowIndex == nil || *cell.RowIndex != tc.rowIndex ||
			cell.ColumnIndex == nil || *cell.ColumnIndex != 0 || cell.Label != tc.key {
			t.Fatalf("cell %s/name = %+v", tc.key, cell)
		}
		if len(cell.Children) != 0 {
			t.Fatalf("RoleGridCell %s/name leaked child text nodes: %+v", tc.key, cell.Children)
		}
	}

	// Sibling index collision check: both a1 and rootB have Index==1; activeDescendant must match rootB by ID.
	h.do(func() {
		selected = "rootB"
		h.w.invalidate(h.w.root)
	})
	h.Focus("tt/rows")
	rowsAX := findAX(presentAX(t, h), "tt/rows")
	if rowsAX == nil || rowsAX.ActiveDescendantID != "tt/rows/rootB" {
		t.Fatalf("activeDescendant = %+v, want tt/rows/rootB", rowsAX)
	}

	h.do(func() {
		multi = true
		h.w.invalidate(h.w.root)
	})
	if got := h.Find("tt"); got == nil || !got.Multiselectable {
		t.Fatalf("multi-select root must expose Multiselectable, got %+v", got)
	}
}

func TestTreeTableIndentAndRTL(t *testing.T) {
	expanded := map[string]bool{"rootA": true, "a1": true}
	selected := ""
	var indent float32 = 16
	dir := LayoutDirectionLeftToRight
	h := NewHeadless(newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Height(240).RowHeight(24).Indent(indent).LayoutDirection(dir).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			Selected(selected).OnSelect(func(_ *Cx, key string) { selected = key })
	}), HeadlessOptions{Width: 420, Height: 300})
	defer h.Close()

	disclosureX := func(key string) float32 {
		t.Helper()
		var x float32
		h.do(func() {
			n := h.w.presented.byID.get("tt/rows/" + key + "/name/disclosure")
			if n == nil {
				t.Fatalf("missing disclosure node for %s", key)
			}
			x = h.w.presented.windowBounds(n).X
		})
		return x
	}
	if d := disclosureX("a0") - disclosureX("rootA"); d != 16 {
		t.Fatalf("default indent step = %v, want 16", d)
	}
	if d := disclosureX("a1x") - disclosureX("a0"); d != 16 {
		t.Fatalf("level 3 indent step = %v, want 16", d)
	}
	h.do(func() {
		indent = 24
		h.w.invalidate(h.w.root)
	})
	if d := disclosureX("a0") - disclosureX("rootA"); d != 24 {
		t.Fatalf("custom indent step = %v, want 24", d)
	}

	h.do(func() {
		dir = LayoutDirectionRightToLeft
		expanded = map[string]bool{}
		h.w.invalidate(h.w.root)
	})
	h.Focus("tt/rows")
	// In RTL, logical expand is physical Left and logical collapse is physical Right.
	must(t, h.Press("down"))
	must(t, h.Press("left"))
	if !expanded["rootA"] {
		t.Fatal("RTL Left did not expand rootA")
	}
	h.do(func() { h.w.produceFrame(true) })
	if d := disclosureX("rootA") - disclosureX("a0"); d != 24 {
		t.Fatalf("RTL indent step = %v, want +24 mirrored inward", d)
	}
	must(t, h.Press("right"))
	if expanded["rootA"] {
		t.Fatal("RTL Right did not collapse rootA")
	}
	noErrors(t, h)
}

func TestTreeTableTreeColumnDefaultLockAndOverride(t *testing.T) {
	// Default lock: tree column specified by TreeColumn("kind") stays unmovable and unhideable.
	var orders [][]string
	hidden := []string{"kind"}
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			TreeColumn("kind").Height(200).RowHeight(24).
			ReorderableColumns(true).ColumnMenu(true).
			HiddenColumns(hidden).
			OnColumnOrderChange(func(_ *Cx, ids []string) { orders = append(orders, ids) })
	}))
	if h.Find("tt/header/kind") == nil {
		t.Fatal("tree column was hidden despite default lock")
	}
	// Alt+Right on locked tree column must not reorder.
	h.Focus("tt/header/kind")
	must(t, h.Press("alt-right"))
	if len(orders) != 0 {
		t.Fatalf("locked tree column moved: %v", orders)
	}
	// Neighbor Alt+Left into locked tree column must not swap across it.
	h.Focus("tt/header/size")
	must(t, h.Press("alt-left"))
	if len(orders) != 0 {
		t.Fatalf("neighbor crossed locked tree column: %v", orders)
	}
	// Column menu must omit default-locked tree column from hideable checkboxes.
	must(t, h.Press("shift-f10"))
	if h.Find("tt/header/size/menu/col-kind") != nil {
		t.Fatal("locked tree column should not appear in visibility checkboxes")
	}
	noErrors(t, h)

	// Explicit Movable(true) / Hideable(true) override lock without mutating caller columns.
	sharedName := TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(120).Movable(true).Hideable(true)
	sharedKind := TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(90)
	var overriddenOrder []string
	allHidden := []string{"name", "kind"}
	h2 := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt2", newCountingTreeModel(sampleTreeRoots()), sharedName, sharedKind).
			Height(200).RowHeight(24).
			ReorderableColumns(true).HiddenColumns(allHidden).
			OnColumnOrderChange(func(_ *Cx, ids []string) { overriddenOrder = ids })
	}))
	// All-hidden safeguard prefers keeping the tree column even when Hideable(true).
	if h2.Find("tt2/header/name") == nil || h2.Find("tt2/header/kind") != nil {
		t.Fatalf("all-hidden fallback did not prefer tree column: name=%v kind=%v", h2.Find("tt2/header/name"), h2.Find("tt2/header/kind"))
	}
	h2.do(func() {
		allHidden = nil
		h2.w.invalidate(h2.w.root)
	})
	h2.Focus("tt2/header/name")
	must(t, h2.Press("alt-right"))
	if !slices.Equal(overriddenOrder, []string{"kind", "name"}) {
		t.Fatalf("explicit Movable(true) tree column order = %v, want [kind name]", overriddenOrder)
	}
	// Reuse of untouched sharedKind in a regular Table must remain movable.
	var tableOrder []string
	h3 := headless(t, newView(func(*Cx) Element {
		return Table("tb", Slice(sampleTreeRoots(), func(i *ttItem) string { return i.key }), sharedName, sharedKind).
			Height(200).RowHeight(24).ReorderableColumns(true).
			OnColumnOrderChange(func(_ *Cx, ids []string) { tableOrder = ids })
	}))
	h3.Focus("tb/header/kind")
	must(t, h3.Press("alt-left"))
	if !slices.Equal(tableOrder, []string{"kind", "name"}) {
		t.Fatalf("shared column mutated by TreeTable: tableOrder=%v", tableOrder)
	}
	noErrors(t, h2)
	noErrors(t, h3)
}

func TestTreeTableKeyboardRowsFirstAndCellEscape(t *testing.T) {
	// Pure expand-only TreeTable (no OnSelect/Selection/OnActivate) must remain keyboard-focusable.
	expandedOnly := map[string]bool{}
	hOnly := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Height(200).RowHeight(24).
			Expanded(func(key string) bool { return expandedOnly[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expandedOnly[key] = open })
	}))
	hOnly.Focus("tt/rows")
	if hOnly.Focused() != "tt/rows" {
		t.Fatalf("expand-only TreeTable rows must be focusable, focused=%q", hOnly.Focused())
	}
	must(t, hOnly.Press("down"))
	must(t, hOnly.Press("right"))
	if !expandedOnly["rootA"] {
		t.Fatal("expand-only TreeTable Right did not expand rootA")
	}
	must(t, hOnly.Press("*"))
	if !expandedOnly["rootB"] {
		t.Fatal("expand-only TreeTable * did not expand sibling rootB")
	}
	noErrors(t, hOnly)

	// Full interactive keyboard + Alt+Left/Right horizontal scroll + cell Enter/Escape + ExpandOnDoubleClick.
	expanded := map[string]bool{}
	selected := "rootA"
	var activated, cellClicks []string
	expandDbl := false
	h := NewHeadless(newView(func(*Cx) Element {
		cols := []*TableColumn[*ttItem]{
			TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(200),
			TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(200),
			TextCol("size", "Size", func(i *ttItem) string { return strconv.Itoa(i.size) }).Width(200),
		}
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), cols...).
			Width(260).Height(220).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			ExpandOnDoubleClick(expandDbl).
			Selected(selected).OnSelect(func(_ *Cx, key string) { selected = key }).
			OnActivate(func(_ *Cx, key string) { activated = append(activated, key) }).
			OnCellClick(func(_ *Cx, key, colID string) { cellClicks = append(cellClicks, key+":"+colID) })
	}), HeadlessOptions{Width: 320, Height: 260})
	defer h.Close()

	h.Focus("tt/rows")
	must(t, h.Press("right"))
	if !expanded["rootA"] {
		t.Fatal("Right did not expand rootA")
	}
	must(t, h.Press("right"))
	if selected != "a0" {
		t.Fatalf("Right on expanded rootA selected %q, want a0", selected)
	}
	must(t, h.Press("left"))
	if selected != "rootA" {
		t.Fatalf("Left on child selected %q, want rootA", selected)
	}
	must(t, h.Press("left"))
	if expanded["rootA"] {
		t.Fatal("Left on expanded rootA did not collapse it")
	}
	must(t, h.Press("alt-right"))
	var sx float32
	h.do(func() { sx = h.w.state("tt").scroll.X })
	if sx != 40 {
		t.Fatalf("Alt+Right scrollX = %v, want 40", sx)
	}
	must(t, h.Press("alt-left"))
	h.do(func() { sx = h.w.state("tt").scroll.X })
	if sx != 0 {
		t.Fatalf("Alt+Left scrollX = %v, want 0", sx)
	}

	// Cell focus: Enter activates cell, Escape returns focus to rows container.
	must(t, h.Click("tt/rows/rootA/kind"))
	if h.Focused() != "tt/rows/rootA/kind" {
		t.Fatalf("focused = %q, want cell", h.Focused())
	}
	must(t, h.Press("enter"))
	if !slices.Equal(cellClicks, []string{"rootA:kind", "rootA:kind"}) || len(activated) != 0 {
		t.Fatalf("cell Enter: clicks=%v activated=%v", cellClicks, activated)
	}
	must(t, h.Press("escape"))
	if h.Focused() != "tt/rows" {
		t.Fatalf("Escape did not return focus to tt/rows, got %q", h.Focused())
	}

	doubleClick := func(id string) {
		p, err := h.center(id)
		if err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
		})
	}
	doubleClick("tt/rows/rootA/name")
	if expanded["rootA"] || !slices.Equal(activated, []string{"rootA"}) {
		t.Fatalf("default double-click: expanded=%v activated=%v", expanded["rootA"], activated)
	}
	h.do(func() {
		expandDbl = true
		h.w.invalidate(h.w.root)
	})
	doubleClick("tt/rows/rootA/name")
	if !expanded["rootA"] || len(activated) != 1 {
		t.Fatalf("ExpandOnDoubleClick branch: expanded=%v activated=%v", expanded["rootA"], activated)
	}
	doubleClick("tt/rows/leafC/name")
	if !slices.Equal(activated, []string{"rootA", "leafC"}) {
		t.Fatalf("ExpandOnDoubleClick leaf should still activate, activated=%v", activated)
	}
	noErrors(t, h)
}

func TestTreeTableDoubleClickExpandWithoutActivate(t *testing.T) {
	expanded := map[string]bool{}
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Height(200).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			ExpandOnDoubleClick(true)
	}))
	p, err := h.center("tt/rows/rootA/kind")
	if err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 2})
	})
	if !expanded["rootA"] {
		t.Fatal("ExpandOnDoubleClick without OnActivate did not expand branch")
	}
	noErrors(t, h)
}

func TestTreeTableWrapPinsMultiSortAndContextMenu(t *testing.T) {
	expanded := map[string]bool{"rootA": true}
	var sorts []TableSort
	var clicked, menuLog []string
	var sel Selection
	var indent float32 = 16
	h := NewHeadless(newView(func(*Cx) Element {
		cols := []*TableColumn[*ttItem]{
			TextCol("name", "Name", func(i *ttItem) string { return strings.Repeat(i.name+" ", 5) }).Width(120).Pin(ColumnPinStart).Wrap(0).Sortable(),
			TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(140).Sortable(),
			TextCol("extra", "Extra", func(i *ttItem) string { return "extra-" + i.key }).Width(140),
			TextCol("size", "Size", func(i *ttItem) string { return strconv.Itoa(i.size) }).Width(80).Pin(ColumnPinEnd).Sortable(),
		}
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), cols...).
			Width(320).Height(220).RowHeight(24).Indent(indent).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			Selection(&sel).
			Sort(sorts...).OnSort(func(_ *Cx, next []TableSort) { sorts = next }).
			OnCellClick(func(_ *Cx, key, colID string) { clicked = append(clicked, key+":"+colID) }).
			RowContextMenu(func(_ *Cx, item *ttItem) []MenuItem {
				return []MenuItem{{ID: "inspect", Title: "Inspect " + item.name, OnSelect: func(*Cx) { menuLog = append(menuLog, "row:"+item.key) }}}
			}).
			OnRowContextMenu(func(_ *Cx, item *ttItem, _, _ float32) { menuLog = append(menuLog, "raw:"+item.key) }).
			OnContextMenu(func(*Cx, float32, float32) { menuLog = append(menuLog, "bg") })
	}), HeadlessOptions{Width: 360, Height: 260})
	defer h.Close()

	// Pinned tree column stays anchored in window space while scrolling horizontally, and wins hit-testing.
	var nameX0, nameX1 float32
	h.do(func() {
		nameX0 = h.w.presented.windowBounds(h.w.presented.byID.get("tt/rows/rootA/name")).X
		st := h.w.state("tt")
		st.setScrollX(100)
		h.w.markDirty()
		h.w.produceFrame(true)
		nameX1 = h.w.presented.windowBounds(h.w.presented.byID.get("tt/rows/rootA/name")).X
	})
	if nameX1 != nameX0 {
		t.Fatalf("pinned tree column drifted in window space: %v -> %v", nameX0, nameX1)
	}
	must(t, h.Click("tt/rows/rootA/name"))
	if !slices.Equal(clicked, []string{"rootA:name"}) {
		t.Fatalf("pinned tree column click hit wrong target: %v", clicked)
	}

	// Wrap height reacts cleanly to indent changes.
	var h1, h2 float32
	h.do(func() {
		h1 = h.w.presented.byID.get("tt/rows/a0").bounds.Height
		indent = 56
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		h2 = h.w.presented.byID.get("tt/rows/a0").bounds.Height
	})
	if h1 <= 24 || h2 < h1 {
		t.Fatalf("wrap row height did not adapt to indent: %v -> %v", h1, h2)
	}

	// Multi-sort via Shift+Click publishes SortDirection without polluting Value.
	must(t, h.Click("tt/header/name"))
	must(t, h.ClickWith("tt/header/kind", ModShift))
	if !slices.Equal(sorts, []TableSort{{ColumnID: "name"}, {ColumnID: "kind"}}) {
		t.Fatalf("sorts = %+v", sorts)
	}
	nameHdr := h.Find("tt/header/name")
	if nameHdr == nil || nameHdr.SortDirection != "ascending" || nameHdr.Value != "" {
		t.Fatalf("name header SortDirection=%q Value=%q", nameHdr.SortDirection, nameHdr.Value)
	}
	if runtime.GOOS == "darwin" && nameHdr.ValueText == "" {
		t.Fatal("expected darwin ValueText fallback for sorted TreeTable header")
	}
	must(t, h.ClickWith("tt/header/name", ModShift))
	if h.Find("tt/header/name").SortDirection != "descending" {
		t.Fatalf("expected descending after Shift+Click, got %q", h.Find("tt/header/name").SortDirection)
	}

	// RowContextMenu works on body cell.
	p, err := h.center("tt/rows/rootA/name")
	if err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonSecondary})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonSecondary})
	})
	must(t, h.Click("tt/rows/rootA/name/menu/inspect"))
	if !slices.Contains(menuLog, "row:rootA") || !slices.Contains(menuLog, "raw:rootA") {
		t.Fatalf("context menu log = %v", menuLog)
	}
	noErrors(t, h)
}

func TestTreeTableAgentExpandCollapseSelect(t *testing.T) {
	expanded := map[string]bool{}
	var sel Selection
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Height(240).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			Selection(&sel)
	}))
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	act := func(target, op string) {
		t.Helper()
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: target, Op: op}); err != nil {
			t.Fatalf("%s %s: %v", op, target, err)
		}
	}
	act("tt/rows/rootA", agent.OpExpand)
	if !expanded["rootA"] || h.Find("tt/rows/a0") == nil {
		t.Fatal("Agent OpExpand failed on TreeTable row")
	}
	act("tt/rows/a0", agent.OpSelect)
	if !sel.Has("a0") {
		t.Fatal("Agent OpSelect failed on TreeTable row")
	}
	act("tt/rows/a0", agent.OpDeselect)
	if sel.Has("a0") {
		t.Fatal("Agent OpDeselect failed on TreeTable row")
	}
	act("tt/rows/rootA", agent.OpCollapse)
	if expanded["rootA"] || h.Find("tt/rows/a0") != nil {
		t.Fatal("Agent OpCollapse failed on TreeTable row")
	}
	noErrors(t, h)
}

func TestTreeTableIncrementalVerify(t *testing.T) {
	expanded := map[string]bool{}
	var order, hidden []string
	var pins map[string]ColumnPin
	var sorts []TableSort
	var sel Selection
	wrap := false
	v := newView(func(*Cx) Element {
		cols := []*TableColumn[*ttItem]{
			TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(120).Pin(ColumnPinStart).Sortable(),
			TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(100).Sortable(),
			TextCol("size", "Size", func(i *ttItem) string { return strconv.Itoa(i.size) }).Width(80).Pin(ColumnPinEnd).Sortable(),
		}
		if wrap {
			cols[1].Wrap(2)
		}
		tt := TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), cols...).
			Width(300).Height(200).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			Selection(&sel).
			Sort(sorts...).OnSort(func(_ *Cx, next []TableSort) { sorts = next }).
			ReorderableColumns(true).ColumnMenu(true).
			OnCellClick(func(*Cx, string, string) {})
		if order != nil {
			tt.ColumnOrder(order)
		}
		if hidden != nil {
			tt.HiddenColumns(hidden)
		}
		if pins != nil {
			tt.ColumnPins(pins)
		}
		return tt
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	steps := []func(){
		func() { expanded["rootA"] = true },
		func() { expanded["a1"] = true; sorts = []TableSort{{ColumnID: "name"}} },
		func() { hidden = []string{"kind"}; wrap = true },
		func() {
			hidden = nil
			pins = map[string]ColumnPin{"kind": ColumnPinStart}
			order = []string{"name", "size", "kind"}
		},
		func() { expanded["rootA"] = false; pins = nil },
	}
	for _, fn := range steps {
		h.do(func() {
			fn()
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	}
	noErrors(t, h)
}

func testIncrementalTreeTableWithSteps(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	allIDs := []string{"name", "kind", "size", "extra"}
	expanded := map[string]bool{"rootA": true}
	var order, hidden []string
	var pins map[string]ColumnPin
	var sorts []TableSort
	var sel Selection
	selected := ""
	multi := false
	wrap := false
	rtl := false
	indent := float32(16)
	vpW := float32(300)
	scale := float32(1)
	model := newCountingTreeModel(sampleTreeRoots())
	v := newView(func(*Cx) Element {
		dir := LayoutDirectionLeftToRight
		if rtl {
			dir = LayoutDirectionRightToLeft
		}
		nameCol := TextCol("name", "Name", func(i *ttItem) string {
			if wrap {
				return strings.Repeat(i.name+" wrap ", 4)
			}
			return i.name
		}).Width(100).Pin(ColumnPinStart).Sortable()
		kindCol := TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(90).Sortable()
		sizeCol := TextCol("size", "Size", func(i *ttItem) string { return strconv.Itoa(i.size) }).Width(80).Sortable()
		extraCol := TextCol("extra", "Extra", func(i *ttItem) string { return "extra-" + i.key }).Width(90).Pin(ColumnPinEnd)
		if wrap {
			nameCol.Wrap(2)
		}
		tt := TreeTable("tt", model, nameCol, kindCol, sizeCol, extraCol).
			Width(vpW).Height(180).RowHeight(24).Indent(indent).LayoutDirection(dir).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			Sort(sorts...).OnSort(func(_ *Cx, next []TableSort) { sorts = next }).
			ReorderableColumns(true).ColumnMenu(true).
			OnCellClick(func(*Cx, string, string) {})
		if multi {
			tt.Selection(&sel)
		} else {
			tt.Selected(selected).OnSelect(func(_ *Cx, key string) { selected = key })
		}
		if order != nil {
			tt.ColumnOrder(order)
		}
		if hidden != nil {
			tt.HiddenColumns(hidden)
		}
		if pins != nil {
			tt.ColumnPins(pins)
		}
		if scale == 1 {
			return tt
		}
		return Div().SizeFull().OverflowHidden().ContentTransform(Transform{Scale: scale}).Child(tt)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	branchKeys := []string{"rootA", "a1", "rootB"}
	rowKeys := []string{"", "rootA", "a0", "a1", "a1x", "rootB", "leafC"}
	pinChoices := []ColumnPin{ColumnPinNone, ColumnPinStart, ColumnPinEnd}
	widths := []float32{220, 260, 320, 420}
	indents := []float32{8, 16, 28}
	scales := []float32{1, 1, 0.75, 1.25}

	for range steps {
		switch rng.Intn(8) {
		case 0:
			h.do(func() {
				k := branchKeys[rng.Intn(len(branchKeys))]
				expanded[k] = !expanded[k]
				h.w.invalidate(v)
			})
		case 1:
			h.do(func() {
				if rng.Intn(3) == 0 {
					pins = nil
				} else {
					next := make(map[string]ColumnPin, len(allIDs))
					for _, id := range allIDs {
						if rng.Intn(2) == 0 {
							next[id] = pinChoices[rng.Intn(len(pinChoices))]
						}
					}
					pins = next
				}
				h.w.invalidate(v)
			})
		case 2:
			h.do(func() {
				perm := slices.Clone(allIDs)
				rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
				if rng.Intn(3) == 0 {
					order = nil
				} else {
					order = perm
				}
				if rng.Intn(3) == 0 {
					hidden = nil
				} else {
					hidden = []string{allIDs[1+rng.Intn(len(allIDs)-1)]}
				}
				h.w.invalidate(v)
			})
		case 3:
			h.do(func() {
				wrap = rng.Intn(2) == 0
				indent = indents[rng.Intn(len(indents))]
				h.w.invalidate(v)
			})
		case 4:
			h.do(func() {
				rtl = !rtl
				h.Window().SetLayoutDirection(map[bool]LayoutDirection{false: LayoutDirectionLeftToRight, true: LayoutDirectionRightToLeft}[rtl])
				h.w.invalidate(v)
			})
		case 5:
			h.do(func() {
				vpW = widths[rng.Intn(len(widths))]
				scale = scales[rng.Intn(len(scales))]
				multi = rng.Intn(2) == 0
				selected = rowKeys[rng.Intn(len(rowKeys))]
				h.w.invalidate(v)
			})
		case 6:
			h.do(func() {
				if rng.Intn(3) == 0 {
					sorts = nil
				} else {
					sorts = []TableSort{{ColumnID: allIDs[rng.Intn(3)], Descending: rng.Intn(2) == 0}}
				}
				h.w.invalidate(v)
			})
		case 7:
			h.do(func() {
				n := h.w.presented.byID.get("tt")
				if n != nil && n.scrollMax.X > n.scrollMin.X {
					frac := float32(rng.Intn(5)) / 4
					st := h.w.state("tt")
					st.setScrollX(n.scrollMin.X + (n.scrollMax.X-n.scrollMin.X)*frac)
					h.w.markDirty()
				}
			})
		}
		h.do(func() { h.w.produceFrame(true) })
	}
	noErrors(t, h)
}

func TestTreeInfoSize(t *testing.T) {
	if sz := unsafe.Sizeof(treeInfo{}); sz > 24 {
		t.Fatalf("treeInfo size = %d, want <= 24", sz)
	}
}

func TestTreeTableDoubleClickAfterRowInsert(t *testing.T) {
	roots := []*ttItem{
		{key: "rootA", name: "rootA", kind: "Folder", size: 10},
		{key: "rootB", name: "rootB", kind: "Folder", size: 20},
	}
	var activated []string
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(roots), sampleTreeColumns()...).
			Height(240).RowHeight(24).
			OnSelect(func(*Cx, string) {}).
			OnCellClick(func(*Cx, string, string) {}).
			OnActivate(func(_ *Cx, key string) { activated = append(activated, key) })
	}))
	var staleCellDbl, staleRowDbl func(*Cx)
	var targetNode *node
	h.do(func() {
		cell := h.w.presented.byID.get("tt/rows/rootA/kind")
		row := h.w.presented.byID.get("tt/rows/rootA")
		if cell == nil || cell.onDoubleClick == nil || row == nil || row.onDoubleClick == nil {
			t.Fatalf("missing double-click handlers: cell=%v row=%v", cell, row)
		}
		staleCellDbl = cell.onDoubleClick
		staleRowDbl = row.onDoubleClick
		targetNode = cell
	})
	// Prepend two rows and rebuild so live presented has 4 rows and rootA moves to index 2 (>= old len 2).
	h.do(func() {
		roots = append([]*ttItem{
			{key: "pre0", name: "pre0", kind: "File", size: 1},
			{key: "pre1", name: "pre1", kind: "File", size: 2},
		}, roots...)
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		cx := h.w.nodeContext(targetNode)
		staleCellDbl(cx)
		staleRowDbl(cx)
	})
	if !slices.Equal(activated, []string{"rootA", "rootA"}) {
		t.Fatalf("stale double-click after prepend activated %v, want [rootA rootA]", activated)
	}
	noErrors(t, h)
}

func TestTreeTableCellClickOnlyEscapeNoError(t *testing.T) {
	var clicks []string
	var escaped bool
	h := headless(t, newView(func(*Cx) Element {
		return Div().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
			if e.Key == KeyEscape && e.Mods == 0 {
				escaped = true
			}
			return false
		}).Child(TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Height(220).RowHeight(24).
			OnCellClick(func(_ *Cx, key, colID string) { clicks = append(clicks, key+":"+colID) }))
	}))
	var rowsFocusable bool
	h.do(func() {
		rowsFocusable = h.w.presented.byID.get("tt/rows").focusable
	})
	if rowsFocusable {
		t.Fatal("OnCellClick-only TreeTable rows must not be focusable")
	}
	must(t, h.Click("tt/rows/rootA/name"))
	if h.Focused() != "tt/rows/rootA/name" {
		t.Fatalf("focused = %q, want cell", h.Focused())
	}
	must(t, h.Press("escape"))
	if !escaped || h.Focused() != "" {
		t.Fatalf("Escape should bubble to standard unfocus: escaped=%v focused=%q", escaped, h.Focused())
	}
	if !slices.Equal(clicks, []string{"rootA:name"}) {
		t.Fatalf("clicks = %v", clicks)
	}
	noErrors(t, h)
}

func TestTreeTableNestedGridViewKeyIsolation(t *testing.T) {
	var outerClicks, innerClicks []string
	innerRoots := []*ttItem{{key: "i0", name: "i0", kind: "Inner", size: 1}}
	h := headless(t, newView(func(*Cx) Element {
		cols := []*TableColumn[*ttItem]{
			TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(100),
			Col("nested", "Nested", func(_ *Cx, _ *ttItem, _ int) Element {
				return TreeTable("inner", newCountingTreeModel(innerRoots),
					TextCol("name", "Inner", func(i *ttItem) string { return i.name }).Width(100)).
					Width(140).Height(64).RowHeight(24).
					OnSelect(func(*Cx, string) {}).
					OnCellClick(func(_ *Cx, key, colID string) { innerClicks = append(innerClicks, key+":"+colID) })
			}).Width(160),
		}
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()[:1]), cols...).
			Height(180).RowHeight(72).
			OnSelect(func(*Cx, string) {}).
			OnCellClick(func(_ *Cx, key, colID string) { outerClicks = append(outerClicks, key+":"+colID) })
	}))
	const innerCell = "tt/rows/rootA/nested/inner/rows/i0/name"
	h.Focus(innerCell)
	if h.Focused() != innerCell {
		t.Fatalf("failed to focus nested TreeTable cell, got %q", h.Focused())
	}
	must(t, h.Press("enter"))
	if len(outerClicks) != 0 || !slices.Equal(innerClicks, []string{"i0:name"}) {
		t.Fatalf("Enter routing wrong: outer=%v inner=%v", outerClicks, innerClicks)
	}
	must(t, h.Press("escape"))
	if h.Focused() != "tt/rows/rootA/nested/inner/rows" {
		t.Fatalf("Escape routing wrong: focused=%q, want inner rows", h.Focused())
	}
	noErrors(t, h)
}

func TestTreeTableStaleDisclosureAndDoubleClickIgnored(t *testing.T) {
	roots := []*ttItem{
		{key: "rootA", name: "rootA", kind: "Folder", branch: true, children: []*ttItem{{key: "a0", name: "a0"}}},
		{key: "rootB", name: "rootB", kind: "Folder"},
	}
	expandHits := 0
	activateHits := 0
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(roots), sampleTreeColumns()...).
			Height(200).RowHeight(24).
			Expanded(func(string) bool { return false }).
			OnExpand(func(*Cx, string, bool) { expandHits++ }).
			ExpandOnDoubleClick(true).
			OnCellClick(func(*Cx, string, string) {}).
			OnActivate(func(*Cx, string) { activateHits++ })
	}))
	var staleDisclosure func(*Cx)
	var staleDblClick func(*Cx)
	var targetNode *node
	h.do(func() {
		disc := h.w.presented.byID.get("tt/rows/rootA/name/disclosure")
		cell := h.w.presented.byID.get("tt/rows/rootA/kind")
		if disc == nil || disc.onClick == nil || cell == nil || cell.onDoubleClick == nil {
			t.Fatalf("missing disclosure/cell handlers: disc=%v cell=%v", disc, cell)
		}
		staleDisclosure = disc.onClick
		staleDblClick = cell.onDoubleClick
		targetNode = cell
	})

	// Convert branch rootA into a leaf: stale disclosure must not fire OnExpand.
	h.do(func() {
		roots[0] = &ttItem{key: "rootA", name: "rootA", kind: "File", branch: false}
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		staleDisclosure(h.w.nodeContext(targetNode))
	})
	if expandHits != 0 {
		t.Fatalf("stale disclosure fired OnExpand %d times after branch became leaf", expandHits)
	}

	// Delete rootA entirely: neither stale disclosure nor stale double-click may fire.
	h.do(func() {
		roots = roots[1:]
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		cx := h.w.nodeContext(targetNode)
		staleDisclosure(cx)
		staleDblClick(cx)
	})
	if expandHits != 0 || activateHits != 0 {
		t.Fatalf("stale callbacks fired after deletion: expand=%d activate=%d", expandHits, activateHits)
	}
	noErrors(t, h)
}

func TestTreeTableMultiSelectActiveDescendantSoleFallback(t *testing.T) {
	expanded := map[string]bool{"rootA": true}
	var sel Selection
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()), sampleTreeColumns()...).
			Height(240).RowHeight(24).
			Expanded(func(key string) bool { return expanded[key] }).
			OnExpand(func(_ *Cx, key string, open bool) { expanded[key] = open }).
			Selection(&sel)
	}))
	// Select rootB only (leaving cursor empty) while sibling a1 shares Index==1.
	h.do(func() {
		sel.Set("rootB")
		sel.cursor = ""
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	h.Focus("tt/rows")
	if got := findAX(presentAX(t, h), "tt/rows"); got == nil || got.ActiveDescendantID != "tt/rows/rootB" {
		t.Fatalf("sole multi-select ActiveDescendantID = %+v, want tt/rows/rootB", got)
	}
	// Select two rows with empty cursor: ActiveDescendantID must clear.
	h.do(func() {
		sel.Set("a1", "rootB")
		sel.cursor = ""
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	if got := findAX(presentAX(t, h), "tt/rows"); got == nil || got.ActiveDescendantID != "" {
		t.Fatalf("multi-select with two items and empty cursor must clear ActiveDescendantID, got %+v", got)
	}
	noErrors(t, h)
}

func TestTreeTableNestedRealGridViewKeyIsolation(t *testing.T) {
	var outerClicks []string
	var innerActivated []int
	innerItems := []string{"tile0", "tile1"}
	h := headless(t, newView(func(*Cx) Element {
		cols := []*TableColumn[*ttItem]{
			TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(100),
			Col("nested", "Nested", func(_ *Cx, _ *ttItem, _ int) Element {
				return GridView("inner", Slice(innerItems, func(s string) string { return s }),
					func(_ *Cx, s string, _ int) Element { return Text(s) }).
					CellSize(48, 24).Width(120).Height(36).
					OnSelect(func(*Cx, int) {}).
					OnActivate(func(_ *Cx, i int) { innerActivated = append(innerActivated, i) })
			}).Width(150),
		}
		return TreeTable("tt", newCountingTreeModel(sampleTreeRoots()[:1]), cols...).
			Height(160).RowHeight(48).
			OnSelect(func(*Cx, string) {}).
			OnCellClick(func(_ *Cx, key, colID string) { outerClicks = append(outerClicks, key+":"+colID) })
	}))
	must(t, h.Click("tt/rows/rootA/nested/inner/tile0"))
	must(t, h.Press("enter"))
	if len(outerClicks) != 0 || !slices.Equal(innerActivated, []int{0}) {
		t.Fatalf("nested GridView Enter wrong: outer=%v inner=%v", outerClicks, innerActivated)
	}
	must(t, h.Press("escape"))
	if h.Focused() == "tt/rows" {
		t.Fatal("outer TreeTable intercepted nested GridView Escape")
	}
	noErrors(t, h)
}

func TestTreeTableStaleRowDoubleClickWithoutCellClick(t *testing.T) {
	roots := []*ttItem{
		{key: "rootA", name: "rootA", kind: "Folder", branch: true, children: []*ttItem{{key: "a0", name: "a0"}}},
		{key: "rootB", name: "rootB", kind: "Folder"},
	}
	expandHits := 0
	activateHits := 0
	h := headless(t, newView(func(*Cx) Element {
		return TreeTable("tt", newCountingTreeModel(roots), sampleTreeColumns()...).
			Height(200).RowHeight(24).
			Expanded(func(string) bool { return false }).
			OnExpand(func(*Cx, string, bool) { expandHits++ }).
			ExpandOnDoubleClick(true).
			OnActivate(func(*Cx, string) { activateHits++ })
	}))
	var staleRowDbl func(*Cx)
	var targetNode *node
	h.do(func() {
		row := h.w.presented.byID.get("tt/rows/rootA")
		if row == nil || row.onDoubleClick == nil {
			t.Fatalf("missing row double-click handler: %v", row)
		}
		staleRowDbl = row.onDoubleClick
		targetNode = row
	})
	h.do(func() {
		roots = roots[1:]
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		staleRowDbl(h.w.nodeContext(targetNode))
	})
	if expandHits != 0 || activateHits != 0 {
		t.Fatalf("stale row double-click fired after deletion: expand=%d activate=%d", expandHits, activateHits)
	}
	noErrors(t, h)
}
