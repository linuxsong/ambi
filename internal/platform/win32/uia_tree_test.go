package win32

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func parseAccessKitRolesFromAST(t *testing.T) map[string]struct{} {
	t.Helper()
	path := filepath.Join("..", "accesskit", "properties.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	found := make(map[string]struct{})
	addStringLit := func(expr ast.Expr) {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}
		if s, err := strconv.Unquote(lit.Value); err == nil {
			found[s] = struct{}{}
		}
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "roles" || len(vs.Values) != 1 {
					continue
				}
				cl, ok := vs.Values[0].(*ast.CompositeLit)
				if !ok {
					t.Fatalf("roles initializer is not a composite literal")
				}
				for _, elt := range cl.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if ok {
						addStringLit(kv.Key)
					}
				}
			}
		case *ast.FuncDecl:
			if d.Name.Name != "nodeRole" || d.Body == nil {
				continue
			}
			for _, stmt := range d.Body.List {
				sw, ok := stmt.(*ast.SwitchStmt)
				if !ok {
					continue
				}
				for _, clause := range sw.Body.List {
					cc, ok := clause.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, expr := range cc.List {
						addStringLit(expr)
					}
				}
			}
		}
	}
	return found
}

func TestUIARoleTableMatchesAccessKitAndNativeRoles(t *testing.T) {
	akRoles := parseAccessKitRolesFromAST(t)
	if len(akRoles) != 63 {
		t.Fatalf("parsed %d roles from accesskit/properties.go, want 63: %v", len(akRoles), akRoles)
	}
	for role := range akRoles {
		if _, ok := uiaRoleTable[role]; !ok {
			t.Errorf("missing AccessKit role %q in uiaRoleTable", role)
		}
	}
	if _, ok := uiaRoleTable["webview"]; !ok {
		t.Error("missing native role \"webview\" in uiaRoleTable")
	}
	if _, ok := uiaRoleTable["rowgroup"]; !ok {
		t.Error("missing native role \"rowgroup\" in uiaRoleTable")
	}
	if len(uiaRoleTable) != 65 {
		t.Fatalf("len(uiaRoleTable) = %d, want 65", len(uiaRoleTable))
	}
	for role := range uiaRoleTable {
		if role == "webview" || role == "rowgroup" {
			continue
		}
		if _, ok := akRoles[role]; !ok {
			t.Errorf("unexpected extra role %q in uiaRoleTable", role)
		}
	}
}

func TestUIARoleControlTypesAndAriaRoles(t *testing.T) {
	cases := []struct {
		role     string
		wantCT   int32
		wantAria string
	}{
		{"window", uiaControlTypeWindow, ""},
		{"dialog", uiaControlTypeWindow, ""},
		{"alertdialog", uiaControlTypeWindow, "alertdialog"},
		{"button", uiaControlTypeButton, ""},
		{"checkbox", uiaControlTypeCheckBox, ""},
		{"switch", uiaControlTypeButton, "switch"},
		{"radio", uiaControlTypeRadioButton, ""},
		{"textfield", uiaControlTypeEdit, ""},
		{"searchbox", uiaControlTypeEdit, "searchbox"},
		{"combobox", uiaControlTypeComboBox, ""},
		{"datefield", uiaControlTypeEdit, "datefield"},
		{"timefield", uiaControlTypeEdit, "timefield"},
		{"daterangefield", uiaControlTypeGroup, ""},
		{"colorwell", uiaControlTypeButton, "colorwell"},
		{"statictext", uiaControlTypeText, ""},
		{"text", uiaControlTypeText, ""},
		{"heading", uiaControlTypeText, "heading"},
		{"document", uiaControlTypeDocument, "document"},
		{"article", uiaControlTypeGroup, "article"},
		{"paragraph", uiaControlTypeText, "paragraph"},
		{"blockquote", uiaControlTypeGroup, "blockquote"},
		{"code", uiaControlTypeGroup, "code"},
		{"listitem", uiaControlTypeListItem, ""},
		{"image", uiaControlTypeImage, ""},
		{"link", uiaControlTypeHyperlink, ""},
		{"list", uiaControlTypeList, ""},
		{"listbox", uiaControlTypeList, "listbox"},
		{"option", uiaControlTypeListItem, ""},
		{"tree", uiaControlTypeTree, ""},
		{"treeitem", uiaControlTypeTreeItem, ""},
		{"table", uiaControlTypeTable, "table"},
		{"treegrid", uiaControlTypeDataGrid, "treegrid"},
		{"grid", uiaControlTypeDataGrid, ""},
		{"row", uiaControlTypeListItem, ""},
		{"cell", uiaControlTypeDataItem, ""},
		{"gridcell", uiaControlTypeDataItem, ""},
		{"columnheader", uiaControlTypeHeaderItem, ""},
		{"group", uiaControlTypeGroup, ""},
		{"rowgroup", uiaControlTypeGroup, "rowgroup"},
		{"radiogroup", uiaControlTypeGroup, ""},
		{"scrollarea", uiaControlTypePane, ""},
		{"tablist", uiaControlTypeTab, ""},
		{"tab", uiaControlTypeTabItem, ""},
		{"tabpanel", uiaControlTypePane, "tabpanel"},
		{"toolbar", uiaControlTypeToolBar, ""},
		{"separator", uiaControlTypeSeparator, ""},
		{"webview", uiaControlTypePane, ""},
		{"slider", uiaControlTypeSlider, ""},
		{"spinbutton", uiaControlTypeSpinner, ""},
		{"progressbar", uiaControlTypeProgressBar, ""},
		{"menubar", uiaControlTypeMenuBar, ""},
		{"menu", uiaControlTypeMenu, ""},
		{"menuitem", uiaControlTypeMenuItem, ""},
		{"menuitemcheckbox", uiaControlTypeMenuItem, ""},
		{"menuitemradio", uiaControlTypeMenuItem, ""},
		{"status", uiaControlTypeGroup, "status"},
		{"alert", uiaControlTypeGroup, "alert"},
		{"banner", uiaControlTypeGroup, ""},
		{"navigation", uiaControlTypeGroup, ""},
		{"main", uiaControlTypeGroup, ""},
		{"complementary", uiaControlTypeGroup, ""},
		{"contentinfo", uiaControlTypeGroup, ""},
		{"search", uiaControlTypeGroup, ""},
		{"region", uiaControlTypeGroup, ""},
		{"form", uiaControlTypeGroup, ""},
	}
	if len(cases) != 65 {
		t.Fatalf("len(cases) = %d, want 65", len(cases))
	}
	for _, tc := range cases {
		props := uiaBuildNodeProps(&platform.AXNode{Role: tc.role, Checked: -1}, false, uiaCollectionContext{}, false)
		if props.controlType != tc.wantCT || props.ariaRole != tc.wantAria {
			t.Errorf("role %q: got (ct=%d, aria=%q), want (%d, %q)", tc.role, props.controlType, props.ariaRole, tc.wantCT, tc.wantAria)
		}
	}
	// Root always coerces to Window with IsControl=true, IsContent=true.
	rootProps := uiaBuildNodeProps(&platform.AXNode{Role: "unknown_role", Checked: -1}, true, uiaCollectionContext{}, false)
	if rootProps.controlType != uiaControlTypeWindow || !rootProps.isControl || !rootProps.isContent {
		t.Fatalf("root invariants broken: %+v", rootProps)
	}
	// Unknown non-root degrades to non-control, non-content Group.
	unkProps := uiaBuildNodeProps(&platform.AXNode{Role: "mystery", Checked: -1}, false, uiaCollectionContext{}, false)
	if unkProps.controlType != uiaControlTypeGroup || unkProps.isControl || unkProps.isContent {
		t.Fatalf("unknown non-root unexpected: %+v", unkProps)
	}
}

func TestUIAAll27PropertiesAndEdgeRules(t *testing.T) {
	expFalse := false
	idx0 := 0
	cnt5 := 5
	cnt8 := 8
	pid := int32(os.Getpid())

	// Full coverage check across all 27 Property IDs on a heading / dialog / member matrix.
	node := &platform.AXNode{
		ID:              "item-1",
		Role:            "heading",
		Label:           "Heading 3",
		Placeholder:     "Hint",
		Description:     "Full desc",
		Disabled:        false,
		Required:        true,
		Invalid:         true,
		Secure:          true,
		Orientation:     "horizontal",
		Live:            "assertive",
		LiveAtomic:      true,
		Busy:            true,
		ReadOnly:        true,
		Multiline:       true,
		Multiselectable: true,
		Modal:           true,
		Expanded:        &expFalse,
		HasPopup:        "menu",
		SortDirection:   "ascending",
		Checked:         2,
		Selected:        true,
		Level:           3,
		Index:           &idx0,
		Count:           &cnt5,
		Actions:         []string{"focus"},
	}
	props := uiaBuildNodeProps(node, false, uiaCollectionContext{setSize: 9}, false)
	wantProps := map[int32]uiaPropValue{
		uiaPropProcessID:             uiaI4Prop(pid),
		uiaPropControlType:           uiaI4Prop(uiaControlTypeText),
		uiaPropName:                  uiaBSTRProp("Heading 3"),
		uiaPropHasKeyboardFocus:      uiaBoolProp(true),
		uiaPropIsKeyboardFocusable:   uiaBoolProp(true),
		uiaPropIsEnabled:             uiaBoolProp(true),
		uiaPropAutomationID:          uiaBSTRProp("item-1"),
		uiaPropHelpText:              uiaBSTRProp("Hint"),
		uiaPropIsControlElement:      uiaBoolProp(true),
		uiaPropIsContentElement:      uiaBoolProp(true),
		uiaPropIsPassword:            uiaBoolProp(true),
		uiaPropIsOffscreen:           uiaBoolProp(false),
		uiaPropOrientation:           uiaI4Prop(uiaOrientationHorizontal),
		uiaPropFrameworkID:           uiaBSTRProp("ambi"),
		uiaPropIsRequiredForForm:     uiaBoolProp(true),
		uiaPropAriaRole:              uiaBSTRProp("heading"),
		uiaPropAriaProperties:        uiaBSTRProp("atomic=true;busy=true;checked=mixed;expanded=false;haspopup=menu;multiline=true;multiselectable=true;readonly=true;selected=true;sort=ascending"),
		uiaPropIsDataValidForForm:    uiaBoolProp(false),
		uiaPropLiveSetting:           uiaI4Prop(uiaLiveSettingAssertive),
		uiaPropPositionInSet:         uiaEmptyProp(), // heading is not a collection member
		uiaPropSizeOfSet:             uiaEmptyProp(), // heading is not a collection member
		uiaPropLevel:                 uiaI4Prop(3),
		uiaPropLandmarkType:          uiaEmptyProp(),
		uiaPropLocalizedLandmarkType: uiaEmptyProp(),
		uiaPropFullDescription:       uiaBSTRProp("Full desc"),
		uiaPropHeadingLevel:          uiaI4Prop(80053),
		uiaPropIsDialog:              uiaEmptyProp(),
	}
	if len(wantProps) != 27 {
		t.Fatalf("len(wantProps) = %d, want 27", len(wantProps))
	}
	for id, want := range wantProps {
		got := props.lookup(id, pid, true, true, false)
		if got != want {
			t.Errorf("prop %d = %+v, want %+v", id, got, want)
		}
	}
	if got := props.lookup(99999, pid, false, false, false); got != uiaEmptyProp() {
		t.Errorf("unknown prop = %+v, want VT_EMPTY", got)
	}
	if got := props.lookup(uiaPropIsOffscreen, pid, false, false, true); got != uiaBoolProp(true) {
		t.Errorf("forced offscreen = %+v, want true", got)
	}
	// When host window loses focus, the active focus target reports
	// HasKeyboardFocus=false while remaining IsKeyboardFocusable=true.
	activeTarget := uiaBuildNodeProps(&platform.AXNode{Role: "option", Checked: -1}, false, uiaCollectionContext{}, false)
	if got := activeTarget.lookup(uiaPropHasKeyboardFocus, pid, false, true, false); got != uiaBoolProp(false) {
		t.Errorf("unfocused window HasKeyboardFocus = %+v, want false", got)
	}
	if got := activeTarget.lookup(uiaPropIsKeyboardFocusable, pid, false, true, false); got != uiaBoolProp(true) {
		t.Errorf("unfocused window active target IsKeyboardFocusable = %+v, want true", got)
	}
	disabledTarget := uiaBuildNodeProps(&platform.AXNode{Role: "option", Disabled: true, Checked: -1}, false, uiaCollectionContext{}, false)
	if got := disabledTarget.lookup(uiaPropIsKeyboardFocusable, pid, false, true, false); got != uiaBoolProp(false) {
		t.Errorf("disabled active target IsKeyboardFocusable = %+v, want false", got)
	}

	// statictext falls back from Label to Value; empty Name returns VT_EMPTY.
	stVal := uiaBuildNodeProps(&platform.AXNode{Role: "statictext", Value: "from value", Checked: -1}, false, uiaCollectionContext{}, false)
	if got := stVal.lookup(uiaPropName, pid, false, false, false); got != uiaBSTRProp("from value") {
		t.Errorf("statictext Value fallback = %+v", got)
	}
	stLbl := uiaBuildNodeProps(&platform.AXNode{Role: "text", Label: "from label", Value: "from value", Checked: -1}, false, uiaCollectionContext{}, false)
	if got := stLbl.lookup(uiaPropName, pid, false, false, false); got != uiaBSTRProp("from label") {
		t.Errorf("text Label priority = %+v", got)
	}
	emptyWin := uiaBuildNodeProps(&platform.AXNode{Role: "window", Checked: -1}, true, uiaCollectionContext{}, false)
	if got := emptyWin.lookup(uiaPropName, pid, false, false, false); got != uiaEmptyProp() {
		t.Errorf("empty root Name = %+v, want VT_EMPTY", got)
	}

	// heading Level in {-1, 0, 1, 9, 10}.
	for _, tc := range []struct {
		lvl      int
		wantHL   int32
		wantLvlP uiaPropValue
	}{
		{-1, 80050, uiaEmptyProp()},
		{0, 80050, uiaEmptyProp()},
		{1, 80051, uiaI4Prop(1)},
		{9, 80059, uiaI4Prop(9)},
		{10, 80059, uiaI4Prop(9)},
	} {
		hp := uiaBuildNodeProps(&platform.AXNode{Role: "heading", Level: tc.lvl, Checked: -1}, false, uiaCollectionContext{}, false)
		if got := hp.lookup(uiaPropHeadingLevel, pid, false, false, false); got != uiaI4Prop(tc.wantHL) {
			t.Errorf("heading level %d HeadingLevel = %+v, want %d", tc.lvl, got, tc.wantHL)
		}
		if got := hp.lookup(uiaPropLevel, pid, false, false, false); got != tc.wantLvlP {
			t.Errorf("heading level %d Level = %+v, want %+v", tc.lvl, got, tc.wantLvlP)
		}
	}

	// dialog / alertdialog modal & IsDialog; non-dialog returns VT_EMPTY.
	dlg := uiaBuildNodeProps(&platform.AXNode{Role: "alertdialog", Modal: true, Checked: -1}, false, uiaCollectionContext{}, false)
	if got := dlg.lookup(uiaPropIsDialog, pid, false, false, false); got != uiaBoolProp(true) {
		t.Errorf("alertdialog IsDialog = %+v", got)
	}
	if got := dlg.lookup(uiaPropAriaProperties, pid, false, false, false); got != uiaBSTRProp("modal=true") {
		t.Errorf("alertdialog AriaProperties = %+v", got)
	}
	btn := uiaBuildNodeProps(&platform.AXNode{Role: "button", Modal: true, Checked: -1}, false, uiaCollectionContext{}, false)
	if got := btn.lookup(uiaPropIsDialog, pid, false, false, false); got != uiaEmptyProp() {
		t.Errorf("button IsDialog = %+v, want VT_EMPTY", got)
	}
	if got := btn.lookup(uiaPropAriaProperties, pid, false, false, false); got != uiaEmptyProp() {
		t.Errorf("button AriaProperties = %+v, want VT_EMPTY", got)
	}

	// status / alert LiveSetting priority: explicit "off" overrides implicit polite/assertive.
	for _, tc := range []struct {
		role, live string
		want       uiaPropValue
	}{
		{"status", "", uiaI4Prop(uiaLiveSettingPolite)},
		{"alert", "", uiaI4Prop(uiaLiveSettingAssertive)},
		{"status", "off", uiaI4Prop(uiaLiveSettingOff)},
		{"alert", "off", uiaI4Prop(uiaLiveSettingOff)},
		{"alert", "polite", uiaI4Prop(uiaLiveSettingPolite)},
		{"status", "assertive", uiaI4Prop(uiaLiveSettingAssertive)},
		{"group", "unknown", uiaEmptyProp()},
	} {
		lp := uiaBuildNodeProps(&platform.AXNode{Role: tc.role, Live: tc.live, Checked: -1}, false, uiaCollectionContext{}, false)
		if got := lp.lookup(uiaPropLiveSetting, pid, false, false, false); got != tc.want {
			t.Errorf("live (%q, %q) = %+v, want %+v", tc.role, tc.live, got, tc.want)
		}
	}

	// Orientation defaults to 0 on orientation-capable roles and VT_EMPTY elsewhere.
	for _, role := range []string{"slider", "separator", "toolbar", "listbox", "menu", "menubar", "radiogroup", "progressbar", "tablist"} {
		op := uiaBuildNodeProps(&platform.AXNode{Role: role, Checked: -1}, false, uiaCollectionContext{}, false)
		if got := op.lookup(uiaPropOrientation, pid, false, false, false); got != uiaI4Prop(uiaOrientationNone) {
			t.Errorf("role %q default orientation = %+v, want 0", role, got)
		}
	}
	vert := uiaBuildNodeProps(&platform.AXNode{Role: "slider", Orientation: "vertical", Checked: -1}, false, uiaCollectionContext{}, false)
	if got := vert.lookup(uiaPropOrientation, pid, false, false, false); got != uiaI4Prop(uiaOrientationVertical) {
		t.Errorf("vertical orientation = %+v", got)
	}
	if got := btn.lookup(uiaPropOrientation, pid, false, false, false); got != uiaEmptyProp() {
		t.Errorf("button orientation = %+v, want VT_EMPTY", got)
	}
	// Empty optional string / set / level properties return VT_EMPTY.
	for _, id := range []int32{
		uiaPropAutomationID, uiaPropHelpText, uiaPropAriaRole,
		uiaPropLiveSetting, uiaPropLevel, uiaPropFullDescription,
		uiaPropHeadingLevel,
	} {
		if got := btn.lookup(id, pid, false, false, false); got != uiaEmptyProp() {
			t.Errorf("empty button prop %d = %+v, want VT_EMPTY", id, got)
		}
	}

	// Landmarks and LocalizedLandmarkType.
	for _, tc := range []struct {
		role, label string
		wantLM      uiaPropValue
		wantLoc     uiaPropValue
	}{
		{"main", "", uiaI4Prop(uiaLandmarkMain), uiaEmptyProp()},
		{"navigation", "", uiaI4Prop(uiaLandmarkNavigation), uiaEmptyProp()},
		{"search", "", uiaI4Prop(uiaLandmarkSearch), uiaEmptyProp()},
		{"form", "Login", uiaI4Prop(uiaLandmarkForm), uiaEmptyProp()},
		{"form", "", uiaEmptyProp(), uiaEmptyProp()},
		{"banner", "", uiaI4Prop(uiaLandmarkCustom), uiaBSTRProp("banner")},
		{"complementary", "", uiaI4Prop(uiaLandmarkCustom), uiaBSTRProp("complementary")},
		{"contentinfo", "", uiaI4Prop(uiaLandmarkCustom), uiaBSTRProp("content information")},
		{"region", "Sidebar", uiaI4Prop(uiaLandmarkCustom), uiaBSTRProp("region")},
		{"region", "", uiaEmptyProp(), uiaEmptyProp()},
	} {
		lp := uiaBuildNodeProps(&platform.AXNode{Role: tc.role, Label: tc.label, Checked: -1}, false, uiaCollectionContext{}, false)
		if got := lp.lookup(uiaPropLandmarkType, pid, false, false, false); got != tc.wantLM {
			t.Errorf("landmark (%q,%q) type = %+v, want %+v", tc.role, tc.label, got, tc.wantLM)
		}
		if got := lp.lookup(uiaPropLocalizedLandmarkType, pid, false, false, false); got != tc.wantLoc {
			t.Errorf("landmark (%q,%q) loc = %+v, want %+v", tc.role, tc.label, got, tc.wantLoc)
		}
	}

	// IsControlElement / IsContentElement invariants.
	for _, tc := range []struct {
		name              string
		node              platform.AXNode
		parentCtx         uiaCollectionContext
		wantCtrl, wantCnt bool
	}{
		{"unnamed_group", platform.AXNode{Role: "group", Checked: -1}, uiaCollectionContext{}, false, false},
		{"semantic_disabled_focusable_unnamed_group", platform.AXNode{Role: "group", Disabled: true, Actions: []string{"focus"}, Checked: -1}, uiaCollectionContext{}, true, true},
		{"named_group", platform.AXNode{Role: "group", Label: "Box", Checked: -1}, uiaCollectionContext{}, true, true},
		{"counted_group", platform.AXNode{Role: "group", Count: &cnt8, Checked: -1}, uiaCollectionContext{}, true, true},
		{"unnamed_region", platform.AXNode{Role: "region", Checked: -1}, uiaCollectionContext{}, false, false},
		{"focusable_unnamed_region", platform.AXNode{Role: "region", Actions: []string{"focus"}, Checked: -1}, uiaCollectionContext{}, true, true},
		{"unnamed_form", platform.AXNode{Role: "form", Checked: -1}, uiaCollectionContext{}, false, false},
		{"focusable_unnamed_form", platform.AXNode{Role: "form", Actions: []string{"focus"}, Checked: -1}, uiaCollectionContext{}, true, true},
		{"table_passthrough_list", platform.AXNode{Role: "list", Checked: -1}, uiaCollectionContext{kind: uiaCollTable}, false, false},
		{"separator", platform.AXNode{Role: "separator", Checked: -1}, uiaCollectionContext{}, true, false},
		{"scrollarea", platform.AXNode{Role: "scrollarea", Checked: -1}, uiaCollectionContext{}, true, false},
		{"toolbar", platform.AXNode{Role: "toolbar", Checked: -1}, uiaCollectionContext{}, true, false},
		{"menubar", platform.AXNode{Role: "menubar", Checked: -1}, uiaCollectionContext{}, true, false},
		{"menu", platform.AXNode{Role: "menu", Checked: -1}, uiaCollectionContext{}, true, false},
	} {
		p := uiaBuildNodeProps(&tc.node, false, tc.parentCtx, false)
		if p.isControl != tc.wantCtrl || p.isContent != tc.wantCnt {
			t.Errorf("%s: got (ctrl=%v, cnt=%v), want (%v, %v)", tc.name, p.isControl, p.isContent, tc.wantCtrl, tc.wantCnt)
		}
	}

	// Escaping of \, ;, = in AriaProperties values.
	if got := escapeUIAAriaValue(`a\b;c=d`); got != `a\\b\;c\=d` {
		t.Fatalf("escapeUIAAriaValue = %q", got)
	}
	// Selectable roles explicitly emit selected=false when unselected.
	for _, role := range []string{"tab", "option", "treeitem", "row", "gridcell"} {
		sp := uiaBuildNodeProps(&platform.AXNode{Role: role, Checked: -1}, false, uiaCollectionContext{}, false)
		if got := sp.lookup(uiaPropAriaProperties, pid, false, false, false); got != uiaBSTRProp("selected=false") {
			t.Errorf("unselected %q AriaProperties = %+v, want selected=false", role, got)
		}
	}
	// Checked bounds: -1 and 3 are omitted; 0->false, 1->true.
	for _, tc := range []struct {
		checked int8
		want    uiaPropValue
	}{
		{-1, uiaEmptyProp()},
		{0, uiaBSTRProp("checked=false")},
		{1, uiaBSTRProp("checked=true")},
		{3, uiaEmptyProp()},
	} {
		cp := uiaBuildNodeProps(&platform.AXNode{Role: "checkbox", Checked: tc.checked}, false, uiaCollectionContext{}, false)
		if got := cp.lookup(uiaPropAriaProperties, pid, false, false, false); got != tc.want {
			t.Errorf("checked=%d -> %+v, want %+v", tc.checked, got, tc.want)
		}
	}
	// Expanded=true and HasPopup=dialog/listbox and sort=descending.
	expTrue := true
	ep := uiaBuildNodeProps(&platform.AXNode{Role: "button", Expanded: &expTrue, HasPopup: "dialog", SortDirection: "descending", Checked: -1}, false, uiaCollectionContext{}, false)
	if got := ep.lookup(uiaPropAriaProperties, pid, false, false, false); got != uiaBSTRProp("expanded=true;haspopup=dialog;sort=descending") {
		t.Errorf("expanded/popup/sort = %+v", got)
	}
	// Non-whitelist HasPopup and SortDirection are ignored.
	ign := uiaBuildNodeProps(&platform.AXNode{Role: "button", HasPopup: "grid", SortDirection: "other", Checked: -1}, false, uiaCollectionContext{}, false)
	if got := ign.lookup(uiaPropAriaProperties, pid, false, false, false); got != uiaEmptyProp() {
		t.Errorf("non-whitelist popup/sort = %+v, want empty", got)
	}
}

func TestUIAGridTablePassthroughAndSizeOfSetScoping(t *testing.T) {
	cnt12 := 12
	cnt3 := 3
	idx2 := 2
	tree := newUIATree()
	root := &platform.AXNode{
		ID: "win", Role: "window", W: 800, H: 600, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "tbl", Role: "table", Count: &cnt12, W: 400, H: 300, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "inner-list", Role: "list", Count: &cnt12, W: 400, H: 300, Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "inner-grp", Role: "group", W: 400, H: 300, Checked: -1,
								Children: []*platform.AXNode{
									{
										ID: "r1", Role: "row", Index: &idx2, W: 400, H: 30, Checked: -1,
										Children: []*platform.AXNode{
											{
												ID: "c1", Role: "cell", W: 200, H: 30, Checked: -1,
												Children: []*platform.AXNode{
													{ID: "cell-btn", Role: "button", Label: "Edit", W: 60, H: 24, Checked: -1},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			{
				ID: "plain-list", Role: "list", Count: &cnt3, W: 200, H: 100, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "li1", Role: "listitem", Label: "A", Index: &idx2, W: 200, H: 24, Checked: -1},
					{ID: "li2", Role: "listitem", Label: "B", Count: &cnt12, W: 200, H: 24, Checked: -1},
				},
			},
			{
				ID: "sel-list", Role: "list", W: 200, H: 100, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "sr", Role: "row", Selected: true, Actions: []string{"select"}, W: 200, H: 24, Checked: -1},
				},
			},
			{
				ID: "dyn-list", Role: "list", W: 200, H: 100, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "dr", Role: "row", Selected: true, W: 200, H: 24, Checked: -1},
				},
			},
			{
				ID: "grd", Role: "grid", Count: &cnt12, W: 200, H: 100, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "gs", Role: "scrollarea", W: 200, H: 100, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "gr", Role: "row", W: 200, H: 24, Checked: -1},
						},
					},
				},
			},
		},
	}
	tree.apply(root, 800, 600, false, true)

	byID := func(id string) *uiaNodeRecord {
		rec := tree.nodes[uiaNodeKey{id: id}]
		if rec == nil {
			t.Fatalf("missing node %q", id)
		}
		return rec
	}

	tbl := byID("tbl")
	if tbl.props.hasSizeOfSet || tbl.props.hasPosInSet {
		t.Fatalf("table container leaked set props: %+v", tbl.props)
	}
	innerList := byID("inner-list")
	if innerList.props.isControl || innerList.props.isContent {
		t.Fatalf("table passthrough list should be non-control: %+v", innerList.props)
	}
	r1 := byID("r1")
	if r1.props.controlType != uiaControlTypeDataItem || !r1.props.hasSizeOfSet || r1.props.sizeOfSet != 12 || !r1.props.hasPosInSet || r1.props.posInSet != 3 {
		t.Fatalf("row r1 unexpected: %+v", r1.props)
	}
	if byID("c1").props.hasSizeOfSet || byID("cell-btn").props.hasSizeOfSet {
		t.Fatalf("cell or inner button leaked SizeOfSet")
	}
	if byID("li1").props.sizeOfSet != 3 || !byID("li1").props.hasPosInSet || byID("li1").props.posInSet != 3 {
		t.Fatalf("li1 unexpected: %+v", byID("li1").props)
	}
	if byID("li2").props.sizeOfSet != 12 {
		t.Fatalf("li2 own Count should override parent: %+v", byID("li2").props)
	}
	if byID("sr").props.controlType != uiaControlTypeListItem {
		t.Fatalf("listbox row should map to ListItem, got %d", byID("sr").props.controlType)
	}
	if byID("sr").selContainer != byID("sel-list") {
		t.Fatalf("sr selContainer = %v, want sel-list", byID("sr").selContainer)
	}
	// Dynamic Selected alone must not promote list to listbox (axplan.IsInteractiveList).
	if byID("dr").selContainer != nil || len(byID("dyn-list").selectedItems) != 0 {
		t.Fatalf("dynamic-only list promoted unexpectedly: selContainer=%v count=%d",
			byID("dr").selContainer, len(byID("dyn-list").selectedItems))
	}
	if byID("gr").props.controlType != uiaControlTypeDataItem || byID("gr").props.sizeOfSet != 12 {
		t.Fatalf("grid row through scrollarea unexpected: %+v", byID("gr").props)
	}
	// Non-member with Index/Count must not expose PositionInSet or SizeOfSet.
	nonMember := uiaBuildNodeProps(&platform.AXNode{Role: "button", Index: &idx2, Count: &cnt3, Checked: -1}, false, uiaCollectionContext{setSize: 9}, false)
	if nonMember.hasPosInSet || nonMember.hasSizeOfSet {
		t.Fatalf("button leaked Pos/SizeOfSet: %+v", nonMember)
	}
}

func TestUIATreeDuplicateIDsCyclesAndDeepLimit(t *testing.T) {
	tree := newUIATree()
	cycle := &platform.AXNode{ID: "cyc", Role: "group", Label: "Loop", W: 100, H: 100, Checked: -1}
	cycle.Children = []*platform.AXNode{cycle}
	root := &platform.AXNode{
		ID: "dup", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dup", Role: "button", Label: "A", W: 50, H: 20, Checked: -1},
			{ID: "dup", Role: "button", Label: "B", W: 50, H: 20, Checked: -1},
			cycle,
		},
	}
	// Should terminate without stack overflow and assign distinct runtime IDs.
	tree.apply(root, 400, 300, false, true)
	if len(tree.root.children) != 3 {
		t.Fatalf("root children = %d, want 3", len(tree.root.children))
	}
	r0, r1 := tree.root.children[0].runtimeID, tree.root.children[1].runtimeID
	if r0 == 0 || r1 == 0 || r0 == r1 {
		t.Fatalf("duplicate IDs did not get unique non-zero runtime IDs: %d, %d", r0, r1)
	}
	if len(tree.root.children[2].children) != 0 {
		t.Fatalf("cycle child was expanded: %d", len(tree.root.children[2].children))
	}

	// Depth cap (256) prevents unbounded recursion.
	deep := &platform.AXNode{Role: "group", Label: "leaf", W: 10, H: 10, Checked: -1}
	for range 270 {
		deep = &platform.AXNode{Role: "group", Label: "lvl", W: 10, H: 10, Checked: -1, Children: []*platform.AXNode{deep}}
	}
	deepTree := newUIATree()
	deepTree.apply(&platform.AXNode{Role: "window", W: 100, H: 100, Checked: -1, Children: []*platform.AXNode{deep}}, 100, 100, false, true)
	depth := 0
	cur := deepTree.root
	for len(cur.children) > 0 {
		depth++
		cur = cur.children[0]
	}
	if depth != uiaMaxTreeDepth {
		t.Fatalf("tree depth = %d, want %d", depth, uiaMaxTreeDepth)
	}
}

func TestUIATreeFocusBaselineActiveDescendantAndReset(t *testing.T) {
	tree := newUIATree()
	makeTree := func(listFocused bool, activeID string, includeOpt bool) *platform.AXNode {
		var children []*platform.AXNode
		if includeOpt {
			children = append(children, &platform.AXNode{ID: "opt1", Role: "option", Label: "One", W: 100, H: 20, Checked: -1})
		}
		children = append(children, &platform.AXNode{ID: "btn", Role: "button", Label: "Btn", Focused: !listFocused && activeID == "btn-focus", W: 100, H: 20, Checked: -1})
		return &platform.AXNode{
			ID: "root-win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "list", Role: "listbox", Focused: listFocused, ActiveDescendantID: activeID, W: 200, H: 100, Checked: -1, Children: children},
			},
		}
	}

	// 1. Conventional Focused baseline with no ActiveDescendantID.
	tree.apply(makeTree(true, "", true), 400, 300, false, true)
	if tree.focusTarget().props.automationID != "list" {
		t.Fatalf("baseline focus = %q, want list", tree.focusTarget().props.automationID)
	}
	// 2. Valid unique ActiveDescendantID overrides baseline.
	tree.apply(makeTree(true, "opt1", true), 400, 300, false, false)
	if tree.focusTarget().props.automationID != "opt1" {
		t.Fatalf("active descendant focus = %q, want opt1", tree.focusTarget().props.automationID)
	}
	// 3. Root ID as ActiveDescendantID maps to uiaRootKey sentinel.
	tree.apply(makeTree(true, "root-win", true), 400, 300, false, false)
	if tree.focusTarget() != tree.root || tree.focusKey != uiaRootKey {
		t.Fatalf("root ActiveDescendantID did not map to uiaRootKey: %+v", tree.focusKey)
	}
	// 4. Missing ActiveDescendantID falls back to Focused baseline ("list").
	tree.apply(makeTree(true, "opt1", false), 400, 300, false, false)
	if tree.focusTarget().props.automationID != "list" {
		t.Fatalf("missing active descendant did not keep baseline: got %q", tree.focusTarget().props.automationID)
	}
	// 5. No focused node resets to uiaRootKey.
	tree.apply(makeTree(false, "", false), 400, 300, false, false)
	if tree.focusTarget() != tree.root || tree.focusKey != uiaRootKey {
		t.Fatalf("unfocused tree did not reset focusKey to uiaRootKey: %+v", tree.focusKey)
	}
	// 6. Stale focusKey fallback resets cleanly to uiaRootKey.
	tree.focusKey = uiaNodeKey{id: "retired-id"}
	if tree.focusTarget() != tree.root || tree.focusKey != uiaRootKey {
		t.Fatalf("stale focusKey did not reset to uiaRootKey: %+v", tree.focusKey)
	}
}

func TestUIATreeEventsMovesAnonRebuildAndControlTypeChange(t *testing.T) {
	tree := newUIATree()
	// Frame 1: root -> [a(button), b(button), anon1(statictext)]
	f1 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "box", Role: "group", Label: "Box", W: 200, H: 200, Checked: -1, Children: []*platform.AXNode{
				{ID: "moved", Role: "button", Label: "Move", W: 50, H: 20, Checked: -1},
			}},
			{ID: "a", Role: "button", Label: "A", W: 50, H: 20, Checked: -1},
			{ID: "b", Role: "button", Label: "B", W: 50, H: 20, Checked: -1},
			{Role: "statictext", Label: "Anon", W: 50, H: 20, Checked: -1},
		},
	}
	retired, evs := tree.apply(f1, 400, 300, false, true)
	if len(retired) != 0 || len(evs) != 0 {
		t.Fatalf("initial suppressed build emitted retired=%d evs=%d", len(retired), len(evs))
	}
	anon1RID := tree.root.children[3].runtimeID
	movedRID := tree.nodes[uiaNodeKey{id: "moved"}].runtimeID
	oldBoxRID := tree.nodes[uiaNodeKey{id: "box"}].runtimeID

	// Frame 2: fresh *AXNode pointers with identical anon shape -> anon runtimeID MUST be reused.
	f2 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "box", Role: "group", Label: "Box", W: 200, H: 200, Checked: -1, Children: []*platform.AXNode{
				{ID: "moved", Role: "button", Label: "Move", W: 50, H: 20, Checked: -1},
			}},
			{ID: "a", Role: "button", Label: "A", W: 50, H: 20, Checked: -1},
			{ID: "b", Role: "button", Label: "B", W: 50, H: 20, Checked: -1},
			{Role: "statictext", Label: "Anon updated", W: 50, H: 20, Checked: -1},
		},
	}
	retired, evs = tree.apply(f2, 400, 300, false, false)
	if len(retired) != 0 || tree.root.children[3].runtimeID != anon1RID {
		t.Fatalf("pointer-only change rebuilt anon node: retired=%d rid=%d want=%d",
			len(retired), tree.root.children[3].runtimeID, anon1RID)
	}
	// Label changed "Anon" -> "Anon updated": zero structural events, one Name PropertyChanged event.
	if len(evs) != 1 || evs[0].kind != uiaEventProperty || evs[0].propID != uiaPropName ||
		evs[0].oldVal != uiaBSTRProp("Anon") || evs[0].newVal != uiaBSTRProp("Anon updated") {
		t.Fatalf("frame 2 events = %+v, want single Name PropertyChanged", evs)
	}

	// Frame 3: change "box" ControlType (group -> button) while keeping "moved" alive under root,
	// and reorder b before a. "moved" must NOT be retired!
	f3 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "box", Role: "button", Label: "BoxBtn", W: 200, H: 200, Checked: -1},
			{ID: "moved", Role: "button", Label: "Move", W: 50, H: 20, Checked: -1},
			{ID: "b", Role: "button", Label: "B", W: 50, H: 20, Checked: -1},
			{ID: "a", Role: "button", Label: "A", W: 50, H: 20, Checked: -1},
			{Role: "statictext", Label: "Anon updated", W: 50, H: 20, Checked: -1},
		},
	}
	retired, evs = tree.apply(f3, 400, 300, false, false)
	// Both old box (controlType change) and old anon statictext (slot shifted 3->4) retire.
	var retiredIDs []int32
	for _, r := range retired {
		retiredIDs = append(retiredIDs, r.runtimeID)
	}
	slices.Sort(retiredIDs)
	wantRetired := []int32{oldBoxRID, anon1RID}
	slices.Sort(wantRetired)
	if !slices.Equal(retiredIDs, wantRetired) {
		t.Fatalf("retired runtimeIDs = %v, want %v", retiredIDs, wantRetired)
	}
	// Anon slot shifted from 3 -> 4, so root is invalidated (not duplicate ChildAdded/Reordered).
	if len(evs) != 1 || evs[0].kind != uiaEventStruct || evs[0].structKind != uiaStructChildrenInvalidated || evs[0].sender != tree.root {
		t.Fatalf("anon slot shift events = %+v, want single ChildrenInvalidated(root)", evs)
	}
	if tree.nodes[uiaNodeKey{id: "moved"}].runtimeID != movedRID {
		t.Fatalf("moved node lost runtimeID across parent controlType change")
	}
	if tree.root.children[4].runtimeID == anon1RID {
		t.Fatalf("anon node should have rotated runtimeID on slot shift")
	}

	// Frame 4: stable anonymous siblings; swap a/b -> ChildrenReordered; add topmost subtree -> single ChildAdded;
	// move "moved" inside "panel" -> ChildRemoved(root) before ChildAdded(moved).
	f4 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "box", Role: "button", Label: "BoxBtn", W: 200, H: 200, Checked: -1},
			{ID: "a", Role: "button", Label: "A", W: 50, H: 20, Checked: -1},
			{ID: "b", Role: "button", Label: "B", W: 50, H: 20, Checked: -1},
			{ID: "new-sub", Role: "group", Label: "Sub", W: 100, H: 50, Checked: -1, Children: []*platform.AXNode{
				{ID: "new-leaf", Role: "button", Label: "Leaf", W: 50, H: 20, Checked: -1},
			}},
			{Role: "statictext", Label: "Anon updated", W: 50, H: 20, Checked: -1},
		},
	}
	_, evs = tree.apply(f4, 400, 300, false, false)
	// Slot 4 anon matches frame 3, so expect ChildRemoved(moved), ChildAdded(new-sub), ChildrenReordered(root).
	var kinds []int32
	for _, ev := range evs {
		if ev.kind == uiaEventStruct {
			kinds = append(kinds, ev.structKind)
		}
	}
	if !slices.Contains(kinds, uiaStructChildRemoved) || !slices.Contains(kinds, uiaStructChildAdded) || !slices.Contains(kinds, uiaStructChildrenReordered) {
		t.Fatalf("frame 4 events = %+v, want removed + added + reordered", evs)
	}
	// Verify new-leaf did NOT emit a separate ChildAdded.
	for _, ev := range evs {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildAdded && ev.sender.props.automationID == "new-leaf" {
			t.Fatalf("nested new child emitted redundant ChildAdded: %+v", ev)
		}
	}

	// Cross-parent move between two non-invalidated parents emits ChildRemoved(oldParent) before ChildAdded(node).
	f5 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "box", Role: "button", Label: "BoxBtn", W: 200, H: 200, Checked: -1},
			{ID: "a", Role: "button", Label: "A", W: 50, H: 20, Checked: -1},
			{ID: "new-sub", Role: "group", Label: "Sub", W: 100, H: 50, Checked: -1, Children: []*platform.AXNode{
				{ID: "new-leaf", Role: "button", Label: "Leaf", W: 50, H: 20, Checked: -1},
				{ID: "b", Role: "button", Label: "B", W: 50, H: 20, Checked: -1},
			}},
			{Role: "statictext", Label: "Anon updated", W: 50, H: 20, Checked: -1},
		},
	}
	bRID := tree.nodes[uiaNodeKey{id: "b"}].runtimeID
	// Slot index of anon shifted from 4 to 3 -> test move on non-invalidated parents separately using unique-only children.
	tree2 := newUIATree()
	m1 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "p1", Role: "group", Label: "P1", W: 100, H: 100, Checked: -1, Children: []*platform.AXNode{
				{ID: "item", Role: "button", Label: "Item", W: 40, H: 20, Checked: -1},
			}},
			{ID: "p2", Role: "group", Label: "P2", W: 100, H: 100, Checked: -1},
		},
	}
	tree2.apply(m1, 400, 300, false, true)
	itemRID := tree2.nodes[uiaNodeKey{id: "item"}].runtimeID
	m2 := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "p1", Role: "group", Label: "P1", W: 100, H: 100, Checked: -1},
			{ID: "p2", Role: "group", Label: "P2", W: 100, H: 100, Checked: -1, Children: []*platform.AXNode{
				{ID: "item", Role: "button", Label: "Item", W: 40, H: 20, Checked: -1},
			}},
		},
	}
	_, mevs := tree2.apply(m2, 400, 300, false, false)
	if len(mevs) != 2 || mevs[0].kind != uiaEventStruct || mevs[0].structKind != uiaStructChildRemoved || mevs[0].removedRID != itemRID ||
		mevs[1].kind != uiaEventStruct || mevs[1].structKind != uiaStructChildAdded || mevs[1].senderRuntimeID != itemRID {
		t.Fatalf("cross-parent move events = %+v, want [Removed(item), Added(item)]", mevs)
	}
	_ = bRID
	_, _ = tree.apply(f5, 400, 300, false, false)

	// IsControlElement flip invalidates parent; p1 Label "P1"->"" also emits PropertyChanged after structural events.
	fFlip := &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "p1", Role: "group", Label: "", W: 100, H: 100, Checked: -1},
			{ID: "p2", Role: "group", Label: "P2", W: 100, H: 100, Checked: -1, Children: []*platform.AXNode{
				{ID: "item", Role: "button", Label: "Item", W: 40, H: 20, Checked: -1},
			}},
		},
	}
	_, fevs := tree2.apply(fFlip, 400, 300, false, false)
	if len(fevs) != 2 ||
		fevs[0].kind != uiaEventStruct || fevs[0].structKind != uiaStructChildrenInvalidated || fevs[0].sender != tree2.root ||
		fevs[1].kind != uiaEventProperty || fevs[1].propID != uiaPropName || fevs[1].sender.key.id != "p1" ||
		fevs[1].oldVal != uiaBSTRProp("P1") || fevs[1].newVal != uiaEmptyProp() {
		t.Fatalf("IsControl flip events = %+v, want [ChildrenInvalidated(root), PropertyChanged(p1, Name)]", fevs)
	}

	// SetRoot(nil) on Active tree retires subtree, keeps root shell, and emits ChildrenInvalidated(root) without PropertyChanged.
	retNil, evNil := tree2.apply(nil, 400, 300, false, false)
	if len(retNil) != 3 || len(tree2.nodes) != 1 || tree2.nodes[uiaRootKey] != tree2.root || tree2.focusKey != uiaRootKey {
		t.Fatalf("clearSubtree state: retired=%d nodes=%d focus=%+v", len(retNil), len(tree2.nodes), tree2.focusKey)
	}
	if len(evNil) != 1 || evNil[0].kind != uiaEventStruct || evNil[0].structKind != uiaStructChildrenInvalidated || evNil[0].sender != tree2.root {
		t.Fatalf("clearSubtree events = %+v, want ChildrenInvalidated(root)", evNil)
	}
	// Repeating SetRoot(nil) emits nothing.
	retNil2, evNil2 := tree2.apply(nil, 400, 300, false, false)
	if len(retNil2) != 0 || len(evNil2) != 0 {
		t.Fatalf("repeated clearSubtree = (%d, %d), want (0, 0)", len(retNil2), len(evNil2))
	}

	// Promote Placeholder->Active with exposedPlaceholder=true emits ChildrenInvalidated(root) and no PropertyChanged.
	tree3 := newUIATree()
	_, pevs := tree3.apply(m1, 400, 300, true, false)
	if len(pevs) != 1 || pevs[0].kind != uiaEventStruct || pevs[0].structKind != uiaStructChildrenInvalidated || pevs[0].sender != tree3.root {
		t.Fatalf("promote invalidate events = %+v", pevs)
	}
}

func TestUIATreeScrollerClippingAndNavigate(t *testing.T) {
	tree := newUIATree()
	root := &platform.AXNode{
		ID: "win", Role: "window", W: 0, H: 0, Checked: -1, // fallback to client rect 200x100
		Children: []*platform.AXNode{
			{
				ID: "sc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 100, H: 50, ShiftX: -10, ShiftY: -20, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "vis", Role: "button", Label: "V", X: 20, Y: 30, W: 40, H: 20, Checked: -1},
					{ID: "off", Role: "button", Label: "O", X: 200, Y: 200, W: 40, H: 20, Checked: -1},
				},
			},
			{
				// Non-scroller group must NOT clip a popup child outside its own box.
				ID: "grp", Role: "group", Label: "G", X: 0, Y: 0, W: 10, H: 10, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "pop", Role: "button", Label: "P", X: 50, Y: 50, W: 30, H: 20, Checked: -1},
				},
			},
			{
				// NaN shift clips descendants offscreen safely.
				ID: "badsc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 50, H: 50, ShiftX: float32(math.NaN()), Checked: -1,
				Children: []*platform.AXNode{
					{ID: "badoff", Role: "button", Label: "B", X: 10, Y: 10, W: 10, H: 10, Checked: -1},
				},
			},
		},
	}
	tree.apply(root, 200, 100, false, true)
	if tree.root.clientBounds != (uiaRectF{0, 0, 200, 100}) || tree.root.props.offscreen {
		t.Fatalf("root fallback bounds unexpected: bounds=%+v off=%v", tree.root.clientBounds, tree.root.props.offscreen)
	}
	vis := tree.nodes[uiaNodeKey{id: "vis"}]
	if vis.props.offscreen || vis.clientBounds != (uiaRectF{10, 10, 40, 20}) {
		t.Fatalf("vis unexpected: bounds=%+v off=%v", vis.clientBounds, vis.props.offscreen)
	}
	if !tree.nodes[uiaNodeKey{id: "off"}].props.offscreen {
		t.Fatal("off should be offscreen")
	}
	pop := tree.nodes[uiaNodeKey{id: "pop"}]
	if pop.props.offscreen || pop.clientBounds != (uiaRectF{50, 50, 30, 20}) {
		t.Fatalf("non-scroller clipped popup: bounds=%+v off=%v", pop.clientBounds, pop.props.offscreen)
	}
	if !tree.nodes[uiaNodeKey{id: "badoff"}].props.offscreen {
		t.Fatal("NaN shift descendant should be offscreen")
	}

	// Navigate checks.
	if tree.navigate(tree.root, uiaNavParent) != nil ||
		tree.navigate(tree.root, uiaNavNextSibling) != nil ||
		tree.navigate(tree.root, uiaNavPreviousSibling) != nil {
		t.Fatal("root parent/sibling navigation must return nil")
	}
	sc := tree.nodes[uiaNodeKey{id: "sc"}]
	grp := tree.nodes[uiaNodeKey{id: "grp"}]
	badsc := tree.nodes[uiaNodeKey{id: "badsc"}]
	if tree.navigate(tree.root, uiaNavFirstChild) != sc ||
		tree.navigate(tree.root, uiaNavLastChild) != badsc ||
		tree.navigate(sc, uiaNavNextSibling) != grp ||
		tree.navigate(grp, uiaNavPreviousSibling) != sc ||
		tree.navigate(grp, uiaNavParent) != tree.root ||
		tree.navigate(sc, uiaNavPreviousSibling) != nil ||
		tree.navigate(badsc, uiaNavNextSibling) != nil ||
		tree.navigate(vis, uiaNavFirstChild) != nil ||
		tree.navigate(vis, 99) != nil ||
		tree.navigate(nil, uiaNavParent) != nil {
		t.Fatal("navigate results mismatch")
	}
	// Ensure strings import stays relevant via aria properties check.
	if !strings.Contains(uiaBuildNodeProps(&platform.AXNode{Role: "textfield", Multiline: true, Checked: -1}, false, uiaCollectionContext{}, false).ariaProperties, "multiline=true") {
		t.Fatal("expected multiline=true in ariaProperties")
	}
}

func TestUIAR1ClearSubtreeZeroClientClipAndMovedIntoNewParent(t *testing.T) {
	// 1. [P1-1] clearSubtree resets root metadata and bounds while keeping stable root identity.
	tree := newUIATree()
	rootBase := tree.root
	tree.apply(&platform.AXNode{
		ID: "dlg-id", Role: "alertdialog", Label: "Confirm", Description: "Desc", Modal: true,
		X: 10, Y: 20, W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "c1", Role: "button", Label: "OK", W: 80, H: 24, Checked: -1},
			{ID: "c2", Role: "button", Label: "Cancel", W: 80, H: 24, Checked: -1},
		},
	}, 300, 200, false, true)
	retired, events := tree.apply(nil, 300, 200, false, false)
	if tree.root != rootBase || tree.root.runtimeID != 0 || tree.root.key != uiaRootKey {
		t.Fatal("clearSubtree replaced root identity")
	}
	if !tree.root.clientBounds.empty() || tree.root.props != defaultUIARootProps() {
		t.Fatalf("clearSubtree retained stale root: bounds=%+v props=%+v", tree.root.clientBounds, tree.root.props)
	}
	// [P2-3] collectRetired / clearSubtree output order: assert clearSubtree returns all descendants.
	if len(retired) != 2 || len(events) != 1 || events[0].kind != uiaEventStruct || events[0].structKind != uiaStructChildrenInvalidated {
		t.Fatalf("clearSubtree unexpected: retired=%d events=%+v", len(retired), events)
	}

	// 2. [P1-2] clientW=0, clientH=0 (minimized/pre-WM_SIZE) preserves valid child bounds
	// without permanently baking offscreen=true; non-Scroller does not tighten clip.
	tClip := newUIATree()
	tClip.apply(&platform.AXNode{
		ID: "win", Role: "window", W: 0, H: 0, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "grp", Role: "group", Label: "Container", X: 0, Y: 0, W: 40, H: 40, Checked: -1, Children: []*platform.AXNode{
				{ID: "pop", Role: "button", Label: "Outside", X: 50, Y: 60, W: 30, H: 20, Checked: -1},
			}},
		},
	}, 0, 0, false, true)
	pop := tClip.nodes[uiaNodeKey{id: "pop"}]
	if pop == nil || pop.clientBounds != (uiaRectF{50, 60, 30, 20}) || pop.props.offscreen {
		t.Fatalf("zero client rect corrupted child geom: pop=%+v", pop)
	}

	// 3. [P1-4] Moving a surviving child into a replaced/new parent must emit
	// only ChildAdded(newParent), never an extra premature ChildAdded(child).
	for _, tc := range []struct {
		name string
		next *platform.AXNode
	}{
		{
			name: "parent_controltype_change",
			next: &platform.AXNode{
				ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "p1", Role: "toolbar", Label: "NewType", W: 200, H: 40, Checked: -1, Children: []*platform.AXNode{
						{ID: "keep", Role: "button", Label: "Keep", W: 60, H: 24, Checked: -1},
					}},
				},
			},
		},
		{
			name: "moved_into_new_parent",
			next: &platform.AXNode{
				ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "pNew", Role: "group", Label: "NewParent", W: 200, H: 100, Checked: -1, Children: []*platform.AXNode{
						{ID: "keep", Role: "button", Label: "Keep", W: 60, H: 24, Checked: -1},
					}},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tm := newUIATree()
			tm.apply(&platform.AXNode{
				ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "p1", Role: "group", Label: "Old", W: 200, H: 100, Checked: -1, Children: []*platform.AXNode{
						{ID: "keep", Role: "button", Label: "Keep", W: 60, H: 24, Checked: -1},
					}},
				},
			}, 400, 300, false, true)
			_, evs := tm.apply(tc.next, 400, 300, false, false)
			for _, ev := range evs {
				if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildAdded && ev.sender.key.id == "keep" {
					t.Fatalf("unexpected premature ChildAdded(keep) inside new parent: %+v", evs)
				}
			}
		})
	}

	// 4. [P2-3] collectRetired returns retired records sorted ascending by runtimeID.
	ts := newUIATree()
	ts.apply(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "r1", Role: "button", W: 10, H: 10, Checked: -1},
			{ID: "r2", Role: "button", W: 10, H: 10, Checked: -1},
			{ID: "r3", Role: "button", W: 10, H: 10, Checked: -1},
			{ID: "r4", Role: "button", W: 10, H: 10, Checked: -1},
		},
	}, 400, 300, false, true)
	ret, _ := ts.apply(&platform.AXNode{ID: "win", Role: "window", W: 400, H: 300, Checked: -1}, 400, 300, false, false)
	if len(ret) != 4 {
		t.Fatalf("retired len = %d, want 4", len(ret))
	}
	for i := 1; i < len(ret); i++ {
		if ret[i].runtimeID <= ret[i-1].runtimeID {
			t.Fatalf("retired not sorted by runtimeID: %+v", ret)
		}
	}
}

func TestUIAWebViewRulesAndResync(t *testing.T) {
	// W1: webview never expands semantic children and child IDs never collide
	// with outer unique IDs.
	// W2: matching liveWebHostIDs omits the node (retiring fallback Pane with ChildRemoved).
	// W3: absent live host degrades to a leaf Pane.
	makeRoot := func(wvFocused bool) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 600, H: 400, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "btn", Role: "button", Label: "OK", W: 80, H: 24, Checked: -1},
				{
					ID: "wv1", Role: "webview", Label: "Web1", W: 200, H: 150, Focused: wvFocused, Checked: -1,
					Children: []*platform.AXNode{
						{ID: "btn", Role: "button", Label: "Shadow", W: 40, H: 20, Checked: -1},
					},
				},
				{ID: "after", Role: "button", Label: "After", W: 80, H: 24, Checked: -1},
			},
		}
	}
	root := makeRoot(true)
	tree := newUIATree()

	// Start with no live host: wv1 is a leaf Pane and outer "btn" remains unique.
	tree.applyWithWebHosts(root, 600, 400, nil, false, true)
	if wv := tree.nodes[uiaNodeKey{id: "wv1"}]; wv == nil || wv.props.controlType != uiaControlTypePane || len(wv.children) != 0 {
		t.Fatalf("fallback webview leaf mismatch: %+v", wv)
	}
	if btn := tree.nodes[uiaNodeKey{id: "btn"}]; btn == nil || btn.props.name != "OK" {
		t.Fatalf("webview child polluted outer unique ID btn: %+v", btn)
	}
	if uiaWebViewNeedsResync(root, tree.nodes, nil) {
		t.Fatal("matching fallback state should not need resync")
	}
	if !uiaWebViewNeedsResync(root, tree.nodes, map[string]bool{"wv1": true}) {
		t.Fatal("live host appearance should require resync")
	}
	if uiaWebViewNeedsResync(nil, tree.nodes, nil) {
		t.Fatal("nil root should not need resync")
	}

	// Promote wv1 to liveVisible: omitted from tree, retired Pane emits ChildRemoved,
	// siblings bridge cleanly, and focusKey does not stick to omitted wv1.
	retired, evs := tree.applyWithWebHosts(root, 600, 400, map[string]bool{"wv1": true}, false, false)
	if len(retired) != 1 || retired[0].key.id != "wv1" {
		t.Fatalf("retired = %+v, want [wv1]", retired)
	}
	if tree.nodes[uiaNodeKey{id: "wv1"}] != nil {
		t.Fatal("omitted webview lingered in tree.nodes")
	}
	if tree.focusKey != uiaRootKey {
		t.Fatalf("omitted focused webview kept focusKey=%+v, want root", tree.focusKey)
	}
	btnRec := tree.nodes[uiaNodeKey{id: "btn"}]
	afterRec := tree.nodes[uiaNodeKey{id: "after"}]
	if tree.navigate(btnRec, uiaNavNextSibling) != afterRec || tree.navigate(afterRec, uiaNavPreviousSibling) != btnRec {
		t.Fatal("siblings did not close around omitted webview")
	}
	var sawRemoved bool
	for _, ev := range evs {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildRemoved && ev.removedRID == retired[0].runtimeID {
			sawRemoved = true
		}
	}
	if !sawRemoved {
		t.Fatalf("missing ChildRemoved for omitted webview: %+v", evs)
	}
	if uiaWebViewNeedsResync(root, tree.nodes, map[string]bool{"wv1": true}) {
		t.Fatal("matching live state should not need resync")
	}
	if !uiaWebViewNeedsResync(root, tree.nodes, nil) {
		t.Fatal("disappearing live host should require resync back to Pane")
	}

	// Fall back again: wv1 returns as a leaf Pane and emits ChildAdded.
	_, evs = tree.applyWithWebHosts(root, 600, 400, nil, false, false)
	if wv := tree.nodes[uiaNodeKey{id: "wv1"}]; wv == nil || wv.props.controlType != uiaControlTypePane || len(wv.children) != 0 {
		t.Fatalf("restored fallback webview mismatch: %+v", wv)
	}
	var sawAdded bool
	for _, ev := range evs {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildAdded && ev.sender.key.id == "wv1" {
			sawAdded = true
		}
	}
	if !sawAdded {
		t.Fatalf("missing ChildAdded when restoring fallback webview: %+v", evs)
	}

	// Duplicate-ID anonymous webviews and empty-ID webview.
	dupRoot := &platform.AXNode{
		ID: "win", Role: "window", W: 600, H: 400, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dup", Role: "webview", W: 100, H: 100, Checked: -1},
			{ID: "dup", Role: "webview", W: 100, H: 100, Checked: -1},
			{ID: "", Role: "webview", W: 50, H: 50, Checked: -1},
		},
	}
	dupTree := newUIATree()
	dupTree.applyWithWebHosts(dupRoot, 600, 400, nil, false, true)
	if len(dupTree.root.children) != 3 {
		t.Fatalf("dup/anon fallback children = %d, want 3", len(dupTree.root.children))
	}
	if uiaWebViewNeedsResync(dupRoot, dupTree.nodes, nil) {
		t.Fatal("matching dup/anon fallback should not need resync")
	}
	if !uiaWebViewNeedsResync(dupRoot, dupTree.nodes, map[string]bool{"dup": true}) {
		t.Fatal("dup live host should require resync")
	}
	dupRetired, dupEvs := dupTree.applyWithWebHosts(dupRoot, 600, 400, map[string]bool{"dup": true}, false, false)
	// anonShape change retires both omitted dup nodes and replaces the surviving
	// anonymous empty-ID webview record, leaving 1 live child Pane.
	if len(dupRetired) != 3 || len(dupTree.root.children) != 1 || dupTree.root.children[0].props.controlType != uiaControlTypePane {
		t.Fatalf("dup omitted: retired=%d children=%d, want (3,1 Pane)", len(dupRetired), len(dupTree.root.children))
	}
	var sawInvalidated bool
	for _, ev := range dupEvs {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildrenInvalidated && ev.sender == dupTree.root {
			sawInvalidated = true
		}
	}
	if !sawInvalidated {
		t.Fatalf("missing ChildrenInvalidated after dup anon webview omission: %+v", dupEvs)
	}
	if uiaWebViewNeedsResync(dupRoot, dupTree.nodes, map[string]bool{"dup": true}) {
		t.Fatal("matching dup live state should not need resync")
	}
	if !uiaWebViewNeedsResync(dupRoot, dupTree.nodes, nil) {
		t.Fatal("dup fallback return should require resync")
	}
	if uiaWebViewNodeMismatch(&platform.AXNode{ID: "", Role: "webview"}, dupTree.nodes, nil, nil) {
		t.Fatal("empty-ID webview should never trigger mismatch")
	}
}

func TestUIASetFocusSemanticDisabled(t *testing.T) {
	semBtn := &platform.AXNode{ID: "sem", Role: "button", Label: "Sem", Disabled: true, Actions: []string{"focus"}, Checked: -1}
	physBtn := &platform.AXNode{ID: "phys", Role: "button", Label: "Phys", Disabled: true, Checked: -1}
	semProps := uiaBuildNodeProps(semBtn, false, uiaCollectionContext{}, false)
	physProps := uiaBuildNodeProps(physBtn, false, uiaCollectionContext{}, false)
	if semProps.isEnabled || !semProps.isFocusable {
		t.Fatalf("semProps = (enabled=%v focusable=%v), want (false, true)", semProps.isEnabled, semProps.isFocusable)
	}
	if physProps.isEnabled || physProps.isFocusable {
		t.Fatalf("physProps = (enabled=%v focusable=%v), want (false, false)", physProps.isEnabled, physProps.isFocusable)
	}
	semGroup := &platform.AXNode{ID: "sem-group", Role: "group", Disabled: true, Actions: []string{"focus"}, Checked: -1}
	semGroupProps := uiaBuildNodeProps(semGroup, false, uiaCollectionContext{}, false)
	pid := int32(os.Getpid())
	for _, tc := range []struct {
		id   int32
		want uiaPropValue
	}{
		{uiaPropIsControlElement, uiaBoolProp(true)},
		{uiaPropIsContentElement, uiaBoolProp(true)},
		{uiaPropIsKeyboardFocusable, uiaBoolProp(true)},
		{uiaPropIsEnabled, uiaBoolProp(false)},
	} {
		if got := semGroupProps.lookup(tc.id, pid, false, false, false); got != tc.want {
			t.Errorf("semantic-disabled focusable group prop %d = %+v, want %+v", tc.id, got, tc.want)
		}
	}
	for _, role := range []string{"region", "form"} {
		props := uiaBuildNodeProps(&platform.AXNode{Role: role, Actions: []string{"focus"}, Checked: -1}, false, uiaCollectionContext{}, false)
		if !props.isControl || !props.isContent {
			t.Errorf("focusable unnamed %s = (control=%v content=%v), want (true, true)", role, props.isControl, props.isContent)
		}
	}

	groupTree := newUIATree()
	groupTree.apply(&platform.AXNode{ID: "w", Role: "window", Children: []*platform.AXNode{semGroup}}, 400, 300, false, true)
	physGroup := &platform.AXNode{ID: "sem-group", Role: "group", Disabled: true, Checked: -1}
	_, groupEvents := groupTree.apply(&platform.AXNode{ID: "w", Role: "window", Children: []*platform.AXNode{physGroup}}, 400, 300, false, false)
	groupProps := groupTree.nodes[uiaNodeKey{id: "sem-group"}].props
	if groupProps.isControl || groupProps.isContent {
		t.Fatalf("physical-disabled group = (control=%v content=%v), want (false, false)", groupProps.isControl, groupProps.isContent)
	}
	sawChildrenInvalidated := false
	for _, ev := range groupEvents {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildrenInvalidated && ev.sender == groupTree.root {
			sawChildrenInvalidated = true
		}
	}
	if !sawChildrenInvalidated {
		t.Fatalf("missing ChildrenInvalidated after focusable group became physical-disabled: %+v", groupEvents)
	}

	if disp, noop, hr := uiaPlanSetFocus(&uiaPatternState{disabled: true, actions: uiaActFocus}, "sem", false, false); hr != 0 || !disp || noop {
		t.Fatalf("sem uiaPlanSetFocus = (%v, %v, %#x), want (true, false, 0)", disp, noop, hr)
	}
	if disp, noop, hr := uiaPlanSetFocus(&uiaPatternState{disabled: true, actions: uiaActFocus}, "sem", true, true); hr != 0 || disp || !noop {
		t.Fatalf("sem already-focused uiaPlanSetFocus = (%v, %v, %#x), want (false, true, 0)", disp, noop, hr)
	}
	if _, _, hr := uiaPlanSetFocus(&uiaPatternState{disabled: true}, "phys", false, false); hr != hrUIAElementNotEnabled {
		t.Fatalf("phys uiaPlanSetFocus hr = %#x, want %#x", hr, hrUIAElementNotEnabled)
	}

	rootSem := &platform.AXNode{ID: "w", Role: "window", Children: []*platform.AXNode{semBtn}}
	if got, ok := uiaResolvePendingSourceForIntent(uiaIntentFocus, "sem", semBtn, semBtn, true, rootSem, false, nil); !ok || got != semBtn {
		t.Fatalf("focus intent resolve sem-dis = (%v, %v), want (semBtn, true)", got, ok)
	}
	if _, ok := uiaResolvePendingSourceForIntent(uiaIntentInvoke, "sem", semBtn, semBtn, true, rootSem, false, nil); ok {
		t.Fatal("invoke intent must reject semantically disabled target")
	}
	physClone := &platform.AXNode{ID: "sem", Role: "button", Label: "Sem", Disabled: true, Checked: -1}
	rootPhys := &platform.AXNode{ID: "w", Role: "window", Children: []*platform.AXNode{physClone}}
	if _, ok := uiaResolvePendingSourceForIntent(uiaIntentFocus, "sem", semBtn, semBtn, true, rootPhys, false, nil); ok {
		t.Fatal("focus intent must reject target that lost focus action")
	}
}

func TestUIATableRetainedAndNeutralWrappers(t *testing.T) {
	// 1. Standalone (non-table) IsControl / IsContent matrix for group, rowgroup, scrollarea.
	standaloneCases := []struct {
		name              string
		node              platform.AXNode
		wantCtrl, wantCnt bool
	}{
		{"anon_group", platform.AXNode{Role: "group", Checked: -1}, false, false},
		{"multiselectable_only_group", platform.AXNode{Role: "group", Multiselectable: true, Checked: -1}, false, false},
		{"desc_group", platform.AXNode{Role: "group", Description: "Help", Checked: -1}, true, true},
		{"live_off_group", platform.AXNode{Role: "group", Live: "off", Checked: -1}, true, true},
		{"scrolling_group", platform.AXNode{Role: "group", Scroller: true, Checked: -1}, true, true},
		{"label_rel_group", platform.AXNode{Role: "group", LabelFromRelation: true, LabelledByIDs: []string{"l1"}, Checked: -1}, true, true},
		{"checked_group", platform.AXNode{Role: "group", Checked: 0}, true, true},
		{"anon_rowgroup", platform.AXNode{Role: "rowgroup", Checked: -1}, false, false},
		{"named_rowgroup", platform.AXNode{Role: "rowgroup", Label: "Body", Checked: -1}, true, true},
		{"scrolling_rowgroup", platform.AXNode{Role: "rowgroup", Scroller: true, Checked: -1}, true, true},
		{"busy_rowgroup", platform.AXNode{Role: "rowgroup", Busy: true, Checked: -1}, true, true},
		{"standalone_anon_scrollarea", platform.AXNode{Role: "scrollarea", Scroller: true, Checked: -1}, true, false},
		{"standalone_named_scrollarea", platform.AXNode{Role: "scrollarea", Label: "Pane", Scroller: true, Checked: -1}, true, false},
	}
	for _, tc := range standaloneCases {
		p := uiaBuildNodeProps(&tc.node, false, uiaCollectionContext{}, false)
		if p.isControl != tc.wantCtrl || p.isContent != tc.wantCnt {
			t.Errorf("%s: got (ctrl=%v, cnt=%v), want (%v, %v)", tc.name, p.isControl, p.isContent, tc.wantCtrl, tc.wantCnt)
		}
	}

	// 2. Table wrapper classification: Neutral wrappers (including table-internal anonymous
	// scrollarea) are (false, false); Retained wrappers (group/rowgroup/scrollarea) are (true, true);
	// retained wrapper Count must NOT overwrite row SizeOfSet; header inside retained wrapper
	// still populates colHeaders; nested Neutral -> Retained -> Neutral -> DataList -> row chain works.
	tree := newUIATree()
	hdrCell := &platform.AXNode{ID: "h0", Role: "columnheader", Label: "Name", Checked: -1}
	hdrRow := &platform.AXNode{ID: "hr", Role: "row", Checked: -1, Children: []*platform.AXNode{hdrCell}}
	hdrRG := &platform.AXNode{ID: "hdr-rg", Role: "rowgroup", Label: "Headers", Count: new(77), Checked: -1, Children: []*platform.AXNode{hdrRow}}

	row0 := &platform.AXNode{
		ID: "r0", Role: "row", Index: new(0), Selected: true, Checked: -1,
		Children: []*platform.AXNode{{ID: "c0", Role: "cell", Label: "Alpha", Checked: -1}},
	}
	dataList := &platform.AXNode{
		ID: "dl", Role: "list", Count: new(20), Checked: -1,
		Children: []*platform.AXNode{row0},
	}
	neutralSc := &platform.AXNode{
		ID: "n-sc", Role: "scrollarea", Scroller: true, Checked: -1,
		Children: []*platform.AXNode{dataList},
	}
	bodyRG := &platform.AXNode{
		ID: "body-rg", Role: "rowgroup", Label: "Body", Count: new(99), Checked: -1,
		Children: []*platform.AXNode{neutralSc},
	}
	outerNeutral := &platform.AXNode{
		ID: "n-grp", Role: "group", Multiselectable: true, Checked: -1,
		Children: []*platform.AXNode{bodyRG},
	}
	namedScRow := &platform.AXNode{
		ID: "r1", Role: "row", Index: new(1), Checked: -1,
		Children: []*platform.AXNode{{ID: "c1", Role: "cell", Label: "Beta", Checked: -1}},
	}
	namedSc := &platform.AXNode{
		ID: "ret-sc", Role: "scrollarea", Label: "Pinned", Scroller: true, Count: new(88), Checked: -1,
		Children: []*platform.AXNode{namedScRow},
	}
	scrollGrpRow := &platform.AXNode{ID: "r2", Role: "row", Index: new(2), Checked: -1}
	scrollGrp := &platform.AXNode{
		ID: "ret-scgrp", Role: "group", Scroller: true, Checked: -1,
		Children: []*platform.AXNode{scrollGrpRow},
	}
	tbl := &platform.AXNode{
		ID: "tbl", Role: "table", Count: new(15), Checked: -1,
		Children: []*platform.AXNode{hdrRG, outerNeutral, namedSc, scrollGrp},
	}
	root := &platform.AXNode{ID: "win", Role: "window", W: 600, H: 400, Checked: -1, Children: []*platform.AXNode{tbl}}
	tree.apply(root, 600, 400, false, true)

	for _, neutralID := range []string{"n-grp", "n-sc", "dl"} {
		rec := tree.nodes[uiaNodeKey{id: neutralID}]
		if rec == nil || rec.props.isControl || rec.props.isContent {
			t.Fatalf("neutral wrapper %s props = %+v, want (false, false)", neutralID, rec)
		}
	}
	for _, retainedID := range []string{"hdr-rg", "body-rg", "ret-sc", "ret-scgrp"} {
		rec := tree.nodes[uiaNodeKey{id: retainedID}]
		if rec == nil || !rec.props.isControl || !rec.props.isContent {
			t.Fatalf("retained wrapper %s props = %+v, want (true, true)", retainedID, rec)
		}
	}
	if rec := tree.nodes[uiaNodeKey{id: "body-rg"}]; rec.props.controlType != uiaControlTypeGroup || rec.props.ariaRole != "rowgroup" {
		t.Fatalf("body-rg type/aria = (%d, %q), want (Group, rowgroup)", rec.props.controlType, rec.props.ariaRole)
	}
	tblRec := tree.nodes[uiaNodeKey{id: "tbl"}]
	if !tblRec.canSelectMultiple {
		t.Fatal("neutral wrapper Multiselectable did not propagate to table")
	}
	if tblRec.table == nil || len(tblRec.table.colHeaders) != 1 || tblRec.table.colHeaders[0].key.id != "h0" {
		t.Fatalf("header inside retained rowgroup missing from table.colHeaders: %+v", tblRec.table)
	}
	r0Rec := tree.nodes[uiaNodeKey{id: "r0"}]
	if r0Rec.props.controlType != uiaControlTypeDataItem || !r0Rec.props.hasSizeOfSet || r0Rec.props.sizeOfSet != 20 {
		t.Fatalf("r0 under DataList = (ct=%d hasSize=%v size=%d), want (DataItem, true, 20)", r0Rec.props.controlType, r0Rec.props.hasSizeOfSet, r0Rec.props.sizeOfSet)
	}
	r1Rec := tree.nodes[uiaNodeKey{id: "r1"}]
	if r1Rec.props.controlType != uiaControlTypeDataItem || !r1Rec.props.hasSizeOfSet || r1Rec.props.sizeOfSet != 15 {
		t.Fatalf("r1 under retained scrollarea(Count=88) = (ct=%d hasSize=%v size=%d), want (DataItem, true, 15 from table.Count)",
			r1Rec.props.controlType, r1Rec.props.hasSizeOfSet, r1Rec.props.sizeOfSet)
	}
	c0Rec := tree.nodes[uiaNodeKey{id: "c0"}]
	c1Rec := tree.nodes[uiaNodeKey{id: "c1"}]
	if c0Rec.gridItem == nil || c0Rec.gridItem.row != 1 || c0Rec.gridItem.col != 0 || c0Rec.gridItem.table != tblRec {
		t.Fatalf("c0 gridItem = %+v, want row=1 col=0", c0Rec.gridItem)
	}
	if c1Rec.gridItem == nil || c1Rec.gridItem.row != 2 || c1Rec.gridItem.col != 0 || c1Rec.gridItem.table != tblRec {
		t.Fatalf("c1 gridItem = %+v, want row=2 col=0", c1Rec.gridItem)
	}
	if r0Rec.selContainer != tblRec || r1Rec.selContainer != tblRec {
		t.Fatalf("rows under retained wrappers lost selContainer binding")
	}

	// 3. Pointer reuse on retained wrapper when inserting/removing a header row updates
	// gridItem.row and emits GridItemRow PropertyChanged; flipping Neutral <-> Retained
	// emits StructureChanged(ChildrenInvalidated) on the table.
	dynTree := newUIATree()
	sharedCell := &platform.AXNode{ID: "d-c0", Role: "cell", Label: "V", Checked: -1}
	sharedRow := &platform.AXNode{ID: "d-r0", Role: "row", Checked: -1, Children: []*platform.AXNode{sharedCell}}
	sharedWrap := &platform.AXNode{ID: "d-wrap", Role: "rowgroup", Label: "Sec", Checked: -1, Children: []*platform.AXNode{sharedRow}}
	insHdr := &platform.AXNode{ID: "d-hr", Role: "row", Checked: -1, Children: []*platform.AXNode{
		{ID: "d-h0", Role: "columnheader", Label: "H", Checked: -1},
	}}
	dynTree.apply(&platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{
		{ID: "d-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{sharedWrap}},
	}}, 400, 300, false, true)
	if dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row != 0 {
		t.Fatalf("initial reused cell row = %d, want 0", dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row)
	}
	_, evIns := dynTree.apply(&platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{
		{ID: "d-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{insHdr, sharedWrap}},
	}}, 400, 300, false, false)
	if dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row != 1 {
		t.Fatalf("after header insert cell row = %d, want 1", dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row)
	}
	sawRowShift := false
	for _, ev := range evIns {
		if ev.kind == uiaEventProperty && ev.propID == uiaPropGridItemRow && ev.sender.key.id == "d-c0" &&
			ev.oldVal == uiaI4Prop(0) && ev.newVal == uiaI4Prop(1) {
			sawRowShift = true
		}
	}
	if !sawRowShift {
		t.Fatalf("missing GridItemRow 0->1 PropertyChanged event: %+v", evIns)
	}
	// Flip wrapper from Retained -> Neutral (Label cleared) and remove header row,
	// then promote back Neutral -> Retained and assert both isControl and isContent each step.
	demotedWrap := &platform.AXNode{ID: "d-wrap", Role: "rowgroup", Checked: -1, Children: []*platform.AXNode{sharedRow}}
	_, evDemote := dynTree.apply(&platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{
		{ID: "d-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{demotedWrap}},
	}}, 400, 300, false, false)
	if p := dynTree.nodes[uiaNodeKey{id: "d-wrap"}].props; p.isControl || p.isContent {
		t.Fatalf("demoted neutral rowgroup = (ctrl=%v cnt=%v), want (false, false)", p.isControl, p.isContent)
	}
	if dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row != 0 {
		t.Fatalf("after header remove cell row = %d, want 0", dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row)
	}
	sawInvalidated := false
	for _, ev := range evDemote {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildrenInvalidated && ev.sender.key.id == "d-tbl" {
			sawInvalidated = true
		}
	}
	if !sawInvalidated {
		t.Fatalf("missing ChildrenInvalidated after Retained->Neutral IsControl flip: %+v", evDemote)
	}
	promotedWrap := &platform.AXNode{ID: "d-wrap", Role: "rowgroup", Label: "Restored", Checked: -1, Children: []*platform.AXNode{sharedRow}}
	_, evPromote := dynTree.apply(&platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{
		{ID: "d-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{promotedWrap}},
	}}, 400, 300, false, false)
	if p := dynTree.nodes[uiaNodeKey{id: "d-wrap"}].props; !p.isControl || !p.isContent {
		t.Fatalf("promoted retained rowgroup = (ctrl=%v cnt=%v), want (true, true)", p.isControl, p.isContent)
	}
	if dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row != 0 {
		t.Fatalf("after Neutral->Retained cell row = %d, want 0", dynTree.nodes[uiaNodeKey{id: "d-c0"}].gridItem.row)
	}
	sawPromoteInvalidated := false
	for _, ev := range evPromote {
		if ev.kind == uiaEventStruct && ev.structKind == uiaStructChildrenInvalidated && ev.sender.key.id == "d-tbl" {
			sawPromoteInvalidated = true
		}
	}
	if !sawPromoteInvalidated {
		t.Fatalf("missing ChildrenInvalidated after Neutral->Retained IsControl flip: %+v", evPromote)
	}

	// 4. Depth boundary (MaxTableWalkDepth = 256/257) and cycle guard terminate cleanly.
	cycWrap := &platform.AXNode{ID: "c-rg", Role: "rowgroup", Label: "Loop", Checked: -1}
	cycRow := &platform.AXNode{ID: "c-r0", Role: "row", Checked: -1}
	cycTbl := &platform.AXNode{ID: "c-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{cycWrap}}
	cycWrap.Children = []*platform.AXNode{cycTbl, cycRow}
	deep := &platform.AXNode{ID: "deep-r", Role: "row", Checked: -1}
	for range axplan.MaxTableWalkDepth + 1 {
		deep = &platform.AXNode{Role: "group", Checked: -1, Children: []*platform.AXNode{deep}}
	}
	edgeTree := newUIATree()
	edgeTree.apply(&platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{
		cycTbl,
		{ID: "deep-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{deep}},
	}}, 400, 300, false, true)
	if !edgeTree.nodes[uiaNodeKey{id: "c-rg"}].props.isControl {
		t.Fatal("cycle retained wrapper lost IsControlElement=true")
	}
	if edgeTree.nodes[uiaNodeKey{id: "deep-tbl"}].table.rowCount != 0 {
		t.Fatalf("depth > MaxTableWalkDepth table rowCount = %d, want 0", edgeTree.nodes[uiaNodeKey{id: "deep-tbl"}].table.rowCount)
	}
}
