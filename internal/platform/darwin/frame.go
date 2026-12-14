package darwin

// This file converts display link timestamps to frame information. It
// carries no build constraint so its tests also run on non-macOS CI hosts.

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// Refresh intervals outside this range (10 to 1000 Hz, as on X11) are
// treated as unknown.
const minLinkInterval, maxLinkInterval = 0.001, 0.1

// linkFrameInfo converts a display link callback's timestamps, in
// CACurrentMediaTime seconds, to a FrameInfo (D1084). The frame the
// callback starts is shown at target; the link fires once per refresh, so
// target-timestamp is the refresh interval. now and mediaNow are the
// current time on the wall and media clocks. Signal measures the callback
// timestamp on the local clock independently of the target prediction.
func linkFrameInfo(now time.Time, mediaNow, timestamp, target float64) platform.FrameInfo {
	var info platform.FrameInfo
	if platform.MeasureFrameSignal {
		age := mediaNow - timestamp
		if timestamp > 0 && age >= 0 && age < float64(math.MaxInt64)/float64(time.Second) {
			info.Signal = now.Add(-time.Duration(age * float64(time.Second)))
		}
	}
	ahead := target - mediaNow
	if target <= 0 || !(ahead > -1 && ahead < 1) {
		return info
	}
	info.Target = now.Add(time.Duration(ahead * float64(time.Second)))
	if iv := target - timestamp; iv >= minLinkInterval && iv <= maxLinkInterval {
		info.Interval = time.Duration(iv * float64(time.Second))
	}
	return info
}
