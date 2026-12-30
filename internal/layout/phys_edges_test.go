package layout

import (
	"math"
	"slices"
	"testing"
	"unsafe"
)

func mustPhysGeom(t *testing.T, tree *Tree, id NodeID) PhysicalGeometry {
	t.Helper()
	g, ok := tree.PhysicalGeometry(id)
	if !ok {
		t.Fatalf("PhysicalGeometry(%d) returned !ok", id)
	}
	return g
}

func assertNoHorizOverflow(t *testing.T, label string, g PhysicalGeometry) {
	t.Helper()
	if g.Overflow.Extent.Left != 0 || g.Overflow.Extent.Right != 0 ||
		g.Overflow.PixelExtent.Left != 0 || g.Overflow.PixelExtent.Right != 0 ||
		g.Overflow.Flags&(PhysicalOverflowLeft|PhysicalOverflowRight) != 0 {
		t.Fatalf("%s: unexpected horizontal overflow: %+v", label, g.Overflow)
	}
}

func TestPhysEdgesZeroGrowRTLFixedWidthRow(t *testing.T) {
	// FOLLOWUPS #136 case 3: orig.X=14, w=500, 2 phys border, scale=1.75.
	// Classic float32 content-box recomputation flips the end edge between 897 and 898.
	const scale = float32(1.75)
	const originX = float32(14)
	borderLen := float32(2.0 / float64(scale)) // quantizes to exact 2 phys px under Q5=A

	tree := NewTree()
	rowStyle := DefaultStyle()
	rowStyle.Direction = DirectionRTL
	rowStyle.Size = lengthSize(500, 32)
	rowStyle.Border = edges(Length(borderLen))

	itemAStyle := DefaultStyle()
	itemAStyle.Size = lengthSize(180, 24)
	itemAStyle.FlexShrink = 0
	itemBStyle := DefaultStyle()
	itemBStyle.Size = lengthSize(300, 24)
	itemBStyle.FlexShrink = 0
	// A 100%-wide single-child RTL row also stays flush on all four edges.
	fullStyle := DefaultStyle()
	fullStyle.Size = Size[Dimension]{Width: Percent(1), Height: Length(24)}
	fullStyle.FlexShrink = 0

	a := tree.NewLeaf(itemAStyle, nil)
	b := tree.NewLeaf(itemBStyle, nil)
	row := tree.NewNode(rowStyle, a, b)

	fullChild := tree.NewLeaf(fullStyle, nil)
	fullRow := tree.NewNode(rowStyle, fullChild)

	for _, tc := range []struct {
		name string
		root NodeID
	}{
		{"fixed_items_rtl", row},
		{"percent_100_rtl", fullRow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mustCompute(t, tree, tc.root, definiteAvailable(500, 32), Options{
				RoundingScale:  scale,
				RoundingOrigin: Point[float32]{X: originX},
			})
			rg := mustPhysGeom(t, tree, tc.root)
			// (14)*1.75 = 24.5 -> 25; (14+500)*1.75 = 899.5 -> 900.
			// Exact Q5=A border = 2 -> PaddingBox/ContentBox = [27, 898].
			if rg.BorderBox.X0 != 25 || rg.BorderBox.X1 != 900 {
				t.Fatalf("row BorderBox X = [%d,%d], want [25,900]", rg.BorderBox.X0, rg.BorderBox.X1)
			}
			if rg.BorderWidths != (Rect[int32]{Left: 2, Right: 2, Top: 2, Bottom: 2}) {
				t.Fatalf("row BorderWidths = %+v, want all 2", rg.BorderWidths)
			}
			if rg.PaddingBox.X0 != 27 || rg.PaddingBox.X1 != 898 {
				t.Fatalf("row PaddingBox X = [%d,%d], want [27,898]", rg.PaddingBox.X0, rg.PaddingBox.X1)
			}
			if rg.ContentBox != rg.PaddingBox || rg.Scrollport != rg.ContentBox {
				t.Fatalf("row boxes mismatch: pad=%+v content=%+v sp=%+v", rg.PaddingBox, rg.ContentBox, rg.Scrollport)
			}
			if tc.root == row {
				ga := mustPhysGeom(t, tree, a)
				gb := mustPhysGeom(t, tree, b)
				if ga.BorderBox.X1 != rg.ContentBox.X1 {
					t.Fatalf("RTL first item right %d != ContentBox.X1 %d", ga.BorderBox.X1, rg.ContentBox.X1)
				}
				if gb.BorderBox.X1 != ga.BorderBox.X0 {
					t.Fatalf("RTL sibling seam: b.X1=%d != a.X0=%d", gb.BorderBox.X1, ga.BorderBox.X0)
				}
				assertNoHorizOverflow(t, "fixed_items_rtl", rg)
				if rg.Overflow.HasRealOverflow {
					t.Fatalf("fixed_items_rtl HasRealOverflow=true: %+v", rg.Overflow)
				}
			} else {
				gf := mustPhysGeom(t, tree, fullChild)
				if gf.BorderBox.X0 != rg.ContentBox.X0 || gf.BorderBox.X1 != rg.ContentBox.X1 {
					t.Fatalf("RTL 100%% child X=[%d,%d] != ContentBox X=[%d,%d]",
						gf.BorderBox.X0, gf.BorderBox.X1, rg.ContentBox.X0, rg.ContentBox.X1)
				}
				assertNoHorizOverflow(t, "percent_100_rtl", rg)
			}
			// Stage A compatibility: PhysicalContentBox returns the same box & gen.
			cb, gen, ok := tree.PhysicalContentBox(tc.root)
			if !ok || cb != rg.ContentBox || gen != rg.Generation {
				t.Fatalf("PhysicalContentBox=(%+v, %d, %v), want (%+v, %d, true)", cb, gen, ok, rg.ContentBox, rg.Generation)
			}
		})
	}
}

func TestPhysEdgesSingleGrowStandardThreeColLTR(t *testing.T) {
	// FOLLOWUPS #136 case 2: [80, Grow(1), 80], w=300, pad=10, 1 phys border, scale=1.75.
	const scale = float32(1.75)
	for _, tc := range []struct {
		name      string
		gap       float32
		marginMid float32
		reverse   bool
	}{
		{"plain", 0, 0, false},
		{"with_gap", 6, 0, false},
		{"with_gap_and_margin", 4, 3, false},
		{"row_reverse", 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			leftS := DefaultStyle()
			leftS.Size = lengthSize(80, 24)
			leftS.FlexShrink = 0
			midS := DefaultStyle()
			midS.FlexGrow = 1
			midS.FlexBasis = Length(0)
			midS.Size.Height = Length(20)
			midS.Margin = Rect[Dimension]{
				Left:   Length(tc.marginMid),
				Right:  Length(tc.marginMid),
				Top:    Length(0),
				Bottom: Length(0),
			}
			leftS.Size = lengthSize(80, 20)
			rightS := leftS

			left := tree.NewLeaf(leftS, nil)
			mid := tree.NewLeaf(midS, nil)
			right := tree.NewLeaf(rightS, nil)

			rowS := DefaultStyle()
			rowS.Size = lengthSize(300, 44)
			rowS.Padding = edges(Length(10))
			rowS.Border = edges(Length(1))
			rowS.Gap.Width = Length(tc.gap)
			if tc.reverse {
				rowS.FlexDirection = FlexDirectionRowReverse
			}
			row := tree.NewNode(rowS, left, mid, right)

			mustCompute(t, tree, row, definiteAvailable(300, 44), Options{RoundingScale: scale})
			rg := mustPhysGeom(t, tree, row)
			lg := mustPhysGeom(t, tree, left)
			mg := mustPhysGeom(t, tree, mid)
			rgt := mustPhysGeom(t, tree, right)

			if rg.BorderWidths != (Rect[int32]{Left: 1, Right: 1, Top: 1, Bottom: 1}) {
				t.Fatalf("row BorderWidths=%+v, want all 1", rg.BorderWidths)
			}
			if rg.PaddingBox.X0 != rg.BorderBox.X0+1 || rg.PaddingBox.X1 != rg.BorderBox.X1-1 {
				t.Fatalf("PaddingBox X=%+v does not match BorderBox %+v inset by 1", rg.PaddingBox, rg.BorderBox)
			}
			if tc.reverse {
				if rgt.BorderBox.X0 != rg.ContentBox.X0 {
					t.Fatalf("row-reverse first visual X0=%d != ContentBox.X0=%d", rgt.BorderBox.X0, rg.ContentBox.X0)
				}
				if lg.BorderBox.X1 != rg.ContentBox.X1 {
					t.Fatalf("row-reverse last visual X1=%d != ContentBox.X1=%d", lg.BorderBox.X1, rg.ContentBox.X1)
				}
			} else {
				if lg.BorderBox.X0 != rg.ContentBox.X0 {
					t.Fatalf("left X0=%d != ContentBox.X0=%d", lg.BorderBox.X0, rg.ContentBox.X0)
				}
				if tc.gap == 0 && tc.marginMid == 0 {
					if lg.BorderBox.X1 != mg.BorderBox.X0 || mg.BorderBox.X1 != rgt.BorderBox.X0 {
						t.Fatalf("sibling seam gap: L=%+v M=%+v R=%+v", lg.BorderBox, mg.BorderBox, rgt.BorderBox)
					}
				}
				if rgt.BorderBox.X1 != rg.ContentBox.X1 {
					t.Fatalf("right X1=%d != ContentBox.X1=%d", rgt.BorderBox.X1, rg.ContentBox.X1)
				}
			}
			if rg.Overflow.HasRealOverflow {
				t.Fatalf("unexpected real overflow: %+v", rg.Overflow)
			}
		})
	}
}

func TestPhysEdgesMultiGrow15ItemsNoTailDrift(t *testing.T) {
	// FOLLOWUPS #136 case 1: 15 Grow(1) items, basis=0, w=50, scale=1.25.
	const scale = float32(1.25)
	tree := NewTree()
	itemS := DefaultStyle()
	itemS.FlexGrow = 1
	itemS.FlexBasis = Length(0)
	itemS.Size.Height = Length(20)

	items := make([]NodeID, 15)
	for i := range items {
		items[i] = tree.NewLeaf(itemS, nil)
	}
	rowS := DefaultStyle()
	rowS.Size = lengthSize(50, 20)
	row := tree.NewNode(rowS, items...)

	mustCompute(t, tree, row, definiteAvailable(50, 20), Options{RoundingScale: scale})
	rg := mustPhysGeom(t, tree, row)
	prevEnd := rg.ContentBox.X0
	for i, id := range items {
		ig := mustPhysGeom(t, tree, id)
		if ig.BorderBox.X0 != prevEnd {
			t.Fatalf("item %d X0=%d != prev X1=%d", i, ig.BorderBox.X0, prevEnd)
		}
		if ig.BorderBox.X1 < ig.BorderBox.X0 {
			t.Fatalf("item %d negative width: %+v", i, ig.BorderBox)
		}
		prevEnd = ig.BorderBox.X1
	}
	if prevEnd != rg.ContentBox.X1 {
		t.Fatalf("15xGrow(1) end=%d != ContentBox.X1=%d", prevEnd, rg.ContentBox.X1)
	}
	if rg.Overflow.HasRealOverflow {
		t.Fatalf("15xGrow(1) unexpected overflow: %+v", rg.Overflow)
	}
}

func TestPhysEdgesScrollViewAndContentBoxSeparation(t *testing.T) {
	const scale = float32(1.75)
	tree := NewTree()

	// ScrollView with padding, border, vertical scrollbar gutter, and flush Grow(1) row + OOF backdrop.
	svS := DefaultStyle()
	svS.Size = lengthSize(300, 120)
	svS.Padding = edges(Length(10))
	svS.Border = edges(Length(1))
	svS.Overflow.Y = OverflowScroll
	svS.ScrollbarWidth = 12
	svS.FlexDirection = FlexDirectionColumn

	rowS := DefaultStyle()
	rowS.Size.Height = Length(30)
	rowS.FlexShrink = 0
	leftS := DefaultStyle()
	leftS.Size = lengthSize(80, 30)
	leftS.FlexShrink = 0
	midS := DefaultStyle()
	midS.FlexGrow = 1
	midS.FlexBasis = Length(0)
	midS.Size.Height = Length(30)
	rightS := leftS

	row := tree.NewNode(rowS, tree.NewLeaf(leftS, nil), tree.NewLeaf(midS, nil), tree.NewLeaf(rightS, nil))

	bgS := DefaultStyle()
	bgS.Position = PositionAbsolute
	bgS.Inset = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
	bg := tree.NewLeaf(bgS, nil)

	sv := tree.NewNode(svS, row, bg)
	mustCompute(t, tree, sv, definiteAvailable(300, 120), Options{RoundingScale: scale})

	svg := mustPhysGeom(t, tree, sv)
	// ContentBox excludes border + padding ONLY; Scrollport additionally excludes scrollbar gutter (12*1.75=21).
	if svg.PaddingBox.X0 != svg.BorderBox.X0+1 || svg.PaddingBox.X1 != svg.BorderBox.X1-1 {
		t.Fatalf("PaddingBox=%+v vs BorderBox=%+v", svg.PaddingBox, svg.BorderBox)
	}
	if svg.ContentBox.X1-svg.Scrollport.X1 != 21 {
		t.Fatalf("ContentBox.X1 (%d) - Scrollport.X1 (%d) = %d, want 21 (12*1.75)",
			svg.ContentBox.X1, svg.Scrollport.X1, svg.ContentBox.X1-svg.Scrollport.X1)
	}
	rowG := mustPhysGeom(t, tree, row)
	if rowG.BorderBox.X1 != svg.Scrollport.X1 {
		t.Fatalf("row X1=%d != Scrollport.X1=%d", rowG.BorderBox.X1, svg.Scrollport.X1)
	}
	bgG := mustPhysGeom(t, tree, bg)
	if bgG.BorderBox.X1 != svg.PaddingBox.X1-21 {
		t.Fatalf("OOF backdrop X1=%d != scrollInner.X1=%d", bgG.BorderBox.X1, svg.PaddingBox.X1-21)
	}
	assertNoHorizOverflow(t, "ScrollView_flush_with_OOF", svg)
	if svg.Overflow.HasRealOverflow {
		t.Fatalf("ScrollView unexpected real overflow: %+v", svg.Overflow)
	}

	// RTL ScrollView places scrollbar gutter on the left edge of Scrollport.
	svS.Direction = DirectionRTL
	tree.SetStyle(sv, svS)
	mustCompute(t, tree, sv, definiteAvailable(300, 120), Options{RoundingScale: scale})
	rtlG := mustPhysGeom(t, tree, sv)
	if rtlG.Scrollport.X0-rtlG.ContentBox.X0 != 21 || rtlG.Scrollport.X1 != rtlG.ContentBox.X1 {
		t.Fatalf("RTL Scrollport=%+v vs ContentBox=%+v, want left gutter 21", rtlG.Scrollport, rtlG.ContentBox)
	}
	assertNoHorizOverflow(t, "RTL_ScrollView_flush", rtlG)
}

func TestPhysEdgesGridBaselineShimAndOOF(t *testing.T) {
	const scale = float32(1.75)

	t.Run("fr_tracks_and_rtl_grid_no_fake_overflow", func(t *testing.T) {
		for _, rtl := range []bool{false, true} {
			tree := NewTree()
			gridS := DefaultStyle()
			gridS.Display = DisplayGrid
			gridS.Size = lengthSize(301, 80)
			gridS.Padding = edges(Length(7))
			gridS.Border = edges(Length(1))
			gridS.Gap = Size[Dimension]{Width: Length(5), Height: Length(4)}
			if rtl {
				gridS.Direction = DirectionRTL
			}
			gridS.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackLength(60)),
				GridTemplateSingle(TrackFlex(1)),
				GridTemplateSingle(TrackFlex(2)),
			)
			gridS.GridTemplateRows = NewGridTemplateTracks(
				GridTemplateSingle(TrackFlex(1)),
			)

			c1 := tree.NewLeaf(DefaultStyle(), nil)
			c2 := tree.NewLeaf(DefaultStyle(), nil)
			c3 := tree.NewLeaf(DefaultStyle(), nil)
			oofS := DefaultStyle()
			oofS.Position = PositionAbsolute
			oofS.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(4)}
			oofS.GridRow = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(2)}
			oofS.Inset = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
			oof := tree.NewLeaf(oofS, nil)

			grid := tree.NewNode(gridS, c1, c2, c3, oof)
			mustCompute(t, tree, grid, definiteAvailable(301, 80), Options{RoundingScale: scale})

			gg := mustPhysGeom(t, tree, grid)
			g1 := mustPhysGeom(t, tree, c1)
			g2 := mustPhysGeom(t, tree, c2)
			g3 := mustPhysGeom(t, tree, c3)
			goof := mustPhysGeom(t, tree, oof)

			if rtl {
				if g1.BorderBox.X1 != gg.ContentBox.X1 || g3.BorderBox.X0 != gg.ContentBox.X0 {
					t.Fatalf("RTL grid edges mismatch: content=[%d,%d] c1=%+v c3=%+v",
						gg.ContentBox.X0, gg.ContentBox.X1, g1.BorderBox, g3.BorderBox)
				}
				if goof.BorderBox.X0 != g3.BorderBox.X0 || goof.BorderBox.X1 != g2.BorderBox.X1 {
					t.Fatalf("RTL grid OOF mismatch: oof=%+v c2=%+v c3=%+v", goof.BorderBox, g2.BorderBox, g3.BorderBox)
				}
			} else {
				if g1.BorderBox.X0 != gg.ContentBox.X0 || g3.BorderBox.X1 != gg.ContentBox.X1 {
					t.Fatalf("LTR grid edges mismatch: content=[%d,%d] c1=%+v c3=%+v",
						gg.ContentBox.X0, gg.ContentBox.X1, g1.BorderBox, g3.BorderBox)
				}
				if goof.BorderBox.X0 != g2.BorderBox.X0 || goof.BorderBox.X1 != g3.BorderBox.X1 {
					t.Fatalf("LTR grid OOF mismatch: oof=%+v c2=%+v c3=%+v", goof.BorderBox, g2.BorderBox, g3.BorderBox)
				}
			}
			if gg.Overflow.HasRealOverflow {
				t.Fatalf("grid rtl=%v unexpected overflow: %+v", rtl, gg.Overflow)
			}
		}
	})

	t.Run("grid_baseline_shim_committed_once", func(t *testing.T) {
		tree := NewTree()
		a := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure:   fixedMeasure(40, 20),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 10, HasFirst: true} },
		})
		b := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure:   fixedMeasure(40, 30),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 22, HasFirst: true} },
		})
		gridS := DefaultStyle()
		gridS.Display = DisplayGrid
		gridS.AlignItems = AlignItemsBaseline
		gridS.Size = lengthSize(120, 60)
		gridS.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(2), TrackFlex(1)))
		grid := tree.NewNode(gridS, a, b)
		mustCompute(t, tree, grid, definiteAvailable(120, 60), Options{RoundingScale: scale})

		ga := mustPhysGeom(t, tree, a)
		gb := mustPhysGeom(t, tree, b)
		// Shim on item a is 12 logical px -> 21 physical px at 1.75x.
		if ga.BorderBox.Y0-gb.BorderBox.Y0 != 21 {
			t.Fatalf("baseline shim delta=%d, want 21 (a=%+v b=%+v)", ga.BorderBox.Y0-gb.BorderBox.Y0, ga.BorderBox, gb.BorderBox)
		}
		assertNoHorizOverflow(t, "grid_baseline_shim", mustPhysGeom(t, tree, grid))
	})

	t.Run("grid_alignment_end_and_space_between_no_tail_drift", func(t *testing.T) {
		for _, align := range []AlignContent{AlignContentEnd, AlignContentSpaceBetween} {
			tree := NewTree()
			gridS := DefaultStyle()
			gridS.Display = DisplayGrid
			gridS.Size = lengthSize(250, 40)
			gridS.JustifyContent = align
			gridS.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackLength(60)),
				GridTemplateSingle(TrackLength(60)),
				GridTemplateSingle(TrackLength(60)),
			)
			c1 := tree.NewLeaf(DefaultStyle(), nil)
			c2 := tree.NewLeaf(DefaultStyle(), nil)
			c3 := tree.NewLeaf(DefaultStyle(), nil)
			grid := tree.NewNode(gridS, c1, c2, c3)
			mustCompute(t, tree, grid, definiteAvailable(250, 40), Options{RoundingScale: 1.5})
			gg := mustPhysGeom(t, tree, grid)
			g3 := mustPhysGeom(t, tree, c3)
			if g3.BorderBox.X1 != gg.ContentBox.X1 {
				t.Fatalf("align=%d c3.X1=%d != ContentBox.X1=%d", align, g3.BorderBox.X1, gg.ContentBox.X1)
			}
			if gg.Overflow.HasRealOverflow {
				t.Fatalf("align=%d unexpected overflow: %+v", align, gg.Overflow)
			}
		}
	})
}

func TestPhysEdgesRealOverflowPreservedAndClampGuards(t *testing.T) {
	t.Run("subpixel_0.4_and_0.6_and_1px_content_overflow", func(t *testing.T) {
		for _, extra := range []float32{0.4, 0.6, 1.0} {
			tree := NewTree()
			childS := DefaultStyle()
			childS.Size = lengthSize(100+extra, 20)
			childS.FlexShrink = 0
			child := tree.NewLeaf(childS, nil)
			rowS := DefaultStyle()
			rowS.Size = lengthSize(100, 20)
			row := tree.NewNode(rowS, child)

			mustCompute(t, tree, row, definiteAvailable(100, 20), Options{RoundingScale: 1})
			rg := mustPhysGeom(t, tree, row)
			if !rg.Overflow.HasRealOverflow {
				t.Fatalf("extra=%v: expected HasRealOverflow=true, got %+v", extra, rg.Overflow)
			}
			if rg.Overflow.Flags&(PhysicalOverflowRight|PhysicalOverflowSourceContent) != (PhysicalOverflowRight | PhysicalOverflowSourceContent) {
				t.Fatalf("extra=%v: unexpected flags %#x", extra, rg.Overflow.Flags)
			}
			if math.Abs(rg.Overflow.Extent.Right-float64(extra)) > 1e-5 {
				t.Fatalf("extra=%v: Extent.Right=%v, want %v", extra, rg.Overflow.Extent.Right, extra)
			}
			if extra == 0.4 && rg.Overflow.PixelExtent.Right != 0 {
				t.Fatalf("extra=0.4: PixelExtent.Right=%d, want 0 while continuous extent stays positive", rg.Overflow.PixelExtent.Right)
			}
			if extra >= 0.6 && rg.Overflow.PixelExtent.Right != 1 {
				t.Fatalf("extra=%v: PixelExtent.Right=%d, want 1", extra, rg.Overflow.PixelExtent.Right)
			}
		}
	})

	t.Run("flex_min_violation_overflow_not_swallowed", func(t *testing.T) {
		tree := NewTree()
		aS := DefaultStyle()
		aS.FlexGrow = 1
		aS.FlexShrink = 1
		aS.FlexBasis = Length(200)
		aS.MinSize.Width = Length(150)
		bS := aS
		bS.MinSize.Width = Length(150.6)
		a := tree.NewLeaf(aS, nil)
		b := tree.NewLeaf(bS, nil)
		rowS := DefaultStyle()
		rowS.Size = lengthSize(300, 24)
		row := tree.NewNode(rowS, a, b)

		mustCompute(t, tree, row, definiteAvailable(300, 24), Options{RoundingScale: 1})
		rg := mustPhysGeom(t, tree, row)
		wantFlags := PhysicalOverflowRight | PhysicalOverflowSourceContent | PhysicalOverflowSourceFlexViolation
		if !rg.Overflow.HasRealOverflow || rg.Overflow.Flags&wantFlags != wantFlags {
			t.Fatalf("flex min violation overflow=%+v, want flags %#x", rg.Overflow, wantFlags)
		}
		if math.Abs(rg.Overflow.Extent.Right-0.6) > 1e-4 {
			t.Fatalf("flex min violation Extent.Right=%v, want ~0.6", rg.Overflow.Extent.Right)
		}
	})

	t.Run("flex_max_clamped_all_items_leaves_underflow", func(t *testing.T) {
		tree := NewTree()
		itemS := DefaultStyle()
		itemS.FlexGrow = 1
		itemS.FlexBasis = Length(0)
		itemS.MaxSize.Width = Length(100)
		a := tree.NewLeaf(itemS, nil)
		b := tree.NewLeaf(itemS, nil)
		rowS := DefaultStyle()
		rowS.Size = lengthSize(300, 20)
		row := tree.NewNode(rowS, a, b)
		mustCompute(t, tree, row, definiteAvailable(300, 20), Options{RoundingScale: 1.5})
		rg := mustPhysGeom(t, tree, row)
		bg := mustPhysGeom(t, tree, b)
		if bg.BorderBox.X1 != 300 || rg.Overflow.HasRealOverflow {
			t.Fatalf("all max-clamped items should end at 300 without overflow: b=%+v ovf=%+v", bg.BorderBox, rg.Overflow)
		}
	})

	t.Run("negative_margin_overlap_and_left_overflow", func(t *testing.T) {
		tree := NewTree()
		aS := DefaultStyle()
		aS.Size = lengthSize(60, 20)
		aS.Margin.Left = Length(-10)
		aS.Margin.Right = Length(-15)
		aS.FlexShrink = 0
		bS := DefaultStyle()
		bS.Size = lengthSize(80, 20)
		bS.FlexShrink = 0
		a := tree.NewLeaf(aS, nil)
		b := tree.NewLeaf(bS, nil)
		rowS := DefaultStyle()
		rowS.Size = lengthSize(100, 20)
		row := tree.NewNode(rowS, a, b)
		mustCompute(t, tree, row, definiteAvailable(100, 20), Options{RoundingScale: 1})
		rg := mustPhysGeom(t, tree, row)
		if rg.Overflow.Extent.Left != 10 || rg.Overflow.Extent.Right != 15 {
			t.Fatalf("negative margin overflow=%+v, want Left=10 Right=15", rg.Overflow)
		}
		if rg.Overflow.Flags&(PhysicalOverflowLeft|PhysicalOverflowRight) != (PhysicalOverflowLeft | PhysicalOverflowRight) {
			t.Fatalf("unexpected flags %#x", rg.Overflow.Flags)
		}
	})

	t.Run("int32_overflow_marks_invalid_or_saturates_extent", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size = lengthSize(40, 20)
		n := tree.NewLeaf(s, nil)
		mustCompute(t, tree, n, definiteAvailable(40, 20), Options{
			RoundingScale:  2,
			RoundingOrigin: Point[float32]{X: 1e12},
		})
		if _, ok := tree.PhysicalGeometry(n); ok {
			t.Fatal("expected PhysicalGeometry !ok for out-of-int32 coordinate")
		}

		// Valid container with wildly overflowing child saturates PixelExtent to MaxInt32 (never 0).
		farS := DefaultStyle()
		farS.Position = PositionAbsolute
		farS.Inset = Rect[Dimension]{Left: Length(1e12), Top: Length(0), Right: Auto(), Bottom: Auto()}
		farS.Size = lengthSize(20, 20)
		far := tree.NewLeaf(farS, nil)
		rootS := DefaultStyle()
		rootS.Size = lengthSize(100, 100)
		root := tree.NewNode(rootS, far)
		mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: 1})
		rg := mustPhysGeom(t, tree, root)
		if !rg.Overflow.HasRealOverflow || rg.Overflow.PixelExtent.Right != math.MaxInt32-100 {
			t.Fatalf("expected saturated MaxInt32-100 overflow on root, got %+v", rg.Overflow)
		}
		if _, ok := tree.PhysicalGeometry(far); ok {
			t.Fatal("expected far OOF child PhysicalGeometry !ok")
		}
	})
}

func TestPhysEdgesLifecycleRollbackAndAllocGuards(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(node{}) != 1024 {
		t.Fatalf("unsafe.Sizeof(node{}) = %d, want 1024", unsafe.Sizeof(node{}))
	}

	t.Run("scale_zero_allocs_nothing_and_returns_false", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size = lengthSize(40, 20)
		s.Border = edges(Length(1))
		n := tree.NewLeaf(s, nil)
		r := tree.NewNode(DefaultStyle(), n)
		mustCompute(t, tree, r, definiteAvailable(100, 100), Options{RoundingScale: 0})
		if cap(tree.physGeoms) != 0 || cap(tree.physPlans) != 0 || cap(tree.physContainers) != 0 || cap(tree.physEdgeScratch) != 0 {
			t.Fatalf("scale=0 allocated canonical side tables: geoms=%d plans=%d containers=%d scratch=%d",
				cap(tree.physGeoms), cap(tree.physPlans), cap(tree.physContainers), cap(tree.physEdgeScratch))
		}
		if _, ok := tree.PhysicalGeometry(n); ok {
			t.Fatal("scale=0 PhysicalGeometry should be !ok")
		}
	})

	t.Run("pending_remove_invalidate_reset_reparent_display_toolbar", func(t *testing.T) {
		tree := NewTree()
		childS := DefaultStyle()
		childS.Size = lengthSize(40, 20)
		childS.Border = edges(Length(1))
		child := tree.NewLeaf(childS, nil)
		wrap := tree.NewNode(DefaultStyle(), child)
		srcRoot := tree.NewNode(DefaultStyle(), wrap)
		dstRoot := tree.NewNode(DefaultStyle())

		mustCompute(t, tree, srcRoot, definiteAvailable(200, 100), Options{RoundingScale: 1.5})
		g1 := mustPhysGeom(t, tree, child)
		gen1 := g1.Generation
		if gen1 == 0 {
			t.Fatal("expected non-zero per-node Generation")
		}
		// Unchanged steady Compute preserves per-node Generation.
		mustCompute(t, tree, srcRoot, definiteAvailable(200, 100), Options{RoundingScale: 1.5})
		if got := mustPhysGeom(t, tree, child).Generation; got != gen1 {
			t.Fatalf("unchanged node Generation changed %d -> %d", gen1, got)
		}
		// MarkDirty invalidates read until next Compute.
		tree.MarkDirty(child)
		if _, ok := tree.PhysicalGeometry(child); ok {
			t.Fatal("dirty node should return PhysicalGeometry !ok")
		}
		mustCompute(t, tree, srcRoot, definiteAvailable(200, 100), Options{RoundingScale: 1.5})
		if _, ok := tree.PhysicalGeometry(child); !ok {
			t.Fatal("clean node should return PhysicalGeometry ok")
		}

		// Cross-root reparent across scale boundaries.
		mustCompute(t, tree, dstRoot, definiteAvailable(200, 100), Options{RoundingScale: 2.0})
		tree.SetChildren(dstRoot, wrap)
		if _, ok := tree.PhysicalGeometry(wrap); ok {
			t.Fatal("reparented wrap should be invalidated before Compute")
		}
		mustCompute(t, tree, dstRoot, definiteAvailable(200, 100), Options{RoundingScale: 2.0})
		if got := mustPhysGeom(t, tree, child); got.RoundingScale != 2.0 || got.Generation <= gen1 {
			t.Fatalf("after reparent child=%+v, want scale=2.0 gen>%d", got, gen1)
		}

		// InvalidateAll invalidates every node.
		tree.InvalidateAll()
		if _, ok := tree.PhysicalGeometry(child); ok {
			t.Fatal("InvalidateAll should invalidate PhysicalGeometry")
		}
		mustCompute(t, tree, dstRoot, definiteAvailable(200, 100), Options{RoundingScale: 2.0})

		// DisplayNone hides node and subtree from PhysicalGeometry.
		hiddenS := DefaultStyle()
		hiddenS.Display = DisplayNone
		tree.SetStyle(wrap, hiddenS)
		mustCompute(t, tree, dstRoot, definiteAvailable(200, 100), Options{RoundingScale: 2.0})
		if _, ok := tree.PhysicalGeometry(wrap); ok {
			t.Fatal("DisplayNone wrap should return !ok")
		}
		if _, ok := tree.PhysicalGeometry(child); ok {
			t.Fatal("child under DisplayNone wrap should return !ok")
		}
		tree.SetStyle(wrap, DefaultStyle())
		mustCompute(t, tree, dstRoot, definiteAvailable(200, 100), Options{RoundingScale: 2.0})
		if _, ok := tree.PhysicalGeometry(child); !ok {
			t.Fatal("restored child should return ok")
		}

		// Remove clears slot.
		tree.Remove(child)
		if _, ok := tree.PhysicalGeometry(child); ok {
			t.Fatal("removed child should return !ok")
		}

		// Reset clears len while preserving capacity.
		tree.Reset()
		if len(tree.physGeoms) != 0 || cap(tree.physGeoms) == 0 {
			t.Fatalf("Reset physGeoms len=%d cap=%d", len(tree.physGeoms), cap(tree.physGeoms))
		}
	})

	t.Run("changed_since_tracks_phys_geom_only_large_origin_border_change", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.BoxSizing = BorderBox
		s.Size = lengthSize(40, 20)
		s.Border = Rect[Dimension]{Left: Length(1), Right: Length(0), Top: Length(0), Bottom: Length(0)}
		n := tree.NewNode(s)
		root := tree.NewNode(DefaultStyle(), n)
		opts := Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 40_000_000}}
		mustCompute(t, tree, root, definiteAvailable(100, 100), opts)
		gen1 := tree.Generation()
		g1 := mustPhysGeom(t, tree, n)
		s.Border.Left = Length(2)
		tree.SetStyle(n, s)
		mustCompute(t, tree, root, definiteAvailable(100, 100), opts)
		g2 := mustPhysGeom(t, tree, n)
		if g1.PaddingBox.X0 != 40_000_001 || g2.PaddingBox.X0 != 40_000_002 {
			t.Fatalf("large origin PaddingBox.X0: %d -> %d, want 40000001 -> 40000002", g1.PaddingBox.X0, g2.PaddingBox.X0)
		}
		if g2.Generation <= g1.Generation || !tree.ChangedSince(n, gen1) || !tree.ChangedSince(root, gen1) {
			t.Fatalf("expected Generation bump and ChangedSince=true: g1=%d g2=%d", g1.Generation, g2.Generation)
		}
	})

	t.Run("panic_rolls_back_phys_geom_lifo", func(t *testing.T) {
		tree := NewTree()
		aS := DefaultStyle()
		aS.Size = lengthSize(20, 20)
		aS.Border = edges(Length(1))
		a := tree.NewLeaf(aS, nil)
		shouldPanic := false
		b := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure: fixedMeasure(10, 10),
			baselines: func(Size[float32]) LeafBaselines {
				if shouldPanic {
					panic("boom")
				}
				return LeafBaselines{}
			},
		})
		root := tree.NewNode(DefaultStyle(), a, b)
		mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 1})
		prevA := mustPhysGeom(t, tree, a)

		// Also exercise LIFO rollback directly on physGeomUndo.
		orig := tree.physGeoms[a]
		mut1 := orig
		mut1.geom.BorderWidths.Left = 5
		mut2 := orig
		mut2.geom.BorderWidths.Left = 9
		tree.setPhysGeomEntry(a, mut1)
		tree.setPhysGeomEntry(a, mut2)
		for _, u := range slices.Backward(tree.physGeomUndo) {
			tree.physGeoms[u.id] = u.prev
		}
		tree.physGeomUndo = tree.physGeomUndo[:0]
		if mustPhysGeom(t, tree, a) != prevA {
			t.Fatalf("LIFO rollback failed: got %+v want %+v", mustPhysGeom(t, tree, a), prevA)
		}

		// Panic during Compute leaves committed snapshot untouched.
		aS.Border = edges(Length(3))
		tree.SetStyle(a, aS)
		tree.MarkDirty(b)
		shouldPanic = true
		var rec any
		func() {
			defer func() { rec = recover() }()
			_ = tree.Compute(root, definiteAvailable(100, 40), Options{RoundingScale: 1})
		}()
		if rec != "boom" {
			t.Fatalf("expected boom, got %v", rec)
		}
		if len(tree.physGeomUndo) != 0 || len(tree.physEdgeScratch) != 0 {
			t.Fatalf("panic left dirty undo=%d scratch=%d", len(tree.physGeomUndo), len(tree.physEdgeScratch))
		}
		// After panic, a is pending so PhysicalGeometry returns !ok, while raw committed slot rolled back.
		if tree.physGeoms[a].geom != prevA {
			t.Fatalf("panic tore raw physGeoms[a]: got %+v want %+v", tree.physGeoms[a].geom, prevA)
		}
	})

	t.Run("steady_state_zero_allocs_flex_and_grid", func(t *testing.T) {
		tree, root := buildFormGrid(20)
		if allocs := testing.AllocsPerRun(20, func() {
			if err := tree.Compute(root, definiteAvailable(800, 600), Options{RoundingScale: 1.5}); err != nil {
				t.Fatal(err)
			}
		}); allocs != 0 {
			t.Fatalf("steady Grid Compute allocated %v times/run, want 0", allocs)
		}

		ftree, froot := buildFormFlex(20)
		if allocs := testing.AllocsPerRun(20, func() {
			if err := ftree.Compute(froot, definiteAvailable(800, 600), Options{RoundingScale: 1.5}); err != nil {
				t.Fatal(err)
			}
		}); allocs != 0 {
			t.Fatalf("steady Flex Compute allocated %v times/run, want 0", allocs)
		}
	})
}

func TestPhysEdgesFlexBranchesOOFAndAbsRoot(t *testing.T) {
	t.Run("flex_shrink_closed_and_partial_and_justify_and_auto_margin_and_wrap", func(t *testing.T) {
		// Full shrink closure (factorSum=2 >= 1).
		tree := NewTree()
		itemS := DefaultStyle()
		itemS.FlexBasis = Length(200)
		itemS.FlexShrink = 1
		itemS.MinSize.Width = Length(0)
		a := tree.NewLeaf(itemS, nil)
		b := tree.NewLeaf(itemS, nil)
		rowS := DefaultStyle()
		rowS.Size = lengthSize(300, 20)
		row := tree.NewNode(rowS, a, b)
		mustCompute(t, tree, row, definiteAvailable(300, 20), Options{RoundingScale: 1.75})
		rg := mustPhysGeom(t, tree, row)
		bg := mustPhysGeom(t, tree, b)
		if bg.BorderBox.X1 != rg.ContentBox.X1 || rg.Overflow.HasRealOverflow {
			t.Fatalf("shrink closure failed: bg=%+v rg=%+v", bg.BorderBox, rg.Overflow)
		}

		// Partial shrink (factorSum=0.5 < 1) must NOT close and must preserve overflow.
		itemS.FlexShrink = 0.25
		tree.SetStyle(a, itemS)
		tree.SetStyle(b, itemS)
		mustCompute(t, tree, row, definiteAvailable(300, 20), Options{RoundingScale: 1})
		rg = mustPhysGeom(t, tree, row)
		if !rg.Overflow.HasRealOverflow {
			t.Fatalf("partial shrink should keep overflow: %+v", rg.Overflow)
		}

		// justify-content: end and space-between + auto margin + wrap-reverse + relative inset.
		for _, j := range []JustifyContent{JustifyContentEnd, JustifyContentFlexEnd, JustifyContentSpaceBetween} {
			t2 := NewTree()
			s := DefaultStyle()
			s.Size = lengthSize(40, 20)
			s.FlexShrink = 0
			c1 := t2.NewLeaf(s, nil)
			c2 := t2.NewLeaf(s, nil)
			rS := DefaultStyle()
			rS.Size = lengthSize(200, 20)
			rS.JustifyContent = j
			r := t2.NewNode(rS, c1, c2)
			mustCompute(t, t2, r, definiteAvailable(200, 20), Options{RoundingScale: 1.5})
			if mustPhysGeom(t, t2, c2).BorderBox.X1 != mustPhysGeom(t, t2, r).ContentBox.X1 {
				t.Fatalf("justify=%d last item not flush", j)
			}
		}

		// Auto margins absorb remaining space flush to end.
		t3 := NewTree()
		mS := DefaultStyle()
		mS.Size = lengthSize(40, 20)
		mS.FlexShrink = 0
		mS.Margin.Left = Auto()
		mS.Margin.Right = Auto()
		mc := t3.NewLeaf(mS, nil)
		mr := t3.NewNode(rowS, mc)
		mustCompute(t, t3, mr, definiteAvailable(300, 20), Options{RoundingScale: 1.5})
		if mustPhysGeom(t, t3, mr).Overflow.HasRealOverflow {
			t.Fatalf("auto margin row overflowed: %+v", mustPhysGeom(t, t3, mr).Overflow)
		}

		// Column wrap-reverse with relative inset and RTL column.
		t4 := NewTree()
		wS := DefaultStyle()
		wS.Size = lengthSize(30, 30)
		wS.FlexShrink = 0
		wS.Position = PositionRelative
		wS.Inset.Top = Length(2)
		wS.Inset.Left = Length(3)
		ws1 := t4.NewLeaf(wS, nil)
		ws2 := t4.NewLeaf(wS, nil)
		ws3 := t4.NewLeaf(wS, nil)
		colS := DefaultStyle()
		colS.FlexDirection = FlexDirectionColumn
		colS.FlexWrap = FlexWrapReverse
		colS.Direction = DirectionRTL
		colS.Size = lengthSize(100, 70)
		col := t4.NewNode(colS, ws1, ws2, ws3)
		mustCompute(t, t4, col, definiteAvailable(100, 70), Options{RoundingScale: 1.5})
		_ = mustPhysGeom(t, t4, col)
	})

	t.Run("absolute_root_and_oof_alignments_and_leaf_overflow", func(t *testing.T) {
		tree := NewTree()
		absRootS := DefaultStyle()
		absRootS.Position = PositionAbsolute
		absRootS.Inset = Rect[Dimension]{Left: Length(4), Top: Length(6), Right: Auto(), Bottom: Auto()}
		absRootS.Size = lengthSize(80, 50)
		absRootS.Border = edges(Length(2))
		absChildS := DefaultStyle()
		absChildS.Position = PositionAbsolute
		absChildS.Inset = Rect[Dimension]{Right: Length(0), Bottom: Length(0), Left: Auto(), Top: Auto()}
		absChildS.Size = lengthSize(20, 10)
		cEnd := tree.NewLeaf(absChildS, nil)
		absCenterS := DefaultStyle()
		absCenterS.Position = PositionAbsolute
		absCenterS.Inset = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
		absCenterS.Margin = Rect[Dimension]{Left: Auto(), Right: Auto(), Top: Auto(), Bottom: Auto()}
		absCenterS.Size = lengthSize(20, 10)
		cCenter := tree.NewLeaf(absCenterS, nil)
		absStaticS := DefaultStyle()
		absStaticS.Position = PositionAbsolute
		absStaticS.Size = lengthSize(10, 10)
		cStatic := tree.NewLeaf(absStaticS, nil)
		root := tree.NewNode(absRootS, cEnd, cCenter, cStatic)

		mustCompute(t, tree, root, definiteAvailable(200, 100), Options{RoundingScale: 1.5})
		rg := mustPhysGeom(t, tree, root)
		if rg.BorderBox != (PhysRect{X0: 6, Y0: 9, X1: 126, Y1: 84}) {
			t.Fatalf("abs root BorderBox=%+v, want [6,9,126,84]", rg.BorderBox)
		}
		if mustPhysGeom(t, tree, cEnd).BorderBox.X1 != rg.PaddingBox.X1 {
			t.Fatalf("OOF end child X1=%d != PaddingBox.X1=%d", mustPhysGeom(t, tree, cEnd).BorderBox.X1, rg.PaddingBox.X1)
		}
		_ = mustPhysGeom(t, tree, cCenter)
		_ = mustPhysGeom(t, tree, cStatic)

		// Leaf measured content overflow > known box width preserves real extent.
		lt := NewTree()
		ls := DefaultStyle()
		ls.Size = lengthSize(40, 20)
		leaf := lt.NewLeaf(ls, fixedMeasure(50.5, 25))
		mustCompute(t, lt, leaf, definiteAvailable(40, 20), Options{RoundingScale: 1})
		lg := mustPhysGeom(t, lt, leaf)
		if !lg.Overflow.HasRealOverflow || math.Abs(lg.Overflow.Extent.Right-10.5) > 1e-4 || math.Abs(lg.Overflow.Extent.Bottom-5) > 1e-4 {
			t.Fatalf("leaf real overflow=%+v, want Right=10.5 Bottom=5", lg.Overflow)
		}
	})

	t.Run("toolbar_collapse_and_expand_phys_geom", func(t *testing.T) {
		tree := NewTree()
		btnS := DefaultStyle()
		btnS.Size = lengthSize(40, 20)
		btnS.FlexShrink = 0
		btnS.Border = edges(Length(1))
		btnS.ToolbarItemKind = ToolbarItemCollapsible
		a := tree.NewLeaf(btnS, nil)
		b := tree.NewLeaf(btnS, nil)
		barS := DefaultStyle()
		barS.ToolbarOverflow = true
		barS.Size.Height = Length(24)
		bar := tree.NewNode(barS, a, b)

		mustCompute(t, tree, bar, definiteAvailable(60, 24), Options{RoundingScale: 1.5})
		if _, ok := tree.PhysicalGeometry(b); ok {
			t.Fatal("collapsed toolbar item should return !ok")
		}
		if _, ok := tree.PhysicalGeometry(a); !ok {
			t.Fatal("visible toolbar item should return ok")
		}
		mustCompute(t, tree, bar, definiteAvailable(120, 24), Options{RoundingScale: 1.5})
		if _, ok := tree.PhysicalGeometry(b); !ok {
			t.Fatal("expanded toolbar item should return ok")
		}
	})

	t.Run("grid_pool_reuse_large_tracks_and_phys_replay_on_1px_parent_shift", func(t *testing.T) {
		// Force incremental subtree physical replay when float32 origin absorbs a delta.
		tree := NewTree()
		gcS := DefaultStyle()
		gcS.Size = lengthSize(10, 10)
		gc := tree.NewLeaf(gcS, nil)
		cS := DefaultStyle()
		cS.Size = lengthSize(10, 10)
		c := tree.NewNode(cS, gc)
		pS := DefaultStyle()
		pS.Padding.Left = Length(0.3333)
		p := tree.NewNode(pS, c)
		r := tree.NewNode(DefaultStyle(), p)
		opts := Options{RoundingScale: 1.5, RoundingOrigin: Point[float32]{X: 16384}}
		mustCompute(t, tree, r, definiteAvailable(100, 100), opts)
		b1 := mustPhysGeom(t, tree, gc)
		pS.Padding.Left = Length(0.3334)
		tree.SetStyle(p, pS)
		mustCompute(t, tree, r, definiteAvailable(100, 100), opts)
		b2 := mustPhysGeom(t, tree, gc)
		if b1.BorderBox.X0 != 24576 || b2.BorderBox.X0 != 24577 {
			t.Fatalf("incremental physical replay X0: %d -> %d, want 24576 -> 24577", b1.BorderBox.X0, b2.BorderBox.X0)
		}
	})

	t.Run("content_box_pb_floor_and_oof_variants_and_invalid_content_box", func(t *testing.T) {
		tree := NewTree()
		if _, _, ok := tree.PhysicalContentBox(NodeID(999)); ok {
			t.Fatal("PhysicalContentBox(invalid) returned ok")
		}
		// ContentBox sizing with exact integer border & padding + PB floor child.
		cbS := DefaultStyle()
		cbS.BoxSizing = ContentBox
		cbS.Size = lengthSize(50, 20)
		cbS.Padding = edges(Length(4))
		cbS.Border = edges(Length(1))
		cbS.FlexShrink = 0
		cbChild := tree.NewLeaf(cbS, nil)

		pbS := DefaultStyle()
		pbS.Size = lengthSize(0, 0)
		pbS.Padding = edges(Length(6))
		pbS.Border = edges(Length(1))
		pbS.FlexShrink = 0
		pbChild := tree.NewLeaf(pbS, nil)

		// OOF: start-only, safe overflow, overflow-limit-rect scroll/non-scroll, single auto margin, inline negative free space.
		oStartS := DefaultStyle()
		oStartS.Position = PositionAbsolute
		oStartS.Inset = Rect[Dimension]{Left: Length(5), Top: Length(3), Right: Auto(), Bottom: Auto()}
		oStartS.Size = lengthSize(20, 10)
		oStart := tree.NewLeaf(oStartS, nil)

		oSafeS := DefaultStyle()
		oSafeS.Position = PositionAbsolute
		oSafeS.Inset = Rect[Dimension]{Left: Length(10), Right: Length(10), Top: Length(0), Bottom: Length(0)}
		oSafeS.JustifySelf = AlignSelfEnd.Safe()
		oSafeS.AlignSelf = AlignSelfCenter
		oSafeS.Size = lengthSize(120, 10)
		oSafe := tree.NewLeaf(oSafeS, nil)

		oLimS := oSafeS
		oLimS.JustifySelf = AlignSelfEnd
		oLimS.Size = lengthSize(90, 10)
		oLim := tree.NewLeaf(oLimS, nil)

		oOneAutoS := DefaultStyle()
		oOneAutoS.Position = PositionAbsolute
		oOneAutoS.Inset = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
		oOneAutoS.Margin = Rect[Dimension]{Left: Length(4), Right: Auto(), Top: Auto(), Bottom: Length(2)}
		oOneAutoS.Size = lengthSize(20, 10)
		oOneAuto := tree.NewLeaf(oOneAutoS, nil)

		oNegInlineS := DefaultStyle()
		oNegInlineS.Position = PositionAbsolute
		oNegInlineS.Inset = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
		oNegInlineS.Margin = Rect[Dimension]{Left: Auto(), Right: Auto(), Top: Auto(), Bottom: Auto()}
		oNegInlineS.Size = lengthSize(160, 10)
		oNegInline := tree.NewLeaf(oNegInlineS, nil)

		rootS := DefaultStyle()
		rootS.Size = lengthSize(100, 60)
		rootS.Overflow.X = OverflowScroll
		root := tree.NewNode(rootS, cbChild, pbChild, oStart, oSafe, oLim, oOneAuto, oNegInline)
		mustCompute(t, tree, root, definiteAvailable(100, 60), Options{RoundingScale: 1.5})

		for _, id := range []NodeID{cbChild, pbChild, oStart, oSafe, oLim, oOneAuto, oNegInline} {
			_ = mustPhysGeom(t, tree, id)
		}
		// ContentBox child (50 + 8) * 1.5 + 2 phys border = 87 + 2 = 89 px wide.
		gcb := mustPhysGeom(t, tree, cbChild)
		if gcb.BorderBox.X1-gcb.BorderBox.X0 != 89 {
			t.Fatalf("ContentBox width = %d, want 89", gcb.BorderBox.X1-gcb.BorderBox.X0)
		}
		// PB-floored child: 12 * 1.5 + 2 phys border = 20 px wide.
		gpb := mustPhysGeom(t, tree, pbChild)
		if gpb.BorderBox.X1-gpb.BorderBox.X0 != 20 {
			t.Fatalf("PB-floored width = %d, want 20", gpb.BorderBox.X1-gpb.BorderBox.X0)
		}

		// Large grid track count (1024 tracks) reuses pooled line buffers across Computes with 0 steady allocs.
		gt := NewTree()
		gs := DefaultStyle()
		gs.Display = DisplayGrid
		gs.Size = lengthSize(1024, 20)
		gs.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(1024), TrackFlex(1)))
		gc1 := gt.NewLeaf(DefaultStyle(), nil)
		gRoot := gt.NewNode(gs, gc1)
		mustCompute(t, gt, gRoot, definiteAvailable(1024, 20), Options{RoundingScale: 1.5})
		mustCompute(t, gt, gRoot, definiteAvailable(1024, 20), Options{RoundingScale: 1.5})
		if allocs := testing.AllocsPerRun(10, func() {
			if err := gt.Compute(gRoot, definiteAvailable(1024, 20), Options{RoundingScale: 1.5}); err != nil {
				t.Fatal(err)
			}
		}); allocs != 0 {
			t.Fatalf("1024-track grid steady Compute allocated %v times/run, want 0", allocs)
		}
	})

	t.Run("bridge_limit_rejection_and_grid_collapsed_oof", func(t *testing.T) {
		itMin := &physFlexItem{hasMinMain: true, minMain: 100}
		if flexBridgeWithinLimits(1.0, itMin, FlexDirectionRow, 99.4) {
			t.Fatal("expected bridge below minMain to be rejected")
		}
		if !flexBridgeWithinLimits(1.0, itMin, FlexDirectionRow, 100.0) {
			t.Fatal("expected bridge equal to minMain to pass")
		}
		itPB := &physFlexItem{hasMinMain: true, minMainIsPB: true, padding: Rect[float32]{Left: 4, Right: 4}, physBorder: Rect[int32]{Left: 1, Right: 1}}
		if flexBridgeWithinLimits(1.5, itPB, FlexDirectionRow, 13.0) {
			t.Fatal("expected bridge below pbMin (14) to be rejected")
		}
		itMax := &physFlexItem{hasMaxMain: true, maxMain: 100}
		if flexBridgeWithinLimits(1.0, itMax, FlexDirectionRow, 100.6) {
			t.Fatal("expected bridge above maxMain to be rejected")
		}
		if flexBridgeWithinLimits(1.0, itMax, FlexDirectionRow, -1) {
			t.Fatal("expected negative bridge to be rejected")
		}

		// Collapsed/auto grid OOF lines resolve cleanly without panic or gap.
		var ep physEdgePlan
		ep.reset(nil, Point[float32]{}, 1.0)
		s0 := ep.newX(physCoord{logic: 0})
		s1 := ep.newX(physCoord{logic: 40})
		s2 := ep.newX(physCoord{logic: 80})
		tracks := []physTrackPlan{
			{isGutter: true},
			{baseSize: 40, isCollapsed: true},
			{isGutter: true},
			{baseSize: 40},
			{isGutter: true},
		}
		edges := []edgeID{s0, s0, s0, s1, s1, s1, s1, s2, s2, s2}
		counts := trackCounts{explicit: 2}
		p := Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(2)}
		l, r := resolveAbsoluteGridAxisEdges(&ep, p, counts, tracks, edges, s0, s2, false)
		if l == invalidEdgeID || r == invalidEdgeID {
			t.Fatalf("invalid resolved collapsed grid OOF edges: %d %d", l, r)
		}
		rl, rr := resolveAbsoluteGridAxisEdges(&ep, p, counts, tracks, edges, s0, s2, true)
		if rl == invalidEdgeID || rr == invalidEdgeID {
			t.Fatalf("invalid resolved RTL collapsed grid OOF edges: %d %d", rl, rr)
		}
		al, ar := resolveAbsoluteGridAxisEdges(&ep, Line[GridPlacement]{Start: GridPlacementAuto(), End: GridPlacementAuto()}, counts, tracks, edges, s0, s2, false)
		if al != s0 || ar != s2 {
			t.Fatalf("auto grid OOF edges = (%d,%d), want (%d,%d)", al, ar, s0, s2)
		}
	})
}
