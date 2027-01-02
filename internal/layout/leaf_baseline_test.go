package layout

import (
	"math"
	"testing"
)

type testBaselineLeaf struct {
	measureCalls  int
	baselineCalls int
	lastContent   Size[float32]
	measure       func(known Size[float32], available Size[AvailableSpace]) Size[float32]
	baselines     func(content Size[float32]) LeafBaselines
}

func (l *testBaselineLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	l.measureCalls++
	return l.measure(known, available)
}

func (l *testBaselineLeaf) Baselines(content Size[float32]) LeafBaselines {
	l.baselineCalls++
	l.lastContent = content
	return l.baselines(content)
}

func TestLeafBaseline(t *testing.T) {
	t.Run("measure_func_adapter_and_typed_nil", func(t *testing.T) {
		tree := NewTree()
		var typedNil MeasureFunc
		empty := tree.NewLeaf(DefaultStyle(), typedNil)
		if tree.nodes[empty].leaf != nil {
			t.Fatal("typed-nil MeasureFunc was not normalized to nil Leaf")
		}
		tree.SetLeaf(empty, typedNil)
		if tree.nodes[empty].leaf != nil {
			t.Fatal("SetLeaf did not normalize typed-nil MeasureFunc to nil")
		}

		mf := fixedMeasure(40, 20)
		if got := mf.Baselines(Size[float32]{Width: 40, Height: 20}); got != (LeafBaselines{}) {
			t.Fatalf("MeasureFunc.Baselines = %+v, want zero LeafBaselines", got)
		}
		a := tree.NewLeaf(DefaultStyle(), mf)
		b := tree.NewLeaf(DefaultStyle(), fixedMeasure(40, 30))
		rowStyle := DefaultStyle()
		rowStyle.AlignItems = AlignItemsBaseline
		root := tree.NewNode(rowStyle, a, b)
		mustCompute(t, tree, root, definiteAvailable(200, 100), Options{})

		// MeasureFunc reports no baseline, so items fall back to border-box bottom.
		if got, want := tree.Layout(a).Location.Y, float32(10); got != want {
			t.Fatalf("MeasureFunc fallback Y = %v, want %v", got, want)
		}
		if got, want := tree.Layout(b).Location.Y, float32(0); got != want {
			t.Fatalf("taller MeasureFunc Y = %v, want %v", got, want)
		}
	})

	t.Run("zero_value_last_reserved_and_nonfinite_sanitization", func(t *testing.T) {
		// HasFirst=false ignores First; HasLast=true does not alter first-baseline alignment;
		// NaN/Inf First falls back to bottom edge; First=0 with HasFirst=true is valid (not treated as none).
		cases := []struct {
			name      string
			baselines LeafBaselines
			wantAY    float32 // relative to B (height=30, first baseline=20)
			wantBY    float32
		}{
			{
				name:      "HasFirst_false_ignores_First",
				baselines: LeafBaselines{First: 5, Last: 5, HasFirst: false, HasLast: true},
				// A falls back to bottom (height=40), B has baseline 20 -> A at 0, B at 20
				wantAY: 0,
				wantBY: 20,
			},
			{
				name:      "First_zero_is_valid",
				baselines: LeafBaselines{First: 0, Last: 35, HasFirst: true, HasLast: true},
				// A baseline=0, B baseline=20 -> A moves down 20
				wantAY: 20,
				wantBY: 0,
			},
			{
				name:      "NaN_First_falls_back",
				baselines: LeafBaselines{First: float32(math.NaN()), HasFirst: true},
				wantAY:    0,
				wantBY:    20,
			},
			{
				name:      "Inf_First_falls_back",
				baselines: LeafBaselines{First: float32(math.Inf(1)), HasFirst: true},
				wantAY:    0,
				wantBY:    20,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tree := NewTree()
				a := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
					measure:   fixedMeasure(30, 40),
					baselines: func(Size[float32]) LeafBaselines { return tc.baselines },
				})
				b := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
					measure: fixedMeasure(30, 30),
					baselines: func(Size[float32]) LeafBaselines {
						return LeafBaselines{First: 20, Last: 28, HasFirst: true, HasLast: true}
					},
				})
				rowStyle := DefaultStyle()
				rowStyle.AlignItems = AlignItemsBaseline
				root := tree.NewNode(rowStyle, a, b)
				mustCompute(t, tree, root, definiteAvailable(200, 200), Options{})

				if got := tree.Layout(a).Location.Y; got != tc.wantAY {
					t.Fatalf("a.Y = %v, want %v", got, tc.wantAY)
				}
				if got := tree.Layout(b).Location.Y; got != tc.wantBY {
					t.Fatalf("b.Y = %v, want %v", got, tc.wantBY)
				}
			})
		}
	})

	t.Run("content_box_argument_and_size_only_query", func(t *testing.T) {
		tree := NewTree()
		// Simulate a centered single-line text field: explicit outer height 36,
		// top border 1, bottom border 1, top padding 4, bottom padding 4 -> content height 26,
		// centered baseline at content.Height/2 + 4 = 17, outer baseline = 1+4+17 = 22.
		fieldLeaf := &testBaselineLeaf{
			measure: fixedMeasure(100, 14),
			baselines: func(content Size[float32]) LeafBaselines {
				return LeafBaselines{First: content.Height/2 + 4, HasFirst: true}
			},
		}
		fs := DefaultStyle()
		fs.Size = lengthSize(120, 36)
		fs.Border = Rect[Dimension]{Top: Length(1), Bottom: Length(1), Left: Length(2), Right: Length(2)}
		fs.Padding = Rect[Dimension]{Top: Length(4), Bottom: Length(4), Left: Length(6), Right: Length(6)}
		field := tree.NewLeaf(fs, fieldLeaf)

		// Plain text leaf (no padding/border) with first baseline at 12.
		labelLeaf := &testBaselineLeaf{
			measure:   fixedMeasure(50, 16),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 12, HasFirst: true} },
		}
		label := tree.NewLeaf(DefaultStyle(), labelLeaf)

		rowStyle := DefaultStyle()
		rowStyle.AlignItems = AlignItemsBaseline
		// Wrap in an outer column so the row is measured in runModeComputeSize first.
		row := tree.NewNode(rowStyle, label, field)
		colStyle := DefaultStyle()
		colStyle.FlexDirection = FlexDirectionColumn
		colStyle.AlignItems = AlignItemsFlexStart
		root := tree.NewNode(colStyle, row)

		mustCompute(t, tree, root, definiteAvailable(400, 200), Options{})

		wantContent := Size[float32]{Width: 104, Height: 26}
		if fieldLeaf.lastContent != wantContent {
			t.Fatalf("Baselines content = %+v, want %+v", fieldLeaf.lastContent, wantContent)
		}
		// field baseline from border-box top = 1 + 4 + (26/2 + 4) = 22; label baseline = 12 -> label.Y = 10.
		if got := tree.Layout(label).Location.Y; got != 10 {
			t.Fatalf("label.Y = %v, want 10", got)
		}
		if got := tree.Layout(field).Location.Y; got != 0 {
			t.Fatalf("field.Y = %v, want 0", got)
		}

		// When a parent does not use baseline alignment, runModeComputeSize must not invoke Baselines.
		tree2 := NewTree()
		probe := &testBaselineLeaf{
			measure:   fixedMeasure(40, 20),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 10, HasFirst: true} },
		}
		leafID := tree2.NewLeaf(DefaultStyle(), probe)
		// Call computeChildLayout in ComputeSize directly to verify Baselines is skipped.
		_ = tree2.measureChildSizeBoth(leafID, sizeNone, sizeNone, availSizeFromPublic(definiteAvailable(100, 100), 1), sizingModeInherentSize, 0)
		if probe.baselineCalls != 0 {
			t.Fatalf("Baselines called %d times during runModeComputeSize, want 0", probe.baselineCalls)
		}
	})

	t.Run("flex_nested_propagation_and_scroll_clamp", func(t *testing.T) {
		tree := NewTree()
		// Column with top padding 6 containing a leaf with baseline 11 -> container baseline 17.
		innerLeaf := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure:   fixedMeasure(60, 16),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 11, HasFirst: true} },
		})
		colStyle := DefaultStyle()
		colStyle.FlexDirection = FlexDirectionColumn
		colStyle.Padding.Top = Length(6)
		col := tree.NewNode(colStyle, innerLeaf)

		// Sibling leaf with baseline 25.
		other := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure:   fixedMeasure(40, 32),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 25, HasFirst: true} },
		})

		// Non-participating item with AlignSelfFlexStart stays at y=0.
		topItem := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 10))
		topStyle := DefaultStyle()
		topStyle.AlignSelf = AlignSelfFlexStart
		tree.SetStyle(topItem, topStyle)

		// Scroll container leaf reporting baseline outside its box gets clamped to [0, height].
		scrollStyle := DefaultStyle()
		scrollStyle.Size = lengthSize(30, 18)
		scrollStyle.Overflow.Y = OverflowScroll
		scrolled := tree.NewLeaf(scrollStyle, &testBaselineLeaf{
			measure:   fixedMeasure(30, 50),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 40, HasFirst: true} },
		})

		rowStyle := DefaultStyle()
		rowStyle.AlignItems = AlignItemsBaseline
		root := tree.NewNode(rowStyle, col, other, topItem, scrolled)
		mustCompute(t, tree, root, definiteAvailable(300, 200), Options{})

		// maxBaseline = 25 (from other).
		// col baseline = 17 -> col.Y = 8, so innerLeaf viewport Y = 8 + 6 = 14, baseline = 14+11 = 25.
		if got := tree.Layout(col).Location.Y; got != 8 {
			t.Fatalf("col.Y = %v, want 8", got)
		}
		if got := tree.Layout(other).Location.Y; got != 0 {
			t.Fatalf("other.Y = %v, want 0", got)
		}
		if got := tree.Layout(topItem).Location.Y; got != 0 {
			t.Fatalf("topItem.Y = %v, want 0", got)
		}
		// scrolled height = 18, reported baseline 40 clamped to 18 -> scrolled.Y = 25 - 18 = 7.
		if got := tree.Layout(scrolled).Location.Y; got != 7 {
			t.Fatalf("scrolled.Y = %v, want 7", got)
		}
		// Row height = max(25 + (22-17), 32) = 32? Wait: col height=22, bottom below baseline=5 -> 25+5=30;
		// other height=32, bottom below baseline=7 -> 25+7=32; scrolled height=18, bottom=0 -> 25.
		if got := tree.Layout(root).Size.Height; got != 32 {
			t.Fatalf("root.Size.Height = %v, want 32", got)
		}
	})

	t.Run("grid_baseline_alignment_and_propagation", func(t *testing.T) {
		tree := NewTree()
		label := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure:   fixedMeasure(50, 16),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 12, HasFirst: true} },
		})
		// Tall cell (height 40) with baseline at 30.
		boxStyle := DefaultStyle()
		boxStyle.Size = lengthSize(80, 40)
		boxStyle.Padding.Top = Length(8)
		box := tree.NewLeaf(boxStyle, &testBaselineLeaf{
			measure:   fixedMeasure(80, 24),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 22, HasFirst: true} },
		})

		gridStyle := DefaultStyle()
		gridStyle.Display = DisplayGrid
		gridStyle.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackAuto()),
			GridTemplateSingle(TrackAuto()),
		)
		gridStyle.AlignItems = AlignItemsBaseline
		grid := tree.NewNode(gridStyle, label, box)

		// Outer flex row aligns grid with a tall sibling whose baseline is 42.
		tall := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure:   fixedMeasure(20, 50),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 42, HasFirst: true} },
		})
		outerStyle := DefaultStyle()
		outerStyle.AlignItems = AlignItemsBaseline
		root := tree.NewNode(outerStyle, grid, tall)
		mustCompute(t, tree, root, definiteAvailable(300, 200), Options{})

		// Inside grid: box baseline = 8 + 22 = 30, label baseline = 12 -> label.Y = 18, box.Y = 0.
		if got := tree.Layout(label).Location.Y; got != 18 {
			t.Fatalf("grid label.Y = %v, want 18", got)
		}
		if got := tree.Layout(box).Location.Y; got != 0 {
			t.Fatalf("grid box.Y = %v, want 0", got)
		}
		// Grid exposes first baseline = 30; tall has baseline 42 -> grid.Y = 12.
		if got := tree.Layout(grid).Location.Y; got != 12 {
			t.Fatalf("outer grid.Y = %v, want 12", got)
		}
	})
}

func TestPersistentRevalidateBaselineOnlyChange(t *testing.T) {
	tree := NewTree()
	baseA := float32(10)
	// Fixed outer size so Measure answers never change, only Baselines changes.
	leafStyle := DefaultStyle()
	leafStyle.Size = lengthSize(50, 30)
	a := tree.NewLeaf(leafStyle, &testBaselineLeaf{
		measure: fixedMeasure(50, 30),
		baselines: func(Size[float32]) LeafBaselines {
			return LeafBaselines{First: baseA, HasFirst: true}
		},
	})
	b := tree.NewLeaf(leafStyle, &testBaselineLeaf{
		measure: fixedMeasure(50, 30),
		baselines: func(Size[float32]) LeafBaselines {
			return LeafBaselines{First: 20, HasFirst: true}
		},
	})
	rowStyle := DefaultStyle()
	rowStyle.AlignItems = AlignItemsBaseline
	rowStyle.Size = lengthSize(300, 200)
	row := tree.NewNode(rowStyle, a, b)
	root := row
	available := definiteAvailable(300, 200)
	mustCompute(t, tree, root, available, Options{RoundingScale: 1})
	if got := tree.Layout(a).Location.Y; got != 10 {
		t.Fatalf("initial a.Y = %v, want 10", got)
	}
	if got := tree.Layout(b).Location.Y; got != 0 {
		t.Fatalf("initial b.Y = %v, want 0", got)
	}

	// Change only a's baseline from 10 to 25 (size stays 50x30).
	baseA = 25
	tree.MarkDirty(a)
	compareFreshLayout(t, tree, root, available, Options{RoundingScale: 1})
	if got := tree.Layout(a).Location.Y; got != 0 {
		t.Fatalf("updated a.Y = %v, want 0", got)
	}
	if got := tree.Layout(b).Location.Y; got != 5 {
		t.Fatalf("updated b.Y = %v, want 5", got)
	}

	// MarkDirty with unchanged size and unchanged baseline must not recompute parent.
	rowGen := tree.nodes[row].cacheGen
	tree.MarkDirty(a)
	compareFreshLayout(t, tree, root, available, Options{RoundingScale: 1})
	if tree.nodes[row].cacheGen != rowGen {
		t.Fatal("unchanged size and baseline unexpectedly recomputed parent")
	}

	t.Run("grid_baseline_change_revalidates", func(t *testing.T) {
		gt := NewTree()
		gBaseA := float32(10)
		ga := gt.NewLeaf(leafStyle, &testBaselineLeaf{
			measure: fixedMeasure(50, 30),
			baselines: func(Size[float32]) LeafBaselines {
				return LeafBaselines{First: gBaseA, HasFirst: true}
			},
		})
		gb := gt.NewLeaf(leafStyle, &testBaselineLeaf{
			measure: fixedMeasure(50, 30),
			baselines: func(Size[float32]) LeafBaselines {
				return LeafBaselines{First: 20, HasFirst: true}
			},
		})
		gridStyle := DefaultStyle()
		gridStyle.Display = DisplayGrid
		gridStyle.Direction = DirectionRTL
		gridStyle.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackAuto()),
			GridTemplateSingle(TrackAuto()),
		)
		gridStyle.AlignItems = AlignItemsBaseline
		grid := gt.NewNode(gridStyle, ga, gb)
		outer := gt.NewNode(DefaultStyle(), grid)
		mustCompute(t, gt, outer, available, Options{RoundingScale: 1})
		if got := gt.Layout(ga).Location.Y; got != 10 {
			t.Fatalf("initial grid ga.Y = %v, want 10", got)
		}

		gBaseA = 26
		gt.MarkDirty(ga)
		compareFreshLayout(t, gt, outer, available, Options{RoundingScale: 1})
		if got := gt.Layout(ga).Location.Y; got != 0 {
			t.Fatalf("updated grid ga.Y = %v, want 0", got)
		}
		if got := gt.Layout(gb).Location.Y; got != 6 {
			t.Fatalf("updated grid gb.Y = %v, want 6", got)
		}
	})
}
