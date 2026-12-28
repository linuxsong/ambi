package layout

import (
	"math"
	"math/rand/v2"
	"testing"
)

type fixedLeaf struct {
	w, h float32
}

func (l fixedLeaf) Measure(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
	w := l.w
	if known.Width == known.Width {
		w = known.Width
	}
	h := l.h
	if known.Height == known.Height {
		h = known.Height
	}
	return Size[float32]{Width: w, Height: h}
}

func (l fixedLeaf) Baselines(size Size[float32]) LeafBaselines {
	return LeafBaselines{First: size.Height}
}

// wrappingLeaf models a line-wrapping text/inline leaf:
// min-content width = minW, max-content width = maxW (>= minW),
// and height increases when constrained to a narrower width.
type wrappingLeaf struct {
	minW, maxW float32
	baseH      float32
}

func (l wrappingLeaf) Measure(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
	var w float32
	switch {
	case known.Width == known.Width:
		w = known.Width
	case avail.Width.Kind == AvailableMinContent:
		w = l.minW
	case avail.Width.Kind == AvailableMaxContent:
		w = l.maxW
	default:
		w = f32Max(l.minW, f32Min(l.maxW, avail.Width.Value))
	}
	h := l.baseH
	if w < l.maxW && w > 0 {
		lines := float32(math.Ceil(float64(l.maxW / w)))
		if lines > 8 {
			lines = 8
		}
		h = l.baseH * lines
	}
	if known.Height == known.Height {
		h = known.Height
	}
	return Size[float32]{Width: w, Height: h}
}

func (l wrappingLeaf) Baselines(size Size[float32]) LeafBaselines {
	return LeafBaselines{First: size.Height}
}

func approxEqF32(a, b, tol float32) bool {
	if math.IsInf(float64(a), 1) && math.IsInf(float64(b), 1) {
		return true
	}
	if math.IsInf(float64(a), 1) || math.IsInf(float64(b), 1) {
		return false
	}
	return absf(a-b) <= tol
}

func assertObs(t *testing.T, name string, got ObservedConstraints, minW, maxW, minH, maxH float32, active bool) {
	t.Helper()
	if got.Active != active {
		t.Fatalf("%s: Active = %v, want %v (got %+v)", name, got.Active, active, got)
	}
	if !active {
		return
	}
	if !approxEqF32(got.MinWidth, minW, 1e-3) || !approxEqF32(got.MaxWidth, maxW, 1e-3) ||
		!approxEqF32(got.MinHeight, minH, 1e-3) || !approxEqF32(got.MaxHeight, maxH, 1e-3) {
		t.Fatalf("%s: got [%v..%v] x [%v..%v], want [%v..%v] x [%v..%v]",
			name, got.MinWidth, got.MaxWidth, got.MinHeight, got.MaxHeight, minW, maxW, minH, maxH)
	}
}

func mkStyle(mut func(*Style)) Style {
	s := DefaultStyle()
	if mut != nil {
		mut(&s)
	}
	return s
}

func mustComputeObs(t *testing.T, tr *Tree, root NodeID, avail Size[AvailableSpace]) {
	t.Helper()
	if err := tr.Compute(root, avail, Options{}); err != nil {
		t.Fatalf("Compute failed: %v", err)
	}
}

func TestObserveConstraintsLedgerAndInvalidIDs(t *testing.T) {
	tr := NewTree()
	tr.ObserveConstraints(NodeID(999), true)
	tr.ObserveConstraints(NodeID(999), false)
	if obs := tr.ObservedConstraints(NodeID(999)); obs.Active {
		t.Fatalf("invalid ID should return inactive constraints: %+v", obs)
	}
	if tr.err != nil {
		t.Fatalf("ObserveConstraints on invalid ID set err: %v", tr.err)
	}
	if len(tr.observedConstraints) != 0 || tr.observedSubtree != nil || tr.observedFeedForward != nil {
		t.Fatalf("zero-observer fast path polluted maps")
	}

	root := tr.NewNode(mkStyle(func(s *Style) { s.Size = Size[Dimension]{Width: Length(300), Height: Length(200)} }))
	mid := tr.NewNode(DefaultStyle())
	leaf := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid }))
	tr.SetChildren(mid, leaf)
	tr.SetChildren(root, mid)

	tr.ObserveConstraints(leaf, true)
	tr.ObserveConstraints(leaf, true)
	if tr.observedSubtree[leaf] != 1 || tr.observedSubtree[mid] != 1 || tr.observedSubtree[root] != 1 {
		t.Fatalf("unexpected observedSubtree after enable: %v", tr.observedSubtree)
	}

	tr.SetChildren(mid)
	if tr.observedSubtree[mid] != 0 || tr.observedSubtree[root] != 0 || tr.observedSubtree[leaf] != 1 {
		t.Fatalf("unexpected observedSubtree after detach: %v", tr.observedSubtree)
	}
	tr.SetChildren(root, mid, leaf)
	if tr.observedSubtree[root] != 1 || tr.observedSubtree[mid] != 0 || tr.observedSubtree[leaf] != 1 {
		t.Fatalf("unexpected observedSubtree after reparent: %v", tr.observedSubtree)
	}

	if err := tr.Compute(root, Size[AvailableSpace]{Width: Definite(300), Height: Definite(200)}, Options{}); err != nil {
		t.Fatalf("Compute: %v", err)
	}
	if !tr.ObservedConstraints(leaf).Active {
		t.Fatalf("expected active observed constraints after Compute")
	}

	tr.InvalidateAll()
	if tr.ObservedConstraints(leaf).Active {
		t.Fatalf("expected inactive after InvalidateAll")
	}
	if len(tr.observedFeedForward) != 0 {
		t.Fatalf("expected empty observedFeedForward after InvalidateAll")
	}

	tr.Remove(leaf)
	if len(tr.observedConstraints) != 0 || len(tr.observedSubtree) != 0 {
		t.Fatalf("expected clean ledger after Remove: obs=%v sub=%v", tr.observedConstraints, tr.observedSubtree)
	}
	tr.ObserveConstraints(leaf, true)
	if tr.ObservedConstraints(leaf).Active {
		t.Fatalf("stale removed ID should remain inactive")
	}

	tr.ObserveConstraints(mid, true)
	tr.Reset()
	if len(tr.observedConstraints) != 0 || len(tr.observedSubtree) != 0 || len(tr.observedFeedForward) != 0 {
		t.Fatalf("expected empty observation maps after Reset")
	}
}

func TestObservedConstraintsFourQuadrantsAndSolvers(t *testing.T) {
	inf := float32(math.Inf(1))

	t.Run("RootQuadrantsAndPaddingScrollMinMaxLocked", func(t *testing.T) {
		tr := NewTree()
		rTight := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(200), Height: Length(100)}
			s.Padding = Rect[Dimension]{Left: Length(10), Right: Length(20), Top: Length(5), Bottom: Length(15)}
		}))
		tr.ObserveConstraints(rTight, true)
		mustComputeObs(t, tr, rTight, Size[AvailableSpace]{Width: Definite(500), Height: Definite(500)})
		assertObs(t, "root tight padded", tr.ObservedConstraints(rTight), 170, 170, 80, 80, true)

		rScroll := tr.NewNode(mkStyle(func(s *Style) {
			s.MaxSize = Size[Dimension]{Width: Length(320), Height: Auto()}
			s.Overflow = Point[Overflow]{X: OverflowVisible, Y: OverflowScroll}
		}))
		tr.ObserveConstraints(rScroll, true)
		mustComputeObs(t, tr, rScroll, Size[AvailableSpace]{Width: Definite(500), Height: Definite(400)})
		assertObs(t, "root bounded loose x scroll y", tr.ObservedConstraints(rScroll), 0, 320, 0, inf, true)

		rMinOnly := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.MinSize = Size[Dimension]{Width: Length(120), Height: Length(60)}
		}))
		tr.ObserveConstraints(rMinOnly, true)
		mustComputeObs(t, tr, rMinOnly, Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()})
		assertObs(t, "root min-only unbounded", tr.ObservedConstraints(rMinOnly), 120, inf, 60, inf, true)

		parent := tr.NewNode(DefaultStyle())
		locked := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Percent(0.5), Height: Percent(0.5)}
			s.MinSize = Size[Dimension]{Width: Length(100), Height: Length(80)}
			s.MaxSize = Size[Dimension]{Width: Length(60), Height: Length(80)}
		}))
		tr.SetChildren(parent, locked)
		tr.ObserveConstraints(locked, true)
		mustComputeObs(t, tr, parent, Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()})
		assertObs(t, "minMaxLocked with unknown pct pref", tr.ObservedConstraints(locked), 100, 100, 80, 80, true)

		hidden := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayNone }))
		tr.SetChildren(parent, hidden)
		tr.ObserveConstraints(hidden, true)
		mustComputeObs(t, tr, parent, Size[AvailableSpace]{Width: Definite(300), Height: Definite(200)})
		assertObs(t, "display none", tr.ObservedConstraints(hidden), 0, 0, 0, 0, false)
	})

	t.Run("FlexboxSingleGrowAutoDualFlex1AndSidebar", func(t *testing.T) {
		tr := NewTree()
		row := tr.NewNode(mkStyle(func(s *Style) {
			s.Size = Size[Dimension]{Width: Length(400), Height: Length(120)}
		}))
		single := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.FlexGrow = 1
			s.FlexShrink = 1
			s.FlexBasis = Auto()
		}))
		tr.SetChildren(row, single)
		tr.ObserveConstraints(single, true)
		mustComputeObs(t, tr, row, Size[AvailableSpace]{Width: Definite(400), Height: Definite(120)})
		assertObs(t, "single Grow(1).BasisAuto()", tr.ObservedConstraints(single), 400, 400, 120, 120, true)

		a := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid; s.FlexGrow = 1; s.FlexShrink = 1; s.FlexBasis = Length(0) }))
		b := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid; s.FlexGrow = 1; s.FlexShrink = 1; s.FlexBasis = Length(0) }))
		tr.SetChildren(row, a, b)
		tr.ObserveConstraints(a, true)
		tr.ObserveConstraints(b, true)
		mustComputeObs(t, tr, row, Size[AvailableSpace]{Width: Definite(400), Height: Definite(120)})
		assertObs(t, "dual Flex1 a", tr.ObservedConstraints(a), 200, 200, 120, 120, true)
		assertObs(t, "dual Flex1 b", tr.ObservedConstraints(b), 200, 200, 120, 120, true)

		sideFixed := tr.NewNode(mkStyle(func(s *Style) { s.Size = Size[Dimension]{Width: Length(100), Height: Auto()}; s.FlexShrink = 0 }))
		mainAuto := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid; s.FlexGrow = 1; s.FlexShrink = 1; s.FlexBasis = Auto() }))
		tr.SetChildren(row, sideFixed, mainAuto)
		tr.ObserveConstraints(mainAuto, true)
		mustComputeObs(t, tr, row, Size[AvailableSpace]{Width: Definite(400), Height: Definite(120)})
		assertObs(t, "sidebar(shrink=0)+main(grow=1,auto)", tr.ObservedConstraints(mainAuto), 300, 300, 120, 120, true)

		sideShrink := tr.NewNode(mkStyle(func(s *Style) { s.Size = Size[Dimension]{Width: Length(100), Height: Auto()}; s.FlexShrink = 1 }))
		tr.SetChildren(row, sideShrink, mainAuto)
		mustComputeObs(t, tr, row, Size[AvailableSpace]{Width: Definite(400), Height: Definite(120)})
		obs := tr.ObservedConstraints(mainAuto)
		if !obs.Active || obs.MinWidth == obs.MaxWidth {
			t.Fatalf("expected Loose width when sibling can shrink: %+v", obs)
		}
		assertObs(t, "sidebar(shrink=1)+main cross stays tight", obs, 0, inf, 120, 120, true)

		g1 := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid; s.FlexGrow = 1; s.FlexShrink = 1; s.FlexBasis = Auto() }))
		g2 := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid; s.FlexGrow = 1; s.FlexShrink = 1; s.FlexBasis = Auto() }))
		tr.SetChildren(row, g1, g2)
		tr.ObserveConstraints(g1, true)
		mustComputeObs(t, tr, row, Size[AvailableSpace]{Width: Definite(400), Height: Definite(120)})
		assertObs(t, "dual Grow(1).BasisAuto()", tr.ObservedConstraints(g1), 0, inf, 120, 120, true)
	})

	t.Run("FlexToolbarOverflowCollapse", func(t *testing.T) {
		tr := NewTree()
		bar := tr.NewNode(mkStyle(func(s *Style) {
			s.ToolbarOverflow = true
			s.Size = Size[Dimension]{Width: Length(150), Height: Length(40)}
		}))
		keep := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(100), Height: Length(40)}
			s.FlexShrink = 0
			s.ToolbarItemKind = ToolbarItemCollapsible
			s.ToolbarPriority = 10
		}))
		drop := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(100), Height: Length(40)}
			s.FlexShrink = 0
			s.ToolbarItemKind = ToolbarItemCollapsible
			s.ToolbarPriority = 1
		}))
		tr.SetChildren(bar, keep, drop)
		tr.ObserveConstraints(keep, true)
		tr.ObserveConstraints(drop, true)
		mustComputeObs(t, tr, bar, Size[AvailableSpace]{Width: Definite(150), Height: Definite(40)})
		assertObs(t, "toolbar kept fixed item", tr.ObservedConstraints(keep), 100, 100, 40, 40, true)
		assertObs(t, "toolbar collapsed item", tr.ObservedConstraints(drop), 0, 0, 0, 0, false)
	})

	t.Run("GridStretchedSingleAutoFrDistributedAndMaxContent", func(t *testing.T) {
		tr := NewTree()
		g := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(360), Height: Length(180)}
		}))
		child := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid }))
		tr.SetChildren(g, child)
		tr.ObserveConstraints(child, true)
		mustComputeObs(t, tr, g, Size[AvailableSpace]{Width: Definite(360), Height: Definite(180)})
		assertObs(t, "grid single auto track tight", tr.ObservedConstraints(child), 360, 360, 180, 180, true)

		gMaxC := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(360), Height: Length(180)}
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackMinMax(MinTrackMaxContentFunc(), MaxTrackAutoFunc())))
		}))
		cMaxC := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid }))
		tr.SetChildren(gMaxC, cMaxC)
		tr.ObserveConstraints(cMaxC, true)
		mustComputeObs(t, tr, gMaxC, Size[AvailableSpace]{Width: Definite(360), Height: Definite(180)})
		obs := tr.ObservedConstraints(cMaxC)
		if !obs.Active || obs.MinWidth == obs.MaxWidth {
			t.Fatalf("minmax(max-content, auto) must not be tight on width: %+v", obs)
		}

		gFr := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(360), Height: Length(180)}
			s.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackLength(100)),
				GridTemplateSingle(TrackFlex(1)),
			)
			s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))
		}))
		cFr := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementAuto()}
		}))
		cFixedInAuto := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(80), Height: Length(50)}
		}))
		tr.SetChildren(gFr, cFixedInAuto, cFr)
		tr.ObserveConstraints(cFr, true)
		tr.ObserveConstraints(cFixedInAuto, true)
		mustComputeObs(t, tr, gFr, Size[AvailableSpace]{Width: Definite(360), Height: Definite(180)})
		assertObs(t, "grid 1fr column", tr.ObservedConstraints(cFr), 260, 260, 180, 180, true)
		assertObs(t, "grid explicit child size", tr.ObservedConstraints(cFixedInAuto), 80, 80, 50, 50, true)

		gDist := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
			s.JustifyContent = AlignContentSpaceBetween.Safe()
			s.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackLength(100)),
				GridTemplateSingle(TrackAuto()),
			)
		}))
		cSpan := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(3)}
		}))
		tr.SetChildren(gDist, cSpan)
		tr.ObserveConstraints(cSpan, true)
		mustComputeObs(t, tr, gDist, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)})
		obsDist := tr.ObservedConstraints(cSpan)
		if !obsDist.Active || obsDist.MinWidth == obsDist.MaxWidth {
			t.Fatalf("distributed span over intrinsic track must not be tight: %+v", obsDist)
		}
	})

	t.Run("OutOfFlowInsetsAndAuto", func(t *testing.T) {
		tr := NewTree()
		parent := tr.NewNode(mkStyle(func(s *Style) {
			s.Size = Size[Dimension]{Width: Length(500), Height: Length(300)}
		}))
		oofTight := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Position = PositionAbsolute
			s.Inset = Rect[Dimension]{Left: Length(20), Right: Length(30), Top: Length(10), Bottom: Length(40)}
		}))
		oofLoose := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Position = PositionAbsolute
			s.Inset = Rect[Dimension]{Left: Length(20), Top: Length(10), Right: Auto(), Bottom: Auto()}
			s.MaxSize = Size[Dimension]{Width: Length(240), Height: Auto()}
		}))
		tr.SetChildren(parent, oofTight, oofLoose)
		tr.ObserveConstraints(oofTight, true)
		tr.ObserveConstraints(oofLoose, true)
		mustComputeObs(t, tr, parent, Size[AvailableSpace]{Width: Definite(500), Height: Definite(300)})
		assertObs(t, "oof inset tight", tr.ObservedConstraints(oofTight), 450, 450, 250, 250, true)
		assertObs(t, "oof loose maxW", tr.ObservedConstraints(oofLoose), 0, 240, 0, 290, true)

		oofScroll := tr.NewNode(mkStyle(func(s *Style) {
			s.Display = DisplayGrid
			s.Position = PositionAbsolute
			s.Inset = Rect[Dimension]{Left: Length(20), Top: Length(10), Right: Auto(), Bottom: Auto()}
			s.MaxSize = Size[Dimension]{Width: Length(240), Height: Auto()}
			s.Overflow = Point[Overflow]{X: OverflowVisible, Y: OverflowScroll}
		}))
		tr.SetChildren(parent, oofTight, oofLoose, oofScroll)
		tr.ObserveConstraints(oofScroll, true)
		mustComputeObs(t, tr, parent, Size[AvailableSpace]{Width: Definite(500), Height: Definite(300)})
		assertObs(t, "oof loose scroll y", tr.ObservedConstraints(oofScroll), 0, 240, 0, inf, true)
	})
}

func TestObservedConstraintsCacheEquivalenceAndRevalidateCutoff(t *testing.T) {
	tr := NewTree()
	root := tr.NewNode(mkStyle(func(s *Style) {
		s.Size = Size[Dimension]{Width: Length(400), Height: Length(200)}
	}))
	box := tr.NewNode(mkStyle(func(s *Style) {
		s.Display = DisplayGrid
		s.FlexGrow = 1
		s.FlexShrink = 1
		s.FlexBasis = Length(0)
	}))
	leaf := tr.NewLeaf(DefaultStyle(), fixedLeaf{w: 40, h: 20})
	tr.SetChildren(box, leaf)
	tr.SetChildren(root, box)
	tr.ObserveConstraints(box, true)

	if err := tr.Compute(root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(200)}, Options{}); err != nil {
		t.Fatalf("Compute 1: %v", err)
	}
	assertObs(t, "initial 400x200", tr.ObservedConstraints(box), 400, 400, 200, 200, true)

	tr.SetLeaf(leaf, fixedLeaf{w: 60, h: 30})
	tr.MarkDirty(leaf)
	if err := tr.Compute(root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(200)}, Options{}); err != nil {
		t.Fatalf("Compute 2 (revalidate cutoff): %v", err)
	}
	assertObs(t, "after revalidate cutoff", tr.ObservedConstraints(box), 400, 400, 200, 200, true)

	tr.SetStyle(root, mkStyle(func(s *Style) {
		s.Size = Size[Dimension]{Width: Length(520), Height: Length(260)}
	}))
	if err := tr.Compute(root, Size[AvailableSpace]{Width: Definite(520), Height: Definite(260)}, Options{}); err != nil {
		t.Fatalf("Compute 3 (resize): %v", err)
	}
	assertObs(t, "after resize 520x260", tr.ObservedConstraints(box), 520, 520, 260, 260, true)

	other := tr.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid; s.FlexGrow = 1; s.FlexShrink = 1; s.FlexBasis = Length(0) }))
	tr.SetChildren(root, box, other)
	if err := tr.Compute(root, Size[AvailableSpace]{Width: Definite(520), Height: Definite(260)}, Options{}); err != nil {
		t.Fatalf("Compute 4: %v", err)
	}
	tr.ObserveConstraints(other, true)
	if err := tr.Compute(root, Size[AvailableSpace]{Width: Definite(520), Height: Definite(260)}, Options{}); err != nil {
		t.Fatalf("Compute 5 (late observe): %v", err)
	}
	assertObs(t, "late observe other", tr.ObservedConstraints(other), 260, 260, 260, 260, true)
	assertObs(t, "box after split", tr.ObservedConstraints(box), 260, 260, 260, 260, true)
}

type randTreeSpec struct {
	rootAvail Size[AvailableSpace]
	styles    []Style
	children  [][]int
	leaves    []Leaf
	obsIdx    int
}

func genRandomDim(rng *rand.Rand, allowPct bool, maxPx float32) Dimension {
	r := rng.IntN(10)
	switch {
	case r < 5:
		return Auto()
	case r < 8 || !allowPct:
		return Length(float32(rng.IntN(int(maxPx) + 1)))
	default:
		return Percent(float32(rng.IntN(9)+1) * 0.1)
	}
}

func genRandomEdges(rng *rand.Rand, maxPx float32, allowPct bool) Rect[Dimension] {
	if rng.IntN(3) != 0 {
		return Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
	}
	pick := func() Dimension {
		if allowPct && rng.IntN(5) == 0 {
			return Percent(float32(rng.IntN(15)) * 0.01)
		}
		return Length(float32(rng.IntN(int(maxPx) + 1)))
	}
	return Rect[Dimension]{Left: pick(), Right: pick(), Top: pick(), Bottom: pick()}
}

func genRandomTrack(rng *rand.Rand) GridTemplateComponent {
	switch rng.IntN(8) {
	case 0:
		return GridTemplateSingle(TrackLength(float32(40 + rng.IntN(160))))
	case 1:
		return GridTemplateSingle(TrackFlex(float32(1 + rng.IntN(3))))
	case 2:
		return GridTemplateSingle(TrackAuto())
	case 3:
		return GridTemplateSingle(TrackPercent(float32(2+rng.IntN(4)) * 0.1))
	case 4:
		return GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(float32(20+rng.IntN(60))), MaxTrackFlexFunc(1)))
	case 5:
		return GridTemplateSingle(TrackMinMax(MinTrackMaxContentFunc(), MaxTrackAutoFunc()))
	case 6:
		return GridTemplateSingle(TrackFitContentLength(float32(80 + rng.IntN(160))))
	default:
		return GridTemplateSingle(TrackMinMax(MinTrackAutoFunc(), MaxTrackLengthFunc(float32(80+rng.IntN(120)))))
	}
}

func genRandomAlignContent(rng *rand.Rand) AlignContent {
	vals := []AlignContent{
		AlignContentNormal, AlignContentStretch, AlignContentStart, AlignContentCenter,
		AlignContentSpaceBetween, AlignContentSpaceBetween.Safe(), AlignContentSpaceEvenly,
	}
	return vals[rng.IntN(len(vals))]
}

func genRandomAlignItems(rng *rand.Rand) AlignItems {
	vals := []AlignItems{
		AlignItemsNormal, AlignItemsStretch, AlignItemsStart, AlignItemsCenter, AlignItemsEnd,
	}
	return vals[rng.IntN(len(vals))]
}

func genRandomStyle(rng *rand.Rand, isRoot, isObserved bool) Style {
	s := DefaultStyle()
	s.Size = Size[Dimension]{Width: genRandomDim(rng, !isRoot, 260), Height: genRandomDim(rng, !isRoot, 200)}
	s.Padding = genRandomEdges(rng, 16, !isRoot)
	s.Border = genRandomEdges(rng, 6, false)
	if rng.IntN(4) == 0 {
		s.MinSize.Width = genRandomDim(rng, !isRoot, 140)
	}
	if rng.IntN(4) == 0 {
		s.MaxSize.Width = genRandomDim(rng, !isRoot, 260)
	}
	if rng.IntN(4) == 0 {
		s.MinSize.Height = genRandomDim(rng, !isRoot, 120)
	}
	if rng.IntN(4) == 0 {
		s.MaxSize.Height = genRandomDim(rng, !isRoot, 220)
	}
	if rng.IntN(5) == 0 {
		s.BoxSizing = ContentBox
	}
	if rng.IntN(6) == 0 {
		s.AspectRatio = float32(rng.IntN(3)+1) / 2
	}
	if rng.IntN(6) == 0 {
		s.Overflow.X = OverflowScroll
	}
	if rng.IntN(6) == 0 {
		s.Overflow.Y = OverflowScroll
	}
	if !isRoot && rng.IntN(6) == 0 {
		s.Margin = genRandomEdges(rng, 12, true)
	}
	if !isRoot && rng.IntN(8) == 0 {
		s.Position = PositionAbsolute
		s.Inset = Rect[Dimension]{
			Left:   genRandomDim(rng, true, 40),
			Right:  genRandomDim(rng, true, 40),
			Top:    genRandomDim(rng, true, 40),
			Bottom: genRandomDim(rng, true, 40),
		}
	}

	if isObserved {
		if rng.IntN(3) == 0 {
			s.Display = DisplayFlex
			if rng.IntN(2) == 0 {
				s.FlexDirection = FlexDirectionColumn
			}
		} else {
			s.Display = DisplayGrid
		}
		if rng.IntN(2) == 0 {
			s.FlexGrow = float32(rng.IntN(3))
		}
		s.FlexShrink = float32(rng.IntN(2))
		s.FlexBasis = genRandomDim(rng, true, 120)
		s.AlignSelf = AlignSelf(genRandomAlignItems(rng))
		s.JustifySelf = AlignSelf(genRandomAlignItems(rng))
		return s
	}

	if rng.IntN(2) == 0 {
		s.Display = DisplayFlex
		if rng.IntN(2) == 0 {
			s.FlexDirection = FlexDirectionColumn
		}
		switch rng.IntN(6) {
		case 0:
			s.FlexWrap = FlexWrapWrap
		case 1:
			s.ToolbarOverflow = true
		}
		s.AlignItems = genRandomAlignItems(rng)
		s.AlignContent = genRandomAlignContent(rng)
		s.Gap = Size[Dimension]{Width: Length(float32(rng.IntN(3) * 4)), Height: Length(float32(rng.IntN(3) * 4))}
	} else {
		s.Display = DisplayGrid
		cols := 1 + rng.IntN(2)
		rows := 1 + rng.IntN(2)
		colComps := make([]GridTemplateComponent, cols)
		for i := range colComps {
			colComps[i] = genRandomTrack(rng)
		}
		rowComps := make([]GridTemplateComponent, rows)
		for i := range rowComps {
			rowComps[i] = genRandomTrack(rng)
		}
		s.GridTemplateColumns = NewGridTemplateTracks(colComps...)
		s.GridTemplateRows = NewGridTemplateTracks(rowComps...)
		s.AlignItems = genRandomAlignItems(rng)
		s.JustifyItems = genRandomAlignItems(rng)
		s.AlignContent = genRandomAlignContent(rng)
		s.JustifyContent = genRandomAlignContent(rng)
		s.Gap = Size[Dimension]{Width: Length(float32(rng.IntN(3) * 4)), Height: Length(float32(rng.IntN(3) * 4))}
	}
	if !isRoot {
		s.FlexGrow = float32(rng.IntN(3))
		s.FlexShrink = float32(rng.IntN(2))
		s.FlexBasis = genRandomDim(rng, true, 120)
		s.AlignSelf = AlignSelf(genRandomAlignItems(rng))
		s.JustifySelf = AlignSelf(genRandomAlignItems(rng))
	}
	return s
}

func buildRandomMixedTreeSpec(rng *rand.Rand) randTreeSpec {
	availAxis := func() AvailableSpace {
		switch rng.IntN(4) {
		case 0:
			return MaxContent()
		default:
			return Definite(float32(160 + rng.IntN(440)))
		}
	}
	spec := randTreeSpec{
		rootAvail: Size[AvailableSpace]{Width: availAxis(), Height: availAxis()},
	}
	depth := 1 + rng.IntN(3)
	addNode := func(st Style, leaf Leaf) int {
		idx := len(spec.styles)
		spec.styles = append(spec.styles, st)
		spec.children = append(spec.children, nil)
		spec.leaves = append(spec.leaves, leaf)
		return idx
	}

	cur := addNode(genRandomStyle(rng, true, false), nil)
	for d := range depth {
		numSibs := rng.IntN(3)
		obsPos := rng.IntN(numSibs + 1)
		var nextParent int
		for s := 0; s <= numSibs; s++ {
			if s == obsPos {
				isObs := d == depth-1
				child := addNode(genRandomStyle(rng, false, isObs), nil)
				spec.children[cur] = append(spec.children[cur], child)
				nextParent = child
				if isObs {
					spec.obsIdx = child
				}
			} else {
				st := genRandomStyle(rng, false, false)
				st.Display = DisplayFlex
				var lf Leaf
				if rng.IntN(2) == 0 {
					lf = fixedLeaf{w: float32(10 + rng.IntN(140)), h: float32(10 + rng.IntN(90))}
				} else {
					minW := float32(10 + rng.IntN(50))
					lf = wrappingLeaf{minW: minW, maxW: minW + float32(40+rng.IntN(160)), baseH: float32(12 + rng.IntN(20))}
				}
				sib := addNode(st, lf)
				spec.children[cur] = append(spec.children[cur], sib)
			}
		}
		cur = nextParent
	}
	initChild := addNode(DefaultStyle(), fixedLeaf{w: 20, h: 15})
	spec.children[spec.obsIdx] = []int{initChild}
	return spec
}

func instantiateTree(spec *randTreeSpec, obsChildLeaf Leaf) (*Tree, NodeID, NodeID, NodeID) {
	tr := NewTree()
	ids := make([]NodeID, len(spec.styles))
	for i := range spec.styles {
		st := spec.styles[i]
		if spec.leaves[i] != nil {
			ids[i] = tr.NewLeaf(st, spec.leaves[i])
		} else {
			ids[i] = tr.NewNode(st)
		}
	}
	for parentIdx, kids := range spec.children {
		if len(kids) == 0 {
			continue
		}
		cids := make([]NodeID, len(kids))
		for j, k := range kids {
			cids[j] = ids[k]
		}
		tr.SetChildren(ids[parentIdx], cids...)
	}
	obsID := ids[spec.obsIdx]
	obsChildID := ids[spec.children[spec.obsIdx][0]]
	if obsChildLeaf != nil {
		tr.SetLeaf(obsChildID, obsChildLeaf)
	}
	tr.ObserveConstraints(obsID, true)
	return tr, ids[0], obsID, obsChildID
}

func TestObservedConstraintsRandomMixedTreeFixedPoint(t *testing.T) {
	const numTrees = 5500
	rng := rand.New(rand.NewPCG(0x4d14d200, 0x20261229))

	tightXCount, tightYCount, looseBoundedCount, unboundedCount := 0, 0, 0, 0

	for iter := range numTrees {
		spec := buildRandomMixedTreeSpec(rng)
		tr, rootID, obsID, obsChildID := instantiateTree(&spec, nil)
		if err := tr.Compute(rootID, spec.rootAvail, Options{}); err != nil {
			t.Fatalf("tree %d: Compute failed: %v", iter, err)
		}
		obs := tr.ObservedConstraints(obsID)
		if !obs.Active {
			if tr.Collapsed(obsID) {
				continue
			}
			t.Fatalf("tree %d: non-collapsed observed node inactive", iter)
		}
		if obs.MinWidth < 0 || obs.MinHeight < 0 || obs.MaxWidth < obs.MinWidth || obs.MaxHeight < obs.MinHeight {
			t.Fatalf("tree %d: invalid bounds %+v", iter, obs)
		}

		tightX := obs.MinWidth == obs.MaxWidth
		tightY := obs.MinHeight == obs.MaxHeight
		if tightX {
			tightXCount++
		}
		if tightY {
			tightYCount++
		}
		if !tightX && !math.IsInf(float64(obs.MaxWidth), 1) {
			looseBoundedCount++
		}
		if math.IsInf(float64(obs.MaxWidth), 1) || math.IsInf(float64(obs.MaxHeight), 1) {
			unboundedCount++
		}
		if !tightX && !tightY {
			continue
		}

		baseSize := tr.Layout(obsID).Size
		baseObs := obs

		probeW := func(frac float32) float32 {
			if tightX {
				return obs.MinWidth * frac
			}
			if !math.IsInf(float64(obs.MaxWidth), 1) {
				return obs.MinWidth + (obs.MaxWidth-obs.MinWidth)*frac
			}
			return obs.MinWidth + 30*frac
		}
		probeH := func(frac float32) float32 {
			if tightY {
				return obs.MinHeight * frac
			}
			if !math.IsInf(float64(obs.MaxHeight), 1) {
				return obs.MinHeight + (obs.MaxHeight-obs.MinHeight)*frac
			}
			return obs.MinHeight + 25*frac
		}

		probes := []Leaf{
			fixedLeaf{w: 0, h: 0},
			fixedLeaf{w: probeW(0.5), h: probeH(0.5)},
			fixedLeaf{w: probeW(1.0), h: probeH(1.0)},
			wrappingLeaf{minW: probeW(0.35), maxW: probeW(1.0) + 300, baseH: probeH(0.1)},
			wrappingLeaf{minW: probeW(1.0), maxW: probeW(1.0) + 500, baseH: probeH(0.1)},
		}

		for pi, probe := range probes {
			tr.SetLeaf(obsChildID, probe)
			tr.MarkDirty(obsChildID)
			if err := tr.Compute(rootID, spec.rootAvail, Options{}); err != nil {
				t.Fatalf("tree %d probe %d: incremental Compute failed: %v", iter, pi, err)
			}
			gotSize := tr.Layout(obsID).Size
			gotObs := tr.ObservedConstraints(obsID)
			if tightX && !approxEqF32(gotSize.Width, baseSize.Width, 1.5) {
				t.Fatalf("tree %d probe %d: Tight X violated! baseObs=%+v baseSize=%+v gotSize=%+v gotObs=%+v rootAvail=%+v styles=%+v",
					iter, pi, baseObs, baseSize, gotSize, gotObs, spec.rootAvail, spec.styles)
			}
			if tightY && !approxEqF32(gotSize.Height, baseSize.Height, 1.5) {
				t.Fatalf("tree %d probe %d: Tight Y violated! baseObs=%+v baseSize=%+v gotSize=%+v gotObs=%+v rootAvail=%+v styles=%+v",
					iter, pi, baseObs, baseSize, gotSize, gotObs, spec.rootAvail, spec.styles)
			}

			if iter%10 == 0 && pi == len(probes)-1 {
				fresh, fRoot, fObs, _ := instantiateTree(&spec, probe)
				if err := fresh.Compute(fRoot, spec.rootAvail, Options{}); err != nil {
					t.Fatalf("tree %d fresh Compute: %v", iter, err)
				}
				freshObs := fresh.ObservedConstraints(fObs)
				if gotObs != freshObs {
					t.Fatalf("tree %d cache divergence: inc=%+v fresh=%+v", iter, gotObs, freshObs)
				}
			}
		}
	}

	if tightXCount < 500 || tightYCount < 500 || looseBoundedCount < 50 || unboundedCount < 500 {
		t.Fatalf("insufficient quadrant coverage across %d random trees: tightX=%d tightY=%d looseBounded=%d unbounded=%d",
			numTrees, tightXCount, tightYCount, looseBoundedCount, unboundedCount)
	}
}

type countingFixedLeaf struct {
	width    float32
	height   float32
	measures *int
}

func (leaf countingFixedLeaf) Measure(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
	if leaf.measures != nil {
		*leaf.measures++
	}
	width := leaf.width
	if known.Width == known.Width {
		width = known.Width
	}
	height := leaf.height
	if known.Height == known.Height {
		height = known.Height
	}
	return Size[float32]{Width: width, Height: height}
}

func (leaf countingFixedLeaf) Baselines(size Size[float32]) LeafBaselines {
	return LeafBaselines{First: size.Height}
}

func TestLayoutObserveConstraintsCoreAndCacheEquivalence(t *testing.T) {
	t.Run("ledger invalid IDs idempotency reparent and zero count cleanup", func(t *testing.T) {
		tree := NewTree()
		tree.ObserveConstraints(NodeID(777), true)
		tree.ObserveConstraints(NodeID(777), false)
		if obs := tree.ObservedConstraints(NodeID(777)); obs.Active {
			t.Fatalf("invalid ID unexpectedly active: %+v", obs)
		}
		if tree.observedConstraints != nil || tree.observedSubtree != nil || tree.observedFeedForward != nil {
			t.Fatalf("zero-observer maps must stay nil")
		}

		root := tree.NewNode(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(360), Height: Length(180)}
		}))
		branchA := tree.NewNode(DefaultStyle())
		branchB := tree.NewNode(DefaultStyle())
		target := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.FlexGrow = 1
			st.FlexBasis = Length(0)
		}))
		tree.SetChildren(branchA, target)
		tree.SetChildren(root, branchA, branchB)

		tree.ObserveConstraints(target, true)
		tree.ObserveConstraints(target, true)
		if tree.observedSubtree[target] != 1 || tree.observedSubtree[branchA] != 1 || tree.observedSubtree[root] != 1 {
			t.Fatalf("observedSubtree mismatch after idempotent enable: %v", tree.observedSubtree)
		}
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(360), Height: Definite(180)})
		if !tree.observedFeedForward[branchA].valid || !tree.observedFeedForward[target].valid {
			t.Fatalf("expected valid feed-forward caches after compute")
		}

		tree.SetChildren(branchA)
		if _, ok := tree.observedSubtree[branchA]; ok {
			t.Fatalf("branchA subtree count should be deleted at zero")
		}
		if _, ok := tree.observedFeedForward[branchA]; ok {
			t.Fatalf("branchA feed-forward cache should be deleted at zero")
		}
		tree.SetChildren(branchB, target)
		if tree.observedSubtree[branchB] != 1 || tree.observedSubtree[root] != 1 {
			t.Fatalf("observedSubtree mismatch after reparent: %v", tree.observedSubtree)
		}

		tree.ObserveConstraints(target, false)
		tree.ObserveConstraints(target, false)
		if len(tree.observedConstraints) != 0 || len(tree.observedSubtree) != 0 || len(tree.observedFeedForward) != 0 {
			t.Fatalf("disable should clear all observation maps: obs=%v sub=%v ff=%v",
				tree.observedConstraints, tree.observedSubtree, tree.observedFeedForward)
		}
	})

	t.Run("revalidate cutoff preserves zero sibling relayout and invalid savedCtx falls back", func(t *testing.T) {
		tree := NewTree()
		root := tree.NewNode(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(400), Height: Length(160)}
		}))
		siblingMeasures := 0
		sibling := tree.NewLeaf(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(120), Height: Length(160)}
			st.FlexShrink = 0
		}), countingFixedLeaf{width: 120, height: 160, measures: &siblingMeasures})
		observedBox := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.FlexGrow = 1
			st.FlexShrink = 1
			st.FlexBasis = Length(0)
		}))
		innerLeaf := tree.NewLeaf(DefaultStyle(), fixedLeaf{w: 40, h: 20})
		tree.SetChildren(observedBox, innerLeaf)
		tree.SetChildren(root, sibling, observedBox)
		tree.ObserveConstraints(observedBox, true)

		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(160)})
		assertObs(t, "initial box", tree.ObservedConstraints(observedBox), 280, 280, 160, 160, true)
		beforeSiblingMeasures := siblingMeasures

		tree.SetLeaf(innerLeaf, fixedLeaf{w: 90, h: 35})
		tree.MarkDirty(innerLeaf)
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(160)})
		if !layoutCheckEnabled && siblingMeasures != beforeSiblingMeasures {
			t.Fatalf("expected zero sibling relayout on revalidate cutoff: before=%d after=%d", beforeSiblingMeasures, siblingMeasures)
		}
		assertObs(t, "post-cutoff box", tree.ObservedConstraints(observedBox), 280, 280, 160, 160, true)

		delete(tree.observedFeedForward, observedBox)
		tree.SetLeaf(innerLeaf, fixedLeaf{w: 70, h: 25})
		tree.MarkDirty(innerLeaf)
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(160)})
		assertObs(t, "post-invalid-savedCtx box", tree.ObservedConstraints(observedBox), 280, 280, 160, 160, true)
	})

	t.Run("feed-forward context switch clears all measure cache slots and matches fresh tree", func(t *testing.T) {
		tree := NewTree()
		root := tree.NewNode(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(400), Height: Length(180)}
		}))
		mid := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.FlexGrow = 1
			st.FlexShrink = 1
			st.FlexBasis = Length(0)
		}))
		innerObs := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
		}))
		leaf := tree.NewLeaf(DefaultStyle(), wrappingLeaf{minW: 40, maxW: 260, baseH: 20})
		tree.SetChildren(innerObs, leaf)
		tree.SetChildren(mid, innerObs)
		tree.SetChildren(root, mid)
		tree.ObserveConstraints(innerObs, true)

		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(180)})
		assertObs(t, "context 400", tree.ObservedConstraints(innerObs), 400, 400, 180, 180, true)

		tree.nodes[mid].cache.validEntries = (1 << 9) - 1
		tree.SetStyle(root, mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(260), Height: Length(140)}
		}))
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(260), Height: Definite(140)})
		assertObs(t, "context 260", tree.ObservedConstraints(innerObs), 260, 260, 140, 140, true)
		if tree.nodes[mid].cache.validEntries == (1<<9)-1 {
			t.Fatalf("expected context switch to clear pre-existing 9-slot measure entries")
		}

		fresh := NewTree()
		freshRoot := fresh.NewNode(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(260), Height: Length(140)}
		}))
		freshMid := fresh.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.FlexGrow = 1
			st.FlexShrink = 1
			st.FlexBasis = Length(0)
		}))
		freshObs := fresh.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
		}))
		freshLeaf := fresh.NewLeaf(DefaultStyle(), wrappingLeaf{minW: 40, maxW: 260, baseH: 20})
		fresh.SetChildren(freshObs, freshLeaf)
		fresh.SetChildren(freshMid, freshObs)
		fresh.SetChildren(freshRoot, freshMid)
		fresh.ObserveConstraints(freshObs, true)
		mustComputeObs(t, fresh, freshRoot, Size[AvailableSpace]{Width: Definite(260), Height: Definite(140)})
		if tree.ObservedConstraints(innerObs) != fresh.ObservedConstraints(freshObs) {
			t.Fatalf("incremental vs fresh mismatch: inc=%+v fresh=%+v",
				tree.ObservedConstraints(innerObs), fresh.ObservedConstraints(freshObs))
		}
	})
}

func TestLayoutObserveConstraintsFlexGridScrollAndOOF(t *testing.T) {
	inf := float32(math.Inf(1))

	t.Run("flex wrap and toolbar overflow degrade safely", func(t *testing.T) {
		tree := NewTree()
		wrapRow := tree.NewNode(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(300), Height: Length(120)}
			st.FlexWrap = FlexWrapWrap
		}))
		child := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.FlexGrow = 1
			st.FlexBasis = Length(0)
		}))
		sib := tree.NewLeaf(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(180), Height: Length(40)}
		}), fixedLeaf{w: 180, h: 40})
		tree.SetChildren(wrapRow, child, sib)
		tree.ObserveConstraints(child, true)
		mustComputeObs(t, tree, wrapRow, Size[AvailableSpace]{Width: Definite(300), Height: Definite(120)})
		obs := tree.ObservedConstraints(child)
		if !obs.Active {
			t.Fatalf("wrap child must be active")
		}
		if obs.MinWidth == obs.MaxWidth && obs.MinHeight == obs.MaxHeight {
			t.Fatalf("FlexWrap multi-item line must degrade at least one axis: %+v", obs)
		}

		tbRow := tree.NewNode(mkStyle(func(st *Style) {
			st.ToolbarOverflow = true
			st.Size = Size[Dimension]{Width: Length(200), Height: Length(40)}
		}))
		tbChild := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.FlexGrow = 1
			st.FlexBasis = Auto()
			st.ToolbarItemKind = ToolbarItemCollapsible
			st.ToolbarPriority = 5
		}))
		tbFixed := tree.NewLeaf(mkStyle(func(st *Style) {
			st.Size = Size[Dimension]{Width: Length(140), Height: Length(40)}
			st.FlexShrink = 0
			st.ToolbarItemKind = ToolbarItemCollapsible
			st.ToolbarPriority = 1
		}), fixedLeaf{w: 140, h: 40})
		tree.SetChildren(tbRow, tbChild, tbFixed)
		tree.ObserveConstraints(tbChild, true)
		mustComputeObs(t, tree, tbRow, Size[AvailableSpace]{Width: Definite(200), Height: Definite(40)})
		obsTB := tree.ObservedConstraints(tbChild)
		if !obsTB.Active || obsTB.MinWidth == obsTB.MaxWidth {
			t.Fatalf("ToolbarOverflow auto-basis item must degrade main axis: %+v", obsTB)
		}
	})

	t.Run("grid stretchedSingleAuto non-fixed sibling minmax max-content and 6 safe unsafe variants", func(t *testing.T) {
		tree := NewTree()
		twoAuto := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.Size = Size[Dimension]{Width: Length(360), Height: Length(120)}
			st.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackAuto()),
				GridTemplateSingle(TrackAuto()),
			)
		}))
		autoItem := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
		}))
		autoSib := tree.NewLeaf(DefaultStyle(), fixedLeaf{w: 80, h: 20})
		tree.SetChildren(twoAuto, autoItem, autoSib)
		tree.ObserveConstraints(autoItem, true)
		mustComputeObs(t, tree, twoAuto, Size[AvailableSpace]{Width: Definite(360), Height: Definite(120)})
		if obs := tree.ObservedConstraints(autoItem); !obs.Active || obs.MinWidth == obs.MaxWidth {
			t.Fatalf("non-fixed sibling auto track must degrade width: %+v", obs)
		}

		for _, maxTrack := range []MaxTrackSizingFunction{MaxTrackAutoFunc(), MaxTrackFlexFunc(1)} {
			grid := tree.NewNode(mkStyle(func(st *Style) {
				st.Display = DisplayGrid
				st.Size = Size[Dimension]{Width: Length(300), Height: Length(120)}
				st.GridTemplateColumns = NewGridTemplateTracks(
					GridTemplateSingle(TrackMinMax(MinTrackMaxContentFunc(), maxTrack)),
				)
			}))
			item := tree.NewNode(mkStyle(func(st *Style) {
				st.Display = DisplayGrid
			}))
			wrapChild := tree.NewLeaf(DefaultStyle(), wrappingLeaf{minW: 40, maxW: 420, baseH: 20})
			tree.SetChildren(item, wrapChild)
			tree.SetChildren(grid, item)
			tree.ObserveConstraints(item, true)
			mustComputeObs(t, tree, grid, Size[AvailableSpace]{Width: Definite(300), Height: Definite(120)})
			if obs := tree.ObservedConstraints(item); !obs.Active || obs.MinWidth == obs.MaxWidth {
				t.Fatalf("minmax(max-content, %v) must degrade width: %+v", maxTrack, obs)
			}
		}

		distributed := []AlignContent{
			AlignContentSpaceBetween.Safe(),
			AlignContentSpaceBetween.Unsafe(),
			AlignContentSpaceAround.Safe(),
			AlignContentSpaceAround.Unsafe(),
			AlignContentSpaceEvenly.Safe(),
			AlignContentSpaceEvenly.Unsafe(),
		}
		for _, mode := range distributed {
			grid := tree.NewNode(mkStyle(func(st *Style) {
				st.Display = DisplayGrid
				st.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
				st.JustifyContent = mode
				st.GridTemplateColumns = NewGridTemplateTracks(
					GridTemplateSingle(TrackLength(100)),
					GridTemplateSingle(TrackAuto()),
				)
			}))
			spanItem := tree.NewNode(mkStyle(func(st *Style) {
				st.Display = DisplayGrid
				st.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(3)}
			}))
			tree.SetChildren(grid, spanItem)
			tree.ObserveConstraints(spanItem, true)
			mustComputeObs(t, tree, grid, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)})
			if obs := tree.ObservedConstraints(spanItem); !obs.Active || obs.MinWidth == obs.MaxWidth {
				t.Fatalf("distributed %v spanning intrinsic track must degrade width: %+v", mode, obs)
			}
		}
	})

	t.Run("dual-axis AspectRatio with stretch and independent percent bounds", func(t *testing.T) {
		tree := NewTree()
		unboundedParent := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))
			st.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackAuto()))
		}))
		arItem := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.AspectRatio = 2.0
			st.Size = Size[Dimension]{Width: Percent(0.5), Height: Auto()}
			st.AlignSelf = AlignSelfStretch
			st.JustifySelf = AlignSelfStretch
		}))
		tree.SetChildren(unboundedParent, arItem)
		tree.ObserveConstraints(arItem, true)
		mustComputeObs(t, tree, unboundedParent, Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()})
		if obs := tree.ObservedConstraints(arItem); !obs.Active || obs.MinWidth == obs.MaxWidth || obs.MinHeight == obs.MaxHeight {
			t.Fatalf("AspectRatio with unknown percent basis must not report spurious tight: %+v", obs)
		}

		lockedChild := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.Size = Size[Dimension]{Width: Percent(0.5), Height: Length(40)}
			st.MinSize = Size[Dimension]{Width: Length(100), Height: Auto()}
			st.MaxSize = Size[Dimension]{Width: Length(50), Height: Auto()}
		}))
		tree.SetChildren(unboundedParent, lockedChild)
		tree.ObserveConstraints(lockedChild, true)
		mustComputeObs(t, tree, unboundedParent, Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()})
		assertObs(t, "Size:50%+Min:100+Max:50 must be tight 100", tree.ObservedConstraints(lockedChild), 100, 100, 40, 40, true)

		cappedChild := tree.NewNode(mkStyle(func(st *Style) {
			st.Display = DisplayGrid
			st.Size = Size[Dimension]{Width: Percent(0.5), Height: Auto()}
			st.MaxSize = Size[Dimension]{Width: Length(100), Height: Auto()}
		}))
		tree.SetChildren(unboundedParent, cappedChild)
		tree.ObserveConstraints(cappedChild, true)
		mustComputeObs(t, tree, unboundedParent, Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()})
		assertObs(t, "Width:50%+MaxWidth:100 preserves abs max", tree.ObservedConstraints(cappedChild), 0, 100, 0, inf, true)
	})
}

func TestLayoutFeedForwardLocalFixedPointProperty(t *testing.T) {
	const numTrees = 5200
	rng := rand.New(rand.NewPCG(0x14d2feed, 0x20261229))
	allDistributed := []AlignContent{
		AlignContentSpaceBetween.Safe(),
		AlignContentSpaceBetween.Unsafe(),
		AlignContentSpaceAround.Safe(),
		AlignContentSpaceAround.Unsafe(),
		AlignContentSpaceEvenly.Safe(),
		AlignContentSpaceEvenly.Unsafe(),
	}

	tightChecked := 0
	for iter := range numTrees {
		spec := buildRandomMixedTreeSpec(rng)
		if iter%3 == 0 && len(spec.styles) > 0 {
			mode := allDistributed[iter%len(allDistributed)]
			spec.styles[0].JustifyContent = mode
			spec.styles[0].AlignContent = mode
		}
		tree, rootID, obsID, obsChildID := instantiateTree(&spec, nil)
		if err := tree.Compute(rootID, spec.rootAvail, Options{}); err != nil {
			t.Fatalf("tree %d: Compute failed: %v", iter, err)
		}
		obs := tree.ObservedConstraints(obsID)
		if !obs.Active {
			continue
		}
		tightX := obs.MinWidth == obs.MaxWidth
		tightY := obs.MinHeight == obs.MaxHeight
		if !tightX && !tightY {
			continue
		}
		tightChecked++
		baseSize := tree.Layout(obsID).Size
		wrapBaseH := float32(14)
		if tightY {
			wrapBaseH = obs.MinHeight * 0.1
		} else if !math.IsInf(float64(obs.MaxHeight), 1) {
			wrapBaseH = obs.MaxHeight * 0.1
		}
		probes := []Leaf{
			fixedLeaf{w: 0, h: 0},
			fixedLeaf{w: obs.MinWidth * 0.5, h: obs.MinHeight * 0.5},
			wrappingLeaf{minW: obs.MinWidth * 0.3, maxW: obs.MinWidth + 320, baseH: wrapBaseH},
		}
		for probeIdx, probe := range probes {
			tree.SetLeaf(obsChildID, probe)
			tree.MarkDirty(obsChildID)
			if err := tree.Compute(rootID, spec.rootAvail, Options{}); err != nil {
				t.Fatalf("tree %d probe %d: Compute failed: %v", iter, probeIdx, err)
			}
			gotSize := tree.Layout(obsID).Size
			if tightX && !f32BitEq(gotSize.Width, baseSize.Width) {
				t.Fatalf("tree %d probe %d: Tight X bit-level violation: base=%v got=%v obs=%+v",
					iter, probeIdx, baseSize.Width, gotSize.Width, obs)
			}
			if tightY && !f32BitEq(gotSize.Height, baseSize.Height) {
				t.Fatalf("tree %d probe %d: Tight Y bit-level violation: base=%v got=%v obs=%+v",
					iter, probeIdx, baseSize.Height, gotSize.Height, obs)
			}
		}
	}
	if tightChecked < 1500 {
		t.Fatalf("expected >= 1500 tight checks, got %d", tightChecked)
	}
}

func TestLayoutObserveConstraintsDirectAndNestedCollapse(t *testing.T) {
	tree := NewTree()
	bar := tree.NewNode(mkStyle(func(st *Style) {
		st.ToolbarOverflow = true
		st.Size = Size[Dimension]{Width: Length(120), Height: Length(40)}
	}))
	kept := tree.NewNode(mkStyle(func(st *Style) {
		st.Display = DisplayGrid
		st.Size = Size[Dimension]{Width: Length(90), Height: Length(40)}
		st.FlexShrink = 0
		st.ToolbarItemKind = ToolbarItemCollapsible
		st.ToolbarPriority = 10
	}))
	directCollapsed := tree.NewNode(mkStyle(func(st *Style) {
		st.Display = DisplayGrid
		st.Size = Size[Dimension]{Width: Length(80), Height: Length(40)}
		st.FlexShrink = 0
		st.ToolbarItemKind = ToolbarItemCollapsible
		st.ToolbarPriority = 2
	}))
	nestedWrapper := tree.NewNode(mkStyle(func(st *Style) {
		st.Size = Size[Dimension]{Width: Length(80), Height: Length(40)}
		st.FlexShrink = 0
		st.ToolbarItemKind = ToolbarItemCollapsible
		st.ToolbarPriority = 1
	}))
	nestedObserved := tree.NewNode(mkStyle(func(st *Style) {
		st.Display = DisplayGrid
		st.Size = Size[Dimension]{Width: Length(60), Height: Length(30)}
	}))
	tree.SetChildren(nestedWrapper, nestedObserved)
	tree.SetChildren(bar, kept, directCollapsed, nestedWrapper)
	tree.ObserveConstraints(kept, true)
	tree.ObserveConstraints(directCollapsed, true)
	tree.ObserveConstraints(nestedObserved, true)

	mustComputeObs(t, tree, bar, Size[AvailableSpace]{Width: Definite(120), Height: Definite(40)})
	assertObs(t, "kept narrow", tree.ObservedConstraints(kept), 90, 90, 40, 40, true)
	assertObs(t, "direct collapsed narrow", tree.ObservedConstraints(directCollapsed), 0, 0, 0, 0, false)
	assertObs(t, "nested collapsed narrow", tree.ObservedConstraints(nestedObserved), 0, 0, 0, 0, false)

	tree.SetStyle(bar, mkStyle(func(st *Style) {
		st.ToolbarOverflow = true
		st.Size = Size[Dimension]{Width: Length(320), Height: Length(40)}
	}))
	mustComputeObs(t, tree, bar, Size[AvailableSpace]{Width: Definite(320), Height: Definite(40)})
	assertObs(t, "kept expanded", tree.ObservedConstraints(kept), 90, 90, 40, 40, true)
	assertObs(t, "direct expanded", tree.ObservedConstraints(directCollapsed), 80, 80, 40, 40, true)
	assertObs(t, "nested expanded", tree.ObservedConstraints(nestedObserved), 60, 60, 30, 30, true)
}
