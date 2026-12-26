package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// SendWheel injects a single wheel event without automatically running a frame.
func (h *Headless) SendWheel(ev core.WheelEvent) {
	if h.isNil() {
		return
	}
	h.handle.SendWheel(corebridge.WheelInput{
		PositionX: ev.Position.X,
		PositionY: ev.Position.Y,
		DeltaX:    ev.Delta.X,
		DeltaY:    ev.Delta.Y,
		Modifiers: mapCoreModifiers(ev.Modifiers),
	})
}

// Scroll injects a wheel delta at (x, y) and settles synchronous frame work
// without advancing the manual clock or waiting for background
// Cx.Task/Resource[T] work. Calling Scroll from a non-settleable context
// panics; use SendWheel there instead.
func (h *Headless) Scroll(x, y, dx, dy float32) {
	if h.isNil() {
		return
	}
	h.SendWheel(core.WheelEvent{
		Position: core.Point{X: x, Y: y},
		Delta:    core.Point{X: dx, Y: dy},
	})
	h.handle.SettleSync()
}
