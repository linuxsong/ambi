package text

import (
	"strings"
	"testing"
)

func TestSetFFIPanicGuardAndDefaultFallback(t *testing.T) {
	origStderr := dwriteFFIWriteStderr
	origExit := dwriteFFIExit
	t.Cleanup(func() {
		SetFFIPanicGuard(nil)
		dwriteFFIWriteStderr = origStderr
		dwriteFFIExit = origExit
	})

	var gotVal any
	SetFFIPanicGuard(func(v any) {
		gotVal = v
	})
	reportDWriteFFIPanic("custom-dwrite-panic")
	if gotVal != "custom-dwrite-panic" {
		t.Fatalf("custom guard got %#v, want custom-dwrite-panic", gotVal)
	}

	// Clearing the guard restores the stderr + exit(2) fail-fast path.
	SetFFIPanicGuard(nil)
	var stderrMsg string
	var exitCode int
	dwriteFFIWriteStderr = func(msg string) { stderrMsg = msg }
	dwriteFFIExit = func(code int) { exitCode = code }

	reportDWriteFFIPanic("unscoped-dwrite-panic")
	if exitCode != 2 {
		t.Fatalf("exitCode = %d, want 2", exitCode)
	}
	if !strings.Contains(stderrMsg, "unscoped-dwrite-panic") || !strings.Contains(stderrMsg, "TestSetFFIPanicGuardAndDefaultFallback") {
		t.Fatalf("stderr output missing panic value or stack:\n%s", stderrMsg)
	}
}
