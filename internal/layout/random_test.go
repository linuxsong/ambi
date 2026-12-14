package layout

import (
	"math"
	"math/rand/v2"
	"testing"
)

// TestRandomTreesAreFinite lays out random (valid) trees and checks that
// layout never panics and never produces non-finite values.
func TestRandomTreesAreFinite(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	tree := NewTree()

	var build func(depth int) NodeID
	build = func(depth int) NodeID {
		if depth == 0 || rng.IntN(3) == 0 {
			return tree.NewLeaf(randomTreeStyle(rng), randomTestLeaf(rng, true))
		}
		children := make([]NodeID, rng.IntN(5))
		for i := range children {
			children[i] = build(depth - 1)
		}
		return tree.NewNode(randomTreeStyle(rng), children...)
	}
	finite := func(vs ...float32) bool {
		for _, v := range vs {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return false
			}
		}
		return true
	}
	availables := []Size[AvailableSpace]{
		maxContentAvailable(),
		definiteAvailable(300, 200),
		{Width: MinContent(), Height: Definite(50)},
		definiteAvailable(0, 0),
	}

	for i := 0; i < 2000; i++ {
		tree.Reset()
		root := build(4)
		available := availables[i%len(availables)]
		scale := []float32{0, 1, 1.25, 2}[i%4]
		if err := tree.Compute(root, available, Options{RoundingScale: scale}); err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		for id := NodeID(0); int(id) < tree.Len(); id++ {
			l := tree.Layout(id)
			if !finite(l.Location.X, l.Location.Y, l.Size.Width, l.Size.Height, l.ContentSize.Width, l.ContentSize.Height,
				l.Margin.Left, l.Margin.Right, l.Margin.Top, l.Margin.Bottom) {
				t.Fatalf("iteration %d: node %d has a non-finite layout %+v", i, id, l)
			}
		}
	}
}

// randomTreeStyle is shared by fresh-tree and persistent-tree stress tests.
func randomTreeStyle(rng *rand.Rand) Style {
	dim := func(allowAuto, allowNegative bool) Dimension {
		switch rng.IntN(5) {
		case 0:
			if allowAuto {
				return Auto()
			}
			return Length(0)
		case 1:
			return Percent(rng.Float32() * 1.2)
		default:
			v := rng.Float32() * 120
			if allowNegative && rng.IntN(4) == 0 {
				v = -v / 4
			}
			return Length(v)
		}
	}
	s := DefaultStyle()
	switch rng.IntN(12) {
	case 0:
		s.Display = DisplayNone
	case 1, 2, 3:
		s.Display = DisplayGrid
	default:
		s.Display = DisplayFlex
	}
	if rng.IntN(6) == 0 {
		s.Position = PositionAbsolute
		s.Inset = Rect[Dimension]{Left: dim(true, true), Right: dim(true, true), Top: dim(true, true), Bottom: dim(true, true)}
	}
	s.Direction = Direction(rng.IntN(2))
	s.BoxSizing = BoxSizing(rng.IntN(2))
	s.Overflow = Point[Overflow]{X: Overflow(rng.IntN(4)), Y: Overflow(rng.IntN(4))}
	s.ScrollbarWidth = float32(rng.IntN(3)) * 7
	if rng.IntN(2) == 0 {
		s.Size = Size[Dimension]{Width: dim(true, false), Height: dim(true, false)}
	}
	if rng.IntN(3) == 0 {
		s.MinSize = Size[Dimension]{Width: dim(true, false), Height: dim(true, false)}
		s.MaxSize = Size[Dimension]{Width: dim(true, false), Height: dim(true, false)}
	}
	if rng.IntN(5) == 0 {
		s.AspectRatio = 0.25 + rng.Float32()*3
	}
	if rng.IntN(2) == 0 {
		s.Margin = Rect[Dimension]{Left: dim(true, true), Right: dim(true, true), Top: dim(true, true), Bottom: dim(true, true)}
		s.Padding = Rect[Dimension]{Left: dim(false, false), Right: dim(false, false), Top: dim(false, false), Bottom: dim(false, false)}
		s.Border = Rect[Dimension]{Left: dim(false, false), Right: dim(false, false), Top: dim(false, false), Bottom: dim(false, false)}
	}
	s.Gap = Size[Dimension]{Width: dim(false, false), Height: dim(false, false)}
	s.FlexDirection = FlexDirection(rng.IntN(4))
	s.FlexWrap = FlexWrap(rng.IntN(3))
	if s.Display == DisplayFlex && rng.IntN(4) == 0 {
		s.ToolbarOverflow = true
		s.ToolbarAlwaysShowOverflow = rng.IntN(2) == 0
	}
	s.ToolbarItemKind = ToolbarItemKind(rng.IntN(int(ToolbarItemOverflow) + 1))
	s.ToolbarPriority = int32(rng.IntN(7) - 3)
	s.AlignItems = AlignItems(rng.IntN(int(AlignItemsStretch) + 1))
	s.AlignSelf = AlignSelf(rng.IntN(int(AlignSelfStretch) + 1))
	s.AlignContent = AlignContent(rng.IntN(int(AlignContentSpaceAround) + 1))
	s.JustifyContent = AlignContent(rng.IntN(int(AlignContentSpaceAround) + 1))
	if rng.IntN(4) == 0 {
		s.AlignItems = s.AlignItems.Safe()
		s.JustifyContent = s.JustifyContent.Safe()
	}
	s.FlexGrow = float32(rng.IntN(3)) * rng.Float32()
	s.FlexShrink = float32(rng.IntN(3)) * rng.Float32()
	if rng.IntN(3) == 0 {
		s.FlexBasis = dim(true, false)
	}
	s.JustifyItems = AlignItems(rng.IntN(int(AlignItemsStretch) + 1))
	s.JustifySelf = AlignSelf(rng.IntN(int(AlignSelfStretch) + 1))
	if s.Display == DisplayGrid {
		s.GridAutoFlow = GridAutoFlow(rng.IntN(int(GridAutoFlowColumnDense) + 1))
		randTrack := func() TrackSizingFunction {
			switch rng.IntN(7) {
			case 0:
				return TrackAuto()
			case 1:
				return TrackMinContent()
			case 2:
				return TrackMaxContent()
			case 3:
				return TrackLength(float32(rng.IntN(80)))
			case 4:
				return TrackPercent(rng.Float32() * 0.6)
			case 5:
				return TrackFlex(0.5 + float32(rng.IntN(3)))
			default:
				return TrackMinMax(MinTrackLengthFunc(float32(rng.IntN(40))), MaxTrackFlexFunc(1))
			}
		}
		randTemplate := func() GridTemplateTrackList {
			switch rng.IntN(3) {
			case 0:
				return GridTemplateTrackList{}
			case 1:
				return NewGridTemplateTracks(
					GridTemplateRepeat(RepeatAutoFill(), TrackMinMax(MinTrackLengthFunc(20), MaxTrackFlexFunc(1))),
				)
			default:
				return NewGridTemplateTracks(GridTemplateSingle(randTrack()), GridTemplateSingle(randTrack()))
			}
		}
		s.GridTemplateColumns = randTemplate()
		s.GridTemplateRows = randTemplate()
		if rng.IntN(2) == 0 {
			s.GridAutoColumns = NewGridAutoTracks(randTrack())
			s.GridAutoRows = NewGridAutoTracks(randTrack())
		}
	}
	if rng.IntN(4) == 0 {
		randPlacement := func() GridPlacement {
			switch rng.IntN(4) {
			case 0:
				return GridPlacementLine(int16(1 + rng.IntN(4)))
			case 1:
				return GridPlacementLine(-int16(1 + rng.IntN(2)))
			case 2:
				return GridPlacementSpan(uint16(1 + rng.IntN(3)))
			default:
				return GridPlacementAuto()
			}
		}
		s.GridColumn = Line[GridPlacement]{Start: randPlacement(), End: randPlacement()}
		s.GridRow = Line[GridPlacement]{Start: randPlacement(), End: randPlacement()}
	}
	return s
}

type sizingWrapLeaf struct {
	fn     MeasureFunc
	sizing LeafSizing
}

func (l *sizingWrapLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	return l.fn(known, available)
}

func (*sizingWrapLeaf) Baselines(Size[float32]) LeafBaselines { return LeafBaselines{} }
func (l *sizingWrapLeaf) Sizing() LeafSizing                  { return l.sizing }

type constantTestLeaf struct {
	width, height float32
}

func (l *constantTestLeaf) Measure(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
	w, h := l.width, l.height
	if known.Width == known.Width {
		w = known.Width
	}
	if known.Height == known.Height {
		h = known.Height
	}
	return Size[float32]{Width: w, Height: h}
}

func (*constantTestLeaf) Baselines(Size[float32]) LeafBaselines { return LeafBaselines{} }
func (*constantTestLeaf) Sizing() LeafSizing                    { return LeafSizingConstant }

func randomTestLeaf(rng *rand.Rand, allowNil bool) Leaf {
	if allowNil && rng.IntN(4) == 0 {
		return nil
	}
	switch rng.IntN(4) {
	case 0:
		return &constantTestLeaf{width: 10 + float32(rng.IntN(60)), height: 8 + float32(rng.IntN(30))}
	case 1, 2:
		return &sizingWrapLeaf{fn: wrapMeasure(1+rng.IntN(12), nil), sizing: LeafSizingHeightForWidth}
	default:
		return wrapMeasure(1+rng.IntN(12), nil)
	}
}
