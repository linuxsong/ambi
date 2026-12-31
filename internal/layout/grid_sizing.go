// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/track_sizing.rs.

package layout

import (
	"cmp"
	"math"
	"slices"
)

type intrinsicContributionType uint8

const (
	intrinsicContributionMinimum intrinsicContributionType = iota
	intrinsicContributionMaximum
)

type itemBatcher struct {
	axis          abstractAxis
	indexOffset   int
	currentSpan   uint16
	currentIsFlex bool
}

func newItemBatcher(axis abstractAxis) itemBatcher {
	return itemBatcher{axis: axis, currentSpan: 1}
}

func (b *itemBatcher) next(itemIdxs []int, items []gridItem) ([]int, bool, bool) {
	if b.currentIsFlex || b.indexOffset >= len(itemIdxs) {
		return nil, false, false
	}
	first := &items[itemIdxs[b.indexOffset]]
	b.currentSpan = first.span(b.axis)
	b.currentIsFlex = first.crossesFlexibleTrack(b.axis)

	var nextOffset int
	if b.currentIsFlex {
		nextOffset = len(itemIdxs)
	} else {
		nextOffset = len(itemIdxs)
		for i := b.indexOffset; i < len(itemIdxs); i++ {
			it := &items[itemIdxs[i]]
			if it.crossesFlexibleTrack(b.axis) || it.span(b.axis) > b.currentSpan {
				nextOffset = i
				break
			}
		}
	}
	batch := itemIdxs[b.indexOffset:nextOffset]
	b.indexOffset = nextOffset
	return batch, b.currentIsFlex, true
}

type trackEstimateMode uint8

const (
	trackEstimateMaxDefinite trackEstimateMode = iota
	trackEstimateBaseSize
)

func (m trackEstimateMode) estimate(tr *gridTrack, parentSize optF64, effScale float64) optF64 {
	if m == trackEstimateBaseSize {
		return some(tr.baseSize)
	}
	return tr.maxTrackSizingFunction.definiteValue(parentSize, effScale)
}

type intrinsicSizeMeasurer struct {
	tree            *Tree
	otherAxisTracks []gridTrack
	estimateMode    trackEstimateMode
	axis            abstractAxis
	innerNodeSize   Size[optF64]
}

func (m *intrinsicSizeMeasurer) gridAreaSize(item *gridItem, axisTracks []gridTrack) Size[optF64] {
	return item.gridAreaSizeCached(m.axis, axisTracks, m.otherAxisTracks, m.innerNodeSize, m.estimateMode, m.tree.effScale())
}

func (m *intrinsicSizeMeasurer) minContentContribution(item *gridItem, axisTracks []gridTrack) float64 {
	area := m.gridAreaSize(item, axisTracks)
	avail := area.withAbstract(m.axis, none)
	margins := item.marginsAxisSumsWithBaselineShims(avail.Width, m.tree.effScale())
	return item.minContentContributionCached(m.axis, m.tree, area, avail) + margins.getAbstract(m.axis)
}

func (m *intrinsicSizeMeasurer) maxContentContribution(item *gridItem, axisTracks []gridTrack) float64 {
	area := m.gridAreaSize(item, axisTracks)
	avail := area.withAbstract(m.axis, none)
	margins := item.marginsAxisSumsWithBaselineShims(avail.Width, m.tree.effScale())
	return item.maxContentContributionCached(m.axis, m.tree, area, avail) + margins.getAbstract(m.axis)
}

func (m *intrinsicSizeMeasurer) minimumContribution(item *gridItem, axisTracks []gridTrack) float64 {
	area := m.gridAreaSize(item, axisTracks)
	avail := area.withAbstract(m.axis, none)
	margins := item.marginsAxisSumsWithBaselineShims(avail.Width, m.tree.effScale())
	return item.minimumContributionCached(m.tree, m.axis, axisTracks, area, m.innerNodeSize) + margins.getAbstract(m.axis)
}

func computeAlignmentGutterAdjustment(
	alignment AlignContent,
	axisInnerNodeSize optF64,
	estimateMode trackEstimateMode,
	effScale float64,
	tracks []gridTrack,
) float64 {
	if len(tracks) <= 1 {
		return 0
	}

	var outerWeight, innerWeight int
	switch alignment.keyword() {
	case AlignContentStart, AlignContentFlexStart, AlignContentEnd, AlignContentFlexEnd, AlignContentCenter:
		outerWeight, innerWeight = 1, 0
	case AlignContentNormal, AlignContentStretch:
		outerWeight, innerWeight = 0, 0
	case AlignContentSpaceBetween:
		outerWeight, innerWeight = 0, 1
	case AlignContentSpaceAround:
		outerWeight, innerWeight = 1, 2
	case AlignContentSpaceEvenly:
		outerWeight, innerWeight = 1, 1
	}

	if innerWeight == 0 || axisInnerNodeSize.isNone() {
		return 0
	}

	innerSz := float64(axisInnerNodeSize)
	var trackSizeSum float64
	count := 0
	allDefinite := true
	for i := range tracks {
		if i%2 == 1 && !tracks[i].isCollapsed {
			count++
		}
		est := estimateMode.estimate(&tracks[i], some(innerSz), effScale)
		if est.isNone() {
			allDefinite = false
			break
		}
		trackSizeSum += float64(est)
	}
	var freeSpace float64
	if allDefinite {
		freeSpace = f64Max(0, innerSz-trackSizeSum)
	}
	if count < 2 {
		return 0
	}
	weightedTrackCount := (count-1)*innerWeight + 2*outerWeight
	return (freeSpace / float64(weightedTrackCount)) * float64(innerWeight)
}

func resolveItemTrackIndexes(items []gridItem, columnCounts, rowCounts trackCounts) {
	for i := range items {
		it := &items[i]
		it.columnIndexes = line[uint16]{
			start: uint16(it.column.start.intoTrackVecIndex(columnCounts)),
			end:   uint16(it.column.end.intoTrackVecIndex(columnCounts)),
		}
		it.rowIndexes = line[uint16]{
			start: uint16(it.row.start.intoTrackVecIndex(rowCounts)),
			end:   uint16(it.row.end.intoTrackVecIndex(rowCounts)),
		}
	}
}

func determineIfItemCrossesFlexibleOrIntrinsicTracks(items []gridItem, columns, rows []gridTrack) {
	for i := range items {
		it := &items[i]
		cLo, cHi := it.trackRangeExcludingLines(abstractAxisInline)
		for idx := cLo; idx < cHi; idx++ {
			if columns[idx].isFlexible() {
				it.crossesFlexibleColumn = true
			}
			if columns[idx].hasIntrinsicSizingFunction() {
				it.crossesIntrinsicColumn = true
			}
		}
		rLo, rHi := it.trackRangeExcludingLines(abstractAxisBlock)
		for idx := rLo; idx < rHi; idx++ {
			if rows[idx].isFlexible() {
				it.crossesFlexibleRow = true
			}
			if rows[idx].hasIntrinsicSizingFunction() {
				it.crossesIntrinsicRow = true
			}
		}
	}
}

func (t *Tree) trackSizingAlgorithm(
	axis abstractAxis,
	axisMinSize, axisMaxSize optF64,
	axisAlignment, otherAxisAlignment AlignContent,
	availableGridSpace Size[availableSpace64],
	innerNodeSize Size[optF64],
	axisTracks, otherAxisTracks []gridTrack,
	items []gridItem,
	estimateMode trackEstimateMode,
	hasBaselineAlignedItem bool,
	axisDefinite bool,
) {
	effScale := t.effScale()
	for i := range axisTracks {
		axisTracks[i].expandedFrFixed = false
		axisTracks[i].stretchedSingleAuto = false
	}

	percentageBasis := innerNodeSize.getAbstract(axis).or(axisMinSize)
	initializeTrackSizes(axisTracks, percentageBasis, effScale)

	axisInnerNodeSize := innerNodeSize.getAbstract(axis)
	for i := range axisTracks {
		axisTracks[i].resolveFitContentLimit(axisInnerNodeSize, effScale)
	}

	allFixedFinal := true
	for i := range axisTracks {
		tr := &axisTracks[i]
		if tr.baseSize != tr.growthLimit || tr.minTrackSizingFunction.definiteValue(percentageBasis, effScale).isNone() {
			allFixedFinal = false
			break
		}
	}
	if allFixedFinal {
		return
	}

	gutterAdjustment := computeAlignmentGutterAdjustment(
		otherAxisAlignment,
		innerNodeSize.getAbstract(axis.other()),
		estimateMode,
		effScale,
		otherAxisTracks,
	)
	if len(otherAxisTracks) > 3 {
		seenTrack := !otherAxisTracks[1].isCollapsed
		for i := 2; i+1 < len(otherAxisTracks); i += 2 {
			otherAxisTracks[i].contentAlignmentAdjustment = 0
			if !otherAxisTracks[i+1].isCollapsed {
				if seenTrack {
					otherAxisTracks[i].contentAlignmentAdjustment = gutterAdjustment
				}
				seenTrack = true
			}
		}
	}

	// Only content-dependent rows need baseline contributions. Columns
	// (including distributed gutters) are now available for wrapping.
	if hasBaselineAlignedItem {
		t.resolveItemBaselines(items, axisTracks, otherAxisTracks, innerNodeSize, estimateMode)
	}

	t.resolveIntrinsicTrackSizes(
		axis,
		axisTracks,
		otherAxisTracks,
		items,
		availableGridSpace.getAbs(axis.asAbsNaive()),
		innerNodeSize,
		estimateMode,
	)

	maximiseTracks(axisTracks, availableGridSpace.getAbs(axis.asAbsNaive()), effScale)

	var availForExpansion availableSpace64
	if axisInnerNodeSize.isSome() {
		availForExpansion = definite64(float64(axisInnerNodeSize))
	} else {
		av := availableGridSpace.getAbs(axis.asAbsNaive())
		if av.Kind == AvailableMinContent && axis == abstractAxisInline {
			availForExpansion = minContent64()
		} else {
			availForExpansion = maxContent64()
		}
	}

	t.expandFlexibleTracks(
		axis,
		axisTracks,
		otherAxisTracks,
		items,
		axisMinSize,
		axisMaxSize,
		availForExpansion,
		innerNodeSize,
		estimateMode,
		percentageBasis,
		axisDefinite,
	)

	if axisAlignment == AlignContentStretch {
		stretchAutoTracks(axisTracks, axisMinSize, availForExpansion, axisDefinite)
	}
}

func flushPlannedBaseSizeIncreases(tracks []gridTrack) {
	for i := range tracks {
		tracks[i].baseSize += tracks[i].baseSizePlannedIncrease
		tracks[i].baseSizePlannedIncrease = 0
	}
}

func flushPlannedGrowthLimitIncreases(tracks []gridTrack, setInfinitelyGrowable bool) {
	for i := range tracks {
		tr := &tracks[i]
		if tr.growthLimitPlannedIncrease > 0 {
			if tr.growthLimit == posInf64 {
				tr.growthLimit = tr.baseSize + tr.growthLimitPlannedIncrease
			} else {
				tr.growthLimit += tr.growthLimitPlannedIncrease
			}
			tr.infinitelyGrowable = setInfinitelyGrowable
		} else {
			tr.infinitelyGrowable = false
		}
		tr.growthLimitPlannedIncrease = 0
	}
}

func initializeTrackSizes(axisTracks []gridTrack, axisInnerNodeSize optF64, effScale float64) {
	for i := range axisTracks {
		tr := &axisTracks[i]
		tr.baseSize = tr.minTrackSizingFunction.definiteValue(axisInnerNodeSize, effScale).unwrapOr(0)
		tr.growthLimit = tr.maxTrackSizingFunction.definiteValue(axisInnerNodeSize, effScale).unwrapOr(posInf64)
		if tr.growthLimit < tr.baseSize {
			tr.growthLimit = tr.baseSize
		}
	}
}

func (t *Tree) resolveItemBaselines(items []gridItem, rows, columns []gridTrack, inner Size[optF64], estimateMode trackEstimateMode) {
	counts := t.getGridItemIdxs(len(rows))
	defer t.putGridItemIdxs(counts)
	clear(counts)
	effScale := t.effScale()
	for i := range items {
		it := &items[i]
		if it.participatesInBaselineAlignment() {
			counts[it.rowIndexes.start]++
		}
	}
	for i := range items {
		it := &items[i]
		if counts[it.rowIndexes.start] < 2 || !it.participatesInBaselineAlignment() {
			continue
		}
		area := it.gridAreaSizeCached(abstractAxisBlock, rows, columns, inner, estimateMode, effScale)
		var result gridItemLayout
		t.layoutGridItem(runModeBaseline, it, area, &result, nil)
		it.marginBoxBaseline = result.baseline + result.margin.Top.unwrapOr(0)
	}
	resolveGridShims(items, counts)
}

// resolveGridShims groups margin-box baselines by the first spanned row.
// The leader is an item index plus one, since even a negative baseline is valid.
func resolveGridShims(items []gridItem, leaders []int) {
	clear(leaders)
	for i := range items {
		it := &items[i]
		if it.participatesInBaselineAlignment() {
			row := it.rowIndexes.start
			if leader := leaders[row]; leader == 0 || totalCmpLess(items[leader-1].marginBoxBaseline, it.marginBoxBaseline) {
				leaders[row] = i + 1
			}
		}
	}
	for i := range items {
		it := &items[i]
		if it.participatesInBaselineAlignment() {
			it.baselineShim = items[leaders[it.rowIndexes.start]-1].marginBoxBaseline - it.marginBoxBaseline
			it.hasKnownDimensionsCache = false
		}
	}
}

func (t *Tree) resolveIntrinsicTrackSizes(
	axis abstractAxis,
	axisTracks, otherAxisTracks []gridTrack,
	items []gridItem,
	axisAvailableGridSpace availableSpace64,
	innerNodeSize Size[optF64],
	estimateMode trackEstimateMode,
) {
	if len(items) == 0 {
		for i := range axisTracks {
			if axisTracks[i].growthLimit == posInf64 {
				axisTracks[i].growthLimit = axisTracks[i].baseSize
			}
		}
		return
	}

	effScale := t.effScale()

	// Partition non-flex items to the front (in source order) and flex items to
	// the back, matching Taffy's FrontBackVecBuilder.
	itemIdxs := t.getGridItemIdxs(len(items))
	defer t.putGridItemIdxs(itemIdxs)
	front := 0
	back := len(items)
	needsSort := false
	for i := range items {
		if items[i].crossesFlexibleTrack(axis) {
			back--
			itemIdxs[back] = i
		} else {
			if items[i].span(axis) > 1 {
				needsSort = true
			}
			itemIdxs[front] = i
			front++
		}
	}
	if needsSort {
		slices.SortStableFunc(itemIdxs[:front], func(a, b int) int {
			return cmp.Compare(items[a].span(axis), items[b].span(axis))
		})
	}

	axisInnerNodeSize := innerNodeSize.getAbstract(axis)
	sizer := intrinsicSizeMeasurer{
		tree:            t,
		otherAxisTracks: otherAxisTracks,
		estimateMode:    estimateMode,
		axis:            axis,
		innerNodeSize:   innerNodeSize,
	}

	batcher := newItemBatcher(axis)
	for {
		batch, isFlex, ok := batcher.next(itemIdxs, items)
		if !ok {
			break
		}
		batchSpan := items[batch[0]].span(axis)
		if !isFlex && batchSpan == 1 {
			for _, idx := range batch {
				it := &items[idx]
				trackIdx := int(it.placementIndexes(axis).start) + 1
				tr := &axisTracks[trackIdx]

				newBase := tr.baseSize
				switch {
				case tr.minTrackSizingFunction.Kind == MinTrackMinContent:
					newBase = f64Max(tr.baseSize, sizer.minContentContribution(it, axisTracks))
				case tr.minTrackSizingFunction.Kind == MinTrackMaxContent:
					newBase = f64Max(tr.baseSize, sizer.maxContentContribution(it, axisTracks))
				case tr.minTrackSizingFunction.behavesAsAuto(axisInnerNodeSize):
					var space float64
					if (axisAvailableGridSpace.Kind == AvailableMinContent || axisAvailableGridSpace.Kind == AvailableMaxContent) &&
						!it.overflow.getAbs(axis.asAbsNaive()).isScrollContainer() {
						axisMin := sizer.minimumContribution(it, axisTracks)
						axisMinContent := sizer.minContentContribution(it, axisTracks)
						limit := tr.maxTrackSizingFunction.definiteLimit(axisInnerNodeSize, effScale)
						space = f64Max(float64(some(axisMinContent).maybeMin(limit)), axisMin)
					} else {
						space = sizer.minimumContribution(it, axisTracks)
					}
					newBase = f64Max(tr.baseSize, space)
				}
				axisTracks[trackIdx].baseSize = newBase

				tr = &axisTracks[trackIdx]
				maxFn := tr.maxTrackSizingFunction
				fitLimit := tr.fitContentLimit()
				minContentContrib := none
				if tr.hasIntrinsicSizingFunction() {
					minContentContrib = some(sizer.minContentContribution(it, axisTracks))
				}
				plannedIncrease := none
				switch {
				case maxFn.isFitContent():
					maxContentContrib := f64Min(sizer.maxContentContribution(it, axisTracks), fitLimit)
					if minContentContrib.isSome() && !it.overflow.getAbs(axis.asAbsNaive()).isScrollContainer() {
						plannedIncrease = some(f64Max(float64(minContentContrib), maxContentContrib))
					} else {
						plannedIncrease = some(maxContentContrib)
					}
				case maxFn.isMaxContentAlike() || (maxFn.usesPercentage() && axisInnerNodeSize.isNone()):
					plannedIncrease = some(sizer.maxContentContribution(it, axisTracks))
				case maxFn.isIntrinsic():
					plannedIncrease = minContentContrib
				}
				if plannedIncrease.isSome() {
					tr.growthLimitPlannedIncrease = f64Max(tr.growthLimitPlannedIncrease, float64(plannedIncrease))
				}
			}

			for i := range axisTracks {
				tr := &axisTracks[i]
				if tr.growthLimitPlannedIncrease > 0 {
					if tr.growthLimit == posInf64 {
						tr.growthLimit = tr.growthLimitPlannedIncrease
					} else {
						tr.growthLimit = f64Max(tr.growthLimit, tr.growthLimitPlannedIncrease)
					}
				}
				tr.infinitelyGrowable = false
				tr.growthLimitPlannedIncrease = 0
				if tr.growthLimit < tr.baseSize {
					tr.growthLimit = tr.baseSize
				}
			}
			continue
		}

		// 1. For intrinsic minimums.
		for _, idx := range batch {
			it := &items[idx]
			if !it.crossesIntrinsicTrack(axis) {
				continue
			}
			var space float64
			if (axisAvailableGridSpace.Kind == AvailableMinContent || axisAvailableGridSpace.Kind == AvailableMaxContent) &&
				!it.overflow.getAbs(axis.asAbsNaive()).isScrollContainer() {
				axisMin := sizer.minimumContribution(it, axisTracks)
				axisMinContent := sizer.minContentContribution(it, axisTracks)
				limit := it.spannedTrackLimit(axis, axisTracks, axisInnerNodeSize, effScale)
				limitedMinContent := f64Max(float64(some(axisMinContent).maybeMin(limit)), axisMin)
				if isFlex {
					lo, hi := it.trackRangeExcludingLines(axis)
					spanned := axisTracks[lo:hi]
					var inflexibleSizes float64
					for i := range spanned {
						if !spanned[i].isFlexible() {
							inflexibleSizes += spanned[i].baseSize
						}
					}
					scale := f64Min(crossedFlexFactorSum(spanned), 1)
					excess := f64Max(limitedMinContent-inflexibleSizes, 0)
					space = f64Max(axisMin, inflexibleSizes+excess*scale)
				} else {
					space = limitedMinContent
				}
			} else {
				space = sizer.minimumContribution(it, axisTracks)
			}
			lo, hi := it.trackRangeExcludingLines(axis)
			tracks := axisTracks[lo:hi]
			if space > 0 {
				isIntrinsicMin := func(tr *gridTrack) bool {
					return tr.minTrackSizingFunction.definiteValue(axisInnerNodeSize, effScale).isNone()
				}
				if it.overflow.getAbs(axis.asAbsNaive()).isScrollContainer() {
					distributeItemSpaceToBaseSize(isFlex, space, tracks, isIntrinsicMin, (*gridTrack).fitContentLimitedGrowthLimit, intrinsicContributionMinimum, effScale)
				} else {
					distributeItemSpaceToBaseSize(isFlex, space, tracks, isIntrinsicMin, func(tr *gridTrack) float64 { return tr.growthLimit }, intrinsicContributionMinimum, effScale)
				}
			}
		}
		flushPlannedBaseSizeIncreases(axisTracks)

		// 2. For content-based minimums.
		isMinOrMaxMin := func(tr *gridTrack) bool {
			return tr.minTrackSizingFunction.isMinOrMaxContent()
		}
		for _, idx := range batch {
			it := &items[idx]
			if !it.spansTrackMatching(axis, axisTracks, isMinOrMaxMin) {
				continue
			}
			space := sizer.minContentContribution(it, axisTracks)
			lo, hi := it.trackRangeExcludingLines(axis)
			tracks := axisTracks[lo:hi]
			if space > 0 {
				if it.overflow.getAbs(axis.asAbsNaive()).isScrollContainer() {
					distributeItemSpaceToBaseSize(isFlex, space, tracks, isMinOrMaxMin, (*gridTrack).fitContentLimitedGrowthLimit, intrinsicContributionMinimum, effScale)
				} else {
					distributeItemSpaceToBaseSize(isFlex, space, tracks, isMinOrMaxMin, func(tr *gridTrack) float64 { return tr.growthLimit }, intrinsicContributionMinimum, effScale)
				}
			}
		}
		flushPlannedBaseSizeIncreases(axisTracks)

		// 3. For max-content minimums.
		if axisAvailableGridSpace.Kind == AvailableMaxContent {
			hasAutoMin := func(tr *gridTrack) bool {
				return tr.minTrackSizingFunction.isAuto() && !tr.maxTrackSizingFunction.isMinContent()
			}
			hasMaxContentMin := func(tr *gridTrack) bool {
				return tr.minTrackSizingFunction.isMaxContent()
			}
			for _, idx := range batch {
				it := &items[idx]
				if !it.spansTrackMatching(axis, axisTracks, func(tr *gridTrack) bool { return hasAutoMin(tr) || hasMaxContentMin(tr) }) {
					continue
				}
				axisMaxContent := sizer.maxContentContribution(it, axisTracks)
				limit := it.spannedTrackLimit(axis, axisTracks, axisInnerNodeSize, effScale)
				space := float64(some(axisMaxContent).maybeMin(limit))
				lo, hi := it.trackRangeExcludingLines(axis)
				spanned := axisTracks[lo:hi]
				if isFlex {
					var inflexibleSizes float64
					for i := range spanned {
						if !spanned[i].isFlexible() {
							inflexibleSizes += spanned[i].baseSize
						}
					}
					scale := f64Min(crossedFlexFactorSum(spanned), 1)
					space = inflexibleSizes + f64Max(space-inflexibleSizes, 0)*scale
				}
				if space > 0 {
					hasAnyMaxContent := false
					for i := range spanned {
						if hasMaxContentMin(&spanned[i]) {
							hasAnyMaxContent = true
							break
						}
					}
					if hasAnyMaxContent {
						distributeItemSpaceToBaseSize(isFlex, space, spanned, hasMaxContentMin, func(*gridTrack) float64 { return posInf64 }, intrinsicContributionMaximum, effScale)
					} else {
						distributeItemSpaceToBaseSize(isFlex, space, spanned, hasAutoMin, (*gridTrack).fitContentLimitedGrowthLimit, intrinsicContributionMaximum, effScale)
					}
				}
			}
			flushPlannedBaseSizeIncreases(axisTracks)
		}

		// In all cases, increase base size of tracks with min = max-content.
		hasMaxContentMin := func(tr *gridTrack) bool {
			return tr.minTrackSizingFunction.isMaxContent()
		}
		for _, idx := range batch {
			it := &items[idx]
			if !it.spansTrackMatching(axis, axisTracks, hasMaxContentMin) {
				continue
			}
			space := sizer.maxContentContribution(it, axisTracks)
			lo, hi := it.trackRangeExcludingLines(axis)
			tracks := axisTracks[lo:hi]
			if space > 0 {
				distributeItemSpaceToBaseSize(isFlex, space, tracks, hasMaxContentMin, func(tr *gridTrack) float64 { return tr.growthLimit }, intrinsicContributionMaximum, effScale)
			}
		}
		flushPlannedBaseSizeIncreases(axisTracks)

		// 4. Floor growth_limit by base_size.
		for i := range axisTracks {
			if axisTracks[i].growthLimit < axisTracks[i].baseSize {
				axisTracks[i].growthLimit = axisTracks[i].baseSize
			}
		}

		if !isFlex {
			// 5. For intrinsic maximums.
			hasIntrinsicMax := func(tr *gridTrack) bool {
				return !tr.maxTrackSizingFunction.hasDefiniteValue(axisInnerNodeSize)
			}
			for _, idx := range batch {
				it := &items[idx]
				if !it.spansTrackMatching(axis, axisTracks, hasIntrinsicMax) {
					continue
				}
				space := sizer.minContentContribution(it, axisTracks)
				lo, hi := it.trackRangeExcludingLines(axis)
				if space > 0 {
					distributeItemSpaceToGrowthLimit(space, axisTracks[lo:hi], hasIntrinsicMax, effScale)
				}
			}
			flushPlannedGrowthLimitIncreases(axisTracks, true)

			// 6. For max-content maximums.
			hasMaxContentMax := func(tr *gridTrack) bool {
				return tr.maxTrackSizingFunction.isMaxContentAlike() ||
					(tr.maxTrackSizingFunction.usesPercentage() && axisInnerNodeSize.isNone())
			}
			for _, idx := range batch {
				it := &items[idx]
				if !it.spansTrackMatching(axis, axisTracks, hasMaxContentMax) {
					continue
				}
				space := sizer.maxContentContribution(it, axisTracks)
				lo, hi := it.trackRangeExcludingLines(axis)
				if space > 0 {
					distributeItemSpaceToGrowthLimit(space, axisTracks[lo:hi], hasMaxContentMax, effScale)
				}
			}
			flushPlannedGrowthLimitIncreases(axisTracks, false)
		}
	}

	// Step 5: Resolve remaining infinite growth limits to base_size.
	for i := range axisTracks {
		if axisTracks[i].growthLimit == posInf64 {
			axisTracks[i].growthLimit = axisTracks[i].baseSize
		}
	}
}

func crossedFlexFactorSum(tracks []gridTrack) float64 {
	var sum float64
	for i := range tracks {
		if tracks[i].isFlexible() {
			sum += tracks[i].flexFactor()
		}
	}
	return sum
}

func distributeItemSpaceToBaseSize(
	isFlex bool,
	space float64,
	tracks []gridTrack,
	trackIsAffected func(*gridTrack) bool,
	trackLimit func(*gridTrack) float64,
	contribType intrinsicContributionType,
	effScale float64,
) {
	if isFlex {
		filter := func(tr *gridTrack) bool { return tr.isFlexible() && trackIsAffected(tr) }
		var flexFactorSum float64
		for i := range tracks {
			if filter(&tracks[i]) {
				flexFactorSum += tracks[i].flexFactor()
			}
		}
		if flexFactorSum > 0 {
			distributeItemSpaceToBaseSizeInner(space, tracks, filter, (*gridTrack).flexFactor, trackLimit, contribType, effScale)
		} else {
			distributeItemSpaceToBaseSizeInner(space, tracks, filter, func(*gridTrack) float64 { return 1 }, trackLimit, contribType, effScale)
		}
		return
	}
	distributeItemSpaceToBaseSizeInner(space, tracks, trackIsAffected, func(*gridTrack) float64 { return 1 }, trackLimit, contribType, effScale)
}

func distributeItemSpaceToBaseSizeInner(
	space float64,
	tracks []gridTrack,
	trackIsAffected func(*gridTrack) bool,
	trackProportion func(*gridTrack) float64,
	trackLimit func(*gridTrack) float64,
	contribType intrinsicContributionType,
	effScale float64,
) {
	anyAffected := false
	for i := range tracks {
		if trackIsAffected(&tracks[i]) {
			anyAffected = true
			break
		}
	}
	if space == 0 || !anyAffected {
		return
	}

	getBaseSize := func(tr *gridTrack) float64 { return tr.baseSize }
	var trackSizes float64
	for i := range tracks {
		trackSizes += tracks[i].baseSize
	}
	extraSpace := f64Max(0, space-trackSizes)

	threshold := 0.000001 * effScale
	extraSpace = distributeSpaceUpToLimits(extraSpace, tracks, trackIsAffected, trackProportion, getBaseSize, trackLimit, effScale)

	if extraSpace > threshold {
		var filter func(*gridTrack) bool
		if contribType == intrinsicContributionMinimum {
			filter = func(tr *gridTrack) bool { return tr.maxTrackSizingFunction.isIntrinsic() }
		} else {
			filter = func(tr *gridTrack) bool { return tr.maxTrackSizingFunction.isMaxOrFitContent() }
		}
		count := 0
		for i := range tracks {
			if trackIsAffected(&tracks[i]) && filter(&tracks[i]) {
				count++
			}
		}
		if count == 0 {
			filter = func(*gridTrack) bool { return true }
		}
		distributeSpaceUpToLimits(
			extraSpace,
			tracks,
			func(tr *gridTrack) bool { return trackIsAffected(tr) && filter(tr) },
			trackProportion,
			getBaseSize,
			(*gridTrack).fitContentLimit,
			effScale,
		)
	}

	for i := range tracks {
		tr := &tracks[i]
		if tr.itemIncurredIncrease > tr.baseSizePlannedIncrease {
			tr.baseSizePlannedIncrease = tr.itemIncurredIncrease
		}
		tr.itemIncurredIncrease = 0
	}
}

func distributeItemSpaceToGrowthLimit(
	space float64,
	tracks []gridTrack,
	trackIsAffected func(*gridTrack) bool,
	effScale float64,
) {
	anyAffected := false
	for i := range tracks {
		if trackIsAffected(&tracks[i]) {
			anyAffected = true
			break
		}
	}
	if space == 0 || !anyAffected {
		return
	}

	growthLimitOrBase := func(tr *gridTrack) float64 {
		if tr.growthLimit == posInf64 {
			return tr.baseSize
		}
		return tr.growthLimit
	}
	var trackSizes float64
	for i := range tracks {
		trackSizes += growthLimitOrBase(&tracks[i])
	}
	extraSpace := f64Max(0, space-trackSizes)

	extraSpace = distributeSpaceUpToLimits(
		extraSpace,
		tracks,
		func(tr *gridTrack) bool {
			return trackIsAffected(tr) && (tr.infinitelyGrowable || tr.growthLimit == posInf64)
		},
		func(*gridTrack) float64 { return 1 },
		growthLimitOrBase,
		(*gridTrack).fitContentLimit,
		effScale,
	)

	if extraSpace > 0 {
		distributeSpaceUpToLimits(
			extraSpace,
			tracks,
			trackIsAffected,
			func(*gridTrack) float64 { return 1 },
			growthLimitOrBase,
			(*gridTrack).fitContentLimit,
			effScale,
		)
	}

	for i := range tracks {
		tr := &tracks[i]
		if tr.itemIncurredIncrease > tr.growthLimitPlannedIncrease {
			tr.growthLimitPlannedIncrease = tr.itemIncurredIncrease
		}
		tr.itemIncurredIncrease = 0
	}
}

func maximiseTracks(axisTracks []gridTrack, axisAvailableGridSpace availableSpace64, effScale float64) {
	var usedSpace float64
	for i := range axisTracks {
		usedSpace += axisTracks[i].baseSize
	}
	freeSpace := axisAvailableGridSpace.computeFreeSpace(usedSpace)
	if freeSpace == posInf64 {
		for i := range axisTracks {
			axisTracks[i].baseSize = axisTracks[i].growthLimit
		}
	} else if freeSpace > 0 {
		distributeSpaceUpToLimits(
			freeSpace,
			axisTracks,
			func(*gridTrack) bool { return true },
			func(*gridTrack) float64 { return 1 },
			func(tr *gridTrack) float64 { return tr.baseSize },
			(*gridTrack).fitContentLimitedGrowthLimit,
			effScale,
		)
		for i := range axisTracks {
			axisTracks[i].baseSize += axisTracks[i].itemIncurredIncrease
			axisTracks[i].itemIncurredIncrease = 0
		}
	}
}

func (t *Tree) expandFlexibleTracks(
	axis abstractAxis,
	axisTracks, otherAxisTracks []gridTrack,
	items []gridItem,
	axisMinSize, axisMaxSize optF64,
	availForExpansion availableSpace64,
	innerNodeSize Size[optF64],
	estimateMode trackEstimateMode,
	percentageBasis optF64,
	axisDefinite bool,
) {
	sizer := intrinsicSizeMeasurer{
		tree:            t,
		otherAxisTracks: otherAxisTracks,
		estimateMode:    estimateMode,
		axis:            axis,
		innerNodeSize:   innerNodeSize,
	}

	var flexFraction float64
	switch availForExpansion.Kind {
	case AvailableDefinite:
		var usedSpace float64
		for i := range axisTracks {
			usedSpace += axisTracks[i].baseSize
		}
		if availForExpansion.Value-usedSpace <= 0 {
			flexFraction = 0
		} else {
			flexFraction = findSizeOfFr(axisTracks, availForExpansion.Value)
		}
	case AvailableMinContent:
		flexFraction = 0
	case AvailableMaxContent:
		var maxTrackRatio float64
		hasTrackRatio := false
		for i := range axisTracks {
			tr := &axisTracks[i]
			if tr.maxTrackSizingFunction.isFr() {
				ff := tr.flexFactor()
				ratio := tr.baseSize
				if ff > 1 {
					ratio = tr.baseSize / ff
				}
				if !hasTrackRatio || totalCmpLess(maxTrackRatio, ratio) {
					maxTrackRatio = ratio
					hasTrackRatio = true
				}
			}
		}

		var maxItemRatio float64
		hasItemRatio := false
		for i := range items {
			it := &items[i]
			if !it.crossesFlexibleTrack(axis) {
				continue
			}
			maxContent := sizer.maxContentContribution(it, axisTracks)
			lo, hi := it.trackRangeExcludingLines(axis)
			ratio := findSizeOfFr(axisTracks[lo:hi], maxContent)
			if !hasItemRatio || totalCmpLess(maxItemRatio, ratio) {
				maxItemRatio = ratio
				hasItemRatio = true
			}
		}

		flexFraction = f64Max(maxTrackRatio, maxItemRatio)

		var hypotheticalSize float64
		for i := range axisTracks {
			tr := &axisTracks[i]
			if tr.maxTrackSizingFunction.isFr() {
				hypotheticalSize += f64Max(tr.baseSize, tr.flexFactor()*flexFraction)
			} else {
				hypotheticalSize += tr.baseSize
			}
		}
		minSz := axisMinSize.unwrapOr(0)
		maxSz := axisMaxSize.unwrapOr(posInf64)
		if hypotheticalSize < minSz {
			flexFraction = findSizeOfFr(axisTracks, minSz)
		} else if hypotheticalSize > maxSz {
			flexFraction = findSizeOfFr(axisTracks, maxSz)
		}
	}

	allFrClean := axisDefinite && availForExpansion.isDefinite()
	if allFrClean {
		for i := range axisTracks {
			tr := &axisTracks[i]
			if tr.maxTrackSizingFunction.isFr() {
				defMin := tr.minTrackSizingFunction.definiteValue(percentageBasis, t.effScale()).unwrapOr(0)
				if tr.minTrackSizingFunction.isMaxContent() || (tr.baseSize > float64(tr.maxTrackSizingFunction.Value)*flexFraction && tr.baseSize > defMin) {
					allFrClean = false
					break
				}
			} else if !gridTrackIsPureFixed(tr, axisDefinite) {
				allFrClean = false
				break
			}
		}
	}

	for i := range axisTracks {
		tr := &axisTracks[i]
		if tr.maxTrackSizingFunction.isFr() {
			tr.baseSize = f64Max(tr.baseSize, tr.flexFactor()*flexFraction)
			if allFrClean {
				tr.expandedFrFixed = true
			}
		}
	}
}

func findSizeOfFr(tracks []gridTrack, spaceToFill float64) float64 {
	if spaceToFill == 0 {
		return 0
	}
	hypotheticalFrSize := posInf64
	maxIterations := len(tracks) + 1
	for iter := 0; iter < maxIterations; iter++ {
		var usedSpace, naiveFlexFactorSum float64
		for i := range tracks {
			tr := &tracks[i]
			if tr.maxTrackSizingFunction.isFr() && tr.flexFactor()*hypotheticalFrSize >= tr.baseSize {
				naiveFlexFactorSum += tr.flexFactor()
			} else {
				usedSpace += tr.baseSize
			}
		}
		leftoverSpace := spaceToFill - usedSpace
		flexFactor := f64Max(naiveFlexFactorSum, 1)
		prevFrSize := hypotheticalFrSize
		hypotheticalFrSize = leftoverSpace / flexFactor

		valid := true
		for i := range tracks {
			tr := &tracks[i]
			if tr.maxTrackSizingFunction.isFr() {
				ff := tr.flexFactor()
				if !(ff*hypotheticalFrSize >= tr.baseSize || ff*prevFrSize < tr.baseSize) {
					valid = false
					break
				}
			}
		}
		if valid {
			break
		}
	}
	return hypotheticalFrSize
}

func stretchAutoTracks(axisTracks []gridTrack, axisMinSize optF64, availForExpansion availableSpace64, axisDefinite bool) {
	numAuto := 0
	autoIdx := -1
	var usedSpace float64
	for i := range axisTracks {
		if axisTracks[i].maxTrackSizingFunction.isAuto() {
			numAuto++
			autoIdx = i
		}
		usedSpace += axisTracks[i].baseSize
	}
	if numAuto == 0 {
		return
	}
	var freeSpace float64
	if availForExpansion.isDefinite() {
		freeSpace = availForExpansion.computeFreeSpace(usedSpace)
	} else if axisMinSize.isSome() {
		freeSpace = float64(axisMinSize) - usedSpace
	}
	if freeSpace > 0 {
		extra := freeSpace / float64(numAuto)
		for i := range axisTracks {
			if axisTracks[i].maxTrackSizingFunction.isAuto() {
				axisTracks[i].baseSize += extra
			}
		}
	}
	if axisDefinite && availForExpansion.isDefinite() && numAuto == 1 && freeSpace >= 0 && !axisTracks[autoIdx].minTrackSizingFunction.isMaxContent() {
		allOtherTracksPureFixed := true
		for i := range axisTracks {
			if i == autoIdx {
				continue
			}
			if !gridTrackIsPureFixed(&axisTracks[i], axisDefinite) {
				allOtherTracksPureFixed = false
				break
			}
		}
		if allOtherTracksPureFixed {
			axisTracks[autoIdx].stretchedSingleAuto = true
		}
	}
}

func gridTrackIsPureFixed(tr *gridTrack, axisDefinite bool) bool {
	if tr.isCollapsed {
		return true
	}
	if tr.kind == gridTrackKindGutter {
		return !tr.usesPercentage() || axisDefinite
	}
	if tr.usesPercentage() && !axisDefinite {
		return false
	}
	if !tr.minTrackSizingFunction.isLengthOrPercent() || !tr.maxTrackSizingFunction.isLengthOrPercent() {
		return false
	}
	return tr.baseSize == tr.growthLimit
}

func distributeSpaceUpToLimits(
	spaceToDistribute float64,
	tracks []gridTrack,
	trackIsAffected func(*gridTrack) bool,
	trackProportion func(*gridTrack) float64,
	trackAffectedProperty func(*gridTrack) float64,
	trackLimit func(*gridTrack) float64,
	effScale float64,
) float64 {
	threshold := 0.01 * effScale
	maxIterations := len(tracks) + 1
	for iter := 0; iter < maxIterations; iter++ {
		if spaceToDistribute <= threshold {
			break
		}
		var propSum float64
		var minIncreaseLimit float64
		hasMin := false
		for i := range tracks {
			tr := &tracks[i]
			cur := trackAffectedProperty(tr) + tr.itemIncurredIncrease
			lim := trackLimit(tr)
			if cur < lim && trackIsAffected(tr) {
				prop := trackProportion(tr)
				propSum += prop
				cand := (lim - cur) / prop
				if !hasMin || totalCmpLess(cand, minIncreaseLimit) {
					minIncreaseLimit = cand
					hasMin = true
				}
			}
		}
		if propSum == 0 || !hasMin {
			break
		}
		iterationIncrease := f64Min(minIncreaseLimit, spaceToDistribute/propSum)
		for i := range tracks {
			tr := &tracks[i]
			if !trackIsAffected(tr) {
				continue
			}
			increase := iterationIncrease * trackProportion(tr)
			if increase > 0 && trackAffectedProperty(tr)+tr.itemIncurredIncrease+increase <= trackLimit(tr)+threshold {
				tr.itemIncurredIncrease += increase
				spaceToDistribute -= increase
			}
		}
	}
	return spaceToDistribute
}

// totalCmpLess orders float64 values identically to Rust's f64::total_cmp
// (where NaN sorts last / greatest; here only non-NaN comparisons matter,
// with -0.0 == +0.0 and +Inf > finite).
func totalCmpLess(a, b float64) bool {
	if a != a {
		return false
	}
	if b != b {
		return true
	}
	if a == b {
		return math.Signbit(a) && !math.Signbit(b)
	}
	return a < b
}
