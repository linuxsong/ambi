//go:build windows

package main

import (
	"time"

	"golang.org/x/sys/windows"
)

// osSleep blocks the calling thread in SleepEx for at least d. Unlike a Go
// timer it never enters the runtime's timer heaps, so it does not allocate
// once the lazy SleepEx lookup has been warmed (FOLLOWUPS item 17(g)).
func osSleep(d time.Duration) {
	deadline := time.Now().Add(d)
	for left := d; left > 0; left = time.Until(deadline) {
		ms := (min(left, time.Hour) + time.Millisecond - 1) / time.Millisecond
		windows.SleepEx(uint32(ms), false)
	}
}
