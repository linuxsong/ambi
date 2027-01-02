//go:build ambi_metrics

package core

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/idleprobe"
	"github.com/linuxsong/ambi/internal/platform"
)

const idleProbeEnabled = true

const (
	idleExtPointer       = uint64(idleprobe.ExtEventPointer)
	idleExtKey           = uint64(idleprobe.ExtEventKey)
	idleExtScroll        = uint64(idleprobe.ExtEventScroll)
	idleExtFocus         = uint64(idleprobe.ExtEventFocus)
	idleExtVisibility    = uint64(idleprobe.ExtEventVisibility)
	idleExtResizeMove    = uint64(idleprobe.ExtEventResizeMove)
	idleExtContentLost   = uint64(idleprobe.ExtEventContentLost)
	idleExtAccessibility = uint64(idleprobe.ExtEventAccessibility)
	idleExtDrag          = uint64(idleprobe.ExtEventDrag)
	idleExtAppLifecycle  = uint64(idleprobe.ExtEventAppLifecycle)
	idleExtSystemPref    = uint64(idleprobe.ExtEventSystemPref)
)

var (
	idleProbeAppsMu sync.Mutex // strict leaf lock; copies *App pointers only
	idleProbeApps   []*App
)

// wallInFlightState tracks wall-clock timer callbacks claimed in onWallTimerFired
// until UI execution, onDrop cancellation, or failed post completes.
type wallInFlightState struct {
	count int32
}

// testAfterWallTimerClaim is a test-only seam invoked after claiming an in-flight
// wall timer callback and before posting to the UI thread.
var testAfterWallTimerClaim atomic.Pointer[func(*Window)]

type idleProbeController struct{}

func init() {
	idleprobe.RegisterController(&idleProbeController{})
	platform.RegisterExternalEventObserver(idleProbeRecordPlatformExternal)
}

func idleProbeRecordPlatformExternal(kind platform.ExternalEventKind) {
	switch kind {
	case platform.ExternalEventSystemPref:
		idleprobe.RecordExternal(idleprobe.ExtEventSystemPref)
	case platform.ExternalEventAppLifecycle:
		idleprobe.RecordExternal(idleprobe.ExtEventAppLifecycle)
	case platform.ExternalEventVisibility:
		idleprobe.RecordExternal(idleprobe.ExtEventVisibility)
	case platform.ExternalEventAccessibility:
		idleprobe.RecordExternal(idleprobe.ExtEventAccessibility)
	}
}

func idleProbeRegisterApp(a *App) {
	if a == nil {
		return
	}
	idleProbeAppsMu.Lock()
	idleProbeApps = append(idleProbeApps, a)
	idleProbeAppsMu.Unlock()
}

func idleProbeUnregisterApp(a *App) {
	if a == nil {
		return
	}
	idleProbeAppsMu.Lock()
	for i, cur := range slices.Backward(idleProbeApps) {
		if cur == a {
			idleProbeApps = slices.Delete(idleProbeApps, i, i+1)
			break
		}
	}
	idleProbeAppsMu.Unlock()
}

func idleProbeActiveApp() *App {
	idleProbeAppsMu.Lock()
	var stackBuf [8]*App
	var candidates []*App
	if len(idleProbeApps) <= len(stackBuf) {
		candidates = stackBuf[:len(idleProbeApps)]
		copy(candidates, idleProbeApps)
	} else {
		candidates = slices.Clone(idleProbeApps)
	}
	idleProbeAppsMu.Unlock()
	for _, a := range slices.Backward(candidates) {
		if a == nil || !a.isAlive() {
			continue
		}
		if h := a.host.Load(); h != nil && !h.isStopping() {
			return a
		}
	}
	return nil
}

// runOnUIAppSync executes fn synchronously on a's UI thread, avoiding self-deadlock
// when already on the UI thread, cancelling cleanly on app shutdown/drop, and
// rethrowing any UI-thread panic to the caller.
func runOnUIAppSync(a *App, fn func()) error {
	if a == nil || !a.isAlive() {
		return errAppClosed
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

	ok := a.postExternalWithDrop(func() {
		if !state.CompareAndSwap(runSyncPending, runSyncRunning) {
			return
		}
		defer func() {
			if !completed {
				panicVal = recover()
			}
			close(done)
		}()
		tok := pushActiveUIApp(a)
		defer popActiveUIApp(tok)
		fn()
		completed = true
	}, func() {
		if state.CompareAndSwap(runSyncPending, runSyncCancelled) {
			close(done)
		}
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
	}
	if state.Load() == runSyncCancelled {
		return errAppClosed
	}
	if !completed {
		panic(panicVal)
	}
	return nil
}

func isLiveRealWindow(w *Window) bool {
	return w != nil && !w.closed && w.host != nil
}

func isRealWindowSettledForIdleProbe(w *Window) bool {
	if !isLiveRealWindow(w) {
		return false
	}
	wh := w.host
	p := w.pipeline
	return wh.state == realWinOpen &&
		wh.surfaceState == realSurfaceReady &&
		w.isQuiescentForAgent() &&
		p != nil &&
		!p.needsAnimationFrame() &&
		wh.presentedFrames > 0 &&
		wh.seenPaints == p.counters.Paints &&
		wh.presentDirty == 0 &&
		wh.submittedGen == wh.lastAckedGen &&
		!wh.appHost.executor().hasFrameActive(wh) &&
		!wh.animBackpressured &&
		!wh.frameRequested &&
		!wh.needsDeferredWake &&
		wh.framePhase == realFrameIdle &&
		w.metrics.stagedCount == 0 &&
		!w.timers.hasWallCallbackInFlight()
}

func (*idleProbeController) QueryAppState() (idleprobe.AppState, error) {
	a := idleProbeActiveApp()
	if a == nil {
		return idleprobe.AppState{}, idleprobe.ErrUnavailable
	}
	var st idleprobe.AppState
	err := runOnUIAppSync(a, func() {
		h := a.host.Load()
		execMode := "inline"
		if h != nil && h.executor().isThreadedActive() {
			execMode = "threaded"
		}
		st = idleprobe.AppState{
			HasFirstPresent: idleprobe.HasFirstPresent(),
			LastError:       idleprobe.LastError(),
			ExecutorMode:    execMode,
			UIThreadID:      currentOSThreadID(),
		}
		if h == nil || h.isStopping() || len(a.windows) == 0 {
			st.Snapshot = idleprobe.SnapshotNow()
			return
		}
		st.WindowCount = len(a.windows)
		settled := !h.hasPendingEffects() && h.executor().pendingAsyncCloses() == 0 && !h.hasAbandonedExecutor()
		visible := true
		for _, w := range a.windows {
			if !isRealWindowSettledForIdleProbe(w) {
				settled = false
			}
			if !isLiveRealWindow(w) {
				visible = false
				continue
			}
			wh := w.host
			if w.hidden || !wh.platVisible {
				st.AnyHidden = true
				visible = false
			}
			if wh.isOccluded() {
				st.AnyOccluded = true
				visible = false
			}
		}
		st.VisibleUnoccluded = visible
		st.Settled = st.HasFirstPresent && settled && visible
		st.Snapshot = idleprobe.SnapshotNow()
	})
	if err != nil {
		return idleprobe.AppState{}, err
	}
	return st, nil
}

func (*idleProbeController) TriggerRedraw() error {
	a := idleProbeActiveApp()
	if a == nil {
		return idleprobe.ErrUnavailable
	}
	var redrawErr error
	err := runOnUIAppSync(a, func() {
		h := a.host.Load()
		if h == nil || h.isStopping() {
			redrawErr = errAppClosed
			return
		}
		redrawn := false
		for _, w := range a.windows {
			if w == nil || w.closed || w.host == nil || !w.host.isOpen() || w.pipeline == nil {
				continue
			}
			w.pipeline.render.visualStale = true
			if root := w.pipeline.tree.rootNode(); root != nil {
				w.pipeline.tree.markDirty(root, dirtyPaint)
			}
			w.host.onNeedsFrame()
			redrawn = true
		}
		if !redrawn {
			redrawErr = errors.New("core: idle probe has no open window to redraw")
		}
	})
	if err != nil {
		return err
	}
	return redrawErr
}

func idleProbeRecordPlatformFrameCallback() { idleprobe.RecordPlatformFrameCallback() }
func idleProbeRecordFrameRequest()          { idleprobe.RecordFrameRequest() }
func idleProbeRecordTimerWakeup()           { idleprobe.RecordTimerWakeup() }
func idleProbeRecordPostWakeup()            { idleprobe.RecordPostWakeup() }
func idleProbeRecordProduceFrame()          { idleprobe.RecordProduceFrame() }
func idleProbeRecordWSIPresent()            { idleprobe.RecordWSIPresent() }
func idleProbeRecordExternal(kind uint64) {
	idleprobe.RecordExternal(idleprobe.ExternalEventMask(kind))
}
func idleProbeRecordError(err error) { idleprobe.RecordError(err) }

func idleProbeMarkFirstPresent() bool {
	return idleprobe.NoteFirstPresent()
}

func idleProbeDispatchFirstPresent(a *App) {
	if a != nil {
		a.Post(idleprobe.DispatchFirstPresent)
	}
}

func idleProbeNotePresent(a *App) {
	if idleprobe.NoteFirstPresent() && a != nil {
		a.Post(idleprobe.DispatchFirstPresent)
	}
}

// claimWallCallbackLocked increments the in-flight wall timer callback count
// while timerQueue.mu is held.
func (q *timerQueue) claimWallCallbackLocked() {
	q.wallInFlight.count++
}

func (q *timerQueue) finishWallCallbackInFlight() {
	q.mu.Lock()
	if q.wallInFlight.count > 0 {
		q.wallInFlight.count--
	}
	q.mu.Unlock()
}

func (q *timerQueue) hasWallCallbackInFlight() bool {
	q.mu.Lock()
	v := q.wallInFlight.count > 0
	q.mu.Unlock()
	return v
}

func (q *timerQueue) dispatchClaimedWallCallback(app *App, w *Window, epoch uint64) {
	if hook := testAfterWallTimerClaim.Load(); hook != nil && *hook != nil {
		(*hook)(w)
	}
	idleProbeRecordTimerWakeup()
	posted := app.postExternalForWindow(w, func() {
		defer q.finishWallCallbackInFlight()
		w.runWallTimerCallback(epoch)
	}, q.finishWallCallbackInFlight)
	if !posted {
		q.finishWallCallbackInFlight()
	}
}
