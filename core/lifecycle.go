package core

import (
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
		l.hasPostEvents() ||
		(p.tree != nil && p.tree.hasPendingCommitEffects())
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
	unmountedFocusWithin := false
	for _, u := range nodes {
		if u == nil || u.flags&flagDead != 0 {
			continue
		}
		if u.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			unmountedFocusWithin = true
		}
		if !p.verifyOnly {
			classifyUnmountSlot(u, &p.lifecycle.unmountSlots, &p.lifecycle.discardSlots)
		}
		markNodeDead(p.tree, u)
	}
	if unmountedFocusWithin {
		p.syncFocusWithinChainIfNeeded()
	}
}

func (p *framePipeline) stageSubtreeUnmount(roots []*RenderNode) {
	if p == nil || p.tree == nil || len(roots) == 0 {
		return
	}
	unmountedFocusWithin := false
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		for _, ch := range slices.Backward(n.children) {
			walk(ch)
		}
		if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			unmountedFocusWithin = true
		}
		if !p.verifyOnly {
			classifyUnmountSlot(n, &p.lifecycle.unmountSlots, &p.lifecycle.discardSlots)
		}
		markNodeDead(p.tree, n)
	}
	for _, r := range slices.Backward(roots) {
		walk(r)
	}
	if unmountedFocusWithin {
		p.syncFocusWithinChainIfNeeded()
	}
}

func (p *framePipeline) recoverBoundaryTx(
	bn *RenderNode,
	err error,
	baseTheme *Theme,
	baseDir LayoutDirection,
	tx *presentRestartState,
	extraPurged *purgedFaultMeta,
) (fbErr error) {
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
	st.scopeRoot = bn
	inDeferredRow := isInsideOwnLayerDeferredHost(bn, enclosingOverlayID(bn))
	p.seedRecovery(st, bn)
	if !inDeferredRow {
		seedBoundaryTombstones(st, tx)
	}
	defer func() {
		if tx != nil && enclosingOverlay(bn) != nil && len(st.detachedRoots) > 0 {
			recordAndRemapPurgedSubtree(st.detachedRoots, bn, st.activeNodes, st.purgedRefHosts, st.purgedNodeHosts, &tx.purgedRefHosts, &tx.purgedNodeHosts)
		}
		p.tree.finalizeDetached(st)
		p.stageUnmountNodes(st.pendingUnmount)
		st.pendingUnmount = st.pendingUnmount[:0]
		if !inDeferredRow {
			tx.importPhase1Tombstones(st.seenGlobalKeys)
		}
		p.ovScratch.dropDeadHosts(p.tree)
		tx.importPhase1FaultTracking(st)
		p.handleIndex.openFrame()
		if tx == nil {
			if commitErr := p.commitLiveHandles(); commitErr != nil && fbErr == nil {
				fbErr = commitErr
			}
		}
		p.syncFocusWithinChainIfNeeded()
	}()
	if runErr := p.runFallbackReconcile(st, bn, err, baseCx, nodePath); runErr != nil {
		return runErr
	}
	st.flushPendingBoundaryErrors()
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

func isInsideOwnLayerDeferredHost(n *RenderNode, layerOvID NodeID) bool {
	if n == nil || enclosingOverlayID(n) != layerOvID {
		return false
	}
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.isDeferredReconcileHost() {
			return true
		}
	}
	return false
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
	return p.viewWidth != p.lastWidth ||
		p.viewHeight != p.lastHeight ||
		normalizeScale(p.viewScale) != p.lastScale ||
		p.physWidth != p.lastPhysW ||
		p.physHeight != p.lastPhysH
}

func (p *framePipeline) hasFrameWork() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.rootSub.needsRun(p.tree.app) ||
		p.tree.ids.dirty ||
		p.tree.editableNeedsResolve ||
		p.tree.imeNeedsResolve ||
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
		p.tree.imeNeedsResolve ||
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

const nonVisualFrameDirtyMask = framePhaseDirtyMask &^ (dirtyPaint | subDirtyPaint | dirtySemantics | subDirtySemantics | subDirtyCanvasCheck)

func (p *framePipeline) hasNonVisualFrameWork() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if (p.tree.rootSub != nil && p.tree.rootSub.state != computedClean) ||
		p.tree.ids.dirty ||
		p.tree.editableNeedsResolve ||
		p.tree.imeNeedsResolve ||
		len(p.tree.observers.pendingVisRemoved) > 0 ||
		p.viewportChanged() ||
		(p.win != nil && (p.win.hasPendingFocusSettlement() || p.win.hasPendingScrollWork() || p.win.pendingInsets != nil)) {
		return true
	}
	root := p.tree.rootNode()
	return root != nil && (root.dirty&nonVisualFrameDirtyMask != 0 || root.inhDirtyMask() != 0)
}

func (p *framePipeline) hasDrainableCommitEffects() bool {
	return p != nil && p.tree != nil && !p.lifecycle.hasPostEvents() && p.tree.hasPendingCommitEffects() && !p.tree.hasPendingCommitBarrier()
}

func (p *framePipeline) recordVerifyErr(err error) {
	p.lastVerifyErr = err
	if err != nil && p.firstVerifyErr == nil {
		p.firstVerifyErr = err
	}
}

func (p *framePipeline) verifyErr() error {
	if p == nil {
		return nil
	}
	if p.firstVerifyErr != nil {
		return p.firstVerifyErr
	}
	return p.lastVerifyErr
}

func (p *framePipeline) runIdleOracleCheck() {
	p.runIdleOracleCheckWithSkipPaint(false)
}

func (p *framePipeline) runIdleOracleCheckWithSkipPaint(skipPaint bool) {
	preTree := clonePreFrameTree(p.tree)
	now := p.oracleNow()
	scrollbarNow := now
	if p.scrollbar.hasLastPaintNow {
		scrollbarNow = p.scrollbar.lastPaintNow
	}
	err := p.verifyFrameAgainstOracleFull(p.rootEl, p.viewWidth, p.viewHeight, normalizeScale(p.viewScale), now, scrollbarNow, preTree, nil, skipPaint, nil, nil, p.resolveIdleMainTextSelection(), true, p.pendingBindingsSync)
	if err == nil {
		err = p.verifyCommittedAlias()
	}
	p.recordVerifyErr(err)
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
		if p.win == nil || p.win.input.dispatchDepth == 0 {
			p.drainPostEvents()
		}
		if app != nil && len(app.pendingSel) > 0 {
			app.flushPendingSelectorsOnly()
		}
		if p.hasDrainableCommitEffects() {
			baseCx := p.tree.baseCx()
			baseCx.now = p.now
			p.tree.drainTreeCommitEffects(baseCx)
		}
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
	didWork := false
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
				if didWork {
					app.flushDirtyCursors()
				} else {
					app.flushDirtyCursorsOnly()
				}
			}
			p.win.wakeIfNeedsNextFrame()
			return
		}
		wakeOnUnwindSafe(p.win, app, false)
	}()
	if p.win != nil {
		if p.win.pendingInsets != nil {
			didWork = true
		}
		p.win.drainPendingInsets()
		if p.win.closed {
			completed = true
			return hitMask, limitNow
		}
	}
	if !suppressTimers && p.win != nil && !p.win.closed && !p.win.timers.draining && p.win.hasDueOrPendingTimerWork() {
		didWork = true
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
		if p.win.pendingInsets != nil {
			didWork = true
		}
		p.win.drainPendingInsets()
		if p.win.closed {
			completed = true
			return hitMask, limitNow
		}
	}
	wasRootCheck := p.tree.rootSub != nil && p.tree.rootSub.state == computedCheck
	needFrame := p.hasFrameWork() || p.needsAnimationFrame()
	if !needFrame && wasRootCheck && p.tree.rootSub != nil && p.tree.rootSub.state == computedClean {
		didWork = true
	}
	canDrainPost := p.win == nil || p.win.input.dispatchDepth == 0
	hasDrainableCommitEffects := p.hasDrainableCommitEffects()
	hasDrainablePostEvents := canDrainPost && p.lifecycle.hasPostEvents()
	hasPendingInputs := p.win != nil && p.win.input.canDrainPendingInputs()
	hasPendingIME := p.win != nil && p.win.ime.sync.syncDirty
	if !needFrame && !hasDrainableCommitEffects && !hasDrainablePostEvents && !hasPendingInputs && !hasPendingIME {
		if p.shouldVerifyIncremental() {
			p.runIdleOracleCheck()
		}
		completed = true
		return hitMask, limitNow
	}
	didWork = true
	if !needFrame && p.shouldVerifyIncremental() {
		p.runIdleOracleCheck()
	}
	if needFrame || hasDrainableCommitEffects || hasDrainablePostEvents {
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
	p.win.syncIMEAfterCommit()
	if p.win.closed {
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
	completed = true
	return hitMask, limitNow
}

func (p *framePipeline) executeFramePipeline(app *App, skipPaint bool) {
	p.prepareFrameRecoveryState()
	if !p.verifyOnly && !p.manualClock {
		p.now = time.Now()
	}
	var gen uint64
	if !p.verifyOnly && !skipPaint {
		p.frameGen++
		gen = p.frameGen
	}
	if !p.verifyOnly && p.win != nil {
		idleProbeRecordProduceFrame()
		savedMetric := p.win.metricFrameBegin(skipPaint)
		defer func() { p.win.metricFrameEndRestore(skipPaint, savedMetric) }()
	}
	var prevSem semPublishSnapshot
	semSaved := false
	p.producingFrame = true
	defer func() {
		p.finishFrameSemantics(semSaved, gen, prevSem)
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

	hiddenDismissEnqueued := false
	hadPendingBindingsSync := p.pendingBindingsSync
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
		if !presentSt.ponrReached {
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
	p.tree.beginFrameReactiveTx()
	root := p.tree.rootNode()
	if p.tree.rootSub.needsRun(app) || (root != nil && root.dirty&(dirtyReconcile|subDirtyReconcile) != 0) {
		if !p.verifyOnly && p.win != nil {
			p.win.input.ensurePreFrameSnapshots(p.tree, p.now, false)
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		baseCx = p.tree.baseCx()
		baseCx.now = p.now
		presentSt.phase1Started = true
		st := p.tree.runRootPhase1Internal(p, p.rootEl, baseCx, false, p.enqueueBoundaryError, p.oracle, false)
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		p.handleIndex.openFrame()
		p.appendLifecycleFromPhase1(st)
		p.counters.Renders++
		presentSt.phase1Ran = true
		presentSt.hadPhase1 = true
		if !p.verifyOnly && p.win != nil {
			p.win.metricLap(metricPhaseBuild)
		}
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
		p.stageSemanticsExportPhaseWithSelection(root, p.viewWidth, p.viewHeight, false, activeRefs, activeIDs, &p.publishScratch.idScratch, &p.publishScratch.semScratch, presentSt.resolvedTextSel)
		if !p.verifyOnly && p.win != nil {
			p.win.metricLap(metricPhaseSemantics)
		}
	}
	p.beforePublishStep(3)
	p.beforePublishStep(4)
	if !skipPaint {
		prevSem, semSaved = p.beginFrameSemantics(gen)
	}
	paintsBefore := p.counters.Paints
	// --- PONR ---
	p.commitFramePublish(root, &presentSt, true)
	if !p.verifyOnly && p.win != nil {
		p.win.metricLap(metricPhaseCommit)
		painted := !skipPaint && p.counters.Paints != paintsBefore
		p.win.metricFrameCommit(painted)
	}
	if verify {
		scrollbarNow := p.now
		if p.scrollbar.hasLastPaintNow {
			scrollbarNow = p.scrollbar.lastPaintNow
		}
		err := p.verifyFrameAgainstOracleFull(p.rootEl, p.viewWidth, p.viewHeight, scale, p.now, scrollbarNow, preTree, oracle.tape, skipPaint, &presentSt.scrollBatch, presentSt.truncatedVSIDs, presentSt.resolvedTextSel, false, hadPendingBindingsSync)
		if err == nil {
			err = p.verifyCommittedAlias()
		}
		p.recordVerifyErr(err)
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
		p.commitEditableFrames(skipPaint)
		p.commitIMEFrameState(skipPaint)
	}
	if !p.verifyOnly && p.win != nil {
		p.win.commitTextSelectionAfterOracle(presentSt.resolvedTextSel, presentSt.willFocusEditable)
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
	p.commitAndDrainWithGen(root, baseCx, presentSt.mainLayoutsChanged, gen)
	if !p.verifyOnly && p.win != nil {
		p.win.metricPipelineFinish(skipPaint)
	}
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

func (p *framePipeline) drainArenaPendingFree() {
	if p == nil || p.tree == nil {
		return
	}
	p.tree.arena.drainPendingFree(nil)
}

func (p *framePipeline) commitAndDrain(root *RenderNode, baseCx *Cx, layoutsChanged bool) {
	p.commitAndDrainWithGen(root, baseCx, layoutsChanged, 0)
}

func (p *framePipeline) commitAndDrainWithGen(root *RenderNode, baseCx *Cx, layoutsChanged bool, presentedGen uint64) {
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
	p.drainArenaPendingFree()
	p.producingFrame = false
	if presentedGen > 0 {
		p.commitPresentedGen(presentedGen)
	}

	canDrainPost := p.win == nil || p.win.input.dispatchDepth == 0
	hasCommitEffects := p.tree != nil && p.tree.hasPendingCommitEffects()
	hasDrainWork := len(discardSlots) > 0 || len(unmountSlots) > 0 || len(mount) > 0 || len(onErrors) > 0 || hasCommitEffects || (canDrainPost && p.lifecycle.hasPostEvents())
	if !hasDrainWork {
		return
	}
	if (len(mount) > 0 || hasCommitEffects) && baseCx == nil {
		baseCx = p.tree.baseCx()
		baseCx.now = p.now
	}
	p.drainCommitLifecycle(unmountSlots, discardSlots, mount, onErrors, baseCx, canDrainPost)
}

func (p *framePipeline) beginFrameSemantics(gen uint64) (semPublishSnapshot, bool) {
	if gen == 0 || p == nil || p.tree == nil {
		return semPublishSnapshot{}, false
	}
	snap := p.tree.sem.capturePublishSnapshot()
	p.tree.sem.preCommitTree = snap.tree
	return snap, true
}

func (p *framePipeline) finishFrameSemantics(semSaved bool, gen uint64, prevSem semPublishSnapshot) {
	if !semSaved || p == nil || p.tree == nil {
		return
	}
	p.tree.sem.preCommitTree = nil
	if p.presentedGen < gen {
		p.tree.sem.restorePublishSnapshot(prevSem)
	}
}

func (p *framePipeline) commitPresentedGen(gen uint64) {
	if p == nil || gen == 0 {
		return
	}
	p.presentedGen = gen
	p.hasEverPresented = true
	if p.tree != nil {
		p.tree.sem.preCommitTree = nil
	}
	w := p.win
	if w == nil {
		return
	}
	if p.tree != nil {
		w.lastSemRev = p.tree.sem.rev
	}
	if w.app != nil {
		seq := w.app.frameCommitSeq.Add(1)
		w.lastCommitSeq = seq
		if w.app.agentHookCount.Load() == 0 {
			w.lastNotifiedCommitSeq = seq
		}
	}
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
	if app != nil && app.activeReactiveTx != nil {
		panic("core: frame reactive tx must be committed or rolled back before drainCommitLifecycle")
	}
	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)
	phaseTok := app.enterPhase(phaseDraining)
	completed := false
	defer func() {
		phaseTok.leave(completed)
	}()
	drain := p.tree.beginCommitEffectDrain()
	drain.attach()
	defer drain.finish(&completed)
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
	if p.lifecycle.hasPostEvents() {
		if drain.returnUnfinished(p.tree) || p.tree.hasPendingCommitEffects() {
			if app != nil {
				app.pendingOverflowWake = true
			}
			if p.win != nil && !p.win.closed {
				p.win.wakeIfNeedsNextFrame()
			}
		}
		completed = true
		return
	}
	p.tree.runCommitEffectBatch(drain, baseCx)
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

func (p *framePipeline) schedulePausedCommitEffectsDrain() {
	if p.lifecycle.hasPostEvents() || p.win == nil || p.win.closed || !p.win.isFrameLinkPaused() || !p.hasDrainableCommitEffects() {
		return
	}
	app := treeApp(p.tree)
	if app == nil {
		return
	}
	app.post(func() {
		if p.win == nil || p.win.closed || !p.hasDrainableCommitEffects() {
			return
		}
		app.Batch(func() {
			phaseTok := app.enterPhase(phaseDraining)
			drainDone := false
			defer func() {
				phaseTok.leave(drainDone)
			}()
			baseCx := p.tree.baseCx()
			baseCx.now = p.now
			p.tree.drainTreeCommitEffects(baseCx)
			drainDone = true
		})
	})
}

func (p *framePipeline) drainPostEvents() {
	if p == nil || p.lifecycle.drainingPostEvents || !p.lifecycle.hasPostEvents() {
		return
	}
	tok := pushActiveUIApp(treeApp(p.tree))
	defer popActiveUIApp(tok)
	l := &p.lifecycle
	l.drainingPostEvents = true
	completed := false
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
		if completed {
			p.schedulePausedCommitEffectsDrain()
		}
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
	completed = true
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
