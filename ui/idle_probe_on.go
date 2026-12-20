//go:build ambi_metrics

package ui

import (
	"context"
	"errors"
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/uibridge"
)

const idleProbeEnabled = true

const (
	idleExtPointer       = uint64(uibridge.ExtEventPointer)
	idleExtKey           = uint64(uibridge.ExtEventKey)
	idleExtScroll        = uint64(uibridge.ExtEventScroll)
	idleExtFocus         = uint64(uibridge.ExtEventFocus)
	idleExtVisibility    = uint64(uibridge.ExtEventVisibility)
	idleExtResizeMove    = uint64(uibridge.ExtEventResizeMove)
	idleExtContentLost   = uint64(uibridge.ExtEventContentLost)
	idleExtAccessibility = uint64(uibridge.ExtEventAccessibility)
	idleExtDrag          = uint64(uibridge.ExtEventDrag)
	idleExtAppLifecycle  = uint64(uibridge.ExtEventAppLifecycle)
	idleExtSystemPref    = uint64(uibridge.ExtEventSystemPref)
)

// idleProbeState holds the idle probe counters. Recording and snapshots do
// not allocate: the counters are atomics and memStats is preallocated.
type idleProbeState struct {
	active atomic.Bool

	platformFrameCallbacks atomic.Uint64
	frameRequests          atomic.Uint64
	timerWakeups           atomic.Uint64
	postWakeups            atomic.Uint64
	produceFrames          atomic.Uint64
	wsiPresents            atomic.Uint64
	externalEvents         [uibridge.ExternalEventKindCount]atomic.Uint64
	runtimeErrors          atomic.Uint64
	renderThreadID         atomic.Uint64

	firstPresentSeen   atomic.Bool
	firstPresentMu     sync.Mutex
	firstPresentNotify func()

	errMu          sync.Mutex
	lastRuntimeErr string

	memMu    sync.Mutex
	memStats runtime.MemStats
}

var idleProbe idleProbeState

func init() {
	uibridge.RegisterIdleProbe(idleProbeController{})
	platform.RegisterExternalEventObserver(idleProbeRecordPlatformExternal)
}

func idleProbeRecordPlatformExternal(kind platform.ExternalEventKind) {
	switch kind {
	case platform.ExternalEventSystemPref:
		idleProbeRecordExternal(idleExtSystemPref)
	case platform.ExternalEventAppLifecycle:
		idleProbeRecordExternal(idleExtAppLifecycle)
	case platform.ExternalEventVisibility:
		idleProbeRecordExternal(idleExtVisibility)
	case platform.ExternalEventAccessibility:
		idleProbeRecordExternal(idleExtAccessibility)
	}
}

type idleProbeController struct{}

func (idleProbeController) SetActive(active bool)                { idleProbeSetActive(active) }
func (idleProbeController) Snapshot() uibridge.IdleProbeSnapshot { return idleProbeSnapshot() }
func (idleProbeController) OnFirstPresent(fn func())             { idleProbeOnFirstPresent(fn) }

func (idleProbeController) QueryAppState(ctx context.Context, appAny any) (uibridge.IdleProbeAppState, error) {
	a, ok := appAny.(*App)
	if !ok || a == nil {
		return uibridge.IdleProbeAppState{}, errors.New("ui: idle probe QueryAppState requires a non-nil *ui.App")
	}
	return idleProbeQueryAppState(ctx, a)
}

func (idleProbeController) TriggerRedraw(ctx context.Context, appAny any) error {
	a, ok := appAny.(*App)
	if !ok || a == nil {
		return errors.New("ui: idle probe TriggerRedraw requires a non-nil *ui.App")
	}
	return idleProbeTriggerRedraw(ctx, a)
}

func idleProbeSetActive(active bool) {
	if active {
		idleProbeReset()
	}
	idleProbe.active.Store(active)
}

func idleProbeReset() {
	idleProbe.platformFrameCallbacks.Store(0)
	idleProbe.frameRequests.Store(0)
	idleProbe.timerWakeups.Store(0)
	idleProbe.postWakeups.Store(0)
	idleProbe.produceFrames.Store(0)
	idleProbe.wsiPresents.Store(0)
	for i := range idleProbe.externalEvents {
		idleProbe.externalEvents[i].Store(0)
	}
	idleProbe.runtimeErrors.Store(0)
	idleProbe.firstPresentSeen.Store(false)
	idleProbe.errMu.Lock()
	idleProbe.lastRuntimeErr = ""
	idleProbe.errMu.Unlock()
}

// idleProbeSnapshot reads the counters and runtime.MemStats. ReadMemStats
// stops the world and flushes every per-P mcache, including the tiny
// allocator, so the allocation totals are exact at the snapshot.
func idleProbeSnapshot() uibridge.IdleProbeSnapshot {
	idleProbe.memMu.Lock()
	runtime.ReadMemStats(&idleProbe.memStats)
	allocBytes := idleProbe.memStats.TotalAlloc
	mallocs := idleProbe.memStats.Mallocs
	gcCycles := uint64(idleProbe.memStats.NumGC)
	idleProbe.memMu.Unlock()

	s := uibridge.IdleProbeSnapshot{
		TimestampNano:          time.Now().UnixNano(),
		PlatformFrameCallbacks: idleProbe.platformFrameCallbacks.Load(),
		FrameRequests:          idleProbe.frameRequests.Load(),
		TimerWakeups:           idleProbe.timerWakeups.Load(),
		PostWakeups:            idleProbe.postWakeups.Load(),
		ProduceFrames:          idleProbe.produceFrames.Load(),
		WSIPresents:            idleProbe.wsiPresents.Load(),
		AllocBytes:             allocBytes,
		Mallocs:                mallocs,
		GCCycles:               gcCycles,
		RuntimeErrors:          idleProbe.runtimeErrors.Load(),
	}
	for i := range idleProbe.externalEvents {
		n := idleProbe.externalEvents[i].Load()
		s.ExternalEventKinds[i] = n
		s.ExternalEvents += n
	}
	return s
}

func idleProbeOnFirstPresent(fn func()) {
	idleProbe.firstPresentMu.Lock()
	idleProbe.firstPresentNotify = fn
	already := idleProbe.firstPresentSeen.Load()
	idleProbe.firstPresentMu.Unlock()
	if already && fn != nil {
		fn()
	}
}

func idleProbeRecord(c *atomic.Uint64) {
	if idleProbe.active.Load() {
		c.Add(1)
	}
}

func idleProbeRecordPlatformFrameCallback() { idleProbeRecord(&idleProbe.platformFrameCallbacks) }
func idleProbeRecordFrameRequest()          { idleProbeRecord(&idleProbe.frameRequests) }
func idleProbeRecordTimerWakeup()           { idleProbeRecord(&idleProbe.timerWakeups) }
func idleProbeRecordPostWakeup()            { idleProbeRecord(&idleProbe.postWakeups) }
func idleProbeRecordProduceFrame()          { idleProbeRecord(&idleProbe.produceFrames) }
func idleProbeRecordWSIPresent()            { idleProbeRecord(&idleProbe.wsiPresents) }
func idleProbeSetRenderThreadID(tid uint64) { idleProbe.renderThreadID.Store(tid) }
func idleProbeClearRenderThreadID(tid uint64) {
	if tid != 0 {
		idleProbe.renderThreadID.CompareAndSwap(tid, 0)
	}
}

// idleProbeRecordExternal counts an event that reached the app from the
// platform or OS; kind is one of the idleExt* bits.
func idleProbeRecordExternal(kind uint64) {
	if i := bits.TrailingZeros64(kind); idleProbe.active.Load() && i < len(idleProbe.externalEvents) {
		idleProbe.externalEvents[i].Add(1)
	}
}

func idleProbeRecordError(err error) {
	if !idleProbe.active.Load() || err == nil {
		return
	}
	idleProbe.runtimeErrors.Add(1)
	idleProbe.errMu.Lock()
	idleProbe.lastRuntimeErr = err.Error()
	idleProbe.errMu.Unlock()
}

func idleProbeLastError() string {
	idleProbe.errMu.Lock()
	defer idleProbe.errMu.Unlock()
	return idleProbe.lastRuntimeErr
}

// idleProbeNotePresentReceipt fires the first-present notification once a
// visible window has presented the frame it last committed.
func idleProbeNotePresentReceipt(w *windowRuntime) {
	if !idleProbe.active.Load() || w.closed || w.platHidden || w.presented == nil || w.visualGen != w.presented.gen {
		return
	}
	if idleProbe.firstPresentSeen.CompareAndSwap(false, true) {
		idleProbe.firstPresentMu.Lock()
		fn := idleProbe.firstPresentNotify
		idleProbe.firstPresentMu.Unlock()
		if fn != nil {
			fn()
		}
	}
}

// idleProbeWindowSettled reports whether w has no pending work (the same
// definition agent waits use) and has presented the frame it last committed.
func idleProbeWindowSettled(w *windowRuntime) bool {
	if w.closed || w.closing || !w.idle() || w.presented == nil {
		return false
	}
	if w.hasRenderSurface() {
		return !w.visualStale && w.visualGen == w.presented.gen
	}
	return true
}

// idleProbeAppState runs on the UI thread.
func idleProbeAppState(a *App) uibridge.IdleProbeAppState {
	state := uibridge.IdleProbeAppState{
		HasFirstPresent: idleProbe.firstPresentSeen.Load(),
		LastError:       idleProbeLastError(),
		WindowCount:     len(a.windows),
		ExecutorMode:    "inline",
		UIThreadID:      currentOSThreadID(),
	}
	if _, ok := a.executor.(*threadedRenderExecutor); ok {
		state.ExecutorMode = "threaded"
		state.RenderThreadID = idleProbe.renderThreadID.Load()
	}
	if !a.quitting && len(a.windows) > 0 {
		settled, visible := true, true
		a.eachRuntime(func(w *windowRuntime) {
			if !idleProbeWindowSettled(w) {
				settled = false
			}
			if w.hidden || w.platHidden {
				state.AnyHidden = true
				visible = false
			}
			if w.occluded() {
				state.AnyOccluded = true
				visible = false
			}
		})
		state.VisibleUnoccluded = visible
		state.Settled = state.HasFirstPresent && settled && visible
	}
	state.Snapshot = idleProbeSnapshot()
	return state
}

func idleProbeQueryAppState(ctx context.Context, a *App) (uibridge.IdleProbeAppState, error) {
	ch := make(chan uibridge.IdleProbeAppState, 1)
	a.post(func() { ch <- idleProbeAppState(a) })
	select {
	case st := <-ch:
		return st, nil
	case <-ctx.Done():
		return uibridge.IdleProbeAppState{}, ctx.Err()
	}
}

func idleProbeTriggerRedraw(ctx context.Context, a *App) error {
	ch := make(chan error, 1)
	a.post(func() {
		redrawn := false
		if !a.quitting {
			for _, w := range a.windows {
				if w == nil || w.closed {
					continue
				}
				w.invalidate(w.root)
				w.markDirty()
				redrawn = true
			}
		}
		if !redrawn {
			ch <- errors.New("ui: idle probe has no open window to redraw")
			return
		}
		ch <- nil
	})
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
