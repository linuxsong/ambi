package core

import (
	"reflect"
	"slices"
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

// Scope marks valid registration targets for reactive effects and scoped resources.
// Implemented only by *InitContext and post-commit/event *Cx.
type Scope interface {
	registerScopeResource(r scopedLifecycle)
}

// InitContext collects effects and scoped resources during one-time component initialization.
// It intentionally does not implement ReadContext, EnvironmentContext, or FrameClock.
type InitContext struct {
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

type effectNode struct {
	app       *App
	scope     Scope
	env       *envScope
	fn        func(cx *Cx) (cleanup func())
	cleanup   func()
	deps      []depRecord
	state     computedState
	activated bool
	queued    bool
	running   bool
	disposed  bool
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
	n.queued = false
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
	n.queued = false
	n.state = computedClean
	n.clearDeps()
	if n.running {
		return
	}
	if cleanup := n.cleanup; cleanup != nil {
		n.cleanup = nil
		cleanup()
	}
}

func (n *effectNode) clearDeps() {
	for _, rec := range n.deps {
		rec.dep.depUnsubscribe(n)
	}
	clear(n.deps)
	n.deps = n.deps[:0]
}

func (n *effectNode) replaceDeps(next []depRecord) {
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
}

func (n *effectNode) onInvalidate(pass *notifyPass, dirty bool) {
	if n.disposed || n.running {
		return
	}
	pass.addEffect(n, dirty)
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
	effCx := cx.withScope(scope)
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
		if completed {
			return
		}
		if n.disposed {
			n.clearDeps()
			return
		}
		if startedFn {
			n.replaceDeps(recorder.reads)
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
		n.clearDeps()
		if cleanup != nil {
			cleanup()
		}
		return
	}
	n.cleanup = cleanup
	n.replaceDeps(recorder.reads)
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
			n.app.enqueueEffect(n)
			if !n.app.draining && n.app.canFlushNow() {
				n.app.schedulePost()
			}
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

// Effect registers a reactive side effect on scope (*InitContext or post-commit/event *Cx).
// Panics if scope is nil (including typed-nil) or if called during forbidden frame phases.
// A nil fn is a safe no-op returning the zero EffectHandle after phase validation.
func Effect(scope Scope, fn func(cx *Cx) (cleanup func())) EffectHandle {
	if isNilScope(scope) {
		panic("core: Effect requires a non-nil Scope")
	}
	if ic, ok := scope.(*InitContext); ok && ic.sealed {
		panic("core: InitContext has already been sealed")
	}
	if cx, ok := scope.(*Cx); ok && cx.app != nil {
		checkWriteAllowed(cx.app, "Effect")
	}
	if fn == nil {
		return EffectHandle{}
	}
	node := &effectNode{fn: fn}
	if cx, ok := scope.(*Cx); ok {
		node.app = cx.app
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
			cx.app.enqueueEffect(node)
			if !cx.app.draining && cx.app.canFlushNow() {
				cx.app.schedulePost()
			}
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

func (p *propsSlot[P]) readSource(fc FrameClock) P { return p.Get(fc) }

func (p *propsSlot[P]) depOwner() *App { return p.src.ownerApp }

func (p *propsSlot[P]) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	p.src.depValidateOwner(app, op, seen)
}

func (p *propsSlot[P]) depCollectApp(found **App, op string, seen *map[depNode]struct{}) {
	p.src.depCollectApp(found, op, seen)
}

func (p *propsSlot[P]) depBind(app *App, op string) {
	p.src.depBind(app, op)
}

func (p *propsSlot[P]) depAssignOwner(app *App, seen map[depNode]struct{}) {
	p.src.depAssignOwner(app, seen)
}

func (p *propsSlot[P]) depVersion() uint64 { return p.src.version }

func (p *propsSlot[P]) depIsStale() bool { return false }

func (p *propsSlot[P]) depHasDrift(*map[depNode]struct{}, bool) bool { return false }

func (p *propsSlot[P]) depPull(*notifyPass, string, *App, *computedContext) {}

func (p *propsSlot[P]) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc != nil {
		checkOwnerMatch(p.src.ownerApp, requireVerifyReadApp(vrc), "propsSlot")
		if vrc.propsOverrides != nil {
			if ov, ok := vrc.propsOverrides[p]; ok && !equalAnyWithKind(p.cmp, p.value, ov) {
				return p.src.version + 1
			}
		}
	}
	return p.src.version
}

func (p *propsSlot[P]) depSubscribe(sub subscriber) { p.src.depSubscribe(sub) }

func (p *propsSlot[P]) depUnsubscribe(sub subscriber) { p.src.depUnsubscribe(sub) }

func (p *propsSlot[P]) Get(rc ReadContext) P {
	if p == nil {
		var zero P
		return zero
	}
	app, vrc, _, isNil := inspectReadContext(rc)
	if isNil {
		return p.Peek()
	}
	if vrc != nil {
		checkGraphOwner(p.src.ownerApp, nil, app, "propsSlot.Get")
		if vrc.propsOverrides != nil {
			if ov, ok := vrc.propsOverrides[p]; ok {
				if typed, ok := decodeEnvValue[P](ov, isNilInterfaceType[P]()); ok {
					return typed
				}
			}
		}
		return p.value
	}
	readSourceDep(rc, p, "propsSlot.Get")
	return p.value
}

func (p *propsSlot[P]) Peek() P {
	if p == nil {
		var zero P
		return zero
	}
	checkPeekAllowed(p.src.ownerApp, "propsSlot.Peek")
	return p.value
}

func (p *propsSlot[P]) updateInReconcile(next P) bool {
	if p == nil {
		return false
	}
	if equalAnyWithKind(p.cmp, p.value, next) {
		return false
	}
	p.value = next
	p.src.notifyChanged()
	return true
}

// mountedElement is an internal non-generic interface allowing the reconciler
// to manage Mounted[C] values without reflection dispatch.
type mountedElement interface {
	Element
	componentType() reflect.Type
	createSlot() *componentSlot
	applyProps(slot *componentSlot) bool
	applyVerifyProps(slot *componentSlot, vrc *verifyReadContext)
	mountedMeta() (key string, gk GlobalKey, id, scopeID string)
}

// Mounted represents a stateful Component declaration implementing Element with fluent identity modifiers.
type Mounted[C any] struct {
	create            func(ic *InitContext) Component
	updateProps       func(slot any) bool
	updateVerifyProps func(slot any, vrc *verifyReadContext)
	key               string
	globalKey         GlobalKey
	id                string
	scopeID           string
}

func (Mounted[C]) isElement() {}

func (Mounted[C]) isNonNilValueElem() {}

func (m *Mounted[C]) isNilElem() bool { return m == nil }

func (m Mounted[C]) componentType() reflect.Type {
	return reflect.TypeFor[C]()
}

func (m Mounted[C]) createSlot() *componentSlot {
	return newComponentSlot(m)
}

func (m Mounted[C]) applyProps(slot *componentSlot) bool {
	if slot == nil {
		return false
	}
	return slot.updatePropsFromMounted(m.updateProps)
}

func (m Mounted[C]) applyVerifyProps(slot *componentSlot, vrc *verifyReadContext) {
	if slot == nil || vrc == nil || m.updateVerifyProps == nil {
		return
	}
	m.updateVerifyProps(slot.propsSlot, vrc)
}

func (m Mounted[C]) mountedMeta() (key string, gk GlobalKey, id, scopeID string) {
	return m.key, m.globalKey, m.id, m.scopeID
}

// Key returns a copy of m with the explicit key set.
func (m Mounted[C]) Key(key string) Mounted[C] {
	m.key = key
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
		create: func(ic *InitContext) Component {
			slot := newPropsSlot(p)
			ic.propsSlot = slot
			return init(ic, slot)
		},
		updateProps: func(slot any) bool {
			ps, ok := slot.(*propsSlot[P])
			if !ok {
				return false
			}
			return ps.updateInReconcile(p)
		},
		updateVerifyProps: func(slot any, vrc *verifyReadContext) {
			ps, ok := slot.(*propsSlot[P])
			if !ok || ps == nil {
				return
			}
			if vrc.propsOverrides == nil {
				vrc.propsOverrides = make(map[any]any)
			}
			vrc.propsOverrides[ps] = p
		},
	}
}

type componentSlot struct {
	comp      Component
	propsSlot any
	resources []scopedLifecycle
	effects   []*effectNode
	mounted   bool
	unmounted bool
	discarded bool
}

func (s *componentSlot) registerScopeResource(r scopedLifecycle) {
	if r == nil {
		return
	}
	if s == nil || s.unmounted || s.discarded {
		if eff, ok := r.(*effectNode); ok {
			eff.disposed = true
		}
		return
	}
	if eff, ok := r.(*effectNode); ok {
		s.effects = append(s.effects, eff)
		return
	}
	s.resources = append(s.resources, r)
}

func newComponentSlot[C any](m Mounted[C]) *componentSlot {
	ic := &InitContext{}
	defer func() { ic.sealed = true }()
	comp := m.create(ic)
	return &componentSlot{
		comp:      comp,
		propsSlot: ic.propsSlot,
		resources: ic.resources,
		effects:   ic.effects,
	}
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
	initEffects := s.effects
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
	s.mounted = false
	s.unmounted = true
	for _, eff := range slices.Backward(s.effects) {
		eff.dispose()
	}
	for _, r := range slices.Backward(s.resources) {
		r.dispose()
	}
	if u, ok := s.comp.(Unmounter); ok {
		u.OnUnmount()
	}
	clear(s.effects)
	s.effects = nil
	clear(s.resources)
	s.resources = nil
}

func (s *componentSlot) discard() {
	if s == nil || s.mounted || s.discarded {
		return
	}
	s.discarded = true
	for _, eff := range s.effects {
		eff.disposed = true
	}
	clear(s.effects)
	s.effects = nil
	clear(s.resources)
	s.resources = nil
}

var (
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
