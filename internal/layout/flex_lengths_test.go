package layout

import "testing"

func TestFlexPartialLengths(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		width, gap, basis, grow, shrink float32
		firstMin, firstMax              Dimension
		firstGrow, firstShrink          float32
		wantA, wantB                    float32
	}{
		// Each item takes a quarter of the space left after the gap.
		{name: "grow_adr110", width: 120, gap: 20, basis: 40, grow: .25, firstGrow: .25, firstMin: Length(0), firstShrink: 1, shrink: 1, wantA: 45, wantB: 45},
		{name: "shrink_adr110", width: 100, gap: 20, basis: 60, shrink: .25, firstShrink: .25, firstMin: Length(0), wantA: 50, wantB: 50},
		{name: "grow", width: 120, gap: 20, basis: 20, grow: .25, firstGrow: .25, wantA: 35, wantB: 35},
		{name: "grow_small_remainder", width: 100, gap: 40, basis: 20, grow: .25, firstGrow: .25, wantA: 25, wantB: 25},
		{name: "shrink", width: 100, gap: 20, basis: 80, shrink: .25, firstShrink: .25, wantA: 60, wantB: 60},
		// Freeze A at its hypothetical size before computing B's share.
		{name: "zero_grow", width: 100, firstMin: Length(50), firstShrink: 1, grow: .5, wantA: 50, wantB: 25},
		{name: "zero_grow_adr110", width: 100, firstMin: Length(50), firstShrink: 1, shrink: 1, grow: .5, wantA: 50, wantB: 25},
		{name: "zero_shrink", width: 80, basis: 80, firstMax: Length(40), firstGrow: 1, shrink: .5, wantA: 40, wantB: 60},
		{name: "zero_shrink_adr110", width: 80, basis: 80, firstMin: Length(0), firstMax: Length(40), firstGrow: 1, shrink: .5, wantA: 40, wantB: 60},
		// After A freezes at a bound, B still uses the initial net space.
		{name: "max_then_grow", width: 120, gap: 20, basis: 20, firstMax: Length(25), firstGrow: 1, grow: .5, wantA: 25, wantB: 50},
		{name: "min_then_shrink", width: 120, gap: 20, basis: 80, firstMin: Length(70), firstShrink: 1, shrink: .5, wantA: 70, wantB: 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			s := DefaultStyle()
			s.FlexBasis = Length(tc.basis)
			s.MinSize.Width, s.MaxSize.Width = tc.firstMin, tc.firstMax
			s.FlexGrow, s.FlexShrink = tc.firstGrow, tc.firstShrink
			a := tree.NewNode(s)
			s.MinSize.Width, s.MaxSize.Width = Length(0), Auto()
			s.FlexGrow, s.FlexShrink = tc.grow, tc.shrink
			b := tree.NewNode(s)
			row := DefaultStyle()
			row.Size = lengthSize(tc.width, 20)
			row.Gap.Width = Length(tc.gap)
			root := tree.NewNode(row, a, b)
			mustCompute(t, tree, root, maxContentSize, Options{})
			x, y := tree.Layout(a), tree.Layout(b)
			if x.Size.Width != tc.wantA || y.Size.Width != tc.wantB || y.Location.X != tc.wantA+tc.gap {
				t.Fatalf("widths %g/%g, second x=%g, want %g/%g at %g", x.Size.Width, y.Size.Width, y.Location.X, tc.wantA, tc.wantB, tc.wantA+tc.gap)
			}
		})
	}
}

func TestFlexShrinkPaddingBorderFloor(t *testing.T) {
	for _, tc := range []struct {
		name             string
		overflow         Overflow
		minimum, maximum Dimension
		sizing           BoxSizing
	}{
		{"explicit_zero", OverflowVisible, Length(0), Auto(), BorderBox},
		{"hidden", OverflowHidden, Auto(), Auto(), BorderBox},
		{"scroll", OverflowScroll, Auto(), Auto(), BorderBox},
		{"max_below_insets", OverflowVisible, Length(0), Length(10), BorderBox},
		{"content_box_small_max", OverflowVisible, Length(0), Length(10), ContentBox},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionColumn} {
				tree := NewTree()
				s := DefaultStyle()
				s.Size.setMain(dir, Length(100))
				s.MinSize.setMain(dir, tc.minimum)
				s.MaxSize.setMain(dir, tc.maximum)
				s.BoxSizing = tc.sizing
				s.Overflow = Point[Overflow]{X: tc.overflow, Y: tc.overflow}
				s.Padding, s.Border = edges(Length(35)), edges(Length(5))
				// Both sizing modes shrink A below its physical floor
				// before clamping. Freezing it at 80 leaves B only 20.
				s.FlexShrink = 5
				a := tree.NewNode(s)
				s = DefaultStyle()
				s.Size.setMain(dir, Length(100))
				s.MinSize.setMain(dir, Length(0))
				b := tree.NewNode(s)
				row := DefaultStyle()
				row.Size = lengthSize(100, 100)
				row.FlexDirection = dir
				root := tree.NewNode(row, a, b)
				mustCompute(t, tree, root, maxContentSize, Options{})
				x, y := tree.Layout(a), tree.Layout(b)
				if x.Size.main(dir) != 80 || y.Size.main(dir) != 20 || y.Location.main(dir) != 80 {
					t.Fatalf("direction %v: sizes %v/%v, second origin %v, want 80/20 at 80", dir, x.Size, y.Size, y.Location)
				}
			}
		})
	}
}

func TestFlexShrinkOutsideMargin(t *testing.T) {
	for _, margin := range []float32{0, -10} {
		tree := NewTree()
		item := DefaultStyle()
		item.FlexBasis, item.MinSize.Width = Length(40), Length(0)
		b := tree.NewNode(item)
		item.Padding.Left, item.Border.Right = Length(15), Length(15)
		item.Margin.Right, item.FlexShrink = Length(margin), 4
		a := tree.NewNode(item)
		row := DefaultStyle()
		row.Size = lengthSize(40, 20)
		root := tree.NewNode(row, a, b)
		mustCompute(t, tree, root, maxContentSize, Options{})

		// The first border box freezes at 30 regardless of the margin.
		expectSize(t, tree, a, 30, 20)
		expectSize(t, tree, b, 10-margin, 20)
		expectLocation(t, tree, b, 30+margin, 0)
	}
}

func TestFlexZeroScaledShrink(t *testing.T) {
	tree := NewTree()
	item := DefaultStyle()
	item.FlexBasis, item.MinSize.Width = Length(0), Length(0)
	item.Padding.Left, item.Border.Right = Length(15), Length(5)
	a, b := tree.NewNode(item), tree.NewNode(item)
	row := DefaultStyle()
	row.Size = lengthSize(30, 10)
	root := tree.NewNode(row, a, b)
	mustCompute(t, tree, root, maxContentSize, Options{})

	// Both inner bases are zero. The two border boxes must overflow.
	expectSize(t, tree, a, 20, 10)
	expectSize(t, tree, b, 20, 10)
	expectLocation(t, tree, b, 20, 0)
	if got := tree.Layout(root).ContentSize.Width; got != 40 {
		t.Fatalf("overflow width = %g, want 40", got)
	}
}

func TestFlexWrapContentBox(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		width, minWidth, maxWidth     Dimension
		available                     AvailableSpace
		gutter, wantWidth, wantHeight float32
	}{
		{"fixed", Length(100), Length(100), Length(100), MaxContent(), 0, 100, 20},
		{"auto_width", Auto(), Auto(), Auto(), Definite(100), 0, 100, 20},
		{"max_with_scrollbar", Auto(), Auto(), Length(110), Definite(140), 10, 110, 20},
		{"min_below_available", Auto(), Length(100), Length(120), Definite(105), 0, 105, 20},
		{"exact", Length(110), Auto(), Auto(), MaxContent(), 0, 110, 10},
		{"min_content", Auto(), Auto(), Auto(), MinContent(), 0, 65, 20},
		{"max_content", Auto(), Auto(), Auto(), MaxContent(), 0, 110, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			row := DefaultStyle()
			row.FlexWrap = FlexWrapWrap
			row.Size.Width, row.MinSize.Width, row.MaxSize.Width = tc.width, tc.minWidth, tc.maxWidth
			row.Padding.Left, row.Padding.Right = Length(10), Length(10)
			if tc.gutter != 0 {
				row.Overflow.Y, row.ScrollbarWidth = OverflowScroll, tc.gutter
			}
			item := DefaultStyle()
			item.Size, item.MinSize.Width, item.FlexShrink = lengthSize(45, 10), Length(0), 0
			a, b := tree.NewNode(item), tree.NewNode(item)
			root := tree.NewNode(row, a, b)
			mustCompute(t, tree, root, Size[AvailableSpace]{Width: tc.available, Height: MaxContent()}, Options{})
			expectSize(t, tree, root, tc.wantWidth, tc.wantHeight)
			if tc.wantHeight == 20 {
				expectLocation(t, tree, b, 10, 10)
			} else {
				expectLocation(t, tree, b, 55, 0)
			}
		})
	}
}

func TestFlexAutoColumnDoesNotWrapToAvailableHeight(t *testing.T) {
	tree := NewTree()
	col := DefaultStyle()
	col.FlexDirection, col.FlexWrap = FlexDirectionColumn, FlexWrapWrap
	item := DefaultStyle()
	item.Size, item.FlexShrink = lengthSize(10, 45), 0
	a, b := tree.NewNode(item), tree.NewNode(item)
	root := tree.NewNode(col, a, b)
	mustCompute(t, tree, root, definiteAvailable(100, 80), Options{})
	expectSize(t, tree, root, 10, 90)
	expectLocation(t, tree, b, 0, 45)
}

func TestFlexStretchPaddingBorderFloor(t *testing.T) {
	tree := NewTree()
	row := DefaultStyle()
	row.Size, row.AlignItems = lengthSize(40, 20), AlignItemsStretch
	col := DefaultStyle()
	col.FlexDirection = FlexDirectionColumn
	col.Size.Width, col.MaxSize.Height = Length(40), Length(8)
	col.Padding.Top, col.Border.Bottom = Length(10), Length(5)
	// A nonempty column exposes the stretch target before a leaf can repair it.
	child := tree.NewNode(col, tree.NewNode(DefaultStyle()))
	root := tree.NewNode(row, child)
	mustCompute(t, tree, root, maxContentSize, Options{})
	expectSize(t, tree, child, 40, 15)
}

func TestFlexTransferredMinimumAndExactFit(t *testing.T) {
	tree := NewTree()
	item := DefaultStyle()
	item.Size.Width, item.FlexGrow = Length(40), 1
	b := tree.NewNode(item)
	item.Size.Width, item.MinSize.Height, item.AspectRatio = Length(30), Length(25), 2
	a := tree.NewNode(item)
	row := DefaultStyle()
	row.Size = lengthSize(90, 30)
	root := tree.NewNode(row, a, b)
	// The transferred 50 affects the hypothetical size and exact fit only.
	mustCompute(t, tree, root, maxContentSize, Options{})
	expectSize(t, tree, a, 50, 30)
	expectSize(t, tree, b, 40, 30)
	row.Size.Width = Length(94)
	tree.SetStyle(root, row)
	mustCompute(t, tree, root, maxContentSize, Options{})
	expectSize(t, tree, a, 42, 30)
	expectSize(t, tree, b, 52, 30)
}

func TestFlexPartialGrowthAfterToolbarPartition(t *testing.T) {
	tree := NewTree()
	bar := toolbarContainerStyle(Length(120), Length(20))
	bar.Gap.Width = Length(20)
	fixed := toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(20))
	fixed.FlexGrow = .5
	a := tree.NewNode(fixed)
	b := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(40), Length(20)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(20), Length(20)))
	root := tree.NewNode(bar, a, b, more)
	mustCompute(t, tree, root, maxContentSize, Options{})
	if tree.Collapsed(b) || !tree.Collapsed(more) {
		t.Fatal("expected the action to fit without the overflow button")
	}
	expectSize(t, tree, a, 50, 20)
	expectLocation(t, tree, b, 70, 0)

	bar.Size.Width = Length(90)
	tree.SetStyle(root, bar)
	mustCompute(t, tree, root, maxContentSize, Options{})
	if !tree.Collapsed(b) || tree.Collapsed(more) {
		t.Fatal("expected the overflow button to replace the action")
	}
	expectSize(t, tree, a, 45, 20)
	expectLocation(t, tree, more, 65, 0)
}

func TestFlexSuccessiveMinViolations(t *testing.T) {
	tree := NewTree()
	row := DefaultStyle()
	row.Size = lengthSize(180, 20)
	var items [3]NodeID
	for i, minimum := range []float32{80, 55, 0} {
		item := DefaultStyle()
		item.FlexBasis, item.MinSize.Width = Length(100), Length(minimum)
		items[i] = tree.NewNode(item)
	}
	root := tree.NewNode(row, items[:]...)
	mustCompute(t, tree, root, maxContentSize, Options{})
	// The first round proposes 60 each, the second proposes 50 for B and C.
	for i, want := range []float32{80, 55, 45} {
		expectSize(t, tree, items[i], want, 20)
	}
}
