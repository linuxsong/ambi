//go:build ambi_metrics && linux && !android && (amd64 || arm64)

package x11

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/linuxsong/ambi/internal/testexcl"
)

// TestCoalescedMotionKeepsEarliestTime checks that coalesced MotionNotify
// events report the earliest coalesced time (D1168).
func TestCoalescedMotionKeepsEarliestTime(t *testing.T) {
	testexcl.Exclusive(t)
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		t.Fatal(err)
	}
	now := uint64(ts.Sec*1000 + ts.Nsec/1e6)

	var r recorder
	w := &window{id: 1, h: &r}
	queued := 0
	w.p = &plat{scale: 1, x: &xlibAPI{
		eventsQueued: func(uintptr, int32) int32 { return int32(queued) },
		peekEvent: func(_ uintptr, ev *xEvent) int32 {
			a := eventAs[xAnyEvent](ev)
			a.Type, a.Window = evMotionNotify, 1
			return 1
		},
	}}
	// motion handles a MotionNotify sent age ms ago with behind more
	// motions queued after it.
	motion := func(x int32, age uint64, behind int) {
		var ev xEvent
		e := eventAs[xMotionEvent](&ev)
		e.Type, e.Window, e.X, e.Time = evMotionNotify, 1, x, now-age
		queued = behind
		w.handle(&ev)
	}
	motion(1, 30, 2)
	motion(2, 20, 1)
	motion(3, 10, 0)
	motion(4, 5, 0) // not coalesced: its own time

	if len(r.pointers) != 2 || r.pointers[0].X != 3 || r.pointers[1].X != 4 {
		t.Fatalf("pointers = %+v, want the moves to 3 and 4", r.pointers)
	}
	first, second := r.pointers[0].Time, r.pointers[1].Time
	if first.IsZero() || second.IsZero() {
		t.Fatalf("times = %v, %v; want both set", first, second)
	}
	// 30 ms and 5 ms old: the coalesced move keeps the first event's time
	// (10 ms old would give 5 ms) and the next move does not inherit it.
	if gap := second.Sub(first); gap < 20*time.Millisecond || gap > 30*time.Millisecond {
		t.Fatalf("gap between the moves = %v, want about 25ms", gap)
	}
}
