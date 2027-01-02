// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/types/grid_item.rs.

package layout

type knownDimensionsCacheEntry struct {
	gridAreaSize    Size[optF64]
	knownDimensions Size[optF64]
}

// gridItem represents a single in-flow grid child during layout.
type gridItem struct {
	node        NodeID
	sourceOrder uint16

	row    line[originZeroLine]
	column line[originZeroLine]

	overflow    Point[Overflow]
	boxSizing   BoxSizing
	size        Size[Dimension]
	minSize     Size[Dimension]
	maxSize     Size[Dimension]
	aspectRatio optF64
	padding     Rect[Dimension]
	border      Rect[Dimension]
	margin      Rect[Dimension]
	physBorder  Rect[int32]

	alignSelf         AlignItems
	justifySelf       AlignItems
	marginBoxBaseline float64
	baselineShim      float64
	// end holds the end edges of the placed border box, before the relative
	// offset and baseline shim of its block axis.
	end Point[float64]

	rowIndexes             line[uint16]
	columnIndexes          line[uint16]
	crossesFlexibleRow     bool
	crossesFlexibleColumn  bool
	crossesIntrinsicRow    bool
	crossesIntrinsicColumn bool
	ctx                    layoutCtx

	hasGridAreaSizeCache        bool
	gridAreaSizeCache           Size[optF64]
	hasKnownDimensionsCache     bool
	knownDimensionsCache        knownDimensionsCacheEntry
	minContentContributionCache Size[optF64]
	minimumContributionCache    Size[optF64]
	maxContentContributionCache Size[optF64]
}

func newGridItem(node NodeID, s *Style, parentAlignItems, parentJustifyItems AlignItems, sourceOrder uint16) gridItem {
	return gridItem{
		node:                        node,
		sourceOrder:                 sourceOrder,
		overflow:                    s.Overflow,
		boxSizing:                   s.BoxSizing,
		size:                        s.Size,
		minSize:                     s.MinSize,
		maxSize:                     s.MaxSize,
		aspectRatio:                 s.aspectRatioOpt(),
		padding:                     s.Padding,
		border:                      s.Border,
		margin:                      s.Margin,
		alignSelf:                   s.AlignSelf.resolve(parentAlignItems),
		justifySelf:                 s.JustifySelf.resolve(parentJustifyItems),
		minContentContributionCache: sizeNone,
		minimumContributionCache:    sizeNone,
		maxContentContributionCache: sizeNone,
	}
}

func (it *gridItem) hasAutoBlockMargin() bool {
	return it.margin.Top.IsAuto() || it.margin.Bottom.IsAuto()
}

// Resolve fallback once, before sizing either axis (CSS Grid §10.4).
// A definite grid height removes the dependency on a flexible maximum,
// but not on a track's intrinsic minimum (including the auto in 1fr).
func (it *gridItem) resolveBaselineFallback(definiteHeight bool) {
	if it.alignSelf.keyword() != AlignItemsBaseline {
		return
	}
	dependsOnRow := it.size.Height.Kind == DimPercent || it.minSize.Height.Kind == DimPercent || it.maxSize.Height.Kind == DimPercent
	if it.hasAutoBlockMargin() || dependsOnRow && (it.crossesIntrinsicRow || it.crossesFlexibleRow && !definiteHeight) {
		it.alignSelf = it.alignSelf.withKeyword(AlignItemsStart)
	}
}

func (it *gridItem) participatesInBaselineAlignment() bool {
	return it.alignSelf.keyword() == AlignItemsBaseline
}

func (it *gridItem) clearTrackContributions(axis abstractAxis) {
	it.hasGridAreaSizeCache = false
	it.hasKnownDimensionsCache = false
	it.minimumContributionCache.setAbstract(axis, none)
	it.minContentContributionCache.setAbstract(axis, none)
	it.maxContentContributionCache.setAbstract(axis, none)
}

func (it *gridItem) placementIndexes(axis abstractAxis) line[uint16] {
	if axis == abstractAxisBlock {
		return it.rowIndexes
	}
	return it.columnIndexes
}

func (it *gridItem) trackRangeExcludingLines(axis abstractAxis) (int, int) {
	idx := it.placementIndexes(axis)
	return int(idx.start) + 1, int(idx.end)
}

func (it *gridItem) spansTrackMatching(axis abstractAxis, axisTracks []gridTrack, pred func(*gridTrack) bool) bool {
	lo, hi := it.trackRangeExcludingLines(axis)
	for i := lo; i < hi; i++ {
		if pred(&axisTracks[i]) {
			return true
		}
	}
	return false
}

func (it *gridItem) span(axis abstractAxis) uint16 {
	if axis == abstractAxisBlock {
		return ozLineSpan(it.row)
	}
	return ozLineSpan(it.column)
}

func (it *gridItem) crossesFlexibleTrack(axis abstractAxis) bool {
	if axis == abstractAxisInline {
		return it.crossesFlexibleColumn
	}
	return it.crossesFlexibleRow
}

func (it *gridItem) crossesIntrinsicTrack(axis abstractAxis) bool {
	if axis == abstractAxisInline {
		return it.crossesIntrinsicColumn
	}
	return it.crossesIntrinsicRow
}

func (it *gridItem) spannedTrackLimit(axis abstractAxis, axisTracks []gridTrack, axisParentSize optF64, effScale float64) optF64 {
	lo, hi := it.trackRangeExcludingLines(axis)
	var sum float64
	for i := lo; i < hi; i++ {
		limit := axisTracks[i].maxTrackSizingFunction.definiteLimit(axisParentSize, effScale)
		if limit.isNone() {
			return none
		}
		sum += float64(limit)
	}
	return some(sum)
}

func (it *gridItem) spannedFixedTrackLimit(axis abstractAxis, axisTracks []gridTrack, axisParentSize optF64, effScale float64) optF64 {
	lo, hi := it.trackRangeExcludingLines(axis)
	var sum float64
	for i := lo; i < hi; i++ {
		val := axisTracks[i].maxTrackSizingFunction.definiteValue(axisParentSize, effScale)
		if val.isNone() {
			return none
		}
		sum += float64(val)
	}
	return some(sum)
}

func (it *gridItem) knownDimensionsCached(gridAreaSize Size[optF64], effScale float64, roundScale float32) Size[optF64] {
	if it.hasKnownDimensionsCache && optSizeEq(it.knownDimensionsCache.gridAreaSize, gridAreaSize) {
		return it.knownDimensionsCache.knownDimensions
	}
	kd, _, _, _ := it.gridConstraints(gridAreaSize, effScale, roundScale, nil)
	it.knownDimensionsCache = knownDimensionsCacheEntry{
		gridAreaSize:    gridAreaSize,
		knownDimensions: kd,
	}
	it.hasKnownDimensionsCache = true
	return kd
}

func (it *gridItem) gridAreaSize(
	axis abstractAxis,
	axisTracks []gridTrack,
	otherAxisTracks []gridTrack,
	availableSpace Size[optF64],
	estimateMode trackEstimateMode,
	effScale float64,
) Size[optF64] {
	size := sizeNone

	lo, hi := it.trackRangeExcludingLines(axis)
	var axisSum float64
	axisKnown := true
	parentAxisSpace := availableSpace.getAbstract(axis)
	for i := lo; i < hi; i++ {
		tr := &axisTracks[i]
		minSz := tr.minTrackSizingFunction.definiteValue(parentAxisSpace, effScale)
		maxSz := tr.maxTrackSizingFunction.definiteValue(parentAxisSpace, effScale)
		if minSz.isNone() || maxSz.isNone() || minSz != maxSz {
			axisKnown = false
			break
		}
		axisSum += tr.baseSize
	}
	if axisKnown {
		size.setAbstract(axis, some(axisSum))
	}

	other := axis.other()
	olo, ohi := it.trackRangeExcludingLines(other)
	var otherSum float64
	otherKnown := true
	parentOtherSpace := availableSpace.getAbstract(other)
	for i := olo; i < ohi; i++ {
		tr := &otherAxisTracks[i]
		est := estimateMode.estimate(tr, parentOtherSpace, effScale)
		if est.isNone() {
			otherKnown = false
			break
		}
		otherSum += float64(est) + tr.contentAlignmentAdjustment
	}
	if otherKnown {
		size.setAbstract(other, some(otherSum))
	}

	return size
}

func (it *gridItem) gridAreaSizeCached(
	axis abstractAxis,
	axisTracks []gridTrack,
	otherAxisTracks []gridTrack,
	availableSpace Size[optF64],
	estimateMode trackEstimateMode,
	effScale float64,
) Size[optF64] {
	if it.hasGridAreaSizeCache {
		return it.gridAreaSizeCache
	}
	sz := it.gridAreaSize(axis, axisTracks, otherAxisTracks, availableSpace, estimateMode, effScale)
	it.gridAreaSizeCache = sz
	it.hasGridAreaSizeCache = true
	return sz
}

func (it *gridItem) marginsAxisSumsWithBaselineShims(innerNodeWidth optF64, effScale float64) Size[float64] {
	return sumAxes(Rect[float64]{
		Left:   it.margin.Left.resolveOrZero(innerNodeWidth, effScale),
		Right:  it.margin.Right.resolveOrZero(innerNodeWidth, effScale),
		Top:    it.margin.Top.resolveOrZero(innerNodeWidth, effScale) + it.baselineShim,
		Bottom: it.margin.Bottom.resolveOrZero(innerNodeWidth, effScale),
	})
}

func (it *gridItem) availableSpaceMinusMargins(gridAreaSize, availableSpace Size[optF64], effScale float64) Size[optF64] {
	if availableSpace.Width.isNone() && availableSpace.Height.isNone() {
		return availableSpace
	}
	margin := resolveRectOrZero(it.margin, gridAreaSize.Width, effScale)
	return Size[optF64]{
		Width:  availableSpace.Width.maybeSub(some(horizontalAxisSum(margin))).maybeMax(some(0)),
		Height: availableSpace.Height.maybeSub(some(verticalAxisSum(margin) + it.baselineShim)).maybeMax(some(0)),
	}
}

func (it *gridItem) minContentContribution(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF64]) float64 {
	effScale := tree.effScale()
	known := it.knownDimensionsCached(gridAreaSize, effScale, tree.activeRoundingScale)
	if sz := known.getAbstract(axis); sz.isSome() {
		return float64(sz)
	}
	availMinusMargins := it.availableSpaceMinusMargins(gridAreaSize, availableSpace, effScale)
	avail := Size[availableSpace64]{
		Width:  optIntoAvailableMinContent(availMinusMargins.Width),
		Height: optIntoAvailableMinContent(availMinusMargins.Height),
	}
	return tree.measureChildSize(it.node, known, gridAreaSize, avail, sizingModeInherentSize, axis.asAbsNaive(), it.ctx)
}

func (it *gridItem) minContentContributionCached(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF64]) float64 {
	if cached := it.minContentContributionCache.getAbstract(axis); cached.isSome() {
		return float64(cached)
	}
	sz := it.minContentContribution(axis, tree, gridAreaSize, availableSpace)
	it.minContentContributionCache.setAbstract(axis, some(sz))
	return sz
}

func (it *gridItem) maxContentContribution(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF64]) float64 {
	effScale := tree.effScale()
	known := it.knownDimensionsCached(gridAreaSize, effScale, tree.activeRoundingScale)
	if sz := known.getAbstract(axis); sz.isSome() {
		return float64(sz)
	}
	availMinusMargins := it.availableSpaceMinusMargins(gridAreaSize, availableSpace, effScale)
	avail := Size[availableSpace64]{
		Width:  optIntoAvailableMaxContent(availMinusMargins.Width),
		Height: optIntoAvailableMaxContent(availMinusMargins.Height),
	}
	return tree.measureChildSize(it.node, known, gridAreaSize, avail, sizingModeInherentSize, axis.asAbsNaive(), it.ctx)
}

func (it *gridItem) maxContentContributionCached(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF64]) float64 {
	if cached := it.maxContentContributionCache.getAbstract(axis); cached.isSome() {
		return float64(cached)
	}
	sz := it.maxContentContribution(axis, tree, gridAreaSize, availableSpace)
	it.maxContentContributionCache.setAbstract(axis, some(sz))
	return sz
}

func (it *gridItem) minimumContribution(tree *Tree, axis abstractAxis, axisTracks []gridTrack, gridAreaSize, innerNodeSize Size[optF64]) float64 {
	effScale := tree.effScale()
	padding := resolveRectOrZero(it.padding, gridAreaSize.Width, effScale)
	border, _ := resolveBorder(it.border, gridAreaSize.Width, tree.activeRoundingScale)
	paddingBorderSize := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float64]
	if it.boxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSize
	}

	resolvedSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.size, gridAreaSize, effScale), it.aspectRatio, effScale), optSize(boxSizingAdjustment))
	if sz := resolvedSize.getAbstract(axis); sz.isSome() {
		minDim := it.minSize.getAbstract(axis)
		maxDim := it.maxSize.getAbstract(axis)
		if minDim.IsAuto() && maxDim.IsAuto() {
			return float64(sz)
		}
		basis := gridAreaSize.getAbstract(axis)
		adj := some(boxSizingAdjustment.getAbstract(axis))
		minSz := minDim.maybeResolve(basis, effScale).maybeAdd(adj)
		maxSz := maxDim.maybeResolve(basis, effScale).maybeAdd(adj)
		return maybeClampF(float64(sz), minSz, maxSz)
	}

	zeroSize := Size[optF64]{Width: some(gridAreaSize.Width.unwrapOr(0)), Height: some(gridAreaSize.Height.unwrapOr(0))}
	resolvedMin := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.minSize, zeroSize, effScale), it.aspectRatio, effScale), optSize(boxSizingAdjustment))
	if sz := resolvedMin.getAbstract(axis); sz.isSome() {
		return float64(sz)
	}

	if autoMin := it.overflow.getAbs(axis.asAbsNaive()).maybeIntoAutomaticMinSize(); autoMin.isSome() {
		return float64(autoMin)
	}

	// Automatic minimum size: https://www.w3.org/TR/css-grid-1/#min-size-auto
	lo, hi := it.trackRangeExcludingLines(axis)
	spansAutoMinTrack := false
	spansFlexTrack := false
	parentAxisSpace := innerNodeSize.getAbstract(axis)
	for i := lo; i < hi; i++ {
		if axisTracks[i].minTrackSizingFunction.behavesAsAuto(parentAxisSpace) {
			spansAutoMinTrack = true
		}
		if axisTracks[i].maxTrackSizingFunction.isFr() {
			spansFlexTrack = true
		}
	}
	onlySpanOneTrack := hi-lo == 1
	if spansAutoMinTrack && (onlySpanOneTrack || !spansFlexTrack) {
		minContrib := it.minContentContributionCached(axis, tree, gridAreaSize, gridAreaSize)
		limit := it.spannedFixedTrackLimit(axis, axisTracks, parentAxisSpace, effScale)
		if limit.isSome() {
			return f64Min(minContrib, f64Max(float64(limit), paddingBorderSize.getAbstract(axis)))
		}
		return minContrib
	}
	return 0
}

func (it *gridItem) minimumContributionCached(tree *Tree, axis abstractAxis, axisTracks []gridTrack, gridAreaSize, innerNodeSize Size[optF64]) float64 {
	if cached := it.minimumContributionCache.getAbstract(axis); cached.isSome() {
		return float64(cached)
	}
	sz := it.minimumContribution(tree, axis, axisTracks, gridAreaSize, innerNodeSize)
	it.minimumContributionCache.setAbstract(axis, some(sz))
	return sz
}

func optIntoAvailableMinContent(v optF64) availableSpace64 {
	if v.isSome() {
		return definite64(float64(v))
	}
	return minContent64()
}

func optIntoAvailableMaxContent(v optF64) availableSpace64 {
	if v.isSome() {
		return definite64(float64(v))
	}
	return maxContent64()
}
