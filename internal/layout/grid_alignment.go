// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/alignment.rs.

package layout

func alignTracks(
	gridContainerContentBoxSize float32,
	padding, border line[float32],
	tracks []gridTrack,
	trackAlignmentStyle AlignContent,
	axisIsReversed bool,
) {
	var usedSize float32
	numTracks := 0
	for i := range tracks {
		usedSize += tracks[i].baseSize
		if i%2 == 1 && !tracks[i].isCollapsed {
			numTracks++
		}
	}
	freeSpace := gridContainerContentBoxSize - usedSize
	origin := padding.start + border.start

	const gap = 0
	const layoutIsReversed = false
	trackAlignment := applyAlignmentFallback(freeSpace, numTracks, trackAlignmentStyle)
	if axisIsReversed {
		trackAlignment = trackAlignment.reversed()
	}

	var emptyGridOffset float32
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
}

type gridItemLayout struct {
	box                  nodeLayout
	physBorder           Rect[int32]
	margin               Rect[optF32]
	horizontal, vertical AlignItems
	baseline             float32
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
	if w.isNone() && margin.Left.isSome() && margin.Right.isSome() && horizAlign.keyword() == AlignItemsStretch {
		w = available.Width
	}

	ar := maybeApplyAspectRatio(Size[optF32]{Width: w, Height: inherentSize.Height}, aspectRatio)
	w, h := ar.Width, ar.Height

	if h.isNone() && margin.Top.isSome() && margin.Bottom.isSome() && vertAlign.keyword() == AlignItemsStretch {
		h = available.Height
	}

	known = sizeMaybeClamp(maybeApplyAspectRatio(Size[optF32]{Width: w, Height: h}, aspectRatio), minSize, maxSize)
	if details != nil {
		details.box.padding, details.box.border = padding, border
		details.physBorder = physBorder
		details.margin = margin
		details.horizontal, details.vertical = horizAlign, vertAlign
	}
	return
}

func (t *Tree) layoutGridItem(mode runMode, it *gridItem, area Size[optF32], result *gridItemLayout, gridFF *gridFeedForwardCtx) {
	clamped, minSize, maxSize, available := it.gridConstraints(area, t.activeRoundingScale, result)
	avail := Size[AvailableSpace]{
		Width:  optIntoAvailableMinContent(available.Width),
		Height: optIntoAvailableMinContent(available.Height),
	}
	var prevFF feedForwardCtx
	hasFF := mode == runModePerformLayout && gridFF != nil && gridFF.valid && len(t.observedConstraints) > 0
	if hasFF {
		prevFF = t.curFeedForward
		t.curFeedForward = t.buildGridItemFeedForward(it, area, result, clamped, minSize, maxSize, gridFF)
	}
	layoutOutput := t.layoutChild(mode, it.node, clamped, area, avail, sizingModeInherentSize)
	if hasFF {
		t.curFeedForward = prevFF
	}

	finalSize := sizeMaybeClampF(sizeUnwrapOr(clamped, layoutOutput.size), minSize, maxSize)

	result.baseline = childFirstBaseline(layoutOutput.firstBaseline, finalSize.Height, it.overflow.Y).unwrapOr(finalSize.Height)
	result.box.size, result.box.scrollableOverflowRect = finalSize, layoutOutput.scrollableOverflowRect
}

func (t *Tree) alignAndPositionItem(
	mode runMode,
	it *gridItem,
	order uint32,
	gridArea Rect[float32],
	direction Direction,
	gridFF *gridFeedForwardCtx,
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
	t.layoutGridItem(mode, it, optSize(containingBlockSize), &result, gridFF)
	if mode == runModePerformLayout {
		it.physBorder = result.physBorder
	}
	box, margin := result.box, result.margin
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

type gridFeedForwardCtx struct {
	innerFF        feedForwardCtx
	columns        []gridTrack
	rows           []gridTrack
	justifyContent AlignContent
	alignContent   AlignContent
	valid          bool
}

func isDistributedTrackAlignment(a AlignContent) bool {
	switch a.keyword() {
	case AlignContentSpaceBetween, AlignContentSpaceAround, AlignContentSpaceEvenly:
		return true
	default:
		return false
	}
}

func gridTrackIsFixed(tr *gridTrack, axisDefinite bool) bool {
	return gridTrackIsPureFixed(tr, axisDefinite) || tr.expandedFrFixed || tr.stretchedSingleAuto
}

func resolveGridItemAreaAxisFF(tracks []gridTrack, span line[uint16], areaSize optF32, align AlignContent, containerAxisFF feedForwardAxis) (fixed bool, areaMax float32) {
	axisDefinite := containerAxisFF.tight
	lo := int(span.start) + 1
	hi := int(span.end)
	if hi <= lo {
		return true, 0
	}
	allSpanFixed := true
	for k := lo; k < hi; k++ {
		if !gridTrackIsFixed(&tracks[k], axisDefinite) {
			allSpanFixed = false
			break
		}
	}
	if allSpanFixed && hi-lo > 1 && isDistributedTrackAlignment(align) {
		if !axisDefinite {
			allSpanFixed = false
		} else {
			for k := range tracks {
				if !gridTrackIsFixed(&tracks[k], axisDefinite) {
					allSpanFixed = false
					break
				}
			}
		}
	}
	if allSpanFixed {
		return true, areaSize.unwrapOr(0)
	}
	if hi-lo > 1 && isDistributedTrackAlignment(align) {
		return false, posInf32
	}
	basis := none
	if containerAxisFF.tight {
		basis = some(containerAxisFF.min)
	}
	var maxSum float32
	for k := lo; k < hi; k++ {
		tr := &tracks[k]
		if tr.isCollapsed {
			continue
		}
		if tr.usesPercentage() && !containerAxisFF.basisKnown {
			return false, posInf32
		}
		if tr.kind == gridTrackKindGutter {
			maxSum += tr.baseSize
			continue
		}
		lim := tr.maxTrackSizingFunction.definiteLimit(basis)
		if lim.isNone() {
			return false, posInf32
		}
		maxSum += float32(lim)
	}
	return false, maxSum
}

type gridItemAxisFFInput struct {
	areaFixed       bool
	areaMax         float32
	unboundedScroll bool
	clamped         optF32
	minVal          optF32
	maxVal          optF32
	pb              float32
	marginSum       float32
	hasDefiniteMarg bool
	knownFromSelf   bool
	knownFromStr    bool
	knownFromAR     bool
	unkPB           bool
	unkMargin       bool
	unkMin          bool
	unkMax          bool
	polluted        bool
}

func resolveGridItemSingleAxisFF(in gridItemAxisFFInput) feedForwardAxis {
	clean := !in.unkPB && !in.unkMin && !in.unkMax && !in.polluted
	if clean && in.maxVal.isSome() && in.minVal.isSome() && float32(in.maxVal) <= float32(in.minVal) {
		return tightFFAxis(float32(in.minVal), in.areaFixed)
	}
	if clean && in.clamped.isSome() && (in.knownFromSelf || in.knownFromStr || in.knownFromAR) {
		return tightFFAxis(float32(in.clamped), in.areaFixed)
	}

	var lo float32
	if !in.unkPB {
		lo = f32Max(lo, in.pb)
		if !in.unkMin && in.minVal.isSome() {
			lo = f32Max(lo, float32(in.minVal))
		}
	}
	hi := posInf32
	if clean && in.maxVal.isSome() {
		hi = f32Min(hi, float32(in.maxVal))
	}
	if clean && !in.unkMargin && in.hasDefiniteMarg && isFinite(in.areaMax) {
		hi = f32Min(hi, f32Max(in.areaMax-in.marginSum, 0))
	}
	return looseFFAxis(lo, hi, in.areaFixed, in.unboundedScroll)
}

func (t *Tree) buildGridItemFeedForward(
	it *gridItem,
	area Size[optF32],
	result *gridItemLayout,
	clamped, minSize, maxSize Size[optF32],
	gridFF *gridFeedForwardCtx,
) feedForwardCtx {
	style := &t.nodes[it.node].style
	areaFixedX, areaMaxX := resolveGridItemAreaAxisFF(gridFF.columns, it.columnIndexes, area.Width, gridFF.justifyContent, gridFF.innerFF.x)
	areaFixedY, areaMaxY := resolveGridItemAreaAxisFF(gridFF.rows, it.rowIndexes, area.Height, gridFF.alignContent, gridFF.innerFF.y)

	unkPBX := hasPercentEdgesX(style) && !areaFixedX
	unkPBY := hasPercentEdgesY(style) && !areaFixedX
	unkMarginX := hasPercentMarginAxis(style, absoluteAxisHorizontal) && !areaFixedX
	unkMarginY := hasPercentMarginAxis(style, absoluteAxisVertical) && !areaFixedX
	unkPrefX := axisDimUnknown(style.Size.Width, areaFixedX, unkPBX, style.BoxSizing)
	unkPrefY := axisDimUnknown(style.Size.Height, areaFixedY, unkPBY, style.BoxSizing)
	unkMinX := axisDimUnknown(style.MinSize.Width, areaFixedX, unkPBX, style.BoxSizing)
	unkMinY := axisDimUnknown(style.MinSize.Height, areaFixedY, unkPBY, style.BoxSizing)
	unkMaxX := axisDimUnknown(style.MaxSize.Width, areaFixedX, unkPBX, style.BoxSizing)
	unkMaxY := axisDimUnknown(style.MaxSize.Height, areaFixedY, unkPBY, style.BoxSizing)

	hasDefMargX := result.margin.Left.isSome() && result.margin.Right.isSome()
	hasDefMargY := result.margin.Top.isSome() && result.margin.Bottom.isSome()
	stretchedX := hasDefMargX && result.horizontal.keyword() == AlignItemsStretch && style.Size.Width.IsAuto()
	stretchedY := hasDefMargY && result.vertical.keyword() == AlignItemsStretch && style.Size.Height.IsAuto()
	if it.aspectRatio.isSome() {
		if !style.Size.Height.IsAuto() {
			stretchedX = false
		}
		if !style.Size.Width.IsAuto() || stretchedX {
			stretchedY = false
		}
	}

	knownXFromSelf := !style.Size.Width.IsAuto() && !unkPrefX
	knownYFromSelf := !style.Size.Height.IsAuto() && !unkPrefY
	knownXFromStr := stretchedX && areaFixedX && !unkMarginX
	knownYFromStr := stretchedY && areaFixedY && !unkMarginY

	pollutedX, pollutedY := false, false
	if it.aspectRatio.isSome() {
		bothAuto := style.Size.Width.IsAuto() && style.Size.Height.IsAuto()
		if style.Size.Width.IsAuto() && !stretchedX && ((!style.Size.Height.IsAuto() && unkPrefY) || (style.Size.Height.IsAuto() && stretchedY && (!areaFixedY || unkMarginY))) {
			pollutedX = true
		}
		if style.Size.Height.IsAuto() && !stretchedY && ((!style.Size.Width.IsAuto() && unkPrefX) || (style.Size.Width.IsAuto() && stretchedX && (!areaFixedX || unkMarginX))) {
			pollutedY = true
		}
		if style.MinSize.Width.IsAuto() && !style.MinSize.Height.IsAuto() && unkMinY {
			pollutedX = true
		}
		if style.MinSize.Height.IsAuto() && !style.MinSize.Width.IsAuto() && unkMinX {
			pollutedY = true
		}
		if style.MaxSize.Width.IsAuto() && !style.MaxSize.Height.IsAuto() && unkMaxY {
			pollutedX = true
		}
		if style.MaxSize.Height.IsAuto() && !style.MaxSize.Width.IsAuto() && unkMaxX {
			pollutedY = true
		}
		if bothAuto && !areaFixedY {
			pollutedX = true
		}
		if bothAuto && !areaFixedX {
			pollutedY = true
		}
	}

	knownXFromAR := it.aspectRatio.isSome() && style.Size.Width.IsAuto() && !stretchedX && (knownYFromSelf || knownYFromStr)
	knownYFromAR := it.aspectRatio.isSome() && style.Size.Height.IsAuto() && !stretchedY && (knownXFromSelf || knownXFromStr)
	pb := sumAxes(rectAdd(result.box.padding, result.box.border))

	outX := resolveGridItemSingleAxisFF(gridItemAxisFFInput{
		areaFixed:       areaFixedX,
		areaMax:         areaMaxX,
		unboundedScroll: gridFF.innerFF.x.unboundedScroll,
		clamped:         clamped.Width,
		minVal:          minSize.Width,
		maxVal:          maxSize.Width,
		pb:              pb.Width,
		marginSum:       result.margin.Left.unwrapOr(0) + result.margin.Right.unwrapOr(0),
		hasDefiniteMarg: hasDefMargX,
		knownFromSelf:   knownXFromSelf,
		knownFromStr:    knownXFromStr,
		knownFromAR:     knownXFromAR,
		unkPB:           unkPBX,
		unkMargin:       unkMarginX,
		unkMin:          unkMinX,
		unkMax:          unkMaxX,
		polluted:        pollutedX,
	})
	outY := resolveGridItemSingleAxisFF(gridItemAxisFFInput{
		areaFixed:       areaFixedY,
		areaMax:         areaMaxY,
		unboundedScroll: gridFF.innerFF.y.unboundedScroll,
		clamped:         clamped.Height,
		minVal:          minSize.Height,
		maxVal:          maxSize.Height,
		pb:              pb.Height,
		marginSum:       result.margin.Top.unwrapOr(0) + result.margin.Bottom.unwrapOr(0),
		hasDefiniteMarg: hasDefMargY,
		knownFromSelf:   knownYFromSelf,
		knownFromStr:    knownYFromStr,
		knownFromAR:     knownYFromAR,
		unkPB:           unkPBY,
		unkMargin:       unkMarginY,
		unkMin:          unkMinY,
		unkMax:          unkMaxY,
		polluted:        pollutedY,
	})
	return newFeedForwardCtx(outX, outY)
}
