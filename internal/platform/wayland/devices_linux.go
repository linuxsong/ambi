//go:build linux && !android && (amd64 || arm64)

package wayland

import "math"

// captionGrabOwner identifies the seat and pointer stream holding a window's
// client-side caption drag grab. pointerID is 0 for wl_pointer mouse and >0 for
// touch contacts or tablet tools.
type captionGrabOwner struct {
	seat      *inputSeat
	pointerID int
}

type seatDirectInput struct {
	touchProxy uintptr
	touch      wlTouchState

	tabletSeat    uintptr
	tabletObjects map[uintptr]uint32
	tabletTools   map[uintptr]*tabletTool
}

func (s *inputSeat) allocPointerID() int {
	s.input.nextPointerID++
	return s.input.nextPointerID
}

func (s *inputSeat) forEachSeat(fn func(*inputSeat) bool) {
	if s == nil {
		return
	}
	if !fn(s) {
		return
	}
	if s.input == nil {
		return
	}
	for _, other := range s.input.seats {
		if other != nil && other != s && !fn(other) {
			return
		}
	}
}

func (s *inputSeat) acceptsVisiblePointer(w *window) bool {
	return s.acceptsPointer(w) && !w.hidden
}

func (s *inputSeat) otherSeatHoldsCaptionGrab(w *window) bool {
	if s == nil || s.input == nil || w == nil {
		return false
	}
	owner := s.input.captionGrabs[w]
	return owner.seat != nil && owner.seat != s
}

func (s *inputSeat) canClaimChromeOn(w *window, pointerID int) bool {
	if s == nil || w == nil || w.modalBlocked || w.panel != nil || !w.current.csd {
		return false
	}
	if s.input != nil && s.input.captionGrabs[w].seat != nil {
		return false
	}
	return w.pressSeat == 0 || (w.pressSeat == s.proxy && w.pressPointerID == pointerID)
}

func (s *inputSeat) setCaptionGrab(w *window, pointerID int) {
	if s.captionGrabs == nil {
		s.captionGrabs = make(map[*window]captionGrabOwner)
	}
	s.captionGrabs[w] = captionGrabOwner{seat: s, pointerID: pointerID}
}

func (s *inputSeat) releaseCaptionGrab(w *window, pointerID int) {
	if s == nil || s.input == nil {
		return
	}
	if owner := s.captionGrabs[w]; owner.seat == s && owner.pointerID == pointerID {
		delete(s.captionGrabs, w)
	}
}

func (s *inputSeat) directCanStartOn(w *window) bool {
	return s.acceptsVisiblePointer(w) && s.pressedButtons == 0 && !s.otherSeatHoldsCaptionGrab(w)
}

func (s *inputSeat) hasActiveTouchOn(w *window) bool {
	found := false
	s.forEachSeat(func(other *inputSeat) bool {
		if other.touch.hasContactOn(w) {
			found = true
			return false
		}
		return true
	})
	return found
}

func (s *inputSeat) hasOtherActivePenOn(w *window, exclude *tabletTool) bool {
	found := false
	s.forEachSeat(func(other *inputSeat) bool {
		if other.hasActivePenOn(w, exclude) {
			found = true
			return false
		}
		return true
	})
	return found
}

func (s *inputSeat) hasDirectContactOn(w *window) bool {
	return s.touch.hasContactOn(w) || s.hasPressedTabletOn(w)
}

func (s *inputSeat) hasActiveDirectContact() bool {
	return len(s.touch.contacts) > 0 || s.hasAnyPressedTablet()
}

func (s *inputSeat) cancelDirectForWindow(w *window) {
	if s == nil || s.input == nil || w == nil {
		return
	}
	if pm := s.input.pendingMotion; pm.valid && pm.seat == s && s.hasDirectContactOn(w) {
		s.xPos, s.yPos = pm.x, pm.y
		s.input.discardPendingMotion()
	}
	var touchStack [inlineTouchCancelCap]wlTouchContact
	retired := s.detachTouchContacts(func(c *wlTouchContact) bool { return c.window == w }, touchStack[:0])
	tabletPlans := s.detachTabletsForWindow(w)
	s.deliverTouchCancels(retired)
	for _, plan := range tabletPlans {
		s.deliverTabletRetire(plan)
	}
}

func (s *inputSeat) directWindowClosed(w *window) {
	if s == nil || w == nil {
		return
	}
	s.detachTouchWindowClosed(w)
	s.detachTabletsWindowClosed(w)
}

func clampFloat32(v, lo, hi float32) float32 {
	if math.IsNaN(float64(v)) {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalizeTwist(deg float32) float32 {
	f := float64(deg)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	f = math.Mod(f, 360)
	if f < 0 {
		f += 360
	}
	out := float32(f)
	if out >= 360 || out == 0 {
		return 0
	}
	return out
}

// touchContactSize projects the Wayland touch ellipse (major axis along +Y at
// 0 degrees) onto axis-aligned logical contact dimensions.
func touchContactSize(major, minor, deg float32) (w, h float32) {
	maj := float64(major)
	if math.IsNaN(maj) || math.IsInf(maj, 0) || maj <= 0 {
		maj = 0
	}
	minr := float64(minor)
	if math.IsNaN(minr) || math.IsInf(minr, 0) || minr <= 0 {
		minr = 0
	}
	if maj == 0 && minr == 0 {
		return 0, 0
	}
	d := float64(deg)
	if math.IsNaN(d) || math.IsInf(d, 0) {
		d = 0
	}
	sin, cos := math.Sincos(d * math.Pi / 180)
	w = float32(math.Hypot(maj*sin, minr*cos))
	h = float32(math.Hypot(maj*cos, minr*sin))
	return w, h
}
