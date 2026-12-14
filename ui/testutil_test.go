package ui

import "github.com/linuxsong/ambi/internal/platform"

const (
	pMove = platform.PointerMove
	pDown = platform.PointerDown
	pUp   = platform.PointerUp
)

func pe(phase platform.PointerPhase, p Point) platform.PointerEvent {
	var btn platform.PointerButton
	var held platform.PointerButtons
	if phase == platform.PointerDown || phase == platform.PointerUp {
		btn = platform.PointerButtonPrimary
	}
	if phase == platform.PointerDown {
		held = platform.PointerButtonsPrimary
	}
	return platform.PointerEvent{Phase: phase, Primary: true, X: p.X, Y: p.Y, Button: btn, Buttons: held, Clicks: 1}
}
