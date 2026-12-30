package platform

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFFIFatalPanicFormat(t *testing.T) {
	t.Parallel()
	var nilPanic *FFIFatalPanic
	if got := nilPanic.String(); got != "" {
		t.Fatalf("nil String() = %q, want empty", got)
	}
	if got := nilPanic.Error(); got != "" {
		t.Fatalf("nil Error() = %q, want empty", got)
	}
	fp := &FFIFatalPanic{Value: "root-boom", Stack: []byte("goroutine 1 [running]:\nframe()\n")}
	got := fp.Error()
	if !strings.Contains(got, "root-boom") || !strings.Contains(got, "frame()") {
		t.Fatalf("Error() = %q, want value and stack", got)
	}
}

func TestFFIGuardZeroAllocFastPath(t *testing.T) {
	g := NewFFIGuard(nil)
	work := func() int { return 42 }
	call := func() int {
		if g.Tripped() {
			return -1
		}
		defer func() {
			if r := recover(); r != nil {
				g.Catch(r)
			}
		}()
		return work()
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		if got := call(); got != 42 {
			t.Fatalf("call() = %d, want 42", got)
		}
	}); allocs != 0 {
		t.Fatalf("fast path allocs = %v, want 0", allocs)
	}
}

func TestFFIGuardFirstPanicWinsAndAbortsOnce(t *testing.T) {
	// Not parallel: Catch sets the process-wide FFI fatal latch.
	defer ResetProcessFFIFatalForTest()
	var aborts atomic.Int32
	g := NewFFIGuard(func() { aborts.Add(1) })
	defer g.DisarmWatchdog()

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			<-start
			g.Catch(id)
		}(i)
	}
	close(start)
	wg.Wait()

	if !g.Tripped() {
		t.Fatal("guard did not trip")
	}
	if got := aborts.Load(); got != 1 {
		t.Fatalf("abort count = %d, want 1", got)
	}
	first := g.Fatal()
	if first == nil || len(first.Stack) == 0 {
		t.Fatalf("first fatal = %#v, want non-empty stack", first)
	}
	g.Catch("second-panic")
	if got := g.Fatal(); got != first {
		t.Fatalf("second panic overwrote first fatal: got %#v, want %#v", got, first)
	}
	if got := aborts.Load(); got != 1 {
		t.Fatalf("abort count after second panic = %d, want 1", got)
	}
	// Re-entrant entry must short-circuit without executing the body.
	ran := false
	func() {
		if g.Tripped() {
			return
		}
		ran = true
	}()
	if ran {
		t.Fatal("re-entrant call executed after guard tripped")
	}
}

func TestFFIGuardWatchdogDisarmPreventsTimeout(t *testing.T) {
	// Not parallel: Catch sets the process-wide FFI fatal latch.
	defer ResetProcessFFIFatalForTest()
	var fired atomic.Bool
	g := NewFFIGuard(nil)
	g.timeout = 25 * time.Millisecond
	g.onTimeout = func(*FFIFatalPanic) { fired.Store(true) }

	g.Catch("clean-unwind")
	g.DisarmWatchdog()
	time.Sleep(60 * time.Millisecond)

	if fired.Load() {
		t.Fatal("watchdog fired after DisarmWatchdog")
	}
}

func TestFFIGuardWatchdogFiresOnTimeout(t *testing.T) {
	// Not parallel: Catch sets the process-wide FFI fatal latch.
	defer ResetProcessFFIFatalForTest()
	fired := make(chan *FFIFatalPanic, 1)
	g := NewFFIGuard(nil)
	g.timeout = 20 * time.Millisecond
	g.onTimeout = func(fp *FFIFatalPanic) { fired <- fp }

	g.Catch("stuck-modal")
	select {
	case fp := <-fired:
		if fp == nil || fp.Value != "stuck-modal" || len(fp.Stack) == 0 {
			t.Fatalf("watchdog payload = %#v, want stuck-modal with stack", fp)
		}
	case <-time.After(time.Second):
		t.Fatal("watchdog did not fire within timeout")
	}
}

func TestFFIGuardReportedPreventsConcurrentDoubleWrite(t *testing.T) {
	// Not parallel: overrides package-level stderr/exit hooks and process FFI latch.
	defer ResetProcessFFIFatalForTest()
	origWrite, origExit := ffiWriteStderr, ffiExit
	defer func() { ffiWriteStderr, ffiExit = origWrite, origExit }()

	var mu sync.Mutex
	var writes int
	var buf bytes.Buffer
	var exitCode atomic.Int32
	ffiWriteStderr = func(msg string) {
		mu.Lock()
		writes++
		buf.WriteString(msg)
		mu.Unlock()
	}
	ffiExit = func(code int) {
		exitCode.Store(int32(code))
	}

	g := NewFFIGuard(nil)
	g.timeout = time.Hour
	g.Catch("race-check")
	fp := g.Fatal()

	// DisarmWatchdog must prevent any subsequent fireTimeout from writing or exiting.
	g.DisarmWatchdog()
	g.fireTimeout(fp)
	if got := exitCode.Load(); got != 0 {
		t.Fatalf("fireTimeout exited with %d after DisarmWatchdog", got)
	}
	func() {
		defer func() {
			if r := recover(); r != fp {
				t.Errorf("rethrow panic = %#v, want %#v", r, fp)
			}
		}()
		g.RethrowIfFatal()
	}()
	mu.Lock()
	if writes != 1 || !strings.Contains(buf.String(), "race-check") {
		mu.Unlock()
		t.Fatalf("after disarm+rethrow writes=%d buf=%q", writes, buf.String())
	}
	buf.Reset()
	writes = 0
	mu.Unlock()

	// Concurrent fireTimeout vs RethrowIfFatal must still write stderr exactly once.
	g2 := NewFFIGuard(nil)
	g2.timeout = time.Hour
	g2.Catch("race-once")
	fp2 := g2.Fatal()
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		g2.fireTimeout(fp2)
	}()
	go func() {
		defer wg.Done()
		<-start
		defer func() {
			if r := recover(); r != fp2 {
				t.Errorf("rethrow panic = %#v, want %#v", r, fp2)
			}
		}()
		g2.RethrowIfFatal()
	}()
	close(start)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if writes != 1 {
		t.Fatalf("concurrent stderr writes = %d, want 1", writes)
	}
	if !strings.Contains(buf.String(), "race-once") {
		t.Fatalf("stderr missing panic value: %q", buf.String())
	}
}

func TestFFIGuardCatchAfterDisarmFailsFastAndSecondCatchKeepsFirst(t *testing.T) {
	// Not parallel: overrides package-level stderr/exit hooks and process FFI latch.
	defer ResetProcessFFIFatalForTest()
	origWrite, origExit := ffiWriteStderr, ffiExit
	defer func() { ffiWriteStderr, ffiExit = origWrite, origExit }()

	var writes int
	var buf bytes.Buffer
	var exitCalls int
	var exitCode int
	ffiWriteStderr = func(msg string) {
		writes++
		buf.WriteString(msg)
	}
	ffiExit = func(code int) {
		exitCalls++
		exitCode = code
	}

	var aborts atomic.Int32
	g := NewFFIGuard(func() { aborts.Add(1) })
	g.timeout = 15 * time.Millisecond

	// Case 1: no fatal recorded yet and DisarmWatchdog already ran -> fail fast.
	g.DisarmWatchdog()
	g.Catch("late-after-disarm")
	if !g.Tripped() || g.Fatal().Value != "late-after-disarm" {
		t.Fatalf("late panic not preserved: %#v", g.Fatal())
	}
	if writes != 1 || exitCalls != 1 || exitCode != 2 || !strings.Contains(buf.String(), "late-after-disarm") {
		t.Fatalf("late Catch fail-fast mismatch: writes=%d exitCalls=%d code=%d buf=%q", writes, exitCalls, exitCode, buf.String())
	}
	if got := aborts.Load(); got != 0 {
		t.Fatalf("abort ran %d times after DisarmWatchdog, want 0", got)
	}

	// Case 2: fatal already recorded -> second Catch silently preserves the first.
	g.Catch("second-after-fatal")
	if g.Fatal().Value != "late-after-disarm" || writes != 1 || exitCalls != 1 || aborts.Load() != 0 {
		t.Fatalf("second Catch disturbed first fatal: fatal=%#v writes=%d exitCalls=%d aborts=%d",
			g.Fatal(), writes, exitCalls, aborts.Load())
	}
}

func TestFFIGuardLateCatchWaitedByRethrowWithoutPanic(t *testing.T) {
	// Not parallel: overrides package-level stderr/exit hooks and process FFI latch.
	defer ResetProcessFFIFatalForTest()
	origWrite, origExit := ffiWriteStderr, ffiExit
	defer func() { ffiWriteStderr, ffiExit = origWrite, origExit }()

	writeStarted := make(chan struct{})
	releaseWrite := make(chan struct{})
	var writes atomic.Int32
	var exits atomic.Int32
	var exitCode atomic.Int32
	var lateFinished atomic.Bool

	ffiWriteStderr = func(string) {
		if writes.Add(1) == 1 {
			close(writeStarted)
			<-releaseWrite
		}
	}
	ffiExit = func(code int) {
		exits.Add(1)
		exitCode.Store(int32(code))
		lateFinished.Store(true)
	}

	g := NewFFIGuard(nil)
	g.DisarmWatchdog()

	catchDone := make(chan struct{})
	go func() {
		g.Catch("late-race-boom")
		close(catchDone)
	}()

	<-writeStarted
	rethrowDone := make(chan struct{})
	go func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("RethrowIfFatal panicked unexpectedly during late Catch: %#v", r)
			}
			close(rethrowDone)
		}()
		g.RethrowIfFatal()
	}()
	disarmDone := make(chan struct{})
	go func() {
		g.DisarmWatchdog()
		if !lateFinished.Load() {
			t.Error("DisarmWatchdog returned before late Catch finished exiting")
		}
		close(disarmDone)
	}()

	time.Sleep(20 * time.Millisecond)
	select {
	case <-rethrowDone:
		t.Fatal("RethrowIfFatal returned before late Catch completed")
	case <-disarmDone:
		t.Fatal("DisarmWatchdog returned before late Catch completed")
	default:
	}

	close(releaseWrite)
	<-rethrowDone
	<-disarmDone
	<-catchDone

	if !lateFinished.Load() {
		t.Fatal("RethrowIfFatal returned before late Catch finished exiting")
	}
	if writes.Load() != 1 || exits.Load() != 1 || exitCode.Load() != 2 {
		t.Fatalf("late Catch+Rethrow counts: writes=%d exits=%d code=%d, want 1/1/2",
			writes.Load(), exits.Load(), exitCode.Load())
	}
}

func TestFFIGuardDisarmWaitsForInFlightAbortAndTimeout(t *testing.T) {
	// Not parallel: Catch sets the process-wide FFI fatal latch.
	defer ResetProcessFFIFatalForTest()

	// In-flight abort must complete before DisarmWatchdog returns.
	abortStarted := make(chan struct{})
	releaseAbort := make(chan struct{})
	var abortFinished atomic.Bool
	g1 := NewFFIGuard(func() {
		close(abortStarted)
		<-releaseAbort
		abortFinished.Store(true)
	})
	g1.timeout = time.Hour
	catchDone := make(chan struct{})
	go func() {
		g1.Catch("inflight-abort")
		close(catchDone)
	}()
	<-abortStarted
	disarm1Done := make(chan struct{})
	go func() {
		g1.DisarmWatchdog()
		if !abortFinished.Load() {
			t.Error("DisarmWatchdog returned before in-flight abort finished")
		}
		close(disarm1Done)
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-disarm1Done:
		t.Fatal("DisarmWatchdog returned while abort was still blocked")
	default:
	}
	close(releaseAbort)
	<-disarm1Done
	<-catchDone

	// In-flight timeout callback must complete before DisarmWatchdog returns.
	timeoutStarted := make(chan struct{})
	releaseTimeout := make(chan struct{})
	var timeoutFinished atomic.Bool
	g2 := NewFFIGuard(nil)
	g2.timeout = time.Hour
	g2.onTimeout = func(*FFIFatalPanic) {
		close(timeoutStarted)
		<-releaseTimeout
		timeoutFinished.Store(true)
	}
	g2.Catch("inflight-timeout")
	fp := g2.Fatal()
	fireDone := make(chan struct{})
	go func() {
		g2.fireTimeout(fp)
		close(fireDone)
	}()
	<-timeoutStarted
	disarm2Done := make(chan struct{})
	go func() {
		g2.DisarmWatchdog()
		if !timeoutFinished.Load() {
			t.Error("DisarmWatchdog returned before in-flight onTimeout finished")
		}
		close(disarm2Done)
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-disarm2Done:
		t.Fatal("DisarmWatchdog returned while onTimeout was still blocked")
	default:
	}
	close(releaseTimeout)
	<-disarm2Done
	<-fireDone
}

func TestFFIGuardDefaultTimeoutPath(t *testing.T) {
	// Not parallel: overrides package-level stderr/exit hooks and process FFI latch.
	defer ResetProcessFFIFatalForTest()
	origWrite, origExit := ffiWriteStderr, ffiExit
	defer func() { ffiWriteStderr, ffiExit = origWrite, origExit }()

	var mu sync.Mutex
	var buf bytes.Buffer
	exited := make(chan int, 1)
	ffiWriteStderr = func(msg string) {
		mu.Lock()
		buf.WriteString(msg)
		mu.Unlock()
	}
	ffiExit = func(code int) {
		exited <- code
	}

	g := NewFFIGuard(nil)
	g.timeout = 15 * time.Millisecond
	g.Catch("default-watchdog")
	select {
	case code := <-exited:
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
	case <-time.After(time.Second):
		t.Fatal("default watchdog did not exit")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(buf.String(), "default-watchdog") {
		t.Fatalf("stderr missing value: %q", buf.String())
	}
}

func TestFFIGuardRethrowAndNilSafety(t *testing.T) {
	// Not parallel: overrides package-level stderr/exit hooks and process FFI latch.
	defer ResetProcessFFIFatalForTest()
	origWrite := ffiWriteStderr
	defer func() { ffiWriteStderr = origWrite }()
	ffiWriteStderr = func(string) {}

	var nilGuard *FFIGuard
	if nilGuard.Tripped() || nilGuard.Fatal() != nil {
		t.Fatal("nil guard must report not tripped and nil fatal")
	}
	nilGuard.DisarmWatchdog()
	nilGuard.RethrowIfFatal()

	g := NewFFIGuard(nil)
	g.timeout = 0 // Verify effectiveTimeout falls back to DefaultFFIWatchdogTimeout.
	if got := g.effectiveTimeout(); got != DefaultFFIWatchdogTimeout {
		t.Fatalf("effectiveTimeout() = %v, want %v", got, DefaultFFIWatchdogTimeout)
	}
	g.RethrowIfFatal() // No-op before Catch.
	g.Catch("rethrow-me")
	defer func() {
		r := recover()
		fp, ok := r.(*FFIFatalPanic)
		if !ok || fp.Value != "rethrow-me" || len(fp.Stack) == 0 {
			t.Fatalf("recovered = %#v, want *FFIFatalPanic(rethrow-me)", r)
		}
	}()
	g.RethrowIfFatal()
}

func TestActiveFFIGuardLifecycleAndUnscopedFallback(t *testing.T) {
	// Not parallel: manipulates package-level activeFFIGuard, process latch, and stderr/exit hooks.
	origWrite, origExit := ffiWriteStderr, ffiExit
	defer func() {
		ffiWriteStderr, ffiExit = origWrite, origExit
		activeFFIGuard.Store(nil)
		ResetProcessFFIFatalForTest()
	}()

	var mu sync.Mutex
	var buf bytes.Buffer
	var exitCode int
	ffiWriteStderr = func(msg string) {
		mu.Lock()
		buf.WriteString(msg)
		mu.Unlock()
	}
	ffiExit = func(code int) {
		exitCode = code
	}

	activeFFIGuard.Store(nil)
	ResetProcessFFIFatalForTest()
	if ActiveFFIGuard() != nil || ActiveFFITripped() {
		t.Fatal("expected no active guard")
	}
	// Unscoped fallback via CatchActiveFFIPanic and nil guard Catch sets the irreversible process latch.
	CatchActiveFFIPanic("unscoped-init")
	if exitCode != 2 || !ActiveFFITripped() {
		t.Fatalf("exit code = %d tripped = %v, want 2/true", exitCode, ActiveFFITripped())
	}
	mu.Lock()
	if !strings.Contains(buf.String(), "unscoped-init") {
		mu.Unlock()
		t.Fatalf("stderr missing unscoped-init: %q", buf.String())
	}
	buf.Reset()
	exitCode = 0
	mu.Unlock()
	ResetProcessFFIFatalForTest()

	var nilGuard *FFIGuard
	nilGuard.Catch("nil-guard-catch")
	if exitCode != 2 || !ActiveFFITripped() || !strings.Contains(buf.String(), "nil-guard-catch") {
		t.Fatalf("nil guard Catch exit=%d tripped=%v buf=%q", exitCode, ActiveFFITripped(), buf.String())
	}
	ResetProcessFFIFatalForTest()

	// EndActiveFFIGuard must not clear a newer guard.
	g1 := NewFFIGuard(nil)
	g2 := NewFFIGuard(nil)
	defer g1.DisarmWatchdog()
	defer g2.DisarmWatchdog()

	BeginActiveFFIGuard(g1)
	if ActiveFFIGuard() != g1 || ActiveFFITripped() {
		t.Fatal("g1 should be active and untripped")
	}
	BeginActiveFFIGuard(g2)
	EndActiveFFIGuard(g1)
	if ActiveFFIGuard() != g2 {
		t.Fatal("EndActiveFFIGuard(g1) cleared g2")
	}
	CatchActiveFFIPanic("active-boom")
	if !ActiveFFITripped() || !g2.Tripped() || g1.Tripped() {
		t.Fatal("panic did not route solely to active guard g2")
	}
	EndActiveFFIGuard(g2)
	if ActiveFFIGuard() != nil {
		t.Fatal("EndActiveFFIGuard(g2) did not clear active guard")
	}
	// Process-wide fatal latch must remain tripped after EndActiveFFIGuard and across a fresh guard.
	if !ActiveFFITripped() {
		t.Fatal("ActiveFFITripped cleared after EndActiveFFIGuard")
	}
	g3 := NewFFIGuard(nil)
	defer g3.DisarmWatchdog()
	BeginActiveFFIGuard(g3)
	if !ActiveFFITripped() {
		t.Fatal("ActiveFFITripped cleared after BeginActiveFFIGuard(fresh)")
	}
	EndActiveFFIGuard(g3)
}

func TestResetProcessFFIFatalForTestPanicsOutsideTestBinary(t *testing.T) {
	defer ResetProcessFFIFatalForTest()
	gotCh := make(chan any, 1)
	go func() {
		defer func() { gotCh <- recover() }()
		ResetProcessFFIFatalForTest()
	}()
	if got := <-gotCh; got == nil {
		t.Fatal("ResetProcessFFIFatalForTest did not panic outside testing call stack")
	}
}

func TestFFIGuardFireTimeoutNoOpWhenDisarmed(t *testing.T) {
	t.Parallel()
	var fired atomic.Bool
	g := NewFFIGuard(nil)
	g.onTimeout = func(*FFIFatalPanic) { fired.Store(true) }
	g.DisarmWatchdog()
	g.fireTimeout(&FFIFatalPanic{Value: "late"})
	if fired.Load() {
		t.Fatal("fireTimeout ran while disarmed")
	}

	g2 := NewFFIGuard(nil)
	g2.onTimeout = func(*FFIFatalPanic) { fired.Store(true) }
	g2.mu.Lock()
	g2.reported = true
	g2.mu.Unlock()
	g2.fireTimeout(&FFIFatalPanic{Value: "already-reported"})
	if fired.Load() {
		t.Fatal("fireTimeout ran when already reported")
	}
}

func TestRegisterFFITripWakeup(t *testing.T) {
	defer ResetProcessFFIFatalForTest()
	origWrite, origExit := ffiWriteStderr, ffiExit
	defer func() { ffiWriteStderr, ffiExit = origWrite, origExit }()
	ffiWriteStderr = func(string) {}
	ffiExit = func(int) {}

	// 1. Nil registration returns an idempotent no-op unregister.
	unregNil := RegisterFFITripWakeup(nil)
	unregNil()
	unregNil()

	// 2. Normal FFIGuard.Catch broadcasts registered wakeups and skips unregistered ones.
	var wakeA, wakeB atomic.Int32
	unregA := RegisterFFITripWakeup(func() { wakeA.Add(1) })
	defer unregA()
	unregB := RegisterFFITripWakeup(func() { wakeB.Add(1) })
	unregB()
	unregB() // idempotent

	g := NewFFIGuard(nil)
	g.timeout = time.Hour
	defer g.DisarmWatchdog()
	BeginActiveFFIGuard(g)
	defer EndActiveFFIGuard(g)

	g.Catch("normal-trip")
	if wakeA.Load() != 1 || wakeB.Load() != 0 {
		t.Fatalf("normal Catch wakeups: A=%d B=%d, want 1/0", wakeA.Load(), wakeB.Load())
	}

	// 3. Registering while already tripped invokes fn immediately.
	var wakeLate atomic.Int32
	unregLate := RegisterFFITripWakeup(func() { wakeLate.Add(1) })
	defer unregLate()
	if wakeLate.Load() != 1 {
		t.Fatalf("already-tripped register wakeup = %d, want 1", wakeLate.Load())
	}

	// 4. ResetProcessFFIFatalForTest preserves live registered wakeups; disarmed Catch & unscoped panic both broadcast.
	EndActiveFFIGuard(g)
	ResetProcessFFIFatalForTest()
	wakeA.Store(0)

	gDisarmed := NewFFIGuard(nil)
	gDisarmed.DisarmWatchdog()
	gDisarmed.Catch("disarmed-trip")
	if wakeA.Load() != 1 {
		t.Fatalf("disarmed Catch wakeup = %d, want 1", wakeA.Load())
	}

	ResetProcessFFIFatalForTest()
	wakeA.Store(0)
	HandleUnscopedFFIPanic("unscoped-trip")
	if wakeA.Load() != 1 {
		t.Fatalf("HandleUnscopedFFIPanic wakeup = %d, want 1", wakeA.Load())
	}
}
