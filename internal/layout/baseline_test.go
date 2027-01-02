package layout

import (
	"math"
	"slices"
	"testing"
)

// The percentage column first asks A at 80 and then resolves to B at 60.
// B never changes. A must be replayed even after a memo hit re-registered it
// under a new parent generation.
func TestBaselineReplayTrackOnlyChange(t *testing.T) {
	tree := NewTree()
	var a LeafBaselines
	style := DefaultStyle()
	style.Size.Height = Length(20)
	child := tree.NewLeaf(style, &testBaselineLeaf{
		measure: fixedMeasure(80, 20),
		baselines: func(size Size[float32]) LeafBaselines {
			if size.Width == 80 {
				return a
			}
			return LeafBaselines{HasFirst: true, First: 12}
		},
	})
	grid := DefaultStyle()
	grid.Display, grid.AlignItems = DisplayGrid, AlignItemsBaseline
	grid.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackPercent(50)), GridTemplateSingle(TrackLength(40)))
	style.Size.Width = Length(40)
	root := tree.NewNode(grid, child, tree.NewNode(style))
	for _, value := range []LeafBaselines{{First: 10, HasFirst: true}, {First: 15, HasFirst: true}, {}, {First: 20, HasFirst: true}, {First: 10, HasFirst: true}, {First: 10, HasFirst: true}} {
		// An intervening warm frame can ask just B. It must not forget A.
		if b := tree.nodes[child].cache.finalLayoutEntry; b.ok {
			mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1.25})
			in := b.input.unpack()
			in.runMode = runModeBaseline
			tree.computeChildLayout(child, in)
		}
		gen := tree.nodes[root].cacheGen
		changed := a != value
		a = value
		tree.MarkDirty(child)
		compareFreshLayout(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1.25})
		if (tree.nodes[root].cacheGen != gen) != changed {
			t.Fatalf("wrong parent invalidation for A=%+v (changed=%v)", a, changed)
		}
		if b := tree.nodes[child].cache.finalLayoutEntry; !b.ok || b.firstBaseline != some(15) || b.size.Width != 75 {
			t.Fatalf("B changed: %+v", b)
		}
		// Only B determines final positioning, even when the first
		// contribution changes which invalidations reach the parent.
		wantY := float64(10)
		if got := tree.nodes[child].unrounded.location.Y; got != wantY {
			t.Fatalf("A=%+v: y=%v, want %v", a, got, wantY)
		}
	}
}

// Prime visible geometry, then query a different width, including children
// that would now be hidden, folded or positioned out of flow.
func TestBaselineQueryIsolation(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), &coldText{natural: 35, lineHeight: 18})
	fold := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(55), Length(20)), leaf)
	fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(20)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(15), Length(20)))
	bar := tree.NewNode(toolbarContainerStyle(Auto(), Length(25)), fixed, fold, more)
	hiddenStyle := DefaultStyle()
	hiddenStyle.Size = lengthSize(30, 12)
	hidden := tree.NewNode(hiddenStyle, tree.NewNode(hiddenStyle))
	absoluteStyle := hiddenStyle
	absoluteStyle.Position = PositionAbsolute
	abs := tree.NewNode(absoluteStyle)
	grid := DefaultStyle()
	grid.Display, grid.AlignItems = DisplayGrid, AlignItemsBaseline
	grid.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)), GridTemplateSingle(TrackLength(15)))
	cell := DefaultStyle()
	cell.GridRow.End = GridPlacementSpan(2)
	cell.Margin.Top = Auto()
	root := tree.NewNode(grid, bar, tree.NewNode(cell), abs, hidden, tree.NewNode(DefaultStyle()))
	opts := Options{RoundingScale: 1.5}
	mustCompute(t, tree, root, definiteAvailable(240, 80), opts)
	hiddenStyle.Display = DisplayNone
	tree.SetStyle(hidden, hiddenStyle)
	before := slices.Clone(tree.nodes)
	writes := tree.layoutWrites
	for _, mode := range []runMode{runModeComputeSize, runModeBaseline} {
		tree.layoutChild(mode, root, sizeNone, sizeNone, availSizeFromPublic(definiteAvailable(70, 50), 1), sizingModeInherentSize, 0)
		tree.layoutChild(mode, bar, optSize(Size[float64]{Width: 60, Height: 20}), sizeNone, maxContentSize64, sizingModeInherentSize, 0)
		out := tree.layoutChild(mode, hidden, sizeNone, sizeNone, maxContentSize64, sizingModeInherentSize, 0)
		if out.size != (Size[float64]{}) || out.firstBaseline.isSome() {
			t.Fatalf("hidden query returned %+v", out)
		}
	}
	if writes != tree.layoutWrites {
		t.Fatal("query committed geometry")
	}
	for i, old := range before {
		n := &tree.nodes[i]
		if !nodeLayout64BitEq(&n.unrounded, &old.unrounded) || !nodeLayoutBitEq(&n.final, &old.final) ||
			n.unroundedCollapsed != old.unroundedCollapsed || n.collapsed != old.collapsed ||
			n.layoutChanged != old.layoutChanged || n.subtreeChanged != old.subtreeChanged || n.changed != old.changed {
			t.Fatalf("query changed node %d", i)
		}
	}
	compareFreshLayout(t, tree, root, definiteAvailable(240, 80), opts)
	tree.SetStyle(hidden, DefaultStyle())
	compareFreshLayout(t, tree, root, definiteAvailable(240, 80), opts)
}

func TestBaselineKeysAndLifetime(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(10, 20))
	parent := tree.NewNode(DefaultStyle(), leaf)
	in := layoutInput{runMode: runModeBaseline, sizingMode: sizingModeContentSize, axis: requestedAxisBoth,
		knownDimensions: sizeNone, parentSize: sizeNone, availableSpace: maxContentSize64}
	for _, av := range []availableSpace64{maxContent64(), minContent64(), definite64(0), definite64(math.Float64frombits(1 << 63))} {
		in.availableSpace.Width = av
		for _, sizing := range []sizingMode{sizingModeContentSize, sizingModeInherentSize} {
			in.sizingMode = sizing
			for range 2 {
				tree.computeChildLayout(leaf, in)
			}
		}
	}
	in.knownDimensions.Width = some(10)
	tree.computeChildLayout(leaf, in)
	in.knownDimensionsAreDefinite.Width = true
	tree.computeChildLayout(leaf, in)
	b := tree.baselines
	if len(b.memo.entries) != 10 || len(b.deps.entries) != 10 || tree.nodes[leaf].cache.nonEmpty {
		t.Fatalf("memo=%d deps=%d cache=%v", len(b.memo.entries), len(b.deps.entries), tree.nodes[leaf].cache.nonEmpty)
	}
	next := tree.NewNode(DefaultStyle())
	tree.SetChildren(next, leaf)
	if b.deps.heads[leaf] != 0 || len(tree.childIDs(parent)) != 0 {
		t.Fatal("old parent kept dependencies")
	}
	tree.computeChildLayout(leaf, in)
	if b.deps.heads[leaf] == 0 {
		t.Fatal("memo hit lost new parent dependency")
	}
	tree.Remove(leaf)
	if tree.NewNode(DefaultStyle()) != leaf || b.deps.heads[leaf] != 0 || b.memo.heads[leaf] != 0 {
		t.Fatal("reused handle kept dependencies")
	}
	tree.InvalidateAll()
	if len(b.memo.entries)+len(b.deps.entries) != 0 {
		t.Fatal("full invalidation kept summaries")
	}
	tree.computeChildLayout(next, in)
	tree.Reset()
	if len(b.memo.entries)+len(b.deps.entries) != 0 {
		t.Fatal("reset kept summaries")
	}
}

// Replacing one of the parent's questions can discard dependencies even
// without advancing its generation. Unverifiable children must propagate.
func TestBaselineDependencyEviction(t *testing.T) {
	tree := NewTree()
	style := DefaultStyle()
	style.AlignItems = AlignItemsBaseline
	a := tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 10))
	b := tree.NewLeaf(DefaultStyle(), fixedMeasure(25, 15))
	root := tree.NewNode(style, a, b)
	available := definiteAvailable(130, 30)
	mustCompute(t, tree, root, available, Options{})
	gen := tree.nodes[root].cacheGen
	if tree.baselines.deps.heads[a] == 0 {
		t.Fatal("expected a baseline dependency")
	}
	// A sizing mode change clears the ordinary slots inside cache.store.
	tree.measureChildSizeBoth(root, sizeNone, sizeNone, maxContentSize64, sizingModeContentSize, 0)
	if tree.nodes[a].evictedGen != gen || tree.baselines.deps.heads[a] != 0 {
		t.Fatal("lost dependency did not force propagation")
	}
	tree.MarkDirty(a)
	compareFreshLayout(t, tree, root, available, Options{})
	if tree.nodes[root].cacheGen == gen {
		t.Fatal("parent reused an unverifiable answer")
	}

	// Exercise repeated generation changes without a full-tree reset.
	peak := len(tree.baselines.deps.entries)
	for i := range 50 {
		style.Size.Width = Length(float32(80 + i))
		tree.SetStyle(root, style)
		mustCompute(t, tree, root, available, Options{})
		if len(tree.baselines.deps.entries) > peak {
			t.Fatal("retained obsolete generations")
		}
	}
}

// The outer track query changes on every frame, but the inner grid's
// committed area and cache generation stay fixed. Retiring the outer query
// must also retire the obsolete percentage constraints on its grandchild.
func TestBaselineRetireNestedDependencies(t *testing.T) {
	tree := NewTree()
	grid := func(w1, w2 float32) Style {
		s := DefaultStyle()
		s.Display, s.AlignItems = DisplayGrid, AlignItemsBaseline
		s.Size.Height = Length(20)
		s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(w1)), GridTemplateSingle(TrackLength(w2)))
		s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(20)))
		return s
	}
	fixed := DefaultStyle()
	fixed.Size = lengthSize(20, 20)
	pct, inner, outer := fixed, grid(50, 50), grid(200, 20)
	pct.Size.Width, inner.Size.Width = Percent(50), Percent(50)
	inner.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackPercent(50)), GridTemplateSingle(TrackLength(50)))
	child := tree.NewLeaf(pct, fixedMeasure(25, 20))
	parent := tree.NewNode(inner, child, tree.NewNode(fixed))
	root := tree.NewNode(outer, parent, tree.NewNode(fixed))
	var gen uint32
	var peak int
	for i := range 50 {
		outer.Size.Width = Length(float32(400 + i))
		tree.SetStyle(root, outer)
		mustCompute(t, tree, root, definiteAvailable(500, 30), Options{})
		// Fixed tracks do not ask provisional questions themselves. Model
		// an additional parent query at a different percentage basis.
		tree.layoutChild(runModeBaseline, parent, sizeNone, optSize(Size[float64]{Width: float64(400 + i), Height: 20}), maxContentSize64, sizingModeInherentSize, 0)
		d := &tree.baselines.deps
		if d.heads[child] == 0 {
			t.Fatal("expected a percentage baseline question")
		}
		if i == 0 {
			gen, peak = tree.nodes[parent].cacheGen, len(d.entries)
		} else if tree.nodes[parent].cacheGen != gen || len(d.entries) > peak {
			t.Fatalf("frame %d: generation %d (want %d), entries %d (initial %d)", i, tree.nodes[parent].cacheGen, gen, len(d.entries), peak)
		}
	}
	tree.MarkDirty(child)
	compareFreshLayout(t, tree, root, definiteAvailable(500, 30), Options{})
	if tree.nodes[parent].cacheGen == gen {
		t.Fatal("lost child dependencies did not propagate")
	}
}

// A matching summary can supply the scalar baseline only. The final pass
// must still measure the content for overflow and store its own result.
func TestBaselineLeafReuse(t *testing.T) {
	for _, hasFirst := range []bool{true, false} {
		tree := NewTree()
		first := float32(8)
		probe := &testBaselineLeaf{measure: fixedMeasure(75, 30), baselines: func(content Size[float32]) LeafBaselines {
			if content != (Size[float32]{Width: 40, Height: 20}) {
				t.Fatalf("content = %v", content)
			}
			return LeafBaselines{HasFirst: hasFirst, First: first}
		}}
		style := DefaultStyle()
		style.Size = lengthSize(40, 20)
		id := tree.NewLeaf(style, probe)
		in := layoutInput{runMode: runModeBaseline, sizingMode: sizingModeContentSize, axis: requestedAxisBoth, knownDimensions: optSize(Size[float64]{Width: 40, Height: 20}), parentSize: sizeNone, availableSpace: maxContentSize64}
		summary := tree.computeChildLayout(id, in)
		calls := probe.baselineCalls
		in.runMode = runModePerformLayout
		final := tree.computeChildLayout(id, in)
		if !layoutCheckEnabled && probe.baselineCalls != calls {
			t.Fatal("matching leaf baseline computed twice")
		}
		if !optBitEq(summary.firstBaseline, final.firstBaseline) || final.firstBaseline.isSome() != hasFirst || final.scrollableOverflowRect.Right != 75 || final.scrollableOverflowRect.Bottom != 30 || !tree.nodes[id].cache.finalLayoutEntry.ok {
			t.Fatalf("summary %+v, final %+v", summary, final)
		}
		// Same border box, different exact input.
		in.availableSpace.Width = minContent64()
		calls = probe.baselineCalls
		tree.computeChildLayout(id, in)
		if probe.baselineCalls == calls {
			t.Fatal("reused baseline for a different key")
		}
		// Change just the answer between frames.
		first = 11
		tree.MarkDirty(id)
		mustCompute(t, tree, id, definiteAvailable(40, 20), Options{})
		if len(tree.baselines.memo.entries) != 0 {
			t.Fatal("memo survived Compute")
		}
		if got := tree.nodes[id].cache.finalLayoutEntry.firstBaseline; got.isSome() != hasFirst || hasFirst && got != some(float64(first)) {
			t.Fatalf("stale baseline %v", got)
		}
	}
}

// A scrollbar wider than the grid can leave a negative inner size. The
// summary must apply the full height clamp even with two resolved axes.
func TestBaselineLeafNegativeParentSize(t *testing.T) {
	tree := NewTree()
	style := DefaultStyle()
	style.Size.Width, style.Size.Height = Length(1), Percent(100)
	style.Padding.Top = Percent(100)
	id := tree.NewLeaf(style, &coldText{natural: 10, lineHeight: 20})
	parent := optSize(Size[float64]{Width: -10, Height: -10})
	summary := tree.layoutChild(runModeBaseline, id, sizeNone, parent, maxContentSize64, sizingModeInherentSize, 0)
	final := tree.layoutChild(runModePerformLayout, id, sizeNone, parent, maxContentSize64, sizingModeInherentSize, 0)
	if !size64BitEq(summary.size, final.size) || !optBitEq(summary.firstBaseline, final.firstBaseline) || !f64BitEq(final.size.Height, 0) {
		t.Fatalf("summary %+v, final %+v", summary, final)
	}
}

// Available space distinguishes intrinsic passes until an axis has a
// definite known size. Check both lookup directions against the cache key.
func TestBaselineAvailableSpaceKeys(t *testing.T) {
	for _, width := range []bool{true, false} {
		var cases []layoutInput
		for _, known := range []optF64{none, some(20)} {
			for _, definite := range []bool{false, true} {
				for _, space := range []availableSpace64{maxContent64(), minContent64(), definite64(20), definite64(21)} {
					in := layoutInput{runMode: runModeBaseline, axis: requestedAxisBoth, knownDimensions: sizeNone, parentSize: sizeNone, availableSpace: maxContentSize64}
					if width {
						in.knownDimensions.Width, in.knownDimensionsAreDefinite.Width, in.availableSpace.Width = known, definite, space
					} else {
						in.knownDimensions.Height, in.knownDimensionsAreDefinite.Height, in.availableSpace.Height = known, definite, space
					}
					cases = append(cases, in)
				}
			}
		}
		var list baselineList
		for _, stored := range cases {
			list.reset()
			list.add(0, 1, baselineEntry{input: packInput(&stored)})
			for _, query := range cases {
				want := cacheKeyFrom(&stored) == cacheKeyFrom(&query)
				if got := list.find(0, &query) != nil; got != want {
					t.Fatalf("stored %+v, query %+v: match=%v, want %v", stored, query, got, want)
				}
			}
		}
	}
}
