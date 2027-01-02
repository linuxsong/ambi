package web

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func newActiveAXState() *webAXState {
	return &webAXState{active: true, needsFullReset: true}
}

func upsertByID(p axPatch, id uint32) (axPatchUpsert, bool) {
	for i := range p.upserts {
		if p.upserts[i].id == id {
			return p.upserts[i], true
		}
	}
	return axPatchUpsert{}, false
}

func upsertBySemID(s *webAXState, p axPatch, semID string) (axPatchUpsert, bool) {
	e := s.bySemanticID[semID]
	if e == nil {
		return axPatchUpsert{}, false
	}
	return upsertByID(p, e.id)
}

func TestAX63RoleMatrixAndAttributeRules(t *testing.T) {
	roles := []struct {
		node     platform.AXNode
		wantRole string
		check    func(t *testing.T, u axPatchUpsert)
	}{
		{node: platform.AXNode{Role: "window"}, wantRole: ""},
		{node: platform.AXNode{Role: "scrollarea"}, wantRole: ""},
		{node: platform.AXNode{Role: "statictext", Label: "L", Value: "V", Checked: -1}, wantRole: "", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.text != "L V" || u.attrs["aria-label"] != "" {
				t.Fatalf("statictext = %+v", u)
			}
		}},
		{node: platform.AXNode{Role: "text", Label: "Only", Checked: -1}, wantRole: "", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.text != "Only" {
				t.Fatalf("text = %q", u.text)
			}
		}},
		{node: platform.AXNode{Role: "button", Label: "Toggle", Checked: 2}, wantRole: "button", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-pressed"] != "mixed" {
				t.Fatalf("button aria-pressed = %q, want mixed", u.attrs["aria-pressed"])
			}
			if _, has := u.attrs["aria-checked"]; has {
				t.Fatalf("button must not emit aria-checked: %v", u.attrs)
			}
		}},
		{node: platform.AXNode{Role: "checkbox", Label: "C", Checked: 1}, wantRole: "checkbox", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-checked"] != "true" {
				t.Fatalf("checkbox aria-checked = %q", u.attrs["aria-checked"])
			}
		}},
		{node: platform.AXNode{Role: "switch", Label: "S", Checked: 2}, wantRole: "switch", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-checked"] != "false" {
				t.Fatalf("switch must not emit mixed, got %q", u.attrs["aria-checked"])
			}
		}},
		{node: platform.AXNode{Role: "radio", Checked: 1}, wantRole: "radio"},
		{node: platform.AXNode{Role: "radiogroup"}, wantRole: "radiogroup"},
		{node: platform.AXNode{Role: "heading", Level: 3}, wantRole: "heading", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-level"] != "3" {
				t.Fatalf("heading level = %q", u.attrs["aria-level"])
			}
		}},
		{node: platform.AXNode{Role: "heading", Level: 0}, wantRole: "heading", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if _, has := u.attrs["aria-level"]; has {
				t.Fatalf("heading Level=0 must omit aria-level")
			}
		}},
		{node: platform.AXNode{Role: "document"}, wantRole: "document"},
		{node: platform.AXNode{Role: "article"}, wantRole: "article"},
		{node: platform.AXNode{Role: "paragraph"}, wantRole: "paragraph"},
		{node: platform.AXNode{Role: "blockquote"}, wantRole: "blockquote"},
		{node: platform.AXNode{Role: "code"}, wantRole: "code"},
		{node: platform.AXNode{Role: "list"}, wantRole: "list"},
		{node: platform.AXNode{Role: "listbox"}, wantRole: "listbox"},
		{node: platform.AXNode{Role: "row", Index: new(0), Count: new(5)}, wantRole: "row", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-posinset"] != "1" || u.attrs["aria-setsize"] != "5" || u.attrs["aria-selected"] != "false" {
				t.Fatalf("row attrs = %v", u.attrs)
			}
		}},
		{node: platform.AXNode{Role: "option"}, wantRole: "option"},
		{node: platform.AXNode{Role: "listitem"}, wantRole: "listitem"},
		{node: platform.AXNode{Role: "tree"}, wantRole: "tree"},
		{node: platform.AXNode{Role: "treeitem", Level: 2, Expanded: new(true)}, wantRole: "treeitem"},
		{node: platform.AXNode{Role: "table"}, wantRole: "table"},
		{node: platform.AXNode{Role: "treegrid"}, wantRole: "treegrid"},
		{node: platform.AXNode{Role: "grid"}, wantRole: "grid"},
		{node: platform.AXNode{Role: "gridcell"}, wantRole: "gridcell"},
		{node: platform.AXNode{Role: "cell"}, wantRole: "cell"},
		{node: platform.AXNode{Role: "columnheader"}, wantRole: "columnheader"},
		{node: platform.AXNode{Role: "textfield", Value: "secret", ValueText: "masked", Secure: true, Actions: []string{"set_value"}}, wantRole: "textbox", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.text != "" || u.attrs["aria-valuetext"] != "" || u.attrs["aria-roledescription"] != "password" {
				t.Fatalf("secure textfield leaked value: %+v", u)
			}
		}},
		{node: platform.AXNode{Role: "textfield", Value: "hi", ValueText: "vt", Multiline: true, Actions: []string{"set_value"}}, wantRole: "textbox", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.text != "hi" || u.attrs["aria-multiline"] != "true" {
				t.Fatalf("multiline textbox = %+v", u)
			}
			if _, has := u.attrs["aria-valuetext"]; has {
				t.Fatalf("textbox must not emit aria-valuetext: %v", u.attrs)
			}
		}},
		{node: platform.AXNode{Role: "searchbox", Value: "q", ValueText: "vt", Actions: []string{"set_value"}}, wantRole: "searchbox", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-multiline"] != "false" {
				t.Fatalf("single-line searchbox must set aria-multiline=false")
			}
			if _, has := u.attrs["aria-valuetext"]; has {
				t.Fatalf("searchbox must not emit aria-valuetext")
			}
		}},
		{node: platform.AXNode{Role: "combobox", Value: "x", ValueText: "vt", Children: []*platform.AXNode{{ID: "cb-kid", Role: "statictext", Label: "K"}}}, wantRole: "combobox", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.text != "" {
				t.Fatalf("combobox with children must not write textContent, got %q", u.text)
			}
			if _, has := u.attrs["aria-valuetext"]; has {
				t.Fatalf("combobox must not emit aria-valuetext")
			}
		}},
		{node: platform.AXNode{Role: "datefield", Actions: []string{"set_value"}, ValueText: "bad"}, wantRole: "textbox", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if _, has := u.attrs["aria-valuetext"]; has {
				t.Fatalf("editable datefield must not emit aria-valuetext")
			}
			if u.attrs["aria-roledescription"] != "date field" {
				t.Fatalf("datefield roledescription = %q", u.attrs["aria-roledescription"])
			}
		}},
		{node: platform.AXNode{Role: "timefield"}, wantRole: "group"},
		{node: platform.AXNode{Role: "daterangefield"}, wantRole: "group"},
		{node: platform.AXNode{Role: "colorwell", Editable: true}, wantRole: "textbox"},
		{node: platform.AXNode{Role: "slider", Value: "5", ValueText: "5%", Min: new(0.0), Max: new(10.0), Actions: []string{"set_value"}}, wantRole: "slider", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if !u.useRangeInput || u.tag != "input" || u.attrs["aria-valuetext"] != "5%" {
				t.Fatalf("slider = %+v", u)
			}
		}},
		{node: platform.AXNode{Role: "spinbutton", Value: "2", Min: new(0.0), Max: new(5.0)}, wantRole: "spinbutton"},
		{node: platform.AXNode{Role: "progressbar", Value: "50", Min: new(0.0), Max: new(100.0)}, wantRole: "progressbar"},
		{node: platform.AXNode{Role: "image", Label: "Logo"}, wantRole: "img"},
		{node: platform.AXNode{Role: "link", Label: "Docs"}, wantRole: "link"},
		{node: platform.AXNode{Role: "tablist"}, wantRole: "tablist"},
		{node: platform.AXNode{Role: "tab", Selected: true}, wantRole: "tab"},
		{node: platform.AXNode{Role: "tabpanel"}, wantRole: "tabpanel"},
		{node: platform.AXNode{Role: "toolbar"}, wantRole: "toolbar"},
		{node: platform.AXNode{Role: "separator", Min: new(10.0), Max: new(90.0), Value: "30", ValueText: "30px"}, wantRole: "separator", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-valuemin"] != "10" || u.attrs["aria-valuemax"] != "90" || u.attrs["aria-valuenow"] != "30" || u.attrs["aria-valuetext"] != "30px" {
				t.Fatalf("splitter attrs = %v", u.attrs)
			}
		}},
		{node: platform.AXNode{Role: "menu"}, wantRole: "menu"},
		{node: platform.AXNode{Role: "menuitem"}, wantRole: "menuitem"},
		{node: platform.AXNode{Role: "menuitemcheckbox", Checked: 1}, wantRole: "menuitemcheckbox"},
		{node: platform.AXNode{Role: "menuitemradio", Checked: 2}, wantRole: "menuitemradio", check: func(t *testing.T, u axPatchUpsert) {
			t.Helper()
			if u.attrs["aria-checked"] != "false" {
				t.Fatalf("menuitemradio must not emit mixed, got %q", u.attrs["aria-checked"])
			}
		}},
		{node: platform.AXNode{Role: "menubar"}, wantRole: "menubar"},
		{node: platform.AXNode{Role: "dialog", Modal: true}, wantRole: "dialog"},
		{node: platform.AXNode{Role: "alertdialog"}, wantRole: "alertdialog"},
		{node: platform.AXNode{Role: "alert"}, wantRole: "alert"},
		{node: platform.AXNode{Role: "status"}, wantRole: "status"},
		{node: platform.AXNode{Role: "banner"}, wantRole: "banner"},
		{node: platform.AXNode{Role: "navigation"}, wantRole: "navigation"},
		{node: platform.AXNode{Role: "main"}, wantRole: "main"},
		{node: platform.AXNode{Role: "complementary"}, wantRole: "complementary"},
		{node: platform.AXNode{Role: "contentinfo"}, wantRole: "contentinfo"},
		{node: platform.AXNode{Role: "search"}, wantRole: "search"},
		{node: platform.AXNode{Role: "region", Label: "Main"}, wantRole: "region"},
		{node: platform.AXNode{Role: "region"}, wantRole: ""},
		{node: platform.AXNode{Role: "form", Label: "Login"}, wantRole: "form"},
		{node: platform.AXNode{Role: "form"}, wantRole: ""},
		{node: platform.AXNode{Role: "group", Label: "Box"}, wantRole: "group"},
		{node: platform.AXNode{Role: "group"}, wantRole: ""},
		{node: platform.AXNode{Role: "unknown_custom"}, wantRole: ""},
	}

	for i, tc := range roles {
		s := newActiveAXState()
		n := tc.node
		n.ID = fmt.Sprintf("n%d", i)
		n.X = float32(math.NaN())
		n.Y = float32(math.Inf(1))
		n.W = -5
		n.H = float32(math.Inf(-1))
		if n.Role != "button" && n.Role != "checkbox" && n.Role != "switch" && n.Role != "radio" && n.Role != "menuitemcheckbox" && n.Role != "menuitemradio" {
			n.Checked = -1
		}
		patch, ok, overflow := s.sync(&n)
		if !ok || overflow {
			t.Fatalf("case %d (%s): sync failed ok=%t overflow=%t", i, n.Role, ok, overflow)
		}
		u, found := upsertBySemID(s, patch, n.ID)
		if !found {
			t.Fatalf("case %d (%s): missing upsert", i, n.Role)
		}
		if u.role != tc.wantRole {
			t.Fatalf("case %d (%s): role = %q, want %q", i, n.Role, u.role, tc.wantRole)
		}
		if u.winX != 0 || u.winY != 0 || u.w != 0 || u.h != 0 {
			t.Fatalf("case %d (%s): geometry not sanitized: %v,%v,%v,%v", i, n.Role, u.winX, u.winY, u.w, u.h)
		}
		if tc.check != nil {
			tc.check(t, u)
		}
	}

	// webview is skipped completely.
	s := newActiveAXState()
	root := &platform.AXNode{
		ID:   "win",
		Role: "window",
		Children: []*platform.AXNode{
			{ID: "wv", Role: "webview", Children: []*platform.AXNode{{ID: "wv-kid", Role: "button"}}},
		},
	}
	patch, ok, _ := s.sync(root)
	if !ok || len(patch.upserts) != 1 || s.bySemanticID["wv"] != nil || s.bySemanticID["wv-kid"] != nil {
		t.Fatalf("webview must be skipped: %+v", patch)
	}
}

func TestAXStaticListAndTableElevationAndHeaderOffsets(t *testing.T) {
	// Dynamic Selected alone must NOT promote plain list to listbox.
	s := newActiveAXState()
	plainList := &platform.AXNode{
		ID: "l-static", Role: "list",
		Children: []*platform.AXNode{{ID: "r1", Role: "row", Selected: true}},
	}
	p, ok, _ := s.sync(plainList)
	if !ok {
		t.Fatal("sync plainList failed")
	}
	if u, _ := upsertBySemID(s, p, "l-static"); u.role != "list" {
		t.Fatalf("Selected-only list promoted to %q", u.role)
	}
	if u, _ := upsertBySemID(s, p, "r1"); u.role != "listitem" {
		t.Fatalf("row in static list got %q, want listitem", u.role)
	}

	// Pure static predicates (press, deselect, HighlightableSuggestion, Multiselectable) promote to listbox.
	for _, tc := range []*platform.AXNode{
		{ID: "lp", Role: "list", Children: []*platform.AXNode{{ID: "rp", Role: "row", Actions: []string{"press"}}}},
		{ID: "ld", Role: "list", Children: []*platform.AXNode{{ID: "rd", Role: "row", Actions: []string{"deselect"}}}},
		{ID: "lh", Role: "list", Children: []*platform.AXNode{{ID: "rh", Role: "row", HighlightableSuggestion: true}}},
		{ID: "lm", Role: "list", Multiselectable: true, Children: []*platform.AXNode{{ID: "rm", Role: "row"}}},
		{ID: "lexplicit", Role: "listbox", Children: []*platform.AXNode{{ID: "rexplicit", Role: "row"}}},
	} {
		st := newActiveAXState()
		pp, _, _ := st.sync(tc)
		if u, _ := upsertBySemID(st, pp, tc.ID); u.role != "listbox" {
			t.Fatalf("list %s got %q, want listbox", tc.ID, u.role)
		}
		if u, _ := upsertBySemID(st, pp, tc.Children[0].ID); u.role != "option" {
			t.Fatalf("row %s got %q, want option", tc.Children[0].ID, u.role)
		}
	}

	// Interactive table -> grid, dataList & neutral scrollarea wrapper -> role="none" with stripped
	// tabindex/global ARIA, named scrollarea wrapper -> retained role="rowgroup" with aria-label,
	// auxiliary group untouched, headerCount shifts rowindex & rowcount, focusProxyID delegates ActionFocus.
	auxGrp := &platform.AXNode{ID: "aux", Role: "group", Label: "Summary", Checked: -1}
	dataRow := &platform.AXNode{
		ID: "drow0", Role: "row", Index: new(0), Checked: -1,
		Children: []*platform.AXNode{{ID: "c0", Role: "cell", Label: "A", Checked: -1, Actions: []string{"press"}}},
	}
	dataList := &platform.AXNode{
		ID: "dlist", Role: "list", Label: "ShouldStrip", Focused: true, Count: new(10), Checked: -1,
		Actions: []string{"focus"}, Children: []*platform.AXNode{dataRow},
	}
	headerRow := &platform.AXNode{
		ID: "hrow", Role: "row", Checked: -1,
		Children: []*platform.AXNode{{ID: "h0", Role: "columnheader", Label: "Col0", Checked: -1}},
	}
	anonScroll := &platform.AXNode{
		ID: "wrap", Role: "scrollarea", Scroller: true, Checked: -1,
		Children: []*platform.AXNode{dataList},
	}
	tbl := &platform.AXNode{
		ID: "tbl", Role: "table", Label: "Users", Checked: -1,
		Children: []*platform.AXNode{headerRow, anonScroll, auxGrp},
	}
	s2 := newActiveAXState()
	p2, ok, _ := s2.sync(tbl)
	if !ok {
		t.Fatal("sync tbl failed")
	}
	tu, _ := upsertBySemID(s2, p2, "tbl")
	if tu.role != "grid" || !tu.focusable || tu.attrs["aria-rowcount"] != "11" || tu.attrs["aria-colcount"] != "1" {
		t.Fatalf("table upsert = %+v", tu)
	}
	wu, _ := upsertBySemID(s2, p2, "wrap")
	du, _ := upsertBySemID(s2, p2, "dlist")
	if wu.role != "none" || wu.focusable || len(wu.attrs) != 0 {
		t.Fatalf("anonymous scrollarea wrapper not stripped: %+v", wu)
	}
	if du.role != "none" || du.focusable || len(du.attrs) != 0 {
		t.Fatalf("dataList not stripped: %+v", du)
	}
	au, _ := upsertBySemID(s2, p2, "aux")
	if au.role != "group" || au.attrs["aria-label"] != "Summary" {
		t.Fatalf("aux group was wrongly stripped: %+v", au)
	}
	ru, _ := upsertBySemID(s2, p2, "drow0")
	if ru.attrs["aria-rowindex"] != "2" {
		t.Fatalf("data row aria-rowindex = %q, want 2 (1-based after 1 header)", ru.attrs["aria-rowindex"])
	}
	cu, _ := upsertBySemID(s2, p2, "c0")
	if cu.role != "gridcell" || cu.attrs["aria-colindex"] != "1" {
		t.Fatalf("gridcell = %+v", cu)
	}
	// Named scrollarea wrapper inside a table is retained as role="rowgroup" with aria-label
	// while forwarding table context to descendant rows and cells.
	namedScroll := &platform.AXNode{
		ID: "wrap-named", Role: "scrollarea", Label: "WrapStrip", Scroller: true, Checked: -1,
		Children: []*platform.AXNode{dataList},
	}
	namedTbl := &platform.AXNode{
		ID: "tbl-named", Role: "table", Label: "Users", Checked: -1,
		Children: []*platform.AXNode{headerRow, namedScroll, auxGrp},
	}
	sNamed := newActiveAXState()
	pNamed, okNamed, _ := sNamed.sync(namedTbl)
	if !okNamed {
		t.Fatal("sync namedTbl failed")
	}
	nwu, _ := upsertBySemID(sNamed, pNamed, "wrap-named")
	if nwu.role != "rowgroup" || nwu.attrs["aria-label"] != "WrapStrip" || !nwu.scroller {
		t.Fatalf("named scrollarea wrapper = %+v, want role=rowgroup aria-label=WrapStrip scroller=true", nwu)
	}
	nru, _ := upsertBySemID(sNamed, pNamed, "drow0")
	if nru.role != "row" || nru.attrs["aria-rowindex"] != "2" {
		t.Fatalf("row under named scrollarea wrapper = %+v, want role=row aria-rowindex=2", nru)
	}
	ncu, _ := upsertBySemID(sNamed, pNamed, "c0")
	if ncu.role != "gridcell" || ncu.attrs["aria-colindex"] != "1" {
		t.Fatalf("cell under named scrollarea wrapper = %+v, want role=gridcell aria-colindex=1", ncu)
	}
	// Focus proxy forwards ActionFocus from table (even without semanticID on table).
	tbl.ID = ""
	s3 := newActiveAXState()
	p3, _, _ := s3.sync(tbl)
	var rootID uint32
	for _, u := range p3.upserts {
		if u.parentID == 0 {
			rootID = u.id
			break
		}
	}
	rootEntry := s3.byID[rootID]
	tid, act, allowed := s3.resolveAction(rootEntry.id, rootEntry.actionEpoch, AXActionFocus)
	if !allowed || tid != "dlist" || act != "focus" {
		t.Fatalf("focusProxy resolveAction = (%q, %q, %t), want (dlist, focus, true)", tid, act, allowed)
	}

	// treegrid always keeps role="treegrid" and maps cells to gridcell.
	tg := &platform.AXNode{
		ID: "tg", Role: "treegrid",
		Children: []*platform.AXNode{{ID: "tgr", Role: "row", Children: []*platform.AXNode{{ID: "tgc", Role: "cell"}}}},
	}
	s4 := newActiveAXState()
	p4, _, _ := s4.sync(tg)
	if u, _ := upsertBySemID(s4, p4, "tg"); u.role != "treegrid" {
		t.Fatalf("treegrid mutated to %q", u.role)
	}
	if u, _ := upsertBySemID(s4, p4, "tgc"); u.role != "gridcell" {
		t.Fatalf("treegrid cell got %q, want gridcell", u.role)
	}
}

func TestAXDirtyParentsSubtreeSkipAndMoveAndModalPopup(t *testing.T) {
	leaf := &platform.AXNode{ID: "leaf", Role: "button", Label: "L", Actions: []string{"press"}}
	branch := &platform.AXNode{ID: "branch", Role: "group", Label: "B", Children: []*platform.AXNode{leaf}}
	root := &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{branch}}

	s := newActiveAXState()
	p1, ok, _ := s.sync(root)
	if !ok || !p1.fullReset || len(p1.upserts) != 3 {
		t.Fatalf("initial sync = %+v", p1)
	}
	// Identical pointer tree emits no diff and keeps skipped descendants alive.
	if p2, send, _ := s.sync(root); send {
		t.Fatalf("expected no-op diff on identical tree, got %+v", p2)
	}
	if s.bySemanticID["leaf"] == nil {
		t.Fatal("skipped descendant was mistakenly retired")
	}

	// Focus-only change (no upsert/remove property diff) must still emit a patch carrying new focusNodeID.
	leafFocused := *leaf
	leafFocused.Focused = true
	branchFocus := &platform.AXNode{ID: "branch", Role: "group", Label: "B", Children: []*platform.AXNode{&leafFocused}}
	rootFocus := &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{branchFocus}}
	pFocus, sendFocus, _ := s.sync(rootFocus)
	if !sendFocus || pFocus.focusNodeID != s.bySemanticID["leaf"].id {
		t.Fatalf("focus-only change must emit patch with focusNodeID=%d, got send=%t patch=%+v",
			s.bySemanticID["leaf"].id, sendFocus, pFocus)
	}

	// Reorder + move leaf out to a sibling container (dirtyParents marks ancestors).
	branchMoved := &platform.AXNode{ID: "branch", Role: "group", Label: "B"}
	sib := &platform.AXNode{ID: "sib", Role: "group", Label: "S", Children: []*platform.AXNode{leaf}}
	root2 := &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{sib, branchMoved}}
	p3, send, _ := s.sync(root2)
	if !send || p3.fullReset {
		t.Fatalf("expected incremental patch, got send=%t fullReset=%t", send, p3.fullReset)
	}
	if ru, found := upsertBySemID(s, p3, "root"); !found || ru.childIDs[0] != s.bySemanticID["sib"].id {
		t.Fatalf("reordered root childIDs missing: %+v", ru)
	}

	// Nested + sibling modal picks subtreeFocusedModalID over unfocused modal; cross-subtree treegrid popup exempt.
	opt2 := &platform.AXNode{ID: "opt2", Role: "row", Label: "Opt2", Actions: []string{"select"}}
	popup := &platform.AXNode{ID: "pop", Role: "treegrid", Children: []*platform.AXNode{opt2}}
	cb := &platform.AXNode{ID: "cb", Role: "combobox", Label: "Pick", Focused: true, ActiveDescendantID: "opt2"}
	m1 := &platform.AXNode{ID: "m1", Role: "dialog", Modal: true, Children: []*platform.AXNode{&platform.AXNode{ID: "bgbtn", Role: "button", Actions: []string{"press"}}}}
	m2 := &platform.AXNode{ID: "m2", Role: "dialog", Modal: true, Children: []*platform.AXNode{cb}}
	outside := &platform.AXNode{ID: "out", Role: "button", Actions: []string{"press"}}
	mroot := &platform.AXNode{ID: "mroot", Role: "window", Children: []*platform.AXNode{m1, m2, popup, outside}}

	sm := newActiveAXState()
	pm, ok, _ := sm.sync(mroot)
	if !ok {
		t.Fatal("modal sync failed")
	}
	if pm.modalNodeID != sm.bySemanticID["m2"].id {
		t.Fatalf("modalNodeID = %d, want m2=%d", pm.modalNodeID, sm.bySemanticID["m2"].id)
	}
	cbu, _ := upsertBySemID(sm, pm, "cb")
	if len(cbu.ownsIDs) != 1 || cbu.ownsIDs[0] != sm.bySemanticID["pop"].id || len(cbu.controlsIDs) != 1 {
		t.Fatalf("combobox owns/controls = %+v", cbu)
	}
	if !sm.isAllowedByModal(sm.bySemanticID["opt2"].id) {
		t.Fatal("opt2 inside cross-subtree treegrid popup must be allowed by modal guard")
	}
	if sm.isAllowedByModal(sm.bySemanticID["out"].id) {
		t.Fatal("outside button must be blocked by modal guard")
	}
}

func TestAXTruncatedPinnedCriticalPathAndOverflow(t *testing.T) {
	kids := make([]*platform.AXNode, 0, MaxAXNodes+5)
	for i := range MaxAXNodes + 3 {
		kids = append(kids, &platform.AXNode{ID: fmt.Sprintf("k%d", i), Role: "statictext", Label: "x"})
	}
	// Place focused target past MaxAXNodes so first pass truncates it.
	crit := &platform.AXNode{ID: "crit", Role: "button", Label: "Critical", Focused: true, Actions: []string{"press"}}
	kids = append(kids, crit)
	root := &platform.AXNode{ID: "root", Role: "window", Children: kids}

	s := newActiveAXState()
	p, ok, overflow := s.sync(root)
	if !ok || overflow {
		t.Fatalf("pinned sync failed ok=%t overflow=%t", ok, overflow)
	}
	if !p.fullReset || p.focusNodeID == 0 || s.bySemanticID["crit"] == nil {
		t.Fatalf("expected fullReset including critical focused target, got fullReset=%t focus=%d", p.fullReset, p.focusNodeID)
	}
	if len(s.byID) > MaxAXNodes {
		t.Fatalf("surviving nodes = %d exceeds MaxAXNodes=%d", len(s.byID), MaxAXNodes)
	}

	// patchSeq overflow fails closed at maxSafeJSInt-1 (reserving maxSafeJSInt for terminal clear).
	s.patchSeq = maxSafeJSInt - 1
	_, send, ov := s.sync(&platform.AXNode{ID: "root2", Role: "window"})
	if send || !ov {
		t.Fatalf("patchSeq overflow expected (send=false, overflow=true), got (%t, %t)", send, ov)
	}
}

type fakeAXTextFocusHandler struct {
	platform.Handler
	focusedID string
	markStart int
}

func (h *fakeAXTextFocusHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{MarkStart: h.markStart}, true
}
func (h *fakeAXTextFocusHandler) TextInputFocused(id string) bool { return id == h.focusedID }

func TestAXStage4A2GridEnterScrollerLiveRangeAndSaturation(t *testing.T) {
	// 1. Native grid vs static table vs elevated table + FocusActiveID / DataListActiveDescendant dual fallback.
	gridCell := &platform.AXNode{ID: "g-cell", Role: "cell", Label: "GC", Selected: true}
	gridRow := &platform.AXNode{ID: "g-row", Role: "row", Actions: []string{"select"}, Children: []*platform.AXNode{gridCell}}
	gridDL := &platform.AXNode{ID: "g-dl", Role: "list", Focused: true, Children: []*platform.AXNode{gridRow}}
	gridRow.Selected = true
	grid := &platform.AXNode{ID: "g1", Role: "grid", Children: []*platform.AXNode{gridDL}}

	gridADRow := &platform.AXNode{ID: "ga-row", Role: "row", Children: []*platform.AXNode{{ID: "ga-cell", Role: "cell"}}}
	gridADDL := &platform.AXNode{Role: "list", ActiveDescendantID: "ga-row", Children: []*platform.AXNode{gridADRow}}
	gridAD := &platform.AXNode{ID: "g2", Role: "grid", Focused: true, Children: []*platform.AXNode{gridADDL}}

	staticCell := &platform.AXNode{ID: "st-cell", Role: "cell", Label: "SC"}
	staticTbl := &platform.AXNode{ID: "st-t", Role: "table", Children: []*platform.AXNode{{ID: "st-r", Role: "row", Children: []*platform.AXNode{staticCell}}}}

	s := newActiveAXState()
	p, ok, _ := s.sync(&platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{grid, gridAD, staticTbl}})
	if !ok {
		t.Fatal("grid sync failed")
	}
	if p.textBridgeNodeID != 0 || p.textBridgeLinkSeq != 0 {
		t.Fatalf("pure sync must leave textBridge link fields zeroed: %d/%d", p.textBridgeNodeID, p.textBridgeLinkSeq)
	}
	if u, _ := upsertBySemID(s, p, "g-cell"); u.role != "gridcell" || u.attrs["aria-selected"] != "true" {
		t.Fatalf("native grid cell = %+v, want gridcell with aria-selected=true", u)
	}
	if u, _ := upsertBySemID(s, p, "g1"); u.activeDescID != s.bySemanticID["g-row"].id {
		t.Fatalf("grid FocusActiveID proxy failed: got %d want %d", u.activeDescID, s.bySemanticID["g-row"].id)
	}
	if u, _ := upsertBySemID(s, p, "g2"); u.activeDescID != s.bySemanticID["ga-row"].id {
		t.Fatalf("grid DataListActiveDescendant fallback failed: got %d want %d", u.activeDescID, s.bySemanticID["ga-row"].id)
	}
	if u, _ := upsertBySemID(s, p, "st-cell"); u.role != "cell" {
		t.Fatalf("static table cell promoted to %q", u.role)
	}

	// Native grid proxy ActiveDescendant enters T3 critical path under MaxAXNodes pressure.
	filler := make([]*platform.AXNode, 0, MaxAXNodes+5)
	for i := range MaxAXNodes {
		filler = append(filler, &platform.AXNode{ID: fmt.Sprintf("gf%d", i), Role: "statictext", Label: "x"})
	}
	critRow := &platform.AXNode{ID: "crit-gr", Role: "row", Selected: true, Children: []*platform.AXNode{{ID: "crit-gc", Role: "cell"}}}
	critDL := &platform.AXNode{Role: "list", ActiveDescendantID: "crit-gr", Children: []*platform.AXNode{critRow}}
	critGrid := &platform.AXNode{ID: "crit-g", Role: "grid", Focused: true, Children: []*platform.AXNode{critDL}}
	filler = append(filler, critGrid)
	sGridCrit := newActiveAXState()
	pgc, ok, ov := sGridCrit.sync(&platform.AXNode{ID: "r-gc", Role: "window", Children: filler})
	if !ok || ov || sGridCrit.bySemanticID["crit-gr"] == nil {
		t.Fatalf("native grid proxy target evicted: ok=%t ov=%t", ok, ov)
	}
	if gu, _ := upsertBySemID(sGridCrit, pgc, "crit-g"); gu.activeDescID != sGridCrit.bySemanticID["crit-gr"].id {
		t.Fatalf("native grid crit activeDescID = %d, want %d", gu.activeDescID, sGridCrit.bySemanticID["crit-gr"].id)
	}

	// 2. axplan.EnterScroller: invisible parent scroller keeps active=true empty clip so nested scroller cannot resurrect child.
	nestedBtn := &platform.AXNode{ID: "nested-btn", Role: "button", X: 10, Y: 10, W: 50, H: 50}
	innerSc := &platform.AXNode{ID: "inner-sc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 100, H: 100, Children: []*platform.AXNode{nestedBtn}}
	outerSc := &platform.AXNode{ID: "outer-sc", Role: "scrollarea", Scroller: true, X: 500, Y: 500, W: 100, H: 100, Children: []*platform.AXNode{innerSc}}
	rootSc := &platform.AXNode{ID: "root-sc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 100, H: 100, Children: []*platform.AXNode{outerSc}}
	nanSc := &platform.AXNode{ID: "nan-sc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 100, H: 100, ShiftX: float32(math.NaN()), Children: []*platform.AXNode{{ID: "nan-btn", Role: "button", X: 10, Y: 10, W: 20, H: 20}}}
	ssc := newActiveAXState()
	psc, _, _ := ssc.sync(&platform.AXNode{ID: "sr", Role: "window", Children: []*platform.AXNode{rootSc, nanSc}})
	if u, _ := upsertBySemID(ssc, psc, "nested-btn"); u.w != 0 || u.h != 0 {
		t.Fatalf("nested scroller resurrected clipped child: %+v", u)
	}
	if u, _ := upsertBySemID(ssc, psc, "nan-btn"); u.w != 0 || u.h != 0 {
		t.Fatalf("non-finite ShiftX scroller failed open: %+v", u)
	}

	// 3. Busy fingerprint bump, editable combobox aria-autocomplete, Live=="off"/defaults, text truncation, range edges.
	cb := &platform.AXNode{ID: "cb-ed", Role: "combobox", Editable: true, Value: "a", Actions: []string{"set_value"}}
	stOff := &platform.AXNode{ID: "st-off", Role: "status", Live: "off"}
	alOff := &platform.AXNode{ID: "al-off", Role: "alert", Live: "off"}
	stDef := &platform.AXNode{ID: "st-def", Role: "status"}
	alDef := &platform.AXNode{ID: "al-def", Role: "alert"}
	liveRegion := &platform.AXNode{
		ID:       "reg-assert",
		Role:     "region",
		Label:    "Live",
		Live:     "assertive",
		Children: []*platform.AXNode{{ID: "grp-muted", Role: "group", Label: "Muted", Live: "off"}},
	}
	bigText := &platform.AXNode{ID: "big-t", Role: "statictext", Value: strings.Repeat("你", MaxAXValueBytes)}
	minOnly := &platform.AXNode{ID: "sl-min", Role: "slider", Min: new(1.0), Value: "2", Actions: []string{"set_value"}}
	equalRange := &platform.AXNode{ID: "sl-eq", Role: "slider", Min: new(5.0), Max: new(5.0), Value: "5", Actions: []string{"set_value"}}
	busyRange := &platform.AXNode{ID: "sl-busy", Role: "slider", Min: new(0.0), Max: new(10.0), Value: "5", Busy: true, Actions: []string{"set_value"}}
	secRange := &platform.AXNode{ID: "sl-sec", Role: "slider", Min: new(0.0), Max: new(10.0), Secure: true, Actions: []string{"set_value"}}
	sb := newActiveAXState()
	pb, _, _ := sb.sync(&platform.AXNode{ID: "br", Role: "window", Children: []*platform.AXNode{cb, stOff, alOff, stDef, alDef, liveRegion, bigText, minOnly, equalRange, busyRange, secRange}})
	if u, _ := upsertBySemID(sb, pb, "cb-ed"); u.attrs["aria-autocomplete"] != "list" {
		t.Fatalf("editable combobox missing aria-autocomplete=list: %v", u.attrs)
	}
	if u, _ := upsertBySemID(sb, pb, "st-off"); u.attrs["aria-live"] != "off" {
		t.Fatalf("status Live=off got %q", u.attrs["aria-live"])
	}
	if u, _ := upsertBySemID(sb, pb, "al-off"); u.attrs["aria-live"] != "off" {
		t.Fatalf("alert Live=off got %q", u.attrs["aria-live"])
	}
	if u, _ := upsertBySemID(sb, pb, "reg-assert"); u.attrs["aria-live"] != "assertive" {
		t.Fatalf("region Live=assertive got %q", u.attrs["aria-live"])
	}
	if u, _ := upsertBySemID(sb, pb, "grp-muted"); u.attrs["aria-live"] != "off" {
		t.Fatalf("nested group Live=off got %q, want off", u.attrs["aria-live"])
	}
	if u, _ := upsertBySemID(sb, pb, "st-def"); u.attrs["aria-live"] != "polite" {
		t.Fatalf("status default live got %q", u.attrs["aria-live"])
	}
	if u, _ := upsertBySemID(sb, pb, "al-def"); u.attrs["aria-live"] != "assertive" {
		t.Fatalf("alert default live got %q", u.attrs["aria-live"])
	}
	if u, _ := upsertBySemID(sb, pb, "big-t"); len(u.text) > MaxAXValueBytes || !utf8.ValidString(u.text) {
		t.Fatalf("statictext not truncated cleanly: len=%d", len(u.text))
	}
	if u, _ := upsertBySemID(sb, pb, "sl-min"); u.useRangeInput || u.attrs["aria-valuemin"] != "1" {
		t.Fatalf("single-bound slider wrong: %+v", u)
	}
	for _, id := range []string{"sl-eq", "sl-busy", "sl-sec"} {
		if u, _ := upsertBySemID(sb, pb, id); u.useRangeInput {
			t.Fatalf("%s must not render <input type=range>", id)
		}
	}
	if sb.bySemanticID["sl-busy"].canSetValue {
		t.Fatal("busy slider must have canSetValue=false")
	}
	epBefore := sb.bySemanticID["sl-busy"].actionEpoch
	unbusy := *busyRange
	unbusy.Busy = false
	_, _, _ = sb.sync(&platform.AXNode{ID: "br", Role: "window", Children: []*platform.AXNode{cb, stOff, alOff, stDef, alDef, bigText, minOnly, equalRange, &unbusy, secRange}})
	if sb.bySemanticID["sl-busy"].actionEpoch <= epBefore {
		t.Fatal("busy toggle must bump actionEpoch")
	}

	// 4. textBridgeLinkSeq monotonic watermarks and terminal saturation disallow reactivation.
	var sat webAXState
	if id, seq, ov := sat.peekTextBridgeLink(2); ov || id != 2 || seq != 1 {
		t.Fatalf("normal peek unexpected: (%d,%d,%t)", id, seq, ov)
	}
	sat.commitTextBridgeLink(2, 1)
	if sat.textBridgeLinkSeq != 1 || sat.lastSentTextLinkNodeID != 2 {
		t.Fatalf("commitTextBridgeLink did not advance: seq=%d id=%d", sat.textBridgeLinkSeq, sat.lastSentTextLinkNodeID)
	}
	sat.textBridgeLinkSeq = maxSafeJSInt - 1
	sat.lastSentTextLinkNodeID = 3
	if id, seq, ov := sat.peekTextBridgeLink(3); ov || id != 3 || seq != maxSafeJSInt-1 {
		t.Fatalf("same nodeID peek unexpected: (%d,%d,%t)", id, seq, ov)
	}
	if _, seq, ov := sat.peekTextBridgeLink(4); !ov || seq != maxSafeJSInt {
		t.Fatalf("overflow peek unexpected: (%d,%t)", seq, ov)
	}
	if _, ok := sat.advanceTextBridgeLink(4); ok {
		t.Fatal("advanceTextBridgeLink must fail at maxSafeJSInt-1")
	}
	sat.clearTree()
	if sat.lastSentTextLinkNodeID != 3 || sat.textBridgeLinkSeq != maxSafeJSInt-1 {
		t.Fatal("clearTree must not reset textBridgeLinkSeq or lastSentTextLinkNodeID")
	}
	if seq, ok := sat.terminalPatchSeq(); !ok || seq != maxSafeJSInt {
		t.Fatalf("terminalPatchSeq = (%d,%t)", seq, ok)
	}
	if _, ok := sat.terminalPatchSeq(); ok {
		t.Fatal("second terminalPatchSeq must be idempotent skip")
	}
	if sat.commitTerminalTextBridgeLink() != maxSafeJSInt || sat.lastSentTextLinkNodeID != 0 {
		t.Fatal("commitTerminalTextBridgeLink did not saturate cleanly")
	}
	sat.deactivate()
	if sat.beginActivate() {
		t.Fatal("beginActivate must fail when saturated at maxSafeJSInt")
	}
}

func TestAXActionEpochActionsAndSetValue(t *testing.T) {
	s := newActiveAXState()
	item := &platform.AXNode{
		ID: "it", Role: "option", Label: "A",
		HighlightableSuggestion: true,
		Expanded:                new(false),
		Actions:                 []string{"select", "deselect", "toggle", "press", "expand", "collapse", "increment", "decrement"},
	}
	slider := &platform.AXNode{
		ID: "sl", Role: "slider", Value: "5", Min: new(0.0), Max: new(10.0),
		Actions: []string{"set_value"},
	}
	tf := &platform.AXNode{
		ID: "tf", Role: "textfield", Value: "abc", Actions: []string{"set_value"},
	}
	root := &platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{item, slider, tf}}
	_, _, _ = s.sync(root)

	itE := s.bySemanticID["it"]
	ep1 := itE.actionEpoch
	if _, act, ok := s.resolveAction(itE.id, ep1, AXActionClick); !ok || act != "highlight_suggestion" {
		t.Fatalf("click priority got (%q, %t), want highlight_suggestion", act, ok)
	}
	if _, act, ok := s.resolveAction(itE.id, ep1, AXActionExpand); !ok || act != "expand" {
		t.Fatalf("expand got (%q, %t)", act, ok)
	}
	if _, _, ok := s.resolveAction(itE.id, ep1, AXActionCollapse); ok {
		t.Fatal("collapse must fail when Expanded=false")
	}
	// Mutating fingerprint bumps actionEpoch and rejects stale epoch.
	item2 := *item
	item2.HighlightableSuggestion = false
	item2.Selected = true
	_, _, _ = s.sync(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{&item2, slider, tf}})
	if itE.actionEpoch <= ep1 {
		t.Fatalf("actionEpoch did not bump: %d -> %d", ep1, itE.actionEpoch)
	}
	if _, _, ok := s.resolveAction(itE.id, ep1, AXActionClick); ok {
		t.Fatal("stale actionEpoch must be rejected")
	}
	if _, act, ok := s.resolveAction(itE.id, itE.actionEpoch, AXActionClick); !ok || act != "deselect" {
		t.Fatalf("selected item click got (%q, %t), want deselect", act, ok)
	}

	// SetValue guards: numeric NaN/Inf rejected, text and spinbutton blocked while composing on focused target only.
	slE := s.bySemanticID["sl"]
	if id, ok := s.resolveSetValue(slE.id, slE.actionEpoch, "7.5", nil, "", false); !ok || id != "sl" {
		t.Fatalf("valid numeric set_value rejected")
	}
	if _, ok := s.resolveSetValue(slE.id, slE.actionEpoch, "NaN", nil, "", false); ok {
		t.Fatal("NaN numeric set_value must be rejected")
	}
	// R1 P1-3: focused composing spinbutton must be blocked by D4640 composition guard; unfocused remains allowed.
	spNode := &platform.AXNode{ID: "sp", Role: "spinbutton", Value: "3", Min: new(0.0), Max: new(10.0), Actions: []string{"set_value"}}
	_, _, _ = s.sync(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{item, slider, tf, spNode}})
	spE := s.bySemanticID["sp"]
	if _, ok := s.resolveSetValue(spE.id, spE.actionEpoch, "4", nil, "sp", true); ok {
		t.Fatal("focused composing spinbutton set_value must be rejected")
	}
	if id, ok := s.resolveSetValue(spE.id, spE.actionEpoch, "4", nil, "other", true); !ok || id != "sp" {
		t.Fatalf("unfocused spinbutton set_value must be allowed while another field composes, got (%q,%t)", id, ok)
	}
	tfE := s.bySemanticID["tf"]
	fh := &fakeAXTextFocusHandler{focusedID: "tf", markStart: -1}
	if id, ok := s.resolveSetValue(tfE.id, tfE.actionEpoch, "hello", fh, "other", true); !ok || id != "tf" {
		t.Fatalf("worker composing on another field must not block target without native mark, got (%q,%t)", id, ok)
	}
	if _, ok := s.resolveSetValue(tfE.id, tfE.actionEpoch, "hello", fh, "tf", true); ok {
		t.Fatal("worker composing on matching focused target must be blocked")
	}
	fhMark := &fakeAXTextFocusHandler{focusedID: "tf", markStart: 0}
	if _, ok := s.resolveSetValue(tfE.id, tfE.actionEpoch, "hello", fhMark, "other", false); ok {
		t.Fatal("native TextState composing mark must block focused target even if workerComposing is false")
	}
	if id, ok := s.resolveSetValue(tfE.id, tfE.actionEpoch, "hello", nil, "other", true); !ok || id != "tf" {
		t.Fatal("unfocused text set_value must remain allowed while another field composes")
	}
	if id, ok := s.resolveSetValue(tfE.id, tfE.actionEpoch, "hello", fh, "tf", false); !ok || id != "tf" {
		t.Fatalf("valid text set_value rejected")
	}

	// Activation / staging lifecycle helpers.
	var st webAXState
	if !st.beginActivate() || st.beginActivate() {
		t.Fatal("beginActivate must succeed once while activating")
	}
	st.finishActivate()
	if st.stageRoot(&platform.AXNode{ID: "r"}, false) {
		t.Fatal("stageRoot while hidden must defer")
	}
	st.stageReset()
	if st.stageRoot(nil, false) || !st.consumePendingClear() || st.consumePendingClear() {
		t.Fatal("pendingClear transition mismatch")
	}

	// UTF-8 truncation preserves valid rune boundary.
	clipped := truncateUTF8Bytes(strings.Repeat("你", 5), 7)
	if !utf8.ValidString(clipped) || len(clipped) != 6 {
		t.Fatalf("truncateUTF8Bytes = %q (len=%d), want 6 valid bytes", clipped, len(clipped))
	}
}

func TestAXR1NestedModalDisclosureAndModalAncestorBlock(t *testing.T) {
	// DE-1 (Last in Preorder DFS): nested modals always pick innermost modal (even if outer has stale focus).
	innerUnfoc := &platform.AXNode{ID: "inner-u", Role: "dialog", Modal: true, Children: []*platform.AXNode{{ID: "ib", Role: "button", Actions: []string{"press"}}}}
	outerUnfoc := &platform.AXNode{ID: "outer-u", Role: "dialog", Modal: true, Focused: true, Children: []*platform.AXNode{innerUnfoc}}
	s := newActiveAXState()
	p, ok, _ := s.sync(&platform.AXNode{ID: "r1", Role: "window", Children: []*platform.AXNode{outerUnfoc}})
	if !ok || p.modalNodeID != s.bySemanticID["inner-u"].id {
		t.Fatalf("nested modal (outer stale focus) picked %d, want inner-u=%d", p.modalNodeID, s.bySemanticID["inner-u"].id)
	}

	// DE-1: Portal same-depth siblings pick later (topmost) modal even when lower modal holds stale focus.
	lowerDlg := &platform.AXNode{ID: "low-dlg", Role: "dialog", Modal: true, Children: []*platform.AXNode{{ID: "lb", Role: "button", Focused: true}}}
	upperDlg := &platform.AXNode{ID: "top-dlg", Role: "dialog", Modal: true, Children: []*platform.AXNode{{ID: "tb", Role: "button"}}}
	sp := newActiveAXState()
	pp, ok, _ := sp.sync(&platform.AXNode{ID: "r2", Role: "window", Children: []*platform.AXNode{lowerDlg, upperDlg}})
	if !ok || pp.modalNodeID != sp.bySemanticID["top-dlg"].id {
		t.Fatalf("same-depth sibling modals picked %d, want top-dlg=%d", pp.modalNodeID, sp.bySemanticID["top-dlg"].id)
	}

	// DE-1: Portal cross-depth siblings (wrapped depth=2 lower vs depth=1 upper) still pick later (topmost) modal.
	wrappedLower := &platform.AXNode{ID: "wrap", Role: "group", Children: []*platform.AXNode{{ID: "w-low", Role: "dialog", Modal: true}}}
	topShallow := &platform.AXNode{ID: "top-shallow", Role: "dialog", Modal: true}
	sx := newActiveAXState()
	px, ok, _ := sx.sync(&platform.AXNode{ID: "r3", Role: "window", Children: []*platform.AXNode{wrappedLower, topShallow}})
	if !ok || px.modalNodeID != sx.bySemanticID["top-shallow"].id {
		t.Fatalf("cross-depth sibling modals picked %d, want top-shallow=%d", px.modalNodeID, sx.bySemanticID["top-shallow"].id)
	}
	if got := findActiveModalNode(&platform.AXNode{ID: "r3", Role: "window", Children: []*platform.AXNode{wrappedLower, topShallow}}); got != topShallow {
		t.Fatalf("findActiveModalNode picked %v, want top-shallow", got)
	}

	// P1-5: Cross-subtree popup ancestor outside modal must NOT be allowed by modal guard.
	opt := &platform.AXNode{ID: "opt-x", Role: "row", Actions: []string{"select"}}
	pop := &platform.AXNode{ID: "pop-x", Role: "listbox", Children: []*platform.AXNode{opt}}
	popAnc := &platform.AXNode{ID: "pop-anc", Role: "group", Label: "PortalHost", Children: []*platform.AXNode{pop}}
	cb := &platform.AXNode{ID: "cb-x", Role: "combobox", Focused: true, ActiveDescendantID: "opt-x"}
	dlg := &platform.AXNode{ID: "dlg-x", Role: "dialog", Modal: true, Children: []*platform.AXNode{cb}}
	sm := newActiveAXState()
	_, _, _ = sm.sync(&platform.AXNode{ID: "rm", Role: "window", Children: []*platform.AXNode{dlg, popAnc}})
	if !sm.isAllowedByModal(sm.bySemanticID["opt-x"].id) {
		t.Fatal("opt-x inside popup must be allowed")
	}
	if sm.isAllowedByModal(sm.bySemanticID["pop-anc"].id) {
		t.Fatal("popup ancestor outside modal must be blocked by isAllowedByModal")
	}

	// P1-6: Pure disclosure (expand/collapse only, no press) click fallback.
	disc := &platform.AXNode{ID: "disc", Role: "treeitem", Expanded: new(false), Actions: []string{"expand", "collapse"}}
	sd := newActiveAXState()
	_, _, _ = sd.sync(&platform.AXNode{ID: "rd", Role: "window", Children: []*platform.AXNode{disc}})
	de := sd.bySemanticID["disc"]
	if _, act, ok := sd.resolveAction(de.id, de.actionEpoch, AXActionClick); !ok || act != "expand" {
		t.Fatalf("collapsed disclosure click = (%q, %t), want expand", act, ok)
	}
	disc2 := *disc
	disc2.Expanded = new(true)
	_, _, _ = sd.sync(&platform.AXNode{ID: "rd", Role: "window", Children: []*platform.AXNode{&disc2}})
	if _, act, ok := sd.resolveAction(de.id, de.actionEpoch, AXActionClick); !ok || act != "collapse" {
		t.Fatalf("expanded disclosure click = (%q, %t), want collapse", act, ok)
	}
}

func TestAXR1Pinned768PriorityDAGCycleDepthAndDupID(t *testing.T) {
	// P1-7: cap / cap+1 pinned priority + DAG shared node not double-charged + never wipes whole tree.
	makeChain := func(prefix string, length int, leaf *platform.AXNode) *platform.AXNode {
		cur := leaf
		for i := length - 1; i >= 0; i-- {
			cur = &platform.AXNode{ID: fmt.Sprintf("%s-%d", prefix, i), Role: "group", Label: "g", Children: []*platform.AXNode{cur}}
		}
		return cur
	}
	filler := make([]*platform.AXNode, 0, MaxAXNodes+20)
	for i := range MaxAXNodes {
		filler = append(filler, &platform.AXNode{ID: fmt.Sprintf("f%d", i), Role: "statictext", Label: "f"})
	}
	sharedLeaf := &platform.AXNode{ID: "shared-foc", Role: "button", Focused: true, ActiveDescendantID: "ad-hi", Actions: []string{"press"}}
	activeModal := &platform.AXNode{ID: "act-m", Role: "dialog", Modal: true, Children: []*platform.AXNode{sharedLeaf}}
	visitedLowModal := &platform.AXNode{ID: "vis-lm", Role: "dialog", Modal: true}
	// P1-2 (D3612): 5 independent chains each depth <= MaxAXDepth (190 < 256) so total unique
	// low-priority modal ancestors exceed MaxAXPinnedNodes (768), genuinely triggering whole-chain rejection.
	lowChains := make([]*platform.AXNode, 0, 5)
	for c := range 5 {
		lowChains = append(lowChains, makeChain(fmt.Sprintf("lm%d", c), 190, &platform.AXNode{ID: fmt.Sprintf("low-m-%d", c), Role: "dialog", Modal: true}))
	}
	highChain := makeChain("hf", 3, activeModal)
	adTarget := &platform.AXNode{ID: "ad-hi", Role: "option", Label: "HighTarget"}
	filler = append([]*platform.AXNode{visitedLowModal}, filler...)
	filler = append(filler, highChain, sharedLeaf, adTarget)
	filler = append(filler, lowChains...)
	root := &platform.AXNode{ID: "pr", Role: "window", Children: filler}

	sp := newActiveAXState()
	pp, ok, ov := sp.sync(root)
	if !ok || ov || !pp.fullReset {
		t.Fatalf("pinned priority sync = (ok=%t, ov=%t, fullReset=%t)", ok, ov, pp.fullReset)
	}
	if len(sp.byID) == 0 || len(sp.byID) > MaxAXNodes {
		t.Fatalf("surviving nodes = %d invalid", len(sp.byID))
	}
	if sp.bySemanticID["shared-foc"] == nil || pp.focusNodeID == 0 {
		t.Fatal("high-priority focused node was evicted by low-priority chains")
	}
	if sp.bySemanticID["ad-hi"] == nil {
		t.Fatal("T3 ActiveDescendant target was evicted")
	}
	if sp.bySemanticID["low-m-4"] == nil || pp.modalNodeID != sp.bySemanticID["low-m-4"].id {
		t.Fatalf("DE-1 last-in-preorder modal low-m-4 should be active T2 modal, got modalNodeID=%d", pp.modalNodeID)
	}
	if sp.bySemanticID["low-m-3"] != nil {
		t.Fatal("expected excess T4 low-priority chain low-m-3 to be rejected once pinned cap reached 768")
	}

	// P1-7: DAG reserveBudget must not double-count shared pinned pointer; releaseBudget restores counts.
	dagNode := &platform.AXNode{ID: "dag", Role: "button"}
	regNode := &platform.AXNode{ID: "reg", Role: "button"}
	ws := sp.newWalkState(true, map[*platform.AXNode]struct{}{dagNode: {}})
	pk, ok1 := ws.reserveBudget(dagNode)
	if !ok1 || ws.pinnedUsed != 1 {
		t.Fatalf("first pinned reserve = (%t, %d)", ok1, ws.pinnedUsed)
	}
	if _, ok2 := ws.reserveBudget(dagNode); !ok2 || ws.pinnedUsed != 1 {
		t.Fatalf("second shared pinned reserve double-counted: (%t, %d)", ok2, ws.pinnedUsed)
	}
	rk, ok3 := ws.reserveBudget(regNode)
	if !ok3 || ws.regularUsed != 1 {
		t.Fatalf("regular reserve = (%t, %d)", ok3, ws.regularUsed)
	}
	ws.releaseBudget(dagNode, pk)
	ws.releaseBudget(regNode, rk)
	if ws.pinnedUsed != 0 || ws.regularUsed != 0 || len(ws.pinnedClaimed) != 0 {
		t.Fatalf("releaseBudget leaked counters: pinned=%d regular=%d claimed=%d", ws.pinnedUsed, ws.regularUsed, len(ws.pinnedClaimed))
	}

	// P1-8: table -> group -> table self-cycle must terminate cleanly without stack overflow.
	tbl := &platform.AXNode{ID: "cyc-tbl", Role: "table", Label: "Cycle"}
	grp := &platform.AXNode{ID: "cyc-grp", Role: "group", Label: "Wrap", Children: []*platform.AXNode{tbl}}
	tbl.Children = []*platform.AXNode{grp}
	sc := newActiveAXState()
	if _, ok, _ := sc.sync(tbl); !ok {
		t.Fatal("cyclic table failed to sync")
	}

	// MaxAXDepth = 256 boundary truncation.
	deep := &platform.AXNode{ID: "deep-end", Role: "button"}
	for i := MaxAXDepth + 5; i >= 0; i-- {
		deep = &platform.AXNode{ID: fmt.Sprintf("d%d", i), Role: "group", Children: []*platform.AXNode{deep}}
	}
	sd := newActiveAXState()
	if _, ok, _ := sd.sync(deep); !ok || sd.bySemanticID["deep-end"] != nil {
		t.Fatal("node past MaxAXDepth should be truncated")
	}

	// P1-8: Duplicate semanticID within same frame keeps primary in bySemanticID;
	// when primary disappears, surviving node reclaims semanticID on next frame.
	dupA := &platform.AXNode{ID: "dup", Role: "button", Label: "A", Actions: []string{"press"}}
	dupB := &platform.AXNode{ID: "dup", Role: "button", Label: "B", Actions: []string{"press"}}
	sdup := newActiveAXState()
	_, _, _ = sdup.sync(&platform.AXNode{ID: "dr", Role: "window", Children: []*platform.AXNode{dupA, dupB}})
	primary := sdup.bySemanticID["dup"]
	if primary == nil || primary.attrs["aria-label"] != "A" {
		t.Fatalf("primary duplicate lost: %+v", primary)
	}
	// Identical DAG pointer [n, n] must not produce duplicate childIDs.
	dagRoot := &platform.AXNode{ID: "dgr", Role: "window", Children: []*platform.AXNode{dupA, dupA}}
	sdag := newActiveAXState()
	_, _, _ = sdag.sync(dagRoot)
	if len(sdag.bySemanticID["dgr"].childIDs) == 2 && sdag.bySemanticID["dgr"].childIDs[0] == sdag.bySemanticID["dgr"].childIDs[1] {
		t.Fatalf("DAG [n,n] produced duplicate childIDs: %v", sdag.bySemanticID["dgr"].childIDs)
	}
	// A disappears, B takes over.
	_, _, _ = sdup.sync(&platform.AXNode{ID: "dr", Role: "window", Children: []*platform.AXNode{dupB}})
	if got := sdup.bySemanticID["dup"]; got == nil || got.attrs["aria-label"] != "B" {
		t.Fatalf("B did not reclaim semanticID dup: %+v", got)
	}
}

func TestAXR1StateGatingAnonymousDataListActiveDescClearRelDirtyAndClip(t *testing.T) {
	// P2-1: Read-only display group, button, and heading must NOT emit invalid aria-readonly/required/selected.
	s := newActiveAXState()
	root := &platform.AXNode{
		ID: "rg", Role: "window",
		Children: []*platform.AXNode{
			{ID: "ro-btn", Role: "button", Label: "B", ReadOnly: true, Required: true, Selected: true},
			{ID: "ro-hd", Role: "heading", Level: 1, ReadOnly: true, Required: true, Selected: true},
			{ID: "ro-dt", Role: "datefield", ReadOnly: true, Required: true},
		},
	}
	p, _, _ := s.sync(root)
	for _, id := range []string{"ro-btn", "ro-hd", "ro-dt"} {
		u, _ := upsertBySemID(s, p, id)
		for _, bad := range []string{"aria-readonly", "aria-required", "aria-selected"} {
			if _, has := u.attrs[bad]; has {
				t.Fatalf("%s unexpectedly emitted %s: %v", id, bad, u.attrs)
			}
		}
	}

	// P2-3: Anonymous table dataList (ID == "") still transfers ActiveDescendantID and Multiselectable to grid.
	row := &platform.AXNode{ID: "anon-row", Role: "row", Actions: []string{"select"}}
	anonDL := &platform.AXNode{Role: "list", Multiselectable: true, ActiveDescendantID: "anon-row", Children: []*platform.AXNode{row}}
	tbl := &platform.AXNode{ID: "anon-grid", Role: "table", Children: []*platform.AXNode{anonDL}}
	st := newActiveAXState()
	pt, _, _ := st.sync(&platform.AXNode{ID: "tr", Role: "window", Children: []*platform.AXNode{tbl}})
	gu, _ := upsertBySemID(st, pt, "anon-grid")
	if gu.attrs["aria-multiselectable"] != "true" || gu.activeDescID != st.bySemanticID["anon-row"].id {
		t.Fatalf("anonymous dataList inheritance failed: %+v", gu)
	}

	// P2-5: relDirty penetrates skipped owner subtree when target disappears; clearing ActiveDescendantID wipes owns/controls.
	opt := &platform.AXNode{ID: "p-opt", Role: "row", Actions: []string{"select"}}
	pop := &platform.AXNode{ID: "p-box", Role: "listbox", Children: []*platform.AXNode{opt}}
	cb := &platform.AXNode{ID: "p-cb", Role: "combobox", ActiveDescendantID: "p-opt"}
	ownerBranch := &platform.AXNode{ID: "p-wrap", Role: "group", Label: "Wrap", Children: []*platform.AXNode{cb}}
	sr := newActiveAXState()
	_, _, _ = sr.sync(&platform.AXNode{ID: "rr", Role: "window", Children: []*platform.AXNode{ownerBranch, pop}})
	if sr.bySemanticID["p-cb"].activeDescNodeID == 0 || len(sr.bySemanticID["p-cb"].ownsIDs) != 1 {
		t.Fatal("initial portal relation missing")
	}
	// ownerBranch pointer is unchanged (skipped), popup disappears -> relDirty must emit p-cb update.
	pr2, send2, _ := sr.sync(&platform.AXNode{ID: "rr", Role: "window", Children: []*platform.AXNode{ownerBranch}})
	if !send2 {
		t.Fatal("expected relDirty patch when portal target disappeared")
	}
	if u, ok := upsertBySemID(sr, pr2, "p-cb"); !ok || u.activeDescID != 0 || len(u.ownsIDs) != 0 || len(u.controlsIDs) != 0 {
		t.Fatalf("p-cb relation not cleared via relDirty: ok=%t u=%+v", ok, u)
	}
	// Re-establish then clear ActiveDescendantID on owner.
	_, _, _ = sr.sync(&platform.AXNode{ID: "rr", Role: "window", Children: []*platform.AXNode{ownerBranch, pop}})
	cbCleared := *cb
	cbCleared.ActiveDescendantID = ""
	_, _, _ = sr.sync(&platform.AXNode{ID: "rr", Role: "window", Children: []*platform.AXNode{&cbCleared, pop}})
	ce := sr.bySemanticID["p-cb"]
	if ce.activeDescNodeID != 0 || len(ce.ownsIDs) != 0 || len(ce.controlsIDs) != 0 {
		t.Fatalf("clearing ActiveDescendantID left stale relation fields: %+v", ce)
	}

	// P2-6: axClip clips visible scroller children and collapses offscreen nodes to (0,0,0,0), passing scroller=true.
	inChild := &platform.AXNode{ID: "in", Role: "button", X: 10, Y: 10, W: 50, H: 60}
	outChild := &platform.AXNode{ID: "out", Role: "button", X: 0, Y: 500, W: 40, H: 20}
	sc := &platform.AXNode{ID: "sc", Role: "scrollarea", Scroller: true, X: 0, Y: 0, W: 100, H: 40, ShiftY: -10, Children: []*platform.AXNode{inChild, outChild}}
	sclip := newActiveAXState()
	pc, _, _ := sclip.sync(&platform.AXNode{ID: "cr", Role: "window", Children: []*platform.AXNode{sc}})
	scu, _ := upsertBySemID(sclip, pc, "sc")
	inu, _ := upsertBySemID(sclip, pc, "in")
	outu, _ := upsertBySemID(sclip, pc, "out")
	if !scu.scroller {
		t.Fatal("scroller=true not propagated")
	}
	if inu.h != 40 {
		t.Fatalf("clipped inChild height = %v, want 40", inu.h)
	}
	if outu.w != 0 || outu.h != 0 {
		t.Fatalf("offscreen outChild should collapse to 0x0, got %vx%v", outu.w, outu.h)
	}

	// P1-1: deactivate preserves monotonic patchSeq, curGen, and nextNodeID.
	prevSeq, prevGen, prevNext := sclip.patchSeq, sclip.curGen, sclip.nextNodeID
	sclip.deactivate()
	if sclip.active || sclip.patchSeq != prevSeq || sclip.curGen != prevGen || sclip.nextNodeID != prevNext {
		t.Fatalf("deactivate reset watermarks: seq=%d/%d gen=%d/%d next=%d/%d",
			sclip.patchSeq, prevSeq, sclip.curGen, prevGen, sclip.nextNodeID, prevNext)
	}
}

func TestAXR2SelfCycleTableSkipDupPromoteProxyAndWebviewRoot(t *testing.T) {
	// P0-1: Parent and child with distinct pointers sharing semanticID must never form self-cycles.
	child := &platform.AXNode{ID: "same", Role: "button", Label: "Child"}
	parent := &platform.AXNode{ID: "same", Role: "group", Label: "Parent", Children: []*platform.AXNode{child}}
	sc := newActiveAXState()
	for frame := range 2 {
		_, ok, ov := sc.sync(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{parent}})
		if ov || (frame == 0 && !ok) {
			t.Fatalf("frame %d sync failed: ok=%t ov=%t", frame, ok, ov)
		}
		pe := sc.bySemanticID["same"]
		if pe == nil || len(pe.childIDs) != 1 || pe.childIDs[0] == pe.id {
			t.Fatalf("frame %d parent/child self-cycle or usurpation: %+v", frame, pe)
		}
		ce := sc.byID[pe.childIDs[0]]
		if ce == nil || ce.id == pe.id || ce.attrs["aria-label"] != "Child" {
			t.Fatalf("frame %d invalid child entry: %+v", frame, ce)
		}
	}

	// P1-1: Adding/removing a table header row while reusing dataList/wrapper pointers updates aria-rowindex/rowcount.
	dataRow := &platform.AXNode{ID: "dr0", Role: "row", Children: []*platform.AXNode{{ID: "dc0", Role: "cell", Label: "V"}}}
	dataList := &platform.AXNode{ID: "dl", Role: "list", Children: []*platform.AXNode{dataRow}}
	wrap := &platform.AXNode{ID: "wrap", Role: "group", Children: []*platform.AXNode{dataList}}
	hdrRow := &platform.AXNode{ID: "hdr0", Role: "row", Children: []*platform.AXNode{{ID: "hc0", Role: "columnheader", Label: "H"}}}
	st := newActiveAXState()
	pt1, _, _ := st.sync(&platform.AXNode{ID: "t1", Role: "table", Children: []*platform.AXNode{wrap}})
	if gu, _ := upsertBySemID(st, pt1, "t1"); gu.attrs["aria-rowcount"] != "1" {
		t.Fatalf("initial rowcount = %q, want 1", gu.attrs["aria-rowcount"])
	}
	if ru, _ := upsertBySemID(st, pt1, "dr0"); ru.attrs["aria-rowindex"] != "1" {
		t.Fatalf("initial dr0 rowindex = %q, want 1", ru.attrs["aria-rowindex"])
	}
	pt2, ok2, _ := st.sync(&platform.AXNode{ID: "t1", Role: "table", Children: []*platform.AXNode{hdrRow, wrap}})
	if !ok2 {
		t.Fatal("expected patch when header row added")
	}
	if gu, _ := upsertBySemID(st, pt2, "t1"); gu.attrs["aria-rowcount"] != "2" {
		t.Fatalf("updated rowcount = %q, want 2", gu.attrs["aria-rowcount"])
	}
	if ru, ok := upsertBySemID(st, pt2, "dr0"); !ok || ru.attrs["aria-rowindex"] != "2" {
		t.Fatalf("dr0 rowindex after header insert = (ok=%t, %q), want 2", ok, ru.attrs["aria-rowindex"])
	}

	// P1-3: Duplicate semanticID outside budget must still be reported missing by isNodeVisited.
	filler := make([]*platform.AXNode, 0, MaxAXNodes+5)
	nodeA := &platform.AXNode{ID: "dup", Role: "statictext", Label: "A"}
	filler = append(filler, nodeA)
	for i := range MaxAXNodes - 1 {
		filler = append(filler, &platform.AXNode{ID: fmt.Sprintf("pad%d", i), Role: "statictext", Label: "p"})
	}
	nodeB := &platform.AXNode{ID: "dup", Role: "button", Focused: true, Modal: true, Actions: []string{"press"}}
	filler = append(filler, nodeB)
	sd := newActiveAXState()
	pd, ok, ov := sd.sync(&platform.AXNode{ID: "rdup", Role: "window", Children: filler})
	if !ok || ov || pd.focusNodeID == 0 || pd.modalNodeID == 0 {
		t.Fatalf("out-of-budget duplicate Focused/Modal lost: ok=%t ov=%t focus=%d modal=%d", ok, ov, pd.focusNodeID, pd.modalNodeID)
	}

	// P1-4: When primary duplicate retires, skipped-subtree fallback duplicate promotes atomically and resolves relations.
	dupPrimary := &platform.AXNode{ID: "dup-p", Role: "button", Label: "Primary"}
	dupFallback := &platform.AXNode{ID: "dup-p", Role: "option", Label: "Fallback"}
	stableParent := &platform.AXNode{ID: "stable-p", Role: "group", Children: []*platform.AXNode{dupFallback}}
	cbOwner := &platform.AXNode{ID: "cb-o", Role: "combobox", ActiveDescendantID: "dup-p"}
	sp := newActiveAXState()
	_, _, _ = sp.sync(&platform.AXNode{ID: "rp", Role: "window", Children: []*platform.AXNode{cbOwner, dupPrimary, stableParent}})
	if sp.bySemanticID["dup-p"].attrs["aria-label"] != "Primary" {
		t.Fatal("initial primary must own dup-p")
	}
	_, _, _ = sp.sync(&platform.AXNode{ID: "rp", Role: "window", Children: []*platform.AXNode{cbOwner, stableParent}})
	promoted := sp.bySemanticID["dup-p"]
	if promoted == nil || promoted.attrs["aria-label"] != "Fallback" || promoted.key.semanticID != "dup-p" {
		t.Fatalf("fallback duplicate not atomically promoted: %+v", promoted)
	}
	if sp.bySemanticID["cb-o"].activeDescNodeID != promoted.id {
		t.Fatalf("ActiveDescendant did not resolve to promoted node %d, got %d", promoted.id, sp.bySemanticID["cb-o"].activeDescNodeID)
	}
	if _, sendIdle, _ := sp.sync(&platform.AXNode{ID: "rp", Role: "window", Children: []*platform.AXNode{cbOwner, stableParent}}); sendIdle {
		t.Fatal("expected second sync after atomic promotion to emit no patch")
	}

	// P1-5: Elevated table proxy ActiveDescendant enters T3 under 768 competition; static table does NOT inherit it.
	staticDL := &platform.AXNode{Role: "list", ActiveDescendantID: "st-opt", Children: []*platform.AXNode{{ID: "st-row", Role: "row", Children: []*platform.AXNode{{ID: "st-cell", Role: "cell"}}}}}
	staticTbl := &platform.AXNode{ID: "st-tbl", Role: "table", Children: []*platform.AXNode{staticDL}}
	sStat := newActiveAXState()
	pStat, _, _ := sStat.sync(&platform.AXNode{ID: "rs", Role: "window", Children: []*platform.AXNode{staticTbl, {ID: "st-opt", Role: "option"}}})
	if su, _ := upsertBySemID(sStat, pStat, "st-tbl"); su.activeDescID != 0 {
		t.Fatalf("static table must not inherit aria-activedescendant, got %d", su.activeDescID)
	}
	proxyFiller := make([]*platform.AXNode, 0, MaxAXNodes+10)
	for i := range MaxAXNodes {
		proxyFiller = append(proxyFiller, &platform.AXNode{ID: fmt.Sprintf("pf%d", i), Role: "statictext", Label: "p"})
	}
	elevDL := &platform.AXNode{Role: "list", ActiveDescendantID: "px-opt", Children: []*platform.AXNode{{ID: "px-row", Role: "row", Actions: []string{"select"}, Children: []*platform.AXNode{{ID: "px-cell", Role: "cell"}}}}}
	elevTbl := &platform.AXNode{ID: "px-tbl", Role: "table", Focused: true, Children: []*platform.AXNode{elevDL}}
	proxyTarget := &platform.AXNode{ID: "px-opt", Role: "option", Label: "ProxyTarget"}
	proxyFiller = append(proxyFiller, elevTbl, proxyTarget)
	sPx := newActiveAXState()
	pPx, ok, ov := sPx.sync(&platform.AXNode{ID: "rpx", Role: "window", Children: proxyFiller})
	if !ok || ov || sPx.bySemanticID["px-opt"] == nil {
		t.Fatalf("elevated table proxy ActiveDescendant target evicted: ok=%t ov=%t", ok, ov)
	}
	if tu, _ := upsertBySemID(sPx, pPx, "px-tbl"); tu.activeDescID != sPx.bySemanticID["px-opt"].id {
		t.Fatalf("elevated table proxy activeDescID = %d, want %d", tu.activeDescID, sPx.bySemanticID["px-opt"].id)
	}

	// P2-1: webview root on empty tree clears initial needsFullReset once, then emits no patch; valid->webview emits removes.
	sw := newActiveAXState()
	sw.needsFullReset = false
	if _, send, ov := sw.sync(&platform.AXNode{ID: "wv", Role: "webview"}); send || ov {
		t.Fatalf("empty tree webview root should emit nothing, got send=%t ov=%t", send, ov)
	}
	_, _, _ = sw.sync(&platform.AXNode{ID: "live", Role: "window"})
	pw, send, ov := sw.sync(&platform.AXNode{ID: "wv", Role: "webview"})
	if !send || ov || !pw.fullReset || len(pw.removes) != 1 {
		t.Fatalf("valid->webview transition = (send=%t ov=%t reset=%t removes=%v)", send, ov, pw.fullReset, pw.removes)
	}
}

func TestAXRelationsProjectionAndFallbacks(t *testing.T) {
	// 1. First-frame relation binding with nil relDirty allocation, naming-prohibited hosts (Codex P2-1),
	//    content-bearing targets (paragraph/code/blockquote/listitem/group) + transparent wrapper (group/scrollarea).
	t.Run("binding_naming_prohibited_and_content_wrappers", func(t *testing.T) {
		st := newActiveAXState()
		paraTarget := &platform.AXNode{
			ID: "para-t", Role: "paragraph",
			Children: []*platform.AXNode{
				{ID: "p-wrap-g", Role: "group", Children: []*platform.AXNode{{ID: "p-txt1", Role: "statictext", Label: "Alpha"}}},
				{ID: "p-wrap-s", Role: "scrollarea", Children: []*platform.AXNode{{ID: "p-txt2", Role: "statictext", Label: "Beta"}}},
				{ID: "p-empty", Role: "statictext", Label: ""},
			},
		}
		codeTarget := &platform.AXNode{ID: "code-t", Role: "code", Children: []*platform.AXNode{{ID: "c-t", Role: "statictext", Label: "fn()"}}}
		bqTarget := &platform.AXNode{ID: "bq-t", Role: "blockquote", Children: []*platform.AXNode{{ID: "b-t", Role: "statictext", Label: "Quote"}}}
		liTarget := &platform.AXNode{ID: "li-t", Role: "listitem", Children: []*platform.AXNode{{ID: "l-t", Role: "statictext", Label: "Item"}}}
		grpTarget := &platform.AXNode{ID: "grp-t", Role: "group", Children: []*platform.AXNode{{ID: "g-t", Role: "statictext", Label: "GroupTxt"}}}
		txtTarget := &platform.AXNode{ID: "lbl-t", Role: "statictext", Label: "Name"}
		btnTarget := &platform.AXNode{ID: "btn-t", Role: "button", Label: "Go"}

		host := &platform.AXNode{
			ID: "host", Role: "textfield", Label: "Alpha Beta", Description: "fn()",
			LabelledByIDs: []string{"para-t"}, LabelFromRelation: true,
			DescribedByIDs: []string{"code-t"}, DescFromRelation: true,
		}
		hostMulti := &platform.AXNode{
			ID: "host-multi", Role: "textfield", Label: "Name Go", Description: "Quote Item GroupTxt",
			LabelledByIDs: []string{"lbl-t", "btn-t"}, LabelFromRelation: true,
			DescribedByIDs: []string{"bq-t", "li-t", "grp-t"}, DescFromRelation: true,
		}
		// Naming-prohibited hosts must NOT emit aria-labelledby and must preserve scalar attrs.
		hostPara := &platform.AXNode{ID: "h-para", Role: "paragraph", Label: "Name", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: true}
		hostCode := &platform.AXNode{ID: "h-code", Role: "code", Label: "Name", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: true}
		hostBQ := &platform.AXNode{ID: "h-bq", Role: "blockquote", Label: "Name", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: true}
		hostTooltip := &platform.AXNode{ID: "h-tip", Role: "tooltip", Label: "Name", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: true}
		hostAnonGrp := &platform.AXNode{ID: "h-grp", Role: "group", Label: "Name", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: true}
		hostStatic := &platform.AXNode{ID: "h-txt", Role: "statictext", Label: "Name", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: true}
		hostManual := &platform.AXNode{ID: "h-manual", Role: "textfield", Label: "Manual", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: false}
		hostExplicitEmpty := &platform.AXNode{ID: "h-empty", Role: "textfield", Label: "", LabelledByIDs: []string{"lbl-t"}, LabelFromRelation: false}

		root := &platform.AXNode{
			ID: "r", Role: "window",
			Children: []*platform.AXNode{paraTarget, codeTarget, bqTarget, liTarget, grpTarget, txtTarget, btnTarget, host, hostMulti, hostPara, hostCode, hostBQ, hostTooltip, hostAnonGrp, hostStatic, hostManual, hostExplicitEmpty},
		}
		patch, ok, ov := st.sync(root)
		if !ok || ov {
			t.Fatalf("initial sync failed: ok=%v ov=%v", ok, ov)
		}
		hu, ok := upsertBySemID(st, patch, "host")
		if !ok || len(hu.labelledByIDs) != 1 || len(hu.describedByIDs) != 1 || hu.attrs["aria-label"] != "" || hu.attrs["aria-description"] != "" {
			t.Fatalf("host projection wrong: %+v", hu)
		}
		hm, ok := upsertBySemID(st, patch, "host-multi")
		if !ok || len(hm.labelledByIDs) != 2 || len(hm.describedByIDs) != 3 {
			t.Fatalf("host-multi projection wrong: %+v", hm)
		}
		for _, id := range []string{"h-para", "h-code", "h-bq", "h-tip", "h-txt", "h-manual", "h-empty"} {
			u, found := upsertBySemID(st, patch, id)
			if !found || len(u.labelledByIDs) != 0 {
				t.Fatalf("host %s unexpectedly emitted aria-labelledby: %+v", id, u)
			}
		}
		if uMan, _ := upsertBySemID(st, patch, "h-manual"); uMan.attrs["aria-label"] != "Manual" {
			t.Fatalf("h-manual lost scalar aria-label: %+v", uMan)
		}
		if uEmp, _ := upsertBySemID(st, patch, "h-empty"); uEmp.attrs["aria-label"] != "" {
			t.Fatalf("h-empty unexpectedly gained aria-label: %+v", uEmp)
		}
		// Rename target and ensure relDirty breaks skip cleanly.
		txtTarget2 := &platform.AXNode{ID: "lbl-t", Role: "statictext", Label: "Renamed"}
		hostMulti2 := &platform.AXNode{
			ID: "host-multi", Role: "textfield", Label: "Renamed Go", Description: "Quote Item GroupTxt",
			LabelledByIDs: []string{"lbl-t", "btn-t"}, LabelFromRelation: true,
			DescribedByIDs: []string{"bq-t", "li-t", "grp-t"}, DescFromRelation: true,
		}
		// Remove host's DescribedBy to test exiting owner cleanup.
		host2 := &platform.AXNode{ID: "host", Role: "textfield", Label: "Alpha Beta", Description: "StaticDesc"}
		root2 := &platform.AXNode{
			ID: "r", Role: "window",
			Children: []*platform.AXNode{paraTarget, codeTarget, bqTarget, liTarget, grpTarget, txtTarget2, btnTarget, host2, hostMulti2, hostPara, hostCode, hostBQ, hostTooltip, hostAnonGrp, hostStatic},
		}
		patch2, ok2, _ := st.sync(root2)
		if !ok2 {
			t.Fatal("expected patch after target rename & host exit")
		}
		hu2, _ := upsertBySemID(st, patch2, "host")
		if len(hu2.labelledByIDs) != 0 || len(hu2.describedByIDs) != 0 || hu2.attrs["aria-description"] != "StaticDesc" {
			t.Fatalf("exiting host not cleared: %+v", hu2)
		}
	})

	// 2. Fallback guards: whitespace boundary (Codex P2-2), ownsIDs (Neon P2-2), tooltip/live wrapper (Codex P2-3),
	//    chained relation, range input, listbox/separator, mismatched aria-label, truncated text, incomplete subtree, duplicates, self-ref.
	t.Run("fallbacks_and_guards", func(t *testing.T) {
		st := newActiveAXState()
		// Direct helper assertions for whitespace, role guards, and nil-attr cleanup.
		for _, ws := range []string{"", "a  b", " a ", "   ", "a\nb"} {
			if isAccNameWhitespaceNormalized(ws) {
				t.Fatalf("whitespace %q must be rejected", ws)
			}
		}
		if !isAccNameWhitespaceNormalized("Alpha Beta") {
			t.Fatal("normalized text rejected")
		}
		if isWebNamingProhibitedRole("button") || !isWebNamingProhibitedRole("blockquote") || !isWebNamingProhibitedRole("") {
			t.Fatal("isWebNamingProhibitedRole mismatch")
		}
		if wantsWebNativeDescribedBy(&platform.AXNode{DescFromRelation: true, DescribedByIDs: []string{"x"}}, "none") {
			t.Fatal("role=none must reject DescribedBy")
		}
		if wantsWebNativeDescribedBy(&platform.AXNode{DescFromRelation: false, DescribedByIDs: []string{"x"}}, "button") {
			t.Fatal("DescFromRelation=false must reject DescribedBy")
		}
		tmpEntry := &axEntry{attrs: map[string]string{"aria-label": "old"}}
		setEntryAttrIfNonEmpty(tmpEntry, "aria-label", "")
		if _, ok := tmpEntry.attrs["aria-label"]; ok {
			t.Fatal("setEntryAttrIfNonEmpty empty did not delete key")
		}
		nilEntry := &axEntry{}
		setEntryAttrIfNonEmpty(nilEntry, "aria-label", "new")
		if nilEntry.attrs["aria-label"] != "new" {
			t.Fatal("setEntryAttrIfNonEmpty nil map failed")
		}
		if isWebContentRelationTarget(&axEntry{role: "button"}) {
			t.Fatal("button must not be content target")
		}
		if isWebContentRelationTarget(&axEntry{role: "", origRole: "tooltip"}) {
			t.Fatal("tooltip must not be content target")
		}
		if !isWebContentRelationTarget(&axEntry{role: "", origRole: "group"}) {
			t.Fatal("unnamed group must be content target")
		}
		if isWebContentWrapperDescendant(&axEntry{role: "button", origRole: "button"}) {
			t.Fatal("button must not be wrapper")
		}
		if isWebContentWrapperDescendant(&axEntry{role: "", origRole: "tooltip"}) {
			t.Fatal(`tooltip (role="") must not be transparent wrapper (Codex P2-3)`)
		}
		if !isWebContentWrapperDescendant(&axEntry{role: "", origRole: "scrollarea"}) {
			t.Fatal("scrollarea must be transparent wrapper")
		}

		// Subtree fallback scenarios.
		longText := strings.Repeat("a", MaxAXValueBytes+10)
		tDouble := &platform.AXNode{ID: "t-dbl", Role: "statictext", Label: "a  b"}
		tChain := &platform.AXNode{ID: "t-chain", Role: "button", Label: "Chain", LabelFromRelation: true}
		tTrunc := &platform.AXNode{ID: "t-trunc", Role: "statictext", Label: longText}
		tTxtKids := &platform.AXNode{ID: "t-txtk", Role: "statictext", Label: "HasKid", Children: []*platform.AXNode{{ID: "tk", Role: "statictext", Label: "k"}}}
		tRange := &platform.AXNode{ID: "t-rng", Role: "slider", Label: "Vol", Min: new(0.0), Max: new(100.0), Value: "50"}
		tListbox := &platform.AXNode{ID: "t-lb", Role: "listbox", Label: "Pick"}
		tParaTip := &platform.AXNode{ID: "t-ptip", Role: "paragraph", Children: []*platform.AXNode{{ID: "tip-in", Role: "tooltip", Children: []*platform.AXNode{{ID: "tt", Role: "statictext", Label: "Tip"}}}}}
		tParaLive := &platform.AXNode{ID: "t-plive", Role: "paragraph", Children: []*platform.AXNode{{ID: "lv-in", Role: "group", Live: "polite", Children: []*platform.AXNode{{ID: "lt", Role: "statictext", Label: "Live"}}}}}
		tParaLbl := &platform.AXNode{ID: "t-plbl", Role: "paragraph", Children: []*platform.AXNode{{ID: "lg-in", Role: "group", Label: "InnerLabel", Children: []*platform.AXNode{{ID: "lgt", Role: "statictext", Label: "X"}}}}}
		tParaEmpty := &platform.AXNode{ID: "t-pempty", Role: "paragraph"}
		tParaDbl := &platform.AXNode{ID: "t-pdbl", Role: "paragraph", Children: []*platform.AXNode{{ID: "pd", Role: "statictext", Label: "a  b"}}}
		tGood := &platform.AXNode{ID: "t-good", Role: "statictext", Label: "Good"}
		tOwns := &platform.AXNode{ID: "t-owns", Role: "paragraph", Children: []*platform.AXNode{{ID: "ot", Role: "statictext", Label: "Owns"}}}
		tChildOwns := &platform.AXNode{ID: "t-cowns", Role: "paragraph", Children: []*platform.AXNode{{ID: "cg", Role: "group", Children: []*platform.AXNode{{ID: "cot", Role: "statictext", Label: "COwns"}}}}}

		// Hosts targeting each negative case must fall back to scalar aria-label/aria-description.
		mkHost := func(id, want string, targets ...string) *platform.AXNode {
			return &platform.AXNode{ID: id, Role: "textfield", Label: want, Description: want, LabelledByIDs: targets, LabelFromRelation: true, DescribedByIDs: targets, DescFromRelation: true}
		}
		hosts := []*platform.AXNode{
			mkHost("h-dbl", "a  b", "t-dbl"),
			mkHost("h-chain", "Chain", "t-chain"),
			mkHost("h-trunc", longText, "t-trunc"),
			mkHost("h-txtk", "HasKid", "t-txtk"),
			mkHost("h-rng", "Vol", "t-rng"),
			mkHost("h-lb", "Pick", "t-lb"),
			mkHost("h-ptip", "Tip", "t-ptip"),
			mkHost("h-plive", "Live", "t-plive"),
			mkHost("h-plbl", "X", "t-plbl"),
			mkHost("h-pempty", "", "t-pempty"),
			mkHost("h-pdbl", "a  b", "t-pdbl"),
			mkHost("h-mismatch", "Wrong", "t-good"),
			mkHost("h-dup", "Good Good", "t-good", "t-good"),
			mkHost("h-self", "Self", "h-self"),
			mkHost("h-missing", "Miss", "nope"),
			mkHost("h-emptysid", "Empty", ""),
			mkHost("h-owns", "Owns", "t-owns"),
			mkHost("h-cowns", "COwns", "t-cowns"),
		}
		children := []*platform.AXNode{tDouble, tChain, tTrunc, tTxtKids, tRange, tListbox, tParaTip, tParaLive, tParaLbl, tParaEmpty, tParaDbl, tGood, tOwns, tChildOwns}
		children = append(children, hosts...)
		root := &platform.AXNode{ID: "rf", Role: "window", Children: children}
		_, _, _ = st.sync(root)
		// Directly test ownsIDs guard (Neon P2-2) and incomplete subtree guard on resolved entries.
		ownsE := st.bySemanticID["t-owns"]
		ownsE.ownsIDs = []uint32{999}
		if _, ok := st.collectWebTargetSubtreeText(ownsE, st.curGen); ok {
			t.Fatal("target with ownsIDs must be rejected (Neon P2-2)")
		}
		cownsE := st.bySemanticID["t-cowns"]
		cgE := st.bySemanticID["cg"]
		cgE.ownsIDs = []uint32{998}
		if _, ok := st.collectWebTargetSubtreeText(cownsE, st.curGen); ok {
			t.Fatal("wrapper child with ownsIDs must be rejected (Neon P2-2)")
		}
		ownsE.subtreeComplete = false
		if _, ok := st.collectWebTargetSubtreeText(ownsE, st.curGen); ok {
			t.Fatal("incomplete target subtree must be rejected")
		}
		// Ensure all negative hosts stayed on scalar fallback (0 labelledByIDs / describedByIDs).
		for _, h := range hosts {
			if h.ID == "h-owns" || h.ID == "h-cowns" {
				continue // ownsIDs mutated directly above after initial sync
			}
			e := st.bySemanticID[h.ID]
			if len(e.rel.labelledByIDs) != 0 || len(e.rel.describedByIDs) != 0 {
				t.Fatalf("negative host %s unexpectedly bound native relation: lbl=%v desc=%v", h.ID, e.rel.labelledByIDs, e.rel.describedByIDs)
			}
		}
		// Also test T3 pin for Focused/Modal host relation targets under MaxAXNodes budget.
		filler := make([]*platform.AXNode, 0, MaxAXNodes+8)
		filler = append(filler,
			&platform.AXNode{ID: "rel-pin-l", Role: "statictext", Label: "PL"},
			&platform.AXNode{ID: "rel-pin-d", Role: "statictext", Label: "PD"},
		)
		for i := range MaxAXNodes {
			filler = append(filler, &platform.AXNode{ID: fmt.Sprintf("rp-%d", i), Role: "statictext", Label: "p"})
		}
		filler = append(filler, &platform.AXNode{
			ID: "pin-host", Role: "textfield", Focused: true, Label: "PL", Description: "PD",
			LabelledByIDs: []string{"", "rel-pin-l"}, LabelFromRelation: true,
			DescribedByIDs: []string{"", "rel-pin-d"}, DescFromRelation: true,
		})
		sPin := newActiveAXState()
		_, ok, ov := sPin.sync(&platform.AXNode{ID: "rp-root", Role: "window", Children: filler})
		if !ok || ov || sPin.bySemanticID["rel-pin-l"] == nil || sPin.bySemanticID["rel-pin-d"] == nil {
			t.Fatalf("T3 pin dropped relation target: ok=%v ov=%v", ok, ov)
		}
		// Test stale owner cleanup when relationOwners holds a retired entry.
		st.relationOwners[999999] = struct{}{}
		st.resolveLabelDescRelations(st.curGen, nil)
		if _, exists := st.relationOwners[999999]; exists {
			t.Fatal("stale relation owner was not evicted")
		}
	})
}

func TestAXRelationsDirectGuardBranches(t *testing.T) {
	if wantsWebNativeLabelledBy(&platform.AXNode{Role: "statictext", LabelFromRelation: true, LabelledByIDs: []string{"x"}}, "button") {
		t.Fatal("statictext origRole must be rejected")
	}
	var st webAXState
	var parts []string
	if st.walkWebContentChild(nil, 1, &parts) {
		t.Fatal("nil child must return false")
	}
	if _, handled, ok := st.collectWebSubtreeLeafText(&axEntry{origRole: "statictext", text: "a", rel: axRelState{rawLabel: "b"}}); !handled || ok {
		t.Fatalf("mismatched leaf text = (handled=%v ok=%v), want (true, false)", handled, ok)
	}
	// Paragraph with only empty statictext hits len(parts) == 0.
	emptyTxt := &axEntry{id: 2, gen: 1, origRole: "statictext", subtreeComplete: true}
	emptyPara := &axEntry{id: 1, gen: 1, role: "paragraph", subtreeComplete: true, childIDs: []uint32{2}}
	st.byID = map[uint32]*axEntry{1: emptyPara, 2: emptyTxt}
	if _, ok := st.collectWebTargetSubtreeText(emptyPara, 1); ok {
		t.Fatal("paragraph with only empty text must return false")
	}
	// webTargetDirectText direct guard branches.
	for _, tc := range []struct {
		name string
		e    *axEntry
	}{
		{"role_none", &axEntry{role: "none"}},
		{"static_empty", &axEntry{origRole: "statictext", text: ""}},
		{"static_mismatch", &axEntry{origRole: "statictext", text: "a", rel: axRelState{rawLabel: "b"}}},
		{"range_input", &axEntry{role: "slider", useRangeInput: true}},
		{"range_aria", &axEntry{role: "slider", source: &platform.AXNode{Role: "slider", Min: new(0.0), Max: new(100.0)}, rel: axRelState{rawLabel: "Vol"}}},
		{"bad_ws", &axEntry{role: "button", rel: axRelState{rawLabel: "a  b"}, attrs: map[string]string{"aria-label": "a  b"}}},
		{"aria_mismatch", &axEntry{role: "button", rel: axRelState{rawLabel: "Go"}, attrs: map[string]string{"aria-label": "Other"}}},
		{"non_content_empty_label", &axEntry{role: "button", rel: axRelState{rawLabel: ""}}},
		{"naming_prohibited", &axEntry{role: "paragraph", rel: axRelState{rawLabel: "P"}, attrs: map[string]string{"aria-label": "P"}}},
	} {
		if _, ok := st.webTargetDirectText(tc.e, 1); ok {
			t.Fatalf("%s unexpectedly accepted", tc.name)
		}
	}
	// resolveWebRelationList with empty semanticIDs hits len(domIDs) == 0.
	if _, ok := st.resolveWebRelationList(&axEntry{id: 1}, nil, "", 1); ok {
		t.Fatal("empty semanticIDs must return false")
	}
}

func TestAXSemanticDisabledFocusAndProxyMatrix(t *testing.T) {
	// Direct semantically disabled button with "focus" is focusable and accepts AXActionFocus,
	// while rejecting non-focus actions.
	semBtn := &platform.AXNode{ID: "sem-btn", Role: "button", Disabled: true, Actions: []string{"focus"}, Checked: -1}
	physBtn := &platform.AXNode{ID: "phys-btn", Role: "button", Disabled: true, Checked: -1}
	root := &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{semBtn, physBtn}}
	st := newActiveAXState()
	patch, ok, _ := st.sync(root)
	if !ok {
		t.Fatal("sync failed")
	}
	su, _ := upsertBySemID(st, patch, "sem-btn")
	if !su.focusable {
		t.Fatalf("sem-btn must remain focusable: %+v", su)
	}
	pu, _ := upsertBySemID(st, patch, "phys-btn")
	if pu.focusable {
		t.Fatalf("phys-btn must not be focusable: %+v", pu)
	}
	semEntry := st.bySemanticID["sem-btn"]
	if id, act, ok := st.resolveAction(semEntry.id, semEntry.actionEpoch, AXActionFocus); !ok || id != "sem-btn" || act != "focus" {
		t.Fatalf("sem-btn AXActionFocus = (%q, %q, %v), want (sem-btn, focus, true)", id, act, ok)
	}
	if _, _, ok := st.resolveAction(semEntry.id, semEntry.actionEpoch, AXActionClick); ok {
		t.Fatal("sem-btn AXActionClick must be rejected")
	}
	physEntry := st.bySemanticID["phys-btn"]
	if _, _, ok := st.resolveAction(physEntry.id, physEntry.actionEpoch, AXActionFocus); ok {
		t.Fatal("phys-btn AXActionFocus must be rejected")
	}

	// L1 P2.3: focusProxyID contrast between semantically disabled and physically disabled proxies.
	makeTable := func(tableDisabled, proxyDisabled bool, proxyActions []string) (*webAXState, *axEntry, axPatchUpsert) {
		row := &platform.AXNode{
			ID: "r0", Role: "row", Index: new(0), Checked: -1,
			Children: []*platform.AXNode{{ID: "c0", Role: "cell", Label: "A", Checked: -1, Actions: []string{"press"}}},
		}
		dl := &platform.AXNode{
			ID: "dl", Role: "list", Disabled: proxyDisabled, Actions: proxyActions, Checked: -1,
			Children: []*platform.AXNode{row},
		}
		tbl := &platform.AXNode{
			ID: "tbl", Role: "table", Label: "T", Disabled: tableDisabled, Checked: -1,
			Children: []*platform.AXNode{dl},
		}
		s := newActiveAXState()
		p, ok, _ := s.sync(tbl)
		if !ok {
			t.Fatal("sync table failed")
		}
		tu, _ := upsertBySemID(s, p, "tbl")
		return s, s.bySemanticID["tbl"], tu
	}
	sSem, eSem, uSem := makeTable(false, true, []string{"focus"})
	if !uSem.focusable {
		t.Fatalf("table with semantically disabled focusable proxy must be focusable: %+v", uSem)
	}
	if id, act, ok := sSem.resolveAction(eSem.id, eSem.actionEpoch, AXActionFocus); !ok || id != "dl" || act != "focus" {
		t.Fatalf("proxy sem-dis AXActionFocus = (%q, %q, %v), want (dl, focus, true)", id, act, ok)
	}
	sPhys, ePhys, uPhys := makeTable(false, true, nil)
	if uPhys.focusable {
		t.Fatalf("table with physically disabled proxy must not be focusable: %+v", uPhys)
	}
	if _, _, ok := sPhys.resolveAction(ePhys.id, ePhys.actionEpoch, AXActionFocus); ok {
		t.Fatal("proxy phys-dis AXActionFocus must be rejected")
	}
	sTblDis, eTblDis, uTblDis := makeTable(true, true, []string{"focus"})
	if !uTblDis.focusable {
		t.Fatalf("disabled table with semantically disabled focusable proxy must be focusable: %+v", uTblDis)
	}
	if id, act, ok := sTblDis.resolveAction(eTblDis.id, eTblDis.actionEpoch, AXActionFocus); !ok || id != "dl" || act != "focus" {
		t.Fatalf("disabled table proxy AXActionFocus = (%q, %q, %v), want (dl, focus, true)", id, act, ok)
	}
	sProxyEnabled, eProxyEnabled, uProxyEnabled := makeTable(true, false, []string{"focus"})
	if !uProxyEnabled.focusable {
		t.Fatalf("disabled table with enabled focusable proxy must be focusable: %+v", uProxyEnabled)
	}
	if id, act, ok := sProxyEnabled.resolveAction(eProxyEnabled.id, eProxyEnabled.actionEpoch, AXActionFocus); !ok || id != "dl" || act != "focus" {
		t.Fatalf("enabled proxy AXActionFocus = (%q, %q, %v), want (dl, focus, true)", id, act, ok)
	}
	sBothPhys, eBothPhys, uBothPhys := makeTable(true, true, nil)
	if uBothPhys.focusable {
		t.Fatalf("physically disabled table and proxy must not be focusable: %+v", uBothPhys)
	}
	if _, _, ok := sBothPhys.resolveAction(eBothPhys.id, eBothPhys.actionEpoch, AXActionFocus); ok {
		t.Fatal("physically disabled table and proxy AXActionFocus must be rejected")
	}
}

func TestAXTextBridgeSemanticDisabledFocusableMatrix(t *testing.T) {
	tests := []struct {
		name         string
		node         platform.AXNode
		wantEligible bool
	}{
		{
			name: "semantic_disabled_focusable",
			node: platform.AXNode{
				Role: "textfield", Disabled: true, Actions: []string{"focus"},
			},
			wantEligible: true,
		},
		{
			name:         "semantic_disabled_without_focus",
			node:         platform.AXNode{Role: "textfield", Disabled: true},
			wantEligible: true,
		},
		{
			name: "semantic_disabled_explicit_read_only",
			node: platform.AXNode{
				Role: "textfield", Disabled: true, ReadOnly: true, Actions: []string{"focus"},
			},
			wantEligible: true,
		},
		{
			name: "semantic_disabled_busy",
			node: platform.AXNode{
				Role: "textfield", Disabled: true, Busy: true, Actions: []string{"focus"},
			},
			wantEligible: true,
		},
		{
			name: "semantic_disabled_secure",
			node: platform.AXNode{
				Role: "textfield", Disabled: true, Secure: true, Actions: []string{"focus"},
			},
		},
		{
			name:         "enabled_derived_read_only",
			node:         platform.AXNode{Role: "textfield", Actions: []string{"focus"}},
			wantEligible: true,
		},
		{
			name: "semantic_disabled_button",
			node: platform.AXNode{Role: "button", Disabled: true, Actions: []string{"focus"}},
		},
		{
			name: "semantic_disabled_select_only_combobox",
			node: platform.AXNode{Role: "combobox", Disabled: true, Actions: []string{"focus"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n := tc.node
			n.ID = "field"
			st := newActiveAXState()
			patch, ok, overflow := st.sync(&n)
			if !ok || overflow {
				t.Fatalf("sync failed: ok=%t overflow=%t", ok, overflow)
			}
			u, found := upsertBySemID(st, patch, "field")
			if !found {
				t.Fatal("field upsert missing")
			}
			entry := st.bySemanticID["field"]
			if entry.textBridgeEligible != tc.wantEligible {
				t.Fatalf("textBridgeEligible = %t, want %t", entry.textBridgeEligible, tc.wantEligible)
			}
			if entry.canSetValue || u.focusable != slices.Contains(tc.node.Actions, "focus") ||
				(u.attrs["aria-disabled"] == "true") != tc.node.Disabled {
				t.Fatalf("node lost disabled/focus state: canSetValue=%t %+v", entry.canSetValue, u)
			}
			if tc.wantEligible && u.attrs["aria-readonly"] != "true" {
				t.Fatalf("eligible field without set_value must mirror aria-readonly: %+v", u)
			}
		})
	}
}

func TestAXTableWrapperRetentionAndPointerReuse(t *testing.T) {
	// Standalone rowgroup maps to ARIA role="rowgroup".
	sRole := newActiveAXState()
	pRole, ok, _ := sRole.sync(&platform.AXNode{ID: "standalone-rg", Role: "rowgroup", Label: "Section", Checked: -1})
	if !ok {
		t.Fatal("sync standalone rowgroup failed")
	}
	if u, found := upsertBySemID(sRole, pRole, "standalone-rg"); !found || u.role != "rowgroup" || u.attrs["aria-label"] != "Section" {
		t.Fatalf("standalone rowgroup upsert = (%v, %+v)", found, u)
	}

	// Nested Neutral(group) -> Retained(rowgroup) -> Neutral(scrollarea) -> DataList -> row,
	// plus header row inside retained rowgroup and scrolling group retention.
	hdrCell := &platform.AXNode{ID: "w-h0", Role: "columnheader", Label: "Name", Checked: -1}
	hdrRow := &platform.AXNode{ID: "w-hr", Role: "row", Checked: -1, Children: []*platform.AXNode{hdrCell}}
	hdrRG := &platform.AXNode{ID: "w-hrg", Role: "rowgroup", Label: "Headers", Checked: -1, Children: []*platform.AXNode{hdrRow}}

	row0 := &platform.AXNode{
		ID: "w-r0", Role: "row", Index: new(0), Selected: true, Checked: -1,
		Children: []*platform.AXNode{{ID: "w-c0", Role: "cell", Label: "Alpha", Checked: -1, Actions: []string{"press"}}},
	}
	dataList := &platform.AXNode{
		ID: "w-dl", Role: "list", Focused: true, Count: new(15), Checked: -1,
		Actions: []string{"focus"}, Children: []*platform.AXNode{row0},
	}
	neutralSc := &platform.AXNode{
		ID: "w-nsc", Role: "scrollarea", Scroller: true, Checked: -1,
		Children: []*platform.AXNode{dataList},
	}
	bodyRG := &platform.AXNode{
		ID: "w-brg", Role: "rowgroup", Label: "Body", Count: new(99), Checked: -1,
		Children: []*platform.AXNode{neutralSc},
	}
	outerNeutral := &platform.AXNode{
		ID: "w-ogrp", Role: "group", Checked: -1,
		Children: []*platform.AXNode{bodyRG},
	}
	scrollGrpRow := &platform.AXNode{ID: "w-r1", Role: "row", Index: new(1), Checked: -1}
	scrollGrp := &platform.AXNode{
		ID: "w-sgrp", Role: "group", Scroller: true, Checked: -1,
		Children: []*platform.AXNode{scrollGrpRow},
	}
	tbl := &platform.AXNode{
		ID: "w-tbl", Role: "table", Label: "Items", Checked: -1,
		Children: []*platform.AXNode{hdrRG, outerNeutral, scrollGrp},
	}
	s := newActiveAXState()
	p, ok, _ := s.sync(tbl)
	if !ok {
		t.Fatal("sync nested wrapper table failed")
	}
	if u, _ := upsertBySemID(s, p, "w-tbl"); u.role != "grid" || u.attrs["aria-rowcount"] != "16" || u.attrs["aria-colcount"] != "1" {
		t.Fatalf("table upsert = %+v", u)
	}
	for _, neutralID := range []string{"w-ogrp", "w-nsc", "w-dl"} {
		if u, found := upsertBySemID(s, p, neutralID); !found || u.role != "none" || len(u.attrs) != 0 || u.focusable {
			t.Fatalf("neutral wrapper %s not stripped: found=%v %+v", neutralID, found, u)
		}
	}
	for _, tc := range []struct {
		id, wantLabel string
		wantScroller  bool
	}{
		{"w-hrg", "Headers", false},
		{"w-brg", "Body", false},
		{"w-sgrp", "", true},
	} {
		u, found := upsertBySemID(s, p, tc.id)
		if !found || u.role != "rowgroup" || u.attrs["aria-label"] != tc.wantLabel || u.scroller != tc.wantScroller {
			t.Fatalf("retained wrapper %s = (found=%v %+v)", tc.id, found, u)
		}
	}
	if u, _ := upsertBySemID(s, p, "w-r0"); u.role != "row" || u.attrs["aria-rowindex"] != "2" {
		t.Fatalf("nested data row = %+v, want role=row aria-rowindex=2", u)
	}
	if u, _ := upsertBySemID(s, p, "w-c0"); u.role != "gridcell" || u.attrs["aria-colindex"] != "1" {
		t.Fatalf("nested cell = %+v, want role=gridcell aria-colindex=1", u)
	}
	if u, _ := upsertBySemID(s, p, "w-r1"); u.role != "row" || u.attrs["aria-rowindex"] != "3" {
		t.Fatalf("scrolling group row = %+v, want role=row aria-rowindex=3", u)
	}

	// Pointer reuse on both neutral and retained wrappers when inserting/removing a header row,
	// plus live Neutral <-> Retained role transition on the same wrapper ID.
	sharedRow := &platform.AXNode{
		ID: "pr-r0", Role: "row", Checked: -1,
		Children: []*platform.AXNode{{ID: "pr-c0", Role: "cell", Label: "V", Checked: -1}},
	}
	sharedDL := &platform.AXNode{ID: "pr-dl", Role: "list", Checked: -1, Children: []*platform.AXNode{sharedRow}}
	sharedNeutral := &platform.AXNode{ID: "pr-n", Role: "group", Checked: -1, Children: []*platform.AXNode{sharedDL}}
	sharedRet := &platform.AXNode{ID: "pr-ret", Role: "rowgroup", Label: "Group", Checked: -1, Children: []*platform.AXNode{sharedNeutral}}
	insHdr := &platform.AXNode{ID: "pr-hdr", Role: "row", Checked: -1, Children: []*platform.AXNode{
		{ID: "pr-h0", Role: "columnheader", Label: "H", Checked: -1},
	}}
	st := newActiveAXState()
	p1, _, _ := st.sync(&platform.AXNode{ID: "pr-t", Role: "table", Checked: -1, Children: []*platform.AXNode{sharedRet}})
	if u, _ := upsertBySemID(st, p1, "pr-ret"); u.role != "rowgroup" {
		t.Fatalf("initial retained wrapper role = %q, want rowgroup", u.role)
	}
	if u, _ := upsertBySemID(st, p1, "pr-n"); u.role != "none" {
		t.Fatalf("initial neutral wrapper role = %q, want none", u.role)
	}
	if u, _ := upsertBySemID(st, p1, "pr-r0"); u.attrs["aria-rowindex"] != "1" {
		t.Fatalf("initial rowindex = %q, want 1", u.attrs["aria-rowindex"])
	}
	p2, ok2, _ := st.sync(&platform.AXNode{ID: "pr-t", Role: "table", Checked: -1, Children: []*platform.AXNode{insHdr, sharedRet}})
	if !ok2 {
		t.Fatal("expected patch on header insert")
	}
	if u, found := upsertBySemID(st, p2, "pr-r0"); !found || u.attrs["aria-rowindex"] != "2" {
		t.Fatalf("after header insert rowindex = (found=%v %q), want 2", found, u.attrs["aria-rowindex"])
	}
	p3, ok3, _ := st.sync(&platform.AXNode{ID: "pr-t", Role: "table", Checked: -1, Children: []*platform.AXNode{sharedRet}})
	if !ok3 {
		t.Fatal("expected patch on header remove")
	}
	if u, found := upsertBySemID(st, p3, "pr-r0"); !found || u.attrs["aria-rowindex"] != "1" {
		t.Fatalf("after header remove rowindex = (found=%v %q), want 1", found, u.attrs["aria-rowindex"])
	}
	// Flip pr-ret from Retained -> Neutral by clearing Label, then promote back Neutral -> Retained.
	demoted := &platform.AXNode{ID: "pr-ret", Role: "rowgroup", Checked: -1, Children: []*platform.AXNode{sharedNeutral}}
	p4, ok4, _ := st.sync(&platform.AXNode{ID: "pr-t", Role: "table", Checked: -1, Children: []*platform.AXNode{demoted}})
	if !ok4 {
		t.Fatal("expected patch when retained wrapper becomes neutral")
	}
	if u, found := upsertBySemID(st, p4, "pr-ret"); !found || u.role != "none" || len(u.attrs) != 0 {
		t.Fatalf("demoted wrapper = (found=%v %+v), want role=none with empty attrs", found, u)
	}
	promoted := &platform.AXNode{ID: "pr-ret", Role: "rowgroup", Label: "Restored", Checked: -1, Children: []*platform.AXNode{sharedNeutral}}
	p5, ok5, _ := st.sync(&platform.AXNode{ID: "pr-t", Role: "table", Checked: -1, Children: []*platform.AXNode{promoted}})
	if !ok5 {
		t.Fatal("expected patch when neutral wrapper becomes retained")
	}
	if u, found := upsertBySemID(st, p5, "pr-ret"); !found || u.role != "rowgroup" || u.attrs["aria-label"] != "Restored" {
		t.Fatalf("promoted wrapper = (found=%v %+v), want role=rowgroup aria-label=Restored", found, u)
	}
	if e := st.bySemanticID["pr-r0"]; e == nil || e.role != "row" || e.attrs["aria-rowindex"] != "1" {
		t.Fatalf("row after Neutral->Retained promotion = %+v, want role=row aria-rowindex=1", e)
	}

	// Cycle and MaxTableWalkDepth boundary terminate cleanly without panic or overflow.
	cycWrap := &platform.AXNode{ID: "wc-rg", Role: "rowgroup", Label: "Loop", Checked: -1}
	cycRow := &platform.AXNode{ID: "wc-r0", Role: "row", Checked: -1}
	cycTbl := &platform.AXNode{ID: "wc-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{cycWrap}}
	cycWrap.Children = []*platform.AXNode{cycTbl, cycRow}
	sc := newActiveAXState()
	if pc, okc, ovc := sc.sync(cycTbl); !okc || ovc {
		t.Fatalf("cycle table sync failed: ok=%v ov=%v", okc, ovc)
	} else if u, found := upsertBySemID(sc, pc, "wc-rg"); !found || u.role != "rowgroup" {
		t.Fatalf("cycle retained wrapper = (found=%v %+v)", found, u)
	}
	deep := &platform.AXNode{ID: "wd-leaf", Role: "row", Checked: -1}
	for i := range axplan.MaxTableWalkDepth + 1 {
		deep = &platform.AXNode{ID: fmt.Sprintf("wd-%d", i), Role: "group", Checked: -1, Children: []*platform.AXNode{deep}}
	}
	sd := newActiveAXState()
	if _, okd, ovd := sd.sync(&platform.AXNode{ID: "wd-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{deep}}); !okd || ovd {
		t.Fatalf("deep wrapper table sync failed: ok=%v ov=%v", okd, ovd)
	}

	// Multiselectable on a Neutral table wrapper elevates table -> grid and sets
	// aria-multiselectable="true" on the grid while stripping the neutral wrapper.
	multiWrap := &platform.AXNode{
		ID: "mw-grp", Role: "group", Multiselectable: true, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "mw-r0", Role: "row", Checked: -1,
				Children: []*platform.AXNode{{ID: "mw-c0", Role: "cell", Label: "A", Checked: -1}},
			},
		},
	}
	sm := newActiveAXState()
	pm, okm, ovm := sm.sync(&platform.AXNode{ID: "mw-tbl", Role: "table", Label: "Multi", Checked: -1, Children: []*platform.AXNode{multiWrap}})
	if !okm || ovm {
		t.Fatalf("multiselectable wrapper table sync failed: ok=%v ov=%v", okm, ovm)
	}
	if u, found := upsertBySemID(sm, pm, "mw-tbl"); !found || u.role != "grid" || u.attrs["aria-multiselectable"] != "true" {
		t.Fatalf("multiselectable wrapper table = (found=%v %+v), want role=grid aria-multiselectable=true", found, u)
	}
	if u, found := upsertBySemID(sm, pm, "mw-grp"); !found || u.role != "none" || len(u.attrs) != 0 {
		t.Fatalf("neutral multiselectable wrapper = (found=%v %+v), want role=none with empty attrs", found, u)
	}
	if u, found := upsertBySemID(sm, pm, "mw-c0"); !found || u.role != "gridcell" {
		t.Fatalf("cell inside elevated table = (found=%v %+v), want role=gridcell", found, u)
	}
}

func TestAXMultiselectableRoleWhitelistAndRetainedWrapper(t *testing.T) {
	t.Run("retained_rowgroup_and_group_elevate_host_grid_without_emitting_on_wrapper", func(t *testing.T) {
		for _, wrapperRole := range []string{"rowgroup", "group"} {
			t.Run(wrapperRole, func(t *testing.T) {
				wrap := &platform.AXNode{
					ID:              "ret-wrap",
					Role:            wrapperRole,
					Label:           "Body",
					Multiselectable: true,
					Checked:         -1,
					Children: []*platform.AXNode{
						{
							ID: "r0", Role: "row", Checked: -1,
							Children: []*platform.AXNode{{ID: "c0", Role: "cell", Label: "A", Checked: -1}},
						},
					},
				}
				tbl := &platform.AXNode{
					ID:       "host-tbl",
					Role:     "table",
					Label:    "Items",
					Checked:  -1,
					Children: []*platform.AXNode{wrap},
				}
				st := newActiveAXState()
				patch, ok, ov := st.sync(&platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{tbl}})
				if !ok || ov {
					t.Fatalf("sync failed: ok=%v ov=%v", ok, ov)
				}
				if u, found := upsertBySemID(st, patch, "host-tbl"); !found || u.role != "grid" || u.attrs["aria-multiselectable"] != "true" {
					t.Fatalf("host table = (found=%v %+v), want role=grid aria-multiselectable=true", found, u)
				}
				if u, found := upsertBySemID(st, patch, "ret-wrap"); !found || u.role != "rowgroup" {
					t.Fatalf("retained wrapper = (found=%v %+v), want role=rowgroup", found, u)
				} else if _, bad := u.attrs["aria-multiselectable"]; bad {
					t.Fatalf("retained wrapper emitted forbidden aria-multiselectable: %v", u.attrs)
				}
			})
		}
	})

	t.Run("host_multiselectable_table_suppresses_datalist_single_row_active_descendant", func(t *testing.T) {
		tbl := &platform.AXNode{
			ID:              "multi-tbl",
			Role:            "table",
			Label:           "MultiTable",
			Multiselectable: true,
			Checked:         -1,
			Children: []*platform.AXNode{
				{
					ID:      "dl",
					Role:    "list",
					Focused: true,
					Checked: -1,
					Children: []*platform.AXNode{
						{ID: "r0", Role: "row", Selected: true, Checked: -1},
						{ID: "r1", Role: "row", Checked: -1},
					},
				},
			},
		}
		st := newActiveAXState()
		patch, ok, ov := st.sync(&platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{tbl}})
		if !ok || ov {
			t.Fatalf("sync failed: ok=%v ov=%v", ok, ov)
		}
		u, found := upsertBySemID(st, patch, "multi-tbl")
		if !found || u.role != "grid" || u.attrs["aria-multiselectable"] != "true" || u.activeDescID != 0 {
			t.Fatalf("host multiselectable table = (found=%v role=%q multi=%q active=%d), want grid/true/0",
				found, u.role, u.attrs["aria-multiselectable"], u.activeDescID)
		}
	})

	t.Run("wai_aria_1_2_allowed_and_disallowed_roles", func(t *testing.T) {
		allowed := []struct {
			id   string
			role string
		}{
			{"r-grid", "grid"},
			{"r-listbox", "listbox"},
			{"r-tablist", "tablist"},
			{"r-tree", "tree"},
			{"r-treegrid", "treegrid"},
		}
		disallowed := []struct {
			id    string
			role  string
			label string
		}{
			{"d-rowgroup", "rowgroup", "Rows"},
			{"d-group", "group", "Group"},
			{"d-button", "button", "Click"},
		}
		var children []*platform.AXNode
		for _, tc := range allowed {
			children = append(children, &platform.AXNode{ID: tc.id, Role: tc.role, Label: tc.id, Multiselectable: true, Checked: -1})
		}
		for _, tc := range disallowed {
			children = append(children, &platform.AXNode{ID: tc.id, Role: tc.role, Label: tc.label, Multiselectable: true, Checked: -1})
		}
		st := newActiveAXState()
		patch, ok, ov := st.sync(&platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: children})
		if !ok || ov {
			t.Fatalf("sync failed: ok=%v ov=%v", ok, ov)
		}
		for _, tc := range allowed {
			if u, found := upsertBySemID(st, patch, tc.id); !found || u.attrs["aria-multiselectable"] != "true" {
				t.Errorf("allowed role %q = (found=%v attrs=%v), want aria-multiselectable=true", tc.role, found, u.attrs)
			}
		}
		for _, tc := range disallowed {
			if u, found := upsertBySemID(st, patch, tc.id); !found {
				t.Errorf("disallowed role %q missing from patch", tc.role)
			} else if _, has := u.attrs["aria-multiselectable"]; has {
				t.Errorf("disallowed role %q unexpectedly emitted aria-multiselectable: %v", tc.role, u.attrs)
			}
		}
		// Direct spec check for non-elevated table role (table.Multiselectable elevates in buildWebTablePlan).
		spec := buildAXRenderSpec(&platform.AXNode{ID: "plain-tbl", Role: "table", Multiselectable: true, Checked: -1}, axNodeContext{})
		if spec.role != "table" {
			t.Fatalf("plain table role = %q, want table", spec.role)
		}
		if _, has := spec.attrs["aria-multiselectable"]; has {
			t.Fatalf("non-elevated table emitted aria-multiselectable: %v", spec.attrs)
		}
	})
}
