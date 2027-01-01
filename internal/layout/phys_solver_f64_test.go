package layout

import (
	"math"
	"reflect"
	"testing"
)

func TestFloat64SolverPercentWrap101x5x20Percent(t *testing.T) {
	t.Parallel()
	for _, width := range []float32{1, 17, 50, 101, 253, 500} {
		for _, scale := range []float32{0, 1.0, 1.25, 1.5, 1.75, 2.0} {
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.FlexWrap = FlexWrapWrap
			rootStyle.Size = lengthSize(width, 40)

			items := make([]NodeID, 5)
			for i := range items {
				s := DefaultStyle()
				s.Size = Size[Dimension]{Width: Percent(20), Height: Length(10)}
				s.FlexShrink = 0
				items[i] = tree.NewLeaf(s, nil)
			}
			root := tree.NewNode(rootStyle, items...)
			mustCompute(t, tree, root, definiteAvailable(width, 40), Options{RoundingScale: scale})

			for i, id := range items {
				l := tree.Layout(id)
				if l.Location.Y != 0 {
					t.Fatalf("width=%v scale=%v item %d wrapped to Y=%v, want Y=0 (single line)", width, scale, i, l.Location.Y)
				}
			}
		}
	}
	// Exhaustive 1..500 px sweep at scale=0 and 1.25 verifying 5 * 20% never overflows line width.
	for w := 1; w <= 500; w++ {
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.FlexWrap = FlexWrapWrap
		rootStyle.Size = lengthSize(float32(w), 40)
		items := make([]NodeID, 5)
		for i := range items {
			s := DefaultStyle()
			s.Size = Size[Dimension]{Width: Percent(20), Height: Length(10)}
			s.FlexShrink = 0
			items[i] = tree.NewLeaf(s, nil)
		}
		root := tree.NewNode(rootStyle, items...)
		for _, scale := range []float32{0, 1.25} {
			mustCompute(t, tree, root, definiteAvailable(float32(w), 40), Options{RoundingScale: scale})
			for i, id := range items {
				if y := tree.Layout(id).Location.Y; y != 0 {
					t.Fatalf("w=%d scale=%v item %d wrapped to Y=%v, want Y=0", w, scale, i, y)
				}
			}
		}
	}
}

func TestFloat64SolverMargin1PercentOn50px(t *testing.T) {
	t.Parallel()
	tree := NewTree()
	childStyle := DefaultStyle()
	childStyle.Size = lengthSize(10, 10)
	childStyle.Margin.Left = Percent(1)
	child := tree.NewLeaf(childStyle, nil)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(50, 20)
	root := tree.NewNode(rootStyle, child)

	// Unrounded (scale=0): 50 * 1% must resolve to exact 0.5, not 0.4999999888.
	mustCompute(t, tree, root, definiteAvailable(50, 20), Options{RoundingScale: 0})
	if got := tree.nodes[child].unrounded.margin.Left; got != 0.5 {
		t.Fatalf("scale=0 unrounded margin.Left = %.17g, want 0.5", got)
	}
	if got := tree.Layout(child).Location.X; got != 0.5 {
		t.Fatalf("scale=0 Layout.Location.X = %.9g, want 0.5", got)
	}

	// Rounded (scale=1): half-up rounding of 0.5 yields 1 px, matching Chrome/Taffy.
	mustCompute(t, tree, root, definiteAvailable(50, 20), Options{RoundingScale: 1})
	if got := tree.Layout(child).Location.X; got != 1 {
		t.Fatalf("scale=1 Layout.Location.X = %v, want 1", got)
	}
	if pr, ok := tree.PhysicalRect(child); !ok || pr.X0 != 1 {
		t.Fatalf("scale=1 PhysicalRect=%+v (%v), want X0=1", pr, ok)
	}
}

func TestFloat64SolverGridAutoFill10Columns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		track    TrackSizingFunction
		wantCols int
	}{
		{"10_percent", TrackPercent(10), 10},
		{"10.19921875px", TrackLength(10.19921875), 10},
		{"10.20078125px_real_overflow", TrackLength(10.20078125), 9},
	} {
		for _, scale := range []float32{0, 1.0, 1.25, 1.5, 1.75, 2.0} {
			tree := NewTree()
			gridStyle := DefaultStyle()
			gridStyle.Display = DisplayGrid
			gridStyle.Size = lengthSize(102, 40)
			gridStyle.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateRepeat(RepeatAutoFill(), tc.track),
			)
			gridStyle.GridTemplateRows = NewGridTemplateTracks(
				GridTemplateSingle(TrackLength(10)),
				GridTemplateSingle(TrackLength(10)),
			)

			kids := make([]NodeID, 10)
			for i := range kids {
				s := DefaultStyle()
				s.Size.Height = Length(10)
				kids[i] = tree.NewLeaf(s, nil)
			}
			root := tree.NewNode(gridStyle, kids...)
			mustCompute(t, tree, root, definiteAvailable(102, 40), Options{RoundingScale: scale})

			firstRowCount := 0
			for _, id := range kids {
				if tree.Layout(id).Location.Y == 0 {
					firstRowCount++
				}
			}
			if firstRowCount != tc.wantCols {
				t.Fatalf("%s scale=%v: first row columns = %d, want %d", tc.name, scale, firstRowCount, tc.wantCols)
			}
		}
	}
}

func TestFloat64SolverFlexViolationCancel6040(t *testing.T) {
	t.Parallel()
	for _, scale := range []float32{0, 1.0, 1.25, 1.5, 1.75, 2.0} {
		tree := NewTree()
		aStyle := DefaultStyle()
		aStyle.FlexGrow = 1
		aStyle.FlexBasis = Length(0)
		aStyle.MinSize.Width = Length(60)
		aStyle.Size.Height = Length(20)
		a := tree.NewLeaf(aStyle, nil)

		bStyle := DefaultStyle()
		bStyle.FlexGrow = 1
		bStyle.FlexBasis = Length(0)
		bStyle.MaxSize.Width = Length(40)
		bStyle.Size.Height = Length(20)
		b := tree.NewLeaf(bStyle, nil)

		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(100, 20)
		root := tree.NewNode(rootStyle, a, b)

		mustCompute(t, tree, root, definiteAvailable(100, 20), Options{RoundingScale: scale})
		la, lb := tree.Layout(a), tree.Layout(b)
		if la.Size.Width != 60 || lb.Size.Width != 40 {
			t.Fatalf("scale=%v widths=(%v, %v), want (60, 40)", scale, la.Size.Width, lb.Size.Width)
		}
		if scale > 0 {
			pa, okA := tree.PhysicalRect(a)
			pb, okB := tree.PhysicalRect(b)
			wantA := int32(60 * float64(scale))
			wantTotal := int32(100 * float64(scale))
			if !okA || !okB || pa.X0 != 0 || pa.X1 != wantA || pb.X0 != wantA || pb.X1 != wantTotal {
				t.Fatalf("scale=%v phys rects a=%+v b=%+v, want split at %d / %d", scale, pa, pb, wantA, wantTotal)
			}
		}
	}
}

func TestFloat64SolverLarge20MSizesNoOverflow(t *testing.T) {
	t.Parallel()
	for _, scale := range []float32{1.75, 2.0} {
		tree := NewTree()
		aStyle := DefaultStyle()
		aStyle.Size = lengthSize(10_000_000, 100)
		aStyle.FlexShrink = 0
		a := tree.NewLeaf(aStyle, nil)

		bStyle := DefaultStyle()
		bStyle.FlexGrow = 1
		bStyle.FlexBasis = Length(0)
		bStyle.Size.Height = Length(100)
		b := tree.NewLeaf(bStyle, nil)

		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(20_000_000, 100)
		root := tree.NewNode(rootStyle, a, b)

		mustCompute(t, tree, root, definiteAvailable(20_000_000, 100), Options{RoundingScale: scale})
		if got := tree.Layout(root).Size.Width; got != 20_000_000 {
			t.Fatalf("scale=%v root width = %v, want 20000000", scale, got)
		}
		wantPhys := int32(20_000_000 * float64(scale))
		wantHalf := int32(10_000_000 * float64(scale))
		pr, okR := tree.PhysicalRect(root)
		pa, okA := tree.PhysicalRect(a)
		pb, okB := tree.PhysicalRect(b)
		if !okR || !okA || !okB || pr.X1 != wantPhys || pa.X1 != wantHalf || pb.X0 != wantHalf || pb.X1 != wantPhys {
			t.Fatalf("scale=%v phys root=%+v a=%+v b=%+v, want X1=%d split=%d", scale, pr, pa, pb, wantPhys, wantHalf)
		}
	}
}

func TestFloat64SolverExtremeAspectRatioNoInfNaN(t *testing.T) {
	t.Parallel()
	checkNodeFinite := func(t *testing.T, label string, tree *Tree, id NodeID) {
		t.Helper()
		l := tree.Layout(id)
		u := tree.nodes[id].unrounded.size
		if !isFinite(l.Size.Width) || !isFinite(l.Size.Height) || l.Size.Width < 0 || l.Size.Height < 0 ||
			!isFinite64(u.Width) || !isFinite64(u.Height) || u.Width < 0 || u.Height < 0 {
			t.Fatalf("%s invalid size layout=%+v unrounded=%+v", label, l.Size, u)
		}
	}

	for _, scale := range []float32{0, 1e-7, 0.25, 0.5, 1.5, 2.0} {
		for _, tc := range []struct {
			name string
			edit func(*Style)
		}{
			{"1e20_div_1e-25", func(s *Style) { s.Size.Width = Length(1e20); s.AspectRatio = 1e-25 }},
			{"1e20_mul_1e25", func(s *Style) { s.Size.Height = Length(1e20); s.AspectRatio = 1e25 }},
			{"1e20_ratio_2e-19", func(s *Style) { s.Size.Width = Length(1e20); s.AspectRatio = 2e-19 }},
			{"2e38_ratio_0.5", func(s *Style) { s.Size.Width = Length(2e38); s.AspectRatio = 0.5 }},
			{"1e20_ratio_5e18", func(s *Style) { s.Size.Height = Length(1e20); s.AspectRatio = 5e18 }},
		} {
			for _, display := range []Display{DisplayFlex, DisplayGrid} {
				tree := NewTree()
				s := DefaultStyle()
				tc.edit(&s)
				leaf := tree.NewLeaf(s, MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
					if !isFinite(known.Width) && !math.IsNaN(float64(known.Width)) {
						t.Fatalf("%s scale=%v display=%v non-finite Measure known.Width=%v", tc.name, scale, display, known.Width)
					}
					if !isFinite(known.Height) && !math.IsNaN(float64(known.Height)) {
						t.Fatalf("%s scale=%v display=%v non-finite Measure known.Height=%v", tc.name, scale, display, known.Height)
					}
					if avail.Width.Kind == AvailableDefinite && !isFinite(avail.Width.Value) {
						t.Fatalf("%s scale=%v display=%v non-finite Measure avail.Width=%v", tc.name, scale, display, avail.Width.Value)
					}
					if avail.Height.Kind == AvailableDefinite && !isFinite(avail.Height.Value) {
						t.Fatalf("%s scale=%v display=%v non-finite Measure avail.Height=%v", tc.name, scale, display, avail.Height.Value)
					}
					return Size[float32]{Width: 10, Height: 10}
				}))
				rootStyle := DefaultStyle()
				rootStyle.Display = display
				root := tree.NewNode(rootStyle, leaf)
				mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: scale})
				checkNodeFinite(t, tc.name+"/leaf", tree, leaf)
				checkNodeFinite(t, tc.name+"/root", tree, root)
			}
		}

		// Flex Row, Flex Column, and FlexWrapWrap + AlignSelfStretch direct aspect-ratio transfer.
		for _, fc := range []struct {
			name string
			dir  FlexDirection
			wrap FlexWrap
			edit func(*Style)
		}{
			{"row_height_ratio", FlexDirectionRow, FlexNoWrap, func(s *Style) {
				s.Size.Height = Length(1e20)
				s.AspectRatio = 5e18
			}},
			{"col_width_ratio", FlexDirectionColumn, FlexNoWrap, func(s *Style) {
				s.Size.Width = Length(1e20)
				s.AspectRatio = 2e-19
			}},
			{"wrap_stretch_ratio", FlexDirectionRow, FlexWrapWrap, func(s *Style) {
				s.AlignSelf = AlignSelfStretch
				s.AspectRatio = 5e18
			}},
		} {
			tree := NewTree()
			cs := DefaultStyle()
			fc.edit(&cs)
			child := tree.NewLeaf(cs, nil)
			rs := DefaultStyle()
			rs.FlexDirection = fc.dir
			rs.FlexWrap = fc.wrap
			if fc.wrap == FlexWrapWrap {
				rs.Size = lengthSize(1e20, 1e20)
			}
			root := tree.NewNode(rs, child)
			mustCompute(t, tree, root, definiteAvailable(1e20, 1e20), Options{RoundingScale: scale})
			checkNodeFinite(t, fc.name, tree, child)
		}
	}
}

func TestFloat64LeafMemoHighPrecisionKnownIsolation(t *testing.T) {
	t.Parallel()
	// Choose two distinct float64 widths that project to the exact same float32.
	w1 := 100.0 + 1e-7
	w2 := 100.0 + 2e-7
	if float32(w1) != float32(w2) || math.Float64bits(w1) == math.Float64bits(w2) {
		t.Fatalf("test precondition failed: w1=%v w2=%v f32=(%v,%v)", w1, w2, float32(w1), float32(w2))
	}

	for _, scale := range []float32{0, 1.25, 1.5, 1.75} {
		for _, sizing := range []LeafSizing{LeafSizingGeneral, LeafSizingConstant, LeafSizingHeightForWidth} {
			tree := NewTree()
			tree.activeRoundingScale = scale
			calls := 0
			leaf := &canonicalRecordLeaf{
				sizing: sizing,
				fn: func(Size[float32], Size[AvailableSpace]) Size[float32] {
					calls++
					return Size[float32]{Width: 40, Height: 25}
				},
			}
			id := tree.NewLeaf(DefaultStyle(), leaf)
			avail := Size[availableSpace64]{Width: maxContent64(), Height: maxContent64()}

			got1 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: some(w1), Height: none}, avail)
			got2 := tree.measureLeaf(id, &tree.nodes[id], Size[optF64]{Width: some(w2), Height: none}, avail)
			tree.activeRoundingScale = 0
			wantH := float64(25)
			if scale > 0 {
				wantH *= float64(scale)
			}
			if !f64BitEq(got1.Width, w1) || !f64BitEq(got2.Width, w2) {
				t.Fatalf("scale=%v sizing=%v high-precision known polluted: got1=%.17g (want %.17g), got2=%.17g (want %.17g)",
					scale, sizing, got1.Width, w1, got2.Width, w2)
			}
			if got1.Height != wantH || got2.Height != wantH {
				t.Fatalf("scale=%v sizing=%v heights=(%v, %v), want %v", scale, sizing, got1.Height, got2.Height, wantH)
			}
			if !layoutCheckEnabled && calls != 1 {
				t.Fatalf("scale=%v sizing=%v expected 1 Measure call on cache hit, got %d", scale, sizing, calls)
			}
		}
	}
}

func TestFloat64SolverBorderQ5ANoRoundTripTruncation(t *testing.T) {
	t.Parallel()
	// Test fractional scales where float32(phys/scale) truncates back below phys
	// when re-multiplied by scale, verifying the float64 solver uses exact phys.
	for _, scale := range []float32{1.25, 1.3, 1.5, 1.75, 2.25} {
		// Pick a logical border width w such that Q5=A yields phys >= 2 and
		// float32(phys/scale)*scale < phys whenever representable, plus standard 1px.
		s64 := float64(scale)
		var borderW float32
		var wantPhys int32
		for cand := int32(2); cand <= 64; cand++ {
			w := float32(float64(cand) / s64)
			snapped, phys := QuantizeBorderWidth(w, scale)
			if phys != cand {
				w = math.Nextafter32(w, posInf32)
				snapped, phys = QuantizeBorderWidth(w, scale)
			}
			if phys == cand && math.Floor(float64(snapped)*s64) < float64(cand) {
				borderW = w
				wantPhys = cand
				break
			}
		}
		if wantPhys == 0 {
			borderW = 1.0
			_, wantPhys = QuantizeBorderWidth(borderW, scale)
		}

		tree := NewTree()
		innerStyle := DefaultStyle()
		innerStyle.FlexGrow = 1
		innerStyle.FlexBasis = Length(0)
		inner := tree.NewLeaf(innerStyle, nil)

		boxStyle := DefaultStyle()
		boxStyle.Size = lengthSize(100, 40)
		boxStyle.Border = edges(Length(borderW))
		box := tree.NewNode(boxStyle, inner)

		mustCompute(t, tree, box, definiteAvailable(100, 40), Options{RoundingScale: scale})

		gotPhys, ok := tree.PhysicalBorder(box)
		if !ok || gotPhys.Left != wantPhys || gotPhys.Right != wantPhys {
			t.Fatalf("scale=%v borderW=%v: PhysicalBorder=%+v, want %d", scale, borderW, gotPhys, wantPhys)
		}
		// Solver unrounded.border must be exact integer physical pixels, never
		// divided back through float32.
		ub := tree.nodes[box].unrounded.border
		if ub.Left != float64(wantPhys) || ub.Right != float64(wantPhys) {
			t.Fatalf("scale=%v unrounded.border=%+v, want exact %d", scale, ub, wantPhys)
		}
		// Inner child spans exact physical content width = 100*scale - 2*wantPhys.
		wantInnerPhys := 100*s64 - 2*float64(wantPhys)
		if gotInnerW := tree.nodes[inner].unrounded.size.Width; math.Abs(gotInnerW-wantInnerPhys) > 1e-12 {
			t.Fatalf("scale=%v inner unrounded width = %.17g, want %.17g", scale, gotInnerW, wantInnerPhys)
		}
		prBox, _ := tree.PhysicalRect(box)
		prInner, _ := tree.PhysicalRect(inner)
		if prInner.X0-prBox.X0 != wantPhys || prBox.X1-prInner.X1 != wantPhys {
			t.Fatalf("scale=%v physical border inset mismatch: box=%+v inner=%+v wantBorder=%d", scale, prBox, prInner, wantPhys)
		}
	}
}

func TestFloat64PercentResolutionBranches(t *testing.T) {
	t.Parallel()
	// Exercise Dimension.maybeResolve, MinTrackSizingFunction.definiteValue,
	// MaxTrackSizingFunction.definiteValue, and fitContentLimit under 0..100 percentages.
	negZero := float32(math.Copysign(0, -1))
	if got := Percent(negZero).maybeResolve(some(100), 1); !math.Signbit(float64(got)) || got != 0 {
		t.Fatalf("Percent(-0).maybeResolve(100) = %v, want -0", got)
	}
	if got := Percent(1).maybeResolve(some(50), 1); got != some(0.5) {
		t.Fatalf("Percent(1).maybeResolve(50) = %.17g, want 0.5", got)
	}
	if got := Percent(0.25).maybeResolve(some(1000), 1); got != some(2.5) {
		t.Fatalf("Percent(0.25).maybeResolve(1000) = %.17g, want 2.5", got)
	}
	if got := Percent(0.0123).maybeResolve(some(100000), 1); got != some((100000*float64(float32(0.0123)))/100) {
		t.Fatalf("Percent(0.0123).maybeResolve(100000) = %.17g, want %.17g", got, (100000*float64(float32(0.0123)))/100)
	}
	if got := MinTrackPercentFunc(25).definiteValue(some(200), 1); got != some(50) {
		t.Fatalf("MinTrackPercentFunc(25).definiteValue(200) = %v, want 50", got)
	}
	if got := MaxTrackPercentFunc(40).definiteValue(some(200), 1); got != some(80) {
		t.Fatalf("MaxTrackPercentFunc(40).definiteValue(200) = %v, want 80", got)
	}
	if got := MaxTrackFitContentPercentFunc(15).fitContentLimit(some(200), 1); got != some(30) {
		t.Fatalf("MaxTrackFitContentPercentFunc(15).fitContentLimit(200) = %v, want 30", got)
	}
	if got := Percent(100).maybeResolve(some(10.0/3.0), 1.5); got != some(10.0/3.0) {
		t.Fatalf("Percent(100).maybeResolve(10/3) = %.17g, want %.17g", got, 10.0/3.0)
	}
	if got := Percent(-25).maybeResolve(some(80), 1.5); got != some(-20) {
		t.Fatalf("Percent(-25).maybeResolve(80, 1.5) = %v, want -20", got)
	}
	if got := Percent(50).maybeResolve(some(100), 1.5); got != some(50) {
		t.Fatalf("Percent(50).maybeResolve(100, 1.5) must not re-multiply effScale: got %v, want 50", got)
	}
	if got := MinTrackPercentFunc(100).definiteValue(some(10.0/3.0), 1.5); got != some(10.0/3.0) {
		t.Fatalf("MinTrackPercentFunc(100) = %.17g, want %.17g", got, 10.0/3.0)
	}
	if got := MaxTrackPercentFunc(100).definiteValue(some(10.0/3.0), 1.5); got != some(10.0/3.0) {
		t.Fatalf("MaxTrackPercentFunc(100) = %.17g, want %.17g", got, 10.0/3.0)
	}
	if got := MaxTrackFitContentPercentFunc(100).fitContentLimit(some(10.0/3.0), 1.5); got != some(10.0/3.0) {
		t.Fatalf("MaxTrackFitContentPercentFunc(100) = %.17g, want %.17g", got, 10.0/3.0)
	}
	if got := MinTrackPercentFunc(25).definiteValue(none, 1); !got.isNone() {
		t.Fatalf("MinTrackPercentFunc(25)(none) = %v, want none", got)
	}
	if got := MaxTrackPercentFunc(40).definiteValue(none, 1); !got.isNone() {
		t.Fatalf("MaxTrackPercentFunc(40)(none) = %v, want none", got)
	}
	if got := MaxTrackFitContentPercentFunc(15).fitContentLimit(none, 1); !got.isNone() {
		t.Fatalf("MaxTrackFitContentPercentFunc(15)(none) = %v, want none", got)
	}
	if got := Percent(20).maybeResolve(none, 1); !got.isNone() {
		t.Fatalf("Percent(20).maybeResolve(none) = %v, want none", got)
	}
	if got := optF64(50).maybeClamp(some(60), some(80)); got != some(60) {
		t.Fatalf("maybeClamp lower = %v, want 60", got)
	}
	if got := definite64(100).maybeClamp(some(20), some(80)); got != definite64(80) {
		t.Fatalf("availableSpace64.maybeClamp upper = %+v, want 80", got)
	}
	if got := maybeClampF(nan64, some(10), some(20)); got != 20 {
		t.Fatalf("maybeClampF(NaN, 10, 20) = %v, want 20", got)
	}
	if got := maybeClampF(nan64, some(10), none); got != 10 {
		t.Fatalf("maybeClampF(NaN, 10, none) = %v, want 10", got)
	}
}

func TestFloat64SolverZeroAllocsSteadyState(t *testing.T) {
	tree := NewTree()
	s := DefaultStyle()
	s.FlexGrow = 1
	s.Border = edges(Length(1))
	s.Padding = edges(Percent(5))
	a := tree.NewLeaf(s, fixedMeasure(20, 10))
	b := tree.NewLeaf(s, fixedMeasure(30, 10))
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(200, 50)
	root := tree.NewNode(rootStyle, a, b)

	// Scale = 0 must not allocate physical tables and steady-state Compute = 0 allocs.
	mustCompute(t, tree, root, definiteAvailable(200, 50), Options{RoundingScale: 0})
	if cap(tree.physRects) != 0 || cap(tree.physBorders) != 0 || cap(tree.physEnds) != 0 {
		t.Fatalf("scale=0 allocated phys slices: rects=%d borders=%d ends=%d", cap(tree.physRects), cap(tree.physBorders), cap(tree.physEnds))
	}
	if allocs := testing.AllocsPerRun(50, func() {
		if err := tree.Compute(root, definiteAvailable(200, 50), Options{RoundingScale: 0}); err != nil {
			t.Fatal(err)
		}
	}); allocs != 0 {
		t.Fatalf("scale=0 steady Compute allocated %v/op, want 0", allocs)
	}

	// Scale = 1.5 steady-state Compute = 0 allocs.
	mustCompute(t, tree, root, definiteAvailable(200, 50), Options{RoundingScale: 1.5})
	if allocs := testing.AllocsPerRun(50, func() {
		if err := tree.Compute(root, definiteAvailable(200, 50), Options{RoundingScale: 1.5}); err != nil {
			t.Fatal(err)
		}
	}); allocs != 0 {
		t.Fatalf("scale=1.5 steady Compute allocated %v/op, want 0", allocs)
	}

	// Grid alternating widths (miss cache & run first-pass track sizing) = 0 allocs.
	for _, scale := range []float32{0, 1.5} {
		gt := NewTree()
		gs := DefaultStyle()
		gs.Display = DisplayGrid
		gs.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackLength(120)),
			GridTemplateSingle(TrackFlex(1)),
		)
		gs.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))
		var gChildren []NodeID
		for i := range 20 {
			lbl := gt.NewLeaf(DefaultStyle(), fixedMeasure(40, 20))
			fld := gt.NewLeaf(DefaultStyle(), fixedMeasure(80, 20))
			_ = i
			gChildren = append(gChildren, lbl, fld)
		}
		gRoot := gt.NewNode(gs, gChildren...)
		for i := range 4 {
			mustCompute(t, gt, gRoot, definiteAvailable(600+float32(i&1)*20, 400), Options{RoundingScale: scale})
		}
		step := 0
		if allocs := testing.AllocsPerRun(40, func() {
			step++
			if err := gt.Compute(gRoot, definiteAvailable(600+float32(step&1)*20, 400), Options{RoundingScale: scale}); err != nil {
				t.Fatal(err)
			}
		}); allocs != 0 {
			t.Fatalf("grid scale=%v steady alternating Compute allocated %v/op, want 0", scale, allocs)
		}
	}
}

func TestFloat64SolverLogicalEdgeDiffLargeOriginsAndScrollbar(t *testing.T) {
	t.Parallel()
	for _, origin := range []float32{8_500_007, -8_500_007} {
		tree := NewTree()
		s := DefaultStyle()
		s.BoxSizing = BorderBox
		s.Border.Left = Length(0.25) // Q5=A yields 1 phys px at both 1.5x and 3.0x
		s.Size = lengthSize(0, 10)
		root := tree.NewLeaf(s, nil)
		mustCompute(t, tree, root, definiteAvailable(100, 100), Options{
			RoundingScale:  1.75,
			RoundingOrigin: Point[float32]{X: origin},
		})
		l := tree.Layout(root)
		want := float32(1.0 / 1.75)
		if l.Size.Width != want || l.Border.Left != want {
			t.Fatalf("origin=%v scale=1.75: Size.Width=%v Border.Left=%v, want %v", origin, l.Size.Width, l.Border.Left, want)
		}
	}
	for _, tc := range []struct {
		scale  float32
		origin float32
	}{
		{1.5, 10_000_000}, // cumX=15_000_000 -> end=15_000_001
		{3.0, 4_194_304},  // cumX=12_582_912 -> end=12_582_913
	} {
		tree := NewTree()
		s := DefaultStyle()
		s.BoxSizing = BorderBox
		s.Border.Left = Length(0.25) // Q5=A yields 1 phys px at both 1.5x and 3.0x
		s.Size = lengthSize(0, 10)
		root := tree.NewLeaf(s, nil)
		mustCompute(t, tree, root, definiteAvailable(100, 100), Options{
			RoundingScale:  tc.scale,
			RoundingOrigin: Point[float32]{X: tc.origin},
		})
		want := float32(1.0 / float64(tc.scale))
		if got := tree.Layout(root).Border.Left; got != want {
			t.Fatalf("scale=%v origin=%v Border.Left=%v, want %v", tc.scale, tc.origin, got, want)
		}
	}

	// Large ScrollbarWidth must not overflow +Inf or lose precision past 2^23.
	tInf := NewTree()
	sInf := DefaultStyle()
	sInf.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	sInf.ScrollbarWidth = 2e38
	sInf.Size = lengthSize(100, 100)
	rInf := tInf.NewLeaf(sInf, nil)
	mustCompute(t, tInf, rInf, definiteAvailable(200, 200), Options{RoundingScale: 2})
	if sb := tInf.Layout(rInf).Scrollbar; !isFinite(sb.Width) || !isFinite(sb.Height) {
		t.Fatalf("overflowed Scrollbar=%+v", sb)
	}

	tPrec := NewTree()
	sPrec := DefaultStyle()
	sPrec.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	sPrec.ScrollbarWidth = 2e7
	sPrec.Size = lengthSize(100, 100)
	rPrec := tPrec.NewLeaf(sPrec, nil)
	mustCompute(t, tPrec, rPrec, definiteAvailable(200, 200), Options{RoundingScale: 1.5})
	if sb := tPrec.Layout(rPrec).Scrollbar; sb.Width != 2e7 || sb.Height != 2e7 {
		t.Fatalf("scale=1.5 ScrollbarWidth=2e7 got %+v, want 2e7", sb)
	}

	// Sub-1 scale where <2^23 physical span collapses when divided into float32
	// must trigger logicalEdgeDiff's diff==0 fallback, and extremely small scales
	// must never return +Inf or NaN.
	if got := logicalEdgeDiff(1000, 1001, 5e-5, float32(5e-5)); got != float32(1.0/5e-5) {
		t.Fatalf("logicalEdgeDiff(1000, 1001, 5e-5) = %v, want %v", got, float32(1.0/5e-5))
	}
	if got := logicalEdgeDiff(1000, 1001, 1e-38, float32(1e-38)); !isFinite(got) {
		t.Fatalf("logicalEdgeDiff(1000, 1001, 1e-38) overflowed to %v", got)
	}
	if got := logicalEdgeDiff(681, 681, 2e-36, float32(2e-36)); got != 0 {
		t.Fatalf("logicalEdgeDiff(681, 681, 2e-36) = %v, want 0", got)
	}

	// Counterexample 1: sub-1 scale=2e-36 with large RoundingOrigin + Inset must keep
	// position finite and zero width strictly 0 (no NaN or +/-Inf).
	tCE1 := NewTree()
	sCE1 := DefaultStyle()
	sCE1.Position = PositionAbsolute
	sCE1.Inset.Left = Length(math.MaxFloat32)
	sCE1.Size = lengthSize(0, 10)
	rCE1 := tCE1.NewLeaf(sCE1, nil)
	mustCompute(t, tCE1, rCE1, definiteAvailable(100, 100), Options{
		RoundingScale:  2e-36,
		RoundingOrigin: Point[float32]{X: math.MaxFloat32},
	})
	lCE1 := tCE1.Layout(rCE1)
	if !isFinite(lCE1.Location.X) || lCE1.Size.Width != 0 {
		t.Fatalf("counterexample 1 failed: Location.X=%v Size.Width=%v", lCE1.Location.X, lCE1.Size.Width)
	}

	// Counterexample 2: scale=1e-38 with MaxFloat32 and 1e38 FlexShrink=0 siblings
	// plus ScrollbarWidth must keep the second child finite (1e38, not +Inf).
	tCE2 := NewTree()
	c1Style := DefaultStyle()
	c1Style.Size = lengthSize(math.MaxFloat32, 10)
	c1Style.FlexShrink = 0
	c1 := tCE2.NewLeaf(c1Style, nil)
	c2Style := DefaultStyle()
	c2Style.Size = lengthSize(1e38, 10)
	c2Style.FlexShrink = 0
	c2 := tCE2.NewLeaf(c2Style, nil)
	rCE2Style := DefaultStyle()
	rCE2Style.Size = lengthSize(math.MaxFloat32, 20)
	rCE2Style.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	rCE2Style.ScrollbarWidth = 10
	rCE2 := tCE2.NewNode(rCE2Style, c1, c2)
	mustCompute(t, tCE2, rCE2, definiteAvailable(math.MaxFloat32, 20), Options{RoundingScale: 1e-38})
	lC2 := tCE2.Layout(c2)
	if !isFinite(lC2.Size.Width) || math.Abs(float64(lC2.Size.Width)-1e38) > 1e32 {
		t.Fatalf("counterexample 2 child2 width = %v, want finite ~1e38", lC2.Size.Width)
	}
	if sb := tCE2.Layout(rCE2).Scrollbar; !isFinite(sb.Width) || !isFinite(sb.Height) {
		t.Fatalf("counterexample 2 Scrollbar non-finite: %+v", sb)
	}
}

func TestFloat64SolverExactPercentFitAndToleranceBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Percent(100) + Length(0) in 3-column wrapped container (width=10): single line.
	for _, scale := range []float32{0, 1, 1.5} {
		tree := NewTree()
		rs := DefaultStyle()
		rs.FlexWrap = FlexWrapWrap
		rs.Size = lengthSize(10, 40)
		var outerItems []NodeID
		for range 3 {
			col := DefaultStyle()
			col.FlexGrow = 1
			col.FlexBasis = Length(0)
			inner1 := DefaultStyle()
			inner1.Size = Size[Dimension]{Width: Percent(100), Height: Length(10)}
			inner1.FlexShrink = 0
			inner2 := DefaultStyle()
			inner2.Size = Size[Dimension]{Width: Length(0), Height: Length(10)}
			inner2.FlexShrink = 0
			row := DefaultStyle()
			row.FlexWrap = FlexWrapWrap
			outerItems = append(outerItems, tree.NewNode(col,
				tree.NewNode(row, tree.NewLeaf(inner1, nil), tree.NewLeaf(inner2, nil)),
			))
		}
		root := tree.NewNode(rs, outerItems...)
		mustCompute(t, tree, root, definiteAvailable(10, 40), Options{RoundingScale: scale})
		for _, colID := range outerItems {
			rowID := tree.nodes[colID].children[0]
			for _, leafID := range tree.nodes[rowID].children {
				if y := tree.Layout(leafID).Location.Y; y != 0 {
					t.Fatalf("scale=%v Percent(100)+Length(0) wrapped to Y=%v", scale, y)
				}
			}
		}
	}

	// 2. Flex exact fit vs +1 ULP on last item: 81px 10*10% and 7px 25*4%.
	for _, tc := range []struct {
		name  string
		width float32
		count int
		pct   float32
	}{
		{"81_10x10pct", 81, 10, 10},
		{"7_25x4pct", 7, 25, 4},
	} {
		for _, scale := range []float32{0, 1, 1.5} {
			runFlex := func(bumpLastULP bool) float32 {
				tree := NewTree()
				rs := DefaultStyle()
				rs.FlexWrap = FlexWrapWrap
				rs.Size = lengthSize(tc.width, 40)
				items := make([]NodeID, tc.count)
				for i := range items {
					s := DefaultStyle()
					wPct := tc.pct
					if bumpLastULP && i == tc.count-1 {
						wPct = math.Nextafter32(wPct, posInf32)
					}
					s.Size = Size[Dimension]{Width: Percent(wPct), Height: Length(10)}
					s.FlexShrink = 0
					items[i] = tree.NewLeaf(s, nil)
				}
				root := tree.NewNode(rs, items...)
				mustCompute(t, tree, root, definiteAvailable(tc.width, 40), Options{RoundingScale: scale})
				return tree.Layout(items[tc.count-1]).Location.Y
			}
			if y := runFlex(false); y != 0 {
				t.Fatalf("%s scale=%v exact fit wrapped to Y=%v", tc.name, scale, y)
			}
			if y := runFlex(true); y == 0 {
				t.Fatalf("%s scale=%v +1 ULP overflow failed to wrap", tc.name, scale)
			}
		}
	}

	// 3. Grid 13012 (99.984375% + auto-fill(0.0078125%)) exact 3 cols; +1 ULP -> 2 cols.
	for _, scale := range []float32{0, 1, 1.5, 1.75} {
		runGrid13012 := func(bumpULP bool) int {
			tree := NewTree()
			repPct := float32(0.0078125)
			if bumpULP {
				repPct = math.Nextafter32(repPct, posInf32)
			}
			gs := DefaultStyle()
			gs.Display = DisplayGrid
			gs.Size = lengthSize(13012, 40)
			gs.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackPercent(99.984375)),
				GridTemplateRepeat(RepeatAutoFill(), TrackPercent(repPct)),
			)
			gs.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(10)), GridTemplateSingle(TrackLength(10)))
			kids := make([]NodeID, 3)
			for i := range kids {
				s := DefaultStyle()
				s.Size.Height = Length(10)
				kids[i] = tree.NewLeaf(s, nil)
			}
			root := tree.NewNode(gs, kids...)
			mustCompute(t, tree, root, definiteAvailable(13012, 40), Options{RoundingScale: scale})
			cols := 0
			for _, id := range kids {
				if tree.Layout(id).Location.Y == 0 {
					cols++
				}
			}
			return cols
		}
		if got := runGrid13012(false); got != 3 {
			t.Fatalf("grid 13012 scale=%v got %d cols, want 3", scale, got)
		}
		if got := runGrid13012(true); got != 2 {
			t.Fatalf("grid 13012 +1 ULP scale=%v got %d cols, want 2", scale, got)
		}
	}

	// 4. Grid 90010 (90 * 1% + auto-fill(1px)) exact 9001 auto-fill repetitions; +1 ULP -> 9000.
	runGrid90010 := func(bumpULP bool) uint16 {
		gs := DefaultStyle()
		gs.Display = DisplayGrid
		tracks := make([]GridTemplateComponent, 0, 91)
		for range 90 {
			tracks = append(tracks, GridTemplateSingle(TrackPercent(1)))
		}
		repLen := float32(1)
		if bumpULP {
			repLen = math.Nextafter32(repLen, posInf32)
		}
		tracks = append(tracks, GridTemplateRepeat(RepeatAutoFill(), TrackLength(repLen)))
		gs.GridTemplateColumns = NewGridTemplateTracks(tracks...)
		reps, _ := computeExplicitGridSizeInAxis(&gs, some(90010), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1)
		return reps
	}
	if got := runGrid90010(false); got != 9001 {
		t.Fatalf("grid 90010 exact reps = %d, want 9001", got)
	}
	if got := runGrid90010(true); got != 9000 {
		t.Fatalf("grid 90010 +1 ULP reps = %d, want 9000", got)
	}

	// 5. Exercise autoRepeatMinDoOverflow under refineAutoRepeatCount.
	minStyle := DefaultStyle()
	minStyle.Display = DisplayGrid
	minStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackPercent(60)),
		GridTemplateRepeat(RepeatAutoFill(), TrackPercent(20)),
	)
	if minReps, _ := computeExplicitGridSizeInAxis(&minStyle, some(150), autoRepeatMinDoOverflow, absoluteAxisHorizontal, 1); minReps != 2 {
		t.Fatalf("autoRepeatMinDoOverflow exact reps = %d, want 2", minReps)
	}

	// 6. R1-F3: overflow tolerance must stay capped at <= 0.25 * perRepTotal so large
	// widths with 100% + auto-fill(tiny) never trigger spurious extra repetitions.
	for _, tc := range []struct {
		name   string
		repLen float32
	}{
		{"1e15_100pct_plus_1px", 1},
		{"1e15_100pct_plus_1e-5px", 1e-5},
	} {
		s := DefaultStyle()
		s.Display = DisplayGrid
		s.Size = lengthSize(1e15, 20)
		s.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackPercent(100)),
			GridTemplateRepeat(RepeatAutoFill(), TrackLength(tc.repLen)),
		)
		reps, totalCols := computeExplicitGridSizeInAxis(&s, some(1e15), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1)
		if reps != 1 || totalCols != 2 {
			t.Fatalf("%s: reps=%d totalCols=%d, want reps=1 totalCols=2", tc.name, reps, totalCols)
		}
	}

	// 7. R1-F5: Neumaier compensated sum keeps -1e8 + 0.01 + 1e8 <= 0.01 without false wrap.
	nTree := NewTree()
	nRootStyle := DefaultStyle()
	nRootStyle.FlexWrap = FlexWrapWrap
	nRootStyle.Size = lengthSize(0.01, 30)

	i1Style := DefaultStyle()
	i1Style.Size = lengthSize(0, 10)
	i1Style.Margin.Left = Length(-1e8)
	i1Style.FlexShrink = 0

	i2Style := DefaultStyle()
	i2Style.Size = lengthSize(0.01, 10)
	i2Style.FlexShrink = 0

	i3Style := DefaultStyle()
	i3Style.Size = lengthSize(0, 10)
	i3Style.Margin.Right = Length(1e8)
	i3Style.FlexShrink = 0

	n1 := nTree.NewLeaf(i1Style, nil)
	n2 := nTree.NewLeaf(i2Style, nil)
	n3 := nTree.NewLeaf(i3Style, nil)
	nRoot := nTree.NewNode(nRootStyle, n1, n2, n3)
	mustCompute(t, nTree, nRoot, definiteAvailable(0.01, 30), Options{})
	if y := nTree.Layout(n3).Location.Y; y != 0 {
		t.Fatalf("Neumaier cancellation case wrapped item 3 to Y=%v, want Y=0", y)
	}

	// 8. R2-P1: Zero-tolerance exact (Length, Percent) comparison rejects 971.75px real overflow.
	r2Style := DefaultStyle()
	r2Style.Display = DisplayGrid
	r2Style.Size = lengthSize(1e15, 20)
	r2Style.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackLength(999999919882240)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(9585.75)),
	)
	r2Inner := float64(float32(1e15))
	r2Reps, r2TotalCols := computeExplicitGridSizeInAxis(&r2Style, some(r2Inner), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1)
	if r2Reps != 7000 || r2TotalCols != 7001 {
		t.Fatalf("R2-P1 giant+auto-fill: reps=%d totalCols=%d, want reps=7000 totalCols=7001", r2Reps, r2TotalCols)
	}
	if used := float64(float32(999999919882240)) + float64(r2Reps)*float64(float32(9585.75)); used > r2Inner {
		t.Fatalf("R2-P1 giant+auto-fill used=%v exceeds inner=%v", used, r2Inner)
	}

	// Also exercise mixed (Length + Percent) + MinTrackLength / MinTrackPercent + DimPercent gap + large-float fallback.
	mixMinStyle := DefaultStyle()
	mixMinStyle.Display = DisplayGrid
	mixMinStyle.Gap.Width = Percent(5)
	mixMinStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(20), MaxTrackFlexFunc(1))),
		GridTemplateRepeat(RepeatAutoFill(), TrackMinMax(MinTrackPercentFunc(20), MaxTrackAutoFunc())),
	)
	if mixReps, mixCols := computeExplicitGridSizeInAxis(&mixMinStyle, some(200), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1); mixReps != 3 || mixCols != 4 {
		t.Fatalf("mixed L+P min-track + percent-gap: reps=%d cols=%d, want reps=3 cols=4", mixReps, mixCols)
	}
	mixMaxStyle := DefaultStyle()
	mixMaxStyle.Display = DisplayGrid
	mixMaxStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackMinMax(MinTrackAutoFunc(), MaxTrackLengthFunc(20))),
		GridTemplateRepeat(RepeatAutoFill(), TrackMinMax(MinTrackAutoFunc(), MaxTrackPercentFunc(25))),
	)
	if maxReps, maxCols := computeExplicitGridSizeInAxis(&mixMaxStyle, some(200), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1); maxReps != 3 || maxCols != 4 {
		t.Fatalf("mixed L+P max-track: reps=%d cols=%d, want reps=3 cols=4", maxReps, maxCols)
	}
	bigMixStyle := DefaultStyle()
	bigMixStyle.Display = DisplayGrid
	bigMixStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackPercent(50)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(100)),
	)
	// Trigger mixed large-magnitude compare path without overflow; exact rational product shows 50 overflows by ~3e290, so 49 fits.
	if bigReps, _ := computeExplicitGridSizeInAxis(&bigMixStyle, some(1e305), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1e301); bigReps != 49 {
		t.Fatalf("mixed large-float exact comparison: reps=%d, want 49", bigReps)
	}

	// 9. R2-P2: Stepwise Neumaier sum (outerSize then gap) preserves gap precision across large +-1e16 margins.
	gTree := NewTree()
	gRootStyle := DefaultStyle()
	gRootStyle.FlexWrap = FlexWrapWrap
	gRootStyle.Gap.Width = Length(1.5)
	gRootStyle.Size = lengthSize(3.25, 30)

	g1Style := DefaultStyle()
	g1Style.Size = lengthSize(0, 10)
	g1Style.Margin.Left = Length(-1e16)
	g1Style.FlexShrink = 0

	g2Style := DefaultStyle()
	g2Style.Size = lengthSize(0, 10)
	g2Style.FlexShrink = 0

	g3Style := DefaultStyle()
	g3Style.Size = lengthSize(0, 10)
	g3Style.Margin.Right = Length(1e16)
	g3Style.FlexShrink = 0

	g1 := gTree.NewLeaf(g1Style, nil)
	g2 := gTree.NewLeaf(g2Style, nil)
	g3 := gTree.NewLeaf(g3Style, nil)
	gRoot := gTree.NewNode(gRootStyle, g1, g2, g3)
	mustCompute(t, gTree, gRoot, definiteAvailable(3.25, 30), Options{})
	if y := gTree.Layout(g3).Location.Y; y != 0 {
		t.Fatalf("R2-P2 FlexWrap+Gap stepwise Neumaier wrapped item 3 to Y=%v, want Y=0", y)
	}

	// 10. R3b regressions: negative/zero/infinite innerSize, TwoProd FMA precision, large mixed non-binary ratio, overflow fail-closed.
	// 10a. Real reachable negative autoFitSize via OverflowScroll + ScrollbarWidth on zero-width grid.
	negGrid := NewTree()
	negStyle := DefaultStyle()
	negStyle.Display = DisplayGrid
	negStyle.Size = lengthSize(0, 40)
	negStyle.Overflow.Y = OverflowScroll
	negStyle.ScrollbarWidth = 10
	negStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateRepeat(RepeatAutoFill(), TrackPercent(30)),
	)
	negChildStyle := DefaultStyle()
	negChildStyle.Size = lengthSize(0, 10)
	negC1 := negGrid.NewLeaf(negChildStyle, nil)
	negC2 := negGrid.NewLeaf(negChildStyle, nil)
	negRoot := negGrid.NewNode(negStyle, negC1, negC2)
	mustCompute(t, negGrid, negRoot, definiteAvailable(0, 40), Options{})
	if negGrid.Layout(negC2).Location.Y <= 0 {
		t.Fatalf("negative autoFitSize layout placed second item on first row Y=%v, want wrapped to next row", negGrid.Layout(negC2).Location.Y)
	}
	for _, strat := range []autoRepeatStrategy{autoRepeatMaxDoNotOverflow, autoRepeatMinDoOverflow} {
		repsNeg, colsNeg := computeExplicitGridSizeInAxis(&negStyle, some(-100), strat, absoluteAxisHorizontal, 1)
		if repsNeg != 1 || colsNeg != 1 {
			t.Fatalf("negative innerSize(-100) strat=%v got reps=%d cols=%d, want 1/1", strat, repsNeg, colsNeg)
		}
	}
	// 10b. Zero innerSize with pure percent auto-fill returns 1.
	if repsZero, _ := computeExplicitGridSizeInAxis(&negStyle, some(0), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1); repsZero != 1 {
		t.Fatalf("zero innerSize pure percent got reps=%d, want 1", repsZero)
	}

	// 10c. TwoProd FMA precision under effScale = float32(math.Pi).
	piStyle := DefaultStyle()
	piStyle.Display = DisplayGrid
	piStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackLength(0.0013841582695022225)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(0.007112250663340092)),
	)
	piScale := float64(float32(math.Pi))
	if piReps, _ := computeExplicitGridSizeInAxis(&piStyle, some(137.195250106708), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, piScale); piReps != 6140 {
		t.Fatalf("TwoProd Pi scale auto-fill: got reps=%d, want 6140", piReps)
	}

	// 10d. Mixed large-magnitude non-binary ratio (1e305 / 1e301 / 67% + 165px) exact boundary 19 / 20.
	nonBinMix := DefaultStyle()
	nonBinMix.Display = DisplayGrid
	nonBinMix.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackPercent(67)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(165)),
	)
	if nbReps, _ := computeExplicitGridSizeInAxis(&nonBinMix, some(1e305), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1e301); nbReps != 19 {
		t.Fatalf("mixed non-binary large ratio (max): got reps=%d, want 19", nbReps)
	}
	if nbMinReps, _ := computeExplicitGridSizeInAxis(&nonBinMix, some(1e305), autoRepeatMinDoOverflow, absoluteAxisHorizontal, 1e301); nbMinReps != 20 {
		t.Fatalf("mixed non-binary large ratio (min): got reps=%d, want 20", nbMinReps)
	}
	// Also exercise cmpExactProd Frexp overflow/underflow fallback paths cleanly.
	frexpMix := DefaultStyle()
	frexpMix.Display = DisplayGrid
	frexpMix.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackPercent(99)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(100)),
	)
	if fxReps, _ := computeExplicitGridSizeInAxis(&frexpMix, some(1e308), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1e305); fxReps != 1 {
		t.Fatalf("Frexp overflow fallback: got reps=%d, want 1", fxReps)
	}

	// 10e. Finite overflow fail-closed + 10f. +Inf innerSize pure length -> maxReps (10000).
	ovStyle := DefaultStyle()
	ovStyle.Display = DisplayGrid
	ovStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(1e7)),
	)
	if ovReps, _ := computeExplicitGridSizeInAxis(&ovStyle, some(1.7e308), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1e301); ovReps != 1 {
		t.Fatalf("finite overflow fail-closed: got reps=%d, want 1", ovReps)
	}
	infStyle := DefaultStyle()
	infStyle.Display = DisplayGrid
	infStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(10)),
	)
	if infReps, _ := computeExplicitGridSizeInAxis(&infStyle, some(math.Inf(1)), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1); infReps != maxGridTracks {
		t.Fatalf("+Inf innerSize pure length: got reps=%d, want %d", infReps, maxGridTracks)
	}
	// 10g. Mixed +Inf / finite overflow / NaN fail-closed / subnormal Frexp alignment.
	mixInfStyle := DefaultStyle()
	mixInfStyle.Display = DisplayGrid
	mixInfStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackPercent(60)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(10)),
	)
	if mixInfReps, _ := computeExplicitGridSizeInAxis(&mixInfStyle, some(math.Inf(1)), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1); mixInfReps != maxGridTracks-1 {
		t.Fatalf("+Inf innerSize mixed L+P (<100%%): got reps=%d, want %d", mixInfReps, maxGridTracks-1)
	}
	if mixOvReps, _ := computeExplicitGridSizeInAxis(&mixInfStyle, some(1.7e308), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1e307); mixOvReps != 1 {
		t.Fatalf("finite overflow mixed L+P: got reps=%d, want 1", mixOvReps)
	}
	subMix := DefaultStyle()
	subMix.Display = DisplayGrid
	subMix.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackPercent(50)),
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(1)),
	)
	if subReps, _ := computeExplicitGridSizeInAxis(&subMix, some(0x1p-950), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 0x1p-953); subReps != 4 {
		t.Fatalf("subnormal Frexp mixed compare: got reps=%d, want 4", subReps)
	}
	nanMetrics := explicitGridAutoFitMetrics{innerSize: math.NaN()}
	if nanMetrics.fits(1) || !nanMetrics.reachesOrOverflows(1) {
		t.Fatalf("NaN fail-closed check failed: fits=%v reaches=%v", nanMetrics.fits(1), nanMetrics.reachesOrOverflows(1))
	}

	// 11. R3c regressions: Shewchuk expansion exact residual ordering & extreme-finite 1e308 percent refine.
	// 11a. Road 1 counterexample: tiny low-limb difference below Neumaier precision.
	if got := cmpExactProd(100, 1, 0x1.8000000000002p-54, 1, 0x1.8000000000003p-54, 100); got != -1 {
		t.Fatalf("cmpExactProd R3c road1 counterexample = %d, want -1", got)
	}
	// Exact low-limb boundary via explicitGridAutoFitMetrics (requires Shewchuk expansion; Neumaier would round diff to 0).
	lowLimbMetrics := explicitGridAutoFitMetrics{
		innerSize:         100,
		nonRepP:           99,
		nonRepPC:          -0x1.8000000000003p-54,
		perRepL:           1,
		perRepLC:          0x1.8000000000002p-54,
		nonAutoTrackCount: 1,
		repTrackCount:     1,
	}
	if lowLimbMetrics.reachesOrOverflows(1) {
		t.Fatalf("lowLimbMetrics.reachesOrOverflows(1) = true, want false (100*(1+2e-54) < (1+3e-54)*100)")
	}
	if gotReps := refineAutoRepeatCount(autoRepeatMinDoOverflow, 1, 100, lowLimbMetrics); gotReps != 2 {
		t.Fatalf("refineAutoRepeatCount(autoRepeatMinDoOverflow) on low-limb boundary = %d, want 2", gotReps)
	}
	// Tiny/subnormal low-limb regressions (bUnder/cUnder stripping + recursion).
	if got := cmpExactProd(1, 1, math.SmallestNonzeroFloat64, 1, 0, 1); got != 1 {
		t.Fatalf("subnormal bLo vs 0 = %d, want 1", got)
	}
	if got := cmpExactProd(3, 1, math.SmallestNonzeroFloat64, 1.5, 0, 2); got != 1 {
		t.Fatalf("subnormal bLo on scaled 3 vs 1.5*2 = %d, want 1", got)
	}
	if got := cmpExactProd(1, 1e308, math.Ldexp(1, -901), 1e308, 0, 1); got != 1 {
		t.Fatalf("huge hi with underflowed bLoScaled = %d, want 1", got)
	}
	if got := cmpExactProd(100, 1, math.SmallestNonzeroFloat64, 1, 2*math.SmallestNonzeroFloat64, 100); got != -1 {
		t.Fatalf("subnormal bLo < cLo = %d, want -1", got)
	}
	if got := cmpExactProd(100, 1, math.SmallestNonzeroFloat64, 1, math.SmallestNonzeroFloat64, 100); got != 0 {
		t.Fatalf("subnormal bLo == cLo = %d, want 0", got)
	}
	// Coupled tiny low-limb stripping (both stripped below 2^-450 vs opposite >= 2^-450 kept).
	if got := cmpExactProd(0.375, 1, 1.8*math.Ldexp(1, -900), 3, 4*math.Ldexp(1, -900), 0.125); got != 1 {
		t.Fatalf("coupled strip positive counterexample = %d, want 1", got)
	}
	if got := cmpExactProd(0.375, 1, -1.8*math.Ldexp(1, -900), 3, -4*math.Ldexp(1, -900), 0.125); got != -1 {
		t.Fatalf("coupled strip negative counterexample = %d, want -1", got)
	}
	if got := cmpExactProd(0.125, 3, 4*math.Ldexp(1, -900), 1, 1.8*math.Ldexp(1, -900), 0.375); got != -1 {
		t.Fatalf("coupled strip swapped counterexample = %d, want -1", got)
	}
	if got := cmpExactProd(1.5, 1, math.Ldexp(1, -901), 3, math.Ldexp(1, -449), 0.5); got != -1 {
		t.Fatalf("coupled strip vs 2^-449 = %d, want -1", got)
	}
	if got := cmpExactProd(1.5, 1, math.Ldexp(1, -901), 3, math.Ldexp(1, -447), 0.5); got != -1 {
		t.Fatalf("non-stripped opposite >= 2^-450 (2^-447/4) = %d, want -1", got)
	}

	// 11b. Road 2 counterexample: bLo > cLo by 1 ULP near 1e-16 and exact equality.
	bLoR2 := math.Nextafter(math.Nextafter(1e-16, math.Inf(1)), math.Inf(1))
	cLoR2 := math.Nextafter(1e-16, math.Inf(1))
	if got := cmpExactProd(100, 1, bLoR2, 1, cLoR2, 100); got != 1 {
		t.Fatalf("cmpExactProd R3c road2 counterexample = %d, want 1", got)
	}
	if got := cmpExactProd(100, 1, bLoR2, 1, bLoR2, 100); got != 0 {
		t.Fatalf("cmpExactProd R3c exact equality = %d, want 0", got)
	}
	// Verify general factor, negative sign, and zero fast paths on cmpExactProd.
	if got := cmpExactProd(3, 1, 0x1p-60, 1.5, 0, 2); got != 1 {
		t.Fatalf("cmpExactProd general factor = %d, want 1", got)
	}
	if got := cmpExactProd(-100, 1, bLoR2, 1, cLoR2, 100); got != -1 || cmpExactProd(100, 0, 0, 1, 0, 2) != -1 {
		t.Fatalf("cmpExactProd sign/zero checks failed")
	}

	// 11c. Finite large container (1e308) with 50% auto-fill must trigger fallback in resolvedParts and yield 2 reps.
	bigPctStyle := DefaultStyle()
	bigPctStyle.Display = DisplayGrid
	bigPctStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateRepeat(RepeatAutoFill(), TrackPercent(50)),
	)
	for _, strat := range []autoRepeatStrategy{autoRepeatMaxDoNotOverflow, autoRepeatMinDoOverflow} {
		if reps, cols := computeExplicitGridSizeInAxis(&bigPctStyle, some(1e308), strat, absoluteAxisHorizontal, 1); reps != 2 || cols != 2 {
			t.Fatalf("1e308 50%% auto-fill strat=%v got reps=%d cols=%d, want 2/2", strat, reps, cols)
		}
	}
	// Also cover non-finite perRepTotalSpace positive-step fallback (both max and minOverflow) in computeAutoRepeatRepetitions.
	overflowStepStyle := DefaultStyle()
	overflowStepStyle.Display = DisplayGrid
	overflowStepStyle.Gap.Width = Length(1e8)
	overflowStepStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateRepeat(RepeatAutoFill(), TrackLength(1e8)),
	)
	if osReps, _ := computeExplicitGridSizeInAxis(&overflowStepStyle, some(1.5e308), autoRepeatMaxDoNotOverflow, absoluteAxisHorizontal, 1e300); osReps != 1 {
		t.Fatalf("overflow perRepTotalSpace positive step fallback (max): got reps=%d, want 1", osReps)
	}
	if osMinReps, _ := computeExplicitGridSizeInAxis(&overflowStepStyle, some(1.5e308), autoRepeatMinDoOverflow, absoluteAxisHorizontal, 1e300); osMinReps != 2 {
		t.Fatalf("overflow perRepTotalSpace positive step fallback (minOverflow): got reps=%d, want 2", osMinReps)
	}
}

func verifyStructBitEqLeaves[T any](t *testing.T, name string, root, cur reflect.Value, path string, eq func(*T, *T) bool) int {
	t.Helper()
	if cur.Kind() == reflect.Struct {
		count := 0
		typ := cur.Type()
		for i := range cur.NumField() {
			fPath := typ.Field(i).Name
			if path != "" {
				fPath = path + "." + fPath
			}
			count += verifyStructBitEqLeaves(t, name, root, cur.Field(i), fPath, eq)
		}
		return count
	}
	var zero T
	mutPtr := root.Addr().Interface().(*T)
	writable := reflect.NewAt(cur.Type(), cur.Addr().UnsafePointer()).Elem()
	switch writable.Kind() {
	case reflect.Uint32:
		writable.SetUint(1)
	case reflect.Float32, reflect.Float64:
		writable.SetFloat(1)
	default:
		t.Fatalf("%s: unexpected leaf kind %v at %s", name, cur.Kind(), path)
	}
	if eq(&zero, mutPtr) || eq(mutPtr, &zero) {
		t.Fatalf("%s: BitEq missed non-zero field %s", name, path)
	}
	if writable.Kind() == reflect.Float32 || writable.Kind() == reflect.Float64 {
		writable.SetFloat(math.Copysign(0, -1))
		if eq(&zero, mutPtr) || eq(mutPtr, &zero) {
			t.Fatalf("%s: BitEq failed to distinguish -0.0 from +0.0 at %s", name, path)
		}
	}
	writable.SetZero()
	return 1
}

func TestNodeLayoutBitEqCoversAllFields(t *testing.T) {
	t.Parallel()
	var nl nodeLayout
	if got := verifyStructBitEqLeaves(t, "nodeLayout", reflect.ValueOf(&nl).Elem(), reflect.ValueOf(&nl).Elem(), "", nodeLayoutBitEq); got == 0 {
		t.Fatal("checked 0 nodeLayout fields")
	}
	var nl64 nodeLayout64
	if got := verifyStructBitEqLeaves(t, "nodeLayout64", reflect.ValueOf(&nl64).Elem(), reflect.ValueOf(&nl64).Elem(), "", nodeLayout64BitEq); got == 0 {
		t.Fatal("checked 0 nodeLayout64 fields")
	}

	// Verify -0.0 vs +0.0 returns false and distinct NaN payloads return true.
	negZero32 := float32(math.Copysign(0, -1))
	negZero64 := math.Copysign(0, -1)
	if f32BitEq(0, negZero32) || f64BitEq(0, negZero64) {
		t.Fatal("f32BitEq/f64BitEq treated -0.0 equal to +0.0")
	}
	nan32A := math.Float32frombits(0x7fc00001)
	nan32B := math.Float32frombits(0x7fc00002)
	nan64A := math.Float64frombits(0x7ff8000000000001)
	nan64B := math.Float64frombits(0x7ff8000000000002)
	if !f32BitEq(nan32A, nan32B) || !f64BitEq(nan64A, nan64B) {
		t.Fatal("f32BitEq/f64BitEq failed to match NaNs with distinct payloads")
	}
	a32, b32 := nodeLayout{location: Point[float32]{X: nan32A}}, nodeLayout{location: Point[float32]{X: nan32B}}
	if !nodeLayoutBitEq(&a32, &b32) {
		t.Fatal("nodeLayoutBitEq failed to treat distinct NaN payloads as equal")
	}
	a64, b64 := nodeLayout64{location: Point[float64]{X: nan64A}}, nodeLayout64{location: Point[float64]{X: nan64B}}
	if !nodeLayout64BitEq(&a64, &b64) {
		t.Fatal("nodeLayout64BitEq failed to treat distinct NaN payloads as equal")
	}
}
