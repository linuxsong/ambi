// Package axplan provides pure, cross-platform accessibility planning helpers
// shared by platform adapters without pulling in OS or FFI bindings.
package axplan

import (
	"math"

	"github.com/linuxsong/ambi/internal/platform"
)

// MaxTableWalkDepth bounds recursive traversal of layout wrappers inside table
// containers so malformed or deeply nested trees cannot overflow the stack.
const MaxTableWalkDepth = 256

// CellPos holds zero-based table coordinates for a row or cell.
type CellPos struct {
	HasRow bool
	HasCol bool
	Row    int
	Col    int
}

// CellSpan records an inclusive [RowStart, RowEnd] x [ColStart, ColEnd] region
// occupied by a cell with RowSpan > 1 or ColSpan > 1. Using inclusive bounds
// keeps math.MaxInt saturation exact without overflow or large allocations.
type CellSpan struct {
	RowStart, RowEnd int
	ColStart, ColEnd int
}

// TableChild is a flattened direct child of a table, treegrid, or grid after
// unwrapping layout containers, carrying its resolved row position when Role == "row".
type TableChild struct {
	Node     *platform.AXNode
	RowPos   CellPos
	IsHeader bool
}

// TableWrapperKind classifies how a wrapper node inside a table container
// participates in flattening and table-context propagation.
type TableWrapperKind uint8

const (
	// TableWrapperNone indicates a node is not a table wrapper.
	TableWrapperNone TableWrapperKind = iota
	// TableWrapperNeutral marks a pure anonymous layout shell that adapters may
	// elide (or mark role="none" / non-control) while forwarding table context
	// and scroll geometry.
	TableWrapperNeutral
	// TableWrapperRetained marks a semantic table grouping wrapper that adapters
	// retain in the accessibility tree while continuing to forward table context.
	TableWrapperRetained
)

// TablePlan captures the flattened structure, logical dimensions, column header
// mapping, wrapper classification, and delegated focus projection of a table container.
type TablePlan struct {
	Children            []TableChild
	RowPos              map[*platform.AXNode]CellPos
	Wrappers            map[*platform.AXNode]TableWrapperKind
	ColumnHeaders       []*platform.AXNode
	ColumnHeaderIndices map[*platform.AXNode]int
	DataList            *platform.AXNode
	HeaderCount         int
	RowCount            int
	ColumnCount         int
	GridView            bool
	Focused             bool
	FocusActiveID       string
	TrackSelection      bool
	DataListFocused     bool
	// DataListMultiselectable aggregates Multiselectable propagated from
	// DataList and any table wrapper (Neutral or Retained).
	DataListMultiselectable  bool
	DataListActiveDescendant string
}

// WrapperKind returns the table wrapper classification for n, or
// TableWrapperNone when p or n is nil or n is not a table wrapper in p.
func (p *TablePlan) WrapperKind(n *platform.AXNode) TableWrapperKind {
	if p == nil || n == nil {
		return TableWrapperNone
	}
	return p.Wrappers[n]
}

// IsNeutralWrapper reports whether n is a neutral layout shell in p.
func (p *TablePlan) IsNeutralWrapper(n *platform.AXNode) bool {
	return p.WrapperKind(n) == TableWrapperNeutral
}

// IsRetainedWrapper reports whether n is a semantic retained wrapper in p.
func (p *TablePlan) IsRetainedWrapper(n *platform.AXNode) bool {
	return p.WrapperKind(n) == TableWrapperRetained
}

// ForwardsTableContext reports whether n forwards table context to its
// descendants in p (either the primary DataList or any table wrapper).
func (p *TablePlan) ForwardsTableContext(n *platform.AXNode) bool {
	if p == nil || n == nil {
		return false
	}
	return n == p.DataList || p.WrapperKind(n) != TableWrapperNone
}

// IsTableContainerRole reports whether role represents a table-like container.
func IsTableContainerRole(role string) bool {
	return role == "table" || role == "treegrid" || role == "grid"
}

// IsTableCellRole reports whether role represents a cell inside a table row.
func IsTableCellRole(role string) bool {
	return role == "cell" || role == "gridcell" || role == "columnheader"
}

func isTableWrapperRole(role string) bool {
	return role == "group" || role == "scrollarea" || role == "rowgroup"
}

type tablePlanBuilder struct {
	plan                 TablePlan
	visiting             map[*platform.AXNode]struct{}
	headerCols           int
	realizedCols         int
	selectedCount        int
	singleSelID          string
	tableMultiselectable bool
}

// PlanTable computes the flattened row/child layout, header mapping, logical
// counts, and delegated focus projection for table. It tolerates nil input,
// cycles, and nesting deeper than MaxTableWalkDepth.
func PlanTable(table *platform.AXNode) TablePlan {
	if table == nil {
		return TablePlan{}
	}
	b := tablePlanBuilder{
		plan: TablePlan{
			GridView: table.GridView,
		},
		visiting:             map[*platform.AXNode]struct{}{table: {}},
		tableMultiselectable: table.Multiselectable,
	}
	b.scan(table.Children, false, 0)
	return b.finalize(table)
}

func (b *tablePlanBuilder) hasTableContent(nodes []*platform.AXNode, allowList bool, depth int) bool {
	if depth > MaxTableWalkDepth {
		return false
	}
	for _, c := range nodes {
		if c == nil {
			continue
		}
		if _, seen := b.visiting[c]; seen {
			continue
		}
		if c.Role == "row" || (c.Role == "list" && allowList) {
			return true
		}
		if isTableWrapperRole(c.Role) {
			b.visiting[c] = struct{}{}
			found := b.hasTableContent(c.Children, allowList, depth+1)
			delete(b.visiting, c)
			if found {
				return true
			}
		}
	}
	return false
}

func (b *tablePlanBuilder) scan(nodes []*platform.AXNode, inDataList bool, depth int) {
	if depth > MaxTableWalkDepth {
		return
	}
	for _, c := range nodes {
		if c == nil {
			continue
		}
		if _, seen := b.visiting[c]; seen {
			continue
		}
		b.visitChild(c, inDataList, depth)
	}
}

func (b *tablePlanBuilder) visitChild(c *platform.AXNode, inDataList bool, depth int) {
	b.visiting[c] = struct{}{}
	defer delete(b.visiting, c)
	switch {
	case c.Role == "list":
		if b.plan.DataList != nil {
			b.plan.Children = append(b.plan.Children, TableChild{Node: c})
			return
		}
		b.plan.DataList = c
		b.plan.DataListFocused = c.Focused
		b.plan.DataListMultiselectable = b.plan.DataListMultiselectable || c.Multiselectable
		b.plan.DataListActiveDescendant = c.ActiveDescendantID
		if c.Focused && c.ActiveDescendantID == "" && !b.tableMultiselectable && !b.plan.DataListMultiselectable {
			b.plan.TrackSelection = true
		}
		b.scan(c.Children, true, depth+1)
	case isTableWrapperRole(c.Role):
		if !b.hasTableContent(c.Children, b.plan.DataList == nil, depth+1) {
			b.plan.Children = append(b.plan.Children, TableChild{Node: c})
			return
		}
		if b.plan.Wrappers == nil {
			b.plan.Wrappers = make(map[*platform.AXNode]TableWrapperKind)
		}
		kind := TableWrapperRetained
		if IsNeutralTableWrapper(c) {
			kind = TableWrapperNeutral
		}
		b.plan.Wrappers[c] = kind
		if c.Multiselectable {
			b.plan.DataListMultiselectable = true
		}
		b.scan(c.Children, inDataList, depth+1)
	case c.Role == "row":
		b.addRow(c, inDataList)
	default:
		b.plan.Children = append(b.plan.Children, TableChild{Node: c})
	}
}

func (b *tablePlanBuilder) addRow(row *platform.AXNode, inDataList bool) {
	headings, cells := tableCellCounts(row)
	totalCells := saturatingAdd(headings, cells)
	isHeader := b.plan.DataList == nil && headings > 0
	var pos CellPos
	if isHeader {
		pos = CellPos{HasRow: true, Row: b.plan.HeaderCount}
		b.plan.HeaderCount++
		b.headerCols = max(b.headerCols, totalCells)
		b.recordColumnHeaders(row, pos)
	} else {
		b.realizedCols = max(b.realizedCols, totalCells)
		if inDataList && b.plan.TrackSelection && row.Selected && row.ID != "" {
			b.selectedCount++
			b.singleSelID = row.ID
		}
	}
	b.plan.Children = append(b.plan.Children, TableChild{
		Node:     row,
		RowPos:   pos,
		IsHeader: isHeader,
	})
}

func (b *tablePlanBuilder) recordColumnHeaders(row *platform.AXNode, rowPos CellPos) {
	colSeq := 0
	for _, part := range row.Children {
		if part == nil || !IsTableCellRole(part.Role) {
			continue
		}
		pos := NextCellPos(rowPos, part, &colSeq, 1, 1, nil)
		if part.Role != "columnheader" {
			continue
		}
		if b.plan.ColumnHeaderIndices == nil {
			b.plan.ColumnHeaderIndices = make(map[*platform.AXNode]int)
		}
		b.plan.ColumnHeaders = append(b.plan.ColumnHeaders, part)
		b.plan.ColumnHeaderIndices[part] = pos.Col
	}
}

func (b *tablePlanBuilder) finalize(table *platform.AXNode) TablePlan {
	dataSeq := 0
	for i := range b.plan.Children {
		tc := &b.plan.Children[i]
		if tc.Node == nil || tc.Node.Role != "row" {
			continue
		}
		if !tc.IsHeader {
			rowIdx := saturatingAdd(b.plan.HeaderCount, dataSeq)
			if tc.Node.RowIndex != nil && *tc.Node.RowIndex >= 0 {
				rowIdx = *tc.Node.RowIndex
			} else if tc.Node.Index != nil && *tc.Node.Index >= 0 {
				rowIdx = saturatingAdd(b.plan.HeaderCount, *tc.Node.Index)
			}
			tc.RowPos = CellPos{HasRow: true, Row: rowIdx}
			dataSeq++
		}
		if b.plan.RowPos == nil {
			b.plan.RowPos = make(map[*platform.AXNode]CellPos)
		}
		b.plan.RowPos[tc.Node] = tc.RowPos
	}
	observedRows := saturatingAdd(b.plan.HeaderCount, dataSeq)
	observedCols := max(b.headerCols, b.realizedCols)
	b.plan.ColumnCount = b.resolveColCount(table, observedCols)
	b.plan.RowCount = b.resolveRowCount(table, observedRows)
	multi := table.Multiselectable || b.plan.DataListMultiselectable
	if multi {
		b.plan.TrackSelection = false
	}
	switch {
	case table.Focused:
		b.plan.Focused = true
		b.plan.FocusActiveID = table.ActiveDescendantID
	case b.plan.DataListFocused:
		b.plan.Focused = true
		b.plan.FocusActiveID = b.plan.DataListActiveDescendant
		if b.plan.FocusActiveID == "" && b.plan.TrackSelection && !multi && b.selectedCount == 1 {
			b.plan.FocusActiveID = b.singleSelID
		}
	}
	return b.plan
}

func (b *tablePlanBuilder) resolveColCount(table *platform.AXNode, observedCols int) int {
	if table.ColumnCount != nil && *table.ColumnCount >= 0 {
		return max(*table.ColumnCount, observedCols)
	}
	return observedCols
}

func (b *tablePlanBuilder) resolveRowCount(table *platform.AXNode, observedRows int) int {
	if table.RowCount != nil && *table.RowCount >= 0 {
		return max(*table.RowCount, observedRows)
	}
	if table.Count != nil && *table.Count >= 0 {
		return max(*table.Count, observedRows)
	}
	if b.plan.DataList != nil && b.plan.DataList.Count != nil && *b.plan.DataList.Count >= 0 {
		return max(saturatingAdd(b.plan.HeaderCount, *b.plan.DataList.Count), observedRows)
	}
	return observedRows
}

func tableCellCounts(row *platform.AXNode) (headings, cells int) {
	for _, part := range row.Children {
		if part == nil {
			continue
		}
		switch part.Role {
		case "columnheader":
			headings++
		case "cell", "gridcell":
			cells++
		}
	}
	return headings, cells
}

// NextCellPos resolves a cell's zero-based table coordinates relative to
// parentRow and *colSeq. Implicit columns skip any occupied CellSpan covering
// parentRow.Row. Explicit RowIndex/ColumnIndex values (>= 0) are preserved.
// When spans is non-nil and rowSpan > 1 or colSpan > 1, the cell's occupied
// region is appended with math.MaxInt saturation to prevent integer overflow.
func NextCellPos(parentRow CellPos, cell *platform.AXNode, colSeq *int, rowSpan, colSpan int, spans *[]CellSpan) CellPos {
	if cell == nil || !IsTableCellRole(cell.Role) {
		return CellPos{}
	}
	rowIdx := parentRow.Row
	hasRow := parentRow.HasRow
	if cell.RowIndex != nil && *cell.RowIndex >= 0 {
		rowIdx = *cell.RowIndex
		hasRow = true
	}
	if hasRow && rowIdx < 0 {
		rowIdx = 0
	}
	colIdx := 0
	if colSeq != nil && *colSeq >= 0 {
		colIdx = *colSeq
	}
	if cell.ColumnIndex != nil && *cell.ColumnIndex >= 0 {
		colIdx = *cell.ColumnIndex
	} else if spans != nil && hasRow {
		colIdx = skipOccupiedColumns(rowIdx, colIdx, *spans)
	}
	rSpan := max(rowSpan, 1)
	cSpan := max(colSpan, 1)
	if spans != nil && hasRow && (rSpan > 1 || cSpan > 1) {
		*spans = append(*spans, CellSpan{
			RowStart: rowIdx,
			RowEnd:   spanLast(rowIdx, rSpan),
			ColStart: colIdx,
			ColEnd:   spanLast(colIdx, cSpan),
		})
	}
	if colSeq != nil {
		*colSeq = saturatingAdd(colIdx, cSpan)
	}
	return CellPos{HasRow: hasRow, HasCol: true, Row: rowIdx, Col: colIdx}
}

func skipOccupiedColumns(row, col int, spans []CellSpan) int {
	for {
		advanced := false
		for _, s := range spans {
			if row < s.RowStart || row > s.RowEnd || col < s.ColStart || col > s.ColEnd {
				continue
			}
			if s.ColEnd == math.MaxInt {
				return math.MaxInt
			}
			col = s.ColEnd + 1
			advanced = true
		}
		if !advanced {
			return col
		}
	}
}

func spanLast(start, span int) int {
	start = max(start, 0)
	if span <= 1 {
		return start
	}
	if span-1 > math.MaxInt-start {
		return math.MaxInt
	}
	return start + span - 1
}

func saturatingAdd(a, b int) int {
	a = max(a, 0)
	if b > math.MaxInt-a {
		return math.MaxInt
	}
	return a + b
}
