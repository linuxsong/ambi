//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"math"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	_ platform.TrayPanelSupport        = (*app)(nil)
	_ platform.TrayPanel               = (*trayPanel)(nil)
	_ platform.TrayPanelWorkArea       = (*trayPanel)(nil)
	_ platform.TrayPanelAnchoredSizing = (*trayPanel)(nil)
	_ platform.AppearanceWindow        = (*trayPanel)(nil)
	_ platform.VisibleArea             = (*trayPanel)(nil)
	_ platform.DeferredDestroy         = (*trayPanel)(nil)
	_ platform.OffThreadSurfaceOwner   = (*trayPanel)(nil)
)

const (
	styleBorderless         = uint64(0)
	styleNonactivatingPanel = uint64(1 << 7) // NSWindowStyleMaskNonactivatingPanel

	windowLevelStatus   = int64(25) // NSStatusWindowLevel
	windowAnimationNone = int64(2)  // NSWindowAnimationBehaviorNone

	panelCollectionCanJoinAllSpaces    = uint64(1 << 0)
	panelCollectionTransient           = uint64(1 << 3)
	panelCollectionIgnoresCycle        = uint64(1 << 6)
	panelCollectionFullScreenAuxiliary = uint64(1 << 8)
	panelCollectionBehavior            = panelCollectionCanJoinAllSpaces | panelCollectionTransient | panelCollectionIgnoresCycle | panelCollectionFullScreenAuxiliary

	defaultTrayPanelWidth  float32 = 320
	defaultTrayPanelHeight float32 = 420
	trayPanelAnchorGap     float32 = platform.DesktopTrayPanelGap
	trayPanelCornerRadius          = float64(10)
	trayButtonHitSlop              = float64(2)
)

// trayPanel implements platform.TrayPanel on top of AmbiPlatformPanel (NSPanel).
// Main thread only.
type trayPanel struct {
	*window
	owner         *tray
	panelWidth    float32
	panelHeight   float32
	hasLastAnchor bool
	lastAnchor    platform.TrayAnchor
}

func trayPanelMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("canBecomeKeyWindow"), Fn: func(objc.ID, objc.SEL) bool { return true }},
		{Cmd: sel("canBecomeMainWindow"), Fn: func(objc.ID, objc.SEL) bool { return false }},
		// Keep explicitly clamped tray placement instead of letting AppKit shift
		// the borderless panel across displays or Space transitions.
		{Cmd: sel("constrainFrameRect:toScreen:"), Fn: func(_ objc.ID, _ objc.SEL, frameRect nsRect, _ objc.ID) nsRect {
			return frameRect
		}},
	}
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

// NewTrayPanel implements platform.TrayPanelSupport.
func (a *app) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	assertMain("NewTrayPanel")
	if h == nil {
		return nil, errors.New("darwin: NewTrayPanel requires a handler")
	}
	if a.shuttingDown {
		return nil, errors.New("darwin: NewTrayPanel called during shutdown")
	}
	owner, ok := tr.(*tray)
	if !ok || owner == nil || owner.closed {
		return nil, errors.New("darwin: NewTrayPanel requires an open darwin tray")
	}
	pw, ph := normalizeTrayPanelSize(opts.Width, opts.Height)
	rect := nsRect{Size: nsSize{W: float64(pw), H: float64(ph)}}
	var nsWin objc.ID
	withPool(func() {
		nsWin = send(send(objc.ID(clsTrayPanel), "alloc"), "initWithContentRect:styleMask:backing:defer:",
			rect, styleBorderless|styleNonactivatingPanel, uint64(backingBuffered), false)
		if nsWin == 0 {
			return
		}
		send(nsWin, "setReleasedWhenClosed:", false)
		send(nsWin, "setTabbingMode:", int64(2)) // NSWindowTabbingModeDisallowed
		send(nsWin, "setFloatingPanel:", true)
		send(nsWin, "setBecomesKeyOnlyIfNeeded:", false)
		send(nsWin, "setHidesOnDeactivate:", false)
		send(nsWin, "setHasShadow:", true)
		send(nsWin, "setOpaque:", false)
		send(nsWin, "setBackgroundColor:", send(class("NSColor"), "clearColor"))
		send(nsWin, "setLevel:", windowLevelStatus)
		send(nsWin, "setCollectionBehavior:", panelCollectionBehavior)
		send(nsWin, "setMovable:", false)
		send(nsWin, "setMovableByWindowBackground:", false)
		send(nsWin, "setAnimationBehavior:", windowAnimationNone)
		setWindowAppearance(nsWin, opts.Appearance)
	})
	if nsWin == 0 {
		return nil, errors.New("darwin: NSPanel creation failed")
	}
	p := &trayPanel{
		owner:       owner,
		panelWidth:  pw,
		panelHeight: ph,
	}
	winOpts := platform.WindowOptions{
		Width:      pw,
		Height:     ph,
		Appearance: opts.Appearance,
		Hidden:     true,
	}
	w, err := initWindow(a, nsWin, rect, winOpts, nil, p, h)
	if err != nil {
		return nil, err
	}
	p.window = w
	owner.setPanel(p)
	return p, nil
}

func (p *trayPanel) rememberAnchor(anchor *platform.TrayAnchor) {
	if anchor != nil {
		p.lastAnchor = *anchor
		p.hasLastAnchor = true
		return
	}
	p.hasLastAnchor = false
}

func (p *trayPanel) resolvePanelAnchor(anchor *platform.TrayAnchor) platform.TrayAnchor {
	if anchor != nil {
		return *anchor
	}
	if p.hasLastAnchor {
		return p.lastAnchor
	}
	if p.owner != nil && !p.owner.closed {
		return p.owner.anchor()
	}
	return fallbackMouseAnchor()
}

// ShowAtTray implements platform.TrayPanel.
func (p *trayPanel) ShowAtTray(anchor *platform.TrayAnchor) {
	assertMain("TrayPanel.ShowAtTray")
	if p.closed {
		return
	}
	p.rememberAnchor(anchor)
	resolved := p.resolvePanelAnchor(anchor)
	withPool(func() {
		p.applyFrame(resolved)
		if p.owner != nil {
			p.owner.clearSuppressToggle()
		}
		wasHidden := p.hidden
		p.hidden = false
		send(p.nsWindow, "makeKeyAndOrderFront:", objc.ID(0))
		// Ordering the panel front can settle screen/menu-bar metrics after
		// a Space or display transition; re-anchor with live screens once visible.
		p.applyFrame(p.resolvePanelAnchor(anchor))
		width, height, scale := p.measure()
		p.width, p.height, p.scale = width, height, scale
		p.syncLayer(width, height, scale)
		if wasHidden && p.live() {
			p.h.VisibilityChanged(true)
		}
		p.RequestFrame()
	})
}

// HidePanel implements platform.TrayPanel.
func (p *trayPanel) HidePanel() {
	assertMain("TrayPanel.HidePanel")
	if p.closed || p.hidden {
		return
	}
	p.hidden = true
	p.frameRequested = false
	p.pauseFrames()
	if p.timer != 0 {
		send(p.timer, "invalidate")
		send(p.timer, "release")
		p.timer = 0
	}
	p.saveTitleBarMouseDown(0)
	p.endComposition()
	p.updateSecureInput(false)
	withPool(func() { send(p.nsWindow, "orderOut:", objc.ID(0)) })
	p.syncOcclusion()
	if p.live() {
		p.h.VisibilityChanged(false)
	}
}

// SetContentSize implements platform.TrayPanel.
func (p *trayPanel) SetContentSize(width, height float32) {
	assertMain("TrayPanel.SetContentSize")
	p.setContentSizeWithAnchor(width, height, nil)
}

// SetContentSizeAt implements platform.TrayPanelAnchoredSizing.
func (p *trayPanel) SetContentSizeAt(width, height float32, anchor *platform.TrayAnchor) {
	assertMain("TrayPanel.SetContentSizeAt")
	p.rememberAnchor(anchor)
	p.setContentSizeWithAnchor(width, height, anchor)
}

func (p *trayPanel) setContentSizeWithAnchor(width, height float32, anchor *platform.TrayAnchor) {
	if p.closed {
		return
	}
	pw, ph := normalizeTrayPanelSize(width, height)
	p.panelWidth, p.panelHeight = pw, ph
	resolved := p.resolvePanelAnchor(anchor)
	withPool(func() { p.applyFrame(resolved) })
}

// WorkAreaSize implements platform.TrayPanelWorkArea.
func (p *trayPanel) WorkAreaSize(anchor *platform.TrayAnchor) (width, height float32, ok bool) {
	assertMain("TrayPanel.WorkAreaSize")
	if p.closed {
		return 0, 0, false
	}
	p.rememberAnchor(anchor)
	resolved := p.resolvePanelAnchor(anchor)
	withPool(func() {
		screens, _ := queryAppKitScreens()
		if len(screens) == 0 {
			return
		}
		wa := pickTrayPanelWorkArea(resolved, screens)
		if wa.Empty() {
			return
		}
		width, height, ok = wa.W, wa.H, true
	})
	return width, height, ok
}

func (p *trayPanel) applyFrame(anchor platform.TrayAnchor) {
	screens, primaryH := queryAppKitScreens()
	if len(screens) == 0 {
		return
	}
	size := platform.Size{W: p.panelWidth, H: p.panelHeight}
	frame := computeTrayPanelFrame(anchor, size, screens, primaryH)
	msgSetFrame(p.nsWindow, sel("setFrame:display:"), frame, !p.hidden)
}

func (p *trayPanel) armSuppressToggle(event objc.ID) {
	if p.owner != nil && !p.owner.closed {
		p.owner.armSuppressToggle(event)
	}
}

func (p *trayPanel) detachOwner() {
	if p.owner != nil {
		o := p.owner
		p.owner = nil
		if o.panel == p {
			o.setPanel(nil)
		}
	}
}

// resignFromTrayButton reports whether the current deactivation is caused by
// clicking the owning NSStatusItem button, together with the trigger event.
func (p *trayPanel) resignFromTrayButton() (bool, objc.ID) {
	if p.owner == nil || p.owner.closed || p.owner.item == 0 {
		return false, 0
	}
	btn := send(p.owner.item, "button")
	if btn == 0 {
		return false, 0
	}
	btnWin := send(btn, "window")
	if btnWin == 0 {
		return false, 0
	}
	if ev := send(p.app.nsApp, "currentEvent"); ev != 0 {
		typ := send(ev, "type")
		if send(ev, "window") == btnWin &&
			(typ == eventTypeLeftMouseDown || typ == eventTypeLeftMouseUp) &&
			uint64(send(ev, "modifierFlags"))&flagControl == 0 {
			return true, ev
		}
	}
	loc := msgPoint(class("NSEvent"), sel("mouseLocation"))
	winFrame := msgRect(btnWin, sel("frame"))
	return pointInRectSlop(loc, winFrame, trayButtonHitSlop), 0
}

func pointInRectSlop(pt nsPoint, r nsRect, slop float64) bool {
	return pt.X >= r.Origin.X-slop && pt.X <= r.Origin.X+r.Size.W+slop &&
		pt.Y >= r.Origin.Y-slop && pt.Y <= r.Origin.Y+r.Size.H+slop
}

// --- Screen geometry & anchor conversion ---

type screenInfo struct {
	frame   platform.Rect
	visible platform.Rect
}

func queryAppKitScreens() ([]screenInfo, float64) {
	nsScreens := send(class("NSScreen"), "screens")
	count := int(send(nsScreens, "count"))
	if count == 0 {
		return nil, 0
	}
	first := send(nsScreens, "objectAtIndex:", uint64(0))
	primaryH := msgRect(first, sel("frame")).Size.H
	out := make([]screenInfo, 0, count)
	for i := 0; i < count; i++ {
		s := send(nsScreens, "objectAtIndex:", uint64(i))
		f := msgRect(s, sel("frame"))
		v := msgRect(s, sel("visibleFrame"))
		out = append(out, screenInfo{
			frame:   appKitRectToTopLeft(f, primaryH),
			visible: appKitRectToTopLeft(v, primaryH),
		})
	}
	return out, primaryH
}

// isValidMacStatusBarAnchor reports whether rect sits in the top menu bar band
// of one of the active displays, filtering out WindowServer's unplaced initial
// bottom-left NSStatusBarWindow rect at (0, 0).
func isValidMacStatusBarAnchor(rect platform.Rect, screens []screenInfo) bool {
	if rect.W <= 0 || rect.H <= 0 {
		return false
	}
	cx := rect.X + rect.W/2
	for _, s := range screens {
		if cx < s.frame.X || cx > s.frame.X+s.frame.W {
			continue
		}
		topBandBottom := max(s.visible.Y, s.frame.Y+64)
		if rect.Y >= s.frame.Y-4 && rect.Y+rect.H <= topBandBottom+4 {
			return true
		}
	}
	return false
}

func (t *tray) anchor() platform.TrayAnchor {
	anchor := fallbackMouseAnchor()
	if t.closed || t.item == 0 {
		return anchor
	}
	screens, primaryH := queryAppKitScreens()
	if len(screens) == 0 {
		return anchor
	}
	btn := send(t.item, "button")
	if btn == 0 {
		return anchor
	}
	win := send(btn, "window")
	if win == 0 {
		return anchor
	}
	winFrame := msgRect(win, sel("frame"))
	if winFrame.Origin.X == 0 && winFrame.Origin.Y == 0 {
		return anchor
	}
	inWin := msgConvRect(btn, sel("convertRect:toView:"), msgRect(btn, sel("bounds")), 0)
	inScreen := msgRectToRect(win, sel("convertRectToScreen:"), inWin)
	cand := appKitRectToTopLeft(inScreen, primaryH)
	if isValidMacStatusBarAnchor(cand, screens) {
		anchor.Rect = cand
	}
	return anchor
}

func fallbackMouseAnchor() platform.TrayAnchor {
	anchor := platform.TrayAnchor{
		Gap:          trayPanelAnchorGap,
		FallbackEdge: platform.TrayEdgeTop,
	}
	nsScreens := send(class("NSScreen"), "screens")
	if int(send(nsScreens, "count")) == 0 {
		return anchor
	}
	primaryH := msgRect(send(nsScreens, "objectAtIndex:", uint64(0)), sel("frame")).Size.H
	mx, my := appKitPointToTopLeft(msgPoint(class("NSEvent"), sel("mouseLocation")), primaryH)
	anchor.HasPoint = true
	anchor.X = mx
	anchor.Y = my
	return anchor
}

func rectContainsPoint(r platform.Rect, x, y float32) bool {
	return r.W > 0 && r.H > 0 && x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}

func rectIntersectionArea(a, b platform.Rect) float64 {
	x0 := math.Max(float64(a.X), float64(b.X))
	y0 := math.Max(float64(a.Y), float64(b.Y))
	x1 := math.Min(float64(a.X+a.W), float64(b.X+b.W))
	y1 := math.Min(float64(a.Y+a.H), float64(b.Y+b.H))
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	return (x1 - x0) * (y1 - y0)
}

func pointRectDistSq(x, y float32, r platform.Rect) float64 {
	cx := math.Min(math.Max(float64(x), float64(r.X)), float64(r.X+r.W))
	cy := math.Min(math.Max(float64(y), float64(r.Y)), float64(r.Y+r.H))
	dx, dy := float64(x)-cx, float64(y)-cy
	return dx*dx + dy*dy
}

func pickTrayPanelWorkArea(anchor platform.TrayAnchor, screens []screenInfo) platform.Rect {
	if len(screens) == 0 {
		return platform.Rect{}
	}
	if anchor.Rect.W > 0 && anchor.Rect.H > 0 {
		cx := anchor.Rect.X + anchor.Rect.W/2
		cy := anchor.Rect.Y + anchor.Rect.H/2
		for _, s := range screens {
			if rectContainsPoint(s.frame, cx, cy) {
				return s.visible
			}
		}
		bestArea := float64(0)
		bestIdx := -1
		for i, s := range screens {
			if area := rectIntersectionArea(anchor.Rect, s.frame); area > bestArea {
				bestArea = area
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			return screens[bestIdx].visible
		}
		bestDist := math.Inf(1)
		bestIdx = 0
		for i, s := range screens {
			if d := pointRectDistSq(cx, cy, s.frame); d < bestDist {
				bestDist = d
				bestIdx = i
			}
		}
		return screens[bestIdx].visible
	}
	if anchor.HasPoint {
		for _, s := range screens {
			if rectContainsPoint(s.frame, anchor.X, anchor.Y) {
				return s.visible
			}
		}
		bestDist := math.Inf(1)
		bestIdx := 0
		for i, s := range screens {
			if d := pointRectDistSq(anchor.X, anchor.Y, s.frame); d < bestDist {
				bestDist = d
				bestIdx = i
			}
		}
		return screens[bestIdx].visible
	}
	return screens[0].visible
}

func computeTrayPanelFrame(anchor platform.TrayAnchor, size platform.Size, screens []screenInfo, primaryHeight float64) nsRect {
	workArea := pickTrayPanelWorkArea(anchor, screens)
	rect := platform.ClampTrayPanelRect(anchor, size, workArea)
	return topLeftRectToAppKit(rect, primaryHeight)
}
