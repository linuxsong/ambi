package main

import (
	"runtime"
	"testing"
	"time"
)

var idleTestSink []byte

func TestMeasureIdleWindowCountsOnlyTheWindow(t *testing.T) {
	quiet := measureIdleWindow(time.Now().Add(50*time.Millisecond), time.Now().Add(250*time.Millisecond), false)
	var wantAllocs, wantBytes uint64
	if runtime.GOOS == "js" && runtime.GOARCH == "wasm" {
		// Go 1.27 runtime/lock_js.go allocates a timeoutEvent in beforeIdle
		// and an event in handleEvent for the wake-up at the window end.
		wantAllocs, wantBytes = 2, 32
	}
	if quiet.allocs != wantAllocs || quiet.allocBytes != wantBytes || quiet.gcCycles != 0 {
		t.Errorf("quiet window counted %d allocations, %d bytes, %d GC cycles, want %d, %d, 0",
			quiet.allocs, quiet.allocBytes, quiet.gcCycles, wantAllocs, wantBytes)
	}

	idleTestSink = make([]byte, 32<<10) // before the window
	now := time.Now()
	settle, end := now.Add(100*time.Millisecond), now.Add(600*time.Millisecond)
	allocated := make(chan time.Time, 1)
	go func() {
		time.Sleep(time.Until(settle.Add(250 * time.Millisecond)))
		idleTestSink = make([]byte, 64<<10)
		allocated <- time.Now()
	}()
	w := measureIdleWindow(settle, end, false)
	at := <-allocated
	if !w.settled.Before(at) || !at.Before(w.at) || w.at.Before(end) {
		t.Fatalf("window %s..%s does not hold the allocation at %s or end at %s", w.settled, w.at, at, end)
	}
	if w.allocBytes < 64<<10 || w.allocBytes >= 96<<10 || w.allocs == 0 {
		t.Errorf("window counted %d bytes in %d allocations, want the 64 KiB made in it only", w.allocBytes, w.allocs)
	}
}
