//go:build ambi_metrics

package ui

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/uibridge"
)

type idleProbeSmallObject struct {
	a, _ uint64
	next *idleProbeSmallObject
}

var (
	idleProbeHeapSink  []byte
	idleProbeSmallSink *idleProbeSmallObject
	idleProbeTinySinks [8]*uint64
)

type idleProbeTestWindow struct {
	fakeThreadedWindow
	handler platform.Handler
	plat    *idleProbeTestPlatform
}

func (w *idleProbeTestWindow) RequestFrame() {
	w.requests.Add(1)
	w.plat.enqueueFrame(w)
}

type idleProbeTestPlatform struct {
	mu       sync.Mutex
	work     chan func()
	quitCh   chan struct{}
	quitOnce sync.Once
	windows  []*idleProbeTestWindow
	appH     platform.AppHandler
	frameSeq atomic.Uint64
}

func newIdleProbeTestPlatform() *idleProbeTestPlatform {
	return &idleProbeTestPlatform{
		work:   make(chan func(), 128),
		quitCh: make(chan struct{}),
	}
}

func (p *idleProbeTestPlatform) Run(ready func()) error {
	if ready != nil {
		ready()
	}
	for {
		select {
		case <-p.quitCh:
			return nil
		case fn := <-p.work:
			if fn != nil {
				fn()
			}
		}
	}
}

func (p *idleProbeTestPlatform) Quit() {
	p.quitOnce.Do(func() {
		close(p.quitCh)
	})
}

func (p *idleProbeTestPlatform) Post(fn func()) {
	if fn == nil {
		return
	}
	select {
	case <-p.quitCh:
	case p.work <- fn:
	}
}

func (p *idleProbeTestPlatform) NewWindow(_ platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &idleProbeTestWindow{
		fakeThreadedWindow: fakeThreadedWindow{
			target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1},
		},
		handler: h,
		plat:    p,
	}
	p.mu.Lock()
	p.windows = append(p.windows, w)
	p.mu.Unlock()
	return w, nil
}

func (p *idleProbeTestPlatform) enqueueFrame(w *idleProbeTestWindow) {
	p.Post(func() {
		p.frameSeq.Add(1)
		w.handler.Frame(platform.FrameInfo{Signal: time.Now()})
	})
}

func (p *idleProbeTestPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *idleProbeTestPlatform) ReadClipboard() (string, bool) { return "", false }
func (p *idleProbeTestPlatform) WriteClipboard(string)         {}
func (p *idleProbeTestPlatform) OpenFiles(context.Context, platform.OpenOptions, func([]string, error)) {
}
func (p *idleProbeTestPlatform) SaveFile(context.Context, platform.SaveOptions, func(string, error)) {
}
func (p *idleProbeTestPlatform) SetMenus([]platform.Menu, func(string)) {}
func (p *idleProbeTestPlatform) MotionMode(bool) platform.MotionMode    { return platform.MotionFull }
func (p *idleProbeTestPlatform) DarkAppearance() bool                   { return false }
func (p *idleProbeTestPlatform) WatchAppearance(func())                 {}
func (p *idleProbeTestPlatform) SetAppHandler(h platform.AppHandler)    { p.appH = h }

type staticTestView struct{}

func (*staticTestView) Render(*Cx) Element {
	return Div().Width(200).Height(120).Child(Text("idle probe test"))
}

func resetIdleProbeForTest(t *testing.T) {
	t.Helper()
	idleProbeSetActive(false)
	idleProbeReset()
	idleProbeOnFirstPresent(nil)
	t.Cleanup(func() {
		idleProbeSetActive(false)
		idleProbeReset()
		idleProbeOnFirstPresent(nil)
	})
}

func TestIdleProbeSnapshotAndRecordingAllocateNothing(t *testing.T) {
	resetIdleProbeForTest(t)
	if !uibridge.IdleProbeAvailable() {
		t.Fatal("uibridge.IdleProbeAvailable() = false in an ambi_metrics build")
	}
	idleProbeSetActive(true)
	_ = idleProbeSnapshot()
	if allocs := testing.AllocsPerRun(20, func() { _ = idleProbeSnapshot() }); allocs != 0 {
		t.Fatalf("idleProbeSnapshot allocated %.2f times per run, want 0", allocs)
	}
	if a, b := idleProbeSnapshot(), idleProbeSnapshot(); !a.CountersEqual(b) {
		t.Fatalf("consecutive snapshots differ: %+v vs %+v", a, b)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		idleProbeRecordPlatformFrameCallback()
		idleProbeRecordFrameRequest()
		idleProbeRecordTimerWakeup()
		idleProbeRecordPostWakeup()
		idleProbeRecordProduceFrame()
		idleProbeRecordWSIPresent()
		idleProbeRecordExternal(idleExtPointer)
		platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	}); allocs != 0 {
		t.Fatalf("idleProbeRecord* allocated %.2f times per run, want 0", allocs)
	}
}

// newIdleProbeSurfaceWindow returns a window with a render surface on a
// threaded executor whose render thread is not started, so receipts are
// applied by hand.
func newIdleProbeSurfaceWindow(t *testing.T) (*App, *windowRuntime) {
	t.Helper()
	backend := newWebGPUTestBackend(webgputest.New())
	plat := newIdleProbeTestPlatform()
	app := newApp(plat, testFonts(t))
	app.gpu = backend
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec
	t.Cleanup(func() {
		exec.shutdown(nil)
		backend.reset()
	})
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, &staticTestView{})
	pw, err := plat.NewWindow(platform.WindowOptions{Width: 320, Height: 240}, (*platformHandler)(w))
	if err != nil {
		t.Fatal(err)
	}
	w.plat = pw
	w.surfaceGen = 1
	w.offThreadSurface = true
	app.windows = append(app.windows, w)
	return app, w
}

func presentReceipt(w *windowRuntime, outcome renderOutcome) {
	w.applyRenderReceipt(renderReceipt{
		window:      w,
		generation:  w.presented.gen,
		surfaceGen:  1,
		deviceEpoch: w.app.deviceEpoch,
		outcome:     outcome,
	}, false)
}

func TestIdleProbeFirstPresentAndSettledGates(t *testing.T) {
	resetIdleProbeForTest(t)
	idleProbeSetActive(true)
	var notified atomic.Int32
	idleProbeOnFirstPresent(func() { notified.Add(1) })
	app, w := newIdleProbeSurfaceWindow(t)

	w.applyRenderReceipt(renderReceipt{window: w, surfaceGen: 1, deviceEpoch: app.deviceEpoch, flags: receiptSurfaceReady, outcome: renderPresented}, false)
	w.produceFrame(true)
	if w.presented == nil {
		t.Fatal("produceFrame committed no frame")
	}
	presentReceipt(w, renderSkipped)
	presentReceipt(w, renderOccluded)
	if st := idleProbeAppState(app); notified.Load() != 0 || st.HasFirstPresent || st.Settled {
		t.Fatalf("surface-ready, skipped or occluded receipts counted as the first present: notified=%d %+v", notified.Load(), st)
	}

	presentReceipt(w, renderPresented)
	w.takeVisualFrameRequest()
	st := idleProbeAppState(app)
	if notified.Load() != 1 || !st.HasFirstPresent || !st.Settled || st.ExecutorMode != "threaded" {
		t.Fatalf("after the first present: notified=%d %+v, want first present, settled, threaded", notified.Load(), st)
	}

	// A committed frame whose receipt has not arrived keeps the app unsettled.
	w.markDirty()
	w.produceFrame(true)
	if st := idleProbeAppState(app); st.Settled {
		t.Fatalf("settled while frame %d is in flight (visualGen %d): %+v", w.presented.gen, w.visualGen, st)
	}
	presentReceipt(w, renderPresented)
	if st := idleProbeAppState(app); !st.Settled {
		t.Fatalf("not settled after the in-flight frame presented: %+v", st)
	}

	w.markDirty()
	if st := idleProbeAppState(app); st.Settled {
		t.Fatal("settled while the window needs a frame")
	}
	w.produceFrame(true)
	presentReceipt(w, renderPresented)

	w.pending.Add(1)
	if st := idleProbeAppState(app); st.Settled {
		t.Fatal("settled while a background task is running")
	}
	w.pending.Add(-1)
	if st := idleProbeAppState(app); !st.Settled || notified.Load() != 1 {
		t.Fatalf("not settled after the task ended, or first present notified again: notified=%d %+v", notified.Load(), st)
	}
}

// startMockWindowApp runs a static window on the mock platform and returns
// once it has presented, settled and stayed quiet for 50 ms.
func startMockWindowApp(t *testing.T, threaded bool) *App {
	t.Helper()
	resetIdleProbeForTest(t)
	idleProbeSetActive(true)
	firstCh := make(chan struct{}, 1)
	idleProbeOnFirstPresent(func() {
		select {
		case firstCh <- struct{}{}:
		default:
		}
	})

	plat := newIdleProbeTestPlatform()
	backend := newWebGPUTestBackend(webgputest.New())
	appCh := make(chan *App, 1)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(a *App) {
			a.OpenWindow(WindowOptions{Title: "mock static window", Width: 320, Height: 240}, &staticTestView{})
			appCh <- a
		})
	}()
	var app *App
	select {
	case app = <-appCh:
	case err := <-doneCh:
		t.Fatalf("platform loop exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out starting the mock app")
	}
	t.Cleanup(func() {
		plat.Post(app.Quit)
		select {
		case <-doneCh:
		case <-time.After(5 * time.Second):
			plat.Quit()
			<-doneCh
		}
	})
	select {
	case <-firstCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first present")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		st, err := uibridge.IdleProbeQueryAppState(ctx, app)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if !st.Settled {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		base := idleProbeSnapshot()
		time.Sleep(50 * time.Millisecond)
		if idleProbeSnapshot().CountersEqual(base) {
			if want := map[bool]string{false: "inline", true: "threaded"}[threaded]; st.ExecutorMode != want {
				t.Fatalf("ExecutorMode = %q, want %q", st.ExecutorMode, want)
			}
			return app
		}
	}
	t.Fatal("the mock window did not settle")
	return nil
}

// idleProbeTestWindowDelta measures a window of length d the way idlecheck
// does. A channel timer enters the runtime's per-P timer heap only when the
// receiver blocks, after the start snapshot, so a few short waits on the same
// timer first give that heap (and the goroutine's blocking path) room.
func idleProbeTestWindowDelta(d time.Duration) uibridge.IdleProbeDelta {
	timer := time.NewTimer(time.Millisecond)
	defer timer.Stop()
	for range 3 {
		<-timer.C
		timer.Reset(time.Millisecond)
	}
	<-timer.C
	timer.Reset(d)
	start := idleProbeSnapshot()
	<-timer.C
	return uibridge.DiffIdleProbeSnapshots(start, idleProbeSnapshot())
}

// TestIdleProbeWindowAndNegativeControls checks that a settled window stays
// quiet and that each class of idle activity shows up in the delta.
func TestIdleProbeWindowAndNegativeControls(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := map[bool]string{false: "inline", true: "threaded"}[threaded]
		t.Run(mode, func(t *testing.T) {
			app := startMockWindowApp(t, threaded)

			if d := idleProbeTestWindowDelta(150 * time.Millisecond); !d.NoActivity() || d.ExternalEvents != 0 {
				t.Fatalf("settled window was not idle: %+v", d)
			}

			start := idleProbeSnapshot()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := uibridge.IdleProbeTriggerRedraw(ctx, app)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			waitForCond(t, "redraw present", 2*time.Second, func() bool {
				return idleProbeSnapshot().WSIPresents > start.WSIPresents
			})
			if d := uibridge.DiffIdleProbeSnapshots(start, idleProbeSnapshot()); d.PostWakeups == 0 || d.FrameRequests == 0 ||
				d.PlatformFrameCallbacks == 0 || d.ProduceFrames == 0 || d.WSIPresents == 0 || d.ExternalEvents != 0 {
				t.Fatalf("redraw delta: %+v, want a post, a frame request, a callback, a frame and a present", d)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		inject func()
		check  func(uibridge.IdleProbeDelta) bool
	}{
		{"heap", func() { idleProbeHeapSink = make([]byte, 64<<10) },
			func(d uibridge.IdleProbeDelta) bool { return d.AllocBytes >= 64<<10 && d.Mallocs >= 1 }},
		{"small", func() { idleProbeSmallSink = &idleProbeSmallObject{a: 1, next: idleProbeSmallSink} },
			func(d uibridge.IdleProbeDelta) bool { return d.Mallocs >= 1 }},
		// Tiny allocations can share a 16-byte block and add no bytes; the
		// flushed malloc count still sees each of them.
		{"tiny", func() {
			for i := range idleProbeTinySinks {
				p := new(uint64)
				*p = uint64(i)
				idleProbeTinySinks[i] = p
			}
		}, func(d uibridge.IdleProbeDelta) bool { return d.Mallocs >= uint64(len(idleProbeTinySinks)) }},
		{"gc", func() { runtime.GC() },
			func(d uibridge.IdleProbeDelta) bool { return d.GCCycles >= 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := idleProbeSnapshot()
			tc.inject()
			d := uibridge.DiffIdleProbeSnapshots(start, idleProbeSnapshot())
			if d.NoActivity() || !tc.check(d) {
				t.Fatalf("%s negative control not caught: %+v", tc.name, d)
			}
		})
	}
}

func TestIdleProbeExternalEventKinds(t *testing.T) {
	resetIdleProbeForTest(t)
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	defer h.Close()
	ph := (*platformHandler)(h.w)
	ae := (*appEvents)(h.app)

	h.do(func() { ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 1, Y: 1}) })
	if s := idleProbeSnapshot(); s.ExternalEvents != 0 {
		t.Fatalf("inactive probe recorded %d external events", s.ExternalEvents)
	}

	idleProbeSetActive(true)
	for _, tc := range []struct {
		kind uibridge.ExternalEventMask
		fire func()
	}{
		{uibridge.ExtEventPointer, func() { ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 10, Y: 10}) }},
		{uibridge.ExtEventKey, func() { ph.Key(platform.KeyEvent{Down: true, Key: "a", Text: "a"}) }},
		{uibridge.ExtEventKey, func() { ph.Text("a") }},
		{uibridge.ExtEventScroll, func() { ph.Scroll(platform.ScrollEvent{DY: 1}) }},
		{uibridge.ExtEventFocus, func() { ph.FocusChanged(true) }},
		{uibridge.ExtEventResizeMove, func() { ph.Resized(h.w.width, h.w.height, h.w.scale) }},
		{uibridge.ExtEventResizeMove, func() { ph.Moved() }},
		{uibridge.ExtEventContentLost, func() { ph.Frame(platform.FrameInfo{ContentLost: true}) }},
		{uibridge.ExtEventAccessibility, func() { ph.AXAction("missing", "press") }},
		{uibridge.ExtEventDrag, func() { ph.ExternalDrag(nil, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave}) }},
		{uibridge.ExtEventAppLifecycle, func() { ae.Reopen(true) }},
		{uibridge.ExtEventVisibility, func() { ph.VisibilityChanged(true) }},
	} {
		before := idleProbeSnapshot()
		h.do(tc.fire)
		d := uibridge.DiffIdleProbeSnapshots(before, idleProbeSnapshot())
		if d.ExternalEvents != 1 || uibridge.ExternalEventMask(d.ExternalEventMask) != tc.kind {
			t.Fatalf("%s: external delta %d (%s); want one %s event", tc.kind, d.ExternalEvents, d.ExternalEventNames, tc.kind)
		}
	}
}

func TestIdleProbeTimerPostAndErrorCounters(t *testing.T) {
	resetIdleProbeForTest(t)
	idleProbeSetActive(true)
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	defer h.Close()

	start := idleProbeSnapshot()
	fired := false
	h.do(func() { h.app.after(10*time.Millisecond, func() { fired = true }) })
	h.Advance(15 * time.Millisecond)
	if !fired {
		t.Fatal("manual-clock timer did not fire")
	}
	var wd renderWatchdog
	wd.check()

	plat := newIdleProbeTestPlatform()
	app := newApp(plat, nil)
	platDone := make(chan struct{})
	go func() {
		_ = plat.Run(nil)
		close(platDone)
	}()
	t.Cleanup(func() {
		plat.Quit()
		<-platDone
	})
	done := make(chan struct{})
	app.after(time.Millisecond, func() { close(done) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wall-clock timer did not fire")
	}
	app.onError = func(error) {}
	app.reportError(errors.New("synthetic probe error"))

	d := uibridge.DiffIdleProbeSnapshots(start, idleProbeSnapshot())
	if d.TimerWakeups < 3 || d.PostWakeups < 1 || d.RuntimeErrors != 1 || idleProbeLastError() != "synthetic probe error" {
		t.Fatalf("delta %+v, last error %q; want >=3 timer wakeups (manual, watchdog, wall clock), >=1 post, 1 error",
			d, idleProbeLastError())
	}
}

func TestIdleProbeRecordsPlatformFilteredExternalEvents(t *testing.T) {
	resetIdleProbeForTest(t)

	// Inactive probe ignores platform notifications.
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	if got := idleProbeSnapshot().ExternalEvents; got != 0 {
		t.Fatalf("inactive probe recorded %d external events, want 0", got)
	}

	idleProbeSetActive(true)
	start := idleProbeSnapshot()
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	platform.NoteExternalEvent(platform.ExternalEventAppLifecycle)
	platform.NoteExternalEvent(platform.ExternalEventVisibility)
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	d := uibridge.DiffIdleProbeSnapshots(start, idleProbeSnapshot())

	wantMask := uibridge.ExtEventSystemPref | uibridge.ExtEventAppLifecycle | uibridge.ExtEventVisibility | uibridge.ExtEventAccessibility
	if d.ExternalEvents != 4 || uibridge.ExternalEventMask(d.ExternalEventMask) != wantMask {
		t.Fatalf("delta external events = %d mask=%q, want 4 mask=%q",
			d.ExternalEvents, d.ExternalEventNames, wantMask.String())
	}
}

func TestIdleProbeAppStateReportsThreadIDs(t *testing.T) {
	resetIdleProbeForTest(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	app, _ := newIdleProbeSurfaceWindow(t)
	exec, ok := app.executor.(*threadedRenderExecutor)
	if !ok {
		t.Fatalf("expected *threadedRenderExecutor, got %T", app.executor)
	}
	started := make(chan struct{})
	exec.onRenderThreadStart = func() { close(started) }
	exec.mu.Lock()
	exec.startLocked()
	exec.mu.Unlock()
	<-started

	desktop := runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows"
	st := idleProbeAppState(app)
	if st.ExecutorMode != "threaded" {
		t.Fatalf("ExecutorMode = %q, want threaded", st.ExecutorMode)
	}
	if desktop {
		if st.UIThreadID == 0 || st.RenderThreadID == 0 || st.RenderThreadID == st.UIThreadID {
			t.Fatalf("threaded thread IDs = (ui=%d, render=%d), want distinct non-zero IDs on %s",
				st.UIThreadID, st.RenderThreadID, runtime.GOOS)
		}
	}

	exec.shutdown(nil)
	if after := idleProbeAppState(app); after.RenderThreadID != 0 {
		t.Fatalf("after threaded shutdown RenderThreadID = %d, want 0", after.RenderThreadID)
	}

	// Verify CAS clear does not clobber a different render thread ID.
	const sentinelTID uint64 = 0x12345678
	idleProbeSetRenderThreadID(sentinelTID)
	idleProbeClearRenderThreadID(sentinelTID + 1)
	if got := idleProbe.renderThreadID.Load(); got != sentinelTID {
		t.Fatalf("CAS clear with mismatched TID changed renderThreadID to %d, want %d", got, sentinelTID)
	}
	idleProbeClearRenderThreadID(sentinelTID)
	if got := idleProbe.renderThreadID.Load(); got != 0 {
		t.Fatalf("CAS clear with matching TID left renderThreadID = %d, want 0", got)
	}

	app.executor = inlineRenderExecutor{}
	inlineSt := idleProbeAppState(app)
	if inlineSt.ExecutorMode != "inline" || inlineSt.RenderThreadID != 0 {
		t.Fatalf("inline state = %+v, want ExecutorMode=inline and RenderThreadID=0", inlineSt)
	}
	if desktop && inlineSt.UIThreadID == 0 {
		t.Fatalf("inline state reported UIThreadID=0 on %s", runtime.GOOS)
	}
}
