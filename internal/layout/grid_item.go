// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/types/grid_item.rs.

package layout

type knownDimensionsCacheEntry struct {
	gridAreaSize    Size[optF32]
	knownDimensions Size[optF32]
}

// gridItem represents a single in-flow grid child during layout.
type gridItem struct {
	node        NodeID
	sourceOrder uint16

	row    line[originZeroLine]
	column line[originZeroLine]

	overflow       Point[Overflow]
	boxSizing      BoxSizing
	size           Size[Dimension]
	minSize        Size[Dimension]
	maxSize        Size[Dimension]
	aspectRatio    optF32
	padding        Rect[Dimension]
	border         Rect[Dimension]
	margin         Rect[Dimension]
	physBorder     Rect[int32]
	physPadding    Rect[float32]
	physMarginOpt  Rect[optF32]
	physHorizAlign AlignItems
	physVertAlign  AlignItems
	physWidthDec   physSizeDecision
	physHeightDec  physSizeDecision
	physStretchX   bool
	physStretchY   bool

	alignSelf         AlignItems
	justifySelf       AlignItems
	marginBoxBaseline float32
	baselineShim      float32

	rowIndexes             line[uint16]
	columnIndexes          line[uint16]
	crossesFlexibleRow     bool
	crossesFlexibleColumn  bool
	crossesIntrinsicRow    bool
	crossesIntrinsicColumn bool

	hasGridAreaSizeCache        bool
	gridAreaSizeCache           Size[optF32]
	hasKnownDimensionsCache     bool
	knownDimensionsCache        knownDimensionsCacheEntry
	minContentContributionCache Size[optF32]
	minimumContributionCache    Size[optF32]
	maxContentContributionCache Size[optF32]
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

func (it *gridItem) spannedTrackLimit(axis abstractAxis, axisTracks []gridTrack, axisParentSize optF32) optF32 {
	lo, hi := it.trackRangeExcludingLines(axis)
	var sum float32
	for i := lo; i < hi; i++ {
		limit := axisTracks[i].maxTrackSizingFunction.definiteLimit(axisParentSize)
		if limit.isNone() {
			return none
		}
		sum += float32(limit)
	}
	return some(sum)
}

func (it *gridItem) spannedFixedTrackLimit(axis abstractAxis, axisTracks []gridTrack, axisParentSize optF32) optF32 {
	lo, hi := it.trackRangeExcludingLines(axis)
	var sum float32
	for i := lo; i < hi; i++ {
		val := axisTracks[i].maxTrackSizingFunction.definiteValue(axisParentSize)
		if val.isNone() {
			return none
		}
		sum += float32(val)
	}
	return some(sum)
}

func (it *gridItem) knownDimensionsCached(gridAreaSize Size[optF32], scale float32) Size[optF32] {
	if it.hasKnownDimensionsCache && optSizeEq(it.knownDimensionsCache.gridAreaSize, gridAreaSize) {
		return it.knownDimensionsCache.knownDimensions
	}
	kd, _, _, _ := it.gridConstraints(gridAreaSize, scale, nil)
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
	availableSpace Size[optF32],
	getTrackSizeEstimate func(*gridTrack, optF32) optF32,
) Size[optF32] {
	var size Size[optF32] = sizeNone

	lo, hi := it.trackRangeExcludingLines(axis)
	var axisSum float32
	axisKnown := true
	parentAxisSpace := availableSpace.getAbstract(axis)
	for i := lo; i < hi; i++ {
		tr := &axisTracks[i]
		minSz := tr.minTrackSizingFunction.definiteValue(parentAxisSpace)
		maxSz := tr.maxTrackSizingFunction.definiteValue(parentAxisSpace)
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
	var otherSum float32
	otherKnown := true
	parentOtherSpace := availableSpace.getAbstract(other)
	for i := olo; i < ohi; i++ {
		tr := &otherAxisTracks[i]
		est := getTrackSizeEstimate(tr, parentOtherSpace)
		if est.isNone() {
			otherKnown = false
			break
		}
		otherSum += float32(est) + tr.contentAlignmentAdjustment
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
	availableSpace Size[optF32],
	getTrackSizeEstimate func(*gridTrack, optF32) optF32,
) Size[optF32] {
	if it.hasGridAreaSizeCache {
		return it.gridAreaSizeCache
	}
	sz := it.gridAreaSize(axis, axisTracks, otherAxisTracks, availableSpace, getTrackSizeEstimate)
	it.gridAreaSizeCache = sz
	it.hasGridAreaSizeCache = true
	return sz
}

func (it *gridItem) marginsAxisSumsWithBaselineShims(innerNodeWidth optF32) Size[float32] {
	return sumAxes(Rect[float32]{
		Left:   it.margin.Left.resolveOrZero(innerNodeWidth),
		Right:  it.margin.Right.resolveOrZero(innerNodeWidth),
		Top:    it.margin.Top.resolveOrZero(innerNodeWidth) + it.baselineShim,
		Bottom: it.margin.Bottom.resolveOrZero(innerNodeWidth),
	})
}

func (it *gridItem) availableSpaceMinusMargins(gridAreaSize, availableSpace Size[optF32]) Size[optF32] {
	if availableSpace.Width.isNone() && availableSpace.Height.isNone() {
		return availableSpace
	}
	margin := resolveRectOrZero(it.margin, gridAreaSize.Width)
	return Size[optF32]{
		Width:  availableSpace.Width.maybeSub(some(horizontalAxisSum(margin))).maybeMax(some(0)),
		Height: availableSpace.Height.maybeSub(some(verticalAxisSum(margin) + it.baselineShim)).maybeMax(some(0)),
	}
}

func (it *gridItem) minContentContribution(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF32]) float32 {
	known := it.knownDimensionsCached(gridAreaSize, tree.activeRoundingScale)
	if sz := known.getAbstract(axis); sz.isSome() {
		return float32(sz)
	}
	availMinusMargins := it.availableSpaceMinusMargins(gridAreaSize, availableSpace)
	avail := Size[AvailableSpace]{
		Width:  optIntoAvailableMinContent(availMinusMargins.Width),
		Height: optIntoAvailableMinContent(availMinusMargins.Height),
	}
	return tree.measureChildSize(it.node, known, gridAreaSize, avail, sizingModeInherentSize, axis.asAbsNaive())
}

func (it *gridItem) minContentContributionCached(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF32]) float32 {
	if cached := it.minContentContributionCache.getAbstract(axis); cached.isSome() {
		return float32(cached)
	}
	sz := it.minContentContribution(axis, tree, gridAreaSize, availableSpace)
	it.minContentContributionCache.setAbstract(axis, some(sz))
	return sz
}

func (it *gridItem) maxContentContribution(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF32]) float32 {
	known := it.knownDimensionsCached(gridAreaSize, tree.activeRoundingScale)
	if sz := known.getAbstract(axis); sz.isSome() {
		return float32(sz)
	}
	availMinusMargins := it.availableSpaceMinusMargins(gridAreaSize, availableSpace)
	avail := Size[AvailableSpace]{
		Width:  optIntoAvailableMaxContent(availMinusMargins.Width),
		Height: optIntoAvailableMaxContent(availMinusMargins.Height),
	}
	return tree.measureChildSize(it.node, known, gridAreaSize, avail, sizingModeInherentSize, axis.asAbsNaive())
}

func (it *gridItem) maxContentContributionCached(axis abstractAxis, tree *Tree, gridAreaSize, availableSpace Size[optF32]) float32 {
	if cached := it.maxContentContributionCache.getAbstract(axis); cached.isSome() {
		return float32(cached)
	}
	sz := it.maxContentContribution(axis, tree, gridAreaSize, availableSpace)
	it.maxContentContributionCache.setAbstract(axis, some(sz))
	return sz
}

func (it *gridItem) minimumContribution(tree *Tree, axis abstractAxis, axisTracks []gridTrack, gridAreaSize, innerNodeSize Size[optF32]) float32 {
	padding := resolveRectOrZero(it.padding, gridAreaSize.Width)
	border, _ := resolveBorder(it.border, gridAreaSize.Width, tree.activeRoundingScale)
	paddingBorderSize := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float32]
	if it.boxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSize
	}

	resolvedSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.size, gridAreaSize), it.aspectRatio), optSize(boxSizingAdjustment))
	if sz := resolvedSize.getAbstract(axis); sz.isSome() {
		minDim := it.minSize.getAbstract(axis)
		maxDim := it.maxSize.getAbstract(axis)
		if minDim.IsAuto() && maxDim.IsAuto() {
			return float32(sz)
		}
		basis := gridAreaSize.getAbstract(axis)
		adj := some(boxSizingAdjustment.getAbstract(axis))
		minSz := minDim.maybeResolve(basis).maybeAdd(adj)
		maxSz := maxDim.maybeResolve(basis).maybeAdd(adj)
		return maybeClampF(float32(sz), minSz, maxSz)
	}

	zeroSize := Size[optF32]{Width: some(gridAreaSize.Width.unwrapOr(0)), Height: some(gridAreaSize.Height.unwrapOr(0))}
	resolvedMin := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(it.minSize, zeroSize), it.aspectRatio), optSize(boxSizingAdjustment))
	if sz := resolvedMin.getAbstract(axis); sz.isSome() {
		return float32(sz)
	}

	if autoMin := it.overflow.getAbs(axis.asAbsNaive()).maybeIntoAutomaticMinSize(); autoMin.isSome() {
		return float32(autoMin)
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
		limit := it.spannedFixedTrackLimit(axis, axisTracks, parentAxisSpace)
		if limit.isSome() {
			return f32Min(minContrib, f32Max(float32(limit), paddingBorderSize.getAbstract(axis)))
		}
		return minContrib
	}
	return 0
}

func (it *gridItem) minimumContributionCached(tree *Tree, axis abstractAxis, axisTracks []gridTrack, gridAreaSize, innerNodeSize Size[optF32]) float32 {
	if cached := it.minimumContributionCache.getAbstract(axis); cached.isSome() {
		return float32(cached)
	}
	sz := it.minimumContribution(tree, axis, axisTracks, gridAreaSize, innerNodeSize)
	it.minimumContributionCache.setAbstract(axis, some(sz))
	return sz
}

func optIntoAvailableMinContent(v optF32) AvailableSpace {
	if v.isSome() {
		return Definite(float32(v))
	}
	return MinContent()
}

func optIntoAvailableMaxContent(v optF32) AvailableSpace {
	if v.isSome() {
		return Definite(float32(v))
	}
	return MaxContent()
}
