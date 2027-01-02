package core

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

const (
	defaultHeadlessWidth              float32 = 640
	defaultHeadlessHeight             float32 = 480
	maxHeadlessSettleFrames                   = 64
	defaultHeadlessSettleAsyncTimeout         = 5 * time.Second
)

var (
	nextWindowID                    atomic.Uint64
	errHeadlessClosed               = errors.New("core: headless window is closed")
	errHeadlessSettleTimeout        = errors.New("core: Settle timed out waiting for async work")
	errHeadlessSettleDrainExceeded  = errors.New("core: Settle exceeded maximum drain iterations")
	errVerifyIncrementalPendingWork = errors.New("core: incremental verification requires a settled frame with no pending work")
)

// Window owns a retained node tree, four-stage frame pipeline, and exported scene.
type Window struct {
	id                    uint64
	app                   *App
	plat                  platform.Window
	host                  *realWindowHost
	pipeline              *framePipeline
	offscreenRaster       corebridge.OffscreenRasterizer
	active                bool
	hidden                bool
	closed                bool
	headless              bool
	hideGen               uint64
	deactivateGen         uint64
	onNeedsFrame          atomic.Pointer[func()]
	input                 inputRouter
	cursor                windowCursorState
	meta                  windowMeta
	env                   *windowEnvValues
	pendingInsets         *WindowInsets
	focus                 focusState
	timers                timerQueue
	async                 windowAsyncState
	share                 *windowShareState
	closeSelf             func()
	errLedger             errorLedger
	mountedActions        map[string]windowAction
	announcements         []Announcement
	scroll                scrollWindowState
	ime                   windowIMEState
	textSel               readOnlyTextSelectionState
	lastSemRev            uint64
	lastCommitSeq         uint64
	lastNotifiedCommitSeq uint64
}

func (w *Window) pendingAsyncTaskCount() int {
	if w == nil {
		return 0
	}
	n := int(w.async.pending.Load())
	if w.app != nil {
		n += int(w.app.clipboard.pendingReads.Load()) + len(w.app.clipboard.activeImages)
		if s := w.app.sysOps.Load(); s != nil {
			n += int(s.pendingOps.Load())
		}
	}
	return n
}

func (w *Window) isBusyForAgent() bool {
	if w == nil || w.closed {
		return false
	}
	if w.isWindowOwnBusyForSideEffects() {
		return true
	}
	if w.host != nil && (w.host.surfaceOpDepth > 0 || w.host.state != realWinOpen) {
		return true
	}
	return w.app != nil && w.app.isEngineOrPhaseBusyForAgent()
}

func (w *Window) isQuiescentForAgent() bool {
	if w == nil || w.closed {
		return false
	}
	p := w.pipeline
	if p == nil || w.isBusyForAgent() {
		return false
	}
	if w.app != nil {
		if !w.app.canAcceptWindow() ||
			w.app.hasPendingPostWork() ||
			w.app.hasPendingExternalPostsIgnoringCurrent() ||
			len(w.app.pendingImageUpdates) > 0 {
			return false
		}
	}
	if p.hasPendingLifecycleWork() ||
		p.hasUnsettledFrameWork() ||
		(p.manualClock && p.needsAnimationFrame()) ||
		w.input.canDrainPendingInputs() ||
		w.hasDueOrPendingTimerWork() ||
		w.pendingInsets != nil ||
		w.ime.sync.syncDirty ||
		w.cursor.phase == cursorFlushDeferred {
		return false
	}
	return true
}

func (w *Window) setOnNeedsFrame(fn func()) {
	if w == nil {
		return
	}
	if fn == nil {
		w.onNeedsFrame.Store(nil)
		return
	}
	w.onNeedsFrame.Store(&fn)
}

func (w *Window) wakeOnNeedsFrame() {
	if w == nil {
		return
	}
	if ptr := w.onNeedsFrame.Load(); ptr != nil && *ptr != nil {
		(*ptr)()
	}
}

// wakeHeadlessNeedsFrame wakes headless window runners from background
// goroutines; real native windows are woken on the UI thread via pumpGate.
func (w *Window) wakeHeadlessNeedsFrame() {
	if w == nil || !w.headless {
		return
	}
	w.wakeOnNeedsFrame()
}

func (w *Window) flushPostEventsIfSafe() {
	if w == nil || w.closed || w.pipeline == nil || w.app == nil {
		return
	}
	p := w.pipeline
	if p.producingFrame || w.app.hasAnyWindowProducingFrame() || w.input.dispatchDepth > 0 || w.input.flush.phase == flushRunning ||
		p.lifecycle.drainingPostEvents || !p.lifecycle.hasPostEvents() {
		return
	}
	if w.app.isVerifyReadOnly() || !phaseAllowsImmediateFlush(w.app.effectivePhase()) {
		return
	}
	w.app.withPhase(phaseDraining, p.drainPostEvents)
}

func (w *Window) hide() {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.hide")
	w.setDesiredVisibility(true)
}

func (w *Window) applyHideTransition() (needFlushPost, needSyncInactive bool) {
	if !w.settleIMEForExit(func() bool { return w.ime.desiredHidden }) {
		return false, false
	}
	wasVisibleActive := w.active
	w.hidden = true
	geometryChanged := w.normalizeHeadlessGeometryOnHide()
	w.clearIMESession()
	w.hideGen++
	w.focus.pendingRovingActivate.invalidate()
	w.bumpActiveEditPasteEpoch()
	w.cancelAnimDelayWake()
	w.input.retireExternalDragNoWake(deliveryNotify, true)
	w.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
	if w.input.flush.phase == flushRunning {
		w.input.retireForFlushAbort()
		if wasVisibleActive {
			w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
		}
		w.wakeIfPendingDeferredWork()
		if geometryChanged {
			w.markGeometryChanged()
		}
		return false, true
	}
	w.input.retireAll(deliveryNotify)
	if wasVisibleActive {
		w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
	}
	if geometryChanged {
		w.markGeometryChanged()
	}
	return true, true
}

func (w *Window) show() {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.show")
	w.setDesiredVisibility(false)
}

func (w *Window) hasEditableNodes() bool {
	return w != nil && w.pipeline != nil && w.pipeline.tree != nil && w.pipeline.tree.editableNodeCount > 0
}

func (w *Window) applyShowTransition() {
	w.hidden = false
	w.input.clearRetainedAndPendingOnShow()
	if w.pipeline != nil && w.pipeline.tree != nil && w.pipeline.tree.isLiveAnimTree() {
		w.pipeline.tree.flushDueDelayWakes(w.currentNow(), false)
	}
	w.syncDelayWakeTimer()
	w.resumeScrollbars()
	if w.hasEditableNodes() {
		w.ensureIMESessionForFocused()
		w.markIMESyncDirty()
	}
	w.wakeIfNeedsNextFrame()
}

// resumeScrollbars performs pure scrollbar state reconciliation when a window becomes
// visible/active; callers follow with a single wakeIfNeedsNextFrame() call.
func (w *Window) resumeScrollbars() { //nolint:unused // invoked by Window.show/setActive (wired to host lifecycle in M1.6)
	if w == nil || w.closed || w.hidden || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	t := w.pipeline.tree
	// Stage 1: unconditionally mark nodes with a pending hold release dirty so 8px thumbs
	// shrink back to 5px upon show()/setActive(true) regardless of autoHide or deadline.
	for _, id := range w.scroll.pendingReleaseNodes {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if sc := n.scrollCold(); sc != nil &&
			(sc.scrollbarRelease[scrollbarHorizontal].hasReleasedAt || sc.scrollbarRelease[scrollbarVertical].hasReleasedAt) {
			t.markDirty(n, dirtyPaint)
		}
	}
	// Stage 2: autoHide-gated deadline reconciliation (due nodes are marked dirtyPaint by the scan).
	if windowScrollbarAutoHideActive(w) {
		earliest, hasEarliest, _ := w.scanScrollbarAutoHideDeadlines(w.currentNow())
		w.syncScrollbarIdleTimer(earliest, hasEarliest)
	}
}

func (w *Window) setActive(active bool) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.setActive")
	w.setDesiredActive(active)
}

// windowActiveEnvBatch coalesces Cx.WindowActive subscriber notifications for
// one active-state transition until the transition's core side effects are done.
type windowActiveEnvBatch struct {
	app  *App
	tok  activeUIAppToken
	open bool
}

func (b *windowActiveEnvBatch) begin(w *Window, active bool) {
	if w.env == nil || w.env.active.value == active {
		return
	}
	if w.app != nil && w.env.active.src.subs.len() > 0 {
		b.app = w.app
		b.tok = w.app.beginBatch()
		b.open = true
	}
	w.syncWindowActiveEnvLocked(active)
}

func (b *windowActiveEnvBatch) end(completed bool) {
	if !b.open {
		return
	}
	b.open = false
	b.app.endBatch(completed, b.tok)
	if completed {
		b.app.flushOverflowStateWakes()
	}
}

func (w *Window) applyDeactivateTransition() (needFlushPost bool) {
	if !w.settleIMEForExit(func() bool { return !w.ime.desiredActive }) {
		return false
	}
	w.commitDeactivate()
	return true
}

// commitDeactivate publishes the inactive state once composition has settled.
func (w *Window) commitDeactivate() {
	wasVisibleActive := !w.hidden
	w.active = false
	w.clearIMESession()
	var envBatch windowActiveEnvBatch
	defer envBatch.end(false)
	envBatch.begin(w, false)
	if (w.textSel.active || (w.focus.focusVisible && w.focus.nodeID.Valid())) && w.pipeline != nil {
		w.pipeline.render.visualStale = true
		w.wakeIfNeedsNextFrame()
	}
	w.deactivateGen++
	w.focus.pendingRovingActivate.invalidate()
	w.bumpActiveEditPasteEpoch()
	if w.focus.activeEdit.state != nil {
		w.focus.activeEdit.state.breakUndoCoalescing()
	}
	if w.hasEditableNodes() {
		if fn := w.pipeline.tree.arena.resolve(w.focus.nodeID); fn != nil && fn.kind == kindEditableText {
			w.pipeline.tree.editableNeedsResolve = true
			w.pipeline.tree.markDirty(fn, dirtyStyle|dirtyPaint)
		}
		w.wakeIfNeedsNextFrame()
	}
	if w.input.flush.phase == flushRunning {
		w.input.retireForFlushAbort()
		if wasVisibleActive {
			w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
		}
		w.wakeIfPendingDeferredWork()
		envBatch.end(true)
		return
	}
	w.input.retireAll(deliveryNotify)
	if wasVisibleActive {
		w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
	}
	envBatch.end(true)
}

func (w *Window) applyActivateTransition() {
	w.active = true
	var envBatch windowActiveEnvBatch
	defer envBatch.end(false)
	envBatch.begin(w, true)
	if (w.textSel.active || (w.focus.focusVisible && w.focus.nodeID.Valid())) && w.pipeline != nil {
		w.pipeline.render.visualStale = true
	}
	if w.hasEditableNodes() {
		if fn := w.pipeline.tree.arena.resolve(w.focus.nodeID); fn != nil && fn.kind == kindEditableText {
			w.pipeline.tree.editableNeedsResolve = true
			w.pipeline.tree.markDirty(fn, dirtyStyle|dirtyPaint)
		}
		w.ensureIMESessionForFocused()
		w.markIMESyncDirty()
	}
	if !w.hidden {
		w.resumeScrollbars()
	}
	w.wakeIfNeedsNextFrame()
	envBatch.end(true)
}

func (w *Window) notifyOnActiveChange(active bool) {
	if w == nil || w.closed || w.meta.onActiveChange == nil {
		return
	}
	if w.meta.lastReportedActive == active {
		return
	}
	w.meta.lastReportedActive = active
	fn := w.meta.onActiveChange
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	w.app.runHostCallbackScope(func() {
		fn(w.windowEventCx(), active)
	})
}

func (w *Window) windowEventCx() *Cx {
	if w != nil && w.pipeline != nil && w.pipeline.tree != nil {
		cx := w.pipeline.tree.baseCx()
		cx.now = w.currentNow()
		return cx
	}
	return &Cx{
		app:   w.app,
		win:   w,
		theme: w.app.Theme(),
		now:   w.currentNow(),
	}
}

func (w *Window) drainAppWork() bool {
	if w == nil || w.closed {
		return false
	}
	w.app.drainExternalPosts()
	if w.closed {
		return false
	}
	w.app.drainPost()
	return !w.closed
}

func (w *Window) onAppThemeChanged() {
	if w == nil || w.closed || w.pipeline == nil {
		return
	}
	w.pipeline.tree.onThemeChanged()
	w.pipeline.render.visualStale = true
}

func (w *Window) onAppLayoutDirectionChanged() {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree.windowDir != LayoutDirectionAutomatic {
		return
	}
	w.pipeline.tree.onLayoutDirectionChanged()
	if root := w.pipeline.tree.rootNode(); root != nil {
		w.pipeline.tree.markDirty(root, dirtySemantics)
	}
	w.pipeline.render.visualStale = true
}

func (w *Window) inspectNode(id NodeID) (corebridge.InspectInfo, error) {
	if w == nil || w.closed || w.pipeline == nil {
		return corebridge.InspectInfo{}, errHeadlessClosed
	}
	tree := w.pipeline.tree
	n := tree.arena.resolve(id)
	if n == nil {
		return corebridge.InspectInfo{}, fmt.Errorf("core: node %d not found", id)
	}
	geomNode := eventGeometryNode(n)
	if geomNode == nil {
		geomNode = n
	}
	rs, isResolved := geomNode.effectiveResolvedStyle()
	th := w.effectiveThemeForNode(geomNode)
	key, _ := n.nodeKey()
	winBounds := n.bounds
	if wb, ok := nodeWindowBounds(tree, geomNode); ok {
		winBounds = wb
	}
	winClip := nodeWindowClipRect(tree, geomNode)
	info := corebridge.InspectInfo{
		NodeID:      uint64(n.id),
		ExplicitID:  tree.explicitDisplayID(n),
		Key:         key,
		Path:        tree.ids.pathOf(n.id),
		Role:        string(inspectSemanticRole(n, geomNode)),
		Hidden:      n.flags&flagHidden != 0,
		Disabled:    n.flags&flagDisabled != 0,
		Private:     n.flags&flagPrivate != 0,
		Focusable:   n.flags&flagFocusable != 0,
		Focused:     n.flags&flagHasFocus != 0,
		Bounds:      toBridgeRect(winBounds),
		ClipRect:    toBridgeRect(winClip),
		VisibleRect: toBridgeRect(winBounds.Intersect(winClip)),
		Style:       buildInspectStyle(geomNode, rs, isResolved, th),
		ChildCount:  len(n.children),
	}
	if geomNode.flags&flagScrollable != 0 || geomNode.scrollCold() != nil {
		si := nodeScrollInfo(geomNode)
		if geomNode.flags&flagScrollable != 0 {
			info.Scroll = &corebridge.InspectScroll{
				OffsetX:        si.Offset.X,
				OffsetY:        si.Offset.Y,
				MinX:           si.Min.X,
				MinY:           si.Min.Y,
				MaxX:           si.Max.X,
				MaxY:           si.Max.Y,
				ViewportWidth:  si.Viewport.Width,
				ViewportHeight: si.Viewport.Height,
				ContentWidth:   si.ContentSize.Width,
				ContentHeight:  si.ContentSize.Height,
			}
		}
	}
	if geomNode.kind == kindText && geomNode.cold != nil && geomNode.cold.text != nil {
		info.Text = buildInspectText(geomNode.cold.text, w.pipeline.textLayoutEnv(geomNode.cold.text.textScaleFixed))
	} else if geomNode.kind == kindEditableText && geomNode.cold != nil && geomNode.cold.editable != nil {
		info.Text = buildInspectEditableText(geomNode, geomNode.cold.editable, w.pipeline.textLayoutEnv(geomNode.cold.editable.textScaleFixed))
	}
	return info, nil
}

func firstVisualChild(n *RenderNode) *RenderNode {
	for cur := n; cur != nil; {
		if cur.isOverlayHost() {
			return nil
		}
		if !cur.isTransparentHost() {
			return cur
		}
		if len(cur.children) == 0 {
			return nil
		}
		cur = cur.children[0]
	}
	return nil
}

func nodeEffectiveTheme(n *RenderNode, fallback *Theme) *Theme {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if ov := cur.themeOverride(); ov != nil {
			return ov
		}
	}
	return fallback
}

func (w *Window) effectiveThemeForNode(n *RenderNode) *Theme {
	fallback := LightTheme()
	if w != nil && w.app != nil {
		fallback = w.app.Theme()
	}
	return nodeEffectiveTheme(n, fallback)
}

func buildInspectStyle(n *RenderNode, rs *resolvedStyle, isResolved bool, th *Theme) corebridge.InspectStyle {
	out := corebridge.InspectStyle{
		Opacity:          n.opacity,
		EffectiveOpacity: effectiveNodeOpacity(n),
	}
	if rs != nil {
		if elev := resolveElevation(rs, th); elev.bgSet {
			out.Background = toBridgeColor(elev.bg)
		}
		if rs.set[0]&sBorderC != 0 {
			if isResolved {
				out.BorderColor = toBridgeColor(rs.borderC)
			} else {
				out.BorderColor = toBridgeColor(rs.resolveBorderColor(th))
			}
		}
		dir := n.effectiveLayoutDir()
		out.BorderWidths = resolvedBorderWidths(rs, dir)
		out.CornerRadii = resolvedRadii(rs, dir)
		out.OverflowX = mapBridgeOverflow(rs.overflowX)
		out.OverflowY = mapBridgeOverflow(rs.overflowY)
		out.Direction = mapBridgeDirection(rs.direction)
		out.GapX = rs.gapX
		out.GapY = rs.gapY
		out.FlexGrow = rs.grow
		out.FlexShrink = rs.shrink
		out.Elevation = mapBridgeElevation(rs.elevationValue())
		out.Cursor = mapBridgeCursor(rs.cursor)
	}
	if n.kind == kindScrollView || n.kind == kindVirtualScroll {
		if sc := n.scrollCold(); sc != nil {
			switch sc.axis {
			case ScrollAxisHorizontal:
				out.OverflowX = corebridge.OverflowScroll
				out.OverflowY = corebridge.OverflowHidden
			case ScrollAxisBoth:
				out.OverflowX = corebridge.OverflowScroll
				out.OverflowY = corebridge.OverflowScroll
			default:
				out.OverflowX = corebridge.OverflowHidden
				out.OverflowY = corebridge.OverflowScroll
			}
		}
	}
	return out
}

func buildInspectText(tc *textCold, fallbackEnv textLayoutEnvSig) *corebridge.InspectText {
	content := tc.content
	if tc.redacted {
		content = ""
	}
	env := fallbackEnv
	if tc.para != nil {
		env = tc.lastEnv
	}
	fontSize := tc.fontSize
	if fontSize > 0 && isFinite(fontSize) {
		fontSize = effectiveNodeFontSize(fontSize, env)
	}
	out := &corebridge.InspectText{
		Content:  content,
		Redacted: tc.redacted,
		FontSize: fontSize,
	}
	if tc.para != nil {
		out.Lines = len(tc.para.Lines)
		out.Truncated = tc.para.Truncated
	}
	if tc.para != nil && tc.lastScale > 0 {
		out.LineHeight = tc.para.LineHeight / tc.lastScale
	} else if tc.lineHeight > 0 && tc.fontSize > 0 {
		out.LineHeight = fontSize * tc.lineHeight
	}
	return out
}

func effectiveNodeOpacity(n *RenderNode) float32 {
	if n == nil {
		return 0
	}
	op := float32(1)
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			break
		}
		if cur.isTransparentHost() {
			continue
		}
		op *= cur.opacity
		if op <= 0 {
			return 0
		}
	}
	return op
}

func mapBridgeOverflow(m overflowMode) uint8 {
	switch m {
	case overflowHidden:
		return corebridge.OverflowHidden
	case overflowScroll:
		return corebridge.OverflowScroll
	case overflowVisible:
		return corebridge.OverflowVisible
	default:
		return corebridge.OverflowVisible
	}
}

func mapBridgeDirection(d flexDirection) uint8 {
	switch d {
	case dirColumn:
		return corebridge.DirectionColumn
	case dirRowReverse:
		return corebridge.DirectionRowReverse
	case dirColumnReverse:
		return corebridge.DirectionColumnReverse
	case dirGrid:
		return corebridge.DirectionGrid
	case dirRow:
		return corebridge.DirectionRow
	default:
		return corebridge.DirectionRow
	}
}

func mapBridgeElevation(e Elevation) uint8 {
	switch e {
	case ElevationRaised:
		return 1
	case ElevationFloating:
		return 2
	case ElevationModal:
		return 3
	case ElevationNone:
		return 0
	default:
		return 0
	}
}

func mapBridgeCursor(c Cursor) uint8 {
	switch c {
	case CursorPointer:
		return 1
	case CursorText:
		return 2
	case CursorResizeEW:
		return 3
	case CursorResizeNS:
		return 4
	case CursorGrab:
		return 5
	case CursorGrabbing:
		return 6
	case CursorDefault:
		return 0
	default:
		return 0
	}
}

func mapConfigDirection(d uint8) LayoutDirection {
	switch d {
	case corebridge.LayoutDirectionLeftToRight:
		return LayoutDirectionLeftToRight
	case corebridge.LayoutDirectionRightToLeft:
		return LayoutDirectionRightToLeft
	case corebridge.LayoutDirectionAutomatic:
		return LayoutDirectionAutomatic
	default:
		return LayoutDirectionAutomatic
	}
}

func toBridgeRect(r Rect) corebridge.Rect {
	return corebridge.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
}

func toBridgeColor(c ResolvedColor) corebridge.ColorRGBA {
	return corebridge.ColorRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
}

func normPositiveOrDefault(v, def float32) float32 {
	if !(v > 0) || !isFinite(v) {
		return def
	}
	return v
}

func updatePositiveDim(dst *float32, next float32) bool {
	if !(next > 0) || !isFinite(next) || next == *dst {
		return false
	}
	*dst = next
	return true
}

type headlessCore struct {
	app                  *App
	ownsApp              bool
	win                  *Window
	closed               bool
	closedSnapshotReady  bool
	closedErrors         []error
	closingDupErrors     []error
	closingOverlayErrors []error
	settleAsyncTimeout   time.Duration
	settleTimer          *time.Timer
}

func (hc *headlessCore) isClosed() bool {
	return hc == nil || hc.closed || hc.win == nil || hc.win.closed
}

func (hc *headlessCore) pipeline() *framePipeline {
	if hc == nil || hc.win == nil {
		return nil
	}
	return hc.win.pipeline
}

func toBridgeEdgeInsets(in EdgeInsets) corebridge.EdgeInsets {
	return corebridge.EdgeInsets{Top: in.Top, Right: in.Right, Bottom: in.Bottom, Left: in.Left}
}

func fromBridgeEdgeInsets(in corebridge.EdgeInsets) EdgeInsets {
	return EdgeInsets{Top: in.Top, Right: in.Right, Bottom: in.Bottom, Left: in.Left}
}

func toBridgeWindowInsets(in WindowInsets) corebridge.WindowInsets {
	return corebridge.WindowInsets{
		SafeArea: toBridgeEdgeInsets(in.SafeArea),
		Keyboard: toBridgeEdgeInsets(in.Keyboard),
	}
}

func fromBridgeWindowInsets(in corebridge.WindowInsets) WindowInsets {
	return WindowInsets{
		SafeArea: fromBridgeEdgeInsets(in.SafeArea),
		Keyboard: fromBridgeEdgeInsets(in.Keyboard),
	}
}

func newHeadlessCore(cfg corebridge.HeadlessConfig) *headlessCore {
	var onGeometryChange func(*Cx)
	if cfg.OnGeometryChange != nil {
		fn, ok := cfg.OnGeometryChange.(func(*Cx))
		if !ok {
			panic("core: HeadlessConfig.OnGeometryChange must be func(*core.Cx)")
		}
		onGeometryChange = fn
	}

	rawW := normPositiveOrDefault(cfg.Width, defaultHeadlessWidth)
	rawH := normPositiveOrDefault(cfg.Height, defaultHeadlessHeight)
	scale := normalizeScale(cfg.Scale)
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(cfg.MinWidth, cfg.MinHeight, cfg.MaxWidth, cfg.MaxHeight)
	initState := normalizeInitialWindowState(cfg.State)
	w, h := platform.ClampContentSize(rawW, rawH, minW, minH, maxW, maxH)

	var existingApp *App
	if cfg.App != nil {
		typed, ok := cfg.App.(*App)
		if !ok || typed == nil {
			panic("core: HeadlessConfig.App must be a non-nil *core.App")
		}
		if !typed.canAcceptWindow() {
			panic(errAppClosed)
		}
		existingApp = typed
	}

	var parentWin *Window
	if cfg.Parent != nil {
		typed, ok := cfg.Parent.(*Window)
		if !ok || typed == nil {
			panic("core: HeadlessConfig.Parent must be a non-nil *core.Window")
		}
		if existingApp == nil || !isValidHeadlessWindowParent(existingApp, typed) {
			panic(errInvalidWindowParent)
		}
		parentWin = typed
	}

	kind := WindowKind(cfg.Kind)
	modal := WindowModality(cfg.Modal)
	if err := validateWindowCreationMeta(kind, modal, parentWin); err != nil {
		panic(err)
	}

	var rootEl Element
	if cfg.Root != nil {
		typed, ok := cfg.Root.(Element)
		if !ok {
			panic("core: HeadlessConfig.Root must implement core.Element")
		}
		rootEl = typed
	}

	var app *App
	ownsApp := false
	if existingApp == nil {
		app = newInitializedApp()
		ownsApp = true
		if cfg.Identity != (corebridge.AppIdentityDTO{}) {
			app.ensureSysOps().identity = AppIdentity{
				ID:      cfg.Identity.ID,
				Name:    cfg.Identity.Name,
				Version: cfg.Identity.Version,
			}
		}
	} else {
		app = existingApp
	}

	app.ensureHeadlessSystemLocaleSeeded()
	if !app.canAcceptWindow() {
		panic(errAppClosed)
	}

	verifyInc := cfg.VerifyIncremental
	if !cfg.VerifyIncrementalSet {
		verifyInc = os.Getenv("AMBI_VERIFY_INCREMENTAL") == "1"
	}

	var fontReq fontLocaleRequest
	if cfg.Locale != "" {
		fontReq = fontLocaleRequest{langs: []string{cfg.Locale}, strict: true}
	}
	fonts, err := app.ensureFontsWithLocale(false, fontReq)
	if err != nil {
		panic(fmt.Errorf("core: failed to initialize embedded font system: %w", err))
	}

	tree := newTreeStore(app)
	tree.allowDuplicateIDs = cfg.AllowDuplicateIDs
	tree.windowDir = mapConfigDirection(cfg.Direction)

	pipe := newFramePipeline(tree, fonts)
	pipe.rootEl = rootEl
	pipe.viewWidth = w
	pipe.viewHeight = h
	pipe.viewScale = scale
	pipe.verifyIncremental = verifyInc
	if cfg.ManualClock {
		pipe.manualClock = true
		pipe.now = time.Unix(0, 0).UTC()
	}

	inheritHidden := parentWin != nil && parentWin.effectiveHidden()
	initialActive := !inheritHidden
	var initialModalFlags windowModalFlags
	if inheritHidden {
		initialModalFlags = winModalHiddenByParent
	} else if parentWin != nil && parentWin.meta.modalFlags&winModalPendingParentHide != 0 {
		initialModalFlags = winModalPendingParentHide
	}

	win := &Window{
		id:       nextWindowID.Add(1),
		app:      app,
		pipeline: pipe,
		active:   initialActive,
		hidden:   inheritHidden,
		headless: true,
		meta: windowMeta{
			title:            cfg.Title,
			minSize:          Size{Width: minW, Height: minH},
			maxSize:          Size{Width: maxW, Height: maxH},
			kind:             kind,
			modality:         modal,
			modalFlags:       initialModalFlags,
			parent:           parentWin,
			onGeometryChange: onGeometryChange,
			geometry: windowGeometryState{
				tuple: windowStateTuple{
					state:            initState,
					lastNonMinimized: initState,
					preFullScreen:    WindowStateNormal,
				},
			},
		},
		env: newWindowEnvValues(app, fromBridgeWindowInsets(cfg.Insets), scale, initialActive),
	}
	win.input.win = win
	win.input.actionEpoch = 1
	win.timers.win = win
	win.async.init()
	tree.win = win
	pipe.win = win

	hc := &headlessCore{
		app:     app,
		ownsApp: ownsApp,
		win:     win,
	}
	win.closeSelf = func() {
		owns := win.meta.modalFlags&winModalDeferredCloseOwnedApp != 0
		win.meta.modalFlags &^= winModalDeferredCloseOwnedApp
		completed := false
		defer func() {
			if !completed && owns && !win.closed && !win.isActivelyClosingForModal() {
				win.meta.modalFlags |= winModalDeferredCloseOwnedApp
			}
		}()
		hc.closeInternal(owns)
		completed = true
	}
	app.postMu.Lock()
	win.async.countedDrainable = true
	app.drainableWinCount++
	app.postMu.Unlock()

	committed := false
	defer func() {
		if !committed {
			_ = callRecover(func() {
				hc.closeInternalWithMode(hc.ownsApp, true)
			})
		}
	}()

	app.appendWindow(win)
	if win.active && win.isModalBlocked() {
		win.active = false
		win.env.active.value = false
	}
	app.notifyWindowAdded(win)
	app.syncModalState()
	hc.Frame()
	committed = true
	return hc
}

func (hc *headlessCore) Close() {
	if hc == nil {
		return
	}
	hc.closeInternal(hc.ownsApp)
}

type windowDestroyHooks struct {
	closeOwnedApp       bool
	deferModalPostClose bool
	rollback            bool
	modalPostCloseOut   *modalPostCloseState
	beforeCollectSlots  func(tree *treeStore)
	beforeRemoveWindow  func()
	afterFinalize       func(unwinding bool)
}

func (hc *headlessCore) commitCloseDestroy(closeOwnedApp, rollback bool) {
	hc.closed = true
	win := hc.win
	app := hc.app
	if win == nil || win.closed {
		if closeOwnedApp && app != nil {
			app.closeApp()
		}
		return
	}
	win.destroyCore(windowDestroyHooks{
		closeOwnedApp: closeOwnedApp,
		rollback:      rollback,
		beforeCollectSlots: func(tree *treeStore) {
			if tree.ids.dirty && tree.rootNode() != nil {
				tree.rebuildIDIndex()
			}
			hc.closingDupErrors = slices.Clone(tree.ids.duplicateErrors)
			hc.closingOverlayErrors = collectOverlayLayoutErrors(tree)
		},
		beforeRemoveWindow: func() {
			hc.closeSettleTimer()
			hc.closedErrors = hc.collectLiveErrors(hc.closingDupErrors)
			hc.closedSnapshotReady = true
			hc.closingDupErrors = nil
			hc.closingOverlayErrors = nil
		},
	})
}

func (hc *headlessCore) closeInternal(closeOwnedApp bool) {
	hc.closeInternalWithMode(closeOwnedApp, false)
}

func (hc *headlessCore) closeInternalWithMode(closeOwnedApp, rollback bool) {
	if hc == nil || hc.closed {
		return
	}
	win := hc.win
	app := hc.app
	if win != nil && win.meta.modalFlags&winModalClosingTree != 0 {
		return
	}
	rollback = rollback || (win != nil && win.meta.modalFlags&winModalRollbackClose != 0)
	committed := false
	deferredByChild := false
	if win != nil && !win.closed {
		checkWindowStateWriteAllowed(app, win.pipeline, "Window.Close")
		if rollback {
			win.ime.pendingActivate = false
			win.meta.modalFlags &^= winModalPendingParentHide
		} else {
			win.prepareCloseLifecycleState()
		}
		win.meta.modalFlags |= winModalClosingTree
		defer func() {
			win.meta.modalFlags &^= winModalClosingTree
			if !committed && !win.closed {
				if win.meta.modalFlags&winModalUnblockingForClose != 0 {
					win.meta.modalFlags &^= winModalUnblockingForClose
					if app != nil {
						app.modal.setSyncDirty()
						app.scheduleModalSyncSafepoint()
					}
				}
				if !deferredByChild {
					app.drainDeferredParentClosesSafe()
				}
			}
		}()
		if hasClosingChild := win.closeChildrenPostOrder(rollback); hasClosingChild && !rollback {
			win.meta.modalFlags |= winModalDeferredClose
			if closeOwnedApp {
				win.meta.modalFlags |= winModalDeferredCloseOwnedApp
			}
			deferredByChild = true
			return
		}
		if !win.closed {
			win.meta.modalFlags |= winModalUnblockingForClose
			app.syncModalStateForClose(rollback)
		}
	}
	if hc.closed {
		return
	}
	committed = true
	hc.commitCloseDestroy(closeOwnedApp, rollback)
}

func (hc *headlessCore) closeForCloseRequest() {
	if hc == nil || hc.closed {
		return
	}
	win := hc.win
	app := hc.app
	if win == nil || win.closed || win.meta.modalFlags&winModalClosingTree != 0 {
		return
	}
	win.prepareCloseLifecycleState()
	committed := false
	win.meta.modalFlags |= winModalClosingTree
	defer func() {
		win.meta.modalFlags &^= winModalClosingTree
		if !committed && !win.closed {
			if win.meta.modalFlags&winModalUnblockingForClose != 0 {
				win.meta.modalFlags &^= winModalUnblockingForClose
				if app != nil {
					app.modal.setSyncDirty()
					app.scheduleModalSyncSafepoint()
				}
			}
			app.drainDeferredParentClosesSafe()
		}
	}()
	if !win.closeChildrenForHeadlessCloseRequest(hc) {
		return
	}
	win.meta.modalFlags |= winModalUnblockingForClose
	if app != nil {
		app.syncModalState()
	}
	if hc.closed || win.closed {
		return
	}
	committed = true
	hc.commitCloseDestroy(hc.ownsApp, false)
}

func (w *Window) destroyCore(hooks windowDestroyHooks) {
	win := w
	if win == nil || win.closed {
		return
	}
	isRollback := hooks.rollback || (win.host != nil && win.host.rollbackInProgress)
	postClose := win.captureModalPostClose(isRollback)
	if hooks.modalPostCloseOut != nil {
		*hooks.modalPostCloseOut = postClose
	}
	win.freezeHeadlessGeometryOnClose()
	app := win.app
	win.closed = true
	win.clearModalTopologyOnClose()
	if app == nil {
		win.async.closedAtomic.Store(true)
	}
	win.pendingInsets = nil
	win.cursor.resetOnClose()
	envSafeChanged, envKBChanged, envScaleChanged, envActiveChanged := win.clearEnvValuesSilent()
	envSafeNotify := envSafeChanged || win.envSafeHasSubscribers()
	envKBNotify := envKBChanged || win.envKBHasSubscribers()
	envScaleNotify := envScaleChanged || win.envScaleHasSubscribers()
	envActiveNotify := envActiveChanged || win.envActiveHasSubscribers()
	var closePanic any
	closePanic = mergePanic(closePanic, callRecover(win.closeCanvasResources))
	closePanic = mergePanic(closePanic, callRecover(win.closeScreenshot))
	closePanic = mergePanic(closePanic, callRecover(win.timers.closeAll))
	if app != nil {
		closePanic = mergePanic(closePanic, callRecover(func() {
			app.cancelSystemOpsByWindow(win, hooks.closeOwnedApp || !app.canAcceptWindow())
		}))
	}
	closePanic = mergePanic(closePanic, callRecover(win.async.cancelAllTasks))
	closePanic = mergePanic(closePanic, callRecover(win.onCloseSystemIntegration))
	win.scroll = scrollWindowState{}
	if win.pipeline != nil {
		if win.pipeline.tree != nil {
			win.pipeline.tree.anim.reset()
		}
		clear(win.pipeline.lifecycle.pendingHiddenDismissals)
		win.pipeline.lifecycle.pendingHiddenDismissals = nil
	}
	if app != nil {
		closePanic = mergePanic(closePanic, callRecover(func() {
			app.removeWindowActions(win)
		}))
	}
	closePanic = mergePanic(closePanic, callRecover(func() {
		win.input.retireAll(deliverySilent)
	}))
	closeTok := pushActiveUIApp(app)
	defer popActiveUIApp(closeTok)
	batchTok := app.beginBatch()
	batchEnded := false
	endCloseBatch := func(ok bool) {
		if batchEnded {
			return
		}
		batchEnded = true
		app.endBatch(ok, batchTok)
	}

	pipe := win.pipeline
	finalized := false
	var unboundNotify []unboundOverflowState
	var imeCloseSink imeHostSink
	var imeCloseWasActive bool
	finalizeClose := func(outerPanicking bool) any {
		if finalized {
			return nil
		}
		finalized = true
		tok := pushActiveUIApp(app)
		defer popActiveUIApp(tok)
		var merged any
		if app != nil {
			app.closeBarrier.finalizingWinDepth++
		}
		func() {
			defer func() {
				if app != nil {
					app.closeBarrier.finalizingWinDepth--
				}
			}()
			var dropped []extPostItem
			if app != nil {
				dropped = app.closeWindowExternalPosts(win)
			}
			merged = mergePanic(merged, app.runDropCallbacksCollectPanic(dropped))
			if hooks.beforeRemoveWindow != nil {
				hooks.beforeRemoveWindow()
			}
			win.errLedger.reset()
			if win.focus.activeEdit.state != nil {
				win.focus.activeEdit.state.breakUndoCoalescing()
			}
			imeCloseSink, imeCloseWasActive = win.closeIMEStateMemoryOnly()
			win.focus = focusState{}
			win.textSel = readOnlyTextSelectionState{}
			if win.pipeline != nil {
				win.pipeline.fonts = nil
			}
			if app != nil {
				app.removeWindow(win)
				merged = mergePanic(merged, callRecover(func() {
					endCloseBatch(!outerPanicking && merged == nil)
				}))
				merged = mergePanic(merged, app.notifyWindowRemovedCollectPanic(win))
			}
		}()
		if imeCloseWasActive && imeCloseSink != nil && (app == nil || app.batchDepth == 0) {
			imeCloseWasActive = false
			sink := imeCloseSink
			imeCloseSink = nil
			merged = mergePanic(merged, callRecover(func() {
				sink.SetTextInput(nil)
			}))
		}
		if app != nil {
			if hooks.closeOwnedApp {
				merged = mergePanic(merged, callRecover(app.closeApp))
			}
			merged = mergePanic(merged, app.drainPendingCloseAppAfterFinalize())
			if len(unboundNotify) > 0 && app.canAcceptWindow() {
				unwinding := outerPanicking || merged != nil
				merged = mergePanic(merged, callRecover(func() {
					notifyUnboundOverflowStates(app, unboundNotify, unwinding)
				}))
			}
			if (envSafeNotify || envKBNotify || envScaleNotify || envActiveNotify) && !hooks.closeOwnedApp && app.canAcceptWindow() {
				unwinding := outerPanicking || merged != nil
				merged = mergePanic(merged, callRecover(func() {
					notifyClosedWindowEnv(app, win.env, envSafeNotify, envKBNotify, envScaleNotify, envActiveNotify, unwinding)
				}))
			}
			if !hooks.closeOwnedApp && app.canAcceptWindow() {
				if pv := callRecover(app.syncModalState); pv != nil {
					if app.modal.syncDirty() {
						app.scheduleModalSyncSafepoint()
					}
					if !isRollback {
						merged = mergePanic(merged, pv)
					}
				}
			}
			if !outerPanicking && merged == nil && app.canAcceptWindow() {
				merged = mergePanic(merged, callRecover(app.flushDirtyCursors))
			} else {
				app.wakeWindowsWithPendingSideEffectsSafe()
			}
			if !hooks.deferModalPostClose && !hooks.closeOwnedApp && app.canAcceptWindow() {
				if !outerPanicking && merged == nil {
					merged = mergePanic(merged, callRecover(func() {
						app.drainDeferredParentCloses()
						if !isRollback {
							app.closeRemainingUtilityWindows(postClose.wasPrimary)
							app.restoreModalFocusAfterClose(postClose.restoreParent)
						}
					}))
					if merged != nil {
						app.drainDeferredParentClosesSafe()
						app.schedulePendingUtilityCloseIfNeeded(postClose.wasPrimary, isRollback)
					}
				} else {
					app.drainDeferredParentClosesSafe()
					app.schedulePendingUtilityCloseIfNeeded(postClose.wasPrimary, isRollback)
				}
			}
		}
		if hooks.afterFinalize != nil {
			unwinding := outerPanicking || merged != nil
			merged = mergePanic(merged, callRecover(func() {
				hooks.afterFinalize(unwinding)
			}))
		}
		return merged
	}

	wasDrainingUnmounts := pipe != nil && pipe.lifecycle.drainingUnmounts
	if pipe != nil && wasDrainingUnmounts {
		// Pre-register finalizeClose BEFORE running nested slot unmounts so any nested
		// OnUnmount calling closeApp() queues strictly after this window's finalizeClose.
		pipe.lifecycle.onUnmountBatchDone = append(pipe.lifecycle.onUnmountBatchDone, func(outerPanicking bool) {
			if pv := finalizeClose(outerPanicking); pv != nil {
				panic(pv)
			}
		})
	}
	completed := false
	defer func() {
		var outerPanic any
		if !completed {
			outerPanic = recover()
		}
		merged := mergePanic(closePanic, outerPanic)
		if pipe == nil || !wasDrainingUnmounts {
			if pipe != nil {
				pipe.lifecycle.drainingUnmounts = false
			}
			merged = mergePanic(merged, finalizeClose(merged != nil))
			if pipe != nil {
				merged = mergePanic(merged, drainUnmountFinalizers(&pipe.lifecycle, merged != nil))
			}
		}
		if merged == nil {
			endCloseBatch(true)
			return
		}
		endCloseBatch(false)
		panic(merged)
	}()

	if pipe == nil || pipe.tree == nil {
		completed = true
		return
	}
	tree := pipe.tree
	if hooks.beforeCollectSlots != nil {
		hooks.beforeCollectSlots(tree)
	}
	unmountSlots := pipe.lifecycle.unmountSlots
	discardSlots := pipe.lifecycle.discardSlots
	collectNode := func(n *RenderNode) {
		classifyUnmountSlot(n, &unmountSlots, &discardSlots)
	}

	// Stage 1: collect the live tree post-order to preserve LIFO unmount order.
	if root := tree.rootNode(); root != nil {
		var postOrder []*RenderNode
		collectSubtreeSlotsPostOrder(root, &postOrder)
		for _, n := range postOrder {
			collectNode(n)
		}
		markSubtreeDead(tree, root)
	}
	// Stage 2: sweep any detached or mid-frame panic orphans still live in the arena.
	if tree.arena.liveCount > len(tree.arena.pendingFree) {
		tree.arena.forEachLive(func(n *RenderNode) {
			collectNode(n)
			markNodeDead(tree, n)
		})
	}

	tree.commitRefs(nil)
	tree.commitTextFieldHosts(nil)
	tree.commitScrollControllers(nil)
	unboundNotify = tree.unbindOverflowStatesForClose()
	tree.clearOverlays()
	pipe.drainArenaPendingFree()
	tree.rootSub.clearDeps()
	tree.root = 0
	tree.presentedScale = 0
	tree.ids.reset()
	tree.sem.reset()
	tree.observers.reset()
	clear(win.announcements)
	win.announcements = nil
	pipe.dirtyScrollPrev = nil
	pipe.dirtyPinnedPrev = nil
	tree.pinnedRowIDs = nil
	tree.migratedPrevOps = nil
	pipe.lifecycle = lifecycleHub{
		drainingUnmounts:   pipe.lifecycle.drainingUnmounts,
		onUnmountBatchDone: pipe.lifecycle.onUnmountBatchDone,
	}
	pipe.frameRecoveryRounds = 0
	pipe.oracle = nil

	if len(discardSlots) > 0 || len(unmountSlots) > 0 {
		if !wasDrainingUnmounts {
			pipe.lifecycle.drainingUnmounts = true
		}
		app.withPhase(phaseDraining, func() {
			discardPanic := runSlotDiscardsCollectPanic(discardSlots)
			unmountPanic := runComponentUnmountsCollectPanic(app, unmountSlots)
			closePanic = mergePanic(closePanic, mergePanic(discardPanic, unmountPanic))
		})
		if !wasDrainingUnmounts {
			pipe.lifecycle.drainingUnmounts = false
		}
	}
	completed = true
}

func (hc *headlessCore) App() any {
	if hc == nil {
		return nil
	}
	return hc.app
}

func (hc *headlessCore) Window() any {
	if hc == nil {
		return nil
	}
	return hc.win
}

func (hc *headlessCore) Run(fn func(app any)) {
	if hc.isClosed() {
		return
	}
	checkFrameStartAllowed(hc.app, hc.win.pipeline, "Window.Run")
	if fn != nil {
		tok := pushActiveUIApp(hc.app)
		func() {
			defer popActiveUIApp(tok)
			fn(hc.app)
		}()
	}
	if !hc.win.drainAppWork() {
		return
	}
	hc.win.pipeline.runFrame()
}

func (hc *headlessCore) Frame() {
	hc.Run(nil)
}

func (hc *headlessCore) Resize(width, height, scale float32) {
	if hc.isClosed() {
		return
	}
	checkFrameStartAllowed(hc.app, hc.win.pipeline, "Window.Resize")
	p := hc.win.pipeline
	changed := updatePositiveDim(&p.viewWidth, width)
	changed = updatePositiveDim(&p.viewHeight, height) || changed
	scaleChanged := updatePositiveDim(&p.viewScale, scale)
	changed = scaleChanged || changed
	if !changed {
		return
	}
	if root := p.tree.rootNode(); root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	p.tree.sem.dirty = true
	p.render.visualStale = true
	hc.win.markCursorDirty()
	if scaleChanged {
		hc.win.commitWindowScale(p.viewScale)
		if hc.isClosed() {
			return
		}
	}
	hc.win.markGeometryChanged()
	hc.Frame()
}

func collectOverlayLayoutErrors(tree *treeStore) []error {
	if tree == nil || len(tree.overlays) == 0 {
		return nil
	}
	var out []error
	for _, id := range tree.overlays {
		ov := tree.arena.resolve(id).overlayCold()
		if ov != nil && ov.layoutErr != nil {
			out = append(out, ov.layoutErr)
		}
	}
	return out
}

func (hc *headlessCore) collectLiveErrors(dupErrors []error) []error {
	pipe := hc.pipeline()
	if pipe == nil {
		return nil
	}
	tree := pipe.tree
	ovErrs := hc.closingOverlayErrors
	if !hc.closed {
		ovErrs = collectOverlayLayoutErrors(tree)
	}
	var qDiag []error
	var winEntries []error
	var dropped int
	if hc.win != nil {
		qDiag = hc.win.input.queue.diagnostics
		winEntries = hc.win.errLedger.entries
		dropped += hc.win.errLedger.dropped
	}
	var appEntries []error
	if hc.app != nil {
		appEntries = hc.app.errLedger.entries
		dropped += hc.app.errLedger.dropped
	}
	n := len(tree.nodeErrors) + len(ovErrs) + len(dupErrors) + len(qDiag) + len(appEntries) + len(winEntries)
	if pipe.lastVerifyErr != nil {
		n++
	}
	if dropped > 0 {
		n++
	}
	if n == 0 {
		return nil
	}
	out := make([]error, 0, n)
	out = append(out, tree.nodeErrors...)
	out = append(out, ovErrs...)
	out = append(out, dupErrors...)
	out = append(out, qDiag...)
	if pipe.lastVerifyErr != nil {
		out = append(out, pipe.lastVerifyErr)
	}
	out = append(out, appEntries...)
	out = append(out, winEntries...)
	if dropped > 0 {
		out = append(out, fmt.Errorf("core: %d diagnostic error(s) dropped", dropped))
	}
	return out
}

func (hc *headlessCore) Errors() []error {
	if hc == nil {
		return nil
	}
	if hc.closedSnapshotReady {
		return slices.Clone(hc.closedErrors)
	}
	pipe := hc.pipeline()
	if pipe == nil {
		return nil
	}
	if hc.closed {
		return hc.collectLiveErrors(hc.closingDupErrors)
	}
	tree := pipe.tree
	if tree.ids.dirty {
		tree.rebuildIDIndex()
	}
	return hc.collectLiveErrors(tree.ids.duplicateErrors)
}

func (hc *headlessCore) EnableManualClock() {
	if hc.isClosed() {
		return
	}
	p := hc.win.pipeline
	p.manualClock = true
	if p.now.IsZero() {
		p.now = time.Unix(0, 0).UTC()
	}
	hc.win.timers.stopWallDriver()
}

func (hc *headlessCore) Inspect(id string) (corebridge.InspectInfo, error) {
	if hc.isClosed() {
		return corebridge.InspectInfo{}, errHeadlessClosed
	}
	nid, err := hc.win.pipeline.tree.lookupByID(id)
	if err != nil {
		return corebridge.InspectInfo{}, err
	}
	return hc.win.inspectNode(nid)
}

func (hc *headlessCore) InspectPath(path string) (corebridge.InspectInfo, error) {
	if hc.isClosed() {
		return corebridge.InspectInfo{}, errHeadlessClosed
	}
	nid, err := hc.win.pipeline.tree.lookupByPath(path)
	if err != nil {
		return corebridge.InspectInfo{}, err
	}
	return hc.win.inspectNode(nid)
}

func (hc *headlessCore) HitTest(x, y float32) (uint64, bool) {
	if hc.isClosed() {
		return 0, false
	}
	id, ok := hc.win.hitTest(Point{X: x, Y: y})
	return uint64(id), ok
}

func mapBridgePointerToCore(in corebridge.PointerInput) PointerEvent {
	return PointerEvent{
		Phase:       mapBridgePointerPhase(in.Phase),
		Type:        mapBridgePointerType(in.Type),
		Primary:     in.Primary,
		Button:      mapBridgePointerButton(in.Button),
		Buttons:     mapBridgePointerButtons(in.Buttons),
		Eraser:      in.Eraser,
		Modifiers:   mapBridgeModifiers(in.Modifiers),
		PointerID:   PointerID(in.PointerID),
		Clicks:      in.Clicks,
		Position:    Point{X: in.PositionX, Y: in.PositionY},
		Pressure:    in.Pressure,
		TiltX:       in.TiltX,
		TiltY:       in.TiltY,
		Twist:       in.Twist,
		ContactSize: Size{Width: in.ContactW, Height: in.ContactH},
	}
}

func mapBridgePointerPhase(p uint8) PointerPhase {
	switch p {
	case corebridge.PointerPhaseMove:
		return PointerMove
	case corebridge.PointerPhaseDown:
		return PointerDown
	case corebridge.PointerPhaseUp:
		return PointerUp
	case corebridge.PointerPhaseEnter:
		return PointerEnter
	case corebridge.PointerPhaseLeave:
		return PointerLeave
	case corebridge.PointerPhaseCancel:
		return PointerCancel
	default:
		return 0
	}
}

func mapBridgePointerType(t uint8) PointerType {
	switch t {
	case corebridge.PointerTypeMouse:
		return PointerMouse
	case corebridge.PointerTypeTouch:
		return PointerTouch
	case corebridge.PointerTypePen:
		return PointerPen
	default:
		// core.PointerMouse is 0, so map unknown bridge values to an out-of-range sentinel.
		return PointerType(0xFF)
	}
}

func mapBridgePointerButton(b uint8) PointerButton {
	switch b {
	case corebridge.PointerButtonNone:
		return PointerButtonNone
	case corebridge.PointerButtonPrimary:
		return PointerButtonPrimary
	case corebridge.PointerButtonSecondary:
		return PointerButtonSecondary
	case corebridge.PointerButtonMiddle:
		return PointerButtonMiddle
	case corebridge.PointerButtonBack:
		return PointerButtonBack
	case corebridge.PointerButtonForward:
		return PointerButtonForward
	default:
		return PointerButton(0xFF)
	}
}

func mapBridgePointerButtons(mask uint8) PointerButtons {
	var out PointerButtons
	if mask&corebridge.PointerButtonsPrimary != 0 {
		out |= PointerButtonsPrimary
	}
	if mask&corebridge.PointerButtonsSecondary != 0 {
		out |= PointerButtonsSecondary
	}
	if mask&corebridge.PointerButtonsMiddle != 0 {
		out |= PointerButtonsMiddle
	}
	if mask&corebridge.PointerButtonsBack != 0 {
		out |= PointerButtonsBack
	}
	if mask&corebridge.PointerButtonsForward != 0 {
		out |= PointerButtonsForward
	}
	return out
}

func mapBridgeModifiers(mask uint8) Modifiers {
	var out Modifiers
	if mask&corebridge.ModifierShift != 0 {
		out |= ModifierShift
	}
	if mask&corebridge.ModifierControl != 0 {
		out |= ModifierControl
	}
	if mask&corebridge.ModifierAlt != 0 {
		out |= ModifierAlt
	}
	if mask&corebridge.ModifierCommand != 0 {
		out |= ModifierCommand
	}
	return out
}

func (hc *headlessCore) SendPointer(ev corebridge.PointerInput) {
	if hc.isClosed() {
		return
	}
	hc.win.sendPointer(mapBridgePointerToCore(ev))
}

func (hc *headlessCore) SendKey(ev corebridge.KeyInput) {
	if hc.isClosed() {
		return
	}
	hc.win.sendKey(KeyEvent{
		Key:       KeyName(ev.Key),
		Text:      ev.Text,
		Modifiers: mapBridgeModifiers(ev.Modifiers),
		Repeat:    ev.Repeat,
	})
}

func (hc *headlessCore) SendText(text string) {
	if hc.isClosed() {
		return
	}
	hc.win.sendText(text)
}

func (hc *headlessCore) TypeText(s string) {
	if hc.isClosed() || s == "" {
		return
	}
	if !utf8.ValidString(s) {
		hc.win.sendText(s)
		return
	}
	text.ForEachGrapheme(s, func(start, end int) bool {
		if hc.isClosed() {
			return false
		}
		hc.win.sendText(s[start:end])
		return true
	})
}

func (hc *headlessCore) fieldTextForNode(id NodeID) (text string, caret, anchor int, ok bool) {
	n := hc.win.pipeline.tree.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 || n.kind != kindEditableText || n.cold == nil || n.cold.editable == nil {
		return "", 0, 0, false
	}
	ec := n.cold.editable
	if ec.redacted || n.flags&flagRedacted != 0 || editableIsSecure(n) || ec.state == nil {
		return "", 0, 0, false
	}
	doc := ec.frameDocView()
	return doc.text, doc.sel.Focus, doc.sel.Anchor, true
}

func (hc *headlessCore) FieldText(id string) (text string, caret, anchor int, ok bool) {
	if hc.isClosed() {
		return "", 0, 0, false
	}
	nid, err := hc.win.pipeline.tree.lookupByID(id)
	if err != nil {
		return "", 0, 0, false
	}
	return hc.fieldTextForNode(nid)
}

func (hc *headlessCore) FieldTextPath(path string) (text string, caret, anchor int, ok bool) {
	if hc.isClosed() {
		return "", 0, 0, false
	}
	nid, err := hc.win.pipeline.tree.lookupByPath(path)
	if err != nil {
		return "", 0, 0, false
	}
	return hc.fieldTextForNode(nid)
}

func (hc *headlessCore) SendWheel(ev corebridge.WheelInput) {
	if hc.isClosed() {
		return
	}
	hc.win.sendWheel(WheelEvent{
		Position:  Point{X: ev.PositionX, Y: ev.PositionY},
		Delta:     Point{X: ev.DeltaX, Y: ev.DeltaY},
		Modifiers: mapBridgeModifiers(ev.Modifiers),
	})
}

func (hc *headlessCore) liveTree() *treeStore {
	if hc.isClosed() || hc.win.pipeline == nil {
		return nil
	}
	return hc.win.pipeline.tree
}

func (hc *headlessCore) FocusOrder() []uint64 {
	t := hc.liveTree()
	if t == nil {
		return nil
	}
	var buf [32]NodeID
	stops := collectEligibleTabStops(t, buf[:0])
	if len(stops) == 0 {
		return nil
	}
	out := make([]uint64, len(stops))
	for i, id := range stops {
		out[i] = uint64(id)
	}
	return out
}

func (hc *headlessCore) SetWindowActive(active bool) {
	if hc.isClosed() {
		return
	}
	if active {
		if st := hc.win.modalBlock(); st.blocked() {
			checkWindowStateWriteAllowed(hc.app, hc.win.pipeline, "Window.setActive")
			hc.win.bounceModalBlock(st, false)
			return
		}
	}
	hc.win.setActive(active)
}

func (hc *headlessCore) FocusedNode() uint64 {
	if hc.isClosed() {
		return 0
	}
	return uint64(hc.win.focus.nodeID)
}

func (hc *headlessCore) FocusVisible() bool {
	if hc.isClosed() {
		return false
	}
	return hc.win.focus.focusVisible
}

func (hc *headlessCore) ModalActive() bool {
	if hc.isClosed() || hc.win.pipeline == nil {
		return false
	}
	return activeModalNode(hc.win.pipeline.tree) != nil
}

func (hc *headlessCore) Blocked() bool {
	if hc.isClosed() {
		return false
	}
	return hc.win.isModalBlocked()
}

func (hc *headlessCore) Focus(id uint64) {
	if hc.isClosed() {
		return
	}
	checkWindowStateWriteAllowed(hc.app, hc.win.pipeline, "Window.Focus")
	hc.win.requestFocusNode(NodeID(id))
}

func (hc *headlessCore) Blur() {
	if hc.isClosed() {
		return
	}
	checkWindowStateWriteAllowed(hc.app, hc.win.pipeline, "Window.Blur")
	hc.win.requestBlur()
}

func (hc *headlessCore) isInNonSettleableContext() bool {
	return hc != nil && hc.win != nil && hc.win.isEngineBusyForSideEffects()
}

func (hc *headlessCore) hasPendingWorkIgnoringTimers() bool {
	if hc.isClosed() {
		return false
	}
	p := hc.win.pipeline
	return hc.app.hasPendingPostWork() ||
		hc.app.hasPendingExternalPostOrDraining() ||
		p.hasPendingLifecycleWork() ||
		p.hasUnsettledFrameWork() ||
		(p.manualClock && p.needsAnimationFrame()) ||
		hc.win.input.canDrainPendingInputs() ||
		hc.win.hasPendingWindowSideEffects()
}

func (hc *headlessCore) hasPendingSettleWork() bool {
	if hc.isClosed() {
		return false
	}
	return hc.hasPendingWorkIgnoringTimers() || hc.win.hasDueOrPendingTimerWork()
}

func (hc *headlessCore) settleAfterTimerLimit(limitNow time.Time, mask timerLimitMask, framesLeft *int) (aborted bool) {
	win := hc.win
	pipe := win.pipeline
	for {
		if !win.drainAppWork() {
			return false
		}
		win.discardDueByMask(limitNow, mask)
		if hc.isClosed() || !hc.hasPendingWorkIgnoringTimers() {
			return false
		}
		if *framesLeft <= 0 {
			win.reportWindowError(fmt.Errorf("core: Settle exceeded maximum of %d frames", maxHeadlessSettleFrames))
			return true
		}
		*framesLeft--
		var zero timerBudgets
		_, _ = pipe.runFrameWithTimerBudget(&zero, true)
		if !hc.isClosed() {
			win.discardDueByMask(limitNow, mask)
		}
	}
}

func (hc *headlessCore) drainReadyAppWorkBounded() (alive, exhausted bool) {
	win := hc.win
	for range maxHeadlessSettleFrames {
		if !win.drainAppWork() {
			return false, false
		}
		if hc.isClosed() {
			return false, false
		}
		if !hc.app.hasPendingPostWork() && !hc.app.hasPendingExternalPostOrDraining() {
			return true, false
		}
	}
	if hc.isClosed() {
		return false, false
	}
	if hc.app.hasPendingPostWork() || hc.app.hasPendingExternalPostOrDraining() {
		win.reportWindowError(fmt.Errorf("%w (%d)", errHeadlessSettleDrainExceeded, maxHeadlessSettleFrames))
		return true, true
	}
	return true, false
}

func (hc *headlessCore) settleAtCurrentNowWithBudget(remaining *timerBudgets, framesLeft *int) (hitLimit, aborted bool) {
	win := hc.win
	pipe := win.pipeline
	win.timers.lastWallHitLimitAt = time.Time{}
	win.timers.lastWallHitLimitMask = 0
	for {
		alive, exhausted := hc.drainReadyAppWorkBounded()
		if !alive || hc.isClosed() {
			return false, false
		}
		if exhausted {
			return false, true
		}
		if mask := win.timers.lastWallHitLimitMask; mask != 0 {
			limitNow := win.timers.lastWallHitLimitAt
			win.timers.lastWallHitLimitAt = time.Time{}
			win.timers.lastWallHitLimitMask = 0
			return true, hc.settleAfterTimerLimit(limitNow, mask, framesLeft)
		}
		if !hc.hasPendingSettleWork() {
			return false, false
		}
		if *framesLeft <= 0 {
			win.reportWindowError(fmt.Errorf("core: Settle exceeded maximum of %d frames", maxHeadlessSettleFrames))
			return false, true
		}
		*framesLeft--
		if hitMask, limitNow := pipe.runFrameWithTimerBudget(remaining, false); hitMask != 0 {
			if hc.isClosed() {
				return true, false
			}
			return true, hc.settleAfterTimerLimit(limitNow, hitMask, framesLeft)
		}
	}
}

func (hc *headlessCore) settleAtCurrentNow(remaining *timerBudgets) (hitLimit, aborted bool) {
	framesLeft := maxHeadlessSettleFrames
	return hc.settleAtCurrentNowWithBudget(remaining, &framesLeft)
}

func (hc *headlessCore) hasPendingAsyncWork() bool {
	return !hc.isClosed() && hc.win.pendingAsyncTaskCount() > 0
}

func (hc *headlessCore) armSettleTimer(timeout time.Duration) *time.Timer {
	if hc.settleTimer == nil {
		hc.settleTimer = time.NewTimer(timeout)
		return hc.settleTimer
	}
	hc.settleTimer.Reset(timeout)
	return hc.settleTimer
}

func (hc *headlessCore) stopSettleTimer() {
	if hc.settleTimer != nil {
		hc.settleTimer.Stop()
	}
}

func (hc *headlessCore) closeSettleTimer() {
	if hc.settleTimer != nil {
		hc.settleTimer.Stop()
		hc.settleTimer = nil
	}
}

func (hc *headlessCore) checkSettleContextAllowed() {
	p := hc.win.pipeline
	checkFrameStartAllowed(hc.app, p, "Window.Settle")
	if hc.isInNonSettleableContext() {
		panic(lifecyclePhaseError{op: "Window.Settle", phase: "non-settleable context"})
	}
}

func (hc *headlessCore) SettleSync() {
	if hc.isClosed() {
		return
	}
	hc.checkSettleContextAllowed()
	budgets := defaultTurnTimerBudgets()
	framesLeft := maxHeadlessSettleFrames
	hc.settleAtCurrentNowWithBudget(&budgets, &framesLeft)
}

func (hc *headlessCore) settleAsyncDone(hitLimit, aborted bool) bool {
	return hitLimit || aborted || hc.isClosed() || !hc.hasPendingAsyncWork()
}

func (hc *headlessCore) Settle() {
	if hc.isClosed() {
		return
	}
	hc.checkSettleContextAllowed()
	budgets := defaultTurnTimerBudgets()
	framesLeft := maxHeadlessSettleFrames
	hitLimit, aborted := hc.settleAtCurrentNowWithBudget(&budgets, &framesLeft)
	if hc.settleAsyncDone(hitLimit, aborted) {
		return
	}
	timeout := hc.settleAsyncTimeout
	if timeout <= 0 {
		timeout = defaultHeadlessSettleAsyncTimeout
	}
	timer := hc.armSettleTimer(timeout)
	defer hc.stopSettleTimer()

	wakeCh := hc.app.extWakeCh
	closedCh := hc.app.closedCh
	for !hc.isClosed() && hc.hasPendingAsyncWork() {
		if hc.hasPendingSettleWork() {
			hitLimit, aborted = hc.settleAtCurrentNowWithBudget(&budgets, &framesLeft)
			if hc.settleAsyncDone(hitLimit, aborted) {
				return
			}
		}
		select {
		case <-wakeCh:
			hitLimit, aborted = hc.settleAtCurrentNowWithBudget(&budgets, &framesLeft)
			if hitLimit || aborted {
				return
			}
		case <-closedCh:
			return
		case <-timer.C:
			hitLimit, aborted = hc.settleAtCurrentNowWithBudget(&budgets, &framesLeft)
			if hc.settleAsyncDone(hitLimit, aborted) {
				return
			}
			hc.win.reportWindowError(fmt.Errorf("%w (%v)", errHeadlessSettleTimeout, timeout))
			return
		}
	}
}

func (hc *headlessCore) Advance(d time.Duration) {
	if hc.isClosed() {
		return
	}
	win := hc.win
	pipe := win.pipeline
	checkFrameStartAllowed(hc.app, pipe, "Window.Advance")
	if hc.isInNonSettleableContext() {
		panic(lifecyclePhaseError{op: "Window.Advance", phase: "non-settleable context"})
	}
	if !pipe.manualClock {
		return
	}
	if d < 0 {
		win.reportWindowError(fmt.Errorf("%w: negative Advance duration %v", ErrInvalidInput, d))
		return
	}
	app := win.app
	if app != nil {
		app.frameTurnDepth++
	}
	completed := false
	defer func() {
		if app != nil {
			app.frameTurnDepth--
			if completed {
				app.flushDirtyCursors()
			} else {
				app.wakeWindowsWithPendingSideEffectsSafe()
			}
		}
	}()
	hc.advanceBody(win, pipe, d)
	completed = true
}

func (hc *headlessCore) shouldStopAdvance() bool {
	return hc.isClosed() || !hc.app.isAlive()
}

func (hc *headlessCore) advanceBody(win *Window, pipe *framePipeline, d time.Duration) {
	if !win.drainAppWork() {
		return
	}
	target := pipe.now.Add(d)
	remaining := defaultAdvanceTimerBudgets()
	if hc.hasPendingWorkIgnoringTimers() || win.hasPendingDeferredTimerWork() {
		hit, aborted := hc.settleAtCurrentNow(&remaining)
		if hit || aborted || hc.shouldStopAdvance() {
			return
		}
	}
	for {
		nextAt, ok := win.timers.peekNextAt()
		if !ok || nextAt.After(target) {
			break
		}
		stepAt := nextAt
		if stepAt.Before(pipe.now) {
			stepAt = pipe.now
		}
		pipe.now = stepAt
		hitMask := win.drainPendingDeferredTimerWork(stepAt, &remaining)
		if hitMask == 0 && !hc.shouldStopAdvance() && win.hasDueTimersNow() {
			hitMask = win.drainDueTimers(stepAt, &remaining)
		}
		if hitMask != 0 {
			if !hc.shouldStopAdvance() {
				framesLeft := maxHeadlessSettleFrames
				hc.settleAfterTimerLimit(stepAt, hitMask, &framesLeft)
			}
			return
		}
		if hc.shouldStopAdvance() {
			return
		}
		if hc.hasPendingSettleWork() {
			hit, aborted := hc.settleAtCurrentNow(&remaining)
			if hit || aborted || hc.shouldStopAdvance() {
				return
			}
		}
	}
	if hc.shouldStopAdvance() {
		return
	}
	if target.After(pipe.now) {
		pipe.now = target
	}
	if hc.hasPendingSettleWork() {
		hc.settleAtCurrentNow(&remaining)
	}
}

func (hc *headlessCore) Animating() bool {
	if hc.isClosed() {
		return false
	}
	return hc.win.animating()
}

func (hc *headlessCore) Counters() corebridge.FrameCounters {
	pipe := hc.pipeline()
	if pipe == nil {
		return corebridge.FrameCounters{}
	}
	return pipe.counters
}

func (hc *headlessCore) VerifyIncremental() error {
	if hc.isClosed() {
		return errHeadlessClosed
	}
	p := hc.win.pipeline
	if p.lastVerifyErr != nil {
		return p.lastVerifyErr
	}
	if hc.app.isBusyOrPending() ||
		hc.isInNonSettleableContext() ||
		p.hasPendingLifecycleWork() ||
		p.hasUnsettledFrameWork() ||
		hc.win.input.hasPendingWork() ||
		hc.win.hasPendingWindowSideEffects() {
		return errVerifyIncrementalPendingWork
	}
	preTree := clonePreFrameTree(p.tree)
	now := p.oracleNow()
	scrollbarNow := now
	if p.scrollbar.hasLastPaintNow {
		scrollbarNow = p.scrollbar.lastPaintNow
	}
	return p.verifyFrameAgainstOracleFull(p.rootEl, p.viewWidth, p.viewHeight, normalizeScale(p.viewScale), now, scrollbarNow, preTree, nil, false, nil, nil, p.resolveIdleMainTextSelection(), true, p.pendingBindingsSync)
}

func (hc *headlessCore) SemanticTree() any {
	t := hc.liveTree()
	if t == nil {
		return nil
	}
	return t.sem.tree
}

func (hc *headlessCore) AccessibilityTree() *corebridge.AccessibilityNode {
	t := hc.liveTree()
	if t == nil {
		return nil
	}
	return projectAXToBridge(t.ensureAXExported())
}

func (hc *headlessCore) Announcements() []corebridge.Announcement {
	if hc.isClosed() || len(hc.win.announcements) == 0 {
		return nil
	}
	out := make([]corebridge.Announcement, len(hc.win.announcements))
	for i, a := range hc.win.announcements {
		out[i] = corebridge.Announcement{
			Text:       a.Text,
			Politeness: mapLivePolitenessToBridge(a.Politeness),
		}
	}
	return out
}

func (hc *headlessCore) ClearAnnouncements() {
	if hc.isClosed() {
		return
	}
	hc.win.clearAnnouncements()
}

func (hc *headlessCore) Cursor() uint8 {
	if hc.isClosed() {
		return 0
	}
	return mapBridgeCursor(hc.win.cursor.committed)
}

func (hc *headlessCore) Title() string {
	if hc.isClosed() {
		return ""
	}
	return hc.win.Title()
}

func (hc *headlessCore) SetTitle(title string) {
	if hc.isClosed() {
		return
	}
	hc.win.SetTitle(title)
}

func (hc *headlessCore) Size() (width, height float32) {
	if hc.isClosed() {
		return 0, 0
	}
	s := hc.win.Size()
	return s.Width, s.Height
}

func (hc *headlessCore) MinSize() (width, height float32) {
	if hc.isClosed() {
		return 0, 0
	}
	s := hc.win.MinSize()
	return s.Width, s.Height
}

func (hc *headlessCore) MaxSize() (width, height float32) {
	if hc.isClosed() {
		return 0, 0
	}
	s := hc.win.MaxSize()
	return s.Width, s.Height
}

func (hc *headlessCore) SetSizeLimits(minW, minH, maxW, maxH float32) {
	if hc.isClosed() {
		return
	}
	hc.win.SetSizeLimits(Size{Width: minW, Height: minH}, Size{Width: maxW, Height: maxH})
}

func (hc *headlessCore) WindowInsets() corebridge.WindowInsets {
	if hc.isClosed() {
		return corebridge.WindowInsets{}
	}
	return toBridgeWindowInsets(hc.win.Insets())
}

func (hc *headlessCore) SetWindowInsets(in corebridge.WindowInsets) {
	if hc.isClosed() {
		return
	}
	hc.win.applyWindowInsets(fromBridgeWindowInsets(in))
}

func (hc *headlessCore) SetWindowState(state uint8) {
	if hc.isClosed() {
		return
	}
	hc.win.setHeadlessWindowState(WindowState(state))
}

func clipboardSnapshotFromBridgeDTO(data corebridge.ClipboardDataDTO) (clipboardSnapshot, error) {
	var files []FileHandle
	var entries []clipboardFileEntry
	virtualTotal := 0
	for _, f := range data.Files {
		if f.Path != "" {
			entries = append(entries, clipboardFileEntry{path: f.Path})
			files = append(files, LocalFile(f.Path))
			continue
		}
		if len(f.Data) > maxClipboardVirtualFileBytes-virtualTotal {
			return clipboardSnapshot{}, ErrDataTooLarge
		}
		virtualTotal += len(f.Data)
		cloned := slices.Clone(f.Data)
		entries = append(entries, clipboardFileEntry{
			name:     f.Name,
			mimeType: f.MIMEType,
			data:     cloned,
		})
		files = append(files, &memFileHandle{
			name:     f.Name,
			mimeType: f.MIMEType,
			data:     cloned,
		})
	}
	pkg := DataPackage{
		Text:      data.Text,
		hasText:   data.HasText || data.Text != "",
		HTML:      data.HTML,
		Image:     data.Image,
		URLs:      data.URLs,
		Files:     files,
		Custom:    data.Custom,
		Sensitive: data.Sensitive,
	}
	prep, err := prepareDataPackage(pkg)
	if err != nil {
		return clipboardSnapshot{}, err
	}
	return snapshotFromPrepared(prep, entries), nil
}

func clipboardSnapshotToBridgeDTO(s clipboardSnapshot) corebridge.ClipboardDataDTO {
	out := corebridge.ClipboardDataDTO{
		Text:      s.text,
		HasText:   s.hasText || s.text != "",
		HTML:      s.html,
		Image:     cloneClipboardImage(s.image),
		URLs:      slices.Clone(s.urls),
		Custom:    cloneNonEmptyCustomMap(s.custom),
		Sensitive: s.sensitive,
	}
	if len(s.files) > 0 {
		out.Files = make([]corebridge.ClipboardFileDTO, len(s.files))
		for i, f := range s.files {
			out.Files[i] = corebridge.ClipboardFileDTO{
				Path:     f.path,
				Name:     f.name,
				MIMEType: f.mimeType,
				Data:     slices.Clone(f.data),
			}
		}
	}
	return out
}

func (hc *headlessCore) checkClipboardWriteAllowed(op string) bool {
	if hc == nil {
		return false
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), op)
	return !hc.isClosed()
}

func (hc *headlessCore) SetClipboardData(data corebridge.ClipboardDataDTO) error {
	if !hc.checkClipboardWriteAllowed("Headless.SetClipboardData") {
		return errHeadlessClosed
	}
	snap, err := clipboardSnapshotFromBridgeDTO(data)
	if err != nil {
		return err
	}
	hc.app.clipboard.ensureMem(hc.app).setExternal(snap)
	hc.app.notifyClipboardChange()
	return nil
}

func (hc *headlessCore) ClipboardData() corebridge.ClipboardDataDTO {
	if hc == nil {
		return corebridge.ClipboardDataDTO{}
	}
	checkPeekAllowed(hc.app, "Headless.ClipboardData")
	if hc.isClosed() || hc.app.clipboard.mem == nil {
		return corebridge.ClipboardDataDTO{}
	}
	return clipboardSnapshotToBridgeDTO(hc.app.clipboard.mem.confirmed)
}

func (hc *headlessCore) ClearClipboardExternal() {
	if !hc.checkClipboardWriteAllowed("Headless.ClearClipboardExternal") {
		return
	}
	hc.app.clipboard.ensureMem(hc.app).clearExternal()
	hc.app.notifyClipboardChange()
}

func (hc *headlessCore) SetClipboardWriteError(err error) {
	if !hc.checkClipboardWriteAllowed("Headless.SetClipboardWriteError") {
		return
	}
	hc.app.clipboard.ensureMem(hc.app).writeErr = err
}

func (hc *headlessCore) EnableAsyncClipboardMode(enabled bool) {
	if !hc.checkClipboardWriteAllowed("Headless.EnableAsyncClipboardMode") {
		return
	}
	hc.app.clipboard.ensureMem(hc.app).setAsyncMode(enabled)
}

func (hc *headlessCore) SettleAsyncClipboardWrite(err error) bool {
	if !hc.checkClipboardWriteAllowed("Headless.SettleAsyncClipboardWrite") || hc.app.clipboard.mem == nil {
		return false
	}
	return hc.app.clipboard.mem.settleAsyncWrite(err)
}

func (hc *headlessCore) Actions() []corebridge.AgentActionInfo {
	if hc == nil {
		return nil
	}
	if hc.app != nil {
		hc.app.checkUIThread("Headless.Actions")
	}
	if hc.isClosed() {
		return nil
	}
	return collectActiveBridgeActions(hc.app, "Headless.Actions", corebridge.AgentCapSensitive)
}

func (hc *headlessCore) PerformAction(id, action, value string) bool {
	if hc == nil {
		return false
	}
	if hc.app != nil {
		hc.app.checkUIThread("Headless.PerformAction")
	}
	if hc.isClosed() {
		return false
	}
	return hc.win.performSemanticAction(id, action, value)
}

func fromBridgeCapabilitySupport(v uint8) CapabilitySupport {
	switch v {
	case uint8(CapabilitySupported):
		return CapabilitySupported
	case uint8(CapabilityRequiresPackage):
		return CapabilityRequiresPackage
	default:
		return CapabilityUnsupported
	}
}

func fromBridgeActivationKind(v uint8) (ActivationKind, bool) {
	if v > uint8(ActivationSecondInstance) {
		return ActivationLaunch, false
	}
	switch v {
	case uint8(ActivationReopen):
		return ActivationReopen, true
	case uint8(ActivationFiles):
		return ActivationFiles, true
	case uint8(ActivationURL):
		return ActivationURL, true
	case uint8(ActivationNotification):
		return ActivationNotification, true
	case uint8(ActivationShortcut):
		return ActivationShortcut, true
	case uint8(ActivationSecondInstance):
		return ActivationSecondInstance, true
	default:
		return ActivationLaunch, true
	}
}

func toBridgeNotificationUrgency(u NotificationUrgency) uint8 {
	switch u {
	case NotificationUrgencyNormal:
		return uint8(NotificationUrgencyNormal)
	case NotificationUrgencyCritical:
		return uint8(NotificationUrgencyCritical)
	default:
		return uint8(NotificationUrgencyLow)
	}
}

func toBridgeNotificationPresentation(p NotificationPresentation) uint8 {
	switch p {
	case NotificationPresentationBanner:
		return uint8(NotificationPresentationBanner)
	case NotificationPresentationSilent:
		return uint8(NotificationPresentationSilent)
	default:
		return uint8(NotificationPresentationDefault)
	}
}

func fromBridgePermissionKind(v uint8) PermissionKind {
	switch v {
	case uint8(PermissionNotifications):
		return PermissionNotifications
	default:
		return PermissionKind(v)
	}
}

func fromBridgePermissionStatus(v uint8) PermissionStatus {
	switch v {
	case uint8(PermissionNotDetermined):
		return PermissionNotDetermined
	case uint8(PermissionGranted):
		return PermissionGranted
	case uint8(PermissionDenied):
		return PermissionDenied
	case uint8(PermissionUnsupported):
		return PermissionUnsupported
	default:
		return PermissionUnknown
	}
}

func (hc *headlessCore) checkHeadlessAsyncWriteAllowed(op string) bool {
	if hc == nil {
		return false
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), op)
	return !hc.isClosed() && hc.app != nil && hc.app.canAcceptWindow()
}

func (hc *headlessCore) checkHeadlessAsyncReadAllowed(op string) bool {
	if hc == nil {
		return false
	}
	checkPeekAllowed(hc.app, op)
	return !hc.isClosed() && hc.app != nil
}

func (hc *headlessCore) SetShareSupport(support uint8) {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.SetShareSupport") {
		return
	}
	hc.app.ensureSysOps().ensureHeadlessAsync().shareSupport = fromBridgeCapabilitySupport(support)
}

func (hc *headlessCore) OpenedTargets() []corebridge.OpenedTargetDTO {
	if !hc.checkHeadlessAsyncReadAllowed("Headless.OpenedTargets") {
		return nil
	}
	s := hc.app.sysOps.Load()
	if s == nil || s.headlessAsync == nil || len(s.headlessAsync.openedTargets) == 0 {
		return nil
	}
	src := s.headlessAsync.openedTargets
	out := make([]corebridge.OpenedTargetDTO, len(src))
	for i := range src {
		rec := &src[i]
		dto := corebridge.OpenedTargetDTO{
			Kind: rec.kind,
			URL:  rec.url,
			Path: rec.path,
		}
		if rec.kind == "share" {
			data := corebridge.ClipboardDataDTO{
				Text:    rec.text,
				HasText: rec.hasText,
				HTML:    rec.html,
				Image:   cloneClipboardImage(rec.image),
				URLs:    slices.Clone(rec.urls),
			}
			if len(rec.files) > 0 {
				data.Files = make([]corebridge.ClipboardFileDTO, len(rec.files))
				for j, f := range rec.files {
					data.Files[j] = corebridge.ClipboardFileDTO{
						Path:     f.path,
						Name:     f.name,
						MIMEType: f.mimeType,
						Data:     slices.Clone(f.data),
					}
				}
			}
			dto.Data = data
		}
		out[i] = dto
	}
	return out
}

func (hc *headlessCore) ClearOpenedTargets() {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.ClearOpenedTargets") {
		return
	}
	if s := hc.app.sysOps.Load(); s != nil && s.headlessAsync != nil {
		s.headlessAsync.clearOpenedTargets()
	}
}

func (hc *headlessCore) Activate(dto corebridge.ActivationEventDTO) bool {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.Activate") {
		return false
	}
	kind, ok := fromBridgeActivationKind(dto.Kind)
	if !ok {
		return false
	}
	var files []FileHandle
	if len(dto.Files) > 0 {
		files = make([]FileHandle, 0, len(dto.Files))
		for _, raw := range dto.Files {
			fh, ok := raw.(FileHandle)
			if !ok || isNilFileHandle(fh) {
				return false
			}
			files = append(files, fh)
		}
	}
	ev := ActivationEvent{
		Kind:              kind,
		HasVisibleWindows: dto.HasVisibleWindows,
		URL:               dto.URL,
		ShortcutID:        dto.ShortcutID,
		Arguments:         slices.Clone(dto.Arguments),
		WorkingDirectory:  dto.WorkingDirectory,
		ActivationToken:   dto.ActivationToken,
	}
	if dto.Notification != nil {
		ev.Notification = &NotificationResponse{
			ID:        dto.Notification.ID,
			ActionID:  dto.Notification.ActionID,
			InputText: dto.Notification.InputText,
			Dismissed: dto.Notification.Dismissed,
		}
	}
	return hc.app.enqueueActivation(ev, files, nil)
}

func (hc *headlessCore) Notifications() []corebridge.NotificationDTO {
	if !hc.checkHeadlessAsyncReadAllowed("Headless.Notifications") {
		return nil
	}
	s := hc.app.sysOps.Load()
	if s == nil || s.headlessAsync == nil || len(s.headlessAsync.activeNotifs) == 0 {
		return nil
	}
	src := s.headlessAsync.activeNotifs
	out := make([]corebridge.NotificationDTO, len(src))
	for i := range src {
		rec := &src[i]
		var acts []corebridge.NotificationActionDTO
		if len(rec.actions) > 0 {
			acts = make([]corebridge.NotificationActionDTO, len(rec.actions))
			for j, a := range rec.actions {
				acts[j] = corebridge.NotificationActionDTO{
					ID:                   a.ID,
					Label:                a.Label,
					TextInputPlaceholder: a.TextInputPlaceholder,
					Destructive:          a.Destructive,
				}
			}
		}
		out[i] = corebridge.NotificationDTO{
			ID:           rec.id,
			Title:        rec.title,
			Body:         rec.body,
			Subtitle:     rec.subtitle,
			Group:        rec.group,
			Urgency:      toBridgeNotificationUrgency(rec.urgency),
			Presentation: toBridgeNotificationPresentation(rec.presentation),
			Silent:       rec.silent,
			Sound:        rec.sound,
			Icon:         cloneClipboardImage(rec.icon),
			Actions:      acts,
		}
	}
	return out
}

func (hc *headlessCore) ClearNotifications() {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.ClearNotifications") {
		return
	}
	if s := hc.app.sysOps.Load(); s != nil && s.headlessAsync != nil {
		s.headlessAsync.clearNotifications()
	}
}

func (hc *headlessCore) triggerNotificationAction(op, id, actionID, inputText string) {
	if !hc.checkHeadlessAsyncWriteAllowed(op) {
		return
	}
	if strings.TrimSpace(id) == "" || containsNUL(id, actionID, inputText) {
		return
	}
	if s := hc.app.sysOps.Load(); s != nil {
		hc.app.cancelPendingNotification(s, id)
		if s.headlessAsync != nil {
			s.headlessAsync.removeNotification(id)
		}
	}
	hc.app.enqueueActivation(ActivationEvent{
		Kind: ActivationNotification,
		Notification: &NotificationResponse{
			ID:        id,
			ActionID:  actionID,
			InputText: inputText,
		},
	}, nil, nil)
}

func (hc *headlessCore) ClickNotification(id string) {
	hc.triggerNotificationAction("Headless.ClickNotification", id, "", "")
}

func (hc *headlessCore) TriggerNotificationAction(id, actionID, inputText string) {
	hc.triggerNotificationAction("Headless.TriggerNotificationAction", id, actionID, inputText)
}

func (hc *headlessCore) DismissNotificationEvent(id string) {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.DismissNotificationEvent") {
		return
	}
	if strings.TrimSpace(id) == "" || containsNUL(id) {
		return
	}
	if s := hc.app.sysOps.Load(); s != nil {
		hc.app.cancelPendingNotification(s, id)
		if s.headlessAsync != nil {
			s.headlessAsync.removeNotification(id)
		}
	}
	hc.app.enqueueActivation(ActivationEvent{
		Kind: ActivationNotification,
		Notification: &NotificationResponse{
			ID:        id,
			Dismissed: true,
		},
	}, nil, nil)
}

func (hc *headlessCore) SetPermissionStatus(kind, status uint8) {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.SetPermissionStatus") {
		return
	}
	hc.app.ensureSysOps().ensureHeadlessAsync().setPermissionStatus(
		fromBridgePermissionKind(kind),
		fromBridgePermissionStatus(status),
	)
}

func (hc *headlessCore) SetPermissionRequestResult(kind, status uint8) {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.SetPermissionRequestResult") {
		return
	}
	hc.app.ensureSysOps().ensureHeadlessAsync().setPermissionRequestResult(
		fromBridgePermissionKind(kind),
		fromBridgePermissionStatus(status),
	)
}

func (hc *headlessCore) PermissionSettingsOpened() []uint8 {
	if !hc.checkHeadlessAsyncReadAllowed("Headless.PermissionSettingsOpened") {
		return nil
	}
	s := hc.app.sysOps.Load()
	if s == nil || s.headlessAsync == nil || len(s.headlessAsync.settingsOpened) == 0 {
		return nil
	}
	src := s.headlessAsync.settingsOpened
	out := make([]uint8, len(src))
	// OpenPermissionSettings only records valid PermissionKind values
	// (currently PermissionNotifications == 0); emit the explicit wire code.
	for i := range src {
		out[i] = uint8(PermissionNotifications)
	}
	return out
}

func decodeBridgeIMEClauses(clauses []corebridge.IMEClauseDTO) []platform.PreeditClause {
	if len(clauses) == 0 {
		return nil
	}
	converted := make([]platform.PreeditClause, len(clauses))
	for i, cl := range clauses {
		converted[i] = platform.PreeditClause{
			Start: cl.Start,
			End:   cl.End,
			Style: platform.PreeditClauseStyle(cl.Style),
		}
	}
	return converted
}

func (hc *headlessCore) SendPreedit(preeditText string, caret int) {
	if hc.isClosed() {
		return
	}
	hc.win.sendPreedit(preeditText, caret)
}

func (hc *headlessCore) SendPreeditWithClauses(preeditText string, selStart, selEnd int, clauses []corebridge.IMEClauseDTO) {
	if hc.isClosed() {
		return
	}
	hc.win.sendPreeditWithClauses(preeditText, selStart, selEnd, decodeBridgeIMEClauses(clauses))
}

func (hc *headlessCore) SendIMECommit(dto corebridge.IMECommitDTO) {
	if hc.isClosed() {
		return
	}
	ev := platform.IMECommitEvent{
		Session:         dto.Session,
		FromComposition: dto.FromComposition,
		DeleteBefore:    dto.DeleteBefore,
		DeleteAfter:     dto.DeleteAfter,
		HasReplaceRange: dto.HasReplaceRange,
		ReplaceStart:    dto.ReplaceStart,
		ReplaceEnd:      dto.ReplaceEnd,
		Text:            dto.Text,
		HasNextPreedit:  dto.HasNextPreedit,
	}
	if dto.HasNextPreedit {
		ev.NextPreedit = platform.PreeditEvent{
			Session:      dto.NextPreedit.Session,
			Text:         dto.NextPreedit.Text,
			SelStart:     dto.NextPreedit.SelStart,
			SelEnd:       dto.NextPreedit.SelEnd,
			HasSelection: dto.NextPreedit.HasSelection,
			Clauses:      decodeBridgeIMEClauses(dto.NextPreedit.Clauses),
		}
	}
	hc.win.sendIMECommit(ev)
}

func (hc *headlessCore) ReplaceText(start, end int, replacement string) {
	if hc.isClosed() {
		return
	}
	hc.win.sendReplaceText(start, end, replacement)
}

func (hc *headlessCore) SelectText(start, end int) {
	if hc.isClosed() {
		return
	}
	hc.win.sendSelectText(start, end)
}

func (hc *headlessCore) SetCommitCompositionOnBlur(commit bool) {
	if hc.isClosed() {
		return
	}
	hc.win.setCommitCompositionOnBlur(commit)
}

func (hc *headlessCore) SetIMECaptureHook(onSet func(ti *corebridge.IMETextInputDTO), onCommit func(session uint64)) {
	if hc.isClosed() {
		return
	}
	if onSet == nil && onCommit == nil {
		hc.win.setIMECaptureHook(nil)
		return
	}
	if onCommit != nil {
		sink := &bridgeIMECommitSink{onCommit: onCommit}
		sink.onSet = onSet
		hc.win.setIMECaptureHook(sink)
		return
	}
	hc.win.setIMECaptureHook(&bridgeIMESink{onSet: onSet})
}

func (hc *headlessCore) IMEState() (corebridge.IMEStateDTO, bool) {
	if hc.isClosed() {
		return corebridge.IMEStateDTO{MarkStart: -1, MarkEnd: -1}, false
	}
	return hc.win.imeStateDTO()
}

func (hc *headlessCore) QueryTextInputFocused(id string) bool {
	if hc.isClosed() {
		return false
	}
	return hc.win.imeTextInputFocused(id)
}

func (hc *headlessCore) QueryTextRect(start, end int) (corebridge.IMERectDTO, bool) {
	if hc.isClosed() {
		return corebridge.IMERectDTO{}, false
	}
	x, y, w, h, ok := hc.win.imeTextRect(start, end)
	if !ok {
		return corebridge.IMERectDTO{}, false
	}
	return corebridge.IMERectDTO{X: x, Y: y, Width: w, Height: h}, true
}

func (hc *headlessCore) QueryTextRectRange(start, end int) (corebridge.IMERectDTO, int, int, bool) {
	if hc.isClosed() {
		return corebridge.IMERectDTO{}, 0, 0, false
	}
	box, first, last, ok := hc.win.imeTextRectRange(start, end)
	if !ok {
		return corebridge.IMERectDTO{}, 0, 0, false
	}
	return corebridge.IMERectDTO{X: box.X, Y: box.Y, Width: box.W, Height: box.H}, first, last, true
}

func (hc *headlessCore) QueryTextIndexAt(x, y float32) int {
	if hc.isClosed() {
		return -1
	}
	return hc.win.imeTextIndexAt(x, y)
}

func (hc *headlessCore) IMEAnchorRect() (corebridge.IMERectDTO, bool) {
	if hc.isClosed() {
		return corebridge.IMERectDTO{}, false
	}
	r, ok := hc.win.imeAnchorRect()
	if !ok {
		return corebridge.IMERectDTO{}, false
	}
	return corebridge.IMERectDTO{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}, true
}

func decodeAppearanceFromBridge(v uint8) Appearance {
	switch v {
	case corebridge.AppearanceDark:
		return AppearanceDark
	default:
		return AppearanceLight
	}
}

func decodeSystemPreferencesFromBridgeDTO(dto corebridge.SystemPreferencesDTO) SystemPreferences {
	var accent Color
	if dto.HasAccentColor {
		accent = ResolvedColor{
			R: dto.AccentRGBA[0],
			G: dto.AccentRGBA[1],
			B: dto.AccentRGBA[2],
			A: dto.AccentRGBA[3],
		}.Color()
	}
	return normalizeSystemPreferences(SystemPreferences{
		Appearance:          decodeAppearanceFromBridge(dto.Appearance),
		AccentColor:         accent,
		HasAccentColor:      dto.HasAccentColor,
		ReducedMotion:       dto.ReducedMotion,
		ReducedTransparency: dto.ReducedTransparency,
		HighContrast:        dto.HighContrast,
		ForcedColors:        dto.ForcedColors,
		BoldText:            dto.BoldText,
		TextScale:           dto.TextScale,
		DoubleClickInterval: dto.DoubleClickInterval,
		DragThreshold:       dto.DragThreshold,
		CaretBlinkInterval:  dto.CaretBlinkInterval,
		FullKeyboardAccess:  dto.FullKeyboardAccess,
		ScreenReaderActive:  dto.ScreenReaderActive,
	})
}

func (hc *headlessCore) SetSystemPreferences(dto corebridge.SystemPreferencesDTO) {
	if hc == nil {
		return
	}
	checkWriteAllowed(hc.app, "Headless.SetSystemPreferences")
	if hc.isClosed() {
		return
	}
	hc.app.applySystemPreferences(decodeSystemPreferencesFromBridgeDTO(dto), true)
}

func (hc *headlessCore) SetSystemLocale(dto corebridge.LocaleDTO) {
	if hc == nil {
		return
	}
	checkWriteAllowed(hc.app, "Headless.SetSystemLocale")
	if hc.isClosed() {
		return
	}
	loc := normalizeLocale(decodeLocaleFromBridgeDTO(dto))
	hc.app.applySystemLocale(loc)
}

var (
	_ corebridge.HeadlessHandle    = (*headlessCore)(nil)
	_ corebridge.FileDialogBridge  = (*headlessCore)(nil)
	_ corebridge.WindowCloseBridge = (*headlessCore)(nil)
	_ corebridge.ExternalDnDBridge = (*headlessCore)(nil)
)
