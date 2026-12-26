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
	id   uint64
	hook corebridge.AgentHook
}

var nextAgentHookID atomic.Uint64

func init() {
	corebridge.Register(corebridge.Extractor{
		AppBridge:   appBridgeFromAny,
		NewHeadless: newHeadlessFromConfig,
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

func (a *App) signalExtWake() {
	if a == nil || a.extWakeCh == nil {
		return
	}
	select {
	case a.extWakeCh <- struct{}{}:
	default:
	}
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

func (a *App) postExternal(fn func()) bool {
	if a == nil || fn == nil {
		return false
	}
	a.postMu.Lock()
	if a.lifeState == appClosed {
		a.postMu.Unlock()
		return false
	}
	a.extPostQueue = append(a.extPostQueue, extPostItem{fn: fn})
	a.postMu.Unlock()
	a.signalExtWake()
	return true
}

func (a *App) postExternalForWindow(w *Window, fn func(), onDrop func()) bool {
	if a == nil || w == nil || fn == nil {
		return false
	}
	a.postMu.Lock()
	if a.lifeState == appClosed || w.async.closedAtomic.Load() {
		a.postMu.Unlock()
		return false
	}
	a.extPostQueue = append(a.extPostQueue, extPostItem{
		win:    w,
		fn:     fn,
		onDrop: onDrop,
	})
	a.postMu.Unlock()
	a.signalExtWake()
	w.wakeOnNeedsFrame()
	return true
}

func (a *App) postExternalCxForWindow(w *Window, slot *componentSlot, ownerNodeID NodeID, cxFn func(*Cx)) bool {
	if a == nil || w == nil || cxFn == nil {
		return false
	}
	a.postMu.Lock()
	if a.lifeState == appClosed || w.async.closedAtomic.Load() || (slot != nil && slot.dead.Load()) {
		a.postMu.Unlock()
		return false
	}
	a.extPostQueue = append(a.extPostQueue, extPostItem{
		win:         w,
		slot:        slot,
		ownerNodeID: ownerNodeID,
		cxFn:        cxFn,
	})
	a.postMu.Unlock()
	a.signalExtWake()
	w.wakeOnNeedsFrame()
	return true
}

func (a *App) postBackgroundDiagnostic(fn func(), onDrop func()) bool {
	if a == nil || fn == nil {
		return false
	}
	a.postMu.Lock()
	if a.lifeState == appClosed || a.drainableWinCount <= 0 {
		a.postMu.Unlock()
		return false
	}
	a.extPostQueue = append(a.extPostQueue, extPostItem{
		bgDiagnostic: true,
		fn:           fn,
		onDrop:       onDrop,
	})
	a.postMu.Unlock()
	a.signalExtWake()
	return true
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
	case <-a.closedCh:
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

func (h *appBridgeHandle) Alive() bool {
	if h == nil || h.app == nil {
		return false
	}
	return h.app.isAlive()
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
	if a.lifeState == appClosed {
		a.postMu.Unlock()
		return nil, errAppClosed
	}
	a.agentHooks = append(a.agentHooks, agentHookEntry{id: id, hook: hook})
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
	alive := a.lifeState != appClosed
	a.postMu.Unlock()
	return alive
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
	if len(a.extPostQueue) > 0 {
		kept := a.extPostQueue[:0]
		for i := range a.extPostQueue {
			item := a.extPostQueue[i]
			a.extPostQueue[i] = extPostItem{}
			if item.win == win || (drainedToZero && item.bgDiagnostic) {
				if item.onDrop != nil {
					dropped = append(dropped, item)
				}
				continue
			}
			kept = append(kept, item)
		}
		a.extPostQueue = kept
		if len(a.extPostQueue) == 0 {
			a.extPostQueue = nil
		}
	}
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
	live := make([]extPostItem, 0, len(rem)+len(a.extPostQueue))
	for i := range rem {
		item := rem[i]
		rem[i] = extPostItem{}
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
		live = append(live, a.extPostQueue...)
		a.extPostQueue = live
	}
	return toDrop
}

func (a *App) requeueOrDropExternalBatch(rem []extPostItem) []extPostItem {
	var toDrop []extPostItem
	a.postMu.Lock()
	a.extDraining = false
	if len(rem) > 0 {
		if a.lifeState == appClosed {
			toDrop = collectDropCallbacks(rem)
		} else {
			toDrop = a.requeueLiveExternalItemsLocked(rem)
		}
	}
	a.postMu.Unlock()
	return toDrop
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

func (a *App) drainExternalPosts() {
	if a == nil {
		return
	}
	a.postMu.Lock()
	if a.lifeState == appClosed || a.extDraining || len(a.extPostQueue) == 0 {
		a.postMu.Unlock()
		return
	}
	batch := a.extPostQueue
	a.extPostQueue = nil
	a.extDraining = true
	a.postMu.Unlock()

	nextIdx := 0
	completed := false
	abortedByClose := false
	defer func() {
		panicking := !completed && !abortedByClose
		var activePanic any
		if panicking {
			activePanic = recover()
		}
		var rem []extPostItem
		if nextIdx < len(batch) {
			rem = batch[nextIdx:]
		}
		toDrop := a.requeueOrDropExternalBatch(rem)
		dropPanic := a.runDropCallbacksCollectPanic(toDrop)
		if finalPanic := mergePanic(activePanic, dropPanic); finalPanic != nil {
			panic(finalPanic)
		}
	}()

	for i := range batch {
		select {
		case <-a.closedCh:
			abortedByClose = true
			return
		default:
		}
		item := batch[i]
		batch[i] = extPostItem{}
		nextIdx = i + 1
		if item.win != nil && (item.win.closed || item.win.async.closedAtomic.Load()) {
			if pv := a.runSingleDropCallback(item); pv != nil {
				panic(pv)
			}
			continue
		}
		a.runExternalPostItem(item)
	}
	completed = true
}

func (a *App) isExtDraining() bool {
	if a == nil {
		return false
	}
	a.postMu.Lock()
	draining := a.extDraining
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
	for _, entry := range a.snapshotHooks() {
		entry.hook.OnWindowAdded(w)
	}
}

func (a *App) notifyWindowRemovedCollectPanic(w *Window) any {
	var merged any
	for _, entry := range a.snapshotHooks() {
		merged = mergePanic(merged, callRecover(func() {
			entry.hook.OnWindowRemoved(w)
		}))
	}
	return merged
}

func (a *App) notifyResolveWaiters(w *Window) {
	for _, entry := range a.snapshotHooks() {
		entry.hook.OnResolveWaiters(w)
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
	if drainWin := a.findDrainingUnmountWindow(); drainWin != nil {
		drainWin.pipeline.lifecycle.onUnmountBatchDone = append(drainWin.pipeline.lifecycle.onUnmountBatchDone, func(bool) {
			a.deferOrFinishCloseApp(firstPanic)
		})
		return
	}
	a.finishCloseApp(firstPanic)
}

func (a *App) finishCloseApp(firstPanic any) {
	a.postMu.Lock()
	if a.lifeState == appClosed {
		a.postMu.Unlock()
		if firstPanic != nil {
			panic(firstPanic)
		}
		return
	}
	a.lifeState = appClosed
	close(a.closedCh)
	hooks := a.agentHooks
	a.agentHooks = nil
	dropped := a.extPostQueue
	a.extPostQueue = nil
	a.bindings = nil
	a.actions = nil
	a.actionHandlers = nil
	a.errLedger.reset()
	a.onError = nil
	clear(a.pendingOnErrors)
	a.pendingOnErrors = nil
	a.pendingOnErrorDropped = 0
	a.postMu.Unlock()

	a.clearPendingEffectsAndSelectors()
	if len(a.postQueue) > 0 {
		clear(a.postQueue)
		a.postQueue = a.postQueue[:0]
	}
	if a.postScheduled {
		a.postScheduled = false
	}

	for _, w := range slices.Clone(a.windows) {
		if w != nil {
			w.timers.closeAll()
			w.async.cancelAllTasks()
		}
	}

	var hookPanic any
	for _, entry := range hooks {
		hookPanic = mergePanic(hookPanic, callRecover(entry.hook.OnAppClosing))
	}
	dropPanic := a.runDropCallbacksCollectPanic(dropped)
	if finalPanic := mergePanic(mergePanic(firstPanic, hookPanic), dropPanic); finalPanic != nil {
		panic(finalPanic)
	}
}

func (a *App) closeApp() {
	if a == nil {
		return
	}
	if eff := a.effectivePhase(); eff == phaseDisposing || eff == phaseMutatingInPlace {
		a.checkUIThread("App.Close")
		panic(lifecyclePhaseError{op: "App.Close", phase: eff.String()})
	}
	a.postMu.Lock()
	if a.lifeState != appAlive {
		a.postMu.Unlock()
		return
	}
	a.lifeState = appClosing
	a.postMu.Unlock()

	var firstPanic any
	for _, w := range slices.Clone(a.windows) {
		if w == nil {
			continue
		}
		if w.closeSelf != nil {
			firstPanic = mergePanic(firstPanic, callRecover(w.closeSelf))
			continue
		}
		if !w.closed {
			w.closed = true
			w.timers.closeAll()
			w.async.cancelAllTasks()
			dropped := a.closeWindowExternalPosts(w)
			firstPanic = mergePanic(firstPanic, a.runDropCallbacksCollectPanic(dropped))
		}
	}
	a.deferOrFinishCloseApp(firstPanic)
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

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	var id uint64
	for i := len(prefix); i < n; i++ {
		c := buf[i]
		if c == ' ' {
			return id
		}
		if c < '0' || c > '9' {
			return 0
		}
		id = id*10 + uint64(c-'0')
	}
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

func (h *appBridgeHandle) AgentActionsUpTo(maxCap uint8) []corebridge.AgentActionInfo {
	if h == nil || h.app == nil {
		return nil
	}
	h.app.checkUIThread("AgentActionCatalog.AgentActionsUpTo")
	if !h.app.isAlive() {
		return nil
	}
	r := h.app.actions
	if r == nil || len(r.active) == 0 {
		return nil
	}
	var out []corebridge.AgentActionInfo
	for _, m := range r.active {
		if m == nil {
			continue
		}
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
