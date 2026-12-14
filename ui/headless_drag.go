package ui

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/platform"
)

// Drag presses the left button at (x0, y0), moves to (x1, y1) in a few
// steps and releases there, like a user dragging.
func (h *Headless) Drag(x0, y0, x1, y1 float32) {
	ev := func(phase platform.PointerPhase, held platform.PointerButtons, x, y float32) {
		btn := platform.PointerButtonNone
		if phase == platform.PointerDown || phase == platform.PointerUp {
			btn = platform.PointerButtonPrimary
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: phase, Primary: true, X: x, Y: y, Button: btn, Buttons: held, Clicks: 1})
		})
	}
	ev(platform.PointerMove, 0, x0, y0)
	ev(platform.PointerDown, platform.PointerButtonsPrimary, x0, y0)
	for i := 1; i <= 4; i++ {
		t := float32(i) / 4
		ev(platform.PointerMove, platform.PointerButtonsPrimary, x0+(x1-x0)*t, y0+(y1-y0)*t)
	}
	ev(platform.PointerUp, 0, x1, y1)
}

// PressAt moves the pointer to (x, y) and presses the left button there,
// without releasing it: the first step of a drag taken one step at a time
// (PressAt, MoveAt..., ReleaseAt), for example to press Escape halfway.
func (h *Headless) PressAt(x, y float32) {
	h.pointerAt(platform.PointerMove, Point{x, y})
	h.pointerAt(platform.PointerDown, Point{x, y})
}

// MoveAt moves the pointer to (x, y) with the button held after PressAt
// (a drag move). Without a held button it is the same as HoverAt.
func (h *Headless) MoveAt(x, y float32) { h.pointerAt(platform.PointerMove, Point{x, y}) }

// ReleaseAt releases the button pressed with PressAt at (x, y).
func (h *Headless) ReleaseAt(x, y float32) { h.pointerAt(platform.PointerUp, Point{x, y}) }

// ClickWith clicks the center of the element with modifier keys held
// (ModCmd for Cmd-click, ModShift for Shift-click); handlers read them
// with Cx.Modifiers.
func (h *Headless) ClickWith(id string, mods Modifiers) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	for _, k := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
		btn := platform.PointerButtonNone
		var held platform.PointerButtons
		if k == platform.PointerDown || k == platform.PointerUp {
			btn = platform.PointerButtonPrimary
		}
		if k == platform.PointerDown {
			held = platform.PointerButtonsPrimary
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: k, Primary: true, X: p.X, Y: p.Y, Button: btn, Buttons: held, Clicks: 1, Mods: platform.Modifiers(mods)})
		})
	}
	return nil
}

// StartDrag presses the left button on the element and moves past the drag
// threshold, starting a drag of its Draggable ancestor. Follow it with
// DragOver and Drop (or Press("escape") to cancel).
func (h *Headless) StartDrag(id string) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.pointerAt(platform.PointerMove, p)
	h.pointerAt(platform.PointerDown, p)
	var threshold float32
	h.do(func() { threshold = h.w.dragThreshold() })
	h.pointerAt(platform.PointerMove, Point{p.X, p.Y + 2*threshold})
	var active bool
	h.do(func() { active = h.w.dnd != nil && h.w.dnd.active })
	if !active {
		h.pointerAt(platform.PointerUp, p)
		return fmt.Errorf("ui: %q is not inside a Draggable element", id)
	}
	return nil
}

// DragOver moves an active drag to the center of the element.
func (h *Headless) DragOver(id string) error {
	b, err := h.bounds(id)
	if err != nil {
		return err
	}
	return h.DragOverAt(id, b.Width/2, b.Height/2)
}

// DragOverAt moves an active drag to (x, y) relative to the element's
// top-left corner (logical pixels).
func (h *Headless) DragOverAt(id string, x, y float32) error {
	b, err := h.bounds(id)
	if err != nil {
		return err
	}
	h.pointerAt(platform.PointerMove, Point{b.X + x, b.Y + y})
	return nil
}

// Drop releases the button where the drag is.
func (h *Headless) Drop() {
	var p Point
	h.do(func() { p = h.w.pointerPos })
	h.pointerAt(platform.PointerUp, p)
}

// DragTo drags the Draggable element containing src onto the center of dst.
func (h *Headless) DragTo(src, dst string) error {
	if err := h.StartDrag(src); err != nil {
		return err
	}
	if err := h.DragOver(dst); err != nil {
		h.Press("escape")
		return err
	}
	h.Drop()
	return nil
}

func (h *Headless) pointerAt(phase platform.PointerPhase, p Point) {
	btn := platform.PointerButtonNone
	var held platform.PointerButtons
	if phase == platform.PointerDown || phase == platform.PointerUp {
		btn = platform.PointerButtonPrimary
	}
	if phase == platform.PointerDown {
		held = platform.PointerButtonsPrimary
	}
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: phase, Primary: true, X: p.X, Y: p.Y, Button: btn, Buttons: held, Clicks: 1})
	})
}

// bounds returns the visible part of an element (window coordinates).
func (h *Headless) bounds(id string) (Rect, error) {
	var r Rect
	var err error
	h.do(func() {
		if h.w.presented == nil {
			err = errors.New("no presented frame")
			return
		}
		n := h.w.presented.byID.get(id)
		if n == nil {
			err = errors.New(h.w.presented.noElement(id))
			return
		}
		r = h.w.presented.windowBounds(n)
	})
	return r, err
}
