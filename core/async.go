package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const maxWindowRunDepth = 32

var (
	errNoWindowForTask        = errors.New("core: Cx.Task requires a window")
	errWindowRunDepthExceeded = errors.New("core: Window.Run nesting depth exceeded")
)

type taskKey struct {
	ownerNodeID NodeID
	key         string
}

type taskEntry struct {
	win             *Window
	key             taskKey
	slot            *componentSlot
	ctx             context.Context
	cancel          context.CancelFunc
	closed          atomic.Bool
	pendingReleased atomic.Bool

	// mu protects publishing, publishDone, latest, and latestQueued.
	// Never nested with App.postMu or any other lock.
	mu           sync.Mutex
	publishing   int
	publishDone  chan struct{}
	latest       func(*Cx)
	latestQueued bool
}

func (e *taskEntry) beginPublish() bool {
	e.mu.Lock()
	if e.closed.Load() {
		e.mu.Unlock()
		return false
	}
	e.publishing++
	e.mu.Unlock()
	return true
}

func (e *taskEntry) endPublish() {
	e.mu.Lock()
	e.publishing--
	var done chan struct{}
	if e.publishing == 0 && e.publishDone != nil {
		done = e.publishDone
		e.publishDone = nil
	}
	e.mu.Unlock()
	if done != nil {
		close(done)
	}
}

func (e *taskEntry) finishWorker() {
	e.mu.Lock()
	e.closed.Store(true)
	var waitCh chan struct{}
	if e.publishing > 0 {
		if e.publishDone == nil {
			e.publishDone = make(chan struct{})
		}
		waitCh = e.publishDone
	}
	e.mu.Unlock()
	if waitCh != nil {
		<-waitCh
	}
	if e.cancel != nil {
		e.cancel()
	}
}

func (e *taskEntry) cancelAndClear() {
	e.mu.Lock()
	e.closed.Store(true)
	e.latest = nil
	e.latestQueued = false
	e.mu.Unlock()
	if e.cancel != nil {
		e.cancel()
	}
}

func (e *taskEntry) clearLatestSlot() {
	e.mu.Lock()
	e.latest = nil
	e.latestQueued = false
	e.mu.Unlock()
}

func (e *taskEntry) takeLatestUI() func(*Cx) {
	e.mu.Lock()
	fn := e.latest
	e.latest = nil
	e.latestQueued = false
	e.mu.Unlock()
	return fn
}

func (e *taskEntry) releasePending() {
	if e == nil || e.win == nil {
		return
	}
	if !e.pendingReleased.CompareAndSwap(false, true) {
		return
	}
	e.win.async.pending.Add(-1)
	if e.win.app != nil {
		e.win.app.signalExtWake()
	}
}

type pasteContext struct {
	targetID NodeID
	state    *TextFieldState
	epoch    uint64
	editRev  uint64
	focusSeq uint64
}

type asyncPasteEntry struct {
	ctx   pasteContext
	op    *clipboardReadOp
	ready bool
	pkg   DataPackage
	err   error
}

func (e *asyncPasteEntry) abort() {
	if e != nil && e.op != nil {
		e.op.unregisterOnUI()
		e.op.abortLifecycle()
	}
}

type windowAsyncState struct {
	ctx                context.Context
	cancel             context.CancelFunc
	tasks              map[taskKey]*taskEntry
	clipReads          map[uint64]*clipboardReadOp
	pasteQueue         []*asyncPasteEntry
	runDepth           int
	closedAtomic       atomic.Bool
	countedDrainable   bool // guarded by App.postMu
	pasteQueueFlushing bool
	pending            atomic.Int64
}

func (s *windowAsyncState) init() {
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
}

func (s *windowAsyncState) abortPasteQueue() {
	for i, e := range s.pasteQueue {
		e.abort()
		s.pasteQueue[i] = nil
	}
	s.pasteQueue = nil
}

var canceledContext = func() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}()

func (s *windowAsyncState) ensureCtx() context.Context {
	if s.ctx == nil {
		return canceledContext
	}
	return s.ctx
}

// Context returns the window's cancellation context, which is canceled when
// the window closes. Nil, closed, or uninitialized windows return a
// pre-canceled context. Safe to call from any goroutine.
func (w *Window) Context() context.Context {
	if w == nil || w.async.closedAtomic.Load() {
		return canceledContext
	}
	return w.async.ensureCtx()
}

// WindowContext returns the owning window's cancellation context, or a
// pre-canceled context when cx is nil, offline, or not bound to a live window.
func (cx *Cx) WindowContext() context.Context {
	if cx == nil || cx.offline != nil || cx.win == nil {
		return canceledContext
	}
	return cx.win.Context()
}

func (s *windowAsyncState) cancelAllTasks() {
	if s.cancel != nil {
		s.cancel()
	}
	for _, entry := range s.tasks {
		if entry != nil {
			entry.cancelAndClear()
		}
	}
	clear(s.tasks)
	s.tasks = nil
	for _, op := range s.clipReads {
		if op != nil {
			op.abortLifecycle()
		}
	}
	clear(s.clipReads)
	s.clipReads = nil
	s.abortPasteQueue()
}

func (s *windowAsyncState) cancelByOwner(ownerNodeID NodeID) {
	for k, entry := range s.tasks {
		if k.ownerNodeID != ownerNodeID {
			continue
		}
		delete(s.tasks, k)
		if entry != nil {
			entry.cancelAndClear()
		}
	}
	for id, op := range s.clipReads {
		if op.ownerNodeID != ownerNodeID && (op.slot == nil || op.slot.ownerNodeID != ownerNodeID) {
			continue
		}
		delete(s.clipReads, id)
		op.abortLifecycle()
	}
	if len(s.pasteQueue) > 0 {
		keep := s.pasteQueue[:0]
		for _, e := range s.pasteQueue {
			if e.ctx.targetID == ownerNodeID || (!e.ready && (e.op == nil || e.op.settled.Load())) {
				continue
			}
			keep = append(keep, e)
		}
		clear(s.pasteQueue[len(keep):])
		if len(keep) == 0 {
			s.pasteQueue = nil
		} else {
			s.pasteQueue = keep
		}
	}
}

func (w *Window) isAsyncUnavailable() bool {
	return w == nil || w.closed || w.async.closedAtomic.Load() || w.app == nil || !w.app.isAlive()
}

func (w *Window) hasLiveAsyncTree() bool {
	return !w.isAsyncUnavailable() && w.pipeline != nil && w.pipeline.tree != nil
}

func (w *Window) buildWindowLevelCx() (*Cx, bool) {
	if !w.hasLiveAsyncTree() {
		return nil, false
	}
	baseCx := w.pipeline.tree.baseCx()
	cbCx := *baseCx
	cbCx.readTarget = nil
	cbCx.scope = nil
	cbCx.now = w.currentNow()
	return &cbCx, true
}

func (w *Window) buildAsyncCallbackCx(slot *componentSlot, ownerNodeID NodeID) (*Cx, bool) {
	if !w.hasLiveAsyncTree() {
		return nil, false
	}
	if slot == nil && ownerNodeID == 0 {
		return w.buildWindowLevelCx()
	}
	tree := w.pipeline.tree
	if slot != nil {
		if !slot.mounted || !slot.isAliveForTree(tree) {
			return nil, false
		}
		ownerNodeID = slot.ownerNodeID
	}
	n := tree.arena.resolve(ownerNodeID)
	if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.comp == nil {
		return nil, false
	}
	liveSlot := n.cold.comp
	if !liveSlot.mounted || liveSlot.unmounted || liveSlot.discarded {
		return nil, false
	}
	baseCx := tree.baseCx()
	baseCx.now = w.currentNow()
	nodeCx := tree.buildNodeCx(n, baseCx)
	cbCx := *nodeCx
	cbCx.readTarget = nil
	cbCx.scope = liveSlot
	cbCx.now = baseCx.now
	cbCx.layoutDir = n.effectiveLayoutDir()
	return &cbCx, true
}

func (w *Window) runScopedCallback(slot *componentSlot, ownerNodeID NodeID, fn func(*Cx)) {
	if fn == nil {
		return
	}
	cbCx, ok := w.buildAsyncCallbackCx(slot, ownerNodeID)
	if !ok {
		return
	}
	fn(cbCx)
}

// Run executes fn synchronously on the UI thread with a window-level *Cx
// (ownerNodeID == 0, scope == nil). It panics with a lifecycle phase error when
// called off the UI thread, during VerifyReadOnly, Disposing, or any forbidden
// frame/computed phase, or while any window on the App is producing a frame.
// Returns false without running fn when w is nil/closed, the App is closed, fn
// is nil, or reentrant Window.Run nesting reaches the maximum depth (32, which
// also records a diagnostic error).
func (w *Window) Run(fn func(cx *Cx)) bool {
	if w == nil {
		return false
	}
	checkWindowRunAllowed(w.app, w.pipeline, "Window.Run")
	if fn == nil || w.isAsyncUnavailable() || w.pipeline == nil || w.pipeline.tree == nil {
		return false
	}
	app := w.app
	depth := w.async.runDepth
	if app != nil {
		depth = app.windowRunDepth
	}
	if depth >= maxWindowRunDepth {
		w.reportWindowError(errWindowRunDepthExceeded)
		return false
	}
	cbCx, ok := w.buildWindowLevelCx()
	if !ok {
		return false
	}
	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)
	w.async.runDepth++
	if app != nil {
		app.windowRunDepth++
	}
	completed := false
	defer func() {
		if app != nil {
			app.windowRunDepth--
		}
		w.async.runDepth--
		if w.async.runDepth == 0 {
			if completed {
				if app != nil {
					app.flushDirtyCursors()
				}
				w.wakeIfNeedsNextFrame()
			} else {
				wakeOnUnwindSafe(w, app, false)
			}
		}
	}()
	fn(cbCx)
	completed = true
	return true
}

// Post schedules fn asynchronously on the UI thread with a window-level *Cx.
// Safe to call from any goroutine. Returns false without enqueuing when w is
// nil/closed, fn is nil, or the App is closed. Returning true reports queue
// acceptance only; the window or App may still close before fn executes.
func (w *Window) Post(fn func(cx *Cx)) bool {
	if w == nil {
		return false
	}
	w.app.checkNotDisposingFromAnyGoroutine("Window.Post")
	if fn == nil || w.async.closedAtomic.Load() || w.app == nil {
		return false
	}
	return w.app.postExternalCxForWindow(w, nil, 0, fn)
}

// Handle holds a goroutine-safe weak handle bound to the enclosing component
// slot (or window root when outside a component). It becomes inert when the
// component unmounts/discards or the window/App closes.
type Handle struct {
	win         *Window
	ownerNodeID NodeID
	slot        *componentSlot // nil for window-level handles
}

// Handle returns a goroutine-safe *Handle bound to cx's current scope.
// Allowed during Build, OnMount, Effect, and event callbacks; panics with a
// lifecycle phase error during Disposing. Returns an inert handle (whose Update
// always returns false) when cx is nil, offline, has no live window, references
// an unmounted/discarded component, or executes under VerifyReadOnly / verify arena.
func (cx *Cx) Handle() *Handle {
	if cx == nil {
		return &Handle{}
	}
	app := cx.app
	if app == nil && cx.win != nil {
		app = cx.win.app
	}
	if cx.liveness != nil {
		checkTransientCtxAppSafe(app, "Cx.Handle")
		checkNotDisposing(app, "Cx.Handle")
		return &Handle{}
	}
	checkNotDisposing(app, "Cx.Handle")
	if cx.offline != nil || (app != nil && app.isVerifyReadOnly()) {
		return &Handle{}
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		return &Handle{}
	}
	w := cx.win
	if w.isAsyncUnavailable() || w.pipeline == nil || w.pipeline.tree == nil || w.pipeline.tree.arena.isVerifyArena {
		return &Handle{}
	}
	if cx.scope == nil {
		return &Handle{win: w}
	}
	slot, ok := cx.scope.(*componentSlot)
	if !ok || !slot.isAliveForTree(w.pipeline.tree) {
		return &Handle{}
	}
	return &Handle{
		win:         w,
		ownerNodeID: slot.ownerNodeID,
		slot:        slot,
	}
}

// Update schedules fn on the UI thread with a fresh *Cx for h's owning scope.
// Safe to call from any goroutine. Returns false without enqueuing when h is
// nil or inert, fn is nil, the component has unmounted/discarded, or the
// window/App has closed. Returning true reports queue acceptance only; do not
// rely on fn to release OS handles.
func (h *Handle) Update(fn func(cx *Cx)) bool {
	if h == nil || h.win == nil {
		return false
	}
	return h.post(fn)
}

//go:noinline
func (h *Handle) post(fn func(cx *Cx)) bool {
	h.win.app.checkNotDisposingFromAnyGoroutine("Handle.Update")
	if fn == nil || h.win.async.closedAtomic.Load() || (h.slot != nil && h.slot.dead.Load()) {
		return false
	}
	return h.win.app.postExternalCxForWindow(h.win, h.slot, h.ownerNodeID, fn)
}

// TaskContext embeds context.Context for cancellation and provides
// generation-guarded UI updates back to the task's owning scope.
// Zero values are safe: Update and UpdateLatest return false, and
// context.Context methods behave like context.Background().
type TaskContext struct {
	context.Context
	app   *App
	win   *Window
	entry *taskEntry
}

// Deadline delegates to the underlying context, or returns (zero, false) on zero TaskContext.
func (t TaskContext) Deadline() (time.Time, bool) {
	if t.Context == nil {
		return time.Time{}, false
	}
	return t.Context.Deadline()
}

// Done delegates to the underlying context, or returns nil on zero TaskContext.
func (t TaskContext) Done() <-chan struct{} {
	if t.Context == nil {
		return nil
	}
	return t.Context.Done()
}

// Err delegates to the underlying context, or returns nil on zero TaskContext.
func (t TaskContext) Err() error {
	if t.Context == nil {
		return nil
	}
	return t.Context.Err()
}

// Value delegates to the underlying context, or returns nil on zero TaskContext.
func (t TaskContext) Value(key any) any {
	if t.Context == nil {
		return nil
	}
	return t.Context.Value(key)
}

func (t TaskContext) canAcceptUpdate(op string, fn func(*Cx)) bool {
	if t.entry == nil || t.win == nil || t.app == nil {
		return false
	}
	t.app.checkNotDisposingFromAnyGoroutine(op)
	return fn != nil && !t.entry.closed.Load() && !t.win.async.closedAtomic.Load()
}

// Update enqueues fn in FIFO order on the UI thread. Safe from any goroutine.
// Returns false without enqueuing once the task is canceled, replaced,
// completed (work returned), or its owning component/window/App is gone.
func (t TaskContext) Update(fn func(cx *Cx)) bool {
	if !t.canAcceptUpdate("TaskContext.Update", fn) {
		return false
	}
	if !t.entry.beginPublish() {
		return false
	}
	defer t.entry.endPublish()
	win := t.win
	entry := t.entry
	return t.app.postExternalForWindow(win, func() {
		win.runTaskUpdate(entry, fn)
	}, nil)
}

// UpdateLatest coalesces consecutive progress updates while a previous update
// is still queued on the UI thread, guarded by the same task generation.
// The most recent fn before draining is guaranteed not to be lost.
func (t TaskContext) UpdateLatest(fn func(cx *Cx)) bool {
	if !t.canAcceptUpdate("TaskContext.UpdateLatest", fn) {
		return false
	}
	e := t.entry
	e.mu.Lock()
	if e.closed.Load() {
		e.mu.Unlock()
		return false
	}
	e.latest = fn
	if e.latestQueued {
		e.mu.Unlock()
		return true
	}
	e.latestQueued = true
	e.publishing++
	e.mu.Unlock()
	defer e.endPublish()

	win := t.win
	ok := t.app.postExternalForWindow(win, func() {
		win.drainTaskLatest(e)
	}, func() {
		e.clearLatestSlot()
	})
	if !ok {
		e.clearLatestSlot()
	}
	return ok
}

func resolveAsyncOwner(cx *Cx, w *Window) (NodeID, *componentSlot, bool) {
	if cx == nil {
		return 0, nil, false
	}
	if cx.liveness != nil {
		if cx.isExpired() {
			checkTransientCtxAppSafe(cx.effectiveApp(), "Cx.Async")
		}
		return 0, nil, false
	}
	if cx.scope == nil {
		return 0, nil, true
	}
	slot, ok := cx.scope.(*componentSlot)
	if !ok || w == nil || w.pipeline == nil || !slot.isAliveForTree(w.pipeline.tree) {
		return 0, nil, false
	}
	return slot.ownerNodeID, slot, true
}

func (w *Window) isActiveTaskEntry(entry *taskEntry) bool {
	return !w.isAsyncUnavailable() && entry != nil && w.async.tasks[entry.key] == entry
}

func (w *Window) runTaskUpdate(entry *taskEntry, fn func(*Cx)) {
	if !w.isActiveTaskEntry(entry) {
		return
	}
	w.runScopedCallback(entry.slot, entry.key.ownerNodeID, fn)
}

func (w *Window) drainTaskLatest(entry *taskEntry) {
	if entry == nil {
		return
	}
	fn := entry.takeLatestUI()
	if fn == nil || !w.isActiveTaskEntry(entry) {
		return
	}
	w.runScopedCallback(entry.slot, entry.key.ownerNodeID, fn)
}

func (w *Window) runTaskCompletion(entry *taskEntry, updateFn func(*Cx)) {
	if !w.isActiveTaskEntry(entry) {
		return
	}
	delete(w.async.tasks, entry.key)
	if updateFn == nil {
		return
	}
	w.runScopedCallback(entry.slot, entry.key.ownerNodeID, updateFn)
}

func (w *Window) runTaskPanic(entry *taskEntry, panicErr error) {
	if !w.isActiveTaskEntry(entry) {
		return
	}
	delete(w.async.tasks, entry.key)
	w.reportWindowError(panicErr)
}

// Task starts a background goroutine bound to (ownerNodeID, key). Starting a
// new task with the same key on the same owner immediately cancels and replaces
// any previous generation. The optional function returned by work runs on the
// UI thread only if this generation is still active (panics inside that returned
// callback propagate Fail-Fast on the UI thread). Panics inside work are
// recovered on the worker goroutine and delivered on the UI thread to
// App.OnError if this generation is still active.
// Panics with a lifecycle phase error during forbidden phases or producingFrame.
// Offline contexts are ignored without falling back to window scope; a missing
// window records a diagnostic error.
func (cx *Cx) Task(key string, work func(ctx TaskContext) func(cx *Cx)) {
	if cx == nil {
		return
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
		checkTransientCtxAppSafe(app, "Cx.Task")
		return
	}
	checkWindowStateWriteAllowed(app, p, "Cx.Task")
	if cx.offline != nil {
		return
	}
	if cx.win == nil {
		if app != nil {
			app.recordAppError(errNoWindowForTask)
		}
		return
	}
	w := cx.win
	if w.isAsyncUnavailable() || w.pipeline == nil {
		return
	}
	ownerNodeID, slot, ok := resolveAsyncOwner(cx, w)
	if !ok || work == nil {
		return
	}
	tk := taskKey{ownerNodeID: ownerNodeID, key: key}
	if prev := w.async.tasks[tk]; prev != nil {
		prev.cancelAndClear()
		delete(w.async.tasks, tk)
	}
	ctx, cancel := context.WithCancel(w.async.ensureCtx())
	entry := &taskEntry{
		win:    w,
		key:    tk,
		slot:   slot,
		ctx:    ctx,
		cancel: cancel,
	}
	if w.async.tasks == nil {
		w.async.tasks = make(map[taskKey]*taskEntry)
	}
	w.async.tasks[tk] = entry
	w.async.pending.Add(1)
	go runTaskWorker(w, entry, key, work)
}

func runTaskWorker(w *Window, entry *taskEntry, key string, work func(ctx TaskContext) func(cx *Cx)) {
	var (
		updateFn func(*Cx)
		panicked bool
		panicVal any
	)
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				panicked = true
				panicVal = rec
			}
		}()
		tctx := TaskContext{
			Context: entry.ctx,
			app:     w.app,
			win:     w,
			entry:   entry,
		}
		updateFn = work(tctx)
	}()

	entry.finishWorker()

	if panicked {
		panicErr := fmt.Errorf("core: Cx.Task(%q) panic: %v", key, panicVal)
		posted := w.app.postExternalForWindow(w, func() {
			defer entry.releasePending()
			w.runTaskPanic(entry, panicErr)
		}, func() {
			entry.releasePending()
		})
		if !posted {
			entry.releasePending()
		}
		return
	}

	posted := w.app.postExternalForWindow(w, func() {
		defer entry.releasePending()
		w.runTaskCompletion(entry, updateFn)
	}, func() {
		entry.releasePending()
	})
	if !posted {
		entry.releasePending()
	}
}

func (cx *Cx) hasLiveAsyncWindow() bool {
	return cx.offline == nil && cx.win != nil && !cx.win.isAsyncUnavailable()
}

// CancelTask cancels the active task identified by (ownerNodeID, key), if any.
// Panics with a lifecycle phase error during forbidden phases or producingFrame.
// No-op when cx is nil, offline, has no live window, or no matching task exists.
func (cx *Cx) CancelTask(key string) {
	if cx == nil {
		return
	}
	app := cx.app
	var p *framePipeline
	if cx.win != nil {
		if app == nil {
			app = cx.win.app
		}
		p = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(app, p, "Cx.CancelTask")
	if !cx.hasLiveAsyncWindow() {
		return
	}
	ownerNodeID, _, ok := resolveAsyncOwner(cx, cx.win)
	if !ok {
		return
	}
	tk := taskKey{ownerNodeID: ownerNodeID, key: key}
	if entry := cx.win.async.tasks[tk]; entry != nil {
		delete(cx.win.async.tasks, tk)
		entry.cancelAndClear()
	}
}

// TaskRunning reports whether a task identified by (ownerNodeID, key) is
// currently active (not yet completed, canceled, or replaced). Because this is
// an untracked snapshot query, calling it during Build, Computed, or Disposing
// panics with a lifecycle phase error (matching Peek).
func (cx *Cx) TaskRunning(key string) bool {
	if cx == nil {
		return false
	}
	app := cx.app
	if app == nil && cx.win != nil {
		app = cx.win.app
	}
	checkPeekAllowed(app, "Cx.TaskRunning")
	if !cx.hasLiveAsyncWindow() {
		return false
	}
	ownerNodeID, _, ok := resolveAsyncOwner(cx, cx.win)
	if !ok {
		return false
	}
	return cx.win.async.tasks[taskKey{ownerNodeID: ownerNodeID, key: key}] != nil
}

var _ context.Context = TaskContext{}
