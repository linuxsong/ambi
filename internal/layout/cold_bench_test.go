package layout

import (
	"fmt"
	"testing"
)

// The cold table layout mirrors the rebuild load's table page
// (internal/loads/rebuild, D1178 R3) as ui maps it to layout styles: a
// 1280×800 window holding a row of a sidebar with four buttons and a main
// column with a title and a vertically scrolling body. The body has a
// header row and 200 rows of five width-200 truncated text cells in plain
// flex rows. Each Compute starts from new nodes with empty caches, as a
// whole-tree rebuild does (D3521).
const (
	coldTableRows    = 200
	coldTableColumns = 5
	coldLineHeight   = 17
	coldEllipsis     = 10 // min-content width of a truncated text
)

// coldText is a single-line text leaf measured like ui's textLeaf: a known
// width wins, a definite available width caps a truncated text's natural
// width, and a truncated text's min-content width is its truncation mark.
// With record set it keeps every Measure input and counts Baselines calls.
type coldText struct {
	natural, lineHeight float32
	truncate            bool

	record    bool
	calls     []measureCall
	baselines int
}

type measureCall struct {
	known     Size[float32]
	available Size[AvailableSpace]
}

func (*coldText) Sizing() LeafSizing { return LeafSizingHeightForWidth }

func (c *coldText) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	if c.record {
		c.calls = append(c.calls, measureCall{known, available})
	}
	w := c.natural
	switch {
	case known.Width == known.Width:
		w = known.Width
	case !c.truncate:
	case available.Width.Kind == AvailableDefinite:
		w = min(w, available.Width.Value)
	case available.Width.Kind == AvailableMinContent:
		w = min(w, coldEllipsis)
	}
	h := c.lineHeight
	if known.Height == known.Height {
		h = known.Height
	}
	return Size[float32]{Width: w, Height: h}
}

func (c *coldText) Baselines(Size[float32]) LeafBaselines {
	if c.record {
		c.baselines++
	}
	return LeafBaselines{First: c.lineHeight * 0.8, HasFirst: true}
}

// coldTable holds the leaves of the table page so that repeated builds reuse
// them; the nodes are new on every build.
type coldTable struct {
	buttons, heads [5]coldText
	title          coldText
	cells          [coldTableRows][coldTableColumns]coldText

	cellIDs [coldTableRows][coldTableColumns]NodeID
	rowIDs  [coldTableRows]NodeID
	ids     coldTableIDs
	rows    []NodeID
}

// coldTableIDs names the containers of the last build.
type coldTableIDs struct {
	window, root, nav, main, body, head NodeID
}

func newColdTable() *coldTable {
	ct := &coldTable{rows: make([]NodeID, 0, coldTableRows+1)}
	for i := range ct.buttons {
		ct.buttons[i] = coldText{natural: 40 + 6*float32(i), lineHeight: coldLineHeight}
		ct.heads[i] = coldText{natural: 36 + 5*float32(i), lineHeight: coldLineHeight}
	}
	ct.title = coldText{natural: 140, lineHeight: 24}
	for r := range ct.cells {
		for c := range ct.cells[r] {
			// Natural widths from 60 to 299: about two in five truncate.
			ct.cells[r][c] = coldText{natural: float32(60 + (r*37+c*53)%240), lineHeight: coldLineHeight, truncate: true}
		}
	}
	return ct
}

// build adds the page to tree and returns the window node.
func (ct *coldTable) build(tree *Tree) NodeID {
	button := DefaultStyle()
	button.AlignItems = AlignItemsCenter
	button.JustifyContent = JustifyContentCenter
	button.Size.Height = Length(32)
	button.Padding = Rect[Dimension]{Left: Length(12), Right: Length(12), Top: Length(0), Bottom: Length(0)}
	button.Border = edges(Length(1))
	button.FlexShrink = 0
	nav := DefaultStyle()
	nav.FlexDirection = FlexDirectionColumn
	nav.Size.Width = Length(180)
	nav.Gap = Size[Dimension]{Width: Length(4), Height: Length(4)}
	nav.Padding = edges(Length(12))
	var buttons [4]NodeID
	for i := range buttons {
		buttons[i] = tree.NewNode(button, tree.NewLeaf(DefaultStyle(), &ct.buttons[i]))
	}
	ct.ids.nav = tree.NewNode(nav, buttons[:]...)

	text := DefaultStyle()
	text.Size.Width = Length(200)
	row := DefaultStyle()
	row.Gap = Size[Dimension]{Width: Length(8), Height: Length(8)}
	row.Padding = edges(Length(4))
	var heads [coldTableColumns]NodeID
	for c := range heads {
		heads[c] = tree.NewLeaf(text, &ct.heads[c])
	}
	ct.ids.head = tree.NewNode(row, heads[:]...)
	ct.rows = append(ct.rows[:0], ct.ids.head)
	for r := range ct.cells {
		for c := range ct.cells[r] {
			ct.cellIDs[r][c] = tree.NewLeaf(text, &ct.cells[r][c])
		}
		ct.rowIDs[r] = tree.NewNode(row, ct.cellIDs[r][:]...)
		ct.rows = append(ct.rows, ct.rowIDs[r])
	}
	body := DefaultStyle()
	body.FlexDirection = FlexDirectionColumn
	body.Overflow.Y = OverflowScroll
	body.FlexGrow = 1
	body.MinSize.Height = Length(0)
	ct.ids.body = tree.NewNode(body, ct.rows...)

	main := DefaultStyle()
	main.FlexDirection = FlexDirectionColumn
	main.FlexGrow = 1
	main.MinSize.Width = Length(0)
	main.Gap = Size[Dimension]{Width: Length(12), Height: Length(12)}
	main.Padding = edges(Length(16))
	ct.ids.main = tree.NewNode(main, tree.NewLeaf(DefaultStyle(), &ct.title), ct.ids.body)

	root := DefaultStyle()
	root.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
	ct.ids.root = tree.NewNode(root, ct.ids.nav, ct.ids.main)
	window := DefaultStyle()
	window.Size = lengthSize(1280, 800)
	ct.ids.window = tree.NewNode(window, ct.ids.root)
	return ct.ids.window
}

// startRecord clears the leaves' records and starts recording.
func (ct *coldTable) startRecord() {
	for _, l := range ct.leaves() {
		l.record, l.calls, l.baselines = true, l.calls[:0], 0
	}
}

func (ct *coldTable) leaves() []*coldText {
	ls := []*coldText{&ct.title}
	for i := range ct.buttons {
		ls = append(ls, &ct.buttons[i])
	}
	for i := range ct.heads {
		ls = append(ls, &ct.heads[i])
	}
	for r := range ct.cells {
		for c := range ct.cells[r] {
			ls = append(ls, &ct.cells[r][c])
		}
	}
	return ls
}

func computeColdTable(tb testing.TB, tree *Tree, ct *coldTable) {
	tree.Reset()
	window := ct.build(tree)
	if err := tree.Compute(window, definiteAvailable(1280, 800), Options{RoundingScale: 2}); err != nil {
		tb.Fatal(err)
	}
}

// coldCounts is one counted cold layout of the table page.
type coldCounts struct {
	nodes                   int
	cellMeasures, cellMax   int
	cellBaselines           int
	allMeasures             int
	sizeRuns, sizeHits      int // over all nodes; ambi_metrics builds only
	layoutRuns, layoutHits  int
	cellSizeRuns, cellSizeH int
	rowSizeRuns, rowSizeH   int
}

func countColdTable(tb testing.TB) (coldCounts, *Tree, *coldTable) {
	tree, ct := NewTree(), newColdTable()
	tree.Reset()
	ct.startRecord()
	window := ct.build(tree)
	tree.startStats()
	if err := tree.Compute(window, definiteAvailable(1280, 800), Options{RoundingScale: 2}); err != nil {
		tb.Fatal(err)
	}
	k := coldCounts{nodes: tree.Len()}
	for _, l := range ct.leaves() {
		k.allMeasures += len(l.calls)
	}
	for r := range ct.cells {
		for c := range ct.cells[r] {
			l := &ct.cells[r][c]
			k.cellMeasures += len(l.calls)
			k.cellMax = max(k.cellMax, len(l.calls))
			k.cellBaselines += l.baselines
			s := tree.nodeStats(ct.cellIDs[r][c])
			k.cellSizeRuns += int(s.sizeRuns)
			k.cellSizeH += int(s.sizeHits)
		}
		s := tree.nodeStats(ct.rowIDs[r])
		k.rowSizeRuns += int(s.sizeRuns)
		k.rowSizeH += int(s.sizeHits)
	}
	for id := range NodeID(k.nodes) {
		s := tree.nodeStats(id)
		k.sizeRuns += int(s.sizeRuns)
		k.sizeHits += int(s.sizeHits)
		k.layoutRuns += int(s.layoutRuns)
		k.layoutHits += int(s.layoutHits)
	}
	return k, tree, ct
}

// BenchmarkColdLayoutTable lays out the rebuild load's 200 × 5 table page
// from new nodes on every iteration (D1178 R3, D3521). Before timing it counts
// one layout: measures/cell is the mean number of Measure calls per table
// cell and max-measures/cell the largest; with -tags ambi_metrics it also
// reports computeChildLayout size runs per node and their cache hit rate.
func BenchmarkColdLayoutTable(b *testing.B) {
	k, _, _ := countColdTable(b)
	cells := float64(coldTableRows * coldTableColumns)
	tree, ct := NewTree(), newColdTable()
	b.ReportAllocs()
	for b.Loop() {
		computeColdTable(b, tree, ct)
	}
	b.ReportMetric(float64(k.nodes), "nodes")
	b.ReportMetric(float64(k.cellMeasures)/cells, "measures/cell")
	b.ReportMetric(float64(k.cellMax), "max-measures/cell")
	if statsEnabled {
		b.ReportMetric(float64(k.sizeRuns)/float64(k.nodes), "size-runs/node")
		b.ReportMetric(float64(k.sizeHits)/float64(max(k.sizeRuns, 1)), "size-hit-rate")
	}
}

// TestColdLayoutTableMeasures pins how often a cold layout measures the table
// cells, so that a change that measures more fails here (D3521). Lower counts
// are an improvement: update the bounds. Run with -v to see the breakdown and
// with -tags ambi_metrics for run and cache-hit counts.
func TestColdLayoutTableMeasures(t *testing.T) {
	k, tree, ct := countColdTable(t)
	cells := coldTableRows * coldTableColumns
	t.Logf("%d nodes; table cells: %d Measure calls (%.2f per cell, max %d), %d Baselines calls; all leaves: %d Measure calls",
		k.nodes, k.cellMeasures, float64(k.cellMeasures)/float64(cells), k.cellMax, k.cellBaselines, k.allMeasures)
	for i, c := range ct.cells[0][0].calls {
		t.Logf("cell r0c0 Measure %d: known %s, available %s", i+1, fmtKnown(c.known), fmtAvailable(c.available))
	}
	if statsEnabled {
		t.Logf("all nodes: %d size runs (%.2f per node, %d cache hits), %d layout runs (%d cache hits)",
			k.sizeRuns, float64(k.sizeRuns)/float64(k.nodes), k.sizeHits, k.layoutRuns, k.layoutHits)
		t.Logf("table cells: %d size runs (%.2f per cell, %d hits); rows: %d size runs (%.2f per row, %d hits)",
			k.cellSizeRuns, float64(k.cellSizeRuns)/float64(cells), k.cellSizeH,
			k.rowSizeRuns, float64(k.rowSizeRuns)/coldTableRows, k.rowSizeH)
		for _, n := range []struct {
			name string
			id   NodeID
		}{{"window", ct.ids.window}, {"root", ct.ids.root}, {"nav", ct.ids.nav}, {"main", ct.ids.main},
			{"body", ct.ids.body}, {"head", ct.ids.head}, {"row 0", ct.rowIDs[0]}, {"cell r0c0", ct.cellIDs[0][0]}} {
			s := tree.nodeStats(n.id)
			t.Logf("%-9s size runs %d (hits %d), layout runs %d (hits %d)", n.name, s.sizeRuns, s.sizeHits, s.layoutRuns, s.layoutHits)
		}
		if k.layoutRuns-k.layoutHits != k.nodes {
			t.Errorf("%d layout runs missed the cache, want one per node (%d)", k.layoutRuns-k.layoutHits, k.nodes)
		}
	}
	if statsEnabled {
		if k.sizeRuns > 5850 {
			t.Errorf("cold table size runs = %d, want at most 5850", k.sizeRuns)
		}
		// Tightened from 5046 to 3036 by ADR-097 stage 3 (L3a parentSize normalization).
		if actual := k.sizeRuns - k.sizeHits; actual > 3036 {
			t.Errorf("cold table actual size computes = %d, want at most 3036", actual)
		}
	}
	if layoutCheckEnabled {
		t.Log("ambi_layoutcheck enabled: skipping Measure and Baselines call-count bounds")
		return
	}
	// Tightened from 8 (baseline) -> 5 (L2) -> 1 per cell by ADR-097 stage 1 (L1 canonical leaf cache),
	// combined with L3a parentSize normalization (actual size computes <= 3036 above).
	if want := cells; k.cellMeasures > want {
		t.Errorf("table cells measured %d times, want at most %d", k.cellMeasures, want)
	}
	if k.cellMax > 1 {
		t.Errorf("cold table max measures per cell = %d, want at most 1", k.cellMax)
	}
	if k.cellBaselines != cells {
		t.Errorf("table cells: %d Baselines calls, want one per cell (%d)", k.cellBaselines, cells)
	}
}

func countColdTableResize(tb testing.TB) (coldCounts, *Tree, *coldTable) {
	tree, ct := NewTree(), newColdTable()
	window := ct.build(tree)
	avail := maxContentAvailable()
	opts := Options{RoundingScale: 2}
	if err := tree.Compute(window, avail, opts); err != nil {
		tb.Fatal(err)
	}

	ct.startRecord()
	tree.startStats()
	winStyle := tree.nodes[ct.ids.window].style
	winStyle.Size.Width = Length(1360)
	tree.SetStyle(ct.ids.window, winStyle)
	if err := tree.Compute(window, avail, opts); err != nil {
		tb.Fatal(err)
	}

	k := coldCounts{nodes: tree.Len()}
	for _, l := range ct.leaves() {
		k.allMeasures += len(l.calls)
	}
	for r := range ct.cells {
		for c := range ct.cells[r] {
			l := &ct.cells[r][c]
			k.cellMeasures += len(l.calls)
			k.cellMax = max(k.cellMax, len(l.calls))
			k.cellBaselines += l.baselines
			s := tree.nodeStats(ct.cellIDs[r][c])
			k.cellSizeRuns += int(s.sizeRuns)
			k.cellSizeH += int(s.sizeHits)
		}
		s := tree.nodeStats(ct.rowIDs[r])
		k.rowSizeRuns += int(s.sizeRuns)
		k.rowSizeH += int(s.sizeHits)
	}
	for id := range NodeID(k.nodes) {
		s := tree.nodeStats(id)
		k.sizeRuns += int(s.sizeRuns)
		k.sizeHits += int(s.sizeHits)
		k.layoutRuns += int(s.layoutRuns)
		k.layoutHits += int(s.layoutHits)
	}
	return k, tree, ct
}

// BenchmarkColdLayoutTableResize measures a persistent-tree parent-width resize
// on the 200 × 5 table page (ADR-097 §7, §8.1): after initial 1280×800 layout,
// each iteration changes window.Size.Width in [1282, 1480] and recomputes.
func BenchmarkColdLayoutTableResize(b *testing.B) {
	k, _, _ := countColdTableResize(b)
	cells := float64(coldTableRows * coldTableColumns)
	tree, ct := NewTree(), newColdTable()
	window := ct.build(tree)
	avail := maxContentAvailable()
	opts := Options{RoundingScale: 2}
	if err := tree.Compute(window, avail, opts); err != nil {
		b.Fatal(err)
	}
	winStyle := tree.nodes[ct.ids.window].style
	step := 0
	b.ReportAllocs()
	for b.Loop() {
		step++
		winStyle.Size.Width = Length(1280 + float32(step%100)*2 + 2)
		tree.SetStyle(ct.ids.window, winStyle)
		if err := tree.Compute(window, avail, opts); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(k.nodes), "nodes")
	b.ReportMetric(float64(k.cellMeasures)/cells, "measures/cell")
	b.ReportMetric(float64(k.cellMax), "max-measures/cell")
	if statsEnabled {
		b.ReportMetric(float64(k.sizeRuns)/float64(k.nodes), "size-runs/node")
		b.ReportMetric(float64(k.sizeHits)/float64(max(k.sizeRuns, 1)), "size-hit-rate")
	}
}

func TestColdLayoutTableResizeMeasures(t *testing.T) {
	k, tree, ct := countColdTableResize(t)
	cells := coldTableRows * coldTableColumns
	t.Logf("resize 1280->1360 (%d nodes): table cells: %d Measure calls (%.2f per cell, max %d), %d Baselines calls; all leaves: %d Measure calls",
		k.nodes, k.cellMeasures, float64(k.cellMeasures)/float64(cells), k.cellMax, k.cellBaselines, k.allMeasures)
	if statsEnabled {
		t.Logf("resize all nodes: %d size runs (%d hits, %d actual), %d layout runs (%d hits, %d actual)",
			k.sizeRuns, k.sizeHits, k.sizeRuns-k.sizeHits, k.layoutRuns, k.layoutHits, k.layoutRuns-k.layoutHits)
	}

	// Verify bit-identical layout vs a fresh 1360×800 tree.
	freshTree, freshCT := NewTree(), newColdTable()
	freshWin := freshCT.build(freshTree)
	freshWinStyle := freshTree.nodes[freshWin].style
	freshWinStyle.Size.Width = Length(1360)
	freshTree.SetStyle(freshWin, freshWinStyle)
	if err := freshTree.Compute(freshWin, maxContentAvailable(), Options{RoundingScale: 2}); err != nil {
		t.Fatal(err)
	}
	for id := range NodeID(k.nodes) {
		if !nodeLayoutBitEq(&tree.nodes[id].final, &freshTree.nodes[id].final) ||
			!nodeLayout64BitEq(&tree.nodes[id].unrounded, &freshTree.nodes[id].unrounded) {
			t.Fatalf("node %d layout after resize differs from fresh 1360x800 layout", id)
		}
	}

	if layoutCheckEnabled {
		t.Log("ambi_layoutcheck enabled: skipping Measure and Baselines call-count bounds")
		return
	}
	if k.cellMeasures != 0 {
		t.Errorf("resized table cells measured %d times, want 0", k.cellMeasures)
	}
	if k.cellBaselines != 0 {
		t.Errorf("resized table cells called Baselines %d times, want 0", k.cellBaselines)
	}
	_ = ct
}

func fmtKnown(s Size[float32]) string {
	f := func(v float32) string {
		if v != v {
			return "-"
		}
		return fmt.Sprint(v)
	}
	return f(s.Width) + "×" + f(s.Height)
}

func fmtAvailable(s Size[AvailableSpace]) string {
	f := func(a AvailableSpace) string {
		switch a.Kind {
		case AvailableDefinite:
			return fmt.Sprint(a.Value)
		case AvailableMinContent:
			return "min"
		}
		return "max"
	}
	return f(s.Width) + "×" + f(s.Height)
}
