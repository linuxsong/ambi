package ui

import "math"

// GridView roles form the hierarchy grid → row → gridcell.
const (
	// RoleGrid identifies a two-dimensional collection ("grid").
	RoleGrid Role = "grid"
	// RoleGridCell identifies an item in a row of a grid ("gridcell").
	RoleGridCell Role = "gridcell"
)

// GridViewElement is a vertically scrolling collection of equal-size cells.
// Create it with GridView.
type GridViewElement[T any] struct {
	base
	model                ListModel[T]
	cell                 func(*Cx, T, int) Element
	width, height        float32
	cellLabel, typeahead func(T) string
	selected             int
	onSelect             func(*Cx, int)
	selection            *Selection
	onSelectionChange    func(*Cx)
	onActivate           func(*Cx, int)
	onScroll             func(*Cx, ScrollInfo)
}

func (*GridViewElement[T]) isElement() {}

// GridView shows items from model in a grid, building only the visible rows
// and a small buffer. The number of columns adapts to the available width.
// cell receives the original model index. Each cell's ID is the grid's full
// ID followed by the stable item key, independent of its current row.
func GridView[T any](id string, model ListModel[T], cell func(cx *Cx, item T, index int) Element) *GridViewElement[T] {
	return &GridViewElement[T]{base: base{id: id}, model: model, cell: cell, selected: -1}
}

// CellSize sets the fixed width and height in logical pixels. Each defaults
// to 96 when it is not positive and finite. Gap, GapX and GapY set spacing.
func (g *GridViewElement[T]) CellSize(width, height float32) *GridViewElement[T] {
	g.width, g.height = width, height
	return g
}

// CellLabel supplies each cell's accessible name, for example for images.
// By default a cell is named from its text.
func (g *GridViewElement[T]) CellLabel(fn func(T) string) *GridViewElement[T] {
	g.cellLabel = fn
	return g
}

// Label sets the grid's accessible name.
func (g *GridViewElement[T]) Label(label string) *GridViewElement[T] {
	g.label, g.hasLabel = label, true
	return g
}

// Selected identifies the single selected cell by model index (-1 for none).
func (g *GridViewElement[T]) Selected(index int) *GridViewElement[T] {
	g.selected = index
	return g
}

// OnSelect requests a new single selection. The caller updates Selected.
func (g *GridViewElement[T]) OnSelect(fn func(cx *Cx, index int)) *GridViewElement[T] {
	g.onSelect = fn
	return g
}

// Selection binds a multiple selection by stable key. It takes precedence
// over Selected and OnSelect. The grid remembers its own focused cell.
func (g *GridViewElement[T]) Selection(selection *Selection) *GridViewElement[T] {
	g.selection = selection
	return g
}

// OnSelectionChange runs after user or accessible actions change Selection.
func (g *GridViewElement[T]) OnSelectionChange(fn func(cx *Cx)) *GridViewElement[T] {
	g.onSelectionChange = fn
	return g
}

// Typeahead supplies a cell's text for keyboard prefix navigation. It can
// locate cells outside the viewport.
func (g *GridViewElement[T]) Typeahead(fn func(T) string) *GridViewElement[T] {
	g.typeahead = fn
	return g
}

// OnActivate opens a cell on Enter, double click or accessible activation.
func (g *GridViewElement[T]) OnActivate(fn func(cx *Cx, index int)) *GridViewElement[T] {
	g.onActivate = fn
	return g
}

// OnScroll reports the grid's presented offset, range and viewport at most
// once per changed frame, as in DivElement.OnScroll.
func (g *GridViewElement[T]) OnScroll(fn func(cx *Cx, info ScrollInfo)) *GridViewElement[T] {
	g.onScroll = fn
	return g
}

// gridState belongs to the window, keyed by the grid's full ID. It is
// independent of the application's Selection and survives reflow.
type gridState struct {
	// columns records the geometry of the current scroll offset, including
	// viewport correction passes before a frame is presented.
	columns    int
	focusKey   string
	focusIndex int
	editing    bool
}

// gridSpec describes one built grid. Its geometry and published focus ID
// are snapshots so earlier frames keep the positions and focus they showed.
type gridSpec struct {
	state                 *gridState
	model                 interface{ Len() int }
	cellWidth, cellHeight float32
	columns, rowCount     int
	cellLabel, typeahead  func(int) string
	focusID               string
	anchor                gridAnchor
}

// gridAnchor locates the first visible cell and the distance from the start
// of its row to the viewport start (negative in the gap ahead of a row).
type gridAnchor struct {
	key    string
	index  int
	offset float32
}

func (g *GridViewElement[T]) lowerList(b *builder, scope string) *DivElement {
	id := joinID(scope, g.id)
	st := b.state(id)
	state, _ := st.comp.(*gridState)
	if state == nil {
		state = &gridState{focusIndex: -1}
		st.comp = state
	}
	grid := &gridSpec{state: state, model: g.model, cellWidth: gridDimension(g.width, 96), cellHeight: gridDimension(g.height, 96)}
	model, cell := g.model, g.cell
	spec := &listSpec{grid: grid, model: model, selected: g.selected, activate: g.onActivate, cursorRow: -1}
	if model != nil {
		spec.n = verifyPureValue(b.w, "Grid length:"+id, model.Len)
		spec.key = model.Key
		spec.row = func(cx *Cx, i int) Element { return cell(cx, model.Item(i), i) }
		if label := g.cellLabel; label != nil {
			grid.cellLabel = func(i int) string { return label(model.Item(i)) }
		}
		if name := g.typeahead; name != nil {
			grid.typeahead = func(i int) string { return name(model.Item(i)) }
		}
	}
	if g.selection != nil {
		spec.multi = &multiSelect{s: g.selection, change: g.onSelectionChange, hint: -1}
		spec.selected = -1
	} else if selectCell := g.onSelect; selectCell != nil {
		cur := g.selected
		if model != nil && cur >= 0 && cur < spec.n {
			spec.selectedKey = verifyPureValue(b.w, "Grid selected key:"+id, func() string { return model.Key(cur) })
		}
		spec.sel = func(cx *Cx, s *listSpec, i int) {
			if i != spec.selected || i != s.selected {
				selectCell(cx, i)
			}
		}
	}
	spec.selectable = spec.sel != nil || spec.multi != nil
	d := &DivElement{base: g.base, list: spec, focusable: true, onKeyDown: spec.gridKey, onScroll: g.onScroll}
	d.role = RoleGrid
	d.defaults = new(Style).Column().OverflowYScroll()
	return d
}

func gridDimension(value, fallback float32) float32 {
	if !(value > 0) || math.IsInf(float64(value), 0) {
		return fallback
	}
	return value
}

// buildGridRows uses the fixed-row virtual window and the last measured
// padding box. List placement requests another pass when that box changes.
func (b *builder) buildGridRows(n, content *node, st *elemState, owner View, ts textStyle, viewport float32) {
	s := n.list
	g := s.grid
	gapX, gapY := gridDimension(n.style.gapX, 0), gridDimension(n.style.gapY, 0)
	n.style.gapX, n.style.gapY = gapX, gapY
	width := max(0, st.viewport.Width-n.style.padding[1]-n.style.padding[3])
	columns := (float64(width) + float64(gapX)) / (float64(g.cellWidth) + float64(gapX))
	g.columns = math.MaxInt
	if columns < float64(math.MaxInt) {
		g.columns = max(1, int(columns))
	}
	if s.n > 0 {
		g.rowCount = 1 + (s.n-1)/g.columns
	}
	stride := g.cellHeight + gapY
	height := float32(0)
	if g.rowCount > 0 {
		height = float32(g.rowCount-1)*stride + g.cellHeight
	}
	content.style.Height(height).Shrink(0)
	s.page = min(g.rowCount, int(viewport/stride))
	reflow := g.columns != g.state.columns
	g.state.columns = g.columns
	s.restoreGridFocus(b.w)
	if g.rowCount == 0 || n.isHidden() {
		return
	}
	fl := listFlowOf(n)
	s.reverse = fl.reverse
	f := fl.offset(st.scroll.Y)
	// An explicit or in-flight scroll owns the offset. Its model key is
	// resolved against this frame's columns after placement.
	if previous := b.w.presented; reflow && previous != nil && !b.ownsScroll(n.id) {
		if old := previous.byID.get(n.id); old != nil && old.list != nil && old.list.grid != nil {
			prior := old.list.grid
			if a := prior.anchor; prior.columns != g.columns && a.key != "" {
				i := s.indexOf(a.key, a.index)
				if i < 0 {
					i = min(a.index, s.n-1)
				}
				f = clampf(float32(i/g.columns)*stride+a.offset, -fl.padS, max(-fl.padS, height+fl.padE-viewport))
				st.setScrollY(fl.scroll(f))
			}
		}
	}
	top := max(0, min(g.rowCount-1, int(f/stride)))
	if float32(top)*stride+g.cellHeight <= f && top+1 < g.rowCount {
		top++ // the viewport starts in the gap after this row
	}
	g.anchor = gridAnchor{key: s.key(top * g.columns), index: top * g.columns, offset: f - float32(top)*stride}
	bottom := max(top, min(g.rowCount-1, int(math.Ceil(float64((f+viewport)/stride)))-1))
	first, last := virtualRowWindow(top, bottom, g.rowCount)
	pinned := -1
	if g.state.editing && g.state.focusIndex >= 0 {
		pinned = g.state.focusIndex / g.columns
	}
	cx := b.buildNodeContext(n)
	add := func(row int) {
		if b.w.closed {
			return
		}
		group := b.gridRow(cx, s, row, stride, gapX)
		if group == nil || b.w.closed {
			return
		}
		// The anonymous group uses the grid's scope: cell IDs never contain
		// a row coordinate and survive width changes.
		if rn := b.build(group, content, owner, n.scope, ts, n.disabled); rn != nil {
			content.children = append(content.children, rn)
		}
	}
	if pinned >= 0 && pinned < first {
		add(pinned)
	}
	for row := first; row <= last; row++ {
		if b.w.closed {
			return
		}
		add(row)
	}
	if !b.w.closed && pinned > last && pinned < g.rowCount {
		add(pinned)
	}
}

func (b *builder) gridRow(cx *Cx, s *listSpec, row int, stride, gapX float32) *DivElement {
	g := s.grid
	group := Div().Role(RoleRow).Row().GapX(gapX).Absolute().Left(0).Right(0).Height(g.cellHeight)
	if s.reverse {
		group.Bottom(float32(row) * stride)
	} else {
		group.Top(float32(row) * stride)
	}
	a := group.attrs()
	a.collection, a.index = s, row
	start := row * g.columns
	end := start + min(g.columns, s.n-start)
	for i := start; i < end; i++ {
		if b.w.closed {
			return nil
		}
		cell := b.gridCell(cx, s, i)
		if cell == nil || b.w.closed {
			return nil
		}
		group.Child(cell)
	}
	return group
}

func (b *builder) gridCell(cx *Cx, s *listSpec, i int) *DivElement {
	if b.w.closed {
		return nil
	}
	g := s.grid
	key := s.key(i)
	if b.w.closed {
		return nil
	}
	el := verifyValue(b.w, "Grid cell:"+s.id+":"+key, func() Element { return s.row(cx, i) })
	if b.w.closed {
		return nil
	}
	cell := Div().ID(key).Role(RoleGridCell).Column().Width(g.cellWidth).Height(g.cellHeight).
		Shrink(0).OverflowHidden().localChild(el)
	if g.cellLabel != nil {
		label := verifyValue(b.w, "Grid label:"+s.id+":"+key, func() string { return g.cellLabel(i) })
		if b.w.closed {
			return nil
		}
		cell.Label(label)
	}
	selected := i == s.selected
	if s.multi != nil {
		selected = s.multi.s.Has(key)
	}
	if s.selectable || s.selected >= 0 {
		cell.Selected(selected)
		if selected {
			cell.Background(b.th.Selection)
		} else if s.selectable {
			hover := b.th.SurfaceHover
			cell.HoverStyle(func(st *Style) { st.Background(hover) })
		}
	}
	a := cell.attrs()
	a.collection, a.index, a.row, a.selectable, a.multi = s, i, true, s.selectable, s.multi != nil
	cell.selectRow = s.selectable
	cell.OnClick(func(cx *Cx) { s.gridClick(cx, i, key) })
	if s.activate != nil {
		cell.OnDoubleClick(func(cx *Cx) {
			if at := s.liveInput().indexOf(key, i); at >= 0 {
				s.activate(cx, at)
			}
		})
	}
	if i == g.state.focusIndex && key == g.state.focusKey {
		g.focusID = joinID(s.id, key)
	}
	return cell
}
