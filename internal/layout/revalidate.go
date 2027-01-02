package layout

import "math/bits"

// Not part of Taffy: limits the work after a mutation to the ancestors whose
// results actually depend on it.
//
// A parent depends on a child only through its style, which the parent reads
// directly (SetStyle therefore marks the parent), and through the answers to
// the questions it asked: measurements, baseline summaries and final layouts.
// The child cache and baseline dependencies cover these questions unless
// a child dropped an entry since the parent's cache was last cleared.
// A changed node answers each cached question again. If all
// answers are unchanged, the parent's cached results are still exact and only
// the node's own subtree was laid out again. Otherwise the parent is treated
// as changed in turn.

// revalidate settles the pending nodes under root, deepest first, before a
// layout run that reuses caches.
func (t *Tree) revalidate(root NodeID) {
	maxDepth := -1
	keep := t.pending[:0]
	for _, id := range t.pending {
		if !t.valid(id) || !t.nodes[id].pending {
			continue
		}
		depth, top := 0, id
		for t.nodes[top].hasParent {
			top = t.nodes[top].parent
			depth++
		}
		if top != root {
			// Belongs to another root: preserve it (deduplicated) for its next Compute.
			t.nodes[id].pending = false
			keep = append(keep, id)
			continue
		}
		for len(t.byDepth) <= depth {
			t.byDepth = append(t.byDepth, nil)
		}
		t.byDepth[depth] = append(t.byDepth[depth], id)
		maxDepth = max(maxDepth, depth)
	}
	for _, id := range keep {
		t.nodes[id].pending = true
	}
	t.pending = keep

	for depth := maxDepth; depth >= 0; depth-- {
		// Only depth-1 grows while depth is processed.
		for _, id := range t.byDepth[depth] {
			n := &t.nodes[id]
			if !n.pending {
				continue
			}
			n.pending = false
			if !n.hasParent || t.nodes[n.parent].pending {
				// The parent, if any, is recomputed and asks again anyway.
				t.clearCache(id)
				continue
			}
			parent := n.parent
			if n.cache.nonEmpty && n.cache.finalLayoutEntry.ok && n.evictedGen != t.nodes[parent].cacheGen {
				if t.tryRevalidateCutoff(id, n) {
					continue
				}
			} else {
				t.clearCache(id)
			}
			t.nodes[parent].pending = true
			t.byDepth[depth-1] = append(t.byDepth[depth-1], parent)
		}
		t.byDepth[depth] = t.byDepth[depth][:0]
	}
}

func (t *Tree) tryRevalidateCutoff(id NodeID, n *node) bool {
	hasObserved := t.hasObservedInSubtree(id)
	var savedCtx feedForwardCtx
	if hasObserved {
		var ok bool
		savedCtx, ok = t.observedFeedForward[id]
		if !ok || !savedCtx.valid {
			t.clearCache(id)
			return false
		}
	}
	old := n.cache
	t.clearCache(id)
	if hasObserved {
		prev := t.curFeedForward
		t.curFeedForward = savedCtx
		defer func() { t.curFeedForward = prev }()
	}
	return t.answersUnchanged(id, &old)
}

// answersUnchanged asks id the questions recorded in its old cache and reports
// whether every answer, as read by the parent, is the same. Measurements come
// first: a differing one stops before the final layout is redone.
func (t *Tree) answersUnchanged(id NodeID, old *cache) bool {
	for m := old.validEntries; m != 0; m &= m - 1 {
		e := &old.measureEntries[bits.TrailingZeros16(m)]
		got := t.computeChildLayout(id, e.input.unpack()).size
		switch e.input.axis {
		case requestedAxisHorizontal:
			if !f64BitEq(got.Width, e.content.Width) {
				return false
			}
		case requestedAxisVertical:
			if !f64BitEq(got.Height, e.content.Height) {
				return false
			}
		default:
			if !size64BitEq(got, e.content) {
				return false
			}
		}
	}
	if t.baselines != nil && !t.baselinesUnchanged(id) {
		return false
	}
	if e := &old.finalLayoutEntry; e.ok {
		got := t.computeChildLayout(id, e.input.unpack())
		if !size64BitEq(got.size, e.size) || !optBitEq(got.firstBaseline, e.firstBaseline) {
			return false
		}
		if !rect64BitEq(got.scrollableOverflowRect, e.scrollableOverflowRect) {
			// The parent folds the rect into its own overflow using the
			// final size it clamped and stored in unrounded.size (which may
			// differ from layoutOutput.size when clamping after aspect-ratio),
			// and copies the rect into the node's layout, which is patched here.
			n := &t.nodes[id]
			l := n.unrounded
			overflow := n.style.Overflow
			parent := &t.nodes[n.parent]
			parentIsScroll := parent.style.Overflow.X.isScrollContainer() || parent.style.Overflow.Y.isScrollContainer()
			reverseInline := n.style.Direction != parent.style.Direction
			zeroFrame := boxFrame{}
			if !rect64BitEq(
				computeScrollableOverflowContribution(line[float64]{end: l.size.Width}, line[float64]{end: l.size.Height}, l.size, got.scrollableOverflowRect, overflow, parentIsScroll, DirectionLTR, reverseInline, &zeroFrame),
				computeScrollableOverflowContribution(line[float64]{end: l.size.Width}, line[float64]{end: l.size.Height}, l.size, e.scrollableOverflowRect, overflow, parentIsScroll, DirectionLTR, reverseInline, &zeroFrame),
			) {
				return false
			}
			l.scrollableOverflowRect = got.scrollableOverflowRect
			t.setUnroundedLayout(id, &l, t.physEnd(id))
		}
	}
	return true
}
