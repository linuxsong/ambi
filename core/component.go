package core

import (
	"reflect"
	"slices"
	"sync/atomic"
)

type funcElement struct {
	fn func(cx *Cx) Element
}

func (*funcElement) isElement() {}

func (f *funcElement) isNilElem() bool { return f == nil }

// Func adapts a stateless build function into an Element.
// A nil fn returns emptySlotSingleton.
func Func(fn func(cx *Cx) Element) Element {
	if fn == nil {
		return emptySlotSingleton
	}
	return &funcElement{fn: fn}
}

// Component is the single stateful retained UI component interface across ambi.
type Component interface {
	Build(cx *Cx) Element
}

type scopedLifecycle interface {
	activate(cx *Cx)
	dispose()
}

type discardableLifecycle interface {
	discard()
}

// Scope marks valid registration targets for reactive effects and scoped resources.
// Implemented only by *InitContext and post-commit/event *Cx.
type Scope interface {
	registerScopeResource(r scopedLifecycle)
}

// InitContext collects effects and scoped resources during one-time component initialization.
// It intentionally does not implement ReadContext, EnvironmentContext, or FrameClock.
type InitContext struct {
	app       *App
	resources []scopedLifecycle
	effects   []*effectNode
	propsSlot any
	sealed    bool
}

func (ic *InitContext) registerScopeResource(r scopedLifecycle) {
	if ic == nil {
		panic("core: InitContext is nil")
	}
	if ic.sealed {
		panic("core: InitContext has already been sealed")
	}
	if r == nil {
		return
	}
	if eff, ok := r.(*effectNode); ok {
		ic.effects = append(ic.effects, eff)
		return
	}
	ic.resources = append(ic.resources, r)
}

type effectQueueKind uint8

const (
	effQueueNone effectQueueKind = iota
	effQueueApp
	effQueueTreeCommit
	effQueueFrameCandidate
)

type effectNode struct {
	app               *App
	scope             Scope
	env               *envScope
	fn                func(cx *Cx) (cleanup func())
	cleanup           func()
	deps              []depRecord
	state             computedState
	readsScope        bool
	activated         bool
	queueKind         effectQueueKind
	running           bool
	disposed          bool
	preFrameState     computedState
	deferToNextCommit bool
}

func (n *effectNode) ownerTree() *treeStore {
	if n == nil {
		return nil
	}
	if slot, ok := n.scope.(*componentSlot); ok && slot != nil {
		return slot.ownerTree
	}
	return nil
}

func (n *effectNode) isEligibleForInvalidation() bool {
	return n != nil && n.activated && !n.disposed && !n.running
}

func (n *effectNode) isLiveInQueue(kind effectQueueKind) bool {
	return n != nil && !n.disposed && n.queueKind == kind
}

func (n *effectNode) activate(cx *Cx) {
	if n == nil || n.disposed {
		return
	}
	n.app = cx.app
	if n.scope == nil {
		n.scope = cx.scope
	}
	if n.env == nil {
		n.env = cx.env
	}
	n.activated = true
	n.state = computedDirty
	n.queueKind = effQueueNone
	n.preFrameState = computedClean
	n.deferToNextCommit = false
	if tree := n.ownerTree(); tree != nil && tree.activeCommitDrain != nil {
		tree.activeCommitDrain.batch = append(tree.activeCommitDrain.batch, n)
		return
	}
	n.runIfDirty(cx)
}

func (n *effectNode) dispose() {
	if n == nil {
		return
	}
	if n.app != nil {
		checkWriteAllowed(n.app, "EffectHandle.Dispose")
	}
	if n.disposed {
		return
	}
	n.disposed = true
	n.queueKind = effQueueNone
	n.preFrameState = computedClean
	n.deferToNextCommit = false
	n.state = computedClean
	n.clearDeps()
	if slot, ok := n.scope.(*componentSlot); ok {
		slot.removeEffect(n)
	}
	if n.running {
		return
	}
	// Keep n.app intact so repeated Dispose calls retain phase-guard checks.
	n.fn = nil
	n.scope = nil
	n.env = nil
	if cleanup := n.cleanup; cleanup != nil {
		n.cleanup = nil
		tok := pushActiveUIApp(n.app)
		defer popActiveUIApp(tok)
		cleanup()
	}
}

func (n *effectNode) clearDeps() {
	for _, rec := range n.deps {
		rec.dep.depUnsubscribe(n)
	}
	clear(n.deps)
	n.deps = n.deps[:0]
	n.readsScope = false
}

func (n *effectNode) replaceDeps(next []depRecord, readsScope bool) {
	oldDeps := n.deps
	for _, oldRec := range oldDeps {
		if !containsDep(next, oldRec.dep) {
			oldRec.dep.depUnsubscribe(n)
		}
	}
	for _, newRec := range next {
		if !containsDep(oldDeps, newRec.dep) {
			newRec.dep.depSubscribe(n)
		}
	}
	clear(oldDeps)
	n.deps = next
	n.readsScope = readsScope
}

func (n *effectNode) reactionApp() *App { return n.app }

func (n *effectNode) reactionDisposed() bool { return n.disposed }

func (n *effectNode) reactionQueued() bool { return n.queueKind != effQueueNone }

func (n *effectNode) setReactionQueued(q bool) {
	if q {
		if n.queueKind == effQueueNone {
			n.queueKind = effQueueApp
		}
	} else if n.queueKind == effQueueApp {
		n.queueKind = effQueueNone
	}
}

func (n *effectNode) markDirtyOrCheck(dirty bool) {
	if dirty {
		n.state = computedDirty
	} else if n.state == computedClean {
		n.state = computedCheck
	}
}

func (n *effectNode) markCheckIfClean() {
	if n.state == computedClean {
		n.state = computedCheck
	}
}

func (n *effectNode) onInvalidate(pass *notifyPass, dirty bool) {
	if n.disposed || n.running {
		return
	}
	if pass != nil && pass.unwindRollback {
		return
	}
	if tree := n.ownerTree(); tree != nil && tree.isInFrameMutation() {
		tree.enqueueFrameCandidateEffect(n, dirty)
		return
	}
	// Covers unbound effects (tree == nil) and cross-window mounted effects.
	if tx := n.app.activeTx(); tx != nil {
		tx.recordEffectState(n)
	}
	pass.addReaction(n, dirty)
}

type depSeenSet struct {
	inline [8]depNode
	n      int
	more   map[depNode]struct{}
}

func (s *depSeenSet) add(d depNode) bool {
	if s.more != nil {
		if _, ok := s.more[d]; ok {
			return false
		}
		s.more[d] = struct{}{}
		return true
	}
	for i := range s.n {
		if s.inline[i] == d {
			return false
		}
	}
	if s.n < len(s.inline) {
		s.inline[s.n] = d
		s.n++
		return true
	}
	s.more = make(map[depNode]struct{}, 16)
	for i := range s.n {
		s.more[s.inline[i]] = struct{}{}
	}
	s.more[d] = struct{}{}
	return true
}

func (n *effectNode) hasStaleSelectorDep() bool {
	if n == nil || len(n.deps) == 0 {
		return false
	}
	var seen depSeenSet
	return depsHaveStaleSelector(n.deps, &seen)
}

func depsHaveStaleSelector(deps []depRecord, seen *depSeenSet) bool {
	for _, rec := range deps {
		if rec.dep == nil || !seen.add(rec.dep) {
			continue
		}
		if depHasStaleSelector(rec.dep, seen) {
			return true
		}
	}
	return false
}

func depHasStaleSelector(dep depNode, seen *depSeenSet) bool {
	switch d := dep.(type) {
	case selectorDepMarker:
		sel := d.selectorCoreNode()
		if sel == nil {
			return false
		}
		if sel.queued || sel.core.state != computedClean || !sel.core.hasValue {
			return true
		}
		if !seen.add(&sel.core) {
			return false
		}
		return depsHaveStaleSelector(sel.core.deps, seen)
	case *computedCore:
		return depsHaveStaleSelector(d.deps, seen)
	case *ReadTracker:
		return depsHaveStaleSelector(d.deps, seen)
	default:
		return false
	}
}

func (n *effectNode) checkDepsChanged() bool {
	var localSink notifyPass
	changed := false
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	for _, rec := range n.deps {
		rec.dep.depPull(&localSink, "", n.app, nil)
		if rec.dep.depVersion() != rec.version {
			changed = true
			break
		}
	}
	completed = true
	return changed
}

func (n *effectNode) buildEffectCx(cx *Cx, recorder *readRecorder) *Cx {
	scope := cx.scope
	if scope == nil {
		scope = n.scope
	}
	if slot, ok := scope.(*componentSlot); ok && slot != nil && slot.ownerTree != nil {
		if node := slot.ownerTree.arena.resolve(slot.ownerNodeID); node != nil {
			nodeCx := slot.ownerTree.buildNodeCx(node, slot.ownerTree.baseCx())
			effCx := *nodeCx
			effCx.now = cx.now
			if effCx.now.IsZero() && effCx.win != nil {
				effCx.now = effCx.win.currentNow()
			}
			effCx.scope = scope
			effCx.readTarget = recorder
			return &effCx
		}
	}
	effCx := cx.withScope(scope)
	if effCx.now.IsZero() && effCx.win != nil {
		effCx.now = effCx.win.currentNow()
	}
	if effCx.env == nil {
		effCx.env = n.env
	}
	effCx.readTarget = recorder
	return effCx
}

func (n *effectNode) runIfDirty(cx *Cx) {
	if n == nil || n.disposed || n.state == computedClean {
		return
	}
	if n.state == computedCheck && !n.checkDepsChanged() {
		n.state = computedClean
		return
	}
	n.state = computedClean
	var recorder readRecorder
	var cleanup func()
	startedFn := false
	completed := false
	n.running = true
	defer func() {
		n.running = false
		if n.disposed {
			pending := cleanup
			cleanup = nil
			n.clearDeps()
			n.fn = nil
			n.scope = nil
			n.env = nil
			if pending != nil {
				pending()
			}
			return
		}
		if completed {
			return
		}
		if startedFn {
			n.replaceDeps(recorder.reads, recorder.readScope)
		}
	}()
	if old := n.cleanup; old != nil {
		n.cleanup = nil
		old()
	}
	if n.disposed {
		completed = true
		return
	}
	effCx := n.buildEffectCx(cx, &recorder)
	startedFn = true
	cleanup = n.fn(effCx)
	completed = true
	if n.disposed {
		return
	}
	n.cleanup = cleanup
	n.replaceDeps(recorder.reads, recorder.readScope)
	needDirty := false
	needCheck := false
	for _, rec := range n.deps {
		if rec.dep.depVersion() != rec.version {
			needDirty = true
			break
		}
		if rec.dep.depIsStale() {
			needCheck = true
		}
	}
	if needDirty || needCheck {
		if needDirty {
			n.state = computedDirty
		} else {
			n.state = computedCheck
		}
		if n.app != nil {
			n.app.enqueueReaction(n)
			n.app.schedulePostIfReady()
		}
	}
}

// EffectHandle controls disposal of a registered reactive Effect.
type EffectHandle struct {
	node *effectNode
}

// Dispose idempotently stops the effect and runs its latest cleanup function.
// Forbidden during Build, Computed, Style, Paint, Measure, and VerifyReadOnly phases.
func (e EffectHandle) Dispose() {
	if e.node == nil {
		return
	}
	e.node.dispose()
}

func isNilScope(scope Scope) bool {
	switch s := scope.(type) {
	case nil:
		return true
	case *Cx:
		return s == nil
	case *InitContext:
		return s == nil
	case *componentSlot:
		return s == nil
	default:
		return false
	}
}

func validateScopeRegistration(scope Scope, op string) *App {
	if isNilScope(scope) {
		panic("core: " + op + " requires a non-nil Scope")
	}
	if ic, ok := scope.(*InitContext); ok {
		if ic.sealed {
			panic("core: InitContext has already been sealed")
		}
		if ic.app != nil {
			ic.app.checkUIThread(op)
			checkNotDisposing(ic.app, op)
		}
		return ic.app
	}
	if cx, ok := scope.(*Cx); ok {
		app := cx.effectiveApp()
		var p *framePipeline
		if cx.win != nil {
			p = cx.win.pipeline
		}
		checkWindowStateWriteAllowed(app, p, op)
		return app
	}
	return nil
}

// Effect registers a reactive side effect on scope (*InitContext or post-commit/event *Cx).
// Panics if scope is nil (including typed-nil) or if called during forbidden frame phases.
// A nil fn is a safe no-op returning the zero EffectHandle after phase validation.
func Effect(scope Scope, fn func(cx *Cx) (cleanup func())) EffectHandle {
	ownerApp := validateScopeRegistration(scope, "Effect")
	if fn == nil {
		return EffectHandle{}
	}
	node := &effectNode{fn: fn, app: ownerApp}
	if ic, ok := scope.(*InitContext); ok {
		ic.registerScopeResource(node)
		return EffectHandle{node: node}
	}
	if cx, ok := scope.(*Cx); ok {
		node.scope = cx.scope
		node.env = cx.env
		cx.registerScopeResource(node)
		if node.disposed {
			return EffectHandle{node: node}
		}
		if slot, isSlot := cx.scope.(*componentSlot); isSlot && !slot.mounted {
			return EffectHandle{node: node}
		}
		node.activated = true
		node.state = computedDirty
		if cx.app != nil {
			cx.app.enqueueReaction(node)
			cx.app.schedulePostIfReady()
		}
		return EffectHandle{node: node}
	}
	scope.registerScopeResource(node)
	return EffectHandle{node: node}
}

// Mounter is optionally implemented by a Component to run post-commit initialization.
type Mounter interface {
	OnMount(cx *Cx)
}

// Unmounter is optionally implemented by a Component to run symmetric unmount cleanup.
type Unmounter interface {
	OnUnmount()
}

type propsSlot[P any] struct {
	src   sourceCore
	value P
	cmp   cmpKind
}

func newPropsSlot[P any](initial P) *propsSlot[P] {
	return &propsSlot[P]{
		value: initial,
		cmp:   classifyCmpKind[P](),
	}
}

func (p *propsSlot[P]) isNilSource() bool { return p == nil }

func (p *propsSlot[P]) isStableSource() {}

func (p *propsSlot[P]) readSource(fc FrameClock) P { return p.Get(fc) }

func (p *propsSlot[P]) depOwner() *App { return p.src.depOwner() }

func (p *propsSlot[P]) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	p.src.depValidateOwner(app, op, seen)
}

func (p *propsSlot[P]) depCollectApp(found **App, op string, seen *map[depNode]struct{}) {
	p.src.depCollectApp(found, op, seen)
}

func (p *propsSlot[P]) depBind(app *App, op string) { p.src.depBind(app, op) }

func (p *propsSlot[P]) depAssignOwner(app *App, seen map[depNode]struct{}) {
	p.src.depAssignOwner(app, seen)
}

func (p *propsSlot[P]) depVersion() uint64 { return p.src.depVersion() }

func (p *propsSlot[P]) depIsStale() bool { return p.src.depIsStale() }

func (p *propsSlot[P]) depHasDrift(seen *map[depNode]struct{}, walkActive bool) bool {
	return p.src.depHasDrift(seen, walkActive)
}

func (p *propsSlot[P]) depPull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
	p.src.depPull(sink, peekOp, expectedApp, parent)
}

func (p *propsSlot[P]) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc != nil {
		checkOwnerMatch(p.src.ownerApp, requireVerifyReadApp(vrc), "propsSlot")
		if vrc.propsOverrides != nil {
			if ov, ok := vrc.propsOverrides[p]; ok && !oraclePropsEqual(p.cmp, p.value, ov) {
				return p.src.version + 1
			}
		}
	}
	return p.src.version
}

func (p *propsSlot[P]) depSubscribe(sub subscriber) { p.src.depSubscribe(sub) }

func (p *propsSlot[P]) depUnsubscribe(sub subscriber) { p.src.depUnsubscribe(sub) }

func (p *propsSlot[P]) oracleCurrentValue(vrc *verifyReadContext) any {
	if p == nil {
		var zero P
		return zero
	}
	if vrc != nil && vrc.propsOverrides != nil {
		if ov, ok := vrc.propsOverrides[p]; ok {
			return ov
		}
	}
	return p.value
}

func (p *propsSlot[P]) Get(rc ReadContext) P {
	if p == nil {
		var zero P
		return zero
	}
	readSourceDep(rc, p, "propsSlot.Get")
	_, vrc, _, _, _ := inspectReadContext(rc)
	if vrc == nil && p.src.ownerApp != nil && p.src.ownerApp.isVerifyReadOnly() {
		vrc = p.src.ownerApp.verifyCtx
	}
	if vrc != nil && vrc.propsOverrides != nil {
		if ov, ok := vrc.propsOverrides[p]; ok {
			if typed, ok := decodeEnvValue[P](ov, isNilInterfaceType[P]()); ok {
				return typed
			}
		}
	}
	return p.value
}

func (p *propsSlot[P]) Peek() P {
	if p == nil {
		var zero P
		return zero
	}
	checkPeekAllowed(p.src.ownerApp, "propsSlot.Peek")
	if p.src.ownerApp != nil && p.src.ownerApp.isVerifyReadOnly() {
		if vrc := p.src.ownerApp.verifyCtx; vrc != nil && vrc.propsOverrides != nil {
			if ov, ok := vrc.propsOverrides[p]; ok {
				if typed, ok := decodeEnvValue[P](ov, isNilInterfaceType[P]()); ok {
					return typed
				}
			}
		}
	}
	return p.value
}

func (p *propsSlot[P]) recordPropsTx(tx *frameReactiveTx) {
	if tx.hasPropsKey(p) {
		return
	}
	prevVal := p.value
	prevVer := p.src.version
	tx.addPropsEntry(
		p,
		func() {
			p.value = prevVal
			p.src.version = prevVer
		},
		func(pass *notifyPass) {
			p.src.notifyRollback(pass)
		},
	)
}

func (p *propsSlot[P]) updateInReconcile(next P) bool {
	if p == nil {
		return false
	}
	if equalAnyWithKind(p.cmp, p.value, next) {
		return false
	}
	if tx := activeTxForApp(p.src.ownerApp); tx != nil {
		p.recordPropsTx(tx)
	}
	p.value = next
	p.src.notifyChanged()
	return true
}

type mountedElement interface {
	Element
	mountedType() reflect.Type
	mountedPropsType() reflect.Type
	mountedMeta() (key string, hasKey bool, gk GlobalKey, id, scopeID string)
	createSlot(app *App) *componentSlot
	updateSlotProps(slot *componentSlot) bool
	applyVerifyProps(slot *componentSlot, vrc *verifyReadContext)
}

// Mounted represents a stateful Component declaration implementing Element with fluent identity modifiers.
type Mounted[C any] struct {
	create      func(ic *InitContext) Component
	updateProps func(slot any) bool
	verifyProps func(slot any, vrc *verifyReadContext)
	propsType   reflect.Type
	key         string
	hasKey      bool
	globalKey   GlobalKey
	id          string
	scopeID     string
}

func (Mounted[C]) isElement() {}

func (Mounted[C]) isNonNilValueElem() {}

func (m *Mounted[C]) isNilElem() bool { return m == nil }

func (Mounted[C]) mountedType() reflect.Type {
	return reflect.TypeFor[C]()
}

func (m Mounted[C]) mountedPropsType() reflect.Type {
	return m.propsType
}

func (m Mounted[C]) mountedMeta() (key string, hasKey bool, gk GlobalKey, id, scopeID string) {
	return m.key, m.hasKey, m.globalKey, m.id, m.scopeID
}

func (m Mounted[C]) createSlot(app *App) *componentSlot {
	return newComponentSlotWithApp(m, app)
}

func (m Mounted[C]) updateSlotProps(slot *componentSlot) bool {
	return slot.updatePropsFromMounted(m.updateProps)
}

func (m Mounted[C]) applyVerifyProps(slot *componentSlot, vrc *verifyReadContext) {
	if vrc == nil || slot == nil || m.verifyProps == nil {
		return
	}
	m.verifyProps(slot.propsSlot, vrc)
}

// Key returns a copy of m with the explicit key set.
func (m Mounted[C]) Key(key string) Mounted[C] {
	m.key = key
	m.hasKey = true
	return m
}

// GlobalKey returns a copy of m with the cross-parent migration key set.
func (m Mounted[C]) GlobalKey(key GlobalKey) Mounted[C] {
	m.globalKey = key
	return m
}

// ID returns a copy of m with the external node ID set.
func (m Mounted[C]) ID(id string) Mounted[C] {
	m.id = id
	return m
}

// ScopeID returns a copy of m with the descendant path scope ID set.
func (m Mounted[C]) ScopeID(scope string) Mounted[C] {
	m.scopeID = scope
	return m
}

// Mount declares a Component initialized once by init before its first Build.
// Panics if init is nil.
func Mount[C Component](init func(ic *InitContext) C) Mounted[C] {
	if init == nil {
		panic("core: Mount requires a non-nil init function")
	}
	return Mounted[C]{
		create: func(ic *InitContext) Component {
			return init(ic)
		},
	}
}

// MountWith declares a Component receiving framework-owned reactive props via ReadSource[P].
// Panics if init is nil.
func MountWith[P any, C Component](props P, init func(ic *InitContext, props ReadSource[P]) C) Mounted[C] {
	if init == nil {
		panic("core: MountWith requires a non-nil init function")
	}
	p := props
	return Mounted[C]{
		propsType: reflect.TypeFor[P](),
		create: func(ic *InitContext) Component {
			slot := newPropsSlot(p)
			ic.propsSlot = slot
			comp := init(ic, slot)
			// Bind ownerApp only after init returns so init-time Peek/Get(nil) stays allowed.
			if slot.src.ownerApp == nil {
				slot.src.ownerApp = ic.app
			}
			return comp
		},
		updateProps: func(slot any) bool {
			ps, ok := slot.(*propsSlot[P])
			if !ok {
				return false
			}
			return ps.updateInReconcile(p)
		},
		verifyProps: func(slot any, vrc *verifyReadContext) {
			ps, ok := slot.(*propsSlot[P])
			if !ok || ps == nil || vrc == nil {
				return
			}
			applyPropsOverride(ps, p, typeMayContainFunc(reflect.TypeFor[P](), nil), vrc)
		},
	}
}

func applyPropsOverride[P any](ps *propsSlot[P], next P, mayHaveFunc bool, vrc *verifyReadContext) {
	prev, hasOv := vrc.propsOverrides[ps]
	if mayHaveFunc && valueContainsNonNilFunc(reflect.ValueOf(next), nil) {
		if vrc.propsOverrides == nil {
			vrc.propsOverrides = make(map[any]any)
		}
		vrc.propsOverrides[ps] = next
		if len(vrc.checks) > 0 {
			clear(vrc.checks)
		}
		return
	}
	if !hasOv && oraclePropsEqual(ps.cmp, ps.value, next) {
		return
	}
	base := any(ps.value)
	if hasOv {
		base = prev
	}
	if !oraclePropsEqual(ps.cmp, base, next) && len(vrc.checks) > 0 {
		clear(vrc.checks)
	}
	if oraclePropsEqual(ps.cmp, ps.value, next) {
		delete(vrc.propsOverrides, ps)
		return
	}
	if vrc.propsOverrides == nil {
		vrc.propsOverrides = make(map[any]any)
	}
	vrc.propsOverrides[ps] = next
}

type visitPtr struct {
	ptr uintptr
	n   int
	typ reflect.Type
}

func typeMayContainFunc(t reflect.Type, visited map[reflect.Type]struct{}) bool {
	if t == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Func, reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map, reflect.Struct:
	default:
		return false
	}
	if visited == nil {
		visited = make(map[reflect.Type]struct{})
	} else if _, seen := visited[t]; seen {
		return false
	}
	visited[t] = struct{}{}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return typeMayContainFunc(t.Elem(), visited)
	case reflect.Map:
		return typeMayContainFunc(t.Key(), visited) || typeMayContainFunc(t.Elem(), visited)
	case reflect.Struct:
		for f := range t.Fields() {
			if f.Name == "_" {
				continue
			}
			if typeMayContainFunc(f.Type, visited) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func valueContainsNonNilFunc(rv reflect.Value, visited map[visitPtr]struct{}) bool {
	if !rv.IsValid() {
		return false
	}
	switch rv.Kind() {
	case reflect.Func:
		return !rv.IsNil()
	case reflect.Interface:
		if rv.IsNil() {
			return false
		}
		return valueContainsNonNilFunc(rv.Elem(), visited)
	case reflect.Pointer:
		return pointerContainsNonNilFunc(rv, visited)
	case reflect.Slice:
		return sliceContainsNonNilFunc(rv, visited)
	case reflect.Map:
		return mapContainsNonNilFunc(rv, visited)
	case reflect.Array:
		for i := range rv.Len() {
			if valueContainsNonNilFunc(rv.Index(i), visited) {
				return true
			}
		}
		return false
	case reflect.Struct:
		t := rv.Type()
		for i := range t.NumField() {
			if t.Field(i).Name == "_" {
				continue
			}
			if valueContainsNonNilFunc(rv.Field(i), visited) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func markVisitedPtr(visited *map[visitPtr]struct{}, key visitPtr) bool {
	if *visited == nil {
		*visited = make(map[visitPtr]struct{})
	} else if _, seen := (*visited)[key]; seen {
		return false
	}
	(*visited)[key] = struct{}{}
	return true
}

func pointerContainsNonNilFunc(rv reflect.Value, visited map[visitPtr]struct{}) bool {
	if rv.IsNil() {
		return false
	}
	if !markVisitedPtr(&visited, visitPtr{ptr: rv.Pointer(), typ: rv.Type()}) {
		return false
	}
	return valueContainsNonNilFunc(rv.Elem(), visited)
}

func sliceContainsNonNilFunc(rv reflect.Value, visited map[visitPtr]struct{}) bool {
	if rv.IsNil() || rv.Len() == 0 {
		return false
	}
	if !markVisitedPtr(&visited, visitPtr{ptr: rv.Pointer(), n: rv.Len(), typ: rv.Type()}) {
		return false
	}
	for i := range rv.Len() {
		if valueContainsNonNilFunc(rv.Index(i), visited) {
			return true
		}
	}
	return false
}

func mapContainsNonNilFunc(rv reflect.Value, visited map[visitPtr]struct{}) bool {
	if rv.IsNil() || rv.Len() == 0 {
		return false
	}
	if !markVisitedPtr(&visited, visitPtr{ptr: rv.Pointer(), typ: rv.Type()}) {
		return false
	}
	iter := rv.MapRange()
	for iter.Next() {
		if valueContainsNonNilFunc(iter.Key(), visited) || valueContainsNonNilFunc(iter.Value(), visited) {
			return true
		}
	}
	return false
}

type componentSlot struct {
	comp        Component
	origin      *componentSlot
	ownerTree   *treeStore
	ownerNodeID NodeID
	propsSlot   any
	resources   []scopedLifecycle
	effects     []*effectNode
	mounted     bool
	unmounted   bool
	discarded   bool
	dead        atomic.Bool
}

func (s *componentSlot) isAliveForTree(tree *treeStore) bool {
	if s == nil || tree == nil || s.unmounted || s.discarded || s.ownerTree != tree || s.ownerNodeID == 0 {
		return false
	}
	n := tree.arena.resolve(s.ownerNodeID)
	return n != nil && n.flags&flagDead == 0 && n.cold != nil && n.cold.comp == s
}

func (s *componentSlot) registerScopeResource(r scopedLifecycle) {
	if r == nil {
		return
	}
	if s == nil || s.unmounted || s.discarded {
		if eff, ok := r.(*effectNode); ok {
			eff.disposed = true
			return
		}
		if d, ok := r.(discardableLifecycle); ok {
			d.discard()
		}
		return
	}
	if eff, ok := r.(*effectNode); ok {
		s.effects = append(s.effects, eff)
		return
	}
	s.resources = append(s.resources, r)
}

func (s *componentSlot) removeEffect(target *effectNode) {
	if s == nil || target == nil || s.unmounted || s.discarded {
		return
	}
	for i, eff := range s.effects {
		if eff != target {
			continue
		}
		last := len(s.effects) - 1
		copy(s.effects[i:], s.effects[i+1:])
		s.effects[last] = nil
		s.effects = s.effects[:last]
		return
	}
}

func newComponentSlot[C any](m Mounted[C]) *componentSlot {
	return newComponentSlotWithApp(m, nil)
}

func newComponentSlotWithApp[C any](m Mounted[C], app *App) *componentSlot {
	ic := &InitContext{app: app}
	committed := false
	defer func() {
		ic.sealed = true
		if !committed {
			(&componentSlot{resources: ic.resources, effects: ic.effects}).discard()
		}
	}()
	comp := m.create(ic)
	slot := &componentSlot{
		comp:      comp,
		propsSlot: ic.propsSlot,
		resources: ic.resources,
		effects:   ic.effects,
	}
	for _, eff := range slot.effects {
		eff.scope = slot
	}
	committed = true
	return slot
}

func (s *componentSlot) updatePropsFromMounted(update func(slot any) bool) bool {
	if s == nil || update == nil {
		return false
	}
	return update(s.propsSlot)
}

func (s *componentSlot) commitMount(cx *Cx) {
	if s == nil || s.mounted || s.unmounted || s.discarded {
		return
	}
	s.mounted = true
	mountCx := cx.withScope(s)
	initResources := s.resources
	var initEffects []*effectNode
	if len(s.effects) > 0 {
		initEffects = slices.Clone(s.effects)
	}
	if m, ok := s.comp.(Mounter); ok {
		m.OnMount(mountCx)
		if !s.mounted {
			return
		}
	}
	for _, r := range initResources {
		if !s.mounted {
			return
		}
		r.activate(mountCx)
	}
	for _, eff := range initEffects {
		if !s.mounted {
			return
		}
		eff.activate(mountCx)
	}
}

func (s *componentSlot) commitUnmount() {
	if s == nil || !s.mounted || s.discarded {
		return
	}
	s.dead.Store(true)
	s.mounted = false
	s.unmounted = true
	var merged any
	defer func() {
		clear(s.effects)
		s.effects = nil
		clear(s.resources)
		s.resources = nil
	}()
	for _, eff := range slices.Backward(s.effects) {
		if eff != nil {
			merged = mergePanic(merged, callRecover(eff.dispose))
		}
	}
	for _, r := range slices.Backward(s.resources) {
		if r != nil {
			merged = mergePanic(merged, callRecover(r.dispose))
		}
	}
	if u, ok := s.comp.(Unmounter); ok {
		merged = mergePanic(merged, callRecover(u.OnUnmount))
	}
	if merged != nil {
		panic(merged)
	}
}

func (s *componentSlot) discard() {
	if s == nil || s.mounted || s.discarded {
		return
	}
	s.dead.Store(true)
	s.discarded = true
	var merged any
	defer func() {
		clear(s.effects)
		s.effects = nil
		clear(s.resources)
		s.resources = nil
	}()
	for _, eff := range s.effects {
		if eff != nil {
			eff.disposed = true
		}
	}
	for _, r := range slices.Backward(s.resources) {
		if d, ok := r.(discardableLifecycle); ok && d != nil {
			merged = mergePanic(merged, callRecover(d.discard))
		}
	}
	if merged != nil {
		panic(merged)
	}
}

var (
	_ pendingReaction    = (*effectNode)(nil)
	_ Scope              = (*InitContext)(nil)
	_ Scope              = (*Cx)(nil)
	_ ReadSource[int]    = (*State[int])(nil)
	_ Source[int]        = (*State[int])(nil)
	_ ReadSource[int]    = (*CustomState[int])(nil)
	_ Source[int]        = (*CustomState[int])(nil)
	_ ReadSource[int]    = (*Computed[int])(nil)
	_ Source[int]        = (*Computed[int])(nil)
	_ ReadSource[int]    = (*propsSlot[int])(nil)
	_ Source[int]        = (*propsSlot[int])(nil)
	_ depNode            = (*propsSlot[int])(nil)
	_ Element            = Mounted[Component]{}
	_ mountedElement     = Mounted[Component]{}
	_ nilCheckable       = (*Mounted[Component])(nil)
	_ nonNilValueElement = Mounted[Component]{}
)
