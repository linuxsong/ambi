package ui

import (
	"fmt"
	"maps"
)

// Kept subtrees and the persistent frame index (ADR-016 §6.1, 2.3c). A reused
// view whose cached subtree is the presented frame's, under the same parent,
// is kept as is: only its root is bound. Its nodes stay bound to their slots
// by the presented frame, and the new frame inherits the presented frame's
// index with its own entries over it. The presented nodes the new frame
// drops are found from the presented root, descending only into nodes the
// new frame does not have; committing the frame releases their slots.

// canKeepView reports whether the reuse of c can keep its subtree as is.
// Only the first pass after a commit keeps: until then the layout nodes of
// the presented frame's slots are as that frame left them, while a pass that
// was not committed (a relayout, a failed or skipped frame) may have laid out
// other versions in them.
func (b *builder) canKeepView(c *viewBuildCache, parent *node) bool {
	n, w := c.root, b.w
	return w.passSeq == w.committedPass+1 && w.presented != nil && n.slot != nil && n.slot.cur == n &&
		n.slot.tree == b.tree && n.up == b.slotOf(parent)
}

// keepView makes c's subtree, the presented frame's, part of the new frame.
// Only the root is bound. The IDs and Refs of the subtree, root included,
// are inherited with the presented frame's index (inheritIndex), which
// reports those this pass registered again; a node binding a kept slot is
// found here or by checkKept.
func (b *builder) keepView(c *viewBuildCache) *node {
	n, w := c.root, b.w
	if n.slot.seen == w.passSeq {
		// Another node took the root's place in this pass.
		b.collision()
		return nil
	}
	if frameMetricsEnabled {
		w.metricCount(metricReused, 1)
	}
	b.bind(n, false)
	b.kept = append(b.kept, c)
	b.shared = append(b.shared, c) // place may copy the subtree
	w.keptViews++
	if c.hasFlag(viewBuildPrivate) {
		b.markPrivate()
	}
	if c.hasFlag(viewBuildHasSourceImages) {
		b.markSourceImages()
	}
	if c.hasFlag(viewBuildHasVectorIcons) {
		b.markVectorIcons()
	}
	if c.hasFlag(viewBuildHasToolbars) {
		b.collectViewToolbars(c, nil)
	}
	if c.hasFlag(viewBuildHasThemeScopes) {
		b.restoreThemeScopes(c, nil)
	}
	if c.hasFlag(viewBuildHasImages) {
		b.markImages()
		if e := imageResizes.Load(); c.imageEpoch != e {
			b.refreshViewImages(c)
			c.imageEpoch = e
		} else if w.verify != nil && !w.verify.replaying {
			b.recordVerifyKeptImages(c)
		}
	}
	if w.verifyIncremental && !b.verifyKept(c, n) {
		return nil
	}
	return n
}

// refreshViewImages reconnects the images of c and of the views within it.
// The views within have their own epochs, which stay behind: they are
// refreshed again when reused on their own, which is harmless.
func (b *builder) refreshViewImages(c *viewBuildCache) {
	if !c.hasFlag(viewBuildHasImages) {
		return
	}
	b.refreshImages(c.images)
	for _, d := range c.views {
		b.refreshViewImages(d)
	}
}

func (b *builder) recordVerifyKeptImages(c *viewBuildCache) {
	if c == nil || !c.hasFlag(viewBuildHasImages) || b.w.verify == nil || b.w.verify.replaying {
		return
	}
	b.recordVerifyImageSlots(c.images)
	for _, d := range c.views {
		b.recordVerifyKeptImages(d)
	}
}

func (b *builder) recordVerifyImageSlots(images []*nodeSlot) {
	p := b.w.verify
	for _, s := range images {
		n := s.cur
		if n == nil || n.sourceImage || n.img == nil {
			continue
		}
		if s.sig.kind == kindImage {
			p.recordImageSize(n.img, s.sig.imageW, s.sig.imageH)
		} else {
			w, h := n.img.Size()
			p.recordImageSize(n.img, w, h)
		}
	}
}

// refreshImages reconnects images whose size may have changed since their
// layout (ImageData.Update needs no Render).
func (b *builder) refreshImages(images []*nodeSlot) {
	for _, s := range images {
		if s.cur != nil {
			b.refreshLayout(s.cur, false)
		}
	}
}

// markImages records an ImageData node in the view builds containing it, so
// kept subtrees and path rebuilds ignore imageResizes when a subtree has no
// direct ImageData nodes.
func (b *builder) markImages() {
	b.markBuildFlag(viewBuildHasImages)
}

// markPrivate records a Private node in the frame and in the view builds
// containing it, so that keeping their subtrees records it too.
func (b *builder) markPrivate() {
	b.f.private = true
	b.markBuildFlag(viewBuildPrivate)
}

// collision handles a node of the presented frame that the new frame has
// twice: kept, and bound to a node of this pass. Keeping assumed the subtree
// is not elsewhere in the frame, so the pass is built again without keeping
// (ADR-016 §6.1, 2.3d), which reports a duplicate ID. The builds still to
// finish in this pass are not installed (see failed).
func (b *builder) collision() {
	b.restart = true
}

// failed reports a pass whose builds are not installed: an error, or a
// restart whose builds may contain an incomplete output.
func (b *builder) failed() bool {
	return len(b.errs) != 0 || b.restart || b.w.closed
}

// checkKept runs before the main layout when the pass kept subtrees or
// rebuilt views by paths, and again once layers and toasts are built. Kept
// nodes are not bound, so a node of this pass with the same ID binds the same
// slot without noticing; laid out, the shared layout node would get two
// parents, or become its own ancestor. keepView and the kept roots' check
// here cover the roots; this finds the presented nodes, within kept subtrees
// or below the copies on paths but for the outputs built again, whose slots
// hold another version. A kept root's slot may hold only the copy place makes
// of it. Each run checks the slots changed since the last, but for those
// place changed: it copies only nodes the frame has (see buildPassUnchecked).
func (b *builder) checkKept() bool {
	if len(b.kept) == 0 && len(b.pathBuilt) == 0 {
		return true
	}
	for _, c := range b.kept {
		if s := c.root.slot; s.alt != nil && s.alt != c.root {
			b.collision()
			return false
		}
	}
	w := b.w
	pass, changed := w.passSeq, w.changed[b.keptChecked:]
	b.keptChecked = len(w.changed)
	for _, s := range changed {
		o := s.cur
		if o == nil || s.alt == nil || b.pathCopies[o] == s.alt {
			continue
		}
		// o's slot holds another version: a collision if the nearest
		// ancestor of o the new frame binds has o's subtree, bound as
		// itself (a kept root), or a copy on a path (rebuildPath) whose
		// presented child x, o or an ancestor of it, is no output built
		// again (pathOut). A layer root's parent link names its anchor:
		// layers are never kept.
		for x := o; x.layer == nil && x.up != nil; {
			a := x.up.cur
			if a == nil {
				break
			}
			if p := a.slot; p != nil && p.seen == pass {
				if p.alt == nil {
					b.collision()
					return false
				}
				if _, out := b.pathOut[x]; !out && b.pathCopies[a] == p.alt {
					b.collision()
					return false
				}
				break
			}
			x = a
		}
	}
	return true
}

// inheritIndex completes the index and Refs of a frame that kept subtrees of
// the presented frame p, reporting duplicate IDs and Refs, and lists the
// nodes of p it dropped.
func (b *builder) inheritIndex(p *frame) {
	w, f := b.w, b.f
	// The nodes of p not in f. A node f has keeps its subtree: kept subtrees
	// are p's as they were, and place copies shared subtrees whole.
	prevDropLen := len(w.dropBuf)
	dropped := w.dropBuf[:0]
	var drop func(o *node)
	drop = func(o *node) {
		dropped = append(dropped, o)
		var v *node // o's version in f
		if s := o.slot; s != nil && s.seen == w.passSeq {
			v = s.alt
		}
		_, spliced := b.splicedParents[o]
		for i, c := range o.children {
			if s := c.slot; s != nil && s.seen == w.passSeq && s.alt == nil {
				continue
			}
			if v != nil {
				if !spliced {
					if i < len(v.children) && v.children[i] == c {
						continue
					}
				} else if _, droppedChild := b.splicedOut[c]; !droppedChild {
					if _, replacedChild := b.pathOut[c]; !replacedChild {
						if c.slot == nil || c.slot.seen != w.passSeq || c.slot.alt == nil {
							continue
						}
					}
				}
			}
			drop(c)
		}
	}
	if s := p.root.slot; s.seen != w.passSeq || s.alt != nil {
		drop(p.root)
	}
	if len(dropped) < prevDropLen {
		clear(dropped[len(dropped):prevDropLen])
	}
	w.dropBuf, f.inherited = dropped, true
	b.inheritSourceImages(p, dropped)
	b.inheritVectorIcons(p, dropped)

	x := p.byID
	over := make(map[string]*node, len(x.over)+len(b.ids))
	maps.Copy(over, x.over)
	count := x.len()
	for _, o := range dropped {
		if o.id == "" || x.get(o.id) != o {
			continue
		}
		if _, ok := x.base[o.id]; ok {
			over[o.id] = nil
		} else {
			delete(over, o.id)
		}
		count--
	}
	for id, n := range b.ids {
		cur, ok := over[id]
		if !ok {
			cur = x.base[id]
		}
		if cur == n {
			continue
		}
		if cur != nil {
			b.duplicateIDError(cur, n, id)
			return
		}
		over[id] = n
		count++
	}
	// base holds the dropped nodes it names until it is built again: build
	// it when the entries over it grow, or when the nodes dropped since it
	// was built outnumber its entries, which bounds what it retains by what
	// the frames had and amortizes the build over the drops.
	idx := nodeIndex{base: x.base, over: over, n: count, dropped: x.dropped + len(dropped)}
	if len(over) > 32+len(x.base)/8 || idx.dropped > 64+count {
		base := make(map[string]*node, count)
		idx.each(func(id string, n *node) { base[id] = n })
		idx = nodeIndex{base: base}
	}
	f.byID = idx

	if len(p.refs) != 0 {
		// A Ref needs an ID: p's Refs on nodes f has are those the index
		// still names.
		refs := make(map[*Ref]*node, len(p.refs)+len(f.refs))
		for r, o := range p.refs {
			if idx.get(o.id) == o {
				refs[r] = o
			}
		}
		for r, n := range f.refs {
			if prev := refs[r]; prev != nil && prev != n {
				b.errorf("Ref attached to two elements, %q and %q: a Ref names one element (in List rows attach it to at most one row)", prev.id, n.id)
				return
			}
			refs[r] = n
		}
		f.refs = refs
	}
}

// verifyKept checks, in the verification mode, that a kept subtree needs
// none of the work a reuse does node by node: each node is its slot's
// presented version with its layout node set from the node's construction
// data, a Private node is recorded by the cache, and no build within it was
// used earlier in the pass (reuse would have built it anew).
func (b *builder) verifyKept(c *viewBuildCache, root *node) bool {
	// A build or node of the subtree used earlier in the pass is a
	// collision, as checkKept finds it: the pass is built again, which
	// reports any duplicate.
	if !b.canShareView(c) {
		b.collision()
		return false
	}
	return b.verifyKeptNode(c, root, nil, root)
}

// verifyKeptNode checks n, a node of c's kept subtree rooted at root, and the
// nodes within it as verifyKept does. Only root may be bound in this pass: a
// nil root, below a path copy (see verifyPath), is not.
func (b *builder) verifyKeptNode(c *viewBuildCache, n, parent, root *node) bool {
	if s := n.slot; s != nil {
		if n != root && s.seen == b.w.passSeq {
			b.collision()
			return false
		}
		if s.cur != n || b.w.slots[s.key] != s || s.tree != b.tree || s.lid != n.lid || s.build != n.nodeBuild {
			b.errorf("internal: kept node %s is not its slot's laid out version", describeNode(n))
			return false
		}
	} else if parent == nil || parent.kind != kindText {
		b.errorf("internal: kept node %s has no slot", describeNode(n))
		return false
	}
	if n.private && !c.hasFlag(viewBuildPrivate) {
		b.errorf("internal: kept node %s is Private, its view build is not", describeNode(n))
		return false
	}
	for _, k := range n.children {
		if !b.verifyKeptNode(c, k, n, root) {
			return false
		}
	}
	return true
}

// verifyFrameIndex checks, in the verification mode, that f's index and
// Refs name exactly f's nodes with IDs and Refs.
func verifyFrameIndex(f *frame) error {
	ids, refs := map[string]*node{}, map[*Ref]*node{}
	var walk func(n *node)
	walk = func(n *node) {
		if n.id != "" && f.byID.get(n.id) == n {
			ids[n.id] = n
		}
		if n.ref != nil && f.refs[n.ref] == n {
			refs[n.ref] = n
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	if f.root != nil {
		walk(f.root)
	}
	var err error
	f.byID.each(func(id string, n *node) {
		if err == nil && ids[id] != n {
			err = fmt.Errorf("ui: incremental verification: window.byID[%q] is not a node of the frame", id)
		}
	})
	if err == nil && len(ids) != f.byID.len() {
		err = fmt.Errorf("ui: incremental verification: window.byID has %d entries for %d nodes", f.byID.len(), len(ids))
	}
	for r := range f.refs {
		if err == nil && refs[r] == nil {
			err = fmt.Errorf("ui: incremental verification: window.refs names a node not in the frame")
		}
	}
	return err
}
