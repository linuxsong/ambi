//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errLockViolation        = syscall.Errno(33) // ERROR_LOCK_VIOLATION
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

func hasKernelProcessLock() bool { return true }

func atomicDowngradeOS() bool { return false }

func defaultExclusiveLockPath() string {
	return filepath.Join(os.TempDir(), "ambi-test-exclusive.lock")
}

func ensureLockDirOS(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

func setCloseOnExecOS(_ *os.File) {}

func tryLockFileOS(f *os.File, exclusive bool) (bool, error) {
	var flags uintptr = lockfileFailImmediately
	if exclusive {
		flags |= lockfileExclusiveLock
	}
	var ol syscall.Overlapped
	r1, _, callErr := procLockFileEx.Call(
		f.Fd(),
		flags,
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 != 0 {
		return true, nil
	}
	if errors.Is(callErr, errLockViolation) {
		return false, nil
	}
	return false, callErr
}

func unlockFileOS(f *os.File) error {
	var ol syscall.Overlapped
	r1, _, callErr := procUnlockFileEx.Call(
		f.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ol)),
	)
	if r1 == 0 {
		return callErr
	}
	return nil
}
