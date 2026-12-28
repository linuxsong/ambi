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
		w.finishInputDispatch(completed)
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

type semanticActionStatus uint8

const (
	semActionFailed semanticActionStatus = iota
	semActionOK
	semActionRevoked
	semActionNotFound
	semActionDisabled
	semActionBlockedByOverlay
	semActionNotSupported
	semActionInvalidValue
	semActionFilterReject
	semActionNotConsumed
)

// semanticNodeBlockedByModal checks whether target is blocked by the active
// topmost modal overlay without mutating state or dismissing any overlay.
func semanticNodeBlockedByModal(t *treeStore, target *RenderNode) bool {
	return nodeBlockedByModalOverlay(t, target)
}

func isSemanticExpandIdempotent(n *RenderNode, op semActionMask) bool {
	if (op != semActExpand && op != semActCollapse) || n == nil || n.cold == nil || n.cold.semantics == nil {
		return false
	}
	sp := &n.cold.semantics.spec
	return sp.hasExpanded && sp.expanded == (op == semActExpand)
}

func isSemanticSelectIdempotent(n *RenderNode, op semActionMask) bool {
	if (op != semActSelect && op != semActDeselect) || n == nil || n.cold == nil || n.cold.semantics == nil {
		return false
	}
	return n.cold.semantics.spec.selected == (op == semActSelect)
}

func hasExplicitOnExpand(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.semantics != nil && n.cold.semantics.spec.onExpand != nil
}

func (w *Window) resolveSemanticOverlayGate(t *treeStore, target *RenderNode, op semActionMask, epoch uint64) semOverlayGateResult {
	if len(t.overlays) == 0 {
		return semGateProceed
	}
	if _, escapeCloseBtn := activeFaultEscapeCloseNode(t); escapeCloseBtn != nil && isSameLayerDescendantOrSelf(target, escapeCloseBtn) {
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
		if !overlayMatchesOutsideClickDismiss(t, ovNode) {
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

func (w *Window) invokeSemanticActivate(t *treeStore, target *RenderNode) {
	if target.cold != nil && target.cold.semantics != nil && target.cold.semantics.spec.onActivate != nil {
		fn := target.cold.semantics.spec.onActivate
		w.input.withNodeEventCx(t, target, fn)
		return
	}
	w.input.activateNode(t, target)
}

func checkSemanticActionEligibility(t *treeStore, target *RenderNode, op semActionMask) semanticActionStatus {
	if target == nil || target.flags&flagDead != 0 {
		return semActionNotFound
	}
	if semanticNodeBlockedByModal(t, target) || nodeBlockedByOverlay(t, target) {
		return semActionBlockedByOverlay
	}
	if target.flags&(flagHidden|flagDisabled) != 0 {
		return semActionDisabled
	}
	if !semanticActionAllowed(t, target, op) {
		if target.cold != nil && target.cold.semantics != nil && target.cold.semantics.spec.busy {
			if op&(semActActivate|semActToggle|semActSetValue|semActIncrement|semActDecrement|semActExpand|semActCollapse|semActSelect|semActDeselect) != 0 {
				return semActionDisabled
			}
		}
		return semActionNotSupported
	}
	role := exportSemanticRole(target)
	if role == RoleNone {
		role = RoleGroup
	}
	if computeNodeSemanticActions(t, target, role)&op == 0 {
		return semActionNotSupported
	}
	return semActionOK
}

func (w *Window) dispatchSemanticAction(targetID NodeID, op semActionMask, value string, epoch uint64) bool {
	return w.dispatchSemanticActionResult(targetID, op, value, epoch) == semActionOK
}

func (w *Window) dispatchSemanticActionResult(targetID NodeID, op semActionMask, value string, epoch uint64) semanticActionStatus {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() {
		return semActionRevoked
	}
	target := t.arena.resolve(targetID)
	if st := checkSemanticActionEligibility(t, target, op); st != semActionOK {
		return st
	}
	if isSemanticExpandIdempotent(target, op) || isSemanticSelectIdempotent(target, op) {
		return semActionOK
	}
	switch w.resolveSemanticOverlayGate(t, target, op, epoch) {
	case semGateBlock:
		if r.dispatchRevoked() {
			return semActionRevoked
		}
		return semActionBlockedByOverlay
	case semGateCompleted:
		return semActionOK
	case semGateProceed:
	default:
		return semActionFailed
	}
	t = r.tree()
	if t == nil || r.dispatchRevoked() {
		return semActionRevoked
	}
	target = t.arena.resolve(targetID)
	if st := checkSemanticActionEligibility(t, target, op); st != semActionOK {
		return st
	}
	return w.executeSemanticActionOpResult(t, target, op, value)
}

func (w *Window) executeSemanticActionOpResult(t *treeStore, target *RenderNode, op semActionMask, value string) semanticActionStatus {
	var spec *semanticsSpec
	if target.cold != nil && target.cold.semantics != nil {
		spec = &target.cold.semantics.spec
	}
	switch op {
	case semActActivate, semActToggle:
		w.invokeSemanticActivate(t, target)
		return semActionOK
	case semActFocus:
		if !canReceiveFocus(t, target) {
			return semActionDisabled
		}
		w.requestFocusNode(target.id)
		return semActionOK
	case semActSetValue:
		if spec != nil && spec.onSetValue != nil {
			fn := spec.onSetValue
			w.input.withNodeEventCx(t, target, func(cx *Cx) { fn(cx, value) })
			return semActionOK
		}
		if !nodeEditableWritable(target) {
			return semActionNotSupported
		}
		ec := editableColdOf(target)
		rng := TextRange{Start: 0, End: len(ec.state.text)}
		handled, accepted, err := w.applyEditableEditResult(t, target.id, rng, value, editMergeNone)
		if !handled {
			return semActionNotSupported
		}
		if err != nil {
			w.reportWindowError(err)
			return semActionInvalidValue
		}
		if !accepted {
			return semActionFilterReject
		}
		return semActionOK
	case semActIncrement:
		if spec == nil || spec.onIncrement == nil {
			return semActionNotSupported
		}
		fn := spec.onIncrement
		w.input.withNodeEventCx(t, target, fn)
		return semActionOK
	case semActDecrement:
		if spec == nil || spec.onDecrement == nil {
			return semActionNotSupported
		}
		fn := spec.onDecrement
		w.input.withNodeEventCx(t, target, fn)
		return semActionOK
	case semActExpand, semActCollapse:
		if spec == nil || !spec.hasExpanded {
			return semActionNotSupported
		}
		want := op == semActExpand
		if spec.expanded == want {
			return semActionOK
		}
		if spec.onExpand != nil {
			fn := spec.onExpand
			w.input.withNodeEventCx(t, target, func(cx *Cx) { fn(cx, want) })
			return semActionOK
		}
		w.invokeSemanticActivate(t, target)
		return semActionOK
	case semActSelect, semActDeselect:
		if spec == nil || spec.onSelect == nil {
			return semActionNotSupported
		}
		if op == semActDeselect && !nodeInMultiselectableContainer(target) {
			return semActionNotSupported
		}
		if isSemanticSelectIdempotent(target, op) {
			return semActionOK
		}
		fn := spec.onSelect
		want := op == semActSelect
		w.input.withNodeEventCx(t, target, func(cx *Cx) { fn(cx, want) })
		return semActionOK
	case semActContextMenu:
		var buf [nodeChainStackCap]NodeID
		chain := w.input.fillNodeChain(buf[:0], target)
		anchorRect := nodeVisibleRect(t, target)
		if w.input.dispatchContextMenu(chain, target.id, nil, ContextMenuSemantic, ModifierNone, anchorRect.Center()) {
			return semActionOK
		}
		if w.input.dispatchRevoked() {
			return semActionRevoked
		}
		return semActionNotConsumed
	default:
		return semActionNotSupported
	}
}
