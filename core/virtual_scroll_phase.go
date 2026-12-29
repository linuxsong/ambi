package core

type postLayoutScratch struct {
	cmdProjMap           map[NodeID]*virtualProjectedMetrics
	cmdProjBuf           []virtualProjectedMetrics
	cmdSkippedNodes      map[NodeID]struct{}
	cmdAppliedNodes      map[NodeID]struct{}
	workContainers       []*RenderNode
	auditOnlyContainers  []*RenderNode
	pendingNextLevel     []*RenderNode
	retryLevelContainers []*RenderNode
	levelPlans           []virtualContainerPlan
	levelTxs             []virtualContainerTx
	handleUndo           domainHandleUndoLog
	levelSeenGlobalKeys  map[GlobalKey]NodeID
	barrierExcludeIDs    map[NodeID]struct{}
	barrierSeenGKs       map[GlobalKey]NodeID
	barrierSeenRefs      map[*Ref]NodeID
	barrierSeenOverflow  map[*OverflowState]NodeID
	barrierSeenText      map[*TextFieldState]NodeID
	barrierSeenScroll    map[*ScrollController]NodeID
	pendingDiagErrors    []pendingPostLayoutDiag
	targetIndices        []int
	scratchKeyIdx        map[string]int
	oldKeyPos            map[string]int
	mainGKs              map[GlobalKey]NodeID
	mainRefs             map[*Ref]NodeID
	mainOverflowStates   map[*OverflowState]NodeID
	mainTextStates       map[*TextFieldState]NodeID
	mainScrollCtrls      map[*ScrollController]NodeID
	domainHandlesReady   bool
	domainHandles        domainHandleMaps
	unwindDirtyIDs       []NodeID
	roVRC                verifyReadContext
	roAttached           bool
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

func (sc *postLayoutScratch) clearLevelPlans() {
	for i := range sc.levelPlans {
		sc.levelPlans[i].proj.releaseOwnedExtents()
	}
	sc.levelPlans = shrinkOrClearSlice(sc.levelPlans)
	sc.levelTxs = shrinkOrClearSlice(sc.levelTxs)
}

func (sc *postLayoutScratch) resetDomain() {
	sc.clearCmdProjExtents()
	sc.clearLevelPlans()
	sc.cmdAppliedNodes = shrinkOrClearMap(sc.cmdAppliedNodes)
	sc.workContainers = shrinkOrClearSlice(sc.workContainers)
	sc.auditOnlyContainers = shrinkOrClearSlice(sc.auditOnlyContainers)
	sc.pendingNextLevel = shrinkOrClearSlice(sc.pendingNextLevel)
	sc.retryLevelContainers = shrinkOrClearSlice(sc.retryLevelContainers)
	sc.handleUndo.clear()
	sc.levelSeenGlobalKeys = shrinkOrClearMap(sc.levelSeenGlobalKeys)
	sc.barrierExcludeIDs = shrinkOrClearMap(sc.barrierExcludeIDs)
	sc.barrierSeenGKs = shrinkOrClearMap(sc.barrierSeenGKs)
	sc.barrierSeenRefs = shrinkOrClearMap(sc.barrierSeenRefs)
	sc.barrierSeenOverflow = shrinkOrClearMap(sc.barrierSeenOverflow)
	sc.barrierSeenText = shrinkOrClearMap(sc.barrierSeenText)
	sc.barrierSeenScroll = shrinkOrClearMap(sc.barrierSeenScroll)
	sc.pendingDiagErrors = shrinkOrClearSlice(sc.pendingDiagErrors)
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
	sc.unwindDirtyIDs = shrinkOrClearSlice(sc.unwindDirtyIDs)
}

func (p *framePipeline) unwindVirtualScrollDirty() {
	if p == nil || p.tree == nil {
		return
	}
	sc := &p.postLayoutScratch
	for _, id := range sc.unwindDirtyIDs {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 && n.kind == kindVirtualScroll {
			p.tree.markDirty(n, dirtyPostLayout)
		}
	}
	sc.resetDomain()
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
		_ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil, nil, nil)
		return false
	}
	scopeRoot := p.postLayoutScopeRoot(domainOverlayID)
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 {
		_ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil, nil, nil)
		return false
	}
	requireFullHandleAudit := s != nil || (domainOverlayID == 0 && (st.mainRecovered || st.phase1Ran))
	hasCmds := st != nil && st.scrollBatch.hasUnconsumed()
	if !requireFullHandleAudit && !hasCmds && scopeRoot.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
		return false
	}

	sc := &p.postLayoutScratch
	defer sc.resetDomain()
	scale := normalizeScale(p.tree.presentedScale)

	for range maxTightBoxRoundsPerFrame {
		cmdProgressed := p.runPostLayoutStepACommands(st, s, domainOverlayID, scale)
		stepProgressed, restart := p.runPostLayoutStepBLevels(st, s, scopeRoot, domainOverlayID, scale, requireFullHandleAudit)
		if restart {
			return true
		}
		clearPostLayoutSubDirty(scopeRoot, domainOverlayID != 0)
		requireFullHandleAudit = false
		if !(cmdProgressed || stepProgressed) || st == nil || !st.scrollBatch.hasUnconsumed() {
			return false
		}
	}
	p.reportPostLayoutRoundsExceeded(scopeRoot, domainOverlayID != 0)
	return false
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
	scale float32,
) bool {
	p.postLayoutScratch.clearCmdProjExtents()
	p.postLayoutScratch.cmdAppliedNodes = shrinkOrClearMap(p.postLayoutScratch.cmdAppliedNodes)
	if st == nil || !st.scrollBatch.hasUnconsumed() {
		return false
	}
	p.preprojectScrollCommandContainers(st, s, domainOverlayID, scale)
	if p.postLayoutScratch.cmdAppliedNodes == nil && len(p.postLayoutScratch.cmdProjMap) > 0 {
		p.postLayoutScratch.cmdAppliedNodes = make(map[NodeID]struct{}, len(p.postLayoutScratch.cmdProjMap))
	}
	progressed := p.processScrollCommandsForDomain(st, s, domainOverlayID, p.postLayoutScratch.cmdProjMap, p.postLayoutScratch.cmdSkippedNodes, p.postLayoutScratch.cmdAppliedNodes)
	p.postLayoutScratch.clearCmdProjExtents()
	return progressed
}

func (p *framePipeline) preprojectScrollCommandContainers(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
) {
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret {
			continue
		}
		domNode, domID, found := p.resolveScrollCmdDomainNode(st, s, cmd)
		if !found || domID != domainOverlayID || domNode == nil {
			continue
		}
		if !isIntoViewCmdKind(cmd.kind) {
			if domNode.kind == kindVirtualScroll {
				p.projectVirtualScrollMetricsForCmd(domNode, scale)
			}
			continue
		}
		for cur := domNode.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
			if cur.kind == kindVirtualScroll {
				p.projectVirtualScrollMetricsForCmd(cur, scale)
			}
		}
	}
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
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		p.projectVirtualScrollMetrics(n, scale, false, &proj)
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

func virtualScrollNeedsWork(n *RenderNode, cmdApplied map[NodeID]struct{}) bool {
	if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
		return false
	}
	if n.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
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
	return false
}

func collectTopLevelVirtualScrolls(
	scopeRoot *RenderNode,
	isOverlayRoot bool,
	requireAudit bool,
	cmdApplied map[NodeID]struct{},
	work *[]*RenderNode,
	audit *[]*RenderNode,
) {
	if isOverlayRoot {
		for _, ch := range overlayContentChildren(scopeRoot) {
			collectVirtualScrollsDFS(ch, requireAudit, cmdApplied, work, audit)
		}
		return
	}
	collectVirtualScrollsDFS(scopeRoot, requireAudit, cmdApplied, work, audit)
}

func collectVirtualScrollsDFS(
	n *RenderNode,
	requireAudit bool,
	cmdApplied map[NodeID]struct{},
	work *[]*RenderNode,
	audit *[]*RenderNode,
) {
	if isStoppedLayerNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		if virtualScrollNeedsWork(n, cmdApplied) {
			*work = append(*work, n)
		} else if requireAudit {
			*audit = append(*audit, n)
		}
		return
	}
	for _, ch := range n.children {
		collectVirtualScrollsDFS(ch, requireAudit, cmdApplied, work, audit)
	}
}

func (p *framePipeline) runPostLayoutStepBLevels(
	st *presentRestartState,
	s *overlayScratch,
	scopeRoot *RenderNode,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
) (stepProgressed bool, needMainRestart bool) {
	sc := &p.postLayoutScratch
	sc.workContainers = sc.workContainers[:0]
	sc.auditOnlyContainers = sc.auditOnlyContainers[:0]
	sc.pendingNextLevel = sc.pendingNextLevel[:0]
	sc.retryLevelContainers = sc.retryLevelContainers[:0]
	collectTopLevelVirtualScrolls(scopeRoot, domainOverlayID != 0, requireFullHandleAudit, sc.cmdAppliedNodes, &sc.workContainers, &sc.auditOnlyContainers)

	depth := 0
	passContainers := 0
	for len(sc.workContainers) > 0 || len(sc.auditOnlyContainers) > 0 {
		if depth >= maxVirtualScrollNestDepth {
			if requireFullHandleAudit && p.auditAndCommitTruncatedContainers(st, s, domainOverlayID, sc.workContainers, sc.auditOnlyContainers) {
				return false, true
			}
			p.handleDepthBudgetExceeded(sc.workContainers)
			break
		}
		batch, overflow := splitWorkContainersByBudget(sc.workContainers, passContainers)
		passContainers += len(batch)
		progressed, stop, restart := p.executeVirtualScrollLevel(st, s, domainOverlayID, scale, requireFullHandleAudit, batch, overflow, sc.auditOnlyContainers)
		if restart {
			return false, true
		}
		if progressed {
			stepProgressed = true
		}
		if stop {
			break
		}
		if len(overflow) > 0 {
			for _, retryHost := range sc.retryLevelContainers {
				p.tree.markDirty(retryHost, dirtyPostLayout)
			}
			for _, nextHost := range sc.pendingNextLevel {
				p.tree.markDirty(nextHost, dirtyPostLayout)
			}
			if requireFullHandleAudit && p.auditAndCommitTruncatedContainers(st, s, domainOverlayID, batch, sc.pendingNextLevel) {
				return false, true
			}
			break
		}
		if len(sc.retryLevelContainers) > 0 {
			sc.workContainers = append(sc.workContainers[:0], sc.retryLevelContainers...)
			sc.retryLevelContainers = sc.retryLevelContainers[:0]
			sc.auditOnlyContainers = sc.auditOnlyContainers[:0]
			continue
		}
		sc.workContainers = sc.workContainers[:0]
		sc.auditOnlyContainers = sc.auditOnlyContainers[:0]
		classifyNextLevelContainers(sc.pendingNextLevel, requireFullHandleAudit, sc.cmdAppliedNodes, &sc.workContainers, &sc.auditOnlyContainers)
		sc.pendingNextLevel = sc.pendingNextLevel[:0]
		depth++
	}
	return stepProgressed, false
}

func splitWorkContainersByBudget(work []*RenderNode, used int) (batch, overflow []*RenderNode) {
	avail := max(0, maxVirtualScrollContainersPerPass-used)
	if len(work) <= avail {
		return work, nil
	}
	return work[:avail], work[avail:]
}

func classifyNextLevelContainers(
	pending []*RenderNode,
	requireAudit bool,
	cmdApplied map[NodeID]struct{},
	work *[]*RenderNode,
	audit *[]*RenderNode,
) {
	for _, n := range pending {
		if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
			continue
		}
		if virtualScrollNeedsWork(n, cmdApplied) {
			*work = append(*work, n)
		} else if requireAudit {
			*audit = append(*audit, n)
		}
	}
}

func (p *framePipeline) handleDepthBudgetExceeded(work []*RenderNode) {
	for _, n := range work {
		if vc := n.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		n.dirty &^= dirtyPostLayout | subDirtyPostLayout
	}
	p.flushPendingPostLayoutDiagnostics()
}

func (p *framePipeline) executeVirtualScrollLevel(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
	batch []*RenderNode,
	overflow []*RenderNode,
	auditOnly []*RenderNode,
) (progressed bool, stop bool, needMainRestart bool) {
	sc := &p.postLayoutScratch
	sc.clearLevelPlans()
	sc.levelPlans = growSliceZero(sc.levelPlans, len(batch))

	failingHost, caught := p.runVirtualScrollLevelPhaseA(st, s, domainOverlayID, scale, requireFullHandleAudit, batch, overflow, auditOnly)
	if caught != nil {
		rollbackVirtualScrollStage1(sc.levelPlans)
		sc.clearLevelPlans()
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		p.recoverPostLayoutPanic(failingHost, caught, s, st)
		return false, true, true
	}

	nonShortCount := countNonShortCircuitPlans(sc.levelPlans)
	if nonShortCount == 0 && !requireFullHandleAudit && len(auditOnly) == 0 && len(overflow) == 0 {
		for i := range sc.levelPlans {
			vsNode := sc.levelPlans[i].node
			vsNode.dirty &^= dirtyPostLayout
			if vsNode.dirty&subDirtyPostLayout != 0 {
				enqueueNestedVirtualScrollsFromMounted(p.tree, vsNode, &sc.pendingNextLevel)
			}
		}
		sc.clearLevelPlans()
		return false, false, false
	}

	if nonShortCount > 0 && st != nil && st.frameStage2Count+nonShortCount > maxVirtualScrollTotalStage2PerFrame {
		if p.handleStage2BudgetExceeded(st, s, domainOverlayID, requireFullHandleAudit, sc.levelPlans, batch, overflow, auditOnly) {
			sc.clearLevelPlans()
			return false, true, true
		}
		sc.clearLevelPlans()
		return false, true, false
	}
	if st != nil {
		st.frameStage2Count += nonShortCount
	}

	sc.levelTxs = growSliceZero(sc.levelTxs, len(sc.levelPlans))
	dm := sc.domainHandles
	sc.handleUndo.begin(dm)
	p.applyPhaseBHandleBarrier(dm)

	failingIdx, failingHost, phaseBCaught := p.runVirtualScrollLevelPhaseB(st, dm, requireFullHandleAudit, sc.levelPlans, sc.levelTxs)
	if phaseBCaught != nil {
		p.rollbackVirtualScrollLevelTx(st, s, dm, sc.levelPlans, sc.levelTxs, failingIdx, failingHost, phaseBCaught)
		sc.clearLevelPlans()
		return false, true, true
	}

	progressed = p.finalizeVirtualScrollLevel(st, s, dm, domainOverlayID, sc.levelPlans, sc.levelTxs, overflow)
	sc.handleUndo.clear()
	sc.clearLevelPlans()
	p.flushPendingPostLayoutDiagnostics()
	return progressed, false, false
}

func growSliceZero[T any](s []T, n int) []T {
	if n == 0 {
		return s[:0]
	}
	if cap(s) >= n {
		out := s[:n]
		clear(out)
		return out
	}
	return make([]T, n)
}

func countNonShortCircuitPlans(plans []virtualContainerPlan) int {
	count := 0
	for i := range plans {
		if !plans[i].shortCircuit {
			count++
		}
	}
	return count
}

func (p *framePipeline) handleStage2BudgetExceeded(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	requireFullHandleAudit bool,
	plans []virtualContainerPlan,
	batch []*RenderNode,
	overflow []*RenderNode,
	auditOnly []*RenderNode,
) (needMainRestart bool) {
	sc := &p.postLayoutScratch
	rollbackVirtualScrollStage1(plans)
	if requireFullHandleAudit {
		if p.auditAndCommitTruncatedContainers(st, s, domainOverlayID, auditOnly, batch, overflow, sc.pendingNextLevel) {
			return true
		}
	}
	for i := range plans {
		if plans[i].shortCircuit {
			plans[i].node.dirty &^= dirtyPostLayout
			continue
		}
		vc := plans[i].vc
		if vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		// Preserve dirtyPostLayout and ancestor subDirtyPostLayout for next-frame convergence.
		p.tree.markDirty(plans[i].node, dirtyPostLayout)
	}
	for _, ovHost := range overflow {
		if vc := ovHost.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		p.tree.markDirty(ovHost, dirtyPostLayout)
	}
	for _, nextHost := range sc.pendingNextLevel {
		p.tree.markDirty(nextHost, dirtyPostLayout)
	}
	p.flushPendingPostLayoutDiagnostics()
	return false
}

func (p *framePipeline) runVirtualScrollLevelPhaseA(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
	batch []*RenderNode,
	overflow []*RenderNode,
	auditOnly []*RenderNode,
) (failingHost *RenderNode, caught any) {
	sc := &p.postLayoutScratch
	defer func() {
		p.releasePhaseAROVRC()
		if r := recover(); r != nil {
			caught = r
		}
	}()

	for i, n := range batch {
		failingHost = n
		p.planVirtualScrollContainer(n, scale, &sc.levelPlans[i])
	}
	p.releasePhaseAROVRC()

	if !requireFullHandleAudit && len(auditOnly) == 0 && len(overflow) == 0 && countNonShortCircuitPlans(sc.levelPlans) == 0 {
		return nil, nil
	}

	p.ensureDomainHandles(st, s, domainOverlayID, requireFullHandleAudit)
	p.buildBarrierExcludeIDs(sc.levelPlans)
	p.auditPhaseAHandles(domainOverlayID, requireFullHandleAudit, auditOnly, overflow, sc.levelPlans, &failingHost)

	domainBaseCx := p.buildPostLayoutBaseCx()
	for i := range sc.levelPlans {
		plan := &sc.levelPlans[i]
		if plan.shortCircuit || plan.emptyOrInvalid {
			continue
		}
		failingHost = plan.node
		p.planVirtualScrollStage1(domainBaseCx, plan)
	}
	return nil, nil
}

func (p *framePipeline) buildPostLayoutBaseCx() *Cx {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	return baseCx
}

func (p *framePipeline) runVirtualScrollLevelPhaseB(
	st *presentRestartState,
	dm domainHandleMaps,
	requireFullHandleAudit bool,
	plans []virtualContainerPlan,
	txs []virtualContainerTx,
) (failingIdx int, failingHost *RenderNode, caught any) {
	sc := &p.postLayoutScratch
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	domainBaseCx := p.buildPostLayoutBaseCx()
	for i := range plans {
		plan := &plans[i]
		failingIdx = i
		failingHost = plan.node
		if plan.shortCircuit {
			if requireFullHandleAudit && plan.vc != nil {
				for j := range plan.vc.mountedRows {
					rowNode := p.tree.arena.resolve(plan.vc.mountedRows[j].nodeID)
					p.registerSurvivingNestedVirtualScrollsInSubtree(dm, rowNode, true, &failingHost)
				}
			}
			continue
		}
		tx := &txs[i]
		tx.started = true
		if !plan.emptyOrInvalid {
			p.runVirtualScrollStage2Container(st, dm, domainBaseCx, plan, tx)
			p.reconcileSurvivingNestedHandlesInTx(dm, plan, tx, &failingHost)
		}
	}
	failingHost = nil
	p.verifyAndClearCheckOnlyReusedInTx(plans, &sc.retryLevelContainers, &failingIdx)
	return -1, nil, nil
}

func enqueueNestedVirtualScrollsFromMounted(t *treeStore, vsNode *RenderNode, dst *[]*RenderNode) {
	vc := vsNode.virtualCold()
	if vc == nil {
		return
	}
	for i := range vc.mountedRows {
		rowNode := t.arena.resolve(vc.mountedRows[i].nodeID)
		collectDirectNestedVirtualScrolls(rowNode, dst)
	}
}

func collectDirectNestedVirtualScrolls(n *RenderNode, dst *[]*RenderNode) {
	if isStoppedLayerNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		*dst = append(*dst, n)
		return
	}
	for _, ch := range n.children {
		collectDirectNestedVirtualScrolls(ch, dst)
	}
}
