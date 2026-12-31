package core

import "slices"

func (p *framePipeline) commitLayoutBuilderLocalState(localSt *phase1State, lbNode *RenderNode, tx *presentRestartState) {
	t := p.tree
	t.finalizeDetached(localSt)
	tx.importPhase1FaultTracking(localSt)
	tx.markLBReconciled(localSt.lbReconciled)
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	if !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		tx.importPhase1Tombstones(localSt.seenGlobalKeys)
	}
	p.handleIndex.openFrame()
	p.syncFocusWithinChainIfNeeded()
}

func (p *framePipeline) seedLBPhase1State(localSt *phase1State, lbNode *RenderNode, tx *presentRestartState) {
	p.handleIndex.seedSealed(p.tree, localSt)
	t := p.tree
	cur := &p.handleIndex.cur
	stageLiveHandles(t, &localSt.seenGlobalKeys, cur.globalKeys, (*RenderNode).globalKey)
	stageLiveHandles(t, &localSt.seenRefs, cur.refs, nodeRef)
	stageLiveHandles(t, &localSt.seenOverflowStates, cur.overflow, nodeOverflowState)
	stageLiveHandles(t, &localSt.seenTextStates, cur.text, nodeTextFieldState)
	stageLiveHandles(t, &localSt.seenScrollControllers, cur.scroll, nodeScrollController)
	maskLBLocalSeed(t, &localSt.seenGlobalKeys, lbNode)
	maskLBLocalSeed(t, &localSt.seenRefs, lbNode)
	maskLBLocalSeed(t, &localSt.seenOverflowStates, lbNode)
	maskLBLocalSeed(t, &localSt.seenTextStates, lbNode)
	maskLBLocalSeed(t, &localSt.seenScrollControllers, lbNode)
	if !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		seedBoundaryTombstones(localSt, tx)
	}
}

func maskLBLocalSeed[K comparable](t *treeStore, seed *map[K]NodeID, lbNode *RenderNode) {
	for key, id := range *seed {
		owner := t.arena.resolve(id)
		if owner != nil && owner != lbNode && isDescendantOrSelf(owner, lbNode) {
			delete(*seed, key)
		}
	}
}

func (p *framePipeline) claimLayoutBuilderHandles(lbNode *RenderNode, tx *presentRestartState) (*RenderNode, error) {
	idx := &p.handleIndex
	purgeLBLocalHandleMap(p.tree, &idx.cur.globalKeys, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.refs, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.overflow, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.text, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.scroll, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.globalKeys, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.refs, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.overflow, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.text, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.scroll, lbNode)
	w := layerWalk{p: p, idx: idx, visit: layerVisitClaim, skipPendingLB: true}
	if tx != nil && !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		w.tombstones = tx.tombstoneGKs
	}
	if !w.layer(nil, lbNode.children) {
		idx.cur.clear()
		return w.dupNode, w.dupErr
	}
	idx.publish(p.tree)
	return nil, nil
}

func purgeLBLocalHandleMap[K comparable](t *treeStore, handles *map[K]NodeID, lbNode *RenderNode) {
	for key, id := range *handles {
		owner := t.arena.resolve(id)
		if owner != nil && owner != lbNode && isDescendantOrSelf(owner, lbNode) {
			delete(*handles, key)
		}
	}
}

func (p *framePipeline) resolveLBChildrenStyleSafe(children []*RenderNode, childCtx inheritedStyleCtx, inhMask inheritedDirtyMask) (pep *phaseErrorPanic) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	for _, ch := range children {
		p.resolveStyleNode(ch, childCtx, inhMask, false)
	}
	return nil
}

func (p *framePipeline) stageLBUnmountRoots(roots []*RenderNode, excludeID NodeID, skipActive map[NodeID]struct{}) bool {
	focusChanged := false
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		if _, active := skipActive[n.id]; active {
			return
		}
		for _, ch := range slices.Backward(n.children) {
			if ch != nil && ch.parentPtr == n {
				walk(ch)
			}
		}
		if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			focusChanged = true
		}
		if !p.verifyOnly {
			classifyUnmountSlot(n, &p.lifecycle.unmountSlots, &p.lifecycle.discardSlots)
		}
		markNodeDead(p.tree, n)
	}
	for _, root := range slices.Backward(roots) {
		walk(root)
	}
	return focusChanged
}

func (p *framePipeline) rollbackLayoutBuilderBuild(localSt *phase1State, lbNode *RenderNode, oldChildren []*RenderNode, scope lbScopeSpec, tx *presentRestartState) *purgedFaultMeta {
	var inactiveDetached []*RenderNode
	for _, r := range localSt.detachedRoots {
		if r == nil || r == lbNode || r.flags&flagDead != 0 {
			continue
		}
		if _, live := localSt.activeNodes[r.id]; !live {
			inactiveDetached = append(inactiveDetached, r)
		}
	}
	if len(localSt.pendingMount) > 0 {
		clear(localSt.pendingMount)
		localSt.pendingMount = localSt.pendingMount[:0]
	}
	var meta purgedFaultMeta
	collectPurgedFaultMeta(oldChildren, lbNode.id, nil, &meta)
	collectPurgedFaultMeta(localSt.claimedOrder, lbNode.id, nil, &meta)
	collectPurgedFaultMeta(inactiveDetached, lbNode.id, nil, &meta)
	collectPurgedFaultMeta(localSt.detachedRoots, lbNode.id, localSt.activeNodes, &meta)
	mergePurgedHostMapsIntoMeta(localSt.purgedRefHosts, localSt.purgedNodeHosts, &meta)

	p.handleIndex.openFrame()
	if !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		tx.importPhase1Tombstones(localSt.seenGlobalKeys)
		visited := make(map[NodeID]struct{}, len(oldChildren)+len(inactiveDetached)+len(localSt.claimedOrder))
		p.recordSubtreeOverlayTombstones(oldChildren, lbNode.id, visited, tx)
		p.recordSubtreeOverlayTombstones(inactiveDetached, lbNode.id, visited, tx)
		p.recordSubtreeOverlayTombstones(localSt.claimedOrder, lbNode.id, visited, tx)
	}
	sets := [5][]*RenderNode{oldChildren, localSt.claimedOrder, inactiveDetached, localSt.pendingUnmount, localSt.detachedRoots}
	focusChanged := false
	for i, roots := range sets {
		tx.purgeBuiltOverlaysInSubtree(roots)
		tx.purgeLBSubtreeState(roots, lbNode.id, scope.scopeID)
		var skipActive map[NodeID]struct{}
		if i == 4 {
			skipActive = localSt.activeNodes
		}
		if p.stageLBUnmountRoots(roots, lbNode.id, skipActive) {
			focusChanged = true
		}
	}
	localSt.pendingUnmount = localSt.pendingUnmount[:0]
	lbNode.children = nil
	clearSubDirtyStyleUpward(lbNode)
	if p.tree.canRecordAnimState() {
		p.tree.anim.setReconcileMoving(lbNode.id, false)
	}
	if focusChanged {
		p.syncFocusWithinChainIfNeeded()
	}
	return &meta
}

func (p *framePipeline) routeLBFailureMain(lbNode *RenderNode, err error, tx *presentRestartState, extraPurged *purgedFaultMeta) {
	curNode := lbNode.parentPtr
	curErr := err
	baseTheme := p.tree.app.Theme()
	baseDir := p.tree.effectiveLayoutDir()
	if tx != nil && tx.baseTheme != nil {
		baseTheme = tx.baseTheme
		baseDir = tx.baseDir
	}
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, baseDir, tx, extraPurged); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, baseTheme, baseDir, false, tx); styleErr != nil {
			panic(styleErr)
		}
		return
	}
}

func (p *framePipeline) routeLBFailure(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
	switch scope.kind {
	case lbScopeOverlay:
		return p.routeLBFailureOverlay(lbNode, err, scope, tx, extraPurged)
	case lbScopeFallback:
		return p.routeLBFailureFallback(lbNode, err, scope, tx, extraPurged)
	case lbScopeVirtualRow:
		return p.routeLBFailureVirtualRow(lbNode, err, scope, tx, extraPurged)
	default:
		p.routeLBFailureMain(lbNode, err, tx, extraPurged)
		return true, false, nil
	}
}

func (p *framePipeline) routeLBFailureVirtualRow(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
	rowNode := scope.root
	recovered, escaped := p.recoverInRowBoundaryStep2(tx, rowNode.parentPtr, rowNode, lbNode.parentPtr, err, extraPurged)
	if recovered {
		return true, false, nil
	}
	if scope.failure != nil {
		*scope.failure = &virtualRowStep2Failure{failedNodeID: lbNode.id, caught: escaped, extraPurged: extraPurged}
		return false, true, nil
	}
	return false, false, escaped
}

func (p *framePipeline) routeLBFailureOverlay(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
	ovNode := scope.root
	ctx := scope.ovCtx
	curNode := lbNode.parentPtr
	curErr := err
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, ctx.baseTheme, ctx.baseDir, tx, extraPurged); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if enclosingOverlay(bn) != ovNode {
			return false, true, nil
		}
		styleCtx := overlayInheritedCtxWithFallback(ovNode.overlayCold(), ctx.baseTheme, ctx.baseDir)
		_, needRestart, styleErr := p.runOverlayStylePhase(ovNode, styleCtx, tx, false)
		if styleErr != nil {
			panic(styleErr)
		}
		if needRestart {
			return false, true, nil
		}
		return true, false, nil
	}
}

func (p *framePipeline) routeLBFailureFallback(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
	bn := scope.root
	curNode := lbNode.parentPtr
	curErr := err
	baseTheme := p.tree.app.Theme()
	baseDir := p.tree.effectiveLayoutDir()
	if tx != nil && tx.baseTheme != nil {
		baseTheme = tx.baseTheme
		baseDir = tx.baseDir
	}
	for {
		innerBN, routedErr := p.findEnclosingBoundary(curNode, bn, curErr)
		if innerBN == nil {
			return false, false, wrapBoundaryDoubleError(bn.boundaryCold().err, routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return false, false, p.collectFailedAncestors(innerBN.parentPtr, bn, routedErr)
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(innerBN, routedErr, baseTheme, baseDir, tx, extraPurged); fbErr != nil {
			curNode = innerBN.parentPtr
			curErr = fbErr
			continue
		}
		if ov := enclosingOverlay(bn); ov != nil {
			if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), tx, false); styleErr != nil {
				return false, false, styleErr
			}
		} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, baseTheme, baseDir, false, tx); styleErr != nil {
			return false, false, styleErr
		}
		return true, false, nil
	}
}
