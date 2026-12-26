package core

import "slices"

type semanticInput struct {
	id       string
	targetID NodeID
	op       semActionMask
	value    string
}

func resolveCurrentSemanticTargetID(t *treeStore, id string) NodeID {
	if t == nil || id == "" {
		return 0
	}
	var nid NodeID
	if !t.ids.dirty {
		nid = t.ids.semNodeByID[id]
	} else if t.sem.tree != nil && t.sem.tree.byID != nil {
		if sn := t.sem.tree.byID[id]; sn != nil {
			nid = sn.nodeID
		}
	}
	if !nid.Valid() || t.arena.resolve(nid) == nil {
		return 0
	}
	return nid
}

func (w *Window) performSemanticAction(id, op, value string) bool {
	if !w.isVisibleActive() || id == "" {
		return false
	}
	mask, ok := parseSemanticActionOp(op)
	if !ok {
		return false
	}
	r := &w.input
	capturedID := resolveCurrentSemanticTargetID(w.pipeline.tree, id)
	ev := semanticInput{
		id:       id,
		targetID: capturedID,
		op:       mask,
		value:    value,
	}
	if !r.canAcceptSyncInput() {
		if !capturedID.Valid() {
			return false
		}
		r.enqueuePendingInput(pendingInput{kind: inputKindSemantic, semantic: ev})
		return false
	}
	executed, deferred := w.dispatchSemanticSync(ev)
	if deferred {
		return false
	}
	w.drainPendingInputsAtSafeExit()
	return executed
}

func (w *Window) dispatchSemanticSync(ev semanticInput) (executed, deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindSemantic, semantic: ev}
	if !w.prepareDiscreteInput(in) {
		return false, false
	}
	t := r.tree()
	if t == nil {
		return false, false
	}
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	// Three-state target identity check:
	// 1. !ev.targetID.Valid(): resolve and lock ev.targetID (or fail if absent/dead).
	// 2. ev.targetID.Valid() matching semNodeByID[ev.id] and alive: proceed.
	// 3. ev.targetID.Valid() mismatched or dead: reject without overwriting targetID.
	if !ev.targetID.Valid() {
		resolvedID := t.ids.semNodeByID[ev.id]
		if !resolvedID.Valid() || t.arena.resolve(resolvedID) == nil {
			return false, false
		}
		ev.targetID = resolvedID
	} else if t.ids.semNodeByID[ev.id] != ev.targetID || t.arena.resolve(ev.targetID) == nil {
		return false, false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		r.pushFrontPendingInput(pendingInput{kind: inputKindSemantic, semantic: ev})
		return false, true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		r.leaveInputDispatch()
		if r.dispatchDepth != 0 {
			return
		}
		if completed {
			w.flushPostEventsIfSafe()
			return
		}
		w.wakeIfPendingDeferredWork()
	}()
	epoch := r.nextActionEpoch()
	prevEpoch := r.pushActionEpoch(epoch)
	defer r.popActionEpoch(prevEpoch)

	executed = w.dispatchSemanticAction(ev.targetID, ev.op, ev.value, epoch)
	completed = true
	return executed, false
}

type semOverlayGateResult uint8

const (
	semGateProceed semOverlayGateResult = iota
	semGateCompleted
	semGateBlock
)

// semanticNodeBlockedByModal checks whether target is blocked by a modal
// overlay without mutating state or dismissing any non-modal overlay.
func semanticNodeBlockedByModal(t *treeStore, target *RenderNode) bool {
	if t == nil || target == nil {
		return false
	}
	if nodeBlockedByModalOverlay(t, target) {
		return true
	}
	if len(t.overlays) == 0 {
		return false
	}
	targetHost := enclosingOverlay(target)
	var targetOvBuf [maxActiveOverlays]NodeID
	targetOvs := walkOverlayAncestors(t, target, &targetOvBuf)
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)
	for _, ovID := range lifo {
		if targetHost != nil && ovID == targetHost.id {
			return false
		}
		if slices.Contains(targetOvs, ovID) {
			continue
		}
		ovNode := t.arena.resolve(ovID)
		ov := ovNode.overlayCold()
		if ov != nil && ov.state == overlayActive && ov.spec.modal {
			return true
		}
	}
	return false
}

func isSemanticExpandIdempotent(n *RenderNode, op semActionMask) bool {
	if (op != semActExpand && op != semActCollapse) || n == nil || n.cold == nil || n.cold.semantics == nil {
		return false
	}
	sp := &n.cold.semantics.spec
	return sp.hasExpanded && sp.expanded == (op == semActExpand)
}

func hasExplicitOnExpand(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.semantics != nil && n.cold.semantics.spec.onExpand != nil
}

func (w *Window) resolveSemanticOverlayGate(t *treeStore, target *RenderNode, op semActionMask, epoch uint64) semOverlayGateResult {
	if len(t.overlays) == 0 {
		return semGateProceed
	}
	var targetOvBuf [maxActiveOverlays]NodeID
	targetOvs := walkOverlayAncestors(t, target, &targetOvBuf)
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)

	var plan [maxActiveOverlays]NodeID
	planLen := 0
	skipSelfTrigger := op == semActCollapse && hasExplicitOnExpand(target)
	matchedSelfTrigger := false
	anyConsume := false

	for _, ovID := range lifo {
		if slices.Contains(targetOvs, ovID) {
			continue
		}
		ovNode := t.arena.resolve(ovID)
		if !overlayMatchesOutsideDismiss(t, ovNode) {
			continue
		}
		trig := resolveOverlayTriggerNode(t, ovNode)
		isSelfTrigger := trig != nil && isSameLayerDescendantOrSelf(target, trig)
		if isSelfTrigger && skipSelfTrigger {
			continue
		}
		ov := ovNode.overlayCold()
		if isSelfTrigger {
			matchedSelfTrigger = true
		}
		if ov.spec.consumeOutsideClick {
			anyConsume = true
		}
		if ov.dismissedEpoch != epoch && ov.dismissState == overlayDismissIdle {
			plan[planLen] = ovID
			planLen++
		}
	}

	r := &w.input
	if planLen > 0 {
		r.executeOverlayDismissPlan(plan[:planLen], epoch)
	}
	if r.dispatchRevoked() {
		return semGateBlock
	}
	if matchedSelfTrigger {
		const selfTriggerCompleteOps = semActActivate | semActToggle | semActCollapse
		if op&selfTriggerCompleteOps != 0 {
			return semGateCompleted
		}
		if op == semActExpand {
			return semGateBlock
		}
	}
	if anyConsume && op != semActContextMenu {
		return semGateBlock
	}
	return semGateProceed
}

func semanticNodeSupportsAction(n *RenderNode, op semActionMask) bool {
	if !semanticActionAllowed(n, op) {
		return false
	}
	role := exportSemanticRole(n)
	if role == RoleNone {
		role = RoleGroup
	}
	return computeNodeSemanticActions(n, role)&op != 0
}

func (w *Window) invokeSemanticActivate(t *treeStore, target *RenderNode) {
	if target.cold != nil && target.cold.semantics != nil && target.cold.semantics.spec.onActivate != nil {
		fn := target.cold.semantics.spec.onActivate
		w.input.withNodeEventCx(t, target, fn)
		return
	}
	w.input.activateNode(t, target)
}

func (w *Window) dispatchSemanticAction(targetID NodeID, op semActionMask, value string, epoch uint64) bool {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() {
		return false
	}
	target := t.arena.resolve(targetID)
	if !semanticNodeSupportsAction(target, op) || semanticNodeBlockedByModal(t, target) {
		return false
	}
	if isSemanticExpandIdempotent(target, op) {
		return true
	}
	switch w.resolveSemanticOverlayGate(t, target, op, epoch) {
	case semGateBlock:
		return false
	case semGateCompleted:
		return true
	case semGateProceed:
	default:
		return false
	}
	t = r.tree()
	if t == nil || r.dispatchRevoked() {
		return false
	}
	target = t.arena.resolve(targetID)
	if !semanticNodeSupportsAction(target, op) || semanticNodeBlockedByModal(t, target) {
		return false
	}
	return w.executeSemanticActionOp(t, target, op, value)
}

func (w *Window) executeSemanticActionOp(t *treeStore, target *RenderNode, op semActionMask, value string) bool {
	var spec *semanticsSpec
	if target.cold != nil && target.cold.semantics != nil {
		spec = &target.cold.semantics.spec
	}
	switch op {
	case semActActivate, semActToggle:
		w.invokeSemanticActivate(t, target)
		return true
	case semActFocus:
		if !canReceiveFocus(t, target) {
			return false
		}
		w.requestFocusNode(target.id)
		return true
	case semActSetValue:
		if spec == nil || spec.onSetValue == nil {
			return false
		}
		fn := spec.onSetValue
		w.input.withNodeEventCx(t, target, func(cx *Cx) { fn(cx, value) })
		return true
	case semActIncrement:
		if spec == nil || spec.onIncrement == nil {
			return false
		}
		fn := spec.onIncrement
		w.input.withNodeEventCx(t, target, fn)
		return true
	case semActDecrement:
		if spec == nil || spec.onDecrement == nil {
			return false
		}
		fn := spec.onDecrement
		w.input.withNodeEventCx(t, target, fn)
		return true
	case semActExpand, semActCollapse:
		if spec == nil || !spec.hasExpanded {
			return false
		}
		want := op == semActExpand
		if spec.expanded == want {
			return true
		}
		if spec.onExpand != nil {
			fn := spec.onExpand
			w.input.withNodeEventCx(t, target, func(cx *Cx) { fn(cx, want) })
			return true
		}
		w.invokeSemanticActivate(t, target)
		return true
	case semActContextMenu:
		var buf [nodeChainStackCap]NodeID
		chain := w.input.fillNodeChain(buf[:0], target)
		anchorRect := nodeVisibleRect(t, target)
		return w.input.dispatchContextMenu(chain, target.id, nil, ContextMenuSemantic, ModifierNone, anchorRect.Center())
	default:
		return false
	}
}
