package ui

import (
	"cmp"
	"math/rand"
	"slices"
	"testing"
)

type testOrderItem struct {
	id  int
	val int
	tag uint64
	nd  orderRBNode[testOrderItem]
}

func assertRBTreeInvariants(t *testing.T, tree *orderRBTree[testOrderItem], want []*testOrderItem) {
	t.Helper()
	if tree.len() != len(want) {
		t.Fatalf("tree.len() = %d, want %d", tree.len(), len(want))
	}
	if tree.root != nil {
		if tree.root.red {
			t.Fatal("RB invariant violated: root is red")
		}
		if tree.root.parent != nil {
			t.Fatal("RB invariant violated: root.parent != nil")
		}
	}

	var check func(n, parent *orderRBNode[testOrderItem]) (int, int)
	check = func(n, parent *orderRBNode[testOrderItem]) (int, int) {
		if n == nil {
			return 0, 1
		}
		if n.parent != parent {
			t.Fatalf("parent pointer mismatch on id=%d", n.entry.id)
		}
		if n.red && (isOrderNodeRed(n.left) || isOrderNodeRed(n.right)) {
			t.Fatalf("RB invariant violated: red node id=%d has red child", n.entry.id)
		}
		ls, lbh := check(n.left, n)
		rs, rbh := check(n.right, n)
		if lbh != rbh {
			t.Fatalf("RB invariant violated: black height mismatch %d vs %d at id=%d", lbh, rbh, n.entry.id)
		}
		if int(n.size) != 1+ls+rs {
			t.Fatalf("size mismatch at id=%d: got %d, want %d", n.entry.id, n.size, 1+ls+rs)
		}
		bh := lbh
		if !n.red {
			bh++
		}
		return int(n.size), bh
	}
	check(tree.root, nil)

	// Verify in-order sequence, at(i), rank(), next(), prev(), first(), last().
	var got []*testOrderItem
	for cur := tree.first(nil); cur != nil; cur = cur.next(nil) {
		got = append(got, cur.entry)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("forward traversal mismatch: len %d vs %d", len(got), len(want))
	}
	var gotRev []*testOrderItem
	for cur := tree.last(nil); cur != nil; cur = cur.prev(nil) {
		gotRev = append(gotRev, cur.entry)
	}
	slices.Reverse(gotRev)
	if !slices.Equal(gotRev, want) {
		t.Fatalf("reverse traversal mismatch")
	}
	for i, item := range want {
		if gotNode := tree.at(i, nil); gotNode == nil || gotNode.entry != item {
			t.Fatalf("at(%d) mismatch", i)
		}
		if gotRank := item.nd.rank(nil); gotRank != i {
			t.Fatalf("rank() at %d = %d", i, gotRank)
		}
	}
}

func TestOrderRBTreeOperationsAndInvariants(t *testing.T) {
	var tree orderRBTree[testOrderItem]
	if tree.at(0, nil) != nil || tree.at(-1, nil) != nil {
		t.Fatal("empty tree at() should return nil")
	}
	var unattached orderRBNode[testOrderItem]
	if unattached.rank(nil) != -1 {
		t.Fatal("unattached rank should be -1")
	}
	if (*orderRBNode[testOrderItem])(nil).prev(nil) != nil || (*orderRBNode[testOrderItem])(nil).next(nil) != nil {
		t.Fatal("nil node prev/next should be nil")
	}

	// Build from sorted across several sizes (including full binary trees 7, 15 and non-full).
	for _, n := range []int{0, 1, 2, 7, 8, 15, 16, 31, 64} {
		items := make([]*testOrderItem, n)
		nodes := make([]*orderRBNode[testOrderItem], n)
		for i := range n {
			items[i] = &testOrderItem{id: i, val: i * 10}
			items[i].nd.entry = items[i]
			nodes[i] = &items[i].nd
		}
		tree.buildFromSorted(nodes, nil)
		assertRBTreeInvariants(t, &tree, items)
		// Test cached sequential reads.
		for i := range n {
			_ = tree.at(i, nil)
			_ = tree.at(i, nil) // hits exact cacheIdx branch
		}
	}

	// Randomized insertAtIndex, remove, swapPositions, insertAfter, insertByCompare.
	rng := rand.New(rand.NewSource(12345))
	tree.clear()
	var model []*testOrderItem
	nextID := 1
	for step := range 1000 {
		switch rng.Intn(5) {
		case 0, 1: // insertAtIndex
			idx := rng.Intn(len(model) + 1)
			it := &testOrderItem{id: nextID, val: rng.Intn(500)}
			it.nd.entry = it
			nextID++
			tree.insertAtIndex(idx, &it.nd, nil)
			model = slices.Insert(model, idx, it)
		case 2: // remove
			if len(model) > 0 {
				idx := rng.Intn(len(model))
				it := model[idx]
				tree.remove(&it.nd, nil)
				model = slices.Delete(model, idx, idx+1)
				if it.nd.inTree() {
					t.Fatalf("removed node still reports inTree at step %d", step)
				}
			}
		case 3: // swapPositions (including adjacent and self)
			if len(model) > 1 {
				i, j := rng.Intn(len(model)), rng.Intn(len(model))
				if step%7 == 0 && i+1 < len(model) {
					j = i + 1 // force parent-child or adjacent cases frequently
				}
				tree.swapPositions(&model[i].nd, &model[j].nd, nil)
				model[i], model[j] = model[j], model[i]
			}
		case 4: // remove + insertAfter recovery
			if len(model) > 0 {
				idx := rng.Intn(len(model))
				it := model[idx]
				var prev *orderRBNode[testOrderItem]
				if idx > 0 {
					prev = &model[idx-1].nd
				}
				tree.remove(&it.nd, nil)
				tree.insertAfter(prev, &it.nd, nil)
			}
		}
		if step%10 == 0 || step == 999 {
			assertRBTreeInvariants(t, &tree, model)
		}
	}

	// Test insertByCompare with duplicate values & panicking comparator safety.
	var sortedTree orderRBTree[testOrderItem]
	var sortedModel []*testOrderItem
	for i := range 200 {
		it := &testOrderItem{id: i, val: rng.Intn(30)}
		it.nd.entry = it
		sortedTree.insertByCompare(&it.nd, func(a, b *testOrderItem) int {
			if c := cmp.Compare(a.val, b.val); c != 0 {
				return c
			}
			return cmp.Compare(a.id, b.id)
		}, nil)
		sortedModel = append(sortedModel, it)
		slices.SortFunc(sortedModel, func(a, b *testOrderItem) int {
			if c := cmp.Compare(a.val, b.val); c != 0 {
				return c
			}
			return cmp.Compare(a.id, b.id)
		})
	}
	assertRBTreeInvariants(t, &sortedTree, sortedModel)
}

func TestOrderTagMaintenanceAndRelabel(t *testing.T) {
	var tree orderRBTree[testOrderItem]
	var model []*testOrderItem

	getTag := func(e *testOrderItem) uint64 { return e.tag }
	setTag := func(e *testOrderItem, v uint64) { e.tag = v }

	// Seed 2 items with tiny gap so the next mid-insert immediately forces relabel.
	a := &testOrderItem{id: 1, tag: 100}
	a.nd.entry = a
	b := &testOrderItem{id: 2, tag: 101}
	b.nd.entry = b
	tree.insertAtIndex(0, &a.nd, nil)
	tree.insertAtIndex(1, &b.nd, nil)
	model = []*testOrderItem{a, b}

	steps := 0
	for i := range 80 {
		// Repeatedly insert between index 0 and its right neighbor to force relabeling multiple times.
		prev := &model[0].nd
		next := &model[1].nd
		tag := allocOrderTag(&tree, prev, next, getTag, setTag, &steps)
		mid := &testOrderItem{id: 100 + i, tag: tag}
		mid.nd.entry = mid
		tree.insertAtIndex(1, &mid.nd, &steps)
		model = slices.Insert(model, 1, mid)
	}
	// Also exercise head/tail fast path and assignUniformOrderTags.
	headTag := allocOrderTag(&tree, nil, &model[0].nd, getTag, setTag, &steps)
	head := &testOrderItem{id: 900, tag: headTag}
	head.nd.entry = head
	tree.insertAtIndex(0, &head.nd, &steps)
	model = slices.Insert(model, 0, head)

	tailTag := allocOrderTag(&tree, &model[len(model)-1].nd, nil, getTag, setTag, &steps)
	tail := &testOrderItem{id: 901, tag: tailTag}
	tail.nd.entry = tail
	tree.insertAtIndex(len(model), &tail.nd, &steps)
	model = append(model, tail)

	assertRBTreeInvariants(t, &tree, model)
	for i := 1; i < len(model); i++ {
		if model[i-1].tag >= model[i].tag {
			t.Fatalf("order tags not strictly monotonic at %d: %d >= %d", i, model[i-1].tag, model[i].tag)
		}
	}
}

func TestOrderTagRepeatedHeadAndTailRelabel(t *testing.T) {
	var tree orderRBTree[testOrderItem]
	var model []*testOrderItem

	getTag := func(e *testOrderItem) uint64 { return e.tag }
	setTag := func(e *testOrderItem, v uint64) { e.tag = v }

	// Seed node near the bottom edge of the uint64 tag range so repeated head
	// insertions quickly exhaust head gap -> bisect -> force relabelOrderTags.
	seed := &testOrderItem{id: 0, tag: orderTagDefaultStep*2 + 64}
	seed.nd.entry = seed
	tree.insertAtIndex(0, &seed.nd, nil)
	model = append(model, seed)

	steps := 0
	for i := 1; i <= 80; i++ {
		tag := allocOrderTag(&tree, nil, &model[0].nd, getTag, setTag, &steps)
		item := &testOrderItem{id: i, tag: tag}
		item.nd.entry = item
		tree.insertAtIndex(0, &item.nd, &steps)
		model = slices.Insert(model, 0, item)
	}
	assertRBTreeInvariants(t, &tree, model)
	for i := 1; i < len(model); i++ {
		if model[i-1].tag >= model[i].tag {
			t.Fatalf("head-insert tags not monotonic at %d: %d >= %d", i, model[i-1].tag, model[i].tag)
		}
	}

	// Repeat tail insertions near orderTagMax as well to exercise tail relabeling.
	tailSeed := &testOrderItem{id: 1000, tag: orderTagMax - 64}
	tailSeed.nd.entry = tailSeed
	tree.insertAtIndex(tree.len(), &tailSeed.nd, nil)
	model = append(model, tailSeed)
	for i := 1; i <= 80; i++ {
		last := &model[len(model)-1].nd
		tag := allocOrderTag(&tree, last, nil, getTag, setTag, &steps)
		item := &testOrderItem{id: 1000 + i, tag: tag}
		item.nd.entry = item
		tree.insertAtIndex(tree.len(), &item.nd, &steps)
		model = append(model, item)
	}
	assertRBTreeInvariants(t, &tree, model)
	for i := 1; i < len(model); i++ {
		if model[i-1].tag >= model[i].tag {
			t.Fatalf("tail-insert tags not monotonic at %d: %d >= %d", i, model[i-1].tag, model[i].tag)
		}
	}
}
