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

func (w *Window) resolveSemanticOverlayGate(t *treeStore, target *RenderNode, op semActionMask, epoch uint64) bool {
	if nodeBlockedByModalOverlay(t, target) {
		return false
	}
	if len(t.overlays) == 0 {
		return true
	}
	targetHost := enclosingOverlay(target)
	var targetOvBuf [maxActiveOverlays]NodeID
	targetOvs := walkOverlayAncestors(t, target, &targetOvBuf)
	var lifoBuf [maxActiveOverlays]NodeID
	lifo := collectActiveOverlaysLIFO(t, &lifoBuf)

	var plan [maxActiveOverlays]NodeID
	planLen := 0
	seenTargetHost := false
	anyConsume := false
	suppressTrigger := false

	for _, ovID := range lifo {
		if targetHost != nil && ovID == targetHost.id {
			seenTargetHost = true
		}
		if slices.Contains(targetOvs, ovID) {
			continue
		}
		ovNode := t.arena.resolve(ovID)
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		if !seenTargetHost && ov.spec.modal {
			return false
		}
		if !overlayMatchesOutsideDismiss(t, ovNode) {
			continue
		}
		if ov.spec.consumeOutsideClick {
			anyConsume = true
		}
		if trig := resolveOverlayTriggerNode(t, ovNode); trig != nil && isSameLayerDescendantOrSelf(target, trig) {
			suppressTrigger = true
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
		return false
	}
	if anyConsume && op != semActContextMenu {
		return false
	}
	const triggerSuppressOps = semActActivate | semActToggle | semActExpand | semActCollapse
	if suppressTrigger && op&triggerSuppressOps != 0 {
		return false
	}
	return true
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
	if !semanticNodeSupportsAction(target, op) {
		return false
	}
	if !w.resolveSemanticOverlayGate(t, target, op, epoch) {
		return false
	}
	t = r.tree()
	if t == nil || r.dispatchRevoked() {
		return false
	}
	target = t.arena.resolve(targetID)
	if !semanticNodeSupportsAction(target, op) {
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
		anchorRect := nodeVisibleRect(target)
		return w.input.dispatchContextMenu(chain, target.id, nil, ContextMenuSemantic, ModifierNone, anchorRect.Center())
	default:
		return false
	}
}
