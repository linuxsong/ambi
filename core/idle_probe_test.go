//go:build ambi_metrics

package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/idleprobe"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestIdleProbeExternalEventsAndAXSingleSource(t *testing.T) {
	idleprobe.SetActive(true)
	defer idleprobe.SetActive(false)

	start := idleprobe.SnapshotNow()

	// Production observer registered in core init() routes all 4 platform kinds.
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	platform.NoteExternalEvent(platform.ExternalEventAppLifecycle)
	platform.NoteExternalEvent(platform.ExternalEventVisibility)
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)

	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &fakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		if _, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build())); err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 10, Y: 10})
		// Scroll Pinch and (0,0) must still be counted before filtering.
		fw.h.Scroll(platform.ScrollEvent{Pinch: true})
		fw.h.Scroll(platform.ScrollEvent{DX: 0, DY: 0})
		// Key !Down must still be counted before filtering.
		_ = fw.h.Key(platform.KeyEvent{Key: "a", Down: false})
		fw.h.Text("x")
		fw.h.FocusChanged(true)
		fw.h.Resized(220, 140, 1)
		fw.h.Moved()
		fw.h.StateChanged()
		fw.h.VisibilityChanged(true)
		_ = fw.h.CloseRequested()
		// Core AXAction MUST NOT count directly (platform backends own single-source AX reporting).
		fw.h.AXAction("btn", "press")
		plat.appHandler.Reopen(true)
		plat.appHandler.QuitRequested()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}

	d := idleprobe.Diff(start, idleprobe.SnapshotNow())
	wantMask := idleprobe.ExtEventPointer |
		idleprobe.ExtEventKey |
		idleprobe.ExtEventScroll |
		idleprobe.ExtEventFocus |
		idleprobe.ExtEventVisibility |
		idleprobe.ExtEventResizeMove |
		idleprobe.ExtEventContentLost |
		idleprobe.ExtEventAccessibility |
		idleprobe.ExtEventAppLifecycle |
		idleprobe.ExtEventSystemPref
	if idleprobe.ExternalEventMask(d.ExternalEventMask)&wantMask != wantMask {
		t.Fatalf("missing external event kinds: got %q (%#x), want all of %q",
			d.ExternalEventNames, d.ExternalEventMask, wantMask.String())
	}
	// Verify AX was counted exactly once (from platform.NoteExternalEvent, NOT core AXAction).
	axIdx := 7 // ExtEventAccessibility = 1 << 7
	endSnap := idleprobe.SnapshotNow()
	if gotAX := endSnap.ExternalEventKinds[axIdx] - start.ExternalEventKinds[axIdx]; gotAX != 1 {
		t.Fatalf("accessibility external event count = %d, want 1 (core AXAction must not double count)", gotAX)
	}
}

func TestIdleProbeQueryAppStateGatesAndTriggerRedraw(t *testing.T) {
	if !idleprobe.Available() {
		t.Fatal("idleprobe.Available() must be true in -tags ambi_metrics builds")
	}
	// Without an active real-window App, QueryAppState and TriggerRedraw return ErrUnavailable.
	if _, err := idleprobe.QueryAppState(); !errors.Is(err, idleprobe.ErrUnavailable) {
		t.Fatalf("QueryAppState without app = %v, want ErrUnavailable", err)
	}
	if err := idleprobe.TriggerRedraw(); !errors.Is(err, idleprobe.ErrUnavailable) {
		t.Fatalf("TriggerRedraw without app = %v, want ErrUnavailable", err)
	}

	idleprobe.SetActive(true)
	defer idleprobe.SetActive(false)

	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{
			plat:   plat,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
		}
		return fakeRealWindowExtended{fw}, nil
	}
	gpuBE := &fakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		// 1. Zero windows -> WindowCount=0, VisibleUnoccluded=false, Settled=false; TriggerRedraw errors.
		st0, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if st0.WindowCount != 0 || st0.VisibleUnoccluded || st0.Settled {
			t.Fatalf("empty app state = %+v, want WindowCount=0 VisibleUnoccluded=false Settled=false", st0)
		}
		if err := idleprobe.TriggerRedraw(); err == nil {
			t.Fatal("TriggerRedraw with zero open windows must return error")
		}

		// 2. Open window and present first frame -> Settled=true & VisibleUnoccluded=true.
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})
		// Drain the first-present post queued by idleProbeNotePresent when this test runs first.
		a.drainExternalPosts()

		st1, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if !st1.HasFirstPresent || !st1.VisibleUnoccluded || !st1.Settled || st1.WindowCount != 1 || st1.ExecutorMode != "inline" {
			t.Fatalf("settled window state mismatch: %+v", st1)
		}

		// 3. Active animation frame request makes Settled=false.
		w.pipeline.tree.anim.active = true
		stAnim, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stAnim.Settled {
			t.Fatalf("animating window reported Settled=true: %+v", stAnim)
		}
		w.pipeline.tree.anim.active = false

		// 4. Occluded window reports AnyOccluded=true, VisibleUnoccluded=false, Settled=false.
		fw.occluded = true
		stOcc, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if !stOcc.AnyOccluded || stOcc.VisibleUnoccluded || stOcc.Settled {
			t.Fatalf("occluded window state mismatch: %+v", stOcc)
		}
		fw.occluded = false

		// 5. Hidden window reports AnyHidden=true, VisibleUnoccluded=false, Settled=false.
		w.hidden = true
		stHid, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if !stHid.AnyHidden || stHid.VisibleUnoccluded || stHid.Settled {
			t.Fatalf("hidden window state mismatch: %+v", stHid)
		}
		w.hidden = false

		// 6. TriggerRedraw marks window dirty and requests a native frame.
		if err := idleprobe.TriggerRedraw(); err != nil {
			t.Fatalf("TriggerRedraw failed: %v", err)
		}
		if !w.host.frameRequested || !w.pipeline.render.visualStale {
			t.Fatalf("TriggerRedraw did not mark dirty/request frame: req=%v stale=%v",
				w.host.frameRequested, w.pipeline.render.visualStale)
		}
		fw.h.Frame(platform.FrameInfo{})

		// 7. Binder-enabled window still marks HasFirstPresent on visible WSI submit
		// while QueryAppState().Settled remains gated on stagedCount == 0, and a
		// discarded PresentationFeedback drains staged without stalling first present.
		w.metricSetHasPresentationBinder(true)
		rec := w.enableMetrics()
		if err := idleprobe.TriggerRedraw(); err != nil {
			t.Fatalf("TriggerRedraw (binder) failed: %v", err)
		}
		fw.h.Frame(platform.FrameInfo{Signal: time.Now()})
		stStaged, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if !stStaged.HasFirstPresent || stStaged.Settled {
			t.Fatalf("binder staged state = %+v, want HasFirstPresent=true Settled=false", stStaged)
		}
		fw.h.(platform.PresentationHandler).Presented(platform.PresentationFeedback{
			FrameID:   w.host.nextSubID,
			Discarded: true,
		})
		stAfterDiscard, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if !stAfterDiscard.HasFirstPresent || !stAfterDiscard.Settled {
			t.Fatalf("state after discarded feedback = %+v, want HasFirstPresent=true Settled=true", stAfterDiscard)
		}
		if frames := rec.Drain(); len(frames) != 1 || !frames[0].NoFeedback {
			t.Fatalf("discarded feedback frames = %+v, want 1 frame with NoFeedback=true", frames)
		}
		w.metricSetHasPresentationBinder(false)

		// 7. Reverse order multi-app selection picks newest active app.
		app2 := NewApp()
		h2 := &realAppHost{app: app2, pumpOpen: true}
		app2.host.Store(h2)
		idleProbeRegisterApp(app2)
		defer idleProbeUnregisterApp(app2)
		if got := idleProbeActiveApp(); got != app2 {
			t.Fatalf("idleProbeActiveApp() = %p, want newest active app %p", got, app2)
		}
		h2.setStopPhase(hostStopping)
		if got := idleProbeActiveApp(); got != a {
			t.Fatalf("stopping newest app should fall back to live app %p, got %p", a, got)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

func TestIdleProbeActiveAppStackAndHeapCopy(t *testing.T) {
	// Exercise both the inline [8]*App stack buffer (cap=8) and the slices.Clone
	// heap fallback (cap+1=9), verifying newest live non-stopping app selection
	// after idleProbeAppsMu is released.
	for _, n := range []int{8, 9} {
		apps := make([]*App, n)
		hosts := make([]*realAppHost, n)
		for i := range n {
			a := NewApp()
			h := &realAppHost{app: a, pumpOpen: true}
			a.host.Store(h)
			apps[i] = a
			hosts[i] = h
			idleProbeRegisterApp(a)
		}
		t.Cleanup(func() {
			for _, a := range apps {
				idleProbeUnregisterApp(a)
			}
		})

		if got := idleProbeActiveApp(); got != apps[n-1] {
			t.Fatalf("n=%d: idleProbeActiveApp() = %p, want newest %p", n, got, apps[n-1])
		}
		hosts[n-1].setStopPhase(hostStopping)
		if got := idleProbeActiveApp(); got != apps[n-2] {
			t.Fatalf("n=%d: after newest stopping, idleProbeActiveApp() = %p, want %p", n, got, apps[n-2])
		}
		for _, a := range apps {
			idleProbeUnregisterApp(a)
		}
	}
}

func TestIdleProbeWallTimerInFlightThreeExitPaths(t *testing.T) {
	idleprobe.SetActive(true)
	defer idleprobe.SetActive(false)

	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &fakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})
		a.drainExternalPosts()

		// Path 1: normal UI execution (including claim hook observation before post).
		var sawInFlight bool
		hook := func(target *Window) {
			sawInFlight = target.timers.hasWallCallbackInFlight()
			st, err := idleprobe.QueryAppState()
			if err != nil || st.Settled {
				t.Errorf("QueryAppState while wall timer in-flight = (%+v, %v), want Settled=false", st, err)
			}
		}
		testAfterWallTimerClaim.Store(&hook)
		t.Cleanup(func() { testAfterWallTimerClaim.Store(nil) })

		w.timers.mu.Lock()
		w.timers.claimWallCallbackLocked()
		w.timers.mu.Unlock()
		w.timers.dispatchClaimedWallCallback(a, w, w.timers.wallEpoch)
		if !sawInFlight {
			t.Fatal("expected hasWallCallbackInFlight == true inside claim hook")
		}
		testAfterWallTimerClaim.Store(nil)
		// Drain posted callback on UI thread -> defer finishWallCallbackInFlight clears count.
		a.drainExternalPosts()
		if w.timers.hasWallCallbackInFlight() {
			t.Fatal("wallInFlight not cleared after UI callback execution")
		}
		stAfter, err := idleprobe.QueryAppState()
		if err != nil || !stAfter.Settled {
			t.Fatalf("Settled not restored after wall timer drain: (%+v, %v)", stAfter, err)
		}

		// Path 2: window close onDrop clears in-flight count without executing UI callback.
		w.timers.mu.Lock()
		w.timers.claimWallCallbackLocked()
		w.timers.mu.Unlock()
		w.timers.dispatchClaimedWallCallback(a, w, w.timers.wallEpoch)
		if !w.timers.hasWallCallbackInFlight() {
			t.Fatal("expected in-flight before close drop")
		}
		fw.h.Closed()
		if w.timers.hasWallCallbackInFlight() {
			t.Fatal("wallInFlight not cleared by onDrop on window close")
		}

		// Path 3: !posted (window already closed) clears in-flight count synchronously.
		w.timers.mu.Lock()
		w.timers.claimWallCallbackLocked()
		w.timers.mu.Unlock()
		w.timers.dispatchClaimedWallCallback(a, w, w.timers.wallEpoch)
		if w.timers.hasWallCallbackInFlight() {
			t.Fatal("wallInFlight not cleared on !posted path")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

func TestIdleProbeRunOnUIAppSyncConcurrencyAndPanicPropagation(t *testing.T) {
	if !idleProbeEnabled {
		t.Fatal("idleProbeEnabled must be true under ambi_metrics")
	}
	// 1. Same-goroutine direct invocation avoids self-deadlock.
	a := NewApp()
	ranDirect := false
	if err := runOnUIAppSync(a, func() { ranDirect = true }); err != nil || !ranDirect {
		t.Fatalf("same-goroutine runOnUIAppSync = (%v, %v), want (nil, true)", err, ranDirect)
	}

	// 2. Concurrent cross-thread calls + UI panic rethrow.
	stopPump := make(chan struct{})
	var pumpWG sync.WaitGroup
	pumpWG.Go(func() {
		for {
			select {
			case <-stopPump:
				return
			case <-a.extWakeCh:
				a.drainExternalPosts()
			}
		}
	})

	var wg sync.WaitGroup
	var okCalls atomic.Int32
	for range 8 {
		wg.Go(func() {
			if err := runOnUIAppSync(a, func() { okCalls.Add(1) }); err != nil {
				t.Errorf("concurrent runOnUIAppSync failed: %v", err)
			}
		})
	}
	wg.Wait()
	if got := okCalls.Load(); got != 8 {
		t.Fatalf("okCalls = %d, want 8", got)
	}

	// UI thread panic must be captured and rethrown on the caller goroutine.
	panicDone := make(chan any, 1)
	go func() {
		defer func() { panicDone <- recover() }()
		_ = runOnUIAppSync(a, func() { panic("ui-sync-boom") })
	}()
	if got := <-panicDone; got != "ui-sync-boom" {
		t.Fatalf("rethrown panic = %#v, want ui-sync-boom", got)
	}

	close(stopPump)
	pumpWG.Wait()

	// 3. Cancellation via onDrop before stoppingCh closes.
	aDrop := NewApp()
	dropErrCh := make(chan error, 1)
	go func() {
		dropErrCh <- runOnUIAppSync(aDrop, func() {})
	}()
	<-aDrop.extWakeCh
	aDrop.postMu.Lock()
	toDrop := collectDropCallbacks(aDrop.extPosts.queue)
	aDrop.extPosts.queue = nil
	aDrop.postMu.Unlock()
	_ = aDrop.runDropCallbacksCollectPanic(toDrop)
	if err := <-dropErrCh; !errors.Is(err, errAppClosed) {
		t.Fatalf("onDrop cancelled runOnUIAppSync = %v, want errAppClosed", err)
	}

	// 4. Cancellation via stoppingCh while still pending, followed by late UI execution no-op.
	aStopPending := NewApp()
	stopPendingCh := make(chan error, 1)
	go func() {
		stopPendingCh <- runOnUIAppSync(aStopPending, func() {})
	}()
	<-aStopPending.extWakeCh
	aStopPending.postMu.Lock()
	var lateFn func()
	if len(aStopPending.extPosts.queue) == 1 {
		lateFn = aStopPending.extPosts.queue[0].fn
		aStopPending.extPosts.queue = nil
	}
	aStopPending.postMu.Unlock()
	close(aStopPending.stoppingCh)
	if err := <-stopPendingCh; !errors.Is(err, errAppClosed) {
		t.Fatalf("stoppingCh pending cancel = %v, want errAppClosed", err)
	}
	if lateFn == nil {
		t.Fatal("missing queued runOnUIAppSync callback")
	}
	// Invoking the previously dequeued callback after cancellation must be a no-op.
	lateFn()

	// 5. stoppingCh closes while fn is already running -> caller waits for <-done.
	aStopRunning := NewApp()
	entered := make(chan struct{})
	release := make(chan struct{})
	stopRunCh := make(chan error, 1)
	go func() {
		stopRunCh <- runOnUIAppSync(aStopRunning, func() {
			close(entered)
			<-release
		})
	}()
	<-aStopRunning.extWakeCh
	var drainWG sync.WaitGroup
	drainWG.Go(func() { aStopRunning.drainExternalPosts() })
	<-entered
	close(aStopRunning.stoppingCh)
	time.Sleep(5 * time.Millisecond)
	close(release)
	if err := <-stopRunCh; err != nil {
		t.Fatalf("in-flight stoppingCh wait = %v, want nil", err)
	}
	drainWG.Wait()

	// 6. Post rejection (!ok) when host is already stopping while app is still alive.
	aReject := NewApp()
	stoppingHost := &realAppHost{}
	stoppingHost.terminalQuit.Store(uint32(terminalQuitFatal))
	aReject.host.Store(stoppingHost)
	rejectCh := make(chan error, 1)
	go func() {
		rejectCh <- runOnUIAppSync(aReject, func() {})
	}()
	if err := <-rejectCh; !errors.Is(err, errAppClosed) {
		t.Fatalf("post rejection runOnUIAppSync = %v, want errAppClosed", err)
	}

	// Closed app returns errAppClosed.
	a.closeApp()
	if err := runOnUIAppSync(a, func() {}); !errors.Is(err, errAppClosed) {
		t.Fatalf("closed app runOnUIAppSync = %v, want errAppClosed", err)
	}
}

func TestIdleProbeErrorsAndInvalidInputExemption(t *testing.T) {
	idleprobe.SetActive(true)
	defer idleprobe.SetActive(false)

	a := NewApp()
	var onErrors []error
	a.OnError(func(err error) {
		onErrors = append(onErrors, err)
	})

	// Nil guards on recordDirectTerminalError are safe no-ops.
	(*App)(nil).recordDirectTerminalError(errors.New("ignored"))
	a.recordDirectTerminalError(nil)

	// ErrInvalidInput is exempt from runtime error counting.
	start := idleprobe.SnapshotNow()
	a.recordAppError(ErrInvalidInput)
	dExempt := idleprobe.Diff(start, idleprobe.SnapshotNow())
	if dExempt.RuntimeErrors != 0 {
		t.Fatalf("ErrInvalidInput incremented RuntimeErrors to %d, want 0", dExempt.RuntimeErrors)
	}

	// Regular app error increments RuntimeErrors and records LastError.
	a.recordAppError(errors.New("regular-app-err"))
	if got := idleprobe.Diff(start, idleprobe.SnapshotNow()).RuntimeErrors; got != 1 {
		t.Fatalf("regular error RuntimeErrors = %d, want 1", got)
	}
	if got := idleprobe.LastError(); got != "regular-app-err" {
		t.Fatalf("LastError = %q, want regular-app-err", got)
	}

	// Async validation error via App.OpenURL -> failValidationAsync -> recordAsyncServiceError -> dispatchError
	// still delivers ErrInvalidInput to OnError while exempting idleprobe RuntimeErrors and LastError.
	beforeAsync := idleprobe.SnapshotNow()
	onErrorCountBefore := len(onErrors)
	a.OpenURL(context.Background(), "   ", nil)
	a.drainExternalPosts()
	if len(onErrors) != onErrorCountBefore+1 || !errors.Is(onErrors[len(onErrors)-1], ErrInvalidInput) {
		t.Fatalf("async OpenURL OnError deliveries = %v, want new ErrInvalidInput", onErrors)
	}
	if got := idleprobe.Diff(beforeAsync, idleprobe.SnapshotNow()).RuntimeErrors; got != 0 {
		t.Fatalf("async ErrInvalidInput incremented RuntimeErrors to %d, want 0", got)
	}
	if got := idleprobe.LastError(); got != "regular-app-err" {
		t.Fatalf("async ErrInvalidInput overwrote LastError to %q, want regular-app-err", got)
	}

	// Direct terminal error #1: errors.go:286 OnError budget exceeded.
	s1 := idleprobe.SnapshotNow()
	for i := range maxOnErrorDrainPerTurn + 2 {
		a.pendingOnErrors = append(a.pendingOnErrors, errors.New("queued"))
		_ = i
	}
	a.flushPendingOnErrors()
	if got := idleprobe.Diff(s1, idleprobe.SnapshotNow()).RuntimeErrors; got != 1 {
		t.Fatalf("OnError budget terminal error RuntimeErrors = %d, want 1", got)
	}
	if !strings.Contains(idleprobe.LastError(), "OnError queue/budget") {
		t.Fatalf("LastError = %q, want OnError budget message", idleprobe.LastError())
	}

	// Direct terminal error #2: context.go:1251 postHook panic during unwind.
	s2 := idleprobe.SnapshotNow()
	a.postHook = func() { panic("posthook-unwind-boom") }
	a.schedulePost(true)
	if got := idleprobe.Diff(s2, idleprobe.SnapshotNow()).RuntimeErrors; got != 1 {
		t.Fatalf("postHook unwind panic RuntimeErrors = %d, want 1", got)
	}
	if !strings.Contains(idleprobe.LastError(), "postHook panic during unwind") {
		t.Fatalf("LastError = %q, want postHook unwind message", idleprobe.LastError())
	}

	// Direct terminal error #3: context.go:1285 effect flush depth exceeded.
	s3 := idleprobe.SnapshotNow()
	a.postHook = func() {
		a.postScheduled = false
	}
	a.postQueue = append(a.postQueue, func() {})
	a.schedulePost(false)
	a.postHook = nil
	if got := idleprobe.Diff(s3, idleprobe.SnapshotNow()).RuntimeErrors; got != 1 {
		t.Fatalf("effect flush depth terminal error RuntimeErrors = %d, want 1", got)
	}
	if !strings.Contains(idleprobe.LastError(), "effect flush depth exceeded") {
		t.Fatalf("LastError = %q, want effect flush depth message", idleprobe.LastError())
	}
}
