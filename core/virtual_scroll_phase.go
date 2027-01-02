package core

type postLayoutScratch struct {
	pendingDiagErrors  []pendingPostLayoutDiag
	pendingDiagSigUndo []pendingDiagSigUndoEntry
	pendingOnErrors    []pendingPostLayoutOnError
	activePlan         virtualContainerPlan
	targetIndices      []int
	scratchKeyIdx      map[string]int
	oldKeyPos          map[string]int
}

func shrinkOrClearSlice[T any](s []T) []T {
	if len(s) > 0 {
		clear(s)
	}
	if cap(s) > postLayoutScratchRetainCap {
		return nil
	}
	return s[:0]
}

func shrinkOrClearMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	if len(m) > postLayoutScratchRetainCap {
		return nil
	}
	clear(m)
	return m
}

func (sc *postLayoutScratch) clearActivePlan() {
	sc.activePlan.proj.releaseOwnedExtents()
	sc.activePlan = virtualContainerPlan{}
}

func (sc *postLayoutScratch) resetDomain() {
	sc.clearActivePlan()
	sc.pendingDiagErrors = shrinkOrClearSlice(sc.pendingDiagErrors)
	sc.pendingDiagSigUndo = shrinkOrClearSlice(sc.pendingDiagSigUndo)
	sc.pendingOnErrors = shrinkOrClearSlice(sc.pendingOnErrors)
	sc.targetIndices = shrinkOrClearSlice(sc.targetIndices)
	sc.scratchKeyIdx = shrinkOrClearMap(sc.scratchKeyIdx)
	sc.oldKeyPos = shrinkOrClearMap(sc.oldKeyPos)
}

func (p *framePipeline) commitPostLayoutPrevBoundsAfterOracle(st *presentRestartState) {
	if p == nil || p.tree == nil || st == nil {
		return
	}
	for i := range st.postLayoutPlacedLen {
		if n := p.tree.arena.resolve(st.postLayoutPlacedBuf[i]); n != nil && n.flags&flagDead == 0 {
			commitPrevBounds(n)
		}
	}
	for _, id := range st.postLayoutPlacedExtra {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			commitPrevBounds(n)
		}
	}
}

func (p *framePipeline) postLayoutScopeRoot(domainOverlayID NodeID) *RenderNode {
	if domainOverlayID.Valid() {
		return p.tree.arena.resolve(domainOverlayID)
	}
	return p.tree.rootNode()
}

// runLayerPhase is the per-layer post-layout pipeline: walk the layer (claiming
// handles and executing VirtualScroll containers in canonical order), resolve
// editables (including those in rows materialized by the walk), sync PinnedRow
// bindings, then drain scroll commands, repeating while commands make progress.
// An open handle index is sealed for this layer before returning.
func (p *framePipeline) runLayerPhase(st *presentRestartState, layerID NodeID, syncPinned bool) (needMainRestart bool) {
	if p == nil || p.tree == nil {
		return false
	}
	scopeRoot := p.postLayoutScopeRoot(layerID)
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 {
		return false
	}
	hasContainers := p.tree.virtualScrollCount > 0
	if !hasContainers {
		if p.tree.layoutBuilderCount == 0 {
			p.clearStalePostLayoutDirtyWhenEmpty(layerID)
		} else {
			clearPostLayoutSubDirty(scopeRoot, layerID != 0)
		}
	}
	hasCmds := st != nil && st.scrollBatch.hasUnconsumed()
	idx := &p.handleIndex
	walkLayer := idx.open || (hasContainers && (hasCmds || domainHasPostLayoutDirty(scopeRoot, layerID)))
	if !walkLayer && !syncPinned && !hasCmds {
		p.resolveEditableLayer(scopeRoot, layerID)
		return false
	}

	sc := &p.postLayoutScratch
	completedNormally := false
	defer sc.resetDomain()
	defer func() {
		if completedNormally {
			p.flushSurvivingPostLayoutDiagnostics()
			return
		}
		p.flushSurvivingPostLayoutOnErrors()
		p.revertPendingPostLayoutDiagnostics()
	}()
	scale := normalizeScale(p.tree.presentedScale)
	hadFocusWithin := len(p.tree.focusWithinChain) > 0
	idx.resetWalk(layerID)
	w := layerWalk{
		p:       p,
		idx:     idx,
		run:     hasContainers,
		layerID: layerID,
		failed:  idx.failed[:0],
	}
	defer func() { idx.failed = shrinkOrClearSlice(w.failed) }()

	for round := 0; ; round++ {
		if walkLayer {
			w.pass = vsDFSPassState{domainOverlayID: layerID, scale: scale}
			if !p.runLayerPass(st, &w) {
				p.flushSurvivingPostLayoutOnErrors()
				return true
			}
		}
		p.resolveEditableLayer(scopeRoot, layerID)
		if (syncPinned || w.pass.stepProgressed) && len(p.tree.pinnedRowIDs) > 0 {
			p.syncPinnedRowBindingsForDomain(layerID, scale)
		}
		syncPinned = false
		if walkLayer {
			clearPostLayoutSubDirty(scopeRoot, layerID != 0)
		}
		if st == nil || !st.scrollBatch.hasUnconsumed() {
			break
		}
		if round == maxTightBoxRoundsPerFrame {
			if p.layerHasExecutableScrollCmd(st, layerID) {
				p.reportPostLayoutRoundsExceeded(st, scopeRoot, layerID)
			}
			break
		}
		if !p.processScrollCommandsForDomain(st, layerID, nil) || !hasContainers {
			break
		}
	}
	if idx.open {
		idx.seal(p.tree, layerID)
	}
	p.flushSurvivingPostLayoutOnErrors()
	completedNormally = true
	if !hadFocusWithin || len(p.tree.focusWithinChain) > 0 {
		return false
	}
	// Unmounting the focused row cleared :focus-within on ancestors this frame
	// has already styled, so the style phase must run again before Paint.
	if layerID.Valid() {
		p.tree.markDirty(scopeRoot, dirtyLayout|dirtySummary|dirtyPaint)
	}
	p.render.visualStale = true
	return true
}

// runLayerPass executes every container of the layer at most once. A container
// that opens the index during a non-claiming walk stops it; the layer is then
// walked again from its start to claim the handles already passed, and execution
// resumes after that container.
func (p *framePipeline) runLayerPass(st *presentRestartState, w *layerWalk) bool {
	idx := w.idx
	for {
		claiming := idx.open
		w.visit = layerVisitNone
		if claiming {
			w.visit = layerVisitClaim
		}
		w.gated = !claiming && (st == nil || !st.scrollBatch.hasUnconsumed())
		idx.cur.clear()
		if w.layer(st, w.roots(w.layerID)) {
			return true
		}
		if w.pass.needMainRestart {
			idx.cur.clear()
			return false
		}
		if w.dupErr != nil {
			idx.cur.clear()
			p.recoverBoundaryCascadeTx(w.dupNode.parentPtr, w.dupErr, st.baseTheme, st.baseDir, st, nil)
			return false
		}
	}
}

func domainHasPostLayoutDirty(scopeRoot *RenderNode, domainOverlayID NodeID) bool {
	if domainOverlayID != 0 {
		if ov := scopeRoot.overlayCold(); ov != nil && ov.ovDirty&ovDirtyPostLayout != 0 {
			return true
		}
		return overlayHasPendingPostLayout(scopeRoot)
	}
	return scopeRoot.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0
}

func (p *framePipeline) clearStalePostLayoutDirtyWhenEmpty(domainOverlayID NodeID) {
	scopeRoot := p.postLayoutScopeRoot(domainOverlayID)
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 {
		return
	}
	if domainOverlayID != 0 {
		ov := scopeRoot.overlayCold()
		if ov != nil && ov.ovDirty&ovDirtyPostLayout != 0 {
			clearAllPostLayoutDirtyInScope(scopeRoot, true)
			ov.ovDirty &^= ovDirtyPostLayout
		}
		return
	}
	if scopeRoot.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
		clearAllPostLayoutDirtyInScope(scopeRoot, false)
	}
}

// reportPostLayoutRoundsExceeded settles the layer's post-layout dirt, except
// for budget-truncated containers, which must resume next frame.
func (p *framePipeline) reportPostLayoutRoundsExceeded(st *presentRestartState, scopeRoot *RenderNode, layerID NodeID) {
	clearAllPostLayoutDirtyInScope(scopeRoot, layerID != 0)
	for id := range st.truncatedVSIDs {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 && enclosingOverlayID(n) == layerID {
			p.tree.markDirty(n, dirtyPostLayout)
		}
	}
	p.reportOverlayError(errPostLayoutRoundsExceeded)
}

func isStoppedLayerNode(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isOverlayHost()
}

func clearAllPostLayoutDirtyInScope(n *RenderNode, isOverlayRoot bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if !isOverlayRoot {
		n.dirty &^= dirtyPostLayout | subDirtyPostLayout
	}
	children := n.children
	if isOverlayRoot {
		children = overlayContentChildren(n)
	}
	for _, ch := range children {
		if isStoppedLayerNode(ch) {
			continue
		}
		if ch.kind == kindVirtualScroll {
			ch.dirty &^= dirtyPostLayout | subDirtyPostLayout
			continue
		}
		clearAllPostLayoutDirtyInScope(ch, false)
	}
}

func clearPostLayoutSubDirty(n *RenderNode, isOverlayRoot bool) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	children := n.children
	if isOverlayRoot {
		children = overlayContentChildren(n)
	}
	anyDirty := false
	for _, ch := range children {
		if isStoppedLayerNode(ch) {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
			continue
		}
		if clearPostLayoutSubDirty(ch, false) {
			anyDirty = true
		}
	}
	if lb := n.layoutBuilderCold(); lb != nil && lb.subReconcileDirty {
		anyDirty = true // Path 2 still has to run
	}
	if !isOverlayRoot && !anyDirty {
		n.dirty &^= subDirtyPostLayout
	}
	return !isOverlayRoot && (anyDirty || n.dirty&dirtyPostLayout != 0)
}

func markPostLayoutSubDirtyPath(n, scopeRoot *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.dirty |= dirtyPostLayout
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			break
		}
		cur.dirty |= subDirtyPostLayout
		if cur == scopeRoot {
			break
		}
	}
}

// layerHasExecutableScrollCmd reports whether a command that this layer could
// still execute is left over once the command rounds are used up.
func (p *framePipeline) layerHasExecutableScrollCmd(st *presentRestartState, layerID NodeID) bool {
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		if _, route := p.routeScrollCmd(st, st.scrollBatch.cmds[i], layerID); route == scrollRouteExecutable {
			return true
		}
	}
	return false
}

func enterBuildPhaseIfLive(app *App, op string) (phaseToken, bool) {
	if app == nil || app.isVerifyReadOnly() {
		return phaseToken{}, false
	}
	return app.enterPhaseOp(phaseBuild, op), true
}

// --- Single-Container DFS Execution ---

func virtualScrollSelfNeedsWork(t *treeStore, n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
		return false
	}
	if n.dirty&dirtyPostLayout != 0 {
		return true
	}
	vc := n.virtualCold()
	if vc == nil || !vc.hasPlacedWindow || vc.specDirty || vc.pendingInhMask != 0 {
		return true
	}
	if n.dirty&subDirtyPostLayout == 0 {
		return false
	}
	return virtualScrollMountedRowsHaveLocalWork(t, vc)
}

func virtualScrollMountedRowsHaveLocalWork(t *treeStore, vc *virtualScrollCold) bool {
	for i := range vc.mountedRows {
		entry := vc.mountedRows[i]
		if entry.rowSub == nil || entry.rowSub.state != computedClean {
			return true
		}
		rowNode := t.arena.resolve(entry.nodeID)
		if rowNode == nil || rowNode.flags&flagDead != 0 {
			return true
		}
		if rowNode.dirty&(dirtyReconcile|subDirtyReconcile|dirtyStyle|subDirtyStyle|dirtyLayout|subDirtyLayout) != 0 || rowNode.inhDirtyMask() != 0 {
			return true
		}
		if rowSubtreeHasPendingLBWork(t, rowNode, false) {
			return true
		}
	}
	return false
}

type vsDFSPassState struct {
	domainOverlayID NodeID
	scale           float32
	passContainers  int
	budgetTruncated bool
	stepProgressed  bool
	needMainRestart bool
}

// visitVirtualScrollContainer decides what a layer walk does with one container
// before its rows are visited.
func (p *framePipeline) visitVirtualScrollContainer(st *presentRestartState, pass *vsDFSPassState, vsNode *RenderNode, depth int) {
	if depth >= maxVirtualScrollNestDepth {
		if depth == maxVirtualScrollNestDepth {
			p.handleVirtualScrollDepthLimit(vsNode)
		}
		return
	}
	if !virtualScrollSelfNeedsWork(p.tree, vsNode) && !p.hasPullableScrollCmd(st, vsNode) {
		return
	}
	if pass.budgetTruncated {
		p.recordTruncatedVirtualScroll(st, vsNode)
		return
	}
	p.executeSingleVirtualScrollContainer(st, pass, vsNode)
}

func (p *framePipeline) recordTruncatedVirtualScroll(st *presentRestartState, vsNode *RenderNode) {
	st.recordTruncatedVS(vsNode.id)
	if vc := vsNode.virtualCold(); vc != nil {
		next := vc.diagSig
		next.nestBudgetExceeded = true
		p.queueVirtualDiagChanges(vsNode, vc, next)
	}
	p.tree.markDirty(vsNode, dirtyPostLayout)
}

func (p *framePipeline) handleVirtualScrollDepthLimit(vsNode *RenderNode) {
	if virtualScrollSelfNeedsWork(p.tree, vsNode) || vsNode.dirty&subDirtyPostLayout != 0 {
		if vc := vsNode.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vsNode, vc, next)
		}
		clearAllPostLayoutDirtyInScope(vsNode, false)
	}
}

func (p *framePipeline) isVirtualScrollBudgetExceeded(st *presentRestartState, pass *vsDFSPassState) bool {
	overPass := pass.passContainers+1 > maxVirtualScrollContainersPerPass
	overFrame := st != nil && st.frameStage2Count+1 > maxVirtualScrollTotalStage2PerFrame
	return overPass || overFrame
}

func (p *framePipeline) clearTruncatedVSRecord(st *presentRestartState, id NodeID) {
	if st != nil && len(st.truncatedVSIDs) > 0 {
		delete(st.truncatedVSIDs, id)
	}
}

func (p *framePipeline) executeSingleVirtualScrollContainer(st *presentRestartState, pass *vsDFSPassState, vsNode *RenderNode) {
	// 1. Zero-callback, zero-allocation preflight short-circuit on existing placed/window state.
	if !p.hasPullableScrollCmd(st, vsNode) && p.tryShortCircuitFromExistingState(vsNode, pass.scale) {
		p.clearTruncatedVSRecord(st, vsNode.id)
		vsNode.dirty &^= dirtyPostLayout
		return
	}

	// 2. Zero-callback 256/512 container budget precheck BEFORE invoking ItemExtentAt/ItemKey/BuildItem.
	if p.isVirtualScrollBudgetExceeded(st, pass) {
		pass.budgetTruncated = true
		p.recordTruncatedVirtualScroll(st, vsNode)
		return
	}

	// 3. Project metrics, pull eligible controller commands on visit, compute window, and classify row actions.
	sc := &p.postLayoutScratch
	sc.clearActivePlan()
	plan := &sc.activePlan
	if caught := p.planSingleContainerProtected(st, pass, vsNode, plan); caught != nil {
		p.handleSingleContainerPlanPanic(st, pass, vsNode, caught)
		return
	}
	if plan.shortCircuit {
		p.clearTruncatedVSRecord(st, vsNode.id)
		sc.clearActivePlan()
		vsNode.dirty &^= dirtyPostLayout
		return
	}

	pass.passContainers++
	if st != nil {
		st.frameStage2Count++
	}

	// 4. Standard 2-step pipeline: Step 1 (pure reconcile + atomic commit & release localSt) -> Step 2 (style/layout/place).
	step2Ctx, progressed1, ok := p.runVirtualScrollStep1(st, pass, plan)
	if !ok {
		sc.clearActivePlan()
		return
	}
	if progressed1 {
		pass.stepProgressed = true
	}
	if step2Ctx.runStep2 {
		if p.runVirtualScrollStep2(st, pass, &step2Ctx, plan.items) {
			pass.stepProgressed = true
		}
	}
	p.clearTruncatedVSRecord(st, vsNode.id)
	sc.clearActivePlan()
}

func (p *framePipeline) planSingleContainerProtected(
	st *presentRestartState,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	plan *virtualContainerPlan,
) (caught any) {
	tok, entered := enterBuildPhaseIfLive(p.tree.app, "VirtualScroll.Plan")
	completed := false
	defer func() {
		if entered {
			tok.leave(completed)
		}
		if r := recover(); r != nil {
			caught = r
		}
	}()
	p.planVirtualScrollContainer(st, pass.domainOverlayID, vsNode, pass.scale, plan)
	completed = true
	return nil
}

func (p *framePipeline) handleSingleContainerPlanPanic(
	st *presentRestartState,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	caught any,
) {
	p.postLayoutScratch.clearActivePlan()
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	p.recoverBoundaryCascadeTx(vsNode.parentPtr, recoveredToError(caught), p.tree.app.Theme(), p.tree.effectiveLayoutDir(), st, nil)
	pass.needMainRestart = true
}

func (p *framePipeline) buildPostLayoutBaseCx() *Cx {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	return baseCx
}
