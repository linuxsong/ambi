package layout

import (
	"math"
	"math/rand/v2"
	"testing"
)

type softOfferProbeFactory func(*Tree) (root, observed, leaf NodeID)

func runSoftOfferProbe(t *testing.T, factory softOfferProbeFactory, contentWidth float32, scale float32) ObservedConstraints {
	t.Helper()
	tree := NewTree()
	root, observed, leaf := factory(tree)
	tree.SetLeaf(leaf, fixedLeaf{w: contentWidth, h: 20})
	tree.MarkDirty(leaf)
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(800), Height: Definite(400)}, Options{RoundingScale: scale})
	return tree.ObservedConstraints(observed)
}

func softOfferObservedGrid(tree *Tree, mutate func(*Style)) (NodeID, NodeID) {
	observed := tree.NewNode(mkStyle(func(style *Style) {
		style.Display = DisplayGrid
		if mutate != nil {
			mutate(style)
		}
	}))
	leaf := tree.NewLeaf(DefaultStyle(), fixedLeaf{})
	tree.SetChildren(observed, leaf)
	return observed, leaf
}

func TestSoftMaxSelfContentIndependence(t *testing.T) {
	newRow := func(tree *Tree, mutate func(*Style)) NodeID {
		return tree.NewNode(mkStyle(func(style *Style) {
			style.Size = Size[Dimension]{Width: Length(400), Height: Length(120)}
			if mutate != nil {
				mutate(style)
			}
		}))
	}
	flex1 := func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	}
	tests := []struct {
		name       string
		factory    softOfferProbeFactory
		minW, maxW float32
	}{
		{name: "dual flex", minW: 0, maxW: 200, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := newRow(tree, nil)
			observed, leaf := softOfferObservedGrid(tree, flex1)
			sibling := tree.NewNode(mkStyle(func(style *Style) { flex1(style) }))
			tree.SetChildren(root, observed, sibling)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "flex and fixed sidebar", minW: 0, maxW: 300, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := newRow(tree, nil)
			observed, leaf := softOfferObservedGrid(tree, flex1)
			sibling := tree.NewLeaf(mkStyle(func(style *Style) {
				style.Size.Width, style.FlexShrink = Length(100), 0
			}), fixedLeaf{w: 100, h: 20})
			tree.SetChildren(root, sibling, observed)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "wrap weak offer", minW: 0, maxW: 400, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := newRow(tree, func(style *Style) { style.FlexWrap = FlexWrapWrap })
			observed, leaf := softOfferObservedGrid(tree, flex1)
			sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(300) }), fixedLeaf{w: 300, h: 20})
			tree.SetChildren(root, observed, sibling)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "explicit shrink", minW: 0, maxW: 160, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := newRow(tree, nil)
			observed, leaf := softOfferObservedGrid(tree, func(style *Style) { style.Size.Width = Length(200) })
			sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(300) }), fixedLeaf{w: 100, h: 20})
			tree.SetChildren(root, observed, sibling)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "explicit inflexible", minW: 200, maxW: 200, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := newRow(tree, nil)
			observed, leaf := softOfferObservedGrid(tree, func(style *Style) {
				style.Size.Width, style.FlexShrink = Length(200), 0
			})
			sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(300) }), fixedLeaf{w: 100, h: 20})
			tree.SetChildren(root, observed, sibling)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "toolbar weak offer", minW: 0, maxW: 400, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := newRow(tree, func(style *Style) { style.ToolbarOverflow = true })
			observed, leaf := softOfferObservedGrid(tree, flex1)
			sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(100) }), fixedLeaf{w: 100, h: 20})
			tree.SetChildren(root, observed, sibling)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "grid dual flex", minW: 0, maxW: 200, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(120)}
				style.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)), GridTemplateSingle(TrackFlex(1)))
			}))
			observed, leaf := softOfferObservedGrid(tree, nil)
			sibling := tree.NewNode(DefaultStyle())
			tree.SetChildren(root, observed, sibling)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "grid fixed and auto", minW: 0, maxW: 300, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(120)}
				style.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(100)), GridTemplateSingle(TrackAuto()))
			}))
			observed, leaf := softOfferObservedGrid(tree, nil)
			sibling := tree.NewNode(DefaultStyle())
			tree.SetChildren(root, sibling, observed)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "grid bounded and auto", minW: 0, maxW: 200, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(120)}
				style.GridTemplateColumns = NewGridTemplateTracks(
					GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(50), MaxTrackLengthFunc(200))),
					GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(0), MaxTrackAutoFunc())),
				)
			}))
			observed, leaf := softOfferObservedGrid(tree, nil)
			sibling := tree.NewNode(DefaultStyle())
			tree.SetChildren(root, sibling, observed)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "grid bounded span after growth", minW: 0, maxW: 300, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(300), Height: Length(120)}
				style.JustifyContent = AlignContentStart
				style.GridTemplateColumns = NewGridTemplateTracks(
					GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(50), MaxTrackLengthFunc(200))),
					GridTemplateSingle(TrackAuto()),
				)
			}))
			observed, leaf := softOfferObservedGrid(tree, func(style *Style) {
				style.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(3)}
			})
			tree.SetChildren(root, observed)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
		{name: "grid auto after fractional track", minW: 0, maxW: 150, factory: func(tree *Tree) (NodeID, NodeID, NodeID) {
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(300), Height: Length(120)}
				style.JustifyContent = AlignContentStart
				style.GridTemplateColumns = NewGridTemplateTracks(
					GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(0), MaxTrackFlexFunc(0.5))),
					GridTemplateSingle(TrackAuto()),
				)
			}))
			observed, leaf := softOfferObservedGrid(tree, func(style *Style) {
				style.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
			})
			sibling := tree.NewNode(DefaultStyle())
			tree.SetChildren(root, sibling, observed)
			tree.ObserveConstraints(observed, true)
			return root, observed, leaf
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			first := runSoftOfferProbe(t, test.factory, 0, 0)
			assertObs(t, "empty content", first, test.minW, test.maxW, float32(first.MinHeight), float32(first.MaxHeight), true)
			for _, content := range []float32{100, 500} {
				got := runSoftOfferProbe(t, test.factory, content, 0)
				if got != first {
					t.Fatalf("content %v changed constraints: empty=%+v got=%+v", content, first, got)
				}
			}
		})
	}
}

func TestSoftMaxRandomIndependence(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x14d250f7, 0x20270101))
	looseChecks := 0
	for iter := range 1200 {
		spec := buildRandomMixedTreeSpec(rng)
		tree, root, observed, child := instantiateTree(&spec, nil)
		mustComputeObs(t, tree, root, spec.rootAvail, Options{})
		base := tree.ObservedConstraints(observed)
		if !base.Active {
			continue
		}
		baseSize := tree.Layout(observed).Size
		for _, content := range []float32{0, float32(base.MinWidth*1.5) + 40, 500} {
			tree.SetLeaf(child, fixedLeaf{w: content, h: content / 2})
			tree.MarkDirty(child)
			mustComputeObs(t, tree, root, spec.rootAvail, Options{})
			got := tree.ObservedConstraints(observed)
			if got != base {
				t.Fatalf("tree %d content %v changed constraints: base=%+v got=%+v", iter, content, base, got)
			}
			gotSize := tree.Layout(observed).Size
			if base.MinWidth == base.MaxWidth {
				if !f32BitEq(gotSize.Width, baseSize.Width) {
					t.Fatalf("tree %d content %v changed tight width: base=%v got=%v", iter, content, baseSize.Width, gotSize.Width)
				}
			} else {
				looseChecks++
			}
			if base.MinHeight == base.MaxHeight {
				if !f32BitEq(gotSize.Height, baseSize.Height) {
					t.Fatalf("tree %d content %v changed tight height: base=%v got=%v", iter, content, baseSize.Height, gotSize.Height)
				}
			} else {
				looseChecks++
			}
		}
	}
	if looseChecks < 100 {
		t.Fatalf("insufficient loose-axis checks: %d", looseChecks)
	}
}

func TestFlexSoftSolveMatchesReal(t *testing.T) {
	tests := []struct {
		name  string
		items []flexItem
	}{
		{name: "partial grow", items: []flexItem{
			{flexGrow: 0.25, flexBasis: 40, innerFlexBasis: 40},
			{flexGrow: 0.5, flexBasis: 60, innerFlexBasis: 60},
		}},
		{name: "grow freezes at max", items: []flexItem{
			{flexGrow: 1, flexBasis: 100, innerFlexBasis: 100, maxSize: Size[optF64]{Width: some(120)}},
			{flexGrow: 2, flexBasis: 50, innerFlexBasis: 50},
		}},
		{name: "partial shrink", items: []flexItem{
			{flexShrink: 0.25, flexBasis: 300, innerFlexBasis: 300},
			{flexShrink: 0.5, flexBasis: 250, innerFlexBasis: 250},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for i := range test.items {
				item := &test.items[i]
				hyp := item.flexBasis
				item.hypotheticalInnerSize.Width = hyp
				item.hypotheticalOuterSize.Width = hyp
			}
			line := flexLine{items: test.items}
			constants := algoConstants{
				dir:           FlexDirectionRow,
				nodeInnerSize: Size[optF64]{Width: some(400)},
				innerFeedForward: newFeedForwardCtx(
					tightFFAxis(400, true), tightFFAxis(120, true),
				),
			}
			tree := NewTree()
			available := Size[availableSpace64]{Width: definite64(400), Height: definite64(120)}
			tree.resolveFlexibleLengths(&line, &constants, available)
			want := make([]float64, len(line.items))
			for i := range line.items {
				want[i] = line.items[i].targetSize.main(constants.dir)
				line.items[i].contentFlexFraction = 0
				line.items[i].violation = 0
				line.items[i].frozen = false
			}
			tree.resolveFlexSoftMain(&line, &constants, available)
			for i := range line.items {
				got := line.items[i].contentFlexFraction
				if math.Float64bits(got) != math.Float64bits(want[i]) {
					t.Fatalf("item %d soft=%v real=%v", i, got, want[i])
				}
			}
		})
	}
}

func TestFlexSoftRankOrder(t *testing.T) {
	tree := NewTree()
	root := tree.NewNode(mkStyle(func(style *Style) {
		style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
	}))
	rigid, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.Size.Width, style.FlexShrink = Length(100), 0
	})
	flex, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	})
	other, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	})
	tree.SetChildren(root, rigid, flex)
	tree.ObserveConstraints(rigid, true)
	tree.ObserveConstraints(flex, true)
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
	assertObs(t, "rigid actual size feeds flexible sibling", tree.ObservedConstraints(flex), 0, 300, 100, 100, true)
	tree.SetChildren(root, flex, other)
	tree.ObserveConstraints(other, true)
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
	assertObs(t, "flexible siblings are mutually blind", tree.ObservedConstraints(flex), 0, 200, 100, 100, true)

	for _, test := range []struct {
		name   string
		mutate func(*Style)
	}{
		{name: "other basis varies", mutate: func(style *Style) {
			style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Auto()
		}},
		{name: "other automatic minimum exceeds soft size", mutate: func(style *Style) {
			style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
			style.MaxSize.Width = Length(350)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
			}))
			current, _ := softOfferObservedGrid(tree, func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
				style.MaxSize.Width = Length(100)
			})
			other, _ := softOfferObservedGrid(tree, test.mutate)
			tree.SetChildren(root, current, other)
			tree.ObserveConstraints(current, true)
			tree.ObserveConstraints(other, true)
			mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
			assertObs(t, "other flexible observer degrades tightness", tree.ObservedConstraints(current), 0, 100, 100, 100, true)
		})
	}
}

func TestFlexTightAutoMin(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Style)
		tight  bool
	}{
		{name: "explicit zero min", mutate: func(style *Style) { style.MinSize.Width = Length(0) }, tight: true},
		{name: "hidden", mutate: func(style *Style) { style.Overflow.X = OverflowHidden }, tight: true},
		{name: "scroll", mutate: func(style *Style) { style.Overflow.X = OverflowScroll }, tight: false},
		{name: "clip", mutate: func(style *Style) { style.Overflow.X = OverflowClip }, tight: false},
		{name: "default", tight: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
			}))
			observed, _ := softOfferObservedGrid(tree, func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
				if test.mutate != nil {
					test.mutate(style)
				}
			})
			tree.SetChildren(root, observed)
			tree.ObserveConstraints(observed, true)
			mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
			got := tree.ObservedConstraints(observed)
			if test.tight {
				assertObs(t, "strict automatic minimum", got, 400, 400, float32(got.MinHeight), float32(got.MaxHeight), true)
			} else {
				maxW := float32(400)
				if test.name == "scroll" {
					maxW = float32(math.Inf(1))
				}
				assertObs(t, "content dependent automatic minimum", got, 0, maxW, float32(got.MinHeight), float32(got.MaxHeight), true)
			}
		})
	}

	tree := NewTree()
	root := tree.NewNode(mkStyle(func(style *Style) {
		style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
	}))
	left, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.Size.Width, style.FlexShrink = Length(100), 0
	})
	right, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.Size.Width, style.FlexShrink = Length(100), 0
	})
	tree.SetChildren(root, left, right)
	tree.ObserveConstraints(left, true)
	tree.ObserveConstraints(right, true)
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
	assertObs(t, "left fixed observer", tree.ObservedConstraints(left), 100, 100, 100, 100, true)
	assertObs(t, "right fixed observer", tree.ObservedConstraints(right), 100, 100, 100, 100, true)
}

func TestFlexLooseExplicitNotTight(t *testing.T) {
	probe := runSoftOfferProbe(t, func(tree *Tree) (NodeID, NodeID, NodeID) {
		root := tree.NewNode(mkStyle(func(style *Style) {
			style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
		}))
		observed, leaf := softOfferObservedGrid(tree, func(style *Style) { style.Size.Width = Length(200) })
		sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(300) }), fixedLeaf{w: 100, h: 20})
		tree.SetChildren(root, observed, sibling)
		tree.ObserveConstraints(observed, true)
		return root, observed, leaf
	}, 0, 0)
	assertObs(t, "explicit size in shrinking line", probe, 0, 160, 100, 100, true)
}

func TestFlexWrapToolbarWeakOffer(t *testing.T) {
	for _, toolbar := range []bool{false, true} {
		tree := NewTree()
		root := tree.NewNode(mkStyle(func(style *Style) {
			style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
			style.FlexWrap = FlexWrapWrap
			style.ToolbarOverflow = toolbar
		}))
		observed, _ := softOfferObservedGrid(tree, func(style *Style) {
			style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
		})
		sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(300) }), fixedLeaf{w: 300, h: 20})
		tree.SetChildren(root, observed, sibling)
		tree.ObserveConstraints(observed, true)
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
		got := tree.ObservedConstraints(observed)
		assertObs(t, "weak offer", got, 0, 400, float32(got.MinHeight), float32(got.MaxHeight), true)
	}

	tree := NewTree()
	root := tree.NewNode(mkStyle(func(style *Style) {
		style.Size = Size[Dimension]{Width: Length(200), Height: Length(100)}
		style.FlexWrap = FlexWrapWrap
	}))
	observed, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.Size.Width, style.FlexShrink = Length(180), 0
	})
	sibling := tree.NewLeaf(mkStyle(func(style *Style) { style.Size.Width = Length(180) }), fixedLeaf{w: 180, h: 20})
	tree.SetChildren(root, observed, sibling)
	tree.ObserveConstraints(observed, true)
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(200), Height: Definite(100)}, Options{})
	assertObs(t, "inflexible item on its own line", tree.ObservedConstraints(observed), 180, 180, 0, 100, true)
}

func TestGridTightTrackFunctions(t *testing.T) {
	tests := []struct {
		name       string
		track      TrackSizingFunction
		minW, maxW float32
	}{
		{name: "explicit minmax fr", track: TrackMinMax(MinTrackLengthFunc(0), MaxTrackFlexFunc(1)), minW: 400, maxW: 400},
		{name: "auto min fr", track: TrackFlex(1), minW: 0, maxW: 400},
		{name: "percentage fixed", track: TrackPercent(50), minW: 200, maxW: 200},
		{name: "fit content", track: TrackFitContentLength(100), minW: 0, maxW: 100},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
				style.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(test.track))
			}))
			observed, _ := softOfferObservedGrid(tree, nil)
			tree.SetChildren(root, observed)
			tree.ObserveConstraints(observed, true)
			mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
			got := tree.ObservedConstraints(observed)
			assertObs(t, "track function", got, test.minW, test.maxW, float32(got.MinHeight), float32(got.MaxHeight), true)
		})
	}

	fixed, areaMax, fills := resolveGridItemAreaAxisFF(nil, line[uint16]{}, some(0), AlignContentStart, feedForwardAxis{}, &gridSoftAxis{}, 1)
	if !fixed || areaMax != 0 || fills {
		t.Fatalf("empty grid area = (%v, %v, %v), want (true, 0, false)", fixed, areaMax, fills)
	}
	nonUniformTracks := []gridTrack{
		newGridTrack(MinTrackLengthFunc(0), MaxTrackLengthFunc(80)),
		newGridTrack(MinTrackAutoFunc(), MaxTrackAutoFunc()),
	}
	if gridTracksUniform(nonUniformTracks) {
		t.Fatal("different auto-repeat track functions must not be uniform")
	}
}

func TestGridAutoRepeatFeedback(t *testing.T) {
	factory := func(tree *Tree) (NodeID, NodeID, NodeID) {
		root := tree.NewNode(mkStyle(func(style *Style) {
			style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
		}))
		grid := tree.NewNode(mkStyle(func(style *Style) {
			style.Display = DisplayGrid
			style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
			style.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatAutoFill(), TrackLength(80)))
		}))
		observed, leaf := softOfferObservedGrid(tree, nil)
		tree.SetChildren(grid, observed)
		tree.SetChildren(root, grid)
		tree.ObserveConstraints(observed, true)
		return root, observed, leaf
	}
	first := runSoftOfferProbe(t, factory, 0, 0)
	for _, content := range []float32{100, 500} {
		scale := float32(0)
		if content == 500 {
			scale = 1.5
		}
		got := runSoftOfferProbe(t, factory, content, scale)
		if got != first {
			t.Fatalf("auto-repeat feedback: first=%+v content=%v got=%+v", first, content, got)
		}
	}

	for _, test := range []struct {
		name       string
		track      gridTrack
		basisKnown bool
		collapsed  bool
		wantMax    float64
	}{
		{name: "percentage without basis", track: newGridTrack(MinTrackPercentFunc(50), MaxTrackPercentFunc(50)), wantMax: posInf64},
		{name: "gutter", track: newGridGutter(Length(30)), wantMax: 30},
		{name: "intrinsic limit", track: newGridTrack(MinTrackAutoFunc(), MaxTrackAutoFunc()), basisKnown: true, wantMax: posInf64},
		{name: "definite limit", track: newGridTrack(MinTrackAutoFunc(), MaxTrackLengthFunc(80)), basisKnown: true, wantMax: 80},
		{name: "collapsed", track: newGridTrack(MinTrackAutoFunc(), MaxTrackAutoFunc()), basisKnown: true, collapsed: true, wantMax: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			track := test.track
			track.baseSize = 30
			track.isCollapsed = test.collapsed
			tracks := []gridTrack{newGridGutter(Length(0)), track, newGridGutter(Length(0))}
			soft := gridSoftAxis{space: posInf64, basis: none, placementVaries: true}
			fixed, areaMax, fills := resolveGridItemAreaAxisFF(
				tracks, line[uint16]{start: 0, end: 2}, some(100), AlignContentStart,
				feedForwardAxis{basisKnown: test.basisKnown}, &soft, 1,
			)
			if fixed || areaMax != test.wantMax || fills {
				t.Fatalf("infinite soft area = (%v, %v, %v), want (false, %v, false)", fixed, areaMax, fills, test.wantMax)
			}
		})
	}

	nonUniform := func(tree *Tree) (NodeID, NodeID, NodeID) {
		root, observed, leaf := factory(tree)
		grid := tree.nodes[tree.nodes[observed].parent].style
		grid.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatAutoFill(), TrackLength(80), TrackAuto()))
		tree.SetStyle(tree.nodes[observed].parent, grid)
		return root, observed, leaf
	}
	first = runSoftOfferProbe(t, nonUniform, 0, 0)
	if got := runSoftOfferProbe(t, nonUniform, 500, 0); got != first {
		t.Fatalf("non-uniform auto-repeat feedback: first=%+v got=%+v", first, got)
	}
}

func TestNestedFillsPropagation(t *testing.T) {
	tree := NewTree()
	root := tree.NewNode(mkStyle(func(style *Style) {
		style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
	}))
	outer := tree.NewNode(mkStyle(func(style *Style) {
		style.Display = DisplayGrid
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	}))
	row := tree.NewNode(mkStyle(func(style *Style) { style.Size.Width = Percent(100) }))
	left, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	})
	right, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	})
	tree.SetChildren(row, left, right)
	tree.SetChildren(outer, row)
	tree.SetChildren(root, outer)
	tree.ObserveConstraints(left, true)
	tree.ObserveConstraints(right, true)
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)}, Options{})
	assertObs(t, "nested left", tree.ObservedConstraints(left), 0, 200, 0, 100, true)
	assertObs(t, "nested right", tree.ObservedConstraints(right), 0, 200, 0, 100, true)
}

func TestObservedConstraintsScale(t *testing.T) {
	for _, scale := range []float32{0, 1, 1.25, 1.5, 2} {
		tree := NewTree()
		root := tree.NewNode(mkStyle(func(style *Style) {
			style.Size = Size[Dimension]{Width: Length(400), Height: Length(200)}
		}))
		observed := tree.NewNode(mkStyle(func(style *Style) {
			style.Display = DisplayGrid
			style.Size = Size[Dimension]{Width: Length(120), Height: Length(60)}
			style.FlexShrink = 0
		}))
		tree.SetChildren(root, observed)
		tree.ObserveConstraints(observed, true)
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(200)}, Options{RoundingScale: scale})
		assertObs(t, "logical tight", tree.ObservedConstraints(observed), 120, 120, 60, 60, true)

		tree.SetStyle(observed, mkStyle(func(style *Style) {
			style.Display = DisplayGrid
			style.Size = Size[Dimension]{Width: Length(120), Height: Length(60)}
			style.FlexShrink = 0
			style.Padding = Rect[Dimension]{Left: Length(1.25), Right: Length(2.5), Top: Length(0.75), Bottom: Length(1.5)}
			style.Border = Rect[Dimension]{Left: Length(0.25), Right: Length(0.75), Top: Length(0.5), Bottom: Length(1.25)}
		}))
		mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(200)}, Options{RoundingScale: scale})
		got := tree.ObservedConstraints(observed)
		n := &tree.nodes[observed]
		effScale := float64(scale)
		if effScale == 0 {
			effScale = 1
		}
		wantW := (n.unrounded.size.Width - n.unrounded.padding.Left - n.unrounded.padding.Right - n.unrounded.border.Left - n.unrounded.border.Right) / effScale
		wantH := (n.unrounded.size.Height - n.unrounded.padding.Top - n.unrounded.padding.Bottom - n.unrounded.border.Top - n.unrounded.border.Bottom) / effScale
		if math.Abs(got.MinWidth-wantW) > 1e-9 || math.Abs(got.MaxWidth-wantW) > 1e-9 ||
			math.Abs(got.MinHeight-wantH) > 1e-9 || math.Abs(got.MaxHeight-wantH) > 1e-9 {
			t.Fatalf("scale %v: got=%+v wantW=%v wantH=%v", scale, got, wantW, wantH)
		}
	}
}

func TestSoftOfferExhausted(t *testing.T) {
	factory := func(tree *Tree) (NodeID, NodeID, NodeID) {
		root := tree.NewNode(mkStyle(func(style *Style) {
			style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
		}))
		observed, leaf := softOfferObservedGrid(tree, func(style *Style) {
			style.FlexGrow, style.FlexShrink, style.FlexBasis = 0, 0, Auto()
			style.MinSize.Width = Length(500)
		})
		tree.SetChildren(root, observed)
		tree.ObserveConstraints(observed, true)
		return root, observed, leaf
	}
	for _, content := range []float32{0, 100, 500} {
		got := runSoftOfferProbe(t, factory, content, 0)
		assertObs(t, "exhausted soft offer", got, 500, float32(math.Inf(1)), float32(got.MinHeight), float32(got.MaxHeight), true)
	}
}

func TestFlexTightSiblingObserverIndependence(t *testing.T) {
	tests := []struct {
		name       string
		wrap       FlexWrap
		current    func(*Style)
		sibling    func(*Style)
		minW, maxW float32
	}{
		{name: "explicit minimum beside varying basis", minW: 0, maxW: 200,
			current: func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
				style.MinSize.Width = Length(0)
			},
			sibling: func(style *Style) { style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Auto() },
		},
		{name: "growing explicit size on a wrapping line", wrap: FlexWrapWrap, minW: 0, maxW: 400,
			current: func(style *Style) { style.Size.Width, style.FlexGrow = Length(100), 1 },
			sibling: func(style *Style) { style.FlexGrow = 1 },
		},
		{name: "growing explicit minimum on a wrapping line", wrap: FlexWrapWrap, minW: 0, maxW: 400,
			current: func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(100)
				style.MinSize.Width = Length(0)
			},
			sibling: func(style *Style) { style.FlexGrow = 1 },
		},
		{name: "fixed explicit minimum on a wrapping line", wrap: FlexWrapWrap, minW: 100, maxW: 100,
			current: func(style *Style) {
				style.FlexShrink, style.FlexBasis = 1, Length(100)
				style.MinSize.Width = Length(0)
			},
			sibling: func(style *Style) { style.FlexGrow = 1 },
		},
		{name: "explicit minimum beside static observer", minW: 200, maxW: 200,
			current: func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
				style.MinSize.Width = Length(0)
			},
			sibling: func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
				style.MinSize.Width = Length(0)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
				style.FlexWrap = test.wrap
			}))
			current, _ := softOfferObservedGrid(tree, test.current)
			sibling, siblingLeaf := softOfferObservedGrid(tree, test.sibling)
			tree.SetChildren(root, current, sibling)
			tree.ObserveConstraints(current, true)
			tree.ObserveConstraints(sibling, true)
			var first ObservedConstraints
			for probe, content := range []float32{0, 150, 350} {
				tree.SetLeaf(siblingLeaf, fixedLeaf{w: content, h: 20})
				tree.MarkDirty(siblingLeaf)
				mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)})
				got, width := tree.ObservedConstraints(current), tree.Layout(current).Size.Width
				if probe == 0 {
					first = got
				}
				if got.MinWidth != first.MinWidth || got.MaxWidth != first.MaxWidth {
					t.Fatalf("sibling content %v changed constraints: first=%+v got=%+v width=%v", content, first, got, width)
				}
				if got.MinWidth == got.MaxWidth && float32(got.MinWidth) != width {
					t.Fatalf("sibling content %v: tight width %v, layout width %v", content, got.MinWidth, width)
				}
				assertObs(t, test.name, got, test.minW, test.maxW, float32(got.MinHeight), float32(got.MaxHeight), true)
			}
		})
	}
}

func TestGridAutoTracksStretchAfterFractionalTrack(t *testing.T) {
	tree := NewTree()
	root := tree.NewNode(mkStyle(func(style *Style) {
		style.Display = DisplayGrid
		style.Size = Size[Dimension]{Width: Length(400), Height: Length(100)}
		style.GridTemplateColumns = NewGridTemplateTracks(
			GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(0), MaxTrackFlexFunc(0.5))),
			GridTemplateSingle(TrackAuto()),
			GridTemplateSingle(TrackAuto()),
		)
	}))
	fraction, _ := softOfferObservedGrid(tree, nil)
	first, _ := softOfferObservedGrid(tree, nil)
	second := tree.NewNode(DefaultStyle())
	left, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	})
	right, _ := softOfferObservedGrid(tree, func(style *Style) {
		style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, Length(0)
	})
	tree.SetChildren(second, left, right)
	tree.SetChildren(root, fraction, first, second)
	for _, observed := range []NodeID{fraction, first, left, right} {
		tree.ObserveConstraints(observed, true)
	}
	mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(100)})
	for _, want := range []struct {
		name     string
		observed NodeID
		width    float32
	}{
		{name: "fractional track", observed: fraction, width: 200},
		{name: "stretched automatic track", observed: first, width: 100},
		{name: "left item in a stretched automatic track", observed: left, width: 50},
		{name: "right item in a stretched automatic track", observed: right, width: 50},
	} {
		got := tree.ObservedConstraints(want.observed)
		assertObs(t, want.name, got, 0, want.width, float32(got.MinHeight), float32(got.MaxHeight), true)
		if width := tree.Layout(want.observed).Size.Width; width != want.width {
			t.Fatalf("%s: empty content width = %v, want the offered %v", want.name, width, want.width)
		}
	}
}

func TestFlexCrossPercentOfferNeedsKnownContainer(t *testing.T) {
	for _, test := range []struct {
		name      string
		column    bool
		alignSelf AlignSelf
		offer     float32
	}{
		{name: "unresolved height", alignSelf: AlignSelfStart, offer: 400},
		{name: "unresolved width", column: true, alignSelf: AlignSelfStart, offer: 400},
		{name: "resolved height", alignSelf: AlignSelfStretch, offer: 200},
		{name: "resolved width", column: true, alignSelf: AlignSelfStretch, offer: 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(400)}
			}))
			container := tree.NewNode(mkStyle(func(style *Style) {
				style.AlignSelf, style.JustifySelf = test.alignSelf, test.alignSelf
				if test.column {
					style.FlexDirection = FlexDirectionColumn
				}
			}))
			observed, leaf := softOfferObservedGrid(tree, func(style *Style) {
				if test.column {
					style.Size.Width = Percent(50)
				} else {
					style.Size.Height = Percent(50)
				}
			})
			tree.SetChildren(container, observed)
			tree.SetChildren(root, container)
			tree.ObserveConstraints(observed, true)
			for _, content := range []float32{0, test.offer / 2, test.offer} {
				tree.SetLeaf(leaf, fixedLeaf{w: content, h: content})
				tree.MarkDirty(leaf)
				mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(400)})
				got, size := tree.ObservedConstraints(observed), tree.Layout(observed).Size
				offer, cross := float32(got.MaxHeight), size.Height
				if test.column {
					offer, cross = float32(got.MaxWidth), size.Width
				}
				if offer != test.offer || cross > offer {
					t.Fatalf("content %v: offer = %v, want %v; layout cross size = %v", content, offer, test.offer, cross)
				}
			}
		})
	}
}

func TestFlexTightOnWeakLineIgnoresOwnContent(t *testing.T) {
	for _, test := range []struct {
		name  string
		basis Dimension
	}{
		{name: "definite basis", basis: Length(0)},
		{name: "varying basis", basis: Auto()},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree := NewTree()
			root := tree.NewNode(mkStyle(func(style *Style) {
				style.Display = DisplayGrid
				style.Size = Size[Dimension]{Width: Length(400), Height: Length(400)}
				style.JustifyContent = AlignContentStart
				style.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(400)))
			}))
			column := tree.NewNode(mkStyle(func(style *Style) { style.FlexDirection = FlexDirectionColumn }))
			observed, leaf := softOfferObservedGrid(tree, func(style *Style) {
				style.FlexGrow, style.FlexShrink, style.FlexBasis = 1, 1, test.basis
				style.MinSize.Height = Length(0)
			})
			sibling := tree.NewNode(mkStyle(func(style *Style) {
				style.FlexShrink = 0
				style.Size.Height = Length(50)
				style.Margin.Top = Percent(10)
			}))
			tree.SetChildren(column, observed, sibling)
			tree.SetChildren(root, column)
			tree.ObserveConstraints(observed, true)
			for _, want := range []struct{ content, height float32 }{{0, 350}, {100, 340}, {300, 320}} {
				tree.SetLeaf(leaf, fixedLeaf{w: want.content, h: 20})
				tree.MarkDirty(leaf)
				mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(400), Height: Definite(400)})
				if height := tree.Layout(observed).Size.Height; height != want.height {
					t.Fatalf("content %v: height = %v, want %v", want.content, height, want.height)
				}
				assertObs(t, test.name, tree.ObservedConstraints(observed), 0, 400, 0, 400, true)
			}
		})
	}
}
