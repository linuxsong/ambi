package ui

import "fmt"

// liveLedger lets commit release the views and states that left the window
// without visiting the maps (ADR-016 §6.1, 2.3d). A kept subtree's views and
// states are not visited: the build hierarchy holds the views (see held) and
// the builds reading the states hold those. Commit judges only candidates:
// the entries the last committed frame saw, those marked since by frames
// that were not committed or between frames, the states created unseen, and
// the views and reads of the builds replaced since.
type liveLedger struct {
	// views and states list the entries marked seen since the last commit,
	// each once per generation; those from viewsAt and statesAt are gen's.
	views             []*viewEntry
	states            []seenState
	gen               uint64
	viewsAt, statesAt int
	// prevViews and prevStates are those the last committed frame saw.
	prevViews  []*viewEntry
	prevStates []seenState
	fresh      []seenState       // states created without being seen (ScrollToIndex)
	replaced   []*viewBuildCache // builds replaced or dropped (replaceBuild)
	released   []*viewBuildCache // builds of the views commit released, whose reads it judges
	// overflow drops the records once they outgrow the maps (frames that
	// fail or are not committed); commit then scans the maps.
	overflow bool
}

type seenState struct {
	id string
	st *elemState
}

func (l *liveLedger) at(gen uint64) {
	if l.gen != gen {
		l.gen, l.viewsAt, l.statesAt = gen, len(l.views), len(l.states)
	}
}

func (l *liveLedger) addState(gen uint64, id string, st *elemState) {
	if !l.overflow {
		l.at(gen)
		l.states = append(l.states, seenState{id, st})
	}
}

func (w *windowRuntime) seeState(id string, st *elemState) {
	if st.seen != w.gen {
		st.seen = w.gen
		w.live.addState(w.gen, id, st)
	}
}

func (w *windowRuntime) seeView(e *viewEntry) {
	if e.seen != w.gen {
		e.seen = w.gen
		if l := &w.live; !l.overflow {
			l.at(w.gen)
			l.views = append(l.views, e)
		}
	}
}

// nextGen consumes a generation. Records that outgrow the maps are dropped
// for a scan at the next commit.
func (w *windowRuntime) nextGen() {
	w.gen++
	l := &w.live
	if !l.overflow && (len(l.views)+len(l.replaced) > 2*len(w.views)+64 ||
		len(l.states)+len(l.fresh) > 2*len(w.states)+64) {
		*l = liveLedger{gen: l.gen, overflow: true}
	}
}

// commitLiveness releases the views and states frame f no longer has. A view
// is live if f saw it or a build of f holds it (held); a state is live if f
// saw it or a live build reads it (a build that left the window is stale and
// no longer a reader, see unsubscribe). The verification mode checks the
// result against a visit of the whole hierarchy.
func (w *windowRuntime) commitLiveness(f *frame) {
	gen, l := f.gen, &w.live
	var reach liveReach
	if w.verifyIncremental {
		reach = w.liveReach(gen)
	}
	w.commitComponents(gen)
	if l.overflow || l.gen != gen {
		w.scanLiveness(gen)
	} else {
		w.releaseCandidates(gen)
		clear(l.prevViews)
		clear(l.prevStates)
		l.prevViews = append(l.prevViews[:0], l.views[l.viewsAt:]...)
		for _, e := range l.prevViews {
			e.committed = true
		}
		l.prevStates = append(l.prevStates[:0], l.states[l.statesAt:]...)
	}
	for _, k := range w.retiredKeys {
		if frameMetricsEnabled {
			w.metricCount(metricCommitKeyed, 1)
		}
		if s := w.keyed[k]; s != nil && s.uses == 0 {
			delete(w.keyed, k)
		}
	}
	clear(w.retiredKeys)
	w.retiredKeys = w.retiredKeys[:0]
	clear(l.views)
	clear(l.states)
	clear(l.fresh)
	clear(l.replaced)
	clear(l.released)
	l.views, l.states, l.fresh = l.views[:0], l.states[:0], l.fresh[:0]
	l.replaced, l.released = l.replaced[:0], l.released[:0]
	l.gen, l.viewsAt, l.statesAt, l.overflow = gen, 0, 0, false
	if w.verifyIncremental {
		w.verifyLiveness(reach)
	}
}

// releaseCandidates judges the entries that may have left the window. When f
// saw as many entries as a map has, it saw them all.
func (w *windowRuntime) releaseCandidates(gen uint64) {
	l := &w.live
	if len(l.views)-l.viewsAt != len(w.views) {
		for _, e := range l.prevViews {
			w.considerView(e, gen)
		}
		for _, e := range l.views[:l.viewsAt] {
			w.considerView(e, gen)
		}
		for _, c := range l.replaced {
			w.considerWithin(c, gen)
		}
	}
	if len(l.states)-l.statesAt == len(w.states) {
		return
	}
	for _, s := range l.prevStates {
		w.considerState(s.id, s.st, gen)
	}
	for _, s := range l.states[:l.statesAt] {
		w.considerState(s.id, s.st, gen)
	}
	for _, s := range l.fresh {
		w.considerState(s.id, s.st, gen)
	}
	for _, list := range [2][]*viewBuildCache{l.replaced, l.released} {
		for _, c := range list {
			for _, r := range c.reads {
				w.considerState(r.id, r.st, gen)
			}
		}
	}
}

// considerWithin judges the views within c, which left the window or no
// longer holds them.
func (w *windowRuntime) considerWithin(c *viewBuildCache, gen uint64) {
	for _, d := range c.views {
		if d.component != nil {
			w.considerComponent(componentUse{w.views[d.view], d.component}, gen)
		} else {
			w.considerView(w.views[d.view], gen)
		}
	}
}

func (w *windowRuntime) considerView(e *viewEntry, gen uint64) {
	if frameMetricsEnabled {
		w.metricCount(metricCommitViews, 1)
	}
	if e == nil || e.seen == gen || w.views[e.view] != e || e.view == w.root || w.held(e.build, gen) {
		return
	}
	w.releaseView(e)
	if c := e.build; c != nil {
		w.live.released = append(w.live.released, c)
		w.considerWithin(c, gen)
	}
}

func (w *windowRuntime) releaseView(e *viewEntry) {
	e.committed = false
	w.staleView(e.build) // unsubscribes it
	w.forgetKeyedUses(e.view, nil)
	delete(w.dynamicComponents, e.build)
	delete(w.componentChildren, e)
	for c := range w.managedComponents[e] {
		w.releaseComponent(componentUse{e, c}, e.comps[c])
	}
	e.comps = nil
	w.dropViewValues(e.view)
	w.dropSizeOwner(e.view)
	delete(w.views, e.view)
	w.cancelTasks(e.view) // the view left the window
	w.dropViewFrameCallbacks(e.view)
}

func (w *windowRuntime) considerState(id string, st *elemState, gen uint64) {
	if frameMetricsEnabled {
		w.metricCount(metricCommitStates, 1)
	}
	if st.seen != gen && w.states[id] == st && !st.hasReader() {
		if st.styleWatch != nil {
			w.clearCommittedStyleWatch(st, 0)
		}
		delete(w.states, id)
		delete(w.sizeOwners, id)
	}
}

func (st *elemState) hasReader() bool {
	return st.reader != nil || st.readers != nil && len(st.readers.views) != 0
}

// held reports that c is in the frame of generation gen without its view
// being seen: a chain of live containers leads to a build of that frame. A
// replaced build is stale, so the chain cannot pass through an old build.
// Releasing a view never changes the result for another: its build's
// containers hold nothing either.
func (w *windowRuntime) held(c *viewBuildCache, gen uint64) bool {
	if c == nil || c.stale {
		return false
	}
	if w.holds(c.outer, gen) {
		return true
	}
	for _, o := range c.more {
		if w.holds(o, gen) {
			return true
		}
	}
	return false
}

func (w *windowRuntime) holds(o *viewBuildCache, gen uint64) bool {
	if o == nil || o.stale {
		return false
	}
	if e := w.views[o.view]; e != nil {
		if o.component == nil {
			if e.build == o && e.seen == gen {
				return true
			}
		} else if r := e.comps[o.component]; r.build == o && r.seenPass == w.passSeq {
			return true
		}
	}
	return w.held(o, gen)
}

// scanLiveness judges every entry, when the records were dropped.
func (w *windowRuntime) scanLiveness(gen uint64) {
	l := &w.live
	clear(l.prevViews)
	clear(l.prevStates)
	l.prevViews, l.prevStates = l.prevViews[:0], l.prevStates[:0]
	for v, e := range w.views {
		if frameMetricsEnabled {
			w.metricCount(metricCommitViews, 1)
		}
		switch {
		case e.seen == gen:
			e.committed = true
			l.prevViews = append(l.prevViews, e)
		case v != w.root && !w.held(e.build, gen):
			w.releaseView(e)
		}
	}
	for id, st := range w.states {
		if frameMetricsEnabled {
			w.metricCount(metricCommitStates, 1)
		}
		switch {
		case st.seen == gen:
			l.prevStates = append(l.prevStates, seenState{id, st})
		case !st.hasReader():
			if st.styleWatch != nil {
				w.clearCommittedStyleWatch(st, 0)
			}
			delete(w.states, id)
			delete(w.sizeOwners, id)
		}
	}
}

// liveReach is what commit must keep, found by visiting the hierarchy from
// the views the frame saw (verification mode).
type liveReach struct {
	views  map[*viewEntry]bool
	states map[*elemState]bool
}

func (w *windowRuntime) liveReach(gen uint64) liveReach {
	r := liveReach{views: map[*viewEntry]bool{}, states: map[*elemState]bool{}}
	seen := map[*viewBuildCache]bool{}
	var visit func(*viewBuildCache)
	visit = func(c *viewBuildCache) {
		if c == nil || c.stale || seen[c] {
			return
		}
		seen[c] = true
		for _, x := range c.reads {
			if w.states[x.id] == x.st {
				r.states[x.st] = true
			}
		}
		for _, d := range c.views {
			if d.current(w) && !d.stale {
				if d.component == nil {
					r.views[w.views[d.view]] = true
				}
				visit(d)
			}
		}
	}
	for v, e := range w.views {
		if e.seen == gen || v == w.root {
			r.views[e] = true
			visit(e.build)
			for _, cr := range e.comps {
				if cr.seen == gen {
					visit(cr.build)
				}
			}
		}
	}
	for _, st := range w.states {
		if st.seen == gen {
			r.states[st] = true
		}
	}
	return r
}

func (w *windowRuntime) verifyLiveness(r liveReach) {
	fail := func(format string, args ...any) {
		w.reportOrEnqueueCommitError(fmt.Errorf("ui: incremental verification: "+format, args...))
	}
	if len(w.views) != len(r.views) {
		fail("commit kept %d views, %d are reachable", len(w.views), len(r.views))
		return
	}
	current := func(c *viewBuildCache) bool {
		return c.current(w)
	}
	for _, e := range w.views {
		if !r.views[e] {
			fail("commit kept view %q, which is not reachable", e.scope)
			return
		}
		c := e.build
		if c == nil || c.stale {
			continue
		}
		for _, o := range append([]*viewBuildCache{c.outer}, c.more...) {
			if o != nil && !o.stale && !current(o) {
				fail("view %q has a live container that is no view's build", e.scope)
				return
			}
		}
	}
	if len(w.states) != len(r.states) {
		fail("commit kept %d states, %d are reachable", len(w.states), len(r.states))
		return
	}
	for id, st := range w.states {
		if !r.states[st] {
			fail("commit kept state %q, which is not reachable", id)
			return
		}
		readers := []*viewBuildCache{st.reader}
		if st.readers != nil {
			for _, r := range st.readers.views {
				readers = append(readers, r.build)
			}
		}
		for _, c := range readers {
			if c != nil && (c.stale || !current(c)) {
				fail("state %q has a reader that is no view's build", id)
				return
			}
		}
	}
	for id, owner := range w.sizeOwners {
		if w.states[id] == nil {
			fail("size owner %q has no live state", id)
			return
		}
		if owner == nil || w.views[owner] == nil {
			fail("size owner %q references released view %T", id, owner)
			return
		}
	}
}
