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

	// Panic unwinding in withPhase, endBatch, and drainPost must not schedule pendingOnErrors.
	t.Run("panic_unwind_does_not_schedule_pending_on_errors", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		hookCalls := 0
		app.postHook = func() { hookCalls++ }
		app.OnError(func(error) {})

		func() {
			defer func() { _ = recover() }()
			app.Batch(func() {
				app.recordAppError(errors.New("pending-batch"))
				panic("batch-panic")
			})
		}()
		if hookCalls != 0 {
			t.Fatalf("endBatch panic unwind invoked postHook %d times for pendingOnErrors", hookCalls)
		}

		hookCalls = 0
		app.pendingOnErrors = nil
		func() {
			defer func() { _ = recover() }()
			app.withPhase(phaseBuild, func() {
				app.recordAppError(errors.New("pending-phase"))
				panic("phase-panic")
			})
		}()
		if hookCalls != 0 {
			t.Fatalf("withPhase panic unwind invoked postHook %d times for pendingOnErrors", hookCalls)
		}

		app.pendingOnErrors = nil
		app.post(func() {
			app.recordAppError(errors.New("pending-drain"))
			panic("drain-panic")
		})
		// Reset after app.post because posting while idle schedules the drain itself.
		hookCalls = 0
		func() {
			defer func() { _ = recover() }()
			app.drainPost()
		}()
		if hookCalls != 0 {
			t.Fatalf("drainPost panic unwind invoked postHook %d times for pendingOnErrors", hookCalls)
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
}
