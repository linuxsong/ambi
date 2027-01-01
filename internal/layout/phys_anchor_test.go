package layout

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

// r0Tolerance is the tolerance before edges were anchored algebraically. It
// closed real gaps where the cases below have one.
func r0Tolerance(ops int, magnitude float64) float64 { return float64(ops+4) * 4e-15 * magnitude }

func spanX(tree *Tree, id NodeID) line[float64] {
	return line[float64]{start: tree.nodes[id].unrounded.location.X, end: tree.physEnd(id).X}
}

func spanY(tree *Tree, id NodeID) line[float64] {
	return line[float64]{start: tree.nodes[id].unrounded.location.Y, end: tree.physEnd(id).Y}
}

// storedFrame rebuilds the frame the solver positioned id's children in.
func storedFrame(tree *Tree, id NodeID) boxFrame {
	u := &tree.nodes[id].unrounded
	gutter := scrollbarInset(Point[float64]{X: u.scrollbarSize.Width, Y: u.scrollbarSize.Height}, tree.nodes[id].style.Direction)
	return newBoxFrame(u.size, u.border, gutter, u.padding)
}

// TestAnchorKeepsGapAtHugeCoordinates underfills 2^47 px by 13/32 px, the
// smallest multiple of its ulp that the old tolerance of 18 px clearly hid.
func TestAnchorKeepsGapAtHugeCoordinates(t *testing.T) {
	const width, gap = 0x1p47, 0.40625
	const small = 0x1p18 - gap
	maxSizes := []float32{0x1p42 - 0x1p18}
	for range 21 {
		maxSizes = append(maxSizes, 0x1p42)
	}
	for range 5 {
		maxSizes = append(maxSizes, 0x1p43)
	}
	maxSizes = append(maxSizes, small)
	var sum float64
	for _, size := range maxSizes {
		sum += float64(size)
	}
	if len(maxSizes) != 28 || sum != width-gap || r0Tolerance(28, width) < gap {
		t.Fatalf("%d items fill %v of %v; the old tolerance was %v", len(maxSizes), sum, width, r0Tolerance(28, width))
	}

	for _, tc := range []struct {
		name      string
		direction Direction
		justify   JustifyContent
		// The gap is at the right end, next to the small item, or at the left.
		gapAtRight bool
	}{
		{"LTR", DirectionLTR, JustifyContentNormal, true},
		{"RTL end", DirectionRTL, JustifyContentEnd, true},
		{"RTL", DirectionRTL, JustifyContentNormal, false},
		{"LTR end", DirectionLTR, JustifyContentEnd, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			items := make([]NodeID, len(maxSizes))
			for i := range items {
				s := DefaultStyle()
				s.FlexGrow, s.FlexBasis = 1, Length(0)
				size := maxSizes[i]
				if tc.justify == JustifyContentEnd {
					size = maxSizes[len(maxSizes)-1-i]
				}
				s.MaxSize.Width = Length(size)
				items[i] = tree.NewLeaf(s, nil)
			}
			s := DefaultStyle()
			s.Direction, s.JustifyContent = tc.direction, tc.justify
			s.Size = lengthSize(width, 10)
			root := tree.NewNode(s, items...)
			mustCompute(t, tree, root, definiteAvailable(width, 10), Options{
				RoundingScale:  1,
				RoundingOrigin: Point[float32]{X: 0.5},
			})
			near, far := items[0], items[len(items)-1]
			smallItem := far
			if tc.justify == JustifyContentEnd {
				near, far, smallItem = far, near, near
			}
			right, left := far, near
			if !tc.gapAtRight {
				right, left = near, far
			}
			want := line[float64]{start: 0, end: width - gap}
			if !tc.gapAtRight {
				want = line[float64]{start: gap, end: width}
			}
			if got := (line[float64]{start: spanX(tree, left).start, end: spanX(tree, right).end}); got != want {
				t.Fatalf("items span %v, want %v", got, want)
			}
			// At this origin, the box is a pixel wider if it reaches the edge.
			if got := tree.Layout(smallItem).Size.Width; tc.gapAtRight && got != 262143 {
				t.Errorf("item next to the gap is %v px wide, want 262143", got)
			}
		})
	}
}

// TestAnchorFillsHugeCoordinates fills 2^47 px with 28 equal parts, whose
// rounding errors add up to more than the tolerance may absorb.
func TestAnchorFillsHugeCoordinates(t *testing.T) {
	const width, parts = 0x1p47, 28
	part, naive := float64(width)/parts, 0.0
	for range parts {
		naive += part
	}
	if drift := math.Abs(naive - width); drift <= edgeTolerance(parts, width) {
		t.Fatalf("%d parts drift by %v, which the tolerance absorbs", parts, drift)
	}
	for _, mode := range []string{"grow", "shrink", "fr", "stretch"} {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("%s/direction=%v", mode, direction), func(t *testing.T) {
				tree := NewTree()
				var items []NodeID
				for range parts {
					s := DefaultStyle()
					switch mode {
					case "grow":
						s.FlexGrow, s.FlexBasis = 1, Length(0)
					case "shrink":
						s.FlexBasis = Length(0x1p44)
					}
					items = append(items, tree.NewLeaf(s, nil))
				}
				s := DefaultStyle()
				s.Direction = direction
				s.Size = lengthSize(width, 10)
				switch mode {
				case "fr":
					s.Display = DisplayGrid
					s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(parts), TrackFlex(1)))
				case "stretch":
					s.Display = DisplayGrid
					s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(parts), TrackAuto()))
				}
				root := tree.NewNode(s, items...)
				mustCompute(t, tree, root, definiteAvailable(width, 10), Options{RoundingScale: 1})
				left, right := items[0], items[parts-1]
				if direction.isRTL() {
					left, right = right, left
				}
				if start, end := spanX(tree, left).start, spanX(tree, right).end; start != 0 || end != width {
					t.Errorf("items span %v..%v, want 0..%v", start, end, float64(width))
				}
			})
		}
	}
}

// TestAnchorFillsHugeCrossAxis aligns items across lines so large that an edge
// summed from sizes misses its line by more than the tolerance.
func TestAnchorFillsHugeCrossAxis(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 7))
	// Mixed magnitudes, so that the scaled lengths do not add up exactly.
	huge := func() Dimension { return Length(float32(math.Exp2(28 + 14*rng.Float64()))) }
	driftingStretched, driftingEnd, driftingLines := 0, 0, 0
	for i := range 400 {
		direction, dir := Direction(i&1), []FlexDirection{FlexDirectionRow, FlexDirectionColumn}[i>>1&1]
		// Four lines, each with a stretched item and two at its end side.
		const lineCount = 4
		hasAutoSize := i>>2&1 != 0
		tree := NewTree()
		var items []NodeID
		for range lineCount {
			stretched, atEnd, autoStart := DefaultStyle(), DefaultStyle(), DefaultStyle()
			for _, s := range []*Style{&stretched, &atEnd, &autoStart} {
				s.FlexShrink, s.FlexBasis = 0, Percent(30)
				s.Margin = Rect[Dimension]{Left: Length(0), Right: Length(0), Top: Length(0), Bottom: Length(0)}
				start, end := &s.Margin.Top, &s.Margin.Bottom
				if dir.isColumn() {
					start, end = &s.Margin.Left, &s.Margin.Right
				}
				*start, *end = huge(), huge()
				if s == &autoStart {
					*start = Auto()
				}
			}
			atEnd.AlignSelf = AlignSelfEnd
			if dir.isColumn() && direction.isRTL() {
				atEnd.AlignSelf = AlignSelfStart
			}
			atEnd.Size.setCross(dir, huge())
			autoStart.Size.setCross(dir, huge())
			items = append(items, tree.NewLeaf(stretched, nil), tree.NewLeaf(atEnd, nil), tree.NewLeaf(autoStart, nil))
		}
		s := DefaultStyle()
		s.Direction, s.FlexDirection, s.FlexWrap = direction, dir, FlexWrapWrap
		s.Padding = edges(huge())
		s.Size = lengthSize(0x1p47, 0x1p47)
		if hasAutoSize {
			s.AlignContent, s.AlignSelf = AlignContentEnd, AlignSelfStart
			s.Size.setCross(dir, Auto())
		}
		box := tree.NewNode(s, items...)
		rootStyle := DefaultStyle()
		rootStyle.FlexDirection = dir
		root := tree.NewNode(rootStyle, box)
		mustCompute(t, tree, root, definiteAvailable(0x1p48, 0x1p48), Options{RoundingScale: 1.3})

		span, frame := spanY, storedFrame(tree, box)
		content := frame.y.content()
		if dir.isColumn() {
			span, content = spanX, frame.x.content()
		}
		margins := func(id NodeID) line[float64] {
			if dir.isColumn() {
				return horizontalEdges(tree.nodes[id].unrounded.margin)
			}
			return verticalEdges(tree.nodes[id].unrounded.margin)
		}
		misses := func(a, b float64) bool { return math.Abs(a-b) > maxEdgeTolerance }
		var sum float64
		for l := range lineCount {
			stretched, atEnd, autoStart := items[3*l], items[3*l+1], items[3*l+2]
			box, margin := span(tree, stretched), margins(stretched)
			size := tree.nodes[stretched].unrounded.size.cross(dir)
			sum += size + (margin.start + margin.end)
			for _, id := range []NodeID{atEnd, autoStart} {
				box := span(tree, id)
				size := tree.nodes[id].unrounded.size.cross(dir)
				// In a line of automatic size, the largest item has both edges
				// on lines. Stretched lines are larger than all of them.
				if !hasAutoSize && box.start != box.end-size {
					t.Fatalf("case %d, line %d: box %v is not its size %v from its end", i, l, box, size)
				}
				if misses(box.start+size, box.end) {
					driftingEnd++
				}
			}
			if misses(box.start+size, box.end) {
				driftingStretched++
			}
		}
		first, last := 0, lineCount-1
		if dir.isColumn() && direction.isRTL() {
			first, last = last, first
		}
		if misses(content.start+sum, content.end) {
			driftingLines++
		}
		if got, want := span(tree, items[3*first]).start, content.start+margins(items[3*first]).start; got != want {
			t.Fatalf("case %d: first item starts at %v, want %v", i, got, want)
		}
		for _, id := range items[3*last : 3*last+3] {
			if got, want := span(tree, id).end, content.end-margins(id).end; got != want {
				t.Fatalf("case %d: item of the last line ends at %v, want %v", i, got, want)
			}
		}
	}
	if driftingStretched == 0 || driftingEnd == 0 || driftingLines == 0 {
		t.Fatalf("drifting: %d stretched items, %d end-aligned, %d sums of lines", driftingStretched, driftingEnd, driftingLines)
	}
}

// TestAlignTracksAtHugeCoordinates is the same for tracks, whose sum is known
// to fill a container only from the way one was derived from the other.
func TestAlignTracksAtHugeCoordinates(t *testing.T) {
	rng := rand.New(rand.NewPCG(47, 2))
	driftingFill, driftingSize := 0, 0
	for i := range 400 {
		isReversed := i&1 != 0
		border := line[float64]{start: rng.Float64() * 0x1p43, end: rng.Float64() * 0x1p43}
		inset := border.start + border.end
		// The last two tracks take no space.
		sizes := make([]float64, 30)
		for j := range 28 {
			sizes[j] = rng.Float64() * 0x1p43
		}
		sizes[28] = -1
		if isReversed {
			for j := range 15 {
				sizes[j], sizes[29-j] = sizes[29-j], sizes[j]
			}
		}
		var sum float64
		for _, size := range sizes {
			sum += max(size, 0)
		}
		outer := sum + inset
		fill := none
		if i&2 != 0 {
			// A container of its own size, filled by stretched tracks.
			outer += rng.Float64() / 8
			fill = some(outer - inset)
		}
		frame := newAxisFrame(outer, border, line[float64]{}, line[float64]{})
		content := frame.content()
		tracks := testTracks(sizes...)
		alignTracks(outer-inset, inset, fill, &frame, tracks, AlignContentCenter, isReversed)
		offset := func(i int) float64 { return physicalTrack(tracks, i, isReversed).offset }
		if got := offset(1); got != content.start {
			t.Fatalf("case %d: tracks start at %v, want %v", i, got, content.start)
		}
		position := content.start
		for j := range tracks {
			position += physicalTrack(tracks, j, isReversed).baseSize
		}
		if math.Abs(position-content.end) > maxEdgeTolerance {
			if fill.isSome() {
				driftingFill++
			} else {
				driftingSize++
			}
		}
		for j := 2 * 28; j < len(tracks); j++ {
			if got := offset(j); got != content.end {
				t.Fatalf("case %d: line %d at %v, want %v", i, j, got, content.end)
			}
		}
	}
	if driftingFill == 0 || driftingSize == 0 {
		t.Fatalf("%d filled containers drift, and %d sized from their tracks", driftingFill, driftingSize)
	}
}

// TestAnchorKeepsProportionalGap scales the gap with the number of items,
// which the old tolerance did too.
func TestAnchorKeepsProportionalGap(t *testing.T) {
	const width, parts, gap = 0x1p40, 96, 0.40625
	size := math.Floor(width/(parts-1)/1024) * 1024
	last := width - (parts-1)*size - gap
	if float64(float32(size)) != size || float64(float32(last)) != last || last <= 0 {
		t.Fatalf("sizes %v and %v are not float32", size, last)
	}
	if old := r0Tolerance(parts, width); old < gap {
		t.Fatalf("the old tolerance %v kept the gap", old)
	}
	tree := NewTree()
	var items []NodeID
	for i := range parts {
		s := DefaultStyle()
		s.FlexShrink = 0
		s.Size.Width = Length(float32(size))
		if i == parts-1 {
			s.Size.Width = Length(float32(last))
		}
		items = append(items, tree.NewLeaf(s, nil))
	}
	s := DefaultStyle()
	s.Size = lengthSize(width, 10)
	root := tree.NewNode(s, items...)
	mustCompute(t, tree, root, definiteAvailable(width, 10), Options{RoundingScale: 1})
	if got := spanX(tree, items[parts-1]).end; got != width-gap {
		t.Errorf("items end at %v, want %v before %v", got, gap, float64(width))
	}

	const many, large = 100000, 0x1p30
	if old, got := r0Tolerance(many, large), edgeTolerance(many, large); old < 0.4 || got != 1e-5 {
		t.Errorf("tolerance of %d items over %v px: %v, was %v", many, float64(large), got, old)
	}
}

// TestToleranceAbsorbsCoincidences covers edges that meet by arithmetic alone.
func TestToleranceAbsorbsCoincidences(t *testing.T) {
	tenth, width := float64(float32(10))/100, float64(101)
	t.Run("ten of 10%", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.FlexShrink, s.Size.Width = 0, Percent(10)
		var items []NodeID
		for range 10 {
			items = append(items, tree.NewLeaf(s, nil))
		}
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(101, 10)
		root := tree.NewNode(rootStyle, items...)
		mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
		var sum float64
		for _, id := range items {
			sum += tree.nodes[id].unrounded.size.Width
		}
		if sum == width {
			t.Fatal("the sizes add up exactly; the test proves nothing")
		}
		if got := spanX(tree, items[9]).end; got != width {
			t.Errorf("items end at %v, want %v", got, width)
		}
	})
	t.Run("10%+80% to right 10%", func(t *testing.T) {
		tree := NewTree()
		oof := func(left, width, right Dimension) NodeID {
			s := DefaultStyle()
			s.Position = PositionAbsolute
			s.Inset.Left, s.Size.Width, s.Inset.Right = left, width, right
			return tree.NewLeaf(s, nil)
		}
		sized, atRight := oof(Percent(10), Percent(80), Percent(10)), oof(Auto(), Percent(5), Percent(10))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(101, 10)
		root := tree.NewNode(rootStyle, sized, atRight)
		mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
		u := &tree.nodes[sized].unrounded
		want := width - tenth*width
		if u.location.X+u.size.Width == want {
			t.Fatal("left+width is right exactly; the test proves nothing")
		}
		if got := spanX(tree, sized).end; got != want || got != spanX(tree, atRight).end {
			t.Errorf("box ends at %v, its sibling at %v, want %v", got, spanX(tree, atRight).end, want)
		}
	})
}

// TestAnchorKeepsPartialFill covers flexible sizes that do not take all of the
// free space.
func TestAnchorKeepsPartialFill(t *testing.T) {
	const width = 1000
	fr := func(factors ...float32) Style {
		s := DefaultStyle()
		s.Display = DisplayGrid
		var tracks []GridTemplateComponent
		for _, factor := range factors {
			tracks = append(tracks, GridTemplateSingle(TrackFlex(factor)))
		}
		s.GridTemplateColumns = NewGridTemplateTracks(tracks...)
		return s
	}
	flex := func(minWidth, maxWidth Dimension, factors ...float32) (Style, []Style) {
		var items []Style
		for _, factor := range factors {
			s := DefaultStyle()
			s.FlexGrow, s.FlexBasis = factor, Length(0)
			s.MinSize.Width, s.MaxSize.Width = minWidth, maxWidth
			items = append(items, s)
		}
		return DefaultStyle(), items
	}
	blocked := DefaultStyle()
	blocked.Display = DisplayGrid
	blocked.GridTemplateColumns = NewGridTemplateTracks(GridTemplateRepeat(RepeatCount(2), TrackMinMax(MinTrackLengthFunc(300), MaxTrackFlexFunc(0.1))))
	sum := func(factors ...float32) float64 {
		var s float64
		for _, factor := range factors {
			s += float64(factor)
		}
		return s
	}

	partial, partialItems := flex(Auto(), Auto(), 0.25, 0.4)
	almost, almostItems := flex(Auto(), Auto(), 0.9, 0.1)
	capped, cappedItems := flex(Auto(), Length(300), 1, 2, 3)
	floored, flooredItems := flex(Length(300), Auto(), 0.1, 0.1)
	two := []Style{DefaultStyle(), DefaultStyle()}
	for _, tc := range []struct {
		name      string
		container Style
		items     []Style
		gap       float64
	}{
		{"flex factors below 1", partial, partialItems, width * (1 - sum(0.25, 0.4))},
		// Not a rounding error: 0.9+0.1 is less than 1 in float32.
		{"flex factors just below 1", almost, almostItems, width * (1 - sum(0.9, 0.1))},
		{"flex items at their maximum", capped, cappedItems, 100},
		{"flex items at their minimum", floored, flooredItems, 400},
		{"fr below 1", fr(0.25, 0.4), two, width * (1 - sum(0.25, 0.4))},
		{"fr just below 1", fr(0.9, 0.1), two, width * (1 - sum(0.9, 0.1))},
		{"fr below its base size", blocked, two, 400},
	} {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			t.Run(fmt.Sprintf("%s/direction=%v", tc.name, direction), func(t *testing.T) {
				tree := NewTree()
				var items []NodeID
				for _, s := range tc.items {
					items = append(items, tree.NewLeaf(s, nil))
				}
				s := tc.container
				s.Direction, s.Size = direction, lengthSize(width, 10)
				root := tree.NewNode(s, items...)
				mustCompute(t, tree, root, definiteAvailable(width, 10), Options{RoundingScale: 1})
				first, last := spanX(tree, items[0]), spanX(tree, items[len(items)-1])
				near, gap := first.start, width-last.end
				if direction.isRTL() {
					near, gap = width-first.end, last.start
				}
				if near != 0 || math.Abs(gap-tc.gap) > 1e-10 || tc.gap < 1e-6 {
					t.Errorf("items start %v from the edge and leave %v, want 0 and %v", near, gap, tc.gap)
				}
			})
		}
	}
}

// contentSides returns which sides of its container content aligned per mode
// lies on: the one the flow starts from, and the far one. isReversed is set
// for a reverse flow.
func contentSides(mode AlignContent, isReversed bool, freeSpace int) (near, far bool) {
	if freeSpace == 0 {
		return true, true
	}
	switch mode {
	case AlignContentStart, AlignContentStretch:
		return true, false
	case AlignContentEnd:
		return false, true
	case AlignContentNormal, AlignContentFlexStart:
		return !isReversed, isReversed
	case AlignContentFlexEnd:
		return isReversed, !isReversed
	case AlignContentSpaceBetween:
		return true, freeSpace > 0
	case AlignContentSpaceAround, AlignContentSpaceEvenly:
		return freeSpace < 0, false
	}
	return false, false // Center
}

// checkSides compares the gaps between content and its container's edges with
// the sides it should lie on. Other sides must be a real distance away.
func checkSides(t *testing.T, content, container line[float64], flowsFromEnd, near, far bool) {
	t.Helper()
	atStart, atEnd := near, far
	if flowsFromEnd {
		atStart, atEnd = far, near
	}
	for _, side := range []struct {
		name      string
		got, want float64
		onEdge    bool
	}{
		{"start", content.start, container.start, atStart},
		{"end", content.end, container.end, atEnd},
	} {
		if side.onEdge && side.got != side.want {
			t.Errorf("%s edge %v, want exactly %v", side.name, side.got, side.want)
		}
		if !side.onEdge && math.Abs(side.got-side.want) < 0.5 {
			t.Errorf("%s edge %v lies on %v, want a gap", side.name, side.got, side.want)
		}
	}
}

// TestAnchorFlexMainAxis checks every justify-content value in every flow,
// with negative and percentage margins and a relative offset.
func TestAnchorFlexMainAxis(t *testing.T) {
	modes := []JustifyContent{
		JustifyContentNormal, JustifyContentStart, JustifyContentEnd, JustifyContentFlexStart, JustifyContentFlexEnd,
		JustifyContentCenter, JustifyContentStretch, JustifyContentSpaceBetween, JustifyContentSpaceEvenly, JustifyContentSpaceAround,
	}
	drifting := 0
	for _, mode := range modes {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionColumn, FlexDirectionRowReverse, FlexDirectionColumnReverse} {
				for _, freeSpace := range []int{1, 0, -1} {
					t.Run(fmt.Sprintf("justify=%v/direction=%v/dir=%v/free=%d", mode, direction, dir, freeSpace), func(t *testing.T) {
						tree := NewTree()
						item := DefaultStyle()
						item.FlexShrink = 0
						item.Size = lengthSize(7.3, 7.3)
						item.Margin = Rect[Dimension]{Left: Length(-2.3), Right: Percent(1.7), Top: Percent(1.1), Bottom: Length(-1.9)}
						item.Inset.Left, item.Inset.Top = Length(0.7), Length(0.9)
						switch freeSpace {
						case 0:
							item.FlexGrow = 1
						case -1:
							item.Size = lengthSize(60.3, 60.3)
						}
						var items []NodeID
						for range 7 {
							items = append(items, tree.NewLeaf(item, nil))
						}
						s := DefaultStyle()
						s.Direction, s.FlexDirection, s.JustifyContent = direction, dir, mode
						s.Size = lengthSize(101.3, 101.7)
						s.Border, s.Padding = edges(Length(1)), edges(Percent(3.3))
						root := tree.NewNode(s, items...)
						mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.3})

						span, offset := spanX, float64(item.Inset.Left.Value)*float64(float32(1.3))
						frame, u := storedFrame(tree, root), &tree.nodes[items[0]].unrounded
						axis, margin := &frame.x, horizontalEdges(u.margin)
						if dir.isColumn() {
							span, offset = spanY, float64(item.Inset.Top.Value)*float64(float32(1.3))
							axis, margin = &frame.y, verticalEdges(u.margin)
						}
						content := axis.content()
						var sum float64
						group := line[float64]{start: math.Inf(1), end: math.Inf(-1)}
						for i, id := range items {
							box, size := span(tree, id), tree.nodes[id].unrounded.size.main(dir)
							if math.Abs(box.end-box.start-size) > 1e-9 {
								t.Errorf("item %d spans %v, size %v", i, box, size)
							}
							sum += margin.start + size + margin.end
							group.start, group.end = min(group.start, box.start), max(group.end, box.end)
						}
						if freeSpace == 0 && content.start+sum != content.end {
							drifting++
						}
						near, far := contentSides(mode, dir.isReverse(), freeSpace)
						lines := line[float64]{start: content.start + margin.start + offset, end: content.end - margin.end + offset}
						checkSides(t, group, lines, dir.isRow() && direction.isRTL(), near, far)
					})
				}
			}
		}
	}
	if drifting == 0 {
		t.Error("no sum of sizes drifts; the filled cases prove nothing")
	}
}

// TestAnchorFlexAutoMargins lets auto margins absorb the free space, and
// checks that they get nothing if the items already fill it.
func TestAnchorFlexAutoMargins(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, grow := range []float32{0, 1} {
			tree := NewTree()
			s := DefaultStyle()
			s.FlexGrow = grow
			s.Size.Width, s.Margin.Left = Percent(13.3), Auto()
			var items []NodeID
			for range 3 {
				items = append(items, tree.NewLeaf(s, nil))
			}
			rootStyle := DefaultStyle()
			rootStyle.Direction = direction
			rootStyle.Size, rootStyle.Padding = lengthSize(101.3, 20), edges(Percent(3.3))
			root := tree.NewNode(rootStyle, items...)
			mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.3})
			frame := storedFrame(tree, root)
			left, right := items[0], items[2]
			if direction.isRTL() {
				left, right = right, left
			}
			margin := tree.nodes[left].unrounded.margin.Left
			if (margin == 0) != (grow == 1) {
				t.Errorf("direction %v, grow %v: auto margin %v", direction, grow, margin)
			}
			want := line[float64]{start: frame.x.content().start + margin, end: frame.x.content().end}
			if got := (line[float64]{start: spanX(tree, left).start, end: spanX(tree, right).end}); got != want {
				t.Errorf("direction %v, grow %v: items span %v, want %v", direction, grow, got, want)
			}
		}
	}
}

// TestAnchorFlexLines checks every align-content value over multiple lines,
// measured by an item stretched over each.
func TestAnchorFlexLines(t *testing.T) {
	modes := []AlignContent{
		AlignContentNormal, AlignContentStart, AlignContentEnd, AlignContentFlexStart, AlignContentFlexEnd,
		AlignContentCenter, AlignContentStretch, AlignContentSpaceBetween, AlignContentSpaceEvenly, AlignContentSpaceAround,
	}
	for _, mode := range modes {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionColumn} {
				for _, wrap := range []FlexWrap{FlexWrapWrap, FlexWrapReverse} {
					for _, freeSpace := range []int{1, -1} {
						t.Run(fmt.Sprintf("content=%v/direction=%v/dir=%v/wrap=%v/free=%d", mode, direction, dir, wrap, freeSpace), func(t *testing.T) {
							tree := NewTree()
							var rulers []NodeID
							var children []NodeID
							for range 3 {
								// The strut sets the size of the line its ruler shows.
								strut, ruler := DefaultStyle(), DefaultStyle()
								strut.FlexShrink, ruler.FlexShrink = 0, 0
								strut.Size, ruler.FlexBasis = lengthSize(60, 60), Percent(30)
								if freeSpace > 0 {
									strut.Size.setCross(dir, Length(20.3))
								}
								children = append(children, tree.NewLeaf(strut, nil), tree.NewLeaf(ruler, nil))
								rulers = append(rulers, children[len(children)-1])
							}
							s := DefaultStyle()
							s.Direction, s.FlexDirection, s.FlexWrap, s.AlignContent = direction, dir, wrap, mode
							s.Size = lengthSize(101.3, 101.7)
							s.Padding = edges(Percent(3.3))
							root := tree.NewNode(s, children...)
							mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.3})

							span, frame := spanY, storedFrame(tree, root)
							axis := &frame.y
							if dir.isColumn() {
								span, axis = spanX, &frame.x
							}
							first, last := span(tree, rulers[0]), span(tree, rulers[2])
							group := line[float64]{start: min(first.start, last.start), end: max(first.end, last.end)}
							free := freeSpace
							if free > 0 && (mode == AlignContentNormal || mode == AlignContentStretch) {
								free = 0 // The lines are stretched.
							}
							near, far := contentSides(mode, wrap.isReverse(), free)
							if mode == AlignContentNormal {
								// Normal is stretch here, not flex-start.
								near, far = contentSides(AlignContentStretch, wrap.isReverse(), free)
							}
							checkSides(t, group, axis.content(), dir.isColumn() && direction.isRTL(), near, far)
						})
					}
				}
			}
		}
	}
}

// TestAnchorFlexStretchedLines fills containers with stretched lines, and with
// items stretched over them minus a margin.
func TestAnchorFlexStretchedLines(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 6))
	drifting := 0
	for range 400 {
		tree := NewTree()
		dir := []FlexDirection{FlexDirectionRow, FlexDirectionColumn}[rng.IntN(2)]
		item := DefaultStyle()
		item.FlexGrow, item.FlexShrink, item.FlexBasis = 1, 0, Percent(60) // One item per line.
		item.Margin = Rect[Dimension]{
			Left: Percent(rng.Float32() / 2), Right: Percent(rng.Float32() / 2),
			Top: Percent(rng.Float32() / 2), Bottom: Percent(rng.Float32() / 2),
		}
		var items []NodeID
		for range 7 {
			items = append(items, tree.NewLeaf(item, nil))
		}
		s := DefaultStyle()
		s.Direction, s.FlexDirection, s.FlexWrap = Direction(rng.IntN(2)), dir, FlexWrapWrap
		s.Size = randomPercentSize(rng)
		root := tree.NewNode(s, items...)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(317.3, 211.7)
		outer := tree.NewNode(rootStyle, root)
		mustCompute(t, tree, outer, definiteAvailable(400, 400), Options{RoundingScale: 1.3})

		first, last := items[0], items[6]
		span, frame, u := spanY, storedFrame(tree, root), &tree.nodes[first].unrounded
		content, margin, size := frame.y.content(), verticalEdges(u.margin), u.size.Height
		if dir.isColumn() {
			span, content, margin, size = spanX, frame.x.content(), horizontalEdges(u.margin), u.size.Width
		}
		lineSize := content.end / 7
		if outer := size + (margin.start + margin.end); outer != lineSize {
			drifting++
		}
		if dir.isColumn() && s.Direction.isRTL() {
			first, last = last, first
		}
		want := line[float64]{start: content.start + margin.start, end: content.end - margin.end}
		if got := (line[float64]{start: span(tree, first).start, end: span(tree, last).end}); got != want {
			t.Fatalf("direction %v, dir %v: items span %v, want %v", s.Direction, dir, got, want)
		}
	}
	if drifting == 0 {
		t.Fatal("no stretched item drifts from its line; the test proves nothing")
	}
}

// itemSides returns which physical cross edges of its line an item with free
// space around it lies on. R and W are the reversals by an RTL column and by
// wrap-reverse.
func itemSides(align AlignItems, autoStart, autoEnd, isRow, r, w, isWrap bool) (start, end bool) {
	if autoStart || autoEnd {
		return autoEnd && !autoStart, autoStart && !autoEnd
	}
	atEnd := false
	switch align {
	case AlignItemsStart:
		atEnd = r
	case AlignItemsEnd:
		atEnd = !r
	case AlignItemsFlexStart:
		atEnd = w != r
	case AlignItemsFlexEnd:
		atEnd = w == r
	case AlignItemsBaseline:
		atEnd = w != (r && !isWrap)
		if isRow {
			atEnd = w
		}
	case AlignItemsStretch:
		return true, true
	case AlignItemsCenter:
		return false, false
	}
	return !atEnd, atEnd
}

// TestAnchorFlexCrossAxis checks every align-self value and auto margin
// combination in a line with a real start and end, as shown by a ruler.
func TestAnchorFlexCrossAxis(t *testing.T) {
	aligns := []AlignSelf{
		AlignSelfStart, AlignSelfEnd, AlignSelfFlexStart, AlignSelfFlexEnd, AlignSelfCenter, AlignSelfBaseline, AlignSelfStretch,
	}
	for _, align := range aligns {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionColumn} {
				for _, wrap := range []FlexWrap{FlexNoWrap, FlexWrapWrap, FlexWrapReverse} {
					for auto := range 4 {
						t.Run(fmt.Sprintf("align=%v/direction=%v/dir=%v/wrap=%v/auto=%d", align, direction, dir, wrap, auto), func(t *testing.T) {
							autoStart, autoEnd := auto&1 != 0, auto&2 != 0
							tree := NewTree()
							s, ruler := DefaultStyle(), DefaultStyle()
							s.FlexShrink, ruler.FlexShrink = 0, 0
							s.FlexBasis, ruler.FlexBasis = Percent(40), Percent(40)
							s.AlignSelf = align
							if align != AlignSelfStretch {
								s.Size.setCross(dir, Percent(13.3))
							} else if auto != 0 {
								s.MinSize.setCross(dir, Percent(13.3))
							}
							s.Margin = edges(Percent(1.7))
							setAuto := func(d *Dimension, isAuto bool) {
								if isAuto {
									*d = Auto()
								}
							}
							if dir.isRow() {
								setAuto(&s.Margin.Top, autoStart)
								setAuto(&s.Margin.Bottom, autoEnd)
							} else {
								setAuto(&s.Margin.Left, autoStart)
								setAuto(&s.Margin.Right, autoEnd)
							}
							// Two lines, each with the item and its ruler.
							children := []NodeID{tree.NewLeaf(s, nil), tree.NewLeaf(ruler, nil), tree.NewLeaf(s, nil), tree.NewLeaf(ruler, nil)}
							if wrap == FlexNoWrap {
								children = children[:2]
							}
							rootStyle := DefaultStyle()
							rootStyle.Direction, rootStyle.FlexDirection, rootStyle.FlexWrap = direction, dir, wrap
							rootStyle.Size, rootStyle.Padding = lengthSize(101.3, 101.7), edges(Percent(3.3))
							root := tree.NewNode(rootStyle, children...)
							mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1.3})

							for i := 0; i < len(children); i += 2 {
								item, shown := spanY(tree, children[i]), spanY(tree, children[i+1])
								margin := verticalEdges(tree.nodes[children[i]].unrounded.margin)
								if dir.isColumn() {
									item, shown = spanX(tree, children[i]), spanX(tree, children[i+1])
									margin = horizontalEdges(tree.nodes[children[i]].unrounded.margin)
								}
								// An auto margin is no fixed distance from its edge.
								if autoStart {
									margin.start = 0
								}
								if autoEnd {
									margin.end = 0
								}
								start, end := itemSides(align.resolve(AlignItemsNormal), autoStart, autoEnd, dir.isRow(),
									dir.isColumn() && direction.isRTL(), wrap.isReverse(), wrap != FlexNoWrap)
								checkSides(t, item, line[float64]{start: shown.start + margin.start, end: shown.end - margin.end}, false, start, end)
							}
						})
					}
				}
			}
		}
	}
}

// TestAnchorFlexBaselineOverflow has an item as large as its line that is
// shifted by baseline alignment. It has no free space, yet is not on its edges.
func TestAnchorFlexBaselineOverflow(t *testing.T) {
	for _, wrap := range []FlexWrap{FlexNoWrap, FlexWrapReverse} {
		tree := NewTree()
		leaf := func(height, baseline float32) NodeID {
			s := DefaultStyle()
			s.Size = lengthSize(20, height)
			return tree.NewLeaf(s, &testBaselineLeaf{
				measure:   fixedMeasure(20, height),
				baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: baseline, HasFirst: true} },
			})
		}
		shifted, low := leaf(40, 10), leaf(30, 25)
		s := DefaultStyle()
		s.AlignItems, s.FlexWrap = AlignItemsBaseline, wrap
		s.Size = lengthSize(100, 40)
		root := tree.NewNode(s, shifted, low)
		mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
		got := spanY(tree, shifted)
		if got.start == 0 && wrap == FlexNoWrap {
			t.Fatalf("wrap %v: the item was not shifted", wrap)
		}
		if got.end-got.start != 40 {
			t.Errorf("wrap %v: item of height 40 spans %v", wrap, got)
		}
	}
}

// TestAnchorFlexWideScrollbar covers scrollbars that leave a negative content
// size, in both forms the solver knows: clamped to zero for an automatic size,
// and as it is for a known one.
func TestAnchorFlexWideScrollbar(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, dir := range []FlexDirection{FlexDirectionRow, FlexDirectionColumn} {
			for _, justify := range []JustifyContent{JustifyContentStart, JustifyContentEnd, JustifyContentSpaceBetween} {
				for _, isKnown := range []bool{false, true} {
					t.Run(fmt.Sprintf("direction=%v/dir=%v/justify=%v/known=%v", direction, dir, justify, isKnown), func(t *testing.T) {
						tree := NewTree()
						item := DefaultStyle()
						item.FlexShrink = 0
						item.Size = lengthSize(7.3, 7.3)
						items := []NodeID{tree.NewLeaf(item, nil), tree.NewLeaf(item, nil)}
						s := DefaultStyle()
						s.Direction, s.FlexDirection, s.JustifyContent = direction, dir, justify
						s.FlexShrink, s.AlignSelf = 0, AlignSelfStart
						s.Overflow, s.ScrollbarWidth = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}, 30
						s.MaxSize = lengthSize(10, 10)
						if isKnown {
							s.Size = lengthSize(10, 10)
						}
						box := tree.NewNode(s, items...)
						root := tree.NewNode(DefaultStyle(), box)
						mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
						for _, id := range items {
							u := &tree.nodes[id].unrounded
							x, y := spanX(tree, id), spanY(tree, id)
							if math.Abs(x.end-x.start-u.size.Width) > 1e-9 || math.Abs(y.end-y.start-u.size.Height) > 1e-9 {
								t.Errorf("item of size %+v spans %v, %v", u.size, x, y)
							}
						}
					})
				}
			}
		}
	}
}

// testTracks returns a track vector with a gutter around every track. A
// negative size stands for a collapsed track.
func testTracks(sizes ...float64) []gridTrack {
	tracks := []gridTrack{newGridGutter(Length(0))}
	for _, size := range sizes {
		track := newGridTrack(MinTrackAutoFunc(), MaxTrackAutoFunc())
		if size < 0 {
			track.collapse()
		} else {
			track.baseSize = size
		}
		tracks = append(tracks, track, newGridGutter(Length(0)))
	}
	return tracks
}

func TestAlignTracksAnchorsLines(t *testing.T) {
	border, padding := line[float64]{start: 1, end: 1}, line[float64]{start: 2.7, end: 3.1}
	frame := newAxisFrame(101.3, border, line[float64]{}, padding)
	content := frame.content()
	inset := (border.start + padding.start) + (border.end + padding.end)
	contentSize := frame[frameBorderEnd] - inset
	third := contentSize / 3
	modes := []AlignContent{
		AlignContentStart, AlignContentEnd, AlignContentFlexStart, AlignContentFlexEnd, AlignContentCenter,
		AlignContentStretch, AlignContentSpaceBetween, AlignContentSpaceEvenly, AlignContentSpaceAround,
	}
	for _, tc := range []struct {
		name      string
		sizes     []float64
		freeSpace int
		fill      optF64
		// leading and trailing count the tracks that take no space at either end.
		leading, trailing int
	}{
		{"filled", []float64{third, third, third}, 0, some(contentSize), 0, 0},
		{"filled, collapsed end", []float64{third, third, third, -1, -1}, 0, some(contentSize), 0, 2},
		{"filled, collapsed start", []float64{-1, third, third, third}, 0, some(contentSize), 1, 0},
		{"filled, empty end", []float64{third, third, third, 0}, 0, some(contentSize), 0, 1},
		{"underfilled", []float64{13.3, 17.7}, 1, none, 0, 0},
		{"underfilled, other fill", []float64{13.3, 17.7}, 1, some(31), 0, 0},
		{"underfilled, collapsed ends", []float64{-1, 13.3, 17.7, -1}, 1, none, 1, 1},
		{"one track", []float64{13.3}, 1, none, 0, 0},
		{"overflowing", []float64{73.3, 57.7}, -1, none, 0, 0},
		{"overflowing, collapsed end", []float64{73.3, 57.7, -1}, -1, none, 0, 1},
	} {
		for _, mode := range modes {
			for _, isReversed := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/mode=%v/reversed=%v", tc.name, mode, isReversed), func(t *testing.T) {
					tracks := testTracks(tc.sizes...)
					if isReversed {
						// The same picture, in the opposite order.
						for i, size := range tc.sizes {
							tracks[len(tracks)-2-2*i] = testTracks(size)[1]
						}
					}
					alignTracks(contentSize, inset, tc.fill, &frame, tracks, mode, isReversed)
					offset := func(i int) float64 { return physicalTrack(tracks, i, isReversed).offset }
					near, far := contentSides(mode, false, tc.freeSpace)
					if mode == AlignContentSpaceBetween && tc.name == "one track" {
						far = false
					}
					if isReversed {
						near, far = far, near
					}
					// The edges of the tracks that take space.
					group := line[float64]{start: offset(1 + 2*tc.leading), end: offset(len(tracks) - 1 - 2*tc.trailing)}
					checkSides(t, group, content, false, near, far)
					for i := len(tracks) - 1 - 2*tc.trailing; i < len(tracks); i++ {
						if got := offset(i); got != group.end {
							t.Errorf("line %d after the last track at %v, want %v", i, got, group.end)
						}
					}
					// The gutter before the first track always starts the content box.
					for i := 2; i < len(tracks); i++ {
						if offset(i) < offset(i-1) {
							t.Errorf("track %d at %v before track %d at %v", i, offset(i), i-1, offset(i-1))
						}
					}
				})
			}
		}
	}

	t.Run("empty last track alone at the end", func(t *testing.T) {
		tracks := testTracks(31.7, 0)
		alignTracks(contentSize, inset, none, &frame, tracks, AlignContentSpaceBetween, false)
		for i, want := range []float64{content.start, content.start, content.start + 31.7, content.end, content.end} {
			if tracks[i].offset != want {
				t.Errorf("track %d at %v, want %v", i, tracks[i].offset, want)
			}
		}
	})
	t.Run("no tracks", func(t *testing.T) {
		for _, sizes := range [][]float64{nil, {-1}, {-1, -1}} {
			for _, mode := range modes {
				for _, isReversed := range []bool{false, true} {
					tracks := testTracks(sizes...)
					alignTracks(contentSize, inset, none, &frame, tracks, mode, isReversed)
					want := content.start
					switch mode {
					case AlignContentEnd, AlignContentFlexEnd:
						want = content.end
					case AlignContentCenter, AlignContentSpaceAround, AlignContentSpaceEvenly:
						want = content.start + contentSize/2
					}
					if isReversed {
						want = content.start + content.end - want
					}
					for i := range tracks {
						if got := tracks[i].offset; math.Abs(got-want) > 1e-9 || (want == content.start || want == content.end) && got != want {
							t.Errorf("%d tracks, mode %v, reversed %v: line %d at %v, want %v", len(sizes), mode, isReversed, i, got, want)
						}
					}
				}
			}
		}
	})
	t.Run("automatic size", func(t *testing.T) {
		// The container was sized from the tracks: nothing proves the fill but
		// the same sum.
		rng := rand.New(rand.NewPCG(2, 7))
		drifting := 0
		for range 200 {
			sizes := []float64{rng.Float64() * 50, rng.Float64() * 50, rng.Float64() * 50}
			outer := sizes[0] + sizes[1] + sizes[2] + inset
			frame := newAxisFrame(outer, border, line[float64]{}, padding)
			tracks := testTracks(sizes...)
			if outer-inset-(outer-inset) != 0 || outer-inset != sizes[0]+sizes[1]+sizes[2] {
				drifting++
			}
			alignTracks(outer-inset, inset, none, &frame, tracks, AlignContentCenter, false)
			if got := (line[float64]{start: tracks[1].offset, end: tracks[6].offset}); got != frame.content() {
				t.Fatalf("tracks span %v, want %v", got, frame.content())
			}
		}
		if drifting == 0 {
			t.Fatal("no size drifts from its tracks; the test proves nothing")
		}
	})
}

// TestAnchorGridWideScrollbar aligns tracks in the empty area that a scrollbar
// wider than its container leaves.
func TestAnchorGridWideScrollbar(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, justify := range []JustifyContent{JustifyContentStart, JustifyContentEnd, JustifyContentCenter, JustifyContentStretch} {
			tree := NewTree()
			item := DefaultStyle()
			item.Size = lengthSize(7.3, 7.3)
			leaf := tree.NewLeaf(item, nil)
			s := DefaultStyle()
			s.Display, s.Direction, s.JustifyContent = DisplayGrid, direction, justify
			s.Overflow, s.ScrollbarWidth = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}, 30
			s.Size = lengthSize(10, 10)
			s.Padding = edges(Length(1.3))
			s.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(7.3)))
			root := tree.NewNode(s, leaf)
			mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
			frame, got := storedFrame(tree, root), spanX(tree, leaf)
			content := frame.x.content()
			if content.end >= content.start {
				t.Fatalf("content box %v is not negative", content)
			}
			width := tree.nodes[leaf].unrounded.size.Width
			// Both edges of the empty area are the one its flow starts from.
			edge := content.start
			if direction.isRTL() {
				edge = content.end
			}
			want := line[float64]{start: edge, end: edge + width}
			switch {
			case justify == JustifyContentCenter:
				want = line[float64]{start: edge - width/2, end: edge + width/2}
			case (justify == JustifyContentEnd) != direction.isRTL():
				want = line[float64]{start: edge - width, end: edge}
			}
			if math.Abs(got.start-want.start) > 1e-9 || math.Abs(got.end-want.end) > 1e-9 {
				t.Errorf("direction %v, justify %v: item %v, want %v", direction, justify, got, want)
			}
		}
	}
}

func TestAlignItemWithinAreaAnchors(t *testing.T) {
	area := line[float64]{start: 3.3, end: 84.1}
	const size = 23.7
	aligns := []AlignItems{
		AlignItemsStart, AlignItemsEnd, AlignItemsFlexStart, AlignItemsFlexEnd, AlignItemsCenter, AlignItemsBaseline, AlignItemsStretch,
	}
	sides := func(align AlignItems, direction Direction, autoStart, autoEnd bool) (start, end bool) {
		switch {
		case autoStart || autoEnd:
			return autoEnd && !autoStart, autoStart && !autoEnd
		case align == AlignItemsCenter:
			return false, false
		}
		atEnd := (align == AlignItemsEnd || align == AlignItemsFlexEnd) != direction.isRTL()
		return !atEnd, atEnd
	}
	for _, align := range aligns {
		for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
			for auto := range 4 {
				t.Run(fmt.Sprintf("align=%v/direction=%v/auto=%d", align, direction, auto), func(t *testing.T) {
					autoStart, autoEnd := auto&1 != 0, auto&2 != 0
					ms, me := some(1.1), some(2.3)
					if autoStart {
						ms = none
					}
					if autoEnd {
						me = none
					}
					lines := line[float64]{start: area.start + ms.unwrapOr(0), end: area.end - me.unwrapOr(0)}
					check := func(align AlignItems, size float64, start, end bool) {
						t.Helper()
						span, margin := alignItemWithinArea(area, align, size, ms, me, direction)
						checkSides(t, span, lines, false, start, end)
						if math.Abs(span.end-span.start-size) > 1e-9 {
							t.Errorf("box of %v spans %v", size, span)
						}
						isOverflowing := size > area.end-area.start
						if autoStart && !isOverflowing && math.Abs(span.start-area.start-margin.start) > 1e-9 {
							t.Errorf("auto margin %v, but the box starts at %v in %v", margin, span, area)
						}
					}
					start, end := sides(align, direction, autoStart, autoEnd)
					check(align, size, start, end)

					// A box that fills the area has both edges on its lines.
					filling := area.end - area.start - ms.unwrapOr(0) - me.unwrapOr(0)
					check(align, filling, true, true)

					// Auto margins are zero in an overflowing box, so it is
					// aligned by keyword; safe values fall back to start.
					start, end = sides(align, direction, false, false)
					check(align, 123.7, start, end)
					check(align.Unsafe(), 123.7, start, end)
					start, end = sides(AlignItemsStart, direction, false, false)
					check(align.Safe(), 123.7, start, end)
				})
			}
		}
	}
}

// TestAnchorGridItemsPercentMargins stretches items in their areas less
// percentage margins, which drift from them when added back.
func TestAnchorGridItemsPercentMargins(t *testing.T) {
	rng := rand.New(rand.NewPCG(8, 6))
	drifting := 0
	for range 300 {
		tree := NewTree()
		item := DefaultStyle()
		item.Margin = Rect[Dimension]{
			Left: Percent(rng.Float32() * 9), Right: Percent(rng.Float32() * 9),
			Top: Percent(rng.Float32() * 9), Bottom: Percent(rng.Float32() * 9),
		}
		leaf := tree.NewLeaf(item, nil)
		s := DefaultStyle()
		s.Display, s.Direction = DisplayGrid, Direction(rng.IntN(2))
		s.Size, s.Padding = randomPercentSize(rng), edges(Percent(rng.Float32()*5))
		grid := tree.NewNode(s, leaf)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(317.3, 211.7)
		root := tree.NewNode(rootStyle, grid)
		mustCompute(t, tree, root, definiteAvailable(400, 400), Options{RoundingScale: 1.3})
		frame, u := storedFrame(tree, grid), &tree.nodes[leaf].unrounded
		x, y := frame.x.content(), frame.y.content()
		if u.location.X+u.size.Width != x.end-u.margin.Right {
			drifting++
		}
		wantX := line[float64]{start: x.start + u.margin.Left, end: x.end - u.margin.Right}
		wantY := line[float64]{start: y.start + u.margin.Top, end: y.end - u.margin.Bottom}
		if gotX, gotY := spanX(tree, leaf), spanY(tree, leaf); gotX != wantX || gotY != wantY {
			t.Fatalf("item spans %v, %v, want %v, %v", gotX, gotY, wantX, wantY)
		}
	}
	if drifting == 0 {
		t.Fatal("no size drifts from its area; the test proves nothing")
	}
}

// TestOOFPositionAnchors covers every way a box is aligned to its containing
// block. The static area starts where subtracting the containing block's origin
// and adding it again does not restore it.
func TestOOFPositionAnchors(t *testing.T) {
	cb := line[float64]{start: 7.3, end: 108.9}
	static := line[float64]{start: 2.1, end: 90.7}
	if shifted := shiftLine(static, -cb.start); shiftLine(shifted, cb.start) == static {
		t.Fatal("the static position survives a round trip; the test proves nothing")
	}
	const size, ms, me = 23.7, 1.1, 2.3
	fixed := line[optF64]{start: some(ms), end: some(me)}
	insets := line[optF64]{start: some(10.7), end: some(20.9)}
	imcb := line[float64]{start: cb.start + 10.7, end: cb.end - 20.9}
	const wide = 85.5 // Overflows the IMCB but not the containing block.
	fromStart := func(start, size float64) line[float64] { return line[float64]{start: start, end: start + size} }
	fromEnd := func(end, size float64) line[float64] { return line[float64]{start: end - size, end: end} }
	at := func(edge axisStaticEdge, safety AlignmentSafety) axisStaticPosition {
		return axisStaticPosition{area: static, align: axisStaticAlign{keyword: edge, safety: safety, fallback: axisStaticEdgeStart}}
	}
	for _, tc := range []struct {
		name string
		axis oofAxis
		size float64
		want line[float64]
	}{
		{"fills the IMCB", oofAxis{inset: insets, margin: fixed}, imcb.end - imcb.start - (ms + me), line[float64]{start: imcb.start + ms, end: imcb.end - me}},
		{"start inset", oofAxis{inset: line[optF64]{start: some(10.7), end: none}, margin: fixed}, size, fromStart(imcb.start+ms, size)},
		{"end inset", oofAxis{inset: line[optF64]{start: none, end: some(20.9)}, margin: fixed}, size, fromEnd(imcb.end-me, size)},
		{"start margin auto", oofAxis{inset: insets, margin: line[optF64]{start: none, end: some(me)}}, size, fromEnd(imcb.end-me, size)},
		{"end margin auto", oofAxis{inset: insets, margin: line[optF64]{start: some(ms), end: none}}, size, fromStart(imcb.start+ms, size)},
		{"auto margins center", oofAxis{inset: insets, margin: line[optF64]{start: none, end: none}}, size,
			fromStart(imcb.start+(imcb.end-imcb.start-size)/2, size)},
		{"auto margins, block overflow", oofAxis{inset: insets, margin: line[optF64]{start: none, end: none}}, wide,
			fromStart(imcb.start+(imcb.end-imcb.start-wide)/2, wide)},
		{"auto margins, inline overflow", oofAxis{inset: insets, margin: line[optF64]{start: none, end: none}, isInline: true}, wide, fromStart(imcb.start, wide)},
		{"auto margins, inline overflow, RTL", oofAxis{inset: insets, margin: line[optF64]{start: none, end: none}, isInline: true, reversed: true}, wide,
			fromEnd(imcb.end, wide)},
		{"start", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentStart}, size, fromStart(imcb.start+ms, size)},
		{"end", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd}, size, fromEnd(imcb.end-me, size)},
		{"start, RTL", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentStart, reversed: true}, size, fromEnd(imcb.end-me, size)},
		{"unsafe end overflow", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd, safety: SafetyUnsafe}, 200, fromEnd(imcb.end-me, 200)},
		{"safe end overflow", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd, safety: SafetySafe}, wide, fromStart(imcb.start+ms, wide)},
		{"safe end overflow, RTL", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd, safety: SafetySafe, reversed: true}, wide, fromEnd(imcb.end-me, wide)},
		{"normal overflow", oofAxis{inset: insets, margin: fixed}, 200, fromStart(imcb.start+ms, 200)},
		{"stopped by the limit's end", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentStart}, 91.5, fromEnd(cb.end-me, 91.5)},
		{"stopped by the limit's start", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd}, 91.5, fromStart(cb.start+ms, 91.5)},
		{"fits in the limit", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentStart}, 75.1, fromStart(imcb.start+ms, 75.1)},
		{"scrolls past the limit", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentStart, isScrollAxis: true}, 200, fromStart(imcb.start+ms, 200)},
		{"scrolls past the limit, RTL", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentStart, isScrollAxis: true, reversed: true}, 200, fromEnd(imcb.end-me, 200)},
		{"exceeds the limit", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd}, 200, fromStart(cb.start+ms, 200)},
		{"exceeds the limit, RTL", oofAxis{inset: insets, margin: fixed, alignment: oofAlignmentEnd, reversed: true}, 200, fromEnd(cb.end-me, 200)},
		{"static start", oofAxis{margin: fixed, staticPosition: at(axisStaticEdgeStart, SafetyDefault)}, size, fromStart(static.start+ms, size)},
		{"static end", oofAxis{margin: fixed, staticPosition: at(axisStaticEdgeEnd, SafetyDefault)}, size, fromEnd(static.end-me, size)},
		{"static center", oofAxis{margin: fixed, staticPosition: at(axisStaticEdgeCenter, SafetyDefault)}, size,
			fromStart((static.start+static.end-(size+ms+me))/2+ms, size)},
		{"safe static end overflow", oofAxis{margin: fixed, staticPosition: at(axisStaticEdgeEnd, SafetySafe)}, 95.3, fromStart(cb.start+ms, 95.3)},
		{"safe static end overflow, RTL", oofAxis{margin: fixed, staticPosition: at(axisStaticEdgeStart, SafetySafe), reversed: true}, 105.7, fromEnd(cb.end-me, 105.7)},
		{"static area outside", oofAxis{margin: line[optF64]{start: some(0), end: some(0)}, staticPosition: staticPositionFromEdge(5.1, axisStaticEdgeEnd)}, 0, fromEnd(5.1, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			axis := tc.axis
			axis.cb = cb
			if isBothAuto := axis.inset == (line[optF64]{}); isBothAuto {
				axis.inset = line[optF64]{start: none, end: none}
			}
			margin := axis.resolveMargins(tc.size)
			for name, got := range map[string]line[float64]{"position": axis.position(tc.size, margin), "span": axis.span(tc.size, margin)} {
				if math.Abs(got.start-tc.want.start) > 1e-9 || math.Abs(got.end-tc.want.end) > 1e-9 {
					t.Fatalf("%s = %v, want %v", name, got, tc.want)
				}
				// Only the edge on a line has a canonical value.
				for _, edge := range []struct{ got, want float64 }{{got.start, tc.want.start}, {got.end, tc.want.end}} {
					for _, l := range []float64{cb.start, cb.end, imcb.start, imcb.end, static.start, static.end} {
						isLine := edge.want == l || edge.want == l+ms || edge.want == l-me
						if isLine && edge.got != edge.want {
							t.Errorf("%s = %v, want exactly %v", name, got, tc.want)
						}
					}
				}
			}
		})
	}
}

// TestAnchorOOFKeepsRealGap has boxes that end 0.4 px before a line.
func TestAnchorOOFKeepsRealGap(t *testing.T) {
	for _, direction := range []Direction{DirectionLTR, DirectionRTL} {
		for _, display := range []Display{DisplayFlex, DisplayGrid} {
			tree := NewTree()
			s := DefaultStyle()
			s.Position = PositionAbsolute
			s.Size = lengthSize(79.6, 10)
			s.Inset.Left = Length(10)
			byStart := tree.NewLeaf(s, nil)
			s.Inset.Right = Length(10)
			byBoth := tree.NewLeaf(s, nil)
			rootStyle := DefaultStyle()
			rootStyle.Display, rootStyle.Direction = display, direction
			rootStyle.Size, rootStyle.Border = lengthSize(102, 20), edges(Length(1))
			root := tree.NewNode(rootStyle, byStart, byBoth)
			mustCompute(t, tree, root, definiteAvailable(200, 200), Options{RoundingScale: 1})
			if got := spanX(tree, byStart); got.start != 11 || math.Abs(91-got.end-0.4) > 1e-5 {
				t.Errorf("%v %v: box %v, want 11 and a gap of 0.4 before 91", display, direction, got)
			}
			got := spanX(tree, byBoth)
			onLine, gap := got.start == 11, 91-got.end
			if direction.isRTL() {
				onLine, gap = got.end == 91, got.start-11
			}
			if !onLine || math.Abs(gap-0.4) > 1e-5 {
				t.Errorf("%v %v: box %v between 11 and 91, want a gap of 0.4 at its end side", display, direction, got)
			}
		}
	}
}
