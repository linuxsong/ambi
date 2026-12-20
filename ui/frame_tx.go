package ui

// candidateFocusSnapshot captures the window's pre-candidate focus state and
// deduplicates build-time layer dismissals so a failed full build can restore
// focus cleanly without mutating committed dismissal state.
type candidateFocusSnapshot struct {
	saved        bool
	focus        string
	focusBefore  string
	focusVisible bool
	focusWant    string
	revealFocus  bool
	addedDismiss []*node
}

func (s *candidateFocusSnapshot) clearFocusFields() {
	s.saved = false
	s.focus = ""
	s.focusBefore = ""
	s.focusVisible = false
	s.focusWant = ""
	s.revealFocus = false
}

func (s *candidateFocusSnapshot) clearAddedDismiss() {
	if len(s.addedDismiss) != 0 {
		clear(s.addedDismiss)
		s.addedDismiss = s.addedDismiss[:0]
	}
}

func (s *candidateFocusSnapshot) reset() {
	s.clearFocusFields()
	s.clearAddedDismiss()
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

// styleWatchAllowed reports whether live style-watch and build-transaction
// state may be updated on w.
func (w *windowRuntime) styleWatchAllowed() bool {
	return w != nil && !w.verifying() && !w.rechecking && !w.closed
}

// activeFrameTx returns the active candidate build transaction when a full
// build attempt is running on a live, non-verifying, non-rechecking window.
func (w *windowRuntime) activeFrameTx() *frameTx {
	if !w.styleWatchAllowed() || w.frameTx == nil {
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

// markStyleWatchPendingClear records a nil sentinel in pendingStyleWatch when
// id currently holds a committed or candidate watch. The zero-watch fast path
// performs no map lookups.
func (w *windowRuntime) markStyleWatchPendingClear(id string) {
	tx := w.activeFrameTx()
	if tx == nil || (len(w.activeStyleWatches) == 0 && len(tx.pendingStyleWatch) == 0) {
		return
	}
	if w.activeStyleWatches[id] != nil || tx.pendingStyleWatch[id] != nil {
		tx.setPendingStyleWatch(id, nil)
	}
}

func (w *windowRuntime) consumeCandidateStyleDirty() {
	tx := w.activeFrameTx()
	if tx == nil || len(tx.candidateStyleDirty) == 0 {
		return
	}
	for id := range tx.candidateStyleDirty {
		if st := w.states[id]; st != nil {
			st.staleReaders()
		}
		delete(w.paintStyles, id)
		delete(w.verifyPaintFallback, id)
	}
	clear(tx.candidateStyleDirty)
}

func (w *windowRuntime) styleWatchSupersededInTx(id string, committed *nodeBuild) bool {
	tx := w.activeFrameTx()
	if tx == nil || len(tx.pendingStyleWatch) == 0 {
		return false
	}
	nb, ok := tx.pendingStyleWatch[id]
	return ok && nb != committed
}

func (w *windowRuntime) activeStyleWatchMatching(id string, nb *nodeBuild) *elemState {
	st := w.activeStyleWatches[id]
	if st != nil && st.styleWatch != nil && st.styleWatch.nb == nb {
		return st
	}
	return nil
}

// migrateStyleWatchOnDetach redirects an active candidate or committed watch
// matching old to the cloned construction data without overwriting a pending
// nil sentinel or mutating committed styleWatch before commit.
func (w *windowRuntime) migrateStyleWatchOnDetach(id string, old, cloned *nodeBuild) {
	if id == "" || !w.styleWatchAllowed() {
		return
	}
	if tx := w.activeFrameTx(); tx != nil {
		// Across relayout passes pendingStyleWatch preserves the same styleReads
		// provenance, and Boundary 1 reconciles solely against winning f.byID.get(id).
		if pending, ok := tx.pendingStyleWatch[id]; ok {
			if pending == old {
				tx.setPendingStyleWatch(id, cloned)
			}
			return
		}
		if w.activeStyleWatchMatching(id, old) != nil {
			tx.setPendingStyleWatch(id, cloned)
		}
		return
	}
	if st := w.activeStyleWatchMatching(id, old); st != nil {
		st.styleWatch.nb = cloned
	}
}

// reconcileStyleWatchID synchronizes id's committed styleWatch and sparse
// activeStyleWatches entry against the winning frame f as the single source of
// truth.
func (w *windowRuntime) reconcileStyleWatchID(f *frame, id string) {
	if id == "" {
		return
	}
	fn := f.byID.get(id)
	st := w.states[id]
	if fn != nil && fn.styleReads != 0 && id != w.dropStyleWatch && st != nil {
		w.setCommittedStyleWatch(id, st, fn.nodeBuild)
		return
	}
	if st != nil {
		w.clearCommittedStyleWatch(id, st)
	} else if active := w.activeStyleWatches[id]; active != nil {
		w.clearCommittedStyleWatch(id, active)
	}
}

func (w *windowRuntime) reconcileNonInheritedStyleWatches(f *frame) {
	for id, st := range w.activeStyleWatches {
		fn := f.byID.get(id)
		if fn == nil || fn.styleReads == 0 || id == w.dropStyleWatch || w.states[id] != st {
			w.clearCommittedStyleWatch(id, st)
		} else if st.styleWatch == nil || st.styleWatch.nb != fn.nodeBuild {
			w.setCommittedStyleWatch(id, st, fn.nodeBuild)
		}
	}
}

// reconcileStyleWatches commits sparse candidate styleWatch updates and clears
// watches on removed or replaced nodes against the winning frame f before
// commitLiveness, focus reconciliation, and capture cancellation run.
func (w *windowRuntime) reconcileStyleWatches(f *frame, cancelID string, cancelState *elemState) {
	if cancelState != nil {
		w.clearCommittedStyleWatch(cancelID, cancelState)
	}
	tx := w.frameTxScratch
	hasTx := tx != nil && tx.styleCommitPending
	if !hasTx && len(w.styleDirty) == 0 && len(w.activeStyleWatches) == 0 && len(w.dropBuf) == 0 {
		return
	}
	if hasTx {
		for id := range tx.pendingStyleWatch {
			w.reconcileStyleWatchID(f, id)
		}
	}
	for id := range w.styleDirty {
		w.reconcileStyleWatchID(f, id)
	}
	if f.inherited {
		for _, o := range w.dropBuf {
			if o != nil && o.id != "" && o.styleReads != 0 {
				w.reconcileStyleWatchID(f, o.id)
			}
		}
	} else if len(w.activeStyleWatches) != 0 {
		w.reconcileNonInheritedStyleWatches(f)
	}
	w.pruneStyleDirty(w.styleFrameSeq)
	if !hasTx {
		return
	}
	for id := range tx.candidateStyleDirty {
		if st := w.activeStyleWatches[id]; st != nil && st.styleWatch != nil {
			w.styleStateChanged(id)
		}
	}
	focusNeedsFrame := tx.focusNeedsFrame
	tx.reset()
	if focusNeedsFrame && !w.closed {
		w.markDirty()
	}
}

// reconcileCandidateFocusSideEffects applies deferred build-time focus side
// effects once at Boundary 1 against the transition from the pre-candidate
// focus baseline to the winning frame's focus.
func (w *windowRuntime) reconcileCandidateFocusSideEffects(prev, f *frame) {
	tx := w.frameTxScratch
	if tx == nil || !tx.styleCommitPending || !tx.focus.saved {
		return
	}
	oldFocus, oldVisible := tx.focus.focus, tx.focus.focusVisible
	tx.focus.reset()
	if oldFocus != w.focus {
		w.applyFocusSideEffects(oldFocus, oldVisible, w.focus, prev, f)
	}
}

func (w *windowRuntime) promoteCommittedFocusStyleDirty(id string) {
	if id == "" {
		return
	}
	st := w.states[id]
	if st == nil || st.styleWatch == nil || st.styleWatch.nb == nil {
		return
	}
	if stateFields(st.styleWatch.nb.styleReads)&stateFocus != 0 {
		w.styleStateChanged(id)
	}
}

// noteCandidateFocusMutation captures the pre-candidate focus fields on the
// first build-time focus mutation, or hands off any deferred build-time focus
// effects and style dirtying when a legitimate inter-pass handler mutates focus
// between passes.
func (w *windowRuntime) noteCandidateFocusMutation() {
	tx := w.activeFrameTx()
	if tx == nil {
		return
	}
	if !w.building {
		if tx.focus.saved {
			oldFocus, oldVisible := tx.focus.focus, tx.focus.focusVisible
			if oldFocus != w.focus {
				w.applyFocusSideEffects(oldFocus, oldVisible, w.focus, w.presented, w.presented)
			}
			w.promoteCommittedFocusStyleDirty(oldFocus)
			if w.focus != oldFocus {
				w.promoteCommittedFocusStyleDirty(w.focus)
			}
			focusChanged := oldFocus != w.focus ||
				oldVisible != w.focusVisible ||
				tx.focus.focusWant != w.focusWant ||
				tx.focus.revealFocus != w.revealFocus ||
				tx.focusNeedsFrame
			if focusChanged && w.interPass != nil {
				w.interPass.notePairedMarkDirty()
			}
		}
		tx.focus.clearFocusFields()
		tx.focusNeedsFrame = false
		return
	}
	if !tx.focus.saved {
		tx.focus.saved = true
		tx.focus.focus = w.focus
		tx.focus.focusBefore = w.focusBefore
		tx.focus.focusVisible = w.focusVisible
		tx.focus.focusWant = w.focusWant
		tx.focus.revealFocus = w.revealFocus
	}
}

// markFocusDirty defers build-time focus scheduling until Boundary 1 commit so
// a failed build cannot leave an idle frame spin, pairs inter-pass focus
// updates with the upcoming pass, and marks dirty immediately outside builds.
func (w *windowRuntime) markFocusDirty() {
	if tx := w.activeFrameTx(); tx != nil && w.building {
		tx.focusNeedsFrame = true
		return
	}
	if w.interPass != nil {
		w.markDirtyPaired()
		return
	}
	w.markDirty()
}

// restoreCandidateFocus reverts uncommitted build-time focus fields after a
// failed full build on a live window.
func (w *windowRuntime) restoreCandidateFocus(tx *frameTx) {
	if tx == nil || w.closed {
		return
	}
	snap := &tx.focus
	if snap.saved {
		oldFocus := w.focus
		w.focus = snap.focus
		w.focusBefore = snap.focusBefore
		w.focusVisible = snap.focusVisible
		w.focusWant = snap.focusWant
		w.revealFocus = snap.revealFocus
		if oldFocus != w.focus {
			w.accessibleText = nil
			w.bumpKillSeq()
		}
	}
	snap.reset()
}
