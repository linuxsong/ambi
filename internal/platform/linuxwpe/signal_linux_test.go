//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestInspectAndEnsureSignalOnStack(t *testing.T) {
	st, err := InspectSignal(unix.SIGSEGV, "SIGSEGV")
	if err != nil {
		t.Fatalf("InspectSignal(SIGSEGV) err: %v", err)
	}
	if !st.OnStack {
		t.Fatalf("Go runtime SIGSEGV missing SA_ONSTACK: %+v", st)
	}
	restored, err := EnsureSignalOnStack(unix.SIGSEGV)
	if err != nil {
		t.Fatalf("EnsureSignalOnStack(SIGSEGV) err: %v", err)
	}
	if restored {
		t.Fatal("EnsureSignalOnStack reported restored=true when SA_ONSTACK was already set")
	}
	EnsureJSCSignalStacks()
}
