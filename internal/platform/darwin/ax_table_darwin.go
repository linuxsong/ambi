//go:build darwin && !ios && arm64

package darwin

import (
	"slices"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// axTablePos holds table-resolved row and column coordinates for rows and cells.
type axTablePos struct {
	hasRow, hasCol bool
	rowIdx, colIdx int
}

// axTableState stores published table counts and selected row keys for change
// notifications without retaining Objective-C element pointers across publishes.
type axTableState struct {
	rowCount, colCount int
	hasCounts          bool
	selectedKeys       []axKey
}

// axTableChild is a flattened direct child of a table or treegrid after
// unwrapping layout containers, carrying the effective scroll offset, clip,
// and resolved row position from its original container chain.
type axTableChild struct {
	node     *platform.AXNode
	dx, dy   float32
	clip     axClip
	rowPos   axTablePos
	isHeader bool
}

// axTablePlan holds the flattened children, counts, and delegated focus state
// derived from a table or treegrid node.
type axTablePlan struct {
	children      []axTableChild
	rowCount      int
	colCount      int
	focused       bool
	focusActiveID string
}

type axTablePlanBuilder struct {
	children      []axTableChild
	dataList      *platform.AXNode
	headerCount   int
	headerCols    int
	realizedCols  int
	focused       bool
	focusActiveID string
	trackSel      bool
	selectedCount int
	singleSelID   string
}

func isTableContainerRole(role string) bool {
	return role == "table" || role == "treegrid"
}

func isTableCellRole(role string) bool {
	return role == "cell" || role == "gridcell" || role == "columnheader"
}

func hasTableContent(n *platform.AXNode, allowList bool) bool {
	for _, c := range n.Children {
		if c == nil {
			continue
		}
		switch c.Role {
		case "row":
			return true
		case "list":
			if allowList {
				return true
			}
		case "group", "scrollarea":
			if hasTableContent(c, allowList) {
				return true
			}
		}
	}
	return false
}

func axTableCellCounts(row *platform.AXNode) (headings, cells int) {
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

func advanceTableSpace(c *platform.AXNode, dx, dy float32, clip axClip) (float32, float32, axClip) {
	if !c.Scroller {
		return dx, dy, clip
	}
	return dx + c.ShiftX, dy + c.ShiftY, clip.childClipFor(c)
}

func (b *axTablePlanBuilder) scan(nodes []*platform.AXNode, dx, dy float32, clip axClip, inDataList bool) {
	for _, c := range nodes {
		if c == nil {
			continue
		}
		switch c.Role {
		case "list":
			if b.dataList != nil {
				b.children = append(b.children, axTableChild{node: c, dx: dx, dy: dy, clip: clip})
				continue
			}
			b.dataList = c
			if !b.focused && c.Focused {
				b.focused = true
				b.focusActiveID = c.ActiveDescendantID
				b.trackSel = c.ActiveDescendantID == "" && !c.Multiselectable
			}
			cdx, cdy, cclip := advanceTableSpace(c, dx, dy, clip)
			b.scan(c.Children, cdx, cdy, cclip, true)
		case "group", "scrollarea":
			if !hasTableContent(c, b.dataList == nil) {
				b.children = append(b.children, axTableChild{node: c, dx: dx, dy: dy, clip: clip})
				continue
			}
			cdx, cdy, cclip := advanceTableSpace(c, dx, dy, clip)
			b.scan(c.Children, cdx, cdy, cclip, inDataList)
		case "row":
			b.addRow(c, dx, dy, clip, inDataList)
		default:
			b.children = append(b.children, axTableChild{node: c, dx: dx, dy: dy, clip: clip})
		}
	}
}

func (b *axTablePlanBuilder) addRow(row *platform.AXNode, dx, dy float32, clip axClip, inDataList bool) {
	headings, cells := axTableCellCounts(row)
	isHeader := b.dataList == nil && headings > 0
	var pos axTablePos
	if isHeader {
		pos = axTablePos{hasRow: true, rowIdx: b.headerCount}
		b.headerCount++
		b.headerCols = max(b.headerCols, headings)
	} else {
		b.realizedCols = max(b.realizedCols, cells)
		if inDataList && b.trackSel && row.Selected && row.ID != "" {
			b.selectedCount++
			b.singleSelID = row.ID
		}
	}
	b.children = append(b.children, axTableChild{
		node:     row,
		dx:       dx,
		dy:       dy,
		clip:     clip,
		rowPos:   pos,
		isHeader: isHeader,
	})
}

func (b *axTablePlanBuilder) finalize(table *platform.AXNode) axTablePlan {
	dataSeq := 0
	for i := range b.children {
		tc := &b.children[i]
		if tc.node == nil || tc.node.Role != "row" || tc.isHeader {
			continue
		}
		rowIdx := b.headerCount + dataSeq
		if tc.node.RowIndex != nil && *tc.node.RowIndex >= 0 {
			rowIdx = *tc.node.RowIndex
		} else if tc.node.Index != nil && *tc.node.Index >= 0 {
			rowIdx = b.headerCount + *tc.node.Index
		}
		tc.rowPos = axTablePos{hasRow: true, rowIdx: rowIdx}
		dataSeq++
	}
	plan := axTablePlan{
		children: b.children,
		colCount: b.resolveColCount(table),
		rowCount: b.resolveRowCount(table, b.headerCount+dataSeq),
	}
	switch {
	case table.Focused:
		plan.focused = true
		plan.focusActiveID = table.ActiveDescendantID
	case b.focused:
		plan.focused = true
		plan.focusActiveID = b.focusActiveID
		if plan.focusActiveID == "" && b.trackSel && b.selectedCount == 1 {
			plan.focusActiveID = b.singleSelID
		}
	}
	return plan
}

func (b *axTablePlanBuilder) resolveColCount(table *platform.AXNode) int {
	if table.ColumnCount != nil && *table.ColumnCount >= 0 {
		return *table.ColumnCount
	}
	if b.headerCols > 0 {
		return b.headerCols
	}
	return b.realizedCols
}

func (b *axTablePlanBuilder) resolveRowCount(table *platform.AXNode, totalRows int) int {
	if table.RowCount != nil && *table.RowCount >= 0 {
		return *table.RowCount
	}
	if table.Count != nil && *table.Count >= 0 {
		return *table.Count
	}
	if b.dataList != nil && b.dataList.Count != nil && *b.dataList.Count >= 0 {
		return b.headerCount + *b.dataList.Count
	}
	return totalRows
}

func buildAXTablePlan(table *platform.AXNode, dx, dy float32, clip axClip) axTablePlan {
	var b axTablePlanBuilder
	b.scan(table.Children, dx, dy, clip, false)
	return b.finalize(table)
}

func (w *window) axTableChildren(plan axTablePlan, prevKids []axKid, parentKey axKey, parent objc.ID, ctx axCollectionCtx, pub *axPublish) ([]axKid, bool) {
	ax := &w.ax
	clearPlacedStandIns(ax, prevKids, parentKey)
	var out []axKid
	if len(plan.children) > 0 {
		out = make([]axKid, len(plan.children))
	}
	for i, tc := range plan.children {
		if tc.node == nil {
			continue
		}
		key := nodeKey(tc.node, parentKey, i)
		if v := pub.standIn(tc.node); v != 0 {
			out[i] = axKid{key: key, el: v, standIn: true}
			recordPlacedStandIn(ax, tc.node.ID, parentKey)
			continue
		}
		childCtx := axCtxNone
		if tc.node.Role == "row" {
			childCtx = ctx
		}
		if el := w.axElement(tc.node, key, parentKey, parent, tc.dx, tc.dy, tc.clip, childCtx, tc.rowPos, pub); el != 0 {
			out[i] = axKid{key: key, el: el}
		}
	}
	return out, w.diffAXKids(out, prevKids, parentKey, pub)
}

func (w *window) syncAXTableAttrs(el objc.ID, plan axTablePlan, kids []axKid, prev *axTableState, existed bool, pub *axPublish) *axTableState {
	rows := send(class("NSMutableArray"), "array")
	visibleRows := send(class("NSMutableArray"), "array")
	selectedRows := send(class("NSMutableArray"), "array")
	colHeaders := send(class("NSMutableArray"), "array")
	var selectedKeys []axKey

	for i, tc := range plan.children {
		if tc.node == nil || tc.node.Role != "row" {
			continue
		}
		k := kids[i]
		if k.el == 0 || k.standIn {
			continue
		}
		send(rows, "addObject:", k.el)
		rowInfo := w.ax.nodes[k.key]
		if rowInfo != nil && rowInfo.w > 0 && rowInfo.h > 0 {
			send(visibleRows, "addObject:", k.el)
		}
		if tc.node.Selected {
			send(selectedRows, "addObject:", k.el)
			selectedKeys = append(selectedKeys, k.key)
		}
		if tc.isHeader && rowInfo != nil {
			w.appendColumnHeaders(colHeaders, rowInfo)
		}
	}

	send(el, "setAccessibilityRows:", rows)
	send(el, "setAccessibilityVisibleRows:", visibleRows)
	send(el, "setAccessibilitySelectedRows:", selectedRows)
	send(el, "setAccessibilityColumnHeaderUIElements:", colHeaders)
	if !existed || prev == nil || !prev.hasCounts || prev.rowCount != plan.rowCount {
		send(el, "setAccessibilityRowCount:", int64(plan.rowCount))
	}
	if !existed || prev == nil || !prev.hasCounts || prev.colCount != plan.colCount {
		send(el, "setAccessibilityColumnCount:", int64(plan.colCount))
	}
	var prevSel []axKey
	if existed && prev != nil {
		prevSel = prev.selectedKeys
	}
	if existed && !slices.Equal(prevSel, selectedKeys) {
		pub.notes = append(pub.notes, axNote{el, "AXSelectedRowsChanged"})
	}
	return &axTableState{
		rowCount:     plan.rowCount,
		colCount:     plan.colCount,
		hasCounts:    true,
		selectedKeys: selectedKeys,
	}
}

func (w *window) appendColumnHeaders(dst objc.ID, rowInfo *axInfo) {
	for _, ck := range rowInfo.kids {
		if ck.el == 0 || ck.standIn {
			continue
		}
		cellInfo := w.ax.nodes[ck.key]
		if cellInfo != nil && cellInfo.node != nil && cellInfo.node.Role == "columnheader" {
			send(dst, "addObject:", ck.el)
		}
	}
}

func tableChildPos(isTableRow bool, parentRowPos axTablePos, c *platform.AXNode, colSeq *int) axTablePos {
	if !isTableRow || !isTableCellRole(c.Role) {
		return axTablePos{}
	}
	rowIdx := parentRowPos.rowIdx
	hasRow := parentRowPos.hasRow
	if c.RowIndex != nil && *c.RowIndex >= 0 {
		rowIdx = *c.RowIndex
		hasRow = true
	}
	colIdx := *colSeq
	if c.ColumnIndex != nil && *c.ColumnIndex >= 0 {
		colIdx = *c.ColumnIndex
	}
	*colSeq = colIdx + 1
	return axTablePos{hasRow: hasRow, hasCol: true, rowIdx: rowIdx, colIdx: colIdx}
}

func syncAXTablePosAttrs(el objc.ID, n *platform.AXNode, ctx axCollectionCtx, cur, prev axTablePos, existed bool) {
	if existed && cur == prev {
		return
	}
	if n.Role == "row" && ctx != axCtxNone && cur.hasRow {
		send(el, "setAccessibilityIndex:", int64(cur.rowIdx))
		return
	}
	if !isTableCellRole(n.Role) {
		return
	}
	if cur.hasRow {
		msgSetRange(el, sel("setAccessibilityRowIndexRange:"), nsRange{Location: uint64(cur.rowIdx), Length: 1})
	}
	if cur.hasCol {
		msgSetRange(el, sel("setAccessibilityColumnIndexRange:"), nsRange{Location: uint64(cur.colIdx), Length: 1})
	}
}
