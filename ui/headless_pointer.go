package ui

import "github.com/linuxsong/ambi/internal/platform"

// normalizeHeadlessPointerID ensures touch and pen pointers always carry a
// strictly positive ID distinct from mouse pointer ID 0.
func normalizeHeadlessPointerID(pointerID int) int {
	if pointerID > 0 {
		return pointerID
	}
	return (1 << 30) - pointerID
}

// SendPointer injects a raw unified pointer event into the headless window.
// For Mouse events PointerID is forced to 0 and Primary to true; Touch and Pen
// events require positive PointerID values (non-positive values are normalized
// to distinct positive identifiers). Hover entry (PointerEnter) is
// framework-derived; passing PointerEnter dispatches a PointerMove at (X, Y).
func (h *Headless) SendPointer(e PointerEvent) {
	phase := platform.PointerPhase(e.Phase)
	if e.Phase == PointerEnter {
		phase = platform.PointerMove
	}
	pid := e.PointerID
	primary := e.Primary
	if e.Type == PointerMouse {
		pid = 0
		primary = true
	} else {
		pid = normalizeHeadlessPointerID(pid)
	}
	clicks := 0
	if phase == platform.PointerDown || phase == platform.PointerUp {
		clicks = 1
	}
	h.sendPointer(platform.PointerEvent{
		Phase:         phase,
		X:             e.X,
		Y:             e.Y,
		Button:        platform.PointerButton(e.Button),
		Buttons:       platform.PointerButtons(e.Buttons),
		Clicks:        clicks,
		Mods:          platform.Modifiers(e.Mods),
		PointerID:     pid,
		Type:          platform.PointerType(e.Type),
		Primary:       primary,
		Pressure:      e.Pressure,
		TiltX:         e.TiltX,
		TiltY:         e.TiltY,
		Twist:         e.Twist,
		ContactWidth:  e.ContactWidth,
		ContactHeight: e.ContactHeight,
		Eraser:        e.Eraser,
	})
}

// TouchDown starts a touch contact with identifier pointerID at window
// coordinates (x, y). The first active touch in a batch becomes Primary.
func (h *Headless) TouchDown(pointerID int, x, y float32) {
	h.sendPointer(platform.PointerEvent{
		Phase:     platform.PointerDown,
		Type:      platform.PointerTouch,
		PointerID: normalizeHeadlessPointerID(pointerID),
		X:         x,
		Y:         y,
		Button:    platform.PointerButtonPrimary,
		Buttons:   platform.PointerButtonsPrimary,
		Clicks:    1,
		Pressure:  0.5,
	})
}

// TouchMove moves an active touch contact pointerID to window coordinates (x, y).
func (h *Headless) TouchMove(pointerID int, x, y float32) {
	pid := normalizeHeadlessPointerID(pointerID)
	h.do(func() {
		if h.w.hidden {
			return
		}
		held := platform.PointerButtonsPrimary
		var primary bool
		if ptr := h.w.findPointer(pid); ptr != nil {
			if ptr.buttons != 0 {
				held = platform.PointerButtons(ptr.buttons)
			}
			primary = ptr.primary
		}
		h.w.pointer(platform.PointerEvent{
			Phase:     platform.PointerMove,
			Type:      platform.PointerTouch,
			PointerID: pid,
			Primary:   primary,
			X:         x,
			Y:         y,
			Buttons:   held,
			Pressure:  0.5,
		})
	})
}

// TouchUp lifts an active touch contact pointerID at window coordinates (x, y).
func (h *Headless) TouchUp(pointerID int, x, y float32) {
	pid := normalizeHeadlessPointerID(pointerID)
	h.do(func() {
		var primary bool
		if ptr := h.w.findPointer(pid); ptr != nil {
			primary = ptr.primary
		}
		h.w.pointer(platform.PointerEvent{
			Phase:     platform.PointerUp,
			Type:      platform.PointerTouch,
			PointerID: pid,
			Primary:   primary,
			X:         x,
			Y:         y,
			Button:    platform.PointerButtonPrimary,
			Clicks:    1,
		})
	})
}

// TouchCancel cancels an active touch contact pointerID.
func (h *Headless) TouchCancel(pointerID int) {
	pid := normalizeHeadlessPointerID(pointerID)
	h.do(func() {
		var pos Point
		var primary bool
		if ptr := h.w.findPointer(pid); ptr != nil {
			pos = ptr.lastPos
			primary = ptr.primary
		}
		h.w.pointer(platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerTouch,
			PointerID: pid,
			Primary:   primary,
			X:         pos.X,
			Y:         pos.Y,
		})
	})
}

// PenDown presses a stylus tip with identifier pointerID at window coordinates
// (x, y) and hardware pressure in [0, 1].
func (h *Headless) PenDown(pointerID int, x, y float32, pressure float32) {
	h.sendPointer(platform.PointerEvent{
		Phase:     platform.PointerDown,
		Type:      platform.PointerPen,
		PointerID: normalizeHeadlessPointerID(pointerID),
		Primary:   true,
		X:         x,
		Y:         y,
		Button:    platform.PointerButtonPrimary,
		Buttons:   platform.PointerButtonsPrimary,
		Clicks:    1,
		Pressure:  pressure,
	})
}

// PenMove moves a hovering or pressed stylus with identifier pointerID to (x, y).
// While the stylus holds buttons (from PenDown), those held buttons are
// preserved in the event mask.
func (h *Headless) PenMove(pointerID int, x, y float32, pressure float32) {
	pid := normalizeHeadlessPointerID(pointerID)
	h.do(func() {
		if h.w.hidden {
			return
		}
		var held platform.PointerButtons
		primary := true
		if ptr := h.w.findPointer(pid); ptr != nil {
			held = platform.PointerButtons(ptr.buttons)
			primary = ptr.primary
		}
		h.w.pointer(platform.PointerEvent{
			Phase:     platform.PointerMove,
			Type:      platform.PointerPen,
			PointerID: pid,
			Primary:   primary,
			X:         x,
			Y:         y,
			Buttons:   held,
			Pressure:  pressure,
		})
	})
}

// PenUp lifts a pressed stylus tip with identifier pointerID at (x, y).
func (h *Headless) PenUp(pointerID int, x, y float32) {
	pid := normalizeHeadlessPointerID(pointerID)
	h.do(func() {
		primary := true
		if ptr := h.w.findPointer(pid); ptr != nil {
			primary = ptr.primary
		}
		h.w.pointer(platform.PointerEvent{
			Phase:     platform.PointerUp,
			Type:      platform.PointerPen,
			PointerID: pid,
			Primary:   primary,
			X:         x,
			Y:         y,
			Button:    platform.PointerButtonPrimary,
			Clicks:    1,
		})
	})
}

// PenCancel cancels an active stylus session identified by pointerID.
func (h *Headless) PenCancel(pointerID int) {
	pid := normalizeHeadlessPointerID(pointerID)
	h.do(func() {
		var pos Point
		primary := true
		if ptr := h.w.findPointer(pid); ptr != nil {
			pos = ptr.lastPos
			primary = ptr.primary
		}
		h.w.pointer(platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerPen,
			PointerID: pid,
			Primary:   primary,
			X:         pos.X,
			Y:         pos.Y,
		})
	})
}

// WheelAt delivers a scroll or trackpad pinch event at window position (x, y).
// Non-zero, non-unit Zoom values normalize Magnify = Zoom - 1 with Pinch set,
// while ScrollNoPhase/ScrollUpdate/ScrollMomentum/ScrollBegin/ScrollEnd/
// ScrollMomentumEnd are mapped from Phase, Momentum, Precise, and Pinch so
// tests can verify gesture latching cleanly.
func (h *Headless) WheelAt(x, y float32, e WheelEvent) {
	magnify := float32(0)
	if e.Zoom != 0 && e.Zoom != 1 {
		magnify = e.Zoom - 1
	}
	pinch := e.Pinch || magnify != 0
	phase := platform.ScrollUpdate
	switch e.Phase {
	case WheelStart:
		phase = platform.ScrollBegin
	case WheelMove:
		if e.Momentum {
			phase = platform.ScrollMomentum
		} else if !e.Precise && !pinch {
			phase = platform.ScrollNoPhase
		}
	case WheelEnd:
		if e.Momentum {
			phase = platform.ScrollMomentumEnd
		} else {
			phase = platform.ScrollEnd
		}
	}
	h.do(func() {
		if h.w.hidden {
			return
		}
		h.w.scrollEvent(platform.ScrollEvent{
			Phase:   phase,
			X:       x,
			Y:       y,
			DX:      e.DeltaX,
			DY:      e.DeltaY,
			Magnify: magnify,
			Pinch:   pinch,
			Precise: e.Precise,
			Mods:    platform.Modifiers(e.Mods),
		})
	})
}
