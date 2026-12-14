//go:build darwin && !ios && arm64

package darwin

import (
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// eventTime converts NSEvent.timestamp, seconds of mach host time since boot,
// onto Go's monotonic clock by the event's age against CACurrentMediaTime,
// which reads the same host clock (D1167). Callers guard it with
// platform.MeasureInputTime so default builds omit it.
func eventTime(event objc.ID) time.Time {
	if event == 0 || caCurrentMediaTime == nil {
		return time.Time{}
	}
	now := time.Now()
	age := caCurrentMediaTime() - msgF64(event, sel("timestamp"))
	return platform.EventTimeFromAge(now, time.Duration(age*float64(time.Second)))
}
