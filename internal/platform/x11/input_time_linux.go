//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

// inputTime converts an X server timestamp (milliseconds on the server's
// CLOCK_MONOTONIC) for platform events; zero outside ambi_metrics builds
// and when the timestamp is unknown or fails the age check (D1167).
func inputTime(ms uint64) time.Time {
	if !platform.MeasureInputTime {
		return time.Time{}
	}
	return linuxdesktop.MonotonicEventTime(uint32(ms))
}
