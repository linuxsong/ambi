package platform

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
)

var (
	ffiFatalClaimed atomic.Bool
	ffiWriteStderr  = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	ffiExit         = os.Exit
	ffiHangOnLoser  = true
)

// FatalFFIPanic prints the full stack trace and panic value to stderr and
// terminates the process immediately with exit code 2 when an unrecovered Go
// panic reaches an OS, GPU, or text FFI callback boundary (ADR-127 §6.3, D4723).
// Concurrent callers block while the first caller writes stderr and exits.
func FatalFFIPanic(val any) {
	if !ffiFatalClaimed.CompareAndSwap(false, true) {
		if ffiHangOnLoser {
			select {}
		}
		return
	}
	// Write the fixed header and raw stack BEFORE formatting val so that a
	// panicking Error()/String() method cannot prevent the stack trace from
	// reaching stderr or deadlock termination.
	ffiWriteStderr("ambi: fatal panic in FFI callback\n" + string(debug.Stack()))
	ffiWriteStderr(formatFatalFFIValue(val))
	ffiExit(2)
}

// WaitIfFFIFatal blocks if a background FFI callback has already claimed fatal
// termination and is writing stderr before os.Exit(2), preventing Platform.Run
// from returning and letting main exit(0) first.
func WaitIfFFIFatal() {
	if ffiFatalClaimed.Load() && ffiHangOnLoser {
		select {}
	}
}

func formatFatalFFIValue(val any) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Sprintf("panic value: <formatting failed: %T>\n", val)
		}
	}()
	return fmt.Sprintf("panic value: %v\n", val)
}
