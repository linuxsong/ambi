package text

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
)

var (
	dwriteFFIPanicGuard  atomic.Pointer[func(any)]
	dwriteFFIWriteStderr = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	dwriteFFIExit        = os.Exit
)

// SetFFIPanicGuard installs or clears the process-wide handler invoked when a
// native text FFI callback recovers a Go panic. Passing nil clears the custom
// handler and restores the default stderr+exit(2) fail-fast behavior.
func SetFFIPanicGuard(fn func(any)) {
	if fn == nil {
		dwriteFFIPanicGuard.Store(nil)
		return
	}
	dwriteFFIPanicGuard.Store(&fn)
}

func reportDWriteFFIPanic(val any) {
	if ptr := dwriteFFIPanicGuard.Load(); ptr != nil && *ptr != nil {
		(*ptr)(val)
		return
	}
	dwriteFFIWriteStderr(fmt.Sprintf("ambi: fatal panic in DirectWrite FFI callback: %v\n%s", val, debug.Stack()))
	dwriteFFIExit(2)
}
