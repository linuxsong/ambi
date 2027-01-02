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
	internalTimerAnimSettle
	internalTimerMetricsFeedback
)

const (
	internalTimerMetaColorNonLoop  uint8 = 1 << 0
	internalTimerMetaAnimDelayWake uint8 = 1 << 1
)

const animDelayWakeTimerKey uint64 = 1 << 63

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
	app := cx.app
	var p *framePipeline
	if cx.win != nil {
		if app == nil {
			app = cx.win.app
		}
		p = cx.win.pipeline
	}
	if cx.isExpired() {
		checkTransientCtxAppSafe(app, "Cx.After")
		return TimerHandle{}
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
	if cx == nil {
		return 0, false
	}
	if cx.liveness != nil {
		if cx.isExpired() {
			checkTransientCtxAppSafe(cx.effectiveApp(), "Cx.After")
		}
		return 0, false
	}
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
	meta        uint8
	key         uint64
	ownerNodeID NodeID
	fn          func(*Window)
}

func (e internalTimerEntry) isAnimDelayWake() bool {
	return e.kind == internalTimerMotion && e.meta&internalTimerMetaAnimDelayWake != 0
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

	// UI-thread-exclusive min-heaps (user and internal), deferred overflow queues, and drain guard.
	entries              []timerEntry
	internalEntries      []internalTimerEntry
	pendingAnimSettles   []internalTimerEntry
	pendingSettlesHead   int
	pendingMotionWake    func(*Window)
	nextID               uint64
	draining             bool
	drainNow             time.Time
	lastWallHitLimitAt   time.Time
	lastWallHitLimitMask timerLimitMask

	// Wall-clock driver guarded by mu; never nested with App.postMu.
	mu           sync.Mutex
	wallTimer    *time.Timer
	wallAt       time.Time
	wallEpoch    uint64
	wallInFlight wallInFlightState //nolint:unused // populated under ambi_metrics build tag.
	closed       bool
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

func (q *timerQueue) peekInternalTimerAt(kind internalTimerKind, key uint64) (time.Time, bool) {
	if q == nil {
		return time.Time{}, false
	}
	for i := range q.internalEntries {
		if q.internalEntries[i].kind == kind && q.internalEntries[i].key == key {
			return q.internalEntries[i].at, true
		}
	}
	return time.Time{}, false
}

// scheduleInternalTimer schedules or re-arms in place the internal timer keyed
// by (kind, key), returning the monotonically increasing generation token.
func (q *timerQueue) scheduleInternalTimer(w *Window, kind internalTimerKind, key uint64, at time.Time, ownerNodeID NodeID, fn func(*Window)) uint64 {
	return q.scheduleInternalTimerWithMeta(w, kind, key, at, ownerNodeID, 0, fn)
}

func (q *timerQueue) scheduleInternalTimerWithMeta(w *Window, kind internalTimerKind, key uint64, at time.Time, ownerNodeID NodeID, meta uint8, fn func(*Window)) uint64 {
	q.win = w
	prevAt, hadPrev := q.peekNextAt()
	q.nextID++
	id := q.nextID
	entry := internalTimerEntry{
		id:          id,
		gen:         id,
		at:          at,
		kind:        kind,
		meta:        meta,
		key:         key,
		ownerNodeID: ownerNodeID,
		fn:          fn,
	}
	for i := range q.internalEntries {
		if q.internalEntries[i].kind != kind || q.internalEntries[i].key != key {
			continue
		}
		q.internalEntries[i] = entry
		if !q.siftDownInternal(i) {
			q.siftUpInternal(i)
		}
		q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
		return id
	}
	q.internalEntries = append(q.internalEntries, entry)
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

func (q *timerQueue) compactPendingAnimSettles() {
	for q.pendingSettlesHead < len(q.pendingAnimSettles) && q.pendingAnimSettles[q.pendingSettlesHead].fn == nil {
		q.pendingSettlesHead++
	}
	if q.pendingSettlesHead >= len(q.pendingAnimSettles) {
		clear(q.pendingAnimSettles)
		q.pendingAnimSettles = q.pendingAnimSettles[:0]
		q.pendingSettlesHead = 0
		return
	}
	if q.pendingSettlesHead > 0 && q.pendingSettlesHead*2 >= len(q.pendingAnimSettles) {
		rem := copy(q.pendingAnimSettles, q.pendingAnimSettles[q.pendingSettlesHead:])
		clear(q.pendingAnimSettles[rem:])
		q.pendingAnimSettles = q.pendingAnimSettles[:rem]
		q.pendingSettlesHead = 0
	}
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
	if kind != internalTimerAnimSettle {
		return false
	}
	for i := q.pendingSettlesHead; i < len(q.pendingAnimSettles); i++ {
		e := q.pendingAnimSettles[i]
		if e.kind == kind && e.key == key && e.fn != nil {
			q.pendingAnimSettles[i] = internalTimerEntry{}
			q.compactPendingAnimSettles()
			return true
		}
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

func (q *timerQueue) cancelInternalByOwnerFromHeap(owner NodeID, cancelled []func(*Window)) []func(*Window) {
	if len(q.internalEntries) == 0 {
		return cancelled
	}
	prevAt, hadPrev := q.peekNextAt()
	kept := 0
	for i := range q.internalEntries {
		e := q.internalEntries[i]
		if e.ownerNodeID == owner {
			if e.kind == internalTimerAnimSettle && e.fn != nil {
				cancelled = append(cancelled, e.fn)
			}
			continue
		}
		if kept != i {
			q.internalEntries[kept] = e
		}
		kept++
	}
	if kept == len(q.internalEntries) {
		return cancelled
	}
	clear(q.internalEntries[kept:])
	q.internalEntries = q.internalEntries[:kept]
	for i := len(q.internalEntries)/2 - 1; i >= 0; i-- {
		q.siftDownInternal(i)
	}
	q.syncWallTimerIfHeadChanged(prevAt, hadPrev)
	return cancelled
}

func (q *timerQueue) cancelInternalByOwner(owner NodeID) {
	if owner == 0 {
		return
	}
	cancelled := q.cancelInternalByOwnerFromHeap(owner, nil)
	for i := q.pendingSettlesHead; i < len(q.pendingAnimSettles); i++ {
		e := q.pendingAnimSettles[i]
		if e.ownerNodeID != owner {
			continue
		}
		if e.kind == internalTimerAnimSettle && e.fn != nil {
			cancelled = append(cancelled, e.fn)
		}
		q.pendingAnimSettles[i] = internalTimerEntry{}
	}
	q.compactPendingAnimSettles()
	for _, fn := range cancelled {
		fn(nil)
	}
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
		e := q.popInternal()
		dropped = true
		if e.isAnimDelayWake() {
			q.pendingMotionWake = e.fn
		} else if e.kind == internalTimerAnimSettle && e.fn != nil {
			q.pendingAnimSettles = append(q.pendingAnimSettles, e)
		}
	}
	if dropped {
		q.syncWallTimer()
	}
}

func (w *Window) discardDueByMask(limitNow time.Time, mask timerLimitMask) {
	if mask&timerLimitUser != 0 {
		w.timers.discardDue(limitNow)
	}
	if mask&timerLimitInternal != 0 {
		w.recoverScrollbarIdleTimer(limitNow)
		w.timers.discardInternalDue(limitNow)
		if w.input.editable.drag.active {
			w.input.rearmEditableEdgeScrollAfterDiscard(limitNow)
		}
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
	if w.hasPendingDeferredTimerWork() {
		now := w.currentNow()
		if !ok || nextAt.After(now) {
			nextAt, ok = now, true
		}
	}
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

	var cancelled []func(*Window)
	for i := range q.internalEntries {
		e := q.internalEntries[i]
		if e.kind == internalTimerAnimSettle && e.fn != nil {
			cancelled = append(cancelled, e.fn)
		}
	}
	for i := q.pendingSettlesHead; i < len(q.pendingAnimSettles); i++ {
		e := q.pendingAnimSettles[i]
		if e.kind == internalTimerAnimSettle && e.fn != nil {
			cancelled = append(cancelled, e.fn)
		}
	}

	clear(q.entries)
	q.entries = nil
	clear(q.internalEntries)
	q.internalEntries = nil
	clear(q.pendingAnimSettles)
	q.pendingAnimSettles = nil
	q.pendingSettlesHead = 0
	q.pendingMotionWake = nil
	q.lastWallHitLimitAt = time.Time{}
	q.lastWallHitLimitMask = 0

	for _, fn := range cancelled {
		fn(nil)
	}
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
	if app != nil {
		q.claimWallCallbackLocked()
	}
	q.mu.Unlock()

	if app == nil {
		return
	}
	q.dispatchClaimedWallCallback(app, w, epoch)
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

func (w *Window) hasPendingDeferredTimerWork() bool {
	if w == nil || w.closed || w.pipeline == nil {
		return false
	}
	if !w.hidden && w.timers.pendingMotionWake != nil {
		return true
	}
	for i := w.timers.pendingSettlesHead; i < len(w.timers.pendingAnimSettles); i++ {
		if w.timers.pendingAnimSettles[i].fn != nil {
			return true
		}
	}
	return false
}

func (w *Window) hasDueOrPendingTimerWork() bool {
	return w.hasDueTimersNow() || w.hasPendingDeferredTimerWork()
}

func (w *Window) cancelAnimDelayWake() {
	if w == nil {
		return
	}
	w.timers.pendingMotionWake = nil
	w.timers.cancelInternalTimer(internalTimerMotion, animDelayWakeTimerKey)
}

func (w *Window) syncDelayWakeTimer() {
	if w == nil {
		return
	}
	if w.closed || w.hidden || w.pipeline == nil || w.pipeline.tree == nil {
		w.cancelAnimDelayWake()
		return
	}
	nextAt := w.pipeline.tree.earliestVisibleDelayWake()
	if nextAt.IsZero() {
		w.cancelAnimDelayWake()
		return
	}
	w.timers.scheduleInternalTimerWithMeta(
		w,
		internalTimerMotion,
		animDelayWakeTimerKey,
		nextAt,
		0,
		internalTimerMetaAnimDelayWake,
		onAnimDelayWakeFired,
	)
}

func onAnimDelayWakeFired(w *Window) {
	if w == nil || w.closed || w.hidden || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	fired := w.pipeline.tree.flushDueDelayWakes(w.currentNow(), false)
	w.syncDelayWakeTimer()
	if fired {
		w.wakeIfNeedsNextFrame()
	}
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
	hitMask := w.drainPendingDeferredTimerWork(limitNow, &budgets)
	if hitMask == 0 && !w.closed && w.app.isAlive() && w.hasDueTimersNow() {
		hitMask = w.drainDueTimers(limitNow, &budgets)
	}
	if hitMask != 0 {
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

func (w *Window) drainPendingDeferredTimerWork(limitNow time.Time, budgets *timerBudgets) (hitMask timerLimitMask) {
	if w == nil || w.closed || w.pipeline == nil || w.timers.draining || !w.hasPendingDeferredTimerWork() {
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
		w.timers.compactPendingAnimSettles()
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
		if !w.hidden && w.timers.pendingMotionWake != nil {
			fn := w.timers.pendingMotionWake
			w.timers.pendingMotionWake = nil
			fn(w)
		}
		w.drainPendingAnimSettleLoop(budgets, &hitMask)
	})
	completed = true
	return hitMask
}

func (w *Window) drainPendingAnimSettleLoop(budgets *timerBudgets, hitMask *timerLimitMask) {
	for !w.closed && w.app.isAlive() && w.pipeline != nil && w.timers.pendingSettlesHead < len(w.timers.pendingAnimSettles) {
		idx := w.timers.pendingSettlesHead
		entry := w.timers.pendingAnimSettles[idx]
		if entry.fn == nil {
			w.timers.pendingSettlesHead++
			continue
		}
		if budgets.internal <= 0 {
			*hitMask |= timerLimitInternal
			w.reportWindowError(errTimerLimitExceeded)
			return
		}
		budgets.internal--
		w.timers.pendingAnimSettles[idx] = internalTimerEntry{}
		w.timers.pendingSettlesHead++
		if !w.isInternalTimerOwnerLive(entry.ownerNodeID) {
			continue
		}
		entry.fn(w)
	}
	w.timers.compactPendingAnimSettles()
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
			w.discardDueByMask(limitNow, hitMask)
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
		dedicatedWakesRun := 0
		for !w.closed && w.app.isAlive() && w.pipeline != nil {
			switch w.timers.nextEligibleDue(limitNow, hitMask) {
			case dueTimerNone:
				return
			case dueTimerUser:
				w.drainOneUserTimer(limitNow, budgets, &hitMask)
			case dueTimerInternal:
				w.drainOneInternalTimer(limitNow, budgets, &hitMask, &dedicatedWakesRun)
			}
		}
	})
	completed = true
	return hitMask
}

func (w *Window) drainOneUserTimer(limitNow time.Time, budgets *timerBudgets, hitMask *timerLimitMask) {
	if budgets.user <= 0 {
		*hitMask |= timerLimitUser
		w.timers.discardDue(limitNow)
		w.reportWindowError(errTimerLimitExceeded)
		return
	}
	budgets.user--
	entry := w.timers.pop()
	cbCx, ok := w.buildTimerCallbackCx(entry)
	if !ok || entry.fn == nil {
		return
	}
	entry.fn(cbCx)
}

func (w *Window) drainOneInternalTimer(limitNow time.Time, budgets *timerBudgets, hitMask *timerLimitMask, dedicatedWakesRun *int) {
	isDedicated := w.timers.internalEntries[0].isAnimDelayWake()
	if isDedicated {
		entry := w.timers.popInternal()
		if w.hidden {
			return
		}
		if *dedicatedWakesRun > 0 {
			w.timers.pendingMotionWake = entry.fn
			return
		}
		*dedicatedWakesRun++
		if entry.fn != nil && w.isInternalTimerOwnerLive(entry.ownerNodeID) {
			entry.fn(w)
		}
		return
	}
	if budgets.internal <= 0 {
		*hitMask |= timerLimitInternal
		w.discardDueByMask(limitNow, timerLimitInternal)
		w.reportWindowError(errTimerLimitExceeded)
		return
	}
	budgets.internal--
	entry := w.timers.popInternal()
	if entry.fn == nil || !w.isInternalTimerOwnerLive(entry.ownerNodeID) {
		return
	}
	entry.fn(w)
}
