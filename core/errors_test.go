package core

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestAppOnErrorDispatchTimingAndStderr(t *testing.T) {
	t.Parallel()

	// Nil App safety.
	var nilApp *App
	nilApp.OnError(func(error) {})
	nilApp.recordAppError(errors.New("ignored"))

	// Zero-window non-headless App: default logs to stderr, OnError receives immediately.
	t.Run("zero_window_stderr_and_immediate_dispatch", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var buf bytes.Buffer
		app.stderrOut = &buf

		app.recordAppError(errors.New("default-stderr-err"))
		if !strings.Contains(buf.String(), "default-stderr-err") {
			t.Fatalf("stderr = %q, want default-stderr-err", buf.String())
		}

		// ErrInvalidInput is recorded in ledger but never triggers OnError or stderr.
		buf.Reset()
		var got []error
		app.OnError(func(err error) { got = append(got, err) })
		app.recordAppError(fmt.Errorf("bad arg: %w", ErrInvalidInput))
		if len(got) != 0 || buf.Len() != 0 {
			t.Fatalf("ErrInvalidInput leaked to handler/stderr: got=%v stderr=%q", got, buf.String())
		}
		if len(app.errLedger.entries) != 2 {
			t.Fatalf("errLedger len = %d, want 2", len(app.errLedger.entries))
		}

		// Idle dispatch runs synchronously.
		app.recordAppError(errors.New("idle-err"))
		if len(got) != 1 || got[0].Error() != "idle-err" {
			t.Fatalf("idle dispatch got = %v, want [idle-err]", got)
		}

		// Inside Batch, error queues until outermost Batch exits without wedging postScheduled.
		app.Batch(func() {
			app.recordAppError(errors.New("batch-err"))
			if len(got) != 1 {
				t.Fatalf("OnError fired inside Batch: %v", got)
			}
		})
		if len(got) != 2 || got[1].Error() != "batch-err" || app.postScheduled {
			t.Fatalf("post-Batch got=%v postScheduled=%v", got, app.postScheduled)
		}

		// Inside drainPost, error waits until phaseDraining exits.
		var inDrainAtCall bool
		app.OnError(func(err error) {
			inDrainAtCall = app.draining || app.phase == phaseDraining
			got = append(got, err)
		})
		app.post(func() {
			app.recordAppError(errors.New("drain-err"))
		})
		app.drainPost()
		if inDrainAtCall || len(got) != 3 || got[2].Error() != "drain-err" {
			t.Fatalf("drainPost dispatch: inDrain=%v got=%v", inDrainAtCall, got)
		}

		// Switching OnError(nil) on non-headless App flushes queued pending errors to stderr.
		buf.Reset()
		app.Batch(func() {
			app.recordAppError(errors.New("flush-on-nil"))
			for range maxErrorLedgerCap {
				app.recordAppError(errors.New("fill"))
			}
			app.OnError(nil)
		})
		if !strings.Contains(buf.String(), "flush-on-nil") || !strings.Contains(buf.String(), "dropped") {
			t.Fatalf("OnError(nil) failed to flush pending/dropped to stderr: %q", buf.String())
		}
		if app.hasPendingOnErrors() {
			t.Fatal("OnError(nil) left pendingOnErrors non-empty")
		}
	})

	// Panic unwinding in withPhase, endBatch, and drainPost may wake the async host via postHook,
	// but R0-DE-1 panicUnwindDepth must block synchronous drainPost re-entry from consuming pendingOnErrors
	// or overwriting the original panic.
	t.Run("panic_unwind_blocks_drain_for_pending_on_errors", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		handlerCalls := 0
		app.postHook = func() { app.drainPost() }
		app.OnError(func(error) {
			handlerCalls++
			panic("override")
		})

		var p any
		func() {
			defer func() { p = recover() }()
			app.Batch(func() {
				app.recordAppError(errors.New("pending-batch"))
				panic("batch-panic")
			})
		}()
		if p != "batch-panic" || handlerCalls != 0 || app.panicUnwindDepth != 0 {
			t.Fatalf("endBatch unwind: panic=%v handlerCalls=%d depth=%d", p, handlerCalls, app.panicUnwindDepth)
		}

		app.pendingOnErrors = nil
		app.postScheduled = false
		func() {
			defer func() { p = recover() }()
			app.withPhase(phaseBuild, func() {
				app.recordAppError(errors.New("pending-phase"))
				panic("phase-panic")
			})
		}()
		if p != "phase-panic" || handlerCalls != 0 || app.panicUnwindDepth != 0 {
			t.Fatalf("withPhase unwind: panic=%v handlerCalls=%d depth=%d", p, handlerCalls, app.panicUnwindDepth)
		}

		app.pendingOnErrors = nil
		app.postScheduled = false
		app.postHook = nil
		app.post(func() {
			app.recordAppError(errors.New("pending-drain"))
			panic("drain-panic")
		})
		app.postHook = func() { app.drainPost() }
		func() {
			defer func() { p = recover() }()
			app.drainPost()
		}()
		if p != "drain-panic" || handlerCalls != 0 || app.panicUnwindDepth != 0 {
			t.Fatalf("drainPost unwind: panic=%v handlerCalls=%d depth=%d", p, handlerCalls, app.panicUnwindDepth)
		}
	})

	// VerifyReadOnly blocks recordAppError and reportWindowError completely.
	t.Run("verify_read_only_suppressed", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		calls := 0
		app.OnError(func(error) { calls++ })
		app.withPhase(phaseVerifyReadOnly, func() {
			app.recordAppError(errors.New("vo-err"))
		})
		if calls != 0 || len(app.errLedger.entries) != 0 {
			t.Fatalf("VerifyReadOnly leaked error: calls=%d ledger=%v", calls, app.errLedger.entries)
		}
	})
}

func TestAppOnErrorBudgetTruncationAndPanicRecovery(t *testing.T) {
	t.Parallel()

	// Reentrant OnError exceeding 256 per-turn budget truncates cleanly with terminal diagnostic.
	t.Run("reentrant_budget_exceeded_truncates", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var buf bytes.Buffer
		app.stderrOut = &buf
		hookCalls := 0
		app.postHook = func() { hookCalls++ }
		calls := 0
		app.OnError(func(error) {
			calls++
			// Re-entering while inOnError must never invoke postHook.
			app.recordAppError(fmt.Errorf("reenter-%d", calls))
		})
		app.recordAppError(errors.New("seed"))
		if calls != maxOnErrorDrainPerTurn {
			t.Fatalf("calls = %d, want %d", calls, maxOnErrorDrainPerTurn)
		}
		if hookCalls != 0 {
			t.Fatalf("reentrant OnError called postHook %d times", hookCalls)
		}
		if app.hasPendingOnErrors() {
			t.Fatal("budget truncation left dangling pendingOnErrors")
		}
		if !strings.Contains(buf.String(), "OnError queue/budget") {
			t.Fatalf("expected terminal budget diagnostic on stderr, got %q", buf.String())
		}
		if app.errLedger.dropped == 0 {
			t.Fatalf("expected errorLedger overflow drop count > 0, got %d", app.errLedger.dropped)
		}
	})

	// OnError callback panic pops the failing entry, resets inOnError, preserves remaining queue, and rethrows.
	t.Run("callback_panic_preserves_remaining_queue", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var seen []string
		throwFirst := true
		app.OnError(func(err error) {
			if throwFirst {
				throwFirst = false
				panic("handler-boom")
			}
			seen = append(seen, err.Error())
		})
		var panicked any
		func() {
			defer func() { panicked = recover() }()
			app.Batch(func() {
				app.recordAppError(errors.New("e1"))
				app.recordAppError(errors.New("e2"))
			})
		}()
		if panicked != "handler-boom" {
			t.Fatalf("panic = %v, want handler-boom", panicked)
		}
		if app.inOnError {
			t.Fatal("inOnError not reset after handler panic")
		}
		if len(app.pendingOnErrors) != 1 || app.pendingOnErrors[0].Error() != "e2" {
			t.Fatalf("remaining queue = %v, want [e2]", app.pendingOnErrors)
		}
		app.flushPendingOnErrors()
		if len(seen) != 1 || seen[0] != "e2" {
			t.Fatalf("subsequent flush seen = %v, want [e2]", seen)
		}
	})

	// drainPendingEffects clears runaway queues before invoking OnError (even if OnError panics).
	t.Run("drain_pending_effects_clears_before_on_error", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		s := NewState(0)
		slot := &componentSlot{}
		cx := newCx(app)
		Effect(cx.withScope(slot), func(ecx *Cx) func() {
			s.Set(s.Get(ecx) + 1)
			return nil
		})
		slot.commitMount(cx)
		app.OnError(func(err error) {
			if len(app.pendingEffects) != 0 || len(app.pendingSel) != 0 {
				t.Errorf("runaway queues not cleared before OnError: effects=%d sel=%d", len(app.pendingEffects), len(app.pendingSel))
			}
			panic("on-error-after-overflow")
		})
		s.Set(1)
		func() {
			defer func() { _ = recover() }()
			app.drainPost()
		}()
		if len(app.pendingEffects) != 0 {
			t.Fatalf("pendingEffects leaked after panic: %d", len(app.pendingEffects))
		}
	})
}

func TestHeadlessLedgerIsolationAndWindowClose(t *testing.T) {
	t.Parallel()

	app := NewApp()
	defer app.closeApp()
	var buf bytes.Buffer
	app.stderrOut = &buf

	w1 := newOracleHeadless(t, corebridge.HeadlessConfig{App: app, Root: Text("w1")})
	w2 := newOracleHeadless(t, corebridge.HeadlessConfig{App: app, Root: Text("w2")})
	defer w2.Close()

	// Headless suppresses default stderr logging.
	app.recordAppError(errors.New("app-err-shared"))
	w1.win.reportWindowError(errors.New("win1-only-err"))
	if buf.Len() != 0 {
		t.Fatalf("headless app should suppress default stderr, got %q", buf.String())
	}
	// reportWindowError must not double-write into app.errLedger.
	if len(app.errLedger.entries) != 1 || app.errLedger.entries[0].Error() != "app-err-shared" {
		t.Fatalf("app.errLedger polluted by window error: %v", app.errLedger.entries)
	}
	if len(w1.win.errLedger.entries) != 1 || w1.win.errLedger.entries[0].Error() != "win1-only-err" {
		t.Fatalf("w1.errLedger mismatch: %v", w1.win.errLedger.entries)
	}

	// Overflow window ledger beyond 256 and confirm dropped summary error appears.
	for i := range maxErrorLedgerCap {
		w1.win.reportWindowError(fmt.Errorf("flood-%d", i))
	}
	errs := w1.Errors()
	last := errs[len(errs)-1].Error()
	if !strings.Contains(last, "1 diagnostic error(s) dropped") {
		t.Fatalf("expected dropped summary error, got last=%q", last)
	}

	// Closing w1 freezes w1 snapshot and clears only w1 ledger, leaving shared app.errLedger intact for w2.
	w1.Close()
	if len(w1.win.errLedger.entries) != 0 || w1.win.errLedger.dropped != 0 {
		t.Fatal("w1.Close did not reset w1.errLedger")
	}
	if len(app.errLedger.entries) != 1 {
		t.Fatalf("w1.Close wiped shared app.errLedger: %v", app.errLedger.entries)
	}
	foundSharedInW2 := false
	for _, err := range w2.Errors() {
		if err.Error() == "app-err-shared" {
			foundSharedInW2 = true
		}
	}
	if !foundSharedInW2 {
		t.Fatalf("w2 lost shared app.errLedger after w1.Close: %v", w2.Errors())
	}
	// Snapshot survives after close.
	if !strings.Contains(w1.Errors()[len(w1.Errors())-1].Error(), "1 diagnostic error(s) dropped") {
		t.Fatal("w1 closed snapshot lost dropped summary error")
	}

	// Headless OnError(nil) suppresses stderr flush; reportWindowError guards VerifyReadOnly & ErrInvalidInput.
	buf.Reset()
	w2.app.OnError(func(error) {})
	w2.app.Batch(func() {
		w2.app.recordAppError(errors.New("headless-nil-suppressed"))
		w2.app.OnError(nil)
	})
	if buf.Len() != 0 {
		t.Fatalf("headless OnError(nil) leaked to stderr: %q", buf.String())
	}

	winCalls := 0
	w2.app.OnError(func(error) { winCalls++ })
	w2.app.withPhase(phaseVerifyReadOnly, func() {
		w2.win.reportWindowError(errors.New("win-vo-err"))
	})
	w2.win.reportWindowError(fmt.Errorf("bad win arg: %w", ErrInvalidInput))
	if winCalls != 0 {
		t.Fatalf("reportWindowError leaked VerifyReadOnly/ErrInvalidInput to OnError: %d", winCalls)
	}

	// Overflow App ledger beyond 256 and verify closeApp clears all error state.
	for i := range maxErrorLedgerCap + 1 {
		app.recordAppError(fmt.Errorf("app-flood-%d", i))
	}
	if app.errLedger.dropped == 0 {
		t.Fatalf("expected app.errLedger.dropped > 0, got %d", app.errLedger.dropped)
	}
	app.closeApp()
	if len(app.errLedger.entries) != 0 || app.errLedger.dropped != 0 || app.onError != nil || len(app.pendingOnErrors) != 0 || app.pendingOnErrorDropped != 0 {
		t.Fatal("closeApp did not clear app error state")
	}
}

func TestOnErrorReentrantPopAndPhaseDrainingAndUnwindGuard(t *testing.T) {
	t.Parallel()

	// R0-P0-1: calling App.OnError(nil) inside OnError never panics or prints "ambi: <nil>".
	t.Run("reentrant_set_nil_no_nil_stderr_or_panic", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var buf bytes.Buffer
		app.stderrOut = &buf
		calls := 0
		app.OnError(func(err error) {
			calls++
			if calls == 1 {
				app.OnError(nil)
			}
		})
		app.Batch(func() {
			app.recordAppError(errors.New("first-err"))
			app.recordAppError(errors.New("second-err"))
		})
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
		if strings.Contains(buf.String(), "<nil>") {
			t.Fatalf("OnError(nil) printed <nil> to stderr: %q", buf.String())
		}
		if !strings.Contains(buf.String(), "second-err") {
			t.Fatalf("OnError(nil) dropped unconsumed second-err: %q", buf.String())
		}
		if app.hasPendingOnErrors() {
			t.Fatal("pendingOnErrors not cleared after OnError(nil)")
		}
	})

	// R0-P0-1: calling Close() inside OnError stops draining remaining queue cleanly without panic.
	t.Run("reentrant_close_breaks_drain_loop", func(t *testing.T) {
		t.Parallel()
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: Text("x")})
		calls := 0
		hc.app.OnError(func(error) {
			calls++
			hc.Close()
		})
		hc.app.Batch(func() {
			hc.app.recordAppError(errors.New("e1"))
			hc.app.recordAppError(errors.New("e2"))
		})
		if calls != 1 {
			t.Fatalf("calls = %d, want 1 (break after closeApp)", calls)
		}
	})

	// Entering a non-idle state mid-drain hits the !canContinueOnErrorDrain() break without dropping remaining items.
	t.Run("reentrant_non_idle_breaks_drain_loop", func(t *testing.T) {
		t.Parallel()
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: Text("ni")})
		defer hc.Close()
		var seen []string
		hc.app.OnError(func(err error) {
			seen = append(seen, err.Error())
			if len(seen) == 1 {
				hc.win.pipeline.producingFrame = true
			}
		})
		hc.app.Batch(func() {
			hc.app.recordAppError(errors.New("e1"))
			hc.app.recordAppError(errors.New("e2"))
		})
		if len(seen) != 1 || len(hc.app.pendingOnErrors) != 1 || hc.app.pendingOnErrors[0].Error() != "e2" {
			t.Fatalf("mid-drain break mismatch: seen=%v pending=%v", seen, hc.app.pendingOnErrors)
		}
		hc.win.pipeline.producingFrame = false
		hc.app.flushPendingOnErrors()
		if len(seen) != 2 || seen[1] != "e2" {
			t.Fatalf("remaining error after break not drained: seen=%v", seen)
		}
	})

	// R0-P1-1: reporting inside withPhase(phaseDraining) never wedges postScheduled=true.
	t.Run("phase_draining_does_not_wedge_post_scheduled", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		app.postHook = func() { app.drainPost() }
		var seen []string
		app.OnError(func(err error) { seen = append(seen, err.Error()) })
		app.withPhase(phaseDraining, func() {
			app.recordAppError(errors.New("during-draining"))
			if app.postScheduled {
				t.Error("postScheduled became true during phaseDraining for OnError-only queue")
			}
		})
		if len(seen) != 1 || seen[0] != "during-draining" || app.postScheduled {
			t.Fatalf("after phaseDraining seen=%v postScheduled=%v", seen, app.postScheduled)
		}
		ran := false
		app.post(func() { ran = true })
		if !ran {
			t.Fatal("subsequent app.post failed to run after phaseDraining error")
		}
	})

	// R0-DE-1: synchronous postHook calling drainPost during panic unwind never overwrites the original panic.
	t.Run("panic_unwind_guard_blocks_sync_posthook_reentry", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		app.postHook = func() { app.drainPost() }
		postRan := 0
		errRan := 0
		app.OnError(func(error) {
			errRan++
			panic("handler-override")
		})
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			app.Batch(func() {
				app.post(func() { postRan++ })
				app.recordAppError(errors.New("deferred-err"))
				panic("original")
			})
		}()
		if gotPanic != "original" {
			t.Fatalf("panic = %v, want original", gotPanic)
		}
		if postRan != 0 || errRan != 0 {
			t.Fatalf("drainPost reentered during unwind: postRan=%d errRan=%d", postRan, errRan)
		}
		if app.panicUnwindDepth != 0 {
			t.Fatalf("panicUnwindDepth leaked: %d", app.panicUnwindDepth)
		}

		// Clear panicking OnError handler and verify queued work drains normally afterwards.
		app.OnError(func(error) { errRan++ })
		app.drainPost()
		if postRan != 1 || errRan != 1 {
			t.Fatalf("explicit drainPost after unwind got postRan=%d errRan=%d, want 1,1", postRan, errRan)
		}

		// notifyPass.finishOnExit(false) panic unwind also preserves the original panic.
		var pass notifyPass
		pass.app = app
		effRan := 0
		eff := &effectNode{
			scope:     &componentSlot{},
			state:     computedDirty,
			activated: true,
			queued:    true,
			fn: func(*Cx) func() {
				effRan++
				return nil
			},
		}
		pass.effects = []*effectNode{eff}
		var selPanic any
		func() {
			defer func() { selPanic = recover() }()
			completed := false
			defer func() { pass.finishOnExit(completed) }()
			panic("sel-original")
		}()
		if selPanic != "sel-original" {
			t.Fatalf("finishOnExit panic = %v, want sel-original", selPanic)
		}
		if effRan != 0 || app.panicUnwindDepth != 0 {
			t.Fatalf("finishOnExit unwind ran effect early or leaked depth: effRan=%d depth=%d", effRan, app.panicUnwindDepth)
		}
		app.drainPost()
		if effRan != 1 {
			t.Fatalf("effect after finishOnExit unwind did not drain: effRan=%d", effRan)
		}
	})

	// producingFrame=true with batchDepth=0 defers OnError until frame finishes.
	t.Run("producing_frame_defers_on_error", func(t *testing.T) {
		t.Parallel()
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: Text("pf")})
		defer hc.Close()
		var got []string
		hc.app.OnError(func(err error) { got = append(got, err.Error()) })
		hc.win.pipeline.producingFrame = true
		hc.app.recordAppError(errors.New("during-producing"))
		if len(got) != 0 {
			t.Fatalf("OnError fired while producingFrame=true: %v", got)
		}
		hc.win.pipeline.producingFrame = false
		hc.app.flushPendingOnErrors()
		if len(got) != 1 || got[0] != "during-producing" {
			t.Fatalf("after producingFrame=false got = %v", got)
		}
	})

	// Inactive window with REAL queued pending input must not spin Settle(), and drains when reactivated.
	t.Run("inactive_window_with_real_pending_input_does_not_spin_settle", func(t *testing.T) {
		t.Parallel()
		moveCalls := 0
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().Width(80).Height(40).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerMove {
						moveCalls++
					}
					return true
				}),
		})
		defer hc.Close()
		hc.win.input.queue.events = append(hc.win.input.queue.events, PointerEvent{
			Phase:    PointerMove,
			Type:     PointerMouse,
			Primary:  true,
			Position: Point{X: 10, Y: 10},
		})
		hc.win.active = false
		if hc.hasPendingSettleWork() {
			t.Fatal("hasPendingSettleWork must ignore undrainable pending input while inactive")
		}
		before := hc.Counters()
		hc.Settle()
		if hc.Counters() != before || moveCalls != 0 {
			t.Fatalf("inactive Settle spun or drained: before=%+v after=%+v moveCalls=%d", before, hc.Counters(), moveCalls)
		}
		hc.win.active = true
		hc.Settle()
		if moveCalls != 1 {
			t.Fatalf("reactivated Settle did not drain queued pending input: moveCalls=%d", moveCalls)
		}
	})
}

func TestHeadlessCloseRebuildsDirtyIDsAndSettleRejectsExtDraining(t *testing.T) {
	t.Parallel()

	// Dirty idIndex with duplicate IDs must rebuild during Close and remain in frozen Errors().
	hcDup := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			Div().ID("dup-close").Style(NewStyle().Width(10).Height(10).Build()),
			Div().ID("dup-close").Style(NewStyle().Width(10).Height(10).Build()),
		),
	})
	hcDup.win.pipeline.tree.ids.dirty = true
	hcDup.win.pipeline.tree.ids.duplicateErrors = nil
	hcDup.Close()
	foundDup := false
	for _, err := range hcDup.Errors() {
		if strings.Contains(err.Error(), `duplicate id "dup-close"`) {
			foundDup = true
		}
	}
	if !foundDup {
		t.Fatalf("Close did not rebuild dirty idIndex duplicateErrors: %v", hcDup.Errors())
	}

	// Settle() called inside AppBridge.Post (drainExternalPosts) fails fast with lifecyclePhaseError.
	hcExt := newOracleHeadless(t, corebridge.HeadlessConfig{Root: Text("ext")})
	defer hcExt.Close()
	ran := false
	var gotPanic any
	corebridge.AppBridge(hcExt.app).Post(func() {
		ran = true
		defer func() { gotPanic = recover() }()
		hcExt.Settle()
	})
	hcExt.app.drainExternalPosts()
	if !ran {
		t.Fatal("external post callback did not execute")
	}
	if _, ok := gotPanic.(lifecyclePhaseError); !ok {
		t.Fatalf("Settle during extDraining panic = %T (%v), want lifecyclePhaseError", gotPanic, gotPanic)
	}
}
