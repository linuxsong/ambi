package layout

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

// commitAt snaps an already solved tree with its root's containing block at
// an arbitrary float64 origin, which RoundingOrigin (float32) cannot express.
func commitAt(tree *Tree, root NodeID, x, y float64) {
	scale := tree.nodes[root].roundScale
	frame := physicalFrame{x: rootAxisFrame(x), y: rootAxisFrame(y)}
	tree.roundLayoutInner(root, &frame, scale, float64(scale), true, false)
}

// forEachTiePhase commits tree at origins that put each edge of the root's
// children on k+0.5 and up to two ulps to either side of it, where routes to
// one line that differ in the last bit round apart.
func forEachTiePhase(tree *Tree, root NodeID, check func()) {
	type phase struct{ x, y float64 }
	var phases []phase
	for _, id := range tree.nodes[root].children {
		start, end := tree.nodes[id].unrounded.location, tree.physEnds[id]
		phases = append(phases, phase{1000.5 - start.X, 1000.5 - start.Y}, phase{1000.5 - end.X, 1000.5 - end.Y})
	}
	for _, p := range phases {
		for _, towards := range []float64{math.Inf(-1), math.Inf(1)} {
			x, y := p.x, p.y
			for range 3 {
				commitAt(tree, root, x, y)
				check()
				x, y = math.Nextafter(x, towards), math.Nextafter(y, towards)
			}
		}
	}
}

func mustPhysRect(t *testing.T, tree *Tree, id NodeID) PhysRect {
	t.Helper()
	r, ok := tree.PhysicalRect(id)
	if !ok {
		t.Fatalf("node %d has no PhysicalRect", id)
	}
	return r
}

// physPaddingBox returns the pixels inside id's border.
func physPaddingBox(t *testing.T, tree *Tree, id NodeID) PhysRect {
	t.Helper()
	r := mustPhysRect(t, tree, id)
	b, _ := tree.PhysicalBorder(id)
	return PhysRect{X0: r.X0 + b.Left, Y0: r.Y0 + b.Top, X1: r.X1 - b.Right, Y1: r.Y1 - b.Bottom}
}

// tilingError reports how rects fail to cover box exactly once, or "".
func tilingError(box PhysRect, rects []PhysRect) string {
	area := func(r PhysRect) int { return int(r.X1-r.X0) * int(r.Y1-r.Y0) }
	covered := 0
	for i, r := range rects {
		if r.X0 < box.X0 || r.Y0 < box.Y0 || r.X1 > box.X1 || r.Y1 > box.Y1 || r.X1 < r.X0 || r.Y1 < r.Y0 {
			return fmt.Sprintf("rect %d %+v is outside %+v", i, r, box)
		}
		for j, o := range rects[:i] {
			if max(r.X0, o.X0) < min(r.X1, o.X1) && max(r.Y0, o.Y0) < min(r.Y1, o.Y1) {
				return fmt.Sprintf("rects %d %+v and %d %+v overlap", j, o, i, r)
			}
		}
		covered += area(r)
	}
	if covered != area(box) {
		return fmt.Sprintf("rects cover %d of %d pixels of %+v", covered, area(box), box)
	}
	return ""
}

func assertTiles(t *testing.T, tree *Tree, parent NodeID) {
	t.Helper()
	var rects []PhysRect
	for _, id := range tree.nodes[parent].children {
		rects = append(rects, mustPhysRect(t, tree, id))
	}
	if msg := tilingError(physPaddingBox(t, tree, parent), rects); msg != "" {
		t.Fatalf("children of %d do not tile it at origin %+v: %s", parent, tree.nodes[parent].roundOrigin, msg)
	}
}

// sizeDerivedTilingBreaks reports whether snapping location+size, as the
// commit did before physEnds, would leave a seam or overlap at this origin.
func sizeDerivedTilingBreaks(t *testing.T, tree *Tree, parent NodeID) bool {
	t.Helper()
	snap := func(id NodeID, origin Point[float64]) (PhysRect, Point[float64]) {
		u := &tree.nodes[id].unrounded
		at := Point[float64]{X: origin.X + u.location.X, Y: origin.Y + u.location.Y}
		return PhysRect{
			X0: roundPhysCoord(at.X, 1), Y0: roundPhysCoord(at.Y, 1),
			X1: roundPhysCoord(at.X+u.size.Width, 1), Y1: roundPhysCoord(at.Y+u.size.Height, 1),
		}, at
	}
	box, origin := snap(parent, tree.nodes[parent].roundOrigin)
	b, _ := tree.PhysicalBorder(parent)
	box = PhysRect{X0: box.X0 + b.Left, Y0: box.Y0 + b.Top, X1: box.X1 - b.Right, Y1: box.Y1 - b.Bottom}
	var rects []PhysRect
	for _, id := range tree.nodes[parent].children {
		r, _ := snap(id, origin)
		rects = append(rects, r)
	}
	return tilingError(box, rects) != ""
}

func TestPhysCommitFlexTilesInEveryDirection(t *testing.T) {
	sizeDerivedBreaks := 0
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionColumn, FlexDirectionRowReverse, FlexDirectionColumnReverse} {
			for _, wrap := range []FlexWrap{FlexNoWrap, FlexWrapWrap, FlexWrapReverse} {
				t.Run(fmt.Sprintf("direction=%v/dir=%v/wrap=%v", direction, dir, wrap), func(t *testing.T) {
					tree := NewTree()
					item := DefaultStyle()
					item.FlexGrow = 1
					item.FlexBasis = Length(0)
					if wrap != FlexNoWrap {
						item.FlexShrink = 0
						item.FlexBasis = Percent(19) // Five items per line.
					}
					var items []NodeID
					for range 15 {
						items = append(items, tree.NewLeaf(item, nil))
					}
					s := DefaultStyle()
					s.Direction, s.FlexDirection, s.FlexWrap = direction, dir, wrap
					s.Size = lengthSize(101.25, 87.3)
					s.Border = edges(Length(1))
					root := tree.NewNode(s, items...)
					mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.75})
					assertTiles(t, tree, root)
					forEachTiePhase(tree, root, func() {
						assertTiles(t, tree, root)
						if sizeDerivedTilingBreaks(t, tree, root) {
							sizeDerivedBreaks++
						}
					})
				})
			}
		}
	}
	if sizeDerivedBreaks == 0 {
		t.Error("no tested origin separates end edges from location+size; the phases prove nothing")
	}
}

func TestPhysCommitGridTilesWithOOFAndItems(t *testing.T) {
	line2 := func(start, end int16) Line[GridPlacement] {
		return Line[GridPlacement]{Start: GridPlacementLine(start), End: GridPlacementLine(end)}
	}
	oof := func(columns Line[GridPlacement]) Style {
		s := DefaultStyle()
		s.Position = PositionAbsolute
		s.Inset = edges(Length(0))
		s.GridColumn = columns
		return s
	}
	item := func(columns Line[GridPlacement]) Style {
		s := DefaultStyle()
		s.GridColumn, s.GridRow = columns, line2(1, 2)
		return s
	}
	sevenths := NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(7), TrackFlex(1)))
	for _, tc := range []struct {
		name     string
		columns  GridTemplateTrackList
		children []Style
	}{
		{"items", sevenths, []Style{item(line2(1, 3)), item(line2(3, 4)), item(line2(4, 8))}},
		{"empty tracks between two OOF", sevenths, []Style{oof(line2(1, 4)), oof(line2(4, 8))}},
		{"item and OOF", sevenths, []Style{item(line2(1, 4)), oof(line2(4, 6)), item(line2(6, 8))}},
		// The empty track 2 collapses: line 2 and line 3 coincide.
		{"collapsed track", NewGridTemplateTracks(GridTemplateRepeat(RepeatAutoFit(), TrackMinMax(MinTrackLengthFunc(30), MaxTrackFlexFunc(1)))),
			[]Style{item(line2(1, 2)), item(line2(3, 4)), oof(line2(3, 4))}},
		// Explicit lines -8..-1 are the seven tracks; -9 adds an implicit one.
		{"negative implicit track", sevenths, []Style{item(line2(-9, -7)), oof(line2(1, 4)), item(line2(4, 8))}},
	} {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("%s/direction=%v", tc.name, direction), func(t *testing.T) {
				tree := NewTree()
				var children []NodeID
				for _, s := range tc.children {
					children = append(children, tree.NewLeaf(s, nil))
				}
				s := DefaultStyle()
				s.Display, s.Direction = DisplayGrid, direction
				s.Size = lengthSize(101.25, 40.3)
				s.Border = edges(Length(1))
				s.GridTemplateColumns = tc.columns
				s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)))
				s.GridAutoColumns = NewGridAutoTracks(TrackLength(7.3))
				root := tree.NewNode(s, children...)
				mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.75})
				switch tc.name {
				case "collapsed track":
					// The OOF covers the same collapsed-adjacent track as item 2.
					check := func() {
						if got, want := mustPhysRect(t, tree, children[2]), mustPhysRect(t, tree, children[1]); got != want {
							t.Fatalf("OOF rect %+v, item in the same track %+v", got, want)
						}
						a, b := mustPhysRect(t, tree, children[0]), mustPhysRect(t, tree, children[1])
						if direction.isRTL() {
							a, b = b, a
						}
						if a.X1 != b.X0 {
							t.Fatalf("items around the collapsed track do not meet: %+v %+v", a, b)
						}
					}
					check()
					forEachTiePhase(tree, root, check)
				case "negative implicit track":
					// Line -7 is line 2, so the OOF from line 1 overlaps item 1 by one track.
					check := func() {
						item2, oof := mustPhysRect(t, tree, children[2]), mustPhysRect(t, tree, children[1])
						if direction.isRTL() {
							item2, oof = oof, item2
						}
						if oof.X1 != item2.X0 {
							t.Fatalf("OOF and item do not meet at line 4: %+v %+v", oof, item2)
						}
						first, box := mustPhysRect(t, tree, children[0]), physPaddingBox(t, tree, root)
						if direction.isRTL() && first.X1 != box.X1 || !direction.isRTL() && first.X0 != box.X0 {
							t.Fatalf("implicit track %+v does not start at the content edge of %+v", first, box)
						}
					}
					check()
					forEachTiePhase(tree, root, check)
				default:
					assertTiles(t, tree, root)
					forEachTiePhase(tree, root, func() { assertTiles(t, tree, root) })
				}
			})
		}
	}
}

// TestPhysCommitCachedParentMoves moves a parent whose layout is a cache hit:
// its lines and tracks are not rebuilt, yet its children must still tile it.
func TestPhysCommitCachedParentMoves(t *testing.T) {
	for _, display := range []Display{DisplayFlex, DisplayGrid} {
		t.Run(fmt.Sprint(display), func(t *testing.T) {
			tree := NewTree()
			measured := 0
			item := DefaultStyle()
			item.FlexGrow, item.FlexBasis = 1, Length(0)
			var items []NodeID
			for range 7 {
				items = append(items, tree.NewLeaf(item, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
					measured++
					return Size[float32]{Width: 1, Height: 5}
				})))
			}
			s := DefaultStyle()
			s.Display = display
			s.FlexShrink = 0
			s.Size = lengthSize(101.25, 30)
			s.Border = edges(Length(1))
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(7), TrackFlex(1)))
			parent := tree.NewNode(s, items...)
			spacer := DefaultStyle()
			spacer.FlexShrink = 0
			spacer.Size = lengthSize(10, 10)
			space := tree.NewLeaf(spacer, nil)
			rootStyle := DefaultStyle()
			rootStyle.Size = lengthSize(300, 100)
			root := tree.NewNode(rootStyle, space, parent)
			available, opts := definiteAvailable(300, 100), Options{RoundingScale: 1}
			mustCompute(t, tree, root, available, opts)
			assertTiles(t, tree, parent)
			before := make([]PhysRect, len(items))
			for i, id := range items {
				before[i] = mustPhysRect(t, tree, id)
			}

			measured = 0
			spacer.Size.Width = Length(10.5)
			tree.SetStyle(space, spacer)
			mustCompute(t, tree, root, available, opts)
			// layoutcheck builds measure again to verify the hit.
			if measured != 0 && !layoutCheckEnabled {
				t.Fatalf("moving the parent measured its items %d times; it was not a cache hit", measured)
			}
			assertTiles(t, tree, parent)
			moved := 0
			for i, id := range items {
				if mustPhysRect(t, tree, id) != before[i] {
					moved++
				}
			}
			if moved == 0 {
				t.Fatal("no item moved with its parent")
			}
			compareFreshLayout(t, tree, root, available, opts)
		})
	}
}

// TestPhysCommitAncestorEndOnly changes only the last bit of an ancestor's end
// edge. Descendants on that edge keep their own layout and origin and must
// follow it anyway.
func TestPhysCommitAncestorEndOnly(t *testing.T) {
	tree := NewTree()
	s := DefaultStyle()
	s.FlexGrow = 1
	leaf := tree.NewLeaf(s, nil)
	inner := tree.NewNode(s, leaf)
	outer := tree.NewNode(s, inner)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(100.5, 20)
	root := tree.NewNode(rootStyle, outer)
	mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
	for _, id := range []NodeID{outer, inner, leaf} {
		if got := mustPhysRect(t, tree, id).X1; got != 101 {
			t.Fatalf("node %d X1 = %d, want 101", id, got)
		}
	}

	generation := tree.Generation()
	tree.activeRoundingScale = 1
	layout := tree.nodes[outer].unrounded
	end := tree.physEnd(outer)
	end.X = math.Nextafter(end.X, 0)
	tree.setUnroundedLayout(outer, &layout, end)
	tree.activeRoundingScale = 0
	if !tree.nodes[outer].layoutChanged || tree.physEnd(outer) != end {
		t.Fatal("an end-only change was not stored and marked")
	}
	tree.roundLayout(root, 1, Point[float32]{})
	for _, id := range []NodeID{outer, inner, leaf} {
		if got := mustPhysRect(t, tree, id).X1; got != 100 {
			t.Errorf("node %d X1 = %d after its ancestor's end moved below the tie, want 100", id, got)
		}
		if !tree.ChangedSince(id, generation) {
			t.Errorf("ChangedSince(%d) missed the new PhysicalRect", id)
		}
	}
	if got := mustPhysRect(t, tree, root).X1; got != 101 {
		t.Errorf("root X1 = %d, want 101", got)
	}
}

func TestPhysCommitFlexLinesWithMarginsAndRelativeInsets(t *testing.T) {
	const perRow = 4
	// inset is the relative offset of the two middle items of each row.
	build := func(direction Direction, inset Dimension) (*Tree, NodeID, []NodeID) {
		tree := NewTree()
		plain := DefaultStyle()
		plain.FlexGrow, plain.FlexShrink, plain.FlexBasis = 1, 0, Percent(22)
		indented := plain
		indented.Margin.Top = Length(3.3) // No item edge marks the line start here.
		shifted := plain
		shifted.Inset.Left = inset
		var items []NodeID
		for range 3 {
			items = append(items, tree.NewLeaf(indented, nil), tree.NewLeaf(shifted, nil),
				tree.NewLeaf(shifted, nil), tree.NewLeaf(plain, nil))
		}
		s := DefaultStyle()
		s.Direction, s.FlexWrap = direction, FlexWrapWrap
		s.Size = lengthSize(101.25, 87.3)
		root := tree.NewNode(s, items...)
		mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.75})
		return tree, root, items
	}
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		t.Run(fmt.Sprint(direction), func(t *testing.T) {
			tree, root, items := build(direction, Length(0.7))
			control, controlRoot, controlItems := build(direction, Auto())
			at := func(tree *Tree, id NodeID) line[float64] {
				return line[float64]{start: tree.nodes[id].unrounded.location.X, end: tree.physEnd(id).X}
			}
			for row := range 3 {
				// The neighbor stays where the shifted item would have ended.
				shifted, plain := items[row*perRow+2], items[row*perRow+3]
				got, place := at(tree, plain), at(control, controlItems[row*perRow+2])
				if want := at(control, controlItems[row*perRow+3]); got != want {
					t.Fatalf("row %d: a sibling's inset moved its neighbor to %v, want %v", row, got, want)
				}
				if direction.isRTL() && got.end != place.start || !direction.isRTL() && got.start != place.end {
					t.Fatalf("row %d: neighbor %v does not meet the place of the shifted item %v", row, got, place)
				}
				if got := at(tree, shifted); got == place || math.Abs(got.start-place.start-0.7*1.75) > 1e-6 {
					t.Fatalf("row %d: shifted item at %v, its place is %v", row, got, place)
				}
			}
			check := func() {
				origin := tree.nodes[root].roundOrigin
				commitAt(control, controlRoot, origin.X, origin.Y)
				for row := range 3 {
					rects := make([]PhysRect, perRow)
					for i := range rects {
						rects[i] = mustPhysRect(t, tree, items[row*perRow+i])
					}
					first, a, b, plain := rects[0], rects[1], rects[2], rects[3]
					if direction.isRTL() {
						a, b = b, a
					}
					if a.X1 != b.X0 {
						t.Fatalf("row %d: items with equal insets do not meet: %+v %+v", row, a, b)
					}
					if want := mustPhysRect(t, control, controlItems[row*perRow+3]); plain != want {
						t.Fatalf("row %d: a sibling's inset moved its neighbor to %+v, want %+v", row, plain, want)
					}
					if first.Y1 != a.Y1 || plain.Y0 != a.Y0 || plain.Y1 != a.Y1 {
						t.Fatalf("row %d: items do not share their line: %+v", row, rects)
					}
					if row == 0 {
						continue
					}
					if above := mustPhysRect(t, tree, items[(row-1)*perRow]); above.Y1 != a.Y0 {
						t.Fatalf("row %d starts at %d, the row above ends at %d", row, a.Y0, above.Y1)
					}
				}
			}
			check()
			forEachTiePhase(tree, root, check)
		})
	}
}

// TestPhysCommitGridReclampedItem covers a grid item whose final size is
// clamped after its own children were laid out in a larger one. Their edges
// are not its edges and must not be pulled onto them.
func TestPhysCommitGridReclampedItem(t *testing.T) {
	tree := NewTree()
	child := DefaultStyle()
	child.Size = lengthSize(30, 50.4)
	leaf := tree.NewLeaf(child, nil)
	itemStyle := DefaultStyle()
	itemStyle.AspectRatio = 1
	itemStyle.AlignSelf, itemStyle.JustifySelf = AlignSelfStart, AlignSelfStart
	itemStyle.MaxSize.Height = Length(20)
	itemStyle.FlexDirection = FlexDirectionColumn
	itemStyle.Size.Width = Length(30)
	item := tree.NewNode(itemStyle, leaf)
	s := DefaultStyle()
	s.Display = DisplayGrid
	s.Size = lengthSize(100, 100)
	root := tree.NewNode(s, item)
	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: 1})
	u, end := tree.nodes[leaf].unrounded, tree.physEnd(leaf)
	parent := tree.nodes[item].unrounded.size
	if math.Abs(end.X-parent.Width) < 0.1 && math.Abs(end.Y-parent.Height) < 0.1 {
		t.Fatalf("child ends %+v at its parent's size %+v; nothing was re-clamped", end, parent)
	}
	if got := mustPhysRect(t, tree, leaf); got.X1-got.X0 != roundPhysCoord(u.size.Width, 1) || got.Y1-got.Y0 != roundPhysCoord(u.size.Height, 1) {
		t.Fatalf("child rect %+v, want its own size %+v", got, u.size)
	}
}

func TestPhysCommitBorderAtTie(t *testing.T) {
	// 0.49999999999999994+0.5 rounds to 1, but 0.49999999999999994+2+0.5 is
	// not below 3 either way; snapping both independently depends on the ulp.
	tree := NewTree()
	s := DefaultStyle()
	s.FlexGrow = 1
	leaf := tree.NewLeaf(s, nil)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(40, 20)
	rootStyle.Border = edges(Length(3))
	root := tree.NewNode(rootStyle, leaf)
	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{RoundingScale: 1})
	for _, origin := range []float64{0.5 - 0x1p-53, 0.5 - 0x1p-54, 1e6 + 0.5, -0.5, -0.5 - 0x1p-53, -3.5 + 0x1p-51} {
		commitAt(tree, root, origin, origin)
		if got, want := mustPhysRect(t, tree, leaf), physPaddingBox(t, tree, root); got != want {
			t.Errorf("origin %v: child %+v, parent's padding box %+v", origin, got, want)
		}
		if got := tree.Layout(root).Border; got != (Rect[float32]{Left: 3, Right: 3, Top: 3, Bottom: 3}) {
			t.Errorf("origin %v: Layout border %+v, want 3 on every side", origin, got)
		}
		if got := tree.Layout(leaf).Location; got != (Point[float32]{X: 3, Y: 3}) {
			t.Errorf("origin %v: Layout location %+v, want 3,3", origin, got)
		}
	}
}

// TestPhysCommitKnownOuterSize checks that a container reports the outer size
// it was given: (W-i)+i is not always W in float64.
func TestPhysCommitKnownOuterSize(t *testing.T) {
	drifting := 0
	verify := func(tree *Tree, container, leaf NodeID) bool {
		t.Helper()
		n := &tree.nodes[container]
		outer, padding := n.unrounded.size.Width, n.unrounded.padding
		inset := padding.Left + padding.Right
		drifted := (outer-inset)+inset != outer
		if drifted {
			drifting++
		}
		if got := n.cache.finalLayoutEntry.size.Width; !f64BitEq(got, outer) {
			t.Fatalf("container solved as %v, placed as %v", got, outer)
		}
		frame := newAxisFrame(outer, line[float64]{}, line[float64]{}, horizontalEdges(padding))
		want := frame.content()
		if start, end := tree.nodes[leaf].unrounded.location.X, tree.physEnd(leaf).X; start != want.start || end != want.end {
			t.Fatalf("child spans %v..%v, content box %+v", start, end, want)
		}
		return drifted
	}

	// Deterministic cross-architecture cases where outer is not formed as
	// fl(inset + delta). Without FMA (e.g. js/wasm, non-FMA amd64), flooring a
	// zero flex-basis to inset makes outer = fl(inset + delta), for which
	// (outer-inset)+inset == outer is an IEEE-754 identity; resolving outer via
	// FlexBasis > inset decouples it from inset and guarantees both +1 and -1
	// ULP drift on every IEEE-754 target regardless of FMA.
	for _, tc := range []struct {
		name      string
		rootWidth float32
		scale     float32
		basis     Dimension
		padLeft   Dimension
		padRight  Dimension
	}{
		{"percent padding +1ulp", 120, 1, Percent(21), Percent(1), Percent(2)},
		{"percent padding -1ulp", 120, 1, Percent(21), Percent(1), Percent(6)},
		{"scaled percent padding -1ulp", 101, 1.3, Percent(21), Percent(1), Percent(2)},
		{"scaled percent padding +1ulp", 101, 1.3, Percent(21), Percent(1), Percent(6)},
		{"scaled length padding -1ulp", 101, 1.3, Percent(21), Length(0.1), Length(0.2)},
		{"scaled length padding +1ulp", 101, 1.3, Percent(21), Length(0.1), Length(0.3)},
	} {
		tree := NewTree()
		leafStyle := DefaultStyle()
		leafStyle.FlexGrow = 1
		leaf := tree.NewLeaf(leafStyle, nil)
		otherStyle := DefaultStyle()
		otherStyle.FlexGrow = 1
		otherStyle.FlexBasis = Length(0)
		other := tree.NewLeaf(otherStyle, nil)
		containerStyle := DefaultStyle()
		containerStyle.FlexShrink = 0
		containerStyle.FlexBasis = tc.basis
		containerStyle.Padding.Left, containerStyle.Padding.Right = tc.padLeft, tc.padRight
		container := tree.NewNode(containerStyle, leaf)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(tc.rootWidth, 20)
		root := tree.NewNode(rootStyle, container, other)
		mustCompute(t, tree, root, definiteAvailable(300, 300), Options{RoundingScale: tc.scale})
		if !verify(tree, container, leaf) {
			t.Fatalf("%s: sample did not drift under IEEE-754 float64", tc.name)
		}
	}

	rng := rand.New(rand.NewPCG(7, 11))
	for range 500 {
		tree := NewTree()
		grow := DefaultStyle()
		grow.FlexGrow = 1
		leaf := tree.NewLeaf(grow, nil)
		grow.FlexBasis = Length(0)
		other := tree.NewLeaf(grow, nil)
		grow.FlexGrow = 2
		grow.Padding.Left, grow.Padding.Right = Percent(rng.Float32()*10), Percent(rng.Float32()*10)
		container := tree.NewNode(grow, leaf)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(80+rng.Float32()*100, 20)
		root := tree.NewNode(rootStyle, container, other)
		mustCompute(t, tree, root, definiteAvailable(300, 300), Options{RoundingScale: 1.3})
		verify(tree, container, leaf)
	}
	if drifting == 0 {
		t.Fatal("no sample drifts; the test proves nothing")
	}
}

func TestPhysCommitKeepsRealGaps(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		tree := NewTree()
		capped := DefaultStyle()
		capped.FlexGrow = 1
		capped.MaxSize.Width = Length(49.8)
		a, b := tree.NewLeaf(capped, nil), tree.NewLeaf(capped, nil)
		s := DefaultStyle()
		s.Direction = direction
		s.Size = lengthSize(100, 20)
		root := tree.NewNode(s, a, b)
		mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
		gap := 100 - tree.physEnd(b).X
		if direction.isRTL() {
			gap = tree.nodes[b].unrounded.location.X
		}
		if math.Abs(gap-0.4) > 1e-5 {
			t.Fatalf("direction %v: items underfill by %v, want 0.4", direction, gap)
		}
		// Put the tie inside the gap: it must show as one pixel.
		commitAt(tree, root, 0.7, 0)
		if direction.isRTL() {
			commitAt(tree, root, 0.3, 0)
		}
		ra, rb, box := mustPhysRect(t, tree, a), mustPhysRect(t, tree, b), mustPhysRect(t, tree, root)
		if direction.isRTL() {
			if rb.X0-box.X0 != 1 || rb.X1 != ra.X0 || ra.X1 != box.X1 {
				t.Errorf("RTL: items %+v %+v in %+v, want a 1px gap at the left only", ra, rb, box)
			}
		} else if box.X1-rb.X1 != 1 || ra.X1 != rb.X0 || ra.X0 != box.X0 {
			t.Errorf("LTR: items %+v %+v in %+v, want a 1px gap at the right only", ra, rb, box)
		}
	}
	if got := snapEdge(10.4, edgeTolerance(1000, 1e5), 10, 11); got != 10.4 {
		t.Errorf("snapEdge closed a 0.4px gap: %v", got)
	}
}

func TestSnapEdge(t *testing.T) {
	negZero, inf, nan := math.Copysign(0, -1), math.Inf(1), math.NaN()
	tol := edgeTolerance(0, 100)
	bits := math.Float64bits
	for _, tc := range []struct {
		name    string
		x, tol  float64
		targets []float64
		want    float64
	}{
		{"nearest first", 100, tol, []float64{100 - 0x1p-46, 100 + 0x1p-44}, 100 - 0x1p-46},
		{"nearest last", 100, tol, []float64{100 + 0x1p-44, 100 - 0x1p-46}, 100 - 0x1p-46},
		{"a tie takes the last", 100, tol, []float64{100 - 0x1p-46, 100 + 0x1p-46}, 100 + 0x1p-46},
		{"exact first", 100, tol, []float64{100, 100 + 0x1p-46}, 100},
		{"exact last", 100, tol, []float64{100 + 0x1p-46, 100}, 100},
		{"out of range", 100, tol, []float64{100 + 1e-9, 100 - 1e-9}, 100},
		{"no targets", 100, tol, nil, 100},
		{"NaN target", 100, tol, []float64{nan, 100 + 0x1p-46}, 100 + 0x1p-46},
		{"infinite x", inf, tol, []float64{0, 100}, inf},
		{"NaN x", nan, tol, []float64{0, 1}, nan},
		{"zero takes the target's sign", 0, tol, []float64{negZero, 1}, negZero},
		{"negative zero takes the target's sign", negZero, tol, []float64{0, 1}, 0},
		{"the first zero wins", 0, tol, []float64{negZero, 0}, negZero},
		{"zero tolerance", negZero, 0, []float64{0, 1}, 0},
		{"negative zero tolerance", 1, negZero, []float64{1 + 0x1p-52, 2}, 1},
		{"negative tolerance", 100, -1, []float64{100 + 0x1p-46, 100.5}, 100},
		{"negative tolerance, exact", negZero, -1, []float64{1, 0}, 0},
		{"infinite tolerance", 100, inf, []float64{0, 101}, 100},
		{"infinite tolerance, exact", negZero, inf, []float64{0, 0}, negZero},
		{"negative infinite tolerance, exact", negZero, -inf, []float64{0, 0}, negZero},
		{"NaN tolerance, exact", negZero, nan, []float64{0, 0}, negZero},
	} {
		if got := snapEdge(tc.x, tc.tol, tc.targets...); bits(got) != bits(tc.want) {
			t.Errorf("%s: snapEdge = %v, want %v", tc.name, got, tc.want)
		}
		if len(tc.targets) != 2 {
			continue
		}
		if got := snapEdge2(tc.x, tc.tol, tc.targets[0], tc.targets[1]); bits(got) != bits(tc.want) {
			t.Errorf("%s: snapEdge2 = %v, want %v", tc.name, got, tc.want)
		}
	}

	values := []float64{0, negZero, 0x1p-1074, -0x1p-1074, 1, 1 + 0x1p-52, 1 - 0x1p-53, -1, 1.5, 1e-5, math.MaxFloat64, inf, -inf, nan}
	tolerances := []float64{0, negZero, 0x1p-1074, 0x1p-52, 1e-5, 0.5, math.MaxFloat64, -0x1p-1074, -0x1p-52, -1, -math.MaxFloat64, inf, -inf, nan}
	for _, x := range values {
		for _, tol := range tolerances {
			for _, a := range values {
				for _, b := range values {
					checkSnapEdge(t, x, tol, a, b)
				}
			}
		}
	}
}

// checkSnapEdge checks that both variants agree and follow the definition.
func checkSnapEdge(t *testing.T, x, tol, a, b float64) {
	t.Helper()
	bits := math.Float64bits
	got := snapEdge(x, tol, a, b)
	if got2 := snapEdge2(x, tol, a, b); bits(got2) != bits(got) {
		t.Errorf("snapEdge2(%v, %v, %v, %v) = %v, snapEdge = %v", x, tol, a, b, got2, got)
	}
	want := x
	switch {
	case !isFinite64(tol):
	case x == a:
		want = a
	case x == b:
		want = b
	case math.Abs(x-a) <= tol && !(math.Abs(x-b) <= math.Abs(x-a)):
		want = a
	case math.Abs(x-b) <= tol:
		want = b
	}
	if bits(got) != bits(want) {
		t.Errorf("snapEdge(%v, %v, %v, %v) = %v, want %v", x, tol, a, b, got, want)
	}
}

func TestEdgeTolerance(t *testing.T) {
	// The cap takes over where (ops+4)*magnitude passes 2e10. Most of these
	// products are inexact.
	for _, tc := range []struct {
		ops       int
		magnitude float64
		capped    bool
	}{
		{0, 0, false},
		{10, 101, false},
		{0, 4.9e9, false},
		{0, 5.1e9, true},
		{96, 1.9e8, false},
		{96, 2.1e8, true},
		{100000, 0x1p30, true},
		{28, 0x1p47, true},
		{0, math.MaxFloat64, true},
	} {
		want := float64(tc.ops+4) * 5e-16 * tc.magnitude
		if (want > 1e-5) != tc.capped {
			t.Fatalf("ops %d, magnitude %v: %v is on the wrong side of the cap", tc.ops, tc.magnitude, want)
		}
		if tc.capped {
			want = 1e-5
		}
		if got := edgeTolerance(tc.ops, tc.magnitude); got != want {
			t.Errorf("edgeTolerance(%d, %v) = %v, want %v", tc.ops, tc.magnitude, got, want)
		}
	}
	for _, magnitude := range []float64{math.Inf(1), math.NaN()} {
		tol := edgeTolerance(0, magnitude)
		if isFinite64(tol) {
			t.Errorf("edgeTolerance(0, %v) = %v, want no finite tolerance", magnitude, tol)
		}
		if got := snapEdge(100, tol, 100+0x1p-46); got != 100 {
			t.Errorf("magnitude %v: snapEdge moved to %v", magnitude, got)
		}
		if got := snapEdge2(100, tol, 100+0x1p-46, 101); got != 100 {
			t.Errorf("magnitude %v: snapEdge2 moved to %v", magnitude, got)
		}
	}
}

// TestPhysCommitOOFSharedInsets places boxes of different sizes against one
// inset line, and one on the container's outer border edge.
func TestPhysCommitOOFSharedInsets(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		tree := NewTree()
		oof := func(width float32, right Dimension) NodeID {
			s := DefaultStyle()
			s.Position = PositionAbsolute
			s.Size = lengthSize(width, 10)
			s.Inset.Right = right
			return tree.NewLeaf(s, nil)
		}
		a, b, outer := oof(33.33, Length(1.75)), oof(7.77, Length(1.75)), oof(11.11, Length(-1))
		static := DefaultStyle()
		static.Position = PositionAbsolute
		static.Size = lengthSize(13.3, 10)
		static.AlignSelf = AlignSelfEnd
		atContentEnd := tree.NewLeaf(static, nil)
		fill := DefaultStyle()
		fill.FlexGrow = 1
		flow := tree.NewLeaf(fill, nil)
		s := DefaultStyle()
		s.Direction = direction
		s.Size = lengthSize(101.25, 31.7)
		s.Border = edges(Length(1))
		s.Padding = edges(Length(2.1))
		root := tree.NewNode(s, a, b, outer, atContentEnd, flow)
		mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
		check := func() {
			if ra, rb := mustPhysRect(t, tree, a), mustPhysRect(t, tree, b); ra.X1 != rb.X1 {
				t.Fatalf("boxes with one right inset end at %d and %d", ra.X1, rb.X1)
			}
			if got, want := mustPhysRect(t, tree, outer).X1, mustPhysRect(t, tree, root).X1; got != want {
				t.Fatalf("box on the border edge ends at %d, its container at %d", got, want)
			}
			if got, want := mustPhysRect(t, tree, atContentEnd).Y1, mustPhysRect(t, tree, flow).Y1; got != want {
				t.Fatalf("static box ends at %d, the content box at %d", got, want)
			}
		}
		check()
		forEachTiePhase(tree, root, check)
	}
}

// TestPhysEndWritePaths covers the writers that change a stored layout after
// its edges were first computed.
func TestPhysEndWritePaths(t *testing.T) {
	t.Run("end only", func(t *testing.T) {
		for _, all := range []bool{false, true} {
			tree := NewTree()
			id := tree.NewLeaf(DefaultStyle(), nil)
			tree.activeRoundingScale, tree.roundAll = 1, all
			tree.undoEpoch++
			layout := nodeLayout64{size: Size[float64]{Width: 5}}
			tree.setUnroundedLayout(id, &layout, Point[float64]{X: 5})
			tree.nodes[id].layoutChanged = false
			tree.unroundedUndo = tree.unroundedUndo[:0]
			tree.undoEpoch++
			next := Point[float64]{X: math.Nextafter(5, 6)}
			tree.setUnroundedLayout(id, &layout, next)
			if tree.physEnd(id) != next || len(tree.unroundedUndo) != 1 || tree.unroundedUndo[0].prevEnd != (Point[float64]{X: 5}) {
				t.Errorf("all=%v: end %v undo %+v", all, tree.physEnd(id), tree.unroundedUndo)
			}
			if tree.nodes[id].layoutChanged == all {
				t.Errorf("all=%v: layoutChanged = %v", all, !all)
			}
			tree.setUnroundedLayout(id, &layout, next)
			if len(tree.unroundedUndo) != 1 {
				t.Errorf("all=%v: an identical write was recorded", all)
			}
		}
	})
	t.Run("revalidated overflow", func(t *testing.T) {
		tree := NewTree()
		width := float32(40)
		s := DefaultStyle()
		s.FlexShrink = 0
		s.Size = lengthSize(20.3, 20)
		s.Overflow = Point[Overflow]{X: OverflowHidden, Y: OverflowHidden}
		clipped := tree.NewLeaf(s, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			return Size[float32]{Width: width, Height: 10}
		}))
		root := tree.NewNode(DefaultStyle(), clipped)
		available, opts := definiteAvailable(100, 50), Options{RoundingScale: 1.75}
		mustCompute(t, tree, root, available, opts)
		before, rootGen := tree.physEnd(clipped), tree.nodes[root].cacheGen
		width = 60
		tree.MarkDirty(clipped)
		mustCompute(t, tree, root, available, opts)
		if tree.nodes[root].cacheGen != rootGen {
			t.Fatal("the parent was laid out again; the overflow patch was not exercised")
		}
		if got := tree.physEnd(clipped); before == (Point[float64]{}) || got != before {
			t.Fatalf("patching the overflow changed the end edges from %v to %v", before, got)
		}
		compareFreshLayout(t, tree, root, available, opts)
	})
	t.Run("baseline shim", func(t *testing.T) {
		tree := NewTree()
		var items []NodeID
		for i := range 3 {
			s := DefaultStyle()
			s.Inset.Top = Length(0.35)
			height := 11.1 + float32(i)*3.3
			items = append(items, tree.NewLeaf(s, &testBaselineLeaf{
				measure:   fixedMeasure(10, height),
				baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: height * 0.7, HasFirst: true} },
			}))
		}
		next := DefaultStyle()
		next.GridRow = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
		next.Inset.Top = Length(0.35)
		below := tree.NewLeaf(next, fixedMeasure(10, 10))
		s := DefaultStyle()
		s.Display, s.AlignItems, s.AlignContent = DisplayGrid, AlignItemsBaseline, AlignContentStart
		s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(3), TrackFlex(1)))
		s.Size = lengthSize(101.25, 90)
		root := tree.NewNode(s, append(items, below)...)
		available, opts := definiteAvailable(200, 200), Options{RoundingScale: 1.75}
		mustCompute(t, tree, root, available, opts)
		if first, last := tree.nodes[items[0]].unrounded, tree.nodes[items[2]].unrounded; first.margin.Top < 1 || first.location.Y-last.location.Y < 1 {
			t.Fatalf("no baseline shim was applied: %+v", first)
		}
		for _, id := range items {
			u, end := tree.nodes[id].unrounded, tree.physEnd(id)
			if math.Abs(u.location.Y+u.size.Height-end.Y) > 1e-9 || math.Abs(u.location.X+u.size.Width-end.X) > 1e-9 {
				t.Errorf("item %d ends at %v, location %v size %v", id, end, u.location, u.size)
			}
		}
		// The tallest item defines its row, so it ends where the next one starts.
		check := func() {
			if got, want := mustPhysRect(t, tree, items[2]).Y1, mustPhysRect(t, tree, below).Y0; got != want {
				t.Fatalf("row 1 ends at %d, row 2 starts at %d", got, want)
			}
		}
		check()
		forEachTiePhase(tree, root, check)
		compareFreshLayout(t, tree, root, available, opts)
	})
}

type physSnapshot struct {
	layout      Layout
	rect        PhysRect
	border      Rect[int32]
	okRect      bool
	okBorder    bool
	scale       float32
	origin      Point[float32]
	boxOrigin   Point[float64]
	boxSize     Size[float64]
	collapsed   bool
	unrounded   nodeLayout64
	end         Point[float64]
	roundOrigin Point[float64]
}

func takePhysSnapshot(tree *Tree) []physSnapshot {
	out := make([]physSnapshot, len(tree.nodes))
	for i := range out {
		id, s := NodeID(i), &out[i]
		s.layout = tree.Layout(id)
		s.rect, s.okRect = tree.PhysicalRect(id)
		s.border, s.okBorder = tree.PhysicalBorder(id)
		s.scale, _ = tree.RoundingScale(id)
		s.origin, _ = tree.UnroundedOrigin(id)
		s.boxOrigin, s.boxSize, _ = tree.UnroundedPhysicalBox(id)
		s.collapsed = tree.Collapsed(id)
		s.unrounded, s.end, s.roundOrigin = tree.nodes[id].unrounded, tree.physEnd(id), tree.nodes[id].roundOrigin
	}
	return out
}

func TestPhysEndPanicRollback(t *testing.T) {
	for _, source := range []string{"Measure", "Baselines"} {
		t.Run(source, func(t *testing.T) {
			tree := NewTree()
			grow := DefaultStyle()
			grow.FlexGrow = 1
			grow.Border = edges(Length(1))
			first := tree.NewLeaf(grow, nil)
			armed, sawWrite := false, false
			boom := func(from string) {
				if armed && from == source && len(tree.unroundedUndo) > 0 {
					sawWrite = true
					panic("boom")
				}
			}
			fixed := DefaultStyle()
			fixed.Size.Width = Length(13.3)
			last := tree.NewLeaf(fixed, &testBaselineLeaf{
				measure: func(Size[float32], Size[AvailableSpace]) Size[float32] {
					boom("Measure")
					return Size[float32]{Width: 13.3, Height: 10}
				},
				baselines: func(Size[float32]) LeafBaselines {
					boom("Baselines")
					return LeafBaselines{First: 7, HasFirst: true}
				},
			})
			// The column lays out the grid, then measures the row's leaf.
			tracks := DefaultStyle()
			tracks.Display = DisplayGrid
			tracks.Size.Height = Length(20)
			tracks.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(3), TrackFlex(1)))
			cell := tree.NewLeaf(DefaultStyle(), nil)
			grid := tree.NewNode(tracks, cell)
			rowStyle := DefaultStyle()
			rowStyle.Size.Height = Length(20)
			row := tree.NewNode(rowStyle, first, last)
			rootStyle := DefaultStyle()
			rootStyle.FlexDirection = FlexDirectionColumn
			rootStyle.Size = lengthSize(101.25, 60)
			root := tree.NewNode(rootStyle, grid, row)
			available, opts := definiteAvailable(200, 200), Options{RoundingScale: 1.75}
			mustCompute(t, tree, root, available, opts)
			before := takePhysSnapshot(tree)

			rootStyle.Size.Width = Length(97.7)
			tree.SetStyle(root, rootStyle)
			grow.Border = edges(Length(3))
			tree.SetStyle(first, grow)
			tree.MarkDirty(last)
			armed = true
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_ = tree.Compute(root, available, opts)
			}()
			if recovered != "boom" || !sawWrite {
				t.Fatalf("recovered %v, panicked after a write: %v", recovered, sawWrite)
			}
			for id, want := range before {
				if got := takePhysSnapshot(tree)[id]; got != want {
					t.Errorf("node %d changed across the panic\n got: %+v\nwant: %+v", id, got, want)
				}
			}
			armed = false
			compareFreshLayout(t, tree, root, available, opts)
		})
	}
}

func TestPhysEndHiddenReparentRemove(t *testing.T) {
	available, opts := definiteAvailable(300, 200), Options{RoundingScale: 1.75}
	tree := NewTree()
	s := DefaultStyle()
	s.FlexShrink = 0
	s.Size = lengthSize(40.3, 10)
	a, b, c := tree.NewLeaf(s, nil), tree.NewLeaf(s, nil), tree.NewLeaf(s, nil)
	s.ToolbarItemKind = ToolbarItemCollapsible
	nested := tree.NewNode(s, c)
	boxStyle := DefaultStyle()
	boxStyle.Size = lengthSize(101.25, 40)
	left, right := tree.NewNode(boxStyle, a, b, nested), tree.NewNode(boxStyle)
	root := tree.NewNode(DefaultStyle(), left, right)
	zero := Point[float64]{}
	mustCompute(t, tree, root, available, opts)
	if tree.physEnd(c) == zero || tree.physEnd(nested) == zero {
		t.Fatal("no end edges stored")
	}

	hidden := s
	hidden.Display = DisplayNone
	tree.SetStyle(nested, hidden)
	compareFreshLayout(t, tree, root, available, opts)
	if tree.physEnd(nested) != zero || tree.physEnd(c) != zero {
		t.Errorf("hidden nodes keep end edges %v %v", tree.physEnd(nested), tree.physEnd(c))
	}
	tree.SetStyle(nested, s)
	compareFreshLayout(t, tree, root, available, opts)

	// The third child overflows the toolbar and collapses.
	toolbar := boxStyle
	toolbar.ToolbarOverflow = true
	tree.SetStyle(left, toolbar)
	compareFreshLayout(t, tree, root, available, opts)
	if !tree.Collapsed(nested) || tree.physEnd(nested) != zero || tree.physEnd(c) != zero {
		t.Errorf("collapsed=%v, end edges %v %v", tree.Collapsed(nested), tree.physEnd(nested), tree.physEnd(c))
	}
	tree.SetStyle(left, boxStyle)
	compareFreshLayout(t, tree, root, available, opts)

	tree.SetChildren(right, b, nested)
	compareFreshLayout(t, tree, root, available, opts)

	tree.Remove(c)
	if tree.physEnds[c] != zero {
		t.Errorf("Remove kept end edges %v", tree.physEnds[c])
	}
	reused := tree.NewLeaf(s, nil)
	if reused != c {
		t.Fatalf("NewLeaf returned %d, want the removed ID %d", reused, c)
	}
	tree.SetChildren(nested, reused)
	compareFreshLayout(t, tree, root, available, opts)
}

// TestPhysCommitRandomIncremental mutates random trees and compares every
// stored and public result with a cold layout at fractional scales.
func TestPhysCommitRandomIncremental(t *testing.T) {
	rng := rand.New(rand.NewPCG(136, 2))
	for iteration := range 150 {
		tree := NewTree()
		var ids []NodeID
		var build func(depth int) NodeID
		build = func(depth int) NodeID {
			var id NodeID
			if depth == 0 || rng.IntN(4) == 0 {
				id = tree.NewLeaf(randomTreeStyle(rng), randomTestLeaf(rng, true))
			} else {
				children := make([]NodeID, rng.IntN(5))
				for i := range children {
					children[i] = build(depth - 1)
				}
				id = tree.NewNode(randomTreeStyle(rng), children...)
			}
			ids = append(ids, id)
			return id
		}
		root := build(3)
		opts := Options{
			RoundingScale:  []float32{1, 1.25, 1.3, 1.75}[iteration%4],
			RoundingOrigin: Point[float32]{X: rng.Float32() * 10, Y: rng.Float32() * 10},
		}
		for range 6 {
			compareFreshLayout(t, tree, root, definiteAvailable(300, 200), opts)
			tree.SetStyle(ids[rng.IntN(len(ids))], randomTreeStyle(rng))
			if rng.IntN(3) == 0 {
				opts.RoundingOrigin.X += 0.5
			}
		}
	}
}

func TestPhysCommitSteadyStateAllocs(t *testing.T) {
	tree := NewTree()
	item := DefaultStyle()
	item.FlexGrow, item.FlexShrink, item.FlexBasis = 1, 0, Percent(30)
	oof := DefaultStyle()
	oof.Position = PositionAbsolute
	oof.Inset = edges(Length(1.1))
	container := func(display Display) NodeID {
		s := DefaultStyle()
		s.Display, s.FlexWrap = display, FlexWrapWrap
		s.Size = lengthSize(101.25, 60)
		s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(3), TrackFlex(1)))
		children := []NodeID{tree.NewLeaf(oof, nil)}
		for range 7 {
			children = append(children, tree.NewLeaf(item, nil))
		}
		return tree.NewNode(s, children...)
	}
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(300, 100)
	root := tree.NewNode(rootStyle, container(DisplayFlex), container(DisplayGrid))
	opts := Options{RoundingScale: 1.75}
	padding := 0
	compute := func() {
		padding ^= 1
		rootStyle.Padding.Left = Length(float32(padding) * 0.5)
		rootStyle.Size.Height = Length(100 + float32(padding)*0.3)
		tree.SetStyle(root, rootStyle)
		for _, id := range tree.nodes[root].children {
			tree.MarkDirty(id)
		}
		if err := tree.Compute(root, definiteAvailable(300, 200), opts); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		compute()
	}
	if allocs := testing.AllocsPerRun(50, compute); allocs != 0 {
		t.Errorf("steady-state relayout and commit allocated %v times, want 0", allocs)
	}
}

// TestPhysEdgesShareFrameValues checks the solver side of the identity: edges
// that meet a container's frame are stored with exactly its values.
func TestPhysEdgesShareFrameValues(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 9))
	for range 400 {
		for _, display := range []Display{DisplayFlex, DisplayGrid} {
			tree := NewTree()
			var flow []NodeID
			fill := DefaultStyle()
			fill.FlexGrow, fill.FlexBasis = 1, Length(0)
			for range 7 {
				flow = append(flow, tree.NewLeaf(fill, nil))
			}
			oof := func(inset float32) NodeID {
				s := DefaultStyle()
				s.Position = PositionAbsolute
				s.Inset = edges(Length(inset))
				return tree.NewLeaf(s, nil)
			}
			inside, outside := oof(0), oof(-1)
			s := DefaultStyle()
			s.Display, s.Direction = display, Direction(rng.IntN(2))
			s.Size = randomPercentSize(rng)
			s.Border = edges(Length(1))
			s.Padding = Rect[Dimension]{Left: Percent(rng.Float32() * 5), Right: Percent(rng.Float32() * 5), Top: Percent(rng.Float32() * 5), Bottom: Percent(rng.Float32() * 5)}
			// This gutter has more mantissa bits than the sizes can absorb.
			scale := float32(1)
			if rng.IntN(2) == 0 {
				scale = 1.3
				s.Overflow, s.ScrollbarWidth = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}, 0.3
			}
			// outside covers the whole border box: over borders of whole pixels,
			// or over the scrollbars alone at a scale that makes them inexact.
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(7), TrackFlex(1)))
			s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)))
			container := tree.NewNode(s, append([]NodeID{inside, outside}, flow...)...)
			rootStyle := DefaultStyle()
			rootStyle.Size = lengthSize(317.3, 211.7)
			root := tree.NewNode(rootStyle, container)
			mustCompute(t, tree, root, definiteAvailable(400, 400), Options{RoundingScale: scale})

			u := &tree.nodes[container].unrounded
			gutter := scrollbarInset(Point[float64]{X: u.scrollbarSize.Width, Y: u.scrollbarSize.Height}, s.Direction)
			frame := newBoxFrame(u.size, u.border, gutter, u.padding)
			span := func(ids ...NodeID) Rect[float64] {
				first := tree.nodes[ids[0]].unrounded.location
				r := Rect[float64]{Left: first.X, Top: first.Y}
				for _, id := range ids {
					at, end := tree.nodes[id].unrounded.location, tree.physEnd(id)
					r.Left, r.Top = min(r.Left, at.X), min(r.Top, at.Y)
					r.Right, r.Bottom = max(r.Right, end.X), max(r.Bottom, end.Y)
				}
				return r
			}
			rect := func(x, y line[float64]) Rect[float64] {
				return Rect[float64]{Left: x.start, Right: x.end, Top: y.start, Bottom: y.end}
			}
			if got, want := span(flow...), rect(frame.x.content(), frame.y.content()); got != want {
				t.Fatalf("%v %v: items span %+v, content box %+v", display, s.Direction, got, want)
			}
			if got, want := span(inside), rect(frame.x.scrollport(), frame.y.scrollport()); got != want {
				t.Fatalf("%v %v: inset 0 box %+v, scrollport %+v", display, s.Direction, got, want)
			}
			if got, want := span(outside), (Rect[float64]{Right: u.size.Width, Bottom: u.size.Height}); scale == 1 && got != want {
				t.Fatalf("%v %v: box over the border %+v, border box %+v", display, s.Direction, got, want)
			}
		}
	}
}

// TestPhysEdgesShareOOFLines does the same for the lines an out-of-flow box
// reaches through its own size instead of through the matching inset.
func TestPhysEdgesShareOOFLines(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 9))
	for range 400 {
		tree := NewTree()
		oof := func(left, right, width Dimension) NodeID {
			s := DefaultStyle()
			s.Position = PositionAbsolute
			s.Inset.Left, s.Inset.Right, s.Size.Width = left, right, width
			return tree.NewLeaf(s, nil)
		}
		inset := Length(rng.Float32() * 5)
		stretched := oof(inset, inset, Auto())
		narrow := oof(Auto(), inset, Percent(rng.Float32()*50))
		full := oof(Length(0), Auto(), Percent(100))
		s := DefaultStyle()
		s.Direction = Direction(rng.IntN(2))
		s.Size = randomPercentSize(rng)
		s.Padding = edges(Length(2))
		s.Overflow.Y, s.ScrollbarWidth = OverflowScroll, 0.3
		container := tree.NewNode(s, stretched, narrow, full)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(317.3, 211.7)
		root := tree.NewNode(rootStyle, container)
		mustCompute(t, tree, root, definiteAvailable(400, 400), Options{RoundingScale: 1.3})

		if got, want := tree.physEnd(narrow).X, tree.physEnd(stretched).X; got != want {
			t.Fatalf("direction %v: boxes with one right inset end at %v and %v", s.Direction, got, want)
		}
		u := &tree.nodes[container].unrounded
		gutter := scrollbarInset(Point[float64]{X: u.scrollbarSize.Width}, s.Direction)
		frame := newBoxFrame(u.size, u.border, gutter, u.padding)
		got := line[float64]{start: tree.nodes[full].unrounded.location.X, end: tree.physEnd(full).X}
		if want := frame.x.scrollport(); got != want {
			t.Fatalf("direction %v: full-width box %+v, scrollport %+v", s.Direction, got, want)
		}
	}
}

// TestPhysEdgesShareTrackValues does the same for lines inside a grid, which
// boxes reach through their own size or through a neighboring track.
func TestPhysEdgesShareTrackValues(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 9))
	for range 400 {
		tree := NewTree()
		cell := func(from, to, row int16, position Position) NodeID {
			s := DefaultStyle()
			s.Position = position
			if position == PositionAbsolute {
				s.Inset = edges(Length(0))
			}
			s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(from), End: GridPlacementLine(to)}
			s.GridRow = Line[GridPlacement]{Start: GridPlacementLine(row), End: GridPlacementLine(row + 1)}
			return tree.NewLeaf(s, nil)
		}
		from := int16(1 + rng.IntN(5))
		to := from + 1 + int16(rng.IntN(int(6-from)))
		row := int16(1 + rng.IntN(2))
		item, oof := cell(from, to, row, PositionRelative), cell(from, to, row, PositionAbsolute)
		after, oofAfter := cell(to, 7, row, PositionRelative), cell(to, 7, row, PositionAbsolute)
		below := cell(from, to, row+1, PositionRelative)
		s := DefaultStyle()
		s.Display, s.Direction = DisplayGrid, Direction(rng.IntN(2))
		s.Size = randomPercentSize(rng)
		s.Padding = edges(Percent(rng.Float32() * 5))
		s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(6), TrackFlex(1)))
		s.GridTemplateRows = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(3), TrackFlex(1)))
		grid := tree.NewNode(s, item, oof, after, oofAfter, below)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(317.3, 211.7)
		root := tree.NewNode(rootStyle, grid)
		mustCompute(t, tree, root, definiteAvailable(400, 400), Options{RoundingScale: 1.3})

		at := func(id NodeID) Point[float64] { return tree.nodes[id].unrounded.location }
		for _, pair := range [][2]NodeID{{item, oof}, {after, oofAfter}} {
			if at(pair[0]) != at(pair[1]) || tree.physEnd(pair[0]) != tree.physEnd(pair[1]) {
				t.Fatalf("direction %v, lines %d %d: item %v..%v, OOF in its area %v..%v", s.Direction, from, to,
					at(pair[0]), tree.physEnd(pair[0]), at(pair[1]), tree.physEnd(pair[1]))
			}
		}
		left, right := item, after
		if s.Direction.isRTL() {
			left, right = after, item
		}
		if tree.physEnd(left).X != at(right).X || tree.physEnd(item).Y != at(below).Y {
			t.Fatalf("direction %v, lines %d %d: %v..%v, %v..%v and below %v do not share lines", s.Direction, from, to,
				at(left), tree.physEnd(left), at(right), tree.physEnd(right), at(below))
		}
		u := &tree.nodes[grid].unrounded
		frame := newAxisFrame(u.size.Width, line[float64]{}, line[float64]{}, horizontalEdges(u.padding))
		if content := frame.content(); !s.Direction.isRTL() && tree.physEnd(after).X != content.end || s.Direction.isRTL() && at(after).X != content.start {
			t.Fatalf("direction %v: last track %v..%v, content box %+v", s.Direction, at(after), tree.physEnd(after), content)
		}
	}
}

// randomPercentSize resolves to sizes with full float64 mantissas. Lengths are
// float32, so most sums of them are exact and would hide rounding errors.
func randomPercentSize(rng *rand.Rand) Size[Dimension] {
	return Size[Dimension]{Width: Percent(30 + rng.Float32()*60), Height: Percent(30 + rng.Float32()*60)}
}

// TestPhysCommitInsetsFromSharedEnd right-aligns cards of different widths.
// Their content boxes end at one line, so they must end at one pixel.
func TestPhysCommitInsetsFromSharedEnd(t *testing.T) {
	rng := rand.New(rand.NewPCG(8, 1))
	for range 60 {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			tree := NewTree()
			fill := DefaultStyle()
			fill.FlexGrow = 1
			padding := Percent(rng.Float32() * 5)
			var cards, contents []NodeID
			for range 4 {
				contents = append(contents, tree.NewLeaf(fill, nil))
				s := DefaultStyle()
				s.Direction = direction
				s.Size = lengthSize(30+rng.Float32()*60, 10)
				s.Overflow.Y, s.ScrollbarWidth = OverflowScroll, 3.3
				s.Padding.Left, s.Padding.Right = padding, padding
				cards = append(cards, tree.NewNode(s, contents[len(contents)-1]))
			}
			s := DefaultStyle()
			s.FlexDirection, s.AlignItems = FlexDirectionColumn, AlignItemsFlexEnd
			s.Size = lengthSize(101.25, 50)
			root := tree.NewNode(s, cards...)
			mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.3})
			inset := physPaddingInset(tree, cards[0])
			for _, towards := range []float64{math.Inf(-1), math.Inf(1)} {
				origin := 1000.5 - (tree.physEnd(cards[0]).X - inset)
				for range 4 {
					commitAt(tree, root, origin, 0)
					for _, id := range contents[1:] {
						if got, want := mustPhysRect(t, tree, id).X1, mustPhysRect(t, tree, contents[0]).X1; got != want {
							t.Fatalf("direction %v: content ends at %d and %d", direction, got, want)
						}
					}
					origin = math.Nextafter(origin, towards)
				}
			}
		}
	}
}

// physPaddingInset is the distance between id's right border and content edges.
func physPaddingInset(tree *Tree, id NodeID) float64 {
	u := &tree.nodes[id].unrounded
	if tree.nodes[id].style.Direction.isRTL() {
		return u.padding.Right
	}
	return u.padding.Right + u.scrollbarSize.Width
}
