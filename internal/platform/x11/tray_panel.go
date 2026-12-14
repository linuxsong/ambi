package x11

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultTrayPanelWidth  float32 = 320
	defaultTrayPanelHeight float32 = 420
	trayPanelAnchorGap     float32 = platform.DesktopTrayPanelGap
	x11SuppressIconWindow          = 300 * time.Millisecond
	x11SuppressEdgeWindow          = 250 * time.Millisecond
	x11IconHitSlop         int32   = 48
	x11PanelEdgeSlop       int32   = 48
)

type x11Rect struct {
	x, y          int32
	width, height int32
}

type x11Point struct {
	x, y int32
}

type x11AnchorInput struct {
	hasRect      bool
	rect         x11Rect
	hasPoint     bool
	pt           x11Point
	gap          float32
	fallbackEdge platform.TrayEdge
}

// SNI hosts use (0, 0) for missing coordinates. Sample the pointer once so
// measurement, placement and the next FocusOut agree even if it moves.
func x11ActivationAnchor(x, y int32, scale float32, pointer func() (x11Point, bool)) (platform.TrayAnchor, x11AnchorInput) {
	in := x11AnchorInput{gap: trayPanelAnchorGap, fallbackEdge: platform.TrayEdgeTop}
	if x != 0 || y != 0 {
		in.pt, in.hasPoint = x11Point{x: x, y: y}, true
	} else {
		in.pt, in.hasPoint = pointer()
	}
	if scale <= 0 {
		scale = 1
	}
	return platform.TrayAnchor{
		X: float32(in.pt.x) / scale, Y: float32(in.pt.y) / scale,
		HasPoint: in.hasPoint, Gap: in.gap, FallbackEdge: in.fallbackEdge,
	}, in
}

// Keep the RandR primary first for the no-position fallback, without
// changing the shared CRTC order used for display and refresh rate queries.
func x11TrayMonitors(crtcs []crtcRate) []x11Rect {
	out := make([]x11Rect, 0, len(crtcs))
	for _, c := range crtcs {
		if c.width == 0 || c.height == 0 {
			continue
		}
		out = append(out, x11Rect{x: c.x, y: c.y, width: int32(c.width), height: int32(c.height)})
		if c.primary {
			out[0], out[len(out)-1] = out[len(out)-1], out[0]
		}
	}
	return out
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

func (r x11Rect) empty() bool { return r.width <= 0 || r.height <= 0 }

func (r x11Rect) containsPoint(pt x11Point) bool {
	return pt.x >= r.x && pt.x < r.x+r.width && pt.y >= r.y && pt.y < r.y+r.height
}

func (r x11Rect) intersect(o x11Rect) (x11Rect, bool) {
	if r.empty() || o.empty() {
		return x11Rect{}, false
	}
	x1, y1 := max(int64(r.x), int64(o.x)), max(int64(r.y), int64(o.y))
	x2 := min(int64(r.x)+int64(r.width), int64(o.x)+int64(o.width))
	y2 := min(int64(r.y)+int64(r.height), int64(o.y)+int64(o.height))
	if x2 <= x1 || y2 <= y1 || x2-x1 > math.MaxInt32 || y2-y1 > math.MaxInt32 {
		return x11Rect{}, false
	}
	return x11Rect{x: int32(x1), y: int32(y1), width: int32(x2 - x1), height: int32(y2 - y1)}, true
}

func pointDistSquaredToRect(pt x11Point, r x11Rect) int64 {
	var dx, dy int64
	if pt.x < r.x {
		dx = int64(r.x - pt.x)
	} else if pt.x >= r.x+r.width {
		dx = int64(pt.x - (r.x + r.width - 1))
	}
	if pt.y < r.y {
		dy = int64(r.y - pt.y)
	} else if pt.y >= r.y+r.height {
		dy = int64(pt.y - (r.y + r.height - 1))
	}
	return dx*dx + dy*dy
}

func pickX11Monitor(monitors []x11Rect, rootW, rootH int32, anchor x11AnchorInput) x11Rect {
	if len(monitors) == 0 {
		return x11Rect{width: max(1, rootW), height: max(1, rootH)}
	}
	var target x11Point
	hasTarget := false
	switch {
	case anchor.hasRect && !anchor.rect.empty():
		target = x11Point{
			x: anchor.rect.x + anchor.rect.width/2,
			y: anchor.rect.y + anchor.rect.height/2,
		}
		hasTarget = true
	case anchor.hasPoint:
		target = anchor.pt
		hasTarget = true
	}
	if !hasTarget {
		return monitors[0]
	}
	for _, m := range monitors {
		if m.containsPoint(target) {
			return m
		}
	}
	best := monitors[0]
	bestDist := pointDistSquaredToRect(target, best)
	for _, m := range monitors[1:] {
		if d := pointDistSquaredToRect(target, m); d < bestDist {
			best, bestDist = m, d
		}
	}
	return best
}

func pickX11WorkArea(monitors []x11Rect, netWorkArea *x11Rect, rootW, rootH int32, anchor x11AnchorInput) (work, monitor x11Rect) {
	monitor = pickX11Monitor(monitors, rootW, rootH, anchor)
	work = monitor
	if netWorkArea != nil && !netWorkArea.empty() {
		if clipped, ok := monitor.intersect(*netWorkArea); ok {
			work = clipped
		}
	}
	return work, monitor
}

func roundPixel(v float32) int32 {
	if v >= 0 {
		return int32(v + 0.5)
	}
	return int32(v - 0.5)
}

// computeX11PanelPlacement converts monitor work area and anchor into logical
// pixels, invokes platform.ClampTrayPanelRect, and converts back to physical
// X11 coordinates strictly inside the target work area.
func computeX11PanelPlacement(
	anchor x11AnchorInput,
	panelLogical platform.Size,
	monitors []x11Rect,
	netWorkArea *x11Rect,
	rootW, rootH int32,
	scale float32,
) (x, y int32, pw, ph uint32) {
	if scale <= 0 {
		scale = 1
	}
	work, _ := pickX11WorkArea(monitors, netWorkArea, rootW, rootH, anchor)
	workLogical := platform.Rect{
		X: float32(work.x) / scale,
		Y: float32(work.y) / scale,
		W: float32(work.width) / scale,
		H: float32(work.height) / scale,
	}
	gap := anchor.gap
	if gap <= 0 {
		gap = trayPanelAnchorGap
	}
	pa := platform.TrayAnchor{
		Gap:          gap,
		FallbackEdge: anchor.fallbackEdge,
	}
	if anchor.hasRect && !anchor.rect.empty() {
		pa.Rect = platform.Rect{
			X: float32(anchor.rect.x) / scale,
			Y: float32(anchor.rect.y) / scale,
			W: float32(anchor.rect.width) / scale,
			H: float32(anchor.rect.height) / scale,
		}
	}
	if anchor.hasPoint {
		pa.HasPoint = true
		pa.X = float32(anchor.pt.x) / scale
		pa.Y = float32(anchor.pt.y) / scale
	}

	pwLogical, phLogical := normalizeTrayPanelSize(panelLogical.W, panelLogical.H)
	placed := platform.ClampTrayPanelRect(pa, platform.Size{W: pwLogical, H: phLogical}, workLogical)

	wPhys := min(int32(physical(placed.W, scale)), max(1, work.width))
	hPhys := min(int32(physical(placed.H, scale)), max(1, work.height))
	px := roundPixel(placed.X * scale)
	py := roundPixel(placed.Y * scale)
	if px < work.x {
		px = work.x
	}
	if px+wPhys > work.x+work.width {
		px = work.x + work.width - wPhys
	}
	if py < work.y {
		py = work.y
	}
	if py+hPhys > work.y+work.height {
		py = work.y + work.height - hPhys
	}
	return px, py, uint32(max(1, wPhys)), uint32(max(1, hPhys))
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// classifyX11DeactivateSuppress estimates whether FocusOut was triggered by
// clicking the tray icon or dock strip, arming a short toggle suppression window.
func classifyX11DeactivateSuppress(
	cur x11Point, hasCur bool,
	lastIconPt x11Point, hasLastIcon bool,
	workArea, monitor x11Rect,
) time.Duration {
	if !hasCur {
		return 0
	}
	if hasLastIcon && abs32(cur.x-lastIconPt.x) <= x11IconHitSlop && abs32(cur.y-lastIconPt.y) <= x11IconHitSlop {
		return x11SuppressIconWindow
	}
	if !monitor.empty() && monitor.containsPoint(cur) {
		if !workArea.empty() && !workArea.containsPoint(cur) {
			return x11SuppressEdgeWindow
		}
		if cur.y-monitor.y < x11PanelEdgeSlop ||
			(monitor.y+monitor.height)-cur.y <= x11PanelEdgeSlop ||
			cur.x-monitor.x < x11PanelEdgeSlop ||
			(monitor.x+monitor.width)-cur.x <= x11PanelEdgeSlop {
			return x11SuppressEdgeWindow
		}
	}
	return 0
}

func shouldConsumeX11SuppressToggle(now, until time.Time, panelHidden bool) bool {
	return panelHidden && !until.IsZero() && now.Before(until)
}
