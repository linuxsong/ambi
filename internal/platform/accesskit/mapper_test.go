package accesskit

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func windowTree(children ...*platform.AXNode) *platform.AXNode {
	return &platform.AXNode{Role: "window", W: 100, H: 100, Checked: -1, Children: children}
}

func nodeWithID(t *testing.T, update treeUpdate, id uint64) node {
	t.Helper()
	for _, n := range update.nodes {
		if n.id == id {
			return n
		}
	}
	t.Fatalf("update does not contain node %d", id)
	return node{}
}

func (m *mapper) id(key string) uint64 { return m.byKey[nodeKey{id: key}].node.id }

func TestUnixLabelValue(t *testing.T) {
	label := &platform.AXNode{ID: "caption", Role: "statictext", Label: "First caption", Checked: -1}
	root := windowTree(label)
	var unix, other mapper
	got := unix.updateUnix(root, nil, nil)
	if n := nodeWithID(t, got, unix.id(label.ID)); n.label != label.Label || n.value != label.Label {
		t.Fatalf("Unix label = %q, value = %q, want %q in both", n.label, n.value, label.Label)
	}
	if n := nodeWithID(t, other.update(root, nil), other.id(label.ID)); n.label != label.Label || n.value != "" {
		t.Fatalf("non-Unix label = %q, value = %q", n.label, n.value)
	}
	renamed := *label
	renamed.Label = "Updated caption"
	got = unix.updateUnix(windowTree(&renamed), nil, nil)
	if n := nodeWithID(t, got, unix.id(label.ID)); n.label != renamed.Label || n.value != renamed.Label {
		t.Fatalf("updated Unix label = %q, value = %q, want %q in both", n.label, n.value, renamed.Label)
	}
}

func TestWindowsLabelValue(t *testing.T) {
	label := &platform.AXNode{ID: "status", Role: "statictext", Label: "Clicks: 0", Checked: -1}
	text := &platform.AXNode{ID: "greeting", Role: "text", Label: "Packaged window", Checked: -1}
	root := windowTree(label, text)
	var win, mac mapper
	got := win.updateWindows(root, nil)
	if n := nodeWithID(t, got, win.id(label.ID)); n.role != roleLabel || n.label != label.Label || n.value != label.Label {
		t.Fatalf("Windows statictext = (role=%v label=%q value=%q), want roleLabel and %q in both", n.role, n.label, n.value, label.Label)
	}
	if n := nodeWithID(t, got, win.id(text.ID)); n.role != roleLabel || n.label != text.Label || n.value != text.Label {
		t.Fatalf("Windows text = (role=%v label=%q value=%q), want roleLabel and %q in both", n.role, n.label, n.value, text.Label)
	}
	// macOS default mapper.update must keep value empty on Role::Label (D1653).
	if n := nodeWithID(t, mac.update(root, nil), mac.id(label.ID)); n.label != label.Label || n.value != "" {
		t.Fatalf("macOS statictext label = %q, value = %q, want empty value", n.label, n.value)
	}
	updated := *label
	updated.Label = "Clicks: 1"
	got = win.updateWindows(windowTree(&updated, text), nil)
	if n := nodeWithID(t, got, win.id(label.ID)); n.label != updated.Label || n.value != updated.Label {
		t.Fatalf("updated Windows label = %q, value = %q, want %q in both", n.label, n.value, updated.Label)
	}
	cleared := *label
	cleared.Label = ""
	got = win.updateWindows(windowTree(&cleared, text), nil)
	if n := nodeWithID(t, got, win.id(label.ID)); n.label != "" || n.value != "" {
		t.Fatalf("cleared Windows label = %q, value = %q, want both empty", n.label, n.value)
	}
}

func TestRoles(t *testing.T) {
	cases := []struct {
		node       platform.AXNode
		collection role
		want       role
	}{
		{node: platform.AXNode{Role: "window"}, want: roleWindow},
		{node: platform.AXNode{Role: "button"}, want: roleButton},
		{node: platform.AXNode{Role: "checkbox"}, want: roleCheckBox},
		{node: platform.AXNode{Role: "switch"}, want: roleSwitch},
		{node: platform.AXNode{Role: "radio"}, want: roleRadioButton},
		{node: platform.AXNode{Role: "radiogroup"}, want: roleRadioGroup},
		{node: platform.AXNode{Role: "textfield"}, want: roleTextInput},
		{node: platform.AXNode{Role: "textfield", Multiline: true}, want: roleMultilineTextInput},
		{node: platform.AXNode{Role: "textfield", Secure: true}, want: rolePasswordInput},
		{node: platform.AXNode{Role: "combobox"}, want: roleComboBox},
		{node: platform.AXNode{Role: "combobox", Editable: true}, want: roleEditableComboBox},
		{node: platform.AXNode{Role: "statictext"}, want: roleLabel},
		{node: platform.AXNode{Role: "text"}, want: roleLabel},
		{node: platform.AXNode{Role: "heading"}, want: roleHeading},
		{node: platform.AXNode{Role: "document"}, want: roleDocument},
		{node: platform.AXNode{Role: "article"}, want: roleArticle},
		{node: platform.AXNode{Role: "paragraph"}, want: roleParagraph},
		{node: platform.AXNode{Role: "blockquote"}, want: roleBlockquote},
		{node: platform.AXNode{Role: "code"}, want: roleCode},
		{node: platform.AXNode{Role: "listitem"}, want: roleListItem},
		{node: platform.AXNode{Role: "listitem"}, collection: roleList, want: roleListItem},
		{node: platform.AXNode{Role: "listitem"}, collection: roleListBox, want: roleListItem},
		{node: platform.AXNode{Role: "row"}, collection: roleList, want: roleListItem},
		{node: platform.AXNode{Role: "row"}, collection: roleListBox, want: roleListBoxOption},
		{node: platform.AXNode{Role: "row"}, collection: roleTable, want: roleRow},
		{node: platform.AXNode{Role: "row"}, collection: roleTreeGrid, want: roleRow},
		{node: platform.AXNode{Role: "list"}, collection: roleTreeGrid, want: roleGenericContainer},
		{node: platform.AXNode{Role: "list"}, want: roleList},
		{node: platform.AXNode{Role: "list", Children: []*platform.AXNode{{Role: "listitem", Children: []*platform.AXNode{{Role: "button", Actions: []string{"press"}}}}}}, want: roleList},
		{node: platform.AXNode{Role: "list", Children: []*platform.AXNode{{Role: "listitem", Selected: true, Actions: []string{"press", "select"}}}}, want: roleList},
		{node: platform.AXNode{Role: "list", Children: []*platform.AXNode{{Role: "row", Actions: []string{"press"}}}}, want: roleListBox},
		{node: platform.AXNode{Role: "tree"}, want: roleTree},
		{node: platform.AXNode{Role: "treeitem"}, want: roleTreeItem},
		{node: platform.AXNode{Role: "table"}, want: roleTable},
		{node: platform.AXNode{Role: "treegrid"}, want: roleTreeGrid},
		{node: platform.AXNode{Role: "cell"}, want: roleCell},
		{node: platform.AXNode{Role: "columnheader"}, want: roleColumnHeader},
		{node: platform.AXNode{Role: "group"}, want: roleGenericContainer},
		{node: platform.AXNode{Role: "group", Label: "Name"}, want: roleGroup},
		{node: platform.AXNode{Role: "group", Count: new(2)}, want: roleGroup},
		{node: platform.AXNode{Role: "scrollarea"}, want: roleScrollView},
		{node: platform.AXNode{Role: "slider"}, want: roleSlider},
		{node: platform.AXNode{Role: "spinbutton"}, want: roleSpinButton},
		{node: platform.AXNode{Role: "progressbar"}, want: roleProgressIndicator},
		{node: platform.AXNode{Role: "image"}, want: roleImage},
		{node: platform.AXNode{Role: "link"}, want: roleLink},
		{node: platform.AXNode{Role: "tablist"}, want: roleTabList},
		{node: platform.AXNode{Role: "tab"}, want: roleTab},
		{node: platform.AXNode{Role: "tabpanel"}, want: roleTabPanel},
		{node: platform.AXNode{Role: "toolbar"}, want: roleToolbar},
		{node: platform.AXNode{Role: "separator"}, want: roleSplitter},
		{node: platform.AXNode{Role: "menu"}, want: roleMenu},
		{node: platform.AXNode{Role: "menuitem"}, want: roleMenuItem},
		{node: platform.AXNode{Role: "menuitemcheckbox"}, want: roleMenuItemCheckBox},
		{node: platform.AXNode{Role: "menuitemradio"}, want: roleMenuItemRadio},
		{node: platform.AXNode{Role: "menubar"}, want: roleMenuBar},
		{node: platform.AXNode{Role: "dialog"}, want: roleDialog},
		{node: platform.AXNode{Role: "alertdialog"}, want: roleAlertDialog},
		{node: platform.AXNode{Role: "alert"}, want: roleAlert},
		{node: platform.AXNode{Role: "status"}, want: roleStatus},
		{node: platform.AXNode{Role: "grid"}, want: roleGrid},
		{node: platform.AXNode{Role: "gridcell"}, want: roleGridCell},
		{node: platform.AXNode{Role: "searchbox"}, want: roleSearchInput},
		{node: platform.AXNode{Role: "colorwell"}, want: roleColorWell},
		{node: platform.AXNode{Role: "banner"}, want: roleBanner},
		{node: platform.AXNode{Role: "navigation"}, want: roleNavigation},
		{node: platform.AXNode{Role: "main"}, want: roleMain},
		{node: platform.AXNode{Role: "complementary"}, want: roleComplementary},
		{node: platform.AXNode{Role: "contentinfo"}, want: roleContentInfo},
		{node: platform.AXNode{Role: "search"}, want: roleSearch},
		{node: platform.AXNode{Role: "region"}, want: roleGenericContainer},
		{node: platform.AXNode{Role: "region", Count: new(2)}, want: roleGenericContainer},
		{node: platform.AXNode{Role: "region", Label: "Filters"}, want: roleRegion},
		{node: platform.AXNode{Role: "form"}, want: roleGenericContainer},
		{node: platform.AXNode{Role: "form", Count: new(2)}, want: roleGenericContainer},
		{node: platform.AXNode{Role: "form", Label: "Sign in"}, want: roleForm},
		{node: platform.AXNode{Role: "unknown"}, want: roleGenericContainer},
	}
	for _, tc := range cases {
		if got := nodeRole(&tc.node, tc.collection); got != tc.want {
			t.Errorf("nodeRole(%+v, %v) = %v, want %v", tc.node, tc.collection, got, tc.want)
		}
	}
}

func TestLandmarkABIEnumValues(t *testing.T) {
	// Pinned accesskit-c 0.23.2 include/accesskit.h (99023c87).
	for _, tc := range []struct {
		name string
		got  role
		want uint8
	}{
		{"banner", roleBanner, 49},
		{"complementary", roleComplementary, 58},
		{"contentinfo", roleContentInfo, 62},
		{"form", roleForm, 75},
		{"main", roleMain, 89},
		{"navigation", roleNavigation, 98},
		{"region", roleRegion, 103},
		{"search", roleSearch, 109},
	} {
		if uint8(tc.got) != tc.want {
			t.Errorf("%s ABI enum = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestLandmarkTreeUpdates(t *testing.T) {
	region := &platform.AXNode{ID: "reg", Role: "region", Checked: -1}
	form := &platform.AXNode{ID: "frm", Role: "form", Checked: -1}
	children := []*platform.AXNode{
		{ID: "ban", Role: "banner", Label: "Header", Checked: -1},
		{ID: "nav", Role: "navigation", Label: "Sidebar", Checked: -1},
		{ID: "main", Role: "main", Checked: -1},
		{ID: "comp", Role: "complementary", Label: "Inspector", Checked: -1},
		{ID: "info", Role: "contentinfo", Checked: -1},
		{ID: "srch", Role: "search", Label: "Find", Checked: -1},
		region,
		form,
	}
	var m mapper
	u := m.update(windowTree(children...), nil)
	for _, tc := range []struct {
		id   string
		want role
	}{
		{"ban", roleBanner},
		{"nav", roleNavigation},
		{"main", roleMain},
		{"comp", roleComplementary},
		{"info", roleContentInfo},
		{"srch", roleSearch},
		{"reg", roleGenericContainer},
		{"frm", roleGenericContainer},
	} {
		if got := nodeWithID(t, u, m.id(tc.id)).role; got != tc.want {
			t.Errorf("%s role = %d, want %d", tc.id, got, tc.want)
		}
	}

	// Adding labels promotes region and form to landmark roles in incremental updates.
	labeledRegion := *region
	labeledRegion.Label = "Results"
	labeledForm := *form
	labeledForm.Label = "Login"
	next := slices.Clone(children)
	next[6], next[7] = &labeledRegion, &labeledForm
	u = m.update(windowTree(next...), nil)
	if len(u.nodes) != 2 {
		t.Fatalf("expected 2 updated nodes, got %d: %+v", len(u.nodes), u.nodes)
	}
	if got := nodeWithID(t, u, m.id("reg")); got.role != roleRegion || got.label != "Results" {
		t.Fatalf("labeled region = %+v, want roleRegion/Results", got)
	}
	if got := nodeWithID(t, u, m.id("frm")); got.role != roleForm || got.label != "Login" {
		t.Fatalf("labeled form = %+v, want roleForm/Login", got)
	}
}

func TestVirtualTableRows(t *testing.T) {
	option := &platform.AXNode{ID: "option", Role: "row", Actions: []string{"press"}}
	menu := &platform.AXNode{ID: "menu", Role: "list", Children: []*platform.AXNode{option}}
	cell := &platform.AXNode{ID: "file", Role: "cell", Label: "cover.png", Children: []*platform.AXNode{menu}}
	row := &platform.AXNode{ID: "row", Role: "row", Selected: true, Children: []*platform.AXNode{cell}}
	rows := &platform.AXNode{ID: "rows", Role: "list", Children: []*platform.AXNode{row}}
	table := &platform.AXNode{ID: "files", Role: "table", Children: []*platform.AXNode{rows}}
	var m mapper
	update := m.update(windowTree(table), nil)
	rowID, rowsID := m.id("row"), m.id("rows")
	for _, step := range []struct {
		id    string
		role  role
		child string
	}{
		{"files", roleTable, "rows"}, {"rows", roleGenericContainer, "row"},
		{"row", roleRow, "file"}, {"file", roleCell, "menu"}, {"menu", roleListBox, "option"},
	} {
		n := nodeWithID(t, update, m.id(step.id))
		if n.role != step.role || !slices.Equal(n.children, []uint64{m.id(step.child)}) {
			t.Fatalf("%s: role %v, children %v", step.id, n.role, n.children)
		}
	}
	if n := nodeWithID(t, update, m.id("option")); n.role != roleListBoxOption {
		t.Fatalf("cell's independent list option has role %v", n.role)
	}
	// Reuse the very same list and row pointers in both collection contexts.
	for _, move := range []struct {
		parent    *platform.AXNode
		list, row role
	}{
		{rows, roleListBox, roleListBoxOption}, {table, roleGenericContainer, roleRow},
	} {
		update = m.update(windowTree(move.parent), nil)
		if l, r := nodeWithID(t, update, rowsID), nodeWithID(t, update, rowID); l.role != move.list || r.role != move.row {
			t.Fatalf("moved roles = %v/%v, want %v/%v", l.role, r.role, move.list, move.row)
		}
	}
}

func TestVirtualTableCoordinates(t *testing.T) {
	first := &platform.AXNode{ID: "first", Role: "cell"}
	second := &platform.AXNode{ID: "second", Role: "cell"}
	decoration := &platform.AXNode{ID: "extra", Role: "text"}
	count, index := 10000, 513
	tree := func(count, index int, cells ...*platform.AXNode) *platform.AXNode {
		row := &platform.AXNode{ID: "row", Role: "row", Index: &index, Children: cells}
		list := &platform.AXNode{Role: "list", Count: &count, Children: []*platform.AXNode{row}}
		layout := &platform.AXNode{Role: "group", Children: []*platform.AXNode{list}}
		return windowTree(&platform.AXNode{ID: "files", Role: "table", Children: []*platform.AXNode{layout}})
	}
	var m mapper
	check := func(u treeUpdate, key string, want *tableProperties) {
		t.Helper()
		got := nodeWithID(t, u, m.id(key))
		if !sameTable(got.table, want) {
			t.Fatalf("%s has incorrect table properties: %+v", key, got.table)
		}
	}
	u := m.update(tree(count, index, first, decoration, second), nil)
	check(u, "files", &tableProperties{rowCount: &count, columnCount: new(2)})
	check(u, "row", &tableProperties{rowIndex: &index})
	check(u, "first", &tableProperties{rowIndex: &index, columnIndex: new(0)})
	check(u, "second", &tableProperties{rowIndex: &index, columnIndex: new(1)})
	check(u, "extra", nil)

	// The cells are shared AXNodes. Their new ordinal alone must republish them.
	u = m.update(tree(42, 40, second, first), nil)
	check(u, "files", &tableProperties{rowCount: new(42), columnCount: new(2)})
	check(u, "row", &tableProperties{rowIndex: new(40)})
	check(u, "second", &tableProperties{rowIndex: new(40), columnIndex: new(0)})
	check(u, "first", &tableProperties{rowIndex: new(40), columnIndex: new(1)})

	u = m.update(tree(0, -1, first), nil)
	check(u, "files", &tableProperties{rowCount: new(0), columnCount: new(1)})
	check(u, "row", nil)
	check(u, "first", &tableProperties{columnIndex: new(0)})
	outside := &platform.AXNode{Role: "list", Children: []*platform.AXNode{{ID: "row", Role: "row", Index: new(1), Children: []*platform.AXNode{first}}}}
	u = m.update(windowTree(outside), nil)
	check(u, "row", nil)
	check(u, "first", nil)
}

func TestTableHeaderCoordinates(t *testing.T) {
	first := &platform.AXNode{ID: "first", Role: "columnheader"}
	second := &platform.AXNode{ID: "second", Role: "columnheader"}
	third := &platform.AXNode{ID: "third", Role: "columnheader"}
	shortHeader := &platform.AXNode{ID: "short", Role: "row", Children: []*platform.AXNode{first}}
	longHeader := &platform.AXNode{ID: "long", Role: "row", Children: []*platform.AXNode{second, third}}
	groupedHeader := &platform.AXNode{Role: "group", Children: []*platform.AXNode{longHeader}}
	visible := &platform.AXNode{ID: "visible", Role: "cell"}
	dataRow := &platform.AXNode{ID: "data", Role: "row", Index: new(500), Children: []*platform.AXNode{visible}}
	noIndexCell := &platform.AXNode{ID: "no-index-cell", Role: "cell"}
	noIndex := &platform.AXNode{ID: "no-index", Role: "row", Children: []*platform.AXNode{noIndexCell}}
	dataList := func(row *platform.AXNode) *platform.AXNode {
		return &platform.AXNode{ID: "rows", Role: "list", Count: new(10000), Children: []*platform.AXNode{row, noIndex}}
	}
	tree := func(children ...*platform.AXNode) *platform.AXNode {
		return windowTree(&platform.AXNode{ID: "table", Role: "table", Children: []*platform.AXNode{
			{Role: "group", Children: children},
		}})
	}
	var m mapper
	check := func(u treeUpdate, id string, want *tableProperties) {
		t.Helper()
		got := nodeWithID(t, u, m.id(id)).table
		if !sameTable(got, want) {
			t.Fatalf("%s has incorrect table properties: %+v", id, got)
		}
	}

	list := dataList(dataRow)
	u := m.update(tree(shortHeader, groupedHeader, list), nil)
	check(u, "table", &tableProperties{rowCount: new(10002), columnCount: new(2)})
	check(u, "short", &tableProperties{rowIndex: new(0)})
	check(u, "first", &tableProperties{rowIndex: new(0), columnIndex: new(0)})
	check(u, "long", &tableProperties{rowIndex: new(1)})
	check(u, "second", &tableProperties{rowIndex: new(1), columnIndex: new(0)})
	check(u, "third", &tableProperties{rowIndex: new(1), columnIndex: new(1)})
	check(u, "data", &tableProperties{rowIndex: new(502)})
	check(u, "visible", &tableProperties{rowIndex: new(502), columnIndex: new(0)})
	check(u, "no-index", nil)
	check(u, "no-index-cell", &tableProperties{columnIndex: new(0)})

	// Changing a leading header invalidates the logical positions of
	// shared subtrees even when the data list itself is unchanged.
	u = m.update(tree(groupedHeader, list), nil)
	check(u, "table", &tableProperties{rowCount: new(10001), columnCount: new(2)})
	check(u, "long", &tableProperties{rowIndex: new(0)})
	check(u, "second", &tableProperties{rowIndex: new(0), columnIndex: new(0)})
	check(u, "data", &tableProperties{rowIndex: new(501)})
	check(u, "visible", &tableProperties{rowIndex: new(501), columnIndex: new(0)})

	// Virtual scrolling changes the row's model index but keeps the
	// table's dimensions, header positions and cached cells.
	scrolled := *dataRow
	scrolled.Index = new(5000)
	u = m.update(tree(groupedHeader, dataList(&scrolled)), nil)
	check(u, "data", &tableProperties{rowIndex: new(5001)})
	check(u, "visible", &tableProperties{rowIndex: new(5001), columnIndex: new(0)})
	if len(u.nodes) != 2 {
		t.Fatalf("scrolling published %d nodes, want only changed row and cell", len(u.nodes))
	}
}

func TestTableColumnCountWithoutHeaders(t *testing.T) {
	row := func(id string, cells ...*platform.AXNode) *platform.AXNode {
		return &platform.AXNode{ID: id, Role: "row", Children: cells}
	}
	cell := func(id string) *platform.AXNode { return &platform.AXNode{ID: id, Role: "cell"} }
	list := &platform.AXNode{Role: "list", Count: new(50), Children: []*platform.AXNode{
		row("short", cell("first")),
		row("wide", cell("a"), &platform.AXNode{ID: "divider", Role: "separator"}, cell("b"), cell("c")),
	}}
	var m mapper
	u := m.update(windowTree(&platform.AXNode{ID: "table", Role: "table", Children: []*platform.AXNode{list}}), nil)
	table := nodeWithID(t, u, m.id("table"))
	if !sameTable(table.table, &tableProperties{rowCount: new(50), columnCount: new(3)}) {
		t.Fatalf("headerless table has incorrect dimensions: %+v", table.table)
	}
}

func TestTreeGridMapping(t *testing.T) {
	hName := &platform.AXNode{ID: "hname", Role: "columnheader", Label: "Name", ColumnIndex: new(0), SortDirection: "ascending"}
	hSize := &platform.AXNode{ID: "hsize", Role: "columnheader", Label: "Size", ColumnIndex: new(1)}
	header := &platform.AXNode{ID: "header", Role: "row", RowIndex: new(0), Children: []*platform.AXNode{hName, hSize}}
	c1 := &platform.AXNode{ID: "r1n", Role: "gridcell", Label: "docs", RowIndex: new(1), ColumnIndex: new(0)}
	c2 := &platform.AXNode{ID: "r1s", Role: "gridcell", Label: "10", RowIndex: new(1), ColumnIndex: new(1)}
	branch := &platform.AXNode{
		ID: "r1", Role: "row", Label: "docs", RowIndex: new(1), Index: new(0), Count: new(2),
		Level: 1, Expanded: new(true), Selected: true, Actions: []string{"select", "expand", "collapse"},
		Children: []*platform.AXNode{c1, c2},
	}
	leaf := &platform.AXNode{
		ID: "r2", Role: "row", Label: "readme", RowIndex: new(2), Index: new(0), Count: new(1),
		Level: 2, Actions: []string{"select"},
		Children: []*platform.AXNode{
			{ID: "r2n", Role: "gridcell", Label: "readme"},
			{ID: "r2s", Role: "gridcell", Label: "2"},
		},
	}
	rows := &platform.AXNode{ID: "rows", Role: "list", Count: new(2), Focused: true, Children: []*platform.AXNode{branch, leaf}}
	root := &platform.AXNode{
		ID: "tt", Role: "treegrid", Label: "Project",
		Children: []*platform.AXNode{{Role: "group", Children: []*platform.AXNode{header, rows}}},
	}
	var m mapper
	u := m.update(windowTree(root), nil)
	grid := nodeWithID(t, u, m.id("tt"))
	if grid.role != roleTreeGrid || !sameTable(grid.table, &tableProperties{rowCount: new(3), columnCount: new(2)}) {
		t.Fatalf("treegrid = %+v", grid)
	}
	mappedHeaderCol := nodeWithID(t, u, m.id("hname"))
	if mappedHeaderCol.sortDirection == nil || *mappedHeaderCol.sortDirection != sortDirectionAscending {
		t.Fatalf("hname sortDirection = %v, want ascending", mappedHeaderCol.sortDirection)
	}
	mappedRows := nodeWithID(t, u, m.id("rows"))
	if mappedRows.role != roleGenericContainer || mappedRows.activeDescendant != m.id("r1") {
		t.Fatalf("rows role=%v activeDescendant=%v, want generic container + r1", mappedRows.role, mappedRows.activeDescendant)
	}
	mappedBranch := nodeWithID(t, u, m.id("r1"))
	if mappedBranch.role != roleRow || mappedBranch.level != 1 || mappedBranch.expanded == nil || !*mappedBranch.expanded ||
		mappedBranch.selected == nil || !*mappedBranch.selected ||
		!sameOptional(mappedBranch.positionInSet, new(0)) || !sameOptional(mappedBranch.setSize, new(2)) ||
		!sameTable(mappedBranch.table, &tableProperties{rowIndex: new(1)}) {
		t.Fatalf("branch = %+v", mappedBranch)
	}
	for _, cellID := range []string{"r1n", "r1s", "r2n", "r2s"} {
		cell := nodeWithID(t, u, m.id(cellID))
		if cell.role != roleGridCell || cell.selected != nil {
			t.Fatalf("treegrid cell %s must not emit selected=false: %+v", cellID, cell)
		}
	}
	mappedLeafCell := nodeWithID(t, u, m.id("r2s"))
	if mappedLeafCell.role != roleGridCell || !sameTable(mappedLeafCell.table, &tableProperties{rowIndex: new(2), columnIndex: new(1)}) {
		t.Fatalf("r2s = %+v", mappedLeafCell)
	}
}

func TestCalendarAndNestedTreeGridCellSelection(t *testing.T) {
	// Calendar-style plain grid (GridView=false) keeps selected=false on unselected gridcells.
	calCell := &platform.AXNode{ID: "day1", Role: "gridcell", Label: "1"}
	calRow := &platform.AXNode{ID: "week1", Role: "row", Children: []*platform.AXNode{calCell}}
	calGrid := &platform.AXNode{ID: "cal", Role: "grid", Children: []*platform.AXNode{calRow}}

	// Nested TreeTable inside a GridView cell must clear outer gridView so its gridcells omit selected=false.
	innerCell := &platform.AXNode{ID: "inner-cell", Role: "gridcell", Label: "leaf"}
	innerRow := &platform.AXNode{ID: "inner-row", Role: "row", Children: []*platform.AXNode{innerCell}}
	innerRows := &platform.AXNode{ID: "inner-rows", Role: "list", Children: []*platform.AXNode{innerRow}}
	innerTG := &platform.AXNode{ID: "inner-tg", Role: "treegrid", Children: []*platform.AXNode{innerRows}}
	outerTile := &platform.AXNode{ID: "tile", Role: "gridcell", GridView: true, Children: []*platform.AXNode{innerTG}}
	outerRow := &platform.AXNode{ID: "outer-row", Role: "row", Children: []*platform.AXNode{outerTile}}
	outerGrid := &platform.AXNode{ID: "outer-grid", Role: "grid", GridView: true, Children: []*platform.AXNode{outerRow}}

	var m mapper
	u := m.update(windowTree(calGrid, outerGrid), nil)

	if got := nodeWithID(t, u, m.id("day1")); got.role != roleGridCell || got.selected == nil || *got.selected {
		t.Fatalf("calendar gridcell must publish selected=false, got %+v", got)
	}
	if got := nodeWithID(t, u, m.id("tile")); got.role != roleGridCell || got.selected == nil || *got.selected {
		t.Fatalf("outer GridView cell must publish selected=false, got %+v", got)
	}
	if got := nodeWithID(t, u, m.id("inner-cell")); got.role != roleGridCell || got.selected != nil {
		t.Fatalf("nested TreeTable gridcell must not inherit outer gridView selected=false, got %+v", got)
	}
}

func TestGridViewProperties(t *testing.T) {
	cell := &platform.AXNode{ID: "print", Role: "gridcell", GridView: true, Index: new(11),
		RowIndex: new(2), ColumnIndex: new(0), Selected: true, Focused: true,
		Actions: []string{"focus", "press"}}
	other := &platform.AXNode{ID: "other", Role: "gridcell", GridView: true, Index: new(12),
		RowIndex: new(2), ColumnIndex: new(1)}
	row := &platform.AXNode{Role: "row", RowIndex: new(2), Children: []*platform.AXNode{cell, other}}
	grid := &platform.AXNode{ID: "prints", Role: "grid", GridView: true, Multiselectable: true,
		Count: new(256), RowCount: new(32), ColumnCount: new(8), Children: []*platform.AXNode{row}}
	var m mapper
	root := windowTree(grid)
	result := m.update(root, nil)
	collection := nodeWithID(t, result, m.id("prints"))
	if collection.role != roleGrid || !collection.gridView || !collection.multiselectable ||
		!sameOptional(collection.setSize, grid.Count) ||
		!sameTable(collection.table, &tableProperties{rowCount: new(32), columnCount: new(8)}) {
		t.Fatalf("grid dimensions or selection mode lost: %+v", collection)
	}
	group := nodeWithID(t, result, collection.children[0])
	if group.role != roleRow || !group.gridView || group.positionInSet != nil ||
		!sameTable(group.table, &tableProperties{rowIndex: new(2)}) {
		t.Fatalf("anonymous row group lost its logical index: %+v", group)
	}
	got := nodeWithID(t, result, m.id("print"))
	if got.role != roleGridCell || !got.gridView || got.id != result.focus || got.selected == nil || !*got.selected ||
		got.positionInSet == nil || *got.positionInSet != 11 || !sameTable(got.table, &tableProperties{rowIndex: new(2), columnIndex: new(0)}) {
		t.Fatalf("grid cell coordinates, focus or selection lost: %+v", got)
	}
	if other := nodeWithID(t, result, m.id("other")); other.selected == nil || *other.selected {
		t.Fatalf("unselected grid cell must publish false: %+v", other)
	}
	if update := m.update(root, nil); update.focus != got.id || len(update.nodes) != 0 {
		t.Fatalf("unchanged grid coordinates republished: %+v", update)
	}

	next := *grid
	next.GridView, next.Multiselectable = false, false
	next.RowCount, next.ColumnCount = nil, nil
	result = m.update(windowTree(&next), nil)
	collection = nodeWithID(t, result, m.id("prints"))
	group = nodeWithID(t, result, group.id)
	if collection.gridView || group.gridView || collection.multiselectable || collection.table != nil {
		t.Fatalf("plain grid inherited collection traits or computed dimensions: %+v / %+v", collection, group)
	}
}

func TestExplicitCoordinatesOverrideTableInference(t *testing.T) {
	cell := &platform.AXNode{ID: "cell", Role: "cell", RowIndex: new(0), ColumnIndex: new(8)}
	row := &platform.AXNode{ID: "row", Role: "row", Index: new(15), RowIndex: new(7), Children: []*platform.AXNode{cell}}
	list := &platform.AXNode{Role: "list", Count: new(30), Children: []*platform.AXNode{row}}
	table := &platform.AXNode{ID: "table", Role: "table", RowCount: new(60), ColumnCount: new(10), Children: []*platform.AXNode{list}}
	var m mapper
	update := m.update(windowTree(table), nil)
	for _, tc := range []struct {
		id   string
		want *tableProperties
	}{
		{"table", &tableProperties{rowCount: new(60), columnCount: new(10)}},
		{"row", &tableProperties{rowIndex: new(7)}},
		{"cell", &tableProperties{rowIndex: new(0), columnIndex: new(8)}},
	} {
		if n := nodeWithID(t, update, m.id(tc.id)); !sameTable(n.table, tc.want) {
			t.Errorf("%s: explicit coordinates did not override table inference: %+v", tc.id, n)
		}
	}
}

func TestCollectionPressActions(t *testing.T) {
	var m mapper
	m.update(windowTree(
		&platform.AXNode{Role: "table", Children: []*platform.AXNode{
			{Role: "list", Children: []*platform.AXNode{
				{ID: "file", Role: "row", Actions: []string{"press"}},
				{ID: "disabled", Role: "row", Actions: []string{"press"}, Disabled: true},
			}},
		}},
		&platform.AXNode{Role: "grid", GridView: true, Children: []*platform.AXNode{
			{Role: "row", Children: []*platform.AXNode{
				{ID: "print", Role: "gridcell", GridView: true, Actions: []string{"press"}},
				{ID: "closed", Role: "gridcell", GridView: true},
			}},
		}},
	), nil)
	for _, id := range []string{"file", "print", "disabled", "closed"} {
		target := m.id(id)
		node := m.byID[target].node
		want := id == "file" || id == "print"
		op, ok := m.action(actionRequest{target: target, action: actionClick})
		if publish := slices.Contains(node.actions, actionClick); publish != want || ok != want ||
			ok && (op.id != id || op.name != "press") {
			t.Errorf("press %q: advertised Click %t, action %+v, accepted %t", id, publish, op, ok)
		}
	}
}

func TestCollectionClickSelection(t *testing.T) {
	for _, tc := range []struct {
		name, role string
		selected   bool
		multiple   bool
		want       string
	}{
		{"tree", "treeitem", false, true, "select"},
		{"multiple", "row", true, true, "deselect"},
		{"single", "row", true, false, ""},
		{"table", "row", false, false, "select"},
		{"grid", "gridcell", false, true, "select"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &platform.AXNode{ID: "item", Role: tc.role, Selected: tc.selected, Actions: []string{"press", "select"}}
			if tc.multiple {
				n.Actions = append(n.Actions, "deselect")
			}
			var m mapper
			m.update(windowTree(n), nil)
			op, ok := m.action(actionRequest{target: m.id(n.ID), action: actionClick})
			if ok != (tc.want != "") || ok && (op.id != n.ID || op.name != tc.want) {
				t.Fatalf("Click = (%+v, %t), want %q", op, ok, tc.want)
			}
		})
	}
}

func TestTableActiveDescendant(t *testing.T) {
	var m mapper
	row := func(id string, selected bool) *platform.AXNode {
		return &platform.AXNode{ID: id, Role: "row", Selected: selected, Actions: []string{"press"}}
	}
	a, b := row("a", true), row("b", false)
	check := func(parentRole string, focused bool, want string, rows ...*platform.AXNode) {
		t.Helper()
		list := &platform.AXNode{ID: "rows", Role: "list", Focused: focused, Children: rows}
		u := m.update(windowTree(&platform.AXNode{ID: "parent", Role: parentRole, Children: []*platform.AXNode{list}}), nil)
		id := m.id("rows")
		if focused && u.focus != id || !focused && u.focus == id {
			t.Fatalf("keyboard focus = %d, list = %d, focused = %t", u.focus, id, focused)
		}
		var target uint64
		if want != "" {
			target = m.id(want)
		}
		if got := m.byID[id].node.activeDescendant; got != target {
			t.Fatalf("active descendant = %d, want %d", got, target)
		}
	}
	check("table", true, "a", a, b)
	check("table", true, "b", row("a", false), row("b", true))
	check("table", true, "", a, row("b", true))
	check("table", true, "", row("a", false), b)
	check("table", true, "a", a, b)
	check("table", true, "", b) // the selected row scrolled out
	check("table", true, "a", a, b)
	check("table", false, "", a, b)
	check("group", true, "", a, b)
	check("tree", true, "", a, b)
}

func TestProperties(t *testing.T) {
	n := &platform.AXNode{
		Role: "spinbutton", Label: "Amount", Value: "12.5", Description: "Default",
		Placeholder: "Enter a number", Disabled: true, Busy: true, Modal: true, Required: true,
		Selected: true, Expanded: new(false), Checked: 2, Level: 2, Index: new(0), Count: new(4),
		Min: new(0.0), Max: new(18.0), Actions: []string{"set_value"},
	}
	d := describe(2, n, rect{}, collectionContext{})
	if d.label != n.Label || d.description != n.Description || d.placeholder != n.Placeholder || d.value != "" {
		t.Errorf("mapped strings: %+v", d)
	}
	if !d.disabled || !d.busy || !d.modal || !d.required || d.selected == nil || !*d.selected || d.expanded == nil || *d.expanded ||
		d.toggled == nil || *d.toggled != 2 || d.level != 2 || d.positionInSet == nil || *d.positionInSet != 0 || d.setSize == nil || *d.setSize != 4 {
		t.Errorf("mapped state: %+v", d)
	}
	if d.numericValue == nil || *d.numericValue != 12.5 || d.minNumericValue != n.Min || d.maxNumericValue != n.Max || len(d.actions) != 0 {
		t.Errorf("numeric value/actions: %+v", d)
	}
	if v := describe(2, &platform.AXNode{Role: "textfield", Value: "hello", Checked: -1}, rect{}, collectionContext{}); !v.readOnly || v.value != "hello" || v.toggled != nil {
		t.Errorf("read-only text properties: %+v", v)
	}
	if v := describe(2, &platform.AXNode{Role: "textfield", Value: "secret", Secure: true}, rect{}, collectionContext{}); v.value != "" {
		t.Fatal("disclosed password value")
	}
	locSpin := describe(2, &platform.AXNode{
		Role: "spinbutton", Value: "12.5", ValueText: "12,5", Min: new(0.0), Max: new(18.0),
		Actions: []string{"set_value", "increment", "decrement"},
	}, rect{}, collectionContext{})
	if locSpin.value != "12,5" || locSpin.numericValue == nil || *locSpin.numericValue != 12.5 {
		t.Fatalf("localized spinbutton lost numericValue or valueText: %+v", locSpin)
	}
}

func TestIncrementalTree(t *testing.T) {
	deep := &platform.AXNode{ID: "deep", Role: "button", W: 40, H: 40, Focused: true, Checked: -1}
	shared := &platform.AXNode{ID: "shared", Role: "group", W: 40, H: 40, Checked: -1, Children: []*platform.AXNode{deep}}
	content := &platform.AXNode{ID: "content", Role: "group", W: 40, H: 50, Checked: -1, Children: []*platform.AXNode{shared}}
	other := &platform.AXNode{ID: "other", Role: "text", Label: "old", Checked: -1, X: 30, Y: 30, W: 10, H: 10}
	web := &platform.AXNode{ID: "web", Role: "webview"}
	var m mapper
	tree := windowTree(content, other, web)
	first := m.updateSnapshot(tree, platform.AccessibleText{})
	focusID := m.id("deep")
	if first.root != rootID || first.focus != focusID || len(first.nodes) != 5 || m.byKey[nodeKey{id: "web"}] != nil {
		t.Fatalf("initial tree root=%d focus=%d nodes=%v", first.root, first.focus, first.nodes)
	}
	change := *other
	change.Label = "new"
	tree = windowTree(content, &change)
	second := m.updateSnapshot(tree, platform.AccessibleText{})
	if len(second.nodes) != 1 || second.nodes[0].id != m.id("other") || second.focus != focusID || second.root != 0 ||
		m.byKey[nodeKey{id: "deep"}].generation == m.generation {
		t.Fatalf("delta must skip shared descendants: %+v", second)
	}

	// A narrower ancestor changes the bounds of both shared descendants.
	clip := *content
	clip.X, clip.Y, clip.W, clip.H = 5, 6, 10, 11
	tree = windowTree(&clip, &change)
	delta := m.updateSnapshot(tree, platform.AccessibleText{})
	want := rect{5, 6, 15, 17}
	if got := nodeWithID(t, delta, focusID).bounds; got != want || len(delta.nodes) != 3 {
		t.Fatalf("ancestor clip got %+v, want %+v; changed count %d", got, want, len(delta.nodes))
	}
	clone := change
	same := m.updateSnapshot(windowTree(&clip, &clone), platform.AccessibleText{})
	if len(same.nodes) != 0 {
		t.Fatalf("equivalent copies changed wire output: %+v", same)
	}

	// Move a focused node to a different parent. It keeps its ID, and a
	// later removal retires the ID even if the branch was last shared.
	move := &platform.AXNode{ID: "moved", Role: "group", W: 50, H: 50, Children: []*platform.AXNode{deep}, Checked: -1}
	delta = m.updateSnapshot(windowTree(&clone, move), platform.AccessibleText{})
	if delta.focus != focusID || m.id("deep") != focusID || m.byKey[nodeKey{id: "shared"}] != nil {
		t.Fatalf("move lost focus or ID: %+v", delta)
	}
	delta = m.updateSnapshot(windowTree(), platform.AccessibleText{})
	if delta.focus != rootID || len(delta.nodes) != 1 || len(m.byID) != 1 {
		t.Fatalf("removal published retired nodes or retained IDs: %+v", delta)
	}
	m.updateSnapshot(windowTree(deep), platform.AccessibleText{})
	if m.id("deep") <= focusID {
		t.Fatal("reused a retired ID")
	}

	anonymous := &platform.AXNode{Role: "text", Label: "anonymous", Checked: -1}
	explicit := &platform.AXNode{ID: "/#0", Role: "text", Label: "explicit", Checked: -1}
	delta = m.updateSnapshot(windowTree(anonymous, explicit), platform.AccessibleText{})
	top := nodeWithID(t, delta, rootID).children
	if len(top) != 2 || top[0] == top[1] {
		t.Fatalf("ID collision: %v", top)
	}
}

func TestActions(t *testing.T) {
	toggle := &platform.AXNode{ID: "check", Role: "checkbox", Checked: 0, Actions: []string{"press", "toggle", "focus"}}
	tree := &platform.AXNode{ID: "tree", Role: "treeitem", Checked: -1, Expanded: new(false), Actions: []string{"press", "expand", "collapse"}}
	rangeControl := &platform.AXNode{ID: "range", Role: "slider", Actions: []string{"increment", "decrement", "set_value"}}
	disabled := &platform.AXNode{ID: "disabled", Role: "button", Disabled: true, Actions: []string{"press"}}
	var m mapper
	m.updateSnapshot(windowTree(toggle, tree, rangeControl, disabled), platform.AccessibleText{})
	cases := []struct {
		id          string
		a           action
		num         *float64
		name, value string
	}{
		{"check", actionClick, nil, "toggle", ""},
		{"check", actionFocus, nil, "focus", ""},
		{"check", actionExpand, nil, "", ""},
		{"tree", actionClick, nil, "press", ""},
		{"tree", actionExpand, nil, "expand", ""},
		{"tree", actionCollapse, nil, "", ""},
		{"range", actionIncrement, nil, "increment", ""},
		{"range", actionDecrement, nil, "decrement", ""},
		{"range", actionSetValue, new(0.125), "set_value", "0.125"},
		{"disabled", actionClick, nil, "", ""},
	}
	for _, tc := range cases {
		op, ok := m.action(actionRequest{target: m.id(tc.id), action: tc.a, numeric: tc.num})
		if ok != (tc.name != "") || ok && (op.name != tc.name || op.id != tc.id || op.value != tc.value) {
			t.Errorf("%s/%d: (%+v, %t), want %s %q", tc.id, tc.a, op, ok, tc.name, tc.value)
		}
	}
}

func editField(id string, multiline bool) *platform.AXNode {
	return &platform.AXNode{ID: id, Role: "textfield", Focused: true, Multiline: multiline, W: 100, H: 100,
		Checked: -1, Actions: []string{"focus", "set_value"}}
}

func TestSearchBoxEditor(t *testing.T) {
	var m mapper
	search := editField("search", false)
	search.Role, search.Value = "searchbox", "Paris"
	search.Children = []*platform.AXNode{{ID: "clear", Role: "button", Actions: []string{"press"}}}
	list := &platform.AXNode{ID: "suggestions", Role: "list", Children: []*platform.AXNode{
		{ID: "suggestion", Role: "row", Label: "Paris", Selected: true, Actions: []string{"press"}},
	}}
	// The snapshot includes composed text that is not yet in the semantic value.
	snapshot := platform.AccessibleText{ID: "search", Text: "Pa你", Anchor: 2, Caret: 5,
		Lines: []platform.TextLine{{End: 5, Clusters: []int{1, 1, 3}, WordStarts: []int{0}}}}
	update := m.update(windowTree(search, list), func(id string) (platform.AccessibleText, bool) {
		if id != search.ID {
			t.Fatalf("requested text snapshot for %s", id)
		}
		return snapshot, true
	})
	id := m.id("search")
	editor := nodeWithID(t, update, id)
	if editor.role != roleSearchInput || editor.value != snapshot.Text || editor.selection == nil ||
		len(editor.children) != 2 || editor.children[0] != m.id("clear") ||
		!slices.Contains(editor.actions, actionSetTextSelection) ||
		!slices.Contains(editor.actions, actionReplaceSelectedText) ||
		!slices.Contains(editor.actions, actionSetValue) {
		t.Fatalf("search snapshot, clear button or editing actions missing: %+v", editor)
	}
	run := nodeWithID(t, update, editor.children[1])
	if run.role != roleTextRun || run.value != snapshot.Text || !slices.Equal(run.text.lengths, []uint8{1, 1, 3}) {
		t.Fatalf("search text run: %+v", run)
	}
	op, ok := m.action(actionRequest{target: id, action: actionSetTextSelection, selection: editor.selection})
	if !ok || op.name != "select_text" || op.anchor != 2 || op.caret != 5 || op.text != snapshot.Text {
		t.Fatalf("search selection action: %+v (%t)", op, ok)
	}
	op, ok = m.action(actionRequest{target: id, action: actionSetValue, value: "Lima"})
	if !ok || op.name != "set_value" || op.value != "Lima" {
		t.Fatalf("focused search value action: %+v (%t)", op, ok)
	}
	popup, option := nodeWithID(t, update, m.id("suggestions")), nodeWithID(t, update, m.id("suggestion"))
	if popup.role != roleListBox || option.role != roleListBoxOption || option.selected == nil || !*option.selected ||
		!slices.Contains(option.actions, actionClick) {
		t.Fatalf("search suggestions differ from editable combobox: %+v / %+v", popup, option)
	}

	unfocused := *search
	unfocused.Focused = false
	update = m.updateSnapshot(windowTree(&unfocused), snapshot)
	editor = nodeWithID(t, update, id)
	if editor.selection != nil || len(editor.children) != 1 || slices.Contains(editor.actions, actionSetValue) {
		t.Fatalf("unfocused search retained editing actions or runs: %+v", editor)
	}
	if _, ok := m.action(actionRequest{target: id, action: actionSetValue}); ok {
		t.Fatal("unfocused search accepted a write")
	}

	combo := *search
	combo.Role, combo.Editable = "combobox", true
	update = m.update(windowTree(&combo), func(string) (platform.AccessibleText, bool) {
		t.Fatal("editable combobox requested a text snapshot")
		return platform.AccessibleText{}, false
	})
	if n := nodeWithID(t, update, id); n.role != roleEditableComboBox || n.selection != nil ||
		len(n.children) != 1 || !slices.Contains(n.actions, actionSetValue) {
		t.Fatalf("editable combobox exposure changed: %+v", n)
	}
}

func TestTextSelectionTiming(t *testing.T) {
	var m mapper
	a := editField("a", false)
	b := editField("b", false)
	text := platform.AccessibleText{
		ID: "a", Text: "four", Anchor: 1, Caret: 1,
		Lines: []platform.TextLine{{End: 4, Clusters: []int{1, 1, 1, 1}}},
	}
	b.Focused = false
	root := windowTree(a, b)
	update := m.updateSnapshot(root, text)
	aID := m.id("a")
	aNode := nodeWithID(t, update, aID)
	if aNode.selection == nil || aNode.selection.focus.index != 1 || update.focus != aID {
		t.Fatal("initial selection or focus missing")
	}
	text.Selecting, text.Caret = true, 3
	if update = m.updateSnapshot(root, text); len(update.nodes) != 0 {
		t.Fatalf("character drag changed the pushed selection: %+v", update)
	}
	text.Selecting = false // release; keyboard and word/paragraph drags also push
	update = m.updateSnapshot(root, text)
	if n := nodeWithID(t, update, aID); n.selection.focus.index != 3 || len(update.nodes) != 1 {
		t.Fatalf("selection-only update %+v", update)
	}
	text.Anchor, text.Caret = 4, 0
	update = m.updateSnapshot(root, text)
	reversed := nodeWithID(t, update, aID).selection
	if reversed.anchor.index != 4 || reversed.focus.index != 0 {
		t.Fatalf("direction lost: %+v", reversed)
	}
	nextA, nextB := *a, *b
	nextA.Focused, nextB.Focused = false, true
	root = windowTree(&nextA, &nextB)
	text.ID, text.Selecting = "b", true
	update = m.updateSnapshot(root, text)
	bID := m.id("b")
	if n := nodeWithID(t, update, aID); len(n.children) != 0 || n.selection != nil {
		t.Fatalf("old editor kept text runs or selection: %+v", n)
	}
	if n := nodeWithID(t, update, bID); n.selection != nil || update.focus != bID {
		t.Fatalf("cross-field drag did not publish focus independently: %+v", update)
	}
	text.Selecting = false
	update = m.updateSnapshot(root, text)
	n := nodeWithID(t, update, bID)
	if n.selection == nil || n.selection.anchor.index != 4 || n.selection.focus.index != 0 {
		t.Fatalf("cross-field release did not publish the selection: %+v", n)
	}

	op, ok := m.action(actionRequest{target: bID, action: actionSetTextSelection, selection: n.selection})
	if !ok || op.name != "select_text" || op.id != "b" || op.anchor != 4 || op.caret != 0 {
		t.Fatalf("selection action = %+v, %t", op, ok)
	}
	if _, ok := m.action(actionRequest{target: aID, action: actionSetValue}); ok {
		t.Fatal("unfocused editor accepted write")
	}
	if op, ok := m.action(actionRequest{target: bID, action: actionReplaceSelectedText, value: "new"}); !ok || op.name != "replace_text" || op.value != "new" {
		t.Fatalf("replace text = %+v, %t", op, ok)
	}
	readOnly := nextB
	readOnly.Actions = []string{"focus"}
	update = m.updateSnapshot(windowTree(&nextA, &readOnly), text)
	n = nodeWithID(t, update, bID)
	if !n.readOnly || len(n.children) == 0 || slices.Contains(n.actions, actionSetTextSelection) {
		t.Fatalf("read-only text cannot be read, or can be written: %+v", n)
	}
	if _, ok := m.action(actionRequest{target: bID, action: actionSetTextSelection, selection: n.selection}); ok {
		t.Fatal("read-only editor accepted a write")
	}
}

func TestTextRuns(t *testing.T) {
	const hebrew = "שָׁ"
	const emoji = "👩‍💻"
	value := hebrew + emoji + "\n\n" + strings.Repeat("x", 254) + "世\n"
	text := platform.AccessibleText{ID: "notes", Text: value, Anchor: len(hebrew) + len(emoji), Caret: len(value)}
	firstEnd := len(hebrew) + len(emoji) + 1
	long := make([]int, 256)
	for i := range long {
		long[i] = 1
	}
	long[254] = len("世")
	text.Lines = []platform.TextLine{
		{End: firstEnd, X: 10, Y: 5, Width: 20, Height: 10, RightToLeft: true,
			Clusters: []int{len(hebrew), len(emoji), 1}, WordStarts: []int{0}, ClusterX: []float32{24, 14, 14}, ClusterWidth: []float32{6, 10, 0}},
		{Start: firstEnd, End: firstEnd + 1, Clusters: []int{1}},
		{Start: firstEnd + 1, End: len(value), Clusters: long, WordStarts: []int{0, 254}},
		{Start: len(value), End: len(value)}, // the visual line beyond the last LF
	}
	var m mapper
	notes := editField("notes", true)
	update := m.updateSnapshot(windowTree(notes), text)
	editor := nodeWithID(t, update, m.id("notes"))
	if len(editor.children) != 4 {
		t.Fatalf("want RTL, blank (LF), two long-line runs; got %v", editor.children)
	}
	rtl := nodeWithID(t, update, editor.children[0])
	if rtl.value != value[:firstEnd] || !rtl.text.rightToLeft ||
		!slices.Equal(rtl.text.lengths, []uint8{uint8(len(hebrew)), uint8(len(emoji)), 1}) ||
		!slices.Equal(rtl.text.positions, []float32{0, 6, 16}) ||
		!slices.Equal(rtl.text.words, []uint8{0}) {
		t.Fatalf("RTL run %#v, properties %#v", rtl, rtl.text)
	}
	blank := nodeWithID(t, update, editor.children[1])
	if blank.value != "\n" || !slices.Equal(blank.text.lengths, []uint8{1}) {
		t.Fatalf("blank line lost its hard newline: %+v", blank)
	}
	l, r := nodeWithID(t, update, editor.children[2]), nodeWithID(t, update, editor.children[3])
	if len(l.text.lengths) != 255 || l.text.next != r.id || r.text.previous != l.id || r.value != "\n" || l.value+r.value != value[firstEnd+1:] {
		t.Fatalf("invalid split: %v %v", l.text, r.text)
	}
	if editor.selection.anchor != (textPosition{rtl.id, 2}) || editor.selection.focus != (textPosition{r.id, 1}) {
		t.Fatalf("positions at LF and trailing LF: %+v", editor.selection)
	}
	for _, offset := range []int{0, len(hebrew), firstEnd, firstEnd + 1, firstEnd + 255, len(value) - 1, len(value)} {
		p := m.editor.position(offset)
		if got, ok := m.editor.offset(p); !ok || got != offset {
			t.Errorf("offset %d -> %+v -> %d, %t", offset, p, got, ok)
		}
	}
	if _, ok := m.editor.offset(textPosition{r.id, 2}); ok {
		t.Fatal("accepted a position past the run")
	}
}

func TestEmptyLongAndSecureText(t *testing.T) {
	var m mapper
	f := editField("f", false)
	text := platform.AccessibleText{ID: "f"}
	u := m.updateSnapshot(windowTree(f), text)
	n := nodeWithID(t, u, m.id("f"))
	if len(n.children) != 1 || nodeWithID(t, u, n.children[0]).value != "" || n.selection == nil || n.selection.focus.index != 0 {
		t.Fatalf("empty field has no valid caret: %+v", n)
	}

	value := "a" + strings.Repeat("\u0301", 140)
	text.Text, text.Caret = value, len(value)
	text.Lines = []platform.TextLine{{End: len(value), Clusters: []int{len(value)}, WordStarts: []int{0}}}
	u = m.updateSnapshot(windowTree(f), text)
	n = nodeWithID(t, u, m.id("f"))
	r := nodeWithID(t, u, n.children[0])
	if r.value != value || !slices.Equal(r.text.lengths, []uint8{255, 26}) || n.selection.focus.index != 2 {
		t.Fatalf("oversized grapheme was not split at rune boundaries: %+v, %+v", r.text, n.selection)
	}

	// Switching an editor to secure while preserving its semantic ID must
	// drop the previously published clear-text runs.
	s := *f
	s.Secure, s.Value = true, value
	u = m.updateSnapshot(windowTree(&s), text)
	n = nodeWithID(t, u, m.id("f"))
	masked := nodeWithID(t, u, n.children[0])
	if n.value != "" || masked.value != passwordBullet || !slices.Equal(masked.text.lengths, []uint8{3}) || n.selection.focus.index != 1 {
		t.Fatalf("password was not masked by grapheme: %+v %+v", n, masked)
	}
	if got, ok := m.editor.offset(n.selection.focus); !ok || got != len(value) {
		t.Fatalf("masked caret offset %d, %t", got, ok)
	}
	if _, ok := m.action(actionRequest{target: n.id, action: actionSetValue, value: "new"}); ok {
		t.Fatal("password accepted set_value")
	}

	text.Text, text.Lines = "\xff", []platform.TextLine{{End: 1, Clusters: []int{1}}}
	u = m.updateSnapshot(windowTree(&s), text)
	if n := nodeWithID(t, u, m.id("f")); len(n.children) != 0 || n.selection != nil {
		t.Fatalf("invalid UTF-8 reached the run layer: %+v", n)
	}
}

func BenchmarkMapTextArea5000(b *testing.B) {
	makeText := func(inserted string) platform.AccessibleText {
		const lines = 5000
		var out platform.AccessibleText
		out.ID = "notes"
		out.Lines = make([]platform.TextLine, 0, lines)
		var value strings.Builder
		for i := range lines {
			line := "line " + strconv.Itoa(i) + " notes"
			lastWord := len(line) - len("notes")
			if i == lines/2 {
				line += inserted
				out.Anchor = value.Len() + len(line)
			}
			clusters := make([]int, len(line)+1)
			for j := range clusters {
				clusters[j] = 1
			}
			out.Lines = append(out.Lines, platform.TextLine{
				Start: value.Len(), End: value.Len() + len(clusters), Y: float32(i) * 20, Width: 80, Height: 20,
				Clusters: clusters, WordStarts: []int{0, 5, lastWord},
			})
			value.WriteString(line)
			value.WriteByte('\n')
		}
		out.Text, out.Caret = value.String(), out.Anchor
		return out
	}
	states := []platform.AccessibleText{makeText(""), makeText("x")}
	roots := make([]*platform.AXNode, len(states))
	for i, s := range states {
		field := editField("notes", true)
		field.Value = s.Text
		roots[i] = windowTree(field)
	}
	var m mapper
	m.updateSnapshot(roots[0], states[0])
	b.ReportAllocs()
	i := 1
	for b.Loop() {
		update := m.updateSnapshot(roots[i], states[i])
		if len(update.nodes) != 2 {
			b.Fatalf("keypress sent %d nodes, want editor and one run", len(update.nodes))
		}
		i ^= 1
	}
}

func TestLiveChangesPublish(t *testing.T) {
	title := &platform.AXNode{ID: "month", Role: "heading", Label: "November 2026"}
	var m mapper
	initial := m.update(windowTree(title), nil)
	id := m.id(title.ID)
	if got := nodeWithID(t, initial, id); got.live != nil {
		t.Fatalf("initial title live = %v, want nil (unset)", got.live)
	}
	updated := *title
	updated.Live = "polite"
	if got := nodeWithID(t, m.update(windowTree(&updated), nil), id); got.live == nil || *got.live != livePolite {
		t.Fatalf("changed title live = %v, want polite", got.live)
	}
	if got := m.update(windowTree(&updated), nil); len(got.nodes) != 0 {
		t.Fatalf("unchanged title published %d nodes", len(got.nodes))
	}
	assertive := *title
	assertive.Live = "assertive"
	if got := nodeWithID(t, m.update(windowTree(&assertive), nil), id); got.live == nil || *got.live != liveAssertive {
		t.Fatalf("assertive title live = %v, want assertive", got.live)
	}
	explicitOff := *title
	explicitOff.Live = "off"
	if got := nodeWithID(t, m.update(windowTree(&explicitOff), nil), id); got.live == nil || *got.live != liveOff {
		t.Fatalf("explicit off title live = %v, want off", got.live)
	}
	if got := nodeWithID(t, m.update(windowTree(title), nil), id); got.live != nil {
		t.Fatalf("cleared title live = %v, want nil (unset)", got.live)
	}
}

func TestBusyChangesPublish(t *testing.T) {
	btn := &platform.AXNode{ID: "save", Role: "button", Label: "Save", Checked: -1}
	var m mapper
	initial := m.update(windowTree(btn), nil)
	id := m.id(btn.ID)
	if got := nodeWithID(t, initial, id); got.busy {
		t.Fatalf("initial button busy = %v, want false", got.busy)
	}
	busy := *btn
	busy.Busy = true
	if got := nodeWithID(t, m.update(windowTree(&busy), nil), id); !got.busy {
		t.Fatalf("updated button busy = %v, want true", got.busy)
	}
	if got := m.update(windowTree(&busy), nil); len(got.nodes) != 0 {
		t.Fatalf("unchanged busy button published %d nodes", len(got.nodes))
	}
	if got := nodeWithID(t, m.update(windowTree(btn), nil), id); got.busy {
		t.Fatalf("cleared button busy = %v, want false", got.busy)
	}
}

func TestInvalidAndOrientationChangesPublish(t *testing.T) {
	field := &platform.AXNode{ID: "field", Role: "textfield", Label: "Name"}
	split := &platform.AXNode{ID: "split", Role: "separator", Label: "Pane"}
	var m mapper
	initUpdate := m.update(windowTree(field, split), nil)
	fieldID, splitID := m.id(field.ID), m.id(split.ID)
	if got := nodeWithID(t, initUpdate, fieldID); got.invalid {
		t.Fatal("initial field is invalid")
	}
	if got := nodeWithID(t, initUpdate, splitID); got.orientation != nil {
		t.Fatalf("initial split orientation = %v, want nil", *got.orientation)
	}

	fieldInvalid := *field
	fieldInvalid.Invalid = true
	splitVert := *split
	splitVert.Orientation = "vertical"
	next := m.update(windowTree(&fieldInvalid, &splitVert), nil)
	if got := nodeWithID(t, next, fieldID); !got.invalid {
		t.Fatal("invalid field did not publish")
	}
	if got := nodeWithID(t, next, splitID); got.orientation == nil || *got.orientation != orientationVertical {
		t.Fatalf("vertical split orientation = %v, want vertical", got.orientation)
	}
	if got := m.update(windowTree(&fieldInvalid, &splitVert), nil); len(got.nodes) != 0 {
		t.Fatalf("unchanged nodes published %d nodes", len(got.nodes))
	}

	splitHoriz := *split
	splitHoriz.Orientation = "horizontal"
	flipped := m.update(windowTree(field, &splitHoriz), nil)
	if got := nodeWithID(t, flipped, fieldID); got.invalid {
		t.Fatal("clearing invalid did not publish")
	}
	if got := nodeWithID(t, flipped, splitID); got.orientation == nil || *got.orientation != orientationHorizontal {
		t.Fatalf("horizontal split orientation = %v, want horizontal", got.orientation)
	}
}

func TestValueText(t *testing.T) {
	for _, tc := range []struct {
		name, role, value, valueText, wantText string
		secure                                 bool
		wantNumber                             *float64
	}{
		{name: "number alone", role: "spinbutton", value: "11", wantNumber: new(11.0)},
		{name: "localized number", role: "spinbutton", value: "11", valueText: "十一月", wantText: "十一月", wantNumber: new(11.0)},
		{name: "empty segment", role: "spinbutton", valueText: "Empty", wantText: "Empty"},
		{name: "text fallback", role: "textfield", value: "2026-11-01", wantText: "2026-11-01"},
		{name: "localized text", role: "textfield", value: "2026-11-01", valueText: "2026年11月1日", wantText: "2026年11月1日"},
		{name: "secure text", role: "textfield", value: "secret", valueText: "secret", secure: true},
		{name: "secure number", role: "spinbutton", value: "11", valueText: "secret", secure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := describe(2, &platform.AXNode{Role: tc.role, Value: tc.value, ValueText: tc.valueText, Secure: tc.secure}, rect{}, collectionContext{})
			if got.value != tc.wantText || !sameOptional(got.numericValue, tc.wantNumber) {
				t.Fatalf("mapped value text %q and numeric value %v, want text %q and number %v",
					got.value, got.numericValue, tc.wantText, tc.wantNumber)
			}
		})
	}
}

func TestHasPopup(t *testing.T) {
	for _, tc := range []struct {
		role, property string
		wantRole       role
		wantPopup      popupKind
	}{
		{"button", "menu", roleButton, popupMenu},
		{"statictext", "menu", roleLabel, popupMenu},
		{"combobox", "listbox", roleComboBox, popupListbox},
		{"button", "dialog", roleButton, popupDialog},
	} {
		t.Run(tc.role+"/"+tc.property, func(t *testing.T) {
			var m mapper
			source := platform.AXNode{ID: "trigger", Role: tc.role, W: 40, H: 40, Checked: -1}
			initial := m.updateSnapshot(windowTree(&source), platform.AccessibleText{})
			id := m.id(source.ID)
			if got := nodeWithID(t, initial, id); got.hasPopup != nil {
				t.Fatalf("default has_popup: %v, want absent", *got.hasPopup)
			}
			changed := source
			changed.HasPopup = tc.property
			next := m.updateSnapshot(windowTree(&changed), platform.AccessibleText{})
			if got := nodeWithID(t, next, id); got.role != tc.wantRole || got.hasPopup == nil || *got.hasPopup != tc.wantPopup {
				t.Fatalf("mapped role/has_popup: %+v, want role %d and popup %d", got, tc.wantRole, tc.wantPopup)
			}
			removed := m.updateSnapshot(windowTree(&source), platform.AccessibleText{})
			if got := nodeWithID(t, removed, id); got.hasPopup != nil {
				t.Fatalf("removed has_popup still present: %v", *got.hasPopup)
			}
		})
	}
}

func TestMenuItemKinds(t *testing.T) {
	plain := &platform.AXNode{ID: "menu/plain", Role: "menuitem", Label: "Plain", Checked: -1}
	boxOff := &platform.AXNode{ID: "menu/box-off", Role: "menuitemcheckbox", Label: "Wrap", Checked: 0}
	boxOn := &platform.AXNode{ID: "menu/box-on", Role: "menuitemcheckbox", Label: "Line Numbers", Checked: 1}
	radioOff := &platform.AXNode{ID: "menu/grp/a", Role: "menuitemradio", Label: "All", Checked: 0, Index: new(0)}
	radioOn := &platform.AXNode{ID: "menu/grp/b", Role: "menuitemradio", Label: "Active", Checked: 1, Index: new(1)}
	group := &platform.AXNode{ID: "menu/grp", Role: "group", Checked: -1, Count: new(2), Children: []*platform.AXNode{radioOff, radioOn}}
	menu := &platform.AXNode{ID: "menu", Role: "menu", Checked: -1, Children: []*platform.AXNode{plain, boxOff, boxOn, group}}

	var m mapper
	u := m.update(windowTree(menu), nil)
	if n := nodeWithID(t, u, m.id(plain.ID)); n.role != roleMenuItem || n.toggled != nil {
		t.Fatalf("plain = %+v", n)
	}
	if n := nodeWithID(t, u, m.id(boxOff.ID)); n.role != roleMenuItemCheckBox || n.toggled == nil || *n.toggled != 0 {
		t.Fatalf("boxOff = %+v", n)
	}
	if n := nodeWithID(t, u, m.id(boxOn.ID)); n.role != roleMenuItemCheckBox || n.toggled == nil || *n.toggled != 1 {
		t.Fatalf("boxOn = %+v", n)
	}
	if n := nodeWithID(t, u, m.id(group.ID)); n.role != roleGroup || n.setSize == nil || *n.setSize != 2 {
		t.Fatalf("group = %+v", n)
	}
	if n := nodeWithID(t, u, m.id(radioOff.ID)); n.role != roleMenuItemRadio || n.toggled == nil || *n.toggled != 0 || n.positionInSet == nil || *n.positionInSet != 0 {
		t.Fatalf("radioOff = %+v", n)
	}
	if n := nodeWithID(t, u, m.id(radioOn.ID)); n.role != roleMenuItemRadio || n.toggled == nil || *n.toggled != 1 || n.positionInSet == nil || *n.positionInSet != 1 {
		t.Fatalf("radioOn = %+v", n)
	}
}

func TestListWithSectionHeaders(t *testing.T) {
	for _, selectable := range []bool{true, false} {
		name := "readonly"
		wantListRole, wantRowRole := roleList, roleListItem
		var actions []string
		if selectable {
			name = "selectable"
			wantListRole, wantRowRole = roleListBox, roleListBoxOption
			actions = []string{"select"}
		}
		t.Run(name, func(t *testing.T) {
			h1 := &platform.AXNode{ID: "list/h1", Role: "heading", Label: "Group A", Checked: -1}
			r1 := &platform.AXNode{ID: "list/a1", Role: "row", Label: "Alpha", Index: new(0), Selected: selectable, Checked: -1, Actions: actions}
			h2 := &platform.AXNode{ID: "list/h2", Role: "heading", Label: "Group B", Checked: -1}
			r2 := &platform.AXNode{ID: "list/b1", Role: "row", Label: "Beta", Index: new(1), Checked: -1, Actions: actions}
			list := &platform.AXNode{
				ID: "list", Role: "list", Count: new(2), Focused: selectable, Checked: -1,
				Children: []*platform.AXNode{h1, r1, h2, r2},
			}
			var m mapper
			u := m.update(windowTree(list), nil)
			mappedList := nodeWithID(t, u, m.id("list"))
			if mappedList.role != wantListRole || mappedList.setSize == nil || *mappedList.setSize != 2 {
				t.Fatalf("mapped list = %+v", mappedList)
			}
			for _, hid := range []string{"list/h1", "list/h2"} {
				mh := nodeWithID(t, u, m.id(hid))
				if mh.role != roleHeading || mh.positionInSet != nil || mh.selected != nil || mh.level != 0 || len(mh.actions) != 0 {
					t.Fatalf("mapped heading %s = %+v", hid, mh)
				}
			}
			for i, rid := range []string{"list/a1", "list/b1"} {
				mr := nodeWithID(t, u, m.id(rid))
				if mr.role != wantRowRole || mr.positionInSet == nil || *mr.positionInSet != i {
					t.Fatalf("mapped row %s = %+v, want role=%d pos=%d", rid, mr, wantRowRole, i)
				}
				if selectable {
					if mr.selected == nil || *mr.selected != (i == 0) {
						t.Fatalf("mapped selectable row %s selected = %v, want %v", rid, mr.selected, i == 0)
					}
				} else if mr.selected != nil {
					t.Fatalf("mapped readonly row %s unexpected selected = %v", rid, *mr.selected)
				}
			}
		})
	}
}

func TestInfoBarRoles(t *testing.T) {
	statusBar := &platform.AXNode{
		ID: "info", Role: "status", Label: "Update", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "info/action", Role: "button", Label: "Install", Checked: -1, Actions: []string{"press"}},
		},
	}
	alertBar := &platform.AXNode{
		ID: "err", Role: "alert", Label: "Sync failed", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "err/close", Role: "button", Label: "Dismiss", Checked: -1, Actions: []string{"press"}},
		},
	}
	var m mapper
	u := m.update(windowTree(statusBar, alertBar), nil)
	if n := nodeWithID(t, u, m.id(statusBar.ID)); n.role != roleStatus || n.label != "Update" {
		t.Fatalf("statusBar = %+v", n)
	}
	if n := nodeWithID(t, u, m.id(alertBar.ID)); n.role != roleAlert || n.label != "Sync failed" {
		t.Fatalf("alertBar = %+v", n)
	}
}

func TestToolbarRole(t *testing.T) {
	bar := &platform.AXNode{
		ID: "tb", Role: "toolbar", Label: "Formatting", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tb/bold", Role: "button", Label: "Bold", Checked: -1, Actions: []string{"press"}},
		},
	}
	var m mapper
	u := m.update(windowTree(bar), nil)
	n := nodeWithID(t, u, m.id(bar.ID))
	if n.role != roleToolbar || n.label != "Formatting" {
		t.Fatalf("toolbar = %+v, want role=%d label=%q", n, roleToolbar, "Formatting")
	}
}

func TestColorWellRoleAndProperties(t *testing.T) {
	if uint8(roleColorWell) != 55 {
		t.Fatalf("roleColorWell ABI enum = %d, want 55", roleColorWell)
	}
	well := &platform.AXNode{
		ID: "accent", Role: "colorwell", Label: "Accent", Value: "#3366ff",
		HasPopup: "dialog", Expanded: new(false), Checked: -1,
		Actions: []string{"press", "focus", "set_value", "expand", "collapse"},
	}
	var m mapper
	u := m.update(windowTree(well), nil)
	id := m.id("accent")
	n := nodeWithID(t, u, id)
	if n.role != roleColorWell || n.label != "Accent" || n.value != "#3366ff" ||
		n.hasPopup == nil || *n.hasPopup != popupDialog ||
		n.expanded == nil || *n.expanded || n.readOnly ||
		!slices.Equal(n.actions, []action{actionClick, actionFocus, actionSetValue, actionExpand, actionCollapse}) {
		t.Fatalf("colorwell mapping = %+v", n)
	}
	if op, ok := m.action(actionRequest{target: id, action: actionSetValue, value: "#ff0000"}); !ok || op.name != "set_value" || op.value != "#ff0000" {
		t.Fatalf("set_value action = %+v (%v)", op, ok)
	}

	ro := *well
	ro.Value = ""
	ro.Placeholder = "None"
	ro.Actions = []string{"focus"}
	u = m.update(windowTree(&ro), nil)
	n = nodeWithID(t, u, id)
	if !n.readOnly || n.value != "" || n.placeholder != "None" {
		t.Fatalf("read-only/unset colorwell = %+v", n)
	}
	if op, ok := m.action(actionRequest{target: id, action: actionSetValue, value: "#ff0000"}); ok {
		t.Fatalf("read-only colorwell accepted set_value: %+v", op)
	}
}

func TestModalMapping(t *testing.T) {
	var m mapper
	sheet := &platform.AXNode{
		ID: "sheet", Role: "dialog", Label: "Drawer", Modal: true, Checked: -1, W: 320, H: 400,
	}
	u := m.update(windowTree(sheet), nil)
	id := m.id("sheet")
	if got := nodeWithID(t, u, id); !got.modal || got.role != roleDialog {
		t.Fatalf("initial modal sheet = %+v, want modal=true roleDialog", got)
	}

	// Unchanged copy emits no update.
	sameCopy := *sheet
	if same := m.update(windowTree(&sameCopy), nil); len(same.nodes) != 0 {
		t.Fatalf("unchanged modal sheet emitted %d nodes, want 0", len(same.nodes))
	}

	// Toggling Modal emits a delta update via sameNode.
	nonModal := *sheet
	nonModal.Modal = false
	nonModal.Role = "complementary"
	delta := m.update(windowTree(&nonModal), nil)
	if got := nodeWithID(t, delta, id); got.modal || got.role != roleComplementary {
		t.Fatalf("non-modal sheet delta = %+v, want modal=false roleComplementary", got)
	}

	backToModal := nonModal
	backToModal.Modal = true
	backToModal.Role = "navigation"
	delta2 := m.update(windowTree(&backToModal), nil)
	if got := nodeWithID(t, delta2, id); !got.modal || got.role != roleNavigation {
		t.Fatalf("re-modal sheet delta = %+v, want modal=true roleNavigation", got)
	}
}

func TestProgressBarRangeAndNoStepping(t *testing.T) {
	zero, one := 0.0, 1.0
	determinate := &platform.AXNode{
		ID: "dl", Role: "progressbar", Label: "Download", Value: "0.4", Min: &zero, Max: &one, Checked: -1,
	}
	indeterminate := &platform.AXNode{
		ID: "spin", Role: "progressbar", Label: "Loading", Checked: -1,
	}
	var m mapper
	u := m.update(windowTree(determinate, indeterminate), nil)
	det := nodeWithID(t, u, m.id("dl"))
	if det.role != roleProgressIndicator || det.numericValue == nil || *det.numericValue != 0.4 ||
		det.minNumericValue == nil || *det.minNumericValue != 0 ||
		det.maxNumericValue == nil || *det.maxNumericValue != 1 || len(det.actions) != 0 {
		t.Fatalf("determinate progress = %+v", det)
	}
	ind := nodeWithID(t, u, m.id("spin"))
	if ind.role != roleProgressIndicator || ind.numericValue != nil ||
		ind.minNumericValue != nil || ind.maxNumericValue != nil || len(ind.actions) != 0 {
		t.Fatalf("indeterminate progress = %+v", ind)
	}
}

func TestMapperSortDirection(t *testing.T) {
	var m mapper
	header := &platform.AXNode{
		ID: "col-size", Role: "columnheader", Label: "Size", Checked: -1, W: 80, H: 24,
	}
	u := m.update(windowTree(header), nil)
	id := m.id("col-size")
	if got := nodeWithID(t, u, id); got.role != roleColumnHeader || got.sortDirection != nil || got.value != "" {
		t.Fatalf("unsorted header = %+v, want sortDirection=nil value=\"\"", got)
	}

	asc := *header
	asc.SortDirection = "ascending"
	uAsc := m.update(windowTree(&asc), nil)
	if got := nodeWithID(t, uAsc, id); got.sortDirection == nil || *got.sortDirection != sortDirectionAscending || got.value != "" {
		t.Fatalf("ascending header = %+v, want sortDirection=Ascending value=\"\"", got)
	}

	// Unchanged copy must not emit a delta update.
	ascCopy := asc
	if same := m.update(windowTree(&ascCopy), nil); len(same.nodes) != 0 {
		t.Fatalf("unchanged sorted header emitted %d nodes, want 0", len(same.nodes))
	}

	desc := *header
	desc.SortDirection = "descending"
	uDesc := m.update(windowTree(&desc), nil)
	if got := nodeWithID(t, uDesc, id); got.sortDirection == nil || *got.sortDirection != sortDirectionDescending || got.value != "" {
		t.Fatalf("descending header = %+v, want sortDirection=Descending value=\"\"", got)
	}

	cleared := *header
	uCleared := m.update(windowTree(&cleared), nil)
	if got := nodeWithID(t, uCleared, id); got.sortDirection != nil || got.value != "" {
		t.Fatalf("cleared header = %+v, want sortDirection=nil", got)
	}

	unknown := *header
	unknown.SortDirection = "unknown"
	if same := m.update(windowTree(&unknown), nil); len(same.nodes) != 0 {
		t.Fatalf("unknown sort direction emitted unexpected delta: %+v", same.nodes)
	}
}

func TestDocumentRoleABIEnumValues(t *testing.T) {
	// Pinned accesskit-c 0.23.2 include/accesskit.h (99023c87).
	for _, tc := range []struct {
		name string
		got  role
		want uint8
	}{
		{"listitem", roleListItem, 7},
		{"paragraph", roleParagraph, 13},
		{"article", roleArticle, 47},
		{"blockquote", roleBlockquote, 50},
		{"code", roleCode, 54},
		{"document", roleDocument, 68},
	} {
		if uint8(tc.got) != tc.want {
			t.Errorf("%s ABI enum = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestMapperDocumentSemanticsAndContracts(t *testing.T) {
	t.Run("static-list-isolation-and-nested-listbox", func(t *testing.T) {
		nestedRow := &platform.AXNode{ID: "nested/row", Role: "row", Label: "Choice", Actions: []string{"press"}, Checked: -1}
		nestedList := &platform.AXNode{ID: "nested", Role: "list", Checked: -1, Children: []*platform.AXNode{nestedRow}}
		item1 := &platform.AXNode{
			ID: "item1", Role: "listitem", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "item1/link", Role: "link", Label: "Docs", Actions: []string{"press", "focus"}, Checked: -1},
				{ID: "item1/btn", Role: "button", Label: "Copy", Actions: []string{"press", "focus"}, Checked: -1},
				{ID: "item1/chk", Role: "checkbox", Label: "Agree", Checked: 0, Actions: []string{"toggle", "focus"}},
			},
		}
		item2 := &platform.AXNode{
			ID: "item2", Role: "listitem", Checked: -1,
			Children: []*platform.AXNode{nestedList},
		}
		docList := &platform.AXNode{
			ID: "doc-list", Role: "list", Checked: -1,
			Children: []*platform.AXNode{item1, item2},
		}
		var m mapper
		u := m.update(windowTree(docList), nil)
		if got := nodeWithID(t, u, m.id("doc-list")); got.role != roleList {
			t.Fatalf("static doc-list role = %d, want roleList (%d)", got.role, roleList)
		}
		for _, id := range []string{"item1", "item2"} {
			if got := nodeWithID(t, u, m.id(id)); got.role != roleListItem || got.selected != nil {
				t.Fatalf("%s = %+v, want roleListItem with selected=nil", id, got)
			}
		}
		// A virtual listbox nested inside a static listitem keeps its own collection context.
		if got := nodeWithID(t, u, m.id("nested")); got.role != roleListBox {
			t.Fatalf("nested virtual list role = %d, want roleListBox (%d)", got.role, roleListBox)
		}
		if got := nodeWithID(t, u, m.id("nested/row")); got.role != roleListBoxOption {
			t.Fatalf("nested virtual row role = %d, want roleListBoxOption (%d)", got.role, roleListBoxOption)
		}
	})

	t.Run("collection-context-reuse-and-scroll-edge-guard", func(t *testing.T) {
		headRow := &platform.AXNode{ID: "head-row", Role: "row", Label: "Head", Y: 0, W: 100, H: 10, Checked: -1}
		sharedRow := &platform.AXNode{ID: "shared-row", Role: "row", Label: "Item", Y: 20, W: 100, H: 20, Checked: -1}
		tailRow := &platform.AXNode{ID: "tail-row", Role: "row", Label: "Tail", Y: 50, W: 100, H: 10, Checked: -1}
		staticScroll := &platform.AXNode{
			ID: "scroll", Role: "scrollarea", Scroller: true, W: 100, H: 60, Checked: -1,
			Children: []*platform.AXNode{headRow, sharedRow, tailRow},
		}
		staticList := &platform.AXNode{
			ID: "col", Role: "list", W: 100, H: 60, Checked: -1,
			Children: []*platform.AXNode{staticScroll},
		}
		var m mapper
		u1 := m.update(windowTree(staticList), nil)
		rowID := m.id("shared-row")
		if got := nodeWithID(t, u1, rowID); got.role != roleListItem {
			t.Fatalf("initial row inside static list = %d, want roleListItem", got.role)
		}

		// Promote the list to roleListBox while shrinking the outer clip from [0,60] to [10,50],
		// producing edge bands [0,10] (headRow) and [50,60] (tailRow). sharedRow at [20,40] sits
		// strictly between both bands, so removing the sameContext guard from visitEdges skips
		// sharedRow and leaves it as roleListItem instead of failing to update to roleListBoxOption.
		triggerRow := &platform.AXNode{ID: "trigger-row", Role: "row", Label: "Selectable", Y: 10, W: 100, H: 20, Actions: []string{"select"}, Checked: -1}
		promotedList := &platform.AXNode{
			ID: "col", Role: "list", Y: 10, W: 100, H: 40, Checked: -1,
			Children: []*platform.AXNode{staticScroll, triggerRow},
		}
		u2 := m.update(windowTree(promotedList), nil)
		if got := nodeWithID(t, u2, rowID); got.role != roleListBoxOption {
			t.Fatalf("reused row after collection change = %d, want roleListBoxOption", got.role)
		}
	})

	t.Run("static-separator-vs-interactive-split", func(t *testing.T) {
		minV, maxV := 50.0, 300.0
		staticSep := &platform.AXNode{ID: "hr", Role: "separator", Checked: -1}
		splitSep := &platform.AXNode{
			ID: "split", Role: "separator", Label: "Resize", Value: "120",
			Min: &minV, Max: &maxV, Actions: []string{"focus", "set_value", "increment", "decrement"}, Checked: -1,
		}
		var m mapper
		u := m.update(windowTree(staticSep, splitSep), nil)
		hr := nodeWithID(t, u, m.id("hr"))
		if hr.role != roleSplitter || hr.numericValue != nil || hr.minNumericValue != nil ||
			hr.maxNumericValue != nil || len(hr.actions) != 0 || hr.value != "" {
			t.Fatalf("static separator mapped with interactive/range props: %+v", hr)
		}
		sp := nodeWithID(t, u, m.id("split"))
		if sp.role != roleSplitter || sp.numericValue == nil || *sp.numericValue != 120 ||
			sp.minNumericValue == nil || *sp.minNumericValue != 50 ||
			sp.maxNumericValue == nil || *sp.maxNumericValue != 300 ||
			!slices.Contains(sp.actions, actionSetValue) || !slices.Contains(sp.actions, actionIncrement) {
			t.Fatalf("interactive split separator lost range/action props: %+v", sp)
		}
	})

	t.Run("document-roles-and-heading-level-updates", func(t *testing.T) {
		h := &platform.AXNode{ID: "h", Role: "heading", Label: "Title", Level: 1, Checked: -1}
		doc := &platform.AXNode{
			ID: "doc", Role: "document", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "art", Role: "article", Checked: -1, Children: []*platform.AXNode{
					h,
					{ID: "p", Role: "paragraph", Checked: -1, Children: []*platform.AXNode{{Role: "statictext", Label: "Body", Checked: -1}}},
					{ID: "q", Role: "blockquote", Checked: -1},
				}},
			},
		}
		var m mapper
		u := m.update(windowTree(doc), nil)
		for _, tc := range []struct {
			id   string
			role role
		}{
			{"doc", roleDocument},
			{"art", roleArticle},
			{"h", roleHeading},
			{"p", roleParagraph},
			{"q", roleBlockquote},
		} {
			if got := nodeWithID(t, u, m.id(tc.id)); got.role != tc.role {
				t.Errorf("%s role = %d, want %d", tc.id, got.role, tc.role)
			}
		}
		if got := nodeWithID(t, u, m.id("h")); got.level != 1 {
			t.Fatalf("heading initial level = %d, want 1", got.level)
		}

		h2 := *h
		h2.Level = 5
		doc2 := &platform.AXNode{
			ID: "doc", Role: "document", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "art", Role: "article", Checked: -1, Children: []*platform.AXNode{&h2, doc.Children[0].Children[1], doc.Children[0].Children[2]}},
			},
		}
		u2 := m.update(windowTree(doc2), nil)
		if len(u2.nodes) != 1 || u2.nodes[0].id != m.id("h") || u2.nodes[0].level != 5 {
			t.Fatalf("heading level change update = %+v, want only heading level=5", u2.nodes)
		}
	})
}

func TestMapperLiveOffAndLiveAtomic(t *testing.T) {
	childOff := &platform.AXNode{ID: "child-off", Role: "group", Live: "off", Checked: -1}
	childUnset := &platform.AXNode{ID: "child-unset", Role: "group", Checked: -1}
	parent := &platform.AXNode{
		ID: "parent", Role: "region", Label: "Alerts", Live: "assertive", LiveAtomic: true, Checked: -1,
		Children: []*platform.AXNode{childOff, childUnset},
	}
	var m mapper
	u := m.update(windowTree(parent), nil)
	pNode := nodeWithID(t, u, m.id("parent"))
	if pNode.live == nil || *pNode.live != liveAssertive || !pNode.liveAtomic {
		t.Fatalf("parent = %+v, want live=assertive liveAtomic=true", pNode)
	}
	offNode := nodeWithID(t, u, m.id("child-off"))
	if offNode.live == nil || *offNode.live != liveOff {
		t.Fatalf("explicit off child live = %v, want *liveOff", offNode.live)
	}
	unsetNode := nodeWithID(t, u, m.id("child-unset"))
	if unsetNode.live != nil {
		t.Fatalf("unset child live = %v, want nil", unsetNode.live)
	}

	parentNonAtomic := *parent
	parentNonAtomic.LiveAtomic = false
	u2 := m.update(windowTree(&parentNonAtomic), nil)
	if len(u2.nodes) != 1 || u2.nodes[0].id != m.id("parent") || u2.nodes[0].liveAtomic {
		t.Fatalf("LiveAtomic toggle update = %+v, want parent liveAtomic=false", u2.nodes)
	}
}

func TestMapperAnnounceSlotPreservationAndDoubleRefresh(t *testing.T) {
	btn := &platform.AXNode{ID: "btn", Role: "button", Label: "Go", Focused: true, Checked: -1}
	var m mapper
	u0 := m.update(windowTree(btn), nil)
	root0 := nodeWithID(t, u0, rootID)
	if len(root0.children) != 1 {
		t.Fatalf("initial root children = %v, want 1 (no eager slot)", root0.children)
	}
	btnID := m.id("btn")

	// First announcement lazily mounts the slot under root and preserves focus.
	m.enqueueAnnouncement("Saved", false)
	u1 := m.slotOnlyUpdate()
	if u1.focus != btnID {
		t.Fatalf("slotOnlyUpdate focus = %d, want %d", u1.focus, btnID)
	}
	slotID := m.announce.id
	if slotID == 0 || slotID == rootID || slotID == btnID {
		t.Fatalf("invalid slotID = %d", slotID)
	}
	if _, exists := m.byID[slotID]; exists {
		t.Fatalf("slotID %d leaked into m.byID", slotID)
	}
	slot1 := nodeWithID(t, u1, slotID)
	if slot1.role != roleStatus || slot1.label != "Saved" || slot1.live == nil || *slot1.live != livePolite || slot1.bounds != (rect{}) {
		t.Fatalf("unexpected slot1 = %+v", slot1)
	}
	root1 := nodeWithID(t, u1, rootID)
	if !slices.Equal(root1.children, []uint64{btnID, slotID}) {
		t.Fatalf("root1 children = %v, want [%d %d]", root1.children, btnID, slotID)
	}

	// Normal SetRoot changes (replacing children) keep slotID attached and never emit or retire slotNode.
	other := &platform.AXNode{ID: "other", Role: "button", Label: "Other", Checked: -1}
	u2 := m.update(windowTree(other), nil)
	otherID := m.id("other")
	if otherID == slotID {
		t.Fatalf("normal child reused slotID %d", slotID)
	}
	root2 := nodeWithID(t, u2, rootID)
	if !slices.Equal(root2.children, []uint64{otherID, slotID}) {
		t.Fatalf("root2 children = %v, want [%d %d]", root2.children, otherID, slotID)
	}
	for _, n := range u2.nodes {
		if n.id == slotID {
			t.Fatalf("regular tree update unexpectedly re-emitted slotNode %+v", n)
		}
	}

	// Same-text repeat queues clear-then-reemit without numeric suffix.
	m.enqueueAnnouncement("Saved", true)
	if !m.hasPendingAnnouncement() {
		t.Fatal("expected pending steps after same-text repeat")
	}
	uClear := m.slotOnlyUpdate()
	slotClear := nodeWithID(t, uClear, slotID)
	if slotClear.label != "" || slotClear.live == nil || *slotClear.live != liveOff {
		t.Fatalf("clear step = %+v, want empty label with liveOff", slotClear)
	}
	if !m.hasPendingAnnouncement() {
		t.Fatal("expected second step after clear")
	}
	uReemit := m.slotOnlyUpdate()
	slotReemit := nodeWithID(t, uReemit, slotID)
	if slotReemit.label != "Saved" || slotReemit.live == nil || *slotReemit.live != liveAssertive {
		t.Fatalf("reemit step = %+v, want exact 'Saved' with liveAssertive", slotReemit)
	}
	if m.hasPendingAnnouncement() {
		t.Fatal("pending announcements remained after both steps")
	}

	// An announcement queued before the initial tree update (result.root != 0)
	// must stay queued across initial tree creation and publish on the
	// following incremental update so AccessKit emits a live event.
	var fresh mapper
	fresh.enqueueAnnouncement("Before initial tree", false)
	uInit := fresh.update(windowTree(btn), nil)
	if uInit.root != rootID || !fresh.hasPendingAnnouncement() {
		t.Fatalf("initial tree consumed queued announcement: root=%d pending=%v", uInit.root, fresh.hasPendingAnnouncement())
	}
	for _, n := range uInit.nodes {
		if n.role == roleStatus {
			t.Fatalf("initial tree unexpectedly mounted status slot: %+v", n)
		}
	}
	uDelta := fresh.slotOnlyUpdate()
	if uDelta.root != 0 || fresh.hasPendingAnnouncement() {
		t.Fatalf("delta update state: root=%d pending=%v", uDelta.root, fresh.hasPendingAnnouncement())
	}
	firstSlot := nodeWithID(t, uDelta, fresh.announce.id)
	if firstSlot.role != roleStatus || firstSlot.label != "Before initial tree" {
		t.Fatalf("unexpected first delta slot node: %+v", firstSlot)
	}
}

func TestRoleCodeMappingAndContainer(t *testing.T) {
	if uint8(roleCode) != 54 {
		t.Fatalf("roleCode ABI enum = %d, want 54", roleCode)
	}
	if got := nodeRole(&platform.AXNode{Role: "code"}, 0); got != roleCode {
		t.Fatalf("nodeRole(code) = %d, want roleCode (%d)", got, roleCode)
	}

	code := &platform.AXNode{
		ID: "snippet", Role: "code", Checked: -1,
		Children: []*platform.AXNode{
			{Role: "statictext", Label: "fmt.Println(\"ok\")", Checked: -1},
		},
	}
	docList := &platform.AXNode{
		ID: "doc-list", Role: "list", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "li", Role: "listitem", Checked: -1, Children: []*platform.AXNode{code}},
		},
	}
	var m mapper
	u := m.update(windowTree(docList), nil)
	codeID := m.id("snippet")
	codeNode := nodeWithID(t, u, codeID)
	if codeNode.role != roleCode || codeNode.label != "" || len(codeNode.children) != 1 {
		t.Fatalf("code container = %+v, want roleCode with empty label and 1 child", codeNode)
	}
	textNode := nodeWithID(t, u, codeNode.children[0])
	if textNode.role != roleLabel || textNode.label != "fmt.Println(\"ok\")" {
		t.Fatalf("code child = %+v, want roleLabel with snippet text", textNode)
	}
	if got := nodeWithID(t, u, m.id("doc-list")); got.role != roleList {
		t.Fatalf("enclosing static list = %+v, want roleList", got)
	}
}

func TestReadOnlyFlagMapping(t *testing.T) {
	root := windowTree(
		&platform.AXNode{ID: "sel", Role: "combobox", Label: "Plan", Value: "Free", ReadOnly: true, Checked: -1},
		&platform.AXNode{ID: "chk", Role: "checkbox", Label: "Agree", ReadOnly: true, Checked: 1},
		&platform.AXNode{ID: "rad", Role: "radio", Label: "Option A", ReadOnly: true, Checked: 1},
		&platform.AXNode{ID: "sld", Role: "slider", Label: "Volume", Value: "50", ReadOnly: true, Checked: -1},
		&platform.AXNode{ID: "ed", Role: "textfield", Label: "Note", Value: "hi", Checked: -1},
		&platform.AXNode{ID: "cb", Role: "combobox", Label: "Tag", Value: "a", Editable: true, ReadOnly: true, Actions: []string{"focus", "set_value"}, Checked: -1},
	)
	var m mapper
	u := m.update(root, nil)
	for _, id := range []string{"sel", "chk", "rad", "sld", "ed", "cb"} {
		got := nodeWithID(t, u, m.id(id))
		if !got.readOnly {
			t.Errorf("%s mapped readOnly = false, want true", id)
		}
	}
}

func TestMapperRelationIndexLazyInit(t *testing.T) {
	var m mapper
	// Nil-safe deletion and resolution on zero-value mapper.
	m.removeRelationHostIndex(&entry{relTargetKeys: []nodeKey{{id: "x"}}})
	var rf relFrameState
	var u treeUpdate
	m.resolveRelations(&rf, &u)
	if m.rel.lastResolved != 0 {
		t.Fatalf("lastResolved = %d, want 0", m.rel.lastResolved)
	}
	// Direct syncRelationHostIndex lazily allocates maps.
	e := &entry{node: node{id: 42}}
	src := &platform.AXNode{ID: "h", Role: "textfield", LabelledByIDs: []string{"t"}, LabelFromRelation: true}
	m.syncRelationHostIndex(e, src, roleTextInput)
	if m.rel.hosts[42] != e || len(m.rel.targetToHosts[nodeKey{id: "t"}]) != 1 {
		t.Fatalf("syncRelationHostIndex failed lazy init: hosts=%v rev=%v", m.rel.hosts, m.rel.targetToHosts)
	}
	// First-frame updateTree binds relations cleanly (Codex P1-4).
	var m2 mapper
	root := windowTree(
		&platform.AXNode{ID: "lbl", Role: "statictext", Label: "User", Checked: -1},
		&platform.AXNode{ID: "fld", Role: "textfield", Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true, Checked: -1},
	)
	up := m2.updateWindows(root, nil)
	fn := nodeWithID(t, up, m2.id("fld"))
	if !slices.Equal(fn.labelledBy, []uint64{m2.id("lbl")}) || fn.label != "" {
		t.Fatalf("first-frame updateTree failed to bind: %+v", fn)
	}
}

func TestMapperLabelledByDescribedByAndTargetRename(t *testing.T) {
	// 1. Per-field wantsNative* guards (Codex P1-2): explicit non-empty Label("Save") and empty Label("")
	//    with LabelFromRelation=false + DescFromRelation=true must NEVER bind labelledBy or overwrite label.
	t.Run("per_field_guards", func(t *testing.T) {
		var m mapper
		root := windowTree(
			&platform.AXNode{ID: "x", Role: "button", Label: "X", Checked: -1},
			&platform.AXNode{ID: "y", Role: "button", Label: "Y", Checked: -1},
			&platform.AXNode{
				ID: "save", Role: "button", Label: "Save", Description: "Y",
				LabelledByIDs: []string{"x"}, LabelFromRelation: false,
				DescribedByIDs: []string{"y"}, DescFromRelation: true, Checked: -1,
			},
			&platform.AXNode{
				ID: "empty-lbl", Role: "button", Label: "", Description: "Y",
				LabelledByIDs: []string{"x"}, LabelFromRelation: false,
				DescribedByIDs: []string{"y"}, DescFromRelation: true, Checked: -1,
			},
			&platform.AXNode{
				ID: "manual-desc", Role: "button", Label: "X", Description: "Manual",
				LabelledByIDs: []string{"x"}, LabelFromRelation: true,
				DescribedByIDs: []string{"y"}, DescFromRelation: false, Checked: -1,
			},
		)
		up := m.update(root, nil)
		save := nodeWithID(t, up, m.id("save"))
		if save.labelledBy != nil || save.label != "Save" || !slices.Equal(save.describedBy, []uint64{m.id("y")}) || save.description != "Y" {
			t.Fatalf("save per-field guard failed: %+v", save)
		}
		el := nodeWithID(t, up, m.id("empty-lbl"))
		if el.labelledBy != nil || el.label != "" || !slices.Equal(el.describedBy, []uint64{m.id("y")}) {
			t.Fatalf("empty-lbl per-field guard failed: %+v", el)
		}
		md := nodeWithID(t, up, m.id("manual-desc"))
		if !slices.Equal(md.labelledBy, []uint64{m.id("x")}) || md.label != "" || md.describedBy != nil || md.description != "Manual" {
			t.Fatalf("manual-desc per-field guard failed: %+v", md)
		}
	})

	// 2. Item-by-item filtering (Codex P1-3): [a, b] with b retired keeps a; both empty falls back; b restored rejoins.
	t.Run("item_by_item_filtering_and_declaration_order", func(t *testing.T) {
		var m mapper
		ta := &platform.AXNode{ID: "z", Role: "button", Label: "Alpha", Checked: -1}
		tb := &platform.AXNode{ID: "a", Role: "button", Label: "Beta", Checked: -1}
		tnameless := &platform.AXNode{ID: "empty", Role: "button", Label: "", Checked: -1}
		// Reverse lexicographical declaration order ["", "z", "missing", "host", "empty", "a", "z"] exercises every continue path.
		host := &platform.AXNode{
			ID: "host", Role: "textfield", Label: "Alpha Beta",
			LabelledByIDs: []string{"", "z", "missing", "host", "empty", "a", "z"}, LabelFromRelation: true, Checked: -1,
		}
		up1 := m.update(windowTree(ta, tb, tnameless, host), nil)
		h1 := nodeWithID(t, up1, m.id("host"))
		if !slices.Equal(h1.labelledBy, []uint64{m.id("z"), m.id("a")}) || h1.label != "" {
			t.Fatalf("declaration order or filtering wrong: %+v (want [%d %d])", h1, m.id("z"), m.id("a"))
		}
		// Retire b ("a") -> surviving target z MUST remain bound (not dropped to scalar).
		host2 := *host
		host2.Label = "Alpha"
		up2 := m.update(windowTree(ta, tnameless, &host2), nil)
		h2 := nodeWithID(t, up2, m.id("host"))
		if !slices.Equal(h2.labelledBy, []uint64{m.id("z")}) || h2.label != "" {
			t.Fatalf("retiring one of two targets dropped surviving target: %+v", h2)
		}
		// Rename z to empty -> zero surviving targets -> falls back to scalar.
		taEmpty := *ta
		taEmpty.Label = ""
		host3 := *host
		host3.Label = "Fallback"
		up3 := m.update(windowTree(&taEmpty, tnameless, &host3), nil)
		h3 := nodeWithID(t, up3, m.id("host"))
		if h3.labelledBy != nil || h3.label != "Fallback" {
			t.Fatalf("all targets empty did not fall back to scalar: %+v", h3)
		}
		// Restore both -> rebinds [id(z), id(a)] in declaration order.
		up4 := m.update(windowTree(ta, tb, tnameless, host), nil)
		h4 := nodeWithID(t, up4, m.id("host"))
		if !slices.Equal(h4.labelledBy, []uint64{m.id("z"), m.id("a")}) || h4.label != "" {
			t.Fatalf("restore failed: %+v", h4)
		}
	})

	// 3. Disassembly-verified Role::Label mode split & direct helper guards (v5 Codex P1-1 rejection).
	t.Run("label_value_mode_split_and_direct_helpers", func(t *testing.T) {
		lblEmptyVal := &platform.AXNode{ID: "l1", Role: "statictext", Label: "Name", Value: "", Checked: -1}
		lblOtherVal := &platform.AXNode{ID: "l2", Role: "statictext", Label: "Name", Value: "Other", Checked: -1}
		h1 := &platform.AXNode{ID: "h1", Role: "textfield", Label: "Name", LabelledByIDs: []string{"l1"}, LabelFromRelation: true, Checked: -1}
		h2 := &platform.AXNode{ID: "h2", Role: "textfield", Label: "Name", LabelledByIDs: []string{"l2"}, LabelFromRelation: true, Checked: -1}
		tree := windowTree(lblEmptyVal, lblOtherVal, h1, h2)

		var winM, macM mapper
		wu := winM.updateWindows(tree, nil)
		if n := nodeWithID(t, wu, winM.id("h1")); !slices.Equal(n.labelledBy, []uint64{winM.id("l1")}) || n.label != "" {
			t.Fatalf("updateWindows l1 wrong: %+v", n)
		}
		if n := nodeWithID(t, wu, winM.id("h2")); !slices.Equal(n.labelledBy, []uint64{winM.id("l2")}) || n.label != "" {
			t.Fatalf("updateWindows l2 wrong: %+v", n)
		}
		mu := macM.update(tree, nil)
		if n := nodeWithID(t, mu, macM.id("h1")); n.labelledBy != nil || n.label != "Name" {
			t.Fatalf("update(macOS) l1 must fall back to scalar: %+v", n)
		}
		if n := nodeWithID(t, mu, macM.id("h2")); n.labelledBy != nil || n.label != "Name" {
			t.Fatalf("update(macOS) l2 must fall back to scalar: %+v", n)
		}
		// Direct accesskitDirectNameFrom checks (including synthetic mismatched roleLabel value).
		if accesskitDirectName(nil) != "" || accesskitDirectNameFrom(nil, node{}) != "" {
			t.Fatal("nil source/target must return empty")
		}
		if accesskitDirectNameFrom(&platform.AXNode{Label: "Name", LabelFromRelation: true}, node{role: roleButton, label: "Name"}) != "" {
			t.Fatal("chained LabelFromRelation target must return empty")
		}
		if accesskitDirectNameFrom(&platform.AXNode{Label: "Name"}, node{role: roleLabel, value: "Other"}) != "" {
			t.Fatal("mismatched roleLabel value must return empty")
		}
		if wantsNativeLabelledBy(nil, roleTextInput) || wantsNativeDescribedBy(nil) {
			t.Fatal("nil source must return false")
		}
		if wantsNativeLabelledBy(&platform.AXNode{LabelFromRelation: true, LabelledByIDs: []string{"x"}}, roleLabel) {
			t.Fatal("roleLabel host must not declare native labelledBy")
		}
	})

	// 3b. Partial target text loss falls back to scalar instead of suppressing label (R0 P1-2).
	t.Run("partial_target_text_loss_falls_back_to_scalar", func(t *testing.T) {
		// 1) updateWindows: RoleParagraph container target contributes no direct name; Work survives alone -> must fall back.
		var winM mapper
		para := &platform.AXNode{
			ID: "para", Role: "paragraph", Checked: -1,
			Children: []*platform.AXNode{{ID: "p-txt", Role: "statictext", Label: "Email", Checked: -1}},
		}
		work := &platform.AXNode{ID: "work", Role: "statictext", Label: "Work", Checked: -1}
		hWin := &platform.AXNode{
			ID: "h-win", Role: "textfield", Label: "Email Work",
			LabelledByIDs: []string{"para", "work"}, LabelFromRelation: true, Checked: -1,
		}
		wu := winM.updateWindows(windowTree(para, work, hWin), nil)
		gotWin := nodeWithID(t, wu, winM.id("h-win"))
		if gotWin.labelledBy != nil || gotWin.label != "Email Work" {
			t.Fatalf("updateWindows partial loss suppressed label: %+v", gotWin)
		}

		// 2) update (labelAsValue=false): roleLabel target is skipped; Button survives alone -> must fall back.
		var macM mapper
		emailLbl := &platform.AXNode{ID: "email", Role: "statictext", Label: "Email", Checked: -1}
		helpBtn := &platform.AXNode{ID: "help", Role: "button", Label: "Help", Checked: -1}
		hMac := &platform.AXNode{
			ID: "h-mac", Role: "textfield", Label: "Email Help",
			LabelledByIDs: []string{"email", "help"}, LabelFromRelation: true, Checked: -1,
		}
		mu := macM.update(windowTree(emailLbl, helpBtn, hMac), nil)
		gotMac := nodeWithID(t, mu, macM.id("h-mac"))
		if gotMac.labelledBy != nil || gotMac.label != "Email Help" {
			t.Fatalf("update(labelAsValue=false) partial loss suppressed label: %+v", gotMac)
		}

		// 3) Multiple surviving non-empty targets: exact joined match binds, mismatch falls back (covers len>1 true/false).
		var mMulti mapper
		b1 := &platform.AXNode{ID: "b1", Role: "button", Label: "First", Checked: -1}
		b2 := &platform.AXNode{ID: "b2", Role: "button", Label: "Second", Checked: -1}
		hEq := &platform.AXNode{
			ID: "h-eq", Role: "textfield", Label: "First Second",
			LabelledByIDs: []string{"b1", "b2"}, LabelFromRelation: true, Checked: -1,
		}
		hNe := &platform.AXNode{
			ID: "h-ne", Role: "textfield", Label: "First Middle Second",
			LabelledByIDs: []string{"b1", "b2"}, LabelFromRelation: true, Checked: -1,
		}
		mm := mMulti.update(windowTree(b1, b2, hEq, hNe), nil)
		if g := nodeWithID(t, mm, mMulti.id("h-eq")); !slices.Equal(g.labelledBy, []uint64{mMulti.id("b1"), mMulti.id("b2")}) || g.label != "" {
			t.Fatalf("multi-target exact match failed: %+v", g)
		}
		if g := nodeWithID(t, mm, mMulti.id("h-ne")); g.labelledBy != nil || g.label != "First Middle Second" {
			t.Fatalf("multi-target mismatch suppressed label: %+v", g)
		}
	})

	// 4. Same-frame explicit ID reparent + focused host combining ActiveDescendantID and LabelledBy in single output node.
	t.Run("reparent_and_focus_active_descendant_merge", func(t *testing.T) {
		var m mapper
		lbl := &platform.AXNode{ID: "rep-lbl", Role: "button", Label: "Moved", Checked: -1}
		opt := &platform.AXNode{ID: "opt1", Role: "option", Label: "Option 1", Checked: -1}
		combo := &platform.AXNode{
			ID: "combo", Role: "combobox", Focused: true, ActiveDescendantID: "opt1",
			Label: "Moved", LabelledByIDs: []string{"rep-lbl"}, LabelFromRelation: true, Checked: -1,
		}
		g1 := &platform.AXNode{ID: "g1", Role: "group", Children: []*platform.AXNode{lbl}, Checked: -1}
		g2 := &platform.AXNode{ID: "g2", Role: "group", Checked: -1}
		_ = m.update(windowTree(g1, g2, opt, combo), nil)
		// Reparent lbl from g1 to g2 in same frame; retire guard (:763) must keep lbl alive.
		g1b := &platform.AXNode{ID: "g1", Role: "group", Checked: -1}
		g2b := &platform.AXNode{ID: "g2", Role: "group", Children: []*platform.AXNode{lbl}, Checked: -1}
		up := m.update(windowTree(g1b, g2b, opt, combo), nil)
		c := m.byID[m.id("combo")].node
		if !slices.Equal(c.labelledBy, []uint64{m.id("rep-lbl")}) || c.activeDescendant != m.id("opt1") {
			t.Fatalf("reparent/activeDesc merge failed: %+v", c)
		}
		// Ensure focused node appears at most once in update.nodes.
		count := 0
		for _, n := range up.nodes {
			if n.id == m.id("combo") {
				count++
			}
		}
		if count > 1 {
			t.Fatalf("combo appeared %d times in update.nodes", count)
		}
		// Remove host relation to verify removeRelationHostIndex cleanup.
		comboClear := *combo
		comboClear.LabelledByIDs = nil
		comboClear.LabelFromRelation = false
		_ = m.update(windowTree(g1b, g2b, opt, &comboClear), nil)
		if m.rel.hosts[m.id("combo")] != nil {
			t.Fatal("cleared host still registered in m.rel.hosts")
		}
	})
}

func TestMapperRelationExtraGuards(t *testing.T) {
	// wantsNativeLabelledBy with empty slice and LabelFromRelation=true.
	if wantsNativeLabelledBy(&platform.AXNode{LabelFromRelation: true}, roleTextInput) {
		t.Fatal("empty LabelledByIDs must return false")
	}
	// Host target change removes old reverse index entry and deletes empty sub-map; deleting host exercises retire cleanup.
	var m mapper
	t1 := &platform.AXNode{ID: "t1", Role: "button", Label: "One", Checked: -1}
	t2 := &platform.AXNode{ID: "t2", Role: "button", Label: "Two", Checked: -1}
	h1 := &platform.AXNode{ID: "host", Role: "textfield", Label: "One", LabelledByIDs: []string{"t1"}, LabelFromRelation: true, Checked: -1}
	_ = m.update(windowTree(t1, t2, h1), nil)
	if len(m.rel.targetToHosts[nodeKey{id: "t1"}]) != 1 {
		t.Fatal("expected t1 reverse index entry")
	}
	h2 := &platform.AXNode{ID: "host", Role: "textfield", Label: "Two", LabelledByIDs: []string{"t2"}, LabelFromRelation: true, Checked: -1}
	_ = m.update(windowTree(t1, t2, h2), nil)
	if _, ok := m.rel.targetToHosts[nodeKey{id: "t1"}]; ok {
		t.Fatal("stale t1 reverse index entry remained")
	}
	// Retire active host directly by removing it from the tree.
	_ = m.update(windowTree(t1, t2), nil)
	if len(m.rel.hosts) != 0 || len(m.rel.targetToHosts) != 0 {
		t.Fatalf("retire failed to clear host/reverse index: hosts=%v rev=%v", m.rel.hosts, m.rel.targetToHosts)
	}
	// resolveRelations skips nil/retired entries in candidate list cleanly.
	m.rel.hosts[9999] = nil
	var rf relFrameState
	rf.visitedHosts = []uint64{9999}
	var u treeUpdate
	m.resolveRelations(&rf, &u)
	if m.rel.lastResolved != 0 {
		t.Fatalf("nil host entry counted as resolved: %d", m.rel.lastResolved)
	}
}

func TestMapperSemanticDisabledFocusAndTOCTOU(t *testing.T) {
	semBtn := &platform.AXNode{ID: "sem", Role: "button", Label: "Sem", Disabled: true, Actions: []string{"focus", "press"}, Checked: -1}
	physBtn := &platform.AXNode{ID: "phys", Role: "button", Label: "Phys", Disabled: true, Checked: -1}
	root := windowTree(semBtn, physBtn)
	var m mapper
	up := m.update(root, nil)

	semNode := nodeWithID(t, up, m.id("sem"))
	if !semNode.disabled || !slices.Equal(semNode.actions, []action{actionFocus}) {
		t.Fatalf("sem node = (disabled=%v actions=%v), want (true, [focus])", semNode.disabled, semNode.actions)
	}
	physNode := nodeWithID(t, up, m.id("phys"))
	if !physNode.disabled || len(physNode.actions) != 0 {
		t.Fatalf("phys node = (disabled=%v actions=%v), want (true, [])", physNode.disabled, physNode.actions)
	}

	snap := &actionSnapshot{root: root, last: semNode.id}
	op, ok := m.action(actionRequest{target: semNode.id, action: actionFocus, snapshot: snap})
	if !ok || op.name != "focus" {
		t.Fatalf("sem focus action = (%+v, %v), want (focus, true)", op, ok)
	}
	if _, ok := m.action(actionRequest{target: semNode.id, action: actionClick, snapshot: snap}); ok {
		t.Fatal("sem click action must be rejected")
	}
	if _, ok := m.action(actionRequest{target: physNode.id, action: actionFocus, snapshot: snap}); ok {
		t.Fatal("phys focus action must be rejected")
	}
	if !m.liveAction(op, root, nil) {
		t.Fatal("liveAction must accept unchanged semantically disabled focus target")
	}

	// Drift in any of the 9 fields or loss of focus action must reject.
	for _, tc := range []struct {
		name   string
		mutate func(*platform.AXNode)
	}{
		{"readOnly", func(n *platform.AXNode) { n.ReadOnly = true }},
		{"busy", func(n *platform.AXNode) { n.Busy = true }},
		{"modal", func(n *platform.AXNode) { n.Modal = true }},
		{"lost_focus", func(n *platform.AXNode) { n.Actions = []string{"press"} }},
	} {
		drifted := *semBtn
		drifted.Actions = slices.Clone(semBtn.Actions)
		tc.mutate(&drifted)
		driftedRoot := windowTree(&drifted, physBtn)
		if m.liveAction(op, driftedRoot, nil) {
			t.Errorf("liveAction unexpectedly accepted %s drift", tc.name)
		}
		if _, ok := m.action(actionRequest{target: semNode.id, action: actionFocus, snapshot: &actionSnapshot{root: driftedRoot, last: semNode.id}}); ok {
			t.Errorf("action unexpectedly accepted %s drift", tc.name)
		}
	}
}
