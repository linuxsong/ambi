//go:build unix

package ui

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func skipIfSandboxSocketBlocked(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, syscall.EPERM) {
		return
	}
	if os.Getenv("AMBI_REQUIRE_SOCKETS") == "1" {
		t.Fatalf("live socket blocked by sandbox while AMBI_REQUIRE_SOCKETS=1: %v", err)
	}
	t.Skipf("live socket blocked by sandbox (EPERM); set AMBI_REQUIRE_SOCKETS=1 to require it: %v", err)
}
