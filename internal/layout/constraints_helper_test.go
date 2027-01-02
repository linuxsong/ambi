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

func approxEqF32(a, b float32) bool {
	if math.IsInf(float64(a), 1) && math.IsInf(float64(b), 1) {
		return true
	}
	if math.IsInf(float64(a), 1) || math.IsInf(float64(b), 1) {
		return false
	}
	return math.Abs(float64(a-b)) <= 1e-3
}

func assertObs(t *testing.T, name string, got ObservedConstraints, minW, maxW, minH, maxH float32, active bool) {
	t.Helper()
	if got.Active != active {
		t.Fatalf("%s: Active = %v, want %v (got %+v)", name, got.Active, active, got)
	}
	if !active {
		return
	}
	if !approxEqF32(float32(got.MinWidth), minW) || !approxEqF32(float32(got.MaxWidth), maxW) ||
		!approxEqF32(float32(got.MinHeight), minH) || !approxEqF32(float32(got.MaxHeight), maxH) {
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

func mustComputeObs(t *testing.T, tr *Tree, root NodeID, avail Size[AvailableSpace], options ...Options) {
	t.Helper()
	opts := Options{}
	if len(options) > 0 {
		opts = options[0]
	}
	if err := tr.Compute(root, avail, opts); err != nil {
		t.Fatalf("Compute failed: %v", err)
	}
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
		return Percent(float32(rng.IntN(9)+1) * 10)
	}
}

func genRandomEdges(rng *rand.Rand, maxPx float32, allowPct bool) Rect[Dimension] {
	if rng.IntN(3) != 0 {
		return Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
	}
	pick := func() Dimension {
		if allowPct && rng.IntN(5) == 0 {
			return Percent(float32(rng.IntN(15)))
		}
		return Length(float32(rng.IntN(int(maxPx) + 1)))
	}
	return Rect[Dimension]{Left: pick(), Right: pick(), Top: pick(), Bottom: pick()}
}

func genRandomTrack(rng *rand.Rand) GridTemplateComponent {
	switch rng.IntN(10) {
	case 0:
		return GridTemplateSingle(TrackLength(float32(40 + rng.IntN(160))))
	case 1:
		return GridTemplateSingle(TrackFlex(float32(1 + rng.IntN(3))))
	case 2:
		return GridTemplateSingle(TrackAuto())
	case 3:
		return GridTemplateSingle(TrackPercent(float32(2+rng.IntN(4)) * 10))
	case 4:
		return GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(float32(20+rng.IntN(60))), MaxTrackFlexFunc(1)))
	case 5:
		return GridTemplateSingle(TrackMinMax(MinTrackMaxContentFunc(), MaxTrackAutoFunc()))
	case 6:
		return GridTemplateSingle(TrackFitContentLength(float32(80 + rng.IntN(160))))
	case 7:
		return GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(float32(20+rng.IntN(60))), MaxTrackAutoFunc()))
	case 8:
		return GridTemplateSingle(TrackMinMax(MinTrackLengthFunc(float32(20+rng.IntN(60))), MaxTrackLengthFunc(float32(80+rng.IntN(120)))))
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
		AlignItemsNormal, AlignItemsStretch, AlignItemsStart, AlignItemsCenter, AlignItemsEnd, AlignItemsBaseline,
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
