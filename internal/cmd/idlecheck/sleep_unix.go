//go:build darwin || linux

package main

import (
	"time"

	"golang.org/x/sys/unix"
)

// osSleep blocks the calling thread in select(2) for at least d. Unlike a Go
// timer it never enters the runtime's timer heaps, so it does not allocate
// (FOLLOWUPS item 17(g)).
func osSleep(d time.Duration) {
	deadline := time.Now().Add(d)
	for left := d; left > 0; left = time.Until(deadline) {
		tv := unix.NsecToTimeval(min(left, time.Hour).Nanoseconds())
		// A signal such as the runtime's preemption signal ends the call
		// early, and Darwin does not update tv, so sleep again until the
		// deadline.
		_, _ = unix.Select(0, nil, nil, nil, &tv)
	}
}
