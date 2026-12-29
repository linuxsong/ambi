//go:build windows

package win32

import (
	"fmt"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	wsChild        = 0x40000000
	wsClipChildren = 0x02000000
	wsClipSiblings = 0x04000000
	swpShowWindow  = 0x0040
	swpHideWindow  = 0x0080
	rgnDiff        = 4
)

var (
	webContainerClass       = windows.StringToUTF16Ptr("Static")
	procCreateRectRgn       = gdi32.NewProc("CreateRectRgn")
	procCreateRoundRectRgn  = gdi32.NewProc("CreateRoundRectRgn")
	procCombineRgn          = gdi32.NewProc("CombineRgn")
	procSetWindowRgn        = user32.NewProc("SetWindowRgn")
	procBeginDeferWindowPos = user32.NewProc("BeginDeferWindowPos")
	procDeferWindowPos      = user32.NewProc("DeferWindowPos")
	procEndDeferWindowPos   = user32.NewProc("EndDeferWindowPos")
)

type webPlacement struct {
	container, bounds, hole rect
	radius                  int32
	visible                 bool
	interactive             bool
}

var _ platform.HostFrameSync = (*window)(nil)

func newWebContainer(p *plat, parent uintptr) (uintptr, error) {
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(webContainerClass)), 0,
		wsChild|wsClipChildren|wsClipSiblings, 0, 0, 0, 0, parent, 0, p.instance, 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("win32: create WebView2 container: %w", err)
	}
	return hwnd, nil
}

func (w *window) BeginHostFrame(specs []platform.HostSpec) func(bool) {
	if len(w.webHosts) == 0 {
		return nil
	}
	// Only snapshot pixels available before Render can be in this frame.
	var ready map[*webHost]*webSnapshot
	for _, s := range specs {
		if h := w.webHosts[s.ID]; h != nil && h.snapshot != nil && h.snapshot.ready &&
			h.snapshot.key == h.snapshotKey(s) {
			if ready == nil {
				ready = make(map[*webHost]*webSnapshot)
			}
			ready[h] = h.snapshot
		}
	}
	return func(presented bool) {
		if !presented || w.closed {
			return
		}
		for h, snapshot := range ready {
			snapshot.composited = h.snapshot == snapshot
		}
		// Preserve the latest Disabled/Focus state written by SyncHosts (e.g.
		// cross-window modal block/unblock) while this frame was in flight.
		merged := slices.Clone(specs)
		for i := range merged {
			if h := w.webHosts[merged[i].ID]; h != nil {
				merged[i].Disabled = h.spec.Disabled
				merged[i].Focus = h.spec.Focus
			}
		}
		w.layoutWebHosts(merged)
	}
}

func (h *webHost) isMountedForLayout() bool {
	return h.container != 0 && (h.session.hasMountedView() || h.session.isBrowserLost())
}

func (w *window) layoutWebHosts(specs []platform.HostSpec) {
	if len(w.webHosts) == 0 {
		w.webOrder = nil
		return
	}
	type placement struct {
		host *webHost
		spec platform.HostSpec
		next webPlacement
	}
	ordered := make([]placement, 0, len(w.webHosts))
	for _, s := range specs {
		h := w.webHosts[s.ID]
		cfg, _ := s.Config.(platform.WebViewConfig)
		if h == nil || !h.isMountedForLayout() || s.Kind != platform.HostWebView || cfg != h.cfg {
			continue
		}
		ordered = append(ordered, placement{h, s, h.preparePlacement(s)})
	}
	slices.SortStableFunc(ordered, func(a, b placement) int {
		switch {
		case a.spec.Order < b.spec.Order:
			return -1
		case a.spec.Order > b.spec.Order:
			return 1
		default:
			return 0
		}
	})
	unlistedHidden := false
	for _, h := range w.webHosts {
		if h.isMountedForLayout() && !slices.ContainsFunc(ordered, func(item placement) bool { return item.host == h }) {
			call(procShowWindow, h.container, swHide)
			h.applyPlacement(platform.HostSpec{}, webPlacement{})
			unlistedHidden = true
		}
	}
	// Update regions and bounds in this UI turn, then place HWNDs as a
	// batch. An unchanged paint-only frame skips SetWindowPos entirely.
	changed := len(w.webOrder) != len(ordered)
	for i, entry := range ordered {
		h, old := entry.host, entry.host.placement
		h.applyPlacement(entry.spec, entry.next)
		changed = changed || w.webOrder[i] != h.container ||
			old.container != h.placement.container || old.visible != h.placement.visible
	}
	if changed {
		w.webOrder = w.webOrder[:0]
	}
	if changed && len(ordered) != 0 {
		batch := call(procBeginDeferWindowPos, uintptr(len(ordered)))
		for _, entry := range ordered {
			h := entry.host
			w.webOrder = append(w.webOrder, h.container)
			if batch != 0 {
				r := h.placement.container
				batch = call(procDeferWindowPos, batch, h.container, 0, uintptr(r.left), uintptr(r.top),
					uintptr(max(0, r.width())), uintptr(max(0, r.height())), webWindowFlags(h.placement.visible))
			}
		}
		if batch == 0 || call(procEndDeferWindowPos, batch) == 0 {
			for _, entry := range ordered {
				h, r := entry.host, entry.host.placement.container
				call(procSetWindowPos, h.container, 0, uintptr(r.left), uintptr(r.top),
					uintptr(max(0, r.width())), uintptr(max(0, r.height())), webWindowFlags(h.placement.visible))
			}
		}
	}
	for _, entry := range ordered {
		entry.host.syncWebFocus()
		entry.host.refreshSnapshot(entry.spec)
	}
	if changed || unlistedHidden {
		w.notifyUIAWebHostsChanged()
	}
}

func webWindowFlags(visible bool) uintptr {
	if visible {
		return swpNoActivate | swpShowWindow
	}
	return swpNoActivate | swpHideWindow
}

func (h *webHost) preparePlacement(s platform.HostSpec) webPlacement {
	scale := h.w.scale()
	container, bounds := webViewPlacement(s.Rect, s.Clip, scale)
	next := webPlacement{container: container, bounds: bounds}
	next.visible = h.session.isReady() && !container.empty() && !bounds.empty() &&
		(s.Mode == platform.HostLive || s.Mode == platform.HostSnapshot)
	next.interactive = next.visible && s.Mode == platform.HostLive && !s.Disabled && s.Cutout.Empty()
	if !next.visible {
		return next
	}

	hole := s.Cutout
	if s.Mode == platform.HostSnapshot {
		hole = platform.Rect{}
		if snap := h.snapshot; snap != nil && snap.key == h.snapshotKey(s) && snap.composited {
			if snap.image.Pixels == nil || snap.key.crop == webCaptureRegion(s, scale, s.Clip).crop {
				next.visible = false
			} else {
				hole = snap.windowRegion(s)
			}
		}
	}
	if cut := intersectWebRects(hole, s.Clip); !cut.Empty() {
		next.hole = webViewBounds(cut, scale).relativeTo(container)
		if s.Mode == platform.HostLive {
			next.radius = int32(s.CutoutRadius*scale + 0.5)
			// If clipping truncates the requested shape, keep the rounded
			// region anchored to the full dialog rectangle.
			if next.radius > 0 {
				next.hole = webViewBounds(hole, scale).relativeTo(container)
			}
		}
	}
	return next
}

func (h *webHost) applyPlacement(s platform.HostSpec, next webPlacement) {
	old := h.placement
	h.applied = s
	h.placement = next
	if !next.bounds.empty() && next.bounds != old.bounds {
		// Windows x64 passes by-value RECT by address.
		if hr := h.controller.call(webPutBounds, uintptr(unsafe.Pointer(&next.bounds))); failed(hr) {
			h.placement.visible, h.placement.interactive = false, false
			h.placement.bounds = rect{} // retry on the next layout
		}
	}
	if next.hole != old.hole || next.radius != old.radius ||
		(!next.hole.empty() && next.container != old.container) {
		if !webSetHole(h.container, next.container, next.hole, next.radius) {
			if s.Mode == platform.HostSnapshot && !h.fullSnapshot && webSetHole(h.container, next.container, rect{}, 0) {
				h.fullSnapshot = true // capture the rest before hiding on a later frame
				h.placement.hole = rect{}
			} else {
				h.placement.visible, h.placement.interactive = false, false
				h.placement.hole = old.hole
			}
		}
	}
	if h.placement.visible != old.visible {
		var show uintptr
		if h.placement.visible {
			show = 1
		}
		h.controller.call(webPutVisible, show)
	}
	if h.placement.interactive != h.webEnabled {
		if !h.placement.interactive {
			h.returnWebFocus(0)
		}
		h.webEnabled = h.placement.interactive
		var enabled uintptr
		if h.webEnabled {
			enabled = 1
		}
		call(procEnableWindow, h.container, enabled)
	}
	if next.container.left != old.container.left || next.container.top != old.container.top {
		h.controller.call(webNotifyParentMoved)
	}
}

func webSetHole(hwnd uintptr, container, hole rect, radius int32) bool {
	if hole.empty() {
		return call(procSetWindowRgn, hwnd, 0, 1) != 0
	}
	region := call(procCreateRectRgn, 0, 0, uintptr(container.width()), uintptr(container.height()))
	if region == 0 {
		return false
	}
	left, top, right, bottom := uintptr(hole.left), uintptr(hole.top), uintptr(hole.right), uintptr(hole.bottom)
	var removed uintptr
	if radius > 0 {
		diameter := uintptr(min(radius*2, hole.width(), hole.height()))
		removed = call(procCreateRoundRectRgn, left, top, right, bottom, diameter, diameter)
	} else {
		removed = call(procCreateRectRgn, left, top, right, bottom)
	}
	defer call(procDeleteObject, removed)
	if removed == 0 || call(procCombineRgn, region, region, removed, rgnDiff) == 0 ||
		call(procSetWindowRgn, hwnd, region, 1) == 0 {
		call(procDeleteObject, region)
		return false
	}
	// Windows owns region after SetWindowRgn succeeds.
	return true
}
