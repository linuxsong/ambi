package ui

import "github.com/linuxsong/ambi/internal/platform"

const (
	pMove = platform.PointerMove
	pDown = platform.PointerDown
	pUp   = platform.PointerUp
)

func pe(kind platform.PointerKind, p Point) platform.PointerEvent {
	return platform.PointerEvent{Kind: kind, X: p.X, Y: p.Y, Clicks: 1}
}
