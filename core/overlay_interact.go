package core

import "slices"

// nodeBlockedByModalOverlay blocks any node outside the active topmost
// independent modal and its attached child overlays (WO10-P1).
func nodeBlockedByModalOverlay(t *treeStore, n *RenderNode) bool {
	topModal := activeModalNode(t)
	if topModal == nil || n == nil {
		return false
	}
	enc := enclosingOverlay(n)
	if enc == nil {
		return true
	}
	if enc == topModal {
		return false
	}
	encOv := enc.overlayCold()
	return encOv == nil || !encOv.isAttachedChild() || encOv.ownerModalID != topModal.id
}

func isOverlayHostCandidate(t *treeStore, ovNode *RenderNode) bool {
	return t != nil && ovNode != nil && ovNode.isOverlayHost()
}

func isOverlayActiveHost(t *treeStore, ovNode *RenderNode, blockedFlags nodeFlags) bool {
	if !isOverlayHostCandidate(t, ovNode) {
		return false
	}
	if ovNode.flags&blockedFlags != 0 || nodeBlockedByOwnOverlay(ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov != nil && ov.state == overlayActive
}

func isOverlayFocusStackMember(t *treeStore, ovNode *RenderNode) bool {
	return isOverlayActiveHost(t, ovNode, flagDead|flagHidden|flagDisabled|flagFocusExcluded)
}

func isOverlayFocusInteractive(t *treeStore, ovNode *RenderNode) bool {
	return isOverlayFocusStackMember(t, ovNode) && !nodeBlockedByModalOverlay(t, ovNode)
}

func isOverlayInteractive(t *treeStore, ovNode *RenderNode) bool {
	return isOverlayActiveHost(t, ovNode, flagDead|flagHidden|flagDisabled) && !nodeBlockedByModalOverlay(t, ovNode)
}

func overlayCanReceiveDismiss(t *treeStore, ovNode *RenderNode) bool {
	if !isOverlayHostCandidate(t, ovNode) {
		return false
	}
	if ovNode.flags&(flagDead|flagHidden|flagDisabled) != 0 || nodeBlockedByModalOverlay(t, ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov != nil && ov.state == overlayActive && (ov.spec.onDismiss != nil || ov.faultActive)
}

func overlayMatchesOutsideClickDismiss(t *treeStore, ovNode *RenderNode) bool {
	if !overlayCanReceiveDismiss(t, ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov.spec.dismissOnOutsideClick && (!ov.spec.modal || ov.isIndependentModal())
}

func overlayMatchesDeactivateDismiss(t *treeStore, ovNode *RenderNode) bool {
	if !overlayCanReceiveDismiss(t, ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov.spec.dismissOnOutsideClick && !ov.spec.modal
}

func overlayEligibleForOutsideClickDismiss(t *treeStore, ovNode *RenderNode, epoch uint64) bool {
	if !overlayMatchesOutsideClickDismiss(t, ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	if ov.faultActive && faultDismissPhaseOf(t, ovNode) != faultDismissIdle {
		return false
	}
	return ov.dismissedEpoch != epoch
}

func overlayEligibleForDeactivateDismiss(t *treeStore, ovNode *RenderNode, epoch uint64) bool {
	return overlayMatchesDeactivateDismiss(t, ovNode) && ovNode.overlayCold().dismissedEpoch != epoch
}

func faultDismissPhaseOf(t *treeStore, ovNode *RenderNode) faultDismissPhase {
	if t == nil || ovNode == nil {
		return faultDismissIdle
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return faultDismissIdle
	}
	if ov.faultBoundaryID.Valid() {
		bn := t.arena.resolve(ov.faultBoundaryID)
		if bn == nil || bn.flags&flagDead != 0 {
			return faultDismissIdle
		}
		if b := bn.boundaryCold(); b != nil && b.faultModal != nil {
			return b.faultModal.dismissPhase
		}
		return faultDismissIdle
	}
	return ov.faultDismiss
}

func releaseReservedOverlay(n *RenderNode) {
	if ov := n.overlayCold(); ov != nil && ov.dismissState == overlayDismissReserved {
		ov.dismissState = overlayDismissIdle
	}
}

// overlayHigherPriority defines the single strict weak ordering shared across
// LIFO dismiss dispatch, Escape target selection, and overlay focus stack order:
// modalRank descending, attached children above their owning modal, openSeq
// descending, then declaration index descending.
func overlayHigherPriority(a, b *RenderNode, idxA, idxB int) bool {
	ovA, ovB := a.overlayCold(), b.overlayCold()
	keyA := overlayPriorityKey{declIdx: idxA}
	keyB := overlayPriorityKey{declIdx: idxB}
	if ovA != nil {
		keyA.modalRank = ovA.modalRank
		keyA.attached = ovA.isAttachedChild()
		keyA.openSeq = ovA.openSeq
	}
	if ovB != nil {
		keyB.modalRank = ovB.modalRank
		keyB.attached = ovB.isAttachedChild()
		keyB.openSeq = ovB.openSeq
	}
	return overlayPriorityKeyHigher(keyA, keyB)
}

func collectActiveOverlaysLIFO(t *treeStore, dst *[maxActiveOverlays]NodeID) []NodeID {
	if t == nil || len(t.overlays) == 0 {
		return dst[:0]
	}
	var nodes [maxActiveOverlays]*RenderNode
	var origIdx [maxActiveOverlays]int
	n := 0
	for idx, id := range t.overlays {
		if n >= len(dst) {
			break
		}
		ovNode := t.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		// In-place insertion sort keeps stack allocation strictly zero.
		pos := n
		for pos > 0 && overlayHigherPriority(ovNode, nodes[pos-1], idx, origIdx[pos-1]) {
			nodes[pos] = nodes[pos-1]
			origIdx[pos] = origIdx[pos-1]
			dst[pos] = dst[pos-1]
			pos--
		}
		nodes[pos] = ovNode
		origIdx[pos] = idx
		dst[pos] = id
		n++
	}
	return dst[:n]
}

func resolveTriggerTargetNodeImpl(
	t *treeStore,
	triggerRef *Ref,
	triggerNode NodeID,
	excludeOverlay *RenderNode,
	useFrameRefs bool,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
	resolveRef func(*Ref) NodeID,
) *RenderNode {
	if t == nil {
		return nil
	}
	var targetID NodeID
	if triggerRef != nil {
		if resolveRef != nil {
			targetID = resolveRef(triggerRef)
		} else if useFrameRefs {
			if id, ok := ovPendingRefs[triggerRef]; ok {
				targetID = id
			} else {
				targetID = frameRefs[triggerRef]
			}
		} else {
			targetID = t.refs[triggerRef]
		}
	} else if triggerNode != 0 {
		targetID = triggerNode
		if t.arena.isVerifyArena {
			rid, ok := t.verifyMainToRef[triggerNode]
			if !ok {
				return nil
			}
			targetID = rid
		}
	}
	if !targetID.Valid() {
		return nil
	}
	trig := t.arena.resolve(targetID)
	if trig == nil || trig.flags&(flagDead|flagHidden) != 0 || trig.isOverlayHost() {
		return nil
	}
	if excludeOverlay != nil && isDescendantOrSelf(trig, excludeOverlay) {
		return nil
	}
	return trig
}

func resolveTriggerTargetNodeWithRefs(
	t *treeStore,
	triggerRef *Ref,
	triggerNode NodeID,
	excludeOverlay *RenderNode,
	useFrameRefs bool,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
) *RenderNode {
	return resolveTriggerTargetNodeImpl(t, triggerRef, triggerNode, excludeOverlay, useFrameRefs, frameRefs, ovPendingRefs, nil)
}

func resolveTriggerTargetNode(t *treeStore, triggerRef *Ref, triggerNode NodeID, excludeOverlay *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if resolveRef == nil {
		return resolveTriggerTargetNodeWithRefs(t, triggerRef, triggerNode, excludeOverlay, false, nil, nil)
	}
	return resolveTriggerTargetNodeImpl(t, triggerRef, triggerNode, excludeOverlay, false, nil, nil, resolveRef)
}

func resolveOverlayTriggerNodeImpl(
	t *treeStore,
	ovNode *RenderNode,
	useFrameRefs bool,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
	resolveRef func(*Ref) NodeID,
) *RenderNode {
	if t == nil || ovNode == nil {
		return nil
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return nil
	}
	return resolveTriggerTargetNodeImpl(t, ov.spec.triggerRef, ov.spec.triggerNode, ovNode, useFrameRefs, frameRefs, ovPendingRefs, resolveRef)
}

func resolveOverlayTriggerNodeWithRefs(
	t *treeStore,
	ovNode *RenderNode,
	useFrameRefs bool,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
) *RenderNode {
	return resolveOverlayTriggerNodeImpl(t, ovNode, useFrameRefs, frameRefs, ovPendingRefs, nil)
}

func resolveOverlayTriggerNode(t *treeStore, ovNode *RenderNode) *RenderNode {
	return resolveOverlayTriggerNodeWithRefs(t, ovNode, false, nil, nil)
}

func resolveOverlayTriggerNodeWithLookup(t *treeStore, ovNode *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if resolveRef == nil {
		return resolveOverlayTriggerNode(t, ovNode)
	}
	return resolveOverlayTriggerNodeImpl(t, ovNode, false, nil, nil, resolveRef)
}

func appendUniqueLiveOverlay(t *treeStore, dst *[maxActiveOverlays]NodeID, n int, id NodeID) int {
	if !id.Valid() || n >= len(dst) || slices.Contains(dst[:n], id) {
		return n
	}
	ovNode := t.arena.resolve(id)
	if ovNode == nil || !ovNode.isOverlayHost() || ovNode.flags&flagDead != 0 {
		return n
	}
	dst[n] = id
	return n + 1
}

// walkOverlayAncestors performs a zero-allocation cycle-safe BFS from start's
// direct enclosing overlay outward across three ownership edges: logical parent
// overlay, anchorHostOverlay (and attached modal owner), and Trigger's enclosing overlay.
func walkOverlayAncestors(t *treeStore, start *RenderNode, dst *[maxActiveOverlays]NodeID) []NodeID {
	return walkOverlayAncestorsWithLookup(t, start, dst, nil)
}

func walkOverlayAncestorsWithLookup(t *treeStore, start *RenderNode, dst *[maxActiveOverlays]NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	if t == nil || start == nil {
		return dst[:0]
	}
	first := enclosingOverlay(start)
	if first == nil {
		return dst[:0]
	}
	n := appendUniqueLiveOverlay(t, dst, 0, first.id)
	for head := 0; head < n; head++ {
		curOv := t.arena.resolve(dst[head])
		if curOv == nil || !curOv.isOverlayHost() {
			continue
		}
		if pOv := enclosingOverlay(curOv.parentPtr); pOv != nil {
			n = appendUniqueLiveOverlay(t, dst, n, pOv.id)
		}
		if ov := curOv.overlayCold(); ov != nil {
			if ov.anchorHostOverlay.Valid() {
				n = appendUniqueLiveOverlay(t, dst, n, ov.anchorHostOverlay)
			}
			if ov.isAttachedChild() {
				n = appendUniqueLiveOverlay(t, dst, n, ov.ownerModalID)
			}
		}
		if trig := resolveOverlayTriggerNodeWithLookup(t, curOv, resolveRef); trig != nil {
			if tOv := enclosingOverlay(trig); tOv != nil {
				n = appendUniqueLiveOverlay(t, dst, n, tOv.id)
			}
		}
	}
	return dst[:n]
}

func (r *inputRouter) nextActionEpoch() uint64 {
	if r.actionEpoch == 0 {
		r.actionEpoch = 1
	}
	r.actionEpoch++
	return r.actionEpoch
}

func (r *inputRouter) deactivateActionEpoch() uint64 {
	if r.activeActionEpoch != 0 {
		return r.activeActionEpoch
	}
	return r.nextActionEpoch()
}

func (r *inputRouter) pushActionEpoch(epoch uint64) uint64 {
	prev := r.activeActionEpoch
	r.activeActionEpoch = epoch
	return prev
}

func (r *inputRouter) popActionEpoch(prev uint64) {
	r.activeActionEpoch = prev
}

func (r *inputRouter) invokeOverlayDismiss(t *treeStore, ovNode *RenderNode, fn func(*Cx)) {
	if fn == nil || t == nil || ovNode == nil {
		return
	}
	prevPhase, prevBtn := r.activePhase, r.activeButton
	r.activePhase = 0
	r.activeButton = PointerButtonNone
	cx, depth := r.pushEventCx(t, ovNode, r.eventNow())
	defer func() {
		r.popEventCx(depth)
		r.activePhase = prevPhase
		r.activeButton = prevBtn
		if r.win != nil {
			r.win.wakeIfNeedsNextFrame()
		}
	}()
	fn(cx)
}

func (r *inputRouter) invokeDetachedOverlayDismiss(t *treeStore, fn func(*Cx), th *Theme, dir LayoutDirection) {
	if fn == nil || t == nil {
		return
	}
	prevPhase, prevBtn := r.activePhase, r.activeButton
	r.activePhase = 0
	r.activeButton = PointerButtonNone
	cx, depth := r.pushEventCx(t, nil, r.eventNow())
	cx.scope = nil
	if th != nil {
		cx.theme = th
	}
	cx.layoutDir = dir
	defer func() {
		r.popEventCx(depth)
		r.activePhase = prevPhase
		r.activeButton = prevBtn
		if r.win != nil {
			r.win.wakeIfNeedsNextFrame()
		}
	}()
	fn(cx)
}

func (r *inputRouter) invokeMarkedOverlayDismiss(curTree *treeStore, ovNode *RenderNode, epoch uint64) {
	var fn func(*Cx)
	if ov := ovNode.overlayCold(); ov != nil {
		fn = ov.spec.onDismiss
	}
	r.invokeMarkedOverlayDismissFn(curTree, ovNode, epoch, fn)
}

func (r *inputRouter) invokeMarkedOverlayDismissFn(curTree *treeStore, ovNode *RenderNode, epoch uint64, fn func(*Cx)) {
	ov := ovNode.overlayCold()
	if curTree == nil || ov == nil || ov.dismissState != overlayDismissIdle {
		return
	}
	ovID := ovNode.id
	ov.dismissedEpoch = epoch
	ov.dismissState = overlayDismissInFlight
	ov.dismissTicket.claimInteractive()
	defer func() {
		if t := r.tree(); t != nil {
			if c := t.arena.resolve(ovID).overlayCold(); c != nil && c.dismissState == overlayDismissInFlight {
				c.dismissState = overlayDismissIdle
			}
		}
	}()
	r.invokeOverlayDismiss(curTree, ovNode, fn)
}

func (r *inputRouter) dismissFaultModal(t *treeStore, ovNode *RenderNode, epoch uint64) {
	if t == nil || ovNode == nil {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil || !ov.faultActive {
		return
	}
	if faultDismissPhaseOf(t, ovNode) != faultDismissIdle || ov.dismissedEpoch == epoch || ov.dismissState != overlayDismissIdle {
		return
	}
	if ov.faultBoundaryID.Valid() {
		bn := t.arena.resolve(ov.faultBoundaryID)
		if bn == nil || bn.flags&flagDead != 0 {
			return
		}
		b := bn.boundaryCold()
		if b == nil || b.faultModal == nil {
			return
		}
		b.faultModal.dismissPhase = faultDismissPending
		t.markDirty(bn, dirtyReconcile)
	} else {
		if !subtreeHasAnyFailedBoundary(overlayContentChildren(ovNode)) {
			ov.faultDismiss = faultDismissRetrying
		} else {
			ov.faultDismiss = faultDismissPending
		}
		t.markDirty(ovNode, dirtyReconcile)
	}
	if r.win != nil {
		r.win.wakeIfNeedsNextFrame()
	}
	if ov.spec.onDismiss != nil {
		r.invokeMarkedOverlayDismiss(t, ovNode, epoch)
		return
	}
	ov.dismissedEpoch = epoch
}

func (r *inputRouter) invokeOverlayDismissTarget(curTree *treeStore, ovNode *RenderNode, epoch uint64) {
	if ov := ovNode.overlayCold(); ov != nil && ov.faultActive {
		r.dismissFaultModal(curTree, ovNode, epoch)
		return
	}
	r.invokeMarkedOverlayDismiss(curTree, ovNode, epoch)
}

type outsideClickDismissPlan struct {
	targets              [maxActiveOverlays]NodeID
	count                int
	consumedOutside      bool
	suppressTriggerClick bool
}

func (r *inputRouter) planOutsideClickDismiss(t *treeStore, ev PointerEvent, capTargetID NodeID, epoch uint64) outsideClickDismissPlan {
	var plan outsideClickDismissPlan
	if t == nil || len(t.overlays) == 0 {
		return plan
	}
	hit := hitTestTree(t, ev.Position)
	if _, escapeCloseBtn := activeFaultEscapeCloseNode(t); escapeCloseBtn != nil && hit != nil && isSameLayerDescendantOrSelf(hit, escapeCloseBtn) {
		return plan
	}
	var hitOvBuf [maxActiveOverlays]NodeID
	hitOvs := walkOverlayAncestors(t, hit, &hitOvBuf)
	var capOvBuf [maxActiveOverlays]NodeID
	var capOvs []NodeID
	if capTargetID.Valid() {
		capOvs = walkOverlayAncestors(t, t.arena.resolve(capTargetID), &capOvBuf)
	}
	topModal := activeModalNode(t)
	outsideModal := topModal != nil && !slices.Contains(hitOvs, topModal.id) && !slices.Contains(capOvs, topModal.id)
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)
	anyConsume := false
	absorbedByModalChild := false
	checkTrigger := ev.Button == PointerButtonPrimary && hit != nil
	for _, ovID := range lifo {
		ovNode := t.arena.resolve(ovID)
		if !overlayMatchesOutsideClickDismiss(t, ovNode) {
			continue
		}
		if slices.Contains(hitOvs, ovID) || slices.Contains(capOvs, ovID) {
			continue
		}
		ov := ovNode.overlayCold()
		if topModal != nil && ovID == topModal.id && absorbedByModalChild {
			continue
		}
		if topModal != nil && ov.isAttachedChild() && ov.ownerModalID == topModal.id {
			absorbedByModalChild = true
		}
		if ov.spec.consumeOutsideClick {
			anyConsume = true
		}
		if checkTrigger {
			if trig := resolveOverlayTriggerNode(t, ovNode); trig != nil && isSameLayerDescendantOrSelf(hit, trig) {
				plan.suppressTriggerClick = true
			}
		}
		if ov.faultActive && faultDismissPhaseOf(t, ovNode) != faultDismissIdle {
			continue
		}
		if ov.dismissedEpoch != epoch && ov.dismissState == overlayDismissIdle {
			plan.targets[plan.count] = ovID
			plan.count++
		}
	}
	plan.consumedOutside = outsideModal || (anyConsume && !r.isContextMenuTrigger(ev))
	return plan
}

func (r *inputRouter) executeOverlayDismissPlan(targets []NodeID, epoch uint64) {
	t := r.tree()
	if t == nil || len(targets) == 0 {
		return
	}
	for _, ovID := range targets {
		if ov := t.arena.resolve(ovID).overlayCold(); ov != nil {
			ov.dismissState = overlayDismissReserved
		}
	}
	nextIdx := 0
	defer func() {
		if curTree := r.tree(); curTree != nil {
			for j := nextIdx; j < len(targets); j++ {
				releaseReservedOverlay(curTree.arena.resolve(targets[j]))
			}
		}
	}()
	for i, ovID := range targets {
		curTree := r.tree()
		if r.dismissDispatchAborted() || curTree == nil {
			break
		}
		ovNode := curTree.arena.resolve(ovID)
		if !overlayEligibleForOutsideClickDismiss(curTree, ovNode, epoch) {
			releaseReservedOverlay(ovNode)
			nextIdx = i + 1
			continue
		}
		ov := ovNode.overlayCold()
		if ov.dismissState != overlayDismissReserved {
			nextIdx = i + 1
			continue
		}
		nextIdx = i + 1
		ov.dismissState = overlayDismissIdle
		r.invokeOverlayDismissTarget(curTree, ovNode, epoch)
	}
}

func (r *inputRouter) dismissOverlaysOnPointerDown(ev PointerEvent, capTargetID NodeID, epoch uint64) (consumedOutside, suppressTriggerClick bool) {
	t := r.tree()
	plan := r.planOutsideClickDismiss(t, ev, capTargetID, epoch)
	if plan.count == 0 {
		return plan.consumedOutside, plan.suppressTriggerClick
	}
	r.executeOverlayDismissPlan(plan.targets[:plan.count], epoch)
	return plan.consumedOutside, plan.suppressTriggerClick
}

func (r *inputRouter) dismissOverlaysForActivation(t *treeStore, target *RenderNode, epoch uint64) (suppress bool) {
	if t == nil || target == nil || len(t.overlays) == 0 {
		return false
	}
	if _, escapeCloseBtn := activeFaultEscapeCloseNode(t); escapeCloseBtn != nil && isSameLayerDescendantOrSelf(target, escapeCloseBtn) {
		return false
	}
	var targetOvBuf [maxActiveOverlays]NodeID
	targetOvs := walkOverlayAncestors(t, target, &targetOvBuf)
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)
	var plan [maxActiveOverlays]NodeID
	planLen := 0
	for _, ovID := range lifo {
		ovNode := t.arena.resolve(ovID)
		if !overlayMatchesOutsideClickDismiss(t, ovNode) {
			continue
		}
		if slices.Contains(targetOvs, ovID) {
			continue
		}
		if trig := resolveOverlayTriggerNode(t, ovNode); trig != nil && isSameLayerDescendantOrSelf(target, trig) {
			suppress = true
		}
		ov := ovNode.overlayCold()
		if ov.faultActive && faultDismissPhaseOf(t, ovNode) != faultDismissIdle {
			continue
		}
		if ov.dismissedEpoch != epoch && ov.dismissState == overlayDismissIdle {
			plan[planLen] = ovID
			planLen++
		}
	}
	if planLen == 0 {
		return suppress
	}
	r.executeOverlayDismissPlan(plan[:planLen], epoch)
	return suppress
}

func topEscapeOverlay(t *treeStore, epoch uint64) (top *RenderNode, hasAnyEscape bool) {
	if t == nil || len(t.overlays) == 0 {
		return nil, false
	}
	topIdx := -1
	for idx, id := range t.overlays {
		ovNode := t.arena.resolve(id)
		if !overlayCanReceiveDismiss(t, ovNode) {
			continue
		}
		ov := ovNode.overlayCold()
		if !ov.spec.dismissOnEscape {
			continue
		}
		hasAnyEscape = true
		if top == nil || overlayHigherPriority(ovNode, top, idx, topIdx) {
			top = ovNode
			topIdx = idx
		}
	}
	if top != nil {
		ov := top.overlayCold()
		if ov.dismissedEpoch == epoch || ov.dismissState != overlayDismissIdle {
			return nil, true
		}
	}
	return top, hasAnyEscape
}

func (w *Window) dispatchFaultModalEscapePreempt(t *treeStore, ev KeyEvent, epoch uint64) bool {
	if ev.Key != KeyEscape || ev.Modifiers != ModifierNone {
		return false
	}
	topModal := activeModalNode(t)
	if topModal == nil {
		return false
	}
	ov := topModal.overlayCold()
	if ov == nil || !ov.faultActive {
		return false
	}
	if ev.Repeat {
		return true
	}
	w.input.escapeConsumedByOverlay = true
	if faultDismissPhaseOf(t, topModal) == faultDismissIdle && ov.dismissedEpoch != epoch && ov.dismissState == overlayDismissIdle {
		w.input.dismissFaultModal(t, topModal, epoch)
	}
	return true
}

func (w *Window) dispatchKeyL35OverlayEscape(t *treeStore, ev KeyEvent, epoch uint64) bool {
	if ev.Key != KeyEscape || ev.Modifiers != ModifierNone {
		return false
	}
	top, hasAny := topEscapeOverlay(t, epoch)
	if ev.Repeat {
		return w.input.escapeConsumedByOverlay || hasAny
	}
	if !hasAny {
		return false
	}
	w.input.escapeConsumedByOverlay = true
	if top != nil {
		w.input.invokeOverlayDismissTarget(t, top, epoch)
	}
	return true
}

func (w *Window) liveTree() *treeStore {
	if w == nil || w.closed || w.pipeline == nil {
		return nil
	}
	return w.pipeline.tree
}

func (w *Window) enqueueDeactivateDismissOverlays(epoch uint64) {
	t := w.liveTree()
	if t == nil || len(t.overlays) == 0 {
		return
	}
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)
	for _, id := range lifo {
		ovNode := t.arena.resolve(id)
		if !overlayEligibleForDeactivateDismiss(t, ovNode, epoch) {
			continue
		}
		ovID := id
		openSeq := ovNode.overlayCold().openSeq
		w.pipeline.enqueuePostEvent(func() {
			w.runDeactivateDismissOverlay(ovID, openSeq, epoch)
		})
	}
}

func (w *Window) runDeactivateDismissOverlay(ovID NodeID, openSeq uint64, epoch uint64) {
	curTree := w.liveTree()
	if curTree == nil {
		return
	}
	prevEpoch := w.input.pushActionEpoch(epoch)
	defer w.input.popActionEpoch(prevEpoch)
	ovNode := curTree.arena.resolve(ovID)
	if !overlayEligibleForDeactivateDismiss(curTree, ovNode, epoch) {
		return
	}
	if ovNode.overlayCold().openSeq != openSeq {
		return
	}
	w.input.invokeMarkedOverlayDismiss(curTree, ovNode, epoch)
}
