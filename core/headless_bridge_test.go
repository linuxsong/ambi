package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/text"
)

type testAgentHook struct {
	mu      sync.Mutex
	events  []string
	onAdded func(any)
}

func (h *testAgentHook) OnWindowAdded(w any) {
	h.mu.Lock()
	h.events = append(h.events, "added")
	cb := h.onAdded
	h.mu.Unlock()
	if cb != nil {
		cb(w)
	}
}

func (h *testAgentHook) OnWindowRemoved(any) {
	h.mu.Lock()
	h.events = append(h.events, "removed")
	h.mu.Unlock()
}

func (h *testAgentHook) OnResolveWaiters(any) {
	h.mu.Lock()
	h.events = append(h.events, "waiters")
	h.mu.Unlock()
}

func (h *testAgentHook) OnAppClosing() {
	h.mu.Lock()
	h.events = append(h.events, "closing")
	h.mu.Unlock()
}

func (h *testAgentHook) snapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events)
}

type closeOnInvalidSub struct {
	fn func()
}

func (s *closeOnInvalidSub) onInvalidate(*notifyPass, bool) {
	if s.fn != nil {
		s.fn()
	}
}

func newTestHeadless(t *testing.T, cfg corebridge.HeadlessConfig) *headlessCore {
	t.Helper()
	h := corebridge.NewHeadless(cfg)
	hc, ok := h.(*headlessCore)
	if !ok {
		t.Fatalf("expected *headlessCore, got %T", h)
	}
	return hc
}

func approxF32(a, b, eps float32) bool {
	return float32(math.Abs(float64(a-b))) <= eps
}

func TestCorebridgeRegistrationAndHandleGuards(t *testing.T) {
	t.Parallel()

	var nilApp *App
	if h := corebridge.AppBridge(nil); h != nil {
		t.Fatalf("AppBridge(nil) = %v, want nil", h)
	}
	if h := corebridge.AppBridge(nilApp); h != nil {
		t.Fatalf("AppBridge(typed nil) = %v, want nil", h)
	}
	if h := corebridge.AppBridge("not-an-app"); h != nil {
		t.Fatalf("AppBridge(string) = %v, want nil", h)
	}
	if h := appBridgeFromAny(nilApp); h != nil {
		t.Fatalf("appBridgeFromAny(typed nil) = %v, want nil", h)
	}

	app := NewApp()
	h := corebridge.AppBridge(app)
	if h == nil || !h.Alive() {
		t.Fatalf("expected alive AppHandle, got %v", h)
	}
	if h.Post(nil) {
		t.Fatal("Post(nil) must return false")
	}

	var nilHandle *appBridgeHandle
	if nilHandle.Alive() || nilHandle.Post(func() {}) {
		t.Fatal("nil handle must report dead and reject Post")
	}
	if err := nilHandle.RunSync(context.Background(), func() {}); !errors.Is(err, errAppClosed) {
		t.Fatalf("nil handle RunSync err = %v, want errAppClosed", err)
	}
	if _, err := nilHandle.AttachAgentHook(&testAgentHook{}); !errors.Is(err, errAppClosed) {
		t.Fatalf("nil handle AttachAgentHook err = %v, want errAppClosed", err)
	}
	if nilHandle.AgentActionsUpTo(corebridge.AgentCapSensitive) != nil {
		t.Fatal("nil handle AgentActionsUpTo must return nil")
	}
	if (&appBridgeHandle{}).AgentActionsUpTo(corebridge.AgentCapSensitive) != nil {
		t.Fatal("zero appBridgeHandle AgentActionsUpTo must return nil")
	}
	var nilHC *headlessCore
	if nilHC.Actions() != nil || nilHC.PerformAction("a", "activate", "") {
		t.Fatal("nil headlessCore Actions/PerformAction must return nil/false")
	}
	zeroHC := &headlessCore{}
	if zeroHC.Actions() != nil || zeroHC.PerformAction("a", "activate", "") {
		t.Fatal("zero headlessCore Actions/PerformAction must return nil/false")
	}

	var nilHook *testAgentHook
	if _, err := h.AttachAgentHook(nil); !errors.Is(err, errNilHook) {
		t.Fatalf("AttachAgentHook(nil) err = %v, want errNilHook", err)
	}
	if _, err := h.AttachAgentHook(nilHook); !errors.Is(err, errNilHook) {
		t.Fatalf("AttachAgentHook(typed nil) err = %v, want errNilHook", err)
	}

	// Same-goroutine RunSync executes inline without deadlocking.
	ran := false
	//nolint:staticcheck // Intentionally verifying RunSync handles nil ctx safely.
	if err := h.RunSync(nil, func() { ran = true }); err != nil || !ran {
		t.Fatalf("same-goroutine RunSync(nil, fn) err=%v ran=%v", err, ran)
	}
	if err := h.RunSync(context.Background(), nil); err != nil {
		t.Fatalf("RunSync(bg, nil) err = %v, want nil", err)
	}

	// Pre-cancelled context short-circuits before Alive/fn.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	preCanceledRan := false
	if err := h.RunSync(canceled, func() { preCanceledRan = true }); !errors.Is(err, context.Canceled) || preCanceledRan {
		t.Fatalf("pre-cancelled RunSync err = %v ran = %v, want context.Canceled and false", err, preCanceledRan)
	}

	app.closeApp()
	if h.Alive() {
		t.Fatal("AppHandle must report dead after closeApp")
	}
	if h.Post(func() {}) {
		t.Fatal("Post after closeApp must return false")
	}
	closedRan := false
	if err := h.RunSync(context.Background(), func() { closedRan = true }); !errors.Is(err, errAppClosed) || closedRan {
		t.Fatalf("closed same-goroutine RunSync err = %v ran = %v, want errAppClosed and false", err, closedRan)
	}
	if _, err := h.AttachAgentHook(&testAgentHook{}); !errors.Is(err, errAppClosed) {
		t.Fatalf("AttachAgentHook after closeApp err = %v, want errAppClosed", err)
	}
	// Second closeApp is a no-op.
	app.closeApp()
}

func TestRunSyncCrossGoroutineStateMachine(t *testing.T) {
	t.Parallel()

	// 1. Normal execution & panic re-throw.
	app := NewApp()
	h := corebridge.AppBridge(app)
	done := make(chan error, 1)
	go func() {
		done <- h.RunSync(context.Background(), func() {})
	}()
	waitForExtQueue(t, app)
	app.drainExternalPosts()
	if err := <-done; err != nil {
		t.Fatalf("cross-goroutine RunSync err = %v", err)
	}

	panicOut := make(chan any, 1)
	go func() {
		defer func() { panicOut <- recover() }()
		_ = h.RunSync(context.Background(), func() { panic("boom-sync") })
	}()
	waitForExtQueue(t, app)
	app.drainExternalPosts()
	if got := <-panicOut; got != "boom-sync" {
		t.Fatalf("RunSync recovered panic = %v, want boom-sync", got)
	}

	// 2. External closeApp while pending (CAS pending->cancelled succeeds).
	closePending := make(chan error, 1)
	pendingRan := false
	go func() {
		closePending <- h.RunSync(context.Background(), func() { pendingRan = true })
	}()
	waitForExtQueue(t, app)
	app.closeApp()
	if err := <-closePending; !errors.Is(err, errAppClosed) {
		t.Fatalf("pending closeApp RunSync err = %v, want errAppClosed", err)
	}
	if pendingRan {
		t.Fatal("cancelled pending fn ran")
	}

	// 3. Context cancellation while pending (CAS pending->cancelled succeeds, UI skips).
	app2 := NewApp()
	h2 := corebridge.AppBridge(app2)
	ctx, cancel := context.WithCancel(context.Background())
	ctxErr := make(chan error, 1)
	ranAfterCancel := false
	go func() {
		ctxErr <- h2.RunSync(ctx, func() { ranAfterCancel = true })
	}()
	waitForExtQueue(t, app2)
	cancel()
	if err := <-ctxErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("pending cancel RunSync err = %v, want context.Canceled", err)
	}
	app2.drainExternalPosts()
	if ranAfterCancel {
		t.Fatal("cancelled RunSync callback must not execute")
	}

	// 4. Context cancellation after execution started (CAS fails, waits for completion).
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	inFlightErr := make(chan error, 1)
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		inFlightErr <- h2.RunSync(ctx2, func() {
			close(started)
			<-release
			close(finished)
		})
	}()
	waitForExtQueue(t, app2)
	uiDone := make(chan struct{})
	go func() {
		app2.drainExternalPosts()
		close(uiDone)
	}()
	<-started
	cancel2()
	select {
	case err := <-inFlightErr:
		t.Fatalf("RunSync returned early before in-flight fn completed: %v", err)
	case <-time.After(15 * time.Millisecond):
	}
	close(release)
	<-uiDone
	<-finished
	if err := <-inFlightErr; err != nil {
		t.Fatalf("in-flight cancelled RunSync err = %v, want nil", err)
	}

	// 5. Callback closes its own App and returns normally (CAS fails, waits <-done -> nil).
	selfCloseErr := make(chan error, 1)
	started5 := make(chan struct{})
	release5 := make(chan struct{})
	go func() {
		selfCloseErr <- h2.RunSync(context.Background(), func() {
			close(started5)
			<-release5
		})
	}()
	waitForExtQueue(t, app2)
	uiDone5 := make(chan struct{})
	go func() {
		app2.drainExternalPosts()
		close(uiDone5)
	}()
	<-started5
	app2.closeApp()
	select {
	case err := <-selfCloseErr:
		t.Fatalf("self-closing RunSync returned before fn completed: %v", err)
	case <-time.After(15 * time.Millisecond):
	}
	close(release5)
	<-uiDone5
	if err := <-selfCloseErr; err != nil {
		t.Fatalf("self-closing RunSync err = %v, want nil", err)
	}

	// 6. Callback closes its own App then panics (CAS fails, waits <-done -> rethrows panic).
	app3 := NewApp()
	h3 := corebridge.AppBridge(app3)
	selfClosePanic := make(chan any, 1)
	uiPanic3 := make(chan any, 1)
	started3 := make(chan struct{})
	release3 := make(chan struct{})
	go func() {
		defer func() { selfClosePanic <- recover() }()
		_ = h3.RunSync(context.Background(), func() {
			app3.closeApp()
			close(started3)
			<-release3
			panic("self-close-panic")
		})
	}()
	waitForExtQueue(t, app3)
	uiDone3 := make(chan struct{})
	go func() {
		defer func() {
			uiPanic3 <- recover()
			close(uiDone3)
		}()
		app3.drainExternalPosts()
	}()
	<-started3
	select {
	case got := <-selfClosePanic:
		t.Fatalf("self-close RunSync panicked early before release: %v", got)
	case <-time.After(15 * time.Millisecond):
	}
	close(release3)
	<-uiDone3
	if got := <-uiPanic3; got != nil {
		t.Fatalf("drainExternalPosts leaked RunSync panic to UI goroutine: %v", got)
	}
	if got := <-selfClosePanic; got != "self-close-panic" {
		t.Fatalf("self-close panic recovered = %v, want self-close-panic", got)
	}
}

func TestDrainExternalPostsPanicCloseAndStarvationGuard(t *testing.T) {
	t.Parallel()

	// 1. Panic on item 0 preserves remaining batch items and new posts in FIFO order.
	app := NewApp()
	h := corebridge.AppBridge(app)
	var order []string
	h.Post(func() {
		h.Post(func() { order = append(order, "new-post") })
		order = append(order, "p0")
		panic("ext-boom")
	})
	h.Post(func() { order = append(order, "p1") })
	expectPanicMsg(t, "ext-boom", app.drainExternalPosts)
	app.drainExternalPosts()
	want := []string{"p0", "p1", "new-post"}
	if !slices.Equal(order, want) {
		t.Fatalf("drain order after panic = %v, want %v", order, want)
	}

	// 2. Posting inside a batch defers to the next drain (anti-starvation).
	order = nil
	h.Post(func() {
		order = append(order, "b1")
		h.Post(func() { order = append(order, "b2") })
	})
	app.drainExternalPosts()
	if !slices.Equal(order, []string{"b1"}) {
		t.Fatalf("single drain ran %v, want [b1]", order)
	}
	app.drainExternalPosts()
	if !slices.Equal(order, []string{"b1", "b2"}) {
		t.Fatalf("second drain ran %v, want [b1 b2]", order)
	}

	// 3. Closing App inside a batch truncates remaining items immediately.
	order = nil
	h.Post(func() {
		order = append(order, "first")
		app.closeApp()
	})
	h.Post(func() { order = append(order, "must-not-run") })
	app.drainExternalPosts()
	if !slices.Equal(order, []string{"first"}) {
		t.Fatalf("drain after closeApp ran %v, want [first]", order)
	}

	// 4. Reentrant Frame()/drainExternalPosts() inside an external post callback keeps new posts queued.
	reenterHC := newTestHeadless(t, corebridge.HeadlessConfig{Root: Div().ID("static-reenter")})
	defer reenterHC.Close()
	rh := corebridge.AppBridge(reenterHC.app)
	secondRan := false
	secondRanInside := false
	rh.Post(func() {
		rh.Post(func() { secondRan = true })
		reenterHC.Frame()
		secondRanInside = secondRan
	})
	reenterHC.Frame()
	if secondRanInside || secondRan {
		t.Fatalf("reentrant drainExternalPosts bypassed single-batch boundary: inside=%v after=%v", secondRanInside, secondRan)
	}
	reenterHC.Frame()
	if !secondRan {
		t.Fatal("queued post must execute on the next Frame after extDraining resets")
	}
}

func TestAgentHookSequenceAndIdempotentDetach(t *testing.T) {
	t.Parallel()

	app := NewApp()
	h := corebridge.AppBridge(app)
	hook := &testAgentHook{}
	detach, err := h.AttachAgentHook(hook)
	if err != nil {
		t.Fatalf("AttachAgentHook err = %v", err)
	}
	hook2 := &testAgentHook{}
	detach2, err := h.AttachAgentHook(hook2)
	if err != nil {
		t.Fatalf("AttachAgentHook2 err = %v", err)
	}
	detach2()
	detach2() // idempotent

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:  app,
		Root: Div().ID("r"),
	})
	if hc.App() != app || hc.Window() != hc.win {
		t.Fatalf("App/Window mismatch: app=%v win=%v", hc.App(), hc.Window())
	}
	var nilHC *headlessCore
	if nilHC.App() != nil || nilHC.Window() != nil {
		t.Fatal("nil headlessCore App/Window must return nil")
	}
	hc.Close()
	app.closeApp()
	detach()
	detach()

	want := []string{"added", "waiters", "removed", "closing"}
	if got := hook.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("hook events = %v, want %v", got, want)
	}
	if got := hook2.snapshot(); len(got) != 0 {
		t.Fatalf("detached hook2 received events: %v", got)
	}
}

func TestLifecycleAntiZombieEffectAndCloseRecovery(t *testing.T) {
	t.Parallel()

	// 1. Same-frame WithEnvironment update + unmount must not run the unmounted Effect.
	envKey := NewEnvironmentKey(1)
	envVal := NewState(1)
	show := NewState(true)
	effectRuns := 0
	cleanupRuns := 0
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			val := envVal.Get(cx)
			visible := show.Get(cx)
			var child Element
			if visible {
				child = Mount(func(ic *InitContext) *probeComp {
					Effect(ic, func(ecx *Cx) func() {
						_ = ReadEnvironment(ecx, envKey)
						effectRuns++
						return func() { cleanupRuns++ }
					})
					return &probeComp{buildFn: func(bcx *Cx) Element {
						_ = ReadEnvironment(bcx, envKey)
						return Text("child")
					}}
				})
			}
			// Attach WithEnvironment to a persistent Div so reconcileEnvScopes runs
			// and notifies the old Effect dep in the same frame before unmount.
			return WithEnvironment(envKey, val, Div(child))
		}),
	})
	if effectRuns != 1 {
		t.Fatalf("initial effectRuns = %d, want 1", effectRuns)
	}
	postCalls := 0
	hc.app.postHook = func() {
		postCalls++
		hc.app.drainPost()
	}
	envVal.Set(2)
	show.Set(false)
	hc.Frame()
	if effectRuns != 1 || cleanupRuns != 1 || postCalls > 1 {
		t.Fatalf("effectRuns=%d cleanupRuns=%d postCalls=%d after same-frame unmount, want 1, 1, <=1", effectRuns, cleanupRuns, postCalls)
	}
	hc.Close()

	// 2. Normal Close leaves zero live arena nodes and clears root subscriptions.
	if hc.win.pipeline.tree.arena.liveCount != 0 {
		t.Fatalf("liveCount after Close = %d, want 0", hc.win.pipeline.tree.arena.liveCount)
	}
	if hc.win.pipeline.tree.rootSub.deps != nil {
		t.Fatal("rootSub deps must be cleared on Close")
	}

	// 3. OnMount self-close skips sibling OnMount and discards cleanly.
	var selfCloseHC *headlessCore
	var events []string
	mountPair := NewState(false)
	selfCloseHC = newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if !mountPair.Get(cx) {
				return Div()
			}
			return Column(
				Mount(func(*InitContext) *probeComp {
					return &probeComp{
						mountFn: func(*Cx) {
							events = append(events, "m1")
							selfCloseHC.Close()
						},
						unmountFn: func() { events = append(events, "u1") },
					}
				}),
				Mount(func(*InitContext) *probeComp {
					return &probeComp{
						mountFn:   func(*Cx) { events = append(events, "m2") },
						unmountFn: func() { events = append(events, "u2") },
					}
				}),
			)
		}),
	})
	mountPair.Set(true)
	selfCloseHC.Frame()
	if !selfCloseHC.isClosed() {
		t.Fatal("expected self-closed headless window")
	}
	if !slices.Equal(events, []string{"m1", "u1"}) {
		t.Fatalf("OnMount self-close events = %v, want [m1 u1]", events)
	}
	if selfCloseHC.win.pipeline.tree.arena.liveCount != 0 {
		t.Fatalf("liveCount after OnMount self-close = %d, want 0", selfCloseHC.win.pipeline.tree.arena.liveCount)
	}

	// 4. OnUnmount panic still releases fonts, removes window, notifies hook, and closes owned App.
	sharedHook := &testAgentHook{}
	panicUnmountHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Mount(func(*InitContext) *probeComp {
			return &probeComp{
				unmountFn: func() { panic("unmount-boom") },
			}
		}),
	})
	ownedApp := panicUnmountHC.app
	_, _ = corebridge.AppBridge(ownedApp).AttachAgentHook(sharedHook)
	expectPanicMsg(t, "unmount-boom", panicUnmountHC.Close)
	if ownedApp.fonts.sys != nil || panicUnmountHC.win.pipeline.fonts != nil {
		t.Fatal("fonts must be nil after panicking Close")
	}
	if len(ownedApp.windows) != 0 {
		t.Fatalf("ownedApp.windows = %d, want 0", len(ownedApp.windows))
	}
	if ownedApp.isAlive() {
		t.Fatal("ownedApp must be closed after panicking Close")
	}
	if got := sharedHook.snapshot(); !slices.Equal(got, []string{"removed", "closing"}) {
		t.Fatalf("hook events after panicking Close = %v, want [removed closing]", got)
	}

	// 5. First-frame Build mid-way panic (root == nil) sweeps orphan nodes via forEachLive.
	appFirst := NewApp()
	var capturedWin *Window
	firstHook := &testAgentHook{
		onAdded: func(w any) {
			if aw, ok := w.(agentWindowHandle); ok {
				capturedWin = aw.win
			}
		},
	}
	_, _ = corebridge.AppBridge(appFirst).AttachAgentHook(firstHook)
	var orphanCreated, orphanUnmounted bool
	var orphanEff EffectHandle
	orphanRef := NewRef()
	expectPanicMsg(t, "first-build-boom", func() {
		corebridge.NewHeadless(corebridge.HeadlessConfig{
			App: appFirst,
			Root: Column(
				Mount(func(ic *InitContext) *probeComp {
					orphanCreated = true
					orphanEff = Effect(ic, func(*Cx) func() { return nil })
					return &probeComp{
						unmountFn: func() { orphanUnmounted = true },
						buildFn:   func(*Cx) Element { return Text("ok").Ref(orphanRef) },
					}
				}),
				Func(func(*Cx) Element { panic("first-build-boom") }),
			),
		})
	})
	if !orphanCreated || orphanEff.node == nil || !orphanEff.node.disposed || orphanRef.NodeID() != 0 {
		t.Fatalf("first-frame orphan not cleaned: created=%v disposed=%v ref=%d",
			orphanCreated, orphanEff.node != nil && orphanEff.node.disposed, orphanRef.NodeID())
	}
	if capturedWin == nil || capturedWin.pipeline.tree.arena.liveCount != 0 {
		t.Fatalf("first-frame panic arena leak: win=%v", capturedWin)
	}
	if orphanUnmounted {
		t.Fatal("uncommitted orphan from first-frame panic must be discarded, not unmounted")
	}
	if len(appFirst.windows) != 0 {
		t.Fatalf("appFirst.windows = %d, want 0", len(appFirst.windows))
	}
	if got := firstHook.snapshot(); !slices.Equal(got, []string{"added", "removed"}) {
		t.Fatalf("first-frame panic hook events = %v, want [added removed]", got)
	}

	// 6. Non-first-frame panic (root != nil) with detached node + new orphan sweeps both on Close.
	step := NewState(0)
	var liveUnmounted, orphan2Created, orphan2Unmounted bool
	var orphan2Eff EffectHandle
	hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if step.Get(cx) == 0 {
				return Column(
					Div(
						Mount(func(*InitContext) *probeComp {
							return &probeComp{
								unmountFn: func() { liveUnmounted = true },
								buildFn:   func(*Cx) Element { return Text("old") },
							}
						}),
					),
					Div(),
				)
			}
			return Column(
				Div(),
				Div(
					Mount(func(ic *InitContext) *probeComp {
						orphan2Created = true
						orphan2Eff = Effect(ic, func(*Cx) func() { return nil })
						return &probeComp{
							unmountFn: func() { orphan2Unmounted = true },
							buildFn:   func(*Cx) Element { return Div() },
						}
					}).Key("new-orphan"),
					Func(func(*Cx) Element { panic("second-build-boom") }),
				),
			)
		}),
	})
	step.Set(1)
	if hc2.win.pipeline.tree.ids.dirty {
		t.Fatal("ids.dirty must be false before non-first-frame partial rebuild panic")
	}
	expectPanicMsg(t, "second-build-boom", hc2.Frame)
	if !hc2.win.pipeline.tree.ids.dirty {
		t.Fatal("ids.dirty must already be true after mid-Phase-1 panic")
	}
	hc2.Close()
	if !liveUnmounted {
		t.Fatal("detached mounted node must be unmounted during Stage 2 Close recovery")
	}
	if !orphan2Created || orphan2Eff.node == nil || !orphan2Eff.node.disposed {
		t.Fatalf("non-first-frame orphan not discarded: created=%v disposed=%v",
			orphan2Created, orphan2Eff.node != nil && orphan2Eff.node.disposed)
	}
	if orphan2Unmounted {
		t.Fatal("new uncommitted orphan must be discarded, not unmounted")
	}
	if hc2.win.pipeline.tree.arena.liveCount != 0 {
		t.Fatalf("liveCount after non-first-frame panic Close = %d, want 0", hc2.win.pipeline.tree.arena.liveCount)
	}

	// 6b. Non-first-frame runRootRebuild panic (no Text/ID/Private/migration) sets ids.dirty before rebuild.
	rootRebuildList := NewList(0)
	hcRootPanic := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			EachList(
				rootRebuildList,
				func(v int) string {
					if v == 0 {
						return "0"
					}
					return "1"
				},
				func(_ *Cx, _ int, item int) Element {
					if item == 1 {
						panic("root-rebuild-boom")
					}
					return Div()
				},
			),
		),
	})
	if hcRootPanic.win.pipeline.tree.ids.dirty {
		t.Fatal("ids.dirty must be false before non-first-frame runRootRebuild panic")
	}
	rootRebuildList.Splice(1, 0, 1)
	if !hcRootPanic.win.pipeline.tree.rootSub.needsRun(hcRootPanic.app) {
		t.Fatal("expected rootSub.needsRun(app) == true after rootRebuildList.Splice")
	}
	expectPanicMsg(t, "root-rebuild-boom", hcRootPanic.Frame)
	if !hcRootPanic.win.pipeline.tree.ids.dirty {
		t.Fatal("ids.dirty must already be true after mid-runRootRebuild panic")
	}
	hcRootPanic.Close()
	if hcRootPanic.win.pipeline.tree.arena.liveCount != 0 {
		t.Fatalf("liveCount after runRootRebuild panic Close = %d, want 0", hcRootPanic.win.pipeline.tree.arena.liveCount)
	}

	// 7. OnUnmount self-close is idempotent and does not double-unmount.
	var selfUnmountHC *headlessCore
	unmountCount := 0
	selfUnmountHC = newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Mount(func(*InitContext) *probeComp {
			return &probeComp{
				unmountFn: func() {
					unmountCount++
					selfUnmountHC.Close()
				},
			}
		}),
	})
	selfUnmountHC.Close()
	if unmountCount != 1 {
		t.Fatalf("unmountCount = %d, want 1", unmountCount)
	}

	// 8. Unmounted node staged via stageUnmountNodes is discarded (not unmounted) by commitAndDrain.
	discHC := newTestHeadless(t, corebridge.HeadlessConfig{Root: Div()})
	defer discHC.Close()
	discNode := discHC.win.pipeline.tree.arena.alloc()
	discNode.kind = kindComponent
	discUnmounted := false
	discSlot := &componentSlot{comp: &probeComp{unmountFn: func() { discUnmounted = true }}}
	discNode.ensureCold().comp = discSlot
	discHC.win.pipeline.stageUnmountNodes([]*RenderNode{discNode})
	discHC.win.pipeline.commitAndDrain(discHC.win.pipeline.tree.rootNode(), discHC.win.pipeline.tree.baseCx(), false)
	if !discSlot.discarded || discUnmounted {
		t.Fatalf("expected uncommitted staged node to be discarded: discarded=%v unmounted=%v", discSlot.discarded, discUnmounted)
	}
}

func TestRunComponentUnmountsPanicIsolation(t *testing.T) {
	t.Parallel()

	runCase := func(t *testing.T, useClose bool) {
		t.Helper()
		show := NewState(true)
		var unmounted []string
		var cleaned []string
		var effs [3]EffectHandle
		mkItem := func(idx int, name string, shouldPanic bool) Element {
			return Mount(func(ic *InitContext) *probeComp {
				effs[idx] = Effect(ic, func(*Cx) func() {
					return func() { cleaned = append(cleaned, name) }
				})
				return &probeComp{
					unmountFn: func() {
						unmounted = append(unmounted, name)
						if shouldPanic {
							panic("unmount-mid-boom")
						}
					},
				}
			})
		}
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div()
				}
				return Column(
					mkItem(0, "B", false),
					mkItem(1, "A", true),
					mkItem(2, "C", false),
				)
			}),
		})
		if useClose {
			expectPanicMsg(t, "unmount-mid-boom", hc.Close)
		} else {
			show.Set(false)
			expectPanicMsg(t, "unmount-mid-boom", hc.Frame)
			hc.Close()
		}
		for _, want := range []string{"B", "A", "C"} {
			if !slices.Contains(unmounted, want) || !slices.Contains(cleaned, want) {
				t.Fatalf("useClose=%v missing cleanup for %s: unmounted=%v cleaned=%v", useClose, want, unmounted, cleaned)
			}
		}
		for i, eh := range effs {
			if eh.node == nil || !eh.node.disposed || len(eh.node.deps) != 0 {
				t.Fatalf("useClose=%v effect[%d] still active or subscribed", useClose, i)
			}
		}
		if hc.win.pipeline.tree.arena.liveCount != 0 {
			t.Fatalf("useClose=%v liveCount=%d, want 0", useClose, hc.win.pipeline.tree.arena.liveCount)
		}
	}

	t.Run("commitAndDrain", func(t *testing.T) {
		t.Parallel()
		runCase(t, false)
	})
	t.Run("Close", func(t *testing.T) {
		t.Parallel()
		runCase(t, true)
	})
}

func TestEmptyRootPostEventsAndDynamicRootClear(t *testing.T) {
	t.Parallel()

	// 1. Empty root initial frame, repeated Frame, runRoot(nil, false), and Resize.
	app := NewApp()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  320,
		Height: 240,
		Scale:  1,
	})
	defer hc.Close()
	if got := hc.Counters().Renders; got != 1 {
		t.Fatalf("initial empty root Renders = %d, want 1", got)
	}
	hc.Frame()
	hc.win.pipeline.tree.runRoot(nil, false)
	if got := hc.Counters().Renders; got != 1 {
		t.Fatalf("idle empty root Renders = %d, want 1", got)
	}
	paintsBefore := hc.Counters().Paints
	hc.Resize(400, 300, 2)
	if got := hc.Counters().Renders; got != 1 {
		t.Fatalf("Resize on empty root must not re-render: Renders = %d", got)
	}
	if hc.Counters().Paints != paintsBefore+1 {
		t.Fatalf("Resize on empty root should clear once: Paints %d -> %d", paintsBefore, hc.Counters().Paints)
	}
	// Invalid or identical Resize is ignored.
	hc.Resize(400, 300, 2)
	hc.Resize(-1, float32(math.NaN()), float32(math.Inf(1)))
	if hc.Counters().Paints != paintsBefore+1 {
		t.Fatal("invalid/no-op Resize must not repaint")
	}

	// 2. Static root with .ID(...) reports hasFrameWork()==false and does not wake waiters.
	hook := &testAgentHook{}
	wApp := NewApp()
	_, _ = corebridge.AppBridge(wApp).AttachAgentHook(hook)
	idHC := newTestHeadless(t, corebridge.HeadlessConfig{
		App:  wApp,
		Root: Column(Div().ID("static"), Text("hello")),
	})
	defer idHC.Close()
	waitersBefore := len(hook.snapshot())
	if idHC.win.pipeline.hasFrameWork() {
		t.Fatal("static root with .ID() must have hasFrameWork() == false")
	}
	idHC.Frame()
	if len(hook.snapshot()) != waitersBefore {
		t.Fatalf("idle Frame triggered waiters: %v", hook.snapshot())
	}

	// 3. enqueuePostEvent 256/257 batching, order, zero counter increment on clean next frame.
	var gotOrder []int
	for i := range maxPostCommitEventsPerBatch + 1 {
		idx := i
		idHC.win.pipeline.enqueuePostEvent(func() {
			gotOrder = append(gotOrder, idx)
		})
	}
	countersBefore := idHC.Counters()
	idHC.Frame()
	if len(gotOrder) != maxPostCommitEventsPerBatch {
		t.Fatalf("first batch ran %d events, want %d", len(gotOrder), maxPostCommitEventsPerBatch)
	}
	if idHC.Counters() != countersBefore {
		t.Fatalf("post-event-only frame mutated counters: %+v -> %+v", countersBefore, idHC.Counters())
	}
	idHC.Frame()
	if len(gotOrder) != maxPostCommitEventsPerBatch+1 {
		t.Fatalf("second batch ran %d events, want %d", len(gotOrder), maxPostCommitEventsPerBatch+1)
	}
	for i, v := range gotOrder {
		if v != i {
			t.Fatalf("postEvent order broken at %d: got %d", i, v)
		}
	}
	if idHC.Counters() != countersBefore {
		t.Fatalf("second post-event-only frame mutated counters: %+v -> %+v", countersBefore, idHC.Counters())
	}

	// Panic inside drainPostEvents preserves tail + subsequent enqueue.
	var tail []string
	idHC.win.pipeline.enqueuePostEvent(func() {
		tail = append(tail, "e0")
		idHC.win.pipeline.enqueuePostEvent(func() { tail = append(tail, "e2") })
		panic("post-boom")
	})
	idHC.win.pipeline.enqueuePostEvent(func() { tail = append(tail, "e1") })
	expectPanicMsg(t, "post-boom", idHC.Frame)
	idHC.Frame()
	if !slices.Equal(tail, []string{"e0", "e1", "e2"}) {
		t.Fatalf("postEvent tail after panic = %v, want [e0 e1 e2]", tail)
	}

	// Closing inside drainPostEvents stops remaining callbacks.
	closePostHC := newTestHeadless(t, corebridge.HeadlessConfig{Root: Div()})
	ranSecond := false
	closePostHC.win.pipeline.enqueuePostEvent(func() { closePostHC.Close() })
	closePostHC.win.pipeline.enqueuePostEvent(func() { ranSecond = true })
	closePostHC.Frame()
	if ranSecond {
		t.Fatal("postEvent after Close must not run")
	}

	// 4. Dynamic non-empty root switching to nil clears screen and resets hasPresented.
	dynHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().Width(50).Height(50).Background(RGB(0xff0000)).Build()),
	})
	defer dynHC.Close()
	if !dynHC.win.pipeline.render.hasPresented {
		t.Fatal("expected hasPresented == true for non-empty root")
	}
	paints := dynHC.Counters().Paints
	dynHC.win.pipeline.rootEl = nil
	dynHC.win.pipeline.tree.rootSub.state = computedDirty
	dynHC.Frame()
	if dynHC.win.pipeline.render.hasPresented {
		t.Fatal("expected hasPresented == false after switching to nil root")
	}
	if dynHC.Counters().Paints != paints+1 {
		t.Fatalf("expected clear paint after switching to nil root: %d -> %d", paints, dynHC.Counters().Paints)
	}
}

func TestWindowDirectionClockLocaleAndAppBroadcast(t *testing.T) {
	t.Parallel()

	// 1. RTL windowDirection is SSOT across Build, OnMount, and Effect rerun.
	var buildDir, mountDir, effDir LayoutDirection
	tick := NewState(0)
	envKey := NewEnvironmentKey("default")
	var mountEnv string
	var mountTheme *Theme
	rtlHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Direction: corebridge.LayoutDirectionRightToLeft,
		Locale:    "ar-SA",
		Root: WithTheme(DarkTheme(), WithEnvironment(envKey, "scoped", Mount(func(ic *InitContext) *probeComp {
			Effect(ic, func(ecx *Cx) func() {
				_ = tick.Get(ecx)
				effDir = ecx.LayoutDirection()
				return nil
			})
			return &probeComp{
				buildFn: func(bcx *Cx) Element {
					buildDir = bcx.LayoutDirection()
					return Text("مرحبا").ID("rtl-text")
				},
				mountFn: func(mcx *Cx) {
					mountDir = mcx.LayoutDirection()
					mountEnv = ReadEnvironment(mcx, envKey)
					mountTheme = mcx.Theme()
				},
			}
		}))),
	})
	defer rtlHC.Close()
	if buildDir != LayoutDirectionRightToLeft || mountDir != LayoutDirectionRightToLeft || effDir != LayoutDirectionRightToLeft {
		t.Fatalf("RTL dirs mismatch: build=%v mount=%v eff=%v", buildDir, mountDir, effDir)
	}
	if mountEnv != "scoped" || *mountTheme != *DarkTheme() {
		t.Fatalf("pendingMount scope mismatch: env=%q themeDark=%v", mountEnv, *mountTheme == *DarkTheme())
	}
	effDir = LayoutDirectionAutomatic
	tick.Set(1)
	rtlHC.Frame()
	if effDir != LayoutDirectionRightToLeft {
		t.Fatalf("Effect rerun dir = %v, want RTL", effDir)
	}

	// 2. ManualClock flows to Build and PaintBindings frameTime().
	var buildTime, paintTime time.Time
	mcHC := newTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			buildTime = cx.frameTime()
			return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
				Style: func(at FrameClock, s *PaintStyleBuilder) {
					paintTime = at.frameTime()
					s.Background(RGB(0x112233))
				},
			})
		}),
	})
	defer mcHC.Close()
	epoch := time.Unix(0, 0).UTC()
	if !buildTime.Equal(epoch) || !paintTime.Equal(epoch) {
		t.Fatalf("manual clock times: build=%v paint=%v want=%v", buildTime, paintTime, epoch)
	}

	// 3. Realtime clock advances monotonically; EnableManualClock freezes it.
	var rt1, rt2 time.Time
	rtTick := NewState(0)
	rtHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			_ = rtTick.Get(cx)
			if !IsVerifyReadOnly(cx) {
				if rt1.IsZero() {
					rt1 = cx.frameTime()
				} else {
					rt2 = cx.frameTime()
				}
			}
			return Div()
		}),
	})
	defer rtHC.Close()
	time.Sleep(2 * time.Millisecond)
	rtTick.Set(1)
	rtHC.Frame()
	if rt2.Before(rt1) || rt1.IsZero() {
		t.Fatalf("realtime clock did not advance monotonically: rt1=%v rt2=%v", rt1, rt2)
	}
	rtHC.win.pipeline.now = time.Time{}
	rtHC.EnableManualClock()
	if !rtHC.win.pipeline.now.Equal(epoch) {
		t.Fatalf("EnableManualClock zero-now fallback = %v, want %v", rtHC.win.pipeline.now, epoch)
	}

	// 4. SetTheme & SetLayoutDirection tolerate closing a sibling window without skipping the next window.
	bApp := NewApp()
	hcA := newTestHeadless(t, corebridge.HeadlessConfig{App: bApp, Root: Div().ID("a")})
	hcB := newTestHeadless(t, corebridge.HeadlessConfig{App: bApp, Root: Div().ID("b")})
	hcC := newTestHeadless(t, corebridge.HeadlessConfig{App: bApp, Root: Div().ID("c")})
	defer hcA.Close()
	defer hcC.Close()
	hcA.win.pipeline.tree.themeDep.subs.add(&closeOnInvalidSub{fn: hcB.Close})
	bApp.SetTheme(DarkTheme())
	if !hcB.isClosed() {
		t.Fatal("expected hcB to be closed during broadcast")
	}
	if !hcC.win.pipeline.render.visualStale {
		t.Fatal("hcC must still receive SetTheme broadcast after hcB closes")
	}
	hcB2 := newTestHeadless(t, corebridge.HeadlessConfig{App: bApp, Root: Div().ID("b2")})
	hcA.win.pipeline.tree.layoutDirDep.subs.add(&closeOnInvalidSub{fn: hcB2.Close})
	hcC.win.pipeline.render.visualStale = false
	bApp.SetLayoutDirection(LayoutDirectionRightToLeft)
	if !hcC.win.pipeline.render.visualStale {
		t.Fatal("hcC must still receive SetLayoutDirection broadcast after hcB2 closes")
	}

	// 5. Run(fn) self-close exits cleanly without running another frame.
	runHC := newTestHeadless(t, corebridge.HeadlessConfig{Root: Div().ID("run")})
	rendersBefore := runHC.Counters().Renders
	runHC.Run(func(any) { runHC.Close() })
	if runHC.Counters().Renders != rendersBefore {
		t.Fatal("Run(fn) must not execute runFrame after self-close")
	}

	// 6. External post closing the window stops drainAppWork before drainPost/runFrame.
	postCloseState := NewState(0)
	postCloseHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			_ = postCloseState.Get(cx)
			return Div().ID("pc")
		}),
	})
	postRenders := postCloseHC.Counters().Renders
	postRan := false
	postCloseHC.app.post(func() { postRan = true })
	corebridge.AppBridge(postCloseHC.app).Post(func() {
		postCloseState.Set(1)
		postCloseHC.Close()
	})
	postCloseHC.Frame()
	if postRan || postCloseHC.Counters().Renders != postRenders {
		t.Fatalf("external post closing window must stop before drainPost/runFrame: postRan=%v renders=%d want=%d",
			postRan, postCloseHC.Counters().Renders, postRenders)
	}
}

func TestInspectIDIndexHiddenAndFiveDimensions(t *testing.T) {
	t.Parallel()

	// 1. Escaped Each keys + multi-segment WithScopeID + round-trip Inspect <-> InspectPath.
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:     200,
		Height:    120,
		Direction: corebridge.LayoutDirectionRightToLeft,
		Root: WithScopeID("root/scope", Column(
			Each([]string{"a/b%c"}, func(s string) string { return s }, func(_ *Cx, _ int, _ string) Element {
				return Div().ID("row").Style(NewStyle().Width(100).Height(40).Build())
			}),
			Div().ID("clipbox").Style(
				NewStyle().Width(60).Height(50).
					OverflowHidden().
					BorderWidth(4).
					BorderColor(ColorBorder).
					RadiusTopStart(8).
					Gap(6).
					Grow(1).
					Shrink(2).
					Elevation(ElevationFloating).
					Cursor(CursorPointer).
					Opacity(0.5).
					Build(),
			).Children(
				Div().ID("inner").Style(NewStyle().Width(80).Height(80).Opacity(0.4).Build()),
			),
			WithTheme(DarkTheme(), Div().ID("dark-static").Style(
				NewStyle().Width(30).Height(20).Background(ColorSurface).Build(),
			)),
			Div().ID("rtl-border").Style(
				NewStyle().Width(40).Height(20).BorderStartWidth(5).BorderEndWidth(2).Build(),
			),
			Mount(func(*InitContext) *probeComp {
				return &probeComp{buildFn: func(*Cx) Element {
					return Text("hello").Style(NewStyle().FontSize(14).LineHeight(1.5).Build())
				}}
			}).ID("host-wrap"),
		)),
	})
	defer hc.Close()

	rowInfo, err := hc.Inspect("row")
	if err != nil {
		t.Fatalf("Inspect(row) err = %v", err)
	}
	wantPath := "root%2Fscope/a%2Fb%25c/row"
	if rowInfo.Path != wantPath {
		t.Fatalf("row path = %q, want %q", rowInfo.Path, wantPath)
	}
	byPath, err := hc.InspectPath(wantPath)
	if err != nil || byPath.NodeID != rowInfo.NodeID {
		t.Fatalf("InspectPath round-trip failed: info=%+v err=%v", byPath, err)
	}

	clipInfo, err := hc.Inspect("clipbox")
	if err != nil {
		t.Fatalf("Inspect(clipbox) err = %v", err)
	}
	if clipInfo.Style.OverflowX != corebridge.OverflowHidden || clipInfo.Style.OverflowY != corebridge.OverflowHidden {
		t.Fatalf("clipbox overflow = (%d, %d), want Hidden", clipInfo.Style.OverflowX, clipInfo.Style.OverflowY)
	}
	if clipInfo.Style.CornerRadii != ([4]float32{0, 8, 0, 0}) {
		t.Fatalf("RTL RadiusTopStart = %v, want [0 8 0 0]", clipInfo.Style.CornerRadii)
	}
	if clipInfo.Style.Elevation != 2 || clipInfo.Style.Cursor != 1 {
		t.Fatalf("elevation=%d cursor=%d, want 2 and 1", clipInfo.Style.Elevation, clipInfo.Style.Cursor)
	}
	if clipInfo.Style.GapX != 6 || clipInfo.Style.GapY != 6 || clipInfo.Style.FlexGrow != 1 || clipInfo.Style.FlexShrink != 2 {
		t.Fatalf("unexpected flex/gap style: %+v", clipInfo.Style)
	}
	// VisibleRect includes own visible border (parent clip is viewport, not own padding box).
	if clipInfo.VisibleRect.Width != 60 || clipInfo.VisibleRect.Height != 50 {
		t.Fatalf("clipbox VisibleRect = %+v, want 60x50", clipInfo.VisibleRect)
	}

	innerInfo, err := hc.Inspect("inner")
	if err != nil {
		t.Fatalf("Inspect(inner) err = %v", err)
	}
	if innerInfo.VisibleRect.Width != 52 || innerInfo.VisibleRect.Height != 42 {
		t.Fatalf("inner VisibleRect = %+v, want 52x42", innerInfo.VisibleRect)
	}
	if !approxF32(innerInfo.Style.EffectiveOpacity, 0.2, 1e-4) {
		t.Fatalf("EffectiveOpacity = %v, want 0.2", innerInfo.Style.EffectiveOpacity)
	}

	// Static semantic node keeps cold == nil yet resolves local DarkTheme surface.
	darkID, err := hc.win.pipeline.tree.lookupByID("dark-static")
	if err != nil {
		t.Fatalf("lookup dark-static err = %v", err)
	}
	darkNode := hc.win.pipeline.tree.arena.resolve(darkID)
	if darkNode.cold == nil || darkNode.cold.theme == nil {
		t.Fatal("expected WithTheme override on dark-static node")
	}
	darkInfo, err := hc.Inspect("dark-static")
	if err != nil {
		t.Fatalf("Inspect(dark-static) err = %v", err)
	}
	wantDark := toBridgeColor(ColorSurface.Resolve(DarkTheme()))
	if darkInfo.Style.Background != wantDark {
		t.Fatalf("dark-static bg = %+v, want %+v", darkInfo.Style.Background, wantDark)
	}

	// Also verify pure child of WithTheme stays cold == nil while still inspecting DarkTheme.
	hcDark := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: WithTheme(DarkTheme(), Div(
			Div().Style(NewStyle().Width(10).Height(10).Background(ColorSurface).Build()),
		)),
	})
	defer hcDark.Close()
	childNode := hcDark.win.pipeline.tree.rootNode().children[0]
	if childNode.cold != nil {
		t.Fatal("child semantic Div under WithTheme must remain cold == nil")
	}
	childPath := hcDark.win.pipeline.tree.ids.pathOf(childNode.id)
	childInfo, err := hcDark.InspectPath(childPath)
	if err != nil {
		t.Fatalf("InspectPath(child) err = %v", err)
	}
	if childInfo.Style.Background != wantDark {
		t.Fatalf("cold==nil child bg = %+v, want %+v", childInfo.Style.Background, wantDark)
	}

	rtlBorderInfo, err := hc.Inspect("rtl-border")
	if err != nil {
		t.Fatalf("Inspect(rtl-border) err = %v", err)
	}
	if rtlBorderInfo.Style.BorderWidths != ([4]float32{0, 5, 0, 2}) {
		t.Fatalf("RTL BorderWidths = %v, want [0 5 0 2]", rtlBorderInfo.Style.BorderWidths)
	}

	// Transparent host inspects visual child's role and text metrics in logical pixels.
	hcScale := newTestHeadless(t, corebridge.HeadlessConfig{
		Scale: 2,
		Root: WithID("host-wrap", Func(func(*Cx) Element {
			return Text("scaled").Style(NewStyle().FontSize(14).LineHeight(1.5).Build())
		})),
	})
	defer hcScale.Close()
	hostInfo, err := hcScale.Inspect("host-wrap")
	if err != nil {
		t.Fatalf("Inspect(host-wrap) err = %v", err)
	}
	if hostInfo.Role != string(RoleText) || hostInfo.Text == nil || hostInfo.Text.Content != "scaled" {
		t.Fatalf("transparent host inspect = %+v", hostInfo)
	}
	if !approxF32(hostInfo.Text.LineHeight, 21, 0.5) {
		t.Fatalf("scaled logical LineHeight = %v, want ~21", hostInfo.Text.LineHeight)
	}

	// Explicit para != nil uses para.LineHeight / lastScale rather than fontSize * lineHeight fallback.
	fromPara := buildInspectText(&textCold{
		content:    "x",
		para:       &text.Paragraph{LineHeight: 48},
		lastScale:  2,
		fontSize:   14,
		lineHeight: 1.5,
	}, textLayoutEnvSig{effectiveTextScale: 1})
	if !approxF32(fromPara.LineHeight, 24, 1e-4) {
		t.Fatalf("para LineHeight = %v, want 24 (48/2)", fromPara.LineHeight)
	}

	// Fallback LineHeight when para == nil.
	fb := buildInspectText(&textCold{content: "x", fontSize: 16, lineHeight: 1.5}, textLayoutEnvSig{effectiveTextScale: 1})
	if !approxF32(fb.LineHeight, 24, 1e-4) {
		t.Fatalf("fallback LineHeight = %v, want 24", fb.LineHeight)
	}
	if z := buildInspectText(&textCold{content: "x"}, textLayoutEnvSig{effectiveTextScale: 1}); z.LineHeight != 0 {
		t.Fatalf("zero LineHeight = %v, want 0", z.LineHeight)
	}

	// 2. Same-scope duplicate IDs error once (not doubled in nodeErrors) and clear when hidden by pure Phase 2 style.
	dupRef := NewRef()
	hideStyle := NewStyle().Hover(NewStyle().Hidden(true).Build()).Build()
	dupHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			Div().ID("dup"),
			Div().ID("dup").Ref(dupRef).Style(hideStyle),
			Div().ID("secret").Style(NewStyle().Hidden(true).Build()),
		),
	})
	defer dupHC.Close()
	if errs := dupHC.Errors(); len(errs) != 1 {
		t.Fatalf("duplicate Errors() = %v, want len 1", errs)
	}
	if len(dupHC.win.pipeline.tree.nodeErrors) != 0 {
		t.Fatalf("duplicate errors leaked into nodeErrors: %v", dupHC.win.pipeline.tree.nodeErrors)
	}
	if _, err := dupHC.Inspect("dup"); err == nil || !strings.Contains(err.Error(), "InspectPath") {
		t.Fatalf("ambiguous Inspect(dup) err = %v, want InspectPath hint", err)
	}
	if _, err := dupHC.Inspect("secret"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("hidden node Inspect(secret) err = %v, want not found", err)
	}
	dupNode := dupHC.win.pipeline.tree.arena.resolve(dupRef.NodeID())
	dupNode.flags |= flagHasHover
	dupHC.win.pipeline.tree.markDirty(dupNode, dirtyStyle)
	dupHC.Frame()
	if errs := dupHC.Errors(); len(errs) != 0 {
		t.Fatalf("Errors() after pure-style hiding duplicate = %v, want empty", errs)
	}
	if _, err := dupHC.Inspect("dup"); err != nil {
		t.Fatalf("Inspect(dup) after hiding duplicate err = %v", err)
	}

	// 3. Cross-scope same bare ID has empty Errors() while Inspect("btn") reports ambiguity.
	crossHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			Each([]string{"r1", "r2"}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
				return Text(s).ID("btn")
			}),
		),
	})
	defer crossHC.Close()
	if errs := crossHC.Errors(); len(errs) != 0 {
		t.Fatalf("cross-scope Errors() = %v, want empty", errs)
	}
	if _, err := crossHC.Inspect("btn"); err == nil || !strings.Contains(err.Error(), "InspectPath") {
		t.Fatalf("cross-scope Inspect(btn) err = %v, want InspectPath hint", err)
	}
	if _, err := crossHC.InspectPath("r1/btn"); err != nil {
		t.Fatalf("InspectPath(r1/btn) err = %v", err)
	}
	if _, err := crossHC.InspectPath("r2/btn"); err != nil {
		t.Fatalf("InspectPath(r2/btn) err = %v", err)
	}

	// 4. AllowDuplicateIDs supports disambiguation, dodging literal a#2, and bare IDs with '/'.
	allowHC := newTestHeadless(t, corebridge.HeadlessConfig{
		AllowDuplicateIDs: true,
		Root: Column(
			Div().ID("a"),
			Div().ID("a"),
			Div().ID("a#2"),
			Div().ID("x/y"),
			Div().ID("x/y"),
		),
	})
	defer allowHC.Close()
	if errs := allowHC.Errors(); len(errs) != 0 {
		t.Fatalf("AllowDuplicateIDs Errors() = %v, want empty", errs)
	}
	a1, err := allowHC.Inspect("a")
	if err != nil || a1.ExplicitID != "a" {
		t.Fatalf("Inspect(a) = %+v err=%v", a1, err)
	}
	a2, err := allowHC.Inspect("a#2")
	if err != nil || a2.ExplicitID != "a#2" || a2.Path != "a#2" || a2.NodeID == a1.NodeID {
		t.Fatalf("Inspect(a#2) = %+v err=%v", a2, err)
	}
	a3, err := allowHC.Inspect("a#3")
	if err != nil || a3.ExplicitID != "a#3" || a3.NodeID == a2.NodeID {
		t.Fatalf("Inspect(a#3) = %+v err=%v", a3, err)
	}
	xy2, err := allowHC.Inspect("x/y#2")
	if err != nil || xy2.ExplicitID != "x/y#2" || xy2.Path != "x%2Fy#2" {
		t.Fatalf("Inspect(x/y#2) = %+v err=%v", xy2, err)
	}
	if _, err := allowHC.Inspect(""); err == nil {
		t.Fatal("Inspect empty id must fail")
	}
	if _, err := allowHC.InspectPath(""); err == nil {
		t.Fatal("InspectPath empty path must fail")
	}
	if _, err := allowHC.Inspect("missing"); err == nil {
		t.Fatal("Inspect missing id must fail")
	}
	if _, err := allowHC.InspectPath("missing"); err == nil {
		t.Fatal("InspectPath missing path must fail")
	}
	// Dirty ids index triggers lazy rebuild inside Errors, Inspect, and InspectPath.
	allowHC.win.pipeline.tree.ids.dirty = true
	if errs := allowHC.Errors(); len(errs) != 0 {
		t.Fatalf("lazy Errors() rebuild = %v, want empty", errs)
	}
	allowHC.win.pipeline.tree.ids.dirty = true
	if _, err := allowHC.Inspect("a"); err != nil {
		t.Fatalf("lazy Inspect(a) rebuild err = %v", err)
	}
	allowHC.win.pipeline.tree.ids.dirty = true
	if _, err := allowHC.InspectPath("a"); err != nil {
		t.Fatalf("lazy InspectPath(a) rebuild err = %v", err)
	}

	// Dynamic resolved style (hover/border) + explicit enum mapper table checks.
	dynBg := RGB(0x224466)
	dynBorder := RGB(0xaa5500)
	dynStyleHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Div().ID("dyn").Style(NewStyle().Width(20).Height(20).
			Background(dynBg).
			BorderWidth(1).
			BorderColor(dynBorder).
			Hover(NewStyle().Opacity(0.8).Build()).
			Build()),
	})
	defer dynStyleHC.Close()
	dynInfo, err := dynStyleHC.Inspect("dyn")
	if err != nil {
		t.Fatalf("Inspect(dyn) err = %v", err)
	}
	if dynInfo.Style.Background != toBridgeColor(dynBg.Resolve(LightTheme())) ||
		dynInfo.Style.BorderColor != toBridgeColor(dynBorder.Resolve(LightTheme())) {
		t.Fatalf("resolved dynamic style colors mismatch: %+v", dynInfo.Style)
	}
	if mapBridgeOverflow(overflowScroll) != corebridge.OverflowScroll || mapBridgeOverflow(overflowMode(99)) != corebridge.OverflowVisible {
		t.Fatal("mapBridgeOverflow mismatch")
	}
	if mapBridgeDirection(dirColumn) != corebridge.DirectionColumn ||
		mapBridgeDirection(dirRowReverse) != corebridge.DirectionRowReverse ||
		mapBridgeDirection(dirColumnReverse) != corebridge.DirectionColumnReverse ||
		mapBridgeDirection(dirGrid) != corebridge.DirectionGrid ||
		mapBridgeDirection(flexDirection(99)) != corebridge.DirectionRow {
		t.Fatal("mapBridgeDirection mismatch")
	}
	if mapBridgeElevation(ElevationNone) != 0 ||
		mapBridgeElevation(ElevationRaised) != 1 ||
		mapBridgeElevation(ElevationModal) != 3 ||
		mapBridgeElevation(Elevation(99)) != 0 {
		t.Fatal("mapBridgeElevation mismatch")
	}
	if mapBridgeCursor(CursorDefault) != 0 ||
		mapBridgeCursor(CursorText) != 2 ||
		mapBridgeCursor(CursorResizeEW) != 3 ||
		mapBridgeCursor(CursorResizeNS) != 4 ||
		mapBridgeCursor(CursorGrab) != 5 ||
		mapBridgeCursor(CursorGrabbing) != 6 ||
		mapBridgeCursor(Cursor(99)) != 0 {
		t.Fatal("mapBridgeCursor mismatch")
	}
	if mapConfigDirection(corebridge.LayoutDirectionLeftToRight) != LayoutDirectionLeftToRight ||
		mapConfigDirection(corebridge.LayoutDirectionRightToLeft) != LayoutDirectionRightToLeft ||
		mapConfigDirection(corebridge.LayoutDirectionAutomatic) != LayoutDirectionAutomatic ||
		mapConfigDirection(99) != LayoutDirectionAutomatic {
		t.Fatal("mapConfigDirection mismatch")
	}

	// 5. After Close, Inspect/InspectPath return closed error and Errors() preserves snapshot idempotently.
	allowHC.Close()
	if _, err := allowHC.Inspect("a"); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("closed Inspect err = %v, want errHeadlessClosed", err)
	}
	if _, err := allowHC.InspectPath("a"); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("closed InspectPath err = %v, want errHeadlessClosed", err)
	}
	errHC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(Div().ID("dup"), Div().ID("dup")),
	})
	if got := errHC.Errors(); len(got) != 1 {
		t.Fatalf("open duplicate Errors() = %v, want len 1", got)
	}
	errHC.Close()
	e1 := errHC.Errors()
	e2 := errHC.Errors()
	if len(e1) != 1 || len(e2) != 1 || e1[0].Error() != e2[0].Error() {
		t.Fatalf("closed duplicate Errors() snapshot mismatch: %v vs %v", e1, e2)
	}
}

func TestVerifyIncrementalTransitionContract(t *testing.T) {
	t.Run("default empty env", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		hc := newTestHeadless(t, corebridge.HeadlessConfig{Root: Div().ID("r")})
		defer hc.Close()
		if hc.win.pipeline.verifyIncremental {
			t.Fatal("expected verifyIncremental == false when env is empty")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental() = %v, want nil on settled frame", err)
		}
	})

	t.Run("inherit env 1 and explicit false override", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "1")
		count := NewState(0)
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Text(fmt.Sprintf("%d", count.Get(cx))).ID("r")
			}),
		})
		defer hc.Close()
		if !hc.win.pipeline.verifyIncremental {
			t.Fatal("expected verifyIncremental == true when env is 1")
		}
		hc.Frame()
		hc.Run(func(any) {})
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("Errors() with verifyIncremental=true: %v", errs)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental() = %v, want nil", err)
		}
		count.Set(1)
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("dirty VerifyIncremental() = %v, want errVerifyIncrementalPendingWork", err)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("settled VerifyIncremental() = %v, want nil", err)
		}

		var inBatchErr error
		hc.app.Batch(func() {
			inBatchErr = hc.VerifyIncremental()
		})
		if !errors.Is(inBatchErr, errVerifyIncrementalPendingWork) {
			t.Fatalf("in-batch VerifyIncremental() = %v, want errVerifyIncrementalPendingWork", inBatchErr)
		}

		var inExtPostErr error
		bridge := corebridge.AppBridge(hc.app)
		bridge.Post(func() {
			inExtPostErr = hc.VerifyIncremental()
		})
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("pending extPost VerifyIncremental() = %v, want errVerifyIncrementalPendingWork", err)
		}
		hc.Frame()
		if !errors.Is(inExtPostErr, errVerifyIncrementalPendingWork) {
			t.Fatalf("in-extPost VerifyIncremental() = %v, want errVerifyIncrementalPendingWork", inExtPostErr)
		}

		hcOverride := newTestHeadless(t, corebridge.HeadlessConfig{
			Root:                 Div().ID("r"),
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hcOverride.Close()
		if hcOverride.win.pipeline.verifyIncremental {
			t.Fatal("explicit VerifyIncremental=false must override env")
		}
		hcOverride.Close()
		if err := hcOverride.VerifyIncremental(); !errors.Is(err, errHeadlessClosed) {
			t.Fatalf("closed VerifyIncremental() = %v, want errHeadlessClosed", err)
		}
	})
}

func TestHeadlessConfigValidation(t *testing.T) {
	t.Parallel()

	closedApp := NewApp()
	closedApp.closeApp()
	expectPanicMsg(t, "closed", func() {
		corebridge.NewHeadless(corebridge.HeadlessConfig{App: closedApp})
	})
	expectPanicMsg(t, "HeadlessConfig.App", func() {
		corebridge.NewHeadless(corebridge.HeadlessConfig{App: "bad"})
	})
	expectPanicMsg(t, "HeadlessConfig.Root", func() {
		corebridge.NewHeadless(corebridge.HeadlessConfig{Root: "bad"})
	})

	// OnWindowAdded panic still closes and cleans fonts and app.windows.
	addApp := NewApp()
	var addedWin *Window
	addHook := &testAgentHook{
		onAdded: func(w any) {
			if aw, ok := w.(agentWindowHandle); ok {
				addedWin = aw.win
			}
			panic("on-window-added-boom")
		},
	}
	_, _ = corebridge.AppBridge(addApp).AttachAgentHook(addHook)
	expectPanicMsg(t, "on-window-added-boom", func() {
		corebridge.NewHeadless(corebridge.HeadlessConfig{App: addApp, Root: Div()})
	})
	if addedWin == nil || addedWin.pipeline.fonts != nil {
		t.Fatalf("OnWindowAdded panic leaked window pipeline fonts: win=%v", addedWin)
	}
	if len(addApp.windows) != 0 {
		t.Fatalf("OnWindowAdded panic leaked app.windows: %d", len(addApp.windows))
	}
	addApp.closeApp()
	if addApp.fonts.sys != nil {
		t.Fatal("addApp.fonts.sys must be nil after closeApp")
	}
}

func TestAppCloseConcurrentDuringCanvasPaintNoRace(t *testing.T) {
	t.Parallel()

	img := NewImageBuffer(makeTestRGBA(8, 8, 33))
	app := NewApp()
	inPaint := make(chan struct{})
	resumePaint := make(chan struct{})
	firstPaint := true
	sig := NewState(0)

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  120,
		Height: 120,
		Root: Canvas(func(p *Painter) {
			_ = sig.Get(p)
			p.DrawImageBuffer(img, Rect{Width: 40, Height: 40})
			p.FillPath(NewPath().MoveTo(2, 2).LineTo(30, 10).LineTo(10, 30).Close(), RGB(0x2266aa))
			if !firstPaint {
				close(inPaint)
				<-resumePaint
			}
		}).Style(NewStyle().Width(100).Height(100).Build()),
	})
	firstPaint = false
	sig.Set(1)

	closeDone := make(chan struct{})
	var directClosePanic any
	var postedClose bool
	go func() {
		defer close(closeDone)
		<-inPaint
		// M1.6a contract: direct cross-thread / mid-paint app.closeApp() panics Fail-Fast
		// without touching the live tree being painted on the UI thread.
		directClosePanic = callRecover(app.closeApp)
		// Legitimate cross-thread shutdown routes via external post queue alongside concurrent ImageBuffer.Update.
		postedClose = app.postExternal(app.closeApp)
		img.Update(makeTestRGBA(8, 8, 99))
		close(resumePaint)
	}()

	hc.Frame()
	<-closeDone

	lpe, ok := directClosePanic.(lifecyclePhaseError)
	if !ok || lpe.op != "App.Close" || (lpe.phase != "non-UI thread" && lpe.phase != phasePaint.String()) {
		t.Fatalf("direct worker closeApp panic = %#v, want lifecyclePhaseError{op:App.Close, phase:non-UI thread|Paint}", directClosePanic)
	}
	if !postedClose {
		t.Fatal("app.postExternal(app.closeApp) rejected on live app")
	}

	// UI thread drains external posts, executing queued app.closeApp() synchronously
	// to close hc, release Canvas subscriptions, and mark the App closed.
	app.drainExternalPosts()
	if app.isAlive() || !hc.win.closed {
		t.Fatalf("post-drain closeApp state: alive=%v winClosed=%v, want false/true", app.isAlive(), hc.win.closed)
	}
	if got := img.subCount(); got != 0 {
		t.Fatalf("img.subCount() after drained closeApp = %d, want 0", got)
	}
	// Further ImageBuffer.Update after shutdown remains race-free and never re-subscribes.
	img.Update(makeTestRGBA(8, 8, 100))
	if got := img.subCount(); got != 0 {
		t.Fatalf("img.subCount() after post-close Update = %d, want 0", got)
	}
	// Idempotent hc.Close() after closeApp().
	hc.Close()
}

func TestAppCloseFallbackClosesCanvasResources(t *testing.T) {
	t.Parallel()

	app := NewApp()
	imgNoCloseSelf := NewImageBuffer(makeTestRGBA(8, 8, 41))
	imgResidual := NewImageBuffer(makeTestRGBA(8, 8, 42))

	makeCanvasRoot := func(img *ImageBuffer) Element {
		return Canvas(func(p *Painter) {
			p.DrawImageBuffer(img, Rect{Width: 40, Height: 40})
			p.FillPath(NewPath().MoveTo(2, 2).LineTo(24, 8).LineTo(8, 24).Close(), RGB(0x336699))
		}).Style(NewStyle().Width(80).Height(80).Build())
	}

	hc1 := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  100,
		Height: 100,
		Root:   makeCanvasRoot(imgNoCloseSelf),
	})
	hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  100,
		Height: 100,
		Root:   makeCanvasRoot(imgResidual),
	})
	if imgNoCloseSelf.subCount() != 1 || imgResidual.subCount() != 1 {
		t.Fatalf("initial subCounts = (%d, %d), want (1, 1)", imgNoCloseSelf.subCount(), imgResidual.subCount())
	}

	// Simulate two non-headless/fallback teardown paths:
	// 1. hc1 has no closeSelf callback -> hits closeApp() direct fallback branch.
	// 2. hc2 has a no-op closeSelf -> stays in app.windows until finishCloseApp() cleans it up.
	hc1.win.closeSelf = nil
	hc2.win.closeSelf = func() {}

	app.closeApp()

	if app.isAlive() {
		t.Fatal("app still alive after closeApp()")
	}
	if !hc1.win.closed {
		t.Fatal("hc1.win.closed = false, want true via closeApp fallback")
	}
	if got := imgNoCloseSelf.subCount(); got != 0 {
		t.Fatalf("imgNoCloseSelf.subCount() = %d, want 0", got)
	}
	if hc1.win.pipeline.paths != nil {
		t.Fatal("hc1.win.pipeline.paths != nil after closeApp fallback")
	}
	if got := imgResidual.subCount(); got != 0 {
		t.Fatalf("imgResidual.subCount() = %d, want 0 via finishCloseApp fallback", got)
	}
	if hc2.win.pipeline.paths != nil {
		t.Fatal("hc2.win.pipeline.paths != nil after finishCloseApp fallback")
	}

	if app.fonts.sys != nil {
		t.Fatal("app.fonts.sys must be nil after closeApp()")
	}
	hc2.Close()
}

func waitForExtQueue(t *testing.T, app *App) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.postMu.Lock()
		n := len(app.extPosts.queue)
		app.postMu.Unlock()
		if n >= 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for non-empty extPosts.queue")
}

func expectPanicMsg(t *testing.T, substr string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic containing %q, got none", substr)
		}
		msg := ""
		switch v := r.(type) {
		case string:
			msg = v
		case error:
			msg = v.Error()
		default:
			t.Fatalf("unexpected panic type %T (%v), want containing %q", r, r, substr)
		}
		if !strings.Contains(msg, substr) {
			t.Fatalf("panic %q does not contain %q", msg, substr)
		}
	}()
	fn()
}
