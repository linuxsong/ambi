package ui

// OnSizeChange calls fn with the element's size after layout, before the
// frame is painted: when the element first appears and whenever its size
// changes. If fn changes state, the frame is built again before it is
// shown, so the first frame already reflects it (for example a view fitted
// to its container). The size is the border box in logical pixels as laid
// out, rounded to device pixels like Painter.Size; moving the element or
// changing a ContentTransform around it does not call fn, and hiding it
// reports a zero size. The element needs an ID.
//
// Building again is bounded: if sizes keep changing, the frame is shown and
// fn is called after it, so the change shows in the next frame.
func (d *DivElement) OnSizeChange(fn func(cx *Cx, size Size)) *DivElement {
	if fn == nil {
		d.setSizeObserver(nil)
		return d
	}
	d.setSizeObserver(&sizeObserver{report: fn})
	return d
}

func (d *DivElement) setSizeObserver(o *sizeObserver) {
	if o == nil {
		if d.observer != nil {
			d.observer.size = nil
			if d.observer.vis == nil {
				d.observer = nil
			}
		}
		return
	}
	if d.observer == nil {
		d.observer = &geometryObserver{}
	}
	d.observer.size = o
}

type sizeObserver struct {
	report func(*Cx, Size)
	// differs compares the published value to this pass's geometry. Its owner
	// must lower through frameLowerable on every frame so a fresh observation
	// uses the value saved by report. Corrections mark the window dirty
	// without invalidating the owning view.
	differs func(Size) bool
}

func (o *sizeObserver) changed(last *elemState, size Size) bool {
	if o.differs != nil {
		return o.differs(size)
	}
	return last == nil || !last.sizeSeen || last.size != size
}

// sizeChanged reports whether an element of watchers is not the size last
// reported to its OnSizeChange. It reads state without creating it: the
// build calls it after layout.
func (w *windowRuntime) sizeChanged(watchers []*node) bool {
	for _, n := range watchers {
		o := n.observer.size
		if o.differs == nil && w.sizeOwners[n.id] != n.owner {
			return true
		}
		if o.changed(w.states[n.id], n.localSize(w.scale)) {
			return true
		}
	}
	return false
}

// reportSizes calls OnSizeChange synchronously for the elements of watchers
// whose size is not the one last reported.
func (w *windowRuntime) reportSizes(watchers []*node) {
	domain := w.app.values
	before := domain.writes
	w.reportSizesTo(watchers, false)
	if w.closed {
		return
	}
	if domain.hasPendingDerived() {
		w.stabilizeDerived()
		if w.closed {
			return
		}
	}
	if domain.writes == before {
		return
	}
	// A reader's first subscriptions are not linked until commit. Recheck
	// the candidate reads before the next layout pass can reuse its output.
	for _, r := range w.values.pending {
		if w.closed {
			return
		}
		for _, read := range r.next {
			cause := causeValueSet
			if read.dep != nil {
				pullCondInput(read.dep, domain)
				cause = causeDerived
			}
			if read.source.version != read.version {
				r.invalidate("", cause)
				break
			}
		}
	}
}

// reportSizesTo runs OnSizeChange handlers, queuing user callbacks during
// internal commit reconciliation when deferNotify is true.
func (w *windowRuntime) reportSizesTo(watchers []*node, deferNotify bool) {
	deferNotify = deferNotify && w.commitPhaseKind() == phaseInternal
	scale := w.scale
	if deferNotify && w.presented != nil {
		scale = w.presented.scale
	}
	for _, n := range watchers {
		if w.closed {
			return
		}
		size := n.localSize(scale)
		o := n.observer.size
		if o.differs != nil {
			if o.differs(size) {
				o.report(w.nodeContext(n), size)
				if w.closed {
					return
				}
				w.markDirtyPaired()
			}
			continue
		}
		st := w.state(n.id)
		ownerChanged := w.sizeOwners[n.id] != n.owner
		if !ownerChanged && !o.changed(st, size) {
			continue
		}
		st.size, st.sizeSeen = size, true
		if n.owner == nil {
			delete(w.sizeOwners, n.id)
		} else {
			if w.sizeOwners == nil {
				w.sizeOwners = map[string]View{}
			}
			w.sizeOwners[n.id] = n.owner
		}
		if deferNotify {
			w.postCommit = append(w.postCommit, postCommitEvent{
				kind:   postCommitSizeChange,
				id:     n.id,
				owner:  n.owner,
				dir:    n.ts.layoutDirection,
				th:     w.nodeTheme(n),
				size:   size,
				onSize: o.report,
			})
			continue
		}
		o.report(w.nodeContext(n), size)
		if w.closed {
			return
		}
		w.afterHandler(n.owner, causeEvent, n.id)
		if w.closed {
			return
		}
	}
}

// dropSizeOwner removes every size-change owner entry pointing to v so a
// released or rolled-back view is neither retained nor mistaken for a remount.
func (w *windowRuntime) dropSizeOwner(v View) {
	if len(w.sizeOwners) == 0 || v == nil {
		return
	}
	for id, owner := range w.sizeOwners {
		if owner == v {
			delete(w.sizeOwners, id)
		}
	}
}
