//go:build !unix && !windows

package main

import "time"

func readProcessCPU() (user, sys time.Duration, ok bool) {
	return 0, 0, false
}
