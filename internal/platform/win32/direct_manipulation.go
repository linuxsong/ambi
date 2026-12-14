package win32

import (
	"math"
	"os"

	"github.com/linuxsong/ambi/internal/platform"
)

const dmDisableEnv = "AMBI_WIN32_DIRECT_MANIPULATION"

// DirectManipulation ABI constants from directmanipulation.h / IDL.
const (
	dmStatusBuilding  uint32 = 0
	dmStatusEnabled   uint32 = 1
	dmStatusDisabled  uint32 = 2
	dmStatusRunning   uint32 = 3
	dmStatusInertia   uint32 = 4
	dmStatusReady     uint32 = 5
	dmStatusSuspended uint32 = 6

	dmViewportOptionManualUpdate uint32 = 0x2

	dmConfigInteraction        uint32 = 0x1
	dmConfigTranslationX       uint32 = 0x2
	dmConfigTranslationY       uint32 = 0x4
	dmConfigScaling            uint32 = 0x10
	dmConfigTranslationInertia uint32 = 0x20
	dmConfigRailsX             uint32 = 0x100
	dmConfigRailsY             uint32 = 0x200

	dmViewportConfig = dmConfigInteraction |
		dmConfigTranslationX |
		dmConfigTranslationY |
		dmConfigScaling |
		dmConfigTranslationInertia |
		dmConfigRailsX |
		dmConfigRailsY

	dmInteractionBegin uint32 = 0
	dmInteractionEnd   uint32 = 100

	// dmMaxIdleTicks stops the frame-clock DM pump after consecutive Update
	// calls that produce neither status nor content callbacks (e.g. a dropped
	// END notification).
	dmMaxIdleTicks = 25

	dmFloatEpsilon = float32(1e-5)
)

type dmGesture uint8

const (
	dmGestureNone dmGesture = iota
	dmGestureScroll
	dmGestureInertia
	dmGesturePinch
)

// dmState translates DirectManipulation viewport status, interaction, and
// content transform callbacks into platform.ScrollEvent sequences. It holds
// no OS handles so all state transitions and allocation bounds can be tested
// on non-Windows hosts.
type dmState struct {
	gesture    dmGesture
	lastStatus uint32
	lastScale  float32
	lastX      float32
	lastY      float32
	needsReset bool
	rebase     bool
	pinched    bool
	pumping    bool
	tickActive bool
	emptyTicks int
	queueEnd   func(platform.ScrollEvent)
}

func directManipulationEnabled() bool {
	return os.Getenv(dmDisableEnv) != "0"
}

func newDMState() dmState {
	return dmState{
		lastStatus: dmStatusEnabled,
		lastScale:  1,
	}
}

func (s *dmState) activeScale() float32 {
	if s.lastScale <= 0 {
		return 1
	}
	return s.lastScale
}

func (s *dmState) resetTransform() {
	s.gesture = dmGestureNone
	s.pinched = false
	s.lastScale = 1
	s.lastX = 0
	s.lastY = 0
	s.needsReset = false
	s.rebase = false
}

// interrupt ends a sequence that never reached READY. The viewport can
// still hold an arbitrary transform until a real ZoomToRect reset.
func (s *dmState) interrupt() {
	if s.gesture == dmGestureNone && !s.pinched && !s.needsReset {
		return
	}
	if ev, ok := s.endEvent(0, 0, 0); ok && s.queueEnd != nil {
		s.queueEnd(ev)
	}
	s.resetTransform()
	s.lastStatus = dmStatusEnabled
	s.needsReset = true
	s.rebase = true
}

func dmFloatEqual(a, b float32) bool {
	return float32(math.Abs(float64(a-b))) <= dmFloatEpsilon
}

// onInteraction updates the frame-clock pump state on OnInteraction and reports
// whether the window should arm the frame clock.
func (s *dmState) onInteraction(interaction uint32) bool {
	switch interaction {
	case dmInteractionBegin:
		s.emptyTicks = 0
		wasPumping := s.pumping
		s.pumping = true
		s.interrupt()
		return !wasPumping
	case dmInteractionEnd:
		s.pumping = false
		s.emptyTicks = 0
	}
	return false
}

// beginPumpTick clears per-tick callback activity before UpdateManager.Update.
func (s *dmState) beginPumpTick() {
	s.tickActive = false
}

// endPumpTick updates consecutive idle tick tracking after UpdateManager.Update
// and reports whether the pump should continue running.
func (s *dmState) endPumpTick() bool {
	if !s.pumping {
		return false
	}
	if s.tickActive {
		s.emptyTicks = 0
		return true
	}
	s.emptyTicks++
	if s.emptyTicks >= dmMaxIdleTicks {
		s.pumping = false
		s.emptyTicks = 0
		s.interrupt()
		return false
	}
	return true
}

// onStatusChanged handles IDirectManipulationViewportEventHandler.OnViewportStatusChanged.
// When wantReset is true, the caller should reset the viewport transform via ZoomToRect.
// The baseline transform is cleared before returning so any synchronous or queued callbacks
// triggered by ZoomToRect are ignored cleanly.
func (s *dmState) onStatusChanged(current, previous uint32, x, y float32, mods platform.Modifiers) (ev platform.ScrollEvent, ok bool, wantReset bool) {
	if current == previous {
		return platform.ScrollEvent{}, false, false
	}
	s.tickActive = true
	s.emptyTicks = 0
	s.lastStatus = current

	switch {
	case current == dmStatusInertia:
		switch s.gesture {
		case dmGestureScroll:
			s.gesture = dmGestureInertia
			return platform.ScrollEvent{X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollEnd}, true, false
		case dmGesturePinch:
			s.gesture = dmGestureNone
			return platform.ScrollEvent{X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollEnd, Pinch: true}, true, false
		}
	case current == dmStatusRunning && previous == dmStatusInertia:
		// A new gesture interrupted inertia: end the momentum phase but retain
		// lastScale/lastX/lastY because the DM transform has not been reset yet.
		if s.gesture == dmGestureInertia {
			ev = platform.ScrollEvent{X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollMomentumEnd}
			ok = true
		}
		s.gesture = dmGestureNone
		s.pinched = false
		return ev, ok, false
	case current == dmStatusReady || current == dmStatusEnabled:
		ev, ok = s.endEvent(x, y, mods)
		wantReset = s.needsReset || !dmFloatEqual(s.activeScale(), 1) || !dmFloatEqual(s.lastX, 0) || !dmFloatEqual(s.lastY, 0)
		s.resetTransform()
		return ev, ok, wantReset
	case current == dmStatusDisabled || current == dmStatusSuspended:
		ev, ok = s.endEvent(x, y, mods)
		s.gesture = dmGestureNone
		s.pinched = false
		return ev, ok, false
	}
	return platform.ScrollEvent{}, false, false
}

func (s *dmState) endEvent(x, y float32, mods platform.Modifiers) (platform.ScrollEvent, bool) {
	switch s.gesture {
	case dmGestureScroll:
		return platform.ScrollEvent{X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollEnd}, true
	case dmGestureInertia:
		return platform.ScrollEvent{X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollMomentumEnd}, true
	case dmGesturePinch:
		return platform.ScrollEvent{X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollEnd, Pinch: true}, true
	}
	return platform.ScrollEvent{}, false
}

// onContentUpdated translates a 2x3 column-major DirectManipulation content transform
// ([scale, m12, m21, scale, tx, ty] in physical pixels) into zero, one, or two scroll
// or pinch events in logical coordinates.
func (s *dmState) onContentUpdated(transform [6]float32, x, y float32, mods platform.Modifiers, dpiScale float32) (events [2]platform.ScrollEvent, n int) {
	s.tickActive = true
	s.emptyTicks = 0

	scale := transform[0]
	curX := transform[4]
	curY := transform[5]
	if !(scale > 0) || math.IsInf(float64(scale), 0) ||
		math.IsNaN(float64(curX)) || math.IsInf(float64(curX), 0) ||
		math.IsNaN(float64(curY)) || math.IsInf(float64(curY), 0) {
		return events, 0
	}
	if s.rebase {
		if s.pumping {
			s.lastScale, s.lastX, s.lastY = scale, curX, curY
			s.rebase = false
		}
		return events, 0
	}
	if !(dpiScale > 0) || math.IsInf(float64(dpiScale), 0) {
		dpiScale = 1
	}

	prevScale := s.activeScale()
	scaleChanged := !dmFloatEqual(scale, prevScale)
	moved := !dmFloatEqual(curX, s.lastX) || !dmFloatEqual(curY, s.lastY)
	if !scaleChanged && !moved {
		return events, 0
	}

	dx := (s.lastX - curX) / dpiScale
	dy := (s.lastY - curY) / dpiScale

	if s.lastStatus == dmStatusInertia || s.gesture == dmGestureInertia {
		s.lastX = curX
		s.lastY = curY
		s.needsReset = true
		if s.pinched || !moved || (dx == 0 && dy == 0) {
			return events, 0
		}
		s.gesture = dmGestureInertia
		events[0] = platform.ScrollEvent{
			X: x, Y: y, DX: dx, DY: dy,
			Precise: true, Mods: mods, Phase: platform.ScrollMomentum,
		}
		return events, 1
	}

	enteringPinch := s.gesture != dmGesturePinch && !dmFloatEqual(scale, 1) && scaleChanged
	if s.gesture == dmGesturePinch || enteringPinch {
		s.lastX = curX
		s.lastY = curY
		s.needsReset = true
		if !scaleChanged {
			return events, 0
		}
		ratio := scale / prevScale
		magnify := ratio - 1
		if !(ratio > 0) || math.IsInf(float64(magnify), 0) {
			return events, 0
		}
		s.lastScale = scale
		s.pinched = true
		if s.gesture == dmGestureScroll {
			// End active scroll before starting the pinch gesture.
			events[0] = platform.ScrollEvent{
				X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollEnd,
			}
			s.gesture = dmGesturePinch
			events[1] = platform.ScrollEvent{
				X: x, Y: y, Precise: true, Mods: mods, Phase: platform.ScrollBegin,
				Pinch: true, Magnify: magnify,
			}
			return events, 2
		}
		pinchPhase := platform.ScrollUpdate
		if s.gesture == dmGestureNone {
			s.gesture = dmGesturePinch
			pinchPhase = platform.ScrollBegin
		}
		events[0] = platform.ScrollEvent{
			X: x, Y: y, Precise: true, Mods: mods, Phase: pinchPhase,
			Pinch: true, Magnify: magnify,
		}
		return events, 1
	}

	// Keep the gesture in post-pinch isolation without falling back to scroll.
	if s.pinched || !moved || (dx == 0 && dy == 0) {
		s.lastX = curX
		s.lastY = curY
		if moved {
			s.needsReset = true
		}
		return events, 0
	}

	s.lastX = curX
	s.lastY = curY
	s.needsReset = true
	phase := platform.ScrollUpdate
	if s.gesture == dmGestureNone {
		s.gesture = dmGestureScroll
		phase = platform.ScrollBegin
	}
	events[0] = platform.ScrollEvent{
		X: x, Y: y, DX: dx, DY: dy,
		Precise: true, Mods: mods, Phase: phase,
	}
	return events, 1
}
