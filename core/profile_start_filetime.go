//go:build ambi_metrics

package core

import "time"

const (
	windowsEpochTicks  uint64 = 116444736000000000 // 100ns ticks from 1601-01-01 to 1970-01-01
	windowsTicksPerSec uint64 = 10_000_000
)

// filetimeToTime converts a Windows FILETIME (unsigned 100ns intervals since
// 1601-01-01 UTC) to time.Time using unsigned division before int64
// conversion, avoiding signed int64 overflow in windows.Filetime.Nanoseconds.
func filetimeToTime(low, high uint32) time.Time {
	ticks := uint64(high)<<32 | uint64(low)
	if ticks <= windowsEpochTicks {
		return time.Time{}
	}
	sinceEpoch := ticks - windowsEpochTicks
	return time.Unix(int64(sinceEpoch/windowsTicksPerSec), int64((sinceEpoch%windowsTicksPerSec)*100))
}
