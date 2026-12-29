package win32

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const (
	uiaWindowVisualNormal    int32 = 0
	uiaWindowVisualMaximized int32 = 1
	uiaWindowVisualMinimized int32 = 2

	uiaWindowInteractionReady          int32 = 2
	uiaWindowInteractionBlockedByModal int32 = 3
)

// uiaGridCoord keys sparse cell maps inside uiaTableState.
type uiaGridCoord struct {
	row int32
	col int32
}

// uiaTableState stores clamped logical dimensions and sparse cell/header
// indices for a table, treegrid, or grid node.
type uiaTableState struct {
	rowCount        int32
	colCount        int32
	cells           map[uiaGridCoord]*uiaNodeRecord
	colHeaders      []*uiaNodeRecord
	colHeadersByCol map[int32][]*uiaNodeRecord
}

// uiaGridItemState binds a cell, gridcell, or columnheader to its owning table
// coordinates.
type uiaGridItemState struct {
	table    *uiaNodeRecord
	row      int32
	col      int32
	isHeader bool
}

// uiaClip tracks the active scroller clip rectangle in content coordinates.
type uiaClip struct {
	rect   axplan.Rect
	active bool
}

// uiaWindowSyncState tracks the last synced IWindowProvider visual and
// interaction states while the bridge is Active, plus a single coalesced
// pending visual-state target queued on the UI thread.
type uiaWindowSyncState struct {
	synced           bool
	dirty            bool
	hasPendingVisual bool
	visual           int32
	interaction      int32
	pendingVisual    int32
}

func (s *uiaWindowSyncState) lockBaseline(visual, interaction int32) {
	s.synced = true
	s.dirty = false
	s.visual = visual
	s.interaction = interaction
}

func (s *uiaWindowSyncState) markDirtyIfChanged(visual, interaction int32) bool {
	if !s.synced || s.visual != visual || s.interaction != interaction {
		s.dirty = true
		return true
	}
	return false
}

func (s *uiaWindowSyncState) effectiveVisual(curVisual int32) int32 {
	if s.hasPendingVisual {
		return s.pendingVisual
	}
	return curVisual
}

func (s *uiaWindowSyncState) queueVisual(target int32) (needPost bool) {
	needPost = !s.hasPendingVisual
	s.hasPendingVisual = true
	s.pendingVisual = target
	return needPost
}

func (s *uiaWindowSyncState) takePendingVisual() (target int32, ok bool) {
	if !s.hasPendingVisual {
		return 0, false
	}
	target = s.pendingVisual
	s.hasPendingVisual = false
	return target, true
}

func uiaFiniteFloat64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func normalizeUIAScale(s float64) float64 {
	if s > 0 && uiaFiniteFloat64(s) {
		return s
	}
	return 1
}

func clampUIACount(n int) int32 {
	if n <= 0 {
		return 0
	}
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n)
}

func (r uiaRectF) contains(x, y float64) bool {
	return !r.empty() && uiaFiniteFloat64(x) && uiaFiniteFloat64(y) &&
		uiaFiniteFloat64(r.x+r.w) && uiaFiniteFloat64(r.y+r.h) &&
		x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

func uiaClientToScreenRect(cb uiaRectF, originX, originY int32, scale float64) (left, top, width, height float64, ok bool) {
	if cb.empty() {
		return 0, 0, 0, 0, false
	}
	s := normalizeUIAScale(scale)
	left = float64(originX) + cb.x*s
	top = float64(originY) + cb.y*s
	width = cb.w * s
	height = cb.h * s
	if !uiaFiniteFloat64(left) || !uiaFiniteFloat64(top) || !uiaFiniteFloat64(width) || !uiaFiniteFloat64(height) ||
		!uiaFiniteFloat64(left+width) || !uiaFiniteFloat64(top+height) || width <= 0 || height <= 0 {
		return 0, 0, 0, 0, false
	}
	return left, top, width, height, true
}

func uiaScreenToClientPoint(screenX, screenY float64, originX, originY int32, scale float64) (cx, cy float64, ok bool) {
	if !uiaFiniteFloat64(screenX) || !uiaFiniteFloat64(screenY) {
		return 0, 0, false
	}
	s := normalizeUIAScale(scale)
	cx = (screenX - float64(originX)) / s
	cy = (screenY - float64(originY)) / s
	if !uiaFiniteFloat64(cx) || !uiaFiniteFloat64(cy) {
		return 0, 0, false
	}
	return cx, cy, true
}

// uiaComputeNodeGeom clips src against any active ancestor Scroller clip using
// axplan geometry helpers, maps visible bounds back into client coordinates,
// and only narrows childClip when src.Scroller is true. Invisible Scrollers
// propagate active=true with an empty rect so nested child scrollers cannot
// resurrect visibility.
func uiaComputeNodeGeom(src *platform.AXNode, isRoot bool, clientRect uiaRectF, clip uiaClip, dx, dy float32) (clientBounds uiaRectF, offscreen bool, childClip uiaClip, childDX, childDY float32) {
	rawRect, rawOK := axplan.CleanRect(src.X, src.Y, src.W, src.H)
	if isRoot && !rawOK && !clientRect.empty() {
		rawRect, rawOK = axplan.CleanRect(float32(clientRect.x), float32(clientRect.y), float32(clientRect.w), float32(clientRect.h))
	}
	var visRect axplan.Rect
	visOK := false
	switch {
	case !rawOK:
		offscreen = true
	case clip.active:
		visRect, visOK = axplan.ClipRect(rawRect, clip.rect)
		if !visOK {
			offscreen = true
		}
	default:
		visRect, visOK = rawRect, true
	}
	if visOK {
		cb, cbOK := axplan.CleanRect(visRect.X+dx, visRect.Y+dy, visRect.W, visRect.H)
		if !cbOK {
			offscreen = true
		} else {
			clientBounds = uiaRectF{x: float64(cb.X), y: float64(cb.Y), w: float64(cb.W), h: float64(cb.H)}
			if !clientRect.empty() && clientBounds.intersect(clientRect).empty() {
				offscreen = true
			}
		}
	}
	if !src.Scroller {
		return clientBounds, offscreen, clip, dx, dy
	}
	if !rawOK {
		return clientBounds, offscreen, uiaClip{active: true}, dx, dy
	}
	childRect, childVis, nextDX, nextDY := axplan.EnterScroller(rawRect, src.ShiftX, src.ShiftY, clip.rect, clip.active, dx, dy)
	if !childVis {
		return clientBounds, offscreen, uiaClip{active: true}, nextDX, nextDY
	}
	return clientBounds, offscreen, uiaClip{rect: childRect, active: true}, nextDX, nextDY
}

func uiaPlanGridGetItem(tbl *uiaTableState, row, col int32) (*uiaNodeRecord, uint32) {
	if tbl == nil || row < 0 || col < 0 || row >= tbl.rowCount || col >= tbl.colCount {
		return nil, uiaEInvalidArg
	}
	rec := tbl.cells[uiaGridCoord{row: row, col: col}]
	if rec == nil || rec.retired {
		return nil, hrUIAElementNotAvailable
	}
	return rec, 0
}

func uiaWindowVisualState(minimized, maximized, fullScreen bool) int32 {
	if minimized {
		return uiaWindowVisualMinimized
	}
	if maximized || fullScreen {
		return uiaWindowVisualMaximized
	}
	return uiaWindowVisualNormal
}

func uiaWindowInteractionState(modalBlocked bool) int32 {
	if modalBlocked {
		return uiaWindowInteractionBlockedByModal
	}
	return uiaWindowInteractionReady
}

func uiaPlanWindowSetVisualState(target int32, isPanel, hidden, modalBlocked bool, curState int32, canMax, canMin bool) (noop bool, hr uint32) {
	if target < uiaWindowVisualNormal || target > uiaWindowVisualMinimized {
		return false, uiaEInvalidArg
	}
	if isPanel || hidden || modalBlocked {
		return false, uiaEInvalidOperation
	}
	if target == curState {
		return true, 0
	}
	if target == uiaWindowVisualMaximized && !canMax {
		return false, uiaEInvalidOperation
	}
	if target == uiaWindowVisualMinimized && !canMin {
		return false, uiaEInvalidOperation
	}
	return false, 0
}

func uiaPlanWindowClose(modalBlocked bool) uint32 {
	if modalBlocked {
		return uiaEInvalidOperation
	}
	return 0
}

func uiaPlanWindowWaitForInputIdle(ms int32, inFrame bool) (idle bool, hr uint32) {
	if ms < 0 {
		return false, uiaEInvalidArg
	}
	return !inFrame, 0
}

// uiaWebHostSnapshot is a read-only point-in-time snapshot of a live, visible
// WebView2 container HWND in window client physical pixels.
type uiaWebHostSnapshot struct {
	id         string
	container  uintptr
	boundsPx   rect
	holePx     rect
	holeRadius int32
	visible    bool
}

// uiaPointInRoundedRect reports whether physical pixel (px, py) lies inside
// half-open rect r with corner radius clamped like Win32 CreateRoundRectRgn.
func uiaPointInRoundedRect(r rect, radius, px, py int32) bool {
	if r.empty() || px < r.left || px >= r.right || py < r.top || py >= r.bottom {
		return false
	}
	rad := min(radius, r.width()/2, r.height()/2)
	if rad <= 0 {
		return true
	}
	var cx, cy int32
	switch {
	case px < r.left+rad && py < r.top+rad:
		cx, cy = r.left+rad, r.top+rad
	case px >= r.right-rad && py < r.top+rad:
		cx, cy = r.right-rad, r.top+rad
	case px < r.left+rad && py >= r.bottom-rad:
		cx, cy = r.left+rad, r.bottom-rad
	case px >= r.right-rad && py >= r.bottom-rad:
		cx, cy = r.right-rad, r.bottom-rad
	default:
		return true
	}
	dx := (float64(px) + 0.5) - float64(cx)
	dy := (float64(py) + 0.5) - float64(cy)
	rf := float64(rad)
	return dx*dx+dy*dy <= rf*rf
}

// uiaPointCoveredByWebHost reports whether client physical pixel (px, py) hits
// the opaque region of host (inside boundsPx and outside any rounded holePx).
func uiaPointCoveredByWebHost(host uiaWebHostSnapshot, px, py int32) bool {
	if !host.visible || host.boundsPx.empty() {
		return false
	}
	if px < host.boundsPx.left || px >= host.boundsPx.right || py < host.boundsPx.top || py >= host.boundsPx.bottom {
		return false
	}
	if !host.holePx.empty() && uiaPointInRoundedRect(host.holePx, host.holeRadius, px-host.boundsPx.left, py-host.boundsPx.top) {
		return false
	}
	return true
}

// uiaAnyWebHostCoversPoint walks hosts in reverse Z-order (topmost first) and
// reports whether any live host solidly covers client physical pixel (px, py).
func uiaAnyWebHostCoversPoint(hosts []uiaWebHostSnapshot, px, py int32) bool {
	for _, host := range slices.Backward(hosts) {
		if uiaPointCoveredByWebHost(host, px, py) {
			return true
		}
	}
	return false
}
