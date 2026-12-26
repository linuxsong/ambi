package core

import (
	"errors"
	"sync"
	"time"
)

const (
	maxTimersPerTurn    = 256
	maxTimersPerAdvance = 1024
)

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

type timerQueue struct {
	win *Window

	// UI-thread-exclusive min-heap and drain guard.
	entries            []timerEntry
	nextID             uint64
	draining           bool
	drainNow           time.Time
	lastWallHitLimitAt time.Time

	// Wall-clock driver guarded by mu; never nested with App.postMu.
	mu        sync.Mutex
	wallTimer *time.Timer
	wallAt    time.Time
	wallEpoch uint64
	closed    bool
}

func (q *timerQueue) peek() (timerEntry, bool) {
	if len(q.entries) == 0 {
		return timerEntry{}, false
	}
	return q.entries[0], true
}

func (q *timerQueue) schedule(w *Window, at time.Time, ownerNodeID NodeID, fn func(*Cx)) uint64 {
	q.win = w
	q.nextID++
	id := q.nextID
	hadHead := len(q.entries) > 0
	var oldHeadID uint64
	if hadHead {
		oldHeadID = q.entries[0].id
	}
	q.entries = append(q.entries, timerEntry{
		id:          id,
		at:          at,
		ownerNodeID: ownerNodeID,
		fn:          fn,
	})
	q.siftUp(len(q.entries) - 1)
	if !hadHead || q.entries[0].id != oldHeadID {
		q.syncWallTimer()
	}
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

func (q *timerQueue) cancelByID(id uint64) {
	for i := range q.entries {
		if q.entries[i].id != id {
			continue
		}
		wasHead := i == 0
		q.removeAt(i)
		if wasHead {
			q.syncWallTimer()
		}
		return
	}
}

func (q *timerQueue) cancelByOwner(owner NodeID) {
	if owner == 0 || len(q.entries) == 0 {
		return
	}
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
	q.syncWallTimer()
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

func (q *timerQueue) syncWallTimer() {
	w := q.win
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.manualClock || q.draining {
		return
	}
	if len(q.entries) == 0 {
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
	nextAt := q.entries[0].at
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
	top, ok := w.timers.peek()
	return ok && !top.at.After(w.currentNow())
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

	budget := maxTimersPerTurn
	limitNow := w.currentNow()
	if w.drainDueTimers(limitNow, &budget) {
		w.timers.lastWallHitLimitAt = limitNow
	}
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

func (w *Window) drainDueTimers(limitNow time.Time, budget *int) (hitLimit bool) {
	if w == nil || w.closed || w.pipeline == nil || w.timers.draining {
		return false
	}
	if top, ok := w.timers.peek(); !ok || top.at.After(limitNow) {
		return false
	}
	w.timers.draining = true
	w.timers.drainNow = limitNow
	defer func() {
		if hitLimit && !w.closed {
			w.timers.discardDue(limitNow)
		}
		w.timers.draining = false
		w.timers.drainNow = time.Time{}
		w.timers.syncWallTimer()
	}()
	w.app.withPhase(phaseDraining, func() {
		for !w.closed && w.app.isAlive() && w.pipeline != nil {
			top, ok := w.timers.peek()
			if !ok || top.at.After(limitNow) {
				return
			}
			if *budget <= 0 {
				hitLimit = true
				w.timers.discardDue(limitNow)
				w.reportWindowError(errTimerLimitExceeded)
				return
			}
			*budget--
			entry := w.timers.pop()
			cbCx, ok := w.buildTimerCallbackCx(entry)
			if !ok || entry.fn == nil {
				continue
			}
			entry.fn(cbCx)
		}
	})
	return hitLimit
}
