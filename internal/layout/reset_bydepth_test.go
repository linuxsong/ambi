package layout

import "testing"

func TestTreeResetClearsByDepthAfterMidRevalidatePanic(t *testing.T) {
	shouldPanic := false
	leaf := MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
		if shouldPanic {
			panic("boom during revalidate")
		}
		return Size[float32]{Width: 40, Height: 20}
	})

	tree := NewTree()
	avail := definiteAvailable(400, 300)

	// Deep chain ensures deep node IDs populate higher t.byDepth buckets.
	deepLeaf := tree.NewLeaf(DefaultStyle(), leaf)
	cur := deepLeaf
	for range 6 {
		cur = tree.NewNode(DefaultStyle(), cur)
	}
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(400, 300)
	deepRoot := tree.NewNode(rootStyle, cur)
	mustCompute(t, tree, deepRoot, avail, Options{})

	// Trigger revalidate and abort mid-way via a leaf panic while t.byDepth is populated.
	tree.MarkDirty(deepLeaf)
	shouldPanic = true
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = tree.Compute(deepRoot, avail, Options{})
	}()
	if recovered == nil {
		t.Fatal("expected panic during mid-revalidate Compute")
	}
	shouldPanic = false

	tree.Reset()
	for d, bucket := range tree.byDepth {
		if len(bucket) != 0 {
			t.Fatalf("t.byDepth[%d] not cleared by Reset: %v", d, bucket)
		}
	}

	// Building and revalidating a smaller tree must not observe stale deep IDs.
	smallLeaf := tree.NewLeaf(DefaultStyle(), leaf)
	smallRootStyle := DefaultStyle()
	smallRootStyle.Size = lengthSize(200, 100)
	smallRootStyle.AlignItems = AlignItemsStart
	smallRoot := tree.NewNode(smallRootStyle, smallLeaf)
	mustCompute(t, tree, smallRoot, avail, Options{})
	tree.MarkDirty(smallLeaf)
	mustCompute(t, tree, smallRoot, avail, Options{})
	expectSize(t, tree, smallLeaf, 40, 20)
}
