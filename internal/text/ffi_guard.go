package text

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
)

var (
	dwriteFFIPanicGuard   atomic.Pointer[func(any)]
	dwriteFFITrippedCheck atomic.Pointer[func() bool]
	dwriteFFITrippedLocal atomic.Bool
	dwriteFFIWriteStderr  = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	dwriteFFIExit         = os.Exit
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

// SetFFITrippedCheck installs or clears the process-wide predicate reporting
// whether an active FFI panic guard has already tripped. Passing nil clears
// the external predicate while preserving any locally latched DirectWrite trip.
func SetFFITrippedCheck(fn func() bool) {
	if fn == nil {
		dwriteFFITrippedCheck.Store(nil)
		return
	}
	dwriteFFITrippedCheck.Store(&fn)
}

func dwriteFFITripped() bool {
	if dwriteFFITrippedLocal.Load() {
		return true
	}
	if ptr := dwriteFFITrippedCheck.Load(); ptr != nil && *ptr != nil && (*ptr)() {
		dwriteFFITrippedLocal.Store(true)
		return true
	}
	return false
}

func resetDWriteFFITrippedForTest() {
	dwriteFFITrippedLocal.Store(false)
}

func reportDWriteFFIPanic(val any) {
	dwriteFFITrippedLocal.Store(true)
	if ptr := dwriteFFIPanicGuard.Load(); ptr != nil && *ptr != nil {
		(*ptr)(val)
		return
	}
	dwriteFFIWriteStderr(fmt.Sprintf("ambi: fatal panic in DirectWrite FFI callback: %v\n%s", val, debug.Stack()))
	dwriteFFIExit(2)
}
