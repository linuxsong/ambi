package ui

// candidateFocusSnapshot captures the window's pre-candidate focus state and
// layer dismissal mutations so a failed full build can restore them cleanly
// without leaking uncommitted build-time focus changes.
type candidateFocusSnapshot struct {
	saved             bool
	focus             string
	focusBefore       string
	focusVisible      bool
	focusWant         string
	revealFocus       bool
	dismissedReplaced bool
	prevDismissedIn   *frame
	prevDismissed     map[*node]bool
	addedDismiss      []*node
}

func (s *candidateFocusSnapshot) clearFocusFields() {
	s.saved = false
	s.focus = ""
	s.focusBefore = ""
	s.focusVisible = false
	s.focusWant = ""
	s.revealFocus = false
}

func (s *candidateFocusSnapshot) reset() {
	s.clearFocusFields()
	s.dismissedReplaced = false
	s.prevDismissedIn = nil
	s.prevDismissed = nil
	if len(s.addedDismiss) != 0 {
		clear(s.addedDismiss)
		s.addedDismiss = s.addedDismiss[:0]
	}
}

// frameTx holds uncommitted per-build-attempt candidate state that must stay
// isolated from committed window state until Boundary 1 reconciliation.
type frameTx struct {
	// pendingStyleWatch tracks element IDs whose style-read watch registration
	// was added, updated, or explicitly cleared (nil sentinel) during this
	// build attempt. It survives relayout passes and is reconciled sparsely at
	// commit Boundary 1 or discarded on build failure.
	pendingStyleWatch map[string]*nodeBuild
	// candidateStyleDirty records element IDs whose state style fields changed
	// during the build attempt while matched by pendingStyleWatch or by a
	// build-time focus change. Consumed by classifyRestyle on the next pass,
	// or promoted to committed styleDirty on commit if no subsequent pass ran.
	candidateStyleDirty map[string]struct{}
	// styleCommitPending marks that frameTxScratch holds a successfully built
	// candidate frame awaiting Boundary 1 reconciliation.
	styleCommitPending bool
	// focusNeedsFrame defers build-time focus markDirty requests until
	// Boundary 1 commit so a failed build cannot leave an idle frame spin.
	focusNeedsFrame bool
	focus           candidateFocusSnapshot
}

func (tx *frameTx) reset() {
	if tx == nil {
		return
	}
	clear(tx.pendingStyleWatch)
	clear(tx.candidateStyleDirty)
	tx.styleCommitPending = false
	tx.focusNeedsFrame = false
	tx.focus.reset()
}

func (tx *frameTx) setPendingStyleWatch(id string, nb *nodeBuild) {
	if id == "" {
		return
	}
	if tx.pendingStyleWatch == nil {
		tx.pendingStyleWatch = make(map[string]*nodeBuild)
	}
	tx.pendingStyleWatch[id] = nb
}

func (tx *frameTx) hasPendingStyleWatch(id string) bool {
	if tx == nil || len(tx.pendingStyleWatch) == 0 {
		return false
	}
	_, ok := tx.pendingStyleWatch[id]
	return ok
}

func (tx *frameTx) noteCandidateStyleDirty(id string) {
	if id == "" {
		return
	}
	if tx.candidateStyleDirty == nil {
		tx.candidateStyleDirty = make(map[string]struct{})
	}
	tx.candidateStyleDirty[id] = struct{}{}
}

// activeFrameTx returns the active candidate build transaction when a full
// build attempt is running on a live, non-verifying, non-rechecking window.
func (w *windowRuntime) activeFrameTx() *frameTx {
	if w == nil || w.frameTx == nil || w.rechecking || w.verifying() || w.closed {
		return nil
	}
	return w.frameTx
}

func (w *windowRuntime) acquireFrameTx() *frameTx {
	tx := w.frameTxScratch
	if tx == nil {
		tx = &frameTx{}
		w.frameTxScratch = tx
	}
	tx.reset()
	return tx
}

// noteCandidateStyleState checks whether an element state change during a
// candidate build attempt matches an uncommitted style watch and records it
// in candidateStyleDirty without polluting committed styleDirty.
func (w *windowRuntime) noteCandidateStyleState(id string, field stateFields) {
	if id == "" || field&stateStyleFields == 0 {
		return
	}
	tx := w.activeFrameTx()
	if tx == nil || len(tx.pendingStyleWatch) == 0 {
		return
	}
	nb := tx.pendingStyleWatch[id]
	if nb == nil || stateFields(nb.styleReads)&field == 0 {
		return
	}
	tx.noteCandidateStyleDirty(id)
	delete(w.paintStyles, id)
	delete(w.verifyPaintFallback, id)
}

func (w *windowRuntime) setStateHovered(id string, st *elemState, v bool) {
	if st != nil && st.setHovered(v) {
		w.noteCandidateStyleState(id, stateHover)
	}
}

func (w *windowRuntime) setStatePressed(id string, st *elemState, v bool) {
	if st != nil && st.setPressed(v) {
		w.noteCandidateStyleState(id, statePress)
	}
}

func (w *windowRuntime) setStateDragging(id string, st *elemState, v bool) {
	if st != nil && st.setDragging(v) {
		w.noteCandidateStyleState(id, stateDragging)
	}
}

func (w *windowRuntime) setStateDragOver(id string, st *elemState, v bool) {
	if st != nil && st.setDragOver(v) {
		w.noteCandidateStyleState(id, stateDragOver)
	}
}

func (w *windowRuntime) setCommittedStyleWatch(id string, st *elemState, nb *nodeBuild) {
	if st == nil || id == "" {
		return
	}
	if st.styleWatch == nil {
		st.styleWatch = &styleWatch{w: w, id: id}
	}
	st.styleWatch.nb = nb
	if w.activeStyleWatches == nil {
		w.activeStyleWatches = make(map[string]*elemState)
	}
	w.activeStyleWatches[id] = st
}

func (w *windowRuntime) clearCommittedStyleWatch(id string, st *elemState) {
	if st != nil {
		st.styleWatch = nil
	}
	if id != "" && len(w.activeStyleWatches) != 0 {
		delete(w.activeStyleWatches, id)
	}
}
