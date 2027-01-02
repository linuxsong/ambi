package core

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type agentActOp uint8

const (
	agentOpActivate agentActOp = iota + 1
	agentOpFocus
	agentOpSetValue
	agentOpToggle
	agentOpScrollTo
	agentOpContextMenu
	agentOpSelect
	agentOpDeselect
	agentOpExpand
	agentOpCollapse
)

func parseAgentActOp(op string) (agentActOp, bool) {
	switch op {
	case "activate":
		return agentOpActivate, true
	case "focus":
		return agentOpFocus, true
	case "set_value":
		return agentOpSetValue, true
	case "toggle":
		return agentOpToggle, true
	case "scroll_to":
		return agentOpScrollTo, true
	case "context_menu":
		return agentOpContextMenu, true
	case "select":
		return agentOpSelect, true
	case "deselect":
		return agentOpDeselect, true
	case "expand":
		return agentOpExpand, true
	case "collapse":
		return agentOpCollapse, true
	default:
		return 0, false
	}
}

func (op agentActOp) toSemMask() semActionMask {
	switch op {
	case agentOpActivate:
		return semActActivate
	case agentOpFocus:
		return semActFocus
	case agentOpSetValue:
		return semActSetValue
	case agentOpToggle:
		return semActToggle
	case agentOpContextMenu:
		return semActContextMenu
	case agentOpSelect:
		return semActSelect
	case agentOpDeselect:
		return semActDeselect
	case agentOpExpand:
		return semActExpand
	case agentOpCollapse:
		return semActCollapse
	default:
		return 0
	}
}

func (op agentActOp) blockedByBusy() bool {
	return op != 0 && op != agentOpScrollTo && op != agentOpFocus && op != agentOpContextMenu
}

func (w *Window) effectiveAgentCap(reqGranted, reqHiddenMax uint8) uint8 {
	liveMax := corebridge.AgentCapRead
	liveHidden := corebridge.AgentCapRead
	if w != nil && w.app != nil {
		liveMax = mapCoreCapabilityToBridge(w.app.agentCfg.maxCap)
		liveHidden = mapCoreCapabilityToBridge(w.app.agentCfg.hiddenMaxCap)
	}
	eff := min(reqGranted, liveMax)
	if w != nil && w.hidden {
		eff = min(eff, min(reqHiddenMax, liveHidden))
	}
	return eff
}

func interactActivateCap(ic *interactCold) uint8 {
	if ic == nil {
		return corebridge.AgentCapInteract
	}
	need := corebridge.AgentCapInteract
	if ic.onClick != nil {
		need = corebridge.AgentCapMutate
	}
	if !isEmptyActionCall(ic.actionCall) {
		need = max(need, mapCoreCapabilityToBridge(ic.actionCall.actionCap()))
	}
	return need
}

func nodeActivateCap(target *RenderNode) uint8 {
	if target == nil || target.cold == nil {
		return corebridge.AgentCapInteract
	}
	if target.cold.semantics != nil && target.cold.semantics.spec.onActivate != nil {
		return corebridge.AgentCapMutate
	}
	return interactActivateCap(target.cold.interact)
}

// actNodeCap also consults the published node: a weakened secure declaration
// stays protected until the frame that carries it is published.
func actNodeCap(tree *treeStore, targetKey string, target *RenderNode, op agentActOp) uint8 {
	switch op {
	case agentOpSetValue:
		if editableIsSecure(target) {
			return corebridge.AgentCapSensitive
		}
		if tree != nil && tree.sem.tree != nil && target != nil {
			if sn, ok := tree.sem.tree.Find(targetKey); ok && sn.NodeID() == target.id && sn.Secure() {
				return corebridge.AgentCapSensitive
			}
		}
		return corebridge.AgentCapMutate
	case agentOpActivate, agentOpToggle:
		return nodeActivateCap(target)
	case agentOpExpand, agentOpCollapse:
		if target != nil && target.cold != nil && target.cold.semantics != nil && target.cold.semantics.spec.onExpand != nil {
			return corebridge.AgentCapInteract
		}
		return nodeActivateCap(target)
	default:
		return corebridge.AgentCapInteract
	}
}

func hasSameLayerScrollableAncestor(target *RenderNode) bool {
	if target == nil {
		return false
	}
	for cur := target.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable != 0 && cur.scrollCold() != nil {
			return true
		}
	}
	return false
}

func (w *Window) windowAgentPresentedTree() (*treeStore, *corebridge.AgentError) {
	if w == nil || w.closed || w.app == nil || !w.app.canAcceptWindow() || !w.hasPresentedFrame() || w.pipeline.tree == nil {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no presented window",
		}
	}
	return w.pipeline.tree, nil
}

func (w *Window) checkAgentWindowModalBlocker() *corebridge.AgentError {
	if w == nil || w.app == nil {
		return nil
	}
	st := w.modalBlock()
	if !st.blocked() {
		return nil
	}
	if st.blocker != nil {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "window is blocked by modal window " + windowAgentID(st.blocker.id),
		}
	}
	return &corebridge.AgentError{
		Code:    corebridge.AgentErrDisabled,
		Message: "window is blocked by modal file panel",
	}
}

func (w *Window) checkAgentActModalBlocker(req corebridge.AgentActRequest, effCap uint8) *corebridge.AgentError {
	modalErr := w.checkAgentWindowModalBlocker()
	if modalErr == nil {
		return nil
	}
	if needCap := w.busyActRequiredCap(req.Rev, req.Target, req.Op); needCap > effCap {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability " + agentCapName(needCap),
		}
	}
	return modalErr
}

func (w *Window) resolveAgentTarget(tree *treeStore, targetID string) (*RenderNode, *corebridge.AgentError) {
	if tree == nil || tree.sem.tree == nil {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no presented window",
		}
	}
	sn, ok := tree.sem.tree.Find(targetID)
	if !ok || !sn.NodeID().Valid() {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: w.noElementMessage(targetID),
		}
	}
	target := tree.arena.resolve(sn.NodeID())
	if target == nil || target.flags&flagDead != 0 {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: w.noElementMessage(targetID),
		}
	}
	return target, nil
}

func nodeDisabledOrBlockedForAgent(tree *treeStore, target *RenderNode) bool {
	return target.flags&(flagHidden|flagDisabled) != 0 ||
		nodeBlockedByOverlay(tree, target)
}

func semNodePhysDisabled(sn SemNode) bool {
	return sn.n != nil && sn.n.agentMeta&semAgentMetaPhysDisabled != 0
}

func agentActDisabled(op agentActOp, physDisabled, semDisabled bool) bool {
	return physDisabled || (op != agentOpFocus && semDisabled)
}

func (w *Window) presentedSemTree(tree *treeStore) *SemanticTree {
	if w.pipeline.producingFrame && tree.sem.preCommitTree != nil {
		return tree.sem.preCommitTree
	}
	return tree.sem.tree
}

func semNodeBlockedByOverlay(sn SemNode) bool {
	return sn.n.agentMeta&semAgentMetaBlockedByOverlay != 0
}

func semNodeActCap(sn SemNode, op agentActOp) uint8 {
	switch op {
	case agentOpSetValue:
		if sn.Secure() {
			return corebridge.AgentCapSensitive
		}
		return corebridge.AgentCapMutate
	case agentOpActivate, agentOpToggle:
		return (sn.n.agentMeta & semAgentMetaActivateCapMask) >> semAgentMetaActivateCapShift
	case agentOpExpand, agentOpCollapse:
		if sn.n.agentMeta&semAgentMetaHasOnExpand != 0 {
			return corebridge.AgentCapInteract
		}
		return (sn.n.agentMeta & semAgentMetaActivateCapMask) >> semAgentMetaActivateCapShift
	default:
		return corebridge.AgentCapInteract
	}
}

func (w *Window) busyActRequiredCap(rev uint64, target, opName string) uint8 {
	op, ok := parseAgentActOp(opName)
	if !ok {
		return corebridge.AgentCapInteract
	}
	needCap := corebridge.AgentCapInteract
	if op == agentOpSetValue {
		needCap = corebridge.AgentCapMutate
	}
	tree, aerr := w.windowAgentPresentedTree()
	if aerr != nil {
		return needCap
	}
	semTree := w.presentedSemTree(tree)
	if semTree == nil || rev != semTree.Rev() {
		return needCap
	}
	sn, found := semTree.Find(target)
	if !found || !sn.NodeID().Valid() || agentActDisabled(op, semNodePhysDisabled(sn), sn.Disabled()) || semNodeBlockedByOverlay(sn) {
		return needCap
	}
	return max(needCap, semNodeActCap(sn, op))
}

func (w *Window) semTreeDesyncedFromArena(tree *treeStore) bool {
	if tree.ids.dirty || tree.ids.rev != tree.sem.lastIDRev || tree.sem.dirty {
		return true
	}
	if !w.pipeline.render.visualStale {
		return false
	}
	root := tree.rootNode()
	return tree.hasDirtyOverlaySemantics() ||
		(root != nil && root.dirty&(dirtySemantics|subDirtySemantics) != 0)
}

func (w *Window) preflightAgentActSemOnly(
	tree *treeStore,
	req corebridge.AgentActRequest,
	op agentActOp,
	opOK bool,
	effCap uint8,
) *corebridge.AgentError {
	sn, ok := tree.sem.tree.Find(req.Target)
	if !ok || !sn.NodeID().Valid() {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: w.noElementMessage(req.Target),
		}
	}
	if agentActDisabled(op, semNodePhysDisabled(sn), sn.Disabled()) || semNodeBlockedByOverlay(sn) {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is disabled or blocked",
		}
	}
	needCap := semNodeActCap(sn, op)
	if needCap > effCap {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability " + agentCapName(needCap),
		}
	}
	if op.blockedByBusy() && sn.Busy() {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is busy",
		}
	}
	return validateAgentActStaticMask(req, op, opOK, sn.n.actionMask)
}

func (w *Window) preflightAgentAct(req corebridge.AgentActRequest, op agentActOp, opOK, allowSemOnly bool) (*RenderNode, *corebridge.AgentError) {
	tree, aerr := w.windowAgentPresentedTree()
	if aerr != nil {
		return nil, aerr
	}
	if tree.sem.tree == nil {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no presented window",
		}
	}
	effCap := w.effectiveAgentCap(req.GrantedCap, req.HiddenMaxCap)
	if effCap < corebridge.AgentCapInteract {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability interact",
		}
	}
	if modalErr := w.checkAgentActModalBlocker(req, effCap); modalErr != nil {
		return nil, modalErr
	}
	curRev := tree.sem.tree.Rev()
	if req.Rev != curRev {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrStale,
			Message: fmt.Sprintf("stale revision %d (current %d)", req.Rev, curRev),
		}
	}
	// When skipPaint advanced the arena without re-exporting sem.tree, validate
	// pre-flush strictly against immutable sem.tree metadata so stale NodeIDs
	// never dereference the mutated arena and raise spurious not_found/disabled.
	if allowSemOnly && w.semTreeDesyncedFromArena(tree) {
		return nil, w.preflightAgentActSemOnly(tree, req, op, opOK, effCap)
	}
	target, aerr := w.resolveAgentTarget(tree, req.Target)
	if aerr != nil {
		return nil, aerr
	}
	if agentActDisabled(op, target.flags&(flagHidden|flagDisabled) != 0, nodeSemDisabled(target)) || nodeBlockedByOverlay(tree, target) {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is disabled or blocked",
		}
	}
	needCap := actNodeCap(tree, req.Target, target, op)
	if needCap > effCap {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability " + agentCapName(needCap),
		}
	}
	if op.blockedByBusy() && target.cold != nil && target.cold.semantics != nil && target.cold.semantics.spec.busy {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is busy",
		}
	}
	if err := validateAgentActStatic(tree, target, req, op, opOK); err != nil {
		return nil, err
	}
	return target, nil
}

func validateAgentActStaticMask(
	req corebridge.AgentActRequest,
	op agentActOp,
	opOK bool,
	mask semActionMask,
) *corebridge.AgentError {
	if !opOK {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: "unknown op " + req.Op,
		}
	}
	if op == agentOpSetValue && !req.ValueIsString {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: "set_value requires a JSON string value",
		}
	}
	if op == agentOpScrollTo {
		return nil
	}
	if semVisibleActionMask(mask)&op.toSemMask() == 0 {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: "element " + req.Target + " does not support " + req.Op,
		}
	}
	return nil
}

func validateAgentActStatic(
	tree *treeStore,
	target *RenderNode,
	req corebridge.AgentActRequest,
	op agentActOp,
	opOK bool,
) *corebridge.AgentError {
	if !opOK || op == agentOpScrollTo || (op == agentOpSetValue && !req.ValueIsString) {
		return validateAgentActStaticMask(req, op, opOK, 0)
	}
	role := exportSemanticRole(target)
	if role == RoleNone {
		role = RoleGroup
	}
	return validateAgentActStaticMask(req, op, opOK, computeNodeSemanticActions(tree, target, role))
}

func (w *Window) hasLivePipeline() bool {
	return w != nil && !w.closed && w.pipeline != nil
}

func (w *Window) hasWindowFramePendingForAgent(prevExtQueueLen int) bool {
	if !w.hasLivePipeline() {
		return false
	}
	pipe := w.pipeline
	if pipe.hasUnsettledFrameWork() ||
		pipe.hasPendingLifecycleWork() ||
		w.hasDueOrPendingTimerWork() ||
		w.pendingInsets != nil ||
		w.input.canDrainPendingInputs() {
		return true
	}
	if w.app != nil {
		if w.app.hasPendingPostWork() || len(w.app.pendingImageUpdates) > 0 {
			return true
		}
		if w.app.extPostQueueLen() > prevExtQueueLen {
			return true
		}
	}
	return false
}

func (w *Window) nextGenAfterAgentExec(prevGen uint64, prevExtQueueLen int) uint64 {
	if !w.hasLivePipeline() {
		return 0
	}
	pipe := w.pipeline
	if pipe.frameGen > prevGen {
		return pipe.frameGen
	}
	if w.hasWindowFramePendingForAgent(prevExtQueueLen) {
		return pipe.frameGen + 1
	}
	return 0
}

func (w *Window) withAgentDispatchScope(fn func(epoch uint64)) {
	router := &w.input
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)

	router.enterAgentDispatch()
	epoch := router.nextActionEpoch()
	prevEpoch := router.pushActionEpoch(epoch)

	completed := false
	defer func() {
		router.popActionEpoch(prevEpoch)
		router.leaveInputDispatch()
		if router.dispatchDepth != 0 {
			return
		}
		if completed {
			w.flushPostEventsIfSafe()
			if w.app != nil {
				w.app.flushDirtyCursors()
			}
			w.wakeIfNeedsNextFrame()
			return
		}
		wakeOnUnwindSafe(w, w.app, true)
	}()

	fn(epoch)
	completed = true
}

func (w *Window) actForAgent(req corebridge.AgentActRequest) corebridge.AgentExecResult {
	if _, aerr := w.windowAgentPresentedTree(); aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}
	effCap := w.effectiveAgentCap(req.GrantedCap, req.HiddenMaxCap)
	if effCap < corebridge.AgentCapInteract {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability interact",
		}}
	}
	if modalErr := w.checkAgentActModalBlocker(req, effCap); modalErr != nil {
		return corebridge.AgentExecResult{Err: modalErr}
	}
	if w.isBusyForAgent() {
		if needCap := w.busyActRequiredCap(req.Rev, req.Target, req.Op); needCap > effCap {
			return corebridge.AgentExecResult{Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrDenied,
				Message: "requires capability " + agentCapName(needCap),
			}}
		}
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrFailed,
			Message: "window is busy",
		}}
	}
	op, opOK := parseAgentActOp(req.Op)
	if _, aerr := w.preflightAgentAct(req, op, opOK, true); aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}

	w.flushDiscreteInputForAgent()

	target, aerr := w.preflightAgentAct(req, op, opOK, false)
	if aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}
	prevGen := w.pipeline.frameGen
	prevExtQueueLen := w.app.extPostQueueLen()

	if op == agentOpScrollTo {
		if !hasSameLayerScrollableAncestor(target) {
			return corebridge.AgentExecResult{NextGen: 0, Executed: true}
		}
		w.enqueueScrollIntoView(target.id, ScrollOptions{})
		return corebridge.AgentExecResult{
			NextGen:  w.nextGenAfterAgentExec(prevGen, prevExtQueueLen),
			Executed: true,
		}
	}

	var status semanticActionStatus
	var dispatchErr error
	w.withAgentDispatchScope(func(epoch uint64) {
		status, dispatchErr = w.dispatchSemanticActionResult(target.id, op.toSemMask(), req.ValueString, epoch)
	})
	return w.mapSemanticActionStatus(req, status, dispatchErr, prevGen, prevExtQueueLen)
}

func (w *Window) mapSemanticActionStatus(
	req corebridge.AgentActRequest,
	status semanticActionStatus,
	dispatchErr error,
	prevGen uint64,
	prevExtQueueLen int,
) corebridge.AgentExecResult {
	if dispatchErr != nil {
		return corebridge.AgentExecResult{
			Executed: true,
			Err:      mapActionHandlerError(dispatchErr),
		}
	}
	switch status {
	case semActionOK:
		return corebridge.AgentExecResult{
			NextGen:  w.nextGenAfterAgentExec(prevGen, prevExtQueueLen),
			Executed: true,
		}
	case semActionNotFound:
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: w.noElementMessage(req.Target),
		}}
	case semActionDisabled:
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is disabled",
		}}
	case semActionBlockedByOverlay:
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is blocked by overlay",
		}}
	case semActionBlockedByComposition:
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "element " + req.Target + " is blocked by active IME composition",
		}}
	case semActionNotSupported:
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: "element " + req.Target + " does not support " + req.Op,
		}}
	case semActionInvalidValue:
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: "invalid value for " + req.Target,
		}}
	case semActionFilterReject:
		return corebridge.AgentExecResult{
			Executed: true,
			Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrFailed,
				Message: "value rejected by input filter",
			},
		}
	case semActionNotConsumed:
		return corebridge.AgentExecResult{
			Executed: true,
			Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrFailed,
				Message: "context_menu was not consumed",
			},
		}
	case semActionRevoked:
		return corebridge.AgentExecResult{
			Executed: true,
			Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrFailed,
				Message: "dispatch was revoked",
			},
		}
	default:
		return corebridge.AgentExecResult{
			Executed: true,
			Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrFailed,
				Message: "semantic action failed",
			},
		}
	}
}

func (w *Window) preflightAgentInvoke(req corebridge.AgentInvokeRequest, allowMissing bool) (*actionMeta, *corebridge.AgentError) {
	if _, aerr := w.windowAgentPresentedTree(); aerr != nil {
		return nil, aerr
	}
	meta := w.app.activeActionMeta(req.Action)
	if meta == nil {
		if allowMissing {
			if modalErr := w.checkAgentWindowModalBlocker(); modalErr != nil {
				return nil, modalErr
			}
			return nil, nil
		}
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no action " + req.Action,
		}
	}
	needCap := mapCoreCapabilityToBridge(meta.cap)
	effCap := w.effectiveAgentCap(req.GrantedCap, req.HiddenMaxCap)
	if needCap > effCap {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability " + agentCapName(needCap),
		}
	}
	if modalErr := w.checkAgentWindowModalBlocker(); modalErr != nil {
		return nil, modalErr
	}
	return meta, nil
}

func (w *Window) invokeForAgent(req corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
	if _, aerr := w.preflightAgentInvoke(req, true); aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}
	if w.isBusyForAgent() {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrFailed,
			Message: "window is busy",
		}}
	}

	w.flushDiscreteInputForAgent()

	meta, aerr := w.preflightAgentInvoke(req, false)
	if aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}
	tree := w.pipeline.tree
	var explicitFromID NodeID
	if req.Target != "" {
		target, targetErr := w.resolveAgentTarget(tree, req.Target)
		if targetErr != nil {
			return corebridge.AgentExecResult{Err: targetErr}
		}
		if nodeDisabledOrBlockedForAgent(tree, target) || nodeSemDisabled(target) {
			return corebridge.AgentExecResult{Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrDisabled,
				Message: "element " + req.Target + " is disabled or blocked",
			}}
		}
		explicitFromID = target.id
	}
	call, aerr := decodeAgentActionCall(meta, req.Arg, req.DecodeArg)
	if aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}

	prevGen := w.pipeline.frameGen
	prevExtQueueLen := w.app.extPostQueueLen()

	var handled bool
	var dispatchErr error
	w.withAgentDispatchScope(func(uint64) {
		fromID := explicitFromID
		if !fromID.Valid() {
			fromID = w.focusedKeyOriginID()
		}
		handled, dispatchErr = w.dispatchIndirectInScopeMode(fromID, call, activeModalNode(w.input.tree()), true)
	})
	return w.mapInvokeDispatchResult(handled, dispatchErr, prevGen, prevExtQueueLen)
}

func (w *Window) mapInvokeDispatchResult(
	handled bool,
	dispatchErr error,
	prevGen uint64,
	prevExtQueueLen int,
) corebridge.AgentExecResult {
	if handled {
		if dispatchErr == nil {
			return corebridge.AgentExecResult{
				NextGen:  w.nextGenAfterAgentExec(prevGen, prevExtQueueLen),
				Executed: true,
			}
		}
		return corebridge.AgentExecResult{
			Executed: true,
			Err:      mapActionHandlerError(dispatchErr),
		}
	}
	if errors.Is(dispatchErr, errModalBlockedAction) || errors.Is(dispatchErr, errSemDisabledAction) {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: dispatchErr.Error(),
		}}
	}
	if _, ok := errors.AsType[ErrNoHandler](dispatchErr); ok {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: dispatchErr.Error(),
		}}
	}
	if dispatchErr == nil {
		return corebridge.AgentExecResult{
			Executed: true,
			Err: &corebridge.AgentError{
				Code:    corebridge.AgentErrFailed,
				Message: "dispatch was revoked",
			},
		}
	}
	return corebridge.AgentExecResult{Err: mapActionHandlerError(dispatchErr)}
}
