package platform

import "time"

// Native input timestamps (the Time fields of PointerEvent, ScrollEvent and
// KeyEvent) are filled only in ambi_metrics builds (MeasureInputTime). A
// backend measures the event's age in the clock domain of the native
// timestamp and converts it with EventTimeFromAge, so the result is on Go's
// monotonic clock and never mixes clock domains (D1167).

const (
	// maxInputAge rejects timestamps from another clock domain, such as a
	// remote X server, or from events queued while the process was stopped.
	maxInputAge = 60 * time.Second
	// inputClockSkew tolerates millisecond truncation and the gap between
	// reading the native clock and time.Now.
	inputClockSkew = 2 * time.Millisecond
)

// EventTimeFromAge returns now minus age when age is plausible. Ages in
// [-2ms, 0) clamp to now; an older or more negative age returns the zero time,
// so the UI falls back to its dispatch time.
func EventTimeFromAge(now time.Time, age time.Duration) time.Time {
	switch {
	case age > maxInputAge || age < -inputClockSkew:
		return time.Time{}
	case age < 0:
		return now
	}
	return now.Add(-age)
}

// MillisAge is the signed distance from event to now on a wrapping 32-bit
// millisecond clock (X11 Time, Wayland input time, Win32 GetMessageTime).
func MillisAge(now, event uint32) time.Duration {
	return time.Duration(int32(now-event)) * time.Millisecond
}

// MillisEventTime converts a 32-bit millisecond event timestamp read against
// the same clock's current value nowMillis, sampled right before now. A zero
// event timestamp means unknown (X11 CurrentTime, synthetic events).
func MillisEventTime(now time.Time, nowMillis, event uint32) time.Time {
	if event == 0 {
		return time.Time{}
	}
	return EventTimeFromAge(now, MillisAge(nowMillis, event))
}
