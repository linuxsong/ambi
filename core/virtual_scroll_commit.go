package core

import (
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

type virtualContainerTx struct {
	started           bool
	localSt           *phase1State
	emittedGlobalKeys map[GlobalKey]struct{}
	acquiredRowSubs   []*nodeSubscriber
	nextRows          []virtualRowEntry
	pendingOnError    []pendingBoundaryError
	contentChanged    bool
	placedAnyRow      bool
}

func (p *framePipeline) runVirtualScrollStage2Container(
	st *presentRestartState,
	dm domainHandleMaps,
	domainBaseCx *Cx,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	sc := &p.postLayoutScratch

	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}

	localSt := newPhase1State(t)
	localSt.baseCx = domainBaseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = func(fn func(error), err error) {
			if fn != nil {
				tx.pendingOnError = append(tx.pendingOnError, pendingBoundaryError{fn: fn, err: err})
			}
		}
	}
	localSt.seenGlobalKeys = sc.levelSeenGlobalKeys
	localSt.seenRefs = dm.frameRefs
	localSt.seenOverflowStates = dm.frameOverflow
	localSt.seenTextStates = dm.frameText
	localSt.seenScrollControllers = dm.frameScroll
	localSt.gkUndo = &sc.handleUndo
	localSt.gkExcludeIDs = sc.barrierExcludeIDs
	tx.emittedGlobalKeys = make(map[GlobalKey]struct{}, 4)
	localSt.emittedGlobalKeys = tx.emittedGlobalKeys
	tx.localSt = localSt
	tx.nextRows = make([]virtualRowEntry, 0, len(plan.items))

	parentCx := t.buildNodeCx(vsNode, domainBaseCx)
	reconcileCx := *parentCx
	reconcileCx.readTarget = nil
	styleCtx := virtualScrollInheritedCtx(vc, t)
	inhMask := vc.pendingInhMask

	var parentPath string
	if localSt.oracle != nil {
		parentPath = canonicalPathOfNode(vsNode)
	}

	prevScale := p.layoutScale
	p.layoutScale = plan.proj.placed.scale
	defer func() {
		p.layoutScale = prevScale
	}()

	for i := range plan.items {
		item := &plan.items[i]
		rowNode, activeSub := p.reconcileVirtualRowInTx(localSt, vsNode, &reconcileCx, parentPath, item, tx)
		tx.nextRows = append(tx.nextRows, virtualRowEntry{
			index:   item.index,
			rowKind: item.rowKind,
			rowKey:  item.rowKey,
			nodeID:  rowNode.id,
			rowSub:  activeSub,
		})
		p.styleLayoutPlaceVirtualRowInTx(st, vc, &plan.proj, item, rowNode, styleCtx, inhMask, tx)
	}
}

func (p *framePipeline) reconcileVirtualRowInTx(
	localSt *phase1State,
	vsNode *RenderNode,
	reconcileCx *Cx,
	parentPath string,
	item *virtualRowPlanItem,
	tx *virtualContainerTx,
) (*RenderNode, *nodeSubscriber) {
	t := p.tree
	if item.action == vBuildReuse {
		return item.oldNode, item.oldSub
	}
	tx.contentChanged = true
	if item.action == vBuildReconcileExisting {
		rowNode := item.oldNode
		var rowPath string
		if localSt.oracle != nil {
			rowPath = canonicalPathOfNode(rowNode)
		}
		runRec := func() {
			t.reconcileExistingNode(localSt, rowNode, reconcileCx, rowPath)
		}
		if t.app != nil && !t.app.isVerifyReadOnly() {
			t.app.withPhase(phaseBuild, runRec)
		} else {
			runRec()
		}
		return rowNode, item.oldSub
	}

	tx.acquiredRowSubs = append(tx.acquiredRowSubs, item.newSub)
	var candBuf [1]*RenderNode
	var usedBuf [1]bool
	rc := reconcileContext{
		cx:             reconcileCx,
		parent:         vsNode,
		slotIndex:      0,
		flowPath:       virtualRowFlowPath(item.rowKind, item.index, item.rowKey),
		virtualRowKind: item.rowKind,
		virtualRowIdx:  item.index,
		virtualRowKey:  item.rowKey,
		parentPath:     parentPath,
	}
	if item.action == vBuildRebuild && item.oldNode != nil {
		candBuf[0] = item.oldNode
		rc.candidates = candBuf[:]
		rc.used = usedBuf[:]
	}
	var rowNode *RenderNode
	runRec := func() {
		rowNode = t.reconcileSingleRoot(localSt, item.builtEl, rc)
		if rowNode == nil {
			rowNode = t.reconcileSingleRoot(localSt, Div(), rc)
		}
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withPhase(phaseBuild, runRec)
	} else {
		runRec()
	}
	if item.action == vBuildRebuild && item.oldNode != nil && !usedBuf[0] {
		localSt.queueSubtreeDetach(item.oldNode)
	}
	return rowNode, item.newSub
}

func (p *framePipeline) styleLayoutPlaceVirtualRowInTx(
	st *presentRestartState,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	item *virtualRowPlanItem,
	rowNode *RenderNode,
	styleCtx inheritedStyleCtx,
	inhMask inheritedDirtyMask,
	tx *virtualContainerTx,
) {
	needStyle := item.action != vBuildReuse ||
		inhMask != 0 ||
		rowNode.dirty&(dirtyStyle|subDirtyStyle) != 0 ||
		rowNode.inhDirtyMask() != 0
	if needStyle {
		p.resolveStyleNode(rowNode, styleCtx, inhMask, false)
		tx.contentChanged = true
	}

	visRoot := firstVisualRowNode(rowNode)
	placedChanged := !vc.hasPlacedWindow ||
		vc.placed.scale != proj.placed.scale ||
		vc.placed.layoutDir != proj.placed.layoutDir ||
		vc.placed.rowCross != proj.placed.rowCross
	originChanged := !vc.hasPlacedWindow ||
		vc.placed.origin != proj.placed.origin ||
		vc.placed.padMainStart != proj.placed.padMainStart
	needLayout := item.action != vBuildReuse ||
		needStyle ||
		placedChanged ||
		originChanged ||
		rowNode.dirty&(dirtyLayout|subDirtyLayout) != 0 ||
		(visRoot != nil && visRoot.flags&flagStyleHidden == 0 && (visRoot.layoutID == invalidLayoutID ||
			visRoot.bounds.Width != item.rowW ||
			visRoot.bounds.Height != item.rowH ||
			rowNode.bounds.X != item.rowX ||
			rowNode.bounds.Y != item.rowY ||
			p.tree.layout.HasPendingInSubtree(visRoot.layoutID)))
	if needLayout {
		rowLID := p.syncLayoutTreeWithTightBox(rowNode, item.rowW, item.rowH)
		if rowLID != invalidLayoutID {
			avail := layout.Size[layout.AvailableSpace]{
				Width:  layout.Definite(item.rowW),
				Height: layout.Definite(item.rowH),
			}
			opts := layout.Options{
				RoundingScale:  proj.placed.scale,
				RoundingOrigin: layout.Point[float32]{X: item.rowX, Y: item.rowY},
			}
			if err := p.tree.layout.Compute(rowLID, avail, opts); err != nil {
				panic(err)
			}
		}
		tx.contentChanged = true
	}

	needPlace := needLayout || originChanged || rowNode.bounds.X != item.rowX || rowNode.bounds.Y != item.rowY
	if needPlace {
		p.placeNode(rowNode, item.rowX, item.rowY, proj.placed.scale, false)
		st.recordPostLayoutPlaced(rowNode.id)
		tx.placedAnyRow = true
		tx.contentChanged = true
	}
}

func firstVisualRowNode(n *RenderNode) *RenderNode {
	cur := n
	for cur != nil && cur.isTransparentHost() {
		if len(cur.children) == 0 {
			return nil
		}
		cur = cur.children[0]
	}
	return cur
}

func virtualScrollInheritedCtx(vc *virtualScrollCold, t *treeStore) inheritedStyleCtx {
	if vc != nil && vc.hasInheritedCtx {
		return vc.inheritedCtx
	}
	return baseInheritedStyleCtx(t.app.Theme(), t.effectiveLayoutDir())
}

// Gate B: re-verify check-only vBuildReuse rows inside the rollback-protected
// Stage 2 transaction so any panic rolls back the whole level and any stale
// dependency schedules the container in retryLevelContainers.
func (p *framePipeline) verifyAndClearCheckOnlyReusedInTx(
	plans []virtualContainerPlan,
	retry *[]*RenderNode,
	failingIdx *int,
) {
	for i := range plans {
		plan := &plans[i]
		if plan.shortCircuit || plan.emptyOrInvalid {
			continue
		}
		*failingIdx = i
		if p.containerCheckOnlyNeedsRetry(plan) {
			plan.node.dirty |= dirtyPostLayout
			*retry = append(*retry, plan.node)
		}
	}
}

func (p *framePipeline) containerCheckOnlyNeedsRetry(plan *virtualContainerPlan) bool {
	for j := range plan.items {
		item := &plan.items[j]
		if !item.clearCheckOnlyInPhaseB {
			continue
		}
		if item.oldSub != nil && item.oldSub.needsRun(p.tree.app) {
			return true
		}
		if item.oldNode != nil && item.oldNode.flags&flagDead == 0 && item.oldNode.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			if resolveCheckOnlyDirtySubtree(p.tree, item.oldNode) {
				return true
			}
		}
	}
	return false
}

// finalizeVirtualScrollLevel performs 100% zero-user-code, zero-panic atomic commit
// for an entire level after Phase B Stage 2 + Gate A + Gate B succeed.
func (p *framePipeline) finalizeVirtualScrollLevel(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	domainOverlayID NodeID,
	plans []virtualContainerPlan,
	txs []virtualContainerTx,
	overflow []*RenderNode,
) (progressed bool) {
	sc := &p.postLayoutScratch
	for i := range plans {
		plan := &plans[i]
		vsNode := plan.node
		isRetry := slices.Contains(sc.retryLevelContainers, vsNode)
		if plan.shortCircuit {
			if !isRetry {
				vsNode.dirty &^= dirtyPostLayout
				enqueueNestedVirtualScrollsFromMounted(p.tree, vsNode, &sc.pendingNextLevel)
			}
			continue
		}
		if p.finalizeSingleVirtualScrollContainer(st, s, dm, domainOverlayID, plan, &txs[i], isRetry) {
			progressed = true
		}
	}
	for _, ovHost := range overflow {
		if vc := ovHost.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		p.tree.markDirty(ovHost, dirtyPostLayout)
	}
	return progressed
}

func (p *framePipeline) finalizeSingleVirtualScrollContainer(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	domainOverlayID NodeID,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	isRetry bool,
) bool {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	scNode := plan.sc
	proj := &plan.proj
	trackAnim := t.canTrackAnim()

	if plan.poolPopped > 0 {
		rem := len(vc.freeRowSubs) - plan.poolPopped
		clear(vc.freeRowSubs[rem:])
		vc.freeRowSubs = vc.freeRowSubs[:rem]
	}

	// 1. Commit new row subscribers and recycle replaced old row subscribers.
	for i := range plan.items {
		item := &plan.items[i]
		if item.newSub != nil {
			item.newSub.commitRecord()
			if trackAnim {
				t.anim.setVirtualRowMoving(item.newSub, item.stillMoving)
			}
		}
		if item.action == vBuildRebuild && item.oldSub != nil && item.oldSub != item.newSub {
			recycleVirtualRowSub(t, vc, item.oldSub)
		}
	}

	// 2. Unmount leaving rows and detached nodes from Stage 2.
	unmountedAny := false
	if tx.localSt != nil {
		for i := range plan.leavingRows {
			recycleVirtualRowSub(t, vc, plan.leavingRows[i].rowSub)
			if n := t.arena.resolve(plan.leavingRows[i].nodeID); n != nil && n.flags&flagDead == 0 {
				tx.localSt.detachedRoots = append(tx.localSt.detachedRoots, n)
			}
		}
		if p.finalizeVirtualStage2LocalState(st, s, dm, tx.localSt) {
			unmountedAny = true
		}
	} else {
		unmountedAny = p.unmountLeavingVirtualRows(st, vc, plan.leavingRows)
	}
	if len(tx.pendingOnError) > 0 {
		p.lifecycle.pendingOnError = append(p.lifecycle.pendingOnError, tx.pendingOnError...)
		clear(tx.pendingOnError)
		tx.pendingOnError = nil
	}

	// 3. Hand off owned projectedExtents (or clear on empty/invalid/fixed) and update sync fields.
	p.commitVirtualScrollExtentsAndConfig(vc, proj)

	// 4. Commit scroll metrics & contentSize (unique writer for kindVirtualScroll).
	scrollChanged := p.commitVirtualScrollMetrics(vsNode, scNode, proj)

	// 5. Queue rising-edge diagnostic errors purely in memory (dispatched outside atomic commit).
	p.queueVirtualDiagChanges(vc, proj.nextDiagSig)

	// 6. Atomically project mountedRows + vsNode.children + placed snapshot.
	nextWinStart, nextWinEnd := 0, 0
	if plan.win.hasWindow && !plan.emptyOrInvalid {
		nextWinStart = plan.win.winStart
		nextWinEnd = plan.win.winEnd
	}
	nextPinTarget := -1
	nextPinFocus := -1
	if !plan.emptyOrInvalid {
		nextPinTarget = plan.win.nextPinnedTarget
		nextPinFocus = plan.pinnedFocusIdx
	}
	topoChanged := p.applyVirtualScrollWindowSnapshot(
		st,
		vsNode,
		vc,
		scNode,
		tx.nextRows,
		nextWinStart,
		nextWinEnd,
		nextPinFocus,
		nextPinTarget,
		proj.placed,
		true,
		tx.contentChanged || scrollChanged,
	)

	// 7. Clear row layout dirty bits & host dirtyPostLayout (unless retrying via Gate B).
	for i := range tx.nextRows {
		if rowNode := t.arena.resolve(tx.nextRows[i].nodeID); rowNode != nil && rowNode.flags&flagDead == 0 {
			clearOverlaySubtreeLayoutDirty(rowNode)
		}
	}
	if !isRetry {
		vsNode.dirty &^= dirtyPostLayout
		enqueueNestedVirtualScrollsFromMounted(t, vsNode, &p.postLayoutScratch.pendingNextLevel)
	}
	if unmountedAny || topoChanged || tx.contentChanged {
		st.markNeedLiveRefCommit()
		st.markNeedLiveScrollCtrlCommit()
	}
	if topoChanged || tx.contentChanged || tx.placedAnyRow {
		if st != nil {
			st.hadPostLayoutReconcile = true
			if domainOverlayID == 0 {
				st.mainPostLayoutChanged = true
			}
		}
		p.render.visualStale = true
	} else if scrollChanged {
		p.render.visualStale = true
	}
	return topoChanged || tx.contentChanged || scrollChanged
}

func recycleVirtualRowSub(t *treeStore, vc *virtualScrollCold, sub *nodeSubscriber) {
	if sub == nil {
		return
	}
	sub.clearDeps()
	if t != nil && t.canTrackAnim() {
		t.anim.clearVirtualRowSub(sub)
	}
	if vc != nil && len(vc.freeRowSubs) < maxVirtualRowSubPool {
		vc.freeRowSubs = append(vc.freeRowSubs, sub)
	}
}

func (p *framePipeline) unmountLeavingVirtualRows(
	st *presentRestartState,
	vc *virtualScrollCold,
	leaving []virtualRowEntry,
) bool {
	if len(leaving) == 0 {
		return false
	}
	var roots []*RenderNode
	for i := range leaving {
		recycleVirtualRowSub(p.tree, vc, leaving[i].rowSub)
		if n := p.tree.arena.resolve(leaving[i].nodeID); n != nil && n.flags&flagDead == 0 {
			roots = append(roots, n)
		}
	}
	if len(roots) == 0 {
		return false
	}
	st.purgeBuiltOverlaysInSubtree(roots)
	p.stageSubtreeUnmount(roots)
	return true
}

func (p *framePipeline) finalizeVirtualStage2LocalState(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	localSt *phase1State,
) bool {
	t := p.tree
	unmounted := false
	t.finalizeDetached(localSt)
	if st != nil && len(st.builtOverlays) > 0 {
		for _, u := range localSt.pendingUnmount {
			if u != nil && u.isOverlayHost() {
				delete(st.builtOverlays, u.id)
			}
		}
	}
	st.importPhase1FaultTracking(localSt)
	if len(localSt.pendingUnmount) > 0 {
		unmounted = true
	}
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, s, st)
			if dm.frameGKs != nil {
				dm.frameGKs[gk] = 0
			}
			continue
		}
		if _, active := localSt.activeNodes[id]; active && dm.frameGKs != nil {
			dm.frameGKs[gk] = id
		}
	}
	return unmounted
}

func (p *framePipeline) commitVirtualScrollExtentsAndConfig(vc *virtualScrollCold, proj *virtualProjectedMetrics) {
	if vc == nil {
		return
	}
	if proj.placed.hostHidden || proj.val.blockingErr != nil {
		proj.releaseOwnedExtents()
		if vc.extentsValid || vc.extents.len() > 0 {
			vc.extents.reset()
			vc.extentsValid = false
		}
		vc.syncedMode = virtualExtentInvalid
		vc.syncedItemCount = 0
		vc.syncedDataVersion = 0
		vc.specDirty = false
		vc.pendingInhMask = 0
		return
	}
	if proj.val.mode == virtualExtentVariable {
		if proj.ownsProjectedExtents {
			old := vc.extents
			vc.extents = proj.projectedExtents
			proj.projectedExtents = blockedExtentIndex{}
			proj.ownsProjectedExtents = false
			proj.extentsPtr = &vc.extents
			old.reset()
		}
		vc.extentsValid = true
	} else {
		proj.releaseOwnedExtents()
		if vc.extentsValid || vc.extents.len() > 0 {
			vc.extents.reset()
		}
		vc.extentsValid = false
	}
	vc.syncedMode = proj.val.mode
	vc.syncedItemCount = vc.itemCount
	vc.syncedDataVersion = vc.dataVersion
	vc.specDirty = false
	vc.pendingInhMask = 0
}

func (p *framePipeline) commitVirtualScrollMetrics(vsNode *RenderNode, sc *scrollCold, proj *virtualProjectedMetrics) bool {
	if sc == nil {
		return false
	}
	prevInfo := nodeScrollInfo(vsNode)
	prevOffset := sc.offset
	prevContent := vsNode.contentSize
	prevVP := sc.viewport
	prevMin := sc.min
	prevMax := sc.max

	if proj.placed.hostHidden || proj.val.blockingErr != nil {
		sc.viewport = Size{}
		sc.contentSize = Size{}
		sc.min = Point{}
		sc.max = Point{}
		sc.offset = Point{}
		sc.hasPrevMax = false
		sc.prevMaxY = 0
		vsNode.contentSize = Size{}
	} else {
		sc.viewport = proj.placed.viewport
		sc.contentSize = proj.contentSize
		sc.min = proj.min
		sc.max = proj.max
		sc.offset = proj.projOffset
		sc.hasPrevMax = proj.hasPrevMax
		sc.prevMaxY = proj.prevMaxY
		vsNode.contentSize = proj.contentSize
	}
	changed := sc.viewport != prevVP ||
		sc.contentSize != prevContent ||
		sc.min != prevMin ||
		sc.max != prevMax ||
		sc.offset != prevOffset
	nextInfo := nodeScrollInfo(vsNode)
	if !sc.hasPrevOffset || sc.prevOffset != sc.offset || sc.prevScale != proj.placed.scale || prevInfo != nextInfo {
		p.markScrollPrevDirty(vsNode)
	}
	if changed {
		sc.invalidateContentCache()
	}
	return changed
}

func (p *framePipeline) queueVirtualDiagChanges(vc *virtualScrollCold, next virtualDiagSig) {
	if vc == nil {
		return
	}
	prev := vc.diagSig
	vc.diagSig = next
	if p.verifyOnly {
		return
	}
	q := &p.postLayoutScratch.pendingDiagErrors
	if next.invalidCount && !prev.invalidCount {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollInvalidItemCount})
	}
	if next.variableItemCountExceeded && !prev.variableItemCountExceeded {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollVariableItemCountExceeded})
	}
	if next.invalidExtent && !prev.invalidExtent {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollInvalidExtentMode})
	}
	if next.nilBuildItem && !prev.nilBuildItem {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollNilBuildItem})
	}
	if next.invalidAxis && !prev.invalidAxis {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollInvalidAxis})
	}
	if next.rowBudgetExceeded && !prev.rowBudgetExceeded {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollRowBudgetExceeded})
	}
	if next.duplicateItemKey && !prev.duplicateItemKey {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollDuplicateItemKey})
	}
	if next.nestBudgetExceeded && !prev.nestBudgetExceeded {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollNestBudgetExceeded})
	}
}

func (p *framePipeline) flushPendingPostLayoutDiagnostics() {
	q := p.postLayoutScratch.pendingDiagErrors
	if len(q) == 0 {
		return
	}
	var inline [4]pendingPostLayoutDiag
	var batch []pendingPostLayoutDiag
	if len(q) <= len(inline) {
		batch = append(inline[:0], q...)
	} else {
		batch = append([]pendingPostLayoutDiag(nil), q...)
	}
	p.postLayoutScratch.pendingDiagErrors = shrinkOrClearSlice(q)
	for i := range batch {
		p.reportOverlayError(batch[i].err)
	}
}

// applyVirtualScrollWindowSnapshot is the sole authoritative writer for
// vc.{mountedRows, windowStart, windowEnd, pinnedFocusIdx, placed, hasPlacedWindow}
// and vsNode.children during a live VirtualScroll's lifetime.
func (p *framePipeline) applyVirtualScrollWindowSnapshot(
	st *presentRestartState,
	vsNode *RenderNode,
	vc *virtualScrollCold,
	sc *scrollCold,
	nextRows []virtualRowEntry,
	winStart int,
	winEnd int,
	pinnedFocusIdx int,
	nextPinnedTarget int,
	placed virtualScrollPlacedSnapshot,
	hasPlacedWindow bool,
	contentVisualChanged bool,
) (topoChanged bool) {
	if vc.pinnedTargetIdx != nextPinnedTarget {
		if !p.verifyOnly && p.win != nil && sc != nil {
			st.recordScrollOffsetAndPinUndo(vsNode, sc.offset)
		}
		vc.pinnedTargetIdx = nextPinnedTarget
	}

	topoChanged = !mountedRowIDsEqual(vc.mountedRows, nextRows) || len(vsNode.children) != len(nextRows)
	if len(nextRows) == 0 {
		if len(vc.mountedRows) > 0 {
			clear(vc.mountedRows)
			vc.mountedRows = vc.mountedRows[:0]
		}
		if len(vsNode.children) > 0 {
			clear(vsNode.children)
			vsNode.children = vsNode.children[:0]
		}
	} else {
		if cap(vc.mountedRows) >= len(nextRows) {
			oldLen := len(vc.mountedRows)
			vc.mountedRows = vc.mountedRows[:len(nextRows)]
			copy(vc.mountedRows, nextRows)
			if oldLen > len(nextRows) {
				clear(vc.mountedRows[len(nextRows):oldLen])
			}
		} else {
			vc.mountedRows = append([]virtualRowEntry(nil), nextRows...)
		}
		if cap(vsNode.children) >= len(nextRows) {
			oldLen := len(vsNode.children)
			vsNode.children = vsNode.children[:len(nextRows)]
			if oldLen > len(nextRows) {
				clear(vsNode.children[len(nextRows):oldLen])
			}
		} else {
			vsNode.children = make([]*RenderNode, len(nextRows))
		}
		for i := range nextRows {
			ch := p.tree.arena.resolve(nextRows[i].nodeID)
			vsNode.children[i] = ch
			if ch != nil {
				ch.parentPtr = vsNode
			}
		}
	}

	vc.windowStart = winStart
	vc.windowEnd = winEnd
	vc.pinnedFocusIdx = pinnedFocusIdx
	vc.placed = placed
	vc.hasPlacedWindow = hasPlacedWindow

	if topoChanged {
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		if sc != nil {
			sc.invalidateContentCache()
		}
		p.tree.markDirty(vsNode, dirtySummary|dirtyPaint|dirtySemantics)
	} else if contentVisualChanged {
		if sc != nil {
			sc.invalidateContentCache()
		}
		p.tree.markDirty(vsNode, dirtySummary|dirtyPaint)
	}
	return topoChanged
}

func mountedRowIDsEqual(a, b []virtualRowEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].nodeID != b[i].nodeID || a[i].index != b[i].index || a[i].rowKind != b[i].rowKind || a[i].rowKey != b[i].rowKey {
			return false
		}
	}
	return true
}

// --- Whole-level Stage 2 Rollback + O(|handleUndo|) Dead-Owner Sweep ---

func (p *framePipeline) rollbackVirtualScrollLevelTx(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	plans []virtualContainerPlan,
	txs []virtualContainerTx,
	failingIdx int,
	failingHost *RenderNode,
	caught any,
) {
	sc := &p.postLayoutScratch
	uncatchable := isUncatchablePanic(caught)

	nestedBoundaryRolledBack := false
	if !uncatchable && failingIdx >= 0 && failingIdx < len(plans) && txs[failingIdx].started &&
		failingHost != nil && failingHost != plans[failingIdx].node {
		err := recoveredToError(caught)
		if bn, _ := p.findEnclosingBoundary(failingHost.parentPtr, plans[failingIdx].node, err); bn != nil {
			nestedBoundaryRolledBack = true
		}
	}

	// 1. Replay domain handle undo log in reverse order.
	sc.handleUndo.replay(p.tree)

	// 2. Roll back every container whose Stage 2 started (including siblings after
	// failingIdx on Gate B panic) and abort Stage 1 builds on untouched containers.
	for i := range plans {
		if txs[i].started {
			writeTombstones := i == failingIdx && !uncatchable && !nestedBoundaryRolledBack
			p.rollbackVirtualScrollStage2Container(st, s, dm, &plans[i], &txs[i], writeTombstones)
			continue
		}
		for j := range plans[i].items {
			if sub := plans[i].items[j].newSub; sub != nil {
				sub.abortRecord()
				plans[i].items[j].newSub = nil
			}
		}
	}

	// 4. Sweep any dead owners left in authoritative/domain tables by handleUndo replay.
	sweepDeadUndoOwners(p.tree, &sc.handleUndo)
	sc.handleUndo.clear()

	// 5. Release all un-handed-off projectedExtents across the entire level.
	for i := range plans {
		plans[i].proj.releaseOwnedExtents()
	}

	// 6. Re-panic uncatchable errors after pruning dead authoritative bindings.
	if uncatchable {
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		panic(caught)
	}
	if nestedBoundaryRolledBack {
		return
	}
	if (failingHost == nil || failingHost.flags&flagDead != 0) && failingIdx >= 0 && failingIdx < len(plans) {
		failingHost = plans[failingIdx].node
	}
	p.recoverPostLayoutPanic(failingHost, caught, s, st)
}

func (p *framePipeline) rollbackVirtualScrollStage2Container(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	writeTombstones bool,
) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	sc := &p.postLayoutScratch

	if len(tx.pendingOnError) > 0 {
		clear(tx.pendingOnError)
		tx.pendingOnError = nil
	}
	for _, sub := range tx.acquiredRowSubs {
		if sub != nil {
			sub.abortRecord()
			sub.clearDeps()
			if t.canTrackAnim() {
				t.anim.clearVirtualRowSub(sub)
			}
		}
	}
	for i := range plan.items {
		if sub := plan.items[i].newSub; sub != nil {
			sub.abortRecord()
			plan.items[i].newSub = nil
		}
	}

	var oldRoots []*RenderNode
	if vc != nil {
		for i := range vc.mountedRows {
			if sub := vc.mountedRows[i].rowSub; sub != nil {
				sub.clearDeps()
				if t.canTrackAnim() {
					t.anim.clearVirtualRowSub(sub)
				}
			}
			if n := t.arena.resolve(vc.mountedRows[i].nodeID); n != nil && n.flags&flagDead == 0 {
				oldRoots = append(oldRoots, n)
			}
		}
	}

	localSt := tx.localSt
	st.purgeBuiltOverlaysInSubtree(oldRoots)
	if localSt != nil {
		st.purgeBuiltOverlaysInSubtree(localSt.detachedRoots)
		for _, u := range localSt.claimedOrder {
			if u != nil && u != vsNode {
				st.purgeBuiltOverlaysInSubtree([]*RenderNode{u})
			}
		}
		if len(localSt.pendingMount) > 0 {
			clear(localSt.pendingMount)
			localSt.pendingMount = localSt.pendingMount[:0]
		}
	}

	purgeSubtreeFromDomainMaps(oldRoots, dm)
	if localSt != nil {
		purgeSubtreeFromDomainMaps(localSt.detachedRoots, dm)
		purgeSubtreeFromDomainMaps(localSt.claimedOrder, dm)
	}

	if writeTombstones {
		for gk := range tx.emittedGlobalKeys {
			p.recordPostLayoutTombstone(gk, s, dm, st)
		}
		visited := make(map[NodeID]struct{}, len(oldRoots)+4)
		p.recordSubtreePostLayoutTombstones(oldRoots, vsNode.id, visited, s, dm, st)
		if localSt != nil {
			p.recordSubtreePostLayoutTombstones(localSt.detachedRoots, vsNode.id, visited, s, dm, st)
			p.recordSubtreePostLayoutTombstones(localSt.claimedOrder, vsNode.id, visited, s, dm, st)
		}
	}

	if localSt != nil {
		for _, u := range slices.Backward(localSt.claimedOrder) {
			if u != nil && u != vsNode {
				p.stageSubtreeUnmount([]*RenderNode{u})
			}
		}
		p.stageSubtreeUnmount(localSt.detachedRoots)
		if len(localSt.pendingUnmount) > 0 {
			p.stageUnmountNodes(localSt.pendingUnmount)
			localSt.pendingUnmount = localSt.pendingUnmount[:0]
		}
	}
	p.stageSubtreeUnmount(oldRoots)

	if vc != nil {
		p.applyVirtualScrollWindowSnapshot(
			st,
			vsNode,
			vc,
			plan.sc,
			nil,
			0,
			0,
			-1,
			vc.pinnedTargetIdx,
			virtualScrollPlacedSnapshot{},
			false,
			true,
		)
	} else {
		clear(vsNode.children)
		vsNode.children = vsNode.children[:0]
	}
	t.markDirty(vsNode, dirtyPostLayout)
	sc.unwindDirtyIDs = append(sc.unwindDirtyIDs, vsNode.id)
	st.markNeedLiveRefCommit()
	st.markNeedLiveScrollCtrlCommit()
}

func (p *framePipeline) recordPostLayoutTombstone(gk GlobalKey, s *overlayScratch, dm domainHandleMaps, tx *presentRestartState) {
	if !gk.Valid() {
		return
	}
	p.recordOverlayTombstone(gk, s, tx)
	if dm.frameGKs != nil {
		dm.frameGKs[gk] = 0
	}
}

func (p *framePipeline) recordSubtreePostLayoutTombstones(
	roots []*RenderNode,
	excludeID NodeID,
	visited map[NodeID]struct{},
	s *overlayScratch,
	dm domainHandleMaps,
	tx *presentRestartState,
) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		if _, seen := visited[n.id]; seen {
			return
		}
		visited[n.id] = struct{}{}
		if gk := n.globalKey(); gk.Valid() {
			p.recordPostLayoutTombstone(gk, s, dm, tx)
		}
		for _, ch := range n.children {
			if ch != nil && ch.parentPtr == n {
				walk(ch)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (p *framePipeline) recoverPostLayoutPanic(
	failingHost *RenderNode,
	caught any,
	s *overlayScratch,
	tx *presentRestartState,
) {
	var err error
	if pep, ok := caught.(phaseErrorPanic); ok {
		err = pep.err
	} else {
		err = recoveredToError(caught)
	}
	var start *RenderNode
	if failingHost != nil {
		start = failingHost.parentPtr
	}
	capCtx := faultModalCaptureCtx{scratch: s}
	if failingHost != nil && s != nil {
		capCtx.failingPrivate = overlaySubtreeHasPrivate(failingHost)
	}
	p.recoverBoundaryCascadeTx(start, err, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), s, tx, capCtx)
}
