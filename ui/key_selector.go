package ui

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
)

type keySelectorMetric uint8

const (
	keySelectorKeyLookups keySelectorMetric = iota
	keySelectorInvalidations
	keySelectorMarkEdges
	keySelectorUpstreamComputes
	keySelectorMetricCount
)

type keySelectorMetrics [keySelectorMetricCount]int

type keyCheckKind uint8

const (
	keyCheckNone keyCheckKind = iota
	keyCheckReflexive
	keyCheckDynamic
)

var (
	keyCheckKinds       sync.Map // reflect.Type -> keyCheckKind
	errKeyNotComparable = errors.New("ui: selection key must be comparable at runtime")
	errKeyNotReflexive  = errors.New("ui: selection key must equal itself")
)

func typeHasFloat(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return true
	case reflect.Array:
		return typeHasFloat(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if typeHasFloat(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

func keyCheckOf[K comparable]() keyCheckKind {
	t := reflect.TypeFor[K]()
	if v, ok := keyCheckKinds.Load(t); ok {
		return v.(keyCheckKind)
	}
	kind := keyCheckNone
	switch {
	case typeHasInterface(t):
		kind = keyCheckDynamic
	case typeHasFloat(t):
		kind = keyCheckReflexive
	}
	keyCheckKinds.Store(t, kind)
	return kind
}

func compareKeySelf[K comparable](key K) (equal, comparableOK bool) {
	defer func() {
		if recover() != nil {
			comparableOK = false
		}
	}()
	return key == key, true //nolint:gocritic // dupSubExpr: probes key comparability and reflexivity
}

func validateSelectorKey[K comparable](key K, kind keyCheckKind) error {
	switch kind {
	case keyCheckNone:
		return nil
	case keyCheckReflexive:
		if key != key { //nolint:gocritic // dupSubExpr: rejects non-reflexive keys such as NaN
			return errKeyNotReflexive
		}
		return nil
	default:
		equal, comparableOK := compareKeySelf(key)
		if !comparableOK {
			return errKeyNotComparable
		}
		if !equal {
			return errKeyNotReflexive
		}
		return nil
	}
}

func mustValidSelectorKey[K comparable](key K, kind keyCheckKind) {
	if err := validateSelectorKey(key, kind); err != nil {
		panic(err.Error())
	}
}

// SelectedKey represents an optional selected key of comparable type K.
// Its zero value represents no selection so zero-value business keys such as ""
// or 0 remain selectable when constructed with NewSelectedKey.
type SelectedKey[K comparable] struct {
	key     K
	present bool
}

// NewSelectedKey validates key for runtime comparability and reflexivity and
// returns a SelectedKey holding it. Uncomparable dynamic values (such as a slice
// inside an interface field) and non-reflexive values (such as NaN) return an
// error so the caller can keep the previous selection.
func NewSelectedKey[K comparable](key K) (SelectedKey[K], error) {
	if err := validateSelectorKey(key, keyCheckOf[K]()); err != nil {
		return SelectedKey[K]{}, err
	}
	return SelectedKey[K]{key: key, present: true}, nil
}

// Key reports the selected key and whether a selection is present.
func (selection SelectedKey[K]) Key() (K, bool) {
	if !selection.present {
		var zero K
		return zero, false
	}
	return selection.key, true
}

// KeySelector observes an optional selection source and routes selection changes
// only to active readers subscribed to the affected keys. Create one with
// NewKeySelector and query it with IsSelected on the owning application's UI
// thread.
type KeySelector[K comparable] struct {
	node                 derivedNode
	input                ReadSource[SelectedKey[K]]
	value, previous      SelectedKey[K]
	valid, previousValid bool
	keyCheck             keyCheckKind
	entries              map[K]*selectorKeyEntry[K]
	windows              map[*windowRuntime]*selectorAnchor
	downstream           map[*valueReader]*selectorAnchor
}

func (*KeySelector[K]) observablePropPtr()   {}
func (*KeySelector[K]) observableStateType() {}

type selectorKeyEntry[K comparable] struct {
	source   valueSource
	dep      any // holds selectorKeyEdge(this entry); addressed by valueRead.dep
	selector *KeySelector[K]
	key      K
	staged   int
	matched  bool
}

// selectorAnchor wakes one window or marks a downstream Derived when the
// selector's upstream value needs to stabilize. Key entries publish actual
// selection changes to subscribed readers after stabilization.
type selectorAnchor struct {
	reader         valueReader
	active, staged int
	linked         bool
}

// NewKeySelector returns a KeySelector observing source. source must not be nil.
func NewKeySelector[K comparable](source ReadSource[SelectedKey[K]]) *KeySelector[K] {
	if source == nil {
		panic("NewKeySelector requires a source")
	}
	s := &KeySelector[K]{
		input:    source,
		keyCheck: keyCheckOf[K](),
	}
	s.node.initialize(s)
	return s
}

// IsSelected reports whether key equals the current selection from source.
// Tracked reads in Render, Build, list rows, Canvas and Derived computations
// subscribe only to key, waking when key enters or leaves the selection. Event
// handlers read without subscribing.
func (s *KeySelector[K]) IsSelected(at ReadContext, key K) bool {
	if s == nil || s.input == nil {
		panic("KeySelector.IsSelected requires NewKeySelector")
	}
	if s.keyCheck != keyCheckNone {
		mustValidSelectorKey(key, s.keyCheck)
	}
	n := &s.node
	if clock, ok := at.(*derivedClock); ok {
		clock.checkActive()
		n.source.checkOwner(clock.domain)
		if clock.readOnly {
			return s.readOnlyMatches(clock.domain, clock, clock.notifyWindow, key)
		}
		return s.readDerived(clock, key)
	}

	w, readerKey := valueReadAt(at)
	domain := w.app.valueDomain()
	n.source.checkOwner(domain)
	if w.rechecking || w.verifying() {
		return s.readOnlyMatches(domain, nil, w, key)
	}
	if w.verifyNotify && domain.notifyWindow == nil {
		domain.notifyWindow = w
		defer func() { domain.notifyWindow = nil }()
	}
	if readerKey.phase != valueUntracked {
		n.source.bind(domain)
	}
	n.pull(domain)
	selected := s.matches(key)
	if readerKey.phase != valueUntracked {
		entry := s.entry(domain, key)
		if reader := entry.source.trackDep(w, readerKey, &entry.dep); reader != nil {
			entry.stage(reader)
			if w.verifyIncremental {
				reader.snapshot(func() bool {
					return s.readOnlyMatches(domain, nil, w, key) == selected
				})
			}
		}
	}
	return selected
}

func (s *KeySelector[K]) matches(key K) bool {
	return s.valid && s.value.present && s.value.key == key
}

func sameSelectedKey[K comparable](a, b SelectedKey[K]) bool {
	if a.present != b.present {
		return false
	}
	if !a.present {
		return true
	}
	return a.key == b.key
}

func (s *KeySelector[K]) readDerived(clock *derivedClock, key K) bool {
	n := &s.node
	n.checkCycle()
	if clock.tracking {
		n.source.bind(clock.domain)
	}
	entry := s.entries[key]
	if entry == nil {
		if clock.tracking {
			entry = s.entry(clock.domain, key)
		} else {
			entry = s.findOrNewTempEntry(clock, key)
		}
	}
	before := len(clock.reader.next)
	index := clock.read(&entry.source, &entry.dep)
	entry.stageClockRead(clock, before)
	entry.pullSelectorInput(clock.domain)
	if index >= 0 {
		clock.reader.next[index].version = entry.source.version
	}
	return entry.matched
}

// findOrNewTempEntry reuses an unregistered entry already read by this
// computation, including condition dependencies a derived model records
// outside the next read set, so repeated reads stay linear.
func (s *KeySelector[K]) findOrNewTempEntry(clock *derivedClock, key K) *selectorKeyEntry[K] {
	if clock.tempEdges != nil {
		deps, edgeMap := clock.tempEdges.activeTempEdges()
		if edgeMap != nil {
			if old, ok := clock.lookupTempEdge(s, key).(*selectorKeyEntry[K]); ok && old.selector == s && old.key == key {
				return old
			}
		} else {
			for i := range deps {
				if dep := deps[i].read.dep; dep != nil {
					if old, ok := (*dep).(*selectorKeyEntry[K]); ok && old.selector == s && old.key == key {
						return old
					}
				}
			}
		}
	}
	if r := clock.reader; !clock.skipNextReads && len(r.next) > linearReadLimit {
		// Unbound reads have no registered entry to look up by key.
		if r.index.selectors == nil {
			r.index.selectors = make(map[condCanonicalKey]selectorKeyEdge)
		}
		entries := r.index.selectors
		if len(entries) == 0 {
			for _, read := range r.next {
				if edge := read.selectorEdge(); edge != nil {
					entries[edge.(canonicalKeyEdge).canonicalKey()] = edge
				}
			}
		}
		k := condCanonicalKey{owner: s, key: key}
		if old := entries[k]; old != nil {
			return old.(*selectorKeyEntry[K])
		}
		entry := s.newEntry(key)
		entries[k] = entry
		return entry
	}
	if !clock.skipNextReads {
		for _, read := range clock.reader.next {
			if old, ok := read.selectorEdge().(*selectorKeyEntry[K]); ok && old.selector == s && old.key == key {
				return old
			}
		}
	}
	return s.newEntry(key)
}

// stageClockRead keeps a registered entry alive until the computation
// commits its reads. A derived model's condition read bypasses the next read
// set, so it is staged when nothing else holds the entry.
func (e *selectorKeyEntry[K]) stageClockRead(clock *derivedClock, before int) {
	if clock.tracking && (len(clock.reader.next) != before || (clock.skipNextReads && e.staged == 0 && !e.source.hasReaders())) {
		e.stage(clock.reader)
		clock.domain.stagedSelectors = append(clock.domain.stagedSelectors, stagedSelectorRead{
			reader: clock.reader,
			edge:   e,
		})
	}
}

func (e *selectorKeyEntry[K]) selectorParent() *derivedNode { return &e.selector.node }

func (e *selectorKeyEntry[K]) canonicalReadFor(domain *valueDomain) (*valueSource, *any) {
	if e.selector != nil && domain != nil && e.selector.node.source.app.Load() == domain {
		if canonical := e.selector.entries[e.key]; canonical != nil {
			return &canonical.source, &canonical.dep
		}
	}
	return &e.source, &e.dep
}

func (e *selectorKeyEntry[K]) canonicalReadSourceFor(domain *valueDomain) *valueSource {
	s, _ := e.canonicalReadFor(domain)
	return s
}

func (e *selectorKeyEntry[K]) canonicalKey() condCanonicalKey {
	return condCanonicalKey{owner: e.selector, key: e.key}
}

func (e *selectorKeyEntry[K]) matchesCanonicalKey(owner any, key any) bool {
	s, okOwner := owner.(*KeySelector[K])
	if !okOwner || e.selector != s {
		return false
	}
	if key == nil {
		var zero K
		return any(zero) == nil && any(e.key) == nil
	}
	k, okKey := key.(K)
	return okKey && e.key == k
}

func (e *selectorKeyEntry[K]) bindSelector(domain *valueDomain) {
	e.source.bind(domain)
	e.selector.node.source.bind(domain)
}

func (e *selectorKeyEntry[K]) pullSelectorInput(domain *valueDomain) {
	e.selector.node.pull(domain)
	// A sleeping Derived can retain a former entry after its key bucket was
	// removed. Refresh that entry before comparing versions.
	e.updateMatch()
}

func (e *selectorKeyEntry[K]) verifySelectorInputs() {
	e.selector.node.verifyInputs()
}

func (e *selectorKeyEntry[K]) updateMatch() {
	matched := e.selector.matches(e.key)
	if matched != e.matched {
		e.matched = matched
		if frameMetricsEnabled {
			if domain := e.source.app.Load(); domain != nil {
				domain.countKeySelectorMetric(keySelectorInvalidations, keySelectorSubscriberCount(&e.source))
			}
		}
		e.source.notifyChanged(causeDerived)
	}
}

func keySelectorSubscriberCount(s *valueSource) int {
	n := len(s.others)
	if s.first != nil {
		n++
	}
	return n
}

func (s *KeySelector[K]) newEntry(key K) *selectorKeyEntry[K] {
	e := &selectorKeyEntry[K]{
		selector: s,
		key:      key,
		matched:  s.matches(key),
	}
	e.dep = selectorKeyEdge(e)
	return e
}

func (s *KeySelector[K]) entry(domain *valueDomain, key K) *selectorKeyEntry[K] {
	if entry := s.entries[key]; entry != nil {
		return entry
	}
	entry := s.newEntry(key)
	entry.register(domain)
	return entry
}

func (e *selectorKeyEntry[K]) register(domain *valueDomain) {
	e.source.bind(domain)
	s := e.selector
	if s.entries == nil {
		s.entries = make(map[K]*selectorKeyEntry[K])
	}
	s.entries[e.key] = e
}

func selectorDomain(r *valueReader) *valueDomain {
	if r.phase == valueDerived {
		return r.target.(*derivedNode).source.app.Load()
	}
	return r.w.app.values
}

func (s *KeySelector[K]) anchor(r *valueReader) *selectorAnchor {
	if r.phase == valueDerived {
		return s.downstream[r]
	}
	return s.windows[r.w]
}

func (s *KeySelector[K]) ensureAnchor(r *valueReader) *selectorAnchor {
	if anchor := s.anchor(r); anchor != nil {
		return anchor
	}
	key := valueReaderKey{phase: valueRender}
	if r.phase == valueDerived {
		key = r.valueReaderKey
	}
	anchor := &selectorAnchor{
		reader: valueReader{w: r.w, valueReaderKey: key, reads: []valueRead{{source: &s.node.source}}},
	}
	if r.phase == valueDerived {
		if s.downstream == nil {
			s.downstream = make(map[*valueReader]*selectorAnchor)
		}
		s.downstream[r] = anchor
	} else {
		if s.windows == nil {
			s.windows = make(map[*windowRuntime]*selectorAnchor)
		}
		s.windows[r.w] = anchor
	}
	return anchor
}

func (e *selectorKeyEntry[K]) stage(r *valueReader) {
	e.staged++
	e.selector.ensureAnchor(r).staged++
}

func (e *selectorKeyEntry[K]) subscribeSelector(r *valueReader, index int) {
	s := e.selector
	domain := selectorDomain(r)
	stale := false
	if r.phase == valueDerived {
		read := &r.reads[index]
		stale = read.version != e.source.version
		if canonical := s.entries[e.key]; canonical == nil {
			e.register(domain)
			if matched := s.matches(e.key); matched != e.matched {
				e.matched = matched
				e.source.version++
				stale = true
			}
		} else if canonical != e {
			stale = stale || e.matched != canonical.matched
			e = canonical
			read.source, read.dep, read.version = &e.source, &e.dep, e.source.version
		}
	}
	e.source.subscribe(r, index)
	anchor := s.ensureAnchor(r)
	anchor.active++
	if !anchor.linked {
		s.node.source.bind(domain)
		first := !s.node.source.hasReaders()
		s.node.source.subscribe(&anchor.reader, 0)
		anchor.linked = true
		if first {
			s.node.activate()
		}
	}
	if stale && r.phase == valueDerived {
		r.target.(*derivedNode).mark(true)
	}
}

func (e *selectorKeyEntry[K]) unsubscribeSelector(r *valueReader, index int) {
	e.source.unsubscribe(r, index)
	s := e.selector
	anchor := s.anchor(r)
	anchor.active--
	e.removeIfUnused()
	s.removeAnchorIfUnused(r, anchor)
}

func (e *selectorKeyEntry[K]) releaseSelectorStaged(r *valueReader) {
	e.staged--
	s := e.selector
	anchor := s.anchor(r)
	anchor.staged--
	e.removeIfUnused()
	s.removeAnchorIfUnused(r, anchor)
}

func (e *selectorKeyEntry[K]) removeIfUnused() {
	if e.source.hasReaders() || e.staged != 0 {
		return
	}
	s := e.selector
	delete(s.entries, e.key)
	if len(s.entries) == 0 {
		s.entries = nil
	}
}

func (s *KeySelector[K]) removeAnchorIfUnused(r *valueReader, anchor *selectorAnchor) {
	if anchor.active != 0 || anchor.staged != 0 {
		return
	}
	if r.phase == valueDerived {
		delete(s.downstream, r)
		if len(s.downstream) == 0 {
			s.downstream = nil
		}
	} else {
		delete(s.windows, r.w)
		if len(s.windows) == 0 {
			s.windows = nil
		}
	}
	if anchor.linked {
		s.node.source.unsubscribe(&anchor.reader, 0)
		if !s.node.source.hasReaders() {
			s.node.deactivate()
		}
	}
}

func (s *KeySelector[K]) recompute(clock *derivedClock) bool {
	if frameMetricsEnabled {
		clock.domain.countKeySelectorMetric(keySelectorUpstreamComputes, 1)
	}
	next := s.input.Get(clock)
	if next.present && s.keyCheck != keyCheckNone {
		mustValidSelectorKey(next.key, s.keyCheck)
	}
	if w := clock.domain.notifyWindow; w != nil {
		again := s.readOnly(clock.domain, nil, nil)
		if !sameSelectedKey(next, again) {
			w.reportUnstable(fmt.Sprintf("key selector %p", &s.node), "compute", "the results differ")
		}
	}
	if s.valid && sameSelectedKey(s.value, next) {
		return false
	}
	s.previous, s.previousValid = s.value, s.valid
	s.value, s.valid = next, true
	return true
}

func (s *KeySelector[K]) publishDerivedChange(failed bool) {
	if failed {
		for _, entry := range s.entries {
			entry.source.notifyChanged(causeDerived)
		}
		return
	}
	if len(s.entries) == 0 {
		return
	}
	hasOld := s.previousValid && s.previous.present
	hasNew := s.value.present
	if frameMetricsEnabled {
		lookups := 0
		if hasOld {
			lookups++
		}
		if hasNew {
			lookups++
		}
		if lookups > 0 {
			if domain := s.node.source.app.Load(); domain != nil {
				domain.countKeySelectorMetric(keySelectorKeyLookups, lookups)
			}
		}
	}
	if hasOld {
		if entry := s.entries[s.previous.key]; entry != nil {
			entry.updateMatch()
		}
	}
	if hasNew {
		if entry := s.entries[s.value.key]; entry != nil {
			entry.updateMatch()
		}
	}
}

func (s *KeySelector[K]) readOnly(domain *valueDomain, parent *derivedClock, w *windowRuntime) SelectedKey[K] {
	value := evaluateChecked(domain, parent, w, &s.node, s.input.Get)
	if value.present && s.keyCheck != keyCheckNone {
		mustValidSelectorKey(value.key, s.keyCheck)
	}
	if s.valid && s.node.status == derivedClean && w != nil && w.recheckingDerivedReuse && !sameSelectedKey(s.value, value) {
		w.reportMissingDerived(&s.node)
	}
	return value
}

func (s *KeySelector[K]) readOnlyMatches(domain *valueDomain, parent *derivedClock, w *windowRuntime, key K) bool {
	value := s.readOnly(domain, parent, w)
	return value.present && value.key == key
}
