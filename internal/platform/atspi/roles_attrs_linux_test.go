//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"image"
	"math"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func hasStateBit(mask [2]uint32, s State) bool {
	if s == 0 || s >= 64 {
		return false
	}
	return mask[s/32]&(1<<uint32(s%32)) != 0
}

func findPubByID(ws *winSnapshot, rawID string) *pubNode {
	for _, n := range ws.nodes {
		if n.accessibleID == rawID {
			return n
		}
	}
	return nil
}

func attrValue(n *pubNode, key string) (string, bool) {
	for _, kv := range n.attrs {
		if kv.key == key {
			return kv.value, true
		}
	}
	return "", false
}

func TestAll63RolesAndBaselineRoleNames(t *testing.T) {
	cases := []struct {
		name     string
		node     *platform.AXNode
		pctx     treeParentCtx
		isRoot   bool
		wantRole Role
		wantXML  string
	}{
		{"window", &platform.AXNode{Role: "window", Checked: -1}, treeParentCtx{}, true, RoleFrame, ""},
		{"root_group_forced_frame", &platform.AXNode{Role: "group", Checked: -1}, treeParentCtx{}, true, RoleFrame, ""},
		{"group_panel", &platform.AXNode{Role: "group", Label: "G", Checked: -1}, treeParentCtx{}, false, RolePanel, ""},
		{"scrollarea", &platform.AXNode{Role: "scrollarea", Checked: -1}, treeParentCtx{}, false, RoleScrollPane, ""},
		{"tablist", &platform.AXNode{Role: "tablist", Checked: -1}, treeParentCtx{}, false, RolePageTabList, ""},
		{"tab", &platform.AXNode{Role: "tab", Checked: -1}, treeParentCtx{}, false, RolePageTab, ""},
		{"tabpanel", &platform.AXNode{Role: "tabpanel", Checked: -1}, treeParentCtx{}, false, RolePanel, "tabpanel"},
		{"button", &platform.AXNode{Role: "button", Checked: -1}, treeParentCtx{}, false, RoleButton, ""},
		{"button_toggle", &platform.AXNode{Role: "button", Checked: 0}, treeParentCtx{}, false, RoleToggleButton, ""},
		{"button_bad_checked", &platform.AXNode{Role: "button", Checked: 9}, treeParentCtx{}, false, RoleButton, ""},
		{"checkbox", &platform.AXNode{Role: "checkbox", Checked: 0}, treeParentCtx{}, false, RoleCheckBox, ""},
		{"switch", &platform.AXNode{Role: "switch", Checked: 1}, treeParentCtx{}, false, RoleToggleButton, "switch"},
		{"radio", &platform.AXNode{Role: "radio", Checked: 0}, treeParentCtx{}, false, RoleRadioButton, ""},
		{"radiogroup", &platform.AXNode{Role: "radiogroup", Checked: -1}, treeParentCtx{}, false, RolePanel, "radiogroup"},
		{"link", &platform.AXNode{Role: "link", Checked: -1}, treeParentCtx{}, false, RoleLink, ""},
		{"image", &platform.AXNode{Role: "image", Checked: -1}, treeParentCtx{}, false, RoleImage, ""},
		{"statictext", &platform.AXNode{Role: "statictext", Checked: -1}, treeParentCtx{}, false, RoleLabel, ""},
		{"text", &platform.AXNode{Role: "text", Checked: -1}, treeParentCtx{}, false, RoleLabel, ""},
		{"textfield", &platform.AXNode{Role: "textfield", Checked: -1}, treeParentCtx{}, false, RoleEntry, ""},
		{"textfield_secure", &platform.AXNode{Role: "textfield", Secure: true, Checked: -1}, treeParentCtx{}, false, RolePasswordText, ""},
		{"searchbox", &platform.AXNode{Role: "searchbox", Checked: -1}, treeParentCtx{}, false, RoleEntry, "searchbox"},
		{"searchbox_secure", &platform.AXNode{Role: "searchbox", Secure: true, Checked: -1}, treeParentCtx{}, false, RolePasswordText, ""},
		{"combobox", &platform.AXNode{Role: "combobox", Checked: -1}, treeParentCtx{}, false, RoleComboBox, ""},
		{"datefield", &platform.AXNode{Role: "datefield", Checked: -1}, treeParentCtx{}, false, RoleEntry, "datefield"},
		{"timefield", &platform.AXNode{Role: "timefield", Checked: -1}, treeParentCtx{}, false, RoleEntry, "timefield"},
		{"daterangefield", &platform.AXNode{Role: "daterangefield", Checked: -1}, treeParentCtx{}, false, RolePanel, ""},
		{"colorwell", &platform.AXNode{Role: "colorwell", Checked: -1}, treeParentCtx{}, false, RoleButton, "colorwell"},
		{"slider", &platform.AXNode{Role: "slider", Checked: -1}, treeParentCtx{}, false, RoleSlider, ""},
		{"spinbutton", &platform.AXNode{Role: "spinbutton", Checked: -1}, treeParentCtx{}, false, RoleSpinButton, ""},
		{"progressbar", &platform.AXNode{Role: "progressbar", Checked: -1}, treeParentCtx{}, false, RoleProgressBar, ""},
		{"separator", &platform.AXNode{Role: "separator", Checked: -1}, treeParentCtx{}, false, RoleSeparator, ""},
		{"listbox", &platform.AXNode{Role: "listbox", Checked: -1}, treeParentCtx{}, false, RoleListBox, ""},
		{"option", &platform.AXNode{Role: "option", Checked: -1}, treeParentCtx{}, false, RoleListItem, ""},
		{"list_static", &platform.AXNode{Role: "list", Checked: -1, Children: []*platform.AXNode{{Role: "listitem", Checked: -1, Actions: []string{"press"}}}}, treeParentCtx{}, false, RoleList, ""},
		{"list_interactive", &platform.AXNode{Role: "list", Checked: -1, Children: []*platform.AXNode{{Role: "row", Checked: -1, Actions: []string{"select"}}}}, treeParentCtx{}, false, RoleListBox, ""},
		{"row_in_list", &platform.AXNode{Role: "row", Checked: -1}, treeParentCtx{collectionRole: RoleListBox}, false, RoleListItem, ""},
		{"row_in_table", &platform.AXNode{Role: "row", Checked: -1}, treeParentCtx{inTable: true}, false, RoleTableRow, ""},
		{"tree", &platform.AXNode{Role: "tree", Checked: -1}, treeParentCtx{}, false, RoleTree, ""},
		{"treeitem", &platform.AXNode{Role: "treeitem", Checked: -1}, treeParentCtx{}, false, RoleTreeItem, ""},
		{"table", &platform.AXNode{Role: "table", Checked: -1}, treeParentCtx{}, false, RoleTable, ""},
		{"treegrid", &platform.AXNode{Role: "treegrid", Checked: -1}, treeParentCtx{}, false, RoleTreeTable, ""},
		{"grid", &platform.AXNode{Role: "grid", Checked: -1}, treeParentCtx{}, false, RoleTable, ""},
		{"cell", &platform.AXNode{Role: "cell", Checked: -1}, treeParentCtx{}, false, RoleTableCell, ""},
		{"gridcell", &platform.AXNode{Role: "gridcell", Checked: -1}, treeParentCtx{}, false, RoleTableCell, ""},
		{"columnheader", &platform.AXNode{Role: "columnheader", Checked: -1}, treeParentCtx{}, false, RoleColumnHeader, ""},
		{"menubar", &platform.AXNode{Role: "menubar", Checked: -1}, treeParentCtx{}, false, RoleMenuBar, ""},
		{"menu", &platform.AXNode{Role: "menu", Checked: -1}, treeParentCtx{}, false, RoleMenu, ""},
		{"menuitem", &platform.AXNode{Role: "menuitem", Checked: -1}, treeParentCtx{}, false, RoleMenuItem, ""},
		{"menuitemcheckbox", &platform.AXNode{Role: "menuitemcheckbox", Checked: 0}, treeParentCtx{}, false, RoleCheckMenuItem, ""},
		{"menuitemradio", &platform.AXNode{Role: "menuitemradio", Checked: 0}, treeParentCtx{}, false, RoleRadioMenuItem, ""},
		{"toolbar", &platform.AXNode{Role: "toolbar", Checked: -1}, treeParentCtx{}, false, RoleToolBar, ""},
		{"dialog", &platform.AXNode{Role: "dialog", Checked: -1}, treeParentCtx{}, false, RoleDialog, ""},
		{"alertdialog", &platform.AXNode{Role: "alertdialog", Checked: -1}, treeParentCtx{}, false, RoleDialog, "alertdialog"},
		{"alert", &platform.AXNode{Role: "alert", Checked: -1}, treeParentCtx{}, false, RoleNotification, ""},
		{"status", &platform.AXNode{Role: "status", Checked: -1}, treeParentCtx{}, false, RoleStatusBar, "status"},
		{"heading", &platform.AXNode{Role: "heading", Checked: -1}, treeParentCtx{}, false, RoleHeading, ""},
		{"document", &platform.AXNode{Role: "document", Checked: -1}, treeParentCtx{}, false, RoleDocumentFrame, ""},
		{"article", &platform.AXNode{Role: "article", Checked: -1}, treeParentCtx{}, false, RoleArticle, ""},
		{"paragraph", &platform.AXNode{Role: "paragraph", Checked: -1}, treeParentCtx{}, false, RoleParagraph, ""},
		{"blockquote", &platform.AXNode{Role: "blockquote", Checked: -1}, treeParentCtx{}, false, RoleBlockQuote, ""},
		{"code", &platform.AXNode{Role: "code", Checked: -1}, treeParentCtx{}, false, RoleStatic, "code"},
		{"listitem", &platform.AXNode{Role: "listitem", Checked: -1}, treeParentCtx{}, false, RoleListItem, ""},
		{"banner", &platform.AXNode{Role: "banner", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "banner"},
		{"navigation", &platform.AXNode{Role: "navigation", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "navigation"},
		{"main", &platform.AXNode{Role: "main", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "main"},
		{"complementary", &platform.AXNode{Role: "complementary", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "complementary"},
		{"contentinfo", &platform.AXNode{Role: "contentinfo", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "contentinfo"},
		{"search", &platform.AXNode{Role: "search", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "search"},
		{"region_named", &platform.AXNode{Role: "region", Label: "Nav", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "region"},
		{"region_unnamed", &platform.AXNode{Role: "region", Checked: -1}, treeParentCtx{}, false, RolePanel, ""},
		{"form_named", &platform.AXNode{Role: "form", Label: "Login", Checked: -1}, treeParentCtx{}, false, RoleLandmark, "form"},
		{"form_unnamed", &platform.AXNode{Role: "form", Checked: -1}, treeParentCtx{}, false, RolePanel, ""},
		{"unknown_fallback", &platform.AXNode{Role: "custom", Checked: -1}, treeParentCtx{}, false, RolePanel, ""},
	}
	for _, tc := range cases {
		role, xmlRole := mapRole(tc.node, tc.isRoot, tc.pctx)
		if role != tc.wantRole || xmlRole != tc.wantXML {
			t.Errorf("%s: mapRole = (%d, %q), want (%d, %q)", tc.name, role, xmlRole, tc.wantRole, tc.wantXML)
		}
	}
	if len(roleNames) != 47 {
		t.Fatalf("roleNames count = %d, want 47", len(roleNames))
	}
	if roleName(RoleButton) != "push button" {
		t.Fatalf("roleName(RoleButton) = %q, want push button", roleName(RoleButton))
	}
	if roleName(Role(999)) != "unknown" {
		t.Fatalf("roleName(unknown) = %q", roleName(Role(999)))
	}
}

func TestUniqueIDWebviewCycleAndDepthGuard(t *testing.T) {
	var nextID, nextInc atomic.Uint64

	// Duplicate IDs degrade to anonymous keys, clear actionNodeID/focusable,
	// yet keep read-only accessibleID; flattened group ID does not pollute counts.
	flatWithDup := &platform.AXNode{
		ID: "onlyFlat", Role: "group", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "onlyFlat", Role: "button", Label: "Real", Checked: -1, Actions: []string{"focus", "press"}},
		},
	}
	dup1 := &platform.AXNode{ID: "dup", Role: "button", Label: "D1", Checked: -1, Actions: []string{"focus", "press"}}
	dup2 := &platform.AXNode{ID: "dup", Role: "button", Label: "D2", Checked: -1, Actions: []string{"focus", "press"}}
	web := &platform.AXNode{
		ID: "wv", Role: "webview", Checked: -1,
		Children: []*platform.AXNode{{ID: "onlyFlat", Role: "button", Checked: -1}},
	}
	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{flatWithDup, dup1, dup2, web, nil},
	}
	ws, keys, _ := buildWindowSnapshot(1, 1, 1, 1, root, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	if len(ws.nodes) != 4 {
		t.Fatalf("node count = %d, want 4 (win + Real + 2 dups)", len(ws.nodes))
	}
	realNode := findPubByID(ws, "onlyFlat")
	if realNode == nil || realNode.actionNodeID != "onlyFlat" || !realNode.focusable {
		t.Fatalf("flattened group ID polluted unique target: %+v", realNode)
	}
	if found := findUniqueAXNodeByID(root, "onlyFlat"); found == nil || found.Label != "Real" {
		t.Fatalf("findUniqueAXNodeByID(onlyFlat) = %+v, want Real", found)
	}
	if found := findUniqueAXNodeByID(root, "dup"); found != nil {
		t.Fatalf("findUniqueAXNodeByID(dup) = %+v, want nil", found)
	}
	dupPubCount := 0
	for _, pn := range ws.nodes {
		if pn.accessibleID == "dup" {
			dupPubCount++
			if pn.actionNodeID != "" || pn.focusable {
				t.Fatalf("duplicate ID remained writable/focusable: %+v", pn)
			}
		}
	}
	if dupPubCount != 2 {
		t.Fatalf("duplicate accessibleID count = %d, want 2", dupPubCount)
	}
	if _, hasRawDup := keys[nodeKey{hasRawID: true, rawID: "dup"}]; hasRawDup {
		t.Fatal("duplicate ID stored under raw nodeKey")
	}

	// Cycle guard across all three traversals (scanUniqueIDs, buildNode, findUniqueAXNodeByID).
	cycChild := &platform.AXNode{ID: "cyc", Role: "group", Label: "Loop", Checked: -1}
	cycRoot := &platform.AXNode{ID: "cwin", Role: "window", Checked: -1, Children: []*platform.AXNode{cycChild}}
	cycChild.Children = []*platform.AXNode{cycRoot, cycChild}
	cycWS, _, _ := buildWindowSnapshot(1, 2, 1, 1, cycRoot, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	if len(cycWS.nodes) != 2 {
		t.Fatalf("cycle node count = %d, want 2", len(cycWS.nodes))
	}
	if got := findUniqueAXNodeByID(cycRoot, "cyc"); got != cycChild {
		t.Fatalf("findUniqueAXNodeByID on cyclic tree = %+v", got)
	}

	// Depth guard isomorphism: flattened group and table wrapper both increment depth.
	// Build a chain ending at depth 256 (included) and depth 257 (excluded).
	buildDepthChain := func(useFlatten, useTable bool) *platform.AXNode {
		leaf257 := &platform.AXNode{ID: "d257", Role: "button", Label: "TooDeep", Checked: -1}
		leaf256 := &platform.AXNode{ID: "d256", Role: "button", Label: "Edge", Checked: -1, Children: []*platform.AXNode{leaf257}}
		cur := leaf256
		for depth := maxTreeDepth - 1; depth >= 1; depth-- {
			switch {
			case useTable && depth == 1:
				tbl := &platform.AXNode{ID: "tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{cur}}
				cur = tbl
			case useFlatten:
				cur = &platform.AXNode{Role: "group", Checked: -1, Children: []*platform.AXNode{cur}}
			default:
				cur = &platform.AXNode{Role: "group", Label: "L", Checked: -1, Children: []*platform.AXNode{cur}}
			}
		}
		if useTable {
			// Insert table wrapper chain at depth 1..2 with a row at depth 256 so PlanTable marks wrappers.
			row256 := &platform.AXNode{ID: "r256", Role: "row", Checked: -1, Children: []*platform.AXNode{leaf257}}
			inner := row256
			for depth := maxTreeDepth - 1; depth >= 1; depth-- {
				inner = &platform.AXNode{Role: "group", Checked: -1, Children: []*platform.AXNode{inner}}
			}
			return &platform.AXNode{ID: "troot", Role: "table", Checked: -1, Children: []*platform.AXNode{inner}}
		}
		return &platform.AXNode{ID: "droot", Role: "window", Checked: -1, Children: []*platform.AXNode{cur}}
	}

	for _, tc := range []struct {
		name       string
		useFlatten bool
		useTable   bool
		wantID     string
	}{
		{"plain", false, false, "d256"},
		{"flattened_groups", true, false, "d256"},
		{"table_wrappers", false, true, "r256"},
	} {
		tree := buildDepthChain(tc.useFlatten, tc.useTable)
		counts := scanUniqueIDs(tree)
		if counts[tc.wantID] != 1 || counts["d257"] != 0 {
			t.Fatalf("%s scanUniqueIDs: %s=%d d257=%d", tc.name, tc.wantID, counts[tc.wantID], counts["d257"])
		}
		wsD, _, _ := buildWindowSnapshot(1, 3, 1, 1, tree, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
		if findPubByID(wsD, tc.wantID) == nil || findPubByID(wsD, "d257") != nil {
			t.Fatalf("%s buildWindowSnapshot depth boundary mismatch", tc.name)
		}
		if findUniqueAXNodeByID(tree, tc.wantID) == nil || findUniqueAXNodeByID(tree, "d257") != nil {
			t.Fatalf("%s findUniqueAXNodeByID depth boundary mismatch", tc.name)
		}
	}
}

func TestAnonymousGroupFlattenSemanticGuards(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	child := func(id string, x float32) *platform.AXNode {
		return &platform.AXNode{ID: id, Role: "button", Label: id, X: x, Y: 10, W: 20, H: 20, Checked: -1}
	}

	// Flattenable anonymous group preserves parent physical origin and reindexes siblings.
	flattenable := &platform.AXNode{
		ID: "flat", Role: "group", X: 5, Y: 5, W: 80, H: 40, Checked: -1,
		Children: []*platform.AXNode{child("a", 20), child("b", 50)},
	}
	// Disabled group with Actions is still flattenable per guard 5 (!Disabled && len(Actions) > 0).
	disabledWithActions := &platform.AXNode{
		ID: "disFlat", Role: "group", Disabled: true, Actions: []string{"press"}, Checked: -1,
		Children: []*platform.AXNode{child("c", 80)},
	}
	// Semantically disabled group advertising "focus" must NOT be flattened.
	disabledWithFocus := &platform.AXNode{
		ID: "disFocus", Role: "group", Disabled: true, Actions: []string{"focus"}, Checked: -1,
	}
	if shouldFlattenGroup(disabledWithFocus, false) {
		t.Fatal("disabled group with focus action must not flatten")
	}
	container := &platform.AXNode{
		ID: "box", Role: "group", Label: "Box", X: 10, Y: 10, W: 150, H: 60, Checked: -1,
		Children: []*platform.AXNode{flattenable, disabledWithActions},
	}
	win := &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{container}}
	ws, _, _ := buildWindowSnapshot(1, 1, 1, 1, win, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	boxN := findPubByID(ws, "box")
	if len(boxN.children) != 3 {
		t.Fatalf("box children len = %d, want 3 after flattening", len(boxN.children))
	}
	for i, id := range []string{"a", "b", "c"} {
		cn := findPubByID(ws, id)
		if cn.parentID != boxN.id || cn.indexInParent != int32(i) {
			t.Fatalf("child %s parent=%d index=%d, want parent=%d index=%d", id, cn.parentID, cn.indexInParent, boxN.id, i)
		}
	}
	aN := findPubByID(ws, "a")
	if aN.parentRect != (rectI32{x: 10, y: 0, w: 20, h: 20}) {
		t.Fatalf("flattened child parentRect = %+v, want relative to box (10,10)", aN.parentRect)
	}

	// Multiselectable alone does not block flattening of an anonymous group.
	multiFlat := &platform.AXNode{Role: "group", Multiselectable: true, Checked: -1}
	if !shouldFlattenGroup(multiFlat, false) {
		t.Fatal("multiselectable-only anonymous group must flatten")
	}
	// All explicit container semantic preservation guards prevent flattening.
	guards := []struct {
		name string
		grp  *platform.AXNode
	}{
		{"label", &platform.AXNode{Role: "group", Label: "Named", Checked: -1}},
		{"count", &platform.AXNode{Role: "group", Count: new(2), Checked: -1}},
		{"label_relation", &platform.AXNode{Role: "group", LabelFromRelation: true, LabelledByIDs: []string{"l1"}, Checked: -1}},
		{"desc_relation", &platform.AXNode{Role: "group", DescFromRelation: true, DescribedByIDs: []string{"d1"}, Checked: -1}},
		{"guard1_focused", &platform.AXNode{Role: "group", Focused: true, Checked: -1}},
		{"guard1_active_desc", &platform.AXNode{Role: "group", ActiveDescendantID: "x", Checked: -1}},
		{"guard2_live", &platform.AXNode{Role: "group", Live: "polite", Checked: -1}},
		{"guard2_live_off", &platform.AXNode{Role: "group", Live: "off", Checked: -1}},
		{"guard2_atomic", &platform.AXNode{Role: "group", LiveAtomic: true, Checked: -1}},
		{"guard3_scroller", &platform.AXNode{Role: "group", Scroller: true, Checked: -1}},
		{"guard4_description", &platform.AXNode{Role: "group", Description: "Help", Checked: -1}},
		{"guard5_enabled_actions", &platform.AXNode{Role: "group", Actions: []string{"focus"}, Checked: -1}},
		{"guard6_modal", &platform.AXNode{Role: "group", Modal: true, Checked: -1}},
		{"guard6_busy", &platform.AXNode{Role: "group", Busy: true, Checked: -1}},
		{"guard6_invalid", &platform.AXNode{Role: "group", Invalid: true, Checked: -1}},
		{"expanded", &platform.AXNode{Role: "group", Expanded: new(false), Checked: -1}},
		{"has_popup", &platform.AXNode{Role: "group", HasPopup: "menu", Checked: -1}},
		{"selected", &platform.AXNode{Role: "group", Selected: true, Checked: -1}},
		{"checked_0", &platform.AXNode{Role: "group", Checked: 0}},
	}
	for _, tc := range guards {
		if shouldFlattenGroup(tc.grp, false) {
			t.Errorf("guard %s failed: anonymous group was flattened", tc.name)
		}
	}
	if shouldFlattenGroup(&platform.AXNode{Role: "group", Checked: -1}, true) {
		t.Error("root group must never flatten")
	}
}

func TestTableWrapperPassthroughAndScrollerCoords(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	rowIn := &platform.AXNode{
		ID: "r0", Role: "row", Index: new(0), Selected: true, X: 10, Y: 25, W: 100, H: 20, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "c0", Role: "cell", X: 10, Y: 25, W: 50, H: 20, Checked: -1, Children: []*platform.AXNode{
				{ID: "rowBtn", Role: "button", Label: "Edit", X: 12, Y: 27, W: 20, H: 16, Checked: -1},
			}},
		},
	}
	rowOut := &platform.AXNode{ID: "r1", Role: "row", Index: new(1), X: 10, Y: 300, W: 100, H: 20, Checked: -1}
	dataList := &platform.AXNode{
		ID: "dl", Role: "list", Focused: true, Count: new(50), X: 10, Y: 20, W: 100, H: 200, Checked: -1,
		Children: []*platform.AXNode{rowIn, rowOut},
	}
	scroller := &platform.AXNode{
		ID: "sc", Role: "scrollarea", Scroller: true, X: 10, Y: 20, W: 100, H: 60, ShiftX: 0, ShiftY: -10, Checked: -1,
		Children: []*platform.AXNode{dataList},
	}
	tbl := &platform.AXNode{
		ID: "tbl", Role: "table", Count: new(10), X: 10, Y: 20, W: 100, H: 60, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "wrap", Role: "group", X: 10, Y: 20, W: 100, H: 60, Checked: -1, Children: []*platform.AXNode{scroller}},
		},
	}
	win := &platform.AXNode{ID: "w", Role: "window", W: 200, H: 200, Checked: -1, Children: []*platform.AXNode{tbl}}
	ws, _, _ := buildWindowSnapshot(1, 1, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)

	tblN := findPubByID(ws, "tbl")
	r0N := findPubByID(ws, "r0")
	r1N := findPubByID(ws, "r1")
	rowBtnN := findPubByID(ws, "rowBtn")
	if findPubByID(ws, "wrap") != nil || findPubByID(ws, "sc") != nil || findPubByID(ws, "dl") != nil {
		t.Fatal("table wrappers/DataList were not passed through")
	}
	if len(tblN.children) != 2 || r0N.parentID != tblN.id || r0N.role != RoleTableRow {
		t.Fatalf("table children=%v r0=%+v", tblN.children, r0N)
	}
	// DataList.Count (50) overrides table.Count (10) on rows and does not leak to button inside cell.
	if sz, ok := attrValue(r0N, "setsize"); !ok || sz != "50" {
		t.Fatalf("r0 setsize = (%q, %v), want 50", sz, ok)
	}
	if pos, ok := attrValue(r0N, "posinset"); !ok || pos != "1" {
		t.Fatalf("r0 posinset = (%q, %v), want 1", pos, ok)
	}
	if _, leaked := attrValue(rowBtnN, "setsize"); leaked {
		t.Fatalf("setsize leaked to non-member button inside table cell: %+v", rowBtnN.attrs)
	}
	// Table merged DataList focus & single selected row projection (r0 becomes focused).
	if !hasStateBit(tblN.states, StateManagesDescendants) || hasStateBit(tblN.states, StateFocused) || !hasStateBit(r0N.states, StateFocused) {
		t.Fatalf("table DataList focus projection failed: tbl=%#v r0=%#v", tblN.states, r0N.states)
	}
	// Scroller clip & shift: r0 logical [10,25..45) clipped to [10,30..90) -> [10,30..45) shifted -10 -> window [10,20,100,15), parent (0,0,100,15).
	if r0N.windowRect != (rectI32{x: 10, y: 20, w: 100, h: 15}) || r0N.parentRect != (rectI32{x: 0, y: 0, w: 100, h: 15}) {
		t.Fatalf("r0 coords = win:%+v parent:%+v", r0N.windowRect, r0N.parentRect)
	}
	if !hasStateBit(r0N.states, StateShowing) || hasStateBit(r1N.states, StateShowing) {
		t.Fatalf("StateShowing wrong: r0=%v r1=%v", hasStateBit(r0N.states, StateShowing), hasStateBit(r1N.states, StateShowing))
	}

	// Fallback to table.Count when DataList.Count is nil, and verify !childVisible fail-closed.
	offChild := &platform.AXNode{ID: "offNested", Role: "button", X: 0, Y: 0, W: 20, H: 20, Checked: -1}
	nestedScroller := &platform.AXNode{
		ID: "nestedSc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 40, H: 40, Checked: -1,
		Children: []*platform.AXNode{offChild},
	}
	invisibleOuter := &platform.AXNode{
		ID: "outerSc", Role: "scrollarea", Scroller: true, X: 500, Y: 500, W: 40, H: 40, Checked: -1,
		Children: []*platform.AXNode{nestedScroller},
	}
	clipRoot := &platform.AXNode{
		ID: "clipRoot", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 100, H: 100, Checked: -1,
		Children: []*platform.AXNode{invisibleOuter},
	}
	tblFallback := &platform.AXNode{
		ID: "tblF", Role: "table", Count: new(12), Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dlF", Role: "list", Multiselectable: true, Checked: -1, Children: []*platform.AXNode{
				{ID: "rf", Role: "row", Checked: -1},
			}},
		},
	}
	// Table wrapper retention (Chromium IsNeutralWithinTable + kIncludeObject):
	// anonymous group still flattens, while a semantic group (Label != "") is
	// retained as RolePanel and keeps forwarding table context (row role,
	// StateSelectable, setsize) to descendants.
	semRow := &platform.AXNode{ID: "semR", Role: "row", Index: new(0), X: 10, Y: 25, W: 100, H: 20, Checked: -1}
	semWrap := &platform.AXNode{
		ID: "semWrap", Role: "group", Label: "GroupA", Count: new(99), X: 10, Y: 20, W: 100, H: 60, Checked: -1,
		Children: []*platform.AXNode{semRow},
	}
	tblSem := &platform.AXNode{
		ID: "tblSem", Role: "table", Count: new(15), X: 10, Y: 20, W: 100, H: 60, Checked: -1,
		Children: []*platform.AXNode{semWrap},
	}
	// Table DataList focus precedence: stale table.ActiveDescendantID must not
	// mask DataList's focused active row; empty table FocusActiveID falls back
	// to DataListActiveDescendant; invalid FocusActiveID keeps focus on table.
	tblStaleMask := &platform.AXNode{
		ID: "tblMask", Role: "table", ActiveDescendantID: "staleRow", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dlMask", Role: "list", Focused: true, ActiveDescendantID: "liveRow", Checked: -1, Children: []*platform.AXNode{
				{ID: "staleRow", Role: "row", Checked: -1},
				{ID: "liveRow", Role: "row", Checked: -1},
			}},
		},
	}
	tblFallbackDL := &platform.AXNode{
		ID: "tblDL", Role: "table", Focused: true, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dlFB", Role: "list", ActiveDescendantID: "fbRow", Checked: -1, Children: []*platform.AXNode{
				{ID: "fbRow", Role: "row", Checked: -1},
			}},
		},
	}
	tblInvalidFocus := &platform.AXNode{
		ID: "tblInv", Role: "table", Focused: true, ActiveDescendantID: "missingRow", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dlInv", Role: "list", ActiveDescendantID: "otherRow", Checked: -1, Children: []*platform.AXNode{
				{ID: "otherRow", Role: "row", Checked: -1},
			}},
		},
	}
	root2 := &platform.AXNode{
		ID: "w2", Role: "window", W: 100, H: 100, Checked: -1,
		Children: []*platform.AXNode{clipRoot, tblFallback, tblSem, tblStaleMask, tblFallbackDL, tblInvalidFocus},
	}
	ws2, _, _ := buildWindowSnapshot(1, 2, 1, 1, root2, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	if hasStateBit(findPubByID(ws2, "offNested").states, StateShowing) {
		t.Fatal("nested scroller inside invisible outer scroller resurrected StateShowing")
	}
	if !hasStateBit(findPubByID(ws2, "tblF").states, StateMultiselectable) {
		t.Fatal("table did not merge DataListMultiselectable")
	}
	if sz, ok := attrValue(findPubByID(ws2, "rf"), "setsize"); !ok || sz != "12" {
		t.Fatalf("fallback table.Count setsize = (%q, %v), want 12", sz, ok)
	}
	semWrapN := findPubByID(ws2, "semWrap")
	semRN := findPubByID(ws2, "semR")
	if semWrapN == nil || semWrapN.role != RolePanel || semWrapN.name != "GroupA" {
		t.Fatalf("semantic table wrapper was not retained as RolePanel: %+v", semWrapN)
	}
	if got := scanUniqueIDs(root2); got["semWrap"] != 1 {
		t.Fatalf("scanUniqueIDs semWrap count = %d, want 1", got["semWrap"])
	}
	if findUniqueAXNodeByID(root2, "semWrap") != semWrap {
		t.Fatal("findUniqueAXNodeByID did not retain semantic table wrapper")
	}
	if semRN == nil || semRN.parentID != semWrapN.id || semRN.role != RoleTableRow || !hasStateBit(semRN.states, StateSelectable) {
		t.Fatalf("row under retained table wrapper lost table semantics: %+v", semRN)
	}

	// Retained rowgroup (RolePanel + xml-roles:rowgroup), retained scrollarea (RoleScrollPane),
	// scrolling group/rowgroup retention, header row inside retained wrapper, and nested
	// Neutral -> Retained -> Neutral -> DataList -> row chain.
	hdrCell := &platform.AXNode{ID: "nr-h0", Role: "columnheader", Label: "Col", X: 10, Y: 0, W: 50, H: 20, Checked: -1}
	hdrRow := &platform.AXNode{ID: "nr-hr", Role: "row", X: 10, Y: 0, W: 100, H: 20, Checked: -1, Children: []*platform.AXNode{hdrCell}}
	hdrRG := &platform.AXNode{ID: "nr-hrg", Role: "rowgroup", Label: "HeaderGroup", X: 10, Y: 0, W: 100, H: 20, Checked: -1, Children: []*platform.AXNode{hdrRow}}

	nestedRow := &platform.AXNode{
		ID: "nr-r0", Role: "row", Index: new(0), X: 10, Y: 25, W: 100, H: 20, Checked: -1,
		Children: []*platform.AXNode{{ID: "nr-c0", Role: "cell", X: 10, Y: 25, W: 50, H: 20, Checked: -1}},
	}
	nestedDL := &platform.AXNode{ID: "nr-dl", Role: "list", Count: new(20), X: 10, Y: 20, W: 100, H: 60, Checked: -1, Children: []*platform.AXNode{nestedRow}}
	nestedNeutralSc := &platform.AXNode{
		ID: "nr-sc", Role: "scrollarea", Scroller: true, ShiftY: -10, X: 10, Y: 20, W: 100, H: 60, Checked: -1,
		Children: []*platform.AXNode{nestedDL},
	}
	nestedRetRG := &platform.AXNode{
		ID: "nr-bodyrg", Role: "rowgroup", Label: "BodyGroup", Count: new(88), X: 10, Y: 20, W: 100, H: 60, Checked: -1,
		Children: []*platform.AXNode{nestedNeutralSc},
	}
	nestedNeutralGrp := &platform.AXNode{ID: "nr-outer", Role: "group", X: 10, Y: 20, W: 100, H: 60, Checked: -1, Children: []*platform.AXNode{nestedRetRG}}
	namedScRow := &platform.AXNode{ID: "nr-r1", Role: "row", Index: new(1), X: 10, Y: 50, W: 100, H: 20, Checked: -1}
	namedSc := &platform.AXNode{
		ID: "nr-namedsc", Role: "scrollarea", Label: "Viewport", Scroller: true, X: 10, Y: 45, W: 100, H: 40, Checked: -1,
		Children: []*platform.AXNode{namedScRow},
	}
	scrollGrpRow := &platform.AXNode{ID: "nr-r2", Role: "row", Index: new(2), X: 10, Y: 70, W: 100, H: 20, Checked: -1}
	scrollGrp := &platform.AXNode{
		ID: "nr-scgrp", Role: "group", Scroller: true, X: 10, Y: 65, W: 100, H: 30, Checked: -1,
		Children: []*platform.AXNode{scrollGrpRow},
	}
	nestedTbl := &platform.AXNode{
		ID: "nr-tbl", Role: "table", X: 0, Y: 0, W: 120, H: 120, Checked: -1,
		Children: []*platform.AXNode{hdrRG, nestedNeutralGrp, namedSc, scrollGrp},
	}
	nestedWin := &platform.AXNode{ID: "nr-win", Role: "window", W: 200, H: 200, Checked: -1, Children: []*platform.AXNode{nestedTbl}}
	ws3, _, _ := buildWindowSnapshot(1, 3, 1, 1, nestedWin, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)

	if findPubByID(ws3, "nr-outer") != nil || findPubByID(ws3, "nr-sc") != nil || findPubByID(ws3, "nr-dl") != nil {
		t.Fatal("neutral wrappers / DataList in nested table chain were not elided")
	}
	hdrRGN := findPubByID(ws3, "nr-hrg")
	bodyRGN := findPubByID(ws3, "nr-bodyrg")
	namedScN := findPubByID(ws3, "nr-namedsc")
	scGrpN := findPubByID(ws3, "nr-scgrp")
	if hdrRGN == nil || hdrRGN.role != RolePanel {
		t.Fatalf("retained header rowgroup = %+v", hdrRGN)
	}
	if xr, ok := attrValue(hdrRGN, "xml-roles"); !ok || xr != "rowgroup" {
		t.Fatalf("rowgroup xml-roles = (%q, %v), want rowgroup", xr, ok)
	}
	if bodyRGN == nil || bodyRGN.role != RolePanel || namedScN == nil || namedScN.role != RoleScrollPane || scGrpN == nil || scGrpN.role != RolePanel {
		t.Fatalf("retained wrappers mismatch: body=%+v namedSc=%+v scGrp=%+v", bodyRGN, namedScN, scGrpN)
	}
	nrTblN := findPubByID(ws3, "nr-tbl")
	if nrTblN.table == nil || nrTblN.table.colHeaders[0] != findPubByID(ws3, "nr-h0").id {
		t.Fatalf("table colHeaders missed header inside retained rowgroup: %+v", nrTblN.table)
	}
	nrR0 := findPubByID(ws3, "nr-r0")
	if nrR0 == nil || nrR0.parentID != bodyRGN.id || nrR0.role != RoleTableRow {
		t.Fatalf("nested row lost parent/role: %+v", nrR0)
	}
	if sz, ok := attrValue(nrR0, "setsize"); !ok || sz != "20" {
		t.Fatalf("nested row setsize = (%q, %v), want 20 (DataList.Count, not bodyrg Count=88)", sz, ok)
	}
	if findPubByID(ws3, "nr-r1").role != RoleTableRow || findPubByID(ws3, "nr-r2").role != RoleTableRow {
		t.Fatal("rows under retained scrollarea / scrolling group lost RoleTableRow")
	}
	idCounts3 := scanUniqueIDs(nestedWin)
	for _, kept := range []string{"nr-hrg", "nr-bodyrg", "nr-namedsc", "nr-scgrp", "nr-r0", "nr-r1", "nr-r2"} {
		if idCounts3[kept] != 1 {
			t.Errorf("scanUniqueIDs[%q] = %d, want 1", kept, idCounts3[kept])
		}
		if findUniqueAXNodeByID(nestedWin, kept) == nil {
			t.Errorf("findUniqueAXNodeByID(%q) = nil, want non-nil", kept)
		}
	}
	for _, elided := range []string{"nr-outer", "nr-sc", "nr-dl"} {
		if idCounts3[elided] != 0 || findUniqueAXNodeByID(nestedWin, elided) != nil {
			t.Errorf("elided wrapper %q remained visible to ID lookup", elided)
		}
	}
	if sz, ok := attrValue(semRN, "setsize"); !ok || sz != "15" {
		t.Fatalf("row under retained wrapper setsize = (%q, %v), want table.Count 15 (not wrapper Count 99)", sz, ok)
	}
	// Verify DataList focus precedence and invalid FocusActiveID preservation.
	if hasStateBit(findPubByID(ws2, "staleRow").states, StateFocused) || !hasStateBit(findPubByID(ws2, "liveRow").states, StateFocused) || !hasStateBit(findPubByID(ws2, "tblMask").states, StateManagesDescendants) {
		t.Fatal("stale table.ActiveDescendantID masked DataList focused row")
	}
	if !hasStateBit(findPubByID(ws2, "fbRow").states, StateFocused) || !hasStateBit(findPubByID(ws2, "tblDL").states, StateManagesDescendants) {
		t.Fatal("table FocusActiveID empty fallback to DataListActiveDescendant failed")
	}
	if !hasStateBit(findPubByID(ws2, "tblInv").states, StateFocused) || hasStateBit(findPubByID(ws2, "otherRow").states, StateFocused) {
		t.Fatal("invalid table FocusActiveID did not keep focus on table container")
	}
	// Overflow shift triggers EnterScroller fail-closed path.
	overflowSc := &platform.AXNode{
		ID: "ov", Role: "scrollarea", Scroller: true, ShiftX: float32(math.Inf(1)), X: 0, Y: 0, W: 40, H: 40, Checked: -1,
		Children: []*platform.AXNode{{ID: "ovChild", Role: "button", X: 0, Y: 0, W: 20, H: 20, Checked: -1}},
	}
	wsOv, _, _ := buildWindowSnapshot(1, 3, 1, 1, &platform.AXNode{ID: "w3", Role: "window", Checked: -1, Children: []*platform.AXNode{overflowSc}}, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	if hasStateBit(findPubByID(wsOv, "ovChild").states, StateShowing) {
		t.Fatal("non-finite scroller shift failed to close child visibility")
	}
}

func TestActiveDescendantLiveOffAndSwitchStates(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btnOff", Role: "button", Label: "Off", Checked: 0},
			{ID: "btnT", Role: "button", Label: "Toggle", Checked: 1},
			{ID: "btnMix", Role: "button", Label: "Mixed", Checked: 2},
			{ID: "sw", Role: "switch", Label: "Dark", Checked: 1},
			{ID: "swMix", Role: "switch", Label: "Mix", Checked: 2},
			{ID: "radMix", Role: "radio", Label: "Rad", Checked: 2},
			{ID: "chkMix", Role: "checkbox", Label: "Chk", Checked: 2},
			{ID: "chkOn", Role: "checkbox", Label: "On", Checked: 1},
			{ID: "mrad", Role: "menuitemradio", Label: "MR", Checked: 1, Index: new(1), Count: new(3)},
			{ID: "roTF", Role: "textfield", Label: "RO", ReadOnly: true, Required: true, Invalid: true, Busy: true, Multiline: true, Placeholder: "a\x00b", ValueText: "v\xff", HasPopup: "listbox", Checked: -1},
			{ID: "secRW", Role: "textfield", Label: "PW", Secure: true, ValueText: "secret", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "secRO", Role: "textfield", Label: "PWRO", Secure: true, ReadOnly: true, ValueText: "secret", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "secDerivedRO", Role: "textfield", Label: "PWDER", Secure: true, Checked: -1, Actions: []string{"focus"}},
			{ID: "dlg", Role: "dialog", Modal: true, Checked: -1},
			{ID: "tree", Role: "tree", Focused: true, Orientation: "vertical", Checked: -1, Children: []*platform.AXNode{
				{ID: "ti", Role: "treeitem", Label: "Node", Selected: true, Expanded: new(true), Level: 2, Checked: -1},
			}},
			{ID: "selfAD", Role: "combobox", Editable: true, Focused: true, ActiveDescendantID: "selfAD", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "dupAD", Role: "combobox", Editable: true, Focused: true, ActiveDescendantID: "dupOpt", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "dupOpt", Role: "option", Checked: -1},
			{ID: "dupOpt", Role: "option", Checked: -1},
			{ID: "search", Role: "searchbox", Focused: true, ActiveDescendantID: "opt1", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "opt1", Role: "option", Label: "Opt1", Checked: -1},
			{ID: "staticList", Role: "list", Count: new(4), Checked: -1, Children: []*platform.AXNode{
				{ID: "li", Role: "listitem", Label: "Item", Checked: -1},
				{ID: "srow", Role: "row", Label: "SRow", Checked: -1},
				{ID: "nestedNonColl", Role: "group", Label: "Sub", Checked: -1, Children: []*platform.AXNode{
					{ID: "nestedOpt", Role: "option", Checked: -1},
				}},
				{ID: "nestedList", Role: "list", Checked: -1, Children: []*platform.AXNode{
					{ID: "nestedRow", Role: "row", Checked: -1},
				}},
			}},
			{ID: "grid", Role: "grid", Orientation: "horizontal", Checked: -1, Children: []*platform.AXNode{
				{ID: "gr", Role: "row", Checked: -1, Children: []*platform.AXNode{
					{ID: "gc", Role: "gridcell", Checked: -1},
				}},
			}},
			{ID: "alertBox", Role: "alert", LiveAtomic: true, Checked: -1, Children: []*platform.AXNode{
				{ID: "inAlert", Role: "statictext", Label: "Boom", Checked: -1},
				{ID: "offZone", Role: "status", Live: "off", Checked: -1, Children: []*platform.AXNode{
					{ID: "inOff", Role: "statictext", Label: "Quiet", Checked: -1},
				}},
				{ID: "alertPolite", Role: "group", Live: "polite", Checked: -1, Children: []*platform.AXNode{
					{ID: "alertPoliteKid", Role: "statictext", Label: "Nested", Checked: -1},
				}},
			}},
			{ID: "politeRoot", Role: "group", Live: "polite", Checked: -1, Children: []*platform.AXNode{
				{ID: "politeAtomic", Role: "group", LiveAtomic: true, Checked: -1, Children: []*platform.AXNode{
					{ID: "politeAtomicKid", Role: "statictext", Label: "Child", Checked: -1},
				}},
				{ID: "politeOff", Role: "group", Live: "off", Checked: -1, Children: []*platform.AXNode{
					{ID: "politeOffKid", Role: "statictext", Label: "Muted", Checked: -1},
				}},
			}},
			{ID: "soloAtomic", Role: "group", LiveAtomic: true, Checked: -1, Children: []*platform.AXNode{
				{ID: "soloAtomicKid", Role: "statictext", Label: "SoloKid", Checked: -1},
			}},
			{ID: "hdr", Role: "columnheader", SortDirection: "ascending", Checked: -1},
			{ID: "nonMemIdx", Role: "statictext", Index: new(2), Count: new(5), Checked: -1},
			{ID: "negIdxNonMem", Role: "statictext", Index: new(-1), Count: new(5), Checked: -1},
			{ID: "negIdxRow", Role: "row", Index: new(-2), Count: new(5), Checked: -1},
		},
	}
	ws, _, focusedFieldID := buildWindowSnapshot(1, 1, 1, 1, root, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	if focusedFieldID != "search" {
		// selfAD/dupAD came earlier; check original focused IsTextFieldLike unique ID capture.
		if focusedFieldID != "selfAD" {
			t.Fatalf("focusedFieldID = %q, want selfAD or search", focusedFieldID)
		}
	}
	if !hasStateBit(findPubByID(ws, "win").states, StateActive) {
		t.Fatal("window missing StateActive")
	}
	if hasStateBit(findPubByID(ws, "btnOff").states, StatePressed) || hasStateBit(findPubByID(ws, "btnOff").states, StateIndeterminate) || hasStateBit(findPubByID(ws, "btnOff").states, StateCheckable) {
		t.Fatal("unchecked toggle button must clear Pressed/Indeterminate/Checkable")
	}
	if !hasStateBit(findPubByID(ws, "btnT").states, StatePressed) || hasStateBit(findPubByID(ws, "btnT").states, StateCheckable) {
		t.Fatal("toggle button must expose StatePressed without StateCheckable")
	}
	btnMix := findPubByID(ws, "btnMix")
	if !hasStateBit(btnMix.states, StateIndeterminate) || hasStateBit(btnMix.states, StatePressed) || hasStateBit(btnMix.states, StateCheckable) {
		t.Fatalf("tri-state toggle button (Checked=2) must expose StateIndeterminate without Pressed/Checkable: %#v", btnMix.states)
	}
	sw := findPubByID(ws, "sw")
	if !hasStateBit(sw.states, StateCheckable) || !hasStateBit(sw.states, StateChecked) || hasStateBit(sw.states, StatePressed) {
		t.Fatalf("switch state wrong: %#v", sw.states)
	}
	for _, id := range []string{"swMix", "radMix"} {
		n := findPubByID(ws, id)
		if !hasStateBit(n.states, StateCheckable) || hasStateBit(n.states, StateIndeterminate) || hasStateBit(n.states, StateChecked) {
			t.Fatalf("binary role %s mixed check state wrong: %#v", id, n.states)
		}
	}
	if !hasStateBit(findPubByID(ws, "chkMix").states, StateIndeterminate) || !hasStateBit(findPubByID(ws, "chkOn").states, StateChecked) {
		t.Fatal("checkbox tri-state flags wrong")
	}
	roTF := findPubByID(ws, "roTF")
	if !hasStateBit(roTF.states, StateEnabled) || !hasStateBit(roTF.states, StateReadOnly) || hasStateBit(roTF.states, StateEditable) {
		t.Fatal("read-only textfield must keep StateEnabled, set StateReadOnly, and clear StateEditable")
	}
	if !hasStateBit(roTF.states, StateRequired) || !hasStateBit(roTF.states, StateInvalidEntry) || !hasStateBit(roTF.states, StateBusy) || !hasStateBit(roTF.states, StateMultiLine) || !hasStateBit(roTF.states, StateHasPopup) {
		t.Fatalf("roTF states incomplete: %#v", roTF.states)
	}
	if ph, _ := attrValue(roTF, "placeholder-text"); ph != "ab" {
		t.Fatalf("placeholder-text = %q, want sanitized ab", ph)
	}
	if vt, _ := attrValue(roTF, "valuetext"); vt != "v\uFFFD" {
		t.Fatalf("valuetext = %q, want sanitized v\\uFFFD", vt)
	}
	secRW := findPubByID(ws, "secRW")
	if secRW.role != RolePasswordText || hasStateBit(secRW.states, StateReadOnly) || !hasStateBit(secRW.states, StateEditable) || !hasStateBit(secRW.states, StateSingleLine) {
		t.Fatalf("writable secure textfield states wrong: role=%d states=%#v", secRW.role, secRW.states)
	}
	if _, hasVT := attrValue(secRW, "valuetext"); hasVT {
		t.Fatal("secure textfield must not emit valuetext")
	}
	for _, id := range []string{"secRO", "secDerivedRO"} {
		n := findPubByID(ws, id)
		if n.role != RolePasswordText || !hasStateBit(n.states, StateReadOnly) || hasStateBit(n.states, StateEditable) {
			t.Fatalf("read-only secure textfield %s must keep RolePasswordText and StateReadOnly without StateEditable: role=%d states=%#v", id, n.role, n.states)
		}
		if _, hasVT := attrValue(n, "valuetext"); hasVT {
			t.Fatalf("secure textfield %s must not emit valuetext", id)
		}
	}
	if !hasStateBit(findPubByID(ws, "dlg").states, StateModal) {
		t.Fatal("dialog missing StateModal")
	}
	tree := findPubByID(ws, "tree")
	ti := findPubByID(ws, "ti")
	if !hasStateBit(tree.states, StateVertical) || !hasStateBit(tree.states, StateManagesDescendants) || hasStateBit(tree.states, StateFocused) || !hasStateBit(ti.states, StateFocused) {
		t.Fatal("tree single-selected fallback projection failed")
	}
	if !hasStateBit(ti.states, StateExpandable) || !hasStateBit(ti.states, StateExpanded) || !hasStateBit(ti.states, StateSelectable) || !hasStateBit(ti.states, StateSelected) {
		t.Fatal("treeitem states wrong")
	}
	if lv, _ := attrValue(ti, "level"); lv != "2" {
		t.Fatalf("treeitem level = %q, want 2", lv)
	}
	// Self-referencing and duplicate-ID ActiveDescendant skip projection and stay focused.
	if !hasStateBit(findPubByID(ws, "selfAD").states, StateFocused) || hasStateBit(findPubByID(ws, "selfAD").states, StateManagesDescendants) {
		t.Fatal("self-referencing ActiveDescendant must skip projection")
	}
	if !hasStateBit(findPubByID(ws, "dupAD").states, StateFocused) || hasStateBit(findPubByID(ws, "dupAD").states, StateManagesDescendants) {
		t.Fatal("duplicate-ID ActiveDescendant must skip projection")
	}
	// Valid projection clears container StateFocused and moves it to opt1.
	if hasStateBit(findPubByID(ws, "search").states, StateFocused) || !hasStateBit(findPubByID(ws, "search").states, StateManagesDescendants) || !hasStateBit(findPubByID(ws, "opt1").states, StateFocused) {
		t.Fatal("search ActiveDescendant projection failed")
	}
	// Static listitem and static list row must not get StateSelectable; gridcell under grid does.
	if hasStateBit(findPubByID(ws, "li").states, StateSelectable) || hasStateBit(findPubByID(ws, "srow").states, StateSelectable) {
		t.Fatal("static listitem/row must not expose StateSelectable")
	}
	if !hasStateBit(findPubByID(ws, "grid").states, StateHorizontal) || !hasStateBit(findPubByID(ws, "gc").states, StateSelectable) {
		t.Fatal("grid orientation or gridcell StateSelectable wrong")
	}
	// Live region defaults + inheritance + explicit "off" cutoff.
	alertN := findPubByID(ws, "alertBox")
	inAlert := findPubByID(ws, "inAlert")
	offZone := findPubByID(ws, "offZone")
	inOff := findPubByID(ws, "inOff")
	if v, _ := attrValue(alertN, "live"); v != "assertive" {
		t.Fatalf("alert live = %q, want assertive", v)
	}
	if v, _ := attrValue(alertN, "atomic"); v != "true" {
		t.Fatalf("alert atomic = %q, want true", v)
	}
	if v, _ := attrValue(inAlert, "container-live"); v != "assertive" {
		t.Fatalf("inAlert container-live = %q, want assertive", v)
	}
	if v, _ := attrValue(inAlert, "container-atomic"); v != "true" {
		t.Fatalf("inAlert container-atomic = %q, want true", v)
	}
	if _, hasLive := attrValue(inAlert, "live"); hasLive {
		t.Fatal("non-live descendant should only expose container-live")
	}
	// Explicit live=off emits live:off and propagates container-live:off to descendants (Core-AAM 1.2).
	// container-atomic inherits orthogonally across nested live boundaries (alertBox -> offZone / alertPolite -> kids).
	politeOff := findPubByID(ws, "politeOff")
	politeOffKid := findPubByID(ws, "politeOffKid")
	for _, n := range []*pubNode{offZone, politeOff} {
		if v, ok := attrValue(n, "live"); !ok || v != "off" {
			t.Fatalf("explicit live=off node %s live = (%q, %v), want off", n.accessibleID, v, ok)
		}
		if v, ok := attrValue(n, "container-live"); !ok || v != "off" {
			t.Fatalf("explicit live=off node %s container-live = (%q, %v), want off", n.accessibleID, v, ok)
		}
		if _, ok := attrValue(n, "atomic"); ok {
			t.Fatalf("explicit live=off node %s unexpectedly emitted atomic", n.accessibleID)
		}
	}
	for _, n := range []*pubNode{inOff, politeOffKid} {
		if _, ok := attrValue(n, "live"); ok {
			t.Fatalf("descendant %s under live=off unexpectedly emitted live", n.accessibleID)
		}
		if v, ok := attrValue(n, "container-live"); !ok || v != "off" {
			t.Fatalf("descendant %s under live=off container-live = (%q, %v), want off", n.accessibleID, v, ok)
		}
		if _, ok := attrValue(n, "atomic"); ok {
			t.Fatalf("descendant %s under live=off unexpectedly emitted atomic", n.accessibleID)
		}
	}
	for _, n := range []*pubNode{offZone, inOff, findPubByID(ws, "alertPolite"), findPubByID(ws, "alertPoliteKid")} {
		if v, ok := attrValue(n, "container-atomic"); !ok || v != "true" {
			t.Fatalf("node %s under atomic alertBox container-atomic = (%q, %v), want true", n.accessibleID, v, ok)
		}
	}
	for _, id := range []string{"alertPolite", "alertPoliteKid"} {
		if v, ok := attrValue(findPubByID(ws, id), "container-live"); !ok || v != "polite" {
			t.Fatalf("%s container-live = (%q, %v), want polite", id, v, ok)
		}
	}
	for _, n := range []*pubNode{politeOff, politeOffKid} {
		if _, ok := attrValue(n, "container-atomic"); ok {
			t.Fatalf("node %s without atomic ancestor leaked container-atomic", n.accessibleID)
		}
	}
	// Decoupled LiveAtomic: true works with Live=="" standalone and under polite ancestor.
	politeAtomic := findPubByID(ws, "politeAtomic")
	politeAtomicKid := findPubByID(ws, "politeAtomicKid")
	if v, _ := attrValue(politeAtomic, "container-live"); v != "polite" {
		t.Fatalf("politeAtomic container-live = %q, want polite", v)
	}
	if _, hasLive := attrValue(politeAtomic, "live"); hasLive {
		t.Fatal("Live==\"\" && LiveAtomic==true must not synthesize live attribute")
	}
	if v, _ := attrValue(politeAtomic, "atomic"); v != "true" {
		t.Fatalf("politeAtomic atomic = %q, want true", v)
	}
	if v, _ := attrValue(politeAtomic, "container-atomic"); v != "true" {
		t.Fatalf("politeAtomic container-atomic = %q, want true", v)
	}
	if v, _ := attrValue(politeAtomicKid, "container-live"); v != "polite" {
		t.Fatalf("politeAtomicKid container-live = %q, want polite", v)
	}
	if v, _ := attrValue(politeAtomicKid, "container-atomic"); v != "true" {
		t.Fatalf("politeAtomicKid container-atomic = %q, want true", v)
	}
	soloAtomic := findPubByID(ws, "soloAtomic")
	soloAtomicKid := findPubByID(ws, "soloAtomicKid")
	if v, _ := attrValue(soloAtomic, "atomic"); v != "true" {
		t.Fatalf("soloAtomic atomic = %q, want true", v)
	}
	if v, _ := attrValue(soloAtomic, "container-atomic"); v != "true" {
		t.Fatalf("soloAtomic container-atomic = %q, want true", v)
	}
	if _, hasCL := attrValue(soloAtomic, "container-live"); hasCL {
		t.Fatal("standalone LiveAtomic must not emit container-live")
	}
	if v, _ := attrValue(soloAtomicKid, "container-atomic"); v != "true" {
		t.Fatalf("soloAtomicKid container-atomic = %q, want true", v)
	}
	// setSize must not leak across nested non-collection or inner-collection containers;
	// negative Index values must not emit posinset or trigger setsize.
	for _, id := range []string{"nestedOpt", "nestedRow"} {
		if _, leaked := attrValue(findPubByID(ws, id), "setsize"); leaked {
			t.Fatalf("outer list setsize leaked into %s", id)
		}
	}
	if v, _ := attrValue(findPubByID(ws, "hdr"), "sort"); v != "ascending" {
		t.Fatalf("columnheader sort = %q", v)
	}
	if sz, _ := attrValue(findPubByID(ws, "nonMemIdx"), "setsize"); sz != "5" {
		t.Fatalf("explicit Index node setsize = %q, want 5", sz)
	}
	negNonMem := findPubByID(ws, "negIdxNonMem")
	if _, ok := attrValue(negNonMem, "posinset"); ok {
		t.Fatal("negative Index emitted posinset on non-member")
	}
	if _, ok := attrValue(negNonMem, "setsize"); ok {
		t.Fatal("negative Index triggered setsize on non-member")
	}
	if _, ok := attrValue(findPubByID(ws, "negIdxRow"), "posinset"); ok {
		t.Fatal("negative Index emitted posinset on row")
	}
	if m := attrsMap(nil); !reflect.DeepEqual(m, map[string]string{}) {
		t.Fatalf("attrsMap(nil) = %#v", m)
	}

	// WindowAdapter.focusedFieldID only updates when commitWindowSnapshot returns true.
	mgr := newBusManager(busManagerConfig{
		observeStatus: func(ctx context.Context, _ func(linuxdesktop.ATSPIStatus)) { <-ctx.Done() },
		onExternal:    func() {},
	})
	a := &WindowAdapter{
		mgr: mgr, winID: 1, winEpoch: 50, policyGen: 2, active: true, scale: 1,
		root: &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "tf", Role: "textfield", Focused: true, ActiveDescendantID: "o1", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "o1", Role: "option", Checked: -1},
		}},
	}
	a.publishCurrentTree() // rejected because policyGen/epoch not allowed
	if a.focusedFieldID != "" {
		t.Fatalf("focusedFieldID mutated on rejected commit: %q", a.focusedFieldID)
	}
	mgr.pubMu.Lock()
	mgr.pubState = PubActive
	mgr.policyGen = 2
	mgr.allowedEpochs[50] = &epochBinding{winID: 1, winEpoch: 50, order: 1, queue: newEpochWriteQueue(0, 50)}
	mgr.pubMu.Unlock()
	a.publishCurrentTree()
	if a.focusedFieldID != "tf" {
		t.Fatalf("focusedFieldID after commit = %q, want tf (pre-projection focused textfield)", a.focusedFieldID)
	}
}
