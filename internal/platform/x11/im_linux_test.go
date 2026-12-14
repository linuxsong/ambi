//go:build linux && !android && (amd64 || arm64)

package x11

import "testing"

func TestIMWatchdogDoesNotReopenDisplayAfterStop(t *testing.T) {
	var opens, closes, writes int
	p := &plat{x: &xlibAPI{
		openDisplay:  func(uintptr) uintptr { opens++; return 0 },
		closeDisplay: func(uintptr) int32 { closes++; return 0 },
		changeProperty: func(uintptr, uint64, uint64, uint64, int32, int32, *byte, int32) int32 {
			writes++
			return 0
		},
		flush: func(uintptr) int32 { return 0 },
	}}
	done := make(chan struct{})
	started, returned := make(chan struct{}), make(chan struct{})
	imWaker.Lock()
	imWaker.dpy = 1
	go func() {
		close(started)
		p.wakeIM(done)
		close(returned)
	}()
	<-started
	close(done)
	imWaker.Unlock()
	p.stopIM()
	<-returned
	// A timer already selected before shutdown can also run entirely after it.
	p.wakeIM(done)
	if opens != 0 || writes != 0 || closes != 1 {
		t.Fatalf("stale wake: opens=%d writes=%d closes=%d", opens, writes, closes)
	}
}
