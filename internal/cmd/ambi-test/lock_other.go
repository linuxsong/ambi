//go:build !unix && !windows

package main

import (
	"os"
	"path/filepath"
)

func hasKernelProcessLock() bool { return false }

func atomicDowngradeOS() bool { return false }

func defaultExclusiveLockPath() string {
	return filepath.Join(os.TempDir(), "ambi-test-exclusive.lock")
}

func ensureLockDirOS(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

func setCloseOnExecOS(_ *os.File) {}

func tryLockFileOS(_ *os.File, _ bool) (bool, error) {
	return true, nil
}

func unlockFileOS(_ *os.File) error {
	return nil
}
