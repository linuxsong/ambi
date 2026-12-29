package core

import "slices"

// --- Overlay Zero-Eval Fast-Path & Pending Post-Layout Helpers ---

func (p *framePipeline) canRunOverlayFastPathVirtualScroll(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	ctx *overlayRunCtx,
	st *presentRestartState,
	multiOverlay bool,
) bool {
	if !overlaySubtreeHasVirtualScroll(ovNode) {
		return true
	}
	visRoot := firstLayoutVisualChildNode(ovNode)
	needStyle := ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0
	needLayout := p.overlayNeedsLayoutAndPlace(ovNode, ov, anchor, visRoot, ctx, st, false, true) ||
		(visRoot != nil && visRoot.layoutID != invalidLayoutID && p.tree.layout.HasPendingInSubtree(visRoot.layoutID))
	if multiOverlay || needStyle || needLayout {
		return false
	}
	if ov.ovDirty&ovDirtyPostLayout == 0 {
		return true
	}
	return p.canShortCircuitOverlayVirtualScrolls(ovNode, ctx.scale)
}

func overlaySubtreeHasVirtualScroll(ovNode *RenderNode) bool {
	return slices.ContainsFunc(overlayContentChildren(ovNode), subtreeHasVirtualScrollInLayer)
}

func subtreeHasVirtualScrollInLayer(n *RenderNode) bool {
	if isStoppedLayerNode(n) {
		return false
	}
	if n.kind == kindVirtualScroll {
		return true
	}
	return slices.ContainsFunc(n.children, subtreeHasVirtualScrollInLayer)
}

func nodeSubscriberIsMaterializedClean(s *nodeSubscriber) bool {
	if s == nil || s.state != computedClean {
		return false
	}
	for _, rec := range s.deps {
		if rec.dep.depIsStale() || rec.dep.depVersion() != rec.version {
			return false
		}
	}
	return true
}

func (p *framePipeline) canShortCircuitOverlayVirtualScrolls(ovNode *RenderNode, scale float32) bool {
	normScale := normalizeScale(scale)
	for _, ch := range overlayContentChildren(ovNode) {
		if !p.canShortCircuitOverlayVirtualScrollSubtree(ch, normScale) {
			return false
		}
	}
	return true
}

func (p *framePipeline) canShortCircuitOverlayVirtualScrollSubtree(n *RenderNode, scale float32) bool {
	if isStoppedLayerNode(n) {
		return true
	}
	if n.kind == kindVirtualScroll {
		if !p.canShortCircuitSingleOverlayVirtualScroll(n, scale) {
			return false
		}
		vc := n.virtualCold()
		for i := range vc.mountedRows {
			rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
			if !p.canShortCircuitOverlayVirtualScrollSubtree(rowNode, scale) {
				return false
			}
		}
		return true
	}
	for _, ch := range n.children {
		if !p.canShortCircuitOverlayVirtualScrollSubtree(ch, scale) {
			return false
		}
	}
	return true
}

func (p *framePipeline) canShortCircuitSingleOverlayVirtualScroll(n *RenderNode, scale float32) bool {
	vc := n.virtualCold()
	sc := n.scrollCold()
	if vc == nil || sc == nil || !vc.hasPlacedWindow || vc.placed.hostHidden {
		return false
	}
	if vc.specDirty || vc.pendingInhMask != 0 {
		return false
	}
	val := validateVirtualScrollConfig(vc)
	if val.blockingErr != nil {
		return false
	}
	if val.mode == virtualExtentVariable {
		if !vc.extentsValid ||
			vc.syncedMode != virtualExtentVariable ||
			vc.syncedItemCount != vc.itemCount ||
			(vc.dataVersion != 0 && vc.syncedDataVersion != vc.dataVersion) {
			return false
		}
	}
	curPlaced := computeVirtualScrollPlacedSnapshot(n, sc, scale)
	if curPlaced.hostHidden || vc.placed != curPlaced {
		return false
	}
	var extentsPtr *blockedExtentIndex
	if val.mode == virtualExtentVariable {
		extentsPtr = &vc.extents
	}
	isHoriz := sc.canScrollX && !sc.canScrollY
	rtlHoriz := isHoriz && curPlaced.layoutDir == LayoutDirectionRightToLeft
	vpMain := curPlaced.viewport.Height
	originMain := curPlaced.origin.Y
	if isHoriz {
		vpMain = curPlaced.viewport.Width
		originMain = curPlaced.origin.X
	}
	totalMain64 := totalExtent64(vc, extentsPtr) + float64(curPlaced.padMainStart) + float64(curPlaced.padMainEnd)
	maxLogical64 := max(0.0, totalMain64-float64(vpMain))
	maxMain32 := clampFiniteFloat32(maxLogical64)
	logicalOff := logicalScrollOffset(sc.offset, sc.canScrollX, sc.canScrollY, rtlHoriz)
	scratch := &p.postLayoutScratch
	scratch.targetIndices = scratch.targetIndices[:0]
	winRes := computeVirtualWindow(
		vc,
		extentsPtr,
		logicalOff,
		float64(maxMain32),
		vpMain,
		curPlaced.padMainStart,
		curPlaced.padMainEnd,
		originMain,
		rtlHoriz,
		vc.overscan,
		vc.pinnedTargetIdx,
		scratch.targetIndices,
	)
	if winRes.indices != nil {
		scratch.targetIndices = winRes.indices
	}
	nextSig := configValidationDiagSig(val)
	if winRes.truncated {
		nextSig.rowBudgetExceeded = true
	}
	if vc.diagSig != nextSig || vc.pinnedTargetIdx != winRes.nextPinnedTarget {
		return false
	}
	if vc.pinFocused && p.currentFocusedNodeID().Valid() {
		// Avoid running user ItemKey callback during zero-eval fast-path check;
		// fall back to slow path only if focus is inside this VirtualScroll.
		if p.focusedNodeIsInsideVirtualScroll(n) {
			return false
		}
	}
	if vc.pinnedFocusIdx != -1 {
		return false
	}
	if !mountedRowsMatchWindow(vc.mountedRows, &winRes, -1) {
		return false
	}
	for i := range vc.mountedRows {
		entry := vc.mountedRows[i]
		if !nodeSubscriberIsMaterializedClean(entry.rowSub) {
			return false
		}
		rowNode := p.tree.arena.resolve(entry.nodeID)
		if rowNode == nil || rowNode.flags&flagDead != 0 {
			return false
		}
		if rowNode.dirty&(dirtyStyle|subDirtyStyle|dirtyLayout|subDirtyLayout|dirtyReconcile|subDirtyReconcile) != 0 || rowNode.inhDirtyMask() != 0 {
			return false
		}
	}
	return true
}

func (p *framePipeline) focusedNodeIsInsideVirtualScroll(vsNode *RenderNode) bool {
	focID := p.currentFocusedNodeID()
	if !focID.Valid() {
		return false
	}
	for cur := p.tree.arena.resolve(focID); cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.parentPtr == vsNode {
			return true
		}
	}
	return false
}

func clearShortCircuitedOverlayVirtualScrollDirty(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	for _, ch := range overlayContentChildren(ovNode) {
		clearPostLayoutDirtyRecursiveInLayer(ch)
	}
	if ov := ovNode.overlayCold(); ov != nil {
		ov.ovDirty &^= ovDirtyPostLayout
	}
}

func clearPostLayoutDirtyRecursiveInLayer(n *RenderNode) {
	if isStoppedLayerNode(n) {
		return
	}
	n.dirty &^= dirtyPostLayout | subDirtyPostLayout
	for _, ch := range n.children {
		clearPostLayoutDirtyRecursiveInLayer(ch)
	}
}

func overlayHasPendingPostLayout(ovNode *RenderNode) bool {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return false
	}
	for _, ch := range overlayContentChildren(ovNode) {
		if ch != nil && ch.flags&flagDead == 0 && !ch.isOverlayHost() && ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
			return true
		}
	}
	return false
}

func (p *framePipeline) restorePendingOverlayPostLayoutSubDirty() {
	if p == nil || p.tree == nil {
		return
	}
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.ovDirty&ovDirtyPostLayout == 0 {
			continue
		}
		for cur := ovNode; cur != nil; cur = cur.parentPtr {
			cur.dirty |= subDirtyOverlay
		}
	}
}
