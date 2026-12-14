//go:build windows

package main

import (
	"time"

	"golang.org/x/sys/windows"
)

func readProcessCPU() (user, sys time.Duration, ok bool) {
	var created, exited, kernel, userTime windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &userTime); err != nil {
		return 0, 0, false
	}
	return time.Duration(userTime.Nanoseconds()), time.Duration(kernel.Nanoseconds()), true
}
