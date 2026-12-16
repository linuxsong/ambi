package ui

import (
	"strconv"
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

// TableColumn describes one table column. Create it with Col or TextCol.
type TableColumn[T any] struct {
	id, title string
	cell      func(cx *Cx, item T, index int) Element
	text      func(item T) string
	width     float32 // fixed width (flex == 0)
	flex      float32 // share of the free width (> 0: flexible)
	minW      float32
	align     Align
	sortable  bool
	wrap      bool
	maxLines  int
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

// TableElement is a virtualized table with a fixed header. Create it with
// Table().
type TableElement[T any] struct {
	base
	model       ListModel[T]
	cols        []*TableColumn[T]
	rowH        float32
	sortCol     int
	sortDesc    bool
	onSort      func(cx *Cx, column int, descending bool)
	onResize    func(cx *Cx, column int, width float32)
	selected    int
	onSelect    func(cx *Cx, index int)
	selection   *Selection
	onSelChange func(cx *Cx)
	onActivate  func(cx *Cx, index int)
	onCellClick func(cx *Cx, row, column int)
	onKeyDown   func(cx *Cx, e KeyEvent) bool
	onContext   func(cx *Cx, x, y float32)
	onRowMenu   func(cx *Cx, item T, index int, x, y float32)
	rowMenu     func(cx *Cx, item T, index int) []MenuItem
	typeahead   func(item T) string
}

func (*TableElement[T]) isElement() {}

// Table returns a table of model's items: a header row that stays visible
// and virtualized body rows (a List with ID "rows" inside the table, so the
// rows of table "t" are "t/rows/<key>" and a cell is
// "t/rows/<key>/<column ID>"). When the columns are wider than the table,
// header and rows scroll horizontally together. Give the table a height
// (Grow or Height) like a List. Nil columns are skipped without changing
// the indices of the other columns.
//
// Selection, activation and keys work exactly like List; focus and scroll
// the rows with their ID, for example cx.ScrollToIndex("t/rows", i, ScrollOptions{}).
func Table[T any](id string, model ListModel[T], columns ...*TableColumn[T]) *TableElement[T] {
	return &TableElement[T]{base: base{id: id}, model: model, cols: columns, sortCol: -1, selected: -1}
}

// RowHeight sets the row height (default: the theme's ControlHeight): the
// height of every row, or the least height when a column wraps.
func (t *TableElement[T]) RowHeight(h float32) *TableElement[T] { t.rowH = h; return t }

// Sort shows column (an index into the columns; -1: none) as the sort
// column, ascending or descending. The table never sorts: sort the model
// in OnSort.
func (t *TableElement[T]) Sort(column int, descending bool) *TableElement[T] {
	t.sortCol, t.sortDesc = column, descending
	return t
}

// OnSort runs fn when the user (or an Agent, with interact) activates a
// Sortable column's header: the sort column toggles its direction, another
// column sorts ascending. Sort the data and pass the new state to Sort.
func (t *TableElement[T]) OnSort(fn func(cx *Cx, column int, descending bool)) *TableElement[T] {
	t.onSort = fn
	return t
}

// OnColumnResize makes column widths controlled: dragging a header
// separator calls fn with the new width (at least the column's MinWidth)
// and the application sets it with Column.Width. Without it the table
// keeps resized widths itself, by table ID.
func (t *TableElement[T]) OnColumnResize(fn func(cx *Cx, column int, width float32)) *TableElement[T] {
	t.onResize = fn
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
// or Space on the focused cell, or Agent activation (Interact). Row and
// column are zero-based indices into the current model and columns.
// A cell click also selects its row when OnSelect is set.
func (t *TableElement[T]) OnCellClick(fn func(cx *Cx, row, column int)) *TableElement[T] {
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
	ts := &tableState{widths: map[string]float32{}}
	if t.id != "" { // without an ID the build reports an error
		// Table dispatch disables reuse before consuming the internal column widths.
		st := b.w.state(id)
		if st.table == nil {
			st.table = ts
		}
		ts = st.table
	}
	rowH := t.rowH
	if rowH <= 0 {
		rowH = th.ControlHeight * b.controlHeightScale(&t.style)
	}

	// Column sizes, shared by header and row cells.
	// With wrapping columns, widthKey identifies the column widths (with
	// the table width): the rows are measured again when it changes.
	sizes := make([]func(*DivElement), len(t.cols))
	minTotal := float32(0)
	wrap := false
	var widthKey []byte
	for i, c := range t.cols {
		if c == nil {
			continue
		}
		w, flex, minW := c.width, c.flex, max(c.minW, 0)
		if t.onResize == nil {
			r, ok := ts.widths[c.id]
			// Capture can be released without a DragEnd. Only preview a
			// pending width while the same handle still owns the pointer.
			if d := ts.drag; d.column == c.id && d.handle != "" &&
				((d.token != 0 && b.w.interact.activeTokenFor(d.handle) == d.token) ||
					(d.token == 0 && b.w.interact.isCapturedID(d.handle))) {
				r, ok = d.preview, true
			}
			if ok {
				w, flex = r, 0
			}
		}
		wrap = wrap || c.wrap
		if flex > 0 {
			sizes[i] = func(d *DivElement) { d.Grow(flex).Basis(0).Shrink(0).MinWidth(minW) }
			minTotal += minW
			widthKey = strconv.AppendFloat(append(widthKey, 'f'), float64(flex), 'g', -1, 32)
			widthKey = strconv.AppendFloat(append(widthKey, '/'), float64(minW), 'g', -1, 32)
		} else {
			w = max(w, minW)
			sizes[i] = func(d *DivElement) { d.Width(w).Shrink(0) }
			minTotal += w
			widthKey = strconv.AppendFloat(append(widthKey, 'w'), float64(w), 'g', -1, 32)
		}
	}

	header := Div().ID("header").Role(RoleRow).Row().Height(rowH).Shrink(0).Background(th.Surface).
		TextColor(th.TextMuted).TextRole(TextRoleCaption).Bold()
	for i, c := range t.cols {
		if c != nil {
			header.Child(t.headerCell(b, id, i, c, ts, sizes[i]))
		}
	}

	rowsID := joinID(id, "rows")
	cols, onRowMenu, rowMenu, tModel := t.cols, t.onRowMenu, t.rowMenu, t.model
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
			cell := Div().ID(c.id).Role(RoleCell).Row().AlignItems(Center).PaddingX(8).JustifyContent(c.align)
			sizes[ci](cell)
			cell.focusesRow = focusesRow
			if onClick := t.onCellClick; onClick != nil {
				cell.selectRow = true
				cell.Focusable().Cursor(CursorPointer).
					HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
					FocusStyle(func(s *Style) { s.Border(1, th.Accent) }).
					OnClick(func(cx *Cx) {
						s, cur := resolveTableRow(cx, rowsID, tModel, rowKey, i)
						if cur < 0 {
							return
						}
						if s != nil && s.selectable {
							s.click(cx, cur)
							_, cur = resolveTableRow(cx, rowsID, tModel, rowKey, cur)
							if cur < 0 {
								return
							}
						}
						onClick(cx, cur, ci)
					})
				if onActivate := t.onActivate; onActivate != nil {
					cell.OnDoubleClick(func(cx *Cx) {
						if _, cur := resolveTableRow(cx, rowsID, tModel, rowKey, i); cur >= 0 {
							onActivate(cx, cur)
						}
					})
				}
			}
			if onRowMenu != nil {
				cell.OnContextMenu(func(cx *Cx, x, y float32) { onRowMenu(cx, item, i, x, y) })
			}
			if rowMenu != nil {
				cell.ContextMenu(func(cx *Cx) []MenuItem { return rowMenu(cx, item, i) })
			}
			if c.cell != nil {
				cell.Child(c.cell(cx, item, i))
			} else if c.text != nil {
				text := Text(c.text(item)).Grow(1).MinWidth(0).TextAlign(c.align)
				if !c.wrap {
					text.Truncate()
				} else {
					text.OverflowWrap(OverflowWrapAnywhere)
					cell.PaddingY(4).OverflowHidden()
					if c.maxLines > 0 {
						text.MaxLines(c.maxLines)
					}
				}
				cell.Child(text)
			}
			r.Child(cell)
		}
		return r
	}).Grow(1).Selected(t.selected)
	list.tableRows = true
	if wrap {
		list.EstimatedRowHeight(rowH)
		list.layoutKey = string(widthKey)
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
		for _, c := range t.cols {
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

func (t *TableElement[T]) headerCell(b *builder, tableID string, i int, c *TableColumn[T], ts *tableState, size func(*DivElement)) *DivElement {
	th := b.th
	h := Div().ID(c.id).Role(RoleColumnHeader).Label(c.title).Row().AlignItems(Center).Gap(4).PaddingX(8).
		JustifyContent(c.align).
		Child(Text(c.title).Truncate().MinWidth(0))
	size(h)
	if t.sortCol == i {
		icon, dir := IconChevronUp, semanticSortAscending
		if t.sortDesc {
			icon, dir = IconChevronDown, semanticSortDescending
		}
		h.attrs().sortDir = dir
		h.Child(Icon(icon).FontSize(11).Shrink(0))
	}
	if c.sortable && t.onSort != nil {
		onSort, desc := t.onSort, t.sortCol == i && !t.sortDesc
		// Sorting changes no data: Agents may do it with interact.
		h.selectRow = true
		h.Cursor(CursorPointer).HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) { onSort(cx, i, desc) })
	}
	handleID := joinID(tableID, "header/"+c.id+"/resize")
	minW, onResize := max(c.minW, 0), t.onResize
	handle := Div().ID("resize").Role(RoleSeparator).Label(b.appStrings().ResizeColumn(c.title)).Absolute().Top(0).Bottom(0).InsetEnd(0).Width(6).
		Cursor(CursorResizeEW).
		Child(Div().Absolute().Top(6).Bottom(6).InsetEnd(0).Width(1).Background(th.Border)).
		OnDrag(func(cx *Cx, e DragEvent) {
			var d tableResize
			switch e.Phase {
			case DragStart:
				d = ts.drag
			case DragEnd:
				if up, ok := cx.w.interact.normalUpTable(handleID); ok {
					d = up
				} else {
					if ts.drag.handle != handleID {
						return
					}
					d = ts.drag
					if !canContinueControlGesture(cx.w, d.token) {
						return
					}
					ts.drag = tableResize{}
				}
			default:
				d = ts.drag
				if d.handle != handleID {
					return
				}
			}
			if e.Phase != DragStart && !canContinueControlGesture(cx.w, d.token) {
				return
			}
			// Never report a stale index for a removed or disabled handle.
			f := cx.w.presented
			target := f.byID.get(handleID)
			if target == nil || target.role != RoleSeparator || target.isHidden() ||
				target.disabled || target.isBusy() || target.onDrag == nil {
				return
			}
			n := f.parent(target)
			if e.Phase == DragStart {
				tok := cx.w.interact.activeTokenFor(handleID)
				ts.drag = tableResize{token: tok, column: c.id, handle: handleID, start: n.localSize(cx.w.scale).Width, preview: ts.widths[c.id]}
				cx.w.interact.bindTableUnlock(tok, ts)
				return
			}
			// DX is in window pixels. In RTL the handle is on the left.
			dx := e.DX / n.zoom
			if n.ts.layoutDirection == LayoutDirectionRightToLeft {
				dx = -dx
			}
			w := max(minW, d.start+dx)
			if onResize != nil {
				onResize(cx, i, w)
				return
			}
			if !canContinueControlGesture(cx.w, d.token) {
				return
			}
			if e.Phase == DragEnd {
				ts.widths[c.id] = w
			} else if ts.drag.token == d.token && ts.drag.handle == handleID {
				ts.drag.preview = w
			}
		})
	return h.Child(handle)
}

// resolveTableRow locates the row with key against the live table model,
// returning the live listSpec (if present) and the current non-header index.
func resolveTableRow[T any](cx *Cx, rowsID string, model ListModel[T], key string, hint int) (*listSpec, int) {
	if n := cx.w.presented.byID.get(rowsID); n != nil && n.list != nil {
		s := n.list.liveInput()
		at := s.indexOf(key, hint)
		if at < 0 || s.isHeaderRow(at) {
			return s, -1
		}
		return s, at
	}
	if model == nil {
		return nil, -1
	}
	return nil, modelIndexOf(model.Len(), model.Key, model, key, hint)
}
