package core

type computedState uint8

const (
	computedClean computedState = iota
	computedCheck
	computedDirty
)

var verifyInProgressSentinel = new(struct{})

type computedCore struct {
	ownerApp       *App
	version        uint64
	lastNotifyPass uint64
	subs           subList
	state          computedState
	active         bool
	evaluating     bool
	hasValue       bool
	selfSub        subscriber
	deps           []depRecord
	pullFn         func(sink *notifyPass)
	peekVersionRO  func(vrc *verifyReadContext) uint64
}

func (c *computedCore) sub() subscriber {
	if c.selfSub != nil {
		return c.selfSub
	}
	return c
}

func (c *computedCore) depOwner() *App { return c.ownerApp }

func (c *computedCore) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	if _, ok := seen[c]; ok {
		return
	}
	seen[c] = struct{}{}
	checkOwnerMatch(c.ownerApp, app, op)
	for _, rec := range c.deps {
		rec.dep.depValidateOwner(app, op, seen)
	}
}

func (c *computedCore) depAssignOwner(app *App, seen map[depNode]struct{}) {
	if _, ok := seen[c]; ok {
		return
	}
	seen[c] = struct{}{}
	if c.ownerApp == nil {
		c.ownerApp = app
	}
	for _, rec := range c.deps {
		rec.dep.depAssignOwner(app, seen)
	}
}

func (c *computedCore) depBind(app *App, op string) {
	if app == nil {
		return
	}
	if c.ownerApp == app {
		app.checkUIThread(op)
		return
	}
	if c.ownerApp != nil {
		checkOwnerMatch(c.ownerApp, app, op)
		return
	}
	app.checkUIThread(op)
	seen := make(map[depNode]struct{})
	c.depValidateOwner(app, op, seen)
	clear(seen)
	c.depAssignOwner(app, seen)
}

func (c *computedCore) depVersion() uint64 { return c.version }

func (c *computedCore) depIsStale() bool { return c.state != computedClean || !c.hasValue }

func (c *computedCore) depPull(sink *notifyPass) {
	if c.pullFn != nil {
		c.pullFn(sink)
	}
}

func (c *computedCore) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if c.peekVersionRO != nil {
		return c.peekVersionRO(vrc)
	}
	return c.version
}

func (c *computedCore) depSubscribe(sub subscriber) {
	wasEmpty := c.subs.len() == 0
	c.subs.add(sub)
	if wasEmpty && c.subs.len() == 1 {
		c.activate()
	}
}

func (c *computedCore) depUnsubscribe(sub subscriber) {
	wasNonEmpty := c.subs.len() > 0
	c.subs.remove(sub)
	if wasNonEmpty && c.subs.len() == 0 {
		c.deactivate()
	}
}

func (c *computedCore) activate() {
	if c.active {
		return
	}
	c.active = true
	sub := c.sub()
	for _, rec := range c.deps {
		rec.dep.depSubscribe(sub)
		if (rec.dep.depVersion() != rec.version || rec.dep.depIsStale()) && c.state == computedClean {
			c.state = computedCheck
		}
	}
}

func (c *computedCore) deactivate() {
	if !c.active {
		return
	}
	c.active = false
	sub := c.sub()
	for _, rec := range c.deps {
		rec.dep.depUnsubscribe(sub)
	}
}

func (c *computedCore) onInvalidate(pass *notifyPass, dirty bool) {
	prev := c.state
	if dirty {
		c.state = computedDirty
	} else if prev == computedClean {
		c.state = computedCheck
	}
	if pass.id != 0 && c.lastNotifyPass == pass.id && (prev == computedDirty || (!dirty && prev == computedCheck)) {
		return
	}
	c.lastNotifyPass = pass.id
	c.subs.notify(pass, false)
}

func (c *computedCore) depsChanged(sink *notifyPass) bool {
	c.evaluating = true
	defer func() { c.evaluating = false }()
	for _, rec := range c.deps {
		rec.dep.depPull(sink)
		if rec.dep.depVersion() != rec.version {
			return true
		}
	}
	return false
}

func (c *computedCore) replaceDeps(next []depRecord) {
	if !c.active {
		clear(c.deps)
		c.deps = next
		return
	}
	sub := c.sub()
	oldDeps := c.deps
	for _, oldRec := range oldDeps {
		if !containsDep(next, oldRec.dep) {
			oldRec.dep.depUnsubscribe(sub)
		}
	}
	for _, newRec := range next {
		if !containsDep(oldDeps, newRec.dep) {
			newRec.dep.depSubscribe(sub)
		}
	}
	clear(oldDeps)
	c.deps = next
}

func containsDep(recs []depRecord, target depNode) bool {
	for _, rec := range recs {
		if rec.dep == target {
			return true
		}
	}
	return false
}

func validateAndBindWithDeps(host depNode, deps []depRecord, app *App, op string) {
	if app == nil {
		return
	}
	seen := make(map[depNode]struct{})
	host.depValidateOwner(app, op, seen)
	for _, rec := range deps {
		rec.dep.depValidateOwner(app, op, seen)
	}
	clear(seen)
	host.depAssignOwner(app, seen)
	for _, rec := range deps {
		rec.dep.depAssignOwner(app, seen)
	}
}

func findVerifyReadOnlyApp(deps []depRecord, seen map[depNode]struct{}) *App {
	for _, rec := range deps {
		owner := rec.dep.depOwner()
		if owner != nil {
			if owner.isVerifyReadOnly() {
				return owner
			}
			continue
		}
		if seen == nil {
			seen = make(map[depNode]struct{})
		}
		if _, visited := seen[rec.dep]; visited {
			continue
		}
		seen[rec.dep] = struct{}{}
		switch node := rec.dep.(type) {
		case *computedCore:
			if app := findVerifyReadOnlyApp(node.deps, seen); app != nil {
				return app
			}
		case *ReadTracker:
			if app := findVerifyReadOnlyApp(node.deps, seen); app != nil {
				return app
			}
		default:
		}
	}
	return nil
}

func evalComputed[T any](
	c *computedCore,
	dst *T,
	equal func(a, b T) bool,
	fn func(rc ReadContext) T,
	sink *notifyPass,
	peekOp string,
) (val T, roVrc *verifyReadContext) {
	if c.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	c.evaluating = true
	initialApp := c.ownerApp
	var prevPhase framePhase
	if initialApp != nil {
		prevPhase = initialApp.phase
		initialApp.phase = phaseComputed
	}
	succeeded := false
	roCapture := false
	defer func() {
		c.evaluating = false
		if initialApp != nil {
			initialApp.phase = prevPhase
		}
		if !succeeded && !roCapture {
			c.state = computedDirty
		}
	}()
	ctx := computedContext{app: initialApp, sink: sink, peekOp: peekOp}
	defer ctx.restorePhase()
	next := fn(&ctx)
	if ctx.readOnly {
		roCapture = true
		return next, ctx.verifyCtx
	}
	if ctx.capturedApp != nil {
		validateAndBindWithDeps(c, ctx.recorder.reads, ctx.capturedApp, "Computed")
	}
	changed := !c.hasValue || !equal(*dst, next)
	*dst = next
	c.replaceDeps(ctx.recorder.reads)
	if changed {
		c.version++
	}
	c.hasValue = true
	c.state = computedClean
	succeeded = true
	return *dst, nil
}

func evalReadOnlyWithCache[T any](
	c *computedCore,
	vrc *verifyReadContext,
	cycleMsg string,
	fn func(rc ReadContext) T,
) T {
	if vrc.checks == nil {
		vrc.checks = make(map[depNode]any)
	}
	if cached, ok := vrc.checks[c]; ok {
		if cached == verifyInProgressSentinel {
			panic(cycleMsg)
		}
		if ptr, ok := cached.(*T); ok {
			return *ptr
		}
	}
	vrc.checks[c] = verifyInProgressSentinel
	defer func() {
		if vrc.checks[c] == verifyInProgressSentinel {
			delete(vrc.checks, c)
		}
	}()
	app := vrc.app
	if app == nil {
		app = c.ownerApp
	}
	if app != nil {
		prevPhase := app.phase
		prevVRC := app.verifyCtx
		app.phase = phaseComputed
		app.verifyCtx = vrc
		defer func() {
			app.phase = prevPhase
			app.verifyCtx = prevVRC
		}()
	}
	ctx := computedContext{app: app, readOnly: true, verifyCtx: vrc}
	val := fn(&ctx)
	vrc.checks[c] = &val
	return val
}

// Computed caches a lazily evaluated, glitch-free reactive derivation with
// 3-state Clean/Check/Dirty verification and Hot/Cold unsubscription.
type Computed[T any] struct {
	core  computedCore
	fn    func(rc ReadContext) T
	equal func(a, b T) bool
	value T
}

// NewComputed creates a Computed derivation using 5-tier safe equality for T.
// Panics if fn is nil.
func NewComputed[T comparable](fn func(rc ReadContext) T) *Computed[T] {
	if fn == nil {
		panic("core: NewComputed requires a non-nil function")
	}
	cmp := classifyCmpKind[T]()
	return newComputedWithEqual(fn, func(a, b T) bool {
		return equalWithKind(cmp, a, b)
	})
}

// NewCustomComputed creates a Computed derivation with a caller-supplied equality predicate.
// Panics if fn or equal is nil.
func NewCustomComputed[T any](equal func(a, b T) bool, fn func(rc ReadContext) T) *Computed[T] {
	if fn == nil {
		panic("core: NewCustomComputed requires a non-nil function")
	}
	if equal == nil {
		panic("core: NewCustomComputed requires a non-nil equal function")
	}
	return newComputedWithEqual(fn, equal)
}

func newComputedWithEqual[T any](fn func(rc ReadContext) T, equal func(a, b T) bool) *Computed[T] {
	c := &Computed[T]{
		fn:    fn,
		equal: equal,
	}
	c.core.pullFn = func(sink *notifyPass) {
		_, _ = c.pull(sink, "")
	}
	c.core.peekVersionRO = func(vrc *verifyReadContext) uint64 {
		next := c.getReadOnly(vrc)
		if !c.core.hasValue || !c.equal(c.value, next) {
			return c.core.version + 1
		}
		return c.core.version
	}
	return c
}

func (c *Computed[T]) isNilSource() bool { return c == nil }

func (c *Computed[T]) readSource(fc FrameClock) T { return c.Get(fc) }

func (c *Computed[T]) pull(sink *notifyPass, peekOp string) (T, *verifyReadContext) {
	if c.core.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	if c.core.ownerApp != nil && c.core.ownerApp.isVerifyReadOnly() {
		vrc := c.core.ownerApp.verifyCtxForReadOnly()
		return c.getReadOnly(vrc), vrc
	}
	if c.core.ownerApp == nil && len(c.core.deps) > 0 {
		if roApp := findVerifyReadOnlyApp(c.core.deps, nil); roApp != nil {
			vrc := roApp.verifyCtxForReadOnly()
			return c.getReadOnly(vrc), vrc
		}
	}
	if !c.core.hasValue || c.core.state == computedDirty {
		return evalComputed(&c.core, &c.value, c.equal, c.fn, sink, peekOp)
	}
	if c.core.state == computedClean && c.core.active {
		return c.value, nil
	}
	if c.core.depsChanged(sink) {
		return evalComputed(&c.core, &c.value, c.equal, c.fn, sink, peekOp)
	}
	c.core.state = computedClean
	return c.value, nil
}

func (c *Computed[T]) getReadOnly(vrc *verifyReadContext) T {
	return evalReadOnlyWithCache(&c.core, vrc, "core: cycle detected in Computed evaluation", c.fn)
}

// Get returns the up-to-date computed value and subscribes rc when rc tracks dependencies.
// Passing nil delegates to Peek.
func (c *Computed[T]) Get(rc ReadContext) T {
	if c == nil {
		var zero T
		return zero
	}
	app, vrc, track, isNil := inspectReadContext(rc)
	if isNil {
		return c.Peek()
	}
	if vrc != nil {
		checkOwnerMatch(c.core.ownerApp, app, "Computed.Get")
		return c.getReadOnly(vrc)
	}
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if c.core.ownerApp != nil {
			cc.captureApp(c.core.ownerApp, "Computed.Get")
		}
		if cc.readOnly {
			return c.getReadOnly(cc.verifyCtx)
		}
		val, roVrc := c.pull(cc.sink, cc.peekOp)
		if roVrc != nil {
			cc.enterVerifyReadOnly(roVrc)
			return val
		}
		if c.core.ownerApp != nil {
			cc.captureApp(c.core.ownerApp, "Computed.Get")
			if cc.readOnly {
				return c.getReadOnly(cc.verifyCtx)
			}
		}
		cc.recordRead(&c.core)
		return val
	}
	if track && app != nil {
		c.core.depBind(app, "Computed.Get")
	} else {
		checkOwnerMatch(c.core.ownerApp, app, "Computed.Get")
	}
	if cc, ok := rc.(*computedContext); ok {
		val, roVrc := c.pull(cc.sink, cc.peekOp)
		if roVrc != nil {
			cc.enterVerifyReadOnly(roVrc)
			return val
		}
		cc.recordRead(&c.core)
		return val
	}
	if c.core.state == computedClean && c.core.active && c.core.hasValue && !c.core.evaluating &&
		(c.core.ownerApp == nil || !c.core.ownerApp.isVerifyReadOnly()) {
		if track {
			rc.recordRead(&c.core)
		}
		return c.value
	}
	var localSink notifyPass
	val, _ := c.pull(&localSink, "")
	if localSink.hasPending() {
		localSink.flush()
	}
	if track {
		rc.recordRead(&c.core)
	}
	return val
}

// Peek refreshes c if cold or stale and returns the latest consistent value without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (c *Computed[T]) Peek() T {
	if c == nil {
		var zero T
		return zero
	}
	checkPeekAllowed(c.core.ownerApp, "Computed.Peek")
	if c.core.ownerApp != nil && c.core.ownerApp.isVerifyReadOnly() {
		return c.getReadOnly(c.core.ownerApp.verifyCtxForReadOnly())
	}
	if c.core.state == computedClean && c.core.active && c.core.hasValue && !c.core.evaluating {
		return c.value
	}
	var localSink notifyPass
	val, _ := c.pull(&localSink, "Computed.Peek")
	if localSink.hasPending() {
		localSink.flush()
	}
	return val
}
