package ui

// scrollIndexTarget holds the item key resolved when an index request is
// first accepted. A reorder may move the same item to a new index.
type scrollIndexTarget struct {
	index      int
	key        string
	identified bool
	revealed   bool // the current placement shows the resolved row
}

func (t *scrollIndexTarget) resolve(spec *listSpec) bool {
	if spec == nil || spec.n == 0 {
		return false
	}
	if !t.identified {
		t.index = min(t.index, spec.n-1)
		t.key, t.identified = spec.key(t.index), true
		return true
	}
	if t.index < spec.n && spec.key(t.index) == t.key {
		return true
	}
	for i := range spec.n {
		if spec.key(i) == t.key {
			t.index = i
			return true
		}
	}
	return false
}

// listScrollTarget estimates a destination from the same prefixes as the
// virtualized build. Once the row is built, use its rounded, measured box
// to refine the destination and check that it has actually been revealed.
func (b *builder) listScrollTarget(n *node, t *scrollIndexTarget, from float32) (float32, bool) {
	t.revealed = false
	spec := n.list
	if !t.resolve(spec) {
		return from, false
	}
	vp := n.viewport(b.scale).Height
	if n.isHidden() || vp <= 0 {
		return from, true
	}
	fl, i := listFlowOf(n), t.index
	first, last := i == 0, i == spec.n-1
	var top, bottom float32
	var row *node
	if grid := spec.grid; grid != nil {
		// Grid index requests track a model key, independent of the visual
		// row it occupies after a resize or reorder. Gaps are outside cells.
		r := i / grid.columns
		first, last = r == 0, r == grid.rowCount-1
		top = float32(r) * (grid.cellHeight + n.style.gapY)
		bottom = top + grid.cellHeight
		row = b.f.byID.get(joinID(n.id, t.key))
	} else {
		top, bottom = spec.rowTop(i), spec.rowTop(i+1)
		if spec.heightChanged {
			return fl.reveal(from, vp, top, bottom, first, last), true
		}
		row = placedListRow(n, i)
	}
	if row != nil {
		box := n.paddingBox()
		off := row.bounds.Y - box.Y
		if fl.reverse {
			off = box.Y + box.Height - row.bounds.Y - row.bounds.Height
		}
		top = fl.offset(n.scroll.Y) + off/n.zoom
		bottom = top + row.bounds.Height/n.zoom
		actual := fl.reveal(n.scroll.Y, vp, top, bottom, first, last)
		// Placement rounds row and viewport edges independently. An error
		// at most one device pixel does not call for another correction.
		t.revealed = absDiff(actual, n.scroll.Y) <= 1/b.scale
		if t.revealed && from == n.scroll.Y {
			return from, true
		}
	}
	return fl.reveal(from, vp, top, bottom, first, last), true
}

// The virtualized window contains row indices in ascending order, with at
// most one out-of-window pinned focus row at the start or end.
func placedListRow(n *node, i int) *node {
	if len(n.children) == 0 {
		return nil
	}
	rows := n.children[0].children
	lo, hi := 0, len(rows)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		idx := rows[mid].attrs.index
		if idx == i {
			return rows[mid]
		}
		if idx < i {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return nil
}
