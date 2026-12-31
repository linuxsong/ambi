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
	for _, scale := range []float32{0, 1.5, 2.0} {
		for _, tc := range []struct {
			name string
			edit func(*Style)
		}{
			{"1e20_div_1e-25", func(s *Style) { s.Size.Width = Length(1e20); s.AspectRatio = 1e-25 }},
			{"1e20_mul_1e25", func(s *Style) { s.Size.Height = Length(1e20); s.AspectRatio = 1e25 }},
		} {
			tree := NewTree()
			s := DefaultStyle()
			tc.edit(&s)
			leaf := tree.NewLeaf(s, nil)
			mustCompute(t, tree, leaf, maxContentAvailable(), Options{RoundingScale: scale})
			l := tree.Layout(leaf)
			u := tree.nodes[leaf].unrounded.size
			if !isFinite(l.Size.Width) || !isFinite(l.Size.Height) || l.Size.Width < 0 || l.Size.Height < 0 ||
				!isFinite64(u.Width) || !isFinite64(u.Height) || u.Width < 0 || u.Height < 0 {
				t.Fatalf("%s scale=%v invalid size layout=%+v unrounded=%+v", tc.name, scale, l.Size, u)
			}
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

	for _, sizing := range []LeafSizing{LeafSizingGeneral, LeafSizingConstant, LeafSizingHeightForWidth} {
		tree := NewTree()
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
		if !f64BitEq(got1.Width, w1) || !f64BitEq(got2.Width, w2) {
			t.Fatalf("sizing=%v high-precision known polluted: got1=%.17g (want %.17g), got2=%.17g (want %.17g)",
				sizing, got1.Width, w1, got2.Width, w2)
		}
		if got1.Height != 25 || got2.Height != 25 {
			t.Fatalf("sizing=%v heights=(%v, %v), want (25, 25)", sizing, got1.Height, got2.Height)
		}
		if !layoutCheckEnabled && calls != 1 {
			t.Fatalf("sizing=%v expected 1 Measure call on cache hit, got %d", sizing, calls)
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
	if cap(tree.physRects) != 0 || cap(tree.physBorders) != 0 {
		t.Fatalf("scale=0 allocated phys slices: rects=%d borders=%d", cap(tree.physRects), cap(tree.physBorders))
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
