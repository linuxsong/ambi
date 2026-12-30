package core

type postLayoutScratch struct {
	cmdProjMap          map[NodeID]*virtualProjectedMetrics
	cmdProjBuf          []virtualProjectedMetrics
	cmdSkippedNodes     map[NodeID]struct{}
	cmdAppliedNodes     map[NodeID]struct{}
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

func (sc *postLayoutScratch) clearCmdProjExtents() {
	for i := range sc.cmdProjBuf {
		sc.cmdProjBuf[i].releaseOwnedExtents()
	}
	sc.cmdProjBuf = shrinkOrClearSlice(sc.cmdProjBuf)
	sc.cmdProjMap = shrinkOrClearMap(sc.cmdProjMap)
	sc.cmdSkippedNodes = shrinkOrClearMap(sc.cmdSkippedNodes)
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
}

func (sc *postLayoutScratch) resetDomain() {
	sc.clearCmdProjExtents()
	sc.clearActivePlan()
	sc.cmdAppliedNodes = shrinkOrClearMap(sc.cmdAppliedNodes)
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
		_, _ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil, nil, nil, nil)
		return false
	}
	scopeRoot := p.postLayoutScopeRoot(domainOverlayID)
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 {
		_, _ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil, nil, nil, nil)
		return false
	}
	hasCmds := st != nil && st.scrollBatch.hasUnconsumed()
	hasTombstones := st != nil && len(st.tombstoneGKs) > 0
	if !hasCmds && !hasTombstones && !domainHasPostLayoutDirty(scopeRoot, domainOverlayID) {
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

	for round := range maxTightBoxRoundsPerFrame {
		// Step A: consume scroll commands and ensure applied deep targets are reachable in DFS.
		cmdProgressed, cmdDeferred := p.runPostLayoutStepACommands(st, s, domainOverlayID, scopeRoot, scale, round == 0)

		// Step B: single-container DFS pass with 2-step pipeline (Step 1 reconcile -> Step 2 style/layout/place).
		stepProgressed, restart := p.runPostLayoutStepBDFS(st, s, scopeRoot, domainOverlayID, scale)
		if restart {
			p.flushSurvivingPostLayoutOnErrors()
			return true
		}
		if stepProgressed && len(p.tree.pinnedRowIDs) > 0 {
			p.syncPinnedRowBindingsForDomain(st, s, domainOverlayID, scale)
		}
		clearPostLayoutSubDirty(scopeRoot, domainOverlayID != 0)
		if !(cmdProgressed || stepProgressed || cmdDeferred) || st == nil || !st.scrollBatch.hasUnconsumed() {
			p.flushSurvivingPostLayoutOnErrors()
			completedNormally = true
			return false
		}
	}
	p.flushSurvivingPostLayoutOnErrors()
	completedNormally = true
	p.reportPostLayoutRoundsExceeded(scopeRoot, domainOverlayID != 0)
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

func (p *framePipeline) runPostLayoutStepACommands(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scopeRoot *RenderNode,
	scale float32,
	deferDirtyTargets bool,
) (progressed bool, deferred bool) {
	sc := &p.postLayoutScratch
	sc.clearCmdProjExtents()
	sc.cmdAppliedNodes = shrinkOrClearMap(sc.cmdAppliedNodes)
	if st == nil || !st.scrollBatch.hasUnconsumed() {
		return false, false
	}
	var deferredBuf [4]NodeID
	var deferredCtrls []NodeID
	if deferDirtyTargets {
		deferredCtrls = p.collectDeferredScrollCtrlNodes(st, s, domainOverlayID, deferredBuf[:0])
	}
	p.preprojectScrollCommandContainers(st, s, domainOverlayID, scale, deferredCtrls)
	if sc.cmdAppliedNodes == nil && len(sc.cmdProjMap) > 0 {
		sc.cmdAppliedNodes = make(map[NodeID]struct{}, len(sc.cmdProjMap))
	}
	progressed, deferred = p.processScrollCommandsForDomain(st, s, domainOverlayID, sc.cmdProjMap, sc.cmdSkippedNodes, sc.cmdAppliedNodes, deferredCtrls)
	sc.clearCmdProjExtents()
	for id := range sc.cmdAppliedNodes {
		n := p.tree.arena.resolve(id)
		markPostLayoutSubDirtyPath(n, scopeRoot)
	}
	return progressed, deferred
}

func (p *framePipeline) preprojectIntermediateVirtualAncestors(start, stop *RenderNode, scale float32) {
	for cur := start; cur != nil && cur != stop && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.kind == kindVirtualScroll {
			p.projectVirtualScrollMetricsForCmd(cur, scale)
		}
	}
}

func (p *framePipeline) preprojectScrollCommandContainers(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
	deferredCtrls []NodeID,
) {
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret || cmd.kind == scrollCmdFlash {
			continue
		}
		domNode, domID, found := p.resolveScrollCmdDomainNode(st, s, cmd)
		if !found || domID != domainOverlayID || domNode == nil {
			continue
		}
		if len(deferredCtrls) > 0 && p.shouldDeferScrollCmd(cmd, domNode, deferredCtrls) {
			continue
		}
		if isIntoViewCmdKind(cmd.kind) {
			p.preprojectIntermediateVirtualAncestors(domNode.parentPtr, nil, scale)
			continue
		}
		if domNode.kind == kindVirtualScroll {
			p.projectVirtualScrollMetricsForCmd(domNode, scale)
		}
		if cmd.kind == scrollCmdToNode {
			rawTarget := p.resolveScrollCmdNode(cmd.targetNodeID)
			if targetGeom, same := isSameLayerScrollTarget(domNode, rawTarget); same {
				p.preprojectIntermediateVirtualAncestors(targetGeom.parentPtr, domNode, scale)
			}
		}
	}
}

func enterBuildPhaseIfLive(app *App, op string) (phaseToken, bool) {
	if app == nil || app.isVerifyReadOnly() {
		return phaseToken{}, false
	}
	return app.enterPhaseOp(phaseBuild, op), true
}

func (p *framePipeline) projectVirtualScrollMetricsForCmd(n *RenderNode, scale float32) {
	sc := &p.postLayoutScratch
	if sc.cmdProjMap != nil {
		if _, ok := sc.cmdProjMap[n.id]; ok {
			return
		}
	}
	if sc.cmdSkippedNodes != nil {
		if _, skipped := sc.cmdSkippedNodes[n.id]; skipped {
			return
		}
	}
	var proj virtualProjectedMetrics
	var caught any
	func() {
		tok, entered := enterBuildPhaseIfLive(p.tree.app, "VirtualScroll.PhaseA")
		completed := false
		defer func() {
			if entered {
				tok.leave(completed)
			}
			if r := recover(); r != nil {
				caught = r
			}
		}()
		p.projectVirtualScrollMetrics(n, scale, false, &proj)
		completed = true
	}()
	if caught != nil {
		proj.releaseOwnedExtents()
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		if sc.cmdSkippedNodes == nil {
			sc.cmdSkippedNodes = make(map[NodeID]struct{}, 4)
		}
		sc.cmdSkippedNodes[n.id] = struct{}{}
		return
	}
	sc.cmdProjBuf = append(sc.cmdProjBuf, proj)
	if sc.cmdProjMap == nil {
		sc.cmdProjMap = make(map[NodeID]*virtualProjectedMetrics, 4)
	}
	// Re-point map values after append in case backing array grew.
	for idx := range sc.cmdProjBuf {
		entry := &sc.cmdProjBuf[idx]
		if entry.ownsProjectedExtents {
			entry.extentsPtr = &entry.projectedExtents
		}
		sc.cmdProjMap[entry.node.id] = entry
	}
}

// --- Single-Container DFS Step B Execution ---

func virtualScrollSelfNeedsWork(t *treeStore, n *RenderNode, cmdApplied map[NodeID]struct{}) bool {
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
	if cmdApplied != nil {
		if _, ok := cmdApplied[n.id]; ok {
			return true
		}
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

func (p *framePipeline) shouldDescendVirtualScrollNode(st *presentRestartState, n *RenderNode) bool {
	if st != nil && len(st.tombstoneGKs) > 0 {
		return true
	}
	sc := &p.postLayoutScratch
	return n.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 ||
		virtualScrollSelfNeedsWork(p.tree, n, sc.cmdAppliedNodes)
}

func nonDeferredShellHitsTombstone(n *RenderNode, tombstones map[GlobalKey]struct{}) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	if gk := n.globalKey(); gk.Valid() {
		if _, hit := tombstones[gk]; hit {
			return true
		}
	}
	if n.isDeferredReconcileHost() {
		return false
	}
	for _, ch := range n.children {
		if isLiveDirectChildOf(ch, n) && nonDeferredShellHitsTombstone(ch, tombstones) {
			return true
		}
	}
	return false
}

// virtualScrollDirectShellHitsTombstone reports whether any live direct mounted
// row shell of vsNode holds a GlobalKey present in tombstones, stopping at
// deferred reconcile hosts (nested VirtualScroll / Overlay) to match
// markExistingActive and collectShellOwnedNodes. Zero heap allocations.
func virtualScrollDirectShellHitsTombstone(t *treeStore, vsNode *RenderNode, tombstones map[GlobalKey]struct{}) bool {
	if t == nil || vsNode == nil || len(tombstones) == 0 {
		return false
	}
	vc := vsNode.virtualCold()
	if vc == nil || len(vc.mountedRows) == 0 {
		return false
	}
	for i := range vc.mountedRows {
		rowNode := t.arena.resolve(vc.mountedRows[i].nodeID)
		if isLiveDirectChildOf(rowNode, vsNode) && nonDeferredShellHitsTombstone(rowNode, tombstones) {
			return true
		}
	}
	return false
}

func (p *framePipeline) dfsVirtualScrollSubtree(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, n *RenderNode, depth int) {
	if pass.needMainRestart || isStoppedLayerNode(n) {
		return
	}
	if !p.shouldDescendVirtualScrollNode(st, n) {
		if s != nil {
			publishLiveVirtualRowsInOverlayDFS(p.tree, s, pass.domainOverlayID, n)
		}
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
	sc := &p.postLayoutScratch
	forceStep1 := st != nil && len(st.tombstoneGKs) > 0 &&
		virtualScrollDirectShellHitsTombstone(p.tree, vsNode, st.tombstoneGKs)
	if !virtualScrollSelfNeedsWork(p.tree, vsNode, sc.cmdAppliedNodes) && !forceStep1 {
		if s != nil {
			// Conflict arbitration runs uniformly at processSingleOverlay tail.
			_ = publishLiveSubtreeToOverlayMaps(p.tree, s, pass.domainOverlayID, vsNode.children)
		}
		p.descendVirtualScrollMountedRows(st, s, pass, vsNode, depth+1)
		return
	}
	p.executeSingleVirtualScrollContainer(st, s, pass, vsNode, forceStep1)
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
	sc := &p.postLayoutScratch
	if virtualScrollSelfNeedsWork(p.tree, vsNode, sc.cmdAppliedNodes) || vsNode.dirty&subDirtyPostLayout != 0 {
		if vc := vsNode.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vsNode, vc, next)
		}
		clearAllPostLayoutDirtyInScope(vsNode, false)
	}
}

func (p *framePipeline) handleVirtualScrollBudgetTruncated(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode, depth int) {
	sc := &p.postLayoutScratch
	if virtualScrollSelfNeedsWork(p.tree, vsNode, sc.cmdAppliedNodes) {
		p.recordTruncatedVirtualScroll(st, vsNode)
	}
	if s != nil {
		// Conflict arbitration runs uniformly at processSingleOverlay tail.
		_ = publishLiveSubtreeToOverlayMaps(p.tree, s, pass.domainOverlayID, vsNode.children)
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

func (p *framePipeline) executeSingleVirtualScrollContainer(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode, forceStep1 bool) {
	// 1. Zero-callback, zero-allocation preflight short-circuit on existing placed/window state.
	if !forceStep1 && p.tryShortCircuitFromExistingState(vsNode, pass.scale) {
		if s != nil {
			// Conflict arbitration runs uniformly at processSingleOverlay tail.
			_ = publishLiveSubtreeToOverlayMaps(p.tree, s, pass.domainOverlayID, vsNode.children)
		}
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

	// 3. Project metrics, compute window, re-check post-projection short-circuit, and classify row actions.
	sc := &p.postLayoutScratch
	sc.clearActivePlan()
	plan := &sc.activePlan
	if caught := p.planSingleContainerProtected(pass, vsNode, plan, forceStep1); caught != nil {
		p.handleSingleContainerPlanPanic(st, s, pass, vsNode, caught)
		return
	}
	if plan.shortCircuit {
		if s != nil {
			// Conflict arbitration runs uniformly at processSingleOverlay tail.
			_ = publishLiveSubtreeToOverlayMaps(p.tree, s, pass.domainOverlayID, vsNode.children)
		}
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
	if step2Ctx.runStep2 {
		if p.runVirtualScrollStep2(st, s, pass, &step2Ctx, plan.items) {
			pass.stepProgressed = true
		}
	}
	p.clearTruncatedVSRecord(st, vsNode.id)
	sc.clearActivePlan()
}

func (p *framePipeline) planSingleContainerProtected(
	pass *vsDFSPassState,
	vsNode *RenderNode,
	plan *virtualContainerPlan,
	forceStep1 bool,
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
	p.planVirtualScrollContainer(vsNode, pass.scale, plan, forceStep1)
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
	p.recoverBoundaryCascadeTxWithHook(
		vsNode.parentPtr,
		recoveredToError(caught),
		p.tree.app.Theme(),
		p.tree.effectiveLayoutDir(),
		seedMainDomainLive,
		s,
		st,
		nil,
		vsNode,
		nil,
	)
	pass.needMainRestart = true
}

func (p *framePipeline) buildPostLayoutBaseCx() *Cx {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	return baseCx
}
