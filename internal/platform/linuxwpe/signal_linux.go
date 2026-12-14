//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// kernelSigaction matches the Linux rt_sigaction ABI on amd64 and arm64.
type kernelSigaction struct {
	Handler  uintptr
	Flags    uint64
	Restorer uintptr
	Mask     uint64
}

const saOnStack uint64 = 0x08000000

// SignalState describes the kernel rt_sigaction state for a POSIX signal.
type SignalState struct {
	Signal  string
	Handler uintptr
	Flags   uint64
	OnStack bool
}

// InspectSignal reads the current kernel rt_sigaction configuration for sig
// without modifying it.
func InspectSignal(sig unix.Signal, name string) (SignalState, error) {
	var oldAct kernelSigaction
	_, _, errno := unix.Syscall6(
		unix.SYS_RT_SIGACTION,
		uintptr(sig),
		0,
		uintptr(unsafe.Pointer(&oldAct)),
		8, // sizeof(kernel sigset_t) on linux amd64/arm64
		0,
		0,
	)
	if errno != 0 {
		return SignalState{}, errno
	}
	return SignalState{
		Signal:  name,
		Handler: oldAct.Handler,
		Flags:   oldAct.Flags,
		OnStack: oldAct.Flags&saOnStack != 0,
	}, nil
}

// EnsureSignalOnStack preserves the current handler/restorer/mask for sig and
// adds SA_ONSTACK if missing so Go's runtime does not abort when JavaScriptCore
// handlers fire on a Go goroutine stack (ADR-090 section 4.4).
func EnsureSignalOnStack(sig unix.Signal) (restored bool, err error) {
	var act kernelSigaction
	_, _, errno := unix.Syscall6(
		unix.SYS_RT_SIGACTION,
		uintptr(sig),
		0,
		uintptr(unsafe.Pointer(&act)),
		8,
		0,
		0,
	)
	if errno != 0 {
		return false, errno
	}
	// SIG_DFL (0) and SIG_IGN (1) do not invoke user handlers.
	if act.Handler <= 1 || act.Flags&saOnStack != 0 {
		return false, nil
	}
	act.Flags |= saOnStack
	_, _, errno = unix.Syscall6(
		unix.SYS_RT_SIGACTION,
		uintptr(sig),
		uintptr(unsafe.Pointer(&act)),
		0,
		8,
		0,
		0,
	)
	if errno != 0 {
		return false, errno
	}
	return true, nil
}

// EnsureJSCSignalStacks restores SA_ONSTACK on SIGUSR1 and SIGSEGV if
// JavaScriptCore stripped it during initialization.
func EnsureJSCSignalStacks() {
	_, _ = EnsureSignalOnStack(unix.SIGUSR1)
	_, _ = EnsureSignalOnStack(unix.SIGSEGV)
}
