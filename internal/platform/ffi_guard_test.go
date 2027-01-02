package platform

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type panickingErrorVal struct{}

func (panickingErrorVal) Error() string {
	panic("reentrant-error-format-boom")
}

type reentrantFatalErrorVal struct{}

func (reentrantFatalErrorVal) Error() string {
	FatalFFIPanic("reentrant-inside-error")
	return "unreachable"
}

type blockingErrorVal struct {
	unblock <-chan struct{}
}

func (b blockingErrorVal) Error() string {
	<-b.unblock
	return "unblocked"
}

func resetFFIFatalForLocalTest() {
	ffiFatalClaimed.Store(false)
}

func TestFatalFFIPanicWritesStackThenValueAndExits2(t *testing.T) {
	origWrite, origExit, origHang := ffiWriteStderr, ffiExit, ffiHangOnLoser
	t.Cleanup(func() {
		ffiWriteStderr, ffiExit, ffiHangOnLoser = origWrite, origExit, origHang
		resetFFIFatalForLocalTest()
	})
	resetFFIFatalForLocalTest()
	ffiHangOnLoser = false

	var buf bytes.Buffer
	var exitCode atomic.Int32
	var exitCalls atomic.Int32
	ffiWriteStderr = func(msg string) { buf.WriteString(msg) }
	ffiExit = func(code int) {
		exitCalls.Add(1)
		exitCode.Store(int32(code))
	}

	FatalFFIPanic("direct-ffi-boom")
	if got := exitCode.Load(); got != 2 || exitCalls.Load() != 1 {
		t.Fatalf("exit=(code=%d, calls=%d), want (2, 1)", got, exitCalls.Load())
	}
	out := buf.String()
	stackIdx := strings.Index(out, "TestFatalFFIPanicWritesStackThenValueAndExits2")
	valIdx := strings.Index(out, "panic value: direct-ffi-boom")
	if stackIdx < 0 || valIdx < 0 || stackIdx >= valIdx {
		t.Fatalf("stderr must contain stack trace before panic value:\n%s", out)
	}

	// Second concurrent/sequential caller is suppressed while first caller owns exit.
	FatalFFIPanic("second-ffi-boom")
	if exitCalls.Load() != 1 || strings.Contains(buf.String(), "second-ffi-boom") {
		t.Fatalf("second caller leaked exit/output: calls=%d out=%s", exitCalls.Load(), buf.String())
	}
}

func TestFatalFFIPanicSurvivesPanickingValueFormatAndConcurrentCallers(t *testing.T) {
	origWrite, origExit, origHang := ffiWriteStderr, ffiExit, ffiHangOnLoser
	t.Cleanup(func() {
		ffiWriteStderr, ffiExit, ffiHangOnLoser = origWrite, origExit, origHang
		resetFFIFatalForLocalTest()
	})
	resetFFIFatalForLocalTest()
	ffiHangOnLoser = false

	var mu sync.Mutex
	var buf bytes.Buffer
	var exitCalls atomic.Int32
	ffiWriteStderr = func(msg string) {
		mu.Lock()
		buf.WriteString(msg)
		mu.Unlock()
	}
	ffiExit = func(code int) {
		if code != 2 {
			t.Errorf("exit code = %d, want 2", code)
		}
		exitCalls.Add(1)
	}

	// Panicking Error() method must not deadlock or hide the raw stack trace.
	FatalFFIPanic(panickingErrorVal{})
	if exitCalls.Load() != 1 {
		t.Fatalf("exitCalls = %d, want 1", exitCalls.Load())
	}
	out := buf.String()
	if !strings.Contains(out, "TestFatalFFIPanicSurvivesPanickingValueFormatAndConcurrentCallers") ||
		!strings.Contains(out, "panic value:") ||
		!strings.Contains(out, "reentrant-error-format-boom") {
		t.Fatalf("stderr missing stack or safe formatted panic error:\n%s", out)
	}

	// Concurrent callers race on atomic.Bool CAS: exactly one writes and exits.
	resetFFIFatalForLocalTest()
	buf.Reset()
	exitCalls.Store(0)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			FatalFFIPanic("concurrent-ffi-boom")
		})
	}
	close(start)
	wg.Wait()
	if exitCalls.Load() != 1 {
		t.Fatalf("concurrent exitCalls = %d, want 1", exitCalls.Load())
	}
	if strings.Count(buf.String(), "panic value: concurrent-ffi-boom") != 1 {
		t.Fatalf("expected exactly 1 panic value line, got:\n%s", buf.String())
	}
}

func TestWaitIfFFIFatalNoOpWhenUnclaimed(t *testing.T) {
	resetFFIFatalForLocalTest()
	WaitIfFFIFatal()
}

func TestFatalFFIPanicFormatTimeoutFallback(t *testing.T) {
	origWrite, origExit, origHang, origTimeout := ffiWriteStderr, ffiExit, ffiHangOnLoser, ffiFormatTimeout
	unblock := make(chan struct{})
	t.Cleanup(func() {
		close(unblock)
		ffiWriteStderr, ffiExit, ffiHangOnLoser, ffiFormatTimeout = origWrite, origExit, origHang, origTimeout
		resetFFIFatalForLocalTest()
	})
	resetFFIFatalForLocalTest()
	ffiHangOnLoser = false
	ffiFormatTimeout = 20 * time.Millisecond

	var mu sync.Mutex
	var buf bytes.Buffer
	var exitCode atomic.Int32
	ffiWriteStderr = func(msg string) {
		mu.Lock()
		buf.WriteString(msg)
		mu.Unlock()
	}
	ffiExit = func(code int) {
		exitCode.Store(int32(code))
	}

	FatalFFIPanic(blockingErrorVal{unblock: unblock})
	if exitCode.Load() != 2 {
		t.Fatalf("exitCode = %d, want 2", exitCode.Load())
	}
	out := buf.String()
	for _, want := range []string{"ambi: fatal panic in FFI callback", "TestFatalFFIPanicFormatTimeoutFallback", "panic value: <formatting timed out>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr missing %q:\n%s", want, out)
		}
	}
}

func TestFatalFFIPanicAndWaitIfFFIFatalSubprocessExit2(t *testing.T) {
	const envKey = "AMBI_TEST_PLATFORM_FATAL_FFI_MODE"
	if mode := os.Getenv(envKey); mode != "" {
		switch mode {
		case "direct":
			FatalFFIPanic("subprocess-direct-exit2")
		case "wait-bg":
			// Hold first caller briefly between claiming fatal and os.Exit(2) while
			// main calls WaitIfFFIFatal() so exit(0) cannot race ahead of exit(2).
			claimed := make(chan struct{})
			var claimedOnce sync.Once
			origWrite := ffiWriteStderr
			ffiWriteStderr = func(msg string) {
				origWrite(msg)
				claimedOnce.Do(func() {
					close(claimed)
					time.Sleep(25 * time.Millisecond)
				})
			}
			go FatalFFIPanic("subprocess-bg-wait-exit2")
			<-claimed
			WaitIfFFIFatal()
			os.Exit(0)
		case "reentrant-error":
			// Production default ffiHangOnLoser == true: Error() re-enters
			// FatalFFIPanic and blocks on loser select {}; bounded formatting
			// must time out cleanly and still exit(2) with the raw stack.
			FatalFFIPanic(reentrantFatalErrorVal{})
		}
		return
	}

	if runtime.GOOS == "js" {
		t.Skip("os/exec subprocess tests are not supported on js/wasm")
	}

	for _, tc := range []struct {
		mode string
		want []string
	}{
		{"direct", []string{"ambi: fatal panic in FFI callback", "subprocess-direct-exit2"}},
		{"wait-bg", []string{"ambi: fatal panic in FFI callback", "subprocess-bg-wait-exit2"}},
		{"reentrant-error", []string{"ambi: fatal panic in FFI callback", "TestFatalFFIPanicAndWaitIfFFIFatalSubprocessExit2", "panic value: <formatting timed out>"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFatalFFIPanicAndWaitIfFFIFatalSubprocessExit2$")
			cmd.Env = append(os.Environ(), envKey+"="+tc.mode)
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("mode %s timed out: %v\noutput:\n%s", tc.mode, ctx.Err(), out)
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("mode %s: err=%v (want exit code 2)\noutput:\n%s", tc.mode, err, out)
			}
			s := string(out)
			for _, want := range tc.want {
				if !strings.Contains(s, want) {
					t.Fatalf("mode %s: stderr missing %q:\n%s", tc.mode, want, s)
				}
			}
		})
	}
}
