package core

import (
	"errors"
	"reflect"
)

const maxFlowDepth = 32

var (
	errMaxFlowDepthExceeded     = errors.New("core: control flow nesting depth exceeded limit")
	errMultiElementInSingleSlot = errors.New("core: multi-element control flow must be a direct child of a container")
)

// branchSlot wraps a non-empty single-result IfElse branch with a deterministic boolean tag.
type branchSlot struct {
	child      Element // non-nil and non-emptySlot when produced by constructors
	thenBranch bool
}

func (*branchSlot) isElement() {}

func (b *branchSlot) isNilElem() bool { return b == nil }

func wrapBranch(thenBranch bool, el Element) Element {
	if isEmptyElement(el) {
		return emptySlotSingleton
	}
	return &branchSlot{child: el, thenBranch: thenBranch}
}

// When occupies one logical slot and returns el directly without wrapping when cond is true
// and el is non-empty; otherwise it returns emptySlotSingleton with zero allocations.
// Because Go evaluates el eagerly, prefer WhenFunc when constructing el could panic.
func When(cond bool, el Element) Element {
	if !cond || isEmptyElement(el) {
		return emptySlotSingleton
	}
	return el
}

// WhenFunc lazily evaluates build synchronously on the caller stack when cond is true.
// It returns emptySlotSingleton when cond is false, build is nil, or build returns an empty element.
func WhenFunc(cond bool, build func() Element) Element {
	if !cond || build == nil {
		return emptySlotSingleton
	}
	el := build()
	if isEmptyElement(el) {
		return emptySlotSingleton
	}
	return el
}

// IfElse selects thenEl (thenBranch=true) when cond is true or elseEl (thenBranch=false) otherwise.
// Empty selections return emptySlotSingleton with zero allocations.
// Switching between then and else unmounts and resets stateful components inside the branch;
// to preserve element state and change only appearance or attributes, use a single element
// with StyleWhen or conditional properties instead.
func IfElse(cond bool, thenEl, elseEl Element) Element {
	if cond {
		return wrapBranch(true, thenEl)
	}
	return wrapBranch(false, elseEl)
}

// IfElseFunc lazily evaluates only the selected branch synchronously on the caller stack.
// A nil selected closure or empty result returns emptySlotSingleton with zero allocations.
// Switching between then and else unmounts and resets stateful components inside the branch;
// to preserve element state and change only appearance or attributes, use a single element
// with StyleWhen or conditional properties instead.
func IfElseFunc(cond bool, thenFn, elseFn func() Element) Element {
	if cond {
		if thenFn == nil {
			return emptySlotSingleton
		}
		return wrapBranch(true, thenFn())
	}
	if elseFn == nil {
		return emptySlotSingleton
	}
	return wrapBranch(false, elseFn())
}

type fragmentElement struct {
	children []Element
}

func (*fragmentElement) isElement() {}

func (f *fragmentElement) isNilElem() bool { return f == nil }

// Fragment groups children transparently without producing a layout box.
// Logical slots are preserved as passed, including nil and emptySlotSingleton entries.
func Fragment(children ...Element) Element {
	return &fragmentElement{children: children}
}

// singleSlotGuard marks a child placed in a single-element slot so container reconciliation
// routes it through single-root dispatch instead of flattening multi-element control flow.
type singleSlotGuard struct {
	child Element
}

func (*singleSlotGuard) isElement() {}

func (g *singleSlotGuard) isNilElem() bool { return g == nil }

// eachReconcileTarget exposes uniform slice and reactive-list hooks for the reconciler.
type eachReconcileTarget interface {
	Element
	eachLen(rc ReadContext) int
	eachKeyAt(rc ReadContext, index int) string
	eachBuildAt(cx *Cx, index int) Element
	eachVersion(rc ReadContext) (version uint64, isReactive bool)
	eachSplicesSince(sinceVersion uint64) (splices []ListSplice, currentVersion uint64, ok bool)
}

type eachElement[T any] struct {
	items []T
	key   func(T) string
	row   func(cx *Cx, index int, item T) Element
}

func (*eachElement[T]) isElement() {}

func (e *eachElement[T]) isNilElem() bool { return e == nil }

func (e *eachElement[T]) eachLen(ReadContext) int {
	if e == nil {
		return 0
	}
	return len(e.items)
}

func (e *eachElement[T]) eachKeyAt(_ ReadContext, index int) string {
	return e.key(e.items[index])
}

func (e *eachElement[T]) eachBuildAt(cx *Cx, index int) Element {
	return e.row(cx, index, e.items[index])
}

func (e *eachElement[T]) eachVersion(ReadContext) (uint64, bool) {
	return 0, false
}

func (e *eachElement[T]) eachSplicesSince(uint64) ([]ListSplice, uint64, bool) {
	return nil, 0, false
}

// Each renders a keyed sequence from items for reconciliation.
// Keys may contain any UTF-8 characters, including '/'. Panics if key or row is nil.
func Each[T any](items []T, key func(T) string, row func(cx *Cx, index int, item T) Element) Element {
	if key == nil {
		panic("core: Each requires a non-nil key function")
	}
	if row == nil {
		panic("core: Each requires a non-nil row function")
	}
	return &eachElement[T]{
		items: items,
		key:   key,
		row:   row,
	}
}

func isNilListSource[T any](list ListSource[T]) bool {
	switch v := list.(type) {
	case nil:
		return true
	case *List[T]:
		return v == nil
	default:
		// One-time construction guard for unknown external ListSource implementations.
		rv := reflect.ValueOf(list)
		switch rv.Kind() {
		case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
			return rv.IsNil()
		default:
			return false
		}
	}
}

type eachListElement[T any] struct {
	list ListSource[T]
	key  func(T) string
	row  func(cx *Cx, index int, item T) Element
}

func (*eachListElement[T]) isElement() {}

func (e *eachListElement[T]) isNilElem() bool { return e == nil }

func isNilReadContext(rc ReadContext) bool {
	switch ctx := rc.(type) {
	case nil:
		return true
	case *Cx:
		return ctx == nil
	case *VirtualScrollContext:
		return ctx == nil
	case *computedContext:
		return ctx == nil
	case *verifyReadContext:
		return ctx == nil
	case *paintReadCtx:
		return ctx == nil
	case *Painter:
		return ctx == nil || !ctx.live()
	default:
		return false
	}
}

func (e *eachListElement[T]) eachLen(rc ReadContext) int {
	if e == nil || e.list == nil {
		return 0
	}
	if isNilReadContext(rc) {
		return e.list.PeekLen()
	}
	return e.list.Len(rc)
}

func (e *eachListElement[T]) eachKeyAt(rc ReadContext, index int) string {
	if e == nil || e.list == nil {
		panic("core: eachKeyAt called on empty EachList")
	}
	if isNilReadContext(rc) {
		return e.key(e.list.PeekAt(index))
	}
	return e.key(e.list.At(rc, index))
}

func (e *eachListElement[T]) eachBuildAt(cx *Cx, index int) Element {
	if e == nil || e.list == nil {
		panic("core: eachBuildAt called on empty EachList")
	}
	var item T
	if cx == nil {
		item = e.list.PeekAt(index)
	} else {
		item = e.list.At(cx, index)
	}
	return e.row(cx, index, item)
}

func (e *eachListElement[T]) eachVersion(rc ReadContext) (uint64, bool) {
	if e == nil || e.list == nil {
		return 0, false
	}
	if isNilReadContext(rc) {
		return e.list.Version(nil), true
	}
	return e.list.Version(rc), true
}

func (e *eachListElement[T]) eachSplicesSince(sinceVersion uint64) ([]ListSplice, uint64, bool) {
	if e == nil || e.list == nil {
		return nil, 0, false
	}
	return e.list.SplicesSince(sinceVersion)
}

// EachList renders a keyed sequence backed by a reactive ListSource (including *List[T]
// and filtered/sorted collection views). A nil list (including typed-nil implementations)
// is safely treated as an empty list. Keys may contain any UTF-8 characters, including '/'.
// Panics if key or row is nil.
func EachList[T any](list ListSource[T], key func(T) string, row func(cx *Cx, index int, item T) Element) Element {
	if key == nil {
		panic("core: EachList requires a non-nil key function")
	}
	if row == nil {
		panic("core: EachList requires a non-nil row function")
	}
	if isNilListSource(list) {
		list = nil
	}
	return &eachListElement[T]{
		list: list,
		key:  key,
		row:  row,
	}
}

func unwrapFlowStep(el Element) (child Element, ok bool) {
	switch v := el.(type) {
	case *branchSlot:
		if v == nil {
			return nil, false
		}
		return v.child, true
	case transparentWrapper:
		return v.wrappedChild(), true
	default:
		return nil, false
	}
}

type singleSlotInfo struct {
	hasContent bool
	seenGuard  bool
	err        error
}

func inspectSingleSlot(el Element) singleSlotInfo {
	cur := el
	seenGuard := false
	depth := 0
	for {
		if isEmptyElement(cur) {
			return singleSlotInfo{seenGuard: seenGuard}
		}
		if g, isGuard := cur.(*singleSlotGuard); isGuard {
			seenGuard = true
			cur = g.child
			continue
		}
		if next, ok := unwrapFlowStep(cur); ok {
			if depth >= maxFlowDepth {
				return singleSlotInfo{seenGuard: seenGuard, err: errMaxFlowDepthExceeded}
			}
			cur = next
			depth++
			continue
		}
		switch cur.(type) {
		case *fragmentElement, eachReconcileTarget:
			return singleSlotInfo{seenGuard: seenGuard, err: errMultiElementInSingleSlot}
		default:
			return singleSlotInfo{hasContent: true, seenGuard: seenGuard}
		}
	}
}

// unwrapSingleSlot validates a single-element slot by stepping through branchSlot,
// singleSlotGuard, and transparentWrapper layers without stripping the outer shell.
// Multi-element control flow returns errMultiElementInSingleSlot, and nesting past
// maxFlowDepth returns errMaxFlowDepthExceeded.
func unwrapSingleSlot(el Element) (resolved Element, hasContent bool, err error) {
	info := inspectSingleSlot(el)
	if info.err != nil {
		return nil, false, info.err
	}
	if !info.hasContent {
		return nil, false, nil
	}
	return el, true, nil
}

// hasNonEmptyChild reports whether children contains any effective non-empty element,
// recursing through Fragment, branchSlot, singleSlotGuard, and transparent wrappers.
// Passing rc during Build subscribes to reactive EachList lengths without calling Peek.
func hasNonEmptyChild(rc ReadContext, children []Element) (bool, error) {
	return fragmentHasContent(rc, children, 0)
}

func fragmentHasContent(rc ReadContext, children []Element, depth int) (bool, error) {
	for _, child := range children {
		nonEmpty, err := elementHasContent(rc, child, depth)
		if err != nil {
			return false, err
		}
		if nonEmpty {
			return true, nil
		}
	}
	return false, nil
}

func elementHasContent(rc ReadContext, el Element, depth int) (bool, error) {
	cur := el
	for {
		if isEmptyElement(cur) {
			return false, nil
		}
		if g, isGuard := cur.(*singleSlotGuard); isGuard {
			cur = g.child
			continue
		}
		if next, ok := unwrapFlowStep(cur); ok {
			if depth >= maxFlowDepth {
				return false, errMaxFlowDepthExceeded
			}
			cur = next
			depth++
			continue
		}
		switch v := cur.(type) {
		case *fragmentElement:
			if depth >= maxFlowDepth {
				return false, errMaxFlowDepthExceeded
			}
			return fragmentHasContent(rc, v.children, depth+1)
		case eachReconcileTarget:
			return v.eachLen(rc) > 0, nil
		default:
			return true, nil
		}
	}
}

const (
	flowSeedBasis          uint64 = 0x9e3779b97f4a7c15
	flowTagBranch          uint64 = 0x6a09e667f3bcc908 // SHA-512 H0: frac(sqrt(2))
	flowTagFragment        uint64 = 0xbb67ae8584caa73b // SHA-512 H1: frac(sqrt(3))
	flowTagKey             uint64 = 0x3c6ef372fe94f82b // SHA-512 H2: frac(sqrt(5))
	flowTagOverflowTrigger uint64 = 0xa54ff53a5f1d36f1 // SHA-512 H3: frac(sqrt(7))
	flowTagFaultClose      uint64 = 0x510e527fade682d1 // SHA-512 H4: frac(sqrt(11))
	fnvOffset64            uint64 = 14695981039346656037
	fnvPrime64             uint64 = 1099511628211
)

func splitMix64(x uint64) uint64 {
	x += flowSeedBasis
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func mixFlowTagged(flowPath, tag, value uint64) uint64 {
	h := splitMix64(flowPath)
	h = splitMix64(h ^ tag)
	h = splitMix64(h ^ value)
	if h == 0 {
		return flowSeedBasis
	}
	return h
}

func mixFlowBranch(flowPath uint64, thenBranch bool) uint64 {
	var branch uint64
	if thenBranch {
		branch = 1
	}
	return mixFlowTagged(flowPath, flowTagBranch, branch)
}

func mixFlowFragment(flowPath uint64, index int) uint64 {
	return mixFlowTagged(flowPath, flowTagFragment, uint64(index))
}

func mixFlowKey(flowPath uint64, key string) uint64 {
	// Hash raw bytes via FNV-1a (never range over runes, avoiding invalid UTF-8 folding)
	// and mix len(key) without allocating hash/fnv or []byte(key).
	h := fnvOffset64
	for i := range len(key) {
		h ^= uint64(key[i])
		h *= fnvPrime64
	}
	mixed := mixFlowTagged(flowPath, flowTagKey, h)
	return mixFlowTagged(mixed, flowTagKey, uint64(len(key)))
}

var (
	_ nilCheckable        = (*branchSlot)(nil)
	_ nilCheckable        = (*fragmentElement)(nil)
	_ nilCheckable        = (*singleSlotGuard)(nil)
	_ nilCheckable        = (*eachElement[int])(nil)
	_ nilCheckable        = (*eachListElement[int])(nil)
	_ eachReconcileTarget = (*eachElement[int])(nil)
	_ eachReconcileTarget = (*eachListElement[int])(nil)
)
