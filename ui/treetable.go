package ui

import (
	"strconv"
	"strings"
)

// RoleTreeGrid identifies a multi-column hierarchical tree grid widget.
const RoleTreeGrid Role = "treegrid"

// TreeTableElement is a virtualized multi-column tree with a fixed header.
// Create it with TreeTable().
type TreeTableElement[T any] struct {
	base
	model               TreeModel[T]
	cols                []*TableColumn[T]
	treeColumnID        string
	indent              float32
	expanded            func(key string) bool
	onExpand            func(cx *Cx, key string, open bool)
	expandOnDoubleClick bool
	rowH                float32
	sorts               []TableSort
	onSort              func(cx *Cx, sorts []TableSort)
	disableMultiSort    bool
	allowUnsort         bool
	maxSortColumns      int
	onResize            func(cx *Cx, columnID string, width float32)
	reorderableColumns  bool
	columnOrder         []string
	onOrderChange       func(cx *Cx, ids []string)
	hiddenColumns       []string
	onVisibilityChange  func(cx *Cx, columnID string, visible bool)
	columnPins          map[string]ColumnPin
	onPinChange         func(cx *Cx, columnID string, pin ColumnPin)
	columnMenu          bool
	columnContextMenu   func(cx *Cx, columnID string) []MenuItem
	selected            string
	onSelect            func(cx *Cx, key string)
	selection           *Selection
	onSelChange         func(cx *Cx)
	onActivate          func(cx *Cx, key string)
	onCellClick         func(cx *Cx, key string, columnID string)
	onKeyDown           func(cx *Cx, e KeyEvent) bool
	onContext           func(cx *Cx, x, y float32)
	onRowMenu           func(cx *Cx, item T, x, y float32)
	rowMenu             func(cx *Cx, item T) []MenuItem
	typeahead           func(item T) string
}

func (*TreeTableElement[T]) isElement() {}

// TreeTable returns a virtualized multi-column tree over model: a fixed header
// row above a List with ID "rows", so visible rows are "<id>/rows/<key>" and
// cells are "<id>/rows/<key>/<column ID>". The tree column (the first non-nil
// column unless TreeColumn selects another) shows indentation and disclosure
// arrows, and defaults to non-movable and non-hideable unless explicitly
// overridden on the column.
//
// Keyboard navigation follows a rows-first model matching Tree: Right expands
// or moves to the first child, Left collapses or moves to the parent (mirrored
// in RTL), and * expands siblings. Alt+Left and Alt+Right scroll horizontally
// when columns overflow.
func TreeTable[T any](id string, model TreeModel[T], columns ...*TableColumn[T]) *TreeTableElement[T] {
	t := &TreeTableElement[T]{model: model, cols: columns, indent: treeIndent}
	t.id = id
	return t
}

// TreeColumn chooses which column ID renders hierarchy indentation and the
// disclosure arrow. Defaults to the first non-nil column.
func (t *TreeTableElement[T]) TreeColumn(columnID string) *TreeTableElement[T] {
	t.treeColumnID = columnID
	return t
}

// Indent sets the horizontal indentation per depth level in logical pixels
// (default 16).
func (t *TreeTableElement[T]) Indent(px float32) *TreeTableElement[T] {
	t.indent = max(px, 0)
	return t
}

// Expanded reports whether the item with key is expanded (default: none).
func (t *TreeTableElement[T]) Expanded(fn func(key string) bool) *TreeTableElement[T] {
	t.expanded = fn
	return t
}

// OnExpand runs fn to expand (open true) or collapse the item with key. The
// widget does not mutate expansion state itself.
func (t *TreeTableElement[T]) OnExpand(fn func(cx *Cx, key string, open bool)) *TreeTableElement[T] {
	t.onExpand = fn
	return t
}

// ExpandOnDoubleClick toggles branch rows on double click when expand is true
// (default false, matching Tree so double click triggers OnActivate). Leaf rows
// continue to trigger OnActivate.
func (t *TreeTableElement[T]) ExpandOnDoubleClick(expand bool) *TreeTableElement[T] {
	t.expandOnDoubleClick = expand
	return t
}

// RowHeight sets the row height (default: the theme's ControlHeight): the
// height of every row, or the minimum height when a column wraps.
func (t *TreeTableElement[T]) RowHeight(h float32) *TreeTableElement[T] {
	t.rowH = h
	return t
}

// Selected highlights the row with key ("": none).
func (t *TreeTableElement[T]) Selected(key string) *TreeTableElement[T] {
	t.selected = key
	return t
}

// OnSelect makes rows selectable one at a time, passing the selected row key.
func (t *TreeTableElement[T]) OnSelect(fn func(cx *Cx, key string)) *TreeTableElement[T] {
	t.onSelect = fn
	return t
}

// Selection makes rows selectable several at a time, as List.Selection.
func (t *TreeTableElement[T]) Selection(sel *Selection) *TreeTableElement[T] {
	t.selection = sel
	return t
}

// OnSelectionChange runs fn after the tree table changed its Selection.
func (t *TreeTableElement[T]) OnSelectionChange(fn func(cx *Cx)) *TreeTableElement[T] {
	t.onSelChange = fn
	return t
}

// OnActivate runs fn for Enter on the active row and double click (unless
// ExpandOnDoubleClick handles a branch row).
func (t *TreeTableElement[T]) OnActivate(fn func(cx *Cx, key string)) *TreeTableElement[T] {
	t.onActivate = fn
	return t
}

// OnCellClick makes body cells focusable (RoleGridCell) and calls fn on click,
// Enter or Space on a focused cell, or Agent activation. Press Escape on a
// focused cell to return focus to the rows container.
func (t *TreeTableElement[T]) OnCellClick(fn func(cx *Cx, key string, columnID string)) *TreeTableElement[T] {
	t.onCellClick = fn
	return t
}

// Typeahead sets the text typing matches visible rows against, instead of the
// first visible TextCol.
func (t *TreeTableElement[T]) Typeahead(fn func(item T) string) *TreeTableElement[T] {
	t.typeahead = fn
	return t
}

// RowContextMenu builds the context menu items for a row item.
func (t *TreeTableElement[T]) RowContextMenu(fn func(cx *Cx, item T) []MenuItem) *TreeTableElement[T] {
	t.rowMenu = fn
	return t
}

// OnRowContextMenu runs fn on a right click on a row's cells, with the row's
// item and window coordinates.
func (t *TreeTableElement[T]) OnRowContextMenu(fn func(cx *Cx, item T, x, y float32)) *TreeTableElement[T] {
	t.onRowMenu = fn
	return t
}

// OnContextMenu runs fn on a right click in the rows area outside any row menu.
func (t *TreeTableElement[T]) OnContextMenu(fn func(cx *Cx, x, y float32)) *TreeTableElement[T] {
	t.onContext = fn
	return t
}

// OnKeyDown handles keys while the rows have focus, before the built-in keys;
// return true to consume the key.
func (t *TreeTableElement[T]) OnKeyDown(fn func(cx *Cx, e KeyEvent) bool) *TreeTableElement[T] {
	t.onKeyDown = fn
	return t
}

// Label sets the semantic label.
func (t *TreeTableElement[T]) Label(label string) *TreeTableElement[T] {
	t.label, t.hasLabel = label, true
	return t
}

// Sort shows the ordered sort state by stable column ID.
func (t *TreeTableElement[T]) Sort(sorts ...TableSort) *TreeTableElement[T] {
	t.sorts = normalizeTableSorts(sorts)
	return t
}

// OnSort runs fn when the user activates a Sortable column header.
func (t *TreeTableElement[T]) OnSort(fn func(cx *Cx, sorts []TableSort)) *TreeTableElement[T] {
	t.onSort = fn
	return t
}

// MultiSort enables or disables Shift-activated secondary sorting (default true).
func (t *TreeTableElement[T]) MultiSort(enabled bool) *TreeTableElement[T] {
	t.disableMultiSort = !enabled
	return t
}

// AllowUnsort lets plain activation cycle a single sorted column through
// ascending, descending, and unsorted states (default false).
func (t *TreeTableElement[T]) AllowUnsort(allow bool) *TreeTableElement[T] {
	t.allowUnsort = allow
	return t
}

// MaxSortColumns caps the number of active sort columns when multi-sorting.
// Zero or negative values mean no limit.
func (t *TreeTableElement[T]) MaxSortColumns(n int) *TreeTableElement[T] {
	t.maxSortColumns = max(n, 0)
	return t
}

// OnColumnResize makes column widths controlled by stable column ID.
func (t *TreeTableElement[T]) OnColumnResize(fn func(cx *Cx, columnID string, width float32)) *TreeTableElement[T] {
	t.onResize = fn
	return t
}

// ReorderableColumns enables dragging movable column headers and pressing
// Alt+Left/Right (mirrored in RTL) on a focused header to reorder columns.
func (t *TreeTableElement[T]) ReorderableColumns(enabled bool) *TreeTableElement[T] {
	t.reorderableColumns = enabled
	return t
}

// ColumnOrder makes column order controlled by stable column ID.
func (t *TreeTableElement[T]) ColumnOrder(ids []string) *TreeTableElement[T] {
	t.columnOrder = ids
	return t
}

// OnColumnOrderChange runs when columns are reordered or reset through the
// column menu.
func (t *TreeTableElement[T]) OnColumnOrderChange(fn func(cx *Cx, ids []string)) *TreeTableElement[T] {
	t.onOrderChange = fn
	return t
}

// HiddenColumns makes column visibility controlled by stable column ID.
func (t *TreeTableElement[T]) HiddenColumns(ids []string) *TreeTableElement[T] {
	t.hiddenColumns = ids
	return t
}

// OnColumnVisibilityChange runs when a column's visibility changes or is reset
// through the column menu.
func (t *TreeTableElement[T]) OnColumnVisibilityChange(fn func(cx *Cx, columnID string, visible bool)) *TreeTableElement[T] {
	t.onVisibilityChange = fn
	return t
}

// ColumnPins makes column pinning controlled by stable column ID.
func (t *TreeTableElement[T]) ColumnPins(pins map[string]ColumnPin) *TreeTableElement[T] {
	t.columnPins = pins
	return t
}

// OnColumnPinChange runs when a column's pin state changes or is reset through
// the column menu.
func (t *TreeTableElement[T]) OnColumnPinChange(fn func(cx *Cx, columnID string, pin ColumnPin)) *TreeTableElement[T] {
	t.onPinChange = fn
	return t
}

// ColumnMenu enables the built-in column management context menu on headers.
func (t *TreeTableElement[T]) ColumnMenu(enabled bool) *TreeTableElement[T] {
	t.columnMenu = enabled
	return t
}

// ColumnContextMenu supplies custom menu items for a column header context menu.
func (t *TreeTableElement[T]) ColumnContextMenu(fn func(cx *Cx, columnID string) []MenuItem) *TreeTableElement[T] {
	t.columnContextMenu = fn
	return t
}

func resolveTreeColumnID[T any](cols []*TableColumn[T], requested string) string {
	first := ""
	for _, c := range cols {
		if c == nil {
			continue
		}
		if requested != "" && c.id == requested {
			return c.id
		}
		if first == "" {
			first = c.id
		}
	}
	return first
}

func applyTreeHeaderGridSemantics(header *DivElement) {
	header.attrs().grid = &gridSemantics{rowIndex: new(0)}
	for ci, child := range header.children {
		if h, ok := child.(*DivElement); ok {
			h.attrs().grid = &gridSemantics{rowIndex: new(0), columnIndex: new(ci)}
		}
	}
}

// lowerTable builds the TreeTable using the same three-layer scrolling column
// structure as Table so pinning, scrollbars, and style repaints inherit intact.
func (t *TreeTableElement[T]) lowerTable(b *builder, scope string) *DivElement {
	th := b.th
	id := joinID(scope, t.id)
	ts := &tableState{}
	if t.id != "" { // without an ID the build reports an error
		ts = tableStateFor(b, id)
	}
	rowsID := joinID(id, "rows")
	hint := 0
	if prev := b.w.presentedNode(rowsID); prev != nil && prev.list != nil && prev.list.tree != nil {
		hint = prev.list.n
	}
	rows, info, selected := flattenTree(t.model, t.expanded, t.selected, hint)
	treeSpecVal := &treeSpec{rows: info, gridRows: true, expandOnDoubleClick: t.expandOnDoubleClick}
	if onExpand := t.onExpand; onExpand != nil {
		treeSpecVal.expand = func(cx *Cx, i int, open bool) { onExpand(cx, rows[i].key, open) }
	}
	rowH := t.rowH
	if rowH <= 0 {
		rowH = th.ControlHeight * b.controlHeightScale(&t.style)
	}
	treeColID := resolveTreeColumnID(t.cols, t.treeColumnID)
	eng := tableColumnEngine[T]{
		tableID:            id,
		treeColumnID:       treeColID,
		cols:               t.cols,
		sorts:              t.sorts,
		onSort:             t.onSort,
		disableMultiSort:   t.disableMultiSort,
		allowUnsort:        t.allowUnsort,
		maxSortColumns:     t.maxSortColumns,
		onResize:           t.onResize,
		reorderableColumns: t.reorderableColumns,
		columnOrder:        t.columnOrder,
		onOrderChange:      t.onOrderChange,
		hiddenColumns:      t.hiddenColumns,
		onVisibilityChange: t.onVisibilityChange,
		columnPins:         t.columnPins,
		onPinChange:        t.onPinChange,
		columnMenu:         t.columnMenu,
		columnContextMenu:  t.columnContextMenu,
	}
	colLayout := eng.resolveColumns(b, ts)
	header := eng.buildHeaderRow(b, ts, colLayout, rowH)
	applyTreeHeaderGridSemantics(header)
	list := t.buildRowsList(th, id, rowsID, treeColID, rowH, rows, selected, treeSpecVal, colLayout)

	d := &DivElement{base: t.base}
	d.ref, list.ref = nil, t.ref
	if d.role == RoleNone {
		d.role = RoleTreeGrid
	}
	rootAttrs := d.attrs()
	rootAttrs.grid = &gridSemantics{
		rowCount:    new(1 + len(rows)),
		columnCount: new(len(header.children)),
	}
	if t.selection != nil {
		rootAttrs.multi = true
	}
	applyTableFocusStyle(b, d, t.st.focus, rowsID)
	def := &Style{}
	def.Column().OverflowXScroll().Background(th.Surface)
	d.defaults = def
	d.children = []Element{Div().Column().Grow(1).MinWidth(colLayout.minTotal).
		Child(header).Child(Divider()).Child(list)}
	return d
}

func (t *TreeTableElement[T]) buildRowsList(
	th *Theme, tableID, rowsID, treeColID string, rowH float32,
	rows []treeRow[T], selected int, treeSpecVal *treeSpec, colLayout tableColumnLayout[T],
) *ListElement[treeRow[T]] {
	flatModel := Slice(rows, func(r treeRow[T]) string { return r.key })
	cols, sizes, wrap := colLayout.cols, colLayout.sizes, colLayout.wrap
	colPins, hasPins := colLayout.pins, colLayout.hasPins
	indent := t.indent
	focusesRow := t.onCellClick == nil && (t.selection != nil || t.onSelect != nil || t.onActivate != nil)
	var cellActivate func(*Cx, int)
	if t.onActivate != nil {
		onActivate := t.onActivate
		cellActivate = func(cx *Cx, i int) { onActivate(cx, rows[i].key) }
	}
	var onRowMenu func(*Cx, T, int, float32, float32)
	if t.onRowMenu != nil {
		cb := t.onRowMenu
		onRowMenu = func(cx *Cx, item T, _ int, x, y float32) { cb(cx, item, x, y) }
	}
	var rowMenu func(*Cx, T, int) []MenuItem
	if t.rowMenu != nil {
		cb := t.rowMenu
		rowMenu = func(cx *Cx, item T, _ int) []MenuItem { return cb(cx, item) }
	}
	list := List("rows", flatModel, func(cx *Cx, row treeRow[T], i int) Element {
		meta := treeSpecVal.rows[i]
		r := Div().Row().Grow(1)
		if wrap {
			r.MinHeight(rowH)
		}
		visCol := 0
		for ci, c := range cols {
			if c == nil {
				continue
			}
			var pin ColumnPin
			if hasPins {
				pin = colPins[c.id]
			}
			var prefix *treeCellPrefix
			if c.id == treeColID {
				prefix = &treeCellPrefix{
					level:    meta.level,
					indent:   indent,
					branch:   meta.branch,
					open:     meta.open,
					onExpand: treeSpecVal.expand,
				}
			}
			cell := buildTableRowCell(cx, th, rowsID, flatModel, c, pin, sizes[ci], row.item, i, tableCellOptions[T]{
				role:                RoleGridCell,
				columnIndex:         visCol,
				explicitGrid:        true,
				rowKey:              row.key,
				focusesRow:          focusesRow,
				onClickKey:          t.onCellClick,
				onActivate:          cellActivate,
				onRowMenu:           onRowMenu,
				rowMenu:             rowMenu,
				treePrefix:          prefix,
				expandOnDoubleClick: t.expandOnDoubleClick,
				isBranch:            meta.branch,
				isOpen:              meta.open,
				treeExpand:          treeSpecVal.expand,
			})
			r.Child(cell)
			visCol++
		}
		return r
	}).Grow(1).Selected(selected)
	list.tableRows = true
	list.tree = treeSpecVal
	if wrap {
		list.EstimatedRowHeight(rowH)
		list.layoutKey = colLayout.widthKey + "|tree:" + treeColID + ":" + strconv.FormatFloat(float64(indent), 'g', -1, 32)
	} else {
		list.RowHeight(rowH)
	}
	t.wireListInteractions(list, tableID, rowsID, rows, cols)
	return list
}

func (t *TreeTableElement[T]) wireListInteractions(list *ListElement[treeRow[T]], tableID, rowsID string, rows []treeRow[T], cols []*TableColumn[T]) {
	if t.onSelect != nil || t.selection != nil {
		if t.selection != nil {
			list.Selection(t.selection).OnSelectionChange(t.onSelChange)
		} else if onSelect := t.onSelect; onSelect != nil {
			list.OnSelect(func(cx *Cx, i int) { onSelect(cx, rows[i].key) })
		}
		if typeahead := t.typeahead; typeahead != nil {
			list.Typeahead(func(r treeRow[T]) string { return typeahead(r.item) })
		} else {
			for _, c := range cols {
				if c != nil && c.text != nil {
					textFn := c.text
					list.Typeahead(func(r treeRow[T]) string { return textFn(r.item) })
					break
				}
			}
		}
	}
	if onActivate := t.onActivate; onActivate != nil {
		list.OnActivate(func(cx *Cx, i int) { onActivate(cx, rows[i].key) })
	}
	if t.onExpand != nil {
		list.focusable = true
	}
	if t.onContext != nil {
		list.OnContextMenu(t.onContext)
	}
	appKeys := t.onKeyDown
	hasCellClick := t.onCellClick != nil
	list.OnKeyDown(func(cx *Cx, e KeyEvent) bool {
		if appKeys != nil && appKeys(cx, e) {
			return true
		}
		if hasCellClick && handleTreeTableCellKey(cx, rowsID, e) {
			return true
		}
		if e.Mods == ModAlt && (e.Key == KeyLeft || e.Key == KeyRight) {
			dx := float32(40)
			if e.Key == KeyLeft {
				dx = -dx
			}
			return scrollTableHorizontally(cx, tableID, dx)
		}
		return false
	})
}

func handleTreeTableCellKey(cx *Cx, rowsID string, e KeyEvent) bool {
	if e.Mods != 0 || (e.Key != KeyEnter && e.Key != KeyEscape) {
		return false
	}
	n := cx.w.presented.byID.get(cx.w.focus)
	if n == nil || n.role != RoleGridCell || !n.selectRow || n.disabled || !strings.HasPrefix(n.id, rowsID+"/") {
		return false
	}
	if e.Key == KeyEscape {
		cx.Focus(rowsID)
		return true
	}
	_ = cx.w.activate(n)
	return true
}

func applyTreeRowSemantics(row *DivElement, a *semAttrs, t *treeSpec, i int) {
	r := t.rows[i]
	a.level = r.level
	if t.gridRows {
		a.hasSetIndex, a.setIndex = true, r.setIndex
		a.hasSetCount, a.setCount = true, r.setCount
		a.grid = &gridSemantics{rowIndex: new(i + 1)}
	} else {
		row.role = RoleTreeItem
	}
	if r.branch {
		row.Expanded(r.open)
		a.expandable = t.expand != nil
	}
}

func attachListRowDoubleClick(row *DivElement, spec *listSpec, key string, i int) {
	if t := spec.tree; t != nil && t.expandOnDoubleClick && t.expand != nil && t.rows[i].branch {
		row.OnDoubleClick(func(cx *Cx) {
			s := spec.liveInput()
			at := s.indexOf(key, i)
			if at < 0 || s.isHeaderRow(at) || s.tree == nil || at >= len(s.tree.rows) || !s.tree.rows[at].branch {
				return
			}
			s.tree.expand(cx, at, !s.tree.rows[at].open)
		})
		return
	}
	if spec.activate == nil {
		return
	}
	row.OnDoubleClick(func(cx *Cx) {
		s := spec.liveInput()
		if at := s.indexOf(key, i); at >= 0 && !s.isHeaderRow(at) {
			s.activate(cx, at)
		}
	})
}
