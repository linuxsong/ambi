package ui

import "slices"

// TreeModel provides the items of a Tree. Key must be unique in the whole
// tree, since it scopes the row's IDs as ListModel.Key does, and stable per
// item. The tree calls Children only for expanded items; HasChildren lets
// it draw an item's disclosure arrow before its children are loaded.
type TreeModel[T any] interface {
	Roots() []T              // the top-level items, in order
	Children(item T) []T     // item's children, in order
	HasChildren(item T) bool // whether item can be expanded
	Key(item T) string       // item's key (no "/")
}

type treeOf[T any] struct {
	roots    []T
	key      func(T) string
	children func(T) []T
}

func (m treeOf[T]) Roots() []T              { return m.roots }
func (m treeOf[T]) Children(item T) []T     { return m.children(item) }
func (m treeOf[T]) HasChildren(item T) bool { return len(m.children(item)) > 0 }
func (m treeOf[T]) Key(item T) string       { return m.key(item) }

// TreeOf adapts items held in memory to TreeModel: roots are the top-level
// items, key identifies an item and children returns an item's children
// (none for a leaf).
func TreeOf[T any](roots []T, key func(T) string, children func(T) []T) TreeModel[T] {
	return treeOf[T]{roots: roots, key: key, children: children}
}

// TreeElement is a virtualized list of hierarchical items whose rows expand to
// show their children. Create it with Tree().
type TreeElement[T any] struct {
	base
	model       TreeModel[T]
	row         func(cx *Cx, item T) Element
	rowH, est   float32
	expanded    func(key string) bool
	onExpand    func(cx *Cx, key string, expanded bool)
	selected    string
	onSelect    func(cx *Cx, key string)
	selection   *Selection
	onSelChange func(cx *Cx)
	onActivate  func(cx *Cx, key string)
	onKeyDown   func(cx *Cx, e KeyEvent) bool
	onContext   func(cx *Cx, x, y float32)
	typeahead   func(item T) string
	focusable   bool
}

func (*TreeElement[T]) isElement() {}

// Tree returns a tree: a row for each top-level item of model and, after
// an expanded item, rows for its children, indented by depth. The tree
// draws the indentation and an arrow before items with children; row
// returns an item's content. As in List, only rows in or near the viewport
// (plus any focused offscreen row) are built, and each row is scoped by its key.
//
// The application keeps which items are expanded: Expanded reports it and
// OnExpand changes it. A click on an item's arrow, the Right and Left keys
// and * (expands the item and its siblings) call OnExpand, as do Agents'
// expand and collapse on a row. Rows are selected as in List, by key:
// OnSelect and Selected for one row, Selection for several. While the tree
// has keyboard focus Up and Down move to the previous and next row, Right
// expands an item or moves to its first child and Left collapses it or
// moves to its parent (the WAI-ARIA tree pattern); Home/End, Page Up/Down,
// Typeahead and Enter (OnActivate) work as in List.
func Tree[T any](id string, model TreeModel[T], row func(cx *Cx, item T) Element) *TreeElement[T] {
	return &TreeElement[T]{base: base{id: id}, model: model, row: row}
}

// RowHeight sets the uniform row height (default 32), as List.RowHeight.
func (t *TreeElement[T]) RowHeight(h float32) *TreeElement[T] { t.rowH = h; return t }

// EstimatedRowHeight gives each row the height of its content, as
// List.EstimatedRowHeight.
func (t *TreeElement[T]) EstimatedRowHeight(h float32) *TreeElement[T] { t.est = h; return t }

// Expanded reports whether the item with key is expanded (default: none
// is). It is called for items with children.
func (t *TreeElement[T]) Expanded(fn func(key string) bool) *TreeElement[T] {
	t.expanded = fn
	return t
}

// OnExpand runs fn to expand (expanded true) or collapse the item with
// key; the tree does not change Expanded by itself. Without it items
// cannot be expanded or collapsed.
func (t *TreeElement[T]) OnExpand(fn func(cx *Cx, key string, expanded bool)) *TreeElement[T] {
	t.onExpand = fn
	return t
}

// Selected highlights the row of the item with key ("": none) and marks
// it selected for Agents and accessibility.
func (t *TreeElement[T]) Selected(key string) *TreeElement[T] { t.selected = key; return t }

// OnSelect makes rows selectable one at a time, as List.OnSelect: fn gets
// the selected item's key.
func (t *TreeElement[T]) OnSelect(fn func(cx *Cx, key string)) *TreeElement[T] {
	t.onSelect = fn
	return t
}

// Selection makes rows selectable several at a time, as List.Selection.
func (t *TreeElement[T]) Selection(sel *Selection) *TreeElement[T] { t.selection = sel; return t }

// OnSelectionChange runs fn after the tree changed its Selection.
func (t *TreeElement[T]) OnSelectionChange(fn func(cx *Cx)) *TreeElement[T] {
	t.onSelChange = fn
	return t
}

// OnActivate runs fn for Enter on the row the keyboard is on and for a
// double click on any row, as List.OnActivate.
func (t *TreeElement[T]) OnActivate(fn func(cx *Cx, key string)) *TreeElement[T] {
	t.onActivate = fn
	return t
}

// Typeahead lets typing move to the next visible row whose text, fn(item),
// starts with the letters typed, as List.Typeahead.
func (t *TreeElement[T]) Typeahead(fn func(item T) string) *TreeElement[T] {
	t.typeahead = fn
	return t
}

// OnKeyDown handles keys while the tree (or a row element) has focus,
// before the built-in keys; return true to consume the key.
func (t *TreeElement[T]) OnKeyDown(fn func(cx *Cx, e KeyEvent) bool) *TreeElement[T] {
	t.onKeyDown = fn
	return t
}

// OnContextMenu runs fn on a right click in the tree, as List.OnContextMenu.
func (t *TreeElement[T]) OnContextMenu(fn func(cx *Cx, x, y float32)) *TreeElement[T] {
	t.onContext = fn
	return t
}

// Focusable lets a tree without OnSelect or Selection take keyboard focus,
// so that it scrolls with the arrow, page and Home/End keys.
func (t *TreeElement[T]) Focusable() *TreeElement[T] { t.focusable = true; return t }

// Label sets the semantic label.
func (t *TreeElement[T]) Label(label string) *TreeElement[T] {
	t.label, t.hasLabel = label, true
	return t
}

// treeSpec is a Tree's part of its rows List: where the visible rows are
// in the hierarchy (D1045).
type treeSpec struct {
	rows                []treeInfo
	expand              func(cx *Cx, i int, open bool) // OnExpand; nil without
	gridRows            bool                           // TreeTable: keep RoleRow and sibling positions
	expandOnDoubleClick bool                           // toggle branches on double click
}

type treeInfo struct {
	level, parent      int32 // depth from 1; the parent's row, -1 for a top-level item
	setIndex, setCount int32 // zero-based sibling index and sibling group size
	branch, open       bool  // has children; expanded
}

type treeRow[T any] struct {
	item T
	key  string
}

// treeIndent is the indentation of a level, and the width of the arrow.
const treeIndent = 16

// lowerList lowers the tree to the List of its visible rows.
func (t *TreeElement[T]) lowerList(b *builder, scope string) *DivElement {
	// Only reuse the previous count as a capacity hint. The presented
	// frame owns its slices, and expansion is controlled by the caller.
	hint := 0
	if prev := b.w.presentedNode(joinID(scope, t.id)); prev != nil && prev.list != nil && prev.list.tree != nil {
		hint = prev.list.n
	}
	rows, info, selected := flattenTree(t.model, t.expanded, t.selected, hint)
	spec := &treeSpec{rows: info}
	if onExpand := t.onExpand; onExpand != nil {
		spec.expand = func(cx *Cx, i int, open bool) { onExpand(cx, rows[i].key, open) }
	}
	content, expand, th := t.row, spec.expand, b.th
	l := List(t.id, Slice(rows, func(r treeRow[T]) string { return r.key }), func(cx *Cx, r treeRow[T], i int) Element {
		meta := info[i]
		arrow := Div().ID("disclosure").Width(treeIndent).Height(treeIndent).Shrink(0).
			AlignItems(Center).JustifyContent(Center)
		arrow.attrs().exposure = semanticHidden // Agents expand and collapse the row
		if meta.branch {
			icon := IconChevronForward
			if meta.open {
				icon = IconChevronDown
			}
			arrow.Child(Icon(icon).FontSize(th.FontSize - 2).TextColor(th.TextMuted))
			if expand != nil {
				arrow.Cursor(CursorPointer).OnClick(func(cx *Cx) { expand(cx, i, !meta.open) })
			}
		}
		return Div().Row().AlignItems(Center).Gap(4).PaddingStart(float32(meta.level-1)*treeIndent+4).
			Child(arrow, content(cx, r.item))
	})
	l.base = t.base
	if l.role == RoleNone {
		l.role = RoleTree
	}
	l.rowH, l.est, l.tree = t.rowH, t.est, spec
	l.onKeyDown, l.onContext, l.focusable = t.onKeyDown, t.onContext, t.focusable
	l.selection, l.onSelChange = t.selection, t.onSelChange
	l.selected = selected
	if onSelect := t.onSelect; onSelect != nil {
		l.onSelect = func(cx *Cx, i int) { onSelect(cx, rows[i].key) }
	}
	if onActivate := t.onActivate; onActivate != nil {
		l.onActivate = func(cx *Cx, i int) { onActivate(cx, rows[i].key) }
	}
	if typeahead := t.typeahead; typeahead != nil {
		l.typeahead = func(r treeRow[T]) string { return typeahead(r.item) }
	}
	return l.lowerList(b, scope)
}

// flattenTree writes each visible item and its hierarchy metadata directly
// to their final slices, reserving space for a whole sibling group.
func flattenTree[T any](m TreeModel[T], expanded func(string) bool, selectedKey string, hint int) ([]treeRow[T], []treeInfo, int) {
	if m == nil {
		return nil, nil, -1
	}
	roots := m.Roots()
	hint = max(hint, len(roots))
	rows := make([]treeRow[T], 0, hint)
	info := make([]treeInfo, 0, hint)
	selected := -1
	var walk func(items []T, level, parent int)
	walk = func(items []T, level, parent int) {
		rows = slices.Grow(rows, len(items))
		info = slices.Grow(info, len(items))
		for idx, item := range items {
			key := m.Key(item)
			r := treeInfo{
				level: int32(level), parent: int32(parent),
				setIndex: int32(idx), setCount: int32(len(items)),
				branch: m.HasChildren(item),
			}
			r.open = r.branch && expanded != nil && expanded(key)
			if selectedKey != "" && key == selectedKey {
				selected = len(rows)
			}
			rows = append(rows, treeRow[T]{item, key})
			info = append(info, r)
			if r.open {
				walk(m.Children(item), level+1, len(rows)-1)
			}
		}
	}
	walk(roots, 1, -1)
	return rows, info, selected
}

// treeKey handles a Tree's own keys before List's; cur is the cursor row.
// Keys typed in a row's field or button are theirs.
func (s *listSpec) treeKey(cx *Cx, e KeyEvent, cur int) bool {
	t := s.tree
	star := e.Text == "*" && e.Mods&^ModShift == 0
	if cx.w.focus != s.id || !star && (e.Mods != 0 || e.Key != "left" && e.Key != "right") {
		return false
	}
	r := treeInfo{parent: -1} // no row: * expands the top-level items
	if cur >= 0 && cur < len(t.rows) {
		r = t.rows[cur]
	} else if !star {
		return true
	}
	key := cx.LayoutDirection().logicalHorizontalKey(e.Key)
	switch {
	case star:
		// Expand the item and its siblings. * is not a typeahead letter.
		for j, o := range t.rows {
			if o.parent == r.parent && o.branch && !o.open && t.expand != nil {
				t.expand(cx, j, true)
			}
		}
	case key == KeyRight && r.branch && !r.open:
		if t.expand != nil {
			t.expand(cx, cur, true)
		}
	case key == KeyRight && r.open:
		if cur+1 < len(t.rows) && t.rows[cur+1].parent == int32(cur) {
			s.moveTo(cx, cur+1, pickOnly)
		}
	case key == KeyLeft && r.open:
		if t.expand != nil {
			t.expand(cx, cur, false)
		}
	case key == KeyLeft && r.parent >= 0:
		s.moveTo(cx, int(r.parent), pickOnly)
	}
	return true
}

func (s *listSpec) toggleTreeBranch(cx *Cx, rowKey string, hint int) bool {
	if s == nil {
		return false
	}
	live := s.liveInput()
	at := live.indexOf(rowKey, hint)
	if at < 0 || live.isHeaderRow(at) || live.tree == nil || live.tree.expand == nil ||
		at >= len(live.tree.rows) || !live.tree.rows[at].branch {
		return false
	}
	live.tree.expand(cx, at, !live.tree.rows[at].open)
	return true
}

func (s *listSpec) doubleClickRow(cx *Cx, rowKey string, hint int) {
	if s == nil {
		return
	}
	live := s.liveInput()
	at := live.indexOf(rowKey, hint)
	if at < 0 || live.isHeaderRow(at) {
		return
	}
	if live.tree != nil && live.tree.expandOnDoubleClick && live.tree.expand != nil &&
		at < len(live.tree.rows) && live.tree.rows[at].branch {
		live.tree.expand(cx, at, !live.tree.rows[at].open)
		return
	}
	if live.activate != nil {
		live.activate(cx, at)
	}
}
