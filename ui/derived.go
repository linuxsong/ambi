package ui

import (
	"fmt"
	"reflect"
	"sync/atomic"
)

// Derived is a cached computation of other observable sources. Create it with
// Derive or DeriveFunc; its zero value is unusable. Keep the original pointer
// and use it only on the owning application's UI thread. Its first tracked
// read binds it to that application.
type Derived[T any] struct {
	node    derivedNode
	compute func(ReadContext) T
	equal   func(T, T) bool
	value   T
	pure    bool
	valid   bool
}

func (*Derived[T]) observablePropPtr()   {}
func (*Derived[T]) observableStateType() {}

// Derive creates a lazy derived value. The computation must be idempotent and
// depend only on immutable data and pure observable sources read through its
// supplied ReadContext. Equal pure values cut off invalidation, using Go
// equality as in Value.Set. Other result types always invalidate readers when
// recomputed.
func Derive[T any](compute func(at ReadContext) T) *Derived[T] {
	d := &Derived[T]{compute: compute, pure: pureValueType(reflect.TypeFor[T]())}
	d.node.initialize(d)
	return d
}

// DeriveFunc is Derive with a custom equality predicate. The predicate must be
// idempotent and report whether the old result can continue to be used. A nil
// predicate panics.
func DeriveFunc[T any](compute func(at ReadContext) T, equal func(T, T) bool) *Derived[T] {
	if equal == nil {
		panic("DeriveFunc requires an equality function")
	}
	d := Derive(compute)
	d.equal = equal
	return d
}

// Get returns the current result and records a dependency in Render, Build,
// list rows, Canvas and other derived computations. Event handlers read
// without subscribing. Get panics on a zero Derived, a cycle or a read from
// another application. During computation, using an outer context to read a
// source or frame time, or writing a Value, panics.
func (d *Derived[T]) Get(at ReadContext) T {
	if d == nil || d.compute == nil {
		panic("Derived.Get requires Derive or DeriveFunc")
	}
	n := &d.node
	if clock, ok := at.(*derivedClock); ok {
		clock.checkActive()
		n.source.checkOwner(clock.domain)
		if clock.readOnly {
			return d.readOnly(clock.domain, clock, clock.notifyWindow)
		}
		n.checkCycle()
		if clock.tracking {
			n.source.bind(clock.domain)
		}
		index := clock.read(&n.source, &n.reader.target)
		n.pull(clock.domain)
		if index >= 0 {
			clock.reader.next[index].version = n.source.version
		}
		return d.value
	}
	w, key := valueReadAt(at)
	domain := w.app.valueDomain()
	n.source.checkOwner(domain)
	if w.rechecking || w.verifying() {
		return d.readOnly(domain, nil, w)
	}
	if w.verifyNotify && domain.notifyWindow == nil {
		domain.notifyWindow = w
		defer func() { domain.notifyWindow = nil }()
	}
	if key.phase != valueUntracked {
		n.source.bind(domain)
	}
	n.pull(domain)
	if r := n.source.trackDep(w, key, &n.reader.target); r != nil && w.verifyIncremental && d.pure {
		saved := d.value
		r.snapshot(func() bool { return identicalDerived(saved, d.value) })
	}
	return d.value
}

func (d *Derived[T]) readSource(at FrameClock) T { return d.Get(at) }

func identicalDerived[T any](a, b T) bool {
	return sameValueSnapshot(reflect.ValueOf(&a).Elem(), reflect.ValueOf(&b).Elem())
}

func (d *Derived[T]) equivalent(a, b T) bool {
	if d.equal != nil {
		return d.equal(a, b)
	}
	return d.pure && any(a) == any(b)
}

func (d *Derived[T]) recompute(clock *derivedClock) bool {
	next := d.compute(clock)
	if w := clock.domain.notifyWindow; w != nil && (d.pure || d.equal != nil) {
		again := d.evaluateReadOnly(clock.domain, nil, nil)
		if !d.sameCheckedResult(next, again) {
			w.reportUnstable(fmt.Sprintf("derived %p", &d.node), "compute", "the results differ")
		}
	}
	if d.valid && d.equivalent(d.value, next) {
		return false
	}
	d.value, d.valid = next, true
	return true
}

func (d *Derived[T]) sameCheckedResult(a, b T) bool {
	if d.equal != nil {
		return d.equal(a, b)
	}
	return !d.pure || identicalDerived(a, b)
}

// A read-only pass has its own results, never the production cache. A nil
// entry means evaluation is in progress. Box even nil interface results.
func evaluateChecked[T any](domain *valueDomain, parent *derivedClock, w *windowRuntime, n *derivedNode, compute func(ReadContext) T) T {
	checks := domain.pass.checks
	if parent != nil {
		checks = parent.checks
	}
	if checks == nil {
		checks = make(map[*derivedNode]any)
	}
	if cached, ok := checks[n]; ok {
		if cached == nil {
			panic("cycle in Derived dependencies")
		}
		return *cached.(*T)
	}
	checks[n] = nil
	defer func() {
		if checks[n] == nil {
			delete(checks, n)
		}
	}()
	clock := &derivedClock{domain: domain, checks: checks, readOnly: true, notifyWindow: w}
	var value T
	withDerivedClock(clock, func() { value = compute(clock) })
	checks[n] = &value
	return value
}

func (d *Derived[T]) evaluateReadOnly(domain *valueDomain, parent *derivedClock, w *windowRuntime) T {
	return evaluateChecked(domain, parent, w, &d.node, d.compute)
}

func (d *Derived[T]) readOnly(domain *valueDomain, parent *derivedClock, w *windowRuntime) T {
	value := d.evaluateReadOnly(domain, parent, w)
	if d.valid && d.node.status == derivedClean {
		if w != nil && w.recheckingDerivedReuse && !d.sameCheckedResult(d.value, value) {
			w.reportMissingDerived(&d.node)
		}
		if d.equivalent(d.value, value) {
			return d.value
		}
	}
	return value
}

type derivedComputation interface {
	recompute(*derivedClock) bool
}

type derivedChangePublisher interface {
	publishDerivedChange(failed bool)
}

// derivedActivatable is implemented by computations that keep extra state
// tied to having readers, such as derived models' condition dependencies.
type derivedActivatable interface {
	onActivate()
	onDeactivate()
}

// derivedSourceInvalidator lets a computation learn which input invalidated
// it, so derived models can skip rescanning condition dependencies when only
// their source changed.
type derivedSourceInvalidator interface {
	invalidateFromSource(*valueSource)
	invalidateFromNode(*derivedNode)
}

type derivedStatus uint8

const (
	derivedDirty derivedStatus = iota
	derivedMaybe
	derivedClean
)

type derivedNode struct {
	source                        valueSource
	reader                        valueReader
	clock                         derivedClock
	computation                   derivedComputation
	status                        derivedStatus
	evaluating, inputsBound       bool
	reachesQueue                  bool // true when markedAt == domain.wave reached a queued/window reader (ADR-092)
	lastWrite, markedAt, failedAt uint64
	lastPull                      uint64 // unbound validation only, independent of application writes
	queueIndex                    int    // one-based while queued for application stabilization
}

func (n *derivedNode) initialize(compute derivedComputation) {
	n.computation = compute
	n.reader.phase, n.reader.target = valueDerived, n
	n.clock.reader = &n.reader
}

type derivedClock struct {
	domain                     *valueDomain
	reader                     *valueReader
	checks                     map[*derivedNode]any
	active, tracking, readOnly bool
	// skipReplaceReads keeps the committed read set when a derived model
	// proved that its inputs did not change; skipNextReads routes reads only
	// to onRead while a derived model records condition dependencies.
	skipReplaceReads, skipNextReads bool
	notifyWindow                    *windowRuntime
	onRead                          func(source *valueSource, dep *any)
	tempEdges                       *condDepStore
}

func (clock *derivedClock) lookupTempEdge(owner any, key any) any {
	if clock == nil || clock.tempEdges == nil {
		return nil
	}
	return clock.tempEdges.lookupEdgeMap(owner, key)
}

func (*derivedClock) readContextMarker() {}

func (clock *derivedClock) checkActive() {
	if clock == nil || !clock.active || clock.domain.computing != clock {
		panic("source read requires the current Derived computation context")
	}
}

// read records a dependency and returns its index in the next read set, or
// -1 while a derived model routes reads to onRead only.
func (clock *derivedClock) read(source *valueSource, dep *any) int {
	if clock.onRead != nil {
		clock.onRead(source, dep)
	}
	if clock.skipNextReads {
		return -1
	}
	cs, cdep := canonicalizeReadFor(clock.domain, source, dep)
	return clock.reader.addRead(valueRead{source: cs, dep: cdep, version: cs.version})
}

func (n *derivedNode) checkCycle() {
	if n.evaluating {
		panic("cycle in Derived dependencies")
	}
}

// Event reads can cross application domains before binding, so pull IDs
// must be unique across domains. Bound graphs use their existing write epoch.
var derivedPullID atomic.Uint64

type derivedPass struct {
	id     uint64
	checks map[*derivedNode]any // notify verification only
}

func (n *derivedNode) pull(domain *valueDomain) {
	if domain.contextless {
		// A contextless read evaluates a bound node in its own application,
		// so its cache and write epoch stay tied to that application.
		if owner := n.source.app.Load(); owner != nil {
			domain = owner
		}
	}
	n.checkCycle()
	if n.status == derivedClean && (n.source.hasReaders() ||
		n.inputsBound && n.lastWrite == domain.writes) {
		return
	}
	if domain.stabilizing && n.failedAt == domain.wave {
		panic("Derived dependency failed during stabilization")
	}
	if !n.inputsBound || domain.notifyWindow != nil {
		if domain.pass.id == 0 {
			domain.pass.id = derivedPullID.Add(1)
			if domain.notifyWindow != nil {
				domain.pass.checks = make(map[*derivedNode]any)
			}
			defer func() { domain.pass = derivedPass{} }()
		} else if n.status == derivedClean && n.lastPull == domain.pass.id && n.source.app.Load() == nil {
			return
		}
	}
	n.evaluating = true
	complete := false
	defer func() {
		n.evaluating = false
		if !complete {
			n.status = derivedDirty
			if domain.stabilizing {
				n.failedAt = domain.wave
				n.publishDerivedChange(true)
			}
		}
	}()
	if n.status == derivedDirty || n.inputsChanged(domain) {
		n.compute(domain)
	}
	n.status, n.lastWrite = derivedClean, domain.writes
	if !n.inputsBound {
		n.lastPull = domain.pass.id
	}
	complete = true
}

func (n *derivedNode) inputsChanged(domain *valueDomain) bool {
	for _, input := range n.reader.reads {
		input.source.checkOwner(domain)
		if input.dep != nil {
			switch dep := (*input.dep).(type) {
			case *derivedNode:
				dep.pull(domain)
			case selectorKeyEdge:
				dep.pullSelectorInput(domain)
			case modelKeyEdge:
				dep.pullModelKey(domain)
			}
		}
		if input.version != input.source.version {
			return true
		}
	}
	// An event can populate a cache before its first tracked read. Claim
	// its unchanged dependencies at that read so the write epoch applies.
	if n.source.app.Load() != nil && !n.inputsBound {
		for _, input := range n.reader.reads {
			input.source.bind(domain)
			if input.dep != nil {
				switch dep := (*input.dep).(type) {
				case *derivedNode:
					dep.source.bind(domain)
					dep.pull(domain)
				case selectorKeyEdge:
					dep.bindSelector(domain)
					dep.pullSelectorInput(domain)
				case modelKeyEdge:
					dep.bindModelKey(domain)
					dep.pullModelKey(domain)
				}
			}
		}
		n.inputsBound = true
	}
	return false
}

func (n *derivedNode) compute(domain *valueDomain) {
	n.clock.domain = domain
	n.clock.tracking = n.source.app.Load() != nil
	n.clock.skipReplaceReads = false
	n.clock.skipNextReads = false
	n.clock.tempEdges = nil
	stagedStart := len(domain.stagedSelectors)
	complete := false
	defer func() {
		n.clock.domain = nil
		n.clock.skipReplaceReads = false
		n.clock.skipNextReads = false
		n.clock.tempEdges = nil
		if !complete {
			domain.noteDerivedCompute(true)
			n.keepFailedReads()
		}
		domain.releaseStagedSelectors(stagedStart)
	}()
	var changed bool
	withDerivedClock(&n.clock, func() { changed = n.computation.recompute(&n.clock) })
	if n.clock.skipReplaceReads {
		n.reader.clearIndex()
		clear(n.reader.next)
		n.reader.next = n.reader.next[:0]
	} else {
		n.reader.replaceReads(n.source.hasReaders())
	}
	n.inputsBound = n.clock.tracking
	complete = true
	if changed {
		n.publishDerivedChange(false)
	}
	domain.noteDerivedCompute(changed)
}

func (n *derivedNode) publishDerivedChange(failed bool) {
	if publisher, ok := n.computation.(derivedChangePublisher); ok {
		publisher.publishDerivedChange(failed)
		return
	}
	n.source.notifyChanged(causeDerived)
}

func (n *derivedNode) keepFailedReads() {
	r := &n.reader
	// Avoid installing a graph cycle when the failed evaluation attempted
	// to read a descendant. Keep all other newly reached inputs.
	r.next = slicesDeleteCycles(r.next, n)
	// canonicalizeNext unions the sets and rebuilds the index after deletion.
	r.next = append(r.next, r.reads...)
	r.replaceReads(n.source.hasReaders())
}

func slicesDeleteCycles(inputs []valueRead, owner *derivedNode) []valueRead {
	end := 0
	seen := make(map[*derivedNode]bool)
	for _, input := range inputs {
		if !input.parentNode().dependsOn(owner, seen) {
			inputs[end] = input
			end++
		}
	}
	clear(inputs[end:])
	return inputs[:end]
}

func (input valueRead) parentNode() *derivedNode {
	if input.dep != nil {
		switch dep := (*input.dep).(type) {
		case *derivedNode:
			return dep
		case selectorKeyEdge:
			return dep.selectorParent()
		case modelKeyEdge:
			return dep.modelParent()
		}
	}
	return nil
}

func (n *derivedNode) dependsOn(target *derivedNode, seen map[*derivedNode]bool) bool {
	if n == nil || n == target {
		return n == target
	}
	if result, ok := seen[n]; ok {
		return result
	}
	for _, input := range n.reader.reads {
		if input.parentNode().dependsOn(target, seen) {
			seen[n] = true
			return true
		}
	}
	seen[n] = false
	return false
}

// activate subscribes the committed inputs. Detached model row buckets and
// selector entries resolve to their canonical sources, so a read set that
// cached two edges for the same canonical source subscribes only once.
func (n *derivedNode) activate() {
	r := &n.reader
	domain := n.source.app.Load()
	var seen map[*valueSource]struct{}
	if len(r.reads) > linearReadLimit {
		seen = make(map[*valueSource]struct{}, len(r.reads))
	}
	write := 0
	for i := 0; i < len(r.reads); i++ {
		input := r.reads[i]
		cs := canonicalReadSourceFor(domain, input.source, input.dep)
		dup := false
		if seen != nil {
			_, dup = seen[cs]
		} else {
			for k := range write {
				if canonicalReadSourceFor(domain, r.reads[k].source, r.reads[k].dep) == cs {
					dup = true
					break
				}
			}
		}
		if dup {
			if input.version != cs.version {
				n.mark(true)
			}
			continue
		}
		r.reads[write] = input
		r.subscribe(write)
		subscribedSrc := r.reads[write].source
		if seen != nil {
			seen[cs] = struct{}{}
			seen[subscribedSrc] = struct{}{}
		}
		if input.version != subscribedSrc.version {
			n.mark(true)
		}
		write++
	}
	clear(r.reads[write:])
	r.reads = r.reads[:write]
	if act, ok := n.computation.(derivedActivatable); ok {
		act.onActivate()
	}
}

func (n *derivedNode) deactivate() {
	if n.queueIndex != 0 {
		d := n.source.app.Load()
		d.pending[n.queueIndex-1], n.queueIndex = nil, 0
		d.pendingCount--
		if d.pendingCount == 0 && !d.stabilizing {
			d.pending = d.pending[:0]
		}
	}
	for i := range n.reader.reads {
		n.reader.unsubscribe(i)
	}
	if act, ok := n.computation.(derivedActivatable); ok {
		act.onDeactivate()
	}
}

func (n *derivedNode) markSource(s *valueSource) {
	if inv, ok := n.computation.(derivedSourceInvalidator); ok {
		inv.invalidateFromSource(s)
	}
	n.mark(true)
}

func (n *derivedNode) markFrom(sender *derivedNode, dirty bool) bool {
	if inv, ok := n.computation.(derivedSourceInvalidator); ok {
		inv.invalidateFromNode(sender)
	}
	return n.mark(dirty)
}

// mark only queues work. Notify window readers after the cache has changed.
func (n *derivedNode) mark(dirty bool) bool {
	previous := n.status
	if dirty {
		n.status = derivedDirty
	} else if previous == derivedClean {
		n.status = derivedMaybe
	}
	domain := n.source.app.Load()
	if n.markedAt == domain.wave && previous != derivedClean {
		reached := n.queueIndex != 0 || n.reachesQueue
		if reached {
			domain.pendingSeq++
			if frameMetricsEnabled {
				domain.noteShortCircuitDerivedRequest(n)
			}
		}
		return reached
	}
	n.markedAt = domain.wave
	reached := false
	markReader := func(r *valueReader) {
		if frameMetricsEnabled {
			domain.countKeySelectorMetric(keySelectorMarkEdges, 1)
		}
		if r.phase == valueDerived {
			if r.target.(*derivedNode).markFrom(n, false) {
				reached = true
			}
			return
		}
		if n.queueIndex == 0 {
			domain.pending = append(domain.pending, n)
			domain.pendingCount++
			domain.pendingSeq++
			n.queueIndex = len(domain.pending)
		} else if !reached {
			domain.pendingSeq++
		}
		reached = true
		r.w.requestDerivedFrame()
	}
	if r := n.source.first; r != nil {
		markReader(r)
	}
	for _, edge := range n.source.others {
		markReader(edge.reader)
	}
	n.reachesQueue = reached
	return reached
}

var derivedComputations atomic.Int64

// Keep an entry in the goroutine stack for misuse checks on unbound sources
// and on a captured context from a different headless application.
//
//go:noinline
func withDerivedClock(clock *derivedClock, compute func()) {
	previous := clock.domain.computing
	clock.domain.computing, clock.active = clock, true
	derivedComputations.Add(1)
	defer func() {
		derivedComputations.Add(-1)
		clock.domain.computing, clock.active = previous, false
		if previous == nil {
			clock.domain.maybeWakeDisplayRefresh()
		}
	}()
	compute()
}

func (n *derivedNode) verifyInputs() {
	n.verifyGraph(make(map[*derivedNode]bool))
}

func (n *derivedNode) verifyGraph(seen map[*derivedNode]bool) {
	if n == nil || n.status != derivedClean || !n.source.hasReaders() || seen[n] {
		return
	}
	seen[n] = true
	for _, input := range n.reader.reads {
		if input.version != input.source.version {
			panic("incremental verification: a clean Derived read an obsolete source version")
		}
		input.parentNode().verifyGraph(seen)
	}
}
