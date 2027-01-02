package win32

import (
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestUIAPatternMasksAllRolesAndEdgeRules(t *testing.T) {
	expTrue := true
	expFalse := false
	min0, max10 := 0.0, 10.0

	const (
		mInvoke = 1 << uiaSlotInvoke
		mToggle = 1 << uiaSlotToggle
		mSel    = 1 << uiaSlotSelection
		mSelItm = 1 << uiaSlotSelectionItem
		mExpCol = 1 << uiaSlotExpandCollapse
		mValue  = 1 << uiaSlotValue
		mRange  = 1 << uiaSlotRangeValue
		mGrid   = 1 << uiaSlotGrid
		mTable  = 1 << uiaSlotTable
		mText2  = 1 << uiaSlotTextProvider2
	)

	// Verify every role in uiaRoleTable (all 65) produces exact expected base mask without panic.
	wantBase := map[string]uint32{
		"button":           mInvoke,
		"link":             mInvoke,
		"colorwell":        mInvoke | mValue,
		"menuitem":         mInvoke,
		"menuitemcheckbox": mInvoke | mToggle,
		"menuitemradio":    mInvoke | mSelItm,
		"checkbox":         mToggle,
		"switch":           mToggle,
		"radio":            mSelItm,
		"listbox":          mSel,
		"option":           mSelItm,
		"tree":             mSel,
		"tablist":          mSel,
		"tab":              mSelItm,
		"treeitem":         mSelItm,
		"table":            mSel | mGrid | mTable,
		"treegrid":         mSel | mGrid | mTable,
		"grid":             mSel | mGrid | mTable,
		"textfield":        mValue | mText2,
		"searchbox":        mValue | mText2,
		"combobox":         mValue,
		"datefield":        mValue,
		"timefield":        mValue,
		"daterangefield":   mValue,
		"spinbutton":       mValue,
	}
	if len(uiaRoleTable) != 65 {
		t.Fatalf("len(uiaRoleTable) = %d, want 65", len(uiaRoleTable))
	}
	for role := range uiaRoleTable {
		node := &platform.AXNode{Role: role, Checked: -1}
		got := uiaComputePatternMask(node, false, uiaCollectionContext{})
		want := uiaNodeChildMask | wantBase[role]
		if got != want {
			t.Errorf("role %q bare mask = %#x, want %#x", role, got, want)
		}
		if got&((1<<uiaSlotScrollPlaceholder)|(1<<uiaSlotScrollItemPlaceholder)|(1<<uiaSlotWindow)) != 0 {
			t.Errorf("role %q lit forbidden non-root slot: %#x", role, got)
		}
	}

	// Root always keeps uiaNodeRootMask regardless of role/actions/range.
	rootNode := &platform.AXNode{
		Role: "button", Checked: 1, Expanded: &expTrue,
		Value: "5", Min: &min0, Max: &max10, Actions: []string{"press", "set_value"},
	}
	if got := uiaComputePatternMask(rootNode, true, uiaCollectionContext{}); got != uiaNodeRootMask {
		t.Fatalf("root mask = %#x, want %#x", got, uiaNodeRootMask)
	}

	// Special static predicates and whitelist rules.
	cases := []struct {
		name      string
		node      platform.AXNode
		parentCtx uiaCollectionContext
		wantExtra uint32
	}{
		{"columnheader_plain", platform.AXNode{Role: "columnheader", Checked: -1}, uiaCollectionContext{}, 0},
		{"columnheader_invalid_sort", platform.AXNode{Role: "columnheader", SortDirection: "other", Checked: -1}, uiaCollectionContext{}, 0},
		{"columnheader_asc", platform.AXNode{Role: "columnheader", SortDirection: "ascending", Checked: -1}, uiaCollectionContext{}, mInvoke},
		{"columnheader_desc", platform.AXNode{Role: "columnheader", SortDirection: "descending", Checked: -1}, uiaCollectionContext{}, mInvoke},
		{"columnheader_press", platform.AXNode{Role: "columnheader", Actions: []string{"press"}, Checked: -1}, uiaCollectionContext{}, mInvoke},
		{"button_checked_toggle", platform.AXNode{Role: "button", Checked: 0}, uiaCollectionContext{}, mInvoke | mToggle},
		{"button_disabled_keeps_mask", platform.AXNode{Role: "button", Disabled: true, Checked: 1, Expanded: &expFalse}, uiaCollectionContext{}, mInvoke | mToggle | mExpCol},
		{"row_dynamic_selected_no_selitem", platform.AXNode{Role: "row", Selected: true, Checked: -1}, uiaCollectionContext{kind: uiaCollList}, 0},
		{"row_in_listbox", platform.AXNode{Role: "row", Checked: -1}, uiaCollectionContext{kind: uiaCollListBox}, mSelItm},
		{"row_in_table_empty", platform.AXNode{Role: "row", Checked: -1}, uiaCollectionContext{kind: uiaCollTable}, mSelItm},
		{
			"row_pure_header_no_selitem",
			platform.AXNode{Role: "row", Checked: -1, Children: []*platform.AXNode{{Role: "columnheader", Checked: -1}}},
			uiaCollectionContext{kind: uiaCollTable},
			0,
		},
		{
			"row_header_plus_cell_has_selitem",
			platform.AXNode{Role: "row", Checked: -1, Children: []*platform.AXNode{
				{Role: "columnheader", Checked: -1},
				{Role: "cell", Checked: -1},
			}},
			uiaCollectionContext{kind: uiaCollTable},
			mSelItm,
		},
		{"row_highlightable", platform.AXNode{Role: "row", HighlightableSuggestion: true, Checked: -1}, uiaCollectionContext{}, mSelItm},
		{"row_action_select", platform.AXNode{Role: "row", Actions: []string{"select"}, Checked: -1}, uiaCollectionContext{}, mSelItm},
		{"row_action_deselect", platform.AXNode{Role: "row", Actions: []string{"deselect"}, Checked: -1}, uiaCollectionContext{}, mSelItm},
		{"gridcell_plain", platform.AXNode{Role: "gridcell", Checked: -1}, uiaCollectionContext{kind: uiaCollTableRow}, 0},
		{"gridcell_gridview", platform.AXNode{Role: "gridcell", GridView: true, Checked: -1}, uiaCollectionContext{kind: uiaCollTableRow}, mSelItm},
		{"gridcell_action_deselect", platform.AXNode{Role: "gridcell", Actions: []string{"deselect"}, Checked: -1}, uiaCollectionContext{}, mSelItm},
		{"slider_no_range", platform.AXNode{Role: "slider", Value: "5", Checked: -1}, uiaCollectionContext{}, 0},
		{"slider_bad_value", platform.AXNode{Role: "slider", Value: "NaN", Min: &min0, Max: &max10, Checked: -1}, uiaCollectionContext{}, 0},
		{"slider_valid_range", platform.AXNode{Role: "slider", Value: "5", Min: &min0, Max: &max10, Checked: -1}, uiaCollectionContext{}, mRange},
		{"combobox_readonly_no_text2", platform.AXNode{Role: "combobox", Checked: -1}, uiaCollectionContext{}, mValue},
		{"combobox_editable_has_text2", platform.AXNode{Role: "combobox", Editable: true, Checked: -1}, uiaCollectionContext{}, mValue | mText2},
		{"spinbutton_valid_range", platform.AXNode{Role: "spinbutton", Value: "5", Min: &min0, Max: &max10, Checked: -1}, uiaCollectionContext{}, mValue | mRange},
		{"progressbar_valid_range", platform.AXNode{Role: "progressbar", Value: "2", Min: &min0, Max: &max10, Checked: -1}, uiaCollectionContext{}, mRange},
		{"separator_valid_range", platform.AXNode{Role: "separator", Value: "3", Min: &min0, Max: &max10, Checked: -1}, uiaCollectionContext{}, mRange},
		{"non_expandable_role_ignored", platform.AXNode{Role: "group", Expanded: &expTrue, Checked: -1}, uiaCollectionContext{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := uiaComputePatternMask(&tc.node, false, tc.parentCtx)
			want := uiaNodeChildMask | tc.wantExtra
			if got != want {
				t.Fatalf("got mask %#x, want %#x", got, want)
			}
		})
	}
}

func TestUIAAxplanPredicateReplacements(t *testing.T) {
	// Binary role checked=2 normalizes to unchecked (0 -> "false").
	for _, role := range []string{"switch", "radio", "menuitemradio"} {
		props := uiaBuildNodeProps(&platform.AXNode{Role: role, Checked: 2}, false, uiaCollectionContext{}, false)
		if props.ariaProperties != "checked=false" {
			t.Errorf("%s checked=2 ariaProperties = %q, want checked=false", role, props.ariaProperties)
		}
		pat := uiaBuildPatternState(&platform.AXNode{Role: role, Checked: 2})
		if pat.checked != 0 || pat.isSelected() {
			t.Errorf("%s checked=2 pattern state = %+v, want checked=0 unselected", role, pat)
		}
	}
	// Explicit Live=="off" stays UIA LiveSetting Off (0) even on status/alert (D4622).
	for _, role := range []string{"status", "alert"} {
		if v, ok := uiaResolveLiveSetting(&platform.AXNode{Role: role, Live: "off"}); !ok || v != uiaLiveSettingOff {
			t.Errorf("%s Live=off got (%d, %v), want (0, true)", role, v, ok)
		}
	}
}

func TestUIACollectionPropagationResetAndPatternMaskReplace(t *testing.T) {
	// 1. Nested containers, table->list(Multiselectable)->row, row->cell->list,
	// tree->treeitem->treeitem, menu->group->menuitemradio, listbox->scrollarea->row,
	// and role mismatch isolation.
	cnt7 := 7
	build := func() *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 800, H: 600, Checked: -1,
			Children: []*platform.AXNode{
				{
					ID: "tbl", Role: "table", Count: &cnt7, W: 400, H: 200, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "tbl-list", Role: "list", Multiselectable: true, W: 400, H: 200, Checked: -1,
							Children: []*platform.AXNode{
								{
									ID: "tbl-row", Role: "row", Selected: true, W: 400, H: 30, Checked: -1,
									Children: []*platform.AXNode{
										{ID: "tbl-gc", Role: "gridcell", GridView: true, Selected: true, W: 100, H: 30, Checked: -1},
										{
											ID: "tbl-cell", Role: "cell", W: 100, H: 30, Checked: -1,
											Children: []*platform.AXNode{
												{ID: "cell-list", Role: "list", Label: "Inner", W: 80, H: 20, Checked: -1},
											},
										},
									},
								},
							},
						},
					},
				},
				{
					ID: "lb", Role: "listbox", W: 200, H: 100, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "lb-sc", Role: "scrollarea", W: 200, H: 100, Checked: -1,
							Children: []*platform.AXNode{
								{ID: "lb-row", Role: "row", Selected: true, W: 200, H: 24, Checked: -1},
								{ID: "lb-wrong", Role: "radio", Checked: 1, W: 200, H: 24},
							},
						},
					},
				},
				{
					ID: "tr", Role: "tree", Count: &cnt7, W: 200, H: 100, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "ti1", Role: "treeitem", Selected: true, W: 200, H: 24, Checked: -1,
							Children: []*platform.AXNode{
								{ID: "ti2", Role: "treeitem", Selected: true, W: 200, H: 24, Checked: -1},
							},
						},
					},
				},
				{
					ID: "mn", Role: "menu", W: 150, H: 100, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "mg", Role: "group", Label: "Choice", W: 150, H: 60, Checked: -1,
							Children: []*platform.AXNode{
								{ID: "mr1", Role: "menuitemradio", Checked: 1, W: 150, H: 24},
							},
						},
					},
				},
				{
					ID: "tl", Role: "tablist", W: 150, H: 40, Checked: -1,
					Children: []*platform.AXNode{{ID: "tab1", Role: "tab", Selected: true, Checked: -1}},
				},
				{
					ID: "rg", Role: "radiogroup", W: 150, H: 40, Checked: -1,
					Children: []*platform.AXNode{{ID: "rad1", Role: "radio", Checked: 1}},
				},
				{
					ID: "tg", Role: "treegrid", W: 200, H: 60, Checked: -1,
					Children: []*platform.AXNode{{ID: "tgr", Role: "row", Selected: true, Checked: -1}},
				},
			},
		}
	}

	tree := newUIATree()
	tree.apply(build(), 800, 600, false, true)
	byID := func(id string) *uiaNodeRecord {
		rec := tree.nodes[uiaNodeKey{id: id}]
		if rec == nil {
			t.Fatalf("missing node %q", id)
		}
		return rec
	}

	// table->list(Multiselectable)->row inherits multiselectable and attaches to table.
	if byID("tbl-row").selContainer != byID("tbl") || !byID("tbl-row").pat.inMultiselectable {
		t.Fatalf("tbl-row unexpected: container=%v multi=%v", byID("tbl-row").selContainer, byID("tbl-row").pat.inMultiselectable)
	}
	if byID("tbl-gc").selContainer != byID("tbl") || !byID("tbl-gc").pat.inMultiselectable {
		t.Fatalf("tbl-gc unexpected: container=%v multi=%v", byID("tbl-gc").selContainer, byID("tbl-gc").pat.inMultiselectable)
	}
	if len(byID("tbl").selectedItems) != 2 {
		t.Fatalf("len(tbl.selectedItems) = %d, want 2", len(byID("tbl").selectedItems))
	}
	// row->cell->list must NOT be mistaken for a table passthrough list.
	if !byID("cell-list").props.isControl {
		t.Fatal("cell-list was incorrectly treated as table passthrough list")
	}
	// listbox->scrollarea->row attaches to lb; mismatched radio inside listbox is ignored.
	if byID("lb-row").selContainer != byID("lb") || byID("lb-wrong").selContainer != nil || len(byID("lb").selectedItems) != 1 {
		t.Fatalf("listbox propagation unexpected: row=%v wrong=%v count=%d",
			byID("lb-row").selContainer, byID("lb-wrong").selContainer, len(byID("lb").selectedItems))
	}
	// tree->treeitem->treeitem keeps container without leaking SizeOfSet.
	if byID("ti2").selContainer != byID("tr") || byID("ti2").props.hasSizeOfSet || len(byID("tr").selectedItems) != 2 {
		t.Fatalf("tree propagation unexpected: container=%v hasSize=%v count=%d",
			byID("ti2").selContainer, byID("ti2").props.hasSizeOfSet, len(byID("tr").selectedItems))
	}
	// menu->group->menuitemradio attaches to mn; tablist/radiogroup/treegrid match roles.
	if byID("mr1").selContainer != byID("mn") || len(byID("mn").selectedItems) != 1 {
		t.Fatalf("menu propagation unexpected: container=%v count=%d", byID("mr1").selContainer, len(byID("mn").selectedItems))
	}
	if byID("tab1").selContainer != byID("tl") || byID("rad1").selContainer != byID("rg") || byID("tgr").selContainer != byID("tg") {
		t.Fatal("tablist/radiogroup/treegrid container attachment mismatch")
	}

	// Re-applying identical tree MUST reset selectedItems before collecting (never double!).
	tree.apply(build(), 800, 600, false, false)
	if len(byID("lb").selectedItems) != 1 || len(byID("tr").selectedItems) != 2 || len(byID("mn").selectedItems) != 1 || len(byID("tbl").selectedItems) != 2 {
		t.Fatalf("selectedItems accumulated across frames: lb=%d tr=%d mn=%d tbl=%d",
			len(byID("lb").selectedItems), len(byID("tr").selectedItems), len(byID("mn").selectedItems), len(byID("tbl").selectedItems))
	}

	// PatternMask change (button gaining Checked=0 -> Toggle slot) MUST markReplaced with new runtimeID.
	ptree := newUIATree()
	ptree.apply(&platform.AXNode{
		ID: "win", Role: "window", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{{ID: "b", Role: "button", Label: "Mode", Checked: -1}},
	}, 200, 100, false, true)
	oldRec := ptree.nodes[uiaNodeKey{id: "b"}]
	retired, evs := ptree.apply(&platform.AXNode{
		ID: "win", Role: "window", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{{ID: "b", Role: "button", Label: "Mode", Checked: 0}},
	}, 200, 100, false, false)
	newRec := ptree.nodes[uiaNodeKey{id: "b"}]
	if len(retired) != 1 || retired[0] != oldRec || !oldRec.retired || oldRec.source != nil || newRec.runtimeID == oldRec.runtimeID {
		t.Fatalf("patternMask change did not retire old shell: retired=%v old=%p new=%p", retired, oldRec, newRec)
	}
	if len(evs) < 2 || evs[0].kind != uiaEventStruct || evs[0].structKind != uiaStructChildRemoved ||
		evs[1].kind != uiaEventStruct || evs[1].structKind != uiaStructChildAdded {
		t.Fatalf("patternMask replace events = %+v, want [Removed, Added]", evs)
	}
}

func TestUIAPostDFSEventsSecureAndFirstFrame(t *testing.T) {
	expFalse, expTrue := false, true
	min0, max10 := 0.0, 10.0

	// 1. First frame (!hadContent) must NOT emit PropertyChanged or SelectionItem automation events.
	tree := newUIATree()
	makeFrame := func(opt1Sel, opt2Sel, multi bool, secret string, secure bool, name, val string, ro bool, rv float64, ts int8, exp bool, enabled bool) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", Label: name, W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{
					ID: "lb", Role: "listbox", Multiselectable: multi, W: 200, H: 100, Checked: -1,
					Children: []*platform.AXNode{
						{ID: "opt1", Role: "option", Selected: opt1Sel, Checked: -1},
						{ID: "opt2", Role: "option", Selected: opt2Sel, Checked: -1},
					},
				},
				{ID: "pw", Role: "textfield", Value: secret, Secure: secure, Actions: []string{"set_value"}, Checked: -1},
				{ID: "ed", Role: "textfield", Value: val, ReadOnly: ro, Disabled: !enabled, Actions: []string{"set_value"}, Checked: -1},
				{ID: "sl", Role: "slider", Value: formatFloat(rv), Min: &min0, Max: &max10, ReadOnly: ro, Actions: []string{"set_value"}, Checked: -1},
				{ID: "cb", Role: "checkbox", Checked: ts},
				{ID: "ti", Role: "treeitem", Expanded: new(exp), Checked: -1},
			},
		}
	}
	_, evs := tree.apply(makeFrame(true, false, false, "hunter2", false, "W1", "a", false, 2, 0, false, true), 400, 300, false, false)
	for _, ev := range evs {
		if ev.kind != uiaEventStruct {
			t.Fatalf("first frame emitted non-structural event: %+v", ev)
		}
	}

	// 2. Single-select swap [opt1(true->false), opt2(false->true)] emits ElementSelected(opt2)
	// and ZERO ElementRemovedFromSelection(opt1); Secure false->true leaks NO plaintext!
	_, evs = tree.apply(makeFrame(false, true, false, "secret-now", true, "W2", "b", true, 5, 1, true, false), 400, 300, false, false)
	var sawRemoved, sawSelected, sawName, sawEnabled, sawVal, sawValRO, sawRVal, sawRRO, sawToggle, sawEC bool
	for _, ev := range evs {
		if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDElementRemovedFromSelected {
			sawRemoved = true
		}
		if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDElementSelected && ev.sender.key.id == "opt2" {
			sawSelected = true
		}
		if ev.kind == uiaEventProperty {
			switch ev.propID {
			case uiaPropName:
				sawName = ev.sender == tree.root && ev.oldVal == uiaBSTRProp("W1") && ev.newVal == uiaBSTRProp("W2")
			case uiaPropIsEnabled:
				sawEnabled = ev.sender.key.id == "ed" && ev.oldVal == uiaBoolProp(true) && ev.newVal == uiaBoolProp(false)
			case uiaPropValueValue:
				if ev.sender.key.id == "pw" {
					t.Fatalf("Secure flip leaked Value.Value PropertyChanged: %+v", ev)
				}
				sawVal = ev.sender.key.id == "ed" && ev.oldVal == uiaBSTRProp("a") && ev.newVal == uiaBSTRProp("b")
			case uiaPropValueIsReadOnly:
				if ev.sender.key.id == "ed" {
					sawValRO = true
				}
			case uiaPropRangeValueValue:
				sawRVal = ev.sender.key.id == "sl" && ev.oldVal == uiaR8Prop(2) && ev.newVal == uiaR8Prop(5)
			case uiaPropRangeValueIsReadOnly:
				sawRRO = ev.sender.key.id == "sl"
			case uiaPropToggleState:
				sawToggle = ev.sender.key.id == "cb" && ev.oldVal == uiaI4Prop(0) && ev.newVal == uiaI4Prop(1)
			case uiaPropExpandCollapseState:
				sawEC = ev.sender.key.id == "ti" && ev.oldVal == uiaI4Prop(uiaExpandStateCollapsed) && ev.newVal == uiaI4Prop(uiaExpandStateExpanded)
			}
		}
	}
	if sawRemoved || !sawSelected || !sawName || !sawEnabled || !sawVal || !sawValRO || !sawRVal || !sawRRO || !sawToggle || !sawEC {
		t.Fatalf("post-DFS flags: rem=%v sel=%v name=%v en=%v val=%v valRO=%v rval=%v rro=%v tog=%v ec=%v evs=%+v",
			sawRemoved, sawSelected, sawName, sawEnabled, sawVal, sawValRO, sawRVal, sawRRO, sawToggle, sawEC, evs)
	}

	// 3. Single-select clear (selectedCount == 0) emits ElementRemovedFromSelection,
	// and RangeValue min/max mutations emit exact UIA Property IDs 30049 (Min) / 30050 (Max).
	if uiaPropRangeValueMinimum != 30049 || uiaPropRangeValueMaximum != 30050 {
		t.Fatalf("RangeValue prop IDs reversed: min=%d max=%d, want 30049/30050",
			uiaPropRangeValueMinimum, uiaPropRangeValueMaximum)
	}
	min3, max25 := 3.0, 25.0
	fMinMax := makeFrame(false, false, false, "", true, "W2", "b", true, 5, 1, true, false)
	for _, c := range fMinMax.Children {
		if c.ID == "sl" {
			c.Min, c.Max = &min3, &max25
		}
	}
	_, evs = tree.apply(fMinMax, 400, 300, false, false)
	var sawMin, sawMax bool
	for _, ev := range evs {
		if ev.kind == uiaEventProperty && ev.propID == 30049 && ev.oldVal == uiaR8Prop(0) && ev.newVal == uiaR8Prop(3) {
			sawMin = true
		}
		if ev.kind == uiaEventProperty && ev.propID == 30050 && ev.oldVal == uiaR8Prop(10) && ev.newVal == uiaR8Prop(25) {
			sawMax = true
		}
	}
	if !sawMin || !sawMax {
		t.Fatalf("RangeValue min(30049)/max(30050) events missing: min=%v max=%v evs=%+v", sawMin, sawMax, evs)
	}
	if !slices.ContainsFunc(evs, func(ev uiaQueuedEvent) bool {
		return ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDElementRemovedFromSelected && ev.sender.key.id == "opt2"
	}) {
		t.Fatalf("single-select clear did not emit ElementRemovedFromSelection: %+v", evs)
	}

	// 4. Multi-select full transition table: 0->1, 1->2, 2->1, 1->0, 3->2, 0->2.
	_ = expFalse
	_ = expTrue
	type selEventWant struct {
		id      string
		eventID int32
	}
	makeMulti := func(sel ...string) *platform.AXNode {
		var kids []*platform.AXNode
		for _, id := range []string{"m1", "m2", "m3"} {
			kids = append(kids, &platform.AXNode{
				ID: id, Role: "option", Selected: slices.Contains(sel, id), Checked: -1,
			})
		}
		return &platform.AXNode{
			ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "mlb", Role: "listbox", Multiselectable: true, W: 200, H: 120, Checked: -1, Children: kids},
			},
		}
	}
	for _, tc := range []struct {
		name string
		prev []string
		next []string
		want []selEventWant
	}{
		{
			name: "0_to_1_emits_Selected",
			prev: nil,
			next: []string{"m1"},
			want: []selEventWant{{"m1", uiaEventIDElementSelected}},
		},
		{
			name: "1_to_2_emits_AddedToSelection",
			prev: []string{"m1"},
			next: []string{"m1", "m2"},
			want: []selEventWant{{"m2", uiaEventIDElementAddedToSelection}},
		},
		{
			name: "2_to_3_emits_AddedToSelection",
			prev: []string{"m1", "m2"},
			next: []string{"m1", "m2", "m3"},
			want: []selEventWant{{"m3", uiaEventIDElementAddedToSelection}},
		},
		{
			name: "3_to_2_emits_only_Removed",
			prev: []string{"m1", "m2", "m3"},
			next: []string{"m1", "m2"},
			want: []selEventWant{{"m3", uiaEventIDElementRemovedFromSelected}},
		},
		{
			name: "2_to_1_emits_only_sole_survivor_Selected",
			prev: []string{"m1", "m2"},
			next: []string{"m2"},
			want: []selEventWant{
				{"m2", uiaEventIDElementSelected},
			},
		},
		{
			name: "1_to_0_emits_Removed",
			prev: []string{"m2"},
			next: nil,
			want: []selEventWant{{"m2", uiaEventIDElementRemovedFromSelected}},
		},
		{
			name: "0_to_2_emits_Added_for_both",
			prev: nil,
			next: []string{"m1", "m2"},
			want: []selEventWant{
				{"m1", uiaEventIDElementAddedToSelection},
				{"m2", uiaEventIDElementAddedToSelection},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mtree := newUIATree()
			mtree.apply(makeMulti(tc.prev...), 400, 300, false, true)
			_, gotEvs := mtree.apply(makeMulti(tc.next...), 400, 300, false, false)
			var got []selEventWant
			for _, ev := range gotEvs {
				if ev.kind == uiaEventAutomation {
					got = append(got, selEventWant{id: ev.sender.key.id, eventID: ev.eventID})
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("multi-select %s got=%+v, want=%+v", tc.name, got, tc.want)
			}
		})
	}

	// 5. P1-3 & P1-4: removing a selected sibling down to 1 emits only ElementSelected
	// on the survivor; new selected items inside a stable container emit SelectionItem
	// automation events without PropertyChanged; new containers stay silent.
	t.Run("2_to_1_by_removal_emits_only_Selected", func(t *testing.T) {
		mtree := newUIATree()
		mtree.apply(makeMulti("m1", "m2"), 400, 300, false, true)
		_, gotEvs := mtree.apply(&platform.AXNode{
			ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "mlb", Role: "listbox", Multiselectable: true, W: 200, H: 120, Checked: -1, Children: []*platform.AXNode{
					{ID: "m2", Role: "option", Selected: true, Checked: -1},
				}},
			},
		}, 400, 300, false, false)
		var auto []selEventWant
		for _, ev := range gotEvs {
			if ev.kind == uiaEventAutomation {
				auto = append(auto, selEventWant{id: ev.sender.key.id, eventID: ev.eventID})
			}
		}
		if !slices.Equal(auto, []selEventWant{{"m2", uiaEventIDElementSelected}}) {
			t.Fatalf("2->1 removal auto events = %+v, want [m2:Selected]", auto)
		}
	})
	t.Run("stable_container_new_selected_child", func(t *testing.T) {
		makeWith := func(extraSel, includeExtra bool) *platform.AXNode {
			kids := []*platform.AXNode{{ID: "m1", Role: "option", Selected: false, Checked: -1}}
			if includeExtra {
				kids = append(kids, &platform.AXNode{ID: "mNew", Role: "option", Selected: extraSel, Checked: -1})
			}
			return &platform.AXNode{
				ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
				Children: []*platform.AXNode{{ID: "mlb", Role: "listbox", Multiselectable: true, W: 200, H: 120, Checked: -1, Children: kids}},
			}
		}
		mtree := newUIATree()
		mtree.apply(makeWith(false, false), 400, 300, false, true)
		_, gotEvs := mtree.apply(makeWith(true, true), 400, 300, false, false)
		var auto []selEventWant
		for _, ev := range gotEvs {
			if ev.kind == uiaEventProperty && ev.sender.key.id == "mNew" {
				t.Fatalf("new child emitted unexpected PropertyChanged: %+v", ev)
			}
			if ev.kind == uiaEventAutomation {
				auto = append(auto, selEventWant{id: ev.sender.key.id, eventID: ev.eventID})
			}
		}
		if !slices.Equal(auto, []selEventWant{{"mNew", uiaEventIDElementSelected}}) {
			t.Fatalf("new sole selected auto = %+v, want [mNew:Selected]", auto)
		}
		// Add another selected child into stable container (selectedCount -> 2): emits Added without PropertyChanged.
		_, gotEvs = mtree.apply(&platform.AXNode{
			ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{{ID: "mlb", Role: "listbox", Multiselectable: true, W: 200, H: 120, Checked: -1, Children: []*platform.AXNode{
				{ID: "m1", Role: "option", Selected: false, Checked: -1},
				{ID: "mNew", Role: "option", Selected: true, Checked: -1},
				{ID: "mNew2", Role: "option", Selected: true, Checked: -1},
			}}},
		}, 400, 300, false, false)
		auto = nil
		for _, ev := range gotEvs {
			if ev.kind == uiaEventProperty && ev.sender.key.id == "mNew2" {
				t.Fatalf("new child mNew2 emitted unexpected PropertyChanged: %+v", ev)
			}
			if ev.kind == uiaEventAutomation {
				auto = append(auto, selEventWant{id: ev.sender.key.id, eventID: ev.eventID})
			}
		}
		if !slices.Equal(auto, []selEventWant{{"mNew2", uiaEventIDElementAddedToSelection}}) {
			t.Fatalf("new 2nd selected auto = %+v, want [mNew2:Added]", auto)
		}
	})
	t.Run("standalone_option_without_container", func(t *testing.T) {
		stree := newUIATree()
		stree.apply(&platform.AXNode{
			ID: "win", Role: "window", W: 200, H: 100, Checked: -1,
			Children: []*platform.AXNode{{ID: "solo", Role: "option", Selected: false, Checked: -1}},
		}, 200, 100, false, true)
		_, gotEvs := stree.apply(&platform.AXNode{
			ID: "win", Role: "window", W: 200, H: 100, Checked: -1,
			Children: []*platform.AXNode{{ID: "solo", Role: "option", Selected: true, Checked: -1}},
		}, 200, 100, false, false)
		if !slices.ContainsFunc(gotEvs, func(ev uiaQueuedEvent) bool {
			return ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDElementSelected && ev.sender.key.id == "solo"
		}) {
			t.Fatalf("standalone option select missing ElementSelected: %+v", gotEvs)
		}
	})
}

func formatFloat(v float64) string {
	switch v {
	case 1:
		return "1"
	case 2:
		return "2"
	case 5:
		return "5"
	default:
		return "0"
	}
}

func TestUIAPatternPlannersL1ToL4AndRangeSteps(t *testing.T) {
	// RangeSteps branches: progressbar, inverted/zero span, inf span, <1 span, normal span.
	if s, l := uiaRangeSteps("progressbar", 0, 100); s != 0 || l != 0 {
		t.Fatalf("progressbar steps = (%v, %v)", s, l)
	}
	if s, l := uiaRangeSteps("slider", 10, 10); s != 0 || l != 0 {
		t.Fatalf("zero span steps = (%v, %v)", s, l)
	}
	if s, l := uiaRangeSteps("slider", -math.MaxFloat64, math.MaxFloat64); s != 1 || l != 10 {
		t.Fatalf("inf span steps = (%v, %v)", s, l)
	}
	if s, l := uiaRangeSteps("slider", 0, 0.5); s != 0.05 || l != 0.05 {
		t.Fatalf("sub-1 span steps = (%v, %v)", s, l)
	}
	if s, l := uiaRangeSteps("slider", 0, 5); s != 1 || l != 1 {
		t.Fatalf("span=5 steps = (%v, %v), want (1, 1)", s, l)
	}
	if s, l := uiaRangeSteps("slider", 0, 50); s != 1 || l != 5 {
		t.Fatalf("span=50 steps = (%v, %v), want (1, 5)", s, l)
	}

	// Invoke L3/L4 and action priority press > toggle > select.
	if _, hr := uiaPlanInvoke(&uiaPatternState{disabled: true, busy: true}, ""); hr != hrUIAElementNotEnabled {
		t.Fatalf("invoke disabled hr=%#x", hr)
	}
	if _, hr := uiaPlanInvoke(&uiaPatternState{busy: true, actions: uiaActPress}, "b"); hr != uiaEInvalidOperation {
		t.Fatalf("invoke busy hr=%#x", hr)
	}
	if _, hr := uiaPlanInvoke(&uiaPatternState{actions: uiaActPress}, ""); hr != uiaEInvalidOperation {
		t.Fatalf("invoke empty id hr=%#x", hr)
	}
	if act, hr := uiaPlanInvoke(&uiaPatternState{actions: uiaActPress | uiaActToggle | uiaActSelect}, "b"); hr != 0 || act != "press" {
		t.Fatalf("invoke prio1 = (%q, %#x)", act, hr)
	}
	if act, hr := uiaPlanInvoke(&uiaPatternState{actions: uiaActToggle | uiaActSelect}, "b"); hr != 0 || act != "toggle" {
		t.Fatalf("invoke prio2 = (%q, %#x)", act, hr)
	}
	if act, hr := uiaPlanInvoke(&uiaPatternState{actions: uiaActSelect}, "b"); hr != 0 || act != "select" {
		t.Fatalf("invoke prio3 = (%q, %#x)", act, hr)
	}
	if _, hr := uiaPlanInvoke(&uiaPatternState{}, "b"); hr != uiaEInvalidOperation {
		t.Fatalf("invoke no action hr=%#x", hr)
	}

	// Toggle L3/L4 and priority toggle > press.
	if _, hr := uiaPlanToggle(&uiaPatternState{disabled: true, readOnly: true}, "c"); hr != hrUIAElementNotEnabled {
		t.Fatalf("toggle disabled hr=%#x", hr)
	}
	if _, hr := uiaPlanToggle(&uiaPatternState{readOnly: true, actions: uiaActToggle}, "c"); hr != uiaEInvalidOperation {
		t.Fatalf("toggle readOnly hr=%#x", hr)
	}
	if act, hr := uiaPlanToggle(&uiaPatternState{actions: uiaActToggle | uiaActPress}, "c"); hr != 0 || act != "toggle" {
		t.Fatalf("toggle prio1 = (%q, %#x)", act, hr)
	}
	if act, hr := uiaPlanToggle(&uiaPatternState{actions: uiaActPress}, "c"); hr != 0 || act != "press" {
		t.Fatalf("toggle prio2 = (%q, %#x)", act, hr)
	}
	if _, hr := uiaPlanToggle(&uiaPatternState{actions: uiaActToggle}, ""); hr != uiaEInvalidOperation {
		t.Fatalf("toggle empty id hr=%#x", hr)
	}
	if _, hr := uiaPlanToggle(&uiaPatternState{}, "c"); hr != uiaEInvalidOperation {
		t.Fatalf("toggle no action hr=%#x", hr)
	}

	// Action mask, effectiveValue, toggleState, and expandCollapseState edge helpers.
	allMask := uiaBuildActionMask([]string{"press", "toggle", "select", "deselect", "expand", "collapse", "focus", "set_value"})
	if allMask != uiaActPress|uiaActToggle|uiaActSelect|uiaActDeselect|uiaActExpand|uiaActCollapse|uiaActFocus|uiaActSetValue {
		t.Fatalf("allMask = %#x", allMask)
	}
	if got := (&uiaPatternState{secure: true, value: "pw", valueText: "pw"}).effectiveValue(); got != "" {
		t.Fatalf("secure effectiveValue = %q, want empty", got)
	}
	if got := (&uiaPatternState{value: "raw", valueText: "pretty"}).effectiveValue(); got != "pretty" {
		t.Fatalf("valueText effectiveValue = %q, want pretty", got)
	}
	if got := (&uiaPatternState{checked: -1}).toggleState(); got != 0 {
		t.Fatalf("negative toggleState = %d, want 0", got)
	}
	if got := (&uiaPatternState{hasExpanded: false}).expandCollapseState(); got != uiaExpandStateLeafNode {
		t.Fatalf("leaf expandCollapseState = %d, want 3", got)
	}

	// SelectionItem Select / AddToSelection / RemoveFromSelection.
	if _, _, hr := uiaPlanSelect(&uiaPatternState{disabled: true}, "s"); hr != hrUIAElementNotEnabled {
		t.Fatalf("select disabled hr=%#x", hr)
	}
	if _, _, hr := uiaPlanSelect(&uiaPatternState{busy: true, actions: uiaActSelect}, "s"); hr != uiaEInvalidOperation {
		t.Fatalf("select busy hr=%#x", hr)
	}
	if _, _, hr := uiaPlanSelect(&uiaPatternState{}, "s"); hr != uiaEInvalidOperation {
		t.Fatalf("select no action hr=%#x", hr)
	}
	if act, _, hr := uiaPlanSelect(&uiaPatternState{actions: uiaActToggle}, "s"); hr != 0 || act != "toggle" {
		t.Fatalf("select toggle fallback = (%q, %#x)", act, hr)
	}
	if act, _, hr := uiaPlanSelect(&uiaPatternState{actions: uiaActPress}, "s"); hr != 0 || act != "press" {
		t.Fatalf("select press fallback = (%q, %#x)", act, hr)
	}
	if act, noop, hr := uiaPlanSelect(&uiaPatternState{highlightableSuggestion: true, actions: uiaActSelect}, "s"); hr != 0 || noop || act != "highlight_suggestion" {
		t.Fatalf("select highlight = (%q, %v, %#x)", act, noop, hr)
	}
	if _, noop, hr := uiaPlanSelect(&uiaPatternState{selected: true}, ""); hr != 0 || !noop {
		t.Fatalf("select no-action idempotent = (%v, %#x)", noop, hr)
	}
	if _, _, hr := uiaPlanSelect(&uiaPatternState{selected: false, actions: uiaActSelect}, ""); hr != uiaEInvalidOperation {
		t.Fatalf("select empty id hr=%#x", hr)
	}
	if _, _, hr := uiaPlanAddToSelection(&uiaPatternState{inMultiselectable: false, actions: uiaActSelect}, "o", true, 1); hr != uiaEInvalidOperation {
		t.Fatalf("add single-select conflict hr=%#x", hr)
	}
	if act, noop, hr := uiaPlanAddToSelection(&uiaPatternState{inMultiselectable: true, actions: uiaActSelect}, "o", true, 2); hr != 0 || noop || act != "select" {
		t.Fatalf("add multi-select = (%q, %v, %#x)", act, noop, hr)
	}
	if _, _, hr := uiaPlanAddToSelection(&uiaPatternState{inMultiselectable: true, actions: uiaActSelect}, "", true, 0); hr != uiaEInvalidOperation {
		t.Fatalf("add empty id hr=%#x", hr)
	}
	if _, noop, hr := uiaPlanAddToSelection(&uiaPatternState{inMultiselectable: false, selected: true}, "o", true, 1); hr != 0 || !noop {
		t.Fatalf("add single-select self no-action idempotent = (%v, %#x)", noop, hr)
	}
	if _, _, hr := uiaPlanAddToSelection(&uiaPatternState{disabled: true}, "o", false, 0); hr != hrUIAElementNotEnabled {
		t.Fatalf("add disabled hr=%#x", hr)
	}
	if _, _, hr := uiaPlanAddToSelection(&uiaPatternState{busy: true, actions: uiaActSelect}, "o", false, 0); hr != uiaEInvalidOperation {
		t.Fatalf("add busy hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRemoveFromSelection(&uiaPatternState{disabled: true}, "r"); hr != hrUIAElementNotEnabled {
		t.Fatalf("remove disabled hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRemoveFromSelection(&uiaPatternState{role: "option", selected: true, actions: uiaActDeselect}, ""); hr != uiaEInvalidOperation {
		t.Fatalf("remove empty id hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRemoveFromSelection(&uiaPatternState{role: "option", selected: true}, "o"); hr != uiaEInvalidOperation {
		t.Fatalf("remove selected without deselect hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRemoveFromSelection(&uiaPatternState{role: "radio", actions: uiaActDeselect, checked: 1}, "r"); hr != uiaEInvalidOperation {
		t.Fatalf("remove radio hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRemoveFromSelection(&uiaPatternState{role: "menuitemradio", actions: uiaActDeselect, checked: 1}, "m"); hr != uiaEInvalidOperation {
		t.Fatalf("remove menuitemradio hr=%#x", hr)
	}
	if act, noop, hr := uiaPlanRemoveFromSelection(&uiaPatternState{role: "option", selected: true, actions: uiaActDeselect}, "o"); hr != 0 || noop || act != "deselect" {
		t.Fatalf("remove option = (%q, %v, %#x)", act, noop, hr)
	}
	if _, noop, hr := uiaPlanRemoveFromSelection(&uiaPatternState{role: "option", selected: false}, ""); hr != 0 || !noop {
		t.Fatalf("remove no-action idempotent = (%v, %#x)", noop, hr)
	}

	// ExpandCollapse target-state idempotency (even with zero actions) and LeafNode rejection.
	if _, _, hr := uiaPlanExpandCollapse(&uiaPatternState{disabled: true}, "e", true); hr != hrUIAElementNotEnabled {
		t.Fatalf("expand disabled hr=%#x", hr)
	}
	if _, _, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: false, actions: uiaActExpand}, "e", true); hr != uiaEInvalidOperation {
		t.Fatalf("expand leaf hr=%#x", hr)
	}
	if _, noop, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: true}, "", true); hr != 0 || !noop {
		t.Fatalf("expand already-expanded no-action idempotent = (%v, %#x)", noop, hr)
	}
	if _, noop, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: false}, "", false); hr != 0 || !noop {
		t.Fatalf("collapse already-collapsed no-action idempotent = (%v, %#x)", noop, hr)
	}
	if _, _, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: false, actions: uiaActExpand}, "", true); hr != uiaEInvalidOperation {
		t.Fatalf("expand empty id hr=%#x", hr)
	}
	if _, _, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: false, actions: uiaActCollapse}, "e", true); hr != uiaEInvalidOperation {
		t.Fatalf("expand missing expand action hr=%#x", hr)
	}
	if act, noop, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: false, actions: uiaActExpand}, "e", true); hr != 0 || noop || act != "expand" {
		t.Fatalf("expand = (%q, %v, %#x)", act, noop, hr)
	}
	if _, _, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: true, actions: uiaActExpand}, "e", false); hr != uiaEInvalidOperation {
		t.Fatalf("collapse missing collapse action hr=%#x", hr)
	}
	if act, noop, hr := uiaPlanExpandCollapse(&uiaPatternState{hasExpanded: true, expanded: true, actions: uiaActCollapse}, "e", false); hr != 0 || noop || act != "collapse" {
		t.Fatalf("collapse = (%q, %v, %#x)", act, noop, hr)
	}

	// Value / RangeValue L2 -> L3 -> L4 ordering and -0.0 normalization.
	if hr := uiaPlanSetValue(&uiaPatternState{disabled: true}, "v", false, true); hr != uiaEInvalidArg {
		t.Fatalf("setValue invalid precedes disabled: hr=%#x", hr)
	}
	if hr := uiaPlanSetValue(&uiaPatternState{disabled: true, secure: true}, "v", true, false); hr != hrUIAElementNotEnabled {
		t.Fatalf("setValue disabled precedes L4: hr=%#x", hr)
	}
	if hr := uiaPlanSetValue(&uiaPatternState{secure: true, actions: uiaActSetValue}, "v", true, true); hr != uiaEInvalidOperation {
		t.Fatalf("setValue secure hr=%#x", hr)
	}
	if hr := uiaPlanSetValue(&uiaPatternState{actions: uiaActSetValue}, "", true, true); hr != uiaEInvalidOperation {
		t.Fatalf("setValue empty id hr=%#x", hr)
	}
	if hr := uiaPlanSetValue(&uiaPatternState{actions: uiaActSetValue}, "v", true, false); hr != uiaEInvalidOperation {
		t.Fatalf("setValue no handler hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{disabled: true, hasRange: true, minVal: 0, maxVal: 10}, "r", math.NaN(), true); hr != uiaEInvalidArg {
		t.Fatalf("range NaN hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{disabled: true, hasRange: true, minVal: 0, maxVal: 10}, "r", 11, true); hr != uiaEInvalidArg {
		t.Fatalf("range out-of-bounds hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{role: "progressbar", disabled: true, hasRange: true, minVal: 0, maxVal: 10}, "r", 5, true); hr != hrUIAElementNotEnabled {
		t.Fatalf("range disabled precedes L4: hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{role: "slider", hasRange: true, minVal: 0, maxVal: 10, actions: uiaActSetValue}, "", 5, true); hr != uiaEInvalidOperation {
		t.Fatalf("range empty id hr=%#x", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{role: "slider", hasRange: true, minVal: 0, maxVal: 10, actions: uiaActSetValue}, "r", 5, false); hr != uiaEInvalidOperation {
		t.Fatalf("range no handler hr=%#x", hr)
	}
	if !(&uiaPatternState{secure: true, role: "slider", actions: uiaActSetValue}).rangeIsReadOnly() {
		t.Fatal("secure range must report rangeIsReadOnly=true")
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{role: "slider", secure: true, hasRange: true, minVal: 0, maxVal: 10, actions: uiaActSetValue}, "r", 5, true); hr != uiaEInvalidOperation {
		t.Fatalf("secure range SetValue hr=%#x, want INVALIDOPERATION", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&uiaPatternState{role: "progressbar", hasRange: true, minVal: 0, maxVal: 10, actions: uiaActSetValue}, "r", 5, true); hr != uiaEInvalidOperation {
		t.Fatalf("range progressbar hr=%#x", hr)
	}
	norm, fmtStr, hr := uiaPlanRangeSetValue(&uiaPatternState{role: "slider", hasRange: true, minVal: -10, maxVal: 10, actions: uiaActSetValue}, "r", math.Copysign(0, -1), true)
	if hr != 0 || math.Signbit(norm) || fmtStr != "0" {
		t.Fatalf("range -0.0 = (%v, %q, %#x)", norm, fmtStr, hr)
	}

	// SetFocus rules including root/ActiveDescendant idempotency and background window rejection.
	if _, _, hr := uiaPlanSetFocus(&uiaPatternState{disabled: true}, "f", true, true); hr != hrUIAElementNotEnabled {
		t.Fatalf("setFocus disabled hr=%#x", hr)
	}
	if _, _, hr := uiaPlanSetFocus(&uiaPatternState{busy: true}, "f", true, true); hr != uiaEInvalidOperation {
		t.Fatalf("setFocus busy hr=%#x", hr)
	}
	if disp, noop, hr := uiaPlanSetFocus(&uiaPatternState{actions: uiaActFocus}, "f", true, true); hr != 0 || disp || !noop {
		t.Fatalf("setFocus already focused with focus action must be noop: (%v, %v, %#x)", disp, noop, hr)
	}
	if disp, noop, hr := uiaPlanSetFocus(&uiaPatternState{actions: uiaActFocus}, "f", false, false); hr != 0 || !disp || noop {
		t.Fatalf("setFocus dispatch = (%v, %v, %#x)", disp, noop, hr)
	}
	if disp, noop, hr := uiaPlanSetFocus(&uiaPatternState{}, "", true, true); hr != 0 || disp || !noop {
		t.Fatalf("setFocus root idempotent = (%v, %v, %#x)", disp, noop, hr)
	}
	if _, _, hr := uiaPlanSetFocus(&uiaPatternState{}, "", false, true); hr != uiaEInvalidOperation {
		t.Fatalf("setFocus background root hr=%#x", hr)
	}
}

func TestUIAFindUniqueNodeAndDualTreeTOCTOU(t *testing.T) {
	a := &platform.AXNode{ID: "x", Role: "button", Actions: []string{"press"}, Checked: -1}
	b := &platform.AXNode{ID: "x", Role: "button", Actions: []string{"press"}, Checked: -1}
	rootUnique := &platform.AXNode{ID: "w", Role: "window", Children: []*platform.AXNode{a}}
	rootDup := &platform.AXNode{ID: "w", Role: "window", Children: []*platform.AXNode{a, b}}

	if got := uiaFindUniqueNodeByID(rootUnique, "x"); got != a {
		t.Fatalf("unique find got %p, want %p", got, a)
	}
	if got := uiaFindUniqueNodeByID(rootDup, "x"); got != nil {
		t.Fatalf("dup find got %p, want nil", got)
	}
	// Dual tree precedence: winRootChanged(nil) drops even when stagedRoot has target.
	if _, ok := uiaResolvePendingSource("x", a, a, true, nil, true, rootUnique); ok {
		t.Fatal("winRootChanged=true with nil root must reject")
	}
	if got, ok := uiaResolvePendingSource("x", a, nil, true, rootUnique, true, nil); !ok || got != a {
		t.Fatalf("winRootChanged=true with live root = (%p, %v), want (%p, true)", got, ok, a)
	}
	if _, ok := uiaResolvePendingSource("missing", a, a, true, rootUnique, true, rootUnique); ok {
		t.Fatal("winRootChanged=true missing ID must reject")
	}
	// stagedRoot checked when !winRootChanged && bridgeRootDirty.
	if got, ok := uiaResolvePendingSource("x", a, a, false, nil, true, rootUnique); !ok || got != a {
		t.Fatalf("stagedRoot lookup = (%p, %v), want (%p, true)", got, ok, a)
	}
	if _, ok := uiaResolvePendingSource("x", a, a, false, nil, true, rootDup); ok {
		t.Fatal("stagedRoot duplicate ID must reject")
	}
	// Fallback to materialized rec.source when neither dirty flag is set.
	if got, ok := uiaResolvePendingSource("x", a, a, false, nil, false, nil); !ok || got != a {
		t.Fatalf("materialized fallback = (%p, %v)", got, ok)
	}
}

func TestUIAReplanIntentAndPendingContainerStats(t *testing.T) {
	expFalse, expTrue := false, true
	// Double Select() falling back to "toggle": first dispatches "toggle", second sees Selected==true and skips.
	optOff := &platform.AXNode{ID: "opt", Role: "option", Selected: false, Actions: []string{"toggle"}, Checked: -1}
	optOn := &platform.AXNode{ID: "opt", Role: "option", Selected: true, Actions: []string{"toggle"}, Checked: -1}
	if act, disp := uiaReplanIntentAction(uiaIntentSelect, optOff, "opt", false, true, 0, true, false); !disp || act != "toggle" {
		t.Fatalf("first Select replan = (%q, %v), want (toggle, true)", act, disp)
	}
	if act, disp := uiaReplanIntentAction(uiaIntentSelect, optOn, "opt", false, true, 1, true, false); disp || act != "" {
		t.Fatalf("second Select replan = (%q, %v), want skip", act, disp)
	}
	// Remaining intents.
	if act, disp := uiaReplanIntentAction(uiaIntentInvoke, &platform.AXNode{ID: "b", Role: "button", Actions: []string{"press"}, Checked: -1}, "b", false, false, 0, true, false); !disp || act != "press" {
		t.Fatalf("invoke replan = (%q, %v)", act, disp)
	}
	if act, disp := uiaReplanIntentAction(uiaIntentToggle, &platform.AXNode{ID: "c", Role: "checkbox", Actions: []string{"toggle"}}, "c", false, false, 0, true, false); !disp || act != "toggle" {
		t.Fatalf("toggle replan = (%q, %v)", act, disp)
	}
	if _, disp := uiaReplanIntentAction(uiaIntentAddSelection, optOff, "opt", false, true, 1, true, false); disp {
		t.Fatal("single-select AddSelection conflict should not dispatch")
	}
	if act, disp := uiaReplanIntentAction(uiaIntentAddSelection, optOff, "opt", true, true, 1, true, false); !disp || act != "toggle" {
		t.Fatalf("multi-select AddSelection = (%q, %v)", act, disp)
	}
	if _, disp := uiaReplanIntentAction(uiaIntentRemoveSelection, optOff, "opt", true, true, 0, true, false); disp {
		t.Fatal("unselected RemoveSelection should skip")
	}
	if act, disp := uiaReplanIntentAction(uiaIntentRemoveSelection, &platform.AXNode{ID: "o", Role: "option", Selected: true, Actions: []string{"deselect"}, Checked: -1}, "o", true, true, 1, true, false); !disp || act != "deselect" {
		t.Fatalf("selected RemoveSelection = (%q, %v)", act, disp)
	}
	if act, disp := uiaReplanIntentAction(uiaIntentExpand, &platform.AXNode{ID: "e", Role: "treeitem", Expanded: &expFalse, Actions: []string{"expand"}, Checked: -1}, "e", false, false, 0, true, false); !disp || act != "expand" {
		t.Fatalf("expand replan = (%q, %v)", act, disp)
	}
	if _, disp := uiaReplanIntentAction(uiaIntentExpand, &platform.AXNode{ID: "e", Role: "treeitem", Expanded: &expTrue, Actions: []string{"expand"}, Checked: -1}, "e", false, false, 0, true, false); disp {
		t.Fatal("already-expanded Expand should skip")
	}
	if act, disp := uiaReplanIntentAction(uiaIntentCollapse, &platform.AXNode{ID: "e", Role: "treeitem", Expanded: &expTrue, Actions: []string{"collapse"}, Checked: -1}, "e", false, false, 0, true, false); !disp || act != "collapse" {
		t.Fatalf("collapse replan = (%q, %v)", act, disp)
	}
	if act, disp := uiaReplanIntentAction(uiaIntentFocus, &platform.AXNode{ID: "f", Role: "button", Actions: []string{"focus"}, Checked: -1}, "f", false, false, 0, false, false); !disp || act != "focus" {
		t.Fatalf("focus replan = (%q, %v)", act, disp)
	}
	if _, disp := uiaReplanIntentAction(uiaIntentFocus, &platform.AXNode{ID: "f", Role: "button", Checked: -1}, "f", false, false, 0, true, true); disp {
		t.Fatal("focus noop should not dispatch")
	}
	if _, disp := uiaReplanIntentAction(uiaPendingIntent(99), optOff, "opt", false, false, 0, false, false); disp {
		t.Fatal("unknown intent should not dispatch")
	}

	// uiaPendingTargetContext matches uiaTree propagation (table->list(multi)->row,
	// cell isolation, and ActiveDescendantID focus resolution).
	nestedRow := &platform.AXNode{ID: "nested-row", Role: "row", Actions: []string{"select"}, Checked: -1}
	tr2 := &platform.AXNode{ID: "tr2", Role: "row", Selected: true, Checked: -1}
	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "tbl", Role: "table", Focused: true, ActiveDescendantID: "tr2", Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "tlist", Role: "list", Multiselectable: true, Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "tr1", Role: "row", Selected: true, Checked: -1,
								Children: []*platform.AXNode{
									{ID: "c1", Role: "cell", Checked: -1, Children: []*platform.AXNode{
										{ID: "nested-lb", Role: "list", Checked: -1, Children: []*platform.AXNode{nestedRow}},
									}},
								},
							},
							tr2,
						},
					},
				},
			},
		},
	}
	ctx := uiaPendingTargetContext(root, tr2)
	if !ctx.found || !ctx.parentCtx.multiselectable || !ctx.hasContainer || ctx.selectedCount != 2 || !ctx.targetIsFocus {
		t.Fatalf("tr2 ctx = %+v, want found/multi/hasC/cnt=2/focus", ctx)
	}
	ctx = uiaPendingTargetContext(root, nestedRow)
	if !ctx.found || ctx.parentCtx.multiselectable || !ctx.hasContainer || ctx.selectedCount != 0 || ctx.targetIsFocus {
		t.Fatalf("nested-row ctx = %+v, want found/!multi/hasC/cnt=0/!focus", ctx)
	}
	if uiaPendingTargetContext(nil, tr2).found || uiaPendingTargetContext(root, &platform.AXNode{ID: "absent"}).found {
		t.Fatal("nil root or absent node should report found=false")
	}
	// uiaPendingTargetContext through Retained -> Neutral -> DataList -> row preserves
	// multiselectable/selection count and ignores retained wrapper Count in favor of DataList/table Count.
	wrapRow0 := &platform.AXNode{ID: "wr0", Role: "row", Selected: true, Checked: -1}
	wrapRow1 := &platform.AXNode{ID: "wr1", Role: "row", Selected: true, Checked: -1}
	wrapRow2 := &platform.AXNode{ID: "wr2", Role: "row", Checked: -1}
	wrapRoot := &platform.AXNode{
		ID: "w-wrap", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "wtbl", Role: "table", Count: new(15), Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "w-ret", Role: "rowgroup", Label: "Body", Count: new(99), Multiselectable: true, Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "w-neu", Role: "scrollarea", Scroller: true, Checked: -1,
								Children: []*platform.AXNode{
									{
										ID: "w-dl", Role: "list", Count: new(20), Checked: -1,
										Children: []*platform.AXNode{wrapRow0, wrapRow1},
									},
								},
							},
						},
					},
					{
						ID: "w-ret2", Role: "group", Label: "Extra", Count: new(77), Checked: -1,
						Children: []*platform.AXNode{wrapRow2},
					},
				},
			},
		},
	}
	wCtx := uiaPendingTargetContext(wrapRoot, wrapRow0)
	if !wCtx.found || !wCtx.hasContainer || wCtx.selectedCount != 2 || !wCtx.parentCtx.multiselectable || wCtx.parentCtx.setSize != 20 {
		t.Fatalf("wrapped DataList row pending ctx = %+v, want found/hasC/sel=2/multi/setSize=20", wCtx)
	}
	wCtx2 := uiaPendingTargetContext(wrapRoot, wrapRow2)
	if !wCtx2.found || !wCtx2.hasContainer || wCtx2.selectedCount != 2 || !wCtx2.parentCtx.multiselectable || wCtx2.parentCtx.setSize != 15 {
		t.Fatalf("wrapped non-DataList row pending ctx = %+v, want found/hasC/sel=2/multi/setSize=15", wCtx2)
	}

	// Slot mapping and inflight fallback guards.
	for _, tc := range []struct {
		intent    uiaPendingIntent
		fromRange bool
		wantSlot  int
		wantOK    bool
	}{
		{uiaIntentInvoke, false, uiaSlotInvoke, true},
		{uiaIntentToggle, false, uiaSlotToggle, true},
		{uiaIntentSelect, false, uiaSlotSelectionItem, true},
		{uiaIntentExpand, false, uiaSlotExpandCollapse, true},
		{uiaIntentFocus, false, uiaSlotFragment, true},
		{uiaIntentSetValue, false, uiaSlotValue, true},
		{uiaIntentSetValue, true, uiaSlotRangeValue, true},
		{uiaPendingIntent(99), false, -1, false},
	} {
		got, ok := uiaSlotForIntent(tc.intent, tc.fromRange)
		if got != tc.wantSlot || ok != tc.wantOK {
			t.Fatalf("uiaSlotForIntent(%d, %v) = (%d, %v), want (%d, %v)", tc.intent, tc.fromRange, got, ok, tc.wantSlot, tc.wantOK)
		}
	}
	if !uiaIsInflightFallback(uiaIntentSelect, "toggle") || !uiaIsInflightFallback(uiaIntentAddSelection, "press") ||
		uiaIsInflightFallback(uiaIntentToggle, "toggle") || uiaIsInflightFallback(uiaIntentInvoke, "press") ||
		uiaIsInflightFallback(uiaIntentSelect, "select") {
		t.Fatal("uiaIsInflightFallback classification mismatch")
	}
	if !uiaSameDirectedIntent(uiaIntentSelect, uiaIntentAddSelection) || !uiaSameDirectedIntent(uiaIntentExpand, uiaIntentExpand) ||
		uiaSameDirectedIntent(uiaIntentSelect, uiaIntentRemoveSelection) || uiaSameDirectedIntent(0, uiaIntentSelect) {
		t.Fatal("uiaSameDirectedIntent classification mismatch")
	}

	// Non-DataList sibling wrapper Multiselectable rolls up for table and listbox,
	// matching uiaTree's attachSelectionAndTable logic (Stage 2B-1 P2 / F3).
	sibRow := &platform.AXNode{ID: "sib-row", Role: "row", Actions: []string{"select"}, Checked: -1}
	sibOpt := &platform.AXNode{ID: "sib-opt", Role: "option", Actions: []string{"select"}, Checked: -1}
	sibRoot := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "tbl", Role: "table", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "data", Role: "list", Checked: -1, Children: []*platform.AXNode{sibRow}},
					{ID: "sib-wrap", Role: "group", Multiselectable: true, Checked: -1, Children: []*platform.AXNode{
						{ID: "sib-row2", Role: "row", Checked: -1},
					}},
				},
			},
			{
				ID: "lb", Role: "listbox", Checked: -1,
				Children: []*platform.AXNode{
					sibOpt,
					{ID: "lb-sib", Role: "group", Multiselectable: true, Checked: -1},
				},
			},
			{
				ID: "wv", Role: "webview", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "wv-fake-focus", Role: "button", Focused: true, Checked: -1},
				},
			},
		},
	}
	if ctx := uiaPendingTargetContext(sibRoot, sibRow); !ctx.found || !ctx.hasContainer || !ctx.parentCtx.multiselectable {
		t.Fatalf("table sibling wrapper multi ctx = %+v, want found/hasContainer/multi", ctx)
	}
	if ctx := uiaPendingTargetContext(sibRoot, sibOpt); !ctx.found || !ctx.hasContainer || !ctx.parentCtx.multiselectable {
		t.Fatalf("listbox sibling wrapper multi ctx = %+v, want found/hasContainer/multi", ctx)
	}
	if ctx := uiaPendingTargetContext(sibRoot, sibRoot); !ctx.found || !ctx.targetIsFocus {
		t.Fatalf("webview child stole focus in pending context: %+v", ctx)
	}

	// P1-1: uiaFindUniqueNodeByID and uiaResolvePendingSource prune webview children
	// so hidden child IDs never collide with outer nodes or ActiveDescendantID.
	outerBtn := &platform.AXNode{ID: "dup-btn", Role: "button", Label: "Outer", Actions: []string{"press"}, Checked: -1}
	wvNode := &platform.AXNode{
		ID: "wv-id", Role: "webview", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dup-btn", Role: "button", Label: "HiddenInner", Checked: -1},
		},
	}
	wvCollideRoot := &platform.AXNode{
		ID: "win", Role: "window", Focused: true, ActiveDescendantID: "dup-btn", Checked: -1,
		Children: []*platform.AXNode{outerBtn, wvNode},
	}
	if got := uiaFindUniqueNodeByID(wvCollideRoot, "dup-btn"); got != outerBtn {
		t.Fatalf("uiaFindUniqueNodeByID(dup-btn) = %v, want outerBtn", got)
	}
	if got := uiaFindUniqueNodeByID(wvCollideRoot, "wv-id"); got != wvNode {
		t.Fatalf("uiaFindUniqueNodeByID(wv-id) = %v, want wvNode", got)
	}
	if got, ok := uiaResolvePendingSource("dup-btn", outerBtn, outerBtn, true, wvCollideRoot, false, nil); !ok || got != outerBtn {
		t.Fatalf("uiaResolvePendingSource(dup-btn) = (%v, %v), want (outerBtn, true)", got, ok)
	}
	if ctx := uiaPendingTargetContext(wvCollideRoot, outerBtn); !ctx.found || !ctx.targetIsFocus {
		t.Fatalf("ActiveDescendantID polluted by webview child: %+v", ctx)
	}
}

func TestUIAPatternPlannerPrecedenceCombos(t *testing.T) {
	// Verify L2 (E_INVALIDARG) > L3 (ELEMENTNOTENABLED) > L4 (INVALIDOPERATION).
	disabledRO := uiaPatternState{role: "textfield", disabled: true, readOnly: true, derivedReadOnly: true, actions: uiaActSetValue}
	if hr := uiaPlanSetValue(&disabledRO, "id", false, false); hr != uiaEInvalidArg {
		t.Fatalf("invalid+disabled+ro hr=%#x, want E_INVALIDARG", hr)
	}
	if hr := uiaPlanSetValue(&disabledRO, "id", true, false); hr != hrUIAElementNotEnabled {
		t.Fatalf("disabled+ro hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	disabledSec := uiaPatternState{role: "textfield", disabled: true, secure: true, actions: uiaActSetValue}
	if hr := uiaPlanSetValue(&disabledSec, "id", true, true); hr != hrUIAElementNotEnabled {
		t.Fatalf("disabled+secure hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	disabledRange := uiaPatternState{role: "progressbar", disabled: true, hasRange: true, minVal: 0, maxVal: 100, numVal: 50}
	if _, _, hr := uiaPlanRangeSetValue(&disabledRange, "id", math.NaN(), false); hr != uiaEInvalidArg {
		t.Fatalf("NaN+disabled+progressbar hr=%#x, want E_INVALIDARG", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&disabledRange, "id", 200, false); hr != uiaEInvalidArg {
		t.Fatalf("oob+disabled+progressbar hr=%#x, want E_INVALIDARG", hr)
	}
	if _, _, hr := uiaPlanRangeSetValue(&disabledRange, "id", 50, false); hr != hrUIAElementNotEnabled {
		t.Fatalf("valid+disabled+progressbar hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	disabledRange.disabled = false
	if _, _, hr := uiaPlanRangeSetValue(&disabledRange, "id", 50, true); hr != uiaEInvalidOperation {
		t.Fatalf("progressbar hr=%#x, want INVALIDOPERATION", hr)
	}
	unselectedRadio := uiaPatternState{role: "radio", checked: 0}
	if _, noop, hr := uiaPlanRemoveFromSelection(&unselectedRadio, "id"); hr != uiaEInvalidOperation || noop {
		t.Fatalf("unselected radio RemoveFromSelection = (%v, %#x), want (false, INVALIDOPERATION)", noop, hr)
	}
	unselectedRadio.disabled = true
	if _, _, hr := uiaPlanRemoveFromSelection(&unselectedRadio, "id"); hr != hrUIAElementNotEnabled {
		t.Fatalf("disabled+unselected radio RemoveFromSelection hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	selectedDisabled := uiaPatternState{role: "option", selected: true, disabled: true}
	if _, _, hr := uiaPlanSelect(&selectedDisabled, "id"); hr != hrUIAElementNotEnabled {
		t.Fatalf("disabled+selected Select hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	expandedDisabled := uiaPatternState{role: "treeitem", hasExpanded: true, expanded: true, disabled: true}
	if _, _, hr := uiaPlanExpandCollapse(&expandedDisabled, "id", true); hr != hrUIAElementNotEnabled {
		t.Fatalf("disabled+already-expanded Expand hr=%#x, want ELEMENTNOTENABLED", hr)
	}
}
