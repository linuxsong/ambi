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

func (t *Tree) layoutGridItem(mode runMode, it *gridItem, area Size[optF64], result *gridItemLayout, gridFF *gridFeedForwardCtx) {
	clamped, minSize, maxSize, available := it.gridConstraints(area, t.effScale(), t.activeRoundingScale, result)
	avail := Size[availableSpace64]{
		Width:  optIntoAvailableMinContent(available.Width),
		Height: optIntoAvailableMinContent(available.Height),
	}
	var prevFF feedForwardCtx
	hasFF := mode == runModePerformLayout && gridFF != nil && gridFF.valid && len(t.observedConstraints) > 0 && t.hasObservedInSubtree(it.node)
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
	gridArea Rect[float64],
	c *gridContainerConstants,
	gridFF *gridFeedForwardCtx,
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
	t.layoutGridItem(mode, it, optSize(containingBlockSize), &result, gridFF)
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

func (t *Tree) placeGridItem(it *gridItem, box *nodeLayout64, c *gridContainerConstants, containerWidth float64, rows []gridTrack) Rect[float64] {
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
	loc := Point[float64]{X: box.location.X - c.border.Left, Y: box.location.Y - c.border.Top}
	if c.direction.isRTL() {
		loc.X = containerWidth - (box.location.X + box.size.Width) - c.border.Right
	}
	return computeScrollableOverflowContribution(loc, box.size, box.scrollableOverflowRect,
		it.overflow, c.isScrollContainer, t.nodes[it.node].style.Direction != c.direction)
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

type gridFeedForwardCtx struct {
	innerFF        feedForwardCtx
	columns        []gridTrack
	rows           []gridTrack
	softColumns    gridSoftAxis
	softRows       gridSoftAxis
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

type gridSoftAxis struct {
	space, level, frSize, share, rest        float64
	basis                                    optF64
	static, weak, placementVaries, stretches bool
}

func gridTracksStatic(tracks []gridTrack) bool {
	for i := range tracks {
		track := &tracks[i]
		if !track.isCollapsed && (!track.minTrackSizingFunction.isLengthOrPercent() ||
			!track.maxTrackSizingFunction.isLengthOrPercent() && !track.isFlexible()) {
			return false
		}
	}
	return true
}

func gridTracksUniform(tracks []gridTrack) bool {
	var first *gridTrack
	for i := range tracks {
		track := &tracks[i]
		if track.kind == gridTrackKindGutter || track.isCollapsed {
			continue
		}
		if first == nil {
			first = track
		} else if track.minTrackSizingFunction != first.minTrackSizingFunction ||
			track.maxTrackSizingFunction != first.maxTrackSizingFunction {
			return false
		}
	}
	return true
}

func (s *gridSoftAxis) floor(track *gridTrack, effScale float64) float64 {
	return track.minTrackSizingFunction.definiteValue(s.basis, effScale).unwrapOr(0)
}

func (s *gridSoftAxis) room(track *gridTrack, effScale float64) float64 {
	limit := track.maxTrackSizingFunction.definiteValue(s.basis, effScale)
	return f64Max(limit.unwrapOr(0)-s.floor(track, effScale), 0)
}

func (s *gridSoftAxis) trackStatic(track *gridTrack, axisTight bool, effScale float64) bool {
	return track.isCollapsed || (axisTight || !track.usesPercentage()) &&
		track.minTrackSizingFunction.isLengthOrPercent() &&
		track.maxTrackSizingFunction.isLengthOrPercent() && s.room(track, effScale) == 0
}

func (s *gridSoftAxis) trackSize(track *gridTrack, effScale float64) (size float64, contentSized bool) {
	floor := s.floor(track, effScale)
	switch {
	case track.isFlexible():
		return f64Max(floor, s.frSize*track.flexFactor()), false
	case track.maxTrackSizingFunction.isLengthOrPercent():
		return floor + f64Min(s.level, s.room(track, effScale)), false
	case s.stretches && track.maxTrackSizingFunction.isAuto():
		return floor + s.share, false
	}
	return floor, true
}

func (s *gridSoftAxis) solveFr(tracks []gridTrack, effScale float64) float64 {
	size := posInf64
	for range len(tracks) + 1 {
		var used, factors float64
		for i := range tracks {
			track := &tracks[i]
			if track.isFlexible() && track.flexFactor()*size >= s.floor(track, effScale) {
				factors += track.flexFactor()
				continue
			}
			trackSize, _ := s.trackSize(track, effScale)
			used += trackSize
		}
		next := f64Max((s.space-used)/f64Max(factors, 1), 0)
		if next == size {
			break
		}
		size = next
	}
	return size
}

func newGridSoftAxis(tracks []gridTrack, axisFF feedForwardAxis, align AlignContent, autoRepeat bool, effScale float64) gridSoftAxis {
	soft := gridSoftAxis{space: axisFF.max, basis: none}
	if axisFF.tight {
		soft.basis = some(axisFF.min)
		soft.static = gridTracksStatic(tracks)
		if soft.static {
			return soft
		}
	} else if autoRepeat {
		soft.weak = true
		soft.placementVaries = !gridTracksUniform(tracks)
		return soft
	}
	var floorSum float64
	autoCount, hasFr := 0, false
	for i := range tracks {
		track := &tracks[i]
		if !axisFF.tight && track.usesPercentage() {
			soft.weak = true
			return soft
		}
		floorSum += soft.floor(track, effScale)
		hasFr = hasFr || track.isFlexible()
		if track.maxTrackSizingFunction.isAuto() {
			autoCount++
		}
	}
	if !isFinite64(soft.space) {
		return soft
	}
	soft.rest = f64Max(soft.space-floorSum, 0)
	free := soft.rest
	for range tracks {
		growing, step := 0, posInf64
		for i := range tracks {
			if room := soft.room(&tracks[i], effScale) - soft.level; room > 0 {
				growing++
				step = f64Min(step, room)
			}
		}
		if growing == 0 || free <= 0 {
			break
		}
		step = f64Min(step, free/float64(growing))
		soft.level += step
		free -= step * float64(growing)
	}
	if hasFr {
		soft.frSize = soft.solveFr(tracks, effScale)
	}
	var used float64
	for i := range tracks {
		size, _ := soft.trackSize(&tracks[i], effScale)
		used += size
	}
	soft.rest = f64Max(soft.space-used, 0)
	if autoCount > 0 && align == AlignContentStretch && (axisFF.tight || axisFF.fills) &&
		(!hasFr || soft.rest > soft.space*1e-9) {
		soft.share, soft.stretches = soft.rest/float64(autoCount), true
		soft.rest = 0
	}
	return soft
}

func resolveGridItemAreaAxisFF(tracks []gridTrack, span line[uint16], areaSize optF64, align AlignContent, containerAxisFF feedForwardAxis, soft *gridSoftAxis, effScale float64) (fixed bool, areaMax float64, fills bool) {
	lo := int(span.start) + 1
	hi := int(span.end)
	if hi <= lo {
		return true, 0, false
	}
	distributed := hi-lo > 1 && isDistributedTrackAlignment(align)
	fixed = soft.static
	if !fixed && !distributed && !soft.placementVaries {
		fixed = true
		for k := lo; k < hi && fixed; k++ {
			fixed = soft.trackStatic(&tracks[k], containerAxisFF.tight, effScale)
		}
	}
	if fixed {
		return true, areaSize.unwrapOr(0), false
	}
	if distributed || soft.weak {
		return false, soft.space, false
	}
	if !isFinite64(soft.space) {
		for k := lo; k < hi; k++ {
			track := &tracks[k]
			if track.isCollapsed {
				continue
			}
			if track.usesPercentage() && !containerAxisFF.basisKnown {
				return false, posInf64, false
			}
			if track.kind == gridTrackKindGutter {
				areaMax += track.baseSize
				continue
			}
			limit := track.maxTrackSizingFunction.definiteLimit(soft.basis, effScale)
			if limit.isNone() {
				return false, posInf64, false
			}
			areaMax += float64(limit)
		}
		return false, areaMax, false
	}
	var extra float64
	contentSized := false
	for k := lo; k < hi; k++ {
		size, fromContent := soft.trackSize(&tracks[k], effScale)
		areaMax += size
		if fromContent {
			contentSized = true
			limit := tracks[k].maxTrackSizingFunction.fitContentLimit(soft.basis, effScale)
			extra += f64Min(soft.rest, f64Max(limit.unwrapOr(posInf64)-size, 0))
		}
	}
	areaMax += f64Min(extra, soft.rest)
	return false, areaMax, (containerAxisFF.tight || containerAxisFF.fills) && !contentSized
}

type gridItemAxisFFInput struct {
	areaFixed       bool
	areaMax         float64
	unboundedScroll bool
	clamped         optF64
	minVal          optF64
	maxVal          optF64
	pb              float64
	marginSum       float64
	areaFills       bool
	stretched       bool
	softPref        optF64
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
	if clean && in.maxVal.isSome() && in.minVal.isSome() && float64(in.maxVal) <= float64(in.minVal) {
		return tightFFAxis(float64(in.minVal), in.areaFixed)
	}
	if clean && in.clamped.isSome() && (in.knownFromSelf || in.knownFromStr || in.knownFromAR) {
		return tightFFAxis(float64(in.clamped), in.areaFixed)
	}

	var lo float64
	if !in.unkPB {
		lo = f64Max(lo, in.pb)
		if !in.unkMin && in.minVal.isSome() {
			lo = f64Max(lo, float64(in.minVal))
		}
	}
	hi := posInf64
	if clean && in.maxVal.isSome() {
		hi = f64Min(hi, float64(in.maxVal))
	}
	fills := false
	if clean && !in.unkMargin && isFinite64(in.areaMax) {
		hi = f64Min(hi, f64Max(in.areaMax-in.marginSum, 0))
		fills = in.areaFills && in.stretched
		if in.softPref.isSome() {
			hi, fills = f64Min(hi, float64(in.softPref)), in.areaFills
		}
	}
	return looseFFAxis(lo, hi, in.areaFixed, in.unboundedScroll).withFills(fills)
}

func (t *Tree) buildGridItemFeedForward(
	it *gridItem,
	area Size[optF64],
	result *gridItemLayout,
	clamped, minSize, maxSize Size[optF64],
	gridFF *gridFeedForwardCtx,
) feedForwardCtx {
	style := &t.nodes[it.node].style
	areaFixedX, areaMaxX, areaFillsX := resolveGridItemAreaAxisFF(gridFF.columns, it.columnIndexes, area.Width, gridFF.justifyContent, gridFF.innerFF.x, &gridFF.softColumns, t.effScale())
	areaFixedY, areaMaxY, areaFillsY := resolveGridItemAreaAxisFF(gridFF.rows, it.rowIndexes, area.Height, gridFF.alignContent, gridFF.innerFF.y, &gridFF.softRows, t.effScale())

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
	softPrefX, softPrefY := none, none
	if unkPrefX && style.Size.Width.Kind == DimPercent && style.BoxSizing != ContentBox && isFinite64(areaMaxX) {
		softPrefX = some(areaMaxX * float64(style.Size.Width.Value) / 100)
	}
	if unkPrefY && style.Size.Height.Kind == DimPercent && style.BoxSizing != ContentBox && isFinite64(areaMaxY) {
		softPrefY = some(areaMaxY * float64(style.Size.Height.Value) / 100)
	}

	outX := resolveGridItemSingleAxisFF(gridItemAxisFFInput{
		areaFixed:       areaFixedX,
		areaMax:         areaMaxX,
		unboundedScroll: gridFF.innerFF.x.unboundedScroll,
		clamped:         clamped.Width,
		minVal:          minSize.Width,
		maxVal:          maxSize.Width,
		pb:              pb.Width,
		marginSum:       result.margin.Left.unwrapOr(0) + result.margin.Right.unwrapOr(0),
		areaFills:       areaFillsX,
		stretched:       stretchedX,
		softPref:        softPrefX,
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
		areaFills:       areaFillsY,
		stretched:       stretchedY,
		softPref:        softPrefY,
		knownFromSelf:   knownYFromSelf,
		knownFromStr:    knownYFromStr,
		knownFromAR:     knownYFromAR,
		unkPB:           unkPBY,
		unkMargin:       unkMarginY,
		unkMin:          unkMinY,
		unkMax:          unkMaxY,
		polluted:        pollutedY,
	})
	itemFF := newFeedForwardCtx(outX, outY)
	itemFF.gridItem = true
	return itemFF
}
