package ui

import (
	"strings"
)

// Table roles. A table's header row and body rows have RoleRow; each
// column header holds a RoleSeparator, its resize handle (pointer only).
// RoleSeparator is also the role of a Split's divider, whose value is the
// first pane's size in logical pixels (Agents set it with set_value), as well
// as a static thematic break via Divider().Role(RoleSeparator) (non-focusable,
// with no range values or adjustment actions).
const (
	RoleTable        Role = "table"
	RoleCell         Role = "cell"
	RoleColumnHeader Role = "columnheader"
	RoleSeparator    Role = "separator"
)

// ColumnPin selects whether a table column stays pinned to an edge while the
// remaining columns scroll horizontally.
type ColumnPin uint8

const (
	ColumnPinNone  ColumnPin = iota
	ColumnPinStart           // left in LTR, right in RTL
	ColumnPinEnd             // right in LTR, left in RTL
)

// TableSort identifies a sorted column by its stable column ID and direction.
type TableSort struct {
	ColumnID   string
	Descending bool
}

const (
	columnLockDefault uint8 = iota
	columnLockFalse
	columnLockTrue
)

func columnLockValue(v bool) uint8 {
	if v {
		return columnLockTrue
	}
	return columnLockFalse
}

// TableColumn describes one table column. Create it with Col or TextCol.
type TableColumn[T any] struct {
	id, title     string
	cell          func(cx *Cx, item T, index int) Element
	text          func(item T) string
	width         float32 // fixed width (flex == 0)
	flex          float32 // share of the free width (> 0: flexible)
	minW          float32
	align         Align
	pin           ColumnPin
	sortable      bool
	wrap          bool
	movableState  uint8
	hideableState uint8
	maxLines      int
}

func columnIsMovable[T any](c *TableColumn[T], treeColID string) bool {
	if c == nil {
		return false
	}
	if c.movableState != columnLockDefault {
		return c.movableState == columnLockTrue
	}
	return treeColID == "" || c.id != treeColID
}

func columnIsHideable[T any](c *TableColumn[T], treeColID string) bool {
	if c == nil {
		return false
	}
	if c.hideableState != columnLockDefault {
		return c.hideableState == columnLockTrue
	}
	return treeColID == "" || c.id != treeColID
}

// Col returns a column whose cells are built by cell. id names the header
// cell and the cell in every row (unique among the table's columns, no
// "/"). The column is flexible (Flex(1)) unless given a Width.
func Col[T any](id, title string, cell func(cx *Cx, item T, index int) Element) *TableColumn[T] {
	return &TableColumn[T]{id: id, title: title, cell: cell, flex: 1, minW: 40}
}

// TextCol returns a column showing text(item) as a single truncated line.
func TextCol[T any](id, title string, text func(item T) string) *TableColumn[T] {
	return &TableColumn[T]{id: id, title: title, text: text, flex: 1, minW: 40}
}

// Width makes the column a fixed number of logical pixels wide.
func (c *TableColumn[T]) Width(w float32) *TableColumn[T] { c.width, c.flex = w, 0; return c }

// Flex makes the column flexible: flexible columns share the width left
// by the fixed columns in proportion to grow, but are never narrower than
// MinWidth.
func (c *TableColumn[T]) Flex(grow float32) *TableColumn[T] { c.flex = grow; return c }

// MinWidth sets the narrowest width for a flexible column and for resizing
// (default 40).
func (c *TableColumn[T]) MinWidth(w float32) *TableColumn[T] { c.minW = w; return c }

// Align aligns the header and cell content: Start (default), Center or End
// (numbers).
func (c *TableColumn[T]) Align(a Align) *TableColumn[T] { c.align = a; return c }

// Wrap lets the column's cells be taller than the row height: TextCol
// text wraps to the column width, splitting a word at grapheme boundaries
// if it is too wide. A limit of maxLines ends truncated text with an ellipsis
// (0: no limit). Col cells take the height of their content.
// When any column wraps, each row is as tall as its tallest cell and at
// least RowHeight. Rows are measured when they are built (as with
// List.EstimatedRowHeight) and again when a column is resized; the first
// visible row stays in place, also when wrapping is turned off.
func (c *TableColumn[T]) Wrap(maxLines int) *TableColumn[T] {
	c.wrap, c.maxLines = true, max(maxLines, 0)
	return c
}

// Sortable lets the user click the header to sort by this column (see
// TableElement.OnSort).
func (c *TableColumn[T]) Sortable() *TableColumn[T] { c.sortable = true; return c }

// Movable controls whether the column may be reordered by drag or keyboard
// (default true).
func (c *TableColumn[T]) Movable(movable bool) *TableColumn[T] {
	c.movableState = columnLockValue(movable)
	return c
}

// Pin sets the column's default pinned edge (ColumnPinNone, ColumnPinStart,
// or ColumnPinEnd). Pinned columns stay visible at their edge while middle
// columns scroll horizontally, unless the viewport is too narrow.
func (c *TableColumn[T]) Pin(pin ColumnPin) *TableColumn[T] {
	c.pin = normalizeColumnPin(pin)
	return c
}

// Hideable controls whether the column may be hidden through HiddenColumns or
// the built-in column menu (default true).
func (c *TableColumn[T]) Hideable(hideable bool) *TableColumn[T] {
	c.hideableState = columnLockValue(hideable)
	return c
}

// TableElement is a virtualized table with a fixed header. Create it with
// Table().
type TableElement[T any] struct {
	base
	model              ListModel[T]
	cols               []*TableColumn[T]
	rowH               float32
	sorts              []TableSort
	onSort             func(cx *Cx, sorts []TableSort)
	disableMultiSort   bool
	allowUnsort        bool
	maxSortColumns     int
	onResize           func(cx *Cx, columnID string, width float32)
	reorderableColumns bool
	columnOrder        []string
	onOrderChange      func(cx *Cx, ids []string)
	hiddenColumns      []string
	onVisibilityChange func(cx *Cx, columnID string, visible bool)
	columnPins         map[string]ColumnPin
	onPinChange        func(cx *Cx, columnID string, pin ColumnPin)
	columnMenu         bool
	columnContextMenu  func(cx *Cx, columnID string) []MenuItem
	selected           int
	onSelect           func(cx *Cx, index int)
	selection          *Selection
	onSelChange        func(cx *Cx)
	onActivate         func(cx *Cx, index int)
	onCellClick        func(cx *Cx, row int, columnID string)
	onKeyDown          func(cx *Cx, e KeyEvent) bool
	onContext          func(cx *Cx, x, y float32)
	onRowMenu          func(cx *Cx, item T, index int, x, y float32)
	rowMenu            func(cx *Cx, item T, index int) []MenuItem
	typeahead          func(item T) string
}

func (*TableElement[T]) isElement() {}

// Table returns a table of model's items: a header row that stays visible
// and virtualized body rows (a List with ID "rows" inside the table, so the
// rows of table "t" are "t/rows/<key>" and a cell is
// "t/rows/<key>/<column ID>"). When the columns are wider than the table,
// header and rows scroll horizontally together. Give the table a height
// (Grow or Height) like a List. Nil columns are skipped.
//
// Selection, activation and keys work exactly like List; focus and scroll
// the rows with their ID, for example cx.ScrollToIndex("t/rows", i, ScrollOptions{}).
func Table[T any](id string, model ListModel[T], columns ...*TableColumn[T]) *TableElement[T] {
	t := &TableElement[T]{model: model, cols: columns, selected: -1}
	t.id = id
	return t
}

// RowHeight sets the row height (default: the theme's ControlHeight): the
// height of every row, or the least height when a column wraps.
func (t *TableElement[T]) RowHeight(h float32) *TableElement[T] { t.rowH = h; return t }

// Sort shows the ordered sort state by stable column ID. The table never sorts
// data itself: sort the model in OnSort and pass the updated state back.
func (t *TableElement[T]) Sort(sorts ...TableSort) *TableElement[T] {
	t.sorts = normalizeTableSorts(sorts)
	return t
}

// OnSort runs fn when the user (or an Agent, with interact) activates a
// Sortable column's header. Plain activation toggles a single primary sort
// (ascending then descending, or clearing when AllowUnsort is true); Shift+Click
// (or Shift+Enter/Space) appends, flips, or removes a secondary sort when
// MultiSort is enabled.
func (t *TableElement[T]) OnSort(fn func(cx *Cx, sorts []TableSort)) *TableElement[T] {
	t.onSort = fn
	return t
}

// MultiSort enables or disables Shift+Click / Shift+Enter / Shift+Space
// secondary sorting (default true).
func (t *TableElement[T]) MultiSort(enabled bool) *TableElement[T] {
	t.disableMultiSort = !enabled
	return t
}

// AllowUnsort lets plain activation cycle a single sorted column through
// ascending, descending, and unsorted states (default false).
func (t *TableElement[T]) AllowUnsort(allow bool) *TableElement[T] {
	t.allowUnsort = allow
	return t
}

// MaxSortColumns caps the number of active sort columns when multi-sorting.
// Zero or negative values mean no limit.
func (t *TableElement[T]) MaxSortColumns(n int) *TableElement[T] {
	t.maxSortColumns = max(n, 0)
	return t
}

// OnColumnResize makes column widths controlled: dragging a header
// separator (or pressing mod+Left/Right on a focused header) calls fn with the
// column ID and new width (at least the column's MinWidth), and the
// application sets it with Column.Width. Without it the table keeps resized
// widths itself, by table ID.
func (t *TableElement[T]) OnColumnResize(fn func(cx *Cx, columnID string, width float32)) *TableElement[T] {
	t.onResize = fn
	return t
}

// ReorderableColumns enables dragging movable column headers and pressing
// Alt+Left/Right (mirrored in RTL) to reorder columns.
func (t *TableElement[T]) ReorderableColumns(enabled bool) *TableElement[T] {
	t.reorderableColumns = enabled
	return t
}

// ColumnOrder makes column order controlled by stable column ID. Unknown IDs
// are ignored and newly introduced columns are appended in declaration order.
func (t *TableElement[T]) ColumnOrder(ids []string) *TableElement[T] {
	t.columnOrder = ids
	return t
}

// OnColumnOrderChange runs when columns are reordered or reset through the
// column menu.
func (t *TableElement[T]) OnColumnOrderChange(fn func(cx *Cx, ids []string)) *TableElement[T] {
	t.onOrderChange = fn
	return t
}

// HiddenColumns makes column visibility controlled by stable column ID.
// Columns marked Hideable(false) remain visible, and at least one column is
// always kept visible.
func (t *TableElement[T]) HiddenColumns(ids []string) *TableElement[T] {
	t.hiddenColumns = ids
	return t
}

// OnColumnVisibilityChange runs when a column's visibility changes or is reset
// through the column menu.
func (t *TableElement[T]) OnColumnVisibilityChange(fn func(cx *Cx, columnID string, visible bool)) *TableElement[T] {
	t.onVisibilityChange = fn
	return t
}

// ColumnPins makes column pinning controlled by stable column ID. Entries in
// pins override each column's default Pin value (including ColumnPinNone to
// unpin a column); omitted columns keep their declared Pin.
func (t *TableElement[T]) ColumnPins(pins map[string]ColumnPin) *TableElement[T] {
	t.columnPins = pins
	return t
}

// OnColumnPinChange runs when a column's pin state changes or is reset through
// the column menu.
func (t *TableElement[T]) OnColumnPinChange(fn func(cx *Cx, columnID string, pin ColumnPin)) *TableElement[T] {
	t.onPinChange = fn
	return t
}

// ColumnMenu enables the built-in column management context menu on headers
// (right-click, Shift-F10, or Menu key; default false).
func (t *TableElement[T]) ColumnMenu(enabled bool) *TableElement[T] {
	t.columnMenu = enabled
	return t
}

// ColumnContextMenu supplies custom menu items for a column header's context
// menu. When ColumnMenu is also enabled, custom items are appended after a
// separator.
func (t *TableElement[T]) ColumnContextMenu(fn func(cx *Cx, columnID string) []MenuItem) *TableElement[T] {
	t.columnContextMenu = fn
	return t
}

// Selected highlights row index (-1: none), as List.Selected.
func (t *TableElement[T]) Selected(index int) *TableElement[T] { t.selected = index; return t }

// OnSelect makes rows selectable, as List.OnSelect. Typing then selects
// the next row whose first TextCol starts with the letters typed
// (List.Typeahead); see Typeahead.
func (t *TableElement[T]) OnSelect(fn func(cx *Cx, index int)) *TableElement[T] {
	t.onSelect = fn
	return t
}

// Selection makes rows selectable several at a time, as List.Selection;
// typing then moves as with OnSelect.
func (t *TableElement[T]) Selection(sel *Selection) *TableElement[T] { t.selection = sel; return t }

// OnSelectionChange runs fn after the table changed its Selection.
func (t *TableElement[T]) OnSelectionChange(fn func(cx *Cx)) *TableElement[T] {
	t.onSelChange = fn
	return t
}

// Typeahead sets the text typing matches rows against (List.Typeahead),
// instead of the first TextCol.
func (t *TableElement[T]) Typeahead(fn func(item T) string) *TableElement[T] {
	t.typeahead = fn
	return t
}

// OnActivate runs fn for Enter on the row the keyboard is on and for a
// double click on any row, as List.OnActivate.
func (t *TableElement[T]) OnActivate(fn func(cx *Cx, index int)) *TableElement[T] {
	t.onActivate = fn
	return t
}

// OnCellClick makes body cells focusable and calls fn on a click, Enter
// or Space on the focused cell, or Agent activation (Interact). Row is the
// zero-based index into the current model and columnID is the column's stable ID.
// A cell click also selects its row when OnSelect is set.
func (t *TableElement[T]) OnCellClick(fn func(cx *Cx, row int, columnID string)) *TableElement[T] {
	t.onCellClick = fn
	return t
}

// OnKeyDown handles keys while the rows have focus, before the built-in
// keys (selection; Left/Right scroll horizontally); return true to consume
// the key.
func (t *TableElement[T]) OnKeyDown(fn func(cx *Cx, e KeyEvent) bool) *TableElement[T] {
	t.onKeyDown = fn
	return t
}

// OnContextMenu runs fn on a right click in the rows area outside any row
// menu, as List.OnContextMenu.
func (t *TableElement[T]) OnContextMenu(fn func(cx *Cx, x, y float32)) *TableElement[T] {
	t.onContext = fn
	return t
}

// OnRowContextMenu runs fn on a right click on a row's cells, with the
// row's item and index and the window position. Shift-F10 / Menu opens the
// selected row's menu, and Agents can use context_menu on any cell.
func (t *TableElement[T]) OnRowContextMenu(fn func(cx *Cx, item T, index int, x, y float32)) *TableElement[T] {
	t.onRowMenu = fn
	return t
}

// Label sets the semantic label.
func (t *TableElement[T]) Label(label string) *TableElement[T] {
	t.label, t.hasLabel = label, true
	return t
}

// tableState is the per-table element state.
type tableState struct {
	widths map[string]float32 // resized column widths by column ID (uncontrolled)
	drag   tableResize
	order  []string             // uncontrolled column order by column ID
	hidden map[string]bool      // uncontrolled hidden column IDs (from column menu)
	pins   map[string]ColumnPin // uncontrolled pin overrides by column ID (from column menu)
}

type tableResize struct {
	token          gestureToken
	column, handle string
	start, preview float32
}

// tableLowerable is implemented by TableElement[T] for any T.
type tableLowerable interface {
	lowerTable(b *builder, scope string) *DivElement
}

// lowerTable builds the table as a horizontally scrolling column holding
// the header row and a List of rows; both lay out their cells with the
// same widths, so they line up and scroll together.
func (t *TableElement[T]) lowerTable(b *builder, scope string) *DivElement {
	th := b.th
	id := joinID(scope, t.id)
	ts := &tableState{}
	if t.id != "" { // without an ID the build reports an error
		ts = tableStateFor(b, id)
	}
	rowH := t.rowH
	if rowH <= 0 {
		rowH = th.ControlHeight * b.controlHeightScale(&t.style)
	}
	eng := tableColumnEngine[T]{
		tableID:            id,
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
	sizes, minTotal, wrap := colLayout.sizes, colLayout.minTotal, colLayout.wrap
	header := eng.buildHeaderRow(b, ts, colLayout, rowH)

	rowsID := joinID(id, "rows")
	cols, onRowMenu, rowMenu, tModel := colLayout.cols, t.onRowMenu, t.rowMenu, t.model
	colPins := colLayout.pins
	hasPins := colLayout.hasPins
	focusesRow := t.onCellClick == nil && (t.selection != nil || t.onSelect != nil || t.onActivate != nil)
	list := List("rows", tModel, func(cx *Cx, item T, i int) Element {
		rowKey := ""
		if t.onCellClick != nil && tModel != nil {
			rowKey = tModel.Key(i)
		}
		r := Div().Row().Grow(1)
		if wrap {
			r.MinHeight(rowH)
		}
		for ci, c := range cols {
			if c == nil {
				continue
			}
			var pin ColumnPin
			if hasPins {
				pin = colPins[c.id]
			}
			cell := buildTableRowCell(cx, th, rowsID, tModel, c, pin, sizes[ci], item, i, rowKey, focusesRow, t.onCellClick, t.onActivate, onRowMenu, rowMenu)
			r.Child(cell)
		}
		return r
	}).Grow(1).Selected(t.selected)
	list.tableRows = true
	if wrap {
		list.EstimatedRowHeight(rowH)
		list.layoutKey = colLayout.widthKey
	} else {
		list.RowHeight(rowH)
	}
	if t.onSelect != nil || t.selection != nil {
		if t.selection != nil {
			list.Selection(t.selection).OnSelectionChange(t.onSelChange)
		} else {
			list.OnSelect(t.onSelect)
		}
		list.Typeahead(t.typeahead)
		for _, c := range cols {
			if list.typeahead != nil {
				break
			}
			if c != nil {
				list.typeahead = c.text
			}
		}
	}
	if t.onActivate != nil {
		list.OnActivate(t.onActivate)
	}
	if t.onContext != nil {
		list.OnContextMenu(t.onContext)
	}
	appKeys := t.onKeyDown
	list.OnKeyDown(func(cx *Cx, e KeyEvent) bool {
		if appKeys != nil && appKeys(cx, e) {
			return true
		}
		// List handles Enter on the selected row before the generic
		// focused-element activation. Give a focused cell precedence.
		if t.onCellClick != nil && (t.onSelect != nil || t.selection != nil) && t.onActivate != nil && e.Mods == 0 && e.Key == "enter" {
			if n := cx.w.presented.byID.get(cx.w.focus); n != nil && n.role == RoleCell && n.selectRow && !n.disabled &&
				strings.HasPrefix(n.id, rowsID+"/") {
				cx.w.activate(n)
				return true
			}
		}
		if e.Mods != 0 || (e.Key != "left" && e.Key != "right") {
			return false
		}
		n := cx.w.presented.byID.get(id)
		if n == nil || n.scrollMax.X <= n.scrollMin.X {
			return false
		}
		st := cx.w.state(id)
		cx.w.interruptScroll(n, st)
		dx := float32(40)
		if e.Key == "left" {
			dx = -dx
		}
		st.setScrollX(clampf(st.scroll.X+dx, n.scrollMin.X, n.scrollMax.X))
		cx.w.markDirty()
		return true
	})

	d := &DivElement{base: t.base}
	// A Ref names the rows List: it takes the focus and ScrollToIndex.
	d.ref, list.ref = nil, t.ref
	if d.role == RoleNone {
		d.role = RoleTable
	}
	// FocusStyle applies while the rows (or anything in them) have focus.
	d.st.focus = nil
	if f := b.w.focus; f == rowsID || strings.HasPrefix(f, rowsID+"/") {
		for _, fn := range t.st.focus {
			if fn != nil {
				d.style = verifyPureValue(b.w, "table focus style:"+rowsID, func() Style {
					s := d.style
					fn(&s)
					return s
				})
			}
		}
	}
	def := &Style{}
	def.Column().OverflowXScroll().Background(th.Surface)
	d.defaults = def
	d.children = []Element{Div().Column().Grow(1).MinWidth(minTotal).
		Child(header).Child(Divider()).Child(list)}
	return d
}
