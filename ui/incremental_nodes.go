package ui

import (
	"reflect"
	"unsafe"
)

// nodeArena keeps construction data separate from frame-local results. Sharing
// a build page can never retain an old frame's node graph or drawing caches.
// No page is recycled: callers may retain a presented frame indefinitely.
//
// Every view build allocates from its own arena (D105). A rebuild replaces all
// of a view's own nodes at once, so a page never outlives most of its nodes:
// a retained view cannot pin the discarded nodes of a view rebuilt with it.
type nodeArena struct {
	frames nodePages[node]
	builds nodePages[nodeBuild]
}

// nodeHint is an arena's size: the hint for the next build of the same view.
type nodeHint struct{ frames, builds int }

func (a *nodeArena) hint() nodeHint { return nodeHint{a.frames.taken, a.builds.taken} }

// siblingNodeHint predicts capacity only. Each component owns its pages so
// retaining one row cannot keep another row's nodes alive.
type siblingNodeHint struct {
	parent *node
	typ    reflect.Type
	count  nodeHint
	stable bool
}

// buildComponentNodes starts a new arena for the component's own nodes.
// Two matching siblings establish a hint for a repeated row shape. Even
// then, speculate at most one small page per arena when the shape changes.
func (b *builder) buildComponentNodes(parent *node, component, el Element, owner View, in viewBuildInput) *node {
	previous := b.siblingNodes
	typ := reflect.TypeOf(component)
	same := parent == previous.parent && typ == previous.typ
	var hint nodeHint
	if same && previous.stable {
		hint = previous.count
	}
	b.nodes = newNodeArena(hint)
	if hint.frames > 0 {
		// Keep roots close together for passes over retained siblings (D107, D1927).
		b.nodes.frames.left--
		b.nodes.frames.free = make([]node, 1)
	}
	root := b.build(el, parent, owner, in.scope, in.text, in.disabled)
	count := b.nodes.hint()
	const pageBytes = 8 << 10
	small := count.frames <= pageBytes/int(unsafe.Sizeof(node{})) && count.builds <= pageBytes/int(unsafe.Sizeof(nodeBuild{}))
	b.siblingNodes = siblingNodeHint{parent: parent, typ: typ, count: count, stable: small && same && count == previous.count}
	return root
}

// nodePageMax bounds a page; smaller pages only add allocations.
const nodePageMax = 256

// nodePageLen is the length of a full page of elements of the given size:
// as many as fit the whole runtime pages that nodePageMax of them need,
// since Go rounds allocations over 32 KiB up to 8 KiB pages.
func nodePageLen(size uintptr) int {
	const runtimePage, largeObject = 8 << 10, 32 << 10
	if total := nodePageMax * size; total > largeObject {
		return int(total &^ (runtimePage - 1) / size)
	}
	return nodePageMax
}

// nodePages hands out elements of pages. Pages first cover the hinted count
// (the previous build's, usually exact), then double from one element, so a
// build exceeding its hint wastes less than half of the extra pages.
type nodePages[T any] struct {
	free  []T
	left  int // hinted elements not yet allocated
	next  int // size of the next page beyond the hint
	taken int
}

func newNodeArena(h nodeHint) nodeArena {
	return nodeArena{frames: nodePages[node]{left: h.frames}, builds: nodePages[nodeBuild]{left: h.builds}}
}

// newMemoArena sizes a memo's arena (D107) from its node count and gives the
// memo's root a page of its own. A reused memo is shared and placed through
// its root alone, so the roots of memos built one after another (rows) lie
// next to each other rather than a whole subtree apart: with whole-subtree
// pages, passes over 3000 retained rows measured 8% slower.
func newMemoArena(count int) nodeArena {
	a := newNodeArena(nodeHint{max(count-1, 0), count})
	a.frames.free = make([]node, 1)
	return a
}

func (p *nodePages[T]) take() *T {
	if len(p.free) == 0 {
		full := nodePageLen(unsafe.Sizeof(*new(T)))
		n := min(p.left, full)
		if n > 0 {
			p.left -= n
		} else {
			n = max(p.next, 1)
			p.next = min(2*n, full)
		}
		p.free = make([]T, n)
	}
	p.taken++
	t := &p.free[0]
	p.free = p.free[1:]
	return t
}

func (b *builder) newFrameNode() *node {
	n := b.nodes.frames.take()
	n.reborn(b.w.passSeq)
	if frameMetricsEnabled {
		n.metricBind(b.w)
	}
	return n
}

func (b *builder) newNode(value nodeBuild, parent *node) *node {
	if frameMetricsEnabled {
		b.w.metricCount(metricBuilt, 1)
	}
	n := b.newFrameNode()
	n.nodeBuild = b.nodes.builds.take()
	*n.nodeBuild = value
	if parent != nil {
		n.up = b.slotOf(parent)
	}
	return n
}
