package win32

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func TestUIALayoutTableMathAndWindowPlanners(t *testing.T) {
	// 1. Finite, scale normalization, and count clamping.
	if !uiaFiniteFloat64(0) || uiaFiniteFloat64(math.NaN()) || uiaFiniteFloat64(math.Inf(1)) || uiaFiniteFloat64(math.Inf(-1)) {
		t.Fatal("uiaFiniteFloat64 mismatch")
	}
	for _, tc := range []struct {
		in, want float64
	}{
		{0, 1},
		{-2, 1},
		{math.NaN(), 1},
		{math.Inf(1), 1},
		{1.5, 1.5},
		{2, 2},
	} {
		if got := normalizeUIAScale(tc.in); got != tc.want {
			t.Errorf("normalizeUIAScale(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		in   int
		want int32
	}{
		{-5, 0},
		{0, 0},
		{42, 42},
		{math.MaxInt32, math.MaxInt32},
		{math.MaxInt, math.MaxInt32},
	} {
		if got := clampUIACount(tc.in); got != tc.want {
			t.Errorf("clampUIACount(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}

	// 2. Rect half-open containment and DPI round-trip / overflow rejection.
	r := uiaRectF{x: 10, y: 20, w: 30, h: 40}
	if !r.contains(10, 20) || !r.contains(39.9, 59.9) || r.contains(40, 20) || r.contains(10, 60) ||
		r.contains(math.NaN(), 25) || (uiaRectF{}).contains(0, 0) ||
		(uiaRectF{x: 1e308, w: 1e308, h: 10}).contains(1e308, 0) {
		t.Fatal("uiaRectF.contains boundary mismatch")
	}
	if _, _, _, _, ok := uiaClientToScreenRect(uiaRectF{}, 10, 20, 1.5); ok {
		t.Fatal("empty rect should fail client-to-screen")
	}
	if _, _, _, _, ok := uiaClientToScreenRect(uiaRectF{x: 1, y: 2, w: math.MaxFloat64, h: 10}, 0, 0, 2); ok {
		t.Fatal("overflowing rect should fail client-to-screen")
	}
	if _, _, _, _, ok := uiaClientToScreenRect(uiaRectF{x: 1e308, w: 1e308, h: 10}, 0, 0, 1); ok {
		t.Fatal("far-edge overflowing rect should fail client-to-screen")
	}
	l, top, w, h, ok := uiaClientToScreenRect(r, 100, 200, 1.5)
	if !ok || l != 115 || top != 230 || w != 45 || h != 60 {
		t.Fatalf("client-to-screen(1.5) = (%v,%v,%v,%v,%v), want (115,230,45,60,true)", l, top, w, h, ok)
	}
	if _, _, ok := uiaScreenToClientPoint(math.NaN(), 0, 0, 0, 1); ok {
		t.Fatal("NaN screen point should fail")
	}
	if _, _, ok := uiaScreenToClientPoint(math.MaxFloat64, 0, 0, 0, 1e-300); ok {
		t.Fatal("overflowing screen-to-client should fail")
	}
	cx, cy, ok := uiaScreenToClientPoint(115, 230, 100, 200, 1.5)
	if !ok || cx != 10 || cy != 20 {
		t.Fatalf("screen-to-client(1.5) = (%v,%v,%v), want (10,20,true)", cx, cy, ok)
	}

	// 3. uiaComputeNodeGeom: root fallback, invalid rect, scroller clip, overflow,
	// invisible scroller blocking nested scroller resurrection, and non-scroller passthrough.
	client := uiaRectF{w: 200, h: 100}
	rootCB, rootOff, rootClip, _, _ := uiaComputeNodeGeom(&platform.AXNode{Role: "window"}, true, client, uiaClip{}, 0, 0)
	if rootOff || rootCB != client || rootClip.active {
		t.Fatalf("root fallback geom = (%+v, %v, %+v)", rootCB, rootOff, rootClip)
	}
	_, badOff, badClip, _, _ := uiaComputeNodeGeom(&platform.AXNode{Role: "group", X: float32(math.NaN()), W: 10, H: 10, Scroller: true}, false, client, uiaClip{}, 0, 0)
	if !badOff || !badClip.active || badClip.rect != (axplan.Rect{}) {
		t.Fatalf("invalid scroller geom = (off=%v, clip=%+v)", badOff, badClip)
	}
	ovCB, ovOff, _, _, _ := uiaComputeNodeGeom(&platform.AXNode{Role: "button", X: float32(math.MaxFloat32 / 2), Y: 10, W: 20, H: 20}, false, client, uiaClip{}, float32(math.MaxFloat32), 0)
	if !ovOff || !ovCB.empty() {
		t.Fatalf("overflowing shifted bounds should mark offscreen with empty bounds: cb=%+v off=%v", ovCB, ovOff)
	}
	_, offClip, _, _, _ := uiaComputeNodeGeom(&platform.AXNode{Role: "button", X: 250, Y: 10, W: 20, H: 20}, false, client, uiaClip{}, 0, 0)
	if !offClip {
		t.Fatal("button outside clientRect should mark offscreen")
	}
	_, clippedOff, _, _, _ := uiaComputeNodeGeom(&platform.AXNode{Role: "button", X: 0, Y: 0, W: 10, H: 10}, false, client, uiaClip{rect: axplan.Rect{X: 50, Y: 50, W: 20, H: 20}, active: true}, 0, 0)
	if !clippedOff {
		t.Fatal("button disjoint from active clip should mark offscreen")
	}
	_, scOff, scClip, scDX, scDY := uiaComputeNodeGeom(&platform.AXNode{Role: "scrollarea", X: 10, Y: 20, W: 80, H: 50, ShiftX: -5, ShiftY: -15, Scroller: true}, false, client, uiaClip{}, 0, 0)
	if scOff || !scClip.active || scClip.rect != (axplan.Rect{X: 15, Y: 35, W: 80, H: 50}) || scDX != -5 || scDY != -15 {
		t.Fatalf("scroller geom = (off=%v, clip=%+v, d=(%v,%v))", scOff, scClip, scDX, scDY)
	}
	// Child scroller fully scrolled out must propagate active=true, empty rect.
	_, hiddenScOff, hiddenScClip, _, _ := uiaComputeNodeGeom(&platform.AXNode{Role: "scrollarea", X: 0, Y: 0, W: 10, H: 10, Scroller: true}, false, client, scClip, scDX, scDY)
	if !hiddenScOff || !hiddenScClip.active || hiddenScClip.rect != (axplan.Rect{}) {
		t.Fatalf("hidden nested scroller geom = (off=%v, clip=%+v)", hiddenScOff, hiddenScClip)
	}

	// 4. uiaPlanGridGetItem: nil table, out-of-range, unrealized, retired, live.
	if _, hr := uiaPlanGridGetItem(nil, 0, 0); hr != uiaEInvalidArg {
		t.Fatalf("nil table hr=%#x, want E_INVALIDARG", hr)
	}
	live := &uiaNodeRecord{}
	ret := &uiaNodeRecord{retired: true}
	tbl := &uiaTableState{
		rowCount: 3,
		colCount: 2,
		cells: map[uiaGridCoord]*uiaNodeRecord{
			{0, 0}: live,
			{1, 0}: ret,
		},
	}
	if _, hr := uiaPlanGridGetItem(tbl, -1, 0); hr != uiaEInvalidArg {
		t.Fatalf("neg row hr=%#x, want E_INVALIDARG", hr)
	}
	if _, hr := uiaPlanGridGetItem(tbl, 3, 0); hr != uiaEInvalidArg {
		t.Fatalf("oob row hr=%#x, want E_INVALIDARG", hr)
	}
	if _, hr := uiaPlanGridGetItem(tbl, 2, 1); hr != hrUIAElementNotAvailable {
		t.Fatalf("unrealized hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if _, hr := uiaPlanGridGetItem(tbl, 1, 0); hr != hrUIAElementNotAvailable {
		t.Fatalf("retired hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if got, hr := uiaPlanGridGetItem(tbl, 0, 0); hr != 0 || got != live {
		t.Fatalf("live item = (%v, %#x), want (%v, 0)", got, hr, live)
	}

	// 5. Window state sync, visual/interaction mapping, and action planners.
	var ws uiaWindowSyncState
	if !ws.markDirtyIfChanged(0, 2) || !ws.dirty {
		t.Fatal("unsynced markDirtyIfChanged should mark dirty")
	}
	ws.lockBaseline(0, 2)
	if ws.markDirtyIfChanged(0, 2) || ws.dirty {
		t.Fatal("same state should not mark dirty")
	}
	if !ws.markDirtyIfChanged(1, 2) || !ws.dirty {
		t.Fatal("changed visual state should mark dirty")
	}
	if ws.effectiveVisual(uiaWindowVisualNormal) != uiaWindowVisualNormal {
		t.Fatal("effectiveVisual should return current state when nothing pending")
	}
	if !ws.queueVisual(uiaWindowVisualMaximized) {
		t.Fatal("first queueVisual should request post")
	}
	if ws.queueVisual(uiaWindowVisualNormal) {
		t.Fatal("second queueVisual should coalesce without extra post")
	}
	if ws.effectiveVisual(uiaWindowVisualMaximized) != uiaWindowVisualNormal {
		t.Fatal("effectiveVisual should return coalesced pending target")
	}
	ws.lockBaseline(uiaWindowVisualNormal, 2)
	if !ws.hasPendingVisual || ws.pendingVisual != uiaWindowVisualNormal {
		t.Fatal("lockBaseline should preserve pending visual target")
	}
	if target, ok := ws.takePendingVisual(); !ok || target != uiaWindowVisualNormal {
		t.Fatalf("takePendingVisual = (%d, %v), want (0, true)", target, ok)
	}
	if _, ok := ws.takePendingVisual(); ok {
		t.Fatal("second takePendingVisual should report empty")
	}
	if uiaWindowVisualState(true, true, true) != uiaWindowVisualMinimized ||
		uiaWindowVisualState(false, false, true) != uiaWindowVisualMaximized ||
		uiaWindowVisualState(false, true, false) != uiaWindowVisualMaximized ||
		uiaWindowVisualState(false, false, false) != uiaWindowVisualNormal {
		t.Fatal("uiaWindowVisualState precedence mismatch")
	}
	if uiaWindowInteractionState(true) != uiaWindowInteractionBlockedByModal ||
		uiaWindowInteractionState(false) != uiaWindowInteractionReady {
		t.Fatal("uiaWindowInteractionState mismatch")
	}
	if _, hr := uiaPlanWindowSetVisualState(9, false, false, false, 0, true, true); hr != uiaEInvalidArg {
		t.Fatalf("bad enum hr=%#x", hr)
	}
	if _, hr := uiaPlanWindowSetVisualState(9, true, true, true, 0, false, false); hr != uiaEInvalidArg {
		t.Fatalf("bad enum must precede panel/hidden/modal L4: hr=%#x", hr)
	}
	if _, hr := uiaPlanWindowSetVisualState(1, true, false, false, 0, true, true); hr != uiaEInvalidOperation {
		t.Fatalf("panel hr=%#x", hr)
	}
	if _, hr := uiaPlanWindowSetVisualState(1, false, true, false, 0, true, true); hr != uiaEInvalidOperation {
		t.Fatalf("hidden hr=%#x", hr)
	}
	if _, hr := uiaPlanWindowSetVisualState(1, false, false, true, 0, true, true); hr != uiaEInvalidOperation {
		t.Fatalf("modalBlocked hr=%#x", hr)
	}
	if noop, hr := uiaPlanWindowSetVisualState(1, false, false, false, 1, false, false); !noop || hr != 0 {
		t.Fatalf("idempotent = (%v, %#x)", noop, hr)
	}
	if _, hr := uiaPlanWindowSetVisualState(1, false, false, false, 0, false, true); hr != uiaEInvalidOperation {
		t.Fatalf("cannot maximize hr=%#x", hr)
	}
	if _, hr := uiaPlanWindowSetVisualState(2, false, false, false, 0, true, false); hr != uiaEInvalidOperation {
		t.Fatalf("cannot minimize hr=%#x", hr)
	}
	if noop, hr := uiaPlanWindowSetVisualState(1, false, false, false, 0, true, true); noop || hr != 0 {
		t.Fatalf("valid maximize = (%v, %#x)", noop, hr)
	}
	if uiaPlanWindowClose(true) != uiaEInvalidOperation || uiaPlanWindowClose(false) != 0 {
		t.Fatal("uiaPlanWindowClose mismatch")
	}
	if _, hr := uiaPlanWindowWaitForInputIdle(-1, false); hr != uiaEInvalidArg {
		t.Fatalf("negative ms hr=%#x", hr)
	}
	if idle, hr := uiaPlanWindowWaitForInputIdle(100, false); !idle || hr != 0 {
		t.Fatalf("not in frame = (%v, %#x)", idle, hr)
	}
	if idle, hr := uiaPlanWindowWaitForInputIdle(0, true); idle || hr != 0 {
		t.Fatalf("in frame = (%v, %#x)", idle, hr)
	}
}

func TestUIATreeHitTestTablePlanAndPersistentRootMask(t *testing.T) {
	// 1. Hit testing: non-scroller parent does not clip popup, scroller prunes,
	// offscreen node is skipped, reverse paint order picks top sibling.
	tree := newUIATree()
	tree.rootPatternMask = uiaNodeRootMask | (1 << uiaSlotWindow)
	tree.root.patternMask = tree.rootPatternMask

	tree.apply(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "zero-grp", Role: "group", Label: "Wrap", X: 0, Y: 0, W: 0, H: 0, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "popup", Role: "button", Label: "Pop", X: 50, Y: 50, W: 60, H: 30, Checked: -1},
					{ID: "popup-top", Role: "button", Label: "Top", X: 70, Y: 50, W: 40, H: 30, Checked: -1},
				},
			},
			{
				ID: "sc", Role: "scrollarea", X: 200, Y: 10, W: 100, H: 50, ShiftY: -100, Scroller: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "sc-in", Role: "button", Label: "In", X: 210, Y: 110, W: 40, H: 20, Checked: -1},
					{ID: "sc-out", Role: "button", Label: "Out", X: 210, Y: 10, W: 40, H: 20, Checked: -1},
				},
			},
			{ID: "above", Role: "button", Label: "Above", X: 20, Y: -20, W: 60, H: 15, Checked: -1},
			{ID: "straddle", Role: "button", Label: "Straddle", X: 10, Y: -20, W: 40, H: 40, Checked: -1},
		},
	}, 400, 300, false, true)

	if tree.root.patternMask != uiaNodeRootMask|(1<<uiaSlotWindow) {
		t.Fatalf("apply lost rootPatternMask: %#x", tree.root.patternMask)
	}
	if hit := tree.hitTest(80, 60); hit == nil || hit.key.id != "popup-top" {
		t.Fatalf("hit(80,60) = %v, want popup-top", hit)
	}
	if hit := tree.hitTest(55, 60); hit == nil || hit.key.id != "popup" {
		t.Fatalf("hit(55,60) = %v, want popup", hit)
	}
	if hit := tree.hitTest(220, 20); hit == nil || hit.key.id != "sc-in" {
		t.Fatalf("hit(220,20) = %v, want sc-in", hit)
	}
	if hit := tree.hitTest(220, -90); hit != nil {
		t.Fatalf("hit outside scroller/client = %v, want nil", hit)
	}
	if hit := tree.hitTest(30, -10); hit != nil {
		t.Fatalf("offscreen/outside-client hit(30,-10) = %v, want nil", hit)
	}
	if hit := tree.hitTest(math.NaN(), 10); hit != nil {
		t.Fatalf("NaN hitTest = %v, want nil", hit)
	}
	tree.apply(nil, 400, 300, false, false)
	if tree.root.patternMask != uiaNodeRootMask|(1<<uiaSlotWindow) {
		t.Fatalf("clearSubtree lost rootPatternMask: %#x", tree.root.patternMask)
	}

	// 2. TablePlan integration: sparse coordinates, saturation, second list isolation,
	// wrapper Multiselectable rollup, nested table isolation, and diff events 30060/30062..30065.
	huge := math.MaxInt
	colHuge := math.MaxInt
	rowIdx0, rowIdx2 := 0, 2
	colIdx1 := 1
	tree2 := newUIATree()
	buildTable := func(multi bool, extraRow bool, shiftCol bool) *platform.AXNode {
		cPos := 0
		if shiftCol {
			cPos = 1
		}
		rows := []*platform.AXNode{
			{
				ID: "r1", Role: "row", RowIndex: &rowIdx2, Selected: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "c1", Role: "cell", ColumnIndex: &cPos, Checked: -1},
					{ID: "c-huge", Role: "cell", ColumnIndex: &colHuge, Checked: -1},
					{ID: "c-nest", Role: "cell", ColumnIndex: &colIdx1, Checked: -1, Children: []*platform.AXNode{
						{ID: "sub-tbl", Role: "table", Checked: -1, Children: []*platform.AXNode{
							{ID: "sub-r", Role: "row", RowIndex: &rowIdx0, Checked: -1, Children: []*platform.AXNode{
								{ID: "sub-c", Role: "cell", Checked: -1},
							}},
						}},
					}},
				},
			},
		}
		if extraRow {
			r3 := 3
			rows = append(rows, &platform.AXNode{
				ID: "r3", Role: "row", RowIndex: &r3, Checked: -1,
				Children: []*platform.AXNode{{ID: "c3", Role: "cell", Checked: -1}},
			})
		}
		return &platform.AXNode{
			ID: "win", Role: "window", W: 600, H: 400, Checked: -1,
			Children: []*platform.AXNode{
				{
					ID: "tbl", Role: "table", RowCount: &huge, ColumnCount: &colHuge, Checked: -1,
					Children: []*platform.AXNode{
						{ID: "hdr-row", Role: "row", Checked: -1, Children: []*platform.AXNode{
							{ID: "ch0", Role: "columnheader", Label: "A", Checked: -1},
							{ID: "ch1", Role: "columnheader", Label: "B", Checked: -1},
						}},
						{ID: "tlist1", Role: "list", Multiselectable: multi, Checked: -1, Children: rows},
						{ID: "tlist2", Role: "list", Label: "Second", Checked: -1, Children: []*platform.AXNode{
							{ID: "tlist2-row", Role: "row", Actions: []string{"select"}, Checked: -1},
						}},
					},
				},
				{
					ID: "lb", Role: "listbox", Checked: -1,
					Children: []*platform.AXNode{
						{ID: "lb-wrap", Role: "group", Multiselectable: multi, Checked: -1, Children: []*platform.AXNode{
							{ID: "lb-opt", Role: "option", Selected: true, Checked: -1},
						}},
					},
				},
			},
		}
	}
	tree2.apply(buildTable(false, false, false), 600, 400, false, true)
	tblRec := tree2.nodes[uiaNodeKey{id: "tbl"}]
	if tblRec.table == nil || tblRec.table.rowCount != math.MaxInt32 || tblRec.table.colCount != math.MaxInt32 {
		t.Fatalf("table counts not saturated: %+v", tblRec.table)
	}
	if len(tblRec.table.colHeaders) != 2 || len(tblRec.table.colHeadersByCol[0]) != 1 || tblRec.table.colHeadersByCol[0][0].key.id != "ch0" {
		t.Fatalf("column headers unexpected: headers=%v byCol=%v", tblRec.table.colHeaders, tblRec.table.colHeadersByCol)
	}
	if tree2.nodes[uiaNodeKey{id: "c-huge"}].gridItem != nil {
		t.Fatal("out-of-int32 cell should not get gridItem")
	}
	if t2 := tree2.nodes[uiaNodeKey{id: "tlist2"}]; !t2.props.isControl || t2.patternMask&(1<<uiaSlotSelection) == 0 {
		t.Fatalf("second list inside table wrongly treated as passthrough: isControl=%v mask=%#x", t2.props.isControl, t2.patternMask)
	}
	if subC := tree2.nodes[uiaNodeKey{id: "sub-c"}]; subC.gridItem == nil || subC.gridItem.table != tree2.nodes[uiaNodeKey{id: "sub-tbl"}] {
		t.Fatalf("nested table cell bound to wrong table: %+v", subC.gridItem)
	}
	if tree2.nodes[uiaNodeKey{id: "tbl"}].canSelectMultiple || tree2.nodes[uiaNodeKey{id: "lb"}].canSelectMultiple {
		t.Fatal("unexpected canSelectMultiple=true before wrapper flip")
	}
	// Flip wrapper Multiselectable and cell column; verify PropertyChanged events 30060/30065.
	_, evs := tree2.apply(buildTable(true, true, true), 600, 400, false, false)
	if !tree2.nodes[uiaNodeKey{id: "tbl"}].canSelectMultiple || !tree2.nodes[uiaNodeKey{id: "lb"}].canSelectMultiple {
		t.Fatal("wrapper Multiselectable did not roll up to containers")
	}
	var saw30060, saw30065 bool
	for _, ev := range evs {
		if ev.kind == uiaEventProperty && ev.propID == uiaPropSelectionCanSelectMultiple && ev.sender.key.id == "tbl" {
			saw30060 = true
		}
		if ev.kind == uiaEventProperty && ev.propID == uiaPropGridItemColumn && ev.sender.key.id == "c1" {
			saw30065 = true
		}
	}
	if !saw30060 || !saw30065 {
		t.Fatalf("missing table/selection prop events: saw30060=%v saw30065=%v", saw30060, saw30065)
	}
	// Verify uiaResetNodeLinks clears selectedItems/table/gridItem/canSelectMultiple/isScroller.
	tblRec.isScroller = true
	uiaResetNodeLinks(tblRec)
	if len(tblRec.selectedItems) != 0 || tblRec.table != nil || tblRec.gridItem != nil || tblRec.canSelectMultiple || tblRec.isScroller {
		t.Fatalf("uiaResetNodeLinks left stale fields: %+v", tblRec)
	}
	// Verify direct-constructed uiaCollectionContext fallback (nil tablePlan).
	if !uiaIsPassthroughList(&platform.AXNode{Role: "list"}, uiaCollectionContext{kind: uiaCollTable}) {
		t.Fatal("nil tablePlan fallback should treat table direct list as passthrough")
	}
	if !uiaIsTablePassthroughWrapper(&platform.AXNode{Role: "rowgroup"}, uiaCollectionContext{kind: uiaCollTable}) {
		t.Fatal("nil tablePlan fallback should treat rowgroup as wrapper")
	}

	// 3. Dynamic non-saturated table diff: verify all 5 property events
	// (30060, 30062, 30063, 30064, 30065) with exact oldVal/newVal payloads,
	// plus sibling Multiselectable wrapper rollup.
	dynTree := newUIATree()
	buildDyn := func(rc, cc, rIdx, cIdx int, multi bool) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 600, H: 400, Checked: -1,
			Children: []*platform.AXNode{
				{
					ID: "dtbl", Role: "table", RowCount: &rc, ColumnCount: &cc, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "drow", Role: "row", RowIndex: &rIdx, Selected: true, Checked: -1,
							Children: []*platform.AXNode{
								{ID: "dcell", Role: "cell", ColumnIndex: &cIdx, Checked: -1},
							},
						},
						{
							ID: "dw", Role: "group", Multiselectable: multi, Checked: -1,
							Children: []*platform.AXNode{{ID: "drow2", Role: "row", Checked: -1}},
						},
					},
				},
			},
		}
	}
	dynTree.apply(buildDyn(2, 2, 1, 0, false), 600, 400, false, true)
	_, dynEvs := dynTree.apply(buildDyn(3, 3, 2, 1, true), 600, 400, false, false)
	dtblRec := dynTree.nodes[uiaNodeKey{id: "dtbl"}]
	if !dtblRec.canSelectMultiple {
		t.Fatal("sibling wrapper Multiselectable did not roll up to dtbl")
	}
	drowPat := dynTree.nodes[uiaNodeKey{id: "drow"}].pat
	if dtblRec.canSelectMultiple {
		drowPat.inMultiselectable = true
	}
	if _, _, hr := uiaPlanAddToSelection(&drowPat, "drow", true, 2); hr != 0 {
		t.Fatalf("sibling-wrapper multi table rejected AddToSelection: hr=%#x", hr)
	}
	wantProps := map[int32]struct {
		id     string
		oldVal uiaPropValue
		newVal uiaPropValue
	}{
		uiaPropSelectionCanSelectMultiple: {"dtbl", uiaBoolProp(false), uiaBoolProp(true)},
		uiaPropGridRowCount:               {"dtbl", uiaI4Prop(2), uiaI4Prop(3)},
		uiaPropGridColumnCount:            {"dtbl", uiaI4Prop(2), uiaI4Prop(3)},
		uiaPropGridItemRow:                {"dcell", uiaI4Prop(1), uiaI4Prop(2)},
		uiaPropGridItemColumn:             {"dcell", uiaI4Prop(0), uiaI4Prop(1)},
	}
	gotProps := make(map[int32]uiaQueuedEvent)
	for _, ev := range dynEvs {
		if ev.kind == uiaEventProperty {
			gotProps[ev.propID] = ev
		}
	}
	for pid, want := range wantProps {
		ev, ok := gotProps[pid]
		if !ok {
			t.Fatalf("missing PropertyChanged event %d in %+v", pid, dynEvs)
		}
		if ev.sender.key.id != want.id || ev.oldVal != want.oldVal || ev.newVal != want.newVal {
			t.Fatalf("event %d mismatch: got sender=%q old=%+v new=%+v, want %+v",
				pid, ev.sender.key.id, ev.oldVal, ev.newVal, want)
		}
	}
}

func TestUIAWebHostCutoutHitTesting(t *testing.T) {
	// Rect cutout, rounded cutout corners vs arc interior, invisible/empty skip,
	// and reverse Z-order fallback when the top host has a hole over a solid lower host.
	r := rect{left: 10, top: 20, right: 110, bottom: 120}
	if uiaPointInRoundedRect(rect{}, 0, 0, 0) {
		t.Fatal("empty rect must return false")
	}
	if uiaPointInRoundedRect(r, 0, 9, 20) || uiaPointInRoundedRect(r, 0, 110, 20) ||
		uiaPointInRoundedRect(r, 0, 10, 19) || uiaPointInRoundedRect(r, 0, 10, 120) {
		t.Fatal("half-open boundary rejected incorrectly")
	}
	if !uiaPointInRoundedRect(r, 0, 10, 20) || !uiaPointInRoundedRect(r, 0, 109, 119) {
		t.Fatal("rectangle interior missed")
	}
	// Rounded hole radius=20 on 100x100 rect at (10,20)-(110,120):
	// extreme outer corners stay outside the rounded hole; arc interior is inside.
	for _, tc := range []struct {
		name string
		x, y int32
		want bool
	}{
		{"top-left-corner-out", 10, 20, false},
		{"top-right-corner-out", 109, 20, false},
		{"bottom-left-corner-out", 10, 119, false},
		{"bottom-right-corner-out", 109, 119, false},
		{"top-left-arc-in", 25, 35, true},
		{"top-right-arc-in", 95, 35, true},
		{"bottom-left-arc-in", 25, 105, true},
		{"bottom-right-arc-in", 95, 105, true},
		{"center-in", 60, 70, true},
	} {
		if got := uiaPointInRoundedRect(r, 20, tc.x, tc.y); got != tc.want {
			t.Errorf("%s (%d,%d) = %v, want %v", tc.name, tc.x, tc.y, got, tc.want)
		}
	}
	// Oversized radius clamps to half the smallest dimension.
	if uiaPointInRoundedRect(rect{left: 0, top: 0, right: 20, bottom: 20}, 99, 0, 0) {
		t.Fatal("clamped rounded circle should exclude pixel (0,0)")
	}
	if !uiaPointInRoundedRect(rect{left: 0, top: 0, right: 20, bottom: 20}, 99, 10, 10) {
		t.Fatal("clamped rounded circle should include center (10,10)")
	}
	// Odd-diameter 15x15 hole (diameter=15, half-pixel center at 7.5,7.5).
	odd := rect{left: 0, top: 0, right: 15, bottom: 15}
	for _, tc := range []struct {
		name string
		x, y int32
		want bool
	}{
		{"odd-corner-out", 0, 0, false},
		{"odd-near-arc-out", 1, 2, false},
		{"odd-left-mid-in", 0, 7, true},
		{"odd-top-mid-in", 7, 0, true},
		{"odd-right-mid-in", 14, 7, true},
		{"odd-bottom-mid-in", 7, 14, true},
		{"odd-center-in", 7, 7, true},
	} {
		if got := uiaPointInRoundedRect(odd, 10, tc.x, tc.y); got != tc.want {
			t.Errorf("%s (%d,%d) = %v, want %v", tc.name, tc.x, tc.y, got, tc.want)
		}
	}

	hidden := uiaWebHostSnapshot{id: "h", visible: false, boundsPx: rect{0, 0, 300, 300}}
	empty := uiaWebHostSnapshot{id: "e", visible: true}
	lower := uiaWebHostSnapshot{
		id:       "low",
		visible:  true,
		boundsPx: rect{left: 50, top: 50, right: 150, bottom: 150},
	}
	upper := uiaWebHostSnapshot{
		id:         "top",
		visible:    true,
		boundsPx:   rect{left: 0, top: 0, right: 200, bottom: 200},
		holePx:     rect{left: 20, top: 20, right: 180, bottom: 180},
		holeRadius: 10,
	}
	if uiaPointCoveredByWebHost(hidden, 10, 10) || uiaPointCoveredByWebHost(empty, 10, 10) {
		t.Fatal("hidden/empty host must not cover points")
	}
	if uiaPointCoveredByWebHost(lower, 10, 10) {
		t.Fatal("outside lower bounds must not cover")
	}
	// Outside upper hole: covered by upper.
	if !uiaPointCoveredByWebHost(upper, 10, 10) {
		t.Fatal("solid border of upper host must cover")
	}
	// Inside upper rounded corner pixel (outside arc, so solid border): covered by upper.
	if !uiaPointCoveredByWebHost(upper, 20, 20) {
		t.Fatal("pixel outside rounded cutout corner must stay covered")
	}
	// Inside upper hole, outside lower: penetrates to ambi overlay.
	if uiaAnyWebHostCoversPoint([]uiaWebHostSnapshot{lower, upper}, 35, 35) {
		t.Fatal("point inside upper hole outside lower must pass through")
	}
	// Inside upper hole, inside solid lower: falls back to lower host.
	if !uiaAnyWebHostCoversPoint([]uiaWebHostSnapshot{lower, upper}, 100, 100) {
		t.Fatal("point inside upper hole over solid lower must remain covered")
	}
	// Outside both hosts: penetrates.
	if uiaAnyWebHostCoversPoint([]uiaWebHostSnapshot{hidden, empty, lower, upper}, 250, 250) {
		t.Fatal("point outside all hosts must pass through")
	}
}
