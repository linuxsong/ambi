package ui

import (
	"errors"
	"runtime"
	"strings"
)

var (
	errGridItemGone           = errors.New("grid cell is no longer in the model")
	errCollectionItemDisabled = errors.New("collection item is disabled")
)

type collectionItemStatus uint8

const (
	collectionItemOK collectionItemStatus = iota
	collectionItemGone
	collectionItemDisabled
)

func collectionStatusError(status collectionItemStatus) error {
	switch status {
	case collectionItemGone:
		return errGridItemGone
	case collectionItemDisabled:
		return errCollectionItemDisabled
	default:
		return nil
	}
}

// collectionItemKey extracts the item's logical key from a built item node ID.
func (n *node) collectionItemKey(s *listSpec) string {
	var raw string
	if s != nil && s.id != "" && len(n.id) > len(s.id)+1 && n.id[len(s.id)] == '/' && strings.HasPrefix(n.id, s.id) {
		raw = n.id[len(s.id)+1:]
	} else {
		raw = n.id[strings.LastIndexByte(n.id, '/')+1:]
	}
	return s.keyFromRowID(raw)
}

// A published cell still names the same item after a live model reorder.
func (n *node) gridItemKey() string { return n.collectionItemKey(nil) }

func (n *node) liveCollectionItemState() (*listSpec, int, collectionItemStatus) {
	s, i := n.collectionItem()
	if s == nil {
		return nil, -1, collectionItemGone
	}
	if s.model != nil {
		s = s.liveInput()
		i = s.indexOf(n.collectionItemKey(s), i)
	}
	if i < 0 || i >= s.n || s.isHeaderRow(i) {
		return s, -1, collectionItemGone
	}
	if r, ok := s.model.(liveRowResolver); ok && !r.liveResolveRow(i) {
		return s, -1, collectionItemGone
	}
	if s.isRowDisabled(i) {
		return s, i, collectionItemDisabled
	}
	return s, i, collectionItemOK
}

// restoreGridFocus follows a key across model changes. A grid that has never
// had focus waits until entry to choose its initial cell from the selection.
func (s *listSpec) restoreGridFocus(w *windowRuntime) {
	st := s.grid.state
	if st.focusKey == "" && w.focus != s.id && !st.editing {
		return
	}
	if i := s.indexOf(st.focusKey, st.focusIndex); i >= 0 {
		st.focusIndex = i
		return
	}
	st.focusKey, st.focusIndex, st.editing = "", -1, false
	if s.n == 0 {
		return
	}
	i := s.selected
	if m := s.multi; m != nil && m.s.Len() > 0 {
		for j := range s.n {
			if m.s.Has(s.key(j)) {
				i = j
				break
			}
		}
	}
	if i < 0 || i >= s.n {
		i = 0
	}
	st.focusKey, st.focusIndex = s.key(i), i
}

func (s *listSpec) gridClick(cx *Cx, i int, key string) {
	mode := pickOnly
	if s.multi != nil {
		switch m := cx.Modifiers(); {
		case m&ModShift != 0:
			mode = pickRange
		case m&modKey() != 0:
			mode = pickToggle
		}
	}
	s.gridPick(cx, i, key, mode, false)
}

// gridPick moves focus to a stable item and, unless only moving, changes
// selection. Both pointer and accessible targets may come from an older model.
func (s *listSpec) gridPick(cx *Cx, i int, key string, mode pickMode, keyboard bool) bool {
	if !cx.w.setFocus(s.id, keyboard) {
		return false
	}
	// Moving focus can itself invoke application callbacks, e.g. on blur.
	s = s.liveInput()
	i = s.indexOf(key, i)
	if i < 0 {
		return false
	}
	s.restoreGridFocus(cx.w)
	st := s.grid.state
	from := st.focusIndex
	st.focusKey, st.focusIndex, st.editing = key, i, false
	cx.ScrollToIndex(s.id, i, ScrollOptions{})
	if mode != pickMove {
		if m := s.multi; m != nil {
			if s.pickKeys(i, key, mode, from) && m.change != nil {
				m.change(cx)
			}
		} else if s.sel != nil {
			s.sel(cx, s, i)
		}
	}
	return true
}

func (s *listSpec) gridKey(cx *Cx, e KeyEvent) bool {
	w, st := cx.w, s.grid.state
	if w.focus != s.id {
		// The key bubbled here only after the control in the cell declined it.
		if st.editing && e.Key == KeyEscape && e.Mods == 0 {
			return w.setFocus(s.id, true)
		}
		return false
	}
	s = s.liveInput()
	s.restoreGridFocus(w)
	i := st.focusIndex
	if i < 0 || s.n == 0 {
		return false
	}
	if e.Key != KeySpace && s.grid.typeahead != nil {
		var matchKey string
		if match, used := w.typeahead(s.id, e, s.n, i, func(i int) string {
			if s.model == nil || i < 0 || i >= s.model.Len() {
				return ""
			}
			k := s.key(i)
			text := s.grid.typeahead(i)
			matchKey = k
			return text
		}); used {
			if match >= 0 && matchKey != "" {
				s.gridPick(cx, match, matchKey, pickOnly, true)
			}
			return true
		}
	}
	switch {
	case e.Key == KeyEnter && e.Mods == 0 && s.activate != nil:
		s.activate(cx, i)
		return true
	case (e.Key == KeyF2 || e.Key == KeyEnter) && e.Mods == 0:
		if cell := w.presented.byID.get(joinID(s.id, st.focusKey)); cell != nil {
			w.enterGridCell(cell)
		} else {
			// Scrolling or a second key in the same frame can leave the
			// target unpublished. Enter after the requested row is built.
			st.editing = true
			cx.ScrollToIndex(s.id, i, ScrollOptions{})
		}
		return true
	case e.Key == "a" && e.Mods == modKey() && s.multi != nil:
		s.selectAll(cx)
		return true
	case e.Key == KeySpace && e.Mods == 0 && s.multi == nil:
		s.gridPick(cx, i, st.focusKey, pickOnly, true)
		return true
	case e.Key == KeySpace && s.multi != nil && (e.Mods == 0 || e.Mods == ModCtrl):
		s.gridPick(cx, i, st.focusKey, pickToggle, true)
		return true
	case e.Key == KeySpace && s.multi != nil && e.Mods == ModShift:
		s.gridPick(cx, i, st.focusKey, pickRange, true)
		return true
	}
	to, mode, ok := s.gridDestination(i, e, cx.LayoutDirection())
	if ok {
		s.gridPick(cx, to, s.key(to), mode, true)
	}
	return ok
}

// gridDestination computes in logical rows and columns, including an
// incomplete final row. Vertical navigation follows the displayed row order.
func (s *listSpec) gridDestination(i int, e KeyEvent, direction LayoutDirection) (int, pickMode, bool) {
	mode := pickOnly
	mods := e.Mods
	if mods&ModShift != 0 && s.multi != nil {
		mode = pickRange
		mods &^= ModShift
	}
	if mods == ModCtrl {
		switch e.Key {
		case KeyHome:
			return 0, mode, true
		case KeyEnd:
			return s.n - 1, mode, true
		}
		if s.multi == nil || (runtime.GOOS != "windows" && runtime.GOOS != "linux") {
			return 0, mode, false
		}
		if mode != pickRange {
			mode = pickMove
		}
	} else if mods != 0 {
		return 0, mode, false
	}
	g := s.grid
	row, col := i/g.columns, i%g.columns
	lastRow := (s.n - 1) / g.columns
	first := i - col
	lastCol := min(g.columns-1, s.n-1-first)
	if s.reverse && (e.Key == KeyUp || e.Key == KeyDown || e.Key == KeyPageUp || e.Key == KeyPageDown) {
		e.Key = reversedKeys[e.Key]
	}
	switch e.Key {
	case KeyLeft, KeyRight:
		if (e.Key == KeyRight) != (direction == LayoutDirectionRightToLeft) {
			col = min(col+1, lastCol)
		} else {
			col = max(0, col-1)
		}
	case KeyHome:
		col = 0
	case KeyEnd:
		col = lastCol
	case KeyUp:
		row = max(0, row-1)
	case KeyDown:
		row = min(lastRow, row+1)
	case KeyPageUp:
		row -= min(row, max(1, s.page-1))
	case KeyPageDown:
		row += min(lastRow-row, max(1, s.page-1))
	default:
		return 0, mode, false
	}
	first = row * g.columns
	return first + min(col, s.n-1-first), mode, true
}

// gridCellOf finds the nearest enclosing cell. Focus tracking follows an
// anchored layer back to its owner. Keyboard dispatch stops at the modal.
func (f *frame) gridCellOf(n, stop *node) *node {
	for ; n != nil && n != stop; n = f.parent(n) {
		if n.gridCell() {
			return n
		}
	}
	return nil
}

// trackGridFocus records entry by pointer, programmatic focus or a platform
// accessibility request so that the edited row stays built while scrolling.
func (w *windowRuntime) trackGridFocus(old, next string, prevFrame, nextFrame *frame) {
	if prevFrame != nil {
		// Leaving the grid root also cancels a pending F2 on an unpublished cell.
		for p := prevFrame.byID.get(old); p != nil; p = prevFrame.parent(p) {
			if p.list != nil && p.list.grid != nil {
				p.list.grid.state.editing = false
			}
		}
	}
	if nextFrame == nil {
		return
	}
	n := nextFrame.byID.get(next)
	if n != nil && n.list != nil && n.list.grid != nil {
		s := n.list.liveInput()
		s.restoreGridFocus(w)
		if i := s.grid.state.focusIndex; i >= 0 {
			w.nodeContext(n).ScrollToIndex(s.id, i, ScrollOptions{})
		}
	}
	for cell := nextFrame.gridCellOf(n, nil); cell != nil; cell = nextFrame.gridCellOf(nextFrame.parent(cell), nil) {
		// Keep every enclosing cell pinned while interacting with a nested grid.
		st := cell.attrs.collection.grid.state
		st.focusKey, st.focusIndex, st.editing = cell.gridItemKey(), cell.attrs.index, true
	}
}

// A cell's popovers are mounted at the window root. Splice them into the
// same trigger/declaration order as window traversal, scoped to this cell.
func (w *windowRuntime) eachGridCellFocus(cell *node, fn func(*node) bool) {
	f := w.presented
	if f.hasVisiblePopover() {
		plan := f.buildPopoverFocusPlan()
		f.eachFocusWithPopovers(cell, true, rovingFilter{}, w.toolbarFocus, plan, make(map[*node]bool), fn)
		return
	}
	f.eachFocusIn(cell, rovingFilter{}, w.toolbarFocus, fn)
}

func (w *windowRuntime) enterGridCell(cell *node) {
	w.eachGridCellFocus(cell, func(n *node) bool {
		w.setFocus(n.id, true)
		return false
	})
}

// moveGridTab cycles between the focusable controls of just this cell.
func (w *windowRuntime) moveGridTab(cell *node, delta int) {
	// After the move: closing a popup on the way may ask for focus too.
	defer w.refAsk.userMovedFocus()
	var stops []*node
	index := 0
	w.eachGridCellFocus(cell, func(n *node) bool {
		if n.id == w.focus {
			index = len(stops)
		}
		stops = append(stops, n)
		return true
	})
	if len(stops) != 0 {
		w.moveFocusTo(stops[(index+delta+len(stops))%len(stops)])
	}
}

// lostCollectionFocus returns navigation to the innermost active roving action
// group or enclosing focusable collection when a control disappears on commit.
func (w *windowRuntime) lostCollectionFocus(prev, next *frame) string {
	if prev == nil {
		return ""
	}
	old := prev.byID.get(w.focus)
	var prevChild *node
	for p := old; p != nil; prevChild, p = p, prev.parent(p) {
		if prevChild != nil && !w.composing && !prev.blocked(p) {
			if id := recoverInRovingGroup(prev, next, p, old); id != "" {
				return id
			}
		}
		if p.list != nil && p.id != "" && prevChild != nil && len(p.children) > 0 && prevChild == p.children[0] {
			if col := next.byID.get(p.id); col != nil && col.list != nil &&
				col.takesFocus() && !col.isHidden() && !next.blocked(col) {
				if col.list.grid != nil {
					col.list.grid.state.editing = false
				}
				return col.id
			}
		}
		if p.layer != nil || p.modal {
			break
		}
	}
	return ""
}
