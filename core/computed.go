package core

import (
	"math"
	"reflect"
)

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
	computeFn      func(rc *computedContext) (changed bool)
	commitFn       func()
	discardFn      func()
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
	seenBind := make(map[depNode]struct{})
	c.depAssignOwner(app, seenBind)
}

func (c *computedCore) depVersion() uint64 { return c.version }

func (c *computedCore) depIsStale() bool { return c.state != computedClean || !c.hasValue }

func (c *computedCore) depPull() { c.pull() }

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

func (c *computedCore) pull() (roVal any, readOnly bool) {
	if c.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	if !c.hasValue || c.state == computedDirty {
		return c.evaluate()
	}
	if c.state == computedClean && c.active {
		return nil, false
	}
	if c.depsChanged() {
		return c.evaluate()
	}
	c.state = computedClean
	return nil, false
}

func (c *computedCore) depsChanged() bool {
	c.evaluating = true
	defer func() { c.evaluating = false }()
	for _, rec := range c.deps {
		rec.dep.depPull()
		if rec.dep.depVersion() != rec.version {
			return true
		}
	}
	return false
}

func (c *computedCore) evaluate() (roVal any, readOnly bool) {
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
			if c.discardFn != nil {
				c.discardFn()
			}
		}
	}()
	ctx := computedContext{app: initialApp}
	defer ctx.restorePhase()
	changed := c.computeFn(&ctx)
	if ctx.readOnly {
		roCapture = true
		if c.discardFn != nil {
			c.discardFn()
		}
		return ctx.roValue, true
	}
	if ctx.capturedApp != nil {
		validateAndBindWithDeps(c, ctx.recorder.reads, ctx.capturedApp, "Computed")
	}
	if c.commitFn != nil {
		c.commitFn()
	}
	c.replaceDeps(ctx.recorder.reads)
	if changed {
		c.version++
	}
	c.hasValue = true
	c.state = computedClean
	succeeded = true
	return nil, false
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
	seenBind := make(map[depNode]struct{})
	host.depAssignOwner(app, seenBind)
	for _, rec := range deps {
		rec.dep.depAssignOwner(app, seenBind)
	}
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

// Computed caches a lazily evaluated, glitch-free reactive derivation with
// 3-state Clean/Check/Dirty verification and Hot/Cold unsubscription.
type Computed[T any] struct {
	core         computedCore
	fn           func(rc ReadContext) T
	equal        func(a, b T) bool
	value        T
	pendingValue T
	hasPending   bool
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
	c.core.computeFn = func(rc *computedContext) bool {
		next := c.fn(rc)
		if rc.readOnly {
			rc.roValue = next
			return false
		}
		c.pendingValue = next
		c.hasPending = true
		if c.core.hasValue && c.equal(c.value, next) {
			return false
		}
		return true
	}
	c.core.commitFn = func() {
		if c.hasPending {
			c.value = c.pendingValue
			var zero T
			c.pendingValue = zero
			c.hasPending = false
		}
	}
	c.core.discardFn = func() {
		var zero T
		c.pendingValue = zero
		c.hasPending = false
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

func (c *Computed[T]) getReadOnly(vrc *verifyReadContext) T {
	if vrc.checks == nil {
		vrc.checks = make(map[depNode]any)
	}
	if cached, ok := vrc.checks[&c.core]; ok {
		if cached == verifyInProgressSentinel {
			panic("core: cycle detected in Computed evaluation")
		}
		if ptr, ok := cached.(*T); ok {
			return *ptr
		}
	}
	vrc.checks[&c.core] = verifyInProgressSentinel
	defer func() {
		if vrc.checks[&c.core] == verifyInProgressSentinel {
			delete(vrc.checks, &c.core)
		}
	}()
	app := vrc.app
	if app == nil {
		app = c.core.ownerApp
	}
	var prevPhase framePhase
	if app != nil {
		prevPhase = app.phase
		app.phase = phaseComputed
		defer func() { app.phase = prevPhase }()
	}
	ctx := computedContext{app: app, readOnly: true, verifyCtx: vrc}
	val := c.fn(&ctx)
	vrc.checks[&c.core] = &val
	return val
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
		roVal, ro := c.core.pull()
		if ro {
			cc.readOnly = true
			if v, ok := roVal.(T); ok {
				return v
			}
		}
		if c.core.ownerApp != nil {
			cc.captureApp(c.core.ownerApp, "Computed.Get")
			if cc.readOnly {
				return c.getReadOnly(cc.verifyCtx)
			}
		}
		cc.recordRead(&c.core)
		return c.value
	}
	if track && app != nil {
		c.core.depBind(app, "Computed.Get")
	} else {
		checkOwnerMatch(c.core.ownerApp, app, "Computed.Get")
	}
	_, _ = c.core.pull()
	if track {
		rc.recordRead(&c.core)
	}
	return c.value
}

// Peek refreshes c if cold or stale and returns the latest consistent value without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (c *Computed[T]) Peek() T {
	if c == nil {
		var zero T
		return zero
	}
	checkPeekAllowed(c.core.ownerApp, "Computed.Peek")
	if c.core.ownerApp != nil && c.core.ownerApp.phase == phaseVerifyReadOnly {
		return c.getReadOnly(&verifyReadContext{app: c.core.ownerApp})
	}
	if roVal, ro := c.core.pull(); ro {
		if v, ok := roVal.(T); ok {
			return v
		}
	}
	return c.value
}

// ReadTracker accumulates reactive dependencies across incremental callback invocations
// without dropping existing edges on delete-only splices.
type ReadTracker struct {
	ownerApp       *App
	version        uint64
	lastNotifyPass uint64
	subs           subList
	state          computedState
	active         bool
	evaluating     bool
	deps           []depRecord
	depIndex       map[depNode]int
}

// NewReadTracker creates an empty ReadTracker.
func NewReadTracker() *ReadTracker {
	return &ReadTracker{}
}

func (t *ReadTracker) depOwner() *App { return t.ownerApp }

func (t *ReadTracker) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	if _, ok := seen[t]; ok {
		return
	}
	seen[t] = struct{}{}
	checkOwnerMatch(t.ownerApp, app, op)
	for _, rec := range t.deps {
		rec.dep.depValidateOwner(app, op, seen)
	}
}

func (t *ReadTracker) depAssignOwner(app *App, seen map[depNode]struct{}) {
	if _, ok := seen[t]; ok {
		return
	}
	seen[t] = struct{}{}
	if t.ownerApp == nil {
		t.ownerApp = app
	}
	for _, rec := range t.deps {
		rec.dep.depAssignOwner(app, seen)
	}
}

func (t *ReadTracker) depBind(app *App, op string) {
	if app == nil {
		return
	}
	if t.ownerApp == app {
		app.checkUIThread(op)
		return
	}
	if t.ownerApp != nil {
		checkOwnerMatch(t.ownerApp, app, op)
		return
	}
	app.checkUIThread(op)
	seen := make(map[depNode]struct{})
	t.depValidateOwner(app, op, seen)
	seenBind := make(map[depNode]struct{})
	t.depAssignOwner(app, seenBind)
}

func (t *ReadTracker) depVersion() uint64 { return t.version }

func (t *ReadTracker) depIsStale() bool { return t.state != computedClean }

func (t *ReadTracker) depPull() { t.pull() }

func (t *ReadTracker) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc.checks == nil {
		vrc.checks = make(map[depNode]any)
	}
	if cached, ok := vrc.checks[t]; ok {
		if cached == verifyInProgressSentinel {
			panic("core: cycle detected in ReadTracker evaluation")
		}
		if ver, ok := cached.(uint64); ok {
			return ver
		}
	}
	vrc.checks[t] = verifyInProgressSentinel
	defer func() {
		if vrc.checks[t] == verifyInProgressSentinel {
			delete(vrc.checks, t)
		}
	}()
	ver := t.version
	for _, rec := range t.deps {
		if rec.dep.depPeekVersionReadOnly(vrc) != rec.version {
			ver = t.version + 1
			break
		}
	}
	vrc.checks[t] = ver
	return ver
}

func (t *ReadTracker) depSubscribe(sub subscriber) {
	wasEmpty := t.subs.len() == 0
	t.subs.add(sub)
	if wasEmpty && t.subs.len() == 1 {
		t.activate()
	}
}

func (t *ReadTracker) depUnsubscribe(sub subscriber) {
	wasNonEmpty := t.subs.len() > 0
	t.subs.remove(sub)
	if wasNonEmpty && t.subs.len() == 0 {
		t.deactivate()
	}
}

func (t *ReadTracker) activate() {
	if t.active {
		return
	}
	t.active = true
	for _, rec := range t.deps {
		rec.dep.depSubscribe(t)
		if (rec.dep.depVersion() != rec.version || rec.dep.depIsStale()) && t.state == computedClean {
			t.state = computedCheck
		}
	}
}

func (t *ReadTracker) deactivate() {
	if !t.active {
		return
	}
	t.active = false
	for _, rec := range t.deps {
		rec.dep.depUnsubscribe(t)
	}
}

func (t *ReadTracker) onInvalidate(pass *notifyPass, dirty bool) {
	prev := t.state
	if dirty {
		t.state = computedDirty
	} else if prev == computedClean {
		t.state = computedCheck
	}
	if pass.id != 0 && t.lastNotifyPass == pass.id && (prev == computedDirty || (!dirty && prev == computedCheck)) {
		return
	}
	t.lastNotifyPass = pass.id
	t.subs.notify(pass, false)
}

func (t *ReadTracker) pull() {
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	if t.state == computedClean && t.active {
		return
	}
	t.evaluating = true
	defer func() { t.evaluating = false }()
	for i := range t.deps {
		t.deps[i].dep.depPull()
	}
	changed := false
	for i := range t.deps {
		curVer := t.deps[i].dep.depVersion()
		if curVer != t.deps[i].version {
			t.deps[i].version = curVer
			changed = true
		}
	}
	if changed {
		t.version++
	}
	t.state = computedClean
}

// Track runs fn under a child ReadContext inheriting parent's ownerApp and verifyReadOnly
// mode (pushing phaseComputed via defer when bound to an App) and unions any observed
// reactive dependencies into the tracker without clearing prior edges.
func (t *ReadTracker) Track(parent ReadContext, fn func(rc ReadContext)) {
	if t == nil || fn == nil {
		return
	}
	app, vrc, track, isNil := inspectReadContext(parent)
	if isNil {
		checkPeekAllowed(t.ownerApp, "ReadTracker.Track")
	}
	targetApp := app
	if targetApp == nil {
		targetApp = t.ownerApp
	}
	readOnly := vrc != nil || (targetApp != nil && targetApp.phase == phaseVerifyReadOnly)
	if readOnly && vrc == nil {
		vrc = &verifyReadContext{app: targetApp}
	}
	if !readOnly && track && app != nil {
		t.depBind(app, "ReadTracker.Track")
	} else {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Track")
	}
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	t.evaluating = true
	var prevPhase framePhase
	if targetApp != nil && !readOnly {
		prevPhase = targetApp.phase
		targetApp.phase = phaseComputed
	}
	defer func() {
		t.evaluating = false
		if targetApp != nil && !readOnly {
			targetApp.phase = prevPhase
		}
	}()
	ctx := computedContext{app: targetApp, readOnly: readOnly, verifyCtx: vrc}
	defer ctx.restorePhase()
	fn(&ctx)
	if readOnly || ctx.readOnly {
		return
	}
	if ctx.capturedApp != nil {
		validateAndBindWithDeps(t, ctx.recorder.reads, ctx.capturedApp, "ReadTracker.Track")
	}
	t.mergeDeps(ctx.recorder.reads)
}

func (t *ReadTracker) mergeDeps(observed []depRecord) {
	for _, rec := range observed {
		if t.hasDep(rec.dep) {
			continue
		}
		if t.depIndex == nil && len(t.deps) >= linearDepCap {
			t.depIndex = make(map[depNode]int, linearDepCap*2)
			for i, existing := range t.deps {
				t.depIndex[existing.dep] = i
			}
		}
		if t.depIndex != nil {
			t.depIndex[rec.dep] = len(t.deps)
		}
		t.deps = append(t.deps, rec)
		if t.active {
			rec.dep.depSubscribe(t)
		}
	}
}

func (t *ReadTracker) hasDep(target depNode) bool {
	if t.depIndex != nil {
		_, ok := t.depIndex[target]
		return ok
	}
	for _, rec := range t.deps {
		if rec.dep == target {
			return true
		}
	}
	return false
}

// Reset clears all accumulated upstream dependencies (unsubscribing them if active)
// and resets dirty state without resetting version or clearing downstream subscribers.
func (t *ReadTracker) Reset() {
	if t == nil {
		return
	}
	if t.ownerApp != nil {
		t.ownerApp.checkUIThread("ReadTracker.Reset")
	}
	if t.active {
		for _, rec := range t.deps {
			rec.dep.depUnsubscribe(t)
		}
	}
	clear(t.deps)
	t.deps = t.deps[:0]
	t.depIndex = nil
	t.state = computedClean
}

// Version subscribes rc to the tracker and returns its monotonic version, which advances
// only when at least one tracked dependency genuinely changes value.
// Safe and side-effect-free under verifyReadContext.
func (t *ReadTracker) Version(rc ReadContext) uint64 {
	if t == nil {
		return 0
	}
	app, vrc, track, isNil := inspectReadContext(rc)
	if isNil {
		checkPeekAllowed(t.ownerApp, "ReadTracker.Version(nil)")
		if t.ownerApp != nil && t.ownerApp.phase == phaseVerifyReadOnly {
			return t.depPeekVersionReadOnly(&verifyReadContext{app: t.ownerApp})
		}
		t.pull()
		return t.version
	}
	if vrc != nil {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Version")
		return t.depPeekVersionReadOnly(vrc)
	}
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if t.ownerApp != nil {
			cc.captureApp(t.ownerApp, "ReadTracker.Version")
		}
		if cc.readOnly {
			return t.depPeekVersionReadOnly(cc.verifyCtx)
		}
		t.pull()
		if t.ownerApp != nil {
			cc.captureApp(t.ownerApp, "ReadTracker.Version")
			if cc.readOnly {
				return t.depPeekVersionReadOnly(cc.verifyCtx)
			}
		}
		cc.recordRead(t)
		return t.version
	}
	if track && app != nil {
		t.depBind(app, "ReadTracker.Version")
	} else {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Version")
	}
	t.pull()
	if track {
		rc.recordRead(t)
	}
	return t.version
}

type selectorCore struct {
	core        computedCore
	queued      bool
	activeSubs  int
	reconcileFn func(pass *notifyPass)
}

func (s *selectorCore) onInvalidate(pass *notifyPass, dirty bool) {
	prev := s.core.state
	if dirty {
		s.core.state = computedDirty
	} else if prev == computedClean {
		s.core.state = computedCheck
	}
	// Only skip re-enqueue when this selector is already queued; a previous
	// panic or depth-limit abort may leave state == computedDirty with queued == false.
	if s.queued && (prev == computedDirty || (!dirty && prev == computedCheck)) {
		return
	}
	pass.addSelector(s)
}

func (s *selectorCore) reconcileAndNotify(pass *notifyPass) {
	if s.reconcileFn != nil {
		s.reconcileFn(pass)
	}
}

type selectorKeyNode[K comparable] struct {
	parent    *Selector[K]
	key       K
	lastMatch bool
	special   bool
	attached  bool
	version   uint64
	subs      subList
	next      *selectorKeyNode[K]
}

func (n *selectorKeyNode[K]) depOwner() *App { return n.parent.sel.core.ownerApp }

func (n *selectorKeyNode[K]) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	n.parent.sel.core.depValidateOwner(app, op, seen)
}

func (n *selectorKeyNode[K]) depAssignOwner(app *App, seen map[depNode]struct{}) {
	n.parent.sel.core.depAssignOwner(app, seen)
}

func (n *selectorKeyNode[K]) depBind(app *App, op string) {
	n.parent.sel.core.depBind(app, op)
}

func (n *selectorKeyNode[K]) depVersion() uint64 { return n.version }

func (n *selectorKeyNode[K]) depIsStale() bool {
	c := &n.parent.sel.core
	return c.state != computedClean || !c.hasValue || equalWithKind(n.parent.cmp, n.parent.activeKey, n.key) != n.lastMatch
}

func (n *selectorKeyNode[K]) depPull() {
	_, ro := n.parent.sel.core.pull()
	if ro {
		return
	}
	n.parent.syncBroadcastAfterPull()
	match := equalWithKind(n.parent.cmp, n.parent.activeKey, n.key)
	if match != n.lastMatch {
		n.lastMatch = match
		n.version++
	}
}

func (n *selectorKeyNode[K]) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	val := n.parent.evalReadOnly(vrc)
	match := equalWithKind(n.parent.cmp, val, n.key)
	if match != n.lastMatch {
		return n.version + 1
	}
	return n.version
}

func (n *selectorKeyNode[K]) depSubscribe(sub subscriber) {
	wasEmpty := n.subs.len() == 0
	n.subs.add(sub)
	if wasEmpty && n.subs.len() == 1 {
		n.parent.attachBucket(n)
	}
}

func (n *selectorKeyNode[K]) depUnsubscribe(sub subscriber) {
	wasNonEmpty := n.subs.len() > 0
	n.subs.remove(sub)
	if wasNonEmpty && n.subs.len() == 0 {
		n.parent.detachBucket(n)
	}
}

// Selector projects a single active key with O(1) fanout across keyed Is(rc, key) readers.
// Keys are guarded by 5-tier cmpKind so NaN never leaks map slots and uncomparable
// dynamic interface keys never panic.
type Selector[K comparable] struct {
	sel            selectorCore
	sourceFn       func(rc ReadContext) K
	cmp            cmpKind
	activeKey      K
	pendingKey     K
	hasPending     bool
	broadcastKey   K
	hasBroadcast   bool
	buckets        map[K]*selectorKeyNode[K]
	nanBucket      *selectorKeyNode[K]
	specialBuckets []*selectorKeyNode[K]
}

// NewSelector creates a Selector driven by source. Panics if source is nil.
func NewSelector[K comparable](source func(rc ReadContext) K) *Selector[K] {
	if source == nil {
		panic("core: NewSelector requires a non-nil source function")
	}
	cmp := classifyCmpKind[K]()
	s := &Selector[K]{
		sourceFn: source,
		cmp:      cmp,
	}
	s.sel.core.selfSub = &s.sel
	s.sel.core.computeFn = func(rc *computedContext) bool {
		next := s.normalizeKey(s.sourceFn(rc))
		if rc.readOnly {
			rc.roValue = next
			return false
		}
		s.pendingKey = next
		s.hasPending = true
		if s.sel.core.hasValue && equalWithKind(s.cmp, s.activeKey, next) {
			return false
		}
		return true
	}
	s.sel.core.commitFn = func() {
		if s.hasPending {
			s.activeKey = s.pendingKey
			var zero K
			s.pendingKey = zero
			s.hasPending = false
		}
	}
	s.sel.core.discardFn = func() {
		var zero K
		s.pendingKey = zero
		s.hasPending = false
	}
	s.sel.reconcileFn = func(pass *notifyPass) {
		s.reconcile(pass)
	}
	return s
}

func (s *Selector[K]) normalizeKey(key K) K {
	switch s.cmp {
	case cmpFloat32, cmpFloat64:
		var zero K
		if key == zero {
			return zero
		}
		return key
	case cmpComplex64:
		if c, ok := any(key).(complex64); ok {
			if res, ok := any(complex(normalizeZeroFloat32(real(c)), normalizeZeroFloat32(imag(c)))).(K); ok {
				return res
			}
		}
		return normalizeNamedComplex[K](key, true)
	case cmpComplex128:
		if c, ok := any(key).(complex128); ok {
			if res, ok := any(complex(normalizeZeroFloat64(real(c)), normalizeZeroFloat64(imag(c)))).(K); ok {
				return res
			}
		}
		return normalizeNamedComplex[K](key, false)
	default:
		return key
	}
}

func normalizeNamedComplex[K comparable](key K, is32 bool) K {
	rv := reflect.ValueOf(key)
	c := rv.Complex()
	negRe := real(c) == 0 && math.Signbit(real(c))
	negIm := imag(c) == 0 && math.Signbit(imag(c))
	if !negRe && !negIm {
		return key
	}
	re, im := normalizeZeroFloat64(real(c)), normalizeZeroFloat64(imag(c))
	if is32 {
		re = float64(normalizeZeroFloat32(float32(re)))
		im = float64(normalizeZeroFloat32(float32(im)))
	}
	dst := reflect.New(rv.Type()).Elem()
	dst.SetComplex(complex(re, im))
	if out, ok := reflect.TypeAssert[K](dst); ok {
		return out
	}
	return key
}

func (s *Selector[K]) classifyKeyBucket(key K) (normalized K, isNaN bool, uncomparable bool) {
	if s.cmp == cmpDirect {
		return key, false, false
	}
	return s.classifyKeyBucketSlow(key)
}

func (s *Selector[K]) classifyKeyBucketSlow(key K) (normalized K, isNaN bool, uncomparable bool) {
	normalized = s.normalizeKey(key)
	switch s.cmp {
	case cmpFloat32, cmpFloat64, cmpComplex64, cmpComplex128, cmpCompositeFloat:
		return normalized, containsNaNComparable(normalized), false
	case cmpInterface:
		isNaN, uncomp := classifyInterfaceKey(normalized)
		return normalized, isNaN, uncomp
	default:
		return normalized, false, false
	}
}

func classifyInterfaceKey[K comparable](key K) (isNaN bool, uncomparable bool) {
	rv := reflect.ValueOf(&key).Elem()
	if !valueDynamicallyComparable(rv) {
		return false, true
	}
	return valueContainsNaN(rv), false
}

func (s *Selector[K]) evalReadOnly(vrc *verifyReadContext) K {
	if vrc.checks == nil {
		vrc.checks = make(map[depNode]any)
	}
	if cached, ok := vrc.checks[&s.sel.core]; ok {
		if cached == verifyInProgressSentinel {
			panic("core: cycle detected in Selector evaluation")
		}
		if ptr, ok := cached.(*K); ok {
			return *ptr
		}
	}
	vrc.checks[&s.sel.core] = verifyInProgressSentinel
	defer func() {
		if vrc.checks[&s.sel.core] == verifyInProgressSentinel {
			delete(vrc.checks, &s.sel.core)
		}
	}()
	app := vrc.app
	if app == nil {
		app = s.sel.core.ownerApp
	}
	if app != nil {
		prevPhase := app.phase
		app.phase = phaseComputed
		defer func() { app.phase = prevPhase }()
	}
	ctx := computedContext{app: app, readOnly: true, verifyCtx: vrc}
	val := s.normalizeKey(s.sourceFn(&ctx))
	vrc.checks[&s.sel.core] = &val
	return val
}

func (s *Selector[K]) syncBroadcastAfterPull() {
	if s.sel.activeSubs == 0 || !s.hasBroadcast {
		s.broadcastKey = s.activeKey
		s.hasBroadcast = true
		return
	}
	if s.sel.queued || equalWithKind(s.cmp, s.broadcastKey, s.activeKey) {
		return
	}
	pass := newNotifyPass(s.sel.core.ownerApp)
	s.reconcile(&pass)
	pass.flush()
}

func (s *Selector[K]) reconcile(pass *notifyPass) {
	if s.sel.activeSubs == 0 {
		return
	}
	if _, ro := s.sel.core.pull(); ro {
		return
	}
	if !s.hasBroadcast {
		s.broadcastKey = s.activeKey
		s.hasBroadcast = true
		return
	}
	if equalWithKind(s.cmp, s.broadcastKey, s.activeKey) {
		return
	}
	oldKey := s.broadcastKey
	newKey := s.activeKey
	s.broadcastKey = newKey
	s.notifyBucketForKey(pass, oldKey, false)
	s.notifyBucketForKey(pass, newKey, true)
}

func (s *Selector[K]) notifyBucketForKey(pass *notifyPass, key K, match bool) {
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return
	}
	var stackBuf [4]*selectorKeyNode[K]
	snap := stackBuf[:0]
	if !isNaN {
		for b := s.buckets[norm]; b != nil; b = b.next {
			snap = append(snap, b)
		}
	} else if s.isScalarFloat() {
		for b := s.nanBucket; b != nil; b = b.next {
			snap = append(snap, b)
		}
	} else {
		for _, b := range s.specialBuckets {
			if equalWithKind(s.cmp, b.key, norm) {
				snap = append(snap, b)
			}
		}
	}
	for _, b := range snap {
		if !b.attached {
			continue
		}
		b.lastMatch = match
		b.version++
		b.subs.notify(pass, true)
	}
}

func (s *Selector[K]) lookupBucketNormalized(norm K, isNaN bool) *selectorKeyNode[K] {
	if !isNaN {
		return s.buckets[norm]
	}
	if s.isScalarFloat() {
		return s.nanBucket
	}
	for _, b := range s.specialBuckets {
		if equalWithKind(s.cmp, b.key, norm) {
			return b
		}
	}
	return nil
}

func (s *Selector[K]) isScalarFloat() bool {
	return s.cmp == cmpFloat32 || s.cmp == cmpFloat64
}

func (s *Selector[K]) getOrCreateBucketNormalized(norm K, isNaN bool) *selectorKeyNode[K] {
	if b := s.lookupBucketNormalized(norm, isNaN); b != nil {
		return b
	}
	return &selectorKeyNode[K]{
		parent:    s,
		key:       norm,
		lastMatch: equalWithKind(s.cmp, s.activeKey, norm),
		special:   isNaN,
	}
}

func (s *Selector[K]) attachBucket(b *selectorKeyNode[K]) {
	if b.attached {
		return
	}
	b.attached = true
	wasZero := s.sel.activeSubs == 0
	s.sel.activeSubs++
	if !b.special {
		if s.buckets == nil {
			s.buckets = make(map[K]*selectorKeyNode[K])
		}
		b.next = s.buckets[b.key]
		s.buckets[b.key] = b
	} else if s.isScalarFloat() {
		b.next = s.nanBucket
		s.nanBucket = b
	} else {
		s.specialBuckets = append(s.specialBuckets, b)
	}
	if wasZero {
		s.sel.core.active = true
		if s.sel.core.hasValue {
			s.broadcastKey = s.activeKey
			s.hasBroadcast = true
		}
		for _, rec := range s.sel.core.deps {
			rec.dep.depSubscribe(&s.sel)
			if (rec.dep.depVersion() != rec.version || rec.dep.depIsStale()) && s.sel.core.state == computedClean {
				s.sel.core.state = computedCheck
			}
		}
	}
}

func unlinkBucket[K comparable](head, target *selectorKeyNode[K]) *selectorKeyNode[K] {
	if head == target {
		next := head.next
		head.next = nil
		return next
	}
	for cur := head; cur != nil && cur.next != nil; cur = cur.next {
		if cur.next == target {
			cur.next = target.next
			target.next = nil
			return head
		}
	}
	return head
}

func (s *Selector[K]) detachBucket(b *selectorKeyNode[K]) {
	if !b.attached {
		return
	}
	b.attached = false
	if !b.special {
		if head := s.buckets[b.key]; head != nil {
			if next := unlinkBucket(head, b); next == nil {
				delete(s.buckets, b.key)
			} else {
				s.buckets[b.key] = next
			}
		}
	} else if s.isScalarFloat() {
		if s.nanBucket != nil {
			s.nanBucket = unlinkBucket(s.nanBucket, b)
		}
	} else {
		for i, cur := range s.specialBuckets {
			if cur != b {
				continue
			}
			last := len(s.specialBuckets) - 1
			s.specialBuckets[i] = s.specialBuckets[last]
			s.specialBuckets[last] = nil
			s.specialBuckets = s.specialBuckets[:last]
			break
		}
	}
	if s.sel.activeSubs > 0 {
		s.sel.activeSubs--
	}
	if s.sel.activeSubs == 0 && s.sel.core.active {
		s.sel.core.active = false
		for _, rec := range s.sel.core.deps {
			rec.dep.depUnsubscribe(&s.sel)
		}
	}
}

// Is reports whether the selector's current key equals key and subscribes rc only
// to transitions affecting key. Uncomparable dynamic keys return false without panicking.
func (s *Selector[K]) Is(rc ReadContext, key K) bool {
	if s == nil {
		return false
	}
	app, vrc, track, isNil := inspectReadContext(rc)
	if isNil {
		checkPeekAllowed(s.sel.core.ownerApp, "Selector.Is(nil)")
		norm, _, uncomp := s.classifyKeyBucket(key)
		if uncomp {
			return false
		}
		if s.sel.core.ownerApp != nil && s.sel.core.ownerApp.phase == phaseVerifyReadOnly {
			return equalWithKind(s.cmp, s.evalReadOnly(&verifyReadContext{app: s.sel.core.ownerApp}), norm)
		}
		if roVal, ro := s.sel.core.pull(); ro {
			if val, ok := roVal.(K); ok {
				return equalWithKind(s.cmp, s.normalizeKey(val), norm)
			}
		}
		s.syncBroadcastAfterPull()
		return equalWithKind(s.cmp, s.activeKey, norm)
	}
	if vrc != nil {
		checkOwnerMatch(s.sel.core.ownerApp, app, "Selector.Is")
		norm, _, uncomp := s.classifyKeyBucket(key)
		if uncomp {
			return false
		}
		return equalWithKind(s.cmp, s.evalReadOnly(vrc), norm)
	}
	cc, isCC := rc.(*computedContext)
	if isCC && cc.app == nil {
		if s.sel.core.ownerApp != nil {
			cc.captureApp(s.sel.core.ownerApp, "Selector.Is")
		}
		if cc.readOnly {
			norm, _, uncomp := s.classifyKeyBucket(key)
			if uncomp {
				return false
			}
			return equalWithKind(s.cmp, s.evalReadOnly(cc.verifyCtx), norm)
		}
	} else if track && app != nil {
		s.sel.core.depBind(app, "Selector.Is")
	} else {
		checkOwnerMatch(s.sel.core.ownerApp, app, "Selector.Is")
	}
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return false
	}
	roVal, ro := s.sel.core.pull()
	if ro {
		if isCC {
			cc.readOnly = true
		}
		if val, ok := roVal.(K); ok {
			return equalWithKind(s.cmp, s.normalizeKey(val), norm)
		}
	}
	if isCC && cc.app == nil && s.sel.core.ownerApp != nil {
		cc.captureApp(s.sel.core.ownerApp, "Selector.Is")
		if cc.readOnly {
			return equalWithKind(s.cmp, s.evalReadOnly(cc.verifyCtx), norm)
		}
	}
	s.syncBroadcastAfterPull()
	match := equalWithKind(s.cmp, s.activeKey, norm)
	if track && !(isCC && cc.readOnly) {
		if bucket := s.getOrCreateBucketNormalized(norm, isNaN); bucket != nil {
			if bucket.lastMatch != match {
				bucket.lastMatch = match
				bucket.version++
			}
			rc.recordRead(bucket)
		}
	}
	return match
}
