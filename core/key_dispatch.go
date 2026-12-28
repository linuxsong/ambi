package core

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

var (
	errInvalidActionCall  = fmt.Errorf("core: invalid action call: %w", ErrInvalidInput)
	errModalBlockedAction = errors.New("core: action is not available while a modal dialog is shown")
)

func (r *inputRouter) inActiveDispatchRevoked() bool {
	return r.dispatchDepth > 0 && r.dispatchRevoked()
}

func (r *inputRouter) withNodeEventCx(t *treeStore, n *RenderNode, fn func(*Cx)) {
	cx, depth := r.pushEventCx(t, n, r.eventNow())
	defer r.popEventCx(depth)
	fn(cx)
}

func (r *inputRouter) withNodeEventCxKeepActionScope(t *treeStore, n *RenderNode, fn func(*Cx)) {
	cx, depth := r.pushEventCxKeepActionScope(t, n, r.eventNow())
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

func unfocusedRootOrigin(t *treeStore) *RenderNode {
	if t == nil {
		return nil
	}
	if topModal := activeModalNode(t); topModal != nil {
		return unfocusedOverlayOrigin(t, topModal)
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
	if !canReceiveFocus(t, n) || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	return ic.onClick != nil || !isEmptyActionCall(ic.actionCall)
}

func nodeEligibleForActivation(t *treeStore, n *RenderNode, requireFocusEligible bool) bool {
	if !nodeEligibleForKeyInput(t, n) || nodeActivationBlocked(n) {
		return false
	}
	return !requireFocusEligible || n.flags&flagFocusExcluded == 0
}

func (r *inputRouter) activationStillValid(startHideGen, startDeactivateGen, startCommitGen uint64) bool {
	return !r.inActiveDispatchRevoked() &&
		r.win.isVisibleActive() &&
		r.win.actionDispatchReady() &&
		r.win.hideGen == startHideGen &&
		r.win.deactivateGen == startDeactivateGen &&
		r.commitGen == startCommitGen
}

func (r *inputRouter) activateNode(t *treeStore, target *RenderNode) {
	r.activateNodeCore(t, target, false)
}

func (r *inputRouter) activateNodeCore(t *treeStore, target *RenderNode, requireFocusEligible bool) {
	if t == nil || r.win == nil || !nodeEligibleForActivation(t, target, requireFocusEligible) || target.cold == nil || target.cold.interact == nil {
		return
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
		return
	}
	if !nodeEligibleForActivation(t, t.arena.resolve(targetID), requireFocusEligible) {
		return
	}
	r.win.dispatchVoidActionWithSingleReport(func() error {
		return r.win.dispatchDirect(targetID, call)
	})
}

func (w *Window) dispatchKeySync(ev KeyEvent) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindKey, key: ev}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		r.pushFrontPendingInput(in)
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
	}()
	w.dispatchKeyEvent(ev)
	completed = true
	return false
}

func (w *Window) dispatchKeyEvent(ev KeyEvent) {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() {
		return
	}
	r.clearEditableClickRecord()
	w.focus.lastInputKeyboard = true
	if r.activeActionEpoch == 0 && (ev.Key != KeyEscape || !ev.Repeat) {
		r.escapeConsumedByOverlay = false
	}
	epoch := r.nextActionEpoch()
	prevEpoch := r.pushActionEpoch(epoch)
	defer r.popActionEpoch(prevEpoch)

	if w.dispatchFaultModalEscapePreempt(t, ev, epoch) || r.dispatchRevoked() {
		return
	}

	focusSeqBefore := w.focus.pendingSeq
	focusedID := w.focus.nodeID
	// Reserved for L0 IME composition dispatch in a future stage.
	var chainBuf [nodeChainStackCap]NodeID
	var chain []NodeID
	if fn := r.resolveLiveKeyTarget(focusedID); fn != nil {
		chain = r.fillNodeChain(chainBuf[:0], fn)
		if r.invokeNodeKeyDown(t, fn, ev) || r.dispatchRevoked() {
			return
		}
	}
	if w.dispatchKeyL15Editable(t, focusedID, focusSeqBefore, ev) || r.dispatchRevoked() {
		return
	}
	if w.dispatchKeyL2Activate(t, focusedID, focusSeqBefore, ev, epoch) || r.dispatchRevoked() {
		return
	}
	if w.dispatchKeyL3Bubble(t, focusedID, focusSeqBefore, chain, ev) || r.dispatchRevoked() {
		return
	}
	if w.dispatchKeyL35OverlayEscape(t, ev, epoch) || r.dispatchRevoked() {
		return
	}
	if !w.shouldProtectEditableTextKey(focusedID, focusSeqBefore, ev) {
		if w.dispatchKeyL4Bindings(ev) || r.dispatchRevoked() {
			return
		}
	}
	w.dispatchKeyL5Defaults(t, focusedID, focusSeqBefore, ev)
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
	w.input.activateNodeCore(t, fn, true)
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
	var bubble []NodeID
	var buf [nodeChainStackCap]NodeID
	if len(focusedChain) > 0 {
		bubble = focusedChain[:len(focusedChain)-1]
	} else if !focusedID.Valid() {
		origin := unfocusedRootOrigin(t)
		if origin == nil {
			return false
		}
		bubble = r.fillNodeChain(buf[:0], origin)
	} else {
		return false
	}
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
		fromID := w.keyActionOriginID()
		handled := false
		w.dispatchVoidActionWithSingleReport(func() error {
			var err error
			handled, err = w.dispatchIndirectInScope(fromID, call, activeModalNode(w.input.tree()))
			if !handled {
				return nil
			}
			return err
		})
		if handled {
			return true
		}
		if r.dispatchRevoked() {
			return false
		}
	}
	return false
}

func (w *Window) keyActionOriginID() NodeID {
	if fn := w.input.resolveLiveKeyTarget(w.focus.nodeID); fn != nil {
		return fn.id
	}
	if origin := unfocusedRootOrigin(w.input.tree()); origin != nil {
		return origin.id
	}
	return 0
}

func (w *Window) dispatchKeyL5Defaults(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != focusSeqBefore {
		return
	}
	if ev.Key == KeyTab && (ev.Modifiers == ModifierNone || ev.Modifiers == ModifierShift) {
		w.dispatchKeyL5Tab(t, focusedID, ev.Modifiers == ModifierShift)
		return
	}
	if ev.Key == KeyTab && (ev.Modifiers == ModifierControl || ev.Modifiers == ModifierControl|ModifierShift) {
		if fn := w.input.resolveLiveEditable(focusedID); fn != nil && !fn.cold.editable.spec.ReadOnly && fn.cold.editable.spec.AcceptsTab {
			w.dispatchKeyL5Tab(t, focusedID, ev.Modifiers&ModifierShift != 0)
			return
		}
	}
	if (ev.Key == KeyMenu && ev.Modifiers == ModifierNone) || (ev.Key == KeyF10 && ev.Modifiers == ModifierShift) {
		w.dispatchKeyL5ContextMenu(t, focusedID, ev)
		return
	}
	if ev.Key == KeyEscape && ev.Modifiers == ModifierNone {
		if w.input.resolveLiveKeyTarget(focusedID) == nil {
			return
		}
		if !ev.Repeat {
			w.requestBlur()
		}
		return
	}
	w.dispatchKeyL5Scroll(t, focusedID, ev)
}

func (w *Window) dispatchKeyL5Tab(t *treeStore, focusedID NodeID, reverse bool) {
	var buf [32]NodeID
	stops := collectAllTabStops(t, t.rootNode(), buf[:0])
	if len(stops) == 0 {
		return
	}
	idx := indexOfNodeID(stops, focusedID)
	if idx < 0 {
		if owner := rovingTabOwner(t.arena.resolve(focusedID)); owner != nil {
			for i, id := range stops {
				if isSameLayerDescendantOrSelf(t.arena.resolve(id), owner) {
					idx = i
					break
				}
			}
		}
	}
	nextIdx := 0
	if idx < 0 {
		if reverse {
			nextIdx = len(stops) - 1
		}
	} else if reverse {
		nextIdx = (idx - 1 + len(stops)) % len(stops)
	} else {
		nextIdx = (idx + 1) % len(stops)
	}
	w.requestFocusNode(stops[nextIdx])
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
	if !nodeEligibleForActionHandler(modal) || meta == nil {
		return false
	}
	if modal.cold != nil && modal.cold.interact != nil && actionCallMeta(modal.cold.interact.actionCall) == meta {
		return true
	}
	for _, ch := range modal.children {
		if modalHasActionBinding(ch, meta) {
			return true
		}
	}
	return false
}

func overlaySubtreeHasActionBinding(n *RenderNode, meta *actionMeta, allowHostRoot bool) bool {
	if !nodeEligibleForActionHandler(n) || meta == nil {
		return false
	}
	if !allowHostRoot && n.isOverlayHost() {
		return false
	}
	if n.cold != nil && n.cold.interact != nil && actionCallMeta(n.cold.interact.actionCall) == meta {
		return true
	}
	for _, ch := range n.children {
		if overlaySubtreeHasActionBinding(ch, meta, false) {
			return true
		}
	}
	return false
}

func isAttachedToModal(ov *overlayCold, modalID NodeID) bool {
	return ov != nil && ov.isAttachedChild() && ov.ownerModalID == modalID
}

func modalScopeHasActionBinding(t *treeStore, modal *RenderNode, meta *actionMeta) bool {
	if t == nil || modal == nil || meta == nil {
		return false
	}
	if overlaySubtreeHasActionBinding(modal, meta, true) {
		return true
	}
	for _, ovID := range t.overlays {
		ovNode := t.arena.resolve(ovID)
		if !isOverlayInteractive(t, ovNode) {
			continue
		}
		if isAttachedToModal(ovNode.overlayCold(), modal.id) && overlaySubtreeHasActionBinding(ovNode, meta, true) {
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
	enc := enclosingOverlay(from)
	if enc == modal {
		return w.dispatchNodeChainOnly(from, call, modal)
	}
	if enc != nil && isOverlayInteractive(t, enc) && isAttachedToModal(enc.overlayCold(), modal.id) {
		return w.dispatchAttachedOverlayChain(t, from, enc, call, modal)
	}
	origin := unfocusedOverlayOrigin(t, modal)
	if origin == nil {
		return false, nil
	}
	return w.dispatchNodeChainOnly(origin, call, modal)
}

func (w *Window) dispatchAttachedOverlayChain(t *treeStore, from, firstOv *RenderNode, call ActionCall, modal *RenderNode) (handled bool, err error) {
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
		if handled, err := w.dispatchNodeChainOnly(curOrigin, call, curOv); handled || w.input.inActiveDispatchRevoked() {
			return handled, err
		}
		prevOv = curOv
	}
	modalOrigin := resolveOverlayHopOrigin(t, prevOv, modal)
	if modalOrigin == nil {
		return false, nil
	}
	return w.dispatchNodeChainOnly(modalOrigin, call, modal)
}

func (w *Window) dispatchNodeChainOnly(from *RenderNode, call ActionCall, stopAt *RenderNode) (handled bool, err error) {
	callMeta, ok := validActionCallMeta(call)
	if !ok || !w.actionDispatchReady() || from == nil {
		return false, nil
	}
	if stopAt != nil && !isDescendantOrSelf(from, stopAt) {
		return false, nil
	}
	r := &w.input
	t := w.pipeline.tree
	arg := call.actionArg()
	for cur := from; cur != nil; {
		if r.inActiveDispatchRevoked() {
			return false, nil
		}
		if h, found := matchNodeActionHandler(cur, callMeta); found {
			r.withNodeEventCxKeepActionScope(t, cur, func(cx *Cx) {
				err = h.run(cx, arg)
			})
			return true, err
		}
		if cur == stopAt {
			break
		}
		cur = cur.parentPtr
	}
	return false, nil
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
	tok := pushActiveUIAppKeepActionScope(w.app)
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

func (w *Window) dispatchIndirectInScope(fromID NodeID, call ActionCall, modal *RenderNode) (bool, error) {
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
		if handled, err := w.dispatchNodeChainOnly(from, call, nil); handled {
			return true, err
		}
		if handled, err := w.dispatchAppActionHandler(call); handled {
			return true, err
		}
		return false, ErrNoHandler{Action: meta.name}
	}
	if !nodeEligibleForActionHandler(modal) || t.arena.resolve(modal.id) != modal {
		return false, errModalBlockedAction
	}
	if modal.isOverlayHost() {
		ov := modal.overlayCold()
		if ov == nil || !ov.isIndependentModal() {
			return false, errModalBlockedAction
		}
		if handled, err := w.dispatchModalOverlayScope(t, from, call, modal); handled {
			return true, err
		}
		if w.input.inActiveDispatchRevoked() {
			return false, nil
		}
		if !modalScopeHasActionBinding(t, modal, meta) {
			return false, errModalBlockedAction
		}
	} else {
		if from == nil || !isDescendantOrSelf(from, modal) {
			from = modal
		}
		if handled, err := w.dispatchNodeChainOnly(from, call, modal); handled {
			return true, err
		}
		if w.input.inActiveDispatchRevoked() {
			return false, nil
		}
		if !modalHasActionBinding(modal, meta) {
			return false, errModalBlockedAction
		}
	}
	if handled, err := w.dispatchNodeChainOnly(modal.parentPtr, call, nil); handled {
		return true, err
	}
	if handled, err := w.dispatchAppActionHandler(call); handled {
		return true, err
	}
	return false, ErrNoHandler{Action: meta.name}
}

type errValVisit struct {
	a, b uintptr
	typ  reflect.Type
}

func markErrValVisited(visited *map[errValVisit]struct{}, a, b uintptr, typ reflect.Type) bool {
	if *visited == nil {
		*visited = make(map[errValVisit]struct{}, 4)
	}
	key := errValVisit{a: a, b: b, typ: typ}
	if _, seen := (*visited)[key]; seen {
		return true
	}
	(*visited)[key] = struct{}{}
	return false
}

func errorSliceValuesEqual(a, b reflect.Value, visited *map[errValVisit]struct{}) bool {
	if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
		return false
	}
	if a.Len() == 0 || a.Pointer() == b.Pointer() {
		return true
	}
	if markErrValVisited(visited, a.Pointer(), b.Pointer(), a.Type()) {
		return true
	}
	for i := range a.Len() {
		if !errorValuesEqual(a.Index(i), b.Index(i), visited) {
			return false
		}
	}
	return true
}

func errorMapValuesEqual(a, b reflect.Value, visited *map[errValVisit]struct{}) bool {
	if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
		return false
	}
	if a.Len() == 0 || a.Pointer() == b.Pointer() {
		return true
	}
	if markErrValVisited(visited, a.Pointer(), b.Pointer(), a.Type()) {
		return true
	}
	iter := a.MapRange()
	for iter.Next() {
		bv := b.MapIndex(iter.Key())
		if !bv.IsValid() || !errorValuesEqual(iter.Value(), bv, visited) {
			return false
		}
	}
	return true
}

func errorValuesEqual(a, b reflect.Value, visited *map[errValVisit]struct{}) bool {
	if a.Kind() != b.Kind() {
		return false
	}
	if a.IsValid() && a.Type() != b.Type() {
		return false
	}
	switch a.Kind() {
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.Float32, reflect.Float64:
		return float64Equal(a.Float(), b.Float())
	case reflect.Complex64, reflect.Complex128:
		return complex128Equal(a.Complex(), b.Complex())
	case reflect.String:
		return a.String() == b.String()
	case reflect.Chan, reflect.UnsafePointer:
		return a.Pointer() == b.Pointer()
	case reflect.Func:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() && b.IsNil()
		}
		return a.Pointer() == b.Pointer()
	case reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() && b.IsNil()
		}
		return errorValuesEqual(a.Elem(), b.Elem(), visited)
	case reflect.Pointer:
		if a.Pointer() == b.Pointer() {
			return true
		}
		if a.IsNil() || b.IsNil() {
			return false
		}
		if markErrValVisited(visited, a.Pointer(), b.Pointer(), a.Type()) {
			return true
		}
		return errorValuesEqual(a.Elem(), b.Elem(), visited)
	case reflect.Array:
		for i := range a.Len() {
			if !errorValuesEqual(a.Index(i), b.Index(i), visited) {
				return false
			}
		}
		return true
	case reflect.Struct:
		for i := range a.NumField() {
			if !errorValuesEqual(a.Field(i), b.Field(i), visited) {
				return false
			}
		}
		return true
	case reflect.Slice:
		return errorSliceValuesEqual(a, b, visited)
	case reflect.Map:
		return errorMapValuesEqual(a, b, visited)
	default:
		return !a.IsValid()
	}
}

// errMatchesRecorded reports whether err matches any error already recorded in
// the active lexical action-report slice. Fast-paths simple float-free and
// interface-free comparable types with direct interface equality; falls back
// to cycle-safe recursive errorValuesEqual so non-nil funcs and NaN floats
// match reflexively without panicking.
func errMatchesRecorded(err error, recorded []error) bool {
	vErr := reflect.ValueOf(err)
	errType := vErr.Type()
	fastEq := vErr.Comparable() && !typeContainsFloat(errType) && !typeContainsInterface(errType)
	for _, rec := range recorded {
		if fastEq {
			if any(err) == any(rec) {
				return true
			}
			continue
		}
		if reflect.TypeOf(rec) == errType {
			var visited map[errValVisit]struct{}
			if errorValuesEqual(vErr, reflect.ValueOf(rec), &visited) {
				return true
			}
		}
	}
	return false
}

// isNodeInvalidInput checks a single node's direct shallow match against
// ErrInvalidInput. Uses any(...) == any(...) to avoid errorlint while safely
// handling uncomparable error types.
func isNodeInvalidInput(err error) bool {
	if any(err) == any(ErrInvalidInput) {
		return true
	}
	iser, ok := err.(interface{ Is(error) bool })
	return ok && iser.Is(ErrInvalidInput)
}

// singleChainIsInvalidInput iteratively inspects a single-wrapper chain from
// head down to its leaf or multi-error terminal, checking each wrapper and
// the terminal node itself via isNodeInvalidInput and stopping at any
// multi-error node without descending into its children.
func singleChainIsInvalidInput(head error) bool {
	for cur := head; cur != nil; {
		if isNodeInvalidInput(cur) {
			return true
		}
		if _, isMulti := cur.(interface{ Unwrap() []error }); isMulti {
			return false
		}
		u, ok := cur.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		cur = u.Unwrap()
	}
	return false
}

// unwrapSingleErrorChain iteratively descends arbitrary-depth single-wrapper
// chains in two stack-safe passes:
//
//	Pass 1 checks whether any node in the chain matches an already-reported error
//	in recorded and whether the chain reaches a multi-error node (Unwrap() []error).
//	Any multi-error node or wrapper ancestor above a multi-error descendant NEVER
//	invokes Is(ErrInvalidInput) before descending so sibling business errors are
//	preserved.
//	Pass 2 runs ONLY when the chain has no multi-error descendant, delegating to
//	singleChainIsInvalidInput(err).
type unwrappedErrChain struct {
	terminal   error
	suppressed bool
	invalid    bool
}

func unwrapSingleErrorChain(err error, recorded []error) unwrappedErrChain {
	cur := err
	var terminal error
	hasMultiDescendant := false
	for {
		if len(recorded) > 0 && errMatchesRecorded(cur, recorded) {
			return unwrappedErrChain{suppressed: true}
		}
		if _, isMulti := cur.(interface{ Unwrap() []error }); isMulti {
			hasMultiDescendant = true
			terminal = cur
			break
		}
		u, ok := cur.(interface{ Unwrap() error })
		if !ok {
			terminal = cur
			break
		}
		inner := u.Unwrap()
		if inner == nil {
			terminal = cur
			break
		}
		cur = inner
	}
	if hasMultiDescendant {
		return unwrappedErrChain{terminal: terminal}
	}
	if singleChainIsInvalidInput(err) {
		return unwrappedErrChain{invalid: true}
	}
	return unwrappedErrChain{terminal: terminal}
}

type errFilterFrame struct {
	node                 error
	parentIdx            int
	hasSuppressedInvalid bool
}

type errFilterTask struct {
	err       error
	parentIdx int
}

func markSuppressedInvalidAncestors(frames []errFilterFrame, parentIdx int) {
	for idx := parentIdx; idx >= 0 && !frames[idx].hasSuppressedInvalid; idx = frames[idx].parentIdx {
		frames[idx].hasSuppressedInvalid = true
	}
}

// filterActionErrorForReport iteratively walks root with an explicit stack
// (no depth cutoff), stripping already-reported branches and ErrInvalidInput
// wrappers/leaves while preserving unaffected business errors. Non-empty
// multi-error frames and their single-wrapper ancestors classify ErrInvalidInput
// whenever their own subtree contains no suppressed ErrInvalidInput branch,
// avoiding both false negatives under pruned==true and double-counting on custom
// recursive-Is multi-error wrappers.
// Mathematical postcondition: reportable == nil || !errors.Is(reportable, ErrInvalidInput).
func filterActionErrorForReport(root error, recorded []error) (hasInvalid, pruned bool, reportable error) {
	work := []errFilterTask{{err: root, parentIdx: -1}}
	var frames []errFilterFrame
	var kept []error

	for len(work) > 0 {
		task := work[len(work)-1]
		work = work[:len(work)-1]
		un := unwrapSingleErrorChain(task.err, recorded)
		if un.suppressed {
			pruned = true
			if task.parentIdx >= 0 && errors.Is(task.err, ErrInvalidInput) {
				markSuppressedInvalidAncestors(frames, task.parentIdx)
			}
			continue
		}
		if un.invalid {
			hasInvalid = true
			pruned = true
			continue
		}
		multi, isMulti := un.terminal.(interface{ Unwrap() []error })
		if !isMulti {
			kept = append(kept, task.err)
			continue
		}
		children := multi.Unwrap()
		frameIdx := len(frames)
		hasNonNil := false
		for _, child := range slices.Backward(children) {
			if child != nil {
				hasNonNil = true
				work = append(work, errFilterTask{err: child, parentIdx: frameIdx})
			}
		}
		if !hasNonNil {
			if singleChainIsInvalidInput(task.err) {
				hasInvalid = true
				pruned = true
				continue
			}
			kept = append(kept, task.err)
			continue
		}
		frames = append(frames, errFilterFrame{
			node:      task.err,
			parentIdx: task.parentIdx,
		})
	}

	for i := range frames {
		if !frames[i].hasSuppressedInvalid && singleChainIsInvalidInput(frames[i].node) {
			hasInvalid = true
			pruned = true
			break
		}
	}

	if len(kept) == 0 {
		return hasInvalid, pruned, nil
	}
	if !pruned {
		return false, false, root
	}
	if len(kept) == 1 {
		return hasInvalid, true, kept[0]
	}
	return hasInvalid, true, errors.Join(kept...)
}

// reportDispatchClassifiedError routes a non-nil dispatch error through D033
// classification: live window bound to the same live writable App ->
// reportWindowError; closed/windowless/mismatched-window with live writable
// App -> recordAppError. Returns true iff the error was actually recorded,
// guaranteeing callers append to reportedErrs ONLY when reported.
func reportDispatchClassifiedError(w *Window, app *App, err error) bool {
	if w != nil && !w.closed && w.app != nil && w.app == app && w.app.isAlive() && !w.app.isVerifyReadOnly() {
		w.reportWindowError(err)
		return true
	}
	if app != nil && app.isAlive() && !app.isVerifyReadOnly() {
		app.recordAppError(err)
		return true
	}
	return false
}

func (a *App) reportedErrMark() int {
	if a.actions == nil {
		return 0
	}
	return len(a.actions.reportedErrs)
}

func (a *App) reportedErrsSince(start int) []error {
	if a.actions == nil || start >= len(a.actions.reportedErrs) {
		return nil
	}
	return a.actions.reportedErrs[start:]
}

func (a *App) recordActionReportedErr(err error) {
	if !a.isAlive() {
		return
	}
	r := a.ensureActions()
	r.reportedErrs = append(r.reportedErrs, err)
}

func (a *App) truncateActionReportedErrs(mark int) {
	if a.actions != nil && mark < len(a.actions.reportedErrs) {
		r := a.actions
		clear(r.reportedErrs[mark:])
		r.reportedErrs = r.reportedErrs[:mark]
	}
}

func (a *App) leaveActionReportDepth(startReported int) {
	a.actionReportDepth--
	if a.actionReportDepth == 0 {
		a.truncateActionReportedErrs(startReported)
	}
}

func (w *Window) dispatchVoidActionWithSingleReport(run func() error) {
	app := w.app
	prevDepth := app.actionReportDepth
	mark := app.reportedErrMark()
	app.actionReportDepth = 0
	defer func() {
		app.truncateActionReportedErrs(mark)
		app.actionReportDepth = prevDepth
	}()
	_ = w.dispatchActionWithSingleReport(run)
}

// dispatchActionWithSingleReport executes run inside the App's single UI-thread
// lexical error-dedup stack. All 3 callers (Cx.Dispatch, activateNodeCore,
// dispatchKeyL4Bindings) guarantee w.app != nil before entering. Always returns
// err unmodified.
func (w *Window) dispatchActionWithSingleReport(run func() error) error {
	app := w.app
	prevDepth := app.actionReportDepth
	app.actionReportDepth = prevDepth + 1
	startReported := app.reportedErrMark()
	defer app.leaveActionReportDepth(startReported)
	err := run()
	if err == nil {
		return nil
	}
	hasInvalid, pruned, reportErr := filterActionErrorForReport(err, app.reportedErrsSince(startReported))
	if reportErr == nil {
		if hasInvalid && reportDispatchClassifiedError(w, app, ErrInvalidInput) && prevDepth > 0 {
			app.recordActionReportedErr(err)
		}
		return err
	}
	if hasInvalid {
		// Record 1 ErrInvalidInput ledger entry without triggering OnError, then
		// pass the purified reportErr so reportWindowError/recordAppError never
		// swallows persistErr.
		_ = reportDispatchClassifiedError(w, app, ErrInvalidInput)
	}
	if reportDispatchClassifiedError(w, app, reportErr) && prevDepth > 0 {
		app.recordActionReportedErr(err)
		if pruned {
			app.recordActionReportedErr(reportErr)
		}
	}
	return err
}

// reportDispatchPreReject routes pre-rejected Cx.Dispatch errors through
// reportDispatchClassifiedError and records err in the caller App's active
// lexical dedup slice ONLY when actually reported inside an active dispatch stack.
func reportDispatchPreReject(w *Window, app *App, err error) error {
	if reportDispatchClassifiedError(w, app, err) && app != nil && app.actionReportDepth > 0 {
		app.recordActionReportedErr(err)
	}
	return err
}

// Dispatch invokes call directly starting from cx's live bound node (falling
// back to the window's active key-action origin when cx has no live eligible
// node) up through ancestors and then the App handler, without modal truncation
// (D033). Non-nil errors are reported once per App lexical dispatch stack.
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
		return reportDispatchPreReject(cx.win, app, errInvalidActionCall)
	}
	w := cx.win
	if w == nil || w.closed || !w.actionDispatchReady() || w.input.inActiveDispatchRevoked() {
		return reportDispatchPreReject(w, app, context.Canceled)
	}
	return w.dispatchActionWithSingleReport(func() error {
		originID := cx.nodeID
		if !originID.Valid() || !nodeEligibleForActionHandler(w.pipeline.tree.arena.resolve(originID)) {
			originID = w.keyActionOriginID()
		}
		return w.dispatchDirect(originID, call)
	})
}

// Activate programmatically activates the live node bound to r in cx's window
// (aligned with (*Ref).Focus and D4475 #2). It enforces UI-thread and writable
// lifecycle phase guards via checkWindowStateWriteAllowed and is a safe no-op
// when r or cx is nil, the window is nil/closed/hidden/inactive/dead/revoked,
// r is unbound or bound only to another window, or the resolved node is dead,
// focus-excluded, or activation-blocked.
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
	w.input.activateNodeCore(t, t.arena.resolve(targetID), true)
}
