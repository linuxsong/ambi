package core

import (
	"maps"
	"slices"
	"time"
)

const maxPostCommitEventsPerBatch = 256

// framePhaseDirtyMask excludes dirtySemantics because idIndex staleness is
// tracked solely by treeStore.ids.dirty.
const framePhaseDirtyMask = dirtyReconcile | subDirtyReconcile |
	dirtyStyle | subDirtyStyle |
	dirtyLayout | subDirtyLayout |
	dirtyPaint | subDirtyPaint |
	dirtySummary | subDirtySummary

type lifecycleHub struct {
	unmountSlots   []*componentSlot
	discardSlots   []*componentSlot
	pendingOnError []pendingBoundaryError
	pendingMount   []NodeID
	postEvents     []func()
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
		len(l.postEvents) > 0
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

func (p *framePipeline) recoverBoundarySingle(bn *RenderNode, err error, baseTheme *Theme, baseDir LayoutDirection) error {
	b := bn.boundaryCold()
	if b == nil {
		return err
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
	maps.Copy(st.seenGlobalKeys, p.tree.globalKeys)
	defer func() {
		p.tree.finalizeDetached(st)
		p.stageUnmountNodes(st.pendingUnmount)
		st.pendingUnmount = st.pendingUnmount[:0]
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
	return nil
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
	runBody := func() {
		p.tree.reconcileBoundaryFallback(st, bn, fbCx, err, false, nodePath)
	}
	if p.shouldTrackPhase() {
		p.tree.app.withPhase(phaseBuild, runBody)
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

func (p *framePipeline) viewportChanged() bool {
	return p.viewWidth != p.lastWidth || p.viewHeight != p.lastHeight || normalizeScale(p.viewScale) != p.lastScale
}

func (p *framePipeline) hasFrameWork() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.rootSub.needsRun(p.tree.app) || p.tree.ids.dirty || p.render.visualStale || p.viewportChanged() {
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
	if p.tree.rootSub == nil || p.tree.rootSub.state != computedClean || p.tree.ids.dirty || p.render.visualStale || p.viewportChanged() {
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
	p.lastVerifyErr = p.verifyFrameAgainstOracle(p.rootEl, p.viewWidth, p.viewHeight, normalizeScale(p.viewScale), preTree, nil)
}

func (p *framePipeline) runFrame() {
	p.checkWritablePhase("runFrame")
	if p == nil || p.tree == nil {
		return
	}
	p.prepareFrameRecoveryState()
	app := p.tree.app
	needFrame := p.hasFrameWork()
	hasPostEvents := len(p.lifecycle.postEvents) > 0
	if needFrame && !p.manualClock {
		p.now = time.Now()
	}
	if !needFrame && !hasPostEvents {
		if p.shouldVerifyIncremental() {
			p.runIdleOracleCheck()
		}
		return
	}
	if !needFrame && p.shouldVerifyIncremental() {
		p.runIdleOracleCheck()
	}
	app.Batch(func() {
		if !needFrame {
			app.withPhase(phaseDraining, p.drainPostEvents)
			return
		}
		p.executeFramePipeline(app)
	})
	if p.win != nil && p.win.drainAppWork() {
		app.notifyResolveWaiters(p.win)
	}
}

func (p *framePipeline) executeFramePipeline(app *App) {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	layoutsBefore := p.counters.Layouts
	vpChanged := p.viewportChanged()
	scale := normalizeScale(p.viewScale)

	var preTree *treeStore
	var oracle *frameOracleRun
	verify := p.shouldVerifyIncremental()
	if verify {
		preTree = clonePreFrameTree(p.tree)
		oracle = &frameOracleRun{tape: newVerifyBuildTape()}
		p.oracle = oracle
		defer func() { p.oracle = nil }()
	}

	root := p.tree.rootNode()
	if p.tree.rootSub.needsRun(app) || (root != nil && root.dirty&(dirtyReconcile|subDirtyReconcile) != 0) {
		st := p.tree.runRootPhase1WithOracle(p.rootEl, baseCx, false, p.enqueueBoundaryError, p.oracle)
		p.appendLifecycleFromPhase1(st)
		p.counters.Renders++
		root = p.tree.rootNode()
	}
	if root != nil {
		if vpChanged {
			p.render.visualStale = true
		}
		p.runStylePhase(root, baseCx.theme, baseCx.layoutDir, false)
		p.runLayoutPhase(root, p.viewWidth, p.viewHeight, scale, false)
		viewport := Rect{Width: p.viewWidth, Height: p.viewHeight}
		p.runSummaryPhase(root, baseCx.theme, viewport, false)
		p.runPaintPhase(root, baseCx.theme, p.viewWidth, p.viewHeight, scale)
	} else {
		p.clearEmptyFrame(baseCx.theme, p.viewWidth, p.viewHeight, scale)
	}
	if p.tree.ids.dirty {
		p.tree.ids.rebuild(root, p.tree.allowDuplicateIDs)
	}
	if verify {
		p.lastVerifyErr = p.verifyFrameAgainstOracle(p.rootEl, p.viewWidth, p.viewHeight, scale, preTree, oracle.tape)
	}
	p.commitAndDrain(root, baseCx, p.counters.Layouts != layoutsBefore)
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

	p.tree.arena.drainPendingFree(nil)

	if root != nil && layoutsChanged {
		commitPrevBounds(root)
	}

	hasDrainWork := len(discardSlots) > 0 || len(unmountSlots) > 0 || len(mount) > 0 || len(onErrors) > 0 || len(p.lifecycle.postEvents) > 0
	if !hasDrainWork {
		return
	}
	p.tree.app.withPhase(phaseDraining, func() {
		for _, slot := range discardSlots {
			slot.discard()
		}
		runComponentUnmounts(unmountSlots)
		for _, id := range mount {
			if p.win != nil && p.win.closed {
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
				return
			}
			if cb.fn != nil {
				cb.fn(cb.err)
			}
		}
		p.drainPostEvents()
	})
}

func (p *framePipeline) drainPostEvents() {
	if p == nil || len(p.lifecycle.postEvents) == 0 {
		return
	}
	q := p.lifecycle.postEvents
	count := min(len(q), maxPostCommitEventsPerBatch)
	batch := slices.Clone(q[:count])
	rem := copy(q, q[count:])
	clear(q[rem:])
	p.lifecycle.postEvents = q[:rem]

	idx := 0
	completed := false
	defer func() {
		if completed || idx+1 >= len(batch) || (p.win != nil && p.win.closed) {
			return
		}
		tail := batch[idx+1:]
		merged := make([]func(), len(tail)+len(p.lifecycle.postEvents))
		n := copy(merged, tail)
		copy(merged[n:], p.lifecycle.postEvents)
		p.lifecycle.postEvents = merged
	}()

	for idx = range batch {
		if p.win != nil && p.win.closed {
			completed = true
			return
		}
		fn := batch[idx]
		batch[idx] = nil
		if fn != nil {
			fn()
		}
	}
	completed = true
}

func callSlotUnmount(slot *componentSlot) (panicVal any) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
		}
	}()
	slot.commitUnmount()
	return nil
}

func runComponentUnmounts(slots []*componentSlot) {
	var firstPanic any
	hasPanic := false
	for _, slot := range slots {
		if slot == nil {
			continue
		}
		if pv := callSlotUnmount(slot); pv != nil && !hasPanic {
			firstPanic = pv
			hasPanic = true
		}
	}
	if hasPanic {
		panic(firstPanic)
	}
}
