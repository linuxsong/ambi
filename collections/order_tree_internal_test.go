package collections

import (
	"math/rand/v2"
	"testing"
)

type rbTestEntry struct {
	id  int
	tag uint64
}

func getRBTestTag(e *rbTestEntry) uint64    { return e.tag }
func setRBTestTag(e *rbTestEntry, v uint64) { e.tag = v }

func verifyRBInvariants(t *testing.T, tr *orderRBTree[rbTestEntry]) {
	t.Helper()
	if tr.root == nil {
		return
	}
	if tr.root.red {
		t.Fatalf("red-black violation: root must be black")
	}
	if tr.root.parent != nil {
		t.Fatalf("root parent must be nil")
	}

	var check func(n *orderRBNode[rbTestEntry]) (blackHeight int, count int32)
	check = func(n *orderRBNode[rbTestEntry]) (int, int32) {
		if n == nil {
			return 1, 0
		}
		if n.red && (isOrderNodeRed(n.left) || isOrderNodeRed(n.right)) {
			t.Fatalf("red-black violation: adjacent red nodes at entry %d", n.entry.id)
		}
		if n.left != nil && n.left.parent != n {
			t.Fatalf("broken left parent pointer at entry %d", n.entry.id)
		}
		if n.right != nil && n.right.parent != n {
			t.Fatalf("broken right parent pointer at entry %d", n.entry.id)
		}
		lbh, lcnt := check(n.left)
		rbh, rcnt := check(n.right)
		if lbh != rbh {
			t.Fatalf("red-black violation: black height mismatch %d vs %d at entry %d", lbh, rbh, n.entry.id)
		}
		if n.size != 1+lcnt+rcnt {
			t.Fatalf("size mismatch at entry %d: got %d want %d", n.entry.id, n.size, 1+lcnt+rcnt)
		}
		bh := lbh
		if !n.red {
			bh++
		}
		return bh, n.size
	}
	_, total := check(tr.root)
	if int(total) != tr.len() {
		t.Fatalf("len mismatch: got %d want %d", tr.len(), total)
	}

	ordered := make([]*orderRBNode[rbTestEntry], 0, total)
	var prev *orderRBNode[rbTestEntry]
	for cur := tr.first(); cur != nil; cur = cur.next() {
		if cur.prev() != prev {
			t.Fatalf("prev/next mismatch at entry %d", cur.entry.id)
		}
		ordered = append(ordered, cur)
		prev = cur
	}
	for i, n := range ordered {
		if got := n.rank(); got != i {
			t.Fatalf("rank mismatch at %d: got %d", i, got)
		}
		if got := tr.at(i); got != n {
			t.Fatalf("at(%d) mismatch", i)
		}
		if i > 0 && ordered[i-1].entry.tag >= n.entry.tag {
			t.Fatalf("orderTag not strictly increasing at %d: %d >= %d", i, ordered[i-1].entry.tag, n.entry.tag)
		}
	}
	// Hit cached index lookup branch.
	if len(ordered) > 0 && tr.at(0) != ordered[0] {
		t.Fatalf("at(0) mismatch")
	}
	if len(ordered) > 0 && tr.at(0) != ordered[0] {
		t.Fatalf("cached at(0) mismatch")
	}
	if len(ordered) > 1 && tr.at(1) != ordered[1] {
		t.Fatalf("cached sequential at(1) mismatch")
	}
}

func TestOrderRBTreeInvariantsAndBuildFromSorted(t *testing.T) {
	t.Parallel()
	// Verify buildFromSorted across full and incomplete sizes (0..32).
	for n := range 33 {
		var tr orderRBTree[rbTestEntry]
		entries := make([]*rbTestEntry, n)
		nodes := make([]*orderRBNode[rbTestEntry], n)
		for i := range n {
			e := &rbTestEntry{id: i}
			entries[i] = e
			nodes[i] = &orderRBNode[rbTestEntry]{entry: e}
		}
		assignUniformOrderTags(entries, 0, orderTagMax, setRBTestTag)
		tr.buildFromSorted(nodes)
		verifyRBInvariants(t, &tr)
	}

	// Random insertAfter / insertByCompare / remove churn verifying full RB invariants.
	rng := rand.New(rand.NewPCG(42, 7))
	var tr orderRBTree[rbTestEntry]
	var live []*orderRBNode[rbTestEntry]
	for id := range 400 {
		if len(live) == 0 || rng.IntN(10) < 7 {
			idx := rng.IntN(len(live) + 1)
			var prev, next *orderRBNode[rbTestEntry]
			if idx > 0 {
				prev = tr.at(idx - 1)
				next = prev.next()
			} else {
				next = tr.first()
			}
			e := &rbTestEntry{id: id}
			node := &orderRBNode[rbTestEntry]{entry: e}
			e.tag = allocOrderTag(prev, next, getRBTestTag, setRBTestTag)
			tr.insertAfter(prev, node)
			live = append(live, node)
		} else {
			pos := rng.IntN(len(live))
			node := live[pos]
			tr.remove(node)
			// Second remove on detached node is a no-op.
			tr.remove(node)
			if node.rank() != -1 {
				t.Fatalf("detached node rank = %d, want -1", node.rank())
			}
			live = append(live[:pos], live[pos+1:]...)
		}
		if id%17 == 0 {
			verifyRBInvariants(t, &tr)
		}
	}
	verifyRBInvariants(t, &tr)
}

func TestOrderTagRelabelAndExhaustion(t *testing.T) {
	t.Parallel()
	var tr orderRBTree[rbTestEntry]
	e0 := &rbTestEntry{id: 0}
	e1 := &rbTestEntry{id: 1}
	n0 := &orderRBNode[rbTestEntry]{entry: e0}
	n1 := &orderRBNode[rbTestEntry]{entry: e1}
	assignUniformOrderTags([]*rbTestEntry{e0, e1}, 0, orderTagMax, setRBTestTag)
	tr.buildFromSorted([]*orderRBNode[rbTestEntry]{n0, n1})

	// Repeatedly insert between index 0 and 1 to force multi-round relabelOrderTags.
	for i := 2; i < 220; i++ {
		prev := tr.at(0)
		next := prev.next()
		e := &rbTestEntry{id: i}
		node := &orderRBNode[rbTestEntry]{entry: e}
		e.tag = allocOrderTag(prev, next, getRBTestTag, setRBTestTag)
		tr.insertAfter(prev, node)
	}
	verifyRBInvariants(t, &tr)

	// Head and tail allocations keep generous headroom.
	head := &rbTestEntry{id: 900}
	headNode := &orderRBNode[rbTestEntry]{entry: head}
	head.tag = allocOrderTag(nil, tr.first(), getRBTestTag, setRBTestTag)
	tr.insertAfter(nil, headNode)

	tail := &rbTestEntry{id: 901}
	tailNode := &orderRBNode[rbTestEntry]{entry: tail}
	last := tr.at(tr.len() - 1)
	tail.tag = allocOrderTag(last, nil, getRBTestTag, setRBTestTag)
	tr.insertAfter(last, tailNode)
	verifyRBInvariants(t, &tr)

	// Tight adjacent tags with flanking left/right neighbors exercise winLo and quota doubling.
	var tight orderRBTree[rbTestEntry]
	const tightCount = 12
	tightNodes := make([]*orderRBNode[rbTestEntry], tightCount)
	for i := range tightCount {
		tag := uint64(i)
		switch i {
		case 0:
			tag = 0
		case tightCount - 1:
			tag = orderTagMax - 1
		}
		tightNodes[i] = &orderRBNode[rbTestEntry]{entry: &rbTestEntry{id: i, tag: tag}}
	}
	tight.buildFromSorted(tightNodes)
	midTag := allocOrderTag(tightNodes[5], tightNodes[6], getRBTestTag, setRBTestTag)
	if !(tightNodes[5].entry.tag < midTag && midTag < tightNodes[6].entry.tag) {
		t.Fatalf("expected relabeled tags in strict order, got left=%d mid=%d right=%d",
			tightNodes[5].entry.tag, midTag, tightNodes[6].entry.tag)
	}
	midNode := &orderRBNode[rbTestEntry]{entry: &rbTestEntry{id: 99, tag: midTag}}
	tight.insertAfter(tightNodes[5], midNode)
	verifyRBInvariants(t, &tight)
}
