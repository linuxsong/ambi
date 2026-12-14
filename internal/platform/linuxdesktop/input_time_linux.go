//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"time"

	"golang.org/x/sys/unix"

	"github.com/linuxsong/ambi/internal/platform"
)

// MonotonicEventTime converts a 32-bit millisecond input timestamp onto Go's
// monotonic clock (D1167). X servers (Xorg, Xvfb) and Wayland compositors
// stamp input with CLOCK_MONOTONIC; a server on another host or another
// clock fails the age check and the ui falls back to its dispatch time.
// Callers guard it with platform.MeasureInputTime so default builds omit it.
func MonotonicEventTime(ms uint32) time.Time {
	now := time.Now()
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return time.Time{}
	}
	return platform.MillisEventTime(now, uint32(ts.Sec*1000+ts.Nsec/1e6), ms)
}
