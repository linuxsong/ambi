package layout

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"unsafe"
)

func mustPhysicalGeometry(t *testing.T, tree *Tree, id NodeID) PhysicalGeometry {
	t.Helper()
	geom, ok := tree.PhysicalGeometry(id)
	if !ok {
		t.Fatalf("node %d has no PhysicalGeometry", id)
	}
	return geom
}

func assertZeroPhysicalScroll(t *testing.T, tree *Tree, id NodeID) {
	t.Helper()
	geom := mustPhysicalGeometry(t, tree, id)
	if geom.ScrollMin != (Point[int32]{}) || geom.ScrollMax != (Point[int32]{}) {
		t.Fatalf("node %d scroll range = %+v..%+v, want zero; geometry=%+v unrounded=%+v", id, geom.ScrollMin, geom.ScrollMax, geom, tree.nodes[id].unrounded)
	}
	layout := tree.Layout(id)
	sw, sh := layout.ScrollWidth(), layout.ScrollHeight()
	if sw != 0 || sh != 0 || math.Signbit(float64(sw)) || math.Signbit(float64(sh)) {
		t.Fatalf("node %d logical scroll = %v x %v (bits 0x%08x x 0x%08x), want exact +0.0; layout=%+v",
			id, sw, sh, math.Float32bits(sw), math.Float32bits(sh), layout)
	}
}

func TestPhysGeometryZeroGrowRTLExactFlush(t *testing.T) {
	tree := NewTree()
	childStyle := DefaultStyle()
	childStyle.FlexGrow, childStyle.FlexBasis = 0, Percent(100)
	child := tree.NewLeaf(childStyle, nil)
	rowStyle := DefaultStyle()
	rowStyle.Size.Width = Percent(100)
	row := tree.NewNode(rowStyle, child)
	rootStyle := DefaultStyle()
	rootStyle.Direction = DirectionRTL
	rootStyle.Size = lengthSize(500, 40)
	rootStyle.Border = edges(Length(1))
	rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	root := tree.NewNode(rootStyle, row)
	mustCompute(t, tree, root, definiteAvailable(500, 40), Options{RoundingScale: 1.75, RoundingOrigin: Point[float32]{X: 14}})

	rowGeom := mustPhysicalGeometry(t, tree, row)
	childGeom := mustPhysicalGeometry(t, tree, child)
	if childGeom.BorderBox != rowGeom.ContentBox {
		t.Fatalf("child border box %+v, row content box %+v", childGeom.BorderBox, rowGeom.ContentBox)
	}
	assertZeroPhysicalScroll(t, tree, root)
	assertZeroPhysicalScroll(t, tree, row)
}

func TestPhysGeometrySingleGrowLTRExactFlush(t *testing.T) {
	tree := NewTree()
	styles := []Style{DefaultStyle(), DefaultStyle(), DefaultStyle()}
	styles[0].Size.Width = Length(80)
	styles[1].FlexGrow, styles[1].FlexBasis = 1, Length(0)
	styles[2].Size.Width = Length(80)
	children := []NodeID{tree.NewLeaf(styles[0], nil), tree.NewLeaf(styles[1], nil), tree.NewLeaf(styles[2], nil)}
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(300, 40)
	rootStyle.Padding = edges(Length(10))
	rootStyle.Border = edges(Length(0.5))
	rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	root := tree.NewNode(rootStyle, children...)
	mustCompute(t, tree, root, definiteAvailable(300, 40), Options{RoundingScale: 1.75})

	rootGeom := mustPhysicalGeometry(t, tree, root)
	lastGeom := mustPhysicalGeometry(t, tree, children[2])
	if lastGeom.BorderBox.X1 != rootGeom.ContentBox.X1 {
		t.Fatalf("last child ends at %d, content ends at %d", lastGeom.BorderBox.X1, rootGeom.ContentBox.X1)
	}
	assertZeroPhysicalScroll(t, tree, root)
}

func TestPhysGeometryMultiGrowExactFlush(t *testing.T) {
	for _, columns := range []int{3, 7, 12} {
		t.Run(fmt.Sprintf("columns=%d", columns), func(t *testing.T) {
			tree := NewTree()
			children := make([]NodeID, columns)
			for i := range children {
				children[i] = tree.NewLeaf(DefaultStyle(), nil)
			}
			rootStyle := DefaultStyle()
			rootStyle.Display = DisplayGrid
			rootStyle.Size = lengthSize(710, 40)
			rootStyle.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(uint16(columns)), TrackFlex(1)))
			rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			root := tree.NewNode(rootStyle, children...)
			mustCompute(t, tree, root, definiteAvailable(710, 40), Options{RoundingScale: 1.25, RoundingOrigin: Point[float32]{X: 10}})
			rootGeom := mustPhysicalGeometry(t, tree, root)
			lastGeom := mustPhysicalGeometry(t, tree, children[columns-1])
			if lastGeom.BorderBox.X1 != rootGeom.ContentBox.X1 {
				t.Fatalf("last child ends at %d, content ends at %d", lastGeom.BorderBox.X1, rootGeom.ContentBox.X1)
			}
			assertZeroPhysicalScroll(t, tree, root)
		})
	}
}

func TestPhysGeometryAbsoluteRootRTLUsesICBOrigin(t *testing.T) {
	tree := NewTree()
	childStyle := DefaultStyle()
	childStyle.Position = PositionAbsolute
	childStyle.Inset.Left = Length(0)
	childStyle.Size = lengthSize(20, 20)
	child := tree.NewLeaf(childStyle, nil)
	rootStyle := DefaultStyle()
	rootStyle.Direction = DirectionRTL
	rootStyle.Position = PositionAbsolute
	rootStyle.Size = lengthSize(100, 40)
	rootStyle.Overflow = Point[Overflow]{X: OverflowHidden, Y: OverflowHidden}
	root := tree.NewNode(rootStyle, child)
	available := Size[AvailableSpace]{Width: Definite(100), Height: Definite(40)}
	mustCompute(t, tree, root, available, Options{RoundingScale: 1})
	geom := mustPhysicalGeometry(t, tree, root)
	if geom.ContentSize.Width != 100 || geom.ScrollMax.X != 0 {
		t.Fatalf("absolute RTL root content = %+v, scroll = %+v, want width 100 and zero scroll", geom.ContentSize, geom.ScrollMax)
	}
}

func TestPhysGeometryZeroRightMarginMatrix(t *testing.T) {
	scales := []float32{1, 1.1, 1.25, 1.3, 1.5, 1.75, 2, 2.25, 3}
	phases := []float32{-0.45, -0.2, 0, 0.2, 0.45}
	kinds := []string{"flex", "grid", "oof", "leaf", "nested-row"}
	insets := []int{0, 1, 2, 4, 7}
	directions := []Direction{DirectionLTR, DirectionRTL}
	total := len(scales) * len(directions) * len(kinds) * len(insets) * len(phases)
	for index := range total {
		remaining := index
		scale := scales[remaining%len(scales)]
		remaining /= len(scales)
		direction := directions[remaining%len(directions)]
		remaining /= len(directions)
		kind := kinds[remaining%len(kinds)]
		remaining /= len(kinds)
		inset := insets[remaining%len(insets)]
		remaining /= len(insets)
		phase := phases[remaining%len(phases)]
		name := fmt.Sprintf("scale=%v/dir=%v/kind=%s/inset=%d/phase=%v", scale, direction, kind, inset, phase)
		t.Run(name, func(t *testing.T) {
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.Direction = direction
			rootStyle.Size = lengthSize(100.3, 40.2)
			rootStyle.Overflow = Point[Overflow]{X: OverflowHidden, Y: OverflowHidden}
			if inset&1 != 0 {
				rootStyle.Border = edges(Length(1.1))
			}
			if inset&2 != 0 {
				rootStyle.Padding = edges(Length(3.2))
			}
			if inset&4 != 0 {
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				rootStyle.ScrollbarWidth = 15
			}
			var root NodeID
			if kind == "leaf" {
				root = tree.NewLeaf(rootStyle, fixedMeasure(1, 1))
			} else {
				childStyle := DefaultStyle()
				childStyle.FlexGrow, childStyle.FlexBasis = 1, Length(0)
				var child NodeID
				switch kind {
				case "oof":
					childStyle.Position = PositionAbsolute
					childStyle.Inset = Rect[Dimension]{
						Left: rootStyle.Padding.Left, Right: rootStyle.Padding.Right,
						Top: rootStyle.Padding.Top, Bottom: rootStyle.Padding.Bottom,
					}
					child = tree.NewLeaf(childStyle, nil)
				case "nested-row":
					grandchild := tree.NewLeaf(childStyle, nil)
					child = tree.NewNode(childStyle, grandchild)
				default:
					child = tree.NewLeaf(childStyle, nil)
				}
				if kind == "grid" {
					rootStyle.Display = DisplayGrid
					rootStyle.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)))
					rootStyle.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)))
				}
				root = tree.NewNode(rootStyle, child)
			}
			opts := Options{RoundingScale: scale, RoundingOrigin: Point[float32]{X: 10.5 + phase, Y: 6.5 + phase}}
			mustCompute(t, tree, root, definiteAvailable(100.3, 40.2), opts)
			assertZeroPhysicalScroll(t, tree, root)
		})
	}
}

func TestPhysGeometryRealOverflowPreserved(t *testing.T) {
	phases := []float32{-0.45, -0.2, 0, 0.2, 0.45}
	for _, delta := range []float32{0.4, 0.6, 1, 1.2} {
		for _, phase := range phases {
			t.Run(fmt.Sprintf("positive=%v/phase=%v", delta, phase), func(t *testing.T) {
				tree := NewTree()
				childStyle := DefaultStyle()
				childStyle.Size = lengthSize(100+delta, 20)
				childStyle.FlexShrink = 0
				child := tree.NewLeaf(childStyle, nil)
				rootStyle := DefaultStyle()
				rootStyle.Size = lengthSize(100, 20)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				root := tree.NewNode(rootStyle, child)
				mustCompute(t, tree, root, definiteAvailable(100, 20), Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: phase}})
				geom := mustPhysicalGeometry(t, tree, root)
				want := int32(math.Ceil(float64(delta)))
				if geom.ScrollMax.X != want || tree.Layout(root).ScrollWidth() != float32(want) {
					t.Fatalf("ScrollMax = %d / %v, want %d; geometry=%+v", geom.ScrollMax.X, tree.Layout(root).ScrollWidth(), want, geom)
				}
				childBox := mustPhysRect(t, tree, child)
				if childBox.X1-geom.ScrollMax.X > geom.ScrollportBox.X1 {
					t.Fatalf("ScrollMax %d does not reach child edge %d with scrollport %+v", geom.ScrollMax.X, childBox.X1, geom.ScrollportBox)
				}
			})
			t.Run(fmt.Sprintf("negative=%v/phase=%v", delta, phase), func(t *testing.T) {
				tree := NewTree()
				childStyle := DefaultStyle()
				childStyle.Position = PositionAbsolute
				childStyle.Inset.Left = Length(-delta)
				childStyle.Size = lengthSize(20, 20)
				child := tree.NewLeaf(childStyle, nil)
				rootStyle := DefaultStyle()
				rootStyle.Size = lengthSize(100, 20)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				root := tree.NewNode(rootStyle, child)
				mustCompute(t, tree, root, definiteAvailable(100, 20), Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: phase}})
				geom := mustPhysicalGeometry(t, tree, root)
				if geom.ScrollMin.X > -1 || geom.ScrollMin.X < -int32(math.Ceil(float64(delta))) {
					t.Fatalf("ScrollMin = %d for -%v overflow; geometry=%+v", geom.ScrollMin.X, delta, geom)
				}
			})
		}
	}
}

func TestPhysGeometryWideScrollbarClampsBoxes(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, nonempty := range []bool{false, true} {
			t.Run(fmt.Sprintf("dir=%v/nonempty=%v", direction, nonempty), func(t *testing.T) {
				tree := NewTree()
				rootStyle := DefaultStyle()
				rootStyle.Direction = direction
				rootStyle.Size = lengthSize(10, 10)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				rootStyle.ScrollbarWidth = 15
				var root NodeID
				if nonempty {
					childStyle := DefaultStyle()
					childStyle.Size = lengthSize(20, 20)
					childStyle.FlexShrink = 0
					root = tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
				} else {
					root = tree.NewLeaf(rootStyle, nil)
				}
				mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 1})
				geom := mustPhysicalGeometry(t, tree, root)
				for name, box := range map[string]PhysRect{"padding": geom.PaddingBox, "scrollport": geom.ScrollportBox, "content": geom.ContentBox} {
					if box.X0 > box.X1 || box.Y0 > box.Y1 {
						t.Errorf("%s box is reversed: %+v", name, box)
					}
				}
				if !nonempty {
					assertZeroPhysicalScroll(t, tree, root)
				} else {
					// The reversed scrollport is empty, so the scrollbar adds
					// nothing to the range: it is exactly the child's extent.
					want := Size[int32]{Width: 20, Height: 20}
					if geom.ContentSize != want || geom.ScrollMax != (Point[int32]{X: 20, Y: 20}) {
						t.Fatalf("nonempty wide-scrollbar content %+v, range %+v, want %+v", geom.ContentSize, geom.ScrollMax, want)
					}
					if layout := tree.Layout(root); layout.ScrollWidth() != 20 || layout.ScrollHeight() != 20 {
						t.Fatalf("nonempty wide-scrollbar logical scroll = %v x %v, want 20 x 20", layout.ScrollWidth(), layout.ScrollHeight())
					}
				}
			})
		}
	}
}

func TestPhysCommitAxisOverflowBranches(t *testing.T) {
	newFrame := func(size, phase float64) physicalAxisFrame {
		f := physicalAxisFrame{origin: phase, local: newAxisFrame(size, line[float64]{}, line[float64]{}, line[float64]{})}
		for i, value := range f.local {
			f.snapped[i] = snapPhys(phase + value)
		}
		return f
	}
	for _, tc := range []struct {
		name               string
		rtl                bool
		size, phase        float64
		start, end         float64
		wantStart, wantEnd int32
		wantMin, wantMax   int32
	}{
		{name: "empty", wantStart: 0, wantEnd: 0},
		{name: "flush", end: 100, wantEnd: 100},
		{name: "inside", end: 99.2, wantEnd: 99},
		{name: "subpixel", end: 100.6, wantEnd: 101, wantMax: 1},
		{name: "one pixel", end: 101, wantEnd: 101, wantMax: 1},
		{name: "fractional pixel", end: 101.2, wantEnd: 102, wantMax: 2},
		{name: "negative", start: -0.6, end: 100, wantStart: -1, wantEnd: 100, wantMin: -1},
		{name: "positive start", start: 2.2, end: 100, wantStart: 2, wantEnd: 100},
		{name: "rtl flush", rtl: true, end: 100, wantEnd: 100},
		{name: "rtl overflow", rtl: true, end: 100.6, wantEnd: 101, wantMax: 1},
		{name: "rtl inside", rtl: true, end: 99.2, wantEnd: 99},
		{name: "rtl negative", rtl: true, start: -0.6, end: 100, wantStart: -1, wantEnd: 100, wantMin: -1},
		{name: "rtl snapped overflow dominates", rtl: true, size: 90.002, phase: 0.498, end: 92, wantEnd: 93, wantMax: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			size := tc.size
			if size == 0 {
				size = 100
			}
			frame := newFrame(size, tc.phase)
			span := physicalAxisSpan(roundPhysCoord(frame.snapped[framePaddingStart], 1), roundPhysCoord(frame.snapped[frameScrollportEnd], 1))
			res := commitAxisOverflow(&frame, span, tc.start, tc.end, tc.rtl)
			start, end := res.qStart, res.qContentEnd
			minOffset, maxOffset := min(start, 0), physicalScrollMax(end, int64(span))
			if start != tc.wantStart || end != tc.wantEnd || minOffset != tc.wantMin || maxOffset != tc.wantMax {
				t.Fatalf("commit = (%d,%d,%d,%d), want (%d,%d,%d,%d)", start, end, minOffset, maxOffset, tc.wantStart, tc.wantEnd, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestPhysGeometryRTLInternalAndNegativeOverflow(t *testing.T) {
	t.Run("internal content size", func(t *testing.T) {
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.Direction = DirectionRTL
		rootStyle.Size = lengthSize(100, 40)
		rootStyle.Overflow = Point[Overflow]{X: OverflowHidden, Y: OverflowHidden}
		root := tree.NewLeaf(rootStyle, fixedMeasure(80, 20))
		mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 1})
		geom := mustPhysicalGeometry(t, tree, root)
		if geom.ContentSize.Width != 80 || geom.ScrollMax.X != 0 {
			t.Fatalf("RTL internal content = %+v, ScrollMax = %+v, want width 80 and zero scroll", geom.ContentSize, geom.ScrollMax)
		}
	})
	for _, delta := range []float32{0.6, 1.2} {
		t.Run(fmt.Sprintf("negative overflow=%v", delta), func(t *testing.T) {
			tree := NewTree()
			childStyle := DefaultStyle()
			childStyle.Position = PositionAbsolute
			childStyle.Inset.Right = Length(-delta)
			childStyle.Size = lengthSize(20, 20)
			child := tree.NewLeaf(childStyle, nil)
			rootStyle := DefaultStyle()
			rootStyle.Direction = DirectionRTL
			rootStyle.Size = lengthSize(100, 40)
			rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			root := tree.NewNode(rootStyle, child)
			mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 1})
			geom := mustPhysicalGeometry(t, tree, root)
			want := -int32(math.Ceil(float64(delta)))
			if geom.ScrollMin.X != want || geom.OverflowStart.X != want {
				t.Fatalf("RTL negative overflow: ScrollMin=%d start=%d, want %d; geometry=%+v", geom.ScrollMin.X, geom.OverflowStart.X, want, geom)
			}
		})
	}
}

func TestPhysGeometryUpstreamShrinkHiddenExactScroll(t *testing.T) {
	file := loadFixturesFile(t, "testdata/flex_fixtures.json")
	seen := 0
	for i := range file.Fixtures {
		fixture := file.Fixtures[i]
		if !strings.HasPrefix(fixture.Name, "measure_child_with_flex_shrink_hidden__") {
			continue
		}
		seen++
		t.Run(fixture.Name, func(t *testing.T) {
			tree := NewTree()
			root, available, err := buildFixture(tree, fixture)
			if err != nil {
				t.Fatal(err)
			}
			mustCompute(t, tree, root.id, available, Options{RoundingScale: 1})
			id := root.Children[1].id
			geom := mustPhysicalGeometry(t, tree, id)
			if geom.ContentSize.Width != 100 || geom.ScrollMax.X != 9 || tree.Layout(id).ScrollWidth() != 9 {
				t.Fatalf("content=%+v ScrollMax=%+v ScrollWidth=%v, want 100, 9, 9", geom.ContentSize, geom.ScrollMax, tree.Layout(id).ScrollWidth())
			}
		})
	}
	if seen != 4 {
		t.Fatalf("found %d upstream shrink-hidden fixtures, want 4", seen)
	}
}

func TestPhysGeometryLifecyclePanicAndScaleTransitions(t *testing.T) {
	// physNodeGeom fits in a single 64 B cache line with zero pointers (noscan);
	// node stays at 1472 B.
	if unsafe.Sizeof(node{}) != 1472 || unsafe.Sizeof(physNodeGeom{}) != 64 {
		t.Fatalf("sizes: node=%d physNodeGeom=%d, want 1472 and 64", unsafe.Sizeof(node{}), unsafe.Sizeof(physNodeGeom{}))
	}
	tree := NewTree()
	shouldPanic := false
	childStyle := DefaultStyle()
	childStyle.Size = lengthSize(20, 20)
	child := tree.NewLeaf(childStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		if shouldPanic {
			panic("solver boom")
		}
		return Size[float32]{Width: 20, Height: 20}
	}))
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(100, 40)
	rootStyle.Padding = edges(Length(2))
	root := tree.NewNode(rootStyle, child)
	opts := Options{RoundingScale: 1.75}
	mustCompute(t, tree, root, definiteAvailable(100, 40), opts)
	beforeRoot := mustPhysicalGeometry(t, tree, root)
	beforeChild := mustPhysicalGeometry(t, tree, child)

	shouldPanic = true
	tree.MarkDirty(child)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("Compute did not propagate solver panic")
			}
		}()
		_ = tree.Compute(root, definiteAvailable(100, 40), opts)
	}()
	shouldPanic = false
	if got := mustPhysicalGeometry(t, tree, root); got != beforeRoot {
		t.Fatalf("root geometry mutated by panic: %+v -> %+v", beforeRoot, got)
	}
	if got := mustPhysicalGeometry(t, tree, child); got != beforeChild {
		t.Fatalf("child geometry mutated by panic: %+v -> %+v", beforeChild, got)
	}

	mustCompute(t, tree, root, definiteAvailable(100, 40), Options{RoundingScale: 0})
	if _, ok := tree.PhysicalGeometry(root); ok {
		t.Fatal("PhysicalGeometry survived scale=0")
	}
	if got := tree.Layout(root); got.ScrollWidth() != 0 || got.ScrollHeight() != 0 {
		t.Fatalf("unrounded scroll is nonzero: %+v", got)
	}
	mustCompute(t, tree, root, definiteAvailable(100, 40), opts)
	if got := mustPhysicalGeometry(t, tree, root); got != beforeRoot {
		t.Fatalf("scale 1->0->1 geometry mismatch: %+v -> %+v", beforeRoot, got)
	}
	hiddenStyle := rootStyle
	hiddenStyle.Display = DisplayNone
	tree.SetStyle(root, hiddenStyle)
	mustCompute(t, tree, root, definiteAvailable(100, 40), opts)
	if got := tree.Layout(root); got != (Layout{}) {
		t.Fatalf("DisplayNone Layout = %+v, want zero", got)
	}
	rootStyle.Display = DisplayFlex
	tree.SetStyle(root, rootStyle)
	mustCompute(t, tree, root, definiteAvailable(100, 40), opts)
	tree.Remove(child)
	if _, ok := tree.PhysicalGeometry(child); ok {
		t.Fatal("PhysicalGeometry survived Remove")
	}
	if got := tree.Layout(child); got != (Layout{}) {
		t.Fatalf("removed Layout = %+v, want zero", got)
	}

	// A node with saturated overflow toggled to DisplayNone must clear both
	// Layout and physGeoms[id].scrollMax, and toggling back and forth must
	// trigger ChangedSince accurately.
	t.Run("saturated_overflow_display_none_round_trip", func(t *testing.T) {
		satTree := NewTree()
		bigChildStyle := DefaultStyle()
		bigChildStyle.FlexShrink = 0
		bigChildStyle.Size = lengthSize(3e9, 3e9)
		scrollerStyle := DefaultStyle()
		scrollerStyle.Size = lengthSize(100, 100)
		scrollerStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
		scroller := satTree.NewNode(scrollerStyle, satTree.NewLeaf(bigChildStyle, nil))
		outer := satTree.NewNode(DefaultStyle(), scroller)
		satOpts := Options{RoundingScale: 1}
		mustCompute(t, satTree, outer, definiteAvailable(200, 200), satOpts)

		satGeom := mustPhysicalGeometry(t, satTree, scroller)
		if satGeom.ContentSize.Width != math.MaxInt32 || satGeom.ContentSize.Height != math.MaxInt32 {
			t.Fatalf("precondition failed: expected saturated overflow, got %+v", satGeom.ContentSize)
		}
		visibleLayout := satTree.Layout(scroller)
		visibleScrollMax := satTree.physGeoms[scroller].scrollMax
		if visibleLayout.ScrollWidth() <= 2e9 || visibleLayout.ScrollHeight() <= 2e9 {
			t.Fatalf("precondition failed: expected large scroll range, got (%g, %g)", visibleLayout.ScrollWidth(), visibleLayout.ScrollHeight())
		}

		hiddenScroller := scrollerStyle
		hiddenScroller.Display = DisplayNone
		for cycle := range 2 {
			gen := satTree.Generation()
			satTree.SetStyle(scroller, hiddenScroller)
			mustCompute(t, satTree, outer, definiteAvailable(200, 200), satOpts)
			if !satTree.ChangedSince(scroller, gen) {
				t.Fatalf("cycle %d: ChangedSince missed DisplayNone transition", cycle)
			}
			if got := satTree.Layout(scroller); got != (Layout{}) {
				t.Fatalf("cycle %d: DisplayNone Layout = %+v, want zero", cycle, got)
			}
			if got := satTree.physGeoms[scroller].scrollMax; got != (Size[float32]{}) || math.Signbit(float64(got.Width)) || math.Signbit(float64(got.Height)) {
				t.Fatalf("cycle %d: DisplayNone scrollMax = %+v, want exact +0.0", cycle, got)
			}

			gen = satTree.Generation()
			satTree.SetStyle(scroller, scrollerStyle)
			mustCompute(t, satTree, outer, definiteAvailable(200, 200), satOpts)
			if !satTree.ChangedSince(scroller, gen) {
				t.Fatalf("cycle %d: ChangedSince missed restore-visible transition", cycle)
			}
			if got := satTree.Layout(scroller); got != visibleLayout {
				t.Fatalf("cycle %d: restored Layout = %+v, want %+v", cycle, got, visibleLayout)
			}
			if got := satTree.physGeoms[scroller].scrollMax; got != visibleScrollMax {
				t.Fatalf("cycle %d: restored scrollMax = %+v, want %+v", cycle, got, visibleScrollMax)
			}
		}
	})
}

func TestPhysGeometryChangedSinceNonBorderChanges(t *testing.T) {
	for _, change := range []string{"padding", "overflow", "scrollbar"} {
		t.Run(change, func(t *testing.T) {
			tree := NewTree()
			childStyle := DefaultStyle()
			childStyle.Size = lengthSize(20, 20)
			child := tree.NewLeaf(childStyle, nil)
			rootStyle := DefaultStyle()
			rootStyle.Size = lengthSize(100, 40)
			root := tree.NewNode(rootStyle, child)
			opts := Options{RoundingScale: 1.75}
			mustCompute(t, tree, root, definiteAvailable(100, 40), opts)
			generation := tree.Generation()
			before := mustPhysRect(t, tree, root)
			switch change {
			case "padding":
				rootStyle.Padding.Left = Length(2)
			case "overflow":
				childStyle.Size.Width = Length(120)
				childStyle.FlexShrink = 0
				tree.SetStyle(child, childStyle)
			case "scrollbar":
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				rootStyle.ScrollbarWidth = 15
			}
			tree.SetStyle(root, rootStyle)
			mustCompute(t, tree, root, definiteAvailable(100, 40), opts)
			if after := mustPhysRect(t, tree, root); after != before {
				t.Fatalf("BorderBox changed: %+v -> %+v", before, after)
			}
			if !tree.ChangedSince(root, generation) {
				t.Fatal("ChangedSince missed a non-border physical change")
			}
		})
	}
}

func TestPhysGeometryIncrementalMatchesColdStart(t *testing.T) {
	rng := rand.New(rand.NewPCG(19, 23))
	tree := NewTree()
	childStyle := DefaultStyle()
	childStyle.FlexShrink = 0
	childStyle.Size = lengthSize(60, 20)
	child := tree.NewLeaf(childStyle, nil)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(100, 40)
	rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	root := tree.NewNode(rootStyle, child)
	for i := range 100 {
		childStyle.Size.Width = Length(50 + rng.Float32()*100)
		rootStyle.Padding.Left = Length(rng.Float32() * 5)
		rootStyle.Direction = Direction(rng.IntN(2))
		tree.SetStyle(child, childStyle)
		tree.SetStyle(root, rootStyle)
		opts := Options{RoundingScale: 1.75, RoundingOrigin: Point[float32]{X: rng.Float32() - 0.5}}
		mustCompute(t, tree, root, definiteAvailable(100, 40), opts)

		cold := NewTree()
		coldChild := cold.NewLeaf(childStyle, nil)
		coldRoot := cold.NewNode(rootStyle, coldChild)
		mustCompute(t, cold, coldRoot, definiteAvailable(100, 40), opts)
		if got, want := tree.Layout(root), cold.Layout(coldRoot); got != want {
			t.Fatalf("iteration %d root Layout mismatch:\nincremental=%+v\ncold=%+v", i, got, want)
		}
		if got, want := mustPhysicalGeometry(t, tree, root), mustPhysicalGeometry(t, cold, coldRoot); got != want {
			t.Fatalf("iteration %d root geometry mismatch:\nincremental=%+v\ncold=%+v", i, got, want)
		}
		if got, want := mustPhysicalGeometry(t, tree, child), mustPhysicalGeometry(t, cold, coldChild); got != want {
			t.Fatalf("iteration %d child geometry mismatch:\nincremental=%+v\ncold=%+v", i, got, want)
		}
		if got, want := tree.Layout(child), cold.Layout(coldChild); got != want {
			t.Fatalf("iteration %d child Layout mismatch:\nincremental=%+v\ncold=%+v", i, got, want)
		}
	}
}

func TestPhysGeometryScrollMaxInt64Difference(t *testing.T) {
	tree := NewTree()
	id := tree.NewLeaf(DefaultStyle(), nil)
	tree.nodes[id].roundScale = 1
	tree.physGeoms = ensureSliceLen(tree.physGeoms, len(tree.nodes))
	tree.physBorders = ensureSliceLen(tree.physBorders, len(tree.nodes))
	tree.physGeoms[id].borderBox = PhysRect{X0: math.MinInt32, X1: math.MaxInt32, Y0: math.MinInt32, Y1: math.MaxInt32}
	tree.physGeoms[id].overflow.Right = math.MaxInt32
	tree.physGeoms[id].overflow.Bottom = math.MaxInt32
	geom := mustPhysicalGeometry(t, tree, id)
	if geom.ScrollMax != (Point[int32]{}) {
		t.Fatalf("extreme scrollport wrapped ScrollMax to %+v", geom.ScrollMax)
	}
	if clampPhysicalInt64(math.MaxInt64) != math.MaxInt32 || clampPhysicalInt64(math.MinInt64) != math.MinInt32 {
		t.Fatal("physical int64 clamp does not preserve both int32 bounds")
	}
}

func TestPhysCommitAxisOverflowNonFiniteAndSaturation(t *testing.T) {
	newFrame := func() physicalAxisFrame {
		f := physicalAxisFrame{local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
		for i, value := range f.local {
			f.snapped[i] = snapPhys(value)
		}
		return f
	}
	for _, rtl := range []bool{false, true} {
		f := newFrame()
		if res := commitAxisOverflow(&f, 100, math.NaN(), math.NaN(), rtl); res.qStart != 0 || res.qContentEnd != 0 {
			t.Errorf("rtl=%v NaN overflow = %d %d, want zero", rtl, res.qStart, res.qContentEnd)
		}
		// +Inf saturates instead of wrapping, and the range agrees with the
		// one PhysicalGeometry derives from the committed content end.
		end := commitAxisOverflow(&f, 100, 0, math.Inf(1), rtl).qContentEnd
		if end != math.MaxInt32 || physicalScrollMax(end, 100) != math.MaxInt32-100 {
			t.Errorf("rtl=%v +Inf overflow end=%d max=%d", rtl, end, physicalScrollMax(end, 100))
		}
		start := commitAxisOverflow(&f, 100, math.Inf(-1), 100, rtl).qStart
		if start != -math.MaxInt32 {
			t.Errorf("rtl=%v -Inf overflow start=%d, want %d", rtl, start, -math.MaxInt32)
		}
	}
	// The scroll range of a saturated content end matches physicalScrollMax at
	// a scrollport that leaves no room for the extra pixel.
	f := physicalAxisFrame{local: newAxisFrame(math.MaxInt32, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	end := commitAxisOverflow(&f, math.MaxInt32, 0, float64(math.MaxInt32)+10, false).qContentEnd
	if got := physicalScrollMax(end, math.MaxInt32); got != 0 {
		t.Errorf("saturated range = %d, want 0 (end %d)", got, end)
	}
	// Saturated BorderBox stays SSOT-consistent between commitPhysicalNode and
	// PhysicalGeometry across both int32 bounds and LTR<->RTL flips.
	for _, originX := range []float32{2147483520, -2147483648} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			tree := NewTree()
			childStyle := DefaultStyle()
			childStyle.FlexGrow, childStyle.FlexBasis = 1, Length(0)
			rootStyle := DefaultStyle()
			rootStyle.Direction = dir
			rootStyle.Size = lengthSize(200, 100)
			rootStyle.Border = edges(Length(10))
			rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			root := tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
			mustCompute(t, tree, root, definiteAvailable(200, 100), Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: originX}})
			assertZeroPhysicalScroll(t, tree, root)
			g := mustPhysicalGeometry(t, tree, root)
			if g.ContentBox.X0 < g.ScrollportBox.X0 || g.ContentBox.X1 > g.ScrollportBox.X1 ||
				g.ScrollportBox.X0 < g.PaddingBox.X0 || g.ScrollportBox.X1 > g.PaddingBox.X1 {
				t.Fatalf("origin=%v dir=%v nested boxes violated: %+v", originX, dir, g)
			}
		}
	}
	flipTree := NewTree()
	flipStyle := DefaultStyle()
	flipStyle.Size = lengthSize(300, 300)
	flipStyle.Border = edges(Length(100))
	flipRoot := flipTree.NewLeaf(flipStyle, nil)
	flipOpts := Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 2147483520}}
	mustCompute(t, flipTree, flipRoot, definiteAvailable(300, 300), flipOpts)
	before := mustPhysicalGeometry(t, flipTree, flipRoot)
	gen := flipTree.Generation()
	flipStyle.Direction = DirectionRTL
	flipTree.SetStyle(flipRoot, flipStyle)
	mustCompute(t, flipTree, flipRoot, definiteAvailable(300, 300), flipOpts)
	if !flipTree.ChangedSince(flipRoot, gen) || mustPhysicalGeometry(t, flipTree, flipRoot).PaddingBox == before.PaddingBox {
		t.Fatalf("saturated LTR->RTL flip missed change: changed=%v before=%+v after=%+v",
			flipTree.ChangedSince(flipRoot, gen), before, mustPhysicalGeometry(t, flipTree, flipRoot))
	}
}

func TestPhysCommitAxisOverflowNegativeStartTolerance(t *testing.T) {
	// A large end must not widen the tolerance of a small start.
	f := physicalAxisFrame{local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	start := commitAxisOverflow(&f, 100, -1e-7, 1e12, false).qStart
	if start != -1 {
		t.Fatalf("start=%d, want -1: the start tolerance must not follow the end magnitude", start)
	}
}

func TestPhysCommitAxisOverflowNegativeEndIsNotFloored(t *testing.T) {
	f := physicalAxisFrame{local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	if end := commitAxisOverflow(&f, 100, -50, -20, false).qContentEnd; end != -20 {
		t.Fatalf("content end before the origin = %d, want -20", end)
	}
	// A non-negative overflow end whose pixel lands behind a canonical origin
	// pixel is floored at zero, not committed as negative content.
	f.snapped[framePaddingStart] = 3
	if end := commitAxisOverflow(&f, 97, 0, 1e-3, false).qContentEnd; end != 0 {
		t.Fatalf("non-negative overflow end committed as %d, want 0", end)
	}
}

func TestPhysChildFrameSubULPInsetsStayNested(t *testing.T) {
	parent := physicalAxisFrame{origin: 0.49999999999, local: newAxisFrame(1000, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range parent.local {
		parent.snapped[i] = snapPhys(parent.origin + value)
	}
	tiny := math.SmallestNonzeroFloat64
	// The canonical snapped edges are one pixel off the ones the tiny insets
	// would round to, which is how an inner edge could cross an outer one.
	edges := line[float64]{start: 0, end: 100}
	snapped := line[float64]{start: 1, end: 99}
	c := parent.childFrame(edges, snapped, 100, line[float64]{}, line[float64]{start: tiny, end: tiny}, line[float64]{start: tiny, end: tiny})
	if c.snapped[frameScrollportStart] < c.snapped[framePaddingStart] || c.snapped[frameScrollportEnd] > c.snapped[framePaddingEnd] {
		t.Errorf("scrollport %v..%v escapes padding %v..%v", c.snapped[frameScrollportStart], c.snapped[frameScrollportEnd], c.snapped[framePaddingStart], c.snapped[framePaddingEnd])
	}
	if c.snapped[frameContentStart] < c.snapped[frameScrollportStart] || c.snapped[frameContentEnd] > c.snapped[frameScrollportEnd] {
		t.Errorf("content %v..%v escapes scrollport %v..%v", c.snapped[frameContentStart], c.snapped[frameContentEnd], c.snapped[frameScrollportStart], c.snapped[frameScrollportEnd])
	}
	// Two-level tiny-inset chain can reverse a child's snapped border edges;
	// commitPhysicalNode must still clamp BorderBox monotonically.
	outer := parent.childFrame(line[float64]{start: 0, end: tiny}, line[float64]{start: 1, end: 1}, tiny, line[float64]{}, line[float64]{}, line[float64]{start: tiny, end: tiny})
	innerAxis := outer.childFrame(line[float64]{start: outer.local[frameContentStart], end: outer.local[frameContentEnd]},
		line[float64]{start: outer.snapped[frameContentStart], end: outer.snapped[frameContentEnd]}, 0, line[float64]{}, line[float64]{}, line[float64]{})
	innerFrame := physicalFrame{x: innerAxis, y: innerAxis}
	for _, rtl := range []bool{false, true} {
		g, _ := commitPhysicalNode(&nodeLayout64{}, &innerFrame, Rect[int32]{}, rtl, 1, 1)
		if g.borderBox.X0 > g.borderBox.X1 || g.borderBox.Y0 > g.borderBox.Y1 {
			t.Errorf("rtl=%v reversed borderBox: %+v", rtl, g.borderBox)
		}
	}
}

func newDirectionFlipScroller(direction Direction) (*Tree, NodeID) {
	tree := NewTree()
	style := DefaultStyle()
	style.Direction = direction
	style.Size = lengthSize(100, 50)
	style.Border = edges(Length(2))
	style.Padding = edges(Length(3))
	style.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	style.ScrollbarWidth = 15
	root := tree.NewLeaf(style, nil)
	return tree, root
}

func TestPhysGeometryDirectionOnlyFlipCommits(t *testing.T) {
	opts := Options{RoundingScale: 1.5, RoundingOrigin: Point[float32]{X: 0.3}}
	for _, from := range []Direction{DirectionLTR, DirectionRTL} {
		to := DirectionRTL
		if from == DirectionRTL {
			to = DirectionLTR
		}
		t.Run(fmt.Sprintf("from=%v", from), func(t *testing.T) {
			tree, root := newDirectionFlipScroller(from)
			mustCompute(t, tree, root, definiteAvailable(100, 50), opts)
			gen := tree.Generation()
			before := mustPhysicalGeometry(t, tree, root)

			style := tree.nodes[root].style
			style.Direction = to
			tree.SetStyle(root, style)
			// A style change alone commits nothing.
			if got := mustPhysicalGeometry(t, tree, root); got != before {
				t.Fatalf("SetStyle without Compute changed PhysicalGeometry:\nbefore=%+v\nafter=%+v", before, got)
			}
			mustCompute(t, tree, root, definiteAvailable(100, 50), opts)

			coldTree, coldRoot := newDirectionFlipScroller(to)
			mustCompute(t, coldTree, coldRoot, definiteAvailable(100, 50), opts)
			got, want := mustPhysicalGeometry(t, tree, root), mustPhysicalGeometry(t, coldTree, coldRoot)
			if got != want {
				t.Fatalf("flipped geometry differs from a cold start:\nflipped=%+v\ncold=%+v", got, want)
			}
			if got == before {
				t.Fatalf("direction flip left PhysicalGeometry untouched: %+v", got)
			}
			if !tree.ChangedSince(root, gen) {
				t.Fatal("ChangedSince = false after a direction-only flip")
			}
			if got, want := tree.Layout(root), coldTree.Layout(coldRoot); got != want {
				t.Fatalf("flipped Layout differs from a cold start:\nflipped=%+v\ncold=%+v", got, want)
			}
		})
	}
}

func TestPhysGeometryDirectionFlipPropagatesToChildren(t *testing.T) {
	opts := Options{RoundingScale: 1.5}
	build := func(direction Direction) (*Tree, NodeID, NodeID) {
		tree := NewTree()
		childStyle := DefaultStyle()
		childStyle.Size = lengthSize(30, 10)
		childStyle.FlexShrink = 0
		child := tree.NewLeaf(childStyle, nil)
		style := DefaultStyle()
		style.Direction = direction
		style.Size = lengthSize(100, 50)
		style.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
		style.ScrollbarWidth = 15
		root := tree.NewNode(style, child)
		return tree, root, child
	}
	tree, root, child := build(DirectionLTR)
	mustCompute(t, tree, root, definiteAvailable(100, 50), opts)
	style := tree.nodes[root].style
	style.Direction = DirectionRTL
	tree.SetStyle(root, style)
	mustCompute(t, tree, root, definiteAvailable(100, 50), opts)
	cold, coldRoot, coldChild := build(DirectionRTL)
	mustCompute(t, cold, coldRoot, definiteAvailable(100, 50), opts)
	if got, want := mustPhysicalGeometry(t, tree, child), mustPhysicalGeometry(t, cold, coldChild); got != want {
		t.Fatalf("child geometry after parent flip:\nflipped=%+v\ncold=%+v", got, want)
	}
	if got, want := mustPhysicalGeometry(t, tree, root), mustPhysicalGeometry(t, cold, coldRoot); got != want {
		t.Fatalf("root geometry after flip:\nflipped=%+v\ncold=%+v", got, want)
	}
}

func TestPhysGeometryHiddenAbsoluteRootIsEmpty(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		t.Run(fmt.Sprintf("dir=%v", direction), func(t *testing.T) {
			tree := NewTree()
			style := DefaultStyle()
			style.Display = DisplayNone
			style.Position = PositionAbsolute
			style.Direction = direction
			style.Size = lengthSize(40, 20)
			style.Border = edges(Length(2))
			style.Padding = edges(Length(3))
			style.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			style.ScrollbarWidth = 15
			root := tree.NewNode(style)
			mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: 2})
			if got := tree.Layout(root); got != (Layout{}) {
				t.Fatalf("hidden absolute root Layout = %+v, want zero", got)
			}
			if got, ok := tree.PhysicalBorder(root); !ok || got != (Rect[int32]{}) {
				t.Fatalf("hidden absolute root PhysicalBorder = (%+v, %v), want zero", got, ok)
			}
			if got := mustPhysicalGeometry(t, tree, root); got != (PhysicalGeometry{Scale: 2}) {
				t.Fatalf("hidden absolute root PhysicalGeometry = %+v, want zero boxes", got)
			}
			if n := tree.nodes[root]; n.unrounded != (nodeLayout64{}) || tree.physEnd(root) != (Point[float64]{}) {
				t.Fatalf("hidden absolute root stored %+v end %+v", n.unrounded, tree.physEnd(root))
			}
		})
	}
}

func TestPhysGeometryOOFDisplayNoneStoresNothing(t *testing.T) {
	tree := NewTree()
	hiddenStyle := DefaultStyle()
	hiddenStyle.Display = DisplayNone
	hiddenStyle.Position = PositionAbsolute
	hiddenStyle.Size = lengthSize(10, 10)
	hiddenStyle.Border = edges(Length(1))
	hidden := tree.NewLeaf(hiddenStyle, nil)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(50, 50)
	root := tree.NewNode(rootStyle, hidden)
	mustCompute(t, tree, root, definiteAvailable(50, 50), Options{RoundingScale: 1})
	candidate := oofCandidate{node: hidden}
	area := newOOFPositioningArea(Size[float64]{Width: 50, Height: 50}, &boxFrame{})
	l, end := tree.layoutOOFBox(candidate, area, DirectionLTR, Point[Overflow]{}, nil)
	if l != (nodeLayout64{}) || end != (Point[float64]{}) || tree.nodes[hidden].unrounded != (nodeLayout64{}) || tree.physEnd(hidden) != (Point[float64]{}) {
		t.Fatalf("hidden OOF box layout %+v end %+v stored %+v", l, end, tree.nodes[hidden].unrounded)
	}
}

// An exact-fit row of many equal grow items must not gain a phantom pixel of
// scroll range from a nested visible container whose span is a few ULP short
// of its own size.
func TestPhysGeometryExactFitNestedVisibleContainerNoScroll(t *testing.T) {
	const items = 111
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		t.Run(fmt.Sprintf("dir=%v", direction), func(t *testing.T) {
			tree := NewTree()
			itemStyle := DefaultStyle()
			itemStyle.FlexGrow, itemStyle.FlexBasis = 1, Length(0)
			var kids []NodeID
			for i := range items {
				if i != items-1 {
					kids = append(kids, tree.NewLeaf(itemStyle, nil))
					continue
				}
				inner := DefaultStyle()
				inner.FlexGrow = 1
				kids = append(kids, tree.NewNode(itemStyle, tree.NewLeaf(inner, nil)))
			}
			rowStyle := DefaultStyle()
			rowStyle.Direction = direction
			rowStyle.Size = lengthSize(100, 40)
			rowStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			row := tree.NewNode(rowStyle, kids...)
			mustCompute(t, tree, row, definiteAvailable(100, 40), Options{RoundingScale: 1})
			assertZeroPhysicalScroll(t, tree, row)
		})
	}
}

func TestPhysScrollableOverflowContributionUsesNodeSize(t *testing.T) {
	// The span is one ULP short of the node's size; the node's own overflow
	// reaches exactly its far border edge and must not extend the canonical end.
	size := Size[float64]{Width: 100, Height: 40}
	spanY := line[float64]{start: 0, end: math.Nextafter(40, 0)}
	frame := newBoxFrame(Size[float64]{Width: 100, Height: 40}, Rect[float64]{}, Rect[float64]{}, Rect[float64]{})
	borders := []struct {
		name   string
		border Rect[float64]
	}{
		{name: "zero_border", border: Rect[float64]{}},
		{name: "asymmetric_border", border: Rect[float64]{Left: 2, Right: 5, Top: 3, Bottom: 7}},
	}
	for _, b := range borders {
		for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
			spanX := line[float64]{start: 0, end: math.Nextafter(100, 0)}
			wantRight := spanX.end
			if parentDir.isRTL() {
				// Anchor at the RTL scroll origin (framePaddingEnd = 100) with
				// span 1 ULP short of size.Width so locationX = 0 and canonicalEnd.X < size.Width.
				spanX = line[float64]{start: 100 - math.Nextafter(100, 0), end: 100}
				wantRight = frame.x[framePaddingEnd] - spanX.start
			}
			for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
				startBorder := b.border.Left
				if childDir.isRTL() {
					startBorder = b.border.Right
				}
				// Padding-origin overflow that lands exactly on the child's far border edges.
				ov := Rect[float64]{
					Right:  size.Width - startBorder,
					Bottom: size.Height - b.border.Top,
				}
				got := computeScrollableOverflowContribution(spanX, spanY, size, b.border, ov, Point[Overflow]{}, true, parentDir, childDir, &frame)
				if got.Right != wantRight || got.Bottom != spanY.end {
					t.Errorf("%s parent=%v child=%v contribution = (%v, %v), want canonical end (%v, %v)",
						b.name, parentDir, childDir, got.Right, got.Bottom, wantRight, spanY.end)
				}
			}
		}
	}
}

// exactFitMeasuredStyle is a fixed-size scroll container whose content
// allowance (100.1 - 3.2 - 7.4) is not exactly representable, so the float32
// available space handed to a measure function rounds above its float64 value.
func exactFitMeasuredStyle(direction Direction, overflow Point[Overflow]) Style {
	style := DefaultStyle()
	style.Direction = direction
	style.Size = lengthSize(100.1, 100.1)
	style.Padding = Rect[Dimension]{Left: Length(3.2), Right: Length(7.4), Top: Length(3.2), Bottom: Length(7.4)}
	style.Overflow = overflow
	return style
}

// echoAvailable measures a leaf as exactly the space it is offered.
func echoAvailable(bump func(float32) float32) MeasureFunc {
	return func(_ Size[float32], available Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: bump(available.Width.Value), Height: bump(available.Height.Value)}
	}
}

func TestPhysGeometryExactFitMeasuredLeafNoPhantomScroll(t *testing.T) {
	overflows := map[string]Point[Overflow]{
		"x":    {X: OverflowScroll},
		"y":    {Y: OverflowScroll},
		"both": {X: OverflowScroll, Y: OverflowScroll},
	}
	for name, overflow := range overflows {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			for _, scale := range []float32{1, 1.25, 1.5} {
				t.Run(fmt.Sprintf("%s/dir=%v/scale=%v", name, direction, scale), func(t *testing.T) {
					tree := NewTree()
					root := tree.NewLeaf(exactFitMeasuredStyle(direction, overflow), echoAvailable(func(v float32) float32 { return v }))
					mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: scale})
					assertZeroPhysicalScroll(t, tree, root)
				})
			}
		}
	}
}

func TestPhysGeometryGenuineMeasuredLeafOverflowIsKept(t *testing.T) {
	bump := echoAvailable(func(v float32) float32 { return math.Nextafter32(v, float32(math.Inf(1))) })
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		t.Run(fmt.Sprintf("dir=%v", direction), func(t *testing.T) {
			tree := NewTree()
			root := tree.NewLeaf(exactFitMeasuredStyle(direction, Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}), bump)
			mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
			geom := mustPhysicalGeometry(t, tree, root)
			if geom.ScrollMax.X < 1 || geom.ScrollMax.Y < 1 {
				t.Fatalf("one float32 ulp of real overflow was snapped away: ScrollMax=%+v", geom.ScrollMax)
			}
		})
	}
}

// An exact-fit visible measured child must not bubble its float32 rounding
// error into a scrolling parent.
func TestPhysGeometryExactFitVisibleMeasuredChildNoParentScroll(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, scale := range []float32{1, 1.25} {
			t.Run(fmt.Sprintf("dir=%v/scale=%v", direction, scale), func(t *testing.T) {
				tree := NewTree()
				childStyle := DefaultStyle()
				childStyle.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
				child := tree.NewLeaf(childStyle, echoAvailable(func(v float32) float32 { return v }))
				parentStyle := exactFitMeasuredStyle(direction, Point[Overflow]{X: OverflowScroll, Y: OverflowScroll})
				parent := tree.NewNode(parentStyle, child)
				mustCompute(t, tree, parent, definiteAvailable(200, 200), Options{RoundingScale: scale})
				assertZeroPhysicalScroll(t, tree, parent)
			})
		}
	}
}

func TestLeafOverflowEnd(t *testing.T) {
	const start, extent = 3.0, 1000.0
	negZero := math.Copysign(0, -1)
	tests := []struct {
		name                         string
		start, measured, span, scale float64
		hasLeaf, exactAutoFit        bool
		want                         float64
	}{
		{"no leaf", start, 89.5, 89.5, 1, false, false, start + 89.5},
		{"negative span", start, 5, -1, 1, true, false, start + 5},
		{"infinite measured", start, math.Inf(1), 10, 1, true, false, start + math.Inf(1)},
		{"infinite span", start, 10, math.Inf(1), 1, true, false, start + 10},
		{"equal positive", start, 89.5, 89.5, 1, true, false, extent},
		{"zero span canonicalizes +0.0", negZero, 0, 0, 1, true, false, extent},
		{"zero span preserves -0.0 signbit", negZero, negZero, 0, 1, true, false, negZero},
		{"non-positive measured", start, 0, 5, 1, true, false, start},
		{"exact auto fit", start, 1e-8, 0, 1, true, true, extent},
		{"float32 match", start, 89.5, 89.499998331, 1, true, false, extent},
		{"float32 match scaled", start, 89.5 * 1.25, 89.499998331 * 1.25, 1.25, true, false, extent},
		{"real overflow", start, float64(math.Nextafter32(89.5, 100)), 89.499998331, 1, true, false, start + float64(math.Nextafter32(89.5, 100))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := leafOverflowEnd(tt.start, tt.measured, tt.span, extent, tt.scale, tt.hasLeaf, tt.exactAutoFit)
			if !f64BitEq(got, tt.want) {
				t.Fatalf("leafOverflowEnd = %v (0x%016x), want %v (0x%016x)", got, math.Float64bits(got), tt.want, math.Float64bits(tt.want))
			}
		})
	}
}

func TestPhysGeometryChangedSinceScaleOnlyChange(t *testing.T) {
	tree := NewTree()
	style := DefaultStyle()
	style.Size = lengthSize(0, 0)
	root := tree.NewNode(style)
	mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 1})
	generation := tree.Generation()
	mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 2})
	if !tree.ChangedSince(root, generation) {
		t.Fatal("ChangedSince missed a scale-only change")
	}
	if got := mustPhysicalGeometry(t, tree, root).Scale; got != 2 {
		t.Fatalf("PhysicalGeometry.Scale = %v, want 2", got)
	}
	generation = tree.Generation()
	mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 2})
	if tree.ChangedSince(root, generation) {
		t.Fatal("ChangedSince reported a change at an unchanged scale")
	}
}

func TestPhysCommitAxisOverflowPositiveStartIsNotNegative(t *testing.T) {
	f := physicalAxisFrame{local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	// A positive overflow start whose pixel lands behind a canonical origin
	// pixel is floored at zero, like the end.
	f.snapped[framePaddingStart] = 3
	if start := commitAxisOverflow(&f, 97, 1e-3, 50, false).qStart; start != 0 {
		t.Fatalf("start=%d, want 0", start)
	}
}

func midpointPaddedStyle(width, pLeft, pRight float32, dir Direction) Style {
	style := DefaultStyle()
	style.Direction = dir
	style.Size = lengthSize(width, width)
	style.Padding = Rect[Dimension]{
		Left: Percent(pLeft), Right: Percent(pRight),
		Top: Percent(pLeft), Bottom: Percent(pRight),
	}
	style.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
	return style
}

func TestPhysGeometryFloat32MidpointLeafOverflow(t *testing.T) {
	exact := echoAvailable(func(v float32) float32 { return v })
	plusULP := echoAvailable(func(v float32) float32 { return math.Nextafter32(v, float32(math.Inf(1))) })
	cases := []struct {
		name          string
		width         float32
		pLeft, pRight float32
		scales        []float32
	}{
		{
			name:   "r2_p1_forward_midpoint",
			width:  1607,
			pLeft:  33.3,
			pRight: 65.69969,
			scales: []float32{1, 1.25, 1.5},
		},
		{
			name:   "reverse_midpoint",
			width:  1603,
			pLeft:  33.3,
			pRight: 65.69873809814453,
			scales: []float32{1},
		},
	}
	for _, tc := range cases {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, scale := range tc.scales {
				t.Run(fmt.Sprintf("%s/dir=%v/scale=%v", tc.name, dir, scale), func(t *testing.T) {
					avail := definiteAvailable(tc.width, tc.width)
					opts := Options{RoundingScale: scale}

					tree := NewTree()
					root := tree.NewLeaf(midpointPaddedStyle(tc.width, tc.pLeft, tc.pRight, dir), exact)
					mustCompute(t, tree, root, avail, opts)
					assertZeroPhysicalScroll(t, tree, root)

					overTree := NewTree()
					overRoot := overTree.NewLeaf(midpointPaddedStyle(tc.width, tc.pLeft, tc.pRight, dir), plusULP)
					mustCompute(t, overTree, overRoot, avail, opts)
					geom := mustPhysicalGeometry(t, overTree, overRoot)
					if geom.ScrollMax.X < 1 || geom.ScrollMax.Y < 1 {
						t.Fatalf("genuine +1 ULP_f32 overflow was swallowed: ScrollMax=%+v geom=%+v", geom.ScrollMax, geom)
					}
				})
			}
		}
	}
}

func TestPhysGeometrySignedZeroLeafZeroSpan(t *testing.T) {
	negZero64 := math.Copysign(0, -1)
	negZero32 := float32(negZero64)
	negZero64Bits := math.Float64bits(negZero64)
	for _, scale := range []float32{0, 1} {
		for _, ovMode := range []Overflow{OverflowVisible, OverflowHidden, OverflowScroll} {
			for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
				t.Run(fmt.Sprintf("scale=%v/ov=%v/dir=%v", scale, ovMode, dir), func(t *testing.T) {
					tree := NewTree()
					style := DefaultStyle()
					style.Direction = dir
					style.Size = lengthSize(0, 0)
					style.Padding = edges(Length(negZero32))
					style.Overflow = Point[Overflow]{X: ovMode, Y: ovMode}
					root := tree.NewLeaf(style, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
						return Size[float32]{Width: negZero32, Height: negZero32}
					}))
					mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: scale})

					ov := tree.nodes[root].unrounded.scrollableOverflowRect
					if got := math.Float64bits(ov.Right); got != negZero64Bits {
						t.Fatalf("unrounded overflow.Right bits = 0x%016x, want 0x%016x", got, negZero64Bits)
					}
					if got := math.Float64bits(ov.Bottom); got != negZero64Bits {
						t.Fatalf("unrounded overflow.Bottom bits = 0x%016x, want 0x%016x", got, negZero64Bits)
					}
					layout := tree.Layout(root)
					sw, sh := layout.ScrollWidth(), layout.ScrollHeight()
					if sw != 0 || sh != 0 || math.Signbit(float64(sw)) || math.Signbit(float64(sh)) {
						t.Fatalf("logical scroll = %v x %v (bits 0x%08x x 0x%08x), want exact +0.0",
							sw, sh, math.Float32bits(sw), math.Float32bits(sh))
					}
					if scale > 0 {
						assertZeroPhysicalScroll(t, tree, root)
					}
				})
			}
		}
	}
	// runModeComputeSize with known = -0.0 must canonicalize measureKnown to +0.0.
	var gotKnownW, gotKnownH float32
	tree := NewTree()
	id := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
		if !math.IsNaN(float64(known.Width)) {
			gotKnownW = known.Width
		}
		if !math.IsNaN(float64(known.Height)) {
			gotKnownH = known.Height
		}
		return Size[float32]{}
	}))
	tree.computeLeafLayout(id, &tree.nodes[id], layoutInput{
		runMode: runModeComputeSize, sizingMode: sizingModeInherentSize, axis: requestedAxisVertical,
		knownDimensions: Size[optF64]{Width: some(negZero64), Height: none},
		availableSpace:  Size[availableSpace64]{Width: definite64(0), Height: maxContent64()},
	})
	tree.computeLeafLayout(id, &tree.nodes[id], layoutInput{
		runMode: runModeComputeSize, sizingMode: sizingModeInherentSize, axis: requestedAxisHorizontal,
		knownDimensions: Size[optF64]{Width: none, Height: some(negZero64)},
		availableSpace:  Size[availableSpace64]{Width: maxContent64(), Height: definite64(0)},
	})
	if gotKnownW != 0 || math.Signbit(float64(gotKnownW)) || gotKnownH != 0 || math.Signbit(float64(gotKnownH)) {
		t.Fatalf("computeLeafLayout measureKnown = (%v, %v), want (+0.0, +0.0)", gotKnownW, gotKnownH)
	}
}

type baselineWidthProbeLeaf struct {
	measureAvailW  []float32
	baselineWidth  []float32
	baselineHeight []float32
}

func (l *baselineWidthProbeLeaf) Measure(_ Size[float32], available Size[AvailableSpace]) Size[float32] {
	if available.Width.Kind == AvailableDefinite {
		l.measureAvailW = append(l.measureAvailW, available.Width.Value)
		return Size[float32]{Width: available.Width.Value, Height: 20}
	}
	return Size[float32]{Width: 10, Height: 20}
}

func (l *baselineWidthProbeLeaf) Baselines(content Size[float32]) LeafBaselines {
	l.baselineWidth = append(l.baselineWidth, content.Width)
	l.baselineHeight = append(l.baselineHeight, content.Height)
	return LeafBaselines{First: content.Height * 0.75, HasFirst: true}
}

func TestPhysGeometryLeafBaselinesWidthAgreement(t *testing.T) {
	for _, viaBaselineMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("runModeBaseline=%v", viaBaselineMode), func(t *testing.T) {
			tree := NewTree()
			probe := &baselineWidthProbeLeaf{}
			leafStyle := DefaultStyle()
			leafStyle.Size = lengthSize(1607, 40)
			leafStyle.Padding.Left = Percent(33.3)
			leafStyle.Padding.Right = Percent(65.69969)
			leaf := tree.NewLeaf(leafStyle, probe)

			var root NodeID
			if viaBaselineMode {
				// Wrap an auto-height AlignItemsBaseline row inside an outer
				// column so the row probes its children in runModeBaseline
				// (covering both leaf != nil and leaf == nil branches).
				spacerStyle := DefaultStyle()
				spacerStyle.Size = lengthSize(10, 20)
				spacer := tree.NewLeaf(spacerStyle, nil)
				rowStyle := DefaultStyle()
				rowStyle.Size.Width = Length(1607)
				rowStyle.AlignItems = AlignItemsBaseline
				row := tree.NewNode(rowStyle, spacer, leaf)
				colStyle := DefaultStyle()
				colStyle.FlexDirection = FlexDirectionColumn
				colStyle.AlignItems = AlignItemsFlexStart
				colStyle.Size = lengthSize(1607, 100)
				root = tree.NewNode(colStyle, row)
			} else {
				parentStyle := DefaultStyle()
				parentStyle.Size = lengthSize(1607, 100)
				root = tree.NewNode(parentStyle, leaf)
			}
			mustCompute(t, tree, root, definiteAvailable(1607, 100), Options{RoundingScale: 1})

			if len(probe.measureAvailW) == 0 || len(probe.baselineWidth) == 0 {
				t.Fatalf("expected Measure and Baselines calls, got measure=%d baseline=%d", len(probe.measureAvailW), len(probe.baselineWidth))
			}
			wantBits := math.Float32bits(probe.measureAvailW[len(probe.measureAvailW)-1])
			for i, bw := range probe.baselineWidth {
				if gotBits := math.Float32bits(bw); gotBits != wantBits {
					t.Fatalf("Baselines[%d] contentSize.Width = %g (0x%08x), want Measure available.Width %g (0x%08x)",
						i, bw, gotBits, probe.measureAvailW[len(probe.measureAvailW)-1], wantBits)
				}
			}
		})
	}
}

func TestPhysGeometryAutoMaxContentExactFitAndMaxSize(t *testing.T) {
	const parentDim = float32(1 << 28) // exact in float32 and float64
	const tinyMeasured = float32(1e-8) // sub-0.5 ULP of 0.5*parentDim, rounds away in float64 addition

	t.Run("exact_auto_fit_large_padding_cancellation", func(t *testing.T) {
		tree := NewTree()
		childStyle := DefaultStyle()
		childStyle.FlexShrink = 0
		childStyle.Padding = Rect[Dimension]{
			Left: Percent(25), Right: Percent(25),
			Top: Percent(25), Bottom: Percent(25),
		}
		childStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
		child := tree.NewLeaf(childStyle, fixedMeasure(tinyMeasured, tinyMeasured))

		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(parentDim, parentDim)
		rootStyle.AlignItems = AlignItemsFlexStart
		root := tree.NewNode(rootStyle, child)
		mustCompute(t, tree, root, definiteAvailable(parentDim, parentDim), Options{RoundingScale: 1})

		assertZeroPhysicalScroll(t, tree, child)
		frame := newBoxFrame(
			tree.nodes[child].unrounded.size,
			Rect[float64]{}, Rect[float64]{},
			tree.nodes[child].unrounded.padding,
		)
		wantRight := frame.x[frameScrollportEnd] - frame.x[framePaddingStart]
		wantBottom := frame.y[frameScrollportEnd] - frame.y[framePaddingStart]
		ov := tree.nodes[child].unrounded.scrollableOverflowRect
		if ov.Right != wantRight || ov.Bottom != wantBottom {
			t.Fatalf("unrounded overflow = (%v, %v), want canonical scrollport extent (%v, %v)",
				ov.Right, ov.Bottom, wantRight, wantBottom)
		}
	})

	t.Run("max_size_truncation_preserves_real_overflow", func(t *testing.T) {
		tree := NewTree()
		childStyle := DefaultStyle()
		childStyle.FlexShrink = 0
		childStyle.Padding = Rect[Dimension]{
			Left: Percent(25), Right: Percent(25),
			Top: Percent(25), Bottom: Percent(25),
		}
		// 50% of parentDim is 1<<27; cap outer size to 1<<27 + 4 while measured is 12.
		childStyle.MaxSize = lengthSize(float32(1<<27)+4, float32(1<<27)+4)
		childStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
		child := tree.NewLeaf(childStyle, fixedMeasure(12, 12))

		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(parentDim, parentDim)
		rootStyle.AlignItems = AlignItemsFlexStart
		root := tree.NewNode(rootStyle, child)
		mustCompute(t, tree, root, definiteAvailable(parentDim, parentDim), Options{RoundingScale: 1})

		geom := mustPhysicalGeometry(t, tree, child)
		if geom.ScrollMax.X < 1 || geom.ScrollMax.Y < 1 {
			t.Fatalf("MaxSize-truncated overflow was lost: ScrollMax=%+v geom=%+v", geom.ScrollMax, geom)
		}
	})
}

type matrixSizingLeaf struct {
	sizing  LeafSizing
	measure func(Size[float32], Size[AvailableSpace]) Size[float32]
}

func (l *matrixSizingLeaf) Sizing() LeafSizing { return l.sizing }
func (l *matrixSizingLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	return l.measure(known, available)
}
func (*matrixSizingLeaf) Baselines(Size[float32]) LeafBaselines { return LeafBaselines{} }

func TestPhysGeometryLeafAgreementMatrix(t *testing.T) {
	exact := func(v float32) float32 { return v }
	plusULP := func(v float32) float32 { return math.Nextafter32(v, float32(math.Inf(1))) }

	t.Run("content_box_border_gutter_padding_aspect_minmax", func(t *testing.T) {
		type variant struct {
			name   string
			style  func(Direction) Style
			avail  Size[AvailableSpace]
			checkY bool
		}
		variants := []variant{
			{
				name: "content_box_with_border_gutter_padding",
				style: func(dir Direction) Style {
					s := DefaultStyle()
					s.Direction = dir
					s.BoxSizing = ContentBox
					s.Size = lengthSize(16.07, 16.07)
					s.Border = edges(Length(1))
					s.Padding = Rect[Dimension]{
						Left: Percent(33.3), Right: Percent(65.69969),
						Top: Percent(33.3), Bottom: Percent(65.69969),
					}
					s.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					s.ScrollbarWidth = 15
					return s
				},
				avail:  definiteAvailable(1607, 1607),
				checkY: true,
			},
			{
				name: "border_gutter_padding_border_box",
				style: func(dir Direction) Style {
					s := DefaultStyle()
					s.Direction = dir
					s.Size = lengthSize(1607, 1607)
					s.Border = edges(Length(1))
					s.Padding = Rect[Dimension]{
						Left: Percent(33.3), Right: Percent(64.5),
						Top: Percent(33.3), Bottom: Percent(64.5),
					}
					s.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					s.ScrollbarWidth = 15
					return s
				},
				avail:  definiteAvailable(1607, 1607),
				checkY: true,
			},
			{
				name: "aspect_ratio",
				style: func(dir Direction) Style {
					s := DefaultStyle()
					s.Direction = dir
					s.Size = Size[Dimension]{Width: Length(1607), Height: Auto()}
					s.AspectRatio = 1
					s.Border = edges(Length(1))
					s.Padding = Rect[Dimension]{
						Left: Percent(33.3), Right: Percent(64.5),
						Top: Percent(33.3), Bottom: Percent(64.5),
					}
					s.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					s.ScrollbarWidth = 15
					return s
				},
				avail:  definiteAvailable(1607, 1607),
				checkY: true,
			},
			{
				name: "min_size_clamp",
				style: func(dir Direction) Style {
					s := DefaultStyle()
					s.Direction = dir
					s.Size = lengthSize(100, 100)
					s.MinSize = lengthSize(1607, 1607)
					s.Padding = Rect[Dimension]{
						Left: Percent(33.3), Right: Percent(65.69969),
						Top: Percent(33.3), Bottom: Percent(65.69969),
					}
					s.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					return s
				},
				avail:  definiteAvailable(1607, 1607),
				checkY: true,
			},
			{
				name: "max_size_clamp",
				style: func(dir Direction) Style {
					s := DefaultStyle()
					s.Direction = dir
					s.Size = lengthSize(2000, 2000)
					s.MaxSize = lengthSize(1607, 1607)
					s.Padding = Rect[Dimension]{
						Left: Percent(33.3), Right: Percent(65.69969),
						Top: Percent(33.3), Bottom: Percent(65.69969),
					}
					s.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					return s
				},
				avail:  definiteAvailable(1607, 1607),
				checkY: true,
			},
		}
		for _, v := range variants {
			for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
				for _, scale := range []float32{1, 1.25} {
					t.Run(fmt.Sprintf("%s/dir=%v/scale=%v", v.name, dir, scale), func(t *testing.T) {
						opts := Options{RoundingScale: scale}

						tree := NewTree()
						root := tree.NewLeaf(v.style(dir), echoAvailable(exact))
						mustCompute(t, tree, root, v.avail, opts)
						assertZeroPhysicalScroll(t, tree, root)

						overTree := NewTree()
						overRoot := overTree.NewLeaf(v.style(dir), echoAvailable(plusULP))
						mustCompute(t, overTree, overRoot, v.avail, opts)
						geom := mustPhysicalGeometry(t, overTree, overRoot)
						if geom.ScrollMax.X < 1 || (v.checkY && geom.ScrollMax.Y < 1) {
							t.Fatalf("+1 ULP_f32 overflow was lost: ScrollMax=%+v geom=%+v", geom.ScrollMax, geom)
						}
					})
				}
			}
		}
	})

	t.Run("sizing_leaf_height_for_width_and_constant", func(t *testing.T) {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			// Compute the exact logical content span for the midpoint box so
			// LeafSizingConstant can target exact-fit and +1 ULP_f32.
			style := midpointPaddedStyle(1607, 33.3, 65.69969, dir)
			padding := resolveRectOrZero(style.Padding, some(1607), 1)
			exactSpan := float32(newAxisFrame(1607, line[float64]{}, line[float64]{}, horizontalEdges(padding)).contentSpan())

			for _, sizing := range []LeafSizing{LeafSizingHeightForWidth, LeafSizingConstant} {
				t.Run(fmt.Sprintf("sizing=%v/dir=%v", sizing, dir), func(t *testing.T) {
					makeLeaf := func(bump func(float32) float32) Leaf {
						return &matrixSizingLeaf{
							sizing: sizing,
							measure: func(_ Size[float32], available Size[AvailableSpace]) Size[float32] {
								w := exactSpan
								if sizing == LeafSizingHeightForWidth && available.Width.Kind == AvailableDefinite {
									w = available.Width.Value
								}
								return Size[float32]{Width: bump(w), Height: bump(exactSpan)}
							},
						}
					}
					tree := NewTree()
					root := tree.NewLeaf(style, makeLeaf(exact))
					mustCompute(t, tree, root, definiteAvailable(1607, 1607), Options{RoundingScale: 1})
					assertZeroPhysicalScroll(t, tree, root)

					overTree := NewTree()
					overRoot := overTree.NewLeaf(style, makeLeaf(plusULP))
					mustCompute(t, overTree, overRoot, definiteAvailable(1607, 1607), Options{RoundingScale: 1})
					geom := mustPhysicalGeometry(t, overTree, overRoot)
					if geom.ScrollMax.X < 1 || geom.ScrollMax.Y < 1 {
						t.Fatalf("sizing=%v +1 ULP_f32 overflow was lost: ScrollMax=%+v", sizing, geom.ScrollMax)
					}
				})
			}
		}
	})

	t.Run("compute_size_measure_known_matches_perform_layout_available", func(t *testing.T) {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, scale := range []float32{1, 1.25} {
				t.Run(fmt.Sprintf("dir=%v/scale=%v", dir, scale), func(t *testing.T) {
					style := DefaultStyle()
					style.Direction = dir
					style.Border = edges(Length(1))
					style.Padding = Rect[Dimension]{
						Left: Percent(33.3), Right: Percent(64.5),
						Top: Percent(33.3), Bottom: Percent(64.5),
					}
					style.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					style.ScrollbarWidth = 15

					var gotKnownW, gotKnownH float32
					var gotAvailW, gotAvailH float32
					var sawKnownW, sawKnownH, sawAvail bool

					leaf := MeasureFunc(func(known Size[float32], available Size[AvailableSpace]) Size[float32] {
						if !math.IsNaN(float64(known.Width)) {
							gotKnownW = known.Width
							sawKnownW = true
						}
						if !math.IsNaN(float64(known.Height)) {
							gotKnownH = known.Height
							sawKnownH = true
						}
						if math.IsNaN(float64(known.Width)) && math.IsNaN(float64(known.Height)) &&
							available.Width.Kind == AvailableDefinite && available.Height.Kind == AvailableDefinite {
							gotAvailW = available.Width.Value
							gotAvailH = available.Height.Value
							sawAvail = true
						}
						return Size[float32]{Width: 10, Height: 10}
					})

					tree := NewTree()
					id := tree.NewLeaf(style, leaf)
					tree.activeRoundingScale = scale
					effScale := tree.effScale()
					dim := 1607 * effScale
					parent := Size[optF64]{Width: some(dim), Height: some(dim)}

					// ComputeSize with known Width only (Height is None -> must remain NaN!).
					tree.computeLeafLayout(id, &tree.nodes[id], layoutInput{
						runMode:         runModeComputeSize,
						sizingMode:      sizingModeInherentSize,
						axis:            requestedAxisVertical,
						knownDimensions: Size[optF64]{Width: some(dim), Height: none},
						parentSize:      parent,
						availableSpace:  Size[availableSpace64]{Width: definite64(dim), Height: maxContent64()},
					})
					if !sawKnownW || sawKnownH {
						t.Fatalf("known-width ComputeSize sawKnownW=%v sawKnownH=%v, want true/false", sawKnownW, sawKnownH)
					}

					// ComputeSize with known Height only (Width is None -> must remain NaN!).
					sawKnownW = false
					tree.computeLeafLayout(id, &tree.nodes[id], layoutInput{
						runMode:         runModeComputeSize,
						sizingMode:      sizingModeInherentSize,
						axis:            requestedAxisHorizontal,
						knownDimensions: Size[optF64]{Width: none, Height: some(dim)},
						parentSize:      parent,
						availableSpace:  Size[availableSpace64]{Width: maxContent64(), Height: definite64(dim)},
					})
					if sawKnownW || !sawKnownH {
						t.Fatalf("known-height ComputeSize sawKnownW=%v sawKnownH=%v, want false/true", sawKnownW, sawKnownH)
					}

					// PerformLayout with definite available space on both axes.
					tree.computeLeafLayout(id, &tree.nodes[id], layoutInput{
						runMode:         runModePerformLayout,
						sizingMode:      sizingModeInherentSize,
						axis:            requestedAxisBoth,
						knownDimensions: Size[optF64]{Width: some(dim), Height: some(dim)},
						parentSize:      parent,
						availableSpace:  Size[availableSpace64]{Width: definite64(dim), Height: definite64(dim)},
					})
					if !sawAvail {
						t.Fatal("PerformLayout did not record definite available space")
					}
					if math.Float32bits(gotKnownW) != math.Float32bits(gotAvailW) {
						t.Fatalf("ComputeSize known.Width = %g (0x%08x), want PerformLayout available.Width = %g (0x%08x)",
							gotKnownW, math.Float32bits(gotKnownW), gotAvailW, math.Float32bits(gotAvailW))
					}
					if math.Float32bits(gotKnownH) != math.Float32bits(gotAvailH) {
						t.Fatalf("ComputeSize known.Height = %g (0x%08x), want PerformLayout available.Height = %g (0x%08x)",
							gotKnownH, math.Float32bits(gotKnownH), gotAvailH, math.Float32bits(gotAvailH))
					}
				})
			}
		}
	})
}

func assertPhysicalBoxNesting2D(t *testing.T, g PhysicalGeometry) {
	t.Helper()
	boxes := []struct {
		name string
		box  PhysRect
	}{
		{"border", g.BorderBox},
		{"padding", g.PaddingBox},
		{"scrollport", g.ScrollportBox},
		{"content", g.ContentBox},
	}
	for _, b := range boxes {
		if b.box.X0 > b.box.X1 || b.box.Y0 > b.box.Y1 {
			t.Fatalf("%s box is non-monotone: %+v (geom=%+v)", b.name, b.box, g)
		}
	}
	for i := 0; i+1 < len(boxes); i++ {
		outer, inner := boxes[i], boxes[i+1]
		if inner.box.X0 < outer.box.X0 || inner.box.X1 > outer.box.X1 ||
			inner.box.Y0 < outer.box.Y0 || inner.box.Y1 > outer.box.Y1 {
			t.Fatalf("%s box %+v escapes %s box %+v (geom=%+v)", inner.name, inner.box, outer.name, outer.box, g)
		}
	}
}

func TestPhysGeometrySaturatedBoxNesting2D(t *testing.T) {
	origins := []float32{2147483520, 2147483904, -2147483904}
	for _, origin := range origins {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("origin=%v/dir=%v", origin, dir), func(t *testing.T) {
				tree := NewTree()
				childStyle := DefaultStyle()
				childStyle.FlexGrow, childStyle.FlexBasis = 1, Length(0)
				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(200, 200)
				rootStyle.Border = edges(Length(150))
				rootStyle.Padding = edges(Length(10))
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				rootStyle.ScrollbarWidth = 15
				root := tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
				mustCompute(t, tree, root, definiteAvailable(200, 200), Options{
					RoundingScale:  1,
					RoundingOrigin: Point[float32]{X: origin, Y: origin},
				})
				assertPhysicalBoxNesting2D(t, mustPhysicalGeometry(t, tree, root))
			})
		}
	}
}

func TestPhysGeometryNegativeScrollbarClamped(t *testing.T) {
	padding := PhysRect{X0: 10, Y0: 20, X1: 90, Y1: 80}
	for _, rtl := range []bool{false, true} {
		got := insetPhysicalScrollport(padding, Size[int32]{Width: -5, Height: -5}, rtl)
		if got != padding {
			t.Fatalf("rtl=%v negative scrollbar inset = %+v, want %+v", rtl, got, padding)
		}
	}

	// Synthetic non-monotone snapped scrollport edges on commitPhysicalNode must
	// clamp scrollbar dimensions to >= 0 and preserve nesting.
	for _, rtl := range []bool{false, true} {
		var frame physicalFrame
		frame.x.snapped = [frameEdgeCount]float64{
			frameBorderStart:     10,
			frameBorderEnd:       90,
			framePaddingStart:    15,
			framePaddingEnd:      85,
			frameScrollportStart: 15,
			frameScrollportEnd:   85,
			frameContentStart:    20,
			frameContentEnd:      80,
		}
		if rtl {
			frame.x.snapped[frameScrollportStart] = 10 // < paddingStart (15) -> raw width = -5
		} else {
			frame.x.snapped[frameScrollportEnd] = 90 // > paddingEnd (85) -> raw width = -5
		}
		frame.y.snapped = [frameEdgeCount]float64{
			frameBorderStart:     20,
			frameBorderEnd:       80,
			framePaddingStart:    25,
			framePaddingEnd:      75,
			frameScrollportStart: 25,
			frameScrollportEnd:   80, // > paddingEnd (75) -> raw height = -5
			frameContentStart:    30,
			frameContentEnd:      70,
		}
		geom, layoutPhys := commitPhysicalNode(&nodeLayout64{}, &frame, Rect[int32]{Left: 5, Right: 5, Top: 5, Bottom: 5}, rtl, 1, 1)
		if geom.scrollbar.Width < 0 || geom.scrollbar.Height < 0 {
			t.Fatalf("rtl=%v negative committed scrollbar: %+v", rtl, geom.scrollbar)
		}
		if geom.scrollbar != (Size[int32]{}) {
			t.Fatalf("rtl=%v expected zero clamped scrollbar, got %+v", rtl, geom.scrollbar)
		}
		if layoutPhys.scrollbar != (Size[float64]{}) || math.Signbit(layoutPhys.scrollbar.Width) || math.Signbit(layoutPhys.scrollbar.Height) {
			t.Fatalf("rtl=%v expected +0.0 clamped layoutPhys scrollbar, got %+v", rtl, layoutPhys.scrollbar)
		}
	}
}

func TestPhysGeometrySaturatedFlexEndOverflowOrdering(t *testing.T) {
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("axis=%s/dir=%v", axis, dir), func(t *testing.T) {
				tree := NewTree()
				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Overflow = Point[Overflow]{X: OverflowVisible, Y: OverflowVisible}
				rootStyle.JustifyContent = JustifyContentFlexEnd
				childStyle := DefaultStyle()
				childStyle.FlexShrink = 0
				var avail Size[AvailableSpace]
				var origin Point[float32]
				if axis == "x" {
					rootStyle.Size = lengthSize(200, 100)
					childStyle.Size = lengthSize(30, 20)
					avail = definiteAvailable(200, 100)
					origin = Point[float32]{X: 2147483520}
				} else {
					rootStyle.FlexDirection = FlexDirectionColumn
					rootStyle.Size = lengthSize(100, 200)
					childStyle.Size = lengthSize(20, 30)
					avail = definiteAvailable(100, 200)
					origin = Point[float32]{Y: 2147483520}
				}
				root := tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
				mustCompute(t, tree, root, avail, Options{RoundingScale: 1, RoundingOrigin: origin})
				geom := mustPhysicalGeometry(t, tree, root)
				if geom.OverflowStart.X > geom.ContentSize.Width || geom.OverflowStart.Y > geom.ContentSize.Height {
					t.Fatalf("OverflowStart %+v exceeds ContentSize %+v (geom=%+v)", geom.OverflowStart, geom.ContentSize, geom)
				}
				if geom.ScrollMin != (Point[int32]{}) || geom.ScrollMax != (Point[int32]{}) {
					t.Fatalf("expected zero scroll range, got min=%+v max=%+v (geom=%+v)", geom.ScrollMin, geom.ScrollMax, geom)
				}
				assertPhysicalBoxNesting2D(t, geom)
			})
		}
	}
}

func TestPhysCommitAxisOverflowOrderingAndZeroTolNoise(t *testing.T) {
	makeFrame := func(origin, size float64) physicalAxisFrame {
		f := physicalAxisFrame{origin: origin, local: newAxisFrame(size, line[float64]{}, line[float64]{}, line[float64]{})}
		for i, value := range f.local {
			f.snapped[i] = snapPhys(origin + value)
		}
		return f
	}

	// Positive saturation ([170, 127]), negative saturation, and (-Inf, -Inf)
	// must maintain qStart <= qContentEnd.
	for _, rtl := range []bool{false, true} {
		posFrame := makeFrame(2147483520, 200)
		posSpan := physicalAxisSpan(
			roundPhysCoord(posFrame.snapped[framePaddingStart], 1),
			roundPhysCoord(posFrame.snapped[frameScrollportEnd], 1),
		)
		if res := commitAxisOverflow(&posFrame, posSpan, 170, 200, rtl); res.qStart > res.qContentEnd || res.qStart != posSpan || res.qContentEnd != posSpan {
			t.Fatalf("rtl=%v pos_sat: (%d, %d), want (%d, %d)", rtl, res.qStart, res.qContentEnd, posSpan, posSpan)
		}

		f := makeFrame(0, 100)
		for _, tc := range []struct {
			name               string
			start, end         float64
			wantStart, wantEnd int32
		}{
			{"neg_sat", -2147483649, -2147483648, math.MinInt32, math.MinInt32},
			{"neg_inf", math.Inf(-1), math.Inf(-1), math.MinInt32, math.MinInt32},
		} {
			res := commitAxisOverflow(&f, 100, tc.start, tc.end, rtl)
			if res.qStart != tc.wantStart || res.qContentEnd != tc.wantEnd {
				t.Fatalf("rtl=%v %s: got (%d, %d), want (%d, %d)", rtl, tc.name, res.qStart, res.qContentEnd, tc.wantStart, tc.wantEnd)
			}
		}
	}

	// Zero-tolerance negative noise on a 0.5-px boundary must not snap
	// qContentEnd to -1 and pull qStart into a phantom ScrollMin = -1.
	for _, rtl := range []bool{false, true} {
		f := makeFrame(0.5, 100)
		res := commitAxisOverflow(&f, 100, -1e-16, -1e-16, rtl)
		if res.qStart != 0 || res.qContentEnd != 0 {
			t.Fatalf("rtl=%v zero-tol negative noise = (%d, %d), want (0, 0)", rtl, res.qStart, res.qContentEnd)
		}
		// Genuine negative overflow remains unaffected.
		res = commitAxisOverflow(&f, 100, -50, -20, rtl)
		if res.qStart != -50 || res.qContentEnd != -20 {
			t.Fatalf("rtl=%v genuine negative overflow = (%d, %d), want (-50, -20)", rtl, res.qStart, res.qContentEnd)
		}
	}
	// RTL sub-half boundary: origin + size just below 100.5 so subtracting
	// negative noise crosses 100.5 and would snap delta to -1 without clamping.
	rtlHalf := makeFrame(math.Nextafter(100.5, 0)-100, 100)
	if got := rtlHalf.snap(rtlHalf.local[framePaddingEnd] - (-1e-13)); !(got > rtlHalf.snapped[framePaddingEnd]) {
		t.Fatalf("rtl sub-half precondition failed: snap=%v <= snappedOrigin=%v", got, rtlHalf.snapped[framePaddingEnd])
	}
	if res := commitAxisOverflow(&rtlHalf, 100, -1e-13, -1e-13, true); res.qStart != 0 || res.qContentEnd != 0 {
		t.Fatalf("rtl sub-half zero-tol negative noise = (%d, %d), want (0, 0)", res.qStart, res.qContentEnd)
	}
}

func TestPhysGeometryFullRangeSpanParity(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		var frame physicalFrame
		axis := physicalAxisFrame{
			origin: float64(math.MinInt32),
			local:  newAxisFrame(float64(math.MaxInt32)-float64(math.MinInt32), line[float64]{}, line[float64]{}, line[float64]{}),
		}
		for i, value := range axis.local {
			axis.snapped[i] = snapPhys(axis.origin + value)
		}
		frame.x = axis
		frame.y = axis
		u := nodeLayout64{
			scrollableOverflowRect: Rect[float64]{
				Right:  float64(math.MaxInt32) + 100,
				Bottom: float64(math.MaxInt32) + 100,
			},
		}
		committed, _ := commitPhysicalNode(&u, &frame, Rect[int32]{}, rtl, 1, 1)

		tree := NewTree()
		id := tree.NewLeaf(DefaultStyle(), nil)
		tree.nodes[id].roundScale = 1
		tree.nodes[id].roundRTL = rtl
		tree.physGeoms = ensureSliceLen(tree.physGeoms, len(tree.nodes))
		tree.physBorders = ensureSliceLen(tree.physBorders, len(tree.nodes))
		tree.physGeoms[id] = committed
		geom := mustPhysicalGeometry(t, tree, id)

		wantSpan := physicalAxisSpan(geom.ScrollportBox.X0, geom.ScrollportBox.X1)
		if wantSpan != math.MaxInt32 || physicalAxisSpan(geom.ScrollportBox.Y0, geom.ScrollportBox.Y1) != math.MaxInt32 {
			t.Fatalf("rtl=%v full-range physicalAxisSpan = (%d, %d), want MaxInt32", rtl, wantSpan, physicalAxisSpan(geom.ScrollportBox.Y0, geom.ScrollportBox.Y1))
		}
		if geom.ContentSize != (Size[int32]{Width: math.MaxInt32, Height: math.MaxInt32}) {
			t.Fatalf("rtl=%v ContentSize = %+v, want MaxInt32", rtl, geom.ContentSize)
		}
		if geom.ScrollMax != (Point[int32]{}) || geom.ScrollMin != (Point[int32]{}) {
			t.Fatalf("rtl=%v expected zero scroll range at full span parity, got min=%+v max=%+v", rtl, geom.ScrollMin, geom.ScrollMax)
		}
	}
}

func TestLogicalPhysScalarBranches(t *testing.T) {
	// Zero and negative zero canonicalize to +0.0.
	for _, v := range []float64{0, math.Copysign(0, -1)} {
		got := logicalPhysScalar(v, 1.5, 1.5)
		if math.Float32bits(got) != 0 {
			t.Fatalf("logicalPhysScalar(%v, 1.5) bits = 0x%08x, want +0.0", v, math.Float32bits(got))
		}
	}

	// Within [MinInt32, MaxInt32], logicalPhysScalar matches float32(int32(v))/scale32 bit for bit.
	scales := []float32{1, 0.25, 1.25, 1.5, 1.75, 2, 4, 1e-3}
	intVals := []int32{math.MinInt32, -1234567, -1, 1, 1234567, math.MaxInt32}
	for _, s := range scales {
		for _, iv := range intVals {
			got := logicalPhysScalar(float64(iv), float64(s), s)
			want := float32(iv) / s
			if math.Float32bits(got) != math.Float32bits(want) {
				t.Fatalf("scale=%v v=%d: got bits 0x%08x (%v), want 0x%08x (%v)",
					s, iv, math.Float32bits(got), got, math.Float32bits(want), want)
			}
		}
	}

	// Above MaxInt32 and below MinInt32 divide in float64 before narrowing to float32.
	for _, tc := range []struct {
		name  string
		v     float64
		scale float32
		want  float32
	}{
		{"pos_1.5e10_1x", 1.5e10, 1, float32(1.5e10)},
		{"pos_1.5e10_2x", 1.5e10, 2, float32(7.5e9)},
		{"pos_4e38_2x_stays_finite", 4e38, 2, float32(2e38)},
		{"pos_inf", math.Inf(1), 2, float32(math.Inf(1))},
		{"neg_1.5e10_1x", -1.5e10, 1, float32(-1.5e10)},
		{"neg_1.5e10_2x", -1.5e10, 2, float32(-7.5e9)},
		{"neg_4e38_2x_stays_finite", -4e38, 2, float32(-2e38)},
		{"neg_inf", math.Inf(-1), 2, float32(math.Inf(-1))},
	} {
		got := logicalPhysScalar(tc.v, float64(tc.scale), tc.scale)
		if math.Float32bits(got) != math.Float32bits(tc.want) {
			t.Fatalf("%s: got %v (0x%08x), want %v (0x%08x)",
				tc.name, got, math.Float32bits(got), tc.want, math.Float32bits(tc.want))
		}
	}

	// Direct clampPhysicalFloat64 and snappedScrollportBounds NaN/clamp guards.
	if got := clampPhysicalFloat64(math.NaN()); got != 0 {
		t.Fatalf("clampPhysicalFloat64(NaN) = %d, want 0", got)
	}
	if got := clampPhysicalFloat64(-1e20); got != math.MinInt32 {
		t.Fatalf("clampPhysicalFloat64(-1e20) = %d, want MinInt32", got)
	}
	if got := clampPhysicalFloat64(1e20); got != math.MaxInt32 {
		t.Fatalf("clampPhysicalFloat64(1e20) = %d, want MaxInt32", got)
	}
	if got := clampPhysicalFloat64(42); got != 42 {
		t.Fatalf("clampPhysicalFloat64(42) = %d, want 42", got)
	}
	var nanAxis physicalAxisFrame
	nanAxis.snapped[framePaddingStart] = math.NaN()
	nanAxis.snapped[framePaddingEnd] = math.NaN()
	nanAxis.snapped[frameScrollportStart] = math.NaN()
	nanAxis.snapped[frameScrollportEnd] = math.NaN()
	for _, rtl := range []bool{false, true} {
		if _, _, span := nanAxis.snappedScrollportBounds(rtl); span != 0 || math.Signbit(span) {
			t.Fatalf("rtl=%v NaN snappedScrollportBounds span = %v, want +0.0", rtl, span)
		}
	}
}

func TestPhysLayoutUnclampedOverflowMode1AndCoreParity(t *testing.T) {
	// Isomorphic reproduction of core/effect_25d_test.go:1564-1629:
	// 10x10 vertical ScrollView wrapping content box with child 10x10 + MarginBottom(1.5e10).
	t.Run("core_effect_25d_parity", func(t *testing.T) {
		tree := NewTree()
		childStyle := DefaultStyle()
		childStyle.FlexShrink = 0
		childStyle.Size = lengthSize(10, 10)
		childStyle.Margin.Bottom = Length(1.5e10)
		contentStyle := DefaultStyle()
		contentStyle.FlexDirection = FlexDirectionColumn
		contentStyle.FlexShrink = 0
		rootStyle := DefaultStyle()
		rootStyle.FlexDirection = FlexDirectionColumn
		rootStyle.Size = lengthSize(10, 10)
		rootStyle.Overflow = Point[Overflow]{X: OverflowVisible, Y: OverflowScroll}
		content := tree.NewNode(contentStyle, tree.NewLeaf(childStyle, nil))
		root := tree.NewNode(rootStyle, content)
		mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 1})

		l := tree.Layout(root)
		geom := mustPhysicalGeometry(t, tree, root)
		if l.ContentSize.Height != float32(1.5e10) {
			t.Fatalf("ContentSize.Height = %g, want %g", l.ContentSize.Height, float32(1.5e10))
		}
		if got := l.ScrollHeight(); got != float32(1.5e10) || got <= 1.2e10 {
			t.Fatalf("ScrollHeight() = %g, want %g (> 1.2e10)", got, float32(1.5e10))
		}
		if geom.ContentSize.Height != math.MaxInt32 || geom.ScrollMax.Y != math.MaxInt32-10 {
			t.Fatalf("PhysicalGeometry saturated invariants broken: ContentSize=%+v ScrollMax=%+v", geom.ContentSize, geom.ScrollMax)
		}
	})

	// Horizontal/vertical, LTR/RTL, multiple scales including physical overflow
	// when logical value < MaxInt32 (scale=4, ovEnd_logical=1e9) and sub-1 scales.
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, tc := range []struct {
				name       string
				scale      float32
				ovLogical  float32
				expectSatQ bool
			}{
				{"s1_1.5e10", 1, 1.5e10, true},
				{"s0.25_1.5e10", 0.25, 1.5e10, true},
				{"s1e-3_1.5e10", 1e-3, 1.5e10, false},
				{"s1e-3_3e12", 1e-3, 3e12, true},
				{"s4_1e9", 4, 1e9, true},
				{"s4_1.5e10", 4, 1.5e10, true},
			} {
				t.Run(fmt.Sprintf("%s/%v/%s", axis, dir, tc.name), func(t *testing.T) {
					tree := NewTree()
					rootStyle := DefaultStyle()
					rootStyle.Direction = dir
					rootStyle.Size = lengthSize(10, 10)
					rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					contentStyle := DefaultStyle()
					contentStyle.Direction = dir
					contentStyle.FlexShrink = 0
					childStyle := DefaultStyle()
					childStyle.FlexShrink = 0
					childStyle.Size = lengthSize(10, 10)
					if axis == "x" {
						rootStyle.FlexDirection = FlexDirectionRow
						contentStyle.FlexDirection = FlexDirectionRow
						if dir == DirectionRTL {
							childStyle.Margin.Left = Length(tc.ovLogical)
						} else {
							childStyle.Margin.Right = Length(tc.ovLogical)
						}
					} else {
						rootStyle.FlexDirection = FlexDirectionColumn
						contentStyle.FlexDirection = FlexDirectionColumn
						childStyle.Margin.Bottom = Length(tc.ovLogical)
					}
					content := tree.NewNode(contentStyle, tree.NewLeaf(childStyle, nil))
					root := tree.NewNode(rootStyle, content)
					mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: tc.scale})

					l := tree.Layout(root)
					geom := mustPhysicalGeometry(t, tree, root)
					var gotContent, gotScroll float32
					var gotQContent int32
					if axis == "x" {
						gotContent = l.ContentSize.Width
						gotScroll = l.ScrollWidth()
						gotQContent = geom.ContentSize.Width
					} else {
						gotContent = l.ContentSize.Height
						gotScroll = l.ScrollHeight()
						gotQContent = geom.ContentSize.Height
					}
					if tc.expectSatQ && gotQContent != math.MaxInt32 {
						t.Fatalf("expected saturated PhysicalGeometry.ContentSize == MaxInt32, got %d", gotQContent)
					}
					want := float64(tc.ovLogical)
					if relErr := math.Abs(float64(gotContent)-want) / want; relErr > 1e-5 {
						t.Fatalf("ContentSize = %g, want ~%g (relErr=%g)", gotContent, want, relErr)
					}
					if relErr := math.Abs(float64(gotScroll)-want) / want; relErr > 1e-5 {
						t.Fatalf("ScrollMax = %g, want ~%g (relErr=%g)", gotScroll, want, relErr)
					}
				})
			}
		}
	}

	// Negative overflow -1.5e10 stays unclamped in Layout while saturating to -MaxInt32 in PhysicalGeometry.
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("neg/%s/%v", axis, dir), func(t *testing.T) {
				tree := NewTree()
				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(100, 100)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				childStyle := DefaultStyle()
				childStyle.Position = PositionAbsolute
				childStyle.Size = lengthSize(20, 20)
				if axis == "x" {
					if dir == DirectionRTL {
						childStyle.Inset.Right = Length(-1.5e10)
					} else {
						childStyle.Inset.Left = Length(-1.5e10)
					}
				} else {
					childStyle.Inset.Top = Length(-1.5e10)
				}
				root := tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
				mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: 1})

				l := tree.Layout(root)
				geom := mustPhysicalGeometry(t, tree, root)
				if axis == "x" {
					if l.OverflowInlineStart != float32(-1.5e10) {
						t.Fatalf("OverflowInlineStart = %g, want %g", l.OverflowInlineStart, float32(-1.5e10))
					}
					if geom.OverflowStart.X != -math.MaxInt32 || geom.ScrollMin.X != -math.MaxInt32 {
						t.Fatalf("PhysicalGeometry negative overflow = %+v / %+v, want -MaxInt32", geom.OverflowStart, geom.ScrollMin)
					}
				} else {
					if l.OverflowBlockStart != float32(-1.5e10) {
						t.Fatalf("OverflowBlockStart = %g, want %g", l.OverflowBlockStart, float32(-1.5e10))
					}
					if geom.OverflowStart.Y != -math.MaxInt32 || geom.ScrollMin.Y != -math.MaxInt32 {
						t.Fatalf("PhysicalGeometry negative overflow = %+v / %+v, want -MaxInt32", geom.OverflowStart, geom.ScrollMin)
					}
				}
			})
		}
	}

	// Extreme magnitudes (1e20, 1e38, 2e38@2x, +Inf, -Inf, NaN) in float64 -> logical float32 projection.
	t.Run("extreme_magnitudes", func(t *testing.T) {
		for _, rtl := range []bool{false, true} {
			axis := physicalAxisFrame{origin: 0, end: 100, local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
			for i, v := range axis.local {
				axis.snapped[i] = snapPhys(v)
			}
			for _, tc := range []struct {
				name       string
				scale      float32
				ovStart    float64
				ovEnd      float64
				wantStart  float32
				wantEnd    float32
				wantScroll float32
				wantQStart int32
				wantQEnd   int32
			}{
				{"1e20_1x", 1, 0, 1e20, 0, float32(1e20), float32(1e20), 0, math.MaxInt32},
				{"1e38_1x", 1, 0, 1e38, 0, float32(1e38), float32(1e38), 0, math.MaxInt32},
				{"2e38_at_2x", 2, 0, 4e38, 0, float32(2e38), float32(2e38), 0, math.MaxInt32},
				{"pos_inf", 1, 0, math.Inf(1), 0, float32(math.Inf(1)), float32(math.Inf(1)), 0, math.MaxInt32},
				{"neg_inf", 1, math.Inf(-1), 100, float32(math.Inf(-1)), 100, 0, -math.MaxInt32, 100},
				{"nan", 1, math.NaN(), math.NaN(), 0, 0, 0, 0, 0},
			} {
				res := commitAxisOverflow(&axis, 100, tc.ovStart, tc.ovEnd, rtl)
				scale64 := float64(tc.scale)
				gotStart := logicalPhysScalar(res.startPhys, scale64, tc.scale)
				gotEnd := logicalPhysScalar(res.contentEndPhys, scale64, tc.scale)
				gotScroll := logicalPhysScalar(res.scrollMaxPhys, scale64, tc.scale)
				if math.Float32bits(gotStart) != math.Float32bits(tc.wantStart) ||
					math.Float32bits(gotEnd) != math.Float32bits(tc.wantEnd) ||
					math.Float32bits(gotScroll) != math.Float32bits(tc.wantScroll) ||
					res.qStart != tc.wantQStart || res.qContentEnd != tc.wantQEnd {
					t.Fatalf("rtl=%v %s: got logical=(%g, %g, scroll=%g) q=(%d, %d), want logical=(%g, %g, scroll=%g) q=(%d, %d)",
						rtl, tc.name, gotStart, gotEnd, gotScroll, res.qStart, res.qContentEnd,
						tc.wantStart, tc.wantEnd, tc.wantScroll, tc.wantQStart, tc.wantQEnd)
				}
			}
		}
	})
}

func TestPhysLayoutSaturatedBoxMode2Parity(t *testing.T) {
	// Mode 2a: RoundingOrigin = 2^31 - 128, Size = 200, Border = 10 at scale = 1, 1.75 (LTR/RTL).
	// Because (2^31 - 128) * 1.75 is an exact integer, logical ContentSize and
	// ScrollWidth/ScrollHeight must match an unsaturated RoundingOrigin = 0 twin bit for bit.
	const satOrigin = float32(2147483520) // 2^31 - 128
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, scale := range []float32{1, 1.75} {
				for _, mode := range []string{"exact_fit", "small_10px", "huge_1.5e10"} {
					t.Run(fmt.Sprintf("origin_sat/%s/%v/s=%v/%s", axis, dir, scale, mode), func(t *testing.T) {
						build := func(origin Point[float32]) (Layout, PhysicalGeometry) {
							tree := NewTree()
							rootStyle := DefaultStyle()
							rootStyle.Direction = dir
							rootStyle.Size = lengthSize(200, 200)
							rootStyle.Border = edges(Length(10))
							rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
							if axis == "y" {
								rootStyle.FlexDirection = FlexDirectionColumn
							}
							var kids []NodeID
							fitChild := DefaultStyle()
							fitChild.FlexShrink = 0
							fitChild.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
							kids = append(kids, tree.NewLeaf(fitChild, nil))
							switch mode {
							case "small_10px":
								extra := DefaultStyle()
								extra.FlexShrink = 0
								extra.Size = lengthSize(10, 10)
								kids = append(kids, tree.NewLeaf(extra, nil))
							case "huge_1.5e10":
								extra := DefaultStyle()
								extra.FlexShrink = 0
								if axis == "x" {
									extra.Size = Size[Dimension]{Width: Length(1.5e10), Height: Length(10)}
								} else {
									extra.Size = Size[Dimension]{Width: Length(10), Height: Length(1.5e10)}
								}
								kids = append(kids, tree.NewLeaf(extra, nil))
							}
							root := tree.NewNode(rootStyle, kids...)
							mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: scale, RoundingOrigin: origin})
							return tree.Layout(root), mustPhysicalGeometry(t, tree, root)
						}

						var origin Point[float32]
						if axis == "x" {
							origin.X = satOrigin
						} else {
							origin.Y = satOrigin
						}
						satLayout, satGeom := build(origin)
						refLayout, _ := build(Point[float32]{})

						if satLayout.ContentSize != refLayout.ContentSize {
							t.Fatalf("ContentSize = %+v, ref = %+v", satLayout.ContentSize, refLayout.ContentSize)
						}
						if math.Float32bits(satLayout.ScrollWidth()) != math.Float32bits(refLayout.ScrollWidth()) ||
							math.Float32bits(satLayout.ScrollHeight()) != math.Float32bits(refLayout.ScrollHeight()) {
							t.Fatalf("Scroll = (%g, %g), ref = (%g, %g)",
								satLayout.ScrollWidth(), satLayout.ScrollHeight(), refLayout.ScrollWidth(), refLayout.ScrollHeight())
						}
						var gotScroll float32
						if axis == "x" {
							gotScroll = satLayout.ScrollWidth()
							if satGeom.BorderBox.X1 != math.MaxInt32 {
								t.Fatalf("precondition failed: expected saturated BorderBox.X1, got %+v", satGeom.BorderBox)
							}
						} else {
							gotScroll = satLayout.ScrollHeight()
							if satGeom.BorderBox.Y1 != math.MaxInt32 {
								t.Fatalf("precondition failed: expected saturated BorderBox.Y1, got %+v", satGeom.BorderBox)
							}
						}
						switch mode {
						case "exact_fit":
							if math.Float32bits(gotScroll) != 0 {
								t.Fatalf("exact_fit scroll = %g (0x%08x), want +0.0", gotScroll, math.Float32bits(gotScroll))
							}
						case "small_10px":
							wantSmall := float32(math.Ceil(10*float64(scale))) / scale
							if math.Float32bits(gotScroll) != math.Float32bits(wantSmall) {
								t.Fatalf("small_10px scroll = %g, want %g", gotScroll, wantSmall)
							}
						case "huge_1.5e10":
							if relErr := math.Abs(float64(gotScroll)-1.5e10) / 1.5e10; relErr > 1e-5 {
								t.Fatalf("huge_1.5e10 scroll = %g, want ~1.5e10", gotScroll)
							}
						}
					})
				}
			}
		}
	}

	// Mode 2b: Size = 3e9, Border = 10 at scale = 1 (LTR/RTL, x/y):
	// exact-fit => +0.0; true overflow of 3e9 + 500 against (3e9 - 20) scrollport => exact 520.
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, overflow := range []bool{false, true} {
				name := "exact_fit"
				if overflow {
					name = "overflow_520"
				}
				t.Run(fmt.Sprintf("size_3e9/%s/%v/%s", axis, dir, name), func(t *testing.T) {
					tree := NewTree()
					rootStyle := DefaultStyle()
					rootStyle.Direction = dir
					rootStyle.Border = edges(Length(10))
					rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					var avail Size[AvailableSpace]
					var kids []NodeID
					if axis == "x" {
						rootStyle.Size = lengthSize(3e9, 100)
						avail = definiteAvailable(3e9, 100)
					} else {
						rootStyle.FlexDirection = FlexDirectionColumn
						rootStyle.Size = lengthSize(100, 3e9)
						avail = definiteAvailable(100, 3e9)
					}
					if !overflow {
						fit := DefaultStyle()
						fit.FlexShrink = 0
						fit.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
						kids = append(kids, tree.NewLeaf(fit, nil))
					} else {
						c1 := DefaultStyle()
						c1.FlexShrink = 0
						c2 := DefaultStyle()
						c2.FlexShrink = 0
						if axis == "x" {
							c1.Size = lengthSize(3e9, 20)
							c2.Size = lengthSize(500, 20)
						} else {
							c1.Size = lengthSize(20, 3e9)
							c2.Size = lengthSize(20, 500)
						}
						kids = append(kids, tree.NewLeaf(c1, nil), tree.NewLeaf(c2, nil))
					}
					root := tree.NewNode(rootStyle, kids...)
					mustCompute(t, tree, root, avail, Options{RoundingScale: 1})

					l := tree.Layout(root)
					geom := mustPhysicalGeometry(t, tree, root)
					var gotScroll float32
					if axis == "x" {
						gotScroll = l.ScrollWidth()
						if geom.BorderBox.X1 != math.MaxInt32 {
							t.Fatalf("precondition failed: expected saturated BorderBox.X1, got %+v", geom.BorderBox)
						}
					} else {
						gotScroll = l.ScrollHeight()
						if geom.BorderBox.Y1 != math.MaxInt32 {
							t.Fatalf("precondition failed: expected saturated BorderBox.Y1, got %+v", geom.BorderBox)
						}
					}
					if !overflow {
						if math.Float32bits(gotScroll) != 0 {
							t.Fatalf("exact_fit scroll = %g (0x%08x), want +0.0", gotScroll, math.Float32bits(gotScroll))
						}
					} else {
						if gotScroll != 520 {
							t.Fatalf("overflow_520 scroll = %g, want 520", gotScroll)
						}
					}
				})
			}
		}
	}

	// Parent shared-edge snapping at the MaxInt32 boundary with a subpixel
	// RoundingOrigin: the child's committed snapped end differs by 1 px from an
	// independent snapPhys(parentOrigin + end), so Layout.ScrollWidth/Height
	// must read the committed scrollMax directly without 1 px drift.
	for _, axis := range []string{"x", "y"} {
		t.Run("parent_shared_edge_saturation/"+axis, func(t *testing.T) {
			const edgeSize = float32(1 << 31) // 2^31, exact in float32 and float64
			originDelta := float32(0.5 - math.Ldexp(1, -22))
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.Border = edges(Length(1))
			childStyle := DefaultStyle()
			childStyle.FlexGrow, childStyle.FlexBasis = 1, Length(0)
			childStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			grandchildStyle := DefaultStyle()
			grandchildStyle.FlexShrink = 0

			var avail Size[AvailableSpace]
			var origin Point[float32]
			if axis == "x" {
				rootStyle.Size = lengthSize(edgeSize, 100)
				grandchildStyle.Size = lengthSize(edgeSize, 20)
				avail = definiteAvailable(edgeSize, 100)
				origin = Point[float32]{X: originDelta}
			} else {
				rootStyle.FlexDirection = FlexDirectionColumn
				rootStyle.Size = lengthSize(100, edgeSize)
				childStyle.FlexDirection = FlexDirectionColumn
				grandchildStyle.Size = lengthSize(20, edgeSize)
				avail = definiteAvailable(100, edgeSize)
				origin = Point[float32]{Y: originDelta}
			}
			child := tree.NewNode(childStyle, tree.NewLeaf(grandchildStyle, nil))
			root := tree.NewNode(rootStyle, child)
			mustCompute(t, tree, root, avail, Options{RoundingScale: 1, RoundingOrigin: origin})

			// Reconstruct the exact parent -> child physical frame to verify
			// both the 1 px shared-edge divergence precondition and exact
			// agreement between committed scrollMax and Layout.ScrollWidth/Height.
			rootAxis := rootAxisFrame(float64(originDelta))
			ru := &tree.nodes[root].unrounded
			rEnd := tree.physEnd(root)
			cu := &tree.nodes[child].unrounded
			cEnd := tree.physEnd(child)
			var rEdges, cEdges line[float64]
			var rSize, cSize, ovStart, ovEnd float64
			var rBorder line[float64]
			if axis == "x" {
				rEdges = line[float64]{start: ru.location.X, end: rEnd.X}
				rSize = ru.size.Width
				rBorder = horizontalEdges(ru.border)
				cEdges = line[float64]{start: cu.location.X, end: cEnd.X}
				cSize = cu.size.Width
				ovStart, ovEnd = cu.scrollableOverflowRect.Left, cu.scrollableOverflowRect.Right
			} else {
				rEdges = line[float64]{start: ru.location.Y, end: rEnd.Y}
				rSize = ru.size.Height
				rBorder = verticalEdges(ru.border)
				cEdges = line[float64]{start: cu.location.Y, end: cEnd.Y}
				cSize = cu.size.Height
				ovStart, ovEnd = cu.scrollableOverflowRect.Top, cu.scrollableOverflowRect.Bottom
			}
			parentFrame := rootAxis.childFrame(
				rEdges,
				line[float64]{start: rootAxis.snap(rEdges.start), end: rootAxis.snap(rEdges.end)},
				rSize, rBorder, line[float64]{}, line[float64]{},
			)
			if cEdges.end != parentFrame.local[frameContentEnd] {
				t.Fatalf("precondition failed: child end %v != parent content end %v", cEdges.end, parentFrame.local[frameContentEnd])
			}
			committedEnd := parentFrame.snap(cEdges.end)
			naiveEnd := snapPhys(parentFrame.origin + cEdges.end)
			if committedEnd-naiveEnd != 1 {
				t.Fatalf("precondition failed: expected 1 px shared-edge divergence, got committed=%v naive=%v", committedEnd, naiveEnd)
			}
			childFrame := parentFrame.childFrame(
				cEdges,
				line[float64]{start: parentFrame.snap(cEdges.start), end: committedEnd},
				cSize, line[float64]{}, line[float64]{}, line[float64]{},
			)
			wantOv := commitAxisOverflow(&childFrame, math.MaxInt32, ovStart, ovEnd, false)
			wantScroll := logicalPhysScalar(wantOv.scrollMaxPhys, 1, 1)

			childGeom := mustPhysicalGeometry(t, tree, child)
			childLayout := tree.Layout(child)
			var gotScroll float32
			var qEndEdge, qContentEnd int32
			if axis == "x" {
				gotScroll = childLayout.ScrollWidth()
				qEndEdge = childGeom.BorderBox.X1
				qContentEnd = childGeom.ContentSize.Width
			} else {
				gotScroll = childLayout.ScrollHeight()
				qEndEdge = childGeom.BorderBox.Y1
				qContentEnd = childGeom.ContentSize.Height
			}
			if qEndEdge != math.MaxInt32 || qContentEnd != math.MaxInt32 {
				t.Fatalf("precondition failed: expected saturated child border/content end, got border=%d content=%d", qEndEdge, qContentEnd)
			}
			if math.Float32bits(gotScroll) != math.Float32bits(wantScroll) {
				t.Fatalf("Layout scroll = %g, want committed %g (no 1 px drift)", gotScroll, wantScroll)
			}
		})
	}
}

func TestPhysLayoutWideScrollbarUnclamped(t *testing.T) {
	// Scrollbar wider than box (Size=10, Scrollbar=15) with child=1.5e10 (LTR/RTL, x/y).
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("wide_sb_15/%s/%v", axis, dir), func(t *testing.T) {
				tree := NewTree()
				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(10, 10)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				rootStyle.ScrollbarWidth = 15
				childStyle := DefaultStyle()
				childStyle.FlexShrink = 0
				if axis == "x" {
					childStyle.Size = lengthSize(1.5e10, 10)
				} else {
					rootStyle.FlexDirection = FlexDirectionColumn
					childStyle.Size = lengthSize(10, 1.5e10)
				}
				root := tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
				mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 1})

				l := tree.Layout(root)
				if l.Scrollbar.Width != 15 || l.Scrollbar.Height != 15 {
					t.Fatalf("Scrollbar = %+v, want {15 15}", l.Scrollbar)
				}
				if axis == "x" {
					if l.ContentSize.Width != float32(1.5e10) || l.ScrollWidth() != float32(1.5e10) {
						t.Fatalf("x content/scroll = (%g, %g), want %g", l.ContentSize.Width, l.ScrollWidth(), float32(1.5e10))
					}
				} else {
					if l.ContentSize.Height != float32(1.5e10) || l.ScrollHeight() != float32(1.5e10) {
						t.Fatalf("y content/scroll = (%g, %g), want %g", l.ContentSize.Height, l.ScrollHeight(), float32(1.5e10))
					}
				}
			})
		}
	}

	// Huge scrollbar widths: 3e9@1x and 2e38@2x stay unclamped and finite in Layout
	// while PhysicalGeometry.Scrollbar saturates to MaxInt32.
	for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
		for _, tc := range []struct {
			name  string
			sb    float32
			scale float32
		}{
			{"3e9_1x", 3e9, 1},
			{"2e38_2x", 2e38, 2},
		} {
			t.Run(fmt.Sprintf("%s/%v", tc.name, dir), func(t *testing.T) {
				tree := NewTree()
				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(100, 100)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				rootStyle.ScrollbarWidth = tc.sb
				root := tree.NewLeaf(rootStyle, nil)
				mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: tc.scale})

				l := tree.Layout(root)
				geom := mustPhysicalGeometry(t, tree, root)
				if l.Scrollbar.Width != tc.sb || l.Scrollbar.Height != tc.sb {
					t.Fatalf("Layout.Scrollbar = %+v, want {%g %g}", l.Scrollbar, tc.sb, tc.sb)
				}
				if !isFinite(l.Scrollbar.Width) || !isFinite(l.Scrollbar.Height) {
					t.Fatalf("Layout.Scrollbar must stay finite, got %+v", l.Scrollbar)
				}
				if geom.Scrollbar != (Size[int32]{Width: math.MaxInt32, Height: math.MaxInt32}) {
					t.Fatalf("PhysicalGeometry.Scrollbar = %+v, want MaxInt32", geom.Scrollbar)
				}
			})
		}
	}
}

func TestPhysLayoutChangedSinceUnclampedAndSetStyleIsolation(t *testing.T) {
	// ChangedSince must report true when unclamped overflow changes above MaxInt32
	// (1.5e10 -> 1.6e10) even though PhysicalGeometry stays saturated at MaxInt32.
	for _, axis := range []string{"x", "y"} {
		t.Run("changed_since/"+axis, func(t *testing.T) {
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.Size = lengthSize(10, 10)
			rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			contentStyle := DefaultStyle()
			contentStyle.FlexShrink = 0
			childStyle := DefaultStyle()
			childStyle.FlexShrink = 0
			childStyle.Size = lengthSize(10, 10)
			if axis == "x" {
				contentStyle.FlexDirection = FlexDirectionRow
				childStyle.Margin.Right = Length(1.5e10)
			} else {
				rootStyle.FlexDirection = FlexDirectionColumn
				contentStyle.FlexDirection = FlexDirectionColumn
				childStyle.Margin.Bottom = Length(1.5e10)
			}
			child := tree.NewLeaf(childStyle, nil)
			content := tree.NewNode(contentStyle, child)
			root := tree.NewNode(rootStyle, content)
			mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 1})
			gen := tree.Generation()
			geomBefore := mustPhysicalGeometry(t, tree, root)

			if axis == "x" {
				childStyle.Margin.Right = Length(1.6e10)
			} else {
				childStyle.Margin.Bottom = Length(1.6e10)
			}
			tree.SetStyle(child, childStyle)
			mustCompute(t, tree, root, definiteAvailable(10, 10), Options{RoundingScale: 1})

			geomAfter := mustPhysicalGeometry(t, tree, root)
			if geomBefore != geomAfter {
				t.Fatalf("precondition failed: expected identical saturated PhysicalGeometry, before=%+v after=%+v", geomBefore, geomAfter)
			}
			if !tree.ChangedSince(root, gen) {
				t.Fatalf("ChangedSince must report true for unclamped overflow 1.5e10 -> 1.6e10")
			}
			l := tree.Layout(root)
			if axis == "x" {
				if l.ContentSize.Width != float32(1.6e10) || l.ScrollWidth() != float32(1.6e10) {
					t.Fatalf("updated x layout = (%g, %g), want %g", l.ContentSize.Width, l.ScrollWidth(), float32(1.6e10))
				}
			} else {
				if l.ContentSize.Height != float32(1.6e10) || l.ScrollHeight() != float32(1.6e10) {
					t.Fatalf("updated y layout = (%g, %g), want %g", l.ContentSize.Height, l.ScrollHeight(), float32(1.6e10))
				}
			}
		})
	}

	// Flipping Direction via SetStyle after Compute (without re-Compute) must not
	// contaminate Tree.Layout's saturated slow path (which must read n.roundRTL).
	for _, from := range []Direction{DirectionLTR, DirectionRTL} {
		to := DirectionRTL
		if from == DirectionRTL {
			to = DirectionLTR
		}
		t.Run(fmt.Sprintf("set_style_isolation/from=%v", from), func(t *testing.T) {
			tree := NewTree()
			rootStyle := DefaultStyle()
			rootStyle.Direction = from
			rootStyle.Size = lengthSize(100, 100)
			rootStyle.Border = Rect[Dimension]{Left: Length(20), Right: Length(5), Top: Length(2), Bottom: Length(2)}
			rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
			rootStyle.ScrollbarWidth = 15
			childStyle := DefaultStyle()
			childStyle.FlexShrink = 0
			childStyle.Size = lengthSize(3e9, 20)
			root := tree.NewNode(rootStyle, tree.NewLeaf(childStyle, nil))
			opts := Options{RoundingScale: 1.5, RoundingOrigin: Point[float32]{X: 0.3}}
			mustCompute(t, tree, root, definiteAvailable(100, 100), opts)

			geom := mustPhysicalGeometry(t, tree, root)
			if geom.ContentSize.Width != math.MaxInt32 {
				t.Fatalf("precondition failed: expected saturated horizontal overflow, got %d", geom.ContentSize.Width)
			}
			before := tree.Layout(root)
			beforeSW := before.ScrollWidth()

			flipped := rootStyle
			flipped.Direction = to
			tree.SetStyle(root, flipped)

			after := tree.Layout(root)
			afterSW := after.ScrollWidth()
			if after != before || math.Float32bits(afterSW) != math.Float32bits(beforeSW) {
				t.Fatalf("SetStyle Direction flip without Compute mutated Layout:\nbefore=%+v (sw=%g)\nafter=%+v (sw=%g)",
					before, beforeSW, after, afterSW)
			}
		})
	}

	// On a 3e9 saturated container, float32 ContentSize has ULP 256 and
	// PhysicalGeometry stays clamped at MaxInt32, so small scroll-range deltas
	// (0 -> 50, 10 -> 0) and subpixel RoundingOrigin shifts (0 -> 0.4) must
	// still report ChangedSince == true via physNodeGeom.scrollMax.
	for _, axis := range []string{"x", "y"} {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("saturated_scroll_transitions/%s/%v", axis, dir), func(t *testing.T) {
				tree := NewTree()
				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				baseStyle := DefaultStyle()
				baseStyle.FlexShrink = 0
				extraStyle := DefaultStyle()
				extraStyle.FlexShrink = 0
				var avail Size[AvailableSpace]
				setExtra := func(delta float32) {
					if axis == "x" {
						extraStyle.Size = lengthSize(delta, 20)
					} else {
						extraStyle.Size = lengthSize(20, delta)
					}
				}
				if axis == "x" {
					rootStyle.Size = lengthSize(3e9, 100)
					baseStyle.Size = lengthSize(3e9, 20)
					avail = definiteAvailable(3e9, 100)
				} else {
					rootStyle.FlexDirection = FlexDirectionColumn
					rootStyle.Size = lengthSize(100, 3e9)
					baseStyle.Size = lengthSize(20, 3e9)
					avail = definiteAvailable(100, 3e9)
				}
				setExtra(0)
				extra := tree.NewLeaf(extraStyle, nil)
				root := tree.NewNode(rootStyle, tree.NewLeaf(baseStyle, nil), extra)
				opts := Options{RoundingScale: 1}
				mustCompute(t, tree, root, avail, opts)

				scrollOf := func() float32 {
					l := tree.Layout(root)
					if axis == "x" {
						return l.ScrollWidth()
					}
					return l.ScrollHeight()
				}
				if got := scrollOf(); got != 0 || math.Signbit(float64(got)) {
					t.Fatalf("initial exact-fit scroll = %g, want +0.0", got)
				}

				// 0 -> 50 with identical PhysicalGeometry and node.final.
				gen := tree.Generation()
				geomBefore := mustPhysicalGeometry(t, tree, root)
				finalBefore := tree.nodes[root].final
				setExtra(50)
				tree.SetStyle(extra, extraStyle)
				mustCompute(t, tree, root, avail, opts)
				if geomAfter := mustPhysicalGeometry(t, tree, root); geomAfter != geomBefore {
					t.Fatalf("0->50 precondition failed: PhysicalGeometry changed %+v -> %+v", geomBefore, geomAfter)
				}
				if finalAfter := tree.nodes[root].final; finalAfter != finalBefore {
					t.Fatalf("0->50 precondition failed: node.final changed %+v -> %+v", finalBefore, finalAfter)
				}
				if !tree.ChangedSince(root, gen) {
					t.Fatal("ChangedSince missed saturated 0 -> 50 scrollMax transition")
				}
				if got := scrollOf(); got != 50 {
					t.Fatalf("0->50 scroll = %g, want 50", got)
				}

				// 50 -> 10 -> 0.
				setExtra(10)
				tree.SetStyle(extra, extraStyle)
				mustCompute(t, tree, root, avail, opts)
				if got := scrollOf(); got != 10 {
					t.Fatalf("50->10 scroll = %g, want 10", got)
				}
				gen = tree.Generation()
				geomBefore = mustPhysicalGeometry(t, tree, root)
				finalBefore = tree.nodes[root].final
				setExtra(0)
				tree.SetStyle(extra, extraStyle)
				mustCompute(t, tree, root, avail, opts)
				if geomAfter := mustPhysicalGeometry(t, tree, root); geomAfter != geomBefore {
					t.Fatalf("10->0 precondition failed: PhysicalGeometry changed %+v -> %+v", geomBefore, geomAfter)
				}
				if finalAfter := tree.nodes[root].final; finalAfter != finalBefore {
					t.Fatalf("10->0 precondition failed: node.final changed %+v -> %+v", finalBefore, finalAfter)
				}
				if !tree.ChangedSince(root, gen) {
					t.Fatal("ChangedSince missed saturated 10 -> 0 scrollMax transition")
				}
				if got := scrollOf(); got != 0 || math.Signbit(float64(got)) {
					t.Fatalf("10->0 scroll = %g, want +0.0", got)
				}
			})

			t.Run(fmt.Sprintf("saturated_origin_shift/%s/%v", axis, dir), func(t *testing.T) {
				tree := NewTree()
				outerStyle := DefaultStyle()
				outerStyle.Direction = dir
				scrollerStyle := DefaultStyle()
				scrollerStyle.Direction = dir
				scrollerStyle.FlexGrow, scrollerStyle.FlexBasis = 1, Length(0)
				scrollerStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				spacerStyle := DefaultStyle()
				spacerStyle.FlexShrink = 0
				c1Style := DefaultStyle()
				c1Style.FlexShrink = 0
				c2Style := DefaultStyle()
				c2Style.FlexShrink = 0
				var avail Size[AvailableSpace]
				var shiftedOrigin Point[float32]
				if axis == "x" {
					outerStyle.Size = lengthSize(3e9, 100)
					spacerStyle.Size = lengthSize(0.8, 100)
					c1Style.Size = lengthSize(3e9, 20)
					c2Style.Size = lengthSize(10, 20)
					avail = definiteAvailable(3e9, 100)
					shiftedOrigin = Point[float32]{X: 0.4}
				} else {
					outerStyle.FlexDirection = FlexDirectionColumn
					outerStyle.Size = lengthSize(100, 3e9)
					scrollerStyle.FlexDirection = FlexDirectionColumn
					spacerStyle.Size = lengthSize(100, 0.8)
					c1Style.Size = lengthSize(20, 3e9)
					c2Style.Size = lengthSize(20, 10)
					avail = definiteAvailable(100, 3e9)
					shiftedOrigin = Point[float32]{Y: 0.4}
				}
				scroller := tree.NewNode(scrollerStyle, tree.NewLeaf(c1Style, nil), tree.NewLeaf(c2Style, nil))
				spacer := tree.NewLeaf(spacerStyle, nil)
				var outer NodeID
				if axis == "x" && dir == DirectionRTL {
					// Place spacer first in RTL so scroller occupies [0, 3e9-0.8].
					outer = tree.NewNode(outerStyle, spacer, scroller)
				} else {
					outer = tree.NewNode(outerStyle, scroller, spacer)
				}
				mustCompute(t, tree, outer, avail, Options{RoundingScale: 1})

				scrollOf := func() float32 {
					l := tree.Layout(scroller)
					if axis == "x" {
						return l.ScrollWidth()
					}
					return l.ScrollHeight()
				}
				if got := scrollOf(); got != 11 {
					t.Fatalf("origin=0 scroll = %g, want 11", got)
				}

				gen := tree.Generation()
				geomBefore := mustPhysicalGeometry(t, tree, scroller)
				finalBefore := tree.nodes[scroller].final
				mustCompute(t, tree, outer, avail, Options{RoundingScale: 1, RoundingOrigin: shiftedOrigin})
				if geomAfter := mustPhysicalGeometry(t, tree, scroller); geomAfter != geomBefore {
					t.Fatalf("origin 0->0.4 precondition failed: PhysicalGeometry changed %+v -> %+v", geomBefore, geomAfter)
				}
				if finalAfter := tree.nodes[scroller].final; finalAfter != finalBefore {
					t.Fatalf("origin 0->0.4 precondition failed: node.final changed %+v -> %+v", finalBefore, finalAfter)
				}
				if !tree.ChangedSince(scroller, gen) {
					t.Fatal("ChangedSince missed saturated RoundingOrigin 0 -> 0.4 scrollMax change")
				}
				if got := scrollOf(); got != 10 {
					t.Fatalf("origin=0.4 scroll = %g, want 10", got)
				}
			})
		}
	}
}
