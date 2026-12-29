package core

import (
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
)

const (
	nodeSlotBits = 24
	nodeSlotMask = (1 << nodeSlotBits) - 1
	nodeGenMask  = (1 << (64 - nodeSlotBits)) - 1
)

// NodeID is a generation-packed arena handle: (generation << 24) | slotIndex.
// Zero denotes an invalid handle.
type NodeID uint64

func packNodeID(gen uint64, slot uint32) NodeID {
	return NodeID(((gen & nodeGenMask) << nodeSlotBits) | uint64(slot&nodeSlotMask))
}

func nodeSlotIndex(id NodeID) uint32 {
	return uint32(id & nodeSlotMask)
}

func nodeGeneration(id NodeID) uint64 {
	return uint64(id >> nodeSlotBits)
}

// Valid reports whether id is a non-zero node handle.
func (id NodeID) Valid() bool {
	return id != 0
}

// Element is a declarative UI node description produced by Build and helper constructors.
type Element interface {
	isElement()
}

// emptySlot is a zero-size non-pointer value type occupying one logical slot without
// producing a RenderNode. Using a value type guarantees isNilElement never treats it as nil.
type emptySlot struct{}

func (emptySlot) isElement() {}

var emptySlotSingleton Element = emptySlot{}

// nilCheckable lets pointer Element types report typed-nil without reflection.
type nilCheckable interface {
	isNilElem() bool
}

// nonNilValueElement lets non-pointer value Element types report non-nil without reflection.
type nonNilValueElement interface {
	isNonNilValueElem()
}

// transparentWrapper lets control-flow and reconciler helpers inspect wrapped children
// without stripping identity or environment metadata.
type transparentWrapper interface {
	wrappedChild() Element
}

func isNilElement(e Element) bool {
	switch v := e.(type) {
	case nil:
		return true
	case emptySlot:
		return false
	case nilCheckable:
		return v.isNilElem()
	case nonNilValueElement:
		return false
	default:
		rv := reflect.ValueOf(e)
		switch rv.Kind() {
		case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
			return rv.IsNil()
		default:
			return false
		}
	}
}

func isEmptyElement(e Element) bool {
	if e == nil {
		return true
	}
	if _, ok := e.(emptySlot); ok {
		return true
	}
	return isNilElement(e)
}

// SingleSlot normalizes a single-element slot for widget and layout builders.
//
//   - Empty slots (nil, typed-nil, emptySlotSingleton, or transparent/branch
//     wrappers evaluating to empty) return (emptySlotSingleton, false) with zero allocations.
//   - Valid single elements return (el, true) unchanged with zero allocations.
//   - Multi-element control flow (Fragment, Each, EachList) or nesting deeper
//     than maxFlowDepth returns a guarded element with ok=true so Phase 1
//     reconciliation deterministically reports errMultiElementInSingleSlot (or
//     errMaxFlowDepthExceeded). If a singleSlotGuard already exists along the
//     wrapper chain (including under WithID), el is returned as-is without
//     stacking redundant guards.
func SingleSlot(el Element) (Element, bool) {
	if isEmptyElement(el) {
		return emptySlotSingleton, false
	}
	info := inspectSingleSlot(el)
	if info.err != nil {
		if info.seenGuard {
			return el, true
		}
		return &singleSlotGuard{child: el}, true
	}
	if !info.hasContent {
		return emptySlotSingleton, false
	}
	return el, true
}

// GlobalKey uniquely identifies a node across reparenting within a single window.
type GlobalKey struct {
	id uint64
}

var nextGlobalKey atomic.Uint64

// NewGlobalKey allocates a process-wide unique non-zero GlobalKey.
func NewGlobalKey() GlobalKey {
	return GlobalKey{id: nextGlobalKey.Add(1)}
}

// Valid reports whether k was created by NewGlobalKey.
func (k GlobalKey) Valid() bool {
	return k.id != 0
}

type identityKind uint8

const (
	identityKey identityKind = iota + 1
	identityGlobalKey
	identityExplicitID
	identityScopeID
)

type identityElement struct {
	kind      identityKind
	text      string
	globalKey GlobalKey
	child     Element
}

func (*identityElement) isElement() {}

func (w *identityElement) isNilElem() bool { return w == nil }

func (w *identityElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

// Keyed attaches an explicit key (allowing any UTF-8 including '/') to child without creating a RenderNode.
func Keyed(key string, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	return &identityElement{kind: identityKey, text: key, child: child}
}

// GlobalKeyed attaches a cross-parent migration key to child without creating a RenderNode.
func GlobalKeyed(key GlobalKey, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	return &identityElement{kind: identityGlobalKey, globalKey: key, child: child}
}

// WithID attaches an external node ID to child without creating a RenderNode or altering descendant paths.
func WithID(id string, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	return &identityElement{kind: identityExplicitID, text: id, child: child}
}

// WithScopeID establishes a semantic path namespace for descendants of child without creating a RenderNode.
func WithScopeID(scope string, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	return &identityElement{kind: identityScopeID, text: scope, child: child}
}

// Ref lazily resolves to the NodeID bound to an element during reconciliation.
type Ref struct {
	boundNode NodeID
	ownerTree *treeStore
}

// NewRef allocates an unbound Ref.
func NewRef() *Ref {
	return &Ref{}
}

// NodeID returns the currently bound NodeID, or 0 if r is nil or unbound.
// NodeID is a non-reactive external projection intended for event handlers,
// effects, and imperative queries; do not branch Build or ErrorBoundary fallback
// structure on it.
func (r *Ref) NodeID() NodeID {
	if r == nil {
		return 0
	}
	return r.boundNode
}

func (r *Ref) bind(id NodeID) {
	if r != nil {
		r.boundNode = id
	}
}

func (r *Ref) bindToTree(t *treeStore, id NodeID) {
	if r != nil {
		r.boundNode = id
		r.ownerTree = t
	}
}

func (r *Ref) unbind() {
	if r != nil {
		r.boundNode = 0
		r.ownerTree = nil
	}
}

var errInvalidPathEscape = errors.New("core: invalid percent-escape in path segment")

// EscapePathSegment encodes '%' as "%25" and '/' as "%2F".
// Strings without '%' or '/' are returned directly with zero allocations.
func EscapePathSegment(s string) string {
	extra := 0
	for i := range len(s) {
		if s[i] == '%' || s[i] == '/' {
			extra += 2
		}
	}
	if extra == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + extra)
	writeEscapedSegment(&b, s)
	return b.String()
}

func writeEscapedSegment(b *strings.Builder, s string) {
	start := 0
	for i := range len(s) {
		var esc string
		switch s[i] {
		case '%':
			esc = "%25"
		case '/':
			esc = "%2F"
		default:
			continue
		}
		if i > start {
			b.WriteString(s[start:i])
		}
		b.WriteString(esc)
		start = i + 1
	}
	if start < len(s) {
		b.WriteString(s[start:])
	}
}

// JoinPath skips empty segments, escapes each remaining segment with EscapePathSegment,
// and joins them with '/'.
func JoinPath(segments ...string) string {
	var single string
	firstNonEmpty := -1
	count := 0
	for i, seg := range segments {
		if seg == "" {
			continue
		}
		if firstNonEmpty < 0 {
			firstNonEmpty = i
			single = seg
		}
		count++
	}
	if count == 0 {
		return ""
	}
	if count == 1 {
		return EscapePathSegment(single)
	}
	var b strings.Builder
	wrote := false
	for _, seg := range segments[firstNonEmpty:] {
		if seg == "" {
			continue
		}
		if wrote {
			b.WriteByte('/')
		}
		writeEscapedSegment(&b, seg)
		wrote = true
	}
	return b.String()
}

func unescapePathSegment(s string) (string, error) {
	if !strings.ContainsRune(s, '%') {
		return s, nil
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+2 >= len(s) {
			return "", errInvalidPathEscape
		}
		switch s[i+1 : i+3] {
		case "25":
			b.WriteByte('%')
		case "2F":
			b.WriteByte('/')
		default:
			return "", errInvalidPathEscape
		}
		i += 3
	}
	return b.String(), nil
}
