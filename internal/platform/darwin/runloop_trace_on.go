//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/runlooptrace"
)

// runLoopTraceEnv turns on the main run loop trace (D3523): "1" writes
// runloop.trace into the AMBI_PROFILE directory, any other value names the
// file.
const runLoopTraceEnv = "AMBI_RUNLOOP_TRACE"

// startRunLoopTrace starts the trace that runLoopTraceEnv asks for; it runs
// on the main thread once NSApp exists.
func (a *app) startRunLoopTrace() {
	path := os.Getenv(runLoopTraceEnv)
	switch path {
	case "", "0":
		return
	case "1":
		dir := os.Getenv("AMBI_PROFILE")
		if dir == "" {
			fmt.Fprintf(os.Stderr, "darwin: %s=1 needs AMBI_PROFILE\n", runLoopTraceEnv)
			return
		}
		path = filepath.Join(dir, "runloop.trace")
	}
	if err := a.traceRunLoop(path); err != nil {
		fmt.Fprintln(os.Stderr, "darwin:", err)
	}
}

func (a *app) traceRunLoop(path string) error {
	runlooptrace.SetPanicGuard(platform.ActiveFFITripped, platform.CatchActiveFFIPanic)
	if err := runlooptrace.Start(path); err != nil {
		return err
	}
	if err := runlooptrace.InterceptSendEvent(a.nsApp); err != nil {
		_ = runlooptrace.Stop()
		return err
	}
	return nil
}

func (*app) stopRunLoopTrace() {
	if err := runlooptrace.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "darwin: run loop trace:", err)
	}
}

func traceScroll(event objc.ID) { runlooptrace.Event(runlooptrace.Scroll, event) }

func traceScrollHandled() { runlooptrace.Add(runlooptrace.Handled, 0, 0) }

// traceTick records a frame callback: from the display link, or from the
// fallback timer.
func traceTick(timer bool) {
	var aux uint32
	if timer {
		aux = 1
	}
	runlooptrace.Add(runlooptrace.Tick, 0, aux)
}

func traceTickEnd() { runlooptrace.Add(runlooptrace.TickEnd, 0, 0) }
