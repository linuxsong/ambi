package ui

import (
	"math/bits"
	"slices"
)

// State-change notifications (D109). The element states a build reads
// (viewState) are written only through the setters below. A setter that
// changes a value advances the state's version and marks its readers stale
// when any of them consumes that field. The enclosing builds list the builds within
// them that are not current (inner, ADR-016 §6.1, 2.3d). Reusing a view checks
// a flag and a list instead of comparing its dependencies and visiting its
// descendants. Element memos compare the versions of the states they read
// (incremental_memo.go). An AST test forbids other writes
// (TestIncrementalNotifyWriteGuard in internal/apicheck/incremental_guard_test.go).

// stateRead is an element state read while building a view or memo, with
// its version at the read. A build whose state changed after it read it is
// stale when it finishes.
type stateRead struct {
	id     string
	st     *elemState
	ver    uint64
	fields stateFields
}

type stateFields uint16

const (
	stateFieldHover = iota
	stateFieldPress
	stateFieldFocus
	stateFieldDragging
	stateFieldDragOver
	stateFieldScroll
	stateFieldViewport
	stateFieldRangeEnd
	stateFieldOpen
	stateFieldTooltip
	stateFieldCount
)

const (
	stateHover    stateFields = 1 << stateFieldHover
	statePress    stateFields = 1 << stateFieldPress
	stateFocus    stateFields = 1 << stateFieldFocus
	stateDragging stateFields = 1 << stateFieldDragging
	stateDragOver stateFields = 1 << stateFieldDragOver
	stateScroll   stateFields = 1 << stateFieldScroll
	stateViewport stateFields = 1 << stateFieldViewport
	stateRangeEnd stateFields = 1 << stateFieldRangeEnd
	stateOpen     stateFields = 1 << stateFieldOpen
	stateTooltip  stateFields = 1 << stateFieldTooltip
	stateAll      stateFields = (1 << stateFieldCount) - 1
)

type stateBuildReader struct {
	build  *viewBuildCache
	fields stateFields
}

// stateReaders lists further view builds that read a state; the first is
// elemState.reader. A pointer keeps elemState comparable (verifyStatesEqual).
type stateReaders struct {
	views []stateBuildReader
	// States with changes to just one field use elemState.ver and lastField.
	// Allocate separate epochs only after a second distinct field changes.
	versions *[stateFieldCount]uint64
}

// changed advances the version and notifies readers if their combined read
// set includes field. Readers with an empty set still keep the state live.
func (st *elemState) changed(field stateFields) {
	st.ver++
	index := uint8(bits.TrailingZeros16(uint16(field))) + 1
	if rs := st.readers; rs != nil && rs.versions != nil {
		rs.versions[index-1] = st.ver
	} else if st.lastField != 0 && st.lastField != index {
		versions := new([stateFieldCount]uint64)
		versions[st.lastField-1], versions[index-1] = st.ver-1, st.ver
		st.readerDetails().versions = versions
	}
	st.lastField = index
	if field&stateStyleFields != 0 && st.styleWatch != nil {
		// A style reader's build does not consume these fields. Build-time
		// mutations record into candidateStyleDirty so a failed build cannot
		// pollute committed styleDirty.
		sw := st.styleWatch
		if sw.nb != nil && stateFields(sw.nb.styleReads)&field != 0 {
			if tx := sw.w.activeFrameTx(); tx != nil && sw.w.building {
				tx.noteCandidateStyleDirty(sw.nb.id)
			} else {
				sw.w.styleStateChanged(sw.nb.id)
			}
		}
	}
	if !st.consumes(field) {
		return
	}
	st.staleReaders()
}

// staleReaders marks every view build that reads the state stale and drops
// the subscriptions.
func (st *elemState) staleReaders() {
	if c := st.reader; c != nil {
		st.reader = nil
		st.readFields = 0
		c.markStale()
	}
	if r := st.readers; r != nil && len(r.views) != 0 {
		views := r.views
		r.views = nil // markStale's unsubscribe finds nothing to remove
		for _, r := range views {
			r.build.markStale()
		}
		clear(views)
		r.views = views[:0]
	}
}

func (st *elemState) consumes(field stateFields) bool {
	if st.readFields&field != 0 {
		return true
	}
	if rs := st.readers; rs != nil {
		for _, r := range rs.views {
			if r.fields&field != 0 {
				return true
			}
		}
	}
	return false
}

func (r stateRead) changed() bool {
	st := r.st
	if r.ver == st.ver || r.fields == 0 {
		return false
	}
	if r.fields == stateAll || st.lastField == 0 {
		return true
	}
	if rs := st.readers; rs != nil && rs.versions != nil {
		for fields := r.fields; fields != 0; fields &= fields - 1 {
			if rs.versions[bits.TrailingZeros16(uint16(fields))] > r.ver {
				return true
			}
		}
		return false
	}
	return r.fields&(1<<(st.lastField-1)) != 0
}

func (st *elemState) setHovered(v bool) bool {
	if st.hovered != v {
		st.hovered = v
		st.changed(stateHover)
		return true
	}
	return false
}

func (st *elemState) setPressed(v bool) bool {
	if st.pressed != v {
		st.pressed = v
		st.changed(statePress)
		return true
	}
	return false
}

func (st *elemState) setDragging(v bool) bool {
	if st.dragging != v {
		st.dragging = v
		st.changed(stateDragging)
		return true
	}
	return false
}

func (st *elemState) setDragOver(v bool) bool {
	if st.dragOver != v {
		st.dragOver = v
		st.changed(stateDragOver)
		return true
	}
	return false
}

func (st *elemState) setScroll(p Point) {
	if st.scroll != p {
		st.scroll = p
		st.changed(stateScroll)
	}
}

func (st *elemState) setScrollX(x float32) { st.setScroll(Point{x, st.scroll.Y}) }

func (st *elemState) setScrollY(y float32) { st.setScroll(Point{st.scroll.X, y}) }

func (st *elemState) setViewport(s Size) {
	if st.viewport != s {
		st.viewport = s
		st.changed(stateViewport)
	}
}

func (st *elemState) setLastMaxY(y float32) {
	if st.lastMaxY != y {
		st.lastMaxY = y
		st.changed(stateRangeEnd)
	}
}

func (st *elemState) setOpen(v bool) {
	if st.open != v {
		st.open = v
		st.changed(stateOpen)
	}
}

// applyFocusSideEffects applies non-candidate runtime side effects of a focus
// transition from old to id. Build-time focus changes defer these effects until
// Boundary 1 commit or inter-pass handoff so a failed build cannot leave torn
// runtime state.
func (w *windowRuntime) applyFocusSideEffects(old string, oldVisible bool, id string, prevFrame, nextFrame *frame) {
	w.imeCommitPending = false
	if st := w.states[old]; st != nil && st.edit != nil && !onOrIn(id, joinID(old, "menu")) {
		st.edit.lastKind = editNone
	}
	w.cancelTextClick()
	w.interact.areaDrag = areaSelectionDrag{}
	w.trackMenuBarFocus(old, oldVisible, id, nextFrame)
	if w.tabClose.tabsID != "" && id != w.tabClose.tabsID {
		w.tabClose = tabCloseRecord{} // focus left the bar before the close resolved
	}
	w.trackGridFocus(old, id, prevFrame, nextFrame)
	w.recordToolbarFocus(nextFrame, id)
}

// setFocusID moves focus between element IDs; setFocus is the input
// operation built on it.
func (w *windowRuntime) setFocusID(id string) {
	if w.focus == id {
		return
	}
	w.noteCandidateFocusMutation()
	w.bumpKillSeq()
	old := w.focus
	oldVisible := w.focusVisible
	w.focus = id
	w.accessibleText = nil
	w.focusBefore = old
	if !w.building {
		w.applyFocusSideEffects(old, oldVisible, id, w.presented, w.presented)
	}
	w.idStateChanged(old, stateFocus)
	w.idStateChanged(id, stateFocus)
}

func (w *windowRuntime) setTooltip(id string) {
	if w.tooltip == id {
		return
	}
	old := w.tooltip
	w.tooltip = id
	w.idStateChanged(old, stateTooltip)
	w.idStateChanged(id, stateTooltip)
}

// idStateChanged notifies the readers of a state whose window-level flags
// (focused, tooltip) changed.
func (w *windowRuntime) idStateChanged(id string, field stateFields) {
	if id == "" {
		return
	}
	if st := w.states[id]; st != nil {
		st.changed(field)
	}
	if field&stateStyleFields != 0 {
		w.noteCandidateStyleState(id, field)
	}
}

// markStale marks c stale. The builds containing it list it in inner, unless
// they are stale (never reused) or c already had inner builds: a build
// notifies its containers when it stops being current, stale or with inner
// builds, and it is current again only once built or rebuilt by paths, which
// links it to its container first (see rebuildPath).
func (c *viewBuildCache) markStale() {
	if c.stale {
		return
	}
	current := len(c.inner) == 0
	c.stale = true
	c.unsubscribe()
	if current {
		c.notifyOuters()
	}
}

func (c *viewBuildCache) notifyOuters() {
	c.outer.addInner(c)
	for _, o := range c.more {
		o.addInner(c)
	}
}

// addInner records in o that c, directly within it, is not current.
func (o *viewBuildCache) addInner(c *viewBuildCache) {
	if o == nil || o.stale {
		return
	}
	current := len(o.inner) == 0
	o.inner = append(o.inner, c)
	if current {
		o.notifyOuters()
	}
}

// reconcileInner preserves only unique winning entries in o.views whose
// subtrees remain stale or dirty, keeping the original notification order. When
// o itself is clean and no dirty children remain, it retracts o from its
// containing builds so transient or superseded invalidations do not linger.
func (o *viewBuildCache) reconcileInner() {
	if len(o.inner) != 0 {
		var winning map[*viewBuildCache]struct{}
		if len(o.inner) > 2 && len(o.views) > 16 {
			winning = make(map[*viewBuildCache]struct{}, len(o.views))
			for _, vc := range o.views {
				if vc != nil {
					winning[vc] = struct{}{}
				}
			}
		}
		var seen map[*viewBuildCache]struct{}
		if len(o.inner) > 8 {
			seen = make(map[*viewBuildCache]struct{}, len(o.inner))
		}
		kept := o.inner[:0]
		for _, c := range o.inner {
			if c == nil || (!c.stale && len(c.inner) == 0) {
				continue
			}
			if winning != nil {
				if _, ok := winning[c]; !ok {
					continue
				}
			} else if !slices.Contains(o.views, c) {
				continue
			}
			if seen != nil {
				if _, dup := seen[c]; dup {
					continue
				}
				seen[c] = struct{}{}
			} else if slices.Contains(kept, c) {
				continue
			}
			kept = append(kept, c)
		}
		clear(o.inner[len(kept):])
		o.inner = kept
	}
	if !o.stale && len(o.inner) == 0 {
		o.retractCleanFromOuters()
	}
}

func (c *viewBuildCache) retractCleanFromOuters() {
	c.outer.removeInner(c)
	for _, o := range c.more {
		o.removeInner(c)
	}
}

func (o *viewBuildCache) removeInner(c *viewBuildCache) {
	if o == nil || len(o.inner) == 0 {
		return
	}
	kept := o.inner[:0]
	removed := false
	for _, x := range o.inner {
		if x == c {
			removed = true
			continue
		}
		kept = append(kept, x)
	}
	if !removed {
		return
	}
	clear(o.inner[len(kept):])
	o.inner = kept
	if !o.stale && len(o.inner) == 0 {
		o.retractCleanFromOuters()
	}
}

// unsubscribe removes a stale build from its states' readers, so states
// retain no build that cannot be reused.
func (c *viewBuildCache) unsubscribe() {
	for _, r := range c.reads {
		st := r.st
		if st.reader == c {
			st.reader = nil
			st.readFields = 0
		} else if rs := st.readers; rs != nil {
			if i := slices.IndexFunc(rs.views, func(r stateBuildReader) bool { return r.build == c }); i >= 0 {
				rs.views = slices.Delete(rs.views, i, i+1)
			}
		}
	}
}

// staleView marks a view's build stale. A verification clone shares the
// builds of the window it checks and leaves them alone.
func (w *windowRuntime) staleView(c *viewBuildCache) {
	if c != nil && !w.verifying() {
		c.markStale()
	}
}

// dirtyView makes a view render again, and the builds containing it rebuild
// the paths to it.
func (w *windowRuntime) dirtyView(e *viewEntry) {
	if tx := w.activeFrameTx(); tx != nil && w.interPass == nil {
		tx.saveView(e)
	}
	e.dirty = true
	w.staleView(e.build)
	w.metricDirty(e)
	if w.interPass != nil {
		w.interPass.noteDirtyView(e)
	}
}

// dropViewBuild discards a view's build, which the builds containing it
// include.
func (w *windowRuntime) dropViewBuild(e *viewEntry) {
	w.replaceBuild(e.build)
	e.build = nil
}

// clearViewBuild drops a regenerable view build reference during failed-frame
// cache reset without appending to liveLedger or altering view truth.
func (w *windowRuntime) clearViewBuild(e *viewEntry) {
	w.staleView(e.build)
	e.build = nil
}

// replaceBuild marks a view's build that is replaced or dropped stale. Its
// views and states may have left the window with it: commit judges them
// (see commitLiveness).
func (w *windowRuntime) replaceBuild(c *viewBuildCache) {
	if c != nil && !w.verifying() {
		c.markStale()
		w.live.replaced = append(w.live.replaced, c)
	}
}

// linkOuter records that o contains c. A build reused in several places (a
// view embedded twice) keeps every container that is not stale: a build that
// left the window is stale (see commitLiveness), and one that is not may hold
// c in the frame without visiting it.
func (w *windowRuntime) linkOuter(c, o *viewBuildCache) {
	switch {
	case c.outer == o:
		return
	case c.outer == nil || c.outer.stale:
		c.outer = o
		return
	}
	live := c.more[:0]
	for _, m := range c.more {
		if m == o {
			return
		}
		if !m.stale {
			live = append(live, m)
		}
	}
	clear(c.more[len(live):])
	live = append(live, o)
	c.more = live
}

// register makes the states a finished build read notify it. A state that
// changed after the build read it (a Ref moving focus, say) makes the build
// stale at once.
func (w *windowRuntime) register(c *viewBuildCache) {
	for _, r := range c.reads {
		if r.changed() {
			c.markStale()
			return
		}
	}
	for _, r := range c.reads {
		w.addReader(r.st, c, r.fields)
	}
	if w.verifyIncremental {
		c.check = make([]viewState, len(c.reads))
		for i, r := range c.reads {
			c.check[i] = w.viewState(r.id).consumed(r.fields)
		}
	}
}

// readerDetails holds sparse metadata shared by all reads of this state.
// A single reader with changes to at most one field needs no extra metadata.
func (st *elemState) readerDetails() *stateReaders {
	if st.readers == nil {
		st.readers = new(stateReaders)
	}
	return st.readers
}

func (w *windowRuntime) addReader(st *elemState, c *viewBuildCache, fields stateFields) {
	switch {
	case st.reader == c:
		st.readFields |= fields
		return
	case st.reader == nil || st.reader.stale:
		st.reader = c
		st.readFields = fields
		return
	}
	r := st.readerDetails()
	for i, other := range r.views {
		if other.build == c {
			r.views[i].fields |= fields
			return
		}
	}
	r.views = append(r.views, stateBuildReader{build: c, fields: fields})
}
