package core

// animClockState tracks active FrameClock consumers (via stillMoving) for one treeStore.
// All fields are UI-thread exclusive and never mutated under VerifyReadOnly or verify arenas.
type animClockState struct {
	reconcileIDs   map[NodeID]struct{}
	paintIDs       map[NodeID]struct{}
	canvasIDs      map[NodeID]struct{}
	scrollbarIDs   map[NodeID]struct{}
	virtualRowSubs map[*nodeSubscriber]struct{}
	rootReconcile  bool
	active         bool
}

func (a *animClockState) hasAnyConsumers() bool {
	return a.rootReconcile ||
		len(a.reconcileIDs) > 0 ||
		len(a.paintIDs) > 0 ||
		len(a.canvasIDs) > 0 ||
		len(a.scrollbarIDs) > 0 ||
		len(a.virtualRowSubs) > 0
}

func (a *animClockState) reset() {
	clear(a.reconcileIDs)
	clear(a.paintIDs)
	clear(a.canvasIDs)
	clear(a.scrollbarIDs)
	clear(a.virtualRowSubs)
	a.rootReconcile = false
	a.active = false
}

func (a *animClockState) setRootMoving(moving bool) {
	a.rootReconcile = moving
}

func (a *animClockState) setReconcileMoving(id NodeID, moving bool) {
	if id == 0 {
		return
	}
	if !moving {
		if len(a.reconcileIDs) > 0 {
			delete(a.reconcileIDs, id)
		}
		return
	}
	if a.reconcileIDs == nil {
		a.reconcileIDs = make(map[NodeID]struct{}, 4)
	}
	a.reconcileIDs[id] = struct{}{}
}

func (a *animClockState) setPaintMoving(id NodeID, moving bool) {
	if id == 0 {
		return
	}
	if !moving {
		if len(a.paintIDs) > 0 {
			delete(a.paintIDs, id)
		}
		return
	}
	if a.paintIDs == nil {
		a.paintIDs = make(map[NodeID]struct{}, 4)
	}
	a.paintIDs[id] = struct{}{}
}

func (a *animClockState) clearPaintNode(id NodeID) {
	if len(a.paintIDs) > 0 {
		delete(a.paintIDs, id)
	}
}

func (a *animClockState) clearCanvasNode(id NodeID) {
	if len(a.canvasIDs) > 0 {
		delete(a.canvasIDs, id)
	}
}

func (a *animClockState) setVirtualRowMoving(sub *nodeSubscriber, moving bool) {
	if sub == nil {
		return
	}
	if !moving {
		if len(a.virtualRowSubs) > 0 {
			delete(a.virtualRowSubs, sub)
		}
		return
	}
	if a.virtualRowSubs == nil {
		a.virtualRowSubs = make(map[*nodeSubscriber]struct{}, 4)
	}
	a.virtualRowSubs[sub] = struct{}{}
}

func (a *animClockState) clearVirtualRowSub(sub *nodeSubscriber) {
	if sub != nil && len(a.virtualRowSubs) > 0 {
		delete(a.virtualRowSubs, sub)
	}
}

func (a *animClockState) replaceCanvasMoving(ids []NodeID) {
	if len(ids) == 0 {
		if len(a.canvasIDs) > 0 {
			clear(a.canvasIDs)
		}
		return
	}
	if a.canvasIDs == nil {
		a.canvasIDs = make(map[NodeID]struct{}, len(ids))
	} else {
		clear(a.canvasIDs)
	}
	for _, id := range ids {
		if id != 0 {
			a.canvasIDs[id] = struct{}{}
		}
	}
}

func (a *animClockState) replaceScrollbarMoving(ids []NodeID) {
	if len(ids) == 0 {
		if len(a.scrollbarIDs) > 0 {
			clear(a.scrollbarIDs)
		}
		return
	}
	if a.scrollbarIDs == nil {
		a.scrollbarIDs = make(map[NodeID]struct{}, len(ids))
	} else {
		clear(a.scrollbarIDs)
	}
	for _, id := range ids {
		if id != 0 {
			a.scrollbarIDs[id] = struct{}{}
		}
	}
}

func (a *animClockState) clearNode(id NodeID) {
	if len(a.reconcileIDs) > 0 {
		delete(a.reconcileIDs, id)
	}
	if len(a.paintIDs) > 0 {
		delete(a.paintIDs, id)
	}
	if len(a.canvasIDs) > 0 {
		delete(a.canvasIDs, id)
	}
	if len(a.scrollbarIDs) > 0 {
		delete(a.scrollbarIDs, id)
	}
}

func (t *treeStore) canTrackAnim() bool {
	return t != nil && !t.arena.isVerifyArena && !t.app.isVerifyReadOnly()
}

// markAnimationConsumersDirty invalidates every live FrameClock consumer recorded
// on t so the upcoming frame re-evaluates them at the new pipeline frame time.
func (t *treeStore) markAnimationConsumersDirty() {
	if !t.canTrackAnim() {
		return
	}
	a := &t.anim
	if a.rootReconcile && t.rootSub != nil {
		t.rootSub.state = computedDirty
	}
	for id := range a.reconcileIDs {
		n := t.arena.resolve(id)
		if n == nil || n.cold == nil || n.cold.buildSub == nil {
			delete(a.reconcileIDs, id)
			continue
		}
		n.cold.buildSub.state = computedDirty
		t.markDirty(n, dirtyReconcile)
	}
	for id := range a.paintIDs {
		n := t.arena.resolve(id)
		if n == nil {
			delete(a.paintIDs, id)
			continue
		}
		sub := n.paintSubscriber()
		if sub == nil {
			delete(a.paintIDs, id)
			continue
		}
		sub.state = computedDirty
		t.markDirty(n, dirtyStyle)
	}
	for id := range a.canvasIDs {
		n := t.arena.resolve(id)
		if n == nil || n.cold == nil || n.cold.canvas == nil || n.cold.canvas.paintFn == nil || n.cold.canvas.sub == nil {
			delete(a.canvasIDs, id)
			continue
		}
		n.cold.canvas.sub.state = computedDirty
		t.markDirty(n, dirtyPaint)
	}
	for id := range a.scrollbarIDs {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 || n.flags&flagScrollable == 0 {
			delete(a.scrollbarIDs, id)
			continue
		}
		t.markDirty(n, dirtyPaint)
	}
	for sub := range a.virtualRowSubs {
		if sub == nil {
			delete(a.virtualRowSubs, sub)
			continue
		}
		n := t.arena.resolve(sub.nodeID)
		if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
			delete(a.virtualRowSubs, sub)
			continue
		}
		sub.state = computedDirty
		t.markDirty(n, dirtyPostLayout)
	}
}

func isNodeAnimVisible(n *RenderNode) bool {
	return n != nil && n.flags&(flagDead|flagHidden) == 0 && !nodeInInactiveOverlay(n)
}

// reconcileAnimatingState recomputes treeStore.anim.active strictly read-only
// without mutating dirty flags or allocating memory.
func (t *treeStore) reconcileAnimatingState(root *RenderNode) {
	if !t.canTrackAnim() {
		return
	}
	a := &t.anim
	if a.rootReconcile && root != nil && root.flags&flagHidden == 0 {
		a.active = true
		return
	}
	for id := range a.reconcileIDs {
		if isNodeAnimVisible(t.arena.resolve(id)) {
			a.active = true
			return
		}
	}
	for id := range a.paintIDs {
		if isNodeAnimVisible(t.arena.resolve(id)) {
			a.active = true
			return
		}
	}
	for id := range a.canvasIDs {
		if isNodeAnimVisible(t.arena.resolve(id)) {
			a.active = true
			return
		}
	}
	for id := range a.scrollbarIDs {
		if isNodeAnimVisible(t.arena.resolve(id)) {
			a.active = true
			return
		}
	}
	for sub := range a.virtualRowSubs {
		if sub != nil && isNodeAnimVisible(t.arena.resolve(sub.nodeID)) {
			a.active = true
			return
		}
	}
	a.active = false
}
