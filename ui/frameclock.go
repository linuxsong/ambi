package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// The frame clock (ADR-021, D1082). Each window samples animations at the
// time its frame is expected on screen, fixed for the whole frame, instead
// of whenever a builder happens to read the clock.

// beginFrameClock fixes both the presentation clock and the wall-clock snapshot
// of a frame being produced so incremental and full verification builds observe
// identical timestamps.
func (w *windowRuntime) beginFrameClock() {
	wall := w.wallNow()
	w.frameSched.frameWallTime = wall
	w.frameTime = w.nextFrameTime(wall)
	w.frameFixed = true
}

func (w *windowRuntime) endFrameClock() {
	w.frameFixed = false
	w.frameSched.frameWallTime = time.Time{}
}

func (w *windowRuntime) endFrameClockIf(owned bool) {
	if owned {
		w.frameFixed = false
		w.frameSched.frameWallTime = time.Time{}
	}
}

// maxFrameLead bounds how far ahead of now a display time prediction may be.
// A refresh never takes this long, so a further Target is a platform clock
// error; using it would hold the clock, which never goes backwards, in the
// future (D1086).
const maxFrameLead = time.Second

func (w *windowRuntime) recordPrediction(info platform.FrameInfo) {
	if info.ResetPrediction || !info.Target.IsZero() {
		w.display = info
	}
	w.frameSched.onDisplayInfo(info)
	if !info.Target.IsZero() && info.Target.Sub(w.wallNow()) <= maxFrameLead {
		w.frameSched.setFreshTarget(info.Target)
	} else {
		w.frameSched.clearFreshTarget()
	}
}

// nextFrameTime returns the presentation clock of a frame produced at now: the
// platform's latest display time prediction moved onto the first refresh at or
// after now, shifted by the smoothed presentation latency when available (or
// now without a usable prediction). It is never before the previous frame's
// presentation clock.
func (w *windowRuntime) nextFrameTime(now time.Time) time.Time {
	t := now
	if d := w.display; !d.Target.IsZero() && d.Target.Sub(now) <= maxFrameLead {
		t = d.Target
		if late := now.Sub(t); late > 0 {
			if d.Interval > 0 {
				steps := int64((late + d.Interval - 1) / d.Interval)
				t = t.Add(time.Duration(steps) * d.Interval)
			} else {
				t = now
			}
		}
		if lat := w.frameSched.smoothedLatency(); lat > 0 {
			t = t.Add(lat)
		}
	}
	if t.Before(w.frameTime) {
		t = w.frameTime
	}
	return t
}

func (w *windowRuntime) manualClockNow() (time.Time, bool) {
	if w != nil && w.app != nil && w.app.clock != nil {
		return *w.app.clock, true
	}
	return time.Time{}, false
}

// wallNow returns the window's monotonic wall clock for events and timers,
// completely decoupled from any future-leading presentation frame clock. A
// manual clock overrides it.
func (w *windowRuntime) wallNow() time.Time {
	if now, ok := w.manualClockNow(); ok {
		return now
	}
	return w.frameSched.monotonicWallNow(time.Now())
}

// frameWallNow returns the wall-clock snapshot frozen for the frame being
// produced, falling back to wallNow outside frames. A manual clock overrides it.
func (w *windowRuntime) frameWallNow() time.Time {
	if now, ok := w.manualClockNow(); ok {
		return now
	}
	if w.frameFixed && !w.frameSched.frameWallTime.IsZero() {
		return w.frameSched.frameWallTime
	}
	return w.wallNow()
}

// presentationNow returns the presentation clock used to sample animations.
// Inside a frame it returns w.frameTime; outside a frame it stays at
// max(w.frameTime, wallNow) so sampled animations never step backwards. A
// manual clock overrides it.
func (w *windowRuntime) presentationNow() time.Time {
	if now, ok := w.manualClockNow(); ok {
		return now
	}
	if w.frameFixed {
		return w.frameTime
	}
	wall := w.wallNow()
	if w.frameTime.After(wall) {
		return w.frameTime
	}
	return wall
}

// presentationToWall converts a timestamp in the presentation clock domain into
// the corresponding wall-clock timestamp relative to (refPresent, refWall).
func (w *windowRuntime) presentationToWall(presentAt, refPresent, refWall time.Time) time.Time {
	if presentAt.IsZero() {
		return time.Time{}
	}
	if _, ok := w.manualClockNow(); ok {
		return presentAt
	}
	if refPresent.IsZero() || refWall.IsZero() {
		return presentAt
	}
	return refWall.Add(presentAt.Sub(refPresent))
}

// now returns the window's presentation clock while a frame is produced, and
// the monotonic wall clock outside frames (never clamped up to Target+latency).
// A manual clock overrides both.
func (w *windowRuntime) now() time.Time {
	if now, ok := w.manualClockNow(); ok {
		return now
	}
	if w.frameFixed {
		return w.frameTime
	}
	return w.wallNow()
}
