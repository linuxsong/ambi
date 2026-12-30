package core

type postLayoutScratch struct {
	pendingDiagErrors   []pendingPostLayoutDiag
	pendingDiagSigUndo  []pendingDiagSigUndoEntry
	pendingOnErrors     []pendingPostLayoutOnError
	activePlan          virtualContainerPlan
	targetIndices       []int
	scratchKeyIdx       map[string]int
	oldKeyPos           map[string]int
	auditGKs            map[GlobalKey]NodeID
	auditRefs           map[*Ref]NodeID
	auditOverflowStates map[*OverflowState]NodeID
	auditTextStates     map[*TextFieldState]NodeID
	auditScrollCtrls    map[*ScrollController]NodeID
	auditFailed         []*RenderNode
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

func (sc *postLayoutScratch) clearAuditMaps() {
	sc.auditGKs = shrinkOrClearMap(sc.auditGKs)
	sc.auditRefs = shrinkOrClearMap(sc.auditRefs)
	sc.auditOverflowStates = shrinkOrClearMap(sc.auditOverflowStates)
	sc.auditTextStates = shrinkOrClearMap(sc.auditTextStates)
	sc.auditScrollCtrls = shrinkOrClearMap(sc.auditScrollCtrls)
	sc.auditFailed = shrinkOrClearSlice(sc.auditFailed)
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

func (p *framePipeline) currentFocusedNodeID() NodeID {
	if p == nil {
		return 0
	}
	if p.verifyOnly {
		if p.tree != nil {
			return p.tree.verifyFocusedID
		}
		return 0
	}
	if p.win == nil {
		return 0
	}
	return p.win.focus.nodeID
}

func (p *framePipeline) postLayoutScopeRoot(domainOverlayID NodeID) *RenderNode {
	if domainOverlayID.Valid() {
		return p.tree.arena.resolve(domainOverlayID)
	}
	return p.tree.rootNode()
}

func (p *framePipeline) runPostLayoutPhaseForDomain(st *presentRestartState, s *overlayScratch, domainOverlayID NodeID) (needMainRestart bool) {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.virtualScrollCount == 0 {
		p.clearStalePostLayoutDirtyWhenEmpty(domainOverlayID)
		_ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil)
		return false
	}
	scopeRoot := p.postLayoutScopeRoot(domainOverlayID)
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 {
		_ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil)
		return false
	}
	hasCmds := st != nil && st.scrollBatch.hasUnconsumed()
	if !hasCmds && !domainHasPostLayoutDirty(scopeRoot, domainOverlayID) {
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

	for round := 0; ; round++ {
		p.markPullableScrollTargets(st, s, domainOverlayID, scopeRoot)
		stepProgressed, restart := p.runPostLayoutStepBDFS(st, s, scopeRoot, domainOverlayID, scale)
		if restart {
			p.flushSurvivingPostLayoutOnErrors()
			return true
		}
		if s != nil && domainOverlayID != 0 && (stepProgressed || (st != nil && st.scrollBatch.hasUnconsumed())) {
			_ = publishOverlayLayerFullToMaps(p.tree, s, domainOverlayID, overlayContentChildren(scopeRoot))
		}
		if stepProgressed && len(p.tree.pinnedRowIDs) > 0 {
			p.syncPinnedRowBindingsForDomain(st, s, domainOverlayID, scale)
		}
		clearPostLayoutSubDirty(scopeRoot, domainOverlayID != 0)
		if st == nil || !st.scrollBatch.hasUnconsumed() {
			break
		}
		if round == maxTightBoxRoundsPerFrame {
			if p.domainHasUnconsumedScrollCmd(st, s, domainOverlayID) {
				p.reportPostLayoutRoundsExceeded(scopeRoot, domainOverlayID != 0)
			}
			break
		}
		if !p.processScrollCommandsForDomain(st, s, domainOverlayID, nil) {
			break
		}
	}
	p.flushSurvivingPostLayoutOnErrors()
	completedNormally = true
	return false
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

func (p *framePipeline) reportPostLayoutRoundsExceeded(scopeRoot *RenderNode, isOverlay bool) {
	clearAllPostLayoutDirtyInScope(scopeRoot, isOverlay)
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

func (p *framePipeline) markPullableScrollTargets(st *presentRestartState, s *overlayScratch, domainOverlayID NodeID, scopeRoot *RenderNode) {
	if st == nil || st.scrollBatch.empty() {
		return
	}
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret || cmd.kind == scrollCmdFlash || isGeometryScrollCmdKind(cmd.kind) {
			continue
		}
		n := p.resolveScrollCmdCtrlNode(cmd.ctrl, st, s)
		if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
			continue
		}
		if enclosingOverlayID(n) != domainOverlayID {
			continue
		}
		if !p.hasPullableScrollCmd(st, s, n) {
			continue
		}
		markPostLayoutSubDirtyPath(n, scopeRoot)
	}
}

func (p *framePipeline) domainHasUnconsumedScrollCmd(st *presentRestartState, s *overlayScratch, domainOverlayID NodeID) bool {
	if st == nil || st.scrollBatch.empty() {
		return false
	}
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret {
			continue
		}
		if _, domID, found := p.resolveScrollCmdDomainNode(st, s, cmd); found && domID == domainOverlayID {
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
	}
	return false
}

type vsDFSPassState struct {
	scopeRoot       *RenderNode
	domainOverlayID NodeID
	scale           float32
	passContainers  int
	budgetTruncated bool
	stepProgressed  bool
	needMainRestart bool
}

func (p *framePipeline) runPostLayoutStepBDFS(
	st *presentRestartState,
	s *overlayScratch,
	scopeRoot *RenderNode,
	domainOverlayID NodeID,
	scale float32,
) (stepProgressed bool, needMainRestart bool) {
	pass := vsDFSPassState{
		scopeRoot:       scopeRoot,
		domainOverlayID: domainOverlayID,
		scale:           scale,
	}
	if domainOverlayID != 0 {
		for _, ch := range overlayContentChildren(scopeRoot) {
			p.dfsVirtualScrollSubtree(st, s, &pass, ch, 0)
			if pass.needMainRestart {
				return false, true
			}
		}
		return pass.stepProgressed, false
	}
	p.dfsVirtualScrollSubtree(st, s, &pass, scopeRoot, 0)
	if pass.needMainRestart {
		return false, true
	}
	return pass.stepProgressed, false
}

func (p *framePipeline) shouldDescendVirtualScrollNode(n *RenderNode) bool {
	return n.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 ||
		virtualScrollSelfNeedsWork(p.tree, n)
}

func (p *framePipeline) dfsVirtualScrollSubtree(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, n *RenderNode, depth int) {
	if pass.needMainRestart || isStoppedLayerNode(n) {
		return
	}
	if !p.shouldDescendVirtualScrollNode(n) {
		return
	}
	if n.kind != kindVirtualScroll {
		for _, ch := range n.children {
			p.dfsVirtualScrollSubtree(st, s, pass, ch, depth)
			if pass.needMainRestart {
				return
			}
		}
		return
	}
	p.visitVirtualScrollContainerDFS(st, s, pass, n, depth)
}

func (p *framePipeline) visitVirtualScrollContainerDFS(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode, depth int) {
	if depth >= maxVirtualScrollNestDepth {
		p.handleVirtualScrollDepthLimit(vsNode)
		return
	}
	if pass.budgetTruncated {
		p.handleVirtualScrollBudgetTruncated(st, s, pass, vsNode, depth)
		return
	}
	if !virtualScrollSelfNeedsWork(p.tree, vsNode) {
		p.descendVirtualScrollMountedRows(st, s, pass, vsNode, depth+1)
		return
	}
	p.executeSingleVirtualScrollContainer(st, s, pass, vsNode)
	if pass.needMainRestart {
		return
	}
	p.descendVirtualScrollMountedRows(st, s, pass, vsNode, depth+1)
}

func (p *framePipeline) descendVirtualScrollMountedRows(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode, nextDepth int) {
	vc := vsNode.virtualCold()
	if vc == nil {
		return
	}
	for i := range vc.mountedRows {
		rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
		p.dfsVirtualScrollSubtree(st, s, pass, rowNode, nextDepth)
		if pass.needMainRestart {
			return
		}
	}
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

func (p *framePipeline) handleVirtualScrollBudgetTruncated(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode, depth int) {
	if virtualScrollSelfNeedsWork(p.tree, vsNode) {
		p.recordTruncatedVirtualScroll(st, vsNode)
	}
	p.descendVirtualScrollMountedRows(st, s, pass, vsNode, depth+1)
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

func (p *framePipeline) executeSingleVirtualScrollContainer(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode) {
	// 1. Zero-callback, zero-allocation preflight short-circuit on existing placed/window state.
	if !p.hasPullableScrollCmd(st, s, vsNode) && p.tryShortCircuitFromExistingState(vsNode, pass.scale) {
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
	if caught := p.planSingleContainerProtected(st, s, pass, vsNode, plan); caught != nil {
		p.handleSingleContainerPlanPanic(st, s, pass, vsNode, caught)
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
	step2Ctx, progressed1, ok := p.runVirtualScrollStep1(st, s, pass, plan)
	if !ok {
		sc.clearActivePlan()
		return
	}
	if progressed1 {
		pass.stepProgressed = true
	}
	step2Changed := false
	if step2Ctx.runStep2 {
		step2Changed = p.runVirtualScrollStep2(st, s, pass, &step2Ctx, plan.items)
		if step2Changed {
			pass.stepProgressed = true
		}
	}
	if !pass.needMainRestart && s != nil && pass.domainOverlayID != 0 && (progressed1 || step2Changed) {
		p.publishVirtualScrollRowsToOverlayMaps(s, pass.domainOverlayID, vsNode)
	}
	p.clearTruncatedVSRecord(st, vsNode.id)
	sc.clearActivePlan()
}

func (p *framePipeline) publishVirtualScrollRowsToOverlayMaps(s *overlayScratch, domainOverlayID NodeID, vsNode *RenderNode) {
	vc := vsNode.virtualCold()
	if vc == nil {
		return
	}
	for i := range vc.mountedRows {
		if rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID); rowNode != nil && rowNode.flags&flagDead == 0 {
			publishLiveSubtreeRootToOverlayMaps(p.tree, s, domainOverlayID, rowNode)
		}
	}
}

func (p *framePipeline) planSingleContainerProtected(
	st *presentRestartState,
	s *overlayScratch,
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
	p.planVirtualScrollContainer(st, s, pass.domainOverlayID, vsNode, pass.scale, plan)
	completed = true
	return nil
}

func (p *framePipeline) handleSingleContainerPlanPanic(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	caught any,
) {
	p.postLayoutScratch.clearActivePlan()
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	p.recoverBoundaryCascadeTxWithMode(
		vsNode.parentPtr,
		recoveredToError(caught),
		p.tree.app.Theme(),
		p.tree.effectiveLayoutDir(),
		seedLayerLive,
		s,
		st,
		nil,
	)
	pass.needMainRestart = true
}

func (p *framePipeline) buildPostLayoutBaseCx() *Cx {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	return baseCx
}
