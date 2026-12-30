package text

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type panickingDWriteErr struct{}

func (panickingDWriteErr) Error() string {
	panic("dwrite-format-boom")
}

func TestSetFFIPanicHandlerAndDefaultFallback(t *testing.T) {
	origStderr, origExit, origHang := dwriteFFIWriteStderr, dwriteFFIExit, dwriteFFIHangOnLoser
	t.Cleanup(func() {
		SetFFIPanicHandler(nil)
		dwriteFFIWriteStderr, dwriteFFIExit, dwriteFFIHangOnLoser = origStderr, origExit, origHang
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
}
