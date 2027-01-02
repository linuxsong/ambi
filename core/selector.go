package core

import (
	"math"
	"reflect"
)

type selectorCore struct {
	core        computedCore
	queued      bool
	activeSubs  int
	reconcileFn func(pass *notifyPass, markSeen map[subscriber]struct{})
}

type selectorValueSnap[K comparable] struct {
	activeKey    K
	broadcastKey K
	hasBroadcast bool
	hasValue     bool
	version      uint64
	state        computedState
	queued       bool
}

type selectorDepMarker interface {
	selectorCoreNode() *selectorCore
}

func (s *selectorCore) onInvalidate(pass *notifyPass, dirty bool) {
	if pass != nil && pass.unwindRollback {
		if s.core.state == computedClean {
			s.core.state = computedCheck
		}
		if pass.id != 0 && s.core.lastNotifyPass == pass.id {
			return
		}
		if s.reconcileFn != nil {
			s.reconcileFn(pass, nil)
		}
		return
	}
	txApp := s.core.ownerApp
	if txApp == nil && pass != nil {
		txApp = pass.app
	}
	if tx := txApp.activeTx(); tx != nil {
		tx.recordSelectorCore(s)
	}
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
		s.reconcileFn(pass, nil)
	}
}

func (s *selectorCore) markSubsCheckOnly(seen map[subscriber]struct{}) {
	if s.reconcileFn != nil {
		s.reconcileFn(nil, seen)
	}
}

type selectorKeyNode[K comparable] struct {
	parent   *Selector[K]
	key      K
	special  bool
	attached bool
	subs     subList
	next     *selectorKeyNode[K]
}

func (n *selectorKeyNode[K]) selectorCoreNode() *selectorCore { return &n.parent.sel }

func (n *selectorKeyNode[K]) depOwner() *App { return n.parent.sel.core.ownerApp }

// canonicalVerifyDep maps chained uncommitted same-key buckets back to the
// attached head bucket so incremental oracle verification compares logical
// selector keys rather than transient bucket pointers. Unattached nodes are
// kept as-is so oracle checks still flag dangling unsubscribed dependencies.
func (n *selectorKeyNode[K]) canonicalVerifyDep() depNode {
	if n == nil || n.parent == nil || !n.attached {
		return n
	}
	if head := n.parent.lookupBucketNormalized(n.key, n.special); head != nil {
		return head
	}
	return n
}

func (n *selectorKeyNode[K]) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	n.parent.sel.core.depValidateOwner(app, op, seen)
}

func (n *selectorKeyNode[K]) depCollectApp(found **App, op string, seen *map[depNode]struct{}) {
	n.parent.sel.core.depCollectApp(found, op, seen)
}

func (n *selectorKeyNode[K]) depAssignOwner(app *App, seen map[depNode]struct{}) {
	n.parent.sel.core.depAssignOwner(app, seen)
}

func (n *selectorKeyNode[K]) depBind(app *App, op string) {
	n.parent.sel.core.depBind(app, op)
}

// depVersion is stateless: 1 when the selector currently matches key, 0 otherwise.
func (n *selectorKeyNode[K]) depVersion() uint64 {
	if n.parent.sel.core.hasValue && equalWithKind(n.parent.cmp, n.parent.activeKey, n.key) {
		return 1
	}
	return 0
}

func (n *selectorKeyNode[K]) depIsStale() bool {
	c := &n.parent.sel.core
	return c.state != computedClean || !c.hasValue
}

func (n *selectorKeyNode[K]) depHasDrift(seen *map[depNode]struct{}, walkActive bool) bool {
	if n.depIsStale() {
		return true
	}
	return n.parent.sel.core.depHasDrift(seen, walkActive)
}

func (n *selectorKeyNode[K]) depPull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
	_ = n.parent.pull(sink, peekOp, expectedApp, parent)
}

func (n *selectorKeyNode[K]) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if equalWithKind(n.parent.cmp, n.parent.evalReadOnly(vrc), n.key) {
		return 1
	}
	return 0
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
	normFn         func(rc ReadContext) K
	equal          func(a, b K) bool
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
	s.equal = func(a, b K) bool { return equalWithKind(s.cmp, a, b) }
	s.normFn = func(rc ReadContext) K { return s.normalizeKey(s.sourceFn(rc)) }
	s.sel.core.selfSub = &s.sel
	s.sel.core.pullFn = func(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
		_ = s.pull(sink, peekOp, expectedApp, parent)
	}
	s.sel.reconcileFn = func(pass *notifyPass, markSeen map[subscriber]struct{}) {
		if pass == nil {
			s.markBucketsCheckOnly(markSeen)
			return
		}
		if pass.unwindRollback {
			s.notifyAllBucketsRollback(pass)
			return
		}
		if s.sel.activeSubs == 0 {
			return
		}
		_ = s.pull(pass, "", s.sel.core.ownerApp, nil)
	}
	return s
}

func (s *Selector[K]) notifyAllBucketsRollback(pass *notifyPass) {
	if pass == nil {
		return
	}
	if pass.id != 0 && s.sel.core.lastNotifyPass == pass.id {
		return
	}
	s.sel.core.lastNotifyPass = pass.id
	if s.sel.activeSubs == 0 {
		return
	}
	for _, head := range s.buckets {
		for b := head; b != nil; b = b.next {
			b.subs.notify(pass, true)
		}
	}
	for b := s.nanBucket; b != nil; b = b.next {
		b.subs.notify(pass, true)
	}
	for _, b := range s.specialBuckets {
		if b != nil {
			b.subs.notify(pass, true)
		}
	}
}

func (s *Selector[K]) captureValueSnap() selectorValueSnap[K] {
	return selectorValueSnap[K]{
		activeKey:    s.activeKey,
		broadcastKey: s.broadcastKey,
		hasBroadcast: s.hasBroadcast,
		hasValue:     s.sel.core.hasValue,
		version:      s.sel.core.version,
		state:        s.sel.core.state,
		queued:       s.sel.queued,
	}
}

func (s *Selector[K]) recordSelectorValueTx(tx *frameReactiveTx, pre selectorValueSnap[K]) {
	if !tx.needsSelectorValSnap(&s.sel) {
		return
	}
	tx.addSelectorValSnap(&s.sel, pre.state, pre.queued, func() {
		s.activeKey = pre.activeKey
		s.broadcastKey = pre.broadcastKey
		s.hasBroadcast = pre.hasBroadcast
		s.sel.core.hasValue = pre.hasValue
		s.sel.core.version = pre.version
	})
}

func (s *Selector[K]) markBucketsCheckOnly(seen map[subscriber]struct{}) {
	if seen == nil {
		seen = make(map[subscriber]struct{})
	}
	if _, visited := seen[&s.sel]; visited {
		return
	}
	seen[&s.sel] = struct{}{}
	markNode := func(sub subscriber) {
		markSubscriberCheckOnly(sub, seen)
	}
	for _, head := range s.buckets {
		for b := head; b != nil; b = b.next {
			b.subs.forEach(markNode)
		}
	}
	for b := s.nanBucket; b != nil; b = b.next {
		b.subs.forEach(markNode)
	}
	for _, b := range s.specialBuckets {
		if b != nil {
			b.subs.forEach(markNode)
		}
	}
}

func markSubscriberCheckOnly(sub subscriber, seen map[subscriber]struct{}) {
	if sub == nil {
		return
	}
	if _, visited := seen[sub]; visited {
		return
	}
	if sel, ok := sub.(*selectorCore); ok {
		if sel.core.state == computedClean {
			sel.core.state = computedCheck
		}
		sel.markSubsCheckOnly(seen)
		return
	}
	seen[sub] = struct{}{}
	switch node := sub.(type) {
	case *computedCore:
		if node.state == computedClean {
			node.state = computedCheck
		}
		node.subs.forEach(func(next subscriber) {
			markSubscriberCheckOnly(next, seen)
		})
	case *ReadTracker:
		if node.state == computedClean {
			node.state = computedCheck
		}
		node.subs.forEach(func(next subscriber) {
			markSubscriberCheckOnly(next, seen)
		})
	case pendingReaction:
		node.markCheckIfClean()
	default:
	}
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
		return normalizeNamedComplex(key, true)
	case cmpComplex128:
		if c, ok := any(key).(complex128); ok {
			if res, ok := any(complex(normalizeZeroFloat64(real(c)), normalizeZeroFloat64(imag(c)))).(K); ok {
				return res
			}
		}
		return normalizeNamedComplex(key, false)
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
	return evalReadOnlyWithCache(&s.sel.core, vrc, "core: cycle detected in Selector evaluation", s.normFn)
}

func (s *Selector[K]) pull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) K {
	if s.sel.core.evaluating {
		panic("core: cycle detected in Selector evaluation")
	}
	resolved, nextPeekOp := resolvePullApp(s.sel.core.ownerApp, s.sel.core.deps, expectedApp, peekOp, "Selector", parent)
	if resolved != nil {
		expectedApp = resolved
		peekOp = nextPeekOp
	}
	// Stack-capture pre-mutation snapshot before any evaluation or ownerApp binding.
	pre := s.captureValueSnap()
	txApp := s.sel.core.ownerApp
	if txApp == nil {
		txApp = expectedApp
	}
	recordedValTx := false
	mutated := false
	var val K
	switch {
	case !s.sel.core.hasValue || s.sel.core.state == computedDirty:
		mutated = true
		if tx := activeTxForApp(txApp); tx != nil {
			s.recordSelectorValueTx(tx, pre)
			recordedValTx = true
		}
		val = evalComputed(&s.sel.core, &s.activeKey, s.equal, s.normFn, sink, peekOp, expectedApp, parent)
	case s.sel.core.ownerApp != nil && s.sel.core.state == computedClean && s.sel.core.active && !hasPendingSelectors(s.sel.core.ownerApp, sink):
		val = s.activeKey
	default:
		changed, resolvedApp := s.sel.core.depsChanged(sink, peekOp, expectedApp, parent)
		if resolvedApp != nil {
			expectedApp = resolvedApp
			if txApp == nil {
				txApp = resolvedApp
			}
			peekOp = ""
		}
		if changed {
			mutated = true
			if tx := activeTxForApp(txApp); tx != nil {
				s.recordSelectorValueTx(tx, pre)
				recordedValTx = true
			}
			val = evalComputed(&s.sel.core, &s.activeKey, s.equal, s.normFn, sink, peekOp, expectedApp, parent)
		} else {
			if s.sel.core.state != computedClean {
				mutated = true
				if tx := activeTxForApp(txApp); tx != nil {
					s.recordSelectorValueTx(tx, pre)
					recordedValTx = true
				}
				s.sel.core.state = computedClean
			}
			val = s.activeKey
		}
	}
	willPublishMutate := !s.hasBroadcast || !equalWithKind(s.cmp, s.broadcastKey, s.activeKey)
	if !recordedValTx && (mutated || willPublishMutate) {
		postApp := s.sel.core.ownerApp
		if postApp == nil {
			postApp = txApp
		}
		if tx := activeTxForApp(postApp); tx != nil {
			s.recordSelectorValueTx(tx, pre)
		}
	}
	s.publishActiveKey(sink)
	return val
}

func (s *Selector[K]) pullWithLocalSink(peekOp string) K {
	var localSink notifyPass
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	val := s.pull(&localSink, peekOp, nil, nil)
	completed = true
	return val
}

// publishActiveKey advances broadcastKey unconditionally when activeSubs > 0 and notifies
// affected buckets with Check semantics into sink without running synchronous flushes.
func (s *Selector[K]) publishActiveKey(sink *notifyPass) {
	if s.sel.activeSubs == 0 || !s.hasBroadcast {
		s.broadcastKey = s.activeKey
		s.hasBroadcast = true
		return
	}
	if equalWithKind(s.cmp, s.broadcastKey, s.activeKey) {
		return
	}
	sink.bindApp(s.sel.core.ownerApp)
	oldKey := s.broadcastKey
	newKey := s.activeKey
	s.broadcastKey = newKey
	if sink.id == 0 {
		sink.init(s.sel.core.ownerApp)
	}
	s.notifyBucketForKey(sink, oldKey)
	s.notifyBucketForKey(sink, newKey)
}

func (s *Selector[K]) notifyBucketForKey(pass *notifyPass, key K) {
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
		// Always emit Check semantics so reverted Batch keys keep Effects clean.
		b.subs.notify(pass, false)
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
		parent:  s,
		key:     norm,
		special: isNaN,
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
			if !s.hasBroadcast || !equalWithKind(s.cmp, s.broadcastKey, s.activeKey) {
				if tx := activeTxForApp(s.sel.core.ownerApp); tx != nil {
					s.recordSelectorValueTx(tx, s.captureValueSnap())
				}
			}
			s.broadcastKey = s.activeKey
			s.hasBroadcast = true
		}
		for _, rec := range s.sel.core.deps {
			rec.dep.depSubscribe(&s.sel)
			if (rec.dep.depVersion() != rec.version || rec.dep.depIsStale()) && s.sel.core.state == computedClean {
				if tx := activeTxForApp(s.sel.core.ownerApp); tx != nil {
					tx.recordSelectorCore(&s.sel)
				}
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

func (s *Selector[K]) isReadOnlyKey(vrc *verifyReadContext, key K) bool {
	norm, _, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return false
	}
	return equalWithKind(s.cmp, s.evalReadOnly(vrc), norm)
}

// Is reports whether the selector's current key equals key and subscribes rc only
// to transitions affecting key. Uncomparable dynamic keys return false without panicking.
func (s *Selector[K]) Is(rc ReadContext, key K) bool {
	if s == nil {
		return false
	}
	checkReadAllowed(rc, "Selector.Is")
	app, vrc, track, isNil, expired := inspectReadContext(rc)
	if isNil {
		return s.isUntracked(key)
	}
	checkNotDisposing(s.sel.core.ownerApp, "Selector.Is")
	if expired && vrc == nil {
		nodeApp := checkGraphOwner(s.sel.core.ownerApp, s.sel.core.deps, app, "Selector.Is")
		checkNotDisposing(nodeApp, "Selector.Is")
		vrc = resolveExpiredAppVRC(nodeApp)
	}
	if vrc != nil {
		nodeApp := checkGraphOwner(s.sel.core.ownerApp, s.sel.core.deps, app, "Selector.Is")
		checkNotDisposing(nodeApp, "Selector.Is")
		match := s.isReadOnlyKey(vrc, key)
		s.recordVerifyShadowBucket(rc, vrc, key)
		return match
	}
	checkWritableComputedContext(rc, "Selector.Is")
	cc, isCC := rc.(*computedContext)
	if isCC && cc.app == nil {
		return s.isFromUnboundComputed(cc, key)
	}
	if app == nil {
		if nodeApp := checkGraphOwner(s.sel.core.ownerApp, s.sel.core.deps, nil, "Selector.Is"); nodeApp != nil {
			checkNotDisposing(nodeApp, "Selector.Is")
			if nodeApp.isVerifyReadOnly() {
				return s.isReadOnlyKey(nodeApp.verifyCtxForReadOnly(), key)
			}
		}
	}
	if track && app != nil {
		s.sel.core.depBind(app, "Selector.Is")
	} else {
		checkOwnerMatch(s.sel.core.ownerApp, app, "Selector.Is")
	}
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return false
	}
	if isCC {
		val := s.pull(cc.sink, "", cc.constraintApp(), cc)
		if bucket := s.getOrCreateBucketNormalized(norm, isNaN); bucket != nil {
			cc.recordRead(bucket)
		}
		return equalWithKind(s.cmp, val, norm)
	}
	var val K
	if s.sel.core.ownerApp != nil && s.sel.core.state == computedClean && s.sel.core.active && s.sel.core.hasValue &&
		!s.sel.core.evaluating && !s.sel.core.ownerApp.isVerifyReadOnly() &&
		!hasPendingSelectors(s.sel.core.ownerApp, nil) &&
		s.hasBroadcast && equalWithKind(s.cmp, s.broadcastKey, s.activeKey) {
		val = s.activeKey
	} else {
		val = s.pullWithLocalSink("")
	}
	match := equalWithKind(s.cmp, val, norm)
	if track {
		if bucket := s.getOrCreateBucketNormalized(norm, isNaN); bucket != nil {
			rc.recordRead(bucket)
		}
	}
	return match
}

func (s *Selector[K]) recordVerifyShadowBucket(rc ReadContext, vrc *verifyReadContext, key K) {
	rec := verifyShadowRecorder(rc)
	if rec == nil {
		return
	}
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return
	}
	if bucket := s.lookupBucketNormalized(norm, isNaN); bucket != nil {
		rec.recordWithVersion(bucket, bucket.depPeekVersionReadOnly(vrc))
		return
	}
	rec.recordWithVersion(&s.sel.core, s.sel.core.version)
}

func (s *Selector[K]) isUntracked(key K) bool {
	nodeApp := checkGraphOwner(s.sel.core.ownerApp, s.sel.core.deps, nil, "Selector.Is(nil)")
	checkPeekAllowed(nodeApp, "Selector.Is(nil)")
	norm, _, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return false
	}
	if nodeApp != nil && nodeApp.isVerifyReadOnly() {
		return equalWithKind(s.cmp, s.evalReadOnly(nodeApp.verifyCtxForReadOnly()), norm)
	}
	if s.sel.core.ownerApp != nil && s.sel.core.state == computedClean && s.sel.core.active && s.sel.core.hasValue &&
		!s.sel.core.evaluating && !hasPendingSelectors(s.sel.core.ownerApp, nil) &&
		s.hasBroadcast && equalWithKind(s.cmp, s.broadcastKey, s.activeKey) {
		return equalWithKind(s.cmp, s.activeKey, norm)
	}
	val := s.pullWithLocalSink("Selector.Is(nil)")
	return equalWithKind(s.cmp, val, norm)
}

func (s *Selector[K]) isFromUnboundComputed(cc *computedContext, key K) bool {
	captureNodeApp(cc, s.sel.core.ownerApp, s.sel.core.deps, "Selector.Is")
	norm, isNaN, uncomp := s.classifyKeyBucket(key)
	if uncomp {
		return false
	}
	val := s.pull(cc.sink, "", cc.constraintApp(), cc)
	captureNodeApp(cc, s.sel.core.ownerApp, s.sel.core.deps, "Selector.Is")
	if bucket := s.getOrCreateBucketNormalized(norm, isNaN); bucket != nil {
		cc.recordRead(bucket)
	}
	return equalWithKind(s.cmp, val, norm)
}
