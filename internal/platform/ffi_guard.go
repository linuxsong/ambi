package platform

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultFFIWatchdogTimeout bounds how long a trapped FFI callback waits for
// the native event loop to unwind before printing the original panic and
// exiting the process.
const DefaultFFIWatchdogTimeout = 100 * time.Millisecond

var (
	activeFFIGuard    atomic.Pointer[FFIGuard]
	processFFIFatal   atomic.Pointer[FFIFatalPanic]
	ffiTripWakeupMu   sync.Mutex
	ffiTripWakeups    map[uint64]func()
	ffiTripWakeupNext uint64
	ffiWriteStderr    = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	ffiExit           = os.Exit
)

// RegisterFFITripWakeup registers a pure-Go wakeup callback invoked once any
// FFI fatal panic trips the process latch, allowing blocked Go waiters (such
// as GPU completion condition variables) to abort cleanly without emitting FFI
// calls. The returned unregister function is idempotent.
func RegisterFFITripWakeup(fn func()) (unregister func()) {
	if fn == nil {
		return func() {}
	}
	ffiTripWakeupMu.Lock()
	ffiTripWakeupNext++
	id := ffiTripWakeupNext
	if ffiTripWakeups == nil {
		ffiTripWakeups = make(map[uint64]func(), 4)
	}
	ffiTripWakeups[id] = fn
	ffiTripWakeupMu.Unlock()
	if ActiveFFITripped() {
		fn()
	}
	return func() {
		ffiTripWakeupMu.Lock()
		delete(ffiTripWakeups, id)
		ffiTripWakeupMu.Unlock()
	}
}

func notifyFFITripWakeups() {
	var stack [8]func()
	list := stack[:0]
	ffiTripWakeupMu.Lock()
	for _, fn := range ffiTripWakeups {
		list = append(list, fn)
	}
	ffiTripWakeupMu.Unlock()
	for _, fn := range list {
		fn()
	}
}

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
	fatal atomic.Pointer[FFIFatalPanic]

	mu           sync.Mutex
	watchdog     *time.Timer
	disarmed     bool
	reported     bool
	lateExitDone chan struct{}
	inFlight     sync.WaitGroup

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
	if g.fatal.Load() != nil {
		return
	}
	fp := &FFIFatalPanic{
		Value: val,
		Stack: debug.Stack(),
	}
	g.mu.Lock()
	if g.fatal.Load() != nil {
		g.mu.Unlock()
		return
	}
	if g.disarmed {
		// Run() already finished its clean exit and will never call
		// RethrowIfFatal; fail fast immediately instead of swallowing val.
		done := make(chan struct{})
		g.lateExitDone = done
		g.fatal.Store(fp)
		processFFIFatal.CompareAndSwap(nil, fp)
		g.reported = true
		g.mu.Unlock()
		defer close(done)
		notifyFFITripWakeups()
		ffiWriteStderr(fp.String())
		ffiExit(2)
		return
	}
	g.fatal.Store(fp)
	processFFIFatal.CompareAndSwap(nil, fp)
	g.watchdog = time.AfterFunc(g.effectiveTimeout(), func() {
		g.fireTimeout(fp)
	})
	shouldAbort := g.abort != nil
	g.inFlight.Add(1)
	g.mu.Unlock()
	defer g.inFlight.Done()
	notifyFFITripWakeups()
	if shouldAbort {
		g.abort()
	}
}

// DisarmWatchdog cancels the pending unwind watchdog timer after the native
// event loop has returned to Go, and waits for any in-flight abort or timeout
// callback to finish before returning.
func (g *FFIGuard) DisarmWatchdog() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if done := g.lateExitDone; done != nil {
		g.mu.Unlock()
		<-done
		return
	}
	g.disarmed = true
	t := g.watchdog
	g.watchdog = nil
	g.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	g.inFlight.Wait()
}

// RethrowIfFatal disarms the watchdog, writes the captured panic and stack to
// stderr once, and rethrows the original *FFIFatalPanic on the caller goroutine.
func (g *FFIGuard) RethrowIfFatal() {
	fp := g.Fatal()
	if fp == nil {
		return
	}
	g.mu.Lock()
	if done := g.lateExitDone; done != nil {
		g.mu.Unlock()
		<-done
		return
	}
	g.disarmed = true
	t := g.watchdog
	g.watchdog = nil
	shouldReport := !g.reported
	if shouldReport {
		g.reported = true
	}
	g.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	g.inFlight.Wait()
	if shouldReport {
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
	g.mu.Lock()
	if g.disarmed || g.reported {
		g.mu.Unlock()
		return
	}
	g.reported = true
	onTimeout := g.onTimeout
	g.inFlight.Add(1)
	g.mu.Unlock()
	defer g.inFlight.Done()
	if onTimeout != nil {
		onTimeout(fp)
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

// ActiveFFITripped reports whether either the irreversible process-wide FFI
// fatal latch or the active FFI guard has captured a fatal panic.
func ActiveFFITripped() bool {
	if processFFIFatal.Load() != nil {
		return true
	}
	g := activeFFIGuard.Load()
	return g != nil && g.Tripped()
}

// ResetProcessFFIFatalForTest clears the irreversible process-wide FFI fatal
// latch between serial tests. It panics if called outside a go test call stack.
func ResetProcessFFIFatalForTest() {
	if !inTestingCallStack() {
		panic("platform: ResetProcessFFIFatalForTest called outside tests")
	}
	processFFIFatal.Store(nil)
}

func inTestingCallStack() bool {
	var pcs [64]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if strings.HasPrefix(frame.Function, "testing.") ||
			strings.HasSuffix(frame.Function, ".TestMain") {
			return true
		}
		if !more {
			break
		}
	}
	return false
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
	processFFIFatal.CompareAndSwap(nil, fp)
	notifyFFITripWakeups()
	ffiWriteStderr(fp.String())
	ffiExit(2)
}
