package core

import (
	"errors"
	"sync"
	"time"
)

const (
	maxTimersPerTurn            = 256
	maxTimersPerAdvance         = 1024
	maxInternalTimersPerTurn    = 512
	maxInternalTimersPerAdvance = 2048
)

type internalTimerKind uint8

const (
	internalTimerScrollbar internalTimerKind = iota
	internalTimerMotion
	internalTimerEdgeScroll
	internalTimerCaretBlink
	internalTimerTextSelect
)

type timerLimitMask uint8

const (
	timerLimitUser timerLimitMask = 1 << iota
	timerLimitInternal
)

type timerBudgets struct {
	user     int
	internal int
}

func defaultTurnTimerBudgets() timerBudgets {
	return timerBudgets{
		user:     maxTimersPerTurn,
		internal: maxInternalTimersPerTurn,
	}
}

func defaultAdvanceTimerBudgets() timerBudgets {
	return timerBudgets{
		user:     maxTimersPerAdvance,
		internal: maxInternalTimersPerAdvance,
	}
}

var (
	errNoWindowForTimer   = errors.New("core: Cx.After requires a window")
	errTimerLimitExceeded = errors.New("core: timer limit exceeded")
)

// TimerHandle identifies a scheduled timer created by Cx.After.
// TimerHandle is a comparable 16-byte value type whose zero value is safe to Stop.
type TimerHandle struct {
	win *Window
	id  uint64
}

// Stop idempotently cancels the timer identified by h.
// Calling Stop during forbidden frame phases or while producing a frame panics
// with a lifecycle phase error.
func (h TimerHandle) Stop() {
	if h.win == nil || h.id == 0 {
		return
	}
	w := h.win
	checkWindowStateWriteAllowed(w.app, w.pipeline, "TimerHandle.Stop")
	if w.closed {
		return
	}
	w.timers.cancelByID(h.id)
}

// After schedules fn to run on the UI thread after duration d on cx's window clock.
// Negative durations are clamped to 0. Calling After during forbidden frame phases
// or while producing a frame panics with a lifecycle phase error.
func (cx *Cx) After(d time.Duration, fn func(*Cx)) TimerHandle {
	if cx == nil {
		return TimerHandle{}
	}
	if cx.guardExpired("Cx.After") {
		return TimerHandle{}
	}
	app := cx.app
	var p *framePipeline
	if cx.win != nil {
		if app == nil {
			app = cx.win.app
		}
		p = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(app, p, "Cx.After")
	if cx.win == nil {
		if app != nil {
			app.recordAppError(errNoWindowForTimer)
		}
		return TimerHandle{}
	}
	w := cx.win
	if cx.offline != nil || w.closed || w.pipeline == nil || (w.app != nil && !w.app.isAlive()) {
		return TimerHandle{}
	}
	ownerNodeID, ok := resolveTimerOwner(cx, w)
	if !ok || fn == nil {
		return TimerHandle{}
	}
	d = max(0, d)
	at := w.currentNow().Add(d)
	id := w.timers.schedule(w, at, ownerNodeID, fn)
	return TimerHandle{win: w, id: id}
}

func resolveTimerOwner(cx *Cx, w *Window) (NodeID, bool) {
	if cx.scope == nil {
		return 0, true
	}
	slot, ok := cx.scope.(*componentSlot)
	if !ok || slot == nil || slot.unmounted || slot.discarded || slot.ownerTree != w.pipeline.tree || slot.ownerNodeID == 0 {
		return 0, false
	}
	n := w.pipeline.tree.arena.resolve(slot.ownerNodeID)
	if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.comp != slot {
		return 0, false
	}
	return slot.ownerNodeID, true
}

type timerEntry struct {
	id          uint64
	at          time.Time
	ownerNodeID NodeID
	fn          func(*Cx)
}

func timerEntryLess(a, b timerEntry) bool {
	if a.at.Before(b.at) {
		return true
	}
	if b.at.Before(a.at) {
		return false
	}
	return a.id < b.id
}

type internalTimerEntry struct {
	id          uint64
	gen         uint64
	at          time.Time
	kind        internalTimerKind
	key         uint64
	ownerNodeID NodeID
	fn          func(*Window)
}

func internalTimerEntryLess(a, b internalTimerEntry) bool {
	if a.at.Before(b.at) {
		return true
	}
	if b.at.Before(a.at) {
		return false
	}
	return a.id < b.id
}

type dueTimerChoice uint8

const (
	dueTimerNone dueTimerChoice = iota
	dueTimerUser
	dueTimerInternal
)

type timerQueue struct {
	win *Window

	// UI-thread-exclusive min-heaps (user and internal) and drain guard.
	entries              []timerEntry
	internalEntries      []internalTimerEntry
	nextID               uint64
	draining             bool
	drainNow             time.Time
	lastWallHitLimitAt   time.Time
	lastWallHitLimitMask timerLimitMask

	// Wall-clock driver guarded by mu; never nested with App.postMu.
	mu        sync.Mutex
	wallTimer *time.Timer
	wallAt    time.Time
	wallEpoch uint64
	closed    bool
}

func (q *timerQueue) peekNextAt() (time.Time, bool) {
	hasU := len(q.entries) > 0
	hasI := len(q.internalEntries) > 0
	switch {
	case hasU && hasI:
		if q.entries[0].at.Before(q.internalEntries[0].at) {
			return q.entries[0].at, true
		}
		return q.internalEntries[0].at, true
	case hasU:
		return q.entries[0].at, true
	case hasI:
		return q.internalEntries[0].at, true
	default:
		return time.Time{}, false
	}
}

func (q *timerQueue) syncWallTimerIfHeadChanged(prevAt time.Time, hadPrev bool) {
	nextAt, hasNext := q.peekNextAt()
	if hadPrev != hasNext || (hasNext && !prevAt.Equal(nextAt)) {
		q.syncWallTimer()
	}
}

func (q *timerQueue) schedule(w *Window, at time.Time, ownerNodeID NodeID, fn func(*Cx)) uint64 {
	q.win = w
	prevAt, hadPrev := q.peekNextAt()
	q.nextID++
	id := q.nextID
	q.entries = append(q.entries, timerEntry{
		id:          id,
		at:          at,
		ownerNodeID: ownerNodeID,
		fn:          fn,
	})
	q.siftUp(len(q.entries) - 1)
	q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
	return id
}

// scheduleInternalTimer schedules or re-arms in place the internal timer keyed
// by (kind, key), returning the monotonically increasing generation token.
func (q *timerQueue) scheduleInternalTimer(w *Window, kind internalTimerKind, key uint64, at time.Time, ownerNodeID NodeID, fn func(*Window)) uint64 {
	q.win = w
	prevAt, hadPrev := q.peekNextAt()
	q.nextID++
	id := q.nextID
	for i := range q.internalEntries {
		if q.internalEntries[i].kind != kind || q.internalEntries[i].key != key {
			continue
		}
		q.internalEntries[i] = internalTimerEntry{
			id:          id,
			gen:         id,
			at:          at,
			kind:        kind,
			key:         key,
			ownerNodeID: ownerNodeID,
			fn:          fn,
		}
		if !q.siftDownInternal(i) {
			q.siftUpInternal(i)
		}
		q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
		return id
	}
	q.internalEntries = append(q.internalEntries, internalTimerEntry{
		id:          id,
		gen:         id,
		at:          at,
		kind:        kind,
		key:         key,
		ownerNodeID: ownerNodeID,
		fn:          fn,
	})
	q.siftUpInternal(len(q.internalEntries) - 1)
	q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
	return id
}

func (q *timerQueue) pop() timerEntry {
	top := q.entries[0]
	last := len(q.entries) - 1
	q.entries[0] = q.entries[last]
	q.entries[last] = timerEntry{}
	q.entries = q.entries[:last]
	if len(q.entries) > 0 {
		q.siftDown(0)
	}
	return top
}

func (q *timerQueue) removeAt(idx int) {
	last := len(q.entries) - 1
	if idx == last {
		q.entries[last] = timerEntry{}
		q.entries = q.entries[:last]
		return
	}
	q.entries[idx] = q.entries[last]
	q.entries[last] = timerEntry{}
	q.entries = q.entries[:last]
	if !q.siftDown(idx) {
		q.siftUp(idx)
	}
}

func (q *timerQueue) siftUp(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !timerEntryLess(q.entries[i], q.entries[parent]) {
			return
		}
		q.entries[i], q.entries[parent] = q.entries[parent], q.entries[i]
		i = parent
	}
}

func (q *timerQueue) siftDown(i int) bool {
	start := i
	n := len(q.entries)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && timerEntryLess(q.entries[right], q.entries[left]) {
			smallest = right
		}
		if !timerEntryLess(q.entries[smallest], q.entries[i]) {
			break
		}
		q.entries[i], q.entries[smallest] = q.entries[smallest], q.entries[i]
		i = smallest
	}
	return i > start
}

func (q *timerQueue) popInternal() internalTimerEntry {
	top := q.internalEntries[0]
	last := len(q.internalEntries) - 1
	q.internalEntries[0] = q.internalEntries[last]
	q.internalEntries[last] = internalTimerEntry{}
	q.internalEntries = q.internalEntries[:last]
	if len(q.internalEntries) > 0 {
		q.siftDownInternal(0)
	}
	return top
}

func (q *timerQueue) removeInternalAt(idx int) {
	last := len(q.internalEntries) - 1
	if idx == last {
		q.internalEntries[last] = internalTimerEntry{}
		q.internalEntries = q.internalEntries[:last]
		return
	}
	q.internalEntries[idx] = q.internalEntries[last]
	q.internalEntries[last] = internalTimerEntry{}
	q.internalEntries = q.internalEntries[:last]
	if !q.siftDownInternal(idx) {
		q.siftUpInternal(idx)
	}
}

func (q *timerQueue) siftUpInternal(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !internalTimerEntryLess(q.internalEntries[i], q.internalEntries[parent]) {
			return
		}
		q.internalEntries[i], q.internalEntries[parent] = q.internalEntries[parent], q.internalEntries[i]
		i = parent
	}
}

func (q *timerQueue) siftDownInternal(i int) bool {
	start := i
	n := len(q.internalEntries)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && internalTimerEntryLess(q.internalEntries[right], q.internalEntries[left]) {
			smallest = right
		}
		if !internalTimerEntryLess(q.internalEntries[smallest], q.internalEntries[i]) {
			break
		}
		q.internalEntries[i], q.internalEntries[smallest] = q.internalEntries[smallest], q.internalEntries[i]
		i = smallest
	}
	return i > start
}

func (q *timerQueue) cancelByID(id uint64) {
	for i := range q.entries {
		if q.entries[i].id != id {
			continue
		}
		prevAt, hadPrev := q.peekNextAt()
		q.removeAt(i)
		q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
		return
	}
}

func (q *timerQueue) cancelInternalTimer(kind internalTimerKind, key uint64) bool {
	for i := range q.internalEntries {
		if q.internalEntries[i].kind != kind || q.internalEntries[i].key != key {
			continue
		}
		prevAt, hadPrev := q.peekNextAt()
		q.removeInternalAt(i)
		q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
		return true
	}
	return false
}

func (q *timerQueue) hasInternalTimer(kind internalTimerKind, key uint64) bool {
	for i := range q.internalEntries {
		if q.internalEntries[i].kind == kind && q.internalEntries[i].key == key {
			return true
		}
	}
	return false
}

func (q *timerQueue) hasScrollbarIdleTimerAt() (time.Time, bool) {
	for i := range q.internalEntries {
		e := q.internalEntries[i]
		if e.kind == internalTimerScrollbar && e.key == scrollbarIdleTimerKey {
			return e.at, true
		}
	}
	return time.Time{}, false
}

func (q *timerQueue) cancelByOwner(owner NodeID) {
	if owner == 0 || len(q.entries) == 0 {
		return
	}
	prevAt, hadPrev := q.peekNextAt()
	kept := 0
	for i := range q.entries {
		if q.entries[i].ownerNodeID == owner {
			continue
		}
		if kept != i {
			q.entries[kept] = q.entries[i]
		}
		kept++
	}
	if kept == len(q.entries) {
		return
	}
	clear(q.entries[kept:])
	q.entries = q.entries[:kept]
	for i := len(q.entries)/2 - 1; i >= 0; i-- {
		q.siftDown(i)
	}
	q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
}

func (q *timerQueue) cancelInternalByOwner(owner NodeID) {
	if owner == 0 || len(q.internalEntries) == 0 {
		return
	}
	prevAt, hadPrev := q.peekNextAt()
	kept := 0
	for i := range q.internalEntries {
		if q.internalEntries[i].ownerNodeID == owner {
			continue
		}
		if kept != i {
			q.internalEntries[kept] = q.internalEntries[i]
		}
		kept++
	}
	if kept == len(q.internalEntries) {
		return
	}
	clear(q.internalEntries[kept:])
	q.internalEntries = q.internalEntries[:kept]
	for i := len(q.internalEntries)/2 - 1; i >= 0; i-- {
		q.siftDownInternal(i)
	}
	q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
}

func (q *timerQueue) discardDue(limitNow time.Time) {
	dropped := false
	for len(q.entries) > 0 && !q.entries[0].at.After(limitNow) {
		q.pop()
		dropped = true
	}
	if dropped {
		q.syncWallTimer()
	}
}

func (q *timerQueue) discardInternalDue(limitNow time.Time) {
	dropped := false
	for len(q.internalEntries) > 0 && !q.internalEntries[0].at.After(limitNow) {
		q.popInternal()
		dropped = true
	}
	if dropped {
		q.syncWallTimer()
	}
}

func (q *timerQueue) discardDueByMask(limitNow time.Time, mask timerLimitMask) {
	if mask&timerLimitUser != 0 {
		q.discardDue(limitNow)
	}
	if mask&timerLimitInternal != 0 {
		q.discardInternalDue(limitNow)
	}
}

func (q *timerQueue) nextEligibleDue(limitNow time.Time, hitMask timerLimitMask) dueTimerChoice {
	userDue := hitMask&timerLimitUser == 0 && len(q.entries) > 0 && !q.entries[0].at.After(limitNow)
	internalDue := hitMask&timerLimitInternal == 0 && len(q.internalEntries) > 0 && !q.internalEntries[0].at.After(limitNow)
	switch {
	case userDue && internalDue:
		// Same timestamp prioritizes internal timers over user timers.
		if q.entries[0].at.Before(q.internalEntries[0].at) {
			return dueTimerUser
		}
		return dueTimerInternal
	case internalDue:
		return dueTimerInternal
	case userDue:
		return dueTimerUser
	default:
		return dueTimerNone
	}
}

func (q *timerQueue) syncWallTimer() {
	w := q.win
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.manualClock || q.draining {
		return
	}
	nextAt, ok := q.peekNextAt()
	if !ok {
		q.mu.Lock()
		if q.wallTimer != nil {
			q.wallTimer.Stop()
			q.wallTimer = nil
		}
		q.wallAt = time.Time{}
		q.wallEpoch++
		q.mu.Unlock()
		return
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	if q.wallTimer != nil && q.wallAt.Equal(nextAt) {
		q.mu.Unlock()
		return
	}
	if q.wallTimer != nil {
		q.wallTimer.Stop()
		q.wallTimer = nil
	}
	q.wallEpoch++
	epoch := q.wallEpoch
	q.wallAt = nextAt
	delay := max(0, time.Until(nextAt))
	q.wallTimer = time.AfterFunc(delay, func() {
		q.onWallTimerFired(w, epoch)
	})
	q.mu.Unlock()
}

func (q *timerQueue) stopWallDriver() {
	q.mu.Lock()
	if q.wallTimer != nil {
		q.wallTimer.Stop()
		q.wallTimer = nil
	}
	q.wallAt = time.Time{}
	q.wallEpoch++
	q.mu.Unlock()
}

func (q *timerQueue) closeAll() {
	q.mu.Lock()
	q.closed = true
	if q.wallTimer != nil {
		q.wallTimer.Stop()
		q.wallTimer = nil
	}
	q.wallAt = time.Time{}
	q.wallEpoch++
	q.mu.Unlock()

	clear(q.entries)
	q.entries = nil
	clear(q.internalEntries)
	q.internalEntries = nil
	q.lastWallHitLimitAt = time.Time{}
	q.lastWallHitLimitMask = 0
}

func (q *timerQueue) isCurrentWallEpoch(epoch uint64) bool {
	q.mu.Lock()
	ok := !q.closed && epoch == q.wallEpoch
	q.mu.Unlock()
	return ok
}

func (q *timerQueue) onWallTimerFired(w *Window, epoch uint64) {
	q.mu.Lock()
	if q.closed || epoch != q.wallEpoch {
		q.mu.Unlock()
		return
	}
	q.wallTimer = nil
	q.wallAt = time.Time{}
	app := w.app
	q.mu.Unlock()

	if app == nil {
		return
	}
	app.postExternalForWindow(w, func() {
		w.runWallTimerCallback(epoch)
	}, nil)
}

func (w *Window) currentNow() time.Time {
	if w != nil && w.pipeline != nil && w.pipeline.manualClock {
		return w.pipeline.now
	}
	if w != nil && w.timers.draining {
		return w.timers.drainNow
	}
	return time.Now()
}

func (w *Window) animating() bool {
	return w != nil && !w.closed && !w.hidden && w.pipeline != nil && w.pipeline.tree != nil && w.pipeline.tree.anim.active
}

func (w *Window) hasDueTimersNow() bool {
	if w == nil || w.closed || w.pipeline == nil {
		return false
	}
	nextAt, ok := w.timers.peekNextAt()
	return ok && !nextAt.After(w.currentNow())
}

func (w *Window) runWallTimerCallback(epoch uint64) {
	if w == nil || w.closed || w.app == nil || !w.app.isAlive() || w.pipeline == nil || w.pipeline.manualClock {
		return
	}
	if !w.timers.isCurrentWallEpoch(epoch) {
		return
	}
	// LIFO defer order: syncWallTimer runs before wakeIfNeedsNextFrame even on panic.
	defer w.wakeIfNeedsNextFrame()
	defer w.timers.syncWallTimer()

	budgets := defaultTurnTimerBudgets()
	limitNow := w.currentNow()
	if hitMask := w.drainDueTimers(limitNow, &budgets); hitMask != 0 {
		w.timers.lastWallHitLimitAt = limitNow
		w.timers.lastWallHitLimitMask = hitMask
	}
}

func (w *Window) isInternalTimerOwnerLive(ownerNodeID NodeID) bool {
	if ownerNodeID == 0 {
		return true
	}
	if w == nil || w.pipeline == nil || w.pipeline.tree == nil {
		return false
	}
	n := w.pipeline.tree.arena.resolve(ownerNodeID)
	return n != nil && n.flags&flagDead == 0
}

func (w *Window) buildTimerCallbackCx(entry timerEntry) (*Cx, bool) {
	tree := w.pipeline.tree
	baseCx := tree.baseCx()
	baseCx.now = entry.at
	if entry.ownerNodeID == 0 {
		cbCx := *baseCx
		cbCx.readTarget = nil
		cbCx.scope = nil
		cbCx.now = entry.at
		return &cbCx, true
	}
	n := tree.arena.resolve(entry.ownerNodeID)
	if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.comp == nil {
		return nil, false
	}
	slot := n.cold.comp
	if slot.unmounted || slot.discarded {
		return nil, false
	}
	nodeCx := tree.buildNodeCx(n, baseCx)
	cbCx := *nodeCx
	cbCx.readTarget = nil
	cbCx.scope = slot
	cbCx.now = entry.at
	cbCx.layoutDir = n.effectiveLayoutDir()
	return &cbCx, true
}

func (w *Window) drainDueTimers(limitNow time.Time, budgets *timerBudgets) (hitMask timerLimitMask) {
	if w == nil || w.closed || w.pipeline == nil || w.timers.draining {
		return 0
	}
	if nextAt, ok := w.timers.peekNextAt(); !ok || nextAt.After(limitNow) {
		return 0
	}
	if budgets == nil {
		def := defaultTurnTimerBudgets()
		budgets = &def
	}
	w.timers.draining = true
	w.timers.drainNow = limitNow
	completed := false
	defer func() {
		if hitMask != 0 && !w.closed {
			w.timers.discardDueByMask(limitNow, hitMask)
		}
		w.timers.draining = false
		w.timers.drainNow = time.Time{}
		w.timers.syncWallTimer()
		if w.app != nil {
			if completed {
				w.app.flushDirtyCursors()
			} else {
				w.app.wakeWindowsWithPendingSideEffectsSafe()
			}
		}
	}()
	w.app.withPhase(phaseDraining, func() {
		for !w.closed && w.app.isAlive() && w.pipeline != nil {
			switch w.timers.nextEligibleDue(limitNow, hitMask) {
			case dueTimerNone:
				return
			case dueTimerUser:
				if budgets.user <= 0 {
					hitMask |= timerLimitUser
					w.timers.discardDue(limitNow)
					w.reportWindowError(errTimerLimitExceeded)
					continue
				}
				budgets.user--
				entry := w.timers.pop()
				cbCx, ok := w.buildTimerCallbackCx(entry)
				if !ok || entry.fn == nil {
					continue
				}
				entry.fn(cbCx)
			case dueTimerInternal:
				if budgets.internal <= 0 {
					hitMask |= timerLimitInternal
					w.recoverScrollbarIdleTimer(limitNow)
					w.timers.discardInternalDue(limitNow)
					if w.input.editable.drag.active {
						w.input.rearmEditableEdgeScrollAfterDiscard(limitNow)
					}
					w.reportWindowError(errTimerLimitExceeded)
					continue
				}
				budgets.internal--
				entry := w.timers.popInternal()
				if entry.fn == nil || !w.isInternalTimerOwnerLive(entry.ownerNodeID) {
					continue
				}
				entry.fn(w)
			}
		}
	})
	completed = true
	return hitMask
}
