// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/mod.rs.

package layout

type gridContainerConstants struct {
	direction          Direction
	padding, border    Rect[float64]
	paddingBorderSize  Size[float64]
	minSize, maxSize   Size[optF64]
	preferredSize      Size[optF64]
	scrollbarGutter    Point[float64]
	isScrollContainer  bool
	contentBoxInset    Rect[float64]
	alignContent       AlignContent
	justifyContent     AlignContent
	alignItems         AlignItems
	justifyItems       AlignItems
	availableGridSpace Size[availableSpace64]
	outerNodeSize      Size[optF64]
	innerMinSize       Size[optF64]
	innerMaxSize       Size[optF64]
	innerNodeSize      Size[optF64]
	// frame holds the edges of the container's border box. It is set once the
	// container's size is final, before the tracks are aligned.
	frame boxFrame
}

func computeGridContainerConstants(style *Style, inputs layoutInput, roundScale float32, effScale float64) gridContainerConstants {
	direction := style.Direction
	aspectRatio := style.aspectRatioOpt()
	padding := resolveRectOrZero(style.Padding, inputs.parentSize.Width, effScale)
	border, _ := resolveBorder(style.Border, inputs.parentSize.Width, roundScale)
	paddingBorder := rectAdd(padding, border)
	paddingBorderSize := sumAxes(paddingBorder)
	var boxSizingAdjustment Size[float64]
	if style.BoxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSize
	}

	minSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MinSize, inputs.parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	maxSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MaxSize, inputs.parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	preferredSize := sizeNone
	if inputs.sizingMode == sizingModeInherentSize {
		preferredSize = sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.Size, inputs.parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	}

	var scrollbarGutter Point[float64]
	if style.Overflow.Y == OverflowScroll {
		scrollbarGutter.X = float64(style.ScrollbarWidth) * effScale
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarGutter.Y = float64(style.ScrollbarWidth) * effScale
	}
	isScrollContainer := style.Overflow.X.isScrollContainer() || style.Overflow.Y.isScrollContainer()

	contentBoxInset := addScrollbars(paddingBorder, scrollbarGutter, direction)

	alignContent := style.AlignContent
	if alignContent.keyword() == AlignContentNormal {
		alignContent = AlignContentStretch
	}
	justifyContent := style.JustifyContent
	if justifyContent.keyword() == AlignContentNormal {
		justifyContent = AlignContentStretch
	}

	resolved := sizeOr(inputs.knownDimensions, preferredSize)
	constrainedAvail := Size[availableSpace64]{
		Width:  inputs.availableSpace.Width.maybeSet(resolved.Width).maybeClamp(minSize.Width, maxSize.Width).maybeMaxF(paddingBorderSize.Width),
		Height: inputs.availableSpace.Height.maybeSet(resolved.Height).maybeClamp(minSize.Height, maxSize.Height).maybeMaxF(paddingBorderSize.Height),
	}
	availGridSpace := Size[availableSpace64]{
		Width:  constrainedAvail.Width.mapDefinite(func(v float64) float64 { return v - horizontalAxisSum(contentBoxInset) }),
		Height: constrainedAvail.Height.mapDefinite(func(v float64) float64 { return v - verticalAxisSum(contentBoxInset) }),
	}

	outerNodeSize := sizeMaybeMax(sizeMaybeClamp(resolved, minSize, maxSize), optSize(paddingBorderSize))
	contentInsetSum := sumAxes(contentBoxInset)
	innerMinSize := sizeMaybeSub(minSize, optSize(contentInsetSum))
	innerMaxSize := sizeMaybeSub(maxSize, optSize(contentInsetSum))
	innerNodeSize := Size[optF64]{
		Width:  outerNodeSize.Width.maybeSub(some(contentInsetSum.Width)),
		Height: outerNodeSize.Height.maybeSub(some(contentInsetSum.Height)),
	}

	return gridContainerConstants{
		direction:          direction,
		padding:            padding,
		border:             border,
		paddingBorderSize:  paddingBorderSize,
		minSize:            minSize,
		maxSize:            maxSize,
		preferredSize:      preferredSize,
		scrollbarGutter:    scrollbarGutter,
		isScrollContainer:  isScrollContainer,
		contentBoxInset:    contentBoxInset,
		alignContent:       alignContent,
		justifyContent:     justifyContent,
		alignItems:         style.AlignItems,
		justifyItems:       style.JustifyItems,
		availableGridSpace: availGridSpace,
		outerNodeSize:      outerNodeSize,
		innerMinSize:       innerMinSize,
		innerMaxSize:       innerMaxSize,
		innerNodeSize:      innerNodeSize,
	}
}

func (t *Tree) computeGridLayout(node NodeID, inputs layoutInput) layoutOutput {
	style := &t.nodes[node].style
	effScale := t.effScale()
	c := computeGridContainerConstants(style, inputs, t.activeRoundingScale, effScale)

	var gridFF gridFeedForwardCtx
	if inputs.runMode == runModePerformLayout && len(t.observedConstraints) > 0 && t.hasObservedInSubtree(node) && t.curFeedForward.valid {
		selfFF := refineSelfFeedForward(style, inputs, t.curFeedForward, c.paddingBorderSize, t.effScale())
		gridFF.innerFF = toInnerFeedForward(style, selfFF, c.paddingBorderSize, t.effScale())
		gridFF.justifyContent = c.justifyContent
		gridFF.alignContent = c.alignContent
		gridFF.valid = gridFF.innerFF.valid
	}

	if inputs.runMode == runModeComputeSize {
		if c.outerNodeSize.Width.isSome() && c.outerNodeSize.Height.isSome() {
			return outputFromOuterSize(Size[float64]{
				Width:  float64(c.outerNodeSize.Width),
				Height: float64(c.outerNodeSize.Height),
			})
		}
		if inputs.axis == requestedAxisHorizontal && c.outerNodeSize.Width.isSome() {
			return outputFromOuterSize(Size[float64]{Width: float64(c.outerNodeSize.Width)})
		}
	}

	// 2. Resolve the explicit grid.
	autoFitSize := sizeMaybeSub(
		sizeMaybeMax(
			sizeMaybeClamp(sizeOr(sizeOr(c.outerNodeSize, c.maxSize), c.minSize), c.minSize, c.maxSize),
			optSize(c.paddingBorderSize),
		),
		optSize(sumAxes(c.contentBoxInset)),
	)

	strategyFor := func(sz optF64) autoRepeatStrategy {
		if sz.isSome() {
			return autoRepeatMaxDoNotOverflow
		}
		return autoRepeatMinDoOverflow
	}
	colAutoReps, explicitColCount := computeExplicitGridSizeInAxis(style, autoFitSize.Width, strategyFor(c.outerNodeSize.Width.or(c.maxSize.Width)), absoluteAxisHorizontal, effScale)
	rowAutoReps, explicitRowCount := computeExplicitGridSizeInAxis(style, autoFitSize.Height, strategyFor(c.outerNodeSize.Height.or(c.maxSize.Height)), absoluteAxisVertical, effScale)

	// 3. Create in-flow grid items and placements.
	children := t.nodes[node].children
	items := t.getGridItems()[:0]
	placements := t.getGridPlacements()[:0]
	pendingStart := len(t.gridPending)
	defer func() {
		t.gridPending = t.gridPending[:pendingStart]
		t.putGridItems(items)
		t.putGridPlacements(placements)
	}()

	for idx, childID := range children {
		cs := &t.nodes[childID].style
		if cs.Display == DisplayNone || cs.Position == PositionAbsolute {
			continue
		}
		placements = append(placements, itemPlacement{
			horizontal: lineIntoOriginZero(cs.GridColumn, explicitColCount),
			vertical:   lineIntoOriginZero(cs.GridRow, explicitRowCount),
		})
		items = append(items, newGridItem(childID, cs, c.alignItems, c.justifyItems, uint16(idx)))
	}

	// 4. Estimate track counts and 5. Place grid items.
	estCols, estRows := computeGridSizeEstimate(explicitColCount, explicitRowCount, placements)
	matrix := t.getGridOccupancy()
	defer t.putGridOccupancy(matrix)
	matrix.init(estCols, estRows)
	placeGridItems(matrix, items, placements, style.GridAutoFlow)

	finalColCounts := matrix.trackCounts(absoluteAxisHorizontal)
	finalRowCounts := matrix.trackCounts(absoluteAxisVertical)

	// Initialize tracks.
	columns := initializeGridTracks(t.getGridTracks(), finalColCounts, style, absoluteAxisHorizontal, colAutoReps, matrix.columnIsOccupied)
	rows := initializeGridTracks(t.getGridTracks(), finalRowCounts, style, absoluteAxisVertical, rowAutoReps, matrix.rowIsOccupied)
	defer func() {
		t.putGridTracks(columns)
		t.putGridTracks(rows)
	}()

	// 6. Track Sizing.
	resolveItemTrackIndexes(items, finalColCounts, finalRowCounts)
	determineIfItemCrossesFlexibleOrIntrinsicTracks(items, columns, rows)
	flags := inspectGridPassFlags(columns, rows, items)
	if t.nodes[node].observed != 0 {
		for i := range items {
			it := &items[i]
			it.ctx = gridItemCtx(it, &t.nodes[it.node].style, style, &c, inputs.ctx, columns, rows)
		}
	}

	definiteHeight := c.innerNodeSize.Height.isSome() && (inputs.knownDimensions.Height.isNone() || inputs.knownDimensionsAreDefinite.Height)
	needsBaselineContributions := false
	for i := range items {
		it := &items[i]
		it.resolveBaselineFallback(definiteHeight)
		if it.participatesInBaselineAlignment() && (it.crossesIntrinsicRow || !definiteHeight &&
			(it.crossesFlexibleRow || it.spansTrackMatching(abstractAxisBlock, rows, (*gridTrack).usesPercentage))) {
			needsBaselineContributions = true
		}
	}

	columnFill := t.trackSizingAlgorithm(
		abstractAxisInline,
		c.innerMinSize.Width,
		c.innerMaxSize.Width,
		c.justifyContent,
		c.alignContent,
		c.availableGridSpace,
		c.innerNodeSize,
		columns,
		rows,
		items,
		trackEstimateMaxDefinite,
		false,
	)

	var initialColumnSum float64
	for i := range columns {
		initialColumnSum += columns[i].baseSize
	}
	resolvedStyleSize := sizeOr(inputs.knownDimensions, c.preferredSize)
	borderWidth := func(sum float64) float64 {
		return f64Max(maybeClampF(resolvedStyleSize.Width.unwrapOr(sum+horizontalAxisSum(c.contentBoxInset)), c.minSize.Width, c.maxSize.Width), c.paddingBorderSize.Width)
	}
	width := borderWidth(initialColumnSum)
	if canEarlyReturnGridComputeSize(inputs, c.outerNodeSize, flags, needsBaselineContributions, false) {
		return outputFromOuterSize(Size[float64]{Width: width})
	}

	// Distributed gaps use the clamped inner width, including a minimum
	// wider than the sum of the tracks, even on the first row pass.
	innerNodeSize := c.innerNodeSize
	innerNodeSize.Width = some(f64Max(0, width-horizontalAxisSum(c.contentBoxInset)))
	for i := range items {
		items[i].hasGridAreaSizeCache = false
	}

	rowFill := t.trackSizingAlgorithm(
		abstractAxisBlock,
		c.innerMinSize.Height,
		c.innerMaxSize.Height,
		c.alignContent,
		c.justifyContent,
		c.availableGridSpace,
		innerNodeSize,
		rows,
		columns,
		items,
		trackEstimateBaseSize,
		needsBaselineContributions,
	)

	var initialRowSum float64
	for i := range rows {
		initialRowSum += rows[i].baseSize
	}

	containerBorderBox := Size[float64]{
		Width: width,
		Height: f64Max(
			maybeClampF(resolvedStyleSize.Height.unwrapOr(initialRowSum+verticalAxisSum(c.contentBoxInset)), c.minSize.Height, c.maxSize.Height),
			c.paddingBorderSize.Height,
		),
	}
	containerContentBox := Size[float64]{
		Width:  float64(innerNodeSize.Width),
		Height: f64Max(0, containerBorderBox.Height-verticalAxisSum(c.contentBoxInset)),
	}

	if canEarlyReturnGridComputeSize(inputs, c.outerNodeSize, flags, needsBaselineContributions, true) {
		return outputFromOuterSize(containerBorderBox)
	}

	innerNodeSize = optSize(containerContentBox)
	if needsBaselineContributions {
		for i := range items {
			items[i].baselineShim = 0
			items[i].hasKnownDimensionsCache = false
		}
	}

	parentWidthIndefinite := c.outerNodeSize.Width.isNone()
	rerunColSizing := parentWidthIndefinite && flags.hasPercentageCol
	intrinsicColChanged := false

	if !rerunColSizing {
		for i := range items {
			it := &items[i]
			if !it.crossesIntrinsicColumn {
				continue
			}
			area := it.gridAreaSize(abstractAxisInline, columns, rows, innerNodeSize, trackEstimateBaseSize, effScale)
			avail := Size[optF64]{Width: none, Height: area.Height}
			newMinContent := it.minContentContribution(abstractAxisInline, t, area, avail)
			if !optEq(some(newMinContent), it.minContentContributionCache.Width) {
				intrinsicColChanged = true
			}
		}
		rerunColSizing = intrinsicColChanged
	}

	parentHeightIndefinite := c.outerNodeSize.Height.isNone()
	rerunRowSizing := parentHeightIndefinite && flags.hasPercentageRow
	intrinsicRowChanged := false

	if rerunColSizing {
		for i := range items {
			items[i].clearTrackContributions(abstractAxisInline)
		}
		columnFill = t.trackSizingAlgorithm(
			abstractAxisInline,
			c.innerMinSize.Width,
			c.innerMaxSize.Width,
			c.justifyContent,
			c.alignContent,
			c.availableGridSpace,
			innerNodeSize,
			columns,
			rows,
			items,
			trackEstimateBaseSize,
			false,
		)
		// Account for the new distributed gutter as well as the column
		// widths before asking for intrinsic baseline contributions again.
		if intrinsicColChanged && !flags.hasPercentageCol {
			var finalColSum float64
			for i := range columns {
				finalColSum += columns[i].baseSize
			}
			containerBorderBox.Width = borderWidth(finalColSum)
			containerContentBox.Width = f64Max(0, containerBorderBox.Width-horizontalAxisSum(c.contentBoxInset))
			innerNodeSize.Width = some(containerContentBox.Width)
		}
		// A different first baseline can change the row contribution
		// even when the min-content height is identical.
		if needsBaselineContributions && !rerunRowSizing {
			intrinsicRowChanged, rerunRowSizing = true, true
		}
		if !rerunRowSizing {
			for i := range items {
				it := &items[i]
				if !it.crossesIntrinsicRow {
					continue
				}
				area := it.gridAreaSize(abstractAxisBlock, rows, columns, innerNodeSize, trackEstimateBaseSize, effScale)
				avail := Size[optF64]{Width: area.Width, Height: none}
				newMinContent := it.minContentContribution(abstractAxisBlock, t, area, avail)
				if !optEq(some(newMinContent), it.minContentContributionCache.Height) {
					intrinsicRowChanged = true
				}
			}
			rerunRowSizing = intrinsicRowChanged
		}
	}

	if rerunRowSizing {
		for i := range items {
			items[i].clearTrackContributions(abstractAxisBlock)
		}
		rowFill = t.trackSizingAlgorithm(
			abstractAxisBlock,
			c.innerMinSize.Height,
			c.innerMaxSize.Height,
			c.alignContent,
			c.justifyContent,
			c.availableGridSpace,
			innerNodeSize,
			rows,
			columns,
			items,
			trackEstimateBaseSize,
			needsBaselineContributions,
		)
	}

	if intrinsicRowChanged && !flags.hasPercentageRow {
		var finalRowSum float64
		for i := range rows {
			finalRowSum += rows[i].baseSize
		}
		containerBorderBox.Height = f64Max(
			maybeClampF(resolvedStyleSize.Height.unwrapOr(finalRowSum+verticalAxisSum(c.contentBoxInset)), c.minSize.Height, c.maxSize.Height),
			c.paddingBorderSize.Height,
		)
		containerContentBox.Height = f64Max(0, containerBorderBox.Height-verticalAxisSum(c.contentBoxInset))
	}

	if inputs.runMode == runModeComputeSize {
		return outputFromOuterSize(containerBorderBox)
	}

	// 8. Track Alignment.
	c.frame = newBoxFrame(containerBorderBox, c.border, scrollbarInset(c.scrollbarGutter, c.direction), c.padding)
	alignTracks(
		containerContentBox.Width,
		horizontalAxisSum(c.contentBoxInset),
		columnFill,
		&c.frame.x,
		columns,
		c.justifyContent,
		c.direction.isRTL(),
	)
	alignTracks(
		containerContentBox.Height,
		verticalAxisSum(c.contentBoxInset),
		rowFill,
		&c.frame.y,
		rows,
		c.alignContent,
		false,
	)

	// 9. Size, Align, and Position Grid Items.
	// Only the first row's baseline group can affect a summary. Use the
	// actual areas for those queries as well as for final child layouts.
	var gridFFPtr *gridFeedForwardCtx
	if gridFF.valid && inputs.runMode == runModePerformLayout {
		gridFF.columns = columns
		gridFF.rows = rows
		gridFF.softColumns = newGridSoftAxis(columns, gridFF.innerFF.x, gridFF.justifyContent, colAutoReps > 0, effScale)
		gridFF.softRows = newGridSoftAxis(rows, gridFF.innerFF.y, gridFF.alignContent, rowAutoReps > 0, effScale)
		gridFFPtr = &gridFF
	}
	baselineItem := gridBaselineItem(items)
	var baselineY, baseline float64
	var itemOverflowRect Rect[float64]
	for idx := range items {
		it := &items[idx]
		if inputs.runMode == runModeBaseline && it != baselineItem &&
			(it.rowIndexes.start != baselineItem.rowIndexes.start || !it.participatesInBaselineAlignment()) {
			continue
		}
		var left, right float64
		if c.direction.isRTL() {
			left = columns[int(it.columnIndexes.end)-1].offset
			right = columns[int(it.columnIndexes.start)].offset
		} else {
			left = columns[int(it.columnIndexes.start)+1].offset
			right = columns[int(it.columnIndexes.end)].offset
		}
		gridArea := Rect[float64]{
			Top:    rows[int(it.rowIndexes.start)+1].offset,
			Bottom: rows[int(it.rowIndexes.end)].offset,
			Left:   left,
			Right:  right,
		}
		box, base := t.alignAndPositionItem(inputs.runMode, it, uint32(idx), gridArea, &c, gridFFPtr)
		if it == baselineItem {
			baselineY, baseline = box.location.Y, base
		}
		if it.participatesInBaselineAlignment() {
			it.marginBoxBaseline = base + box.margin.Top
			if inputs.runMode == runModePerformLayout {
				t.gridPending = append(t.gridPending, box)
			}
		} else if inputs.runMode == runModePerformLayout {
			itemOverflowRect = rectUnion(itemOverflowRect, t.placeGridItem(it, &box, &c, rows))
		}
	}
	// The final shim moves each box once, without reducing the area used
	// to measure it or re-entering its subtree. Recursive layouts may have
	// grown gridPending, so take the slice only after all children return.
	if len(t.gridPending) > pendingStart || inputs.runMode == runModeBaseline && baselineItem != nil && baselineItem.participatesInBaselineAlignment() {
		leaders := t.getGridItemIdxs(len(rows))
		resolveGridShims(items, leaders)
		t.putGridItemIdxs(leaders)
		pending := t.gridPending[pendingStart:]
		for i := range pending {
			box := &pending[i]
			it := &items[box.order]
			box.location.Y += it.baselineShim
			it.end.Y += it.baselineShim
			box.margin.Top += it.baselineShim
			itemOverflowRect = rectUnion(itemOverflowRect, t.placeGridItem(it, box, &c, rows))
		}
	}
	gridContainerBaseline := none
	if baselineItem != nil {
		gridContainerBaseline = some(baselineY + baselineItem.baselineShim + baseline)
	}
	if inputs.runMode == runModeBaseline {
		return outputFromSizes(containerBorderBox, Rect[float64]{}, gridContainerBaseline)
	}

	// Position hidden children and collect out-of-flow candidates.
	oofCandidates := t.getCandidates()
	order := uint32(len(items))
	inFlowIdx := 0
	for idx, child := range children {
		if inFlowIdx < len(items) && int(items[inFlowIdx].sourceOrder) == idx {
			inFlowIdx++
			continue
		}
		cs := &t.nodes[child].style
		if cs.Display == DisplayNone {
			hiddenLayout := layoutWithOrder64(order)
			t.setUnroundedLayout(child, &hiddenLayout, Point[float64]{})
			t.setPhysBorder(child, Rect[int32]{})
			t.layoutChild(runModePerformLayout, child, sizeNone, sizeNone, maxContentSize64, sizingModeInherentSize, 0)
			order++
			continue
		}
		if cs.Position == PositionAbsolute {
			itemDir := cs.Direction
			justifySelf := cs.JustifySelf.resolve(c.justifyItems).resolveSelfRelative(itemDir, c.direction, true)
			alignSelf := cs.AlignSelf.resolve(c.alignItems).resolveSelfRelative(itemDir, c.direction, false)
			area := resolveStaticPositionGridArea(
				cs,
				finalRowCounts,
				finalColCounts,
				rows,
				columns,
				c.direction,
				&c.frame,
			)
			oofCandidates = append(oofCandidates, oofCandidate{
				node:  child,
				order: order,
				staticPosition: Point[axisStaticPosition]{
					X: staticPositionFromAlignment(justifySelf, line[float64]{start: area.Left, end: area.Right}, c.direction.isRTL()),
					Y: staticPositionFromAlignment(alignSelf, line[float64]{start: area.Top, end: area.Bottom}, false),
				},
			})
			order++
		}
	}

	absInset := c.border
	if c.direction.isRTL() {
		absInset.Left += c.scrollbarGutter.X
	} else {
		absInset.Right += c.scrollbarGutter.X
	}
	absInset.Bottom += c.scrollbarGutter.Y
	oofArea := newOOFPositioningArea(sizeSub(containerBorderBox, sumAxes(absInset)), &c.frame)

	var gridInfo *gridOOFInfo
	if len(oofCandidates) > 0 {
		gridInfo = t.getGridOOFInfo()
		gridInfo.populate(finalRowCounts, rows, finalColCounts, columns, c.direction)
	}

	overflowRect := itemOverflowRect
	if c.isScrollContainer {
		endPadding := c.padding.Right
		if c.direction.isRTL() {
			endPadding = c.padding.Left
		}
		addScrollContainerEndPadding(&overflowRect, &c.frame, c.direction.isRTL(), endPadding, c.padding.Bottom)
	}

	out := outputFromSizes(containerBorderBox, overflowRect, gridContainerBaseline)
	out.oofCandidates = oofCandidates
	out.oofPositioningArea = oofArea
	out.hasOOFPositioningArea = true
	out.gridInfo = gridInfo
	return out
}

type gridPassFlags struct {
	hasPercentageCol       bool
	hasPercentageRow       bool
	hasCrossesIntrinsicCol bool
	hasCrossesIntrinsicRow bool
}

func inspectGridPassFlags(columns, rows []gridTrack, items []gridItem) gridPassFlags {
	var f gridPassFlags
	for i := range columns {
		if columns[i].usesPercentage() {
			f.hasPercentageCol = true
			break
		}
	}
	for i := range rows {
		if rows[i].usesPercentage() {
			f.hasPercentageRow = true
			break
		}
	}
	for i := range items {
		if items[i].crossesIntrinsicColumn {
			f.hasCrossesIntrinsicCol = true
		}
		if items[i].crossesIntrinsicRow {
			f.hasCrossesIntrinsicRow = true
		}
		if f.hasCrossesIntrinsicCol && f.hasCrossesIntrinsicRow {
			break
		}
	}
	return f
}

// canEarlyReturnGridComputeSize reports whether ComputeSize can return before
// finishing the second column/row sizing pass without diverging from
// PerformLayout on the requested axis.
func canEarlyReturnGridComputeSize(
	inputs layoutInput,
	outerNodeSize Size[optF64],
	flags gridPassFlags,
	needsBaselineContributions bool,
	afterRows bool,
) bool {
	if inputs.runMode != runModeComputeSize {
		return false
	}
	widthMayChange := outerNodeSize.Width.isNone() && !flags.hasPercentageCol && flags.hasCrossesIntrinsicCol
	if !afterRows {
		return inputs.axis == requestedAxisHorizontal && !widthMayChange
	}
	if needsBaselineContributions {
		return false
	}
	mayRerunCol := (outerNodeSize.Width.isNone() && flags.hasPercentageCol) || flags.hasCrossesIntrinsicCol
	heightMayChange := outerNodeSize.Height.isNone() && !flags.hasPercentageRow && mayRerunCol && flags.hasCrossesIntrinsicRow
	switch inputs.axis {
	case requestedAxisHorizontal:
		return !widthMayChange
	case requestedAxisVertical:
		return !heightMayChange
	default:
		return !widthMayChange && !heightMayChange
	}
}

func gridBaselineItem(items []gridItem) *gridItem {
	if len(items) == 0 {
		return nil
	}
	// Determine container's first baseline from the first row containing items.
	firstRow := items[0].rowIndexes.start
	for i := 1; i < len(items); i++ {
		if items[i].rowIndexes.start < firstRow {
			firstRow = items[i].rowIndexes.start
		}
	}
	var firstInRow *gridItem
	for i := range items {
		it := &items[i]
		if it.rowIndexes.start != firstRow {
			continue
		}
		if firstInRow == nil {
			firstInRow = it
		}
		if it.participatesInBaselineAlignment() {
			return it
		}
	}
	return firstInRow
}

func resolveStaticPositionGridArea(
	childStyle *Style,
	finalRowCounts, finalColCounts trackCounts,
	rows, columns []gridTrack,
	direction Direction,
	frame *boxFrame,
) Rect[float64] {
	// Auto lines are the edges of the padding box without its scrollbars.
	edgesX, edgesY := frame.x.scrollport(), frame.y.scrollport()
	colIdx := func(l optOZLine) (int, bool) {
		if !l.ok {
			return 0, false
		}
		return l.val.tryIntoTrackVecIndex(finalColCounts)
	}
	rowIdx := func(l optOZLine) (int, bool) {
		if !l.ok {
			return 0, false
		}
		return l.val.tryIntoTrackVecIndex(finalRowCounts)
	}

	cols := resolveAbsolutelyPositionedGridTracks(lineIntoOriginZero(childStyle.GridColumn, finalColCounts.explicit))
	rowLines := resolveAbsolutelyPositionedGridTracks(lineIntoOriginZero(childStyle.GridRow, finalRowCounts.explicit))

	lineAsStartEdge := func(tracks []gridTrack, index int) float64 {
		if index+1 < len(tracks) {
			return tracks[index+1].offset
		}
		return tracks[index].offset
	}
	lineAsEndEdge := func(tracks []gridTrack, index int) float64 {
		if index == 0 {
			if len(tracks) > 1 {
				return tracks[1].offset
			}
			return tracks[0].offset
		}
		return tracks[index].offset
	}
	rtlLineAsStartEdge := func(tracks []gridTrack, index int) float64 {
		if len(tracks) > index+1 {
			return tracks[index].offset
		}
		if index == 0 {
			return tracks[0].offset
		}
		return tracks[index-1].offset
	}
	rtlLineAsEndEdge := func(tracks []gridTrack, index int) float64 {
		if index == 0 {
			return tracks[0].offset
		}
		return tracks[index-1].offset
	}

	var left, right float64
	if direction.isRTL() {
		if i, ok := colIdx(cols.end); ok {
			left = rtlLineAsEndEdge(columns, i)
		} else {
			left = edgesX.start
		}
		if i, ok := colIdx(cols.start); ok {
			right = rtlLineAsStartEdge(columns, i)
		} else {
			right = edgesX.end
		}
	} else {
		if i, ok := colIdx(cols.start); ok {
			left = lineAsStartEdge(columns, i)
		} else {
			left = edgesX.start
		}
		if i, ok := colIdx(cols.end); ok {
			right = lineAsEndEdge(columns, i)
		} else {
			right = edgesX.end
		}
	}

	var top, bottom float64
	if i, ok := rowIdx(rowLines.start); ok {
		top = lineAsStartEdge(rows, i)
	} else {
		top = edgesY.start
	}
	if i, ok := rowIdx(rowLines.end); ok {
		bottom = lineAsEndEdge(rows, i)
	} else {
		bottom = edgesY.end
	}

	return Rect[float64]{Left: left, Right: right, Top: top, Bottom: bottom}
}

type trackRange struct {
	start, end int
}

type gridTracksOOFInfo struct {
	counts          trackCounts
	positions       []line[float64]
	collapsedTracks []trackRange
	emptyAxisLine   optF64
}

// populate records the tracks' edges. A track ends where the gutter after it
// starts, which is the line in-flow items use; the gutters are on both sides
// of every track, and the physically next one comes first if isReversed.
func (g *gridTracksOOFInfo) populate(counts trackCounts, tracks []gridTrack, isReversed bool) {
	next := 1
	if isReversed {
		next = -1
	}
	g.counts = counts
	g.positions = g.positions[:0]
	g.collapsedTracks = g.collapsedTracks[:0]
	for i := range tracks {
		tr := &tracks[i]
		if tr.kind != gridTrackKindTrack {
			continue
		}
		if tr.isCollapsed {
			idx := len(g.positions)
			if n := len(g.collapsedTracks); n > 0 && g.collapsedTracks[n-1].end == idx {
				g.collapsedTracks[n-1].end++
			} else {
				g.collapsedTracks = append(g.collapsedTracks, trackRange{start: idx, end: idx + 1})
			}
		}
		g.positions = append(g.positions, line[float64]{start: tr.offset, end: tracks[i+next].offset})
	}
	g.emptyAxisLine = none
	if len(g.positions) == 0 && len(tracks) > 0 {
		g.emptyAxisLine = some(tracks[0].offset)
	}
}

func (g *gridTracksOOFInfo) absoluteTrackEdge(index int, isStart, isReversed bool) float64 {
	// Find collapsed range containing index (collapsedTracks is sorted and disjoint).
	lo, hi := 0, len(g.collapsedTracks)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if g.collapsedTracks[mid].end <= index {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	tr := g.positions[index]
	if lo < len(g.collapsedTracks) {
		r := g.collapsedTracks[lo]
		if index >= r.start && index < r.end {
			if isStart {
				if r.end < len(g.positions) {
					tr = g.positions[r.end]
				}
			} else if r.start > 0 {
				tr = g.positions[r.start-1]
			}
		}
	}
	if isStart != isReversed {
		return tr.start
	}
	return tr.end
}

func (g *gridTracksOOFInfo) resolveAbsoluteGridAxis(
	placement Line[GridPlacement],
	paddingStart, paddingEnd float64,
	isReversed bool,
) line[float64] {
	minLine := -int16(g.counts.negativeImplicit)
	maxLine := int16(g.counts.explicit + g.counts.positiveImplicit)

	oz := resolveAbsolutelyPositionedGridTracks(lineIntoOriginZero(placement, g.counts.explicit))
	mapIndex := func(l optOZLine) (int, bool) {
		if !l.ok || int16(l.val) < minLine || int16(l.val) > maxLine {
			return 0, false
		}
		idx, ok := l.val.tryIntoTrackVecIndex(g.counts)
		if !ok {
			return 0, false
		}
		return idx / 2, true
	}

	var startPos float64
	if idx, ok := mapIndex(oz.start); ok {
		switch {
		case idx < len(g.positions):
			startPos = g.absoluteTrackEdge(idx, true, isReversed)
		case len(g.positions) > 0:
			last := g.positions[len(g.positions)-1]
			if isReversed {
				startPos = last.start
			} else {
				startPos = last.end
			}
		case g.emptyAxisLine.isSome():
			startPos = float64(g.emptyAxisLine)
		default:
			if isReversed {
				startPos = paddingEnd
			} else {
				startPos = paddingStart
			}
		}
	} else {
		if isReversed {
			startPos = paddingEnd
		} else {
			startPos = paddingStart
		}
	}

	var endPos float64
	if rawIdx, ok := mapIndex(oz.end); ok {
		switch {
		case rawIdx > 0 && rawIdx-1 < len(g.positions):
			endPos = g.absoluteTrackEdge(rawIdx-1, false, isReversed)
		case len(g.positions) > 0:
			first := g.positions[0]
			if isReversed {
				endPos = first.end
			} else {
				endPos = first.start
			}
		case g.emptyAxisLine.isSome():
			endPos = float64(g.emptyAxisLine)
		default:
			if isReversed {
				endPos = paddingStart
			} else {
				endPos = paddingEnd
			}
		}
	} else {
		if isReversed {
			endPos = paddingStart
		} else {
			endPos = paddingEnd
		}
	}

	if isReversed {
		return line[float64]{start: f64Min(startPos, endPos), end: startPos}
	}
	return line[float64]{start: startPos, end: f64Max(startPos, endPos)}
}

// gridOOFInfo holds transient resolved track coordinates used by the OOF pass
// to resolve grid-area containing blocks for absolutely positioned children.
type gridOOFInfo struct {
	rows, columns gridTracksOOFInfo
}

func (g *gridOOFInfo) populate(rowCounts trackCounts, rows []gridTrack, colCounts trackCounts, columns []gridTrack, direction Direction) {
	g.rows.populate(rowCounts, rows, false)
	g.columns.populate(colCounts, columns, direction.isRTL())
}

func (g *gridOOFInfo) resolveAbsoluteGridArea(
	gridRow, gridColumn Line[GridPlacement],
	direction Direction,
	paddingBox Rect[float64],
) Rect[float64] {
	cols := g.columns.resolveAbsoluteGridAxis(gridColumn, paddingBox.Left, paddingBox.Right, direction.isRTL())
	rowLines := g.rows.resolveAbsoluteGridAxis(gridRow, paddingBox.Top, paddingBox.Bottom, false)
	return Rect[float64]{Left: cols.start, Right: cols.end, Top: rowLines.start, Bottom: rowLines.end}
}
