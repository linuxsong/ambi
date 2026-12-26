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

type extPostEntry struct {
	win *Window
	fn  func()
}

func (a *App) postExternal(fn func()) bool {
	if a == nil || fn == nil {
		return false
	}
	a.postMu.Lock()
	if !a.alive {
		a.postMu.Unlock()
		return false
	}
	a.extPostQueue = append(a.extPostQueue, extPostEntry{fn: fn})
	a.postMu.Unlock()
	return true
}

func (a *App) postExternalForWindow(w *Window, fn func()) bool {
	if a == nil || w == nil || fn == nil {
		return false
	}
	a.postMu.Lock()
	if !a.alive || w.extClosed.Load() {
		a.postMu.Unlock()
		return false
	}
	a.extPostQueue = append(a.extPostQueue, extPostEntry{win: w, fn: fn})
	a.postMu.Unlock()
	return true
}

func (a *App) revokeWindowExternalPosts(w *Window) {
	if w != nil {
		w.extClosed.Store(true)
	}
	if a == nil || w == nil {
		return
	}
	a.postMu.Lock()
	if len(a.extPostQueue) > 0 {
		dst := 0
		for _, entry := range a.extPostQueue {
			if entry.win == w {
				continue
			}
			a.extPostQueue[dst] = entry
			dst++
		}
		clear(a.extPostQueue[dst:])
		a.extPostQueue = a.extPostQueue[:dst]
	}
	a.postMu.Unlock()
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
	if !a.alive {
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
	alive := a.alive
	a.postMu.Unlock()
	return alive
}

func (a *App) drainExternalPosts() {
	if a == nil {
		return
	}
	a.postMu.Lock()
	if !a.alive || a.extDraining || len(a.extPostQueue) == 0 {
		a.postMu.Unlock()
		return
	}
	batch := a.extPostQueue
	a.extPostQueue = nil
	a.extDraining = true
	a.postMu.Unlock()

	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)

	idx := 0
	completed := false
	defer func() {
		a.postMu.Lock()
		a.extDraining = false
		if !completed && idx+1 < len(batch) {
			if a.alive {
				rem := make([]extPostEntry, 0, len(batch)-(idx+1)+len(a.extPostQueue))
				for _, entry := range batch[idx+1:] {
					if entry.win != nil && entry.win.extClosed.Load() {
						continue
					}
					rem = append(rem, entry)
				}
				rem = append(rem, a.extPostQueue...)
				a.extPostQueue = rem
			}
			clear(batch[idx+1:])
		}
		a.postMu.Unlock()
	}()

	for idx = range batch {
		select {
		case <-a.closedCh:
			clear(batch[idx:])
			completed = true
			return
		default:
		}
		entry := batch[idx]
		batch[idx] = extPostEntry{}
		if entry.win != nil && entry.win.extClosed.Load() {
			continue
		}
		if entry.fn != nil {
			entry.fn()
		}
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

func (a *App) notifyWindowRemoved(w *Window) {
	for _, entry := range a.snapshotHooks() {
		entry.hook.OnWindowRemoved(w)
	}
}

func (a *App) notifyResolveWaiters(w *Window) {
	for _, entry := range a.snapshotHooks() {
		entry.hook.OnResolveWaiters(w)
	}
}

func (a *App) closeApp() {
	if a == nil {
		return
	}
	a.postMu.Lock()
	if !a.alive {
		a.postMu.Unlock()
		return
	}
	a.alive = false
	close(a.closedCh)
	hooks := a.agentHooks
	a.agentHooks = nil
	clear(a.extPostQueue)
	a.extPostQueue = nil
	a.bindings = nil
	a.actions = nil
	a.actionHandlers = nil
	a.errLedger.reset()
	a.onError = nil
	clear(a.pendingOnErrors)
	a.pendingOnErrors = nil
	a.pendingOnErrorDropped = 0
	a.pendingOverflowWake = false
	a.clipboard.clear()
	a.postMu.Unlock()
	for _, w := range slices.Clone(a.windows) {
		if w != nil {
			w.timers.closeAll()
			if w.pipeline != nil && w.pipeline.tree != nil {
				_ = w.pipeline.tree.unbindOverflowStatesForClose()
			}
		}
	}
	for _, entry := range hooks {
		entry.hook.OnAppClosing()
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
