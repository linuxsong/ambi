package ui

import (
	"fmt"
	"maps"
)

// verifyBuildTape holds the callback inputs from the last full build. Repaint
// verification reuses values, never effects from an earlier frame. In particular,
// replaying a List row must not repeat an old Notify, focus or scroll request.
type verifyBuildTape struct {
	calls      map[string][]verifyCall
	memo       map[string]any
	states     map[string]divStyleState
	imageSizes map[*ImageData][][2]int
}

func (w *windowRuntime) saveVerifyBuild(f *frame) {
	p := w.verify
	if f == nil || p == nil || p.replaying {
		return
	}
	tape := &verifyBuildTape{
		calls: make(map[string][]verifyCall, len(p.calls)), memo: maps.Clone(p.memo),
		states: make(map[string]divStyleState, f.byID.len()),
	}
	if len(p.imageSizes) > 0 {
		tape.imageSizes = make(map[*ImageData][][2]int, len(p.imageSizes))
		for img, q := range p.imageSizes {
			if len(q.sizes) > 0 {
				tape.imageSizes[img] = append([][2]int(nil), q.sizes...)
			}
		}
	}
	for key, calls := range p.calls {
		// Cached Render and component outputs normally live in viewEntry.
		// Retain value-only records for D200's non-cached components and
		// empty view outputs, which the full oracle must traverse again.
		tape.calls[key] = verifyCallValues(calls)
	}
	f.byID.each(func(id string, n *node) { tape.states[id] = w.verifyStyleState(n) })
	f.verifyBuild, f.verifyStyles = tape, nil
}

func verifyCallValues(calls []verifyCall) []verifyCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]verifyCall, len(calls))
	for i, call := range calls {
		out[i].value = call.value
	}
	return out
}

func (w *windowRuntime) verifyStyleState(n *node) divStyleState {
	state := divStyleState{Disabled: n.disabled, Focused: w.focus == n.id}
	if st := w.states[n.id]; st != nil {
		state.Hovered, state.Pressed = st.hovered, st.pressed
		state.Dragging, state.DragOver = st.dragging, st.dragOver
	}
	return state
}

// repaintVerification snapshots mutable state before any animation advances.
// It records only this repaint's inputs; the full oracle gets a merged tape,
// and still resolves styles, transitions, layout, semantics and paint itself.
type repaintVerification struct {
	w, shadow *windowRuntime
	previous  *verifyPass
	current   *verifyPass
	changed   map[string]bool
}

func (w *windowRuntime) beginVerifyRepaint() *repaintVerification {
	if !w.verifyIncremental {
		return nil
	}
	shadow := w.verificationClone()
	w.restoreShadowVerifyRetries(shadow)
	s := &repaintVerification{
		w: w, shadow: shadow, previous: w.verify,
		current: newVerifyPass(), changed: make(map[string]bool),
	}
	w.verify = s.current
	return s
}

func (s *repaintVerification) style(id string) {
	if s != nil {
		// The presence of an ID matters even when its new state invokes no
		// callbacks: the old state's entire group must then be removed.
		s.changed[id] = true
	}
}

func (s *repaintVerification) close() {
	if s != nil {
		s.w.verify = s.previous
	}
}

func (s *repaintVerification) fallback() {
	if s == nil {
		return
	}
	w := s.w
	w.verifyPaintFallback = make(map[string][]verifyCall, len(s.changed))
	for id := range s.changed {
		w.verifyPaintFallback[id] = verifyCallValues(s.current.calls["state style:"+id])
	}
}

// replayPreparedStyle imports callback values consumed during classification.
// A relayout can consume the same prepared style in several full build passes;
// each pass needs its own tape even though the application callback ran once.
func (w *windowRuntime) replayPreparedStyle(id string) {
	p := w.verify
	if p == nil || p.replaying {
		return
	}
	key := "state style:" + id
	for _, call := range w.verifyPaintFallback[id] {
		p.calls[key] = append(p.calls[key], call)
		p.events = append(p.events, verifyEvent{key: key, call: call})
	}
}

func (s *repaintVerification) finish(f *frame) error {
	if s == nil {
		return nil
	}
	w := s.w
	base := w.presented.verifyBuild
	if base == nil {
		return fmt.Errorf("ui: incremental verification: repaint has no full-build callback tape")
	}
	styles := maps.Clone(w.presented.verifyStyles)
	if styles == nil {
		styles = make(map[string][]verifyCall)
	}
	for id := range s.changed {
		n := f.byID.get(id)
		if n == nil {
			return fmt.Errorf("ui: incremental verification: repaint style %q has no node", id)
		}
		if w.verifyStyleState(n) == base.states[id] {
			delete(styles, id)
		} else {
			styles[id] = verifyCallValues(s.current.calls["state style:"+id])
		}
	}
	merged := &verifyPass{repaint: true, calls: maps.Clone(base.calls), memo: maps.Clone(base.memo)}
	if len(base.imageSizes) > 0 {
		merged.imageSizes = make(map[*ImageData]*verifyImageSizeQueue, len(base.imageSizes))
		for img, sizes := range base.imageSizes {
			merged.imageSizes[img] = &verifyImageSizeQueue{sizes: sizes}
		}
	}
	for id, calls := range styles {
		merged.calls["state style:"+id] = calls
	}
	for key, calls := range s.current.calls {
		merged.calls[key] = calls
	}
	for id := range s.changed {
		// A transition from hovered to idle often has zero style callbacks.
		// Assigning nil replaces the full-build tape's old callback group.
		merged.calls["state style:"+id] = s.current.calls["state style:"+id]
	}
	maps.Copy(merged.memo, s.current.memo)
	s.shadow.gen = f.gen
	s.shadow.verifyValueReaders = &w.values
	s.shadow.verify = merged.replay()
	rebuilt, again, err := s.shadow.buildPassUnchecked(true)
	if err != nil {
		return fmt.Errorf("ui: incremental verification: repaint full rebuild: %w", err)
	}
	if again != passDone {
		return fmt.Errorf("ui: incremental verification: repaint full rebuild requested relayout")
	}
	if err := compareFrames(f, rebuilt); err != nil {
		return err
	}
	f.verifyBuild, f.verifyStyles = base, styles
	return nil
}

type verifyRetryEntry struct {
	output uint64
}

// verifyRetryLedger records component boundaries whose current dirty flag arose
// solely from rolling back failed candidate overrides or Value-read retries
// back to committed outputs, rather than any intervening real invalidation.
type verifyRetryLedger struct {
	retry               map[valueReaderKey]verifyRetryEntry
	realDuringCandidate map[valueReaderKey]struct{}
}

func (w *windowRuntime) ensureVerifyRetry() *verifyRetryLedger {
	if w.verifyRetry == nil {
		w.verifyRetry = &verifyRetryLedger{}
	}
	return w.verifyRetry
}

func (w *windowRuntime) beginVerifyCandidate() {
	w.verifyCandidate = true
	if l := w.verifyRetry; l != nil && l.realDuringCandidate != nil {
		clear(l.realDuringCandidate)
	}
}

func (w *windowRuntime) endVerifyCandidate() {
	w.verifyCandidate = false
	if l := w.verifyRetry; l != nil && l.realDuringCandidate != nil {
		clear(l.realDuringCandidate)
	}
}

func (w *windowRuntime) clearVerifyRetryOnFullCommit() {
	w.verifyCandidate = false
	if l := w.verifyRetry; l != nil {
		if l.retry != nil {
			clear(l.retry)
		}
		if l.realDuringCandidate != nil {
			clear(l.realDuringCandidate)
		}
	}
}

func (w *windowRuntime) deleteVerifyRetry(owner View, comp Element) {
	if l := w.verifyRetry; l != nil && l.retry != nil && comp != nil {
		delete(l.retry, valueReaderKey{owner, comp, valueBuild})
	}
}

func (w *windowRuntime) noteRealComponentInvalidation(owner View, comp Element) {
	if comp == nil {
		return
	}
	l := w.verifyRetry
	if l == nil && !w.verifyCandidate {
		return
	}
	key := valueReaderKey{owner, comp, valueBuild}
	if l != nil && l.retry != nil {
		delete(l.retry, key)
	}
	if w.verifyCandidate {
		if l == nil {
			l = w.ensureVerifyRetry()
		}
		if l.realDuringCandidate == nil {
			l.realDuringCandidate = make(map[valueReaderKey]struct{})
		}
		l.realDuringCandidate[key] = struct{}{}
	}
}

func (w *windowRuntime) hasVerifyRetry(key valueReaderKey, out uint64) bool {
	l := w.verifyRetry
	if l == nil || out == 0 {
		return false
	}
	if _, blocked := l.realDuringCandidate[key]; blocked {
		return false
	}
	entry, ok := l.retry[key]
	return ok && entry.output != 0 && entry.output == out
}

func (w *windowRuntime) noteCandidatePreDirty(owner View, comp Element, curDirty bool, out uint64) {
	if !curDirty || comp == nil || !w.verifyCandidate {
		return
	}
	l := w.verifyRetry
	if l == nil {
		return
	}
	key := valueReaderKey{owner, comp, valueBuild}
	if w.hasVerifyRetry(key, out) {
		return
	}
	if l.retry != nil {
		delete(l.retry, key)
	}
	if l.realDuringCandidate == nil {
		l.realDuringCandidate = make(map[valueReaderKey]struct{})
	}
	l.realDuringCandidate[key] = struct{}{}
}

func (w *windowRuntime) recordVerifyRetryRollback(owner View, comp Element, out uint64) {
	if comp == nil || out == 0 {
		return
	}
	key := valueReaderKey{owner, comp, valueBuild}
	l := w.ensureVerifyRetry()
	if _, blocked := l.realDuringCandidate[key]; blocked {
		if l.retry != nil {
			delete(l.retry, key)
		}
		return
	}
	if l.retry == nil {
		l.retry = make(map[valueReaderKey]verifyRetryEntry)
	}
	l.retry[key] = verifyRetryEntry{output: out}
}

func (w *windowRuntime) verifyRetryCommittedOutput(component Element, r builtComponent) (uint64, bool) {
	switch c := component.(type) {
	case *forEachRowComp:
		if c.entry != nil && c.entry.slot != nil && c.entry.slot.committedValid &&
			c.entry.slot.committedByKey[c.entry.key] == c.entry &&
			c.entry.committedBuilt.output != 0 && r.output == c.entry.committedBuilt.output {
			return c.entry.committedBuilt.output, true
		}
	case *forEachSlot:
		if c.committedValid && c.committedBuilt.output != 0 && r.output == c.committedBuilt.output {
			return c.committedBuilt.output, true
		}
	case *skipSlot:
		if c.committedValid && c.committedComp.output != 0 && r.output == c.committedComp.output {
			return c.committedComp.output, true
		}
	}
	return 0, false
}

func matchesVerifyRetryCredential(target *windowRuntime, se *viewEntry, targetEl Element, r builtComponent, wantOutput uint64) bool {
	if se == nil || wantOutput == 0 || !r.dirty {
		return false
	}
	switch c := targetEl.(type) {
	case *forEachRowComp:
		origRow := c.entry
		if origRow == nil || origRow.slot == nil {
			return false
		}
		feKey := origRow.slot.slotKey
		feKey.owner = se
		targetSlot := target.forEaches[feKey]
		if targetSlot == nil || !targetSlot.committedValid || targetSlot.committedBuilt.output == 0 {
			return false
		}
		targetRow := targetSlot.committedByKey[origRow.key]
		if targetRow == nil || targetRow.comp != c {
			return false
		}
		committed := targetRow.committedBuilt
		if committed.output == 0 || committed.output != wantOutput || r.output != committed.output {
			return false
		}
		return r.parentOutput == targetSlot.committedBuilt.output &&
			committed.parentOutput == targetSlot.committedBuilt.output &&
			r.scope == committed.scope && targetRow.scope == committed.scope
	case *forEachSlot:
		feKey := c.slotKey
		feKey.owner = se
		targetSlot := target.forEaches[feKey]
		if targetSlot == nil || !targetSlot.committedValid {
			return false
		}
		committed := targetSlot.committedBuilt
		if committed.output == 0 || committed.output != wantOutput || r.output != committed.output {
			return false
		}
		return r.parentOutput == committed.parentOutput && r.scope == committed.scope
	case *skipSlot:
		sk := c.slotKey
		sk.owner = se
		if target.skipSlots[sk] != c || !c.committedValid {
			return false
		}
		committed := c.committedComp
		if committed.output == 0 || committed.output != wantOutput || r.output != committed.output {
			return false
		}
		return r.parentOutput == committed.parentOutput && r.scope == committed.scope
	}
	return false
}

func (w *windowRuntime) hasValidVerifyRetryCredential(e *viewEntry, comp Element, r builtComponent) bool {
	if e == nil || comp == nil || w.verifyRetry == nil || w.verifyCandidate || len(w.verifyRetry.retry) == 0 || !r.dirty {
		return false
	}
	key := valueReaderKey{e.view, comp, valueBuild}
	if _, blocked := w.verifyRetry.realDuringCandidate[key]; blocked {
		return false
	}
	entry, ok := w.verifyRetry.retry[key]
	if !ok {
		return false
	}
	return matchesVerifyRetryCredential(w, e, comp, r, entry.output)
}

func (w *windowRuntime) hasBlockingDirty() bool {
	valueBuilds := w.values.readers
	for _, e := range w.views {
		if e == nil || !e.committed {
			continue
		}
		if e.dirty {
			return true
		}
		for comp, r := range e.comps {
			if !r.dirty {
				continue
			}
			isCommitted := r.committed
			if !isCommitted && valueBuilds != nil {
				if vr := valueBuilds[valueReaderKey{e.view, comp, valueBuild}]; vr != nil && vr.observed {
					isCommitted = true
				}
			}
			if !isCommitted {
				continue
			}
			if w.hasValidVerifyRetryCredential(e, comp, r) {
				continue
			}
			return true
		}
	}
	return false
}

// restoreShadowVerifyRetries clears retry-only dirty flags on the verification
// shadow clone (never mutating the real window runtime) when every proof for
// reusing the committed output during repaint holds.
func (w *windowRuntime) restoreShadowVerifyRetries(shadow *windowRuntime) {
	if !w.verifyIncremental || w.verifyRetry == nil || w.verifyCandidate || len(w.verifyRetry.retry) == 0 {
		return
	}
	for key, entry := range w.verifyRetry.retry {
		if key.phase != valueBuild || entry.output == 0 || key.target == nil || key.view == nil {
			continue
		}
		if _, blocked := w.verifyRetry.realDuringCandidate[key]; blocked {
			continue
		}
		se := shadow.views[key.view]
		if se == nil {
			continue
		}
		targetEl, ok := key.target.(Element)
		if !ok {
			continue
		}
		r, ok := se.comps[targetEl]
		if !ok || !r.dirty {
			continue
		}
		if matchesVerifyRetryCredential(shadow, se, targetEl, r, entry.output) {
			r.dirty = false
			se.comps[targetEl] = r
		}
	}
}
