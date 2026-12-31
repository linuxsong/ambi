package layout

import (
	"math"
	"testing"
)

// memoLeaf returns a size computed from its arguments and width, and records
// every Measure call.
type memoLeaf struct {
	width  float32
	calls  []measureCall
	sizing LeafSizing
}

func (l *memoLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	l.calls = append(l.calls, measureCall{known, available})
	w := l.width + available.Width.Value + float32(available.Width.Kind)
	if math.Signbit(float64(available.Height.Value)) {
		w++
	}
	return Size[float32]{Width: w, Height: 10 + available.Height.Value}
}

func (*memoLeaf) Baselines(Size[float32]) LeafBaselines { return LeafBaselines{} }

type memoSizingLeaf struct {
	memoLeaf
}

func (l *memoSizingLeaf) Sizing() LeafSizing { return l.sizing }

// canonicalRecordLeaf implements SizingLeaf and overwrites known dimensions on
// return (just like ui's textLeaf/iconMeasure/imageMeasure), allowing tests to
// verify that canonical misses pass known=NaN×NaN and never poison cached raw
// values with known overrides.
type canonicalRecordLeaf struct {
	sizing LeafSizing
	calls  []measureCall
	fn     func(known Size[float32], available Size[AvailableSpace]) Size[float32]
}

func (l *canonicalRecordLeaf) Sizing() LeafSizing { return l.sizing }

func (l *canonicalRecordLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	l.calls = append(l.calls, measureCall{known, available})
	out := l.fn(known, available)
	if known.Width == known.Width {
		out.Width = known.Width
	}
	if known.Height == known.Height {
		out.Height = known.Height
	}
	return out
}

func (*canonicalRecordLeaf) Baselines(Size[float32]) LeafBaselines { return LeafBaselines{} }

func TestMeasureRecallMatchesExactArguments(t *testing.T) {
	tree := NewTree()
	a := &memoLeaf{width: 30}
	// An unrecognized LeafSizing value must safely fall back to LeafSizingGeneral.
	b := &memoSizingLeaf{memoLeaf: memoLeaf{width: 30, sizing: LeafSizing(99)}}
	aID, bID := tree.NewLeaf(DefaultStyle(), a), tree.NewLeaf(DefaultStyle(), b)
	measure := func(id NodeID, known Size[optF64], available Size[AvailableSpace]) Size[float64] {
		return tree.measureLeaf(id, &tree.nodes[id], known, availSizeFromPublic(available, 1))
	}
	base := Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}
	with := func(f func(*Size[AvailableSpace])) Size[AvailableSpace] {
		s := base
		f(&s)
		return s
	}
	// Each case differs from the first in one argument, so none may reuse
	// another's result.
	cases := []struct {
		name      string
		known     Size[optF64]
		available Size[AvailableSpace]
	}{
		{"base", sizeNone, base},
		{"known width", Size[optF64]{Width: some(5), Height: none}, base},
		{"known height", Size[optF64]{Width: none, Height: some(5)}, base},
		{"known width -0", Size[optF64]{Width: some(math.Copysign(0, -1)), Height: none}, base},
		{"known width +0", Size[optF64]{Width: some(0), Height: none}, base},
		{"width kind max", sizeNone, with(func(s *Size[AvailableSpace]) { s.Width = MaxContent() })},
		{"width kind definite", sizeNone, with(func(s *Size[AvailableSpace]) { s.Width = Definite(10) })},
		{"width value", sizeNone, with(func(s *Size[AvailableSpace]) { s.Width = Definite(20) })},
		{"width +0", sizeNone, with(func(s *Size[AvailableSpace]) { s.Width = Definite(0) })},
		{"width -0", sizeNone, with(func(s *Size[AvailableSpace]) { s.Width = Definite(float32(math.Copysign(0, -1))) })},
		{"height kind definite", sizeNone, with(func(s *Size[AvailableSpace]) { s.Height = Definite(10) })},
		{"height kind min", sizeNone, with(func(s *Size[AvailableSpace]) { s.Height = MinContent() })},
		{"height value", sizeNone, with(func(s *Size[AvailableSpace]) { s.Height = Definite(20) })},
		{"height +0", sizeNone, with(func(s *Size[AvailableSpace]) { s.Height = Definite(0) })},
		{"height -0", sizeNone, with(func(s *Size[AvailableSpace]) { s.Height = Definite(float32(math.Copysign(0, -1))) })},
	}
	if len(cases) > measureRecallDepth {
		t.Fatalf("%d cases exceed the recall depth %d", len(cases), measureRecallDepth)
	}
	first := make([]Size[float64], len(cases))
	for i, c := range cases {
		first[i] = measure(aID, c.known, c.available)
		if !layoutCheckEnabled && len(a.calls) != i+1 {
			t.Fatalf("%s: %d Measure calls after %d distinct argument sets, want a call for each", c.name, len(a.calls), i+1)
		}
	}
	for i, c := range cases {
		if got := measure(aID, c.known, c.available); !size64BitEq(got, first[i]) {
			t.Errorf("%s: repeated call returned %v, want %v", c.name, got, first[i])
		}
	}
	if !layoutCheckEnabled && len(a.calls) != len(cases) {
		t.Fatalf("repeating %d argument sets made %d Measure calls, want %d", len(cases), len(a.calls), len(cases))
	}
	// Another node with the same arguments measures its own leaf, and an
	// unrecognized LeafSizing falls back to LeafSizingGeneral.
	measure(bID, sizeNone, base)
	measure(bID, sizeNone, with(func(s *Size[AvailableSpace]) { s.Height = Definite(10) }))
	if !layoutCheckEnabled && len(b.calls) != 2 {
		t.Fatalf("unrecognized SizingLeaf made %d Measure calls for distinct height, want 2", len(b.calls))
	}
}

// TestMeasureRecallDepth checks the bound on compared records: the first of
// measureRecallDepth distinct calls is still recalled, the first of one more
// is measured again.
func TestMeasureRecallDepth(t *testing.T) {
	for _, n := range []int{measureRecallDepth, measureRecallDepth + 1} {
		tree := NewTree()
		l := &memoLeaf{}
		id := tree.NewLeaf(DefaultStyle(), l)
		args := func(i int) Size[AvailableSpace] {
			return Size[AvailableSpace]{Width: Definite(float32(i)), Height: MaxContent()}
		}
		for i := range n {
			tree.measureLeaf(id, &tree.nodes[id], sizeNone, availSizeFromPublic(args(i), 1))
		}
		firstCalls := len(l.calls)
		got := tree.measureLeaf(id, &tree.nodes[id], sizeNone, availSizeFromPublic(args(0), 1))
		wantR := l.Measure(Size[float32]{Width: nan32, Height: nan32}, args(0))
		if !size64BitEq(got, Size[float64]{Width: float64(wantR.Width), Height: float64(wantR.Height)}) {
			t.Fatalf("repeated args(0) returned mismatched size %+v", got)
		}
		l.calls = l.calls[:len(l.calls)-1]
		want := n
		if n > measureRecallDepth {
			want++
		}
		if !layoutCheckEnabled && len(l.calls) != want {
			t.Errorf("after %d distinct calls, repeating the first made %d calls in all, want %d", n, len(l.calls), want)
		}
		// The repeated call is the node's latest record again.
		beforeSecond := len(l.calls)
		tree.measureLeaf(id, &tree.nodes[id], sizeNone, availSizeFromPublic(args(0), 1))
		if !layoutCheckEnabled && (len(l.calls) != want || beforeSecond != firstCalls && n <= measureRecallDepth) {
			t.Errorf("after %d distinct calls, repeating the first twice made %d calls in all, want %d", n, len(l.calls), want)
		}
	}
}

// TestMeasureRecallIsPerCompute checks that a Compute never reuses results
// recorded by an earlier one: not after MarkDirty, and not for a node handle
// reused after Reset. The MarkDirty case also locks the order in Compute:
// records are dropped before revalidate asks the leaf again.
func TestMeasureRecallIsPerCompute(t *testing.T) {
	tree := NewTree()
	l := &memoLeaf{width: 50}
	build := func() (root, leaf NodeID) {
		tree.Reset()
		leaf = tree.NewLeaf(DefaultStyle(), l)
		return tree.NewNode(DefaultStyle(), leaf), leaf
	}
	available := Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()}
	width := func(leaf NodeID) float32 { return tree.Layout(leaf).Size.Width }

	root, leaf := build()
	mustCompute(t, tree, root, available, Options{})
	want := width(leaf)
	calls := len(l.calls)
	if calls == 0 || len(tree.measured) == 0 {
		t.Fatalf("first Compute made %d Measure calls and %d records", calls, len(tree.measured))
	}

	l.width = 80
	tree.MarkDirty(leaf)
	mustCompute(t, tree, root, available, Options{})
	if got := width(leaf); got != want+30 || len(l.calls) == calls {
		t.Fatalf("after MarkDirty: width %v with %d Measure calls, want %v measured anew (%d calls before)", got, len(l.calls), want+30, calls)
	}

	// Unchanged inputs hit the layout cache: the Compute measures nothing
	// in production builds, and keeps no records from the previous one.
	calls = len(l.calls)
	mustCompute(t, tree, root, available, Options{})
	if len(tree.measured) != 0 || (!layoutCheckEnabled && len(l.calls) != calls) {
		t.Fatalf("unchanged Compute: %d Measure calls (want %d) and %d records (want 0)", len(l.calls), calls, len(tree.measured))
	}

	// Reset reuses the node handles: a new leaf at the same handle and with
	// the same arguments is measured anew.
	l.width = 20
	root2, leaf2 := build()
	if root2 != root || leaf2 != leaf {
		t.Fatalf("rebuild got handles %d, %d, want %d, %d", root2, leaf2, root, leaf)
	}
	mustCompute(t, tree, root, available, Options{})
	if got := width(leaf); got != want-30 {
		t.Fatalf("after Reset: width %v, want %v", got, want-30)
	}
}

func TestLeafSizingConstantCanonical(t *testing.T) {
	tree := NewTree()
	l := &canonicalRecordLeaf{
		sizing: LeafSizingConstant,
		fn: func(Size[float32], Size[AvailableSpace]) Size[float32] {
			return Size[float32]{Width: 42, Height: nan32}
		},
	}
	id := tree.NewLeaf(DefaultStyle(), l)

	// First query passes a known width; the engine must ask the leaf with
	// known=NaN×NaN and MaxContent×MaxContent so 99 does not poison the cache.
	got1 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: some(99), Height: none}, availSizeFromPublic(definiteAvailable(10, 20), 1))
	if !size64BitEq(got1, Size[float64]{Width: 99, Height: 0}) {
		t.Fatalf("first call got %+v, want {Width: 99, Height: 0}", got1)
	}
	if !layoutCheckEnabled && len(l.calls) != 1 {
		t.Fatalf("got %d Measure calls, want 1", len(l.calls))
	}
	if len(l.calls) == 0 {
		t.Fatal("expected at least 1 Measure call")
	}
	c0 := l.calls[0]
	if c0.known.Width == c0.known.Width || c0.known.Height == c0.known.Height ||
		c0.available != maxContentSize {
		t.Fatalf("canonical miss passed (known=%+v, avail=%+v), want (NaN×NaN, MaxContent×MaxContent)", c0.known, c0.available)
	}

	// The cached record must preserve the raw unsanitized NaN and must not be
	// overwritten by known=99.
	idx := tree.lastMeasured[id]
	if idx == 0 {
		t.Fatal("expected recorded canonical entry")
	}
	cachedRaw := tree.measured[idx-1].result
	if cachedRaw.Width != 42 || !math.IsNaN(float64(cachedRaw.Height)) {
		t.Fatalf("cached raw result = %+v, want {Width: 42, Height: NaN}", cachedRaw)
	}

	// Subsequent queries with different available spaces and/or known overrides
	// must hit the canonical cache (no extra Measure call), preserve raw 42,
	// and sanitize NaN -> +0.0 on return unless overridden (including -0.0).
	got2 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, availSizeFromPublic(Size[AvailableSpace]{Width: MinContent(), Height: Definite(5)}, 1))
	if !size64BitEq(got2, Size[float64]{Width: 42, Height: 0}) {
		t.Fatalf("second call got %+v (0x%016x), want raw {Width: 42, Height: +0.0}", got2, math.Float64bits(got2.Height))
	}
	negZero := math.Copysign(0, -1)
	got3 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: none, Height: some(negZero)}, maxContentSize64)
	if !size64BitEq(got3, Size[float64]{Width: 42, Height: negZero}) {
		t.Fatalf("third call got %+v (0x%016x), want -0.0 height", got3, math.Float64bits(got3.Height))
	}
	// Also verify NaN Width is retained raw in cache and sanitized to +0.0 on
	// return for both canonical and LeafSizingGeneral leaves.
	lNanW := &canonicalRecordLeaf{
		sizing: LeafSizingConstant,
		fn: func(Size[float32], Size[AvailableSpace]) Size[float32] {
			return Size[float32]{Width: nan32, Height: 18}
		},
	}
	idNanW := tree.NewLeaf(DefaultStyle(), lNanW)
	if got := tree.measureLeaf(idNanW, &tree.nodes[idNanW], sizeNone, maxContentSize64); !size64BitEq(got, Size[float64]{Width: 0, Height: 18}) {
		t.Fatalf("canonical NaN width got %+v, want {0, 18}", got)
	}
	if rawW := tree.measured[tree.lastMeasured[idNanW]-1].result.Width; !math.IsNaN(float64(rawW)) {
		t.Fatalf("cached canonical raw width = %v, want NaN", rawW)
	}
	lGenNan := MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: nan32, Height: nan32}
	})
	idGenNan := tree.NewLeaf(DefaultStyle(), lGenNan)
	if got := tree.measureLeaf(idGenNan, &tree.nodes[idGenNan], sizeNone, maxContentSize64); !size64BitEq(got, Size[float64]{Width: 0, Height: 0}) {
		t.Fatalf("general NaN size got %+v, want {0, 0}", got)
	}
	if !layoutCheckEnabled && len(l.calls) != 1 {
		t.Fatalf("canonical hits made %d Measure calls, want 1", len(l.calls))
	}
}

func TestLeafSizingHeightForWidthCanonical(t *testing.T) {
	tree := NewTree()
	l := &canonicalRecordLeaf{
		sizing: LeafSizingHeightForWidth,
		fn: func(known Size[float32], available Size[AvailableSpace]) Size[float32] {
			switch {
			case known.Width == known.Width:
				return Size[float32]{Width: 120, Height: 20 + known.Width}
			case available.Width.Kind == AvailableDefinite:
				if math.Signbit(float64(available.Width.Value)) {
					return Size[float32]{Width: 120, Height: 17}
				}
				return Size[float32]{Width: 120, Height: 20 + available.Width.Value}
			case available.Width.Kind == AvailableMinContent:
				return Size[float32]{Width: 30, Height: 80}
			default:
				return Size[float32]{Width: 120, Height: nan32}
			}
		},
	}
	id := tree.NewLeaf(DefaultStyle(), l)

	// 1) Definite width via known.Width shares the canonical entry with
	//    known=NaN and available.Width=Definite(60), and never leaks 60 as width.
	g1 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: some(60), Height: none}, Size[availableSpace64]{Width: maxContent64(), Height: minContent64()})
	if !size64BitEq(g1, Size[float64]{Width: 60, Height: 80}) {
		t.Fatalf("known width 60: got %+v, want {60, 80}", g1)
	}
	if len(l.calls) > 0 {
		c0 := l.calls[0]
		if c0.known.Width == c0.known.Width || c0.known.Height == c0.known.Height ||
			!availSizeBitEq(c0.available, Size[AvailableSpace]{Width: Definite(60), Height: MaxContent()}) {
			t.Fatalf("canonical miss passed (known=%+v, avail=%+v), want (NaN×NaN, 60×MaxContent)", c0.known, c0.available)
		}
	}
	g2 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, Size[availableSpace64]{Width: definite64(60), Height: definite64(12)})
	if !size64BitEq(g2, Size[float64]{Width: 120, Height: 80}) {
		t.Fatalf("definite avail 60: got %+v, want raw {120, 80}", g2)
	}
	g3 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: none, Height: some(15)}, Size[availableSpace64]{Width: definite64(60), Height: minContent64()})
	if !size64BitEq(g3, Size[float64]{Width: 120, Height: 15}) {
		t.Fatalf("definite avail 60 with known height 15: got %+v, want {120, 15}", g3)
	}

	// 2) MinContent and MaxContent each form their own canonical query and ignore available.Height.
	gMin1 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, Size[availableSpace64]{Width: minContent64(), Height: definite64(5)})
	gMin2 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, Size[availableSpace64]{Width: minContent64(), Height: minContent64()})
	if !size64BitEq(gMin1, Size[float64]{Width: 30, Height: 80}) || !size64BitEq(gMin2, gMin1) {
		t.Fatalf("min-content: got %+v and %+v, want {30, 80}", gMin1, gMin2)
	}
	gMax1 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, Size[availableSpace64]{Width: maxContent64(), Height: definite64(5)})
	gMax2 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: none, Height: some(9)}, maxContentSize64)
	if !size64BitEq(gMax1, Size[float64]{Width: 120, Height: 0}) || !size64BitEq(gMax2, Size[float64]{Width: 120, Height: 9}) {
		t.Fatalf("max-content (with NaN->0): got %+v and %+v", gMax1, gMax2)
	}

	// 3) +0.0 vs -0.0 definite widths stay distinct in canonical keys.
	negZero := math.Copysign(0, -1)
	gPos0 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, Size[availableSpace64]{Width: definite64(0), Height: maxContent64()})
	gNeg0 := tree.measureLeaf(id, &tree.nodes[id], sizeNone, Size[availableSpace64]{Width: definite64(negZero), Height: maxContent64()})
	if !size64BitEq(gPos0, Size[float64]{Width: 120, Height: 20}) || !size64BitEq(gNeg0, Size[float64]{Width: 120, Height: 17}) {
		t.Fatalf("signed zero width queries: +0=%+v, -0=%+v", gPos0, gNeg0)
	}

	if !layoutCheckEnabled && len(l.calls) != 5 {
		t.Fatalf("5 distinct canonical queries made %d Measure calls, want 5", len(l.calls))
	}
}

func TestLeafCountAndLazyPreallocation(t *testing.T) {
	assertLeafCount := func(tree *Tree, want int, step string) {
		t.Helper()
		actual := 0
		for i := range tree.nodes {
			if tree.nodes[i].alive && tree.nodes[i].leaf != nil {
				actual++
			}
		}
		if tree.leafCount != want || actual != want {
			t.Fatalf("%s: tree.leafCount=%d, actual=%d, want %d", step, tree.leafCount, actual, want)
		}
	}

	tree := NewTree()
	assertLeafCount(tree, 0, "empty tree")

	c0 := tree.NewNode(DefaultStyle())
	lNil := tree.NewLeaf(DefaultStyle(), nil)
	lTypedNil := tree.NewLeaf(DefaultStyle(), MeasureFunc(nil))
	assertLeafCount(tree, 0, "nil and typed-nil leaves")

	// Leaf-free trees (containers and nil leaves) must keep leaf memo buffers
	// unallocated (0 bytes, 0 allocations).
	root := tree.NewNode(DefaultStyle(), c0, lNil, lTypedNil)
	mustCompute(t, tree, root, maxContentAvailable(), Options{})
	if cap(tree.measured) != 0 || cap(tree.lastMeasured) != 0 {
		t.Fatalf("leaf-free tree allocated memo slices: cap(measured)=%d, cap(lastMeasured)=%d", cap(tree.measured), cap(tree.lastMeasured))
	}

	// Verify SetLeaf / NewLeaf / Remove / Reset transitions on leafCount.
	leafA := fixedMeasure(10, 10)
	leafB := fixedMeasure(20, 20)
	n1 := tree.NewLeaf(DefaultStyle(), leafA)
	assertLeafCount(tree, 1, "NewLeaf non-nil")
	n2 := tree.NewLeaf(DefaultStyle(), leafB)
	assertLeafCount(tree, 2, "second NewLeaf non-nil")

	tree.SetLeaf(c0, leafA) // nil -> non-nil
	assertLeafCount(tree, 3, "SetLeaf nil->non-nil")
	tree.SetLeaf(c0, leafB) // non-nil -> non-nil
	assertLeafCount(tree, 3, "SetLeaf non-nil->non-nil")
	tree.SetLeaf(c0, MeasureFunc(nil)) // non-nil -> typed-nil
	assertLeafCount(tree, 2, "SetLeaf non-nil->typed-nil")
	tree.SetLeaf(c0, nil) // nil -> nil
	assertLeafCount(tree, 2, "SetLeaf nil->nil")
	tree.SetLeaf(n1, nil) // non-nil -> nil
	assertLeafCount(tree, 1, "SetLeaf non-nil->nil")
	tree.SetLeaf(NodeID(9999), leafA) // invalid ID must not alter leafCount
	assertLeafCount(tree, 1, "SetLeaf invalid ID")
	tree.err = nil

	tree.Remove(n2)
	assertLeafCount(tree, 0, "Remove non-nil leaf")
	tree.Remove(NodeID(9999))
	assertLeafCount(tree, 0, "Remove invalid ID")
	tree.err = nil

	// If a leaf is hidden (DisplayNone) or measured with both dimensions known
	// via measureLeaf, Measure is skipped so memo slices remain unallocated
	// until an actual measurement is recorded.
	nHidden := tree.NewLeaf(DefaultStyle(), leafA)
	assertLeafCount(tree, 1, "hidden leaf added")
	hiddenStyle := DefaultStyle()
	hiddenStyle.Display = DisplayNone
	tree.SetStyle(nHidden, hiddenStyle)
	mustCompute(t, tree, nHidden, definiteAvailable(100, 100), Options{})
	tree.measureLeaf(nHidden, &tree.nodes[nHidden], Size[optF64]{Width: some(30), Height: some(40)}, maxContentSize64)
	if cap(tree.measured) != 0 || cap(tree.lastMeasured) != 0 {
		t.Fatalf("unmeasured leaf allocated memo slices: cap(measured)=%d, cap(lastMeasured)=%d", cap(tree.measured), cap(tree.lastMeasured))
	}

	// Lazy preallocation on first recorded measurement when leafCount > 0.
	// Use LeafSizingConstant leaves so the initial Compute records at most one
	// canonical entry per leaf and never triggers growslice beyond initialCap.
	tree.Reset()
	assertLeafCount(tree, 0, "Reset")
	const leafN = 2
	l0 := &canonicalRecordLeaf{sizing: LeafSizingConstant, fn: func(Size[float32], Size[AvailableSpace]) Size[float32] { return Size[float32]{Width: 10, Height: 10} }}
	l1 := &canonicalRecordLeaf{sizing: LeafSizingConstant, fn: func(Size[float32], Size[AvailableSpace]) Size[float32] { return Size[float32]{Width: 20, Height: 10} }}
	id0 := tree.NewLeaf(DefaultStyle(), l0)
	id1 := tree.NewLeaf(DefaultStyle(), l1)
	r := tree.NewNode(DefaultStyle(), id0, id1)
	assertLeafCount(tree, leafN, "2-leaf tree")
	mustCompute(t, tree, r, maxContentAvailable(), Options{})
	initialCap := leafN * initialMeasureCapacityFactor
	if cap(tree.measured) < initialCap {
		t.Fatalf("cap(measured) = %d, want at least %d (leafN=%d * factor=%d)", cap(tree.measured), initialCap, leafN, initialMeasureCapacityFactor)
	}
	if len(tree.lastMeasured) != len(tree.nodes) {
		t.Fatalf("len(lastMeasured) = %d, want %d", len(tree.lastMeasured), len(tree.nodes))
	}

	// Boundary test at exact cap and cap+1 of preallocated measured slice,
	// plus reuse across Compute and Reset.
	tree.forgetMeasures()
	exactCap := cap(tree.measured)
	genLeaf := &memoLeaf{width: 5}
	tree.SetLeaf(id0, genLeaf)
	for i := range exactCap {
		tree.measureLeaf(id0, &tree.nodes[id0], sizeNone, Size[availableSpace64]{Width: definite64(float64(i + 1)), Height: maxContent64()})
	}
	if len(tree.measured) != exactCap || cap(tree.measured) != exactCap {
		t.Fatalf("at cap=%d: len=%d cap=%d", exactCap, len(tree.measured), cap(tree.measured))
	}
	// Recording cap+1 triggers slice growth (slow path) within this Compute.
	tree.measureLeaf(id0, &tree.nodes[id0], sizeNone, Size[availableSpace64]{Width: definite64(float64(exactCap + 1)), Height: maxContent64()})
	if len(tree.measured) != exactCap+1 || cap(tree.measured) <= exactCap {
		t.Fatalf("at cap+1=%d: len=%d cap=%d", exactCap+1, len(tree.measured), cap(tree.measured))
	}
	grownCap := cap(tree.measured)

	// Rebuilding after Reset with the same or smaller node/leaf count reuses
	// both lastMeasured (cap >= len(nodes)) and measured high-water capacity.
	tree.Reset()
	assertLeafCount(tree, 0, "after Reset before rebuild")
	id0 = tree.NewLeaf(DefaultStyle(), l0)
	r = tree.NewNode(DefaultStyle(), id0)
	assertLeafCount(tree, 1, "1-leaf rebuild")
	mustCompute(t, tree, r, maxContentAvailable(), Options{})
	if cap(tree.measured) != grownCap {
		t.Fatalf("high-water cap(measured) drifted across Reset: got %d, want %d", cap(tree.measured), grownCap)
	}

	// Rebuilding after Reset with more leaves/nodes than current capacities
	// triggers both measured growth (want > cap) and lastMeasured growth.
	tree.Reset()
	manyKids := make([]NodeID, grownCap+4)
	for i := range manyKids {
		manyKids[i] = tree.NewLeaf(DefaultStyle(), fixedMeasure(float32(10+i), 10))
	}
	bigRoot := tree.NewNode(DefaultStyle(), manyKids...)
	assertLeafCount(tree, len(manyKids), "grown tree")
	mustCompute(t, tree, bigRoot, maxContentAvailable(), Options{})
	if want := len(manyKids) * initialMeasureCapacityFactor; cap(tree.measured) < want {
		t.Fatalf("grown tree cap(measured) = %d, want at least %d", cap(tree.measured), want)
	}
	if len(tree.lastMeasured) != len(tree.nodes) {
		t.Fatalf("grown tree len(lastMeasured) = %d, want %d", len(tree.lastMeasured), len(tree.nodes))
	}
}

// TestMeasureRecallInCompute checks that a cold layout of the table page
// never measures a leaf twice with the same canonical query (D3521, ADR-097 L1).
func TestMeasureRecallInCompute(t *testing.T) {
	if layoutCheckEnabled {
		t.Skip("ambi_layoutcheck performs extra differential and purity calls")
	}
	_, _, ct := countColdTable(t)
	for i, l := range ct.leaves() {
		seen := map[measureKey]bool{}
		for _, c := range l.calls {
			k, _ := canonicalLeafQuery(LeafSizingHeightForWidth, Size[optF64]{Width: optF64(c.known.Width), Height: optF64(c.known.Height)}, availSizeFromPublic(c.available, 1), 1)
			if seen[k] {
				t.Fatalf("leaf %d measured twice for canonical query %+v (known %s, available %s)", i, k, fmtKnown(c.known), fmtAvailable(c.available))
			}
			seen[k] = true
		}
	}
}

func TestLeafSanitizeNonFiniteAndNegative(t *testing.T) {
	negInf := float32(math.Inf(-1))
	posInf := float32(math.Inf(1))
	for _, tc := range []struct {
		name string
		raw  Size[float32]
		want Size[float64]
	}{
		{"nan", Size[float32]{Width: nan32, Height: nan32}, Size[float64]{Width: 0, Height: 0}},
		{"pos inf", Size[float32]{Width: posInf, Height: posInf}, Size[float64]{Width: 0, Height: 0}},
		{"neg inf", Size[float32]{Width: negInf, Height: negInf}, Size[float64]{Width: 0, Height: 0}},
		{"negative", Size[float32]{Width: -12, Height: -0.5}, Size[float64]{Width: 0, Height: 0}},
		{"mixed", Size[float32]{Width: posInf, Height: 18}, Size[float64]{Width: 0, Height: 18}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, constant := range []bool{false, true} {
				tree := NewTree()
				var leaf Leaf
				if constant {
					leaf = &canonicalRecordLeaf{
						sizing: LeafSizingConstant,
						fn:     func(Size[float32], Size[AvailableSpace]) Size[float32] { return tc.raw },
					}
				} else {
					leaf = MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] { return tc.raw })
				}
				id := tree.NewLeaf(DefaultStyle(), leaf)
				got := tree.measureLeaf(id, &tree.nodes[id], sizeNone, maxContentSize64)
				if !size64BitEq(got, tc.want) {
					t.Errorf("constant=%v got %+v, want %+v", constant, got, tc.want)
				}
			}
		})
	}

	// Second cache hit must still sanitize raw non-finite values without
	// re-invoking the leaf (when layoutcheck is disabled).
	for _, constant := range []bool{false, true} {
		tree := NewTree()
		calls := 0
		fn := func(Size[float32], Size[AvailableSpace]) Size[float32] {
			calls++
			return Size[float32]{Width: posInf, Height: negInf}
		}
		var leaf Leaf
		if constant {
			leaf = &canonicalRecordLeaf{sizing: LeafSizingConstant, fn: fn}
		} else {
			leaf = MeasureFunc(fn)
		}
		id := tree.NewLeaf(DefaultStyle(), leaf)
		first := tree.measureLeaf(id, &tree.nodes[id], sizeNone, maxContentSize64)
		secondAvail := maxContentSize64
		if constant {
			secondAvail = availSizeFromPublic(definiteAvailable(40, 20), 1)
		}
		second := tree.measureLeaf(id, &tree.nodes[id], sizeNone, secondAvail)
		overridden := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: some(15), Height: none}, secondAvail)
		want := Size[float64]{Width: 0, Height: 0}
		if !size64BitEq(first, want) || !size64BitEq(second, want) || !size64BitEq(overridden, Size[float64]{Width: 15, Height: 0}) {
			t.Errorf("constant=%v cached sanitize got (%+v, %+v, %+v)", constant, first, second, overridden)
		}
		if !layoutCheckEnabled && constant && calls != 1 {
			t.Errorf("constant cached hit made %d Measure calls, want 1", calls)
		}
		if !layoutCheckEnabled && !constant && calls != 2 {
			t.Errorf("general cached hit made %d Measure calls, want 2 (exact + known override)", calls)
		}
	}

	// Extreme AspectRatio division and multiplication must not emit +Inf into leaf layout output.
	for _, tc := range []struct {
		name  string
		style func(*Style)
	}{
		{"division overflow", func(s *Style) { s.Size.Width = Length(1e20); s.AspectRatio = 1e-25 }},
		{"multiplication overflow", func(s *Style) { s.Size.Height = Length(1e20); s.AspectRatio = 1e25 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			style := DefaultStyle()
			tc.style(&style)
			root := tree.NewLeaf(style, nil)
			mustCompute(t, tree, root, maxContentAvailable(), Options{})
			l := tree.Layout(root)
			if !isFinite(l.Size.Width) || !isFinite(l.Size.Height) || l.Size.Width < 0 || l.Size.Height < 0 {
				t.Fatalf("extreme aspect ratio produced invalid size %+v", l.Size)
			}
		})
	}
}
