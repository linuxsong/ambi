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

func (p *framePipeline) runSingleContainerPhaseB(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	dm domainHandleMaps,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
) (isRetry bool, caught any) {
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	tx.started = true
	if plan.emptyOrInvalid {
		return false, nil
	}
	domainBaseCx := p.buildPostLayoutBaseCx()
	p.runVirtualScrollStage2Container(st, s, pass, dm, domainBaseCx, plan, tx)
	return p.containerCheckOnlyNeedsRetry(plan), nil
}

func (p *framePipeline) runVirtualScrollStage2Container(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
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
	if st != nil {
		localSt.priorRecoveredFaultBoundaries = st.recoveredFaultBoundaries
	}
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = func(fn func(error), err error) {
			if fn != nil {
				tx.pendingOnError = append(tx.pendingOnError, pendingBoundaryError{fn: fn, err: err})
			}
		}
	}
	localSt.seenGlobalKeys = dm.frameGKs
	localSt.seenRefs = dm.frameRefs
	localSt.seenOverflowStates = dm.frameOverflow
	localSt.seenTextStates = dm.frameText
	localSt.seenScrollControllers = dm.frameScroll
	localSt.gkUndo = &sc.handleUndo
	var incAuditVal vsIncrementalAuditCtx
	if !pass.requireFullHandleAudit {
		incAuditVal = vsIncrementalAuditCtx{
			pipeline:        p,
			host:            vsNode,
			scopeRoot:       pass.scopeRoot,
			domainOverlayID: pass.domainOverlayID,
		}
		localSt.vsIncAudit = &incAuditVal
	}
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
		var prevEntry *virtualRowEntry
		if item.oldPos >= 0 && item.oldPos < len(vc.mountedRows) {
			prevEntry = &vc.mountedRows[item.oldPos]
		}
		var rowNode *RenderNode
		var activeSub *nodeSubscriber
		if item.action == vBuildReuse {
			p.auditReuseVirtualRowInTx(st, s, vsNode, item.oldNode, tx)
			rowNode, activeSub = item.oldNode, item.oldSub
		} else {
			rowNode, activeSub = p.reconcileVirtualRowInTx(localSt, vsNode, &reconcileCx, parentPath, item, tx)
		}
		var readOff bool
		var builtOff Point
		if item.action == vBuildRebuild || item.action == vBuildNew {
			readOff = item.readScrollOffset
			if readOff {
				builtOff = plan.proj.projOffset
			}
		} else if prevEntry != nil {
			readOff = prevEntry.readScrollOffset
			builtOff = prevEntry.builtScrollOffset
		}
		tx.nextRows = append(tx.nextRows, virtualRowEntry{
			index:             item.index,
			rowKind:           item.rowKind,
			readScrollOffset:  readOff,
			rowKey:            item.rowKey,
			nodeID:            rowNode.id,
			rowSub:            activeSub,
			builtScrollOffset: builtOff,
		})
		dstEntry := &tx.nextRows[len(tx.nextRows)-1]
		p.runStyleLayoutPlaceRowWithRecoveryInTx(st, s, vsNode, vc, &plan.proj, item, rowNode, prevEntry, dstEntry, styleCtx, inhMask, tx)
	}
}

// --- In-Tx vBuildReuse Audit & Shared In-Row ErrorBoundary Recovery ---

func validateVirtualRowRootInTx(localSt *phase1State, vsNode, rowNode *RenderNode) {
	if rowNode == nil || rowNode.flags&flagDead != 0 {
		panic(errDuplicateGlobalKey)
	}
	// Type A at row root: stolen rowNode escapes C directly.
	if _, claimed := localSt.activeNodes[rowNode.id]; claimed || rowNode.parentPtr != vsNode {
		panic(errDuplicateGlobalKey)
	}
}

func (p *framePipeline) auditReuseVirtualRowInTx(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
	rowNode *RenderNode,
	tx *virtualContainerTx,
) {
	validateVirtualRowRootInTx(tx.localSt, vsNode, rowNode)
	p.auditReuseNodeInTx(st, s, rowNode, tx)
}

func (p *framePipeline) auditReuseNodeInTx(
	st *presentRestartState,
	s *overlayScratch,
	n *RenderNode,
	tx *virtualContainerTx,
) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	// Type B: check and record n's own 5 handles OUTSIDE n's ErrorBoundary scope
	// (strictly exclusive n.parentPtr, matching core/reconcile.go:497,2195 and Cold Oracle).
	tx.localSt.claimExistingNode(n)
	if n.isDeferredReconcileHost() {
		return
	}
	if n.kind == kindErrorBoundary {
		p.auditReuseBoundaryChildrenInTx(st, s, n, tx)
		return
	}
	p.auditReuseChildrenInTx(st, s, n, tx)
}

func (p *framePipeline) auditReuseChildrenInTx(
	st *presentRestartState,
	s *overlayScratch,
	n *RenderNode,
	tx *virtualContainerTx,
) {
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 {
			continue
		}
		// Type A: stolen child fails inside old parent n (inclusive of n if n is an ErrorBoundary).
		if ch.parentPtr != n {
			panic(errDuplicateGlobalKey)
		}
		p.auditReuseNodeInTx(st, s, ch, tx)
	}
}

func (p *framePipeline) auditReuseBoundaryChildrenInTx(
	st *presentRestartState,
	s *overlayScratch,
	bn *RenderNode,
	tx *virtualContainerTx,
) {
	var caught any
	func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		p.auditReuseChildrenInTx(st, s, bn, tx)
	}()
	if caught == nil {
		return
	}
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	err := recoveredToError(caught)
	b := bn.boundaryCold()
	if b == nil {
		panic(err)
	}
	if b.failed {
		panic(wrapBoundaryDoubleError(b.err, err))
	}
	if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
		panic(err)
	}
	p.frameRecoveryRounds++
	tx.localSt.cascadeDepth = p.frameRecoveryRounds
	capCtx := faultModalCaptureCtx{
		scratch:        s,
		failingPrivate: s != nil && overlaySubtreeHasPrivate(bn),
	}
	if fbErr := p.recoverSingleRowBoundaryInTx(st, bn, err, tx, capCtx); fbErr != nil {
		panic(fbErr)
	}
	tx.contentChanged = true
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

func (p *framePipeline) recoverInRowBoundaryCascadeInTx(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
	rowNode *RenderNode,
	startNode *RenderNode,
	err error,
	tx *virtualContainerTx,
	capPrivate bool,
) (recovered bool, escapedErr error) {
	curNode := startNode
	curErr := err
	curCapPrivate := capPrivate
	for {
		bn, routedErr := p.findEnclosingBoundaryWithin(curNode, rowNode, vsNode, curErr)
		if bn == nil {
			return false, routedErr
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return false, p.collectFailedAncestors(bn.parentPtr, vsNode, routedErr)
		}
		p.frameRecoveryRounds++
		tx.localSt.cascadeDepth = p.frameRecoveryRounds
		capCtx := faultModalCaptureCtx{
			scratch:        s,
			failingPrivate: curCapPrivate,
		}
		fbErr := p.recoverSingleRowBoundaryInTx(st, bn, routedErr, tx, capCtx)
		if fbErr == nil {
			tx.contentChanged = true
			return true, nil
		}
		curCapPrivate = false
		curNode = bn.parentPtr
		curErr = fbErr
	}
}

// recoverSingleRowBoundaryInTx is the shared in-transaction ErrorBoundary recovery
// primitive for in-row captures (both vBuildReuse audit and style/layout/place),
// closing all 6 invariants (frameRecoveryRounds, Fault Modal + purged hosts,
// handleUndo-backed stripping + GK Tombstone 0 + emittedTombstones, sticky
// failed/err/tx.pendingOnError, and phaseBuild-guarded reconcileBoundaryFallback).
func (p *framePipeline) recoverSingleRowBoundaryInTx(
	st *presentRestartState,
	bn *RenderNode,
	err error,
	tx *virtualContainerTx,
	capCtx faultModalCaptureCtx,
) error {
	b := bn.boundaryCold()
	if b == nil {
		return err
	}
	localSt := tx.localSt
	ownedChildren := collectDirectOwnedChildren(bn)

	mergedRecovered := localSt.effectiveRecoveredFaultBoundaries()
	hasTrack := st != nil || len(mergedRecovered) > 0
	captured := p.tree.captureFaultModalFromRootsWithRecovered(bn, ownedChildren, nil, capCtx, hasTrack, mergedRecovered)
	if captured != nil || enclosingOverlay(bn) != nil {
		survivingHostOvID := enclosingOverlayID(bn)
		var meta purgedFaultMeta
		collectDirectOwnedPurgedFaultMeta(ownedChildren, bn, &meta)
		remapPurgedHosts(meta.deadBoundaryIDs, meta.deadOverlayIDs, survivingHostOvID, bn.id, localSt.purgedRefHosts, localSt.purgedNodeHosts)
		localSt.recordPurgedHostRemap(meta.deadBoundaryIDs, meta.deadOverlayIDs, survivingHostOvID, bn.id)
		entry := purgedRefHost{hostOverlayID: survivingHostOvID, hostBoundaryID: bn.id}
		recordPurgedHostEntries(meta.refs, meta.nodeIDs, entry, &localSt.purgedRefHosts, &localSt.purgedNodeHosts)
	}
	st.purgeBuiltOverlaysInSubtree(ownedChildren)

	for _, ch := range ownedChildren {
		p.stripOwnedBoundarySubtreeInTx(localSt, ch, bn)
	}
	bn.children = nil

	b.failed = true
	b.err = err
	b.faultModal = captured
	if p.shouldTrackPhase() && b.onError != nil {
		tx.pendingOnError = append(tx.pendingOnError, pendingBoundaryError{fn: b.onError, err: err})
	}
	p.tree.markDirty(bn, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	bn.addInhDirtyMask(inhAll)
	p.tree.ids.dirty = true
	p.tree.actionsDirty = true

	var nodePath string
	if localSt.oracle != nil {
		nodePath = canonicalPathOfNode(bn)
	}
	fbCx := p.tree.buildNodeCx(bn, localSt.baseCx)
	fbCx.readTarget = nil
	var fbCaught any
	func() {
		defer func() {
			if r := recover(); r != nil {
				fbCaught = r
			}
		}()
		runFallback := func() {
			p.tree.reconcileBoundaryFallback(localSt, bn, fbCx, err, false, nodePath)
		}
		if p.shouldTrackPhase() {
			p.tree.app.withPhase(phaseBuild, runFallback)
			return
		}
		runFallback()
	}()
	if fbCaught != nil {
		if isUncatchablePanic(fbCaught) {
			panic(fbCaught)
		}
		return recoveredToError(fbCaught)
	}
	return nil
}

func collectDirectOwnedChildren(bn *RenderNode) []*RenderNode {
	if len(bn.children) == 0 {
		return nil
	}
	var owned []*RenderNode
	for _, ch := range bn.children {
		if ch != nil && ch.parentPtr == bn {
			owned = append(owned, ch)
		}
	}
	return owned
}

func (p *framePipeline) stripOwnedBoundarySubtreeInTx(localSt *phase1State, u, expectedParent *RenderNode) {
	if u == nil || u.flags&flagDead != 0 || u.parentPtr != expectedParent {
		return
	}
	if !u.isDeferredReconcileHost() {
		for i := range u.children {
			ch := u.children[i]
			if ch == nil {
				continue
			}
			if ch.parentPtr != u {
				u.children[i] = nil
				continue
			}
			p.stripOwnedBoundarySubtreeInTx(localSt, ch, u)
		}
	}
	if gk := u.globalKey(); gk.Valid() && localSt.seenGlobalKeys[gk] == u.id {
		localSt.recordGlobalKeyTombstone(gk)
	}
	if r := nodeRef(u); r != nil {
		localSt.removeSeenRefIfMatch(r, u.id)
	}
	if os := nodeOverflowState(u); os != nil {
		localSt.removeSeenOverflowStateIfMatch(os, u.id)
	}
	if ts := nodeTextFieldState(u); ts != nil {
		localSt.removeSeenTextStateIfMatch(ts, u.id)
	}
	if c := nodeScrollController(u); c != nil {
		localSt.removeSeenScrollControllerIfMatch(c, u.id)
	}
	delete(localSt.activeNodes, u.id)
	localSt.queueSubtreeDetach(u)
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
	tx.contentChanged = true
	if item.action == vBuildReconcileExisting {
		rowNode := item.oldNode
		validateVirtualRowRootInTx(localSt, vsNode, rowNode)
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

func (p *framePipeline) runStyleLayoutPlaceRowWithRecoveryInTx(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	item *virtualRowPlanItem,
	rowNode *RenderNode,
	prevEntry *virtualRowEntry,
	dstEntry *virtualRowEntry,
	styleCtx inheritedStyleCtx,
	inhMask inheritedDirtyMask,
	tx *virtualContainerTx,
) {
	curPrev := prevEntry
	for {
		var caught any
		func() {
			defer func() {
				if r := recover(); r != nil {
					caught = r
				}
			}()
			p.styleLayoutPlaceVirtualRowInTx(st, vc, proj, item, rowNode, curPrev, dstEntry, styleCtx, inhMask, tx)
		}()
		if caught == nil {
			return
		}
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		// Type C: phaseErrorPanic resolves pep.nodeID inclusive (fallback to rowNode).
		failNode := rowNode
		if pep, ok := caught.(phaseErrorPanic); ok {
			if resolved := p.tree.arena.resolve(pep.nodeID); resolved != nil && resolved.flags&flagDead == 0 {
				failNode = resolved
			}
		}
		capPrivate := s != nil && overlaySubtreeHasPrivate(failNode)
		recovered, escapedErr := p.recoverInRowBoundaryCascadeInTx(st, s, vsNode, rowNode, failNode, recoveredToError(caught), tx, capPrivate)
		if !recovered {
			panic(escapedErr)
		}
		curPrev = nil
	}
}

func (p *framePipeline) styleLayoutPlaceVirtualRowInTx(
	st *presentRestartState,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	item *virtualRowPlanItem,
	rowNode *RenderNode,
	prevEntry *virtualRowEntry,
	dstEntry *virtualRowEntry,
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
	visVisible := visRoot != nil && visRoot.flags&flagStyleHidden == 0
	placedChanged := !vc.hasPlacedWindow ||
		vc.placed.scale != proj.placed.scale ||
		vc.placed.layoutDir != proj.placed.layoutDir ||
		vc.placed.rowCross != proj.placed.rowCross
	originChanged := !vc.hasPlacedWindow ||
		vc.placed.origin != proj.placed.origin ||
		vc.placed.padMainStart != proj.placed.padMainStart
	layoutBoxStale := visVisible &&
		(visRoot.layoutID == invalidLayoutID ||
			prevEntry == nil ||
			!prevEntry.hasLayoutBox ||
			prevEntry.lastLayoutW != item.rowW ||
			prevEntry.lastLayoutH != item.rowH ||
			prevEntry.lastPlacedX != item.rowX ||
			prevEntry.lastPlacedY != item.rowY ||
			p.tree.layout.HasPendingInSubtree(visRoot.layoutID))
	needLayout := item.action != vBuildReuse ||
		needStyle ||
		placedChanged ||
		originChanged ||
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
				RoundingScale:  proj.placed.scale,
				RoundingOrigin: layout.Point[float32]{X: item.rowX, Y: item.rowY},
			}
			if err := p.tree.layout.Compute(rowLID, avail, opts); err != nil {
				panic(err)
			}
		}
		tx.contentChanged = true
	}

	if needLayout {
		p.placeNode(rowNode, item.rowX, item.rowY, proj.placed.scale, false)
		st.recordPostLayoutPlaced(rowNode.id)
		tx.placedAnyRow = true
		tx.contentChanged = true
	}

	writeVirtualRowLayoutBox(dstEntry, prevEntry, visVisible, rowLID, needLayout, item)
}

func writeVirtualRowLayoutBox(
	dst *virtualRowEntry,
	prev *virtualRowEntry,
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
		return
	}
	if prev != nil {
		dst.hasLayoutBox = prev.hasLayoutBox
		dst.lastLayoutW = prev.lastLayoutW
		dst.lastLayoutH = prev.lastLayoutH
		dst.lastPlacedX = prev.lastPlacedX
		dst.lastPlacedY = prev.lastPlacedY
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

// Post-Phase-B Gate B: verify check-only vBuildReuse rows inside the container
// transaction so any panic rolls back C alone and any stale dependency triggers
// an in-place retry of C under 256/512 budget guards.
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

// finalizeSingleVirtualScrollContainer performs zero-user-code, zero-panic atomic
// commit for a single VirtualScroll container after Phase B + Gate B succeed.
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

	// 2. Unmount leaving rows and detached nodes from Stage 2 (purging dm.frame*/ovPending* BEFORE markNodeDead).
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
		unmountedAny = p.unmountLeavingVirtualRows(st, s, dm, vc, plan.leavingRows)
	}
	if len(tx.pendingOnError) > 0 {
		for _, cb := range tx.pendingOnError {
			p.postLayoutScratch.pendingOnErrors = append(p.postLayoutScratch.pendingOnErrors, pendingPostLayoutOnError{
				nodeID: vsNode.id,
				cb:     cb,
			})
		}
		clear(tx.pendingOnError)
		tx.pendingOnError = nil
	}

	// 3. Hand off owned projectedExtents (or clear on empty/invalid/fixed) and update sync fields.
	p.commitVirtualScrollExtentsAndConfig(vc, proj)

	// 4. Commit scroll metrics & contentSize (unique writer for kindVirtualScroll).
	scrollChanged := p.commitVirtualScrollMetrics(vsNode, scNode, proj)

	// 5. Queue rising-edge diagnostic errors purely in memory (dispatched at domain exit).
	p.queueVirtualDiagChanges(vsNode, vc, proj.nextDiagSig)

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

	// 7. Clear row layout dirty bits & host dirtyPostLayout (keep dirty if retrying via Gate B).
	for i := range tx.nextRows {
		if rowNode := t.arena.resolve(tx.nextRows[i].nodeID); rowNode != nil && rowNode.flags&flagDead == 0 {
			clearOverlaySubtreeLayoutDirty(rowNode)
		}
	}
	if isRetry {
		vsNode.dirty |= dirtyPostLayout
	} else {
		vsNode.dirty &^= dirtyPostLayout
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
	s *overlayScratch,
	dm domainHandleMaps,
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
	// MUST purge dm.frame*/dm.ovPending* strictly BEFORE markNodeDead clears cold handle fields.
	purgeSubtreeFromDomainMaps(roots, dm, s)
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
		// MUST purge dm.frame*/dm.ovPending* strictly BEFORE markNodeDead clears cold handle fields.
		purgeNodesFromDomainMaps(localSt.pendingUnmount, dm, s)
	}
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	// O(|emittedTombstones|): persist only this container's tombstones; never scan dm.frameGKs.
	for _, gk := range localSt.emittedTombstones {
		p.recordOverlayTombstone(gk, s, st)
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

// --- Single-Container Stage 2 Rollback + O(|handleUndo|) Dead-Owner Sweep ---

func (p *framePipeline) rollbackSingleContainerPhaseB(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	caught any,
) {
	sc := &p.postLayoutScratch
	uncatchable := isUncatchablePanic(caught)

	// 1. Replay C's handle undo log in reverse order.
	sc.handleUndo.replay(p.tree)

	// 2. Roll back ONLY C itself (pre-sampling FaultModal & purged-host metadata BEFORE unmounting rows).
	capCtx := p.rollbackVirtualScrollStage2Container(st, s, dm, plan, tx, !uncatchable)

	// 3. Sweep any dead owners left in authoritative/domain tables by handleUndo replay.
	sweepDeadUndoOwners(p.tree, &sc.handleUndo)
	sc.handleUndo.clear()

	// 4. Release un-handed-off projectedExtents.
	plan.proj.releaseOwnedExtents()

	// 5. Re-panic uncatchable errors after pruning dead authoritative bindings.
	if uncatchable {
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		panic(caught)
	}

	var start *RenderNode
	if plan.node != nil {
		start = plan.node.parentPtr
	}
	p.recoverPostLayoutPanic(start, capCtx, caught, s, st)
}

func (p *framePipeline) captureVirtualScrollEscapeFaultCtx(
	st *presentRestartState,
	s *overlayScratch,
	vsNode *RenderNode,
	oldRoots []*RenderNode,
	localSt *phase1State,
) faultModalCaptureCtx {
	recovered := localSt.effectiveRecoveredFaultBoundaries()
	if len(recovered) == 0 && st != nil {
		recovered = st.recoveredFaultBoundaries
	}
	col := faultModalCollector{
		tree:                p.tree,
		hasRecoveryTrack:    st != nil || len(recovered) > 0,
		recoveredBoundaries: recovered,
	}
	for _, r := range oldRoots {
		col.scanSubtree(r, vsNode, s)
	}
	hostOv := enclosingOverlay(vsNode)
	failingPrivate := overlaySubtreeHasPrivate(vsNode) || subtreeListHasPrivate(oldRoots)
	var meta purgedFaultMeta
	collectPurgedFaultMeta(oldRoots, vsNode.id, nil, &meta)
	if localSt != nil {
		for _, u := range localSt.claimedOrder {
			if u != nil && u != vsNode {
				col.scanSubtree(u, vsNode, s)
			}
		}
		for _, r := range localSt.detachedRoots {
			col.scanSubtree(r, vsNode, s)
		}
		failingPrivate = failingPrivate || localStHasPrivateInLayer(hostOv, vsNode, localSt)
		collectPurgedFaultMeta(localSt.claimedOrder, vsNode.id, nil, &meta)
		collectPurgedFaultMeta(localSt.detachedRoots, vsNode.id, localSt.activeNodes, &meta)
		mergePurgedHostMapsIntoMeta(localSt.purgedRefHosts, localSt.purgedNodeHosts, &meta)
		mergePurgedHostRemapsIntoMeta(localSt.purgedHostRemaps, &meta)
	}
	for _, ovID := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 || !isDescendantOrSelf(ovNode, vsNode) {
			continue
		}
		if ov := ovNode.overlayCold(); ov != nil && ov.isIndependentModal() {
			extraPriv := localStHasPrivateUnderOverlay(ovNode, localSt)
			col.addOverlay(ovNode, 4, extraPriv)
		}
	}
	return faultModalCaptureCtx{
		scratch:         s,
		failingOverlay:  hostOv,
		failingPrivate:  failingPrivate,
		preCaptured:     col.items,
		purgedRefs:      meta.refs,
		purgedNodeIDs:   meta.nodeIDs,
		deadBoundaryIDs: meta.deadBoundaryIDs,
		deadOverlayIDs:  meta.deadOverlayIDs,
	}
}

func localStHasPrivateInLayer(layerOv, exclude *RenderNode, localSt *phase1State) bool {
	if localSt == nil {
		return false
	}
	for _, u := range localSt.claimedOrder {
		if u != nil && u != exclude && u.flags&flagDead == 0 && !u.isOverlayHost() &&
			u.flags&(flagOwnPrivate|flagPrivate) != 0 && enclosingOverlay(u) == layerOv {
			return true
		}
	}
	for _, r := range localSt.detachedRoots {
		if r != nil && r != exclude && enclosingOverlay(r) == layerOv && subtreeListHasPrivate([]*RenderNode{r}) {
			return true
		}
	}
	return false
}

func localStHasPrivateUnderOverlay(ovNode *RenderNode, localSt *phase1State) bool {
	if ovNode == nil {
		return false
	}
	return localStHasPrivateInLayer(ovNode, ovNode, localSt)
}

func (p *framePipeline) rollbackVirtualScrollStage2Container(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	writeTombstones bool,
) faultModalCaptureCtx {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc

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
	var capCtx faultModalCaptureCtx
	if writeTombstones {
		capCtx = p.captureVirtualScrollEscapeFaultCtx(st, s, vsNode, oldRoots, localSt)
	}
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

	// MUST purge dm.frame*/dm.ovPending* strictly BEFORE markNodeDead clears cold handle fields.
	purgeSubtreeFromDomainMaps(oldRoots, dm, s)
	if localSt != nil {
		purgeSubtreeFromDomainMaps(localSt.detachedRoots, dm, s)
		for _, u := range localSt.claimedOrder {
			if u != nil && u != vsNode {
				purgeSubtreeFromDomainMaps([]*RenderNode{u}, dm, s)
			}
		}
	}

	if writeTombstones {
		for gk := range tx.emittedGlobalKeys {
			p.recordPostLayoutTombstone(gk, s, dm, st)
		}
		if localSt != nil {
			for _, gk := range localSt.emittedTombstones {
				p.recordPostLayoutTombstone(gk, s, dm, st)
			}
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
	st.markNeedLiveRefCommit()
	st.markNeedLiveScrollCtrlCommit()
	return capCtx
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
	start *RenderNode,
	capCtx faultModalCaptureCtx,
	caught any,
	s *overlayScratch,
	tx *presentRestartState,
) {
	var err error
	if pep, ok := caught.(phaseErrorPanic); ok {
		err = pep.err
		if pepNode := p.tree.arena.resolve(pep.nodeID); pepNode != nil && pepNode.flags&flagDead == 0 {
			start = pepNode
			if s != nil {
				capCtx.failingPrivate = capCtx.failingPrivate || overlaySubtreeHasPrivate(pepNode)
			}
		}
	} else {
		err = recoveredToError(caught)
	}
	capCtx.scratch = s
	p.recoverBoundaryCascadeTx(start, err, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), s, tx, capCtx)
}
