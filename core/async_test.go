package core

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type customTestReadCtx struct {
	reads int
}

func (c *customTestReadCtx) recordRead(depNode) { c.reads++ }

func newAsyncTestHeadless(t *testing.T, root Element, app *App) *headlessCore {
	t.Helper()
	cfg := corebridge.HeadlessConfig{
		Root:                 root,
		Width:                200,
		Height:               120,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	}
	if app != nil {
		cfg.App = app
	}
	hc := newHeadlessCore(cfg)
	t.Cleanup(hc.Close)
	return hc
}

type asyncTestAgentHook struct {
	onRemoved func(any)
	onClosing func()
}

func (*asyncTestAgentHook) OnWindowAdded(any)    {}
func (*asyncTestAgentHook) OnResolveWaiters(any) {}
func (h *asyncTestAgentHook) OnWindowRemoved(w any) {
	if h.onRemoved != nil {
		h.onRemoved(w)
	}
}
func (h *asyncTestAgentHook) OnAppClosing() {
	if h.onClosing != nil {
		h.onClosing()
	}
}

func assertLifecycleOpPhase(t *testing.T, wantOp, wantPhase string, fn func()) {
	t.Helper()
	var got any
	func() {
		defer func() { got = recover() }()
		fn()
	}()
	if got == nil {
		t.Fatalf("expected lifecyclePhaseError{op:%q, phase:%q}, got no panic", wantOp, wantPhase)
	}
	lpe, ok := got.(lifecyclePhaseError)
	if !ok {
		t.Fatalf("expected lifecyclePhaseError, got %T (%v)", got, got)
	}
	if wantOp != "" && lpe.op != wantOp {
		t.Fatalf("lifecyclePhaseError.op = %q, want %q (phase=%q)", lpe.op, wantOp, lpe.phase)
	}
	if wantPhase != "" && lpe.phase != wantPhase {
		t.Fatalf("lifecyclePhaseError.phase = %q, want %q (op=%q)", lpe.phase, wantPhase, lpe.op)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, pred func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestWindowRunNegativeNestingAndWake(t *testing.T) {
	var nilWin *Window
	if nilWin.Run(func(*Cx) {}) {
		t.Fatal("nil Window.Run must return false")
	}

	app := NewApp()
	defer app.closeApp()
	var w1Wakes, w2Wakes int
	s1 := NewState(0)
	s2 := NewState(0)
	var seenKey []KeyName
	hc1 := newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
		_ = s1.Get(cx)
		return OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
			seenKey = append(seenKey, ev.Key)
			return true
		}, Div().Style(NewStyle().Width(100).Height(80).Build()).Focusable(true))
	}), app)
	hc1.win.setOnNeedsFrame(func() { w1Wakes++ })

	hc2 := newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
		_ = s2.Get(cx)
		return Div().Style(NewStyle().Width(100).Height(80).Build())
	}), app)
	hc2.win.setOnNeedsFrame(func() { w2Wakes++ })

	if hc1.win.Run(nil) {
		t.Fatal("Window.Run(nil) must return false")
	}

	// Forbidden phases (phaseDraining and timers.draining are intentionally allowed
	// for cross-window Window.Run, while frame/settle/advance stay blocked).
	forbiddenPhases := []framePhase{
		phaseBuild,
		phaseComputed,
		phaseStyle,
		phasePaint,
		phaseMeasure,
		phaseVerifyReadOnly,
		phaseDisposing,
		phaseMutatingInPlace,
	}
	for _, ph := range forbiddenPhases {
		app.withPhase(ph, func() {
			assertLifecycleOpPhase(t, "Window.Run", ph.String(), func() {
				hc1.win.Run(func(*Cx) {})
			})
		})
	}

	// Sibling producingFrame blocks Window.Run.
	hc2.win.pipeline.producingFrame = true
	assertLifecycleOpPhase(t, "Window.Run", "producingFrame", func() {
		hc1.win.Run(func(*Cx) {})
	})
	hc2.win.pipeline.producingFrame = false

	// Cross-window Window.Run is allowed inside OnMount, Effect, and Cx.After,
	// while Frame/Settle/Advance remain blocked with phaseDraining.
	// Lock manual clock before mounting so cx.After uses virtual time (zero wall-clock skew under js/wasm).
	crossRan := make([]string, 0, 3)
	var afterFired bool
	showCross := NewState(false)
	hcCross := newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
		if !showCross.Get(cx) {
			return Div()
		}
		return Mount(func(ic *InitContext) *mountHookComp {
			Effect(ic, func(cx *Cx) func() {
				if !hc2.win.Run(func(*Cx) { crossRan = append(crossRan, "effect") }) {
					t.Error("cross-window Window.Run inside Effect returned false")
				}
				assertLifecycleOpPhase(t, "Window.Run", phaseDraining.String(), func() { hc2.Frame() })
				assertLifecycleOpPhase(t, "Window.Settle", phaseDraining.String(), func() { hc2.Settle() })
				assertLifecycleOpPhase(t, "Window.Advance", phaseDraining.String(), func() { hc2.Advance(time.Millisecond) })
				return nil
			})
			return &mountHookComp{onMount: func(cx *Cx) {
				if !hc2.win.Run(func(*Cx) { crossRan = append(crossRan, "mount") }) {
					t.Error("cross-window Window.Run inside OnMount returned false")
				}
				assertLifecycleOpPhase(t, "Window.Run", phaseDraining.String(), func() { hc2.Frame() })
				assertLifecycleOpPhase(t, "Window.Settle", phaseDraining.String(), func() { hc2.Settle() })
				assertLifecycleOpPhase(t, "Window.Advance", phaseDraining.String(), func() { hc2.Advance(time.Millisecond) })
				cx.After(time.Millisecond, func(*Cx) {
					afterFired = true
					if !hc2.win.Run(func(*Cx) { crossRan = append(crossRan, "after") }) {
						t.Error("cross-window Window.Run inside Cx.After returned false")
					}
					assertLifecycleOpPhase(t, "Window.Run", phaseDraining.String(), func() { hc2.Frame() })
					assertLifecycleOpPhase(t, "Window.Settle", phaseDraining.String(), func() { hc2.Settle() })
					assertLifecycleOpPhase(t, "Window.Advance", phaseDraining.String(), func() { hc2.Advance(time.Millisecond) })
				})
			}}
		})
	}), app)
	hcCross.EnableManualClock()
	showCross.Set(true)
	hcCross.Frame()
	hcCross.Advance(2 * time.Millisecond)
	if !afterFired || !slices.Equal(crossRan, []string{"mount", "effect", "after"}) {
		t.Fatalf("cross-window Window.Run in draining callbacks: afterFired=%v crossRan=%v", afterFired, crossRan)
	}
	hcCross.Close()

	// 32 nested Window.Run calls (ping-pong across sibling windows) succeed; 33rd fails with diagnostic error.
	maxReached := 0
	var nest func(depth int) bool
	nest = func(depth int) bool {
		target := hc1.win
		if depth%2 == 1 {
			target = hc2.win
		}
		return target.Run(func(cx *Cx) {
			if cx.scope != nil {
				t.Fatal("Window.Run Cx must have nil scope")
			}
			maxReached = depth
			if depth < maxWindowRunDepth+1 {
				ok := nest(depth + 1)
				if depth == maxWindowRunDepth && ok {
					t.Fatal("33rd nested Window.Run must return false")
				}
				if depth < maxWindowRunDepth && !ok {
					t.Fatalf("nested Window.Run depth %d returned false", depth+1)
				}
			}
		})
	}
	if !nest(1) || maxReached != maxWindowRunDepth {
		t.Fatalf("maxReached = %d, want %d", maxReached, maxWindowRunDepth)
	}
	foundDepthErr := false
	for _, err := range hc2.Errors() {
		if errors.Is(err, errWindowRunDepthExceeded) {
			foundDepthErr = true
		}
	}
	if !foundDepthErr {
		t.Fatalf("expected errWindowRunDepthExceeded in hc2.Errors(), got %v", hc2.Errors())
	}

	// Inside Window.Run: Frame, Settle, Advance panic with phase "Window.Run"; SendKey queues safely and wakes on exit.
	hc1.EnableManualClock()
	hc1.Focus(hc1.FocusOrder()[0])
	hc1.Frame()
	w1Wakes = 0
	if !hc1.win.Run(func(cx *Cx) {
		assertLifecycleOpPhase(t, "runFrame", "Window.Run", func() { hc1.win.pipeline.runFrame() })
		assertLifecycleOpPhase(t, "Window.Settle", "Window.Run", func() { hc1.Settle() })
		assertLifecycleOpPhase(t, "Window.Advance", "Window.Run", func() { hc1.Advance(time.Millisecond) })
		hc1.win.sendKey(KeyEvent{Key: "a"})
		if len(seenKey) != 0 {
			t.Fatal("SendKey inside Window.Run must queue rather than dispatch synchronously")
		}
		s1.Set(1)
	}) {
		t.Fatal("Window.Run returned false")
	}
	if w1Wakes == 0 {
		t.Fatal("outermost Window.Run exit must wake host when frame/input work is pending")
	}
	hc1.Frame()
	if len(seenKey) != 1 || seenKey[0] != "a" {
		t.Fatalf("queued key after Window.Run = %v, want [a]", seenKey)
	}

	// Panic inside Window.Run propagates, restores runDepth to 0, and wakes deferred work.
	w1Wakes = 0
	gotPanic := callRecover(func() {
		hc1.win.Run(func(*Cx) {
			hc1.win.sendKey(KeyEvent{Key: "b"})
			panic("run-boom")
		})
	})
	if gotPanic != "run-boom" {
		t.Fatalf("panic = %v, want run-boom", gotPanic)
	}
	if hc1.win.async.runDepth != 0 {
		t.Fatalf("runDepth = %d after panic, want 0", hc1.win.async.runDepth)
	}
	if w1Wakes == 0 {
		t.Fatal("Window.Run panic exit must wake deferred work")
	}
	hc1.Frame()
	if len(seenKey) != 2 || seenKey[1] != "b" {
		t.Fatalf("queued key after Window.Run panic = %v, want [a b]", seenKey)
	}

	// Closed window and closed app return false.
	hc2.Close()
	if hc2.win.Run(func(*Cx) {}) {
		t.Fatal("closed Window.Run must return false")
	}

	// P1-3: Closing a window inside its own Window.Run keeps App.windowRunDepth > 0
	// so sibling Frame/Settle remain blocked with phase "Window.Run", and closing/reopening
	// windows across nested Run calls cannot bypass the 32-level nesting cap.
	hcSib := newAsyncTestHeadless(t, Div(), app)
	hcSelfClose := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	if !hcSelfClose.win.Run(func(*Cx) {
		hcSelfClose.Close()
		assertLifecycleOpPhase(t, "Window.Run", "Window.Run", func() { hcSib.Frame() })
		assertLifecycleOpPhase(t, "Window.Settle", "Window.Run", func() { hcSib.Settle() })
	}) {
		t.Fatal("self-closing Window.Run returned false")
	}
	if app.windowRunDepth != 0 {
		t.Fatalf("app.windowRunDepth = %d after self-closing Window.Run, want 0", app.windowRunDepth)
	}
	hcSib.Frame()
	hcSib.Settle()

	// Pre-create 33 windows so each level enters Run, closes itself (removing itself from
	// app.windows), and recurses into the next window; even though app.windows shrinks to
	// 1 window with runDepth==0, App.windowRunDepth still rejects the 33rd level.
	preOpened := make([]*headlessCore, maxWindowRunDepth+1)
	for i := range preOpened {
		preOpened[i] = newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	}
	defer func() {
		for _, w := range preOpened {
			w.Close()
		}
	}()
	var closeNextDepth int
	var nestCloseNext func(depth int) bool
	nestCloseNext = func(depth int) bool {
		cur := preOpened[depth-1]
		return cur.win.Run(func(*Cx) {
			closeNextDepth = depth
			cur.Close()
			if depth < maxWindowRunDepth+1 {
				ok := nestCloseNext(depth + 1)
				if depth == maxWindowRunDepth && ok {
					t.Fatal("33rd nested Window.Run across closed windows must return false")
				}
				if depth < maxWindowRunDepth && !ok {
					t.Fatalf("nested close/next Window.Run depth %d returned false", depth+1)
				}
			}
		})
	}
	if !nestCloseNext(1) || closeNextDepth != maxWindowRunDepth {
		t.Fatalf("closeNextDepth = %d, want %d", closeNextDepth, maxWindowRunDepth)
	}
	if app.windowRunDepth != 0 {
		t.Fatalf("app.windowRunDepth = %d after nested close/next Run, want 0", app.windowRunDepth)
	}
	lastOpened := preOpened[maxWindowRunDepth]
	foundReopenDepthErr := false
	for _, err := range lastOpened.Errors() {
		if errors.Is(err, errWindowRunDepthExceeded) {
			foundReopenDepthErr = true
		}
	}
	if !foundReopenDepthErr {
		t.Fatalf("expected errWindowRunDepthExceeded on 33rd window, got %v", lastOpened.Errors())
	}

	hcSib.Close()
	hc1.Close()
	app.closeApp()
	if hc1.win.Run(func(*Cx) {}) {
		t.Fatal("closed App Window.Run must return false")
	}
}

func TestWindowPostMatrixAndPanicPreservation(t *testing.T) {
	var nilWin *Window
	if nilWin.Post(func(*Cx) {}) {
		t.Fatal("nil Window.Post must return false")
	}

	hc := newAsyncTestHeadless(t, Div(), nil)
	if hc.win.Post(nil) {
		t.Fatal("Window.Post(nil) must return false")
	}

	var wakes atomic.Int32
	hc.win.setOnNeedsFrame(func() { wakes.Add(1) })

	// Cross-goroutine Post enqueues and signals both extWakeCh and onNeedsFrame.
	var postOK atomic.Bool
	ran := make([]string, 0, 3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		postOK.Store(hc.win.Post(func(cx *Cx) {
			if cx.scope != nil {
				t.Error("Window.Post Cx must have nil scope")
			}
			ran = append(ran, "first")
			panic("post-boom")
		}))
	}()
	<-done
	if !postOK.Load() || wakes.Load() == 0 {
		t.Fatalf("cross-goroutine Post failed: ok=%v wakes=%d", postOK.Load(), wakes.Load())
	}
	// Drain extWakeCh signal.
	select {
	case <-hc.app.extWakeCh:
	default:
		t.Fatal("expected extWakeCh signal from Window.Post")
	}

	if !hc.win.Post(func(*Cx) { ran = append(ran, "second") }) {
		t.Fatal("second Window.Post returned false")
	}

	// First callback panics (Fail-Fast); second callback in the same batch is preserved for next drain.
	if pv := callRecover(func() { hc.app.drainExternalPosts() }); pv != "post-boom" {
		t.Fatalf("drainExternalPosts panic = %v, want post-boom", pv)
	}
	hc.app.drainExternalPosts()
	if !slices.Equal(ran, []string{"first", "second"}) {
		t.Fatalf("ran = %v, want [first second]", ran)
	}

	// Post queued before close is skipped when drained after close; Post after close returns false.
	hc2 := newAsyncTestHeadless(t, Div(), nil)
	ranClosed := false
	if !hc2.win.Post(func(*Cx) { ranClosed = true }) {
		t.Fatal("Post before close must return true")
	}
	hc2.Close()
	hc2.app.drainExternalPosts()
	if ranClosed {
		t.Fatal("Post callback must not execute after window close")
	}
	if hc2.win.Post(func(*Cx) {}) {
		t.Fatal("Post after close must return false")
	}
}

type handleTestComp struct {
	envKey    EnvironmentKey[string]
	onBuild   func(h *Handle)
	seenEnv   *[]string
	buildHdl  *Handle
	mountHdl  *Handle
	failBuild bool
}

func (c *handleTestComp) OnMount(cx *Cx) {
	c.mountHdl = cx.Handle()
}

func (c *handleTestComp) Build(cx *Cx) Element {
	h := cx.Handle()
	if !IsVerifyReadOnly(cx) {
		c.buildHdl = h
		if c.onBuild != nil {
			c.onBuild(h)
		}
	}
	if c.failBuild {
		panic("build-fail")
	}
	return Div().Style(NewStyle().Width(20).Height(20).Build())
}

func TestHandleLifecycleMigrationAndZeroAlloc(t *testing.T) {
	// Nil, inert, offline, no-window, VerifyReadOnly handles.
	var nilH *Handle
	if nilH.Update(func(*Cx) {}) {
		t.Fatal("nil Handle.Update must return false")
	}
	if ((*Cx)(nil)).Handle().Update(func(*Cx) {}) {
		t.Fatal("nil Cx.Handle().Update must return false")
	}
	app := NewApp()
	defer app.closeApp()
	if newCx(app).Handle().Update(func(*Cx) {}) {
		t.Fatal("windowless Cx.Handle().Update must return false")
	}
	offlineCx := &Cx{app: app, offline: &offlineNodeCtx{}}
	if offlineCx.Handle().Update(func(*Cx) {}) {
		t.Fatal("offline Cx.Handle().Update must return false")
	}

	envKey := NewEnvironmentKey("default")
	gk := NewGlobalKey()
	branch := NewState("left")
	show := NewState(true)
	var comp *handleTestComp
	var seenEnv []string
	var capturedInRO *Handle

	root := Func(func(cx *Cx) Element {
		if IsVerifyReadOnly(cx) {
			capturedInRO = cx.Handle()
		}
		if !show.Get(cx) {
			return Div()
		}
		child := Mount(func(*InitContext) *handleTestComp {
			comp = &handleTestComp{envKey: envKey, seenEnv: &seenEnv}
			return comp
		}).GlobalKey(gk)
		if branch.Get(cx) == "left" {
			return WithEnvironment(envKey, "env-left", Column(child))
		}
		return WithEnvironment(envKey, "env-right", Row(child))
	})

	hc := newAsyncTestHeadless(t, root, app)
	if capturedInRO == nil || capturedInRO.Update(func(*Cx) {}) {
		t.Fatal("Handle captured under VerifyReadOnly must be inert")
	}
	if comp == nil || comp.buildHdl == nil || comp.mountHdl == nil {
		t.Fatal("expected build and mount handles")
	}

	// Build-captured handle works after commit and reflects left environment.
	if !comp.buildHdl.Update(func(cx *Cx) {
		seenEnv = append(seenEnv, ReadEnvironment(cx, envKey))
	}) {
		t.Fatal("build handle Update returned false")
	}
	hc.Frame()
	if !slices.Equal(seenEnv, []string{"env-left"}) {
		t.Fatalf("seenEnv = %v, want [env-left]", seenEnv)
	}

	// GlobalKey migration preserves handle and reflects new environment.
	branch.Set("right")
	hc.Frame()
	if !comp.mountHdl.Update(func(cx *Cx) {
		seenEnv = append(seenEnv, ReadEnvironment(cx, envKey))
	}) {
		t.Fatal("migrated mount handle Update returned false")
	}
	hc.Frame()
	if !slices.Equal(seenEnv, []string{"env-left", "env-right"}) {
		t.Fatalf("seenEnv after migration = %v, want [env-left env-right]", seenEnv)
	}

	// Steady-state zero allocation check for inert, dead, closed, and active Handle.Update.
	activeH := comp.mountHdl
	inertH := &Handle{}
	noopFn := func(*Cx) {}
	// Warm up extPostQueue capacity so steady-state enqueue does not grow slice.
	for range 4 {
		activeH.Update(noopFn)
	}
	hc.app.drainExternalPosts()

	// Unmounted handle becomes dead.
	show.Set(false)
	hc.Frame()
	if comp.mountHdl.Update(noopFn) {
		t.Fatal("unmounted handle Update must return false")
	}

	// Discarded component handle from failed first Build under ErrorBoundary becomes dead.
	var failedH *Handle
	hcFail := newAsyncTestHeadless(t, ErrorBoundary(
		func(*Cx) Element {
			return Mount(func(*InitContext) *handleTestComp {
				return &handleTestComp{
					failBuild: true,
					onBuild:   func(h *Handle) { failedH = h },
				}
			})
		},
		func(error, func()) Element { return Text("fallback") },
	), nil)
	if failedH == nil {
		t.Fatal("expected handle captured before Build panic")
	}
	if failedH.Update(noopFn) {
		t.Fatal("discarded slot handle Update must return false")
	}

	// AllocsPerRun verification (exact 0 allocs/op on inert, dead, closed, and active steady-state).
	if allocs := testing.AllocsPerRun(50, func() {
		_ = inertH.Update(noopFn)
	}); allocs != 0 {
		t.Fatalf("inert Handle.Update allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_ = comp.mountHdl.Update(noopFn)
	}); allocs != 0 {
		t.Fatalf("dead Handle.Update allocs = %v, want 0", allocs)
	}
	hcClosed := newAsyncTestHeadless(t, Div(), nil)
	var winH *Handle
	hcClosed.win.Run(func(cx *Cx) { winH = cx.Handle() })
	hcClosed.Close()
	if allocs := testing.AllocsPerRun(50, func() {
		_ = winH.Update(noopFn)
	}); allocs != 0 {
		t.Fatalf("closed Handle.Update allocs = %v, want 0", allocs)
	}

	// Active Handle.Update with reused fn and pre-sized extPosts.queue: 0 allocs/op.
	var liveH *Handle
	hcFail.win.Run(func(cx *Cx) { liveH = cx.Handle() })
	hcFail.app.postMu.Lock()
	hcFail.app.extPosts.queue = make([]extPostItem, 0, 128)
	hcFail.app.postMu.Unlock()
	if allocs := testing.AllocsPerRun(50, func() {
		_ = liveH.Update(noopFn)
		hcFail.app.postMu.Lock()
		hcFail.app.extPosts.queue = hcFail.app.extPosts.queue[:0]
		hcFail.app.postMu.Unlock()
	}); allocs != 0 {
		t.Fatalf("active steady-state Handle.Update allocs = %v, want 0", allocs)
	}
}

func TestCxTaskLifecycleOrderingPanicsAndRace(t *testing.T) {
	// Zero TaskContext is safe and behaves like context.Background().
	var zeroTC TaskContext
	if zeroTC.Update(func(*Cx) {}) || zeroTC.UpdateLatest(func(*Cx) {}) {
		t.Fatal("zero TaskContext must return false")
	}
	if dl, ok := zeroTC.Deadline(); !dl.IsZero() || ok {
		t.Fatalf("zero TaskContext.Deadline() = (%v, %v), want (zero, false)", dl, ok)
	}
	if zeroTC.Done() != nil || zeroTC.Err() != nil || zeroTC.Value("k") != nil {
		t.Fatal("zero TaskContext context.Context methods must return nil")
	}
	// Non-zero TaskContext delegates all four context.Context methods.
	type taskCtxKey struct{}
	baseCtx, cancelBase := context.WithDeadline(context.WithValue(context.Background(), taskCtxKey{}, "tv"), time.Now().Add(time.Minute))
	tcDeleg := TaskContext{Context: baseCtx}
	if dl, ok := tcDeleg.Deadline(); !ok || dl.IsZero() {
		t.Fatalf("delegated TaskContext.Deadline() = (%v, %v)", dl, ok)
	}
	if tcDeleg.Value(taskCtxKey{}) != "tv" || tcDeleg.Done() == nil || tcDeleg.Err() != nil {
		t.Fatal("delegated TaskContext Value/Done/Err mismatch")
	}
	cancelBase()
	if !errors.Is(tcDeleg.Err(), context.Canceled) {
		t.Fatalf("delegated TaskContext.Err() = %v, want context.Canceled", tcDeleg.Err())
	}

	// Offline Cx ignored without falling back to window; missing window records errNoWindowForTask.
	app := NewApp()
	defer app.closeApp()
	var appErrs []error
	app.OnError(func(err error) { appErrs = append(appErrs, err) })
	(&Cx{app: app, offline: &offlineNodeCtx{}}).Task("off", func(TaskContext) func(*Cx) {
		t.Error("offline task must not run")
		return nil
	})
	if len(appErrs) != 0 {
		t.Fatalf("offline Cx.Task recorded unexpected error: %v", appErrs)
	}
	newCx(app).Task("nowin", func(TaskContext) func(*Cx) { return nil })
	if len(appErrs) != 1 || !errors.Is(appErrs[0], errNoWindowForTask) {
		t.Fatalf("windowless Cx.Task errors = %v, want errNoWindowForTask", appErrs)
	}

	// TaskRunning forbidden in Build, Computed, Disposing.
	hc := newAsyncTestHeadless(t, Div(), app)
	var winCx *Cx
	hc.win.Run(func(cx *Cx) { winCx = cx })
	for _, ph := range []framePhase{phaseBuild, phaseComputed, phaseDisposing} {
		app.withPhase(ph, func() {
			assertLifecycleOpPhase(t, "Cx.TaskRunning", ph.String(), func() {
				_ = winCx.TaskRunning("k")
			})
		})
	}

	// Task returning nil cleans map and pending == 0.
	nilDone := make(chan struct{})
	hc.win.Run(func(cx *Cx) {
		cx.Task("nil-ret", func(TaskContext) func(*Cx) {
			close(nilDone)
			return nil
		})
		if !cx.TaskRunning("nil-ret") {
			t.Fatal("expected TaskRunning == true immediately after Cx.Task")
		}
	})
	<-nilDone
	waitUntil(t, 2*time.Second, func() bool {
		hc.app.drainExternalPosts()
		return hc.win.async.pending.Load() == 0
	}, "nil-ret task completion")
	hc.win.Run(func(cx *Cx) {
		if cx.TaskRunning("nil-ret") {
			t.Fatal("TaskRunning must be false after nil-return completion")
		}
	})

	// Returned update(cx) panic propagates Fail-Fast while cleaning task map, pending, and preserving peer posts.
	panicReady := make(chan struct{})
	peerRan := false
	hc.win.Run(func(cx *Cx) {
		cx.Task("ui-panic", func(TaskContext) func(*Cx) {
			close(panicReady)
			return func(*Cx) {
				panic("task-ui-boom")
			}
		})
	})
	<-panicReady
	waitUntil(t, 2*time.Second, func() bool {
		return hc.app.hasPendingExternalPostOrDraining()
	}, "ui-panic completion enqueued")
	hc.win.Post(func(*Cx) { peerRan = true })
	if pv := callRecover(func() { hc.app.drainExternalPosts() }); pv != "task-ui-boom" {
		t.Fatalf("returned update panic = %v, want task-ui-boom", pv)
	}
	if hc.win.async.pending.Load() != 0 {
		t.Fatalf("pending = %d after update panic, want 0", hc.win.async.pending.Load())
	}
	hc.win.Run(func(cx *Cx) {
		if cx.TaskRunning("ui-panic") {
			t.Fatal("tasks map entry must be deleted before running returned update")
		}
	})
	hc.app.drainExternalPosts()
	if !peerRan {
		t.Fatal("peer post in same batch must survive task update panic")
	}

	// Worker panic delivers to App.OnError for active generation; stale generation panic is suppressed.
	appErrs = nil
	staleGate := make(chan struct{})
	hc.win.Run(func(cx *Cx) {
		cx.Task("worker-panic", func(TaskContext) func(*Cx) {
			<-staleGate
			panic("stale-worker-boom")
		})
		cx.Task("worker-panic", func(TaskContext) func(*Cx) {
			panic("active-worker-boom")
		})
	})
	close(staleGate)
	waitUntil(t, 2*time.Second, func() bool {
		hc.app.drainExternalPosts()
		return hc.win.async.pending.Load() == 0
	}, "worker panic tasks drained")
	if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "active-worker-boom") {
		t.Fatalf("worker panic OnError = %v, want single active-worker-boom", appErrs)
	}

	// §0.0 #7 (1.6a-R2-P2-2): Deterministic test proving active publication (publishing > 0)
	// blocks finishWorker from enqueuing completion until endPublish releases it.
	t.Run("publication_blocks_completion", func(t *testing.T) {
		hcDet := newAsyncTestHeadless(t, Div(), nil)
		var detEvents []string
		tcCh := make(chan TaskContext, 1)
		releaseWorker := make(chan struct{})
		hcDet.win.Run(func(cx *Cx) {
			cx.Task("det-order", func(ctx TaskContext) func(*Cx) {
				tcCh <- ctx
				<-releaseWorker
				return func(*Cx) {
					detEvents = append(detEvents, "done")
				}
			})
		})
		ctx := <-tcCh
		entry := ctx.entry
		if !entry.beginPublish() {
			t.Fatal("beginPublish failed on active task entry")
		}
		entry.mu.Lock()
		pubCount := entry.publishing
		entry.mu.Unlock()
		if pubCount != 1 {
			t.Fatalf("entry.publishing = %d, want 1", pubCount)
		}

		// Allow worker to return and enter finishWorker(); wait deterministically until
		// finishWorker seals closed == true and blocks on pubCond waiting for publishing == 0.
		close(releaseWorker)
		waitUntil(t, 2*time.Second, func() bool {
			return entry.closed.Load()
		}, "finishWorker sealed closed while blocked on publishing > 0")

		if hcDet.app.hasPendingExternalPostOrDraining() || hcDet.win.async.pending.Load() != 1 {
			t.Fatalf("completion enqueued while publishing > 0: hasExt=%v pending=%d",
				hcDet.app.hasPendingExternalPostOrDraining(), hcDet.win.async.pending.Load())
		}

		// Enqueue the already-accepted update while holding the publication slot, then release.
		acceptedUpdates := 0
		if hcDet.app.postExternalForWindow(hcDet.win, func() {
			hcDet.win.runTaskUpdate(entry, func(*Cx) {
				detEvents = append(detEvents, "u")
			})
		}, nil) {
			acceptedUpdates++
		}
		entry.endPublish()

		waitUntil(t, 2*time.Second, func() bool {
			hcDet.app.drainExternalPosts()
			return hcDet.win.async.pending.Load() == 0
		}, "deterministic publication task completion")

		if acceptedUpdates != 1 || !slices.Equal(detEvents, []string{"u", "done"}) {
			t.Fatalf("deterministic publication ordering failed: accepted=%d events=%v, want 1/[u done]", acceptedUpdates, detEvents)
		}
	})

	// §0.0 #7: Concurrent Update & UpdateLatest accepted (returning true) NEVER reorder past completion.
	for iter := range 20 {
		var mu sync.Mutex
		events := make([]string, 0, 16)
		var acceptedUpdates atomic.Int32
		var acceptedLatest atomic.Int32
		var wg sync.WaitGroup
		hc.win.Run(func(cx *Cx) {
			cx.Task("order", func(ctx TaskContext) func(*Cx) {
				for range 4 {
					wg.Go(func() {
						for j := range 5 {
							if j%2 == 0 {
								if ctx.Update(func(*Cx) {
									mu.Lock()
									events = append(events, "u")
									mu.Unlock()
								}) {
									acceptedUpdates.Add(1)
								}
							} else {
								if ctx.UpdateLatest(func(*Cx) {
									mu.Lock()
									events = append(events, "l")
									mu.Unlock()
								}) {
									acceptedLatest.Add(1)
								}
							}
						}
					})
				}
				// Intentionally return while helper goroutines are still racing Update/UpdateLatest.
				time.Sleep(time.Microsecond)
				return func(*Cx) {
					mu.Lock()
					events = append(events, "done")
					mu.Unlock()
				}
			})
		})
		waitUntil(t, 2*time.Second, func() bool {
			hc.app.drainExternalPosts()
			return hc.win.async.pending.Load() == 0
		}, "order task completion")
		wg.Wait()
		mu.Lock()
		if len(events) == 0 || events[len(events)-1] != "done" {
			t.Fatalf("iter %d: completion reordered before accepted updates: events=%v", iter, events)
		}
		gotU := 0
		for _, ev := range events {
			if ev == "u" {
				gotU++
			}
		}
		if int32(gotU) != acceptedUpdates.Load() {
			t.Fatalf("iter %d: delivered updates=%d != accepted=%d (events=%v)", iter, gotU, acceptedUpdates.Load(), events)
		}
		mu.Unlock()
	}

	// Explicit CancelTask cancels child ctx, clears tasks map, and releases pending; missing key is a no-op.
	canceledExplicit := make(chan struct{})
	hc.win.Run(func(cx *Cx) {
		cx.Task("explicit-cancel", func(ctx TaskContext) func(*Cx) {
			<-ctx.Done()
			close(canceledExplicit)
			return nil
		})
		if !cx.TaskRunning("explicit-cancel") {
			t.Fatal("expected explicit-cancel task running")
		}
		cx.CancelTask("explicit-cancel")
		if cx.TaskRunning("explicit-cancel") {
			t.Fatal("CancelTask must immediately clear TaskRunning")
		}
		cx.CancelTask("nonexistent")
	})
	select {
	case <-canceledExplicit:
	case <-time.After(2 * time.Second):
		t.Fatal("CancelTask did not cancel task ctx")
	}
	waitUntil(t, 2*time.Second, func() bool {
		hc.app.drainExternalPosts()
		return hc.win.async.pending.Load() == 0
	}, "explicit-cancel task pending release")
	app.withPhase(phaseBuild, func() {
		assertLifecycleOpPhase(t, "Cx.CancelTask", phaseBuild.String(), func() {
			winCx.CancelTask("explicit-cancel")
		})
	})

	// CancelTask and component unmount cancel active tasks.
	show := NewState(true)
	canceledByUnmount := make(chan struct{})
	var compCx *Cx
	compEl := Mount(func(*InitContext) *mountHookComp {
		return &mountHookComp{onMount: func(cx *Cx) {
			compCx = cx
			cx.Task("unmount-me", func(ctx TaskContext) func(*Cx) {
				<-ctx.Done()
				close(canceledByUnmount)
				return nil
			})
		}}
	})
	hcComp := newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
		if show.Get(cx) {
			return compEl
		}
		return Div()
	}), nil)
	if compCx == nil || !compCx.TaskRunning("unmount-me") {
		t.Fatal("expected component task running")
	}
	show.Set(false)
	hcComp.Frame()
	select {
	case <-canceledByUnmount:
	case <-time.After(2 * time.Second):
		t.Fatal("component unmount did not cancel owned task")
	}
	waitUntil(t, 2*time.Second, func() bool {
		hcComp.app.drainExternalPosts()
		return hcComp.win.async.pending.Load() == 0
	}, "unmounted task pending release")

	// 1,000 rapid same-key replacements under -race: only final generation commits and pending == 0.
	finalCommit := 0
	const totalGens = 1000
	hc.win.Run(func(cx *Cx) {
		for gen := 1; gen <= totalGens; gen++ {
			g := gen
			cx.Task("flood", func(ctx TaskContext) func(*Cx) {
				if g < totalGens {
					select {
					case <-ctx.Done():
						return func(*Cx) { finalCommit = -g }
					case <-time.After(50 * time.Millisecond):
					}
				}
				return func(*Cx) { finalCommit = g }
			})
		}
	})
	waitUntil(t, 5*time.Second, func() bool {
		hc.app.drainExternalPosts()
		return hc.win.async.pending.Load() == 0
	}, "1000 task replacements settled")
	if finalCommit != totalGens {
		t.Fatalf("finalCommit = %d, want %d", finalCommit, totalGens)
	}

	// UpdateLatest queued before window close invokes clearLatestSlot via onDrop.
	hcDrop := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
	gotTC := make(chan TaskContext, 1)
	dropGate := make(chan struct{})
	hcDrop.win.Run(func(cx *Cx) {
		cx.Task("drop-latest", func(ctx TaskContext) func(*Cx) {
			gotTC <- ctx
			<-dropGate
			return nil
		})
	})
	tc := <-gotTC
	if !tc.UpdateLatest(func(*Cx) {}) {
		t.Fatal("UpdateLatest before close must return true")
	}
	hcDrop.Close()
	close(dropGate)
	waitUntil(t, 2*time.Second, func() bool {
		return hcDrop.win.async.pending.Load() == 0
	}, "drop-latest worker pending == 0")
	tc.entry.mu.Lock()
	stillQueued := tc.entry.latestQueued || tc.entry.latest != nil
	tc.entry.mu.Unlock()
	if stillQueued {
		t.Fatal("clearLatestSlot onDrop did not clear queued latest slot on window close")
	}

	// onNeedsFrame panic during TaskContext.UpdateLatest must still release publishing count
	// via defer e.endPublish() so finishWorker never deadlocks.
	hcWakePanic := newAsyncTestHeadless(t, Div(), nil)
	hcWakePanic.win.setOnNeedsFrame(func() { panic("wake-boom") })
	wakeTCCh := make(chan TaskContext, 1)
	wakeDone := make(chan struct{})
	hcWakePanic.win.Run(func(cx *Cx) {
		cx.Task("wake-panic", func(ctx TaskContext) func(*Cx) {
			wakeTCCh <- ctx
			<-wakeDone
			return nil
		})
	})
	wakeTC := <-wakeTCCh
	if pv := callRecover(func() { _ = wakeTC.UpdateLatest(func(*Cx) {}) }); pv != "wake-boom" {
		t.Fatalf("UpdateLatest onNeedsFrame panic = %v, want wake-boom", pv)
	}
	wakeTC.entry.mu.Lock()
	pubAfterPanic := wakeTC.entry.publishing
	wakeTC.entry.mu.Unlock()
	if pubAfterPanic != 0 {
		t.Fatalf("publishing count leaked after onNeedsFrame panic: %d", pubAfterPanic)
	}
	hcWakePanic.win.setOnNeedsFrame(nil)
	close(wakeDone)
	waitUntil(t, 2*time.Second, func() bool {
		hcWakePanic.app.drainExternalPosts()
		return hcWakePanic.win.async.pending.Load() == 0
	}, "wake-panic worker finished without deadlock")
}

func TestPhaseDisposingFullEntryMatrix(t *testing.T) {
	app := NewApp()
	defer app.closeApp()

	act := NewAction("test.act", Read)
	_ = app.BindKeys(Key("ctrl-k", act))
	preview := app.PreviewKeyBindings(Key("ctrl-j", act))

	st := NewState(10)
	cst := NewCustomState(20, func(a, b int) bool { return a == b })
	lst := NewList("a", "b")
	comp := NewComputed(func(rc ReadContext) int { return st.Get(rc) * 2 })
	dirtyComp := NewComputed(func(rc ReadContext) int { return st.Get(rc) + 1 })
	coldComp := NewComputed(func(rc ReadContext) int { return st.Get(rc) + 2 })
	sel := NewSelector(func(rc ReadContext) int { return st.Get(rc) })
	dirtySel := NewSelector(func(rc ReadContext) int { return st.Get(rc) })
	tr := NewReadTracker()
	envKey := NewEnvironmentKey("env-val")
	var propsSrc ReadSource[int]
	var mountedCx *Cx
	var liveHandle, deadHandle, closedHandle *Handle

	showDead := NewState(true)
	root := WithEnvironment(envKey, "override", Func(func(cx *Cx) Element {
		_ = st.Get(cx)
		_ = cst.Get(cx)
		_ = lst.Len(cx)
		_ = comp.Get(cx)      // warm clean active fast path
		_ = dirtyComp.Get(cx) // warm then dirty below
		_ = sel.Is(cx, 10)    // warm clean active fast path
		_ = dirtySel.Is(cx, 10)
		tr.Track(cx, func(rc ReadContext) { _ = st.Get(rc) })
		_ = tr.Version(cx)

		var deadEl Element
		if showDead.Get(cx) {
			deadEl = Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onMount: func(mcx *Cx) { deadHandle = mcx.Handle() }}
			})
		}
		return Column(
			MountWith(7, func(_ *InitContext, p ReadSource[int]) *propsCaptureComp {
				propsSrc = p
				return &propsCaptureComp{
					onMount: func(mcx *Cx) {
						mountedCx = mcx
						liveHandle = mcx.Handle()
					},
					props: p,
				}
			}),
			deadEl,
		)
	}))

	hc := newAsyncTestHeadless(t, root, app)
	// Warm up propsSrc and make dirtyComp/dirtySel dirty without running a frame.
	showDead.Set(false)
	hc.Frame()
	if deadHandle == nil || liveHandle == nil || mountedCx == nil || propsSrc == nil {
		t.Fatal("failed to initialize handles/contexts for phaseDisposing matrix")
	}

	// Closed window handle on same App.
	hc2 := newAsyncTestHeadless(t, Div(), app)
	hc2.win.Run(func(cx *Cx) { closedHandle = cx.Handle() })
	hc2.Close()

	// Create a TaskContext on live window to test TaskContext.Update/UpdateLatest in phaseDisposing.
	tcCh := make(chan TaskContext, 1)
	releaseTask := make(chan struct{})
	hc.win.Run(func(cx *Cx) {
		cx.Task("tc-disp", func(ctx TaskContext) func(*Cx) {
			tcCh <- ctx
			<-releaseTask
			return nil
		})
	})
	liveTC := <-tcCh
	defer func() {
		close(releaseTask)
		waitUntil(t, 2*time.Second, func() bool {
			hc.app.drainExternalPosts()
			return hc.win.async.pending.Load() == 0
		}, "tc-disp release")
	}()

	// Dirty dirtyComp and dirtySel by mutating st inside Batch? Simply dirty without re-running comp/sel:
	// First ensure comp and sel stay clean by reading them on a sibling State, or mark dirtyComp dirty explicitly.
	dirtyComp.core.state = computedDirty
	dirtySel.sel.core.state = computedDirty

	customRC := &customTestReadCtx{}
	var bgWG sync.WaitGroup
	bgStop := make(chan struct{})
	// Background goroutines concurrently calling Window.Post & Handle.Update while UI thread enters phaseDisposing: must be 0 -race & no panic.
	bgWG.Go(func() {
		for {
			select {
			case <-bgStop:
				return
			default:
				_ = hc.win.Post(func(*Cx) {})
				_ = liveHandle.Update(func(*Cx) {})
			}
		}
	})

	app.withPhase(phaseDisposing, func() {
		// Immutable KeymapPreview remains readable during Disposing.
		if len(preview.KeyBindings()) != 1 {
			t.Fatal("KeymapPreview.KeyBindings must remain readable during Disposing")
		}
		_ = preview.KeyUses(Keystroke{Key: "j", Modifiers: ModifierControl})
		_ = preview.KeyConflicts()

		checks := []struct {
			op string
			fn func()
		}{
			{"State.Get", func() { _ = st.Get(mountedCx) }},
			{"State.Get", func() { _ = st.Get(nil) }},
			{"State.Get", func() { _ = st.Get(customRC) }},
			{"State.Peek", func() { _ = st.Peek() }},
			{"CustomState.Get", func() { _ = cst.Get(mountedCx) }},
			{"CustomState.Peek", func() { _ = cst.Peek() }},
			{"propsSlot.Get", func() { _ = propsSrc.Get(mountedCx) }},
			{"propsSlot.Peek", func() { _ = propsSrc.Peek() }},
			{"Computed.Get", func() { _ = comp.Get(mountedCx) }},
			{"Computed.Get", func() { _ = comp.Get(customRC) }},
			{"Computed.Get", func() { _ = dirtyComp.Get(mountedCx) }},
			{"Computed.Get", func() { _ = coldComp.Get(mountedCx) }},
			{"Computed.Peek", func() { _ = comp.Peek() }},
			{"Selector.Is", func() { _ = sel.Is(mountedCx, 10) }},
			{"Selector.Is", func() { _ = sel.Is(customRC, 10) }},
			{"Selector.Is", func() { _ = dirtySel.Is(mountedCx, 10) }},
			{"Selector.Is(nil)", func() { _ = sel.Is(nil, 10) }},
			{"ReadTracker.Version", func() { _ = tr.Version(mountedCx) }},
			{"ReadTracker.Version(nil)", func() { _ = tr.Version(nil) }},
			{"ReadTracker.Track", func() { tr.Track(mountedCx, func(ReadContext) {}) }},
			{"ReadTracker.Replace", func() { tr.Replace(mountedCx, nil) }},
			{"ReadTracker.Reset", func() { tr.Reset() }},
			{"List.Len", func() { _ = lst.Len(mountedCx) }},
			{"List.At", func() { _ = lst.At(mountedCx, 0) }},
			{"List.Version", func() { _ = lst.Version(mountedCx) }},
			{"List.SplicesSince", func() { _, _, _ = lst.SplicesSince(0) }},
			{"List.PeekLen", func() { _ = lst.PeekLen() }},
			{"List.PeekAt", func() { _ = lst.PeekAt(0) }},
			{"List.PeekSlice", func() { _ = lst.PeekSlice() }},
			{"List.PeekRange", func() { lst.PeekRange(func(int, string) bool { return true }) }},
			{"Cx.Theme", func() { _ = mountedCx.Theme() }},
			{"Cx.LayoutDirection", func() { _ = mountedCx.LayoutDirection() }},
			{"ReadEnvironment", func() { _ = ReadEnvironment(mountedCx, envKey) }},
			{"NodeBounds", func() { _, _ = mountedCx.NodeBounds(1) }},
			{"Cx.FocusedNode", func() { _ = mountedCx.FocusedNode() }},
			{"Cx.FocusVisible", func() { _ = mountedCx.FocusVisible() }},
			{"Cx.App", func() { _ = mountedCx.App() }},
			{"Cx.Handle", func() { _ = mountedCx.Handle() }},
			{"Cx.TaskRunning", func() { _ = mountedCx.TaskRunning("x") }},
			{"Cx.Batch", func() { mountedCx.Batch(nil) }},
			{"App.Theme", func() { _ = app.Theme() }},
			{"App.LayoutDirection", func() { _ = app.LayoutDirection() }},
			{"App.Batch", func() { app.Batch(nil) }},
			{"App.KeyBindings", func() { _ = app.KeyBindings() }},
			{"App.KeyUses", func() { _ = app.KeyUses(Keystroke{Key: "k", Modifiers: ModifierControl}) }},
			{"App.KeyConflicts", func() { _ = app.KeyConflicts() }},
			{"App.PreviewKeyBindings", func() { _ = app.PreviewKeyBindings() }},
			{"Window.Post", func() { _ = hc.win.Post(func(*Cx) {}) }},
			{"Handle.Update", func() { _ = liveHandle.Update(func(*Cx) {}) }},
			{"Handle.Update", func() { _ = deadHandle.Update(func(*Cx) {}) }},
			{"Handle.Update", func() { _ = closedHandle.Update(func(*Cx) {}) }},
			{"TaskContext.Update", func() { _ = liveTC.Update(func(*Cx) {}) }},
			{"TaskContext.UpdateLatest", func() { _ = liveTC.UpdateLatest(func(*Cx) {}) }},
			{"State.Set", func() { st.Set(99) }},
			{"Window.Run", func() { _ = hc.win.Run(func(*Cx) {}) }},
			{"Window.Run", func() { hc.Frame() }},
			{"Window.Settle", func() { hc.Settle() }},
			{"Window.Close", func() { hc.Close() }},
			{"App.Close", func() { app.closeApp() }},
			{"Effect", func() { Effect(mountedCx, func(*Cx) func() { return nil }) }},
			{"Effect", func() { Effect(&InitContext{app: app}, func(*Cx) func() { return nil }) }},
			{"NewResource", func() {
				_ = NewResource(
					mountedCx,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (int, error) { return 1, nil },
				)
			}},
			{"NewResource", func() {
				_ = NewResource(
					&InitContext{app: app},
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (int, error) { return 1, nil },
				)
			}},
		}
		for _, tc := range checks {
			assertLifecycleOpPhase(t, tc.op, phaseDisposing.String(), tc.fn)
		}
	})

	close(bgStop)
	bgWG.Wait()
	hc.app.drainExternalPosts()
}

type propsCaptureComp struct {
	props   ReadSource[int]
	onMount func(*Cx)
}

func (c *propsCaptureComp) OnMount(cx *Cx) {
	if c.onMount != nil {
		c.onMount(cx)
	}
}

func (c *propsCaptureComp) Build(cx *Cx) Element {
	_ = c.props.Get(cx)
	return Div()
}

type orderUnmountComp struct {
	onUnmount func()
}

func (c *orderUnmountComp) Build(*Cx) Element { return Div() }
func (c *orderUnmountComp) OnUnmount() {
	if c.onUnmount != nil {
		c.onUnmount()
	}
}

func TestCloseAppMultiWindowReentrantAndPanicPrecedence(t *testing.T) {
	// 1. Shared App with two live windows: closeApp() synchronously unmounts sibling window,
	// blocks new window creation during closing, clears microtasks, and runs hooks + drops.
	t.Run("multi_window_sync_close_and_reentry", func(t *testing.T) {
		app := NewApp()
		var order []string
		var hc1, hc2 *headlessCore
		hook1 := &asyncTestAgentHook{
			onRemoved: func(w any) {
				switch w {
				case hc1.win.agentWindow():
					order = append(order, "w1-removed")
				case hc2.win.agentWindow():
					order = append(order, "w2-removed")
				default:
					order = append(order, "unknown-removed")
				}
			},
			onClosing: func() { order = append(order, "app-closing-1") },
		}
		hook2 := &asyncTestAgentHook{
			onClosing: func() { order = append(order, "app-closing-2") },
		}
		_, _ = corebridge.AppBridge(app).AttachAgentHook(hook1)
		_, _ = corebridge.AppBridge(app).AttachAgentHook(hook2)

		hc1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					order = append(order, "w1-unmount")
					// Reentrant closeApp() during w1 unmount must be idempotent and defer finishCloseApp until after w1 finalizeClose (§0.0 #4).
					app.closeApp()
					// Opening a new window while closing must panic errAppClosed.
					if pv := callRecover(func() {
						_ = newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
					}); pv == nil {
						t.Error("new window during closing must panic errAppClosed")
					} else if err, ok := pv.(error); !ok || !errors.Is(err, errAppClosed) {
						t.Errorf("new window during closing panic = %v, want errAppClosed", pv)
					}
				}}
			}),
		})
		hc2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					order = append(order, "w2-unmount")
				}}
			}),
		})

		// P2-5: closeApp rejects forbidden frame phases without mutating app.lifeState.
		for _, ph := range []framePhase{phaseBuild, phaseComputed, phaseStyle, phasePaint, phaseMeasure, phaseVerifyReadOnly} {
			app.withPhase(ph, func() {
				assertLifecycleOpPhase(t, "App.Close", ph.String(), func() { app.closeApp() })
			})
		}
		hc1.win.pipeline.producingFrame = true
		assertLifecycleOpPhase(t, "App.Close", "producingFrame", func() { app.closeApp() })
		hc1.win.pipeline.producingFrame = false
		if !app.isAlive() {
			t.Fatal("rejected closeApp in forbidden phase must not close app")
		}

		// Queue an item with onDrop on w2 and an app-level microtask.
		droppedW2Count := 0
		app.postExternalForWindow(hc2.win, func() {}, func() { droppedW2Count++ })
		app.postQueue = append(app.postQueue, func() { t.Error("pending postQueue must be cleared on closeApp") })

		// Close hc1: its OnUnmount calls app.closeApp(), which must close hc2 synchronously
		// while deferring finishCloseApp until hc1 finishes finalizeClose.
		hc1.Close()

		if droppedW2Count != 1 {
			t.Fatalf("w2 queued item onDrop count = %d, want 1", droppedW2Count)
		}
		if app.isAlive() {
			t.Fatal("app must be closed after closeApp finishes")
		}
		if len(app.postQueue) != 0 || len(app.pendingEffects) != 0 || len(app.pendingSel) != 0 {
			t.Fatal("app microtask queues must be empty after closeApp")
		}
		// Verify exact per-window ordering: w1-unmount -> w2-unmount -> w2-removed -> w1-removed -> app-closing hooks.
		wantOrder := []string{"w1-unmount", "w2-unmount", "w2-removed", "w1-removed", "app-closing-1", "app-closing-2"}
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("closeApp order = %v, want %v", order, wantOrder)
		}
		// Second hc2.Close() is idempotent.
		hc2.Close()
	})

	// 2. commitAndDrain reentrant hc.Close() + closeApp() executes onUnmountBatchDone FIFO without overwrite.
	t.Run("commit_and_drain_reentrant_fifo", func(t *testing.T) {
		app := NewApp()
		var seq []string
		_, _ = corebridge.AppBridge(app).AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(any) { seq = append(seq, "win-removed") },
			onClosing: func() { seq = append(seq, "app-closing") },
		})
		show := NewState(true)
		var hc *headlessCore
		hc = newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Func(func(cx *Cx) Element {
				if show.Get(cx) {
					return Mount(func(*InitContext) *orderUnmountComp {
						return &orderUnmountComp{onUnmount: func() {
							seq = append(seq, "unmount")
							hc.Close()
							app.closeApp()
						}}
					})
				}
				return Div()
			}),
		})
		show.Set(false)
		hc.Frame()
		want := []string{"unmount", "win-removed", "app-closing"}
		if !slices.Equal(seq, want) {
			t.Fatalf("FIFO sequence = %v, want %v", seq, want)
		}
	})

	// 2b. Reentrant hc.Close() inside A.OnUnmount triggers nested B.OnUnmount calling app.closeApp();
	//     ordering MUST be: A.OnUnmount -> B.OnUnmount -> all OnWindowRemoved -> all OnAppClosing.
	t.Run("reentrant_unmount_close_and_nested_closeApp_order", func(t *testing.T) {
		app := NewApp()
		var seq []string
		_, _ = corebridge.AppBridge(app).AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(any) { seq = append(seq, "H1-removed") },
			onClosing: func() { seq = append(seq, "H1-closing") },
		})
		_, _ = corebridge.AppBridge(app).AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(any) { seq = append(seq, "H2-removed") },
			onClosing: func() { seq = append(seq, "H2-closing") },
		})

		showA := NewState(true)
		var hc *headlessCore
		hc = newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Func(func(cx *Cx) Element {
				var elA Element
				if showA.Get(cx) {
					elA = Mount(func(*InitContext) *orderUnmountComp {
						return &orderUnmountComp{onUnmount: func() {
							seq = append(seq, "A-unmount")
							hc.Close()
						}}
					})
				}
				elB := Mount(func(*InitContext) *orderUnmountComp {
					return &orderUnmountComp{onUnmount: func() {
						seq = append(seq, "B-unmount")
						app.closeApp()
					}}
				})
				return Column(elA, elB)
			}),
		})

		showA.Set(false)
		hc.Frame()
		want := []string{"A-unmount", "B-unmount", "H1-removed", "H2-removed", "H1-closing", "H2-closing"}
		if !slices.Equal(seq, want) {
			t.Fatalf("nested unmount closeApp sequence = %v, want %v", seq, want)
		}
	})

	// 2c. Reentrant app.closeApp() inside H1.OnWindowRemoved defers OnAppClosing until H2.OnWindowRemoved completes.
	t.Run("reentrant_closeApp_inside_onWindowRemoved_fanout", func(t *testing.T) {
		app := NewApp()
		var seq []string
		_, _ = corebridge.AppBridge(app).AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(any) {
				seq = append(seq, "H1-removed")
				app.closeApp()
			},
			onClosing: func() { seq = append(seq, "H1-closing") },
		})
		_, _ = corebridge.AppBridge(app).AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(any) { seq = append(seq, "H2-removed") },
			onClosing: func() { seq = append(seq, "H2-closing") },
		})
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					seq = append(seq, "unmount")
				}}
			}),
		})
		hc.Close()
		want := []string{"unmount", "H1-removed", "H2-removed", "H1-closing", "H2-closing"}
		if !slices.Equal(seq, want) {
			t.Fatalf("OnWindowRemoved closeApp fanout sequence = %v, want %v", seq, want)
		}
	})

	// 3. Hook fanout & onDrop continue after first panic; uncatchable panic beats ordinary panic via mergePanic.
	t.Run("hook_and_drop_panic_precedence", func(t *testing.T) {
		app1 := NewApp()
		hook2Ran := false
		dropRan := false
		_, _ = corebridge.AppBridge(app1).AttachAgentHook(&asyncTestAgentHook{
			onClosing: func() { panic("hook-ordinary") },
		})
		_, _ = corebridge.AppBridge(app1).AttachAgentHook(&asyncTestAgentHook{
			onClosing: func() { hook2Ran = true; panic("hook-second") },
		})
		app1.postMu.Lock()
		app1.extPosts.queue = append(app1.extPosts.queue, extPostItem{
			onDrop: func() {
				dropRan = true
				panic(lifecyclePhaseError{op: "drop", phase: "Disposing"})
			},
		})
		app1.postMu.Unlock()
		got := callRecover(app1.closeApp)
		if !hook2Ran || !dropRan {
			t.Fatalf("cleanup fanout aborted early: hook2=%v drop=%v", hook2Ran, dropRan)
		}
		if !isUncatchablePanic(got) {
			t.Fatalf("expected uncatchable panic to beat ordinary panic, got %T (%v)", got, got)
		}

		// Ordinary + ordinary preserves first ordinary panic (onDrop runs before OnAppClosing).
		app2 := NewApp()
		_, _ = corebridge.AppBridge(app2).AttachAgentHook(&asyncTestAgentHook{
			onClosing: func() { panic("hook-ordinary") },
		})
		app2.postMu.Lock()
		app2.extPosts.queue = append(app2.extPosts.queue, extPostItem{
			onDrop: func() { panic("drop-ordinary") },
		})
		app2.postMu.Unlock()
		if got2 := callRecover(app2.closeApp); got2 != "drop-ordinary" {
			t.Fatalf("ordinary+ordinary = %v, want drop-ordinary", got2)
		}
	})

	// 4. drainExternalPosts §0.0 #6: nextIdx off-by-one & panicking vs abortedByClose.
	t.Run("drain_external_posts_nextIdx_and_panicking", func(t *testing.T) {
		// Case A: first item closes app normally; closeApp synchronously extracts & drops second item
		// and propagates its onDrop panic.
		appA := NewApp()
		appA.postMu.Lock()
		appA.extPosts.queue = append(appA.extPosts.queue,
			extPostItem{fn: func() { appA.closeApp() }},
			extPostItem{onDrop: func() { panic("drop-after-normal-close") }},
		)
		appA.postMu.Unlock()
		if got := callRecover(appA.drainExternalPosts); got != "drop-after-normal-close" {
			t.Fatalf("Case A panic = %v, want drop-after-normal-close", got)
		}

		// Case B: first item marks peer window closed then panics (panicking=true);
		// defer requeueLiveExternalItemsLocked runs second item's ordinary onDrop panic without clobbering active panic.
		appB := NewApp()
		defer appB.closeApp()
		peerWinB := &Window{app: appB}
		dropBCount := 0
		appB.postMu.Lock()
		appB.extPosts.queue = append(appB.extPosts.queue,
			extPostItem{fn: func() {
				peerWinB.async.closedAtomic.Store(true)
				panic("first-active-boom")
			}},
			extPostItem{win: peerWinB, onDrop: func() { dropBCount++; panic("secondary-drop-boom") }},
		)
		appB.postMu.Unlock()
		if got := callRecover(appB.drainExternalPosts); dropBCount != 1 || got != "first-active-boom" {
			t.Fatalf("Case B: dropCount=%d panic=%v, want 1/first-active-boom", dropBCount, got)
		}

		// Case C: first item marks peer window closed then panics ordinary;
		// second item's onDrop throws uncatchable -> uncatchable wins via mergePanic.
		appC := NewApp()
		defer appC.closeApp()
		peerWinC := &Window{app: appC}
		dropCCount := 0
		appC.postMu.Lock()
		appC.extPosts.queue = append(appC.extPosts.queue,
			extPostItem{fn: func() {
				peerWinC.async.closedAtomic.Store(true)
				panic("ordinary-active")
			}},
			extPostItem{win: peerWinC, onDrop: func() { dropCCount++; panic(lifecyclePhaseError{op: "drop", phase: "Disposing"}) }},
		)
		appC.postMu.Unlock()
		if got := callRecover(appC.drainExternalPosts); dropCCount != 1 || !isUncatchablePanic(got) {
			t.Fatalf("Case C: dropCount=%d expected uncatchable panic, got %T (%v)", dropCCount, got, got)
		}
	})

	// 5. §0.0 #11: drainableWinCount 1->0 extracts queued windowless bgDiagnostic items and runs onDrop.
	t.Run("drainable_win_count_to_zero_drops_bg_diagnostic", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var buf bytes.Buffer
		app.setStderrOut(&buf)
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		dropped := false
		if !app.postBackgroundDiagnostic(func() {
			t.Error("bgDiagnostic fn must not run after last drainable window closes")
		}, func() {
			dropped = true
			_, _ = app.stderrWriter().Write([]byte("fallback-logged\n"))
		}) {
			t.Fatal("postBackgroundDiagnostic must accept while drainableWinCount == 1")
		}
		hc.Close()
		if !dropped || !strings.Contains(buf.String(), "fallback-logged") {
			t.Fatalf("drainableWinCount 1->0 did not run bgDiagnostic onDrop: dropped=%v buf=%q", dropped, buf.String())
		}
		if !app.isAlive() {
			t.Fatal("shared app must still be alive after non-owned window close")
		}
		if app.postBackgroundDiagnostic(func() {}, func() {}) {
			t.Fatal("postBackgroundDiagnostic must reject when drainableWinCount == 0")
		}
		// Ensure concurrent stderrWriter writes are race-free.
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				_, _ = app.stderrWriter().Write([]byte("concurrent\n"))
			})
		}
		wg.Wait()
	})
}

func TestDrainExternalPostsInBatchCloseExtractsRemainingAndBgDiag(t *testing.T) {
	// Case A (ownsApp == false): same drain batch contains [Post(hc.Close), bgDiagnostic(headless)].
	// hc.Close() must extract and drop the in-batch bgDiagnostic synchronously:
	// onDrop runs exactly once, App.OnError and stderr stay silent.
	t.Run("shared_app_in_batch_close_extracts_bg_diagnostic", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var buf bytes.Buffer
		app.setStderrOut(&buf)
		var onErrCount int
		app.OnError(func(error) { onErrCount++ })

		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		var diagFnRan, diagDropRan, winDropRan int
		var dropSeenOnCloseReturn bool

		if !hc.win.Post(func(*Cx) {
			hc.Close()
			dropSeenOnCloseReturn = diagDropRan == 1 && winDropRan == 1
		}) {
			t.Fatal("Post(hc.Close) rejected")
		}
		if !app.postExternalForWindow(hc.win, func() {
			t.Error("same-window item after hc.Close must not run")
		}, func() {
			winDropRan++
		}) {
			t.Fatal("postExternalForWindow rejected")
		}
		if !app.postBackgroundDiagnostic(func() {
			diagFnRan++
			app.recordAppError(errors.New("must-not-deliver"))
		}, func() {
			diagDropRan++
			// Headless fallback stays silent on stderr.
		}) {
			t.Fatal("postBackgroundDiagnostic rejected")
		}

		app.drainExternalPosts()
		if !dropSeenOnCloseReturn || diagFnRan != 0 || diagDropRan != 1 || winDropRan != 1 {
			t.Fatalf("Case A: onCloseReturn=%v diagFn=%d diagDrop=%d winDrop=%d", dropSeenOnCloseReturn, diagFnRan, diagDropRan, winDropRan)
		}
		if onErrCount != 0 || buf.Len() != 0 {
			t.Fatalf("Case A unexpected diagnostics: onErr=%d stderr=%q", onErrCount, buf.String())
		}
	})

	// Case B (ownsApp == true): same drain batch contains [Post(hc.Close), fetchSuccess(val, pending), appItem(onDrop)].
	// At OnWindowRemoved, OnAppClosing, and hc.Close() return, val.closeCount == 1 && pending == 0,
	// and appItem onDrop runs strictly before OnAppClosing with zero double-drops.
	t.Run("owned_app_in_batch_close_disposes_before_hooks_and_return", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
		app := hc.app
		val := &ownedRes{id: 42}
		hc.win.async.pending.Add(1)

		var winDropCount, appDropCount int
		var removedOK, closingOK, returnOK bool
		_, _ = corebridge.AppBridge(app).AttachAgentHook(&asyncTestAgentHook{
			onRemoved: func(any) {
				removedOK = val.closeCount.Load() == 1 && hc.win.async.pending.Load() == 0 && winDropCount == 1
			},
			onClosing: func() {
				closingOK = val.closeCount.Load() == 1 && hc.win.async.pending.Load() == 0 && appDropCount == 1
			},
		})

		if !hc.win.Post(func(*Cx) {
			hc.Close()
			returnOK = val.closeCount.Load() == 1 && hc.win.async.pending.Load() == 0 && winDropCount == 1 && appDropCount == 1
		}) {
			t.Fatal("Post(hc.Close) rejected")
		}
		if !app.postExternalForWindow(hc.win, func() {
			t.Error("in-batch fetch delivery must not run after hc.Close")
		}, func() {
			winDropCount++
			_ = val.Close()
			hc.win.async.pending.Add(-1)
		}) {
			t.Fatal("postExternalForWindow rejected")
		}
		app.postMu.Lock()
		app.extPosts.queue = append(app.extPosts.queue, extPostItem{
			fn: func() { t.Error("in-batch app item must not run after closeApp") },
			onDrop: func() {
				appDropCount++
			},
		})
		app.postMu.Unlock()

		app.drainExternalPosts()
		if !removedOK || !closingOK || !returnOK {
			t.Fatalf("Case B invariants failed: removedOK=%v closingOK=%v returnOK=%v", removedOK, closingOK, returnOK)
		}
		if val.closeCount.Load() != 1 || winDropCount != 1 || appDropCount != 1 {
			t.Fatalf("Case B counts: val.close=%d winDrop=%d appDrop=%d, want 1/1/1", val.closeCount.Load(), winDropCount, appDropCount)
		}
	})
}

func TestMergePanicHelper(t *testing.T) {
	uncatch := lifecyclePhaseError{op: "x", phase: "Disposing"}
	if got := mergePanic(nil, "a"); got != "a" {
		t.Fatalf("mergePanic(nil, a) = %v", got)
	}
	if got := mergePanic("a", nil); got != "a" {
		t.Fatalf("mergePanic(a, nil) = %v", got)
	}
	if got := mergePanic("a", "b"); got != "a" {
		t.Fatalf("mergePanic(a, b) = %v", got)
	}
	if got := mergePanic("a", uncatch); !reflect.DeepEqual(got, uncatch) {
		t.Fatalf("mergePanic(a, uncatch) = %v, want uncatch", got)
	}
	if got := mergePanic(uncatch, "b"); !reflect.DeepEqual(got, uncatch) {
		t.Fatalf("mergePanic(uncatch, b) = %v, want uncatch", got)
	}
}
