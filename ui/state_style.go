package ui

import (
	"maps"
	"strings"
)

// State styles as style reads (ADR-095 stage 1). A plain Div or text node
// whose state styles are paint-level registers them as a style read: its
// view build does not consume the hover, press, focus, drag or drag-over
// state. A change to them marks the ID style-dirty instead of invalidating
// the build. The next repaint or full frame resolves the style again through
// the shared resolution (stateStyle). A reused build keeps its built style;
// the new style is an entry of the frame's style overlay (paintOverrides), by
// node pointer. A layout-level difference, or an overlay over its cap, falls
// back to invalidating the reader's view build, as before.

// stateStyleFields are the states consumed only by state style callbacks.
const stateStyleFields = stateHover | statePress | stateFocus | stateDragging | stateDragOver

// nodeBuild.styleReads holds the read stateStyleFields in its low bits.
const (
	// styleReadCloned marks a copy of a style reader's construction data,
	// still describing its built style (detachNodeBuild).
	styleReadCloned uint8 = 1 << 6
	// styleReadNoShrink records a toolbar child's implicit Shrink(0).
	styleReadNoShrink uint8 = 1 << 7
)

// styleWatch feeds an elemState's style field changes to its window. nb is
// the construction data of the node that registered the read: a presented
// node with other construction data was not built with this registration.
type styleWatch struct {
	w  *windowRuntime
	id string
	nb *nodeBuild
}

// restyleEntry is a style reader's style for its current state, resolved
// against the presented frame, and the callback values it consumed.
type restyleEntry struct {
	style Style
	calls []verifyCall
}

// canWatchStyle reports whether a node built now can register its state
// styles as a style read. Memos keep no element to resolve again, and a build
// that is never reused gains nothing.
func (b *builder) canWatchStyle() bool {
	n := len(b.viewBuilds)
	return n != 0 && len(b.memos) == 0 && b.viewBuilds[n-1].safe && !b.w.verifying() && !b.w.rechecking
}

// registerStyleRead completes the state read of n, whose style is final: the
// state style fields its build left out (reads) become a style read, unless
// n is hidden or its style animates, which consume the state in the build.
func (b *builder) registerStyleRead(n *node, st *elemState, reads stateFields, noShrink bool) {
	if reads == 0 {
		b.unwatchStyle(n.id, st)
		return
	}
	if n.hidden || n.style.set[0]&(sTransition|sLayoutAnim|sEnter|sExit) != 0 {
		b.readState(n.id, reads)
		b.unwatchStyle(n.id, st)
		return
	}
	b.watchStyle(n, st, reads, noShrink)
}

// watchStyle registers n's state styles, reading reads, as a style read of
// its view build.
func (b *builder) watchStyle(n *node, st *elemState, reads stateFields, noShrink bool) {
	w := b.w
	r := uint8(reads & stateStyleFields)
	if noShrink {
		r |= styleReadNoShrink
	}
	n.styleReads = r
	if tx := w.activeFrameTx(); tx != nil {
		if n.id == w.dropStyleWatch {
			tx.setPendingStyleWatch(n.id, nil) // test hook: a missed registration
		} else {
			tx.setPendingStyleWatch(n.id, n.nodeBuild)
		}
	} else if !w.verifying() && !w.rechecking && !w.closed {
		if n.id == w.dropStyleWatch {
			w.clearCommittedStyleWatch(n.id, st)
		} else {
			w.setCommittedStyleWatch(n.id, st, n.nodeBuild)
		}
	}
	if p := w.verify; p != nil && !p.replaying {
		// Marks the place of the node's style callbacks in its view's tape,
		// which a reuse patches with the values of the current state.
		p.events = append(p.events, verifyEvent{key: "state style:" + n.id, anchor: true})
	}
}

// unwatchStyle drops the style read registration of a state whose node was
// built reading its states.
func (b *builder) unwatchStyle(id string, st *elemState) {
	if id == "" || b.w.verifying() || b.w.rechecking || b.w.closed {
		return
	}
	if tx := b.w.activeFrameTx(); tx != nil {
		if (st != nil && st.styleWatch != nil) || b.w.activeStyleWatches[id] != nil || tx.hasPendingStyleWatch(id) {
			tx.setPendingStyleWatch(id, nil)
		}
		return
	}
	if st != nil && st.styleWatch != nil {
		b.w.clearCommittedStyleWatch(id, st)
	}
}

// styleStateChanged marks id style-dirty. The caller requests the frame, as
// for any state style change.
func (w *windowRuntime) styleStateChanged(id string) {
	if w.rechecking || w.verifying() || w.closed {
		return
	}
	w.styleSeq++
	if w.styleDirty == nil {
		w.styleDirty = make(map[string]uint64)
	}
	w.styleDirty[id] = w.styleSeq
	// A style prepared for the old state must not be reused.
	delete(w.paintStyles, id)
	delete(w.verifyPaintFallback, id)
}

// pruneStyleDirty forgets the changes up to seq, which a committed frame
// resolved.
func (w *windowRuntime) pruneStyleDirty(seq uint64) {
	for id, s := range w.styleDirty {
		if s <= seq {
			delete(w.styleDirty, id)
		}
	}
}

// staleStyleReaders invalidates the view builds of every style-dirty ID and
// of every style reader with an overlay entry in p.
func (w *windowRuntime) staleStyleReaders(p *frame) {
	for id := range w.styleDirty {
		if st := w.states[id]; st != nil {
			st.staleReaders()
		}
	}
	if p == nil {
		return
	}
	for n := range p.paintOverrides {
		if n.styleReads != 0 && n.id != "" {
			if st := w.states[n.id]; st != nil {
				st.staleReaders()
			}
		}
	}
}

// classifyRestyle resolves the style of each style-dirty reader of the
// presented frame for the build pass about to start. A reader whose new style
// is not paint-compatible, or that cannot be resolved again, has its view
// build invalidated. The final pass does not classify: it cannot restart when
// the overlay does not fit (applyRestyle).
func (w *windowRuntime) classifyRestyle(final bool) {
	if w.verifying() {
		return
	}
	w.styleFrameSeq = w.styleSeq
	clear(w.restyle)
	w.consumeCandidateStyleDirty()
	if final {
		w.restyleOff = true
	}
	p := w.presented
	if w.restyleOff || p == nil {
		w.staleStyleReaders(p)
		return
	}
	if len(w.styleDirty) == 0 {
		return
	}
	domain := w.app.valueDomain()
	defer domain.restore(domain.enter(valueAppFrame))
	// Record the callback values for the oracle, apart from the pass's tape.
	prev := w.verify
	var temp *verifyPass
	if w.verifyIncremental || prev != nil {
		temp = newVerifyPass()
		w.verify = temp
		defer func() { w.verify = prev }()
	}
	defer func() {
		if r := recover(); r != nil {
			// The build calls the callback again and reports its panic.
			w.restyleOff = true
			clear(w.restyle)
			w.staleStyleReaders(p)
			if _, ok := r.(lifecyclePhaseError); ok {
				panic(r)
			}
		}
	}()
	b := &builder{
		w: w, tree: w.tree, f: p, fonts: w.app.fonts, scale: w.scale, textScale: p.textScale,
		th: p.effectiveRootTheme(w.app.theme), strings: w.app.resolvedStrings(), ctx: w.buildContextSet().root,
	}
	if w.restyle == nil {
		w.restyle = make(map[string]restyleEntry, len(w.styleDirty))
	}
	changed := 0
	for id := range w.styleDirty {
		st := w.states[id]
		if st == nil {
			continue
		}
		pn := p.byID.get(id)
		if pn == nil || pn.styleReads == 0 || st.styleWatch == nil || st.styleWatch.nb != pn.nodeBuild || w.styleWatchSupersededInTx(id, pn.nodeBuild) {
			st.staleReaders()
			continue
		}
		// Not kept as a prepared style (paintStyles): unlike a repaint's
		// fallback, a full build may rebuild the view from a changed
		// element, which resolves its style again.
		s, _, explicitHeight := b.stateStyleFull(p, pn, st)
		var calls []verifyCall
		if temp != nil {
			calls = verifyCallValues(temp.calls["state style:"+id])
		}
		if pn.styleReads&styleReadNoShrink != 0 {
			applyNoShrink(&s)
		}
		parent := p.parent(pn)
		if parent == nil {
			st.staleReaders()
			continue
		}
		dir := parent.ts.layoutDirection
		s.resolveEdges(s.layoutDirection.resolve(dir), dir)
		applySingleLineControlHeight(b, pn.sourceDiv, &s, pn.ts, explicitHeight)
		_, animating := p.colorTargets[pn]
		if !paintCompatible(pn.style, s) || s.set[0]&sTransition != 0 || animating ||
			pn.fading || pn.private || p.blocked(pn) || pn.hasPaintBindings() {
			if frameMetricsEnabled {
				w.metricStyleFallback(pn.style, s)
			}
			st.staleReaders()
			continue
		}
		w.restyle[id] = restyleEntry{style: s, calls: calls}
		if s != pn.style {
			changed++
		}
	}
	for n := range p.paintOverrides {
		if n.styleReads != 0 && n.id != "" {
			if _, ok := w.restyle[n.id]; !ok {
				changed++
			}
		}
	}
	if changed > maxPaintOverrides {
		if frameMetricsEnabled {
			w.metricFallback(fallbackCapacity)
		}
		w.restyleOff = true
		clear(w.restyle)
		w.staleStyleReaders(p)
	}
}

// applyRestyle adds the overlay entries of this pass's reused style readers,
// once the frame's index is complete. A reader whose build was reused shows
// its classified style, or keeps the presented frame's entry. When the
// overlay does not fit, the readers' builds are invalidated and the pass
// restarts (never the final pass, see classifyRestyle).
func (b *builder) applyRestyle() {
	w, f := b.w, b.f
	if w.verifying() {
		return
	}
	p := w.presented
	if w.restyleOff || p == nil {
		return
	}
	set := func(n *node, s Style) {
		if f.paintOverrides == nil {
			f.paintOverrides = make(map[*node]Style)
		}
		f.paintOverrides[n] = s
	}
	for id, e := range w.restyle {
		n := f.byID.get(id)
		if n == nil || !reusedStyleReader(n, p.byID.get(id)) {
			continue
		}
		w.restyledReaders++
		if frameMetricsEnabled {
			w.metricCount(metricRestyled, 1)
		}
		if e.style != n.style {
			set(n, e.style)
		}
	}
	for pn, s := range p.paintOverrides {
		if pn.styleReads == 0 || pn.id == "" {
			continue
		}
		if _, ok := w.restyle[pn.id]; ok {
			continue
		}
		if n := f.byID.get(pn.id); n != nil && reusedStyleReader(n, pn) {
			set(n, s)
		}
	}
	if len(f.paintOverrides) == 0 {
		return
	}
	if len(f.paintOverrides) <= maxPaintOverrides && w.prepareTextColors(p, f) {
		return
	}
	if frameMetricsEnabled && len(f.paintOverrides) > maxPaintOverrides {
		w.metricFallback(fallbackCapacity)
	}
	w.restyleOff = true
	w.staleStyleReaders(p)
	clear(w.restyle)
	f.paintOverrides, f.paintTextColors = nil, nil
	b.restart = true
}

// patchStyleTapes gives the oracle the callback values of the current state
// for each style reader of a reused build, and updates the build's tape. The
// values come from this frame's classification, else from the presented
// repaint, else from the last full build, whose state the reader still has.
func (w *windowRuntime) patchStyleTapes(p *frame) {
	v := w.verify
	if v == nil || v.replaying || len(v.styleSources) == 0 || p == nil {
		return
	}
	for key, c := range v.styleSources {
		id := strings.TrimPrefix(key, "state style:")
		var calls []verifyCall
		if e, ok := w.restyle[id]; ok && !w.restyleOff {
			calls = e.calls
		} else if s, ok := p.verifyStyles[id]; ok {
			calls = s
		} else if p.verifyBuild != nil {
			calls = p.verifyBuild.calls[key]
		} else {
			continue
		}
		v.calls[key] = calls
		old := *c.verify
		tape := make(verifyViewTape, 0, len(old)+len(calls))
		for _, event := range old {
			if event.key != key || event.nested || event.memo {
				tape = append(tape, event)
				continue
			}
			if event.anchor {
				tape = append(tape, event)
				for _, call := range calls {
					tape = append(tape, verifyEvent{key: key, call: call})
				}
			}
		}
		c.verify = &tape
	}
}

// reusedStyleReader reports whether n, a style reader of the frame being
// built, has the presented node pn's built style: they share construction
// data, or n has a copy of it.
func reusedStyleReader(n, pn *node) bool {
	if n.styleReads == 0 || pn == nil {
		return false
	}
	if n.nodeBuild == pn.nodeBuild {
		return true
	}
	return n.styleReads&styleReadCloned != 0 && n.sourceDiv == pn.sourceDiv && n.attrs == pn.attrs && n.style == pn.style
}

// effectiveStyle is n's style as painted in f.
func (f *frame) effectiveStyle(n *node) Style {
	if s, ok := f.paintOverrides[n]; ok {
		return s
	}
	return n.style
}

// detachNodeBuild gives n, a copy of a node with construction data old, its
// own copy of that data. A style reader's copy keeps its registration.
func (b *builder) detachNodeBuild(n *node, old *nodeBuild) {
	if n.nodeBuild != old {
		return
	}
	nb := *old
	if nb.styleReads != 0 {
		nb.styleReads |= styleReadCloned
		b.w.migrateStyleWatchOnDetach(n.id, old, &nb)
	}
	n.nodeBuild = &nb
	b.remapThemeBoundary(n, old, n.nodeBuild)
}

// applyNoShrink applies a toolbar child's implicit Shrink(0).
func applyNoShrink(s *Style) {
	if s.set[0]&sShrink == 0 && s.grow == 0 && s.overflowX != overflowScroll && s.overflowY != overflowScroll {
		s.Shrink(0)
	}
}

// unionStyleDirty adds the style-dirty IDs of nodes in p to a repaint's IDs.
// ids is the frame's own set, detached from paintIDs before the repaint and
// dropped after it, so it is extended in place.
func (w *windowRuntime) unionStyleDirty(p *frame, ids map[string]bool) map[string]bool {
	if len(w.styleDirty) == 0 || p == nil {
		return ids
	}
	cloned := false
	for id := range w.styleDirty {
		if !ids[id] && p.byID.get(id) != nil {
			if ids == nil {
				ids = make(map[string]bool, len(w.styleDirty))
				cloned = true
			} else if !cloned {
				ids = maps.Clone(ids)
				cloned = true
			}
			ids[id] = true
		}
	}
	return ids
}

// keepReaderBuilds removes from a repaint's targets the style readers that
// keep their view builds.
func (w *windowRuntime) keepReaderBuilds(p, rf *frame, targets map[*node]Style) {
	for n, s := range targets {
		if w.keptStyleReader(p, rf, n, s) {
			w.keptReaders++
			delete(targets, n)
		}
	}
}

// keptStyleReader reports whether a repaint target n keeps its view build:
// a registered style reader whose style needs no animation state.
func (w *windowRuntime) keptStyleReader(p, rf *frame, n *node, target Style) bool {
	if n.styleReads == 0 || n.id == "" || n.hasPaintBindings() || target.set[0]&sTransition != 0 {
		return false
	}
	if _, ok := p.colorTargets[n]; ok {
		return false
	}
	if _, ok := rf.colorTargets[n]; ok {
		return false
	}
	st := w.states[n.id]
	return st != nil && st.styleWatch != nil && st.styleWatch.nb == n.nodeBuild
}
