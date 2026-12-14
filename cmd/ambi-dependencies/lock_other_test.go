//go:build !(darwin && !ios) && !(linux && !android) && !windows

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestUnsupportedInstallLock(t *testing.T) {
	if locked, err := tryLockFileOS(nil); locked || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("tryLockFileOS = %v, %v", locked, err)
	}
	root := t.TempDir()
	thirdParty := filepath.Join(root, "third_party")
	backup := filepath.Join(thirdParty, "wgpu", ".backup-linux-amd64-interrupted")
	if err := os.MkdirAll(backup, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(command string, extra ...string) error {
		args := []string{command, "-dir", root, "-target", "linux-amd64", "-components", "wgpu"}
		return runCLI(t.Context(), append(args, extra...), io.Discard, io.Discard)
	}
	if err := run("list"); err != nil {
		t.Fatal(err)
	}
	if err := run("install", "-dry-run"); err != nil {
		t.Fatal(err)
	}
	if err := run("install", "-offline"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("install = %v, want unsupported lock", err)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("interrupted backup changed: %v", err)
	}
	for _, name := range []string{".locks", "wgpu/linux-amd64"} {
		if _, err := os.Stat(filepath.Join(thirdParty, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected install residue at %s: %v", name, err)
		}
	}
}
