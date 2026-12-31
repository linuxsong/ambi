package layout

import (
	"math"
	"testing"
)

func TestGridStyleValidation(t *testing.T) {
	valid := func(s Style) {
		t.Helper()
		if err := s.validate(); err != nil {
			t.Fatalf("expected valid style, got %v", err)
		}
	}
	invalid := func(name string, s Style) {
		t.Helper()
		if err := s.validate(); err == nil {
			t.Fatalf("%s: expected validation error, got nil", name)
		}
	}

	// Default style and valid grid fields.
	s := DefaultStyle()
	s.Display = DisplayGrid
	s.GridAutoFlow = GridAutoFlowColumnDense
	s.JustifyItems = AlignItemsStretch.Safe()
	s.JustifySelf = AlignSelfCenter.Unsafe()
	s.GridRow = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementSpan(2)}
	s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(-2), End: GridPlacementAuto()}
	s.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackLength(80)),
		GridTemplateRepeat(RepeatAutoFill(), TrackMinMax(MinTrackLengthFunc(120), MaxTrackFlexFunc(1))),
		GridTemplateRepeat(RepeatCount(2), TrackFitContentPercent(40)),
	)
	s.GridTemplateRows = NewGridTemplateTracks(
		GridTemplateSingle(TrackMinContent()),
		GridTemplateSingle(TrackMaxContent()),
		GridTemplateSingle(TrackPercent(25)),
	)
	s.GridAutoColumns = NewGridAutoTracks(TrackAuto(), TrackFlex(1))
	s.GridAutoRows = NewGridAutoTracks(TrackFitContentLength(100))
	valid(s)

	// Negative cases.
	badFlow := DefaultStyle()
	badFlow.GridAutoFlow = GridAutoFlow(99)
	invalid("GridAutoFlow", badFlow)

	badJustifyItems := DefaultStyle()
	badJustifyItems.JustifyItems = AlignItems(0x0f)
	invalid("JustifyItems", badJustifyItems)

	badJustifySelf := DefaultStyle()
	badJustifySelf.JustifySelf = AlignSelf(0x0f)
	invalid("JustifySelf", badJustifySelf)

	badLineZero := DefaultStyle()
	badLineZero.GridColumn.Start = GridPlacementLine(0)
	invalid("GridLine(0)", badLineZero)

	badSpanZero := DefaultStyle()
	badSpanZero.GridRow.End = GridPlacementSpan(0)
	invalid("GridSpan(0)", badSpanZero)

	badPlacementKind := DefaultStyle()
	badPlacementKind.GridRow.Start = GridPlacement{Kind: GridPlacementKind(99)}
	invalid("GridPlacementKind", badPlacementKind)

	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))

	for _, tc := range []struct {
		name string
		tr   TrackSizingFunction
	}{
		{"negative length", TrackLength(-1)},
		{"NaN percent", TrackPercent(nan32)},
		{"Inf flex", TrackFlex(inf32)},
		{"negative fit-content length", TrackFitContentLength(-4)},
		{"NaN fit-content percent", TrackFitContentPercent(nan32)},
		{"invalid MinTrackKind", TrackMinMax(MinTrackSizingFunction{Kind: MinTrackKind(99)}, MaxTrackAutoFunc())},
		{"invalid MaxTrackKind", TrackMinMax(MinTrackAutoFunc(), MaxTrackSizingFunction{Kind: MaxTrackKind(99)})},
	} {
		st := DefaultStyle()
		st.GridAutoRows = NewGridAutoTracks(tc.tr)
		invalid("GridAutoRows/"+tc.name, st)

		st2 := DefaultStyle()
		st2.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(tc.tr))
		invalid("GridTemplateColumns/"+tc.name, st2)
	}

	badRepZero := DefaultStyle()
	badRepZero.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(0), TrackAuto()))
	invalid("RepeatCount(0)", badRepZero)

	badRepEmpty := DefaultStyle()
	badRepEmpty.GridTemplateRows = NewGridTemplateTracks(GridTemplateRepeat(RepeatAutoFit()))
	invalid("EmptyRepeat", badRepEmpty)

	badRepKind := DefaultStyle()
	badRepKind.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(GridTrackRepetition{Kind: GridRepetitionKind(99)}, TrackAuto()))
	invalid("RepetitionKind", badRepKind)
}

func TestGridPlacementAndDenseFlow(t *testing.T) {
	tree := NewTree()
	rootStyle := DefaultStyle()
	rootStyle.Display = DisplayGrid
	rootStyle.Size = lengthSize(300, 120)
	rootStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackLength(100)),
		GridTemplateSingle(TrackLength(100)),
		GridTemplateSingle(TrackLength(100)),
	)
	rootStyle.GridAutoRows = NewGridAutoTracks(TrackLength(40))
	rootStyle.GridAutoFlow = GridAutoFlowRowDense

	// Span-2 placed on col 2..4 in row 1 leaves (col 1, row 1) empty.
	sA := DefaultStyle()
	sA.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementSpan(2)}
	a := tree.NewLeaf(sA, nil)

	// Dense flow backfills B into (col 1, row 1), then C into (col 1, row 2).
	b := tree.NewLeaf(DefaultStyle(), nil)
	c := tree.NewLeaf(DefaultStyle(), nil)

	root := tree.NewNode(rootStyle, a, b, c)
	mustCompute(t, tree, root, definiteAvailable(300, 120), Options{})

	checkRect := func(name string, id NodeID, x, y, w, h float32) {
		t.Helper()
		l := tree.Layout(id)
		if l.Location.X != x || l.Location.Y != y || l.Size.Width != w || l.Size.Height != h {
			t.Fatalf("%s: got (%g, %g, %gx%g), want (%g, %g, %gx%g)",
				name, l.Location.X, l.Location.Y, l.Size.Width, l.Size.Height, x, y, w, h)
		}
	}
	checkRect("a", a, 100, 0, 200, 40)
	checkRect("b", b, 0, 0, 100, 40)
	checkRect("c", c, 0, 40, 100, 40)
}

func TestGridAbsoluteOOFGridAreaAndStaticPos(t *testing.T) {
	tree := NewTree()
	rootStyle := DefaultStyle()
	rootStyle.Display = DisplayGrid
	rootStyle.Padding = edges(Length(10))
	rootStyle.Border = edges(Length(2))
	rootStyle.Size = lengthSize(224, 124) // inner content 200x100
	rootStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackLength(80)),
		GridTemplateSingle(TrackLength(120)),
	)
	rootStyle.GridTemplateRows = NewGridTemplateTracks(
		GridTemplateSingle(TrackLength(40)),
		GridTemplateSingle(TrackLength(60)),
	)

	// Child anchored to column 2, row 1..3 via insets 0 -> (92, 12, 120x100).
	absArea := DefaultStyle()
	absArea.Position = PositionAbsolute
	absArea.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
	absArea.GridRow = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(3)}
	absArea.Inset = edges(Length(0))
	c1 := tree.NewLeaf(absArea, nil)

	// Auto inset absolute child with JustifySelfEnd / AlignSelfCenter in col 2 (x: 92..212, y: 12..112).
	absStatic := DefaultStyle()
	absStatic.Position = PositionAbsolute
	absStatic.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
	absStatic.Size = lengthSize(20, 10)
	absStatic.JustifySelf = AlignSelfEnd
	absStatic.AlignSelf = AlignSelfCenter
	c2 := tree.NewLeaf(absStatic, nil)

	hidden := DefaultStyle()
	hidden.Display = DisplayNone
	hidden.Size = lengthSize(500, 500)
	c3 := tree.NewLeaf(hidden, nil)

	root := tree.NewNode(rootStyle, c1, c2, c3)
	mustCompute(t, tree, root, definiteAvailable(400, 400), Options{})

	l1 := tree.Layout(c1)
	if l1.Location.X != 92 || l1.Location.Y != 12 || l1.Size.Width != 120 || l1.Size.Height != 100 {
		t.Fatalf("absArea got (%g, %g, %gx%g), want (92, 12, 120x100)", l1.Location.X, l1.Location.Y, l1.Size.Width, l1.Size.Height)
	}
	l2 := tree.Layout(c2)
	// Padding box for OOF in col 2 has width 120 (x=92..212); height is padding box (100+20=120, y=2..122).
	if l2.Location.X != 192 || l2.Location.Y != 57 {
		t.Fatalf("absStatic got (%g, %g), want (192, 57)", l2.Location.X, l2.Location.Y)
	}
	l3 := tree.Layout(c3)
	if l3.Size.Width != 0 || l3.Size.Height != 0 {
		t.Fatalf("hidden child got %+v, want zero size", l3.Size)
	}
}

func TestGridSteadyStateAllocs(t *testing.T) {
	buildForm := func(rows int) (*Tree, NodeID) {
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.Display = DisplayGrid
		rootStyle.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackAuto()),
			GridTemplateSingle(TrackFlex(1)),
		)
		rootStyle.Gap = Size[Dimension]{Width: Length(8), Height: Length(4)}

		labelStyle := DefaultStyle()
		inputStyle := DefaultStyle()
		labelMeasure := wrapMeasure(2, nil)
		inputMeasure := wrapMeasure(10, nil)

		children := make([]NodeID, 0, rows*2)
		for i := 0; i < rows; i++ {
			children = append(children,
				tree.NewLeaf(labelStyle, labelMeasure),
				tree.NewLeaf(inputStyle, inputMeasure),
			)
		}
		root := tree.NewNode(rootStyle, children...)
		// Warm up caches and scratch pools.
		for i := 0; i < 4; i++ {
			mustCompute(t, tree, root, definiteAvailable(800+float32(i%2)*10, 600), Options{RoundingScale: 1})
		}
		return tree, root
	}

	measure := func(rows int) float64 {
		tree, root := buildForm(rows)
		step := 0
		return testing.AllocsPerRun(40, func() {
			step++
			if err := tree.Compute(root, definiteAvailable(800+float32(step&1)*10, 600), Options{RoundingScale: 1}); err != nil {
				t.Fatal(err)
			}
		})
	}

	allocs100 := measure(100)
	allocs500 := measure(500)
	t.Logf("steady-state grid allocs/op: 100 rows = %.1f, 500 rows = %.1f", allocs100, allocs500)
	if allocs100 != 0 || allocs500 != 0 {
		t.Fatalf("steady-state grid Compute allocated: 100 rows=%.1f, 500 rows=%.1f, want 0", allocs100, allocs500)
	}
}

func TestGridComputeSizeMatchesPerformLayout(t *testing.T) {
	t.Run("cross-axis-col-rerun", func(t *testing.T) {
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.Display = DisplayGrid
		rootStyle.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))
		rootStyle.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))

		child := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Height.Kind == AvailableDefinite && avail.Height.Value >= 200 {
				return Size[float32]{Width: 210, Height: 210}
			}
			return Size[float32]{Width: 10, Height: 210}
		}))
		root := tree.NewNode(rootStyle, child)

		base := layoutInput{
			sizingMode:      sizingModeInherentSize,
			knownDimensions: sizeNone,
			parentSize:      sizeNone,
			availableSpace:  maxContentSize64,
		}
		perfIn := base
		perfIn.runMode = runModePerformLayout
		perfIn.axis = requestedAxisBoth
		want := tree.computeGridLayout(root, perfIn).size
		if want.Width != 210 || want.Height != 210 {
			t.Fatalf("PerformLayout size = %+v, want 210x210", want)
		}

		for _, tc := range []struct {
			name string
			axis requestedAxis
		}{
			{"horizontal", requestedAxisHorizontal},
			{"vertical", requestedAxisVertical},
			{"both", requestedAxisBoth},
		} {
			in := base
			in.runMode = runModeComputeSize
			in.axis = tc.axis
			got := tree.computeGridLayout(root, in).size
			if (tc.axis == requestedAxisHorizontal || tc.axis == requestedAxisBoth) && got.Width != want.Width {
				t.Errorf("%s width = %v, want %v", tc.name, got.Width, want.Width)
			}
			if (tc.axis == requestedAxisVertical || tc.axis == requestedAxisBoth) && got.Height != want.Height {
				t.Errorf("%s height = %v, want %v", tc.name, got.Height, want.Height)
			}
		}
	})

	t.Run("percentage-col-with-intrinsic-row", func(t *testing.T) {
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.Display = DisplayGrid
		rootStyle.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackPercent(50)))
		rootStyle.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))

		child := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableDefinite && avail.Width.Value <= 60 {
				return Size[float32]{Width: 50, Height: 120}
			}
			return Size[float32]{Width: 100, Height: 40}
		}))
		root := tree.NewNode(rootStyle, child)

		base := layoutInput{
			sizingMode:      sizingModeInherentSize,
			knownDimensions: sizeNone,
			parentSize:      sizeNone,
			availableSpace:  maxContentSize64,
		}
		perfIn := base
		perfIn.runMode = runModePerformLayout
		perfIn.axis = requestedAxisBoth
		want := tree.computeGridLayout(root, perfIn).size
		if want.Width != 100 || want.Height != 120 {
			t.Fatalf("PerformLayout size = %+v, want 100x120", want)
		}

		for _, axis := range []requestedAxis{requestedAxisHorizontal, requestedAxisVertical, requestedAxisBoth} {
			in := base
			in.runMode = runModeComputeSize
			in.axis = axis
			got := tree.computeGridLayout(root, in).size
			if (axis == requestedAxisHorizontal || axis == requestedAxisBoth) && got.Width != want.Width {
				t.Errorf("axis %d width = %v, want %v", axis, got.Width, want.Width)
			}
			if (axis == requestedAxisVertical || axis == requestedAxisBoth) && got.Height != want.Height {
				t.Errorf("axis %d height = %v, want %v", axis, got.Height, want.Height)
			}
		}
	})

	t.Run("early-return-predicate", func(t *testing.T) {
		inH := layoutInput{runMode: runModeComputeSize, axis: requestedAxisHorizontal}
		inV := layoutInput{runMode: runModeComputeSize, axis: requestedAxisVertical}
		inB := layoutInput{runMode: runModeComputeSize, axis: requestedAxisBoth}
		fixed := gridPassFlags{}
		if !canEarlyReturnGridComputeSize(inH, sizeNone, fixed, false, false) ||
			!canEarlyReturnGridComputeSize(inB, sizeNone, fixed, false, true) {
			t.Fatal("fixed grid should allow ComputeSize early return")
		}
		crossCol := gridPassFlags{hasCrossesIntrinsicCol: true}
		if canEarlyReturnGridComputeSize(inH, sizeNone, crossCol, false, false) ||
			canEarlyReturnGridComputeSize(inH, sizeNone, crossCol, false, true) ||
			canEarlyReturnGridComputeSize(inB, sizeNone, crossCol, false, true) {
			t.Fatal("intrinsic-col grid with indefinite width must not early-return width")
		}
		if !canEarlyReturnGridComputeSize(inV, sizeNone, crossCol, false, true) {
			t.Fatal("grid without intrinsic row should allow vertical early return")
		}
		pctColRow := gridPassFlags{hasPercentageCol: true, hasCrossesIntrinsicRow: true}
		if canEarlyReturnGridComputeSize(inV, sizeNone, pctColRow, false, true) ||
			canEarlyReturnGridComputeSize(inB, sizeNone, pctColRow, false, true) {
			t.Fatal("percentage-col grid with intrinsic row must not early-return height")
		}
		if !canEarlyReturnGridComputeSize(inH, sizeNone, pctColRow, false, false) {
			t.Fatal("percentage-col grid width is unaffected by second pass")
		}
	})
}
