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
		SetFFITrippedCheck(nil)
		resetDWriteFFITrippedForTest()
		dwriteFFIWriteStderr = origStderr
		dwriteFFIExit = origExit
	})

	if dwriteFFITripped() {
		t.Fatal("dwriteFFITripped() unexpectedly true initially")
	}

	var gotVal any
	SetFFIPanicGuard(func(v any) {
		gotVal = v
	})
	reportDWriteFFIPanic("custom-dwrite-panic")
	if gotVal != "custom-dwrite-panic" {
		t.Fatalf("custom guard got %#v, want custom-dwrite-panic", gotVal)
	}
	if !dwriteFFITripped() {
		t.Fatal("reportDWriteFFIPanic did not latch local tripped bit")
	}

	// Clearing the guard restores the stderr + exit(2) fail-fast path.
	resetDWriteFFITrippedForTest()
	if dwriteFFITripped() {
		t.Fatal("resetDWriteFFITrippedForTest did not clear local tripped bit")
	}
	extTripped := false
	SetFFITrippedCheck(func() bool { return extTripped })
	if dwriteFFITripped() {
		t.Fatal("dwriteFFITripped() true while external predicate false")
	}
	extTripped = true
	if !dwriteFFITripped() {
		t.Fatal("dwriteFFITripped() false while external predicate true")
	}
	// Once external predicate observes a trip, dwriteFFITripped latches locally and
	// stays monotonically true even after extTripped clears and SetFFITrippedCheck(nil).
	extTripped = false
	SetFFITrippedCheck(nil)
	if !dwriteFFITripped() {
		t.Fatal("dwriteFFITripped() failed to latch monotonically after external trip")
	}
	resetDWriteFFITrippedForTest()
	if dwriteFFITripped() {
		t.Fatal("dwriteFFITripped() stayed true after resetDWriteFFITrippedForTest")
	}

	SetFFIPanicGuard(nil)
	var stderrMsg string
	var exitCode int
	dwriteFFIWriteStderr = func(msg string) { stderrMsg = msg }
	dwriteFFIExit = func(code int) { exitCode = code }

	reportDWriteFFIPanic("unscoped-dwrite-panic")
	if exitCode != 2 {
		t.Fatalf("exitCode = %d, want 2", exitCode)
	}
	if !dwriteFFITripped() {
		t.Fatal("default fallback path did not latch local tripped bit")
	}
	if !strings.Contains(stderrMsg, "unscoped-dwrite-panic") || !strings.Contains(stderrMsg, "TestSetFFIPanicGuardAndDefaultFallback") {
		t.Fatalf("stderr output missing panic value or stack:\n%s", stderrMsg)
	}
}
