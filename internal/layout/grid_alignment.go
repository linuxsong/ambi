// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/alignment.rs.

package layout

// alignTracks positions the tracks of one axis in the content box. Every track
// starts at the canonical end of the one before it, and lines that meet an
// edge of the container's frame take its value.
//
// inset is the container's size outside the content box, and fill the result
// of trackSizingAlgorithm.
func alignTracks(
	contentSize, inset float64,
	fill optF64,
	frame *axisFrame,
	tracks []gridTrack,
	trackAlignmentStyle AlignContent,
	axisIsReversed bool,
) {
	var usedSize float64
	numTracks := 0
	for i := range tracks {
		usedSize += tracks[i].baseSize
		if i%2 == 1 && !tracks[i].isCollapsed {
			numTracks++
		}
	}
	freeSpace := contentSize - usedSize
	if float64(fill) == contentSize || usedSize+inset == frame[frameBorderEnd] {
		freeSpace = 0 // What is left is the rounding error of the sum.
	}
	tol := frame.tolerance(len(tracks), 0, usedSize)

	const gap = 0
	const layoutIsReversed = false
	trackAlignment := applyAlignmentFallback(freeSpace, numTracks, trackAlignmentStyle)
	if axisIsReversed {
		trackAlignment = trackAlignment.reversed()
	}
	firstOffset := computeAlignmentOffset(freeSpace, numTracks, gap, trackAlignment, layoutIsReversed, true)

	// The tracks are visited in physical order from the start of the area.
	area := frame.flowArea(contentSize, axisIsReversed)
	position := area.start
	if numTracks == 0 {
		position = frame.settle(position+firstOffset, tol)
	}
	// The lines from tail on coincide with the end of the last track.
	tail := 0
	seenNonCollapsed := false
	for i := range tracks {
		tr := physicalTrack(tracks, i, axisIsReversed)
		if i%2 == 1 && !tr.isCollapsed {
			offset := firstOffset
			if seenNonCollapsed {
				offset = computeAlignmentOffset(freeSpace, numTracks, gap, trackAlignment, layoutIsReversed, false)
			}
			seenNonCollapsed = true
			if offset != 0 {
				position = frame.settle(position+offset, tol)
				tail = i
			}
		}
		tr.offset = position
		if tr.baseSize != 0 {
			position = frame.settle(position+tr.baseSize, tol)
			tail = i + 1
		}
	}

	if !reachesFarEdge(freeSpace, firstOffset, trackAlignment) {
		return
	}
	for i := tail; i < len(tracks); i++ {
		physicalTrack(tracks, i, axisIsReversed).offset = area.end
	}
}

// physicalTrack returns the track at physical index i, from left or top.
func physicalTrack(tracks []gridTrack, i int, axisIsReversed bool) *gridTrack {
	if axisIsReversed {
		i = len(tracks) - 1 - i
	}
	return &tracks[i]
}

type gridItemLayout struct {
	box                  nodeLayout64
	physBorder           Rect[int32]
	margin               Rect[optF64]
	horizontal, vertical AlignItems
	baseline             float64
}

// gridConstraints resolves the same area for track contributions, baseline
// queries and final placement. Only the latter two need the box details.
func (it *gridItem) gridConstraints(area Size[optF64], effScale float64, roundScale float32, details *gridItemLayout) (known, minSize, maxSize, available Size[optF64]) {
	aspectRatio := it.aspectRatio
	padding := resolveRectOrZero(it.padding, area.Width, effScale)
	border, physBorder := resolveBorder(it.border, area.Width, roundScale)
	paddingBorderSize := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float64]
	if it.boxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSize
	}

	inherentSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.size, area, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	minimum := resolveSize(it.minSize, area, effScale)
	// Preserve the intrinsic minimum transfer for non-baseline items.
	// Baseline contributions must use the same minima as the placed box.
	if details == nil && !it.participatesInBaselineAlignment() {
		minimum = maybeApplyAspectRatio(minimum, aspectRatio, effScale)
	}
	minSize = sizeMaybeMax(sizeOr(sizeMaybeAdd(minimum, optSize(boxSizingAdjustment)), optSize(paddingBorderSize)), optSize(paddingBorderSize))
	maxSize = sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.maxSize, area, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))

	horizAlign := it.justifySelf
	if horizAlign.keyword() == AlignItemsNormal {
		if inherentSize.Width.isSome() {
			horizAlign = horizAlign.withKeyword(AlignItemsStart)
		} else {
			horizAlign = horizAlign.withKeyword(AlignItemsStretch)
		}
	}
	vertAlign := it.alignSelf
	if vertAlign.keyword() == AlignItemsNormal {
		if inherentSize.Height.isSome() || details != nil && aspectRatio.isSome() {
			vertAlign = vertAlign.withKeyword(AlignItemsStart)
		} else {
			vertAlign = vertAlign.withKeyword(AlignItemsStretch)
		}
	}

	// Both horizontal and vertical margins resolve against the width of the grid area.
	margin := Rect[optF64]{
		Left:   it.margin.Left.maybeResolve(area.Width, effScale),
		Right:  it.margin.Right.maybeResolve(area.Width, effScale),
		Top:    it.margin.Top.maybeResolve(area.Width, effScale),
		Bottom: it.margin.Bottom.maybeResolve(area.Width, effScale),
	}

	available = Size[optF64]{
		Width:  area.Width.maybeSub(margin.Left).maybeSub(margin.Right).maybeMax(some(0)),
		Height: area.Height.maybeSub(margin.Top).maybeSub(margin.Bottom).maybeMax(some(0)),
	}

	w := inherentSize.Width
	if w.isNone() && margin.Left.isSome() && margin.Right.isSome() && horizAlign.keyword() == AlignItemsStretch {
		w = available.Width
	}

	ar := maybeApplyAspectRatio(Size[optF64]{Width: w, Height: inherentSize.Height}, aspectRatio, effScale)
	w, h := ar.Width, ar.Height

	if h.isNone() && margin.Top.isSome() && margin.Bottom.isSome() && vertAlign.keyword() == AlignItemsStretch {
		h = available.Height
	}

	known = sizeMaybeClamp(maybeApplyAspectRatio(Size[optF64]{Width: w, Height: h}, aspectRatio, effScale), minSize, maxSize)
	if details != nil {
		details.box.padding, details.box.border = padding, border
		details.physBorder = physBorder
		details.margin = margin
		details.horizontal, details.vertical = horizAlign, vertAlign
	}
	return
}

func (t *Tree) layoutGridItem(mode runMode, it *gridItem, area Size[optF64], result *gridItemLayout) {
	clamped, minSize, maxSize, available := it.gridConstraints(area, t.effScale(), t.activeRoundingScale, result)
	avail := Size[availableSpace64]{
		Width:  optIntoAvailableMinContent(available.Width),
		Height: optIntoAvailableMinContent(available.Height),
	}
	layoutOutput := t.layoutChild(mode, it.node, clamped, area, avail, sizingModeInherentSize, it.ctx)

	finalSize := sizeMaybeClampF(sizeUnwrapOr(clamped, layoutOutput.size), minSize, maxSize)

	result.baseline = childFirstBaseline(layoutOutput.firstBaseline, finalSize.Height, it.overflow.Y).unwrapOr(finalSize.Height)
	result.box.size, result.box.scrollableOverflowRect = finalSize, layoutOutput.scrollableOverflowRect
}

func (t *Tree) alignAndPositionItem(
	mode runMode,
	it *gridItem,
	order uint32,
	gridArea Rect[float64],
	c *gridContainerConstants,
) (nodeLayout64, float64) {
	direction := c.direction
	effScale := t.effScale()
	containingBlockSize := Size[float64]{
		Width:  gridArea.Right - gridArea.Left,
		Height: gridArea.Bottom - gridArea.Top,
	}
	style := &t.nodes[it.node].style
	overflow := style.Overflow
	scrollbarWidth := float64(style.ScrollbarWidth) * effScale
	itemDirection := style.Direction
	position := style.Position

	insetH := line[optF64]{
		start: style.Inset.Left.resolveToOption(containingBlockSize.Width, effScale),
		end:   style.Inset.Right.resolveToOption(containingBlockSize.Width, effScale),
	}
	var result gridItemLayout
	t.layoutGridItem(mode, it, optSize(containingBlockSize), &result)
	if mode == runModePerformLayout {
		it.physBorder = result.physBorder
	}
	box, margin := result.box, result.margin
	horizAlign := result.horizontal.resolveSelfRelative(itemDirection, direction, true)
	vertAlign := result.vertical.resolveSelfRelative(itemDirection, direction, false)
	finalSize := box.size

	x, xMargin := alignItemWithinArea(
		horizontalEdges(gridArea),
		horizAlign,
		finalSize.Width,
		margin.Left, margin.Right,
		direction,
	)
	y, yMargin := alignItemWithinArea(
		verticalEdges(gridArea),
		vertAlign,
		finalSize.Height,
		margin.Top, margin.Bottom,
		DirectionLTR,
	)

	settler := newEdgeSettler(horizontalEdges(gridArea), xMargin, &c.frame.x, c.frame.x.tolerance(0, x.start, finalSize.Width))
	x = shiftLine(settler.settleLine(x), relativeOffset(position, insetH, direction))
	it.end = Point[float64]{X: x.end, Y: y.end}

	var scrollbarSize Size[float64]
	if overflow.Y == OverflowScroll {
		scrollbarSize.Width = scrollbarWidth
	}
	if overflow.X == OverflowScroll {
		scrollbarSize.Height = scrollbarWidth
	}

	resolvedMargin := Rect[float64]{
		Left:   xMargin.start,
		Right:  xMargin.end,
		Top:    yMargin.start,
		Bottom: yMargin.end,
	}

	box.order = order
	box.location = Point[float64]{X: x.start, Y: y.start}
	box.scrollbarSize = scrollbarSize
	box.margin = resolvedMargin
	return box, result.baseline
}

func (t *Tree) placeGridItem(it *gridItem, box *nodeLayout64, c *gridContainerConstants, rows []gridTrack) Rect[float64] {
	// Relative positioning must not affect the group's shared baseline.
	style := &t.nodes[it.node].style
	area := line[float64]{start: rows[int(it.rowIndexes.start)+1].offset, end: rows[it.rowIndexes.end].offset}
	height := area.end - area.start
	settler := newEdgeSettler(area, verticalEdges(box.margin), &c.frame.y, c.frame.y.tolerance(0, box.location.Y, box.size.Height))
	y := shiftLine(settler.settleLine(line[float64]{start: box.location.Y, end: it.end.Y}), relativeOffset(style.Position, line[optF64]{
		start: style.Inset.Top.resolveToOption(height, t.effScale()),
		end:   style.Inset.Bottom.resolveToOption(height, t.effScale()),
	}, DirectionLTR))
	box.location.Y = y.start
	t.setUnroundedLayout(it.node, box, Point[float64]{X: it.end.X, Y: y.end})
	t.setPhysBorder(it.node, it.physBorder)
	return computeScrollableOverflowContribution(
		line[float64]{start: box.location.X, end: it.end.X}, line[float64]{start: box.location.Y, end: y.end}, box.size,
		box.scrollableOverflowRect, it.overflow, c.isScrollContainer, c.direction,
		t.nodes[it.node].style.Direction != c.direction, &c.frame)
}

// alignItemWithinArea returns the edges of an item's border box and its used
// margins. An edge that is aligned to the area is derived from that side only.
func alignItemWithinArea(
	gridArea line[float64],
	alignmentStyle AlignItems,
	resolvedSize float64,
	marginStart, marginEnd optF64,
	direction Direction,
) (span, margin line[float64]) {
	nonAutoMargin := line[float64]{
		start: marginStart.unwrapOr(0),
		end:   marginEnd.unwrapOr(0),
	}
	gridAreaSize := f64Max(gridArea.end-gridArea.start, 0)
	nonAutoSum := nonAutoMargin.start + nonAutoMargin.end
	freeSpace := f64Max(gridAreaSize-resolvedSize-nonAutoSum, 0)

	autoMarginCount := 0
	if marginStart.isNone() {
		autoMarginCount++
	}
	if marginEnd.isNone() {
		autoMarginCount++
	}
	var autoMarginSize float64
	if autoMarginCount > 0 {
		autoMarginSize = freeSpace / float64(autoMarginCount)
	}
	margin = line[float64]{
		start: marginStart.unwrapOr(autoMarginSize),
		end:   marginEnd.unwrapOr(autoMarginSize),
	}

	// This is the order in which gridConstraints derives a stretched size.
	if gridAreaSize-nonAutoMargin.start-nonAutoMargin.end == resolvedSize {
		return line[float64]{start: gridArea.start + nonAutoMargin.start, end: gridArea.end - nonAutoMargin.end}, margin
	}

	overflows := resolvedSize+nonAutoSum > gridAreaSize
	edge := physicalItemEdge(resolveSelfAlignmentSafety(alignmentStyle, overflows), direction)
	if freeSpace > 0 && autoMarginCount > 0 {
		switch {
		case marginEnd.isSome():
			edge = axisStaticEdgeEnd
		case marginStart.isSome():
			edge = axisStaticEdgeStart
		default:
			edge = axisStaticEdgeCenter
		}
	}
	if edge == axisStaticEdgeCenter {
		start := gridArea.start + (gridAreaSize-resolvedSize+margin.start-margin.end)/2
		return line[float64]{start: start, end: start + resolvedSize}, margin
	}
	return alignInLine(gridArea, resolvedSize, margin, edge), margin
}

// physicalItemEdge returns the edge of its area that a grid item is aligned to.
func physicalItemEdge(keyword AlignItems, direction Direction) axisStaticEdge {
	atStart := true
	switch keyword {
	case AlignItemsStart, AlignItemsFlexStart, AlignItemsBaseline, AlignItemsStretch:
	case AlignItemsEnd, AlignItemsFlexEnd:
		atStart = false
	case AlignItemsCenter:
		return axisStaticEdgeCenter
	default:
		panic("unreachable alignment keyword in physicalItemEdge")
	}
	if atStart == direction.isRTL() {
		return axisStaticEdgeEnd
	}
	return axisStaticEdgeStart
}

func relativeOffset(position Position, inset line[optF64], direction Direction) float64 {
	if position != PositionRelative {
		return 0
	}
	if direction.isRTL() {
		return (-inset.end).or(inset.start).unwrapOr(0)
	}
	return inset.start.or(-inset.end).unwrapOr(0)
}

func isDistributedTrackAlignment(a AlignContent) bool {
	switch a.keyword() {
	case AlignContentSpaceBetween, AlignContentSpaceAround, AlignContentSpaceEvenly:
		return true
	default:
		return false
	}
}
