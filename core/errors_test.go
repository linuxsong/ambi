package core

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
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
		if p != "batch-panic" || handlerCalls != 0 || app.panicUnwindDepth != 0 || app.postScheduled {
			t.Fatalf("endBatch unwind: panic=%v handlerCalls=%d depth=%d postScheduled=%v", p, handlerCalls, app.panicUnwindDepth, app.postScheduled)
		}

		// Without manually resetting postScheduled, subsequent work must still schedule normally.
		app.pendingOnErrors = nil
		func() {
			defer func() { p = recover() }()
			app.withPhase(phaseBuild, func() {
				app.recordAppError(errors.New("pending-phase"))
				panic("phase-panic")
			})
		}()
		if p != "phase-panic" || handlerCalls != 0 || app.panicUnwindDepth != 0 || app.postScheduled {
			t.Fatalf("withPhase unwind: panic=%v handlerCalls=%d depth=%d postScheduled=%v", p, handlerCalls, app.panicUnwindDepth, app.postScheduled)
		}

		app.pendingOnErrors = nil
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
		if p != "drain-panic" || handlerCalls != 0 || app.panicUnwindDepth != 0 || app.postScheduled {
			t.Fatalf("drainPost unwind: panic=%v handlerCalls=%d depth=%d postScheduled=%v", p, handlerCalls, app.panicUnwindDepth, app.postScheduled)
		}
		// Replace the panicking handler before posting follow-up work; both follow-up and deferred error drain without manual reset.
		followupErrs := 0
		app.OnError(func(error) { followupErrs++ })
		followupRan := false
		app.post(func() { followupRan = true })
		if !followupRan || followupErrs != 1 {
			t.Fatalf("subsequent app.post after unwind: followupRan=%v followupErrs=%d, want true,1", followupRan, followupErrs)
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
		if app.panicUnwindDepth != 0 || app.postScheduled {
			t.Fatalf("unwind leaked depth/ticket: depth=%d postScheduled=%v", app.panicUnwindDepth, app.postScheduled)
		}

		// Clear panicking OnError handler and verify subsequent post triggers sync postHook automatically.
		app.OnError(func(error) { errRan++ })
		autoRan := false
		app.post(func() { autoRan = true })
		if !autoRan || postRan != 1 || errRan != 1 {
			t.Fatalf("auto postHook drain after unwind got autoRan=%v postRan=%d errRan=%d, want true,1,1", autoRan, postRan, errRan)
		}

		// notifyPass.finishOnExit(false) panic unwind also preserves the original panic.
		var pass notifyPass
		pass.app = app
		effRan := 0
		eff := &effectNode{
			scope:     &componentSlot{},
			state:     computedDirty,
			activated: true,
			queueKind: effQueueApp,
			fn: func(*Cx) func() {
				effRan++
				return nil
			},
		}
		pass.effects = []pendingReaction{eff}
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
		hc.win.input.queue.events = append(hc.win.input.queue.events, pendingInput{
			kind: inputKindPointer,
			pointer: PointerEvent{
				Phase:    PointerMove,
				Type:     PointerMouse,
				Primary:  true,
				Position: Point{X: 10, Y: 10},
			},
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

func TestR2PostTicketAndDeferralScopeModelA(t *testing.T) {
	t.Parallel()

	// 1. notifyPass.flushSelectors panic: sync postHook does not override original panic and clears ticket;
	// async postHook wakes once and retains postScheduled=true.
	t.Run("notify_pass_flush_selectors_panic", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"sync", "async"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				defer app.closeApp()
				wakes := 0
				if mode == "sync" {
					app.postHook = func() { wakes++; app.drainPost() }
				} else {
					app.postHook = func() { wakes++ }
				}
				src := NewState(0)
				sel := NewSelector(func(rc ReadContext) int {
					v := src.Get(rc)
					if v == 1 {
						panic("sel-flush-boom")
					}
					return v
				})
				slot := &componentSlot{}
				effRan := 0
				Effect(newCx(app).withScope(slot), func(cx *Cx) func() {
					if sel.Is(cx, 0) {
						effRan++
					}
					return nil
				})
				slot.commitMount(newCx(app))
				effRan = 0

				// Enqueue a peer Effect that must stay deferred when sel panics.
				peerEff := &effectNode{
					scope:     slot,
					state:     computedDirty,
					activated: true,
					queueKind: effQueueApp,
					fn:        func(*Cx) func() { effRan++; return nil },
				}
				pass := newNotifyPass(app)
				pass.effects = []pendingReaction{peerEff}
				pass.selectors = []*selectorCore{&sel.sel}
				sel.sel.queued = true

				src.Set(1)
				var gotPanic any
				func() {
					defer func() { gotPanic = recover() }()
					pass.finishOnExit(true)
				}()
				if gotPanic != "sel-flush-boom" {
					t.Fatalf("panic = %v, want sel-flush-boom", gotPanic)
				}
				if effRan != 0 || wakes != 1 || app.panicUnwindDepth != 0 {
					t.Fatalf("effRan=%d wakes=%d depth=%d", effRan, wakes, app.panicUnwindDepth)
				}
				if mode == "sync" && app.postScheduled {
					t.Fatal("sync postHook must clear postScheduled on unwind")
				}
				if mode == "async" && !app.postScheduled {
					t.Fatal("async postHook must retain postScheduled=true on unwind")
				}
			})
		}
	})

	// 2. notifyPass normal exit with postHook==nil delivers OnError synchronously without setting postScheduled.
	t.Run("notify_pass_normal_exit_nil_posthook_delivers_onerror", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var got []string
		app.OnError(func(err error) { got = append(got, err.Error()) })
		src := NewState(0)
		sel := NewSelector(func(rc ReadContext) int {
			if src.Get(rc) == 1 {
				app.recordAppError(errors.New("sel-normal-err"))
			}
			// Return stable key 0 so the subscribed Effect does not get enqueued.
			return 0
		})
		slot := &componentSlot{}
		Effect(newCx(app).withScope(slot), func(cx *Cx) func() {
			_ = sel.Is(cx, 0)
			return nil
		})
		slot.commitMount(newCx(app))

		pass := newNotifyPass(app)
		pass.selectors = []*selectorCore{&sel.sel}
		sel.sel.queued = true
		src.Set(1)
		pass.finishOnExit(true)
		if len(got) != 1 || got[0] != "sel-normal-err" || app.postScheduled {
			t.Fatalf("got=%v postScheduled=%v", got, app.postScheduled)
		}
	})

	// 3. flushPendingOnErrors callback panic across flushAfterBatch, drainPost, and idle dispatchError
	// must wake an async host with postScheduled=true and drain remaining work cleanly.
	t.Run("flush_pending_on_errors_panic_wakes_async_host", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"flushAfterBatch", "drainPost", "dispatchError"} {
			t.Run(path, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				defer app.closeApp()
				wakes := 0
				app.postHook = func() { wakes++ }
				var seen []string
				throwOnce := true
				app.OnError(func(err error) {
					if throwOnce {
						throwOnce = false
						if path == "dispatchError" {
							app.recordAppError(errors.New("e2"))
						}
						panic("onerr-boom")
					}
					seen = append(seen, err.Error())
				})

				if path == "drainPost" {
					app.post(func() {
						app.recordAppError(errors.New("e1"))
						app.recordAppError(errors.New("e2"))
					})
					// Reset wake counter after initial enqueue wake so we assert the unwind wake directly.
					wakes = 0
				}
				var gotPanic any
				func() {
					defer func() { gotPanic = recover() }()
					switch path {
					case "flushAfterBatch":
						app.Batch(func() {
							app.post(func() { seen = append(seen, "peer-post") })
							app.recordAppError(errors.New("e1"))
							app.recordAppError(errors.New("e2"))
						})
					case "drainPost":
						app.drainPost()
					case "dispatchError":
						app.recordAppError(errors.New("e1"))
					}
				}()
				if gotPanic != "onerr-boom" {
					t.Fatalf("panic = %v, want onerr-boom", gotPanic)
				}
				if wakes != 1 || !app.postScheduled || app.inOnError || app.panicUnwindDepth != 0 {
					t.Fatalf("after panic: wakes=%d postScheduled=%v inOnError=%v depth=%d", wakes, app.postScheduled, app.inOnError, app.panicUnwindDepth)
				}
				app.drainPost()
				if len(seen) == 0 || seen[len(seen)-1] != "e2" {
					t.Fatalf("remaining work not drained: seen=%v", seen)
				}
			})
		}
	})

	// 4. Inside postHook during panicUnwindDepth>0, reporting errors or posting tasks never recurses or overrides panic.
	t.Run("posthook_during_unwind_defers_errors_and_posts", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		hookCalls := 0
		errCalls := 0
		postCalls := 0
		app.OnError(func(error) {
			errCalls++
			panic("never-override")
		})
		app.postHook = func() {
			hookCalls++
			app.RegisterActions(NewAction("", Read))
			app.post(func() { postCalls++ })
		}
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			app.Batch(func() {
				app.post(func() { postCalls++ })
				panic("orig-batch")
			})
		}()
		if gotPanic != "orig-batch" || hookCalls != 1 || errCalls != 0 || postCalls != 0 {
			t.Fatalf("panic=%v hookCalls=%d errCalls=%d postCalls=%d", gotPanic, hookCalls, errCalls, postCalls)
		}
		app.OnError(func(error) { errCalls++ })
		app.drainPost()
		if errCalls != 1 || postCalls != 2 {
			t.Fatalf("after drainPost: errCalls=%d postCalls=%d, want 1,2", errCalls, postCalls)
		}
	})

	// 5. Computed and ReadTracker.{Track,Replace} exitDeferralScope parity on panic and normal exit.
	t.Run("computed_and_tracker_exit_deferral_scope", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		app.postHook = func() { app.drainPost() }
		errCalls := 0
		app.OnError(func(error) {
			errCalls++
			panic("err-override")
		})
		src := NewState(0)
		// Bind src to app.
		_ = src.Get(newCx(app))
		comp := NewComputed(func(rc ReadContext) int {
			if src.Get(rc) == 1 {
				app.recordAppError(errors.New("comp-err"))
				panic("comp-orig")
			}
			return 0
		})
		src.Set(1)
		var p any
		func() {
			defer func() { p = recover() }()
			_ = comp.Peek()
		}()
		if p != "comp-orig" || errCalls != 0 || app.postScheduled {
			t.Fatalf("Computed unwind: panic=%v errCalls=%d postScheduled=%v", p, errCalls, app.postScheduled)
		}

		app.OnError(func(error) { errCalls++ })
		tr := NewReadTracker()
		tr.Track(nil, func(rc ReadContext) { _ = src.Get(rc) })
		app.drainPost()
		errBefore := errCalls
		func() {
			defer func() { p = recover() }()
			tr.Track(nil, func(rc ReadContext) {
				_ = src.Get(rc)
				app.recordAppError(errors.New("track-err"))
				panic("track-orig")
			})
		}()
		if p != "track-orig" || errCalls != errBefore || app.postScheduled {
			t.Fatalf("Track unwind: panic=%v errDelta=%d postScheduled=%v", p, errCalls-errBefore, app.postScheduled)
		}
		func() {
			defer func() { p = recover() }()
			tr.Replace(nil, func(rc ReadContext) {
				_ = src.Get(rc)
				app.recordAppError(errors.New("replace-err"))
				panic("replace-orig")
			})
		}()
		if p != "replace-orig" || errCalls != errBefore || app.postScheduled {
			t.Fatalf("Replace unwind: panic=%v errDelta=%d postScheduled=%v", p, errCalls-errBefore, app.postScheduled)
		}
		// Normal exit flushes accumulated pendingOnErrors.
		tr.Replace(nil, func(rc ReadContext) { _ = src.Get(rc) })
		if errCalls <= errBefore {
			t.Fatalf("normal Replace exit did not flush pendingOnErrors: errBefore=%d errCalls=%d", errBefore, errCalls)
		}
	})

	// 6. Sync postHook trampoline drains post enqueued from OnError tail, caps at maxEffectFlushDepth,
	// and preserves postScheduled=true when postHook is cleared to nil mid-loop.
	t.Run("sync_posthook_trampoline_cap_and_nil_clear", func(t *testing.T) {
		t.Parallel()
		// 6a: single tail post enqueued from OnError runs immediately.
		app := NewApp()
		defer app.closeApp()
		app.postHook = func() { app.drainPost() }
		tailRan := 0
		app.OnError(func(error) {
			app.post(func() { tailRan++ })
		})
		app.post(func() { app.recordAppError(errors.New("trigger-tail")) })
		if tailRan != 1 || app.postScheduled {
			t.Fatalf("trampoline tail: tailRan=%d postScheduled=%v", tailRan, app.postScheduled)
		}

		// 6b: unbounded tail re-enqueue caps at maxEffectFlushDepth, clears all queues, and self-recovers.
		appCap := NewApp()
		defer appCap.closeApp()
		var buf bytes.Buffer
		appCap.stderrOut = &buf
		appCap.postHook = func() { appCap.drainPost() }
		capCount := 0
		appCap.OnError(func(error) {
			capCount++
			appCap.post(func() { appCap.recordAppError(fmt.Errorf("loop-%d", capCount)) })
		})
		appCap.post(func() { appCap.recordAppError(errors.New("seed")) })
		if capCount != maxEffectFlushDepth || !strings.Contains(buf.String(), "effect flush depth exceeded") {
			t.Fatalf("trampoline cap: capCount=%d stderr=%q", capCount, buf.String())
		}
		if len(appCap.postQueue) != 0 || len(appCap.pendingEffects) != 0 || len(appCap.pendingSel) != 0 || appCap.postScheduled {
			t.Fatalf("trampoline cap left residual queues/ticket: post=%d eff=%d sel=%d sched=%v",
				len(appCap.postQueue), len(appCap.pendingEffects), len(appCap.pendingSel), appCap.postScheduled)
		}
		appCap.OnError(nil)
		recovered := false
		appCap.post(func() { recovered = true })
		if !recovered {
			t.Fatal("appCap failed to self-recover after trampoline cap")
		}

		// 6c: clearing postHook to nil mid-trampoline marks postScheduled=true.
		appNil := NewApp()
		defer appNil.closeApp()
		appNil.postHook = func() { appNil.drainPost() }
		appNil.OnError(func(error) {
			appNil.postHook = nil
			appNil.post(func() {})
		})
		appNil.post(func() { appNil.recordAppError(errors.New("clear-hook")) })
		if !appNil.postScheduled {
			t.Fatal("expected postScheduled=true after postHook cleared to nil mid-trampoline")
		}
	})

	// 7. postHook panicking in normal and unwind paths resets inPostHook, panicUnwindDepth, and postScheduled.
	t.Run("posthook_panic_resets_flags", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		app.postHook = func() { panic("hook-boom") }
		var p any
		func() {
			defer func() { p = recover() }()
			app.post(func() {})
		}()
		if p != "hook-boom" || app.inPostHook || app.postScheduled || app.panicUnwindDepth != 0 {
			t.Fatalf("normal postHook panic: p=%v inPost=%v sched=%v depth=%d", p, app.inPostHook, app.postScheduled, app.panicUnwindDepth)
		}
		// Unwind path isolates ordinary postHook panics so the original panic propagates intact.
		var unwindBuf bytes.Buffer
		app.stderrOut = &unwindBuf
		func() {
			defer func() { p = recover() }()
			app.Batch(func() {
				app.post(func() {})
				panic("outer-orig")
			})
		}()
		if p != "outer-orig" {
			t.Fatalf("unwind postHook panic overwrote original: got=%v want=outer-orig", p)
		}
		if app.inPostHook || app.postScheduled || app.panicUnwindDepth != 0 {
			t.Fatalf("unwind postHook panic: inPost=%v sched=%v depth=%d", app.inPostHook, app.postScheduled, app.panicUnwindDepth)
		}
		foundHookErr := false
		for _, entry := range app.errLedger.entries {
			if strings.Contains(entry.Error(), "postHook panic during unwind") {
				foundHookErr = true
			}
		}
		if !foundHookErr || !strings.Contains(unwindBuf.String(), "postHook panic during unwind") {
			t.Fatalf("missing unwind postHook panic diagnostic: ledger=%v stderr=%q", app.errLedger.entries, unwindBuf.String())
		}

		// Unwind path still propagates uncatchable panics (e.g. lifecyclePhaseError) with zero leaked flags.
		uncatchable := lifecyclePhaseError{op: "test", phase: "unwind"}
		app.postHook = func() { panic(uncatchable) }
		func() {
			defer func() { p = recover() }()
			app.Batch(func() {
				app.post(func() {})
				panic("outer-shadowed-by-uncatchable")
			})
		}()
		if p != uncatchable {
			t.Fatalf("uncatchable postHook panic = %T (%v), want %+v", p, p, uncatchable)
		}
		if app.inPostHook || app.postScheduled || app.panicUnwindDepth != 0 {
			t.Fatalf("uncatchable unwind postHook panic leaked flags: inPost=%v sched=%v depth=%d", app.inPostHook, app.postScheduled, app.panicUnwindDepth)
		}

		ran := false
		app.postHook = func() { app.drainPost() }
		app.post(func() { ran = true })
		if !ran {
			t.Fatal("app remained wedged after postHook panics")
		}
	})

	// 8. VerifyReadOnly with independent verifyReadContext performs zero scheduling on Computed and ReadTracker.
	t.Run("verify_readonly_zero_schedule", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		wakes := 0
		app.postHook = func() { wakes++ }
		src := NewState(10)
		comp := NewComputed(func(rc ReadContext) int { return src.Get(rc) * 2 })
		_ = comp.Peek()
		vrc := &verifyReadContext{app: app}
		app.Batch(func() {
			app.post(func() {})
		})
		wakesBefore := wakes
		if got := comp.Get(vrc); got != 20 {
			t.Fatalf("comp.Get(vrc) = %d, want 20", got)
		}
		tr := NewReadTracker()
		tr.Track(vrc, func(rc ReadContext) { _ = src.Get(rc) })
		func() {
			defer func() { _ = recover() }()
			tr.Replace(vrc, func(ReadContext) { panic("ro-boom") })
		}()
		if wakes != wakesBefore {
			t.Fatalf("VerifyReadOnly triggered schedule: before=%d after=%d", wakesBefore, wakes)
		}
	})

	// 9. Registering two Effects back-to-back on an async host coalesces to a single postHook wake.
	t.Run("two_effects_coalesce_single_wake", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		wakes := 0
		app.postHook = func() { wakes++ }
		slot := &componentSlot{mounted: true}
		cx := newCx(app).withScope(slot)
		Effect(cx, func(*Cx) func() { return nil })
		Effect(cx, func(*Cx) func() { return nil })
		if wakes != 1 || len(app.pendingEffects) != 2 {
			t.Fatalf("wakes=%d pendingEffects=%d, want 1,2", wakes, len(app.pendingEffects))
		}
		app.drainPost()
	})

	// 10. Standalone runPaintPhase and textLeaf Measure/Baselines exit app.phase via exitDeferralScope
	// at batchDepth==0 on both normal and panic exits.
	t.Run("paint_and_text_leaf_exit_deferral_scope", func(t *testing.T) {
		t.Parallel()
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: Text("measure-me")})
		defer hc.Close()
		txt := hc.win.pipeline.tree.rootNode()
		if txt == nil || txt.cold == nil || txt.cold.text == nil || txt.cold.text.leaf == nil {
			t.Fatal("missing text leaf")
		}
		leaf := txt.cold.text.leaf
		var seen []string
		hc.app.OnError(func(err error) { seen = append(seen, err.Error()) })
		wakes := 0
		hc.app.postHook = func() { wakes++ }

		// 10a: runPaintPhase normal exit flushes OnError recorded inside beforePaintNode.
		hc.win.pipeline.tree.beforePaintNode = func(*scene.Scene, *RenderNode) {
			hc.app.recordAppError(errors.New("paint-normal-err"))
			if len(seen) != 0 {
				t.Errorf("OnError fired inside phasePaint: %v", seen)
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.win.pipeline.runPaintPhase(txt, hc.app.Theme(), 200, 100, 1)
		if hc.app.phase != phaseIdle || len(seen) != 1 || seen[0] != "paint-normal-err" {
			t.Fatalf("paint normal exit: phase=%v seen=%v", hc.app.phase, seen)
		}

		// 10b: runPaintPhase panic exit wakes async host without synchronous OnError flush.
		wakes = 0
		hc.win.pipeline.tree.beforePaintNode = func(*scene.Scene, *RenderNode) {
			hc.app.recordAppError(errors.New("paint-panic-err"))
			panic("paint-exit-boom")
		}
		hc.win.pipeline.render.visualStale = true
		var p any
		func() {
			defer func() { p = recover() }()
			hc.win.pipeline.runPaintPhase(txt, hc.app.Theme(), 200, 100, 1)
		}()
		if p != "paint-exit-boom" || hc.app.phase != phaseIdle || len(seen) != 1 || wakes != 1 || !hc.app.postScheduled {
			t.Fatalf("paint panic exit: p=%v phase=%v seen=%v wakes=%d sched=%v", p, hc.app.phase, seen, wakes, hc.app.postScheduled)
		}
		hc.win.pipeline.tree.beforePaintNode = nil
		hc.app.drainPost()
		if len(seen) != 2 || seen[1] != "paint-panic-err" {
			t.Fatalf("paint panic deferred error not drained: seen=%v", seen)
		}

		// 10c: textLeaf.Measure normal exit flushes OnError recorded inside leafMeasureHook.
		hc.win.pipeline.tree.leafMeasureHook = func(NodeID, layout.Size[float32], layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			hc.app.recordAppError(errors.New("measure-normal-err"))
			if len(seen) != 2 {
				t.Errorf("OnError fired inside phaseMeasure: %v", seen)
			}
			return layout.Size[float32]{Width: 10, Height: 10}, true
		}
		_ = leaf.Measure(txt.layoutSizeOrZero(), txt.availAnyOrZero())
		if hc.app.phase != phaseIdle || len(seen) != 3 || seen[2] != "measure-normal-err" {
			t.Fatalf("measure normal exit: phase=%v seen=%v", hc.app.phase, seen)
		}

		// 10d: textLeaf.Measure panic exit wakes async host without synchronous OnError flush.
		wakes = 0
		hc.win.pipeline.tree.leafMeasureHook = func(NodeID, layout.Size[float32], layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			hc.app.recordAppError(errors.New("measure-panic-err"))
			panic("measure-exit-boom")
		}
		func() {
			defer func() { p = recover() }()
			_ = leaf.Measure(txt.layoutSizeOrZero(), txt.availAnyOrZero())
		}()
		if hc.app.phase != phaseIdle || len(seen) != 3 || wakes != 1 || !hc.app.postScheduled {
			t.Fatalf("measure panic exit: p=%v phase=%v seen=%v wakes=%d sched=%v", p, hc.app.phase, seen, wakes, hc.app.postScheduled)
		}
		hc.win.pipeline.tree.leafMeasureHook = nil
		hc.app.drainPost()
		if len(seen) != 4 || seen[3] != "measure-panic-err" {
			t.Fatalf("measure panic deferred error not drained: seen=%v", seen)
		}

		_ = leaf.Baselines(txt.layoutSizeOrZero())
		if hc.app.phase != phaseIdle {
			t.Fatalf("phase after textLeaf Baselines = %v, want idle", hc.app.phase)
		}
	})
}

func (n *RenderNode) layoutSizeOrZero() layout.Size[float32] {
	return layout.Size[float32]{Width: n.bounds.Width, Height: n.bounds.Height}
}

func (n *RenderNode) availAnyOrZero() layout.Size[layout.AvailableSpace] {
	return layout.Size[layout.AvailableSpace]{
		Width:  layout.AvailableSpace{Kind: layout.AvailableMaxContent},
		Height: layout.AvailableSpace{Kind: layout.AvailableMaxContent},
	}
}
