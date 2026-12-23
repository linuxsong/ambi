package darwin

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestLinkFrameInfo(t *testing.T) {
	now := time.Unix(1000, 0)
	ms := func(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }
	for _, c := range []struct {
		name                        string
		mediaNow, timestamp, target float64
		want                        platform.FrameInfo
	}{
		{"60 Hz", 500.002, 500, 500 + 1.0/60, platform.FrameInfo{Target: now.Add(ms(14.6667)), Interval: ms(16.6667)}},
		{"120 Hz", 500.001, 500, 500 + 1.0/120, platform.FrameInfo{Target: now.Add(ms(7.3333)), Interval: ms(8.3333)}},
		{"late callback", 500.020, 500, 500 + 1.0/60, platform.FrameInfo{Target: now.Add(ms(-3.3333)), Interval: ms(16.6667)}},
		{"no target", 500, 0, 0, platform.FrameInfo{}},
		{"target far ahead", 500, 600, 600.01, platform.FrameInfo{}},
		{"target far behind", 500, 400, 400.01, platform.FrameInfo{}},
		{"NaN", 500, 500, math.NaN(), platform.FrameInfo{}},
		{"implausible interval", 500, 499, 500.01, platform.FrameInfo{Target: now.Add(ms(10))}},
		{"no interval", 500, 500.01, 500.01, platform.FrameInfo{Target: now.Add(ms(10))}},
	} {
		got := linkFrameInfo(now, c.mediaNow, c.timestamp, c.target)
		near := func(a, b time.Duration) bool { return (a - b).Abs() < 10*time.Microsecond }
		if got.Target.IsZero() != c.want.Target.IsZero() || !near(got.Target.Sub(now), c.want.Target.Sub(now)) ||
			!near(got.Interval, c.want.Interval) {
			t.Errorf("%s: linkFrameInfo = {%v %v}, want {%v %v}", c.name,
				got.Target.Sub(now), got.Interval, c.want.Target.Sub(now), c.want.Interval)
		}
	}
}

func TestLinkFrameSignal(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		name      string
		timestamp float64
		want      time.Time
	}{
		{"late", 499.75, now.Add(-250 * time.Millisecond)},
		{"unknown", 0, time.Time{}},
		{"future", 501, time.Time{}},
		{"invalid", math.NaN(), time.Time{}},
	} {
		want := tc.want
		if !platform.MeasureFrameSignal {
			want = time.Time{}
		}
		if got := linkFrameInfo(now, 500, tc.timestamp, 500.01).Signal; !got.Equal(want) {
			t.Errorf("%s: signal = %v, want %v", tc.name, got, want)
		}
	}
}

func TestDecideFrameTimer(t *testing.T) {
	now := time.Unix(2000, 0)
	cases := []struct {
		name       string
		hasTimer   bool
		timerValid bool
		fireAt     time.Time
		intent     frameTimerIntent
		want       frameTimerAction
	}{
		{"extend without timer keeps", false, false, time.Time{}, timerExtendWatchdog, timerKeep},
		{"extend invalid timer releases only", true, false, now.Add(10 * time.Millisecond), timerExtendWatchdog, timerReleaseOnly},
		{"extend near watchdog reschedules", true, true, now.Add(frameWatchdogDuration/2 - time.Millisecond), timerExtendWatchdog, timerReschedule},
		{"extend exact half keeps", true, true, now.Add(frameWatchdogDuration / 2), timerExtendWatchdog, timerKeep},
		{"extend far watchdog keeps", true, true, now.Add(80 * time.Millisecond), timerExtendWatchdog, timerKeep},
		{"fallback missing creates", false, false, time.Time{}, timerFallback, timerCreate},
		{"fallback invalid creates", true, false, now.Add(5 * time.Millisecond), timerFallback, timerCreate},
		{"fallback shortens watchdog", true, true, now.Add(frameWatchdogDuration), timerFallback, timerReschedule},
		{"fallback keeps active within budget", true, true, now.Add(frameFallbackDuration / 2), timerFallback, timerKeep},
		{"fallback overdue never extends", true, true, now.Add(-10 * time.Millisecond), timerFallback, timerKeep},
		{"watchdog missing creates", false, false, time.Time{}, timerWatchdog, timerCreate},
		{"watchdog invalid creates", true, false, now.Add(5 * time.Millisecond), timerWatchdog, timerCreate},
		{"watchdog shortens far timer", true, true, now.Add(2 * frameWatchdogDuration), timerWatchdog, timerReschedule},
		{"watchdog extends near timer", true, true, now.Add(frameFallbackDuration), timerWatchdog, timerReschedule},
		{"watchdog keeps comfortable timer", true, true, now.Add(frameWatchdogDuration/2 + time.Millisecond), timerWatchdog, timerKeep},
	}
	for _, tc := range cases {
		if got := decideFrameTimer(tc.hasTimer, tc.timerValid, now, tc.fireAt, tc.intent); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
