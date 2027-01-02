package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	// ErrUnsupported is returned when the platform or handle does not support
	// the requested operation or format.
	ErrUnsupported = platform.ErrUnsupported
	// ErrUnavailable is returned when runtime prerequisites are absent or the
	// target context, window, or application is no longer accepting operations.
	ErrUnavailable = platform.ErrUnavailable
	// ErrCanceled is returned when an asynchronous operation is canceled before
	// completion.
	ErrCanceled = platform.ErrCanceled
	// ErrDataTooLarge is returned when a payload exceeds framework or platform
	// size limits.
	ErrDataTooLarge = platform.ErrDataTooLarge
	// ErrPermissionDenied is returned when the host denies access to a resource.
	ErrPermissionDenied = errors.New("core: permission denied")

	errSecureMultiLine = errors.New("core: EditableText cannot combine Secure with MultiLine")
)

const (
	maxErrorLedgerCap      = 256
	maxOnErrorDrainPerTurn = 256
)

type errorLedger struct {
	entries []error
	dropped int
}

func (l *errorLedger) record(err error) {
	if l == nil || err == nil {
		return
	}
	if len(l.entries) < maxErrorLedgerCap {
		l.entries = append(l.entries, err)
		return
	}
	l.dropped++
}

func (l *errorLedger) reset() {
	if l == nil {
		return
	}
	clear(l.entries)
	l.entries = nil
	l.dropped = 0
}

var bgStderrMu sync.Mutex

type lockedStderrWriter struct {
	app *App
}

func (w lockedStderrWriter) Write(p []byte) (int, error) {
	bgStderrMu.Lock()
	defer bgStderrMu.Unlock()
	out := io.Writer(os.Stderr)
	if w.app != nil && w.app.stderrOut != nil {
		out = w.app.stderrOut
	}
	return out.Write(p)
}

func (a *App) stderrWriter() io.Writer {
	return lockedStderrWriter{app: a}
}

func (a *App) setStderrOut(w io.Writer) {
	if a == nil {
		return
	}
	bgStderrMu.Lock()
	a.stderrOut = w
	bgStderrMu.Unlock()
}

func (a *App) hasHeadlessWindow() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && w.headless {
			return true
		}
	}
	return false
}

func (a *App) hasAnyWindowProducingFrame() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && w.pipeline != nil && w.pipeline.producingFrame {
			return true
		}
	}
	return false
}

func (a *App) hasAnyWindowDrainingTimers() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && w.timers.draining {
			return true
		}
	}
	return false
}

func (a *App) hasAnyWindowInRun() bool {
	return a != nil && a.windowRunDepth > 0
}

func (a *App) hasAnyWindowEngineBusy() bool {
	return a.hasAnyWindowProducingFrame() || a.hasAnyWindowDrainingTimers() || a.hasAnyWindowInRun()
}

func (a *App) hasPendingOnErrors() bool {
	return a != nil && (len(a.pendingOnErrors) > 0 || a.pendingOnErrorDropped > 0)
}

func (a *App) isErrorDispatchContextIdle() bool {
	return a != nil &&
		a.lifeState == appAlive &&
		!a.isVerifyReadOnly() &&
		a.effectivePhase() == phaseIdle &&
		a.batchDepth == 0 &&
		a.flushingSelDepth == 0 &&
		!a.draining &&
		!a.hasAnyWindowProducingFrame()
}

func (a *App) canDispatchOnErrorNow() bool {
	return a.isErrorDispatchContextIdle() && !a.inOnError && a.panicUnwindDepth == 0
}

func (a *App) canContinueOnErrorDrain() bool {
	return a.isErrorDispatchContextIdle() && a.panicUnwindDepth == 0 && a.onError != nil
}

// OnError sets or replaces the application-level diagnostic error handler.
// Passing nil restores default logging to stderr (suppressed when a headless
// window is attached) and synchronously flushes any queued pending errors to
// stderr on non-headless apps. Pass func(error){} to silence diagnostics.
func (a *App) OnError(fn func(error)) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.OnError")
	if !a.isAlive() {
		return
	}
	if fn == nil {
		rem := a.pendingOnErrors
		dropped := a.pendingOnErrorDropped
		a.pendingOnErrors = nil
		a.pendingOnErrorDropped = 0
		a.onError = nil
		if !a.hasHeadlessWindow() {
			w := a.stderrWriter()
			for _, err := range rem {
				_, _ = fmt.Fprintln(w, "ambi:", err)
			}
			if dropped > 0 {
				_, _ = fmt.Fprintf(w, "ambi: core: %d OnError error(s) dropped\n", dropped)
			}
		}
		return
	}
	a.onError = fn
}

func (a *App) recordAppError(err error) {
	if a == nil || err == nil || !a.isAlive() || a.isVerifyReadOnly() {
		return
	}
	a.errLedger.record(err)
	if errors.Is(err, ErrInvalidInput) {
		return
	}
	a.dispatchError(err)
}

// recordAsyncServiceError records and dispatches a non-nil async service error
// on the UI thread while the App is live and not in VerifyReadOnly mode.
// Callers guarantee a != nil && err != nil.
func (a *App) recordAsyncServiceError(err error) {
	if !a.canAcceptWindow() || a.isVerifyReadOnly() {
		return
	}
	a.errLedger.record(err)
	a.dispatchError(err)
}

func (w *Window) reportWindowError(err error) {
	if w == nil || err == nil || w.closed {
		return
	}
	app := w.app
	if app != nil && (!app.isAlive() || app.isVerifyReadOnly()) {
		return
	}
	w.errLedger.record(err)
	if errors.Is(err, ErrInvalidInput) {
		return
	}
	if app != nil {
		app.dispatchError(err)
	}
}

func (a *App) recordDirectTerminalError(err error) {
	if a == nil || err == nil {
		return
	}
	idleProbeRecordError(err)
	a.errLedger.record(err)
	if !a.hasHeadlessWindow() {
		_, _ = fmt.Fprintln(a.stderrWriter(), "ambi:", err)
	}
}

func (a *App) dispatchError(err error) {
	if !errors.Is(err, ErrInvalidInput) {
		idleProbeRecordError(err)
	}
	if a.onError == nil {
		if !a.hasHeadlessWindow() {
			_, _ = fmt.Fprintln(a.stderrWriter(), "ambi:", err)
		}
		return
	}
	if len(a.pendingOnErrors) < maxErrorLedgerCap {
		a.pendingOnErrors = append(a.pendingOnErrors, err)
	} else {
		a.pendingOnErrorDropped++
	}
	if a.inOnError {
		return
	}
	if a.canDispatchOnErrorNow() {
		a.flushPendingOnErrors()
	}
}

func (a *App) flushPendingOnErrors() {
	if !a.canDispatchOnErrorNow() || !a.hasPendingOnErrors() {
		return
	}
	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)
	completed := false
	a.inOnError = true
	defer func() {
		a.inOnError = false
		if completed {
			a.flushDirtyCursors()
		} else {
			a.schedulePostOnUnwind()
			a.wakeWindowsWithPendingSideEffectsSafe()
		}
	}()
	drained := 0
	for drained < maxOnErrorDrainPerTurn && len(a.pendingOnErrors) > 0 {
		if !a.canContinueOnErrorDrain() {
			break
		}
		err := a.pendingOnErrors[0]
		copy(a.pendingOnErrors, a.pendingOnErrors[1:])
		a.pendingOnErrors[len(a.pendingOnErrors)-1] = nil
		a.pendingOnErrors = a.pendingOnErrors[:len(a.pendingOnErrors)-1]
		drained++
		fn := a.onError
		fn(err)
	}
	rem := len(a.pendingOnErrors)
	budgetHit := drained >= maxOnErrorDrainPerTurn || a.pendingOnErrorDropped > 0
	if budgetHit && (rem > 0 || a.pendingOnErrorDropped > 0) && a.canContinueOnErrorDrain() {
		totalDropped := rem + a.pendingOnErrorDropped
		clear(a.pendingOnErrors)
		a.pendingOnErrors = a.pendingOnErrors[:0]
		a.pendingOnErrorDropped = 0
		termErr := fmt.Errorf("core: OnError queue/budget (%d) exceeded; %d error(s) dropped", maxOnErrorDrainPerTurn, totalDropped)
		a.recordDirectTerminalError(termErr)
	}
	completed = true
}
