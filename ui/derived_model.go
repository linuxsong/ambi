package ui

import (
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"strings"
)

type derivedModelMode uint8

const (
	derivedModelFilter derivedModelMode = iota
	derivedModelSort
)

type condDepSlot struct {
	read     valueRead
	refCount int
}

type condDepStore struct {
	condDeps    []condDepSlot
	condDepIdx  map[*valueSource]int
	condEdgeIdx map[condCanonicalKey]int
	capDeps     *[]condDepSlot
	capDepIdx   *map[*valueSource]int
	capEdgeIdx  *map[condCanonicalKey]int
}

func (s *condDepStore) activeTempEdges() ([]condDepSlot, map[condCanonicalKey]int) {
	if s == nil {
		return nil, nil
	}
	if s.capDeps != nil {
		if s.capEdgeIdx != nil {
			return *s.capDeps, *s.capEdgeIdx
		}
		return *s.capDeps, nil
	}
	return s.condDeps, s.condEdgeIdx
}

func (s *condDepStore) lookupEdge(owner any, key any) any {
	if s == nil || owner == nil {
		return nil
	}
	deps, edgeMap := s.activeTempEdges()
	if edgeMap != nil {
		return lookupEdgeInMap(deps, edgeMap, owner, key)
	}
	for i := range deps {
		dep := deps[i].read.dep
		if dep == nil {
			continue
		}
		if ek, ok := (*dep).(canonicalKeyEdge); ok && ek.matchesCanonicalKey(owner, key) {
			return *dep
		}
	}
	return nil
}

func (s *condDepStore) lookupEdgeMap(owner any, key any) any {
	if s == nil || owner == nil {
		return nil
	}
	deps, edgeMap := s.activeTempEdges()
	if edgeMap == nil {
		return nil
	}
	return lookupEdgeInMap(deps, edgeMap, owner, key)
}

func lookupEdgeInMap(deps []condDepSlot, edgeMap map[condCanonicalKey]int, owner any, key any) any {
	if idx, ok := edgeMap[condCanonicalKey{owner: owner, key: key}]; ok && idx >= 0 && idx < len(deps) {
		if dep := deps[idx].read.dep; dep != nil {
			return *dep
		}
	}
	return nil
}

type derivedEntry[T any] struct {
	item      T
	key       string
	rowVer    uint64
	srcVer    uint64
	srcOrder  uint64
	depMask   uint64
	extraDeps []int
	included  bool
	srcNode   orderRBNode[derivedEntry[T]]
	outNode   orderRBNode[derivedEntry[T]]
}

func getEntryOrderTag[T any](e *derivedEntry[T]) uint64 { return e.srcOrder }
func setEntryOrderTag[T any](e *derivedEntry[T], v uint64) {
	e.srcOrder = v
}

type derivedModelCore[T any] struct {
	mode        derivedModelMode
	node        derivedNode
	notifier    ModelNotifier
	source      ListModel[T]
	srcNotifier *ModelNotifier
	srcKeyed    keyedVersionModel

	match   func(ReadContext, T) bool
	compare func(ReadContext, T, T) int

	srcTree orderRBTree[derivedEntry[T]]
	outTree orderRBTree[derivedEntry[T]]
	byKey   map[string]*derivedEntry[T]

	srcDeltaSeq       uint64
	srcChangeSeq      uint64
	srcChangeVer      uint64
	nextRowVer        uint64
	initialized       bool
	needFullReconcile bool
	// outputInvalid marks srcTree, outTree, byKey and row versions as no
	// longer a trusted baseline after a failed recomputation. The next full
	// reconcile republishes everything as a Reset.
	outputInvalid bool
	pure          bool

	windows    map[*windowRuntime]*selectorAnchor
	downstream map[*valueReader]*selectorAnchor

	pendingPublish bool
	pubDeltas      []modelDelta
	pubReset       bool
	pubReorder     bool
	pubLenChanged  bool
	pubStruct      bool
	pubChangedKeys []string
	pubEdgeKeys    []string

	scratch *valueDomain

	condDepStore
	touchedCond      []int
	pendingCondSub   []int
	condReadFn       func(*valueSource, *any)
	freeCondCount    int
	sortChurnCount   int
	condDirty        bool
	condSubscribed   bool
	condDepsMutated  bool
	hasSrcCondDep    bool
	srcEdgesBound    bool
	srcStructReadIdx int
	srcChangeReadIdx int

	stepCounter *int
	cmpCounter  *int
	// condVisitCounter counts visits to condition dependency slots in tests.
	condVisitCounter *int
}

func (c *derivedModelCore[T]) init(
	mode derivedModelMode,
	source ListModel[T],
	match func(ReadContext, T) bool,
	compare func(ReadContext, T, T) int,
) {
	c.mode = mode
	c.source = source
	c.match = match
	c.compare = compare
	c.condReadFn = c.recordCondRead
	c.condDirty = true
	c.nextRowVer = 2
	c.pure = pureValueType(reflect.TypeFor[T]())
	c.node.initialize(c)
	c.notifier.setHost(c)
	if om, ok := any(source).(observableListModel); ok {
		if n := om.modelNotifier(); n != nil {
			c.srcNotifier = n
			n.enableRowChanges()
		}
	}
	if km, ok := any(source).(keyedVersionModel); ok && c.srcNotifier != nil {
		c.srcKeyed = km
	}
}

func (c *derivedModelCore[T]) allocRowVer() uint64 {
	v := c.nextRowVer
	c.nextRowVer++
	return v
}

func (c *derivedModelCore[T]) modelName() string {
	if c.mode == derivedModelSort {
		return "SortedModel"
	}
	return "FilteredModel"
}

func (c *derivedModelCore[T]) upstreamCore() *derivedModelCore[T] {
	switch s := any(c.source).(type) {
	case *FilteredModel[T]:
		if s != nil {
			return &s.core
		}
	case *SortedModel[T]:
		if s != nil {
			return &s.core
		}
	}
	return nil
}

func (c *derivedModelCore[T]) sourceLen() int {
	if up := c.upstreamCore(); up != nil {
		return up.lenWith(c.node.clock.domain)
	}
	if c.source == nil {
		return 0
	}
	return c.source.Len()
}

func (c *derivedModelCore[T]) sourceKey(index int) string {
	if up := c.upstreamCore(); up != nil {
		return up.keyAtWith(c.node.clock.domain, index, up.modelName())
	}
	return c.source.Key(index)
}

func (c *derivedModelCore[T]) sourceItem(index int) T {
	if up := c.upstreamCore(); up != nil {
		return up.itemAtWith(c.node.clock.domain, index, up.modelName())
	}
	return c.source.Item(index)
}

func (c *derivedModelCore[T]) hostNode() *derivedNode {
	return &c.node
}

// bindHost claims the model, its notifier and its source notifier for
// domain. A conflicting owner panics at the first claim that fails; claims
// made before it stay, as for Derived.
func (c *derivedModelCore[T]) bindHost(domain *valueDomain) {
	if domain == nil {
		return
	}
	c.node.source.bind(domain)
	c.notifier.bind(domain)
	if c.srcNotifier != nil {
		c.srcNotifier.bind(domain)
	}
}

func (c *derivedModelCore[T]) pullHost(domain *valueDomain) {
	if domain == nil {
		return
	}
	c.node.pull(domain)
}

func (c *derivedModelCore[T]) verifyHostInputs() {
	c.node.verifyInputs()
}

func (c *derivedModelCore[T]) isPrimarySrcEdge(s *valueSource) bool {
	if c.srcNotifier == nil || s == nil {
		return false
	}
	if s == &c.srcNotifier.structSrc {
		return true
	}
	ext := c.srcNotifier.ext
	return ext != nil && ext.changeEnabled && s == &ext.changeSrc
}

func (c *derivedModelCore[T]) isCondSourceFromPrimary(s *valueSource, dep *any) bool {
	if c.srcNotifier == nil || s == nil {
		return false
	}
	if s == &c.srcNotifier.structSrc || s == &c.srcNotifier.lenSrc {
		return true
	}
	if ext := c.srcNotifier.ext; ext != nil && ext.changeEnabled && s == &ext.changeSrc {
		return true
	}
	if h := c.srcNotifier.host(); h != nil {
		if host := h.hostNode(); host != nil && s == &host.source {
			return true
		}
	}
	if dep != nil {
		if mb, ok := (*dep).(*modelRowBucket); ok && mb.notifier == c.srcNotifier {
			return true
		}
	}
	return false
}

// computeHasSrcCondDep reports whether a condition read the source's
// structure or row-change track, the edges the model itself consumes.
// Other reads of the source (its length, a row bucket) are subscribed like
// any condition dependency and invalidate the model on their own change.
func (c *derivedModelCore[T]) computeHasSrcCondDep() bool {
	for i := range c.condDeps {
		c.countCondVisit()
		slot := &c.condDeps[i]
		if slot.refCount > 0 && c.isPrimarySrcEdge(slot.read.source) {
			return true
		}
	}
	return false
}

func (c *derivedModelCore[T]) countCondVisit() {
	if c.condVisitCounter != nil {
		*c.condVisitCounter++
	}
}

func (c *derivedModelCore[T]) hasCondSource(s *valueSource) bool {
	if len(c.condDeps) == 0 || s == nil {
		return false
	}
	if c.condDepIdx != nil {
		_, ok := c.condDepIdx[s]
		return ok
	}
	for i := range c.condDeps {
		slot := &c.condDeps[i]
		if slot.refCount > 0 && slot.read.source == s {
			return true
		}
	}
	return false
}

func (c *derivedModelCore[T]) invalidateFromSource(s *valueSource) {
	if s == nil {
		c.condDirty = true
		return
	}
	if c.isPrimarySrcEdge(s) && !c.hasSrcCondDep && !c.hasCondSource(s) {
		return
	}
	c.condDirty = true
}

func (c *derivedModelCore[T]) invalidateFromNode(sender *derivedNode) {
	if sender != nil && c.srcNotifier != nil {
		if h := c.srcNotifier.host(); h != nil && sender == h.hostNode() && !c.hasSrcCondDep {
			return
		}
	}
	c.condDirty = true
}

func (c *derivedModelCore[T]) locateSrcReadIndices(reads []valueRead) {
	c.srcEdgesBound = false
	c.srcStructReadIdx = -1
	c.srcChangeReadIdx = -1
	if c.srcNotifier == nil {
		return
	}
	ext := c.srcNotifier.ext
	if ext == nil || !ext.changeEnabled {
		return
	}
	structSrc := &c.srcNotifier.structSrc
	changeSrc := &ext.changeSrc
	for i := range reads {
		switch reads[i].source {
		case structSrc:
			c.srcStructReadIdx = i
		case changeSrc:
			c.srcChangeReadIdx = i
		}
	}
	c.srcEdgesBound = c.srcStructReadIdx >= 0 && c.srcChangeReadIdx >= 0
}

func (c *derivedModelCore[T]) onActivate() {
	domain := c.node.source.app.Load()
	if len(c.condDeps) > 0 {
		slotMap := make([]int, len(c.condDeps))
		newDeps := make([]condDepSlot, 0, len(c.condDeps))
		newIdx := make(map[*valueSource]int, len(c.condDeps))
		migrated := false
		stale := false
		for i := range c.condDeps {
			slot := c.condDeps[i]
			if slot.refCount <= 0 || slot.read.source == nil {
				slotMap[i] = -1
				migrated = true
				continue
			}
			cs, cdep := canonicalizeReadFor(domain, slot.read.source, slot.read.dep)
			if cs != slot.read.source || cdep != slot.read.dep {
				migrated = true
			}
			if slot.read.version != cs.version {
				stale = true
			}
			if existing, ok := newIdx[cs]; ok {
				migrated = true
				newDeps[existing].refCount += slot.refCount
				if slot.read.version != cs.version && newDeps[existing].read.version == cs.version {
					newDeps[existing].read.version = slot.read.version
				}
				slotMap[i] = existing
				continue
			}
			idx := len(newDeps)
			if idx != i {
				migrated = true
			}
			slot.read.source = cs
			slot.read.dep = cdep
			newDeps = append(newDeps, slot)
			newIdx[cs] = idx
			slotMap[i] = idx
		}
		if migrated {
			if c.mode == derivedModelFilter {
				for i := range newDeps {
					newDeps[i].refCount = 0
				}
				for _, e := range c.byKey {
					oldMask, oldExtra := e.depMask, e.extraDeps
					e.depMask = 0
					e.extraDeps = nil
					for oldMask != 0 {
						tz := bits.TrailingZeros64(oldMask)
						oldMask &^= uint64(1) << uint(tz)
						if tz < len(slotMap) && slotMap[tz] >= 0 {
							c.attachEntrySlot(e, slotMap[tz], &newDeps)
						}
					}
					for _, oldIdx := range oldExtra {
						if oldIdx >= 0 && oldIdx < len(slotMap) && slotMap[oldIdx] >= 0 {
							c.attachEntrySlot(e, slotMap[oldIdx], &newDeps)
						}
					}
				}
			} else {
				for i := range newDeps {
					newDeps[i].refCount = 1
				}
			}
		}
		c.condDeps = newDeps
		c.freeCondCount = 0
		c.pendingCondSub = c.pendingCondSub[:0]
		if len(newDeps) > 8 {
			c.condDepIdx = newIdx
			c.condEdgeIdx = buildCondEdgeMap(newDeps)
		} else {
			c.condDepIdx = nil
			c.condEdgeIdx = nil
		}
		if stale {
			c.condDirty = true
			c.node.mark(true)
		}
	} else {
		c.condDepIdx = nil
		c.condEdgeIdx = nil
	}
	c.hasSrcCondDep = c.computeHasSrcCondDep()
	c.locateSrcReadIndices(c.node.reader.reads)
	if c.initialized && !c.needFullReconcile && c.srcNotifier != nil {
		if ext := c.srcNotifier.ext; ext != nil && ext.changeEnabled && !ext.changePaused &&
			c.srcNotifier.changeVersion() == c.srcChangeVer {
			// This reader was already reconciled to the source's current change version
			// before change tracking resumed; advance past the resume watermark bump so
			// the next incremental row change is not forced into a full reconcile.
			c.srcChangeSeq = c.srcNotifier.changeSeq()
		}
	}
	c.condSubscribed = true
	if c.node.status != derivedClean {
		c.condDirty = true
	}
}

func (c *derivedModelCore[T]) onDeactivate() {
	c.condSubscribed = false
	c.condDirty = true
	c.srcEdgesBound = false
}

func (c *derivedModelCore[T]) anchor(r *valueReader) *selectorAnchor {
	if r.phase == valueDerived {
		return c.downstream[r]
	}
	return c.windows[r.w]
}

func (c *derivedModelCore[T]) ensureAnchor(r *valueReader) *selectorAnchor {
	if anchor := c.anchor(r); anchor != nil {
		return anchor
	}
	key := valueReaderKey{phase: valueRender}
	if r.phase == valueDerived {
		key = r.valueReaderKey
	}
	anchor := &selectorAnchor{
		reader: valueReader{w: r.w, valueReaderKey: key, reads: []valueRead{{source: &c.node.source}}},
	}
	if r.phase == valueDerived {
		if c.downstream == nil {
			c.downstream = make(map[*valueReader]*selectorAnchor)
		}
		c.downstream[r] = anchor
	} else {
		if c.windows == nil {
			c.windows = make(map[*windowRuntime]*selectorAnchor)
		}
		c.windows[r.w] = anchor
	}
	return anchor
}

func (c *derivedModelCore[T]) removeAnchorIfUnused(r *valueReader, anchor *selectorAnchor) {
	if anchor == nil || anchor.active != 0 || anchor.staged != 0 {
		return
	}
	if r.phase == valueDerived {
		delete(c.downstream, r)
		if len(c.downstream) == 0 {
			c.downstream = nil
		}
	} else {
		delete(c.windows, r.w)
		if len(c.windows) == 0 {
			c.windows = nil
		}
	}
	if anchor.linked {
		c.node.source.unsubscribe(&anchor.reader, 0)
		if !c.node.source.hasReaders() {
			c.node.deactivate()
		}
	}
}

func (c *derivedModelCore[T]) stageHostReader(r *valueReader) {
	c.ensureAnchor(r).staged++
}

func (c *derivedModelCore[T]) subscribeHostReader(r *valueReader) {
	domain := selectorDomain(r)
	anchor := c.ensureAnchor(r)
	anchor.active++
	if !anchor.linked {
		c.bindHost(domain)
		first := !c.node.source.hasReaders()
		c.node.source.subscribe(&anchor.reader, 0)
		anchor.linked = true
		if first {
			c.node.activate()
		}
	}
}

func (c *derivedModelCore[T]) unsubscribeHostReader(r *valueReader) {
	anchor := c.anchor(r)
	if anchor == nil {
		return
	}
	anchor.active--
	c.removeAnchorIfUnused(r, anchor)
}

func (c *derivedModelCore[T]) releaseHostStaged(r *valueReader) {
	anchor := c.anchor(r)
	if anchor == nil {
		return
	}
	anchor.staged--
	c.removeAnchorIfUnused(r, anchor)
}

// contextlessDomain returns the scratch domain used to evaluate this model
// for a contextless read while it is not bound to an application.
func (c *derivedModelCore[T]) contextlessDomain() *valueDomain {
	if c.scratch == nil {
		c.scratch = &valueDomain{contextless: true}
	}
	return c.scratch
}

// pullContextless brings the model up to date for a ListModel read without a
// context (Len, Key, Item, IndexOf). Such reads never claim an owner and are
// legal only on the owning application's UI goroutine (ADR-089 §4.2.3). A
// bound model recomputes in its own application; an unbound one in a scratch
// domain that binds nothing.
func (c *derivedModelCore[T]) pullContextless() {
	if owner := c.node.source.app.Load(); owner != nil {
		if owner.phase == valueAppCheck || (owner.notifyWindow != nil && (owner.notifyWindow.rechecking || owner.notifyWindow.verifying())) {
			return
		}
		c.node.pull(owner)
		return
	}
	c.node.pull(c.contextlessDomain())
}

// pullWith brings an upstream model up to date for a downstream evaluation
// in domain; nil means a contextless read.
func (c *derivedModelCore[T]) pullWith(domain *valueDomain) {
	if domain == nil {
		c.pullContextless()
		return
	}
	c.node.pull(domain)
}

func (c *derivedModelCore[T]) syncBeforeRead(at ReadContext) {
	if at == nil {
		c.pullContextless()
		return
	}
	if clock, ok := at.(*derivedClock); ok {
		clock.checkActive()
		c.node.source.checkOwner(clock.domain)
		if clock.readOnly {
			return
		}
		if clock.tracking {
			c.bindHost(clock.domain)
		}
		c.node.pull(clock.domain)
		return
	}
	w, readerKey := valueReadAt(at)
	domain := w.app.valueDomain()
	c.node.source.checkOwner(domain)
	if w.rechecking || w.verifying() {
		return
	}
	if w.verifyNotify && domain.notifyWindow == nil {
		domain.notifyWindow = w
		defer func() { domain.notifyWindow = nil }()
	}
	if readerKey.phase != valueUntracked {
		c.bindHost(domain)
	}
	c.node.pull(domain)
}

func (c *derivedModelCore[T]) activeCondTarget() (*[]condDepSlot, *map[*valueSource]int) {
	if c.capDeps != nil {
		return c.capDeps, c.capDepIdx
	}
	return &c.condDeps, &c.condDepIdx
}

func (c *derivedModelCore[T]) activeCondEdgeMap() *map[condCanonicalKey]int {
	if c.capDeps != nil {
		return c.capEdgeIdx
	}
	return &c.condEdgeIdx
}

func buildCondDepMap(deps []condDepSlot) map[*valueSource]int {
	m := make(map[*valueSource]int, len(deps)+4)
	for i := range deps {
		if s := deps[i].read.source; s != nil {
			m[s] = i
		}
	}
	return m
}

func buildCondEdgeMap(deps []condDepSlot) map[condCanonicalKey]int {
	var m map[condCanonicalKey]int
	for i := range deps {
		dep := deps[i].read.dep
		if deps[i].read.source == nil || dep == nil {
			continue
		}
		if ek, ok := (*dep).(canonicalKeyEdge); ok {
			if m == nil {
				m = make(map[condCanonicalKey]int, len(deps)+4)
			}
			m[ek.canonicalKey()] = i
		}
	}
	return m
}

func (c *derivedModelCore[T]) migrateCondSlot(deps *[]condDepSlot, idxMap *map[*valueSource]int, idx int, source *valueSource, dep *any) {
	oldSrc := (*deps)[idx].read.source
	if *idxMap != nil {
		delete(*idxMap, oldSrc)
		(*idxMap)[source] = idx
	}
	(*deps)[idx].read.source = source
	(*deps)[idx].read.dep = dep
	if c.capDeps == nil {
		c.condDepsMutated = true
	}
}

func (c *derivedModelCore[T]) ensureCondSlot(source *valueSource, dep *any) int {
	domain := c.node.source.app.Load()
	deps, idxMap := c.activeCondTarget()
	edgeMap := c.activeCondEdgeMap()
	source, dep = canonicalizeReadFor(domain, source, dep)
	if *idxMap != nil {
		if idx, ok := (*idxMap)[source]; ok {
			(*deps)[idx].read.dep = dep
			return idx
		}
	} else {
		for i := range *deps {
			if (*deps)[i].read.source == source {
				(*deps)[i].read.dep = dep
				return i
			}
		}
	}
	var edgeKey condCanonicalKey
	hasEdgeKey := false
	if dep != nil {
		if ek, ok := (*dep).(canonicalKeyEdge); ok {
			edgeKey = ek.canonicalKey()
			hasEdgeKey = true
			if edgeMap != nil && *edgeMap != nil {
				if idx, ok := (*edgeMap)[edgeKey]; ok {
					c.migrateCondSlot(deps, idxMap, idx, source, dep)
					return idx
				}
			} else if edgeMap != nil && len(*deps) > 8 {
				*edgeMap = buildCondEdgeMap(*deps)
				if *edgeMap != nil {
					if idx, ok := (*edgeMap)[edgeKey]; ok {
						c.migrateCondSlot(deps, idxMap, idx, source, dep)
						return idx
					}
				}
			} else {
				for i := range *deps {
					oldSrc := (*deps)[i].read.source
					oldDep := (*deps)[i].read.dep
					if oldSrc == nil || oldDep == nil {
						continue
					}
					if oldEK, ok := (*oldDep).(canonicalKeyEdge); ok && oldEK.matchesCanonicalKey(edgeKey.owner, edgeKey.key) {
						c.migrateCondSlot(deps, idxMap, i, source, dep)
						return i
					}
				}
			}
		} else {
			switch (*dep).(type) {
			case canonicalReadEdge, canonicalSourceEdge:
				for i := range *deps {
					oldSrc := (*deps)[i].read.source
					if oldSrc == nil {
						continue
					}
					if canonicalReadSourceFor(domain, oldSrc, (*deps)[i].read.dep) == source {
						c.migrateCondSlot(deps, idxMap, i, source, dep)
						return i
					}
				}
			}
		}
	}
	freeIdx := -1
	if c.capDeps == nil && c.freeCondCount > 0 {
		for i := range *deps {
			if (*deps)[i].read.source == nil && (*deps)[i].refCount == 0 {
				freeIdx = i
				break
			}
		}
	}
	slot := condDepSlot{read: valueRead{source: source, dep: dep, version: source.version}}
	var idx int
	if freeIdx >= 0 {
		(*deps)[freeIdx] = slot
		c.freeCondCount--
		idx = freeIdx
	} else {
		idx = len(*deps)
		*deps = append(*deps, slot)
	}
	if *idxMap == nil && len(*deps) > 8 {
		*idxMap = buildCondDepMap(*deps)
	} else if *idxMap != nil {
		(*idxMap)[source] = idx
	}
	if hasEdgeKey && edgeMap != nil {
		if *edgeMap == nil && len(*deps) > 8 {
			*edgeMap = buildCondEdgeMap(*deps)
		}
		if *edgeMap != nil {
			(*edgeMap)[edgeKey] = idx
		}
	}
	if c.capDeps == nil {
		if dep == nil && c.condSubscribed && c.srcEdgesBound && c.node.source.hasReaders() && !c.isCondSourceFromPrimary(source, dep) {
			c.pendingCondSub = append(c.pendingCondSub, idx)
		} else {
			c.condDepsMutated = true
		}
	}
	return idx
}

func (c *derivedModelCore[T]) recordCondRead(source *valueSource, dep *any) {
	source, dep = canonicalizeReadFor(c.node.source.app.Load(), source, dep)
	idx := c.ensureCondSlot(source, dep)
	if c.mode == derivedModelSort && c.capDeps != nil {
		(*c.capDeps)[idx].refCount = 1
		return
	}
	if c.capDeps == nil && idx < len(c.condDeps) {
		slot := &c.condDeps[idx]
		if c.mode == derivedModelSort {
			slot.refCount = 1
		}
		if slot.read.source != nil && slot.read.version != slot.read.source.version {
			c.condDepsMutated = true
		}
	}
	for _, existing := range c.touchedCond {
		if existing == idx {
			return
		}
	}
	c.touchedCond = append(c.touchedCond, idx)
}

func (c *derivedModelCore[T]) releaseCondSlot(idx int) {
	if idx < 0 || idx >= len(c.condDeps) {
		return
	}
	slot := &c.condDeps[idx]
	if slot.refCount > 0 {
		slot.refCount--
		if slot.refCount == 0 {
			if c.condDepIdx != nil && slot.read.source != nil {
				delete(c.condDepIdx, slot.read.source)
			}
			if c.condEdgeIdx != nil && slot.read.dep != nil {
				if ek, ok := (*slot.read.dep).(canonicalKeyEdge); ok {
					delete(c.condEdgeIdx, ek.canonicalKey())
				}
			}
			*slot = condDepSlot{}
			c.freeCondCount++
			c.condDepsMutated = true
		}
	}
}

func (c *derivedModelCore[T]) attachEntrySlot(e *derivedEntry[T], slotIdx int, deps *[]condDepSlot) {
	if slotIdx < 0 || slotIdx >= len(*deps) {
		return
	}
	if slotIdx < 64 {
		bit := uint64(1) << uint(slotIdx)
		if e.depMask&bit != 0 {
			return
		}
		e.depMask |= bit
	} else {
		if slices.Contains(e.extraDeps, slotIdx) {
			return
		}
		e.extraDeps = append(e.extraDeps, slotIdx)
	}
	(*deps)[slotIdx].refCount++
}

func (c *derivedModelCore[T]) attachEntryCondDeps(e *derivedEntry[T], dep0 int, moreDeps []int, deps *[]condDepSlot) {
	if dep0 < 0 {
		return
	}
	c.attachEntrySlot(e, dep0, deps)
	for _, idx := range moreDeps {
		c.attachEntrySlot(e, idx, deps)
	}
}

func (c *derivedModelCore[T]) releaseDepSet(mask uint64, extra []int) {
	for mask != 0 {
		tz := bits.TrailingZeros64(mask)
		mask &^= uint64(1) << uint(tz)
		c.releaseCondSlot(tz)
	}
	for _, idx := range extra {
		c.releaseCondSlot(idx)
	}
}

func (c *derivedModelCore[T]) detachEntryCondDeps(e *derivedEntry[T]) {
	c.releaseDepSet(e.depMask, e.extraDeps)
	e.depMask = 0
	e.extraDeps = nil
}

func (c *derivedModelCore[T]) pushCondRead(clock *derivedClock) (
	func(*valueSource, *any),
	bool,
	*condDepStore,
) {
	prevOnRead := clock.onRead
	prevSkip := clock.skipNextReads
	prevLookup := clock.tempEdges
	clock.onRead = c.condReadFn
	clock.skipNextReads = true
	clock.tempEdges = &c.condDepStore
	return prevOnRead, prevSkip, prevLookup
}

func (c *derivedModelCore[T]) popCondRead(
	clock *derivedClock,
	prevOnRead func(*valueSource, *any),
	prevSkip bool,
	prevLookup *condDepStore,
) {
	clock.onRead = prevOnRead
	clock.skipNextReads = prevSkip
	clock.tempEdges = prevLookup
}

func (c *derivedModelCore[T]) evalMatch(clock *derivedClock, item T) (matched bool, dep0 int, moreDeps []int) {
	c.touchedCond = c.touchedCond[:0]
	prevOnRead, prevSkip, prevLookup := c.pushCondRead(clock)
	defer c.popCondRead(clock, prevOnRead, prevSkip, prevLookup)
	matched = c.match(clock, item)
	deps, _ := c.activeCondTarget()
	if len(c.touchedCond) == 0 {
		return matched, -1, nil
	}
	for _, idx := range c.touchedCond {
		if s := (*deps)[idx].read.source; s != nil {
			(*deps)[idx].read.version = s.version
		}
	}
	dep0 = c.touchedCond[0]
	if len(c.touchedCond) > 1 {
		moreDeps = slices.Clone(c.touchedCond[1:])
	}
	return matched, dep0, moreDeps
}

func (c *derivedModelCore[T]) pullAndCheckCondDirty(domain *valueDomain) bool {
	if !c.initialized || c.needFullReconcile || c.srcNotifier == nil {
		return true
	}
	if !c.condDirty && c.condSubscribed && c.node.source.hasReaders() {
		return false
	}
	for i := range c.condDeps {
		c.countCondVisit()
		slot := &c.condDeps[i]
		if slot.refCount <= 0 || slot.read.source == nil {
			continue
		}
		oldSrc, oldDep := slot.read.source, slot.read.dep
		oldSrc.checkOwner(domain)
		pullCondInput(oldDep, domain)
		if oldSrc.version != slot.read.version {
			return true
		}
		cs, cdep := canonicalizeReadFor(domain, oldSrc, oldDep)
		if cs != oldSrc || cdep != oldDep {
			if c.condDepIdx != nil {
				if existing, ok := c.condDepIdx[cs]; ok && existing != i {
					return true
				}
				delete(c.condDepIdx, oldSrc)
				c.condDepIdx[cs] = i
			} else {
				for j := range c.condDeps {
					if j != i && c.condDeps[j].refCount > 0 && canonicalReadSourceFor(domain, c.condDeps[j].read.source, c.condDeps[j].read.dep) == cs {
						return true
					}
				}
			}
			slot.read.source = cs
			slot.read.dep = cdep
			slot.read.version = cs.version
			c.condDepsMutated = true
			cs.checkOwner(domain)
			pullCondInput(cdep, domain)
			if slot.read.version != cs.version {
				return true
			}
		}
	}
	return false
}

func pullCondInput(dep *any, domain *valueDomain) {
	if dep == nil {
		return
	}
	switch dep := (*dep).(type) {
	case *derivedNode:
		dep.pull(domain)
	case selectorKeyEdge:
		dep.pullSelectorInput(domain)
	case modelKeyEdge:
		dep.pullModelKey(domain)
	}
}

// appendCondSlotToClock adds a condition dependency to the next read set. A
// successful tracked evaluation claims it for the computing application; a
// failed one keeps it only as a retry edge without claiming.
func appendCondSlotToClock(clock *derivedClock, slot *condDepSlot, claim bool) {
	if slot == nil || slot.read.source == nil {
		return
	}
	cs, cdep := canonicalizeReadFor(clock.domain, slot.read.source, slot.read.dep)
	if cs != slot.read.source || cdep != slot.read.dep {
		slot.read.source = cs
		slot.read.dep = cdep
	}
	if claim && clock.tracking {
		cs.bind(clock.domain)
		if cdep != nil {
			switch dep := (*cdep).(type) {
			case *derivedNode:
				dep.source.bind(clock.domain)
			case selectorKeyEdge:
				dep.bindSelector(clock.domain)
			case modelKeyEdge:
				dep.bindModelKey(clock.domain)
			}
		}
	}
	clock.reader.addRead(slot.read)
}

func (c *derivedModelCore[T]) appendCondReadsToClock(clock *derivedClock) {
	if len(c.condDeps) == 0 {
		return
	}
	for i := range c.condDeps {
		c.countCondVisit()
		slot := &c.condDeps[i]
		if slot.refCount <= 0 || slot.read.source == nil {
			continue
		}
		appendCondSlotToClock(clock, slot, true)
	}
}

// appendFailedCondReads flushes already-captured condition dependencies into
// clock.reader.next on a panicking pass so keepFailedReads preserves wake edges.
func (c *derivedModelCore[T]) appendFailedCondReads(clock *derivedClock, extraDeps []condDepSlot) {
	if clock == nil || clock.readOnly || clock.reader == nil {
		return
	}
	hint := len(extraDeps) + len(c.condDeps) + len(c.touchedCond) + len(c.pendingCondSub)
	if hint == 0 {
		return
	}
	for i := range extraDeps {
		if extraDeps[i].read.source == nil {
			continue
		}
		appendCondSlotToClock(clock, &extraDeps[i], false)
	}
	if len(c.condDeps) > 0 {
		for i := range c.condDeps {
			slot := &c.condDeps[i]
			origSrc := slot.read.source
			if origSrc == nil {
				continue
			}
			appendCondSlotToClock(clock, slot, false)
			if slot.refCount <= 0 {
				if c.condDepIdx != nil {
					delete(c.condDepIdx, origSrc)
					if slot.read.source != nil && slot.read.source != origSrc {
						delete(c.condDepIdx, slot.read.source)
					}
				}
				if c.condEdgeIdx != nil && slot.read.dep != nil {
					if ek, ok := (*slot.read.dep).(canonicalKeyEdge); ok {
						delete(c.condEdgeIdx, ek.canonicalKey())
					}
				}
				*slot = condDepSlot{}
				c.freeCondCount++
				c.condDepsMutated = true
			}
		}
		for _, idx := range c.touchedCond {
			if idx >= 0 && idx < len(c.condDeps) && c.condDeps[idx].read.source != nil {
				appendCondSlotToClock(clock, &c.condDeps[idx], false)
			}
		}
		for _, idx := range c.pendingCondSub {
			if idx >= 0 && idx < len(c.condDeps) && c.condDeps[idx].read.source != nil {
				appendCondSlotToClock(clock, &c.condDeps[idx], false)
			}
		}
	}
}

func (c *derivedModelCore[T]) resetPendingPublish() {
	c.pendingPublish = false
	clear(c.pubDeltas)
	c.pubDeltas = c.pubDeltas[:0]
	c.pubReset = false
	c.pubReorder = false
	c.pubLenChanged = false
	c.pubStruct = false
	clear(c.pubChangedKeys)
	c.pubChangedKeys = c.pubChangedKeys[:0]
	clear(c.pubEdgeKeys)
	c.pubEdgeKeys = c.pubEdgeKeys[:0]
}

func (c *derivedModelCore[T]) evalSortCompare(dc *derivedClock, a, b *derivedEntry[T]) int {
	c.touchedCond = c.touchedCond[:0]
	prevOnRead, prevSkip, prevLookup := c.pushCondRead(dc)
	defer c.popCondRead(dc, prevOnRead, prevSkip, prevLookup)
	return c.compare(dc, a.item, b.item)
}

func (c *derivedModelCore[T]) sortLess(clock ReadContext, a, b *derivedEntry[T]) bool {
	if c.cmpCounter != nil {
		*c.cmpCounter++
	}
	if c.stepCounter != nil {
		*c.stepCounter++
	}
	var res int
	if dc, ok := clock.(*derivedClock); ok && !dc.readOnly {
		res = c.evalSortCompare(dc, a, b)
		deps, _ := c.activeCondTarget()
		for _, idx := range c.touchedCond {
			if s := (*deps)[idx].read.source; s != nil {
				(*deps)[idx].read.version = s.version
				if c.mode == derivedModelSort {
					(*deps)[idx].refCount = 1
				}
			}
		}
	} else {
		res = c.compare(clock, a.item, b.item)
	}
	if res != 0 {
		return res < 0
	}
	return a.srcOrder < b.srcOrder
}

// invalidateOutput is the exception path of recompute. A callback can panic
// after the incremental update has started to change the trees, the key map
// or row versions, and nothing has been published yet: publication happens
// only after recompute returns. Instead of rolling those changes back, the
// model drops its incremental state and stops trusting its output as a
// baseline. The next successful evaluation rebuilds from the source and
// publishes a Reset with fresh row versions.
func (c *derivedModelCore[T]) invalidateOutput() {
	c.resetPendingPublish()
	c.needFullReconcile = true
	c.outputInvalid = true
	c.condDirty = true
	c.srcEdgesBound = false
}

func (c *derivedModelCore[T]) recompute(clock *derivedClock) bool {
	c.resetPendingPublish()
	c.condDepsMutated = false
	c.pendingCondSub = c.pendingCondSub[:0]
	completed := false
	defer func() {
		if completed {
			return
		}
		c.invalidateOutput()
		c.appendFailedCondReads(clock, nil)
		c.pendingCondSub = c.pendingCondSub[:0]
		// Keep the source edges as retry edges, unless the source belongs to
		// another application: that conflict is already panicking.
		if c.srcNotifier != nil && !clock.readOnly {
			if owner := c.srcNotifier.app.Load(); owner == nil || owner == clock.domain || clock.domain.contextless {
				c.srcNotifier.trackSource(clock, &c.srcNotifier.structSrc, nil)
				ext := c.srcNotifier.enableRowChanges()
				c.srcNotifier.trackSource(clock, &ext.changeSrc, nil)
			}
		}
	}()

	// Check external condition inputs before pulling source so upstream condition
	// changes trigger full recomputation cleanly.
	condDirty := c.pullAndCheckCondDirty(clock.domain)

	if c.srcNotifier != nil {
		c.srcNotifier.checkOwner(clock.domain)
		// Ensure upstream derived source is up-to-date before consuming deltas/changes.
		// Track structSrc/changeSrc AFTER user callbacks so source.At() inside match/compare
		// can record distinct condition dependencies without colliding with kernel edges.
		c.srcNotifier.syncBeforeRead(clock)
	}

	var changed bool
	if condDirty {
		changed = c.reconcileFull(clock, true)
	} else {
		deltas, nextDeltaSeq, deltaOK := c.srcNotifier.deltasSince(c.srcDeltaSeq)
		changePart1, changePart2, nextChangeSeq, changeOK := c.srcNotifier.rowChangesSince(c.srcChangeSeq)

		if !deltaOK || !changeOK || !canApplyIncrementalDeltas(deltas) {
			changed = c.reconcileFull(clock, false)
		} else if len(deltas) == 0 && len(changePart1) == 0 && len(changePart2) == 0 {
			if c.sourceLen() != c.srcTree.len() || c.srcNotifier.changeVersion() != c.srcChangeVer {
				changed = c.reconcileFull(clock, false)
			} else {
				c.srcDeltaSeq = nextDeltaSeq
				c.srcChangeSeq = nextChangeSeq
				c.srcChangeVer = c.srcNotifier.changeVersion()
				changed = false
			}
		} else {
			changed = c.applyIncremental(clock, deltas, changePart1, changePart2, nextDeltaSeq, nextChangeSeq)
		}
	}

	if c.srcNotifier != nil {
		ext := c.srcNotifier.enableRowChanges()
		reads := c.node.reader.reads
		if !clock.readOnly && clock.tracking && c.initialized && !c.needFullReconcile && !condDirty && !c.condDepsMutated &&
			c.condSubscribed && c.node.source.hasReaders() && !c.hasSrcCondDep && c.srcEdgesBound &&
			c.srcStructReadIdx >= 0 && c.srcStructReadIdx < len(reads) &&
			c.srcChangeReadIdx >= 0 && c.srcChangeReadIdx < len(reads) &&
			reads[c.srcStructReadIdx].source == &c.srcNotifier.structSrc &&
			reads[c.srcChangeReadIdx].source == &ext.changeSrc {
			reads[c.srcStructReadIdx].version = c.srcNotifier.structSrc.version
			reads[c.srcChangeReadIdx].version = ext.changeSrc.version
			if len(c.pendingCondSub) > 0 {
				for _, idx := range c.pendingCondSub {
					if idx < 0 || idx >= len(c.condDeps) {
						continue
					}
					slot := c.condDeps[idx]
					if slot.refCount <= 0 || slot.read.source == nil || slot.read.dep != nil {
						continue
					}
					slot.read.source.bind(clock.domain)
					readIdx := len(c.node.reader.reads)
					c.node.reader.reads = append(c.node.reader.reads, valueRead{
						source:  slot.read.source,
						version: slot.read.version,
					})
					c.node.reader.subscribe(readIdx)
				}
				c.pendingCondSub = c.pendingCondSub[:0]
			}
			clock.skipReplaceReads = true
			c.condDirty = false
			completed = true
			return changed
		}
		c.pendingCondSub = c.pendingCondSub[:0]
		c.srcNotifier.trackSource(clock, &c.srcNotifier.structSrc, nil)
		c.srcNotifier.trackSource(clock, &ext.changeSrc, nil)
		c.locateSrcReadIndices(clock.reader.next)
	}
	c.pendingCondSub = c.pendingCondSub[:0]
	c.appendCondReadsToClock(clock)
	c.hasSrcCondDep = c.computeHasSrcCondDep()
	c.condDirty = false
	if c.node.source.hasReaders() {
		c.condSubscribed = true
	}
	completed = true
	return changed
}

func canApplyIncrementalDeltas(deltas []modelDelta) bool {
	span := 0
	for _, d := range deltas {
		switch d.kind {
		case modelDeltaInsert, modelDeltaRemove:
			if d.count < 0 {
				return false
			}
			span += d.count
			if span > maxModelDeltaLog {
				return false
			}
		case modelDeltaMove, modelDeltaSwap:
		default:
			return false
		}
	}
	return true
}

func (c *derivedModelCore[T]) applyIncremental(
	clock *derivedClock,
	deltas []modelDelta,
	changePart1 []string,
	changePart2 []string,
	nextDeltaSeq uint64,
	nextChangeSeq uint64,
) bool {
	oldOutLen := c.outTree.len()

	var inserted []*derivedEntry[T]
	var removed []*derivedEntry[T]
	var moved []*derivedEntry[T]
	var movedSet map[*derivedEntry[T]]struct{}
	addMoved := func(e *derivedEntry[T]) {
		if e == nil || e.key == "" {
			return
		}
		if len(moved) == 0 {
			moved = append(moved, e)
			return
		}
		if len(moved) == 1 {
			if moved[0] == e {
				return
			}
			moved = append(moved, e)
			return
		}
		if movedSet == nil {
			movedSet = make(map[*derivedEntry[T]]struct{}, len(moved)+4)
			for _, m := range moved {
				movedSet[m] = struct{}{}
			}
		}
		if _, exists := movedSet[e]; !exists {
			movedSet[e] = struct{}{}
			moved = append(moved, e)
		}
	}

	// Phase 1: replay structural skeleton onto srcTree without reading source.Item().
	for _, dt := range deltas {
		switch dt.kind {
		case modelDeltaInsert:
			if dt.index < 0 || dt.index > c.srcTree.len() {
				c.needFullReconcile = true
				return c.reconcileFull(clock, false)
			}
			var prev *orderRBNode[derivedEntry[T]]
			var next *orderRBNode[derivedEntry[T]]
			if dt.index > 0 {
				prev = c.srcTree.at(dt.index-1, c.stepCounter)
				next = prev.next(c.stepCounter)
			} else {
				next = c.srcTree.first(c.stepCounter)
			}
			for range dt.count {
				e := &derivedEntry[T]{}
				e.srcNode.entry = e
				e.outNode.entry = e
				e.srcOrder = allocOrderTag(&c.srcTree, prev, next, getEntryOrderTag[T], setEntryOrderTag[T], c.stepCounter)
				c.srcTree.insertAfter(prev, &e.srcNode, c.stepCounter)
				prev = &e.srcNode
				inserted = append(inserted, e)
			}
		case modelDeltaRemove:
			if dt.index < 0 || dt.index+dt.count > c.srcTree.len() {
				c.needFullReconcile = true
				return c.reconcileFull(clock, false)
			}
			cur := c.srcTree.at(dt.index, c.stepCounter)
			for range dt.count {
				nxt := cur.next(c.stepCounter)
				e := cur.entry
				c.srcTree.remove(cur, c.stepCounter)
				if e.key == "" {
					e.srcOrder = 0 // cancelled placeholder inserted earlier in the same batch
				} else {
					removed = append(removed, e)
				}
				cur = nxt
			}
		case modelDeltaMove:
			from, to := dt.index, dt.count
			n := c.srcTree.len()
			if from < 0 || from >= n || to < 0 || to >= n {
				c.needFullReconcile = true
				return c.reconcileFull(clock, false)
			}
			if from != to {
				cur := c.srcTree.at(from, c.stepCounter)
				e := cur.entry
				c.srcTree.remove(cur, c.stepCounter)
				var prev, next *orderRBNode[derivedEntry[T]]
				if to > 0 {
					prev = c.srcTree.at(to-1, c.stepCounter)
					next = prev.next(c.stepCounter)
				} else {
					next = c.srcTree.first(c.stepCounter)
				}
				e.srcOrder = allocOrderTag(&c.srcTree, prev, next, getEntryOrderTag[T], setEntryOrderTag[T], c.stepCounter)
				c.srcTree.insertAfter(prev, cur, c.stepCounter)
				addMoved(e)
			}
		case modelDeltaSwap:
			i, j := dt.index, dt.count
			n := c.srcTree.len()
			if i < 0 || i >= n || j < 0 || j >= n {
				c.needFullReconcile = true
				return c.reconcileFull(clock, false)
			}
			if i != j {
				na := c.srcTree.at(i, c.stepCounter)
				nb := c.srcTree.at(j, c.stepCounter)
				c.srcTree.swapPositions(na, nb, c.stepCounter)
				na.entry.srcOrder, nb.entry.srcOrder = nb.entry.srcOrder, na.entry.srcOrder
				addMoved(na.entry)
				addMoved(nb.entry)
			}
		}
	}

	if c.srcTree.len() != c.sourceLen() {
		c.needFullReconcile = true
		return c.reconcileFull(clock, false)
	}

	// Build a fast set of removed entries so moved skips entries later deleted in the batch.
	var removedSet map[*derivedEntry[T]]struct{}
	if len(removed) > 1 {
		removedSet = make(map[*derivedEntry[T]]struct{}, len(removed))
		for _, r := range removed {
			removedSet[r] = struct{}{}
		}
	}
	isRemoved := func(e *derivedEntry[T]) bool {
		if len(removed) == 0 {
			return false
		}
		if len(removed) == 1 {
			return removed[0] == e
		}
		_, ok := removedSet[e]
		return ok
	}

	// Phase 2: evaluate newly inserted and changed items and update outTree.
	if c.mode == derivedModelFilter {
		return c.applyFilterIncremental(clock, inserted, removed, moved, isRemoved, changePart1, changePart2, oldOutLen, nextDeltaSeq, nextChangeSeq)
	}
	return c.applySortIncremental(clock, inserted, removed, moved, isRemoved, changePart1, changePart2, oldOutLen, nextDeltaSeq, nextChangeSeq)
}

func (c *derivedModelCore[T]) applyFilterIncremental(
	clock *derivedClock,
	inserted []*derivedEntry[T],
	removed []*derivedEntry[T],
	moved []*derivedEntry[T],
	isRemoved func(*derivedEntry[T]) bool,
	changePart1 []string,
	changePart2 []string,
	oldOutLen int,
	nextDeltaSeq uint64,
	nextChangeSeq uint64,
) bool {
	// Evaluate all new/changed items BEFORE mutating outTree, byKey, or refCounts so
	// panics leave outTree, byKey, and existing condDeps intact.
	type insEval struct {
		entry    *derivedEntry[T]
		key      string
		item     T
		srcVer   uint64
		matched  bool
		dep0     int
		moreDeps []int
	}
	var insEvals []insEval
	var freshKeys map[string]struct{}
	var insSeen map[string]struct{}
	if len(inserted) > 0 {
		insEvals = make([]insEval, 0, len(inserted))
		if len(inserted) > 1 {
			insSeen = make(map[string]struct{}, len(inserted))
		}
		for _, e := range inserted {
			if e.srcOrder == 0 {
				continue
			}
			idx := e.srcNode.rank(c.stepCounter)
			k := validateModelKey(c.sourceKey(idx))
			if old := c.byKey[k]; old != nil && !isRemoved(old) {
				panic(fmt.Sprintf("ui: duplicate Model key %q", k))
			}
			if insSeen != nil {
				if _, dup := insSeen[k]; dup {
					panic(fmt.Sprintf("ui: duplicate Model key %q", k))
				}
				insSeen[k] = struct{}{}
			}
			item := c.sourceItem(idx)
			var srcVer uint64
			if c.srcKeyed != nil {
				srcVer = c.srcKeyed.rowVersionAt(idx)
			}
			matched, dep0, moreDeps := c.evalMatch(clock, item)
			insEvals = append(insEvals, insEval{
				entry:    e,
				key:      k,
				item:     item,
				srcVer:   srcVer,
				matched:  matched,
				dep0:     dep0,
				moreDeps: moreDeps,
			})
		}
	}

	type chgEval struct {
		entry       *derivedEntry[T]
		key         string
		item        T
		srcVer      uint64
		matched     bool
		wasIncluded bool
		sameVal     bool
		dep0        int
		moreDeps    []int
		oldMask     uint64
		oldExtra    []int
	}
	var chgEvals []chgEval
	totalChanges := len(changePart1) + len(changePart2)
	if totalChanges > 0 {
		var seenChg map[string]struct{}
		if totalChanges > 1 {
			seenChg = make(map[string]struct{}, totalChanges)
		}
		if len(insEvals) > 0 {
			freshKeys = make(map[string]struct{}, len(insEvals))
			for _, ev := range insEvals {
				freshKeys[ev.key] = struct{}{}
			}
		}
		evalChangeKey := func(k string) bool {
			if seenChg != nil {
				if _, dup := seenChg[k]; dup {
					return true
				}
				seenChg[k] = struct{}{}
			}
			if freshKeys != nil {
				if _, fresh := freshKeys[k]; fresh {
					return true
				}
			}
			e := c.byKey[k]
			if e == nil || isRemoved(e) {
				return true
			}
			idx := -1
			if c.srcKeyed != nil {
				idx = c.srcKeyed.indexByRowKey(k, -1)
			} else {
				idx = e.srcNode.rank(c.stepCounter)
			}
			if idx < 0 || idx >= c.sourceLen() || c.sourceKey(idx) != k {
				return false
			}
			newItem := c.sourceItem(idx)
			var newSrcVer uint64
			if c.srcKeyed != nil {
				newSrcVer = c.srcKeyed.rowVersionAt(idx)
			}
			sameVal := c.pure && any(e.item) == any(newItem) && (c.srcKeyed == nil || newSrcVer == e.srcVer)
			matched := e.included
			dep0 := -1
			var moreDeps []int
			if !sameVal {
				matched, dep0, moreDeps = c.evalMatch(clock, newItem)
			}
			chgEvals = append(chgEvals, chgEval{
				entry:       e,
				key:         k,
				item:        newItem,
				srcVer:      newSrcVer,
				matched:     matched,
				wasIncluded: e.included,
				sameVal:     sameVal,
				dep0:        dep0,
				moreDeps:    moreDeps,
			})
			return true
		}
		for _, k := range changePart1 {
			if !evalChangeKey(k) {
				c.needFullReconcile = true
				return c.reconcileFull(clock, false)
			}
		}
		for _, k := range changePart2 {
			if !evalChangeKey(k) {
				c.needFullReconcile = true
				return c.reconcileFull(clock, false)
			}
		}
	}

	// All reads and match evaluations succeeded without panic; attach new condition
	// refs BEFORE releasing removed/old ones so shared slots never hit zero prematurely.
	if c.byKey == nil {
		c.byKey = make(map[string]*derivedEntry[T], len(insEvals))
	}
	for i := range insEvals {
		c.attachEntryCondDeps(insEvals[i].entry, insEvals[i].dep0, insEvals[i].moreDeps, &c.condDeps)
	}
	for i := range chgEvals {
		ev := &chgEvals[i]
		if ev.sameVal {
			continue
		}
		e := ev.entry
		ev.oldMask = e.depMask
		ev.oldExtra = e.extraDeps
		e.depMask = 0
		e.extraDeps = nil
		c.attachEntryCondDeps(e, ev.dep0, ev.moreDeps, &c.condDeps)
	}
	for i := range chgEvals {
		ev := &chgEvals[i]
		if ev.sameVal {
			continue
		}
		c.releaseDepSet(ev.oldMask, ev.oldExtra)
	}

	hasAddOrRemove := false
	for _, rem := range removed {
		c.detachEntryCondDeps(rem)
		delete(c.byKey, rem.key)
		if rem.included {
			rank := rem.outNode.rank(c.stepCounter)
			c.outTree.remove(&rem.outNode, c.stepCounter)
			rem.included = false
			c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaRemove, index: rank, count: 1, key: rem.key})
			c.pubEdgeKeys = append(c.pubEdgeKeys, rem.key)
			c.pubStruct = true
			hasAddOrRemove = true
		}
	}

	// Apply content updates and remove newly filtered-out items BEFORE repositioning moved
	// entries so moved never competes with stale/removed nodes or newly inserted entries.
	for i := range chgEvals {
		ev := &chgEvals[i]
		if ev.sameVal {
			continue
		}
		e := ev.entry
		e.item = ev.item
		e.srcVer = ev.srcVer
		if ev.wasIncluded && ev.matched {
			e.rowVer = c.allocRowVer()
			c.pubChangedKeys = append(c.pubChangedKeys, ev.key)
		} else if ev.wasIncluded && !ev.matched {
			from := e.outNode.rank(c.stepCounter)
			c.outTree.remove(&e.outNode, c.stepCounter)
			e.included = false
			e.rowVer = 0
			c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaRemove, index: from, count: 1, key: ev.key})
			c.pubEdgeKeys = append(c.pubEdgeKeys, ev.key)
			c.pubStruct = true
			hasAddOrRemove = true
		}
	}

	// Reposition all surviving included moved entries BEFORE inserting new entries so
	// outTree stays strictly monotonic by srcOrder during every binary search.
	bulkMoved := false
	if len(moved) > 0 {
		var activeMoved []*derivedEntry[T]
		for _, m := range moved {
			if !isRemoved(m) && m.included {
				activeMoved = append(activeMoved, m)
			}
		}
		if len(activeMoved) == 1 {
			m := activeMoved[0]
			prev := m.outNode.prev(c.stepCounter)
			next := m.outNode.next(c.stepCounter)
			if (prev != nil && !(prev.entry.srcOrder < m.srcOrder)) || (next != nil && !(m.srcOrder < next.entry.srcOrder)) {
				from := m.outNode.rank(c.stepCounter)
				c.outTree.remove(&m.outNode, c.stepCounter)
				c.insertFilterOutNode(m)
				to := m.outNode.rank(c.stepCounter)
				if from != to {
					c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaMove, index: from, count: to})
					c.pubStruct = true
				}
			}
		} else if len(activeMoved) >= 2 {
			oldRanks := make([]int, len(activeMoved))
			for i, m := range activeMoved {
				oldRanks[i] = m.outNode.rank(c.stepCounter)
			}
			for _, m := range activeMoved {
				c.outTree.remove(&m.outNode, c.stepCounter)
			}
			for _, m := range activeMoved {
				c.insertFilterOutNode(m)
			}
			for i, m := range activeMoved {
				if m.outNode.rank(c.stepCounter) != oldRanks[i] {
					bulkMoved = true
					break
				}
			}
		}
	}

	// Now outTree has its exact sorted order for all retained entries; insert newly matched items.
	for i := range insEvals {
		ev := &insEvals[i]
		e := ev.entry
		e.key = ev.key
		e.item = ev.item
		e.srcVer = ev.srcVer
		if ev.matched {
			e.rowVer = c.allocRowVer()
		} else {
			e.rowVer = 0
		}
		e.included = ev.matched
		c.byKey[ev.key] = e
		if ev.matched {
			c.insertFilterOutNode(e)
			if !bulkMoved {
				rank := e.outNode.rank(c.stepCounter)
				c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaInsert, index: rank, count: 1, key: ev.key})
			}
			c.pubEdgeKeys = append(c.pubEdgeKeys, ev.key)
			c.pubStruct = true
			hasAddOrRemove = true
		}
	}

	for i := range chgEvals {
		ev := &chgEvals[i]
		if ev.sameVal || ev.wasIncluded || !ev.matched {
			continue
		}
		e := ev.entry
		e.included = true
		e.rowVer = c.allocRowVer()
		c.insertFilterOutNode(e)
		if !bulkMoved {
			to := e.outNode.rank(c.stepCounter)
			c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaInsert, index: to, count: 1, key: ev.key})
		}
		c.pubEdgeKeys = append(c.pubEdgeKeys, ev.key)
		c.pubStruct = true
		hasAddOrRemove = true
	}

	if bulkMoved {
		clear(c.pubDeltas)
		c.pubDeltas = c.pubDeltas[:0]
		if hasAddOrRemove {
			c.pubReset = true
			c.pubStruct = true
		} else {
			c.pubReorder = true
			c.pubStruct = true
		}
	}

	c.srcDeltaSeq = nextDeltaSeq
	c.srcChangeSeq = nextChangeSeq
	if c.srcNotifier != nil {
		c.srcChangeVer = c.srcNotifier.changeVersion()
	}
	c.pubLenChanged = c.outTree.len() != oldOutLen
	c.pendingPublish = c.pubLenChanged || c.pubStruct || c.pubReset || c.pubReorder || len(c.pubDeltas) > 0 || len(c.pubChangedKeys) > 0 || len(c.pubEdgeKeys) > 0
	return c.pendingPublish
}

func (c *derivedModelCore[T]) insertFilterOutNode(e *derivedEntry[T]) {
	c.outTree.insertByCompare(&e.outNode, func(a, b *derivedEntry[T]) int {
		if a.srcOrder < b.srcOrder {
			return -1
		}
		return 1
	}, c.stepCounter)
}

func (c *derivedModelCore[T]) insertSortOutNode(clock ReadContext, e *derivedEntry[T]) {
	c.outTree.insertByCompare(&e.outNode, func(a, b *derivedEntry[T]) int {
		if c.sortLess(clock, a, b) {
			return -1
		}
		return 1
	}, c.stepCounter)
}

func (c *derivedModelCore[T]) applySortIncremental(
	clock *derivedClock,
	inserted []*derivedEntry[T],
	removed []*derivedEntry[T],
	moved []*derivedEntry[T],
	isRemoved func(*derivedEntry[T]) bool,
	changePart1 []string,
	changePart2 []string,
	oldOutLen int,
	nextDeltaSeq uint64,
	nextChangeSeq uint64,
) bool {
	if c.byKey == nil {
		c.byKey = make(map[string]*derivedEntry[T], len(inserted))
	}

	hasAddOrRemove := false
	hadCondDeps := len(c.condDeps) > 0
	sortChurn := 0
	for _, rem := range removed {
		delete(c.byKey, rem.key)
		if rem.included {
			rank := rem.outNode.rank(c.stepCounter)
			c.outTree.remove(&rem.outNode, c.stepCounter)
			rem.included = false
			c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaRemove, index: rank, count: 1, key: rem.key})
			c.pubEdgeKeys = append(c.pubEdgeKeys, rem.key)
			c.pubStruct = true
			hasAddOrRemove = true
			sortChurn++
		}
	}

	var activeMoved []*derivedEntry[T]
	for _, m := range moved {
		if !isRemoved(m) && m.included {
			activeMoved = append(activeMoved, m)
		}
	}

	type sortChgItem struct {
		entry  *derivedEntry[T]
		key    string
		item   T
		srcVer uint64
	}
	var changedItems []sortChgItem
	totalChanges := len(changePart1) + len(changePart2)
	if totalChanges > 0 {
		var seenChg map[string]struct{}
		if totalChanges > 1 {
			seenChg = make(map[string]struct{}, totalChanges)
		}
		collectChangeKey := func(k string) bool {
			if seenChg != nil {
				if _, dup := seenChg[k]; dup {
					return true
				}
				seenChg[k] = struct{}{}
			}
			// Removed entries were already deleted from c.byKey and inserted entries are
			// not in c.byKey yet, so lookup skips both naturally.
			e := c.byKey[k]
			if e == nil || !e.included {
				return true
			}
			idx := -1
			if c.srcKeyed != nil {
				idx = c.srcKeyed.indexByRowKey(k, -1)
			} else {
				idx = e.srcNode.rank(c.stepCounter)
			}
			if idx < 0 || idx >= c.sourceLen() || c.sourceKey(idx) != k {
				return false
			}
			newItem := c.sourceItem(idx)
			var newSrcVer uint64
			if c.srcKeyed != nil {
				newSrcVer = c.srcKeyed.rowVersionAt(idx)
			}
			if c.pure && any(e.item) == any(newItem) && (c.srcKeyed == nil || newSrcVer == e.srcVer) {
				return true
			}
			changedItems = append(changedItems, sortChgItem{
				entry:  e,
				key:    k,
				item:   newItem,
				srcVer: newSrcVer,
			})
			return true
		}
		for _, k := range changePart1 {
			if !collectChangeKey(k) {
				return c.reconcileInvalid(clock)
			}
		}
		for _, k := range changePart2 {
			if !collectChangeKey(k) {
				return c.reconcileInvalid(clock)
			}
		}
	}

	hasActiveInserted := false
	for _, e := range inserted {
		if e.srcOrder != 0 {
			hasActiveInserted = true
			break
		}
	}

	bulkMoved := false
	if !hasActiveInserted && len(activeMoved) == 0 && len(changedItems) == 1 {
		sortChurn++
		// Fast path: single content update with no concurrent structural changes.
		ch := changedItems[0]
		e := ch.entry
		probe := derivedEntry[T]{item: ch.item, srcOrder: e.srcOrder}
		prev := e.outNode.prev(c.stepCounter)
		next := e.outNode.next(c.stepCounter)
		staysInPlace := (prev == nil || c.sortLess(clock, prev.entry, &probe)) && (next == nil || c.sortLess(clock, &probe, next.entry))
		if staysInPlace {
			e.item = ch.item
			e.srcVer = ch.srcVer
			e.rowVer = c.allocRowVer()
			c.pubChangedKeys = append(c.pubChangedKeys, ch.key)
		} else {
			from := e.outNode.rank(c.stepCounter)
			c.outTree.remove(&e.outNode, c.stepCounter)
			e.included = false
			e.item = ch.item
			e.srcVer = ch.srcVer
			e.rowVer = c.allocRowVer()
			c.insertSortOutNode(clock, e)
			e.included = true
			to := e.outNode.rank(c.stepCounter)
			if from != to {
				c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaMove, index: from, count: to})
				c.pubStruct = true
			}
			c.pubChangedKeys = append(c.pubChangedKeys, ch.key)
		}
	} else {
		// General path: detach ALL repositioned/changed nodes (which may hold mutated pointer
		// payloads or new srcOrder tags) BEFORE reinserting or inserting any new entries, so
		// outTree is strictly weak-ordered at every binary search comparison.
		type repositionTarget struct {
			entry     *derivedEntry[T]
			hasChange bool
			key       string
			item      T
			srcVer    uint64
		}
		var targets []repositionTarget
		var targetByEntry map[*derivedEntry[T]]int
		if len(activeMoved) > 0 && len(changedItems) > 0 {
			targetByEntry = make(map[*derivedEntry[T]]int, len(activeMoved)+len(changedItems))
		}
		for _, m := range activeMoved {
			idx := len(targets)
			targets = append(targets, repositionTarget{entry: m})
			if targetByEntry != nil {
				targetByEntry[m] = idx
			}
		}
		for _, ch := range changedItems {
			if targetByEntry != nil {
				if idx, ok := targetByEntry[ch.entry]; ok {
					targets[idx].hasChange = true
					targets[idx].key = ch.key
					targets[idx].item = ch.item
					targets[idx].srcVer = ch.srcVer
					continue
				}
			}
			targets = append(targets, repositionTarget{
				entry:     ch.entry,
				hasChange: true,
				key:       ch.key,
				item:      ch.item,
				srcVer:    ch.srcVer,
			})
		}
		sortChurn += len(targets)

		if len(targets) == 1 {
			t := targets[0]
			e := t.entry
			if !t.hasChange {
				prev := e.outNode.prev(c.stepCounter)
				next := e.outNode.next(c.stepCounter)
				inOrder := (prev == nil || c.sortLess(clock, prev.entry, e)) && (next == nil || c.sortLess(clock, e, next.entry))
				if !inOrder {
					from := e.outNode.rank(c.stepCounter)
					c.outTree.remove(&e.outNode, c.stepCounter)
					e.included = false
					c.insertSortOutNode(clock, e)
					e.included = true
					to := e.outNode.rank(c.stepCounter)
					if from != to {
						c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaMove, index: from, count: to})
						c.pubStruct = true
					}
				}
			} else {
				from := e.outNode.rank(c.stepCounter)
				c.outTree.remove(&e.outNode, c.stepCounter)
				e.included = false
				e.item = t.item
				e.srcVer = t.srcVer
				e.rowVer = c.allocRowVer()
				c.insertSortOutNode(clock, e)
				e.included = true
				to := e.outNode.rank(c.stepCounter)
				if from != to {
					c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaMove, index: from, count: to})
					c.pubStruct = true
				}
				c.pubChangedKeys = append(c.pubChangedKeys, t.key)
			}
		} else if len(targets) >= 2 {
			oldRanks := make([]int, len(targets))
			for i, t := range targets {
				oldRanks[i] = t.entry.outNode.rank(c.stepCounter)
			}
			for _, t := range targets {
				e := t.entry
				c.outTree.remove(&e.outNode, c.stepCounter)
				e.included = false
				if t.hasChange {
					e.item = t.item
					e.srcVer = t.srcVer
					e.rowVer = c.allocRowVer()
					c.pubChangedKeys = append(c.pubChangedKeys, t.key)
				}
			}
			for _, t := range targets {
				e := t.entry
				c.insertSortOutNode(clock, e)
				e.included = true
			}
			for i, t := range targets {
				if t.entry.outNode.rank(c.stepCounter) != oldRanks[i] {
					bulkMoved = true
					break
				}
			}
		}

		for _, e := range inserted {
			if e.srcOrder == 0 {
				continue
			}
			idx := e.srcNode.rank(c.stepCounter)
			k := validateModelKey(c.sourceKey(idx))
			if _, dup := c.byKey[k]; dup {
				panic(fmt.Sprintf("ui: duplicate Model key %q", k))
			}
			item := c.sourceItem(idx)
			var srcVer uint64
			if c.srcKeyed != nil {
				srcVer = c.srcKeyed.rowVersionAt(idx)
			}
			e.key = k
			e.item = item
			e.srcVer = srcVer
			e.rowVer = c.allocRowVer()
			c.insertSortOutNode(clock, e)
			e.included = true
			c.byKey[k] = e
			if !bulkMoved {
				rank := e.outNode.rank(c.stepCounter)
				c.pubDeltas = append(c.pubDeltas, modelDelta{kind: modelDeltaInsert, index: rank, count: 1, key: k})
			}
			c.pubEdgeKeys = append(c.pubEdgeKeys, k)
			c.pubStruct = true
			hasAddOrRemove = true
		}
	}

	if bulkMoved {
		clear(c.pubDeltas)
		c.pubDeltas = c.pubDeltas[:0]
		if hasAddOrRemove {
			c.pubReset = true
			c.pubStruct = true
		} else {
			c.pubReorder = true
			c.pubStruct = true
		}
	}
	if c.outTree.len() <= 1 {
		if len(c.condDeps) > 0 {
			clear(c.condDeps)
			c.condDeps = nil
			c.condDepIdx = nil
			c.condEdgeIdx = nil
			c.condDepsMutated = true
		}
		c.freeCondCount = 0
		c.sortChurnCount = 0
	} else if len(c.condDeps) > 0 {
		if hadCondDeps {
			c.sortChurnCount += sortChurn
		}
		if c.sortChurnCount >= max(8, c.outTree.len()) {
			if !c.compactSortCondDeps(clock) {
				return c.reconcileInvalid(clock)
			}
		}
	} else {
		c.sortChurnCount = 0
	}

	c.srcDeltaSeq = nextDeltaSeq
	c.srcChangeSeq = nextChangeSeq
	if c.srcNotifier != nil {
		c.srcChangeVer = c.srcNotifier.changeVersion()
	}
	c.pubLenChanged = c.outTree.len() != oldOutLen
	c.pendingPublish = c.pubLenChanged || c.pubStruct || c.pubReset || c.pubReorder || len(c.pubDeltas) > 0 || len(c.pubChangedKeys) > 0 || len(c.pubEdgeKeys) > 0
	return c.pendingPublish
}

// compactSortCondDeps rebuilds c.condDeps in O(n) by scanning adjacent pairs in
// outTree so rolling removals, replacements, and relocations keep condition
// subscriptions bounded. It preserves existing condDeps on panic and returns
// false on order inversion.
func (c *derivedModelCore[T]) compactSortCondDeps(clock *derivedClock) bool {
	var nextDeps []condDepSlot
	var nextDepIdx map[*valueSource]int
	var nextEdgeIdx map[condCanonicalKey]int
	c.capDeps = &nextDeps
	c.capDepIdx = &nextDepIdx
	c.capEdgeIdx = &nextEdgeIdx
	done := false
	defer func() {
		if !done {
			c.appendFailedCondReads(clock, nextDeps)
		}
		c.capDeps = nil
		c.capDepIdx = nil
		c.capEdgeIdx = nil
	}()

	prev := c.outTree.first(c.stepCounter)
	if prev != nil {
		for cur := prev.next(c.stepCounter); cur != nil; cur = cur.next(c.stepCounter) {
			if !c.sortLess(clock, prev.entry, cur.entry) {
				done = true
				return false
			}
			prev = cur
		}
	}

	for i := range nextDeps {
		if s := nextDeps[i].read.source; s != nil {
			nextDeps[i].refCount = 1
			nextDeps[i].read.version = s.version
		}
	}

	c.condDeps = nextDeps
	if len(nextDeps) > 8 {
		c.condDepIdx = nextDepIdx
		c.condEdgeIdx = nextEdgeIdx
	} else {
		c.condDepIdx = nil
		c.condEdgeIdx = nil
	}
	c.freeCondCount = 0
	c.condDepsMutated = true
	c.sortChurnCount = 0
	done = true
	return true
}

func (c *derivedModelCore[T]) sortFullEntries(clock *derivedClock, outEntries []*derivedEntry[T], nextDeps *[]condDepSlot) {
	prevOnRead, prevSkip, prevLookup := c.pushCondRead(clock)
	defer c.popCondRead(clock, prevOnRead, prevSkip, prevLookup)
	slices.SortStableFunc(outEntries, func(a, b *derivedEntry[T]) int {
		if c.cmpCounter != nil {
			*c.cmpCounter++
		}
		if c.stepCounter != nil {
			*c.stepCounter++
		}
		return c.compare(clock, a.item, b.item)
	})
	for i := range *nextDeps {
		if s := (*nextDeps)[i].read.source; s != nil {
			(*nextDeps)[i].refCount = 1
			(*nextDeps)[i].read.version = s.version
		}
	}
}

// reconcileInvalid rebuilds from the source after the incremental path found
// its state inconsistent with the source part-way through applying changes.
func (c *derivedModelCore[T]) reconcileInvalid(clock *derivedClock) bool {
	c.resetPendingPublish()
	c.outputInvalid = true
	c.needFullReconcile = true
	return c.reconcileFull(clock, false)
}

func (c *derivedModelCore[T]) reconcileFull(clock *derivedClock, condChanged bool) bool {
	c.condDepsMutated = true
	// An invalid output is not a baseline: every row gets a fresh version and
	// the result is published as a Reset.
	invalid := c.outputInvalid
	var targetDeltaSeq, targetChangeSeq, targetChangeVer uint64
	if c.srcNotifier != nil {
		// Do not resume changeRing here: unsubscribed Len() reconciliation must
		// keep idle change tracking paused until a real reader subscribes.
		targetDeltaSeq = c.srcNotifier.logSeq
		targetChangeSeq = c.srcNotifier.changeSeq()
		targetChangeVer = c.srcNotifier.changeVersion()
	}
	// A condition can force a pull inside Batch, after source items have
	// changed but before the change log and version have been published.
	sourceUntouched := condChanged && !c.needFullReconcile && c.initialized &&
		c.srcNotifier != nil && len(c.srcNotifier.batchChangedKeys) == 0 &&
		targetDeltaSeq == c.srcDeltaSeq && targetChangeSeq == c.srcChangeSeq && targetChangeVer == c.srcChangeVer

	var nextDeps []condDepSlot
	var nextDepIdx map[*valueSource]int
	var nextEdgeIdx map[condCanonicalKey]int
	c.capDeps = &nextDeps
	c.capDepIdx = &nextDepIdx
	c.capEdgeIdx = &nextEdgeIdx
	done := false
	defer func() {
		if !done {
			c.appendFailedCondReads(clock, nextDeps)
		}
		c.capDeps = nil
		c.capDepIdx = nil
		c.capEdgeIdx = nil
	}()

	n := c.sourceLen()
	newEntries := make([]*derivedEntry[T], n)
	newByKey := make(map[string]*derivedEntry[T], n)
	var outEntries []*derivedEntry[T]
	if c.mode == derivedModelSort {
		outEntries = make([]*derivedEntry[T], 0, n)
	}
	var changedKeys []string
	var edgeKeys []string
	hasBuckets := !invalid && len(c.notifier.rowBuckets) != 0

	for i := range n {
		k := validateModelKey(c.sourceKey(i))
		if newByKey[k] != nil {
			panic(fmt.Sprintf("ui: duplicate Model key %q", k))
		}
		item := c.sourceItem(i)
		var srcVer uint64
		if c.srcKeyed != nil {
			srcVer = c.srcKeyed.rowVersionAt(i)
		}
		var old *derivedEntry[T]
		if !invalid {
			old = c.byKey[k]
		}
		inc := true
		dep0 := -1
		var moreDeps []int
		if c.mode == derivedModelFilter {
			inc, dep0, moreDeps = c.evalMatch(clock, item)
		}

		var rowVer uint64
		contentChanged := false
		if !inc {
			// Hidden rows do not retain prior public row versions across exclusion.
			rowVer = 0
		} else {
			switch {
			case old == nil || !old.included:
				// Re-entering (or newly entering) rows must allocate a strictly fresh
				// public rowVer so downstream lagging readers detect any hidden changes.
				rowVer = c.allocRowVer()
			case sourceUntouched:
				rowVer = old.rowVer
			case c.srcKeyed != nil && old.srcVer != 0 && srcVer == old.srcVer:
				rowVer = old.rowVer
			case c.pure && any(old.item) == any(item):
				rowVer = old.rowVer
			default:
				rowVer = c.allocRowVer()
				contentChanged = true
			}
		}

		e := &derivedEntry[T]{
			item:     item,
			key:      k,
			rowVer:   rowVer,
			srcVer:   srcVer,
			included: inc,
		}
		c.attachEntryCondDeps(e, dep0, moreDeps, &nextDeps)
		e.srcNode.entry = e
		e.outNode.entry = e
		newEntries[i] = e
		newByKey[k] = e

		if inc {
			outEntries = append(outEntries, e)
			if old != nil && old.included {
				if contentChanged {
					changedKeys = append(changedKeys, k)
				}
			} else if hasBuckets {
				edgeKeys = append(edgeKeys, k)
			}
		} else if hasBuckets && old != nil && old.included {
			edgeKeys = append(edgeKeys, k)
		}
	}

	if hasBuckets {
		for oldK, oldE := range c.byKey {
			if oldE.included && newByKey[oldK] == nil && c.notifier.rowBuckets[oldK] != nil {
				edgeKeys = append(edgeKeys, oldK)
			}
		}
	}

	assignUniformOrderTags(newEntries, 0, orderTagMax, setEntryOrderTag[T])

	if c.mode == derivedModelSort && len(outEntries) > 1 {
		c.sortFullEntries(clock, outEntries, &nextDeps)
	}

	c.condDeps = nextDeps
	c.condDepIdx = nextDepIdx
	c.condEdgeIdx = nextEdgeIdx
	c.capDeps = nil
	c.capDepIdx = nil
	c.capEdgeIdx = nil
	c.freeCondCount = 0
	c.sortChurnCount = 0
	done = true

	oldOutLen := c.outTree.len()
	sameOrder := !invalid && c.initialized && len(outEntries) == oldOutLen
	if sameOrder {
		cur := c.outTree.first(nil)
		for _, e := range outEntries {
			if cur == nil || cur.entry.key != e.key {
				sameOrder = false
				break
			}
			cur = cur.next(nil)
		}
	}

	sameKeys := sameOrder
	if !sameOrder && !invalid && c.initialized && len(outEntries) == oldOutLen {
		sameKeys = true
		for _, e := range outEntries {
			old := c.byKey[e.key]
			if old == nil || !old.included {
				sameKeys = false
				break
			}
		}
	}

	// Build balanced srcTree and outTree in O(n) without further user callbacks.
	srcNodes := make([]*orderRBNode[derivedEntry[T]], len(newEntries))
	for i, e := range newEntries {
		srcNodes[i] = &e.srcNode
	}
	c.srcTree.buildFromSorted(srcNodes, c.stepCounter)

	outNodes := make([]*orderRBNode[derivedEntry[T]], len(outEntries))
	for i, e := range outEntries {
		outNodes[i] = &e.outNode
	}
	c.outTree.buildFromSorted(outNodes, c.stepCounter)

	c.byKey = newByKey
	c.srcDeltaSeq = targetDeltaSeq
	c.srcChangeSeq = targetChangeSeq
	c.srcChangeVer = targetChangeVer
	wasInit := c.initialized
	c.initialized = true
	c.needFullReconcile = false

	if invalid {
		c.outputInvalid = false
		c.pubReset = true
		c.pubLenChanged = true
		c.pubStruct = true
		c.pubChangedKeys = c.pubChangedKeys[:0]
		c.pubEdgeKeys = c.pubEdgeKeys[:0]
		for k := range c.notifier.rowBuckets {
			c.pubEdgeKeys = append(c.pubEdgeKeys, k)
		}
		c.pendingPublish = true
		return true
	}

	if wasInit && sameOrder && len(changedKeys) == 0 && len(edgeKeys) == 0 {
		return false
	}

	if !wasInit {
		c.pubReset = len(outEntries) != 0
		c.pubLenChanged = len(outEntries) != 0
		c.pubStruct = len(outEntries) != 0
	} else if !sameOrder {
		if sameKeys {
			c.pubReorder = true
			c.pubStruct = true
		} else {
			c.pubReset = true
			c.pubLenChanged = len(outEntries) != oldOutLen
			c.pubStruct = true
		}
	}
	c.pubChangedKeys = append(c.pubChangedKeys[:0], changedKeys...)
	c.pubEdgeKeys = append(c.pubEdgeKeys[:0], edgeKeys...)
	c.pendingPublish = c.pubReset || c.pubReorder || c.pubLenChanged || c.pubStruct || len(c.pubChangedKeys) > 0 || len(c.pubEdgeKeys) > 0
	return c.pendingPublish
}

func (c *derivedModelCore[T]) publishDerivedChange(failed bool) {
	if failed {
		c.resetPendingPublish()
		c.notifier.lenSrc.notifyChanged(causeDerived)
		c.notifier.structSrc.notifyChanged(causeDerived)
		if ext := c.notifier.ext; ext != nil && ext.changeEnabled {
			ext.changeSrc.notifyChanged(causeDerived)
		}
		for _, b := range c.notifier.rowBuckets {
			b.source.notifyChanged(causeDerived)
		}
		return
	}
	if !c.pendingPublish {
		return
	}
	c.notifier.publishDerivedCommit(
		c.pubDeltas,
		c.pubReset,
		c.pubReorder,
		c.pubLenChanged,
		c.pubStruct,
		c.pubChangedKeys,
		c.pubEdgeKeys,
	)
	c.resetPendingPublish()
}

type readOnlyDerivedItem[T any] struct {
	key    string
	item   T
	srcVer uint64
}

func (c *derivedModelCore[T]) evaluateReadOnly(domain *valueDomain, parent *derivedClock, w *windowRuntime) []readOnlyDerivedItem[T] {
	c.node.source.checkOwner(domain)
	if c.srcNotifier != nil {
		c.srcNotifier.checkOwner(domain)
	}
	out := evaluateChecked(domain, parent, w, &c.node, c.computeReadOnly)
	if c.initialized && c.node.status == derivedClean && w != nil && w.recheckingDerivedReuse {
		if !c.matchesReadOnly(out) {
			w.reportMissingDerived(&c.node)
		}
	}
	return out
}

func (c *derivedModelCore[T]) computeReadOnly(at ReadContext) []readOnlyDerivedItem[T] {
	clock := at.(*derivedClock)
	var out []readOnlyDerivedItem[T]
	upstreamSrc := c.upstreamCore()
	if upstreamSrc != nil {
		srcItems := upstreamSrc.evaluateReadOnly(clock.domain, clock, clock.notifyWindow)
		out = make([]readOnlyDerivedItem[T], 0, len(srcItems))
		for _, ro := range srcItems {
			if c.mode == derivedModelFilter && !c.match(clock, ro.item) {
				continue
			}
			var sv uint64
			if upstreamSrc.initialized && !upstreamSrc.needFullReconcile {
				if fe := upstreamSrc.byKey[ro.key]; fe != nil && fe.included && fe.srcVer == ro.srcVer &&
					(!upstreamSrc.pure || sameValueSnapshot(reflect.ValueOf(&fe.item).Elem(), reflect.ValueOf(&ro.item).Elem())) {
					sv = fe.rowVer
				}
			}
			out = append(out, readOnlyDerivedItem[T]{key: ro.key, item: ro.item, srcVer: sv})
		}
	} else {
		n := c.sourceLen()
		out = make([]readOnlyDerivedItem[T], 0, n)
		for i := range n {
			k := c.source.Key(i)
			it := c.source.Item(i)
			if c.mode == derivedModelFilter && !c.match(clock, it) {
				continue
			}
			var sv uint64
			if c.srcKeyed != nil {
				sv = c.srcKeyed.rowVersionAt(i)
			}
			out = append(out, readOnlyDerivedItem[T]{key: k, item: it, srcVer: sv})
		}
	}
	if c.mode == derivedModelSort && len(out) > 1 {
		slices.SortStableFunc(out, func(a, b readOnlyDerivedItem[T]) int {
			return c.compare(clock, a.item, b.item)
		})
	}
	return out
}

// fullEvaluationKeys evaluates the model's keys from its source without the
// incremental cache, for the full rebuild of incremental verification (§4.7).
func (c *derivedModelCore[T]) fullEvaluationKeys(w *windowRuntime) []string {
	out := c.evaluateReadOnly(w.app.valueDomain(), nil, w)
	keys := make([]string, len(out))
	for i := range out {
		keys[i] = out[i].key
	}
	return keys
}

func (c *derivedModelCore[T]) matchesReadOnly(out []readOnlyDerivedItem[T]) bool {
	if len(out) != c.outTree.len() {
		return false
	}
	cur := c.outTree.first(nil)
	for _, ro := range out {
		if cur == nil {
			return false
		}
		e := cur.entry
		if e.key != ro.key {
			return false
		}
		if c.pure && !sameValueSnapshot(reflect.ValueOf(&e.item).Elem(), reflect.ValueOf(&ro.item).Elem()) {
			return false
		}
		if c.srcKeyed != nil && e.srcVer != ro.srcVer {
			return false
		}
		cur = cur.next(nil)
	}
	return cur == nil
}

func (c *derivedModelCore[T]) checkBounds(index int, name string) {
	n := c.outTree.len()
	if index < 0 || index >= n {
		panic(fmt.Sprintf("ui: %s index %d out of bounds (len=%d)", name, index, n))
	}
}

func (c *derivedModelCore[T]) len() int {
	return c.lenWith(nil)
}

func (c *derivedModelCore[T]) lenWith(domain *valueDomain) int {
	c.pullWith(domain)
	return c.outTree.len()
}

func (c *derivedModelCore[T]) keyAt(index int, name string) string {
	return c.keyAtWith(nil, index, name)
}

func (c *derivedModelCore[T]) keyAtWith(domain *valueDomain, index int, name string) string {
	c.pullWith(domain)
	c.checkBounds(index, name)
	return c.outTree.at(index, c.stepCounter).entry.key
}

func (c *derivedModelCore[T]) itemAt(index int, name string) T {
	return c.itemAtWith(nil, index, name)
}

func (c *derivedModelCore[T]) itemAtWith(domain *valueDomain, index int, name string) T {
	c.pullWith(domain)
	c.checkBounds(index, name)
	return c.outTree.at(index, c.stepCounter).entry.item
}

func (c *derivedModelCore[T]) indexOf(key string) int {
	c.pullContextless()
	e := c.byKey[key]
	if e == nil || !e.included {
		return -1
	}
	return e.outNode.rank(c.stepCounter)
}

func (c *derivedModelCore[T]) indexByRowKey(key string, hint int) int {
	if hint >= 0 && hint < c.outTree.len() {
		if nd := c.outTree.at(hint, c.stepCounter); nd != nil && nd.entry.key == key {
			return hint
		}
	}
	e := c.byKey[key]
	if e == nil || !e.included {
		return -1
	}
	return e.outNode.rank(c.stepCounter)
}

func (c *derivedModelCore[T]) rowVersionAt(index int) uint64 {
	return c.outTree.at(index, c.stepCounter).entry.rowVer
}

func (c *derivedModelCore[T]) readOnlyCtx(at ReadContext) (*valueDomain, *derivedClock, *windowRuntime, bool) {
	if clock, ok := at.(*derivedClock); ok {
		clock.checkActive()
		if !clock.readOnly {
			return nil, nil, nil, false
		}
		c.node.source.checkOwner(clock.domain)
		return clock.domain, clock, clock.notifyWindow, true
	}
	w, _ := valueReadAt(at)
	if w.rechecking || w.verifying() {
		domain := w.app.valueDomain()
		c.node.source.checkOwner(domain)
		return domain, nil, w, true
	}
	return nil, nil, nil, false
}

// prepareClockRead runs the checks of a computation's read and claims the
// model when tracking, without pulling it. As in Derived.Get, the caller then
// records the edge before pulling, so a failing evaluation of this model
// stays in the reader's failed reads as a retry edge (§4.2.6).
func (c *derivedModelCore[T]) prepareClockRead(clock *derivedClock) {
	clock.checkActive()
	c.node.source.checkOwner(clock.domain)
	c.node.checkCycle()
	if clock.tracking {
		c.bindHost(clock.domain)
	}
}

// commitClockRead records the version a successful pull left behind.
func commitClockRead(clock *derivedClock, index int) {
	if index >= 0 {
		read := &clock.reader.next[index]
		read.version = read.source.version
	}
}

func (c *derivedModelCore[T]) count(at ReadContext) int {
	if d, parent, w, ro := c.readOnlyCtx(at); ro {
		return len(c.evaluateReadOnly(d, parent, w))
	}
	if clock, ok := at.(*derivedClock); ok {
		c.prepareClockRead(clock)
		index := c.notifier.trackClockSource(clock, &c.notifier.lenSrc)
		c.node.pull(clock.domain)
		commitClockRead(clock, index)
		return c.outTree.len()
	}
	c.syncBeforeRead(at)
	saved := c.outTree.len()
	c.notifier.trackSource(at, &c.notifier.lenSrc, func(r *valueReader) {
		r.snapshot(func() bool { return c.outTree.len() == saved })
	})
	return saved
}

func (c *derivedModelCore[T]) at(at ReadContext, index int, name string) T {
	if d, parent, w, ro := c.readOnlyCtx(at); ro {
		out := c.evaluateReadOnly(d, parent, w)
		if index < 0 || index >= len(out) {
			panic(fmt.Sprintf("ui: %s index %d out of bounds (len=%d)", name, index, len(out)))
		}
		return out[index].item
	}
	if clock, ok := at.(*derivedClock); ok {
		c.prepareClockRead(clock)
		structIndex := c.notifier.trackClockSource(clock, &c.notifier.structSrc)
		c.node.pull(clock.domain)
		commitClockRead(clock, structIndex)
		c.checkBounds(index, name)
		e := c.outTree.at(index, c.stepCounter).entry
		c.notifier.trackClockRowKey(clock, e.key)
		return e.item
	}
	c.syncBeforeRead(at)
	c.checkBounds(index, name)
	e := c.outTree.at(index, c.stepCounter).entry
	key := e.key
	saved := e.item
	c.notifier.trackSource(at, &c.notifier.structSrc, nil)
	c.notifier.trackRowKey(at, key, func(r *valueReader) {
		r.snapshot(func() bool {
			if index >= c.outTree.len() {
				return false
			}
			cur := c.outTree.at(index, nil).entry
			if cur.key != key {
				return false
			}
			if c.pure {
				return sameValueSnapshot(reflect.ValueOf(&saved).Elem(), reflect.ValueOf(&cur.item).Elem())
			}
			return true
		})
	})
	return saved
}

func (c *derivedModelCore[T]) byKeyRead(at ReadContext, key string) (T, bool) {
	var zero T
	if d, parent, w, ro := c.readOnlyCtx(at); ro {
		if key == "" || strings.Contains(key, "/") {
			return zero, false
		}
		for _, roItem := range c.evaluateReadOnly(d, parent, w) {
			if roItem.key == key {
				return roItem.item, true
			}
		}
		return zero, false
	}
	if clock, ok := at.(*derivedClock); ok {
		c.prepareClockRead(clock)
		index := -1
		if key != "" && !strings.Contains(key, "/") {
			index = c.notifier.trackClockRowKey(clock, key)
		}
		c.node.pull(clock.domain)
		commitClockRead(clock, index)
		if e := c.byKey[key]; e != nil && e.included {
			return e.item, true
		}
		return zero, false
	}
	c.syncBeforeRead(at)
	if key == "" || strings.Contains(key, "/") {
		return zero, false
	}
	e := c.byKey[key]
	ok := e != nil && e.included
	var saved T
	if ok {
		saved = e.item
	}
	c.notifier.trackRowKey(at, key, func(r *valueReader) {
		r.snapshot(func() bool {
			cur := c.byKey[key]
			curOK := cur != nil && cur.included
			if curOK != ok {
				return false
			}
			if !curOK {
				return true
			}
			if c.pure {
				return sameValueSnapshot(reflect.ValueOf(&saved).Elem(), reflect.ValueOf(&cur.item).Elem())
			}
			return true
		})
	})
	if !ok {
		return zero, false
	}
	return saved, true
}

// FilteredModel is a reactive, incrementally maintained filtered view over a
// ListModel[T]. Create it with FilterModel; do not copy after first use.
//
// FilteredModel implements ListModel[T] and supports observable reads via Count,
// At, and ByKey, as well as incremental row/slice updates in ForEach. When its
// match predicate reads observable state through the supplied ReadContext,
// predicate changes automatically trigger incremental or full reconciliation.
type FilteredModel[T any] struct {
	core derivedModelCore[T]
}

// FilterModel constructs a FilteredModel[T] exposing all items from source for
// which match(at, item) returns true, preserving source order. match must not
// be nil.
func FilterModel[T any](source ListModel[T], match func(at ReadContext, item T) bool) *FilteredModel[T] {
	if match == nil {
		panic("ui: FilterModel requires a match function")
	}
	m := &FilteredModel[T]{}
	m.core.init(derivedModelFilter, source, match, nil)
	return m
}

func (*FilteredModel[T]) observablePropPtr()   {}
func (*FilteredModel[T]) observableStateType() {}

func (m *FilteredModel[T]) ensureInit() {
	if m == nil || m.core.match == nil {
		panic("ui: FilteredModel requires FilterModel")
	}
}

func (m *FilteredModel[T]) modelNotifier() *ModelNotifier {
	if m == nil {
		return nil
	}
	return &m.core.notifier
}

func (m *FilteredModel[T]) fullEvaluationKeys(w *windowRuntime) []string {
	if m == nil {
		return nil
	}
	m.ensureInit()
	return m.core.fullEvaluationKeys(w)
}

func (m *FilteredModel[T]) indexByRowKey(key string, hint int) int {
	if m == nil {
		return -1
	}
	return m.core.indexByRowKey(key, hint)
}

func (m *FilteredModel[T]) rowVersionAt(index int) uint64 {
	return m.core.rowVersionAt(index)
}

// Len returns the number of matching items without tracking reads (implements ListModel[T]).
func (m *FilteredModel[T]) Len() int {
	if m == nil {
		return 0
	}
	m.ensureInit()
	return m.core.len()
}

// Key returns the key of the matching item at index without tracking reads (implements ListModel[T]).
func (m *FilteredModel[T]) Key(index int) string {
	m.ensureInit()
	return m.core.keyAt(index, "FilteredModel")
}

// Item returns the matching item at index without tracking reads (implements ListModel[T]).
func (m *FilteredModel[T]) Item(index int) T {
	m.ensureInit()
	return m.core.itemAt(index, "FilteredModel")
}

// IndexOf returns the current index of key in the filtered output, or -1 if absent.
func (m *FilteredModel[T]) IndexOf(key string) int {
	if m == nil {
		return -1
	}
	m.ensureInit()
	return m.core.indexOf(key)
}

// Count returns the filtered item count and subscribes only to length changes.
func (m *FilteredModel[T]) Count(at ReadContext) int {
	m.ensureInit()
	return m.core.count(at)
}

// At returns the matching item at index and subscribes to structural and row updates.
func (m *FilteredModel[T]) At(at ReadContext, index int) T {
	m.ensureInit()
	return m.core.at(at, index, "FilteredModel")
}

// ByKey returns the matching item with key and whether it is present in the filtered output.
func (m *FilteredModel[T]) ByKey(at ReadContext, key string) (T, bool) {
	m.ensureInit()
	return m.core.byKeyRead(at, key)
}

// SortedModel is a reactive, incrementally maintained stably sorted view over
// a ListModel[T]. Create it with SortModel; do not copy after first use.
//
// Equal-comparing items preserve their relative order in source. SortedModel
// implements ListModel[T] and supports observable reads via Count, At, and
// ByKey, as well as O(log n) single-row repositioning and incremental updates
// in ForEach.
type SortedModel[T any] struct {
	core derivedModelCore[T]
}

// SortModel constructs a SortedModel[T] ordering source items stably by compare.
// compare must not be nil and must return < 0 when a precedes b, > 0 when a
// follows b, and 0 when equal (preserving source relative order on ties).
func SortModel[T any](source ListModel[T], compare func(at ReadContext, a, b T) int) *SortedModel[T] {
	if compare == nil {
		panic("ui: SortModel requires a compare function")
	}
	m := &SortedModel[T]{}
	m.core.init(derivedModelSort, source, nil, compare)
	return m
}

func (*SortedModel[T]) observablePropPtr()   {}
func (*SortedModel[T]) observableStateType() {}

func (m *SortedModel[T]) ensureInit() {
	if m == nil || m.core.compare == nil {
		panic("ui: SortedModel requires SortModel")
	}
}

func (m *SortedModel[T]) modelNotifier() *ModelNotifier {
	if m == nil {
		return nil
	}
	return &m.core.notifier
}

func (m *SortedModel[T]) fullEvaluationKeys(w *windowRuntime) []string {
	if m == nil {
		return nil
	}
	m.ensureInit()
	return m.core.fullEvaluationKeys(w)
}

func (m *SortedModel[T]) indexByRowKey(key string, hint int) int {
	if m == nil {
		return -1
	}
	return m.core.indexByRowKey(key, hint)
}

func (m *SortedModel[T]) rowVersionAt(index int) uint64 {
	return m.core.rowVersionAt(index)
}

// Len returns the number of sorted items without tracking reads (implements ListModel[T]).
func (m *SortedModel[T]) Len() int {
	if m == nil {
		return 0
	}
	m.ensureInit()
	return m.core.len()
}

// Key returns the key of the sorted item at index without tracking reads (implements ListModel[T]).
func (m *SortedModel[T]) Key(index int) string {
	m.ensureInit()
	return m.core.keyAt(index, "SortedModel")
}

// Item returns the sorted item at index without tracking reads (implements ListModel[T]).
func (m *SortedModel[T]) Item(index int) T {
	m.ensureInit()
	return m.core.itemAt(index, "SortedModel")
}

// IndexOf returns the current index of key in the sorted output, or -1 if absent.
func (m *SortedModel[T]) IndexOf(key string) int {
	if m == nil {
		return -1
	}
	m.ensureInit()
	return m.core.indexOf(key)
}

// Count returns the sorted item count and subscribes only to length changes.
func (m *SortedModel[T]) Count(at ReadContext) int {
	m.ensureInit()
	return m.core.count(at)
}

// At returns the sorted item at index and subscribes to structural and row updates.
func (m *SortedModel[T]) At(at ReadContext, index int) T {
	m.ensureInit()
	return m.core.at(at, index, "SortedModel")
}

// ByKey returns the sorted item with key and whether it is present.
func (m *SortedModel[T]) ByKey(at ReadContext, key string) (T, bool) {
	m.ensureInit()
	return m.core.byKeyRead(at, key)
}
