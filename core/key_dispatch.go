package core

import (
	"errors"
	"fmt"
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

func (r *inputRouter) activateNode(t *treeStore, target *RenderNode) {
	if t == nil || !nodeEligibleForKeyInput(t, target) || target.cold == nil || target.cold.interact == nil {
		return
	}
	targetID := target.id
	onClick := target.cold.interact.onClick
	call := target.cold.interact.actionCall
	if onClick != nil {
		r.withNodeEventCx(t, target, onClick)
	}
	if isEmptyActionCall(call) || r.inActiveDispatchRevoked() {
		return
	}
	if !nodeEligibleForKeyInput(t, t.arena.resolve(targetID)) {
		return
	}
	if err := r.win.dispatchDirect(targetID, call); err != nil {
		r.win.reportWindowError(err)
	}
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

func (w *Window) dispatchKeyL2Activate(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent, epoch uint64) bool {
	if w.focus.pendingSeq != focusSeqBefore || ev.Modifiers != ModifierNone {
		return false
	}
	if ev.Key != KeyEnter && ev.Key != KeySpace {
		return false
	}
	fn := w.input.resolveLiveKeyTarget(focusedID)
	if fn == nil || !keyActivatable(t, fn) {
		return false
	}
	if ev.Key == KeySpace && isLinkSemanticNode(fn) {
		return false
	}
	if ev.Repeat {
		return true
	}
	suppress := w.input.dismissOverlaysForActivation(t, fn, epoch)
	if w.input.dispatchRevoked() || suppress || w.focus.pendingSeq != focusSeqBefore || w.focus.nodeID != focusedID {
		return true
	}
	fn = w.input.resolveLiveKeyTarget(focusedID)
	if fn == nil || !keyActivatable(t, fn) {
		return true
	}
	w.input.activateNode(t, fn)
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
		handled, err := w.dispatchIndirectInScope(fromID, call, activeModalNode(w.input.tree()))
		if handled {
			if err != nil {
				w.reportWindowError(err)
			}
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
	idx := findFocusedTabStopIndex(t, stops, focusedID)
	nextID := pickNextTabStop(t, stops, idx, reverse)
	if !nextID.Valid() {
		return
	}
	w.requestFocusNode(nextID)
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
		if isSameLayerDescendantOrSelf(t.arena.resolve(stopID), owner) {
			return pos
		}
	}
	return -1
}

func pickNextTabStop(t *treeStore, stops []NodeID, idx int, reverse bool) NodeID {
	count := len(stops)
	delta := 1
	start := 0
	if reverse {
		delta = -1
		start = count - 1
	}
	if idx >= 0 {
		start = (idx + delta + count) % count
	}
	cand := start
	for range count {
		if resolved := resolveTabStopForFKA(t, stops[cand]); resolved.Valid() {
			return resolved
		}
		cand = (cand + delta + count) % count
	}
	return 0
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
			r.withNodeEventCx(t, cur, func(cx *Cx) {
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
