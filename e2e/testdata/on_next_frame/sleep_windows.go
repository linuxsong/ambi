//go:build windows

package main

import (
	"time"

	"golang.org/x/sys/windows"
)

// osSleep blocks the calling thread in SleepEx for at least d without
// touching the Go runtime timer heap once warmed.
func osSleep(d time.Duration) {
	deadline := time.Now().Add(d)
	for left := d; left > 0; left = time.Until(deadline) {
		ms := (min(left, time.Hour) + time.Millisecond - 1) / time.Millisecond
		windows.SleepEx(uint32(ms), false)
	}
}
