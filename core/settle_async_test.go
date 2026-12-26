package core

import (
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestSettleBoundedDrainNoSpuriousFrameBurn(t *testing.T) {
	// 1. Multiple pure microtask batches that do not dirty the tree drain before touching framesLeft.
	hc := newAsyncTestHeadless(t, Div(), nil)
	r0 := hc.Counters().Renders
	steps := 0
	var chain func()
	chain = func() {
		steps++
		if steps < 40 {
			hc.win.Post(func(*Cx) { chain() })
		}
	}
	hc.win.Post(func(*Cx) { chain() })
	hc.Settle()
	if steps != 40 {
		t.Fatalf("steps = %d, want 40", steps)
	}
	if hc.Counters().Renders != r0 {
		t.Fatalf("pure non-dirtying microtasks burned renders: %d -> %d", r0, hc.Counters().Renders)
	}

	// 2. Runaway self-reposting external queue hits bounded 64-iteration drain cap and reports explicit error (§0.0 #12).
	hcRunaway := newAsyncTestHeadless(t, Div(), nil)
	var selfPost func(*Cx)
	selfPost = func(*Cx) {
		hcRunaway.win.Post(selfPost)
	}
	hcRunaway.win.Post(selfPost)
	hcRunaway.Settle()
	foundDrainErr := false
	for _, err := range hcRunaway.Errors() {
		if errors.Is(err, errHeadlessSettleDrainExceeded) {
			foundDrainErr = true
		}
	}
	if !foundDrainErr {
		t.Fatalf("expected errHeadlessSettleDrainExceeded, got %v", hcRunaway.Errors())
	}
}

func TestSettleAsyncTimerReuseTimeoutAndBoundaryRecheck(t *testing.T) {
	// 1. Sequential timer reuse across two async Settle calls (same *time.Timer, no stale tick) and Close clears it.
	hc := newAsyncTestHeadless(t, Div(), nil)
	hc.settleAsyncTimeout = 2 * time.Second

	startDelayedTask := func(key string, delay time.Duration, out *int) {
		hc.win.Run(func(cx *Cx) {
			cx.Task(key, func(ctx TaskContext) func(*Cx) {
				time.Sleep(delay)
				return func(*Cx) { *out++ }
			})
		})
	}

	doneCount := 0
	startDelayedTask("t1", 5*time.Millisecond, &doneCount)
	hc.Settle()
	firstTimer := hc.settleTimer
	if firstTimer == nil || doneCount != 1 {
		t.Fatalf("first async Settle: timer=%v done=%d", firstTimer, doneCount)
	}

	startDelayedTask("t2", 5*time.Millisecond, &doneCount)
	hc.Settle()
	if hc.settleTimer != firstTimer || doneCount != 2 {
		t.Fatalf("second async Settle did not reuse settleTimer: same=%v done=%d", hc.settleTimer == firstTimer, doneCount)
	}

	// 2. High-frequency progress does NOT reset the total deadline; timeout reports named error WITHOUT canceling task (§0.0 #12).
	hc.settleAsyncTimeout = 35 * time.Millisecond
	gate := make(chan struct{})
	var taskCanceled atomic.Bool
	var taskFinished atomic.Bool
	hc.win.Run(func(cx *Cx) {
		cx.Task("slow-progress", func(ctx TaskContext) func(*Cx) {
			ticker := time.NewTicker(4 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-gate:
					taskFinished.Store(true)
					return nil
				case <-ctx.Done():
					taskCanceled.Store(true)
					return nil
				case <-ticker.C:
					ctx.UpdateLatest(func(*Cx) {})
				}
			}
		})
	})

	start := time.Now()
	hc.Settle()
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("Settle timeout took too long: %v (progress may have reset deadline)", elapsed)
	}
	foundTimeout := false
	for _, err := range hc.Errors() {
		if errors.Is(err, errHeadlessSettleTimeout) {
			foundTimeout = true
		}
	}
	if !foundTimeout {
		t.Fatalf("expected errHeadlessSettleTimeout, got %v", hc.Errors())
	}
	if taskCanceled.Load() {
		t.Fatal("Settle timeout must NOT cancel background tasks")
	}

	// Releasing gate allows the uncanceled task to complete cleanly on a follow-up Settle.
	hc.settleAsyncTimeout = 2 * time.Second
	close(gate)
	hc.Settle()
	if !taskFinished.Load() || hc.win.async.pending.Load() != 0 {
		t.Fatalf("uncanceled task did not finish after gate release: finished=%v pending=%d", taskFinished.Load(), hc.win.async.pending.Load())
	}

	// Close stops and clears settleTimer.
	hc.Close()
	if hc.settleTimer != nil {
		t.Fatal("hc.Close() must nil out settleTimer")
	}

	// 3. Final re-check at deadline boundary (D3612): run inside a deterministic
	//    testing/synctest virtual-clock bubble so pending drops to 0 WITHOUT
	//    signaling extWakeCh strictly before the timer fires, guaranteeing
	//    case <-timer.C: hits if hc.settleAsyncDone(hitLimit, aborted) { return }
	//    with zero wall-clock jitter.
	synctest.Test(t, func(t *testing.T) {
		hcEdge := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Div(),
			Width:                200,
			Height:               120,
			Scale:                1,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcEdge.Close()
		hcEdge.settleAsyncTimeout = 20 * time.Millisecond
		hcEdge.win.async.pending.Add(1)
		go func() {
			time.Sleep(5 * time.Millisecond)
			hcEdge.win.async.pending.Add(-1)
		}()
		hcEdge.Settle()
		if hcEdge.win.async.pending.Load() != 0 {
			t.Fatalf("edge pending = %d, want 0", hcEdge.win.async.pending.Load())
		}
		for _, err := range hcEdge.Errors() {
			if errors.Is(err, errHeadlessSettleTimeout) {
				t.Fatalf("unexpected false-positive timeout error: %v", err)
			}
		}
	})

	// 4. Pre-enqueued wall timer callback hitting timer limit propagates hitLimit to Settle.
	dirty := NewState(0)
	futureFired := false
	var hcWall *headlessCore
	hcWall = newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
		v := dirty.Get(cx)
		if v > 0 && !IsVerifyReadOnly(cx) {
			hcWall.win.timers.stopWallDriver()
			time.Sleep(12 * time.Millisecond)
		}
		return Div()
	}), nil)
	first := true
	var storm func(*Cx)
	storm = func(cx *Cx) {
		if first {
			first = false
			dirty.Set(1)
			cx.After(4*time.Millisecond, func(*Cx) { futureFired = true })
		}
		cx.After(0, storm)
	}
	hcWall.win.pipeline.tree.baseCx().After(0, storm)
	// Force the 0ms wall timer goroutine to enqueue runWallTimerCallback BEFORE Settle runs.
	waitUntil(t, 2*time.Second, func() bool {
		return hcWall.app.hasPendingExternalPostOrDraining()
	}, "wall timer callback pre-enqueued")
	hcWall.Settle()
	if futureFired {
		t.Fatal("pre-enqueued wall timer hitLimit must suppress future timer during Settle")
	}
	hcWall.Frame()
	if !futureFired {
		t.Fatal("preserved future timer must fire on follow-up Frame")
	}

	// 5. SettleSync drains synchronous work without blocking on in-flight background tasks.
	hcSync := newAsyncTestHeadless(t, Div(), nil)
	syncGate := make(chan struct{})
	syncPostRan := false
	hcSync.win.Run(func(cx *Cx) {
		cx.Task("blocked", func(ctx TaskContext) func(*Cx) {
			select {
			case <-syncGate:
			case <-ctx.Done():
			}
			return nil
		})
	})
	hcSync.win.Post(func(*Cx) { syncPostRan = true })
	hcSync.SettleSync()
	if !syncPostRan || hcSync.win.async.pending.Load() != 1 {
		t.Fatalf("SettleSync: syncPostRan=%v pending=%d, want true/1", syncPostRan, hcSync.win.async.pending.Load())
	}
	close(syncGate)
	hcSync.Settle()
	if hcSync.win.async.pending.Load() != 0 {
		t.Fatalf("pending = %d after Settle, want 0", hcSync.win.async.pending.Load())
	}
}

func TestSettleAfterTimerLimitSharesFrameBudget(t *testing.T) {
	runScenario := func(t *testing.T, runawayAfter64 bool) (renders int, errs []error) {
		t.Helper()
		tick := NewState(0)
		var storm func(*Cx)
		storm = func(cx *Cx) {
			cx.After(0, storm)
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			ManualClock:          true,
			Width:                200,
			Height:               120,
			Scale:                1,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				v := tick.Get(cx)
				if v == 0 {
					return Div()
				}
				return Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(mcx *Cx) {
						// On frame 62 (maxHeadlessSettleFrames-2), arm a 0ms timer storm so
						// frame 63 hits the timer limit with exactly 1 frame left in framesLeft.
						if v == maxHeadlessSettleFrames-2 {
							mcx.After(0, storm)
						}
						if runawayAfter64 || v < maxHeadlessSettleFrames {
							tick.Set(v + 1)
						}
					}}
				}).Key(strconv.Itoa(v))
			}),
		})
		defer hc.Close()

		r0 := hc.Counters().Renders
		tick.Set(1)
		hc.Settle()
		return int(hc.Counters().Renders - r0), hc.Errors()
	}

	// 1. After 63 frames + timer-limit hit, continued dirtying aborts at total 64 frames with max-frame error.
	t.Run("shared_budget_aborts_at_64_frames", func(t *testing.T) {
		renders, errs := runScenario(t, true)
		if renders > maxHeadlessSettleFrames {
			t.Fatalf("total renders = %d, must not exceed %d", renders, maxHeadlessSettleFrames)
		}
		if renders != maxHeadlessSettleFrames {
			t.Fatalf("total renders = %d, want exact %d", renders, maxHeadlessSettleFrames)
		}
		foundMaxFrames := false
		for _, err := range errs {
			if strings.Contains(err.Error(), "Settle exceeded maximum of 64 frames") {
				foundMaxFrames = true
			}
		}
		if !foundMaxFrames {
			t.Fatalf("expected Settle exceeded maximum of 64 frames error, got %v", errs)
		}
	})

	// 2. After 63 frames + timer-limit hit, a single final converging frame finishes cleanly at 64 frames with no max-frame error.
	t.Run("shared_budget_converges_cleanly_at_64_frames", func(t *testing.T) {
		renders, errs := runScenario(t, false)
		if renders != maxHeadlessSettleFrames {
			t.Fatalf("total renders = %d, want exact %d", renders, maxHeadlessSettleFrames)
		}
		for _, err := range errs {
			if strings.Contains(err.Error(), "Settle exceeded maximum of 64 frames") {
				t.Fatalf("unexpected max-frame error on converging 64th frame: %v", errs)
			}
		}
	})
}
