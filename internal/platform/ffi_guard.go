package platform

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
	"time"
)

// DefaultFFIWatchdogTimeout bounds how long a trapped FFI callback waits for
// the native event loop to unwind before printing the original panic and
// exiting the process.
const DefaultFFIWatchdogTimeout = 100 * time.Millisecond

var (
	activeFFIGuard atomic.Pointer[FFIGuard]
	ffiWriteStderr = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	ffiExit        = os.Exit
)

// FFIFatalPanic preserves the first panic value and stack trace captured at an
// OS FFI callback boundary so the Go main goroutine can report and rethrow it
// after the native event loop unwinds safely.
type FFIFatalPanic struct {
	Value any
	Stack []byte
}

// String formats the original panic value together with its captured stack trace.
func (f *FFIFatalPanic) String() string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("ambi: fatal panic in FFI callback: %v\n%s", f.Value, f.Stack)
}

// Error implements the error interface using the formatted panic and stack trace.
func (f *FFIFatalPanic) Error() string {
	return f.String()
}

// FFIGuard coordinates controlled fail-fast unwinding across native FFI
// callbacks for a single event-loop run.
type FFIGuard struct {
	fatal    atomic.Pointer[FFIFatalPanic]
	watchdog atomic.Pointer[time.Timer]
	disarmed atomic.Bool
	reported atomic.Bool

	abort     func()
	timeout   time.Duration
	onTimeout func(*FFIFatalPanic)
}

// NewFFIGuard constructs a guard whose abort callback requests a safe unwind of
// the enclosing native event loop after the first fatal panic is captured.
func NewFFIGuard(abort func()) *FFIGuard {
	return &FFIGuard{
		abort:   abort,
		timeout: DefaultFFIWatchdogTimeout,
	}
}

// Tripped reports whether a fatal panic has already been captured.
func (g *FFIGuard) Tripped() bool {
	return g != nil && g.fatal.Load() != nil
}

// Fatal returns the first captured fatal panic, or nil if none occurred.
func (g *FFIGuard) Fatal() *FFIFatalPanic {
	if g == nil {
		return nil
	}
	return g.fatal.Load()
}

// Catch records the first fatal panic, arms the unwind watchdog, and triggers
// the abort callback exactly once. Subsequent panics are dropped so the root
// failure site is preserved.
func (g *FFIGuard) Catch(val any) {
	if g == nil {
		HandleUnscopedFFIPanic(val)
		return
	}
	fp := &FFIFatalPanic{
		Value: val,
		Stack: debug.Stack(),
	}
	if !g.fatal.CompareAndSwap(nil, fp) {
		return
	}
	if !g.disarmed.Load() {
		t := time.AfterFunc(g.effectiveTimeout(), func() {
			g.fireTimeout(fp)
		})
		g.watchdog.Store(t)
		if g.disarmed.Load() && g.watchdog.CompareAndSwap(t, nil) {
			t.Stop()
		}
	}
	if g.abort != nil {
		g.abort()
	}
}

// DisarmWatchdog cancels the pending unwind watchdog timer after the native
// event loop has returned to Go.
func (g *FFIGuard) DisarmWatchdog() {
	if g == nil {
		return
	}
	g.disarmed.Store(true)
	if t := g.watchdog.Swap(nil); t != nil {
		t.Stop()
	}
}

// RethrowIfFatal disarms the watchdog, writes the captured panic and stack to
// stderr once, and rethrows the original *FFIFatalPanic on the caller goroutine.
func (g *FFIGuard) RethrowIfFatal() {
	fp := g.Fatal()
	if fp == nil {
		return
	}
	g.DisarmWatchdog()
	if g.reported.CompareAndSwap(false, true) {
		ffiWriteStderr(fp.String())
	}
	panic(fp)
}

func (g *FFIGuard) effectiveTimeout() time.Duration {
	if g.timeout > 0 {
		return g.timeout
	}
	return DefaultFFIWatchdogTimeout
}

func (g *FFIGuard) fireTimeout(fp *FFIFatalPanic) {
	if g.disarmed.Load() {
		return
	}
	if !g.reported.CompareAndSwap(false, true) {
		return
	}
	if g.onTimeout != nil {
		g.onTimeout(fp)
		return
	}
	ffiWriteStderr(fp.String())
	ffiExit(2)
}

// BeginActiveFFIGuard publishes g as the process-wide guard for the active
// native event-loop run so secondary FFI trampolines can route through it.
func BeginActiveFFIGuard(g *FFIGuard) {
	activeFFIGuard.Store(g)
}

// EndActiveFFIGuard clears the process-wide guard only if it still equals g.
func EndActiveFFIGuard(g *FFIGuard) {
	activeFFIGuard.CompareAndSwap(g, nil)
}

// ActiveFFIGuard returns the guard for the active native event-loop run, or nil.
func ActiveFFIGuard() *FFIGuard {
	return activeFFIGuard.Load()
}

// ActiveFFITripped reports whether an active FFI guard has captured a fatal panic.
func ActiveFFITripped() bool {
	g := activeFFIGuard.Load()
	return g != nil && g.Tripped()
}

// CatchActiveFFIPanic routes a recovered FFI panic to the active guard, falling
// back to HandleUnscopedFFIPanic when no event loop guard is active.
func CatchActiveFFIPanic(val any) {
	if g := activeFFIGuard.Load(); g != nil {
		g.Catch(val)
		return
	}
	HandleUnscopedFFIPanic(val)
}

// HandleUnscopedFFIPanic prints the full panic value and stack trace to stderr
// and terminates immediately with exit code 2 when an FFI callback panics
// outside any active Run guard (such as during initialization roundtrips).
func HandleUnscopedFFIPanic(val any) {
	fp := &FFIFatalPanic{
		Value: val,
		Stack: debug.Stack(),
	}
	ffiWriteStderr(fp.String())
	ffiExit(2)
}
