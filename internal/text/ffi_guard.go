package text

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
)

var (
	dwriteFFIPanicHandler atomic.Pointer[func(any)]
	dwriteFatalClaimed    atomic.Bool
	dwriteFFIWriteStderr  = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	dwriteFFIExit         = os.Exit
	dwriteFFIHangOnLoser  = true
)

// SetFFIPanicHandler installs or clears the process-wide handler invoked when a
// native text FFI callback recovers a Go panic (ADR-127 §6.3, D4723). Passing
// nil restores the default atomic-CAS stderr + os.Exit(2) fail-fast behavior.
func SetFFIPanicHandler(fn func(any)) {
	if fn == nil {
		dwriteFFIPanicHandler.Store(nil)
		return
	}
	dwriteFFIPanicHandler.Store(&fn)
}

func reportDWriteFFIPanic(val any) {
	if ptr := dwriteFFIPanicHandler.Load(); ptr != nil && *ptr != nil {
		(*ptr)(val)
		return
	}
	if !dwriteFatalClaimed.CompareAndSwap(false, true) {
		if dwriteFFIHangOnLoser {
			select {}
		}
		return
	}
	dwriteFFIWriteStderr("ambi: fatal panic in DirectWrite FFI callback\n" + string(debug.Stack()))
	dwriteFFIWriteStderr(formatDWriteFatalValue(val))
	dwriteFFIExit(2)
}

func formatDWriteFatalValue(val any) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Sprintf("panic value: <formatting failed: %T>\n", val)
		}
	}()
	return fmt.Sprintf("panic value: %v\n", val)
}
