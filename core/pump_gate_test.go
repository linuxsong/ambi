package core

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type pumpGateBarrierPlatform struct {
	*fakeRealPlatform
	onPost func(fn func())
}

func (p *pumpGateBarrierPlatform) Post(fn func()) {
	if p.onPost != nil {
		p.onPost(fn)
		return
	}
	p.fakeRealPlatform.Post(fn)
}

func (p *pumpGateBarrierPlatform) StartExternalDrag(
	_ context.Context,
	_ platform.Window,
	_ platform.ClipboardData,
	_ platform.DragOperation,
	done func(platform.DragOperation),
) error {
	go func() {
		done(platform.DragCopy)
		// Duplicate completion callback from off-UI goroutine must also avoid real onNeedsFrame.
		done(platform.DragNone)
	}()
	return nil
}

// TestPumpGateDeterministicBarriers verifies all four deterministic pumpGate
// interleavings required by P0-1/2/3/4 and P2-2 without timing sleeps.
func TestPumpGateDeterministicBarriers(t *testing.T) {
	t.Run("ProducerAtBoundaryMeetsClosePumpGateAndAwaitQuiescent", func(t *testing.T) {
		base := newFakeRealPlatform()
		enteredPost := make(chan struct{})
		releasePost := make(chan struct{})
		var postCalls atomic.Int32
		plat := &pumpGateBarrierPlatform{
			fakeRealPlatform: base,
			onPost: func(fn func()) {
				n := postCalls.Add(1)
				if n == 1 {
					close(enteredPost)
					<-releasePost
				}
				base.Post(fn)
			},
		}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			h := a.host.Load()
			prodDone := make(chan bool, 1)
			go func() {
				prodDone <- a.Post(func() {})
			}()
			<-enteredPost

			// Non-blocking closePumpGate while producer holds pumpInFlight == 1.
			h.closePumpGate()

			// Any producer arriving after closePumpGate must fail immediately with 0 plat.Post calls.
			if a.Post(func() {}) {
				t.Fatal("App.Post succeeded after closePumpGate")
			}
			if got := postCalls.Load(); got != 1 {
				t.Fatalf("postCalls after closed gate = %d, want 1", got)
			}

			// awaitPumpQuiescent MUST stay blocked until the in-flight producer exits plat.Post.
			quiescentDone := make(chan struct{})
			go func() {
				h.awaitPumpQuiescent()
				close(quiescentDone)
			}()
			select {
			case <-quiescentDone:
				t.Fatal("awaitPumpQuiescent returned while plat.Post was still in-flight")
			case <-time.After(15 * time.Millisecond):
			}

			close(releasePost)
			if ok := <-prodDone; !ok {
				t.Fatal("pre-close producer Post returned false")
			}
			select {
			case <-quiescentDone:
			case <-time.After(2 * time.Second):
				t.Fatal("awaitPumpQuiescent did not unblock after in-flight plat.Post exited")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("SyncPlatformPostTerminateDefersToSafepointZeroDeadlock", func(t *testing.T) {
		base := newFakeRealPlatform()
		plat := &pumpGateBarrierPlatform{
			fakeRealPlatform: base,
			onPost: func(fn func()) {
				// Synchronous inline execution: dispatchPumpWake holds pumpInFlight == 1
				// on the current stack while drainUIPump runs with pumpDraining == true.
				fn()
			},
		}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var termPhase hostStopPhase
		var closedDuringCallback bool
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 180, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			ok := a.Post(func() {
				base.appHandler.Terminate()
				termPhase = a.host.Load().stopPhaseValue()
				closedDuringCallback = w.Closed()
			})
			if !ok {
				t.Fatal("App.Post rejected before Terminate")
			}
			// Top-level shutdown hook must cleanly finish shutdownSync + awaitPumpQuiescent.
			base.invokeShutdownHook()
			if !w.Closed() || a.host.Load().stopPhaseValue() != hostStopped {
				t.Fatalf("after shutdownHook: closed=%v phase=%v, want true/hostStopped",
					w.Closed(), a.host.Load().stopPhaseValue())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if termPhase != hostTerminateDeferred || closedDuringCallback {
			t.Fatalf("sync plat.Post Terminate did not defer cleanly: phase=%v closedDuring=%v, want hostTerminateDeferred/false",
				termPhase, closedDuringCallback)
		}
	})

	t.Run("TrampolineExitBarrierProducerZeroLostWakeup", func(t *testing.T) {
		base := newFakeRealPlatform()
		var postCalls atomic.Int32
		plat := &pumpGateBarrierPlatform{
			fakeRealPlatform: base,
			onPost: func(fn func()) {
				postCalls.Add(1)
				base.Post(fn)
			},
		}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var task1Ran, task2Ran atomic.Int32

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			h := a.host.Load()
			// Drain pass 1 parks right before shouldContinueDrainUIPump().
			atExitBarrier := make(chan struct{})
			resumeConsumer := make(chan struct{})
			var barrierOnce sync.Once
			h.testAfterDrainPass = func() {
				barrierOnce.Do(func() {
					close(atExitBarrier)
					<-resumeConsumer
				})
			}

			postCalls.Store(0)
			if !a.Post(func() { task1Ran.Add(1) }) {
				t.Fatal("Post(task1) failed")
			}
			if got := postCalls.Load(); got != 1 {
				t.Fatalf("postCalls after task1 = %d, want 1", got)
			}

			// Start producer goroutine that waits for consumer to reach the exit barrier,
			// then enqueues task2 while pumpDraining is still true.
			prodDone := make(chan bool, 1)
			go func() {
				<-atExitBarrier
				ok := a.Post(func() { task2Ran.Add(1) })
				prodDone <- ok
				close(resumeConsumer)
			}()

			// Run the single scheduled drainUIPump callback; trampoline must loop
			// in-place and execute task2 without issuing a second plat.Post.
			base.drainPosts()
			if ok := <-prodDone; !ok {
				t.Fatal("Post(task2) at exit barrier returned false")
			}
			h.testAfterDrainPass = nil

			if task1Ran.Load() != 1 || task2Ran.Load() != 1 {
				t.Fatalf("lost wakeup: task1=%d task2=%d, want 1/1", task1Ran.Load(), task2Ran.Load())
			}
			if got := postCalls.Load(); got != 1 {
				t.Fatalf("expected trampoline loop with 1 plat.Post, got %d", got)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("PlatformPostPanicBeforeAndInsideCallbackZeroLeakAndNoWedge", func(t *testing.T) {
		// 1. plat.Post panics BEFORE invoking callback once, succeeds on retry:
		//    pumpInFlight == 0, activeWakeToken == 0, task1 executes via retry.
		base := newFakeRealPlatform()
		var attempts atomic.Int32
		var failLimit atomic.Int32
		failLimit.Store(1)
		plat := &pumpGateBarrierPlatform{
			fakeRealPlatform: base,
			onPost: func(fn func()) {
				n := attempts.Add(1)
				if n <= failLimit.Load() {
					panic("post-before-callback-boom")
				}
				base.Post(fn)
			},
		}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			h := a.host.Load()
			var task1Ran, task2Ran, task3Ran int
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				a.Post(func() { task1Ran++ })
			}()
			if gotPanic != "post-before-callback-boom" {
				t.Fatalf("recovered = %#v, want post-before-callback-boom", gotPanic)
			}
			base.drainPosts()
			if task1Ran != 1 {
				t.Fatalf("retry did not deliver task1: %d, want 1", task1Ran)
			}
			h.pumpMu.Lock()
			inFlight1, tok1 := h.pumpInFlight, h.activeWakeToken
			h.pumpMu.Unlock()
			if inFlight1 != 0 || tok1 != 0 {
				t.Fatalf("leaked pump state after single panic: inFlight=%d tok=%d", inFlight1, tok1)
			}

			// 2. Two consecutive panics (initial + single retry): bounded to <= 1 retry,
			//    token is returned so subsequent Post after platform recovery is NOT wedged.
			attempts.Store(0)
			failLimit.Store(2)
			func() {
				defer func() { _ = recover() }()
				a.Post(func() { task2Ran++ })
			}()
			if got := attempts.Load(); got != 2 {
				t.Fatalf("retry not bounded to 1: attempts=%d, want 2", got)
			}
			h.pumpMu.Lock()
			inFlight2, tok2 := h.pumpInFlight, h.activeWakeToken
			h.pumpMu.Unlock()
			if inFlight2 != 0 || tok2 != 0 {
				t.Fatalf("leaked pump state after double panic: inFlight=%d tok=%d", inFlight2, tok2)
			}
			// Platform recovers: posting task3 must schedule and drain both task2 and task3.
			if !a.Post(func() { task3Ran++ }) {
				t.Fatal("Post(task3) failed after recovery")
			}
			base.drainPosts()
			if task2Ran != 1 || task3Ran != 1 {
				t.Fatalf("pump wedged after panic recovery: task2=%d task3=%d, want 1/1", task2Ran, task3Ran)
			}

			// 3. Panic INSIDE drainUIPump callback: recoverPumpAfterPanic resets
			//    pumpDraining/activeWakeToken and reschedules remaining queued work.
			var taskAfterPanic int
			// Enqueue two tasks before draining synchronously.
			plat.onPost = func(fn func()) {
				base.Post(fn)
			}
			a.Post(func() { panic("callback-inside-pump-boom") })
			a.Post(func() { taskAfterPanic++ })
			var cbPanic any
			func() {
				defer func() { cbPanic = recover() }()
				base.drainPosts()
			}()
			if cbPanic != "callback-inside-pump-boom" {
				t.Fatalf("cbPanic = %#v, want callback-inside-pump-boom", cbPanic)
			}
			// Rescheduled pass must drain taskAfterPanic cleanly.
			base.drainPosts()
			if taskAfterPanic != 1 {
				t.Fatalf("taskAfterPanic = %d, want 1", taskAfterPanic)
			}
			h.pumpMu.Lock()
			inFlight3, tok3, draining3 := h.pumpInFlight, h.activeWakeToken, h.pumpDraining
			h.pumpMu.Unlock()
			if inFlight3 != 0 || tok3 != 0 || draining3 {
				t.Fatalf("leaked state after callback panic: inFlight=%d tok=%d draining=%v",
					inFlight3, tok3, draining3)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

// TestTrueEngineeringFixesCommit1 covers the three runtime engineering fixes:
//  1. Off-UI wakeHeadlessNeedsFrame routing + realWindowHost.onNeedsFrame UI-thread guard (-race).
//  2. endTx / finishFrameTx panic unwind suppresses RequestFrame and clears needsDeferredWake.
//  3. runFrameBody clears needsDeferredWake after drainAppWork for single-frame settle.
func TestTrueEngineeringFixesCommit1(t *testing.T) {
	t.Run("WakeHeadlessNeedsFrameOffUINoRaceAndRealOnNeedsFrameUIThreadCheck", func(t *testing.T) {
		base := newFakeRealPlatform()
		plat := &pumpGateBarrierPlatform{fakeRealPlatform: base}
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		base.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: base, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		app := NewApp()
		var dragEnded atomic.Int32
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			root := Div().Style(NewStyle().Width(200).Height(120).Build()).
				ExternalDraggable(
					func(*Cx) (DataPackage, DropOperation) {
						return TextPackage("drag-payload"), DropCopy
					},
					func(*Cx, DropOperation) {
						dragEnded.Add(1)
					},
				)
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, root)
			if werr != nil {
				return werr
			}
			fw.h.FocusChanged(true)
			fw.h.Frame(platform.FrameInfo{})

			// 1. Off-UI context cancellation triggers activeFilePanel.wakeWindows().
			ctx, cancel := context.WithCancel(context.Background())
			a.OpenFiles(ctx, OpenFileOptions{Parent: w}, func([]FileHandle, error) {})
			var wg sync.WaitGroup
			wg.Go(func() {
				cancel()
			})
			wg.Wait()
			base.drainPosts()
			// Complete the native dialog so panel unblocks input.
			if len(a.filePanels) > 0 {
				a.abortFilePanelSilently(a.filePanels[0])
			}

			// 2. Trigger external drag whose done callback fires twice from a background goroutine.
			fw.h.Pointer(platform.PointerEvent{
				Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
				Button: platform.PointerButtonPrimary, X: 20, Y: 20,
			})
			fw.h.Pointer(platform.PointerEvent{
				Phase: platform.PointerMove, Type: platform.PointerMouse, Primary: true,
				Buttons: platform.PointerButtonsPrimary, X: 40, Y: 20,
			})
			// Wait until background drag done has queued its external post.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				base.drainPosts()
				if dragEnded.Load() > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if dragEnded.Load() != 1 {
				t.Fatalf("external drag OnEnd calls = %d, want 1", dragEnded.Load())
			}

			// 3. Direct off-UI call to realWindowHost.onNeedsFrame must be caught by checkUIThread
			//    whenever threadGuard is enabled (-race or ambi_dev).
			if unsafe.Sizeof(threadGuard{}) > 0 {
				offUIPanic := make(chan any, 1)
				go func() {
					defer func() { offUIPanic <- recover() }()
					w.host.onNeedsFrame()
				}()
				want := lifecyclePhaseError{op: "realWindowHost.onNeedsFrame", phase: "non-UI thread"}
				if pv := <-offUIPanic; pv != want {
					t.Fatalf("off-UI realWindowHost.onNeedsFrame panic = %#v, want %#v", pv, want)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("EndTxAndFinishFrameTxPanicUnwindSuppressesRequestFrame", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		app := NewApp()
		count := NewState(0)
		panicOnActive := true
		panicInBuild := false
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{
				Width:  200,
				Height: 120,
				OnActiveChange: func(*Cx, bool) {
					if !panicOnActive {
						return
					}
					// Dirty state inside runTx sets needsDeferredWake = true before panicking.
					count.Set(count.Peek() + 1)
					panic("focus-tx-boom")
				},
			}, Func(func(cx *Cx) Element {
				_ = count.Get(cx)
				if panicInBuild {
					panic("frame-tx-boom")
				}
				return Div()
			}))
			if werr != nil {
				return werr
			}
			// Initial frame settles cleanly.
			fw.h.Frame(platform.FrameInfo{})

			// 1. endTx panic unwind: RequestFrame increment MUST be 0, needsDeferredWake cleared.
			reqBefore := fw.requestFrameCnt
			var p1 any
			func() {
				defer func() { p1 = recover() }()
				fw.h.FocusChanged(true)
			}()
			panicOnActive = false
			if p1 != "focus-tx-boom" {
				t.Fatalf("p1 = %#v, want focus-tx-boom", p1)
			}
			if fw.requestFrameCnt != reqBefore || w.host.needsDeferredWake {
				t.Fatalf("endTx panic leaked RequestFrame: before=%d after=%d deferred=%v",
					reqBefore, fw.requestFrameCnt, w.host.needsDeferredWake)
			}

			// 2. finishFrameTx panic unwind during Build: RequestFrame increment MUST be 0, needsDeferredWake cleared.
			panicInBuild = true
			reqBefore = fw.requestFrameCnt
			a.Post(func() { count.Set(count.Peek() + 1) })
			var p2 any
			func() {
				defer func() { p2 = recover() }()
				fw.h.Frame(platform.FrameInfo{})
			}()
			if p2 != "frame-tx-boom" {
				t.Fatalf("p2 = %#v, want frame-tx-boom", p2)
			}
			if fw.requestFrameCnt != reqBefore || w.host.needsDeferredWake {
				t.Fatalf("finishFrameTx panic leaked RequestFrame: before=%d after=%d deferred=%v",
					reqBefore, fw.requestFrameCnt, w.host.needsDeferredWake)
			}
			panicInBuild = false

			// 3. P1-8: finishFrameTx panic unwind directly inside drainAppWork AFTER mutating
			//    subscribed count (leaving needsDeferredWake == true when entering finishFrameTx(false)).
			reqBefore = fw.requestFrameCnt
			a.Post(func() {
				count.Set(count.Peek() + 1)
				if !w.host.needsDeferredWake {
					t.Error("expected subscribed count.Set during drainAppWork to set needsDeferredWake=true")
				}
				panic("drain-in-frame-boom")
			})
			var p3 any
			func() {
				defer func() { p3 = recover() }()
				fw.h.Frame(platform.FrameInfo{})
			}()
			if p3 != "drain-in-frame-boom" {
				t.Fatalf("p3 = %#v, want drain-in-frame-boom", p3)
			}
			if fw.requestFrameCnt != reqBefore || w.host.needsDeferredWake {
				t.Fatalf("finishFrameTx drainAppWork panic leaked RequestFrame/deferredWake: before=%d after=%d deferred=%v",
					reqBefore, fw.requestFrameCnt, w.host.needsDeferredWake)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("RunFrameBodyClearsNeedsDeferredWakeAfterDrainAppWorkSingleFrame", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		app := NewApp()
		count := NewState(0)
		var lastBuilt int
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				lastBuilt = count.Get(cx)
				return Div()
			}))
			if werr != nil {
				return werr
			}
			// P1-8: Run initial frame FIRST so Func subscribes to count (lastBuilt == 0).
			fw.h.Frame(platform.FrameInfo{})
			if lastBuilt != 0 {
				t.Fatalf("initial lastBuilt = %d, want 0", lastBuilt)
			}

			// Enqueue a mutation on subscribed count; drainAppWork inside runFrameBody sets
			// needsDeferredWake = true during txDepth == 1, which runFrameBody MUST clear before p.runFrame().
			var sawDeferredWakeInDrain bool
			a.Post(func() {
				count.Set(42)
				sawDeferredWakeInDrain = w.host.needsDeferredWake
			})
			reqBefore := fw.requestFrameCnt
			fw.h.Frame(platform.FrameInfo{})
			if !sawDeferredWakeInDrain {
				t.Fatal("expected subscribed count.Set during drainAppWork to arm needsDeferredWake")
			}
			if lastBuilt != 42 {
				t.Fatalf("lastBuilt = %d, want 42", lastBuilt)
			}
			if fw.requestFrameCnt != reqBefore {
				t.Fatalf("redundant extra RequestFrame after drainAppWork mutation: before=%d after=%d",
					reqBefore, fw.requestFrameCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}
