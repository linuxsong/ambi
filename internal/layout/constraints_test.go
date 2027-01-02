package layout

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

var unboundedF32 = float32(math.Inf(1))

func observedBox(tree *Tree, content Leaf, mutate func(*Style)) (observed, leaf NodeID) {
	leaf = tree.NewLeaf(DefaultStyle(), content)
	observed = tree.NewNode(mkStyle(func(style *Style) {
		style.Display = DisplayGrid
		if mutate != nil {
			mutate(style)
		}
	}), leaf)
	tree.ObserveConstraints(observed, true)
	return observed, leaf
}

func TestConstraintsOfCommonLayouts(t *testing.T) {
	fill := func(style *Style) { style.FlexGrow, style.FlexBasis = 1, Length(0) }
	frColumns := NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)), GridTemplateSingle(TrackFlex(1)))
	tests := []struct {
		name                   string
		build                  func(tree *Tree, content Leaf) (root, observed NodeID)
		minW, maxW, minH, maxH float32
	}{
		{"fill beside a fixed sidebar", func(tree *Tree, content Leaf) (NodeID, NodeID) {
			side := tree.NewNode(mkStyle(func(s *Style) { s.Size.Width, s.FlexShrink = Length(240), 0 }))
			observed, _ := observedBox(tree, content, fill)
			return tree.NewNode(mkStyle(func(s *Style) { s.Size.Width = Length(400) }), side, observed), observed
		}, 160, 160, 0, 600},
		{"fill beside text", func(tree *Tree, content Leaf) (NodeID, NodeID) {
			text := tree.NewLeaf(DefaultStyle(), wrappingLeaf{minW: 40, maxW: 90, baseH: 20})
			observed, _ := observedBox(tree, content, fill)
			return tree.NewNode(mkStyle(func(s *Style) { s.Size.Width = Length(400) }), text, observed), observed
		}, 310, 310, 0, 600},
		{"equal columns of a fixed grid", func(tree *Tree, content Leaf) (NodeID, NodeID) {
			observed, _ := observedBox(tree, content, nil)
			other := tree.NewLeaf(DefaultStyle(), fixedLeaf{w: 30, h: 30})
			return tree.NewNode(mkStyle(func(s *Style) {
				s.Display, s.Size, s.GridTemplateColumns = DisplayGrid, lengthSize(500, 200), frColumns
			}), observed, other), observed
		}, 250, 250, 200, 200},
		{"equal columns of an auto-height grid", func(tree *Tree, content Leaf) (NodeID, NodeID) {
			observed, _ := observedBox(tree, content, nil)
			other := tree.NewLeaf(DefaultStyle(), fixedLeaf{w: 30, h: 30})
			return tree.NewNode(mkStyle(func(s *Style) {
				s.Display, s.Size.Width, s.GridTemplateColumns = DisplayGrid, Length(500), frColumns
			}), observed, other), observed
		}, 250, 250, 0, 600},
		{"content-sized popover", func(tree *Tree, content Leaf) (NodeID, NodeID) {
			observed, _ := observedBox(tree, content, nil)
			return tree.NewNode(mkStyle(func(s *Style) {
				s.MaxSize.Width, s.Padding = Length(360), edges(Length(16))
			}), observed), observed
		}, 0, 328, 0, 568},
		{"vertical scroll view", func(tree *Tree, content Leaf) (NodeID, NodeID) {
			observed, _ := observedBox(tree, content, func(s *Style) { s.FlexShrink = 0 })
			return tree.NewNode(mkStyle(func(s *Style) {
				s.Size, s.FlexDirection, s.Overflow.Y = lengthSize(320, 200), FlexDirectionColumn, OverflowScroll
			}), observed), observed
		}, 320, 320, 0, unboundedF32},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, size := range []float32{0, 100, 500, 5000} {
				for _, scale := range []float32{1, 1.5} {
					tree := NewTree()
					root, observed := test.build(tree, fixedLeaf{w: size, h: 60})
					mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)}, Options{RoundingScale: scale})
					got := tree.ObservedConstraints(observed)
					assertObs(t, test.name, got, test.minW, test.maxW, test.minH, test.maxH, true)
					if box := tree.Layout(observed).Size; test.minW == test.maxW && !approxEqF32(box.Width, test.minW) {
						t.Fatalf("content %v: width %v does not match tight %v", size, box.Width, test.minW)
					}
				}
			}
		})
	}
}

func TestConstraintsPopoverFitsContent(t *testing.T) {
	tree := NewTree()
	observed, _ := observedBox(tree, fixedLeaf{w: 180, h: 60}, nil)
	panel := tree.NewNode(mkStyle(func(s *Style) {
		s.MaxSize.Width, s.Padding = Length(360), edges(Length(16))
	}), observed)
	mustComputeObs(t, tree, panel, Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)})
	expectSize(t, tree, panel, 212, 92)
}

func TestConstraintsFollowContentMinimumOfSibling(t *testing.T) {
	for _, size := range []float32{0, 100, 500} {
		tree := NewTree()
		sibling := tree.NewLeaf(mkStyle(func(s *Style) { s.FlexBasis = Length(50) }), fixedLeaf{w: 100, h: 20})
		observed, _ := observedBox(tree, fixedLeaf{w: size, h: 20}, func(s *Style) { s.FlexBasis = Length(150) })
		root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(200, 100) }), sibling, observed)
		mustComputeObs(t, tree, root, maxContentAvailable())
		assertObs(t, "shrunk by the sibling's minimum", tree.ObservedConstraints(observed), 100, 100, 100, 100, true)
		expectSize(t, tree, observed, 100, 100)
	}
}

func TestConstraintsPercentOfContentSizedParent(t *testing.T) {
	tree := NewTree()
	observed, _ := observedBox(tree, fixedLeaf{w: 30, h: 20}, func(s *Style) { s.Size.Width = Percent(50) })
	middle := tree.NewNode(mkStyle(func(s *Style) { s.MinSize.Width, s.MaxSize.Width = Length(100), Length(50) }), observed)
	root := tree.NewNode(mkStyle(func(s *Style) { s.Size.Height = Length(200) }), middle)
	mustComputeObs(t, tree, root, maxContentAvailable())
	got := tree.ObservedConstraints(observed)
	if !got.Active || got.MinWidth == got.MaxWidth {
		t.Fatalf("width of a content-sized parent reported as tight: %+v", got)
	}
	expectSize(t, tree, middle, 100, 200)
	expectSize(t, tree, observed, 30, 200)
}

func TestConstraintsInWrappedFixedRow(t *testing.T) {
	for _, window := range []float32{240, 120} {
		for _, size := range []float32{0, 60, 500} {
			tree := NewTree()
			side := tree.NewNode(mkStyle(func(s *Style) { s.Size.Width, s.FlexShrink = Length(50), 0 }))
			observed, _ := observedBox(tree, fixedLeaf{w: size, h: 20}, func(s *Style) { s.FlexGrow, s.FlexBasis = 1, Length(0) })
			row := tree.NewNode(mkStyle(func(s *Style) { s.Size.Width = Length(200) }), side, observed)
			root := tree.NewNode(DefaultStyle(), row)
			mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(window), Height: Definite(100)})
			assertObs(t, "fill in a wrapped row", tree.ObservedConstraints(observed), 150, 150, 0, 100, true)
		}
	}
}

func TestConstraintsLowerBoundHolds(t *testing.T) {
	rng := rand.New(rand.NewPCG(31, 32))
	bounded := 0
	for iter := range 6000 {
		spec := buildRandomMixedTreeSpec(rng)
		tree, root, observed, child := instantiateTree(&spec, nil)
		for _, size := range []float32{0, 40, 500} {
			tree.SetLeaf(child, fixedLeaf{w: size, h: size})
			tree.MarkDirty(child)
			mustComputeObs(t, tree, root, spec.rootAvail)
			c := tree.ObservedConstraints(observed)
			if !c.Active {
				break
			}
			if c.MinWidth > 0 || c.MinHeight > 0 {
				bounded++
			}
			box := tree.nodes[observed].contentBoxSize()
			if box.Width < c.MinWidth-1e-3 || box.Height < c.MinHeight-1e-3 {
				t.Errorf("tree %d content %v: box %v below %+v", iter, size, box, c)
			}
			n := &tree.nodes[observed]
			if n.isExternal(absoluteAxisHorizontal) && box.Width > c.MaxWidth+1e-3 || n.isExternal(absoluteAxisVertical) && box.Height > c.MaxHeight+1e-3 {
				t.Errorf("tree %d content %v: box %v above tight %+v", iter, size, box, c)
			}
		}
	}
	if bounded < 1000 {
		t.Fatalf("too few lower bounds: %d", bounded)
	}
}

func TestConstraintsInsideFixedBoxes(t *testing.T) {
	for _, size := range []float32{0, 40, 500} {
		tree := NewTree()
		observed, _ := observedBox(tree, fixedLeaf{w: size, h: size}, func(s *Style) {
			s.MinSize.Width, s.MaxSize.Width, s.AlignSelf = Length(100), Length(100), AlignSelfStart
		})
		mustComputeObs(t, tree, tree.NewNode(DefaultStyle(), observed), Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)})
		assertObs(t, "equal limits", tree.ObservedConstraints(observed), 100, 100, 0, 600, true)
		expectSize(t, tree, observed, 100, size)
	}
	tests := []struct {
		name                   string
		parent, box            func(*Style)
		minW, maxW, minH, maxH float32
	}{
		{"fixed height in an auto-height column", func(s *Style) { s.Size.Width, s.FlexDirection = Length(400), FlexDirectionColumn },
			func(s *Style) { s.Size.Height = Length(100) }, 400, 400, 100, 100},
		{"fixed width in an auto-width row", func(s *Style) { s.Size.Height = Length(50) },
			func(s *Style) { s.Size.Width = Length(200) }, 200, 200, 50, 50},
		{"fixed width with a ratio", func(s *Style) { s.Size = lengthSize(800, 600) },
			func(s *Style) {
				s.Size.Width, s.AspectRatio, s.FlexShrink, s.AlignSelf = Length(200), 2, 0, AlignSelfStart
			}, 200, 200, 100, 100},
		{"ratio card in a vertical scroll view", func(s *Style) {
			s.Size, s.FlexDirection, s.Overflow.Y = lengthSize(320, 200), FlexDirectionColumn, OverflowScroll
		}, func(s *Style) { s.AspectRatio, s.FlexShrink = 2, 0 }, 320, 320, 160, 160},
		{"ratio card in a grid column", func(s *Style) {
			s.Display, s.Size.Width = DisplayGrid, Length(300)
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)))
		}, func(s *Style) { s.AspectRatio, s.JustifySelf = 2, AlignSelfStretch }, 300, 300, 150, 150},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, size := range []float32{0, 40, 500} {
				tree := NewTree()
				observed, _ := observedBox(tree, fixedLeaf{w: size, h: size}, func(s *Style) { s.FlexGrow = 1 })
				root := tree.NewNode(mkStyle(test.parent), tree.NewNode(mkStyle(test.box), observed))
				mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)})
				assertObs(t, test.name, tree.ObservedConstraints(observed), test.minW, test.maxW, test.minH, test.maxH, true)
			}
		})
	}
}

// What siblings take for certain is not offered, wherever they are written.
func TestConstraintsBesideFixedSiblings(t *testing.T) {
	rigid := func(mutate func(*Style)) func(*Style) {
		return func(s *Style) {
			s.FlexShrink = 0
			mutate(s)
		}
	}
	column := func(s *Style) { s.Size, s.FlexDirection = lengthSize(400, 300), FlexDirectionColumn }
	row := func(s *Style) { s.Size.Width = Length(400) }
	tests := []struct {
		name            string
		parent, sibling func(*Style)
		vertical        bool
		max             float32
	}{
		{"fixed width", row, rigid(func(s *Style) { s.Size.Width = Length(240) }), false, 160},
		{"fixed height", column, rigid(func(s *Style) { s.Size.Height = Length(40) }), true, 260},
		{"gap and margin", func(s *Style) { s.Size.Width, s.Gap.Width = Length(400), Length(10) },
			rigid(func(s *Style) { s.Size.Width, s.Margin.Left = Length(240), Length(5) }), false, 145},
		{"shrinkable", row, func(s *Style) { s.Size.Width = Length(240) }, false, 400},
		{"percentage of a fixed row", row, rigid(func(s *Style) { s.Size.Width = Percent(50) }), false, 200},
		{"percentage of a content-sized row", func(s *Style) { s.MaxSize.Width, s.AlignSelf = Length(400), AlignSelfStart },
			rigid(func(s *Style) { s.Size.Width = Percent(50) }), false, 400},
		{"as large as the row", row, rigid(func(s *Style) { s.Size.Width = Length(400) }), false, 0},
		{"larger than the row", row, rigid(func(s *Style) { s.Size.Width = Length(500) }), false, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, first := range []bool{false, true} {
				for _, size := range []float32{0, 40, 500} {
					tree := NewTree()
					sibling := tree.NewNode(mkStyle(test.sibling))
					observed, _ := observedBox(tree, fixedLeaf{w: size, h: size}, nil)
					children := []NodeID{sibling, observed}
					if first {
						children = []NodeID{observed, sibling}
					}
					root := tree.NewNode(DefaultStyle(), tree.NewNode(mkStyle(test.parent), children...))
					mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)})
					got := tree.ObservedConstraints(observed)
					lo, hi := got.MinWidth, got.MaxWidth
					if test.vertical {
						lo, hi = got.MinHeight, got.MaxHeight
					}
					if lo != 0 || !approxEqF32(float32(hi), test.max) {
						t.Fatalf("observed first %v, content %v: [%v, %v], want [0, %v]", first, size, lo, hi, test.max)
					}
				}
			}
		})
	}
}

type constraintsCase struct {
	name                   string
	parent, box            func(*Style)
	siblings               []func(*Style)
	minW, maxW, minH, maxH float32
}

// runConstraintsCases checks that the observed box gets the expected
// constraints with any content, and that its size agrees where they are tight.
func runConstraintsCases(t *testing.T, tests []constraintsCase) {
	t.Helper()
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, size := range []float32{0, 100, 500} {
				tree := NewTree()
				observed, _ := observedBox(tree, fixedLeaf{w: size, h: 20}, test.box)
				children := []NodeID{observed}
				for _, sibling := range test.siblings {
					children = append(children, tree.NewLeaf(mkStyle(sibling), fixedLeaf{w: 50, h: 20}))
				}
				root := tree.NewNode(mkStyle(test.parent), children...)
				mustComputeObs(t, tree, root, Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)})
				got := tree.ObservedConstraints(observed)
				if got.MinWidth != float64(test.minW) || got.MaxWidth != float64(test.maxW) || got.MinHeight != float64(test.minH) || got.MaxHeight != float64(test.maxH) {
					t.Errorf("content %v: got [%v..%v] x [%v..%v], want [%v..%v] x [%v..%v], size %v", size, got.MinWidth, got.MaxWidth, got.MinHeight, got.MaxHeight,
						test.minW, test.maxW, test.minH, test.maxH, tree.Layout(observed).Size)
				}
				n := &tree.nodes[observed]
				box := n.contentBoxSize()
				if n.isExternal(absoluteAxisHorizontal) && test.minW == test.maxW && !approxEqF32(float32(box.Width), test.minW) ||
					n.isExternal(absoluteAxisVertical) && test.minH == test.maxH && !approxEqF32(float32(box.Height), test.minH) {
					t.Errorf("content %v: size %v does not match the tight constraints", size, box)
				}
			}
		})
	}
}

func TestConstraintsOfFlexItems(t *testing.T) {
	row := func(s *Style) { s.Size = lengthSize(400, 100) }
	wrapping := func(s *Style) { s.Size, s.FlexWrap = lengthSize(400, 100), FlexWrapWrap }
	fill := func(s *Style) { s.FlexGrow, s.FlexBasis = 1, Length(0) }
	width := func(width, shrink float32) func(*Style) {
		return func(s *Style) { s.Size.Width, s.FlexShrink = Length(width), shrink }
	}
	runConstraintsCases(t, []constraintsCase{
		{"grows from its content", row, func(s *Style) { s.FlexGrow = 1 }, nil, 400, 400, 100, 100},
		{"grows beside another", row, fill, []func(*Style){fill}, 200, 200, 100, 100},
		{"grows beside an item that may shrink", row, func(s *Style) { s.FlexGrow = 1 }, []func(*Style){width(100, 1)}, 300, 300, 100, 100},
		{"grows up to a maximum", row, func(s *Style) { fill(s); s.MaxSize.Width = Length(150) }, []func(*Style){fill}, 150, 150, 100, 100},
		{"shrinks from its width", row, width(200, 1), []func(*Style){width(300, 1)}, 160, 160, 100, 100},
		{"fixed width on a full line", row, width(200, 0), []func(*Style){width(300, 1)}, 200, 200, 100, 100},
		{"content width", row, func(s *Style) { s.AlignSelf = AlignSelfStart }, nil, 0, 400, 0, 100},
		{"minimum above the line", row, func(s *Style) { s.MinSize.Width, s.FlexShrink = Length(500), 0 }, nil, 500, 500, 100, 100},
		{"scrolls along the line", row, func(s *Style) { fill(s); s.Overflow.X = OverflowScroll }, nil, 0, unboundedF32, 100, 100},
		{"clips along the line", row, func(s *Style) { fill(s); s.Overflow.X = OverflowClip }, nil, 400, 400, 100, 100},
		{"grows on a wrapping line", wrapping, fill, []func(*Style){width(300, 1)}, 100, 100, 0, 100},
		{"content width on a wrapping line", wrapping, nil, []func(*Style){width(300, 1)}, 0, 400, 0, 100},
		{"fixed width on its own line", wrapping, width(180, 0), []func(*Style){width(300, 0)}, 180, 180, 0, 100},
		{"grows in a collapsing toolbar", func(s *Style) { row(s); s.ToolbarOverflow = true }, fill, []func(*Style){width(100, 1)}, 0, 400, 100, 100},
		{"half of a fixed height", row, func(s *Style) { s.Size.Height = Percent(50) }, nil, 0, 400, 50, 50},
		{"half of a content height", func(s *Style) { s.Size.Width, s.AlignSelf = Length(400), AlignSelfStart }, func(s *Style) { s.Size.Height = Percent(50) }, nil, 0, 400, 0, 600},
	})
}

func TestConstraintsOfGridItems(t *testing.T) {
	columns := func(align AlignContent, tracks ...TrackSizingFunction) func(*Style) {
		return func(s *Style) {
			s.Display, s.Size, s.JustifyContent = DisplayGrid, lengthSize(400, 100), align
			components := make([]GridTemplateComponent, len(tracks))
			for i, track := range tracks {
				components[i] = GridTemplateSingle(track)
			}
			s.GridTemplateColumns = NewGridTemplateTracks(components...)
		}
	}
	stretch := AlignContentStretch
	halfFraction := TrackMinMax(MinTrackLengthFunc(0), MaxTrackFlexFunc(0.5))
	second := func(s *Style) {
		s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
	}
	both := func(s *Style) {
		s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(1), End: GridPlacementLine(3)}
	}
	tests := []constraintsCase{
		{"fraction", columns(stretch, TrackFlex(1)), nil, nil, 400, 400, 100, 100},
		{"fraction from zero", columns(stretch, TrackMinMax(MinTrackLengthFunc(0), MaxTrackFlexFunc(1))), nil, nil, 400, 400, 100, 100},
		{"fraction beside a fixed column", columns(stretch, TrackLength(100), TrackFlex(1)), second, nil, 300, 300, 100, 100},
		{"percentage", columns(stretch, TrackPercent(50)), nil, nil, 200, 200, 100, 100},
		{"only automatic column", columns(stretch, TrackAuto()), nil, nil, 400, 400, 100, 100},
		{"automatic beside a fixed column", columns(stretch, TrackLength(100), TrackAuto()), second, nil, 300, 300, 100, 100},
		{"automatic column that does not stretch", columns(AlignContentStart, TrackAuto()), nil, nil, 0, 400, 100, 100},
		{"two automatic columns", columns(stretch, TrackAuto(), TrackAuto()), nil, []func(*Style){nil}, 0, 400, 100, 100},
		{"automatic beside a fraction", columns(stretch, halfFraction, TrackAuto()), second, nil, 0, 400, 100, 100},
		{"fit-content", columns(stretch, TrackFitContentLength(100)), nil, nil, 0, 400, 100, 100},
		{"max-content minimum", columns(stretch, TrackMinMax(MinTrackMaxContentFunc(), MaxTrackAutoFunc())), nil, nil, 400, 400, 100, 100},
		{"max-content minimum with a fraction", columns(stretch, TrackMinMax(MinTrackMaxContentFunc(), MaxTrackFlexFunc(1))), nil, nil, 400, 400, 100, 100},
		{"fixed size in an automatic column", columns(stretch, TrackAuto(), TrackAuto()), func(s *Style) { s.Size = lengthSize(80, 50) }, []func(*Style){nil}, 80, 80, 50, 50},
		{"aligned to the start", columns(stretch, TrackFlex(1)), func(s *Style) { s.JustifySelf = AlignSelfStart }, nil, 0, 400, 100, 100},
		{"repeated columns", func(s *Style) {
			s.Display, s.Size = DisplayGrid, lengthSize(400, 100)
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatAutoFill(), TrackLength(80)))
		}, nil, nil, 80, 80, 100, 100},
	}
	contentWidth := func(align AlignContent) func(*Style) {
		return func(s *Style) {
			columns(align, TrackLength(100), TrackLength(100))(s)
			s.Size.Width, s.MinSize.Width, s.JustifySelf = Auto(), Length(400), AlignSelfStart
		}
	}
	tests = append(tests, constraintsCase{"span in a grid as wide as its content", contentWidth(AlignContentStart), both, nil, 200, 200, 100, 100})
	for _, align := range []AlignContent{AlignContentSpaceBetween, AlignContentSpaceAround, AlignContentSpaceEvenly} {
		tests = append(tests,
			constraintsCase{fmt.Sprint("distributed span in a grid as wide as its content, ", align), contentWidth(align), both, nil, 0, 800, 100, 100},
			constraintsCase{fmt.Sprint("distributed span, safe ", align), columns(align.Safe(), TrackLength(100), TrackAuto()), both, nil, 0, 400, 100, 100},
			constraintsCase{fmt.Sprint("distributed span, unsafe ", align), columns(align.Unsafe(), TrackLength(100), TrackAuto()), both, nil, 0, 400, 100, 100})
	}
	runConstraintsCases(t, tests)
}

// An item that does not fill its grid area is offered the area if its content
// cannot change it, and otherwise what the other tracks leave for certain.
func TestConstraintsBesideOtherTracks(t *testing.T) {
	grid := func(mutate func(*Style), tracks ...TrackSizingFunction) func(*Style) {
		return func(s *Style) {
			s.Display, s.Size = DisplayGrid, lengthSize(400, 100)
			components := make([]GridTemplateComponent, len(tracks))
			for i, track := range tracks {
				components[i] = GridTemplateSingle(track)
			}
			s.GridTemplateColumns = NewGridTemplateTracks(components...)
			if mutate != nil {
				mutate(s)
			}
		}
	}
	in := func(start, end int16, self AlignSelf, mutate func(*Style)) func(*Style) {
		return func(s *Style) {
			s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(start), End: GridPlacementLine(end)}
			s.JustifySelf = self
			if mutate != nil {
				mutate(s)
			}
		}
	}
	first, second := in(1, 2, AlignSelfStart, nil), in(2, 3, AlignSelfStart, nil)
	atLeast := func(size float32, maxFn MaxTrackSizingFunction) TrackSizingFunction {
		return TrackMinMax(MinTrackLengthFunc(size), maxFn)
	}
	contentWidth := func(s *Style) { s.Size.Width, s.MaxSize.Width = Auto(), Length(400) }
	scrollX := func(s *Style) { s.Overflow.X = OverflowScroll }
	absolute := func(s *Style) { s.Position, s.Inset = PositionAbsolute, edges(Auto()) }
	runConstraintsCases(t, []constraintsCase{
		{"fixed column", grid(nil, TrackLength(240), TrackFlex(1)), second, nil, 0, 160, 100, 100},
		{"fixed column, centered", grid(nil, TrackLength(240), TrackFlex(1)), in(2, 3, AlignSelfCenter, nil), nil, 0, 160, 100, 100},
		{"fixed column, at the end", grid(nil, TrackLength(240), TrackFlex(1)), in(2, 3, AlignSelfEnd, nil), nil, 0, 160, 100, 100},
		{"fixed column and a content-sized one", grid(func(s *Style) { s.JustifyContent = AlignContentStart }, TrackLength(240), TrackAuto()), second, nil, 0, 160, 100, 100},
		{"gap and margin", grid(func(s *Style) { s.Gap.Width = Length(10) }, TrackLength(240), TrackFlex(1)),
			in(2, 3, AlignSelfStart, func(s *Style) { s.Margin.Left = Length(5) }), nil, 0, 145, 100, 100},
		{"column with a minimum", grid(nil, atLeast(240, MaxTrackFlexFunc(1)), TrackFlex(1)), second, nil, 0, 160, 100, 100},
		{"column sized by content", grid(nil, TrackAuto(), TrackFlex(1)), second, nil, 0, 400, 100, 100},
		{"another fraction", grid(nil, TrackFlex(1), TrackFlex(1)), second, nil, 0, 400, 100, 100},
		{"another fraction, both from zero", grid(nil, atLeast(0, MaxTrackFlexFunc(1)), atLeast(0, MaxTrackFlexFunc(1))), second, nil, 0, 200, 100, 100},
		{"percentage column", grid(nil, TrackPercent(25), TrackFlex(1)), second, nil, 0, 300, 100, 100},
		{"percentage column of a content-sized grid", grid(contentWidth, TrackPercent(25), TrackAuto()), second, nil, 0, 400, 100, 100},
		{"fixed column of a content-sized grid", grid(contentWidth, TrackLength(240), TrackAuto()), second, nil, 0, 160, 100, 100},
		{"column as large as the grid", grid(nil, TrackLength(400), TrackFlex(1)), second, nil, 0, 0, 100, 100},
		{"column larger than the grid", grid(nil, TrackLength(500), TrackFlex(1)), second, nil, 0, 0, 100, 100},
		{"inside a fixed column", grid(nil, TrackLength(240), TrackFlex(1)), first, nil, 0, 240, 100, 100},
		{"inside a fixed column larger than the grid", grid(nil, TrackLength(500), TrackFlex(1)), first, nil, 0, 500, 100, 100},
		{"inside a fixed column of a scrolled grid", grid(scrollX, TrackLength(240), TrackFlex(1)), first, nil, 0, 240, 100, 100},
		{"beside a fixed column of a scrolled grid", grid(scrollX, TrackLength(240), TrackFlex(1)), second, nil, 0, unboundedF32, 100, 100},
		{"half of a fixed column", grid(nil, TrackLength(240), TrackFlex(1)), in(1, 2, AlignSelfStart, func(s *Style) { s.MaxSize.Width = Percent(50) }), nil, 0, 120, 100, 100},
		{"span over fixed columns and a gap", grid(func(s *Style) { s.Gap.Width = Length(10) }, TrackLength(100), TrackLength(50), TrackFlex(1)),
			in(1, 3, AlignSelfStart, nil), nil, 0, 160, 100, 100},
		{"span that leaves a fixed column", grid(nil, TrackLength(100), TrackFlex(1), TrackLength(60)), in(1, 3, AlignSelfStart, nil), nil, 0, 340, 100, 100},
		{"inside a column that content may widen", grid(nil, atLeast(50, MaxTrackAutoFunc()), atLeast(50, MaxTrackLengthFunc(250))), first, nil, 0, 350, 100, 100},
		{"inside a column between two sizes", grid(nil, atLeast(50, MaxTrackLengthFunc(90)), TrackLength(100)), first, nil, 0, 90, 100, 100},
		{"absolute in a fixed column", grid(nil, TrackLength(100), TrackFlex(1)), in(1, 2, AlignSelfStart, absolute), nil, 0, 100, 0, 100},
		{"absolute, half of a fixed column", grid(nil, TrackLength(100), TrackFlex(1)), in(1, 2, AlignSelfStart, func(s *Style) { absolute(s); s.MaxSize.Width = Percent(50) }), nil, 0, 50, 0, 100},
		{"absolute in a column sized by its items", grid(nil, TrackAuto(), TrackFlex(1)), in(1, 2, AlignSelfStart, absolute), []func(*Style){nil}, 0, 50, 0, 100},
		{"absolute without a column", grid(nil, TrackLength(100), TrackFlex(1)), absolute, nil, 0, 400, 0, 100},
		{"absolute in a grid without tracks", func(s *Style) { s.Display, s.Size = DisplayGrid, lengthSize(400, 100) }, absolute, nil, 0, 400, 0, 100},
		{"fixed row", grid(func(s *Style) {
			s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(40)), GridTemplateSingle(TrackFlex(1)))
		}, TrackFlex(1)), func(s *Style) {
			s.GridRow = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
			s.AlignSelf = AlignSelfStart
		}, nil, 400, 400, 0, 60},
	})
}

// The limit reaches boxes inside the item, in logical pixels at any scale, and
// also if the observed box is added to a grid that is already laid out.
func TestConstraintsBelowGridItemAddedLater(t *testing.T) {
	for _, scale := range []float32{0, 1, 2, 1.5} {
		for _, later := range []bool{false, true} {
			tree := NewTree()
			observed, _ := observedBox(tree, fixedLeaf{w: 500, h: 20}, func(s *Style) { s.AlignSelf = AlignSelfStart })
			item := tree.NewNode(mkStyle(func(s *Style) {
				s.JustifySelf, s.AlignSelf, s.Padding.Left = AlignSelfStart, AlignSelfStart, Length(20)
				s.GridColumn = Line[GridPlacement]{Start: GridPlacementLine(2), End: GridPlacementLine(3)}
			}))
			grid := tree.NewNode(mkStyle(func(s *Style) {
				s.Display, s.MaxSize.Width = DisplayGrid, Length(400)
				s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(240)), GridTemplateSingle(TrackAuto()))
			}), item)
			root := tree.NewNode(mkStyle(func(s *Style) { s.AlignItems = AlignItemsStart }), grid)
			available := Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)}
			if later {
				mustComputeObs(t, tree, root, available, Options{RoundingScale: scale})
			}
			tree.SetChildren(item, observed)
			mustComputeObs(t, tree, root, available, Options{RoundingScale: scale})
			assertObs(t, fmt.Sprintf("scale %v, later %v", scale, later), tree.ObservedConstraints(observed), 0, 140, 0, 600, true)
		}
	}
}

func TestConstraintsOfAbsoluteItems(t *testing.T) {
	parent := func(s *Style) { s.Size, s.Padding = lengthSize(500, 300), edges(Length(7)) }
	absolute := func(mutate func(*Style)) func(*Style) {
		return func(s *Style) {
			s.Position, s.Inset = PositionAbsolute, edges(Auto())
			mutate(s)
		}
	}
	corner := func(s *Style) { s.Inset.Left, s.Inset.Top, s.MaxSize.Width = Length(20), Length(10), Length(240) }
	runConstraintsCases(t, []constraintsCase{
		{"all insets", parent, absolute(func(s *Style) {
			s.Inset = Rect[Dimension]{Left: Length(20), Right: Length(30), Top: Length(10), Bottom: Length(40)}
		}), nil, 450, 450, 250, 250},
		{"placed at a corner", parent, absolute(corner), nil, 0, 240, 0, 290},
		{"scrolls vertically", parent, absolute(func(s *Style) { corner(s); s.Overflow.Y = OverflowScroll }), nil, 0, 240, 0, unboundedF32},
		{"percentages", parent, absolute(func(s *Style) { s.Size = Size[Dimension]{Width: Percent(50), Height: Percent(50)} }), nil, 250, 250, 150, 150},
	})
}

// The viewport does not depend on content, so percentages of it are always fine. The
// insets of an absolute root only count against a definite viewport. Otherwise the root
// is laid out in flow and they move it.
func TestConstraintsOfRoots(t *testing.T) {
	definite := Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)}
	endlessWidth := Size[AvailableSpace]{Width: MaxContent(), Height: Definite(600)}
	absolute := func(s *Style) {
		s.Position, s.Inset = PositionAbsolute, edges(Auto())
		s.Inset.Left, s.Inset.Top = Length(100), Length(50)
	}
	limited := func(s *Style) { s.Size.Width, s.MaxSize.Width, s.AlignSelf = Length(600), Percent(50), AlignSelfStart }
	for _, test := range []struct {
		name                   string
		root                   func(*Style)
		available              Size[AvailableSpace]
		minW, maxW, minH, maxH float32
	}{
		{"absolute", absolute, definite, 0, 700, 0, 550},
		{"absolute, endless width", absolute, endlessWidth, 0, unboundedF32, 0, 600},
		{"percentage maximum", limited, definite, 400, 400, 0, 600},
		{"percentage maximum, endless width", limited, endlessWidth, 600, 600, 0, 600},
	} {
		for _, size := range []float32{0, 100, 1000} {
			tree := NewTree()
			root, _ := observedBox(tree, fixedLeaf{w: size, h: 20}, test.root)
			mustComputeObs(t, tree, root, test.available)
			assertObs(t, fmt.Sprintf("%s, content %v", test.name, size), tree.ObservedConstraints(root), test.minW, test.maxW, test.minH, test.maxH, true)
		}
	}
}

// Nothing of an observation may stay behind once it ends. The flags would send every
// later layout of the ancestors through the observed paths.
func TestConstraintsLeaveNoStateBehind(t *testing.T) {
	tree := NewTree()
	observed, child := observedBox(tree, fixedLeaf{w: 10, h: 10}, nil)
	grid := tree.NewNode(mkStyle(func(s *Style) { s.Display = DisplayGrid }), observed)
	root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(300, 100) }), grid)
	available := Size[AvailableSpace]{Width: Definite(800), Height: Definite(600)}
	check := func(name string) {
		t.Helper()
		mustComputeObs(t, tree, root, available)
		for _, id := range []NodeID{root, grid, observed, child} {
			if flags := tree.nodes[id].observed; flags != 0 {
				t.Errorf("%s: node %d keeps flags %05b", name, id, flags)
			}
		}
		if len(tree.observedConstraints)+len(tree.observedSubtree)+len(tree.gridSpaces) != 0 {
			t.Errorf("%s: %d observed, %d ancestors, %d grid spaces left", name, len(tree.observedConstraints), len(tree.observedSubtree), len(tree.gridSpaces))
		}
	}
	mustComputeObs(t, tree, root, available)
	if tree.nodes[root].observed == 0 || len(tree.gridSpaces) == 0 {
		t.Fatal("nothing is observed")
	}
	tree.ObserveConstraints(observed, false)
	check("observation off")

	tree.ObserveConstraints(observed, true)
	mustComputeObs(t, tree, root, available)
	tree.SetChildren(grid)
	tree.Remove(observed)
	tree.SetChildren(grid, child)
	check("observed node removed")
}

// A settled grid with an observed item is laid out again without allocating.
func TestObservedGridZeroAlloc(t *testing.T) {
	tree := NewTree()
	observed, _ := observedBox(tree, fixedLeaf{w: 60, h: 20}, func(s *Style) { s.JustifySelf = AlignSelfStart })
	absolute, _ := observedBox(tree, fixedLeaf{w: 60, h: 20}, func(s *Style) { s.Position, s.Inset = PositionAbsolute, edges(Auto()) })
	grid := tree.NewNode(mkStyle(func(s *Style) {
		s.Display = DisplayGrid
		s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(100)), GridTemplateSingle(TrackFlex(1)))
	}), observed, absolute)
	width := float32(800)
	compute := func() {
		width = 1610 - width
		if err := tree.Compute(grid, definiteAvailable(width, 600), Options{RoundingScale: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		compute()
	}
	if allocs := testing.AllocsPerRun(40, compute); allocs != 0 {
		t.Fatalf("observed grid: %v allocs/op, want 0", allocs)
	}
}

func TestConstraintsOfRatioBoxes(t *testing.T) {
	row := func(s *Style) { s.Size = lengthSize(400, 200) }
	contentHeight := func(s *Style) { s.Size.Width = Length(400) }
	grid := func(column, line TrackSizingFunction) func(*Style) {
		return func(s *Style) {
			s.Display, s.Size, s.JustifyContent, s.AlignContent = DisplayGrid, lengthSize(400, 300), AlignContentStart, AlignContentStart
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(column))
			s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(line))
		}
	}
	ratio := func(value float32, mutate func(*Style)) func(*Style) {
		return func(s *Style) {
			s.AspectRatio = value
			mutate(s)
		}
	}
	start := func(s *Style) { s.AlignSelf, s.JustifySelf = AlignSelfStart, AlignSelfStart }
	runConstraintsCases(t, []constraintsCase{
		{"fixed width in a row", row, ratio(2, func(s *Style) { start(s); s.Size.Width, s.FlexShrink = Length(100), 0 }), nil, 100, 100, 50, 50},
		{"percentage height in a fixed row", row, ratio(2, func(s *Style) { s.Size.Height, s.FlexShrink = Percent(50), 0 }), nil, 200, 200, 100, 100},
		{"percentage width in a fixed column", grid(TrackLength(200), TrackAuto()), ratio(2, func(s *Style) { start(s); s.Size.Width = Percent(50) }), nil, 100, 100, 50, 50},
		{"stretched width in a fixed column", grid(TrackLength(200), TrackAuto()), ratio(2, func(s *Style) { s.JustifySelf = AlignSelfStretch }), nil, 200, 200, 100, 100},
		{"percentage minimum", grid(TrackLength(200), TrackLength(100)), ratio(2, func(s *Style) { start(s); s.MinSize.Width = Percent(25) }), nil, 50, 200, 0, 100},
		{"percentage maximum of a fixed row", row, ratio(2, func(s *Style) { start(s); s.Size.Width, s.MaxSize.Height = Length(100), Percent(50) }), nil, 100, 100, 50, 50},
		{"percentage maximum of a row as tall as its content", contentHeight, ratio(2, func(s *Style) { start(s); s.Size.Width, s.MaxSize.Height = Length(100), Percent(50) }), nil, 0, 100, 0, 50},
		{"percentage maximum of a fixed cell", grid(TrackLength(200), TrackLength(100)), ratio(2, func(s *Style) { start(s); s.Size.Width, s.MaxSize.Height = Length(100), Percent(50) }), nil, 100, 100, 50, 50},
		{"percentage maximum of a cell as tall as its content", grid(TrackLength(200), TrackAuto()), ratio(2, func(s *Style) { start(s); s.Size.Width, s.MaxSize.Height = Length(100), Percent(50) }), nil, 0, 100, 0, 50},
		{"stretched in a row as tall as its content", contentHeight, ratio(2, func(s *Style) { s.Size.Width = Length(100) }), nil, 100, 100, 50, 50},
		{"stretched beside a taller item", contentHeight, ratio(2, func(s *Style) { s.Size.Width = Length(100) }), []func(*Style){func(s *Style) { s.Size.Height = Length(200) }}, 100, 100, 200, 200},
	})
}

// Content can move an external axis through the other axis. A second build
// settles that here; rare trees take longer and rely on the caller's limit.
func TestConstraintsSettleOnSecondBuild(t *testing.T) {
	build := func(c ObservedConstraints) Leaf {
		width := float32(math.Min(300, c.MaxWidth))
		return fixedLeaf{w: width, h: float32(math.Ceil(6000/math.Max(float64(width), 20)/20) * 20)}
	}
	builds := func(tree *Tree, root, observed, child NodeID, available Size[AvailableSpace]) int {
		mustComputeObs(t, tree, root, available)
		seen := tree.ObservedConstraints(observed)
		for count := 1; ; count++ {
			tree.SetLeaf(child, build(seen))
			tree.MarkDirty(child)
			mustComputeObs(t, tree, root, available)
			now := tree.ObservedConstraints(observed)
			if now == seen || count > 2 {
				return count
			}
			seen = now
		}
	}

	tree := NewTree()
	observed, child := observedBox(tree, fixedLeaf{}, nil)
	square := tree.NewNode(mkStyle(func(s *Style) { s.AspectRatio = 1 }))
	root := tree.NewNode(mkStyle(func(s *Style) {
		s.Display, s.Size.Width = DisplayGrid, Length(400)
		s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackFlex(1)), GridTemplateSingle(TrackAuto()))
	}), observed, square)
	if got := builds(tree, root, observed, child, maxContentAvailable()); got != 2 {
		t.Fatalf("square beside the content: %d builds, want 2", got)
	}
	assertObs(t, "square beside the content", tree.ObservedConstraints(observed), 380, 380, 0, unboundedF32, true)

	rng := rand.New(rand.NewPCG(11, 12))
	twice := 0
	for iter := range 6000 {
		spec := buildRandomMixedTreeSpec(rng)
		tree, root, observed, child := instantiateTree(&spec, fixedLeaf{})
		got := builds(tree, root, observed, child, spec.rootAvail)
		if got > 2 {
			t.Errorf("tree %d did not settle on the second build", iter)
		} else if got == 2 {
			twice++
		}
	}
	if twice == 0 {
		t.Fatal("no random tree needed a second build")
	}
}

// The first build sees a node without children. Gaining an empty child must
// not change what it was told.
func TestConstraintsSurviveFirstChild(t *testing.T) {
	check := func(name string, tree *Tree, root, observed, child NodeID, available Size[AvailableSpace]) {
		t.Helper()
		tree.SetChildren(observed)
		mustComputeObs(t, tree, root, available)
		want, before := tree.ObservedConstraints(observed), tree.Layout(observed).Size
		tree.SetChildren(observed, child)
		mustComputeObs(t, tree, root, available)
		got, after, n := tree.ObservedConstraints(observed), tree.Layout(observed).Size, &tree.nodes[observed]
		// An axis that follows the content may still move with its baseline.
		if got != want || n.isExternal(absoluteAxisHorizontal) && after.Width != before.Width || n.isExternal(absoluteAxisVertical) && after.Height != before.Height {
			t.Errorf("%s: %+v size %v, without a child %+v size %v", name, got, after, want, before)
		}
	}
	tree := NewTree()
	observed, child := observedBox(tree, fixedLeaf{}, func(s *Style) {
		s.FlexGrow, s.FlexBasis, s.AspectRatio, s.MaxSize.Width, s.AlignSelf = 1, Length(0), 2, Length(100), AlignSelfStretch
	})
	root := tree.NewNode(mkStyle(func(s *Style) { s.Size = lengthSize(400, 200) }), observed)
	check("ratio with a maximum", tree, root, observed, child, maxContentAvailable())

	rng := rand.New(rand.NewPCG(41, 42))
	for iter := range 6000 {
		spec := buildRandomMixedTreeSpec(rng)
		tree, root, observed, child := instantiateTree(&spec, fixedLeaf{})
		check(fmt.Sprint("tree ", iter), tree, root, observed, child, spec.rootAvail)
	}
}

func TestConstraintsKeepContentBaseline(t *testing.T) {
	baselineLeaf := func(w, h, baseline float32) Leaf {
		return &testBaselineLeaf{
			measure:   fixedMeasure(w, h),
			baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: baseline, HasFirst: true} },
		}
	}
	for _, test := range []struct{ baseline, height float32 }{{20, 280}, {60, 240}, {20, 280}} {
		tree := NewTree()
		observed, _ := observedBox(tree, baselineLeaf(100, 100, test.baseline), nil)
		sibling := tree.NewLeaf(DefaultStyle(), baselineLeaf(100, 210, 200))
		root := tree.NewNode(mkStyle(func(s *Style) {
			s.Display, s.Size.Width, s.AlignItems = DisplayGrid, Length(200), AlignItemsBaseline
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(100)), GridTemplateSingle(TrackLength(100)))
		}), observed, sibling)
		mustComputeObs(t, tree, root, maxContentAvailable())
		expectSize(t, tree, root, 200, test.height)
		if got := tree.ObservedConstraints(observed); got.MinHeight == got.MaxHeight {
			t.Fatalf("baseline-aligned height reported as tight: %+v", got)
		}
	}
}

// Incremental layout with observed nodes must equal a layout from scratch.
func TestObservedLayoutMatchesFreshTree(t *testing.T) {
	rng := rand.New(rand.NewPCG(21, 22))
	for iter := range 3000 {
		spec := buildRandomMixedTreeSpec(rng)
		tree, root, observed, child := instantiateTree(&spec, nil)
		mustComputeObs(t, tree, root, spec.rootAvail)
		available := spec.rootAvail
		for step, leaf := range []Leaf{fixedLeaf{w: 120, h: 40}, wrappingLeaf{minW: 30, maxW: 400, baseH: 18}, fixedLeaf{w: 5, h: 300}, nil} {
			observe := step != 2
			tree.ObserveConstraints(observed, observe)
			if leaf == nil {
				available = Size[AvailableSpace]{Width: Definite(333), Height: Definite(222)}
				leaf = fixedLeaf{w: 5, h: 300}
			} else {
				tree.SetLeaf(child, leaf)
				tree.MarkDirty(child)
			}
			mustComputeObs(t, tree, root, available)
			fresh, freshRoot, freshObserved, _ := instantiateTree(&spec, leaf)
			fresh.ObserveConstraints(freshObserved, observe)
			mustComputeObs(t, fresh, freshRoot, available)
			if got, want := tree.ObservedConstraints(observed), fresh.ObservedConstraints(freshObserved); got != want {
				t.Fatalf("tree %d step %d: constraints %+v, fresh tree %+v", iter, step, got, want)
			}
			for id := range tree.nodes {
				if got, want := tree.Layout(NodeID(id)), fresh.Layout(NodeID(id)); got != want {
					t.Fatalf("tree %d step %d node %d: layout %+v, fresh tree %+v", iter, step, id, got, want)
				}
			}
		}
	}
}

// Content that grows along an external axis must not move that axis. Its
// baseline stays put, because a baseline can change the size of other items.
func TestTightAxisIgnoresContentAlongIt(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x14d2a4, 0x20270102))
	checked := [2]int{}
	for iter := range 6000 {
		spec := buildRandomMixedTreeSpec(rng)
		tree, root, observed, child := instantiateTree(&spec, nil)
		mustComputeObs(t, tree, root, spec.rootAvail)
		base, baseSize := tree.ObservedConstraints(observed), tree.Layout(observed).Size
		if !base.Active {
			continue
		}
		n := &tree.nodes[observed]
		for axis, tight := range [2]bool{n.isExternal(absoluteAxisHorizontal), n.isExternal(absoluteAxisVertical)} {
			if !tight {
				continue
			}
			checked[axis]++
			for _, extent := range []float32{0, 100, 500, 5000} {
				size := fixedLeaf{w: extent, h: 15}
				if axis == 1 {
					size = fixedLeaf{w: 20, h: extent}
				}
				tree.SetLeaf(child, &testBaselineLeaf{
					measure:   size.Measure,
					baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 15, HasFirst: true} },
				})
				tree.MarkDirty(child)
				mustComputeObs(t, tree, root, spec.rootAvail)
				got := tree.Layout(observed).Size
				if axis == 0 && !f32BitEq(got.Width, baseSize.Width) || axis == 1 && !f32BitEq(got.Height, baseSize.Height) {
					t.Errorf("tree %d axis %d extent %v: size %v, want %v (constraints %+v, now %+v)",
						iter, axis, extent, got, baseSize, base, tree.ObservedConstraints(observed))
				}
			}
		}
	}
	if checked[0] < 500 || checked[1] < 500 {
		t.Fatalf("too few tight axes: %v", checked)
	}
	t.Logf("tight axes checked: %v", checked)
}
