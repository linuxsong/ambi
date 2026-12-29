package core

type postLayoutScratch struct {
	cmdProjMap                 map[NodeID]*virtualProjectedMetrics
	cmdProjBuf                 []virtualProjectedMetrics
	cmdSkippedNodes            map[NodeID]struct{}
	cmdAppliedNodes            map[NodeID]struct{}
	handleUndo                 domainHandleUndoLog
	forcedAuditHosts           map[NodeID]struct{}
	forcedAuditAncestors       map[NodeID]struct{}
	domainGlobalKeyOwners      map[GlobalKey][]NodeID
	domainGlobalKeyOwnersReady bool
	pendingDiagErrors          []pendingPostLayoutDiag
	pendingDiagSigUndo         []pendingDiagSigUndoEntry
	pendingOnErrors            []pendingPostLayoutOnError
	activePlan                 virtualContainerPlan
	activeTx                   virtualContainerTx
	targetIndices              []int
	scratchKeyIdx              map[string]int
	oldKeyPos                  map[string]int
	mainGKs                    map[GlobalKey]NodeID
	mainRefs                   map[*Ref]NodeID
	mainOverflowStates         map[*OverflowState]NodeID
	mainTextStates             map[*TextFieldState]NodeID
	mainScrollCtrls            map[*ScrollController]NodeID
	domainHandlesReady         bool
	domainHandles              domainHandleMaps
	roVRC                      verifyReadContext
	roAttached                 bool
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

func (sc *postLayoutScratch) clearRoundAuditState() {
	sc.forcedAuditHosts = shrinkOrClearMap(sc.forcedAuditHosts)
	sc.forcedAuditAncestors = shrinkOrClearMap(sc.forcedAuditAncestors)
	sc.domainGlobalKeyOwners = shrinkOrClearMap(sc.domainGlobalKeyOwners)
	sc.domainGlobalKeyOwnersReady = false
}

func (sc *postLayoutScratch) isForcedAuditHost(id NodeID) bool {
	if sc.forcedAuditHosts == nil {
		return false
	}
	_, ok := sc.forcedAuditHosts[id]
	return ok
}

func (sc *postLayoutScratch) isForcedAuditAncestor(id NodeID) bool {
	if sc.forcedAuditAncestors == nil {
		return false
	}
	_, ok := sc.forcedAuditAncestors[id]
	return ok
}

func (sc *postLayoutScratch) clearActivePlanAndTx() {
	sc.activePlan.proj.releaseOwnedExtents()
	sc.activePlan = virtualContainerPlan{}
	sc.activeTx = virtualContainerTx{}
}

func (sc *postLayoutScratch) resetDomain() {
	sc.clearCmdProjExtents()
	sc.clearActivePlanAndTx()
	sc.cmdAppliedNodes = shrinkOrClearMap(sc.cmdAppliedNodes)
	sc.handleUndo.clear()
	sc.clearRoundAuditState()
	sc.pendingDiagErrors = shrinkOrClearSlice(sc.pendingDiagErrors)
	sc.pendingDiagSigUndo = shrinkOrClearSlice(sc.pendingDiagSigUndo)
	sc.pendingOnErrors = shrinkOrClearSlice(sc.pendingOnErrors)
	sc.targetIndices = shrinkOrClearSlice(sc.targetIndices)
	sc.scratchKeyIdx = shrinkOrClearMap(sc.scratchKeyIdx)
	sc.oldKeyPos = shrinkOrClearMap(sc.oldKeyPos)
	sc.mainGKs = shrinkOrClearMap(sc.mainGKs)
	sc.mainRefs = shrinkOrClearMap(sc.mainRefs)
	sc.mainOverflowStates = shrinkOrClearMap(sc.mainOverflowStates)
	sc.mainTextStates = shrinkOrClearMap(sc.mainTextStates)
	sc.mainScrollCtrls = shrinkOrClearMap(sc.mainScrollCtrls)
	sc.domainHandlesReady = false
	sc.domainHandles = domainHandleMaps{}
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
	requireFullHandleAudit := s != nil || p.verifyOnly || (domainOverlayID == 0 && (st.mainRecovered || st.phase1Ran))
	hasCmds := st != nil && st.scrollBatch.hasUnconsumed()
	if !requireFullHandleAudit && !hasCmds && scopeRoot.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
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
		// 1. Start of every round (BEFORE Step A): clear forcedAudit* and lazy GK owners.
		sc.clearRoundAuditState()

		// 2. Step A: consume scroll commands and record deep cmdApplied ancestor trails.
		cmdProgressed, cmdDeferred := p.runPostLayoutStepACommands(st, s, domainOverlayID, scopeRoot, scale, round == 0)

		// 3. Round >= 1 reprobe (strictly AFTER Step A, BEFORE Step B).
		if round >= 1 {
			requireFullHandleAudit = true
			if s == nil {
				p.resetMainDomainHandlesForReprobe(st)
			} else {
				p.purgeDomainVirtualRowsFromOverlayMaps(scopeRoot, s)
			}
		}

		// 4. Step B: single-container DFS pass.
		stepProgressed, restart := p.runPostLayoutStepBDFS(st, s, scopeRoot, domainOverlayID, scale, requireFullHandleAudit)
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
	p.flushSurvivingPostLayoutDiagnostics()
	p.reportPostLayoutRoundsExceeded(scopeRoot, domainOverlayID != 0)
	return false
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
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		p.markForcedAuditAncestors(n.parentPtr, scopeRoot)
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
	scopeRoot              *RenderNode
	domainOverlayID        NodeID
	scale                  float32
	requireFullHandleAudit bool
	passContainers         int
	budgetTruncated        bool
	stepProgressed         bool
	needMainRestart        bool
}

func (p *framePipeline) runPostLayoutStepBDFS(
	st *presentRestartState,
	s *overlayScratch,
	scopeRoot *RenderNode,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
) (stepProgressed bool, needMainRestart bool) {
	pass := vsDFSPassState{
		scopeRoot:              scopeRoot,
		domainOverlayID:        domainOverlayID,
		scale:                  scale,
		requireFullHandleAudit: requireFullHandleAudit,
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

func (p *framePipeline) shouldDescendVirtualScrollNode(pass *vsDFSPassState, n *RenderNode) bool {
	sc := &p.postLayoutScratch
	return pass.requireFullHandleAudit ||
		n.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 ||
		virtualScrollSelfNeedsWork(p.tree, n, sc.cmdAppliedNodes) ||
		sc.isForcedAuditHost(n.id) ||
		sc.isForcedAuditAncestor(n.id)
}

func (p *framePipeline) dfsVirtualScrollSubtree(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, n *RenderNode, depth int) {
	if pass.needMainRestart || isStoppedLayerNode(n) {
		return
	}
	if !p.shouldDescendVirtualScrollNode(pass, n) {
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
		p.handleVirtualScrollDepthLimit(st, s, pass, vsNode)
		return
	}
	if pass.budgetTruncated {
		p.handleVirtualScrollBudgetTruncated(st, s, pass, vsNode, depth)
		return
	}
	sc := &p.postLayoutScratch
	if !virtualScrollSelfNeedsWork(p.tree, vsNode, sc.cmdAppliedNodes) {
		if pass.requireFullHandleAudit || sc.isForcedAuditHost(vsNode.id) {
			if p.auditContainerReadOnlyAndCommit(st, s, pass, vsNode, false) {
				return
			}
		}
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

func (p *framePipeline) handleVirtualScrollDepthLimit(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode) {
	sc := &p.postLayoutScratch
	if pass.requireFullHandleAudit || sc.isForcedAuditHost(vsNode.id) || sc.isForcedAuditAncestor(vsNode.id) {
		if p.auditContainerReadOnlyAndCommit(st, s, pass, vsNode, true) {
			return
		}
	}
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
		if vc := vsNode.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vsNode, vc, next)
		}
		p.tree.markDirty(vsNode, dirtyPostLayout)
	}
	if pass.requireFullHandleAudit || sc.isForcedAuditHost(vsNode.id) {
		if p.auditContainerReadOnlyAndCommit(st, s, pass, vsNode, false) {
			return
		}
	}
	p.descendVirtualScrollMountedRows(st, s, pass, vsNode, depth+1)
}

func (p *framePipeline) executeSingleVirtualScrollContainer(st *presentRestartState, s *overlayScratch, pass *vsDFSPassState, vsNode *RenderNode) {
	sc := &p.postLayoutScratch
	for attempt := 0; ; attempt++ {
		sc.clearActivePlanAndTx()
		plan := &sc.activePlan
		if caught := p.planSingleContainerPhaseA(pass, vsNode, plan); caught != nil {
			p.handleSingleContainerPhaseAPanic(st, s, pass, vsNode, plan, caught)
			return
		}

		if plan.shortCircuit {
			sc.clearActivePlanAndTx()
			if attempt == 0 && (pass.requireFullHandleAudit || sc.isForcedAuditHost(vsNode.id)) {
				if p.auditContainerReadOnlyAndCommit(st, s, pass, vsNode, false) {
					return
				}
			}
			vsNode.dirty &^= dirtyPostLayout
			return
		}

		if p.checkStage2BudgetExceededForAttempt(st, s, pass, vsNode, plan, attempt) {
			sc.clearActivePlanAndTx()
			return
		}

		if caught := p.buildSingleContainerStage1PhaseA(plan); caught != nil {
			p.handleSingleContainerPhaseAPanic(st, s, pass, vsNode, plan, caught)
			return
		}

		p.ensureDomainHandles(st, s, pass.domainOverlayID)
		dm := sc.domainHandles
		sc.handleUndo.begin(dm)
		if attempt > 0 {
			p.stripContainerMountedRowsFromDomainMapsUndo(vsNode, &sc.handleUndo)
		}

		tx := &sc.activeTx
		isRetry, phaseBCaught := p.runSingleContainerPhaseB(st, pass, dm, plan, tx)
		if phaseBCaught != nil {
			p.rollbackSingleContainerPhaseB(st, s, pass, dm, plan, tx, phaseBCaught)
			sc.clearActivePlanAndTx()
			pass.needMainRestart = true
			return
		}

		if p.finalizeSingleVirtualScrollContainer(st, s, dm, pass.domainOverlayID, plan, tx, isRetry) {
			pass.stepProgressed = true
		}
		sc.handleUndo.clear()
		sc.clearActivePlanAndTx()
		if !isRetry {
			return
		}
	}
}

func (p *framePipeline) handleSingleContainerPhaseAPanic(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	plan *virtualContainerPlan,
	caught any,
) {
	rollbackSingleVirtualScrollStage1(plan)
	p.postLayoutScratch.clearActivePlanAndTx()
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	seedSnap := p.buildPhase3bEscapeSeedSnap(
		st,
		s,
		pass,
		p.postLayoutScratch.domainHandles,
		p.postLayoutScratch.domainHandlesReady,
		vsNode,
	)
	p.recoverPostLayoutPanic(vsNode.parentPtr, nil, seedSnap, caught, s, st)
	pass.needMainRestart = true
}

func (p *framePipeline) checkStage2BudgetExceededForAttempt(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	plan *virtualContainerPlan,
	attempt int,
) bool {
	overPass := pass.passContainers+1 > maxVirtualScrollContainersPerPass
	overFrame := st != nil && st.frameStage2Count+1 > maxVirtualScrollTotalStage2PerFrame
	if !overPass && !overFrame {
		pass.passContainers++
		if st != nil {
			st.frameStage2Count++
		}
		return false
	}
	rollbackSingleVirtualScrollStage1(plan)
	pass.budgetTruncated = true
	if plan.vc != nil {
		next := plan.vc.diagSig
		next.nestBudgetExceeded = true
		p.queueVirtualDiagChanges(vsNode, plan.vc, next)
	}
	p.tree.markDirty(vsNode, dirtyPostLayout)
	if attempt == 0 && (pass.requireFullHandleAudit || p.postLayoutScratch.isForcedAuditHost(vsNode.id)) {
		_ = p.auditContainerReadOnlyAndCommit(st, s, pass, vsNode, false)
	}
	return true
}

func (p *framePipeline) planSingleContainerPhaseA(
	pass *vsDFSPassState,
	vsNode *RenderNode,
	plan *virtualContainerPlan,
) (caught any) {
	tok, entered := enterBuildPhaseIfLive(p.tree.app, "VirtualScroll.PhaseA")
	completed := false
	defer func() {
		p.releasePhaseAROVRC()
		if entered {
			tok.leave(completed)
		}
		if r := recover(); r != nil {
			caught = r
		}
	}()
	p.planVirtualScrollContainer(vsNode, pass.scale, plan)
	completed = true
	p.releasePhaseAROVRC()
	return nil
}

func (p *framePipeline) buildSingleContainerStage1PhaseA(
	plan *virtualContainerPlan,
) (caught any) {
	if plan.emptyOrInvalid {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	domainBaseCx := p.buildPostLayoutBaseCx()
	p.planVirtualScrollStage1(domainBaseCx, plan)
	return nil
}

func (p *framePipeline) buildPostLayoutBaseCx() *Cx {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	return baseCx
}
