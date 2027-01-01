package axplan_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

type stubHandler struct {
	state platform.TextState
	ok    bool
}

func (h *stubHandler) Frame(info platform.FrameInfo)        {}
func (h *stubHandler) Resized(width, height, scale float32) {}
func (h *stubHandler) StateChanged()                        {}
func (h *stubHandler) Moved()                               {}
func (h *stubHandler) TitleBarChanged()                     {}
func (h *stubHandler) WindowRegionAt(x, y float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (h *stubHandler) Pointer(e platform.PointerEvent)         {}
func (h *stubHandler) Scroll(e platform.ScrollEvent)           {}
func (h *stubHandler) Key(e platform.KeyEvent) bool            { return false }
func (h *stubHandler) Text(text string)                        {}
func (h *stubHandler) Preedit(e platform.PreeditEvent)         {}
func (h *stubHandler) IMECommit(e platform.IMECommitEvent)     {}
func (h *stubHandler) ReplaceText(start, end int, text string) {}
func (h *stubHandler) SelectText(start, end int)               {}
func (h *stubHandler) TextState() (platform.TextState, bool)   { return h.state, h.ok }
func (h *stubHandler) TextRect(start, end int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (h *stubHandler) TextIndexAt(x, y float32) int   { return -1 }
func (h *stubHandler) FocusChanged(focused bool)      {}
func (h *stubHandler) VisibilityChanged(visible bool) {}
func (h *stubHandler) CloseRequested() bool           { return true }
func (h *stubHandler) Closed()                        {}
func (h *stubHandler) AXAction(id, action string)     {}
func (h *stubHandler) HostEvent(id string, ev any)    {}

type focusAwareStubHandler struct {
	stubHandler
	focusedID string
}

func (h *focusAwareStubHandler) TextInputFocused(id string) bool {
	return h.focusedID == id
}

func TestIsTableContainerAndCellRoles(t *testing.T) {
	for _, r := range []string{"table", "treegrid", "grid"} {
		if !axplan.IsTableContainerRole(r) {
			t.Errorf("IsTableContainerRole(%q) = false, want true", r)
		}
	}
	for _, r := range []string{"", "list", "listbox", "row", "group"} {
		if axplan.IsTableContainerRole(r) {
			t.Errorf("IsTableContainerRole(%q) = true, want false", r)
		}
	}
	for _, r := range []string{"cell", "gridcell", "columnheader"} {
		if !axplan.IsTableCellRole(r) {
			t.Errorf("IsTableCellRole(%q) = false, want true", r)
		}
	}
	if axplan.IsTableCellRole("row") {
		t.Error("IsTableCellRole(\"row\") = true, want false")
	}
}

func TestPlanTableNilAndEmpty(t *testing.T) {
	got := axplan.PlanTable(nil)
	if len(got.Children) != 0 || got.RowCount != 0 || got.ColumnCount != 0 || got.Focused {
		t.Fatalf("PlanTable(nil) = %+v, want zero value", got)
	}
	empty := &platform.AXNode{Role: "grid", GridView: true}
	got = axplan.PlanTable(empty)
	if !got.GridView || len(got.Children) != 0 || got.RowCount != 0 || got.ColumnCount != 0 {
		t.Fatalf("PlanTable(empty grid) = %+v", got)
	}
}

func TestPlanTableWrappersHeadersVirtualizedAndFocusProjection(t *testing.T) {
	h1 := &platform.AXNode{ID: "h1", Role: "columnheader"}
	h2 := &platform.AXNode{ID: "h2", Role: "columnheader", ColumnIndex: new(2)}
	headerRow := &platform.AXNode{ID: "hr", Role: "row", Children: []*platform.AXNode{h1, nil, h2}}

	rowA := &platform.AXNode{ID: "r1", Role: "row", RowIndex: new(10), Selected: true, Children: []*platform.AXNode{
		{Role: "cell"}, {Role: "gridcell"}, {Role: "cell"},
	}}
	rowB := &platform.AXNode{ID: "r2", Role: "row", Index: new(12), Children: []*platform.AXNode{
		{Role: "cell"}, {Role: "cell"},
	}}
	rowC := &platform.AXNode{ID: "r3", Role: "row"}
	nestedList := &platform.AXNode{ID: "extra-list", Role: "list"}
	plainGroup := &platform.AXNode{ID: "plain-group", Role: "group", Children: []*platform.AXNode{{ID: "btn", Role: "button"}}}
	otherNode := &platform.AXNode{ID: "note", Role: "statictext"}
	rowGroup := &platform.AXNode{ID: "rg", Role: "rowgroup", Children: []*platform.AXNode{rowA, nil, rowB, rowC, nestedList}}
	dataList := &platform.AXNode{
		ID:       "data",
		Role:     "list",
		Focused:  true,
		Count:    new(50),
		Children: []*platform.AXNode{rowGroup},
	}
	scroll := &platform.AXNode{ID: "sc", Role: "scrollarea", Children: []*platform.AXNode{nil, dataList}}
	headerWrap := &platform.AXNode{ID: "hw", Role: "group", Children: []*platform.AXNode{headerRow}}
	table := &platform.AXNode{
		ID:       "tbl",
		Role:     "table",
		GridView: true,
		Children: []*platform.AXNode{nil, headerWrap, plainGroup, scroll, otherNode},
	}

	plan := axplan.PlanTable(table)
	if !plan.GridView {
		t.Fatal("expected GridView=true")
	}
	if plan.HeaderCount != 1 {
		t.Fatalf("HeaderCount = %d, want 1", plan.HeaderCount)
	}
	if plan.RowCount != 51 {
		t.Fatalf("RowCount = %d, want 51 (1 header + dataList.Count=50)", plan.RowCount)
	}
	if plan.ColumnCount != 3 {
		t.Fatalf("ColumnCount = %d, want 3", plan.ColumnCount)
	}
	if len(plan.ColumnHeaders) != 2 || plan.ColumnHeaderIndices[h1] != 0 || plan.ColumnHeaderIndices[h2] != 2 {
		t.Fatalf("unexpected column headers: %+v indices=%+v", plan.ColumnHeaders, plan.ColumnHeaderIndices)
	}
	if _, ok := plan.Wrappers[headerWrap]; !ok {
		t.Fatal("expected headerWrap in Wrappers")
	}
	if _, ok := plan.Wrappers[scroll]; !ok {
		t.Fatal("expected scroll in Wrappers")
	}
	if _, ok := plan.Wrappers[rowGroup]; !ok {
		t.Fatal("expected rowGroup in Wrappers")
	}
	if _, ok := plan.Wrappers[plainGroup]; ok {
		t.Fatal("plainGroup without table content must not be unwrapped")
	}
	if plan.DataList != dataList || !plan.DataListFocused || plan.DataListMultiselectable || !plan.TrackSelection {
		t.Fatalf("unexpected dataList aggregation: %+v", plan)
	}
	if !plan.Focused || plan.FocusActiveID != "r1" {
		t.Fatalf("focus projection = (%v, %q), want (true, \"r1\")", plan.Focused, plan.FocusActiveID)
	}
	if got := plan.RowPos[headerRow]; got != (axplan.CellPos{HasRow: true, Row: 0}) {
		t.Fatalf("headerRow pos = %+v", got)
	}
	if got := plan.RowPos[rowA]; got != (axplan.CellPos{HasRow: true, Row: 10}) {
		t.Fatalf("rowA pos = %+v, want Row=10", got)
	}
	if got := plan.RowPos[rowB]; got != (axplan.CellPos{HasRow: true, Row: 13}) {
		t.Fatalf("rowB pos = %+v, want Row=13 (headerCount+Index)", got)
	}
	if got := plan.RowPos[rowC]; got != (axplan.CellPos{HasRow: true, Row: 3}) {
		t.Fatalf("rowC pos = %+v, want Row=3 (headerCount+dataSeq)", got)
	}
	if len(plan.Children) != 7 {
		t.Fatalf("len(Children) = %d, want 7 (header, plainGroup, rowA, rowB, rowC, nestedList, otherNode)", len(plan.Children))
	}
}

func TestPlanTableCountsAndFocusEdgeCases(t *testing.T) {
	// Explicit RowCount/ColumnCount larger than observed are honored; smaller ones lift to observed.
	table := &platform.AXNode{
		Role:               "treegrid",
		Focused:            true,
		ActiveDescendantID: "direct-active",
		RowCount:           new(100),
		ColumnCount:        new(1),
		Children: []*platform.AXNode{
			{Role: "row", Children: []*platform.AXNode{{Role: "cell"}, {Role: "cell"}}},
			{Role: "row", Children: []*platform.AXNode{{Role: "cell"}}},
		},
	}
	plan := axplan.PlanTable(table)
	if plan.RowCount != 100 || plan.ColumnCount != 2 {
		t.Fatalf("counts = (%d, %d), want (100, 2)", plan.RowCount, plan.ColumnCount)
	}
	if !plan.Focused || plan.FocusActiveID != "direct-active" {
		t.Fatalf("table focus = (%v, %q)", plan.Focused, plan.FocusActiveID)
	}

	// table.Count fallback and multiple selected rows suppress single-row projection.
	multiSel := &platform.AXNode{
		Role:  "table",
		Count: new(8),
		Children: []*platform.AXNode{
			{Role: "list", Focused: true, Children: []*platform.AXNode{
				{ID: "r1", Role: "row", Selected: true},
				{ID: "r2", Role: "row", Selected: true},
			}},
		},
	}
	plan = axplan.PlanTable(multiSel)
	if plan.RowCount != 8 || !plan.Focused || plan.FocusActiveID != "" {
		t.Fatalf("multiSel plan = rowCount=%d focused=%v active=%q", plan.RowCount, plan.Focused, plan.FocusActiveID)
	}

	// Implicit rowCount fallback when no explicit count or dataList.Count exists.
	// Explicit ActiveDescendantID on dataList disables TrackSelection.
	activeList := &platform.AXNode{
		Role: "table",
		Children: []*platform.AXNode{
			{Role: "list", Focused: true, ActiveDescendantID: "opt-2", Children: []*platform.AXNode{
				{ID: "r1", Role: "row", Selected: true},
			}},
		},
	}
	plan = axplan.PlanTable(activeList)
	if plan.RowCount != 1 || plan.TrackSelection || plan.FocusActiveID != "opt-2" {
		t.Fatalf("activeList plan = %+v", plan)
	}
}

func TestPlanTableDepthLimitAndCycleGuard(t *testing.T) {
	// Cycle: wrapper -> table -> wrapper must terminate cleanly.
	wrap := &platform.AXNode{ID: "wrap", Role: "group"}
	row := &platform.AXNode{ID: "r1", Role: "row"}
	table := &platform.AXNode{ID: "tbl", Role: "table", Children: []*platform.AXNode{wrap}}
	wrap.Children = []*platform.AXNode{table, row}

	plan := axplan.PlanTable(table)
	if plan.RowCount != 1 || len(plan.Children) != 1 || plan.Children[0].Node != row {
		t.Fatalf("cycle plan = %+v, want 1 row", plan)
	}

	// Wrapper-only cycle with no row terminates and is kept as non-wrapper.
	c1 := &platform.AXNode{ID: "c1", Role: "group"}
	c2 := &platform.AXNode{ID: "c2", Role: "scrollarea", Children: []*platform.AXNode{c1}}
	c1.Children = []*platform.AXNode{c2}
	cycTable := &platform.AXNode{Role: "table", Children: []*platform.AXNode{c1}}
	cycPlan := axplan.PlanTable(cycTable)
	if len(cycPlan.Wrappers) != 0 || len(cycPlan.Children) != 1 || cycPlan.Children[0].Node != c1 {
		t.Fatalf("wrapper cycle plan = %+v", cycPlan)
	}

	// DataList at MaxTableWalkDepth exercises scan's depth guard cleanly.
	listAtLimit := &platform.AXNode{Role: "list", Children: []*platform.AXNode{{Role: "row"}}}
	for range axplan.MaxTableWalkDepth {
		listAtLimit = &platform.AXNode{Role: "group", Children: []*platform.AXNode{listAtLimit}}
	}
	limitPlan := axplan.PlanTable(&platform.AXNode{Role: "table", Children: []*platform.AXNode{listAtLimit}})
	if limitPlan.RowCount != 0 {
		t.Fatalf("dataList past MaxTableWalkDepth expected RowCount=0, got %d", limitPlan.RowCount)
	}

	// Exceeding MaxTableWalkDepth (257 wrappers) stops descent without stack overflow.
	deep := &platform.AXNode{ID: "deep-row", Role: "row"}
	cur := deep
	for range axplan.MaxTableWalkDepth + 1 {
		cur = &platform.AXNode{Role: "group", Children: []*platform.AXNode{cur}}
	}
	deepPlan := axplan.PlanTable(&platform.AXNode{Role: "table", Children: []*platform.AXNode{cur}})
	if deepPlan.RowCount != 0 {
		t.Fatalf("depth == MaxTableWalkDepth+1 expected RowCount=0, got %d", deepPlan.RowCount)
	}

	// Exactly MaxTableWalkDepth (256 wrappers) still finds the row.
	exact := &platform.AXNode{ID: "ok-row", Role: "row"}
	for range axplan.MaxTableWalkDepth {
		exact = &platform.AXNode{Role: "group", Children: []*platform.AXNode{exact}}
	}
	okPlan := axplan.PlanTable(&platform.AXNode{Role: "table", Children: []*platform.AXNode{exact}})
	if okPlan.RowCount != 1 {
		t.Fatalf("depth == MaxTableWalkDepth expected RowCount=1, got %d", okPlan.RowCount)
	}
}

func TestPlanTableMixedHeaderAndDataRow(t *testing.T) {
	h1 := &platform.AXNode{ID: "h1", Role: "columnheader"}
	h2 := &platform.AXNode{ID: "h2", Role: "columnheader"}
	mixedHeader := &platform.AXNode{
		ID:       "hr",
		Role:     "row",
		Children: []*platform.AXNode{{Role: "gridcell"}, nil, {Role: "statictext"}, h1, h2},
	}
	dataRow := &platform.AXNode{
		ID:       "dr",
		Role:     "row",
		Children: []*platform.AXNode{{Role: "cell"}, {Role: "cell"}, {Role: "cell"}, {Role: "columnheader"}},
	}
	table := &platform.AXNode{
		Role: "table",
		Children: []*platform.AXNode{
			mixedHeader,
			{Role: "list", Children: []*platform.AXNode{dataRow}},
		},
	}
	plan := axplan.PlanTable(table)
	if plan.HeaderCount != 1 {
		t.Fatalf("HeaderCount = %d, want 1", plan.HeaderCount)
	}
	if plan.ColumnCount != 4 {
		t.Fatalf("ColumnCount = %d, want 4 (headings+cells on data row)", plan.ColumnCount)
	}
	if len(plan.ColumnHeaders) != 2 || plan.ColumnHeaderIndices[h1] != 1 || plan.ColumnHeaderIndices[h2] != 2 {
		t.Fatalf("mixed header indices = %+v (headers=%d), want h1=1 h2=2", plan.ColumnHeaderIndices, len(plan.ColumnHeaders))
	}

	// Verify header-only mixed row also counts leading non-columnheader cells.
	hdrOnly := axplan.PlanTable(&platform.AXNode{
		Role:     "table",
		Children: []*platform.AXNode{mixedHeader},
	})
	if hdrOnly.ColumnCount != 3 {
		t.Fatalf("mixed header-only ColumnCount = %d, want 3", hdrOnly.ColumnCount)
	}
}

func TestNextCellPosSpansAndOverflow(t *testing.T) {
	if got := axplan.NextCellPos(axplan.CellPos{HasRow: true, Row: 0}, nil, nil, 1, 1, nil); got != (axplan.CellPos{}) {
		t.Fatalf("nil cell pos = %+v", got)
	}
	if got := axplan.NextCellPos(axplan.CellPos{HasRow: true, Row: 0}, &platform.AXNode{Role: "statictext"}, nil, 1, 1, nil); got != (axplan.CellPos{}) {
		t.Fatalf("non-cell pos = %+v", got)
	}

	var spans []axplan.CellSpan
	colSeq := 0
	row0 := axplan.CellPos{HasRow: true, Row: 0}
	p00 := axplan.NextCellPos(row0, &platform.AXNode{Role: "cell"}, &colSeq, 2, 2, &spans)
	p02 := axplan.NextCellPos(row0, &platform.AXNode{Role: "cell"}, &colSeq, 1, 1, &spans)
	if p00 != (axplan.CellPos{HasRow: true, HasCol: true, Row: 0, Col: 0}) ||
		p02 != (axplan.CellPos{HasRow: true, HasCol: true, Row: 0, Col: 2}) {
		t.Fatalf("row0 = %+v, %+v", p00, p02)
	}
	// Row 1 skips columns 0 and 1 occupied by p00's 2x2 span.
	colSeq = 0
	row1 := axplan.CellPos{HasRow: true, Row: 1}
	p12 := axplan.NextCellPos(row1, &platform.AXNode{Role: "gridcell"}, &colSeq, 0, 0, &spans)
	p13 := axplan.NextCellPos(row1, &platform.AXNode{Role: "cell"}, &colSeq, 1, 2, &spans)
	if p12 != (axplan.CellPos{HasRow: true, HasCol: true, Row: 1, Col: 2}) ||
		p13 != (axplan.CellPos{HasRow: true, HasCol: true, Row: 1, Col: 3}) || colSeq != 5 {
		t.Fatalf("row1 skipped pos = %+v, %+v colSeq=%d, want Col=2,3 colSeq=5", p12, p13, colSeq)
	}
	// Explicit row/column overrides preserve values even inside an occupied region.
	exp := axplan.NextCellPos(row1, &platform.AXNode{Role: "cell", RowIndex: new(5), ColumnIndex: new(1)}, &colSeq, 1, 1, &spans)
	if exp != (axplan.CellPos{HasRow: true, HasCol: true, Row: 5, Col: 1}) || colSeq != 2 {
		t.Fatalf("explicit pos = %+v colSeq=%d", exp, colSeq)
	}

	// Overflow saturation near math.MaxInt (including span occupying MaxInt).
	colSeq = math.MaxInt - 1
	edgeSpans := []axplan.CellSpan{}
	pMax := axplan.NextCellPos(axplan.CellPos{HasRow: true, Row: math.MaxInt}, &platform.AXNode{Role: "cell"}, &colSeq, math.MaxInt, math.MaxInt, &edgeSpans)
	if pMax != (axplan.CellPos{HasRow: true, HasCol: true, Row: math.MaxInt, Col: math.MaxInt - 1}) || colSeq != math.MaxInt {
		t.Fatalf("pMax = %+v colSeq=%d", pMax, colSeq)
	}
	wantEdge0 := axplan.CellSpan{RowStart: math.MaxInt, RowEnd: math.MaxInt, ColStart: math.MaxInt - 1, ColEnd: math.MaxInt}
	if len(edgeSpans) != 1 || edgeSpans[0] != wantEdge0 {
		t.Fatalf("saturated span = %+v, want %+v", edgeSpans, wantEdge0)
	}
	colSeq = math.MaxInt - 1
	pSat := axplan.NextCellPos(axplan.CellPos{HasRow: true, Row: math.MaxInt}, &platform.AXNode{Role: "cell"}, &colSeq, 1, 1, &edgeSpans)
	if pSat != (axplan.CellPos{HasRow: true, HasCol: true, Row: math.MaxInt, Col: math.MaxInt}) {
		t.Fatalf("skipping saturated span = %+v, want Col=MaxInt", pSat)
	}
	// Negative start and span inputs clamp cleanly to zero without underflow.
	colSeq = -3
	negPos := axplan.NextCellPos(axplan.CellPos{HasRow: true, Row: -1}, &platform.AXNode{Role: "cell"}, &colSeq, 2, 2, &edgeSpans)
	if negPos != (axplan.CellPos{HasRow: true, HasCol: true, Row: 0, Col: 0}) || colSeq != 2 {
		t.Fatalf("negative start pos = %+v colSeq=%d, want Row=0 Col=0 colSeq=2", negPos, colSeq)
	}
	wantEdge1 := axplan.CellSpan{RowStart: 0, RowEnd: 1, ColStart: 0, ColEnd: 1}
	if len(edgeSpans) != 2 || edgeSpans[1] != wantEdge1 {
		t.Fatalf("clamped span = %+v, want %+v", edgeSpans, wantEdge1)
	}
}

func TestPredicates(t *testing.T) {
	// HasAction
	btn := &platform.AXNode{ID: "b1", Role: "button", Actions: []string{"press"}}
	if !axplan.HasAction(btn, "press") || axplan.HasAction(btn, "") || axplan.HasAction(nil, "press") {
		t.Fatal("HasAction mismatch")
	}

	// SameActionTarget rejects nil and every single-field mutation.
	base := &platform.AXNode{ID: "t1", Role: "textfield", Actions: []string{"set_value"}}
	same := &platform.AXNode{ID: "t1", Role: "textfield", Actions: []string{"set_value"}}
	if !axplan.SameActionTarget(base, same) {
		t.Fatal("identical targets should match")
	}
	if axplan.SameActionTarget(nil, base) || axplan.SameActionTarget(base, nil) {
		t.Fatal("nil target must return false")
	}
	for _, tc := range []struct {
		name   string
		mutate func(a, b *platform.AXNode)
	}{
		{"id", func(_, b *platform.AXNode) { b.ID = "t2" }},
		{"role", func(_, b *platform.AXNode) { b.Role = "searchbox" }},
		{"read_only", func(_, b *platform.AXNode) { b.ReadOnly = true }},
		{"disabled_a", func(a, _ *platform.AXNode) { a.Disabled = true }},
		{"disabled_b", func(_, b *platform.AXNode) { b.Disabled = true }},
		{"busy", func(_, b *platform.AXNode) { b.Busy = true }},
		{"secure", func(_, b *platform.AXNode) { b.Secure = true }},
		{"editable", func(_, b *platform.AXNode) { b.Editable = true }},
		{"modal", func(_, b *platform.AXNode) { b.Modal = true }},
		{"multiline", func(_, b *platform.AXNode) { b.Multiline = true }},
		{"highlightable", func(_, b *platform.AXNode) { b.HighlightableSuggestion = true }},
		{"actions_len", func(_, b *platform.AXNode) { b.Actions = []string{"set_value", "focus"} }},
		{"actions_elem", func(_, b *platform.AXNode) { b.Actions = []string{"focus"} }},
	} {
		a := *base
		b := *same
		tc.mutate(&a, &b)
		if axplan.SameActionTarget(&a, &b) {
			t.Fatalf("SameActionTarget mutation %q must return false", tc.name)
		}
	}

	// IsInteractiveList excludes dynamic Selected state.
	if axplan.IsInteractiveList(nil) {
		t.Fatal("nil list must be false")
	}
	if axplan.IsInteractiveList(&platform.AXNode{Role: "list", Children: []*platform.AXNode{nil, {Role: "statictext"}, {Role: "row", Selected: true}}}) {
		t.Fatal("Selected alone must NOT make list interactive")
	}
	if !axplan.IsInteractiveList(&platform.AXNode{Role: "list", Multiselectable: true}) {
		t.Fatal("Multiselectable list must be interactive")
	}
	for _, tc := range []*platform.AXNode{
		{Role: "row", HighlightableSuggestion: true},
		{Role: "row", Actions: []string{"select"}},
		{Role: "row", Actions: []string{"deselect"}},
		{Role: "row", Actions: []string{"press"}},
	} {
		if !axplan.IsInteractiveList(&platform.AXNode{Role: "list", Children: []*platform.AXNode{tc}}) {
			t.Fatalf("expected interactive list for child %+v", tc)
		}
	}

	// EffectiveLive honors explicit "off" and defaults only when empty.
	liveCases := []struct {
		node *platform.AXNode
		want string
	}{
		{nil, ""},
		{&platform.AXNode{Role: "alert", Live: "off"}, ""},
		{&platform.AXNode{Role: "status", Live: "off"}, ""},
		{&platform.AXNode{Role: "status", Live: "assertive"}, "assertive"},
		{&platform.AXNode{Role: "button", Live: "polite"}, "polite"},
		{&platform.AXNode{Role: "status"}, "polite"},
		{&platform.AXNode{Role: "alert"}, "assertive"},
		{&platform.AXNode{Role: "button"}, ""},
		{&platform.AXNode{Role: "alert", Live: "bogus"}, ""},
	}
	for _, tc := range liveCases {
		if got := axplan.EffectiveLive(tc.node); got != tc.want {
			t.Fatalf("EffectiveLive(%+v) = %q, want %q", tc.node, got, tc.want)
		}
	}

	// NormalizeChecked maps mixed(2) -> 0 only on binary roles and clamps out-of-range.
	for _, role := range []string{"switch", "radio", "menuitemradio"} {
		if got := axplan.NormalizeChecked(role, 2); got != 0 {
			t.Fatalf("NormalizeChecked(%q, 2) = %d, want 0", role, got)
		}
		if got := axplan.NormalizeChecked(role, 1); got != 1 {
			t.Fatalf("NormalizeChecked(%q, 1) = %d, want 1", role, got)
		}
	}
	for _, role := range []string{"checkbox", "button", "menuitemcheckbox"} {
		if got := axplan.NormalizeChecked(role, 2); got != 2 {
			t.Fatalf("NormalizeChecked(%q, 2) = %d, want 2", role, got)
		}
	}
	if got := axplan.NormalizeChecked("checkbox", 5); got != -1 {
		t.Fatalf("NormalizeChecked out-of-range = %d, want -1", got)
	}
	if got := axplan.NormalizeChecked("checkbox", -1); got != -1 {
		t.Fatalf("NormalizeChecked(-1) = %d, want -1", got)
	}

	// IsRangedControl
	if axplan.IsRangedControl(nil) ||
		axplan.IsRangedControl(&platform.AXNode{Min: new(0.0)}) ||
		axplan.IsRangedControl(&platform.AXNode{Min: new(math.NaN()), Max: new(1.0)}) ||
		axplan.IsRangedControl(&platform.AXNode{Min: new(5.0), Max: new(2.0)}) {
		t.Fatal("invalid ranges must return false")
	}
	if !axplan.IsRangedControl(&platform.AXNode{Min: new(3.0), Max: new(3.0)}) {
		t.Fatal("equal finite bounds must return true")
	}

	// IsTextFieldLike
	if axplan.IsTextFieldLike(nil) ||
		!axplan.IsTextFieldLike(&platform.AXNode{Role: "textfield"}) ||
		!axplan.IsTextFieldLike(&platform.AXNode{Role: "searchbox"}) ||
		!axplan.IsTextFieldLike(&platform.AXNode{Role: "combobox", Editable: true}) ||
		axplan.IsTextFieldLike(&platform.AXNode{Role: "combobox", Editable: false}) ||
		axplan.IsTextFieldLike(&platform.AXNode{Role: "datefield"}) ||
		axplan.IsTextFieldLike(&platform.AXNode{Role: "spinbutton"}) {
		t.Fatal("IsTextFieldLike mismatch")
	}

	// IsDerivedReadOnly & CanAXSetValue (Secure never implies read-only, yet CanAXSetValue rejects Secure).
	if axplan.IsDerivedReadOnly(nil) {
		t.Fatal("nil IsDerivedReadOnly must be false")
	}
	secureEditable := &platform.AXNode{Role: "textfield", Secure: true, Actions: []string{"set_value"}}
	if axplan.IsDerivedReadOnly(secureEditable) {
		t.Fatal("Secure editable field must NOT be derived read-only")
	}
	if axplan.CanAXSetValue(secureEditable) {
		t.Fatal("CanAXSetValue must reject Secure field")
	}
	if !axplan.IsDerivedReadOnly(&platform.AXNode{Role: "textfield"}) ||
		!axplan.IsDerivedReadOnly(&platform.AXNode{Role: "combobox", Editable: true}) ||
		axplan.IsDerivedReadOnly(&platform.AXNode{Role: "combobox", Editable: false}) ||
		axplan.IsDerivedReadOnly(&platform.AXNode{Role: "button"}) ||
		!axplan.IsDerivedReadOnly(&platform.AXNode{Role: "button", ReadOnly: true}) {
		t.Fatal("IsDerivedReadOnly mismatch")
	}
	writable := &platform.AXNode{Role: "textfield", Actions: []string{"set_value"}}
	if !axplan.CanAXSetValue(writable) {
		t.Fatal("writable non-secure textfield must allow CanAXSetValue")
	}
	if axplan.CanAXSetValue(&platform.AXNode{Role: "textfield", Busy: true, Actions: []string{"set_value"}}) ||
		axplan.CanAXSetValue(&platform.AXNode{Role: "textfield", Disabled: true, Actions: []string{"set_value"}}) ||
		axplan.CanAXSetValue(&platform.AXNode{Role: "textfield", ReadOnly: true, Actions: []string{"set_value"}}) {
		t.Fatal("Busy/Disabled/ReadOnly must reject CanAXSetValue")
	}

	// TargetIsComposing: prefers TextInputFocusHandler, falls back to knownFocusedFieldID.
	composing := platform.TextState{Text: "ni", MarkStart: 0, MarkEnd: 2}
	idle := platform.TextState{Text: "hi", MarkStart: -1, MarkEnd: -1}
	plain := &stubHandler{state: composing, ok: true}
	if axplan.TargetIsComposing("", plain, "f1") || axplan.TargetIsComposing("f1", nil, "f1") {
		t.Fatal("empty id or nil handler must return false")
	}
	if axplan.TargetIsComposing("f1", plain, "f2") {
		t.Fatal("unfocused fallback must return false")
	}
	if !axplan.TargetIsComposing("f1", plain, "f1") {
		t.Fatal("focused fallback with MarkStart>=0 must return true")
	}
	plain.state = idle
	if axplan.TargetIsComposing("f1", plain, "f1") {
		t.Fatal("MarkStart<0 must return false")
	}
	fh := &focusAwareStubHandler{stubHandler{state: composing, ok: true}, "f2"}
	if axplan.TargetIsComposing("f1", fh, "f1") {
		t.Fatal("TextInputFocusHandler must override stale knownFocusedFieldID")
	}
	if !axplan.TargetIsComposing("f2", fh, "f1") {
		t.Fatal("TextInputFocusHandler match with composition must return true")
	}

	// ParseFiniteNumber
	if v, ok := axplan.ParseFiniteNumber("42.5"); !ok || v != 42.5 {
		t.Fatalf("ParseFiniteNumber(42.5) = (%v, %v)", v, ok)
	}
	for _, raw := range []string{"", "NaN", "Inf", "-Inf", "+Inf", "abc", " 1.0"} {
		if v, ok := axplan.ParseFiniteNumber(raw); ok {
			t.Fatalf("ParseFiniteNumber(%q) = (%v, true), want false", raw, v)
		}
	}
}

func TestRectMath(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	if _, ok := axplan.CleanRect(1, 2, 10, 20); !ok {
		t.Fatal("valid rect rejected")
	}
	for _, bad := range [][4]float32{
		{nan, 0, 10, 10},
		{0, inf, 10, 10},
		{0, 0, -1, 10},
		{0, 0, 10, 0},
		{2e38, 0, 2e38, 10},
		{0, 3e38, 10, 3e38},
	} {
		if r, ok := axplan.CleanRect(bad[0], bad[1], bad[2], bad[3]); ok || r != (axplan.Rect{}) {
			t.Fatalf("CleanRect(%v) = (%+v, %v), want zero/false", bad, r, ok)
		}
	}

	if got, ok := axplan.ClipRect(axplan.Rect{X: 0, Y: 0, W: 100, H: 100}, axplan.Rect{X: 20, Y: 30, W: 50, H: 80}); !ok || got != (axplan.Rect{X: 20, Y: 30, W: 50, H: 70}) {
		t.Fatalf("ClipRect overlap = (%+v, %v)", got, ok)
	}
	if _, ok := axplan.ClipRect(axplan.Rect{X: 0, Y: 0, W: 10, H: 10}, axplan.Rect{X: 10, Y: 0, W: 10, H: 10}); ok {
		t.Fatal("touching edges must be invisible")
	}
	if _, ok := axplan.ClipRect(axplan.Rect{X: nan, Y: 0, W: 10, H: 10}, axplan.Rect{X: 0, Y: 0, W: 10, H: 10}); ok {
		t.Fatal("NaN input must be invisible")
	}
	if _, ok := axplan.ClipRect(axplan.Rect{X: 0, Y: 0, W: 10, H: 10}, axplan.Rect{X: 0, Y: 0, W: -5, H: 10}); ok {
		t.Fatal("invalid clip must be invisible")
	}

	// EnterScroller without existing clip seeds from nodeRect when all offsets are finite.
	clip, vis, nx, ny := axplan.EnterScroller(axplan.Rect{X: 10, Y: 20, W: 100, H: 50}, -5, 4, axplan.Rect{}, false, 2, 3)
	if !vis || clip != (axplan.Rect{X: 15, Y: 16, W: 100, H: 50}) || nx != -3 || ny != 7 {
		t.Fatalf("EnterScroller unclipped = (%+v, %v, %v, %v)", clip, vis, nx, ny)
	}
	// D4640 DE-1: non-finite shifts, incoming offsets, or float32 sum overflow fail closed.
	for _, tc := range []struct {
		name           string
		sx, sy, dx, dy float32
	}{
		{"nan_shift_x", nan, 0, 0, 0},
		{"inf_shift_y", 0, inf, 0, 0},
		{"nan_dx", 0, 0, nan, 0},
		{"inf_dy", 0, 0, 0, inf},
		{"overflow_dx_sum", math.MaxFloat32, 0, math.MaxFloat32, 0},
		{"overflow_dy_sum", 0, -math.MaxFloat32, 0, -math.MaxFloat32},
	} {
		clip, vis, nx, ny = axplan.EnterScroller(axplan.Rect{X: 10, Y: 20, W: 100, H: 50}, tc.sx, tc.sy, axplan.Rect{}, false, tc.dx, tc.dy)
		if vis || clip != (axplan.Rect{}) || nx != 0 || ny != 0 {
			t.Fatalf("EnterScroller(%s) = (%+v, %v, %v, %v), want zero/false/0/0", tc.name, clip, vis, nx, ny)
		}
	}
	// Shifted clip overflow fails closed as invisible.
	clip, vis, nx, ny = axplan.EnterScroller(axplan.Rect{X: -math.MaxFloat32, Y: 0, W: 100, H: 50}, math.MaxFloat32, 0, axplan.Rect{}, false, 0, 0)
	if vis || clip != (axplan.Rect{}) || nx != 0 || ny != 0 {
		t.Fatalf("EnterScroller shifted clip overflow = (%+v, %v, %v, %v), want zero/false/0/0", clip, vis, nx, ny)
	}
	// EnterScroller with existing clip intersects then shifts.
	clip, vis, nx, ny = axplan.EnterScroller(axplan.Rect{X: 10, Y: 20, W: 100, H: 50}, 4, 6, axplan.Rect{X: 30, Y: 20, W: 40, H: 30}, true, 1, 2)
	if !vis || clip != (axplan.Rect{X: 26, Y: 14, W: 40, H: 30}) || nx != 5 || ny != 8 {
		t.Fatalf("EnterScroller clipped = (%+v, %v, %v, %v)", clip, vis, nx, ny)
	}
	// Invisible scroller propagated with curHasClip=true, curClip=Rect{} cannot be resurrected by nested scrollers.
	clip, vis, nx, ny = axplan.EnterScroller(axplan.Rect{X: 0, Y: 0, W: 10, H: 10}, 2, 3, axplan.Rect{X: 50, Y: 50, W: 10, H: 10}, true, 1, 1)
	if vis || clip != (axplan.Rect{}) || nx != 3 || ny != 4 {
		t.Fatalf("EnterScroller invisible = (%+v, %v, %v, %v)", clip, vis, nx, ny)
	}
	nestedClip, nestedVis, _, _ := axplan.EnterScroller(axplan.Rect{X: 0, Y: 0, W: 100, H: 100}, 0, 0, clip, true, nx, ny)
	if nestedVis || nestedClip != (axplan.Rect{}) {
		t.Fatalf("nested EnterScroller resurrected invisible subtree: (%+v, %v)", nestedClip, nestedVis)
	}
}

func TestSameFocusTargetMatrix(t *testing.T) {
	base := func() *platform.AXNode {
		return &platform.AXNode{
			ID: "b1", Role: "button", Disabled: true, Actions: []string{"focus"}, Checked: -1,
		}
	}
	if !axplan.SameFocusTarget(base(), base()) {
		t.Fatal("semantically disabled focus target must match itself")
	}
	if axplan.SameActionTarget(base(), base()) {
		t.Fatal("SameActionTarget must still reject Disabled nodes")
	}
	physDis := &platform.AXNode{ID: "b1", Role: "button", Disabled: true, Checked: -1}
	if axplan.SameFocusTarget(physDis, physDis) {
		t.Fatal("physically disabled node without focus action must be rejected")
	}
	drifts := []struct {
		name   string
		mutate func(*platform.AXNode)
	}{
		{"disabled_flip", func(n *platform.AXNode) { n.Disabled = false }},
		{"id", func(n *platform.AXNode) { n.ID = "b2" }},
		{"role", func(n *platform.AXNode) { n.Role = "textfield" }},
		{"readOnly", func(n *platform.AXNode) { n.ReadOnly = true }},
		{"busy", func(n *platform.AXNode) { n.Busy = true }},
		{"secure", func(n *platform.AXNode) { n.Secure = true }},
		{"editable", func(n *platform.AXNode) { n.Editable = true }},
		{"modal", func(n *platform.AXNode) { n.Modal = true }},
		{"multiline", func(n *platform.AXNode) { n.Multiline = true }},
		{"highlightable", func(n *platform.AXNode) { n.HighlightableSuggestion = true }},
		{"lost_focus_action", func(n *platform.AXNode) { n.Actions = nil }},
		{"extra_action", func(n *platform.AXNode) { n.Actions = []string{"focus", "press"} }},
	}
	for _, tc := range drifts {
		a := base()
		b := base()
		tc.mutate(b)
		if axplan.SameFocusTarget(a, b) {
			t.Errorf("drift %s unexpectedly matched SameFocusTarget", tc.name)
		}
	}
	if axplan.SameFocusTarget(nil, base()) || axplan.SameFocusTarget(base(), nil) {
		t.Fatal("nil nodes must be rejected")
	}
}
