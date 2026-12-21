//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"math"
	"slices"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var (
	_ platform.TitleBarDirectionWindow = (*window)(nil)
	_ platform.WindowDecorationWindow  = (*window)(nil)
)

type windowDecoration struct {
	height        float32
	placeControls bool
	windowMenu    bool
	rightToLeft   bool
	left, right   []platform.WindowControl

	maximized, fullscreen bool
	resizeEdge            linuxdesktop.ResizeEdge

	pressX, pressY int32 // root coordinates of the primary press
	primaryHeld    bool
	moveResize     bool // the WM may consume the corresponding release
}

// Order is the EWMH _NET_WM_MOVERESIZE direction number. Glyphs are from
// X11/cursorfont.h. GTK's gdk/x11/gdksurface-x11.c and Zed's
// crates/gpui_linux/src/linux/x11/window.rs use the same EWMH directions.
var resizeDirections = [...]struct {
	edge  linuxdesktop.ResizeEdge
	glyph uint32
}{
	{linuxdesktop.ResizeEdgeTopLeft, 134},    // top_left_corner
	{linuxdesktop.ResizeEdgeTop, 138},        // top_side
	{linuxdesktop.ResizeEdgeTopRight, 136},   // top_right_corner
	{linuxdesktop.ResizeEdgeRight, 96},       // right_side
	{linuxdesktop.ResizeEdgeBottomRight, 14}, // bottom_right_corner
	{linuxdesktop.ResizeEdgeBottom, 16},      // bottom_side
	{linuxdesktop.ResizeEdgeBottomLeft, 12},  // bottom_left_corner
	{linuxdesktop.ResizeEdgeLeft, 70},        // left_side
}

const (
	moveResizeMove        = 8
	moveResizeCancel      = 11
	moveResizeApplication = 1
	primaryXButton        = 1
)

func resizeDirection(edge linuxdesktop.ResizeEdge) int {
	for direction, d := range resizeDirections {
		if d.edge == edge {
			return direction
		}
	}
	return -1
}

func (w *window) initDecoration(options platform.WindowOptions) {
	if options.TitleBar != platform.TitleBarOverlay {
		return
	}
	supported := w.p.windowManagerSupport()
	if !slices.Contains(supported, w.p.atoms.netWMMoveResize) {
		return
	}
	height := float32(platform.LinuxTitleBarStandardHeight)
	if options.TitleBarCustomHeight > 0 {
		height = max(height, options.TitleBarCustomHeight)
	} else if options.TitleBarHeight == platform.TitleBarHeightTall {
		height = platform.LinuxTitleBarTallHeight
	}
	w.decoration = &windowDecoration{
		height: height, placeControls: options.PlaceWindowControls,
		windowMenu: slices.Contains(supported, w.p.atoms.gtkWindowMenu),
	}
	w.updateDecorationControls()

	// Like gdk/x11/gdksurface-x11.c, disable server decorations before mapping.
	// The five format-32 items are passed to Xlib as C longs.
	const motifDecorations = 1 << 1
	hints := [5]uint64{motifDecorations}
	p := w.p
	p.x.changeProperty(p.dpy, w.id, p.atoms.motifWMHints, p.atoms.motifWMHints,
		32, propModeReplace, (*byte)(unsafe.Pointer(&hints[0])), int32(len(hints)))
}

// windowManagerSupport validates the EWMH supporting window before using
// _NET_SUPPORTED. A stale root property can survive the window manager.
func (p *plat) windowManagerSupport() []uint64 {
	check := p.property32(p.root, p.atoms.netWMSupport, xaWindow)
	if len(check) != 1 || check[0] == 0 || !p.hasRootChild(check[0]) {
		return nil
	}
	self := p.property32(check[0], p.atoms.netWMSupport, xaWindow)
	if len(self) != 1 || self[0] != check[0] {
		return nil
	}
	return p.property32(p.root, p.atoms.netSupported, xaAtom)
}

func (p *plat) hasRootChild(w uint64) bool {
	var root, parent uint64
	var children *uint64
	var count uint32
	p.x.queryTree(p.dpy, p.root, &root, &parent, &children, &count)
	if children == nil {
		return false
	}
	defer p.x.free(unsafe.Pointer(children))
	return slices.Contains(unsafe.Slice(children, count), w)
}

// property32 reads the small arrays of XIDs used by EWMH. The format and
// type both matter: a malformed property cannot advertise WM support.
func (p *plat) property32(w, prop, expectedType uint64) []uint64 {
	var actualType, count, after uint64
	var format int32
	var data *byte
	status := p.x.getWindowProperty(p.dpy, w, prop, 0, 4096, 0, expectedType, &actualType, &format, &count, &after, &data)
	if data != nil {
		defer p.x.free(unsafe.Pointer(data))
	}
	if status != 0 || actualType != expectedType || format != 32 || after != 0 || count == 0 || data == nil {
		return nil
	}
	return slices.Clone(unsafe.Slice((*uint64)(unsafe.Pointer(data)), count))
}

func (w *window) updateDecorationControls() {
	d := w.decoration
	left, right := w.p.titleBarSettings.Controls(w.resizable && !d.fullscreen, d.rightToLeft)
	d.left = linuxdesktop.FilterControlsForWindow(left, w.kind, w.modality)
	d.right = linuxdesktop.FilterControlsForWindow(right, w.kind, w.modality)
}

func (w *window) SetTitleBarDirection(rightToLeft bool) {
	if d := w.decoration; d != nil && d.rightToLeft != rightToLeft {
		d.rightToLeft = rightToLeft
		w.updateDecorationControls()
	}
}

func (w *window) TitleBarArea() platform.TitleBarArea {
	d := w.decoration
	if d == nil {
		return platform.TitleBarArea{}
	}
	area := platform.TitleBarArea{Height: d.height}
	if !d.placeControls {
		width := platform.WindowControlStyleGNOME.ButtonWidth()
		area.LeftInset = float32(len(d.left)) * width
		area.RightInset = float32(len(d.right)) * width
	}
	return area
}

func (w *window) DrawnControls() (left, right []platform.WindowControl, style platform.WindowControlStyle) {
	if d := w.decoration; d != nil {
		return d.left, d.right, platform.WindowControlStyleGNOME
	}
	return nil, nil, platform.WindowControlStyleWindows11
}

func (*window) NativeControlBounds() (platform.Rect, platform.Rect) {
	return platform.Rect{}, platform.Rect{}
}

func (*window) PlaceControls(platform.Rect, platform.Rect) {}

func (p *plat) supportsNetWMStateAtoms(required ...uint64) bool {
	if p.root == 0 || p.x == nil || p.x.queryTree == nil || p.atoms.netWMSupport == 0 || p.atoms.netWMState == 0 {
		return false
	}
	for _, atom := range required {
		if atom == 0 {
			return false
		}
	}
	supported := p.windowManagerSupport()
	if !slices.Contains(supported, p.atoms.netWMState) {
		return false
	}
	for _, atom := range required {
		if !slices.Contains(supported, atom) {
			return false
		}
	}
	return true
}

func (p *plat) supportsEWMHState() bool {
	return p.supportsNetWMStateAtoms()
}

func (p *plat) supportsMaximized() bool {
	return p.supportsNetWMStateAtoms(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
}

func (p *plat) supportsFullscreen() bool {
	return p.supportsNetWMStateAtoms(p.atoms.netFullscreen)
}

func (w *window) Maximized() bool {
	return w.State() == platform.WindowStateMaximized
}

func (w *window) WindowDecoration() platform.WindowDecoration {
	d := w.decoration
	return platform.WindowDecoration{Border: d != nil && !d.maximized && !d.fullscreen}
}

func (w *window) refreshWMState() {
	wasOccluded := w.Occluded()
	w.refreshWMStateSync(true)
	w.noteOcclusionTransition(wasOccluded)
}

// MapNotify reports the aggregate transition after both property reads.
func (w *window) refreshWMStateForMap() {
	w.refreshWMStateSync(false)
}

func (w *window) refreshWMStateSync(capturePlacement bool) {
	p := w.p
	if w.panel != nil {
		state := p.property32(w.id, p.atoms.netWMState, xaAtom)
		w.occlusion.wmHidden = slices.Contains(state, p.atoms.netWMStateHidden)
		return
	}
	if w.hidden || w.mapping.phase == x11MapMapping || w.mapping.phase == x11MapWithdrawing {
		return
	}
	state := p.property32(w.id, p.atoms.netWMState, xaAtom)
	w.observed.wmHidden = slices.Contains(state, p.atoms.netWMStateHidden)
	w.occlusion.wmHidden = w.observed.wmHidden

	canMax := p.supportsMaximized()
	canFS := p.supportsFullscreen()
	w.observed.wmMaximized = canMax && slices.Contains(state, p.atoms.netMaximizedVert) && slices.Contains(state, p.atoms.netMaximizedHorz)
	w.observed.wmFullscreen = canFS && slices.Contains(state, p.atoms.netFullscreen)
	if (w.intent.maxDir > 0 && w.observed.wmMaximized) || (w.intent.maxDir < 0 && !w.observed.wmMaximized) {
		w.intent.maxDir = 0
		w.intent.maxDeadline = time.Time{}
	}
	if w.observed.wmFullscreen && w.intent.fsDir >= 0 {
		w.intent.fsDir = 0
		w.intent.fsRelaxed = false
		w.intent.fsDeadline = time.Time{}
	} else if !w.observed.wmFullscreen && w.intent.fsDir < 0 {
		w.intent.fsDir = 0
		w.intent.fsRelaxed = false
		w.intent.fsDeadline = time.Time{}
	}
	w.syncDerivedState(capturePlacement)
}

func (w *window) refreshICCCMState(fromPropertyEvent, deleted bool) {
	wasOccluded := w.Occluded()
	w.refreshICCCMStateSync(fromPropertyEvent, deleted, true)
	w.noteOcclusionTransition(wasOccluded)
}

func (w *window) refreshICCCMStateForMap() {
	w.refreshICCCMStateSync(false, false, false)
}

func (w *window) refreshICCCMStateSync(fromPropertyEvent, deleted, capturePlacement bool) {
	p := w.p
	var state []uint64
	if !deleted {
		state = p.property32(w.id, p.atoms.wmState, p.atoms.wmState)
	}
	iconic := len(state) >= 1 && state[0] == icccmIconicState
	w.occlusion.iconic = iconic
	if w.panel != nil {
		return
	}
	if fromPropertyEvent {
		if deleted || len(state) == 0 || state[0] == 0 {
			w.mapping.wmManaged = false
			if w.mapping.phase == x11MapWithdrawing {
				w.completeWithdraw()
				return
			}
		} else if !w.hidden && w.mapping.phase != x11MapWithdrawing && (state[0] == 1 || state[0] == icccmIconicState) {
			w.mapping.wmManaged = true
		}
	}
	if w.hidden || w.mapping.phase == x11MapMapping || w.mapping.phase == x11MapWithdrawing {
		return
	}
	w.observed.icccmIconic = iconic
	w.syncDerivedState(capturePlacement)
}

func (w *window) maybeFlushPendingMappingState() {
	if w.panel != nil || w.closed || w.hidden || !w.isMapped() || !w.mapping.wmManaged {
		return
	}
	if w.mapping.pendingState == platform.WindowStateNormal && w.mapping.pendingMax == 0 && w.mapping.pendingFS == 0 {
		return
	}
	target := w.mapping.pendingState
	pMax := w.mapping.pendingMax
	pFS := w.mapping.pendingFS
	w.mapping.pendingState = platform.WindowStateNormal
	w.mapping.pendingMax = 0
	w.mapping.pendingFS = 0
	if pMax > 0 || (pMax == 0 && target == platform.WindowStateMaximized && !w.observed.wmMaximized && w.p.supportsMaximized()) {
		w.refreshPlacement(false)
		w.SetMaximized(true)
	} else if pMax < 0 && w.observed.wmMaximized {
		w.SetMaximized(false)
	}
	if pFS > 0 || (pFS == 0 && target == platform.WindowStateFullScreen && !w.observed.wmFullscreen && w.p.supportsFullscreen()) {
		w.refreshPlacement(false)
		w.SetFullScreen(true)
	} else if pFS < 0 && w.observed.wmFullscreen {
		w.SetFullScreen(false)
	}
}

func (w *window) syncDerivedState(capturePlacement bool) {
	if w.panel != nil {
		return
	}
	next := platform.WindowStateNormal
	switch {
	case w.observed.wmHidden || w.observed.icccmIconic:
		next = platform.WindowStateMinimized
	case w.observed.wmFullscreen:
		next = platform.WindowStateFullScreen
	case w.observed.wmMaximized:
		next = platform.WindowStateMaximized
	}
	if next != platform.WindowStateNormal {
		w.pendingResize = x11PendingResize{}
		w.normalCandidate = x11NormalCandidate{}
	}
	prevState := w.state
	stateChanged := next != prevState
	if stateChanged {
		w.state = next
	}
	if capturePlacement {
		w.reconcileHints()
		if w.state == platform.WindowStateNormal && !w.stateTransitionActive() &&
			(prevState != platform.WindowStateNormal || w.placement.saved == "") {
			w.refreshPlacement(false)
		}
	}
	if d := w.decoration; d != nil {
		if d.maximized != w.observed.wmMaximized || d.fullscreen != w.observed.wmFullscreen {
			d.maximized = w.observed.wmMaximized
			if d.fullscreen != w.observed.wmFullscreen {
				d.fullscreen = w.observed.wmFullscreen
				w.updateDecorationControls()
			}
			if d.maximized || d.fullscreen {
				w.setResizeCursor(0)
			}
			w.h.TitleBarChanged()
		}
	}
	if stateChanged {
		w.h.StateChanged()
	}
}

func (w *window) BeginMove() {
	d := w.decoration
	if d == nil || w.closed || w.hidden || w.modalBlocked || !d.primaryHeld || d.moveResize || d.fullscreen {
		return
	}
	w.beginMoveResize(moveResizeMove)
}

func (w *window) beginMoveResize(direction int) {
	d, p := w.decoration, w.p
	d.moveResize = true
	// Clear the handed-off primary button bit and release the client pointer
	// grab before transferring control to the WM, which swallows the release.
	d.primaryHeld = false
	w.buttons &^= platform.PointerButtonsPrimary
	p.x.ungrabPointer(p.dpy, 0)
	w.sendWindowManagerMessage(p.atoms.netWMMoveResize, [5]int64{
		int64(d.pressX), int64(d.pressY), int64(direction), primaryXButton, moveResizeApplication,
	})
}

func (w *window) TitleBarGesture(gesture platform.TitleBarGesture, x, y float32) {
	if w.decoration == nil || w.closed || w.hidden || w.modalBlocked || !w.isMapped() {
		return
	}
	switch w.p.titleBarSettings.Action(gesture) {
	case linuxdesktop.TitleBarActionToggleMaximize:
		w.ToggleMaximize()
	case linuxdesktop.TitleBarActionMinimize:
		w.Minimize()
	case linuxdesktop.TitleBarActionLower:
		p := w.p
		p.x.lowerWindow(p.dpy, w.id) // GTK's gdk_x11_surface_lower
		p.x.flush(p.dpy)
	case linuxdesktop.TitleBarActionMenu:
		w.showWindowMenu(x, y)
	}
}

func (w *window) showWindowMenu(x, y float32) {
	if !w.decoration.windowMenu {
		return
	}
	p := w.p
	scale := float64(p.scale)
	px, py := int32(math.Round(float64(x)*scale)), int32(math.Round(float64(y)*scale))
	var rootX, rootY int32
	var child uint64
	if p.x.translateCoordinates(p.dpy, w.id, p.root, px, py, &rootX, &rootY, &child) == 0 {
		return
	}
	var device int32
	if p.xi != nil && p.xi.api != nil && p.xi.api.getClientPointer != nil {
		p.xi.api.getClientPointer(p.dpy, w.id, &device)
	}
	// GTK sends the XI2 device ID and physical root coordinates. Use the
	// client's master pointer when available. Mutter and KWin consume
	// only the root coordinates.
	w.resetPointerButtons()
	p.x.ungrabPointer(p.dpy, 0)
	w.sendWindowManagerMessage(p.atoms.gtkWindowMenu, [5]int64{int64(device), int64(rootX), int64(rootY)})
}

func (w *window) resizeEdgeAt(x, y float32) linuxdesktop.ResizeEdge {
	d := w.decoration
	if d == nil || w.modalBlocked || !w.resizable || d.maximized || d.fullscreen {
		return 0
	}
	edge := linuxdesktop.ResizeEdgeAt(x, y, w.logical(int32(w.currentSize.w)), w.logical(int32(w.currentSize.h)))
	if edge != 0 {
		region := w.h.WindowRegionAt(x, y)
		if region != platform.WindowRegionClient && region != platform.WindowRegionMove {
			return 0
		}
	}
	return edge
}

func (w *window) decorationButton(event *xButtonEvent, x, y float32) bool {
	if event.Button != primaryXButton {
		return false
	}
	d := w.decoration
	if event.Type == evButtonPress && w.modalBlocked {
		d.primaryHeld = false
		return false
	}
	d.primaryHeld = event.Type == evButtonPress
	if !d.primaryHeld {
		if d.moveResize {
			// A release received here raced the WM's grab. Cancel instead
			// of leaving an operation waiting for a release it missed.
			d.moveResize = false
			w.sendWindowManagerMessage(w.p.atoms.netWMMoveResize, [5]int64{
				0, 0, moveResizeCancel, 0, moveResizeApplication,
			})
			return true
		}
		return false
	}
	d.moveResize = false
	d.pressX, d.pressY = event.XRoot, event.YRoot
	if edge := w.resizeEdgeAt(x, y); edge != 0 {
		w.clicks.reset()
		w.beginMoveResize(resizeDirection(edge))
		return true
	}
	return false
}

func (w *window) pointerMove(x, y int32, state uint32, at time.Time) {
	lx, ly := w.logical(x), w.logical(y)
	if w.decoration != nil {
		w.setResizeCursor(w.resizeEdgeAt(lx, ly))
	}
	// As on Wayland, motion over the resize strip still updates content hover.
	w.h.Pointer(platform.PointerEvent{
		Phase:   platform.PointerMove,
		Type:    platform.PointerMouse,
		Primary: true,
		X:       lx,
		Y:       ly,
		Buttons: w.buttons,
		Mods:    modifiersFromState(state),
		Time:    at,
	})
}

func (w *window) setResizeCursor(edge linuxdesktop.ResizeEdge) {
	d := w.decoration
	if d == nil || edge == d.resizeEdge {
		return
	}
	d.resizeEdge = edge
	p := w.p
	if edge == 0 {
		w.defineCursor(p.cursor(w.cursor))
		return
	}
	direction := resizeDirection(edge)
	cursor := &p.resizeCursors[direction]
	if *cursor == 0 {
		*cursor = p.x.createFontCursor(p.dpy, resizeDirections[direction].glyph)
	}
	w.defineCursor(*cursor)
}

func (w *window) defineCursor(cursor uint64) {
	p := w.p
	p.x.defineCursor(p.dpy, w.id, cursor)
	p.x.flush(p.dpy)
}
