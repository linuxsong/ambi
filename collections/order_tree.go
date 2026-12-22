package collections

import (
	"math/bits"
	"slices"
)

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

func (n *orderRBNode[E]) min() *orderRBNode[E] {
	cur := n
	for cur != nil && cur.left != nil {
		cur = cur.left
	}
	return cur
}

func (n *orderRBNode[E]) max() *orderRBNode[E] {
	cur := n
	for cur != nil && cur.right != nil {
		cur = cur.right
	}
	return cur
}

func (n *orderRBNode[E]) next() *orderRBNode[E] {
	if n == nil {
		return nil
	}
	if n.right != nil {
		return n.right.min()
	}
	cur := n
	for cur.parent != nil && cur == cur.parent.right {
		cur = cur.parent
	}
	return cur.parent
}

func (n *orderRBNode[E]) prev() *orderRBNode[E] {
	if n == nil {
		return nil
	}
	if n.left != nil {
		return n.left.max()
	}
	cur := n
	for cur.parent != nil && cur == cur.parent.left {
		cur = cur.parent
	}
	return cur.parent
}

func (n *orderRBNode[E]) rank() int {
	if !n.inTree() {
		return -1
	}
	r := int(orderNodeSize(n.left))
	for cur := n; cur.parent != nil; cur = cur.parent {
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

func (t *orderRBTree[E]) first() *orderRBNode[E] {
	return t.root.min()
}

func (t *orderRBTree[E]) at(index int) *orderRBNode[E] {
	if index < 0 || index >= t.len() {
		return nil
	}
	if t.cacheNode != nil && index == t.cacheIdx+1 {
		next := t.cacheNode.next()
		t.cacheIdx = index
		t.cacheNode = next
		return next
	}
	if t.cacheNode != nil && index == t.cacheIdx {
		return t.cacheNode
	}
	cur := t.root
	rem := index
	for cur != nil {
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

func (t *orderRBTree[E]) rotateLeft(x *orderRBNode[E]) {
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

func (t *orderRBTree[E]) rotateRight(y *orderRBNode[E]) {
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

func (t *orderRBTree[E]) attach(parent, node *orderRBNode[E], goLeft bool) {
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
		cur.size++
	}
	t.insertFixup(node)
}

func (t *orderRBTree[E]) insertFixup(z *orderRBNode[E]) {
	for isOrderNodeRed(z.parent) {
		p := z.parent
		gp := p.parent
		if p == gp.left {
			z = t.insertFixupLeft(z, p, gp)
		} else {
			z = t.insertFixupRight(z, p, gp)
		}
	}
	if t.root != nil {
		t.root.red = false
	}
}

func (t *orderRBTree[E]) insertFixupLeft(z, p, gp *orderRBNode[E]) *orderRBNode[E] {
	if y := gp.right; isOrderNodeRed(y) {
		p.red = false
		y.red = false
		gp.red = true
		return gp
	}
	if z == p.right {
		z = p
		t.rotateLeft(z)
		p = z.parent
		gp = p.parent
	}
	p.red = false
	gp.red = true
	t.rotateRight(gp)
	return z
}

func (t *orderRBTree[E]) insertFixupRight(z, p, gp *orderRBNode[E]) *orderRBNode[E] {
	if y := gp.left; isOrderNodeRed(y) {
		p.red = false
		y.red = false
		gp.red = true
		return gp
	}
	if z == p.left {
		z = p
		t.rotateRight(z)
		p = z.parent
		gp = p.parent
	}
	p.red = false
	gp.red = true
	t.rotateLeft(gp)
	return z
}

func (t *orderRBTree[E]) insertAfter(prev, node *orderRBNode[E]) {
	if prev == nil {
		if t.root == nil {
			t.attach(nil, node, false)
			return
		}
		t.attach(t.root.min(), node, true)
		return
	}
	if prev.right == nil {
		t.attach(prev, node, false)
		return
	}
	t.attach(prev.right.min(), node, true)
}

// insertByCompare finds the insertion position before mutating any tree pointers
// or sizes, so a panicking comparator leaves the tree intact.
func (t *orderRBTree[E]) insertByCompare(node *orderRBNode[E], cmp func(a, b *E) int) {
	var parent *orderRBNode[E]
	goLeft := false
	cur := t.root
	for cur != nil {
		parent = cur
		if cmp(node.entry, cur.entry) < 0 {
			goLeft = true
			cur = cur.left
		} else {
			goLeft = false
			cur = cur.right
		}
	}
	t.attach(parent, node, goLeft)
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

func (t *orderRBTree[E]) remove(z *orderRBNode[E]) {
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
		y = z.right.min()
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
		cur.updateSize()
	}

	if !yOrigRed {
		t.deleteFixup(x, xParent)
	}
}

func (t *orderRBTree[E]) deleteFixup(x, xParent *orderRBNode[E]) {
	for x != t.root && !isOrderNodeRed(x) {
		if x == xParent.left {
			x, xParent = t.deleteFixupLeft(xParent)
		} else {
			x, xParent = t.deleteFixupRight(xParent)
		}
	}
	if x != nil {
		x.red = false
	}
}

func (t *orderRBTree[E]) deleteFixupLeft(xParent *orderRBNode[E]) (*orderRBNode[E], *orderRBNode[E]) {
	w := xParent.right
	if isOrderNodeRed(w) {
		w.red = false
		xParent.red = true
		t.rotateLeft(xParent)
		w = xParent.right
	}
	if !isOrderNodeRed(w.left) && !isOrderNodeRed(w.right) {
		w.red = true
		return xParent, xParent.parent
	}
	if !isOrderNodeRed(w.right) {
		if w.left != nil {
			w.left.red = false
		}
		w.red = true
		t.rotateRight(w)
		w = xParent.right
	}
	w.red = xParent.red
	xParent.red = false
	if w.right != nil {
		w.right.red = false
	}
	t.rotateLeft(xParent)
	return t.root, nil
}

func (t *orderRBTree[E]) deleteFixupRight(xParent *orderRBNode[E]) (*orderRBNode[E], *orderRBNode[E]) {
	w := xParent.left
	if isOrderNodeRed(w) {
		w.red = false
		xParent.red = true
		t.rotateRight(xParent)
		w = xParent.left
	}
	if !isOrderNodeRed(w.right) && !isOrderNodeRed(w.left) {
		w.red = true
		return xParent, xParent.parent
	}
	if !isOrderNodeRed(w.left) {
		if w.right != nil {
			w.right.red = false
		}
		w.red = true
		t.rotateLeft(w)
		w = xParent.left
	}
	w.red = xParent.red
	xParent.red = false
	if w.left != nil {
		w.left.red = false
	}
	t.rotateRight(xParent)
	return t.root, nil
}

func (t *orderRBTree[E]) buildFromSorted(nodes []*orderRBNode[E]) {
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
		redDepth = -1
	}
	var build func(lo, hi, depth int, parent *orderRBNode[E]) *orderRBNode[E]
	build = func(lo, hi, depth int, parent *orderRBNode[E]) *orderRBNode[E] {
		if lo > hi {
			return nil
		}
		mid := lo + (hi-lo)>>1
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
	step := (hi - lo) / uint64(n+1)
	if step == 0 {
		step = 1
	}
	for i, e := range entries {
		setTag(e, lo+step*uint64(i+1))
	}
}

func allocOrderTag[E any](
	prev, next *orderRBNode[E],
	getTag func(*E) uint64,
	setTag func(*E, uint64),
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
	return relabelOrderTags(prev, next, getTag, setTag)
}

func relabelOrderTags[E any](
	prev, next *orderRBNode[E],
	getTag func(*E) uint64,
	setTag func(*E, uint64),
) uint64 {
	var leftList []*E
	var rightList []*E
	lCur := prev
	rCur := next
	quota := 4
	for {
		for len(leftList) < quota && lCur != nil {
			leftList = append(leftList, lCur.entry)
			lCur = lCur.prev()
		}
		for len(rightList) < quota && rCur != nil {
			rightList = append(rightList, rCur.entry)
			rCur = rCur.next()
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
				panic("collections: order tag space exhausted")
			}
			// Reassign strictly monotonic tags in order: [leftList reversed] + newSlot + [rightList].
			pos := uint64(1)
			for _, e := range slices.Backward(leftList) {
				setTag(e, winLo+gap*pos)
				pos++
			}
			newTag := winLo + gap*pos
			pos++
			for _, e := range rightList {
				setTag(e, winLo+gap*pos)
				pos++
			}
			return newTag
		}
		quota *= 2
	}
}
