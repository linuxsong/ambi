package ui

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
)

func TestOnNextFrameGuardsAndZeroValue(t *testing.T) {
	var nilHandle *Handle
	c1 := nilHandle.OnNextFrame(func(time.Time) { t.Fatal("nil handle callback ran") })
	c1()
	c1()

	var zeroHandle Handle
	c2 := zeroHandle.OnNextFrame(func(time.Time) { t.Fatal("zero handle callback ran") })
	c2()

	var captured *Handle
	v := newView(func(cx *Cx) Element {
		captured = cx.Handle()
		return Div().ID("root").Size(100)
	})
	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	defer h.Close()

	c3 := captured.OnNextFrame(nil)
	c3()

	// Verify detached appContext handle is a no-op.
	h.do(func() {
		detached := (&Cx{w: h.app.appContext(), view: v}).Handle()
		c4 := detached.OnNextFrame(func(time.Time) { t.Fatal("detached callback ran") })
		c4()
	})

	// Verify zero-value queue remains unallocated and empty Frame() does not allocate.
	h.do(func() {
		w := h.w
		if w.frameCallbacks.entries != nil || w.frameCallbacks.pending != nil ||
			w.frameCallbacks.batchBuf != nil || w.frameCallbacks.pendingBuf != nil {
			t.Errorf("unused frameCallbacks allocated backing slices: entries=%v pending=%v batchBuf=%v pendingBuf=%v",
				w.frameCallbacks.entries != nil, w.frameCallbacks.pending != nil,
				w.frameCallbacks.batchBuf != nil, w.frameCallbacks.pendingBuf != nil)
			return
		}
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		defer func() {
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()
		ph := (*platformHandler)(w)
		if !w.verifyIncremental && !frameMetricsEnabled {
			allocs := testing.AllocsPerRun(50, func() {
				ph.Frame(platform.FrameInfo{})
			})
			if allocs != 0 {
				t.Fatalf("idle Frame() without OnNextFrame allocated %.2f times, want 0", allocs)
			}
		}
	})
	noErrors(t, h)
}

func TestOnNextFrameBatchOrderSharedMonotonicTimeAndClockSync(t *testing.T) {
	var clockVal Animated[float32]
	var canvasClock time.Time
	var canvasWidth float32
	var val Value[float32]
	val.Set(10)

	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		return Div().ID("root").Size(200).Child(
			Canvas(func(p *Painter) {
				if !p.b.w.verifying() {
					canvasClock = p.frameTime()
					canvasWidth = val.Get(p)
					_ = clockVal.Value(p)
				}
				p.FillRect(0, 0, val.Get(p), 10, RGB(0x2563eb))
			}).ID("canvas").Width(100).Height(20),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()

	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		defer func() {
			w.stopOcclusionRetries()
			w.plat, w.surface, w.needsFrame = nil, nil, false
		}()

		var order []int
		var times []time.Time
		hdl.OnNextFrame(func(ft time.Time) {
			order = append(order, 1)
			times = append(times, ft)
			val.Set(42)
		})
		hdl.OnNextFrame(func(ft time.Time) {
			order = append(order, 2)
			times = append(times, ft)
		})
		hdl.OnNextFrame(func(ft time.Time) {
			order = append(order, 3)
			times = append(times, ft)
		})

		target := time.Now().Add(maxFrameLead / 2)
		(*platformHandler)(w).Frame(platform.FrameInfo{
			Target:   target,
			Interval: 16 * time.Millisecond,
		})

		if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
			t.Fatalf("callback order = %v, want [1 2 3]", order)
		}
		if times[0].IsZero() || !times[0].Equal(target) {
			t.Fatalf("frameTime = %v, want %v", times[0], target)
		}
		if !times[1].Equal(times[0]) || !times[2].Equal(times[0]) {
			t.Fatalf("callbacks in same batch saw different frameTimes: %v", times)
		}
		if !canvasClock.Equal(times[0]) {
			t.Fatalf("Painter frameTime = %v, want %v (must match OnNextFrame)", canvasClock, times[0])
		}
		if canvasWidth != 42 {
			t.Fatalf("Canvas did not receive updated Value in same frame: got %v, want 42", canvasWidth)
		}

		// Subsequent tick must stay monotonic even if platform clock / target goes backwards.
		var nextT time.Time
		hdl.OnNextFrame(func(ft time.Time) {
			nextT = ft
		})
		(*platformHandler)(w).Frame(platform.FrameInfo{
			Target:   target.Add(-5 * time.Millisecond),
			Interval: 16 * time.Millisecond,
		})
		if nextT.Before(times[0]) {
			t.Fatalf("frameTime went backwards: %v < %v", nextT, times[0])
		}
	})
	noErrors(t, h)
}

func TestOnNextFrameRenewalCrossTickAndImmediateHeadless(t *testing.T) {
	t.Run("manual clock runs one batch per Advance and defers renewal", func(t *testing.T) {
		var hdl *Handle
		v := newView(func(cx *Cx) Element {
			hdl = cx.Handle()
			return Div().ID("root").Size(100)
		})
		h := NewHeadless(v, HeadlessOptions{ManualClock: true})
		defer h.Close()

		var log []string
		var times []time.Time
		hdl.OnNextFrame(func(ft time.Time) {
			log = append(log, "batch1")
			times = append(times, ft)
			hdl.OnNextFrame(func(ft2 time.Time) {
				log = append(log, "batch2")
				times = append(times, ft2)
			})
		})

		h.Advance(16 * time.Millisecond)
		if len(log) != 1 || log[0] != "batch1" {
			t.Fatalf("after first Advance: log=%v, want [batch1]", log)
		}
		h.Advance(16 * time.Millisecond)
		if len(log) != 2 || log[1] != "batch2" {
			t.Fatalf("after second Advance: log=%v, want [batch1 batch2]", log)
		}
		if !times[1].After(times[0]) {
			t.Fatalf("expected second Advance time > first: %v -> %v", times[0], times[1])
		}
		noErrors(t, h)
	})

	t.Run("instant headless does not auto-dispatch in pump loop", func(t *testing.T) {
		var hdl *Handle
		v := newView(func(cx *Cx) Element {
			hdl = cx.Handle()
			return Div().ID("root").Size(100)
		})
		h := NewHeadless(v, HeadlessOptions{ManualClock: false})
		defer h.Close()

		var calls atomic.Int32
		hdl.OnNextFrame(func(time.Time) {
			calls.Add(1)
		})
		h.Settle()
		h.Run(func(*App) {})
		if got := calls.Load(); got != 0 {
			t.Fatalf("instant headless auto-dispatched OnNextFrame %d times, want 0", got)
		}
		noErrors(t, h)
	})
}

func TestOnNextFrameCancelAndConcurrentSafety(t *testing.T) {
	testexcl.Exclusive(t)

	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		return Div().ID("root").Size(100)
	})
	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	defer h.Close()

	// 1. Cross-goroutine register + immediate cancel before UI flush does not wake platform.
	// Hold the UI pump thread across OnNextFrame + cancelEarly so ordering is deterministic.
	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		w.frameCallbacks.mu.Lock()
		w.frameCallbacks.wakePosted = false
		w.frameCallbacks.mu.Unlock()
	})
	uiHold := make(chan struct{})
	uiRelease := make(chan struct{})
	h.app.post(func() {
		close(uiHold)
		<-uiRelease
	})
	<-uiHold
	var ranBeforeFlush atomic.Bool
	cancelEarly := hdl.OnNextFrame(func(time.Time) { ranBeforeFlush.Store(true) })
	cancelEarly()
	cancelEarly() // idempotent
	close(uiRelease)
	h.Settle()
	h.do(func() {
		probe := h.w.plat.(*occlusionFrameProbe)
		if probe.requests != 0 {
			t.Errorf("canceled cross-goroutine callback woke platform %d times, want 0", probe.requests)
		}
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
		h.w.stopOcclusionRetries()
		h.w.plat, h.w.surface = nil, nil
	})
	if ranBeforeFlush.Load() {
		t.Fatal("canceled callback executed")
	}

	// 2. Earlier callback in batch cancels later callback in the same batch.
	var secondRan bool
	var cancelSecond func()
	hdl.OnNextFrame(func(time.Time) {
		cancelSecond()
	})
	cancelSecond = hdl.OnNextFrame(func(time.Time) {
		secondRan = true
	})
	h.Advance(16 * time.Millisecond)
	if secondRan {
		t.Fatal("later callback ran after earlier callback in same batch canceled it")
	}

	// 3. Concurrent cancel() while callback is already running must return immediately
	// without blocking, and allow the running callback to finish cleanly.
	started := make(chan struct{})
	allowFinish := make(chan struct{})
	finished := make(chan struct{})
	var cancelRunning func()
	cancelRunning = hdl.OnNextFrame(func(time.Time) {
		close(started)
		<-allowFinish
		close(finished)
	})

	advDone := make(chan struct{})
	go func() {
		h.Advance(16 * time.Millisecond)
		close(advDone)
	}()

	<-started
	cancelDone := make(chan time.Duration, 1)
	go func() {
		t0 := time.Now()
		cancelRunning()
		cancelRunning()
		cancelDone <- time.Since(t0)
	}()

	select {
	case d := <-cancelDone:
		if d > 200*time.Millisecond {
			t.Fatalf("cancel() took %v while callback blocked, expected non-blocking", d)
		}
	case <-time.After(500 * time.Millisecond):
		close(allowFinish)
		<-advDone
		t.Fatal("cancel() blocked waiting for running callback")
	}
	close(allowFinish)
	<-finished
	<-advDone

	// 4. Stress concurrent OnNextFrame registrations and cancellations from multiple goroutines under -race.
	var wg sync.WaitGroup
	var executed atomic.Int32
	for g := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 40 {
				c := hdl.OnNextFrame(func(time.Time) {
					executed.Add(1)
				})
				if (id+i)%2 == 0 {
					c()
				}
			}
		}(g)
	}
	wg.Wait()
	h.Advance(16 * time.Millisecond)
	if got := executed.Load(); got != 120 {
		t.Fatalf("uncanceled concurrent callback executions = %d, want 120", got)
	}

	// 5. Concurrent OnNextFrame registration + cancel racing with Window.Close on an auxiliary window.
	var closeWin *Window
	var closeHdl *Handle
	var closeWinCalls atomic.Int32
	h.do(func() {
		closeWin = h.app.OpenWindow(WindowOptions{Width: 100, Height: 100}, newView(func(cx *Cx) Element {
			closeHdl = cx.Handle()
			return Div().ID("close-race").Size(60)
		}))
		closeWin.rt.produceFrame(true)
	})
	var closeWG sync.WaitGroup
	startRace := make(chan struct{})
	for g := range 4 {
		closeWG.Add(1)
		go func(id int) {
			defer closeWG.Done()
			<-startRace
			for i := range 50 {
				c := closeHdl.OnNextFrame(func(time.Time) { closeWinCalls.Add(1) })
				if (id+i)%3 == 0 {
					c()
				}
			}
		}(g)
	}
	close(startRace)
	h.do(func() { closeWin.Close() })
	closeWG.Wait()
	h.Advance(16 * time.Millisecond)
	if got := closeWinCalls.Load(); got != 0 {
		t.Fatalf("closed window callback executed %d times under close race, want 0", got)
	}
	noErrors(t, h)
}

func TestOnNextFrameZeroInvalidationSkipsBuildPaintAndSubmit(t *testing.T) {
	var val Value[int]
	val.Set(7)

	var canvasPaints int
	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		return Div().ID("root").Size(120).Child(
			Canvas(func(p *Painter) {
				if !p.b.w.verifying() {
					canvasPaints++
				}
				p.FillRect(0, 0, float32(val.Get(p)), 10, RGB(0x111827))
			}).ID("c").Width(80).Height(20),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()

	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		inline := w.app.executor
		var submissions int
		w.app.executor = observingExecutor(func(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
			submissions++
			return inline.(inlineRenderExecutor).render(s, timing)
		})
		defer func() {
			w.app.executor = inline
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()

		renders0 := h.w.renders
		layouts0 := w.layouts
		paints0 := canvasPaints
		gen0 := w.presented.gen

		// Callback 1: empty callback.
		ran := 0
		hdl.OnNextFrame(func(time.Time) {
			ran++
		})
		h.app.post(func() {}) // ensure flushFrameCallbacks would have run in real pump
		w.flushFrameCallbacks()
		reqAfterReg := probe.requests
		if reqAfterReg != 1 {
			t.Fatalf("requests after registration = %d, want 1", reqAfterReg)
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})

		// Callback 2: sets Value to the exact same value (no-op).
		hdl.OnNextFrame(func(time.Time) {
			ran++
			val.Set(7)
		})
		w.flushFrameCallbacks()
		reqAfterReg2 := probe.requests
		if reqAfterReg2 != 2 {
			t.Fatalf("requests after second registration = %d, want 2", reqAfterReg2)
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})

		if ran != 2 {
			t.Fatalf("callbacks ran %d times, want 2", ran)
		}
		if h.w.renders != renders0 || w.layouts != layouts0 || canvasPaints != paints0 ||
			probe.renders != 0 || submissions != 0 || w.presented.gen != gen0 {
			t.Fatalf("zero-invalidation tick triggered work: renders %d->%d layouts %d->%d paints %d->%d gpuRenders=%d submits=%d gen %d->%d",
				renders0, h.w.renders, layouts0, w.layouts, paints0, canvasPaints, probe.renders, submissions, gen0, w.presented.gen)
		}
		if probe.requests != reqAfterReg2 {
			t.Fatalf("requests grew after completion without renewal: %d -> %d", reqAfterReg2, probe.requests)
		}
	})
	noErrors(t, h)
}

func TestOnNextFrameCanvasValueRepaintAndSameAppSync(t *testing.T) {
	var canvasVal Value[float32]
	canvasVal.Set(20)
	var renderVal Value[int]
	renderVal.Set(1)

	var canvasPaints int
	var lastDrawnWidth float32
	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		n := renderVal.Get(cx)
		return Div().ID("root").Size(240).Child(
			Text(fmt.Sprint(n)).ID("label"),
			Canvas(func(p *Painter) {
				if !p.b.w.verifying() {
					canvasPaints++
				}
				w := canvasVal.Get(p)
				if !p.b.w.verifying() {
					lastDrawnWidth = w
				}
				p.FillRect(0, 0, w, 12, RGB(0x2563eb))
			}).ID("c").Width(120).Height(20),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 140, ManualClock: true})
	defer h.Close()

	// 1. Canvas-only Value updated inside OnNextFrame -> same-frame repaint (0 Render, 0 Layout).
	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		defer func() {
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()
		w.invalidate(v)
		w.produceFrame(true)

		renders0 := h.w.renders
		layouts0 := w.layouts
		paints0 := canvasPaints
		gen0 := w.presented.gen
		gpu0 := probe.renders

		hdl.OnNextFrame(func(time.Time) {
			canvasVal.Set(75)
		})
		w.flushFrameCallbacks()
		reqBeforeFrame := probe.requests
		(*platformHandler)(w).Frame(platform.FrameInfo{})

		if h.w.renders != renders0 || w.layouts != layouts0 {
			t.Errorf("Canvas Value update in OnNextFrame triggered Render/Layout: renders %d->%d layouts %d->%d",
				renders0, h.w.renders, layouts0, w.layouts)
			return
		}
		if canvasPaints != paints0+1 || lastDrawnWidth != 75 || !w.presented.repainted || w.presented.gen == gen0 || probe.renders != gpu0+1 {
			t.Errorf("Canvas repaint failed in same frame: paints %d->%d width=%v repainted=%v gen %d->%d gpuRenders %d->%d",
				paints0, canvasPaints, lastDrawnWidth, w.presented.repainted, gen0, w.presented.gen, gpu0, probe.renders)
			return
		}
		if probe.requests != reqBeforeFrame {
			t.Errorf("single non-renewing OnNextFrame updating Canvas Value emitted extra RequestFrame: %d -> %d",
				reqBeforeFrame, probe.requests)
			return
		}
	})

	// 2. ManualClock Advance with Canvas-only Value update takes effect in the same Advance.
	var rendersBeforeAdv, layoutsBeforeAdv int
	h.do(func() {
		// Restore headless baseline frame (ax == nil matches w.plat == nil).
		h.w.invalidate(v)
		h.w.produceFrame(true)
		rendersBeforeAdv = h.w.renders
		layoutsBeforeAdv = h.w.layouts
	})
	hdl.OnNextFrame(func(time.Time) {
		canvasVal.Set(96)
	})
	h.Advance(16 * time.Millisecond)
	h.do(func() {
		if h.w.renders != rendersBeforeAdv || h.w.layouts != layoutsBeforeAdv {
			t.Errorf("Advance Canvas update triggered Render/Layout: renders %d->%d layouts %d->%d",
				rendersBeforeAdv, h.w.renders, layoutsBeforeAdv, h.w.layouts)
			return
		}
		if lastDrawnWidth != 96 || !h.w.presented.repainted {
			t.Errorf("Advance Canvas repaint = width %v repainted=%v, want 96 true", lastDrawnWidth, h.w.presented.repainted)
			return
		}
	})

	// 3. Render-dependent Value updated inside OnNextFrame triggers normal view re-render.
	hdl.OnNextFrame(func(time.Time) {
		renderVal.Set(2)
	})
	h.Advance(16 * time.Millisecond)
	if h.Renders() <= rendersBeforeAdv {
		t.Fatalf("Render Value update did not trigger Render: %d -> %d", rendersBeforeAdv, h.Renders())
	}
	if node := h.Find("root/label"); node == nil || node.Label != "2" {
		t.Fatalf("label after Render Value update = %+v, want 2", node)
	}

	// 4. Same-App peer window sharing Canvas Value is synchronously dirtied & woken in the same tick.
	h.do(func() {
		var peerDrawn float32
		peer := h.app.OpenWindow(WindowOptions{Width: 160, Height: 100}, newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				if !p.b.w.verifying() {
					peerDrawn = canvasVal.Get(p)
				}
				p.FillRect(0, 0, canvasVal.Get(p), 8, RGB(0x10b981))
			}).Width(100).Height(16)
		})).rt
		peer.produceFrame(true)

		probe1 := &occlusionFrameProbe{}
		probe2 := &occlusionFrameProbe{}
		h.w.plat, h.w.surface = probe1, probe1
		peer.plat, peer.surface = probe2, probe2
		defer func() {
			h.w.stopOcclusionRetries()
			peer.stopOcclusionRetries()
			h.w.plat, h.w.surface = nil, nil
			peer.plat, peer.surface = nil, nil
			peer.closeRuntime()
		}()

		hdl.OnNextFrame(func(time.Time) {
			canvasVal.Set(55)
		})
		h.w.flushFrameCallbacks()
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
		if lastDrawnWidth != 55 {
			t.Fatalf("w1 did not repaint synchronously: width=%v", lastDrawnWidth)
		}
		if !peer.needsFrame || !peer.repaint || probe2.requests != 1 {
			t.Fatalf("peer window not synchronously dirtied and woken: needs=%v repaint=%v reqs=%d",
				peer.needsFrame, peer.repaint, probe2.requests)
		}
		(*platformHandler)(peer).Frame(platform.FrameInfo{})
		if peerDrawn != 55 {
			t.Fatalf("peer Canvas did not draw 55 on next frame: got %v", peerDrawn)
		}
	})

	// 5. Panic inside callback cleans up state/locks, STILL schedules renewed callbacks, and does not wedge.
	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		defer func() {
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()
		w.invalidate(v)
		w.produceFrame(true)

		secondCalled := false
		renewedCalls := 0
		hdl.OnNextFrame(func(time.Time) {
			hdl.OnNextFrame(func(time.Time) { renewedCalls++ })
			panic("boom")
		})
		hdl.OnNextFrame(func(time.Time) {
			secondCalled = true
		})
		w.flushFrameCallbacks()
		reqBeforePanicFrame := probe.requests
		var caught any
		func() {
			defer func() { caught = recover() }()
			(*platformHandler)(w).Frame(platform.FrameInfo{})
		}()
		if caught != "boom" {
			t.Errorf("panic = %v, want boom", caught)
			return
		}
		if secondCalled || w.frameFixed || w.frameCallbacks.inDispatch || w.frameCallbacks.dispatching {
			t.Errorf("panic left dirty callback state: second=%v fixed=%v inDispatch=%v dispatching=%v",
				secondCalled, w.frameFixed, w.frameCallbacks.inDispatch, w.frameCallbacks.dispatching)
			return
		}
		// Outer frameWithCallbacks defer must schedule a platform RequestFrame for the pre-panic renewal!
		if probe.requests != reqBeforePanicFrame+1 {
			t.Errorf("pre-panic renewal did not emit RequestFrame on unwind: req %d -> %d",
				reqBeforePanicFrame, probe.requests)
			return
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if renewedCalls != 1 || secondCalled {
			t.Errorf("post-panic frame renewedCalls=%d secondCalled=%v, want 1 false", renewedCalls, secondCalled)
			return
		}

		// 5b. P2-2: Panic AFTER dirtying renderVal (w.needsFrame=true) AND registering renewal
		// skips frameBody, so frameWithCallbacks defer must still emit RequestFrame for needsFrame!
		renderVal.Set(2)
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		rendersBeforeDirtyPanic := w.renders
		dirtyRenewed := 0
		hdl.OnNextFrame(func(time.Time) {
			renderVal.Set(3)
			hdl.OnNextFrame(func(time.Time) { dirtyRenewed++ })
			panic("dirty-boom")
		})
		w.flushFrameCallbacks()
		reqBeforeDirtyPanic := probe.requests
		var dirtyCaught any
		func() {
			defer func() { dirtyCaught = recover() }()
			(*platformHandler)(w).Frame(platform.FrameInfo{})
		}()
		if dirtyCaught != "dirty-boom" {
			t.Errorf("dirty panic = %v, want dirty-boom", dirtyCaught)
			return
		}
		if !w.needsFrame || w.frameCallbacks.inDispatch || w.frameCallbacks.dispatching {
			t.Errorf("dirty panic state mismatch: needsFrame=%v inDispatch=%v dispatching=%v",
				w.needsFrame, w.frameCallbacks.inDispatch, w.frameCallbacks.dispatching)
			return
		}
		if probe.requests <= reqBeforeDirtyPanic {
			t.Errorf("P2-2 dirty panic with renewal missed RequestFrame: req %d -> %d",
				reqBeforeDirtyPanic, probe.requests)
			return
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if w.renders <= rendersBeforeDirtyPanic || dirtyRenewed != 1 {
			t.Errorf("post-dirty-panic frame did not render & run renewal: renders %d->%d dirtyRenewed=%d",
				rendersBeforeDirtyPanic, w.renders, dirtyRenewed)
			return
		}
	})
	noErrors(t, h)
}

type frameLeakPayload struct {
	data [1024]byte
}

func registerCallbackWithLeakProbe(hdl *Handle, calls *atomic.Int32) (func(), chan struct{}) {
	cleaned := make(chan struct{}, 1)
	payload := &frameLeakPayload{}
	runtime.AddCleanup(payload, func(ch chan struct{}) {
		select {
		case ch <- struct{}{}:
		default:
		}
	}, cleaned)
	cancel := hdl.OnNextFrame(func(p *frameLeakPayload) func(time.Time) {
		return func(time.Time) {
			_ = p.data[0]
			calls.Add(1)
		}
	}(payload))
	return cancel, cleaned
}

func assertStillLiveBeforeCleanup(t *testing.T, cleaned <-chan struct{}, what string) {
	t.Helper()
	runtime.GC()
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	select {
	case <-cleaned:
		t.Fatalf("%s closure payload was prematurely garbage collected while callback still active", what)
	default:
	}
}

func TestOnNextFrameWindowIsolationLifecycleCleanupAndSettle(t *testing.T) {
	// 1. View unmount drops pending callbacks and releases closure references;
	// remounting the same View pointer does not resurrect dropped callbacks.
	showChild := true
	var childHdl *Handle
	var childCalls atomic.Int32
	childView := newView(func(cx *Cx) Element {
		childHdl = cx.Handle()
		return Div().ID("child").Size(60)
	})
	rootView := newView(func(cx *Cx) Element {
		if showChild {
			return Div().ID("root").Size(120).Child(Embed(childView))
		}
		return Div().ID("root").Size(120)
	})
	h := NewHeadless(rootView, HeadlessOptions{ManualClock: true})
	defer h.Close()

	_, cleaned := registerCallbackWithLeakProbe(childHdl, &childCalls)
	h.Settle()
	// Alive control: payload MUST NOT be collected while callback is still queued on mounted view.
	assertStillLiveBeforeCleanup(t, cleaned, "mounted child")

	// Unmount childView.
	h.do(func() {
		showChild = false
		h.w.invalidate(rootView)
	})
	h.Settle()

	deadline := time.Now().Add(2 * time.Second)
	gcDone := false
	for time.Now().Before(deadline) {
		runtime.GC()
		select {
		case <-cleaned:
			gcDone = true
		default:
			time.Sleep(5 * time.Millisecond)
		}
		if gcDone {
			break
		}
	}
	if !gcDone {
		t.Fatal("unmounted view OnNextFrame closure payload was not garbage collected")
	}

	// Remount the same View pointer and Advance: dropped callback must NOT fire.
	h.do(func() {
		showChild = true
		h.w.invalidate(rootView)
	})
	h.Settle()
	h.Advance(16 * time.Millisecond)
	if got := childCalls.Load(); got != 0 {
		t.Fatalf("dropped unmounted callback ran %d times after remount", got)
	}

	// 2. Dual-window isolation + Settle + Agent wait{idle:true} with continuous renewal.
	var hdl1, hdl2 *Handle
	var w1Calls, w2Calls atomic.Int32
	h.do(func() {
		hdl1 = (&Cx{w: h.w, view: rootView}).Handle()
		w2 := h.app.OpenWindow(WindowOptions{Width: 100, Height: 100}, newView(func(cx *Cx) Element {
			hdl2 = cx.Handle()
			return Div().ID("w2").Size(80)
		})).rt
		w2.produceFrame(true)
	})

	var renew func(time.Time)
	renew = func(time.Time) {
		w1Calls.Add(1)
		hdl1.OnNextFrame(renew)
	}
	hdl1.OnNextFrame(renew)
	hdl2.OnNextFrame(func(time.Time) {
		w2Calls.Add(1)
	})

	// Headless.Settle must NOT block on pending/renewing OnNextFrame.
	settleDone := make(chan struct{})
	go func() {
		h.Settle()
		close(settleDone)
	}()
	select {
	case <-settleDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Headless.Settle blocked on pending OnNextFrame")
	}

	// Agent wait{idle: true} must NOT block either.
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 2000}); err != nil {
		t.Fatalf("Agent wait idle blocked with pending OnNextFrame: %v", err)
	}

	h.Advance(16 * time.Millisecond)
	if w1Calls.Load() != 1 || w2Calls.Load() != 1 {
		t.Fatalf("dual window counts after 1st Advance = (%d, %d), want (1, 1)", w1Calls.Load(), w2Calls.Load())
	}
	h.Advance(16 * time.Millisecond)
	if w1Calls.Load() != 2 || w2Calls.Load() != 1 {
		t.Fatalf("dual window counts after 2nd Advance = (%d, %d), want (2, 1)", w1Calls.Load(), w2Calls.Load())
	}

	// 3. Window.Close drops remaining callbacks and frees closure payloads.
	var closedCalls atomic.Int32
	var w3 *Window
	var w3Hdl *Handle
	h.do(func() {
		w3 = h.app.OpenWindow(WindowOptions{Width: 100, Height: 100}, newView(func(cx *Cx) Element {
			w3Hdl = cx.Handle()
			return Div().ID("w3").Size(80)
		}))
		w3.rt.produceFrame(true)
	})
	cancelClose, closeCleaned := registerCallbackWithLeakProbe(w3Hdl, &closedCalls)
	h.Settle()
	// Alive control before Window.Close.
	assertStillLiveBeforeCleanup(t, closeCleaned, "open window")

	h.do(func() { w3.Close() })

	// Calling OnNextFrame on closed handle must be a safe no-op.
	lateCancel := w3Hdl.OnNextFrame(func(time.Time) { closedCalls.Add(1) })
	lateCancel()
	h.Advance(16 * time.Millisecond)
	if closedCalls.Load() != 0 {
		t.Fatalf("closed window callback ran %d times", closedCalls.Load())
	}

	deadline = time.Now().Add(2 * time.Second)
	gcClosed := false
	for time.Now().Before(deadline) {
		runtime.GC()
		select {
		case <-closeCleaned:
			gcClosed = true
		default:
			time.Sleep(5 * time.Millisecond)
		}
		if gcClosed {
			break
		}
	}
	if !gcClosed {
		t.Fatal("closed window OnNextFrame closure payload was not garbage collected")
	}
	runtime.KeepAlive(w3Hdl)
	cancelClose()
	noErrors(t, h)
}

func TestOnNextFrameHiddenOcclusionAndRecovery(t *testing.T) {
	// 1. Headless Hide pauses Advance dispatch; Activate resumes with single execution (no catch-up).
	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		return Div().ID("root").Size(120)
	})
	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	defer h.Close()

	calls := 0
	hdl.OnNextFrame(func(time.Time) { calls++ })
	h.Settle()

	h.do(func() { h.Window().Hide() })
	h.Advance(16 * time.Millisecond)
	h.Advance(16 * time.Millisecond)
	h.Advance(16 * time.Millisecond)
	if calls != 0 {
		t.Fatalf("hidden headless window ran %d callbacks, want 0", calls)
	}

	h.do(func() { h.Window().Activate() })
	h.Advance(16 * time.Millisecond)
	if calls != 1 {
		t.Fatalf("after Activate, callback ran %d times, want 1 (no catch-up)", calls)
	}

	// 2. Platform VisibilityChanged and Occluded() pause without spinning, and resume cleanly.
	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		defer func() {
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()

		calls = 0
		hdl.OnNextFrame(func(time.Time) { calls++ })
		w.flushFrameCallbacks()
		req0 := probe.requests

		// Occluded while Frame arrives -> paused, preserved, no RequestFrame spin.
		probe.covered = true
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if calls != 0 || probe.requests != req0 {
			t.Fatalf("occluded window dispatched=%d req %d->%d, want 0 and no spin", calls, req0, probe.requests)
		}

		// Unoccluded + wakeVisual -> wakes once and runs once.
		probe.covered = false
		w.wakeVisual()
		if probe.requests != req0+1 {
			t.Fatalf("wakeVisual after occlusion did not request single frame: req %d->%d", req0, probe.requests)
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if calls != 1 {
			t.Fatalf("after unocclude Frame, calls=%d, want 1", calls)
		}

		// VisibilityChanged(false) -> queue while hidden -> VisibilityChanged(true) wakes once.
		calls = 0
		(*platformHandler)(w).VisibilityChanged(false)
		reqHidden := probe.requests
		w.enqueueFrameCallback(&frameCallbackEntry{view: v, fn: func(time.Time) { calls++ }})
		w.flushFrameCallbacks()
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if calls != 0 || probe.requests != reqHidden {
			t.Fatalf("hidden VisibilityChanged dispatched=%d req %d->%d", calls, reqHidden, probe.requests)
		}
		(*platformHandler)(w).VisibilityChanged(true)
		if probe.requests != reqHidden+1 {
			t.Fatalf("VisibilityChanged(true) did not wake once: req %d->%d", reqHidden, probe.requests)
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if calls != 1 {
			t.Fatalf("after VisibilityChanged(true) Frame, calls=%d, want 1", calls)
		}
		// 4. Repeated hidden register -> cancel -> flush must prune empty entries and emit zero empty frame on resume.
		(*platformHandler)(w).VisibilityChanged(false)
		reqBeforeRepeat := probe.requests
		for range 5 {
			cancel := hdl.OnNextFrame(func(time.Time) {
				t.Error("canceled hidden callback executed")
			})
			cancel()
			w.flushFrameCallbacks()
			if len(w.frameCallbacks.entries) != 0 || w.frameCallbacks.paused {
				t.Errorf("hidden cancel left dirty entries/paused: len=%d paused=%v",
					len(w.frameCallbacks.entries), w.frameCallbacks.paused)
				return
			}
		}
		// Register while hidden, flush into entries, cancel before VisibilityChanged(true).
		cancelBeforeResume := hdl.OnNextFrame(func(time.Time) {
			t.Error("canceled before VisibilityChanged(true) callback executed")
		})
		w.flushFrameCallbacks()
		cancelBeforeResume()
		(*platformHandler)(w).VisibilityChanged(true)
		if probe.requests != reqBeforeRepeat {
			t.Errorf("canceled hidden callback emitted empty wake on VisibilityChanged(true): req %d->%d",
				reqBeforeRepeat, probe.requests)
			return
		}
	})

	// 3. Frozen tray panel skips Frame and preserves callback until openAt.
	h.do(func() {
		tr, err := h.app.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Errorf("NewTray: %v", err)
			return
		}
		defer tr.Close()
		panelCalls := 0
		var panelHdl *Handle
		panelView := newView(func(cx *Cx) Element {
			panelHdl = cx.Handle()
			return Div().ID("panel").Width(80).Height(40)
		})
		if err := tr.SetPanel(&TrayPanelOptions{Width: 80, Height: 40, Root: panelView}); err != nil {
			t.Errorf("SetPanel: %v", err)
			return
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		probe := &occlusionFrameProbe{}
		rt.plat, rt.surface = probe, probe
		defer func() {
			rt.stopOcclusionRetries()
			rt.plat, rt.surface = nil, nil
		}()
		rt.produceFrame(true)
		if panelHdl == nil {
			t.Errorf("panelHdl was not captured on initial panel frame")
			return
		}
		panelHdl.OnNextFrame(func(time.Time) { panelCalls++ })
		rt.flushFrameCallbacks()

		tr.ClosePanel()
		(*platformHandler)(rt).Frame(platform.FrameInfo{})
		if panelCalls != 0 {
			t.Errorf("frozen tray panel ran %d callbacks, want 0", panelCalls)
			return
		}
		reqBeforeReopen := probe.requests
		tr.OpenPanel()
		if probe.requests != reqBeforeReopen+1 {
			t.Errorf("reopened tray panel request delta = %d, want 1", probe.requests-reqBeforeReopen)
			return
		}
		(*platformHandler)(rt).Frame(platform.FrameInfo{})
		if panelCalls != 1 {
			t.Errorf("reopened tray panel ran %d callbacks, want 1", panelCalls)
			return
		}

		// 3b. Mid-batch Close -> Open -> Close in [A, B] while A also renews C pauses B,
		// prevents OpenPanel from draining C into q.entries ahead of B, preserves [B, C],
		// skips during closed frames, runs strictly B -> C on reopen, and does not duplicate on next tick.
		var panelSeq []string
		panelHdl.OnNextFrame(func(time.Time) {
			panelSeq = append(panelSeq, "A")
			tr.ClosePanel()
			panelHdl.OnNextFrame(func(time.Time) {
				panelSeq = append(panelSeq, "C")
			})
			tr.OpenPanel()
			tr.ClosePanel()
		})
		panelHdl.OnNextFrame(func(time.Time) {
			panelSeq = append(panelSeq, "B")
		})
		rt.flushFrameCallbacks()
		(*platformHandler)(rt).Frame(platform.FrameInfo{})
		if !slices.Equal(panelSeq, []string{"A"}) {
			t.Errorf("after mid-batch Close->Open->Close: seq=%v, want [A]", panelSeq)
			return
		}
		(*platformHandler)(rt).Frame(platform.FrameInfo{})
		if !slices.Equal(panelSeq, []string{"A"}) {
			t.Errorf("while panel closed: seq=%v, want [A]", panelSeq)
			return
		}
		tr.OpenPanel()
		(*platformHandler)(rt).Frame(platform.FrameInfo{})
		if !slices.Equal(panelSeq, []string{"A", "B", "C"}) {
			t.Errorf("after reopen: seq=%v, want [A B C]", panelSeq)
			return
		}
		(*platformHandler)(rt).Frame(platform.FrameInfo{})
		if !slices.Equal(panelSeq, []string{"A", "B", "C"}) {
			t.Errorf("extra frame after reopen duplicated callbacks: seq=%v, want [A B C]", panelSeq)
			return
		}
	})

	// 4. Mid-batch Hide -> Activate -> Hide in [A, B] while A renews C pauses B without
	// early drain during Activate, stays skipped across hidden Advances, executes B -> C
	// after final Activate(), and does not duplicate on a third Advance.
	var hideSeq []string
	hdl.OnNextFrame(func(time.Time) {
		hideSeq = append(hideSeq, "A")
		h.Window().Hide()
		hdl.OnNextFrame(func(time.Time) {
			hideSeq = append(hideSeq, "C")
		})
		h.Window().Activate()
		h.Window().Hide()
	})
	hdl.OnNextFrame(func(time.Time) {
		hideSeq = append(hideSeq, "B")
	})
	h.Advance(16 * time.Millisecond)
	if !slices.Equal(hideSeq, []string{"A"}) {
		t.Fatalf("after mid-batch Hide->Activate->Hide in Advance: seq=%v, want [A]", hideSeq)
	}
	h.Advance(16 * time.Millisecond)
	h.Advance(16 * time.Millisecond)
	if !slices.Equal(hideSeq, []string{"A"}) {
		t.Fatalf("hidden window executed paused callbacks across Advances: seq=%v, want [A]", hideSeq)
	}
	h.do(func() { h.Window().Activate() })
	h.Advance(16 * time.Millisecond)
	if !slices.Equal(hideSeq, []string{"A", "B", "C"}) {
		t.Fatalf("after Activate, paused tail + renewal order = %v, want [A B C]", hideSeq)
	}
	h.Advance(16 * time.Millisecond)
	if !slices.Equal(hideSeq, []string{"A", "B", "C"}) {
		t.Fatalf("extra Advance duplicated resumed callbacks: seq=%v, want [A B C]", hideSeq)
	}
	noErrors(t, h)
}

func TestOnNextFramePathIsolation(t *testing.T) {
	// 1. SyncResize, discrete input flush, GPU submit retry.
	var step Value[int]
	step.Set(0)
	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		return Div().ID("root").Column().Size(200).
			Child(Button("btn", "Go").OnClick(func(*Cx) { step.Set(step.Get(cx) + 1) })).
			Child(Text(fmt.Sprint(step.Get(cx))).ID("txt"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyNotify: true, verifyIncremental: true})
	defer h.Close()

	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		inline := w.app.executor
		var nextReceipt renderOutcome
		w.app.executor = observingExecutor(func(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
			r := inline.(inlineRenderExecutor).render(s, timing)
			if nextReceipt != 0 {
				r.outcome = nextReceipt
				nextReceipt = 0
			}
			return r
		})
		defer func() {
			w.app.executor = inline
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()

		// a) verify_notify rerun inert handle & verificationClone never enqueue callbacks (even without cancel).
		reqBeforeInert := probe.requests
		vc := w.verificationClone()
		(&Cx{w: vc, view: v}).Handle().OnNextFrame(func(time.Time) {
			t.Error("verificationClone OnNextFrame ran")
		})
		w.rerunning.Store(99)
		inertH := &Handle{w: w, view: v, rerun: 99}
		inertH.OnNextFrame(func(time.Time) {
			t.Error("inert verify_notify handle OnNextFrame ran")
		})
		w.rerunning.Store(0)
		w.frameCallbacks.mu.Lock()
		pendingLen := len(w.frameCallbacks.pending)
		wakePosted := w.frameCallbacks.wakePosted
		w.frameCallbacks.mu.Unlock()
		vc.frameCallbacks.mu.Lock()
		vcPendingLen := len(vc.frameCallbacks.pending)
		vcWakePosted := vc.frameCallbacks.wakePosted
		vc.frameCallbacks.mu.Unlock()
		if pendingLen != 0 || len(w.frameCallbacks.entries) != 0 || wakePosted ||
			vcPendingLen != 0 || len(vc.frameCallbacks.entries) != 0 || vcWakePosted ||
			probe.requests != reqBeforeInert {
			t.Errorf("inert handles enqueued/woke: w=(pending=%d entries=%d wake=%v) vc=(pending=%d entries=%d wake=%v) req %d->%d",
				pendingLen, len(w.frameCallbacks.entries), wakePosted,
				vcPendingLen, len(vc.frameCallbacks.entries), vcWakePosted,
				reqBeforeInert, probe.requests)
			return
		}

		// b) SyncResize skips callback and keeps it queued for next real Frame.
		calls := 0
		hdl.OnNextFrame(func(time.Time) { calls++ })
		w.flushFrameCallbacks()
		reqBeforeSync := probe.requests
		(*platformHandler)(w).Frame(platform.FrameInfo{SyncResize: true})
		if calls != 0 {
			t.Fatalf("SyncResize ran %d callbacks, want 0", calls)
		}
		if probe.requests <= reqBeforeSync {
			t.Fatalf("SyncResize dropped frame request for pending OnNextFrame: req %d->%d", reqBeforeSync, probe.requests)
		}

		// c) Discrete input flush (ADR-092) does not run OnNextFrame.
		f := w.presented
		btn := f.byID.get("root/btn")
		pt := f.windowBounds(btn).Center()
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: pt.X, Y: pt.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
		w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: pt.X, Y: pt.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
		// Second discrete input flushes pending state via produceFrame(false).
		w.key(platform.KeyEvent{Down: true, Key: "a", Text: "a", TextInputCandidate: true})
		if calls != 0 {
			t.Fatalf("discrete input flush ran %d OnNextFrame callbacks, want 0", calls)
		}

		// d) Real Frame runs the queued callback once, and if GPU submit returns renderSkipped,
		// the retry Frame resubmits the scene WITHOUT replaying the already-run callback.
		nextReceipt = renderSkipped
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if calls != 1 {
			t.Fatalf("real Frame ran %d callbacks, want 1", calls)
		}
		if !w.visualStale || !w.ownFrameAsked {
			t.Fatalf("expected renderSkipped retry armed: visualStale=%v ownFrameAsked=%v", w.visualStale, w.ownFrameAsked)
		}
		rendersBeforeRetry := probe.renders
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if calls != 1 || probe.renders != rendersBeforeRetry+1 || w.visualStale {
			t.Fatalf("submit retry replayed callback or failed resubmit: calls=%d gpuRenders %d->%d stale=%v",
				calls, rendersBeforeRetry, probe.renders, w.visualStale)
		}
	})
	noErrors(t, h)
}

func TestOnNextFrameDerivedNoExtraRequest(t *testing.T) {
	var raw Value[int]
	raw.Set(10)
	// clamped Derived stays constant when raw changes from 10 to 12, and changes when raw becomes 25.
	derivedW := Derive(func(at ReadContext) float32 {
		v := raw.Get(at)
		if v < 20 {
			return 30
		}
		return float32(v * 2)
	})

	var canvasPaints int
	var lastDrawn float32
	var hdl *Handle
	v := newView(func(cx *Cx) Element {
		hdl = cx.Handle()
		viewVal := derivedW.Get(cx)
		return Div().ID("root").Size(240).Child(
			Text(fmt.Sprintf("%.0f", viewVal)).ID("dlabel"),
			Canvas(func(p *Painter) {
				if !p.b.w.verifying() {
					canvasPaints++
				}
				w := derivedW.Get(p)
				if !p.b.w.verifying() {
					lastDrawn = w
				}
				p.FillRect(0, 0, w, 12, RGB(0x2563eb))
			}).ID("dc").Width(120).Height(20),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 140, ManualClock: true})
	defer h.Close()

	h.do(func() {
		w := h.w
		probe := &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		var peerLast float32
		peer := h.app.OpenWindow(WindowOptions{Width: 160, Height: 100}, newView(func(cx *Cx) Element {
			return Div().ID("peer").Size(120).Child(
				Canvas(func(p *Painter) {
					if !p.b.w.verifying() {
						peerLast = derivedW.Get(p)
					}
					p.FillRect(0, 0, derivedW.Get(p), 8, RGB(0x10b981))
				}).Width(100).Height(16),
			)
		})).rt
		probe2 := &occlusionFrameProbe{}
		peer.plat, peer.surface = probe2, probe2
		defer func() {
			w.stopOcclusionRetries()
			peer.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
			peer.plat, peer.surface = nil, nil
			peer.closeRuntime()
		}()
		w.invalidate(v)
		w.produceFrame(true)
		peer.produceFrame(true)

		// 1. Upstream changes (10 -> 12) but Derived remains equal (30 -> 30):
		// 0 Render, 0 Layout, 0 Canvas paints, 0 GPU renders, 0 extra RequestFrame.
		renders0, layouts0, paints0 := w.renders, w.layouts, canvasPaints
		gpu0, req0, reqPeer0 := probe.renders, probe.requests, probe2.requests
		hdl.OnNextFrame(func(time.Time) { raw.Set(12) })
		w.flushFrameCallbacks()
		reqAfterFlush := probe.requests
		if reqAfterFlush != req0+1 {
			t.Errorf("flush reqs = %d, want %d", reqAfterFlush, req0+1)
			return
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if w.renders != renders0 || w.layouts != layouts0 || canvasPaints != paints0 || probe.renders != gpu0 {
			t.Errorf("equal Derived triggered work: renders %d->%d layouts %d->%d paints %d->%d gpu %d->%d",
				renders0, w.renders, layouts0, w.layouts, paints0, canvasPaints, gpu0, probe.renders)
			return
		}
		// peer was not dispatching when raw.Set(12) marked derivedW dirty, so mark()
		// called peer.requestDerivedFrame() once; once w stabilized derivedW to 30==30,
		// delivering peer's scheduled Frame must produce 0 Render, 0 Layout, 0 GPU, and
		// 0 further RequestFrame.
		if probe.requests != reqAfterFlush || probe2.requests != reqPeer0+1 {
			t.Errorf("unexpected RequestFrame after equal Derived: self %d->%d peer %d->%d",
				reqAfterFlush, probe.requests, reqPeer0, probe2.requests)
			return
		}
		peerRenders0, peerLayouts0, peerGPU0 := peer.renders, peer.layouts, probe2.renders
		reqPeer1 := probe2.requests
		(*platformHandler)(peer).Frame(platform.FrameInfo{})
		if peer.needsFrame || peer.renders != peerRenders0 || peer.layouts != peerLayouts0 ||
			probe2.renders != peerGPU0 || probe2.requests != reqPeer1 {
			t.Errorf("equal Derived triggered peer work: needs=%v renders %d->%d layouts %d->%d gpu %d->%d req %d->%d",
				peer.needsFrame, peerRenders0, peer.renders, peerLayouts0, peer.layouts,
				peerGPU0, probe2.renders, reqPeer1, probe2.requests)
			return
		}

		// 2. Upstream changes (12 -> 25) so Derived changes (30 -> 50):
		// current window updates in the SAME frame with 0 extra RequestFrame after flush,
		// while peer window IS woken via probe2.RequestFrame() (both at mark and stabilizeDerived).
		hdl.OnNextFrame(func(time.Time) { raw.Set(25) })
		w.flushFrameCallbacks()
		reqAfterFlush2 := probe.requests
		if reqAfterFlush2 != reqAfterFlush+1 {
			t.Errorf("second flush reqs = %d, want %d", reqAfterFlush2, reqAfterFlush+1)
			return
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if lastDrawn != 50 || w.renders <= renders0 || probe.renders != gpu0+1 {
			t.Errorf("changed Derived did not produce in same frame: lastDrawn=%v renders %d->%d gpu %d->%d",
				lastDrawn, renders0, w.renders, gpu0, probe.renders)
			return
		}
		if probe.requests != reqAfterFlush2 {
			t.Errorf("stabilizeDerived emitted extra platform RequestFrame on non-renewing tick: %d -> %d",
				reqAfterFlush2, probe.requests)
			return
		}
		if !peer.needsFrame || probe2.requests != reqPeer1+2 {
			t.Errorf("peer window subscribing to Derived was not woken: needs=%v reqs %d->%d",
				peer.needsFrame, reqPeer1, probe2.requests)
			return
		}
		(*platformHandler)(peer).Frame(platform.FrameInfo{})
		if peerLast != 50 {
			t.Errorf("peer Derived draw = %v, want 50", peerLast)
			return
		}
	})
	noErrors(t, h)
}

func TestOnNextFrameUnmountPreservesConcurrentRegistration(t *testing.T) {
	// Fix ordering with channel barriers:
	// 1. Frame() starts with empty frameCallbacks (enters frameBody, no frameWithCallbacks defer).
	// 2. rootView.Render runs while unmounting childView -> background goroutine calls
	//    childHdl.OnNextFrame & rootHdl.OnNextFrame (into q.pending + posts flushFrameCallbacks).
	// 3. produceFrame commits and calls releaseView -> dropViewFrameCallbacks(childView), which MUST
	//    filter out childView while preserving rootHdl's pending entry and wakePosted untouched.
	// 4. After Frame returns and real post queue drains via Settle(), root's RequestFrame fires
	//    exactly once and delivering Frame runs root callback exactly once (never child callback).
	showChild := true
	armConcurrentReg := false
	inUnmountRender := make(chan struct{})
	concurrentRegDone := make(chan struct{})

	var rootHdl, childHdl *Handle
	var rootCalls, childCalls atomic.Int32
	childView := newView(func(cx *Cx) Element {
		childHdl = cx.Handle()
		return Div().ID("child").Size(60)
	})
	rootView := newView(func(cx *Cx) Element {
		rootHdl = cx.Handle()
		if !cx.w.rechecking && !cx.w.verifying() && armConcurrentReg {
			armConcurrentReg = false
			close(inUnmountRender)
			<-concurrentRegDone
		}
		if showChild {
			return Div().ID("root").Size(120).Child(Embed(childView))
		}
		return Div().ID("root").Size(120)
	})
	h := NewHeadless(rootView, HeadlessOptions{ManualClock: true})
	defer h.Close()

	var probe *occlusionFrameProbe
	var reqBeforeUnmount int
	h.do(func() {
		w := h.w
		probe = &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		w.invalidate(rootView)
		w.produceFrame(true)
		reqBeforeUnmount = probe.requests
	})
	if rootHdl == nil || childHdl == nil {
		t.Fatal("handles not captured")
	}

	childCleanedCh := make(chan (<-chan struct{}), 1)
	go func() {
		<-inUnmountRender
		_, c := registerCallbackWithLeakProbe(childHdl, &childCalls)
		rootHdl.OnNextFrame(func(time.Time) {
			rootCalls.Add(1)
		})
		childCleanedCh <- c
		close(concurrentRegDone)
	}()

	// Trigger unmount frame directly inside Frame() after its hasAny() entry check sees empty queue.
	var reqAfterUnmountFrame int
	h.do(func() {
		showChild = false
		armConcurrentReg = true
		h.w.invalidate(rootView)
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
		reqAfterUnmountFrame = probe.requests
		if reqAfterUnmountFrame != reqBeforeUnmount+1 {
			t.Errorf("unmount frame unexpected RequestFrame count: req %d -> %d, want +1 from invalidate",
				reqBeforeUnmount, reqAfterUnmountFrame)
		}
	})
	childCleaned := <-childCleanedCh

	// Drain ONLY the real app.post queue (do NOT call flushFrameCallbacks manually or feed a Frame yet).
	h.Settle()

	h.do(func() {
		defer func() {
			h.w.stopOcclusionRetries()
			h.w.plat, h.w.surface = nil, nil
		}()
		if probe.requests != reqAfterUnmountFrame+1 {
			t.Errorf("concurrent root OnNextFrame lost wakeup across child unmount: req %d -> %d, want +1",
				reqAfterUnmountFrame, probe.requests)
			return
		}
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
	})
	if got := rootCalls.Load(); got != 1 {
		t.Fatalf("root OnNextFrame executed %d times, want 1", got)
	}
	if got := childCalls.Load(); got != 0 {
		t.Fatalf("unmounted child OnNextFrame executed %d times, want 0", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	gcOK := false
	for time.Now().Before(deadline) {
		runtime.GC()
		select {
		case <-childCleaned:
			gcOK = true
		default:
			time.Sleep(5 * time.Millisecond)
		}
		if gcOK {
			break
		}
	}
	if !gcOK {
		t.Fatal("unmounted child pending OnNextFrame closure payload was not garbage collected")
	}
	noErrors(t, h)
}

func TestOnNextFrameAdvanceCrossWindowRegistration(t *testing.T) {
	for _, createOrder := range []string{"A-then-B", "B-then-A"} {
		for _, withExistingB := range []bool{false, true} {
			name := fmt.Sprintf("%s/existingB=%v", createOrder, withExistingB)
			t.Run(name, func(t *testing.T) {
				var sharedVal Value[float32]
				sharedVal.Set(12)
				var drawnA, drawnB float32

				var hdlA, hdlB *Handle
				viewA := newView(func(cx *Cx) Element {
					hdlA = cx.Handle()
					return Div().ID("a").Size(100).Child(Canvas(func(p *Painter) {
						if !p.b.w.verifying() {
							drawnA = sharedVal.Get(p)
						}
						p.FillRect(0, 0, sharedVal.Get(p), 8, RGB(0x2563eb))
					}).Width(80).Height(16))
				})
				viewB := newView(func(cx *Cx) Element {
					hdlB = cx.Handle()
					return Div().ID("b").Size(100).Child(Canvas(func(p *Painter) {
						if !p.b.w.verifying() {
							drawnB = sharedVal.Get(p)
						}
						p.FillRect(0, 0, sharedVal.Get(p), 8, RGB(0x10b981))
					}).Width(80).Height(16))
				})

				var h *Headless
				var winOther *Window
				if createOrder == "A-then-B" {
					h = NewHeadless(viewA, HeadlessOptions{ManualClock: true})
					h.do(func() {
						winOther = h.app.OpenWindow(WindowOptions{Width: 100, Height: 100}, viewB)
						winOther.rt.produceFrame(true)
					})
				} else {
					// Open primary window B first, then A second so B precedes A in app.windows.
					h = NewHeadless(viewB, HeadlessOptions{ManualClock: true})
					h.do(func() {
						winOther = h.app.OpenWindow(WindowOptions{Width: 100, Height: 100}, viewA)
						winOther.rt.produceFrame(true)
					})
				}
				defer h.Close()

				var log []string
				hdlA.OnNextFrame(func(time.Time) {
					log = append(log, "A")
					sharedVal.Set(64)
					hdlB.OnNextFrame(func(time.Time) {
						log = append(log, "B-from-A")
					})
				})
				if withExistingB {
					hdlB.OnNextFrame(func(time.Time) {
						log = append(log, "B-old")
					})
				}
				h.Settle()

				// First Advance: MUST run only original batch items, deferring B-from-A regardless
				// of window creation order, while still syncing shared Canvas Value across windows.
				h.Advance(16 * time.Millisecond)
				h.Settle()
				wantLen := 1
				if withExistingB {
					wantLen = 2
				}
				if len(log) != wantLen || slices.Contains(log, "B-from-A") {
					t.Fatalf("first Advance executed wrong batch: %v (must defer B-from-A)", log)
				}
				if drawnA != 64 || drawnB != 64 {
					t.Fatalf("cross-window shared Canvas Value did not sync on first Advance: drawnA=%v drawnB=%v", drawnA, drawnB)
				}

				// Second Advance: deferred B-from-A executes now.
				h.Advance(16 * time.Millisecond)
				if !slices.Contains(log, "B-from-A") || len(log) != wantLen+1 {
					t.Fatalf("second Advance did not execute deferred B-from-A once: %v", log)
				}
				noErrors(t, h)
			})
		}
	}
}

func TestOnNextFrameAdvanceMultiWindowBufferBoundaries(t *testing.T) {
	for _, nWins := range []int{4, 5} {
		t.Run(fmt.Sprintf("%dwindows", nWins), func(t *testing.T) {
			hdls := make([]*Handle, nWins)
			views := make([]View, nWins)
			for i := range nWins {
				idx := i
				id := fmt.Sprintf("w%d", idx)
				views[idx] = newView(func(cx *Cx) Element {
					hdls[idx] = cx.Handle()
					return Div().ID(id).Size(80)
				})
			}
			h := NewHeadless(views[0], HeadlessOptions{ManualClock: true})
			defer h.Close()

			wins := make([]*windowRuntime, nWins)
			wins[0] = h.w
			h.do(func() {
				for i := 1; i < nWins; i++ {
					win := h.app.OpenWindow(WindowOptions{Width: 80, Height: 80}, views[i])
					win.rt.produceFrame(true)
					wins[i] = win.rt
				}
			})

			ran := make([]int, nWins)
			var deferredLastRan int
			for i := range nWins {
				idx := i
				hdls[idx].OnNextFrame(func(time.Time) {
					ran[idx]++
					if idx == 0 {
						hdls[nWins-1].OnNextFrame(func(time.Time) {
							deferredLastRan++
						})
					}
				})
			}
			h.Settle()

			// Tick 1: all nWins (including the 5th window past batchBuf [4] cap) execute;
			// cross-window renewal for window nWins-1 is deferred to tick 2.
			h.Advance(16 * time.Millisecond)
			for i := range nWins {
				if ran[i] != 1 {
					t.Fatalf("tick 1 window %d ran=%d, want 1 (all ran=%v)", i, ran[i], ran)
				}
			}
			if deferredLastRan != 0 {
				t.Fatalf("tick 1 unexpectedly executed cross-window renewal for last window: %d", deferredLastRan)
			}

			// Tick 2: deferred renewal executes once and reuses buffers cleanly.
			h.Advance(16 * time.Millisecond)
			if deferredLastRan != 1 {
				t.Fatalf("tick 2 deferred last-window renewal ran=%d, want 1", deferredLastRan)
			}
			for i, w := range wins {
				if w.frameCallbacks.inDispatch || w.frameCallbacks.dispatching || w.frameFixed {
					t.Fatalf("window %d left dirty post-Advance state: inDispatch=%v dispatching=%v fixed=%v",
						i, w.frameCallbacks.inDispatch, w.frameCallbacks.dispatching, w.frameFixed)
				}
			}
			noErrors(t, h)
		})
	}

	t.Run("5windows_panic_recovery", func(t *testing.T) {
		const nWins = 5
		hdls := make([]*Handle, nWins)
		views := make([]View, nWins)
		for i := range nWins {
			idx := i
			id := fmt.Sprintf("pw%d", idx)
			views[idx] = newView(func(cx *Cx) Element {
				hdls[idx] = cx.Handle()
				return Div().ID(id).Size(80)
			})
		}
		h := NewHeadless(views[0], HeadlessOptions{ManualClock: true})
		defer h.Close()

		wins := make([]*windowRuntime, nWins)
		wins[0] = h.w
		h.do(func() {
			for i := 1; i < nWins; i++ {
				win := h.app.OpenWindow(WindowOptions{Width: 80, Height: 80}, views[i])
				win.rt.produceFrame(true)
				wins[i] = win.rt
			}
		})

		ran := make([]int, nWins)
		var win1Renewed int
		for i := range nWins {
			idx := i
			hdls[idx].OnNextFrame(func(time.Time) {
				if idx == 1 {
					hdls[1].OnNextFrame(func(time.Time) { win1Renewed++ })
					panic("multi-window boom")
				}
				ran[idx]++
			})
		}
		h.Settle()

		var caught any
		h.do(func() {
			defer func() { caught = recover() }()
			h.advanceLocked(16 * time.Millisecond)
		})
		if caught != "multi-window boom" {
			t.Fatalf("caught panic = %v, want multi-window boom", caught)
		}
		if ran[0] != 1 {
			t.Fatalf("window 0 ran=%d, want 1", ran[0])
		}
		for i := 2; i < nWins; i++ {
			if ran[i] != 0 {
				t.Fatalf("remaining window %d executed during panic unwind: ran=%d", i, ran[i])
			}
		}
		for i, w := range wins {
			if w.frameCallbacks.inDispatch || w.frameCallbacks.dispatching || len(w.frameCallbacks.batchBuf) != 0 || w.frameFixed {
				t.Fatalf("window %d corrupted after panic unwind: inDispatch=%v dispatching=%v batchBufLen=%d fixed=%v",
					i, w.frameCallbacks.inDispatch, w.frameCallbacks.dispatching, len(w.frameCallbacks.batchBuf), w.frameFixed)
			}
		}

		// Next Advance executes both window 1's renewal and preserved sibling batches cleanly.
		h.Advance(16 * time.Millisecond)
		if win1Renewed != 1 {
			t.Fatalf("window 1 renewal after panic ran=%d, want 1", win1Renewed)
		}
		for i := 2; i < nWins; i++ {
			if ran[i] != 1 {
				t.Fatalf("sibling window %d preserved batch failed to run on next Advance: ran=%d", i, ran[i])
			}
		}
		noErrors(t, h)
	})
}

func TestOnNextFrameCrossWindowUnmountAndSamePointerRemount(t *testing.T) {
	var showChild Value[bool]
	showChild.Set(true)

	var mainHdl, childHdl, keepHdl *Handle
	var oldChildRuns, newChildRuns, keepRuns int

	mainView := newView(func(cx *Cx) Element {
		mainHdl = cx.Handle()
		return Div().ID("main").Size(120)
	})
	childView := newView(func(cx *Cx) Element {
		childHdl = cx.Handle()
		return Div().ID("child").Width(80).Height(30)
	})
	keepView := newView(func(cx *Cx) Element {
		keepHdl = cx.Handle()
		return Div().ID("keep").Width(80).Height(20)
	})
	panelRoot := newView(func(cx *Cx) Element {
		col := Div().ID("panelRoot").Column().Width(120).Child(Embed(keepView))
		if showChild.Get(cx) {
			col = col.Child(Embed(childView))
		}
		return col
	})

	h := NewHeadless(mainView, HeadlessOptions{ManualClock: true})
	defer h.Close()

	var tr *Tray
	h.do(func() {
		var err error
		tr, err = h.app.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatalf("NewTray: %v", err)
		}
		if err := tr.SetPanel(&TrayPanelOptions{
			Width:      120,
			FitContent: true,
			MinHeight:  20,
			MaxHeight:  200,
			Root:       panelRoot,
		}); err != nil {
			t.Fatalf("SetPanel: %v", err)
		}
		tr.OpenPanel()
	})
	defer func() {
		h.do(func() {
			if tr != nil {
				tr.Close()
			}
		})
	}()
	h.Settle()

	if mainHdl == nil || childHdl == nil || keepHdl == nil {
		t.Fatalf("handles not captured: main=%v child=%v keep=%v", mainHdl != nil, childHdl != nil, keepHdl != nil)
	}

	keepHdl.OnNextFrame(func(time.Time) {
		keepRuns++
	})
	childHdl.OnNextFrame(func(time.Time) {
		oldChildRuns++
	})
	mainHdl.OnNextFrame(func(time.Time) {
		// Unmount childView via synchronous FitContent prepareFitBeforeShow, then
		// remount the EXACT SAME childView pointer and re-open panel twice while
		// tray panel's inDispatch==true. Old child callback in batchBuf MUST NOT
		// resurrect, and OpenPanel resumeFrameCallbacks MUST NOT drain new callback early.
		showChild.Set(false)
		tr.ClosePanel()
		tr.OpenPanel()

		tr.ClosePanel()
		showChild.Set(true)
		tr.OpenPanel()

		childHdl.OnNextFrame(func(time.Time) {
			newChildRuns++
		})
		tr.ClosePanel()
		tr.OpenPanel()
	})
	h.Settle()

	h.Advance(16 * time.Millisecond)
	if oldChildRuns != 0 {
		t.Fatalf("unmounted + same-pointer remounted child resurrected stale callback on tick 1: oldChildRuns=%d", oldChildRuns)
	}
	if keepRuns != 1 {
		t.Fatalf("sibling view callback dropped/skipped during remount: keepRuns=%d, want 1", keepRuns)
	}
	if newChildRuns != 0 {
		t.Fatalf("newly registered child callback ran prematurely on tick 1 (OpenPanel drained during inDispatch?): newChildRuns=%d", newChildRuns)
	}

	h.Advance(16 * time.Millisecond)
	if oldChildRuns != 0 || keepRuns != 1 || newChildRuns != 1 {
		t.Fatalf("tick 2 state = (old=%d keep=%d new=%d), want (0, 1, 1)", oldChildRuns, keepRuns, newChildRuns)
	}
	noErrors(t, h)
}
