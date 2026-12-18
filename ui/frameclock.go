package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// The frame clock (ADR-021, D1082). Each window samples animations at the
// time its frame is expected on screen, fixed for the whole frame, instead
// of whenever a builder happens to read the clock.

// beginFrameClock fixes the frame clock of a frame being produced.
func (w *windowRuntime) beginFrameClock() {
	w.frameTime = w.nextFrameTime(w.app.now())
	w.frameFixed = true
}

func (w *windowRuntime) endFrameClock() { w.frameFixed = false }

func (w *windowRuntime) endFrameClockIf(owned bool) {
	if owned {
		w.frameFixed = false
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
}

// nextFrameTime returns the frame clock of a frame produced at now: the
// platform's latest display time prediction moved onto the first refresh
// at or after now (frames without a prediction of their own reuse it), or
// now without a usable one. It is never before the previous frame's clock.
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
	}
	if t.Before(w.frameTime) {
		t = w.frameTime
	}
	return t
}

// now returns the window's frame clock (Cx.Now): fixed while a frame is
// produced, otherwise the current time but never before the last frame's
// clock, so it does not go backwards. A manual clock overrides both.
func (w *windowRuntime) now() time.Time {
	if w.app.clock != nil {
		return *w.app.clock
	}
	if w.frameFixed {
		return w.frameTime
	}
	if t := time.Now(); t.After(w.frameTime) {
		return t
	}
	return w.frameTime
}
