package ui

import "github.com/linuxsong/ambi/internal/platform"

const (
	pMove = platform.PointerMove
	pDown = platform.PointerDown
	pUp   = platform.PointerUp
)

func pe(kind platform.PointerPhase, p Point) platform.PointerEvent {
	return platform.PointerEvent{Phase: kind, Button: pointerButtonForPhase(kind, platform.PointerButtonPrimary), X: p.X, Y: p.Y, Clicks: 1}
}
