package platform

import "math"

// DefaultTrayPanelGap is the default spacing in logical pixels between the
// anchor (or work-area edge) and a clamped tray popup panel when TrayAnchor.Gap
// is non-positive (4 px; reserving 2*DefaultTrayPanelGap = 8 px vertical
// margin in FitContent usable height calculations).
const DefaultTrayPanelGap float32 = 4

// DesktopTrayPanelGap is the default anchor gap in logical pixels used by
// desktop tray backends (macOS, Windows, X11). Because 6 px <=
// 2*DefaultTrayPanelGap (8 px), FitContent's usable height clamp leaves at
// least 2 px margin on the opposite edge and never triggers secondary
// ClampTrayPanelRect height clamping on edge-docked trays.
const DesktopTrayPanelGap float32 = 6

// Size is a width and height in logical pixels.
type Size struct {
	W, H float32
}

// TrayEdge identifies the screen edge a status bar or taskbar lies on when a
// tray popup panel falls back to a corner anchor.
type TrayEdge uint8

const (
	TrayEdgeTop TrayEdge = iota
	TrayEdgeBottom
	TrayEdgeLeft
	TrayEdgeRight
)

// TrayAnchor carries an optional platform hint from a tray activation event or
// tray icon geometry lookup.
type TrayAnchor struct {
	// Rect is the tray icon bounding rectangle in global screen coordinates
	// with a top-left origin. Takes precedence when non-empty.
	Rect Rect
	// HasPoint is true when X and Y carry a single-point hint (Windows
	// notification coordinates, cursor fallback, or Linux SNI Activate).
	HasPoint bool
	X, Y     float32
	// Gap is the spacing between the anchor/work-area edge and the panel.
	// Non-positive values use DefaultTrayPanelGap.
	Gap float32
	// FallbackEdge chooses the default corner when no usable anchor is given.
	FallbackEdge TrayEdge
}

// TrayPanelOptions configures a platform-managed popup panel attached to a Tray.
type TrayPanelOptions struct {
	Width, Height float32
	Appearance    WindowAppearance
}

// TrayPanelSupport is optionally implemented by a Platform whose trays can host
// a popup panel anchored to a status item.
type TrayPanelSupport interface {
	NewTrayPanel(tray Tray, opts TrayPanelOptions, h Handler) (TrayPanel, error)
}

// TrayPanelWorkArea is optionally implemented by a TrayPanel that can report
// the usable work area dimensions (in logical pixels) of the display where
// the panel will appear for anchor.
type TrayPanelWorkArea interface {
	WorkAreaSize(anchor *TrayAnchor) (width, height float32, ok bool)
}

// TrayPanelAnchoredSizing is optionally implemented by a TrayPanel whose
// SetContentSize can place and clamp against an explicit target anchor before
// ShowAtTray is called, preventing stale-display clamping across monitors.
type TrayPanelAnchoredSizing interface {
	SetContentSizeAt(width, height float32, anchor *TrayAnchor)
}

// TrayPanel is a platform-managed popup surface anchored to a Tray.
// It reuses Window's Target/Size/RequestFrame/IME/Accessibility methods without
// participating in the main window list or taskbar.
type TrayPanel interface {
	Window
	// ShowAtTray opens (or repositions) the panel near its owning tray icon and
	// gives it keyboard focus.
	ShowAtTray(anchor *TrayAnchor)
	// HidePanel hides the panel without closing it.
	HidePanel()
	// SetContentSize resizes the panel in logical pixels and re-anchors it.
	SetContentSize(width, height float32)
}

// TrayAnchorHandler is optionally implemented alongside TrayHandler to receive
// platform anchor hints with primary activation events.
type TrayAnchorHandler interface {
	ActivatedAt(anchor TrayAnchor)
}

// TrayMenuOpeningHandler is optionally implemented alongside TrayHandler so the
// runtime can dismiss an open tray popup panel before a native menu opens.
type TrayMenuOpeningHandler interface {
	MenuOpening()
}

// ClampTrayPanelRect places a tray popup panel of panelSize near anchor and
// clamps it completely inside workArea (using a top-left coordinate system).
func ClampTrayPanelRect(anchor TrayAnchor, panelSize Size, workArea Rect) Rect {
	pw := max(float32(0), finiteZero32(panelSize.W))
	ph := max(float32(0), finiteZero32(panelSize.H))
	if !rectFinite(workArea) || workArea.Empty() {
		return Rect{X: finiteZero32(workArea.X), Y: finiteZero32(workArea.Y), W: pw, H: ph}
	}

	pw = clamp32(pw, 0, workArea.W)
	ph = clamp32(ph, 0, workArea.H)

	gap := anchor.Gap
	if !isFinite32(gap) || gap <= 0 {
		gap = DefaultTrayPanelGap
	}

	var ar Rect
	hasAnchor := false
	switch {
	case rectFinite(anchor.Rect) && !anchor.Rect.Empty():
		ar = anchor.Rect
		hasAnchor = true
	case anchor.HasPoint && isFinite32(anchor.X) && isFinite32(anchor.Y):
		ar = Rect{X: anchor.X, Y: anchor.Y, W: 1, H: 1}
		hasAnchor = true
	}

	left, top := workArea.X, workArea.Y
	right, bottom := workArea.X+workArea.W, workArea.Y+workArea.H

	if hasAnchor {
		dx := max(float32(0), max(left-(ar.X+ar.W), ar.X-right))
		dy := max(float32(0), max(top-(ar.Y+ar.H), ar.Y-bottom))
		margin := max(float32(160), min(workArea.W, workArea.H)*0.25)
		if dx > margin || dy > margin {
			hasAnchor = false
		}
	}

	var x, y float32
	if !hasAnchor {
		switch anchor.FallbackEdge {
		case TrayEdgeBottom, TrayEdgeRight:
			x = right - gap - pw
			y = bottom - gap - ph
		case TrayEdgeLeft:
			x = left + gap
			y = bottom - gap - ph
		default:
			x = right - gap - pw
			y = top + gap
		}
	} else {
		cx := ar.X + ar.W/2
		cy := ar.Y + ar.H/2
		var edge TrayEdge
		switch {
		case ar.Y+ar.H <= top:
			edge = TrayEdgeTop
		case ar.Y >= bottom:
			edge = TrayEdgeBottom
		case ar.X+ar.W <= left:
			edge = TrayEdgeLeft
		case ar.X >= right:
			edge = TrayEdgeRight
		case ar.Y < top:
			edge = TrayEdgeTop
		case ar.Y+ar.H > bottom:
			edge = TrayEdgeBottom
		case ar.X < left:
			edge = TrayEdgeLeft
		case ar.X+ar.W > right:
			edge = TrayEdgeRight
		default:
			dTop := cy - top
			dBottom := bottom - cy
			dLeft := cx - left
			dRight := right - cx
			edge = TrayEdgeTop
			best := dTop
			if dBottom < best {
				edge = TrayEdgeBottom
				best = dBottom
			}
			if dLeft < best {
				edge = TrayEdgeLeft
				best = dLeft
			}
			if dRight < best {
				edge = TrayEdgeRight
			}
		}

		switch edge {
		case TrayEdgeTop:
			x = cx - pw/2
			if ar.Y+ar.H <= top {
				y = top + gap
			} else {
				y = ar.Y + ar.H + gap
			}
		case TrayEdgeBottom:
			x = cx - pw/2
			if ar.Y >= bottom {
				y = bottom - gap - ph
			} else {
				y = ar.Y - gap - ph
			}
		case TrayEdgeLeft:
			y = cy - ph/2
			if ar.X+ar.W <= left {
				x = left + gap
			} else {
				x = ar.X + ar.W + gap
			}
		case TrayEdgeRight:
			y = cy - ph/2
			if ar.X >= right {
				x = right - gap - pw
			} else {
				x = ar.X - gap - pw
			}
		}
	}

	x = clamp32(x, left, right-pw)
	y = clamp32(y, top, bottom-ph)
	return Rect{X: x, Y: y, W: pw, H: ph}
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func finiteZero32(v float32) float32 {
	if !isFinite32(v) {
		return 0
	}
	return v
}

func rectFinite(r Rect) bool {
	return isFinite32(r.X) && isFinite32(r.Y) && isFinite32(r.W) && isFinite32(r.H)
}

func clamp32(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
