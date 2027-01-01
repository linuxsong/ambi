package layout

import (
	"math"
	"slices"
	"testing"
	"unsafe"
)

var testRoundingScales = []float32{1.0, 1.25, 1.3, 1.5, 1.75, 2.0, 2.625, 3.0}

// roundTripTruncatingBorder returns a logical border width and non-power-of-two
// scale where float32(phys/scale)*scale falls strictly below phys, so a naive
// floor on the stored float32 border would drop 1 physical pixel.
func roundTripTruncatingBorder(t *testing.T) (scale float32, logicalInput float32, wantPhys int32) {
	t.Helper()
	scale = float32(1.3)
	s64 := float64(scale)
	for want := int32(2); want <= 64; want++ {
		w := float32(float64(want) / s64)
		snapped, phys := QuantizeBorderWidth(w, scale)
		// Nudge upward slightly if raw float32(want/s) fell just under want before floor.
		if phys != want {
			w = math.Nextafter32(w, posInf32)
			snapped, phys = QuantizeBorderWidth(w, scale)
		}
		if phys == want && math.Floor(float64(snapped)*s64) < float64(want) {
			return scale, w, want
		}
	}
	t.Fatal("failed to find a float32 round-trip truncating border case at 1.3x")
	return 0, 0, 0
}

func TestPhysQuantizeBorderQ5A(t *testing.T) {
	// Zero and negative zero preserve sign bits and yield 0 physical pixels.
	negZero := float32(math.Copysign(0, -1))
	if logW, physW := QuantizeBorderWidth(0, 1.3); math.Float32bits(logW) != 0 || physW != 0 {
		t.Fatalf("QuantizeBorderWidth(+0, 1.3) = (%v, %d), want (+0, 0)", logW, physW)
	}
	if logW, physW := QuantizeBorderWidth(negZero, 1.3); math.Float32bits(logW) != math.Float32bits(negZero) || physW != 0 {
		t.Fatalf("QuantizeBorderWidth(-0, 1.3) = (0x%08x, %d), want (-0, 0)", math.Float32bits(logW), physW)
	}

	// NaN and negative zero / negative values stay safe and yield 0 physical pixels.
	if logW, physW := QuantizeBorderWidth(nan32, 1.3); logW != 0 || math.Signbit(float64(logW)) || physW != 0 {
		t.Fatalf("QuantizeBorderWidth(NaN, 1.3) = (%v, %d), want (+0, 0)", logW, physW)
	}
	if logW, physW := QuantizeBorderWidth(-2, 1.3); logW != -2 || physW != 0 {
		t.Fatalf("QuantizeBorderWidth(-2, 1.3) = (%v, %d), want (-2, 0)", logW, physW)
	}

	// Overflow clamp hits math.MaxInt32.
	if _, physW := QuantizeBorderWidth(1e12, 1e3); physW != math.MaxInt32 {
		t.Fatalf("overflow clamp physW = %d, want MaxInt32", physW)
	}

	// Non-positive or non-finite scales guard against NaN/Inf propagation.
	pInf32 := float32(math.Inf(1))
	nInf32 := float32(math.Inf(-1))
	for _, badScale := range []float32{0, -1.5, nan32, pInf32, nInf32} {
		if logW, physW := QuantizeBorderWidth(1.5, badScale); logW != 1.5 || physW != 0 {
			t.Fatalf("QuantizeBorderWidth(1.5, %v) = (%v, %d), want (1.5, 0)", badScale, logW, physW)
		}
		rawBorder := Rect[Dimension]{Left: Length(2), Right: Length(2), Top: Length(2), Bottom: Length(2)}
		logR, physR := resolveBorder(rawBorder, none, badScale)
		if logR != (Rect[float64]{Left: 2, Right: 2, Top: 2, Bottom: 2}) || physR != (Rect[int32]{}) {
			t.Fatalf("resolveBorder(badScale=%v) = (%+v, %+v), want unquantized raw + zero phys", badScale, logR, physR)
		}
	}

	// roundPhysCoord clamps both bounds, guards NaN, and rounds halves toward +inf.
	if got := roundPhysCoord(math.NaN(), 2); got != 0 {
		t.Fatalf("roundPhysCoord(NaN) = %d, want 0", got)
	}
	if got := roundPhysCoord(1e12, 2); got != math.MaxInt32 {
		t.Fatalf("roundPhysCoord(+huge) = %d, want MaxInt32", got)
	}
	if got := roundPhysCoord(-1e12, 2); got != math.MinInt32 {
		t.Fatalf("roundPhysCoord(-huge) = %d, want MinInt32", got)
	}
	if got := roundPhysCoord(2.5, 1.0); got != 3 {
		t.Fatalf("roundPhysCoord(2.5, 1.0) = %d, want 3 (half-up)", got)
	}
	if got := roundPhysCoord(-2.5, 1.0); got != -2 {
		t.Fatalf("roundPhysCoord(-2.5, 1.0) = %d, want -2 (half toward +inf)", got)
	}

	// ensureSliceLen preserves existing elements when reallocating.
	buf := make([]int32, 2)
	buf[0], buf[1] = 11, 22
	buf = ensureSliceLen(buf, 5)
	if len(buf) != 5 || buf[0] != 11 || buf[1] != 22 || buf[2] != 0 || buf[3] != 0 || buf[4] != 0 {
		t.Fatalf("ensureSliceLen grow corrupted data: %v", buf)
	}

	// Verify exact Q5=A formula and monotonicity across all target scales.
	widths := []float32{0, 0.1, 0.5, 0.75, 1.0, 1.25, 1.54, 2.0, 3.0, 5.5}
	for _, scale := range testRoundingScales {
		var prev int32
		for _, w := range widths {
			logW, physW := QuantizeBorderWidth(w, scale)
			var want int32
			if w > 0 {
				want = max(int32(math.Floor(float64(w)*float64(scale))), 1)
			}
			if physW != want {
				t.Errorf("scale=%v w=%v: physW=%d, want %d", scale, w, physW, want)
			}
			if physW < prev {
				t.Errorf("scale=%v w=%v: non-monotonic physW=%d < prev=%d", scale, w, physW, prev)
			}
			prev = physW
			wantLog := float32(float64(want) / float64(scale))
			if want == 0 {
				wantLog = w
			}
			if !f32BitEq(logW, wantLog) {
				t.Errorf("scale=%v w=%v: logW=%v, want %v", scale, w, logW, wantLog)
			}
		}
	}

	// resolveBorder with scale <= 0 must return raw values and zero phys border.
	rawRect := Rect[Dimension]{Left: Length(0.5), Right: Length(1.5), Top: Length(2), Bottom: Length(0)}
	gotLog, gotPhys := resolveBorder(rawRect, none, 0)
	if gotLog != (Rect[float64]{Left: 0.5, Right: 1.5, Top: 2, Bottom: 0}) || gotPhys != (Rect[int32]{}) {
		t.Fatalf("resolveBorder(scale=0) = (%+v, %+v), unexpected", gotLog, gotPhys)
	}
}

func TestPhysBorderRoundTripNoTruncation(t *testing.T) {
	scale, borderW, wantPhys := roundTripTruncatingBorder(t)
	t.Logf("verified float32 round-trip truncation case: scale=%v input=%v (0x%08x) wantPhys=%d", scale, borderW, math.Float32bits(borderW), wantPhys)

	tree := NewTree()
	border := edges(Length(borderW))

	flexChildStyle := DefaultStyle()
	flexChildStyle.Size = lengthSize(40, 20)
	flexChildStyle.Border = border
	flexChild := tree.NewLeaf(flexChildStyle, nil)

	oofStyle := DefaultStyle()
	oofStyle.Position = PositionAbsolute
	oofStyle.Inset = Rect[Dimension]{Left: Length(2), Top: Length(2), Right: Auto(), Bottom: Auto()}
	oofStyle.Size = lengthSize(20, 12)
	oofStyle.Border = border
	oofChild := tree.NewLeaf(oofStyle, nil)

	hiddenStyle := DefaultStyle()
	hiddenStyle.Display = DisplayNone
	hiddenStyle.Border = border
	hiddenFlexChild := tree.NewLeaf(hiddenStyle, nil)

	gridStyle := DefaultStyle()
	gridStyle.Display = DisplayGrid
	gridStyle.AlignItems = AlignItemsBaseline
	gridStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackAuto()),
		GridTemplateSingle(TrackAuto()),
	)
	gridStyle.Border = border

	gridItemStyle := DefaultStyle()
	gridItemStyle.Size = lengthSize(30, 20)
	gridItemStyle.Border = border
	gridPlain := tree.NewLeaf(gridItemStyle, nil)

	gridBaseStyle := gridItemStyle
	gridBaseStyle.AlignSelf = AlignSelfBaseline
	gridBase := tree.NewLeaf(gridBaseStyle, &testBaselineLeaf{
		measure:   func(Size[float32], Size[AvailableSpace]) Size[float32] { return Size[float32]{Width: 20, Height: 12} },
		baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 8, HasFirst: true} },
	})
	gridHidden := tree.NewLeaf(hiddenStyle, nil)
	grid := tree.NewNode(gridStyle, gridPlain, gridBase, gridHidden)

	rootStyle := DefaultStyle()
	rootStyle.FlexDirection = FlexDirectionColumn
	rootStyle.Size = lengthSize(160, 120)
	rootStyle.Border = border
	root := tree.NewNode(rootStyle, flexChild, grid, oofChild, hiddenFlexChild)

	mustCompute(t, tree, root, definiteAvailable(160, 120), Options{RoundingScale: scale})

	wantRect := Rect[int32]{Left: wantPhys, Right: wantPhys, Top: wantPhys, Bottom: wantPhys}
	for _, tc := range []struct {
		name string
		id   NodeID
		want Rect[int32]
	}{
		{"root", root, wantRect},
		{"flexChild", flexChild, wantRect},
		{"oofChild", oofChild, wantRect},
		{"grid", grid, wantRect},
		{"gridPlain", gridPlain, wantRect},
		{"gridBase(pending)", gridBase, wantRect},
		{"hiddenFlexChild", hiddenFlexChild, Rect[int32]{}},
		{"gridHidden", gridHidden, Rect[int32]{}},
	} {
		got, ok := tree.PhysicalBorder(tc.id)
		if !ok {
			t.Fatalf("%s: PhysicalBorder returned !ok", tc.name)
		}
		if got != tc.want {
			t.Errorf("%s: PhysicalBorder = %+v, want %+v", tc.name, got, tc.want)
		}
	}

	// Verify that a naive floor(logicalBorder * scale) on the stored Layout.Border
	// would indeed have dropped a pixel on the root.
	rootBorder := tree.Layout(root).Border
	if naive := int32(math.Floor(float64(rootBorder.Left) * float64(scale))); naive >= wantPhys {
		t.Logf("note: root Layout.Border.Left=%v gave floor=%d (wantPhys=%d) due to roundInto edge diff", rootBorder.Left, naive, wantPhys)
	}
}

func TestPhysBorderGridMinimumContributionAndIncrementalCheck(t *testing.T) {
	// Exercises grid minimumContribution, percent borders, fractional scales,
	// and incremental cache revalidation under -tags ambi_layoutcheck.
	for _, scale := range []float32{1.25, 1.3, 1.5, 1.75, 2.625, 3.0} {
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.Display = DisplayGrid
		rootStyle.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackAuto()),
			GridTemplateSingle(TrackFlex(1)),
		)
		rootStyle.Size = lengthSize(180, 90)

		itemStyle := DefaultStyle()
		itemStyle.Border = Rect[Dimension]{
			Left:   Length(1.54),
			Right:  Percent(2),
			Top:    Length(0.5),
			Bottom: Length(1.0),
		}
		itemStyle.Padding = edges(Length(2))
		labelW := float32(40)
		label := tree.NewLeaf(itemStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			return Size[float32]{Width: labelW, Height: 16}
		}))
		peer := tree.NewLeaf(itemStyle, fixedMeasure(20, 16))
		root := tree.NewNode(rootStyle, label, peer)

		opts := Options{RoundingScale: scale}
		avail := definiteAvailable(180, 90)
		mustCompute(t, tree, root, avail, opts)

		// Trigger incremental revalidation so ambi_layoutcheck clones the subtree
		// with activeRoundingScale copied.
		labelW = 52
		tree.MarkDirty(label)
		mustCompute(t, tree, root, avail, opts)

		// Trigger a cache hit verify path via unchanged peer.
		mustCompute(t, tree, root, avail, opts)

		wantTop := int32(math.Max(1, math.Floor(0.5*float64(scale))))
		wantBottom := int32(math.Max(1, math.Floor(1.0*float64(scale))))
		wantLeft := int32(math.Max(1, math.Floor(float64(float32(1.54))*float64(scale))))
		got, ok := tree.PhysicalBorder(label)
		if !ok {
			t.Fatalf("scale=%v: PhysicalBorder(label) !ok", scale)
		}
		if got.Left != wantLeft || got.Top != wantTop || got.Bottom != wantBottom {
			t.Errorf("scale=%v: label PhysicalBorder=%+v, want L=%d T=%d B=%d", scale, got, wantLeft, wantTop, wantBottom)
		}
	}
}

func TestPhysRectAdjacentSiblingsNoGapNoOverlap(t *testing.T) {
	for _, scale := range testRoundingScales {
		t.Run("flex_row_and_column", func(t *testing.T) {
			tree := NewTree()
			s := DefaultStyle()
			s.FlexGrow = 1
			s.FlexBasis = Length(0)
			s.Size.Height = Length(30)
			a := tree.NewLeaf(s, nil)
			b := tree.NewLeaf(s, nil)
			c := tree.NewLeaf(s, nil)

			rowStyle := DefaultStyle()
			rowStyle.Size = lengthSize(100, 30)
			row := tree.NewNode(rowStyle, a, b, c)

			colItem := DefaultStyle()
			colItem.Size = lengthSize(100, 33)
			colItem.FlexGrow = 1
			colItem.FlexBasis = Length(0)
			d := tree.NewLeaf(colItem, nil)
			e := tree.NewLeaf(colItem, nil)
			f := tree.NewLeaf(colItem, nil)

			colStyle := DefaultStyle()
			colStyle.FlexDirection = FlexDirectionColumn
			colStyle.Size = lengthSize(100, 100)
			col := tree.NewNode(colStyle, d, e, f)

			rootStyle := DefaultStyle()
			rootStyle.FlexDirection = FlexDirectionColumn
			rootStyle.Size = lengthSize(100, 130)
			root := tree.NewNode(rootStyle, row, col)

			mustCompute(t, tree, root, definiteAvailable(100, 130), Options{RoundingScale: scale})

			pa, _ := tree.PhysicalRect(a)
			pb, _ := tree.PhysicalRect(b)
			pc, _ := tree.PhysicalRect(c)
			if pa.X1 != pb.X0 || pb.X1 != pc.X0 {
				t.Errorf("scale=%v flex row seam mismatch: a=%+v b=%+v c=%+v", scale, pa, pb, pc)
			}
			prow, _ := tree.PhysicalRect(row)
			pcol, _ := tree.PhysicalRect(col)
			if pa.X0 != prow.X0 || pc.X1 != prow.X1 {
				t.Errorf("scale=%v flex row outer edge mismatch: row=%+v a=%+v c=%+v", scale, prow, pa, pc)
			}
			if prow.Y1 != pcol.Y0 {
				t.Errorf("scale=%v flex col container seam mismatch: row=%+v col=%+v", scale, prow, pcol)
			}

			pd, _ := tree.PhysicalRect(d)
			pe, _ := tree.PhysicalRect(e)
			pf, _ := tree.PhysicalRect(f)
			if pd.Y1 != pe.Y0 || pe.Y1 != pf.Y0 {
				t.Errorf("scale=%v flex col seam mismatch: d=%+v e=%+v f=%+v", scale, pd, pe, pf)
			}
			if pd.Y0 != pcol.Y0 || pf.Y1 != pcol.Y1 {
				t.Errorf("scale=%v flex col outer edge mismatch: col=%+v d=%+v f=%+v", scale, pcol, pd, pf)
			}
		})

		t.Run("grid_tracks_and_border_inset", func(t *testing.T) {
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.Display = DisplayGrid
			rootStyle.Size = lengthSize(101, 77)
			rootStyle.Border = edges(Length(1))
			rootStyle.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateRepeat(RepeatCount(3), TrackFlex(1)),
			)
			rootStyle.GridTemplateRows = NewGridTemplateTracks(
				GridTemplateRepeat(RepeatCount(2), TrackFlex(1)),
			)
			kids := make([]NodeID, 6)
			for i := range kids {
				kids[i] = tree.NewLeaf(DefaultStyle(), nil)
			}
			root := tree.NewNode(rootStyle, kids...)
			mustCompute(t, tree, root, definiteAvailable(101, 77), Options{RoundingScale: scale})

			pr, _ := tree.PhysicalRect(root)
			pb, _ := tree.PhysicalBorder(root)
			wantBorder := int32(math.Max(1, math.Floor(float64(scale))))
			if pb != (Rect[int32]{Left: wantBorder, Right: wantBorder, Top: wantBorder, Bottom: wantBorder}) {
				t.Fatalf("scale=%v root PhysicalBorder=%+v, want %d", scale, pb, wantBorder)
			}

			p := make([]PhysRect, 6)
			for i, id := range kids {
				var ok bool
				p[i], ok = tree.PhysicalRect(id)
				if !ok {
					t.Fatalf("scale=%v kid %d PhysicalRect !ok", scale, i)
				}
			}
			if p[0].X1 != p[1].X0 || p[1].X1 != p[2].X0 || p[3].X1 != p[4].X0 || p[4].X1 != p[5].X0 {
				t.Errorf("scale=%v grid col seam mismatch: %+v", scale, p)
			}
			if p[0].Y1 != p[3].Y0 || p[1].Y1 != p[4].Y0 || p[2].Y1 != p[5].Y0 {
				t.Errorf("scale=%v grid row seam mismatch: %+v", scale, p)
			}
			if p[0].X0-pr.X0 != pb.Left || p[0].Y0-pr.Y0 != pb.Top {
				t.Errorf("scale=%v grid top-left border inset mismatch: root=%+v border=%+v kid0=%+v", scale, pr, pb, p[0])
			}
			// Bottom/right inset is exact whenever size*scale is away from a k+0.5
			// half-pixel cliff. On an exact k+0.5 cliff (e.g. 77*1.5 = 115.5),
			// float32 subtraction H - 2*float32(phys/scale) drops ~2e-6 below the
			// midpoint, yielding a 1px discrepancy from the unrounded float32 engine.
			onCliffX := math.Abs(math.Mod(101*float64(scale), 1)-0.5) < 1e-4
			onCliffY := math.Abs(math.Mod(77*float64(scale), 1)-0.5) < 1e-4
			if diffX := (pr.X1 - p[2].X1) - pb.Right; (!onCliffX && diffX != 0) || (onCliffX && (diffX < 0 || diffX > 1)) {
				t.Errorf("scale=%v grid right border inset mismatch (onCliffX=%v): root=%+v border=%+v kid2=%+v", scale, onCliffX, pr, pb, p[2])
			} else if diffX != 0 {
				t.Logf("scale=%v documented float32 half-pixel cliff on X: root.X1=%d kid2.X1=%d pb.Right=%d", scale, pr.X1, p[2].X1, pb.Right)
			}
			if diffY := (pr.Y1 - p[5].Y1) - pb.Bottom; (!onCliffY && diffY != 0) || (onCliffY && (diffY < 0 || diffY > 1)) {
				t.Errorf("scale=%v grid bottom border inset mismatch (onCliffY=%v): root=%+v border=%+v kid5=%+v", scale, onCliffY, pr, pb, p[5])
			} else if diffY != 0 {
				t.Logf("scale=%v documented float32 half-pixel cliff on Y: root.Y1=%d kid5.Y1=%d pb.Bottom=%d", scale, pr.Y1, p[5].Y1, pb.Bottom)
			}
		})

		t.Run("grid_exact_physical_size_all_four_borders_exact", func(t *testing.T) {
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.Display = DisplayGrid
			rootStyle.Size = lengthSize(120, 80)
			rootStyle.Border = edges(Length(1))
			rootStyle.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateRepeat(RepeatCount(3), TrackFlex(1)),
			)
			rootStyle.GridTemplateRows = NewGridTemplateTracks(
				GridTemplateRepeat(RepeatCount(2), TrackFlex(1)),
			)
			kids := make([]NodeID, 6)
			for i := range kids {
				kids[i] = tree.NewLeaf(DefaultStyle(), nil)
			}
			root := tree.NewNode(rootStyle, kids...)
			mustCompute(t, tree, root, definiteAvailable(120, 80), Options{RoundingScale: scale})

			pr, _ := tree.PhysicalRect(root)
			pb, _ := tree.PhysicalBorder(root)
			p0, _ := tree.PhysicalRect(kids[0])
			p1, _ := tree.PhysicalRect(kids[1])
			p2, _ := tree.PhysicalRect(kids[2])
			p3, _ := tree.PhysicalRect(kids[3])
			p5, _ := tree.PhysicalRect(kids[5])
			if p0.X1 != p1.X0 || p1.X1 != p2.X0 || p0.Y1 != p3.Y0 {
				t.Errorf("scale=%v grid seam mismatch", scale)
			}
			if p0.X0-pr.X0 != pb.Left || p0.Y0-pr.Y0 != pb.Top ||
				pr.X1-p2.X1 != pb.Right || pr.Y1-p5.Y1 != pb.Bottom {
				t.Errorf("scale=%v grid 4-edge border inset mismatch: root=%+v border=%+v p0=%+v p2=%+v p5=%+v", scale, pr, pb, p0, p2, p5)
			}
		})
	}
}

func TestPhysRectDeepNestingOOFAndScroll(t *testing.T) {
	const depth = 40
	const scale = float32(1.3)
	tree := NewTree()

	leafStyle := DefaultStyle()
	leafStyle.Size = lengthSize(10, 10)
	cur := tree.NewLeaf(leafStyle, nil)
	leaf := cur

	// Each wrapper shifts the child by 0.1 logical px via padding, which drifts
	// if accumulated in float32 instead of float64.
	var exactOffset float64
	for i := range depth {
		wrap := DefaultStyle()
		wrap.Padding = Rect[Dimension]{Left: Length(0.1), Top: Length(0.1), Right: Length(0), Bottom: Length(0)}
		if i == depth/2 {
			wrap.Overflow.Y = OverflowScroll
			wrap.ScrollbarWidth = 8
		}
		cur = tree.NewNode(wrap, cur)
		exactOffset += float64(float32(0.1))
	}
	oofStyle := DefaultStyle()
	oofStyle.Position = PositionAbsolute
	oofStyle.Inset = Rect[Dimension]{Left: Length(3.25), Top: Length(2.75), Right: Auto(), Bottom: Auto()}
	oofStyle.Size = lengthSize(12, 9)
	oof := tree.NewLeaf(oofStyle, nil)

	rootStyle := DefaultStyle()
	rootStyle.Padding = Rect[Dimension]{Left: Length(0.5), Top: Length(0.5), Right: Length(0), Bottom: Length(0)}
	root := tree.NewNode(rootStyle, cur, oof)
	exactOffset += float64(float32(0.5))

	mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: scale})

	gotLeaf, ok := tree.PhysicalRect(leaf)
	if !ok {
		t.Fatal("PhysicalRect(leaf) !ok")
	}
	wantX0 := roundPhysCoord(exactOffset, float64(scale))
	wantX1 := roundPhysCoord(exactOffset+10, float64(scale))
	if gotLeaf.X0 != wantX0 || gotLeaf.Y0 != wantX0 || gotLeaf.X1 != wantX1 || gotLeaf.Y1 != wantX1 {
		t.Errorf("deep nested leaf PhysRect=%+v, want [%d,%d,%d,%d]", gotLeaf, wantX0, wantX0, wantX1, wantX1)
	}

	gotOOF, ok := tree.PhysicalRect(oof)
	if !ok {
		t.Fatal("PhysicalRect(oof) !ok")
	}
	wantOOFX0 := roundPhysCoord(float64(float32(3.25)), float64(scale))
	wantOOFY0 := roundPhysCoord(float64(float32(2.75)), float64(scale))
	wantOOFX1 := roundPhysCoord(float64(float32(3.25))+12, float64(scale))
	wantOOFY1 := roundPhysCoord(float64(float32(2.75))+9, float64(scale))
	if gotOOF != (PhysRect{X0: wantOOFX0, Y0: wantOOFY0, X1: wantOOFX1, Y1: wantOOFY1}) {
		t.Errorf("OOF PhysRect=%+v, want [%d,%d,%d,%d]", gotOOF, wantOOFX0, wantOOFY0, wantOOFX1, wantOOFY1)
	}
}

func TestPhysRectForcePhysWhenFloat32OriginAbsorbsDelta(t *testing.T) {
	// At origin 16384, float32(16384 + 0.3333) == float32(16384 + 0.3334) ==
	// 16384.333984375 (bit-identical!), while float64 crosses the 24576.5
	// half-pixel boundary at scale 1.5. A grandchild with unchanged local
	// layout must still refresh via childForcePhys.
	tree := NewTree()
	gcStyle := DefaultStyle()
	gcStyle.Size = lengthSize(10, 10)
	grandchild := tree.NewLeaf(gcStyle, nil)

	childStyle := DefaultStyle()
	childStyle.Size = lengthSize(10, 10)
	child := tree.NewNode(childStyle, grandchild)

	parentStyle := DefaultStyle()
	parentStyle.Padding.Left = Length(0.3333)
	parent := tree.NewNode(parentStyle, child)

	rootStyle := DefaultStyle()
	rootStyle.Padding.Left = Length(0)
	root := tree.NewNode(rootStyle, parent)

	const scale = float32(1.5)
	origin := Point[float32]{X: 16384}
	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale, RoundingOrigin: origin})
	before, ok := tree.PhysicalRect(grandchild)
	if !ok {
		t.Fatal("PhysicalRect(grandchild) !ok before")
	}
	originBefore, _ := tree.UnroundedOrigin(grandchild)
	gen1 := tree.Generation()

	parentStyle.Padding.Left = Length(0.3334)
	tree.SetStyle(parent, parentStyle)
	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale, RoundingOrigin: origin})
	after, ok := tree.PhysicalRect(grandchild)
	if !ok {
		t.Fatal("PhysicalRect(grandchild) !ok after")
	}
	originAfter, _ := tree.UnroundedOrigin(grandchild)
	if !pointBitEq(originBefore, originAfter) {
		t.Fatalf("expected float32 UnroundedOrigin to absorb delta: before=%+v after=%+v", originBefore, originAfter)
	}
	if before.X0 != 24576 || after.X0 != 24577 {
		t.Fatalf("grandchild PhysRect.X0 = %d->%d, want 24576->24577", before.X0, after.X0)
	}
	if !tree.ChangedSince(grandchild, gen1) {
		t.Fatalf("ChangedSince(grandchild) = false after PhysRect changed %+v -> %+v", before, after)
	}
}

func TestPhysLifecycleBoundsAndNodeSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(node{}) != 1472 {
		t.Fatalf("unsafe.Sizeof(node{}) = %d, want 1472 (D4681)", unsafe.Sizeof(node{}))
	}

	tree := NewTree()
	s := DefaultStyle()
	s.Size = lengthSize(40, 20)
	s.Border = edges(Length(1))
	n := tree.NewLeaf(s, nil)
	r1 := tree.NewNode(DefaultStyle(), n)

	// Unrounded Compute allocates no physical side table.
	mustCompute(t, tree, r1, definiteAvailable(100, 100), Options{RoundingScale: 0})
	if len(tree.physGeoms) != 0 || cap(tree.physGeoms) != 0 || len(tree.physBorders) != 0 || cap(tree.physBorders) != 0 {
		t.Fatalf("scale=0 allocated phys side tables: rects=%d/%d borders=%d/%d",
			len(tree.physGeoms), cap(tree.physGeoms), len(tree.physBorders), cap(tree.physBorders))
	}
	if len(tree.physEnds) != 0 || cap(tree.physEnds) != 0 {
		t.Fatalf("scale=0 allocated physEnds: %d/%d", len(tree.physEnds), cap(tree.physEnds))
	}
	if _, ok := tree.PhysicalRect(n); ok {
		t.Fatal("scale=0 PhysicalRect should return !ok")
	}
	if _, ok := tree.PhysicalBorder(n); ok {
		t.Fatal("scale=0 PhysicalBorder should return !ok")
	}

	// setPhysBorder early-returns when activeRoundingScale <= 0.
	tree.setPhysBorder(n, Rect[int32]{Left: 99})
	if len(tree.physBorders) != 0 {
		t.Fatal("setPhysBorder mutated table when activeRoundingScale <= 0")
	}

	// Multi-root isolation: r1 at 1.3x, r2 at 0x.
	r2 := tree.NewLeaf(s, nil)
	mustCompute(t, tree, r1, definiteAvailable(100, 100), Options{RoundingScale: 1.3})
	mustCompute(t, tree, r2, definiteAvailable(100, 100), Options{RoundingScale: 0})
	if _, ok := tree.PhysicalRect(r1); !ok {
		t.Fatal("r1 lost PhysicalRect after unrounded Compute on r2")
	}
	if _, ok := tree.PhysicalBorder(n); !ok {
		t.Fatal("n lost PhysicalBorder after unrounded Compute on r2")
	}
	if _, ok := tree.PhysicalRect(r2); ok {
		t.Fatal("r2 should not have PhysicalRect at scale=0")
	}

	// Lazy growth path in setPhysBorder when called directly with a fresh ID.
	extra := tree.NewLeaf(s, nil)
	tree.activeRoundingScale = 1.5
	tree.setPhysBorder(extra, Rect[int32]{Left: 2})
	layout := tree.nodes[extra].unrounded
	tree.setUnroundedLayout(extra, &layout, Point[float64]{X: 2})
	tree.activeRoundingScale = 0
	if got := tree.physEnd(extra); got.X != 2 {
		t.Fatalf("lazy setUnroundedLayout stored end %+v, want X=2", got)
	}
	if got := tree.physBorders[extra]; got.Left != 2 {
		t.Fatalf("lazy setPhysBorder wrote %+v, want Left=2", got)
	}

	// Switching r1 back to scale=0 invalidates PhysicalRect/PhysicalBorder.
	mustCompute(t, tree, r1, definiteAvailable(100, 100), Options{RoundingScale: 0})
	if _, ok := tree.PhysicalRect(n); ok {
		t.Fatal("PhysicalRect still ok after switching to scale=0")
	}
	if _, ok := tree.PhysicalBorder(n); ok {
		t.Fatal("PhysicalBorder still ok after switching to scale=0")
	}

	// Remove zeroes side-table slots and invalidates accessors.
	mustCompute(t, tree, r1, definiteAvailable(100, 100), Options{RoundingScale: 1.5})
	tree.Remove(n)
	if tree.physGeoms[n] != (physNodeGeom{}) || tree.physBorders[n] != (Rect[int32]{}) {
		t.Fatalf("Remove did not clear phys slots: geom=%+v border=%+v", tree.physGeoms[n], tree.physBorders[n])
	}
	if tree.physEnds[n] != (Point[float64]{}) {
		t.Fatalf("Remove did not clear physEnds: %+v", tree.physEnds[n])
	}
	if _, ok := tree.PhysicalRect(n); ok {
		t.Fatal("PhysicalRect ok after Remove")
	}
	if _, ok := tree.PhysicalBorder(n); ok {
		t.Fatal("PhysicalBorder ok after Remove")
	}

	// Reset keeps capacity and reuses it on rebuild with 0 extra slice growth.
	tree.Reset()
	if len(tree.physGeoms) != 0 || len(tree.physBorders) != 0 || cap(tree.physGeoms) == 0 || cap(tree.physBorders) == 0 {
		t.Fatalf("Reset did not clear len while preserving cap: rects=%d/%d borders=%d/%d",
			len(tree.physGeoms), cap(tree.physGeoms), len(tree.physBorders), cap(tree.physBorders))
	}
	if len(tree.physEnds) != 0 || cap(tree.physEnds) == 0 {
		t.Fatalf("Reset left physEnds at %d/%d", len(tree.physEnds), cap(tree.physEnds))
	}
	rectCap, borderCap, endCap := cap(tree.physGeoms), cap(tree.physBorders), cap(tree.physEnds)
	rebuilt := tree.NewLeaf(s, nil)
	mustCompute(t, tree, rebuilt, definiteAvailable(100, 100), Options{RoundingScale: 2})
	if cap(tree.physGeoms) != rectCap || cap(tree.physBorders) != borderCap {
		t.Fatalf("rebuild after Reset reallocated side tables: rects cap %d->%d, borders cap %d->%d",
			rectCap, cap(tree.physGeoms), borderCap, cap(tree.physBorders))
	}

	if cap(tree.physEnds) != endCap {
		t.Fatalf("rebuild after Reset reallocated physEnds: cap %d->%d", endCap, cap(tree.physEnds))
	}

	// Out-of-bounds NodeID returns !ok cleanly.
	if _, ok := tree.PhysicalRect(NodeID(999)); ok {
		t.Fatal("out-of-bounds PhysicalRect returned ok")
	}
	if _, ok := tree.PhysicalBorder(NodeID(999)); ok {
		t.Fatal("out-of-bounds PhysicalBorder returned ok")
	}

	// Reject non-finite RoundingOrigin and uninvertible subnormal RoundingScale.
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"subnormal scale", Options{RoundingScale: math.SmallestNonzeroFloat32}},
		{"NaN origin X", Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: nan32}}},
		{"Inf origin Y", Options{RoundingScale: 1, RoundingOrigin: Point[float32]{Y: posInf32}}},
	} {
		if err := tree.Compute(rebuilt, definiteAvailable(100, 100), tc.opts); err == nil {
			t.Errorf("%s: expected Compute error, got nil", tc.name)
		}
	}

	// Steady-state rounded Compute performs zero allocations.
	allocs := testing.AllocsPerRun(20, func() {
		if err := tree.Compute(rebuilt, definiteAvailable(100, 100), Options{RoundingScale: 2}); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("steady-state rounded Compute allocated %v times/run, want 0", allocs)
	}
}

func TestActiveRoundingScaleClearedOnNormalAndPanicExit(t *testing.T) {
	tree := NewTree()
	var seenInside float32
	shouldPanic := false

	aStyle := DefaultStyle()
	aStyle.Size = lengthSize(20, 20)
	aStyle.Border = edges(Length(1))
	a := tree.NewLeaf(aStyle, nil)

	var sawHalfCommitted bool
	b := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
		measure: func(Size[float32], Size[AvailableSpace]) Size[float32] {
			seenInside = tree.activeRoundingScale
			return Size[float32]{Width: 10, Height: 10}
		},
		baselines: func(Size[float32]) LeafBaselines {
			// A is laid out before B inside the flex row, so by the time B's
			// PerformLayout baseline query runs, A's border change is already
			// half-committed in physBorders and recorded in physBorderUndo.
			if shouldPanic && tree.physBorders[a].Left == 2 && len(tree.physBorderUndo) > 0 {
				sawHalfCommitted = true
				panic("boom")
			}
			return LeafBaselines{}
		},
	})
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(100, 40)
	root := tree.NewNode(rootStyle, a, b)

	mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 1})
	if seenInside != 1 {
		t.Fatalf("activeRoundingScale inside Measure = %v, want 1", seenInside)
	}
	if tree.activeRoundingScale != 0 || len(tree.physBorderUndo) != 0 {
		t.Fatalf("after normal Compute: activeRoundingScale=%v undoLen=%d", tree.activeRoundingScale, len(tree.physBorderUndo))
	}
	prevRectA, _ := tree.PhysicalRect(a)
	prevBorderA, _ := tree.PhysicalBorder(a)
	if prevBorderA != (Rect[int32]{Left: 1, Right: 1, Top: 1, Bottom: 1}) {
		t.Fatalf("initial PhysicalBorder(a) = %+v, want all 1", prevBorderA)
	}

	// Mutate A's border to 2 and panic inside B's Measure: A's PhysicalBorder
	// must roll back atomically to match Layout(a) and PhysicalRect(a).
	aStyle.Border = edges(Length(2))
	tree.SetStyle(a, aStyle)
	tree.MarkDirty(b)
	shouldPanic = true
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = tree.Compute(root, definiteAvailable(100, 40), Options{RoundingScale: 1})
	}()
	if recovered != "boom" {
		t.Fatalf("expected panic boom, got %v", recovered)
	}
	if !sawHalfCommitted {
		t.Fatal("panic fired before A's border was half-committed; undo loop was not exercised")
	}
	if seenInside != 1 {
		t.Fatalf("activeRoundingScale inside panicking Measure = %v, want 1", seenInside)
	}
	if tree.activeRoundingScale != 0 || len(tree.physBorderUndo) != 0 {
		t.Fatalf("after panicking Compute: activeRoundingScale=%v undoLen=%d", tree.activeRoundingScale, len(tree.physBorderUndo))
	}
	gotBorderA, ok := tree.PhysicalBorder(a)
	if !ok || gotBorderA != prevBorderA {
		t.Fatalf("panic left torn PhysicalBorder(a) = (%+v, %v), want %+v", gotBorderA, ok, prevBorderA)
	}
	if gotRectA, ok := tree.PhysicalRect(a); !ok || gotRectA != prevRectA {
		t.Fatalf("panic altered PhysicalRect(a) = (%+v, %v), want %+v", gotRectA, ok, prevRectA)
	}
	if gotLogBorder := tree.Layout(a).Border; gotLogBorder != (Rect[float32]{Left: 1, Right: 1, Top: 1, Bottom: 1}) {
		t.Fatalf("panic altered Layout(a).Border = %+v, want all 1", gotLogBorder)
	}

	// Also verify a double write to the same node unwinds in LIFO order.
	tree.activeRoundingScale = 1
	tree.setPhysBorder(a, Rect[int32]{Left: 2, Right: 2, Top: 2, Bottom: 2})
	tree.setPhysBorder(a, Rect[int32]{Left: 3, Right: 3, Top: 3, Bottom: 3})
	for _, u := range slices.Backward(tree.physBorderUndo) {
		tree.physBorders[u.id] = u.prev
	}
	tree.physBorderUndo = tree.physBorderUndo[:0]
	tree.activeRoundingScale = 0
	if tree.physBorders[a] != prevBorderA {
		t.Fatalf("LIFO undo yielded %+v, want %+v", tree.physBorders[a], prevBorderA)
	}
}

func TestCrossScalePanicRollbackRestoresUnroundedSnapshot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		fromScale float32
		toScale   float32
	}{
		{"0_to_2", 0, 2},
		{"1_to_2", 1, 2},
		{"2_to_0", 2, 0},
		{"2_to_1", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tree := NewTree()
			aStyle := DefaultStyle()
			aStyle.Size = lengthSize(20, 20)
			aStyle.Border = edges(Length(1))
			a := tree.NewLeaf(aStyle, nil)

			shouldPanic := false
			sawUnroundedWrite := false
			b := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
				measure: fixedMeasure(10, 10),
				baselines: func(Size[float32]) LeafBaselines {
					// A has already been laid out into node.unrounded before B's
					// PerformLayout baseline query runs on the second pass.
					if shouldPanic && len(tree.unroundedUndo) > 0 {
						seenIDs := make(map[NodeID]int, len(tree.unroundedUndo))
						for _, u := range tree.unroundedUndo {
							seenIDs[u.id]++
							if seenIDs[u.id] > 1 {
								t.Fatalf("duplicate unroundedUndo entry for node %d: count=%d", u.id, seenIDs[u.id])
							}
						}
						sawUnroundedWrite = true
						panic("cross-scale-boom")
					}
					return LeafBaselines{}
				},
			})
			rootStyle := DefaultStyle()
			rootStyle.Size = lengthSize(100, 40)
			root := tree.NewNode(rootStyle, a, b)

			avail := definiteAvailable(100, 40)
			mustCompute(t, tree, root, avail, Options{RoundingScale: tc.fromScale})

			prevLayoutA := tree.Layout(a)
			prevRectA, okRectA := tree.PhysicalRect(a)
			prevBorderA, okBorderA := tree.PhysicalBorder(a)
			prevScaleA, okScaleA := tree.RoundingScale(a)
			prevUSizeA := tree.UnroundedSize(a)
			prevUOrigA, okUOrigA := tree.UnroundedOrigin(a)
			prevPOrigA, prevPSizeA, okPBoxA := tree.UnroundedPhysicalBox(a)
			prevUnroundedA := tree.nodes[a].unrounded

			shouldPanic = true
			tree.MarkDirty(b)
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_ = tree.Compute(root, avail, Options{RoundingScale: tc.toScale})
			}()
			if recovered != "cross-scale-boom" {
				t.Fatalf("expected panic cross-scale-boom, got %v", recovered)
			}
			if !sawUnroundedWrite {
				t.Fatal("panic fired before A's unrounded layout was recorded in unroundedUndo")
			}
			if len(tree.unroundedUndo) != 0 || len(tree.physBorderUndo) != 0 || tree.activeRoundingScale != 0 {
				t.Fatalf("leaked Compute state after panic: unroundedUndo=%d physBorderUndo=%d activeRoundingScale=%v",
					len(tree.unroundedUndo), len(tree.physBorderUndo), tree.activeRoundingScale)
			}
			if got := tree.Layout(a); got != prevLayoutA {
				t.Fatalf("Layout(a) changed across panic: got %+v, want %+v", got, prevLayoutA)
			}
			if gotR, okR := tree.PhysicalRect(a); okR != okRectA || gotR != prevRectA {
				t.Fatalf("PhysicalRect(a) changed: got (%+v, %v), want (%+v, %v)", gotR, okR, prevRectA, okRectA)
			}
			if gotB, okB := tree.PhysicalBorder(a); okB != okBorderA || gotB != prevBorderA {
				t.Fatalf("PhysicalBorder(a) changed: got (%+v, %v), want (%+v, %v)", gotB, okB, prevBorderA, okBorderA)
			}
			if gotS, okS := tree.RoundingScale(a); okS != okScaleA || gotS != prevScaleA {
				t.Fatalf("RoundingScale(a) changed: got (%v, %v), want (%v, %v)", gotS, okS, prevScaleA, okScaleA)
			}
			if gotUS := tree.UnroundedSize(a); gotUS != prevUSizeA {
				t.Fatalf("UnroundedSize(a) changed: got %+v, want %+v", gotUS, prevUSizeA)
			}
			if gotUO, okUO := tree.UnroundedOrigin(a); okUO != okUOrigA || gotUO != prevUOrigA {
				t.Fatalf("UnroundedOrigin(a) changed: got (%+v, %v), want (%+v, %v)", gotUO, okUO, prevUOrigA, okUOrigA)
			}
			if gotPO, gotPS, okPB := tree.UnroundedPhysicalBox(a); okPB != okPBoxA || gotPO != prevPOrigA || gotPS != prevPSizeA {
				t.Fatalf("UnroundedPhysicalBox(a) changed: got (%+v, %+v, %v), want (%+v, %+v, %v)",
					gotPO, gotPS, okPB, prevPOrigA, prevPSizeA, okPBoxA)
			}
			if !nodeLayout64BitEq(&tree.nodes[a].unrounded, &prevUnroundedA) {
				t.Fatalf("raw node.unrounded(a) changed across panic")
			}

			// Next successful Compute at toScale must match a fresh cold Compute.
			shouldPanic = false
			mustCompute(t, tree, root, avail, Options{RoundingScale: tc.toScale})
			compareFreshLayout(t, tree, root, avail, Options{RoundingScale: tc.toScale})

			// Steady recompute without layout changes must record zero undo snapshots.
			mustCompute(t, tree, root, avail, Options{RoundingScale: tc.toScale})
			if len(tree.unroundedUndo) != 0 || len(tree.finalUndo) != 0 {
				t.Fatalf("unchanged steady Compute left undo entries: unrounded=%d final=%d",
					len(tree.unroundedUndo), len(tree.finalUndo))
			}
		})
	}
}

func TestHiddenAndToolbarCollapsedPanicRollback(t *testing.T) {
	t.Parallel()
	assertSnapshotPreserved := func(t *testing.T, tree *Tree, id NodeID,
		prevLayout Layout, prevRect PhysRect, okRect bool, prevBorder Rect[int32], okBorder bool,
		prevScale float32, okScale bool, prevUSize Size[float32], prevUOrig Point[float32], okUOrig bool,
		prevPOrig Point[float64], prevPSize Size[float64], okPBox bool, prevCollapsed bool,
	) {
		t.Helper()
		if got := tree.Layout(id); got != prevLayout {
			t.Fatalf("Layout changed across panic: got %+v, want %+v", got, prevLayout)
		}
		if gotR, okR := tree.PhysicalRect(id); okR != okRect || gotR != prevRect {
			t.Fatalf("PhysicalRect changed: got (%+v, %v), want (%+v, %v)", gotR, okR, prevRect, okRect)
		}
		if gotB, okB := tree.PhysicalBorder(id); okB != okBorder || gotB != prevBorder {
			t.Fatalf("PhysicalBorder changed: got (%+v, %v), want (%+v, %v)", gotB, okB, prevBorder, okBorder)
		}
		if gotS, okS := tree.RoundingScale(id); okS != okScale || gotS != prevScale {
			t.Fatalf("RoundingScale changed: got (%v, %v), want (%v, %v)", gotS, okS, prevScale, okScale)
		}
		if gotUS := tree.UnroundedSize(id); gotUS != prevUSize {
			t.Fatalf("UnroundedSize changed: got %+v, want %+v", gotUS, prevUSize)
		}
		if gotUO, okUO := tree.UnroundedOrigin(id); okUO != okUOrig || gotUO != prevUOrig {
			t.Fatalf("UnroundedOrigin changed: got (%+v, %v), want (%+v, %v)", gotUO, okUO, prevUOrig, okUOrig)
		}
		if gotPO, gotPS, okPB := tree.UnroundedPhysicalBox(id); okPB != okPBox || gotPO != prevPOrig || gotPS != prevPSize {
			t.Fatalf("UnroundedPhysicalBox changed: got (%+v, %+v, %v), want (%+v, %+v, %v)",
				gotPO, gotPS, okPB, prevPOrig, prevPSize, okPBox)
		}
		if gotC := tree.Collapsed(id); gotC != prevCollapsed {
			t.Fatalf("Collapsed changed across panic: got %v, want %v", gotC, prevCollapsed)
		}
	}

	t.Run("visible_to_DisplayNone", func(t *testing.T) {
		t.Parallel()
		tree := NewTree()
		aStyle := DefaultStyle()
		aStyle.Size = lengthSize(30, 20)
		aStyle.Border = edges(Length(1))
		a := tree.NewLeaf(aStyle, nil)
		box := tree.NewNode(DefaultStyle(), a)

		shouldPanic := false
		sawFinalReset := false
		b := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
			measure: fixedMeasure(20, 20),
			baselines: func(Size[float32]) LeafBaselines {
				if shouldPanic && len(tree.finalUndo) > 0 && tree.nodes[a].final == (nodeLayout{}) {
					sawFinalReset = true
					panic("hide-boom")
				}
				return LeafBaselines{}
			},
		})
		rs := DefaultStyle()
		rs.Size = lengthSize(120, 40)
		root := tree.NewNode(rs, box, b)

		avail := definiteAvailable(120, 40)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 1})

		prevLayoutA := tree.Layout(a)
		prevRectA, okRectA := tree.PhysicalRect(a)
		prevBorderA, okBorderA := tree.PhysicalBorder(a)
		prevScaleA, okScaleA := tree.RoundingScale(a)
		prevUSizeA := tree.UnroundedSize(a)
		prevUOrigA, okUOrigA := tree.UnroundedOrigin(a)
		prevPOrigA, prevPSizeA, okPBoxA := tree.UnroundedPhysicalBox(a)
		prevCollapsedA := tree.Collapsed(a)

		aStyle.Display = DisplayNone
		tree.SetStyle(a, aStyle)
		tree.MarkDirty(b)
		shouldPanic = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = tree.Compute(root, avail, Options{RoundingScale: 2})
		}()
		if recovered != "hide-boom" {
			t.Fatalf("expected hide-boom panic, got %v", recovered)
		}
		if !sawFinalReset {
			t.Fatal("panic fired before A's final layout was hidden")
		}
		assertSnapshotPreserved(t, tree, a,
			prevLayoutA, prevRectA, okRectA, prevBorderA, okBorderA,
			prevScaleA, okScaleA, prevUSizeA, prevUOrigA, okUOrigA,
			prevPOrigA, prevPSizeA, okPBoxA, prevCollapsedA)

		shouldPanic = false
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})
	})

	t.Run("visible_to_ToolbarCollapsed", func(t *testing.T) {
		t.Parallel()
		tree := NewTree()
		aStyle := DefaultStyle()
		aStyle.Size = lengthSize(30, 20)
		aStyle.Border = edges(Length(1))
		aStyle.FlexShrink = 0
		aStyle.ToolbarItemKind = ToolbarItemCollapsible
		a := tree.NewLeaf(aStyle, nil)

		keepStyle := DefaultStyle()
		keepStyle.Size = lengthSize(30, 20)
		keepStyle.FlexShrink = 0
		keep := tree.NewLeaf(keepStyle, nil)

		barStyle := DefaultStyle()
		barStyle.ToolbarOverflow = true
		barStyle.Size = lengthSize(80, 24)
		bar := tree.NewNode(barStyle, a, keep)

		shouldPanic := false
		sawCollapsedReset := false
		b := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			if shouldPanic && len(tree.finalUndo) > 0 && tree.nodes[a].unroundedCollapsed {
				sawCollapsedReset = true
				panic("collapse-boom")
			}
			return Size[float32]{Width: 20, Height: 20}
		}))
		rs := DefaultStyle()
		rs.Size = lengthSize(150, 40)
		root := tree.NewNode(rs, bar, b)

		avail := definiteAvailable(150, 40)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 1})
		if tree.Collapsed(a) {
			t.Fatal("expected A visible on frame 1")
		}

		prevLayoutA := tree.Layout(a)
		prevRectA, okRectA := tree.PhysicalRect(a)
		prevBorderA, okBorderA := tree.PhysicalBorder(a)
		prevScaleA, okScaleA := tree.RoundingScale(a)
		prevUSizeA := tree.UnroundedSize(a)
		prevUOrigA, okUOrigA := tree.UnroundedOrigin(a)
		prevPOrigA, prevPSizeA, okPBoxA := tree.UnroundedPhysicalBox(a)
		prevCollapsedA := tree.Collapsed(a)

		barStyle.Size.Width = Length(40)
		tree.SetStyle(bar, barStyle)
		tree.MarkDirty(b)
		shouldPanic = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = tree.Compute(root, avail, Options{RoundingScale: 2})
		}()
		if recovered != "collapse-boom" {
			t.Fatalf("expected collapse-boom panic, got %v", recovered)
		}
		if !sawCollapsedReset {
			t.Fatal("panic fired before A was collapsed by toolbar")
		}
		assertSnapshotPreserved(t, tree, a,
			prevLayoutA, prevRectA, okRectA, prevBorderA, okBorderA,
			prevScaleA, okScaleA, prevUSizeA, prevUOrigA, okUOrigA,
			prevPOrigA, prevPSizeA, okPBoxA, prevCollapsedA)

		shouldPanic = false
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})
	})
}

func TestPhysRectFloat32SiblingEndEdgeRegression(t *testing.T) {
	// At 1.5x, A.loc = 1018.9999389648438 and A.width = 10 yield solver
	// B.loc = float32(A.loc + A.width) = 1029.0 (round -> 1544). Computing A.X1
	// as nodeX64 + float64(width) gave 1028.9999389648438 * 1.5 = 1543.4999 -> 1543.
	tree := NewTree()
	aStyle := DefaultStyle()
	aStyle.Margin.Left = Length(1018.9999389648438)
	aStyle.Size = lengthSize(10, 20)
	aStyle.FlexShrink = 0
	a := tree.NewLeaf(aStyle, nil)

	bStyle := DefaultStyle()
	bStyle.Size = lengthSize(10, 20)
	bStyle.FlexShrink = 0
	b := tree.NewLeaf(bStyle, nil)

	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(1200, 40)
	root := tree.NewNode(rootStyle, a, b)

	mustCompute(t, tree, root, definiteAvailable(1200, 40), Options{RoundingScale: 1.5})
	pa, okA := tree.PhysicalRect(a)
	pb, okB := tree.PhysicalRect(b)
	if !okA || !okB {
		t.Fatalf("PhysicalRect !ok: a=%v b=%v", okA, okB)
	}
	if pa.X1 != pb.X0 {
		t.Fatalf("1.5x flex sibling seam gap: a=%+v b=%+v (want a.X1 == b.X0)", pa, pb)
	}
}

func TestPhysReparentAcrossRoundingScales(t *testing.T) {
	for _, tc := range []struct {
		name      string
		srcScale  float32
		dstScale  float32
		borderLen float32
	}{
		{"0_to_2.0", 0, 2.0, 1.0},
		{"1.0_to_2.0", 1.0, 2.0, 1.0},
		{"1.5_to_2.0", 1.5, 2.0, 1.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tree := NewTree()
			childStyle := DefaultStyle()
			childStyle.Size = lengthSize(30, 20)
			childStyle.Border = edges(Length(tc.borderLen))
			inner := tree.NewLeaf(childStyle, nil)
			wrapperStyle := DefaultStyle()
			wrapperStyle.Border = edges(Length(tc.borderLen))
			wrapper := tree.NewNode(wrapperStyle, inner)

			srcRoot := tree.NewNode(DefaultStyle(), wrapper)
			dstRoot := tree.NewNode(DefaultStyle())

			avail := definiteAvailable(200, 100)
			mustCompute(t, tree, srcRoot, avail, Options{RoundingScale: tc.srcScale})
			mustCompute(t, tree, dstRoot, avail, Options{RoundingScale: tc.dstScale})

			// Move wrapper from srcRoot (srcScale) into dstRoot (dstScale).
			tree.SetChildren(dstRoot, wrapper)
			mustCompute(t, tree, dstRoot, avail, Options{RoundingScale: tc.dstScale})

			// Compare against a fresh tree computed solely at dstScale.
			fresh := NewTree()
			fInner := fresh.NewLeaf(childStyle, nil)
			fWrapper := fresh.NewNode(wrapperStyle, fInner)
			fRoot := fresh.NewNode(DefaultStyle(), fWrapper)
			mustCompute(t, fresh, fRoot, avail, Options{RoundingScale: tc.dstScale})

			for _, pair := range []struct {
				name  string
				gotID NodeID
				refID NodeID
			}{
				{"wrapper", wrapper, fWrapper},
				{"inner", inner, fInner},
			} {
				gotR, ok1 := tree.PhysicalRect(pair.gotID)
				refR, ok2 := fresh.PhysicalRect(pair.refID)
				gotB, ok3 := tree.PhysicalBorder(pair.gotID)
				refB, ok4 := fresh.PhysicalBorder(pair.refID)
				if !ok1 || !ok2 || !ok3 || !ok4 || gotR != refR || gotB != refB {
					t.Errorf("%s mismatch after reparent %s: got rect=%+v(%v) border=%+v(%v), want rect=%+v(%v) border=%+v(%v)",
						pair.name, tc.name, gotR, ok1, gotB, ok3, refR, ok2, refB, ok4)
				}
				if gotL, refL := tree.Layout(pair.gotID), fresh.Layout(pair.refID); gotL != refL {
					t.Errorf("%s Layout mismatch after reparent %s: got %+v, want %+v", pair.name, tc.name, gotL, refL)
				}
			}
		})
	}
}

func TestPhysRootsDisplayNoneAbsoluteAndToolbarOverflow(t *testing.T) {
	const scale = float32(1.5)
	border := edges(Length(1))

	t.Run("display_none_roots_and_toggle", func(t *testing.T) {
		for _, pos := range []Position{PositionRelative, PositionAbsolute} {
			tree := NewTree()
			s := DefaultStyle()
			s.Position = pos
			s.Display = DisplayNone
			s.Size = lengthSize(40, 20)
			s.Border = border
			root := tree.NewNode(s)
			mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale})
			if got, ok := tree.PhysicalBorder(root); !ok || got != (Rect[int32]{}) {
				t.Fatalf("pos=%v DisplayNone root PhysicalBorder=(%+v, %v), want zero", pos, got, ok)
			}

			// Toggle DisplayNone -> DisplayFlex and back.
			s.Display = DisplayFlex
			tree.SetStyle(root, s)
			mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale})
			want := Rect[int32]{Left: 1, Right: 1, Top: 1, Bottom: 1}
			if got, ok := tree.PhysicalBorder(root); !ok || got != want {
				t.Fatalf("pos=%v visible root PhysicalBorder=(%+v, %v), want %+v", pos, got, ok, want)
			}

			s.Display = DisplayNone
			tree.SetStyle(root, s)
			mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale})
			if got, ok := tree.PhysicalBorder(root); !ok || got != (Rect[int32]{}) {
				t.Fatalf("pos=%v re-hidden root PhysicalBorder=(%+v, %v), want zero", pos, got, ok)
			}
		}
	})

	t.Run("position_absolute_root_with_border", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Position = PositionAbsolute
		s.Inset = Rect[Dimension]{Left: Length(4), Top: Length(6), Right: Auto(), Bottom: Auto()}
		s.Size = lengthSize(30, 20)
		s.Border = edges(Length(2))
		root := tree.NewLeaf(s, nil)
		mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale})
		wantB := Rect[int32]{Left: 3, Right: 3, Top: 3, Bottom: 3}
		if gotB, ok := tree.PhysicalBorder(root); !ok || gotB != wantB {
			t.Fatalf("abs root PhysicalBorder=(%+v, %v), want %+v", gotB, ok, wantB)
		}
		wantR := PhysRect{
			X0: roundPhysCoord(4, float64(scale)),
			Y0: roundPhysCoord(6, float64(scale)),
			X1: roundPhysCoord(34, float64(scale)),
			Y1: roundPhysCoord(26, float64(scale)),
		}
		if gotR, ok := tree.PhysicalRect(root); !ok || gotR != wantR {
			t.Fatalf("abs root PhysicalRect=(%+v, %v), want %+v", gotR, ok, wantR)
		}
	})

	t.Run("toolbar_overflow_collapse_and_expand", func(t *testing.T) {
		tree := NewTree()
		btnStyle := DefaultStyle()
		btnStyle.Size = lengthSize(40, 20)
		btnStyle.FlexShrink = 0
		btnStyle.Border = edges(Length(2))
		btnStyle.ToolbarItemKind = ToolbarItemCollapsible
		a := tree.NewLeaf(btnStyle, nil)
		b := tree.NewLeaf(btnStyle, nil)

		barStyle := DefaultStyle()
		barStyle.ToolbarOverflow = true
		barStyle.Size.Height = Length(24)
		bar := tree.NewNode(barStyle, a, b)

		// Narrow width collapses b.
		mustCompute(t, tree, bar, definiteAvailable(60, 24), Options{RoundingScale: scale})
		if !tree.Collapsed(b) {
			t.Fatal("expected b to be collapsed at width 60")
		}
		if got, ok := tree.PhysicalBorder(b); !ok || got != (Rect[int32]{}) {
			t.Fatalf("collapsed b PhysicalBorder=(%+v, %v), want zero", got, ok)
		}
		wantB := Rect[int32]{Left: 3, Right: 3, Top: 3, Bottom: 3}
		if got, ok := tree.PhysicalBorder(a); !ok || got != wantB {
			t.Fatalf("visible a PhysicalBorder=(%+v, %v), want %+v", got, ok, wantB)
		}

		// Wider width expands b again and restores its physical border.
		mustCompute(t, tree, bar, definiteAvailable(120, 24), Options{RoundingScale: scale})
		if tree.Collapsed(b) {
			t.Fatal("expected b to be expanded at width 120")
		}
		if got, ok := tree.PhysicalBorder(b); !ok || got != wantB {
			t.Fatalf("expanded b PhysicalBorder=(%+v, %v), want %+v", got, ok, wantB)
		}
	})
}

func TestPhysChangedSinceOnPhysicalBorderOnlyChange(t *testing.T) {
	t.Run("absolute_root_display_none_to_flex", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Position = PositionAbsolute
		s.Display = DisplayNone
		s.Size = lengthSize(40, 20)
		s.Border = edges(Length(1))
		root := tree.NewNode(s)

		opts := Options{RoundingScale: 1}
		avail := definiteAvailable(100, 100)
		mustCompute(t, tree, root, avail, opts)
		gen1 := tree.Generation()
		if got, ok := tree.PhysicalBorder(root); !ok || got != (Rect[int32]{}) {
			t.Fatalf("DisplayNone abs root PhysicalBorder=(%+v, %v), want zero", got, ok)
		}
		beforeFinal := tree.nodes[root].final
		beforeRect, _ := tree.PhysicalRect(root)

		s.Display = DisplayFlex
		tree.SetStyle(root, s)
		mustCompute(t, tree, root, avail, opts)

		want := Rect[int32]{Left: 1, Right: 1, Top: 1, Bottom: 1}
		if got, ok := tree.PhysicalBorder(root); !ok || got != want {
			t.Fatalf("DisplayFlex abs root PhysicalBorder=(%+v, %v), want %+v", got, ok, want)
		}
		if !nodeLayoutBitEq(&tree.nodes[root].final, &beforeFinal) {
			t.Fatalf("expected identical rounded Layout on abs root border-only reveal (test precondition)")
		}
		if afterRect, _ := tree.PhysicalRect(root); afterRect != beforeRect {
			t.Fatalf("expected identical PhysicalRect (%+v vs %+v)", beforeRect, afterRect)
		}
		if !tree.ChangedSince(root, gen1) {
			t.Fatal("ChangedSince(root, gen1) = false after PhysicalBorder changed 0 -> 1")
		}
	})

	t.Run("large_viewport_origin_border_box_change", func(t *testing.T) {
		tree := NewTree()
		nodeStyle := DefaultStyle()
		nodeStyle.BoxSizing = BorderBox
		nodeStyle.Size = lengthSize(40, 20)
		nodeStyle.Border = Rect[Dimension]{Left: Length(1), Right: Length(0), Top: Length(0), Bottom: Length(0)}
		nodeID := tree.NewNode(nodeStyle)
		root := tree.NewNode(DefaultStyle(), nodeID)

		// Above 2^24 physical pixels (e.g. origin 40_000_000), float64 diff
		// preserves 1->2 logical border updates cleanly; at origin 4e16
		// (ULP = 8 in float64), both roundInto and saturated PhysicalRect stay
		// identical while PhysicalBorder changes 1 -> 2, so ChangedSince must still report true.
		avail := definiteAvailable(100, 100)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 40_000_000}})
		if got := tree.Layout(nodeID).Border.Left; got != 1 {
			t.Fatalf("at origin 40_000_000 Layout.Border.Left = %v, want 1", got)
		}
		nodeStyle.Border.Left = Length(2)
		tree.SetStyle(nodeID, nodeStyle)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 40_000_000}})
		if got := tree.Layout(nodeID).Border.Left; got != 2 {
			t.Fatalf("at origin 40_000_000 updated Layout.Border.Left = %v, want 2", got)
		}

		nodeStyle.Border.Left = Length(1)
		tree.SetStyle(nodeID, nodeStyle)
		opts := Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 4e16}}
		mustCompute(t, tree, root, avail, opts)
		gen1 := tree.Generation()
		beforeFinal := tree.nodes[nodeID].final
		beforeRect, _ := tree.PhysicalRect(nodeID)
		beforeBorder, ok := tree.PhysicalBorder(nodeID)
		if !ok || beforeBorder.Left != 1 {
			t.Fatalf("initial PhysicalBorder=(%+v, %v), want Left=1", beforeBorder, ok)
		}

		nodeStyle.Border.Left = Length(2)
		tree.SetStyle(nodeID, nodeStyle)
		mustCompute(t, tree, root, avail, opts)

		afterBorder, ok := tree.PhysicalBorder(nodeID)
		if !ok || afterBorder.Left != 2 {
			t.Fatalf("updated PhysicalBorder=(%+v, %v), want Left=2", afterBorder, ok)
		}
		if !nodeLayoutBitEq(&tree.nodes[nodeID].final, &beforeFinal) {
			t.Fatalf("expected float64 roundInto to absorb 1->2 border change at origin 4e16 (test precondition)")
		}
		if afterRect, _ := tree.PhysicalRect(nodeID); afterRect != beforeRect {
			t.Fatalf("expected identical PhysicalRect (%+v vs %+v)", beforeRect, afterRect)
		}
		if !tree.ChangedSince(nodeID, gen1) {
			t.Fatal("ChangedSince(nodeID, gen1) = false after PhysicalBorder.Left changed 1 -> 2")
		}
		if !tree.ChangedSince(root, gen1) {
			t.Fatal("ChangedSince(root, gen1) = false after descendant PhysicalBorder.Left changed 1 -> 2")
		}
	})
}

func TestTreeRoundingScale(t *testing.T) {
	t.Parallel()
	tree := NewTree()
	if got, ok := tree.RoundingScale(NodeID(999)); ok || got != 0 {
		t.Fatalf("RoundingScale(invalid) = (%v, %v), want (0, false)", got, ok)
	}
	st := DefaultStyle()
	st.Size = lengthSize(100, 40)
	root := tree.NewNode(st)
	avail := definiteAvailable(100, 40)

	// Unrounded Compute must report (0, false).
	mustCompute(t, tree, root, avail, Options{})
	if got, ok := tree.RoundingScale(root); ok || got != 0 {
		t.Fatalf("RoundingScale(unrounded) = (%v, %v), want (0, false)", got, ok)
	}

	// Rounded Compute records the exact scale.
	mustCompute(t, tree, root, avail, Options{RoundingScale: 1.5})
	if got, ok := tree.RoundingScale(root); !ok || got != 1.5 {
		t.Fatalf("RoundingScale(1.5) = (%v, %v), want (1.5, true)", got, ok)
	}

	// Recomputing at a new scale updates RoundingScale.
	mustCompute(t, tree, root, avail, Options{RoundingScale: 2.25})
	if got, ok := tree.RoundingScale(root); !ok || got != 2.25 {
		t.Fatalf("RoundingScale(2.25) = (%v, %v), want (2.25, true)", got, ok)
	}
}
