//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	xiPinchBegin  = 27
	xiPinchUpdate = 28
	xiPinchEnd    = 29
)

// XIGesturePinchEvent, native LP64 layout.
type xiPinchEvent struct {
	xiPointer
	DeltaX, DeltaY, UnacceleratedX, UnacceleratedY float64
	Scale, Angle                                   float64
	Flags                                          int32
	Mods, Group                                    xiModifiers
}

type xiPinch struct {
	window *window
	source int32
	scale  float64
	event  platform.ScrollEvent
}

func (xi *xInput) dispatchPinch(w *window, event *xiPinchEvent) {
	p := &xi.pinch
	scale := w.p.scale
	if scale <= 0 {
		scale = 1
	}
	ev := platform.ScrollEvent{
		X: float32(event.X) / scale, Y: float32(event.Y) / scale,
		Mods: modifiersFromState(event.Mods.Effective), Precise: true, Pinch: true,
		Time: inputTime(event.Time),
	}
	if event.EventType == xiPinchBegin {
		if w.closed || w.hidden {
			xi.endWindowGestures(w)
			return
		}
		xi.gesture.end()
		if w.closed || w.hidden {
			xi.endWindowGestures(w)
			return
		}
		p.end()
		if w.closed || w.hidden {
			return
		}
		ev.Phase = platform.ScrollBegin
		*p = xiPinch{window: w, source: event.Source, scale: 1, event: ev}
		w.h.Scroll(ev)
		return
	}
	if p.window != w || p.source != event.Source {
		return
	}
	if w.closed || w.hidden {
		p.end()
		return
	}
	if event.EventType == xiPinchEnd {
		p.event = ev
		p.endAt(ev.Time) // cancellation also finishes the gesture
		return
	}
	// XI2 reports scale relative to the start; ui takes one step.
	if event.Scale > 0 && !math.IsInf(event.Scale, 0) {
		magnify := float32(event.Scale/p.scale - 1)
		if magnify != 0 && !math.IsInf(float64(magnify), 0) && 1+magnify > 0 {
			ev.Phase, ev.Magnify = platform.ScrollUpdate, magnify
			p.scale, p.event = event.Scale, ev
			w.h.Scroll(ev)
		}
	}
}

// end finishes the gesture for a reason other than its end event.
func (p *xiPinch) end() { p.endAt(time.Time{}) }

// endAt finishes the gesture; at is the input time of its end event, if any.
func (p *xiPinch) endAt(at time.Time) {
	w, ev := p.window, p.event
	*p = xiPinch{}
	if w != nil && !w.closed {
		ev.Phase, ev.Magnify, ev.Time = platform.ScrollEnd, 0, at
		w.h.Scroll(ev)
	}
}
