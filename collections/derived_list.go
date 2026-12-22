package collections

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/linuxsong/ambi/core"
)

const spliceRingCap = 256

// Compile-time assertions: both types satisfy core.ListSource[T].
var (
	_ core.ListSource[int] = (*FilterList[int])(nil)
	_ core.ListSource[int] = (*SortList[int])(nil)
)

type derivedListMode uint8

const (
	derivedModeFilter derivedListMode = iota
	derivedModeSort
)

type entryState uint8

const (
	entryClean entryState = iota
	entryPendingNew
	entryPendingDirty
	entryRemoved
)

type derivedEntry[T any] struct {
	item     T
	orderTag uint64
	state    entryState
	srcNode  orderRBNode[derivedEntry[T]]
	outNode  orderRBNode[derivedEntry[T]]
}

func getEntryOrderTag[T any](e *derivedEntry[T]) uint64 { return e.orderTag }
func setEntryOrderTag[T any](e *derivedEntry[T], v uint64) {
	e.orderTag = v
}

type snapshotKind uint8

const (
	snapshotLive snapshotKind = iota
	snapshotCleanReadOnly
	snapshotShadow
)

type syncSnapshot[T any] struct {
	outVer uint64
	shadow []T
	kind   snapshotKind
}

// syncSnapshotEqual compares only outVer: writable evaluations never persist
// kind == snapshotShadow, and clean read-only evaluations keep outVer equal so
// Computed.peekVersionRO reports zero false positives.
func syncSnapshotEqual[T any](a, b syncSnapshot[T]) bool {
	return a.outVer == b.outVer
}

type derivedListCore[T any] struct {
	mode        derivedListMode
	source      core.ListSource[T]
	match       func(rc core.ReadContext, item T) bool
	compare     func(rc core.ReadContext, a, b T) int
	condTracker *core.ReadTracker
	sync        *core.Computed[syncSnapshot[T]]

	srcTree orderRBTree[derivedEntry[T]]
	outTree orderRBTree[derivedEntry[T]]

	initialized     bool
	needFullRebuild bool
	syncedSrcVer    uint64
	syncedCondVer   uint64

	outVer      uint64
	ring        [spliceRingCap]core.ListSplice
	ringBaseVer uint64
}

func (c *derivedListCore[T]) init(
	mode derivedListMode,
	source core.ListSource[T],
	match func(rc core.ReadContext, item T) bool,
	compare func(rc core.ReadContext, a, b T) int,
) {
	c.mode = mode
	c.source = source
	c.match = match
	c.compare = compare
	c.condTracker = core.NewReadTracker()
	c.sync = core.NewCustomComputed(syncSnapshotEqual[T], c.recompute)
}

func (c *derivedListCore[T]) dropsCondOnShrink(baseLen, targetLen int) bool {
	if targetLen == 0 && baseLen > 0 {
		return true
	}
	return c.mode == derivedModeSort && targetLen == 1 && baseLen > 1
}

func (c *derivedListCore[T]) recompute(rc core.ReadContext) syncSnapshot[T] {
	curSrcVer := c.source.Version(rc)
	if core.IsVerifyReadOnly(rc) {
		return c.recomputeReadOnly(rc, curSrcVer)
	}
	if !c.initialized {
		curCondVer := c.condTracker.Version(rc)
		return c.rebuildFull(rc, curSrcVer, curCondVer, true)
	}
	if c.needFullRebuild {
		return c.rebuildFull(rc, curSrcVer, 0, false)
	}
	if curSrcVer == c.syncedSrcVer {
		curCondVer := c.condTracker.Version(rc)
		if curCondVer == c.syncedCondVer {
			return syncSnapshot[T]{outVer: c.outVer}
		}
		return c.rebuildFull(rc, curSrcVer, curCondVer, true)
	}
	return c.recomputeOnSourceChange(rc, curSrcVer)
}

func (c *derivedListCore[T]) recomputeOnSourceChange(rc core.ReadContext, curSrcVer uint64) syncSnapshot[T] {
	splices, srcCurVer, ok := c.source.SplicesSince(c.syncedSrcVer)
	if !ok || srcCurVer != curSrcVer {
		return c.rebuildFull(rc, curSrcVer, 0, false)
	}
	baseLen := c.srcTree.len()
	targetLen := c.source.Len(rc)
	if !validateSplices(baseLen, targetLen, splices) {
		return c.rebuildFull(rc, curSrcVer, 0, false)
	}
	if c.dropsCondOnShrink(baseLen, targetLen) {
		return c.applyIncremental(rc, curSrcVer, 0, splices, true)
	}
	curCondVer := c.condTracker.Version(rc)
	if curCondVer != c.syncedCondVer {
		return c.rebuildFull(rc, curSrcVer, curCondVer, true)
	}
	return c.applyIncremental(rc, curSrcVer, curCondVer, splices, false)
}

func (c *derivedListCore[T]) recomputeReadOnly(rc core.ReadContext, curSrcVer uint64) syncSnapshot[T] {
	if c.initialized && !c.needFullRebuild && curSrcVer == c.syncedSrcVer {
		if c.condTracker.Version(rc) == c.syncedCondVer {
			return syncSnapshot[T]{outVer: c.outVer, kind: snapshotCleanReadOnly}
		}
	}
	n := c.source.Len(rc)
	if n <= 0 {
		return syncSnapshot[T]{outVer: c.outVer + 1, kind: snapshotShadow}
	}
	items := make([]T, n)
	for i := range n {
		items[i] = c.source.At(rc, i)
	}
	if c.mode == derivedModeFilter {
		var shadow []T
		c.condTracker.Track(rc, func(trc core.ReadContext) {
			for _, it := range items {
				if c.match(trc, it) {
					shadow = append(shadow, it)
				}
			}
		})
		return syncSnapshot[T]{outVer: c.outVer + 1, shadow: shadow, kind: snapshotShadow}
	}
	if n > 1 {
		c.condTracker.Track(rc, func(trc core.ReadContext) {
			slices.SortStableFunc(items, func(a, b T) int {
				return c.compare(trc, a, b)
			})
		})
	}
	return syncSnapshot[T]{outVer: c.outVer + 1, shadow: items, kind: snapshotShadow}
}

func (c *derivedListCore[T]) resetOutBaseline() {
	c.outVer++
	c.ringBaseVer = c.outVer
	clear(c.ring[:])
}

func (c *derivedListCore[T]) recordOutSplice(s core.ListSplice, batchCount *int) {
	c.outVer++
	c.ring[(c.outVer-1)%spliceRingCap] = s
	if c.outVer-c.ringBaseVer > spliceRingCap {
		c.ringBaseVer = c.outVer - spliceRingCap
	}
	*batchCount++
}

func (c *derivedListCore[T]) loadEntries(rc core.ReadContext, n int) ([]*derivedEntry[T], []*orderRBNode[derivedEntry[T]], []*orderRBNode[derivedEntry[T]]) {
	entries := make([]*derivedEntry[T], n)
	srcNodes := make([]*orderRBNode[derivedEntry[T]], n)
	var outNodes []*orderRBNode[derivedEntry[T]]
	if c.mode == derivedModeSort {
		outNodes = make([]*orderRBNode[derivedEntry[T]], n)
	}
	for i := range n {
		e := &derivedEntry[T]{
			item:  c.source.At(rc, i),
			state: entryClean,
		}
		e.srcNode.entry = e
		e.outNode.entry = e
		entries[i] = e
		srcNodes[i] = &e.srcNode
		if c.mode == derivedModeSort {
			outNodes[i] = &e.outNode
		}
	}
	assignUniformOrderTags(entries, 0, orderTagMax, setEntryOrderTag[T])
	return entries, srcNodes, outNodes
}

func (c *derivedListCore[T]) rebuildFull(
	rc core.ReadContext,
	curSrcVer uint64,
	curCondVer uint64,
	hasCondVer bool,
) syncSnapshot[T] {
	n := c.source.Len(rc)
	var entries []*derivedEntry[T]
	var srcNodes []*orderRBNode[derivedEntry[T]]
	var outNodes []*orderRBNode[derivedEntry[T]]
	if n > 0 {
		entries, srcNodes, outNodes = c.loadEntries(rc, n)
	}

	tracker := c.condTracker
	syncedCondVer := curCondVer
	if !hasCondVer {
		// Allocate a fresh empty tracker and subscribe rc BEFORE Replace so:
		// (1) discarded old dependencies on c.condTracker are never pulled;
		// (2) Version(rc) is NEVER called after Replace, preserving any deferred
		//     write-after-read newDrifted check without poisoning c.sync.deps;
		// (3) if user callbacks panic, c.condTracker and old trees stay untouched.
		tracker = core.NewReadTracker()
		syncedCondVer = tracker.Version(rc)
	}

	// Execute all fallible user callbacks via Replace before touching either tree
	// or the output splice ring so panics leave existing state untouched.
	if n <= 0 || (c.mode == derivedModeSort && n == 1) {
		if hasCondVer {
			tracker.Replace(rc, nil)
		}
	} else if c.mode == derivedModeFilter {
		outNodes = make([]*orderRBNode[derivedEntry[T]], 0, n)
		tracker.Replace(rc, func(trc core.ReadContext) {
			for _, e := range entries {
				if c.match(trc, e.item) {
					outNodes = append(outNodes, &e.outNode)
				}
			}
		})
	} else {
		tracker.Replace(rc, func(trc core.ReadContext) {
			slices.SortStableFunc(outNodes, func(a, b *orderRBNode[derivedEntry[T]]) int {
				if d := c.compare(trc, a.entry.item, b.entry.item); d != 0 {
					return d
				}
				return cmp.Compare(a.entry.orderTag, b.entry.orderTag)
			})
		})
	}

	if !hasCondVer {
		c.condTracker.Reset()
		c.condTracker = tracker
	}
	if len(srcNodes) == 0 {
		c.srcTree.clear()
	} else {
		c.srcTree.buildFromSorted(srcNodes)
	}
	if len(outNodes) == 0 {
		c.outTree.clear()
	} else {
		c.outTree.buildFromSorted(outNodes)
	}
	c.resetOutBaseline()
	c.syncedSrcVer = curSrcVer
	c.syncedCondVer = syncedCondVer
	c.initialized = true
	c.needFullRebuild = false
	return syncSnapshot[T]{outVer: c.outVer}
}

func validateSplices(baseLen, targetLen int, splices []core.ListSplice) bool {
	if baseLen < 0 || targetLen < 0 {
		return false
	}
	simLen := baseLen
	totalInserts := 0
	for _, sp := range splices {
		switch sp.Kind {
		case core.ListSpliceEdit:
			if sp.Index < 0 || sp.DeleteCount < 0 || sp.InsertCount < 0 {
				return false
			}
			if sp.Index > simLen || sp.DeleteCount > simLen-sp.Index {
				return false
			}
			afterDel := simLen - sp.DeleteCount
			if sp.InsertCount > math.MaxInt32-afterDel || sp.InsertCount > math.MaxInt32-totalInserts {
				return false
			}
			simLen = afterDel + sp.InsertCount
			totalInserts += sp.InsertCount
		case core.ListSpliceSet:
			if sp.Index < 0 || sp.Index >= simLen {
				return false
			}
		default:
			return false
		}
	}
	if simLen != targetLen {
		return false
	}
	maxInserts := max(uint64(baseLen)+uint64(targetLen), spliceRingCap)
	return uint64(totalInserts) <= maxInserts
}

func (c *derivedListCore[T]) applyIncremental(
	rc core.ReadContext,
	curSrcVer uint64,
	curCondVer uint64,
	splices []core.ListSplice,
	dropCond bool,
) syncSnapshot[T] {
	// Mark needFullRebuild before mutating trees so any mid-batch panic forces
	// SplicesSince fallback and a clean full rebuild on the next evaluation.
	c.needFullRebuild = true

	// Phase 1: replay structural skeleton onto srcTree without reading source items
	// and without touching condTracker so delete-only splices keep condition edges.
	batchOutCount := 0
	pending := c.replaySkeleton(splices, &batchOutCount)

	// Phase 2: materialize surviving new/dirty entries outside Track, then apply
	// match/compare updates inside a single Track scope without touching source or rc.
	c.applyPending(rc, pending, &batchOutCount, dropCond)

	if dropCond {
		tracker := core.NewReadTracker()
		curCondVer = tracker.Version(rc)
		c.condTracker.Reset()
		c.condTracker = tracker
	}
	if batchOutCount > spliceRingCap {
		c.ringBaseVer = c.outVer
		clear(c.ring[:])
	}
	c.syncedSrcVer = curSrcVer
	c.syncedCondVer = curCondVer
	c.needFullRebuild = false
	return syncSnapshot[T]{outVer: c.outVer}
}

func (c *derivedListCore[T]) replaySkeleton(splices []core.ListSplice, batchOutCount *int) []*derivedEntry[T] {
	var pending []*derivedEntry[T]
	for _, sp := range splices {
		if sp.Kind == core.ListSpliceEdit {
			c.replayDeleteRange(sp.Index, sp.DeleteCount, batchOutCount)
			pending = c.replayInsertRange(sp.Index, sp.InsertCount, pending)
			continue
		}
		e := c.srcTree.at(sp.Index).entry
		if e.state == entryClean {
			e.state = entryPendingDirty
			pending = append(pending, e)
		}
	}
	return pending
}

func (c *derivedListCore[T]) replayDeleteRange(index, count int, batchOutCount *int) {
	if count == 0 {
		return
	}
	cur := c.srcTree.at(index)
	for range count {
		nxt := cur.next()
		c.removeSourceEntry(cur, batchOutCount)
		cur = nxt
	}
}

func (c *derivedListCore[T]) removeSourceEntry(cur *orderRBNode[derivedEntry[T]], batchOutCount *int) {
	e := cur.entry
	c.srcTree.remove(cur)
	if e.outNode.inTree() {
		outRank := e.outNode.rank()
		c.outTree.remove(&e.outNode)
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceEdit,
			Index:       outRank,
			DeleteCount: 1,
		}, batchOutCount)
	}
	var zero T
	e.item = zero
	e.orderTag = 0
	e.state = entryRemoved
}

func (c *derivedListCore[T]) replayInsertRange(index, count int, pending []*derivedEntry[T]) []*derivedEntry[T] {
	if count == 0 {
		return pending
	}
	var prev, next *orderRBNode[derivedEntry[T]]
	if index > 0 {
		prev = c.srcTree.at(index - 1)
		next = prev.next()
	} else {
		next = c.srcTree.first()
	}
	for range count {
		e := &derivedEntry[T]{state: entryPendingNew}
		e.srcNode.entry = e
		e.outNode.entry = e
		e.orderTag = allocOrderTag(prev, next, getEntryOrderTag[T], setEntryOrderTag[T])
		c.srcTree.insertAfter(prev, &e.srcNode)
		prev = &e.srcNode
		pending = append(pending, e)
	}
	return pending
}

func (c *derivedListCore[T]) removeDirtySortNodes(pending []*derivedEntry[T], batchOutCount *int) {
	for _, e := range pending {
		if e.state != entryPendingDirty || !e.srcNode.inTree() || !e.outNode.inTree() {
			continue
		}
		oldRank := e.outNode.rank()
		c.outTree.remove(&e.outNode)
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceEdit,
			Index:       oldRank,
			DeleteCount: 1,
		}, batchOutCount)
	}
}

func (c *derivedListCore[T]) applyPending(
	rc core.ReadContext,
	pending []*derivedEntry[T],
	batchOutCount *int,
	dropCond bool,
) {
	if len(pending) == 0 {
		return
	}
	// Remove every dirty SortList node by pointer before mutating any item so
	// outTree stays strictly ordered even when T holds reference payloads.
	if c.mode == derivedModeSort {
		c.removeDirtySortNodes(pending, batchOutCount)
	}

	// Materialize source items outside Track so source reads never pollute condTracker.
	live := pending[:0]
	for _, e := range pending {
		if e.state == entryRemoved || !e.srcNode.inTree() {
			continue
		}
		e.item = c.source.At(rc, e.srcNode.rank())
		live = append(live, e)
	}
	if len(live) == 0 {
		return
	}
	if dropCond && len(live) == 1 {
		// SortList shrinking to a single new/dirty entry has an empty outTree after
		// removeDirtySortNodes; attach directly with zero compare calls or Track.
		e := live[0]
		c.outTree.attach(nil, &e.outNode, false)
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceEdit,
			Index:       0,
			InsertCount: 1,
		}, batchOutCount)
		e.state = entryClean
		return
	}

	c.condTracker.Track(rc, func(trc core.ReadContext) {
		for _, e := range live {
			if c.mode == derivedModeFilter {
				c.applyFilterEntry(trc, e, batchOutCount)
			} else {
				c.applySortEntry(trc, e, batchOutCount)
			}
			e.state = entryClean
		}
	})
}

func (c *derivedListCore[T]) applyFilterEntry(trc core.ReadContext, e *derivedEntry[T], batchOutCount *int) {
	matched := c.match(trc, e.item)
	wasIn := e.state == entryPendingDirty && e.outNode.inTree()
	switch {
	case wasIn && matched:
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceSet,
			Index:       e.outNode.rank(),
			DeleteCount: 1,
			InsertCount: 1,
		}, batchOutCount)
	case wasIn && !matched:
		oldRank := e.outNode.rank()
		c.outTree.remove(&e.outNode)
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceEdit,
			Index:       oldRank,
			DeleteCount: 1,
		}, batchOutCount)
	case matched:
		c.insertByOrderTag(&e.outNode)
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceEdit,
			Index:       e.outNode.rank(),
			InsertCount: 1,
		}, batchOutCount)
	}
}

func (c *derivedListCore[T]) insertByOrderTag(node *orderRBNode[derivedEntry[T]]) {
	tag := node.entry.orderTag
	var parent *orderRBNode[derivedEntry[T]]
	goLeft := false
	cur := c.outTree.root
	for cur != nil {
		parent = cur
		if tag < cur.entry.orderTag {
			goLeft = true
			cur = cur.left
		} else {
			goLeft = false
			cur = cur.right
		}
	}
	c.outTree.attach(parent, node, goLeft)
}

func (c *derivedListCore[T]) applySortEntry(trc core.ReadContext, e *derivedEntry[T], batchOutCount *int) {
	c.outTree.insertByCompare(&e.outNode, func(a, b *derivedEntry[T]) int {
		if d := c.compare(trc, a.item, b.item); d != 0 {
			return d
		}
		return cmp.Compare(a.orderTag, b.orderTag)
	})
	c.recordOutSplice(core.ListSplice{
		Kind:        core.ListSpliceEdit,
		Index:       e.outNode.rank(),
		InsertCount: 1,
	}, batchOutCount)
}

func (c *derivedListCore[T]) splicesSince(sinceVersion uint64) (splices []core.ListSplice, currentVersion uint64, ok bool) {
	cur := c.outVer
	if c.needFullRebuild {
		return nil, cur, false
	}
	if sinceVersion == cur {
		return nil, cur, true
	}
	if sinceVersion > cur || sinceVersion < c.ringBaseVer {
		return nil, cur, false
	}
	count := int(cur - sinceVersion)
	out := make([]core.ListSplice, count)
	for i := range count {
		v := sinceVersion + uint64(i) + 1
		out[i] = c.ring[(v-1)%spliceRingCap]
	}
	return out, cur, true
}

func (c *derivedListCore[T]) snapshotLen(snap syncSnapshot[T]) int {
	if snap.kind == snapshotShadow {
		return len(snap.shadow)
	}
	return c.outTree.len()
}

func (c *derivedListCore[T]) snapshotAt(op string, snap syncSnapshot[T], index int) T {
	switch snap.kind {
	case snapshotShadow:
		if index < 0 || index >= len(snap.shadow) {
			panic(fmt.Sprintf("collections: %s index %d out of bounds [0, %d)", op, index, len(snap.shadow)))
		}
		return snap.shadow[index]
	case snapshotCleanReadOnly:
		return c.itemAtReadOnly(op, index)
	case snapshotLive:
		return c.itemAt(op, index)
	}
	panic(fmt.Sprintf("collections: %s invalid snapshot kind %d", op, snap.kind))
}

func (c *derivedListCore[T]) snapshotSlice(snap syncSnapshot[T]) []T {
	if snap.kind == snapshotShadow {
		if len(snap.shadow) == 0 {
			return nil
		}
		return slices.Clone(snap.shadow)
	}
	return c.copyOutSlice()
}

func (c *derivedListCore[T]) itemAtReadOnly(op string, index int) T {
	n := c.outTree.len()
	if index < 0 || index >= n {
		panic(fmt.Sprintf("collections: %s index %d out of bounds [0, %d)", op, index, n))
	}
	cur := c.outTree.root
	rem := index
	for cur != nil {
		leftSize := int(orderNodeSize(cur.left))
		switch {
		case rem < leftSize:
			cur = cur.left
		case rem == leftSize:
			return cur.entry.item
		default:
			rem -= leftSize + 1
			cur = cur.right
		}
	}
	panic(fmt.Sprintf("collections: %s index %d out of bounds [0, %d)", op, index, n))
}

func (c *derivedListCore[T]) itemAt(op string, index int) T {
	n := c.outTree.len()
	if index < 0 || index >= n {
		panic(fmt.Sprintf("collections: %s index %d out of bounds [0, %d)", op, index, n))
	}
	return c.outTree.at(index).entry.item
}

func (c *derivedListCore[T]) copyOutSlice() []T {
	n := c.outTree.len()
	if n == 0 {
		return nil
	}
	out := make([]T, 0, n)
	for cur := c.outTree.first(); cur != nil; cur = cur.next() {
		out = append(out, cur.entry.item)
	}
	return out
}

// FilterList is a lazily synchronized, incrementally filtered projection over
// a core.ListSource[T] preserving source order.
type FilterList[T any] struct {
	core derivedListCore[T]
}

// NewFilterList creates an incremental filtered projection over source in source order.
// Panics if source or match is nil.
// match may read reactive *core.State / *core.Computed via rc, and must be a pure read-only
// callback (writing reactive state while bound to an App triggers lifecyclePhaseError).
func NewFilterList[T any](
	source core.ListSource[T],
	match func(rc core.ReadContext, item T) bool,
) *FilterList[T] {
	if source == nil {
		panic("collections: NewFilterList requires a non-nil source")
	}
	if match == nil {
		panic("collections: NewFilterList requires a non-nil match function")
	}
	f := &FilterList[T]{}
	f.core.init(derivedModeFilter, source, match, nil)
	return f
}

func (f *FilterList[T]) ensureInit() {
	if f.core.sync == nil {
		panic("collections: FilterList requires NewFilterList")
	}
}

// Len synchronizes the projection, subscribes rc to output changes, and returns its length.
func (f *FilterList[T]) Len(rc core.ReadContext) int {
	if f == nil {
		return 0
	}
	f.ensureInit()
	return f.core.snapshotLen(f.core.sync.Get(rc))
}

// At synchronizes the projection, subscribes rc to output changes, and returns the item at index.
// Panics if f is nil or index is out of bounds.
func (f *FilterList[T]) At(rc core.ReadContext, index int) T {
	if f == nil {
		panic("collections: FilterList.At called on nil FilterList")
	}
	f.ensureInit()
	return f.core.snapshotAt("FilterList.At", f.core.sync.Get(rc), index)
}

// Version synchronizes the projection, subscribes rc to output changes, and returns its output version.
func (f *FilterList[T]) Version(rc core.ReadContext) uint64 {
	if f == nil {
		return 0
	}
	f.ensureInit()
	return f.core.sync.Get(rc).outVer
}

// SplicesSince performs a read-only query of the private splice ring produced by the most recent
// mutable synchronization commit. Callers must invoke Version(rc), Len(rc), or PeekLen() first to
// synchronize; if a read-only verification returns a shadow version differing from the committed
// ring version, callers naturally fall back to a full read-only scan.
func (f *FilterList[T]) SplicesSince(sinceVersion uint64) (splices []core.ListSplice, currentVersion uint64, ok bool) {
	if f == nil {
		return nil, 0, sinceVersion == 0
	}
	f.ensureInit()
	return f.core.splicesSince(sinceVersion)
}

// PeekLen synchronizes via the private Computed.Peek and returns the current length without subscribing.
func (f *FilterList[T]) PeekLen() int {
	if f == nil {
		return 0
	}
	f.ensureInit()
	return f.core.snapshotLen(f.core.sync.Peek())
}

// PeekAt synchronizes via the private Computed.Peek and returns the item at index without subscribing.
// Panics if f is nil or index is out of bounds.
func (f *FilterList[T]) PeekAt(index int) T {
	if f == nil {
		panic("collections: FilterList.PeekAt called on nil FilterList")
	}
	f.ensureInit()
	return f.core.snapshotAt("FilterList.PeekAt", f.core.sync.Peek(), index)
}

// PeekSlice synchronizes via the private Computed.Peek and returns a defensive copy of the projected items.
func (f *FilterList[T]) PeekSlice() []T {
	if f == nil {
		return nil
	}
	f.ensureInit()
	return f.core.snapshotSlice(f.core.sync.Peek())
}

// SortList is a lazily synchronized, incrementally maintained stably-sorted projection
// over a core.ListSource[T].
type SortList[T any] struct {
	core derivedListCore[T]
}

// NewSortList creates an incremental stably-sorted projection over source.
// Panics if source or compare is nil.
// compare returns <0, 0, >0 and may read reactive *core.State / *core.Computed via rc;
// compare must be a pure read-only callback (writing reactive state while bound to an App
// triggers lifecyclePhaseError). Ties are broken deterministically by source order tag.
func NewSortList[T any](
	source core.ListSource[T],
	compare func(rc core.ReadContext, a, b T) int,
) *SortList[T] {
	if source == nil {
		panic("collections: NewSortList requires a non-nil source")
	}
	if compare == nil {
		panic("collections: NewSortList requires a non-nil compare function")
	}
	s := &SortList[T]{}
	s.core.init(derivedModeSort, source, nil, compare)
	return s
}

func (s *SortList[T]) ensureInit() {
	if s.core.sync == nil {
		panic("collections: SortList requires NewSortList")
	}
}

// Len synchronizes the projection, subscribes rc to output changes, and returns its length.
func (s *SortList[T]) Len(rc core.ReadContext) int {
	if s == nil {
		return 0
	}
	s.ensureInit()
	return s.core.snapshotLen(s.core.sync.Get(rc))
}

// At synchronizes the projection, subscribes rc to output changes, and returns the item at index.
// Panics if s is nil or index is out of bounds.
func (s *SortList[T]) At(rc core.ReadContext, index int) T {
	if s == nil {
		panic("collections: SortList.At called on nil SortList")
	}
	s.ensureInit()
	return s.core.snapshotAt("SortList.At", s.core.sync.Get(rc), index)
}

// Version synchronizes the projection, subscribes rc to output changes, and returns its output version.
func (s *SortList[T]) Version(rc core.ReadContext) uint64 {
	if s == nil {
		return 0
	}
	s.ensureInit()
	return s.core.sync.Get(rc).outVer
}

// SplicesSince performs a read-only query of the private splice ring produced by the most recent
// mutable synchronization commit. Callers must invoke Version(rc), Len(rc), or PeekLen() first to
// synchronize; if a read-only verification returns a shadow version differing from the committed
// ring version, callers naturally fall back to a full read-only scan.
func (s *SortList[T]) SplicesSince(sinceVersion uint64) (splices []core.ListSplice, currentVersion uint64, ok bool) {
	if s == nil {
		return nil, 0, sinceVersion == 0
	}
	s.ensureInit()
	return s.core.splicesSince(sinceVersion)
}

// PeekLen synchronizes via the private Computed.Peek and returns the current length without subscribing.
func (s *SortList[T]) PeekLen() int {
	if s == nil {
		return 0
	}
	s.ensureInit()
	return s.core.snapshotLen(s.core.sync.Peek())
}

// PeekAt synchronizes via the private Computed.Peek and returns the item at index without subscribing.
// Panics if s is nil or index is out of bounds.
func (s *SortList[T]) PeekAt(index int) T {
	if s == nil {
		panic("collections: SortList.PeekAt called on nil SortList")
	}
	s.ensureInit()
	return s.core.snapshotAt("SortList.PeekAt", s.core.sync.Peek(), index)
}

// PeekSlice synchronizes via the private Computed.Peek and returns a defensive copy of the projected items.
func (s *SortList[T]) PeekSlice() []T {
	if s == nil {
		return nil
	}
	s.ensureInit()
	return s.core.snapshotSlice(s.core.sync.Peek())
}
