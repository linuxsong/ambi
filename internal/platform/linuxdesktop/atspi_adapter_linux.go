//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"image"

	"github.com/linuxsong/ambi/internal/platform"
)

// AccessibilityAdapter is the window-scoped Linux accessibility backend
// contract shared by Wayland and X11.
type AccessibilityAdapter interface {
	Publishes() bool
	SetRoot(*platform.AXNode)
	SetFocused(bool)
	Announce(message string, assertive bool)
	ClearAnnouncements()
	Update()
	Close()
}

// BoundsAdapter is optionally implemented by AccessibilityAdapter backends
// that consume root window bounds in screen coordinates (X11). Wayland omits
// screen bounds (ADR-039 §6.4).
type BoundsAdapter interface {
	SetWindowBounds(outer, inner image.Rectangle)
}
