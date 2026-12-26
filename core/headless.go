package core

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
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
	id                 uint64
	app                *App
	pipeline           *framePipeline
	fonts              *text.FontSystem
	active             bool
	hidden             bool
	closed             bool
	headless           bool
	hideGen            uint64
	nextOverlayOpenSeq uint64
	onNeedsFrame       atomic.Pointer[func()]
	input              inputRouter
	focus              focusState
	timers             timerQueue
	async              windowAsyncState
	closeSelf          func()
	errLedger          errorLedger
	mountedActions     map[string]windowAction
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

func (w *Window) flushPostEventsIfSafe() {
	if w == nil || w.closed || w.pipeline == nil || w.app == nil {
		return
	}
	p := w.pipeline
	if p.producingFrame || w.app.hasAnyWindowProducingFrame() || w.input.dispatchDepth > 0 || p.lifecycle.drainingPostEvents || !p.lifecycle.hasPostEvents() {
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
	if w.hidden {
		return
	}
	wasVisibleActive := w.active
	w.hidden = true
	w.hideGen++
	if w.input.flush.phase == flushRunning {
		w.input.retireForFlushAbort()
		if wasVisibleActive {
			w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
		}
		w.wakeIfPendingDeferredWork()
		return
	}
	w.input.retireAll(deliveryNotify)
	if wasVisibleActive {
		w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
	}
	w.flushPostAndPendingAtSafeExit()
}

func (w *Window) show() {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.show")
	if !w.hidden {
		return
	}
	w.hidden = false
	w.input.clearRetainedAndPendingOnShow()
	if w.animating() {
		w.wakeIfNeedsNextFrame()
	}
}

func (w *Window) setActive(active bool) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.setActive")
	if w.active == active {
		return
	}
	wasVisibleActive := !active && !w.hidden
	w.active = active
	if !active {
		w.input.retireAll(deliveryNotify)
		if wasVisibleActive {
			w.enqueueDeactivateDismissOverlays(w.input.deactivateActionEpoch())
		}
		w.flushPostAndPendingAtSafeExit()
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
	info := corebridge.InspectInfo{
		NodeID:      uint64(n.id),
		ExplicitID:  tree.explicitDisplayID(n),
		Key:         key,
		Path:        tree.ids.pathOf(n.id),
		Role:        string(defaultSemanticRole(geomNode.kind)),
		Hidden:      n.flags&flagHidden != 0,
		Disabled:    n.flags&flagDisabled != 0,
		Private:     n.flags&flagPrivate != 0,
		Focusable:   n.flags&flagFocusable != 0,
		Focused:     n.flags&flagHasFocus != 0,
		Bounds:      toBridgeRect(n.bounds),
		ClipRect:    toBridgeRect(n.clipRect),
		VisibleRect: toBridgeRect(n.bounds.Intersect(n.clipRect)),
		Style:       buildInspectStyle(geomNode, rs, isResolved, th),
		ChildCount:  len(n.children),
	}
	if geomNode.kind == kindText && geomNode.cold != nil && geomNode.cold.text != nil {
		info.Text = buildInspectText(geomNode.cold.text)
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
	if rs == nil {
		return out
	}
	if rs.set[0]&(sBg|sDefaultBg) != 0 {
		if isResolved {
			out.Background = toBridgeColor(rs.bg)
		} else {
			out.Background = toBridgeColor(rs.resolveBg(th))
		}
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
	return out
}

func buildInspectText(tc *textCold) *corebridge.InspectText {
	content := tc.content
	if tc.redacted {
		content = ""
	}
	out := &corebridge.InspectText{
		Content:  content,
		Redacted: tc.redacted,
		FontSize: tc.fontSize,
	}
	if tc.para != nil {
		out.Lines = len(tc.para.Lines)
		out.Truncated = tc.para.Truncated
	}
	if tc.para != nil && tc.lastScale > 0 {
		out.LineHeight = tc.para.LineHeight / tc.lastScale
	} else if tc.lineHeight > 0 && tc.fontSize > 0 {
		out.LineHeight = tc.fontSize * tc.lineHeight
	}
	return out
}

func effectiveNodeOpacity(n *RenderNode) float32 {
	op := float32(1)
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			break
		}
		if cur.isTransparentHost() {
			continue
		}
		op *= cur.opacity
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

func newHeadlessCore(cfg corebridge.HeadlessConfig) *headlessCore {
	w := normPositiveOrDefault(cfg.Width, defaultHeadlessWidth)
	h := normPositiveOrDefault(cfg.Height, defaultHeadlessHeight)
	scale := normalizeScale(cfg.Scale)

	var app *App
	ownsApp := false
	if cfg.App == nil {
		app = NewApp()
		ownsApp = true
	} else {
		typed, ok := cfg.App.(*App)
		if !ok || typed == nil {
			panic("core: HeadlessConfig.App must be a non-nil *core.App")
		}
		if !typed.canAcceptWindow() {
			panic(errAppClosed)
		}
		app = typed
	}

	var rootEl Element
	if cfg.Root != nil {
		typed, ok := cfg.Root.(Element)
		if !ok {
			panic("core: HeadlessConfig.Root must implement core.Element")
		}
		rootEl = typed
	}

	verifyInc := cfg.VerifyIncremental
	if !cfg.VerifyIncrementalSet {
		verifyInc = os.Getenv("AMBI_VERIFY_INCREMENTAL") == "1"
	}

	var fontOpts text.Options
	if cfg.Locale != "" {
		fontOpts.Languages = []string{cfg.Locale}
	}
	fonts, err := text.NewFontSystem(fontOpts)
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

	win := &Window{
		id:       nextWindowID.Add(1),
		app:      app,
		pipeline: pipe,
		fonts:    fonts,
		active:   true,
		headless: true,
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
	win.closeSelf = func() { hc.closeInternal(false) }
	app.postMu.Lock()
	win.async.countedDrainable = true
	app.drainableWinCount++
	app.postMu.Unlock()

	committed := false
	defer func() {
		if !committed {
			hc.Close()
		}
	}()

	app.windows = append(app.windows, win)
	app.notifyWindowAdded(win)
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

func (hc *headlessCore) closeInternal(closeOwnedApp bool) {
	if hc == nil || hc.closed {
		return
	}
	win := hc.win
	app := hc.app
	if win != nil && !win.closed {
		checkWindowStateWriteAllowed(app, win.pipeline, "Window.Close")
	}
	hc.closed = true
	if win == nil || win.closed {
		if closeOwnedApp && app != nil {
			app.closeApp()
		}
		return
	}
	win.closed = true
	win.timers.closeAll()
	win.async.cancelAllTasks()
	if win.pipeline != nil && win.pipeline.tree != nil {
		win.pipeline.tree.anim.reset()
	}
	if app != nil {
		app.removeWindowActions(win)
	}
	win.input.retireAll(deliverySilent)
	pipe := win.pipeline
	finalized := false
	finalizeClose := func(outerPanicking bool) any {
		_ = outerPanicking
		if finalized {
			return nil
		}
		finalized = true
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
			hc.closeSettleTimer()
			hc.closedErrors = hc.collectLiveErrors(hc.closingDupErrors)
			hc.closedSnapshotReady = true
			hc.closingDupErrors = nil
			hc.closingOverlayErrors = nil
			win.errLedger.reset()
			win.focus = focusState{}
			if win.fonts != nil {
				merged = mergePanic(merged, callRecover(func() {
					win.fonts.Close()
				}))
				win.fonts = nil
			}
			if win.pipeline != nil {
				win.pipeline.fonts = nil
			}
			if app != nil {
				app.removeWindow(win)
				merged = mergePanic(merged, app.notifyWindowRemovedCollectPanic(win))
			}
		}()
		if app != nil {
			if closeOwnedApp {
				merged = mergePanic(merged, callRecover(app.closeApp))
			}
			merged = mergePanic(merged, app.drainPendingCloseAppAfterFinalize())
		}
		return merged
	}

	app.beginBatch()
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
	var closePanic any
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
			app.endBatch(true)
			return
		}
		app.endBatch(false)
		panic(merged)
	}()

	if pipe == nil || pipe.tree == nil {
		completed = true
		return
	}
	tree := pipe.tree
	if tree.ids.dirty && tree.rootNode() != nil {
		tree.ids.rebuild(tree.rootNode(), tree.allowDuplicateIDs)
	}
	hc.closingDupErrors = slices.Clone(tree.ids.duplicateErrors)
	hc.closingOverlayErrors = collectOverlayLayoutErrors(tree)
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
	tree.clearOverlays()
	tree.arena.drainPendingFree(nil)
	tree.rootSub.clearDeps()
	tree.root = 0
	tree.ids.reset()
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
			closePanic = mergePanic(discardPanic, unmountPanic)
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
		fn(hc.app)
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
	changed = updatePositiveDim(&p.viewScale, scale) || changed
	if !changed {
		return
	}
	if root := p.tree.rootNode(); root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	p.render.visualStale = true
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
		tree.ids.rebuild(tree.rootNode(), tree.allowDuplicateIDs)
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

func (hc *headlessCore) FocusOrder() []uint64 {
	if hc.isClosed() || hc.win.pipeline == nil || hc.win.pipeline.tree == nil {
		return nil
	}
	t := hc.win.pipeline.tree
	var buf [32]NodeID
	stops := collectAllTabStops(t, t.rootNode(), buf[:0])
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
	if hc == nil || hc.app == nil || hc.win == nil || hc.win.pipeline == nil {
		return false
	}
	a := hc.app
	w := hc.win
	p := w.pipeline
	return a.batchDepth > 0 ||
		a.flushingSelDepth > 0 ||
		a.draining ||
		a.isExtDraining() ||
		a.inOnError ||
		a.inPostHook ||
		a.panicUnwindDepth > 0 ||
		a.hasAnyWindowEngineBusy() ||
		w.input.dispatchDepth > 0 ||
		w.input.flush.phase != flushIdle ||
		w.input.queue.draining ||
		w.timers.draining ||
		w.async.runDepth > 0 ||
		p.producingFrame ||
		p.lifecycle.drainingPostEvents ||
		p.lifecycle.drainingUnmounts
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
		hc.win.input.canDrainPendingInputs()
}

func (hc *headlessCore) hasPendingSettleWork() bool {
	if hc.isClosed() {
		return false
	}
	return hc.hasPendingWorkIgnoringTimers() || hc.win.hasDueTimersNow()
}

func (hc *headlessCore) settleAfterTimerLimit(limitNow time.Time) (aborted bool) {
	win := hc.win
	pipe := win.pipeline
	for range maxHeadlessSettleFrames {
		if !win.drainAppWork() {
			return false
		}
		win.timers.discardDue(limitNow)
		if hc.isClosed() || !hc.hasPendingWorkIgnoringTimers() {
			return false
		}
		zero := 0
		_, _ = pipe.runFrameWithTimerBudget(&zero, true)
		if !hc.isClosed() {
			win.timers.discardDue(limitNow)
		}
	}
	if hc.isClosed() {
		return false
	}
	win.timers.discardDue(limitNow)
	if hc.hasPendingWorkIgnoringTimers() {
		win.reportWindowError(fmt.Errorf("core: Settle exceeded maximum of %d frames", maxHeadlessSettleFrames))
		return true
	}
	return false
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

func (hc *headlessCore) settleAtCurrentNowWithBudget(remaining, framesLeft *int) (hitLimit, aborted bool) {
	win := hc.win
	pipe := win.pipeline
	win.timers.lastWallHitLimitAt = time.Time{}
	for {
		alive, exhausted := hc.drainReadyAppWorkBounded()
		if !alive || hc.isClosed() {
			return false, false
		}
		if exhausted {
			return false, true
		}
		if limitNow := win.timers.lastWallHitLimitAt; !limitNow.IsZero() {
			win.timers.lastWallHitLimitAt = time.Time{}
			return true, hc.settleAfterTimerLimit(limitNow)
		}
		if !hc.hasPendingSettleWork() {
			return false, false
		}
		if *framesLeft <= 0 {
			win.reportWindowError(fmt.Errorf("core: Settle exceeded maximum of %d frames", maxHeadlessSettleFrames))
			return false, true
		}
		*framesLeft--
		if hit, limitNow := pipe.runFrameWithTimerBudget(remaining, false); hit {
			if hc.isClosed() {
				return true, false
			}
			return true, hc.settleAfterTimerLimit(limitNow)
		}
	}
}

func (hc *headlessCore) settleAtCurrentNow(remaining *int) (hitLimit, aborted bool) {
	framesLeft := maxHeadlessSettleFrames
	return hc.settleAtCurrentNowWithBudget(remaining, &framesLeft)
}

func (hc *headlessCore) hasPendingAsyncWork() bool {
	if hc.isClosed() {
		return false
	}
	return hc.win.async.pending.Load() > 0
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
	budget := maxTimersPerTurn
	framesLeft := maxHeadlessSettleFrames
	hc.settleAtCurrentNowWithBudget(&budget, &framesLeft)
}

func (hc *headlessCore) settleAsyncDone(hitLimit, aborted bool) bool {
	return hitLimit || aborted || hc.isClosed() || !hc.hasPendingAsyncWork()
}

func (hc *headlessCore) Settle() {
	if hc.isClosed() {
		return
	}
	hc.checkSettleContextAllowed()
	budget := maxTimersPerTurn
	framesLeft := maxHeadlessSettleFrames
	hitLimit, aborted := hc.settleAtCurrentNowWithBudget(&budget, &framesLeft)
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
			hitLimit, aborted = hc.settleAtCurrentNowWithBudget(&budget, &framesLeft)
			if hc.settleAsyncDone(hitLimit, aborted) {
				return
			}
		}
		select {
		case <-wakeCh:
			hitLimit, aborted = hc.settleAtCurrentNowWithBudget(&budget, &framesLeft)
			if hitLimit || aborted {
				return
			}
		case <-closedCh:
			return
		case <-timer.C:
			hitLimit, aborted = hc.settleAtCurrentNowWithBudget(&budget, &framesLeft)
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
	if !win.drainAppWork() {
		return
	}
	target := pipe.now.Add(d)
	remaining := maxTimersPerAdvance
	if hc.hasPendingWorkIgnoringTimers() {
		hit, aborted := hc.settleAtCurrentNow(&remaining)
		if hit || aborted || hc.isClosed() || !win.app.isAlive() {
			return
		}
	}
	for {
		next, ok := win.timers.peek()
		if !ok || next.at.After(target) {
			break
		}
		stepAt := next.at
		if stepAt.Before(pipe.now) {
			stepAt = pipe.now
		}
		pipe.now = stepAt
		if win.drainDueTimers(stepAt, &remaining) {
			if !hc.isClosed() {
				hc.settleAfterTimerLimit(stepAt)
			}
			return
		}
		if hc.isClosed() || !win.app.isAlive() {
			return
		}
		if hc.hasPendingSettleWork() {
			hit, aborted := hc.settleAtCurrentNow(&remaining)
			if hit || aborted || hc.isClosed() || !win.app.isAlive() {
				return
			}
		}
	}
	if hc.isClosed() || !win.app.isAlive() {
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
		hc.win.input.hasPendingWork() {
		return errVerifyIncrementalPendingWork
	}
	preTree := clonePreFrameTree(p.tree)
	return p.verifyFrameAgainstOracle(p.rootEl, p.viewWidth, p.viewHeight, normalizeScale(p.viewScale), p.oracleNow(), preTree, nil, false)
}

var _ corebridge.HeadlessHandle = (*headlessCore)(nil)
