//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"errors"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	_ platform.TrayPanelSupport        = (*plat)(nil)
	_ platform.TrayPanel               = (*trayPanel)(nil)
	_ platform.TrayPanelWorkArea       = (*trayPanel)(nil)
	_ platform.TrayPanelAnchoredSizing = (*trayPanel)(nil)
	_ platform.TrayPanelAsyncResize    = (*trayPanel)(nil)
	_ platform.DeferredDestroy         = (*trayPanel)(nil)
)

type x11Tray struct {
	platform.Tray
	p                   *plat
	h                   *x11TrayHandler
	panel               *trayPanel
	lastAnchor          platform.TrayAnchor
	lastAnchorIn        x11AnchorInput
	hasLastAnchor       bool
	suppressToggleUntil time.Time
	closed              bool
}

func (t *x11Tray) Close() {
	if t.closed {
		return
	}
	t.closed = true
	relinkPanel(t, nil)
	t.Tray.Close()
}

func (t *x11Tray) livePanel() *trayPanel {
	if t == nil || t.panel == nil {
		return nil
	}
	if t.panel.owner != t {
		t.panel = nil
		return nil
	}
	return t.panel
}

func (t *x11Tray) setPanel(tp *trayPanel) {
	relinkPanel(t, tp)
}

func (t *x11Tray) clearSuppressToggle() {
	t.suppressToggleUntil = time.Time{}
}

func (t *x11Tray) armSuppressToggle(d time.Duration) {
	if d <= 0 {
		return
	}
	t.suppressToggleUntil = time.Now().Add(d)
}

func (t *x11Tray) shouldSuppressToggle(now time.Time) bool {
	if t.suppressToggleUntil.IsZero() {
		return false
	}
	until := t.suppressToggleUntil
	t.clearSuppressToggle()
	p := t.livePanel()
	hidden := p == nil || p.hidden
	return shouldConsumeX11SuppressToggle(now, until, hidden)
}

type x11TrayHandler struct {
	inner platform.TrayHandler
	tray  *x11Tray
}

func (h *x11TrayHandler) Activated() {
	if h.tray != nil && h.tray.shouldSuppressToggle(time.Now()) {
		return
	}
	h.inner.Activated()
}

func (h *x11TrayHandler) ActivatedAtPoint(x, y int32) {
	t := h.tray
	if t != nil {
		if t.shouldSuppressToggle(time.Now()) {
			return
		}
		if ah, ok := h.inner.(platform.TrayAnchorHandler); ok {
			t.lastAnchor, t.lastAnchorIn = x11ActivationAnchor(x, y, t.p.scale, t.p.queryRootPointer)
			t.hasLastAnchor = true
			ah.ActivatedAt(t.lastAnchor)
			return
		}
	}
	h.inner.Activated()
}

func (h *x11TrayHandler) MenuSelected(id string) {
	h.inner.MenuSelected(id)
}

func (h *x11TrayHandler) MenuOpening() {
	if h.tray != nil {
		h.tray.clearSuppressToggle()
	}
	if mo, ok := h.inner.(platform.TrayMenuOpeningHandler); ok {
		mo.MenuOpening()
	}
}

// NewTray wraps Services.NewTray so X11 panels can attach to the tray, track
// physical SNI activation points, and suppress blur/click reopen races.
func (p *plat) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	if h == nil {
		return nil, errors.New("x11: NewTray without a handler")
	}
	if p.isQuitting() {
		return nil, errors.New("x11: NewTray called when platform stopped")
	}
	xt := &x11Tray{p: p}
	wrapped := &x11TrayHandler{inner: h, tray: xt}
	xt.h = wrapped
	inner, err := p.Services.NewTray(spec, wrapped)
	if err != nil {
		return nil, err
	}
	xt.Tray = inner
	return xt, nil
}

type trayPanel struct {
	*window
	owner         *x11Tray
	relinkGen     uint64
	panelWidth    float32
	panelHeight   float32
	hasLastAnchor bool
	lastAnchor    x11AnchorInput
}

func (tp *trayPanel) isClosed() bool {
	return tp == nil || tp.window == nil || tp.window.closed
}

func clearTrayPanel(t *x11Tray) {
	if t == nil {
		return
	}
	t.panel = nil
	t.clearSuppressToggle()
}

func detachPanel(tp *trayPanel) {
	if tp == nil || tp.owner == nil {
		return
	}
	prev := tp.owner
	tp.owner = nil
	tp.relinkGen++
	if prev.panel == tp {
		prev.panel = nil
	}
	prev.clearSuppressToggle()
}

// relinkPanel is the sole mutator of trayPanel.owner and its tray.panel mirror
// cache. Passing target==nil detaches tp; passing tp==nil clears target and
// detaches target.panel only if target still owns it.
func relinkPanel(target *x11Tray, tp *trayPanel) {
	if target == nil {
		detachPanel(tp)
		return
	}
	if old := target.panel; old != nil && old != tp {
		if old.owner == target {
			detachPanel(old)
		}
		clearTrayPanel(target)
	}
	if tp == nil {
		clearTrayPanel(target)
		return
	}
	if tp.owner != nil && tp.owner != target {
		detachPanel(tp)
	}
	changed := tp.owner != target || target.panel != tp
	tp.owner = target
	target.panel = tp
	if changed {
		tp.relinkGen++
	}
	target.clearSuppressToggle()
}

type panelFocusLoss struct {
	panel    *trayPanel
	owner    *x11Tray
	suppress time.Duration
	gen      uint64
}

func (tp *trayPanel) prepareFocusLoss(suppress time.Duration) panelFocusLoss {
	if tp.isClosed() || tp.window.hidden || tp.owner == nil || tp.owner.closed || suppress <= 0 {
		return panelFocusLoss{}
	}
	return panelFocusLoss{
		panel:    tp,
		owner:    tp.owner,
		suppress: suppress,
		gen:      tp.relinkGen,
	}
}

func (loss panelFocusLoss) commit() {
	if loss.suppress <= 0 || loss.panel.isClosed() || !loss.panel.window.hidden || loss.panel.window.focused {
		return
	}
	if loss.owner == nil || loss.owner.closed || loss.panel.owner != loss.owner ||
		loss.panel.relinkGen != loss.gen || loss.owner.livePanel() != loss.panel {
		return
	}
	loss.owner.armSuppressToggle(loss.suppress)
}

// NewTrayPanel implements platform.TrayPanelSupport with an undecorated,
// fixed-size floating X11 utility window initially hidden off-screen.
func (p *plat) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	if h == nil {
		return nil, errors.New("x11: NewTrayPanel requires a handler")
	}
	if p.isQuitting() || p.dpy == 0 {
		return nil, errors.New("x11: NewTrayPanel called when platform stopped")
	}
	owner, ok := tr.(*x11Tray)
	if !ok || owner == nil || owner.closed || owner.p != p {
		return nil, errors.New("x11: NewTrayPanel requires an open x11 tray")
	}

	pwLogical, phLogical := normalizeTrayPanelSize(opts.Width, opts.Height)
	pw := physical(pwLogical, p.scale)
	ph := physical(phLogical, p.scale)
	w := &window{
		p:           p,
		h:           h,
		currentSize: x11Size{w: pw, h: ph},
		resizable:   false,
		hidden:      true,
		rateStale:   true,
		occlusion:   x11OcclusionState{composited: p.composited},
	}
	tp := &trayPanel{
		window:      w,
		panelWidth:  pwLogical,
		panelHeight: phLogical,
	}
	w.panel = tp

	attrs := xSetWindowAttributes{EventMask: windowEventMask, Cursor: p.cursor(platform.CursorDefault)}
	w.id = p.x.createWindow(p.dpy, p.root, 0, 0, pw, ph, 0, 0, classInputOut, 0, cwEventMask|cwCursor, &attrs)
	if w.id == 0 {
		return nil, errors.New("x11: XCreateWindow tray panel failed")
	}
	if p.xi != nil {
		p.xi.selectWindow(p.dpy, w.id, p.x.free)
	}

	protocols := p.atoms.wmDeleteWindow
	p.x.setWMProtocols(p.dpy, w.id, &protocols, 1)
	w.setClass()
	w.SetTitle("ambi tray panel")
	tp.applyPanelHints(0, 0, pw, ph)
	w.createIC()
	p.x.flush(p.dpy)
	p.windows[w.id] = w
	p.order = append(p.order, w)
	w.initAccessibility()
	relinkPanel(owner, tp)
	return tp, nil
}

func (tp *trayPanel) applyPanelHints(x, y int32, pw, ph uint32) {
	p := tp.p
	const motifDecorations = 1 << 1
	hints := [5]uint64{motifDecorations, 0, 0, 0, 0}
	p.x.changeProperty(p.dpy, tp.id, p.atoms.motifWMHints, p.atoms.motifWMHints,
		32, propModeReplace, (*byte)(unsafe.Pointer(&hints[0])), int32(len(hints)))

	wtype := [1]uint64{p.atoms.netWMWindowTypeUtility}
	p.x.changeProperty(p.dpy, tp.id, p.atoms.netWMWindowType, xaAtom,
		32, propModeReplace, (*byte)(unsafe.Pointer(&wtype[0])), 1)

	tp.setPanelStateAtoms()
	tp.setPanelSizeHints(x, y, pw, ph)
}

func (tp *trayPanel) setPanelStateAtoms() {
	p := tp.p
	states := [3]uint64{
		p.atoms.netWMStateSkipTaskbar,
		p.atoms.netWMStateSkipPager,
		p.atoms.netWMStateAbove,
	}
	p.x.changeProperty(p.dpy, tp.id, p.atoms.netWMState, xaAtom,
		32, propModeReplace, (*byte)(unsafe.Pointer(&states[0])), int32(len(states)))
}

func (tp *trayPanel) setPanelSizeHints(x, y int32, pw, ph uint32) {
	hints := xSizeHints{
		Flags:     usPosition | pPosition | pSize | pMinSize | pMaxSize,
		X:         x,
		Y:         y,
		Width:     int32(pw),
		Height:    int32(ph),
		MinWidth:  int32(pw),
		MinHeight: int32(ph),
		MaxWidth:  int32(pw),
		MaxHeight: int32(ph),
	}
	tp.p.x.setWMNormalHints(tp.p.dpy, tp.id, &hints)
}

func (tp *trayPanel) rememberAnchor(anchor *platform.TrayAnchor) {
	tp.lastAnchor = tp.resolveAnchor(anchor)
	tp.hasLastAnchor = true
}

// ShowAtTray implements platform.TrayPanel.
func (tp *trayPanel) ShowAtTray(anchor *platform.TrayAnchor) {
	if tp.closed {
		return
	}
	if tp.owner != nil {
		tp.owner.clearSuppressToggle()
	}
	tp.rememberAnchor(anchor)
	monitors := tp.p.trayMonitors()
	netWork := tp.p.trayNetWorkArea()
	rootW, rootH := tp.p.trayRootGeometry()
	x, y, pw, ph := computeX11PanelPlacement(tp.lastAnchor, platform.Size{W: tp.panelWidth, H: tp.panelHeight}, monitors, netWork, rootW, rootH, tp.p.scale)

	wasHidden := tp.hidden
	tp.currentSize = x11Size{w: pw, h: ph}
	tp.setPanelSizeHints(x, y, pw, ph)
	tp.setPanelStateAtoms()
	tp.p.x.moveResizeWindow(tp.p.dpy, tp.id, x, y, pw, ph)
	if wasHidden {
		tp.mapping.generation++
		tp.hidden = false
		tp.updateICFocus()
		tp.p.x.mapWindow(tp.p.dpy, tp.id)
	}
	tp.p.x.raiseWindow(tp.p.dpy, tp.id)
	// Some WMs reposition newly mapped windows; reassert the clamped target position.
	tp.p.x.moveWindow(tp.p.dpy, tp.id, x, y)
	if len(tp.p.windowManagerSupport()) > 0 {
		tp.sendWindowManagerMessage(tp.p.atoms.netActiveWindow, [5]int64{1})
	} else {
		tp.p.x.sync(tp.p.dpy, 0)
		tp.p.x.setInputFocus(tp.p.dpy, tp.id, revertToPointerRoot, 0)
	}
	tp.p.x.flush(tp.p.dpy)
	if tp.closed {
		return
	}
	tp.h.Resized(tp.logical(int32(pw)), tp.logical(int32(ph)), tp.p.scale)
	if wasHidden && !tp.closed {
		tp.syncAccessibilityFocus()
		tp.h.VisibilityChanged(true)
	}
	if !tp.closed {
		tp.RequestFrame()
	}
}

// HidePanel implements platform.TrayPanel.
func (tp *trayPanel) HidePanel() {
	if tp.closed || tp.hidden {
		return
	}
	var gen uint64
	tp.retireIMEForBoundary(func() {
		tp.hidden = true
		tp.mapping.generation++
		gen = tp.mapping.generation
		tp.clearAccessibilityAnnouncements()
		tp.frameRequested = false
		tp.contentLost = false
		tp.resizePending = false
	})
	if tp.hideTransitionAborted(gen) {
		return
	}
	tp.resetPointerButtons()
	if tp.p.xi != nil {
		tp.p.xi.endWindowGestures(tp.window)
	}
	if tp.hideTransitionAborted(gen) {
		return
	}
	tp.p.x.withdrawWindow(tp.p.dpy, tp.id, tp.p.x.defaultScreen(tp.p.dpy))
	tp.p.x.flush(tp.p.dpy)
	tp.syncAccessibilityFocus()
	tp.h.VisibilityChanged(false)
}

// SetContentSizeAt implements platform.TrayPanelAnchoredSizing.
func (tp *trayPanel) SetContentSizeAt(width, height float32, anchor *platform.TrayAnchor) {
	if tp.closed {
		return
	}
	tp.rememberAnchor(anchor)
	tp.SetContentSize(width, height)
}

// AsyncResizeReceipts implements platform.TrayPanelAsyncResize.
func (tp *trayPanel) AsyncResizeReceipts() bool { return true }

// SetContentSize implements platform.TrayPanel.
func (tp *trayPanel) SetContentSize(width, height float32) {
	if tp.closed {
		return
	}
	if !tp.hasLastAnchor {
		tp.rememberAnchor(nil)
	}
	pwLogical, phLogical := normalizeTrayPanelSize(width, height)
	tp.panelWidth, tp.panelHeight = pwLogical, phLogical

	monitors := tp.p.trayMonitors()
	netWork := tp.p.trayNetWorkArea()
	rootW, rootH := tp.p.trayRootGeometry()
	x, y, pw, ph := computeX11PanelPlacement(tp.lastAnchor, platform.Size{W: pwLogical, H: phLogical}, monitors, netWork, rootW, rootH, tp.p.scale)

	tp.currentSize = x11Size{w: pw, h: ph}
	tp.setPanelSizeHints(x, y, pw, ph)
	tp.p.x.moveResizeWindow(tp.p.dpy, tp.id, x, y, pw, ph)
	tp.p.x.flush(tp.p.dpy)
	if !tp.hidden && !tp.closed {
		tp.h.Resized(tp.logical(int32(pw)), tp.logical(int32(ph)), tp.p.scale)
		if !tp.closed {
			tp.RequestFrame()
		}
	}
}

// WorkAreaSize implements platform.TrayPanelWorkArea.
func (tp *trayPanel) WorkAreaSize(anchor *platform.TrayAnchor) (float32, float32, bool) {
	if tp.closed {
		return 0, 0, false
	}
	tp.rememberAnchor(anchor)
	rootW, rootH := tp.p.trayRootGeometry()
	work, _ := pickX11WorkArea(tp.p.trayMonitors(), tp.p.trayNetWorkArea(), rootW, rootH, tp.lastAnchor)
	if work.empty() {
		return 0, 0, false
	}
	scale := tp.p.scale
	if scale <= 0 {
		scale = 1
	}
	return float32(work.width) / scale, float32(work.height) / scale, true
}

func (tp *trayPanel) detachOwner() {
	relinkPanel(nil, tp)
}

func (tp *trayPanel) armOwnerSuppress(d time.Duration) {
	if tp.owner != nil && !tp.owner.closed {
		tp.owner.armSuppressToggle(d)
	}
}

func (tp *trayPanel) classifyDeactivateSuppress() time.Duration {
	if tp.owner == nil || tp.owner.closed {
		return 0
	}
	cur, hasCur := tp.p.queryRootPointer()
	in := tp.lastAnchor
	rootW, rootH := tp.p.trayRootGeometry()
	work, mon := pickX11WorkArea(tp.p.trayMonitors(), tp.p.trayNetWorkArea(), rootW, rootH, in)
	return classifyX11DeactivateSuppress(cur, hasCur, in.pt, in.hasPoint, work, mon)
}

func (tp *trayPanel) resolveAnchor(custom *platform.TrayAnchor) x11AnchorInput {
	scale := tp.p.scale
	if scale <= 0 {
		scale = 1
	}
	in := x11AnchorInput{gap: trayPanelAnchorGap, fallbackEdge: platform.TrayEdgeTop}
	if custom != nil {
		if tp.owner != nil && !tp.owner.closed && tp.owner.hasLastAnchor && *custom == tp.owner.lastAnchor {
			return tp.owner.lastAnchorIn
		}
		in.fallbackEdge = custom.FallbackEdge
		if custom.Gap > 0 {
			in.gap = custom.Gap
		}
		if custom.Rect.W > 0 && custom.Rect.H > 0 {
			in.hasRect = true
			in.rect = x11Rect{
				x:      roundPixel(custom.Rect.X * scale),
				y:      roundPixel(custom.Rect.Y * scale),
				width:  max(1, roundPixel(custom.Rect.W*scale)),
				height: max(1, roundPixel(custom.Rect.H*scale)),
			}
		}
		if custom.HasPoint {
			in.hasPoint = true
			in.pt = x11Point{x: roundPixel(custom.X * scale), y: roundPixel(custom.Y * scale)}
		}
	}
	if !in.hasPoint && !in.hasRect {
		in.pt, in.hasPoint = tp.p.queryRootPointer()
	}
	return in
}

func (p *plat) queryRootPointer() (x11Point, bool) {
	var rootRet, childRet uint64
	var rx, ry, wx, wy int32
	var mask uint32
	if p.x.queryPointer(p.dpy, p.root, &rootRet, &childRet, &rx, &ry, &wx, &wy, &mask) == 0 {
		return x11Point{}, false
	}
	return x11Point{x: rx, y: ry}, true
}

func (p *plat) trayRootGeometry() (w, h int32) {
	var rootRet uint64
	var x, y int32
	var pw, ph, border, depth uint32
	if p.x.getGeometry(p.dpy, p.root, &rootRet, &x, &y, &pw, &ph, &border, &depth) != 0 && pw > 0 && ph > 0 {
		return int32(pw), int32(ph)
	}
	return 1024, 768
}

func (p *plat) trayMonitors() []x11Rect {
	if p.rr == nil {
		return nil
	}
	if !p.crtcsValid {
		p.crtcs, p.crtcsValid = p.rr.crtcRates(p.dpy, p.root), true
	}
	return x11TrayMonitors(p.crtcs)
}

func (p *plat) trayNetWorkArea() *x11Rect {
	desktopIdx := uint64(0)
	if cur := p.property32(p.root, p.atoms.netCurrentDesktop, xaCardinal); len(cur) > 0 {
		desktopIdx = cur[0]
	}
	vals := p.property32(p.root, p.atoms.netWorkarea, xaCardinal)
	return parseX11NetWorkArea(vals, desktopIdx)
}
