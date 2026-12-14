//go:build windows

package win32

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// messageTime converts GetMessageTime, the tick count when the input message
// being handled was posted, onto Go's monotonic clock by its age against
// GetTickCount (D1167). Both advance by the system tick (10 to 16 ms), so the
// age is that coarse. Read it before peeking further messages, and not for
// sent messages, which keep the previous message's time. Callers guard it
// with platform.MeasureInputTime so default builds omit it.
func messageTime() time.Time {
	now := time.Now()
	tick := uint32(call(procGetTickCount))
	return platform.MillisEventTime(now, tick, uint32(call(procGetMessageTime)))
}

// postedTime is messageTime in ambi_metrics builds and zero otherwise. Only
// handlers of posted input messages may call it.
func postedTime() time.Time {
	if platform.MeasureInputTime {
		return messageTime()
	}
	return time.Time{}
}
