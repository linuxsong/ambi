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

// branchSlot wraps a non-empty single-result branch with a deterministic lossless tag.
type branchSlot struct {
	branch int     // 1/0 for IfElse; 1..N for Switch Case index; -1 for Switch Default
	child  Element // non-nil and non-emptySlot when produced by constructors
}

func (*branchSlot) isElement() {}

func (b *branchSlot) isNilElem() bool { return b == nil }

func wrapBranch(branch int, el Element) Element {
	if isEmptyElement(el) {
		return emptySlotSingleton
	}
	return &branchSlot{branch: branch, child: el}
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

// IfElse selects thenEl (branch tag 1) when cond is true or elseEl (branch tag 0) otherwise.
// Empty selections return emptySlotSingleton with zero allocations.
func IfElse(cond bool, thenEl, elseEl Element) Element {
	if cond {
		return wrapBranch(1, thenEl)
	}
	return wrapBranch(0, elseEl)
}

// IfElseFunc lazily evaluates only the selected branch synchronously on the caller stack.
// A nil selected closure or empty result returns emptySlotSingleton with zero allocations.
func IfElseFunc(cond bool, thenFn, elseFn func() Element) Element {
	if cond {
		if thenFn == nil {
			return emptySlotSingleton
		}
		return wrapBranch(1, thenFn())
	}
	if elseFn == nil {
		return emptySlotSingleton
	}
	return wrapBranch(0, elseFn())
}

// SwitchCase describes a single branch inside Switch.
type SwitchCase[T comparable] struct {
	match     T
	isDefault bool
	build     func() Element
}

// Case declares a Switch branch matching value == match.
func Case[T comparable](match T, build func() Element) SwitchCase[T] {
	return SwitchCase[T]{
		match: match,
		build: build,
	}
}

// Default declares the fallback Switch branch used when no Case matches.
func Default[T comparable](build func() Element) SwitchCase[T] {
	return SwitchCase[T]{
		isDefault: true,
		build:     build,
	}
}

// Switch scans cases in order and synchronously invokes the first matching Case (tagged with
// its 1-based index), or the first Default (tagged with -1) if no Case matches.
// Unmatched switches, nil closures, and empty results return emptySlotSingleton.
// Dynamic uncomparable values for interface T panic and NaN fails equality per Go's == rules.
func Switch[T comparable](value T, cases ...SwitchCase[T]) Element {
	defaultIdx := -1
	for i := range cases {
		if cases[i].isDefault {
			if defaultIdx < 0 {
				defaultIdx = i
			}
			continue
		}
		if cases[i].match == value {
			build := cases[i].build
			if build == nil {
				return emptySlotSingleton
			}
			return wrapBranch(i+1, build())
		}
	}
	if defaultIdx >= 0 {
		build := cases[defaultIdx].build
		if build == nil {
			return emptySlotSingleton
		}
		return wrapBranch(-1, build())
	}
	return emptySlotSingleton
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
	row   func(cx *Cx, item T) Element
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
	return e.row(cx, e.items[index])
}

func (e *eachElement[T]) eachVersion(ReadContext) (uint64, bool) {
	return 0, false
}

func (e *eachElement[T]) eachSplicesSince(uint64) ([]ListSplice, uint64, bool) {
	return nil, 0, false
}

// Each renders a keyed sequence from items for reconciliation.
// Keys may contain any UTF-8 characters, including '/'. Panics if key or row is nil.
func Each[T any](items []T, key func(T) string, row func(cx *Cx, item T) Element) Element {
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
	row  func(cx *Cx, item T) Element
}

func (*eachListElement[T]) isElement() {}

func (e *eachListElement[T]) isNilElem() bool { return e == nil }

func isNilReadContext(rc ReadContext) bool {
	switch ctx := rc.(type) {
	case nil:
		return true
	case *Cx:
		return ctx == nil
	case *computedContext:
		return ctx == nil
	case *verifyReadContext:
		return ctx == nil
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
	return e.row(cx, item)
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
		return nil, 0, true
	}
	return e.list.SplicesSince(sinceVersion)
}

// EachList renders a keyed sequence backed by a reactive ListSource (including *List[T]
// and filtered/sorted collection views). A nil list (including typed-nil implementations)
// is safely treated as an empty list. Keys may contain any UTF-8 characters, including '/'.
// Panics if key or row is nil.
func EachList[T any](list ListSource[T], key func(T) string, row func(cx *Cx, item T) Element) Element {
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
		return v.child, true
	case *singleSlotGuard:
		return v.child, true
	case transparentWrapper:
		return v.wrappedChild(), true
	default:
		return nil, false
	}
}

// unwrapSingleSlot validates a single-element slot by stepping through branchSlot,
// singleSlotGuard, and transparentWrapper layers without stripping the outer shell.
// Multi-element control flow returns errMultiElementInSingleSlot, and nesting past
// maxFlowDepth returns errMaxFlowDepthExceeded.
func unwrapSingleSlot(el Element) (resolved Element, hasContent bool, err error) {
	cur := el
	for depth := 0; ; depth++ {
		if isEmptyElement(cur) {
			return nil, false, nil
		}
		if next, ok := unwrapFlowStep(cur); ok {
			if depth >= maxFlowDepth {
				return nil, false, errMaxFlowDepthExceeded
			}
			cur = next
			continue
		}
		switch cur.(type) {
		case *fragmentElement, eachReconcileTarget:
			return nil, false, errMultiElementInSingleSlot
		default:
			return el, true, nil
		}
	}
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
	flowSeedBasis uint64 = 0x9e3779b97f4a7c15
	flowTagBranch uint64 = 0xbf58476d1ce4e5b9
	flowTagFrag   uint64 = 0x94d049bb133111eb
)

func splitMix64(x uint64) uint64 {
	x += flowSeedBasis
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func mixFlowTagged(flowPath, tag uint64, value int) uint64 {
	h := splitMix64(flowPath ^ tag)
	h = splitMix64(h ^ uint64(value))
	if h == 0 {
		return flowSeedBasis
	}
	return h
}

func mixFlowBranch(flowPath uint64, branch int) uint64 {
	return mixFlowTagged(flowPath, flowTagBranch, branch)
}

func mixFlowFragment(flowPath uint64, index int) uint64 {
	return mixFlowTagged(flowPath, flowTagFrag, index)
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
