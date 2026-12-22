//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func buildRoleMatrixChildren() []*platform.AXNode {
	return []*platform.AXNode{
		{ID: "r-table", Role: "table", Label: "Data table", Checked: -1},
		{ID: "r-treegrid", Role: "treegrid", Label: "Tree grid", Checked: -1},
		{ID: "r-cell", Role: "cell", Label: "Cell", Checked: -1},
		{ID: "r-colhdr", Role: "columnheader", Label: "Column", SortDirection: "ascending", Checked: -1},
		{ID: "r-toolbar", Role: "toolbar", Label: "Tools", Orientation: "horizontal", Checked: -1},
		{ID: "r-menubar", Role: "menubar", Label: "Main menu", Checked: -1},
		{ID: "r-tabpanel", Role: "tabpanel", Label: "Panel", Checked: -1},
		{ID: "r-status", Role: "status", Label: "Ready", Live: "polite", LiveAtomic: true, Checked: -1},
		{ID: "r-alert", Role: "alert", Label: "Error", Live: "assertive", Checked: -1},
		{ID: "r-colorwell", Role: "colorwell", Label: "Color", Checked: -1},
		{ID: "r-datefield", Role: "datefield", Label: "Date", Value: "2026-12-21", Checked: -1},
		{ID: "r-timefield", Role: "timefield", Label: "Time", Value: "10:30", Checked: -1},
		{ID: "r-daterange", Role: "daterangefield", Label: "Range", Checked: -1},
		{ID: "r-text", Role: "text", Label: "Alias text", Checked: -1},
		{ID: "r-document", Role: "document", Label: "Doc", Checked: -1},
		{ID: "r-article", Role: "article", Label: "Article", Checked: -1},
		{ID: "r-paragraph", Role: "paragraph", Label: "Para", Checked: -1},
		{ID: "r-blockquote", Role: "blockquote", Label: "Quote", Checked: -1},
		{ID: "r-code", Role: "code", Label: "Code", Checked: -1},
		{ID: "r-listitem", Role: "listitem", Label: "Item", Checked: -1},
		{ID: "r-banner", Role: "banner", Label: "Banner", Checked: -1},
		{ID: "r-navigation", Role: "navigation", Label: "Nav", Checked: -1},
		{ID: "r-main", Role: "main", Label: "Main", Checked: -1},
		{ID: "r-complementary", Role: "complementary", Label: "Aside", Checked: -1},
		{ID: "r-contentinfo", Role: "contentinfo", Label: "Footer", Checked: -1},
		{ID: "r-search", Role: "search", Label: "Search area", Checked: -1},
		{ID: "r-region-named", Role: "region", Label: "Named region", Checked: -1},
		{ID: "r-region-anon", Role: "region", Checked: -1},
		{ID: "r-form-named", Role: "form", Label: "Named form", Checked: -1},
		{ID: "r-form-anon", Role: "form", Checked: -1},
	}
}

func TestGUIAXMissingRolesAndSubroles(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax role matrix", Width: 400, Height: 400, Hidden: true}, &recorder{})
	nodes := buildRoleMatrixChildren()
	want := []struct {
		id, role, subrole string
	}{
		{"r-table", "AXTable", ""},
		{"r-treegrid", "AXOutline", ""},
		{"r-cell", "AXCell", ""},
		{"r-colhdr", "AXCell", ""},
		{"r-toolbar", "AXToolbar", ""},
		{"r-menubar", "AXMenuBar", ""},
		{"r-tabpanel", "AXGroup", "AXTabPanel"},
		{"r-status", "AXGroup", "AXApplicationStatus"},
		{"r-alert", "AXGroup", "AXApplicationAlert"},
		{"r-colorwell", "AXColorWell", ""},
		{"r-datefield", "AXDateField", ""},
		{"r-timefield", "AXTimeField", ""},
		{"r-daterange", "AXGroup", ""},
		{"r-text", "AXStaticText", ""},
		{"r-document", "AXGroup", "AXDocument"},
		{"r-article", "AXGroup", "AXDocumentArticle"},
		{"r-paragraph", "AXGroup", ""},
		{"r-blockquote", "AXGroup", "AXBlockQuote"},
		{"r-code", "AXGroup", "AXCodeStyleGroup"},
		{"r-listitem", "AXGroup", ""},
		{"r-banner", "AXGroup", "AXLandmarkBanner"},
		{"r-navigation", "AXGroup", "AXLandmarkNavigation"},
		{"r-main", "AXGroup", "AXLandmarkMain"},
		{"r-complementary", "AXGroup", "AXLandmarkComplementary"},
		{"r-contentinfo", "AXGroup", "AXLandmarkContentInfo"},
		{"r-search", "AXGroup", "AXLandmarkSearch"},
		{"r-region-named", "AXGroup", "AXLandmarkRegion"},
		{"r-region-anon", "AXGroup", ""},
		{"r-form-named", "AXGroup", "AXLandmarkForm"},
		{"r-form-anon", "AXGroup", ""},
	}
	onMain(t, func() {
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: nodes})
		checkAXElements(t, w, &platform.AXNode{Role: "window", Checked: -1, Children: nodes})
		for _, tc := range want {
			info := w.ax.nodes[axKey{id: tc.id}]
			if info == nil {
				t.Errorf("%s: missing", tc.id)
				continue
			}
			gotRole := goString(send(info.el, "accessibilityRole"))
			gotSub := goString(send(info.el, "accessibilitySubrole"))
			if gotRole != tc.role || gotSub != tc.subrole {
				t.Errorf("%s: role/subrole = (%q, %q), want (%q, %q)", tc.id, gotRole, gotSub, tc.role, tc.subrole)
			}
			if !sendBool(info.el, "isKindOfClass:", objc.ID(clsAXBase)) {
				t.Errorf("%s: element does not inherit from AmbiPlatformAXBase", tc.id)
			}
		}
		textEl := w.ax.nodes[axKey{id: "r-text"}].el
		if gotVal, gotDesc := goString(send(textEl, "accessibilityValue")), goString(send(textEl, "accessibilityLabel")); gotVal != "Alias text" || gotDesc != "" {
			t.Errorf("text alias value/desc = (%q, %q), want (Alias text, \"\")", gotVal, gotDesc)
		}
		// Toggling region/form labels rebuilds elements to add/drop landmark subroles.
		oldRegionEl := w.ax.nodes[axKey{id: "r-region-anon"}].el
		named := *nodes[27]
		named.Label = "Updates"
		updated := slices.Clone(nodes)
		updated[27] = &named
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: updated})
		newInfo := w.ax.nodes[axKey{id: "r-region-anon"}]
		if newInfo == nil || newInfo.el == oldRegionEl {
			t.Errorf("region label addition did not rebuild element")
		} else if gotSub := goString(send(newInfo.el, "accessibilitySubrole")); gotSub != "AXLandmarkRegion" {
			t.Errorf("named region subrole = %q, want AXLandmarkRegion", gotSub)
		}
	})
}

func TestGUIAXExistingRoleFixesAndNaming(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax role fixes", Width: 400, Height: 300, Hidden: true}, &recorder{})
	var notes []string
	onMain(t, func() {
		post := nsAccessibilityPostNotification
		defer func() { nsAccessibilityPostNotification = post }()
		nsAccessibilityPostNotification = func(el, name objc.ID) {
			id := goString(send(el, "accessibilityIdentifier"))
			notes = append(notes, id+":"+goString(name))
			post(el, name)
		}

		sharedCell := &platform.AXNode{ID: "shared-row/cell", Role: "cell", Label: "SCell", Checked: -1}
		sharedRow := &platform.AXNode{ID: "shared-row", Role: "row", Label: "Shared", Checked: -1, Children: []*platform.AXNode{sharedCell}}
		closed, open := false, true
		tree := &platform.AXNode{
			Role: "window", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "sw", Role: "switch", Label: "Dark mode", Checked: 1, Actions: []string{"toggle"}},
				{ID: "tab-off", Role: "tab", Label: "General", Selected: false, Checked: -1, Actions: []string{"press"}},
				{ID: "tab-on", Role: "tab", Label: "Advanced", Selected: true, Checked: -1, Actions: []string{"press"}},
				{ID: "h2", Role: "heading", Label: "Section", Level: 2, Checked: -1},
				{ID: "h0", Role: "heading", Label: "Flat", Level: 0, Checked: -1},
				{ID: "link", Role: "link", Label: "Docs", Checked: -1, Actions: []string{"press"}},
				{ID: "st-same", Role: "statictext", Label: "42", Value: "42", Checked: -1},
				{ID: "st-diff", Role: "statictext", Label: "Score", Value: "42", Checked: -1},
				{ID: "doc-list", Role: "list", Label: "Notes", Count: new(5), Checked: -1, Children: []*platform.AXNode{
					{ID: "doc-list/0", Role: "listitem", Label: "First", Checked: -1},
				}},
				{ID: "virt-list", Role: "list", Label: "Rows", Count: new(12), Checked: -1, Children: []*platform.AXNode{
					{ID: "virt-list/0", Role: "row", Label: "Row 0", Checked: -1},
				}},
				{ID: "tbl", Role: "table", Label: "Tbl", Count: new(7), Checked: -1, Children: []*platform.AXNode{
					{ID: "tbl/wrap", Role: "group", Checked: -1, Children: []*platform.AXNode{
						{ID: "tbl/row", Role: "row", Label: "TRow", Checked: -1, Children: []*platform.AXNode{
							{ID: "tbl/cell", Role: "cell", Label: "TCell", Checked: -1, Children: []*platform.AXNode{
								{ID: "tbl/nested-row", Role: "row", Label: "Nested", Checked: -1},
							}},
						}},
					}},
					sharedRow,
				}},
				{ID: "tg", Role: "treegrid", Label: "TG", Count: new(9), Checked: -1, Children: []*platform.AXNode{
					{ID: "tg/list", Role: "list", Checked: -1, Children: []*platform.AXNode{
						{ID: "tg/row", Role: "row", Label: "TGRow", Expanded: &closed, Checked: -1},
					}},
				}},
				{ID: "tabs", Role: "tablist", Label: "Sections", Checked: -1, Children: []*platform.AXNode{
					{ID: "tabs/a", Role: "tab", Label: "A", Selected: true, Checked: -1, Actions: []string{"press"}},
					{ID: "tabs/add", Role: "button", Label: "Add", Checked: -1, Actions: []string{"press"}},
					{ID: "tabs/b", Role: "tab", Label: "B", Selected: false, Checked: -1, Actions: []string{"press"}},
				}},
				{ID: "chk-clear", Role: "checkbox", Label: "Opt", Checked: 1, Actions: []string{"toggle"}},
			},
		}
		publishAXNow(w, tree)
		checkAXElements(t, w, tree)

		sw := w.ax.nodes[axKey{id: "sw"}].el
		if goString(send(sw, "accessibilitySubrole")) != "AXSwitch" || goString(send(sw, "accessibilityTitle")) != "Dark mode" || goString(send(sw, "accessibilityLabel")) != "" {
			t.Errorf("switch mismatch: sub=%q title=%q desc=%q", goString(send(sw, "accessibilitySubrole")), goString(send(sw, "accessibilityTitle")), goString(send(sw, "accessibilityLabel")))
		}
		tabOff := w.ax.nodes[axKey{id: "tab-off"}].el
		tabOn := w.ax.nodes[axKey{id: "tab-on"}].el
		if goString(send(tabOff, "accessibilitySubrole")) != "AXTabButton" || int64(send(send(tabOff, "accessibilityValue"), "integerValue")) != 0 {
			t.Errorf("tab-off subrole/value mismatch")
		}
		if goString(send(tabOn, "accessibilitySubrole")) != "AXTabButton" || int64(send(send(tabOn, "accessibilityValue"), "integerValue")) != 1 {
			t.Errorf("tab-on subrole/value mismatch")
		}

		// Headings must never overwrite AXDisclosureLevel.
		h2 := w.ax.nodes[axKey{id: "h2"}].el
		h0 := w.ax.nodes[axKey{id: "h0"}].el
		send(h2, "setAccessibilityDisclosureLevel:", int64(99))
		if int64(send(send(h2, "accessibilityValue"), "integerValue")) != 2 {
			t.Errorf("h2 AXValue = %d, want 2", int64(send(send(h2, "accessibilityValue"), "integerValue")))
		}
		if lvl := send(h2, "accessibilityAttributeValue:", nsString("AXHeadingLevel")); lvl == 0 || int64(send(lvl, "integerValue")) != 2 {
			t.Errorf("h2 AXHeadingLevel = %#x, want 2", lvl)
		}
		if send(h0, "accessibilityValue") != 0 || send(h0, "accessibilityAttributeValue:", nsString("AXHeadingLevel")) != 0 {
			t.Errorf("h0 unexpectedly exposed AXValue or AXHeadingLevel")
		}

		// Statictext deduplication.
		stSame := w.ax.nodes[axKey{id: "st-same"}].el
		stDiff := w.ax.nodes[axKey{id: "st-diff"}].el
		if goString(send(stSame, "accessibilityValue")) != "42" || goString(send(stSame, "accessibilityLabel")) != "" {
			t.Errorf("st-same value/desc = (%q, %q), want (42, \"\")", goString(send(stSame, "accessibilityValue")), goString(send(stSame, "accessibilityLabel")))
		}
		if goString(send(stDiff, "accessibilityValue")) != "42" || goString(send(stDiff, "accessibilityLabel")) != "Score" {
			t.Errorf("st-diff value/desc = (%q, %q), want (42, Score)", goString(send(stDiff, "accessibilityValue")), goString(send(stDiff, "accessibilityLabel")))
		}

		// Static document list vs virtual list and treegrid row count.
		docList := w.ax.nodes[axKey{id: "doc-list"}].el
		virtList := w.ax.nodes[axKey{id: "virt-list"}].el
		tg := w.ax.nodes[axKey{id: "tg"}].el
		send(docList, "setAccessibilityRowCount:", int64(99))
		if goString(send(docList, "accessibilitySubrole")) != "AXContentList" {
			t.Errorf("doc-list subrole = %q, want AXContentList", goString(send(docList, "accessibilitySubrole")))
		}
		if goString(send(virtList, "accessibilitySubrole")) != "" || int(send(virtList, "accessibilityRowCount")) != 12 {
			t.Errorf("virt-list subrole/rowCount = (%q, %d), want (\"\", 12)", goString(send(virtList, "accessibilitySubrole")), int(send(virtList, "accessibilityRowCount")))
		}
		if int(send(tg, "accessibilityRowCount")) != 9 {
			t.Errorf("treegrid AXRowCount = %d, want 9", int(send(tg, "accessibilityRowCount")))
		}

		// Row subroles propagate across unwrapped table/treegrid wrappers,
		// bind rows directly to AXTable/AXOutline, and reset inside cells.
		if w.ax.nodes[axKey{id: "tbl/wrap"}] != nil || w.ax.nodes[axKey{id: "tg/list"}] != nil {
			t.Errorf("table/treegrid wrapper containers were not unwrapped")
		}
		tblEl := w.ax.nodes[axKey{id: "tbl"}].el
		if got := send(w.ax.nodes[axKey{id: "tbl/row"}].el, "accessibilityParent"); got != tblEl {
			t.Errorf("tbl/row parent = %#x, want AXTable %#x", got, tblEl)
		}
		if got := send(w.ax.nodes[axKey{id: "tg/row"}].el, "accessibilityParent"); got != tg {
			t.Errorf("tg/row parent = %#x, want AXOutline %#x", got, tg)
		}
		if got := goString(send(w.ax.nodes[axKey{id: "tbl/row"}].el, "accessibilitySubrole")); got != "AXTableRow" {
			t.Errorf("tbl/row subrole = %q, want AXTableRow", got)
		}
		if got := goString(send(w.ax.nodes[axKey{id: "tbl/nested-row"}].el, "accessibilitySubrole")); got != "" {
			t.Errorf("tbl/nested-row subrole = %q, want empty", got)
		}
		if got := goString(send(w.ax.nodes[axKey{id: "tg/row"}].el, "accessibilitySubrole")); got != "AXOutlineRow" {
			t.Errorf("tg/row subrole = %q, want AXOutlineRow", got)
		}
		if sendBool(w.ax.nodes[axKey{id: "tg/row"}].el, "isAccessibilityDisclosed") {
			t.Errorf("collapsed tg/row isAccessibilityDisclosed = true, want false")
		}
		tabsEl := w.ax.nodes[axKey{id: "tabs"}].el
		wantTabs := []objc.ID{w.ax.nodes[axKey{id: "tabs/a"}].el, w.ax.nodes[axKey{id: "tabs/b"}].el}
		if gotTabs := axArray(send(tabsEl, "accessibilityTabs")); !slices.Equal(gotTabs, wantTabs) {
			t.Errorf("tablist AXTabs = %v, want %v", gotTabs, wantTabs)
		}
		oldSharedRowEl := w.ax.nodes[axKey{id: "shared-row"}].el
		if got := goString(send(oldSharedRowEl, "accessibilitySubrole")); got != "AXTableRow" {
			t.Errorf("shared-row in table subrole = %q, want AXTableRow", got)
		}
		if axNumberValue("NaN") != 0 || axNumberValue("Inf") != 0 || axNumberValue("-Inf") != 0 {
			t.Errorf("axNumberValue must reject NaN/Inf")
		}
		if _, _, v := resolveAXNameAndValue(&platform.AXNode{Role: "textfield", Secure: true, Value: "pw"}); v != "" {
			t.Errorf("secure resolveAXNameAndValue leaked %q", v)
		}

		// Move shared-row pointer into treegrid (preserving its child cell),
		// expand tg/row, clear chk-clear Checked, toggle tab-off, demote h2,
		// and republish doc-list to confirm sentinels survive.
		notes = nil
		docList2 := *tree.Children[8]
		docList2.Count = new(8)
		h2Zero := *tree.Children[3]
		h2Zero.Level = 0
		tabNowOn := *tree.Children[1]
		tabNowOn.Selected = true
		tbl2 := *tree.Children[10]
		tbl2.Children = tbl2.Children[:1]
		tg2 := *tree.Children[11]
		tgList2 := *tg2.Children[0]
		tgRowOpen := *tgList2.Children[0]
		tgRowOpen.Expanded = &open
		tgList2.Children = []*platform.AXNode{&tgRowOpen}
		tg2.Children = []*platform.AXNode{&tgList2, sharedRow}
		chkCleared := *tree.Children[13]
		chkCleared.Checked = -1
		nextChildren := slices.Clone(tree.Children)
		nextChildren[1] = &tabNowOn
		nextChildren[3] = &h2Zero
		nextChildren[8] = &docList2
		nextChildren[10] = &tbl2
		nextChildren[11] = &tg2
		nextChildren[13] = &chkCleared
		tree2 := &platform.AXNode{Role: "window", Checked: -1, Children: nextChildren}
		publishAXNow(w, tree2)
		checkAXElements(t, w, tree2)

		if got := int(send(h2, "accessibilityDisclosureLevel")); got != 99 {
			t.Errorf("heading AXDisclosureLevel sentinel overwritten: %d", got)
		}
		if send(h2, "accessibilityValue") != 0 || send(h2, "accessibilityAttributeValue:", nsString("AXHeadingLevel")) != 0 {
			t.Errorf("demoted h2 retained AXValue or AXHeadingLevel")
		}
		if w.ax.nodes[axKey{id: "h2"}].inRegistry {
			t.Errorf("demoted h2 remained in axRegistry")
		}
		if got := int(send(docList, "accessibilityRowCount")); got != 99 {
			t.Errorf("doc-list AXRowCount sentinel overwritten: %d", got)
		}
		newSharedRowEl := w.ax.nodes[axKey{id: "shared-row"}].el
		if goString(send(newSharedRowEl, "accessibilitySubrole")) != "AXOutlineRow" {
			t.Errorf("moved shared-row subrole = %q, want AXOutlineRow", goString(send(newSharedRowEl, "accessibilitySubrole")))
		}
		if newSharedRowEl == oldSharedRowEl {
			t.Errorf("rebuilt shared-row reused retired pointer %#x within same publish", newSharedRowEl)
		}
		cellEl := w.ax.nodes[axKey{id: "shared-row/cell"}].el
		if kids := axArray(send(newSharedRowEl, "accessibilityChildren")); !slices.Equal(kids, []objc.ID{cellEl}) {
			t.Errorf("moved shared-row lost AXChildren: got %v, want [%#x]", kids, cellEl)
		}
		if parent := send(cellEl, "accessibilityParent"); parent != newSharedRowEl {
			t.Errorf("moved shared-row/cell parent = %#x, want %#x", parent, newSharedRowEl)
		}
		if !sendBool(w.ax.nodes[axKey{id: "tg/row"}].el, "isAccessibilityDisclosed") {
			t.Errorf("expanded tg/row isAccessibilityDisclosed = false, want true")
		}
		if sendBool(w.ax.nodes[axKey{id: "tg/row"}].el, "isAccessibilityExpanded") {
			t.Errorf("treegrid AXOutlineRow unexpectedly set AXExpanded instead of AXDisclosed")
		}
		if v := send(w.ax.nodes[axKey{id: "chk-clear"}].el, "accessibilityValue"); v != 0 {
			t.Errorf("checkbox that lost Checked retained AXValue %#x", v)
		}
		if !slices.Contains(notes, "tab-off:AXValueChanged") {
			t.Errorf("expected tab-off:AXValueChanged, got %v", notes)
		}

		// Rebuild clears prior ranged/value/selectedChildren state instead of leaking it.
		rangedList := &platform.AXNode{
			ID: "morph", Role: "list", Label: "Morph", Min: new(0.0), Max: new(10.0), Value: "7", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "morph/0", Role: "row", Label: "R0", Selected: true, Checked: -1},
			},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{rangedList}})
		rebuilt := &platform.AXNode{ID: "morph", Role: "group", Label: "PlainMorph", Checked: -1}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{rebuilt}})
		morphInfo := w.ax.nodes[axKey{id: "morph"}]
		if len(morphInfo.selectedKeys) > 0 || morphInfo.ranged || send(morphInfo.el, "accessibilityValue") != 0 {
			t.Errorf("rebuilt element leaked prior prev state: ranged=%v selKeys=%v value=%#x",
				morphInfo.ranged, morphInfo.selectedKeys, send(morphInfo.el, "accessibilityValue"))
		}
	})
}

func TestGUIAXBaseExtAttrsAndConcurrency(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax ext attrs", Width: 360, Height: 240, Hidden: true}, &recorder{})
	var notes []string
	var extEl, plainEl objc.ID
	onMain(t, func() {
		post := nsAccessibilityPostNotification
		defer func() { nsAccessibilityPostNotification = post }()
		nsAccessibilityPostNotification = func(el, name objc.ID) {
			id := goString(send(el, "accessibilityIdentifier"))
			notes = append(notes, id+":"+goString(name))
			post(el, name)
		}

		makeTree := func(busy bool, live string, valueText string) *platform.AXNode {
			return &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "ext", Role: "button", Label: "Apply",
						Busy: busy, Invalid: true, Live: live, LiveAtomic: true,
						HasPopup: "menu", Index: new(1), Count: new(0),
						ValueText: valueText, Orientation: "vertical", SortDirection: "descending",
						Checked: -1,
					},
					{
						ID: "plain", Role: "group", Label: "Plain", Checked: -1,
					},
					{
						ID: "sec-vt", Role: "textfield", Secure: true, ValueText: "secret",
						Checked: -1, Actions: []string{"focus"},
					},
				},
			}
		}

		publishAXNow(w, makeTree(true, "polite", "High"))
		checkAXElements(t, w, makeTree(true, "polite", "High"))
		extEl = w.ax.nodes[axKey{id: "ext"}].el
		plainEl = w.ax.nodes[axKey{id: "plain"}].el
		if w.ax.nodes[axKey{id: "plain"}].inRegistry {
			t.Errorf("plain node unexpectedly registered in axRegistry")
		}
		if !w.ax.nodes[axKey{id: "ext"}].inRegistry {
			t.Errorf("ext-attr node missing from axRegistry")
		}
		if !slices.Contains(notes, "ext:AXLiveRegionCreated") {
			t.Errorf("expected AXLiveRegionCreated, got %v", notes)
		}

		names := axStringArray(send(extEl, "accessibilityAttributeNames"))
		for _, want := range []string{
			"AXElementBusy", "AXInvalid", "AXARIALive", "AXARIAAtomic",
			"AXHasPopup", "AXPopupValue", "AXARIAPosInSet", "AXARIASetSize",
		} {
			if !slices.Contains(names, want) {
				t.Errorf("ext attributeNames missing %s: %v", want, names)
			}
		}
		if !sendBool(send(extEl, "accessibilityAttributeValue:", nsString("AXElementBusy")), "boolValue") {
			t.Errorf("AXElementBusy != true")
		}
		if got := goString(send(extEl, "accessibilityAttributeValue:", nsString("AXInvalid"))); got != "true" {
			t.Errorf("AXInvalid = %q, want true", got)
		}
		if got := goString(send(extEl, "accessibilityAttributeValue:", nsString("AXARIALive"))); got != "polite" {
			t.Errorf("AXARIALive = %q, want polite", got)
		}
		if !sendBool(send(extEl, "accessibilityAttributeValue:", nsString("AXARIAAtomic")), "boolValue") {
			t.Errorf("AXARIAAtomic != true")
		}
		if !sendBool(send(extEl, "accessibilityAttributeValue:", nsString("AXHasPopup")), "boolValue") {
			t.Errorf("AXHasPopup != true")
		}
		if got := goString(send(extEl, "accessibilityAttributeValue:", nsString("AXPopupValue"))); got != "menu" {
			t.Errorf("AXPopupValue = %q, want menu", got)
		}
		if got := int64(send(send(extEl, "accessibilityAttributeValue:", nsString("AXARIAPosInSet")), "integerValue")); got != 2 {
			t.Errorf("AXARIAPosInSet = %d, want 2 (1-based)", got)
		}
		if got := int64(send(send(extEl, "accessibilityAttributeValue:", nsString("AXARIASetSize")), "integerValue")); got != 0 {
			t.Errorf("AXARIASetSize = %d, want 0", got)
		}
		if got := goString(send(extEl, "accessibilityValueDescription")); got != "High" {
			t.Errorf("ValueText = %q, want High", got)
		}
		if got := int64(send(extEl, "accessibilityOrientation")); got != 1 {
			t.Errorf("Orientation = %d, want 1", got)
		}
		if got := int64(send(extEl, "accessibilitySortDirection")); got != 2 {
			t.Errorf("SortDirection = %d, want 2", got)
		}
		if got := goString(send(w.ax.nodes[axKey{id: "sec-vt"}].el, "accessibilityValueDescription")); got != "" {
			t.Errorf("secure field leaked ValueText: %q", got)
		}

		// Update busy/live/valueText and confirm notifications fire.
		notes = nil
		publishAXNow(w, makeTree(false, "assertive", "Critical"))
		for _, want := range []string{"ext:AXElementBusyChanged", "ext:AXLiveRegionChanged", "ext:AXValueChanged"} {
			if !slices.Contains(notes, want) {
				t.Errorf("expected %s, got %v", want, notes)
			}
		}

		// Drop all extension attrs on a non-actionable node and verify deregistration
		// plus nil clearing of string attributes and direct AXElementBusy == @NO.
		cleared := &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "ext", Role: "button", Label: "", Checked: -1},
			{ID: "plain", Role: "group", Label: "Plain", Checked: -1},
		}}
		publishAXNow(w, cleared)
		if w.ax.nodes[axKey{id: "ext"}].inRegistry {
			t.Errorf("cleared non-actionable node stayed in axRegistry")
		}
		if send(extEl, "accessibilityTitle") != 0 {
			t.Errorf("cleared title was not set to nil")
		}
		if send(extEl, "accessibilityValueDescription") != 0 {
			t.Errorf("cleared value description was not set to nil")
		}
		if busyVal := send(extEl, "accessibilityAttributeValue:", nsString("AXElementBusy")); busyVal == 0 || sendBool(busyVal, "boolValue") {
			t.Errorf("cleared AXElementBusy = %#x, want NSNumber(false)", busyVal)
		}
		if busyPlain := send(plainEl, "accessibilityAttributeValue:", nsString("AXElementBusy")); busyPlain == 0 || sendBool(busyPlain, "boolValue") {
			t.Errorf("unregistered plain AXElementBusy = %#x, want NSNumber(false)", busyPlain)
		}

		// Clearing description/help/placeholder returns nil instead of "".
		metaNode := &platform.AXNode{ID: "meta", Role: "textfield", Label: "Name", Description: "Help", Placeholder: "Hint", Checked: -1}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{metaNode}})
		metaEl := w.ax.nodes[axKey{id: "meta"}].el
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "meta", Role: "textfield", Checked: -1},
		}})
		for _, selName := range []string{"accessibilityLabel", "accessibilityHelp", "accessibilityPlaceholderValue"} {
			if got := send(metaEl, selName); got != 0 {
				t.Errorf("cleared %s = %#x, want nil", selName, got)
			}
		}

		// In-place text updates inside nested descendants of an active live region
		// must trigger AXLiveRegionChanged; pure geometry moves must not.
		liveTree := func(text string, x float32) *platform.AXNode {
			return &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
				{ID: "live", Role: "status", Live: "polite", Checked: -1, Children: []*platform.AXNode{
					{ID: "live/wrap", Role: "group", Checked: -1, Children: []*platform.AXNode{
						{ID: "live/msg", Role: "statictext", Label: text, X: x, Y: 0, W: 100, H: 20, Checked: -1},
					}},
				}},
			}}
		}
		notes = nil
		publishAXNow(w, liveTree("Connecting", 0))
		if !slices.Contains(notes, "live:AXLiveRegionCreated") {
			t.Errorf("expected live:AXLiveRegionCreated, got %v", notes)
		}
		notes = nil
		publishAXNow(w, liveTree("Connected", 0))
		if !slices.Contains(notes, "live:AXLiveRegionChanged") {
			t.Errorf("expected live:AXLiveRegionChanged on nested statictext update, got %v", notes)
		}
		notes = nil
		publishAXNow(w, liveTree("Connected", 24))
		if slices.Contains(notes, "live:AXLiveRegionChanged") {
			t.Errorf("geometry-only move triggered spurious AXLiveRegionChanged: %v", notes)
		}
	})

	// Concurrent off-main Go registry/ARIA reads while the main thread updates
	// only registry snapshots (avoiding concurrent writes to non-atomic AppKit ivars).
	onMain(t, func() {
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "ext", Role: "button", Label: "Race", Busy: true, Live: "polite", HasPopup: "dialog", Checked: -1},
			{ID: "plain", Role: "group", Label: "Plain", Checked: -1},
		}})
		extEl = w.ax.nodes[axKey{id: "ext"}].el
		plainEl = w.ax.nodes[axKey{id: "plain"}].el
	})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for {
			select {
			case <-stop:
				return
			default:
				withPool(func() {
					if r, ok := axLookup(extEl); ok {
						_, _ = lookupAXExtAttr("AXARIALive", r.ext)
						_, _ = lookupAXExtAttr("AXPopupValue", r.ext)
					}
					_ = send(extEl, "accessibilityAttributeValue:", nsString("AXElementBusy"))
					_ = send(extEl, "accessibilityAttributeValue:", nsString("AXARIALive"))
					_ = send(extEl, "accessibilityAttributeValue:", nsString("AXPopupValue"))
					_ = send(plainEl, "accessibilityAttributeValue:", nsString("AXElementBusy"))
				})
			}
		}
	})
	for i := range 20 {
		onMain(t, func() {
			spec := resolveAXSpec(&platform.AXNode{
				ID: "ext", Role: "button", Label: "Race",
				Busy: i%2 == 0, Invalid: i%3 == 0, Live: "polite", HasPopup: "dialog", Checked: -1,
			}, axCtxNone)
			syncAXRegistry(w, axKey{id: "ext"}, extEl, w.ax.nodes[axKey{id: "ext"}].elemID, &platform.AXNode{ID: "ext", Role: "button"}, spec, true, true)
		})
	}
	close(stop)
	wg.Wait()
}

func TestGUIAXScrollViewportClip(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax scroll clip", Width: 320, Height: 300, Hidden: true}, &recorder{})
	above := &platform.AXNode{ID: "above", Role: "button", Label: "Above", X: 10, Y: 10, W: 100, H: 30, Checked: -1, Actions: []string{"press"}}
	partial := &platform.AXNode{ID: "partial", Role: "button", Label: "Partial", X: 10, Y: 140, W: 100, H: 30, Checked: -1, Actions: []string{"press"}}
	inside := &platform.AXNode{ID: "inside", Role: "button", Label: "Inside", X: 10, Y: 180, W: 100, H: 30, Checked: -1, Actions: []string{"press"}}
	innerLeaf := &platform.AXNode{ID: "inner-leaf", Role: "button", Label: "InnerLeaf", X: 10, Y: 20, W: 80, H: 20, Checked: -1, Actions: []string{"press"}}

	toScreen := func(x, y float64) nsPoint {
		pt := msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: x, Y: y}, 0)
		return msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), pt)
	}
	hitID := func(x, y float64) string {
		el := send(w.view, "accessibilityHitTest:", toScreen(x, y))
		if el == 0 {
			return ""
		}
		return goString(send(el, "accessibilityIdentifier"))
	}

	onMain(t, func() {
		scroller := &platform.AXNode{
			ID: "scroll", Role: "scrollarea", Scroller: true,
			X: 0, Y: 100, W: 200, H: 100, ShiftX: 0, ShiftY: -50, Checked: -1,
			Children: []*platform.AXNode{above, partial, inside},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", W: 320, H: 300, Checked: -1, Children: []*platform.AXNode{scroller}})

		if a := w.ax.nodes[axKey{id: "above"}]; a.w != 0 || a.h != 0 || a.x != 0 || a.y != 0 {
			t.Errorf("above clipped rect = (%g,%g,%g,%g), want empty", a.x, a.y, a.w, a.h)
		}
		// Partial spans content y=[140,170]; visible clip is content y=[150,250] => window y=[100,120].
		if p := w.ax.nodes[axKey{id: "partial"}]; p.x != 10 || p.y != 100 || p.w != 100 || p.h != 20 {
			t.Errorf("partial clipped rect = (%g,%g,%g,%g), want (10,100,100,20)", p.x, p.y, p.w, p.h)
		}
		if in := w.ax.nodes[axKey{id: "inside"}]; in.x != 10 || in.y != 130 || in.w != 100 || in.h != 30 {
			t.Errorf("inside clipped rect = (%g,%g,%g,%g), want (10,130,100,30)", in.x, in.y, in.w, in.h)
		}
		// Clipped-out portion above the viewport must not hit partial.
		if id := hitID(20, 95); id != "" {
			t.Errorf("hit above scroll viewport returned %q, want empty/view", id)
		}
		if id := hitID(20, 110); id != "partial" {
			t.Errorf("hit inside partial visible rect = %q, want partial", id)
		}
		if id := hitID(20, 145); id != "inside" {
			t.Errorf("hit inside visible child = %q, want inside", id)
		}

		// Scroll back to ShiftY=0 while reusing the exact same child pointers.
		scrollerTop := &platform.AXNode{
			ID: "scroll", Role: "scrollarea", Scroller: true,
			X: 0, Y: 100, W: 200, H: 100, ShiftX: 0, ShiftY: 0, Checked: -1,
			Children: []*platform.AXNode{above, partial, inside},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", W: 320, H: 300, Checked: -1, Children: []*platform.AXNode{scrollerTop}})
		if a := w.ax.nodes[axKey{id: "above"}]; a.x != 0 || a.y != 0 || a.w != 0 || a.h != 0 {
			// At ShiftY=0 clip is [100,200]; content y=[10,40] stays outside.
			t.Errorf("above at ShiftY=0 clipped rect = (%g,%g,%g,%g), want empty", a.x, a.y, a.w, a.h)
		}
		// Scroll further down to ShiftY=+100 so above enters viewport at window y=[110,140].
		scrollerRevealed := &platform.AXNode{
			ID: "scroll", Role: "scrollarea", Scroller: true,
			X: 0, Y: 100, W: 200, H: 100, ShiftX: 0, ShiftY: 100, Checked: -1,
			Children: []*platform.AXNode{above, partial, inside},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", W: 320, H: 300, Checked: -1, Children: []*platform.AXNode{scrollerRevealed}})
		if a := w.ax.nodes[axKey{id: "above"}]; a.x != 10 || a.y != 110 || a.w != 100 || a.h != 30 {
			t.Errorf("reused above revealed rect = (%g,%g,%g,%g), want (10,110,100,30)", a.x, a.y, a.w, a.h)
		}
		if id := hitID(20, 125); id != "above" {
			t.Errorf("hit revealed reused child = %q, want above", id)
		}

		// Nested scroller completely outside outer viewport clips its descendants to empty.
		inner := &platform.AXNode{
			ID: "inner-scroll", Role: "scrollarea", Scroller: true,
			X: 0, Y: 300, W: 150, H: 80, Checked: -1,
			Children: []*platform.AXNode{innerLeaf},
		}
		outer := &platform.AXNode{
			ID: "outer-scroll", Role: "scrollarea", Scroller: true,
			X: 0, Y: 0, W: 200, H: 100, Checked: -1,
			Children: []*platform.AXNode{inner},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", W: 320, H: 300, Checked: -1, Children: []*platform.AXNode{outer}})
		if lf := w.ax.nodes[axKey{id: "inner-leaf"}]; lf.w != 0 || lf.h != 0 {
			t.Errorf("nested offscreen leaf rect = (%g,%g,%g,%g), want empty", lf.x, lf.y, lf.w, lf.h)
		}

		// Partially overlapping nested scrollers intersect both viewports precisely.
		partialLeaf := &platform.AXNode{ID: "partial-nested", Role: "button", Label: "PartNested", X: 10, Y: 100, W: 80, H: 40, Checked: -1, Actions: []string{"press"}}
		innerPart := &platform.AXNode{
			ID: "inner-part", Role: "scrollarea", Scroller: true,
			X: 0, Y: 50, W: 150, H: 100, ShiftY: -20, Checked: -1,
			Children: []*platform.AXNode{partialLeaf},
		}
		outerPart := &platform.AXNode{
			ID: "outer-part", Role: "scrollarea", Scroller: true,
			X: 0, Y: 0, W: 200, H: 100, Checked: -1,
			Children: []*platform.AXNode{innerPart},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", W: 320, H: 300, Checked: -1, Children: []*platform.AXNode{outerPart}})
		if lf := w.ax.nodes[axKey{id: "partial-nested"}]; lf.x != 10 || lf.y != 80 || lf.w != 80 || lf.h != 20 {
			t.Errorf("partial nested leaf rect = (%g,%g,%g,%g), want (10,80,80,20)", lf.x, lf.y, lf.w, lf.h)
		}
		if id := hitID(20, 90); id != "partial-nested" {
			t.Errorf("hit inside partial nested visible rect = %q, want partial-nested", id)
		}
		if id := hitID(20, 110); id != "" {
			t.Errorf("hit outside outer viewport returned %q, want empty", id)
		}
	})
}

func TestGUIAXActiveDescendantResolution(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax active descendant", Width: 320, Height: 240, Hidden: true}, &recorder{})
	var notes []string
	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		post := nsAccessibilityPostNotification
		defer func() { nsAccessibilityPostNotification = post }()
		nsAccessibilityPostNotification = func(el, name objc.ID) {
			id := goString(send(el, "accessibilityIdentifier"))
			if goString(name) == "AXFocusedUIElementChanged" {
				notes = append(notes, id)
			}
			post(el, name)
		}

		opt1 := &platform.AXNode{ID: "opt1", Role: "option", Label: "One", Checked: -1, Actions: []string{"press"}}
		opt2 := &platform.AXNode{ID: "opt2", Role: "option", Label: "Two", Checked: -1, Actions: []string{"press"}}
		opt3 := &platform.AXNode{ID: "opt3", Role: "option", Label: "Three", Checked: -1} // non-actionable
		trig := &platform.AXNode{
			ID: "trig", Role: "combobox", Label: "Pick", Focused: true,
			ActiveDescendantID: "opt2", Checked: -1, Actions: []string{"focus"},
		}
		sidebar := &platform.AXNode{ID: "side", Role: "statictext", Label: "A", Checked: -1}
		popup := &platform.AXNode{ID: "popup", Role: "listbox", Label: "Options", Checked: -1, Children: []*platform.AXNode{opt1, opt2, opt3}}

		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{trig, sidebar, popup}})
		trigEl := w.ax.nodes[axKey{id: "trig"}].el
		opt2El := w.ax.nodes[axKey{id: "opt2"}].el
		opt3El := w.ax.nodes[axKey{id: "opt3"}].el
		if got := send(w.view, "accessibilityFocusedUIElement"); got != opt2El {
			t.Errorf("initial active descendant focus mismatch: got %#x, want opt2", got)
		}
		if sendBool(trigEl, "isAccessibilityFocused") || !sendBool(opt2El, "isAccessibilityFocused") {
			t.Errorf("isAccessibilityFocused mismatch: trig=%v opt2=%v, want false/true",
				sendBool(trigEl, "isAccessibilityFocused"), sendBool(opt2El, "isAccessibilityFocused"))
		}
		if !slices.Contains(notes, "opt2") {
			t.Errorf("expected AXFocusedUIElementChanged on opt2, got %v", notes)
		}

		// Changing an unrelated sibling must preserve rawFocusKey and opt2 projection.
		notes = nil
		sidebar2 := &platform.AXNode{ID: "side", Role: "statictext", Label: "B", Checked: -1}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{trig, sidebar2, popup}})
		if got := send(w.view, "accessibilityFocusedUIElement"); got != opt2El {
			t.Errorf("incremental update lost active descendant focus: got %#x", got)
		}
		if sendBool(trigEl, "isAccessibilityFocused") || !sendBool(opt2El, "isAccessibilityFocused") {
			t.Errorf("incremental update broke AXFocused flags: trig=%v opt2=%v",
				sendBool(trigEl, "isAccessibilityFocused"), sendBool(opt2El, "isAccessibilityFocused"))
		}
		if len(notes) != 0 {
			t.Errorf("unrelated update emitted spurious focus changes: %v", notes)
		}

		// Switching ActiveDescendantID to a non-actionable option updates AppKit AXFocused.
		notes = nil
		trig3 := *trig
		trig3.ActiveDescendantID = "opt3"
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{&trig3, sidebar2, popup}})
		if got := send(w.view, "accessibilityFocusedUIElement"); got != opt3El {
			t.Errorf("switched focus mismatch: got %#x, want opt3", got)
		}
		if sendBool(opt2El, "isAccessibilityFocused") || !sendBool(opt3El, "isAccessibilityFocused") || sendBool(trigEl, "isAccessibilityFocused") {
			t.Errorf("switch AXFocused flags mismatch: trig=%v opt2=%v opt3=%v",
				sendBool(trigEl, "isAccessibilityFocused"), sendBool(opt2El, "isAccessibilityFocused"), sendBool(opt3El, "isAccessibilityFocused"))
		}
		if !slices.Equal(notes, []string{"opt3"}) {
			t.Errorf("focus notes after switch = %v, want [opt3]", notes)
		}

		// Removing the target falls back cleanly to trig and clears opt3's AXFocused.
		notes = nil
		popupShort := &platform.AXNode{ID: "popup", Role: "listbox", Label: "Options", Checked: -1, Children: []*platform.AXNode{opt1, opt2}}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{&trig3, sidebar2, popupShort}})
		if got := send(w.view, "accessibilityFocusedUIElement"); got != trigEl {
			t.Errorf("fallback focus after removing target mismatch: got %#x, want trig", got)
		}
		if !sendBool(trigEl, "isAccessibilityFocused") {
			t.Errorf("fallback trig isAccessibilityFocused = false, want true")
		}
		if !slices.Equal(notes, []string{"trig"}) {
			t.Errorf("focus notes after fallback = %v, want [trig]", notes)
		}

		// Re-aim ActiveDescendantID at opt2, then clear ActiveDescendantID to return focus to trig.
		notes = nil
		trig2 := *trig
		trig2.ActiveDescendantID = "opt2"
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{&trig2, sidebar2, popupShort}})
		if !sendBool(opt2El, "isAccessibilityFocused") || sendBool(trigEl, "isAccessibilityFocused") {
			t.Errorf("re-aimed AXFocused mismatch: trig=%v opt2=%v", sendBool(trigEl, "isAccessibilityFocused"), sendBool(opt2El, "isAccessibilityFocused"))
		}
		notes = nil
		trigClear := *trig
		trigClear.ActiveDescendantID = ""
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{&trigClear, sidebar2, popupShort}})
		if got := send(w.view, "accessibilityFocusedUIElement"); got != trigEl || !sendBool(trigEl, "isAccessibilityFocused") || sendBool(opt2El, "isAccessibilityFocused") {
			t.Errorf("clearing ActiveDescendantID failed: focused=%#x trig=%v opt2=%v",
				got, sendBool(trigEl, "isAccessibilityFocused"), sendBool(opt2El, "isAccessibilityFocused"))
		}
		if !slices.Equal(notes, []string{"trig"}) {
			t.Errorf("focus notes after clearing ActiveDescendantID = %v, want [trig]", notes)
		}

		// Losing semantic focus clears AXFocused everywhere.
		trigBlur := trigClear
		trigBlur.Focused = false
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{&trigBlur, sidebar2, popupShort}})
		if got := w.axFocused(); got != 0 || sendBool(trigEl, "isAccessibilityFocused") || sendBool(opt2El, "isAccessibilityFocused") {
			t.Errorf("blur left focus set: axFocused=%#x trig=%v opt2=%v",
				got, sendBool(trigEl, "isAccessibilityFocused"), sendBool(opt2El, "isAccessibilityFocused"))
		}
	})
}

func axStringArray(arr objc.ID) []string {
	if arr == 0 {
		return nil
	}
	items := axArray(arr)
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, goString(it))
	}
	return out
}

const axRolesClientEnv = "AMBI_NATIVE_AX_ROLES_FIXTURE"

type axRolesClientFixture struct {
	PID           int32
	Title         string
	PrimaryHeight float64
}

func TestGUIAXRolesAndARIACrossProcess(t *testing.T) {
	t.Setenv("AMBI_ACCESSKIT", "0")
	requireVisibleGUI(t)
	title := "Native AX Roles ARIA CrossProc"
	var w *window
	var primaryHeight float64
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: title, Width: 480, Height: 360}, &recorder{})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w = pw.(*window)
		if w.accessKit != nil {
			t.Fatalf("expected native NSAccessibility backend")
		}
		primary := send(send(class("NSScreen"), "screens"), "firstObject")
		primaryHeight = msgRect(primary, sel("frame")).Size.H

		children := buildRoleMatrixChildren()
		children = append(children,
			&platform.AXNode{
				ID: "xp-btn", Role: "button", Label: "Submit",
				Busy: true, Invalid: true, Live: "polite", LiveAtomic: true,
				HasPopup: "menu", Index: new(1), Count: new(4),
				X: 10, Y: 10, W: 80, H: 24, Checked: -1, Actions: []string{"press"},
			},
			&platform.AXNode{
				ID: "xp-heading", Role: "heading", Label: "Overview", Level: 3,
				X: 10, Y: 40, W: 120, H: 24, Checked: -1,
			},
			&platform.AXNode{
				ID: "xp-tablist", Role: "tablist", Label: "Tabs",
				X: 10, Y: 70, W: 160, H: 24, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "xp-tab", Role: "tab", Label: "Details", Selected: true,
						X: 10, Y: 70, W: 80, H: 24, Checked: -1, Actions: []string{"press"},
					},
				},
			},
			&platform.AXNode{
				ID: "xp-slider", Role: "slider", Label: "Gain", Value: "5", ValueText: "5 dB",
				Min: new(0.0), Max: new(10.0), X: 10, Y: 100, W: 120, H: 20, Checked: -1,
				Actions: []string{"increment", "decrement"},
			},
			&platform.AXNode{
				ID: "xp-notes", Role: "textfield", Label: "Notes", Value: "hello",
				Multiline: true, X: 10, Y: 130, W: 160, H: 60, Checked: -1,
				Actions: []string{"focus", "set_value"},
			},
			&platform.AXNode{
				ID: "xp-static", Role: "statictext", Label: "Read once",
				X: 10, Y: 200, W: 100, H: 20, Checked: -1,
			},
			&platform.AXNode{
				ID: "xp-scroll", Role: "scrollarea", Scroller: true,
				X: 200, Y: 10, W: 160, H: 80, ShiftY: -50, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "xp-offscreen", Role: "button", Label: "HiddenBtn", X: 200, Y: 10, W: 80, H: 24, Checked: -1, Actions: []string{"press"}},
					{ID: "xp-partial", Role: "button", Label: "PartialBtn", X: 200, Y: 40, W: 80, H: 40, Checked: -1, Actions: []string{"press"}},
				},
			},
			&platform.AXNode{
				ID: "xp-trig", Role: "combobox", Label: "Chooser", Focused: true,
				ActiveDescendantID: "xp-opt2", X: 200, Y: 110, W: 120, H: 24, Checked: -1,
				Actions: []string{"focus"},
			},
			&platform.AXNode{
				ID: "xp-popup", Role: "listbox", Label: "MenuList", X: 200, Y: 140, W: 120, H: 60, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "xp-opt2", Role: "option", Label: "Choice Two", X: 200, Y: 140, W: 120, H: 24, Checked: -1, Actions: []string{"press"}},
				},
			},
		)
		publishAXNow(w, &platform.AXNode{ID: "root", Role: "window", Label: title, W: 480, H: 360, Checked: -1, Children: children})
	})
	t.Cleanup(func() {
		if w != nil {
			onMain(t, w.Close)
		}
	})
	waitForKeyWindow(t, w)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(axRolesClientFixture{
		PID:           int32(os.Getpid()),
		Title:         title,
		PrimaryHeight: primaryHeight,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestAXRolesARIAClientProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", axRolesClientEnv+"="+string(data))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external native AX client failed: %v\n%s", err, output)
	}
	if bytes.Contains(output, []byte("--- SKIP: TestAXRolesARIAClientProcess")) {
		t.Fatalf("external native AX client skipped (requires AX trust):\n%s", output)
	}
	t.Logf("external native AX client:\n%s", output)
}

func TestAXRolesARIAClientProcess(t *testing.T) {
	raw := os.Getenv(axRolesClientEnv)
	if raw == "" {
		t.Skip("only run by TestGUIAXRolesAndARIACrossProcess")
	}
	var fixture axRolesClientFixture
	if err := json.Unmarshal([]byte(raw), &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.PID != int32(os.Getppid()) {
		t.Fatal("target PID does not match parent")
	}
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	lib, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	var trusted func() bool
	var createApp func(int32) objc.ID
	var copyNames func(objc.ID, *objc.ID) int32
	var copyAttr func(objc.ID, objc.ID, *objc.ID) int32
	var setTimeout func(objc.ID, float32) int32
	var valueGet func(objc.ID, uint32, unsafe.Pointer) bool
	var release func(objc.ID)
	purego.RegisterLibFunc(&trusted, lib, "AXIsProcessTrusted")
	if !trusted() {
		t.Skip("AXIsProcessTrusted returned false")
	}
	purego.RegisterLibFunc(&createApp, lib, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&copyNames, lib, "AXUIElementCopyAttributeNames")
	purego.RegisterLibFunc(&copyAttr, lib, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&setTimeout, lib, "AXUIElementSetMessagingTimeout")
	purego.RegisterLibFunc(&valueGet, lib, "AXValueGetValue")
	purego.RegisterLibFunc(&release, cf, "CFRelease")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")

	var owned []objc.ID
	defer func() {
		for _, v := range owned {
			release(v)
		}
	}()
	app := createApp(fixture.PID)
	defer release(app)
	if status := setTimeout(app, 2); status != 0 {
		t.Fatalf("AXUIElementSetMessagingTimeout: %d", status)
	}
	attr := func(el objc.ID, name string) objc.ID {
		var v objc.ID
		if el != 0 && copyAttr(el, nsString(name), &v) == 0 && v != 0 {
			owned = append(owned, v)
			return v
		}
		return 0
	}
	attrNames := func(el objc.ID) []string {
		var arr objc.ID
		if el == 0 || copyNames(el, &arr) != 0 || arr == 0 {
			return nil
		}
		owned = append(owned, arr)
		return axStringArray(arr)
	}

	var win objc.ID
	deadline := time.Now().Add(4 * time.Second)
	for win == 0 {
		for _, cand := range axArray(attr(app, "AXWindows")) {
			if goString(attr(cand, "AXTitle")) == fixture.Title {
				win = cand
				break
			}
		}
		if win != 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if win == 0 {
		t.Fatalf("AXWindows did not contain %q", fixture.Title)
	}

	byID := map[string]objc.ID{}
	var walk func(objc.ID)
	walk = func(parent objc.ID) {
		for _, child := range axArray(attr(parent, "AXChildren")) {
			if id := goString(attr(child, "AXIdentifier")); id != "" {
				byID[id] = child
			}
			walk(child)
		}
	}
	walk(win)

	// Verify modern protocol attributes remain intact alongside AmbiPlatformAXBase extensions.
	btn := byID["xp-btn"]
	if btn == 0 {
		t.Fatalf("missing xp-btn in cross-process tree (found %d elements)", len(byID))
	}
	btnNames := attrNames(btn)
	t.Logf("xp-btn cross-process attributes: %v", btnNames)
	for _, want := range []string{
		"AXTitle", "AXRole", "AXFrame",
		"AXElementBusy", "AXInvalid", "AXARIALive", "AXARIAAtomic",
		"AXHasPopup", "AXPopupValue", "AXARIAPosInSet", "AXARIASetSize",
	} {
		if !slices.Contains(btnNames, want) {
			t.Errorf("xp-btn missing cross-process attribute %s in %v", want, btnNames)
		}
	}
	if got := goString(attr(btn, "AXTitle")); got != "Submit" {
		t.Errorf("xp-btn AXTitle = %q, want Submit", got)
	}
	if !sendBool(attr(btn, "AXElementBusy"), "boolValue") {
		t.Errorf("xp-btn AXElementBusy != true")
	}
	if got := goString(attr(btn, "AXInvalid")); got != "true" {
		t.Errorf("xp-btn AXInvalid = %q, want true", got)
	}
	if got := goString(attr(btn, "AXARIALive")); got != "polite" {
		t.Errorf("xp-btn AXARIALive = %q, want polite", got)
	}
	if !sendBool(attr(btn, "AXARIAAtomic"), "boolValue") {
		t.Errorf("xp-btn AXARIAAtomic != true")
	}
	if !sendBool(attr(btn, "AXHasPopup"), "boolValue") {
		t.Errorf("xp-btn AXHasPopup != true")
	}
	if got := goString(attr(btn, "AXPopupValue")); got != "menu" {
		t.Errorf("xp-btn AXPopupValue = %q, want menu", got)
	}
	if got := int64(send(attr(btn, "AXARIAPosInSet"), "integerValue")); got != 2 {
		t.Errorf("xp-btn AXARIAPosInSet = %d, want 2", got)
	}
	if got := int64(send(attr(btn, "AXARIASetSize"), "integerValue")); got != 4 {
		t.Errorf("xp-btn AXARIASetSize = %d, want 4", got)
	}

	// Heading, tab, toolbar, columnheader, slider, notes, statictext.
	heading := byID["xp-heading"]
	hNames := attrNames(heading)
	if !slices.Contains(hNames, "AXHeadingLevel") || !slices.Contains(hNames, "AXTitle") {
		t.Errorf("xp-heading missing AXHeadingLevel or AXTitle in %v", hNames)
	}
	if got := int64(send(attr(heading, "AXValue"), "integerValue")); got != 3 {
		t.Errorf("xp-heading AXValue = %d, want 3", got)
	}
	if got := int64(send(attr(heading, "AXHeadingLevel"), "integerValue")); got != 3 {
		t.Errorf("xp-heading AXHeadingLevel = %d, want 3", got)
	}
	if got := goString(attr(byID["xp-tab"], "AXSubrole")); got != "AXTabButton" {
		t.Errorf("xp-tab AXSubrole = %q, want AXTabButton", got)
	}
	if got := int64(send(attr(byID["xp-tab"], "AXValue"), "integerValue")); got != 1 {
		t.Errorf("xp-tab AXValue = %d, want 1", got)
	}
	tabListTabs := axArray(attr(byID["xp-tablist"], "AXTabs"))
	if len(tabListTabs) != 1 || goString(attr(tabListTabs[0], "AXIdentifier")) != "xp-tab" {
		t.Errorf("xp-tablist AXTabs = %v, want [xp-tab]", tabListTabs)
	}
	if got := goString(attr(byID["r-toolbar"], "AXOrientation")); got != "AXHorizontalOrientation" {
		t.Errorf("r-toolbar AXOrientation = %q, want AXHorizontalOrientation", got)
	}
	if got := goString(attr(byID["r-colhdr"], "AXSortDirection")); got != "AXAscendingSortDirection" {
		t.Errorf("r-colhdr AXSortDirection = %q, want AXAscendingSortDirection", got)
	}
	if got := goString(attr(byID["xp-slider"], "AXValueDescription")); got != "5 dB" {
		t.Errorf("xp-slider AXValueDescription = %q, want 5 dB", got)
	}
	notes := byID["xp-notes"]
	notesNames := attrNames(notes)
	if !slices.Contains(notesNames, "AXSelectedTextRange") {
		t.Errorf("xp-notes missing modern AXSelectedTextRange in %v", notesNames)
	}
	if got := goString(attr(notes, "AXDescription")); got != "Notes" {
		t.Errorf("xp-notes AXDescription = %q, want Notes", got)
	}
	if got := goString(attr(byID["xp-static"], "AXValue")); got != "Read once" {
		t.Errorf("xp-static AXValue = %q, want Read once", got)
	}
	if got := goString(attr(byID["xp-static"], "AXDescription")); got != "" {
		t.Errorf("xp-static AXDescription = %q, want empty", got)
	}

	// Spot-check all 28 new roles across IPC.
	for id, want := range map[string][2]string{
		"r-table":         {"AXTable", ""},
		"r-treegrid":      {"AXOutline", ""},
		"r-cell":          {"AXCell", ""},
		"r-colhdr":        {"AXCell", ""},
		"r-toolbar":       {"AXToolbar", ""},
		"r-menubar":       {"AXMenuBar", ""},
		"r-tabpanel":      {"AXGroup", "AXTabPanel"},
		"r-status":        {"AXGroup", "AXApplicationStatus"},
		"r-alert":         {"AXGroup", "AXApplicationAlert"},
		"r-colorwell":     {"AXColorWell", ""},
		"r-datefield":     {"AXDateField", ""},
		"r-timefield":     {"AXTimeField", ""},
		"r-daterange":     {"AXGroup", ""},
		"r-text":          {"AXStaticText", ""},
		"r-document":      {"AXGroup", "AXDocument"},
		"r-article":       {"AXGroup", "AXDocumentArticle"},
		"r-paragraph":     {"AXGroup", ""},
		"r-blockquote":    {"AXGroup", "AXBlockQuote"},
		"r-code":          {"AXGroup", "AXCodeStyleGroup"},
		"r-listitem":      {"AXGroup", ""},
		"r-banner":        {"AXGroup", "AXLandmarkBanner"},
		"r-navigation":    {"AXGroup", "AXLandmarkNavigation"},
		"r-main":          {"AXGroup", "AXLandmarkMain"},
		"r-complementary": {"AXGroup", "AXLandmarkComplementary"},
		"r-contentinfo":   {"AXGroup", "AXLandmarkContentInfo"},
		"r-search":        {"AXGroup", "AXLandmarkSearch"},
		"r-region-named":  {"AXGroup", "AXLandmarkRegion"},
		"r-region-anon":   {"AXGroup", ""},
		"r-form-named":    {"AXGroup", "AXLandmarkForm"},
		"r-form-anon":     {"AXGroup", ""},
	} {
		el := byID[id]
		if el == 0 {
			t.Errorf("missing %s across IPC", id)
			continue
		}
		got := [2]string{goString(attr(el, "AXRole")), goString(attr(el, "AXSubrole"))}
		if got != want {
			t.Errorf("%s IPC role/subrole = %q, want %q", id, got, want)
		}
	}

	// Scroll viewport clipping across IPC.
	const axValueSize = 2
	var offSize, partSize nsSize
	if v := attr(byID["xp-offscreen"], "AXSize"); v == 0 || !valueGet(v, axValueSize, unsafe.Pointer(&offSize)) || offSize.W != 0 || offSize.H != 0 {
		t.Errorf("xp-offscreen IPC AXSize = %+v, want empty", offSize)
	}
	if v := attr(byID["xp-partial"], "AXSize"); v == 0 || !valueGet(v, axValueSize, unsafe.Pointer(&partSize)) || math.Abs(partSize.H-20) > 1 {
		t.Errorf("xp-partial IPC AXSize = %+v, want height ~20", partSize)
	}

	// ActiveDescendantID projected focus and AXFocused flags across IPC.
	focused := attr(app, "AXFocusedUIElement")
	if got := goString(attr(focused, "AXIdentifier")); got != "xp-opt2" {
		t.Errorf("IPC AXFocusedUIElement identifier = %q, want xp-opt2", got)
	}
	if sendBool(attr(byID["xp-trig"], "AXFocused"), "boolValue") {
		t.Errorf("xp-trig IPC AXFocused = true, want false")
	}
	if !sendBool(attr(byID["xp-opt2"], "AXFocused"), "boolValue") {
		t.Errorf("xp-opt2 IPC AXFocused = false, want true")
	}
}
