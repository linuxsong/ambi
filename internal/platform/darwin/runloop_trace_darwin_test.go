//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/runlooptrace"
)

// TestGUIRunLoopTrace checks the hooks that AMBI_RUNLOOP_TRACE turns on
// (D3523): NSApp's sendEvent:, the scroll handler and the run loop itself
// land in the trace.
func TestGUIRunLoopTrace(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi run loop trace", Width: 300, Height: 200, Hidden: true}, &recorder{})
	path := filepath.Join(t.TempDir(), "runloop.trace")
	var stamp float64
	onMain(t, func() {
		if err := gui.traceRunLoop(path); err != nil {
			t.Error(err)
			return
		}
		// An application-defined event, which sendEvent: delivers nowhere.
		send(gui.nsApp, "sendEvent:", send(class("NSEvent"),
			"otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:",
			uint64(15), nsPoint{}, uint64(0), 1.5, int64(0), objc.ID(0), int16(0), int64(0), int64(0)))
		ev := scrollEvent(t, true, -6, 0)
		stamp = msgF64(ev, sel("timestamp"))
		send(w.view, "scrollWheel:", ev)
	})
	if t.Failed() {
		return
	}
	// Post only once the loop has reached BeforeWaiting: a post that lands
	// earlier is handled before the loop sleeps, and no wake is recorded.
	// Once BeforeWaiting has run, the loop sleeps, and the post wakes it.
	waitFor(t, "a wait0 record", time.Second, func() bool {
		b, err := os.ReadFile(path)
		return err == nil && bytes.Contains(b, []byte(" wait0 "))
	})
	onMain(t, func() {})
	onMain(t, gui.stopRunLoopTrace)

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := runlooptrace.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[runlooptrace.Kind]int{}
	// The system may send its own events while the trace runs; only the
	// synthesized one must appear, exactly once.
	var ours int
	var others []runlooptrace.Record
	for _, r := range tr.Records {
		seen[r.Kind]++
		switch {
		case r.Kind == runlooptrace.Send && r.Arg == 1.5 && r.Aux == 15:
			ours++
		case r.Kind == runlooptrace.Send:
			others = append(others, r)
		case r.Kind == runlooptrace.Scroll && r.Arg != stamp:
			t.Errorf("scroll record %+v, want the event's timestamp %v", r, stamp)
		}
	}
	if ours != 1 {
		t.Errorf("%d send records of the application-defined event at 1.5, want 1; other send records: %+v", ours, others)
	}
	for _, k := range []runlooptrace.Kind{runlooptrace.Clock, runlooptrace.Scroll,
		runlooptrace.Handled, runlooptrace.Wait1, runlooptrace.Wake} {
		if seen[k] == 0 {
			t.Errorf("no %v record; recorded %v", k, seen)
		}
	}
}
