//go:build ambi_layoutcheck

package layout

import (
	"math"
	"strings"
	"testing"
)

func expectLayoutCheckPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	expectLayoutCheckPanicContaining(t, name, "", fn)
}

func expectLayoutCheckPanicContaining(t *testing.T, name, substr string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("%s: expected layoutcheck panic, got none", name)
		}
		msg := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(toString(r), "\n", " ")))
		if !strings.Contains(msg, "layoutcheck:") {
			t.Fatalf("%s: unexpected panic: %v", name, r)
		}
		if substr != "" && !strings.Contains(msg, strings.ToLower(substr)) {
			t.Fatalf("%s: panic %q missing expected substring %q", name, msg, substr)
		}
	}()
	fn()
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case error:
		return x.Error()
	default:
		return ""
	}
}

func TestLayoutCheckDetectsLeafCacheMismatch(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 12))
	root := tree.NewNode(DefaultStyle(), leaf)
	avail := definiteAvailable(100, 100)
	mustCompute(t, tree, root, avail, Options{})

	n := &tree.nodes[leaf]
	if n.cache.validEntries == 0 {
		t.Fatal("expected cached leaf measure entry")
	}
	tree.clearCache(root)
	n.cache.measureEntries[0].content.Width += 1

	expectLayoutCheckPanic(t, "leaf measure cache mismatch", func() {
		_ = tree.Compute(root, avail, Options{})
	})
}

func TestLayoutCheckDetectsContainerCacheMismatches(t *testing.T) {
	axes := []struct {
		name   string
		axis   requestedAxis
		tamper func(*Size[float64])
	}{
		{"horizontal", requestedAxisHorizontal, func(s *Size[float64]) { s.Width += 2 }},
		{"vertical", requestedAxisVertical, func(s *Size[float64]) { s.Height += 2 }},
		{"both", requestedAxisBoth, func(s *Size[float64]) { s.Height += 2 }},
	}
	for _, tc := range axes {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			child := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 15))
			box := tree.NewNode(DefaultStyle(), child)
			in := layoutInput{
				runMode:                    runModeComputeSize,
				sizingMode:                 sizingModeInherentSize,
				axis:                       tc.axis,
				knownDimensions:            sizeNone,
				knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
				availableSpace:             availSizeFromPublic(definiteAvailable(100, 100), 1),
			}
			_ = tree.computeChildLayout(box, in)
			tree.nodes[box].cache.measureEntries[0].content.Width = tree.nodes[box].cache.measureEntries[0].content.Width
			tc.tamper(&tree.nodes[box].cache.measureEntries[0].content)
			expectLayoutCheckPanic(t, "container measure "+tc.name, func() {
				_ = tree.computeChildLayout(box, in)
			})
		})
	}
}

func TestLayoutCheckDetectsFinalLayoutAndDescendantMismatches(t *testing.T) {
	fields := []struct {
		name   string
		tamper func(*Tree, NodeID, NodeID)
	}{
		{"size", func(tr *Tree, box, _ NodeID) {
			tr.nodes[box].cache.finalLayoutEntry.size.Width += 1
		}},
		{"overflow", func(tr *Tree, box, _ NodeID) {
			tr.nodes[box].cache.finalLayoutEntry.scrollableOverflowRect.Right += 1
		}},
		{"baseline", func(tr *Tree, box, _ NodeID) {
			tr.nodes[box].cache.finalLayoutEntry.firstBaseline = some(99)
		}},
		{"descendant_unrounded", func(tr *Tree, _, child NodeID) {
			// Simulates a missed dropFinalLayout where the container's cached
			// final output matches, but a descendant's stored unrounded layout
			// drifted.
			tr.nodes[child].unrounded.location.X += 3
		}},
	}
	for _, tc := range fields {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			child := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 15))
			boxStyle := DefaultStyle()
			boxStyle.Padding = edges(Length(4))
			box := tree.NewNode(boxStyle, child)
			root := tree.NewNode(DefaultStyle(), box)
			avail := definiteAvailable(200, 200)
			mustCompute(t, tree, root, avail, Options{})

			if !tree.nodes[box].cache.finalLayoutEntry.ok {
				t.Fatal("expected cached final layout entry on container")
			}
			tree.clearCache(root)
			tc.tamper(tree, box, child)
			expectLayoutCheckPanic(t, "final layout "+tc.name, func() {
				_ = tree.Compute(root, avail, Options{})
			})
		})
	}
}

func TestLayoutCheckDetectsPhysEndMismatch(t *testing.T) {
	tree := NewTree()
	child := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 15))
	box := tree.NewNode(DefaultStyle(), child)
	root := tree.NewNode(DefaultStyle(), box)
	available, opts := definiteAvailable(200, 200), Options{RoundingScale: 1.75}
	mustCompute(t, tree, root, available, opts)
	tree.clearCache(root)
	tree.physEnds[child].X = math.Nextafter(tree.physEnds[child].X, 0)
	expectLayoutCheckPanicContaining(t, "physEnd", "physend differs", func() {
		_ = tree.Compute(root, available, opts)
	})
}

func TestLayoutCheckLeafMeasurePurity(t *testing.T) {
	t.Run("impure value", func(t *testing.T) {
		var w float32 = 10
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			w++
			return Size[float32]{Width: w, Height: 10}
		}))
		root := tree.NewNode(DefaultStyle(), leaf)
		expectLayoutCheckPanic(t, "impure leaf value", func() {
			_ = tree.Compute(root, maxContentAvailable(), Options{})
		})
	})

	t.Run("signed zero difference", func(t *testing.T) {
		flip := false
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			flip = !flip
			if flip {
				return Size[float32]{Width: 0, Height: 10}
			}
			return Size[float32]{Width: float32(math.Copysign(0, -1)), Height: 10}
		}))
		root := tree.NewNode(DefaultStyle(), leaf)
		expectLayoutCheckPanic(t, "impure signed zero", func() {
			_ = tree.Compute(root, maxContentAvailable(), Options{})
		})
	})

	t.Run("pure NaN is accepted", func(t *testing.T) {
		nan := float32(math.NaN())
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(nan, 10))
		root := tree.NewNode(DefaultStyle(), leaf)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
	})
}

func TestLayoutCheckHasNoSideEffects(t *testing.T) {
	tree := NewTree()
	child := tree.NewLeaf(DefaultStyle(), wrapMeasure(6, nil))
	box := tree.NewNode(DefaultStyle(), child)
	root := tree.NewNode(DefaultStyle(), box)
	avail := definiteAvailable(120, 80)
	mustCompute(t, tree, root, avail, Options{})

	boxGen := tree.nodes[box].cacheGen
	childGen := tree.nodes[child].cacheGen
	evictedGen := tree.nodes[child].evictedGen
	writes := tree.layoutWrites

	mustCompute(t, tree, root, avail, Options{})
	if tree.nodes[box].cacheGen != boxGen ||
		tree.nodes[child].cacheGen != childGen ||
		tree.nodes[child].evictedGen != evictedGen ||
		tree.layoutWrites != writes {
		t.Fatalf("layoutcheck mutated tree metadata: boxGen %d->%d childGen %d->%d evicted %d->%d writes %d->%d",
			boxGen, tree.nodes[box].cacheGen,
			childGen, tree.nodes[child].cacheGen,
			evictedGen, tree.nodes[child].evictedGen,
			writes, tree.layoutWrites)
	}
}

func TestLayoutCheckFlexAutoMinDetectsMismatches(t *testing.T) {
	t.Run("eager shortcut mismatch", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size.Width = Length(0)
		child := tree.NewLeaf(s, fixedMeasure(20, 10))
		item := flexItem{
			node:                    child,
			resolvedMinimumMainSize: 1, // wrong: eager is 0
			autoMinPending:          false,
		}
		expectLayoutCheckPanic(t, "eager shortcut mismatch", func() {
			tree.recordFlexAutoMinCheck(&item, sizeNone, definite64(100), sizeNone, none, 0, FlexDirectionRow)
		})
	})

	t.Run("upper bound violation", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size.Width = Length(50)
		child := tree.NewLeaf(s, fixedMeasure(20, 10))
		item := flexItem{
			node:              child,
			size:              Size[optF64]{Width: some(50)},
			autoMinPending:    true,
			autoMinUpperBound: 10, // violated because eager=20 > 10
		}
		expectLayoutCheckPanic(t, "upper bound violation", func() {
			tree.recordFlexAutoMinCheck(&item, sizeNone, definite64(100), sizeNone, none, 0, FlexDirectionRow)
		})
	})

	t.Run("deferred resolved mismatch", func(t *testing.T) {
		tree := NewTree()
		item := flexItem{
			resolvedMinimumMainSize: 25,
			check:                   flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: 20},
		}
		expectLayoutCheckPanic(t, "deferred resolved mismatch", func() {
			tree.verifyFlexAutoMinResolvedCheck(&item)
		})
	})

	t.Run("hypothetical main mismatch", func(t *testing.T) {
		tree := NewTree()
		item := flexItem{
			flexBasis: 10,
			check:     flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: 30},
		}
		expectLayoutCheckPanic(t, "hypothetical main mismatch", func() {
			tree.verifyFlexHypotheticalMainCheck(&item, 0, none, none, 10)
		})
	})

	t.Run("container minMainSize mismatch", func(t *testing.T) {
		tree := NewTree()
		item := flexItem{
			check: flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: 40},
		}
		expectLayoutCheckPanic(t, "container minMainSize mismatch", func() {
			tree.verifyFlexContainerMinMainCheck(&item, some(20), 20)
		})
	})

	t.Run("container branch1 mismatch", func(t *testing.T) {
		tree := NewTree()
		item := flexItem{
			check: flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: 50},
		}
		expectLayoutCheckPanic(t, "container branch1 mismatch", func() {
			tree.verifyFlexContainerBranch1Check(&item, none, some(60), 40, 0, 40)
		})
	})

	t.Run("container skip mismatch", func(t *testing.T) {
		tree := NewTree()
		item := flexItem{
			check: flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: 50},
		}
		expectLayoutCheckPanic(t, "container skip mismatch", func() {
			tree.verifyFlexContainerSkipCheck(&item, none, none, 40)
		})
	})

	t.Run("resolve clamp mismatch", func(t *testing.T) {
		tree := NewTree()
		item := flexItem{
			check: flexItemCheck{hasEagerAutoMin: true, eagerAutoMin: 30},
		}
		expectLayoutCheckPanic(t, "resolve clamp mismatch", func() {
			tree.verifyFlexResolveClampCheck(&item, 15, none, 15)
		})
	})

	t.Run("deferred container child has no side effects", func(t *testing.T) {
		tree := NewTree()
		innerLeaf := tree.NewLeaf(DefaultStyle(), wrapMeasure(8, nil))
		innerBoxStyle := DefaultStyle()
		innerBoxStyle.Size.Width = Length(40)
		innerBox := tree.NewNode(innerBoxStyle, innerLeaf)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 100)
		root := tree.NewNode(rootStyle, innerBox)
		avail := definiteAvailable(200, 100)
		mustCompute(t, tree, root, avail, Options{})

		c := &tree.nodes[innerBox].cache
		for i := range cacheSize {
			if c.validEntries&(1<<i) != 0 && c.measureEntries[i].input.availableKind.Width == AvailableMinContent {
				t.Fatalf("L2 layoutcheck leaked MinContent cache entry into innerBox slot %d", i)
			}
		}

		boxGen := tree.nodes[innerBox].cacheGen
		leafGen := tree.nodes[innerLeaf].cacheGen
		writes := tree.layoutWrites
		mustCompute(t, tree, root, avail, Options{})
		if tree.nodes[innerBox].cacheGen != boxGen ||
			tree.nodes[innerLeaf].cacheGen != leafGen ||
			tree.layoutWrites != writes {
			t.Fatalf("L2 layoutcheck mutated tree metadata")
		}
	})
}

func TestLayoutCheckFlexAutoMinDetectsImpureSkippedLeaf(t *testing.T) {
	newImpureMinContentLeaf := func() Leaf {
		var calls int
		return MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				calls++
				return Size[float32]{Width: 20 + float32(calls), Height: 10}
			}
			return Size[float32]{Width: 80, Height: 10}
		})
	}

	t.Run("direct skipped leaf", func(t *testing.T) {
		tree := NewTree()
		leafStyle := DefaultStyle()
		leafStyle.Size.Width = Length(80)
		leaf := tree.NewLeaf(leafStyle, newImpureMinContentLeaf())
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 40)
		root := tree.NewNode(rootStyle, leaf)
		expectLayoutCheckPanic(t, "impure Leaf.Measure", func() {
			_ = tree.Compute(root, definiteAvailable(200, 40), Options{})
		})
	})

	t.Run("descendant inside skipped container", func(t *testing.T) {
		tree := NewTree()
		innerLeafStyle := DefaultStyle()
		innerLeafStyle.Size.Width = Length(60)
		innerLeaf := tree.NewLeaf(innerLeafStyle, newImpureMinContentLeaf())
		innerStyle := DefaultStyle()
		innerStyle.Size.Width = Length(80)
		inner := tree.NewNode(innerStyle, innerLeaf)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 40)
		root := tree.NewNode(rootStyle, inner)
		expectLayoutCheckPanic(t, "impure Leaf.Measure", func() {
			_ = tree.Compute(root, definiteAvailable(200, 40), Options{})
		})
	})
}

func TestLayoutCheckLeafCacheHitPurityPanicResetsActive(t *testing.T) {
	var triggerImpure bool
	var frameCalls int
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		if triggerImpure {
			frameCalls++
			if frameCalls == 2 {
				return Size[float32]{Width: 11, Height: 10}
			}
		}
		return Size[float32]{Width: 10, Height: 10}
	}))
	avail := definiteAvailable(100, 100)
	// First Compute populates the leaf cache cleanly regardless of how many
	// check passes run during the initial frame.
	mustCompute(t, tree, leaf, avail, Options{})
	if !tree.nodes[leaf].cache.finalLayoutEntry.ok {
		t.Fatal("expected cached final layout entry after first Compute")
	}

	// Second Compute hits the cache; verifyCacheHit recomputes (frameCalls=1)
	// and verifyLeafMeasurePurity panics on frameCalls=2 (10 != 11).
	triggerImpure = true
	expectLayoutCheckPanic(t, "leaf cache hit purity panic", func() {
		_ = tree.Compute(leaf, avail, Options{})
	})

	if tree.check.active {
		t.Fatal("tree.check.active remained true after recovered leaf purity panic")
	}

	// Verify differential cache checking still triggers on the same tree.
	triggerImpure = false
	stableLeaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 12))
	root := tree.NewNode(DefaultStyle(), stableLeaf)
	mustCompute(t, tree, root, avail, Options{})
	tree.clearCache(root)
	tree.nodes[stableLeaf].cache.measureEntries[0].content.Width += 1
	expectLayoutCheckPanic(t, "subsequent cache mismatch still detected", func() {
		_ = tree.Compute(root, avail, Options{})
	})

	t.Run("verifyParentSizeNorm leaf purity panic resets active", func(t *testing.T) {
		var checkCalls int
		normTree := NewTree()
		normLeaf := normTree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			if normTree.check.active {
				checkCalls++
				if checkCalls == 2 {
					return Size[float32]{Width: 11, Height: 10}
				}
			}
			return Size[float32]{Width: 10, Height: 10}
		}))
		// First Compute misses cache and enters verifyParentSizeNorm (normalization
		// drops {100, 100} -> {none, none}), where verifyLeafMeasurePurity panics.
		expectLayoutCheckPanic(t, "norm leaf purity panic", func() {
			_ = normTree.Compute(normLeaf, avail, Options{})
		})
		if normTree.check.active {
			t.Fatal("normTree.check.active remained true after recovered verifyParentSizeNorm leaf purity panic")
		}

		// Verify verifyParentSizeNorm still runs and detects mismatches on the same tree.
		s := DefaultStyle()
		s.Size.Width = Percent(50)
		badLeaf := normTree.NewLeaf(s, fixedMeasure(40, 40))
		normTree.nodes[badLeaf].parentSizeDeps &^= parentSizeDepWidth
		expectLayoutCheckPanic(t, "subsequent norm mismatch still detected", func() {
			_ = normTree.Compute(badLeaf, avail, Options{})
		})
	})
}

func TestLayoutCheckParentSizeNormDetectsUnderflaggedDeps(t *testing.T) {
	t.Run("leaf width and height underflagged deps", func(t *testing.T) {
		cases := []struct {
			name string
			edit func(*Style)
		}{
			{"size width", func(s *Style) { s.Size.Width = Percent(50) }},
			{"min width", func(s *Style) { s.MinSize.Width = Percent(80) }},
			{"max width", func(s *Style) { s.MaxSize.Width = Percent(25) }},
			{"padding left", func(s *Style) { s.Padding.Left = Percent(10) }},
			{"padding right", func(s *Style) { s.Padding.Right = Percent(10) }},
			{"padding top", func(s *Style) { s.Padding.Top = Percent(10) }},
			{"padding bottom", func(s *Style) { s.Padding.Bottom = Percent(10) }},
			{"border left", func(s *Style) { s.Border.Left = Percent(10) }},
			{"border right", func(s *Style) { s.Border.Right = Percent(10) }},
			{"border top", func(s *Style) { s.Border.Top = Percent(10) }},
			{"border bottom", func(s *Style) { s.Border.Bottom = Percent(10) }},
			{"size height", func(s *Style) { s.Size.Height = Percent(50) }},
			{"min height", func(s *Style) { s.MinSize.Height = Percent(80) }},
			{"max height", func(s *Style) { s.MaxSize.Height = Percent(25) }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tree := NewTree()
				s := DefaultStyle()
				tc.edit(&s)
				leaf := tree.NewLeaf(s, fixedMeasure(40, 40))
				// Intentionally drop all parentSize dependency bits to verify lie detector.
				tree.nodes[leaf].parentSizeDeps = 0
				in := layoutInput{
					runMode:                    runModeComputeSize,
					sizingMode:                 sizingModeInherentSize,
					axis:                       requestedAxisBoth,
					knownDimensions:            sizeNone,
					knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
					parentSize:                 Size[optF64]{Width: some(100), Height: some(100)},
					availableSpace:             availSizeFromPublic(definiteAvailable(100, 100), 1),
				}
				expectLayoutCheckPanic(t, "leaf "+tc.name, func() {
					_ = tree.computeChildLayout(leaf, in)
				})
				if tree.check.active {
					t.Fatalf("%s: tree.check.active remained true after panic", tc.name)
				}
			})
		}
	})

	t.Run("container size mismatch and flag reset on panic", func(t *testing.T) {
		for _, display := range []struct {
			name string
			mode Display
		}{{"flex", DisplayFlex}, {"grid", DisplayGrid}} {
			t.Run(display.name, func(t *testing.T) {
				tree := NewTree()
				child := tree.NewLeaf(DefaultStyle(), fixedMeasure(10, 10))
				boxStyle := DefaultStyle()
				boxStyle.Display = display.mode
				boxStyle.Size.Width = Percent(50)
				box := tree.NewNode(boxStyle, child)
				tree.nodes[box].parentSizeDeps &^= parentSizeDepWidth

				expectLayoutCheckPanic(t, display.name+" container underflagged", func() {
					_ = tree.Compute(box, definiteAvailable(200, 100), Options{})
				})
				if tree.check.active {
					t.Fatal("tree.check.active remained true after container norm panic")
				}
				if tree.check.scratch != nil && tree.check.scratch.check.forceRawParentSize {
					t.Fatal("scratch.check.forceRawParentSize remained true after container norm panic")
				}
			})
		}
	})

	t.Run("container descendant unrounded layout mismatch", func(t *testing.T) {
		tree := NewTree()
		child := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 10))
		boxStyle := DefaultStyle()
		// Border.Left keeps the container's own output (size, overflow, baseline)
		// bit-identical while shifting child.unrounded.location.X, so only
		// verifyDescendantLayouts catches the mismatch.
		boxStyle.Size = lengthSize(100, 50)
		boxStyle.Border.Left = Percent(10)
		box := tree.NewNode(boxStyle, child)
		tree.nodes[box].parentSizeDeps &^= parentSizeDepWidth

		in := layoutInput{
			runMode:                    runModePerformLayout,
			sizingMode:                 sizingModeInherentSize,
			axis:                       requestedAxisBoth,
			knownDimensions:            sizeNone,
			knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
			parentSize:                 Size[optF64]{Width: some(200), Height: some(100)},
			availableSpace:             availSizeFromPublic(definiteAvailable(200, 100), 1),
		}
		expectLayoutCheckPanicContaining(t, "container descendant unrounded", "descendant", func() {
			_ = tree.computeChildLayout(box, in)
		})
		if tree.check.active || (tree.check.scratch != nil && tree.check.scratch.check.forceRawParentSize) {
			t.Fatal("layoutcheck flags remained true after descendant norm panic")
		}
	})

	t.Run("cache hit path catches underflagged dep", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size.Height = Percent(50)
		leaf := tree.NewLeaf(s, fixedMeasure(20, 10))
		tree.nodes[leaf].parentSizeDeps &^= parentSizeDepHeight

		// First populate cache with parentSize.Height = none (no normalization triggered).
		in := layoutInput{
			runMode:                    runModeComputeSize,
			sizingMode:                 sizingModeInherentSize,
			axis:                       requestedAxisBoth,
			knownDimensions:            sizeNone,
			knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
			parentSize:                 sizeNone,
			availableSpace:             availSizeFromPublic(definiteAvailable(100, 100), 1),
		}
		_ = tree.computeChildLayout(leaf, in)

		// Second call passes definite parentSize.Height, which normalizes to none and hits cache;
		// verifyParentSizeNorm on the hit branch must still catch the mismatch.
		in.parentSize.Height = some(80)
		expectLayoutCheckPanic(t, "cache hit norm mismatch", func() {
			_ = tree.computeChildLayout(leaf, in)
		})
	})

	t.Run("container norm verification has no side effects", func(t *testing.T) {
		tree := NewTree()
		innerLeaf := tree.NewLeaf(DefaultStyle(), wrapMeasure(6, nil))
		pctStyle := DefaultStyle()
		pctStyle.Size = Size[Dimension]{Width: Percent(50), Height: Length(40)}
		pctChild := tree.NewNode(pctStyle, innerLeaf)
		fixedBox := tree.NewNode(DefaultStyle(), pctChild)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 100)
		root := tree.NewNode(rootStyle, fixedBox)
		avail := definiteAvailable(200, 100)
		mustCompute(t, tree, root, avail, Options{})

		boxGen := tree.nodes[fixedBox].cacheGen
		pctGen := tree.nodes[pctChild].cacheGen
		writes := tree.layoutWrites
		mustCompute(t, tree, root, avail, Options{})
		if tree.nodes[fixedBox].cacheGen != boxGen ||
			tree.nodes[pctChild].cacheGen != pctGen ||
			tree.layoutWrites != writes {
			t.Fatal("L3a layoutcheck mutated tree metadata")
		}
		if tree.check.active || (tree.check.scratch != nil && tree.check.scratch.check.forceRawParentSize) {
			t.Fatal("L3a layoutcheck left check flags set")
		}
	})
}

type badSizingLeaf struct {
	sizing LeafSizing
	fn     func(known Size[float32], available Size[AvailableSpace]) Size[float32]
}

func (l *badSizingLeaf) Sizing() LeafSizing { return l.sizing }
func (l *badSizingLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	return l.fn(known, available)
}
func (*badSizingLeaf) Baselines(Size[float32]) LeafBaselines { return LeafBaselines{} }

func TestLayoutCheckLeafSizingCanonical(t *testing.T) {
	t.Run("valid canonical leaves pass without side effects", func(t *testing.T) {
		tree := NewTree()
		cLeaf := &badSizingLeaf{
			sizing: LeafSizingConstant,
			fn: func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
				w, h := float32(40), float32(12)
				if known.Width == known.Width {
					w = known.Width
				}
				if known.Height == known.Height {
					h = known.Height
				}
				return Size[float32]{Width: w, Height: h}
			},
		}
		hLeaf := &badSizingLeaf{
			sizing: LeafSizingHeightForWidth,
			fn: func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
				w := float32(100)
				switch {
				case known.Width == known.Width:
					w = known.Width
				case avail.Width.Kind == AvailableDefinite:
					w = min(w, avail.Width.Value)
				case avail.Width.Kind == AvailableMinContent:
					w = 20
				}
				outW := float32(100)
				if known.Width == known.Width {
					outW = known.Width
				}
				outH := float32(20)
				if w < 100 {
					outH = 40
				}
				if known.Height == known.Height {
					outH = known.Height
				}
				return Size[float32]{Width: outW, Height: outH}
			},
		}
		cNode := tree.NewLeaf(DefaultStyle(), cLeaf)
		hStyle := DefaultStyle()
		hStyle.Size.Width = Length(60)
		hNode := tree.NewLeaf(hStyle, hLeaf)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(120, 80)
		root := tree.NewNode(rootStyle, cNode, hNode)

		avail := definiteAvailable(120, 80)
		mustCompute(t, tree, root, avail, Options{})
		// Recompute to exercise cache hits as well.
		mustCompute(t, tree, root, avail, Options{})
		if tree.check.active || tree.check.purityActive {
			t.Fatalf("check flags leaked: active=%v purityActive=%v", tree.check.active, tree.check.purityActive)
		}
	})

	t.Run("constant reads available width on miss", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingConstant,
			fn: func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
				if avail.Width.Kind == AvailableDefinite {
					return Size[float32]{Width: avail.Width.Value, Height: 10}
				}
				return Size[float32]{Width: 50, Height: 10}
			},
		})
		expectLayoutCheckPanic(t, "constant reads available width on miss", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, availSizeFromPublic(definiteAvailable(30, 20), 1))
		})
		if tree.check.active || tree.check.purityActive {
			t.Fatalf("check flags leaked after panic")
		}
	})

	t.Run("constant reads available width on hit", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingConstant,
			fn: func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
				if avail.Width.Kind == AvailableMinContent {
					return Size[float32]{Width: 15, Height: 10}
				}
				return Size[float32]{Width: 50, Height: 10}
			},
		})
		// First call happens to match canonical MaxContent×MaxContent.
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		// Second call hits canonical cache with MinContent width, triggering mismatch.
		expectLayoutCheckPanic(t, "constant reads available width on hit", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, Size[availableSpace64]{Width: minContent64(), Height: minContent64()})
		})
		if tree.check.active || tree.check.purityActive {
			t.Fatalf("check flags leaked after panic")
		}
	})

	t.Run("constant reads available height", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingConstant,
			fn: func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
				if avail.Height.Kind == AvailableDefinite {
					return Size[float32]{Width: 20, Height: avail.Height.Value}
				}
				return Size[float32]{Width: 20, Height: 10}
			},
		})
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		expectLayoutCheckPanic(t, "constant reads available height", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, Size[availableSpace64]{Width: maxContent64(), Height: definite64(99)})
		})
	})

	t.Run("constant alters height on known width", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingConstant,
			fn: func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
				if known.Width == known.Width {
					return Size[float32]{Width: known.Width, Height: 99}
				}
				return Size[float32]{Width: 20, Height: 10}
			},
		})
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		expectLayoutCheckPanic(t, "constant alters height on known width", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], Size[optF64]{Width: some(20), Height: none}, maxContentSize64)
		})
	})

	t.Run("height-for-width reads available height", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingHeightForWidth,
			fn: func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
				if avail.Height.Kind == AvailableMinContent {
					return Size[float32]{Width: 40, Height: 33}
				}
				return Size[float32]{Width: 40, Height: 10}
			},
		})
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, Size[availableSpace64]{Width: definite64(40), Height: maxContent64()})
		expectLayoutCheckPanic(t, "height-for-width reads available height", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, Size[availableSpace64]{Width: definite64(40), Height: minContent64()})
		})
	})

	t.Run("height-for-width reads non-definite available value on miss", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingHeightForWidth,
			fn: func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
				if avail.Width.Kind == AvailableMinContent && avail.Width.Value != 0 {
					return Size[float32]{Width: 40 + avail.Width.Value, Height: 10}
				}
				return Size[float32]{Width: 40, Height: 10}
			},
		})
		expectLayoutCheckPanic(t, "height-for-width reads non-definite available value on miss", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, Size[availableSpace64]{
				Width:  availableSpace64{Kind: AvailableMinContent, Value: 19},
				Height: maxContent64(),
			})
		})
	})

	t.Run("height-for-width disagrees on known width vs definite available", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingHeightForWidth,
			fn: func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
				if known.Width == known.Width {
					return Size[float32]{Width: known.Width, Height: 55}
				}
				return Size[float32]{Width: 40, Height: 10}
			},
		})
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, Size[availableSpace64]{Width: definite64(40), Height: maxContent64()})
		expectLayoutCheckPanic(t, "height-for-width disagrees on known width", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], Size[optF64]{Width: some(40), Height: none}, maxContentSize64)
		})
	})

	t.Run("height-for-width alters width on known height", func(t *testing.T) {
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingHeightForWidth,
			fn: func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
				if known.Height == known.Height {
					return Size[float32]{Width: 77, Height: known.Height}
				}
				return Size[float32]{Width: 40, Height: 10}
			},
		})
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		expectLayoutCheckPanic(t, "height-for-width alters width on known height", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], Size[optF64]{Width: none, Height: some(10)}, maxContentSize64)
		})
	})

	t.Run("canonical hit keeps purity check active and resets flags", func(t *testing.T) {
		var calls int
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), &badSizingLeaf{
			sizing: LeafSizingConstant,
			fn: func(Size[float32], Size[AvailableSpace]) Size[float32] {
				calls++
				// Call 1 (miss) and 2 (miss purity) return 10; call 3 (hit re-check)
				// returns 10; call 4 (hit purity re-check) flips to 11.
				if calls >= 4 {
					return Size[float32]{Width: 11, Height: 10}
				}
				return Size[float32]{Width: 10, Height: 10}
			},
		})
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		expectLayoutCheckPanic(t, "canonical hit impure", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, availSizeFromPublic(definiteAvailable(50, 50), 1))
		})
		if tree.check.active || tree.check.purityActive {
			t.Fatalf("check flags leaked after canonical hit purity panic: active=%v purity=%v", tree.check.active, tree.check.purityActive)
		}
	})

	t.Run("general memo hit detects mismatch and impurity", func(t *testing.T) {
		var calls int
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			calls++
			if calls >= 3 {
				return Size[float32]{Width: 99, Height: 10}
			}
			return Size[float32]{Width: 20, Height: 10}
		}))
		tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		expectLayoutCheckPanic(t, "general leaf memo hit mismatch", func() {
			tree.measureLeaf(leaf, &tree.nodes[leaf], sizeNone, maxContentSize64)
		})
		if tree.check.active || tree.check.purityActive {
			t.Fatalf("check flags leaked after general hit panic: active=%v purity=%v", tree.check.active, tree.check.purityActive)
		}
	})
}

func TestLayoutCheckBaselineQuery(t *testing.T) {
	tree := NewTree()
	box := tree.NewNode(DefaultStyle(), tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 15)))
	query := func() {
		tree.layoutChild(runModeBaseline, box, sizeNone, sizeNone, maxContentSize64, sizingModeInherentSize, 0)
	}
	query()
	m := &tree.baselines.memo
	m.entries[m.heads[box]-1].first = some(99)
	expectLayoutCheckPanicContaining(t, "baseline hit", "baseline projection mismatch", query)
	if tree.check.queryDepth != 0 || tree.check.active {
		t.Fatal("query or verification guard leaked after failed verification")
	}
	tree.beginQuery()
	defer tree.endQuery()
	expectLayoutCheckPanicContaining(t, "write even if identical", "geometry write", func() {
		tree.setUnroundedLayout(box, &tree.nodes[box].unrounded, tree.physEnd(box))
	})
}

func TestLayoutCheckBaselineWithoutMemo(t *testing.T) {
	for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionRowReverse, FlexDirectionColumn, FlexDirectionColumnReverse} {
		build := func(disable bool) *Tree {
			tree := NewTree()
			tree.check.noBaselineMemo = disable
			s := DefaultStyle()
			s.FlexDirection, s.FlexWrap, s.Direction = dir, FlexWrapReverse, DirectionRTL
			s.AlignItems = AlignItemsBaseline
			s.Size = lengthSize(55, 27)
			s.Padding.Top = Percent(5)
			var kids []NodeID
			for i := range 4 {
				kids = append(kids, tree.NewLeaf(DefaultStyle(), &coldText{natural: 30, lineHeight: float32(11 + i)}))
			}
			row := tree.NewNode(s, kids...)
			g := DefaultStyle()
			g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
			g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(55)), GridTemplateSingle(TrackLength(45)))
			root := tree.NewNode(g, row, tree.NewLeaf(DefaultStyle(), fixedMeasure(25, 20)))
			mustCompute(t, tree, root, definiteAvailable(120, 80), Options{RoundingScale: 1.25})
			return tree
		}
		cached, ref := build(false), build(true)
		if len(cached.baselines.memo.entries) == 0 || len(ref.baselines.memo.entries) != 0 {
			t.Fatal("wrong reference mode")
		}
		for i := range cached.nodes {
			a, b := &cached.nodes[i], &ref.nodes[i]
			if !nodeLayout64BitEq(&a.unrounded, &b.unrounded) || !nodeLayoutBitEq(&a.final, &b.final) ||
				!optBitEq(a.cache.finalLayoutEntry.firstBaseline, b.cache.finalLayoutEntry.firstBaseline) {
				t.Fatalf("baseline memo changed node %d in direction %v", i, dir)
			}
		}
	}
}
