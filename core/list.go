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
	// recent synchronization; callers must call Version(rc) (or Len(rc)/PeekLen())
	// first to ensure the source is synchronized before calling SplicesSince.
	SplicesSince(sinceVersion uint64) (splices []ListSplice, currentVersion uint64, ok bool)
	PeekLen() int
	PeekAt(index int) T
	PeekSlice() []T
}

type listDepNode struct {
	src   sourceCore
	owner func() *App
	bind  func(app *App, op string)
	val   func(app *App, op string, seen map[depNode]struct{})
	set   func(app *App, seen map[depNode]struct{})
}

func (d *listDepNode) depOwner() *App {
	if d.owner != nil {
		return d.owner()
	}
	return d.src.ownerApp
}

func (d *listDepNode) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	if d.val != nil {
		d.val(app, op, seen)
		return
	}
	d.src.depValidateOwner(app, op, seen)
}

func (d *listDepNode) depBind(app *App, op string) {
	if d.bind != nil {
		d.bind(app, op)
		return
	}
	d.src.depBind(app, op)
}

func (d *listDepNode) depAssignOwner(app *App, seen map[depNode]struct{}) {
	if d.set != nil {
		d.set(app, seen)
		return
	}
	d.src.depAssignOwner(app, seen)
}

func (d *listDepNode) depVersion() uint64 { return d.src.version }

func (d *listDepNode) depIsStale() bool { return false }

func (d *listDepNode) depPull() {}

func (d *listDepNode) depPeekVersionReadOnly(*verifyReadContext) uint64 { return d.src.version }

func (d *listDepNode) depSubscribe(sub subscriber) { d.src.subs.add(sub) }

func (d *listDepNode) depUnsubscribe(sub subscriber) { d.src.subs.remove(sub) }

// List is a splice-tracked reactive sequence with independent length and content tracking.
type List[T any] struct {
	ownerApp     *App
	items        []T
	lenDep       listDepNode
	contentDep   listDepNode
	ring         [defaultListSpliceRingCap]ListSplice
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

func (l *List[T]) initDeps() {
	if l.lenDep.owner != nil {
		return
	}
	ownerFn := func() *App { return l.ownerApp }
	bindFn := func(app *App, op string) { l.bindApp(app, op) }
	valFn := func(app *App, op string, _ map[depNode]struct{}) { checkOwnerMatch(l.ownerApp, app, op) }
	setFn := func(app *App, _ map[depNode]struct{}) {
		if l.ownerApp == nil {
			l.ownerApp = app
			l.lenDep.src.ownerApp = app
			l.contentDep.src.ownerApp = app
		}
	}
	l.lenDep.owner = ownerFn
	l.lenDep.bind = bindFn
	l.lenDep.val = valFn
	l.lenDep.set = setFn
	l.contentDep.owner = ownerFn
	l.contentDep.bind = bindFn
	l.contentDep.val = valFn
	l.contentDep.set = setFn
}

func (l *List[T]) bindApp(app *App, op string) {
	l.initDeps()
	bindOwnerApp(&l.ownerApp, app, op)
	l.lenDep.src.ownerApp = l.ownerApp
	l.contentDep.src.ownerApp = l.ownerApp
}

func (l *List[T]) checkIndex(op string, index int) {
	if index < 0 || index >= len(l.items) {
		panic(fmt.Sprintf("core: %s index %d out of bounds [0, %d)", op, index, len(l.items)))
	}
}

func (l *List[T]) readSourceRef(rc ReadContext, dep *listDepNode, op string) {
	l.initDeps()
	app, vrc, track, isNil := inspectReadContext(rc)
	if isNil {
		checkPeekAllowed(l.ownerApp, op)
		return
	}
	if vrc != nil {
		checkOwnerMatch(l.ownerApp, app, op)
		return
	}
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if l.ownerApp != nil {
			cc.captureApp(l.ownerApp, op)
		}
		if !cc.readOnly {
			cc.recordRead(dep)
		}
		return
	}
	if track && app != nil {
		l.bindApp(app, op)
	} else {
		checkOwnerMatch(l.ownerApp, app, op)
	}
	if track {
		rc.recordRead(dep)
	}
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
	var pass notifyPass
	pass.app = l.ownerApp
	if l.contentDep.src.subs.len() > 0 {
		l.contentDep.src.subs.notify(&pass, true)
	}
	if lenChanged && l.lenDep.src.subs.len() > 0 {
		l.lenDep.src.subs.notify(&pass, true)
	}
	pass.flush()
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
