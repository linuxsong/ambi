// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/mod.rs.

package layout

type gridContainerConstants struct {
	direction          Direction
	padding, border    Rect[float32]
	physBorder         Rect[int32]
	paddingBorderSize  Size[float32]
	minSize, maxSize   Size[optF32]
	preferredSize      Size[optF32]
	scrollbarGutter    Point[float32]
	isScrollContainer  bool
	contentBoxInset    Rect[float32]
	alignContent       AlignContent
	justifyContent     AlignContent
	alignItems         AlignItems
	justifyItems       AlignItems
	availableGridSpace Size[AvailableSpace]
	outerNodeSize      Size[optF32]
	innerMinSize       Size[optF32]
	innerMaxSize       Size[optF32]
	innerNodeSize      Size[optF32]
}

func computeGridContainerConstants(style *Style, inputs layoutInput, scale float32) gridContainerConstants {
	direction := style.Direction
	aspectRatio := style.aspectRatioOpt()
	padding := resolveRectOrZero(style.Padding, inputs.parentSize.Width)
	border, physBorder := resolveBorder(style.Border, inputs.parentSize.Width, scale)
	paddingBorder := rectAdd(padding, border)
	paddingBorderSize := sumAxes(paddingBorder)
	var boxSizingAdjustment Size[float32]
	if style.BoxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSize
	}

	minSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MinSize, inputs.parentSize), aspectRatio), optSize(boxSizingAdjustment))
	maxSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MaxSize, inputs.parentSize), aspectRatio), optSize(boxSizingAdjustment))
	preferredSize := sizeNone
	if inputs.sizingMode == sizingModeInherentSize {
		preferredSize = sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.Size, inputs.parentSize), aspectRatio), optSize(boxSizingAdjustment))
	}

	var scrollbarGutter Point[float32]
	if style.Overflow.Y == OverflowScroll {
		scrollbarGutter.X = style.ScrollbarWidth
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarGutter.Y = style.ScrollbarWidth
	}
	isScrollContainer := style.Overflow.X.isScrollContainer() || style.Overflow.Y.isScrollContainer()

	contentBoxInset := paddingBorder
	contentBoxInset.Bottom += scrollbarGutter.Y
	if direction.isRTL() {
		contentBoxInset.Left += scrollbarGutter.X
	} else {
		contentBoxInset.Right += scrollbarGutter.X
	}

	alignContent := style.AlignContent
	if alignContent.keyword() == AlignContentNormal {
		alignContent = AlignContentStretch
	}
	justifyContent := style.JustifyContent
	if justifyContent.keyword() == AlignContentNormal {
		justifyContent = AlignContentStretch
	}

	resolved := sizeOr(inputs.knownDimensions, preferredSize)
	constrainedAvail := Size[AvailableSpace]{
		Width:  inputs.availableSpace.Width.maybeSet(resolved.Width).maybeClamp(minSize.Width, maxSize.Width).maybeMaxF(paddingBorderSize.Width),
		Height: inputs.availableSpace.Height.maybeSet(resolved.Height).maybeClamp(minSize.Height, maxSize.Height).maybeMaxF(paddingBorderSize.Height),
	}
	availGridSpace := Size[AvailableSpace]{
		Width:  constrainedAvail.Width.mapDefinite(func(v float32) float32 { return v - horizontalAxisSum(contentBoxInset) }),
		Height: constrainedAvail.Height.mapDefinite(func(v float32) float32 { return v - verticalAxisSum(contentBoxInset) }),
	}

	outerNodeSize := sizeMaybeMax(sizeMaybeClamp(resolved, minSize, maxSize), optSize(paddingBorderSize))
	contentInsetSum := sumAxes(contentBoxInset)
	innerMinSize := sizeMaybeSub(minSize, optSize(contentInsetSum))
	innerMaxSize := sizeMaybeSub(maxSize, optSize(contentInsetSum))
	innerNodeSize := Size[optF32]{
		Width:  outerNodeSize.Width.maybeSub(some(contentInsetSum.Width)),
		Height: outerNodeSize.Height.maybeSub(some(contentInsetSum.Height)),
	}

	return gridContainerConstants{
		direction:          direction,
		padding:            padding,
		border:             border,
		physBorder:         physBorder,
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
	c := computeGridContainerConstants(style, inputs, t.activeRoundingScale)

	if inputs.runMode == runModeComputeSize {
		if c.outerNodeSize.Width.isSome() && c.outerNodeSize.Height.isSome() {
			return outputFromOuterSize(Size[float32]{
				Width:  float32(c.outerNodeSize.Width),
				Height: float32(c.outerNodeSize.Height),
			})
		}
		if inputs.axis == requestedAxisHorizontal && c.outerNodeSize.Width.isSome() {
			return outputFromOuterSize(Size[float32]{Width: float32(c.outerNodeSize.Width)})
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

	strategyFor := func(sz optF32) autoRepeatStrategy {
		if sz.isSome() {
			return autoRepeatMaxDoNotOverflow
		}
		return autoRepeatMinDoOverflow
	}
	colAutoReps, explicitColCount := computeExplicitGridSizeInAxis(style, autoFitSize.Width, strategyFor(c.outerNodeSize.Width.or(c.maxSize.Width)), absoluteAxisHorizontal)
	rowAutoReps, explicitRowCount := computeExplicitGridSizeInAxis(style, autoFitSize.Height, strategyFor(c.outerNodeSize.Height.or(c.maxSize.Height)), absoluteAxisVertical)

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

	colClosedFr, colFreeFactorSum := t.trackSizingAlgorithm(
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
		func(tr *gridTrack, parentSize optF32) optF32 {
			return tr.maxTrackSizingFunction.definiteValue(parentSize)
		},
		false,
	)

	var initialColumnSum float32
	for i := range columns {
		initialColumnSum += columns[i].baseSize
	}
	resolvedStyleSize := sizeOr(inputs.knownDimensions, c.preferredSize)
	borderWidth := func(sum float32) float32 {
		return f32Max(maybeClampF(resolvedStyleSize.Width.unwrapOr(sum+horizontalAxisSum(c.contentBoxInset)), c.minSize.Width, c.maxSize.Width), c.paddingBorderSize.Width)
	}
	width := borderWidth(initialColumnSum)
	if canEarlyReturnGridComputeSize(inputs, c.outerNodeSize, flags, needsBaselineContributions, false) {
		return outputFromOuterSize(Size[float32]{Width: width})
	}

	// Distributed gaps use the clamped inner width, including a minimum
	// wider than the sum of the tracks, even on the first row pass.
	innerNodeSize := c.innerNodeSize
	innerNodeSize.Width = some(f32Max(0, width-horizontalAxisSum(c.contentBoxInset)))
	for i := range items {
		items[i].hasGridAreaSizeCache = false
	}

	rowClosedFr, rowFreeFactorSum := t.trackSizingAlgorithm(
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
		func(tr *gridTrack, _ optF32) optF32 { return some(tr.baseSize) },
		needsBaselineContributions,
	)

	var initialRowSum float32
	for i := range rows {
		initialRowSum += rows[i].baseSize
	}

	containerBorderBox := Size[float32]{
		Width: width,
		Height: f32Max(
			maybeClampF(resolvedStyleSize.Height.unwrapOr(initialRowSum+verticalAxisSum(c.contentBoxInset)), c.minSize.Height, c.maxSize.Height),
			c.paddingBorderSize.Height,
		),
	}
	containerContentBox := Size[float32]{
		Width:  float32(innerNodeSize.Width),
		Height: f32Max(0, containerBorderBox.Height-verticalAxisSum(c.contentBoxInset)),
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
			area := it.gridAreaSize(abstractAxisInline, columns, rows, innerNodeSize, func(tr *gridTrack, _ optF32) optF32 { return some(tr.baseSize) })
			avail := Size[optF32]{Width: none, Height: area.Height}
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
		colClosedFr, colFreeFactorSum = t.trackSizingAlgorithm(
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
			func(tr *gridTrack, _ optF32) optF32 { return some(tr.baseSize) },
			false,
		)
		// Account for the new distributed gutter as well as the column
		// widths before asking for intrinsic baseline contributions again.
		if intrinsicColChanged && !flags.hasPercentageCol {
			var finalColSum float32
			for i := range columns {
				finalColSum += columns[i].baseSize
			}
			containerBorderBox.Width = borderWidth(finalColSum)
			containerContentBox.Width = f32Max(0, containerBorderBox.Width-horizontalAxisSum(c.contentBoxInset))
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
				area := it.gridAreaSize(abstractAxisBlock, rows, columns, innerNodeSize, func(tr *gridTrack, _ optF32) optF32 { return some(tr.baseSize) })
				avail := Size[optF32]{Width: area.Width, Height: none}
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
		rowClosedFr, rowFreeFactorSum = t.trackSizingAlgorithm(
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
			func(tr *gridTrack, _ optF32) optF32 { return some(tr.baseSize) },
			needsBaselineContributions,
		)
	}

	if intrinsicRowChanged && !flags.hasPercentageRow {
		var finalRowSum float32
		for i := range rows {
			finalRowSum += rows[i].baseSize
		}
		containerBorderBox.Height = f32Max(
			maybeClampF(resolvedStyleSize.Height.unwrapOr(finalRowSum+verticalAxisSum(c.contentBoxInset)), c.minSize.Height, c.maxSize.Height),
			c.paddingBorderSize.Height,
		)
		containerContentBox.Height = f32Max(0, containerBorderBox.Height-verticalAxisSum(c.contentBoxInset))
	}

	if inputs.runMode == runModeComputeSize {
		return outputFromOuterSize(containerBorderBox)
	}

	// 8. Track Alignment.
	inlineWithoutScrollbar := f32Max(containerBorderBox.Width-c.paddingBorderSize.Width, 0)
	inlineScrollbarForAlign := f32Min(c.scrollbarGutter.X, inlineWithoutScrollbar)
	colPadding := line[float32]{start: c.padding.Left, end: c.padding.Right}
	if c.direction.isRTL() {
		colPadding.start += inlineScrollbarForAlign
	} else {
		colPadding.end += inlineScrollbarForAlign
	}
	colFree, colEmptyOff, colNumTracks, colEffAlign := alignTracks(
		containerContentBox.Width,
		colPadding,
		line[float32]{start: c.border.Left, end: c.border.Right},
		columns,
		c.justifyContent,
		c.direction.isRTL(),
	)
	rowFree, rowEmptyOff, rowNumTracks, rowEffAlign := alignTracks(
		containerContentBox.Height,
		line[float32]{start: c.padding.Top, end: c.padding.Bottom},
		line[float32]{start: c.border.Top, end: c.border.Bottom},
		rows,
		c.alignContent,
		false,
	)

	// 9. Size, Align, and Position Grid Items.
	// Only the first row's baseline group can affect a summary. Use the
	// actual areas for those queries as well as for final child layouts.
	baselineItem := gridBaselineItem(items)
	var baselineY, baseline float32
	var itemOverflowRect Rect[float32]
	physItemStart := len(t.physGridItemScratch)
	defer func() {
		t.physGridItemScratch = t.physGridItemScratch[:physItemStart]
	}()
	recordGridItem := func(it *gridItem, gridArea Rect[float32], shim float32) {
		if !t.shouldRecordPhysPlan() {
			return
		}
		st := &t.nodes[it.node].style
		areaW := gridArea.Right - gridArea.Left
		areaH := gridArea.Bottom - gridArea.Top
		relH := relativeOffset(st.Position, line[optF32]{
			start: st.Inset.Left.resolveToOption(areaW),
			end:   st.Inset.Right.resolveToOption(areaW),
		}, c.direction)
		relV := relativeOffset(st.Position, line[optF32]{
			start: st.Inset.Top.resolveToOption(areaH),
			end:   st.Inset.Bottom.resolveToOption(areaH),
		}, DirectionLTR)
		t.physGridItemScratch = append(t.physGridItemScratch, physGridItemPlan{
			node:         it.node,
			padding:      it.physPadding,
			physBorder:   it.physBorder,
			margin:       it.physMarginOpt,
			colIndexes:   it.columnIndexes,
			rowIndexes:   it.rowIndexes,
			horizAlign:   it.physHorizAlign,
			vertAlign:    it.physVertAlign,
			widthDec:     it.physWidthDec,
			heightDec:    it.physHeightDec,
			stretchX:     it.physStretchX,
			stretchY:     it.physStretchY,
			baselineShim: shim,
			relInset:     Point[float32]{X: relH, Y: relV},
		})
	}
	for idx := range items {
		it := &items[idx]
		if inputs.runMode == runModeBaseline && it != baselineItem &&
			(it.rowIndexes.start != baselineItem.rowIndexes.start || !it.participatesInBaselineAlignment()) {
			continue
		}
		var left, right float32
		if c.direction.isRTL() {
			left = columns[int(it.columnIndexes.end)-1].offset
			right = columns[int(it.columnIndexes.start)].offset
		} else {
			left = columns[int(it.columnIndexes.start)+1].offset
			right = columns[int(it.columnIndexes.end)].offset
		}
		gridArea := Rect[float32]{
			Top:    rows[int(it.rowIndexes.start)+1].offset,
			Bottom: rows[int(it.rowIndexes.end)].offset,
			Left:   left,
			Right:  right,
		}
		box, base := t.alignAndPositionItem(inputs.runMode, it, uint32(idx), gridArea, c.direction)
		if it == baselineItem {
			baselineY, baseline = box.location.Y, base
		}
		if it.participatesInBaselineAlignment() {
			it.marginBoxBaseline = base + box.margin.Top
			if inputs.runMode == runModePerformLayout {
				t.gridPending = append(t.gridPending, box)
			}
		} else if inputs.runMode == runModePerformLayout {
			itemOverflowRect = rectUnion(itemOverflowRect, t.placeGridItem(it, box, &c, containerBorderBox.Width, rows))
			recordGridItem(it, gridArea, 0)
		}
	}
	// The final shim moves each box once, without reducing the area used
	// to measure it or re-entering its subtree. Recursive layouts may have
	// grown gridPending, so take the slice only after all children return.
	if len(t.gridPending) > pendingStart || inputs.runMode == runModeBaseline && baselineItem != nil && baselineItem.participatesInBaselineAlignment() {
		leaders := t.getGridItemIdxs(len(rows))
		resolveGridShims(items, leaders)
		t.putGridItemIdxs(leaders)
		for _, box := range t.gridPending[pendingStart:] {
			it := &items[box.order]
			box.location.Y += it.baselineShim
			box.margin.Top += it.baselineShim
			itemOverflowRect = rectUnion(itemOverflowRect, t.placeGridItem(it, box, &c, containerBorderBox.Width, rows))
			var left, right float32
			if c.direction.isRTL() {
				left = columns[int(it.columnIndexes.end)-1].offset
				right = columns[int(it.columnIndexes.start)].offset
			} else {
				left = columns[int(it.columnIndexes.start)+1].offset
				right = columns[int(it.columnIndexes.end)].offset
			}
			gridArea := Rect[float32]{
				Top:    rows[int(it.rowIndexes.start)+1].offset,
				Bottom: rows[int(it.rowIndexes.end)].offset,
				Left:   left,
				Right:  right,
			}
			recordGridItem(it, gridArea, it.baselineShim)
		}
	}
	gridContainerBaseline := none
	if baselineItem != nil {
		gridContainerBaseline = some(baselineY + baselineItem.baselineShim + baseline)
	}
	if inputs.runMode == runModeBaseline {
		return outputFromSizes(containerBorderBox, Rect[float32]{}, gridContainerBaseline)
	}
	if t.shouldRecordPhysPlan() {
		colAxis := physGridAxisPlan{
			align:           colEffAlign,
			freeSpace:       colFree,
			emptyOffset:     colEmptyOff,
			numNonCollapsed: colNumTracks,
			closedFr:        colClosedFr,
			freeFactorSum:   colFreeFactorSum,
		}
		rowAxis := physGridAxisPlan{
			align:           rowEffAlign,
			freeSpace:       rowFree,
			emptyOffset:     rowEmptyOff,
			numNonCollapsed: rowNumTracks,
			closedFr:        rowClosedFr,
			freeFactorSum:   rowFreeFactorSum,
		}
		pbFloorW := f32BitEq(containerBorderBox.Width, c.paddingBorderSize.Width) &&
			maybeClampF(resolvedStyleSize.Width.unwrapOr(initialColumnSum+horizontalAxisSum(c.contentBoxInset)), c.minSize.Width, c.maxSize.Width) < c.paddingBorderSize.Width
		pbFloorH := f32BitEq(containerBorderBox.Height, c.paddingBorderSize.Height) &&
			maybeClampF(resolvedStyleSize.Height.unwrapOr(initialRowSum+verticalAxisSum(c.contentBoxInset)), c.minSize.Height, c.maxSize.Height) < c.paddingBorderSize.Height
		if intrinsicColChanged && !flags.hasPercentageCol {
			var finalColSum float32
			for i := range columns {
				finalColSum += columns[i].baseSize
			}
			pbFloorW = f32BitEq(containerBorderBox.Width, c.paddingBorderSize.Width) &&
				maybeClampF(resolvedStyleSize.Width.unwrapOr(finalColSum+horizontalAxisSum(c.contentBoxInset)), c.minSize.Width, c.maxSize.Width) < c.paddingBorderSize.Width
		}
		if intrinsicRowChanged && !flags.hasPercentageRow {
			var finalRowSum float32
			for i := range rows {
				finalRowSum += rows[i].baseSize
			}
			pbFloorH = f32BitEq(containerBorderBox.Height, c.paddingBorderSize.Height) &&
				maybeClampF(resolvedStyleSize.Height.unwrapOr(finalRowSum+verticalAxisSum(c.contentBoxInset)), c.minSize.Height, c.maxSize.Height) < c.paddingBorderSize.Height
		}
		t.stageGridPhysPlan(node, &c, containerBorderBox, columns, rows, colAxis, rowAxis, t.physGridItemScratch[physItemStart:], pbFloorW, pbFloorH)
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
			t.setUnroundedLayout(child, layoutWithOrder(order))
			t.setPhysBorder(child, Rect[int32]{})
			t.layoutChild(runModePerformLayout, child, sizeNone, sizeNone, maxContentSize, sizingModeInherentSize)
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
				c.border,
				c.scrollbarGutter,
				containerBorderBox,
			)
			oofCandidates = append(oofCandidates, oofCandidate{
				node:  child,
				order: order,
				staticPosition: Point[axisStaticPosition]{
					X: staticPositionFromAlignment(justifySelf, line[float32]{start: area.Left, end: area.Right}, c.direction.isRTL()),
					Y: staticPositionFromAlignment(alignSelf, line[float32]{start: area.Top, end: area.Bottom}, false),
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
	oofArea := oofPositioningArea{
		size:   sizeSub(containerBorderBox, sumAxes(absInset)),
		offset: Point[float32]{X: absInset.Left, Y: absInset.Top},
	}

	var gridInfo *gridOOFInfo
	if len(oofCandidates) > 0 {
		gridInfo = t.getGridOOFInfo()
		gridInfo.populate(finalRowCounts, rows, finalColCounts, columns)
	}

	overflowRect := itemOverflowRect
	if c.isScrollContainer {
		if c.direction.isRTL() {
			overflowRect.Right += c.padding.Left
		} else {
			overflowRect.Right += c.padding.Right
		}
		overflowRect.Bottom += c.padding.Bottom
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
	outerNodeSize Size[optF32],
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
	border Rect[float32],
	scrollbarGutter Point[float32],
	containerBorderBox Size[float32],
) Rect[float32] {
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

	lineAsStartEdge := func(tracks []gridTrack, index int) float32 {
		if index+1 < len(tracks) {
			return tracks[index+1].offset
		}
		return tracks[index].offset
	}
	lineAsEndEdge := func(tracks []gridTrack, index int) float32 {
		if index == 0 {
			if len(tracks) > 1 {
				return tracks[1].offset
			}
			return tracks[0].offset
		}
		return tracks[index].offset
	}
	rtlLineAsStartEdge := func(tracks []gridTrack, index int) float32 {
		if len(tracks) > index+1 {
			return tracks[index].offset
		}
		if index == 0 {
			return tracks[0].offset
		}
		return tracks[index-1].offset
	}
	rtlLineAsEndEdge := func(tracks []gridTrack, index int) float32 {
		if index == 0 {
			return tracks[0].offset
		}
		return tracks[index-1].offset
	}

	var left, right float32
	if direction.isRTL() {
		if i, ok := colIdx(cols.end); ok {
			left = rtlLineAsEndEdge(columns, i)
		} else {
			left = border.Left + scrollbarGutter.X
		}
		if i, ok := colIdx(cols.start); ok {
			right = rtlLineAsStartEdge(columns, i)
		} else {
			right = containerBorderBox.Width - border.Right
		}
	} else {
		if i, ok := colIdx(cols.start); ok {
			left = lineAsStartEdge(columns, i)
		} else {
			left = border.Left
		}
		if i, ok := colIdx(cols.end); ok {
			right = lineAsEndEdge(columns, i)
		} else {
			right = containerBorderBox.Width - border.Right - scrollbarGutter.X
		}
	}

	var top, bottom float32
	if i, ok := rowIdx(rowLines.start); ok {
		top = lineAsStartEdge(rows, i)
	} else {
		top = border.Top
	}
	if i, ok := rowIdx(rowLines.end); ok {
		bottom = lineAsEndEdge(rows, i)
	} else {
		bottom = containerBorderBox.Height - border.Bottom - scrollbarGutter.Y
	}

	return Rect[float32]{Left: left, Right: right, Top: top, Bottom: bottom}
}

type trackRange struct {
	start, end int
}

type gridTracksOOFInfo struct {
	counts          trackCounts
	positions       []line[float32]
	collapsedTracks []trackRange
	emptyAxisLine   optF32
}

func (g *gridTracksOOFInfo) populate(counts trackCounts, tracks []gridTrack) {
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
		g.positions = append(g.positions, line[float32]{start: tr.offset, end: tr.offset + tr.baseSize})
	}
	g.emptyAxisLine = none
	if len(g.positions) == 0 && len(tracks) > 0 {
		g.emptyAxisLine = some(tracks[0].offset)
	}
}

func (g *gridTracksOOFInfo) resolveTrackEdgeRef(index int, isStart, isReversed bool) (int, bool) {
	lo, hi := 0, len(g.collapsedTracks)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if g.collapsedTracks[mid].end <= index {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	resolved := index
	if lo < len(g.collapsedTracks) {
		r := g.collapsedTracks[lo]
		if index >= r.start && index < r.end {
			if isStart {
				if r.end < len(g.positions) {
					resolved = r.end
				}
			} else if r.start > 0 {
				resolved = r.start - 1
			}
		}
	}
	useEnd := !(isStart != isReversed)
	return resolved, useEnd
}

func (g *gridTracksOOFInfo) absoluteTrackEdge(index int, isStart, isReversed bool) float32 {
	resolved, useEnd := g.resolveTrackEdgeRef(index, isStart, isReversed)
	tr := g.positions[resolved]
	if useEnd {
		return tr.end
	}
	return tr.start
}

func (g *gridTracksOOFInfo) mapAbsoluteLineIndex(l optOZLine) (int, bool) {
	minLine := -int16(g.counts.negativeImplicit)
	maxLine := int16(g.counts.explicit + g.counts.positiveImplicit)
	if !l.ok || int16(l.val) < minLine || int16(l.val) > maxLine {
		return 0, false
	}
	idx, ok := l.val.tryIntoTrackVecIndex(g.counts)
	if !ok {
		return 0, false
	}
	return idx / 2, true
}

func (g *gridTracksOOFInfo) resolveAbsoluteGridAxisRefs(placement Line[GridPlacement], isReversed bool) [2]gridOOFLineRef {
	oz := resolveAbsolutelyPositionedGridTracks(lineIntoOriginZero(placement, g.counts.explicit))

	var startRef gridOOFLineRef
	if idx, ok := g.mapAbsoluteLineIndex(oz.start); ok {
		switch {
		case idx < len(g.positions):
			res, useEnd := g.resolveTrackEdgeRef(idx, true, isReversed)
			startRef = gridOOFLineRef{fromTrack: true, trackIdx: int32(2*res + 1), useEnd: useEnd}
		case len(g.positions) > 0:
			last := len(g.positions) - 1
			startRef = gridOOFLineRef{fromTrack: true, trackIdx: int32(2*last + 1), useEnd: !isReversed}
		case g.emptyAxisLine.isSome():
			startRef = gridOOFLineRef{fromTrack: true, trackIdx: 0, useEnd: false}
		default:
			startRef = gridOOFLineRef{fbEnd: isReversed}
		}
	} else {
		startRef = gridOOFLineRef{fbEnd: isReversed}
	}

	var endRef gridOOFLineRef
	if rawIdx, ok := g.mapAbsoluteLineIndex(oz.end); ok {
		switch {
		case rawIdx > 0 && rawIdx-1 < len(g.positions):
			res, useEnd := g.resolveTrackEdgeRef(rawIdx-1, false, isReversed)
			endRef = gridOOFLineRef{fromTrack: true, trackIdx: int32(2*res + 1), useEnd: useEnd}
		case len(g.positions) > 0:
			endRef = gridOOFLineRef{fromTrack: true, trackIdx: 1, useEnd: isReversed}
		case g.emptyAxisLine.isSome():
			endRef = gridOOFLineRef{fromTrack: true, trackIdx: 0, useEnd: false}
		default:
			endRef = gridOOFLineRef{fbEnd: !isReversed}
		}
	} else {
		endRef = gridOOFLineRef{fbEnd: !isReversed}
	}

	if isReversed {
		// In RTL, logical start is the physical right edge (startRef);
		// physical left edge is min(startRef, endRef).
		return [2]gridOOFLineRef{endRef, startRef}
	}
	return [2]gridOOFLineRef{startRef, endRef}
}

func (g *gridTracksOOFInfo) resolveAbsoluteGridAxis(
	placement Line[GridPlacement],
	paddingStart, paddingEnd float32,
	isReversed bool,
) line[float32] {
	oz := resolveAbsolutelyPositionedGridTracks(lineIntoOriginZero(placement, g.counts.explicit))

	var startPos float32
	if idx, ok := g.mapAbsoluteLineIndex(oz.start); ok {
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
			startPos = float32(g.emptyAxisLine)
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

	var endPos float32
	if rawIdx, ok := g.mapAbsoluteLineIndex(oz.end); ok {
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
			endPos = float32(g.emptyAxisLine)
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
		return line[float32]{start: f32Min(startPos, endPos), end: startPos}
	}
	return line[float32]{start: startPos, end: f32Max(startPos, endPos)}
}

// gridOOFInfo holds transient resolved track coordinates used by the OOF pass
// to resolve grid-area containing blocks for absolutely positioned children.
type gridOOFInfo struct {
	rows, columns gridTracksOOFInfo
}

func (g *gridOOFInfo) populate(rowCounts trackCounts, rows []gridTrack, colCounts trackCounts, columns []gridTrack) {
	g.rows.populate(rowCounts, rows)
	g.columns.populate(colCounts, columns)
}

func (g *gridOOFInfo) resolveAbsoluteGridArea(
	gridRow, gridColumn Line[GridPlacement],
	direction Direction,
	paddingBox Rect[float32],
) Rect[float32] {
	cols := g.columns.resolveAbsoluteGridAxis(gridColumn, paddingBox.Left, paddingBox.Right, direction.isRTL())
	rowLines := g.rows.resolveAbsoluteGridAxis(gridRow, paddingBox.Top, paddingBox.Bottom, false)
	return Rect[float32]{Left: cols.start, Right: cols.end, Top: rowLines.start, Bottom: rowLines.end}
}
