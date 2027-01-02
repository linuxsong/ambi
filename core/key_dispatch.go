package core

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
)

var (
	errInvalidActionCall  = fmt.Errorf("core: invalid action call: %w", ErrInvalidInput)
	errModalBlockedAction = errors.New("core: action is not available while a modal dialog is shown")
	errSemDisabledAction  = errors.New("core: action target is semantically disabled")
)

func (r *inputRouter) inActiveDispatchRevoked() bool {
	return r.dispatchDepth > 0 && r.dispatchRevoked()
}

func (r *inputRouter) withNodeEventCx(t *treeStore, n *RenderNode, fn func(*Cx)) {
	cx, depth := r.pushEventCx(t, n, r.eventNow())
	defer r.popEventCx(depth)
	fn(cx)
}

func nodeEligibleForActionHandler(n *RenderNode) bool {
	return n != nil && n.flags&(flagDead|flagHidden|flagDisabled) == 0
}

func nodeEligibleForKeyInput(t *treeStore, n *RenderNode) bool {
	return nodeEligibleForActionHandler(n) && !nodeBlockedByOverlay(t, n)
}

func (r *inputRouter) resolveLiveKeyTarget(id NodeID) *RenderNode {
	if r.dispatchRevoked() || !id.Valid() {
		return nil
	}
	t := r.tree()
	if t == nil {
		return nil
	}
	n := t.arena.resolve(id)
	if !nodeEligibleForKeyInput(t, n) {
		return nil
	}
	return n
}

func unfocusedOverlayOrigin(t *treeStore, ovNode *RenderNode) *RenderNode {
	if ovNode == nil {
		return nil
	}
	if vis := firstVisibleOverlayContentNode(ovNode); vis != nil && nodeEligibleForKeyInput(t, vis) {
		return vis
	}
	if closeBtn := overlayFaultCloseChild(ovNode); closeBtn != nil && nodeEligibleForKeyInput(t, closeBtn) {
		return closeBtn
	}
	if nodeEligibleForKeyInput(t, ovNode) {
		return ovNode
	}
	return nil
}

func unfocusedDocRootOrigin(t *treeStore) *RenderNode {
	if t == nil {
		return nil
	}
	cur := t.rootNode()
	if !nodeEligibleForKeyInput(t, cur) {
		return nil
	}
	for cur.isTransparentHost() && len(cur.children) == 1 && nodeEligibleForKeyInput(t, cur.children[0]) {
		cur = cur.children[0]
	}
	return cur
}

func unfocusedBaseOrigin(t *treeStore) *RenderNode {
	if topModal := activeModalNode(t); topModal != nil {
		return unfocusedOverlayOrigin(t, topModal)
	}
	return unfocusedDocRootOrigin(t)
}

func collectInteractiveTopOverlaysLIFO(t *treeStore, dst *[maxActiveOverlays]NodeID) []NodeID {
	tops := dst[:0]
	if t == nil {
		return tops
	}
	for _, ovID := range slices.Backward(t.overlays) {
		ovNode := t.arena.resolve(ovID)
		ov := ovNode.overlayCold()
		if ov != nil && ov.spec.layer == OverlayLayerTop && isOverlayInteractive(t, ovNode) {
			tops = append(tops, ovID)
		}
	}
	return tops
}

func (r *inputRouter) invokeNodeKeyDown(t *treeStore, n *RenderNode, ev KeyEvent) bool {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	onKeyDown := ic.onKeyDown
	wraps := ic.wrapKeyDowns
	if onKeyDown == nil && len(wraps) == 0 {
		return false
	}
	ev.Target = n.id
	consumed := false
	r.withNodeEventCx(t, n, func(cx *Cx) {
		if onKeyDown != nil && onKeyDown(cx, ev) {
			consumed = true
			return
		}
		for _, fn := range slices.Backward(wraps) {
			if r.dispatchRevoked() {
				return
			}
			if fn != nil && fn(cx, ev) {
				consumed = true
				return
			}
		}
	})
	return consumed
}

func keyActivatable(t *treeStore, n *RenderNode) bool {
	if !isTabStop(t, n) || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	return ic.onClick != nil || !isEmptyActionCall(ic.actionCall)
}

type activationFocusPolicy uint8

const (
	activationFocusAny activationFocusPolicy = iota
	activationFocusRequired
	activationFocusRef
)

func focusExclusionSources(n *RenderNode) (explicit, preserve bool) {
	for cur := n; cur != nil; cur = cur.parentPtr {
		explicit = explicit || cur.flags&flagOwnFocusExcluded != 0
		if !cur.isOverlayHost() {
			continue
		}
		ov := cur.overlayCold()
		if ov == nil {
			continue
		}
		preserve = preserve || ov.spec.preserveFocus
		if ov.spec.modal {
			return explicit, preserve
		}
	}
	return explicit, preserve
}

func nodeInPreserveFocus(n *RenderNode) bool {
	_, preserve := focusExclusionSources(n)
	return preserve
}

func nodeEligibleForActivation(t *treeStore, n *RenderNode, policy activationFocusPolicy) bool {
	if !nodeEligibleForKeyInput(t, n) || nodeActivationBlocked(n) {
		return false
	}
	if n.flags&flagFocusExcluded == 0 || policy == activationFocusAny {
		return true
	}
	if policy != activationFocusRef {
		return false
	}
	explicit, preserve := focusExclusionSources(n)
	return preserve && !explicit
}

func (r *inputRouter) activationStillValid(startHideGen, startDeactivateGen, startCommitGen uint64) bool {
	if r.inActiveDispatchRevoked() ||
		!r.win.actionDispatchReady() ||
		r.win.hideGen != startHideGen ||
		r.commitGen != startCommitGen {
		return false
	}
	if r.activeAllowHiddenInactive {
		return true
	}
	return r.win.canAcceptInputKind(r.activeInputKind) && r.win.deactivateGen == startDeactivateGen
}

func (r *inputRouter) activateNode(t *treeStore, target *RenderNode) {
	r.activateNodeCore(t, target, activationFocusAny)
}

func (r *inputRouter) activateNodeCore(t *treeStore, target *RenderNode, policy activationFocusPolicy) {
	if err := r.activateNodeCoreWithError(t, target, policy); err != nil {
		r.win.reportActionError(err)
	}
}

func (r *inputRouter) activateNodeWithError(t *treeStore, target *RenderNode) error {
	return r.activateNodeCoreWithError(t, target, activationFocusAny)
}

func (r *inputRouter) activateNodeCoreWithError(t *treeStore, target *RenderNode, policy activationFocusPolicy) error {
	if t == nil || r.win == nil || !nodeEligibleForActivation(t, target, policy) || target.cold == nil || target.cold.interact == nil {
		return nil
	}
	targetID := target.id
	onClick := target.cold.interact.onClick
	call := target.cold.interact.actionCall
	startHideGen := r.win.hideGen
	startDeactivateGen := r.win.deactivateGen
	startCommitGen := r.commitGen
	if onClick != nil {
		r.withNodeEventCx(t, target, onClick)
	}
	if isEmptyActionCall(call) || !r.activationStillValid(startHideGen, startDeactivateGen, startCommitGen) {
		return nil
	}
	if !nodeEligibleForActivation(t, t.arena.resolve(targetID), policy) {
		return nil
	}
	return r.win.dispatchDirect(targetID, call)
}

func (w *Window) dispatchKeySync(ev KeyEvent, fallbackText string, textInputCandidate, fromQueue bool) (consumed, deferred, enqueued bool) {
	r := &w.input
	fb := ""
	if textInputCandidate {
		fb = fallbackText
	}
	in := pendingInput{kind: inputKindKey, key: ev, fallbackText: fb}
	if !w.prepareDiscreteInput(in) {
		return false, false, false
	}
	if w.shouldDeferDiscreteInput() {
		ok := r.pushFrontPendingInput(in)
		return false, true, ok
	}
	w.metricKeyReclassify(ev)
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindKey, 0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
	}()
	consumed = w.dispatchKeyEvent(ev)
	if fromQueue && !consumed && fb != "" && !r.dispatchRevoked() {
		w.dispatchTextEvent(fb)
	}
	completed = true
	return consumed, false, false
}

func (w *Window) dispatchKeyEvent(ev KeyEvent) bool {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() {
		return false
	}
	r.clearEditableClickRecord()
	w.focus.lastInputKeyboard = true
	if r.activeActionEpoch == 0 && (ev.Key != KeyEscape || !ev.Repeat) {
		r.escapeConsumedByOverlay = false
	}
	epoch := r.nextActionEpoch()
	prevEpoch := r.pushActionEpoch(epoch)
	defer r.popActionEpoch(prevEpoch)

	if w.dispatchFaultModalEscapePreempt(t, ev, epoch) {
		return true
	}
	if r.dispatchRevoked() {
		return false
	}

	focusSeqBefore := w.focus.pendingSeq
	focusedID := w.focus.nodeID
	if w.isIMEComposingNode(focusedID) {
		return true
	}
	fn := r.resolveLiveKeyTarget(focusedID)
	w.maybeRevealFocusVisibleOnKey(ev, fn)
	var chainBuf [nodeChainStackCap]NodeID
	var chain []NodeID
	if fn != nil {
		chain = r.fillNodeChain(chainBuf[:0], fn)
		if r.invokeNodeKeyDown(t, fn, ev) {
			return true
		}
		if r.dispatchRevoked() {
			return false
		}
	}
	if w.dispatchKeyL15Editable(t, focusedID, focusSeqBefore, ev) {
		return true
	}
	if r.dispatchRevoked() {
		return false
	}
	if w.dispatchKeyL16ReadOnlySelection(t, focusedID, focusSeqBefore, ev) {
		return true
	}
	if r.dispatchRevoked() {
		return false
	}
	if w.dispatchKeyL2Activate(t, focusedID, focusSeqBefore, ev, epoch) {
		return true
	}
	if r.dispatchRevoked() {
		return false
	}
	if w.dispatchKeyL3Bubble(t, focusedID, focusSeqBefore, chain, ev) {
		return true
	}
	if r.dispatchRevoked() {
		return false
	}
	if w.dispatchKeyL35OverlayEscape(t, ev, epoch) {
		return true
	}
	if r.dispatchRevoked() {
		return false
	}
	if !w.shouldProtectEditableTextKey(focusedID, focusSeqBefore, ev) {
		if w.dispatchKeyL4Bindings(ev) {
			return true
		}
		if r.dispatchRevoked() {
			return false
		}
	}
	return w.dispatchKeyL5Defaults(t, focusedID, focusSeqBefore, ev)
}

func focusRevealNavigationKey(key KeyName) bool {
	switch key {
	case KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyPageUp, KeyPageDown, KeySpace:
		return true
	default:
		return false
	}
}

func shouldRevealFocusVisibleOnKey(ev KeyEvent, fn *RenderNode) bool {
	if ev.Key == "" || !validKey(ev.Key) || ev.Key == KeyEscape {
		return false
	}
	if fn == nil || fn.kind == kindEditableText {
		return false
	}
	if ev.Modifiers&(ModifierControl|ModifierAlt|ModifierCommand) != 0 {
		return focusRevealNavigationKey(ev.Key)
	}
	if hasTextInputHandler(fn) && (ev.Key == KeySpace || isSinglePrintableKey(ev.Key)) &&
		textInputModifiersAllowed(ev.Modifiers, runtime.GOOS) {
		return false
	}
	return true
}

func (w *Window) maybeRevealFocusVisibleOnKey(ev KeyEvent, fn *RenderNode) {
	if !shouldRevealFocusVisibleOnKey(ev, fn) {
		return
	}
	pending := &w.focus.pending
	if pending.kind != focusIntentNone && pending.kind != focusIntentBlur && !pending.visible {
		pending.visible = true
	}
	if w.focus.focusVisible {
		return
	}
	w.focus.focusVisible = true
	markFocusVisualDirty(w.pipeline.tree, fn)
	w.wakeIfNeedsNextFrame()
}

func activationKeyMatchesNode(n *RenderNode, key KeyName) bool {
	if key != KeyEnter && key != KeySpace {
		return false
	}
	if key == KeySpace && isLinkSemanticNode(n) {
		return false
	}
	if key == KeyEnter && isFormToggleSemanticRole(exportSemanticRole(n)) {
		return false
	}
	return true
}

func (w *Window) dispatchKeyL2Activate(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent, epoch uint64) bool {
	if w.focus.pendingSeq != focusSeqBefore || ev.Modifiers != ModifierNone {
		return false
	}
	fn := w.input.resolveLiveKeyTarget(focusedID)
	if fn == nil || !activationKeyMatchesNode(fn, ev.Key) {
		return false
	}
	if !keyActivatable(t, fn) && fn.flags&flagBlockActivation == 0 {
		return false
	}
	if nodeActivationBlocked(fn) {
		return true
	}
	if ev.Repeat {
		return true
	}
	suppress := w.input.dismissOverlaysForActivation(t, fn, epoch)
	if w.input.dispatchRevoked() || suppress || w.focus.pendingSeq != focusSeqBefore || w.focus.nodeID != focusedID {
		return true
	}
	fn = w.input.resolveLiveKeyTarget(focusedID)
	if fn == nil || !keyActivatable(t, fn) || nodeActivationBlocked(fn) {
		return true
	}
	w.input.activateNodeCore(t, fn, activationFocusRequired)
	return true
}

func (w *Window) dispatchKeyL3Bubble(t *treeStore, focusedID NodeID, focusSeqBefore uint64, focusedChain []NodeID, ev KeyEvent) bool {
	r := &w.input
	var from *RenderNode
	if focusedID.Valid() {
		from = r.resolveLiveKeyTarget(focusedID)
		if from != nil && ev.Modifiers == ModifierNone && w.focus.pendingSeq == focusSeqBefore && !r.dispatchRevoked() && isActiveRovingGroup(from) {
			if w.handleRovingGroupKey(t, from, from, ev) {
				return true
			}
		}
	}
	if !focusedID.Valid() {
		return w.dispatchKeyL3BubbleUnfocused(t, ev)
	}
	if len(focusedChain) == 0 {
		return false
	}
	return w.dispatchKeyL3BubbleChain(t, focusedChain[:len(focusedChain)-1], from, focusSeqBefore, ev)
}

func (w *Window) dispatchKeyL3BubbleChain(t *treeStore, bubble []NodeID, from *RenderNode, focusSeqBefore uint64, ev KeyEvent) bool {
	r := &w.input
	for _, id := range slices.Backward(bubble) {
		n := r.resolveLiveKeyTarget(id)
		if n == nil {
			if r.dispatchRevoked() {
				return false
			}
			continue
		}
		if r.invokeNodeKeyDown(t, n, ev) {
			return true
		}
		if r.dispatchRevoked() {
			return false
		}
		if from != nil && ev.Modifiers == ModifierNone && w.focus.pendingSeq == focusSeqBefore && isActiveRovingGroup(n) {
			if w.handleRovingGroupKey(t, n, from, ev) {
				return true
			}
		}
	}
	return false
}

func (w *Window) dispatchKeyL3BubbleUnfocused(t *treeStore, ev KeyEvent) bool {
	r := &w.input
	var topBuf [maxActiveOverlays]NodeID
	var chainBuf [nodeChainStackCap]NodeID
	for _, ovID := range collectInteractiveTopOverlaysLIFO(t, &topBuf) {
		if r.dispatchRevoked() {
			return false
		}
		ovNode := t.arena.resolve(ovID)
		if !isOverlayInteractive(t, ovNode) {
			continue
		}
		origin := unfocusedOverlayOrigin(t, ovNode)
		if origin == nil || origin.isOverlayHost() {
			continue
		}
		chain := r.fillNodeChain(chainBuf[:0], origin)
		if w.dispatchKeyL3BubbleChain(t, chain, nil, 0, ev) {
			return true
		}
		if r.dispatchRevoked() {
			return false
		}
	}
	origin := unfocusedBaseOrigin(t)
	if origin == nil {
		return false
	}
	chain := r.fillNodeChain(chainBuf[:0], origin)
	return w.dispatchKeyL3BubbleChain(t, chain, nil, 0, ev)
}

func (w *Window) dispatchKeyL4Bindings(ev KeyEvent) bool {
	r := &w.input
	if r.dispatchRevoked() || w.app == nil || len(w.app.bindings) == 0 {
		return false
	}
	ks := ev.Keystroke()
	var matchBuf [4]ActionCall
	matches := matchBuf[:0]
	for _, b := range w.app.bindings {
		if b.keys == ks {
			matches = append(matches, b.call)
		}
	}
	if len(matches) == 0 {
		return false
	}
	for _, call := range matches {
		if r.dispatchRevoked() {
			return false
		}
		fromID := w.focusedKeyOriginID()
		handled, err := w.dispatchIndirectInScope(fromID, call, activeModalNode(w.input.tree()))
		if handled && err != nil {
			w.reportActionError(err)
		}
		if handled {
			return true
		}
		if r.dispatchRevoked() {
			return false
		}
	}
	return false
}

func (w *Window) focusedKeyOriginID() NodeID {
	if fn := w.input.resolveLiveKeyTarget(w.focus.nodeID); fn != nil {
		return fn.id
	}
	return 0
}

func (w *Window) dispatchKeyL5Defaults(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != focusSeqBefore {
		return false
	}
	if ev.Key == KeyTab && (ev.Modifiers == ModifierNone || ev.Modifiers == ModifierShift) {
		return w.dispatchKeyL5Tab(t, focusedID, ev.Modifiers == ModifierShift)
	}
	if ev.Key == KeyTab && (ev.Modifiers == ModifierControl || ev.Modifiers == ModifierControl|ModifierShift) {
		if fn := w.input.resolveLiveEditable(focusedID); fn != nil && !fn.cold.editable.spec.ReadOnly && fn.cold.editable.spec.AcceptsTab {
			return w.dispatchKeyL5Tab(t, focusedID, ev.Modifiers&ModifierShift != 0)
		}
	}
	if (ev.Key == KeyMenu && ev.Modifiers == ModifierNone) || (ev.Key == KeyF10 && ev.Modifiers == ModifierShift) {
		return w.dispatchKeyL5ContextMenu(t, focusedID, ev)
	}
	if ev.Key == KeyEscape && ev.Modifiers == ModifierNone {
		if !ev.Repeat && w.hasLiveReadOnlySelectionDrag() {
			w.clearTextSelection()
			return true
		}
		focused := w.input.resolveLiveKeyTarget(focusedID)
		if focused == nil {
			return false
		}
		if !ev.Repeat {
			if scope := resolveSelectionScopeForFocus(t, focused); scope != nil && w.hasActiveSelectionOrDragForScope(scope.id) {
				w.clearTextSelection()
				return true
			}
			w.requestBlur()
		}
		return true
	}
	return w.dispatchKeyL5Scroll(t, focusedID, ev)
}

func (w *Window) dispatchKeyL5Tab(t *treeStore, focusedID NodeID, reverse bool) bool {
	var buf [32]NodeID
	eff := collectEffectiveTabStopsForAnchor(t, t.rootNode(), focusedID, buf[:0], nil)
	if len(eff.stops) == 0 {
		return false
	}
	w.requestFocusNode(pickNextTabStop(eff, reverse))
	return true
}

func findFocusedTabStopIndex(t *treeStore, stops []NodeID, focusedID NodeID) int {
	idx := indexOfNodeID(stops, focusedID)
	if idx >= 0 {
		return idx
	}
	owner := rovingTabOwner(t.arena.resolve(focusedID))
	if owner == nil {
		return -1
	}
	for pos, stopID := range stops {
		if isStrictRovingDescendant(t.arena.resolve(stopID), owner) {
			return pos
		}
	}
	return -1
}

func pickNextTabStop(eff effectiveTabStops, reverse bool) NodeID {
	count := len(eff.stops)
	if eff.anchorIdx < 0 {
		if reverse {
			return eff.stops[count-1]
		}
		return eff.stops[0]
	}
	if reverse {
		return eff.stops[(eff.anchorIdx-1+count)%count]
	}
	next := eff.anchorIdx
	if eff.anchorExact {
		next++
	}
	return eff.stops[next%count]
}

func (w *Window) dispatchKeyL5ContextMenu(t *treeStore, focusedID NodeID, ev KeyEvent) bool {
	r := &w.input
	liveFN := r.resolveLiveKeyTarget(focusedID)
	if liveFN == nil {
		return false
	}
	var buf [nodeChainStackCap]NodeID
	chain := r.fillNodeChain(buf[:0], liveFN)
	if ev.Repeat {
		for _, id := range slices.Backward(chain) {
			n := t.arena.resolve(id)
			if nodeEligibleForKeyInput(t, n) && nodeHasContextMenuHandler(n) {
				return true
			}
		}
		return false
	}
	anchorRect := nodeVisibleRect(t, liveFN)
	return r.dispatchContextMenu(chain, liveFN.id, nil, ContextMenuKeyboard, ev.Modifiers, anchorRect.Center())
}

func validActionCallMeta(call ActionCall) (*actionMeta, bool) {
	if isEmptyActionCall(call) {
		return nil, false
	}
	return call.actionMeta(), true
}

func (w *Window) actionDispatchReady() bool {
	return w != nil && !w.closed && w.app != nil && w.app.isAlive() && w.pipeline != nil && w.pipeline.tree != nil
}

func matchNodeActionHandler(n *RenderNode, meta *actionMeta) (ActionHandler, bool) {
	if !nodeEligibleForActionHandler(n) || n.cold == nil || n.cold.interact == nil {
		return ActionHandler{}, false
	}
	ic := n.cold.interact
	for _, h := range slices.Backward(ic.actionHandlers) {
		if h.valid() && h.meta == meta {
			return h, true
		}
	}
	for _, h := range slices.Backward(ic.wrapActionHandlers) {
		if h.valid() && h.meta == meta {
			return h, true
		}
	}
	return ActionHandler{}, false
}

func modalHasActionBinding(modal *RenderNode, meta *actionMeta) bool {
	return modalHasActionBindingMode(modal, meta, false)
}

func modalHasActionBindingMode(modal *RenderNode, meta *actionMeta, skipSemDisabled bool) bool {
	if !nodeEligibleForActionHandler(modal) || meta == nil {
		return false
	}
	if modal.cold != nil && modal.cold.interact != nil && actionCallMeta(modal.cold.interact.actionCall) == meta && !(skipSemDisabled && nodeSemDisabled(modal)) {
		return true
	}
	for _, ch := range modal.children {
		if modalHasActionBindingMode(ch, meta, skipSemDisabled) {
			return true
		}
	}
	return false
}

func overlaySubtreeHasActionBinding(n *RenderNode, meta *actionMeta, allowHostRoot bool) bool {
	return overlaySubtreeHasActionBindingMode(n, meta, allowHostRoot, false)
}

func overlaySubtreeHasActionBindingMode(n *RenderNode, meta *actionMeta, allowHostRoot, skipSemDisabled bool) bool {
	if !nodeEligibleForActionHandler(n) || meta == nil {
		return false
	}
	if !allowHostRoot && n.isOverlayHost() {
		return false
	}
	if n.cold != nil && n.cold.interact != nil && actionCallMeta(n.cold.interact.actionCall) == meta && !(skipSemDisabled && nodeSemDisabled(n)) {
		return true
	}
	for _, ch := range n.children {
		if overlaySubtreeHasActionBindingMode(ch, meta, false, skipSemDisabled) {
			return true
		}
	}
	return false
}

func isAttachedToModal(ov *overlayCold, modalID NodeID) bool {
	return ov != nil && ov.isAttachedChild() && ov.ownerModalID == modalID
}

func modalScopeHasActionBinding(t *treeStore, modal *RenderNode, meta *actionMeta) bool {
	return modalScopeHasActionBindingMode(t, modal, meta, false)
}

func modalScopeHasActionBindingMode(t *treeStore, modal *RenderNode, meta *actionMeta, skipSemDisabled bool) bool {
	if t == nil || modal == nil || meta == nil {
		return false
	}
	if overlaySubtreeHasActionBindingMode(modal, meta, true, skipSemDisabled) {
		return true
	}
	for _, ovID := range t.overlays {
		ovNode := t.arena.resolve(ovID)
		if !isOverlayInteractive(t, ovNode) {
			continue
		}
		if overlayInModalInteractionScope(ovNode.overlayCold(), modal.id) && overlaySubtreeHasActionBindingMode(ovNode, meta, true, skipSemDisabled) {
			return true
		}
	}
	return false
}

func resolveOverlayHopOrigin(t *treeStore, childOv, targetOv *RenderNode) *RenderNode {
	if childOv != nil && targetOv != nil {
		if trig := resolveOverlayTriggerNode(t, childOv); trig != nil && isSameLayerDescendantOrSelf(trig, targetOv) && nodeEligibleForKeyInput(t, trig) {
			return trig
		}
		if anc := resolveOverlayTabAnchorNode(t, childOv); anc != nil && isSameLayerDescendantOrSelf(anc, targetOv) && nodeEligibleForKeyInput(t, anc) {
			return anc
		}
		if childOv.parentPtr != nil && isSameLayerDescendantOrSelf(childOv.parentPtr, targetOv) && nodeEligibleForKeyInput(t, childOv.parentPtr) {
			return childOv.parentPtr
		}
	}
	return unfocusedOverlayOrigin(t, targetOv)
}

func (w *Window) dispatchModalOverlayScope(t *treeStore, from *RenderNode, call ActionCall, modal *RenderNode) (handled bool, err error) {
	handled, _, err = w.dispatchModalOverlayScopeMode(t, from, call, modal, false)
	return handled, err
}

func (w *Window) dispatchUnfocusedTopOverlaysMode(t *treeStore, call ActionCall, skipSemDisabled bool) (handled, blockedBySemDisabled bool, err error) {
	var topBuf [maxActiveOverlays]NodeID
	for _, ovID := range collectInteractiveTopOverlaysLIFO(t, &topBuf) {
		if w.input.inActiveDispatchRevoked() {
			return false, blockedBySemDisabled, nil
		}
		ovNode := t.arena.resolve(ovID)
		if !isOverlayInteractive(t, ovNode) {
			continue
		}
		origin := unfocusedOverlayOrigin(t, ovNode)
		handled, blocked, err := w.dispatchNodeChainOnlyMode(origin, call, ovNode, skipSemDisabled)
		blockedBySemDisabled = blockedBySemDisabled || blocked
		if handled || w.input.inActiveDispatchRevoked() {
			return handled, blockedBySemDisabled, err
		}
	}
	return false, blockedBySemDisabled, nil
}

func (w *Window) dispatchModalOverlayScopeMode(t *treeStore, from *RenderNode, call ActionCall, modal *RenderNode, skipSemDisabled bool) (handled, blockedBySemDisabled bool, err error) {
	enc := enclosingOverlay(from)
	if enc == modal {
		return w.dispatchNodeChainOnlyMode(from, call, modal, skipSemDisabled)
	}
	if top := enclosingActiveTopOverlay(from); top != nil && isOverlayInteractive(t, top) {
		return w.dispatchNodeChainOnlyMode(from, call, top, skipSemDisabled)
	}
	if enc != nil && isOverlayInteractive(t, enc) && isAttachedToModal(enc.overlayCold(), modal.id) {
		return w.dispatchAttachedOverlayChainMode(t, from, enc, call, modal, skipSemDisabled)
	}
	if from == nil {
		topHandled, topBlocked, err := w.dispatchUnfocusedTopOverlaysMode(t, call, skipSemDisabled)
		if topHandled || w.input.inActiveDispatchRevoked() {
			return topHandled, topBlocked, err
		}
		modalOrigin := unfocusedOverlayOrigin(t, modal)
		if modalOrigin == nil {
			return false, topBlocked, nil
		}
		modalHandled, modalBlocked, err := w.dispatchNodeChainOnlyMode(modalOrigin, call, modal, skipSemDisabled)
		return modalHandled, topBlocked || modalBlocked, err
	}
	origin := unfocusedOverlayOrigin(t, modal)
	if origin == nil {
		return false, false, nil
	}
	return w.dispatchNodeChainOnlyMode(origin, call, modal, skipSemDisabled)
}

func (w *Window) dispatchAttachedOverlayChain(t *treeStore, from, firstOv *RenderNode, call ActionCall, modal *RenderNode) (handled bool, err error) {
	handled, _, err = w.dispatchAttachedOverlayChainMode(t, from, firstOv, call, modal, false)
	return handled, err
}

func (w *Window) dispatchAttachedOverlayChainMode(t *treeStore, from, firstOv *RenderNode, call ActionCall, modal *RenderNode, skipSemDisabled bool) (handled, blockedBySemDisabled bool, err error) {
	var ancBuf [maxActiveOverlays]NodeID
	rawAnc := walkOverlayAncestors(t, from, &ancBuf)
	var attachedBuf [maxActiveOverlays]NodeID
	attached := attachedBuf[:0]
	attached = append(attached, firstOv.id)
	for _, ovID := range rawAnc[1:] {
		if ovID == modal.id || ovID == firstOv.id {
			continue
		}
		ovNode := t.arena.resolve(ovID)
		if !isOverlayInteractive(t, ovNode) {
			continue
		}
		if isAttachedToModal(ovNode.overlayCold(), modal.id) {
			attached = append(attached, ovID)
		}
	}
	if len(attached) > 2 {
		sortOverlayIDsByPriority(t, attached[1:])
	}
	curOrigin := from
	var prevOv *RenderNode
	for i, ovID := range attached {
		curOv := t.arena.resolve(ovID)
		if curOv == nil {
			continue
		}
		if i > 0 {
			curOrigin = resolveOverlayHopOrigin(t, prevOv, curOv)
		}
		h, blocked, herr := w.dispatchNodeChainOnlyMode(curOrigin, call, curOv, skipSemDisabled)
		blockedBySemDisabled = blockedBySemDisabled || blocked
		if h || w.input.inActiveDispatchRevoked() {
			return h, blockedBySemDisabled, herr
		}
		prevOv = curOv
	}
	modalOrigin := resolveOverlayHopOrigin(t, prevOv, modal)
	if modalOrigin == nil {
		return false, blockedBySemDisabled, nil
	}
	h, blocked, herr := w.dispatchNodeChainOnlyMode(modalOrigin, call, modal, skipSemDisabled)
	return h, blockedBySemDisabled || blocked, herr
}

func (w *Window) dispatchNodeChainOnly(from *RenderNode, call ActionCall, stopAt *RenderNode) (handled bool, err error) {
	handled, _, err = w.dispatchNodeChainOnlyMode(from, call, stopAt, false)
	return handled, err
}

func (w *Window) dispatchNodeChainOnlyMode(from *RenderNode, call ActionCall, stopAt *RenderNode, skipSemDisabled bool) (handled, blockedBySemDisabled bool, err error) {
	callMeta, ok := validActionCallMeta(call)
	if !ok || !w.actionDispatchReady() || from == nil {
		return false, false, nil
	}
	if stopAt != nil && !isDescendantOrSelf(from, stopAt) {
		return false, false, nil
	}
	r := &w.input
	t := w.pipeline.tree
	arg := call.actionArg()
	for cur := from; cur != nil; {
		if r.inActiveDispatchRevoked() {
			return false, blockedBySemDisabled, nil
		}
		if h, found := matchNodeActionHandler(cur, callMeta); found {
			if !(skipSemDisabled && nodeSemDisabled(cur)) {
				r.withNodeEventCx(t, cur, func(cx *Cx) {
					err = h.run(cx, arg)
				})
				return true, false, err
			}
			blockedBySemDisabled = true
		}
		if cur == stopAt {
			break
		}
		cur = cur.parentPtr
	}
	return false, blockedBySemDisabled, nil
}

func (w *Window) dispatchAppActionHandler(call ActionCall) (handled bool, err error) {
	meta, ok := validActionCallMeta(call)
	if !ok || !w.actionDispatchReady() || w.input.inActiveDispatchRevoked() {
		return false, nil
	}
	h, ok := w.app.actionHandlers[meta.name]
	if !ok || !h.valid() || h.meta != meta {
		return false, nil
	}
	cx := &Cx{
		app:       w.app,
		win:       w,
		tree:      w.pipeline.tree,
		theme:     w.app.Theme(),
		layoutDir: w.pipeline.tree.effectiveLayoutDir(),
		now:       w.input.eventNow(),
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	return true, h.run(cx, call.actionArg())
}

func (w *Window) dispatchDirect(fromID NodeID, call ActionCall) error {
	meta, ok := validActionCallMeta(call)
	if !ok {
		return errInvalidActionCall
	}
	if !w.actionDispatchReady() {
		return ErrNoHandler{Action: meta.name}
	}
	t := w.pipeline.tree
	if handled, err := w.dispatchNodeChainOnly(t.arena.resolve(fromID), call, nil); handled {
		return err
	}
	if handled, err := w.dispatchAppActionHandler(call); handled {
		return err
	}
	return ErrNoHandler{Action: meta.name}
}

func (w *Window) dispatchDirectUnfocused(call ActionCall) error {
	meta, ok := validActionCallMeta(call)
	if !ok {
		return errInvalidActionCall
	}
	if !w.actionDispatchReady() {
		return ErrNoHandler{Action: meta.name}
	}
	t := w.pipeline.tree
	handled, _, err := w.dispatchUnfocusedTopOverlaysMode(t, call, false)
	if handled {
		return err
	}
	if w.input.inActiveDispatchRevoked() {
		return context.Canceled
	}
	if handled, err := w.dispatchNodeChainOnly(unfocusedBaseOrigin(t), call, nil); handled {
		return err
	}
	if w.input.inActiveDispatchRevoked() {
		return context.Canceled
	}
	if handled, err := w.dispatchAppActionHandler(call); handled {
		return err
	}
	return ErrNoHandler{Action: meta.name}
}

func (w *Window) dispatchIndirectInScope(fromID NodeID, call ActionCall, modal *RenderNode) (bool, error) {
	return w.dispatchIndirectInScopeMode(fromID, call, modal, false)
}

func (w *Window) dispatchIndirectInScopeMode(fromID NodeID, call ActionCall, modal *RenderNode, skipSemDisabled bool) (bool, error) {
	meta, ok := validActionCallMeta(call)
	if !ok {
		return false, errInvalidActionCall
	}
	if !w.actionDispatchReady() {
		return false, ErrNoHandler{Action: meta.name}
	}
	t := w.pipeline.tree
	from := t.arena.resolve(fromID)
	if modal == nil {
		var blockedBySemDisabled bool
		if from == nil {
			handled, blocked, err := w.dispatchUnfocusedTopOverlaysMode(t, call, skipSemDisabled)
			if handled {
				return true, err
			}
			blockedBySemDisabled = blocked
			if w.input.inActiveDispatchRevoked() {
				return false, nil
			}
			from = unfocusedDocRootOrigin(t)
		}
		handled, blocked, err := w.dispatchNodeChainOnlyMode(from, call, nil, skipSemDisabled)
		blockedBySemDisabled = blockedBySemDisabled || blocked
		if handled {
			return true, err
		}
		if w.input.inActiveDispatchRevoked() {
			return false, nil
		}
		if handled, err := w.dispatchAppActionHandler(call); handled {
			return true, err
		}
		if blockedBySemDisabled {
			return false, errSemDisabledAction
		}
		return false, ErrNoHandler{Action: meta.name}
	}
	if !nodeEligibleForActionHandler(modal) || t.arena.resolve(modal.id) != modal {
		return false, errModalBlockedAction
	}
	var blockedBySemDisabled bool
	if modal.isOverlayHost() {
		ov := modal.overlayCold()
		if ov == nil || !ov.isIndependentModal() {
			return false, errModalBlockedAction
		}
		handled, blocked, err := w.dispatchModalOverlayScopeMode(t, from, call, modal, skipSemDisabled)
		if handled {
			return true, err
		}
		blockedBySemDisabled = blocked
		if w.input.inActiveDispatchRevoked() {
			return false, nil
		}
		if !modalScopeHasActionBindingMode(t, modal, meta, skipSemDisabled) {
			return false, errModalBlockedAction
		}
	} else {
		if from == nil || !isDescendantOrSelf(from, modal) {
			from = modal
		}
		handled, blocked, err := w.dispatchNodeChainOnlyMode(from, call, modal, skipSemDisabled)
		if handled {
			return true, err
		}
		blockedBySemDisabled = blocked
		if w.input.inActiveDispatchRevoked() {
			return false, nil
		}
		if !modalHasActionBindingMode(modal, meta, skipSemDisabled) {
			return false, errModalBlockedAction
		}
	}
	handled, penBlocked, err := w.dispatchNodeChainOnlyMode(modal.parentPtr, call, nil, skipSemDisabled)
	if handled {
		return true, err
	}
	blockedBySemDisabled = blockedBySemDisabled || penBlocked
	if w.input.inActiveDispatchRevoked() {
		return false, nil
	}
	if handled, err := w.dispatchAppActionHandler(call); handled {
		return true, err
	}
	if blockedBySemDisabled {
		return false, errSemDisabledAction
	}
	return false, ErrNoHandler{Action: meta.name}
}

func (w *Window) reportActionError(err error) {
	if w == nil || err == nil {
		return
	}
	if !w.closed {
		w.reportWindowError(err)
		return
	}
	if w.app != nil {
		w.app.recordAppError(err)
	}
}

// Dispatch invokes call directly starting from cx's live bound node (falling
// back to the focused key origin or unfocused overlay/document scopes when cx
// has no live eligible node) up through ancestors and then the App handler,
// without modal truncation (D033). Dispatch returns any error synchronously to
// the caller and does not report it to App.OnError or Headless.Errors() (D4666).
func (cx *Cx) Dispatch(call ActionCall) error {
	if cx == nil {
		return errInvalidActionCall
	}
	app := cx.app
	var pipe *framePipeline
	if cx.win != nil {
		if app == nil {
			app = cx.win.app
		}
		pipe = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(app, pipe, "Cx.Dispatch")
	if _, ok := validActionCallMeta(call); !ok {
		return errInvalidActionCall
	}
	w := cx.win
	if w == nil || w.closed || !w.actionDispatchReady() || w.input.inActiveDispatchRevoked() {
		return context.Canceled
	}
	originID := cx.nodeID
	if !originID.Valid() || !nodeEligibleForActionHandler(w.pipeline.tree.arena.resolve(originID)) {
		originID = w.focusedKeyOriginID()
		if originID == 0 {
			return w.dispatchDirectUnfocused(call)
		}
	}
	return w.dispatchDirect(originID, call)
}

// Activate programmatically activates the live node bound to r in cx's window
// (aligned with (*Ref).Focus and D4475 #2). It enforces UI-thread and writable
// lifecycle phase guards via checkWindowStateWriteAllowed and is a safe no-op
// when r or cx is nil, the window is nil/closed/hidden/inactive/dead/revoked,
// r is unbound or bound only to another window, or the resolved node is dead
// or activation-blocked. A node excluded by an explicit ExcludeFocus is a
// no-op; exclusion caused only by an outer overlay's PreserveFocus is allowed.
func (r *Ref) Activate(cx *Cx) {
	if r == nil || cx == nil {
		return
	}
	w := cx.win
	app := cx.app
	var pipe *framePipeline
	if w != nil {
		if app == nil {
			app = w.app
		}
		pipe = w.pipeline
	}
	checkWindowStateWriteAllowed(app, pipe, "Ref.Activate")
	if w == nil || !w.isVisibleActive() || !w.actionDispatchReady() || w.input.inActiveDispatchRevoked() {
		return
	}
	t := w.pipeline.tree
	targetID := t.refs[r]
	if !targetID.Valid() {
		return
	}
	w.input.activateNodeCore(t, t.arena.resolve(targetID), activationFocusRef)
}
