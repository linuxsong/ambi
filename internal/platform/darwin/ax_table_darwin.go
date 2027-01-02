//go:build darwin && !ios && arm64

package darwin

import (
	"slices"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

// axTableState stores published table counts and selected row keys for change
// notifications without retaining Objective-C element pointers across publishes.
type axTableState struct {
	rowCount, colCount int
	hasCounts          bool
	selectedKeys       []axKey
}

type axTableRowEntry struct {
	node     *platform.AXNode
	key      axKey
	el       objc.ID
	isHeader bool
}

// axTableCtx holds stack-scoped state while publishing a table container and
// its retained semantic wrappers, keeping axInfo free of table-walk fields.
type axTableCtx struct {
	plan       axplan.TablePlan
	ctx        axCollectionCtx
	headerRows map[*platform.AXNode]bool
	rows       []axTableRowEntry
	visiting   map[*platform.AXNode]struct{}
}

func isDarwinTableContainer(n *platform.AXNode) bool {
	return n != nil && axplan.IsTableContainerRole(n.Role) && !(n.Role == "grid" && n.GridView)
}

func advanceTableSpace(c *platform.AXNode, dx, dy float32, clip axClip) (float32, float32, axClip) {
	if !c.Scroller {
		return dx, dy, clip
	}
	return dx + c.ShiftX, dy + c.ShiftY, clip.childClipFor(c)
}

func newAXTableCtx(table *platform.AXNode, ctx axCollectionCtx) axTableCtx {
	plan := axplan.PlanTable(table)
	var headers map[*platform.AXNode]bool
	if plan.HeaderCount > 0 {
		headers = make(map[*platform.AXNode]bool, plan.HeaderCount)
		for i := range plan.Children {
			if tc := &plan.Children[i]; tc.IsHeader && tc.Node != nil {
				headers[tc.Node] = true
			}
		}
	}
	return axTableCtx{
		plan:       plan,
		ctx:        ctx,
		headerRows: headers,
		visiting:   map[*platform.AXNode]struct{}{table: {}},
	}
}

func (w *window) axTableChildren(nodes []*platform.AXNode, prevKids []axKid, parentKey axKey, parent objc.ID, dx, dy float32, clip axClip, tctx *axTableCtx, depth int, pub *axPublish) ([]axKid, bool) {
	clearPlacedStandIns(&w.ax, prevKids, parentKey)
	var out []axKid
	w.appendAXTableKids(nodes, parentKey, parent, dx, dy, clip, tctx, depth, &out, pub)
	return out, w.diffAXKids(out, prevKids, parentKey, pub)
}

func (w *window) appendAXTableKids(nodes []*platform.AXNode, parentKey axKey, parent objc.ID, dx, dy float32, clip axClip, tctx *axTableCtx, depth int, out *[]axKid, pub *axPublish) {
	if depth > axplan.MaxTableWalkDepth {
		return
	}
	for _, c := range nodes {
		if c == nil {
			continue
		}
		if _, seen := tctx.visiting[c]; seen {
			continue
		}
		w.appendAXTableChild(c, parentKey, parent, dx, dy, clip, tctx, depth, out, pub)
	}
}

func (w *window) appendAXTableChild(c *platform.AXNode, parentKey axKey, parent objc.ID, dx, dy float32, clip axClip, tctx *axTableCtx, depth int, out *[]axKid, pub *axPublish) {
	if c == tctx.plan.DataList || tctx.plan.IsNeutralWrapper(c) {
		tctx.visiting[c] = struct{}{}
		cdx, cdy, cclip := advanceTableSpace(c, dx, dy, clip)
		w.appendAXTableKids(c.Children, parentKey, parent, cdx, cdy, cclip, tctx, depth+1, out, pub)
		delete(tctx.visiting, c)
		return
	}
	key := nodeKey(c, parentKey, len(*out))
	if v := pub.standIn(c); v != 0 {
		*out = append(*out, axKid{key: key, el: v, standIn: true})
		recordPlacedStandIn(&w.ax, c.ID, parentKey)
		return
	}
	if tctx.plan.IsRetainedWrapper(c) {
		tctx.visiting[c] = struct{}{}
		el := w.axElement(c, key, parentKey, parent, dx, dy, clip, axCtxNone, axplan.CellPos{}, tctx, depth+1, pub)
		delete(tctx.visiting, c)
		if el != 0 {
			*out = append(*out, axKid{key: key, el: el})
		}
		return
	}
	childCtx := axCtxNone
	var rowPos axplan.CellPos
	if c.Role == "row" {
		childCtx = tctx.ctx
		rowPos = tctx.plan.RowPos[c]
	}
	el := w.axElement(c, key, parentKey, parent, dx, dy, clip, childCtx, rowPos, nil, 0, pub)
	if el == 0 {
		return
	}
	*out = append(*out, axKid{key: key, el: el})
	if c.Role == "row" {
		tctx.rows = append(tctx.rows, axTableRowEntry{
			node:     c,
			key:      key,
			el:       el,
			isHeader: tctx.headerRows[c],
		})
	}
}

func (w *window) syncAXTableAttrs(el objc.ID, tctx *axTableCtx, prev *axTableState, existed bool, pub *axPublish) *axTableState {
	rows := send(class("NSMutableArray"), "array")
	visibleRows := send(class("NSMutableArray"), "array")
	selectedRows := send(class("NSMutableArray"), "array")
	colHeaders := send(class("NSMutableArray"), "array")
	var selectedKeys []axKey

	for _, r := range tctx.rows {
		send(rows, "addObject:", r.el)
		rowInfo := w.ax.nodes[r.key]
		if rowInfo != nil && rowInfo.w > 0 && rowInfo.h > 0 {
			send(visibleRows, "addObject:", r.el)
		}
		if r.node.Selected {
			send(selectedRows, "addObject:", r.el)
			selectedKeys = append(selectedKeys, r.key)
		}
		if r.isHeader && rowInfo != nil {
			w.appendColumnHeaders(colHeaders, rowInfo)
		}
	}

	send(el, "setAccessibilityRows:", rows)
	send(el, "setAccessibilityVisibleRows:", visibleRows)
	send(el, "setAccessibilitySelectedRows:", selectedRows)
	send(el, "setAccessibilityColumnHeaderUIElements:", colHeaders)
	if !existed || prev == nil || !prev.hasCounts || prev.rowCount != tctx.plan.RowCount {
		send(el, "setAccessibilityRowCount:", int64(tctx.plan.RowCount))
	}
	if !existed || prev == nil || !prev.hasCounts || prev.colCount != tctx.plan.ColumnCount {
		send(el, "setAccessibilityColumnCount:", int64(tctx.plan.ColumnCount))
	}
	var prevSel []axKey
	if existed && prev != nil {
		prevSel = prev.selectedKeys
	}
	if existed && !slices.Equal(prevSel, selectedKeys) {
		pub.notes = append(pub.notes, axNote{el, "AXSelectedRowsChanged"})
	}
	return &axTableState{
		rowCount:     tctx.plan.RowCount,
		colCount:     tctx.plan.ColumnCount,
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

func syncAXTablePosAttrs(el objc.ID, n *platform.AXNode, ctx axCollectionCtx, cur, prev axplan.CellPos, existed bool) {
	if existed && cur == prev {
		return
	}
	if n.Role == "row" && ctx != axCtxNone && cur.HasRow {
		send(el, "setAccessibilityIndex:", int64(cur.Row))
		return
	}
	if !axplan.IsTableCellRole(n.Role) {
		return
	}
	if cur.HasRow {
		msgSetRange(el, sel("setAccessibilityRowIndexRange:"), nsRange{Location: uint64(cur.Row), Length: 1})
	}
	if cur.HasCol {
		msgSetRange(el, sel("setAccessibilityColumnIndexRange:"), nsRange{Location: uint64(cur.Col), Length: 1})
	}
}
