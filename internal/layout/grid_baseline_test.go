package layout

import "testing"

func TestGridBaselineArea(t *testing.T) {
	for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
		tree := NewTree()
		s := DefaultStyle()
		s.Size.Height = Percent(50)
		a := tree.NewNode(s)
		s.Size.Height = Length(30)
		b := tree.NewNode(s)
		g := DefaultStyle()
		g.Display, g.Direction, g.AlignItems = DisplayGrid, dir, AlignItemsBaseline
		g.Size.Width = Length(160)
		g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(60)), GridTemplateSingle(TrackLength(100)))
		g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(40)), GridTemplateSingle(TrackLength(80)))
		root := tree.NewNode(g, a, b)
		// Fixed rows have no intrinsic baseline contribution.
		if got := tree.measureChildSizeBoth(root, sizeNone, sizeNone, maxContentSize64, sizingModeInherentSize, 0); got.Height != 120 || tree.layoutWrites != 0 {
			t.Fatalf("fixed size query: size %v, writes %d", got, tree.layoutWrites)
		}
		if tree.baselines != nil && len(tree.baselines.memo.entries) != 0 {
			t.Fatal("fixed size query asked for child baselines")
		}
		mustCompute(t, tree, root, maxContentSize, Options{})
		if tree.baselines != nil && len(tree.baselines.memo.entries) != 0 {
			t.Fatal("fixed grid precomputed child baselines before layout")
		}
		if tree.layoutWrites != uint64(tree.Len()) {
			t.Fatalf("fixed grid: %d full layouts for %d nodes", tree.layoutWrites, tree.Len())
		}
		la, lb := tree.Layout(a), tree.Layout(b)
		if la.Size.Height != 20 || la.Location.Y != 10 || lb.Location.Y != 0 {
			t.Fatalf("percentage height in direction %v: a=%+v b=%+v", dir, la, lb)
		}
		// 20% of A's own 60-wide area adds 12 above its baseline.
		s.Size.Height = Percent(50)
		s.Margin.Top = Percent(20)
		tree.SetStyle(a, s)
		compareFreshLayout(t, tree, root, maxContentSize, Options{})
		la, lb = tree.Layout(a), tree.Layout(b)
		if la.Location.Y != 12 || lb.Location.Y != 2 || lb.Margin.Top != 2 {
			t.Fatalf("percentage margin in direction %v: a=%+v b=%+v", dir, la, lb)
		}

		// An auto row must include the same margin in its intrinsic size.
		g.GridTemplateRows = GridTemplateTrackList{}
		s.Size.Height = Length(25)
		tree.SetStyle(a, s)
		tree.SetStyle(root, g)
		compareFreshLayout(t, tree, root, maxContentSize, Options{})
		if tree.Layout(root).Size.Height != 37 || tree.Layout(a).Location.Y != 12 || tree.Layout(b).Location.Y != 7 {
			t.Fatalf("auto row in direction %v: grid=%+v a=%+v b=%+v", dir, tree.Layout(root), tree.Layout(a), tree.Layout(b))
		}
	}
}

func TestGridIntrinsicBaselineAtColumnWidth(t *testing.T) {
	tree := NewTree()
	base := float32(6)
	leaf := &testBaselineLeaf{
		measure: fixedMeasure(80, 30),
		baselines: func(content Size[float32]) LeafBaselines {
			if content.Width != 40 {
				return LeafBaselines{First: 25, HasFirst: true}
			}
			return LeafBaselines{First: base, HasFirst: true}
		},
	}
	leafStyle := DefaultStyle()
	leafStyle.MinSize.Width = Length(0)
	a := tree.NewLeaf(leafStyle, leaf)
	// Exercise container baseline propagation and memo lifetime.
	box := tree.NewNode(DefaultStyle(), a)
	s := DefaultStyle()
	s.Size = lengthSize(40, 20)
	b := tree.NewNode(s)
	g := DefaultStyle()
	g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
	g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(40)), GridTemplateSingle(TrackLength(40)))
	root := tree.NewNode(g, box, b)
	check := func() {
		t.Helper()
		compareFreshLayout(t, tree, root, maxContentSize, Options{})
		la, lb := tree.Layout(box), tree.Layout(b)
		want := float32(20) - base
		if la.Location.Y != want || lb.Location.Y != 0 || tree.Layout(root).Size.Height != 30+want || tree.Layout(a).Size.Width != 40 {
			t.Fatalf("baseline %g: box=%+v sibling=%+v child=%+v grid=%+v", base, la, lb, tree.Layout(a), tree.Layout(root))
		}
	}
	check()
	base = 14
	tree.MarkDirty(a)
	check()

	// With a fixed row the same offset contributes to scrollable overflow.
	g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(30)))
	g.Overflow.Y = OverflowScroll
	tree.SetStyle(root, g)
	compareFreshLayout(t, tree, root, maxContentSize, Options{})
	if got := tree.Layout(root).ScrollHeight(); got != 6 {
		t.Fatalf("scrollable overflow = %g, want 6", got)
	}
}

func TestGridBaselineRerunsAutoRowAfterColumnResize(t *testing.T) {
	tree := NewTree()
	// The indefinite percentage column starts at 80, then resolves to
	// half of 120. Only the baseline changes, not the 30px content height.
	var sawInitialWidth bool
	leaf := &testBaselineLeaf{
		measure: fixedMeasure(80, 30),
		baselines: func(content Size[float32]) LeafBaselines {
			if content.Width == 80 {
				sawInitialWidth = true
				return LeafBaselines{First: 20, HasFirst: true}
			}
			return LeafBaselines{First: 6, HasFirst: true}
		},
	}
	a := tree.NewLeaf(DefaultStyle(), leaf)
	s := DefaultStyle()
	s.Size = lengthSize(40, 20)
	b := tree.NewNode(s)
	g := DefaultStyle()
	g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
	g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackPercent(50)), GridTemplateSingle(TrackLength(40)))
	root := tree.NewNode(g, a, b)
	if got := tree.measureChildSizeBoth(root, sizeNone, sizeNone, maxContentSize64, sizingModeInherentSize, 0); got.Width != 120 || got.Height != 44 {
		t.Fatalf("size query after column resize: got %v, want 120x44", got)
	}
	sawInitialWidth = false
	mustCompute(t, tree, root, maxContentSize, Options{})
	if !sawInitialWidth {
		t.Fatal("missing initial 80px column baseline")
	}
	expectSize(t, tree, a, 60, 30)
	expectLocation(t, tree, a, 0, 14)
	expectLocation(t, tree, b, 60, 0)
	expectSize(t, tree, root, 120, 44)
}

func TestGridBaselineNestedSiblings(t *testing.T) {
	tree := NewTree()
	// The left grid fits. The right grid must grow the slice while the
	// left grid's box is still waiting for the outer row's baseline.
	tree.gridPending = make([]nodeLayout64, 0, 2)
	g := DefaultStyle()
	g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
	g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(20)), GridTemplateSingle(TrackLength(20)))
	g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(24)))
	nested := func(a, b float32) (NodeID, NodeID, NodeID) {
		s := DefaultStyle()
		s.Size.Height = Length(a)
		x := tree.NewNode(s)
		s.Size.Height = Length(b)
		y := tree.NewNode(s)
		return tree.NewNode(g, x, y), x, y
	}
	left, a, b := nested(8, 12)
	right, c, d := nested(20, 6)
	g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(40)), GridTemplateSingle(TrackLength(40)))
	g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(40)))
	root := tree.NewNode(g, left, right)
	mustCompute(t, tree, root, maxContentSize, Options{})
	expectLocation(t, tree, left, 0, 8)
	expectLocation(t, tree, right, 40, 0)
	expectLocation(t, tree, a, 0, 4)
	expectLocation(t, tree, b, 20, 0)
	expectLocation(t, tree, c, 0, 0)
	expectLocation(t, tree, d, 20, 14)
	if len(tree.gridPending) != 0 || cap(tree.gridPending) <= 2 {
		t.Fatalf("pending boxes: len %d cap %d, want empty after growth", len(tree.gridPending), cap(tree.gridPending))
	}

	// Reset must also discard unfinished placements before reusing node IDs.
	tree.gridPending = append(tree.gridPending, tree.nodes[left].unrounded)
	tree.Reset()
	if len(tree.gridPending) != 0 {
		t.Fatal("Reset retained pending grid boxes")
	}
}

func TestGridBaselineFixedRows(t *testing.T) {
	for _, tc := range []struct{ height, sibling float32 }{{100, 20}, {120, 30}} {
		tree := NewTree()
		s := DefaultStyle()
		s.Size.Height = Percent(50)
		a := tree.NewNode(s)
		s.Size.Height = Length(tc.sibling)
		b := tree.NewNode(s)
		g := DefaultStyle()
		g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
		g.Size = lengthSize(100, tc.height)
		g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(50)))
		g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(40)), GridTemplateSingle(TrackLength(tc.height-40)))
		root := tree.NewNode(g, a, b)
		mustCompute(t, tree, root, maxContentSize, Options{})
		// Both synthesized baselines are the bottom of the taller box.
		expectSize(t, tree, a, 50, 20)
		expectSize(t, tree, b, 50, tc.sibling)
		expectLocation(t, tree, a, 0, tc.sibling-20)
		expectLocation(t, tree, b, 50, 0)
	}
}

func TestGridBaselineAutoRow(t *testing.T) {
	for _, kind := range []string{"percentage-margin", "width-dependent-baseline"} {
		t.Run(kind, func(t *testing.T) {
			tree := NewTree()
			s := DefaultStyle()
			s.Size.Height = Length(20)
			b := tree.NewNode(s)
			var leaf Leaf
			var siblingY float32
			if kind == "percentage-margin" {
				s.Margin.Top = Percent(20)
				siblingY = 10
			} else {
				leaf = &testBaselineLeaf{
					measure: fixedMeasure(10, 20),
					baselines: func(content Size[float32]) LeafBaselines {
						if content.Width == 50 {
							return LeafBaselines{First: 10, HasFirst: true}
						}
						return LeafBaselines{First: 20, HasFirst: true}
					},
				}
			}
			a := tree.NewLeaf(s, leaf)
			g := DefaultStyle()
			g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
			g.Size.Width = Length(100)
			g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(50)))
			root := tree.NewNode(g, a, b)
			mustCompute(t, tree, root, maxContentSize, Options{})
			expectSize(t, tree, root, 100, 30)
			expectSize(t, tree, a, 50, 20)
			expectLocation(t, tree, a, 0, 10)
			expectLocation(t, tree, b, 50, siblingY)
		})
	}
}

func TestGridBaselineBlockDependency(t *testing.T) {
	// A flexible maximum depends on content only when the grid height
	// is indefinite. A bare 1fr also has an intrinsic minimum (D3962).
	fixedMin := TrackMinMax(MinTrackLengthFunc(0), MaxTrackFlexFunc(1))
	for _, tc := range []struct {
		name   string
		track  TrackSizingFunction
		height Dimension
		cyclic bool
	}{
		{"fixed", TrackLength(40), Auto(), false},
		{"auto", TrackAuto(), Length(40), true},
		{"intrinsic-min", TrackFlex(1), Length(40), true},
		{"fixed-min", fixedMin, Length(40), false},
		{"indefinite", fixedMin, Auto(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []string{"height", "min", "max", "ratio", "ratio-percent-height"} {
				tree := NewTree()
				g := DefaultStyle()
				g.Display, g.AlignItems = DisplayGrid, AlignItemsBaseline
				g.Size.Width, g.Size.Height = Length(100), tc.height
				g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(50)))
				g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(tc.track))
				a, b := DefaultStyle(), DefaultStyle()
				b.Size.Height = Length(30)
				switch kind {
				case "height":
					a.Size.Height = Percent(50)
				case "min":
					a.Size.Height, a.MinSize.Height = Length(10), Percent(50)
				case "max":
					a.Size.Height, a.MaxSize.Height = Length(25), Percent(50)
				case "ratio":
					a.Size.Width, a.AspectRatio = Length(20), 2
				case "ratio-percent-height":
					a.Size.Height, a.AspectRatio = Percent(50), 2
				}
				child := tree.NewNode(a)
				root := tree.NewNode(g, child, tree.NewNode(b))
				mustCompute(t, tree, root, maxContentAvailable(), Options{})
				item := tree.Layout(child)
				if tc.cyclic && kind != "ratio" {
					if item.Location.Y != 0 {
						t.Fatalf("%s must fall back, got %+v", kind, item)
					}
				} else if item.Location.Y+item.Size.Height != 30 || item.Location.Y <= 0 {
					t.Fatalf("%s must align with the 30px sibling, got %+v", kind, item)
				}
			}
		})
	}
}

func TestGridBaselineMarginsAndGutters(t *testing.T) {
	tree := NewTree()
	grid := DefaultStyle()
	grid.Display, grid.AlignItems = DisplayGrid, AlignItemsBaseline
	grid.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(50)))
	a, b := DefaultStyle(), DefaultStyle()
	a.Size.Height, b.Size.Height = Length(10), Length(20)
	a.Margin.Top, b.Margin.Top = Length(-20), Length(-25)
	x, y := tree.NewNode(a), tree.NewNode(b)
	root := tree.NewNode(grid, x, y)
	mustCompute(t, tree, root, maxContentSize, Options{})
	expectLocation(t, tree, x, 0, -15)
	expectLocation(t, tree, y, 50, -25)

	grid.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(60)))
	a.Margin.Top, b.Margin.Top = Auto(), Length(0)
	tree.SetStyle(x, a)
	tree.SetStyle(y, b)
	tree.SetStyle(root, grid)
	compareFreshLayout(t, tree, root, maxContentSize, Options{})
	expectLocation(t, tree, x, 0, 50)
	expectLocation(t, tree, y, 50, 0)

	// A spans two 50px columns plus a 5px distributed gutter. Its top
	// margin resolves against 105px. Relative positioning is applied last.
	grid.GridTemplateRows = GridTemplateTrackList{}
	grid.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(10)))
	grid.Size.Width, grid.JustifyContent = Length(120), JustifyContentSpaceBetween
	a.GridColumn.End = GridPlacementSpan(2)
	a.Margin.Top, a.Size.Height = Percent(20), Length(20)
	b.Inset.Top = Length(3)
	tree.SetStyle(x, a)
	tree.SetStyle(y, b)
	tree.SetStyle(root, grid)
	compareFreshLayout(t, tree, root, maxContentSize, Options{})
	expectSize(t, tree, root, 120, 41)
	expectLocation(t, tree, x, 0, 21)
	expectLocation(t, tree, y, 110, 24)

	// The clamped content width must be used for the same distributed gap.
	grid.Size.Width, grid.MinSize.Width = Auto(), Length(120)
	tree.SetStyle(root, grid)
	compareFreshLayout(t, tree, root, maxContentSize, Options{})
	expectSize(t, tree, root, 120, 41)
	expectLocation(t, tree, x, 0, 21)
	expectLocation(t, tree, y, 110, 24)

}

func TestGridBaselineRatioAndMinWidth(t *testing.T) {
	tree := NewTree()
	grid := DefaultStyle()
	grid.Display, grid.AlignItems = DisplayGrid, AlignItemsBaseline
	grid.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(50)), GridTemplateSingle(TrackLength(50)))
	a, b := DefaultStyle(), DefaultStyle()
	a.Size, a.MinSize.Width, a.AspectRatio = lengthSize(10, 10), Length(40), 1
	b.Size.Height = Length(20)
	x := tree.NewNode(a)
	root := tree.NewNode(grid, x, tree.NewNode(b))
	mustCompute(t, tree, root, maxContentSize, Options{})
	expectSize(t, tree, root, 100, 20)
	expectSize(t, tree, x, 40, 10)
	expectLocation(t, tree, x, 0, 10)
}
