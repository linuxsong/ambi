//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	ffiFailFastChildEnv    = "AMBI_DARWIN_FFI_FAILFAST_CHILD"
	ffiFailFastArmedFD     = 3
	ffiFailFastArmedSignal = "armed\n"
)

type ffiFailFastHandler struct {
	platform.Handler
	onCloseRequested func()
	onClosed         func()
}

func (h *ffiFailFastHandler) CloseRequested() bool {
	if h.onCloseRequested != nil {
		h.onCloseRequested()
	}
	return false
}

func (h *ffiFailFastHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
}

func runFFIFailFastChild(scenario string) int {
	testProhibitActivation.Store(true)
	p, err := New()
	if err != nil {
		fmt.Fprintf(os.Stderr, "child New failed: %v\n", err)
		return 10
	}
	a := p.(*app)
	a.suppressWorkspacePrompts = true
	a.SetShutdownHook(func() {
		if scenario == "teardown" {
			return
		}
		fmt.Fprintln(os.Stderr, "UNEXPECTED_SHUTDOWN_HOOK")
	})

	h := &ffiFailFastHandler{
		onClosed: func() {
			fmt.Fprintln(os.Stderr, "UNEXPECTED_WINDOW_CLOSED")
		},
	}
	switch scenario {
	case "objc", "watchdog", "teardown":
		h.onCloseRequested = func() {
			panic("darwin-" + scenario + "-boom")
		}
	}

	var rethrown any
	func() {
		defer func() {
			rethrown = recover()
		}()
		runErr := p.Run(func() {
			win, werr := p.NewWindow(platform.WindowOptions{
				Title:  "ffi-failfast",
				Width:  160,
				Height: 120,
				Hidden: true,
			}, h)
			if werr != nil {
				fmt.Fprintf(os.Stderr, "child NewWindow failed: %v\n", werr)
				os.Exit(11)
			}
			w := win.(*window)
			switch scenario {
			case "post":
				p.Post(func() {
					panic("darwin-post-boom")
				})
			case "objc":
				p.Post(func() {
					send(w.delegate, "windowShouldClose:", w.nsWindow)
				})
			case "teardown":
				a.SetShutdownHook(func() {
					send(w.delegate, "windowShouldClose:", w.nsWindow)
				})
				p.Quit()
			case "shutdown_hook_go_panic":
				a.SetShutdownHook(func() {
					panic("darwin-shutdown-hook-go-panic")
				})
				p.Quit()
			case "watchdog":
				p.Post(func() {
					// Signal readiness after cold start and window creation so the parent
					// separates startup jitter from the 100ms watchdog contract. Signal
					// before windowShouldClose so OS preemption after arming the watchdog
					// cannot race ahead of the pipe write and look like an early exit.
					signalFFIFailFastArmed()
					send(w.delegate, "windowShouldClose:", w.nsWindow)
					// Block main thread to simulate an uninterruptible native modal loop
					// so the default 100ms watchdog triggers os.Exit(2).
					select {}
				})
			default:
				fmt.Fprintf(os.Stderr, "unknown scenario %q\n", scenario)
				os.Exit(12)
			}
		})
		if runErr != nil {
			fmt.Fprintf(os.Stderr, "child Run failed: %v\n", runErr)
			os.Exit(13)
		}
	}()

	if scenario == "shutdown_hook_go_panic" {
		if rethrown != "darwin-shutdown-hook-go-panic" {
			fmt.Fprintf(os.Stderr, "expected raw Go panic darwin-shutdown-hook-go-panic, got %#v\n", rethrown)
			return 18
		}
		if platform.ActiveFFIGuard() != nil {
			fmt.Fprintln(os.Stderr, "UNEXPECTED_ACTIVE_FFI_GUARD")
			return 19
		}
		fmt.Fprintf(os.Stderr, "RAW_GO_PANIC_OK:%v\n", rethrown)
		return 0
	}
	fp, ok := rethrown.(*platform.FFIFatalPanic)
	if !ok || fp == nil {
		fmt.Fprintf(os.Stderr, "expected *platform.FFIFatalPanic, got %#v\n", rethrown)
		return 14
	}
	fmt.Fprintf(os.Stderr, "RETHROWN_OK:%v\n", fp.Value)
	return 0
}

func signalFFIFailFastArmed() {
	f := os.NewFile(ffiFailFastArmedFD, "ffi-failfast-armed")
	if f == nil {
		fmt.Fprintln(os.Stderr, "child failed to open armed pipe fd 3")
		os.Exit(15)
	}
	if _, err := f.WriteString(ffiFailFastArmedSignal); err != nil {
		_ = f.Close()
		fmt.Fprintf(os.Stderr, "child failed to write armed signal: %v\n", err)
		os.Exit(16)
	}
	if err := f.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "child failed to close armed pipe: %v\n", err)
		os.Exit(17)
	}
}

func configureFFIFailFastCmd(cmd *exec.Cmd, scenario string, stdout, stderr *bytes.Buffer) {
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "AMBI_GUI_TESTS=") || strings.HasPrefix(entry, ffiFailFastChildEnv+"=") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, ffiFailFastChildEnv+"="+scenario)
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
}

func childExitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

func spawnFFIFailFastChild(t *testing.T, scenario string, timeout time.Duration) (stderr string, exitCode int, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var outBuf, errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	configureFFIFailFastCmd(cmd, scenario, &outBuf, &errBuf)
	err = cmd.Run()
	if ctx.Err() != nil {
		return errBuf.String(), -1, fmt.Errorf("child %s timed out after %v: %w", scenario, timeout, ctx.Err())
	}
	code, exitErr := childExitCode(err)
	return errBuf.String(), code, exitErr
}

type armedSignalResult struct {
	data string
	err  error
}

func readArmedSignal(r *os.File) armedSignalResult {
	var buf [32]byte
	n := 0
	for n < len(buf) {
		k, err := r.Read(buf[n:])
		n += k
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return armedSignalResult{data: string(buf[:n]), err: err}
		}
		if bytes.IndexByte(buf[:n], '\n') >= 0 {
			break
		}
	}
	return armedSignalResult{data: string(buf[:n])}
}

func killAndWaitChild(cmd *exec.Cmd, waitCh <-chan error) error {
	if cmd.Process != nil {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("kill child: %w", errors.Join(err, <-waitCh))
		}
	}
	return <-waitCh
}

func waitChildWithTimeout(cmd *exec.Cmd, waitCh <-chan error, timeout time.Duration) (timedOut bool, err error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err = <-waitCh:
		return false, err
	case <-timer.C:
		return true, killAndWaitChild(cmd, waitCh)
	}
}

func spawnFFIFailFastWatchdogChild(t *testing.T, startupTimeout, watchdogTimeout time.Duration) (stderr string, exitCode int, startupElapsed, watchdogElapsed time.Duration, err error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		return "", -1, 0, 0, fmt.Errorf("create armed pipe: %w", err)
	}
	readClosed := false
	closeRead := func() {
		if !readClosed {
			readClosed = true
			_ = r.Close()
		}
	}
	defer closeRead()

	var outBuf, errBuf bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	configureFFIFailFastCmd(cmd, "watchdog", &outBuf, &errBuf)
	cmd.ExtraFiles = []*os.File{w}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		return "", -1, 0, 0, fmt.Errorf("start watchdog child: %w", err)
	}
	// Close the parent's copy of the write end immediately so an early child exit
	// delivers EOF on r instead of waiting until startupTimeout expires.
	_ = w.Close()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	armedCh := make(chan armedSignalResult, 1)
	go func() {
		armedCh <- readArmedSignal(r)
	}()

	startupTimer := time.NewTimer(startupTimeout)
	var armed armedSignalResult
	select {
	case armed = <-armedCh:
		startupTimer.Stop()
	case <-startupTimer.C:
		startupElapsed = time.Since(start)
		_ = killAndWaitChild(cmd, waitCh)
		closeRead()
		<-armedCh
		return errBuf.String(), -1, startupElapsed, 0, fmt.Errorf("child watchdog startup timed out after %v before armed signal", startupTimeout)
	}
	closeRead()
	startupElapsed = time.Since(start)

	if armed.err != nil || armed.data != ffiFailFastArmedSignal {
		timedOut, waitErr := waitChildWithTimeout(cmd, waitCh, watchdogTimeout)
		code, exitErr := childExitCode(waitErr)
		if timedOut {
			if armed.err != nil {
				return errBuf.String(), -1, startupElapsed, 0, fmt.Errorf("child watchdog armed pipe read failed (got=%q) and timed out after %v: %w", armed.data, watchdogTimeout, armed.err)
			}
			return errBuf.String(), -1, startupElapsed, 0, fmt.Errorf("child watchdog closed armed pipe invalidly (got=%q) and timed out after %v", armed.data, watchdogTimeout)
		}
		if exitErr != nil {
			if armed.err != nil {
				return errBuf.String(), -1, startupElapsed, 0, fmt.Errorf("child watchdog exited before armed signal (got=%q): %w", armed.data, errors.Join(armed.err, exitErr))
			}
			return errBuf.String(), -1, startupElapsed, 0, fmt.Errorf("child watchdog exited before armed signal (got=%q): %w", armed.data, exitErr)
		}
		if armed.err != nil {
			return errBuf.String(), code, startupElapsed, 0, fmt.Errorf("child watchdog exited before armed signal with code %d (got=%q): %w", code, armed.data, armed.err)
		}
		return errBuf.String(), code, startupElapsed, 0, fmt.Errorf("child watchdog exited before armed signal with code %d (got=%q)", code, armed.data)
	}

	armedAt := time.Now()
	timedOut, waitErr := waitChildWithTimeout(cmd, waitCh, watchdogTimeout)
	watchdogElapsed = time.Since(armedAt)
	if timedOut {
		return errBuf.String(), -1, startupElapsed, watchdogElapsed, fmt.Errorf("child watchdog did not exit within %v after armed signal", watchdogTimeout)
	}
	code, exitErr := childExitCode(waitErr)
	return errBuf.String(), code, startupElapsed, watchdogElapsed, exitErr
}

func TestFFIFailFastDarwinSubprocess(t *testing.T) {
	t.Run("PostCallbackPanicUnwindsCleanly", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "post", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn post child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr:\n%s", code, stderr)
		}
		for _, want := range []string{"darwin-post-boom", "RETHROWN_OK:darwin-post-boom", "runFFIFailFastChild"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		for _, forbid := range []string{"UNEXPECTED_SHUTDOWN_HOOK", "UNEXPECTED_WINDOW_CLOSED"} {
			if strings.Contains(stderr, forbid) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", forbid, stderr)
			}
		}
	})

	t.Run("ObjCDelegatePanicUnwindsCleanly", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "objc", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn objc child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr:\n%s", code, stderr)
		}
		for _, want := range []string{"darwin-objc-boom", "RETHROWN_OK:darwin-objc-boom", "CloseRequested"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		for _, forbid := range []string{"UNEXPECTED_SHUTDOWN_HOOK", "UNEXPECTED_WINDOW_CLOSED"} {
			if strings.Contains(stderr, forbid) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", forbid, stderr)
			}
		}
	})

	t.Run("TeardownLatePanicRethrowsAndSkipsWindowClose", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "teardown", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn teardown child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr:\n%s", code, stderr)
		}
		for _, want := range []string{"darwin-teardown-boom", "RETHROWN_OK:darwin-teardown-boom", "CloseRequested"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		if strings.Contains(stderr, "UNEXPECTED_WINDOW_CLOSED") {
			t.Fatalf("stderr unexpectedly contains UNEXPECTED_WINDOW_CLOSED:\n%s", stderr)
		}
	})

	t.Run("TeardownPureGoPanicPropagatesRawAndSkipsShutdown", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "shutdown_hook_go_panic", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn shutdown_hook_go_panic child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "RAW_GO_PANIC_OK:darwin-shutdown-hook-go-panic") {
			t.Fatalf("stderr missing RAW_GO_PANIC_OK:\n%s", stderr)
		}
		for _, forbid := range []string{"UNEXPECTED_WINDOW_CLOSED", "UNEXPECTED_ACTIVE_FFI_GUARD"} {
			if strings.Contains(stderr, forbid) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", forbid, stderr)
			}
		}
	})

	t.Run("WatchdogExitsWithCode2OnBlockedLoop", func(t *testing.T) {
		stderr, code, startupElapsed, watchdogElapsed, err := spawnFFIFailFastWatchdogChild(t, 5*time.Second, 2*time.Second)
		t.Logf("watchdog child timings: startup=%v post_armed=%v", startupElapsed, watchdogElapsed)
		if err != nil {
			t.Fatalf("spawn watchdog child (startup=%v post_armed=%v): %v\nstderr:\n%s", startupElapsed, watchdogElapsed, err, stderr)
		}
		if code != 2 {
			t.Fatalf("exit code = %d, want 2 (startup=%v post_armed=%v)\nstderr:\n%s", code, startupElapsed, watchdogElapsed, stderr)
		}
		for _, want := range []string{"darwin-watchdog-boom", "CloseRequested"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		for _, forbid := range []string{"UNEXPECTED_SHUTDOWN_HOOK", "UNEXPECTED_WINDOW_CLOSED", "RETHROWN_OK"} {
			if strings.Contains(stderr, forbid) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", forbid, stderr)
			}
		}
	})
}

func TestFFIFailFastDarwinWrapperZeroAlloc(t *testing.T) {
	voidFn := wrapObjCMethod(func(objc.ID, objc.SEL) {}).(func(objc.ID, objc.SEL))
	boolFn := wrapObjCMethod(func(objc.ID, objc.SEL, objc.ID) bool { return true }).(func(objc.ID, objc.SEL, objc.ID) bool)
	rectFn := wrapObjCMethod(func(_ objc.ID, _ objc.SEL, r nsRect, _ objc.ID) nsRect { return r }).(func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect)
	sizeFn := wrapObjCMethod(func(_ objc.ID, _ objc.SEL, _ objc.ID, s nsSize) nsSize { return s }).(func(objc.ID, objc.SEL, objc.ID, nsSize) nsSize)
	rangeIDFn := wrapObjCMethod(func(_ objc.ID, _ objc.SEL, r nsRange, actual *nsRange) objc.ID {
		if actual != nil {
			*actual = r
		}
		return 0
	}).(func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID)
	blkFn := wrapObjCBlock(func(objc.Block, objc.ID) {}).(func(objc.Block, objc.ID))

	var actual nsRange
	inRect := nsRect{Origin: nsPoint{X: 1, Y: 2}, Size: nsSize{W: 3, H: 4}}
	inSize := nsSize{W: 800, H: 600}
	inRange := nsRange{Location: 2, Length: 5}

	if allocs := testing.AllocsPerRun(1000, func() {
		voidFn(0, 0)
		if !boolFn(0, 0, 0) {
			t.Fatal("boolFn returned false")
		}
		if got := rectFn(0, 0, inRect, 0); got != inRect {
			t.Fatalf("rectFn = %+v, want %+v", got, inRect)
		}
		if got := sizeFn(0, 0, 0, inSize); got != inSize {
			t.Fatalf("sizeFn = %+v, want %+v", got, inSize)
		}
		rangeIDFn(0, 0, inRange, &actual)
		blkFn(0, 0)
	}); allocs != 0 {
		t.Fatalf("ObjC wrapper call path allocs = %v, want 0", allocs)
	}
}

func TestFFIFailFastDarwinSafeFallbackValues(t *testing.T) {
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	rectFn := wrapObjCMethod(func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect {
		panic("constrain-boom")
	}).(func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect)
	inRect := nsRect{Origin: nsPoint{X: 10, Y: 20}, Size: nsSize{W: 300, H: 200}}
	if got := rectFn(0, 0, inRect, 0); got != inRect {
		t.Fatalf("constrainFrameRect fallback = %+v, want %+v", got, inRect)
	}
	if !g.Tripped() || g.Fatal().Value != "constrain-boom" {
		t.Fatalf("guard fatal = %#v, want constrain-boom", g.Fatal())
	}

	sizeFn := wrapObjCMethod(func(objc.ID, objc.SEL, objc.ID, nsSize) nsSize {
		t.Fatal("should not run after trip")
		return nsSize{}
	}).(func(objc.ID, objc.SEL, objc.ID, nsSize) nsSize)
	inSize := nsSize{W: 1280, H: 720}
	if got := sizeFn(0, 0, 0, inSize); got != inSize {
		t.Fatalf("willUseFullScreenContentSize fallback = %+v, want %+v", got, inSize)
	}

	actual := nsRange{Location: 1, Length: 2}
	rangeIDFn := wrapObjCMethod(func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID {
		t.Fatal("should not run after trip")
		return 1
	}).(func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID)
	rangeIDFn(0, 0, nsRange{}, &actual)
	if actual.Location != nsNotFound {
		t.Fatalf("actual.Location = %d, want nsNotFound (%d)", actual.Location, nsNotFound)
	}

	actual = nsRange{Location: 3, Length: 4}
	rangeRectFn := wrapObjCMethod(func(objc.ID, objc.SEL, nsRange, *nsRange) nsRect {
		t.Fatal("should not run after trip")
		return nsRect{Size: nsSize{W: 1, H: 1}}
	}).(func(objc.ID, objc.SEL, nsRange, *nsRange) nsRect)
	if got := rangeRectFn(0, 0, nsRange{}, &actual); got != (nsRect{}) || actual.Location != nsNotFound {
		t.Fatalf("rangeRectFn = %+v actual=%+v, want zero rect / nsNotFound", got, actual)
	}

	// Verify all 4 nsRange/nsNotFound signatures return NSNotFound on panic path too.
	panicCases := []struct {
		name string
		run  func() bool
	}{
		{"self_cmd_nsRange", func() bool {
			fn := wrapObjCMethod(func(objc.ID, objc.SEL) nsRange { panic("r0") }).(func(objc.ID, objc.SEL) nsRange)
			return fn(0, 0) == (nsRange{Location: nsNotFound})
		}},
		{"nsPoint_uint64", func() bool {
			fn := wrapObjCMethod(func(objc.ID, objc.SEL, nsPoint) uint64 { panic("r1") }).(func(objc.ID, objc.SEL, nsPoint) uint64)
			return fn(0, 0, nsPoint{}) == nsNotFound
		}},
		{"nsPoint_nsRange", func() bool {
			fn := wrapObjCMethod(func(objc.ID, objc.SEL, nsPoint) nsRange { panic("r2") }).(func(objc.ID, objc.SEL, nsPoint) nsRange)
			return fn(0, 0, nsPoint{}) == (nsRange{Location: nsNotFound})
		}},
		{"int64_nsRange", func() bool {
			fn := wrapObjCMethod(func(objc.ID, objc.SEL, int64) nsRange { panic("r3") }).(func(objc.ID, objc.SEL, int64) nsRange)
			return fn(0, 0, 0) == (nsRange{Location: nsNotFound})
		}},
	}
	platform.EndActiveFFIGuard(g)
	g.DisarmWatchdog()
	platform.ResetProcessFFIFatalForTest()
	for _, tc := range panicCases {
		gp := platform.NewFFIGuard(nil)
		platform.BeginActiveFFIGuard(gp)
		ok := tc.run()
		tripped := gp.Tripped()
		gp.DisarmWatchdog()
		platform.EndActiveFFIGuard(gp)
		platform.ResetProcessFFIFatalForTest()
		if !ok || !tripped {
			t.Fatalf("%s panic fallback ok=%v tripped=%v, want true/true", tc.name, ok, tripped)
		}
	}
}

func TestFFIFailFastDarwinForeignHandlers(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}

	// Decision handler: cancel invoked once on panic, once on trip, never twice if already called.
	t.Run("WebDecision", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		var calls int
		var lastPolicy uintptr = 99
		blk := objc.NewBlock(func(_ objc.Block, policy uintptr) {
			calls++
			lastPolicy = policy
			// Simulate a synchronous re-entrant panic inside the completion handler;
			// the original panic must remain recorded because CatchActiveFFIPanic ran first.
			platform.CatchActiveFFIPanic("reentrant-decision-boom")
		})
		defer blk.Release()

		wrapped := wrapWebDecisionMethod(func(_ objc.ID, _ objc.SEL, _, _ objc.ID, _ objc.Block, _ *bool) {
			panic("decision-boom")
		})
		wrapped(0, 0, 0, 0, blk)
		if calls != 1 || lastPolicy != 0 || !g.Tripped() || g.Fatal().Value != "decision-boom" {
			t.Fatalf("panic path calls=%d policy=%d fatal=%#v", calls, lastPolicy, g.Fatal())
		}
		lastPolicy = 99
		wrapped(0, 0, 0, 0, blk)
		if calls != 2 || lastPolicy != 0 {
			t.Fatalf("tripped path calls=%d policy=%d, want 2/0", calls, lastPolicy)
		}

		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		platform.ResetProcessFFIFatalForTest()
		g2 := platform.NewFFIGuard(nil)
		defer g2.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g2)
		defer platform.EndActiveFFIGuard(g2)
		calls = 0
		already := wrapWebDecisionMethod(func(_ objc.ID, _ objc.SEL, _, _ objc.ID, d objc.Block, called *bool) {
			*called = true
			webDecision(d, true)
			panic("after-decision-boom")
		})
		already(0, 0, 0, 0, blk)
		if calls != 1 || lastPolicy != 1 || !g2.Tripped() {
			t.Fatalf("after-call panic calls=%d policy=%d tripped=%v, want 1/1/true", calls, lastPolicy, g2.Tripped())
		}
	})

	// Dialog & prompt handlers: cancel invoked once on panic/trip; reqID handoff completes via h.reply.
	t.Run("WebDialogAndPrompt", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		var calls int
		blk := objc.NewBlock(func(objc.Block) { calls++ })
		defer blk.Release()

		alertFn := wrapWebDialogMethod(webRequestAlert, func(_ objc.ID, _ objc.SEL, _, _, _ objc.ID, _ objc.Block, _ *uint64) {
			panic("dialog-boom")
		})
		alertFn(0, 0, 0, 0, 0, blk)
		if calls != 1 || !g.Tripped() {
			t.Fatalf("alert panic calls=%d tripped=%v", calls, g.Tripped())
		}
		alertFn(0, 0, 0, 0, 0, blk)
		if calls != 2 {
			t.Fatalf("alert tripped calls=%d, want 2", calls)
		}

		// Prompt handler with reqID handed off to webDelegates.
		var promptCalls int
		var promptArg uintptr = 99
		promptBlk := objc.NewBlock(func(_ objc.Block, arg uintptr) {
			promptCalls++
			promptArg = arg
		})
		defer promptBlk.Release()
		const fakeDelegate objc.ID = 0x12345678
		origHost := webDelegates[fakeDelegate]
		defer func() {
			if origHost == nil {
				delete(webDelegates, fakeDelegate)
			} else {
				webDelegates[fakeDelegate] = origHost
			}
		}()
		h := &webHost{}
		webDelegates[fakeDelegate] = h

		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		platform.ResetProcessFFIFatalForTest()
		g2 := platform.NewFFIGuard(nil)
		defer g2.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g2)
		defer platform.EndActiveFFIGuard(g2)

		promptFn := wrapWebPromptMethod(func(_ objc.ID, _ objc.SEL, _, _, _, _ objc.ID, handler objc.Block, reqID *uint64) {
			*reqID = h.addRequest(webRequestPrompt, handler)
			panic("prompt-after-handoff")
		})
		promptFn(fakeDelegate, 0, 0, 0, 0, 0, promptBlk)
		if promptCalls != 1 || promptArg != 0 || len(h.requests) != 0 || !g2.Tripped() {
			t.Fatalf("prompt handoff calls=%d arg=%d remaining=%d tripped=%v", promptCalls, promptArg, len(h.requests), g2.Tripped())
		}
		promptArg = 99
		promptFn(fakeDelegate, 0, 0, 0, 0, 0, promptBlk)
		if promptCalls != 2 || promptArg != 0 {
			t.Fatalf("prompt tripped calls=%d arg=%d, want 2/0", promptCalls, promptArg)
		}
	})

	// UNUserNotificationCenter delegate handlers.
	t.Run("UNCenterHandlers", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		var presentCalls int
		var presentOpts uintptr = 99
		presentBlk := objc.NewBlock(func(_ objc.Block, opts uintptr) {
			presentCalls++
			presentOpts = opts
		})
		defer presentBlk.Release()

		willPresent := wrapUNWillPresentMethod(func(_ objc.ID, _ objc.SEL, _, _, _ objc.ID, _ *bool) {
			panic("un-present-boom")
		})
		willPresent(0, 0, 0, 0, objc.ID(presentBlk))
		if presentCalls != 1 || presentOpts != 0 || !g.Tripped() {
			t.Fatalf("willPresent panic calls=%d opts=%d tripped=%v", presentCalls, presentOpts, g.Tripped())
		}
		presentOpts = 99
		willPresent(0, 0, 0, 0, objc.ID(presentBlk))
		if presentCalls != 2 || presentOpts != 0 {
			t.Fatalf("willPresent tripped calls=%d opts=%d, want 2/0", presentCalls, presentOpts)
		}

		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		platform.ResetProcessFFIFatalForTest()
		g2 := platform.NewFFIGuard(nil)
		defer g2.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g2)
		defer platform.EndActiveFFIGuard(g2)

		var receiveCalls int
		receiveBlk := objc.NewBlock(func(objc.Block) { receiveCalls++ })
		defer receiveBlk.Release()

		didReceive := wrapUNDidReceiveMethod(func(_ objc.ID, _ objc.SEL, _, _, _ objc.ID, _ *bool) {
			panic("un-receive-boom")
		})
		didReceive(0, 0, 0, 0, objc.ID(receiveBlk))
		if receiveCalls != 1 || !g2.Tripped() {
			t.Fatalf("didReceive panic calls=%d tripped=%v", receiveCalls, g2.Tripped())
		}
		didReceive(0, 0, 0, 0, objc.ID(receiveBlk))
		if receiveCalls != 2 {
			t.Fatalf("didReceive tripped calls=%d, want 2", receiveCalls)
		}
	})
}

func TestFFIFailFastDarwinBatchAndTeardownShortCircuit(t *testing.T) {
	a := &app{}
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	a.ffi = g
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	var secondRan bool
	var wakes int
	a.queue = []func(){
		func() { g.Catch("batch-boom") },
		func() { secondRan = true },
	}
	// drainPostedBatch pre-signals once before item 0 when budget > 1 (nested
	// loop liveness invariant), then must stop before item 1 and must not
	// signal again from the trailing pending check once tripped.
	a.drainPostedBatch(func() { wakes++ })
	if secondRan || wakes != 1 {
		t.Fatalf("drainPostedBatch after mid-batch trip: secondRan=%v wakes=%d, want false/1", secondRan, wakes)
	}
	// When already tripped on entry, neither callback nor wake may run.
	var lateRan bool
	wakes = 0
	a.queue = []func(){func() { lateRan = true }}
	a.drainPostedBatch(func() { wakes++ })
	if lateRan || wakes != 0 {
		t.Fatalf("drainPostedBatch ran while already tripped: lateRan=%v wakes=%d, want false/0", lateRan, wakes)
	}

	var closedCalled bool
	w := &window{
		app: a,
		h:   &ffiFailFastHandler{onClosed: func() { closedCalled = true }},
	}
	w.teardown()
	if closedCalled {
		t.Fatal("window.teardown called Handler.Closed() after guard tripped")
	}
}

var (
	releaseTripSpyOnce  sync.Once
	releaseTripSpyClass objc.Class
	releaseTripSpyErr   error
	releaseTripSpyCalls atomic.Int32
)

func TestFFIFailFastDarwinReclaimReleasesShortCircuit(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	releaseTripSpyOnce.Do(func() {
		releaseTripSpyClass, releaseTripSpyErr = registerClassGuarded("AmbiTestReleaseTripSpy", objc.GetClass("NSObject"), nil, []objc.MethodDef{
			{Cmd: sel("release"), Fn: func(objc.ID, objc.SEL) {
				releaseTripSpyCalls.Add(1)
				panic("release-boom")
			}},
		})
	})
	if releaseTripSpyErr != nil {
		t.Fatalf("registerClassGuarded: %v", releaseTripSpyErr)
	}
	releaseTripSpyCalls.Store(0)
	obj1 := send(objc.ID(releaseTripSpyClass), "new")
	obj2 := send(objc.ID(releaseTripSpyClass), "new")

	a := &app{pendingReleases: []objc.ID{obj1, obj2}}
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	a.ffi = g
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	a.reclaimPendingDestroys()
	if got := releaseTripSpyCalls.Load(); got != 1 || !g.Tripped() || g.Fatal().Value != "release-boom" {
		t.Fatalf("reclaimPendingDestroys releaseCalls=%d fatal=%#v, want 1/release-boom", got, g.Fatal())
	}
}

var (
	poolDrainSpyOnce     sync.Once
	poolDrainSpyClass    objc.Class
	poolDrainSpyErr      error
	poolDrainSpyReleases atomic.Int32
)

func TestFFIFailFastDarwinWithPoolPanicAndTrip(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	poolDrainSpyOnce.Do(func() {
		poolDrainSpyClass, poolDrainSpyErr = registerClassGuarded("AmbiTestPoolDrainSpy", objc.GetClass("NSObject"), nil, []objc.MethodDef{
			{Cmd: sel("release"), Fn: func(objc.ID, objc.SEL) {
				poolDrainSpyReleases.Add(1)
			}},
		})
	})
	if poolDrainSpyErr != nil {
		t.Fatalf("registerClassGuarded: %v", poolDrainSpyErr)
	}

	autoreleaseProbe := func() {
		obj := send(objc.ID(poolDrainSpyClass), "new")
		send(obj, "autorelease")
	}

	// 1. Normal path drains the autorelease pool exactly once (probe released == 1).
	poolDrainSpyReleases.Store(0)
	var ran bool
	withPool(func() {
		ran = true
		autoreleaseProbe()
	})
	if !ran {
		t.Fatal("withPool did not execute fn")
	}
	if got := poolDrainSpyReleases.Load(); got != 1 {
		t.Fatalf("normal withPool drain releases = %d, want 1", got)
	}

	// 2. Ordinary Go panic skips send(pool, "drain") (probe released == 0).
	poolDrainSpyReleases.Store(0)
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		withPool(func() {
			autoreleaseProbe()
			panic("withpool-go-panic")
		})
	}()
	if gotPanic != "withpool-go-panic" {
		t.Fatalf("withPool panic = %v, want withpool-go-panic", gotPanic)
	}
	if got := poolDrainSpyReleases.Load(); got != 0 {
		t.Fatalf("Go panic withPool drain releases = %d, want 0", got)
	}

	// 3. FFI trip path skips send(pool, "drain") (probe released == 0).
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)
	g.Catch("withpool-ffi-trip")
	poolDrainSpyReleases.Store(0)
	ran = false
	withPool(func() {
		ran = true
		autoreleaseProbe()
	})
	if !ran {
		t.Fatal("withPool skipped fn on tripped guard")
	}
	if got := poolDrainSpyReleases.Load(); got != 0 {
		t.Fatalf("FFI tripped withPool drain releases = %d, want 0", got)
	}
}
