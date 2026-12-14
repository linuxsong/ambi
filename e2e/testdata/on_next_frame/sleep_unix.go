//go:build darwin || linux

package main

import (
	"time"

	"golang.org/x/sys/unix"
)

// osSleep blocks the calling thread in select(2) for at least d without
// touching the Go runtime timer heap, avoiding spurious allocations inside
// zero-allocation idle windows.
func osSleep(d time.Duration) {
	deadline := time.Now().Add(d)
	for left := d; left > 0; left = time.Until(deadline) {
		tv := unix.NsecToTimeval(min(left, time.Hour).Nanoseconds())
		_, _ = unix.Select(0, nil, nil, nil, &tv)
	}
}
