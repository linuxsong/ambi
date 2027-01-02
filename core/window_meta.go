package core

import (
	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

// WindowState is the presentation state of a window.
type WindowState uint8

const (
	WindowStateNormal WindowState = iota
	WindowStateMaximized
	WindowStateFullScreen
	WindowStateMinimized
)

// String returns a human-readable name for s.
func (s WindowState) String() string {
	switch s {
	case WindowStateNormal:
		return "Normal"
	case WindowStateMaximized:
		return "Maximized"
	case WindowStateFullScreen:
		return "FullScreen"
	case WindowStateMinimized:
		return "Minimized"
	default:
		return "WindowState(unknown)"
	}
}

func normalizeWindowState(raw uint8) WindowState {
	if s := WindowState(raw); s <= WindowStateMinimized {
		return s
	}
	return WindowStateNormal
}

func normalizeInitialWindowState(raw uint8) WindowState {
	state := normalizeWindowState(raw)
	if state == WindowStateMinimized {
		return WindowStateNormal
	}
	return state
}

func isValidPositiveSize(width, height float32) bool {
	return width > 0 && isFinite(width) && height > 0 && isFinite(height)
}

type windowStateTuple struct {
	state            WindowState
	lastNonMinimized WindowState
	preFullScreen    WindowState
}

type headlessStateReq uint8

const (
	headlessReqMinimize headlessStateReq = iota
	headlessReqMaximize
	headlessReqUnmaximize
	headlessReqToggleMaximize
	headlessReqEnterFullScreen
	headlessReqExitFullScreen
	headlessReqRestore
)

type windowGeometryState struct {
	placement     string
	headlessReqs  []headlessStateReq
	normalSize    Size
	tuple         windowStateTuple
	flushQueued   bool
	notifyPending bool
}

// windowMeta holds per-window metadata, lifecycle callbacks, size constraints,
// and the last confirmed geometry snapshot. Headless windows derive their
// normal size from viewport and limits while open and freeze it once on close.
type windowMeta struct {
	title              string
	minSize            Size
	maxSize            Size
	lastReportedActive bool
	kind               WindowKind
	modality           WindowModality
	modalFlags         windowModalFlags
	parent             *Window
	onActiveChange     func(cx *Cx, active bool)
	onGeometryChange   func(cx *Cx)
	onCloseRequest     func(cx *Cx) bool
	onClosed           func()
	geometry           windowGeometryState
}

func nextWindowStateTuple(cur windowStateTuple, next WindowState) windowStateTuple {
	if cur.state == next {
		return cur
	}
	if next == WindowStateFullScreen && cur.lastNonMinimized != WindowStateFullScreen {
		cur.preFullScreen = cur.lastNonMinimized
	}
	cur.state = next
	if next != WindowStateMinimized {
		cur.lastNonMinimized = next
	}
	return cur
}

func stepHeadlessState(cur windowStateTuple, req headlessStateReq) windowStateTuple {
	switch req {
	case headlessReqMinimize:
		return nextWindowStateTuple(cur, WindowStateMinimized)
	case headlessReqMaximize:
		if cur.state == WindowStateNormal || cur.state == WindowStateFullScreen {
			return nextWindowStateTuple(cur, WindowStateMaximized)
		}
	case headlessReqUnmaximize:
		if cur.state == WindowStateMaximized {
			return nextWindowStateTuple(cur, WindowStateNormal)
		}
	case headlessReqToggleMaximize:
		if cur.state == WindowStateNormal {
			return nextWindowStateTuple(cur, WindowStateMaximized)
		}
		if cur.state == WindowStateMaximized {
			return nextWindowStateTuple(cur, WindowStateNormal)
		}
	case headlessReqEnterFullScreen:
		if cur.state == WindowStateNormal || cur.state == WindowStateMaximized {
			return nextWindowStateTuple(cur, WindowStateFullScreen)
		}
	case headlessReqExitFullScreen:
		if cur.state == WindowStateFullScreen {
			return nextWindowStateTuple(cur, cur.preFullScreen)
		}
	case headlessReqRestore:
		if cur.state == WindowStateMinimized {
			return nextWindowStateTuple(cur, cur.lastNonMinimized)
		}
	}
	return cur
}

func (w *Window) isGeometryTargetUnavailable() bool {
	return w == nil || w.closed || w.isRealHostUnavailable()
}

func (w *Window) derivedHeadlessNormalSize() Size {
	nw, nh := platform.ClampContentSize(
		w.pipeline.viewWidth, w.pipeline.viewHeight,
		w.meta.minSize.Width, w.meta.minSize.Height,
		w.meta.maxSize.Width, w.meta.maxSize.Height,
	)
	return Size{Width: nw, Height: nh}
}

func (w *Window) commitWindowStateTuple(next windowStateTuple) (notify bool) {
	cur := w.meta.geometry.tuple
	if next == cur {
		return false
	}
	w.meta.geometry.tuple = next
	if w.plat == nil && w.pipeline != nil &&
		cur.state != WindowStateNormal && next.state == WindowStateNormal {
		clamped := w.derivedHeadlessNormalSize()
		w.applyHeadlessViewportSize(clamped.Width, clamped.Height)
	}
	return cur.state != next.state ||
		cur.lastNonMinimized != next.lastNonMinimized
}

func (w *Window) syncNativeGeometry(sampleState bool) bool {
	pw, permit := w.acquireWindowOutbound()
	if permit != outboundNative || w.closed {
		return false
	}
	var hostState realWinState
	if w.host != nil {
		hostState = w.host.state
	}

	prev := w.meta.geometry
	nextTuple := prev.tuple
	nextNormalSize := prev.normalSize
	var nextPlacement string

	if gw, ok := pw.(platform.GeometryWindow); ok {
		if sampleState {
			nextTuple = nextWindowStateTuple(nextTuple, normalizeWindowState(uint8(gw.State())))
		}
		nw, nh := gw.NormalSize()
		if isValidPositiveSize(nw, nh) {
			nextNormalSize = Size{Width: nw, Height: nh}
		}
		nextPlacement = gw.Placement()
	} else {
		nextTuple = nextWindowStateTuple(nextTuple, WindowStateNormal)
		if w.pipeline != nil && isValidPositiveSize(w.pipeline.viewWidth, w.pipeline.viewHeight) {
			nextNormalSize = Size{Width: w.pipeline.viewWidth, Height: w.pipeline.viewHeight}
		}
	}

	if w.closed || (w.host != nil && w.host.state != hostState) {
		return false
	}

	tupleChanged := w.commitWindowStateTuple(nextTuple)
	normalChanged := w.meta.geometry.normalSize != nextNormalSize
	placementChanged := w.meta.geometry.placement != nextPlacement
	w.meta.geometry.normalSize = nextNormalSize
	w.meta.geometry.placement = nextPlacement
	return tupleChanged || normalChanged || placementChanged
}

func (w *Window) markGeometryChanged() {
	if w.isGeometryTargetUnavailable() || w.meta.onGeometryChange == nil {
		return
	}
	w.meta.geometry.notifyPending = true
	w.queueGeometryFlush()
}

func (w *Window) queueGeometryFlush() {
	geometry := &w.meta.geometry
	if geometry.flushQueued {
		return
	}
	geometry.flushQueued = true
	if !w.app.postExternalForWindow(w, w.flushGeometry, w.dropGeometryFlush) {
		w.dropGeometryFlush()
	}
}

func (w *Window) dropGeometryFlush() {
	geometry := &w.meta.geometry
	geometry.headlessReqs = nil
	geometry.flushQueued = false
	geometry.notifyPending = false
}

func (w *Window) commitQueuedGeometry() {
	geometry := &w.meta.geometry
	defer func() {
		geometry.flushQueued = false
	}()

	reqs := geometry.headlessReqs
	geometry.headlessReqs = nil
	// Only fold and commit queued requests while the target visibility is visible:
	// preserve restore during lifeDepth > 0 Activate reentrancy when a synchronous
	// wake runs Frame/Pump without re-hiding, and discard queued requests if hidden.
	// Existing notifyPending is preserved for hidden-state normalization callbacks.
	if len(reqs) == 0 || w.isHiddenTarget() {
		return
	}
	next := geometry.tuple
	for _, req := range reqs {
		next = stepHeadlessState(next, req)
	}
	if w.commitWindowStateTuple(next) && w.meta.onGeometryChange != nil {
		geometry.notifyPending = true
	}
}

func (w *Window) flushGeometry() {
	if w.isGeometryTargetUnavailable() {
		w.dropGeometryFlush()
		return
	}
	w.commitQueuedGeometry()
	// Capture and clear notifyPending before wake so a panicking wake cannot
	// leave a dangling notifyPending=true with no queued flush.
	notify := w.meta.geometry.notifyPending
	w.meta.geometry.notifyPending = false
	w.wakeIfNeedsNextFrame()
	if w.isGeometryTargetUnavailable() || !notify {
		return
	}
	w.notifyOnGeometryChange()
}

func (w *Window) notifyOnGeometryChange() {
	if w.isGeometryTargetUnavailable() || w.meta.onGeometryChange == nil {
		return
	}
	fn := w.meta.onGeometryChange
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	w.app.runHostCallbackScope(func() {
		fn(w.windowEventCx())
	})
}

func (w *Window) enqueueHeadlessStateReq(req headlessStateReq) {
	w.meta.geometry.headlessReqs = append(w.meta.geometry.headlessReqs, req)
	w.queueGeometryFlush()
}

func (w *Window) requestHeadlessState(req headlessStateReq) {
	if w.effectiveHidden() {
		return
	}
	w.enqueueHeadlessStateReq(req)
}

func (w *Window) normalizeHeadlessGeometryOnHide() bool {
	if w.plat != nil {
		return false
	}
	w.meta.geometry.headlessReqs = nil
	cur := w.meta.geometry.tuple
	switch {
	case cur.state == WindowStateFullScreen:
		return w.commitWindowStateTuple(nextWindowStateTuple(cur, WindowStateNormal))
	case cur.state == WindowStateMinimized && cur.lastNonMinimized == WindowStateFullScreen:
		next := cur
		next.lastNonMinimized = WindowStateNormal
		return w.commitWindowStateTuple(next)
	default:
		return false
	}
}

func (w *Window) freezeHeadlessGeometryOnClose() {
	if w == nil || !w.headless || w.plat != nil || w.pipeline == nil {
		return
	}
	w.meta.geometry.normalSize = w.derivedHeadlessNormalSize()
}

func (w *Window) geometryDTO() corebridge.WindowGeometryDTO {
	if w == nil {
		return corebridge.WindowGeometryDTO{}
	}
	g := &w.meta.geometry
	normalSize := g.normalSize
	if !w.closed && w.headless && w.plat == nil && w.pipeline != nil {
		normalSize = w.derivedHeadlessNormalSize()
	}
	return corebridge.WindowGeometryDTO{
		Placement:    g.placement,
		NormalWidth:  normalSize.Width,
		NormalHeight: normalSize.Height,
		State:        uint8(g.tuple.lastNonMinimized),
	}
}

// Title returns the window's title, or "" for a nil or closed window.
func (w *Window) Title() string {
	if w == nil || w.closed {
		return ""
	}
	return w.meta.title
}

func (w *Window) checkMetaWriteEntry(op string) bool {
	if w == nil {
		return false
	}
	w.app.checkUIThread(op)
	if w.closed || w.isRealHostUnavailable() {
		return false
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, op)
	return true
}

// SetTitle updates the window title on the UI thread.
func (w *Window) SetTitle(title string) {
	if !w.checkMetaWriteEntry("Window.SetTitle") {
		return
	}
	if w.meta.title == title {
		return
	}
	w.meta.title = title
	if w.plat != nil {
		w.plat.SetTitle(title)
	}
}

func (w *Window) livePipeline() *framePipeline {
	if w == nil || w.closed {
		return nil
	}
	return w.pipeline
}

// Size returns the window's current logical content size, or Size{} for a nil
// or closed window.
func (w *Window) Size() Size {
	p := w.livePipeline()
	if p == nil {
		return Size{}
	}
	return Size{Width: p.viewWidth, Height: p.viewHeight}
}

// Scale returns the window's current display scale factor, or 1 for a nil or
// closed window.
func (w *Window) Scale() float32 {
	p := w.livePipeline()
	if p == nil {
		return 1
	}
	return normalizeScale(p.viewScale)
}

// MinSize returns the normalized minimum logical content size, or Size{} for a
// nil or closed window.
func (w *Window) MinSize() Size {
	if w == nil || w.closed {
		return Size{}
	}
	return w.meta.minSize
}

// MaxSize returns the normalized maximum logical content size, or Size{} for a
// nil or closed window.
func (w *Window) MaxSize() Size {
	if w == nil || w.closed {
		return Size{}
	}
	return w.meta.maxSize
}

// State returns the window's last confirmed presentation state.
// State is UI-thread-only. For a nil window it returns WindowStateNormal;
// for a closed window it retains the last confirmed state before closing.
// Wayland backends never report WindowStateMinimized.
func (w *Window) State() WindowState {
	if w == nil {
		return WindowStateNormal
	}
	w.app.checkUIThread("Window.State")
	return w.meta.geometry.tuple.state
}

// SetMaximized asks the window system to maximize or unmaximize the window.
// The state may not have changed yet when this method returns.
// From WindowStateNormal, SetMaximized(true) requests maximization; from
// WindowStateFullScreen on Headless, macOS, and Win32 it exits full screen and
// enters maximization; from WindowStateMinimized on Headless it is a no-op
// (native backends arbitrate FixedSize, modality, and minimized transitions).
// SetMaximized and ToggleMaximize have distinct semantics and are not inverses.
func (w *Window) SetMaximized(maximized bool) {
	if !w.checkMetaWriteEntry("Window.SetMaximized") {
		return
	}
	pw, permit := w.admitWindowOutbound()
	switch permit {
	case outboundNative:
		if gw, ok := pw.(platform.GeometryWindow); ok {
			gw.SetMaximized(maximized)
		}
	case outboundHeadless:
		if maximized {
			w.requestHeadlessState(headlessReqMaximize)
		} else {
			w.requestHeadlessState(headlessReqUnmaximize)
		}
	case outboundDenied:
		return
	}
}

// SetFullScreen asks the window system to enter or exit full screen.
// The state may not have changed yet when this method returns.
// Platform constraints such as FixedSize and modality are arbitrated by the
// backend.
func (w *Window) SetFullScreen(fullScreen bool) {
	if !w.checkMetaWriteEntry("Window.SetFullScreen") {
		return
	}
	pw, permit := w.admitWindowOutbound()
	switch permit {
	case outboundNative:
		if gw, ok := pw.(platform.GeometryWindow); ok {
			gw.SetFullScreen(fullScreen)
		}
	case outboundHeadless:
		if fullScreen {
			w.requestHeadlessState(headlessReqEnterFullScreen)
		} else {
			w.requestHeadlessState(headlessReqExitFullScreen)
		}
	case outboundDenied:
		return
	}
}

// Minimize asks the window system to minimize the window.
// The state may not have changed yet when this method returns.
// Platform constraints such as FixedSize and modality are arbitrated by the
// backend.
func (w *Window) Minimize() {
	if !w.checkMetaWriteEntry("Window.Minimize") {
		return
	}
	pw, permit := w.admitWindowOutbound()
	switch permit {
	case outboundNative:
		pw.Minimize()
	case outboundHeadless:
		w.requestHeadlessState(headlessReqMinimize)
	case outboundDenied:
		return
	}
}

// ToggleMaximize asks the window system to toggle between WindowStateNormal
// and WindowStateMaximized. The state may not have changed yet when this method
// returns. On Headless it is a no-op while WindowStateFullScreen or
// WindowStateMinimized; this differs from SetMaximized(true) and does not
// constrain X11/Wayland window managers.
func (w *Window) ToggleMaximize() {
	if !w.checkMetaWriteEntry("Window.ToggleMaximize") {
		return
	}
	pw, permit := w.admitWindowOutbound()
	switch permit {
	case outboundNative:
		pw.ToggleMaximize()
	case outboundHeadless:
		w.requestHeadlessState(headlessReqToggleMaximize)
	case outboundDenied:
		return
	}
}

func (w *Window) applyHeadlessViewportSize(width, height float32) bool {
	p := w.pipeline
	if p == nil || !isValidPositiveSize(width, height) {
		return false
	}
	if p.viewWidth == width && p.viewHeight == height {
		return false
	}
	p.viewWidth = width
	p.viewHeight = height
	if root := p.tree.rootNode(); root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	p.tree.sem.dirty = true
	p.render.visualStale = true
	w.markCursorDirty()
	return true
}

// SetMinSize updates the minimum logical content size while preserving the
// current maximum size constraint.
func (w *Window) SetMinSize(minSize Size) {
	if !w.checkMetaWriteEntry("Window.SetMinSize") {
		return
	}
	w.applySizeLimits(minSize, w.meta.maxSize)
}

// SetMaxSize updates the maximum logical content size while preserving the
// current minimum size constraint.
func (w *Window) SetMaxSize(maxSize Size) {
	if !w.checkMetaWriteEntry("Window.SetMaxSize") {
		return
	}
	w.applySizeLimits(w.meta.minSize, maxSize)
}

// SetSizeLimits updates normalized min/max logical content size constraints.
// On headless windows in WindowStateNormal, the current viewport is clamped
// immediately; transitioning from a non-Normal state to WindowStateNormal also
// clamps an out-of-bounds viewport without caching a synthetic normal size
// (ADR-066 §4.8).
func (w *Window) SetSizeLimits(minSize, maxSize Size) {
	if !w.checkMetaWriteEntry("Window.SetSizeLimits") {
		return
	}
	w.applySizeLimits(minSize, maxSize)
}

func (w *Window) applySizeLimits(minSize, maxSize Size) {
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(minSize.Width, minSize.Height, maxSize.Width, maxSize.Height)
	nextMin := Size{Width: minW, Height: minH}
	nextMax := Size{Width: maxW, Height: maxH}
	oldMin := w.meta.minSize
	oldMax := w.meta.maxSize
	if oldMin == nextMin && oldMax == nextMax {
		return
	}
	w.meta.minSize = nextMin
	w.meta.maxSize = nextMax
	if w.plat != nil {
		if slw, ok := w.plat.(platform.SizeLimitsWindow); ok {
			slw.SetSizeLimits(minW, minH, maxW, maxH)
			if !w.isGeometryTargetUnavailable() && w.syncNativeGeometry(true) {
				w.markGeometryChanged()
			}
		}
		return
	}
	if w.pipeline == nil {
		return
	}
	vw, vh := w.pipeline.viewWidth, w.pipeline.viewHeight
	beforeW, beforeH := platform.ClampContentSize(vw, vh, oldMin.Width, oldMin.Height, oldMax.Width, oldMax.Height)
	viewportChanged := false
	if w.meta.geometry.tuple.state == WindowStateNormal {
		cw, ch := platform.ClampContentSize(vw, vh, minW, minH, maxW, maxH)
		viewportChanged = w.applyHeadlessViewportSize(cw, ch)
	}
	afterW, afterH := platform.ClampContentSize(vw, vh, minW, minH, maxW, maxH)
	if beforeW != afterW || beforeH != afterH || viewportChanged {
		w.markGeometryChanged()
	}
	w.wakeIfNeedsNextFrame()
}

// SetSize requests a new logical content size while in WindowStateNormal.
// Non-positive or non-finite dimensions are ignored as a whole.
func (w *Window) SetSize(size Size) {
	if !w.checkMetaWriteEntry("Window.SetSize") {
		return
	}
	if !isValidPositiveSize(size.Width, size.Height) {
		return
	}
	if w.meta.geometry.tuple.state != WindowStateNormal {
		return
	}
	cw, ch := platform.ClampContentSize(
		size.Width, size.Height,
		w.meta.minSize.Width, w.meta.minSize.Height,
		w.meta.maxSize.Width, w.meta.maxSize.Height,
	)
	if w.plat != nil {
		if gw, ok := w.plat.(platform.GeometryWindow); ok {
			gw.SetSize(cw, ch)
		}
		return
	}
	if w.applyHeadlessViewportSize(cw, ch) {
		w.markGeometryChanged()
		w.wakeIfNeedsNextFrame()
	}
}

func (w *Window) setHeadlessWindowState(state WindowState) {
	if !w.checkMetaWriteEntry("Window.SetWindowState") {
		return
	}
	if state > WindowStateMinimized || w.effectiveHidden() {
		return
	}
	if _, permit := w.admitWindowOutbound(); permit != outboundHeadless {
		return
	}
	w.meta.geometry.headlessReqs = nil
	next := nextWindowStateTuple(w.meta.geometry.tuple, state)
	if w.commitWindowStateTuple(next) {
		w.markGeometryChanged()
	}
	w.wakeIfNeedsNextFrame()
}
