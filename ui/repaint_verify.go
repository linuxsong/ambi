package ui

import (
	"fmt"
	"maps"
)

// verifyBuildTape holds the callback inputs from the last full build. Repaint
// verification reuses values, never effects from an earlier frame. In particular,
// replaying a List row must not repeat an old Notify, focus or scroll request.
type verifyBuildTape struct {
	calls       map[string][]verifyCall
	memo        map[string]any
	states      map[string]divStyleState
	imageSizes  map[*ImageData][][2]int
	sharedComps map[verifySharedCompKey]verifySharedCompValue
}

func (w *windowRuntime) saveVerifyBuild(f *frame) {
	p := w.verify
	if f == nil || p == nil || p.replaying {
		return
	}
	var sharedComps map[verifySharedCompKey]verifySharedCompValue
	if w.presented != nil && w.presented.verifyBuild != nil && len(w.presented.verifyBuild.sharedComps) > 0 {
		for k, v := range w.presented.verifyBuild.sharedComps {
			if e := w.views[k.owner]; e != nil {
				if _, ok := e.comps[k.comp]; ok {
					if sharedComps == nil {
						sharedComps = make(map[verifySharedCompKey]verifySharedCompValue, len(w.presented.verifyBuild.sharedComps))
					}
					sharedComps[k] = v
				}
			}
		}
	}
	if len(sharedComps) > 0 && len(p.firstCompPos) > 0 {
		for ck, pos := range p.firstCompPos {
			k := verifySharedCompKey{owner: ck.owner, comp: ck.comp, parentOutput: pos.parentOutput}
			if _, exists := sharedComps[k]; exists {
				sharedComps[k] = verifySharedCompValue{el: pos.el, output: pos.output}
			}
		}
	}
	if len(p.sharedComps) > 0 {
		if sharedComps == nil {
			sharedComps = maps.Clone(p.sharedComps)
		} else {
			maps.Copy(sharedComps, p.sharedComps)
		}
	}
	tape := &verifyBuildTape{
		calls: make(map[string][]verifyCall, len(p.calls)), memo: maps.Clone(p.memo),
		states: make(map[string]divStyleState, f.byID.len()), sharedComps: sharedComps,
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

func (w *windowRuntime) recordVerifyComponentPos(owner View, comp Element, parentOutput uint64, el Element, output uint64) {
	p := w.verify
	if p == nil || p.replaying || owner == nil || comp == nil || parentOutput == 0 {
		return
	}
	ck := verifyCompKey{owner: owner, comp: comp}
	if p.firstCompPos == nil {
		p.firstCompPos = make(map[verifyCompKey]verifySharedCompPos)
	}
	prev, seen := p.firstCompPos[ck]
	if !seen {
		p.firstCompPos[ck] = verifySharedCompPos{parentOutput: parentOutput, el: el, output: output}
		return
	}
	if prev.parentOutput == parentOutput {
		p.firstCompPos[ck] = verifySharedCompPos{parentOutput: parentOutput, el: el, output: output}
		if p.sharedComps != nil {
			k := verifySharedCompKey{owner: owner, comp: comp, parentOutput: parentOutput}
			if _, exists := p.sharedComps[k]; exists {
				p.sharedComps[k] = verifySharedCompValue{el: el, output: output}
			}
		}
		return
	}
	if p.sharedComps == nil {
		p.sharedComps = make(map[verifySharedCompKey]verifySharedCompValue)
	}
	p.sharedComps[verifySharedCompKey{owner: owner, comp: comp, parentOutput: prev.parentOutput}] = verifySharedCompValue{el: prev.el, output: prev.output}
	p.sharedComps[verifySharedCompKey{owner: owner, comp: comp, parentOutput: parentOutput}] = verifySharedCompValue{el: el, output: output}
}

func (w *windowRuntime) recordVerifyComponentCollision(owner View, comp Element, prevParent uint64, prevEl Element, prevOutput uint64, nextParent uint64, nextEl Element, nextOutput uint64) {
	p := w.verify
	if p == nil || p.replaying || owner == nil || comp == nil || prevParent == 0 || nextParent == 0 || prevParent == nextParent {
		return
	}
	if p.sharedComps == nil {
		p.sharedComps = make(map[verifySharedCompKey]verifySharedCompValue)
	}
	p.sharedComps[verifySharedCompKey{owner: owner, comp: comp, parentOutput: prevParent}] = verifySharedCompValue{el: prevEl, output: prevOutput}
	p.sharedComps[verifySharedCompKey{owner: owner, comp: comp, parentOutput: nextParent}] = verifySharedCompValue{el: nextEl, output: nextOutput}
}

func (w *windowRuntime) verifySharedComponent(owner View, comp Element, parentOutput uint64) (verifySharedCompValue, bool) {
	if w.presented == nil || w.presented.verifyBuild == nil || len(w.presented.verifyBuild.sharedComps) == 0 {
		return verifySharedCompValue{}, false
	}
	val, ok := w.presented.verifyBuild.sharedComps[verifySharedCompKey{owner: owner, comp: comp, parentOutput: parentOutput}]
	return val, ok
}

func (w *windowRuntime) hasBlockingDirty() bool {
	for _, e := range w.views {
		if e == nil || !e.committed {
			continue
		}
		if e.dirty {
			return true
		}
		for _, r := range e.comps {
			if r.dirty {
				return true
			}
		}
	}
	for _, vr := range w.values.rows {
		if vr == nil {
			continue
		}
		for _, read := range vr.reads {
			if read.source != nil && read.version != read.source.version {
				return true
			}
		}
	}
	return false
}
