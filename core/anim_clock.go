package core

import "time"

type delayWakeSlot uint8

const (
	delaySlotReconcile delayWakeSlot = iota
	delaySlotPaint
	delaySlotCanvas
	delaySlotTransition
)

type delayWakeRec struct {
	reconcileAt  time.Time
	paintAt      time.Time
	canvasAt     time.Time
	transitionAt time.Time
}

func minNonZeroTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() || a.Before(b) {
		return a
	}
	return b
}

func (r delayWakeRec) earliest() time.Time {
	t := minNonZeroTime(r.reconcileAt, r.paintAt)
	t = minNonZeroTime(t, r.canvasAt)
	return minNonZeroTime(t, r.transitionAt)
}

// animClockState tracks active FrameClock consumers (via stillMoving) and delay
// wake deadlines across 4 orthogonal slots for one treeStore.
// All fields are UI-thread exclusive and never mutated under VerifyReadOnly or verify arenas.
type animClockState struct {
	reconcileIDs         map[NodeID]struct{}
	paintIDs             map[NodeID]struct{}
	canvasIDs            map[NodeID]struct{}
	transitionIDs        map[NodeID]struct{}
	scrollbarIDs         map[NodeID]struct{}
	virtualRowSubs       map[*nodeSubscriber]struct{}
	virtualRowDelayWakes map[*nodeSubscriber]time.Time
	delayWakes           map[NodeID]delayWakeRec
	rootReconcile        bool
	rootDelayWake        time.Time
	active               bool
}

func (a *animClockState) hasAnyConsumers() bool {
	return a.rootReconcile ||
		len(a.reconcileIDs) > 0 ||
		len(a.paintIDs) > 0 ||
		len(a.canvasIDs) > 0 ||
		len(a.transitionIDs) > 0 ||
		len(a.scrollbarIDs) > 0 ||
		len(a.virtualRowSubs) > 0
}

func (a *animClockState) reset() {
	clear(a.reconcileIDs)
	clear(a.paintIDs)
	clear(a.canvasIDs)
	clear(a.transitionIDs)
	clear(a.scrollbarIDs)
	clear(a.virtualRowSubs)
	clear(a.virtualRowDelayWakes)
	clear(a.delayWakes)
	a.rootReconcile = false
	a.rootDelayWake = time.Time{}
	a.active = false
}

type canvasDelayEntry struct {
	id NodeID
	at time.Time
}

func (a *animClockState) setRootMoving(moving bool) {
	a.rootReconcile = moving
}

func (a *animClockState) setRootDelayWake(at time.Time) {
	a.rootDelayWake = at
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
	a.setDelayWake(id, delaySlotPaint, time.Time{})
}

func (a *animClockState) clearCanvasNode(id NodeID) {
	if len(a.canvasIDs) > 0 {
		delete(a.canvasIDs, id)
	}
	a.setDelayWake(id, delaySlotCanvas, time.Time{})
}

func (a *animClockState) replaceCanvasDelayWakes(entries []canvasDelayEntry) {
	for id := range a.delayWakes {
		rec := a.delayWakes[id]
		if rec.canvasAt.IsZero() {
			continue
		}
		rec.canvasAt = time.Time{}
		if rec.earliest().IsZero() {
			delete(a.delayWakes, id)
		} else {
			a.delayWakes[id] = rec
		}
	}
	for _, e := range entries {
		if e.id == 0 || e.at.IsZero() {
			continue
		}
		cur := a.delayWakes[e.id]
		a.setDelayWake(e.id, delaySlotCanvas, minNonZeroTime(cur.canvasAt, e.at))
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

func isLiveVirtualScrollHost(n *RenderNode) bool {
	return n != nil && n.flags&flagDead == 0 && n.kind == kindVirtualScroll
}

func (a *animClockState) setVirtualRowDelayWake(sub *nodeSubscriber, at time.Time) {
	if sub == nil {
		return
	}
	if at.IsZero() {
		if len(a.virtualRowDelayWakes) > 0 {
			delete(a.virtualRowDelayWakes, sub)
		}
		return
	}
	if a.virtualRowDelayWakes == nil {
		a.virtualRowDelayWakes = make(map[*nodeSubscriber]time.Time, 4)
	}
	a.virtualRowDelayWakes[sub] = at
}

func (a *animClockState) clearVirtualRowSub(sub *nodeSubscriber) {
	if sub == nil {
		return
	}
	if len(a.virtualRowSubs) > 0 {
		delete(a.virtualRowSubs, sub)
	}
	if len(a.virtualRowDelayWakes) > 0 {
		delete(a.virtualRowDelayWakes, sub)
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
	if len(a.transitionIDs) > 0 {
		delete(a.transitionIDs, id)
	}
	if len(a.scrollbarIDs) > 0 {
		delete(a.scrollbarIDs, id)
	}
	if len(a.delayWakes) > 0 {
		delete(a.delayWakes, id)
	}
}

func (a *animClockState) setTransitionMoving(id NodeID, moving bool) {
	if id == 0 {
		return
	}
	if !moving {
		if len(a.transitionIDs) > 0 {
			delete(a.transitionIDs, id)
		}
		return
	}
	if a.transitionIDs == nil {
		a.transitionIDs = make(map[NodeID]struct{}, 4)
	}
	a.transitionIDs[id] = struct{}{}
}

func (a *animClockState) hasTransition(id NodeID) bool {
	_, ok := a.transitionIDs[id]
	return ok
}

func (a *animClockState) setDelayWake(id NodeID, slot delayWakeSlot, at time.Time) {
	if id == 0 {
		return
	}
	rec, exists := a.delayWakes[id]
	if !exists && at.IsZero() {
		return
	}
	switch slot {
	case delaySlotReconcile:
		rec.reconcileAt = at
	case delaySlotPaint:
		rec.paintAt = at
	case delaySlotCanvas:
		rec.canvasAt = at
	case delaySlotTransition:
		rec.transitionAt = at
	default:
		return
	}
	if rec.earliest().IsZero() {
		if exists {
			delete(a.delayWakes, id)
		}
		return
	}
	if a.delayWakes == nil {
		a.delayWakes = make(map[NodeID]delayWakeRec, 4)
	}
	a.delayWakes[id] = rec
}

func (t *treeStore) isLiveAnimTree() bool {
	return t != nil && !t.arena.isVerifyArena && !t.app.isVerifyReadOnly()
}

func (t *treeStore) canRecordAnimState() bool {
	return t != nil && (t.arena.isVerifyArena || !t.app.isVerifyReadOnly())
}

// markAnimationConsumersDirty invalidates every live FrameClock consumer recorded
// on t so the upcoming frame re-evaluates them at the new pipeline frame time.
func (t *treeStore) markAnimationConsumersDirty() {
	if !t.isLiveAnimTree() {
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
		if n.cold.buildSub.kind == subPostLayout {
			t.markDirty(n, dirtyPostLayout)
		} else {
			t.markDirty(n, dirtyReconcile)
		}
	}
	for id := range a.paintIDs {
		n := t.arena.resolve(id)
		if n == nil {
			delete(a.paintIDs, id)
			continue
		}
		sub := n.paintSubscriber()
		if sub == nil || !n.hasPaintBindings() {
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
	for id := range a.transitionIDs {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			delete(a.transitionIDs, id)
			continue
		}
		t.markDirty(n, dirtyStyle)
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
		if !isLiveVirtualScrollHost(n) {
			delete(a.virtualRowSubs, sub)
			continue
		}
		sub.state = computedDirty
		t.markDirty(n, dirtyPostLayout)
	}
}

func (t *treeStore) markAllAnimAndDelayConsumersDirty() {
	if !t.isLiveAnimTree() {
		return
	}
	t.markAnimationConsumersDirty()
	a := &t.anim
	if !a.rootDelayWake.IsZero() {
		if t.rootSub != nil {
			t.rootSub.state = computedDirty
		}
		t.fullDirtySeq++
	}
	for id, rec := range a.delayWakes {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			delete(a.delayWakes, id)
			continue
		}
		t.markDelayWakeRecDirty(n, rec)
	}
	for sub := range a.virtualRowDelayWakes {
		if sub == nil {
			delete(a.virtualRowDelayWakes, sub)
			continue
		}
		n := t.arena.resolve(sub.nodeID)
		if !isLiveVirtualScrollHost(n) {
			delete(a.virtualRowDelayWakes, sub)
			continue
		}
		sub.state = computedDirty
		t.markDirty(n, dirtyPostLayout)
	}
}

func (t *treeStore) markDelayWakeRecDirty(n *RenderNode, rec delayWakeRec) {
	if !rec.reconcileAt.IsZero() {
		dirty := dirtyReconcile
		if n.cold != nil && n.cold.buildSub != nil {
			n.cold.buildSub.state = computedDirty
			if n.cold.buildSub.kind == subPostLayout {
				dirty = dirtyPostLayout
			}
		}
		t.markDirty(n, dirty)
	}
	if !rec.paintAt.IsZero() {
		if sub := n.paintSubscriber(); sub != nil {
			sub.state = computedDirty
		}
		t.markDirty(n, dirtyStyle)
	}
	if !rec.canvasAt.IsZero() {
		if n.cold != nil && n.cold.canvas != nil && n.cold.canvas.sub != nil {
			n.cold.canvas.sub.state = computedDirty
		}
		t.markDirty(n, dirtyPaint)
	}
	if !rec.transitionAt.IsZero() {
		t.markDirty(n, dirtyStyle)
	}
}

// earliestVisibleDelayWake returns the earliest delay wake time across all
// visible nodes (including already-expired entries <= now so they are never dropped).
func (t *treeStore) earliestVisibleDelayWake() time.Time {
	if !t.isLiveAnimTree() {
		return time.Time{}
	}
	a := &t.anim
	var earliest time.Time
	if !a.rootDelayWake.IsZero() {
		if root := t.rootNode(); root != nil && root.flags&flagHidden == 0 {
			earliest = a.rootDelayWake
		}
	}
	for id, rec := range a.delayWakes {
		if !isNodeAnimVisible(t.arena.resolve(id)) {
			continue
		}
		earliest = minNonZeroTime(earliest, rec.earliest())
	}
	for sub, at := range a.virtualRowDelayWakes {
		if sub == nil || !isNodeAnimVisible(t.arena.resolve(sub.nodeID)) {
			continue
		}
		earliest = minNonZeroTime(earliest, at)
	}
	return earliest
}

// flushDueDelayWakes clears due (<= now) delay wake slots and marks their
// owning nodes dirty for the upcoming frame. Timer wakes pass includeHidden=false
// so hidden nodes never wake idle windows, while frame start passes true so
// hidden and unhiding nodes stay in lockstep with the full Oracle.
func (t *treeStore) flushDueDelayWakes(now time.Time, includeHidden bool) bool {
	if !t.isLiveAnimTree() {
		return false
	}
	a := &t.anim
	if a.rootDelayWake.IsZero() && len(a.delayWakes) == 0 && len(a.virtualRowDelayWakes) == 0 {
		return false
	}
	fired := false
	if !a.rootDelayWake.IsZero() && !a.rootDelayWake.After(now) {
		root := t.rootNode()
		if includeHidden || (root != nil && root.flags&flagHidden == 0) {
			a.rootDelayWake = time.Time{}
			if t.rootSub != nil {
				t.rootSub.state = computedDirty
			}
			t.fullDirtySeq++
			fired = true
		}
	}
	for id, rec := range a.delayWakes {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			delete(a.delayWakes, id)
			continue
		}
		if !includeHidden && !isNodeAnimVisible(n) {
			continue
		}
		nextRec, nodeFired := t.flushDueNodeDelayWake(n, rec, now)
		if !nodeFired {
			continue
		}
		fired = true
		if nextRec.earliest().IsZero() {
			delete(a.delayWakes, id)
		} else {
			a.delayWakes[id] = nextRec
		}
	}
	for sub, at := range a.virtualRowDelayWakes {
		if sub == nil {
			delete(a.virtualRowDelayWakes, sub)
			continue
		}
		n := t.arena.resolve(sub.nodeID)
		if !isLiveVirtualScrollHost(n) {
			delete(a.virtualRowDelayWakes, sub)
			continue
		}
		if !includeHidden && !isNodeAnimVisible(n) {
			continue
		}
		if !at.IsZero() && !at.After(now) {
			delete(a.virtualRowDelayWakes, sub)
			sub.state = computedDirty
			t.markDirty(n, dirtyPostLayout)
			fired = true
		}
	}
	return fired
}

func (t *treeStore) flushDueNodeDelayWake(n *RenderNode, rec delayWakeRec, now time.Time) (delayWakeRec, bool) {
	fired := false
	if !rec.reconcileAt.IsZero() && !rec.reconcileAt.After(now) {
		rec.reconcileAt = time.Time{}
		dirty := dirtyReconcile
		if n.cold != nil && n.cold.buildSub != nil {
			n.cold.buildSub.state = computedDirty
			if n.cold.buildSub.kind == subPostLayout {
				dirty = dirtyPostLayout
			}
		}
		t.markDirty(n, dirty)
		fired = true
	}
	if !rec.paintAt.IsZero() && !rec.paintAt.After(now) {
		rec.paintAt = time.Time{}
		if sub := n.paintSubscriber(); sub != nil {
			sub.state = computedDirty
		}
		t.markDirty(n, dirtyStyle)
		fired = true
	}
	if !rec.canvasAt.IsZero() && !rec.canvasAt.After(now) {
		rec.canvasAt = time.Time{}
		if n.cold != nil && n.cold.canvas != nil && n.cold.canvas.sub != nil {
			n.cold.canvas.sub.state = computedDirty
		}
		t.markDirty(n, dirtyPaint)
		fired = true
	}
	if !rec.transitionAt.IsZero() && !rec.transitionAt.After(now) {
		rec.transitionAt = time.Time{}
		t.markDirty(n, dirtyStyle)
		fired = true
	}
	return rec, fired
}

func isNodeAnimVisible(n *RenderNode) bool {
	return n != nil && n.flags&(flagDead|flagHidden) == 0 && !nodeInInactiveOverlay(n) && !nodeInPausedFallback(n)
}

// reconcileAnimatingState recomputes treeStore.anim.active strictly read-only
// without mutating dirty flags or allocating memory.
func (t *treeStore) reconcileAnimatingState(root *RenderNode) {
	if !t.isLiveAnimTree() {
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
	for id := range a.transitionIDs {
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
