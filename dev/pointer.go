package dev

import (
	"fmt"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func visibleTargetCenter(info InspectInfo) (core.Point, error) {
	if info.Hidden || info.VisibleRect.Width <= 0 || info.VisibleRect.Height <= 0 {
		label := info.Path
		if label == "" {
			label = info.ExplicitID
		}
		return core.Point{}, fmt.Errorf("dev: target %q is not visible", label)
	}
	return info.VisibleRect.Center(), nil
}

func mapCorePointerToBridge(ev core.PointerEvent) corebridge.PointerInput {
	return corebridge.PointerInput{
		Phase:     mapCorePointerPhase(ev.Phase),
		Type:      mapCorePointerType(ev.Type),
		Primary:   ev.Primary,
		Button:    mapCorePointerButton(ev.Button),
		Buttons:   mapCorePointerButtons(ev.Buttons),
		Eraser:    ev.Eraser,
		Modifiers: mapCoreModifiers(ev.Modifiers),
		PointerID: int(ev.PointerID),
		Clicks:    ev.Clicks,
		PositionX: ev.Position.X,
		PositionY: ev.Position.Y,
		Pressure:  ev.Pressure,
		TiltX:     ev.TiltX,
		TiltY:     ev.TiltY,
		Twist:     ev.Twist,
		ContactW:  ev.ContactSize.Width,
		ContactH:  ev.ContactSize.Height,
	}
}

func mapCorePointerPhase(p core.PointerPhase) uint8 {
	switch p {
	case core.PointerMove:
		return corebridge.PointerPhaseMove
	case core.PointerDown:
		return corebridge.PointerPhaseDown
	case core.PointerUp:
		return corebridge.PointerPhaseUp
	case core.PointerEnter:
		return corebridge.PointerPhaseEnter
	case core.PointerLeave:
		return corebridge.PointerPhaseLeave
	case core.PointerCancel:
		return corebridge.PointerPhaseCancel
	default:
		return 0
	}
}

func mapCorePointerType(t core.PointerType) uint8 {
	switch t {
	case core.PointerMouse:
		return corebridge.PointerTypeMouse
	case core.PointerTouch:
		return corebridge.PointerTypeTouch
	case core.PointerPen:
		return corebridge.PointerTypePen
	default:
		return 0
	}
}

func mapCorePointerButton(b core.PointerButton) uint8 {
	switch b {
	case core.PointerButtonNone:
		return corebridge.PointerButtonNone
	case core.PointerButtonPrimary:
		return corebridge.PointerButtonPrimary
	case core.PointerButtonSecondary:
		return corebridge.PointerButtonSecondary
	case core.PointerButtonMiddle:
		return corebridge.PointerButtonMiddle
	case core.PointerButtonBack:
		return corebridge.PointerButtonBack
	case core.PointerButtonForward:
		return corebridge.PointerButtonForward
	default:
		return 0xFF
	}
}

func mapCorePointerButtons(mask core.PointerButtons) uint8 {
	var out uint8
	if mask&core.PointerButtonsPrimary != 0 {
		out |= corebridge.PointerButtonsPrimary
	}
	if mask&core.PointerButtonsSecondary != 0 {
		out |= corebridge.PointerButtonsSecondary
	}
	if mask&core.PointerButtonsMiddle != 0 {
		out |= corebridge.PointerButtonsMiddle
	}
	if mask&core.PointerButtonsBack != 0 {
		out |= corebridge.PointerButtonsBack
	}
	if mask&core.PointerButtonsForward != 0 {
		out |= corebridge.PointerButtonsForward
	}
	return out
}

func mapCoreModifiers(mask core.Modifiers) uint8 {
	var out uint8
	if mask&core.ModifierShift != 0 {
		out |= corebridge.ModifierShift
	}
	if mask&core.ModifierControl != 0 {
		out |= corebridge.ModifierControl
	}
	if mask&core.ModifierAlt != 0 {
		out |= corebridge.ModifierAlt
	}
	if mask&core.ModifierCommand != 0 {
		out |= corebridge.ModifierCommand
	}
	return out
}

// SendPointer injects a single unified pointer event without automatically
// running a frame.
func (h *Headless) SendPointer(ev core.PointerEvent) {
	if h.isNil() {
		return
	}
	h.handle.SendPointer(mapCorePointerToBridge(ev))
}

// ClickAt moves the primary mouse pointer to pt, clicks the primary button, and
// settles synchronous frame work without advancing the manual clock or waiting
// for background Cx.Task/Resource[T] work. Calling ClickAt from a
// non-settleable context panics; use SendPointer there instead.
func (h *Headless) ClickAt(pt core.Point) {
	if h.isNil() {
		return
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
	h.handle.SettleSync()
}

// Click clicks the center of the visible rectangle of the node identified by id
// and settles synchronous frame work without advancing the manual clock or
// waiting for background Cx.Task/Resource[T] work. It returns an error without
// settling if the target is missing or not visible. Calling Click from a
// non-settleable context panics; use SendPointer there instead.
func (h *Headless) Click(id string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := Inspect(h, id)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.ClickAt(pt)
	return nil
}

// ClickPath clicks the center of the visible rectangle of the node at canonical
// path and settles synchronous frame work without advancing the manual clock or
// waiting for background Cx.Task/Resource[T] work. It returns an error without
// settling if the target is missing or not visible. Calling ClickPath from a
// non-settleable context panics; use SendPointer there instead.
func (h *Headless) ClickPath(path string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := InspectPath(h, path)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.ClickAt(pt)
	return nil
}

// RightClickAt moves the primary mouse pointer to pt, clicks the secondary
// button, and settles synchronous frame work without advancing the manual clock
// or waiting for background Cx.Task/Resource[T] work. Calling RightClickAt from
// a non-settleable context panics; use SendPointer there instead.
func (h *Headless) RightClickAt(pt core.Point) {
	if h.isNil() {
		return
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonSecondary, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonSecondary, Position: pt})
	h.handle.SettleSync()
}

// RightClick right-clicks the center of the visible rectangle of the node
// identified by id and settles synchronous frame work without advancing the
// manual clock or waiting for background Cx.Task/Resource[T] work. It returns
// an error without settling if the target is missing or not visible. Calling
// RightClick from a non-settleable context panics; use SendPointer there instead.
func (h *Headless) RightClick(id string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := Inspect(h, id)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.RightClickAt(pt)
	return nil
}

// RightClickPath right-clicks the center of the visible rectangle of the node
// at canonical path and settles synchronous frame work without advancing the
// manual clock or waiting for background Cx.Task/Resource[T] work. It returns
// an error without settling if the target is missing or not visible. Calling
// RightClickPath from a non-settleable context panics; use SendPointer there
// instead.
func (h *Headless) RightClickPath(path string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := InspectPath(h, path)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.RightClickAt(pt)
	return nil
}

// Drag moves the primary mouse pointer from from to to while holding the
// primary button across steps interpolated moves (values <= 0 clamp to 1),
// releases at to, and settles synchronous frame work without advancing the
// manual clock or waiting for background Cx.Task/Resource[T] work. Calling
// Drag from a non-settleable context panics; use SendPointer there instead.
func (h *Headless) Drag(from, to core.Point, steps int) {
	if h.isNil() {
		return
	}
	if steps <= 0 {
		steps = 1
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: from})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: from})
	for i := 1; i <= steps; i++ {
		pt := to
		if i < steps {
			t := float32(i) / float32(steps)
			pt = core.Point{
				X: from.X + (to.X-from.X)*t,
				Y: from.Y + (to.Y-from.Y)*t,
			}
		}
		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: to})
	h.handle.SettleSync()
}

// DoubleClick double-clicks the center of the visible rectangle of the node
// identified by id and settles synchronous frame work without advancing the
// manual clock or waiting for background Cx.Task/Resource[T] work. It returns
// an error without settling if the target is missing or not visible. Calling
// DoubleClick from a non-settleable context panics; use SendPointer there
// instead.
func (h *Headless) DoubleClick(id string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := Inspect(h, id)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
	h.handle.SettleSync()
	return nil
}

// Hover moves the primary mouse pointer to the center of the visible rectangle
// of the node identified by id and settles synchronous frame work without
// advancing the manual clock or waiting for background Cx.Task/Resource[T]
// work. It returns an error without settling if the target is missing or not
// visible. Calling Hover from a non-settleable context panics; use SendPointer
// there instead.
func (h *Headless) Hover(id string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := Inspect(h, id)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.handle.SettleSync()
	return nil
}

// HoverPath moves the primary mouse pointer to the center of the visible
// rectangle of the node at canonical path and settles synchronous frame work
// without advancing the manual clock or waiting for background
// Cx.Task/Resource[T] work. It returns an error without settling if the target
// is missing or not visible. Calling HoverPath from a non-settleable context
// panics; use SendPointer there instead.
func (h *Headless) HoverPath(path string) error {
	if h.isNil() {
		return errNilHeadless
	}
	info, err := InspectPath(h, path)
	if err != nil {
		return err
	}
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.handle.SettleSync()
	return nil
}

// LeaveWindow sends a mouse PointerLeave event for the window and settles
// synchronous frame work without advancing the manual clock or waiting for
// background Cx.Task/Resource[T] work. Calling LeaveWindow from a
// non-settleable context panics; use SendPointer there instead.
func (h *Headless) LeaveWindow() {
	if h.isNil() {
		return
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerLeave, Type: core.PointerMouse, PointerID: core.MousePointerID})
	h.handle.SettleSync()
}

// SetWindowActive updates the window active state without running a frame.
// Deactivating the window synchronously retires active pointers and drains
// safe post-events.
func (h *Headless) SetWindowActive(active bool) {
	if h.isNil() {
		return
	}
	h.handle.SetWindowActive(active)
}
