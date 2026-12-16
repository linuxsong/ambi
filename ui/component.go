package ui

import (
	"fmt"
	"reflect"
)

// ComponentBase turns a struct into a reusable component, an element that
// any package can define. Embed it and give the struct a Build method with
// a pointer receiver; a pointer to the struct is then an Element:
//
//	type Card struct {
//		ui.ComponentBase
//		Title string
//	}
//
//	func (c *Card) Build(cx *ui.Cx) ui.Element {
//		return ui.Div().Column().Child(ui.Text(c.Title).Bold())
//	}
//
//	ui.Div().Child(&Card{Title: "Latency"})
//
// When the frame is built, Build is called with a context of the view the
// component appears in, and the element it returns is built in the
// component's place. The component adds no node and no ID segment of its
// own: IDs in its result are scoped like siblings of the component, and
// cx.ID inside Build resolves relative to the component's position. Event
// handlers in the result belong to that view, like the view's own elements.
//
// Build output is part of the view's output: Build runs when the view
// renders (and again if the component moves to another ID scope); while the
// view is not re-rendered its last Build result is reused until a Value
// read by Build changes. Components
// inside List rows, which are built every frame, are built every frame too.
// Like Render, Build must not block, should not call cx.Notify, and must be
// idempotent: the same component and state give equal results, and a second
// call changes nothing.
//
// Build may return another component or elements containing components;
// nesting deeper than 64 components is a frame error (recursive Build), as
// is a type that embeds ComponentBase but has no Build method. Errors keep
// the previous frame on screen.
//
// A component that keeps state between frames uses KeyedState. To redraw
// on its own events (hover, drag) without re-rendering the view it
// appears in, a component can keep a child view in KeyedState, update its
// fields and cx.NotifyView it in Build, and return Embed of it: the child
// view renders in the same frame, and its own handlers invalidate only the
// child view.
type ComponentBase struct{}

func (*ComponentBase) isElement() {}
func (*ComponentBase) component() {}

// componentElement is an element that embeds ComponentBase.
type componentElement interface {
	Element
	component()
}

// componentBuilder is a component with its Build method.
type componentBuilder interface {
	Build(cx *Cx) Element
}

// Distinct occurrences of a shared component pointer may need different
// callback outputs and subscriptions. An alias names its position, so a
// change in that position's inherited direction still rebuilds the same
// component. Allocate aliases only on a collision.
type componentSite struct {
	owner View
	componentElement
	scope     string
	parent    layoutKey
	index     int
	rowPrefix string
}

func (s *componentSite) Build(cx *Cx) Element { return s.componentElement.(componentBuilder).Build(cx) }

func (b *builder) componentIdentity(e *viewEntry, c componentElement, parent *node, scope string, direction LayoutDirection) componentElement {
	r, found := e.comps[c]
	if !found && len(b.w.componentSites) == 0 {
		return c
	}
	changedDirection := found && r.readDirection != LayoutDirectionAutomatic && r.direction != direction
	changedTheme := found && r.readTheme && !themesEqual(r.theme, b.th)
	otherScope := found && r.scope != scope
	if otherScope || changedDirection || changedTheme || len(b.w.componentSites) != 0 {
		site := componentSite{owner: e.view, componentElement: c, scope: scope}
		if parent != nil {
			if b.slotLogicalParent == parent && b.slotRowPrefix != "" {
				site.parent, site.index, site.rowPrefix = b.slotOf(parent).key, -1, b.slotRowPrefix
			} else {
				site.parent, site.index = b.slotOf(parent).key, len(parent.children)
			}
		}
		if alias := b.w.componentSites[site]; alias != nil {
			c, r = alias, e.comps[alias]
		}
		// Re-check for a fresh alias creation if no existing alias matched.
		if _, isAlias := c.(*componentSite); !isAlias {
			// The original occurrence may already have been visited this pass
			// or be a boundary kept at a different position without a visit.
			var otherPosition bool
			if site.rowPrefix != "" {
				otherPosition = r.seenPass == b.w.passSeq ||
					r.build != nil && (r.build.input.parentKey != site.parent || r.build.input.scope != site.scope || r.build.input.childIndex != b.childIndex)
			} else {
				otherPosition = r.seenPass == b.w.passSeq ||
					r.build != nil && (r.build.input.parentKey != site.parent || r.build.input.index != site.index)
			}
			if otherScope || (changedDirection || changedTheme) && otherPosition {
				if b.w.componentSites == nil {
					b.w.componentSites = make(map[componentSite]*componentSite)
				}
				alias := new(componentSite)
				*alias = site
				b.w.componentSites[site] = alias
				return alias
			}
		}
	}
	if r.seenPass == b.w.passSeq && !b.w.verifying() {
		// The same callback context twice shares its Build output (D076),
		// but cannot use a single path to replace both sets of nodes.
		b.noViewReuse()
	}
	return c
}

// maxComponentDepth bounds component nesting while building a frame.
const maxComponentDepth = 64

// builtComponent is a cached Build result: valid until the owning view
// renders again, a containing component produces new properties, inherited
// direction or scope changes, or a Value read by Build is written.
type builtComponent struct {
	componentMetrics
	build         *viewBuildCache
	parentOutput  uint64 // output that supplied this component's properties
	output        uint64 // identifies its own Build output to nested components
	dirty         bool   // a Value read by Build has changed
	readTheme     bool   // true when Build read Cx.Theme
	overwritten   bool   // overwrote or replaced a previously committed output
	committed     bool   // cached output was committed as part of a presented frame
	tracked       bool   // candidate tracked for release or boundary inspection
	el            Element
	scope         string
	readDirection LayoutDirection
	direction     LayoutDirection // inherited direction Build ran with
	theme         *Theme          // inherited theme Build ran with
	seenPass      uint64          // last build pass to reach this component
	seen          uint64          // generation of the last frame that used it
}

// buildComponent builds the element returned by a component's Build.
func (b *builder) buildComponent(c componentElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	return b.buildComponentWithCache(c, nil, parent, owner, scope, ts, disabled)
}

func (b *builder) buildComponentWithCache(c componentElement, prevRowCache *viewBuildCache, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	if b.compDepth >= maxComponentDepth {
		b.errorf("component %T %s is nested more than %d components deep (recursive Build?)", c, atScope(scope), maxComponentDepth)
		return nil
	}
	bc, ok := c.(componentBuilder)
	if !ok {
		b.errorf("component %T %s has no Build(cx *ui.Cx) ui.Element method", c, atScope(scope))
		return nil
	}
	// Cache by element identity: a view that is not re-rendered returns
	// the same component pointers.
	e := b.w.views[owner]
	cache := e != nil && reflect.TypeOf(c).Kind() == reflect.Pointer
	if !cache {
		b.f.colorUnsafe = true
		if frameMetricsEnabled {
			b.f.metricHazard(fallbackUnsupported)
		}
		// Non-pointer component values have no D076 Build cache. Keep their
		// existing per-build callback semantics, even inside a retained view.
		b.noViewReuse()
		prevDyn := b.setDynamicLower(true)
		defer b.setDynamicLower(prevDyn)
	}
	w := b.w
	_, isSkip := c.(*skipSlot)
	_, isForEachRow := c.(*forEachRowComp)
	if cache && !isSkip && !isForEachRow {
		c = b.componentIdentity(e, c, parent, scope, ts.layoutDirection)
	}
	parentOutput := b.parentOutput(owner, e)
	el, output, boundary := b.componentOutput(c, bc, e, scope, ts.layoutDirection, cache, parentOutput, false)
	if w.closed {
		return nil
	}
	if cache {
		b.pushBoundary(owner, c)
		defer b.popBoundary()
	}
	prevOwner, prevOutput := b.componentOwner, b.componentOutputID
	var prevScope outputScope
	if cache {
		prevScope = b.enterCached(output)
		b.componentOwner, b.componentOutputID = owner, output
	} else {
		prevScope = b.enterLocal(0, "comp", scope)
		b.componentOwner, b.componentOutputID = nil, 0
	}
	defer func() {
		b.restoreOutputScope(prevScope)
		b.componentOwner, b.componentOutputID = prevOwner, prevOutput
	}()
	b.compDepth++
	defer func() { b.compDepth-- }()
	if !cache || b.tree != w.tree || w.verifying() || (!isSkip && !isForEachRow && !w.componentReadsValue(owner, c)) {
		return b.build(el, parent, owner, scope, ts, disabled)
	}
	in := b.viewInput(parent, scope, ts, disabled)
	start := w.verifyStart()
	var root *node
	var reused bool
	if isForEachRow && prevRowCache != nil && boundary == prevRowCache && boundary.component == c && in.parentKey == boundary.input.parentKey {
		boundary.input.index = in.index
	}
	switch b.reuse(e, boundary, in) {
	case reuseWhole:
		root, reused = b.reuseView(boundary, parent)
	case reusePath:
		if todo, ok := b.pathTodo(boundary, parent); ok {
			root, reused = b.rebuildPath(boundary, parent, todo), true
		}
	}
	if !reused {
		boundary, root = b.buildViewNew(e, c, output, boundary, el, in, parent)
	}
	if n := len(b.viewBuilds); n != 0 {
		o := b.viewBuilds[n-1]
		w.verifyNested(start, len(o.views))
		w.linkOuter(boundary, o)
	}
	b.recordView(boundary)
	return root
}

// componentOutput resolves the cached application callback independently of
// the node build. Element-state writes may rebuild nodes using the same
// output; Value writes and new properties must call Build again.
func (b *builder) componentOutput(c componentElement, bc componentBuilder, e *viewEntry, scope string, direction LayoutDirection, cache bool, parentOutput uint64, path bool) (Element, uint64, *viewBuildCache) {
	w := b.w
	if w.closed {
		return nil, 0, nil
	}
	if w.verifyValueReaders != nil && cache {
		w.checkValueVersions(valueReaderKey{e.view, c, valueBuild})
	}
	var r builtComponent
	var found bool
	var isDynamic bool
	if cache {
		_, isSkip := c.(*skipSlot)
		_, isForEachRow := c.(*forEachRowComp)
		ordinaryComponent := !isSkip && !isForEachRow
		r, found = e.comps[c]
		w.componentCacheVisits++
		isDynamic = b.trackDynamicComponent(e, c)
		if isDynamic && ordinaryComponent && found && !r.tracked {
			r.tracked = true
			e.comps[c] = r
		}
		if r.dirty && !w.verifying() {
			if path {
				w.componentPaths++
			} else {
				w.componentFallbacks++
			}
		}
		refreshRow := !path && ordinaryComponent && b.freshListRow() && r.seenPass != w.passSeq
		if found && !r.dirty && !refreshRow && r.parentOutput == parentOutput && r.scope == scope &&
			(r.readDirection == LayoutDirectionAutomatic || r.readDirection == direction) &&
			(!r.readTheme || themesEqual(r.theme, b.th)) {
			if r.readTheme && b.skipThemeDeps != nil {
				*b.skipThemeDeps |= skipDepTheme
			}
			r.seen, r.seenPass = w.gen, w.passSeq
			e.comps[c] = r
			if ordinaryComponent && !w.verifying() {
				var curBuild *viewBuildCache
				if n := len(b.viewBuilds); n != 0 {
					curBuild = b.viewBuilds[n-1]
				}
				switch {
				case !r.committed || r.overwritten:
					if r.overwritten {
						w.recordCompOverwritten(e, c, compTxEntry{outer: curBuild, output: r.output})
					} else {
						w.recordCompPending(e, c, compTxEntry{outer: curBuild, output: r.output})
					}
				case r.tracked && r.build == nil:
					w.recordCompTrackedOuter(e, c, compTxEntry{outer: curBuild, output: r.output})
				}
			}
			return r.el, r.output, r.build
		}
		if w.verifying() && w.verify.repaint && found && (r.dirty || r.scope != scope ||
			(r.readDirection != LayoutDirectionAutomatic && r.readDirection != direction) ||
			(r.readTheme && !themesEqual(r.theme, b.th))) {
			panic(fmt.Sprintf("incremental verification: repaint skipped invalidated component %q", scope))
		}
	}
	var run metricsRun
	if frameMetricsEnabled {
		run = w.metricBuildStart(e, c, scope, direction, b.th, cache)
	}
	var readDirection LayoutDirection
	var readTheme bool
	eventKey := "UncachedComponent:" + scope
	if cache {
		eventKey = "Component:" + scope
	}
	el := verifyValue(w, eventKey, func() Element {
		cx := &Cx{w: w, view: e.view, scope: scope, scoped: true, trackDeps: true, direction: direction, th: b.th}
		b.beginComponentValues(cx, c, cache)
		done := true
		if cache && !w.verifying() {
			ownerKey := keyedOwner{e.view, c}
			prevKeys := w.keyedUses[ownerKey]
			w.forgetKeyedUses(e.view, c)
			done = false
			defer func() {
				if done || w.closed {
					return
				}
				w.forgetKeyedUses(e.view, c)
				if prevKeys != nil {
					var restored map[keyedKey]struct{}
					for k := range prevKeys {
						if entry := w.keyed[k]; entry != nil {
							if restored == nil {
								restored = make(map[keyedKey]struct{}, len(prevKeys))
							}
							restored[k] = struct{}{}
							entry.uses++
						}
					}
					if len(restored) != 0 {
						if w.keyedUses == nil {
							w.keyedUses = make(map[keyedOwner]map[keyedKey]struct{})
						}
						w.keyedUses[ownerKey] = restored
					}
				}
			}()
		}
		el := bc.Build(cx)
		done = true
		if cx.readDirection {
			readDirection = direction
		}
		readTheme = cx.readTheme
		return el
	})
	if frameMetricsEnabled {
		run = run.stop()
	}
	if w.closed {
		return nil, 0, nil
	}
	if el != nil && isNilElement(el) {
		el = nil
	}
	wasted := false
	if cache {
		if e.comps == nil {
			e.comps = map[Element]builtComponent{}
		}
		if !w.verifying() {
			if r.output != 0 {
				w.retireComponentChildren(e, r.output)
			}
			if b.componentOwner == e.view && (!found || r.parentOutput != parentOutput) {
				w.rememberComponentChild(e, parentOutput, c)
			}
			_, alias := c.(*componentSite)
			_, isForEachRow := c.(*forEachRowComp)
			if _, isSkip := c.(*skipSlot); isSkip || isForEachRow || alias || b.tree != w.tree || w.componentReadsValue(e.view, c) || len(w.keyedUses[keyedOwner{e.view, c}]) != 0 {
				w.manageComponent(e, c)
			}
		}
		if b.tree != w.tree && !w.verifying() {
			if w.layerComponents == nil {
				w.layerComponents = make(map[componentUse]struct{})
			}
			w.layerComponents[componentUse{e, c}] = struct{}{}
		}
		ordinary := !isSpecialCompSlot(c)
		wasHistorical := !w.verifying() && ordinary &&
			((found && (r.committed || r.overwritten)) || w.isCompCleared(e, c))
		w.staleView(r.build)
		w.outputs++
		tracked := !w.verifying() && ordinary && (w.isManagedComponent(e, c) || isDynamic)
		r = builtComponent{el: el, scope: scope, readDirection: readDirection, direction: direction,
			readTheme: readTheme, theme: b.th, overwritten: wasHistorical, tracked: tracked,
			build: r.build, parentOutput: parentOutput, output: w.outputs, seen: w.gen, seenPass: w.passSeq}
		e.comps[c] = r
		if ordinary && !w.verifying() {
			var curBuild *viewBuildCache
			if n := len(b.viewBuilds); n != 0 {
				curBuild = b.viewBuilds[n-1]
			}
			entry := compTxEntry{outer: curBuild, output: r.output}
			if wasHistorical {
				w.recordCompOverwritten(e, c, entry)
			} else {
				w.recordCompPending(e, c, entry)
			}
		}
		if slot, isSkip := c.(*skipSlot); isSkip && (w.twins || w.verifyIncremental) {
			var failed string
			slot.stagedTwin, failed = w.rerunBuild(e, c, r)
			if w.twins {
				wasted = w.recordComponentTwin(e, c, r, slot.stagedTwin, failed)
			}
		} else if w.twins {
			wasted = w.twinComponent(e, c, r)
		}
	}
	if frameMetricsEnabled {
		w.metricBuildEnd(e.view, c, scope, run, wasted)
	}
	return el, r.output, r.build
}

func (w *windowRuntime) dirtyComponentValue(owner View, component Element, id string) {
	w.dirtyComponentSource(owner, component, id, causeValueSet)
}

func (w *windowRuntime) markComponentDirty(owner View, component Element, id string, cause renderCause, recordInterPass bool) {
	if e := w.views[owner]; e != nil {
		if r, ok := e.comps[component]; ok {
			r.dirty = true
			if frameMetricsEnabled {
				r.metricValueSet(id, cause)
			}
			e.comps[component] = r
			w.staleView(r.build)
		}
		if recordInterPass && w.interPass != nil {
			w.interPass.noteDirtyComponent(e, component)
		}
	}
}

func (w *windowRuntime) dirtyComponentSource(owner View, component Element, id string, cause renderCause) {
	w.markComponentDirty(owner, component, id, cause, true)
}

// A first Value read can finish allocating its boundary before a later
// element or paint callback fails the frame. Only a committed read promotes
// the component: discard the attempted build while keeping the dirty output.
func (w *windowRuntime) abandonComponentPromotion(v View, c Element) {
	e := w.views[v]
	if e == nil {
		return
	}
	if r, ok := e.comps[c]; ok && r.build != nil {
		w.replaceBuild(r.build)
		r.build = nil
		e.comps[c] = r
	}
	_, isSkip := c.(*skipSlot)
	_, isForEach := c.(*forEachSlot)
	_, isForEachRow := c.(*forEachRowComp)
	_, alias := c.(*componentSite)
	_, layer := w.layerComponents[componentUse{e, c}]
	if !isSkip && !isForEach && !isForEachRow && !alias && !layer && len(w.keyedUses[keyedOwner{v, c}]) == 0 {
		w.unmanageComponent(e, c)
	}
}

func atScope(scope string) string {
	if scope == "" {
		return "at the root"
	}
	return "under \"" + scope + "\""
}

// keyedKey identifies a KeyedState: owning view, full ID and type.
type keyedKey struct {
	view View
	id   string
	typ  reflect.Type
}

type keyedEntry struct {
	val  any // *T
	uses int // distinct callbacks whose current output uses this key
}

// KeyedState returns state kept across frames for the current view, the
// full ID cx.ID(id) and the type T. The first call returns a pointer to a
// zero T; later calls return the same pointer while the state lives. Each
// view, full ID and type has its own state, so a reusable component can use
// its element ID and a private type. Use it in Render or in a component's
// Build (see ComponentBase) for state that elements cannot hold, such as a
// component's own child view.
//
// Lifetime: when the view renders again, the states it did not ask for
// during that render (including the Build calls of the components it
// shows) are dropped. Reusing a component keeps its states; rebuilding it
// replaces its own uses at commit. States are released when the view leaves the
// window or the window closes. Call it on the UI thread only.
func KeyedState[T any](cx *Cx, id string) *T {
	w := cx.w
	w.verifyMutation()
	k := keyedKey{view: cx.view, id: cx.ID(id), typ: reflect.TypeFor[T]()}
	s := w.keyed[k]
	if w.closed || w.rechecking {
		if s != nil {
			return s.val.(*T)
		}
		return new(T)
	}
	if s == nil {
		if w.keyed == nil {
			w.keyed = make(map[keyedKey]*keyedEntry)
		}
		s = &keyedEntry{val: new(T)}
		w.keyed[k] = s
	}
	owner := keyedOwner{cx.view, cx.valueComponent}
	if !w.closed && !w.rechecking && w.activeBuilder != nil && w.activeBuilder.skipMutableKeyed != nil &&
		!isObservableKeyedStateType(reflect.TypeFor[T]()) {
		*w.activeBuilder.skipMutableKeyed = true
	}
	if w.keyedUses == nil {
		w.keyedUses = make(map[keyedOwner]map[keyedKey]struct{})
	}
	keys := w.keyedUses[owner]
	if keys == nil {
		keys = make(map[keyedKey]struct{})
		w.keyedUses[owner] = keys
	}
	if _, exists := keys[k]; !exists {
		keys[k] = struct{}{}
		s.uses++
	}
	return s.val.(*T)
}

type keyedOwner struct {
	view      View
	component Element
}

// A rerun replaces only its own uses. A key shared by several callbacks
// survives until the last one gives it up and a frame commits.
func (w *windowRuntime) forgetKeyedUses(v View, c Element) {
	if len(w.keyedUses) == 0 {
		return
	}
	o := keyedOwner{v, c}
	for k := range w.keyedUses[o] {
		s := w.keyed[k]
		s.uses--
		if s.uses == 0 {
			w.retiredKeys = append(w.retiredKeys, k)
		}
	}
	delete(w.keyedUses, o)
}

type componentUse struct {
	owner     *viewEntry
	component Element
}

// Most components live exactly as long as the immutable Render output
// containing them. An owner render discards those cache entries together.
// Keep the sparse entries with subscriptions, keyed state or another scope
// until commit can decide whether their previous uses have left the window.
func (w *windowRuntime) resetComponentOutput(e *viewEntry) {
	if w.verifying() || w.closed {
		return
	}
	old := e.comps
	e.comps = nil
	delete(w.componentChildren, e)
	managed := w.managedComponents[e]
	for c := range managed {
		if e.comps == nil {
			e.comps = make(map[Element]builtComponent)
		}
		e.comps[c] = old[c]
		w.newComponents = append(w.newComponents, componentUse{e, c})
	}
	if e.committed && len(old) != 0 {
		for c, or := range old {
			if managed[c] || isSpecialCompSlot(c) || or.output == 0 {
				continue
			}
			if or.committed || or.overwritten {
				w.recordCompCleared(e, c)
			}
		}
	}
}

func (w *windowRuntime) isManagedComponent(e *viewEntry, c Element) bool {
	return w.managedComponents[e][c]
}

func (w *windowRuntime) manageComponent(e *viewEntry, c Element) {
	if w.managedComponents == nil {
		w.managedComponents = make(map[*viewEntry]map[Element]bool)
	}
	entries := w.managedComponents[e]
	if entries == nil {
		entries = make(map[Element]bool)
		w.managedComponents[e] = entries
	}
	if !entries[c] {
		entries[c] = true
		w.newComponents = append(w.newComponents, componentUse{e, c})
	}
	if !isSpecialCompSlot(c) {
		if r, ok := e.comps[c]; ok && !r.tracked {
			r.tracked = true
			e.comps[c] = r
		}
	}
}

// Children returned by Build live with that particular output, even when
// they have no Value reader and no build boundary of their own.
type componentChildren struct {
	owner    *viewEntry
	output   uint64
	children map[Element]struct{}
}

func (w *windowRuntime) rememberComponentChild(e *viewEntry, output uint64, child Element) {
	if w.componentChildren == nil {
		w.componentChildren = make(map[*viewEntry]map[uint64]map[Element]struct{})
	}
	groups := w.componentChildren[e]
	if groups == nil {
		groups = make(map[uint64]map[Element]struct{})
		w.componentChildren[e] = groups
	}
	children := groups[output]
	if children == nil {
		children = make(map[Element]struct{})
		groups[output] = children
	}
	children[child] = struct{}{}
}

func (w *windowRuntime) retireComponentChildren(e *viewEntry, output uint64) {
	if group := w.componentChildren[e][output]; len(group) != 0 {
		w.retiredChildren = append(w.retiredChildren, componentChildren{e, output, group})
		delete(w.componentChildren[e], output)
	}
}

func (w *windowRuntime) forgetComponentChild(e *viewEntry, output uint64, child Element) {
	if e == nil || output == 0 || child == nil {
		return
	}
	if groups := w.componentChildren[e]; groups != nil {
		if siblings := groups[output]; siblings != nil {
			delete(siblings, child)
			if len(siblings) == 0 {
				delete(groups, output)
			}
		}
	}
}

type retiredChildGroupKey struct {
	owner  *viewEntry
	output uint64
}

func (w *windowRuntime) undoRetiredComponentGroups(targets map[retiredChildGroupKey]struct{}) {
	if len(targets) == 0 || len(w.retiredChildren) == 0 {
		return
	}
	kept := w.retiredChildren[:0]
	for _, g := range w.retiredChildren {
		if _, ok := targets[retiredChildGroupKey{g.owner, g.output}]; ok {
			for child := range g.children {
				w.rememberComponentChild(g.owner, g.output, child)
			}
			continue
		}
		kept = append(kept, g)
	}
	clear(w.retiredChildren[len(kept):])
	w.retiredChildren = kept
}

func (w *windowRuntime) liveRestoreOutputs(e *viewEntry, cache *map[*viewEntry]map[uint64]bool) map[uint64]bool {
	if *cache != nil {
		if live := (*cache)[e]; live != nil {
			return live
		}
	} else {
		*cache = make(map[*viewEntry]map[uint64]bool, 4)
	}
	live := make(map[uint64]bool, len(e.comps)+1)
	if e.output != 0 {
		live[e.output] = true
	}
	for _, r := range e.comps {
		if r.output != 0 {
			live[r.output] = true
		}
	}
	for _, s := range w.stagedSkips {
		if s.slotKey.owner == e && s.committedComp.output != 0 {
			live[s.committedComp.output] = true
		}
	}
	for _, s := range w.stagedForEaches {
		if s.slotKey.owner != e {
			continue
		}
		if s.hasSavedBuilt && s.savedBuilt.output != 0 {
			live[s.savedBuilt.output] = true
		} else if s.committedBuilt.output != 0 {
			live[s.committedBuilt.output] = true
		}
		for _, row := range s.committedRows {
			if row.committedBuilt.output != 0 {
				live[row.committedBuilt.output] = true
			}
		}
	}
	(*cache)[e] = live
	return live
}

func (w *windowRuntime) shouldRememberRestoredParent(e *viewEntry, prevParentOutput uint64, undo map[retiredChildGroupKey]struct{}, liveCache *map[*viewEntry]map[uint64]bool) bool {
	if prevParentOutput == 0 {
		return false
	}
	if prevParentOutput == e.output {
		return true
	}
	if _, ok := undo[retiredChildGroupKey{e, prevParentOutput}]; ok {
		return true
	}
	return w.liveRestoreOutputs(e, liveCache)[prevParentOutput]
}

func (w *windowRuntime) restoreComponentOwnership(e *viewEntry, child Element, prevParentOutput, targetOutput uint64, undo map[retiredChildGroupKey]struct{}, liveCache *map[*viewEntry]map[uint64]bool) {
	if cur, ok := e.comps[child]; ok {
		if cur.parentOutput != prevParentOutput {
			w.forgetComponentChild(e, cur.parentOutput, child)
			if w.shouldRememberRestoredParent(e, prevParentOutput, undo, liveCache) {
				w.rememberComponentChild(e, prevParentOutput, child)
			}
		}
		if cur.output != 0 && cur.output != targetOutput {
			w.retireComponentChildren(e, cur.output)
		}
	}
	if targetOutput != 0 {
		if undo != nil {
			undo[retiredChildGroupKey{e, targetOutput}] = struct{}{}
		} else {
			w.undoRetiredComponentGroups(map[retiredChildGroupKey]struct{}{{e, targetOutput}: {}})
		}
	}
}

// Dynamic subtrees such as List rows can change even when the application's
// containing Render/Build output is unchanged. The builder has already
// excluded these from node reuse. Only revisiting that build needs to check
// the cached row callbacks that previously occurred there.
func (b *builder) trackDynamicComponent(e *viewEntry, c Element) bool {
	n := len(b.viewBuilds)
	if n == 0 || b.w.verifying() {
		return false
	}
	outer := b.viewBuilds[n-1]
	if outer.safe {
		return false
	}
	if b.w.dynamicComponents == nil {
		b.w.dynamicComponents = make(map[*viewBuildCache]map[componentUse]struct{})
	}
	group := b.w.dynamicComponents[outer]
	if group == nil {
		group = make(map[componentUse]struct{})
		b.w.dynamicComponents[outer] = group
		b.w.newDynamicBuilds = append(b.w.newDynamicBuilds, outer)
	}
	group[componentUse{e, c}] = struct{}{}
	return true
}

// Commit visits dynamic outputs and removed boundaries, without marking or
// sweeping ordinary components still held by an unchanged callback output.
func (w *windowRuntime) commitComponents(gen uint64) {
	l := &w.live
	judge := func(old *viewBuildCache) {
		if frameMetricsEnabled && old.component == nil {
			w.metricCount(metricCommitComponentViews, 1)
		}
		if old.component == nil {
			e := w.views[old.view]
			if e == nil || old.output != e.output {
				delete(w.dynamicComponents, old) // ordinary entries left with that Render
				return
			}
		}
		for use := range w.dynamicComponents[old] {
			w.considerComponent(use, gen)
		}
		delete(w.dynamicComponents, old)
		if len(w.managedComponents) != 0 {
			for _, d := range old.views {
				if d.component != nil {
					w.considerComponent(componentUse{w.views[d.view], d.component}, gen)
				}
			}
		}
	}
	if l.overflow || l.gen != gen {
		for old := range w.dynamicComponents {
			if !old.current(w) {
				judge(old)
			}
		}
		for e, group := range w.managedComponents {
			for c := range group {
				w.considerComponent(componentUse{e, c}, gen)
			}
		}
	} else {
		for _, old := range l.replaced {
			judge(old)
		}
	}
	for _, old := range w.newDynamicBuilds {
		if !old.current(w) {
			judge(old)
		}
	}
	for _, use := range w.newComponents {
		w.considerComponent(use, gen)
	}
	for use := range w.layerComponents {
		w.considerComponent(use, gen)
	}
	w.evictExitedOverwrittenStaticComps()
	for len(w.retiredChildren) != 0 {
		i := len(w.retiredChildren) - 1
		g := w.retiredChildren[i]
		w.retiredChildren[i] = componentChildren{}
		w.retiredChildren = w.retiredChildren[:i]
		for c := range g.children {
			w.componentLifeVisits++
			if r, ok := g.owner.comps[c]; ok && r.parentOutput == g.output {
				w.releaseComponent(componentUse{g.owner, c}, r)
			}
		}
	}
	clear(w.newDynamicBuilds)
	w.newDynamicBuilds = w.newDynamicBuilds[:0]
	clear(w.newComponents)
	w.newComponents = w.newComponents[:0]
}

func (w *windowRuntime) evictExitedOverwrittenStaticComps() {
	tx := w.compTx
	if tx == nil || len(tx.overwritten) == 0 {
		return
	}
	pass := w.passSeq
	for use, entry := range tx.overwritten {
		e, c := use.owner, use.component
		if e == nil || !e.committed || w.views[e.view] != e {
			continue
		}
		r, ok := e.comps[c]
		if !ok || r.output != entry.output {
			continue
		}
		if w.compTxReachedFinal(r, entry, pass) || w.isManagedComponent(e, c) {
			continue
		}
		delete(e.comps, c)
		w.forgetComponentChild(e, r.parentOutput, c)
		w.retireComponentChildren(e, r.output)
	}
}

func (w *windowRuntime) considerComponent(use componentUse, gen uint64) {
	w.componentLifeVisits++
	if frameMetricsEnabled {
		w.metricCount(metricCommitComponents, 1)
	}
	if use.owner == nil {
		return
	}
	r, ok := use.owner.comps[use.component]
	if !ok {
		return
	}
	if r.seenPass == w.passSeq || w.held(r.build, gen) || (r.build == nil && w.compTxKeptInFinalPass(use, r.output)) {
		return
	}
	w.releaseComponent(use, r)
	if c := r.build; c != nil {
		w.considerWithin(c, gen)
	}
}

func (w *windowRuntime) unmanageComponent(e *viewEntry, c Element) {
	group := w.managedComponents[e]
	delete(group, c)
	if len(group) == 0 {
		delete(w.managedComponents, e)
	}
}

func (w *windowRuntime) releaseComponent(use componentUse, r builtComponent) {
	delete(use.owner.comps, use.component)
	if groups := w.componentChildren[use.owner]; groups != nil {
		if siblings := groups[r.parentOutput]; siblings != nil {
			delete(siblings, use.component)
			if len(siblings) == 0 {
				delete(groups, r.parentOutput)
			}
		}
	}
	delete(w.dynamicComponents, r.build)
	w.unmanageComponent(use.owner, use.component)
	w.retireComponentChildren(use.owner, r.output)
	switch s := use.component.(type) {
	case *componentSite:
		delete(w.componentSites, *s)
	case *skipSlot:
		delete(w.skipSlots, s.slotKey)
	case *forEachSlot:
		delete(w.forEaches, s.slotKey)
	}
	delete(w.layerComponents, use)
	w.forgetKeyedUses(use.owner.view, use.component)
	w.dropComponentValues(use.owner.view, use.component)
	if r.build != nil {
		w.staleView(r.build)
		w.live.released = append(w.live.released, r.build)
	}
}
