package ui

import (
	"errors"
	"fmt"
	"slices"
)

func (w *windowRuntime) focusedNode() *node {
	if w.presented == nil {
		return nil
	}
	if n := w.presented.byID.get(w.focus); n != nil && !n.isHidden() && !w.presented.blocked(n) {
		return n
	}
	return nil
}

// focusSemantic handles Agent/AX focus on a built item or control.
func (w *windowRuntime) focusSemantic(n *node) error {
	if !n.semanticFocusable() {
		return errors.New("element is not focusable")
	}
	if n.focusesRow {
		for row := w.presented.parent(n); row != nil; row = w.presented.parent(row) {
			if l, _ := row.collectionItem(); l != nil {
				n = row
				break
			}
		}
	}
	switch l, i, status := n.liveCollectionItemState(); {
	case l != nil && l.grid != nil:
		if err := collectionStatusError(status); err != nil {
			return err
		}
		if l.gridPick(w.nodeContext(n), i, n.gridItemKey(), pickMove, true) {
			return nil
		}
		if _, _, st := n.liveCollectionItemState(); st != collectionItemOK {
			return collectionStatusError(st) // dropped or disabled by a blur callback
		}
	case l != nil:
		if err := collectionStatusError(status); err != nil {
			return err
		}
		if w.setFocus(l.id, true) {
			l, i, status = n.liveCollectionItemState()
			if l == nil {
				return errGridItemGone // dropped by a blur callback
			}
			if err := collectionStatusError(status); err != nil {
				return err
			}
			l.moveTo(w.nodeContext(n), i, pickOnly)
			w.afterHandler(n.owner, causeEvent, n.id)
			return nil
		}
	case w.setFocus(n.id, true):
		return nil
	}
	return errors.New("focus is held by IME composition")
}

// runInternalCommit executes fn under phaseInternal, drains the resulting
// post-commit batch, and settles safe-exit work or waiters unless runSafeExit
// cancels tail settlement.
func (w *windowRuntime) runInternalCommit(runSafeExit func() bool, fn func()) {
	w.clearIdleIMEPending()
	w.commitPhase = phaseInternal
	drained, finished := false, false
	defer func() {
		if !drained {
			w.clearPendingHostIMEs()
			w.finishDrainPostCommit(0)
		}
		if !finished && !w.inInputDispatch() && !w.inProduceFrame() && !w.building && w.inputExitPhase == inputExitIdle {
			w.clearDeferredSafeExitState()
		}
		if w.commitPhase == phaseIdle {
			w.app.maybeSchedulePendingDisplayRefresh()
		}
	}()
	fn()
	w.setCommitPhase(phaseDraining)
	if w.closed {
		w.clearPendingHostIMEs()
	} else {
		w.flushPendingHostIMEs()
	}
	drained = true
	w.drainPostCommit()
	finished = true
	if runSafeExit != nil && !runSafeExit() {
		return
	}
	if !w.inInputDispatch() && !w.inProduceFrame() && !w.building && !w.closed && w.hasPendingSafeExitWork() {
		w.runInputSafeExit()
	} else if len(w.waiters) != 0 {
		w.resolveWaiters()
	}
}

// setFocus moves focus; IME composition blocks moving focus elsewhere.
func (w *windowRuntime) setFocus(id string, keyboard bool) bool {
	if w.building {
		return w.setFocusCore(id, keyboard, true)
	}
	if w.inFrameOrCommit() {
		return w.setFocusCore(id, keyboard, false)
	}
	var ok bool
	w.runInternalCommit(nil, func() {
		ok = w.setFocusCore(id, keyboard, false)
	})
	return ok
}

//go:noinline
func discardPostCommitEvents() *[]postCommitEvent {
	var discard []postCommitEvent
	return &discard
}

func (w *windowRuntime) setFocusCore(id string, keyboard bool, inBuild bool) bool {
	if w.rechecking {
		return false
	}
	w.verifyMutation()
	if id == w.focus {
		w.noteCandidateFocusMutation()
		w.focusWant = "" // the latest request wins
		if keyboard && id != "" {
			w.revealFocus = true // scrolled into view at the next commit
		}
		wasVisible := w.focusVisible
		w.focusVisible = w.focusVisible || keyboard
		if w.revealFocus && wasVisible && !w.building && !inBuild && w.commitPhase&phasePrePublish == 0 && !w.needsFrame && w.focusAsked == "" && w.presented != nil && (w.app == nil || !w.app.values.hasPendingDerived()) && !w.refAsk.pending() {
			if n := w.presented.byID.get(id); n != nil {
				w.revealFocus = false
				w.scrollIntoView(n)
				return true
			}
		}
		if w.revealFocus && !w.building && !inBuild && w.commitPhase&phasePrePublish == 0 {
			w.revealFocus = false
			w.scrollCommands = append(w.scrollCommands, scrollCommand{id: id, kind: scrollCommandReveal, keyboard: true})
			w.markFocusDirty()
		} else if !wasVisible && w.focusVisible || w.revealFocus {
			w.markFocusDirty()
		}
		return true
	}
	if w.composing {
		return false
	}
	draining := !inBuild && w.commitPhaseKind() == phaseDraining
	if draining && w.postCommitFocusDepth >= maxPostCommitFocusDepth {
		// Do not let attachRef replay a rejected move on the next build.
		if n := w.presentedRef(w.refAsk.focus); n != nil && n.id == id {
			w.refAsk.clearFocus()
		}
		if !w.focusDepthWarned() {
			w.markFocusDepthWarned()
			w.enqueuePostCommitError(fmt.Errorf("ui: Focus reentrancy depth exceeded %d while draining post-commit callbacks; ignoring move to %q", maxPostCommitFocusDepth, id))
		}
		return false
	}
	w.noteCandidateFocusMutation()
	if f := w.presented; f != nil && id != "" && f.blocked(f.byID.get(id)) {
		w.focusWant = id // applied at the next frame if the modal is gone then
		w.markFocusDirty()
		return false
	}
	w.focusWant = "" // the latest request wins
	if keyboard && id != "" {
		w.revealFocus = true // scrolled into view at the next commit
	}
	if draining {
		w.postCommitFocusDepth++
	}
	dst := w.postCommitTarget(inBuild)
	if dst == nil {
		dst = discardPostCommitEvents()
	}
	if keyboard && w.presented != nil {
		// Tab, cx.Focus, Agents and accessibility moving focus outside a
		// popup close it, as a click outside does (D057), except Popover.
		w.enqueueDismissFromFocus(w.presented.byID.get(id), dst)
	}
	prev := w.focusedNode()
	w.leaveDateSegmentTo(prev, id, dst)
	// Focus moving into the field's own menu is not a blur: the menu's Paste
	// must find the text as the user left it.
	if prev != nil && prev.kind == kindTextField && prev.tf.number != nil && !prev.tf.readOnly && !prev.disabled &&
		!onOrIn(id, joinID(prev.id, "menu")) {
		w.numberCommitTo(prev, dst) // on blur
	}
	if prev != nil && prev.kind == kindTextField && prev.tf.onBlur != nil && !prev.tf.readOnly && !prev.disabled &&
		!onOrIn(id, joinID(prev.id, "menu")) {
		*dst = append(*dst, postCommitEvent{
			kind:   postCommitFocusBlur,
			id:     prev.id,
			owner:  prev.owner,
			dir:    prev.ts.layoutDirection,
			th:     w.nodeTheme(prev),
			onBlur: prev.tf.onBlur,
		})
	}
	// Focus coming back from the element's own popup menu (a text field's
	// Copy) finds the field as the menu left it: selection and undo kept.
	back := id != "" && onOrIn(w.focus, joinID(id, "menu"))
	if prev != nil && prev.tf != nil && prev.tf.combo != nil {
		prev.tf.combo.state.close()
	}
	w.setFocusID(id)
	w.focusVisible = keyboard
	if isEditor(prev) {
		if st := w.states[prev.id]; st != nil && st.edit != nil {
			w.closeCompletion(prev, st.edit)
		}
	}
	if id != "" && !back {
		if n := w.focusedNode(); n != nil && n.kind == kindTextField {
			if ed := w.fieldEdit(n); ed != nil {
				if isEditor(n) {
					w.prepareFocusCompletion(n, ed, dst)
				}
			}
		}
	}
	w.markFocusDirty()
	return true
}

func (w *windowRuntime) requestFocus(id string) { w.setFocus(id, true) }

// focusState is the window's focus at some point: the focused ID, the one
// before it and whether the ring shows.
type focusState struct {
	focus, before string
	visible       bool
}

// modalReturn is where focus returns when a modal closes.
type modalReturn struct {
	modal, focus string
	visible      bool
}

// commitModalFocus returns the focus to where it was when a modal that has
// closed appeared, if the focus was lost with it (APG dialog pattern), and
// remembers where it is when a modal appears; at is the focus at the start
// of the commit. A Dialog or an Overlay closed by a button gives the focus
// back to the element that opened it.
func (w *windowRuntime) commitModalFocus(f *frame, newModal bool, at focusState) {
	// Each Popover gets a fresh layer on a full build. Apply Escape's modal
	// scope to pointer and non-pointer light dismissal, leaving menus alone.
	if f.modal != nil {
		for _, root := range f.root.children[1:] {
			if a := root.layer; a != nil && a.popover && f.blocked(root) {
				a.noBackdropDismiss = true
			}
		}
	}

	back, fallback := modalReturn{}, ""
	var closed []string // modals closed in this commit
	for len(w.modalFocus) > 0 {
		top := w.modalFocus[len(w.modalFocus)-1]
		if m := f.byID.get(top.modal); m != nil && m.modal && !m.isHidden() {
			break
		}
		w.modalFocus = w.modalFocus[:len(w.modalFocus)-1]
		closed = append(closed, top.modal)
		if n := f.byID.get(top.focus); back.focus == "" && n != nil && n.focusable && !n.isHidden() && !n.disabled {
			if f.blocked(n) {
				// Under a modal that appeared meanwhile: it returns
				// there when that one closes.
				fallback = top.focus
			} else {
				back = top
			}
		}
	}
	if back.focus != "" && w.focus == "" {
		w.setFocusID(back.focus)
		w.focusVisible = back.visible
		w.markDirty()
	}
	if !newModal || f.modal.id == "" {
		return
	}
	saved := ""
	for _, id := range [...]string{at.focus, at.before, fallback} {
		// An element of a modal that closed meanwhile (a dialog replaced
		// by another) is gone for good; one merely absent may come back.
		inClosed := slices.ContainsFunc(closed, func(m string) bool { return onOrIn(id, m) })
		if n := f.byID.get(id); id != "" && !inClosed && (n == nil || !f.contains(f.modal, n)) {
			saved = id
			break
		}
	}
	w.modalFocus = append(w.modalFocus, modalReturn{modal: f.modal.id, focus: saved, visible: at.visible})
}

func (w *windowRuntime) moveFocus(delta int) {
	f := w.presented
	if f == nil {
		return
	}
	// After the move: closing a popup on the way may ask for focus too.
	defer w.refAsk.userMovedFocus()
	if cell := f.gridCellOf(f.byID.get(w.focus), f.modal); cell != nil {
		w.moveGridTab(cell, delta)
		return
	}
	list := f.focusOrderWith(w.toolbarFocus)
	if len(list) == 0 {
		return
	}
	if fo := f.byID.get(w.focus); fo != nil {
		// Tab cycles inside a WebView's built-in dialog.
		if card := webDialogOf(f, fo); card != nil && f.contains(card, fo) {
			inside := list[:0]
			for _, n := range list {
				if f.contains(card, n) {
					inside = append(inside, n)
				}
			}
			if list = inside; len(list) == 0 {
				return
			}
		}
	}
	idx := -1
	for i, n := range list {
		if n.id == w.focus {
			idx = i
			break
		}
	}
	if idx < 0 {
		if g := f.rovingTabOwner(f.byID.get(w.focus)); g != nil {
			// Focus is on a non-stop item inside a roving group (e.g. an
			// unselected radio): Tab moves on from the group's stop.
			idx = slices.IndexFunc(list, func(n *node) bool { return f.rovingTabOwner(n) == g })
		}
	}
	if !w.app.effectiveFullKeyboardAccess() {
		start := idx
		if start < 0 {
			if delta > 0 {
				start = len(list) - 1
			} else {
				start = 0
			}
		}
		for step := 1; step <= len(list); step++ {
			cand := (start + step*delta + len(list)) % len(list)
			if partialKeyboardFocusTarget(list[cand]) {
				w.moveFocusTo(list[cand])
				return
			}
		}
		return
	}
	switch {
	case idx < 0 && delta > 0:
		idx = 0
	case idx < 0:
		idx = len(list) - 1
	default:
		idx = (idx + delta + len(list)) % len(list)
	}
	w.moveFocusTo(list[idx])
}

func (w *windowRuntime) focusTargetValid(id string) bool {
	f := w.presented
	if f == nil || id == "" {
		return false
	}
	n := f.byID.get(id)
	return n != nil && n.takesFocus() && !n.isHidden() && !f.blocked(n)
}

func (w *windowRuntime) moveFocusTo(target *node) {
	if target == nil {
		return
	}
	if target.id == w.focus {
		w.setFocus(target.id, true)
		return
	}
	if w.rechecking || w.composing {
		return
	}
	if f := w.presented; f != nil && f.blocked(target) {
		w.setFocus(target.id, true)
		return
	}
	if w.presented != nil {
		if !w.inFrameOrCommit() && !w.building {
			w.runInternalCommit(func() bool {
				return w.closed || !w.focusTargetValid(target.id)
			}, func() {
				w.enqueueDismissFromFocus(target, &w.postCommit)
			})
		} else if dst := w.postCommitTarget(w.building); dst != nil {
			w.enqueueDismissFromFocus(target, dst)
		}
	}
	if w.closed || !w.focusTargetValid(target.id) {
		return
	}
	w.setFocus(target.id, true)
}

func partialKeyboardFocusTarget(n *node) bool {
	if n == nil {
		return false
	}
	if n.tf != nil || n.kind == kindWebView || n.list != nil {
		return true
	}
	switch n.role {
	case RoleTextField, RoleSearchBox, RoleSpinButton, RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid, RoleGrid:
		return true
	}
	return false
}

// scrollIntoView adjusts scroll containers so n is visible.
func (w *windowRuntime) scrollIntoView(n *node) {
	box := n.bounds
	changed := false
	for f, c := w.presented, n; f.parent(c) != nil; c = f.parent(c) {
		p := f.parent(c)
		box = box.translate(f.toParentSpace(c)) // past a layer root: to its anchor's content
		if p.scrollable {
			box = box.translate(p.scrollShift()) // to p's own space
			to, scrolled := w.scrollToShowTarget(p, box, n)
			changed = changed || scrolled
			box.X -= (to.X - p.scroll.X) * p.zoom
			box.Y -= (to.Y - p.scroll.Y) * p.zoom
			if visible := box.Intersect(p.paddingBox()); !visible.Empty() {
				box = visible
			}
		}
	}
	if changed {
		w.markDirty()
	}
}

// scrollToShow immediately scrolls p to reveal box, the bounds in p's own
// space of a descendant after any inner containers are scrolled.
func (w *windowRuntime) scrollToShow(p *node, box Rect) (Point, bool) {
	return w.scrollToShowTarget(p, box, nil)
}

func (w *windowRuntime) scrollToShowTarget(p *node, box Rect, target *node) (Point, bool) {
	st := w.state(p.id)
	before := st.scroll
	canceled := w.cancelScroll(p.id)
	if canceled {
		st.setScroll(p.scroll)
	}
	leftInset, rightInset, skipX := w.presented.tablePinRevealInsets(p, target)
	to := revealScrollTargetWithInsets(p, box, st.scroll, w.presented.scale, leftInset, rightInset, skipX)
	st.setScroll(to)
	return to, canceled || to != before || to != p.scroll
}
