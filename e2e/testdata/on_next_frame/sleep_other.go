//go:build !darwin && !linux && !windows

package main

import "time"

func osSleep(d time.Duration) {
	time.Sleep(d)
}
