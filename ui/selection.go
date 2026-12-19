package ui

import (
	"cmp"
	"maps"
	"runtime"
	"slices"
)

// Selection is the set of selected rows of a List, Table or Tree that
// selects several rows at a time, by row key (ListModel.Key, TreeModel.Key),
// so inserting, removing and reordering items preserves the selection. Keep one in
// the view and pass a pointer to Selection on the element: the element
// changes it as the user clicks and types, as TextField changes its string.
// It also remembers the row the keyboard is on and the row a Shift range
// extends from. The zero value is an empty selection.
type Selection struct {
	keys map[string]struct{}
	// anchor is the row a Shift range extends from; cursor the row the
	// keyboard is on, which need not be selected.
	anchor, cursor string
}

// Has reports whether the row with key is selected.
func (s *Selection) Has(key string) bool {
	if s == nil {
		return false
	}
	_, ok := s.keys[key]
	return ok
}

// Len returns the number of selected rows.
func (s *Selection) Len() int {
	if s == nil {
		return 0
	}
	return len(s.keys)
}

// Keys returns the keys of the selected rows in sorted order. Iterate the
// model and call Has for the model's order.
func (s *Selection) Keys() []string {
	if s == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.keys))
}

// Set selects exactly the rows with keys.
func (s *Selection) Set(keys ...string) {
	s.keys = nil
	s.Add(keys...)
}

// Add selects the rows with keys.
func (s *Selection) Add(keys ...string) {
	if s.keys == nil && len(keys) > 0 {
		s.keys = make(map[string]struct{}, len(keys))
	}
	for _, k := range keys {
		s.keys[k] = struct{}{}
	}
}

// Remove deselects the rows with keys.
func (s *Selection) Remove(keys ...string) {
	for _, k := range keys {
		delete(s.keys, k)
	}
}

// Clear deselects every row.
func (s *Selection) Clear() { s.keys = nil }

// listCursor keeps the keyboard position when a List opens rows without
// offering selection. The hint is validated against the stable row key.
type listCursor struct {
	key  string
	hint int
}

// multiSelect is the multiple selection of a List's rows (listSpec.multi).
type multiSelect struct {
	s      *Selection
	change func(cx *Cx) // OnSelectionChange
	hint   int          // the cursor row's last known index
}

// pickMode is how a click or key changes a multiple selection.
type pickMode uint8

const (
	pickOnly   pickMode = iota // select only the row (a click, an arrow key)
	pickToggle                 // add or remove the row (Cmd/Ctrl-click, Space)
	pickRange                  // select from the anchor to the row (Shift)
	pickMove                   // move the cursor only (Ctrl+arrow, not on macOS)
)

func modelIndexOf(n int, keyAt func(int) string, model any, key string, hint int) int {
	if key == "" || n <= 0 {
		return -1
	}
	if hint >= 0 && hint < n && keyAt(hint) == key {
		return hint
	}
	if km, ok := model.(keyedIndexModel); ok {
		if i := km.indexByRowKey(key, hint); i >= 0 && i < n && keyAt(i) == key {
			return i
		}
	}
	for i := range n {
		if keyAt(i) == key {
			return i
		}
	}
	return -1
}

// liveInput returns a snapshot of s synchronized with the live model's length
// and single-selection/cursor position, leaving the presented frame's spec
// untouched when anything changed.
func (s *listSpec) liveInput() *listSpec {
	if s == nil || s.model == nil {
		return s
	}
	n := s.model.Len()
	if s.multi != nil {
		if n == s.n {
			return s
		}
		current := *s
		current.n = n
		return &current
	}
	cur := s.selected
	if !s.selectable {
		cur = s.cursorRow
	}
	if s.selectedKey == "" {
		if n == s.n {
			return s
		}
		current := *s
		current.n = n
		return &current
	}
	if n == s.n && cur >= 0 && cur < n && s.key(cur) == s.selectedKey {
		return s
	}
	current := *s
	current.n = n
	idx := current.indexOf(s.selectedKey, cur)
	if current.isHeaderRow(idx) {
		idx = -1
	}
	if s.selectable {
		current.selected = idx
	} else {
		current.cursorRow = idx
	}
	return &current
}

// indexOf returns the index of the row with key, trying hint first; -1
// when no row has it.
func (s *listSpec) indexOf(key string, hint int) int {
	return modelIndexOf(s.n, s.key, s.model, key, hint)
}

func (s *listSpec) popupOwnerID() string {
	if s == nil || s.popup == nil {
		return ""
	}
	return s.popup.ownerID
}

func (s *listSpec) activeDescendantRow() (int, bool) {
	if s == nil || s.popup == nil || !s.popup.hasActiveRow {
		return -1, false
	}
	return s.popup.activeRow, true
}

func (s *listSpec) isRowDisabled(i int) bool {
	return s != nil && s.popup != nil && s.popup.isDisabled != nil && i >= 0 && i < s.n && s.popup.isDisabled(i)
}

func (s *listSpec) rowNodeID(i int, key string) string {
	if s != nil && s.popup != nil && s.popup.rowID != nil {
		return s.popup.rowID(i, key)
	}
	return key
}

func (s *listSpec) keyFromRowID(rowID string) string {
	if s != nil && s.popup != nil && s.popup.resolveRowID != nil {
		return s.popup.resolveRowID(rowID)
	}
	return rowID
}

func (s *listSpec) isHeaderRow(i int) bool {
	return s.isHeader != nil && i >= 0 && i < s.n && s.isHeader(i)
}

func (s *listSpec) isSelectableRow(i int) bool {
	return i >= 0 && i < s.n && !s.isHeaderRow(i) && !s.isRowDisabled(i)
}

func (s *listSpec) count() int {
	if s.isHeader != nil {
		return s.itemCount
	}
	return s.n
}

func (s *listSpec) itemIndex(i int) int {
	if i < 0 || i >= s.n {
		return -1
	}
	if s.isHeader == nil {
		return i
	}
	if s.isHeader(i) {
		return -1
	}
	if pm, ok := s.model.(precomputedSectionModel); ok {
		if _, prefix := pm.sectionCounts(); i < len(prefix) {
			return int(prefix[i])
		}
	}
	if s.popup != nil && s.popup.sectionCache != nil && s.popup.sectionCache.valid &&
		s.popup.sectionCache.n == s.n && i < len(s.popup.sectionCache.prefix) {
		return int(s.popup.sectionCache.prefix[i])
	}
	idx := 0
	for j := range i {
		if !s.isHeader(j) {
			idx++
		}
	}
	return idx
}

func (s *listSpec) firstItem(from int) int {
	if s.isHeader == nil {
		if s.n == 0 || from >= s.n {
			return -1
		}
		return max(0, from)
	}
	for i := max(0, from); i < s.n; i++ {
		if !s.isHeader(i) {
			return i
		}
	}
	return -1
}

func (s *listSpec) lastItem(from int) int {
	if s.isHeader == nil {
		if s.n == 0 || from < 0 {
			return -1
		}
		return min(s.n-1, from)
	}
	for i := min(s.n-1, from); i >= 0; i-- {
		if !s.isHeader(i) {
			return i
		}
	}
	return -1
}

func (s *listSpec) nearestItem(target, dir int) int {
	if s.n == 0 {
		return -1
	}
	target = max(0, min(s.n-1, target))
	if dir >= 0 {
		if i := s.firstItem(target); i >= 0 {
			return i
		}
		return s.lastItem(target - 1)
	}
	if i := s.lastItem(target); i >= 0 {
		return i
	}
	return s.firstItem(target + 1)
}

// cursor returns the row the keyboard is on: the selected row, an
// activation-only list's cursor, or a multiple selection's cursor; -1 when none.
func (s *listSpec) cursor() int {
	if m := s.multi; m != nil {
		i := s.indexOf(m.s.cursor, m.hint)
		if s.isHeaderRow(i) {
			i = -1
		}
		m.hint = i
		return i
	}
	cur := s.selected
	if !s.selectable {
		cur = s.cursorRow
	}
	if cur < 0 || cur >= s.n || s.isHeaderRow(cur) {
		return -1
	}
	return cur
}

// commitRowSelect is the single selection exit for pointer clicks, Agent
// select/deselect, and accessibility actions on collection rows.
func (s *listSpec) commitRowSelect(cx *Cx, i int, want bool) {
	s = s.liveInput()
	if !s.isSelectableRow(i) {
		return
	}
	if r, ok := s.model.(liveRowResolver); ok && !r.liveResolveRow(i) {
		return
	}
	if s.popup != nil && s.popup.onSelect != nil {
		s.popup.onSelect(cx, i, s.key(i), want)
		return
	}
	if s.multi != nil {
		s.setSelected(cx, i, want)
		return
	}
	if s.sel != nil {
		s.sel(cx, s, i)
	}
}

// click selects row i as a click with the current modifiers does.
func (s *listSpec) click(cx *Cx, i int) {
	s = s.liveInput()
	if !s.isSelectableRow(i) {
		return
	}
	if s.multi == nil {
		if s.sel != nil {
			s.sel(cx, s, i)
		}
		return
	}
	mode := pickOnly
	switch m := cx.Modifiers(); {
	case m&ModShift != 0:
		mode = pickRange
	case m&modKey() != 0:
		mode = pickToggle
	}
	s.pick(cx, i, mode)
}

// moveTo moves the keyboard to row i: selects it, or changes a multiple
// selection by mode.
func (s *listSpec) moveTo(cx *Cx, i int, mode pickMode) {
	s = s.liveInput()
	if !s.isSelectableRow(i) {
		return
	}
	if s.multi == nil {
		if s.sel != nil {
			s.sel(cx, s, i)
		}
		return
	}
	s.pick(cx, i, mode)
}

// pick changes a multiple selection at row i by mode, moves the cursor
// there and keeps it scrolled into view.
func (s *listSpec) pick(cx *Cx, i int, mode pickMode) {
	s = s.liveInput()
	if s.n == 0 {
		return
	}
	i = max(0, min(s.n-1, i))
	if s.isHeaderRow(i) {
		return
	}
	m := s.multi
	sel, key := m.s, s.key(i)
	changed := s.pickKeys(i, key, mode, i)
	sel.cursor, m.hint = key, i
	cx.ScrollToIndex(s.id, i, ScrollOptions{})
	cx.Notify() // the cursor row
	if changed && m.change != nil {
		m.change(cx)
	}
}

// pickKeys changes the selected set and Shift anchor independently of
// keyboard focus. An invalid anchor starts a range at fallback.
func (s *listSpec) pickKeys(i int, key string, mode pickMode, fallback int) bool {
	sel := s.multi.s
	changed := false
	switch mode {
	case pickOnly:
		if changed = len(sel.keys) != 1 || !sel.Has(key); changed {
			sel.Set(key)
		}
		sel.anchor = key
	case pickToggle:
		changed = true
		if sel.Has(key) {
			sel.Remove(key)
		} else {
			sel.Add(key)
		}
		sel.anchor = key
	case pickRange:
		a := s.indexOf(sel.anchor, -1)
		if a < 0 || a >= s.n || s.isHeaderRow(a) {
			a = fallback
			if a < 0 || a >= s.n || s.isHeaderRow(a) {
				a = i
			}
			sel.anchor = s.key(a)
		}
		lo, hi := min(a, i), max(a, i)
		next := make(map[string]struct{}, hi-lo+1)
		for j := lo; j <= hi; j++ {
			if !s.isHeaderRow(j) {
				next[s.key(j)] = struct{}{}
			}
		}
		changed = !maps.Equal(next, sel.keys)
		sel.keys = next
	}
	return changed
}

// selectAll selects every row of a multiple selection.
func (s *listSpec) selectAll(cx *Cx) {
	s = s.liveInput()
	m := s.multi
	next := make(map[string]struct{}, s.n)
	for j := range s.n {
		if !s.isHeaderRow(j) {
			next[s.key(j)] = struct{}{}
		}
	}
	if maps.Equal(next, m.s.keys) {
		return
	}
	m.s.keys = next
	cx.Notify()
	if m.change != nil {
		m.change(cx)
	}
}

// setSelected adds row i to a multiple selection or removes it (Agents'
// select and deselect); nothing happens when it is already so.
func (s *listSpec) setSelected(cx *Cx, i int, on bool) {
	s = s.liveInput()
	if !s.isSelectableRow(i) {
		return
	}
	m, key := s.multi, s.key(i)
	if m.s.Has(key) == on {
		return
	}
	if on {
		m.s.Add(key)
	} else {
		m.s.Remove(key)
	}
	if s.grid == nil {
		m.s.anchor, m.s.cursor, m.hint = key, key, i
	}
	cx.Notify()
	if m.change != nil {
		m.change(cx)
	}
}

// navigate handles a selectable list's keys; cur is the cursor row.
func (s *listSpec) navigate(cx *Cx, e KeyEvent, cur int) bool {
	s = s.liveInput()
	if cur >= s.n {
		cur = -1
	}
	// Not Space or Cmd/Ctrl+A for a field or button in a row.
	if s.multi != nil && cx.w.focus == s.id {
		switch {
		case e.Key == "a" && e.Mods == modKey():
			s.selectAll(cx)
			return true
		case e.Key == KeySpace && (e.Mods == 0 || e.Mods == ModCtrl):
			target := cur
			if target < 0 {
				target = s.firstItem(0)
			}
			if target >= 0 {
				s.pick(cx, target, pickToggle)
			}
			return true
		case e.Key == KeySpace && e.Mods == ModShift:
			target := cur
			if target < 0 {
				target = s.firstItem(0)
			}
			if target >= 0 {
				s.pick(cx, target, pickRange)
			}
			return true
		}
	}
	mode := pickOnly
	switch {
	case e.Mods == 0:
	case s.multi != nil && e.Mods&^ModCtrl == ModShift:
		mode = pickRange
	case s.multi != nil && e.Mods == ModCtrl && runtime.GOOS != "darwin":
		mode = pickMove
	default:
		return false
	}
	page := max(1, s.page-1)
	key := e.Key
	if s.reverse {
		// Row 0 is at the bottom: the keys move on screen.
		key = cmp.Or(reversedKeys[key], key)
	}
	switch {
	case key == "up":
		target := s.firstItem(0)
		if cur >= 0 {
			if prev := s.lastItem(cur - 1); prev >= 0 {
				target = prev
			} else {
				target = cur
			}
		}
		s.moveTo(cx, target, mode)
	case key == "down":
		target := s.firstItem(0)
		if cur >= 0 {
			if next := s.firstItem(cur + 1); next >= 0 {
				target = next
			} else {
				target = cur
			}
		}
		s.moveTo(cx, target, mode)
	case key == "pageup":
		s.moveTo(cx, s.nearestItem(max(cur, 0)-page, -1), mode)
	case key == "pagedown":
		s.moveTo(cx, s.nearestItem(cur+page, +1), mode)
	case key == "home":
		s.moveTo(cx, s.firstItem(0), mode)
	case key == "end":
		s.moveTo(cx, s.lastItem(s.n-1), mode)
	case key == "enter" && e.Mods == 0 && s.activate != nil && cur >= 0 && cur < s.n && !s.isHeaderRow(cur):
		if fn := cx.w.focusedNode(); fn != nil && (fn.keyActivatable() || fn.isBusy()) {
			return false // a button or clickable text in the row handles it
		}
		s.activate(cx, cur)
	default:
		return false
	}
	return true
}
