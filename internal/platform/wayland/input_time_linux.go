//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

// inputTime converts a Wayland event timestamp (milliseconds on the
// compositor's CLOCK_MONOTONIC) for platform events; zero outside
// ambi_metrics builds and when the timestamp is unknown or fails the age
// check (D1167).
func inputTime(ms uint32) time.Time {
	if !platform.MeasureInputTime {
		return time.Time{}
	}
	return linuxdesktop.MonotonicEventTime(ms)
}
