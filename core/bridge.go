package core

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/corebridge"
)

var (
	errAppClosed = errors.New("core: app is closed")
	errNilHook   = errors.New("core: agent hook must not be nil")
)

const (
	runSyncPending uint32 = iota
	runSyncRunning
	runSyncCancelled
)

type agentHookEntry struct {
	id                uint64
	hook              corebridge.AgentHook
	attachedCommitSeq uint64
}

var nextAgentHookID atomic.Uint64

func init() {
	corebridge.Register(corebridge.Extractor{
		AppBridge:    appBridgeFromAny,
		NewHeadless:  newHeadlessFromConfig,
		EncodeLocale: encodeLocaleToBridgeDTO,
	})
}

func appBridgeFromAny(app any) corebridge.AppHandle {
	a, ok := app.(*App)
	if !ok || a == nil {
		return nil
	}
	return a.newBridgeHandle()
}

func newHeadlessFromConfig(cfg corebridge.HeadlessConfig) corebridge.HeadlessHandle {
	return newHeadlessCore(cfg)
}

func (a *App) newBridgeHandle() corebridge.AppHandle {
	return &appBridgeHandle{app: a}
}

type appBridgeHandle struct {
	app *App
}

type extPostItem struct {
	win          *Window
	slot         *componentSlot
	ownerNodeID  NodeID
	bgDiagnostic bool
	fn           func()
	cxFn         func(*Cx)
	onDrop       func()
}

func (item extPostItem) isEmpty() bool {
	return item.fn == nil && item.cxFn == nil && item.onDrop == nil
}

func (item extPostItem) shouldDropOnWindowClose(win *Window, drainedToZero bool) bool {
	return item.win == win || (drainedToZero && item.bgDiagnostic)
}

func (a *App) signalHeadlessExtWake() {
	if a == nil || a.extWakeCh == nil {
		return
	}
	select {
	case a.extWakeCh <- struct{}{}:
		idleProbeRecordPostWakeup()
	default:
	}
}

func (a *App) signalExtWake() {
	if a == nil {
		return
	}
	if h := a.host.Load(); h != nil {
		h.enqueueUIPump()
		return
	}
	a.signalHeadlessExtWake()
}

// enqueueExternalPost atomically checks admission, appends item, and reserves a
// UI pump wake token in a single App.postMu -> realAppHost.pumpMu critical
// section, then dispatches plat.Post lock-free. extraLocked, if non-nil, runs
// under App.postMu (and pumpMu when hosted) and MUST NOT acquire any lock or
// invoke user code.
func (a *App) enqueueExternalPost(item extPostItem, extraLocked func() bool) bool {
	if a == nil {
		return false
	}
	var disp pumpDispatch
	var headlessWake bool

	a.postMu.Lock()
	h := a.host.Load()
	if h != nil {
		h.pumpMu.Lock()
		if !a.canAcceptExternalPostLockedWithHost(h) || (extraLocked != nil && !extraLocked()) {
			h.pumpMu.Unlock()
			a.postMu.Unlock()
			return false
		}
		a.extPosts.queue = append(a.extPosts.queue, item)
		disp = h.reservePumpWakeLocked(a.plat)
		h.pumpMu.Unlock()
		a.postMu.Unlock()
	} else {
		if !a.canAcceptExternalPostLockedWithHost(nil) || (extraLocked != nil && !extraLocked()) {
			a.postMu.Unlock()
			return false
		}
		a.extPosts.queue = append(a.extPosts.queue, item)
		headlessWake = true
		a.postMu.Unlock()
	}

	if disp.plat != nil {
		disp.host.dispatchPumpWake(disp.plat, disp.tok)
	} else if headlessWake {
		a.signalHeadlessExtWake()
	}
	return true
}

func (a *App) canAcceptWindow() bool {
	if a == nil {
		return false
	}
	a.postMu.Lock()
	ok := a.lifeState == appAlive
	a.postMu.Unlock()
	return ok
}

func (a *App) postExternalWithDrop(fn func(), onDrop func()) bool {
	if a == nil || fn == nil {
		return false
	}
	return a.enqueueExternalPost(extPostItem{
		fn:     fn,
		onDrop: onDrop,
	}, nil)
}

// postExternalIfAliveAndCondWithDrop atomically checks app liveness, optional
// window liveness, and an optional lock-free allow predicate under a.postMu
// before enqueuing. allow MUST NOT acquire any lock or invoke user code.
func (a *App) postExternalIfAliveAndCondWithDrop(win *Window, allow func() bool, fn func(), onDrop func()) bool {
	return a.enqueueExternalPost(extPostItem{
		win:    win,
		fn:     fn,
		onDrop: onDrop,
	}, func() bool {
		if win != nil && win.async.closedAtomic.Load() {
			return false
		}
		return allow == nil || allow()
	})
}

func (a *App) postExternalIfAliveWithDrop(fn func(), onDrop func()) bool {
	return a.postExternalIfAliveAndCondWithDrop(nil, nil, fn, onDrop)
}

func (a *App) postExternal(fn func()) bool {
	return a.postExternalWithDrop(fn, nil)
}

func (a *App) postExternalForWindow(w *Window, fn func(), onDrop func()) bool {
	if a == nil || w == nil || fn == nil {
		return false
	}
	if !a.enqueueExternalPost(extPostItem{
		win:    w,
		fn:     fn,
		onDrop: onDrop,
	}, func() bool {
		return !w.async.closedAtomic.Load()
	}) {
		return false
	}
	// Production invariant: only headless windows wake via onNeedsFrame from
	// off-UI posts; real native windows wake on the UI thread via pumpGate.
	w.wakeHeadlessNeedsFrame()
	return true
}

func (a *App) postExternalCxForWindow(w *Window, slot *componentSlot, ownerNodeID NodeID, cxFn func(*Cx)) bool {
	if a == nil || w == nil || cxFn == nil {
		return false
	}
	if !a.enqueueExternalPost(extPostItem{
		win:         w,
		slot:        slot,
		ownerNodeID: ownerNodeID,
		cxFn:        cxFn,
	}, func() bool {
		return !w.async.closedAtomic.Load() && (slot == nil || !slot.dead.Load())
	}) {
		return false
	}
	// Production invariant: only headless windows wake via onNeedsFrame from
	// off-UI posts; real native windows wake on the UI thread via pumpGate.
	w.wakeHeadlessNeedsFrame()
	return true
}

func (a *App) postBackgroundDiagnostic(fn func(), onDrop func()) bool {
	if a == nil || fn == nil {
		return false
	}
	return a.enqueueExternalPost(extPostItem{
		bgDiagnostic: true,
		fn:           fn,
		onDrop:       onDrop,
	}, func() bool {
		return a.drainableWinCount > 0
	})
}

func (h *appBridgeHandle) Post(fn func()) bool {
	if h == nil || h.app == nil {
		return false
	}
	return h.app.postExternal(fn)
}

func (h *appBridgeHandle) RunSync(ctx context.Context, fn func()) error {
	if h == nil || h.app == nil {
		return errAppClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	a := h.app
	if !h.Alive() {
		return errAppClosed
	}
	if fn == nil {
		return nil
	}
	if a.isSameGoroutineAsCreator() {
		tok := pushActiveUIApp(a)
		defer popActiveUIApp(tok)
		fn()
		return nil
	}

	done := make(chan struct{})
	var state atomic.Uint32
	var completed bool
	var panicVal any

	ok := h.Post(func() {
		if !state.CompareAndSwap(runSyncPending, runSyncRunning) {
			return
		}
		defer func() {
			if !completed {
				panicVal = recover()
			}
			close(done)
		}()
		fn()
		completed = true
	})
	if !ok {
		return errAppClosed
	}

	select {
	case <-done:
	case <-a.stoppingCh:
		if state.CompareAndSwap(runSyncPending, runSyncCancelled) {
			return errAppClosed
		}
		<-done
	case <-ctx.Done():
		if state.CompareAndSwap(runSyncPending, runSyncCancelled) {
			return ctx.Err()
		}
		<-done
	}
	if !completed {
		panic(panicVal)
	}
	return nil
}

var (
	_ corebridge.OffscreenScreenshotConfig = (*appBridgeHandle)(nil)
	_ corebridge.ActivationBridge          = (*appBridgeHandle)(nil)
	_ corebridge.GeometryBridge            = (*appBridgeHandle)(nil)
)

func (h *appBridgeHandle) WindowGeometry(window any) (corebridge.WindowGeometryDTO, bool) {
	if h == nil || h.app == nil {
		return corebridge.WindowGeometryDTO{}, false
	}
	h.app.checkUIThread("App.WindowGeometry")
	// Closed windows stay readable, so this must not check h.app.isAlive().
	w, ok := window.(*Window)
	if !ok || w == nil || w.app != h.app {
		return corebridge.WindowGeometryDTO{}, false
	}
	return w.geometryDTO(), true
}

// Caller corebridge.DeliverSecondInstance guarantees h != nil && h.app != nil.
func (h *appBridgeHandle) DeliverSecondInstance(payload corebridge.SecondInstancePayload) bool {
	return h.app.deliverSecondInstance(payload)
}

func (h *appBridgeHandle) HasOffscreenRasterizerFactory() bool {
	if h == nil || h.app == nil {
		return false
	}
	h.app.checkUIThread("App.HasOffscreenRasterizerFactory")
	if !h.app.isAlive() {
		return false
	}
	return h.app.offscreenRasterFactory != nil
}

func (h *appBridgeHandle) SetOffscreenRasterizerFactory(factory corebridge.OffscreenRasterizerFactory) {
	if h == nil || h.app == nil {
		return
	}
	h.app.checkUIThread("App.SetOffscreenRasterizerFactory")
	checkWriteAllowed(h.app, "App.SetOffscreenRasterizerFactory")
	if !h.app.isAlive() {
		return
	}
	h.app.offscreenRasterFactory = factory
	var closePanic any
	for _, w := range slices.Clone(h.app.windows) {
		if w != nil {
			closePanic = mergePanic(closePanic, callRecover(w.closeScreenshot))
		}
	}
	if closePanic != nil {
		panic(closePanic)
	}
}

func (h *appBridgeHandle) Alive() bool {
	if h == nil || h.app == nil {
		return false
	}
	a := h.app
	a.postMu.Lock()
	ok := a.canAcceptExternalPostLocked()
	a.postMu.Unlock()
	return ok
}

func (h *appBridgeHandle) AttachAgentHook(hook corebridge.AgentHook) (detach func(), err error) {
	if h == nil || h.app == nil {
		return nil, errAppClosed
	}
	if isNilAgentHook(hook) {
		return nil, errNilHook
	}
	a := h.app
	id := nextAgentHookID.Add(1)
	a.postMu.Lock()
	if !a.canAcceptExternalPostLocked() {
		a.postMu.Unlock()
		return nil, errAppClosed
	}
	a.agentHooks = append(a.agentHooks, agentHookEntry{
		id:                id,
		hook:              hook,
		attachedCommitSeq: a.frameCommitSeq.Load(),
	})
	a.agentHookCount.Store(int32(len(a.agentHooks)))
	a.postMu.Unlock()

	var once sync.Once
	detach = func() {
		once.Do(func() {
			a.postMu.Lock()
			for i, entry := range a.agentHooks {
				if entry.id == id {
					copy(a.agentHooks[i:], a.agentHooks[i+1:])
					a.agentHooks[len(a.agentHooks)-1] = agentHookEntry{}
					a.agentHooks = a.agentHooks[:len(a.agentHooks)-1]
					a.agentHookCount.Store(int32(len(a.agentHooks)))
					break
				}
			}
			a.postMu.Unlock()
		})
	}
	return detach, nil
}

func isNilAgentHook(h corebridge.AgentHook) bool {
	if h == nil {
		return true
	}
	rv := reflect.ValueOf(h)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan, reflect.Interface:
		return rv.IsNil()
	default:
		return false
	}
}

func (a *App) isAlive() bool {
	if a == nil {
		return false
	}
	a.postMu.Lock()
	alive := a.lifeState != appClosed && !a.closingFinalized
	a.postMu.Unlock()
	return alive
}

func (a *App) extractMatchingDrainBatchLocked(win *Window, drainedToZero bool, dst []extPostItem) []extPostItem {
	if !a.extPosts.draining || a.extPosts.drainHead >= len(a.extPosts.drainBatch) {
		return dst
	}
	for i := a.extPosts.drainHead; i < len(a.extPosts.drainBatch); i++ {
		item := a.extPosts.drainBatch[i]
		if item.isEmpty() {
			continue
		}
		if item.shouldDropOnWindowClose(win, drainedToZero) {
			a.extPosts.drainBatch[i] = extPostItem{}
			if item.onDrop != nil {
				dst = append(dst, item)
			}
		}
	}
	return dst
}

func (a *App) extractMatchingQueueLocked(win *Window, drainedToZero bool, dst []extPostItem) []extPostItem {
	if len(a.extPosts.queue) == 0 {
		return dst
	}
	kept := a.extPosts.queue[:0]
	for i := range a.extPosts.queue {
		item := a.extPosts.queue[i]
		a.extPosts.queue[i] = extPostItem{}
		if item.shouldDropOnWindowClose(win, drainedToZero) {
			if item.onDrop != nil {
				dst = append(dst, item)
			}
			continue
		}
		kept = append(kept, item)
	}
	a.extPosts.queue = kept
	if len(a.extPosts.queue) == 0 {
		a.extPosts.queue = nil
	}
	return dst
}

func (a *App) closeWindowExternalPosts(win *Window) []extPostItem {
	if a == nil || win == nil {
		return nil
	}
	a.postMu.Lock()
	firstClose := !win.async.closedAtomic.Swap(true)
	drainedToZero := false
	if firstClose && win.async.countedDrainable {
		win.async.countedDrainable = false
		if a.drainableWinCount > 0 {
			a.drainableWinCount--
			if a.drainableWinCount == 0 {
				drainedToZero = true
			}
		}
	}
	var dropped []extPostItem
	dropped = a.extractMatchingDrainBatchLocked(win, drainedToZero, dropped)
	dropped = a.extractMatchingQueueLocked(win, drainedToZero, dropped)
	a.postMu.Unlock()
	return dropped
}

func (a *App) runSingleDropCallback(item extPostItem) any {
	if item.onDrop == nil {
		return nil
	}
	return callRecover(item.onDrop)
}

func (a *App) runDropCallbacksCollectPanic(items []extPostItem) any {
	var merged any
	for i := range items {
		item := items[i]
		items[i] = extPostItem{}
		merged = mergePanic(merged, a.runSingleDropCallback(item))
	}
	return merged
}

func collectDropCallbacks(rem []extPostItem) []extPostItem {
	var toDrop []extPostItem
	for i := range rem {
		if rem[i].onDrop != nil {
			toDrop = append(toDrop, rem[i])
		}
		rem[i] = extPostItem{}
	}
	return toDrop
}

func (a *App) requeueLiveExternalItemsLocked(rem []extPostItem) []extPostItem {
	var toDrop []extPostItem
	live := make([]extPostItem, 0, len(rem)+len(a.extPosts.queue))
	for i := range rem {
		item := rem[i]
		rem[i] = extPostItem{}
		if item.isEmpty() {
			continue
		}
		dropWin := item.win != nil && item.win.async.closedAtomic.Load()
		dropDiag := item.bgDiagnostic && a.drainableWinCount == 0
		if dropWin || dropDiag {
			if item.onDrop != nil {
				toDrop = append(toDrop, item)
			}
			continue
		}
		live = append(live, item)
	}
	if len(live) > 0 {
		live = append(live, a.extPosts.queue...)
		a.extPosts.queue = live
	}
	return toDrop
}

func (a *App) finishDrainExternalPostsLocked() []extPostItem {
	var toDrop []extPostItem
	a.postMu.Lock()
	batch := a.extPosts.drainBatch
	head := a.extPosts.drainHead
	a.extPosts.drainBatch = nil
	a.extPosts.drainHead = 0
	a.extPosts.draining = false
	if head < len(batch) {
		rem := batch[head:]
		if !a.canAcceptExternalPostLocked() {
			toDrop = collectDropCallbacks(rem)
		} else {
			toDrop = a.requeueLiveExternalItemsLocked(rem)
		}
	}
	a.postMu.Unlock()
	return toDrop
}

func (a *App) popNextDrainExternalItem() (extPostItem, bool) {
	a.postMu.Lock()
	defer a.postMu.Unlock()
	batch := a.extPosts.drainBatch
	for a.extPosts.drainHead < len(batch) {
		idx := a.extPosts.drainHead
		a.extPosts.drainHead++
		item := batch[idx]
		batch[idx] = extPostItem{}
		if item.isEmpty() {
			continue
		}
		return item, true
	}
	return extPostItem{}, false
}

func (a *App) runExternalPostItem(item extPostItem) {
	if item.fn != nil {
		item.fn()
		return
	}
	if item.cxFn == nil || item.win == nil {
		return
	}
	item.win.runScopedCallback(item.slot, item.ownerNodeID, item.cxFn)
}

const maxPostCloseExternalDrainRounds = 64

func (a *App) hasDrainableAppExternalPosts() bool {
	if !a.canAcceptWindow() || len(a.windows) > 0 || a.isVerifyReadOnly() {
		return false
	}
	a.postMu.Lock()
	hasMore := !a.extPosts.draining && len(a.extPosts.queue) > 0
	a.postMu.Unlock()
	return hasMore
}

func (a *App) drainExternalPosts() {
	if a == nil {
		return
	}
	hadWindows := len(a.windows) > 0
	if !a.drainExternalPostsOnce() || !hadWindows {
		return
	}
	for range maxPostCloseExternalDrainRounds {
		if !a.hasDrainableAppExternalPosts() || !a.drainExternalPostsOnce() {
			return
		}
	}
}

func (a *App) drainExternalPostsOnce() (completed bool) {
	a.postMu.Lock()
	if !a.canAcceptExternalPostLocked() || a.extPosts.draining || len(a.extPosts.queue) == 0 {
		a.postMu.Unlock()
		return false
	}
	a.extPosts.drainBatch = a.extPosts.queue
	a.extPosts.queue = nil
	a.extPosts.drainHead = 0
	a.extPosts.draining = true
	a.postMu.Unlock()

	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)

	abortedByClose := false
	defer func() {
		panicking := !completed && !abortedByClose
		var activePanic any
		if panicking {
			activePanic = recover()
		}
		toDrop := a.finishDrainExternalPostsLocked()
		dropPanic := a.runDropCallbacksCollectPanic(toDrop)
		if finalPanic := mergePanic(activePanic, dropPanic); finalPanic != nil {
			a.wakeWindowsWithPendingSideEffectsSafe()
			panic(finalPanic)
		}
		if completed && !abortedByClose {
			a.flushDirtyCursors()
		}
	}()

	for {
		select {
		case <-a.stoppingCh:
			abortedByClose = true
			return false
		default:
		}
		item, ok := a.popNextDrainExternalItem()
		if !ok {
			completed = true
			return true
		}
		if item.win != nil && (item.win.closed || item.win.async.closedAtomic.Load()) {
			if pv := a.runSingleDropCallback(item); pv != nil {
				panic(pv)
			}
			continue
		}
		a.runExternalPostItem(item)
	}
}

func (a *App) isExtDraining() bool {
	if a == nil {
		return false
	}
	a.postMu.Lock()
	draining := a.extPosts.draining
	a.postMu.Unlock()
	return draining
}

func (a *App) removeWindow(win *Window) {
	if a == nil {
		return
	}
	for i, w := range a.windows {
		if w == win {
			copy(a.windows[i:], a.windows[i+1:])
			a.windows[len(a.windows)-1] = nil
			a.windows = a.windows[:len(a.windows)-1]
			break
		}
	}
}

func (a *App) snapshotHooks() []agentHookEntry {
	if a == nil {
		return nil
	}
	a.postMu.Lock()
	if len(a.agentHooks) == 0 {
		a.postMu.Unlock()
		return nil
	}
	out := make([]agentHookEntry, len(a.agentHooks))
	copy(out, a.agentHooks)
	a.postMu.Unlock()
	return out
}

func (a *App) notifyWindowAdded(w *Window) {
	aw := w.agentWindow()
	for _, entry := range a.snapshotHooks() {
		entry.hook.OnWindowAdded(aw)
	}
}

func (a *App) notifyWindowRemovedCollectPanic(w *Window) any {
	aw := w.agentWindow()
	var merged any
	for _, entry := range a.snapshotHooks() {
		merged = mergePanic(merged, callRecover(func() {
			entry.hook.OnWindowRemoved(aw)
		}))
	}
	return merged
}

func (a *App) hasPendingExternalPostsIgnoringCurrent() bool {
	if a == nil {
		return false
	}
	a.postMu.Lock()
	defer a.postMu.Unlock()
	if len(a.extPosts.queue) > 0 {
		return true
	}
	if !a.extPosts.draining {
		return false
	}
	for i := a.extPosts.drainHead; i < len(a.extPosts.drainBatch); i++ {
		if !a.extPosts.drainBatch[i].isEmpty() {
			return true
		}
	}
	return false
}

func (a *App) notifyAllResolveWaitersIfIdle() {
	if a == nil || a.agentHookCount.Load() == 0 {
		return
	}
	for _, w := range slices.Clone(a.windows) {
		if w != nil && !w.closed {
			a.notifyResolveWaitersIfIdle(w)
		}
	}
}

func (a *App) notifyResolveWaitersIfIdle(w *Window) {
	if a == nil || w == nil || w.closed || a.agentHookCount.Load() == 0 {
		return
	}
	if w.isBusyForAgent() {
		return
	}
	quiescent := w.isQuiescentForAgent()
	commitSeq := w.lastCommitSeq
	hasNewCommit := commitSeq > w.lastNotifiedCommitSeq
	if !quiescent && !hasNewCommit {
		return
	}
	if hasNewCommit {
		w.lastNotifiedCommitSeq = commitSeq
	}
	aw := w.agentWindow()
	for _, entry := range a.snapshotHooks() {
		if quiescent || (hasNewCommit && commitSeq > entry.attachedCommitSeq) {
			entry.hook.OnResolveWaiters(aw)
		}
	}
}

func (a *App) findDrainingUnmountWindow() *Window {
	for _, w := range a.windows {
		if w != nil && w.pipeline != nil && w.pipeline.lifecycle.drainingUnmounts {
			return w
		}
	}
	return nil
}

func (a *App) deferOrFinishCloseApp(firstPanic any) {
	if a.closeBarrier.finalizingWinDepth > 0 {
		a.closeBarrier.pendingCloseApp = true
		a.closeBarrier.pendingPanic = mergePanic(a.closeBarrier.pendingPanic, firstPanic)
		return
	}
	if drainWin := a.findDrainingUnmountWindow(); drainWin != nil {
		drainWin.pipeline.lifecycle.onUnmountBatchDone = append(drainWin.pipeline.lifecycle.onUnmountBatchDone, func(bool) {
			a.deferOrFinishCloseApp(firstPanic)
		})
		return
	}
	a.finishCloseApp(firstPanic)
}

func (a *App) drainPendingCloseAppAfterFinalize() any {
	if a == nil || a.closeBarrier.finalizingWinDepth > 0 || !a.closeBarrier.pendingCloseApp {
		return nil
	}
	pendingPanic := a.closeBarrier.pendingPanic
	a.closeBarrier.pendingCloseApp = false
	a.closeBarrier.pendingPanic = nil
	return callRecover(func() {
		a.deferOrFinishCloseApp(pendingPanic)
	})
}

func (a *App) extractAllExternalPostsOnCloseLocked() []extPostItem {
	var dropped []extPostItem
	if a.extPosts.draining && a.extPosts.drainHead < len(a.extPosts.drainBatch) {
		dropped = append(dropped, collectDropCallbacks(a.extPosts.drainBatch[a.extPosts.drainHead:])...)
	}
	if len(a.extPosts.queue) > 0 {
		dropped = append(dropped, collectDropCallbacks(a.extPosts.queue)...)
		a.extPosts.queue = nil
	}
	return dropped
}

func (a *App) finishCloseApp(firstPanic any) {
	// Step 1 (under postMu): enter appClosing (closing stoppingCh once),
	// acquire the one-shot closingFinalized latch, and detach queues/hooks/ledgers.
	a.postMu.Lock()
	a.enterAppClosingLocked()
	if a.closingFinalized {
		a.postMu.Unlock()
		if firstPanic != nil {
			panic(firstPanic)
		}
		return
	}
	a.closingFinalized = true
	hooks := a.agentHooks
	a.agentHooks = nil
	a.agentHookCount.Store(0)
	dropped := a.extractAllExternalPostsOnCloseLocked()
	a.bindings = nil
	a.actions = nil
	a.actionHandlers = nil
	a.errLedger.reset()
	a.onError = nil
	clear(a.pendingOnErrors)
	a.pendingOnErrors = nil
	a.pendingOnErrorDropped = 0
	a.pendingOverflowWake = false
	a.postMu.Unlock()

	// Step 2 (unlocked): run all resource/service cleanup.
	a.clearPendingEffectsAndSelectors()
	if len(a.postQueue) > 0 {
		clear(a.postQueue)
		a.postQueue = a.postQueue[:0]
	}
	if len(a.pendingImageUpdates) > 0 {
		clear(a.pendingImageUpdates)
		a.pendingImageUpdates = nil
	}
	if a.postScheduled {
		a.postScheduled = false
	}

	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)

	a.offscreenRasterFactory = nil
	firstPanic = mergePanic(firstPanic, a.abortSystemServicesOnClose())
	firstPanic = mergePanic(firstPanic, callRecover(a.closeSystemEnvOnClose))
	for _, w := range slices.Clone(a.windows) {
		if w != nil {
			firstPanic = mergePanic(firstPanic, closeWindowResourcesCollectPanic(w))
		}
	}
	firstPanic = mergePanic(firstPanic, a.clipboard.closeAll(a))
	firstPanic = mergePanic(firstPanic, a.abortAllFilePanelsOnAppClose())
	firstPanic = mergePanic(firstPanic, a.abortAllExternalDragOutsOnAppClose())

	dropPanic := a.runDropCallbacksCollectPanic(dropped)
	var hookPanic any
	for _, entry := range hooks {
		hookPanic = mergePanic(hookPanic, callRecover(entry.hook.OnAppClosing))
	}
	var fontPanic any
	if a.allRenderExecutorsStopped() {
		fontPanic = a.closeFontsCollectPanic()
	}

	// Step 3 (under postMu): commit terminal appClosed state and close closedCh.
	a.postMu.Lock()
	if a.lifeState != appClosed {
		a.lifeState = appClosed
		close(a.closedCh)
	}
	a.postMu.Unlock()

	if finalPanic := mergePanic(mergePanic(mergePanic(firstPanic, dropPanic), hookPanic), fontPanic); finalPanic != nil {
		panic(finalPanic)
	}
}

func closeWindowResourcesCollectPanic(w *Window) any {
	w.pendingInsets = nil
	w.cursor.resetOnClose()
	var merged any
	merged = mergePanic(merged, callRecover(func() { _, _, _, _ = w.clearEnvValuesSilent() }))
	merged = mergePanic(merged, callRecover(w.closeCanvasResources))
	merged = mergePanic(merged, callRecover(w.closeScreenshot))
	merged = mergePanic(merged, callRecover(func() { w.metricFlushPending() }))
	merged = mergePanic(merged, callRecover(w.timers.closeAll))
	merged = mergePanic(merged, callRecover(w.async.cancelAllTasks))
	if w.pipeline != nil {
		clear(w.pipeline.lifecycle.pendingHiddenDismissals)
		w.pipeline.lifecycle.pendingHiddenDismissals = nil
		if w.pipeline.tree != nil {
			merged = mergePanic(merged, callRecover(func() {
				_ = w.pipeline.tree.unbindOverflowStatesForClose()
			}))
		}
	}
	return merged
}

func (a *App) closeBareWindowCollectPanic(w *Window) any {
	if w.closed {
		return nil
	}
	w.freezeHeadlessGeometryOnClose()
	w.closed = true
	var merged any
	merged = mergePanic(merged, callRecover(func() { a.cancelSystemOpsByWindow(w, true) }))
	merged = mergePanic(merged, callRecover(w.onCloseSystemIntegration))
	merged = mergePanic(merged, closeWindowResourcesCollectPanic(w))
	var dropped []extPostItem
	merged = mergePanic(merged, callRecover(func() { dropped = a.closeWindowExternalPosts(w) }))
	merged = mergePanic(merged, a.runDropCallbacksCollectPanic(dropped))
	return merged
}

func (a *App) closeApp() {
	a.closeAppInternal(false)
}

func (a *App) closeAppInternal(alreadyClosing bool) {
	if a == nil {
		return
	}
	if eff := a.effectivePhase(); eff != phaseIdle && eff != phaseDraining {
		a.checkUIThread("App.Close")
		panic(lifecyclePhaseError{op: "App.Close", phase: eff.String()})
	}
	if a.isVerifyReadOnly() {
		a.checkUIThread("App.Close")
		panic(lifecyclePhaseError{op: "App.Close", phase: phaseVerifyReadOnly.String()})
	}
	if a.hasAnyWindowProducingFrame() {
		a.checkUIThread("App.Close")
		panic(lifecyclePhaseError{op: "App.Close", phase: "producingFrame"})
	}
	a.postMu.Lock()
	if alreadyClosing {
		if a.lifeState == appClosed || a.closingFinalized {
			a.postMu.Unlock()
			return
		}
		a.enterAppClosingLocked()
	} else {
		if a.lifeState != appAlive {
			a.postMu.Unlock()
			return
		}
		a.enterAppClosingLocked()
	}
	a.postMu.Unlock()

	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)

	var firstPanic any
	defer func() {
		firstPanic = mergePanic(firstPanic, recover())
		a.deferOrFinishCloseApp(firstPanic)
	}()
	for _, w := range slices.Clone(a.windows) {
		if w == nil {
			continue
		}
		if w.closeSelf != nil {
			firstPanic = mergePanic(firstPanic, callRecover(w.closeSelf))
			continue
		}
		firstPanic = mergePanic(firstPanic, a.closeBareWindowCollectPanic(w))
	}
}

func (a *App) isSameGoroutineAsCreator() bool {
	if a == nil {
		return false
	}
	gid := currentGoroutineID()
	if gid == 0 {
		return false
	}
	return a.uiGID.Load() == gid
}

var goroutineIDBufPool = sync.Pool{
	New: func() any { return new([64]byte) },
}

func currentGoroutineID() uint64 {
	buf, _ := goroutineIDBufPool.Get().(*[64]byte)
	n := runtime.Stack(buf[:], false)
	const prefix = "goroutine "
	var id uint64
	if n > len(prefix) {
		for i := len(prefix); i < n; i++ {
			c := buf[i]
			if c == ' ' {
				break
			}
			if c < '0' || c > '9' {
				id = 0
				break
			}
			id = id*10 + uint64(c-'0')
		}
	}
	goroutineIDBufPool.Put(buf)
	return id
}

func mapCoreCapabilityToBridge(c Capability) uint8 {
	switch c {
	case Read:
		return corebridge.AgentCapRead
	case Interact:
		return corebridge.AgentCapInteract
	case Mutate:
		return corebridge.AgentCapMutate
	default:
		return corebridge.AgentCapSensitive
	}
}

func collectActiveBridgeActions(a *App, op string, maxCap uint8) []corebridge.AgentActionInfo {
	if a == nil {
		return nil
	}
	a.checkUIThread(op)
	if !a.isAlive() {
		return nil
	}
	r := a.actions
	if r == nil || len(r.active) == 0 {
		return nil
	}
	var out []corebridge.AgentActionInfo
	for _, m := range r.active {
		mappedCap := mapCoreCapabilityToBridge(m.cap)
		if mappedCap <= maxCap {
			out = append(out, corebridge.AgentActionInfo{
				Name:       m.name,
				Capability: mappedCap,
				HasArg:     m.argTyp != nil,
			})
		}
	}
	slices.SortFunc(out, func(a, b corebridge.AgentActionInfo) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func (h *appBridgeHandle) AgentActionsUpTo(maxCap uint8) []corebridge.AgentActionInfo {
	if h == nil {
		return nil
	}
	return collectActiveBridgeActions(h.app, "AgentActionCatalog.AgentActionsUpTo", maxCap)
}

func (h *appBridgeHandle) AgentLookupAction(name string) (corebridge.AgentActionInfo, bool) {
	if h == nil || h.app == nil {
		return corebridge.AgentActionInfo{}, false
	}
	h.app.checkUIThread("AgentActionCatalog.AgentLookupAction")
	if !h.app.isAlive() {
		return corebridge.AgentActionInfo{}, false
	}
	r := h.app.actions
	if r == nil || len(r.active) == 0 {
		return corebridge.AgentActionInfo{}, false
	}
	m := r.active[name]
	if m == nil {
		return corebridge.AgentActionInfo{}, false
	}
	return corebridge.AgentActionInfo{
		Name:       m.name,
		Capability: mapCoreCapabilityToBridge(m.cap),
		HasArg:     m.argTyp != nil,
	}, true
}

var (
	_ corebridge.AppHandle          = (*appBridgeHandle)(nil)
	_ corebridge.AgentActionCatalog = (*appBridgeHandle)(nil)
)
