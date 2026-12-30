package text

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

type panickingDWriteErr struct{}

func (panickingDWriteErr) Error() string {
	panic("dwrite-format-boom")
}

type reentrantDWriteErr struct{}

func (reentrantDWriteErr) Error() string {
	reportDWriteFFIPanic("dwrite-reentrant-inside-error")
	return "unreachable"
}

type blockingDWriteErr struct {
	unblock <-chan struct{}
}

func (b blockingDWriteErr) Error() string {
	<-b.unblock
	return "unblocked"
}

func TestSetFFIPanicHandlerAndDefaultFallback(t *testing.T) {
	origStderr, origExit, origHang, origTimeout := dwriteFFIWriteStderr, dwriteFFIExit, dwriteFFIHangOnLoser, dwriteFFIFormatTimeout
	unblock := make(chan struct{})
	t.Cleanup(func() {
		close(unblock)
		SetFFIPanicHandler(nil)
		dwriteFFIWriteStderr, dwriteFFIExit, dwriteFFIHangOnLoser, dwriteFFIFormatTimeout = origStderr, origExit, origHang, origTimeout
		dwriteFatalClaimed.Store(false)
	})
	dwriteFatalClaimed.Store(false)
	dwriteFFIHangOnLoser = false

	var gotVal any
	SetFFIPanicHandler(func(v any) {
		gotVal = v
	})
	reportDWriteFFIPanic("custom-dwrite-panic")
	if gotVal != "custom-dwrite-panic" {
		t.Fatalf("custom handler got %#v, want custom-dwrite-panic", gotVal)
	}

	// Clearing the handler restores the default CAS stderr + exit(2) path.
	SetFFIPanicHandler(nil)
	var mu sync.Mutex
	var buf bytes.Buffer
	var exitCode atomic.Int32
	var exitCalls atomic.Int32
	dwriteFFIWriteStderr = func(msg string) {
		mu.Lock()
		buf.WriteString(msg)
		mu.Unlock()
	}
	dwriteFFIExit = func(code int) {
		exitCalls.Add(1)
		exitCode.Store(int32(code))
	}

	reportDWriteFFIPanic("unscoped-dwrite-panic")
	reportDWriteFFIPanic("second-suppressed")
	if exitCode.Load() != 2 || exitCalls.Load() != 1 {
		t.Fatalf("exit=(code=%d, calls=%d), want (2, 1)", exitCode.Load(), exitCalls.Load())
	}
	out := buf.String()
	if !strings.Contains(out, "unscoped-dwrite-panic") || !strings.Contains(out, "TestSetFFIPanicHandlerAndDefaultFallback") || strings.Contains(out, "second-suppressed") {
		t.Fatalf("stderr mismatch:\n%s", out)
	}

	// Panicking Error() still emits stack trace and safe formatted panic error.
	dwriteFatalClaimed.Store(false)
	buf.Reset()
	exitCalls.Store(0)
	reportDWriteFFIPanic(panickingDWriteErr{})
	out = buf.String()
	if exitCalls.Load() != 1 ||
		!strings.Contains(out, "TestSetFFIPanicHandlerAndDefaultFallback") ||
		!strings.Contains(out, "panic value:") ||
		!strings.Contains(out, "dwrite-format-boom") {
		t.Fatalf("panicking value format mismatch: calls=%d out:\n%s", exitCalls.Load(), out)
	}

	// Blocking Error() hits bounded format timeout and still exits(2).
	dwriteFatalClaimed.Store(false)
	buf.Reset()
	exitCalls.Store(0)
	dwriteFFIFormatTimeout = 20 * time.Millisecond
	reportDWriteFFIPanic(blockingDWriteErr{unblock: unblock})
	out = buf.String()
	if exitCalls.Load() != 1 ||
		!strings.Contains(out, "TestSetFFIPanicHandlerAndDefaultFallback") ||
		!strings.Contains(out, "panic value: <formatting timed out>") {
		t.Fatalf("blocking value timeout mismatch: calls=%d out:\n%s", exitCalls.Load(), out)
	}
}

func TestReportDWriteFFIPanicReentrantErrorSubprocessExit2(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("os/exec subprocess tests are not supported on js/wasm")
	}

	const envKey = "AMBI_TEST_TEXT_DWRITE_REENTRANT_FFI"
	if os.Getenv(envKey) == "1" {
		// Production default dwriteFFIHangOnLoser == true, nil handler.
		SetFFIPanicHandler(nil)
		reportDWriteFFIPanic(reentrantDWriteErr{})
		os.Exit(0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReportDWriteFFIPanicReentrantErrorSubprocessExit2$")
	cmd.Env = append(os.Environ(), envKey+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("subprocess timed out: %v\noutput:\n%s", ctx.Err(), out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("err=%v (want exit code 2)\noutput:\n%s", err, out)
	}
	s := string(out)
	for _, want := range []string{"ambi: fatal panic in DirectWrite FFI callback", "TestReportDWriteFFIPanicReentrantErrorSubprocessExit2", "panic value: <formatting timed out>"} {
		if !strings.Contains(s, want) {
			t.Fatalf("stderr missing %q:\n%s", want, s)
		}
	}
}
