package platform

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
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
			origWrite := ffiWriteStderr
			ffiWriteStderr = func(msg string) {
				origWrite(msg)
				select {
				case <-claimed:
				default:
					close(claimed)
					time.Sleep(25 * time.Millisecond)
				}
			}
			go FatalFFIPanic("subprocess-bg-wait-exit2")
			<-claimed
			WaitIfFFIFatal()
			os.Exit(0)
		}
		return
	}

	for _, tc := range []struct {
		mode string
		want string
	}{
		{"direct", "subprocess-direct-exit2"},
		{"wait-bg", "subprocess-bg-wait-exit2"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestFatalFFIPanicAndWaitIfFFIFatalSubprocessExit2$")
			cmd.Env = append(os.Environ(), envKey+"="+tc.mode)
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("mode %s: err=%v (want exit code 2)\noutput:\n%s", tc.mode, err, out)
			}
			s := string(out)
			if !strings.Contains(s, "ambi: fatal panic in FFI callback") || !strings.Contains(s, tc.want) {
				t.Fatalf("mode %s: stderr missing header or panic value %q:\n%s", tc.mode, tc.want, s)
			}
		})
	}
}
