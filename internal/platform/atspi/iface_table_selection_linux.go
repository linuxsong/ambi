//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"cmp"
	"math"
	"slices"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const (
	xmlTableInterface = `
  <interface name="org.a11y.atspi.Table">
    <property name="version" type="u" access="read"/>
    <property name="NRows" type="i" access="read"/>
    <property name="NColumns" type="i" access="read"/>
    <property name="Caption" type="(so)" access="read"/>
    <property name="Summary" type="(so)" access="read"/>
    <property name="NSelectedRows" type="i" access="read"/>
    <property name="NSelectedColumns" type="i" access="read"/>
    <method name="GetAccessibleAt"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="(so)"/></method>
    <method name="GetIndexAt"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetRowAtIndex"><arg direction="in" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetColumnAtIndex"><arg direction="in" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetRowColumnExtentsAtIndex"><arg direction="in" type="i"/><arg direction="out" type="b"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="b"/></method>
    <method name="GetRowDescription"><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="GetColumnDescription"><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="GetRowExtentAt"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetColumnExtentAt"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetRowHeader"><arg direction="in" type="i"/><arg direction="out" type="(so)"/></method>
    <method name="GetColumnHeader"><arg direction="in" type="i"/><arg direction="out" type="(so)"/></method>
    <method name="GetSelectedRows"><arg direction="out" type="ai"/></method>
    <method name="GetSelectedColumns"><arg direction="out" type="ai"/></method>
    <method name="IsRowSelected"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="IsColumnSelected"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="IsSelected"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="AddRowSelection"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="RemoveRowSelection"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="AddColumnSelection"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="RemoveColumnSelection"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
  </interface>`

	xmlTableCellInterface = `
  <interface name="org.a11y.atspi.TableCell">
    <property name="version" type="u" access="read"/>
    <property name="ColumnSpan" type="i" access="read"/>
    <property name="RowSpan" type="i" access="read"/>
    <property name="Position" type="(ii)" access="read"/>
    <property name="Table" type="(so)" access="read"/>
    <method name="GetRowColumnSpan"><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetColumnHeaderCells"><arg direction="out" type="a(so)"/></method>
    <method name="GetRowHeaderCells"><arg direction="out" type="a(so)"/></method>
  </interface>`

	xmlSelectionInterface = `
  <interface name="org.a11y.atspi.Selection">
    <property name="version" type="u" access="read"/>
    <property name="NSelectedChildren" type="i" access="read"/>
    <method name="GetSelectedChild"><arg direction="in" type="i"/><arg direction="out" type="(so)"/></method>
    <method name="IsChildSelected"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="SelectChild"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="DeselectChild"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="DeselectSelectedChild"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="SelectAll"><arg direction="out" type="b"/></method>
    <method name="ClearSelection"><arg direction="out" type="b"/></method>
  </interface>`
)

// cellPosWire encodes the AT-SPI2 TableCell.Position (ii) property tuple.
type cellPosWire struct {
	Row, Col int32
}

type cellCoord struct {
	row, col int32
}

type pubTableCell struct {
	tableNodeID    uint64
	row            int32
	col            int32
	rowSpan        int32
	colSpan        int32
	isColumnHeader bool
}

type pubTableRow struct {
	nodeID   uint64
	rowIdx   int32
	isHeader bool
	selected bool
}

type pubTable struct {
	nRows           int32
	nCols           int32
	cellsByPos      map[cellCoord]uint64
	indexToCell     map[int32]cellCoord
	rowsByIdx       map[int32]pubTableRow
	colHeaders      map[int32]uint64
	selectedRows    []int32
	multiselectable bool
}

type pubSelection struct {
	selectedChildIndices []int32
	multiselectable      bool
}

func exposesSelectionInterface(role Role) bool {
	switch role {
	case RolePageTabList, RoleListBox, RoleTree, RoleTable, RoleTreeTable, RoleMenuBar, RoleMenu:
		return true
	default:
		return false
	}
}

func isDirectSelectionMember(containerRole, childRole string, isHeaderRow bool) bool {
	switch containerRole {
	case "table", "treegrid", "grid":
		return childRole == "row" && !isHeaderRow
	case "listbox", "list":
		return childRole == "option" || childRole == "row"
	case "tablist":
		return childRole == "tab"
	case "tree":
		return childRole == "treeitem"
	case "menu", "menubar":
		return isMenuSelectableRole(childRole)
	default:
		return false
	}
}

func isMenuSelectableRole(role string) bool {
	return role == "menuitem" || role == "menuitemcheckbox" || role == "menuitemradio"
}

func isToggleMenuItemRole(role string) bool {
	return role == "menuitemcheckbox" || role == "menuitemradio"
}

func allowsPressSelection(role, containerRole string, inInteractiveList bool) bool {
	switch role {
	case "tab", "treeitem":
		return true
	case "menuitem", "menuitemcheckbox", "menuitemradio":
		return true
	case "row":
		return inInteractiveList || containerRole == "listbox" || axplan.IsTableContainerRole(containerRole)
	default:
		return false
	}
}

func selectActionForNode(n *platform.AXNode, containerRole string, inInteractiveList bool) (action string, alreadySelected bool, ok bool) {
	if n == nil || n.Disabled {
		return "", false, false
	}
	// HighlightableSuggestion is an independent flag whose Nodes' Actions slice
	// does not contain "highlight_suggestion" (matches iface_action_value_linux.go).
	if n.HighlightableSuggestion {
		return "highlight_suggestion", false, true
	}
	if n.Selected {
		return "", true, true
	}
	if axplan.HasAction(n, "select") {
		return "select", false, true
	}
	if axplan.HasAction(n, "toggle") && isToggleMenuItemRole(n.Role) {
		return "toggle", false, true
	}
	if axplan.HasAction(n, "press") && allowsPressSelection(n.Role, containerRole, inInteractiveList) {
		return "press", false, true
	}
	return "", false, false
}

func deselectActionForNode(n *platform.AXNode) (action string, alreadyUnselected bool, ok bool) {
	if n == nil || n.Disabled {
		return "", false, false
	}
	if !n.Selected {
		return "", true, true
	}
	if axplan.HasAction(n, "deselect") {
		return "deselect", false, true
	}
	if axplan.HasAction(n, "toggle") && isToggleMenuItemRole(n.Role) {
		return "toggle", false, true
	}
	return "", false, false
}

func tableFlatIndex(row, col, nRows, nCols int32) (int32, bool) {
	if row < 0 || row >= nRows || col < 0 || col >= nCols {
		return 0, false
	}
	flat := int64(row)*int64(nCols) + int64(col)
	if flat > math.MaxInt32 {
		return 0, false
	}
	return int32(flat), true
}

func newPubTableBuilder(tp *axplan.TablePlan, multiselectable bool) *pubTable {
	return &pubTable{
		nRows:           clampInt32(int64(max(tp.RowCount, 0))),
		nCols:           clampInt32(int64(max(tp.ColumnCount, 0))),
		cellsByPos:      make(map[cellCoord]uint64),
		indexToCell:     make(map[int32]cellCoord),
		rowsByIdx:       make(map[int32]pubTableRow),
		colHeaders:      make(map[int32]uint64),
		multiselectable: multiselectable,
	}
}

func buildHeaderRowSet(tp *axplan.TablePlan) map[*platform.AXNode]bool {
	if tp == nil || tp.HeaderCount == 0 {
		return nil
	}
	headers := make(map[*platform.AXNode]bool, tp.HeaderCount)
	for _, tc := range tp.Children {
		if tc.IsHeader && tc.Node != nil {
			headers[tc.Node] = true
		}
	}
	return headers
}

func registerTableRow(pctx treeParentCtx, n *platform.AXNode, entryID uint64) bool {
	if pctx.tableBuilder == nil || pctx.inTableRow || n.Role != "row" {
		return false
	}
	isHeader := pctx.headerRows[n]
	pos, ok := pctx.tablePlan.RowPos[n]
	// Require rowIdx < math.MaxInt32 so rowIdx+1 stays representable in int32.
	if !ok || !pos.HasRow || pos.Row < 0 || pos.Row >= math.MaxInt32 {
		return isHeader
	}
	rowIdx := int32(pos.Row)
	if _, exists := pctx.tableBuilder.rowsByIdx[rowIdx]; !exists {
		pctx.tableBuilder.rowsByIdx[rowIdx] = pubTableRow{
			nodeID:   entryID,
			rowIdx:   rowIdx,
			isHeader: isHeader,
			selected: n.Selected,
		}
		pctx.tableBuilder.nRows = max(pctx.tableBuilder.nRows, rowIdx+1)
	}
	return isHeader
}

func buildTableCell(pctx treeParentCtx, n *platform.AXNode, entryID uint64) *pubTableCell {
	if !pctx.inTableRow || pctx.tableBuilder == nil || !axplan.IsTableCellRole(n.Role) {
		return nil
	}
	pos := axplan.NextCellPos(pctx.rowPos, n, pctx.colSeq, 1, 1, nil)
	cellRow, cellCol := int32(-1), int32(-1)
	if pos.HasRow {
		cellRow = clampInt32(int64(pos.Row))
	}
	if pos.HasCol {
		cellCol = clampInt32(int64(pos.Col))
	}
	isColHeader := n.Role == "columnheader"
	tbl := pctx.tableBuilder
	if pos.HasRow && pos.HasCol && pos.Row >= 0 && pos.Row < math.MaxInt32 && pos.Col >= 0 && pos.Col < math.MaxInt32 {
		r32, c32 := int32(pos.Row), int32(pos.Col)
		coord := cellCoord{row: r32, col: c32}
		if _, hasCoord := tbl.cellsByPos[coord]; !hasCoord {
			tbl.cellsByPos[coord] = entryID
			tbl.nRows = max(tbl.nRows, r32+1)
			tbl.nCols = max(tbl.nCols, c32+1)
		}
	}
	if isColHeader && pctx.tablePlan != nil {
		if colIdx, ok := pctx.tablePlan.ColumnHeaderIndices[n]; ok && colIdx >= 0 && colIdx < math.MaxInt32 {
			c32 := int32(colIdx)
			if _, exists := tbl.colHeaders[c32]; !exists {
				tbl.colHeaders[c32] = entryID
				tbl.nCols = max(tbl.nCols, c32+1)
			}
		}
	}
	return &pubTableCell{
		tableNodeID:    pctx.tableNodeID,
		row:            cellRow,
		col:            cellCol,
		rowSpan:        1,
		colSpan:        1,
		isColumnHeader: isColHeader,
	}
}

func finalizeTable(tbl *pubTable) {
	if len(tbl.cellsByPos) > 0 {
		coords := make([]cellCoord, 0, len(tbl.cellsByPos))
		for coord := range tbl.cellsByPos {
			coords = append(coords, coord)
		}
		slices.SortFunc(coords, func(a, b cellCoord) int {
			if a.row != b.row {
				return cmp.Compare(a.row, b.row)
			}
			return cmp.Compare(a.col, b.col)
		})
		for _, coord := range coords {
			if flatIdx, ok := tableFlatIndex(coord.row, coord.col, tbl.nRows, tbl.nCols); ok {
				tbl.indexToCell[flatIdx] = coord
			}
		}
	}
	for idx, r := range tbl.rowsByIdx {
		if !r.isHeader && r.selected {
			tbl.selectedRows = append(tbl.selectedRows, idx)
		}
	}
	slices.Sort(tbl.selectedRows)
}

func buildSelection(nodes map[uint64]*pubNode, parent *pubNode, parentRawRole string, multiselectable bool) *pubSelection {
	var selected []int32
	for i, cid := range parent.children {
		child := nodes[cid]
		if child != nil && child.selected && isDirectSelectionMember(parentRawRole, child.rawRole, child.isHeaderRow) {
			selected = append(selected, int32(i))
		}
	}
	return &pubSelection{
		selectedChildIndices: selected,
		multiselectable:      multiselectable,
	}
}

func collectDirectSelectableChildren(container *platform.AXNode, tp *axplan.TablePlan) []*platform.AXNode {
	if container == nil || container.Role == "webview" {
		return nil
	}
	if tp == nil && axplan.IsTableContainerRole(container.Role) {
		tp = planTablePtr(container)
	}
	headerRows := buildHeaderRowSet(tp)
	visiting := map[*platform.AXNode]struct{}{container: {}}
	var out []*platform.AXNode
	walkDirectSelectable(container.Role, container.Children, tp, headerRows, 1, visiting, &out)
	return out
}

func walkDirectSelectable(
	containerRole string,
	children []*platform.AXNode,
	tp *axplan.TablePlan,
	headerRows map[*platform.AXNode]bool,
	depth int,
	visiting map[*platform.AXNode]struct{},
	out *[]*platform.AXNode,
) {
	if depth > maxTreeDepth {
		return
	}
	for _, child := range children {
		if child == nil || child.Role == "webview" {
			continue
		}
		if _, seen := visiting[child]; seen {
			continue
		}
		if isTablePassthrough(tp, child) {
			visiting[child] = struct{}{}
			walkDirectSelectable(containerRole, child.Children, tp, headerRows, depth+1, visiting, out)
			delete(visiting, child)
			continue
		}
		if isRetainedTableWrapper(tp, child) {
			continue
		}
		if shouldFlattenGroup(child, false) {
			visiting[child] = struct{}{}
			walkDirectSelectable(containerRole, child.Children, nil, headerRows, depth+1, visiting, out)
			delete(visiting, child)
			continue
		}
		if isDirectSelectionMember(containerRole, child.Role, headerRows[child]) {
			*out = append(*out, child)
		}
	}
}

func isTableCellSelected(tbl *pubTable, cell *pubNode, row int32) bool {
	if cell.selected {
		return true
	}
	r, ok := tbl.rowsByIdx[row]
	return ok && !r.isHeader && r.selected
}

func tableColumnHeaderNode(win *winSnapshot, tbl *pubTable, col int32) *pubNode {
	if col < 0 || col >= tbl.nCols {
		return nil
	}
	hid, ok := tbl.colHeaders[col]
	if !ok {
		return nil
	}
	return win.nodes[hid]
}

func canSubmitNodeWrite(n *pubNode) bool {
	return n != nil && n.actionNodeID != "" && !n.fp.disabled
}

func expectNoArgs(body []any, method string) error {
	if len(body) != 0 {
		return makeDBusError(errInvalidArgs, method+" takes no arguments")
	}
	return nil
}

func parseInt32Arg(body []any, method string) (int32, error) {
	if len(body) != 1 {
		return 0, makeDBusError(errInvalidArgs, method+" expects (i)")
	}
	v, ok := body[0].(int32)
	if !ok {
		return 0, makeDBusError(errInvalidArgs, method+" expects (i)")
	}
	return v, nil
}

func parseRowColArgs(body []any, method string) (row, col int32, err error) {
	if len(body) != 2 {
		return 0, 0, makeDBusError(errInvalidArgs, method+" expects (ii)")
	}
	row, ok1 := body[0].(int32)
	col, ok2 := body[1].(int32)
	if !ok1 || !ok2 {
		return 0, 0, makeDBusError(errInvalidArgs, method+" expects (ii)")
	}
	return row, col, nil
}

func isSelectionWriteMethod(method string) bool {
	switch method {
	case "SelectChild", "DeselectChild", "DeselectSelectedChild", "SelectAll", "ClearSelection":
		return true
	default:
		return false
	}
}

func getTableProperty(node *pubNode, prop string) (dbus.Variant, error) {
	tbl := node.table
	switch prop {
	case "version":
		return dbus.MakeVariant(tableIfaceVersion), nil
	case "NRows":
		return dbus.MakeVariant(tbl.nRows), nil
	case "NColumns":
		return dbus.MakeVariant(tbl.nCols), nil
	case "Caption", "Summary":
		return dbus.MakeVariant(nullRef), nil
	case "NSelectedRows":
		return dbus.MakeVariant(int32(len(tbl.selectedRows))), nil
	case "NSelectedColumns":
		return dbus.MakeVariant(int32(0)), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func allTableProperties(node *pubNode) map[string]dbus.Variant {
	tbl := node.table
	return map[string]dbus.Variant{
		"version":          dbus.MakeVariant(tableIfaceVersion),
		"NRows":            dbus.MakeVariant(tbl.nRows),
		"NColumns":         dbus.MakeVariant(tbl.nCols),
		"Caption":          dbus.MakeVariant(nullRef),
		"Summary":          dbus.MakeVariant(nullRef),
		"NSelectedRows":    dbus.MakeVariant(int32(len(tbl.selectedRows))),
		"NSelectedColumns": dbus.MakeVariant(int32(0)),
	}
}

func getTableCellProperty(win *winSnapshot, busName string, node *pubNode, prop string) (dbus.Variant, error) {
	tc := node.tableCell
	switch prop {
	case "version":
		return dbus.MakeVariant(tableCellIfaceVersion), nil
	case "ColumnSpan":
		return dbus.MakeVariant(tc.colSpan), nil
	case "RowSpan":
		return dbus.MakeVariant(tc.rowSpan), nil
	case "Position":
		return dbus.MakeVariant(cellPosWire{Row: tc.row, Col: tc.col}), nil
	case "Table":
		return dbus.MakeVariant(tableOwnerRef(win, busName, tc.tableNodeID)), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func allTableCellProperties(win *winSnapshot, busName string, node *pubNode) map[string]dbus.Variant {
	tc := node.tableCell
	return map[string]dbus.Variant{
		"version":    dbus.MakeVariant(tableCellIfaceVersion),
		"ColumnSpan": dbus.MakeVariant(tc.colSpan),
		"RowSpan":    dbus.MakeVariant(tc.rowSpan),
		"Position":   dbus.MakeVariant(cellPosWire{Row: tc.row, Col: tc.col}),
		"Table":      dbus.MakeVariant(tableOwnerRef(win, busName, tc.tableNodeID)),
	}
}

func tableOwnerRef(win *winSnapshot, busName string, tableNodeID uint64) objectRef {
	if win.nodes[tableNodeID] == nil {
		return nullRef
	}
	return objectRef{Name: busName, Path: formatNodePath(win.winEpoch, tableNodeID)}
}

func getSelectionProperty(node *pubNode, prop string) (dbus.Variant, error) {
	switch prop {
	case "version":
		return dbus.MakeVariant(selectionIfaceVersion), nil
	case "NSelectedChildren":
		return dbus.MakeVariant(int32(len(node.selection.selectedChildIndices))), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func allSelectionProperties(node *pubNode) map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"version":           dbus.MakeVariant(selectionIfaceVersion),
		"NSelectedChildren": dbus.MakeVariant(int32(len(node.selection.selectedChildIndices))),
	}
}

func (r *connRouter) handleTable(obj routedObject, method string, body []any) ([]any, error) {
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceTable) {
		return nil, makeDBusError(errUnknownInterface, tableIface)
	}
	tbl := node.table
	busName := r.busNameString()
	switch method {
	case "GetAccessibleAt":
		row, col, err := parseRowColArgs(body, method)
		if err != nil {
			return nil, err
		}
		cid, ok := tbl.cellsByPos[cellCoord{row: row, col: col}]
		if !ok || win.nodes[cid] == nil {
			return []any{nullRef}, nil
		}
		return []any{objectRef{Name: busName, Path: formatNodePath(win.winEpoch, cid)}}, nil
	case "GetIndexAt":
		row, col, err := parseRowColArgs(body, method)
		if err != nil {
			return nil, err
		}
		if _, ok := tbl.cellsByPos[cellCoord{row: row, col: col}]; !ok {
			return []any{int32(-1)}, nil
		}
		flatIdx, ok := tableFlatIndex(row, col, tbl.nRows, tbl.nCols)
		if !ok {
			return []any{int32(-1)}, nil
		}
		return []any{flatIdx}, nil
	case "GetRowAtIndex", "GetColumnAtIndex":
		idx, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		coord, ok := tbl.indexToCell[idx]
		if !ok {
			return []any{int32(-1)}, nil
		}
		if method == "GetRowAtIndex" {
			return []any{coord.row}, nil
		}
		return []any{coord.col}, nil
	case "GetRowColumnExtentsAtIndex":
		idx, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		coord, ok := tbl.indexToCell[idx]
		if !ok {
			return []any{false, int32(-1), int32(-1), int32(0), int32(0), false}, nil
		}
		cell := win.nodes[tbl.cellsByPos[coord]]
		if cell == nil {
			return []any{false, int32(-1), int32(-1), int32(0), int32(0), false}, nil
		}
		return []any{true, coord.row, coord.col, cell.tableCell.rowSpan, cell.tableCell.colSpan, isTableCellSelected(tbl, cell, coord.row)}, nil
	case "GetRowDescription":
		if _, err := parseInt32Arg(body, method); err != nil {
			return nil, err
		}
		return []any{""}, nil
	case "GetColumnDescription":
		col, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		header := tableColumnHeaderNode(win, tbl, col)
		if header == nil {
			return []any{""}, nil
		}
		return []any{header.name}, nil
	case "GetRowExtentAt", "GetColumnExtentAt":
		row, col, err := parseRowColArgs(body, method)
		if err != nil {
			return nil, err
		}
		cell := win.nodes[tbl.cellsByPos[cellCoord{row: row, col: col}]]
		if cell == nil {
			return []any{int32(0)}, nil
		}
		if method == "GetRowExtentAt" {
			return []any{cell.tableCell.rowSpan}, nil
		}
		return []any{cell.tableCell.colSpan}, nil
	case "GetRowHeader":
		if _, err := parseInt32Arg(body, method); err != nil {
			return nil, err
		}
		return []any{nullRef}, nil
	case "GetColumnHeader":
		col, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		header := tableColumnHeaderNode(win, tbl, col)
		if header == nil {
			return []any{nullRef}, nil
		}
		return []any{objectRef{Name: busName, Path: formatNodePath(win.winEpoch, header.id)}}, nil
	case "GetSelectedRows":
		if err := expectNoArgs(body, method); err != nil {
			return nil, err
		}
		if len(tbl.selectedRows) == 0 {
			return []any{[]int32{}}, nil
		}
		return []any{slices.Clone(tbl.selectedRows)}, nil
	case "GetSelectedColumns":
		if err := expectNoArgs(body, method); err != nil {
			return nil, err
		}
		return []any{[]int32{}}, nil
	case "IsRowSelected":
		row, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		rowInfo, ok := tbl.rowsByIdx[row]
		return []any{ok && !rowInfo.isHeader && rowInfo.selected}, nil
	case "IsColumnSelected", "AddColumnSelection", "RemoveColumnSelection":
		if _, err := parseInt32Arg(body, method); err != nil {
			return nil, err
		}
		return []any{false}, nil
	case "IsSelected":
		row, col, err := parseRowColArgs(body, method)
		if err != nil {
			return nil, err
		}
		cell := win.nodes[tbl.cellsByPos[cellCoord{row: row, col: col}]]
		return []any{cell != nil && isTableCellSelected(tbl, cell, row)}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func (r *connRouter) handleTableCell(obj routedObject, method string, body []any) ([]any, error) {
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceTableCell) {
		return nil, makeDBusError(errUnknownInterface, tableCellIface)
	}
	if err := expectNoArgs(body, method); err != nil {
		return nil, err
	}
	tc := node.tableCell
	switch method {
	case "GetRowColumnSpan":
		return []any{tc.row, tc.col, tc.rowSpan, tc.colSpan}, nil
	case "GetColumnHeaderCells":
		if tc.isColumnHeader {
			return []any{[]objectRef{}}, nil
		}
		tblNode := win.nodes[tc.tableNodeID]
		if tblNode == nil || tblNode.table == nil {
			return []any{[]objectRef{}}, nil
		}
		header := tableColumnHeaderNode(win, tblNode.table, tc.col)
		if header == nil || header.id == node.id {
			return []any{[]objectRef{}}, nil
		}
		return []any{[]objectRef{{Name: r.busNameString(), Path: formatNodePath(win.winEpoch, header.id)}}}, nil
	case "GetRowHeaderCells":
		return []any{[]objectRef{}}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func (r *connRouter) handleSelection(obj routedObject, method string, body []any) ([]any, error) {
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceSelection) {
		return nil, makeDBusError(errUnknownInterface, selectionIface)
	}
	sel := node.selection
	switch method {
	case "GetSelectedChild":
		idx, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		if idx < 0 || int(idx) >= len(sel.selectedChildIndices) {
			return []any{nullRef}, nil
		}
		childIdx := sel.selectedChildIndices[idx]
		if childIdx < 0 || int(childIdx) >= len(node.children) {
			return []any{nullRef}, nil
		}
		childID := node.children[childIdx]
		if win.nodes[childID] == nil {
			return []any{nullRef}, nil
		}
		return []any{objectRef{Name: r.busNameString(), Path: formatNodePath(win.winEpoch, childID)}}, nil
	case "IsChildSelected":
		childIdx, err := parseInt32Arg(body, method)
		if err != nil {
			return nil, err
		}
		if childIdx < 0 || int(childIdx) >= len(node.children) {
			return []any{false}, nil
		}
		_, found := slices.BinarySearch(sel.selectedChildIndices, childIdx)
		return []any{found}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func (r *connRouter) submitBoolWrite(
	pw pendingWrite,
	win *winSnapshot,
	req writeRequest,
	submitted *bool,
	label string,
) ([]any, error) {
	if !pw.queue.submit(pw.seq, req) {
		return []any{false}, nil
	}
	*submitted = true
	if r.terminated.Load() {
		return r.finishCanceledOrClaimed(pw, label+" interrupted after UI claimed the request")
	}
	r.postDrain(win.winEpoch, pw.queue)
	return r.waitBoolWriteResult(pw, label)
}

func (r *connRouter) handleTableWrite(obj routedObject, method string, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	rowIdx, err := parseInt32Arg(env.body, method)
	if err != nil {
		return nil, err
	}
	if !hasPending || r.terminated.Load() {
		return []any{false}, nil
	}
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceTable) {
		return nil, makeDBusError(errUnknownInterface, tableIface)
	}
	rowInfo, ok := node.table.rowsByIdx[rowIdx]
	if !ok || rowInfo.isHeader || win.queue != pw.queue || r.postDrain == nil {
		return []any{false}, nil
	}
	rowNode := win.nodes[rowInfo.nodeID]
	if !canSubmitNodeWrite(node) || !canSubmitNodeWrite(rowNode) {
		return []any{false}, nil
	}
	kind := writeAddRowSelection
	if method == "RemoveRowSelection" {
		kind = writeRemoveRowSelection
	}
	req := writeRequest{
		kind:              kind,
		pubEpoch:          win.pubEpoch,
		winEpoch:          win.winEpoch,
		nodeID:            node.id,
		incarnation:       node.incarnation,
		actionNodeID:      node.actionNodeID,
		fp:                node.fp,
		targetNodeID:      rowNode.id,
		targetIncarnation: rowNode.incarnation,
		targetActionID:    rowNode.actionNodeID,
		targetFP:          rowNode.fp,
	}
	return r.submitBoolWrite(pw, win, req, &submitted, method)
}

func (r *connRouter) handleSelectionWrite(obj routedObject, method string, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	var idx int32
	var err error
	if method == "SelectAll" || method == "ClearSelection" {
		err = expectNoArgs(env.body, method)
	} else {
		idx, err = parseInt32Arg(env.body, method)
	}
	if err != nil {
		return nil, err
	}
	if !hasPending || r.terminated.Load() {
		return []any{false}, nil
	}
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceSelection) {
		return nil, makeDBusError(errUnknownInterface, selectionIface)
	}
	if win.queue != pw.queue || r.postDrain == nil || !canSubmitNodeWrite(node) {
		return []any{false}, nil
	}
	req, ok := buildSelectionWriteRequest(win, node, method, idx)
	if !ok {
		return []any{false}, nil
	}
	return r.submitBoolWrite(pw, win, req, &submitted, method)
}

func buildSelectionWriteRequest(win *winSnapshot, node *pubNode, method string, idx int32) (writeRequest, bool) {
	req := writeRequest{
		pubEpoch:     win.pubEpoch,
		winEpoch:     win.winEpoch,
		nodeID:       node.id,
		incarnation:  node.incarnation,
		actionNodeID: node.actionNodeID,
		fp:           node.fp,
	}
	switch method {
	case "SelectAll":
		if !node.selection.multiselectable {
			return writeRequest{}, false
		}
		req.kind = writeSelectAll
		return req, true
	case "ClearSelection":
		req.kind = writeClearSelection
		return req, true
	case "DeselectSelectedChild":
		if idx < 0 || int(idx) >= len(node.selection.selectedChildIndices) {
			return writeRequest{}, false
		}
		idx = node.selection.selectedChildIndices[idx]
		req.kind = writeDeselectChild
	case "DeselectChild":
		req.kind = writeDeselectChild
	default:
		req.kind = writeSelectChild
	}
	if idx < 0 || int(idx) >= len(node.children) {
		return writeRequest{}, false
	}
	child := win.nodes[node.children[idx]]
	if !canSubmitNodeWrite(child) || !isDirectSelectionMember(node.rawRole, child.rawRole, child.isHeaderRow) {
		return writeRequest{}, false
	}
	req.targetNodeID = child.id
	req.targetIncarnation = child.incarnation
	req.targetActionID = child.actionNodeID
	req.targetFP = child.fp
	return req, true
}
