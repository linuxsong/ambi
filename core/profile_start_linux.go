//go:build ambi_metrics && linux && !android

package core

import (
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func processStartTime() time.Time {
	const clockTicksKey = 17 // AT_CLKTCK
	var ticksPerSecond int64
	auxv, err := unix.Auxv()
	if err != nil {
		return time.Time{}
	}
	for _, entry := range auxv {
		if entry[0] == clockTicksKey {
			ticksPerSecond = int64(entry[1])
			break
		}
	}
	if ticksPerSecond <= 0 {
		return time.Time{}
	}

	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return time.Time{}
	}
	// Field 2 is parenthesized and can contain spaces or ')'.
	// The tail starts at field 3; starttime is field 22 (index 19 in tail).
	tail := strings.LastIndexByte(string(stat), ')')
	if tail == -1 {
		return time.Time{}
	}
	fields := strings.Fields(string(stat[tail+1:]))
	if len(fields) <= 19 {
		return time.Time{}
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks < 0 {
		return time.Time{}
	}

	var boot unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &boot); err != nil {
		return time.Time{}
	}
	now := time.Now()
	sinceBoot := time.Duration(boot.Nano())
	created := time.Duration(ticks/ticksPerSecond)*time.Second +
		time.Duration(ticks%ticksPerSecond)*time.Second/time.Duration(ticksPerSecond)
	if created > sinceBoot {
		return time.Time{}
	}
	return now.Add(created - sinceBoot)
}
