//go:build !darwin && !linux && !windows

package main

import "time"

// osSleep falls back to a Go timer, which can grow a runtime timer heap and
// allocate 16 B inside the window (FOLLOWUPS item 17(g)).
func osSleep(d time.Duration) {
	time.Sleep(d)
}
