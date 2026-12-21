package ui

import (
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

// Sharing reused view subtrees between frames (D106). A shared subtree keeps
// the geometry and caches computed for the presented frame; place verifies
// that geometry and copies the subtree when it no longer holds.

// placeShared places the shared child i of parent. It keeps the subtree's
// geometry when place would compute the same, applying place's state
// effects and frame lists, and otherwise places a copy.
func (b *builder) placeShared(parent *node, i int, origin Point, zoom float32, clip Rect, collapsed bool, pinCtx *tablePinContext) {
	n := parent.children[i]
	b.scrollBuf, b.sizeBuf = b.scrollBuf[:0], b.sizeBuf[:0]
	same := n.collapsed == (collapsed || b.tree.Collapsed(n.lid)) && b.keepsPlacement(n, origin, zoom, clip, pinCtx)
	if same {
		if frameMetricsEnabled {
			b.w.metricCount(metricPlaceSkipped, 1)
		}
		if b.w.verifyIncremental {
			b.verifyKeptPlacement(n, origin, zoom, clip, collapsed, pinCtx)
		}
	} else {
		if frameMetricsEnabled {
			b.w.metricCount(metricRechecked, 1)
		}
		same = b.samePlacement(n, origin, zoom, clip, collapsed, pinCtx)
	}
	if same {
		for _, s := range b.scrollBuf {
			st := b.state(s.id)
			st.setLastMaxY(s.scrollMax.Y)
			st.setScroll(s.scroll)
			st.setViewport(s.viewport(b.scale))
		}
		b.f.sizeWatch = append(b.f.sizeWatch, b.sizeBuf...)
		return
	}
	cp := b.copyShared(nil, n)
	b.ownChildren(parent)
	parent.children[i] = cp
	b.placeNodeWithPin(cp, origin, zoom, clip, collapsed, pinCtx)
}

// keepsPlacement reports, without visiting n's subtree, that place would
// compute its current geometry: n is the presented frame's version, which
// was placed with the layouts of that frame's Compute; neither n's origin and
// clip nor its subtree's layouts and structure changed since (see
// layout.Tree.ChangedSince, which also reports a layout node removed or
// created anew); and the scroll containers within, found through the subtree
// summaries, would keep their scroll geometry. It collects them, and the
// elements with OnSizeChange, as samePlacement does. Shared nodes not the presented ones (a pass that was
// not committed built them) are left to samePlacement, as are any laid out
// in the layer tree, whose layouts are not stamped against the frame's.
// Verification's reference builds share no nodes, and a current node's
// layout handle is its slot's, in the frame's tree (see verifyFrameIndex).
func (b *builder) keepsPlacement(n *node, origin Point, zoom float32, clip Rect, pinCtx *tablePinContext) bool {
	if pinCtx != nil {
		return false
	}
	w := b.w
	if s := n.slot; s == nil || s.cur != n || b.tree != w.tree || w.presented == nil || n.sub&subDone == 0 ||
		n.clip != clip || n.zoom != zoom || w.tree.ChangedSince(n.lid, w.presented.layoutGen) {
		return false
	}
	if n.bounds != placedBounds(origin, zoom, w.tree.Layout(n.lid)) {
		return false
	}
	if n.sub&subScroll != 0 && !b.sameScrollers(n) {
		return false
	}
	if n.sub&subWatch != 0 {
		b.addSizeWatchers(n)
	}
	return true
}

// sameScrollers checks the scroll containers in n's subtree, whose layouts,
// origins and clips keepsPlacement found unchanged.
func (b *builder) sameScrollers(n *node) bool {
	if n.scrollable && !b.sameScroll(n, b.tree.Layout(n.lid), n.isHidden()) {
		return false
	}
	if n.below&subScroll != 0 {
		for _, c := range n.children {
			if c.sub&subScroll != 0 && !b.sameScrollers(c) {
				return false
			}
		}
	}
	return true
}

// addSizeWatchers collects the elements with OnSizeChange in n's subtree, in
// document order; n.sub has subWatch.
func (b *builder) addSizeWatchers(n *node) {
	if n.collapsed {
		return
	}
	if n.observer.hasSize() {
		b.sizeBuf = append(b.sizeBuf, n)
	}
	if n.below&subWatch != 0 {
		for _, c := range n.children {
			if c.sub&subWatch != 0 {
				b.addSizeWatchers(c)
			}
		}
	}
}

// verifyKeptPlacement checks a subtree keepsPlacement kept against
// samePlacement, which visits every node.
func (b *builder) verifyKeptPlacement(n *node, origin Point, zoom float32, clip Rect, collapsed bool, pinCtx *tablePinContext) {
	kept, sized := len(b.scrollBuf), len(b.sizeBuf)
	if !b.samePlacement(n, origin, zoom, clip, collapsed, pinCtx) {
		b.errorf("internal: placement of %s kept, but it changed", describeNode(n))
	} else if !slices.Equal(b.scrollBuf[:kept], b.scrollBuf[kept:]) {
		b.errorf("internal: placement of %s kept with scroll containers %d, not %d", describeNode(n), kept, len(b.scrollBuf)-kept)
	} else if !slices.Equal(b.sizeBuf[:sized], b.sizeBuf[sized:]) {
		b.errorf("internal: placement of %s kept with OnSizeChange elements %d, not %d", describeNode(n), sized, len(b.sizeBuf)-sized)
	}
	b.scrollBuf, b.sizeBuf = b.scrollBuf[:kept], b.sizeBuf[:sized]
}

// keepChildren keeps the geometry of all the children of the plain scroll
// container n, laid out from origin at zoom, without visiting each
// (ADR-096, D3585): n shares the children of its presented version (lend),
// which placed them from the same origin in its content space, and their
// layouts have not changed since. As placeShared does for each kept child,
// it applies place's state effects and frame lists, for the children its
// children summary lists (childSummary.effects). It reports false, having
// changed nothing, when one of their scroll containers would change, or n
// has no summary for its children.
func (b *builder) keepChildren(n *node, origin Point, zoom float32, pinCtx *tablePinContext) bool {
	if pinCtx != nil && pinCtx.table == n || b.f.hasPinnedTable(n) {
		return false
	}
	w := b.w
	s := n.slot
	if s == nil || b.tree != w.tree || w.presented == nil || w.presented.scale != b.scale {
		return false
	}
	old := s.cur
	if old == nil || old == n || old.collapsed != n.collapsed || old.sub&subDone == 0 || !old.plainScroller() || !sameSlice(old.children, n.children) {
		return false
	}
	if o, z := old.childOrigin(b.scale); o != origin || z != zoom || w.tree.ChangedSince(n.lid, w.presented.layoutGen) {
		return false
	}
	st := b.w.states[n.id]
	if st == nil {
		return false
	}
	cs := st.scroller.summaryOf(n.children)
	if cs == nil {
		return false
	}
	b.scrollBuf, b.sizeBuf = b.scrollBuf[:0], b.sizeBuf[:0]
	for _, i := range cs.effects {
		c := n.children[i]
		if c.sub&subScroll != 0 && !b.sameScrollers(c) {
			return false
		}
		if c.sub&subWatch != 0 {
			b.addSizeWatchers(c)
		}
	}
	if frameMetricsEnabled {
		b.w.metricCount(metricPlaceSkipped, len(n.children))
	}
	if w.verifyIncremental {
		b.verifyKeptChildren(n, origin, zoom, pinCtx)
	}
	for _, s := range b.scrollBuf {
		st := b.state(s.id)
		st.setLastMaxY(s.scrollMax.Y)
		st.setScroll(s.scroll)
		st.setViewport(s.viewport(b.scale))
	}
	b.f.sizeWatch = append(b.f.sizeWatch, b.sizeBuf...)
	w.keptGroups++
	return true
}

// verifyKeptChildren checks the children keepChildren kept against
// samePlacement, which visits every node.
func (b *builder) verifyKeptChildren(n *node, origin Point, zoom float32, pinCtx *tablePinContext) {
	kept, sized := len(b.scrollBuf), len(b.sizeBuf)
	for _, c := range n.children {
		if !b.samePlacement(c, origin, zoom, contentClip, n.collapsed, pinCtx) {
			b.errorf("internal: placement of the children of %s kept, but %s changed", describeNode(n), describeNode(c))
			break
		}
	}
	if !slices.Equal(b.scrollBuf[:kept], b.scrollBuf[kept:]) {
		b.errorf("internal: placement of the children of %s kept with scroll containers %d, not %d", describeNode(n), kept, len(b.scrollBuf)-kept)
	} else if !slices.Equal(b.sizeBuf[:sized], b.sizeBuf[sized:]) {
		b.errorf("internal: placement of the children of %s kept with OnSizeChange elements %d, not %d", describeNode(n), sized, len(b.sizeBuf)-sized)
	}
	b.scrollBuf, b.sizeBuf = b.scrollBuf[:kept], b.sizeBuf[:sized]
}

// keptOverflow returns the version of the scroll container n placed in the
// presented frame, when its overflow, which scrollGeometry measures from
// the children's layouts, still holds (ADR-096, D3585): n is that version
// or shares its children (lend), with the same overflow styles, and the
// layouts in its subtree have not changed since.
func (b *builder) keptOverflow(n *node) *node {
	w := b.w
	s := n.slot
	if s == nil || b.tree != w.tree || w.presented == nil {
		return nil
	}
	old := s.cur
	if old == nil || old.sub&subDone == 0 || old.isHidden() || !old.scrollable || !sameSlice(old.children, n.children) ||
		old.style.overflowX != n.style.overflowX || old.style.overflowY != n.style.overflowY ||
		old.style.direction != n.style.direction || old.ts.layoutDirection != n.ts.layoutDirection ||
		w.tree.ChangedSince(n.lid, w.presented.layoutGen) {
		return nil
	}
	return old
}

// samePlacement reports whether place would compute n's current geometry. It
// collects the scroll containers whose state place would write and the
// elements with OnSizeChange place would list.
func (b *builder) samePlacement(n *node, origin Point, zoom float32, clip Rect, collapsed bool, pinCtx *tablePinContext) bool {
	if pinCtx != nil {
		return false
	}
	nodeCollapsed := collapsed || b.tree.Collapsed(n.lid)
	l := b.tree.Layout(n.lid)
	if n.list != nil || n.collapsed != nodeCollapsed || n.clip != clip || n.zoom != zoom || n.bounds != placedBounds(origin, zoom, l) {
		return false
	}
	childClip := n.childClip(clip)
	hidden := n.hidden || nodeCollapsed
	if n.scrollable && !b.sameScroll(n, l, hidden) {
		return false
	}
	if !nodeCollapsed && n.observer.hasSize() {
		b.sizeBuf = append(b.sizeBuf, n)
	}
	if n.kind == kindText {
		if !hidden && (n.para == nil || b.textWrapWidth(n) != n.paraWrapW) {
			return false
		}
		// Links depend only on the text's paragraph, bounds and clip.
		return true
	}
	co, cz := n.childOrigin(b.scale)
	for _, c := range n.children {
		if !b.samePlacement(c, co, cz, childClip, nodeCollapsed, nil) {
			return false
		}
	}
	return true
}

// sameScroll reports whether place would keep the scroll geometry of the
// scroll container n, laid out as l, and collects it.
func (b *builder) sameScroll(n *node, l layout.Layout, hidden bool) bool {
	if hidden {
		return true // place leaves the hidden container's remembered scroll state alone
	}
	var scroll Point
	var lastMaxY float32
	if st := b.w.states[n.id]; st != nil {
		scroll, lastMaxY = st.scroll, st.lastMaxY
	}
	g := b.scrollGeometry(n, l, scroll, lastMaxY)
	if g.content != n.contentSize || g.max != n.scrollMax || g.min != n.scrollMin || g.scroll != n.scroll {
		return false
	}
	b.scrollBuf = append(b.scrollBuf, n)
	return true
}

// copyShared copies a shared subtree into the new frame, keeping its
// geometry and paragraphs for place to update. The copies keep the slots, so
// parent links need no change. As with builds (D105), each view's nodes get
// their own exactly sized page so that a later rebuild of one view cannot
// leave its copies pinned by another view's.
func (b *builder) copyShared(pages *nodePages[node], old *node) *node {
	if b.sharedRoots == nil {
		// The views within the shared builds: a kept build's are not
		// visited, and their roots must follow the copies too (cacheValid).
		b.sharedRoots = make(map[*node][]*viewBuildCache, len(b.shared))
		for _, c := range b.shared {
			b.indexSharedRoots(c)
		}
	}
	caches := b.sharedRoots[old]
	if pages == nil || len(caches) != 0 || old.memo != nil {
		pages = &nodePages[node]{left: b.ownNodes(old, true)}
	}
	n := pages.take()
	*n = *old
	n.reborn(b.w.passSeq)
	n.hits = nil
	if n.slot != nil {
		b.bind(n, true)
	}
	// The copy replaces old, which only a kept subtree leaves unregistered.
	if n.id != "" {
		if cur := b.ids[n.id]; cur != nil && cur != old {
			b.duplicateIDError(cur, n, n.id)
		}
		b.ids[n.id] = n
	}
	if r := n.ref; r != nil {
		if cur := b.f.refs[r]; cur != nil && cur != old {
			b.errorf("Ref attached to two elements, %q and %q: a Ref names one element (in List rows attach it to at most one row)", cur.id, n.id)
		}
		if b.f.refs == nil {
			b.f.refs = map[*Ref]*node{}
		}
		b.f.refs[r] = n
	}
	for _, c := range caches {
		c.root = n
	}
	if len(old.children) != 0 && old.plainScroller() {
		// Its children keep their content coordinates when only its offset
		// changed (ADR-096): place keeps or copies each of them.
		b.lend(n)
		return n
	}
	if len(old.children) != 0 {
		n.children = make([]*node, len(old.children))
		for i, c := range old.children {
			n.children[i] = b.copyShared(pages, c)
		}
	}
	return n
}

func (b *builder) indexSharedRoots(c *viewBuildCache) {
	if c.root != nil {
		b.sharedRoots[c.root] = append(b.sharedRoots[c.root], c)
	}
	for _, d := range c.views {
		b.indexSharedRoots(d)
	}
}

// lend records that n, a copy, shares its presented version's children
// slice. A slice two versions share is never written in place: ownChildren
// gives n its own first (D3586).
func (b *builder) lend(n *node) {
	if b.lent == nil {
		b.lent, b.w.lentBuf = b.w.lentBuf, nil
		if b.lent == nil {
			b.lent = make(map[*node]struct{})
		}
	}
	b.lent[n] = struct{}{}
}

// ownChildren gives n its own children slice if it shares its presented
// version's (lend), before one of them is replaced.
func (b *builder) ownChildren(n *node) {
	if _, ok := b.lent[n]; ok {
		n.children = slices.Clone(n.children)
		delete(b.lent, n)
	}
}

// ownNodes counts the nodes copyShared copies in n's subtree: those outside
// nested view and memo roots, and not within a scroll container that lends
// its children (lend).
func (b *builder) ownNodes(n *node, root bool) int {
	if !root && (len(b.sharedRoots[n]) != 0 || n.memo != nil) {
		return 0
	}
	count := 1
	if n.plainScroller() {
		return count
	}
	for _, c := range n.children {
		count += b.ownNodes(c, false)
	}
	return count
}
