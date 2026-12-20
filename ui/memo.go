package ui

import (
	"cmp"
	"reflect"
	"strconv"
)

// Memo caches the subtree built by build across parent re-renders while key
// equals the previously committed key and all observable state and
// environment inputs read during build remain unchanged.
//
// Passing a nil build function, an uncomparable runtime key (such as a slice
// inside an interface value) or a non-reflexive key (such as NaN) panics so
// the frame fails safely and keeps the previous frame.
func Memo[K comparable](key K, build func(cx *Cx) Element) Element {
	if build == nil {
		panic("ui: Memo build function is nil")
	}
	return &memoEl[K]{key: key, build: build, check: keyCheckOf[K]()}
}

type memoEl[K comparable] struct {
	key   K
	build func(cx *Cx) Element
	check keyCheckKind
}

func (*memoEl[K]) isElement() {}

func (m *memoEl[K]) validateSkipKey() {
	if err := validateSelectorKey(m.key, m.check); err != nil {
		switch err {
		case errKeyNotComparable:
			panic("ui: Memo key must be comparable at runtime")
		case errKeyNotReflexive:
			panic("ui: Memo key must equal itself")
		default:
			panic(err.Error())
		}
	}
}

func (*memoEl[K]) skipType() reflect.Type { return reflect.TypeFor[*memoEl[K]]() }

type skipKeyBox[K comparable] struct {
	key K
}

func (m *memoEl[K]) sameSkipInput(prev any) bool {
	b, ok := prev.(skipKeyBox[K])
	return ok && m.key == b.key
}

func (m *memoEl[K]) snapshotSkipInput() any { return skipKeyBox[K]{key: m.key} }

func (m *memoEl[K]) buildSkip(cx *Cx) Element { return m.build(cx) }

// skipElement is implemented by memoEl[K] and (in stage 3b) Observed component
// wrappers that reuse a stable positional slot across parent Render calls.
type skipElement interface {
	Element
	validateSkipKey()
	skipType() reflect.Type
	sameSkipInput(prev any) bool
	snapshotSkipInput() any
	buildSkip(cx *Cx) Element
}

type skipDepFlags uint8

const (
	skipDepWindowSize skipDepFlags = 1 << iota
	skipDepWindowScale
	skipDepTitleBarArea
	skipDepDirection
	skipDepMenuBar
	skipDepTheme
)

type skipEnvSnapshot struct {
	appEnvGen    uint64
	deps         skipDepFlags
	windowSize   Size
	windowScale  float32
	titleBarArea TitleBarArea
	direction    LayoutDirection
	menuGen      uint64
	theme        *Theme
}

type skipSlotKey struct {
	owner     *viewEntry
	scope     string
	parentKey layoutKey
	typ       reflect.Type
	index     int
	depth     uint8
}

// skipSlot provides a stable component identity across parent Render passes so
// Build caches, Value subscriptions, KeyedState, and path rebuilds survive new
// closure/component allocations while keeping unskipped components unaffected.
type skipSlot struct {
	slotKey  skipSlotKey
	propPlan *observedPropPlan
	active   Element

	committedValid        bool
	committedMutableKeyed bool
	committedInput        any
	committedEnv          skipEnvSnapshot
	committedEl           Element
	committedComp         builtComponent
	committedKeys         map[keyedKey]struct{}
	committedTwin         Element

	staged                 bool
	stagedRebuilt          bool
	stagedFresh            bool
	stagedMutableKeyed     bool
	stagedPathMerge        bool
	stagedPathMutableKeyed bool
	stagedPathDeps         skipDepFlags
	stagedInput            any
	stagedEnv              skipEnvSnapshot
	stagedEl               Element
	stagedTwin             Element
}

func (*skipSlot) isElement() {}
func (*skipSlot) component() {}

func (s *skipSlot) callBuild(cx *Cx) Element {
	if s.propPlan != nil {
		return s.active.(componentBuilder).Build(cx)
	}
	return s.active.(skipElement).buildSkip(cx)
}

func (s *skipSlot) Build(cx *Cx) Element {
	return s.callBuild(cx)
}

type skipScopeState struct {
	deps      *skipDepFlags
	themeDeps *skipDepFlags
	mutKeyed  *bool
}

func (b *builder) beginSkipScope(slot *skipSlot) skipScopeState {
	slot.stagedEnv = skipEnvSnapshot{}
	slot.stagedMutableKeyed = false
	prev := skipScopeState{
		deps:      b.skipDeps,
		themeDeps: b.skipThemeDeps,
		mutKeyed:  b.skipMutableKeyed,
	}
	b.skipDeps = &slot.stagedEnv.deps
	b.skipThemeDeps = &slot.stagedEnv.deps
	if slot.propPlan != nil {
		b.skipMutableKeyed = &slot.stagedMutableKeyed
	} else {
		// Memo boundaries opt into explicit keys and shield enclosing Observed
		// components from child mutable KeyedState audits.
		b.skipMutableKeyed = nil
	}
	return prev
}

func (b *builder) endSkipScope(slot *skipSlot, prev skipScopeState, dir LayoutDirection) {
	b.skipDeps = prev.deps
	b.skipThemeDeps = prev.themeDeps
	if prev.deps != nil {
		*prev.deps |= slot.stagedEnv.deps &^ skipDepTheme
	}
	if prev.themeDeps != nil && slot.stagedEnv.deps&skipDepTheme != 0 {
		*prev.themeDeps |= skipDepTheme
	}
	b.skipMutableKeyed = prev.mutKeyed
	if prev.mutKeyed != nil && slot.stagedMutableKeyed && slot.propPlan != nil {
		*prev.mutKeyed = true
	}
	slot.stagedEnv = b.snapshotSkipEnv(slot.stagedEnv.deps, dir)
}

func (b *builder) beginSkipPathScope(slot *skipSlot) skipScopeState {
	slot.stagedPathDeps = 0
	slot.stagedPathMutableKeyed = false
	prev := skipScopeState{
		deps:      b.skipDeps,
		themeDeps: b.skipThemeDeps,
		mutKeyed:  b.skipMutableKeyed,
	}
	b.skipDeps = &slot.stagedPathDeps
	b.skipThemeDeps = &slot.stagedPathDeps
	if slot.propPlan != nil {
		b.skipMutableKeyed = &slot.stagedPathMutableKeyed
	} else {
		b.skipMutableKeyed = nil
	}
	return prev
}

func mergeSkipEnv(dst *skipEnvSnapshot, src skipEnvSnapshot, mask skipDepFlags) {
	dst.deps |= mask
	if mask&skipDepWindowSize != 0 {
		dst.windowSize = src.windowSize
	}
	if mask&skipDepWindowScale != 0 {
		dst.windowScale = src.windowScale
	}
	if mask&skipDepTitleBarArea != 0 {
		dst.titleBarArea = src.titleBarArea
	}
	if mask&skipDepDirection != 0 {
		dst.direction = src.direction
	}
	if mask&skipDepMenuBar != 0 {
		dst.menuGen = src.menuGen
	}
	if mask&skipDepTheme != 0 {
		dst.theme = src.theme
	}
}

func (b *builder) endSkipPathScope(slot *skipSlot, prev skipScopeState, dir LayoutDirection) {
	b.skipDeps = prev.deps
	b.skipThemeDeps = prev.themeDeps
	if prev.deps != nil {
		*prev.deps |= slot.stagedPathDeps &^ skipDepTheme
	}
	if prev.themeDeps != nil && slot.stagedPathDeps&skipDepTheme != 0 {
		*prev.themeDeps |= skipDepTheme
	}
	b.skipMutableKeyed = prev.mutKeyed
	if prev.mutKeyed != nil && slot.stagedPathMutableKeyed && slot.propPlan != nil {
		*prev.mutKeyed = true
	}
	addedDeps := slot.stagedPathDeps &^ slot.committedEnv.deps
	addedMut := slot.stagedPathMutableKeyed && slot.propPlan != nil && !slot.committedMutableKeyed
	if addedDeps != 0 || addedMut {
		slot.stagedPathMerge = true
		if addedMut {
			slot.stagedMutableKeyed = true
		}
		if addedDeps != 0 {
			mergeSkipEnv(&slot.stagedEnv, b.snapshotSkipEnv(addedDeps, dir), addedDeps)
		}
		b.w.stageSkipSlot(slot)
	}
}

func (b *builder) snapshotSkipEnv(deps skipDepFlags, dir LayoutDirection) skipEnvSnapshot {
	env := skipEnvSnapshot{
		appEnvGen: b.w.app.envGen,
		deps:      deps,
	}
	if deps&skipDepWindowSize != 0 {
		env.windowSize = b.w.windowLogicalSize()
	}
	if deps&skipDepWindowScale != 0 {
		env.windowScale = b.scale
	}
	if deps&skipDepTitleBarArea != 0 {
		env.titleBarArea = b.w.titleBar.area()
	}
	if deps&skipDepDirection != 0 {
		env.direction = dir
	}
	if deps&skipDepMenuBar != 0 {
		env.menuGen = b.w.app.menuGen
	}
	if deps&skipDepTheme != 0 {
		env.theme = b.th
	}
	return env
}

func (b *builder) skipEnvMatches(env *skipEnvSnapshot, dir LayoutDirection) bool {
	w := b.w
	if env.appEnvGen != w.app.envGen {
		return false
	}
	if env.deps == 0 {
		return true
	}
	if env.deps&skipDepWindowSize != 0 && env.windowSize != w.windowLogicalSize() {
		return false
	}
	if env.deps&skipDepWindowScale != 0 && env.windowScale != b.scale {
		return false
	}
	if env.deps&skipDepTitleBarArea != 0 && env.titleBarArea != w.titleBar.area() {
		return false
	}
	if env.deps&skipDepDirection != 0 && env.direction != dir {
		return false
	}
	if env.deps&skipDepMenuBar != 0 && env.menuGen != w.app.menuGen {
		return false
	}
	if env.deps&skipDepTheme != 0 && !themesEqual(env.theme, b.th) {
		return false
	}
	return true
}

func (w *windowRuntime) replaySkipDeps(e *viewEntry, deps skipDepFlags, parentDeps, parentThemeDeps *skipDepFlags) {
	if deps == 0 {
		return
	}
	if e != nil {
		var mask viewWindowDeps
		if deps&skipDepWindowSize != 0 {
			mask |= viewDepWindowSize
		}
		if deps&skipDepWindowScale != 0 {
			mask |= viewDepWindowScale
		}
		if deps&skipDepTitleBarArea != 0 {
			mask |= viewDepTitleBarArea
		}
		if deps&skipDepMenuBar != 0 {
			mask |= viewDepMenuBar
		}
		if mask != 0 {
			w.saveViewWindowDep(e, mask)
		}
	}
	if parentDeps != nil {
		*parentDeps |= deps &^ skipDepTheme
	}
	if parentThemeDeps != nil && deps&skipDepTheme != 0 {
		*parentThemeDeps |= skipDepTheme
	}
}

func (w *windowRuntime) stageSkipSlot(s *skipSlot) {
	if !s.staged {
		s.staged = true
		w.stagedSkips = append(w.stagedSkips, s)
	}
}

func (w *windowRuntime) commitSkipSlots() {
	if len(w.stagedSkips) == 0 {
		return
	}
	for _, s := range w.stagedSkips {
		if e := w.views[s.slotKey.owner.view]; e == s.slotKey.owner {
			if r, ok := e.comps[s]; ok {
				// A new Build replaces the owner's key set without mutating
				// the old one. Its twin may legitimately be nil.
				if r.output != s.committedComp.output {
					s.committedKeys = w.keyedUses[keyedOwner{e.view, s}]
					s.committedTwin = s.stagedTwin
				}
				s.committedComp = r
			}
		}
		if s.stagedRebuilt {
			s.committedValid = true
			s.committedMutableKeyed = s.stagedMutableKeyed
			s.committedInput = s.stagedInput
			s.committedEnv = s.stagedEnv
		} else if s.stagedPathMerge {
			if s.stagedMutableKeyed {
				s.committedMutableKeyed = true
			}
			if added := s.stagedEnv.deps &^ s.committedEnv.deps; added != 0 {
				mergeSkipEnv(&s.committedEnv, s.stagedEnv, added)
			}
		}
		if s.stagedEl != nil {
			s.committedEl = s.stagedEl
			s.active = s.committedEl
		}
		s.clearStaged()
	}
	clear(w.stagedSkips)
	w.stagedSkips = w.stagedSkips[:0]
}

func (s *skipSlot) clearStaged() {
	s.staged = false
	s.stagedRebuilt = false
	s.stagedFresh = false
	s.stagedMutableKeyed = false
	s.stagedPathMerge = false
	s.stagedPathMutableKeyed = false
	s.stagedPathDeps = 0
	s.stagedInput = nil
	s.stagedEnv = skipEnvSnapshot{}
	s.stagedEl = nil
	s.stagedTwin = nil
}

func (w *windowRuntime) rollbackFreshSkipSlot(s *skipSlot, e *viewEntry) {
	delete(w.skipSlots, s.slotKey)
	delete(w.notifyTwins, s)
	if e == nil || w.views[e.view] != e {
		return
	}
	if r, ok := e.comps[s]; ok {
		w.releaseComponent(componentUse{e, s}, r)
		return
	}
	w.unmanageComponent(e, s)
	w.forgetKeyedUses(e.view, s)
	w.dropComponentValues(e.view, s)
}

func (w *windowRuntime) rollbackCommittedSkipSlot(s *skipSlot, e *viewEntry, undo map[retiredChildGroupKey]struct{}, liveParents *map[*viewEntry]map[uint64]bool) {
	s.active = s.committedEl
	if e == nil || w.views[e.view] != e {
		return
	}
	if s.stagedRebuilt {
		w.forgetKeyedUses(e.view, s)
		if s.committedKeys != nil {
			w.keyedUses[keyedOwner{e.view, s}] = s.committedKeys
			for k := range s.committedKeys {
				w.keyed[k].uses++
			}
		}
		if w.verifyNotify {
			w.setTwin(s, notifyTwin{el: s.committedTwin, owner: e, gen: s.committedComp.seen})
		}
	}
	w.restoreComponentOwnership(e, s, s.committedComp.parentOutput, s.committedComp.output, undo, liveParents)
	restored := s.committedComp
	cur, ok := e.comps[s]
	restored.dirty = restored.dirty || !ok || cur.dirty || s.stagedRebuilt
	e.comps[s] = restored
	w.staleView(s.committedComp.build)
}

func (w *windowRuntime) rollbackSkipSlots() {
	if len(w.stagedSkips) == 0 {
		return
	}
	var undo map[retiredChildGroupKey]struct{}
	var liveParents map[*viewEntry]map[uint64]bool
	for _, s := range w.stagedSkips {
		e := s.slotKey.owner
		if !s.committedValid || s.stagedFresh {
			w.rollbackFreshSkipSlot(s, e)
		} else {
			if undo == nil && s.committedComp.output != 0 {
				undo = make(map[retiredChildGroupKey]struct{}, len(w.stagedSkips))
			}
			w.rollbackCommittedSkipSlot(s, e, undo, &liveParents)
		}
		s.clearStaged()
	}
	w.undoRetiredComponentGroups(undo)
	clear(w.stagedSkips)
	w.stagedSkips = w.stagedSkips[:0]
}

func (b *builder) verifySkipOutput(slot *skipSlot, el Element, e *viewEntry, scope string, dir LayoutDirection) {
	elRes, failed := b.w.rerun(func() Element {
		cx := &Cx{
			w:         b.w,
			view:      e.view,
			scope:     scope,
			scoped:    true,
			direction: dir,
			th:        b.th,
		}
		if slot.propPlan != nil {
			return el.(componentBuilder).Build(cx)
		}
		return el.(skipElement).buildSkip(cx)
	})
	if d := cmp.Or(failed, outputDiff(slot.committedTwin, elRes)); d != "" {
		if slot.propPlan != nil {
			b.errorf("AMBI_VERIFY_INCREMENTAL: component %T %s skipped with different output: %s", el, atScope(scope), d)
		} else {
			b.errorf("AMBI_VERIFY_INCREMENTAL: Memo %s skipped with different output: %s", atScope(scope), d)
		}
	}
}

func (b *builder) buildSkipElement(el skipElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	el.validateSkipKey()
	w := b.w
	e := w.views[owner]
	if b.tree != w.tree || parent == nil || e == nil {
		if b.compDepth >= maxComponentDepth {
			b.errorf("component %T %s is nested more than %d components deep (recursive Build?)", el, atScope(scope), maxComponentDepth)
			return nil
		}
		b.noViewReuse()
		b.compDepth++
		prevDyn := b.setDynamicLower(true)
		prevScope := b.enterLocal(0, "memo-uncached", scope)
		defer func() {
			b.restoreOutputScope(prevScope)
			b.compDepth--
			b.setDynamicLower(prevDyn)
		}()
		built := verifyValue(w, "UncachedMemo:"+scope, func() Element {
			cx := &Cx{
				w:         w,
				view:      owner,
				scope:     scope,
				scoped:    true,
				trackDeps: true,
				direction: ts.layoutDirection,
				th:        b.th,
			}
			b.rowValueContext(cx)
			out := el.buildSkip(cx)
			if out != nil && isNilElement(out) {
				out = nil
			}
			return out
		})
		return b.build(built, parent, owner, scope, ts, disabled)
	}

	key := skipSlotKey{
		owner:     e,
		scope:     scope,
		parentKey: b.slotOf(parent).key,
		typ:       el.skipType(),
		index:     b.childIndex,
		depth:     uint8(b.compDepth),
	}
	return b.runSkipSlot(w.skipSlots[key], key, el, nil, e, parent, owner, scope, ts, disabled)
}

func skipInputMatches(slot *skipSlot, output uint64, el Element, plan *observedPropPlan) bool {
	// A previous layout pass may have replaced the component's output.
	// The committed key and environment only describe the committed output.
	if output != slot.committedComp.output {
		return false
	}
	if plan != nil {
		if slot.committedMutableKeyed {
			return false
		}
		return plan.sameProps(slot.committedInput.(observedSnapshot), el.(componentElement))
	}
	return el.(skipElement).sameSkipInput(slot.committedInput)
}

func skipEvalVerifyKey(key skipSlotKey) string {
	return "SkipEval:" + key.scope + "|" + key.parentKey.id + "#" + key.parentKey.path + "|" +
		key.typ.String() + "|" + strconv.Itoa(key.index) + "|" + strconv.Itoa(int(key.depth))
}

func (b *builder) skipBaseValid(r builtComponent, found bool, scope string, dir LayoutDirection) bool {
	return found && !r.dirty && r.scope == scope &&
		(r.readDirection == LayoutDirectionAutomatic || r.readDirection == dir) &&
		(r.readFlags&viewReadTheme == 0 || themesEqual(r.theme, b.th))
}

func (b *builder) skipCanSkip(slot *skipSlot, r builtComponent, found bool, el Element, plan *observedPropPlan, scope string, dir LayoutDirection) bool {
	return slot.committedValid && b.skipBaseValid(r, found, scope, dir) &&
		skipInputMatches(slot, r.output, el, plan) && b.skipEnvMatches(&slot.committedEnv, dir)
}

func (b *builder) runSkipSlot(slot *skipSlot, key skipSlotKey, el Element, plan *observedPropPlan, e *viewEntry, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	w := b.w
	parentOutput := b.parentOutput(owner, e)

	if w.verifying() {
		stamp := verifyPureValue(w, skipEvalVerifyKey(key), func() localOutputStamp {
			return localOutputStamp{}
		})
		evaluated := !w.verify.repaint && stamp.pass == w.passSeq
		if slot == nil {
			return b.buildComponent(&skipSlot{slotKey: key, propPlan: plan, active: el}, parent, owner, scope, ts, disabled)
		}
		r, found := e.comps[slot]
		if b.skipBaseValid(r, found, scope, ts.layoutDirection) {
			if evaluated {
				if b.skipCanSkip(slot, r, found, el, plan, scope, ts.layoutDirection) {
					r.parentOutput = parentOutput
					e.comps[slot] = r
					return b.buildComponent(slot, parent, owner, scope, ts, disabled)
				}
				r.dirty = true
				e.comps[slot] = r
			} else if r.parentOutput == parentOutput {
				return b.buildComponent(slot, parent, owner, scope, ts, disabled)
			}
		}
		return b.buildComponent(slot, parent, owner, scope, ts, disabled)
	}

	if w.verify != nil {
		verifyPureValue(w, skipEvalVerifyKey(key), func() localOutputStamp {
			return localOutputStamp{pass: w.passSeq, local: b.localCallbackGen}
		})
	}

	fresh := false
	if slot == nil {
		slot = &skipSlot{slotKey: key, propPlan: plan, active: el}
		fresh = true
	}

	r, found := e.comps[slot]
	canSkip := !fresh && b.skipCanSkip(slot, r, found, el, plan, scope, ts.layoutDirection)

	if canSkip {
		if w.verifyIncremental {
			b.verifySkipOutput(slot, el, e, scope, ts.layoutDirection)
		}
		if plan != nil {
			w.metricCount(metricObservedSkips, 1)
		} else {
			w.metricCount(metricMemoSkips, 1)
		}
		w.replaySkipDeps(e, slot.committedEnv.deps, b.skipDeps, b.skipThemeDeps)
		slot.active = el
		slot.stagedEl = el
		w.stageSkipSlot(slot)
		if b.componentOwner == e.view && r.parentOutput != parentOutput {
			w.rememberComponentChild(e, parentOutput, slot)
		}
		r.parentOutput = parentOutput
		e.comps[slot] = r
		return b.buildComponent(slot, parent, owner, scope, ts, disabled)
	}

	if plan != nil {
		if !fresh && slot.committedMutableKeyed {
			w.metricCount(metricObservedMutableKeyed, 1)
		}
		w.metricCount(metricObservedRebuilds, 1)
		slot.stagedInput = plan.snapshot(el.(componentElement))
	} else {
		w.metricCount(metricMemoRebuilds, 1)
		slot.stagedInput = el.(skipElement).snapshotSkipInput()
	}
	slot.active = el
	slot.stagedRebuilt = true
	if fresh {
		if w.skipSlots == nil {
			w.skipSlots = make(map[skipSlotKey]*skipSlot)
		}
		w.skipSlots[key] = slot
		slot.stagedFresh = true
	}
	slot.stagedEl = el
	slot.stagedTwin = nil
	w.stageSkipSlot(slot)
	if found && !r.dirty {
		r.dirty = true
		e.comps[slot] = r
	}
	prev := b.beginSkipScope(slot)
	defer b.endSkipScope(slot, prev, ts.layoutDirection)
	return b.buildComponent(slot, parent, owner, scope, ts, disabled)
}
