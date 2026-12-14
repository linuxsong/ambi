//go:build darwin && !ios && arm64

package main

import (
	"runtime"
	"testing"
)

// TestMetalFrames presents a few frames through a CAMetalLayer that is in
// no window, which exercises the metal mode's frame path headlessly.
func TestMetalFrames(t *testing.T) {
	// Tests run on their own goroutine, not the init-locked main thread;
	// autorelease pools must be drained on the thread that created them.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := load(); err != nil {
		t.Fatal(err)
	}
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	m, err := newMetalTarget(64, 48, 2)
	if err != nil {
		t.Skip(err)
	}
	for n := range 4 {
		if err := m.draw(n); err != nil {
			t.Fatalf("frame %d: %v", n, err)
		}
	}
	send(m.last, "waitUntilCompleted")
	if status := uint64(send(m.last, "status")); status != 4 { // MTLCommandBufferStatusCompleted
		t.Fatalf("present command buffer status %d, error %#x", status, uintptr(send(m.last, "error")))
	}
}
