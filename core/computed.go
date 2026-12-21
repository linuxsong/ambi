package core

import "reflect"

type computedState uint8

const (
	computedClean computedState = iota
	computedCheck
	computedDirty
)

var verifyInProgressSentinel = new(struct{})

type computedCore struct {
	ownerApp      *App
	version       uint64
	subs          subList
	state         computedState
	active        bool
	evaluating    bool
	hasValue      bool
	selfSub       subscriber
	deps          []depRecord
	computeFn     func(rc *computedContext) (changed bool)
	peekVersionRO func(vrc *verifyReadContext) uint64
}

func (c *computedCore) sub() subscriber {
	if c.selfSub != nil {
		return c.selfSub
	}
	return c
}

func (c *computedCore) depOwner() *App { return c.ownerApp }

func (c *computedCore) depBind(app *App, op string) {
	bindOwnerApp(&c.ownerApp, app, op)
	for _, rec := range c.deps {
		rec.dep.depBind(app, op)
	}
}

func (c *computedCore) depVersion() uint64 { return c.version }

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
		if rec.dep.depVersion() != rec.version && c.state == computedClean {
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
	if prev == computedDirty {
		return
	}
	if !dirty && prev == computedCheck {
		return
	}
	c.subs.notify(pass, false)
}

func (c *computedCore) pull() {
	if c.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	if !c.hasValue || c.state == computedDirty {
		c.evaluate()
		return
	}
	if c.state == computedClean && c.active {
		return
	}
	if c.depsChanged() {
		c.evaluate()
		return
	}
	c.state = computedClean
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

func (c *computedCore) evaluate() {
	if c.evaluating {
		panic("core: cycle detected in Computed evaluation")
	}
	c.evaluating = true
	var prevPhase framePhase
	if c.ownerApp != nil {
		prevPhase = c.ownerApp.phase
		c.ownerApp.phase = phaseComputed
	}
	succeeded := false
	defer func() {
		c.evaluating = false
		if c.ownerApp != nil {
			c.ownerApp.phase = prevPhase
		}
		if !succeeded {
			c.state = computedDirty
		}
	}()
	ctx := computedContext{app: c.ownerApp}
	changed := c.computeFn(&ctx)
	c.replaceDeps(ctx.recorder.reads)
	if changed {
		c.version++
	}
	c.hasValue = true
	c.state = computedClean
	succeeded = true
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
	c.core.computeFn = func(rc *computedContext) bool {
		next := c.fn(rc)
		if c.core.hasValue && c.equal(c.value, next) {
			return false
		}
		c.value = next
		return true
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
	if rc == nil {
		return c.Peek()
	}
	app, vrc, track := inspectReadContext(rc)
	if vrc != nil {
		checkOwnerMatch(c.core.ownerApp, app, "Computed.Get")
		return c.getReadOnly(vrc)
	}
	if track && app != nil {
		c.core.depBind(app, "Computed.Get")
	} else {
		checkOwnerMatch(c.core.ownerApp, app, "Computed.Get")
	}
	c.core.pull()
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
	c.core.pull()
	return c.value
}

// ReadTracker accumulates reactive dependencies across incremental callback invocations
// without dropping existing edges on delete-only splices.
type ReadTracker struct {
	ownerApp   *App
	version    uint64
	subs       subList
	state      computedState
	active     bool
	evaluating bool
	deps       []depRecord
	depIndex   map[depNode]int
}

// NewReadTracker creates an empty ReadTracker.
func NewReadTracker() *ReadTracker {
	return &ReadTracker{}
}

func (t *ReadTracker) depOwner() *App { return t.ownerApp }

func (t *ReadTracker) depBind(app *App, op string) {
	bindOwnerApp(&t.ownerApp, app, op)
	for _, rec := range t.deps {
		rec.dep.depBind(app, op)
	}
}

func (t *ReadTracker) depVersion() uint64 { return t.version }

func (t *ReadTracker) depPull() { t.pull() }

func (t *ReadTracker) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	for _, rec := range t.deps {
		if rec.dep.depPeekVersionReadOnly(vrc) != rec.version {
			return t.version + 1
		}
	}
	return t.version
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
		if rec.dep.depVersion() != rec.version && t.state == computedClean {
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
	if prev == computedDirty {
		return
	}
	if !dirty && prev == computedCheck {
		return
	}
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
	changed := false
	for i := range t.deps {
		t.deps[i].dep.depPull()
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
	app, vrc, track := inspectReadContext(parent)
	readOnly := vrc != nil
	targetApp := app
	if targetApp == nil {
		targetApp = t.ownerApp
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
	if targetApp != nil {
		prevPhase = targetApp.phase
		targetApp.phase = phaseComputed
	}
	defer func() {
		t.evaluating = false
		if targetApp != nil {
			targetApp.phase = prevPhase
		}
	}()
	ctx := computedContext{app: targetApp, readOnly: readOnly, verifyCtx: vrc}
	fn(&ctx)
	if readOnly {
		return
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
	if rc == nil {
		checkPeekAllowed(t.ownerApp, "ReadTracker.Version(nil)")
		if t.ownerApp != nil && t.ownerApp.phase == phaseVerifyReadOnly {
			return t.depPeekVersionReadOnly(&verifyReadContext{app: t.ownerApp})
		}
		t.pull()
		return t.version
	}
	app, vrc, track := inspectReadContext(rc)
	if vrc != nil {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Version")
		return t.depPeekVersionReadOnly(vrc)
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
	if prev == computedDirty {
		return
	}
	if !dirty && prev == computedCheck {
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
	version   uint64
	subs      subList
}

func (n *selectorKeyNode[K]) depOwner() *App { return n.parent.sel.core.ownerApp }

func (n *selectorKeyNode[K]) depBind(app *App, op string) {
	n.parent.sel.core.depBind(app, op)
}

func (n *selectorKeyNode[K]) depVersion() uint64 { return n.version }

func (n *selectorKeyNode[K]) depPull() {
	n.parent.sel.core.pull()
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
		if s.sel.core.hasValue && equalWithKind(s.cmp, s.activeKey, next) {
			return false
		}
		s.activeKey = next
		return true
	}
	s.sel.reconcileFn = func(pass *notifyPass) {
		s.reconcile(pass)
	}
	return s
}

func (s *Selector[K]) normalizeKey(key K) K {
	switch s.cmp {
	case cmpFloat32:
		if f, ok := any(key).(float32); ok {
			if res, ok := any(normalizeZeroFloat32(f)).(K); ok {
				return res
			}
		}
	case cmpFloat64:
		if f, ok := any(key).(float64); ok {
			if res, ok := any(normalizeZeroFloat64(f)).(K); ok {
				return res
			}
		}
	case cmpComplex64:
		if c, ok := any(key).(complex64); ok {
			if res, ok := any(complex(normalizeZeroFloat32(real(c)), normalizeZeroFloat32(imag(c)))).(K); ok {
				return res
			}
		}
	case cmpComplex128:
		if c, ok := any(key).(complex128); ok {
			if res, ok := any(complex(normalizeZeroFloat64(real(c)), normalizeZeroFloat64(imag(c)))).(K); ok {
				return res
			}
		}
	default:
	}
	return key
}

func (s *Selector[K]) classifyKeyBucket(key K) (normalized K, isNaN bool, uncomparable bool) {
	normalized = s.normalizeKey(key)
	switch s.cmp {
	case cmpDirect:
		return normalized, false, false
	case cmpFloat32, cmpFloat64, cmpComplex64, cmpComplex128:
		return normalized, containsNaNComparable(normalized), false
	case cmpCompositeFloat:
		return normalized, containsNaNComparable(normalized), false
	case cmpInterface:
		rv := reflect.ValueOf(&normalized).Elem()
		if !valueDynamicallyComparable(rv) {
			return normalized, false, true
		}
		return normalized, valueContainsNaN(rv), false
	default:
		return normalized, false, false
	}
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

func (s *Selector[K]) reconcile(pass *notifyPass) {
	s.sel.core.pull()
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
	bucket := s.lookupExistingBucket(key)
	if bucket == nil {
		return
	}
	bucket.lastMatch = match
	bucket.version++
	bucket.subs.notify(pass, true)
}

func (s *Selector[K]) lookupExistingBucket(key K) *selectorKeyNode[K] {
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return nil
	}
	if !isNaN {
		return s.buckets[norm]
	}
	if s.isScalarFloatOrComplex() {
		return s.nanBucket
	}
	for _, b := range s.specialBuckets {
		if equalWithKind(s.cmp, b.key, norm) {
			return b
		}
	}
	return nil
}

func (s *Selector[K]) isScalarFloatOrComplex() bool {
	return s.cmp == cmpFloat32 || s.cmp == cmpFloat64 || s.cmp == cmpComplex64 || s.cmp == cmpComplex128
}

func (s *Selector[K]) getOrCreateBucket(key K) *selectorKeyNode[K] {
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return nil
	}
	if b := s.lookupExistingBucket(norm); b != nil {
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
	wasZero := s.sel.activeSubs == 0
	s.sel.activeSubs++
	if !b.special {
		if s.buckets == nil {
			s.buckets = make(map[K]*selectorKeyNode[K])
		}
		s.buckets[b.key] = b
	} else if s.isScalarFloatOrComplex() {
		s.nanBucket = b
	} else {
		s.specialBuckets = append(s.specialBuckets, b)
	}
	if wasZero {
		s.sel.core.active = true
		for _, rec := range s.sel.core.deps {
			rec.dep.depSubscribe(&s.sel)
			if rec.dep.depVersion() != rec.version && s.sel.core.state == computedClean {
				s.sel.core.state = computedCheck
			}
		}
	}
}

func (s *Selector[K]) detachBucket(b *selectorKeyNode[K]) {
	if !b.special {
		if s.buckets[b.key] == b {
			delete(s.buckets, b.key)
		}
	} else if s.isScalarFloatOrComplex() {
		if s.nanBucket == b {
			s.nanBucket = nil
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
	norm, _, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return false
	}
	if rc == nil {
		checkPeekAllowed(s.sel.core.ownerApp, "Selector.Is(nil)")
		if s.sel.core.ownerApp != nil && s.sel.core.ownerApp.phase == phaseVerifyReadOnly {
			return equalWithKind(s.cmp, s.evalReadOnly(&verifyReadContext{app: s.sel.core.ownerApp}), norm)
		}
		s.sel.core.pull()
		return equalWithKind(s.cmp, s.activeKey, norm)
	}
	app, vrc, track := inspectReadContext(rc)
	if vrc != nil {
		checkOwnerMatch(s.sel.core.ownerApp, app, "Selector.Is")
		return equalWithKind(s.cmp, s.evalReadOnly(vrc), norm)
	}
	if track && app != nil {
		s.sel.core.depBind(app, "Selector.Is")
	} else {
		checkOwnerMatch(s.sel.core.ownerApp, app, "Selector.Is")
	}
	s.sel.core.pull()
	if !s.hasBroadcast || s.sel.activeSubs == 0 {
		s.broadcastKey = s.activeKey
		s.hasBroadcast = true
	}
	match := equalWithKind(s.cmp, s.activeKey, norm)
	if track {
		if bucket := s.getOrCreateBucket(norm); bucket != nil {
			bucket.lastMatch = match
			rc.recordRead(bucket)
		}
	}
	return match
}
