// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/alignment.rs.

package layout

func alignTracks(
	gridContainerContentBoxSize float32,
	padding, border line[float32],
	tracks []gridTrack,
	trackAlignmentStyle AlignContent,
	axisIsReversed bool,
) (freeSpace float32, emptyGridOffset float32, numTracks int, effectiveAlign AlignContent) {
	var usedSize float32
	for i := range tracks {
		usedSize += tracks[i].baseSize
		if i%2 == 1 && !tracks[i].isCollapsed {
			numTracks++
		}
	}
	freeSpace = gridContainerContentBoxSize - usedSize
	origin := padding.start + border.start

	const gap = 0
	const layoutIsReversed = false
	trackAlignment := applyAlignmentFallback(freeSpace, numTracks, trackAlignmentStyle)
	if axisIsReversed {
		trackAlignment = trackAlignment.reversed()
	}
	effectiveAlign = trackAlignment

	if numTracks == 0 {
		emptyGridOffset = computeAlignmentOffset(freeSpace, numTracks, gap, trackAlignment, layoutIsReversed, true)
	}

	totalOffset := origin + emptyGridOffset
	seenNonCollapsed := false
	positionTrack := func(i int, tr *gridTrack) {
		isGutter := i%2 == 0
		isNonCollapsedTrack := !isGutter && !tr.isCollapsed
		isFirst := isNonCollapsedTrack && !seenNonCollapsed
		var offset float32
		if isNonCollapsedTrack {
			offset = computeAlignmentOffset(freeSpace, numTracks, gap, trackAlignment, layoutIsReversed, isFirst)
		}
		tr.alignOffset = offset
		tr.offset = totalOffset + offset
		totalOffset = totalOffset + offset + tr.baseSize
		if isNonCollapsedTrack {
			seenNonCollapsed = true
		}
	}

	if axisIsReversed {
		for i := 0; i < len(tracks); i++ {
			positionTrack(i, &tracks[len(tracks)-1-i])
		}
	} else {
		for i := range tracks {
			positionTrack(i, &tracks[i])
		}
	}
	return freeSpace, emptyGridOffset, numTracks, effectiveAlign
}

type gridItemLayout struct {
	box                  nodeLayout
	physBorder           Rect[int32]
	margin               Rect[optF32]
	horizontal, vertical AlignItems
	baseline             float32
	paddingBorderSize    Size[float32]
	rawMinSize           Size[optF32]
	didStretchW          bool
	didStretchH          bool
	widthDec             physSizeDecision
	heightDec            physSizeDecision
	stretchX             bool
	stretchY             bool
}

// gridConstraints resolves the same area for track contributions, baseline
// queries and final placement. Only the latter two need the box details.
func (it *gridItem) gridConstraints(area Size[optF32], scale float32, details *gridItemLayout) (known, minSize, maxSize, available Size[optF32]) {
	aspectRatio := it.aspectRatio
	padding := resolveRectOrZero(it.padding, area.Width)
	border, physBorder := resolveBorder(it.border, area.Width, scale)
	paddingBorderSize := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float32]
	if it.boxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSize
	}

	inherentSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.size, area), aspectRatio), optSize(boxSizingAdjustment))
	minimum := resolveSize(it.minSize, area)
	// Preserve the intrinsic minimum transfer for non-baseline items.
	// Baseline contributions must use the same minima as the placed box.
	if details == nil && !it.participatesInBaselineAlignment() {
		minimum = maybeApplyAspectRatio(minimum, aspectRatio)
	}
	minSize = sizeMaybeMax(sizeOr(sizeMaybeAdd(minimum, optSize(boxSizingAdjustment)), optSize(paddingBorderSize)), optSize(paddingBorderSize))
	maxSize = sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.maxSize, area), aspectRatio), optSize(boxSizingAdjustment))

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
	margin := Rect[optF32]{
		Left:   it.margin.Left.maybeResolve(area.Width),
		Right:  it.margin.Right.maybeResolve(area.Width),
		Top:    it.margin.Top.maybeResolve(area.Width),
		Bottom: it.margin.Bottom.maybeResolve(area.Width),
	}

	available = Size[optF32]{
		Width:  area.Width.maybeSub(margin.Left).maybeSub(margin.Right).maybeMax(some(0)),
		Height: area.Height.maybeSub(margin.Top).maybeSub(margin.Bottom).maybeMax(some(0)),
	}

	w := inherentSize.Width
	didStretchW := false
	if w.isNone() && margin.Left.isSome() && margin.Right.isSome() && horizAlign.keyword() == AlignItemsStretch {
		w = available.Width
		didStretchW = true
	}

	ar := maybeApplyAspectRatio(Size[optF32]{Width: w, Height: inherentSize.Height}, aspectRatio)
	w, h := ar.Width, ar.Height

	didStretchH := false
	if h.isNone() && margin.Top.isSome() && margin.Bottom.isSome() && vertAlign.keyword() == AlignItemsStretch {
		h = available.Height
		didStretchH = true
	}

	known = sizeMaybeClamp(maybeApplyAspectRatio(Size[optF32]{Width: w, Height: h}, aspectRatio), minSize, maxSize)
	if details != nil {
		details.box.padding, details.box.border = padding, border
		details.physBorder = physBorder
		details.margin = margin
		details.horizontal, details.vertical = horizAlign, vertAlign
		details.paddingBorderSize = paddingBorderSize
		details.rawMinSize = sizeMaybeAdd(minimum, optSize(boxSizingAdjustment))
		details.didStretchW = didStretchW
		details.didStretchH = didStretchH
	}
	return
}

func (t *Tree) layoutGridItem(mode runMode, it *gridItem, area Size[optF32], result *gridItemLayout) {
	clamped, minSize, maxSize, available := it.gridConstraints(area, t.activeRoundingScale, result)
	avail := Size[AvailableSpace]{
		Width:  optIntoAvailableMinContent(available.Width),
		Height: optIntoAvailableMinContent(available.Height),
	}
	layoutOutput := t.layoutChild(mode, it.node, clamped, area, avail, sizingModeInherentSize)

	preFloor := sizeUnwrapOr(clamped, layoutOutput.size)
	finalSize := sizeMaybeClampF(preFloor, minSize, maxSize)
	if mode == runModePerformLayout {
		pb := result.paddingBorderSize
		pbFloorX := f32BitEq(finalSize.Width, pb.Width) && maybeClampF(preFloor.Width, result.rawMinSize.Width, maxSize.Width) < pb.Width
		pbFloorY := f32BitEq(finalSize.Height, pb.Height) && maybeClampF(preFloor.Height, result.rawMinSize.Height, maxSize.Height) < pb.Height
		result.stretchX = result.didStretchW && it.aspectRatio.isNone() &&
			f32BitEq(finalSize.Width, float32(available.Width)) && float32(available.Width) >= pb.Width
		result.stretchY = result.didStretchH && it.aspectRatio.isNone() &&
			f32BitEq(finalSize.Height, float32(available.Height)) && float32(available.Height) >= pb.Height
		wMod := result.didStretchW || it.aspectRatio.isSome() || !rootSizeMatchesStyle(it.size.Width, it.boxSizing, finalSize.Width, pb.Width, area.Width)
		hMod := result.didStretchH || it.aspectRatio.isSome() || !rootSizeMatchesStyle(it.size.Height, it.boxSizing, finalSize.Height, pb.Height, area.Height)
		result.widthDec = makePhysSizeDecision(it.size.Width, it.boxSizing, finalSize.Width, horizontalAxisSum(result.box.padding), area.Width, pbFloorX, wMod)
		result.heightDec = makePhysSizeDecision(it.size.Height, it.boxSizing, finalSize.Height, verticalAxisSum(result.box.padding), area.Height, pbFloorY, hMod)
	}

	result.baseline = childFirstBaseline(layoutOutput.firstBaseline, finalSize.Height, it.overflow.Y).unwrapOr(finalSize.Height)
	result.box.size, result.box.scrollableOverflowRect = finalSize, layoutOutput.scrollableOverflowRect
}

func (t *Tree) alignAndPositionItem(
	mode runMode,
	it *gridItem,
	order uint32,
	gridArea Rect[float32],
	direction Direction,
) (nodeLayout, float32) {
	containingBlockSize := Size[float32]{
		Width:  gridArea.Right - gridArea.Left,
		Height: gridArea.Bottom - gridArea.Top,
	}
	style := &t.nodes[it.node].style
	overflow := style.Overflow
	scrollbarWidth := style.ScrollbarWidth
	itemDirection := style.Direction
	position := style.Position

	insetH := line[optF32]{
		start: style.Inset.Left.resolveToOption(containingBlockSize.Width),
		end:   style.Inset.Right.resolveToOption(containingBlockSize.Width),
	}
	var result gridItemLayout
	t.layoutGridItem(mode, it, optSize(containingBlockSize), &result)
	box, margin := result.box, result.margin
	if mode == runModePerformLayout {
		it.physBorder = result.physBorder
		it.physPadding = box.padding
		it.physMarginOpt = margin
		it.physHorizAlign = result.horizontal.resolveSelfRelative(itemDirection, direction, true)
		it.physVertAlign = result.vertical.resolveSelfRelative(itemDirection, direction, false)
		it.physWidthDec = result.widthDec
		it.physHeightDec = result.heightDec
		it.physStretchX = result.stretchX
		it.physStretchY = result.stretchY
	}
	horizAlign := result.horizontal.resolveSelfRelative(itemDirection, direction, true)
	vertAlign := result.vertical.resolveSelfRelative(itemDirection, direction, false)
	finalSize := box.size

	x, xMargin := alignItemWithinArea(
		line[float32]{start: gridArea.Left, end: gridArea.Right},
		horizAlign,
		finalSize.Width,
		margin.Left, margin.Right,
		direction,
	)
	yWithoutRelOffset, yMargin := alignItemWithinArea(
		line[float32]{start: gridArea.Top, end: gridArea.Bottom},
		vertAlign,
		finalSize.Height,
		margin.Top, margin.Bottom,
		DirectionLTR,
	)

	x += relativeOffset(position, insetH, direction)

	var scrollbarSize Size[float32]
	if overflow.Y == OverflowScroll {
		scrollbarSize.Width = scrollbarWidth
	}
	if overflow.X == OverflowScroll {
		scrollbarSize.Height = scrollbarWidth
	}

	resolvedMargin := Rect[float32]{
		Left:   xMargin.start,
		Right:  xMargin.end,
		Top:    yMargin.start,
		Bottom: yMargin.end,
	}

	box.order = order
	box.location = Point[float32]{X: x, Y: yWithoutRelOffset}
	box.scrollbarSize = scrollbarSize
	box.margin = resolvedMargin
	return box, result.baseline
}

func (t *Tree) placeGridItem(it *gridItem, box nodeLayout, c *gridContainerConstants, containerWidth float32, rows []gridTrack) Rect[float32] {
	// Relative positioning must not affect the group's shared baseline.
	style := &t.nodes[it.node].style
	height := rows[it.rowIndexes.end].offset - rows[int(it.rowIndexes.start)+1].offset
	box.location.Y += relativeOffset(style.Position, line[optF32]{
		start: style.Inset.Top.resolveToOption(height),
		end:   style.Inset.Bottom.resolveToOption(height),
	}, DirectionLTR)
	t.setUnroundedLayout(it.node, box)
	t.setPhysBorder(it.node, it.physBorder)
	loc := Point[float32]{X: box.location.X - c.border.Left, Y: box.location.Y - c.border.Top}
	if c.direction.isRTL() {
		loc.X = containerWidth - (box.location.X + box.size.Width) - c.border.Right
	}
	return computeScrollableOverflowContribution(loc, box.size, box.scrollableOverflowRect,
		it.overflow, c.isScrollContainer, t.nodes[it.node].style.Direction != c.direction)
}

func alignItemWithinArea(
	gridArea line[float32],
	alignmentStyle AlignItems,
	resolvedSize float32,
	marginStart, marginEnd optF32,
	direction Direction,
) (float32, line[float32]) {
	nonAutoMargin := line[float32]{
		start: marginStart.unwrapOr(0),
		end:   marginEnd.unwrapOr(0),
	}
	gridAreaSize := f32Max(gridArea.end-gridArea.start, 0)
	nonAutoSum := nonAutoMargin.start + nonAutoMargin.end
	freeSpace := f32Max(gridAreaSize-resolvedSize-nonAutoSum, 0)

	autoMarginCount := 0
	if marginStart.isNone() {
		autoMarginCount++
	}
	if marginEnd.isNone() {
		autoMarginCount++
	}
	var autoMarginSize float32
	if autoMarginCount > 0 {
		autoMarginSize = freeSpace / float32(autoMarginCount)
	}
	resolvedMargin := line[float32]{
		start: marginStart.unwrapOr(autoMarginSize),
		end:   marginEnd.unwrapOr(autoMarginSize),
	}

	overflows := resolvedSize+nonAutoSum > gridAreaSize
	keyword := resolveSelfAlignmentSafety(alignmentStyle, overflows)

	var alignmentOffset float32
	switch keyword {
	case AlignItemsStart, AlignItemsFlexStart, AlignItemsBaseline, AlignItemsStretch:
		if direction.isRTL() {
			alignmentOffset = gridAreaSize - resolvedSize - resolvedMargin.end
		} else {
			alignmentOffset = resolvedMargin.start
		}
	case AlignItemsEnd, AlignItemsFlexEnd:
		if direction.isRTL() {
			alignmentOffset = resolvedMargin.start
		} else {
			alignmentOffset = gridAreaSize - resolvedSize - resolvedMargin.end
		}
	case AlignItemsCenter:
		alignmentOffset = (gridAreaSize - resolvedSize + resolvedMargin.start - resolvedMargin.end) / 2
	default:
		panic("unreachable alignment keyword in alignItemWithinArea")
	}

	return gridArea.start + alignmentOffset, resolvedMargin
}

func relativeOffset(position Position, inset line[optF32], direction Direction) float32 {
	if position != PositionRelative {
		return 0
	}
	if direction.isRTL() {
		return (-inset.end).or(inset.start).unwrapOr(0)
	}
	return inset.start.or(-inset.end).unwrapOr(0)
}
