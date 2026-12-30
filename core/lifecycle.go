package core

import (
	"maps"
	"slices"
	"time"
)

const maxPostCommitEventsPerBatch = 256

// framePhaseDirtyMask tracks all node dirty flags settled by the 4-stage frame
// pipeline (Phases 1 through 4b).
const framePhaseDirtyMask = dirtyReconcile | subDirtyReconcile |
	dirtyStyle | subDirtyStyle |
	dirtyLayout | subDirtyLayout |
	dirtyPaint | subDirtyPaint |
	dirtySemantics | subDirtySemantics |
	dirtySummary | subDirtySummary |
	dirtyPostLayout | subDirtyPostLayout |
	subDirtyOverlay | subDirtyCanvasCheck

type lifecycleHub struct {
	unmountSlots            []*componentSlot
	discardSlots            []*componentSlot
	pendingOnError          []pendingBoundaryError
	pendingMount            []NodeID
	pendingScrollEvents     []pendingScrollEvent
	scrollHead              int
	observerEvents          observerEventQueue
	postEvents              []func()
	postHead                int
	pendingHiddenDismissals []pendingHiddenDismiss
	hiddenDismissFrameGen   uint64
	drainingPostEvents      bool
	drainingUnmounts        bool
	onUnmountBatchDone      []func(outerPanicking bool)
}

func (l *lifecycleHub) hasPostEvents() bool {
	return l != nil && (l.scrollHead < len(l.pendingScrollEvents) ||
		l.observerEvents.hasPending() ||
		l.postHead < len(l.postEvents))
}

func (p *framePipeline) enqueueBoundaryError(fn func(error), err error) {
	if p == nil || fn == nil || !p.shouldTrackPhase() {
		return
	}
	p.lifecycle.pendingOnError = append(p.lifecycle.pendingOnError, pendingBoundaryError{fn: fn, err: err})
}

func (p *framePipeline) hasPendingLifecycleWork() bool {
	if p == nil {
		return false
	}
	l := &p.lifecycle
	return len(l.unmountSlots) > 0 ||
		len(l.discardSlots) > 0 ||
		len(l.pendingOnError) > 0 ||
		len(l.pendingMount) > 0 ||
		l.hasPostEvents()
}

func (p *framePipeline) prepareFrameRecoveryState() {
	if p == nil {
		return
	}
	p.frameRecoveryRounds = 0
}

func (p *framePipeline) stageUnmountNodes(nodes []*RenderNode) {
	if p == nil || p.tree == nil || len(nodes) == 0 {
		return
	}
	for _, u := range nodes {
		if u == nil || u.flags&flagDead != 0 {
			continue
		}
		if !p.verifyOnly {
			classifyUnmountSlot(u, &p.lifecycle.unmountSlots, &p.lifecycle.discardSlots)
		}
		markNodeDead(p.tree, u)
	}
}

func (p *framePipeline) stageSubtreeUnmount(roots []*RenderNode) {
	if p == nil || p.tree == nil || len(roots) == 0 {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		for _, ch := range slices.Backward(n.children) {
			walk(ch)
		}
		if !p.verifyOnly {
			classifyUnmountSlot(n, &p.lifecycle.unmountSlots, &p.lifecycle.discardSlots)
		}
		markNodeDead(p.tree, n)
	}
	for _, r := range slices.Backward(roots) {
		walk(r)
	}
}

type boundarySeedMode uint8

const (
	seedMainOnly boundarySeedMode = iota
	seedMainDomainLive
	seedOverlayLayerPrefix
	seedAllActiveOverlays
	seedAllLiveTree
)

func (p *framePipeline) recoverBoundaryTx(
	bn *RenderNode,
	err error,
	baseTheme *Theme,
	baseDir LayoutDirection,
	seedMode boundarySeedMode,
	s *overlayScratch,
	tx *presentRestartState,
	extraPurged *purgedFaultMeta,
) error {
	return p.recoverBoundaryTxWithPrefix(bn, err, baseTheme, baseDir, seedMode, s, tx, extraPurged, nil, false)
}

func (p *framePipeline) recoverBoundaryTxWithPrefix(
	bn *RenderNode,
	err error,
	baseTheme *Theme,
	baseDir LayoutDirection,
	seedMode boundarySeedMode,
	s *overlayScratch,
	tx *presentRestartState,
	extraPurged *purgedFaultMeta,
	prefixStopVS *RenderNode,
	includeStopRows bool,
) error {
	b := bn.boundaryCold()
	if b == nil {
		return err
	}
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}
	oldChildren := bn.children
	if tx != nil && enclosingOverlay(bn) != nil {
		survivingHostOvID := enclosingOverlayID(bn)
		var meta purgedFaultMeta
		collectPurgedFaultMeta(oldChildren, bn.id, nil, &meta)
		if extraPurged != nil {
			for _, id := range extraPurged.deadOverlayIDs {
				meta.deadOverlayIDs = appendUniqueNodeID(meta.deadOverlayIDs, id)
			}
		}
		remapPurgedHosts(meta.deadOverlayIDs, survivingHostOvID, tx.purgedRefHosts, tx.purgedNodeHosts)
		recordPurgedHostEntries(meta.refs, meta.nodeIDs, survivingHostOvID, &tx.purgedRefHosts, &tx.purgedNodeHosts)
		if extraPurged != nil {
			recordPurgedHostEntries(extraPurged.refs, extraPurged.nodeIDs, survivingHostOvID, &tx.purgedRefHosts, &tx.purgedNodeHosts)
		}
	}
	tx.purgeBuiltOverlaysInSubtree(oldChildren)
	var unmountedOld []*RenderNode
	if s != nil {
		unmountedOld = collectLiveSubtreeNodes(oldChildren)
		purgeDeadOrUnmountedFromOverlayMaps(p.tree, s, unmountedOld)
	}
	p.stageSubtreeUnmount(oldChildren)
	bn.children = nil
	b.failed = true
	b.err = err
	trackPhase := p.shouldTrackPhase()
	if trackPhase {
		p.enqueueBoundaryError(b.onError, err)
	}

	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	if baseTheme != nil {
		baseCx.theme = baseTheme
	}
	if baseDir != LayoutDirectionAutomatic {
		baseCx.layoutDir = baseDir
	}
	st := newPhase1State(p.tree)
	st.baseCx = baseCx
	st.oracle = p.oracle
	st.cascadeDepth = p.frameRecoveryRounds
	if trackPhase {
		st.onBoundaryError = p.enqueueBoundaryError
	}
	var nodePath string
	if st.oracle != nil {
		nodePath = canonicalPathOfNode(bn)
	}
	p.seedBoundaryMaps(st, bn, seedMode, s, tx, prefixStopVS, includeStopRows)
	defer func() {
		if tx != nil && enclosingOverlay(bn) != nil && len(st.detachedRoots) > 0 {
			recordAndRemapPurgedSubtree(st.detachedRoots, bn, st.activeNodes, st.purgedRefHosts, st.purgedNodeHosts, &tx.purgedRefHosts, &tx.purgedNodeHosts)
		}
		p.tree.finalizeDetached(st)
		p.stageUnmountNodes(st.pendingUnmount)
		st.pendingUnmount = st.pendingUnmount[:0]
		for gk, id := range st.seenGlobalKeys {
			if id == 0 {
				p.recordOverlayTombstone(gk, s, tx)
			}
		}
		if s != nil {
			purgeDeadOrUnmountedFromOverlayMaps(p.tree, s, nil)
			if bn.flags&flagDead == 0 {
				publishLiveSubtreeToOverlayMaps(p.tree, s, enclosingOverlayID(bn), bn.children)
			}
		}
		tx.importPhase1FaultTracking(st)
		markHandleOwnershipChanged(tx)
		if tx != nil {
			tx.markNeedLiveRefCommit()
			tx.markNeedLiveScrollCtrlCommit()
		} else {
			p.tree.commitLiveRefs(p.tree.rootNode())
			p.tree.commitLiveTextFieldHosts(p.tree.rootNode())
			p.tree.commitLiveScrollControllers(p.tree.rootNode())
		}
	}()
	if fbErr := p.runFallbackReconcile(st, bn, err, baseCx, nodePath); fbErr != nil {
		return fbErr
	}
	if trackPhase {
		for _, n := range st.pendingMount {
			if n != nil && n.flags&flagDead == 0 && n.id != 0 {
				p.lifecycle.pendingMount = append(p.lifecycle.pendingMount, n.id)
			}
		}
	}
	st.pendingMount = st.pendingMount[:0]
	p.tree.markDirty(bn, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	bn.addInhDirtyMask(inhAll)
	p.tree.ids.dirty = true
	p.tree.actionsDirty = true
	return nil
}

func (p *framePipeline) seedBoundaryMaps(
	st *phase1State,
	bn *RenderNode,
	seedMode boundarySeedMode,
	s *overlayScratch,
	tx *presentRestartState,
	prefixStopVS *RenderNode,
	includeStopRows bool,
) {
	if s != nil {
		if prefixStopVS != nil || seedMode == seedOverlayLayerPrefix {
			p.seedDomainPrefixMaps(st, bn, s, prefixStopVS, includeStopRows)
			seedOverlayScratchTombstones(st, s, tx)
			return
		}
		p.seedBoundaryMapsFromOverlayScratch(st, s, tx)
		return
	}
	if seedMode == seedMainDomainLive {
		p.seedDomainPrefixMaps(st, bn, nil, prefixStopVS, includeStopRows)
		seedBoundaryTombstones(st, tx)
		return
	}
	includeDeferred := seedMode == seedAllActiveOverlays || seedMode == seedAllLiveTree
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		recordNodeHandlesToPhase1Seed(st, n)
		if n.isDeferredReconcileHost() {
			if !includeDeferred {
				return
			}
			if n.isOverlayHost() {
				if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
					return
				}
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(p.tree.rootNode())
	seedBoundaryTombstones(st, tx)
}

func (p *framePipeline) seedBoundaryMapsFromOverlayScratch(st *phase1State, s *overlayScratch, tx *presentRestartState) {
	maps.Copy(st.seenGlobalKeys, s.frameGKs)
	for r, id := range s.frameRefs {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			st.recordSeenRef(r, id)
		}
	}
	for os, id := range s.frameOverflowStates {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			st.recordSeenOverflowState(os, id)
		}
	}
	for ts, id := range s.seenTextStates {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			st.recordSeenTextState(ts, id)
		}
	}
	for c, id := range s.frameScrollControllers {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			st.recordSeenScrollController(c, id)
		}
	}
	seedBoundaryTombstones(st, tx)
}

func seedOverlayScratchTombstones(st *phase1State, s *overlayScratch, tx *presentRestartState) {
	if s != nil {
		for gk, id := range s.frameGKs {
			if !id.Valid() {
				st.seenGlobalKeys[gk] = 0
			}
		}
	}
	seedBoundaryTombstones(st, tx)
}

func seedBoundaryTombstones(st *phase1State, tx *presentRestartState) {
	if tx == nil {
		return
	}
	for gk := range tx.tombstoneGKs {
		st.seenGlobalKeys[gk] = 0
	}
}

func recordNodeHandlesToPhase1Seed(st *phase1State, n *RenderNode) {
	if gk := n.globalKey(); gk.Valid() {
		st.seenGlobalKeys[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		st.recordSeenRef(r, n.id)
	}
	if os := nodeOverflowState(n); os != nil {
		st.recordSeenOverflowState(os, n.id)
	}
	if ts := nodeTextFieldState(n); ts != nil {
		st.recordSeenTextState(ts, n.id)
	}
	if c := nodeScrollController(n); c != nil {
		st.recordSeenScrollController(c, n.id)
	}
}

// seedDomainPrefixMaps seeds the exact domain-parameterized Cold materialization
// prefix (independent of dirty flags and Overlay post-layout rounds):
//   - Main domain (s == nil): Main non-deferred shell + Main VS DFS up to stopNode.
//   - Overlay domain (s != nil): Full Main domain + completed upstream overlays in
//     s.placedOrder + current overlay non-deferred shell + current overlay VS DFS
//     up to stopNode (never leaking Round 0 later VS siblings or unprocessed overlays).
func (p *framePipeline) seedDomainPrefixMaps(
	st *phase1State,
	bn *RenderNode,
	s *overlayScratch,
	prefixStopVS *RenderNode,
	includeStopRows bool,
) {
	root := p.tree.rootNode()
	seedNonDeferredShellToPhase1(root, st)
	if s == nil {
		stopNode, incRows := resolvePrefixStopNode(bn, prefixStopVS, includeStopRows)
		walkDomainVSPrefixToPhase1(root, st, stopNode, incRows)
		return
	}
	// Overlay domain: seed full Main VS + completed upstream overlays in s.placedOrder.
	walkDomainVSPrefixToPhase1(root, st, nil, false)
	curOv := resolvePrefixOverlayHost(bn, prefixStopVS)
	var curOvID NodeID
	if curOv != nil {
		curOvID = curOv.id
	}
	for _, ovID := range s.placedOrder {
		if ovID == curOvID {
			continue
		}
		if _, ready := s.placedReady[ovID]; !ready {
			continue
		}
		ovNode := p.tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		seedOverlayLayerFullToPhase1(ovNode, st)
	}
	if curOv == nil || curOv.flags&flagDead != 0 {
		return
	}
	if _, ready := s.placedReady[curOv.id]; ready {
		seedOverlayLayerFullToPhase1(curOv, st)
		return
	}
	children := overlayContentChildren(curOv)
	for _, ch := range children {
		seedNonDeferredShellToPhase1(ch, st)
	}
	stopNode, incRows := resolvePrefixStopNode(bn, prefixStopVS, includeStopRows)
	for _, ch := range children {
		if walkDomainVSPrefixToPhase1(ch, st, stopNode, incRows) {
			break
		}
	}
}

func resolvePrefixOverlayHost(bn, prefixStopVS *RenderNode) *RenderNode {
	if prefixStopVS != nil && prefixStopVS.flags&flagDead == 0 {
		if prefixStopVS.isOverlayHost() {
			return prefixStopVS
		}
		return enclosingOverlay(prefixStopVS)
	}
	return enclosingOverlay(bn)
}

func resolvePrefixStopNode(bn, prefixStopVS *RenderNode, includeStopRows bool) (*RenderNode, bool) {
	if prefixStopVS == nil || prefixStopVS.isOverlayHost() {
		return nil, false
	}
	if prefixStopVS.flags&flagDead != 0 {
		return bn, false
	}
	return prefixStopVS, includeStopRows
}

func seedOverlayLayerFullToPhase1(ovNode *RenderNode, st *phase1State) {
	children := overlayContentChildren(ovNode)
	for _, ch := range children {
		seedNonDeferredShellToPhase1(ch, st)
	}
	for _, ch := range children {
		walkDomainVSPrefixToPhase1(ch, st, nil, false)
	}
}

func seedNonDeferredShellToPhase1(n *RenderNode, st *phase1State) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	recordNodeHandlesToPhase1Seed(st, n)
	if n.isDeferredReconcileHost() {
		return
	}
	for _, ch := range n.children {
		seedNonDeferredShellToPhase1(ch, st)
	}
}

func walkDomainVSPrefixToPhase1(n *RenderNode, st *phase1State, stopNode *RenderNode, includeStopRows bool) bool {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false
	}
	if stopNode != nil && n == stopNode {
		if n.kind == kindVirtualScroll && includeStopRows {
			for _, ch := range n.children {
				seedNonDeferredShellToPhase1(ch, st)
			}
		}
		return true
	}
	if n.kind == kindVirtualScroll {
		for _, ch := range n.children {
			seedNonDeferredShellToPhase1(ch, st)
		}
		for _, ch := range n.children {
			if walkDomainVSPrefixToPhase1(ch, st, stopNode, includeStopRows) {
				return true
			}
		}
		return false
	}
	for _, ch := range n.children {
		if walkDomainVSPrefixToPhase1(ch, st, stopNode, includeStopRows) {
			return true
		}
	}
	return false
}

func (p *framePipeline) runFallbackReconcile(st *phase1State, bn *RenderNode, err error, baseCx *Cx, nodePath string) (fbErr error) {
	defer func() {
		if r := recover(); r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			fbErr = recoveredToError(r)
		}
	}()
	fbCx := p.tree.buildNodeCx(bn, baseCx)
	fbPrevText := prevNodeEffectiveRawTextColor(p.tree, bn, nodePresentedInheritedRawTextColor(p.tree, bn))
	fbPrevTheme := nodePresentedTheme(p.tree, bn)
	runBody := func() {
		p.tree.reconcileBoundaryFallback(st, bn, fbCx, err, false, nodePath, fbPrevText, fbPrevTheme)
	}
	if p.shouldTrackPhase() {
		p.tree.app.withBuildPhase(p.tree, runBody)
		return nil
	}
	runBody()
	return nil
}

func (p *framePipeline) enqueuePostEvent(fn func()) {
	if p == nil || fn == nil {
		return
	}
	p.lifecycle.postEvents = append(p.lifecycle.postEvents, fn)
}

func (p *framePipeline) insertPostEventsAt(mark int, fns ...func()) {
	if p == nil || len(fns) == 0 {
		return
	}
	validCount := 0
	for _, fn := range fns {
		if fn != nil {
			validCount++
		}
	}
	if validCount == 0 {
		return
	}
	l := &p.lifecycle
	idx := min(max(mark, l.postHead), len(l.postEvents))
	if idx == len(l.postEvents) {
		for _, fn := range fns {
			if fn != nil {
				l.postEvents = append(l.postEvents, fn)
			}
		}
		return
	}
	oldLen := len(l.postEvents)
	l.postEvents = slices.Grow(l.postEvents, validCount)[:oldLen+validCount]
	copy(l.postEvents[idx+validCount:], l.postEvents[idx:oldLen])
	write := idx
	for _, fn := range fns {
		if fn != nil {
			l.postEvents[write] = fn
			write++
		}
	}
}

func (p *framePipeline) viewportChanged() bool {
	return p.viewWidth != p.lastWidth || p.viewHeight != p.lastHeight || normalizeScale(p.viewScale) != p.lastScale
}

func (p *framePipeline) hasFrameWork() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.rootSub.needsRun(p.tree.app) ||
		p.tree.ids.dirty ||
		p.tree.editableNeedsResolve ||
		p.tree.sem.dirty ||
		p.tree.hasDirtyOverlaySemantics() ||
		len(p.tree.observers.pendingVisRemoved) > 0 ||
		p.render.visualStale ||
		p.viewportChanged() ||
		p.hasOverlaySubPaintDirty() ||
		(p.win != nil && (p.win.hasPendingFocusSettlement() || p.win.hasPendingScrollWork())) {
		return true
	}
	root := p.tree.rootNode()
	return root != nil && (root.dirty&framePhaseDirtyMask != 0 || root.inhDirtyMask() != 0)
}

// hasUnsettledFrameWork reports whether the pipeline has pending frame work
// without calling depPull or mutating any subscriber state.
func (p *framePipeline) hasUnsettledFrameWork() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.rootSub == nil ||
		p.tree.rootSub.state != computedClean ||
		p.tree.ids.dirty ||
		p.tree.editableNeedsResolve ||
		p.tree.sem.dirty ||
		p.tree.hasDirtyOverlaySemantics() ||
		len(p.tree.observers.pendingVisRemoved) > 0 ||
		p.render.visualStale ||
		p.viewportChanged() ||
		p.hasOverlaySubPaintDirty() ||
		(p.win != nil && (p.win.hasPendingFocusSettlement() || p.win.hasPendingScrollWork())) {
		return true
	}
	root := p.tree.rootNode()
	return root != nil && (root.dirty&framePhaseDirtyMask != 0 || root.inhDirtyMask() != 0)
}

func (p *framePipeline) shouldVerifyIncremental() bool {
	return p != nil && p.tree != nil && p.verifyIncremental && !p.verifyOnly && !p.tree.app.isVerifyReadOnly()
}

func (p *framePipeline) runIdleOracleCheck() {
	preTree := clonePreFrameTree(p.tree)
	now := p.oracleNow()
	scrollbarNow := now
	if p.scrollbar.hasLastPaintNow {
		scrollbarNow = p.scrollbar.lastPaintNow
	}
	p.lastVerifyErr = p.verifyFrameAgainstOracle(p.rootEl, p.viewWidth, p.viewHeight, normalizeScale(p.viewScale), now, scrollbarNow, preTree, nil, false)
}

func (p *framePipeline) runBatchedFrameWork(app *App, needFrame bool) {
	tok := app.beginBatch()
	completed := false
	defer func() {
		app.endBatch(completed, tok)
	}()
	if !needFrame {
		phaseTok := app.enterPhase(phaseDraining)
		drainDone := false
		defer func() {
			phaseTok.leave(drainDone)
		}()
		p.drainPostEvents()
		drainDone = true
		completed = true
		return
	}
	p.executeFramePipeline(app, false)
	completed = true
}

func (p *framePipeline) runFrame() {
	if p != nil && p.tree != nil {
		checkFrameStartAllowed(p.tree.app, p, "runFrame")
	}
	budgets := defaultTurnTimerBudgets()
	_, _ = p.runFrameWithTimerBudget(&budgets, false)
}

func (p *framePipeline) runFrameWithTimerBudget(budgets *timerBudgets, suppressTimers bool) (hitMask timerLimitMask, limitNow time.Time) {
	if p == nil || p.tree == nil {
		return 0, time.Time{}
	}
	checkFrameStartAllowedCore(p.tree.app, p, "runFrame")
	p.prepareFrameRecoveryState()
	app := p.tree.app
	if app != nil {
		app.frameTurnDepth++
	}
	completed := false
	defer func() {
		if app != nil {
			app.frameTurnDepth--
		}
		if hitMask != 0 && p.win != nil && !p.win.closed {
			p.win.discardDueByMask(limitNow, hitMask)
		}
		if completed {
			if app != nil {
				app.flushOverflowStateWakes()
				app.flushDirtyCursors()
			}
			p.win.wakeIfNeedsNextFrame()
			return
		}
		wakeOnUnwindSafe(p.win, app, false)
	}()
	if p.win != nil {
		p.win.drainPendingInsets()
		if p.win.closed {
			completed = true
			return hitMask, limitNow
		}
	}
	if !suppressTimers && p.win != nil && !p.win.closed && !p.win.timers.draining && p.win.hasDueOrPendingTimerWork() {
		limitNow = p.win.currentNow()
		hitMask = p.win.drainPendingDeferredTimerWork(limitNow, budgets)
		if hitMask == 0 && !p.win.closed && app.isAlive() && p.win.hasDueTimersNow() {
			hitMask = p.win.drainDueTimers(limitNow, budgets)
		}
		drained := p.win.drainAppWork()
		if app != nil {
			app.flushOverflowStateWakes()
		}
		if !drained || p.win.closed {
			completed = true
			return hitMask, limitNow
		}
	}
	if p.win != nil {
		p.win.drainPendingInsets()
		if p.win.closed {
			completed = true
			return hitMask, limitNow
		}
	}
	needFrame := p.hasFrameWork() || p.needsAnimationFrame()
	canDrainPost := p.win == nil || p.win.input.dispatchDepth == 0
	hasDrainablePostEvents := canDrainPost && p.lifecycle.hasPostEvents()
	hasPendingInputs := p.win != nil && p.win.input.canDrainPendingInputs()
	if !needFrame && !hasDrainablePostEvents && !hasPendingInputs {
		if p.shouldVerifyIncremental() {
			p.runIdleOracleCheck()
		}
		completed = true
		return hitMask, limitNow
	}
	if !needFrame && p.shouldVerifyIncremental() {
		p.runIdleOracleCheck()
	}
	if needFrame || hasDrainablePostEvents {
		p.runBatchedFrameWork(app, needFrame)
	}
	if p.win == nil {
		if app != nil {
			app.flushOverflowStateWakes()
		}
		completed = true
		return hitMask, limitNow
	}
	if !p.win.closed {
		p.win.drainPendingInsets()
	}
	if p.win.closed {
		completed = true
		return hitMask, limitNow
	}
	drained := p.win.drainAppWork()
	if app != nil {
		app.flushOverflowStateWakes()
	}
	if !drained {
		completed = true
		return hitMask, limitNow
	}
	if p.win.input.canDrainPendingInputs() {
		p.win.drainPendingInputsAtSafeExit()
		drainedAfterInputs := p.win.drainAppWork()
		if app != nil {
			app.flushOverflowStateWakes()
		}
		if !drainedAfterInputs {
			completed = true
			return hitMask, limitNow
		}
	}
	app.notifyResolveWaiters(p.win)
	completed = true
	return hitMask, limitNow
}

func (p *framePipeline) executeFramePipeline(app *App, skipPaint bool) {
	p.prepareFrameRecoveryState()
	if !p.verifyOnly && !p.manualClock {
		p.now = time.Now()
	}
	p.producingFrame = true
	defer func() {
		p.producingFrame = false
		if p.win != nil {
			p.win.input.clearPreFrameSnapshots()
		}
		p.flushStaleCanvasImagesAfterOracle()
	}()
	var baseCx *Cx
	th := app.Theme()
	dir := p.tree.effectiveLayoutDir()
	vpChanged := p.viewportChanged()
	scale := normalizeScale(p.viewScale)

	p.prepareAnimationConsumersForFrame()
	var preTree *treeStore
	var oracle *frameOracleRun
	verify := p.shouldVerifyIncremental()
	if verify {
		preTree = clonePreFrameTree(p.tree)
		oracle = &frameOracleRun{tape: newVerifyBuildTape()}
		p.oracle = oracle
		defer func() { p.oracle = nil }()
	}

	normalReturn := false
	hiddenDismissEnqueued := false
	presentSt := presentRestartState{
		vpChanged:     vpChanged,
		vpChangedEver: vpChanged,
		skipPaint:     skipPaint,
		width:         p.viewWidth,
		height:        p.viewHeight,
		scale:         scale,
		baseTheme:     th,
		baseDir:       dir,
	}
	defer func() {
		if !normalReturn {
			p.unwindPresentFailure(&presentSt)
			return
		}
		if !hiddenDismissEnqueued {
			p.enqueueOverlayHiddenDismissEvents(&presentSt, false)
		}
		p.tree.clearMigratedPrevOps()
	}()
	p.beginStyleAnimTx()
	p.beginOverlayPublishTx()
	root := p.tree.rootNode()
	if p.tree.rootSub.needsRun(app) || (root != nil && root.dirty&(dirtyReconcile|subDirtyReconcile) != 0) {
		if !p.verifyOnly && p.win != nil {
			p.win.input.ensurePreFrameSnapshots(p.tree, p.now, false)
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		baseCx = p.tree.baseCx()
		baseCx.now = p.now
		st := p.tree.runRootPhase1WithOracle(p.rootEl, baseCx, false, p.enqueueBoundaryError, p.oracle, false)
		hadDeferred := p.tree.virtualScrollCount > 0
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		presentSt.recordPhase1Handles(st, hadDeferred)
		p.appendLifecycleFromPhase1(st)
		p.counters.Renders++
		presentSt.phase1Ran = true
		presentSt.hadPhase1 = true
	}
	root = p.runPresentStagesStaged(&presentSt)
	p.beforePublishStep(1)
	p.stageFinalFrameBindings(root, &presentSt)
	activeIDs := p.tree.stageIDIndexRebuild(&p.publishScratch.idScratch)
	p.beforePublishStep(2)
	activeRefs := p.tree.refs
	if p.publishScratch.refsReady {
		activeRefs = p.publishScratch.stagedRefs
	}
	if !skipPaint {
		p.stageSemanticsExportPhase(root, p.viewWidth, p.viewHeight, false, activeRefs, activeIDs, &p.publishScratch.idScratch, &p.publishScratch.semScratch)
	}
	p.beforePublishStep(3)
	p.beforePublishStep(4)
	// --- PONR ---
	p.commitFramePublish(root, &presentSt, true)
	normalReturn = true
	if verify {
		scrollbarNow := p.now
		if p.scrollbar.hasLastPaintNow {
			scrollbarNow = p.scrollbar.lastPaintNow
		}
		p.lastVerifyErr = p.verifyFrameAgainstOracleWithFrameState(p.rootEl, p.viewWidth, p.viewHeight, scale, p.now, scrollbarNow, preTree, oracle.tape, skipPaint, &presentSt.scrollBatch, presentSt.truncatedVSIDs)
	}
	p.flushStaleCanvasImagesAfterOracle()
	if !p.verifyOnly {
		if p.win != nil {
			p.win.input.markCommittedLogicalState(p.tree.fullDirtySeq)
		}
		p.flushPostFrameReconcileDirty()
		if p.tree.isLiveAnimTree() {
			p.tree.reconcileAnimatingState(root)
			if p.win != nil {
				p.win.syncDelayWakeTimer()
			}
		}
		p.lastFrameNow = p.now
		p.hasCommittedFrame = true
		p.commitEditableFrames()
	}
	if !p.verifyOnly && p.win != nil {
		p.win.input.retireOnCommit(root)
		p.win.settleFocusOnCommit(root, presentSt.hadExplicitScroll, presentSt.suppressedFocusSeq)
		if root == nil && len(p.win.mountedActions) > 0 {
			p.tree.actionsDirty = true
		}
		p.win.syncMountedActions(root)
		p.win.markCursorDirtyAfterFrameCommit()
	}
	scrollChanged := false
	if !p.verifyOnly {
		scrollChanged = len(p.dirtyScrollPrev) > 0
		p.commitDirtyScrollPrev()
		p.commitDirtyPinnedPrev()
		if p.win != nil {
			p.flushReadyScrollSettlements(presentSt.frameCutoffSeq)
		}
		p.enqueueOverlayPlacedEvents()
		p.enqueueOverlayHiddenDismissEvents(&presentSt, true)
	}
	hiddenDismissEnqueued = true
	p.commitOverlayBoundsAfterOracle(root, &presentSt)
	p.commitPostLayoutPrevBoundsAfterOracle(&presentSt)
	if !p.verifyOnly {
		p.commitOverflowStates(root)
		p.commitGeometryObservers(root, &presentSt, scrollChanged)
	}
	p.tree.clearMigratedPrevOps()
	p.commitAndDrain(root, baseCx, presentSt.mainLayoutsChanged)
}

func (p *framePipeline) appendLifecycleFromPhase1(st *phase1State) {
	if st == nil {
		return
	}
	if len(st.pendingUnmount) > 0 {
		p.stageUnmountNodes(st.pendingUnmount)
		st.pendingUnmount = st.pendingUnmount[:0]
	}
	for _, n := range st.pendingMount {
		if n != nil && n.flags&flagDead == 0 && n.id != 0 {
			p.lifecycle.pendingMount = append(p.lifecycle.pendingMount, n.id)
		}
	}
	st.pendingMount = st.pendingMount[:0]
}

func (p *framePipeline) commitAndDrain(root *RenderNode, baseCx *Cx, layoutsChanged bool) {
	unmountSlots := p.lifecycle.unmountSlots
	p.lifecycle.unmountSlots = nil
	discardSlots := p.lifecycle.discardSlots
	p.lifecycle.discardSlots = nil
	mount := p.lifecycle.pendingMount
	p.lifecycle.pendingMount = nil
	onErrors := p.lifecycle.pendingOnError
	p.lifecycle.pendingOnError = nil

	if root != nil && layoutsChanged {
		commitPrevBounds(root)
	}
	p.tree.arena.drainPendingFree(nil)
	p.producingFrame = false

	canDrainPost := p.win == nil || p.win.input.dispatchDepth == 0
	hasDrainWork := len(discardSlots) > 0 || len(unmountSlots) > 0 || len(mount) > 0 || len(onErrors) > 0 || (canDrainPost && p.lifecycle.hasPostEvents())
	if !hasDrainWork {
		return
	}
	if len(mount) > 0 && baseCx == nil {
		baseCx = p.tree.baseCx()
		baseCx.now = p.now
	}
	p.drainCommitLifecycle(unmountSlots, discardSlots, mount, onErrors, baseCx, canDrainPost)
}

func (p *framePipeline) drainCommitLifecycle(
	unmountSlots []*componentSlot,
	discardSlots []*componentSlot,
	mount []NodeID,
	onErrors []pendingBoundaryError,
	baseCx *Cx,
	canDrainPost bool,
) {
	app := p.tree.app
	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)
	phaseTok := app.enterPhase(phaseDraining)
	completed := false
	defer func() {
		phaseTok.leave(completed)
	}()
	if len(discardSlots) > 0 || len(unmountSlots) > 0 {
		p.drainDiscardAndUnmountSlots(discardSlots, unmountSlots)
	}
	for _, id := range mount {
		if p.win != nil && p.win.closed {
			completed = true
			return
		}
		n := p.tree.arena.resolve(id)
		if n == nil || n.cold == nil || n.cold.comp == nil {
			continue
		}
		nodeCx := p.tree.buildNodeCx(n, baseCx)
		n.flags |= flagMounted
		n.cold.comp.commitMount(nodeCx)
	}
	for _, cb := range onErrors {
		if p.win != nil && p.win.closed {
			completed = true
			return
		}
		if cb.fn != nil {
			cb.fn(cb.err)
		}
	}
	if canDrainPost {
		p.drainPostEvents()
	}
	completed = true
}

func (p *framePipeline) drainDiscardAndUnmountSlots(discardSlots, unmountSlots []*componentSlot) {
	discardPanic := runSlotDiscardsCollectPanic(discardSlots)
	var unmountPanic any
	var finalizerPanic any
	func() {
		p.lifecycle.drainingUnmounts = true
		defer func() {
			p.lifecycle.drainingUnmounts = false
			outerPanicking := discardPanic != nil || unmountPanic != nil
			finalizerPanic = drainUnmountFinalizers(&p.lifecycle, outerPanicking)
		}()
		unmountPanic = runComponentUnmountsCollectPanic(p.tree.app, unmountSlots)
	}()
	if merged := mergePanic(mergePanic(discardPanic, unmountPanic), finalizerPanic); merged != nil {
		panic(merged)
	}
}

func (p *framePipeline) drainPostEvents() {
	if p == nil || p.lifecycle.drainingPostEvents || !p.lifecycle.hasPostEvents() {
		return
	}
	tok := pushActiveUIApp(treeApp(p.tree))
	defer popActiveUIApp(tok)
	l := &p.lifecycle
	l.drainingPostEvents = true
	defer func() {
		l.drainingPostEvents = false
		if p.win != nil && p.win.closed {
			l.pendingScrollEvents = nil
			l.scrollHead = 0
			l.observerEvents.clearAll()
			l.postEvents = nil
			l.postHead = 0
			clear(l.pendingHiddenDismissals)
			l.pendingHiddenDismissals = nil
			return
		}
		if l.scrollHead > 0 {
			rem := copy(l.pendingScrollEvents, l.pendingScrollEvents[l.scrollHead:])
			clear(l.pendingScrollEvents[rem:])
			l.pendingScrollEvents = l.pendingScrollEvents[:rem]
			l.scrollHead = 0
		}
		l.observerEvents.compact()
		if l.postHead > 0 {
			rem := copy(l.postEvents, l.postEvents[l.postHead:])
			clear(l.postEvents[rem:])
			l.postEvents = l.postEvents[:rem]
			l.postHead = 0
		}
		p.win.wakeIfNeedsNextFrame()
	}()
	drained := 0
	p.drainPendingScrollEvents(&drained)
	p.drainObserverEvents(&drained)
	for ; drained < maxPostCommitEventsPerBatch && l.postHead < len(l.postEvents); drained++ {
		if p.win != nil && p.win.closed {
			return
		}
		fn := l.postEvents[l.postHead]
		l.postEvents[l.postHead] = nil
		l.postHead++
		if fn != nil {
			fn()
		}
	}
}

func drainUnmountFinalizers(l *lifecycleHub, outerPanicking bool) any {
	var merged any
	for len(l.onUnmountBatchDone) > 0 {
		queue := l.onUnmountBatchDone
		l.onUnmountBatchDone = nil
		for i, fn := range queue {
			queue[i] = nil
			if fn == nil {
				continue
			}
			pv := callRecover(func() { fn(outerPanicking || merged != nil) })
			merged = mergePanic(merged, pv)
		}
	}
	return merged
}

func runSlotDiscardsCollectPanic(slots []*componentSlot) any {
	var merged any
	for _, slot := range slots {
		if slot == nil {
			continue
		}
		merged = mergePanic(merged, callRecover(slot.discard))
	}
	return merged
}

func runComponentUnmountsCollectPanic(app *App, slots []*componentSlot) any {
	if len(slots) == 0 {
		return nil
	}
	tok := app.beginBatch()
	var merged any
	defer func() {
		app.endBatch(merged == nil, tok)
	}()
	for _, slot := range slots {
		if slot == nil {
			continue
		}
		merged = mergePanic(merged, callRecover(slot.commitUnmount))
	}
	return merged
}
