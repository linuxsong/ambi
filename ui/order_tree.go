package ui

import "math/bits"

const (
	orderTagMax         uint64 = 1 << 62
	orderTagDefaultStep uint64 = 1 << 30
	orderTagMinGap      uint64 = 1 << 16
)

type orderRBNode[E any] struct {
	parent *orderRBNode[E]
	left   *orderRBNode[E]
	right  *orderRBNode[E]
	entry  *E
	size   int32
	red    bool
}

func (n *orderRBNode[E]) inTree() bool {
	return n != nil && n.size > 0
}

func (n *orderRBNode[E]) updateSize() {
	n.size = 1 + orderNodeSize(n.left) + orderNodeSize(n.right)
}

func orderNodeSize[E any](n *orderRBNode[E]) int32 {
	if n == nil {
		return 0
	}
	return n.size
}

func isOrderNodeRed[E any](n *orderRBNode[E]) bool {
	return n != nil && n.red
}

func stepCount(steps *int) {
	if steps != nil {
		*steps++
	}
}

func (n *orderRBNode[E]) min(steps *int) *orderRBNode[E] {
	cur := n
	for cur != nil && cur.left != nil {
		stepCount(steps)
		cur = cur.left
	}
	return cur
}

func (n *orderRBNode[E]) max(steps *int) *orderRBNode[E] {
	cur := n
	for cur != nil && cur.right != nil {
		stepCount(steps)
		cur = cur.right
	}
	return cur
}

func (n *orderRBNode[E]) next(steps *int) *orderRBNode[E] {
	if n == nil {
		return nil
	}
	if n.right != nil {
		stepCount(steps)
		return n.right.min(steps)
	}
	cur := n
	for cur.parent != nil && cur == cur.parent.right {
		stepCount(steps)
		cur = cur.parent
	}
	stepCount(steps)
	return cur.parent
}

func (n *orderRBNode[E]) prev(steps *int) *orderRBNode[E] {
	if n == nil {
		return nil
	}
	if n.left != nil {
		stepCount(steps)
		return n.left.max(steps)
	}
	cur := n
	for cur.parent != nil && cur == cur.parent.left {
		stepCount(steps)
		cur = cur.parent
	}
	stepCount(steps)
	return cur.parent
}

func (n *orderRBNode[E]) rank(steps *int) int {
	if !n.inTree() {
		return -1
	}
	r := int(orderNodeSize(n.left))
	for cur := n; cur.parent != nil; cur = cur.parent {
		stepCount(steps)
		if cur == cur.parent.right {
			r += 1 + int(orderNodeSize(cur.parent.left))
		}
	}
	return r
}

type orderRBTree[E any] struct {
	root      *orderRBNode[E]
	cacheIdx  int
	cacheNode *orderRBNode[E]
}

func (t *orderRBTree[E]) len() int {
	return int(orderNodeSize(t.root))
}

func (t *orderRBTree[E]) invalidateCache() {
	t.cacheNode = nil
}

func (t *orderRBTree[E]) clear() {
	t.root = nil
	t.cacheNode = nil
}

func (t *orderRBTree[E]) first(steps *int) *orderRBNode[E] {
	return t.root.min(steps)
}

func (t *orderRBTree[E]) last(steps *int) *orderRBNode[E] {
	return t.root.max(steps)
}

func (t *orderRBTree[E]) at(index int, steps *int) *orderRBNode[E] {
	if index < 0 || index >= t.len() {
		return nil
	}
	if t.cacheNode != nil && index == t.cacheIdx+1 {
		next := t.cacheNode.next(steps)
		t.cacheIdx = index
		t.cacheNode = next
		return next
	}
	if t.cacheNode != nil && index == t.cacheIdx {
		stepCount(steps)
		return t.cacheNode
	}
	cur := t.root
	rem := index
	for cur != nil {
		stepCount(steps)
		leftLen := int(orderNodeSize(cur.left))
		if rem < leftLen {
			cur = cur.left
		} else if rem == leftLen {
			t.cacheIdx = index
			t.cacheNode = cur
			return cur
		} else {
			rem -= leftLen + 1
			cur = cur.right
		}
	}
	return nil
}

func (t *orderRBTree[E]) rotateLeft(x *orderRBNode[E], steps *int) {
	stepCount(steps)
	y := x.right
	x.right = y.left
	if y.left != nil {
		y.left.parent = x
	}
	y.parent = x.parent
	if x.parent == nil {
		t.root = y
	} else if x == x.parent.left {
		x.parent.left = y
	} else {
		x.parent.right = y
	}
	y.left = x
	x.parent = y
	x.updateSize()
	y.updateSize()
}

func (t *orderRBTree[E]) rotateRight(y *orderRBNode[E], steps *int) {
	stepCount(steps)
	x := y.left
	y.left = x.right
	if x.right != nil {
		x.right.parent = y
	}
	x.parent = y.parent
	if y.parent == nil {
		t.root = x
	} else if y == y.parent.right {
		y.parent.right = x
	} else {
		y.parent.left = x
	}
	x.right = y
	y.parent = x
	y.updateSize()
	x.updateSize()
}

func (t *orderRBTree[E]) attach(parent, node *orderRBNode[E], goLeft bool, steps *int) {
	t.invalidateCache()
	node.parent = parent
	node.left = nil
	node.right = nil
	node.size = 1
	node.red = true
	if parent == nil {
		t.root = node
	} else if goLeft {
		parent.left = node
	} else {
		parent.right = node
	}
	for cur := parent; cur != nil; cur = cur.parent {
		stepCount(steps)
		cur.size++
	}
	t.insertFixup(node, steps)
}

func (t *orderRBTree[E]) insertFixup(z *orderRBNode[E], steps *int) {
	for isOrderNodeRed(z.parent) {
		stepCount(steps)
		p := z.parent
		gp := p.parent
		if p == gp.left {
			y := gp.right
			if isOrderNodeRed(y) {
				p.red = false
				y.red = false
				gp.red = true
				z = gp
			} else {
				if z == p.right {
					z = p
					t.rotateLeft(z, steps)
					p = z.parent
					gp = p.parent
				}
				p.red = false
				gp.red = true
				t.rotateRight(gp, steps)
			}
		} else {
			y := gp.left
			if isOrderNodeRed(y) {
				p.red = false
				y.red = false
				gp.red = true
				z = gp
			} else {
				if z == p.left {
					z = p
					t.rotateRight(z, steps)
					p = z.parent
					gp = p.parent
				}
				p.red = false
				gp.red = true
				t.rotateLeft(gp, steps)
			}
		}
	}
	if t.root != nil {
		t.root.red = false
	}
}

func (t *orderRBTree[E]) insertAtIndex(index int, node *orderRBNode[E], steps *int) {
	n := t.len()
	if index <= 0 {
		if t.root == nil {
			t.attach(nil, node, false, steps)
			return
		}
		minNode := t.root.min(steps)
		t.attach(minNode, node, true, steps)
		return
	}
	if index >= n {
		maxNode := t.root.max(steps)
		t.attach(maxNode, node, false, steps)
		return
	}
	// Insert before the node currently at index: attach as rightmost child of its left subtree,
	// or directly as its left child if it has no left child.
	target := t.at(index, steps)
	if target.left == nil {
		t.attach(target, node, true, steps)
		return
	}
	pred := target.left.max(steps)
	t.attach(pred, node, false, steps)
}

func (t *orderRBTree[E]) insertAfter(prev, node *orderRBNode[E], steps *int) {
	if prev == nil {
		if t.root == nil {
			t.attach(nil, node, false, steps)
			return
		}
		minNode := t.root.min(steps)
		t.attach(minNode, node, true, steps)
		return
	}
	if prev.right == nil {
		t.attach(prev, node, false, steps)
		return
	}
	succ := prev.right.min(steps)
	t.attach(succ, node, true, steps)
}

// insertByCompare finds the insertion position before mutating any tree pointers
// or sizes, so a panicking comparator leaves the tree intact.
func (t *orderRBTree[E]) insertByCompare(node *orderRBNode[E], cmp func(a, b *E) int, steps *int) {
	var parent *orderRBNode[E]
	goLeft := false
	cur := t.root
	for cur != nil {
		stepCount(steps)
		parent = cur
		if cmp(node.entry, cur.entry) < 0 {
			goLeft = true
			cur = cur.left
		} else {
			goLeft = false
			cur = cur.right
		}
	}
	t.attach(parent, node, goLeft, steps)
}

func (t *orderRBTree[E]) transplant(u, v *orderRBNode[E]) {
	if u.parent == nil {
		t.root = v
	} else if u == u.parent.left {
		u.parent.left = v
	} else {
		u.parent.right = v
	}
	if v != nil {
		v.parent = u.parent
	}
}

func (t *orderRBTree[E]) remove(z *orderRBNode[E], steps *int) {
	if !z.inTree() {
		return
	}
	t.invalidateCache()
	y := z
	yOrigRed := y.red
	var x, xParent, sizeStart *orderRBNode[E]

	if z.left == nil {
		x = z.right
		xParent = z.parent
		sizeStart = z.parent
		t.transplant(z, z.right)
	} else if z.right == nil {
		x = z.left
		xParent = z.parent
		sizeStart = z.parent
		t.transplant(z, z.left)
	} else {
		y = z.right.min(steps)
		yOrigRed = y.red
		x = y.right
		if y.parent == z {
			xParent = y
			sizeStart = y
		} else {
			xParent = y.parent
			sizeStart = y.parent
			t.transplant(y, y.right)
			y.right = z.right
			y.right.parent = y
		}
		t.transplant(z, y)
		y.left = z.left
		y.left.parent = y
		y.red = z.red
	}

	z.parent = nil
	z.left = nil
	z.right = nil
	z.size = 0
	z.red = false

	for cur := sizeStart; cur != nil; cur = cur.parent {
		stepCount(steps)
		cur.updateSize()
	}

	if !yOrigRed {
		t.deleteFixup(x, xParent, steps)
	}
}

func (t *orderRBTree[E]) deleteFixup(x, xParent *orderRBNode[E], steps *int) {
	for x != t.root && !isOrderNodeRed(x) {
		stepCount(steps)
		if x == xParent.left {
			w := xParent.right
			if isOrderNodeRed(w) {
				w.red = false
				xParent.red = true
				t.rotateLeft(xParent, steps)
				w = xParent.right
			}
			if !isOrderNodeRed(w.left) && !isOrderNodeRed(w.right) {
				w.red = true
				x = xParent
				xParent = x.parent
			} else {
				if !isOrderNodeRed(w.right) {
					if w.left != nil {
						w.left.red = false
					}
					w.red = true
					t.rotateRight(w, steps)
					w = xParent.right
				}
				w.red = xParent.red
				xParent.red = false
				if w.right != nil {
					w.right.red = false
				}
				t.rotateLeft(xParent, steps)
				x = t.root
				xParent = nil
			}
		} else {
			w := xParent.left
			if isOrderNodeRed(w) {
				w.red = false
				xParent.red = true
				t.rotateRight(xParent, steps)
				w = xParent.left
			}
			if !isOrderNodeRed(w.right) && !isOrderNodeRed(w.left) {
				w.red = true
				x = xParent
				xParent = x.parent
			} else {
				if !isOrderNodeRed(w.left) {
					if w.right != nil {
						w.right.red = false
					}
					w.red = true
					t.rotateLeft(w, steps)
					w = xParent.left
				}
				w.red = xParent.red
				xParent.red = false
				if w.left != nil {
					w.left.red = false
				}
				t.rotateRight(xParent, steps)
				x = t.root
				xParent = nil
			}
		}
	}
	if x != nil {
		x.red = false
	}
}

// swapPositions exchanges the topological positions of distinct nodes a and b in t
// without changing the tree's shape, colors, or subtree sizes.
func (t *orderRBTree[E]) swapPositions(a, b *orderRBNode[E], steps *int) {
	if a == b || !a.inTree() || !b.inTree() {
		return
	}
	t.invalidateCache()
	stepCount(steps)
	if a.parent == b {
		a, b = b, a
	}
	aParent, aLeft, aRight, aRed, aSize := a.parent, a.left, a.right, a.red, a.size
	bParent, bLeft, bRight, bRed, bSize := b.parent, b.left, b.right, b.red, b.size
	aWasLeft := aParent != nil && aParent.left == a
	bWasLeft := bParent != nil && bParent.left == b

	if bParent == a {
		b.parent = aParent
		if aParent == nil {
			t.root = b
		} else if aWasLeft {
			aParent.left = b
		} else {
			aParent.right = b
		}
		if aRight == b {
			b.left = aLeft
			if aLeft != nil {
				aLeft.parent = b
			}
			b.right = a
		} else {
			b.right = aRight
			if aRight != nil {
				aRight.parent = b
			}
			b.left = a
		}
		a.parent = b
		a.left = bLeft
		if bLeft != nil {
			bLeft.parent = a
		}
		a.right = bRight
		if bRight != nil {
			bRight.parent = a
		}
	} else {
		b.parent = aParent
		if aParent == nil {
			t.root = b
		} else if aWasLeft {
			aParent.left = b
		} else {
			aParent.right = b
		}
		a.parent = bParent
		if bParent == nil {
			t.root = a
		} else if bWasLeft {
			bParent.left = a
		} else {
			bParent.right = a
		}
		b.left = aLeft
		if aLeft != nil {
			aLeft.parent = b
		}
		b.right = aRight
		if aRight != nil {
			aRight.parent = b
		}
		a.left = bLeft
		if bLeft != nil {
			bLeft.parent = a
		}
		a.right = bRight
		if bRight != nil {
			bRight.parent = a
		}
	}
	a.red, b.red = bRed, aRed
	a.size, b.size = bSize, aSize
}

func (t *orderRBTree[E]) buildFromSorted(nodes []*orderRBNode[E], steps *int) {
	t.invalidateCache()
	n := len(nodes)
	if n == 0 {
		t.root = nil
		return
	}
	// Mark nodes only on the deepest incomplete level as red so every root-to-nil
	// path has identical black height and no two red nodes are adjacent.
	redDepth := bits.Len(uint(n)) - 1
	if n&(n+1) == 0 {
		redDepth = -1 // full binary tree: all black is balanced and minimal
	}
	var build func(lo, hi, depth int, parent *orderRBNode[E]) *orderRBNode[E]
	build = func(lo, hi, depth int, parent *orderRBNode[E]) *orderRBNode[E] {
		if lo > hi {
			return nil
		}
		stepCount(steps)
		mid := int(uint(lo+hi) >> 1)
		node := nodes[mid]
		node.parent = parent
		node.red = depth == redDepth
		node.left = build(lo, mid-1, depth+1, node)
		node.right = build(mid+1, hi, depth+1, node)
		node.updateSize()
		return node
	}
	t.root = build(0, n-1, 0, nil)
	if t.root != nil {
		t.root.red = false
	}
}

func assignUniformOrderTags[E any](entries []*E, lo, hi uint64, setTag func(*E, uint64)) {
	n := len(entries)
	if n == 0 {
		return
	}
	span := hi - lo
	step := span / uint64(n+1)
	if step == 0 {
		step = 1
	}
	if step > orderTagDefaultStep && span/orderTagDefaultStep > uint64(n+1) {
		// Keep generous uniform headroom when n is small.
		step = span / uint64(n+1)
	}
	for i, e := range entries {
		setTag(e, lo+step*uint64(i+1))
	}
}

func allocOrderTag[E any](
	tree *orderRBTree[E],
	prev, next *orderRBNode[E],
	getTag func(*E) uint64,
	setTag func(*E, uint64),
	steps *int,
) uint64 {
	lo := uint64(0)
	if prev != nil {
		lo = getTag(prev.entry)
	}
	hi := orderTagMax
	if next != nil {
		hi = getTag(next.entry)
	}
	if prev == nil && next != nil && hi > orderTagDefaultStep*2 {
		return hi - orderTagDefaultStep
	}
	if next == nil && prev != nil && orderTagMax-lo > orderTagDefaultStep*2 {
		return lo + orderTagDefaultStep
	}
	if hi-lo >= 2 {
		return lo + (hi-lo)>>1
	}
	return relabelOrderTags(tree, prev, next, getTag, setTag, steps)
}

func relabelOrderTags[E any](
	tree *orderRBTree[E],
	prev, next *orderRBNode[E],
	getTag func(*E) uint64,
	setTag func(*E, uint64),
	steps *int,
) uint64 {
	var leftList []*E
	var rightList []*E
	lCur := prev
	rCur := next
	quota := 4
	for {
		for len(leftList) < quota && lCur != nil {
			leftList = append(leftList, lCur.entry)
			lCur = lCur.prev(steps)
		}
		for len(rightList) < quota && rCur != nil {
			rightList = append(rightList, rCur.entry)
			rCur = rCur.next(steps)
		}
		winLo := uint64(0)
		if lCur != nil {
			winLo = getTag(lCur.entry)
		}
		winHi := orderTagMax
		if rCur != nil {
			winHi = getTag(rCur.entry)
		}
		totalSlots := len(leftList) + 1 + len(rightList)
		gap := (winHi - winLo) / uint64(totalSlots+1)
		if gap >= orderTagMinGap || (lCur == nil && rCur == nil) {
			if gap == 0 {
				panic("ui: order tag space exhausted")
			}
			// Reassign strictly monotonic tags in order: [leftList reversed] + newSlot + [rightList].
			pos := uint64(1)
			for i := len(leftList) - 1; i >= 0; i-- {
				stepCount(steps)
				setTag(leftList[i], winLo+gap*pos)
				pos++
			}
			newTag := winLo + gap*pos
			pos++
			for _, e := range rightList {
				stepCount(steps)
				setTag(e, winLo+gap*pos)
				pos++
			}
			return newTag
		}
		quota *= 2
	}
}
