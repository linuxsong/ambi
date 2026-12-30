package text

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
	"time"
)

var (
	dwriteFFIPanicHandler  atomic.Pointer[func(any)]
	dwriteFatalClaimed     atomic.Bool
	dwriteFFIWriteStderr   = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	dwriteFFIExit          = os.Exit
	dwriteFFIHangOnLoser   = true
	dwriteFFIFormatTimeout = 250 * time.Millisecond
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
	dwriteFFIWriteStderr(formatDWriteFatalValueBounded(val))
	dwriteFFIExit(2)
}

func formatDWriteFatalValueBounded(val any) string {
	ch := make(chan string, 1)
	go func() {
		ch <- formatDWriteFatalValue(val)
	}()
	timer := time.NewTimer(dwriteFFIFormatTimeout)
	defer timer.Stop()
	select {
	case msg := <-ch:
		return msg
	case <-timer.C:
		return "panic value: <formatting timed out>\n"
	}
}

func formatDWriteFatalValue(val any) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Sprintf("panic value: <formatting failed: %T>\n", val)
		}
	}()
	return fmt.Sprintf("panic value: %v\n", val)
}
