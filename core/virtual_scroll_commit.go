package core

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
)

type virtualStep2Context struct {
	runStep2      bool
	vsNode        *RenderNode
	vc            *virtualScrollCold
	sc            *scrollCold
	scale         float32
	styleCtx      inheritedStyleCtx
	inhMask       inheritedDirtyMask
	placedChanged bool
	originChanged bool
}

// --- Step 1: Pure Reconcile + Atomic Commit & Release of localSt ---

func (p *framePipeline) runVirtualScrollStep1(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	plan *virtualContainerPlan,
) (step2 virtualStep2Context, progressed bool, ok bool) {
	if plan.emptyOrInvalid {
		progressed = p.commitEmptyVirtualScrollContainer(st, s, pass.domainOverlayID, plan)
		return virtualStep2Context{}, progressed, true
	}

	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	scNode := plan.sc
	proj := &plan.proj

	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}

	// Capture Step 2 pre-commit snapshots before Step 1 mutates vc.{placed, hasPlacedWindow, pendingInhMask}.
	step2 = virtualStep2Context{
		runStep2: true,
		vsNode:   vsNode,
		vc:       vc,
		sc:       scNode,
		scale:    proj.placed.scale,
		styleCtx: virtualScrollInheritedCtx(vc, t),
		inhMask:  vc.pendingInhMask,
		placedChanged: !vc.hasPlacedWindow ||
			vc.placed.scale != proj.placed.scale ||
			vc.placed.layoutDir != proj.placed.layoutDir ||
			vc.placed.rowCross != proj.placed.rowCross,
		originChanged: !vc.hasPlacedWindow ||
			vc.placed.origin != proj.placed.origin ||
			vc.placed.padMainStart != proj.placed.padMainStart,
	}

	domainBaseCx := p.buildPostLayoutBaseCx()
	localSt := newPhase1State(t)
	localSt.baseCx = domainBaseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if st != nil && len(st.tombstoneGKs) > 0 {
		for gk := range st.tombstoneGKs {
			localSt.seenGlobalKeys[gk] = 0
		}
	}
	var pendingOnError []pendingBoundaryError
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = func(fn func(error), err error) {
			if fn != nil {
				pendingOnError = append(pendingOnError, pendingBoundaryError{fn: fn, err: err})
			}
		}
	}

	nextRows := make([]virtualRowEntry, 0, len(plan.items))
	contentChanged := false
	caught := p.executeStep1RowsProtected(localSt, domainBaseCx, plan, &nextRows, &contentChanged)
	if caught != nil {
		p.teardownUncommittedStep1(st, s, pass, plan, localSt, nextRows, pendingOnError, caught)
		return virtualStep2Context{}, false, false
	}

	progressed = p.commitVirtualScrollStep1(st, s, pass.domainOverlayID, plan, localSt, nextRows, pendingOnError, contentChanged)
	// localSt goes out of scope immediately upon return, releasing it before Step 2.
	return step2, progressed, true
}

func (p *framePipeline) executeStep1RowsProtected(
	localSt *phase1State,
	domainBaseCx *Cx,
	plan *virtualContainerPlan,
	nextRows *[]virtualRowEntry,
	contentChanged *bool,
) (caught any) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	parentCx := t.buildNodeCx(vsNode, domainBaseCx)
	reconcileCx := *parentCx
	reconcileCx.readTarget = nil

	var parentPath string
	if localSt.oracle != nil {
		parentPath = canonicalPathOfNode(vsNode)
	}

	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	runBody := func() {
		for i := range plan.items {
			item := &plan.items[i]
			var prevEntry *virtualRowEntry
			if item.oldPos >= 0 && item.oldPos < len(vc.mountedRows) {
				prevEntry = &vc.mountedRows[item.oldPos]
			}
			rowNode, activeSub, rowChanged := p.reconcileVirtualRowStep1(localSt, vsNode, vc, parentCx, &reconcileCx, parentPath, &plan.proj, item, &plan.poolPopped)
			if rowChanged {
				*contentChanged = true
			}
			*nextRows = append(*nextRows, buildNextVirtualRowEntry(item, prevEntry, plan.proj.projOffset, rowNode, activeSub))
		}
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withBuildPhase(t, runBody)
	} else {
		runBody()
	}
	return nil
}

func buildNextVirtualRowEntry(
	item *virtualRowPlanItem,
	prevEntry *virtualRowEntry,
	projOffset Point,
	rowNode *RenderNode,
	activeSub *nodeSubscriber,
) virtualRowEntry {
	entry := virtualRowEntry{
		index:   item.index,
		rowKind: item.rowKind,
		rowKey:  item.rowKey,
		nodeID:  rowNode.id,
		rowSub:  activeSub,
	}
	if item.action == vBuildRebuild || item.action == vBuildNew {
		entry.readScrollOffset = item.readScrollOffset
		if entry.readScrollOffset {
			entry.builtScrollOffset = projOffset
		}
		return entry
	}
	if prevEntry != nil {
		entry.readScrollOffset = prevEntry.readScrollOffset
		entry.builtScrollOffset = prevEntry.builtScrollOffset
		entry.hasLayoutBox = prevEntry.hasLayoutBox
		entry.lastLayoutW = prevEntry.lastLayoutW
		entry.lastLayoutH = prevEntry.lastLayoutH
		entry.lastPlacedX = prevEntry.lastPlacedX
		entry.lastPlacedY = prevEntry.lastPlacedY
	}
	return entry
}

func validateVirtualRowRootInStep1(localSt *phase1State, vsNode, rowNode *RenderNode) {
	if rowNode == nil || rowNode.flags&flagDead != 0 {
		panic(errDuplicateGlobalKey)
	}
	if _, claimed := localSt.activeNodes[rowNode.id]; claimed || rowNode.parentPtr != vsNode {
		panic(errDuplicateGlobalKey)
	}
}

func (p *framePipeline) reconcileVirtualRowStep1(
	localSt *phase1State,
	vsNode *RenderNode,
	vc *virtualScrollCold,
	parentCx *Cx,
	reconcileCx *Cx,
	parentPath string,
	proj *virtualProjectedMetrics,
	item *virtualRowPlanItem,
	poolPopped *int,
) (*RenderNode, *nodeSubscriber, bool) {
	t := p.tree
	if item.action == vBuildReuse {
		rowNode := item.oldNode
		validateVirtualRowRootInStep1(localSt, vsNode, rowNode)
		var rowPath string
		if localSt.oracle != nil {
			rowPath = canonicalPathOfNode(rowNode)
		}
		prevMounts := len(localSt.pendingMount)
		prevDetached := len(localSt.detachedRoots)
		prevTombstones := len(localSt.emittedTombstones)
		t.markExistingActive(localSt, rowNode, rowPath)
		rowChanged := len(localSt.pendingMount) != prevMounts ||
			len(localSt.detachedRoots) != prevDetached ||
			len(localSt.emittedTombstones) != prevTombstones
		return rowNode, item.oldSub, rowChanged
	}
	if item.action == vBuildReconcileExisting {
		rowNode := item.oldNode
		validateVirtualRowRootInStep1(localSt, vsNode, rowNode)
		var rowPath string
		if localSt.oracle != nil {
			rowPath = canonicalPathOfNode(rowNode)
		}
		rowPrevText := prevNodeEffectiveRawTextColor(t, vsNode, nodePresentedInheritedRawTextColor(t, vsNode))
		rowPrevTheme := nodePresentedTheme(t, vsNode)
		t.reconcileExistingNode(localSt, rowNode, reconcileCx, rowPath, rowPrevText, rowPrevTheme)
		return rowNode, item.oldSub, true
	}

	newSub := peekVirtualRowSub(t, vsNode.id, vc, poolPopped)
	item.newSub = newSub
	item.readScrollOffset = false
	el := invokeVirtualBuildItem(t.app, parentCx, vc, proj, newSub, item.index, &item.readScrollOffset)
	resolved, hasContent, err := unwrapSingleSlot(el)
	if err != nil {
		panic(err)
	}
	if !hasContent {
		resolved = Div()
	}
	item.stillMoving = newSub.nextReads.stillMoving
	item.delayWakeAt = newSub.nextReads.delayWakeAt

	var candBuf [1]*RenderNode
	var usedBuf [1]bool
	rc := reconcileContext{
		cx:                     reconcileCx,
		parent:                 vsNode,
		slotIndex:              0,
		flowPath:               virtualRowFlowPath(item.rowKind, item.index, item.rowKey),
		virtualRowKind:         item.rowKind,
		virtualRowIdx:          item.index,
		virtualRowKey:          item.rowKey,
		parentPath:             parentPath,
		prevInheritedTextColor: prevNodeEffectiveRawTextColor(t, vsNode, nodePresentedInheritedRawTextColor(t, vsNode)),
		prevPresentedTheme:     nodePresentedTheme(t, vsNode),
	}
	if item.action == vBuildRebuild && item.oldNode != nil {
		candBuf[0] = item.oldNode
		rc.candidates = candBuf[:]
		rc.used = usedBuf[:]
	}
	rowNode := t.reconcileSingleRoot(localSt, resolved, rc)
	if rowNode == nil {
		rowNode = t.reconcileSingleRoot(localSt, Div(), rc)
	}
	if item.action == vBuildRebuild && item.oldNode != nil && !usedBuf[0] {
		localSt.queueSubtreeDetach(item.oldNode)
	}
	return rowNode, newSub, true
}

func (p *framePipeline) commitEmptyVirtualScrollContainer(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	plan *virtualContainerPlan,
) bool {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	scNode := plan.sc
	proj := &plan.proj

	unmountedAny := false
	if len(plan.leavingRows) > 0 {
		var roots []*RenderNode
		for i := range plan.leavingRows {
			p.recycleVirtualRowSub(vc, plan.leavingRows[i].rowSub)
			if n := t.arena.resolve(plan.leavingRows[i].nodeID); n != nil && n.flags&flagDead == 0 {
				roots = append(roots, n)
			}
		}
		if len(roots) > 0 {
			unmounted := collectLiveSubtreeNodes(roots)
			st.purgeBuiltOverlaysInSubtree(roots)
			purgeDeadOrUnmountedFromOverlayMaps(t, s, unmounted)
			p.stageSubtreeUnmount(roots)
			unmountedAny = true
		}
	}

	p.commitVirtualScrollExtentsAndConfig(vc, proj)
	scrollChanged := p.commitVirtualScrollMetrics(vsNode, scNode, proj)
	p.queueVirtualDiagChanges(vsNode, vc, proj.nextDiagSig)
	nextPinTarget := -1
	if proj.val.blockingErr == nil && !proj.placed.hostHidden {
		nextPinTarget = plan.win.nextPinnedTarget
	}
	topoChanged := p.applyVirtualScrollWindowSnapshot(
		st,
		vsNode,
		vc,
		scNode,
		nil,
		0,
		0,
		-1,
		nextPinTarget,
		proj.placed,
		true,
		scrollChanged,
	)
	vsNode.dirty &^= dirtyPostLayout
	if unmountedAny || topoChanged {
		markHandleOwnershipChanged(st)
		st.markNeedLiveRefCommit()
		st.markNeedLiveScrollCtrlCommit()
	}
	if topoChanged || unmountedAny {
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
	return topoChanged || unmountedAny || scrollChanged
}

func (p *framePipeline) commitVirtualScrollStep1(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	plan *virtualContainerPlan,
	localSt *phase1State,
	nextRows []virtualRowEntry,
	pendingOnError []pendingBoundaryError,
	contentChanged bool,
) bool {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	scNode := plan.sc
	proj := &plan.proj

	truncateFreeRowSubs(vc, plan.poolPopped)

	for i := range plan.items {
		item := &plan.items[i]
		if item.newSub != nil {
			item.newSub.commitRecord()
			p.stageVirtualRowAnim(item.newSub, item.stillMoving, item.delayWakeAt)
		}
		if item.oldSub != nil && item.oldSub != item.newSub && item.oldSub != nextRows[i].rowSub {
			p.recycleVirtualRowSub(vc, item.oldSub)
		}
	}

	for i := range plan.leavingRows {
		p.recycleVirtualRowSub(vc, plan.leavingRows[i].rowSub)
		if n := t.arena.resolve(plan.leavingRows[i].nodeID); n != nil && n.flags&flagDead == 0 {
			localSt.detachedRoots = append(localSt.detachedRoots, n)
		}
	}
	unmountedAny := p.finalizeVirtualStep1LocalState(st, s, vsNode, localSt)

	if len(pendingOnError) > 0 {
		for _, cb := range pendingOnError {
			p.postLayoutScratch.pendingOnErrors = append(p.postLayoutScratch.pendingOnErrors, pendingPostLayoutOnError{
				nodeID: vsNode.id,
				cb:     cb,
			})
		}
	}

	p.commitVirtualScrollExtentsAndConfig(vc, proj)
	scrollChanged := p.commitVirtualScrollMetrics(vsNode, scNode, proj)
	p.queueVirtualDiagChanges(vsNode, vc, proj.nextDiagSig)

	nextWinStart, nextWinEnd := 0, 0
	if plan.win.hasWindow {
		nextWinStart = plan.win.winStart
		nextWinEnd = plan.win.winEnd
	}
	topoChanged := p.applyVirtualScrollWindowSnapshot(
		st,
		vsNode,
		vc,
		scNode,
		nextRows,
		nextWinStart,
		nextWinEnd,
		plan.pinnedFocusIdx,
		plan.win.nextPinnedTarget,
		proj.placed,
		true,
		contentChanged || scrollChanged,
	)

	if s != nil {
		// Conflict arbitration runs uniformly at processSingleOverlay tail via
		// publishOverlayLayerFullToMaps + validateOverlayPrefixUniqueHandles.
		_ = publishLiveSubtreeToOverlayMaps(t, s, domainOverlayID, vsNode.children)
	}
	if unmountedAny || topoChanged || contentChanged {
		markHandleOwnershipChanged(st)
		st.markNeedLiveRefCommit()
		st.markNeedLiveScrollCtrlCommit()
	}
	if topoChanged || contentChanged {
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
	return topoChanged || contentChanged || scrollChanged
}

func truncateFreeRowSubs(vc *virtualScrollCold, poolPopped int) {
	if vc == nil || poolPopped <= 0 {
		return
	}
	if poolPopped > len(vc.freeRowSubs) {
		poolPopped = len(vc.freeRowSubs)
	}
	rem := len(vc.freeRowSubs) - poolPopped
	clear(vc.freeRowSubs[rem:])
	vc.freeRowSubs = vc.freeRowSubs[:rem]
}

func (p *framePipeline) finalizeVirtualStep1LocalState(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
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
		purgeDeadOrUnmountedFromOverlayMaps(t, s, localSt.pendingUnmount)
	}
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	for _, gk := range localSt.emittedTombstones {
		if !prefixHasOtherGlobalKeyOwner(t, s, vsNode, gk, nil) {
			p.recordOverlayTombstone(gk, s, st)
		}
	}
	return unmounted
}

// --- Step 2: Standard Style / Layout / Place on Committed Rows (Zero outerSt) ---

func (p *framePipeline) runVirtualScrollStep2(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	ctx *virtualStep2Context,
	items []virtualRowPlanItem,
) bool {
	t := p.tree
	vsNode := ctx.vsNode
	vc := ctx.vc

	prevScale := p.layoutScale
	p.layoutScale = ctx.scale
	defer func() {
		p.layoutScale = prevScale
	}()

	step2Changed := false
	placedAny := false
	for i := range vc.mountedRows {
		rowEntry := &vc.mountedRows[i]
		rowNode := t.arena.resolve(rowEntry.nodeID)
		if rowNode == nil || rowNode.flags&flagDead != 0 {
			continue
		}
		item := &items[i]
		rowChanged, rowPlaced, uncatchable, escapedErr := p.styleLayoutPlaceRowWithRecoveryStep2(st, s, ctx, item, rowNode, rowEntry)
		if uncatchable != nil {
			p.teardownCommittedContainer(st, s, pass, vsNode, vc, ctx.sc, uncatchable)
			return false
		}
		if escapedErr != nil {
			p.teardownCommittedContainer(st, s, pass, vsNode, vc, ctx.sc, escapedErr)
			return false
		}
		if rowChanged {
			step2Changed = true
		}
		if rowPlaced {
			placedAny = true
		}
	}

	for i := range vc.mountedRows {
		if rowNode := t.arena.resolve(vc.mountedRows[i].nodeID); rowNode != nil && rowNode.flags&flagDead == 0 {
			clearOverlaySubtreeLayoutDirty(rowNode)
		}
	}
	vsNode.dirty &^= dirtyPostLayout
	if step2Changed || placedAny {
		if st != nil {
			st.hadPostLayoutReconcile = true
			if pass.domainOverlayID == 0 {
				st.mainPostLayoutChanged = true
			}
		}
		p.tree.markDirty(vsNode, dirtySummary|dirtyPaint)
		p.render.visualStale = true
	}
	return step2Changed || placedAny
}

func (p *framePipeline) styleLayoutPlaceRowWithRecoveryStep2(
	st *presentRestartState,
	s *overlayScratch,
	ctx *virtualStep2Context,
	item *virtualRowPlanItem,
	rowNode *RenderNode,
	dstEntry *virtualRowEntry,
) (changed bool, placed bool, uncatchable any, escapedErr error) {
	forceAfterRecovery := false
	for {
		var caught any
		var iterChanged, iterPlaced bool
		func() {
			defer func() {
				if r := recover(); r != nil {
					caught = r
				}
			}()
			iterChanged, iterPlaced = p.styleLayoutPlaceVirtualRow(st, ctx, item, rowNode, dstEntry, forceAfterRecovery)
		}()
		if caught == nil {
			return changed || iterChanged, placed || iterPlaced, nil, nil
		}
		if isUncatchablePanic(caught) {
			return false, false, caught, nil
		}
		failNode := rowNode
		if pep, ok := caught.(phaseErrorPanic); ok {
			if resolved := p.tree.arena.resolve(pep.nodeID); resolved != nil && resolved.flags&flagDead == 0 {
				failNode = resolved
			}
		}
		recovered, esc := p.recoverInRowBoundaryStep2(st, s, ctx.vsNode, rowNode, failNode, recoveredToError(caught))
		if !recovered {
			return false, false, nil, esc
		}
		markHandleOwnershipChanged(st)
		changed = true
		forceAfterRecovery = true
		dstEntry.hasLayoutBox = false
	}
}

func (p *framePipeline) recoverInRowBoundaryStep2(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
	rowNode *RenderNode,
	startNode *RenderNode,
	err error,
) (recovered bool, escapedErr error) {
	curNode := startNode
	curErr := err
	appTheme := p.tree.app.Theme()
	dir := p.tree.effectiveLayoutDir()
	for {
		bn, routedErr := p.findEnclosingBoundaryWithin(curNode, rowNode, vsNode, curErr)
		if bn == nil {
			return false, routedErr
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return false, p.collectFailedAncestors(bn.parentPtr, vsNode, routedErr)
		}
		p.frameRecoveryRounds++
		fbErr := p.recoverBoundaryTxWithPrefix(bn, routedErr, appTheme, dir, seedMainDomainLive, s, st, nil, vsNode, true)
		if fbErr == nil {
			return true, nil
		}
		curNode = bn.parentPtr
		curErr = fbErr
	}
}

func isNodeAnchoredInVirtualRow(n, rowRoot, vsNode *RenderNode) bool {
	if n == nil || rowRoot == nil || vsNode == nil || rowRoot.parentPtr != vsNode {
		return false
	}
	for cur := n; cur != nil && cur != vsNode; cur = cur.parentPtr {
		if cur == rowRoot {
			return true
		}
	}
	return false
}

func (p *framePipeline) findEnclosingBoundaryWithin(start, rowRoot, vsNode *RenderNode, err error) (*RenderNode, error) {
	if !isNodeAnchoredInVirtualRow(start, rowRoot, vsNode) {
		return nil, err
	}
	return p.findEnclosingBoundary(start, vsNode, err)
}

func (p *framePipeline) styleLayoutPlaceVirtualRow(
	st *presentRestartState,
	ctx *virtualStep2Context,
	item *virtualRowPlanItem,
	rowNode *RenderNode,
	dstEntry *virtualRowEntry,
	forceAfterRecovery bool,
) (changed bool, placed bool) {
	needStyle := forceAfterRecovery ||
		item.action != vBuildReuse ||
		ctx.inhMask != 0 ||
		rowNode.dirty&(dirtyStyle|subDirtyStyle) != 0 ||
		rowNode.inhDirtyMask() != 0
	if needStyle {
		p.resolveStyleNode(rowNode, ctx.styleCtx, ctx.inhMask, false)
		changed = true
	}

	visRoot := firstVisualRowNode(rowNode)
	visVisible := visRoot != nil && visRoot.flags&flagStyleHidden == 0
	layoutBoxStale := visVisible &&
		(visRoot.layoutID == invalidLayoutID ||
			!dstEntry.hasLayoutBox ||
			dstEntry.lastLayoutW != item.rowW ||
			dstEntry.lastLayoutH != item.rowH ||
			dstEntry.lastPlacedX != item.rowX ||
			dstEntry.lastPlacedY != item.rowY ||
			p.tree.layout.HasPendingInSubtree(visRoot.layoutID))
	needLayout := forceAfterRecovery ||
		item.action != vBuildReuse ||
		needStyle ||
		ctx.placedChanged ||
		ctx.originChanged ||
		rowNode.dirty&(dirtyLayout|subDirtyLayout) != 0 ||
		layoutBoxStale

	rowLID := invalidLayoutID
	if visVisible {
		rowLID = visRoot.layoutID
	}
	if needLayout {
		rowLID = p.syncLayoutTreeWithTightBox(rowNode, item.rowW, item.rowH)
		if rowLID != invalidLayoutID {
			avail := layout.Size[layout.AvailableSpace]{
				Width:  layout.Definite(item.rowW),
				Height: layout.Definite(item.rowH),
			}
			opts := layout.Options{
				RoundingScale:  ctx.scale,
				RoundingOrigin: layout.Point[float32]{X: item.rowX, Y: item.rowY},
			}
			if err := p.tree.layout.Compute(rowLID, avail, opts); err != nil {
				panic(err)
			}
		}
		p.placeNode(rowNode, item.rowX, item.rowY, ctx.scale, false)
		st.recordPostLayoutPlaced(rowNode.id)
		placed = true
		changed = true
	}

	writeVirtualRowLayoutBox(dstEntry, visVisible, rowLID, needLayout, item)
	return changed, placed
}

func writeVirtualRowLayoutBox(
	dst *virtualRowEntry,
	visVisible bool,
	rowLID layout.NodeID,
	updated bool,
	item *virtualRowPlanItem,
) {
	if dst == nil {
		return
	}
	if !visVisible || rowLID == invalidLayoutID {
		dst.hasLayoutBox = false
		dst.lastLayoutW = 0
		dst.lastLayoutH = 0
		dst.lastPlacedX = 0
		dst.lastPlacedY = 0
		return
	}
	if updated {
		dst.hasLayoutBox = true
		dst.lastLayoutW = item.rowW
		dst.lastLayoutH = item.rowH
		dst.lastPlacedX = item.rowX
		dst.lastPlacedY = item.rowY
	}
}

func firstVisualRowNode(n *RenderNode) *RenderNode {
	if n.skipMainLayer() {
		return nil
	}
	if !n.isTransparentHost() {
		return n
	}
	for _, ch := range n.children {
		if vis := firstVisualRowNode(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func virtualScrollInheritedCtx(vc *virtualScrollCold, t *treeStore) inheritedStyleCtx {
	if vc != nil && vc.hasInheritedCtx {
		return vc.inheritedCtx
	}
	return baseInheritedStyleCtx(t.app.Theme(), t.effectiveLayoutDir())
}

// --- Separated Failure Teardown Primitives (Step 1 Uncommitted vs Step 2 Committed) ---

func (p *framePipeline) recycleVirtualRowSub(vc *virtualScrollCold, sub *nodeSubscriber) {
	if sub == nil {
		return
	}
	sub.clearDeps()
	sub.state = computedDirty
	p.stageVirtualRowAnim(sub, false, time.Time{})
	if vc != nil && len(vc.freeRowSubs) < maxVirtualRowSubPool {
		vc.freeRowSubs = append(vc.freeRowSubs, sub)
	}
}

func (p *framePipeline) recycleSubUnique(vc *virtualScrollCold, seen map[*nodeSubscriber]struct{}, sub *nodeSubscriber, abort bool) {
	if sub == nil {
		return
	}
	if _, dup := seen[sub]; dup {
		return
	}
	seen[sub] = struct{}{}
	if abort {
		sub.abortRecord()
	}
	p.recycleVirtualRowSub(vc, sub)
}

func isLiveNonOwnerNode(n, owner *RenderNode) bool {
	return n != nil && n != owner && n.flags&flagDead == 0
}

func isLiveDirectChildOf(ch, parent *RenderNode) bool {
	return ch != nil && ch.flags&flagDead == 0 && ch.parentPtr == parent
}

func isOwnedOrDetachedFromHost(n, owner *RenderNode) bool {
	if !isLiveNonOwnerNode(n, owner) {
		return false
	}
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur == owner {
			return true
		}
	}
	// Detached node (root chain ends at nil without hitting another live ancestor).
	return n.parentPtr == nil
}

// collectActuallyUnmountedOwned computes the unique post-order set of live nodes
// still physically owned by owner (or uncommitted detached roots) across candidate lists.
func collectActuallyUnmountedOwned(owner *RenderNode, groups ...[]*RenderNode) []*RenderNode {
	visited := make(map[NodeID]struct{}, 8)
	var out []*RenderNode
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if !isLiveNonOwnerNode(n, owner) {
			return
		}
		if _, seen := visited[n.id]; seen {
			return
		}
		visited[n.id] = struct{}{}
		for _, ch := range slices.Backward(n.children) {
			if isLiveDirectChildOf(ch, n) {
				walk(ch)
			}
		}
		out = append(out, n)
	}
	for _, grp := range groups {
		for _, cand := range slices.Backward(grp) {
			if isOwnedOrDetachedFromHost(cand, owner) {
				walk(cand)
			}
		}
	}
	return out
}

// collectDirectOwnedNodes collects unique live nodes directly listed in groups
// that are still owned by (or uncommitted detached from) owner, WITHOUT
// descending into n.children. Used by Step 1 escape teardown to compute the
// exact this-frame materialized tombstone set from builtRoots + localSt.claimedOrder.
func collectDirectOwnedNodes(owner *RenderNode, groups ...[]*RenderNode) []*RenderNode {
	visited := make(map[NodeID]struct{}, 8)
	var out []*RenderNode
	for _, grp := range groups {
		for _, cand := range slices.Backward(grp) {
			if !isLiveNonOwnerNode(cand, owner) {
				continue
			}
			if _, seen := visited[cand.id]; seen {
				continue
			}
			if !isOwnedOrDetachedFromHost(cand, owner) {
				continue
			}
			visited[cand.id] = struct{}{}
			out = append(out, cand)
		}
	}
	return out
}

// collectShellOwnedNodes collects unique live non-deferred shell nodes under
// roots owned by owner, including each deferred host node itself (VirtualScroll /
// Overlay) and stopping immediately without descending into deferred children.
// Used by Step 2 escape teardown so committed-row tombstones match D4720 Cold semantics.
func collectShellOwnedNodes(owner *RenderNode, roots []*RenderNode) []*RenderNode {
	visited := make(map[NodeID]struct{}, 8)
	var out []*RenderNode
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if _, seen := visited[n.id]; seen {
			return
		}
		visited[n.id] = struct{}{}
		if !n.isDeferredReconcileHost() {
			for _, ch := range slices.Backward(n.children) {
				if isLiveDirectChildOf(ch, n) {
					walk(ch)
				}
			}
		}
		out = append(out, n)
	}
	for _, r := range slices.Backward(roots) {
		if isOwnedOrDetachedFromHost(r, owner) {
			walk(r)
		}
	}
	return out
}

func collectMountedRowRoots(t *treeStore, rows []virtualRowEntry) []*RenderNode {
	if len(rows) == 0 {
		return nil
	}
	out := make([]*RenderNode, 0, len(rows))
	for i := range rows {
		if n := t.arena.resolve(rows[i].nodeID); n != nil && n.flags&flagDead == 0 {
			out = append(out, n)
		}
	}
	return out
}

func collectPurgedFaultMetaFromNodes(nodes []*RenderNode, vsNode *RenderNode, localSt *phase1State) *purgedFaultMeta {
	if vsNode == nil || enclosingOverlay(vsNode) == nil {
		return nil
	}
	var meta purgedFaultMeta
	for _, n := range nodes {
		if n == nil || n == vsNode || n.flags&flagDead != 0 {
			continue
		}
		meta.nodeIDs = append(meta.nodeIDs, n.id)
		if r := nodeRef(n); r != nil {
			meta.refs = append(meta.refs, r)
		}
		if n.isOverlayHost() {
			meta.deadOverlayIDs = appendUniqueNodeID(meta.deadOverlayIDs, n.id)
		}
	}
	if localSt != nil {
		mergePurgedHostMapsIntoMeta(localSt.purgedRefHosts, localSt.purgedNodeHosts, &meta)
	}
	return &meta
}

func (p *framePipeline) prunePinnedRowsForUnmounted(actuallyUnmounted []*RenderNode) {
	t := p.tree
	if t == nil || len(t.pinnedRowIDs) == 0 {
		return
	}
	unmountedSet := make(map[NodeID]struct{}, len(actuallyUnmounted))
	for _, u := range actuallyUnmounted {
		if u != nil && u.id.Valid() {
			unmountedSet[u.id] = struct{}{}
		}
	}
	kept := t.pinnedRowIDs[:0]
	for _, id := range t.pinnedRowIDs {
		if _, removed := unmountedSet[id]; removed {
			continue
		}
		if n := t.arena.resolve(id); n == nil || n.flags&flagDead != 0 {
			continue
		}
		kept = append(kept, id)
	}
	clear(t.pinnedRowIDs[len(kept):])
	t.pinnedRowIDs = kept
}

func nonDeferredShellHasOtherGK(n *RenderNode, gk GlobalKey, exclude map[NodeID]struct{}) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	if _, excluded := exclude[n.id]; !excluded && n.globalKey() == gk {
		return true
	}
	if n.isDeferredReconcileHost() {
		return false
	}
	for _, ch := range n.children {
		if nonDeferredShellHasOtherGK(ch, gk, exclude) {
			return true
		}
	}
	return false
}

// domainVSPrefixHasOtherGK checks whether a GlobalKey is owned by any live node
// (excluding unmountedSet) inside VirtualScroll containers strictly preceding
// stopVS in single-container DFS order within the same domain.
func domainVSPrefixHasOtherGK(n, stopVS *RenderNode, gk GlobalKey, exclude map[NodeID]struct{}) (found bool, stopped bool) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false, false
	}
	if stopVS != nil && n == stopVS {
		return false, true
	}
	if n.kind == kindVirtualScroll {
		for _, ch := range n.children {
			if nonDeferredShellHasOtherGK(ch, gk, exclude) {
				return true, true
			}
		}
		for _, ch := range n.children {
			if f, s := domainVSPrefixHasOtherGK(ch, stopVS, gk, exclude); s {
				return f, true
			}
		}
		return false, false
	}
	for _, ch := range n.children {
		if f, s := domainVSPrefixHasOtherGK(ch, stopVS, gk, exclude); s {
			return f, true
		}
	}
	return false, false
}

func overlayLayerFullHasOtherGK(ovNode *RenderNode, gk GlobalKey, exclude map[NodeID]struct{}) bool {
	children := overlayContentChildren(ovNode)
	for _, ch := range children {
		if nonDeferredShellHasOtherGK(ch, gk, exclude) {
			return true
		}
	}
	for _, ch := range children {
		if found, _ := domainVSPrefixHasOtherGK(ch, nil, gk, exclude); found {
			return true
		}
	}
	return false
}

// prefixHasOtherGlobalKeyOwner restricts other-owner lookup to the exact same
// domain-parameterized Cold materialization prefix as seedDomainPrefixMaps
// (never using s.frameGKs single-slot shortcuts and never peeking at later
// sibling VirtualScroll containers or unprocessed overlays).
func prefixHasOtherGlobalKeyOwner(t *treeStore, s *overlayScratch, vsNode *RenderNode, gk GlobalKey, exclude map[NodeID]struct{}) bool {
	if t == nil {
		return false
	}
	root := t.rootNode()
	if nonDeferredShellHasOtherGK(root, gk, exclude) {
		return true
	}
	if s == nil {
		found, _ := domainVSPrefixHasOtherGK(root, vsNode, gk, exclude)
		return found
	}
	if found, _ := domainVSPrefixHasOtherGK(root, nil, gk, exclude); found {
		return true
	}
	curOv := enclosingOverlay(vsNode)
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
		ovNode := t.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if overlayLayerFullHasOtherGK(ovNode, gk, exclude) {
			return true
		}
	}
	if curOv == nil || curOv.flags&flagDead != 0 {
		return false
	}
	if _, ready := s.placedReady[curOv.id]; ready {
		return overlayLayerFullHasOtherGK(curOv, gk, exclude)
	}
	children := overlayContentChildren(curOv)
	for _, ch := range children {
		if nonDeferredShellHasOtherGK(ch, gk, exclude) {
			return true
		}
	}
	for _, ch := range children {
		if f, stop := domainVSPrefixHasOtherGK(ch, vsNode, gk, exclude); stop {
			return f
		}
	}
	return false
}

func (p *framePipeline) consumeActuallyUnmountedForTeardown(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
	actuallyUnmounted []*RenderNode,
	tombstoneNodes []*RenderNode,
	localSt *phase1State,
	uncatchable bool,
) *purgedFaultMeta {
	unmountedSet := make(map[NodeID]struct{}, len(actuallyUnmounted))
	for _, u := range actuallyUnmounted {
		if u != nil && u.id.Valid() {
			unmountedSet[u.id] = struct{}{}
		}
	}
	var extraPurged *purgedFaultMeta
	if !uncatchable {
		extraPurged = collectPurgedFaultMetaFromNodes(actuallyUnmounted, vsNode, localSt)
		for _, u := range tombstoneNodes {
			if gk := u.globalKey(); gk.Valid() && !prefixHasOtherGlobalKeyOwner(p.tree, s, vsNode, gk, unmountedSet) {
				p.recordOverlayTombstone(gk, s, st)
			}
		}
		if localSt != nil {
			for _, gk := range localSt.emittedTombstones {
				if !prefixHasOtherGlobalKeyOwner(p.tree, s, vsNode, gk, unmountedSet) {
					p.recordOverlayTombstone(gk, s, st)
				}
			}
		}
	}
	for _, u := range actuallyUnmounted {
		if u.isOverlayHost() {
			st.purgeBuiltOverlay(u.id)
		}
	}
	purgeDeadOrUnmountedFromOverlayMaps(p.tree, s, actuallyUnmounted)
	p.prunePinnedRowsForUnmounted(actuallyUnmounted)
	p.stageUnmountNodes(actuallyUnmounted)
	return extraPurged
}

func (p *framePipeline) revertPendingDiagForNode(vsNode *RenderNode, vc *virtualScrollCold) {
	if vsNode == nil || !vsNode.id.Valid() {
		return
	}
	sc := &p.postLayoutScratch
	keptUndo := sc.pendingDiagSigUndo[:0]
	for _, e := range sc.pendingDiagSigUndo {
		if e.nodeID == vsNode.id {
			if vc != nil {
				vc.diagSig = e.prev
			}
			continue
		}
		keptUndo = append(keptUndo, e)
	}
	clear(sc.pendingDiagSigUndo[len(keptUndo):])
	sc.pendingDiagSigUndo = keptUndo

	keptErrs := sc.pendingDiagErrors[:0]
	for _, d := range sc.pendingDiagErrors {
		if d.nodeID == vsNode.id {
			continue
		}
		keptErrs = append(keptErrs, d)
	}
	clear(sc.pendingDiagErrors[len(keptErrs):])
	sc.pendingDiagErrors = keptErrs
}

// resetFailedVirtualScrollContainer is the standalone failure reset primitive
// shared by Step 1 and Step 2 escape teardowns.
func (p *framePipeline) resetFailedVirtualScrollContainer(
	st *presentRestartState,
	vsNode *RenderNode,
	vc *virtualScrollCold,
	sc *scrollCold,
	proj *virtualProjectedMetrics,
) {
	if proj != nil {
		proj.releaseOwnedExtents()
	}
	p.revertPendingDiagForNode(vsNode, vc)
	p.undoScrollOffsetAndPinForNode(st, vsNode.id)
	if vc != nil {
		vc.pinnedTargetIdx = -1
		p.applyVirtualScrollWindowSnapshot(
			st,
			vsNode,
			vc,
			sc,
			nil,
			0,
			0,
			-1,
			-1,
			virtualScrollPlacedSnapshot{},
			false,
			true,
		)
	} else if vsNode != nil {
		clear(vsNode.children)
		vsNode.children = vsNode.children[:0]
	}
	if vsNode != nil {
		p.tree.markDirty(vsNode, dirtyPostLayout)
	}
}

func (p *framePipeline) finalizeContainerEscapeRecovery(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	extraPurged *purgedFaultMeta,
	caught any,
	uncatchable bool,
) {
	markHandleOwnershipChanged(st)
	st.markNeedLiveRefCommit()
	st.markNeedLiveScrollCtrlCommit()
	if uncatchable {
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		panic(caught)
	}
	var start *RenderNode
	if vsNode != nil {
		start = vsNode.parentPtr
	}
	p.recoverBoundaryCascadeTxWithHook(
		start,
		recoveredToError(caught),
		p.tree.app.Theme(),
		p.tree.effectiveLayoutDir(),
		seedMainDomainLive,
		s,
		st,
		extraPurged,
		vsNode,
		nil,
	)
	pass.needMainRestart = true
}

// teardownUncommittedStep1 rolls back an uncommitted Step 1 container failure:
// truncates vc.freeRowSubs by plan.poolPopped, deduplicates oldSub/newSub recycling,
// computes the unique actuallyUnmounted set (plus claimedThisFrame for tombstones),
// resets container state, and hands escape recovery to seedMainDomainLive cascade.
func (p *framePipeline) teardownUncommittedStep1(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	plan *virtualContainerPlan,
	localSt *phase1State,
	nextRows []virtualRowEntry,
	pendingOnError []pendingBoundaryError,
	caught any,
) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	uncatchable := isUncatchablePanic(caught)

	if len(pendingOnError) > 0 {
		clear(pendingOnError)
	}
	truncateFreeRowSubs(vc, plan.poolPopped)
	seenSubs := make(map[*nodeSubscriber]struct{}, len(plan.items)+len(vc.mountedRows))
	for i := range plan.items {
		p.recycleSubUnique(vc, seenSubs, plan.items[i].newSub, true)
		plan.items[i].newSub = nil
		p.recycleSubUnique(vc, seenSubs, plan.items[i].oldSub, false)
	}
	if vc != nil {
		for i := range vc.mountedRows {
			p.recycleSubUnique(vc, seenSubs, vc.mountedRows[i].rowSub, false)
		}
	}

	var oldRoots []*RenderNode
	if vc != nil {
		oldRoots = collectMountedRowRoots(t, vc.mountedRows)
	}
	builtRoots := collectMountedRowRoots(t, nextRows)
	var claimed, detached, pending []*RenderNode
	if localSt != nil {
		if len(localSt.pendingMount) > 0 {
			clear(localSt.pendingMount)
			localSt.pendingMount = localSt.pendingMount[:0]
		}
		claimed = localSt.claimedOrder
		detached = localSt.detachedRoots
		pending = localSt.pendingUnmount
	}
	actuallyUnmounted := collectActuallyUnmountedOwned(vsNode, oldRoots, builtRoots, claimed, detached, pending)
	claimedThisFrame := collectDirectOwnedNodes(vsNode, builtRoots, claimed)
	extraPurged := p.consumeActuallyUnmountedForTeardown(st, s, vsNode, actuallyUnmounted, claimedThisFrame, localSt, uncatchable)
	p.resetFailedVirtualScrollContainer(st, vsNode, vc, plan.sc, &plan.proj)
	p.finalizeContainerEscapeRecovery(st, s, pass, vsNode, extraPurged, caught, uncatchable)
}

// teardownCommittedContainer tears down a Step 2 committed container failure:
// recycles ONLY active subscribers from committed vc.mountedRows (never reading
// plan.poolPopped/oldSub/newSub), computes the unique actuallyUnmounted set,
// computes committed-shell tombstones (stopping at deferred hosts per D4720),
// resets container state, and hands escape recovery to seedMainDomainLive cascade.
func (p *framePipeline) teardownCommittedContainer(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	vsNode *RenderNode,
	vc *virtualScrollCold,
	sc *scrollCold,
	caught any,
) {
	t := p.tree
	uncatchable := isUncatchablePanic(caught)

	if vc != nil {
		seenSubs := make(map[*nodeSubscriber]struct{}, len(vc.mountedRows))
		for i := range vc.mountedRows {
			p.recycleSubUnique(vc, seenSubs, vc.mountedRows[i].rowSub, false)
		}
	}
	var mountedRoots []*RenderNode
	if vc != nil {
		mountedRoots = collectMountedRowRoots(t, vc.mountedRows)
	}
	actuallyUnmounted := collectActuallyUnmountedOwned(vsNode, mountedRoots, vsNode.children)
	tombstoneNodes := collectShellOwnedNodes(vsNode, mountedRoots)
	extraPurged := p.consumeActuallyUnmountedForTeardown(st, s, vsNode, actuallyUnmounted, tombstoneNodes, nil, uncatchable)
	p.resetFailedVirtualScrollContainer(st, vsNode, vc, sc, nil)
	p.finalizeContainerEscapeRecovery(st, s, pass, vsNode, extraPurged, caught, uncatchable)
}

// --- Authoritative Extents, Scroll Metrics, Diagnostics, and Window Snapshot Commit ---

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

func hasDiagSigUndoForNode(entries []pendingDiagSigUndoEntry, id NodeID) bool {
	for i := range entries {
		if entries[i].nodeID == id {
			return true
		}
	}
	return false
}

func (p *framePipeline) queueVirtualDiagChanges(vsNode *RenderNode, vc *virtualScrollCold, next virtualDiagSig) {
	if vc == nil {
		return
	}
	prev := vc.diagSig
	if prev == next {
		return
	}
	vc.diagSig = next
	if p.verifyOnly {
		return
	}
	var emitterID NodeID
	if vsNode != nil {
		emitterID = vsNode.id
	}
	sc := &p.postLayoutScratch
	if emitterID.Valid() && !hasDiagSigUndoForNode(sc.pendingDiagSigUndo, emitterID) {
		sc.pendingDiagSigUndo = append(sc.pendingDiagSigUndo, pendingDiagSigUndoEntry{
			nodeID: emitterID,
			prev:   prev,
		})
	}
	q := &sc.pendingDiagErrors
	if next.invalidCount && !prev.invalidCount {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollInvalidItemCount})
	}
	if next.variableItemCountExceeded && !prev.variableItemCountExceeded {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollVariableItemCountExceeded})
	}
	if next.invalidExtent && !prev.invalidExtent {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollInvalidExtentMode})
	}
	if next.nilBuildItem && !prev.nilBuildItem {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollNilBuildItem})
	}
	if next.invalidAxis && !prev.invalidAxis {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollInvalidAxis})
	}
	if next.rowBudgetExceeded && !prev.rowBudgetExceeded {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollRowBudgetExceeded})
	}
	if next.duplicateItemKey && !prev.duplicateItemKey {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollDuplicateItemKey})
	}
	if next.nestBudgetExceeded && !prev.nestBudgetExceeded {
		*q = append(*q, pendingPostLayoutDiag{nodeID: emitterID, err: errVirtualScrollNestBudgetExceeded})
	}
}

func (p *framePipeline) flushSurvivingPostLayoutDiagnostics() {
	sc := &p.postLayoutScratch
	q := sc.pendingDiagErrors
	// Snapshot and clear BOTH queues BEFORE invoking App.OnError callbacks so a panic
	// inside App.OnError never triggers abnormal diagSig rollback.
	sc.pendingDiagSigUndo = shrinkOrClearSlice(sc.pendingDiagSigUndo)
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
	sc.pendingDiagErrors = shrinkOrClearSlice(q)
	for i := range batch {
		d := batch[i]
		if d.nodeID.Valid() {
			n := p.tree.arena.resolve(d.nodeID)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
		}
		p.reportOverlayError(d.err)
	}
}

func (p *framePipeline) flushSurvivingPostLayoutOnErrors() {
	sc := &p.postLayoutScratch
	if len(sc.pendingOnErrors) == 0 {
		return
	}
	for i := range sc.pendingOnErrors {
		e := sc.pendingOnErrors[i]
		if e.nodeID.Valid() {
			n := p.tree.arena.resolve(e.nodeID)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
		}
		p.lifecycle.pendingOnError = append(p.lifecycle.pendingOnError, e.cb)
	}
	sc.pendingOnErrors = shrinkOrClearSlice(sc.pendingOnErrors)
}

func (p *framePipeline) revertPendingPostLayoutDiagnostics() {
	sc := &p.postLayoutScratch
	for i := range sc.pendingDiagSigUndo {
		e := sc.pendingDiagSigUndo[i]
		n := p.tree.arena.resolve(e.nodeID)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if vc := n.virtualCold(); vc != nil {
			vc.diagSig = e.prev
		}
		p.tree.markDirty(n, dirtyPostLayout)
	}
	sc.pendingDiagSigUndo = shrinkOrClearSlice(sc.pendingDiagSigUndo)
	sc.pendingDiagErrors = shrinkOrClearSlice(sc.pendingDiagErrors)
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
