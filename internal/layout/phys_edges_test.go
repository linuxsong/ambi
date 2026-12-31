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
				if ga.BorderBox.X1 != rg.Scrollport.X1 {
					t.Fatalf("RTL first item right %d != Scrollport.X1 %d", ga.BorderBox.X1, rg.Scrollport.X1)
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
				if gf.BorderBox.X0 != rg.Scrollport.X0 || gf.BorderBox.X1 != rg.Scrollport.X1 {
					t.Fatalf("RTL 100%% child X=[%d,%d] != Scrollport X=[%d,%d]",
						gf.BorderBox.X0, gf.BorderBox.X1, rg.Scrollport.X0, rg.Scrollport.X1)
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
	// DE2: ContentBox excludes border + padding ONLY; Scrollport excludes border + scrollbar gutter (12*1.75=21).
	if svg.PaddingBox.X0 != svg.BorderBox.X0+1 || svg.PaddingBox.X1 != svg.BorderBox.X1-1 {
		t.Fatalf("PaddingBox=%+v vs BorderBox=%+v", svg.PaddingBox, svg.BorderBox)
	}
	if svg.PaddingBox.X1-svg.Scrollport.X1 != 21 || svg.Scrollport.X0 != svg.PaddingBox.X0 {
		t.Fatalf("Scrollport=%+v vs PaddingBox=%+v, want right gutter 21", svg.Scrollport, svg.PaddingBox)
	}
	// ContentBox is PaddingBox inset by padding 10*1.75 = 17.5 on each side (1+17.5->19, 524-17.5->507).
	if svg.ContentBox.X0 != 19 || svg.ContentBox.X1 != 507 {
		t.Fatalf("ContentBox X=[%d,%d], want [19,507]", svg.ContentBox.X0, svg.ContentBox.X1)
	}
	rowG := mustPhysGeom(t, tree, row)
	// Internal FlowBox is Scrollport inset by padding (503 - 17.5 = 485.5 -> 486).
	if rowG.BorderBox.X1 != 486 {
		t.Fatalf("row X1=%d != FlowBox.X1=486 (Scrollport.X1=%d)", rowG.BorderBox.X1, svg.Scrollport.X1)
	}
	bgG := mustPhysGeom(t, tree, bg)
	if bgG.BorderBox.X1 != svg.Scrollport.X1 || bgG.BorderBox.X0 != svg.Scrollport.X0 {
		t.Fatalf("OOF backdrop X=[%d,%d] != Scrollport X=[%d,%d]", bgG.BorderBox.X0, bgG.BorderBox.X1, svg.Scrollport.X0, svg.Scrollport.X1)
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
	if rtlG.Scrollport.X0-rtlG.PaddingBox.X0 != 21 || rtlG.Scrollport.X1 != rtlG.PaddingBox.X1 {
		t.Fatalf("RTL Scrollport=%+v vs PaddingBox=%+v, want left gutter 21", rtlG.Scrollport, rtlG.PaddingBox)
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

	t.Run("r1_p0_p1_regressions_and_boundaries", func(t *testing.T) {
		testR1All14Regressions(t)
		testR1SpecialBoundaries(t)
	})
}

func testR1All14Regressions(t *testing.T) {
	t.Helper()
	// P1-1: OOF ContentBox sizing includes exact quantized physBorder.
	t.Run("P1_1_oof_content_box_phys_border", func(t *testing.T) {
		tree := NewTree()
		rootS := DefaultStyle()
		rootS.Size = lengthSize(200, 100)
		oofS := DefaultStyle()
		oofS.Position = PositionAbsolute
		oofS.BoxSizing = ContentBox
		oofS.Inset = Rect[Dimension]{Left: Length(10), Top: Length(10), Right: Auto(), Bottom: Auto()}
		oofS.Size = lengthSize(40, 20)
		oofS.Padding = edges(Length(4))
		oofS.Border = edges(Length(1.5)) // Q(1.5*1.5) = Q(2.25) = 2 phys px
		oof := tree.NewLeaf(oofS, nil)
		root := tree.NewNode(rootS, oof)
		mustCompute(t, tree, root, definiteAvailable(200, 100), Options{RoundingScale: 1.5})
		g := mustPhysGeom(t, tree, oof)
		// (40 + 8) * 1.5 + (2 + 2) = 76 px wide, (20 + 8) * 1.5 + 4 = 46 px tall.
		if g.BorderWidths.Left != 2 || g.BorderBox.X1-g.BorderBox.X0 != 76 || g.BorderBox.Y1-g.BorderBox.Y0 != 46 {
			t.Fatalf("OOF ContentBox=%+v widths=%+v, want 76x46 border=2", g.BorderBox, g.BorderWidths)
		}
	})

	// P1-2: Flex RTL Row asymmetric margins and single-side auto margin.
	t.Run("P1_2_flex_rtl_row_margins_and_auto", func(t *testing.T) {
		tree := NewTree()
		rowS := DefaultStyle()
		rowS.Direction = DirectionRTL
		rowS.Size = lengthSize(200, 30)
		aS := DefaultStyle()
		aS.Size = lengthSize(40, 20)
		aS.FlexShrink = 0
		aS.Margin = Rect[Dimension]{Left: Length(6), Right: Length(16), Top: Length(0), Bottom: Length(0)}
		bS := DefaultStyle()
		bS.Size = lengthSize(50, 20)
		bS.FlexShrink = 0
		bS.Margin = Rect[Dimension]{Left: Auto(), Right: Length(10), Top: Length(0), Bottom: Length(0)}
		a := tree.NewLeaf(aS, nil)
		b := tree.NewLeaf(bS, nil)
		row := tree.NewNode(rowS, a, b)
		mustCompute(t, tree, row, definiteAvailable(200, 30), Options{RoundingScale: 1})
		ga := mustPhysGeom(t, tree, a)
		gb := mustPhysGeom(t, tree, b)
		// RTL: a starts at 200 - marginRight(16) - 40 = 144 -> [144, 184].
		// b has auto left margin absorbing free space, so b ends at a.X0 - a.marginLeft(6) - b.marginRight(10) = 128 -> [78, 128].
		if ga.BorderBox.X0 != 144 || ga.BorderBox.X1 != 184 {
			t.Fatalf("RTL item a X=[%d,%d], want [144,184]", ga.BorderBox.X0, ga.BorderBox.X1)
		}
		if gb.BorderBox.X0 != 78 || gb.BorderBox.X1 != 128 {
			t.Fatalf("RTL item b X=[%d,%d], want [78,128]", gb.BorderBox.X0, gb.BorderBox.X1)
		}
	})

	// P1-3: Flex and Grid stretch hitting padding+border floor preserves real overflow.
	t.Run("P1_3_flex_and_grid_stretch_pb_floor_overflow", func(t *testing.T) {
		tree := NewTree()
		itemS := DefaultStyle()
		itemS.Padding = edges(Length(10))
		itemS.Border = edges(Length(2))
		flexItem := tree.NewLeaf(itemS, nil)
		flexS := DefaultStyle()
		flexS.FlexDirection = FlexDirectionRow
		flexS.AlignItems = AlignItemsStretch
		flexS.Size = lengthSize(50, 10) // cross=10 < item pb=24
		flex := tree.NewNode(flexS, flexItem)
		mustCompute(t, tree, flex, definiteAvailable(50, 10), Options{RoundingScale: 1})
		fg := mustPhysGeom(t, tree, flex)
		if fg.Overflow.Extent.Bottom != 14 || !fg.Overflow.HasRealOverflow {
			t.Fatalf("flex stretch PB floor lost overflow: %+v", fg.Overflow)
		}

		gridItem := tree.NewLeaf(itemS, nil)
		gridS := DefaultStyle()
		gridS.Display = DisplayGrid
		gridS.Size = lengthSize(10, 10)
		gridS.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(10)))
		gridS.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(10)))
		grid := tree.NewNode(gridS, gridItem)
		mustCompute(t, tree, grid, definiteAvailable(10, 10), Options{RoundingScale: 1})
		gg := mustPhysGeom(t, tree, grid)
		if gg.Overflow.Extent.Right != 14 || gg.Overflow.Extent.Bottom != 14 {
			t.Fatalf("grid stretch PB floor lost overflow: %+v", gg.Overflow)
		}
	})

	// P1-4: Grid OOF non-start alignment and trailing collapsed track gap.
	t.Run("P1_4_grid_oof_align_and_collapsed_track", func(t *testing.T) {
		tree := NewTree()
		gs := DefaultStyle()
		gs.Display = DisplayGrid
		gs.Size = lengthSize(200, 80)
		gs.Gap = Size[Dimension]{Width: Length(10), Height: Length(0)}
		gs.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackLength(40)),
			GridTemplateSingle(TrackLength(40)),
			GridTemplateSingle(TrackLength(40)),
		)
		oofS := DefaultStyle()
		oofS.Position = PositionAbsolute
		oofS.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(4)}
		oofS.GridRow = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(2)}
		oofS.Inset = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
		oofS.JustifySelf = AlignSelfEnd
		oofS.Size = lengthSize(20, 20)
		oof := tree.NewLeaf(oofS, nil)
		c1 := tree.NewLeaf(DefaultStyle(), nil)
		grid := tree.NewNode(gs, c1, oof)
		mustCompute(t, tree, grid, definiteAvailable(200, 80), Options{RoundingScale: 1})
		goof := mustPhysGeom(t, tree, oof)
		// Columns: [0,40], gap [40,50], [50,90], gap [90,100], [100,140]. Line 2..4 = [50,140]. End-aligned 20px => [120,140].
		if goof.BorderBox.X0 != 120 || goof.BorderBox.X1 != 140 {
			t.Fatalf("grid OOF end-aligned X=[%d,%d], want [120,140]", goof.BorderBox.X0, goof.BorderBox.X1)
		}

		// Collapsed track reference check via gridTracksOOFInfo directly.
		var info gridTracksOOFInfo
		tracks := []gridTrack{
			{kind: gridTrackKindGutter, offset: 0, baseSize: 0},
			{kind: gridTrackKindTrack, offset: 0, baseSize: 40, isCollapsed: false},
			{kind: gridTrackKindGutter, offset: 40, baseSize: 10},
			{kind: gridTrackKindTrack, offset: 50, baseSize: 0, isCollapsed: true},
			{kind: gridTrackKindGutter, offset: 50, baseSize: 0},
		}
		info.populate(trackCounts{explicit: 2}, tracks)
		refs := info.resolveAbsoluteGridAxisRefs(Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(3)}, false)
		if !refs[0].fromTrack || !refs[1].fromTrack || refs[1].trackIdx != 1 || !refs[1].useEnd {
			t.Fatalf("collapsed trailing track refs = %+v, want track 1 end", refs)
		}
	})

	// P1-5: RTL narrow Scrollport stays inside PaddingBox/BorderBox; g > Pspan compatibility boundary.
	t.Run("P1_5_rtl_narrow_scrollport_and_g_gt_pspan", func(t *testing.T) {
		tree := NewTree()
		svS := DefaultStyle()
		svS.Direction = DirectionRTL
		svS.Overflow.Y = OverflowScroll
		svS.ScrollbarWidth = 30
		svS.Size = lengthSize(20, 40)
		svS.Border = edges(Length(2))
		svS.Padding = edges(Length(3))
		child := tree.NewLeaf(DefaultStyle(), fixedMeasure(5, 5))
		sv := tree.NewNode(svS, child)
		mustCompute(t, tree, sv, definiteAvailable(20, 40), Options{RoundingScale: 1})
		g := mustPhysGeom(t, tree, sv)
		// B=[0,20], P=[2,18] (Pspan=16 < g=30) => S clamped to zero-width inside P.
		if g.Scrollport.X0 < g.PaddingBox.X0 || g.Scrollport.X1 > g.PaddingBox.X1 || g.Scrollport.X0 != g.Scrollport.X1 {
			t.Fatalf("narrow RTL Scrollport escaped PaddingBox: P=%+v S=%+v", g.PaddingBox, g.Scrollport)
		}
		// Explicitly document compatibility domain difference vs legacy Layout.ScrollWidth().
		if sw := tree.Layout(sv).ScrollWidth(); sw < 0 {
			t.Fatalf("legacy ScrollWidth unexpectedly negative: %v", sw)
		}
	})

	// P1-6: SetStyle(child)/SetToolbarItem(child) invalidation before Compute, and partial Compute(sub) preservation.
	t.Run("P1_6_pending_invalidation_and_partial_compute", func(t *testing.T) {
		tree := NewTree()
		cS := DefaultStyle()
		cS.Size = lengthSize(30, 20)
		child := tree.NewLeaf(cS, nil)
		sub := tree.NewNode(DefaultStyle(), child)
		p := tree.NewNode(DefaultStyle(), sub)
		mustCompute(t, tree, p, definiteAvailable(100, 50), Options{RoundingScale: 1})
		gen1 := tree.Generation()

		cS.Size = lengthSize(50, 20)
		tree.SetStyle(child, cS)
		if _, ok := tree.PhysicalGeometry(child); ok {
			t.Fatal("SetStyle(child) left PhysicalGeometry(child) valid before Compute")
		}
		if !tree.ChangedSince(child, gen1) {
			t.Fatal("SetStyle(child) left ChangedSince(child, gen1)=false before Compute")
		}

		// Toolbar mutation invalidates similarly.
		mustCompute(t, tree, p, definiteAvailable(100, 50), Options{RoundingScale: 1})
		gen2 := tree.Generation()
		tree.SetToolbarItem(child, ToolbarItemCollapsible, 1)
		if _, ok := tree.PhysicalGeometry(child); ok {
			t.Fatal("SetToolbarItem(child) left PhysicalGeometry(child) valid before Compute")
		}
		if !tree.ChangedSince(child, gen2) {
			t.Fatal("SetToolbarItem(child) left ChangedSince(child, gen2)=false before Compute")
		}

		// SetStyle(p) -> partial Compute(sub) must not falsely invalidate freshly computed sub.
		mustCompute(t, tree, p, definiteAvailable(100, 50), Options{RoundingScale: 1})
		ps := DefaultStyle()
		ps.Padding.Left = Length(5)
		tree.SetStyle(p, ps)
		mustCompute(t, tree, sub, definiteAvailable(80, 40), Options{RoundingScale: 1})
		subGen := tree.Generation()
		if _, ok := tree.PhysicalGeometry(sub); !ok {
			t.Fatal("partial Compute(sub) falsely invalidated sub after ancestor SetStyle(p)")
		}
		if tree.ChangedSince(sub, subGen) {
			t.Fatal("ChangedSince(sub, subGen) should be false right after partial Compute(sub)")
		}
		// Second SetStyle(p) while p.pending is already true must refresh physPendingGen and invalidate sub.
		ps.Padding.Left = Length(12)
		tree.SetStyle(p, ps)
		if _, ok := tree.PhysicalGeometry(sub); ok {
			t.Fatal("second SetStyle(p) after partial Compute(sub) failed to invalidate sub")
		}
		if !tree.ChangedSince(sub, subGen) {
			t.Fatal("second SetStyle(p) after partial Compute(sub) left ChangedSince(sub, subGen)=false")
		}
	})

	// P1-7: Flex percentage cross size resolves against container inner cross size, not line cross size.
	t.Run("P1_7_flex_percent_cross_inner_container", func(t *testing.T) {
		tree := NewTree()
		cS := DefaultStyle()
		cS.FlexWrap = FlexWrapWrap
		cS.Size = lengthSize(100, 120)
		aS := DefaultStyle()
		aS.Size = Size[Dimension]{Width: Length(60), Height: Percent(0.5)}
		aS.FlexShrink = 0
		bS := DefaultStyle()
		bS.Size = lengthSize(60, 20)
		bS.FlexShrink = 0
		a := tree.NewLeaf(aS, nil)
		b := tree.NewLeaf(bS, nil)
		root := tree.NewNode(cS, a, b)
		mustCompute(t, tree, root, definiteAvailable(100, 120), Options{RoundingScale: 1})
		ga := mustPhysGeom(t, tree, a)
		if ga.BorderBox.Y1-ga.BorderBox.Y0 != 60 {
			t.Fatalf("flex percent cross height=%d, want 60 (50%% of 120 container inner height)", ga.BorderBox.Y1-ga.BorderBox.Y0)
		}
	})

	// P1-8: OOF overconstrained insets in RTL collapse the weaker left (end) edge.
	t.Run("P1_8_oof_overconstrained_rtl", func(t *testing.T) {
		tree := NewTree()
		rootS := DefaultStyle()
		rootS.Direction = DirectionRTL
		rootS.Size = lengthSize(100, 40)
		oofS := DefaultStyle()
		oofS.Position = PositionAbsolute
		oofS.Inset = Rect[Dimension]{Left: Length(80), Right: Length(50), Top: Length(0), Bottom: Length(0)}
		oofS.Size = lengthSize(20, 10)
		oof := tree.NewLeaf(oofS, nil)
		root := tree.NewNode(rootS, oof)
		mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 1})
		g := mustPhysGeom(t, tree, oof)
		// Strong edge in RTL is right=50 (x=50); weak left edge collapses to x=50; 20px box aligns right at 50 => [30, 50].
		if g.BorderBox.X0 != 30 || g.BorderBox.X1 != 50 {
			t.Fatalf("RTL overconstrained OOF X=[%d,%d], want [30,50]", g.BorderBox.X0, g.BorderBox.X1)
		}
	})

	// P1-9: OOF default overflow alignment step 3 aligns to overflow limit rect, not IMCB.
	t.Run("P1_9_oof_default_overflow_limit_step3", func(t *testing.T) {
		tree := NewTree()
		rootS := DefaultStyle()
		rootS.Size = lengthSize(100, 40)
		oofS := DefaultStyle()
		oofS.Position = PositionAbsolute
		oofS.Inset = Rect[Dimension]{Left: Length(20), Right: Length(20), Top: Length(0), Bottom: Length(0)}
		oofS.JustifySelf = AlignSelfEnd
		oofS.Size = lengthSize(140, 10) // > cbSize=100, so step 3 start-aligns to limit.start=0 (not imcb.start=20)
		oof := tree.NewLeaf(oofS, nil)
		root := tree.NewNode(rootS, oof)
		mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 1})
		g := mustPhysGeom(t, tree, oof)
		if g.BorderBox.X0 != 0 || g.BorderBox.X1 != 140 {
			t.Fatalf("OOF step 3 X=[%d,%d], want [0,140]", g.BorderBox.X0, g.BorderBox.X1)
		}
	})

	// P1-10: Leaf MaxSize clamp preserves measuredSize overflow; auto-sized bordered leaf at fractional DPI has zero fake overflow.
	t.Run("P1_10_leaf_maxsize_overflow_and_fractional_dpi", func(t *testing.T) {
		tree := NewTree()
		ls := DefaultStyle()
		ls.MaxSize.Width = Length(40)
		leaf := tree.NewLeaf(ls, fixedMeasure(80, 20))
		mustCompute(t, tree, leaf, definiteAvailable(100, 40), Options{RoundingScale: 1})
		lg := mustPhysGeom(t, tree, leaf)
		if !lg.Overflow.HasRealOverflow || lg.Overflow.Extent.Right != 40 {
			t.Fatalf("MaxSize-clamped leaf lost overflow: %+v", lg.Overflow)
		}

		t2 := NewTree()
		ls2 := DefaultStyle()
		ls2.Border = edges(Length(1))
		ls2.Padding = edges(Length(4))
		leaf2 := t2.NewLeaf(ls2, fixedMeasure(30, 16))
		mustCompute(t, t2, leaf2, definiteAvailable(100, 100), Options{RoundingScale: 1.75})
		lg2 := mustPhysGeom(t, t2, leaf2)
		if lg2.Overflow.HasRealOverflow {
			t.Fatalf("auto-sized bordered leaf fake overflow at 1.75x: %+v", lg2.Overflow)
		}
	})

	// P1-11: borderSumH/borderSumV use int64 without int32 wraparound.
	t.Run("P1_11_border_sum_int64_no_wrap", func(t *testing.T) {
		b := Rect[int32]{Left: math.MaxInt32, Right: math.MaxInt32, Top: math.MaxInt32, Bottom: 10}
		if got := borderSumH(b); got != int64(math.MaxInt32)*2 {
			t.Fatalf("borderSumH wrapped: got %d", got)
		}
		if got := borderSumV(b); got != int64(math.MaxInt32)+10 {
			t.Fatalf("borderSumV wrapped: got %d", got)
		}
	})

	// P1-12: ChangedSince ignores internal lastOrigin key on subpixel origin shifts with identical observable geometry.
	t.Run("P1_12_changed_since_ignores_last_origin", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size = lengthSize(40, 20)
		n := tree.NewLeaf(s, nil)
		mustCompute(t, tree, n, definiteAvailable(40, 20), Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 0.01}})
		gen1 := tree.Generation()
		mustCompute(t, tree, n, definiteAvailable(40, 20), Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 0.05}})
		if tree.ChangedSince(n, gen1) {
			t.Fatalf("subpixel origin shift with identical observable geometry triggered ChangedSince=true")
		}
	})

	// P1-13: Grid buildGridAxisClosedFr rejects closure when free share falls below preFlexBase.
	t.Run("P1_13_grid_preflex_base_rejects_closure", func(t *testing.T) {
		var ep physEdgePlan
		ep.reset(nil, Point[float32]{}, 1.0)
		s0 := ep.newX(physCoord{logic: 0})
		s1 := ep.newX(physCoord{logic: 100})
		tracks := []physTrackPlan{
			{isGutter: true},
			{baseSize: 60, preFlexBase: 60, flexFactor: 1, isFree: true},
			{isGutter: true},
			{baseSize: 40, preFlexBase: 40, flexFactor: 1, isFree: true},
			{isGutter: true},
		}
		out := make([]edgeID, len(tracks)*2)
		if buildGridAxisClosedFr(&ep, s0, s1, absoluteAxisHorizontal, tracks, 2.0, 100.0, false, out) {
			t.Fatal("expected buildGridAxisClosedFr to reject share=50 < preFlexBase=60")
		}
	})

	// P1-14: Explicit BorderBox Length == pbSum must NOT be misclassified as CertifiedPaddingBorder.
	t.Run("P1_14_explicit_length_eq_pb_not_certified_pb", func(t *testing.T) {
		dec := makePhysSizeDecision(Length(20), BorderBox, 20, 16, none, false, false)
		if dec.kind != physSizeExactBorderBox || dec.value != 20 {
			t.Fatalf("expected ExactBorderBox(20), got %+v", dec)
		}
		pbDec := makePhysSizeDecision(Length(10), BorderBox, 20, 16, none, true, true)
		if pbDec.kind != physSizeCertifiedPaddingBorder {
			t.Fatalf("expected CertifiedPaddingBorder, got %+v", pbDec)
		}
		// Flex end-aligned item under fractional DPI stays flush with Scrollport/ContentBox.
		tree := NewTree()
		rowS := DefaultStyle()
		rowS.Size = lengthSize(200, 24)
		rowS.JustifyContent = JustifyContentFlexEnd
		itemS := DefaultStyle()
		itemS.Size = lengthSize(50, 20)
		itemS.FlexShrink = 0
		it := tree.NewLeaf(itemS, nil)
		row := tree.NewNode(rowS, it)
		mustCompute(t, tree, row, definiteAvailable(200, 24), Options{RoundingScale: 1.75})
		if mustPhysGeom(t, tree, it).BorderBox.X1 != mustPhysGeom(t, tree, row).ContentBox.X1 {
			t.Fatal("flex-end item drifted from ContentBox.X1 at 1.75x")
		}
	})
}

func testR1SpecialBoundaries(t *testing.T) {
	t.Helper()
	// Negative half-pixel rounding: Q(-1.5) = floor(-1.0) = -1.
	t.Run("negative_half_pixel_tie", func(t *testing.T) {
		px, ovf := quantizePhysEdge(physCoord{logic: -1.5}, 0, 1)
		if ovf || px != -1 {
			t.Fatalf("Q(-1.5) = (%d, %v), want (-1, false)", px, ovf)
		}
	})

	// g = 0.5 at scale=1 yields identical 1 px gutter thickness for LTR and RTL.
	t.Run("gutter_half_pixel_ltr_rtl_symmetry", func(t *testing.T) {
		for _, rtl := range []bool{false, true} {
			tree := NewTree()
			svS := DefaultStyle()
			svS.Overflow.Y = OverflowScroll
			svS.ScrollbarWidth = 0.5
			svS.Size = lengthSize(100, 40)
			if rtl {
				svS.Direction = DirectionRTL
			}
			sv := tree.NewNode(svS, tree.NewLeaf(DefaultStyle(), nil))
			mustCompute(t, tree, sv, definiteAvailable(100, 40), Options{RoundingScale: 1})
			g := mustPhysGeom(t, tree, sv)
			if w := g.Scrollport.X1 - g.Scrollport.X0; w != 99 {
				t.Fatalf("rtl=%v g=0.5 Scrollport width=%d, want 99", rtl, w)
			}
		}
	})

	// DE3: SourceFlexViolation stays local to direct flex container, never propagated to ancestor or set without overflow.
	t.Run("de3_flex_violation_no_ancestor_propagation", func(t *testing.T) {
		tree := NewTree()
		aS := DefaultStyle()
		aS.FlexBasis = Length(200)
		aS.FlexShrink = 1
		aS.MinSize.Width = Length(120)
		bS := aS
		bS.MinSize.Width = Length(100)
		innerS := DefaultStyle()
		innerS.Size = lengthSize(200, 24)
		innerS.FlexShrink = 0
		inner := tree.NewNode(innerS, tree.NewLeaf(aS, nil), tree.NewLeaf(bS, nil))
		outerS := DefaultStyle()
		outerS.Size = lengthSize(150, 40)
		outer := tree.NewNode(outerS, inner)
		mustCompute(t, tree, outer, definiteAvailable(150, 40), Options{RoundingScale: 1})
		ig := mustPhysGeom(t, tree, inner)
		og := mustPhysGeom(t, tree, outer)
		if ig.Overflow.Flags&PhysicalOverflowSourceFlexViolation == 0 {
			t.Fatalf("inner direct flex container missing SourceFlexViolation: %+v", ig.Overflow)
		}
		if og.Overflow.Flags&PhysicalOverflowSourceContent == 0 {
			t.Fatalf("outer container missing SourceContent: %+v", og.Overflow)
		}
		if og.Overflow.Flags&PhysicalOverflowSourceFlexViolation != 0 {
			t.Fatalf("SourceFlexViolation illegally propagated to ancestor: %+v", og.Overflow)
		}
	})

	// Overconstrained TailPadClosesScrollport == false preserves real offset and overflow.
	t.Run("tail_pad_overconstrained_false", func(t *testing.T) {
		tree := NewTree()
		svS := DefaultStyle()
		svS.Overflow.Y = OverflowScroll
		svS.ScrollbarWidth = 10
		svS.Padding = edges(Length(12))
		svS.Size = lengthSize(20, 20)
		sv := tree.NewNode(svS, tree.NewLeaf(lengthStyle(10, 10), nil))
		mustCompute(t, tree, sv, definiteAvailable(20, 20), Options{RoundingScale: 1})
		if tree.physPlans[sv].tailPadClosesX {
			t.Fatal("expected tailPadClosesX=false for overconstrained scroll container")
		}
		g := mustPhysGeom(t, tree, sv)
		if !g.Overflow.HasRealOverflow {
			t.Fatalf("expected real overflow on overconstrained scroll container, got %+v", g.Overflow)
		}
	})

	// Cache hit with mismatched physAnswerRev falls back to miss and recomputes valid plan.
	t.Run("cache_hit_answer_rev_mismatch_recomputes", func(t *testing.T) {
		tree := NewTree()
		child := tree.NewLeaf(lengthStyle(30, 20), nil)
		root := tree.NewNode(lengthStyle(60, 40), child)
		mustCompute(t, tree, root, definiteAvailable(60, 40), Options{RoundingScale: 1})
		tree.physAnswerRev[child] = 0
		tree.MarkDirty(root)
		mustCompute(t, tree, root, definiteAvailable(60, 40), Options{RoundingScale: 1})
		if !tree.hasValidPhysPlan(child, 1) {
			t.Fatal("expected mismatched answerRev to recompute and restore valid plan")
		}
	})
}

func lengthStyle(w, h float32) Style {
	s := DefaultStyle()
	s.Size = lengthSize(w, h)
	s.FlexShrink = 0
	return s
}
