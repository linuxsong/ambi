//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type seatPinch struct {
	pinchProxy  uintptr
	pinchWindow *window
	pinchScale  float32
}

func (s *inputSeat) bindPinch() {
	if s.pointer == 0 || s.p.gestureManager == 0 || s.pinchProxy != 0 {
		return
	}
	s.pinchProxy = s.p.create(s.p.gestureManager, 1, "zwp_pointer_gesture_pinch_v1", 0, s.pointer)
	s.p.listen(s.pinchProxy, s.pinchEvent)
}

func (s *inputSeat) pinchEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // begin
		s.endPinch()
		s.pinchWindow = s.p.windows[a[2]]
		s.pinchScale = 1
		s.dispatchPinch(s.pinchWindow, platform.ScrollBegin, 0, inputTime(uint32(a[1])))
	case 1: // update
		scale := inputFixed(a[3])
		if s.pinchWindow != nil && scale > 0 && scale != s.pinchScale {
			magnify := scale/s.pinchScale - 1
			s.pinchScale = scale
			s.dispatchPinch(s.pinchWindow, platform.ScrollUpdate, magnify, inputTime(uint32(a[0])))
		}
	case 2: // end, including cancellation
		s.endPinchAt(inputTime(uint32(a[1])))
	}
}

// endPinch finishes the gesture for a reason other than its end event.
func (s *inputSeat) endPinch() { s.endPinchAt(time.Time{}) }

func (s *inputSeat) endPinchAt(at time.Time) {
	w := s.pinchWindow
	s.pinchWindow, s.pinchScale = nil, 0
	s.dispatchPinch(w, platform.ScrollEnd, 0, at)
}

func (s *inputSeat) dispatchPinch(w *window, phase platform.ScrollPhase, magnify float32, at time.Time) {
	if w == nil || w.closed || (w.hidden && phase != platform.ScrollEnd) || w.handler == nil {
		return
	}
	s.flushPendingMotion(true)
	if w.closed || (w.hidden && phase != platform.ScrollEnd) || w.handler == nil || s.ffiTripped() {
		return
	}
	w.resumeInput()
	w.handler.Scroll(platform.ScrollEvent{
		X: s.xPos, Y: s.yPos, Mods: s.mods, Phase: phase,
		Precise: true, Pinch: true, Magnify: magnify, Time: at,
	})
}
