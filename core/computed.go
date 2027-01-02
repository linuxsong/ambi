package core

import "slices"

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
	pullFn         func(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext)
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
		if tx := app.activeTx(); tx != nil {
			tx.recordComputedState(c)
		}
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

func (c *computedCore) depHasDrift(seen *map[depNode]struct{}, walkActive bool) bool {
	if c.depIsStale() {
		return true
	}
	if *seen == nil {
		*seen = make(map[depNode]struct{})
	}
	if _, ok := (*seen)[c]; ok {
		return false
	}
	(*seen)[c] = struct{}{}
	if !c.active || walkActive {
		return depsHaveDrift(c.deps, seen, walkActive)
	}
	return false
}

func depsHaveDrift(deps []depRecord, seen *map[depNode]struct{}, walkActive bool) bool {
	for _, rec := range deps {
		if rec.dep.depVersion() != rec.version || rec.dep.depHasDrift(seen, walkActive) {
			return true
		}
	}
	return false
}

func (c *computedCore) depPull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
	if c.pullFn != nil {
		c.pullFn(sink, peekOp, expectedApp, parent)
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
	if pass != nil && pass.unwindRollback {
		prev := c.state
		if prev == computedClean {
			c.state = computedCheck
		}
		if pass.id != 0 && c.lastNotifyPass == pass.id && prev != computedClean {
			return
		}
		c.lastNotifyPass = pass.id
		c.subs.notify(pass, false)
		return
	}
	if tx := c.ownerApp.activeTx(); tx != nil {
		tx.recordComputedState(c)
	}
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

func checkWritablePhaseApp(ownerApp, expectedApp *App, op string) {
	phaseApp := ownerApp
	if phaseApp == nil {
		phaseApp = expectedApp
	}
	if phaseApp == nil {
		return
	}
	phaseApp.checkUIThread(op)
	checkNotDisposing(phaseApp, op)
	if phaseApp.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
}

func (c *computedCore) depsChanged(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) (changed bool, resolvedApp *App) {
	checkWritablePhaseApp(c.ownerApp, expectedApp, "Computed")
	c.evaluating = true
	defer func() { c.evaluating = false }()
	childPeek := peekOp
	if parent != nil {
		childPeek = ""
	}
	for _, rec := range c.deps {
		rec.dep.depPull(sink, childPeek, expectedApp, parent)
		if depApp := depEdgeApp(rec.dep, "Computed"); depApp != nil {
			checkOwnerMatch(depApp, expectedApp, "Computed")
			expectedApp = depApp
			if parent != nil {
				parent.captureApp(depApp, "Computed")
				peekOp = ""
				childPeek = ""
			} else if peekOp != "" {
				checkPeekAllowed(expectedApp, peekOp)
				peekOp = ""
				childPeek = ""
			}
			if expectedApp.isVerifyReadOnly() {
				panic(lifecyclePhaseError{op: "Computed", phase: phaseVerifyReadOnly.String()})
			}
		}
		if rec.dep.depVersion() != rec.version {
			return true, expectedApp
		}
	}
	return false, expectedApp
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

func resolvePullApp(ownerApp *App, deps []depRecord, expectedApp *App, peekOp, op string, parent *computedContext) (resolved *App, nextPeekOp string) {
	var nodeApp *App
	if ownerApp != nil {
		checkOwnerMatch(ownerApp, expectedApp, op)
		nodeApp = ownerApp
	} else if len(deps) > 0 {
		if found := collectGraphApp(deps, op); found != nil {
			checkOwnerMatch(found, expectedApp, op)
			nodeApp = found
		}
	}
	if nodeApp != nil && parent != nil {
		parent.captureApp(nodeApp, op)
	}
	resolved = nodeApp
	if resolved == nil && expectedApp != nil {
		expectedApp.checkUIThread(op)
		resolved = expectedApp
	}
	if resolved != nil {
		checkNotDisposing(resolved, op)
	}
	if resolved != nil && parent == nil && peekOp != "" {
		checkPeekAllowed(resolved, peekOp)
		peekOp = ""
	}
	if resolved != nil && resolved.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
	return resolved, peekOp
}

func evalComputed[T any](
	c *computedCore,
	dst *T,
	equal func(a, b T) bool,
	fn func(rc ReadContext) T,
	sink *notifyPass,
	peekOp string,
	expectedApp *App,
	parent *computedContext,
) T {
	if c.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	initialApp := c.ownerApp
	phaseApp := initialApp
	if phaseApp == nil {
		phaseApp = expectedApp
	}
	nextPeekOp := peekOp
	if phaseApp != nil {
		phaseApp.checkUIThread("Computed")
		if parent == nil && nextPeekOp != "" {
			// Check Peek phase before setting c.evaluating so an expected panic never wedges the node.
			checkPeekAllowed(phaseApp, nextPeekOp)
			nextPeekOp = ""
		}
		if phaseApp.isVerifyReadOnly() {
			panic(lifecyclePhaseError{op: "Computed", phase: phaseVerifyReadOnly.String()})
		}
	}
	if parent != nil {
		nextPeekOp = ""
	}
	preVal := *dst
	preOwnerApp := c.ownerApp
	preState := c.state
	preHasValue := c.hasValue
	preVersion := c.version
	recordedTx := false
	var preDeps []depRecord
	if tx := activeTxForApp(phaseApp); tx != nil {
		if tx.needsComputedValSnap(c) {
			tx.recordComputedVal(c, preOwnerApp, preState, preHasValue, preVersion, c.deps, func() {
				*dst = preVal
			})
		}
		recordedTx = true
	} else if len(c.deps) > 0 {
		preDeps = slices.Clone(c.deps)
	}
	c.evaluating = true
	ctx := computedContext{app: initialApp, expectedApp: expectedApp, parent: parent, sink: sink, peekOp: nextPeekOp}
	defer ctx.popActiveApp()
	ctx.begin(phaseApp)
	succeeded := false
	defer func() {
		c.evaluating = false
		if !succeeded {
			if !recordedTx {
				if tx := ctx.capturedApp.activeTx(); tx != nil {
					if tx.needsComputedValSnap(c) {
						tx.recordComputedVal(c, preOwnerApp, preState, preHasValue, preVersion, preDeps, func() {
							*dst = preVal
						})
					}
					recordedTx = true
				}
			}
			if recordedTx {
				c.state = preState
			} else {
				c.state = computedDirty
			}
		}
		ctx.finish(succeeded)
	}()
	next := fn(&ctx)
	if !recordedTx {
		if tx := ctx.capturedApp.activeTx(); tx != nil {
			if tx.needsComputedValSnap(c) {
				tx.recordComputedVal(c, preOwnerApp, preState, preHasValue, preVersion, preDeps, func() {
					*dst = preVal
				})
			}
			recordedTx = true
		}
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
	return *dst
}

func evalReadOnlyWithCache[T any](
	c *computedCore,
	vrc *verifyReadContext,
	cycleMsg string,
	fn func(rc ReadContext) T,
) T {
	vrcApp := requireVerifyReadApp(vrc)
	resolved := checkGraphOwner(c.ownerApp, c.deps, vrcApp, "Computed")
	if c.evaluating {
		panic(cycleMsg)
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
	ctx := computedContext{app: resolved, readOnly: true, verifyCtx: vrc}
	defer ctx.popActiveApp()
	ctx.begin(resolved)
	defer func() {
		if vrc.checks[c] == verifyInProgressSentinel {
			delete(vrc.checks, c)
		}
		ctx.releaseGuard()
	}()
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
	c.core.pullFn = func(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
		_ = c.pull(sink, peekOp, expectedApp, parent)
	}
	c.core.peekVersionRO = func(vrc *verifyReadContext) uint64 {
		next := c.getReadOnly(vrc)
		if !c.core.hasValue {
			return c.core.version + 1
		}
		tok := pushActiveUIApp(requireVerifyReadApp(vrc))
		defer popActiveUIApp(tok)
		if !c.equal(c.value, next) {
			return c.core.version + 1
		}
		return c.core.version
	}
	return c
}

func (c *Computed[T]) isNilSource() bool { return c == nil }

func (c *Computed[T]) readSource(fc FrameClock) T { return c.Get(fc) }

func (c *Computed[T]) pull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) T {
	if c.core.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	resolved, nextPeekOp := resolvePullApp(c.core.ownerApp, c.core.deps, expectedApp, peekOp, "Computed", parent)
	if resolved != nil {
		expectedApp = resolved
		peekOp = nextPeekOp
	}
	if !c.core.hasValue || c.core.state == computedDirty {
		return evalComputed(&c.core, &c.value, c.equal, c.fn, sink, peekOp, expectedApp, parent)
	}
	if c.core.ownerApp != nil && c.core.state == computedClean && c.core.active && !hasPendingSelectors(c.core.ownerApp, sink) {
		return c.value
	}
	changed, resolvedApp := c.core.depsChanged(sink, peekOp, expectedApp, parent)
	if resolvedApp != nil {
		expectedApp = resolvedApp
		peekOp = ""
	}
	if changed {
		return evalComputed(&c.core, &c.value, c.equal, c.fn, sink, peekOp, expectedApp, parent)
	}
	if c.core.state != computedClean {
		if tx := activeTxForApp(c.core.ownerApp); tx != nil {
			tx.recordComputedState(&c.core)
		}
		c.core.state = computedClean
	}
	return c.value
}

func (c *Computed[T]) pullWithLocalSink(peekOp string) T {
	var localSink notifyPass
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	val := c.pull(&localSink, peekOp, nil, nil)
	completed = true
	return val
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
	checkReadAllowed(rc, "Computed.Get")
	app, vrc, track, isNil, expired := inspectReadContext(rc)
	if isNil {
		return c.Peek()
	}
	checkNotDisposing(c.core.ownerApp, "Computed.Get")
	if expired && vrc == nil {
		nodeApp := checkGraphOwner(c.core.ownerApp, c.core.deps, app, "Computed.Get")
		checkNotDisposing(nodeApp, "Computed.Get")
		vrc = resolveExpiredAppVRC(nodeApp)
	}
	if vrc != nil {
		nodeApp := checkGraphOwner(c.core.ownerApp, c.core.deps, app, "Computed.Get")
		checkNotDisposing(nodeApp, "Computed.Get")
		val := c.getReadOnly(vrc)
		if rec := verifyShadowRecorder(rc); rec != nil {
			rec.recordWithVersion(&c.core, c.core.depPeekVersionReadOnly(vrc))
		}
		return val
	}
	checkWritableComputedContext(rc, "Computed.Get")
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		captureNodeApp(cc, c.core.ownerApp, c.core.deps, "Computed.Get")
		val := c.pull(cc.sink, "", cc.constraintApp(), cc)
		captureNodeApp(cc, c.core.ownerApp, c.core.deps, "Computed.Get")
		cc.recordRead(&c.core)
		return val
	}
	if app == nil {
		if nodeApp := checkGraphOwner(c.core.ownerApp, c.core.deps, nil, "Computed.Get"); nodeApp != nil {
			checkNotDisposing(nodeApp, "Computed.Get")
			if nodeApp.isVerifyReadOnly() {
				return c.getReadOnly(nodeApp.verifyCtxForReadOnly())
			}
		}
	}
	if track && app != nil {
		c.core.depBind(app, "Computed.Get")
	} else {
		checkOwnerMatch(c.core.ownerApp, app, "Computed.Get")
	}
	if cc, ok := rc.(*computedContext); ok {
		val := c.pull(cc.sink, "", cc.constraintApp(), cc)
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
	val := c.pullWithLocalSink("")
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
	nodeApp := checkGraphOwner(c.core.ownerApp, c.core.deps, nil, "Computed.Peek")
	checkPeekAllowed(nodeApp, "Computed.Peek")
	if nodeApp != nil && nodeApp.isVerifyReadOnly() {
		return c.getReadOnly(nodeApp.verifyCtxForReadOnly())
	}
	if c.core.ownerApp != nil && c.core.state == computedClean && c.core.active && c.core.hasValue &&
		!c.core.evaluating && !hasPendingSelectors(c.core.ownerApp, nil) {
		return c.value
	}
	return c.pullWithLocalSink("Computed.Peek")
}
