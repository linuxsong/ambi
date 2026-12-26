package core

import (
	"errors"
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type renderBridge struct {
	buffers      [2]*scene.Scene
	front        int
	visualStale  bool
	hasPresented bool
}

func newRenderBridge() renderBridge {
	return renderBridge{
		buffers:     [2]*scene.Scene{{}, {}},
		visualStale: true,
	}
}

func (rb *renderBridge) workBuffer() *scene.Scene {
	return rb.buffers[1-rb.front]
}

func (rb *renderBridge) presentedScene() *scene.Scene {
	return rb.buffers[rb.front]
}

func (rb *renderBridge) swap() {
	rb.front = 1 - rb.front
	rb.visualStale = false
}

type framePipeline struct {
	win                 *Window
	tree                *treeStore
	rootEl              Element
	lifecycle           lifecycleHub
	dirtyScrollPrev     []NodeID
	layoutScratch       []layout.NodeID
	ovScratch           overlayScratch
	fonts               *text.FontSystem
	render              renderBridge
	counters            corebridge.FrameCounters
	paintRC             paintReadCtx
	styleScratch        resolvedStyle
	viewWidth           float32
	viewHeight          float32
	viewScale           float32
	now                 time.Time
	lastFrameNow        time.Time
	hasCommittedFrame   bool
	manualClock         bool
	verifyIncremental   bool
	oracle              *frameOracleRun
	lastVerifyErr       error
	layoutScale         float32
	lastWidth           float32
	lastHeight          float32
	lastScale           float32
	verifyOnly          bool
	producingFrame      bool
	layoutResetInPaint  bool
	frameRecoveryRounds uint8
}

func newFramePipeline(tree *treeStore, fonts *text.FontSystem) *framePipeline {
	if tree == nil {
		tree = newTreeStore(NewApp())
	}
	if tree.layout == nil {
		tree.layout = layout.NewTree()
	}
	if fonts == nil {
		fs, err := text.NewFontSystem(text.Options{System: false})
		if err != nil {
			panic(err)
		}
		fonts = fs
	}
	return &framePipeline{
		tree:   tree,
		fonts:  fonts,
		render: newRenderBridge(),
	}
}

func newVerifyFramePipeline(tree *treeStore, fonts *text.FontSystem) *framePipeline {
	if tree == nil {
		tree = newVerifyTreeStore(NewApp())
	} else {
		tree.arena.isVerifyArena = true
	}
	p := newFramePipeline(tree, fonts)
	p.verifyOnly = true
	return p
}

func (p *framePipeline) checkWritablePhase(op string) {
	if p != nil && p.tree != nil && p.tree.app.isVerifyReadOnly() && !p.verifyOnly {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
}

func (p *framePipeline) shouldTrackPhase() bool {
	return p != nil && p.tree != nil && p.tree.app != nil && !p.verifyOnly && !p.tree.app.isVerifyReadOnly()
}

func (p *framePipeline) oracleNow() time.Time {
	if p == nil {
		return time.Time{}
	}
	if p.hasCommittedFrame {
		return p.lastFrameNow
	}
	return p.now
}

func (p *framePipeline) needsAnimationFrame() bool {
	if p == nil || p.win == nil || !p.win.animating() {
		return false
	}
	return !p.manualClock || !p.hasCommittedFrame || !p.now.Equal(p.lastFrameNow)
}

func (p *framePipeline) prepareAnimationConsumersForFrame() {
	if p.verifyOnly || !p.tree.canTrackAnim() || !p.tree.anim.hasAnyConsumers() {
		return
	}
	if !p.hasCommittedFrame || !p.now.Equal(p.lastFrameNow) {
		p.tree.markAnimationConsumersDirty()
	}
}

func (p *framePipeline) runSyncFrame(rootEl Element, width, height, scale float32) {
	completed := false
	defer func() {
		if !completed && p != nil && !p.verifyOnly {
			p.win.wakeIfPendingDeferredWork()
		}
	}()
	p.runSyncFrameBody(rootEl, width, height, scale)
	completed = true
	if p != nil && !p.verifyOnly && p.win != nil && !p.win.closed {
		p.win.drainPendingInputsAtSafeExit()
	}
}

func (p *framePipeline) runSyncFrameBody(rootEl Element, width, height, scale float32) {
	if p == nil || p.tree == nil {
		p.checkWritablePhase("runSyncFrame")
		return
	}
	if !p.verifyOnly {
		checkFrameStartAllowed(p.tree.app, p, "runSyncFrame")
	} else {
		p.checkWritablePhase("runSyncFrame")
	}
	p.prepareFrameRecoveryState()
	if !p.verifyOnly && !p.manualClock {
		p.now = time.Now()
	}
	scale = normalizeScale(scale)
	app := p.tree.app
	batched := p.shouldTrackPhase()
	completed := false
	if batched {
		app.beginBatch()
		defer func() {
			app.endBatch(completed)
		}()
	}
	if !p.verifyOnly {
		p.producingFrame = true
		defer func() {
			p.producingFrame = false
			if p.win != nil {
				p.win.input.clearPreFrameSnapshots()
			}
		}()
	}
	var preTree *treeStore
	var oracle *frameOracleRun
	verify := p.shouldVerifyIncremental()
	if verify {
		preTree = clonePreFrameTree(p.tree)
		oracle = &frameOracleRun{tape: newVerifyBuildTape()}
		p.oracle = oracle
		defer func() { p.oracle = nil }()
	}
	p.prepareAnimationConsumersForFrame()
	normalReturn := false
	th := app.Theme()
	dir := p.tree.effectiveLayoutDir()
	vpChanged := width != p.lastWidth || height != p.lastHeight || scale != p.lastScale
	presentSt := presentRestartState{
		vpChanged: vpChanged,
		width:     width,
		height:    height,
		scale:     scale,
		baseTheme: th,
		baseDir:   dir,
	}
	defer func() {
		if !normalReturn {
			p.tree.pruneDeadRefs()
			p.tree.pruneDeadTextFieldHosts()
			p.tree.pruneDeadScrollControllers()
			p.rollbackScrollFrameMutations(&presentSt)
		}
	}()
	root := p.tree.rootNode()
	if root == nil || p.tree.rootSub.needsRun(app) || root.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
		if !p.verifyOnly && p.win != nil {
			p.win.input.ensurePreFrameSnapshots(p.tree, p.now, false)
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		baseCx := p.tree.baseCx()
		baseCx.now = p.now
		var onErr func(func(error), error)
		if batched {
			onErr = p.enqueueBoundaryError
		}
		st := p.tree.runRootPhase1WithOracle(rootEl, baseCx, false, onErr, p.oracle, false)
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		presentSt.phase1Refs = st.seenRefs
		presentSt.phase1RefsPending = true
		presentSt.phase1TextStates = st.seenTextStates
		presentSt.phase1TextPending = true
		presentSt.phase1ScrollControllers = st.seenScrollControllers
		presentSt.phase1ScrollPending = true
		if !p.verifyOnly {
			p.appendLifecycleFromPhase1(st)
		} else if len(st.pendingUnmount) > 0 {
			p.stageUnmountNodes(st.pendingUnmount)
			st.pendingUnmount = st.pendingUnmount[:0]
		}
		p.counters.Renders++
		presentSt.phase1Ran = true
	}
	root = p.runPresentStagesWithRestart(&presentSt)
	normalReturn = true
	if p.tree.ids.dirty {
		p.tree.rebuildIDIndex()
	}
	p.runSemanticsExportPhase(root, width, height, false)
	if verify {
		p.lastVerifyErr = p.verifyFrameAgainstOracleWithScroll(rootEl, width, height, scale, p.now, preTree, oracle.tape, false, &presentSt.scrollBatch)
	}
	if !p.verifyOnly {
		if p.tree.canTrackAnim() {
			p.tree.reconcileAnimatingState(root)
		}
		p.lastFrameNow = p.now
		p.hasCommittedFrame = true
		p.commitEditableFrames()
	}
	if !p.verifyOnly && p.win != nil {
		p.win.input.retireOnCommit(root)
		p.win.input.markCommittedLogicalState(p.tree.fullDirtySeq)
		p.win.settleFocusOnCommit(root, presentSt.hadExplicitScroll, presentSt.suppressedFocusSeq)
		if root == nil && len(p.win.mountedActions) > 0 {
			p.tree.actionsDirty = true
		}
		p.win.syncMountedActions(root)
	}
	if !p.verifyOnly {
		p.commitDirtyScrollPrev()
		if p.win != nil {
			p.flushReadyScrollSettlements(presentSt.frameCutoffSeq)
		}
		p.enqueueOverlayPlacedEvents()
	}
	if root != nil && presentSt.mainLayoutsChanged {
		commitPrevBounds(root)
	}
	p.commitOverlayBoundsAfterOracle(root, &presentSt)
	if len(p.tree.arena.pendingFree) > 0 {
		p.tree.arena.drainPendingFree(nil)
	}
	p.producingFrame = false
	canDrainPost := p.win == nil || p.win.input.dispatchDepth == 0
	l := &p.lifecycle
	hasDrainWork := len(l.unmountSlots) > 0 || len(l.discardSlots) > 0 || len(l.pendingOnError) > 0 || len(l.pendingMount) > 0 || (canDrainPost && l.hasPostEvents())
	if !p.verifyOnly && hasDrainWork {
		var baseCx *Cx
		if len(l.pendingMount) > 0 {
			baseCx = p.tree.baseCx()
			baseCx.now = p.now
		}
		p.commitAndDrain(root, baseCx, false)
	}
	completed = true
}

func (p *framePipeline) clearEmptyFrame(th *Theme, width, height, scale float32) {
	if p.tree.canTrackAnim() {
		p.tree.anim.reset()
	}
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	p.tree.clearOverlays()
	clearColor := toSceneColor(th.Background.Resolve(th))
	needClear := p.render.hasPresented ||
		p.render.visualStale ||
		width != p.lastWidth ||
		height != p.lastHeight ||
		scale != p.lastScale ||
		p.render.presentedScene().Clear != clearColor
	if !needClear {
		return
	}
	physW := int(math.Round(float64(width) * float64(scale)))
	physH := int(math.Round(float64(height) * float64(scale)))
	sc := p.render.workBuffer()
	sc.Reset(physW, physH, clearColor)
	sc.SetTransform(scene.Transform{Scale: scale})
	p.render.swap()
	p.render.hasPresented = false
	p.counters.Paints++
	p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
}

func (p *framePipeline) runPaintPhase(root *RenderNode, th *Theme, width, height, scale float32) {
	_ = p.runPaintPhaseTx(root, th, width, height, scale, nil)
}

func (p *framePipeline) runPaintPhaseTx(root *RenderNode, th *Theme, width, height, scale float32, tx *presentRestartState) (restarted bool) {
	p.checkWritablePhase("runPaintPhase")
	if root == nil {
		return false
	}
	p.layoutResetInPaint = false
	if root.dirty&(dirtyPaint|subDirtyPaint) == 0 && !p.render.visualStale && !p.tree.editableNeedsResolve {
		return false
	}
	scale = normalizeScale(scale)
	physW := int(math.Round(float64(width) * float64(scale)))
	physH := int(math.Round(float64(height) * float64(scale)))
	sc := p.render.workBuffer()
	clearColor := toSceneColor(th.Background.Resolve(th))
	sc.Reset(physW, physH, clearColor)
	sc.SetTransform(scene.Transform{Scale: scale})
	viewport := Rect{Width: width, Height: height}
	app := p.tree.app
	swapped := false
	trackPhase := p.shouldTrackPhase()
	var prevPhase framePhase
	if trackPhase {
		prevPhase = app.phase
		app.phase = phasePaint
	}
	defer func() {
		r := recover()
		if !swapped {
			p.render.visualStale = true
		}
		if trackPhase {
			app.phase = prevPhase
			app.exitDeferralScope(swapped)
		}
		if r != nil {
			if isOverlayTopologyRestart(r) {
				restarted = true
				return
			}
			panic(r)
		}
	}()
	// Clear paint dirty flags before walking so Phase 4a recovery re-marks survive.
	clearPaintDirty(root)
	for _, ovID := range p.tree.overlays {
		clearOverlayPaintDirty(p.tree.arena.resolve(ovID))
	}
	p.paintNodeTx(sc, root, th, 1, viewport, scale, tx)
	for _, ovID := range p.tree.overlays {
		if p.paintOverlayLayerTx(sc, p.tree.arena.resolve(ovID), th, viewport, scale, tx) {
			return true
		}
	}
	p.render.swap()
	p.render.hasPresented = true
	p.counters.Paints++
	swapped = true
	return false
}

func (p *framePipeline) paintNodeTx(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32, tx *presentRestartState) {
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden != 0 || n.isOverlayHost() {
		return
	}
	// Resolve nodeTheme before transparent-host recursion so WithTheme(dark, Mount(...))
	// and WithTheme(dark, Func(...)) pass the overridden theme to descendants.
	nodeTheme := th
	if ov := n.themeOverride(); ov != nil {
		nodeTheme = ov
	}
	if n.kind == kindErrorBoundary {
		p.paintErrorBoundaryTx(sc, n, nodeTheme, parentOpacity, viewport, scale, tx)
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.paintNodeTx(sc, ch, nodeTheme, parentOpacity, viewport, scale, tx)
		}
		return
	}
	effOpacity := parentOpacity * n.opacity
	if effOpacity <= 0 {
		return
	}
	if !viewport.Empty() && !n.inkBounds.Empty() && n.inkBounds.Intersect(viewport).Empty() {
		return
	}
	pushedLayer := false
	if n.opacity < 1 {
		// Always pass Scale: 1 and empty Bounds so PopLayer shrinks tightly
		// around drawn ink including overflowing shadows and clipped content.
		sc.PushLayer(scene.Layer{Opacity: n.opacity, Scale: 1})
		pushedLayer = true
	}
	if p.tree.beforePaintNode != nil {
		p.tree.beforePaintNode(sc, n)
	}
	rs, isResolved := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	radii := resolvedRadii(rs, dir)
	borderW := resolvedBorderWidths(rs, dir)
	if rs != nil || (n.flags&flagRedacted != 0 && !n.bounds.Empty()) {
		p.paintNodeBox(sc, n, rs, isResolved, nodeTheme, borderW, radii)
	}
	pushedClip := false
	childViewport := viewport
	skipChildren := false
	if n.flags&flagClips != 0 {
		inner := paddingBoxRect(n.bounds, borderW)
		if inner.Empty() || !hasPositiveRadius(radii) {
			sc.PushClip(toSceneRect(inner))
		} else if borderW == ([4]float32{}) {
			sc.PushRoundedClip(toSceneRect(inner), radii)
		} else {
			sc.PushInsetClip(toSceneRect(inner), radii, borderW)
		}
		pushedClip = true
		visInner := inner
		if !viewport.Empty() {
			visInner = inner.Intersect(viewport)
		}
		if visInner.Empty() {
			skipChildren = true
		} else {
			childViewport = visInner
		}
	}
	switch n.kind {
	case kindText:
		p.paintTextNode(sc, n, scale)
	case kindEditableText:
		p.paintEditableTextNode(sc, n, scale)
	default:
	}
	if !skipChildren && len(n.children) > 0 {
		p.paintNodeChildrenTx(sc, n, nodeTheme, effOpacity, childViewport, scale, tx)
	}
	if pushedClip {
		sc.PopClip()
	}
	if focusRingVisibleFor(n, nodeTheme, p.focusVisible()) {
		sc.AddQuad(scene.Quad{
			Bounds:      toSceneRect(expandRect(n.bounds, focusRingWidth)),
			BorderColor: toSceneColor(nodeTheme.Focus.Resolve(nodeTheme)),
			BorderWidth: focusRingWidth,
			Radii:       expandRadii(radii, focusRingWidth),
		})
	}
	if pushedLayer {
		sc.PopLayer()
	}
}

func (p *framePipeline) paintNodeChildrenTx(sc *scene.Scene, n *RenderNode, nodeTheme *Theme, effOpacity float32, childViewport Rect, scale float32, tx *presentRestartState) {
	if n.flags&flagScrollable == 0 {
		for _, ch := range n.children {
			p.paintNodeTx(sc, ch, nodeTheme, effOpacity, childViewport, scale, tx)
		}
		return
	}
	scCold := n.scrollCold()
	if scCold == nil {
		for _, ch := range n.children {
			p.paintNodeTx(sc, ch, nodeTheme, effOpacity, childViewport, scale, tx)
		}
		return
	}
	snapX, snapY := scCold.snappedPhysicalShift(scale)
	prevXF := sc.Transform()
	if snapX != 0 || snapY != 0 {
		nextXF := prevXF
		nextXF.X -= snapX
		nextXF.Y -= snapY
		sc.SetTransform(nextXF)
		defer sc.SetTransform(prevXF)
		inv := 1 / normalizeScale(scale)
		childViewport = Rect{
			X:      childViewport.X + snapX*inv - inv,
			Y:      childViewport.Y + snapY*inv - inv,
			Width:  childViewport.Width + 2*inv,
			Height: childViewport.Height + 2*inv,
		}
	}
	for _, ch := range n.children {
		p.paintNodeTx(sc, ch, nodeTheme, effOpacity, childViewport, scale, tx)
	}
}

func (p *framePipeline) paintErrorBoundaryTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
) {
	origBounds := n.bounds
	origClip := n.clipRect
	m := sc.Mark()
	panicVal := p.paintBoundaryChildrenSafeTx(sc, n, th, parentOpacity, viewport, scale, tx)
	if panicVal == nil {
		sc.ReleaseMark(m)
		return
	}
	sc.Rewind(m)
	if isOverlayTopologyRestart(panicVal) || isUncatchablePanic(panicVal) {
		panic(panicVal)
	}
	err := recoveredToError(panicVal)
	if b := n.boundaryCold(); b != nil && b.failed {
		panic(wrapBoundaryDoubleError(b.err, err))
	}
	if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
		panic(err)
	}
	p.frameRecoveryRounds++
	if fbErr := p.runFallbackInPaintTx(sc, n, err, th, parentOpacity, viewport, scale, origBounds, origClip, tx); fbErr != nil {
		panic(fbErr)
	}
}

func (p *framePipeline) paintBoundaryChildrenTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
) {
	for _, ch := range n.children {
		p.paintNodeTx(sc, ch, th, parentOpacity, viewport, scale, tx)
	}
}

func (p *framePipeline) paintBoundaryChildrenSafeTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
) (panicVal any) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
		}
	}()
	p.paintBoundaryChildrenTx(sc, n, th, parentOpacity, viewport, scale, tx)
	return nil
}

func (p *framePipeline) paintFallbackSubtreeTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	clip Rect,
	scale float32,
	pushClip bool,
	clipRect Rect,
	tx *presentRestartState,
) (fbErr error) {
	m2 := sc.Mark()
	defer func() {
		if r := recover(); r != nil {
			sc.Rewind(m2)
			if isUncatchablePanic(r) {
				panic(r)
			}
			if isOverlayTopologyRestart(r) {
				fbErr = errOverlayTopologyRestart
				return
			}
			fbErr = wrapBoundaryDoubleError(n.boundaryCold().err, recoveredToError(r))
		}
	}()
	if pushClip {
		sc.PushClip(toSceneRect(clipRect))
	}
	p.paintBoundaryChildrenTx(sc, n, th, parentOpacity, clip, scale, tx)
	if pushClip {
		sc.PopClip()
	}
	sc.ReleaseMark(m2)
	return nil
}

func (p *framePipeline) runFallbackInPaintTx(
	sc *scene.Scene,
	n *RenderNode,
	err error,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	origBounds Rect,
	origClip Rect,
	tx *presentRestartState,
) error {
	const seedMode = seedAllActiveOverlays
	committed := false
	defer func() {
		if committed {
			return
		}
		tx.purgeBuiltOverlaysInSubtree(n.children)
		p.stageSubtreeUnmount(n.children)
		n.children = nil
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		if vp := visualParent(n); vp != nil {
			p.syncVisualParentChildren(vp)
		}
	}()
	appTheme := p.tree.app.Theme()
	dir := p.tree.effectiveLayoutDir()
	hadOverlay := subtreeContainsOverlay(n)
	if fbErr := p.recoverBoundaryTx(n, err, appTheme, dir, seedMode, nil, tx); fbErr != nil {
		return fbErr
	}
	ov := enclosingOverlay(n)
	if ov != nil {
		if styleErr := p.runOverlayStylePhaseScoped(ov, n, overlayInheritedCtx(ov.overlayCold(), p.tree), seedMode, tx, false); styleErr != nil {
			return styleErr
		}
	} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), n, appTheme, dir, false, seedMode, tx); styleErr != nil {
		return styleErr
	}
	if hadOverlay || subtreeContainsOverlay(n) {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
		p.render.visualStale = true
		committed = true
		return errOverlayTopologyRestart
	}
	vp := visualParent(n)
	if vp == nil && ov != nil {
		if ovCold := ov.overlayCold(); ovCold != nil {
			ovCold.ovDirty |= ovDirtyLayout | ovDirtySummary | ovDirtyPaint
		}
		p.tree.markOverlaySubDirty(ov)
		p.render.visualStale = true
		committed = true
		return errOverlayTopologyRestart
	}
	isWindowVisualRoot := vp == nil
	targetRect := origBounds
	if isWindowVisualRoot {
		targetRect = viewport
	}
	fbLID, didReset, layoutErr := p.computeFallbackLayoutScoped(n, targetRect, scale, seedMode, tx)
	if layoutErr != nil {
		return layoutErr
	}
	if didReset || p.layoutResetInPaint {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
		p.render.visualStale = true
		committed = true
		return errOverlayTopologyRestart
	}
	if isWindowVisualRoot {
		if fbLID == invalidLayoutID || viewport.Empty() {
			n.bounds = Rect{}
			n.contentSize = Size{}
		} else {
			p.placeNode(n, 0, 0, scale)
		}
		for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
			cur.bounds = n.bounds
		}
		p.summarizeNode(p.tree.rootNode(), appTheme, viewport, false)
		clearWindowRootFallbackDirty(n)
		p.counters.Layouts++
		p.resolveEditableInSubtree(n, scale)
		if fbLID != invalidLayoutID && !viewport.Empty() {
			if fbErr := p.paintFallbackSubtreeTx(sc, n, th, parentOpacity, viewport, scale, false, Rect{}, tx); fbErr != nil {
				if errors.Is(fbErr, errOverlayTopologyRestart) {
					p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
					p.render.visualStale = true
					committed = true
				}
				return fbErr
			}
		}
		committed = true
		return nil
	}
	if targetRect.Width > 0 && targetRect.Height > 0 && fbLID != invalidLayoutID {
		p.placeNode(n, targetRect.X, targetRect.Y, scale)
		p.syncVisualParentChildren(vp)
		fbClip := origClip.Intersect(targetRect)
		p.summarizeNode(n, th, fbClip, true)
		p.resolveEditableInSubtree(n, scale)
		if !fbClip.Empty() {
			if fbErr := p.paintFallbackSubtreeTx(sc, n, th, parentOpacity, fbClip, scale, true, targetRect, tx); fbErr != nil {
				if errors.Is(fbErr, errOverlayTopologyRestart) {
					p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
					p.render.visualStale = true
					committed = true
				}
				return fbErr
			}
		}
	} else {
		n.bounds = Rect{}
		n.contentSize = Size{}
		n.inkBounds = Rect{}
		n.clipRect = Rect{}
		n.hitExtent = Rect{}
		p.syncVisualParentChildren(vp)
		p.resolveEditableInSubtree(n, scale)
	}
	if ov != nil {
		for cur := n.parentPtr; cur != nil && cur != ov; cur = cur.parentPtr {
			if sc := cur.scrollCold(); sc != nil {
				sc.invalidateContentCache()
			}
			p.aggregateNodeSummary(cur, nodeEffectiveTheme(cur, appTheme), nodeChildClip(cur, cur.clipRect))
		}
		p.aggregateNodeSummary(ov, nodeEffectiveTheme(ov, appTheme), ov.clipRect)
	}
	p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
	committed = true
	return nil
}

func clearWindowRootFallbackDirty(n *RenderNode) {
	if n == nil {
		return
	}
	clearLayoutDirty(n)
	clearPaintDirty(n)
	const mask = dirtyLayout | subDirtyLayout | dirtyPaint | subDirtyPaint
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		cur.dirty &^= mask
	}
}

func (p *framePipeline) paintNodeBox(sc *scene.Scene, n *RenderNode, rs *resolvedStyle, isResolved bool, th *Theme, borderW [4]float32, radii [4]float32) {
	if rs != nil && rs.set[1]&sShadow != 0 {
		sh := rs.paintRareValues().shadow
		scCol := sh.Color.Resolve(th)
		if scCol.A > 0 {
			sc.AddShadow(scene.Shadow{
				Bounds: toSceneRect(Rect{
					X:      n.bounds.X + sh.Offset.X,
					Y:      n.bounds.Y + sh.Offset.Y,
					Width:  n.bounds.Width,
					Height: n.bounds.Height,
				}),
				Radii:  radii,
				Blur:   sh.Blur,
				Spread: sh.Spread,
				Color:  toSceneColor(scCol),
			})
		}
	}
	var bg ResolvedColor
	if rs != nil && rs.set[0]&(sBg|sDefaultBg) != 0 {
		if isResolved {
			bg = rs.bg
		} else {
			bg = rs.resolveBg(th)
		}
	}
	rawHasBorder := borderW[0] > 0 || borderW[1] > 0 || borderW[2] > 0 || borderW[3] > 0
	var borderC ResolvedColor
	if rawHasBorder && rs != nil {
		if isResolved {
			borderC = rs.borderC
		} else {
			borderC = rs.resolveBorderColor(th)
		}
	}
	hasBorder := rawHasBorder && borderC.A > 0
	redacted := n.flags&flagRedacted != 0 && !n.bounds.Empty()
	if bg.A <= 0 && !hasBorder && !redacted {
		return
	}
	q := scene.Quad{
		Bounds: toSceneRect(n.bounds),
		Fill:   toSceneColor(bg),
		Radii:  radii,
		Redact: redacted,
	}
	if !hasBorder {
		sc.AddQuad(q)
		return
	}
	q.BorderColor = toSceneColor(borderC)
	if allEqual4(borderW) {
		q.BorderWidth = borderW[0]
		sc.AddQuad(q)
		return
	}
	sc.AddBorderQuad(q, borderW)
}

func (p *framePipeline) paintTextNode(sc *scene.Scene, n *RenderNode, scale float32) {
	if n.cold == nil || n.cold.text == nil {
		return
	}
	tc := n.cold.text
	if tc.redacted {
		return
	}
	scale = normalizeScale(scale)
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	pad := resolvedPadding(rs, dir)
	border := resolvedBorderWidths(rs, dir)
	contentX := n.bounds.X + pad[3] + border[3]
	contentY := n.bounds.Y + pad[0] + border[0]
	contentW := n.bounds.Width - pad[3] - pad[1] - border[3] - border[1]
	if tc.para == nil {
		p.layoutTextForWidth(n, contentW, scale)
	}
	if tc.para == nil {
		return
	}
	col := toSceneColor(tc.color)
	if col.A <= 0 {
		return
	}
	invScale := 1 / scale
	availW := max(contentW, 0)
	for i := range tc.para.Lines {
		line := &tc.para.Lines[i]
		lineW := line.Width * invScale
		originX := contentX + alignedLineOffsetX(availW, lineW, tc.textAlign, line.RightToLeft)
		baseY := contentY + line.Baseline*invScale
		if len(line.Glyphs) > 0 {
			buf := sc.GlyphBufferN(len(line.Glyphs))
			for _, g := range line.Glyphs {
				buf = append(buf, scene.Glyph{
					Key: scene.GlyphKey{
						Face:  g.Face,
						Glyph: g.ID,
						Size:  g.Size * invScale,
					},
					X:     originX + g.X*invScale,
					Y:     baseY + g.Y*invScale,
					Color: col,
				})
			}
			sc.AddGlyphs(buf)
		}
		if tc.underline != UnderlineNone && lineW > 0 {
			paintTextUnderline(sc, originX, baseY, lineW, tc.fontSize, tc.underline, col)
		}
	}
}

func alignedLineOffsetX(availW, lineW float32, align Align, rtl bool) float32 {
	rem := availW - lineW
	switch align {
	case Center:
		return rem * 0.5
	case End:
		if rtl {
			return 0
		}
		return rem
	default:
		if rtl {
			return rem
		}
		return 0
	}
}

func paintTextUnderline(sc *scene.Scene, x, baseY, width, fontSize float32, style UnderlineStyle, col scene.Color) {
	if fontSize <= 0 || !isFinite(fontSize) {
		fontSize = defaultFontSize
	}
	thickness := max(1, fontSize/14)
	y := baseY + max(1.5, fontSize*0.12)
	switch style {
	case UnderlineSolid:
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: x, Y: y, W: width, H: thickness},
			Fill:   col,
		})
	case UnderlineDotted:
		step := thickness * 2.5
		for dx := float32(0); dx < width; dx += step {
			segW := min(thickness, width-dx)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x + dx, Y: y, W: segW, H: thickness},
				Fill:   col,
			})
		}
	case UnderlineDashed:
		dash := thickness * 4
		gap := thickness * 2
		for dx := float32(0); dx < width; dx += dash + gap {
			segW := min(dash, width-dx)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x + dx, Y: y, W: segW, H: thickness},
				Fill:   col,
			})
		}
	case UnderlineNone:
	default:
	}
}

func clearPaintDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return
	}
	n.dirty &^= dirtyPaint | subDirtyPaint
	for _, ch := range n.children {
		clearPaintDirty(ch)
	}
}

func resolvedRadii(rs *resolvedStyle, dir LayoutDirection) [4]float32 {
	if rs == nil {
		return [4]float32{}
	}
	r := rs.radii
	if rs.set[1]&sRadiusLogical == 0 {
		return r
	}
	lr := rs.paintRareValues().radiiLogical
	rtl := dir == LayoutDirectionRightToLeft
	if rs.set[1]&sRadiusTopStart != 0 {
		if rtl {
			r[1] = lr[0]
		} else {
			r[0] = lr[0]
		}
	}
	if rs.set[1]&sRadiusTopEnd != 0 {
		if rtl {
			r[0] = lr[1]
		} else {
			r[1] = lr[1]
		}
	}
	if rs.set[1]&sRadiusBottomEnd != 0 {
		if rtl {
			r[3] = lr[2]
		} else {
			r[2] = lr[2]
		}
	}
	if rs.set[1]&sRadiusBottomStart != 0 {
		if rtl {
			r[2] = lr[3]
		} else {
			r[3] = lr[3]
		}
	}
	return r
}

func hasPositiveRadius(r [4]float32) bool {
	return r[0] > 0 || r[1] > 0 || r[2] > 0 || r[3] > 0
}

func allEqual4(a [4]float32) bool {
	return a[0] == a[1] && a[1] == a[2] && a[2] == a[3]
}

func toSceneColor(c ResolvedColor) scene.Color {
	return scene.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

func toSceneRect(r Rect) scene.Rect {
	return scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}
