package ui

import (
	"reflect"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

type viewInputFlags uint8

const (
	viewFlagPrivate viewInputFlags = 1 << iota
	viewFlagHidden
	viewFlagFill
	viewFlagLabelText
	viewFlagToolbarNoShrink
	viewFlagFitRoot
	viewFlagLogicalChild
)

// viewBuildInput is everything inherited from outside a view's element tree.
// Anonymous layout keys also depend on the insertion position in the parent.
type viewBuildInput struct {
	scope          string
	text           textStyle
	parentKey      layoutKey
	layer          layoutKey
	index          int   // insertion point in the parent's built children
	childIndex     int   // declaration index for nested skip slots, independent of nil and ForEach outputs
	componentDepth uint8 // number of enclosing Build calls, including this boundary
	flexDirection  uint8 // layout direction is inherited in text
	disabled       bool
	flags          viewInputFlags
	motionMode     platform.MotionMode
	layoutVersion  uint64
	ctx            *buildContext
}

func (in viewBuildInput) equal(other viewBuildInput) bool {
	if in.scope != other.scope ||
		in.parentKey != other.parentKey ||
		in.layer != other.layer ||
		in.index != other.index ||
		in.childIndex != other.childIndex ||
		in.componentDepth != other.componentDepth ||
		in.flexDirection != other.flexDirection ||
		in.disabled != other.disabled ||
		in.flags != other.flags ||
		in.motionMode != other.motionMode ||
		in.layoutVersion != other.layoutVersion ||
		in.text != other.text {
		return false
	}
	return in.ctx.equal(other.ctx)
}

func (in viewBuildInput) toolbarNoShrink() bool {
	return in.flags&viewFlagToolbarNoShrink != 0
}

func (in viewBuildInput) logicalChild() bool {
	return in.flags&viewFlagLogicalChild != 0
}

type viewState struct {
	exists, hovered, pressed, dragging, dragOver bool
	focused, tooltip, open                       bool
	scroll                                       Point
	viewport                                     Size
	lastMaxY                                     float32
}

// A cache's root is the view's subtree in the latest frame using it. Reuse
// keeps or shares that subtree with the new frame (D110, D106); a view whose
// subtree is already used in the same pass (a duplicate, which fails the
// frame) is built anew. Nodes refer to their parents through slots
// (incremental_slots.go), so no node retains an earlier frame.
//
// A build is stale once something it depends on changed (D109): a state it
// read or its view. The states notify the builds that read them, and a build
// that stops being current, stale or with such builds within it, notifies
// the builds containing it, which list it in inner. Reusing a build with
// inner builds rebuilds only the paths to them (see rebuildPath).
//
// The builds form a hierarchy (ADR-016 §6.1, 2.3d): views lists the builds of
// the views directly within this one's output, in tree order, and outer and
// more link back. A build is in the frame while a chain of containers leads
// to a view the frame reached (see held), so keeping a subtree needs no visit
// of the views within it.
type viewBuildFlags uint8

const (
	viewBuildPrivate viewBuildFlags = 1 << iota
	viewBuildHasImages
	viewBuildHasSourceImages
	viewBuildHasVectorIcons
	viewBuildHasRadioTargets
	viewBuildHasToolbars
	viewBuildHasMountedActions
	viewBuildHasThemeScopes
)

func (c *viewBuildCache) hasFlag(f viewBuildFlags) bool {
	return c.flags&f != 0
}

func (c *viewBuildCache) setFlag(f viewBuildFlags, on bool) {
	if on {
		c.flags |= f
	} else {
		c.flags &^= f
	}
}

func (b *builder) markBuildFlag(f viewBuildFlags) {
	for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasFlag(f); i-- {
		b.viewBuilds[i].flags |= f
	}
}

type viewBuildCache struct {
	root            *node
	view            View
	component       Element // nil for a view; otherwise view owns the component
	input           viewBuildInput
	rendered        uint64
	output          uint64 // the output built (viewEntry.output)
	safe            bool
	stale           bool
	hasForEachBelow bool
	flags           viewBuildFlags
	// reads are the states the view's own elements read; the views within
	// record theirs.
	reads           []stateRead
	valueBoundaries int // promoted components in this subtree, including its root
	// outer is the build containing this one when it was last made or
	// reused within one; more are further live containers (incremental_notify.go).
	outer  *viewBuildCache
	more   []*viewBuildCache
	views  []*viewBuildCache
	inner  []*viewBuildCache // builds in views that are not current, in notification order
	verify *verifyViewTape
	// check is the verification mode's snapshot of the reads, which tests
	// that every change notified the build.
	check []viewState
	// used is the last build pass that built the view or visited it in a
	// reuse; a kept build's views are not visited (see cacheValid).
	// stagedMotionPass is the pass that last wrote an uncommitted style
	// transition update while building this cache.
	used             uint64
	stagedMotionPass uint64
	toolbars         []*toolbarMeta
	toolbarItem      *toolbarItemMeta    // item metadata when this cache builds a direct Toolbar child
	toolbarWrapper   *toolbarWrapperSpec // wrapping ToolbarItem() metadata around a child View
	images           []*nodeSlot
	imageEpoch       uint64
	sourceImages     []imageBinding
	vectorIcons      []vectorIconBinding
	mountedActions   []*actionMeta
	themeBoundaries  []themeScopeBoundary
	// RadioGroup OnSelect target for the common single-group view (inline, no
	// extra allocation); radio holds outer-group dependencies, replay values,
	// build errors, and overflow targets only when needed (ADR-060 stage 8).
	radioTarget frameRadioTarget
	radio       *viewRadioCache
}

type viewRadioCache struct {
	dep          radioGroupDep
	vals         []radioItemElement
	errs         []error
	targetsExtra []frameRadioTarget
}

func (c *viewBuildCache) ensureRadio() *viewRadioCache {
	if c.radio == nil {
		c.radio = &viewRadioCache{}
	}
	return c.radio
}

// radioGroupDep records the enclosing RadioGroup context observed by a view
// build (or a nested view within it) when its Radios depend on a group outside
// the view. Views that read no outer RadioGroup keep used=false and keep
// reusing even when an enclosing group's selected value changes.
type radioGroupDep struct {
	used        bool
	inGroup     bool
	hadOuterDup bool
	groupScope  string
	groupID     string
	valueType   reflect.Type
	invalidType bool
	invalidGrp  bool
	hasOnSelect bool
	actionMeta  *actionMeta
	group       radioGroupElement
}

func (b *builder) pushViewSeenAt() {
	rs := b.radio
	if rs == nil || len(rs.groups) == 0 {
		return
	}
	for len(rs.viewSeenAt) < len(b.viewBuilds)-1 {
		rs.viewSeenAt = append(rs.viewSeenAt, 0)
	}
	ctx := &rs.groups[len(rs.groups)-1]
	rs.viewSeenAt = append(rs.viewSeenAt, ctx.seenStart+ctx.seenCount)
}

func (b *builder) popViewSeenAt() {
	if rs := b.radio; rs != nil && len(rs.viewSeenAt) >= len(b.viewBuilds) {
		rs.viewSeenAt = rs.viewSeenAt[:len(b.viewBuilds)-1]
	}
}

func (b *builder) recordRadioOutsideGroup() {
	for _, c := range b.viewBuilds {
		r := c.ensureRadio()
		if !r.dep.used {
			r.dep = radioGroupDep{used: true, inGroup: false}
		}
	}
}

func (b *builder) recordRadioOuterGroup(ctx *radioGroupCtx) {
	for i := ctx.viewDepth; i < len(b.viewBuilds); i++ {
		r := b.viewBuilds[i].ensureRadio()
		if !r.dep.used {
			r.dep = radioGroupDep{
				used:        true,
				inGroup:     true,
				groupScope:  ctx.scope,
				groupID:     ctx.localID,
				valueType:   ctx.valueType,
				invalidType: ctx.invalidType,
				invalidGrp:  ctx.invalidGrp,
				hasOnSelect: ctx.hasOnSelect,
				actionMeta:  ctx.actionMeta,
				group:       ctx.group,
			}
		}
	}
}

func (b *builder) radioDepMatches(c *viewBuildCache) bool {
	if c.radio == nil || !c.radio.dep.used {
		return true
	}
	d := &c.radio.dep
	if d.hadOuterDup {
		return false
	}
	rs := b.radio
	if !d.inGroup {
		return rs == nil || len(rs.groups) == 0
	}
	if rs == nil || len(rs.groups) == 0 {
		return false
	}
	ctx := &rs.groups[len(rs.groups)-1]
	if d.groupScope != ctx.scope || d.groupID != ctx.localID || d.valueType != ctx.valueType ||
		d.invalidType != ctx.invalidType || d.invalidGrp != ctx.invalidGrp ||
		d.hasOnSelect != ctx.hasOnSelect || d.actionMeta != ctx.actionMeta {
		return false
	}
	if !ctx.invalidType {
		if !ctx.group.sameSelected(d.group) {
			return false
		}
		for _, item := range c.radio.vals {
			if ctx.hasSeen(rs, item) {
				return false
			}
		}
	}
	return true
}

func (b *builder) replayViewEffects(c *viewBuildCache) {
	b.replayRadioReuse(c)
	if c.hasFlag(viewBuildHasMountedActions) {
		b.restoreMountedActions(c, nil)
	}
	if c.hasFlag(viewBuildHasThemeScopes) {
		b.restoreThemeScopes(c, nil)
	}
}

func (b *builder) replayRadioReuse(c *viewBuildCache) {
	if r := c.radio; r != nil {
		if r.dep.used {
			if !r.dep.inGroup {
				b.recordRadioOutsideGroup()
			} else {
				rs := b.radio
				ctx := &rs.groups[len(rs.groups)-1]
				r.dep.group = ctx.group // renew so old RadioGroupElements are not retained
				b.recordRadioOuterGroup(ctx)
				for _, item := range r.vals {
					ctx.addSeen(rs, item)
				}
				if len(r.vals) != 0 {
					for i := ctx.viewDepth; i < len(b.viewBuilds); i++ {
						rc := b.viewBuilds[i].ensureRadio()
						rc.vals = append(rc.vals, r.vals...)
					}
				}
			}
		}
		for _, err := range r.errs {
			b.addRadioError(err)
		}
	}
	if c.hasFlag(viewBuildHasRadioTargets) {
		b.restoreRadioTargets(c, nil)
	}
}

func (b *builder) viewInput(parent *node, scope string, ts textStyle, disabled bool) viewBuildInput {
	var flags viewInputFlags
	if b.toolbarNoShrink {
		flags |= viewFlagToolbarNoShrink
	}
	in := viewBuildInput{
		scope: scope, text: ts, disabled: disabled, componentDepth: uint8(b.compDepth),
		layer: b.layerKey, motionMode: b.motionMode, layoutVersion: b.w.layoutVersion,
		ctx: b.ctx, childIndex: b.childIndex,
	}
	if parent != nil {
		idx := len(parent.children)
		if b.slotLogicalParent == parent {
			if b.slotRowPrefix != "" {
				if b.slotLogicalIndex >= 0 {
					idx = b.slotLogicalIndex
				}
			} else {
				flags |= viewFlagLogicalChild
			}
		}
		in.parentKey, in.index = b.slotOf(parent).key, idx
		if parent.private {
			flags |= viewFlagPrivate
		}
		if parent.hidden {
			flags |= viewFlagHidden
		}
		if parent.up == nil && b.w.fitPanel.enabled {
			flags |= viewFlagFitRoot
		} else if parent.up == nil || parent.fillChild {
			flags |= viewFlagFill
		}
		in.flexDirection = uint8(parent.style.direction)
	}
	for p := parent; p != nil; p = b.f.parent(p) {
		if isLabelTextControlRole(p.role) {
			flags |= viewFlagLabelText
		}
	}
	in.flags = flags
	return in
}

func (w *windowRuntime) viewState(id string) viewState {
	s := viewState{focused: w.focus == id, tooltip: w.tooltip == id}
	if st := w.states[id]; st != nil {
		s.exists = true
		s.hovered, s.pressed, s.dragging, s.dragOver = st.hovered, st.pressed, st.dragging, st.dragOver
		s.scroll, s.viewport, s.lastMaxY, s.open = st.scroll, st.viewport, st.lastMaxY, st.open
	}
	return s
}

func (s viewState) consumed(fields stateFields) viewState {
	if fields == stateAll {
		return s
	}
	out := viewState{
		exists: s.exists, hovered: fields&stateHover != 0 && s.hovered,
		pressed: fields&statePress != 0 && s.pressed, dragging: fields&stateDragging != 0 && s.dragging,
		dragOver: fields&stateDragOver != 0 && s.dragOver, focused: fields&stateFocus != 0 && s.focused,
		tooltip: fields&stateTooltip != 0 && s.tooltip, open: fields&stateOpen != 0 && s.open,
	}
	if fields&stateScroll != 0 {
		out.scroll = s.scroll
	}
	if fields&stateViewport != 0 {
		out.viewport = s.viewport
	}
	if fields&stateRangeEnd != 0 {
		out.lastMaxY = s.lastMaxY
	}
	return out
}

func (b *builder) state(id string) *elemState {
	return b.readState(id, stateAll)
}

// readState records a read in the innermost view being built; the views
// containing it depend on it through that view's build. Complex state
// consumers take the full build path until their complete dependencies can
// be represented.
func (b *builder) readState(id string, fields stateFields) *elemState {
	st := b.w.state(id)
	n := len(b.viewBuilds)
	if n == 0 {
		return st
	}
	if st.edit != nil || st.menu != nil || st.table != nil || st.comp != nil || st.rows != nil {
		b.noViewReuse()
	}
	r := stateRead{id: id, st: st, ver: st.ver, fields: fields}
	b.addRead(b.viewBuilds[n-1], r)
	if len(b.memos) != 0 {
		b.memoDeps = append(b.memoDeps, r)
	}
	return st
}

// A scroller other than a List, StickToBottom included (ADR-096), consumes
// its offset, viewport and range only in place: the build copies the offset
// into the node, and place clamps it against the viewport and range and
// writes all three back, also for a kept subtree (sameScroll), so none is a
// build input (D3500, D3660). Only List rows read the viewport and range
// while building. The read keeps the state live and keeps whatever fields
// the element's other operations need.
func (b *builder) scrollerState(id string, fields stateFields) *elemState {
	return b.readState(id, fields)
}

func (b *builder) addRead(c *viewBuildCache, r stateRead) {
	if !c.safe {
		return // never reused
	}
	if n := len(c.reads); n != 0 && c.reads[n-1].st == r.st && c.reads[n-1].ver == r.ver {
		c.reads[n-1].fields |= r.fields
		return
	}
	c.reads = append(c.reads, r)
}

func (b *builder) noViewReuse() {
	for _, c := range b.viewBuilds {
		c.safe = false
	}
	for i := range b.memos {
		b.memos[i].safe = false
	}
}

func (b *builder) buildView(v View, parent *node, scope string, ts textStyle, disabled bool) *node {
	prevDeps, prevThemeDeps, prevMut := b.skipDeps, b.skipThemeDeps, b.skipMutableKeyed
	b.skipDeps, b.skipThemeDeps, b.skipMutableKeyed = nil, nil, nil
	defer func() {
		b.skipDeps, b.skipThemeDeps, b.skipMutableKeyed = prevDeps, prevThemeDeps, prevMut
	}()
	el := b.w.renderView(v, scope, ts.layoutDirection, b.th)
	return b.buildViewOutput(v, el, parent, scope, ts, disabled)
}

// buildViewOutput also accepts the root's already rendered output: root Render
// precedes the window's theme lookup, preserving the existing frame ordering.
func (b *builder) buildViewOutput(v View, el Element, parent *node, scope string, ts textStyle, disabled bool) *node {
	b.pushBoundary(v, nil)
	defer b.popBoundary()
	w := b.w
	e := w.views[v]
	defer b.restoreOutputScope(b.enterCached(e.output))
	in := b.viewInput(parent, scope, ts, disabled)
	start := w.verifyStart()
	c := e.build
	var root *node
	reused := false
	switch b.reuse(e, c, in) {
	case reuseWhole:
		root, reused = b.reuseView(c, parent)
	case reusePath:
		if todo, ok := b.pathTodo(c, parent); ok {
			root, reused = b.rebuildPath(c, parent, todo), true
		}
	}
	if reused {
		b.toolbarNoShrink = false
	} else {
		if w.verifying() {
			// Reference construction never consumes or replaces a view cache.
			return b.build(el, parent, v, scope, ts, disabled)
		}
		c, root = b.buildViewNew(e, nil, e.output, e.build, el, in, parent)
	}
	if n := len(b.viewBuilds); n != 0 {
		o := b.viewBuilds[n-1]
		w.verifyNested(start, len(o.views))
		w.linkOuter(c, o)
	}
	b.recordView(c)
	return root
}

// reuseView makes c's subtree, which needs no rebuild, part of the frame. It
// reports false when nodes of the subtree are already part of this pass's
// frame (see canShareView); the view is then built anew.
func (b *builder) reuseView(c *viewBuildCache, parent *node) (*node, bool) {
	w := b.w
	keep := c.root != nil && c.used != w.passSeq && b.canKeepView(c, parent)
	if !keep && !b.canShareView(c) {
		return nil, false
	}
	if c.containsForEach() && !b.cachedForEachSourcesMatch(c) {
		return nil, false
	}
	w.reusedViews++
	w.verifyViewReuse(c)
	switch {
	case c.root == nil:
		b.useViews(c)
		b.replayViewEffects(c)
		return nil, true
	case keep:
		// The views within are neither visited nor marked: the hierarchy
		// keeps them live (see held). No view of the kept subtree counts
		// as reached (see invalidate): invalidating one during the pass
		// builds the pass again (see restarting), which renders it.
		root := b.keepView(c)
		if root == nil {
			return nil, true
		}
		c.used = w.passSeq
		if e := b.markViewUsed(c); c.component == nil {
			e.pass = 0
		}
		b.replayViewEffects(c)
		return root, true
	}
	root := b.shareView(c, parent)
	if root != nil {
		b.useViews(c)
		b.replayViewEffects(c)
	}
	return root, true
}

func (b *builder) buildSkipComponentNodes(parent *node, component, el Element, owner View, in viewBuildInput) *node {
	if slot, ok := component.(*skipSlot); ok && !slot.stagedRebuilt && !b.w.verifying() {
		prev := b.beginSkipPathScope(slot)
		defer b.endSkipPathScope(slot, prev, in.text.layoutDirection)
		return b.buildComponentNodes(parent, component, el, owner, in)
	}
	return b.buildComponentNodes(parent, component, el, owner, in)
}

// buildViewNew rebuilds a view or component from its application output.
func (b *builder) buildViewNew(e *viewEntry, component Element, output uint64, old *viewBuildCache, el Element, in viewBuildInput, parent *node) (*viewBuildCache, *node) {
	w := b.w
	// The builds containing the old one cannot be reused with it.
	w.replaceBuild(old)
	w.rebuiltViews++
	// A view without output renders again whenever it is built; cached component
	// boundaries (including nil-output ForEach rows) retain their empty output.
	c := &viewBuildCache{view: e.view, component: component, input: in, rendered: e.rendered, output: output, safe: b.tree == w.tree && (el != nil || component != nil), used: w.passSeq,
		imageEpoch: imageResizes.Load()}
	if component != nil {
		c.valueBoundaries = 1
	}
	if n := len(b.viewBuilds); n != 0 {
		c.outer = b.viewBuilds[n-1]
	}
	if old != nil && c.safe {
		c.reads = make([]stateRead, 0, len(old.reads))
	}
	b.viewBuilds = append(b.viewBuilds, c)
	b.pushViewSeenAt()
	done := w.verifyViewBuild(&c.verify)
	outer := b.nodes
	var root *node
	if component == nil {
		b.nodes = newNodeArena(e.nodes)
		root = b.build(el, parent, e.view, in.scope, in.text, in.disabled)
		hint := b.nodes.hint()
		if e.nodes != hint {
			if tx := w.activeFrameTx(); tx != nil {
				tx.saveView(e)
			}
			e.nodes = hint
		}
	} else {
		root = b.buildSkipComponentNodes(parent, component, el, e.view, in)
	}
	b.nodes = outer
	if done != nil {
		done()
	}
	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
	c.root = root
	if root != nil && root.born != w.passSeq {
		// The root is a reused element memo's: place may replace it with a
		// copy, which must become the cache's root (see copyShared).
		b.shared = append(b.shared, c)
	}
	if e.dirty {
		c.markStale() // invalidated while it was built
	}
	if !b.failed() {
		// Later changes, by place among others, notify the build.
		if c.safe && !c.stale {
			w.register(c)
		}
		if component == nil {
			e.build = c
		} else {
			r := e.comps[component]
			r.build = c
			e.comps[component] = r
		}
	} else {
		c.markStale() // never installed: the views reused within it drop it
	}
	return c, root
}

// useViews marks c and the builds within it used by this pass, and their
// views and states seen: sharing visits the whole subtree.
func (b *builder) useViews(c *viewBuildCache) {
	w := b.w
	c.used = w.passSeq
	if e := b.markViewUsed(c); c.component == nil {
		e.pass = w.passSeq
	} // reached (see invalidate)
	// The reads' states are live: c was reused or built by the committed
	// frame, which saw them.
	for _, r := range c.reads {
		w.seeState(r.id, r.st)
	}
	for _, d := range c.views {
		b.useViews(d)
	}
}

// reuseKind is how a view's build is reused.
type reuseKind uint8

const (
	reuseNone  reuseKind = iota // built anew
	reuseWhole                  // the subtree as it is (reuseView)
	reusePath                   // the paths to the builds within that are not current (rebuildPath)
)

func (c *viewBuildCache) outputStale(e *viewEntry) bool {
	if c.component == nil {
		return c.rendered != e.rendered
	}
	r := e.comps[c.component]
	return r.dirty || r.output != c.output
}

func (b *builder) reuse(e *viewEntry, c *viewBuildCache, in viewBuildInput) reuseKind {
	w := b.w
	if b.noNodeReuse || w.verifying() || b.tree != w.tree || c == nil || !c.safe || c.stale || e.dirty ||
		c.stagedMotionPass > w.committedPass || c.outputStale(e) || !c.input.equal(in) || !b.radioDepMatches(c) ||
		w.verify != nil && c.verify == nil || w.refAsk.pending() || !w.cacheValid(c) {
		return reuseNone
	}
	if w.verifyIncremental && !b.verifyNotified(c) {
		return reuseNone
	}
	if len(c.inner) != 0 {
		return reusePath
	}
	return reuseWhole
}

// cacheValid reports whether no slot of c's subtree can have been released:
// c, or the nearest build containing it with output, was used by the last
// committed frame, or its root is that frame's version, which the frame had
// with its whole subtree. A build unused since may hold released slots.
func (w *windowRuntime) cacheValid(c *viewBuildCache) bool {
	for ; c != nil; c = c.outer {
		if c.used >= w.committedPass {
			return true
		}
		if n := c.root; n != nil {
			return n.slot != nil && n.slot.cur == n
		}
	}
	return false
}

// verifyNotified checks that a build that was not notified of a change has
// none: its states are unchanged, and so are the views within it it does not
// list as inner.
func (b *builder) verifyNotified(c *viewBuildCache) bool {
	w := b.w
	if len(c.check) != len(c.reads) {
		b.errorf("internal: view build has %d reads and %d checks", len(c.reads), len(c.check))
		return false
	}
	for i, r := range c.reads {
		switch {
		case w.states[r.id] != r.st:
			b.errorf("internal: state %q read by a reusable view build was replaced", r.id)
		case r.changed():
			b.errorf("internal: state %q changed without marking its reader stale", r.id)
		case w.viewState(r.id).consumed(r.fields) != c.check[i]:
			b.errorf("internal: state %q changed without its setter", r.id)
		default:
			continue
		}
		return false
	}
	for _, d := range c.views {
		if slices.Contains(c.inner, d) {
			continue
		}
		child := w.views[d.view]
		if d.stale || len(d.inner) != 0 || child == nil || child.el == nil || child.dirty || !d.current(w) ||
			d.outputStale(child) {
			b.errorf("internal: a view within a reusable view build changed without marking it stale")
			return false
		}
		if !b.verifyNotified(d) {
			return false
		}
	}
	return true
}

// containsForEach reports whether c itself is a ForEach boundary or strictly
// contains at least one ForEach boundary in its cached descendants.
func (c *viewBuildCache) containsForEach() bool {
	if c == nil {
		return false
	}
	if _, isFE := c.component.(*forEachSlot); isFE {
		return true
	}
	return c.hasForEachBelow
}

func (b *builder) markHasForEachAbove(start int) {
	for i := start; i >= 0 && !b.viewBuilds[i].hasForEachBelow; i-- {
		b.viewBuilds[i].hasForEachBelow = true
	}
}

func (b *builder) forEachSourceMatches(s *forEachSlot) bool {
	base := s.replayBase()
	a := s.activeAdapter()
	if !base.valid || a == nil {
		return false
	}
	if a.notifier() == base.notifier {
		return true
	}
	if s.committedValid && !b.w.verifying() {
		if e := s.slotKey.owner; e != nil && b.w.views[e.view] == e {
			if r, ok := e.comps[s]; ok && !r.dirty {
				b.w.markComponentDirty(e.view, s, "", causeEvent, false)
			}
		}
	}
	return false
}

// cachedForEachSourcesMatch checks top-down that kept ForEach boundaries in
// c's subtree still bind to the same ModelNotifier instance as their baseline.
// It stops at outer mismatches without touching inner proxies under detached
// outer rows and uses hasForEachBelow to skip flat subtrees in O(1).
func (b *builder) cachedForEachSourcesMatch(c *viewBuildCache) bool {
	if c == nil {
		return true
	}
	if s, ok := c.component.(*forEachSlot); ok {
		if !b.forEachSourceMatches(s) {
			return false
		}
		if !c.hasForEachBelow {
			return true
		}
	} else if !c.hasForEachBelow {
		return true
	}
	for _, child := range c.views {
		if child != nil && child.containsForEach() && !b.cachedForEachSourcesMatch(child) {
			return false
		}
	}
	return true
}

// recordView adds c to the views of the build containing it. The builds
// containing an unsafe one are unsafe.
func (b *builder) recordView(c *viewBuildCache) {
	if n := len(b.viewBuilds); n != 0 {
		o := b.viewBuilds[n-1]
		o.views = append(o.views, c)
		o.valueBoundaries += c.valueBoundaries
		if c.containsForEach() {
			b.markHasForEachAbove(n - 1)
		}
		if !c.safe {
			for _, o := range b.viewBuilds {
				o.safe = false
			}
		}
	}
	// Memos never contain views (see memoizable).
	for i := range b.memos {
		b.memos[i].safe = false
	}
}

// current reports whether the view or component still owns this build.
func (c *viewBuildCache) current(w *windowRuntime) bool {
	e := w.views[c.view]
	if e == nil {
		return false
	}
	if c.component != nil {
		return e.comps[c.component].build == c
	}
	return e.build == c
}

// markViewUsed marks the view or component reached in this pass. A kept
// boundary holds its descendants through their outer links.
func (b *builder) markViewUsed(c *viewBuildCache) *viewEntry {
	w := b.w
	e := w.views[c.view]
	if c.component == nil {
		w.seeView(e)
		if e.scope != c.input.scope {
			if tx := w.activeFrameTx(); tx != nil {
				tx.saveView(e)
			}
			e.scope = c.input.scope
		}
	} else {
		w.componentLifeVisits++
		r := e.comps[c.component]
		r.seen, r.seenPass = w.gen, w.passSeq
		e.comps[c.component] = r
	}
	return e
}

// canShareView reports that no node of the cached subtree is already part of
// this pass's frame (a view embedded twice, or rebuilt earlier in the pass).
func (b *builder) canShareView(c *viewBuildCache) bool {
	if c.used == b.w.passSeq {
		return false
	}
	for _, d := range c.views {
		if !b.canShareView(d) {
			return false
		}
	}
	return true
}

// shareView makes the cached subtree part of the new frame as is; place
// keeps or copies its geometry (see placeShared).
func (b *builder) shareView(c *viewBuildCache, parent *node) *node {
	old := c.root
	root, ok := b.shareRoot(old, parent)
	if !ok {
		return nil
	}
	if root != old {
		c.moveRoot(old, root)
	}
	if c.hasFlag(viewBuildHasImages) {
		b.markImages()
	}
	if c.hasFlag(viewBuildHasSourceImages) {
		b.markSourceImages()
		b.shareSourceImages(c)
	}
	if c.hasFlag(viewBuildHasVectorIcons) {
		b.markVectorIcons()
		b.shareVectorIcons(c)
	}
	if c.hasFlag(viewBuildHasToolbars) {
		b.collectViewToolbars(c, nil)
	}
	if c.hasFlag(viewBuildHasThemeScopes) {
		b.restoreThemeScopes(c, nil)
	}
	b.shared = append(b.shared, c)
	return root
}

// moveRoot replaces the root old of c and of the views within c whose output
// is old (a view whose output is an embedded view).
func (c *viewBuildCache) moveRoot(old, root *node) {
	c.root = root
	for _, d := range c.views {
		if d.root == old {
			d.moveRoot(old, root)
		}
	}
}

// shareRoot shares the subtree rooted at n, a node of an earlier pass, with
// the new frame under parent. The nodes below n refer to n's slot, which each
// frame resolves to its own version. n refers to its parent's slot: when the
// root moves to another parent (memo roots can), the new frame gets a copy of
// the root alone, which keeps n's slot.
func (b *builder) shareRoot(n, parent *node) (*node, bool) {
	if up := b.slotOf(parent); n.up != up {
		cp := new(node)
		*cp = *n
		cp.reborn(b.w.passSeq)
		cp.up, cp.hits, cp.children = up, nil, slices.Clone(n.children)
		n = cp
	}
	_, ok := b.shareViewNode(n, parent)
	return n, ok
}

// shareViewNode registers a shared node with the new frame. It reports whether
// the node's layout handle changed.
func (b *builder) shareViewNode(n, parent *node) (lidChanged, ok bool) {
	if frameMetricsEnabled {
		b.w.metricCount(metricReused, 1)
	}
	if n.slot != nil {
		if b.w.verifyIncremental && b.w.slots[n.slot.key] != n.slot {
			b.errorf("internal: shared node %s has a released slot", describeNode(n))
			return false, false
		}
		b.bind(n, false)
	}
	if n.id != "" {
		if !n.toolbarOverflowMore {
			if tbScope, ok := b.reservedOverflowScope(n.id); ok {
				b.reservedOverflowError(n.id, tbScope)
				return false, false
			}
		}
		if existing, exists := b.ids[n.id]; exists {
			b.duplicateIDError(existing, n, n.id)
			return false, false
		}
		b.ids[n.id] = n
	}
	if !b.attachRef(n, n.ref, n.scope) {
		return false, false
	}
	if n.private {
		b.markPrivate()
	}
	kids := false
	for _, c := range n.children {
		changed, ok := b.shareViewNode(c, n)
		if !ok {
			return false, false
		}
		kids = kids || changed
	}
	// Rich links share their text parent's measurement and have no layout node.
	if parent != nil && parent.kind == kindText && n.role == RoleLink {
		return false, true
	}
	old := n.lid
	b.refreshLayout(n, kids)
	return n.lid != old, true
}
