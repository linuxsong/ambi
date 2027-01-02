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
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

type axValueRecorder struct {
	recorder
	values []string
}

func (r *axValueRecorder) AXSetValue(id, value string) {
	r.mu.Lock()
	r.values = append(r.values, id+"="+value)
	r.mu.Unlock()
}

func (r *axValueRecorder) drainActionsAndValues() (actions, values []string) {
	r.mu.Lock()
	actions = slices.Clone(r.axActions)
	values = slices.Clone(r.values)
	r.axActions = nil
	r.values = nil
	r.mu.Unlock()
	return actions, values
}

func TestGUIAXTablePenetrationAndScroll(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax table", Width: 400, Height: 300, Hidden: true}, &recorder{})

	var notes []string
	onMain(t, func() {
		post := nsAccessibilityPostNotification
		defer func() { nsAccessibilityPostNotification = post }()
		nsAccessibilityPostNotification = func(el, name objc.ID) {
			id := goString(send(el, "accessibilityIdentifier"))
			notes = append(notes, id+":"+goString(name))
			post(el, name)
		}

		hdr := &platform.AXNode{
			ID: "tbl/hdr", Role: "row", X: 0, Y: 0, W: 300, H: 30, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "tbl/h0", Role: "columnheader", Label: "Name", X: 0, Y: 0, W: 150, H: 30, Checked: -1},
				{ID: "tbl/h1", Role: "columnheader", Label: "Size", X: 150, Y: 0, W: 150, H: 30, Checked: -1},
			},
		}
		makeRow := func(id string, idx int, y float32, sel bool) *platform.AXNode {
			return &platform.AXNode{
				ID: id, Role: "row", Index: new(idx), Selected: sel,
				X: 0, Y: y, W: 300, H: 30, Checked: -1,
				Actions: []string{"select", "deselect"},
				Children: []*platform.AXNode{
					{ID: id + "/c0", Role: "cell", Label: id + "-0", X: 0, Y: y, W: 150, H: 30, Checked: -1},
					{ID: id + "/c1", Role: "cell", Label: id + "-1", X: 150, Y: y, W: 150, H: 30, Checked: -1},
				},
			}
		}
		row0 := makeRow("tbl/r0", 0, 0, false)
		row1 := makeRow("tbl/r1", 1, 50, false)
		row2 := makeRow("tbl/r2", 2, 80, true)

		makeTree := func(shiftY float32, rows []*platform.AXNode, listFocused, multi bool, activeDesc string) *platform.AXNode {
			return &platform.AXNode{
				Role: "window", W: 400, H: 300, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "tbl", Role: "table", Label: "Files", X: 0, Y: 0, W: 300, H: 90, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "tbl/hdrwrap", Role: "group", Checked: -1, Children: []*platform.AXNode{hdr, nil}},
							{
								ID: "tbl/scroll", Role: "scrollarea", Scroller: true,
								X: 0, Y: 30, W: 300, H: 60, ShiftY: shiftY, Checked: -1,
								Children: []*platform.AXNode{
									{
										ID: "tbl/list", Role: "list", Count: new(20),
										Focused: listFocused, Multiselectable: multi, ActiveDescendantID: activeDesc,
										Checked: -1, Children: rows,
									},
								},
							},
						},
					},
				},
			}
		}

		// Header row + scroller ShiftY=-40: content viewport y=[70,130].
		// row0 y=[0,30] offscreen; row1 y=[50,80] partial => win y=[30,40]; row2 y=[80,110] visible => win y=[40,70].
		t1 := makeTree(-40, []*platform.AXNode{row0, row1, row2, nil}, true, false, "tbl/r2")
		publishAXNow(w, t1)
		checkAXElements(t, w, t1)

		for _, unwrapped := range []string{"tbl/hdrwrap", "tbl/scroll", "tbl/list"} {
			if w.ax.nodes[axKey{id: unwrapped}] != nil {
				t.Errorf("wrapper %s was not unwrapped", unwrapped)
			}
		}
		tblEl := w.ax.nodes[axKey{id: "tbl"}].el
		hdrEl := w.ax.nodes[axKey{id: "tbl/hdr"}].el
		r0Info := w.ax.nodes[axKey{id: "tbl/r0"}]
		r1Info := w.ax.nodes[axKey{id: "tbl/r1"}]
		r2Info := w.ax.nodes[axKey{id: "tbl/r2"}]
		h0El := w.ax.nodes[axKey{id: "tbl/h0"}].el
		h1El := w.ax.nodes[axKey{id: "tbl/h1"}].el
		r1c1El := w.ax.nodes[axKey{id: "tbl/r1/c1"}].el

		if send(hdrEl, "accessibilityParent") != tblEl || send(r1Info.el, "accessibilityParent") != tblEl {
			t.Errorf("header/data row AXParent does not point directly to AXTable")
		}
		if got := axArray(send(tblEl, "accessibilityRows")); !slices.Equal(got, []objc.ID{hdrEl, r0Info.el, r1Info.el, r2Info.el}) {
			t.Errorf("AXRows mismatch: got %v", got)
		}
		if got := axArray(send(tblEl, "accessibilityVisibleRows")); !slices.Equal(got, []objc.ID{hdrEl, r1Info.el, r2Info.el}) {
			t.Errorf("AXVisibleRows mismatch: got %v", got)
		}
		if got := axArray(send(tblEl, "accessibilitySelectedRows")); !slices.Equal(got, []objc.ID{r2Info.el}) {
			t.Errorf("AXSelectedRows mismatch: got %v", got)
		}
		if got := int(send(tblEl, "accessibilityRowCount")); got != 21 {
			t.Errorf("AXRowCount = %d, want 21 (1 header + 20 list rows)", got)
		}
		if got := int(send(tblEl, "accessibilityColumnCount")); got != 2 {
			t.Errorf("AXColumnCount = %d, want 2", got)
		}
		if got := axArray(send(tblEl, "accessibilityColumnHeaderUIElements")); !slices.Equal(got, []objc.ID{h0El, h1El}) {
			t.Errorf("AXColumnHeaderUIElements mismatch: got %v", got)
		}
		if got := int(send(hdrEl, "accessibilityIndex")); got != 0 {
			t.Errorf("header AXIndex = %d, want 0", got)
		}
		if got := int(send(r0Info.el, "accessibilityIndex")); got != 1 {
			t.Errorf("row0 AXIndex = %d, want 1", got)
		}
		if got := msgRange(h1El, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 0, Length: 1}) {
			t.Errorf("h1 row range = %+v, want {0,1}", got)
		}
		if got := msgRange(h1El, sel("accessibilityColumnIndexRange")); got != (nsRange{Location: 1, Length: 1}) {
			t.Errorf("h1 col range = %+v, want {1,1}", got)
		}
		if got := msgRange(r1c1El, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 2, Length: 1}) {
			t.Errorf("r1c1 row range = %+v, want {2,1}", got)
		}
		if got := msgRange(r1c1El, sel("accessibilityColumnIndexRange")); got != (nsRange{Location: 1, Length: 1}) {
			t.Errorf("r1c1 col range = %+v, want {1,1}", got)
		}
		if r0Info.w != 0 || r0Info.h != 0 {
			t.Errorf("offscreen row0 rect = (%g,%g,%g,%g), want empty", r0Info.x, r0Info.y, r0Info.w, r0Info.h)
		}
		if r1Info.x != 0 || r1Info.y != 30 || r1Info.w != 300 || r1Info.h != 10 {
			t.Errorf("partial row1 rect = (%g,%g,%g,%g), want (0,30,300,10)", r1Info.x, r1Info.y, r1Info.w, r1Info.h)
		}
		if w.axFocused() != r2Info.el {
			t.Errorf("delegated ActiveDescendant focus = %#x, want r2 %#x", w.axFocused(), r2Info.el)
		}
		toScreen := func(x, y float64) nsPoint {
			pt := msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: x, Y: y}, 0)
			return msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), pt)
		}
		if hit := send(w.view, "accessibilityHitTest:", toScreen(200, 35)); hit != r1c1El {
			t.Errorf("hit inside clipped r1c1 = %#x (%q), want r1c1 %#x", hit, goString(send(hit, "accessibilityIdentifier")), r1c1El)
		}

		// Scroll to ShiftY=+30 while reusing the exact same row pointers:
		// content viewport becomes y=[0,60], exposing row0 and row1 while
		// scrolling row2 (y=[80,110]) out of view.
		publishAXNow(w, makeTree(30, []*platform.AXNode{row0, row1, row2}, true, false, "tbl/missing"))
		if got := axArray(send(tblEl, "accessibilityVisibleRows")); !slices.Equal(got, []objc.ID{hdrEl, r0Info.el, r1Info.el}) {
			t.Errorf("scrolled-top AXVisibleRows mismatch: got %v", got)
		}
		if w.axFocused() != tblEl {
			t.Errorf("out-of-subtree ActiveDescendant did not fall back to AXTable")
		}

		// Empty table with focused data list falls back to AXTable.
		publishAXNow(w, makeTree(0, nil, true, false, ""))
		if w.axFocused() != tblEl {
			t.Errorf("empty table focus = %#x, want AXTable %#x", w.axFocused(), tblEl)
		}

		// Single-select data list projects unique selected row; two selected rows
		// or multiselectable fall back to AXTable.
		notes = nil
		publishAXNow(w, makeTree(0, []*platform.AXNode{row0, row1, row2}, true, false, ""))
		if w.axFocused() != w.ax.nodes[axKey{id: "tbl/r2"}].el {
			t.Errorf("single-select projection did not focus unique selected row")
		}
		if !slices.Contains(notes, "tbl:AXSelectedRowsChanged") {
			t.Errorf("expected tbl:AXSelectedRowsChanged, got %v", notes)
		}
		row1Sel := makeRow("tbl/r1", 1, 50, true)
		publishAXNow(w, makeTree(0, []*platform.AXNode{row0, row1Sel, row2}, true, false, ""))
		if w.axFocused() != tblEl {
			t.Errorf("two selected rows did not fall back to AXTable")
		}
		publishAXNow(w, makeTree(0, []*platform.AXNode{row0, row1, row2}, true, true, ""))
		if w.axFocused() != tblEl {
			t.Errorf("multiselectable table with one selected row did not fall back to AXTable")
		}

		// TreeGrid row expand/collapse posts AXRowExpanded/AXRowCollapsed on row;
		// list selection change posts AXSelectedChildrenChanged; tree posts AXSelectedRowsChanged.
		closed, open := false, true
		makeCollections := func(expanded bool, selIdx int) *platform.AXNode {
			return &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "tg", Role: "treegrid", Label: "TG", Checked: -1,
						Children: []*platform.AXNode{
							{ID: "tg/list", Role: "list", Checked: -1, Children: []*platform.AXNode{
								{ID: "tg/r0", Role: "row", Label: "Branch", Expanded: new(expanded), Selected: selIdx == 0, Checked: -1, Actions: []string{"select", "expand", "collapse"}},
							}},
							{ID: "tg/extra", Role: "list", Label: "Secondary", Checked: -1, Children: []*platform.AXNode{
								{ID: "tg/extra/r0", Role: "row", Label: "PlainRow", Expanded: new(expanded), Checked: -1, Actions: []string{"expand", "collapse"}},
							}},
						},
					},
					{
						ID: "tr", Role: "tree", Label: "Tree", Checked: -1,
						Children: []*platform.AXNode{
							{ID: "tr/i0", Role: "treeitem", Label: "Node", Expanded: new(expanded), Selected: selIdx == 0, Checked: -1, Actions: []string{"select", "expand", "collapse"}},
						},
					},
					{
						ID: "ls", Role: "list", Label: "List", Checked: -1,
						Children: []*platform.AXNode{
							{ID: "ls/0", Role: "row", Label: "A", Selected: selIdx == 0, Checked: -1, Actions: []string{"select"}},
							{ID: "ls/1", Role: "row", Label: "B", Selected: selIdx == 1, Checked: -1, Actions: []string{"select"}},
						},
					},
					{
						ID: "empty-tbl", Role: "table", Label: "Empty", Checked: -1,
						Children: []*platform.AXNode{
							{ID: "empty-tbl/state", Role: "group", Label: "Empty state", Checked: -1, Children: []*platform.AXNode{
								{ID: "empty-tbl/msg", Role: "statictext", Label: "No rows", Checked: -1},
							}},
							{ID: "empty-tbl/list2", Role: "list", Label: "First", Checked: -1},
							{ID: "empty-tbl/footer", Role: "group", Label: "Footer", Checked: -1, Children: []*platform.AXNode{
								{ID: "empty-tbl/extra", Role: "list", Label: "Second", Checked: -1, Children: []*platform.AXNode{
									{ID: "empty-tbl/extra/r0", Role: "row", Label: "SecondaryRow", Checked: -1},
								}},
							}},
						},
					},
				},
			}
		}
		notes = nil
		publishAXNow(w, makeCollections(closed, 0))
		if w.ax.nodes[axKey{id: "empty-tbl/state"}] == nil {
			t.Errorf("non-table empty-state group was unexpectedly unwrapped")
		}
		if w.ax.nodes[axKey{id: "empty-tbl/list2"}] != nil {
			t.Errorf("first data list was not unwrapped")
		}
		if w.ax.nodes[axKey{id: "empty-tbl/footer"}] == nil || w.ax.nodes[axKey{id: "empty-tbl/extra"}] == nil {
			t.Errorf("secondary list wrapper group was unexpectedly unwrapped")
		}
		if got := goString(send(w.ax.nodes[axKey{id: "empty-tbl/extra/r0"}].el, "accessibilitySubrole")); got != "" {
			t.Errorf("retained secondary table list row subrole = %q, want empty", got)
		}
		tgExtraRow := w.ax.nodes[axKey{id: "tg/extra/r0"}].el
		if got := goString(send(tgExtraRow, "accessibilitySubrole")); got != "" {
			t.Errorf("retained secondary treegrid list row subrole = %q, want empty", got)
		}
		if tgExtraRow.Class() != clsAXExpandable {
			t.Errorf("retained secondary treegrid list row class = %s, want AmbiPlatformAXExpandable",
				goString(send(objc.ID(tgExtraRow.Class()), "className")))
		}
		notes = nil
		publishAXNow(w, makeCollections(open, 1))
		for _, want := range []string{
			"tg/r0:AXRowExpanded",
			"tr/i0:AXRowExpanded",
			"tg:AXSelectedRowsChanged",
			"tr:AXSelectedRowsChanged",
			"ls:AXSelectedChildrenChanged",
		} {
			if !slices.Contains(notes, want) {
				t.Errorf("expected notification %s, got %v", want, notes)
			}
		}
		notes = nil
		publishAXNow(w, makeCollections(closed, 1))
		for _, want := range []string{"tg/r0:AXRowCollapsed", "tr/i0:AXRowCollapsed"} {
			if !slices.Contains(notes, want) {
				t.Errorf("expected notification %s, got %v", want, notes)
			}
		}

		// Reusing a shared cell pointer in a table row must still refresh
		// AXColumnIndexRange when preceding siblings shift its column index.
		sharedCell := &platform.AXNode{ID: "shift/shared", Role: "cell", Label: "Shared", Checked: -1}
		shiftSep := &platform.AXNode{ID: "shift/sep", Role: "separator", Checked: -1}
		shiftC0 := &platform.AXNode{ID: "shift/c0", Role: "cell", Label: "C0", Checked: -1}
		shiftC0Jump := &platform.AXNode{ID: "shift/c0", Role: "cell", Label: "C0", ColumnIndex: new(3), Checked: -1}
		publishShiftRow := func(kids ...*platform.AXNode) {
			publishAXNow(w, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{{
					ID: "shift-tbl", Role: "table", Checked: -1,
					Children: []*platform.AXNode{{ID: "shift-tbl/r0", Role: "row", Checked: -1, Children: kids}},
				}},
			})
		}
		publishShiftRow(shiftSep, sharedCell)
		sharedEl := w.ax.nodes[axKey{id: "shift/shared"}].el
		if got := msgRange(sharedEl, sel("accessibilityColumnIndexRange")); got != (nsRange{Location: 0, Length: 1}) {
			t.Errorf("initial shared cell col range = %+v, want {0,1}", got)
		}
		publishShiftRow(shiftC0, sharedCell)
		if got := msgRange(sharedEl, sel("accessibilityColumnIndexRange")); got != (nsRange{Location: 1, Length: 1}) {
			t.Errorf("shifted shared cell col range = %+v, want {1,1}", got)
		}
		publishShiftRow(shiftC0Jump, sharedCell)
		if got := msgRange(sharedEl, sel("accessibilityColumnIndexRange")); got != (nsRange{Location: 4, Length: 1}) {
			t.Errorf("explicit-col shifted shared cell col range = %+v, want {4,1}", got)
		}

		// Moving a cell out of a table rebuilds it so stale row/column ranges clear.
		publishAXNow(w, &platform.AXNode{
			Role: "window", Checked: -1,
			Children: []*platform.AXNode{{
				ID: "plain-list", Role: "list", Checked: -1,
				Children: []*platform.AXNode{{ID: "plain-list/r0", Role: "row", Checked: -1, Children: []*platform.AXNode{sharedCell}}},
			}},
		})
		movedCellEl := w.ax.nodes[axKey{id: "shift/shared"}].el
		if movedCellEl == sharedEl {
			t.Errorf("cell moved out of table was not rebuilt")
		}
		if got := msgRange(movedCellEl, sel("accessibilityRowIndexRange")); got != (nsRange{}) {
			t.Errorf("moved cell retained AXRowIndexRange %+v", got)
		}
		if got := msgRange(movedCellEl, sel("accessibilityColumnIndexRange")); got != (nsRange{}) {
			t.Errorf("moved cell retained AXColumnIndexRange %+v", got)
		}

		// Switching treegrid <-> tree (both AXOutline) rebuilds to clear table-only attributes.
		hdrRow := &platform.AXNode{ID: "morph-col/h", Role: "row", Checked: -1, Children: []*platform.AXNode{
			{ID: "morph-col/h0", Role: "columnheader", Label: "Name", Checked: -1},
		}}
		dataRow := &platform.AXNode{ID: "morph-col/r0", Role: "row", Selected: true, Checked: -1}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "morph-col", Role: "treegrid", Checked: -1, Children: []*platform.AXNode{hdrRow, dataRow}},
		}})
		tgEl := w.ax.nodes[axKey{id: "morph-col"}].el
		if len(axArray(send(tgEl, "accessibilityColumnHeaderUIElements"))) != 1 || len(axArray(send(tgEl, "accessibilityRows"))) != 2 {
			t.Errorf("treegrid did not expose headers and rows before morph")
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "morph-col", Role: "tree", Checked: -1, Children: []*platform.AXNode{
				{ID: "morph-col/i0", Role: "treeitem", Selected: true, Checked: -1},
			}},
		}})
		treeEl := w.ax.nodes[axKey{id: "morph-col"}].el
		if treeEl == tgEl {
			t.Errorf("treegrid -> tree morph did not rebuild element")
		}
		if len(axArray(send(treeEl, "accessibilityColumnHeaderUIElements"))) != 0 || len(axArray(send(treeEl, "accessibilityRows"))) != 0 {
			t.Errorf("tree retained table-only attributes after morph")
		}
		// Morph back tree -> treegrid and verify rebuild clears selected children state.
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "morph-col", Role: "treegrid", Checked: -1, Children: []*platform.AXNode{hdrRow}},
		}})
		tgEl2 := w.ax.nodes[axKey{id: "morph-col"}].el
		if tgEl2 == treeEl {
			t.Errorf("tree -> treegrid morph did not rebuild element")
		}
		if len(axArray(send(tgEl2, "accessibilitySelectedChildren"))) != 0 {
			t.Errorf("treegrid retained AXSelectedChildren after morph")
		}
	})
}

func openAXValueWindow(t *testing.T, title string, width, height float32, h platform.Handler) *window {
	t.Helper()
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: title, Width: width, Height: height, Hidden: true}, h)
		if err != nil {
			mainFatalf("NewWindow: %v", err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() {
		if w != nil {
			onMain(t, w.Close)
		}
	})
	return w
}

func TestGUIAXWritableSubclassesAndNoSelfTrigger(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)
	rec := &axValueRecorder{}
	w := openAXValueWindow(t, "ambi ax writable", 400, 400, rec)

	base := objc.GetClass("NSAccessibilityElement")
	hasOwnMethod := func(el objc.ID, selName string) bool {
		s := sel(selName)
		return send(el, "methodForSelector:", s) != send(objc.ID(base), "instanceMethodForSelector:", s)
	}

	closed, open := false, true
	anonText := &platform.AXNode{ID: "", Role: "textfield", Label: "AnonText", Value: "a", Checked: -1, Actions: []string{"focus", "set_value"}}
	anonColor := &platform.AXNode{ID: "", Role: "colorwell", Label: "AnonColor", Value: "#000000", Checked: -1, Actions: []string{"set_value"}}
	tree := &platform.AXNode{
		Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "plain", Role: "group", Label: "Plain", Checked: -1},
			{ID: "btn", Role: "button", Label: "OK", Checked: -1, Actions: []string{"press"}},
			{ID: "sugg", Role: "option", Label: "Hint", HighlightableSuggestion: true, Checked: -1},
			{ID: "opt", Role: "option", Label: "Opt", Selected: false, Checked: -1, Actions: []string{"press", "select", "deselect"}},
			{ID: "opt-on", Role: "option", Label: "OptOn", Selected: true, Checked: -1, Actions: []string{"select"}},
			{ID: "disc", Role: "button", Label: "Details", Expanded: &closed, Checked: -1, Actions: []string{"press", "expand", "collapse"}},
			{ID: "sel-exp", Role: "option", Label: "GroupOpt", Expanded: &closed, Selected: false, Checked: -1, Actions: []string{"select", "deselect", "expand", "collapse"}},
			{ID: "disc-only", Role: "treeitem", Label: "BranchOnly", Expanded: &closed, Checked: -1, Actions: []string{"expand", "collapse"}},
			{ID: "ti", Role: "treeitem", Label: "Branch", Expanded: &closed, Selected: false, Checked: -1, Actions: []string{"select", "deselect", "expand", "collapse"}},
			{ID: "ti-setval", Role: "treeitem", Label: "BranchSetVal", Expanded: &closed, Checked: -1, Actions: []string{"expand", "collapse", "set_value"}},
			{ID: "color", Role: "colorwell", Label: "Tint", Value: "#112233", Checked: -1, Actions: []string{"set_value"}},
			{ID: "combo", Role: "combobox", Label: "City", Value: "A", Expanded: &closed, Checked: -1, Actions: []string{"focus", "expand", "collapse", "set_value"}},
			{ID: "combo-ro", Role: "combobox", Label: "ReadOnlySelect", Value: "A", Checked: -1},
			{ID: "combo-sel", Role: "combobox", Label: "Select", Value: "A", Checked: -1, Actions: []string{"set_value"}},
			{ID: "ed-combo", Role: "combobox", Label: "EditCombo", Editable: true, Value: "A", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "slider", Role: "slider", Label: "Gain", Value: "2", Min: new(0.0), Max: new(10.0), Checked: -1, Actions: []string{"increment", "decrement"}},
			{ID: "slider-val", Role: "slider", Label: "Volume", Value: "3", Min: new(0.0), Max: new(10.0), Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
			{ID: "ro-text", Role: "textfield", Label: "RO", Value: "hi", Checked: -1, Actions: []string{"focus"}},
			{ID: "ro-flag-text", Role: "textfield", Label: "ROFlag", Value: "hi", ReadOnly: true, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "sec-text", Role: "textfield", Label: "Secret", Value: "pw", Secure: true, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "ed-text", Role: "textfield", Label: "ED", Value: "hi", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "setonly-text", Role: "textfield", Label: "SetOnly", Value: "hi", Checked: -1, Actions: []string{"set_value"}},
			{ID: "prog-val", Role: "progressbar", Label: "Prog", Value: "50", Min: new(0.0), Max: new(100.0), Checked: -1, Actions: []string{"set_value"}},
			anonText,
			anonColor,
			{ID: "tog", Role: "checkbox", Label: "Check", Checked: 0, Actions: []string{"toggle", "press"}},
			{ID: "sugg-prio", Role: "option", Label: "Prio", HighlightableSuggestion: true, Checked: -1, Actions: []string{"select", "toggle", "press"}},
		},
	}

	onMain(t, func() {
		publishAXNow(w, tree)
		matrix := []struct {
			key                            axKey
			name                           string
			wantClass                      objc.Class
			sel, exp, disc, val, inc, text bool
		}{
			{axKey{id: "plain"}, "plain", clsAXBase, false, false, false, false, false, false},
			{axKey{id: "btn"}, "btn", clsAXElement, false, false, false, false, false, false},
			{axKey{id: "sugg"}, "sugg", clsAXSelectable, true, false, false, false, false, false},
			{axKey{id: "opt"}, "opt", clsAXSelectable, true, false, false, false, false, false},
			{axKey{id: "disc"}, "disc", clsAXExpandable, false, true, false, false, false, false},
			{axKey{id: "sel-exp"}, "sel-exp", clsAXSelectableExpand, true, true, false, false, false, false},
			{axKey{id: "disc-only"}, "disc-only", clsAXDisclosable, false, false, true, false, false, false},
			{axKey{id: "ti"}, "ti", clsAXSelectableDisclose, true, false, true, false, false, false},
			{axKey{id: "ti-setval"}, "ti-setval", clsAXDisclosable, false, false, true, false, false, false},
			{axKey{id: "color"}, "color", clsAXValue, false, false, false, true, false, false},
			{axKey{id: "combo"}, "combo", clsAXExpandableValue, false, true, false, true, false, false},
			{axKey{id: "combo-ro"}, "combo-ro", clsAXBase, false, false, false, false, false, false},
			{axKey{id: "combo-sel"}, "combo-sel", clsAXValue, false, false, false, true, false, false},
			{axKey{id: "ed-combo"}, "ed-combo", clsAXValue, false, false, false, true, false, false},
			{axKey{id: "slider"}, "slider", clsAXSlider, false, false, false, false, true, false},
			{axKey{id: "slider-val"}, "slider-val", clsAXSliderValue, false, false, false, true, true, false},
			{axKey{id: "ro-text"}, "ro-text", clsAXTextField, false, false, false, false, false, false},
			{axKey{id: "ro-flag-text"}, "ro-flag-text", clsAXTextField, false, false, false, false, false, false},
			{axKey{id: "sec-text"}, "sec-text", clsAXElement, false, false, false, false, false, false},
			{axKey{id: "ed-text"}, "ed-text", clsAXEditableText, false, false, false, true, false, true},
			{axKey{id: "setonly-text"}, "setonly-text", clsAXEditableText, false, false, false, true, false, true},
			{axKey{id: "prog-val"}, "prog-val", clsAXBase, false, false, false, false, false, false},
			{nodeKey(anonText, axKey{}, 23), "anon-text", clsAXTextField, false, false, false, false, false, false},
			{nodeKey(anonColor, axKey{}, 24), "anon-color", clsAXBase, false, false, false, false, false, false},
		}
		for _, tc := range matrix {
			info := w.ax.nodes[tc.key]
			el := info.el
			if el.Class() != tc.wantClass {
				t.Errorf("%s class = %s, want %s", tc.name, goString(send(objc.ID(el.Class()), "className")), goString(send(objc.ID(tc.wantClass), "className")))
			}
			if info.inRegistry {
				if rec, ok := axLookup(el); !ok || rec.hasSetValue != info.classKind.hasSetValue() {
					t.Errorf("%s hasSetValue = %v (ok=%v), want %v", tc.name, rec.hasSetValue, ok, info.classKind.hasSetValue())
				}
			}
			for _, chk := range []struct {
				name string
				want bool
			}{
				{"setAccessibilitySelected:", tc.sel},
				{"setAccessibilityExpanded:", tc.exp},
				{"setAccessibilityDisclosed:", tc.disc},
				{"setAccessibilityValue:", tc.val},
				{"accessibilityPerformIncrement", tc.inc},
				{"setAccessibilitySelectedText:", tc.text},
			} {
				if got := hasOwnMethod(el, chk.name); got != chk.want {
					t.Errorf("%s overrides %s = %v, want %v", tc.name, chk.name, got, chk.want)
				}
			}
		}
		// Publishing updates to Selected/Expanded/Disclosed/Value must go
		// through objc_msgSendSuper2 and emit zero fabricated actions.
		next := slices.Clone(tree.Children)
		replaceNode := func(id string, edit func(*platform.AXNode)) {
			for i, child := range next {
				if child.ID == id {
					cp := *child
					edit(&cp)
					next[i] = &cp
					return
				}
			}
			mainFatalf("missing node %s", id)
		}
		replaceNode("ti", func(n *platform.AXNode) { n.Selected, n.Expanded = true, &open })
		replaceNode("sel-exp", func(n *platform.AXNode) { n.Selected, n.Expanded = true, &open })
		replaceNode("disc", func(n *platform.AXNode) { n.Expanded = &open })
		replaceNode("color", func(n *platform.AXNode) { n.Value = "#445566" })
		replaceNode("slider-val", func(n *platform.AXNode) { n.Value = "5" })
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: next})
	})
	onMain(t, func() {})
	if actions, vals := rec.drainActionsAndValues(); len(actions) != 0 || len(vals) != 0 {
		t.Fatalf("publish fabricated external actions=%v values=%v", actions, vals)
	}

	onMain(t, func() {
		// Restore collapsed/unselected state for external write tests.
		publishAXNow(w, tree)
		// Same-state expand/collapse/select and false highlight are ignored.
		msgSuperNoop := func(id, selName string, arg bool) {
			send(w.ax.nodes[axKey{id: id}].el, selName, arg)
		}
		msgSuperNoop("disc", "setAccessibilityExpanded:", false)
		msgSuperNoop("ti", "setAccessibilityDisclosed:", false)
		msgSuperNoop("opt", "setAccessibilitySelected:", false)
		msgSuperNoop("sugg", "setAccessibilitySelected:", false)

		// Valid external writes.
		msgSuperNoop("disc", "setAccessibilityExpanded:", true)
		msgSuperNoop("ti", "setAccessibilityDisclosed:", true)
		msgSuperNoop("opt", "setAccessibilitySelected:", true)
		msgSuperNoop("sugg", "setAccessibilitySelected:", true)

		colorEl := w.ax.nodes[axKey{id: "color"}].el
		svEl := w.ax.nodes[axKey{id: "slider-val"}].el
		edEl := w.ax.nodes[axKey{id: "ed-text"}].el
		setOnlyEl := w.ax.nodes[axKey{id: "setonly-text"}].el
		edComboEl := w.ax.nodes[axKey{id: "ed-combo"}].el
		comboSelEl := w.ax.nodes[axKey{id: "combo-sel"}].el
		send(colorEl, "setAccessibilityValue:", nsString("#aabbcc"))
		send(colorEl, "setAccessibilityValue:", send(send(send(class("NSAttributedString"), "alloc"), "initWithString:", nsString("#ddeeff")), "autorelease"))
		send(svEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", 7.5))
		send(svEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Copysign(0, -1)))
		send(edEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithInteger:", int64(42)))
		send(edEl, "setAccessibilityValue:", nsString("unfocused-ed"))
		send(setOnlyEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithInteger:", int64(7)))
		send(setOnlyEl, "setAccessibilityValue:", nsString("set-only"))
		send(edComboEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", 3.5))
		send(edComboEl, "setAccessibilityValue:", nsString("Beijing"))
		send(comboSelEl, "setAccessibilityValue:", nsString("OptionB"))
		// Rejected non-finite numbers and non-string/number objects.
		send(svEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.NaN()))
		send(svEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Inf(1)))
		send(svEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Inf(-1)))
		send(colorEl, "setAccessibilityValue:", send(class("NSArray"), "array"))

		// AXPress precedence: highlight_suggestion > select/deselect > toggle > press.
		if !sendBool(w.ax.nodes[axKey{id: "sugg-prio"}].el, "accessibilityPerformPress") {
			t.Errorf("sugg-prio AXPress returned false")
		}
		if !sendBool(w.ax.nodes[axKey{id: "opt"}].el, "accessibilityPerformPress") {
			t.Errorf("opt AXPress returned false")
		}
		if sendBool(w.ax.nodes[axKey{id: "opt-on"}].el, "accessibilityPerformPress") {
			t.Errorf("selected opt without deselect should reject AXPress")
		}
		if !sendBool(w.ax.nodes[axKey{id: "tog"}].el, "accessibilityPerformPress") {
			t.Errorf("tog AXPress returned false")
		}
		if !sendBool(w.ax.nodes[axKey{id: "btn"}].el, "accessibilityPerformPress") {
			t.Errorf("btn AXPress returned false")
		}
		// Non-NSArray passed to setAccessibilitySelectedTextRanges: must not crash.
		send(edEl, "setAccessibilitySelectedTextRanges:", send(class("NSNumber"), "numberWithInteger:", int64(1)))
		send(edEl, "setAccessibilitySelectedTextRanges:", nsString("not-an-array"))
	})
	onMain(t, func() {})
	actions, vals := rec.drainActionsAndValues()
	wantActions := []string{
		"disc:expand",
		"ti:expand",
		"opt:select",
		"sugg:highlight_suggestion",
		"sugg-prio:highlight_suggestion",
		"opt:select",
		"tog:toggle",
		"btn:press",
	}
	wantVals := []string{
		"color=#aabbcc",
		"color=#ddeeff",
		"slider-val=7.5",
		"slider-val=0",
		"ed-text=unfocused-ed",
		"setonly-text=set-only",
		"ed-combo=Beijing",
		"combo-sel=OptionB",
	}
	if !slices.Equal(actions, wantActions) {
		t.Errorf("actions = %v, want %v", actions, wantActions)
	}
	if !slices.Equal(vals, wantVals) {
		t.Errorf("values = %v, want %v", vals, wantVals)
	}

	// Non-selected state flip for already selected deselectable row.
	onMain(t, func() {
		optOn := &platform.AXNode{ID: "opt", Role: "option", Label: "Opt", Selected: true, Checked: -1, Actions: []string{"press", "select", "deselect"}}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{optOn}})
		send(w.ax.nodes[axKey{id: "opt"}].el, "setAccessibilitySelected:", false)
	})
	onMain(t, func() {})
	if actions, _ := rec.drainActionsAndValues(); !slices.Equal(actions, []string{"opt:deselect"}) {
		t.Errorf("deselect action = %v, want [opt:deselect]", actions)
	}
}

func TestGUIAXActionTOCTOURevalidation(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)
	rec := &axValueRecorder{}
	w := openAXValueWindow(t, "ambi ax toctou", 320, 240, rec)

	closed, open := false, true
	baseBtn := func(disabled bool, actions []string, role string) *platform.AXNode {
		return &platform.AXNode{ID: "b", Role: role, Label: "Go", Disabled: disabled, Checked: -1, Actions: actions}
	}

	cases := []struct {
		name   string
		setup  func() objc.ID
		mutate func()
		fire   func(objc.ID)
		want   []string
	}{
		{
			name: "disabled_staged",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press"}, "button")}})
				return w.ax.nodes[axKey{id: "b"}].el
			},
			mutate: func() {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(true, []string{"press"}, "button")}})
			},
			fire: func(el objc.ID) { sendBool(el, "accessibilityPerformPress") },
		},
		{
			name: "role_changed",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press"}, "button")}})
				return w.ax.nodes[axKey{id: "b"}].el
			},
			mutate: func() {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press"}, "group")}})
			},
			fire: func(el objc.ID) { sendBool(el, "accessibilityPerformPress") },
		},
		{
			name: "actions_changed",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press", "focus"}, "button")}})
				return w.ax.nodes[axKey{id: "b"}].el
			},
			mutate: func() {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"focus"}, "button")}})
			},
			fire: func(el objc.ID) { sendBool(el, "accessibilityPerformPress") },
		},
		{
			name: "removed_node",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press"}, "button")}})
				return w.ax.nodes[axKey{id: "b"}].el
			},
			mutate: func() { publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1}) },
			fire:   func(el objc.ID) { sendBool(el, "accessibilityPerformPress") },
		},
		{
			name: "recreated_same_id_after_remove",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press"}, "button")}})
				return w.ax.nodes[axKey{id: "b"}].el
			},
			mutate: func() {
				// Separate publishes allow the allocator to reuse the freed ObjC
				// pointer; monotonic elemID must still reject the stale action.
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1})
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{baseBtn(false, []string{"press"}, "button")}})
			},
			fire: func(el objc.ID) { sendBool(el, "accessibilityPerformPress") },
		},
		{
			name: "expand_already_flipped_staged",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{{ID: "d", Role: "button", Expanded: &closed, Checked: -1, Actions: []string{"expand", "collapse"}}}})
				return w.ax.nodes[axKey{id: "d"}].el
			},
			mutate: func() {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{{ID: "d", Role: "button", Expanded: &open, Checked: -1, Actions: []string{"expand", "collapse"}}}})
			},
			fire: func(el objc.ID) { send(el, "setAccessibilityExpanded:", true) },
		},
		{
			name: "live_select_survives_selection_change",
			setup: func() objc.ID {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{{ID: "s", Role: "option", Selected: false, Checked: -1, Actions: []string{"select", "deselect"}}}})
				return w.ax.nodes[axKey{id: "s"}].el
			},
			mutate: func() {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{{ID: "s", Role: "option", Selected: true, Checked: -1, Actions: []string{"select", "deselect"}}}})
			},
			fire: func(el objc.ID) { send(el, "setAccessibilitySelected:", true) },
			want: []string{"s:select"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			onMain(t, func() {
				el := tc.setup()
				tc.fire(el)
				tc.mutate()
			})
			onMain(t, func() {})
			actions, _ := rec.drainActionsAndValues()
			if !slices.Equal(actions, tc.want) {
				t.Errorf("%s: got actions %v, want %v", tc.name, actions, tc.want)
			}
		})
	}
}

const axTableWriteClientEnv = "AMBI_NATIVE_AX_TABLE_WRITE_FIXTURE"

type axTableWriteFixture struct {
	PID   int32
	Title string
}

func TestGUIAXTableWriteWebViewCrossProcess(t *testing.T) {
	useDefaultAccessibility(t)
	requireVisibleGUI(t)
	title := "Native AX Table Write WebView"
	rec := &axValueRecorder{}
	var w *window
	var notes []string
	var webView objc.ID

	closed, open := false, true
	makeTree := func(tgExpanded bool, row1Selected bool) *platform.AXNode {
		return &platform.AXNode{
			ID: "root", Role: "window", Label: title, W: 520, H: 420, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "btn-a", Role: "button", Label: "ButtonA", X: 10, Y: 10, W: 80, H: 24, Checked: -1, Actions: []string{"press"}},
				{ID: "web", Role: "webview", X: 100, Y: 10, W: 160, H: 40, Checked: -1},
				{ID: "btn-b", Role: "button", Label: "ButtonB", X: 270, Y: 10, W: 80, H: 24, Checked: -1, Actions: []string{"press"}},
				{
					ID: "xp-tbl", Role: "table", Label: "Items", X: 10, Y: 60, W: 300, H: 90, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "xp-tbl/hdr", Role: "row", X: 10, Y: 60, W: 300, H: 30, Checked: -1,
							Children: []*platform.AXNode{
								{ID: "xp-tbl/h0", Role: "columnheader", Label: "Title", X: 10, Y: 60, W: 150, H: 30, Checked: -1},
								{ID: "xp-tbl/h1", Role: "columnheader", Label: "Count", X: 160, Y: 60, W: 150, H: 30, Checked: -1},
							},
						},
						{
							ID: "xp-tbl/scroll", Role: "scrollarea", Scroller: true, X: 10, Y: 90, W: 300, H: 60, ShiftY: -40, Checked: -1,
							Children: []*platform.AXNode{
								{
									ID: "xp-tbl/list", Role: "list", Count: new(10), Checked: -1,
									Children: []*platform.AXNode{
										{
											ID: "xp-tbl/r0", Role: "row", Index: new(0), Selected: !row1Selected, X: 10, Y: 0, W: 300, H: 30, Checked: -1,
											Actions: []string{"select", "deselect"},
											Children: []*platform.AXNode{
												{ID: "xp-tbl/r0/c0", Role: "cell", Label: "Off", X: 10, Y: 0, W: 150, H: 30, Checked: -1},
												{ID: "xp-tbl/r0/c1", Role: "cell", Label: "0", X: 160, Y: 0, W: 150, H: 30, Checked: -1},
											},
										},
										{
											ID: "xp-tbl/r1", Role: "row", Index: new(1), Selected: row1Selected, X: 10, Y: 130, W: 300, H: 30, Checked: -1,
											Actions: []string{"select", "deselect"},
											Children: []*platform.AXNode{
												{ID: "xp-tbl/r1/c0", Role: "cell", Label: "Vis", X: 10, Y: 130, W: 150, H: 30, Checked: -1},
												{ID: "xp-tbl/r1/c1", Role: "cell", Label: "1", X: 160, Y: 130, W: 150, H: 30, Checked: -1},
											},
										},
									},
								},
							},
						},
					},
				},
				{
					ID: "xp-tg", Role: "treegrid", Label: "Hierarchy", X: 10, Y: 170, W: 300, H: 90, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "xp-tg/list", Role: "list", Checked: -1,
							Children: []*platform.AXNode{
								{
									ID: "xp-tg/branch", Role: "row", Level: 2, Expanded: new(tgExpanded), Selected: false,
									X: 10, Y: 170, W: 300, H: 30, Checked: -1,
									Actions: []string{"select", "deselect", "expand", "collapse"},
									Children: []*platform.AXNode{
										{ID: "xp-tg/branch/c0", Role: "cell", Label: "Folder", X: 10, Y: 170, W: 300, H: 30, Checked: -1},
									},
								},
							},
						},
					},
				},
				{ID: "xp-val", Role: "slider", Label: "Level", Value: "2", Min: new(0.0), Max: new(10.0), X: 10, Y: 280, W: 160, H: 20, Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
				{ID: "xp-combo", Role: "combobox", Label: "Mode", Value: "Auto", Expanded: &closed, X: 10, Y: 340, W: 140, H: 24, Checked: -1, Actions: []string{"focus", "expand", "collapse", "set_value"}},
				{ID: "xp-ro", Role: "button", Label: "ReadOnlyBtn", X: 10, Y: 310, W: 120, H: 24, Checked: -1, Actions: []string{"press"}},
			},
		}
	}

	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: title, Width: 520, Height: 420}, rec)
		if err != nil {
			mainFatalf("NewWindow: %v", err)
		}
		w = pw.(*window)
		if w.accessKit != nil {
			mainFatalf("expected native NSAccessibility backend")
		}
		spec := platform.HostSpec{
			ID: "web", Kind: platform.HostWebView, Mode: platform.HostLive,
			Rect:   platform.Rect{X: 100, Y: 10, W: 160, H: 40},
			Clip:   platform.Rect{X: 100, Y: 10, W: 160, H: 40},
			Config: platform.WebViewConfig{Ephemeral: true},
		}
		w.SyncHosts([]platform.HostSpec{spec})
		if h := w.webHosts["web"]; h != nil {
			webView = h.view
		}
		publishAXNow(w, makeTree(closed, false))
		if webView == 0 {
			mainFatalf("WKWebView was not created")
		}
		// Check in-process sibling slot order immediately.
		kids := axArray(send(w.view, "accessibilityChildren"))
		if len(kids) < 3 || goString(send(kids[0], "accessibilityTitle")) != "ButtonA" ||
			kids[1] != webView || goString(send(kids[2], "accessibilityTitle")) != "ButtonB" {
			t.Errorf("in-process WebView sibling order mismatch: kids=%v web=%#x", kids, webView)
		}
	})
	t.Cleanup(func() {
		if w != nil {
			onMain(t, w.Close)
		}
	})
	waitForKeyWindow(t, w)

	var restorePost func()
	onMain(t, func() {
		post := nsAccessibilityPostNotification
		restorePost = func() { nsAccessibilityPostNotification = post }
		nsAccessibilityPostNotification = func(el, name objc.ID) {
			id := goString(send(el, "accessibilityIdentifier"))
			notes = append(notes, id+":"+goString(name))
			post(el, name)
		}
	})
	defer onMain(t, func() {
		if restorePost != nil {
			restorePost()
		}
	})

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(axTableWriteFixture{PID: int32(os.Getpid()), Title: title})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestAXTableWriteWebViewClientProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", axTableWriteClientEnv+"="+string(data))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external table/write AX client failed: %v\n%s", err, output)
	}
	if bytes.Contains(output, []byte("--- SKIP: TestAXTableWriteWebViewClientProcess")) {
		t.Fatalf("external table/write AX client skipped (requires AX trust):\n%s", output)
	}
	t.Logf("external table/write AX client:\n%s", output)

	waitFor(t, "external write actions and value", 3*time.Second, func() (done bool) {
		rec.mu.Lock()
		done = slices.Contains(rec.axActions, "xp-tbl/r1:select") &&
			slices.Contains(rec.axActions, "xp-tg/branch:expand") &&
			slices.Contains(rec.values, "xp-val=7.5")
		rec.mu.Unlock()
		return done
	})
	actions, vals := rec.drainActionsAndValues()
	if !slices.Equal(vals, []string{"xp-val=7.5"}) {
		t.Errorf("external AXSetValue delivered %v, want [xp-val=7.5]", vals)
	}
	if !slices.Contains(actions, "xp-tbl/r1:select") || !slices.Contains(actions, "xp-tg/branch:expand") {
		t.Errorf("external write actions = %v", actions)
	}
	onMain(t, func() {
		publishAXNow(w, makeTree(open, true))
	})
	onMain(t, func() {
		if !slices.Contains(notes, "xp-tbl:AXSelectedRowsChanged") || !slices.Contains(notes, "xp-tg/branch:AXRowExpanded") {
			t.Errorf("expected table/outline notifications, got %v", notes)
		}
	})
}

func TestAXTableWriteWebViewClientProcess(t *testing.T) {
	raw := os.Getenv(axTableWriteClientEnv)
	if raw == "" {
		t.Skip("only run by TestGUIAXTableWriteWebViewCrossProcess")
	}
	var fixture axTableWriteFixture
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
	var copyAttr func(objc.ID, objc.ID, *objc.ID) int32
	var isSettable func(objc.ID, objc.ID, *uint8) int32
	var setAttr func(objc.ID, objc.ID, objc.ID) int32
	var setTimeout func(objc.ID, float32) int32
	var valueGet func(objc.ID, uint32, unsafe.Pointer) bool
	var release func(objc.ID)
	purego.RegisterLibFunc(&trusted, lib, "AXIsProcessTrusted")
	if !trusted() {
		t.Skip("AXIsProcessTrusted returned false")
	}
	purego.RegisterLibFunc(&createApp, lib, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&copyAttr, lib, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&isSettable, lib, "AXUIElementIsAttributeSettable")
	purego.RegisterLibFunc(&setAttr, lib, "AXUIElementSetAttributeValue")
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
	settable := func(el objc.ID, name string) bool {
		var yes uint8
		return el != 0 && isSettable(el, nsString(name), &yes) == 0 && yes != 0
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

	// Verify WKWebView sibling order [ButtonA, WKWebView, ButtonB] under content view.
	var contentGroup objc.ID
	for _, ch := range axArray(attr(win, "AXChildren")) {
		if goString(attr(ch, "AXRole")) == "AXGroup" {
			contentGroup = ch
			break
		}
	}
	if contentGroup == 0 {
		t.Fatalf("missing content AXGroup under window")
	}
	topKids := axArray(attr(contentGroup, "AXChildren"))
	if len(topKids) < 3 {
		t.Errorf("IPC WebView sibling order mismatch: got len=%d, want >= 3", len(topKids))
	} else if goString(attr(topKids[0], "AXIdentifier")) != "btn-a" ||
		goString(attr(topKids[1], "AXIdentifier")) == "btn-a" ||
		goString(attr(topKids[1], "AXIdentifier")) == "btn-b" ||
		goString(attr(topKids[2], "AXIdentifier")) != "btn-b" {
		t.Errorf("IPC WebView sibling order mismatch: got len=%d roles=[%s,%s,%s]",
			len(topKids),
			goString(attr(topKids[0], "AXRole")),
			goString(attr(topKids[1], "AXRole")),
			goString(attr(topKids[2], "AXRole")))
	}

	// Verify AXTable structure across IPC.
	tbl := byID["xp-tbl"]
	if tbl == 0 || goString(attr(tbl, "AXRole")) != "AXTable" {
		t.Fatalf("xp-tbl missing or wrong role")
	}
	if got := int64(send(attr(tbl, "AXRowCount"), "integerValue")); got != 11 {
		t.Errorf("xp-tbl AXRowCount = %d, want 11", got)
	}
	if got := int64(send(attr(tbl, "AXColumnCount"), "integerValue")); got != 2 {
		t.Errorf("xp-tbl AXColumnCount = %d, want 2", got)
	}
	if got := len(axArray(attr(tbl, "AXRows"))); got != 3 {
		t.Errorf("xp-tbl AXRows count = %d, want 3", got)
	}
	if got := len(axArray(attr(tbl, "AXVisibleRows"))); got != 2 {
		t.Errorf("xp-tbl AXVisibleRows count = %d, want 2", got)
	}
	if selRows := axArray(attr(tbl, "AXSelectedRows")); len(selRows) != 1 || goString(attr(selRows[0], "AXIdentifier")) != "xp-tbl/r0" {
		t.Errorf("xp-tbl AXSelectedRows = %v, want [xp-tbl/r0]", selRows)
	}
	if got := len(axArray(attr(tbl, "AXColumnHeaderUIElements"))); got != 2 {
		t.Errorf("xp-tbl AXColumnHeaderUIElements count = %d, want 2", got)
	}
	const axValueRange = 4
	var rRange, cRange nsRange
	if v := attr(byID["xp-tbl/r1/c1"], "AXRowIndexRange"); v == 0 || !valueGet(v, axValueRange, unsafe.Pointer(&rRange)) || rRange != (nsRange{Location: 2, Length: 1}) {
		t.Errorf("xp-tbl/r1/c1 AXRowIndexRange = %+v, want {2,1}", rRange)
	}
	if v := attr(byID["xp-tbl/r1/c1"], "AXColumnIndexRange"); v == 0 || !valueGet(v, axValueRange, unsafe.Pointer(&cRange)) || cRange != (nsRange{Location: 1, Length: 1}) {
		t.Errorf("xp-tbl/r1/c1 AXColumnIndexRange = %+v, want {1,1}", cRange)
	}

	// Verify TreeGrid and settability positive/negative controls.
	tg := byID["xp-tg"]
	branch := byID["xp-tg/branch"]
	r1 := byID["xp-tbl/r1"]
	valEl := byID["xp-val"]
	comboEl := byID["xp-combo"]
	roEl := byID["xp-ro"]
	if goString(attr(tg, "AXRole")) != "AXOutline" || goString(attr(branch, "AXSubrole")) != "AXOutlineRow" {
		t.Errorf("xp-tg/branch role/subrole mismatch")
	}
	if got := int64(send(attr(branch, "AXDisclosureLevel"), "integerValue")); got != 1 {
		t.Errorf("xp-tg/branch AXDisclosureLevel = %d, want 1", got)
	}
	if !settable(r1, "AXSelected") || !settable(branch, "AXDisclosing") || !settable(valEl, "AXValue") ||
		!settable(comboEl, "AXExpanded") || !settable(comboEl, "AXValue") {
		t.Errorf("expected writable attributes to be settable: sel=%v disc=%v val=%v comboExp=%v comboVal=%v",
			settable(r1, "AXSelected"), settable(branch, "AXDisclosing"), settable(valEl, "AXValue"),
			settable(comboEl, "AXExpanded"), settable(comboEl, "AXValue"))
	}
	if settable(branch, "AXExpanded") || settable(comboEl, "AXDisclosing") ||
		settable(roEl, "AXSelected") || settable(roEl, "AXExpanded") || settable(roEl, "AXDisclosing") || settable(roEl, "AXValue") {
		t.Errorf("unexpected writable attributes on non-matching classes")
	}
	if status := setAttr(r1, nsString("AXSelected"), send(class("NSNumber"), "numberWithBool:", true)); status != 0 {
		t.Errorf("AXSetAttributeValue AXSelected: %d", status)
	}
	if status := setAttr(branch, nsString("AXDisclosing"), send(class("NSNumber"), "numberWithBool:", true)); status != 0 {
		t.Errorf("AXSetAttributeValue AXDisclosing: %d", status)
	}
	_ = setAttr(valEl, nsString("AXValue"), send(class("NSNumber"), "numberWithDouble:", math.NaN()))
	_ = setAttr(valEl, nsString("AXValue"), send(class("NSNumber"), "numberWithDouble:", math.Inf(1)))
	if status := setAttr(valEl, nsString("AXValue"), send(class("NSNumber"), "numberWithDouble:", 7.5)); status != 0 {
		t.Errorf("AXSetAttributeValue AXValue: %d", status)
	}
}

type d4640BaseHandler struct {
	darwinLifecycleStubHandler
	doc      *fakeDoc
	values   []string
	replaces []string
}

func (h *d4640BaseHandler) AXSetValue(id, value string) {
	h.values = append(h.values, id+"="+value)
}

func (h *d4640BaseHandler) Preedit(e platform.PreeditEvent) {
	if h.doc != nil {
		h.doc.preedit, h.doc.preeditCaret = e.Text, e.SelEnd
	}
}

func (h *d4640BaseHandler) IMECommit(e platform.IMECommitEvent) {
	if h.doc != nil {
		h.doc.preedit, h.doc.preeditCaret = "", 0
		if e.HasReplaceRange {
			h.doc.replace(e.ReplaceStart, e.ReplaceEnd, e.Text)
		} else if e.Text != "" {
			h.doc.insert(e.Text)
		}
		if e.HasNextPreedit {
			h.doc.preedit, h.doc.preeditCaret = e.NextPreedit.Text, e.NextPreedit.SelEnd
		}
	}
}

func (h *d4640BaseHandler) Text(text string) {
	if h.doc != nil {
		h.doc.insert(text)
	}
}

func (h *d4640BaseHandler) SelectText(start, end int) {
	if h.doc != nil {
		h.doc.caret, h.doc.selected = end, end-start
	}
}

func (h *d4640BaseHandler) ReplaceText(start, end int, text string) {
	h.replaces = append(h.replaces, text)
	if h.doc != nil {
		h.doc.replace(start, end, text)
	}
}

func (h *d4640BaseHandler) TextState() (platform.TextState, bool) {
	if h.doc == nil {
		return platform.TextState{}, false
	}
	return h.doc.state(), true
}

func (h *d4640BaseHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	if session == 0 {
		return platform.TextState{}, false
	}
	return h.TextState()
}

func (h *d4640BaseHandler) TextRectFor(session uint64, start, end int) (float32, float32, float32, float32, bool) {
	if session == 0 || h.doc == nil {
		return 0, 0, 0, 0, false
	}
	return h.doc.rect(start, end)
}

func (h *d4640BaseHandler) TextIndexAtFor(session uint64, x, y float32) int {
	if session == 0 || h.doc == nil {
		return -1
	}
	return h.doc.indexAt(x, y)
}

func (h *d4640BaseHandler) drain() (values, replaces []string) {
	values, replaces = slices.Clone(h.values), slices.Clone(h.replaces)
	h.values, h.replaces = nil, nil
	return values, replaces
}

type d4640FocusHandler struct {
	d4640BaseHandler
	focusedID string
	onFocus   func(targetID string)
	onState   func()
}

func newD4640FocusHandler(doc *fakeDoc, focusedID string) *d4640FocusHandler {
	h := &d4640FocusHandler{focusedID: focusedID}
	h.doc = doc
	return h
}

func (h *d4640FocusHandler) TextInputFocused(id string) bool {
	if h.onFocus != nil {
		h.onFocus(id)
	}
	return h.focusedID == id
}

func (h *d4640FocusHandler) TextState() (platform.TextState, bool) {
	if h.onState != nil {
		h.onState()
	}
	return h.d4640BaseHandler.TextState()
}

type d4640NoAXValueHandler struct {
	darwinLifecycleStubHandler
	focusCalls int
	stateCalls int
}

func (h *d4640NoAXValueHandler) TextInputFocused(string) bool {
	h.focusCalls++
	return true
}

func (h *d4640NoAXValueHandler) TextState() (platform.TextState, bool) {
	h.stateCalls++
	return platform.TextState{Text: "ab", MarkStart: 0, MarkEnd: 2}, true
}

func newD4640HeadlessWindow(t *testing.T, h platform.Handler) (*app, *window, func()) {
	t.Helper()
	var nsApp, nsWin, view objc.ID
	rect := nsRect{Size: nsSize{W: 320, H: 240}}
	withPool(func() {
		nsApp = send(class("NSApplication"), "sharedApplication")
		nsWin = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
			rect, uint64(styleTitled), uint64(backingBuffered), false)
		send(nsWin, "setReleasedWhenClosed:", false)
		view = send(send(objc.ID(clsView), "alloc"), "initWithFrame:", rect)
		send(nsWin, "setContentView:", view)
		send(nsWin, "makeFirstResponder:", view)
	})
	a := &app{nsApp: nsApp}
	w := &window{
		app:           a,
		h:             h,
		nsWindow:      nsWin,
		view:          view,
		hidden:        true,
		ready:         true,
		scale:         1,
		focusReported: true,
	}
	viewWindows[view] = w
	cleanup := func() {
		a.running = false
		if w.destroyed {
			return
		}
		w.closed = true
		w.clearAX()
		delete(viewWindows, view)
		withPool(func() {
			send(nsWin, "setContentView:", objc.ID(0))
			send(view, "release")
			send(nsWin, "release")
		})
		w.view, w.nsWindow = 0, 0
	}
	return a, w, cleanup
}

func drainAppQueue(a *app) {
	for {
		a.mu.Lock()
		if len(a.queue) == 0 {
			a.mu.Unlock()
			return
		}
		batch := a.queue
		a.queue = nil
		a.mu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

func buildDeepAXChain(depth int, leafID string) *platform.AXNode {
	root := &platform.AXNode{ID: "d1", Role: "group", Checked: -1}
	cur := root
	for i := 2; i <= depth; i++ {
		id := ""
		if i == depth {
			id = leafID
		}
		next := &platform.AXNode{ID: id, Role: "textfield", Checked: -1, Actions: []string{"focus", "set_value"}}
		cur.Children = []*platform.AXNode{next}
		cur = next
	}
	return root
}

func TestAXSetValueD4640MatrixAndReentrancy(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}

	closed := false
	// Direct findAXNodeByID edge cases (nil/empty, nil child, depth 512 vs 513).
	if findAXNodeByID(nil, "x") != nil || findAXNodeByID(&platform.AXNode{ID: "x"}, "") != nil {
		t.Fatalf("findAXNodeByID accepted nil root or empty id")
	}
	withNilChild := &platform.AXNode{ID: "root", Children: []*platform.AXNode{nil, {ID: "ok"}}}
	if findAXNodeByID(withNilChild, "ok") == nil {
		t.Fatalf("findAXNodeByID skipped valid sibling after nil child")
	}
	if findAXNodeByID(buildDeepAXChain(512, "leaf"), "leaf") == nil {
		t.Fatalf("findAXNodeByID rejected 512-level tree")
	}
	if findAXNodeByID(buildDeepAXChain(513, "leaf"), "leaf") != nil {
		t.Fatalf("findAXNodeByID accepted 513-level tree")
	}

	// T1 & T2: unfocused text-like controls accept strings & reject NSNumber; focused non-composing succeeds.
	t.Run("T1_T2_TextLikeAndFocused", func(t *testing.T) {
		onAnyMain(t, func() {
			h := &d4640BaseHandler{doc: &fakeDoc{text: "orig", caret: 4}}
			a, w, cleanup := newD4640HeadlessWindow(t, h)
			defer cleanup()
			tree := &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Value: "a", Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "ta", Role: "textfield", Multiline: true, Value: "b", Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "sb", Role: "searchbox", Value: "c", Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "so", Role: "textfield", Value: "d", Checked: -1, Actions: []string{"set_value"}},
					{ID: "ec", Role: "combobox", Editable: true, Value: "e", Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "fc", Role: "textfield", Value: "f", Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				},
			}
			publishAXNow(w, tree)
			for _, id := range []string{"tf", "ta", "sb", "so", "ec"} {
				el := w.ax.nodes[axKey{id: id}].el
				send(el, "setAccessibilityValue:", send(class("NSNumber"), "numberWithInteger:", int64(9)))
				send(el, "setAccessibilityValue:", nsString("val-"+id))
			}
			send(w.ax.nodes[axKey{id: "fc"}].el, "setAccessibilityValue:", nsString("val-fc"))
			drainAppQueue(a)
			vals, reps := h.drain()
			want := []string{"tf=val-tf", "ta=val-ta", "sb=val-sb", "so=val-so", "ec=val-ec", "fc=val-fc"}
			if !slices.Equal(vals, want) || len(reps) != 0 {
				t.Errorf("T1/T2 values=%v replaces=%v, want %v / []", vals, reps, want)
				return
			}
		})
	})

	// T3: same-target native imeSetMarkedText blocks write; unmarkText unlocks write.
	t.Run("T3_NativeIMEComposition", func(t *testing.T) {
		onAnyMain(t, func() {
			h := &d4640BaseHandler{doc: &fakeDoc{text: "ab", caret: 2}}
			a, w, cleanup := newD4640HeadlessWindow(t, h)
			defer cleanup()
			publishAXNow(w, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Value: "ab", Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				},
			})
			w.ime.drawn, w.ime.id, w.ime.session = true, "tf", 1
			w.imeSetMarkedText("ni", nsRange{Location: 2}, noRange)
			if st, ok := h.TextState(); !ok || st.MarkStart < 0 {
				t.Errorf("expected active composition, got %+v ok=%v", st, ok)
				return
			}
			el := w.ax.nodes[axKey{id: "tf"}].el
			send(el, "setAccessibilityValue:", nsString("blocked"))
			drainAppQueue(a)
			if vals, _ := h.drain(); len(vals) != 0 {
				t.Errorf("write during native IME composition delivered %v", vals)
				return
			}
			send(w.view, "unmarkText")
			if st, ok := h.TextState(); !ok || st.MarkStart >= 0 {
				t.Errorf("expected composition cleared after unmarkText, got %+v", st)
				return
			}
			send(el, "setAccessibilityValue:", nsString("after-unmark"))
			drainAppQueue(a)
			if vals, _ := h.drain(); !slices.Equal(vals, []string{"tf=after-unmark"}) {
				t.Errorf("write after unmarkText delivered %v, want [tf=after-unmark]", vals)
				return
			}
		})
	})

	// T4: both TextInputFocusHandler (incl. ActiveDescendantID) and !w.ime.drawn && liveNode.Focused guard composition.
	t.Run("T4_DualPathCompositionGuard", func(t *testing.T) {
		onAnyMain(t, func() {
			// Path A: TextInputFocusHandler authoritative (even when !w.ime.drawn and node not directly Focused).
			fh := newD4640FocusHandler(&fakeDoc{text: "x", caret: 1, preedit: "ka", preeditCaret: 2}, "combo-ad")
			a, w, cleanup := newD4640HeadlessWindow(t, fh)
			defer cleanup()
			publishAXNow(w, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{{
					ID: "list", Role: "listbox", Focused: true, ActiveDescendantID: "combo-ad", Checked: -1,
					Children: []*platform.AXNode{
						{ID: "combo-ad", Role: "combobox", Editable: true, Value: "x", Checked: -1, Actions: []string{"focus", "set_value"}},
					},
				}},
			})
			send(w.ax.nodes[axKey{id: "combo-ad"}].el, "setAccessibilityValue:", nsString("blocked-ad"))
			drainAppQueue(a)
			if vals, _ := fh.drain(); len(vals) != 0 {
				t.Errorf("ActiveDescendant composition write delivered %v", vals)
				return
			}
		})
		if t.Failed() {
			return
		}
		onAnyMain(t, func() {
			// Path B: !w.ime.drawn && liveNode.Focused fallback without TextInputFocusHandler.
			bh := &d4640BaseHandler{doc: &fakeDoc{text: "x", caret: 1, preedit: "ka", preeditCaret: 2}}
			a2, w2, cleanup2 := newD4640HeadlessWindow(t, bh)
			defer cleanup2()
			publishAXNow(w2, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tf-fb", Role: "textfield", Value: "x", Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				},
			})
			send(w2.ax.nodes[axKey{id: "tf-fb"}].el, "setAccessibilityValue:", nsString("blocked-fb"))
			drainAppQueue(a2)
			if vals, _ := bh.drain(); len(vals) != 0 {
				t.Errorf("fallback focused composition write delivered %v", vals)
				return
			}
		})
	})

	// T5: other-target composition does not block; stale w.ime.id is corrected by TextInputFocusHandler.
	t.Run("T5_OtherTargetAndStaleIMEID", func(t *testing.T) {
		onAnyMain(t, func() {
			bh := &d4640BaseHandler{doc: &fakeDoc{text: "x", caret: 1, preedit: "ka", preeditCaret: 2}}
			a, w, cleanup := newD4640HeadlessWindow(t, bh)
			defer cleanup()
			publishAXNow(w, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Value: "x", Checked: -1, Actions: []string{"focus", "set_value"}},
				},
			})
			w.ime.drawn, w.ime.id = true, "other"
			send(w.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("allowed-other"))
			drainAppQueue(a)
			if vals, _ := bh.drain(); !slices.Equal(vals, []string{"tf=allowed-other"}) {
				t.Errorf("other-target composition blocked tf: %v", vals)
				return
			}
		})
		if t.Failed() {
			return
		}
		onAnyMain(t, func() {
			fh := newD4640FocusHandler(&fakeDoc{text: "x", caret: 1, preedit: "ka", preeditCaret: 2}, "other")
			a2, w2, cleanup2 := newD4640HeadlessWindow(t, fh)
			defer cleanup2()
			publishAXNow(w2, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Value: "x", Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				},
			})
			w2.ime.drawn, w2.ime.id = true, "tf" // stale cached id
			send(w2.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("allowed-stale"))
			drainAppQueue(a2)
			if vals, _ := fh.drain(); !slices.Equal(vals, []string{"tf=allowed-stale"}) {
				t.Errorf("stale w.ime.id blocked tf despite TextInputFocusHandler: %v", vals)
				return
			}
		})
	})

	// T6: anonymous empty ID, Secure, ReadOnly, Disabled, Busy, progressbar, disclosed, combobox, and no AXValueHandler.
	t.Run("T6_RejectionAndCapabilityMatrix", func(t *testing.T) {
		onAnyMain(t, func() {
			h := &d4640BaseHandler{doc: &fakeDoc{text: "x", caret: 1}}
			a, w, cleanup := newD4640HeadlessWindow(t, h)
			defer cleanup()
			anonTF := &platform.AXNode{ID: "", Role: "textfield", Checked: -1, Actions: []string{"focus", "set_value"}}
			anonCol := &platform.AXNode{ID: "", Role: "colorwell", Checked: -1, Actions: []string{"set_value"}}
			publishAXNow(w, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					anonTF,
					anonCol,
					{ID: "sec", Role: "textfield", Secure: true, Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "ro", Role: "textfield", ReadOnly: true, Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "dis", Role: "textfield", Disabled: true, Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "busy", Role: "textfield", Busy: true, Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "prog", Role: "progressbar", Checked: -1, Actions: []string{"set_value"}},
					{ID: "disc", Role: "treeitem", Expanded: &closed, Checked: -1, Actions: []string{"expand", "collapse", "set_value"}},
					{ID: "cb-no", Role: "combobox", Checked: -1},
					{ID: "cb-yes", Role: "combobox", Checked: -1, Actions: []string{"set_value"}},
				},
			})
			if axActionAllowed("set_value", anonTF) || axActionAllowed("set_value", &platform.AXNode{ID: "p", Role: "progressbar", Actions: []string{"set_value"}}) {
				t.Errorf("axActionAllowed permitted anonymous empty ID or progressbar")
				return
			}
			if axActionAllowed("unknown", anonTF) || axActionAllowed("set_value", nil) {
				t.Errorf("axActionAllowed permitted unknown action or nil node")
				return
			}
			matrix := []struct {
				key          axKey
				name         string
				wantClass    objc.Class
				wantSetValue bool
				wantReg      bool
			}{
				{nodeKey(anonTF, axKey{}, 0), "anonTF", clsAXTextField, false, true},
				{nodeKey(anonCol, axKey{}, 1), "anonCol", clsAXBase, false, false},
				{axKey{id: "sec"}, "sec", clsAXElement, false, true},
				{axKey{id: "ro"}, "ro", clsAXTextField, false, true},
				{axKey{id: "dis"}, "dis", clsAXEditableText, true, true},
				{axKey{id: "busy"}, "busy", clsAXEditableText, true, true},
				{axKey{id: "prog"}, "prog", clsAXBase, false, false},
				{axKey{id: "disc"}, "disc", clsAXDisclosable, false, true},
				{axKey{id: "cb-no"}, "cb-no", clsAXBase, false, false},
				{axKey{id: "cb-yes"}, "cb-yes", clsAXValue, true, true},
			}
			for _, tc := range matrix {
				info := w.ax.nodes[tc.key]
				if info == nil {
					t.Errorf("%s missing from w.ax.nodes", tc.name)
					return
				}
				if got := info.el.Class(); got != tc.wantClass {
					t.Errorf("%s class = %s, want %s", tc.name, goString(send(objc.ID(got), "className")), goString(send(objc.ID(tc.wantClass), "className")))
					return
				}
				if got := info.classKind.hasSetValue(); got != tc.wantSetValue {
					t.Errorf("%s classKind.hasSetValue() = %v, want %v", tc.name, got, tc.wantSetValue)
					return
				}
				if info.inRegistry != tc.wantReg {
					t.Errorf("%s inRegistry = %v, want %v", tc.name, info.inRegistry, tc.wantReg)
					return
				}
				if info.inRegistry {
					rec, ok := axLookup(info.el)
					if !ok || rec.hasSetValue != info.classKind.hasSetValue() {
						t.Errorf("%s registry hasSetValue = %v (ok=%v), want %v", tc.name, rec.hasSetValue, ok, info.classKind.hasSetValue())
						return
					}
				}
			}
			for _, id := range []string{"dis", "busy"} {
				send(w.ax.nodes[axKey{id: id}].el, "setAccessibilityValue:", nsString("nope"))
			}
			// Direct guard check for nil/invalid arg and synthetic empty-ID record.
			cbYesEl := w.ax.nodes[axKey{id: "cb-yes"}].el
			send(cbYesEl, "setAccessibilityValue:", objc.ID(0))
			send(cbYesEl, "setAccessibilityValue:", send(class("NSArray"), "array"))
			axEnqueueValue(axRecord{}, "no-win")
			axSetValue(objc.ID(0x5678), 0, nsString("unregistered"))
			fakeEl := objc.ID(0x1234)
			axRegistry.Lock()
			axRegistry.m[fakeEl] = axRecord{win: w, id: "", hasSetValue: true}
			axRegistry.Unlock()
			axSetValue(fakeEl, 0, nsString("empty-id"))
			axRegistry.Lock()
			delete(axRegistry.m, fakeEl)
			axRegistry.Unlock()

			// Non-editable combobox with set_value succeeds.
			send(cbYesEl, "setAccessibilityValue:", nsString("Pick"))
			drainAppQueue(a)
			if vals, _ := h.drain(); !slices.Equal(vals, []string{"cb-yes=Pick"}) {
				t.Errorf("T6 values = %v, want [cb-yes=Pick]", vals)
				return
			}
			// Verify axLiveNode and axActionLive accept valid target and reject zero elemID.
			info := w.ax.nodes[axKey{id: "cb-yes"}]
			if rec, ok := axLookup(info.el); !ok || !w.axActionLive(rec.target, "set_value") {
				t.Errorf("axActionLive rejected valid cb-yes target")
				return
			}
			if _, ok := w.axLiveNode(axActionTarget{key: axKey{id: "cb-yes"}, el: info.el, elemID: 0}, "set_value"); ok {
				t.Errorf("axLiveNode accepted zero elemID")
				return
			}
		})
		if t.Failed() {
			return
		}
		onAnyMain(t, func() {
			// Handler without AXValueHandler must not invoke TargetIsComposing.
			nh := &d4640NoAXValueHandler{}
			a2, w2, cleanup2 := newD4640HeadlessWindow(t, nh)
			defer cleanup2()
			publishAXNow(w2, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				},
			})
			send(w2.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("skip"))
			drainAppQueue(a2)
			if nh.focusCalls != 0 || nh.stateCalls != 0 {
				t.Errorf("no-AXValueHandler called TargetIsComposing: focus=%d state=%d", nh.focusCalls, nh.stateCalls)
				return
			}
		})
	})

	// T7: slider/spinbutton/ranged finite numbers (-0.0 -> "0") and spinbutton composition guard.
	t.Run("T7_RangeControlsAndSpinbuttonIME", func(t *testing.T) {
		onAnyMain(t, func() {
			h := &d4640BaseHandler{doc: &fakeDoc{text: "3", caret: 1}}
			a, w, cleanup := newD4640HeadlessWindow(t, h)
			defer cleanup()
			minV, maxV := 0.0, 10.0
			publishAXNow(w, &platform.AXNode{
				Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "sl", Role: "slider", Value: "1", Min: &minV, Max: &maxV, Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
					{ID: "sp", Role: "spinbutton", Value: "2", Min: &minV, Max: &maxV, Focused: true, Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
					{ID: "rg", Role: "group", Value: "1", Min: &minV, Max: &maxV, Checked: -1, Actions: []string{"set_value"}},
				},
			})
			slEl := w.ax.nodes[axKey{id: "sl"}].el
			spEl := w.ax.nodes[axKey{id: "sp"}].el
			rgEl := w.ax.nodes[axKey{id: "rg"}].el
			send(slEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Copysign(0, -1)))
			send(slEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", 7.5))
			send(slEl, "setAccessibilityValue:", nsString("3.25"))
			for _, bad := range []string{"abc", "", "NaN", "Inf", "-Inf"} {
				send(slEl, "setAccessibilityValue:", nsString(bad))
			}
			send(slEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.NaN()))
			send(slEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Inf(1)))
			send(spEl, "setAccessibilityValue:", nsString("4"))
			send(rgEl, "setAccessibilityValue:", nsString("abc"))
			send(rgEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Copysign(0, -1)))
			send(rgEl, "setAccessibilityValue:", nsString("5"))
			drainAppQueue(a)
			want := []string{"sl=0", "sl=7.5", "sl=3.25", "sp=4", "rg=0", "rg=5"}
			if vals, _ := h.drain(); !slices.Equal(vals, want) {
				t.Errorf("T7 values = %v, want %v", vals, want)
				return
			}
			// Spinbutton composition guard via !w.ime.drawn && liveNode.Focused.
			h.doc.preedit, h.doc.preeditCaret = "5", 1
			send(spEl, "setAccessibilityValue:", nsString("9"))
			drainAppQueue(a)
			if vals, _ := h.drain(); len(vals) != 0 {
				t.Errorf("spinbutton composition write delivered %v", vals)
				return
			}
		})
	})

	// T8: reentrancy safepoint (a.running=true), staged drift, duplicate ID, repeated ptr, cycle, 513-depth, ABA elemID.
	t.Run("T8_ReentrancyAndStagedTreeGuards", func(t *testing.T) {
		runCloseReentry := func(name string, inFocus bool) {
			t.Helper()
			onAnyMain(t, func() {
				var a *app
				var w *window
				var depthInside int
				var destroyedInside, pendingInside bool
				fh := newD4640FocusHandler(&fakeDoc{text: "a", caret: 1}, "other")
				trigger := func() {
					depthInside = a.callbackDepth
					w.Close()
					pendingInside = w.destroyPending
					a.reclaimPendingDestroys()
					destroyedInside = w.destroyed
				}
				if inFocus {
					fh.onFocus = func(string) { trigger() }
				} else {
					fh.focusedID = "tf"
					fh.onState = trigger
				}
				var cleanup func()
				a, w, cleanup = newD4640HeadlessWindow(t, fh)
				a.running = true
				defer func() {
					a.running = false
					a.reclaimPendingDestroys()
					cleanup()
				}()
				publishAXNow(w, &platform.AXNode{
					Role: "window", Checked: -1,
					Children: []*platform.AXNode{
						{ID: "tf", Role: "textfield", Value: "a", Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
					},
				})
				send(w.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("reentry"))
				drainAppQueue(a)
				if depthInside <= 0 || !pendingInside || destroyedInside || a.callbackDepth != 0 {
					t.Errorf("%s safepoint mismatch: depthInside=%d pending=%v destroyed=%v depthAfter=%d",
						name, depthInside, pendingInside, destroyedInside, a.callbackDepth)
					return
				}
				if vals, _ := fh.drain(); len(vals) != 0 {
					t.Errorf("%s delivered %v after synchronous Close", name, vals)
					return
				}
			})
		}
		runCloseReentry("close_in_TextInputFocused", true)
		runCloseReentry("close_in_TextState", false)

		// Synchronous SetAccessibility negative trees & ABA rebuild during TargetIsComposing.
		shared := &platform.AXNode{ID: "tf", Role: "textfield", Value: "a", Checked: -1, Actions: []string{"focus", "set_value"}}
		cycA := &platform.AXNode{ID: "cycA", Role: "group", Checked: -1}
		cycB := &platform.AXNode{ID: "cycB", Role: "group", Checked: -1, Children: []*platform.AXNode{cycA}}
		cycA.Children = []*platform.AXNode{cycB, {ID: "tf", Role: "textfield", Value: "a", Checked: -1, Actions: []string{"focus", "set_value"}}}
		cases := []struct {
			name   string
			mutate func(*window)
			want   []string
		}{
			{"staged_benign_value_change", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Value: "updated", Checked: -1, Actions: []string{"focus", "set_value"}},
				}})
			}, []string{"tf=drift"}},
			{"staged_readonly", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", ReadOnly: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				}})
			}, nil},
			{"staged_busy", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Busy: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				}})
			}, nil},
			{"staged_modal", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Modal: true, Checked: -1, Actions: []string{"focus", "set_value"}},
				}})
			}, nil},
			{"staged_removed", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1})
			}, nil},
			{"staged_duplicate_id", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Checked: -1, Actions: []string{"focus", "set_value"}},
					{ID: "tf", Role: "textfield", Checked: -1, Actions: []string{"focus", "set_value"}},
				}})
			}, nil},
			{"staged_repeated_ptr", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{shared, shared}})
			}, nil},
			{"staged_cycle", func(w *window) {
				w.SetAccessibility(&platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{cycA}})
			}, nil},
			{"staged_depth_513", func(w *window) {
				w.SetAccessibility(buildDeepAXChain(513, "tf"))
			}, nil},
			{"aba_recreated_elemID", func(w *window) {
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1})
				publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
					{ID: "tf", Role: "textfield", Value: "a", Checked: -1, Actions: []string{"focus", "set_value"}},
				}})
			}, nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				onAnyMain(t, func() {
					var w *window
					fh := newD4640FocusHandler(&fakeDoc{text: "a", caret: 1}, "other")
					fh.onFocus = func(string) { tc.mutate(w) }
					var a *app
					var cleanup func()
					a, w, cleanup = newD4640HeadlessWindow(t, fh)
					defer cleanup()
					publishAXNow(w, &platform.AXNode{
						Role: "window", Checked: -1,
						Children: []*platform.AXNode{
							{ID: "tf", Role: "textfield", Value: "a", Checked: -1, Actions: []string{"focus", "set_value"}},
						},
					})
					send(w.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("drift"))
					drainAppQueue(a)
					if vals, _ := fh.drain(); !slices.Equal(vals, tc.want) {
						t.Errorf("%s delivered %v, want %v", tc.name, vals, tc.want)
						return
					}
				})
			})
		}
	})
}

func TestGUIAXSetValueD4640NativeIMEAndControls(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)
	loadTextInputTest()
	rec := &axValueRecorder{}
	rec.doc = &fakeDoc{text: "init", caret: 4, x: 20, y: 40}
	w := openAXValueWindow(t, "ambi ax d4640", 420, 320, rec)
	closed := false
	minV, maxV := 0.0, 10.0
	anonTF := &platform.AXNode{ID: "", Role: "textfield", Checked: -1, Actions: []string{"focus", "set_value"}}
	tree := &platform.AXNode{
		Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tf", Role: "textfield", Label: "TF", Value: "init", Focused: true, X: 10, Y: 10, W: 200, H: 24, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "ta", Role: "textfield", Label: "TA", Multiline: true, Value: "a", X: 10, Y: 40, W: 200, H: 40, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "sb", Role: "searchbox", Label: "SB", Value: "b", X: 10, Y: 90, W: 200, H: 24, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "so", Role: "textfield", Label: "SO", Value: "c", X: 10, Y: 120, W: 200, H: 24, Checked: -1, Actions: []string{"set_value"}},
			{ID: "ec", Role: "combobox", Label: "EC", Editable: true, Value: "d", X: 10, Y: 150, W: 200, H: 24, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "cb-ro", Role: "combobox", Label: "CBRO", Value: "e", X: 10, Y: 180, W: 120, H: 24, Checked: -1},
			{ID: "cb-rw", Role: "combobox", Label: "CBRW", Value: "f", X: 140, Y: 180, W: 120, H: 24, Checked: -1, Actions: []string{"set_value"}},
			{ID: "sl", Role: "slider", Label: "SL", Value: "1", Min: &minV, Max: &maxV, X: 10, Y: 210, W: 160, H: 20, Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
			{ID: "sp", Role: "spinbutton", Label: "SP", Value: "2", Min: &minV, Max: &maxV, X: 180, Y: 210, W: 80, H: 24, Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
			{ID: "sec", Role: "textfield", Secure: true, X: 10, Y: 240, W: 120, H: 24, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "ro", Role: "textfield", ReadOnly: true, X: 140, Y: 240, W: 120, H: 24, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "prog", Role: "progressbar", X: 10, Y: 270, W: 120, H: 16, Checked: -1, Actions: []string{"set_value"}},
			{ID: "disc", Role: "treeitem", Expanded: &closed, X: 140, Y: 270, W: 120, H: 20, Checked: -1, Actions: []string{"expand", "collapse", "set_value"}},
			anonTF,
		},
	}

	onMain(t, func() {
		w.SetTextInput(drawnInput("tf"))
		rec.takeLog()
		publishAXNow(w, tree)

		for id, want := range map[string]objc.Class{
			"cb-ro": clsAXBase,
			"cb-rw": clsAXValue,
			"sec":   clsAXElement,
			"ro":    clsAXTextField,
			"prog":  clsAXBase,
			"disc":  clsAXDisclosable,
		} {
			if got := w.ax.nodes[axKey{id: id}].el.Class(); got != want {
				t.Errorf("%s class = %s, want %s", id, goString(send(objc.ID(got), "className")), goString(send(objc.ID(want), "className")))
			}
		}
		if got := w.ax.nodes[nodeKey(anonTF, axKey{}, len(tree.Children)-1)].el.Class(); got != clsAXTextField {
			t.Errorf("anonTF class = %s, want AmbiPlatformAXTextField", goString(send(objc.ID(got), "className")))
		}

		// Native IME composition on focused tf blocks tf while unfocused controls remain writable.
		setMarked(w, nsString("ni"), nsRange{Location: 2}, noRange)
		send(w.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("blocked"))
		for _, id := range []string{"ta", "sb", "so", "ec", "cb-rw"} {
			send(w.ax.nodes[axKey{id: id}].el, "setAccessibilityValue:", nsString("ok-"+id))
		}
		send(w.ax.nodes[axKey{id: "sl"}].el, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", math.Copysign(0, -1)))
		send(w.ax.nodes[axKey{id: "sp"}].el, "setAccessibilityValue:", nsString("bad"))
		send(w.ax.nodes[axKey{id: "sp"}].el, "setAccessibilityValue:", nsString("6"))
	})
	onMain(t, func() {})
	if _, vals := rec.drainActionsAndValues(); !slices.Equal(vals, []string{
		"ta=ok-ta", "sb=ok-sb", "so=ok-so", "ec=ok-ec", "cb-rw=ok-cb-rw", "sl=0", "sp=6",
	}) {
		t.Fatalf("during native IME composition values = %v", vals)
	}

	onMain(t, func() {
		send(w.view, "unmarkText")
		send(w.ax.nodes[axKey{id: "tf"}].el, "setAccessibilityValue:", nsString("after-unmark"))
	})
	onMain(t, func() {})
	if _, vals := rec.drainActionsAndValues(); !slices.Equal(vals, []string{"tf=after-unmark"}) {
		t.Fatalf("after unmarkText values = %v, want [tf=after-unmark]", vals)
	}
}

func TestDarwinTableContainerPredicatesAndRoleMap(t *testing.T) {
	if axRoles["rowgroup"] != "AXGroup" {
		t.Fatalf("axRoles[rowgroup] = %q, want AXGroup", axRoles["rowgroup"])
	}
	if isDarwinTableContainer(nil) || nextAXCollectionCtx(nil) != axCtxNone {
		t.Fatal("nil node must not be treated as darwin table container")
	}
	cases := []struct {
		name      string
		node      *platform.AXNode
		wantTable bool
		wantCtx   axCollectionCtx
	}{
		{"table", &platform.AXNode{Role: "table"}, true, axCtxTable},
		{"treegrid", &platform.AXNode{Role: "treegrid"}, true, axCtxTreeGrid},
		{"data_grid", &platform.AXNode{Role: "grid"}, true, axCtxTable},
		{"collection_gridview", &platform.AXNode{Role: "grid", GridView: true}, false, axCtxNone},
		{"list", &platform.AXNode{Role: "list"}, false, axCtxNone},
	}
	for _, tc := range cases {
		if got := isDarwinTableContainer(tc.node); got != tc.wantTable {
			t.Errorf("%s: isDarwinTableContainer = %v, want %v", tc.name, got, tc.wantTable)
		}
		if got := nextAXCollectionCtx(tc.node); got != tc.wantCtx {
			t.Errorf("%s: nextAXCollectionCtx = %v, want %v", tc.name, got, tc.wantCtx)
		}
	}
}

func TestGUIAXTableRetainedAndNeutralWrappers(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax table wrappers", Width: 400, Height: 300, Hidden: true}, &recorder{})

	onMain(t, func() {
		// 1. Nested Neutral -> Retained(rowgroup) -> Neutral(scrollarea) -> DataList -> row,
		// header row inside retained rowgroup, retained named scrollarea, and scrolling group.
		h0 := &platform.AXNode{ID: "wt/h0", Role: "columnheader", Label: "Name", X: 0, Y: 0, W: 150, H: 24, Checked: -1}
		h1 := &platform.AXNode{ID: "wt/h1", Role: "columnheader", Label: "Type", X: 150, Y: 0, W: 150, H: 24, Checked: -1}
		hdrRow := &platform.AXNode{ID: "wt/hdr", Role: "row", X: 0, Y: 0, W: 300, H: 24, Checked: -1, Children: []*platform.AXNode{h0, h1}}
		hdrRG := &platform.AXNode{ID: "wt/hdr-rg", Role: "rowgroup", Label: "HeaderSection", X: 0, Y: 0, W: 300, H: 24, Checked: -1, Children: []*platform.AXNode{hdrRow}}

		row0 := &platform.AXNode{
			ID: "wt/r0", Role: "row", Index: new(0), Selected: true, X: 0, Y: 40, W: 300, H: 24, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "wt/r0/c0", Role: "cell", Label: "Alpha", X: 0, Y: 40, W: 150, H: 24, Checked: -1},
				{ID: "wt/r0/c1", Role: "cell", Label: "File", X: 150, Y: 40, W: 150, H: 24, Checked: -1},
			},
		}
		row1 := &platform.AXNode{
			ID: "wt/r1", Role: "row", Index: new(1), X: 0, Y: 65, W: 300, H: 24, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "wt/r1/c0", Role: "cell", Label: "Beta", X: 0, Y: 65, W: 150, H: 24, Checked: -1},
			},
		}
		row2 := &platform.AXNode{ID: "wt/r2", Role: "row", Index: new(2), X: 0, Y: 100, W: 300, H: 24, Checked: -1}
		dataList := &platform.AXNode{
			ID: "wt/dl", Role: "list", Count: new(20), Focused: true, X: 0, Y: 24, W: 300, H: 120, Checked: -1,
			Children: []*platform.AXNode{row0},
		}
		neutralSc := &platform.AXNode{
			ID: "wt/nsc", Role: "scrollarea", Scroller: true, ShiftY: -10, X: 0, Y: 24, W: 300, H: 120, Checked: -1,
			Children: []*platform.AXNode{dataList},
		}
		bodyRG := &platform.AXNode{
			ID: "wt/body-rg", Role: "rowgroup", Label: "BodySection", Count: new(99), X: 0, Y: 24, W: 300, H: 120, Checked: -1,
			Children: []*platform.AXNode{neutralSc},
		}
		outerNeutral := &platform.AXNode{
			ID: "wt/outer-grp", Role: "group", X: 0, Y: 24, W: 300, H: 120, Checked: -1,
			Children: []*platform.AXNode{bodyRG},
		}
		namedSc := &platform.AXNode{
			ID: "wt/named-sc", Role: "scrollarea", Label: "PinnedStrip", Scroller: true, ShiftY: -10, X: 0, Y: 60, W: 300, H: 60, Checked: -1,
			Children: []*platform.AXNode{row1},
		}
		scrollGrp := &platform.AXNode{
			ID: "wt/sc-grp", Role: "group", Scroller: true, X: 0, Y: 90, W: 300, H: 50, Checked: -1,
			Children: []*platform.AXNode{row2},
		}
		tbl := &platform.AXNode{
			ID: "wt", Role: "table", Label: "Items", X: 0, Y: 0, W: 300, H: 160, Checked: -1,
			Children: []*platform.AXNode{hdrRG, outerNeutral, namedSc, scrollGrp},
		}
		root1 := &platform.AXNode{Role: "window", W: 400, H: 300, Checked: -1, Children: []*platform.AXNode{tbl}}
		publishAXNow(w, root1)
		checkAXElements(t, w, root1)

		for _, elided := range []string{"wt/outer-grp", "wt/nsc", "wt/dl"} {
			if w.ax.nodes[axKey{id: elided}] != nil {
				t.Errorf("neutral wrapper %s was not elided", elided)
			}
		}
		tblEl := w.ax.nodes[axKey{id: "wt"}].el
		hdrRGInfo := w.ax.nodes[axKey{id: "wt/hdr-rg"}]
		bodyRGInfo := w.ax.nodes[axKey{id: "wt/body-rg"}]
		namedScInfo := w.ax.nodes[axKey{id: "wt/named-sc"}]
		scGrpInfo := w.ax.nodes[axKey{id: "wt/sc-grp"}]
		if hdrRGInfo == nil || bodyRGInfo == nil || namedScInfo == nil || scGrpInfo == nil {
			mainFatalf("retained wrappers missing: hdr=%v body=%v sc=%v grp=%v", hdrRGInfo, bodyRGInfo, namedScInfo, scGrpInfo)
		}
		if hdrRGInfo.role != "AXGroup" || bodyRGInfo.role != "AXGroup" || namedScInfo.role != "AXScrollArea" || scGrpInfo.role != "AXGroup" {
			t.Errorf("retained wrapper roles = (%s, %s, %s, %s)", hdrRGInfo.role, bodyRGInfo.role, namedScInfo.role, scGrpInfo.role)
		}
		hdrEl := w.ax.nodes[axKey{id: "wt/hdr"}].el
		r0El := w.ax.nodes[axKey{id: "wt/r0"}].el
		r1El := w.ax.nodes[axKey{id: "wt/r1"}].el
		r2El := w.ax.nodes[axKey{id: "wt/r2"}].el
		if send(hdrEl, "accessibilityParent") != hdrRGInfo.el || send(r0El, "accessibilityParent") != bodyRGInfo.el {
			t.Errorf("rows under retained wrappers did not keep wrapper as AXParent")
		}
		if got := axArray(send(tblEl, "accessibilityRows")); !slices.Equal(got, []objc.ID{hdrEl, r0El, r1El, r2El}) {
			t.Errorf("AXRows mismatch: got %v", got)
		}
		if got := axArray(send(tblEl, "accessibilitySelectedRows")); !slices.Equal(got, []objc.ID{r0El}) {
			t.Errorf("AXSelectedRows mismatch: got %v", got)
		}
		if got := axArray(send(tblEl, "accessibilityColumnHeaderUIElements")); !slices.Equal(got, []objc.ID{w.ax.nodes[axKey{id: "wt/h0"}].el, w.ax.nodes[axKey{id: "wt/h1"}].el}) {
			t.Errorf("AXColumnHeaderUIElements missed headers under retained rowgroup: got %v", got)
		}
		if got := int(send(tblEl, "accessibilityRowCount")); got != 21 {
			t.Errorf("AXRowCount = %d, want 21 (1 header + 20 DataList)", got)
		}
		if got := int(send(tblEl, "accessibilityColumnCount")); got != 2 {
			t.Errorf("AXColumnCount = %d, want 2", got)
		}
		if got := goString(send(r0El, "accessibilitySubrole")); got != "AXTableRow" {
			t.Errorf("r0 subrole = %q, want AXTableRow", got)
		}
		if got := int(send(r0El, "accessibilityIndex")); got != 1 {
			t.Errorf("r0 AXIndex = %d, want 1", got)
		}
		if got := msgRange(w.ax.nodes[axKey{id: "wt/r0/c1"}].el, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 1, Length: 1}) {
			t.Errorf("r0/c1 row range = %+v, want {1,1}", got)
		}
		if w.axFocused() != r0El {
			t.Errorf("focused element = %#x, want delegated r0 %#x", w.axFocused(), r0El)
		}
		// namedSc (Y=60, H=60, ShiftY=-10) clips content space y=[70,130),
		// so row1 (Y=65, H=24) clips to [70,89) and shifts by -10 -> window (0,60,300,19).
		r1Info := w.ax.nodes[axKey{id: "wt/r1"}]
		if r1Info.x != 0 || r1Info.y != 60 || r1Info.w != 300 || r1Info.h != 19 {
			t.Errorf("row1 under scrolling retained scrollarea rect = (%g,%g,%g,%g), want (0,60,300,19)", r1Info.x, r1Info.y, r1Info.w, r1Info.h)
		}

		// 2. Pointer reuse when inserting and removing a header row must refresh row AXIndex
		// and cell AXRowIndexRange inside a retained wrapper (no stale fast-path skip).
		sharedCell := &platform.AXNode{ID: "pr/c0", Role: "cell", Label: "V", X: 0, Y: 30, W: 100, H: 20, Checked: -1}
		sharedRow := &platform.AXNode{ID: "pr/r0", Role: "row", X: 0, Y: 30, W: 100, H: 20, Checked: -1, Children: []*platform.AXNode{sharedCell}}
		sharedWrap := &platform.AXNode{ID: "pr/wrap", Role: "rowgroup", Label: "Shared", X: 0, Y: 30, W: 100, H: 40, Checked: -1, Children: []*platform.AXNode{sharedRow}}
		insHdr := &platform.AXNode{ID: "pr/hdr", Role: "row", X: 0, Y: 0, W: 100, H: 20, Checked: -1, Children: []*platform.AXNode{
			{ID: "pr/h0", Role: "columnheader", Label: "H", X: 0, Y: 0, W: 100, H: 20, Checked: -1},
		}}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "pr/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{sharedWrap}},
		}})
		prTblEl := w.ax.nodes[axKey{id: "pr/tbl"}].el
		prRowEl := w.ax.nodes[axKey{id: "pr/r0"}].el
		prCellEl := w.ax.nodes[axKey{id: "pr/c0"}].el
		if got := int(send(prRowEl, "accessibilityIndex")); got != 0 {
			t.Errorf("initial reused row AXIndex = %d, want 0", got)
		}
		if got := msgRange(prCellEl, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 0, Length: 1}) {
			t.Errorf("initial reused cell row range = %+v, want {0,1}", got)
		}
		// Insert header while reusing sharedWrap, sharedRow, sharedCell pointers.
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "pr/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{insHdr, sharedWrap}},
		}})
		if got := int(send(prRowEl, "accessibilityIndex")); got != 1 {
			t.Errorf("after header insert reused row AXIndex = %d, want 1", got)
		}
		if got := msgRange(prCellEl, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 1, Length: 1}) {
			t.Errorf("after header insert reused cell row range = %+v, want {1,1}", got)
		}
		if len(axArray(send(prTblEl, "accessibilityRows"))) != 2 || len(axArray(send(prTblEl, "accessibilityColumnHeaderUIElements"))) != 1 {
			t.Errorf("after header insert table rows/headers stale")
		}
		// Remove header while again reusing sharedWrap, sharedRow, sharedCell pointers.
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "pr/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{sharedWrap}},
		}})
		if got := int(send(prRowEl, "accessibilityIndex")); got != 0 {
			t.Errorf("after header remove reused row AXIndex = %d, want 0", got)
		}
		if got := msgRange(prCellEl, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 0, Length: 1}) {
			t.Errorf("after header remove reused cell row range = %+v, want {0,1}", got)
		}
		if len(axArray(send(prTblEl, "accessibilityRows"))) != 1 || len(axArray(send(prTblEl, "accessibilityColumnHeaderUIElements"))) != 0 {
			t.Errorf("after header remove table rows/headers stale")
		}

		// 3. Non-GridView grid behaves as AXTable container while GridView grid keeps AXCollectionList.
		dataGrid := &platform.AXNode{
			ID: "dg", Role: "grid", Label: "DataGrid", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "dg/rg", Role: "rowgroup", Label: "Rows", Checked: -1, Children: []*platform.AXNode{
					{ID: "dg/r0", Role: "row", Checked: -1, Children: []*platform.AXNode{
						{ID: "dg/c0", Role: "gridcell", Label: "G0", Checked: -1},
					}},
				}},
			},
		}
		collGrid := &platform.AXNode{
			ID: "cg", Role: "grid", GridView: true, Label: "Photos", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "cg/r0", Role: "row", Checked: -1, Children: []*platform.AXNode{
					{ID: "cg/c0", Role: "gridcell", GridView: true, Label: "Img0", Checked: -1},
				}},
			},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{dataGrid, collGrid}})
		dgEl := w.ax.nodes[axKey{id: "dg"}].el
		if goString(send(dgEl, "accessibilityRole")) != "AXTable" || len(axArray(send(dgEl, "accessibilityRows"))) != 1 {
			t.Errorf("non-GridView grid did not behave as AXTable")
		}
		if goString(send(w.ax.nodes[axKey{id: "dg/r0"}].el, "accessibilitySubrole")) != "AXTableRow" {
			t.Errorf("non-GridView grid row missing AXTableRow subrole")
		}
		cgEl := w.ax.nodes[axKey{id: "cg"}].el
		if goString(send(cgEl, "accessibilityRole")) != "AXList" || goString(send(cgEl, "accessibilitySubrole")) != "AXCollectionList" {
			t.Errorf("GridView grid lost AXList/AXCollectionList mapping")
		}

		// 4. Moving a scrollarea with previously selected children into a table as a retained
		// wrapper clears stale AXSelectedChildren without panicking when its child list flattens.
		selScroll := &platform.AXNode{
			ID: "mv-sc", Role: "scrollarea", Label: "ListScroll", Scroller: true, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "mv-i0", Role: "row", Selected: true, Checked: -1},
			},
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{selScroll}})
		if len(axArray(send(w.ax.nodes[axKey{id: "mv-sc"}].el, "accessibilitySelectedChildren"))) != 1 {
			t.Errorf("standalone scrollarea did not record selected child")
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "mv-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{
				{
					ID: "mv-sc", Role: "scrollarea", Label: "ListScroll", Scroller: true, Checked: -1,
					Children: []*platform.AXNode{
						{ID: "mv-dl", Role: "list", Checked: -1, Children: []*platform.AXNode{
							{ID: "mv-r0", Role: "row", Selected: true, Checked: -1},
							{ID: "mv-r1", Role: "row", Checked: -1},
						}},
					},
				},
			}},
		}})
		if len(axArray(send(w.ax.nodes[axKey{id: "mv-sc"}].el, "accessibilitySelectedChildren"))) != 0 {
			t.Errorf("retained table scrollarea kept stale AXSelectedChildren")
		}

		// 5. Depth limit (MaxTableWalkDepth = 256/257), cycles, and duplicate IDs terminate cleanly.
		buildDeep := func(idPrefix string, depth int) *platform.AXNode {
			cur := &platform.AXNode{ID: idPrefix + "/leaf", Role: "row", Checked: -1}
			for i := range depth {
				cur = &platform.AXNode{Role: "group", Checked: -1, Children: []*platform.AXNode{cur}}
				if i == depth-1 {
					cur.Role = "rowgroup"
					cur.Label = "Top"
				}
			}
			return &platform.AXNode{ID: idPrefix + "/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{cur}}
		}
		listAtLimit := &platform.AXNode{
			ID: "lim/dl", Role: "list", Checked: -1,
			Children: []*platform.AXNode{{ID: "lim/r0", Role: "row", Checked: -1}},
		}
		for range axplan.MaxTableWalkDepth {
			listAtLimit = &platform.AXNode{Role: "group", Checked: -1, Children: []*platform.AXNode{listAtLimit}}
		}
		limTbl := &platform.AXNode{ID: "lim/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{listAtLimit}}

		cycWrap := &platform.AXNode{ID: "cyc/rg", Role: "rowgroup", Label: "Loop", Checked: -1}
		cycRow := &platform.AXNode{ID: "cyc/r0", Role: "row", Checked: -1}
		cycDupRow := &platform.AXNode{ID: "cyc/r0", Role: "row", Checked: -1}
		cycTbl := &platform.AXNode{ID: "cyc/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{cycWrap, cycDupRow}}
		cycWrap.Children = []*platform.AXNode{cycTbl, cycRow}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			buildDeep("ok256", axplan.MaxTableWalkDepth),
			buildDeep("over257", axplan.MaxTableWalkDepth+1),
			limTbl,
			cycTbl,
		}})
		if len(axArray(send(w.ax.nodes[axKey{id: "ok256/tbl"}].el, "accessibilityRows"))) != 1 {
			t.Errorf("depth == MaxTableWalkDepth table expected 1 row")
		}
		if len(axArray(send(w.ax.nodes[axKey{id: "over257/tbl"}].el, "accessibilityRows"))) != 0 {
			t.Errorf("depth == MaxTableWalkDepth+1 table expected 0 rows")
		}
		if len(axArray(send(w.ax.nodes[axKey{id: "lim/tbl"}].el, "accessibilityRows"))) != 0 {
			t.Errorf("DataList at MaxTableWalkDepth table expected 0 rows")
		}
		if len(axArray(send(w.ax.nodes[axKey{id: "cyc/tbl"}].el, "accessibilityRows"))) != 1 {
			t.Errorf("cycle + duplicate row table expected 1 unique row")
		}

		// 6. Retained wrapper losing wrapper identity in-place (preceding DataList inserted)
		// while reusing node pointers must not take the unchanged fast path: inner list
		// materializes as AXList and its row clears AXTableRow.
		demoteRow := &platform.AXNode{ID: "da/r0", Role: "row", Checked: -1}
		demoteList := &platform.AXNode{ID: "da/list", Role: "list", Checked: -1, Children: []*platform.AXNode{demoteRow}}
		demoteRG := &platform.AXNode{ID: "da/rg", Role: "rowgroup", Label: "Group", Checked: -1, Children: []*platform.AXNode{demoteList}}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "da/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{demoteRG}},
		}})
		if w.ax.nodes[axKey{id: "da/list"}] != nil {
			t.Errorf("da/list was not unwrapped before primary DataList insertion")
		}
		if got := goString(send(w.ax.nodes[axKey{id: "da/r0"}].el, "accessibilitySubrole")); got != "AXTableRow" {
			t.Errorf("da/r0 initial subrole = %q, want AXTableRow", got)
		}
		primaryList := &platform.AXNode{ID: "da/primary", Role: "list", Checked: -1, Children: []*platform.AXNode{
			{ID: "da/p0", Role: "row", Checked: -1},
		}}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "da/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{primaryList, demoteRG}},
		}})
		daListInfo := w.ax.nodes[axKey{id: "da/list"}]
		daRowInfo := w.ax.nodes[axKey{id: "da/r0"}]
		if daListInfo == nil || goString(send(daListInfo.el, "accessibilityRole")) != "AXList" {
			t.Errorf("demoted secondary list did not materialize as AXList: %v", daListInfo)
		} else if send(daListInfo.el, "accessibilityParent") != w.ax.nodes[axKey{id: "da/rg"}].el {
			t.Errorf("demoted secondary list AXParent mismatch")
		}
		if daRowInfo == nil || goString(send(daRowInfo.el, "accessibilitySubrole")) != "" {
			t.Errorf("demoted secondary row retained subrole: %v", daRowInfo)
		} else if daListInfo != nil && send(daRowInfo.el, "accessibilityParent") != daListInfo.el {
			t.Errorf("demoted secondary row AXParent does not point to AXList")
		}

		// 7. Moving a retained rowgroup (containing Neutral scrollarea -> row -> cell) out of
		// a table while reusing child pointers must materialize the scrollarea as AXScrollArea
		// and rebuild row/cell to clear AXTableRow and AXRowIndexRange.
		moveCell := &platform.AXNode{ID: "db/c0", Role: "cell", Label: "Cell", Checked: -1}
		moveRow := &platform.AXNode{ID: "db/r0", Role: "row", Checked: -1, Children: []*platform.AXNode{moveCell}}
		moveScroll := &platform.AXNode{ID: "db/sc", Role: "scrollarea", Scroller: true, Checked: -1, Children: []*platform.AXNode{moveRow}}
		moveRG := &platform.AXNode{ID: "db/rg", Role: "rowgroup", Label: "Moved", Checked: -1, Children: []*platform.AXNode{moveScroll}}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "db/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{moveRG}},
		}})
		if w.ax.nodes[axKey{id: "db/sc"}] != nil {
			t.Errorf("db/sc was not unwrapped while inside table")
		}
		oldMoveRowEl := w.ax.nodes[axKey{id: "db/r0"}].el
		oldMoveCellEl := w.ax.nodes[axKey{id: "db/c0"}].el
		if got := goString(send(oldMoveRowEl, "accessibilitySubrole")); got != "AXTableRow" {
			t.Errorf("db/r0 inside table subrole = %q, want AXTableRow", got)
		}
		if got := msgRange(oldMoveCellEl, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 0, Length: 1}) {
			t.Errorf("db/c0 inside table row range = %+v, want {0,1}", got)
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{moveRG}})
		dbScInfo := w.ax.nodes[axKey{id: "db/sc"}]
		dbRowInfo := w.ax.nodes[axKey{id: "db/r0"}]
		dbCellInfo := w.ax.nodes[axKey{id: "db/c0"}]
		if dbScInfo == nil || goString(send(dbScInfo.el, "accessibilityRole")) != "AXScrollArea" {
			t.Errorf("moved-out neutral scrollarea did not materialize as AXScrollArea: %v", dbScInfo)
		} else if send(dbScInfo.el, "accessibilityParent") != w.ax.nodes[axKey{id: "db/rg"}].el {
			t.Errorf("moved-out scrollarea AXParent mismatch")
		}
		if dbRowInfo == nil || dbRowInfo.el == oldMoveRowEl || goString(send(dbRowInfo.el, "accessibilitySubrole")) != "" {
			t.Errorf("moved-out row was not rebuilt without AXTableRow: %v", dbRowInfo)
		} else if dbScInfo != nil && send(dbRowInfo.el, "accessibilityParent") != dbScInfo.el {
			t.Errorf("moved-out row AXParent does not point to AXScrollArea")
		}
		if dbCellInfo == nil || dbCellInfo.el == oldMoveCellEl {
			t.Errorf("moved-out cell was not rebuilt: %v", dbCellInfo)
		} else if got := msgRange(dbCellInfo.el, sel("accessibilityRowIndexRange")); got != (nsRange{}) {
			t.Errorf("moved-out cell retained AXRowIndexRange %+v", got)
		}

		// 8. Re-inserting the moved-out retained wrapper back into a table while reusing
		// all child pointers re-flattens the neutral scrollarea and restores AXTableRow
		// and cell AXRowIndexRange.
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "db/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{moveRG}},
		}})
		if w.ax.nodes[axKey{id: "db/sc"}] != nil {
			t.Errorf("re-entered neutral scrollarea was not flattened inside table")
		}
		reRowInfo := w.ax.nodes[axKey{id: "db/r0"}]
		reCellInfo := w.ax.nodes[axKey{id: "db/c0"}]
		if reRowInfo == nil || goString(send(reRowInfo.el, "accessibilitySubrole")) != "AXTableRow" {
			t.Errorf("re-entered row did not restore AXTableRow: %v", reRowInfo)
		} else if send(reRowInfo.el, "accessibilityParent") != w.ax.nodes[axKey{id: "db/rg"}].el {
			t.Errorf("re-entered row AXParent does not point to retained rowgroup")
		}
		if reCellInfo == nil {
			t.Errorf("re-entered cell missing")
		} else if got := msgRange(reCellInfo.el, sel("accessibilityRowIndexRange")); got != (nsRange{Location: 0, Length: 1}) {
			t.Errorf("re-entered cell AXRowIndexRange = %+v, want {0,1}", got)
		}
		if got := axArray(send(w.ax.nodes[axKey{id: "db/tbl"}].el, "accessibilityRows")); reRowInfo == nil || !slices.Equal(got, []objc.ID{reRowInfo.el}) {
			t.Errorf("re-entered table AXRows = %v, want [db/r0]", got)
		}

		// 9. Switching a retained wrapper to Neutral in-place (clearing Label) retires the
		// wrapper element and reparents its row directly under AXTable while preserving AXTableRow.
		flipRow := &platform.AXNode{ID: "fl/r0", Role: "row", Checked: -1}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "fl/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{
				{ID: "fl/rg", Role: "rowgroup", Label: "Section", Checked: -1, Children: []*platform.AXNode{flipRow}},
			}},
		}})
		flTblEl := w.ax.nodes[axKey{id: "fl/tbl"}].el
		if w.ax.nodes[axKey{id: "fl/rg"}] == nil {
			t.Errorf("fl/rg was not retained initially")
		}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{
			{ID: "fl/tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{
				{ID: "fl/rg", Role: "rowgroup", Checked: -1, Children: []*platform.AXNode{flipRow}},
			}},
		}})
		if w.ax.nodes[axKey{id: "fl/rg"}] != nil {
			t.Errorf("demoted neutral fl/rg was not retired")
		}
		flRowInfo := w.ax.nodes[axKey{id: "fl/r0"}]
		if flRowInfo == nil || send(flRowInfo.el, "accessibilityParent") != flTblEl || goString(send(flRowInfo.el, "accessibilitySubrole")) != "AXTableRow" {
			t.Errorf("row after Retained->Neutral flip = %v, want parent=AXTable subrole=AXTableRow", flRowInfo)
		}
		if got := axArray(send(flTblEl, "accessibilityRows")); flRowInfo == nil || !slices.Equal(got, []objc.ID{flRowInfo.el}) {
			t.Errorf("AXRows after Retained->Neutral flip = %v, want [fl/r0]", got)
		}
	})
}
