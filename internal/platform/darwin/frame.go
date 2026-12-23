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

const (
	// frameFallbackDuration is the one-shot timer period (~60 Hz) used when
	// no display link is available or while a window is hidden.
	frameFallbackDuration = time.Second / 60
	// frameWatchdogDuration is the watchdog timer period used when occluded on
	// a display whose CADisplayLink may still tick (avoiding a 60 Hz timer race
	// while still recovering cleanly if the display link stops on sleep or lock).
	frameWatchdogDuration = 100 * time.Millisecond
)

type frameTimerAction uint8

const (
	timerKeep frameTimerAction = iota
	timerReschedule
	timerCreate
	timerReleaseOnly
)

type frameTimerIntent uint8

const (
	timerCancel frameTimerIntent = iota
	timerFallback
	timerWatchdog
	timerExtendWatchdog
)

func frameTimerDuration(intent frameTimerIntent) (desired time.Duration, allowExtend bool) {
	if intent == timerWatchdog || intent == timerExtendWatchdog {
		return frameWatchdogDuration, true
	}
	return frameFallbackDuration, false
}

// decideFrameTimer picks the state transition for the one-shot frame timer.
// Callers must route timerCancel directly to cancel before invoking this helper.
func decideFrameTimer(hasTimer, timerValid bool, now, fireAt time.Time, intent frameTimerIntent) frameTimerAction {
	if intent == timerExtendWatchdog {
		if !hasTimer {
			return timerKeep
		}
		if !timerValid {
			return timerReleaseOnly
		}
		if fireAt.Sub(now) < frameWatchdogDuration/2 {
			return timerReschedule
		}
		return timerKeep
	}
	if !hasTimer || !timerValid {
		return timerCreate
	}
	desired, allowExtend := frameTimerDuration(intent)
	remaining := fireAt.Sub(now)
	if remaining > desired {
		return timerReschedule
	}
	if allowExtend && remaining < desired/2 {
		return timerReschedule
	}
	return timerKeep
}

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
