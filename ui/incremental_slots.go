package ui

import "github.com/linuxsong/ambi/internal/layout"

// Node slots (ADR-016 §6.1). A slot is an element's identity across frames,
// keyed like its layout node: it holds the element's version in the
// presented frame (cur), its version in the frame being built when that
// differs (alt), and its layout node. A node refers to its parent through the
// parent's slot, so a node shared by two frames needs no change when its
// parent is a different version in each: frame.parent resolves the link.
//
// Slots are released only when a frame is committed, so between commits a
// key always names the same slot. Rich text links have no slot (they have no
// layout node and no children).
type nodeSlot struct {
	key      layoutKey
	cur, alt *node
	lid      layout.NodeID
	tree     *layout.Tree // nil before the first layout or after a reset
	sig      measureSignature
	seen     uint64 // last build pass that bound the slot
	// build is the construction data the slot's style, children and
	// measurement were last set from.
	build *nodeBuild
}

// parent returns n's parent in f. Only the presented frame and the frame
// being built resolve parents; older frames' nodes must not be walked up.
func (f *frame) parent(n *node) *node {
	s := n.up
	if s == nil {
		return nil
	}
	if f.work && s.alt != nil {
		return s.alt
	}
	return s.cur
}

// contains reports whether a is n or one of n's ancestors in f.
func (f *frame) contains(a, n *node) bool {
	for p := n; p != nil; p = f.parent(p) {
		if p == a {
			return true
		}
	}
	return false
}

// slotOf returns the slot of n, a node of the frame being built, binding n
// to its slot first when n was born in this pass.
func (b *builder) slotOf(n *node) *nodeSlot {
	// Bindings request their slot after installing attrs, even when a
	// child or an anonymous layer root already needed the slot earlier.
	if n.hasPaintBindings() && len(n.attrs.paint.styles) != 0 && n.buildFlags&nodeStyleProbed == 0 {
		b.probeStyleEffect(n)
	}
	if n.slot != nil {
		return n.slot
	}
	return b.bindNew(n)
}

// bindNew binds n, born in this pass, to its positional or ID slot. It is
// separate from slotOf so that slotOf's bound case inlines.
func (b *builder) bindNew(n *node) *nodeSlot { return b.bindKey(n, b.slotKey(n)) }

// bindKey binds n, born in this pass, to the slot with key.
func (b *builder) bindKey(n *node, key layoutKey) *nodeSlot {
	w := b.w
	if w.verifying() {
		// The verification reference neither reads nor changes the slots.
		n.slot = &nodeSlot{key: key, cur: n}
		return n.slot
	}
	s := w.slots[key]
	if s == nil {
		s = &nodeSlot{key: key}
		w.slots[key] = s
		w.fresh = append(w.fresh, s)
	}
	n.slot = s
	b.bind(n, false)
	return s
}

// bind makes n its slot's version in the frame being built. replace allows
// n to take the place of a node already bound in this pass (a copy).
func (b *builder) bind(n *node, replace bool) {
	s, w := n.slot, b.w
	if s.seen == w.passSeq && !replace && w.verifyIncremental {
		// Register finds duplicate IDs among the nodes it sees; a kept node
		// it does not see binds its slot first (see keepView).
		if v := b.f.version(s); v != nil && v != n && n.id != "" && v.id == n.id {
			b.duplicateIDError(v, n, n.id)
		} else if v != nil && v != n {
			b.errorf("internal: layout key %+v bound twice in a frame (%s and %s)", s.key, describeNode(v), describeNode(n))
		}
	}
	s.seen = w.passSeq
	if s.cur == n {
		s.alt = nil
		return
	}
	if s.alt == nil {
		w.changed = append(w.changed, s)
	}
	s.alt = n
}

// version returns the slot's node in f.
func (f *frame) version(s *nodeSlot) *node {
	if f.work && s.alt != nil {
		return s.alt
	}
	return s.cur
}

// discardVersions drops the versions bound by a pass that will not be
// committed: the presented frame's are all the slots hold again.
func (w *windowRuntime) discardVersions() {
	for _, s := range w.changed {
		s.alt = nil
	}
	clear(w.changed)
	w.changed = w.changed[:0]
	if len(w.dropBuf) != 0 {
		clear(w.dropBuf)
		w.dropBuf = w.dropBuf[:0]
	}
	if len(w.pendingToolbarWarn) != 0 {
		clear(w.pendingToolbarWarn)
		w.pendingToolbarWarn = w.pendingToolbarWarn[:0]
	}
}

// publishVersions makes f's versions current and releases the slots f does
// not use, so that no node of an earlier frame stays reachable through them.
// Alts are dropped when a pass starts, so every slot holding one was bound by
// f. A frame that kept subtrees of the presented frame without binding their
// nodes has the presented nodes it dropped in w.dropBuf: their slots, unless
// bound again, and the slots created since the last commit and left unbound
// are all f does not use. Other frames bound all their nodes, and a sweep of
// every slot finds the unused ones.
func (w *windowRuntime) publishVersions(f *frame) {
	f.work = false
	w.committedPass = f.pass
	if !f.inherited {
		for _, s := range w.slots {
			if frameMetricsEnabled {
				w.metricCount(metricLayoutSlots, 1)
			}
			if s.seen == f.pass {
				if s.alt != nil {
					s.cur, s.alt = s.alt, nil
				}
				continue
			}
			w.releaseSlot(s)
		}
		if len(w.dropBuf) != 0 {
			clear(w.dropBuf)
			w.dropBuf = w.dropBuf[:0]
		}
	} else {
		if frameMetricsEnabled {
			w.metricCount(metricLayoutSlots, len(w.dropBuf)+len(w.changed)+len(w.fresh))
		}
		for _, o := range w.dropBuf {
			if s := o.slot; s != nil && s.cur == o && s.alt == nil {
				w.releaseSlot(s)
			}
		}
		for _, s := range w.changed {
			if s.alt != nil {
				s.cur, s.alt = s.alt, nil
			}
		}
		for _, s := range w.fresh {
			if s.cur == nil && s.alt == nil && w.slots[s.key] == s {
				w.releaseSlot(s)
			}
		}
		clear(w.dropBuf)
		w.dropBuf, f.inherited = w.dropBuf[:0], false
	}
	clear(w.changed)
	w.changed = w.changed[:0]
	clear(w.fresh)
	w.fresh = w.fresh[:0]
	w.pruneToolbarWarnings()
}

func (w *windowRuntime) releaseSlot(s *nodeSlot) {
	if s.tree != nil {
		s.tree.Remove(s.lid)
	}
	s.cur, s.tree, s.build, s.sig = nil, nil, nil, measureSignature{}
	delete(w.slots, s.key)
}
