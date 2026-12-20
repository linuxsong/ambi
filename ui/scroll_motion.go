package ui

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

type scrollMotion struct {
	slot         *nodeSlot
	command      int // command number within the current trial only
	kind         scrollCommandKind
	y            float32
	reveal       string
	leaf         *nodeSlot
	row          scrollIndexTarget
	segment      scrollSegment
	settled      *scrollSettlement
	smooth       bool
	keyboard     bool
	center       bool
	started      bool
	bottom       bool
	dormant      bool // already at its part of a nested reveal
	advancing    bool
	retrying     bool // a capped immediate trial needs another layout frame
	verticalOnly bool // an earlier reveal lost its horizontal target when the writing direction changed
	caretValue   string
}

type scrollSettlement struct {
	target string
	owner  View
	fn     func(*Cx)
	gen    uint64
	order  int
}

// A scroll trial belongs to one build and presentation attempt. It can
// supply layout inputs to several passes, but its new segments, accepted
// requests and callbacks are published only with a successful frame.
type scrollTrial struct {
	undo      map[string]scrollUndo
	drafts    map[string]scrollDraft
	anchors   map[string]float32
	revealAt  map[string]Point
	motions   map[string]scrollMotion
	complete  []*scrollSettlement
	errors    []error
	consumed  int
	advancing bool
	retrying  bool
}

type scrollUndo struct {
	offset   Point
	viewport Size
	lastMaxY float32
	rows     *rowHeights
	anchor   rowAnchor
}

type scrollDraft struct {
	direction LayoutDirection
	command   int
	offset    Point
	anchor    rowAnchor
}

func cloneScrollTrial(t *scrollTrial) *scrollTrial {
	if t == nil {
		return nil
	}
	return &scrollTrial{undo: maps.Clone(t.undo), drafts: maps.Clone(t.drafts), anchors: maps.Clone(t.anchors), revealAt: maps.Clone(t.revealAt)}
}

func (w *windowRuntime) scrollTrial() *scrollTrial {
	if w.scrollBuild == nil {
		w.scrollBuild = &scrollTrial{undo: map[string]scrollUndo{}}
	}
	return w.scrollBuild
}

func (w *windowRuntime) saveScroll(id string, st *elemState) {
	t := w.scrollTrial()
	if _, exists := t.undo[id]; !exists {
		before := scrollUndo{offset: st.scroll, viewport: st.viewport, lastMaxY: st.lastMaxY, rows: st.rows}
		if st.rows != nil {
			before.anchor = st.rows.anchor
		}
		t.undo[id] = before
	}
}

func (w *windowRuntime) draftScroll(id string, p Point, absolute bool) {
	st := w.state(id)
	w.saveScroll(id, st)
	st.setScroll(p)
	if absolute && st.rows != nil {
		st.rows.anchor = rowAnchor{}
	}
}

func (w *windowRuntime) rollbackScrolls() {
	t := w.scrollBuild
	if t == nil {
		return
	}
	for id, old := range t.undo {
		if st := w.states[id]; st != nil {
			st.setScroll(old.offset)
			st.setViewport(old.viewport)
			st.setLastMaxY(old.lastMaxY)
			st.rows = old.rows
			if st.rows != nil {
				st.rows.anchor = old.anchor
			}
		}
	}
	w.scrollBuild = nil
}

// resetHorizontalScroll discards an offset placed in the old direction. An
// explicit reveal resolved in the new geometry keeps its draft across the
// accepting frame's placement passes.
func (b *builder) resetHorizontalScroll(n *node) bool {
	old := b.w.presentedNode(n.id)
	if old == nil || old.ts.layoutDirection == n.ts.layoutDirection {
		return false
	}
	if trial := b.w.scrollBuild; trial != nil {
		if draft, ok := trial.drafts[n.id]; ok && draft.direction == n.ts.layoutDirection {
			return false
		}
	}
	return true
}

func (b *builder) ownsScroll(id string) bool {
	if _, ok := b.w.scrollMotions[id]; ok {
		return true
	}
	if t := b.w.scrollBuild; t != nil {
		if _, ok := t.undo[id]; ok {
			return true
		}
	}
	for _, c := range b.w.scrollCommands {
		if c.kind != scrollCommandReveal {
			if c.ref == nil && c.id == id {
				if c.kind == scrollCommandOffset || c.kind == scrollCommandCaret {
					return true
				}
				if n := b.f.byID.get(id); n != nil && n.list != nil {
					return true
				}
			}
			if c.ref != nil {
				if n := b.f.refs[c.ref]; n != nil && n.id == id && !b.w.scrollInterrupted(c, n) && (c.kind == scrollCommandOffset || n.list != nil) {
					return true
				}
			}
			continue
		}
		// During construction, a kept or not-yet-built target can still
		// name the same scroll ancestors as it did in the presented frame.
		f := b.f
		leaf := b.scrollCommandNode(c, f)
		if leaf == nil && b.w.presented != nil {
			f = b.w.presented
			leaf = b.scrollCommandNode(c, f)
		}
		if leaf == nil || c.keyboard && c.id != b.w.focus {
			continue
		}
		for p := f.parent(leaf); p != nil; p = f.parent(p) {
			if p.id == id && !b.w.scrollInterrupted(c, p) {
				return true
			}
		}
	}
	return false
}

func (b *builder) scrollCommandNode(c scrollCommand, f *frame) *node {
	if c.ref != nil {
		return f.refs[c.ref]
	}
	return f.byID.get(c.id)
}

func (b *builder) saveOwnedScroll(id string, st *elemState) {
	// At buildListContent entry the list is registered but its row
	// measurements have not yet been attached. Placement calls us again.
	if count := len(b.lists); count != 0 {
		if n := b.lists[count-1]; n.id == id && n.list.tableRows && n.list.est > 0 && n.list.rows == nil {
			b.tableRowSource(n)
		}
	}
	if b.ownsScroll(id) {
		b.w.saveScroll(id, st)
	}
}

func (b *builder) shiftScrollAnchor(id string, amount float32) {
	if amount == 0 || !b.ownsScroll(id) {
		return
	}
	t := b.w.scrollTrial()
	if t.anchors == nil {
		t.anchors = map[string]float32{}
	}
	t.anchors[id] += amount
}

func (w *windowRuntime) sampleScrolls() {
	for id, m := range w.scrollMotions {
		n := w.presentedNode(id)
		if n == nil || n.isHidden() || n.slot != m.slot {
			continue
		}
		s := n.scroll
		if m.started {
			s, _ = m.segment.sample(w.now())
			if w.app.animationMode() != platform.MotionFull {
				s = m.segment.to
			}
			s = n.clampScroll(s)
		}
		w.draftScroll(id, s, false)
	}
}

// placedScroll is the geometry that will be presented if this build is
// accepted. For an existing container it uses the common committed-offset
// delta, the same input OnScroll and scrollbar visibility use.
func (b *builder) placedScroll(n *node) Point {
	delta, old := b.f.scrollDelta(b.w.presented, n)
	if old != nil && delta == (Point{}) {
		return old.scroll
	}
	return n.scroll
}

type scrollResolution struct {
	b     *builder
	trial *scrollTrial
	next  map[string]scrollMotion
	plans map[string]scrollMotion // pending endpoints used for nested projection
	// A request that touches multiple containers owns one completion.
	groups   map[*scrollSettlement]bool // true when interrupted
	relayout bool
	final    bool
	hidden   bool
}

// resolveScrolls runs after the pass has complete placed geometry and Ref
// bindings. An instant target or an out-of-range sample can ask for another
// placement pass; the builder never publishes the trial's earlier passes.
func (b *builder) resolveScrolls(final bool) passResult {
	w := b.w
	if len(w.scrollCommands) == 0 && len(w.scrollMotions) == 0 {
		return passDone
	}
	t := w.scrollTrial()
	t.errors, t.complete, t.advancing, t.retrying = nil, nil, false, false
	r := scrollResolution{b: b, trial: t, final: final, next: make(map[string]scrollMotion, len(w.scrollMotions)+len(w.scrollCommands)),
		hidden: w.platHidden || verifyPureValue(w, "scroll window occlusion", w.occluded)}
	for id, m := range w.scrollMotions {
		n := b.f.byID.get(id)
		if n == nil || !n.scrollable || !w.matchesScrollSlot(n, m.slot) {
			r.remember(m.settled, true)
			continue
		}
		if m.kind == scrollCommandReveal && n.style.overflowX == overflowScroll {
			if old := w.presentedNode(id); old != nil && old.ts.layoutDirection != n.ts.layoutDirection {
				m.verticalOnly = true
				if m.segment.from.X != 0 || m.segment.to.X != 0 || m.segment.velocity.X != 0 {
					r.remember(m.settled, true)
				}
			}
		}
		r.next[id] = m
		r.remember(m.settled, false)
	}
	for i, command := range w.scrollCommands {
		r.accept(command, i)
	}
	if r.restoreSuperseded() {
		if final {
			return passScrollRestore
		}
		return passRelayout
	}
	if len(r.next) > 1 {
		for _, m := range r.next {
			if m.kind == scrollCommandReveal {
				r.plans = maps.Clone(r.next)
				break
			}
		}
	}
	for id, m := range r.next {
		if r.groups[m.settled] {
			if m.dormant {
				delete(r.next, id)
				continue
			}
			m.settled = nil
		}
		n := b.f.byID.get(id)
		if keep := r.resolve(n, &m); keep {
			r.next[id] = m
			t.advancing = t.advancing || m.advancing
			t.retrying = t.retrying || m.retrying
		} else if m.kind == scrollCommandReveal && m.settled != nil && !r.groups[m.settled] {
			// A moving inner participant can still change the projected box
			// for this ancestor. Keep it available for placement, without
			// requesting frames after it arrives on its own axis.
			m.started, m.dormant = false, true
			r.next[id] = m
		} else {
			delete(r.next, id)
		}
	}
	var waiting map[*scrollSettlement]bool
	for id, m := range r.next {
		if m.settled != nil {
			if r.groups[m.settled] {
				if m.dormant {
					delete(r.next, id)
				} else {
					m.settled = nil
					r.next[id] = m
				}
			} else if !m.dormant {
				if waiting == nil {
					waiting = map[*scrollSettlement]bool{}
				}
				waiting[m.settled] = true
			}
		}
	}
	for id, m := range r.next {
		if m.dormant && !waiting[m.settled] {
			delete(r.next, id)
		} else {
			m.command = 0
			r.next[id] = m
		}
	}
	for group, interrupted := range r.groups {
		if !interrupted && group.fn != nil && !waiting[group] {
			t.complete = append(t.complete, group)
		}
	}
	slices.SortFunc(t.complete, func(a, b *scrollSettlement) int {
		if a.gen < b.gen {
			return -1
		}
		if a.gen > b.gen {
			return 1
		}
		return a.order - b.order
	})
	if len(r.next) == 0 {
		r.next = nil
	}
	t.motions, t.consumed = r.next, len(w.scrollCommands)
	if r.relayout {
		return passRelayout
	}
	return passDone
}

// A newer request can appear in Render or OnSizeChange after an earlier
// layout pass provisionally jumped to a different request's offset. Remove
// that input before laying out or starting the newly selected request.
func (r *scrollResolution) restoreSuperseded() bool {
	b, w, t := r.b, r.b.w, r.trial
	changed := false
	for id, draft := range t.drafts {
		if next, exists := r.next[id]; exists && next.command == draft.command {
			continue
		}
		delete(t.drafts, id)
		st := w.states[id]
		if st == nil {
			continue
		}
		offset := draft.offset
		if n := b.f.byID.get(id); n != nil && n.scrollable && !n.isHidden() {
			offset = n.clampScroll(offset)
			changed = changed || n.scroll != offset
		}
		st.setScroll(offset)
		if st.rows != nil {
			st.rows.anchor = draft.anchor
		}
	}
	return changed
}

func (r *scrollResolution) draft(n *node, m *scrollMotion, from, to Point) {
	t, w := r.trial, r.b.w
	if _, drafted := t.drafts[n.id]; !drafted {
		d := scrollDraft{direction: n.ts.layoutDirection, command: m.command, offset: from}
		if rows := w.states[n.id].rows; rows != nil {
			d.anchor = rows.anchor
		}
		if t.drafts == nil {
			t.drafts = map[string]scrollDraft{}
		}
		t.drafts[n.id] = d
	}
	w.draftScroll(n.id, to, m.kind != scrollCommandReveal)
	r.relayout = true
}

func (r *scrollResolution) remember(group *scrollSettlement, interrupted bool) {
	if group == nil {
		return
	}
	if r.groups == nil {
		r.groups = map[*scrollSettlement]bool{}
	}
	r.groups[group] = r.groups[group] || interrupted
}

func (r *scrollResolution) accept(c scrollCommand, order int) {
	b, w := r.b, r.b.w
	n := b.scrollCommandNode(c, b.f)
	if c.kind == scrollCommandReveal && c.keyboard && (c.id != w.focus || n == nil || n.isHidden()) {
		return
	}
	name := "ScrollTo"
	if c.kind == scrollCommandIndex {
		name = "ScrollToIndex"
	} else if c.kind == scrollCommandReveal {
		name = "ScrollIntoView"
	}
	if n == nil {
		if c.ref != nil {
			r.trial.errors = append(r.trial.errors, fmt.Errorf("ui: %s: %s", name, c.ref.missing()))
		} else if c.kind == scrollCommandReveal {
			r.trial.errors = append(r.trial.errors, fmt.Errorf("ui: ScrollIntoView: %s", b.f.noElement(c.id)))
		}
		return
	}
	if c.kind == scrollCommandCaret && (!w.matchesScrollSlot(n, c.caretSlot) || !b.caretRevealable(n, c.caretValue)) {
		return
	}
	if c.kind == scrollCommandOffset && !n.scrollable || c.kind == scrollCommandIndex && n.list == nil {
		if c.ref != nil {
			if c.kind == scrollCommandIndex {
				r.trial.errors = append(r.trial.errors, fmt.Errorf("ui: ScrollToIndex: %q is not a List or GridView", n.id))
			} else {
				r.trial.errors = append(r.trial.errors, fmt.Errorf("ui: ScrollTo: %q is not a scroll container", n.id))
			}
		}
		return
	}
	if c.kind != scrollCommandReveal && b.w.scrollInterrupted(c, n) {
		return
	}
	m := scrollMotion{command: order + 1, kind: c.kind, y: c.y, smooth: c.options.Smooth, keyboard: c.keyboard,
		center: c.center, caretValue: c.caretValue}
	if c.kind == scrollCommandReveal {
		m.reveal, m.leaf = n.id, n.slot
	} else if c.kind == scrollCommandIndex {
		m.row = scrollIndexTarget{index: c.index, key: c.rowKey, identified: c.rowKey != ""}
		if !m.row.resolve(n.list) {
			return // empty list or the selected row was removed
		}
	}
	if c.options.OnSettled != nil || c.kind == scrollCommandReveal {
		m.settled = &scrollSettlement{target: n.id, owner: c.owner, fn: c.options.OnSettled, gen: b.w.gen, order: order}
		r.remember(m.settled, false)
	}
	install := func(p *node) {
		r.remember(r.next[p.id].settled, true)
		m.slot = p.slot
		r.next[p.id] = m
	}
	if c.kind != scrollCommandReveal {
		install(n)
		return
	}
	// Install on all relevant ancestors, including ones already aligned.
	// They settle immediately unless a nested target has to move them.
	for p := b.f.parent(n); p != nil; p = b.f.parent(p) {
		if p.scrollable {
			if b.w.scrollInterrupted(c, p) {
				m.settled.fn = nil // direct input canceled the nested request's callback
			} else {
				install(p)
			}
		}
	}
}

func (r *scrollResolution) resolve(n *node, m *scrollMotion) bool {
	b, w := r.b, r.b.w
	current := b.placedScroll(n)
	m.advancing, m.retrying, m.dormant = false, false, false
	m.smooth = m.smooth && b.motionMode == platform.MotionFull
	if m.kind == scrollCommandCaret && !b.caretRevealable(n, m.caretValue) {
		return false
	}
	if n.isHidden() || m.kind != scrollCommandOffset && n.viewport(b.scale).Height <= 0 {
		if m.kind == scrollCommandReveal && m.keyboard {
			r.remember(m.settled, true)
			return false
		}
		m.started = false // placement has no usable range or viewport yet
		return true
	}
	if m.kind == scrollCommandReveal {
		leaf := b.f.byID.get(m.reveal)
		if leaf == nil || !w.matchesScrollSlot(leaf, m.leaf) || !b.f.contains(n, leaf) || m.keyboard && (m.reveal != w.focus || leaf.isHidden()) {
			r.remember(m.settled, true)
			return false
		}
		if leaf.isHidden() {
			m.started = false
			return true
		}
	}
	goal, valid := r.goal(n, m, current)
	if !valid {
		r.remember(m.settled, true)
		return false
	}
	old, active := w.scrollMotions[n.id]
	if prior := w.presentedNode(n.id); active && prior != nil && prior.ts.layoutDirection != n.ts.layoutDirection {
		// The sampled Y segment still follows the same physical axis.
		old.segment.from.X, old.segment.to.X, old.segment.velocity.X = 0, 0, 0
		old.segment.minimum.X, old.segment.maximum.X = n.scrollMin.X, n.scrollMax.X
	}
	old.segment.from.Y += r.trial.anchors[n.id]
	old.segment.to.Y += r.trial.anchors[n.id]
	velocity := Point{}
	if active && old.started {
		_, velocity = old.segment.sample(b.now)
		if current.X == n.scrollMin.X && velocity.X < 0 || current.X == n.scrollMax.X && velocity.X > 0 {
			velocity.X = 0
		}
		if current.Y == n.scrollMin.Y && velocity.Y < 0 || current.Y == n.scrollMax.Y && velocity.Y > 0 {
			velocity.Y = 0
		}
	}
	if m.kind != scrollCommandReveal {
		velocity.X = 0 // offset and index requests move only the vertical axis
	}
	if r.instant(n, m) {
		m.started = false
		missed := m.kind == scrollCommandIndex && !m.row.revealed
		if current != goal || missed {
			if old.retrying && old.segment.from == current && old.segment.to == goal {
				r.remember(m.settled, true)
				return false // the range and measured placement cannot advance further
			}
			if r.final {
				m.segment.from, m.segment.to = current, goal
				m.retrying = true
			} else {
				r.draft(n, m, current, goal)
			}
			return true
		}
		return false
	}
	if current == goal && (!m.started || velocity == (Point{})) && (m.kind != scrollCommandIndex || m.row.revealed) {
		return false
	}
	if m.started && old.segment.to == goal && old.segment.minimum == n.scrollMin && old.segment.maximum == n.scrollMax && b.now.Before(old.segment.start.Add(old.segment.duration)) {
		m.segment = old.segment
	} else {
		th := b.f.effectiveTheme(n, b.th)
		duration := scrollDuration(th, current, goal, n.viewport(b.scale))
		m.segment = scrollSegment{start: b.now, duration: duration, ease: th.EasingStandard, from: current, to: goal,
			velocity: velocity, minimum: n.scrollMin, maximum: n.scrollMax}
		m.started = true
	}
	m.advancing = true
	return true
}

func (r *scrollResolution) instant(n *node, m *scrollMotion) bool {
	if !m.smooth || r.b.motionMode != platform.MotionFull || r.hidden {
		return true
	}
	return !r.b.f.window(n).shows(n.bounds)
}

func (r *scrollResolution) goal(n *node, m *scrollMotion, from Point) (Point, bool) {
	b := r.b
	goal := from
	switch m.kind {
	case scrollCommandOffset:
		if !math.IsNaN(float64(m.y)) {
			goal.Y = m.y
		}
	case scrollCommandCaret:
		top, height := b.areaCaretLine(n, b.areaEdit(n))
		vpH := n.viewport(b.scale).Height
		if m.center {
			goal.Y = top + height/2 - vpH/2
		} else {
			preferred := from.Y
			if m.keyboard {
				preferred = m.y
			}
			goal.Y = revealScrollAxis(preferred, vpH, top, top+height)
		}
	case scrollCommandIndex:
		// Keep the intended alignment while the row is already revealed
		// at that destination. Choosing a new destination at each in-flight
		// sample would continuously interrupt its own deceleration.
		preferred := from.Y
		if m.bottom && n.stickBottom {
			// Follow the new edge only while it still reveals this key.
			// A reorder or a taller row can require leaving the bottom.
			preferred = n.scrollMax.Y
		} else if m.started {
			preferred = m.segment.to.Y + r.trial.anchors[n.id]
		}
		m.bottom = false
		y, ok := b.listScrollTarget(n, &m.row, preferred)
		if !ok {
			return from, false
		}
		goal.Y = y
		if n.list.heightChanged && r.instant(n, m) {
			// The next placement has the new row prefixes and range. A
			// jump to a newly measured end would be cut short by this
			// pass's older range. Placement still clamps the offset.
			return goal, true
		}
	case scrollCommandReveal:
		leaf := b.f.byID.get(m.reveal)
		if leaf == nil || leaf.isHidden() {
			return from, false
		}
		box := leaf.bounds
		for c := leaf; b.f.parent(c) != nil; c = b.f.parent(c) {
			p := b.f.parent(c)
			box = box.translate(b.f.toParentSpace(c)) // past a layer root: to its anchor's content
			if !p.scrollable {
				continue
			}
			box = box.translate(p.scrollShift()) // to p's own space
			at := b.placedScroll(p)
			if p == n {
				leftInset, rightInset, skipX := b.f.tablePinRevealInsets(p, leaf)
				goal = revealScrollTargetWithInsets(p, box, r.revealReference(p, m, at), b.scale, leftInset, rightInset, skipX)
				if m.verticalOnly && goal.X != at.X {
					r.remember(m.settled, true)
					goal.X = at.X
				}
				break
			}
			if inner, exists := r.plans[p.id]; exists {
				var to Point
				if inner.reveal == m.reveal {
					leftInset, rightInset, skipX := b.f.tablePinRevealInsets(p, leaf)
					to = revealScrollTargetWithInsets(p, box, r.revealReference(p, &inner, at), b.scale, leftInset, rightInset, skipX)
					if inner.verticalOnly {
						to.X = at.X
					}
				} else {
					to, _ = r.goal(p, &inner, at)
				}
				box.X -= (to.X - at.X) * p.zoom
				box.Y -= (to.Y - at.Y) * p.zoom
			}
			if visible := box.Intersect(p.paddingBox()); !visible.Empty() {
				box = visible
			}
		}
	}
	goal = n.clampScroll(goal)
	if m.kind != scrollCommandOffset && n.stickBottom {
		m.bottom = m.bottom || goal.Y == n.scrollMax.Y && n.scrollSpanY() > 0
		if m.bottom {
			goal.Y = n.scrollMax.Y
		}
	}
	return goal, true
}

// caretRevealable reports whether a caret request made when the edited
// text of field n was value still applies: n is the enabled, visible
// multi-line field, focus is still on it or inside its ID (its own popup,
// such as the context menu a right click opens in the same handler that
// moved the caret), and the text it will show is still value.
func (b *builder) caretRevealable(n *node, value string) bool {
	if !n.multilineField() || n.isHidden() || n.disabled || !b.w.focusIn(n.id) {
		return false
	}
	ed := b.areaEdit(n)
	return ed != nil && ed.text == value && b.w.resolvedFieldText(n) == value
}

func (w *windowRuntime) matchesScrollSlot(n *node, slot *nodeSlot) bool {
	if n.slot == slot {
		return true
	}
	if w.verifying() {
		// The reference build creates only slots needed for parent links.
		// The committed slot belongs to the prior frame shared with it.
		old := w.presentedNode(n.id)
		return old != nil && old.slot == slot
	}
	return false
}

func (w *windowRuntime) scrollInterrupted(c scrollCommand, n *node) bool {
	for _, slot := range c.interrupted {
		if w.matchesScrollSlot(n, slot) || n.slot == nil && w.presentedNode(n.id) != nil && w.presentedNode(n.id).slot == slot {
			return true
		}
	}
	return false
}

func (r *scrollResolution) revealReference(n *node, m *scrollMotion, at Point) Point {
	if m.started {
		end := m.segment.to
		end.Y += r.trial.anchors[n.id]
		return n.clampScroll(end)
	}
	if p, found := r.trial.revealAt[n.id]; found {
		return n.clampScroll(p)
	}
	if r.trial.revealAt == nil {
		r.trial.revealAt = map[string]Point{}
	}
	r.trial.revealAt[n.id] = at
	return at
}

// revealScrollTarget reveals an already positioned descendant, box in n's own
// space (ADR-096). Its bounds can include the projected final movement of
// nested scroll containers.
func revealScrollTarget(n *node, box Rect, from Point, scale float32) Point {
	return revealScrollTargetWithInsets(n, box, from, scale, 0, 0, false)
}

func revealScrollTargetWithInsets(n *node, box Rect, from Point, scale, leftInset, rightInset float32, skipX bool) Point {
	pb, vp, k := n.paddingBox(), n.viewport(scale), n.zoom
	top := (box.Y-pb.Y)/k + n.scroll.Y
	from.Y = revealScrollAxis(from.Y, vp.Height, top, top+box.Height/k)
	if n.style.overflowX == overflowScroll && !skipX {
		left := (box.X-pb.X)/k + n.scroll.X
		centerW := max(0, vp.Width-leftInset-rightInset)
		from.X = revealScrollAxis(from.X+leftInset, centerW, left, left+box.Width/k) - leftInset
	}
	return n.clampScroll(from)
}

func revealScrollAxis(from, size, first, last float32) float32 {
	// Between these alignments the target is fully visible, or fills the
	// viewport if larger than it. Move only as far as the nearer edge.
	end := last - size
	return clampf(from, min(first, end), max(first, end))
}

func (w *windowRuntime) commitScrolls() []*scrollSettlement {
	t := w.scrollBuild
	if t == nil {
		return nil
	}
	w.scrollBuild = nil
	w.scrollMotions = t.motions
	w.scrollAdvancing = t.advancing
	if t.retrying {
		w.markDirty()
	}
	clear(w.scrollCommands[:t.consumed])
	w.scrollCommands = w.scrollCommands[t.consumed:]
	if len(w.scrollCommands) == 0 {
		w.scrollCommands = nil
	}
	for _, err := range t.errors {
		w.reportOrEnqueueCommitError(err)
	}
	return t.complete
}

func (w *windowRuntime) cancelScroll(id string) bool {
	m, active := w.scrollMotions[id]
	if active {
		delete(w.scrollMotions, id)
		w.scrollAdvancing = false
		for key, other := range w.scrollMotions {
			if m.settled != nil && other.settled == m.settled {
				if other.dormant {
					delete(w.scrollMotions, key)
					continue
				}
				other.settled = nil
				w.scrollMotions[key] = other
			}
			w.scrollAdvancing = w.scrollAdvancing || other.advancing
		}
		if len(w.scrollMotions) == 0 {
			w.scrollMotions = nil
		}
	}
	return w.cancelQueuedScroll(id, false) || active
}

func (w *windowRuntime) cancelQueuedScroll(id string, keepKeyboard bool) bool {
	if len(w.scrollCommands) == 0 {
		return false
	}
	queued := false
	n := w.presentedNode(id)
	keep := w.scrollCommands[:0]
	for _, c := range w.scrollCommands {
		if keepKeyboard && c.keyboard {
			keep = append(keep, c)
			continue
		}
		if c.ref == nil && c.kind != scrollCommandReveal {
			if c.id == id {
				queued = true
				continue
			}
		} else if n != nil && n.slot != nil && !slices.Contains(c.interrupted, n.slot) {
			leaf := w.presentedNode(c.id)
			if c.ref != nil {
				leaf = w.presentedRef(c.ref)
			}
			// The accepting frame may attach a Ref to a different node.
			// Keep the command and exclude only the container that got input.
			c.interrupted = append(c.interrupted, n.slot)
			if leaf != nil && (c.kind == scrollCommandReveal && leaf != n && w.presented.contains(n, leaf) || c.kind != scrollCommandReveal && leaf == n) {
				queued = true
			}
		}
		keep = append(keep, c)
	}
	clear(w.scrollCommands[len(keep):])
	w.scrollCommands = keep
	return queued
}

func (w *windowRuntime) keyboardScrollTarget(n *node) (Point, bool) {
	for i := len(w.scrollCommands) - 1; i >= 0; i-- {
		c := w.scrollCommands[i]
		if (c.kind == scrollCommandOffset || c.kind == scrollCommandCaret) && c.keyboard && c.id == n.id {
			return n.clampScroll(Point{X: n.scroll.X, Y: c.y}), true
		}
	}
	if m, ok := w.scrollMotions[n.id]; ok {
		if (m.kind == scrollCommandOffset || m.kind == scrollCommandCaret) && m.keyboard {
			return n.clampScroll(Point{X: n.scroll.X, Y: m.y}), true
		}
		return n.scroll, false
	}
	if st := w.states[n.id]; st != nil {
		return n.clampScroll(st.scroll), false
	}
	return n.scroll, false
}

func (w *windowRuntime) keyboardScroll(n *node, target Point) {
	w.scrollCommands = append(w.scrollCommands, scrollCommand{id: n.id, kind: scrollCommandOffset, y: target.Y,
		keyboard: true, options: ScrollOptions{Smooth: true}})
	w.markDirty()
}
