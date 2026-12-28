package core

import (
	"fmt"
	"slices"
)

const defaultListSpliceRingCap = 256

// ListSpliceKind distinguishes structural splice edits from single-index replacements.
type ListSpliceKind uint8

const (
	// ListSpliceEdit represents a Splice(index, deleteCount, insert...) mutation.
	ListSpliceEdit ListSpliceKind = iota
	// ListSpliceSet represents a single-item Set(index, item) mutation.
	ListSpliceSet
)

// ListSplice describes one incremental mutation recorded in a ListSource ring log.
type ListSplice struct {
	Kind        ListSpliceKind
	Index       int
	DeleteCount int
	InsertCount int
}

// ListSource is the read-only reactive list contract implemented by *List[T]
// and downstream collection views such as FilterList and SortList.
type ListSource[T any] interface {
	Len(rc ReadContext) int
	At(rc ReadContext, index int) T
	Version(rc ReadContext) uint64
	// SplicesSince performs a read-only query of the splice ring produced by the most
	// recent mutable commit; callers must call Version(rc) (or Len(rc)/PeekLen())
	// first to ensure the source is synchronized before calling SplicesSince.
	// During VerifyReadOnly, if a shadow version causes currentVersion != curVer,
	// callers naturally fall back to a full read-only read.
	SplicesSince(sinceVersion uint64) (splices []ListSplice, currentVersion uint64, ok bool)
	PeekLen() int
	PeekAt(index int) T
	PeekSlice() []T
}

type listHeader struct {
	ownerApp   *App
	lenDep     listDepNode
	contentDep listDepNode
}

func (h *listHeader) initDeps() {
	if h.lenDep.host == nil {
		h.lenDep.host = h
		h.contentDep.host = h
	}
}

func (h *listHeader) bindApp(app *App, op string) {
	h.initDeps()
	bindOwnerApp(&h.ownerApp, app, op)
	h.lenDep.src.ownerApp = h.ownerApp
	h.contentDep.src.ownerApp = h.ownerApp
}

type listDepNode struct {
	src  sourceCore
	host *listHeader
}

func (d *listDepNode) depOwner() *App {
	if d.host != nil {
		return d.host.ownerApp
	}
	return d.src.ownerApp
}

func (d *listDepNode) depValidateOwner(app *App, op string, _ map[depNode]struct{}) {
	checkOwnerMatch(d.depOwner(), app, op)
}

func (d *listDepNode) depCollectApp(found **App, op string, _ *map[depNode]struct{}) {
	owner := d.depOwner()
	if owner == nil {
		return
	}
	if *found != nil && *found != owner {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
	*found = owner
}

func (d *listDepNode) depBind(app *App, op string) {
	if d.host != nil {
		d.host.bindApp(app, op)
		return
	}
	d.src.depBind(app, op)
}

func (d *listDepNode) depAssignOwner(app *App, _ map[depNode]struct{}) {
	if d.host != nil {
		if d.host.ownerApp == nil {
			d.host.ownerApp = app
			d.host.lenDep.src.ownerApp = app
			d.host.contentDep.src.ownerApp = app
		}
		return
	}
	if d.src.ownerApp == nil {
		d.src.ownerApp = app
	}
}

func (d *listDepNode) depVersion() uint64 { return d.src.version }

func (d *listDepNode) depIsStale() bool { return false }

func (d *listDepNode) depPull(*notifyPass, string, *App, *computedContext) {}

func (d *listDepNode) depHasDrift(*map[depNode]struct{}, bool) bool { return false }

func (d *listDepNode) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc != nil {
		owner := d.depOwner()
		checkOwnerMatch(owner, requireVerifyReadApp(vrc), "List")
		vrc.observeUnboundApp(owner, "List")
	}
	return d.src.version
}

func (d *listDepNode) depSubscribe(sub subscriber) { d.src.subs.add(sub) }

func (d *listDepNode) depUnsubscribe(sub subscriber) { d.src.subs.remove(sub) }

// List is a splice-tracked reactive sequence with independent length and content tracking.
type List[T any] struct {
	listHeader
	items        []T
	ring         []ListSplice
	ringLen      int
	ringStartVer uint64
}

var _ ListSource[int] = (*List[int])(nil)

// NewList creates an unbound List initialized with a copy of items.
func NewList[T any](items ...T) *List[T] {
	l := &List[T]{
		items: slices.Clone(items),
	}
	l.initDeps()
	return l
}

func (l *List[T]) checkIndex(op string, index int) {
	if index < 0 || index >= len(l.items) {
		panic(fmt.Sprintf("core: %s index %d out of bounds [0, %d)", op, index, len(l.items)))
	}
}

func (l *List[T]) readSourceRef(rc ReadContext, dep *listDepNode, op string) {
	l.initDeps()
	readSourceDep(rc, dep, op)
}

// Len returns the number of items and subscribes rc only to length changes.
func (l *List[T]) Len(rc ReadContext) int {
	if l == nil {
		return 0
	}
	l.readSourceRef(rc, &l.lenDep, "List.Len")
	return len(l.items)
}

// At returns the item at index and subscribes rc to whole-list content updates.
func (l *List[T]) At(rc ReadContext, index int) T {
	if l == nil {
		panic("core: List.At called on nil List")
	}
	l.readSourceRef(rc, &l.contentDep, "List.At")
	l.checkIndex("List.At", index)
	return l.items[index]
}

// Version returns the list content version and subscribes rc to whole-list content updates.
func (l *List[T]) Version(rc ReadContext) uint64 {
	if l == nil {
		return 0
	}
	l.readSourceRef(rc, &l.contentDep, "List.Version")
	return l.contentDep.src.version
}

// SplicesSince returns recorded splices after sinceVersion without mutating state.
// Returns (nil, currentVersion, true) when up to date, and (nil, currentVersion, false)
// when sinceVersion is ahead of currentVersion, lags past the ring capacity, or crosses a Replace.
func (l *List[T]) SplicesSince(sinceVersion uint64) (splices []ListSplice, currentVersion uint64, ok bool) {
	if l == nil {
		return nil, 0, true
	}
	if l.ownerApp != nil {
		l.ownerApp.checkUIThread("List.SplicesSince")
		checkNotDisposing(l.ownerApp, "List.SplicesSince")
	}
	cur := l.contentDep.src.version
	if sinceVersion == cur {
		return nil, cur, true
	}
	if sinceVersion > cur || sinceVersion < l.ringStartVer {
		return nil, cur, false
	}
	count := int(cur - sinceVersion)
	out := make([]ListSplice, count)
	for i := range count {
		v := sinceVersion + uint64(i) + 1
		out[i] = l.ring[(v-1)%defaultListSpliceRingCap]
	}
	return out, cur, true
}

func (l *List[T]) peekLenInternal() int {
	if l == nil {
		return 0
	}
	return len(l.items)
}

// PeekLen returns the current length without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (l *List[T]) PeekLen() int {
	if l == nil {
		return 0
	}
	checkPeekAllowed(l.ownerApp, "List.PeekLen")
	return len(l.items)
}

// PeekAt returns the item at index without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (l *List[T]) PeekAt(index int) T {
	if l == nil {
		panic("core: List.PeekAt called on nil List")
	}
	checkPeekAllowed(l.ownerApp, "List.PeekAt")
	l.checkIndex("List.PeekAt", index)
	return l.items[index]
}

// PeekSlice returns a defensive shallow copy of the items without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (l *List[T]) PeekSlice() []T {
	if l == nil {
		return nil
	}
	checkPeekAllowed(l.ownerApp, "List.PeekSlice")
	return slices.Clone(l.items)
}

// PeekRange iterates over items in order without allocating, stopping early when fn returns false.
// Forbidden during Build and Computed phases when bound to an App.
func (l *List[T]) PeekRange(fn func(index int, item T) bool) {
	if l == nil || fn == nil {
		return
	}
	checkPeekAllowed(l.ownerApp, "List.PeekRange")
	for i, item := range l.items {
		if !fn(i, item) {
			return
		}
	}
}

func (l *List[T]) recordSplice(s ListSplice) {
	if l.ring == nil {
		l.ring = make([]ListSplice, defaultListSpliceRingCap)
	}
	l.contentDep.src.version++
	v := l.contentDep.src.version
	l.ring[(v-1)%defaultListSpliceRingCap] = s
	if l.ringLen < defaultListSpliceRingCap {
		l.ringLen++
	} else {
		l.ringStartVer++
	}
}

func (l *List[T]) notifySources(lenChanged bool) {
	if lenChanged {
		l.lenDep.src.version++
	}
	if l.contentDep.src.subs.len() == 0 && (!lenChanged || l.lenDep.src.subs.len() == 0) {
		return
	}
	pass := newNotifyPass(l.ownerApp)
	completed := false
	defer func() {
		if pass.hasPending() {
			pass.finishOnExit(completed)
		}
	}()
	if l.contentDep.src.subs.len() > 0 {
		l.contentDep.src.subs.notify(&pass, true)
	}
	if lenChanged && l.lenDep.src.subs.len() > 0 {
		l.lenDep.src.subs.notify(&pass, true)
	}
	completed = true
}

// Set replaces the element at index and notifies content subscribers without waking length-only subscribers.
func (l *List[T]) Set(index int, item T) {
	if l == nil {
		panic("core: List.Set called on nil List")
	}
	checkWriteAllowed(l.ownerApp, "List.Set")
	l.checkIndex("List.Set", index)
	l.items[index] = item
	l.recordSplice(ListSplice{
		Kind:        ListSpliceSet,
		Index:       index,
		DeleteCount: 1,
		InsertCount: 1,
	})
	l.notifySources(false)
}

// Replace overwrites all list items with a copy of items and resets the splice ring baseline
// so lagging consumers fall back to a full diff.
func (l *List[T]) Replace(items []T) {
	if l == nil {
		panic("core: List.Replace called on nil List")
	}
	checkWriteAllowed(l.ownerApp, "List.Replace")
	oldLen := len(l.items)
	l.items = slices.Clone(items)
	l.contentDep.src.version++
	l.ringLen = 0
	l.ringStartVer = l.contentDep.src.version
	l.notifySources(len(l.items) != oldLen)
}

// Splice removes deleteCount items starting at index and inserts insert in their place.
func (l *List[T]) Splice(index, deleteCount int, insert ...T) {
	if l == nil {
		panic("core: List.Splice called on nil List")
	}
	checkWriteAllowed(l.ownerApp, "List.Splice")
	if index < 0 || deleteCount < 0 || index > len(l.items) || deleteCount > len(l.items)-index {
		panic(fmt.Sprintf("core: List.Splice range [%d, %d+%d) out of bounds for length %d", index, index, deleteCount, len(l.items)))
	}
	if deleteCount == 0 && len(insert) == 0 {
		return
	}
	oldLen := len(l.items)
	newLen := oldLen - deleteCount + len(insert)
	l.items = slices.Replace(l.items, index, index+deleteCount, insert...)
	if newLen < cap(l.items) {
		clear(l.items[newLen:cap(l.items)])
	}
	l.recordSplice(ListSplice{
		Kind:        ListSpliceEdit,
		Index:       index,
		DeleteCount: deleteCount,
		InsertCount: len(insert),
	})
	l.notifySources(len(l.items) != oldLen)
}
