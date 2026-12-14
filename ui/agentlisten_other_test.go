//go:build !windows

package ui

import (
	"os"
	"testing"
)

func checkAgentSocketPermissions(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", info, err)
	}
}
