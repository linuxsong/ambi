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
	t.Setenv("AMBI_ACCESSKIT", "0")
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
			t.Fatalf("NewWindow: %v", err)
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
	t.Setenv("AMBI_ACCESSKIT", "0")
	requireGUI(t)
	rec := &axValueRecorder{}
	w := openAXValueWindow(t, "ambi ax writable", 400, 400, rec)

	base := objc.GetClass("NSAccessibilityElement")
	hasOwnMethod := func(el objc.ID, selName string) bool {
		s := sel(selName)
		return send(el, "methodForSelector:", s) != send(objc.ID(base), "instanceMethodForSelector:", s)
	}

	closed, open := false, true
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
			{ID: "color", Role: "colorwell", Label: "Tint", Value: "#112233", Checked: -1, Actions: []string{"set_value"}},
			{ID: "combo", Role: "combobox", Label: "City", Value: "A", Expanded: &closed, Checked: -1, Actions: []string{"focus", "expand", "collapse", "set_value"}},
			{ID: "slider", Role: "slider", Label: "Gain", Value: "2", Min: new(0.0), Max: new(10.0), Checked: -1, Actions: []string{"increment", "decrement"}},
			{ID: "slider-val", Role: "slider", Label: "Volume", Value: "3", Min: new(0.0), Max: new(10.0), Checked: -1, Actions: []string{"increment", "decrement", "set_value"}},
			{ID: "ro-text", Role: "textfield", Label: "RO", Value: "hi", Checked: -1, Actions: []string{"focus"}},
			{ID: "ed-text", Role: "textfield", Label: "ED", Value: "hi", Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "tog", Role: "checkbox", Label: "Check", Checked: 0, Actions: []string{"toggle", "press"}},
			{ID: "sugg-prio", Role: "option", Label: "Prio", HighlightableSuggestion: true, Checked: -1, Actions: []string{"select", "toggle", "press"}},
		},
	}

	onMain(t, func() {
		publishAXNow(w, tree)
		matrix := []struct {
			id                             string
			wantClass                      objc.Class
			sel, exp, disc, val, inc, text bool
		}{
			{"plain", clsAXBase, false, false, false, false, false, false},
			{"btn", clsAXElement, false, false, false, false, false, false},
			{"sugg", clsAXSelectable, true, false, false, false, false, false},
			{"opt", clsAXSelectable, true, false, false, false, false, false},
			{"disc", clsAXExpandable, false, true, false, false, false, false},
			{"sel-exp", clsAXSelectableExpand, true, true, false, false, false, false},
			{"disc-only", clsAXDisclosable, false, false, true, false, false, false},
			{"ti", clsAXSelectableDisclose, true, false, true, false, false, false},
			{"color", clsAXValue, false, false, false, true, false, false},
			{"combo", clsAXExpandableValue, false, true, false, true, false, false},
			{"slider", clsAXSlider, false, false, false, false, true, false},
			{"slider-val", clsAXSliderValue, false, false, false, true, true, false},
			{"ro-text", clsAXTextField, false, false, false, false, false, false},
			{"ed-text", clsAXEditableText, false, false, false, true, false, true},
		}
		for _, tc := range matrix {
			el := w.ax.nodes[axKey{id: tc.id}].el
			if el.Class() != tc.wantClass {
				t.Errorf("%s class = %s, want %s", tc.id, goString(send(objc.ID(el.Class()), "className")), goString(send(objc.ID(tc.wantClass), "className")))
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
					t.Errorf("%s overrides %s = %v, want %v", tc.id, chk.name, got, chk.want)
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
			t.Fatalf("missing node %s", id)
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
		send(colorEl, "setAccessibilityValue:", nsString("#aabbcc"))
		send(colorEl, "setAccessibilityValue:", send(send(send(class("NSAttributedString"), "alloc"), "initWithString:", nsString("#ddeeff")), "autorelease"))
		send(svEl, "setAccessibilityValue:", send(class("NSNumber"), "numberWithDouble:", 7.5))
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
		edEl := w.ax.nodes[axKey{id: "ed-text"}].el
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
	t.Setenv("AMBI_ACCESSKIT", "0")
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
	t.Setenv("AMBI_ACCESSKIT", "0")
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
			t.Fatalf("NewWindow: %v", err)
		}
		w = pw.(*window)
		if w.accessKit != nil {
			t.Fatalf("expected native NSAccessibility backend")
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
			t.Fatalf("WKWebView was not created")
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
