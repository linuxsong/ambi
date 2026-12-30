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

type boundarySeedMode uint8

const (
	seedMainOnly boundarySeedMode = iota
	seedAllActiveOverlays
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
	b := bn.boundaryCold()
	if b == nil {
		return err
	}
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}
	if tx != nil && enclosingOverlay(bn) != nil {
		survivingHostOvID := enclosingOverlayID(bn)
		var meta purgedFaultMeta
		collectPurgedFaultMeta(bn.children, bn.id, nil, &meta)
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
	tx.purgeBuiltOverlaysInSubtree(bn.children)
	if s != nil {
		p.purgeSubtreeFromOverlayMaps(bn.children, s)
	}
	p.stageSubtreeUnmount(bn.children)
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
	p.seedBoundaryMaps(st, seedMode, s, tx)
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
				continue
			}
			if s != nil {
				if _, active := st.activeNodes[id]; active {
					s.frameGKs[gk] = id
				}
			}
		}
		if s != nil {
			syncOverlayScratchRefsAfterRecovery(p.tree, bn, st, s)
			syncOverlayScratchScrollControllersAfterRecovery(p.tree, bn, st, s)
		}
		tx.importPhase1FaultTracking(st)
		if tx != nil {
			tx.markNeedLiveRefCommit()
			tx.markNeedLiveScrollCtrlCommit()
		} else {
			p.tree.commitLiveRefs(p.tree.rootNode())
			p.tree.commitLiveTextFieldHosts(p.tree.rootNode())
			p.tree.commitLiveScrollControllers(p.tree.rootNode())
		}
		p.syncFocusWithinChainIfNeeded()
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

func syncOverlayScratchRefsAfterRecovery(t *treeStore, bn *RenderNode, st *phase1State, s *overlayScratch) {
	inOverlay := enclosingOverlay(bn) != nil
	for r, id := range st.seenRefs {
		if t.arena.resolve(id) == nil {
			delete(s.frameRefs, r)
			if inOverlay {
				delete(s.ovPendingRefs, r)
			}
			continue
		}
		s.frameRefs[r] = id
		if _, active := st.activeNodes[id]; inOverlay && active {
			s.ovPendingRefs[r] = id
		}
	}
	for os, id := range st.seenOverflowStates {
		if t.arena.resolve(id) == nil {
			delete(s.frameOverflowStates, os)
			continue
		}
		s.frameOverflowStates[os] = id
	}
	for ts, id := range st.seenTextStates {
		if t.arena.resolve(id) == nil {
			delete(s.seenTextStates, ts)
			continue
		}
		s.seenTextStates[ts] = id
	}
}

func syncOverlayScratchScrollControllersAfterRecovery(t *treeStore, bn *RenderNode, st *phase1State, s *overlayScratch) {
	inOverlay := enclosingOverlay(bn) != nil
	for c, id := range st.seenScrollControllers {
		if t.arena.resolve(id) == nil {
			delete(s.frameScrollControllers, c)
			if inOverlay {
				delete(s.ovPendingScrollControllers, c)
			}
			continue
		}
		s.frameScrollControllers[c] = id
		if _, active := st.activeNodes[id]; inOverlay && active {
			s.ovPendingScrollControllers[c] = id
		}
	}
}

func (p *framePipeline) seedBoundaryMaps(st *phase1State, seedMode boundarySeedMode, s *overlayScratch, tx *presentRestartState) {
	if s != nil {
		maps.Copy(st.seenGlobalKeys, s.frameGKs)
		for r, id := range s.frameRefs {
			if p.tree.arena.resolve(id) != nil {
				st.recordSeenRef(r, id)
			}
		}
		for os, id := range s.frameOverflowStates {
			if p.tree.arena.resolve(id) != nil {
				st.recordSeenOverflowState(os, id)
			}
		}
		for ts, id := range s.seenTextStates {
			if p.tree.arena.resolve(id) != nil {
				st.recordSeenTextState(ts, id)
			}
		}
		for c, id := range s.frameScrollControllers {
			if p.tree.arena.resolve(id) != nil {
				st.recordSeenScrollController(c, id)
			}
		}
		return
	}
	includeActiveOverlays := seedMode == seedAllActiveOverlays
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		// Record the overlay host's own GlobalKey/Ref before deciding whether to descend into its content.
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
		if n.isOverlayHost() {
			if !includeActiveOverlays {
				return
			}
			if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
				return
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(p.tree.rootNode())
	if tx != nil {
		for gk := range tx.tombstoneGKs {
			st.seenGlobalKeys[gk] = 0
		}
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
	p.lastVerifyErr = p.verifyFrameAgainstOracleFull(p.rootEl, p.viewWidth, p.viewHeight, normalizeScale(p.viewScale), now, scrollbarNow, preTree, nil, false, nil, p.resolveIdleMainTextSelection(), true)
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
	hasDrainablePostEvents := canDrainPost && p.lifecycle.hasPostEvents()
	hasPendingInputs := p.win != nil && p.win.input.canDrainPendingInputs()
	if !needFrame && !hasDrainablePostEvents && !hasPendingInputs {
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
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		presentSt.phase1Refs = st.seenRefs
		presentSt.phase1RefsPending = true
		presentSt.phase1TextStates = st.seenTextStates
		presentSt.phase1TextPending = true
		presentSt.phase1ScrollControllers = st.seenScrollControllers
		presentSt.phase1ScrollPending = true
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
		p.stageSemanticsExportPhaseWithSelection(root, p.viewWidth, p.viewHeight, false, activeRefs, activeIDs, &p.publishScratch.idScratch, &p.publishScratch.semScratch, presentSt.resolvedTextSel)
	}
	p.beforePublishStep(3)
	p.beforePublishStep(4)
	if !skipPaint {
		prevSem, semSaved = p.beginFrameSemantics(gen)
	}
	// --- PONR ---
	p.commitFramePublish(root, &presentSt, true)
	normalReturn = true
	if verify {
		scrollbarNow := p.now
		if p.scrollbar.hasLastPaintNow {
			scrollbarNow = p.scrollbar.lastPaintNow
		}
		p.lastVerifyErr = p.verifyFrameAgainstOracleFull(p.rootEl, p.viewWidth, p.viewHeight, scale, p.now, scrollbarNow, preTree, oracle.tape, skipPaint, &presentSt.scrollBatch, presentSt.resolvedTextSel, false)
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
	if !p.verifyOnly {
		p.commitOverflowStates(root)
		p.commitGeometryObservers(root, &presentSt, scrollChanged)
	}
	p.tree.clearMigratedPrevOps()
	p.commitAndDrainWithGen(root, baseCx, presentSt.mainLayoutsChanged, gen)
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
