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
	pullFn         func(sink *notifyPass, peekOp string, expectedApp *App) *verifyReadContext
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

func (c *computedCore) depCollectApp(found **App, op string, seen *map[depNode]struct{}) {
	if *seen == nil {
		*seen = make(map[depNode]struct{})
	}
	if _, ok := (*seen)[c]; ok {
		return
	}
	(*seen)[c] = struct{}{}
	if c.ownerApp != nil {
		if *found != nil && *found != c.ownerApp {
			panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
		}
		*found = c.ownerApp
	}
	for _, rec := range c.deps {
		rec.dep.depCollectApp(found, op, seen)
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

func (c *computedCore) depPull(sink *notifyPass, peekOp string, expectedApp *App) *verifyReadContext {
	if c.pullFn != nil {
		return c.pullFn(sink, peekOp, expectedApp)
	}
	return nil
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

func depEdgeApp(dep depNode, op string) *App {
	if owner := dep.depOwner(); owner != nil {
		return owner
	}
	var found *App
	var seen map[depNode]struct{}
	dep.depCollectApp(&found, op, &seen)
	return found
}

func (c *computedCore) depsChanged(sink *notifyPass, peekOp string, expectedApp *App) (changed bool, resolvedApp *App, roVrc *verifyReadContext) {
	c.evaluating = true
	defer func() { c.evaluating = false }()
	for _, rec := range c.deps {
		if vrc := rec.dep.depPull(sink, peekOp, expectedApp); vrc != nil {
			return false, expectedApp, vrc
		}
		if depApp := depEdgeApp(rec.dep, "Computed"); depApp != nil {
			checkOwnerMatch(depApp, expectedApp, "Computed")
			expectedApp = depApp
			if peekOp != "" {
				checkPeekAllowed(expectedApp, peekOp)
				peekOp = ""
			}
			if expectedApp.isVerifyReadOnly() {
				vrc := expectedApp.verifyCtxForReadOnly()
				return false, expectedApp, vrc
			}
		}
		if rec.dep.depVersion() != rec.version {
			return true, expectedApp, nil
		}
	}
	return false, expectedApp, nil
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

func collectGraphApp(deps []depRecord, op string) *App {
	if len(deps) == 0 {
		return nil
	}
	var found *App
	var seen map[depNode]struct{}
	for _, rec := range deps {
		rec.dep.depCollectApp(&found, op, &seen)
	}
	return found
}

func checkGraphOwner(ownerApp *App, deps []depRecord, app *App, op string) *App {
	if app != nil {
		app.checkUIThread(op)
	}
	if ownerApp != nil {
		checkOwnerMatch(ownerApp, app, op)
		return ownerApp
	}
	if len(deps) > 0 {
		if found := collectGraphApp(deps, op); found != nil {
			checkOwnerMatch(found, app, op)
			return found
		}
	}
	return app
}

func resolvePullApp(ownerApp *App, deps []depRecord, expectedApp *App, peekOp, op string) (resolved *App, nextPeekOp string, roVrc *verifyReadContext) {
	if ownerApp != nil {
		checkOwnerMatch(ownerApp, expectedApp, op)
		resolved = ownerApp
	} else if len(deps) > 0 {
		if found := collectGraphApp(deps, op); found != nil {
			checkOwnerMatch(found, expectedApp, op)
			resolved = found
		}
	}
	if resolved == nil && expectedApp != nil {
		expectedApp.checkUIThread(op)
		resolved = expectedApp
	}
	if resolved != nil {
		if peekOp != "" {
			checkPeekAllowed(resolved, peekOp)
			peekOp = ""
		}
		if resolved.isVerifyReadOnly() {
			vrc := resolved.verifyCtxForReadOnly()
			return resolved, peekOp, vrc
		}
	}
	return resolved, peekOp, nil
}

func evalComputed[T any](
	c *computedCore,
	dst *T,
	equal func(a, b T) bool,
	fn func(rc ReadContext) T,
	sink *notifyPass,
	peekOp string,
	expectedApp *App,
) (val T, roVrc *verifyReadContext) {
	if c.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	initialApp := c.ownerApp
	phaseApp := initialApp
	if phaseApp == nil {
		phaseApp = expectedApp
	}
	// Check Peek phase before setting c.evaluating so an expected panic never wedges the node.
	if phaseApp != nil && peekOp != "" {
		checkPeekAllowed(phaseApp, peekOp)
	}
	c.evaluating = true
	nextPeekOp := peekOp
	var prevPhase framePhase
	if phaseApp != nil {
		prevPhase = phaseApp.phase
		phaseApp.phase = phaseComputed
		nextPeekOp = ""
	}
	ctx := computedContext{app: initialApp, expectedApp: expectedApp, sink: sink, peekOp: nextPeekOp}
	succeeded := false
	defer func() {
		ctx.restorePhase()
		c.evaluating = false
		if phaseApp != nil {
			phaseApp.phase = prevPhase
		}
		if !succeeded && !ctx.readOnly {
			c.state = computedDirty
		}
	}()
	next := fn(&ctx)
	if ctx.readOnly {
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
	expectedApp *App,
	cycleMsg string,
	fn func(rc ReadContext) T,
) T {
	var vrcApp *App
	if vrc != nil {
		vrcApp = vrc.app
	}
	if vrcApp == nil {
		vrcApp = expectedApp
	}
	resolved := checkGraphOwner(c.ownerApp, c.deps, vrcApp, "Computed")
	if vrc != nil && vrc.app == nil && resolved != nil {
		prev := vrc.app
		vrc.app = resolved
		defer func() { vrc.app = prev }()
	}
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
	app := resolved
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
	c.core.pullFn = func(sink *notifyPass, peekOp string, expectedApp *App) *verifyReadContext {
		_, roVrc := c.pull(sink, peekOp, expectedApp)
		return roVrc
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

func (c *Computed[T]) pull(sink *notifyPass, peekOp string, expectedApp *App) (T, *verifyReadContext) {
	if c.core.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	resolved, nextPeekOp, roVrc := resolvePullApp(c.core.ownerApp, c.core.deps, expectedApp, peekOp, "Computed")
	if roVrc != nil {
		return c.getReadOnlyWithApp(roVrc, resolved), roVrc
	}
	if resolved != nil {
		expectedApp = resolved
		peekOp = nextPeekOp
	}
	if !c.core.hasValue || c.core.state == computedDirty {
		return evalComputed(&c.core, &c.value, c.equal, c.fn, sink, peekOp, expectedApp)
	}
	if c.core.ownerApp != nil && c.core.state == computedClean && c.core.active && !hasPendingSelectors(c.core.ownerApp, sink) {
		return c.value, nil
	}
	changed, resolvedApp, roVrc := c.core.depsChanged(sink, peekOp, expectedApp)
	if roVrc != nil {
		return c.getReadOnlyWithApp(roVrc, resolvedApp), roVrc
	}
	if resolvedApp != nil {
		expectedApp = resolvedApp
		peekOp = ""
	}
	if changed {
		return evalComputed(&c.core, &c.value, c.equal, c.fn, sink, peekOp, expectedApp)
	}
	c.core.state = computedClean
	return c.value, nil
}

func (c *Computed[T]) pullWithLocalSink(peekOp string) (T, *verifyReadContext) {
	var localSink notifyPass
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	val, roVrc := c.pull(&localSink, peekOp, nil)
	completed = true
	return val, roVrc
}

func (c *Computed[T]) getReadOnly(vrc *verifyReadContext) T {
	return evalReadOnlyWithCache(&c.core, vrc, nil, "core: cycle detected in Computed evaluation", c.fn)
}

func (c *Computed[T]) getReadOnlyWithApp(vrc *verifyReadContext, expectedApp *App) T {
	return evalReadOnlyWithCache(&c.core, vrc, expectedApp, "core: cycle detected in Computed evaluation", c.fn)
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
		resolved := checkGraphOwner(c.core.ownerApp, c.core.deps, app, "Computed.Get")
		if cc, ok := rc.(*computedContext); ok && cc.constraintApp() == nil && resolved != nil {
			cc.capturedApp = resolved
		}
		return c.getReadOnlyWithApp(vrc, resolved)
	}
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if c.core.ownerApp != nil {
			cc.captureApp(c.core.ownerApp, "Computed.Get")
		} else if len(c.core.deps) > 0 {
			if foundApp := collectGraphApp(c.core.deps, "Computed.Get"); foundApp != nil {
				cc.captureApp(foundApp, "Computed.Get")
			}
		}
		if cc.readOnly {
			return c.getReadOnlyWithApp(cc.verifyCtx, cc.constraintApp())
		}
		val, roVrc := c.pull(cc.sink, cc.peekOp, cc.constraintApp())
		if roVrc != nil {
			cc.enterVerifyReadOnly(roVrc)
			return val
		}
		if c.core.ownerApp != nil {
			cc.captureApp(c.core.ownerApp, "Computed.Get")
		} else if len(c.core.deps) > 0 {
			if foundApp := collectGraphApp(c.core.deps, "Computed.Get"); foundApp != nil {
				cc.captureApp(foundApp, "Computed.Get")
			}
		}
		if cc.readOnly {
			return c.getReadOnlyWithApp(cc.verifyCtx, cc.constraintApp())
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
		val, roVrc := c.pull(cc.sink, cc.peekOp, cc.constraintApp())
		if roVrc != nil {
			cc.enterVerifyReadOnly(roVrc)
			return val
		}
		cc.recordRead(&c.core)
		return val
	}
	if c.core.ownerApp != nil && c.core.state == computedClean && c.core.active && c.core.hasValue &&
		!c.core.evaluating && !c.core.ownerApp.isVerifyReadOnly() && !hasPendingSelectors(c.core.ownerApp, nil) {
		if track {
			rc.recordRead(&c.core)
		}
		return c.value
	}
	val, roVrc := c.pullWithLocalSink("")
	if track && roVrc == nil {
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
	if c.core.ownerApp != nil && c.core.state == computedClean && c.core.active && c.core.hasValue &&
		!c.core.evaluating && !hasPendingSelectors(c.core.ownerApp, nil) {
		return c.value
	}
	val, _ := c.pullWithLocalSink("Computed.Peek")
	return val
}
