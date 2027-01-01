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
	if layout.ScrollWidth() != 0 || layout.ScrollHeight() != 0 {
		t.Fatalf("node %d logical scroll = %v x %v, want zero; layout=%+v", id, layout.ScrollWidth(), layout.ScrollHeight(), layout)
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
			start, end, minOffset, maxOffset := commitAxisOverflow(&frame, tc.start, tc.end, tc.rtl)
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
	if unsafe.Sizeof(node{}) != 1472 || unsafe.Sizeof(physNodeGeom{}) != 56 {
		t.Fatalf("sizes: node=%d physNodeGeom=%d, want 1472 and 56", unsafe.Sizeof(node{}), unsafe.Sizeof(physNodeGeom{}))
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
		if start, end, scrollMin, scrollMax := commitAxisOverflow(&f, math.NaN(), math.NaN(), rtl); start != 0 || end != 0 || scrollMin != 0 || scrollMax != 0 {
			t.Errorf("rtl=%v NaN overflow = %d %d %d %d, want zero", rtl, start, end, scrollMin, scrollMax)
		}
		// +Inf saturates instead of wrapping, and the range agrees with the
		// one PhysicalGeometry derives from the committed content end.
		_, end, _, scrollMax := commitAxisOverflow(&f, 0, math.Inf(1), rtl)
		if end != math.MaxInt32 || scrollMax != physicalScrollMax(end, 100) {
			t.Errorf("rtl=%v +Inf overflow end=%d max=%d, want %d and %d", rtl, end, scrollMax, math.MaxInt32, physicalScrollMax(end, 100))
		}
		start, _, scrollMin, _ := commitAxisOverflow(&f, math.Inf(-1), 100, rtl)
		if start != -math.MaxInt32 || scrollMin != -math.MaxInt32 {
			t.Errorf("rtl=%v -Inf overflow start=%d min=%d, want %d", rtl, start, scrollMin, -math.MaxInt32)
		}
	}
	// The scroll range of a saturated content end matches physicalScrollMax at
	// a scrollport that leaves no room for the extra pixel.
	f := physicalAxisFrame{local: newAxisFrame(math.MaxInt32, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	_, end, _, scrollMax := commitAxisOverflow(&f, 0, float64(math.MaxInt32)+10, false)
	if want := physicalScrollMax(end, math.MaxInt32); scrollMax != want {
		t.Errorf("saturated range = %d, want %d (end %d)", scrollMax, want, end)
	}
}

func TestPhysCommitAxisOverflowNegativeStartTolerance(t *testing.T) {
	// A large end must not widen the tolerance of a small start.
	f := physicalAxisFrame{local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	start, _, scrollMin, _ := commitAxisOverflow(&f, -1e-7, 1e12, false)
	if start != -1 || scrollMin != -1 {
		t.Fatalf("start=%d min=%d, want -1: the start tolerance must not follow the end magnitude", start, scrollMin)
	}
}

func TestPhysCommitAxisOverflowNegativeEndIsNotFloored(t *testing.T) {
	f := physicalAxisFrame{local: newAxisFrame(100, line[float64]{}, line[float64]{}, line[float64]{})}
	for i, value := range f.local {
		f.snapped[i] = snapPhys(value)
	}
	if _, end, _, _ := commitAxisOverflow(&f, -50, -20, false); end != -20 {
		t.Fatalf("content end before the origin = %d, want -20", end)
	}
	// A non-negative overflow end whose pixel lands behind a canonical origin
	// pixel is floored at zero, not committed as negative content.
	f.snapped[framePaddingStart] = 3
	if _, end, _, _ := commitAxisOverflow(&f, 0, 1e-3, false); end != 0 {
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
	// reaches exactly its size and must not extend the canonical end.
	size := Size[float64]{Width: 100, Height: 40}
	spanX := line[float64]{start: 0, end: math.Nextafter(100, 0)}
	spanY := line[float64]{end: 40}
	frame := newBoxFrame(Size[float64]{Width: 100, Height: 40}, Rect[float64]{}, Rect[float64]{}, Rect[float64]{})
	for _, reverse := range []bool{false, true} {
		got := computeScrollableOverflowContribution(spanX, spanY, size, Rect[float64]{Right: 100, Bottom: 40}, Point[Overflow]{}, true, DirectionLTR, reverse, &frame)
		if got.Right != spanX.end {
			t.Errorf("reverse=%v contribution right = %v, want canonical end %v", reverse, got.Right, spanX.end)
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
	// a < mid < b are adjacent float32 values and their float64 midpoint; the
	// tie rounds to b, whose mantissa is even.
	a := float64(math.Float32frombits(math.Float32bits(1) + 1))
	b := float64(math.Float32frombits(math.Float32bits(1) + 2))
	mid := (a + b) / 2
	below := math.Nextafter(mid, 0)
	if float64(float32(mid)) != b || float64(float32(below)) != a {
		t.Fatalf("fixture: float32(mid)=%v float32(below)=%v, want %v and %v", float32(mid), float32(below), b, a)
	}
	maxContent := availableSpace64{Kind: AvailableMaxContent}
	tests := []struct {
		name                  string
		measured, span, scale float64
		avail                 availableSpace64
		hasLeaf               bool
		want                  float64
	}{
		{"no leaf", 89.5, 89.5, 1, definite64(89.5), false, start + 89.5},
		{"negative span", 5, -1, 1, definite64(5), true, start + 5},
		{"infinite measured", math.Inf(1), 10, 1, definite64(10), true, start + math.Inf(1)},
		{"infinite span", 10, math.Inf(1), 1, definite64(10), true, start + 10},
		{"equal", 89.5, 89.5, 1, definite64(89.5), true, extent},
		{"non-positive measured", 0, 5, 1, definite64(5), true, start},
		{"float32 match", 89.5, 89.499998331, 1, definite64(89.499998331), true, extent},
		{"float32 match scaled", 89.5 * 1.25, 89.499998331 * 1.25, 1.25, maxContent, true, extent},
		{"avail midpoint tie", b, below, 1, definite64(mid), true, extent},
		{"avail midpoint tie off by more than tolerance", b, a, 1, definite64(mid), true, start + b},
		{"avail midpoint tie without definite space", b, below, 1, maxContent, true, start + b},
		{"real overflow", float64(math.Nextafter32(89.5, 100)), 89.499998331, 1, definite64(89.499998331), true, start + float64(math.Nextafter32(89.5, 100))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := leafOverflowEnd(start, tt.measured, tt.span, extent, tt.scale, tt.avail, tt.hasLeaf); got != tt.want {
				t.Fatalf("leafOverflowEnd = %v, want %v", got, tt.want)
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
	start, _, scrollMin, _ := commitAxisOverflow(&f, 1e-3, 50, false)
	if start != 0 || scrollMin != 0 {
		t.Fatalf("start=%d min=%d, want 0 and 0", start, scrollMin)
	}
}
