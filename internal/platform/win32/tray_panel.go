package win32

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultTrayPanelWidth      float32 = 320
	defaultTrayPanelHeight     float32 = 420
	trayPanelAnchorGap         float32 = platform.DesktopTrayPanelGap
	win32SuppressIconWindow            = 350 * time.Millisecond
	win32SuppressTaskbarWindow         = 250 * time.Millisecond
	trayIconHitSlop            int32   = 4
)

type monitorGeometry struct {
	monitor rect
	work    rect
	dpi     uint32
}

type win32AnchorInput struct {
	hasRect      bool
	iconRect     rect
	hasPoint     bool
	pt           point
	gap          float32
	fallbackEdge platform.TrayEdge
}

func normalizeTrayPanelSize(width, height float32) (float32, float32) {
	if width <= 0 {
		width = defaultTrayPanelWidth
	}
	if height <= 0 {
		height = defaultTrayPanelHeight
	}
	return width, height
}

// computeWin32PanelPlacement converts the target monitor work area and anchor
// from physical pixels to logical coordinates using the monitor's DPI, calls
// platform.ClampTrayPanelRect, and converts back to physical pixels clamped
// strictly inside mon.work.
func computeWin32PanelPlacement(in win32AnchorInput, panelLogical platform.Size, mon monitorGeometry) rect {
	scale := scaleForDPI(mon.dpi)
	workW, workH := mon.work.width(), mon.work.height()
	if workW <= 0 || workH <= 0 {
		workW, workH = mon.monitor.width(), mon.monitor.height()
		mon.work = mon.monitor
	}
	workLogical := platform.Rect{
		X: float32(mon.work.left) / scale,
		Y: float32(mon.work.top) / scale,
		W: float32(workW) / scale,
		H: float32(workH) / scale,
	}
	gap := in.gap
	if gap <= 0 {
		gap = trayPanelAnchorGap
	}
	anchor := platform.TrayAnchor{
		Gap:          gap,
		FallbackEdge: in.fallbackEdge,
	}
	if in.hasRect {
		anchor.Rect = platform.Rect{
			X: float32(in.iconRect.left) / scale,
			Y: float32(in.iconRect.top) / scale,
			W: float32(in.iconRect.width()) / scale,
			H: float32(in.iconRect.height()) / scale,
		}
	}
	if in.hasPoint {
		anchor.HasPoint = true
		anchor.X = float32(in.pt.x) / scale
		anchor.Y = float32(in.pt.y) / scale
	}

	pwLogical, phLogical := normalizeTrayPanelSize(panelLogical.W, panelLogical.H)
	placed := platform.ClampTrayPanelRect(anchor, platform.Size{W: pwLogical, H: phLogical}, workLogical)

	pw := min(physical(placed.W, scale), max(1, workW))
	ph := min(physical(placed.H, scale), max(1, workH))
	left := roundPixel(placed.X * scale)
	top := roundPixel(placed.Y * scale)
	if left < mon.work.left {
		left = mon.work.left
	}
	if left+pw > mon.work.right {
		left = mon.work.right - pw
	}
	if top < mon.work.top {
		top = mon.work.top
	}
	if top+ph > mon.work.bottom {
		top = mon.work.bottom - ph
	}
	return rect{left: left, top: top, right: left + pw, bottom: top + ph}
}

func isTaskbarOrOverflowClass(className string) bool {
	switch className {
	case "Shell_TrayWnd",
		"Shell_SecondaryTrayWnd",
		"NotifyIconOverflowWindow",
		"TopLevelWindowForOverflowXamlIsland":
		return true
	}
	return false
}

func pointInRectSlop(pt point, r rect, slop int32) bool {
	return pt.x >= r.left-slop && pt.x <= r.right+slop &&
		pt.y >= r.top-slop && pt.y <= r.bottom+slop
}

func shouldConsumeWin32SuppressToggle(now, until time.Time, panelHidden bool) bool {
	if !panelHidden || until.IsZero() {
		return false
	}
	return !now.After(until)
}
