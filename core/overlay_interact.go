package core

import "slices"

// nodeBlockedByModalOverlay is the M1.3b-2c modal blocking gate hook (WO10-P1).
// Modal overlays remain fail-closed in M1.3b-2b, so no active modal can exist yet.
func nodeBlockedByModalOverlay(_ *treeStore, _ *RenderNode) bool {
	return false
}

func isOverlayHostCandidate(t *treeStore, ovNode *RenderNode) bool {
	return t != nil && ovNode != nil && ovNode.isOverlayHost()
}

func isOverlayInteractive(t *treeStore, ovNode *RenderNode) bool {
	if !isOverlayHostCandidate(t, ovNode) {
		return false
	}
	if ovNode.flags&(flagDead|flagHidden|flagDisabled) != 0 || nodeBlockedByOverlay(ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov != nil && ov.state == overlayActive
}

func overlayCanReceiveDismiss(t *treeStore, ovNode *RenderNode) bool {
	if !isOverlayHostCandidate(t, ovNode) {
		return false
	}
	if ovNode.flags&(flagDead|flagHidden|flagDisabled) != 0 || nodeBlockedByModalOverlay(t, ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov != nil && ov.state == overlayActive && ov.spec.onDismiss != nil
}

func overlayEligibleForOutsideDismiss(t *treeStore, ovNode *RenderNode, epoch uint64) bool {
	if !overlayCanReceiveDismiss(t, ovNode) {
		return false
	}
	ov := ovNode.overlayCold()
	return ov.spec.dismissOnOutsideClick && !ov.spec.modal && ov.dismissedEpoch != epoch
}

// overlayHigherPriority defines the single strict weak ordering shared across
// LIFO dismiss dispatch, Escape target selection, and overlay focus stack order:
// modal layers first, then higher openSeq, then higher declaration index.
func overlayHigherPriority(a, b *RenderNode, idxA, idxB int) bool {
	ovA, ovB := a.overlayCold(), b.overlayCold()
	modalA := ovA != nil && ovA.spec.modal
	modalB := ovB != nil && ovB.spec.modal
	if modalA != modalB {
		return modalA
	}
	var seqA, seqB uint64
	if ovA != nil {
		seqA = ovA.openSeq
	}
	if ovB != nil {
		seqB = ovB.openSeq
	}
	if seqA != seqB {
		return seqA > seqB
	}
	return idxA > idxB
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

func resolveTriggerTargetNode(t *treeStore, triggerRef *Ref, triggerNode NodeID, excludeOverlay *RenderNode) *RenderNode {
	if t == nil {
		return nil
	}
	var targetID NodeID
	if triggerRef != nil {
		targetID = t.refs[triggerRef]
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

func resolveOverlayTriggerNode(t *treeStore, ovNode *RenderNode) *RenderNode {
	if t == nil || ovNode == nil {
		return nil
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return nil
	}
	return resolveTriggerTargetNode(t, ov.spec.triggerRef, ov.spec.triggerNode, ovNode)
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
// overlay, anchorHostOverlay, and Trigger's enclosing overlay.
func walkOverlayAncestors(t *treeStore, start *RenderNode, dst *[maxActiveOverlays]NodeID) []NodeID {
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
		if ov := curOv.overlayCold(); ov != nil && ov.anchorHostOverlay.Valid() {
			n = appendUniqueLiveOverlay(t, dst, n, ov.anchorHostOverlay)
		}
		if trig := resolveOverlayTriggerNode(t, curOv); trig != nil {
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

func (r *inputRouter) currentActionEpoch() uint64 {
	if r.activeActionEpoch != 0 {
		return r.activeActionEpoch
	}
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

func (r *inputRouter) overlayDismissLeftTreeClean(commitGenBefore uint64) bool {
	if r == nil || r.win == nil || r.win.closed || r.win.pipeline == nil || r.win.app == nil {
		return false
	}
	if r.commitGen != commitGenBefore {
		return false
	}
	w := r.win
	return !w.hasLogicalWorkForDiscreteFlush() &&
		!w.app.hasPendingPostWork() &&
		!w.app.hasPendingExternalPostOrDraining()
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

type outsideClickDismissPlan struct {
	targets              [maxActiveOverlays]NodeID
	count                int
	consumedOutside      bool
	suppressTriggerClick bool
	cause                overlayDismissCause
}

func (r *inputRouter) planOutsideClickDismiss(t *treeStore, ev PointerEvent, capTargetID NodeID, epoch uint64) outsideClickDismissPlan {
	var plan outsideClickDismissPlan
	if t == nil || len(t.overlays) == 0 {
		return plan
	}
	hit := hitTestTree(t, ev.Position)
	var hitOvBuf [maxActiveOverlays]NodeID
	hitOvs := walkOverlayAncestors(t, hit, &hitOvBuf)
	var capOvBuf [maxActiveOverlays]NodeID
	var capOvs []NodeID
	if capTargetID.Valid() {
		capOvs = walkOverlayAncestors(t, t.arena.resolve(capTargetID), &capOvBuf)
	}
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)
	anyConsume := false
	checkTrigger := ev.Button == PointerButtonPrimary && hit != nil
	for _, ovID := range lifo {
		ovNode := t.arena.resolve(ovID)
		if !overlayEligibleForOutsideDismiss(t, ovNode, epoch) {
			continue
		}
		if slices.Contains(hitOvs, ovID) || slices.Contains(capOvs, ovID) {
			continue
		}
		plan.targets[plan.count] = ovID
		plan.count++
		if ovNode.overlayCold().spec.consumeOutsideClick {
			anyConsume = true
		}
		if checkTrigger {
			if trig := resolveOverlayTriggerNode(t, ovNode); trig != nil && isSameLayerDescendantOrSelf(hit, trig) {
				plan.suppressTriggerClick = true
			}
		}
	}
	if plan.count == 0 {
		return plan
	}
	plan.consumedOutside = anyConsume && !r.isContextMenuTrigger(ev)
	if plan.consumedOutside {
		plan.cause = overlayDismissPointerConsume
	} else {
		plan.cause = overlayDismissPointerPassthrough
	}
	return plan
}

func (r *inputRouter) dismissOverlaysOnPointerDown(ev PointerEvent, capTargetID NodeID, epoch uint64) (consumedOutside, suppressTriggerClick bool) {
	t := r.tree()
	plan := r.planOutsideClickDismiss(t, ev, capTargetID, epoch)
	if plan.count == 0 {
		return false, false
	}
	// Pre-stamp every planned target with the unified cause before running the
	// first callback so a synchronous Frame() closing a sibling overlay inside
	// an earlier OnDismiss still observes the accurate outside-click cause.
	for _, ovID := range plan.targets[:plan.count] {
		r.win.markOverlayDismissCause(ovID, plan.cause, epoch)
	}
	for i, ovID := range plan.targets[:plan.count] {
		if r.dismissDispatchAborted() {
			r.win.resetOverlayDismissCauses(plan.targets[i:plan.count], epoch)
			break
		}
		curTree := r.tree()
		if curTree == nil {
			r.win.resetOverlayDismissCauses(plan.targets[i:plan.count], epoch)
			break
		}
		ovNode := curTree.arena.resolve(ovID)
		if !overlayEligibleForOutsideDismiss(curTree, ovNode, epoch) {
			ids := [1]NodeID{ovID}
			r.win.resetOverlayDismissCauses(ids[:], epoch)
			continue
		}
		iterCommitGen := r.commitGen
		ov := ovNode.overlayCold()
		ov.dismissedEpoch = epoch
		r.invokeOverlayDismiss(curTree, ovNode, ov.spec.onDismiss)
		if r.overlayDismissLeftTreeClean(iterCommitGen) {
			ids := [1]NodeID{ovID}
			r.win.resetOverlayDismissCauses(ids[:], epoch)
		}
	}
	return plan.consumedOutside, plan.suppressTriggerClick
}

func (r *inputRouter) dismissOverlaysForActivation(t *treeStore, target *RenderNode, epoch uint64) (suppress bool) {
	if t == nil || target == nil || len(t.overlays) == 0 {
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
		if !overlayEligibleForOutsideDismiss(t, ovNode, epoch) {
			continue
		}
		if slices.Contains(targetOvs, ovID) {
			continue
		}
		plan[planLen] = ovID
		planLen++
		if trig := resolveOverlayTriggerNode(t, ovNode); trig != nil && isSameLayerDescendantOrSelf(target, trig) {
			suppress = true
		}
	}
	if planLen == 0 {
		return false
	}
	for _, ovID := range plan[:planLen] {
		if r.dismissDispatchAborted() {
			break
		}
		curTree := r.tree()
		if curTree == nil {
			break
		}
		ovNode := curTree.arena.resolve(ovID)
		if !overlayEligibleForOutsideDismiss(curTree, ovNode, epoch) {
			continue
		}
		iterCommitGen := r.commitGen
		ov := ovNode.overlayCold()
		ov.dismissedEpoch = epoch
		r.win.markOverlayDismissCause(ovID, overlayDismissActivation, epoch)
		r.invokeOverlayDismiss(curTree, ovNode, ov.spec.onDismiss)
		if r.overlayDismissLeftTreeClean(iterCommitGen) {
			ids := [1]NodeID{ovID}
			r.win.resetOverlayDismissCauses(ids[:], epoch)
		}
	}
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
		if ov.dismissedEpoch == epoch {
			continue
		}
		if top == nil || overlayHigherPriority(ovNode, top, idx, topIdx) {
			top = ovNode
			topIdx = idx
		}
	}
	return top, hasAnyEscape
}

func (w *Window) dispatchKeyL35OverlayEscape(t *treeStore, ev KeyEvent, epoch uint64) bool {
	if ev.Key != KeyEscape || ev.Modifiers != ModifierNone {
		return false
	}
	top, hasAny := topEscapeOverlay(t, epoch)
	if ev.Repeat {
		return w.input.escapeConsumedByOverlay || hasAny
	}
	if top == nil {
		return hasAny
	}
	w.input.escapeConsumedByOverlay = true
	commitGenBefore := w.input.commitGen
	ov := top.overlayCold()
	ov.dismissedEpoch = epoch
	w.markOverlayDismissCause(top.id, overlayDismissEscape, epoch)
	w.input.invokeOverlayDismiss(t, top, ov.spec.onDismiss)
	if w.input.overlayDismissLeftTreeClean(commitGenBefore) {
		ids := [1]NodeID{top.id}
		w.resetOverlayDismissCauses(ids[:], epoch)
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
		if !overlayEligibleForOutsideDismiss(t, ovNode, epoch) {
			continue
		}
		ovID := id
		w.pipeline.enqueuePostEvent(func() {
			w.runDeactivateDismissOverlay(ovID, epoch)
		})
	}
}

func (w *Window) runDeactivateDismissOverlay(ovID NodeID, epoch uint64) {
	curTree := w.liveTree()
	if curTree == nil {
		return
	}
	prevEpoch := w.input.pushActionEpoch(epoch)
	defer w.input.popActionEpoch(prevEpoch)
	ovNode := curTree.arena.resolve(ovID)
	if !overlayEligibleForOutsideDismiss(curTree, ovNode, epoch) {
		return
	}
	commitGenBefore := w.input.commitGen
	ov := ovNode.overlayCold()
	ov.dismissedEpoch = epoch
	w.markOverlayDismissCause(ovID, overlayDismissDeactivate, epoch)
	w.input.invokeOverlayDismiss(curTree, ovNode, ov.spec.onDismiss)
	if w.input.overlayDismissLeftTreeClean(commitGenBefore) {
		ids := [1]NodeID{ovID}
		w.resetOverlayDismissCauses(ids[:], epoch)
	}
}
