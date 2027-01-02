// Ported from Taffy (MIT), commit 0064bd5, src/compute/flexbox.rs.
//
// Not ported: `flex-wrap: balance` / `flex-line-count`, sizing keywords
// (min-content, max-content, fit-content, stretch) as size values, calc(),
// CSS containment, and the bubbling of out-of-flow candidates past their
// parent (every node is positioned in this port).

package layout

import "math"

// flexItem holds the intermediate results of the flexbox algorithm for a
// single item.
type flexItem struct {
	node NodeID
	// order is the index of the node among its parent's children.
	order uint32

	// size is the base size of the item.
	size Size[optF64]
	// sizeStyle is the raw size style of the item.
	sizeStyle Size[Dimension]
	minSize   Size[optF64]
	maxSize   Size[optF64]
	// aspectRatio is width / height (none if unset).
	aspectRatio optF64
	// alignSelf is the resolved cross-axis alignment of the item.
	alignSelf AlignItems

	overflow       Point[Overflow]
	scrollbarWidth float64
	flexShrink     float64
	flexGrow       float64
	// flexBasisIsDefinite: the item's used flex basis is definite rather
	// than derived from its content.
	flexBasisIsDefinite bool
	tbKind              ToolbarItemKind
	tbPriority          int32
	// autoMinPending is true when automatic minimum main size probing is
	// deferred; resolvedMinimumMainSize is unset and guaranteed to satisfy
	// pbMain <= R <= autoMinUpperBound (ADR-097 L2).
	autoMinPending bool
	ffFlags        uint8
	ctx            layoutCtx

	// resolvedMinimumMainSize includes content-based automatic minimum sizes.
	resolvedMinimumMainSize float64
	autoMinUpperBound       float64
	check                   flexItemCheck

	// relativeInset is the position: relative offset, resolved in the
	// container's coordinate space.
	relativeInset Size[float64]
	margin        Rect[float64]
	marginIsAuto  Rect[bool]
	padding       Rect[float64]
	border        Rect[float64]
	physBorder    Rect[int32]

	flexBasis      float64
	innerFlexBasis float64
	violation      float64
	frozen         bool
	// crossAnchor tells which cross edges lie on the line's, less the margin.
	crossAnchor boxAnchor

	// contentFlexFraction is either the max- or min-content flex fraction.
	// See https://www.w3.org/TR/css-flexbox-1/#intrinsic-main-sizes
	contentFlexFraction float64

	hypotheticalInnerSize Size[float64]
	hypotheticalOuterSize Size[float64]
	targetSize            Size[float64]
	outerTargetSize       Size[float64]

	// baseline is the position of the bottom edge of this item.
	baseline float64

	// offsetMain/offsetCross are the offsets from the item's natural flow
	// position from relative positioning, alignment and justification.
	offsetMain  float64
	offsetCross float64
}

const (
	ffHasAutoMin       uint8 = 1 << 0
	ffBasisFromContent uint8 = 1 << 1
	ffHasObserved      uint8 = 1 << 2
	ffBasisVaries      uint8 = 1 << 3
	ffSoftBlind        uint8 = 1 << 4
)

// boxSizingAdjustment is the size that the item's size styles exclude.
func (it *flexItem) boxSizingAdjustment(style *Style) Size[float64] {
	if style.BoxSizing == ContentBox {
		return sumAxes(rectAdd(it.padding, it.border))
	}
	return Size[float64]{}
}

func (it *flexItem) isScrollContainer() bool {
	return it.overflow.X.isScrollContainer() || it.overflow.Y.isScrollContainer()
}

// isStretched reports whether the used cross size of the item is the cross
// size of its flex line: auto cross size with align-self: stretch and no
// auto cross margins.
func (it *flexItem) isStretched(dir FlexDirection) bool {
	crossSize := it.sizeStyle.cross(dir)
	return !it.marginIsAuto.crossStart(dir) && !it.marginIsAuto.crossEnd(dir) &&
		it.alignSelf == AlignItemsStretch && crossSize.IsAuto()
}

// participatesInBaselineAlignment: align-self: baseline and no auto cross
// margins. https://www.w3.org/TR/css-flexbox-1/#baseline-participation
func (it *flexItem) participatesInBaselineAlignment(dir FlexDirection) bool {
	return it.alignSelf == AlignItemsBaseline && !it.marginIsAuto.crossStart(dir) && !it.marginIsAuto.crossEnd(dir)
}

// flexLine is a line of flex items.
type flexLine struct {
	items       []flexItem
	crossSize   float64
	offsetCross float64
	softRest    float64
	looseFree   float64
	rigidFree   float64
	// fillsMain: the flexible lengths were resolved so that the items, margins
	// and gaps add up to the container's inner main size.
	fillsMain bool
	// reachesFar: the margin box of the item placed last ends at the edge of
	// the content box opposite to the one the first starts from.
	reachesFar bool
}

// algoConstants holds values that are reused during the flexbox algorithm.
type algoConstants struct {
	style           *Style
	ctx             layoutCtx
	dir             FlexDirection
	layoutDirection Direction
	isRow           bool
	isColumn        bool
	isWrap          bool
	isWrapReverse   bool
	toolbarOverflow bool

	minSize Size[optF64]
	maxSize Size[optF64]
	border  Rect[float64]
	padding Rect[float64]
	// contentBoxInset is padding + border + scrollbar gutter.
	contentBoxInset   Rect[float64]
	scrollbarGutter   Point[float64]
	isScrollContainer bool
	gap               Size[float64]
	alignItems        AlignItems
	alignContent      AlignContent
	justifyContent    JustifyContent

	// nodeOuterSize/nodeInnerSize are the border-box/content-box sizes of
	// the node being laid out (if known).
	nodeOuterSize Size[optF64]
	nodeInnerSize Size[optF64]
	// knownMainSizeIsDefinite is false when the parent imposes a main size
	// that is derived from the node's own content.
	// https://www.w3.org/TR/css-flexbox-1/#definite-sizes
	knownMainSizeIsDefinite bool
	hasDefiniteMainSize     bool
	hasDefiniteCrossSize    bool
	// crossAxisAvailableSpaceIsDefinite: the cross-axis space that
	// non-stretched items are fit-content sized into is definite.
	crossAxisAvailableSpaceIsDefinite bool

	containerSize      Size[float64]
	innerContainerSize Size[float64]
	// linesReachFar is flexLine.reachesFar for the lines in the cross axis.
	linesReachFar bool
	// frame holds the edges of the container of size containerSize. It is set
	// once that size is final, before any item is positioned.
	frame boxFrame

	innerFeedForward feedForwardCtx
	totalFlexItems   int
	softLineWeak     bool
}

// computeFlexboxLayout computes the layout of a flex container.
func (t *Tree) computeFlexboxLayout(node NodeID, inputs layoutInput) layoutOutput {
	knownDimensions := inputs.knownDimensions
	parentSize := inputs.parentSize
	style := &t.nodes[node].style
	effScale := t.effScale()

	aspectRatio := style.aspectRatioOpt()
	padding := resolveRectOrZero(style.Padding, parentSize.Width, effScale)
	border, _ := resolveBorder(style.Border, parentSize.Width, t.activeRoundingScale)
	paddingBorderSum := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float64]
	if style.BoxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSum
	}

	minSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MinSize, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	maxSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MaxSize, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	clampedStyleSize := sizeNone
	if inputs.sizingMode == sizingModeInherentSize {
		clampedStyleSize = sizeMaybeClamp(
			sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.Size, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment)),
			minSize, maxSize)
	}

	// If both min and max in an axis are set and max <= min then this
	// determines the size in that axis.
	minMaxDefinite := func(lo, hi optF64) optF64 {
		if lo.isSome() && hi.isSome() && hi <= lo {
			return lo
		}
		return none
	}
	minMaxDefiniteSize := Size[optF64]{
		Width:  minMaxDefinite(minSize.Width, maxSize.Width),
		Height: minMaxDefinite(minSize.Height, maxSize.Height),
	}

	// The size of the container is floored by the padding and border.
	styledBasedKnownDimensions := sizeOr(knownDimensions,
		sizeMaybeMax(sizeOr(minMaxDefiniteSize, clampedStyleSize), optSize(paddingBorderSum)))

	// Short-circuit if the container's size is fully determined and only its
	// size has been requested.
	if inputs.runMode == runModeComputeSize {
		if styledBasedKnownDimensions.Width.isSome() && styledBasedKnownDimensions.Height.isSome() {
			return outputFromOuterSize(Size[float64]{
				Width:  float64(styledBasedKnownDimensions.Width),
				Height: float64(styledBasedKnownDimensions.Height),
			})
		}
		// Also short-circuit if only the (known) width has been requested.
		if inputs.axis == requestedAxisHorizontal && styledBasedKnownDimensions.Width.isSome() {
			return outputFromOuterSize(Size[float64]{Width: float64(styledBasedKnownDimensions.Width)})
		}
	}

	// Normalize the definiteness flags: they only apply to dimensions which
	// were passed in as known by the parent. Dimensions resolved from the
	// node's own style are always definite.
	knownDimensionsAreDefinite := Size[bool]{
		Width:  inputs.knownDimensionsAreDefinite.Width || knownDimensions.Width.isNone(),
		Height: inputs.knownDimensionsAreDefinite.Height || knownDimensions.Height.isNone(),
	}

	var innerFF feedForwardCtx
	if inputs.runMode == runModePerformLayout && len(t.observedConstraints) > 0 && t.curFeedForward.valid {
		selfFF := refineSelfFeedForward(style, inputs, t.curFeedForward, paddingBorderSum, effScale)
		innerFF = toInnerFeedForward(style, selfFF, paddingBorderSum, effScale)
	}

	inputs.knownDimensions = styledBasedKnownDimensions
	inputs.knownDimensionsAreDefinite = knownDimensionsAreDefinite
	return t.computePreliminary(node, inputs, innerFF)
}

// computePreliminary runs the flexbox algorithm proper.
func (t *Tree) computePreliminary(node NodeID, inputs layoutInput, innerFF feedForwardCtx) layoutOutput {
	knownDimensions := inputs.knownDimensions
	runMode := inputs.runMode

	// Define some general constants we will need for the remainder of the
	// algorithm.
	constants := t.computeConstants(&t.nodes[node].style, knownDimensions, inputs.knownDimensionsAreDefinite, inputs.parentSize, inputs.availableSpace)
	constants.innerFeedForward = innerFF
	constants.ctx = inputs.ctx
	dir := constants.dir

	// A container with no children has no flex items or lines.
	if len(t.nodes[node].children) == 0 {
		return t.computeEmptyContainerLayout(inputs, &constants)
	}

	// 9. Flex Layout Algorithm

	// 9.1. Initial Setup
	// 1. Generate anonymous flex items as described in §4 Flex Items.
	flexItems := t.generateAnonymousFlexItems(node, &constants)
	defer func() { t.putItems(flexItems) }()
	constants.totalFlexItems = len(flexItems)

	// 9.2. Line Length Determination
	// 2. Determine the available main and cross space for the flex items.
	availableSpace := determineAvailableSpace(knownDimensions, inputs.availableSpace, &constants)

	// 3. Determine the flex base size and hypothetical main size of each item.
	t.determineFlexBaseSize(&constants, availableSpace, flexItems)
	t.prepareFlexFeedForward(node, &constants, flexItems)

	var collapsedNodes []NodeID
	if t.nodes[node].style.ToolbarOverflow {
		flexItems, collapsedNodes = t.partitionToolbarItems(node, &constants, availableSpace, flexItems, runMode)
		if collapsedNodes != nil {
			defer t.putToolbarNodes(collapsedNodes)
		}
	}

	// 4. Determine the main size of the flex container. This has already
	// been done as part of computeConstants (constants.nodeInnerSize).

	// 9.3. Main Size Determination
	// 5. Collect flex items into flex lines.
	flexLines := collectFlexLines(&constants, availableSpace, flexItems, t.getLines())
	defer func() { t.putLines(flexLines) }()

	// If the container size is undefined, determine the container's main
	// size and then re-resolve gaps based on the newly determined size.
	if innerMainSize := constants.nodeInnerSize.main(dir); innerMainSize.isSome() {
		constants.innerContainerSize.setMain(dir, float64(innerMainSize))
		constants.containerSize.setMain(dir, float64(constants.nodeOuterSize.main(dir)))
	} else {
		// Sets constants.containerSize and constants.innerContainerSize.
		t.determineContainerMainSize(availableSpace, flexLines, &constants)
		constants.nodeInnerSize.setMain(dir, some(constants.innerContainerSize.main(dir)))
		constants.nodeOuterSize.setMain(dir, some(constants.containerSize.main(dir)))

		// Re-resolve percentage gaps.
		style := &t.nodes[node].style
		innerContainerSize := constants.innerContainerSize.main(dir)
		newGap := style.Gap.main(dir).maybeResolve(some(innerContainerSize), t.effScale()).unwrapOr(0)
		constants.gap.setMain(dir, newGap)
	}

	// If only the container's main size has been requested then we are
	// done: nothing below changes it. This avoids measuring the cross size
	// of every item.
	if runMode == runModeComputeSize && dir.mainAxisIsRequestedAxis(inputs.axis) {
		var size Size[float64]
		size.setMain(dir, constants.containerSize.main(dir))
		return outputFromOuterSize(size)
	}

	// 6. Resolve the flexible lengths of all the flex items to find their
	// used main size.
	for i := range flexLines {
		t.resolveFlexibleLengths(&flexLines[i], &constants, availableSpace)
		if constants.innerFeedForward.valid && t.hasObservedInSubtree(node) {
			t.resolveFlexSoftMain(&flexLines[i], &constants, availableSpace)
		}
	}

	// 9.4. Cross Size Determination
	// 7. Determine the hypothetical cross size of each item.
	for i := range flexLines {
		t.determineHypotheticalCrossSize(&flexLines[i], &constants, knownDimensions, availableSpace)
	}

	// Calculate child baselines (only if they are needed).
	t.calculateChildrenBaseLines(knownDimensions, availableSpace, flexLines, &constants)

	// 8. Calculate the cross size of each flex line.
	calculateCrossSize(flexLines, knownDimensions, &constants)

	// 9. Handle 'align-content: stretch'.
	linesFillCross := handleAlignContentStretch(flexLines, knownDimensions, &constants)

	// 10. Collapse visibility:collapse items. (Not implemented upstream.)

	// 11. Determine the used cross size of each flex item.
	t.determineUsedCrossSize(flexLines, &constants)

	// 9.5. Main-Axis Alignment
	// 12. Distribute any remaining free space.
	distributeRemainingFreeSpace(flexLines, &constants)

	// 9.6. Cross-Axis Alignment
	// 13. Resolve cross-axis auto margins (also includes 14).
	resolveCrossAxisAutoMargins(flexLines, &constants)

	// 15. Determine the flex container's used cross size.
	totalLineCrossSize := determineContainerCrossSize(flexLines, knownDimensions, &constants)

	// If the caller does not need a full layout we are done.
	if runMode == runModeComputeSize {
		return outputFromOuterSize(constants.containerSize)
	}

	// 16. Align all flex lines per align-content.
	alignFlexLinesPerAlignContent(flexLines, &constants, totalLineCrossSize, linesFillCross)

	// The startmost item in a column is visited first. In a row the
	// selected item's vertical position is independent of its siblings'
	// final main-axis offsets. Both cases need just one child query.
	first := flexBaselineItem(flexLines, &constants)
	inflowOverflowRect := t.finalLayoutPass(flexLines, &constants, first, runMode)
	firstVerticalBaseline := none
	if first != nil {
		firstVerticalBaseline = some(first.baseline)
	}
	if runMode == runModeBaseline {
		return outputFromSizes(constants.containerSize, Rect[float64]{}, firstVerticalBaseline)
	}

	// Collect the out-of-flow children; they are laid out by the
	// out-of-flow positioning pass (computeOOFLayout) after this algorithm.
	candidates := t.collectOOFCandidates(node, &constants, t.getCandidates())

	absolutePositionInset := constants.border
	if constants.layoutDirection.isRTL() {
		absolutePositionInset.Left += constants.scrollbarGutter.X
	} else {
		absolutePositionInset.Right += constants.scrollbarGutter.X
	}
	absolutePositionInset.Bottom += constants.scrollbarGutter.Y
	absolutePositionArea := sizeSub(constants.containerSize, sumAxes(absolutePositionInset))

	// Hidden layout for display:none children.
	for order, child := range t.childIDs(node) {
		if t.nodes[child].style.Display == DisplayNone {
			hiddenLayout := layoutWithOrder64(uint32(order))
			t.setUnroundedLayout(child, &hiddenLayout, Point[float64]{})
			t.setPhysBorder(child, Rect[int32]{})
			t.layoutChild(runModePerformLayout, child, sizeNone, sizeNone, maxContentSize64, sizingModeContentSize, 0)
		}
	}
	for _, child := range collapsedNodes {
		t.computeCollapsedChildLayout(child)
	}

	output := outputFromSizes(constants.containerSize, inflowOverflowRect, firstVerticalBaseline)
	output.oofCandidates = candidates
	output.oofPositioningArea = newOOFPositioningArea(absolutePositionArea, &constants.frame)
	output.hasOOFPositioningArea = true
	return output
}

// computeEmptyContainerLayout computes the layout of a flex container with
// no children: the remainder of computePreliminary with zero items.
func (t *Tree) computeEmptyContainerLayout(inputs layoutInput, constants *algoConstants) layoutOutput {
	dir := constants.dir
	availableSpace := determineAvailableSpace(inputs.knownDimensions, inputs.availableSpace, constants)

	if innerMainSize := constants.nodeInnerSize.main(dir); innerMainSize.isSome() {
		outerMainSize := float64(innerMainSize) + mainAxisSum(constants.contentBoxInset, dir)
		constants.innerContainerSize.setMain(dir, float64(innerMainSize))
		constants.containerSize.setMain(dir, outerMainSize)
	} else {
		t.determineContainerMainSize(availableSpace, nil, constants)
	}

	if inputs.runMode == runModeComputeSize && dir.mainAxisIsRequestedAxis(inputs.axis) {
		var size Size[float64]
		size.setMain(dir, constants.containerSize.main(dir))
		return outputFromOuterSize(size)
	}

	_ = determineContainerCrossSize(nil, inputs.knownDimensions, constants)

	output := outputFromOuterSize(constants.containerSize)
	output.hasOOFPositioningArea = true
	return output
}

// resolveNormalAlignment resolves `normal`, which behaves as `stretch` for
// flex items. https://www.w3.org/TR/css-align-3/#align-flex
func resolveNormalAlignment(a AlignItems) AlignItems {
	if a.keyword() == AlignItemsNormal {
		return AlignItemsStretch
	}
	return a
}

// computeConstants computes constants that are reused during the flexbox
// algorithm.
func (t *Tree) computeConstants(style *Style, knownDimensions Size[optF64], knownDimensionsAreDefinite Size[bool], parentSize Size[optF64], availableSpace Size[availableSpace64]) algoConstants {
	dir := style.FlexDirection
	isRow := dir.isRow()
	isColumn := dir.isColumn()
	isWrap := style.FlexWrap.isMultiLine()
	isWrapReverse := style.FlexWrap.isReverse()
	if style.ToolbarOverflow {
		// Toolbar overflow is strictly single-line; overflowing items collapse
		// instead of wrapping onto additional flex lines.
		isWrap = false
		isWrapReverse = false
	}

	effScale := t.effScale()
	aspectRatio := style.aspectRatioOpt()
	padding := resolveRectOrZero(style.Padding, parentSize.Width, effScale)
	border, _ := resolveBorder(style.Border, parentSize.Width, t.activeRoundingScale)
	paddingBorderSum := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float64]
	if style.BoxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSum
	}

	// `normal` behaves as `stretch` for flex items. It is resolved once here
	// so that items with an auto align-self are also resolved.
	alignItems := resolveNormalAlignment(style.AlignItems)
	// `normal` behaves as `stretch` for flex containers. In the main axis
	// `stretch` behaves as `flex-start`, so a normal justify-content is
	// resolved straight to flex-start.
	// https://www.w3.org/TR/css-align-3/#distribution-flex
	alignContent := style.AlignContent
	if alignContent.keyword() == AlignContentNormal {
		alignContent = AlignContentStretch
	}
	justifyContent := style.JustifyContent
	if justifyContent.keyword() == AlignContentNormal {
		justifyContent = AlignContentFlexStart
	}
	layoutDirection := style.Direction

	// Scrollbar gutters are reserved for Overflow::Scroll. The axes are
	// transposed: a node that scrolls vertically needs horizontal space.
	var scrollbarGutter Point[float64]
	if style.Overflow.Y == OverflowScroll {
		scrollbarGutter.X = float64(style.ScrollbarWidth) * effScale
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarGutter.Y = float64(style.ScrollbarWidth) * effScale
	}
	isScrollContainer := style.Overflow.X.isScrollContainer() || style.Overflow.Y.isScrollContainer()
	contentBoxInset := addScrollbars(rectAdd(padding, border), scrollbarGutter, layoutDirection)

	nodeOuterSize := knownDimensions
	nodeInnerSize := sizeMaybeSub(nodeOuterSize, optSize(sumAxes(contentBoxInset)))
	knownMainSizeIsDefinite := knownDimensionsAreDefinite.main(dir)
	hasDefiniteMainSize := knownMainSizeIsDefinite && knownDimensions.main(dir).isSome()
	hasDefiniteCrossSize := knownDimensionsAreDefinite.cross(dir) && knownDimensions.cross(dir).isSome()
	crossAxisAvailableSpaceIsDefinite := hasDefiniteCrossSize || availableSpace.cross(dir).Kind == AvailableDefinite
	gapContext := Size[optF64]{Width: some(nodeInnerSize.Width.unwrapOr(0)), Height: some(nodeInnerSize.Height.unwrapOr(0))}
	gap := resolveSizeOrZero(style.Gap, gapContext, effScale)

	return algoConstants{
		style:                             style,
		dir:                               dir,
		layoutDirection:                   layoutDirection,
		isRow:                             isRow,
		isColumn:                          isColumn,
		isWrap:                            isWrap,
		isWrapReverse:                     isWrapReverse,
		toolbarOverflow:                   style.ToolbarOverflow,
		minSize:                           sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MinSize, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment)),
		maxSize:                           sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MaxSize, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment)),
		border:                            border,
		padding:                           padding,
		gap:                               gap,
		contentBoxInset:                   contentBoxInset,
		scrollbarGutter:                   scrollbarGutter,
		isScrollContainer:                 isScrollContainer,
		alignItems:                        alignItems,
		alignContent:                      alignContent,
		justifyContent:                    justifyContent,
		nodeOuterSize:                     nodeOuterSize,
		nodeInnerSize:                     nodeInnerSize,
		knownMainSizeIsDefinite:           knownMainSizeIsDefinite,
		hasDefiniteMainSize:               hasDefiniteMainSize,
		hasDefiniteCrossSize:              hasDefiniteCrossSize,
		crossAxisAvailableSpaceIsDefinite: crossAxisAvailableSpaceIsDefinite,
	}
}

// resolveRelativeInset resolves a relative item's inset to a single offset
// in the container's flex axes, accounting for flex and writing direction.
func resolveRelativeInset(inset Rect[optF64], constants *algoConstants) Size[float64] {
	dir := constants.dir
	isRTLRow := dir.isRow() && constants.layoutDirection.isRTL()
	isRTLColumn := dir.isColumn() && constants.layoutDirection.isRTL()
	var main, cross float64
	if isRTLRow {
		main = inset.mainEnd(dir).or(-inset.mainStart(dir)).unwrapOr(0)
	} else {
		main = inset.mainStart(dir).or(-inset.mainEnd(dir)).unwrapOr(0)
	}
	if isRTLColumn {
		cross = (-inset.crossEnd(dir)).or(inset.crossStart(dir)).unwrapOr(0)
	} else {
		cross = inset.crossStart(dir).or(-inset.crossEnd(dir)).unwrapOr(0)
	}
	var out Size[float64]
	out.setMain(dir, main)
	out.setCross(dir, cross)
	return out
}

// generateAnonymousFlexItems generates the flex items of a container.
//
// 9.1. Initial Setup: https://www.w3.org/TR/css-flexbox-1/#algo-anon-box
func (t *Tree) generateAnonymousFlexItems(node NodeID, constants *algoConstants) []flexItem {
	// Percentage sizes of items resolve against the container's inner size
	// only if that size is definite.
	percentResolutionSize := constants.nodeInnerSize
	if !constants.knownMainSizeIsDefinite {
		percentResolutionSize.setMain(constants.dir, none)
	}
	effScale := t.effScale()

	flexItems := t.getItems()
	for index, child := range t.childIDs(node) {
		childStyle := &t.nodes[child].style
		if childStyle.Position == PositionAbsolute || childStyle.Display == DisplayNone {
			continue
		}
		aspectRatio := childStyle.aspectRatioOpt()
		padding := resolveRectOrZero(childStyle.Padding, constants.nodeInnerSize.Width, effScale)
		border, physBorder := resolveBorder(childStyle.Border, constants.nodeInnerSize.Width, t.activeRoundingScale)
		var boxSizingAdjustment Size[float64]
		if childStyle.BoxSizing == ContentBox {
			boxSizingAdjustment = sumAxes(rectAdd(padding, border))
		}

		// Every in-flow node is position: relative in this port.
		inset := Rect[optF64]{
			Left:   childStyle.Inset.Left.maybeResolve(constants.nodeInnerSize.Width, effScale),
			Right:  childStyle.Inset.Right.maybeResolve(constants.nodeInnerSize.Width, effScale),
			Top:    childStyle.Inset.Top.maybeResolve(constants.nodeInnerSize.Height, effScale),
			Bottom: childStyle.Inset.Bottom.maybeResolve(constants.nodeInnerSize.Height, effScale),
		}

		flexItems = append(flexItems, flexItem{
			node:          child,
			order:         uint32(index),
			tbKind:        childStyle.ToolbarItemKind,
			tbPriority:    childStyle.ToolbarPriority,
			size:          sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.Size, percentResolutionSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment)),
			sizeStyle:     childStyle.Size,
			minSize:       sizeMaybeAdd(resolveSize(childStyle.MinSize, percentResolutionSize, effScale), optSize(boxSizingAdjustment)),
			maxSize:       sizeMaybeAdd(resolveSize(childStyle.MaxSize, percentResolutionSize, effScale), optSize(boxSizingAdjustment)),
			aspectRatio:   aspectRatio,
			relativeInset: resolveRelativeInset(inset, constants),
			margin:        resolveRectOrZero(childStyle.Margin, constants.nodeInnerSize.Width, effScale),
			marginIsAuto: Rect[bool]{
				Left:   childStyle.Margin.Left.IsAuto(),
				Right:  childStyle.Margin.Right.IsAuto(),
				Top:    childStyle.Margin.Top.IsAuto(),
				Bottom: childStyle.Margin.Bottom.IsAuto(),
			},
			padding:    padding,
			border:     border,
			physBorder: physBorder,
			alignSelf: resolveNormalAlignment(childStyle.AlignSelf.resolve(constants.alignItems)).
				resolveSelfRelative(childStyle.Direction, constants.layoutDirection, constants.isColumn),
			overflow:       childStyle.Overflow,
			scrollbarWidth: float64(childStyle.ScrollbarWidth) * effScale,
			flexGrow:       float64(childStyle.FlexGrow),
			flexShrink:     float64(childStyle.FlexShrink),
		})
	}
	return flexItems
}

// determineAvailableSpace determines the available main and cross space for
// the flex items.
//
// 9.2. Line Length Determination: https://www.w3.org/TR/css-flexbox-1/#algo-available
//
// For each dimension, if that dimension of the flex container's content box
// is a definite size, use that; if the container is sized under a min or
// max-content constraint, use that constraint; otherwise subtract the
// container's border and padding from its available space (the margins have
// already been subtracted by its parent). This might be infinite.
func determineAvailableSpace(knownDimensions Size[optF64], outerAvailableSpace Size[availableSpace64], constants *algoConstants) Size[availableSpace64] {
	// Min/max/preferred size styles have already been applied to
	// knownDimensions in computeFlexboxLayout.
	var width, height availableSpace64
	if knownDimensions.Width.isSome() {
		width = definite64(f64Max(float64(knownDimensions.Width)-horizontalAxisSum(constants.contentBoxInset), 0))
	} else {
		width = outerAvailableSpace.Width.maybeSubF(horizontalAxisSum(constants.contentBoxInset)).maybeMaxF(0)
	}
	if knownDimensions.Height.isSome() {
		height = definite64(f64Max(float64(knownDimensions.Height)-verticalAxisSum(constants.contentBoxInset), 0))
	} else {
		height = outerAvailableSpace.Height.maybeSubF(verticalAxisSum(constants.contentBoxInset)).maybeMaxF(0)
	}
	return Size[availableSpace64]{Width: width, Height: height}
}

// determineFlexBaseSize determines the flex base size and hypothetical main
// size of each item.
//
// 9.2. Line Length Determination: https://www.w3.org/TR/css-flexbox-1/#algo-main-item
//
//   - A. If the item has a definite used flex basis, that's the flex base size.
//   - B. If the item has an intrinsic aspect ratio, a used flex basis of
//     content, and a definite cross size, the flex base size is calculated
//     from its inner cross size and aspect ratio.
//   - C. If the used flex basis is content or depends on its available
//     space, and the container is being sized under a min-content or
//     max-content constraint, size the item under that constraint.
//   - E. Otherwise, size the item into the available space using its used
//     flex basis in place of its main size, treating content as max-content.
//
// When determining the flex base size the item's min and max main sizes are
// ignored, and the content box is not floored at zero.
// computeFlexItemCrossSizing computes the cross-axis inputs and transferred
// min/max sizes needed to measure a flex item during flex base size or deferred
// automatic minimum size resolution.
func computeFlexItemCrossSizing(child *flexItem, constants *algoConstants, availableSpace Size[availableSpace64], effScale float64) (
	childParentSize Size[optF64],
	crossAxisAvailableSpace availableSpace64,
	childKnownDimensions Size[optF64],
	transferredMinSize Size[optF64],
	transferredMaxSize Size[optF64],
	childCrossSizeIsDefinite bool,
) {
	dir := constants.dir
	// Parent size for child sizing.
	crossAxisParentSize := constants.nodeInnerSize.cross(dir)
	childParentSize = sizeNone
	childParentSize.setCross(dir, crossAxisParentSize)

	// Available space for child sizing (excluding the child's margins).
	// Min/max sizes transferred through the aspect ratio are taken into
	// account here: https://github.com/w3c/csswg-drafts/issues/10997
	transferredMinSize = maybeApplyAspectRatio(child.minSize, child.aspectRatio, effScale)
	transferredMaxSize = maybeApplyAspectRatio(child.maxSize, child.aspectRatio, effScale)
	childMinCross := transferredMinSize.cross(dir)
	childMaxCross := transferredMaxSize.cross(dir)

	// Clamp available space by min- and max- size.
	switch cross := availableSpace.cross(dir); cross.Kind {
	case AvailableDefinite:
		crossAxisAvailableSpace = definite64(maybeClampF(
			f64Max(crossAxisParentSize.unwrapOr(cross.Value)-crossAxisSum(child.margin, dir), 0),
			childMinCross, childMaxCross))
	case AvailableMinContent:
		if childMinCross.isSome() {
			crossAxisAvailableSpace = definite64(float64(childMinCross))
		} else {
			crossAxisAvailableSpace = minContent64()
		}
	default:
		if childMaxCross.isSome() {
			crossAxisAvailableSpace = definite64(float64(childMaxCross))
		} else {
			crossAxisAvailableSpace = maxContent64()
		}
	}

	// Known dimensions for child sizing.
	childCrossSizeIsDefinite = child.size.cross(dir).isSome()
	childKnownDimensions = child.size.withMain(dir, none)
	// Clamp the definite cross size by the cross min/max sizes so that
	// sizes transferred through an aspect ratio use the used cross size.
	childKnownDimensions.setCross(dir, childKnownDimensions.cross(dir).maybeClamp(transferredMinSize.cross(dir), transferredMaxSize.cross(dir)))
	if child.alignSelf == AlignItemsStretch &&
		!child.marginIsAuto.crossStart(dir) &&
		!child.marginIsAuto.crossEnd(dir) &&
		childKnownDimensions.cross(dir).isNone() {
		childKnownDimensions.setCross(dir, crossAxisAvailableSpace.intoOption())
		// The cross size of a stretched item is definite if the
		// container has a definite cross size.
		// https://www.w3.org/TR/css-flexbox-1/#definite-sizes
		childCrossSizeIsDefinite = !constants.isWrap && constants.hasDefiniteCrossSize && crossAxisParentSize.isSome()
	}
	return childParentSize, crossAxisAvailableSpace, childKnownDimensions, transferredMinSize, transferredMaxSize, childCrossSizeIsDefinite
}

// geAutoMinBound reports whether v dominates any automatic minimum main
// size bounded above by upper (R <= upper) in f64Max(v, R) with bit-identical
// results, including signed-zero semantics.
func geAutoMinBound(v, upper float64) bool {
	return v > upper || (v == upper && v != 0)
}

// resolveAutoMinMainSize computes and caches a flex item's automatic minimum
// main size on first demand when an upper bound alone was insufficient.
func (t *Tree) resolveAutoMinMainSize(child *flexItem, constants *algoConstants, availableSpace Size[availableSpace64]) float64 {
	if !child.autoMinPending {
		return child.resolvedMinimumMainSize
	}
	dir := constants.dir
	childParentSize, crossAxisAvailableSpace, childKnownDimensions, _, transferredMaxSize, _ := computeFlexItemCrossSizing(child, constants, availableSpace, t.effScale())
	childAvailableSpace := minContentSize64.withCross(dir, crossAxisAvailableSpace)
	minContentMainSize := t.measureChildSize(child.node, childKnownDimensions, childParentSize, childAvailableSpace, sizingModeContentSize, dir.mainAxis(), child.ctx)
	pbMain := sumAxes(rectAdd(child.padding, child.border)).main(dir)
	clampedMinContentSize := maybeMinF(maybeMinF(minContentMainSize, child.size.main(dir)), transferredMaxSize.main(dir))
	child.resolvedMinimumMainSize = f64Max(clampedMinContentSize, pbMain)
	child.autoMinPending = false
	t.verifyFlexAutoMinResolvedCheck(child)
	return child.resolvedMinimumMainSize
}

func (t *Tree) determineFlexBaseSize(constants *algoConstants, availableSpace Size[availableSpace64], flexItems []flexItem) {
	dir := constants.dir
	effScale := t.effScale()

	for i := range flexItems {
		child := &flexItems[i]
		childStyle := &t.nodes[child.node].style

		childParentSize, crossAxisAvailableSpace, childKnownDimensions, transferredMinSize, transferredMaxSize, childCrossSizeIsDefinite := computeFlexItemCrossSizing(child, constants, availableSpace, effScale)

		boxSizingAdjustment := child.boxSizingAdjustment(childStyle).main(dir)
		// Percentage flex basis values resolve against the container's inner
		// main size only if that size is definite.
		percentResolutionMainSize := none
		if constants.knownMainSizeIsDefinite {
			percentResolutionMainSize = constants.nodeInnerSize.main(dir)
		}
		flexBasisStyle := childStyle.FlexBasis
		flexBasis := flexBasisStyle.maybeResolve(percentResolutionMainSize, effScale).maybeAdd(some(boxSizingAdjustment))

		if t.nodes[child.node].observed != 0 {
			basisIsResolved := flexBasis.isSome() || flexBasisStyle.IsAuto() && child.size.main(dir).isSome()
			child.ctx = flexItemCtx(child, childStyle, constants, basisIsResolved, childCrossSizeIsDefinite)
		}

		child.flexBasis = func() float64 {
			// A. If the item has a definite used flex basis, that's the flex
			// base size. An auto flex basis uses the item's main size.
			definiteFlexBasis := flexBasis
			if definiteFlexBasis.isNone() && flexBasisStyle.IsAuto() {
				definiteFlexBasis = child.size.main(dir)
			}
			if definiteFlexBasis.isSome() {
				child.flexBasisIsDefinite = true
				return float64(definiteFlexBasis)
			}

			// B. If the item has an aspect ratio and a definite cross size,
			// the flex base size is that cross size transferred through the
			// aspect ratio (and is therefore definite), provided it stays finite
			// in logical float32 range.
			if childCrossSizeIsDefinite {
				if transferred := transferMainViaAspectRatio(childKnownDimensions.cross(dir), child.aspectRatio, dir.isRow(), effScale); transferred.isSome() {
					child.flexBasisIsDefinite = true
					return float64(transferred)
				}
			}

			// C. Covered by E below, which passes the available space
			// constraint through to the child size computation.
			// D. (Orthogonal flows) not supported.

			// E. Otherwise, size the item into the available space using its
			// used flex basis in place of its main size, treating content as
			// max-content. A definite main available space is mapped to
			// max-content.
			mainAvailable := maxContent64()
			if availableSpace.main(dir).Kind == AvailableMinContent && !constants.toolbarOverflow {
				mainAvailable = minContent64()
			}
			childAvailableSpace := maxContentSize64.withMain(dir, mainAvailable).withCross(dir, crossAxisAvailableSpace)
			child.ffFlags |= ffBasisFromContent
			return t.measureChildSize(child.node, childKnownDimensions, childParentSize, childAvailableSpace, sizingModeContentSize, dir.mainAxis(), child.ctx)
		}()

		// Floor flex-basis by the padding+border sum (floors innerFlexBasis
		// at zero). This seems to violate the spec, which says the content
		// box should not be floored at zero when calculating the flex basis,
		// but it matches both Chrome and Firefox.
		pbMain := mainAxisSum(rectAdd(child.padding, child.border), dir)
		child.flexBasis = f64Max(child.flexBasis, pbMain)

		// The hypothetical main size is the item's flex base size clamped
		// according to its used min and max main sizes (and flooring the
		// content box size at zero).
		child.innerFlexBasis = child.flexBasis - pbMain

		// The parent size in the main axis is not set for this call, as a
		// percentage size in an axis should not contribute to a min-content
		// contribution in that axis. The cross axis keeps its usual values so
		// that wrapping content wraps correctly.
		// See https://drafts.csswg.org/css-sizing-3/#min-percentage-contribution
		styleMinMainSize := child.minSize.main(dir).or(Point[optF64]{
			X: child.overflow.X.maybeIntoAutomaticMinSize(),
			Y: child.overflow.Y.maybeIntoAutomaticMinSize(),
		}.main(dir))

		transferredMaxMain := transferredMaxSize.main(dir)
		if styleMinMainSize.isNone() {
			child.ffFlags |= ffHasAutoMin
		} else {
			child.ffFlags &^= ffHasAutoMin
		}
		if styleMinMainSize.isSome() {
			// Explicit and scroll-container minima can waive the content
			// minimum, but the border box must still contain its insets.
			child.resolvedMinimumMainSize = f64Max(float64(styleMinMainSize), pbMain)
			child.autoMinPending = false
		} else {
			// When capMain = min(child.size.main, transferredMaxSize.main) is
			// finite and exceeds pbMain, the automatic minimum main size R
			// satisfies pbMain <= R <= capMain. Defer probing min-content until
			// a consumer needs the exact value (ADR-097 L2).
			capMain := child.size.main(dir).maybeMin(transferredMaxMain).or(transferredMaxMain)
			if !t.forceEagerAutoMin() && capMain.isSome() && isFinite64(float64(capMain)) && isFinite64(pbMain) {
				u := float64(capMain)
				if u <= pbMain {
					child.resolvedMinimumMainSize = pbMain
					child.autoMinPending = false
				} else {
					child.autoMinUpperBound = u
					child.autoMinPending = true
				}
				t.recordFlexAutoMinCheck(child, childParentSize, crossAxisAvailableSpace, childKnownDimensions, transferredMaxMain, pbMain, dir)
			} else {
				childAvailableSpace := minContentSize64.withCross(dir, crossAxisAvailableSpace)
				minContentMainSize := t.measureChildSize(child.node, childKnownDimensions, childParentSize, childAvailableSpace, sizingModeContentSize, dir.mainAxis(), child.ctx)

				// 4.5. Automatic Minimum Size of Flex Items
				// https://www.w3.org/TR/css-flexbox-1/#min-size-auto
				clampedMinContentSize := maybeMinF(maybeMinF(minContentMainSize, child.size.main(dir)), transferredMaxMain)
				child.resolvedMinimumMainSize = f64Max(clampedMinContentSize, pbMain)
				child.autoMinPending = false
			}
		}

		// Sizes transferred through the aspect ratio clamp the hypothetical
		// main size, but do not participate in resolving flexible lengths or
		// clamping the final size.
		// https://github.com/w3c/csswg-drafts/issues/10997
		var hypotheticalInnerSize float64
		if !child.autoMinPending {
			hypotheticalInnerMinMain := f64Max(maybeMaxF(child.resolvedMinimumMainSize, transferredMinSize.main(dir)), pbMain)
			hypotheticalInnerSize = maybeClampF(child.flexBasis, some(hypotheticalInnerMinMain), transferredMaxMain)
		} else {
			tMin := transferredMinSize.main(dir)
			v := maybeMinF(child.flexBasis, transferredMaxMain)
			switch {
			case tMin.isSome() && float64(tMin) >= child.autoMinUpperBound:
				hypotheticalInnerMinMain := f64Max(float64(tMin), pbMain)
				hypotheticalInnerSize = f64Max(v, hypotheticalInnerMinMain)
				t.verifyFlexHypotheticalMainCheck(child, pbMain, tMin, transferredMaxMain, hypotheticalInnerSize)
			case geAutoMinBound(v, child.autoMinUpperBound):
				hypotheticalInnerSize = v
				t.verifyFlexHypotheticalMainCheck(child, pbMain, tMin, transferredMaxMain, hypotheticalInnerSize)
			default:
				resolvedMin := t.resolveAutoMinMainSize(child, constants, availableSpace)
				hypotheticalInnerMinMain := f64Max(maybeMaxF(resolvedMin, tMin), pbMain)
				hypotheticalInnerSize = maybeClampF(child.flexBasis, some(hypotheticalInnerMinMain), transferredMaxMain)
			}
		}
		hypotheticalOuterSize := hypotheticalInnerSize + mainAxisSum(child.margin, dir)

		child.hypotheticalInnerSize.setMain(dir, hypotheticalInnerSize)
		child.hypotheticalOuterSize.setMain(dir, hypotheticalOuterSize)
	}
}

// innerMainLimits converts the border-box bounds to the same content-box
// coordinates used for line breaking and toolbar overflow.
func (c *algoConstants) innerMainLimits() (optF64, optF64) {
	inset := some(mainAxisSum(c.contentBoxInset, c.dir))
	return c.minSize.main(c.dir).maybeSub(inset).maybeMax(some(0)),
		c.maxSize.main(c.dir).maybeSub(inset).maybeMax(some(0))
}

// collectFlexLines collects flex items into flex lines.
//
// 9.3. Main Size Determination: https://www.w3.org/TR/css-flexbox-1/#algo-line-break
//
// A single-line container collects all items into one line. Otherwise,
// starting from the first uncollected item, consecutive items are collected
// until the next one would not fit into the container's inner main size (an
// item that doesn't fit on its own gets its own line). The size of an item is
// its outer hypothetical main size, which can be negative. Zero-sized items
// are collected onto the end of the previous line even if it is full.
func collectFlexLines(constants *algoConstants, availableSpace Size[availableSpace64], flexItems []flexItem, lines []flexLine) []flexLine {
	// Wrapping requires a definite main size. If the known main size is
	// derived from the container's own content (indefinite) then all items
	// form a single line, matching how the container was sized.
	if !constants.isWrap || !constants.knownMainSizeIsDefinite {
		return append(lines, flexLine{items: flexItems})
	}

	dir := constants.dir
	// A known main size is already clamped and reduced by the insets.
	mainAxisAvailableSpace := availableSpace.main(dir)
	if !constants.hasDefiniteMainSize {
		minInner, maxInner := constants.innerMainLimits()
		switch {
		case maxInner.isSome():
			limit := mainAxisAvailableSpace.intoOption().or(maxInner)
			mainAxisAvailableSpace = definite64(float64(limit.maybeClamp(minInner, maxInner)))
		case !dir.isRow() && mainAxisAvailableSpace.isDefinite():
			// An automatic column grows with its contents.
			mainAxisAvailableSpace = maxContent64()
		default:
			mainAxisAvailableSpace = mainAxisAvailableSpace.maybeMax(minInner)
		}
	}

	switch mainAxisAvailableSpace.Kind {
	case AvailableMaxContent:
		// Under a max-content constraint the items never wrap.
		return append(lines, flexLine{items: flexItems})
	case AvailableMinContent:
		// Under a min-content constraint every wrapping opportunity is
		// taken: each item gets its own line.
		for i := range flexItems {
			lines = append(lines, flexLine{items: flexItems[i : i+1 : i+1]})
		}
		return lines
	}

	limit := mainAxisAvailableSpace.Value
	mainAxisGap := constants.gap.main(dir)
	finiteLimit := limit > 0 && isFinite64(limit)
	for len(flexItems) > 0 {
		// Find the index of the first item in the next line (or the end).
		var lineLength, comp float64
		index := len(flexItems)
		for idx := range flexItems {
			// Gaps only occur between items; add outer size and gap separately so large margins do not swallow gap compensation.
			lineLength, comp = flexNeumaierAdd(lineLength, comp, flexItems[idx].hypotheticalOuterSize.main(dir))
			if idx > 0 && mainAxisGap != 0 {
				lineLength, comp = flexNeumaierAdd(lineLength, comp, mainAxisGap)
			}
			wrapLimit := limit
			if finiteLimit {
				wrapLimit = limit + float64(idx+1)*4e-15*limit
			}
			if lineLength+comp > wrapLimit && idx != 0 {
				index = idx
				break
			}
		}
		lines = append(lines, flexLine{items: flexItems[:index:index]})
		flexItems = flexItems[index:]
	}
	return lines
}

func flexNeumaierAdd(sum, comp, term float64) (float64, float64) {
	nextSum := sum + term
	if math.Abs(sum) >= math.Abs(term) {
		comp += (sum - nextSum) + term
	} else {
		comp += (term - nextSum) + sum
	}
	return nextSum, comp
}

func transferMainViaAspectRatio(cross, ratio optF64, isRow bool, effScale float64) optF64 {
	if cross.isNone() || ratio.isNone() {
		return none
	}
	var transferred float64
	if isRow {
		transferred = float64(cross) * float64(ratio)
	} else {
		transferred = float64(cross) / float64(ratio)
	}
	if !isAspectRatioFinite(transferred, effScale) {
		return none
	}
	return some(transferred)
}

// itemKnownDimensionDefiniteness computes whether each known dimension of an
// item should be treated as definite when laying the item out. A
// post-flexing main size is definite only if the container has a definite
// main size or the item's flex basis is definite.
// See https://www.w3.org/TR/css-flexbox-1/#definite-sizes
func itemKnownDimensionDefiniteness(constants *algoConstants, item *flexItem) Size[bool] {
	dir := constants.dir
	mainIsDefinite := constants.hasDefiniteMainSize || item.flexBasisIsDefinite

	// A cross size is definite if the item is stretched (to the line, whose
	// size is known by final layout), if its cross size style resolved to a
	// definite size, or, for a cross width, if it is fit-content sized
	// against definite available space.
	// (https://www.w3.org/TR/css-sizing-3/#definite)
	hasCrossAutoMargins := item.marginIsAuto.crossStart(dir) || item.marginIsAuto.crossEnd(dir)
	isStretched := !hasCrossAutoMargins && item.alignSelf == AlignItemsStretch && item.sizeStyle.cross(dir).IsAuto()
	crossIsDefinite := isStretched || item.size.cross(dir).isSome() ||
		(!dir.isRow() && constants.crossAxisAvailableSpaceIsDefinite)

	var out Size[bool]
	out.setMain(dir, mainIsDefinite)
	out.setCross(dir, crossIsDefinite)
	return out
}

// determineContainerMainSize determines the container's main size (if not
// already known).
func (t *Tree) determineContainerMainSize(availableSpace Size[availableSpace64], lines []flexLine, constants *algoConstants) {
	dir := constants.dir
	mainContentBoxInset := mainAxisSum(constants.contentBoxInset, dir)

	itemMainLength := func(child *flexItem) float64 {
		paddingBorderSum := mainAxisSum(rectAdd(child.padding, child.border), dir)
		return f64Max(maybeMaxF(child.flexBasis, child.minSize.main(dir)), paddingBorderSum) + mainAxisSum(child.margin, dir)
	}
	longestLineLength := func() float64 {
		var longest float64
		found := false
		for li := range lines {
			line := &lines[li]
			lineMainAxisGap := sumAxisGaps(constants.gap.main(dir), len(line.items))
			var totalTargetSize float64
			for i := range line.items {
				totalTargetSize += itemMainLength(&line.items[i])
			}
			if l := totalTargetSize + lineMainAxisGap; !found || l > longest {
				longest, found = l, true
			}
		}
		return longest
	}

	var outerMainSize float64
	if nodeMain := constants.nodeOuterSize.main(dir); nodeMain.isSome() {
		outerMainSize = float64(nodeMain)
	} else {
		switch mainAvailable := availableSpace.main(dir); {
		case constants.toolbarOverflow:
			outerMainSize = measureToolbarLinesMain(lines, dir, constants.gap.main(dir)) + mainContentBoxInset
		case mainAvailable.Kind == AvailableDefinite:
			size := longestLineLength()
			if len(lines) > 1 {
				size = f64Max(size, mainAvailable.Value)
			}
			outerMainSize = size + mainContentBoxInset
		case mainAvailable.Kind == AvailableMinContent && constants.isWrap:
			outerMainSize = longestLineLength() + mainContentBoxInset
		default:
			// The flex container's max-content size is the largest sum of
			// the (afore-calculated) sizes of all items within a single line.
			var mainSize float64
			effScale := t.effScale()
			for li := range lines {
				line := &lines[li]
				for i := range line.items {
					item := &line.items[i]
					styleMin := item.minSize.main(dir)
					marginSum := mainAxisSum(item.margin, dir)
					stylePreferred := item.size.main(dir)
					styleMax := item.maxSize.main(dir)

					// For row containers the preferred size is included in the
					// clamping basis (matching Chrome and Firefox); for column
					// containers the flex base size alone is (as the spec says).
					// Spec: https://www.w3.org/TR/css-flexbox-1/#intrinsic-item-contributions
					// Issue: https://github.com/w3c/csswg-drafts/issues/1435
					clampingBasis := some(item.flexBasis)
					if constants.isRow {
						clampingBasis = clampingBasis.maybeMax(stylePreferred)
					}
					flexBasisMin, flexBasisMax := none, none
					if item.flexShrink == 0 {
						flexBasisMin = clampingBasis
					}
					if item.flexGrow == 0 {
						flexBasisMax = clampingBasis
					}

					knownMin := styleMin.maybeMax(flexBasisMin).or(flexBasisMin)
					maxMainSize := styleMax.maybeMin(flexBasisMax).or(flexBasisMax).unwrapOr(posInf64)

					var minMainSize float64
					var contentContribution float64
					handled := false
					skipMinMaxBranches := false
					if !item.autoMinPending {
						minMainSize = f64Max(knownMin.unwrapOr(item.resolvedMinimumMainSize), item.resolvedMinimumMainSize)
					} else {
						hi := maybeMaxF(item.autoMinUpperBound, knownMin)
						maxAtMostPreferred := stylePreferred.isSome() && maxMainSize <= float64(stylePreferred)
						var preferredClamped float64
						if maxAtMostPreferred {
							preferredClamped = f64Min(float64(stylePreferred), maxMainSize)
						}
						switch {
						case knownMin.isSome() && geAutoMinBound(float64(knownMin), item.autoMinUpperBound):
							minMainSize = float64(knownMin)
							t.verifyFlexContainerMinMainCheck(item, knownMin, minMainSize)
						case maxAtMostPreferred && geAutoMinBound(preferredClamped, hi):
							contentContribution = preferredClamped + marginSum
							handled = true
							t.verifyFlexContainerBranch1Check(item, knownMin, stylePreferred, maxMainSize, marginSum, contentContribution)
						case maxMainSize > hi && !maxAtMostPreferred:
							skipMinMaxBranches = true
							t.verifyFlexContainerSkipCheck(item, knownMin, stylePreferred, maxMainSize)
						default:
							resolvedMin := t.resolveAutoMinMainSize(item, constants, availableSpace)
							minMainSize = f64Max(knownMin.unwrapOr(resolvedMin), resolvedMin)
						}
					}

					if !handled {
						switch {
						// If the clamping values are such that max <= min, the
						// expensive content size computation can be avoided.
						case !skipMinMaxBranches && stylePreferred.isSome() && (maxMainSize <= minMainSize || maxMainSize <= float64(stylePreferred)):
							contentContribution = f64Max(f64Min(float64(stylePreferred), maxMainSize), minMainSize) + marginSum
						case !skipMinMaxBranches && maxMainSize <= minMainSize:
							contentContribution = minMainSize + marginSum
						case item.isScrollContainer():
							contentContribution = item.flexBasis + marginSum
						case stylePreferred.isSome():
							// A definite preferred main size is the content
							// contribution (floored by padding+border), so
							// measuring the item can be skipped.
							itemPBMain := mainAxisSum(rectAdd(item.padding, item.border), dir)
							innerMainSize := f64Max(float64(stylePreferred), itemPBMain)
							if constants.isRow {
								contentContribution = maybeClampF(innerMainSize+marginSum, styleMin, styleMax)
							} else {
								contentContribution = maybeClampF(f64Max(innerMainSize, item.flexBasis)+marginSum, styleMin, styleMax)
							}
						default:
							// Parent size for child sizing.
							crossAxisParentSize := constants.nodeInnerSize.cross(dir)

							// Available space for child sizing (excluding margins).
							childMinCross := item.minSize.cross(dir)
							childMaxCross := item.maxSize.cross(dir)
							crossAxisAvailableSpace := availableSpace.cross(dir).mapDefinite(func(val float64) float64 {
								return f64Max(crossAxisParentSize.unwrapOr(val)-crossAxisSum(item.margin, dir), 0)
							}).maybeClamp(childMinCross, childMaxCross)

							childAvailableSpace := availableSpace.withCross(dir, crossAxisAvailableSpace)

							// Known dimensions for child sizing. The definite cross
							// size is clamped by the cross min/max sizes, as in
							// determineFlexBaseSize.
							childKnownDimensions := item.size.withMain(dir, none)
							transferredMinSize := maybeApplyAspectRatio(item.minSize, item.aspectRatio, effScale)
							transferredMaxSize := maybeApplyAspectRatio(item.maxSize, item.aspectRatio, effScale)
							childKnownDimensions.setCross(dir, childKnownDimensions.cross(dir).maybeClamp(transferredMinSize.cross(dir), transferredMaxSize.cross(dir)))
							if item.alignSelf == AlignItemsStretch && childKnownDimensions.cross(dir).isNone() {
								childKnownDimensions.setCross(dir, crossAxisAvailableSpace.intoOption())
							}

							// Either the min- or max-content size depending on the
							// constraint we are sizing under.
							measuredMainSize := t.measureChildSize(item.node, childKnownDimensions, constants.nodeInnerSize, childAvailableSpace, sizingModeContentSize, dir.mainAxis(), item.ctx)

							// A known cross size is transferred through the aspect
							// ratio and floors the measured content size.
							transferredMainSize := transferMainViaAspectRatio(childKnownDimensions.cross(dir), item.aspectRatio, constants.isRow, effScale)
							innerMainSize := maybeMaxF(measuredMainSize, transferredMainSize)

							// This is asymmetrical between rows and columns. It was
							// found by trial and error to match Webkit/Firefox (see
							// the flex_basis_unconstraint_row/column fixtures).
							if constants.isRow {
								contentContribution = maybeClampF(innerMainSize+marginSum, styleMin, styleMax)
							} else {
								contentContribution = maybeClampF(f64Max(innerMainSize, item.flexBasis)+marginSum, styleMin, styleMax)
							}
						}
					}

					diff := contentContribution - marginSum - item.flexBasis
					switch {
					case diff > 0:
						item.contentFlexFraction = diff / f64Max(1, item.flexGrow)
					case diff < 0:
						scaledShrinkFactor := f64Max(1, item.flexShrink) * item.innerFlexBasis
						item.contentFlexFraction = diff / scaledShrinkFactor
					default:
						item.contentFlexFraction = 0
					}
				}

				// The spec says to scale by the line's max flex fraction, but
				// neither Chrome nor Firefox implement this, so we don't
				// either.
				//
				// Add each item's flex base size to the product of its flex
				// grow factor (or scaled flex shrink factor, if the fraction
				// is negative) and its flex fraction, then clamp. A wrapping
				// row container is at least as large as its largest item
				// (matching Chrome).
				floorByLargestItem := constants.isWrap && constants.isRow
				var largestItemSize, itemMainSizeSum float64
				for i := range line.items {
					item := &line.items[i]
					flexFraction := item.contentFlexFraction
					var flexContribution float64
					switch {
					case item.contentFlexFraction > 0:
						flexContribution = f64Max(1, item.flexGrow) * flexFraction
					case item.contentFlexFraction < 0:
						scaledShrinkFactor := f64Max(1, item.flexShrink) * item.innerFlexBasis
						if scaledShrinkFactor != 0 {
							flexContribution = scaledShrinkFactor * flexFraction
						}
					}
					size := item.flexBasis + flexContribution + mainAxisSum(item.margin, dir)
					if floorByLargestItem {
						largestItemSize = f64Max(largestItemSize, size)
					}
					itemMainSizeSum += size
				}

				gapSum := sumAxisGaps(constants.gap.main(dir), len(line.items))
				mainSize = f64Max(mainSize, f64Max(largestItemSize, itemMainSizeSum+gapSum))
			}
			outerMainSize = mainSize + mainContentBoxInset
		}
	}

	outerMainSize = f64Max(
		maybeClampF(outerMainSize, constants.minSize.main(dir), constants.maxSize.main(dir)),
		mainContentBoxInset-constants.scrollbarGutter.main(dir))

	innerMainSize := f64Max(outerMainSize-mainContentBoxInset, 0)
	constants.containerSize.setMain(dir, outerMainSize)
	constants.innerContainerSize.setMain(dir, innerMainSize)
	constants.nodeInnerSize.setMain(dir, some(innerMainSize))
}

// resolveFlexibleLengths resolves the flexible lengths of the items of a
// line, setting the main component of each item's targetSize and
// outerTargetSize.
//
// 9.7. Resolving Flexible Lengths: https://www.w3.org/TR/css-flexbox-1/#resolve-flexible-lengths
func (t *Tree) resolveFlexibleLengths(line *flexLine, constants *algoConstants, availableSpace Size[availableSpace64]) {
	dir := constants.dir
	totalMainAxisGap := sumAxisGaps(constants.gap.main(dir), len(line.items))

	// 1. Determine the used flex factor. Sum the outer hypothetical main
	// sizes of all items on the line. If the sum is less than the
	// container's inner main size, use the flex grow factor; otherwise use
	// the flex shrink factor.
	var totalHypotheticalOuterMainSize float64
	for i := range line.items {
		totalHypotheticalOuterMainSize += line.items[i].hypotheticalOuterSize.main(dir)
	}
	usedFlexFactor := totalMainAxisGap + totalHypotheticalOuterMainSize
	innerMain := constants.nodeInnerSize.main(dir)
	growing := usedFlexFactor < innerMain.unwrapOr(0)
	shrinking := usedFlexFactor > innerMain.unwrapOr(0)
	exactlySized := !growing && !shrinking

	// 2. Size inflexible items: freeze, setting the target main size to the
	// hypothetical main size, any item with a zero flex factor, and (when
	// growing) any item whose flex base size exceeds its hypothetical main
	// size, or (when shrinking) is smaller than it.
	for i := range line.items {
		child := &line.items[i]
		innerTargetSize := child.hypotheticalInnerSize.main(dir)
		child.targetSize.setMain(dir, innerTargetSize)

		if exactlySized ||
			(growing && (child.flexGrow == 0 || child.flexBasis > innerTargetSize)) ||
			(shrinking && (child.flexShrink == 0 || child.flexBasis < innerTargetSize)) {
			child.frozen = true
			child.outerTargetSize.setMain(dir, innerTargetSize+mainAxisSum(child.margin, dir))
		}
	}

	if exactlySized {
		line.fillsMain = true
		return
	}

	// 3-4. The first iteration also establishes the initial free space.
	// Both amounts include the gaps exactly once, even after items freeze.
	var initialFreeSpace float64
	for first := true; ; first = false {
		usedSpace := totalMainAxisGap
		var factorSum float64
		for i := range line.items {
			child := &line.items[i]
			if child.frozen {
				usedSpace += child.outerTargetSize.main(dir)
				continue
			}
			usedSpace += child.flexBasis + mainAxisSum(child.margin, dir)
			if growing {
				factorSum += child.flexGrow
			} else {
				factorSum += child.flexShrink
			}
		}
		// All unfrozen items have a positive factor in this direction.
		if factorSum == 0 {
			break
		}
		freeSpace := innerMain.unwrapOr(usedFlexFactor) - usedSpace
		if first {
			initialFreeSpace = freeSpace
		}
		isPartial := false
		if factorSum < 1 {
			if partial := initialFreeSpace * factorSum; math.Abs(partial) < math.Abs(freeSpace) {
				freeSpace, isPartial = partial, true
			}
		}

		// c. Growth uses raw factors. Shrinkage uses the inner basis
		// for its weights, but the raw sum for partial distribution.
		var scaledSum float64
		if shrinking {
			for i := range line.items {
				if child := &line.items[i]; !child.frozen {
					scaledSum += child.innerFlexBasis * child.flexShrink
				}
			}
		}

		// d. Start each iteration from the basis, even when there is
		// no distributable space or all shrink weights are zero.
		distribute := isNormal(freeSpace)
		var totalViolation float64
		for i := range line.items {
			child := &line.items[i]
			if child.frozen {
				continue
			}
			target := child.flexBasis
			if distribute {
				if growing {
					target += freeSpace * (child.flexGrow / factorSum)
				} else if scaledSum > 0 {
					target += freeSpace * (child.innerFlexBasis * child.flexShrink / scaledSum)
				}
			}
			maxMain := child.maxSize.main(dir)
			var clamped float64
			if !child.autoMinPending {
				resolvedMinMain := some(child.resolvedMinimumMainSize)
				clamped = f64Max(maybeClampF(target, resolvedMinMain, maxMain), 0)
			} else {
				v := maybeMinF(target, maxMain)
				if geAutoMinBound(v, child.autoMinUpperBound) || child.autoMinUpperBound <= 0 {
					clamped = f64Max(v, 0)
					t.verifyFlexResolveClampCheck(child, target, maxMain, clamped)
				} else {
					resolvedMin := t.resolveAutoMinMainSize(child, constants, availableSpace)
					clamped = f64Max(maybeClampF(target, some(resolvedMin), maxMain), 0)
				}
			}
			child.violation = clamped - target
			child.targetSize.setMain(dir, clamped)
			child.outerTargetSize.setMain(dir, child.targetSize.main(dir)+mainAxisSum(child.margin, dir))
			totalViolation += child.violation
		}

		// e. Freeze over-flexed items: if the total violation is zero freeze
		// all items; if positive, the items with min violations; if
		// negative, the items with max violations.
		for i := range line.items {
			child := &line.items[i]
			if child.frozen {
				continue
			}
			switch {
			case totalViolation > 0:
				child.frozen = child.violation > 0
			case totalViolation < 0:
				child.frozen = child.violation < 0
			default:
				child.frozen = true
			}
		}
		if totalViolation == 0 {
			// Every item took its share of the whole free space.
			line.fillsMain = !isPartial && (growing || scaledSum > 0 || freeSpace == 0)
			break
		}

		// f. Return to the start of this loop.
	}
}

// isNormal reports whether v is a normal float (Rust's f64::is_normal):
// neither zero, subnormal, infinite nor NaN.
func isNormal(v float64) bool {
	a := math.Abs(v)
	return a >= 2.2250738585072014e-308 && a <= math.MaxFloat64
}

// determineHypotheticalCrossSize determines the hypothetical cross size of
// each item by performing layout with the used main size and the available
// space, treating auto as fit-content.
//
// 9.4. Cross Size Determination: https://www.w3.org/TR/css-flexbox-1/#algo-cross-item
func (t *Tree) determineHypotheticalCrossSize(line *flexLine, constants *algoConstants, nodeSize Size[optF64], availableSpace Size[availableSpace64]) {
	dir := constants.dir
	effScale := t.effScale()
	// A single-line container with a definite cross size gives its line
	// that cross size, whatever the items' hypothetical cross sizes are.
	lineCrossSizeIsKnown := !constants.isWrap && nodeSize.cross(dir).isSome()

	for i := range line.items {
		child := &line.items[i]
		paddingBorderSum := crossAxisSum(rectAdd(child.padding, child.border), dir)

		// An item stretched to a line whose cross size is already known is
		// not measured: its hypothetical cross size would not be used.
		if lineCrossSizeIsKnown && child.isStretched(dir) && !child.participatesInBaselineAlignment(dir) {
			continue
		}

		// The available space passed to the child excludes its margins.
		childAvailableMain := definite64(f64Max(constants.containerSize.main(dir)-mainAxisSum(child.margin, dir), 0))

		// Sizes transferred through the aspect ratio clamp the
		// hypothetical cross size.
		// https://github.com/w3c/csswg-drafts/issues/10997
		transferredMinCross := maybeApplyAspectRatio(child.minSize, child.aspectRatio, effScale).cross(dir)
		transferredMaxCross := maybeApplyAspectRatio(child.maxSize, child.aspectRatio, effScale).cross(dir)

		childCross := child.size.cross(dir).maybeClamp(transferredMinCross, transferredMaxCross).maybeMax(some(paddingBorderSum))

		childAvailableCross := availableSpace.cross(dir).mapDefinite(func(val float64) float64 {
			return f64Max(val-crossAxisSum(child.margin, dir), 0)
		}).maybeClamp(transferredMinCross, transferredMaxCross).maybeMax(some(paddingBorderSum))

		var childInnerCross float64
		if childCross.isSome() {
			childInnerCross = float64(childCross)
		} else {
			var known Size[optF64]
			var available Size[availableSpace64]
			if constants.isRow {
				known = Size[optF64]{Width: some(child.targetSize.Width), Height: childCross}
				available = Size[availableSpace64]{Width: childAvailableMain, Height: childAvailableCross}
			} else {
				known = Size[optF64]{Width: childCross, Height: some(child.targetSize.Height)}
				available = Size[availableSpace64]{Width: childAvailableCross, Height: childAvailableMain}
			}
			out := t.computeChildLayout(child.node, layoutInput{
				runMode:                    runModeComputeSize,
				sizingMode:                 sizingModeContentSize,
				axis:                       dir.crossAxis().requested(),
				ctx:                        child.ctx,
				knownDimensions:            known,
				knownDimensionsAreDefinite: itemKnownDimensionDefiniteness(constants, child),
				parentSize:                 constants.nodeInnerSize,
				availableSpace:             available,
			})
			childInnerCross = f64Max(maybeClampF(out.size.getAbs(dir.crossAxis()), transferredMinCross, transferredMaxCross), paddingBorderSum)
		}
		childOuterCross := childInnerCross + crossAxisSum(child.margin, dir)

		child.hypotheticalInnerSize.setCross(dir, childInnerCross)
		child.hypotheticalOuterSize.setCross(dir, childOuterCross)
	}
}

// calculateChildrenBaseLines calculates the baselines of the items that
// take part in baseline alignment.
func (t *Tree) calculateChildrenBaseLines(nodeSize Size[optF64], availableSpace Size[availableSpace64], flexLines []flexLine, constants *algoConstants) {
	// Only compute baselines for flex rows: baseline alignment is only
	// supported in the cross axis where that axis is also the inline axis.
	if !constants.isRow {
		return
	}
	dir := constants.dir

	for li := range flexLines {
		line := &flexLines[li]
		// With one or zero items participating, baseline alignment is a no-op.
		count := 0
		for i := range line.items {
			if line.items[i].participatesInBaselineAlignment(dir) {
				count++
			}
		}
		if count <= 1 {
			continue
		}

		for i := range line.items {
			child := &line.items[i]
			if !child.participatesInBaselineAlignment(dir) {
				continue
			}

			var known Size[optF64]
			var available Size[availableSpace64]
			if constants.isRow {
				known = Size[optF64]{Width: some(child.targetSize.Width), Height: some(child.hypotheticalInnerSize.Height)}
				available = Size[availableSpace64]{
					Width:  definite64(constants.containerSize.Width),
					Height: availableSpace.Height.maybeSet(nodeSize.Height),
				}
			} else {
				known = Size[optF64]{Width: some(child.hypotheticalInnerSize.Width), Height: some(child.targetSize.Height)}
				available = Size[availableSpace64]{
					Width:  availableSpace.Width.maybeSet(nodeSize.Width),
					Height: definite64(constants.containerSize.Height),
				}
			}
			// The available space passed to the child excludes its margins.
			available.Width = available.Width.maybeSubF(horizontalAxisSum(child.margin)).maybeMaxF(0)
			available.Height = available.Height.maybeSubF(verticalAxisSum(child.margin)).maybeMaxF(0)

			measured := t.computeChildLayout(child.node, layoutInput{
				runMode:                    runModeBaseline,
				ctx:                        child.ctx,
				sizingMode:                 sizingModeContentSize,
				axis:                       requestedAxisBoth,
				knownDimensions:            known,
				knownDimensionsAreDefinite: itemKnownDimensionDefiniteness(constants, child),
				parentSize:                 constants.nodeInnerSize,
				availableSpace:             available,
			})

			height := measured.size.Height
			baseline := childFirstBaseline(measured.firstBaseline, height, child.overflow.Y).unwrapOr(height)
			child.baseline = baseline + child.margin.Top
		}
	}
}

// calculateCrossSize calculates the cross size of each flex line.
//
// 9.4. Cross Size Determination: https://www.w3.org/TR/css-flexbox-1/#algo-cross-line
func calculateCrossSize(flexLines []flexLine, nodeSize Size[optF64], constants *algoConstants) {
	dir := constants.dir
	// If the container is single-line and has a definite cross size, the
	// cross size of the line is the container's inner cross size.
	if !constants.isWrap && nodeSize.cross(dir).isSome() {
		crossAxisPaddingBorder := crossAxisSum(constants.contentBoxInset, dir)
		crossMinSize := constants.minSize.cross(dir)
		crossMaxSize := constants.maxSize.cross(dir)
		flexLines[0].crossSize = nodeSize.cross(dir).maybeClamp(crossMinSize, crossMaxSize).
			maybeSub(some(crossAxisPaddingBorder)).maybeMax(some(0)).unwrapOr(0)
		return
	}

	// Otherwise, for each flex line:
	//  1. Among the items taking part in baseline alignment, find the
	//     largest distances between each item's baseline and its
	//     hypothetical outer cross-start and cross-end edges, and sum them.
	//  2. Among the other items, find the largest outer hypothetical cross
	//     size.
	//  3. The used cross size of the line is the largest of these and zero.
	for li := range flexLines {
		line := &flexLines[li]
		var maxBaseline float64
		for i := range line.items {
			maxBaseline = f64Max(maxBaseline, line.items[i].baseline)
		}
		var crossSize float64
		for i := range line.items {
			child := &line.items[i]
			var v float64
			if child.participatesInBaselineAlignment(dir) {
				v = maxBaseline - child.baseline + child.hypotheticalOuterSize.cross(dir)
			} else {
				v = child.hypotheticalOuterSize.cross(dir)
			}
			crossSize = f64Max(crossSize, v)
		}
		line.crossSize = crossSize
	}

	// A single-line container clamps its line's cross size by its min and
	// max cross sizes.
	if !constants.isWrap {
		crossAxisPaddingBorder := crossAxisSum(constants.contentBoxInset, dir)
		crossMinSize := constants.minSize.cross(dir)
		crossMaxSize := constants.maxSize.cross(dir)
		flexLines[0].crossSize = maybeClampF(flexLines[0].crossSize,
			crossMinSize.maybeSub(some(crossAxisPaddingBorder)),
			crossMaxSize.maybeSub(some(crossAxisPaddingBorder)))
	}
}

// handleAlignContentStretch grows the lines of a container with a definite
// cross size and align-content: stretch so that they fill the container, and
// reports whether it did.
//
// 9.4. Cross Size Determination: https://www.w3.org/TR/css-flexbox-1/#algo-line-stretch
func handleAlignContentStretch(flexLines []flexLine, nodeSize Size[optF64], constants *algoConstants) bool {
	if constants.alignContent != AlignContentStretch {
		return false
	}
	dir := constants.dir
	crossAxisPaddingBorder := crossAxisSum(constants.contentBoxInset, dir)
	crossMinSize := constants.minSize.cross(dir)
	crossMaxSize := constants.maxSize.cross(dir)
	containerMinInnerCross := nodeSize.cross(dir).or(crossMinSize).maybeClamp(crossMinSize, crossMaxSize).
		maybeSub(some(crossAxisPaddingBorder)).maybeMax(some(0)).unwrapOr(0)

	totalCrossAxisGap := sumAxisGaps(constants.gap.cross(dir), len(flexLines))
	linesTotalCross := totalCrossAxisGap
	for i := range flexLines {
		linesTotalCross += flexLines[i].crossSize
	}

	if linesTotalCross >= containerMinInnerCross {
		return false
	}
	remaining := containerMinInnerCross - linesTotalCross
	addition := remaining / float64(len(flexLines))
	for i := range flexLines {
		flexLines[i].crossSize += addition
	}
	return true
}

// determineUsedCrossSize determines the used cross size of each item: a
// stretched item takes the cross size of its line (clamped by its min/max
// cross sizes), other items their hypothetical cross size. This does not
// affect the main size of the item, even if it has an aspect ratio.
//
// 9.4. Cross Size Determination: https://www.w3.org/TR/css-flexbox-1/#algo-stretch
func (t *Tree) determineUsedCrossSize(flexLines []flexLine, constants *algoConstants) {
	dir := constants.dir
	effScale := t.effScale()
	for li := range flexLines {
		line := &flexLines[li]
		lineCrossSize := line.crossSize

		for i := range line.items {
			child := &line.items[i]
			crossMargin := crossAxisSum(child.margin, dir)
			fillsLine := false
			if child.isStretched(dir) {
				childStyle := &t.nodes[child.node].style
				// This usage of max size is an exception to the rule that it
				// transfers through the aspect ratio; Chrome and Firefox
				// agree on this.
				boxSizingAdjustment := child.boxSizingAdjustment(childStyle)
				maxSizeIgnoringAspectRatio := sizeMaybeAdd(resolveSize(childStyle.MaxSize, constants.nodeInnerSize, effScale), optSize(boxSizingAdjustment))
				stretched := lineCrossSize - crossMargin
				target := maybeClampF(stretched, child.minSize.cross(dir), maxSizeIgnoringAspectRatio.cross(dir))
				target = f64Max(target, crossAxisSum(rectAdd(child.padding, child.border), dir))
				child.targetSize.setCross(dir, target)
				fillsLine = target == stretched
			} else {
				child.targetSize.setCross(dir, child.hypotheticalInnerSize.cross(dir))
			}
			outerCross := child.targetSize.cross(dir) + crossMargin
			if fillsLine {
				// (line-margin)+margin may differ from line in the last bit.
				outerCross = lineCrossSize
			}
			child.outerTargetSize.setCross(dir, outerCross)
		}
	}
}

// distributeRemainingFreeSpace distributes positive free space to main-axis
// auto margins (or sets them to zero) and aligns the items along the main
// axis per justify-content.
//
// 9.5. Main-Axis Alignment: https://www.w3.org/TR/css-flexbox-1/#algo-main-align
func distributeRemainingFreeSpace(flexLines []flexLine, constants *algoConstants) {
	dir := constants.dir
	for li := range flexLines {
		line := &flexLines[li]
		totalMainAxisGap := sumAxisGaps(constants.gap.main(dir), len(line.items))
		usedSpace := totalMainAxisGap
		for i := range line.items {
			usedSpace += line.items[i].outerTargetSize.main(dir)
		}
		freeSpace := constants.innerContainerSize.main(dir) - usedSpace
		if line.fillsMain {
			freeSpace = 0 // What is left is the rounding error of the sum.
		}
		if freeSpace > 0 && distributeMainAxisAutoMargins(line.items, freeSpace, dir) {
			freeSpace = 0
		}

		numItems := len(line.items)
		layoutReverse := dir.isReverse()
		gap := constants.gap.main(dir)
		justifyContentMode := applyAlignmentFallback(freeSpace, numItems, constants.justifyContent)

		for i := range line.items {
			index := i
			if layoutReverse {
				index = numItems - 1 - i
			}
			offset := computeAlignmentOffset(freeSpace, numItems, gap, justifyContentMode, layoutReverse, i == 0)
			line.items[index].offsetMain = offset
			if i == 0 {
				line.reachesFar = reachesFarEdge(freeSpace, offset, justifyContentMode)
			}
		}
	}
}

// distributeMainAxisAutoMargins shares freeSpace among the main-axis auto
// margins of items, and reports whether there are any to absorb it.
func distributeMainAxisAutoMargins(items []flexItem, freeSpace float64, dir FlexDirection) bool {
	numAutoMargins := 0
	for i := range items {
		child := &items[i]
		if child.marginIsAuto.mainStart(dir) {
			numAutoMargins++
		}
		if child.marginIsAuto.mainEnd(dir) {
			numAutoMargins++
		}
	}
	if numAutoMargins == 0 {
		return false
	}
	margin := freeSpace / float64(numAutoMargins)
	for i := range items {
		child := &items[i]
		start, end := &child.margin.Left, &child.margin.Right
		if dir.isColumn() {
			start, end = &child.margin.Top, &child.margin.Bottom
		}
		if child.marginIsAuto.mainStart(dir) {
			*start = margin
		}
		if child.marginIsAuto.mainEnd(dir) {
			*end = margin
		}
	}
	return true
}

// reachesFarEdge reports whether content aligned per mode ends at the far edge
// of its container, given the offset of its first subject. mode is the result
// of applyAlignmentFallback.
func reachesFarEdge(freeSpace, firstOffset float64, mode AlignContent) bool {
	return freeSpace == 0 || firstOffset == freeSpace || mode == AlignContentSpaceBetween
}

// resolveCrossAxisAutoMargins resolves cross-axis auto margins: an item with
// auto cross margins gets the line's free cross space distributed to them
// (start margin set to zero if there is none). Other items are aligned per
// align-self (step 14).
//
// 9.6. Cross-Axis Alignment: https://www.w3.org/TR/css-flexbox-1/#algo-cross-margins
func resolveCrossAxisAutoMargins(flexLines []flexLine, constants *algoConstants) {
	dir := constants.dir
	for li := range flexLines {
		line := &flexLines[li]
		lineCrossSize := line.crossSize
		var maxBaseline, maxBaselineToBottomDistance float64
		for i := range line.items {
			child := &line.items[i]
			maxBaseline = f64Max(maxBaseline, child.baseline)
			if child.participatesInBaselineAlignment(dir) {
				maxBaselineToBottomDistance = f64Max(maxBaselineToBottomDistance, child.outerTargetSize.cross(dir)-child.baseline)
			}
		}

		for i := range line.items {
			child := &line.items[i]
			freeSpace := lineCrossSize - child.outerTargetSize.cross(dir)

			switch {
			case child.marginIsAuto.crossStart(dir) && child.marginIsAuto.crossEnd(dir):
				if constants.isRow {
					child.margin.Top = freeSpace / 2
					child.margin.Bottom = freeSpace / 2
				} else {
					child.margin.Left = freeSpace / 2
					child.margin.Right = freeSpace / 2
				}
			case child.marginIsAuto.crossStart(dir):
				if constants.isRow {
					child.margin.Top = freeSpace
				} else {
					child.margin.Left = freeSpace
				}
			case child.marginIsAuto.crossEnd(dir):
				if constants.isRow {
					child.margin.Bottom = freeSpace
				} else {
					child.margin.Right = freeSpace
				}
			default:
				// 14. Align all flex items along the cross axis.
				child.offsetCross = alignFlexItemsAlongCrossAxis(child, freeSpace, maxBaseline, maxBaselineToBottomDistance, constants)
			}
			child.crossAnchor = flexCrossAnchor(child, freeSpace, dir)
		}
	}
}

// flexCrossAnchor returns which cross edges of an item lie on its line's, less
// the margin. A baseline offset can be nonzero even without free space.
func flexCrossAnchor(child *flexItem, freeSpace float64, dir FlexDirection) boxAnchor {
	onlyStartIsAuto := child.marginIsAuto.crossStart(dir) && !child.marginIsAuto.crossEnd(dir)
	switch {
	case freeSpace == 0 && child.offsetCross == 0:
		return anchorBoth
	case onlyStartIsAuto || child.offsetCross == freeSpace:
		return anchorEnd
	}
	return anchorStart
}

// alignFlexItemsAlongCrossAxis aligns an item along the cross axis per
// align-self (when neither cross margin is auto).
//
// 9.6. Cross-Axis Alignment: https://www.w3.org/TR/css-flexbox-1/#algo-cross-align
func alignFlexItemsAlongCrossAxis(child *flexItem, freeSpace, maxBaseline, maxBaselineToBottomDistance float64, constants *algoConstants) float64 {
	crossAxisShouldReverse := constants.isColumn && constants.layoutDirection.isRTL()

	// A safe align-self falls back to Start if the item would overflow its
	// line. https://www.w3.org/TR/css-align-3/#overflow-values
	alignKeyword := child.alignSelf.keyword()
	if child.alignSelf.isSafe() && freeSpace < 0 {
		alignKeyword = AlignItemsStart
	}

	switch alignKeyword {
	case AlignItemsStart:
		if crossAxisShouldReverse {
			return freeSpace
		}
		return 0
	case AlignItemsFlexStart, AlignItemsStretch:
		if constants.isWrapReverse != crossAxisShouldReverse {
			return freeSpace
		}
		return 0
	case AlignItemsEnd:
		if crossAxisShouldReverse {
			return 0
		}
		return freeSpace
	case AlignItemsFlexEnd:
		if constants.isWrapReverse != crossAxisShouldReverse {
			return 0
		}
		return freeSpace
	case AlignItemsCenter:
		return freeSpace / 2
	case AlignItemsBaseline:
		if constants.isRow {
			if constants.isWrapReverse {
				// In a wrap-reverse container the cross axis is flipped, so
				// the baseline group is aligned to the cross-start edge,
				// which is the bottom of the line.
				lineCrossSize := freeSpace + child.outerTargetSize.cross(constants.dir)
				return lineCrossSize - maxBaselineToBottomDistance - child.baseline
			}
			return maxBaseline - child.baseline
		}
		// Until vertical writing modes are supported, baseline alignment
		// only makes sense in rows: treat it as flex-start in columns.
		baselineColumnShouldReverse := crossAxisShouldReverse && !constants.isWrap
		if constants.isWrapReverse != baselineColumnShouldReverse {
			return freeSpace
		}
		return 0
	}
	// Normal is resolved to Stretch and SelfStart/SelfEnd to Start/End when
	// the items are generated.
	return 0
}

// determineContainerCrossSize determines the container's used cross size:
// its definite cross size, or else the sum of the line cross sizes, clamped
// by its min and max cross sizes. It returns the total line cross size.
//
// 9.6. Cross-Axis Alignment: https://www.w3.org/TR/css-flexbox-1/#algo-cross-container
func determineContainerCrossSize(flexLines []flexLine, nodeSize Size[optF64], constants *algoConstants) float64 {
	dir := constants.dir
	totalCrossAxisGap := sumAxisGaps(constants.gap.cross(dir), len(flexLines))
	var totalLineCrossSize float64
	for i := range flexLines {
		totalLineCrossSize += flexLines[i].crossSize
	}

	paddingBorderSum := crossAxisSum(constants.contentBoxInset, dir)
	crossScrollbarGutter := constants.scrollbarGutter.cross(dir)
	minCrossSize := constants.minSize.cross(dir)
	maxCrossSize := constants.maxSize.cross(dir)
	outerContainerSize := f64Max(
		maybeClampF(nodeSize.cross(dir).unwrapOr(totalLineCrossSize+totalCrossAxisGap+paddingBorderSum), minCrossSize, maxCrossSize),
		paddingBorderSum-crossScrollbarGutter)
	innerContainerSize := f64Max(outerContainerSize-paddingBorderSum, 0)

	constants.containerSize.setCross(dir, outerContainerSize)
	constants.innerContainerSize.setCross(dir, innerContainerSize)
	return totalLineCrossSize
}

// alignFlexLinesPerAlignContent aligns the flex lines per align-content.
//
// 9.6. Cross-Axis Alignment: https://www.w3.org/TR/css-flexbox-1/#algo-line-align
//
// linesFillCross reports whether the lines were stretched over the container.
// They also fill one that has just their total size.
func alignFlexLinesPerAlignContent(flexLines []flexLine, constants *algoConstants, totalCrossSize float64, linesFillCross bool) {
	numLines := len(flexLines)
	gap := constants.gap.cross(constants.dir)
	totalCrossAxisGap := sumAxisGaps(gap, numLines)
	freeSpace := constants.innerContainerSize.cross(constants.dir) - totalCrossSize - totalCrossAxisGap
	inset := crossAxisSum(constants.contentBoxInset, constants.dir)
	if linesFillCross || totalCrossSize+totalCrossAxisGap+inset == constants.containerSize.cross(constants.dir) {
		freeSpace = 0
	}
	alignContentMode := applyAlignmentFallback(freeSpace, numLines, constants.alignContent)

	for i := range flexLines {
		index := i
		if constants.isWrapReverse {
			index = numLines - 1 - i
		}
		offset := computeAlignmentOffset(freeSpace, numLines, gap, alignContentMode, constants.isWrapReverse, i == 0)
		flexLines[index].offsetCross = offset
		if i == 0 {
			constants.linesReachFar = reachesFarEdge(freeSpace, offset, alignContentMode)
		}
	}
}

// flexBaselineItem selects the first baseline of the startmost line
// (CSS Flexbox 8.5), in flex order even when positioning in reverse.
func flexBaselineItem(lines []flexLine, c *algoConstants) *flexItem {
	if len(lines) == 0 {
		return nil
	}
	line := &lines[0]
	if c.isWrapReverse {
		line = &lines[len(lines)-1]
	}
	items := line.items
	if len(items) == 0 {
		return nil
	}
	if c.isColumn {
		if c.dir.isReverse() {
			return &items[len(items)-1]
		}
	} else {
		for i := range items {
			if items[i].participatesInBaselineAlignment(c.dir) {
				return &items[i]
			}
		}
	}
	return &items[0]
}

// calculateFlexItem computes an item's baseline before relative offsets.
// Only a final layout also stores its geometry and accumulates overflow.
//
// cursorMain is the main-axis position reached so far in lineItems items,
// isFar is set for the item that ends at the far edge of the content box, and
// lineArea is the line's cross-axis extent.
func (t *Tree) calculateFlexItem(mode runMode, l *flexLine, item *flexItem, cursorMain *float64, lineItems int, isFar bool, lineArea line[float64], totalOverflowRect *Rect[float64], constants *algoConstants) {
	containerSize := constants.containerSize
	dir := constants.dir
	layoutDirection := constants.layoutDirection
	var prevFF feedForwardCtx
	hasFF := mode == runModePerformLayout && len(t.observedConstraints) > 0 && constants.innerFeedForward.valid && item.ffFlags&ffHasObserved != 0
	if hasFF {
		prevFF = t.curFeedForward
		t.curFeedForward = t.buildFlexItemFeedForward(constants, l, item)
	}
	output := t.computeChildLayout(item.node, layoutInput{
		runMode:                    mode,
		ctx:                        item.ctx,
		sizingMode:                 sizingModeContentSize,
		axis:                       requestedAxisBoth,
		knownDimensions:            optSize(item.targetSize),
		knownDimensionsAreDefinite: itemKnownDimensionDefiniteness(constants, item),
		parentSize:                 constants.nodeInnerSize,
		// The available space passed to the child excludes its margins.
		availableSpace: Size[availableSpace64]{
			Width:  definite64(f64Max(containerSize.Width-horizontalAxisSum(item.margin), 0)),
			Height: definite64(f64Max(containerSize.Height-verticalAxisSum(item.margin), 0)),
		},
	})
	if hasFF {
		t.curFeedForward = prevFF
	}
	size := output.size

	flowStartCross := lineArea.start + item.offsetCross + item.margin.crossStart(dir)
	innerBaseline := childFirstBaseline(output.firstBaseline, size.Height, item.overflow.Y).unwrapOr(size.Height)
	if dir.isRow() {
		item.baseline = flowStartCross + innerBaseline
	} else {
		baselineOffsetMain := *cursorMain + item.offsetMain + item.margin.mainStart(dir)
		item.baseline = baselineOffsetMain + innerBaseline
	}

	if mode == runModeBaseline {
		return
	}
	isRTLRow := dir.isRow() && layoutDirection.isRTL()
	mainFrame := constants.frame.main(dir)
	mainArea := mainFrame.flowArea(constants.innerContainerSize.main(dir), isRTLRow)
	mainSettler := newEdgeSettler(mainArea, line[float64]{}, mainFrame, mainFrame.tolerance(lineItems, *cursorMain, size.main(dir)))
	var main line[float64]
	if isRTLRow {
		end := *cursorMain - item.offsetMain - item.margin.mainEnd(dir)
		anchor, start := anchorEnd, end-size.Width
		if isFar {
			anchor, start = anchorBoth, mainArea.start+item.margin.mainStart(dir)
		}
		main = mainSettler.place(anchor, start, end, size.Width)
		*cursorMain = main.start - item.margin.mainStart(dir)
		main = shiftLine(main, -item.relativeInset.main(dir))
	} else {
		start := *cursorMain + item.offsetMain + item.margin.mainStart(dir)
		anchor, end := anchorStart, start+size.main(dir)
		if isFar {
			anchor, end = anchorBoth, mainArea.end-item.margin.mainEnd(dir)
		}
		main = mainSettler.place(anchor, start, end, size.main(dir))
		*cursorMain = main.end + item.margin.mainEnd(dir)
		main = shiftLine(main, item.relativeInset.main(dir))
	}
	crossMargin := line[float64]{start: item.margin.crossStart(dir), end: item.margin.crossEnd(dir)}
	crossFrame := constants.frame.cross(dir)
	crossSettler := newEdgeSettler(lineArea, crossMargin, crossFrame, crossFrame.tolerance(0, lineArea.start, size.cross(dir)))
	crossStart, crossEnd := flowStartCross, flowStartCross+size.cross(dir)
	if item.crossAnchor != anchorStart {
		crossEnd = lineArea.end - crossMargin.end
	}
	if item.crossAnchor == anchorEnd {
		crossStart = crossEnd - size.cross(dir)
	}
	cross := crossSettler.place(item.crossAnchor, crossStart, crossEnd, size.cross(dir))
	cross = shiftLine(cross, item.relativeInset.cross(dir))

	location := Point[float64]{X: main.start, Y: cross.start}
	end := Point[float64]{X: main.end, Y: cross.end}
	if !dir.isRow() {
		location = Point[float64]{X: cross.start, Y: main.start}
		end = Point[float64]{X: cross.end, Y: main.end}
	}
	var scrollbarSize Size[float64]
	if item.overflow.Y == OverflowScroll {
		scrollbarSize.Width = item.scrollbarWidth
	}
	if item.overflow.X == OverflowScroll {
		scrollbarSize.Height = item.scrollbarWidth
	}

	itemLayout := nodeLayout64{
		order:                  item.order,
		size:                   size,
		scrollableOverflowRect: output.scrollableOverflowRect,
		scrollbarSize:          scrollbarSize,
		location:               location,
		padding:                item.padding,
		border:                 item.border,
		margin:                 item.margin,
	}
	t.setUnroundedLayout(item.node, &itemLayout, end)
	t.setPhysBorder(item.node, item.physBorder)

	*totalOverflowRect = rectUnion(*totalOverflowRect, computeScrollableOverflowContribution(
		line[float64]{start: location.X, end: end.X}, line[float64]{start: location.Y, end: end.Y}, size,
		output.scrollableOverflowRect, item.overflow, constants.isScrollContainer, layoutDirection,
		t.nodes[item.node].style.Direction != layoutDirection, &constants.frame))
}

// flexLineArea advances cursorCross over the next of lineCount lines and
// returns the line's cross-axis extent. isFar is set for the line that ends at
// the far edge of the content box.
func flexLineArea(l *flexLine, cursorCross *float64, lineCount int, isFar bool, constants *algoConstants) line[float64] {
	frame := constants.frame.cross(constants.dir)
	isRTLColumn := constants.isColumn && constants.layoutDirection.isRTL()
	content := frame.flowArea(constants.innerContainerSize.cross(constants.dir), isRTLColumn)
	settler := newEdgeSettler(content, line[float64]{}, frame, frame.tolerance(lineCount, *cursorCross, l.crossSize))
	if isRTLColumn {
		end := *cursorCross - l.offsetCross
		anchor, start := anchorEnd, end-l.crossSize
		if isFar {
			anchor, start = anchorBoth, content.start
		}
		area := settler.place(anchor, start, end, l.crossSize)
		*cursorCross = area.start
		return area
	}
	start := *cursorCross + l.offsetCross
	anchor, end := anchorStart, start+l.crossSize
	if isFar {
		anchor, end = anchorBoth, content.end
	}
	area := settler.place(anchor, start, end, l.crossSize)
	*cursorCross = area.end
	return area
}

// calculateLayoutLine performs the final layout of the items of a line.
func (t *Tree) calculateLayoutLine(l *flexLine, lineArea line[float64], overflowRect *Rect[float64], constants *algoConstants) {
	dir := constants.dir
	content := constants.frame.main(dir).content()
	cursorMain := content.start
	if constants.layoutDirection.isRTL() && dir.isRow() {
		cursorMain = content.end
	}

	n := len(l.items)
	for i := range l.items {
		index := i
		if dir.isReverse() {
			index = n - 1 - i
		}
		isFar := l.reachesFar && i == n-1
		t.calculateFlexItem(runModePerformLayout, l, &l.items[index], &cursorMain, n, isFar, lineArea, overflowRect, constants)
	}
}

// finalLayoutPass positions the baseline source or commits all in-flow items.
func (t *Tree) finalLayoutPass(flexLines []flexLine, constants *algoConstants, first *flexItem, mode runMode) Rect[float64] {
	constants.frame = newBoxFrame(constants.containerSize, constants.border,
		scrollbarInset(constants.scrollbarGutter, constants.layoutDirection), constants.padding)
	content := constants.frame.cross(constants.dir).content()
	cursorCross := content.start
	if constants.isColumn && constants.layoutDirection.isRTL() {
		cursorCross = content.end
	}

	var overflowRect Rect[float64]
	n := len(flexLines)
	for i := range flexLines {
		index := i
		if constants.isWrapReverse {
			index = n - 1 - i
		}
		lineArea := flexLineArea(&flexLines[index], &cursorCross, n, constants.linesReachFar && i == n-1, constants)
		if mode == runModeBaseline {
			if first != nil {
				main := constants.frame.main(constants.dir)[frameContentStart]
				t.calculateFlexItem(mode, &flexLines[index], first, &main, 1, false, lineArea, &overflowRect, constants)
			}
			return Rect[float64]{}
		}
		t.calculateLayoutLine(&flexLines[index], lineArea, &overflowRect, constants)
	}

	// A scroll container's own end padding is part of its scrollable
	// overflow region; other boxes do not extend it by their own padding.
	if constants.isScrollContainer {
		endPadding := constants.padding.Right
		if constants.layoutDirection.isRTL() {
			endPadding = constants.padding.Left
		}
		addScrollContainerEndPadding(&overflowRect, &constants.frame, constants.layoutDirection.isRTL(), endPadding, constants.padding.Bottom)
	}
	return overflowRect
}

// collectOOFCandidates collects the absolutely positioned children in
// document order and computes their static positions per the flexbox
// alignment rules. Sizing and positioning happen in the out-of-flow
// positioning pass.
func (t *Tree) collectOOFCandidates(node NodeID, constants *algoConstants, candidates []oofCandidate) []oofCandidate {
	dir := constants.dir

	mainAxisIsHorizontal := constants.isRow
	crossAxisIsHorizontal := !constants.isRow
	mainIsRTL := mainAxisIsHorizontal && constants.layoutDirection.isRTL()
	crossIsRTL := crossAxisIsHorizontal && constants.layoutDirection.isRTL()
	mainAxisFlexStartReversed := dir.isReverse() != mainIsRTL
	crossAxisFlexStartReversed := constants.isWrapReverse != crossIsRTL

	// The static-position area in each axis is the container's content box.
	mainArea := constants.frame.main(dir).content()
	crossArea := constants.frame.cross(dir).content()

	// Main-axis static position (justify-content).
	//
	// Stretch is invalid for justify-content in flexbox and behaves as
	// flex-start (normal has already been resolved to flex-start). The safe
	// keyword is intentionally not applied in the main axis, matching
	// Chrome. start/end are writing-mode relative (they flip for RTL but not
	// for reversed flex directions), whereas flex-start/flex-end and the
	// distributed keywords' fallbacks are flex-relative.
	var mainEdge axisStaticEdge
	switch mainKeyword := constants.justifyContent.keyword(); mainKeyword {
	case AlignContentStart, AlignContentEnd:
		mainStartPosition := (mainKeyword == AlignContentStart) != mainIsRTL
		if mainStartPosition {
			mainEdge = axisStaticEdgeStart
		} else {
			mainEdge = axisStaticEdgeEnd
		}
	case AlignContentSpaceBetween, AlignContentNormal, AlignContentStretch, AlignContentFlexStart:
		if mainAxisFlexStartReversed {
			mainEdge = axisStaticEdgeEnd
		} else {
			mainEdge = axisStaticEdgeStart
		}
	case AlignContentFlexEnd:
		if mainAxisFlexStartReversed {
			mainEdge = axisStaticEdgeStart
		} else {
			mainEdge = axisStaticEdgeEnd
		}
	default: // SpaceEvenly, SpaceAround, Center
		mainEdge = axisStaticEdgeCenter
	}
	mainPosition := axisStaticPosition{area: mainArea, align: alignFromKeyword(mainEdge)}

	// Cross-axis static position (align-self). start/end (and baseline,
	// whose static-position fallback is start) are writing-mode relative:
	// they flip for RTL but not for wrap-reverse. flex-start/flex-end and
	// the stretch fallback are flex-relative.
	crossEdgeFor := func(keyword AlignItems) axisStaticEdge {
		switch keyword {
		case AlignItemsStart, AlignItemsBaseline, AlignItemsEnd:
			startPosition := (keyword != AlignItemsEnd) != crossIsRTL
			if startPosition {
				return axisStaticEdgeStart
			}
			return axisStaticEdgeEnd
		case AlignItemsCenter:
			return axisStaticEdgeCenter
		case AlignItemsFlexEnd:
			if crossAxisFlexStartReversed {
				return axisStaticEdgeStart
			}
			return axisStaticEdgeEnd
		}
		// Stretch (which does not apply to absolutely positioned items, see
		// "Example 3" at https://www.w3.org/TR/css-flexbox-1/#abspos-items)
		// and flex-start. Normal and self-start/self-end have already been
		// resolved.
		if crossAxisFlexStartReversed {
			return axisStaticEdgeEnd
		}
		return axisStaticEdgeStart
	}

	for order, child := range t.childIDs(node) {
		childStyle := &t.nodes[child].style
		if childStyle.Display == DisplayNone || childStyle.Position != PositionAbsolute {
			continue
		}
		alignSelf := resolveNormalAlignment(childStyle.AlignSelf.resolve(constants.alignItems)).
			resolveSelfRelative(childStyle.Direction, constants.layoutDirection, constants.isColumn)

		cross := axisStaticPosition{
			area: crossArea,
			align: axisStaticAlign{
				keyword:  crossEdgeFor(alignSelf.keyword()),
				safety:   alignSelf.Safety(),
				fallback: crossEdgeFor(resolveSelfAlignmentSafety(alignSelf, true)),
			},
		}

		staticPosition := Point[axisStaticPosition]{X: mainPosition, Y: cross}
		if !constants.isRow {
			staticPosition = Point[axisStaticPosition]{X: cross, Y: mainPosition}
		}
		candidates = append(candidates, oofCandidate{node: child, order: uint32(order), staticPosition: staticPosition})
	}
	return candidates
}

// sumAxisGaps returns the total space taken by gaps between numItems items.
func sumAxisGaps(gap float64, numItems int) float64 {
	if numItems <= 1 {
		return 0
	}
	return gap * float64(numItems-1)
}

func hasPercentEdgesAxis(style *Style, axis absoluteAxis) bool {
	if axis == absoluteAxisHorizontal {
		return hasPercentEdgesX(style)
	}
	return hasPercentEdgesY(style)
}

func hasPercentMarginAxis(style *Style, axis absoluteAxis) bool {
	if axis == absoluteAxisHorizontal {
		return style.Margin.Left.Kind == DimPercent || style.Margin.Right.Kind == DimPercent
	}
	return style.Margin.Top.Kind == DimPercent || style.Margin.Bottom.Kind == DimPercent
}

func flexOtherSiblingsInflexible(line *flexLine, self *flexItem) bool {
	for i := range line.items {
		sib := &line.items[i]
		if sib == self {
			continue
		}
		if sib.flexGrow != 0 || sib.flexShrink != 0 {
			return false
		}
	}
	return true
}

func flexAxisPercentUnknowns(style *Style, axis absoluteAxis, innerFF feedForwardCtx) (unknownPB, unknownMargin, unknownPref, unknownMin, unknownMax bool) {
	axisBasis := innerFF.getAbs(axis).basisKnown
	unknownPB = hasPercentEdgesAxis(style, axis) && !innerFF.x.basisKnown
	unknownMargin = hasPercentMarginAxis(style, axis) && !innerFF.x.basisKnown
	unknownPref = axisDimUnknown(style.Size.getAbs(axis), axisBasis, unknownPB, style.BoxSizing)
	unknownMin = axisDimUnknown(style.MinSize.getAbs(axis), axisBasis, unknownPB, style.BoxSizing)
	unknownMax = axisDimUnknown(style.MaxSize.getAbs(axis), axisBasis, unknownPB, style.BoxSizing)
	return unknownPB, unknownMargin, unknownPref, unknownMin, unknownMax
}

func flexItemAspectPolluted(style *Style, dir FlexDirection, aspectRatio optF64, innerFF feedForwardCtx) (pollutedMain, pollutedCross bool) {
	if aspectRatio.isNone() {
		return false, false
	}
	_, _, unkPrefMain, unkMinMain, unkMaxMain := flexAxisPercentUnknowns(style, dir.mainAxis(), innerFF)
	_, _, unkPrefCross, unkMinCross, unkMaxCross := flexAxisPercentUnknowns(style, dir.crossAxis(), innerFF)
	if style.Size.main(dir).IsAuto() && !style.Size.cross(dir).IsAuto() && unkPrefCross {
		pollutedMain = true
	}
	if style.Size.cross(dir).IsAuto() && !style.Size.main(dir).IsAuto() && unkPrefMain {
		pollutedCross = true
	}
	if style.MinSize.main(dir).IsAuto() && !style.MinSize.cross(dir).IsAuto() && unkMinCross {
		pollutedMain = true
	}
	if style.MinSize.cross(dir).IsAuto() && !style.MinSize.main(dir).IsAuto() && unkMinMain {
		pollutedCross = true
	}
	if style.MaxSize.main(dir).IsAuto() && !style.MaxSize.cross(dir).IsAuto() && unkMaxCross {
		pollutedMain = true
	}
	if style.MaxSize.cross(dir).IsAuto() && !style.MaxSize.main(dir).IsAuto() && unkMaxMain {
		pollutedCross = true
	}
	return pollutedMain, pollutedCross
}

func (t *Tree) prepareFlexFeedForward(node NodeID, constants *algoConstants, items []flexItem) {
	if !constants.innerFeedForward.valid || !t.hasObservedInSubtree(node) {
		return
	}
	dir, innerFF := constants.dir, constants.innerFeedForward
	mainFF, crossTight := innerFF.main(dir), innerFF.cross(dir).tight
	multi := constants.toolbarOverflow || constants.isWrap && len(items) > 1
	weak := t.nodes[node].style.Gap.main(dir).Kind == DimPercent && !mainFF.basisKnown
	for i := range items {
		item := &items[i]
		style := &t.nodes[item.node].style
		if t.hasObservedInSubtree(item.node) {
			item.ffFlags |= ffHasObserved
		}
		if item.ffFlags&ffBasisFromContent != 0 || !crossTight && item.aspectRatio.isSome() &&
			style.FlexBasis.IsAuto() && style.Size.main(dir).IsAuto() && style.Size.cross(dir).IsAuto() {
			item.ffFlags |= ffBasisVaries
		}
		unkPB, unkMargin, unkPref, unkMin, unkMax := flexAxisPercentUnknowns(style, dir.mainAxis(), innerFF)
		polluted, _ := flexItemAspectPolluted(style, dir, item.aspectRatio, innerFF)
		if unkPB || unkMargin || unkPref || unkMin || unkMax || polluted ||
			axisDimUnknown(style.FlexBasis, mainFF.basisKnown, unkPB, style.BoxSizing) {
			weak = true
		}
		if multi && (item.ffFlags&ffHasObserved != 0 || !crossTight) && t.flexHypVaries(item, dir) {
			weak = true
		}
	}
	constants.softLineWeak = weak
}

func (t *Tree) flexAutoMinCap(item *flexItem, dir FlexDirection) float64 {
	transferredMax := maybeApplyAspectRatio(item.maxSize, item.aspectRatio, t.effScale()).main(dir)
	capMain := item.size.main(dir).maybeMin(transferredMax).or(transferredMax)
	return f64Max(capMain.unwrapOr(posInf64), mainAxisSum(rectAdd(item.padding, item.border), dir))
}

func (t *Tree) flexHypVaries(item *flexItem, dir FlexDirection) bool {
	if item.ffFlags&ffBasisVaries != 0 {
		return true
	}
	if item.ffFlags&ffHasAutoMin == 0 {
		return false
	}
	minMain := maybeApplyAspectRatio(item.minSize, item.aspectRatio, t.effScale()).main(dir)
	return maybeMaxF(item.flexBasis, minMain) < t.flexAutoMinCap(item, dir)
}

func (t *Tree) flexSoftHyp(item *flexItem, dir FlexDirection, blind bool) float64 {
	if !blind {
		return item.hypotheticalInnerSize.main(dir)
	}
	pbMain := mainAxisSum(rectAdd(item.padding, item.border), dir)
	minMain := maybeApplyAspectRatio(item.minSize, item.aspectRatio, t.effScale()).main(dir)
	maxMain := maybeApplyAspectRatio(item.maxSize, item.aspectRatio, t.effScale()).main(dir)
	basis, floor := item.flexBasis, item.resolvedMinimumMainSize
	if item.ffFlags&ffBasisVaries != 0 {
		basis = pbMain
	}
	if item.ffFlags&ffHasAutoMin != 0 {
		floor = pbMain
	}
	return maybeClampF(basis, some(f64Max(maybeMaxF(floor, minMain), pbMain)), maxMain)
}

func flexSoftBasis(item *flexItem, dir FlexDirection) (basis, inner float64) {
	if item.ffFlags&ffSoftBlind != 0 && item.ffFlags&ffBasisVaries != 0 {
		return mainAxisSum(rectAdd(item.padding, item.border), dir), 0
	}
	return item.flexBasis, item.innerFlexBasis
}

func flexSoftSpace(constants *algoConstants) (float64, bool) {
	mainFF := constants.innerFeedForward.main(constants.dir)
	switch {
	case constants.softLineWeak:
		return 0, false
	case mainFF.tight:
		return float64(constants.nodeInnerSize.main(constants.dir)), true
	}
	return mainFF.max, isFinite64(mainFF.max)
}

func (t *Tree) flexSoftClamp(item *flexItem, constants *algoConstants, availableSpace Size[availableSpace64], target float64) float64 {
	dir := constants.dir
	maxMain := item.maxSize.main(dir)
	if item.ffFlags&ffSoftBlind != 0 && item.ffFlags&ffHasAutoMin != 0 {
		pbMain := mainAxisSum(rectAdd(item.padding, item.border), dir)
		return f64Max(maybeClampF(target, some(pbMain), maxMain), 0)
	}
	if item.autoMinPending {
		if capped := maybeMinF(target, maxMain); geAutoMinBound(capped, item.autoMinUpperBound) {
			return f64Max(capped, 0)
		}
	}
	return f64Max(maybeClampF(target, some(t.resolveAutoMinMainSize(item, constants, availableSpace)), maxMain), 0)
}

func (t *Tree) resolveFlexSoftMain(line *flexLine, constants *algoConstants, availableSpace Size[availableSpace64]) {
	space, ok := flexSoftSpace(constants)
	if !ok {
		return
	}
	dir := constants.dir
	crossTight := constants.innerFeedForward.cross(dir).tight
	gaps := sumAxisGaps(constants.gap.main(dir), len(line.items))
	var hypSum, rigidSum float64
	for i := range line.items {
		item := &line.items[i]
		margin := mainAxisSum(item.margin, dir)
		observed := item.ffFlags&ffHasObserved != 0
		blind := observed || !crossTight && item.ffFlags&(ffBasisVaries|ffHasAutoMin) != 0
		rigidSum += t.flexSoftHyp(item, dir, blind) + margin
		if observed && crossTight && item.flexGrow == 0 && item.flexShrink == 0 {
			blind = false
		}
		if blind {
			item.ffFlags |= ffSoftBlind
		}
		item.contentFlexFraction = t.flexSoftHyp(item, dir, blind)
		hypSum += item.contentFlexFraction + margin
	}
	line.looseFree = space - (gaps + hypSum)
	line.rigidFree = space - (gaps + rigidSum)
	growing, shrinking := gaps+hypSum < space, gaps+hypSum > space
	for i := range line.items {
		item := &line.items[i]
		basis, _ := flexSoftBasis(item, dir)
		hyp := item.contentFlexFraction
		item.frozen = !growing && !shrinking ||
			growing && (item.flexGrow == 0 || basis > hyp) ||
			shrinking && (item.flexShrink == 0 || basis < hyp)
	}
	var initialFree float64
	for first := true; growing || shrinking; first = false {
		used := gaps
		var factorSum, scaledSum float64
		for i := range line.items {
			item := &line.items[i]
			margin := mainAxisSum(item.margin, dir)
			if item.frozen {
				used += item.contentFlexFraction + margin
				continue
			}
			basis, inner := flexSoftBasis(item, dir)
			used += basis + margin
			if growing {
				factorSum += item.flexGrow
			} else {
				factorSum += item.flexShrink
				scaledSum += inner * item.flexShrink
			}
		}
		if factorSum == 0 {
			break
		}
		free := space - used
		if first {
			initialFree = free
		}
		if factorSum < 1 {
			if partial := initialFree * factorSum; math.Abs(partial) < math.Abs(free) {
				free = partial
			}
		}
		var totalViolation float64
		for i := range line.items {
			item := &line.items[i]
			if item.frozen {
				continue
			}
			basis, inner := flexSoftBasis(item, dir)
			target := basis
			if isNormal(free) {
				if growing {
					target += free * (item.flexGrow / factorSum)
				} else if scaledSum > 0 {
					target += free * (inner * item.flexShrink / scaledSum)
				}
			}
			item.contentFlexFraction = t.flexSoftClamp(item, constants, availableSpace, target)
			item.violation = item.contentFlexFraction - target
			totalViolation += item.violation
		}
		for i := range line.items {
			if item := &line.items[i]; !item.frozen {
				item.frozen = totalViolation == 0 || totalViolation > 0 && item.violation > 0 ||
					totalViolation < 0 && item.violation < 0
			}
		}
	}
	rest := space - gaps
	for i := range line.items {
		rest -= line.items[i].contentFlexFraction + mainAxisSum(line.items[i].margin, dir)
	}
	line.softRest = 0
	if rest > space*1e-9 {
		line.softRest = rest
	}
}

func (t *Tree) flexItemMainTight(constants *algoConstants, line *flexLine, item *flexItem, clean bool) bool {
	dir := constants.dir
	innerFF := constants.innerFeedForward
	inflexible := item.flexGrow == 0 && item.flexShrink == 0
	if !clean || !innerFF.main(dir).tight && !inflexible {
		return false
	}
	multi := constants.toolbarOverflow || constants.isWrap && constants.totalFlexItems > 1
	if (inflexible || multi) && t.flexHypVaries(item, dir) {
		return false
	}
	if inflexible {
		return true
	}
	if !innerFF.cross(dir).tight && !t.flexSiblingsStatic(line, item, dir) {
		return false
	}
	if item.ffFlags&ffBasisVaries != 0 {
		return !constants.softLineWeak && item.ffFlags&ffHasAutoMin == 0 && item.aspectRatio.isNone() &&
			item.flexGrow >= 1 && item.flexShrink >= 1 && flexOtherSiblingsInflexible(line, item)
	}
	var capMain float64
	if item.ffFlags&ffHasAutoMin != 0 {
		capMain = t.flexAutoMinCap(item, dir)
	}
	if constants.softLineWeak {
		return constants.isWrap && item.flexGrow == 0 && item.flexBasis >= capMain &&
			item.hypotheticalOuterSize.main(dir) <= float64(constants.nodeInnerSize.main(dir))
	}
	if capMain > item.contentFlexFraction {
		return false
	}
	for i := range line.items {
		other := &line.items[i]
		if other == item || other.ffFlags&ffHasObserved == 0 || other.flexGrow == 0 && other.flexShrink == 0 {
			continue
		}
		if other.ffFlags&ffBasisVaries != 0 ||
			other.ffFlags&ffHasAutoMin != 0 && t.flexAutoMinCap(other, dir) > other.contentFlexFraction {
			return false
		}
	}
	return true
}

func (t *Tree) flexSiblingsStatic(line *flexLine, item *flexItem, dir FlexDirection) bool {
	for i := range line.items {
		other := &line.items[i]
		if other == item {
			continue
		}
		if other.ffFlags&ffBasisVaries != 0 || other.ffFlags&ffHasAutoMin != 0 &&
			(other.flexShrink != 0 || other.flexBasis < t.flexAutoMinCap(other, dir)) {
			return false
		}
	}
	return true
}

func (t *Tree) buildFlexItemFeedForward(constants *algoConstants, line *flexLine, item *flexItem) feedForwardCtx {
	dir := constants.dir
	style := &t.nodes[item.node].style
	innerFF := constants.innerFeedForward
	mainAxis := dir.mainAxis()
	crossAxis := dir.crossAxis()

	mainFF := innerFF.main(dir)
	crossFF := innerFF.cross(dir)

	unkPBMain, unkMarginMain, unkPrefMain, unkMinMain, unkMaxMain := flexAxisPercentUnknowns(style, mainAxis, innerFF)
	unkPBCross, unkMarginCross, unkPrefCross, unkMinCross, unkMaxCross := flexAxisPercentUnknowns(style, crossAxis, innerFF)
	unkFlexBasis := axisDimUnknown(style.FlexBasis, mainFF.basisKnown, unkPBMain, style.BoxSizing)

	aspectPollutedMain, aspectPollutedCross := flexItemAspectPolluted(style, dir, item.aspectRatio, innerFF)

	pbMain := mainAxisSum(rectAdd(item.padding, item.border), dir)
	pbCross := crossAxisSum(rectAdd(item.padding, item.border), dir)

	mainOut := t.buildFlexItemMainFF(constants, line, item, mainFF, pbMain, unkPBMain, unkMarginMain, unkPrefMain, unkMinMain, unkMaxMain, unkFlexBasis, aspectPollutedMain)
	crossOut := buildFlexItemCrossFF(constants, item, style, crossFF, pbCross, unkPBCross, unkMarginCross, unkPrefCross, unkMinCross, unkMaxCross, aspectPollutedCross, t.effScale())

	if dir.isRow() {
		return newFeedForwardCtx(mainOut, crossOut)
	}
	return newFeedForwardCtx(crossOut, mainOut)
}

func (t *Tree) buildFlexItemMainFF(
	constants *algoConstants, line *flexLine, item *flexItem, mainFF feedForwardAxis, pbMain float64,
	unkPB, unkMargin, unkPref, unkMin, unkMax, unkFlexBasis, aspectPolluted bool,
) feedForwardAxis {
	dir := constants.dir
	minMain := item.minSize.main(dir)
	maxMain := item.maxSize.main(dir)
	percentClean := !unkPB && !unkMin && !unkMax && !aspectPolluted

	if !item.aspectRatio.isSome() && percentClean && maxMain.isSome() {
		locked := f64Max(minMain.unwrapOr(0), pbMain)
		if float64(maxMain) <= locked {
			return tightFFAxis(locked, mainFF.basisKnown)
		}
	}

	clean := percentClean && !unkMargin && !unkPref && !unkFlexBasis
	if t.flexItemMainTight(constants, line, item, clean) {
		return tightFFAxis(item.targetSize.main(dir), mainFF.basisKnown)
	}

	var lo float64
	if !unkPB {
		lo = f64Max(lo, pbMain)
	}
	if !unkMin && minMain.isSome() {
		lo = f64Max(lo, float64(minMain))
	}
	hi, fills := posInf64, false
	if percentClean && !unkMargin {
		_, solved := flexSoftSpace(constants)
		inflexible := item.flexGrow == 0 && item.flexShrink == 0
		softHyp := t.flexSoftHyp(item, dir, true)
		switch {
		case !solved:
			hi = f64Max(mainFF.max-mainAxisSum(item.margin, dir), 0)
		case inflexible:
			hi = f64Max(line.rigidFree+softHyp, 0)
		case !mainFF.tight && !mainFF.fills:
			hi = f64Max(line.looseFree+softHyp, 0)
		default:
			hi, fills = item.contentFlexFraction, true
			if line.softRest > 0 && (item.ffFlags&ffBasisVaries != 0 || hi <= lo) {
				hi, fills = hi+line.softRest, false
			}
		}
		if item.flexGrow == 0 && item.ffFlags&ffBasisVaries == 0 && !unkPref && !unkFlexBasis {
			if softHyp <= lo {
				softHyp = t.flexAutoMinCap(item, dir)
			}
			hi = f64Min(hi, softHyp)
		}
	}
	if percentClean && maxMain.isSome() {
		hi = f64Min(hi, float64(maxMain))
	}
	return looseFFAxis(lo, hi, mainFF.basisKnown, mainFF.unboundedScroll).withFills(fills)
}

func buildFlexItemCrossFF(
	constants *algoConstants, item *flexItem, style *Style, crossFF feedForwardAxis, pbCross float64,
	unkPB, unkMargin, unkPref, unkMin, unkMax, aspectPolluted bool,
	effScale float64,
) feedForwardAxis {
	dir := constants.dir
	stretched := item.isStretched(dir)
	minCross := item.minSize.cross(dir)
	maxCross := item.maxSize.cross(dir)
	if stretched {
		boxAdj := item.boxSizingAdjustment(style)
		maxCross = sizeMaybeAdd(resolveSize(style.MaxSize, constants.nodeInnerSize, effScale), optSize(boxAdj)).cross(dir)
	} else if item.aspectRatio.isSome() {
		minCross = maybeApplyAspectRatio(item.minSize, item.aspectRatio, effScale).cross(dir)
		maxCross = maybeApplyAspectRatio(item.maxSize, item.aspectRatio, effScale).cross(dir)
	}
	percentClean := !unkPB && !unkMin && !unkMax && !aspectPolluted

	if percentClean && maxCross.isSome() {
		locked := f64Max(minCross.unwrapOr(0), pbCross)
		if float64(maxCross) <= locked {
			return tightFFAxis(locked, crossFF.basisKnown)
		}
	}
	if stretched && !constants.isWrap && crossFF.tight && percentClean && !unkMargin {
		return tightFFAxis(item.targetSize.cross(dir), crossFF.basisKnown)
	}
	if !stretched && item.size.cross(dir).isSome() && percentClean && !unkPref &&
		(style.Size.cross(dir).Kind != DimPercent || crossFF.tight) {
		return tightFFAxis(item.targetSize.cross(dir), crossFF.basisKnown)
	}

	var lo float64
	if !unkPB {
		lo = f64Max(lo, pbCross)
	}
	if !unkMin && !aspectPolluted && minCross.isSome() {
		lo = f64Max(lo, float64(minCross))
	}
	hi := posInf64
	if percentClean && maxCross.isSome() {
		hi = f64Min(hi, float64(maxCross))
	}
	fills := false
	if (stretched || item.aspectRatio.isNone()) && !unkMargin && !unkPB && !unkMin && !aspectPolluted && isFinite64(crossFF.max) {
		offer := f64Max(crossFF.max-crossAxisSum(item.margin, dir), 0)
		if stretched {
			fills = crossFF.fills && !constants.isWrap
		} else if pref := style.Size.cross(dir); unkPref && pref.Kind == DimPercent && style.BoxSizing != ContentBox && crossFF.fills {
			offer = crossFF.max * float64(pref.Value) / 100
			fills = true
		}
		hi = f64Min(hi, offer)
	}
	return looseFFAxis(lo, hi, crossFF.basisKnown, crossFF.unboundedScroll).withFills(fills)
}
