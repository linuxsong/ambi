package layout

import (
	"math"
	"testing"
)

func TestObserveConstraintsBookkeeping(t *testing.T) {
	tree := NewTree()
	tree.ObserveConstraints(NodeID(999), true)
	tree.ObserveConstraints(NodeID(999), false)
	if tree.ObservedConstraints(NodeID(999)).Active || tree.err != nil {
		t.Fatalf("invalid id: %+v, err %v", tree.ObservedConstraints(NodeID(999)), tree.err)
	}
	if tree.observedConstraints != nil || tree.observedSubtree != nil {
		t.Fatal("maps allocated without an observed node")
	}

	expectCounts := func(step string, want map[NodeID]int) {
		t.Helper()
		if len(tree.observedSubtree) != len(want) {
			t.Fatalf("%s: counts %v, want %v", step, tree.observedSubtree, want)
		}
		for id, count := range want {
			if tree.observedSubtree[id] != count {
				t.Fatalf("%s: counts %v, want %v", step, tree.observedSubtree, want)
			}
		}
	}
	observed := tree.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid }))
	middle := tree.NewNode(DefaultStyle(), observed)
	root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(300, 200) }), middle)
	available := Size[AvailableSpace]{Width: Definite(300), Height: Definite(200)}

	tree.ObserveConstraints(observed, true)
	tree.ObserveConstraints(observed, true)
	expectCounts("observed twice", map[NodeID]int{observed: 1, middle: 1, root: 1})
	tree.SetChildren(middle)
	expectCounts("detached", map[NodeID]int{observed: 1})
	tree.SetChildren(root, middle, observed)
	expectCounts("moved", map[NodeID]int{observed: 1, root: 1})
	tree.ObserveConstraints(observed, false)
	tree.ObserveConstraints(observed, false)
	expectCounts("stopped", nil)

	tree.ObserveConstraints(observed, true)
	mustComputeObs(t, tree, root, available)
	if !tree.ObservedConstraints(observed).Active {
		t.Fatal("inactive after layout")
	}
	tree.InvalidateAll()
	if tree.ObservedConstraints(observed).Active {
		t.Fatal("active after InvalidateAll")
	}
	tree.Remove(observed)
	expectCounts("removed", nil)
	tree.ObserveConstraints(observed, true)
	if len(tree.observedConstraints) != 0 || tree.ObservedConstraints(observed).Active {
		t.Fatal("removed node is observed")
	}
	tree.ObserveConstraints(middle, true)
	tree.Reset()
	if len(tree.observedConstraints) != 0 || len(tree.observedSubtree) != 0 {
		t.Fatal("observed nodes survive Reset")
	}
}

func TestConstraintsFollowResizeAndNewObserver(t *testing.T) {
	fill := func(s *Style) { s.FlexGrow, s.FlexBasis = 1, Length(0) }
	tree := NewTree()
	first, leaf := observedBox(tree, fixedLeaf{w: 40, h: 20}, fill)
	second := tree.NewNode(mkStyle(func(s *Style) {
		s.Display = DisplayGrid
		fill(s)
	}))
	root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(400, 200) }), first)
	mustComputeObs(t, tree, root, maxContentAvailable())
	assertObs(t, "initial", tree.ObservedConstraints(first), 400, 400, 200, 200, true)

	tree.SetLeaf(leaf, fixedLeaf{w: 60, h: 30})
	tree.MarkDirty(leaf)
	mustComputeObs(t, tree, root, maxContentAvailable())
	assertObs(t, "new content", tree.ObservedConstraints(first), 400, 400, 200, 200, true)

	tree.SetStyle(root, mkStyle(func(s *Style) { s.Size = lengthSize(520, 260) }))
	mustComputeObs(t, tree, root, maxContentAvailable())
	assertObs(t, "resized", tree.ObservedConstraints(first), 520, 520, 260, 260, true)

	tree.SetChildren(root, first, second)
	mustComputeObs(t, tree, root, maxContentAvailable())
	tree.ObserveConstraints(second, true)
	mustComputeObs(t, tree, root, maxContentAvailable())
	assertObs(t, "first half", tree.ObservedConstraints(first), 260, 260, 260, 260, true)
	assertObs(t, "observed after layout", tree.ObservedConstraints(second), 260, 260, 260, 260, true)
}

type countingLeaf struct {
	fixedLeaf
	measures *int
}

func (leaf countingLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	*leaf.measures++
	return leaf.fixedLeaf.Measure(known, available)
}

func TestObservedContentChangeKeepsSiblings(t *testing.T) {
	tree := NewTree()
	measures := 0
	sibling := tree.NewLeaf(mkStyle(func(s *Style) { s.Size, s.FlexShrink = lengthSize(120, 160), 0 }),
		countingLeaf{fixedLeaf{w: 120, h: 160}, &measures})
	observed, leaf := observedBox(tree, fixedLeaf{w: 40, h: 20}, func(s *Style) { s.FlexGrow, s.FlexBasis = 1, Length(0) })
	root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(400, 160) }), sibling, observed)
	mustComputeObs(t, tree, root, maxContentAvailable())
	assertObs(t, "initial", tree.ObservedConstraints(observed), 280, 280, 160, 160, true)

	before := measures
	tree.SetLeaf(leaf, fixedLeaf{w: 90, h: 35})
	tree.MarkDirty(leaf)
	mustComputeObs(t, tree, root, maxContentAvailable())
	if !layoutCheckEnabled && measures != before {
		t.Fatalf("sibling measured %d more times", measures-before)
	}
	assertObs(t, "new content", tree.ObservedConstraints(observed), 280, 280, 160, 160, true)
}

func TestConstraintsOfHiddenNodes(t *testing.T) {
	tree := NewTree()
	item := func(width float32, priority int32, child ...NodeID) NodeID {
		return tree.NewNode(mkStyle(func(s *Style) {
			s.Size, s.FlexShrink = lengthSize(width, 40), 0
			s.ToolbarItemKind, s.ToolbarPriority = ToolbarItemCollapsible, priority
		}), child...)
	}
	nested := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(60, 30) }))
	kept, collapsed, wrapper := item(90, 10), item(80, 2), item(80, 1, nested)
	none := tree.NewNode(mkStyle(func(s *Style) { s.Display = DisplayNone }))
	toolbar := func(width float32) Style {
		return mkStyle(func(s *Style) { s.Size, s.ToolbarOverflow = lengthSize(width, 40), true })
	}
	root := tree.NewNode(toolbar(120), kept, collapsed, wrapper, none)
	for _, id := range []NodeID{kept, collapsed, nested, none} {
		tree.ObserveConstraints(id, true)
	}
	for _, width := range []float32{120, 320, 120} {
		tree.SetStyle(root, toolbar(width))
		mustComputeObs(t, tree, root, maxContentAvailable())
		shown := width == 320
		assertObs(t, "kept", tree.ObservedConstraints(kept), 90, 90, 40, 40, true)
		assertObs(t, "collapsed", tree.ObservedConstraints(collapsed), 80, 80, 40, 40, shown)
		assertObs(t, "inside a collapsed item", tree.ObservedConstraints(nested), 60, 60, 30, 30, shown)
		assertObs(t, "display none", tree.ObservedConstraints(none), 0, 0, 0, 0, false)
	}
}

// Constraints are the exact logical size, not the one rounded to pixels.
func TestConstraintsAreNotRounded(t *testing.T) {
	for _, scale := range []float32{0, 1, 1.25, 1.5, 2} {
		tree := NewTree()
		observed := tree.NewNode(mkStyle(func(s *Style) {
			s.Size, s.FlexShrink = lengthSize(120, 60), 0
			s.Padding = Rect[Dimension]{Left: Length(1.25), Right: Length(2.5), Top: Length(0.75), Bottom: Length(1.5)}
		}))
		tree.ObserveConstraints(observed, true)
		mustComputeObs(t, tree, tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(400, 200) }), observed),
			maxContentAvailable(), Options{RoundingScale: scale})
		got := tree.ObservedConstraints(observed)
		if math.Abs(got.MinWidth-116.25) > 1e-9 || math.Abs(got.MaxWidth-116.25) > 1e-9 ||
			math.Abs(got.MinHeight-57.75) > 1e-9 || math.Abs(got.MaxHeight-57.75) > 1e-9 {
			t.Errorf("scale %v: %+v, want 116.25 x 57.75", scale, got)
		}
	}
}

// Moving a box must not change what it is told, whatever pixel it lands on.
func TestConstraintsIgnorePosition(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, scale := range []float32{1, 1.25, 1.5, 1.75} {
			spacerStyle := func(width float32) Style {
				return mkStyle(func(s *Style) { s.Size, s.FlexShrink = lengthSize(width, 20), 0 })
			}
			tree := NewTree()
			inner, _ := observedBox(tree, fixedLeaf{w: 30, h: 10}, func(s *Style) { s.FlexGrow, s.FlexBasis = 1, Length(0) })
			outer := tree.NewNode(mkStyle(func(s *Style) {
				s.Direction, s.Size, s.FlexShrink = direction, lengthSize(101.7, 50.3), 0
				s.Padding.Left, s.Padding.Right = Length(3.3), Length(5.1)
			}), inner)
			tree.ObserveConstraints(outer, true)
			spacer := tree.NewNode(spacerStyle(0))
			root := tree.NewNode(mkStyle(func(s *Style) { s.Direction, s.Size = direction, lengthSize(400, 100) }), spacer, outer)

			var wantOuter, wantInner ObservedConstraints
			for step, width := range []float32{0, 33.3, 47.7, 61.1, 0} {
				tree.SetStyle(spacer, spacerStyle(width))
				mustComputeObs(t, tree, root, maxContentAvailable(), Options{RoundingScale: scale})
				gotOuter, gotInner := tree.ObservedConstraints(outer), tree.ObservedConstraints(inner)
				if step == 0 {
					wantOuter, wantInner = gotOuter, gotInner
					assertObs(t, "outer", gotOuter, 93.3, 93.3, 50.3, 50.3, true)
					assertObs(t, "inner", gotInner, 93.3, 93.3, 50.3, 50.3, true)
				} else if gotOuter != wantOuter || gotInner != wantInner {
					t.Errorf("direction %v scale %v spacer %v: %+v and %+v, want %+v and %+v",
						direction, scale, width, gotOuter, gotInner, wantOuter, wantInner)
				}
			}
		}
	}
}

func TestConstraintsAfterAnotherObserverLeaves(t *testing.T) {
	for _, test := range []struct {
		name  string
		leave func(tree *Tree, wrapper, spacer, other NodeID)
	}{
		{"stop observing", func(tree *Tree, _, _, other NodeID) { tree.ObserveConstraints(other, false) }},
		{"detach", func(tree *Tree, wrapper, spacer, _ NodeID) { tree.SetChildren(wrapper, spacer) }},
		{"remove", func(tree *Tree, _, _, other NodeID) { tree.Remove(other) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			observed, _ := observedBox(tree, fixedLeaf{w: 20, h: 20}, func(s *Style) { s.FlexGrow, s.FlexBasis = 1, Length(0) })
			other, _ := observedBox(tree, fixedLeaf{w: 150, h: 20}, nil)
			spacer := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(10, 10) }))
			wrapper := tree.NewNode(mkStyle(func(s *Style) { s.FlexGrow = 1 }), spacer, other)
			root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(400, 100) }), observed, wrapper)
			mustComputeObs(t, tree, root, maxContentAvailable())

			test.leave(tree, wrapper, spacer, other)
			mustComputeObs(t, tree, root, maxContentAvailable())
			got, width := tree.ObservedConstraints(observed), tree.Layout(observed).Size.Width
			tree.InvalidateAll()
			mustComputeObs(t, tree, root, maxContentAvailable())
			if fresh := tree.ObservedConstraints(observed); got != fresh {
				t.Fatalf("constraints %+v, from scratch %+v", got, fresh)
			}
			assertObs(t, test.name, got, width, width, 100, 100, true)
		})
	}
}
