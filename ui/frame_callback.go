package ui

import (
	"sync"
	"time"
)

func noopFrameCancel() {}

type frameCallbackEntry struct {
	mu   sync.Mutex
	view View
	fn   func(time.Time)
}

func (e *frameCallbackEntry) cancel() {
	e.mu.Lock()
	e.view = nil
	e.fn = nil
	e.mu.Unlock()
}

func (e *frameCallbackEntry) clearView(v View) bool {
	e.mu.Lock()
	match := e.view == v
	if match || e.fn == nil {
		e.view = nil
		e.fn = nil
	}
	e.mu.Unlock()
	return match
}

func (e *frameCallbackEntry) liveFor(w *windowRuntime) bool {
	e.mu.Lock()
	view, fn := e.view, e.fn
	e.mu.Unlock()
	if fn == nil || view == nil || w.views[view] == nil {
		e.cancel()
		return false
	}
	return true
}

func (e *frameCallbackEntry) takeIfMounted(w *windowRuntime) func(time.Time) {
	e.mu.Lock()
	view, fn := e.view, e.fn
	e.view = nil
	e.fn = nil
	e.mu.Unlock()
	if fn == nil || view == nil || w.views[view] == nil {
		return nil
	}
	return fn
}

// frameCallbackQueue stores per-window OnNextFrame callbacks independently of
// needsFrame. Its zero value is ready for use with zero heap allocation.
type frameCallbackQueue struct {
	mu          sync.Mutex
	entries     []*frameCallbackEntry // UI-thread owned active entries
	batchBuf    []*frameCallbackEntry // UI-thread scratch buffer reused across ticks
	pending     []*frameCallbackEntry // cross-goroutine staging queue guarded by mu
	pendingBuf  []*frameCallbackEntry // UI-thread scratch buffer swapped into pending under mu
	wakePosted  bool                  // guarded by mu
	inDispatch  bool                  // guarded by mu; mirrors dispatching for cross-goroutine callers
	closed      bool                  // guarded by mu; permanent once closed
	dispatching bool                  // UI-thread only; suppresses redundant RequestFrame during callback batch
	paused      bool                  // UI-thread only; true when skipped/deferred by hidden or occluded state
}

func (q *frameCallbackQueue) hasAny() bool {
	if len(q.entries) > 0 || len(q.batchBuf) > 0 {
		return true
	}
	q.mu.Lock()
	has := len(q.pending) > 0
	q.mu.Unlock()
	return has
}

func (w *windowRuntime) enqueueFrameCallback(entry *frameCallbackEntry) {
	q := &w.frameCallbacks
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		entry.cancel()
		return
	}
	q.pending = append(q.pending, entry)
	needWake := !q.wakePosted && !q.inDispatch
	if needWake {
		q.wakePosted = true
	}
	q.mu.Unlock()
	if needWake {
		w.app.post(w.flushFrameCallbacks)
	}
}

func (w *windowRuntime) drainPendingFrameCallbacks() int {
	q := &w.frameCallbacks
	if q.inDispatch {
		return 0
	}
	q.mu.Lock()
	pending := q.pending
	q.pending = q.pendingBuf[:0]
	q.pendingBuf = nil
	q.wakePosted = false
	q.mu.Unlock()
	if len(pending) == 0 {
		if !w.closed && cap(pending) <= postQueueShrinkCap {
			q.pendingBuf = pending[:0]
		}
		return 0
	}
	added := appendValidFrameCallbacks(w, &w.frameCallbacks.entries, pending)
	clear(pending)
	if !w.closed && cap(pending) <= postQueueShrinkCap {
		q.pendingBuf = pending[:0]
	}
	return added
}

func appendValidFrameCallbacks(w *windowRuntime, dst *[]*frameCallbackEntry, pending []*frameCallbackEntry) int {
	if len(pending) == 0 {
		return 0
	}
	if w.closed || w.verifying() || w.rechecking {
		for _, e := range pending {
			if e != nil {
				e.cancel()
			}
		}
		return 0
	}
	added := 0
	for _, e := range pending {
		if e != nil && e.liveFor(w) {
			*dst = append(*dst, e)
			added++
		}
	}
	return added
}

func (w *windowRuntime) filterLiveFrameCallbacks(entries []*frameCallbackEntry) []*frameCallbackEntry {
	keep := entries[:0]
	for _, e := range entries {
		if e != nil && e.liveFor(w) {
			keep = append(keep, e)
		}
	}
	clear(entries[len(keep):])
	return keep
}

func (w *windowRuntime) pruneFrameCallbacks() int {
	w.frameCallbacks.entries = w.filterLiveFrameCallbacks(w.frameCallbacks.entries)
	return len(w.frameCallbacks.entries)
}

func (w *windowRuntime) flushFrameCallbacks() {
	q := &w.frameCallbacks
	wasEmpty := w.pruneFrameCallbacks() == 0
	added := w.drainPendingFrameCallbacks()
	if w.closed || q.inDispatch {
		return
	}
	if w.frozenTrayPanel() || w.platHidden || w.occluded() {
		q.paused = len(q.entries) > 0
		return
	}
	if added == 0 {
		if len(q.entries) == 0 {
			q.paused = false
		}
		return
	}
	if (wasEmpty || q.paused) && !w.needsFrame && !w.ownFrameAsked {
		w.requestPlatformFrame()
	}
	q.paused = false
}

type frameCallbackBatch struct {
	w *windowRuntime
}

func (w *windowRuntime) prepareFrameCallbacks() (frameCallbackBatch, bool) {
	q := &w.frameCallbacks
	if w.closed || w.frozenTrayPanel() || q.inDispatch {
		return frameCallbackBatch{}, false
	}
	if w.platHidden || w.occluded() {
		w.drainPendingFrameCallbacks()
		q.paused = w.pruneFrameCallbacks() > 0
		return frameCallbackBatch{}, false
	}
	q.mu.Lock()
	q.wakePosted = false
	pending := q.pending
	q.pending = q.pendingBuf[:0]
	q.pendingBuf = nil
	entries := q.entries
	if len(entries) == 0 && len(pending) == 0 {
		q.entries = entries[:0]
		if !w.closed && cap(pending) <= postQueueShrinkCap {
			q.pendingBuf = pending[:0]
		}
		q.mu.Unlock()
		return frameCallbackBatch{}, false
	}
	q.entries = nil
	q.inDispatch = true
	q.mu.Unlock()

	q.dispatching = true
	q.paused = false

	batch := entries
	if len(batch) == 0 {
		batch = q.batchBuf[:0]
		q.batchBuf = nil
	} else {
		batch = w.filterLiveFrameCallbacks(batch)
	}
	for _, e := range pending {
		if e != nil && e.liveFor(w) {
			batch = append(batch, e)
		}
	}
	clear(pending)
	if !w.closed && cap(pending) <= postQueueShrinkCap {
		q.pendingBuf = pending[:0]
	}
	q.batchBuf = batch
	if len(batch) == 0 {
		(frameCallbackBatch{w: w}).finish(false, true, false, 0)
		return frameCallbackBatch{}, false
	}
	return frameCallbackBatch{w: w}, true
}

func (b frameCallbackBatch) finish(clockFixed, returned, keepClockFixed bool, preserveFrom int) {
	w := b.w
	q := &w.frameCallbacks
	q.dispatching = false
	if (!returned || !keepClockFixed) && clockFixed {
		w.endFrameClock()
	}
	batch := q.batchBuf
	q.batchBuf = nil
	keep := batch[:0]
	if returned && !w.closed && preserveFrom < len(batch) {
		for i := preserveFrom; i < len(batch); i++ {
			e := batch[i]
			batch[i] = nil
			if e != nil && e.liveFor(w) {
				keep = append(keep, e)
			}
		}
	} else {
		cancelFrameEntries(batch)
	}
	clear(batch[len(keep):])

	if len(q.entries) > 0 {
		extra := q.entries
		q.entries = nil
		appendValidFrameCallbacks(w, &keep, extra)
		clear(extra)
	} else {
		q.entries = nil
	}

	q.mu.Lock()
	renewed := q.pending
	q.pending = q.pendingBuf[:0]
	q.pendingBuf = nil
	q.inDispatch = false
	q.mu.Unlock()

	appendValidFrameCallbacks(w, &keep, renewed)
	clear(renewed)
	if !w.closed && cap(renewed) <= postQueueShrinkCap {
		q.pendingBuf = renewed[:0]
	}
	if len(keep) > 0 {
		q.entries = keep
	} else if !w.closed && cap(batch) <= postQueueShrinkCap {
		q.batchBuf = batch[:0]
	}
	if w.frozenTrayPanel() || w.platHidden || w.occluded() {
		q.paused = len(q.entries) > 0
	}
}

func cancelFrameEntries(entries []*frameCallbackEntry) {
	for _, e := range entries {
		if e != nil {
			e.cancel()
		}
	}
}

func (b frameCallbackBatch) run(keepClockFixed bool) bool {
	w := b.w
	q := &w.frameCallbacks
	returned := false
	clockFixed := false
	preserveFrom := len(q.batchBuf)
	defer func() {
		b.finish(clockFixed, returned, keepClockFixed, preserveFrom)
	}()

	w.beginFrameClock()
	clockFixed = true
	frameTime := w.now()

	for i := 0; i < len(q.batchBuf); i++ {
		if w.closed {
			break
		}
		if w.frozenTrayPanel() || w.platHidden || w.occluded() {
			q.paused = true
			preserveFrom = i
			break
		}
		e := q.batchBuf[i]
		q.batchBuf[i] = nil
		if fn := e.takeIfMounted(w); fn != nil {
			fn(frameTime)
		}
	}
	returned = true
	return clockFixed
}

// dispatchFrameCallbacks runs one batch of OnNextFrame callbacks under a
// frozen monotonic frame clock. When it returns true, w.frameFixed remains true
// for the remainder of the frame tick and the caller must call w.endFrameClock().
func (w *windowRuntime) dispatchFrameCallbacks() bool {
	batch, ok := w.prepareFrameCallbacks()
	if !ok {
		return false
	}
	return batch.run(true)
}

func (w *windowRuntime) scheduleFrameCallbacks() {
	if w.closed {
		return
	}
	w.drainPendingFrameCallbacks()
	q := &w.frameCallbacks
	if w.pruneFrameCallbacks() == 0 {
		q.paused = false
		return
	}
	if w.frozenTrayPanel() || w.platHidden || w.occluded() {
		q.paused = true
		return
	}
	q.paused = false
	if (!w.needsFrame && !w.ownFrameAsked) || w.animBackpressured || w.syncResizePending {
		w.requestPlatformFrame()
	}
}

func (w *windowRuntime) pauseFrameCallbacks() {
	w.pruneFrameCallbacks()
	if w.frameCallbacks.hasAny() {
		w.frameCallbacks.paused = true
	}
}

func (w *windowRuntime) resumeFrameCallbacks() {
	if w.closed || w.frozenTrayPanel() || w.platHidden || w.occluded() {
		return
	}
	q := &w.frameCallbacks
	if !q.paused {
		return
	}
	w.drainPendingFrameCallbacks()
	q.paused = false
	if w.pruneFrameCallbacks() == 0 {
		return
	}
	if !w.needsFrame && !w.ownFrameAsked {
		w.requestPlatformFrame()
	}
}

func dropViewEntries(entries []*frameCallbackEntry, v View) []*frameCallbackEntry {
	if len(entries) == 0 {
		return entries
	}
	keep := entries[:0]
	for _, e := range entries {
		if e != nil && !e.clearView(v) {
			keep = append(keep, e)
		}
	}
	clear(entries[len(keep):])
	return keep
}

func (w *windowRuntime) dropViewFrameCallbacks(v View) {
	if v == nil {
		return
	}
	q := &w.frameCallbacks
	q.mu.Lock()
	q.pending = dropViewEntries(q.pending, v)
	remPending := len(q.pending)
	q.mu.Unlock()

	q.entries = dropViewEntries(q.entries, v)
	for _, e := range q.batchBuf {
		if e != nil {
			e.clearView(v)
		}
	}
	if len(q.entries) == 0 && remPending == 0 {
		q.paused = false
	}
}

func (w *windowRuntime) clearFrameCallbacks() {
	q := &w.frameCallbacks
	q.mu.Lock()
	q.closed = true
	pending := q.pending
	q.pending = nil
	pendingBuf := q.pendingBuf
	q.pendingBuf = nil
	q.wakePosted = false
	q.mu.Unlock()

	cancelFrameEntries(pending)
	clear(pending)
	clear(pendingBuf)

	cancelFrameEntries(q.entries)
	clear(q.entries)
	q.entries = nil
	cancelFrameEntries(q.batchBuf)
	clear(q.batchBuf)
	q.batchBuf = nil
	q.paused = false
}
