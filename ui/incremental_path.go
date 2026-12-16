package ui

import "slices"

// Path rebuilds (ADR-016 §6.1, 2.3d). A build whose subtree is the presented
// frame's and that lists inner builds, views directly within it that are not
// current (see markStale), is reused by building again only those: each is
// reused the same way in turn or built anew, under copies of the nodes on the
// path from the build's root to its own. The rest of the subtree is kept as
// keepView keeps it, the views within neither visited nor marked, so a change
// deep in a large hierarchy visits the views and makes the nodes on its path
// only, whatever the number of their siblings.

// pathTodo returns the positions in c.views of c's inner builds, in tree
// order, when reusing c can rebuild the paths to them (see pathTo): c's
// subtree is the presented frame's, under the same parent (see canKeepView).
func (b *builder) pathTodo(c *viewBuildCache, parent *node) ([]int, bool) {
	if c.root == nil || (c.radio != nil && (c.radio.dep.used || len(c.radio.errs) != 0)) || !b.canKeepView(c, parent) || (c.hasFlag(viewBuildHasImages) && c.imageEpoch != imageResizes.Load()) {
		return nil, false
	}
	var todo []int
	if len(c.inner) == 1 {
		j := slices.Index(c.views, c.inner[0])
		if j < 0 {
			return nil, false
		}
		todo = []int{j}
	} else {
		inner := make(map[*viewBuildCache]struct{}, len(c.inner))
		for _, d := range c.inner {
			inner[d] = struct{}{}
		}
		todo = make([]int, 0, len(c.inner))
		for j, d := range c.views {
			if _, ok := inner[d]; ok {
				todo = append(todo, j)
			}
		}
		if len(todo) != len(c.inner) {
			// A build listed twice (within c and also elsewhere, see
			// linkOuter), or not among c's views.
			return nil, false
		}
	}
	for _, j := range todo {
		if !b.pathToTopology(c, c.views[j]) {
			return nil, false
		}
	}
	for _, j := range todo {
		if s, ok := c.views[j].component.(*forEachSlot); ok {
			if !b.forEachSourceMatches(s) {
				return nil, false
			}
		}
	}
	if c.hasForEachBelow && len(todo) < len(c.views) {
		k := 0
		for j, d := range c.views {
			if k < len(todo) && todo[k] == j {
				k++
				continue
			}
			if d != nil && d.containsForEach() && !b.cachedForEachSourcesMatch(d) {
				return nil, false
			}
		}
	}
	return todo, true
}

// pathTo reports whether the path from c's root to that of d, an inner build
// of c, can be rebuilt: d is the build of its view, within c alone, and its
// root is the presented frame's, at its recorded index under a parent from
// which the path up to c's root has pathNodes only.
func (b *builder) pathTo(c, d *viewBuildCache) bool {
	if !b.pathToTopology(c, d) {
		return false
	}
	if s, ok := d.component.(*forEachSlot); ok {
		return b.forEachSourceMatches(s)
	}
	return true
}

func (b *builder) pathToTopology(c, d *viewBuildCache) bool {
	if _, ok := d.component.(*forEachSlot); ok {
		return b.forEachPathToTopology(c, d)
	}
	if e := b.w.views[d.view]; e == nil || !d.current(b.w) && (d.component != nil || e.build != nil) {
		return false
	}
	// A Private node would leave c private when d no longer has it.
	if d.outer != c || len(d.more) != 0 || d.hasFlag(viewBuildPrivate) || !d.stale && len(d.inner) == 0 {
		return false
	}
	r := d.root
	if r == nil || r.slot == nil || r.slot.cur != r || r.slot.tree != b.tree {
		return false
	}
	if r == c.root {
		return true // c's output is d's
	}
	if r.up == nil || r.up.cur == nil {
		return false
	}
	p := r.up.cur
	if i := d.input.index; i >= len(p.children) || p.children[i] != r {
		return false
	}
	for x := p; pathNode(x); x = x.up.cur {
		if x == c.root {
			return true
		}
		if x.up == nil || x.up.cur == nil {
			return false
		}
	}
	return false
}

// pathNode reports whether x, a presented node on a path, can be copied with
// another child in the path's place: a Div whose construction after its
// children (buildDiv) is only their layout, which a copy updates. A label
// control marks its text, a presentational Div checks its content, and
// lists, menus, selects, tooltips, layers and memo roots depend on their
// children otherwise.
func pathNode(x *node) bool {
	if x.kind != kindDiv || x.slot == nil || x.sourceDiv == nil || x.sourceDiv.menu != nil || x.list != nil ||
		x.sel != nil || x.memo != nil || x.layer != nil || x.tooltip != "" || x.presentational {
		return false
	}
	// RadioGroup and Segmented collect child structure at build time; Toolbar decides
	// overflow in layout and updates dynamic item handles along incremental paths.
	if isRovingGroup(x) && x.role != RoleToolbar {
		return false
	}
	switch x.role {
	case RoleButton, RoleCheckbox, RoleSwitch, RoleRadio, RoleComboBox, RoleCell, RoleColumnHeader, RoleTab,
		RoleMenuItem, RoleMenuItemCheckbox, RoleMenuItemRadio:
		return false
	}
	return true
}

// rebuildPath reuses c, whose subtree is the presented frame's, building
// again the inner builds at todo in c.views. Like a kept build, c and its
// view count as unreached (see keepView), and the views within it that are
// not rebuilt are neither visited nor marked.
func (b *builder) rebuildPath(c *viewBuildCache, parent *node, todo []int) *node {
	w := b.w
	w.reusedViews++
	w.pathViews++
	n := len(b.viewBuilds)
	if n != 0 {
		// First: a build within c notified from now on must reach the
		// build containing c in this pass, not one c left.
		w.linkOuter(c, b.viewBuilds[n-1])
	}
	c.used = w.passSeq
	if e := b.markViewUsed(c); c.component == nil {
		e.pass = 0
	}
	b.pathBuilt = append(b.pathBuilt, c)
	b.shared = append(b.shared, c) // place may copy the nodes kept
	if c.hasFlag(viewBuildPrivate) {
		b.markPrivate()
	}
	if c.hasFlag(viewBuildHasImages) {
		b.markImages()
		if w.verify != nil && !w.verify.replaying && len(c.images) > 0 {
			b.recordVerifyImageSlots(c.images)
		}
	}
	if c.hasFlag(viewBuildHasSourceImages) {
		b.markSourceImages()
	}
	if c.hasFlag(viewBuildHasVectorIcons) {
		b.markVectorIcons()
	}
	if c.hasFlag(viewBuildHasRadioTargets) {
		b.restoreRadioTargets(c, todo)
	}
	if c.hasFlag(viewBuildHasToolbars) {
		b.collectViewToolbars(c, todo)
	}
	if c.hasFlag(viewBuildHasMountedActions) {
		c.setFlag(viewBuildHasMountedActions, b.restoreMountedActions(c, todo))
	}
	staticThemed := false
	if c.hasFlag(viewBuildHasThemeScopes) {
		staticThemed = b.restoreStaticThemeScopes(c, todo)
		c.setFlag(viewBuildHasThemeScopes, false)
	}
	clear(c.inner)
	c.inner = c.inner[:0]
	b.viewBuilds = append(b.viewBuilds, c)
	b.pushViewSeenAt()
	prevCtx, prevTh := b.ctx, b.th
	prevNoShrink := b.toolbarNoShrink
	b.ctx = c.input.ctx
	b.th = b.effectiveContextTheme(c.input.ctx)
	b.toolbarNoShrink = c.input.toolbarNoShrink()
	top := c.root
	root, ok := b.runPathSteps(c, parent, top, todo)
	b.ctx, b.th = prevCtx, prevTh
	b.toolbarNoShrink = prevNoShrink
	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:n]
	if b.applyViewThemeBoundaries(c) || staticThemed {
		c.setFlag(viewBuildHasThemeScopes, true)
	}
	if c.hasFlag(viewBuildHasThemeScopes) {
		b.markBuildFlag(viewBuildHasThemeScopes)
	}
	if !ok {
		return nil
	}
	if root == nil {
		root = b.pathCopies[top]
	}
	c.root = root
	if w.verifyIncremental && !b.verifyPath(c, todo) {
		return nil
	}
	return root
}

func (b *builder) runPathSteps(c *viewBuildCache, parent, top *node, todo []int) (*node, bool) {
	if c.component == nil {
		prevDeps, prevThemeDeps, prevMut := b.skipDeps, b.skipThemeDeps, b.skipMutableKeyed
		b.skipDeps, b.skipThemeDeps, b.skipMutableKeyed = nil, nil, nil
		defer func() {
			b.skipDeps, b.skipThemeDeps, b.skipMutableKeyed = prevDeps, prevThemeDeps, prevMut
		}()
		return b.pathSteps(c, parent, top, todo)
	}
	if slot, ok := c.component.(*skipSlot); ok && !b.w.verifying() {
		prev := b.beginSkipPathScope(slot)
		defer b.endSkipPathScope(slot, prev, c.input.text.layoutDirection)
		return b.pathSteps(c, parent, top, todo)
	}
	return b.pathSteps(c, parent, top, todo)
}

// pathSteps runs the steps of rebuildPath in tree order. The verification
// mode follows c's tape instead, importing the tapes of the views kept and
// recording those built again in their place, as a reuse in full would.
func (b *builder) pathSteps(c *viewBuildCache, parent, top *node, todo []int) (root *node, ok bool) {
	p := b.w.verify
	if p == nil || p.replaying {
		for _, j := range todo {
			r, ok := b.pathStep(c, j, parent, top)
			if !ok {
				return nil, false
			}
			if r != nil {
				root = r
			}
		}
		return root, true
	}
	k := 0
	for _, event := range *c.verify {
		if !event.nested || k == len(todo) || event.view != todo[k] {
			if event.nested && event.view < len(c.views) {
				b.recordVerifyKeptImages(c.views[event.view])
			}
			p.importEvent(c, event)
			continue
		}
		r, ok := b.pathStep(c, todo[k], parent, top)
		if !ok {
			return nil, false
		}
		if r != nil {
			root = r
		}
		k++
	}
	if k != len(todo) {
		b.errorf("internal: the tape of a view rebuilt by paths lacks a view within it")
		return nil, false
	}
	return root, true
}

func (b *builder) rebuildPathComponentStep(d *viewBuildCache, e *viewEntry, p *node, in viewBuildInput) (*viewBuildCache, *node) {
	component := d.component.(componentElement)
	if slot, ok := component.(*skipSlot); ok && !b.w.verifying() {
		slot.stagedRebuilt = true
		slot.stagedFresh = false
		slot.stagedEl = slot.active
		slot.stagedInput = slot.committedInput
		slot.stagedTwin = nil
		b.w.stageSkipSlot(slot)
		prev := b.beginSkipScope(slot)
		defer b.endSkipScope(slot, prev, in.text.layoutDirection)
	}
	r := e.comps[component]
	el, output, _ := b.componentOutput(component, component.(componentBuilder), e, in.scope, in.text.layoutDirection, true, r.parentOutput, true)
	if b.w.closed {
		return nil, nil
	}
	prevOwner, prevOutput := b.componentOwner, b.componentOutputID
	prevScope := b.enterCached(output)
	b.componentOwner, b.componentOutputID = d.view, output
	nd, root := b.buildViewNew(e, component, output, d, el, in, p)
	b.restoreOutputScope(prevScope)
	b.componentOwner, b.componentOutputID = prevOwner, prevOutput
	return nd, root
}

// pathStep builds again d = c.views[j], an inner build of c whose presented
// root is top, under copies of the nodes on the path. It returns the node
// replacing top when d's root is top.
func (b *builder) pathStep(c *viewBuildCache, j int, parent, top *node) (*node, bool) {
	w := b.w
	d := c.views[j]
	if fe, ok := d.component.(*forEachSlot); ok {
		return b.forEachPathStep(c, fe, d, parent, top)
	}
	oldBoundaries := d.valueBoundaries
	e := w.views[d.view]
	if !d.current(w) && (d.component != nil || e.build != nil) {
		// Built elsewhere in this pass: the view is embedded twice.
		b.collision()
		return nil, false
	}
	old := d.root
	p, i := parent, 0
	var kids []*node
	if old != top {
		if p = b.ensureCopy(old.up.cur, top); p == nil {
			return nil, false
		}
		// The view is built at its index, as when c was built (see slotKey).
		i, kids = d.input.index, p.children
		p.children = kids[:i:i]
	}
	depth, prevChildIndex := b.compDepth, b.childIndex
	b.compDepth = int(d.input.componentDepth)
	b.childIndex = d.input.childIndex
	prevCtx, prevTh := b.ctx, b.th
	prevSkipTheme := b.skipThemeDeps
	prevNoShrink := b.toolbarNoShrink
	prevLogicalParent, prevLogicalIndex, prevRowPrefix := b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix
	switch {
	case d.input.logicalChild() && p != nil:
		b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix = p, d.input.childIndex, ""
	case old != top && !d.input.logicalChild() && b.slotLogicalParent == p:
		b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix = nil, -1, ""
	}
	b.ctx = d.input.ctx
	b.th = b.effectiveContextTheme(d.input.ctx)
	if !themesEqual(d.input.ctx.themeContext(), c.input.ctx.themeContext()) {
		b.skipThemeDeps = nil
	}
	b.toolbarNoShrink = d.input.toolbarNoShrink()
	defer func() {
		b.compDepth = depth
		b.childIndex = prevChildIndex
		b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix = prevLogicalParent, prevLogicalIndex, prevRowPrefix
		b.ctx, b.th = prevCtx, prevTh
		b.skipThemeDeps = prevSkipTheme
		b.toolbarNoShrink = prevNoShrink
	}()
	b.pushBoundary(d.view, d.component)
	defer b.popBoundary()
	in := b.viewInput(p, d.input.scope, d.input.text, d.input.disabled)
	var root *node
	todo, path := []int(nil), false
	if old == top && b.slotLogicalParent == p && b.slotRowPrefix != "" && d.input.parentKey == in.parentKey {
		d.input.index = in.index
	}
	if b.reuse(e, d, in) == reusePath {
		todo, path = b.pathTodo(d, p)
	}
	if path {
		prevScope := b.enterCached(d.output)
		root = b.rebuildPath(d, p, todo)
		b.restoreOutputScope(prevScope)
		if p != nil && p.toolbarOverflow != 0 && d.toolbarWrapper != nil && root != nil {
			d.toolbarItem = b.applyToolbarWrapper(root, d.toolbarWrapper)
		}
	} else {
		var nd *viewBuildCache
		if d.component != nil {
			nd, root = b.rebuildPathComponentStep(d, e, p, in)
			if b.w.closed && nd == nil {
				if old != top {
					p.children = kids
				}
				return nil, false
			}
		} else {
			el := w.renderView(d.view, in.scope, in.text.layoutDirection, b.th)
			if w.closed {
				if old != top {
					p.children = kids
				}
				return nil, false
			}
			prevScope := b.enterCached(e.output)
			nd, root = b.buildViewNew(e, nil, e.output, e.build, el, in, p)
			b.restoreOutputScope(prevScope)
		}
		if d.toolbarWrapper != nil {
			nd.toolbarWrapper = d.toolbarWrapper
			if p != nil && p.toolbarOverflow != 0 && root != nil {
				nd.toolbarItem = b.applyToolbarWrapper(root, d.toolbarWrapper)
			}
		}
		c.views[j] = nd
		if nd.containsForEach() {
			b.markHasForEachAbove(len(b.viewBuilds) - 1)
		}
		if !nd.safe {
			for _, o := range b.viewBuilds {
				o.safe = false
			}
		}
	}
	c.valueBoundaries += c.views[j].valueBoundaries - oldBoundaries
	if old != top {
		p.children = kids
	}
	if root == nil {
		// The view's output is gone: c's subtree changes shape, which a
		// pass without keeping builds (as for a collision).
		b.collision()
		return nil, false
	}
	if root != old && root != b.pathCopies[old] {
		// An element memo may share old itself as the new output.
		if b.pathOut == nil {
			b.pathOut = make(map[*node]struct{})
		}
		b.pathOut[old] = struct{}{}
	}
	if root.nodeBuild != old.nodeBuild {
		b.remapThemeBoundary(root, old.nodeBuild, root.nodeBuild)
	}
	if old == top {
		return root, true
	}
	p.children[i] = root
	if root.lid != old.lid {
		// p's layout is set from its own construction data from now on:
		// the presented node's no longer describes the layout node (see
		// refreshLayout).
		b.detachNodeBuild(p, p.slot.cur.nodeBuild)
		b.refreshLayout(p, true)
	}
	return nil, true
}

// ensureCopy returns the frame's copy of x, a presented node on a path in the
// subtree rooted at top, copying x and the nodes up to top first. A copy has
// the presented children, but for those on paths, which are replaced.
func (b *builder) ensureCopy(x, top *node) *node {
	if cp := b.pathCopies[x]; cp != nil {
		return cp
	}
	w := b.w
	if x.slot.seen == w.passSeq {
		// Another node took x's place in this pass (see keepView).
		b.collision()
		return nil
	}
	cp := new(node)
	*cp = *x
	cp.reborn(w.passSeq)
	cp.hits = nil
	cp.children = slices.Clone(x.children)
	if x != top {
		pp := b.ensureCopy(x.up.cur, top)
		if pp == nil {
			return nil
		}
		// pathTodo visits the paths in tree order. Resume after the last
		// replacement so all paths together inspect each sibling at most once.
		k := b.pathNext[pp]
		for k < len(pp.children) && pp.children[k] != x {
			k++
		}
		if k >= len(pp.children) {
			b.collision()
			return nil
		}
		pp.children[k] = cp
		if k+1 < len(pp.children) {
			if b.pathNext == nil {
				b.pathNext = make(map[*node]int)
			}
			b.pathNext[pp] = k + 1
		}
	}
	if frameMetricsEnabled {
		w.metricCount(metricReused, 1)
	}
	b.bind(cp, false)
	// The copy replaces x, which the frame does not inherit (inheritIndex).
	if cp.id != "" {
		if _, dup := b.ids[cp.id]; dup {
			b.collision()
			return nil
		}
		b.ids[cp.id] = cp
	}
	if r := cp.ref; r != nil {
		if b.f.refs[r] != nil {
			b.collision()
			return nil
		}
		if b.f.refs == nil {
			b.f.refs = map[*Ref]*node{}
		}
		b.f.refs[r] = cp
	}
	if b.pathCopies == nil {
		b.pathCopies = make(map[*node]*node)
	}
	b.pathCopies[x] = cp
	return cp
}

// verifyPath checks, in the verification mode, that a build rebuilt by paths
// has the presented nodes, as keeping it would (see verifyKept), but for the
// copies on the paths, bound and laid out, and the outputs built again.
func (b *builder) verifyPath(c *viewBuildCache, todo []int) bool {
	// The outputs built again are checked by their builds: a view built
	// whole, or a nested path rebuild. An element memo may share presented
	// nodes in them.
	built := make(map[*node]bool, len(todo))
	for j, d := range c.views {
		if len(todo) != 0 && todo[0] == j {
			todo = todo[1:]
			if fe, ok := d.component.(*forEachSlot); ok {
				for _, rn := range fe.stagedBuiltNodes {
					built[rn] = true
				}
				continue
			}
			built[d.root] = true
		} else if !b.canShareView(d) {
			b.collision() // as verifyKept finds it
			return false
		}
	}
	pass := b.w.passSeq
	var walk func(n, parent *node) bool
	walk = func(n, parent *node) bool {
		if built[n] {
			return true
		}
		if n.born != pass {
			return b.verifyKeptNode(c, n, parent, nil)
		}
		s := n.slot
		if s == nil || b.pathCopies[s.cur] != n {
			b.errorf("internal: node %s of this pass outside the outputs built again", describeNode(n))
			return false
		}
		if s.seen != pass || s.alt != n || s.tree != b.tree || s.lid != n.lid || s.build != n.nodeBuild {
			b.errorf("internal: path copy %s is not its slot's laid out version", describeNode(n))
			return false
		}
		if n.private && !c.hasFlag(viewBuildPrivate) {
			b.errorf("internal: path copy %s is Private, its view build is not", describeNode(n))
			return false
		}
		for _, k := range n.children {
			if !walk(k, n) {
				return false
			}
		}
		return true
	}
	return walk(c.root, nil)
}
