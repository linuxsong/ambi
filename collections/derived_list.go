package collections

import (
	"cmp"
	"fmt"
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

type derivedListCore[T any] struct {
	mode        derivedListMode
	source      core.ListSource[T]
	match       func(rc core.ReadContext, item T) bool
	compare     func(rc core.ReadContext, a, b T) int
	condTracker *core.ReadTracker
	sync        *core.Computed[uint64]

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
	c.sync = core.NewComputed(c.recompute)
}

func (c *derivedListCore[T]) recompute(rc core.ReadContext) uint64 {
	curSrcVer := c.source.Version(rc)
	curCondVer := c.condTracker.Version(rc)
	if c.initialized && !c.needFullRebuild && curSrcVer == c.syncedSrcVer && curCondVer == c.syncedCondVer {
		return c.outVer
	}
	if !c.initialized || c.needFullRebuild || curCondVer != c.syncedCondVer {
		return c.rebuildFull(rc, curSrcVer)
	}
	splices, srcCurVer, ok := c.source.SplicesSince(c.syncedSrcVer)
	if !ok || srcCurVer != curSrcVer {
		return c.rebuildFull(rc, curSrcVer)
	}
	return c.applyIncremental(rc, curSrcVer, splices)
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

func (c *derivedListCore[T]) rebuildFull(rc core.ReadContext, curSrcVer uint64) uint64 {
	c.needFullRebuild = true
	c.condTracker.Reset()
	c.srcTree.clear()
	c.outTree.clear()

	n := c.source.Len(rc)
	if n > 0 {
		if c.mode == derivedModeFilter {
			c.rebuildFilterNodes(rc, n)
		} else {
			c.rebuildSortNodes(rc, n)
		}
	}

	c.resetOutBaseline()
	c.syncedSrcVer = curSrcVer
	c.syncedCondVer = c.condTracker.Version(rc)
	c.initialized = true
	c.needFullRebuild = false
	return c.outVer
}

func (c *derivedListCore[T]) rebuildFilterNodes(rc core.ReadContext, n int) {
	entries := make([]*derivedEntry[T], n)
	srcNodes := make([]*orderRBNode[derivedEntry[T]], n)
	outNodes := make([]*orderRBNode[derivedEntry[T]], 0, n)

	for i := range n {
		e := &derivedEntry[T]{
			item:  c.source.At(rc, i),
			state: entryClean,
		}
		e.srcNode.entry = e
		e.outNode.entry = e
		entries[i] = e
		srcNodes[i] = &e.srcNode
	}

	assignUniformOrderTags(entries, 0, orderTagMax, setEntryOrderTag[T])
	c.condTracker.Track(rc, func(trc core.ReadContext) {
		for _, e := range entries {
			if c.match(trc, e.item) {
				outNodes = append(outNodes, &e.outNode)
			}
		}
	})

	c.srcTree.buildFromSorted(srcNodes)
	c.outTree.buildFromSorted(outNodes)
}

func (c *derivedListCore[T]) rebuildSortNodes(rc core.ReadContext, n int) {
	entries := make([]*derivedEntry[T], n)
	srcNodes := make([]*orderRBNode[derivedEntry[T]], n)
	outNodes := make([]*orderRBNode[derivedEntry[T]], n)

	for i := range n {
		e := &derivedEntry[T]{
			item:  c.source.At(rc, i),
			state: entryClean,
		}
		e.srcNode.entry = e
		e.outNode.entry = e
		entries[i] = e
		srcNodes[i] = &e.srcNode
		outNodes[i] = &e.outNode
	}

	assignUniformOrderTags(entries, 0, orderTagMax, setEntryOrderTag[T])
	if n > 1 {
		c.condTracker.Track(rc, func(trc core.ReadContext) {
			slices.SortStableFunc(outNodes, func(a, b *orderRBNode[derivedEntry[T]]) int {
				if d := c.compare(trc, a.entry.item, b.entry.item); d != 0 {
					return d
				}
				return cmp.Compare(a.entry.orderTag, b.entry.orderTag)
			})
		})
	}

	c.srcTree.buildFromSorted(srcNodes)
	c.outTree.buildFromSorted(outNodes)
}

func (c *derivedListCore[T]) applyIncremental(rc core.ReadContext, curSrcVer uint64, splices []core.ListSplice) uint64 {
	// Mark needFullRebuild before mutating trees so any mid-batch panic triggers
	// a clean full rebuild on the next evaluation.
	c.needFullRebuild = true

	// Phase 1: replay structural skeleton onto srcTree without reading source items
	// and without touching condTracker so delete-only splices keep condition edges.
	batchOutCount := 0
	pending, ok := c.replaySkeleton(splices, &batchOutCount)
	if !ok || c.srcTree.len() != c.source.Len(rc) {
		return c.rebuildFull(rc, curSrcVer)
	}

	// Phase 2: materialize surviving new/dirty entries at their final source index.
	c.applyPending(rc, pending, &batchOutCount)

	if batchOutCount > spliceRingCap {
		c.ringBaseVer = c.outVer
		clear(c.ring[:])
	}
	c.syncedSrcVer = curSrcVer
	c.syncedCondVer = c.condTracker.Version(rc)
	c.needFullRebuild = false
	return c.outVer
}

func (c *derivedListCore[T]) replaySkeleton(splices []core.ListSplice, batchOutCount *int) ([]*derivedEntry[T], bool) {
	var pending []*derivedEntry[T]
	for _, sp := range splices {
		switch sp.Kind {
		case core.ListSpliceEdit:
			if sp.Index < 0 || sp.DeleteCount < 0 || sp.InsertCount < 0 {
				return nil, false
			}
			srcLen := c.srcTree.len()
			if sp.Index > srcLen || sp.DeleteCount > srcLen-sp.Index {
				return nil, false
			}
			c.replayDeleteRange(sp.Index, sp.DeleteCount, batchOutCount)
			pending = c.replayInsertRange(sp.Index, sp.InsertCount, pending)
		case core.ListSpliceSet:
			if sp.Index < 0 || sp.Index >= c.srcTree.len() {
				return nil, false
			}
			e := c.srcTree.at(sp.Index).entry
			if e.state == entryClean {
				e.state = entryPendingDirty
				pending = append(pending, e)
			}
		default:
			return nil, false
		}
	}
	return pending, true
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

func (c *derivedListCore[T]) applyPending(rc core.ReadContext, pending []*derivedEntry[T], batchOutCount *int) {
	for _, e := range pending {
		if e.state == entryRemoved || !e.srcNode.inTree() {
			continue
		}
		finalIdx := e.srcNode.rank()
		newItem := c.source.At(rc, finalIdx)
		wasDirty := e.state == entryPendingDirty
		if c.mode == derivedModeFilter {
			c.materializeFilterEntry(rc, e, newItem, wasDirty, batchOutCount)
		} else {
			c.materializeSortEntry(rc, e, newItem, wasDirty, batchOutCount)
		}
		e.state = entryClean
	}
}

func (c *derivedListCore[T]) materializeFilterEntry(
	rc core.ReadContext,
	e *derivedEntry[T],
	newItem T,
	wasDirty bool,
	batchOutCount *int,
) {
	var matched bool
	c.condTracker.Track(rc, func(trc core.ReadContext) {
		matched = c.match(trc, newItem)
	})
	wasIn := wasDirty && e.outNode.inTree()
	e.item = newItem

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

func (c *derivedListCore[T]) materializeSortEntry(
	rc core.ReadContext,
	e *derivedEntry[T],
	newItem T,
	wasDirty bool,
	batchOutCount *int,
) {
	// Remove dirty entries by pointer before mutating e.item so outTree stays
	// strictly ordered while searching for the new position.
	if wasDirty && e.outNode.inTree() {
		oldRank := e.outNode.rank()
		c.outTree.remove(&e.outNode)
		c.recordOutSplice(core.ListSplice{
			Kind:        core.ListSpliceEdit,
			Index:       oldRank,
			DeleteCount: 1,
		}, batchOutCount)
	}
	e.item = newItem
	c.condTracker.Track(rc, func(trc core.ReadContext) {
		c.outTree.insertByCompare(&e.outNode, func(a, b *derivedEntry[T]) int {
			if d := c.compare(trc, a.item, b.item); d != 0 {
				return d
			}
			return cmp.Compare(a.orderTag, b.orderTag)
		})
	})
	c.recordOutSplice(core.ListSplice{
		Kind:        core.ListSpliceEdit,
		Index:       e.outNode.rank(),
		InsertCount: 1,
	}, batchOutCount)
}

func (c *derivedListCore[T]) splicesSince(sinceVersion uint64) (splices []core.ListSplice, currentVersion uint64, ok bool) {
	cur := c.outVer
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
// match may read reactive *core.State / *core.Computed via rc.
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
	_ = f.core.sync.Get(rc)
	return f.core.outTree.len()
}

// At synchronizes the projection, subscribes rc to output changes, and returns the item at index.
// Panics if f is nil or index is out of bounds.
func (f *FilterList[T]) At(rc core.ReadContext, index int) T {
	if f == nil {
		panic("collections: FilterList.At called on nil FilterList")
	}
	f.ensureInit()
	_ = f.core.sync.Get(rc)
	return f.core.itemAt("FilterList.At", index)
}

// Version synchronizes the projection, subscribes rc to output changes, and returns its output version.
func (f *FilterList[T]) Version(rc core.ReadContext) uint64 {
	if f == nil {
		return 0
	}
	f.ensureInit()
	return f.core.sync.Get(rc)
}

// SplicesSince performs a read-only query of the private splice ring produced by the most recent
// synchronization. Callers must invoke Version(rc), Len(rc), or PeekLen() first to synchronize.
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
	_ = f.core.sync.Peek()
	return f.core.outTree.len()
}

// PeekAt synchronizes via the private Computed.Peek and returns the item at index without subscribing.
// Panics if f is nil or index is out of bounds.
func (f *FilterList[T]) PeekAt(index int) T {
	if f == nil {
		panic("collections: FilterList.PeekAt called on nil FilterList")
	}
	f.ensureInit()
	_ = f.core.sync.Peek()
	return f.core.itemAt("FilterList.PeekAt", index)
}

// PeekSlice synchronizes via the private Computed.Peek and returns a defensive copy of the projected items.
func (f *FilterList[T]) PeekSlice() []T {
	if f == nil {
		return nil
	}
	f.ensureInit()
	_ = f.core.sync.Peek()
	return f.core.copyOutSlice()
}

// SortList is a lazily synchronized, incrementally maintained stably-sorted projection
// over a core.ListSource[T].
type SortList[T any] struct {
	core derivedListCore[T]
}

// NewSortList creates an incremental stably-sorted projection over source.
// Panics if source or compare is nil.
// compare returns <0, 0, >0 and may read reactive *core.State / *core.Computed via rc;
// ties are broken deterministically by source order tag.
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
	_ = s.core.sync.Get(rc)
	return s.core.outTree.len()
}

// At synchronizes the projection, subscribes rc to output changes, and returns the item at index.
// Panics if s is nil or index is out of bounds.
func (s *SortList[T]) At(rc core.ReadContext, index int) T {
	if s == nil {
		panic("collections: SortList.At called on nil SortList")
	}
	s.ensureInit()
	_ = s.core.sync.Get(rc)
	return s.core.itemAt("SortList.At", index)
}

// Version synchronizes the projection, subscribes rc to output changes, and returns its output version.
func (s *SortList[T]) Version(rc core.ReadContext) uint64 {
	if s == nil {
		return 0
	}
	s.ensureInit()
	return s.core.sync.Get(rc)
}

// SplicesSince performs a read-only query of the private splice ring produced by the most recent
// synchronization. Callers must invoke Version(rc), Len(rc), or PeekLen() first to synchronize.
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
	_ = s.core.sync.Peek()
	return s.core.outTree.len()
}

// PeekAt synchronizes via the private Computed.Peek and returns the item at index without subscribing.
// Panics if s is nil or index is out of bounds.
func (s *SortList[T]) PeekAt(index int) T {
	if s == nil {
		panic("collections: SortList.PeekAt called on nil SortList")
	}
	s.ensureInit()
	_ = s.core.sync.Peek()
	return s.core.itemAt("SortList.PeekAt", index)
}

// PeekSlice synchronizes via the private Computed.Peek and returns a defensive copy of the projected items.
func (s *SortList[T]) PeekSlice() []T {
	if s == nil {
		return nil
	}
	s.ensureInit()
	_ = s.core.sync.Peek()
	return s.core.copyOutSlice()
}
