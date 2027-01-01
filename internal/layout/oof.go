// Ported from Taffy (MIT), commit 0064bd5, src/compute/oof.rs and the
// out-of-flow types of src/tree/layout.rs.

package layout

import "math"

// axisStaticEdge is the physical alignment of an out-of-flow box's margin
// box within its static-position area.
type axisStaticEdge uint8

const (
	axisStaticEdgeStart axisStaticEdge = iota
	axisStaticEdgeCenter
	axisStaticEdgeEnd
)

// axisStaticAlign is the alignment of an out-of-flow box's margin box within
// its static-position area in one axis. When safety is Safe and the box
// overflows the area, fallback is used instead of keyword.
type axisStaticAlign struct {
	keyword  axisStaticEdge
	safety   AlignmentSafety
	fallback axisStaticEdge
}

func alignFromKeyword(k axisStaticEdge) axisStaticAlign {
	return axisStaticAlign{keyword: k, safety: SafetyDefault, fallback: k}
}

// axisStaticPosition is the static position of an out-of-flow box in one
// axis: an alignment area (relative to the containing block's border box)
// plus the alignment to apply within it.
type axisStaticPosition struct {
	area  line[float64]
	align axisStaticAlign
}

func staticPositionFromEdge(anchor float64, edge axisStaticEdge) axisStaticPosition {
	return axisStaticPosition{area: line[float64]{start: anchor, end: anchor}, align: alignFromKeyword(edge)}
}

// staticPositionFromAlignment converts a resolved alignment keyword (with
// self-start/self-end already resolved against container direction) and a
// static-position rectangle in one axis into an axisStaticPosition.
func staticPositionFromAlignment(alignment AlignItems, area line[float64], axisIsRTL bool) axisStaticPosition {
	edgeFor := func(kw AlignItems) axisStaticEdge {
		startPos := (kw != AlignItemsEnd && kw != AlignItemsFlexEnd) != axisIsRTL
		switch {
		case kw == AlignItemsCenter:
			return axisStaticEdgeCenter
		case startPos:
			return axisStaticEdgeStart
		default:
			return axisStaticEdgeEnd
		}
	}
	kw := alignment.keyword()
	safety := alignment.Safety()
	fallback := kw
	if safety == SafetySafe {
		fallback = AlignItemsStart
	}
	return axisStaticPosition{
		area: area,
		align: axisStaticAlign{
			keyword:  edgeFor(kw),
			safety:   safety,
			fallback: edgeFor(fallback),
		},
	}
}

// oofCandidate is an out-of-flow box waiting to be laid out by its
// containing block.
type oofCandidate struct {
	node           NodeID
	order          uint32
	staticPosition Point[axisStaticPosition]
}

// oofPositioningArea is the area against which the insets of out-of-flow
// boxes resolve: the container's border box minus borders and scrollbar
// gutters, offset from the border box origin. end holds its end edges as the
// container's own frame has them, since offset + size may round differently.
type oofPositioningArea struct {
	size        Size[float64]
	offset, end Point[float64]
}

func newOOFPositioningArea(size Size[float64], frame *boxFrame) oofPositioningArea {
	x, y := frame.x.scrollport(), frame.y.scrollport()
	return oofPositioningArea{
		size:   size,
		offset: Point[float64]{X: x.start, Y: y.start},
		end:    Point[float64]{X: x.end, Y: y.end},
	}
}

// alignInLine positions a box of size within container, aligned to edge.
func alignInLine(container line[float64], size float64, edge axisStaticEdge) float64 {
	switch edge {
	case axisStaticEdgeEnd:
		return container.end - size
	case axisStaticEdgeCenter:
		return (container.start + container.end - size) / 2
	}
	return container.start
}

// oofAlignment is the self-alignment of an out-of-flow box in one axis,
// relative to the containing block's writing mode.
type oofAlignment uint8

const (
	oofAlignmentNormal oofAlignment = iota
	oofAlignmentStretch
	oofAlignmentStart
	oofAlignmentCenter
	oofAlignmentEnd
)

// oofAlignmentFromResolved converts an align-self value whose self-start /
// self-end have already been resolved.
func oofAlignmentFromResolved(a AlignItems) oofAlignment {
	switch a.keyword() {
	case AlignItemsNormal:
		return oofAlignmentNormal
	case AlignItemsStretch:
		return oofAlignmentStretch
	case AlignItemsCenter:
		return oofAlignmentCenter
	case AlignItemsEnd, AlignItemsFlexEnd, AlignItemsSelfEnd:
		return oofAlignmentEnd
	}
	// The fallback alignment of baseline is start.
	return oofAlignmentStart
}

// physicalEdge returns the edge the margin box is aligned to once its size is
// known. Normal and Stretch behave as Start.
func (a oofAlignment) physicalEdge(reversed bool) axisStaticEdge {
	switch {
	case a == oofAlignmentCenter:
		return axisStaticEdgeCenter
	case (a == oofAlignmentEnd) != reversed:
		return axisStaticEdgeEnd
	}
	return axisStaticEdgeStart
}

// oofAxis holds the inputs to the absolute positioning model
// (https://www.w3.org/TR/css-position-3/#abspos-layout) in one axis.
// Coordinates are physical and relative to the start of the containing
// block's inset-resolution area.
type oofAxis struct {
	cbSize         float64
	inset          line[optF64]
	margin         line[optF64]
	staticPosition axisStaticPosition
	alignment      oofAlignment
	safety         AlignmentSafety
	isInline       bool
	// reversed: the logical start edge is the physical end edge (the inline
	// axis of an RTL containing block).
	reversed bool
	// isScrollAxis: the containing block scrolls in this axis.
	isScrollAxis bool
}

func (a *oofAxis) startEdge() axisStaticEdge {
	if a.reversed {
		return axisStaticEdgeEnd
	}
	return axisStaticEdgeStart
}

func (a *oofAxis) endEdge() axisStaticEdge {
	if a.reversed {
		return axisStaticEdgeStart
	}
	return axisStaticEdgeEnd
}

// insetModifiedContainingBlock returns the IMCB in this axis.
// https://www.w3.org/TR/css-position-3/#resolving-insets
func (a *oofAxis) insetModifiedContainingBlock() line[float64] {
	var imcb line[float64]
	var weakerEdge axisStaticEdge
	switch start, end := a.inset.start, a.inset.end; {
	case start.isSome() && end.isSome():
		imcb, weakerEdge = line[float64]{start: float64(start), end: a.cbSize - float64(end)}, a.endEdge()
	case start.isSome():
		// A lone auto inset resolves to zero and is the weaker inset.
		imcb, weakerEdge = line[float64]{start: float64(start), end: a.cbSize}, axisStaticEdgeEnd
	case end.isSome():
		imcb, weakerEdge = line[float64]{start: 0, end: a.cbSize - float64(end)}, axisStaticEdgeStart
	default:
		// Both insets are auto: resolve them from the static position
		// rectangle and the alignment within it.
		sp := a.staticPosition
		switch sp.align.keyword {
		case axisStaticEdgeStart:
			imcb = line[float64]{start: sp.area.start, end: a.cbSize}
		case axisStaticEdgeEnd:
			imcb = line[float64]{start: 0, end: sp.area.end}
		case axisStaticEdgeCenter:
			// Center the IMCB on the static position rectangle's center,
			// bounded by the nearer edge of the containing block.
			center := (sp.area.start + sp.area.end) / 2
			startDistance := center
			endDistance := a.cbSize - center
			if math.Abs(startDistance) <= math.Abs(endDistance) {
				imcb = line[float64]{start: 0, end: 2 * startDistance}
			} else {
				imcb = line[float64]{start: a.cbSize - 2*endDistance, end: a.cbSize}
			}
		}
		weakerEdge = a.endEdge()
	}

	// Overconstrained insets: the weaker inset is reduced to bring the IMCB
	// size up to zero.
	if imcb.end < imcb.start {
		if weakerEdge == axisStaticEdgeStart {
			imcb.start = imcb.end
		} else {
			imcb.end = imcb.start
		}
	}
	return imcb
}

func (a *oofAxis) insetModifiedContainingBlockSize() float64 {
	imcb := a.insetModifiedContainingBlock()
	return imcb.end - imcb.start
}

// stretchFitSize is the IMCB minus the non-auto margins.
// https://www.w3.org/TR/css-position-3/#abspos-auto-size
func (a *oofAxis) stretchFitSize() float64 {
	nonAutoMarginSum := a.margin.start.unwrapOr(0) + a.margin.end.unwrapOr(0)
	return f64Max(a.insetModifiedContainingBlockSize()-nonAutoMarginSum, 0)
}

// isStretchSized reports whether an auto size in this axis is the
// stretch-fit size (rather than fit-content).
func (a *oofAxis) isStretchSized(isReplaced, isTable bool) bool {
	noAutoInset := a.inset.start.isSome() && a.inset.end.isSome()
	if !noAutoInset {
		return false
	}
	switch a.alignment {
	case oofAlignmentStretch:
		return true
	case oofAlignmentNormal:
		return !isReplaced && !isTable
	}
	return false
}

// resolveMargins resolves the box's auto margins given its final size.
// https://www.w3.org/TR/css-position-3/#abspos-margins
func (a *oofAxis) resolveMargins(size float64) line[float64] {
	bothInsets := a.inset.start.isSome() && a.inset.end.isSome()
	imcb := a.insetModifiedContainingBlock()
	freeSpace := imcb.end - imcb.start - size
	start, end := a.margin.start, a.margin.end
	switch {
	case start.isSome() && end.isSome():
		return line[float64]{start: float64(start), end: float64(end)}
	case !bothInsets:
		// If either inset is auto then auto margins resolve to zero.
		return line[float64]{start: start.unwrapOr(0), end: end.unwrapOr(0)}
	case start.isSome():
		return line[float64]{start: float64(start), end: freeSpace - float64(start)}
	case end.isSome():
		return line[float64]{start: freeSpace - float64(end), end: float64(end)}
	}
	// In the inline axis, negative free space is absorbed by the end margin.
	if freeSpace < 0 && a.isInline {
		if a.reversed {
			return line[float64]{start: freeSpace, end: 0}
		}
		return line[float64]{start: 0, end: freeSpace}
	}
	return line[float64]{start: freeSpace / 2, end: freeSpace / 2}
}

// position returns the physical start of the box's border box given its
// final size and margins.
// https://www.w3.org/TR/css-position-3/#abspos-alignment
func (a *oofAxis) position(size float64, margin line[float64]) float64 {
	imcb := a.insetModifiedContainingBlock()
	startSome, endSome := a.inset.start.isSome(), a.inset.end.isSome()
	switch {
	case !startSome && !endSome:
		// Static alignment, with safe overflow relative to the IMCB.
		sp := a.staticPosition
		marginBoxSize := size + margin.start + margin.end
		var offset float64
		if sp.align.safety == SafetySafe && marginBoxSize > imcb.end-imcb.start {
			offset = alignInLine(imcb, marginBoxSize, a.startEdge())
		} else {
			offset = alignInLine(sp.area, marginBoxSize, sp.align.keyword)
		}
		return offset + margin.start
	case startSome && !endSome:
		// One auto inset: align to the edge of the stronger inset.
		return imcb.start + margin.start
	case !startSome && endSome:
		return imcb.end - size - margin.end
	}

	// Auto margins have already absorbed all of the free space.
	if a.margin.start.isNone() || a.margin.end.isNone() {
		return imcb.start + margin.start
	}

	marginBoxSize := size + margin.start + margin.end
	imcbSize := imcb.end - imcb.start
	edge := a.alignment.physicalEdge(a.reversed)
	var marginBoxStart float64
	switch a.safety {
	case SafetyUnsafe:
		marginBoxStart = alignInLine(imcb, marginBoxSize, edge)
	case SafetySafe:
		if marginBoxSize > imcbSize {
			edge = a.startEdge()
		}
		marginBoxStart = alignInLine(imcb, marginBoxSize, edge)
	default:
		// Default overflow alignment for absolutely positioned boxes:
		// https://www.w3.org/TR/css-align-3/#auto-safety-position
		if marginBoxSize <= imcbSize || a.alignment == oofAlignmentNormal {
			// 1. Fits within the IMCB: align as specified.
			marginBoxStart = alignInLine(imcb, marginBoxSize, edge)
		} else {
			// The overflow limit rect is the bounding rect of the IMCB and
			// the containing block, extended to infinity in the scrollable
			// direction of a scroll container.
			limit := line[float64]{start: f64Min(imcb.start, 0), end: f64Max(imcb.end, a.cbSize)}
			if a.isScrollAxis {
				if a.reversed {
					limit.start = negInf64
				} else {
					limit.end = posInf64
				}
			}
			if marginBoxSize <= limit.end-limit.start {
				// 2. Fits within the overflow limit rect: cover the IMCB and
				// align as far as possible without overflowing the limit.
				start := alignInLine(imcb, marginBoxSize, edge)
				marginBoxStart = f64Max(f64Min(start, limit.end-marginBoxSize), limit.start)
			} else {
				// 3. Start-align within the overflow limit rect.
				marginBoxStart = alignInLine(limit, marginBoxSize, a.startEdge())
			}
		}
	}
	return marginBoxStart + margin.start
}

// span returns the canonical edges of the box's border box relative to the
// containing block's border box. area and static are the inset-resolution and
// static-position areas in the same coordinates.
func (a *oofAxis) span(size float64, margin, area, static line[float64]) line[float64] {
	start := a.position(size, margin) + area.start
	tol := edgeTolerance(0, max(math.Abs(area.start), math.Abs(area.end), math.Abs(start), math.Abs(size)))
	settle := func(x float64) float64 {
		// An auto inset is NaN and matches nothing.
		x = snapEdge(x, tol,
			area.start+float64(a.inset.start)+margin.start, area.end-float64(a.inset.end)-margin.end,
			static.start+margin.start, static.end-margin.end)
		return snapEdge(x, tol, area.start, area.end, static.start, static.end)
	}
	start = settle(start)
	return line[float64]{start: start, end: settle(start + size)}
}

// computeOOFLayout runs the out-of-flow positioning pass for a container
// after its layout algorithm produced out: it lays out the candidates and
// merges their scrollable overflow into out.
//
// Taffy bubbles candidates up to the nearest positioned ancestor. Every node
// is positioned in this port, so a container always claims all of its
// candidates (its own absolute children) and nothing bubbles further.
func (t *Tree) computeOOFLayout(id NodeID, out *layoutOutput) {
	if !out.hasOOFPositioningArea {
		return
	}
	candidates := out.oofCandidates
	out.oofCandidates = nil
	gridInfo := out.gridInfo
	out.gridInfo = nil
	if gridInfo != nil {
		defer t.putGridOOFInfo(gridInfo)
	}
	if len(candidates) == 0 {
		t.putCandidates(candidates)
		return
	}
	style := &t.nodes[id].style
	overflowRect := t.performOOFLayout(candidates, out.oofPositioningArea, style.Direction, style.Overflow, gridInfo)
	t.putCandidates(candidates)
	out.scrollableOverflowRect = rectUnion(out.scrollableOverflowRect, overflowRect)
}

// performOOFLayout lays out the given out-of-flow candidates against an
// inset-resolution area and returns their scrollable overflow contribution.
func (t *Tree) performOOFLayout(candidates []oofCandidate, area oofPositioningArea, direction Direction, containerOverflow Point[Overflow], gridInfo *gridOOFInfo) Rect[float64] {
	var overflowRect Rect[float64]
	isScrollContainer := containerOverflow.X.isScrollContainer() || containerOverflow.Y.isScrollContainer()
	for _, candidate := range candidates {
		l := t.layoutOOFBox(candidate, area, direction, containerOverflow, gridInfo)

		// Location is measured from the scroll origin (the inline-start
		// edge: right side in RTL).
		relative := Point[float64]{X: l.location.X - area.offset.X, Y: l.location.Y - area.offset.Y}
		if direction.isRTL() {
			relative.X = area.size.Width - (l.location.X - area.offset.X) - l.size.Width
		}
		overflowRect = rectUnion(overflowRect, computeScrollableOverflowContribution(
			relative, l.size, l.scrollableOverflowRect, t.nodes[candidate.node].style.Overflow, isScrollContainer,
			t.nodes[candidate.node].style.Direction != direction))
	}
	return overflowRect
}

// layoutOOFBox sizes and positions a single out-of-flow box against its
// containing block, stores its layout and returns it.
//
// area is the inset-resolution area of the containing block (border box minus
// borders and scrollbar gutters), relative to the containing block's border
// box.
func (t *Tree) layoutOOFBox(candidate oofCandidate, area oofPositioningArea, direction Direction, containerOverflow Point[Overflow], gridInfo *gridOOFInfo) nodeLayout64 {
	childStyle := &t.nodes[candidate.node].style
	effScale := t.effScale()
	if gridInfo != nil {
		areaRect := Rect[float64]{
			Left:   area.offset.X,
			Right:  area.end.X,
			Top:    area.offset.Y,
			Bottom: area.end.Y,
		}
		gridArea := gridInfo.resolveAbsoluteGridArea(childStyle.GridRow, childStyle.GridColumn, direction, areaRect)
		area.offset = Point[float64]{X: gridArea.Left, Y: gridArea.Top}
		area.end = Point[float64]{X: gridArea.Right, Y: gridArea.Bottom}
		area.size = Size[float64]{
			Width:  f64Max(0, gridArea.Right-gridArea.Left),
			Height: f64Max(0, gridArea.Bottom-gridArea.Top),
		}
	}
	areaWidth, areaHeight := area.size.Width, area.size.Height
	areaOpt := optSize(area.size)

	aspectRatio := childStyle.aspectRatioOpt()
	margin := Rect[optF64]{
		Left:   childStyle.Margin.Left.resolveToOption(areaWidth, effScale),
		Right:  childStyle.Margin.Right.resolveToOption(areaWidth, effScale),
		Top:    childStyle.Margin.Top.resolveToOption(areaWidth, effScale),
		Bottom: childStyle.Margin.Bottom.resolveToOption(areaWidth, effScale),
	}
	padding := resolveRectOrZero(childStyle.Padding, some(areaWidth), effScale)
	border, physBorder := resolveBorder(childStyle.Border, some(areaWidth), t.activeRoundingScale)
	paddingBorderSum := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float64]
	if childStyle.BoxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSum
	}

	// Resolve inset.
	left := childStyle.Inset.Left.maybeResolve(some(areaWidth), effScale)
	right := childStyle.Inset.Right.maybeResolve(some(areaWidth), effScale)
	top := childStyle.Inset.Top.maybeResolve(some(areaHeight), effScale)
	bottom := childStyle.Inset.Bottom.maybeResolve(some(areaHeight), effScale)

	// Compute known dimensions from min/max/inherent size styles.
	styleSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.Size, areaOpt, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	minSize := sizeMaybeMax(
		sizeOr(sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.MinSize, areaOpt, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment)), optSize(paddingBorderSum)),
		optSize(paddingBorderSum))
	maxSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.MaxSize, areaOpt, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
	knownDimensions := sizeMaybeClamp(styleSize, minSize, maxSize)

	// Replaced elements and tables are not modelled.
	const isReplaced, isTable = false, false
	itemDirection := childStyle.Direction
	// Only horizontal-tb is supported, so only the inline axis can be
	// reversed. `auto` behaves as `normal` for absolutely positioned boxes.
	justifySelf := childStyle.JustifySelf.resolve(AlignItemsNormal).resolveSelfRelative(itemDirection, direction, true)
	alignSelf := childStyle.AlignSelf.resolve(AlignItemsNormal).resolveSelfRelative(itemDirection, direction, false)
	overflow := childStyle.Overflow
	scrollbarWidth := float64(childStyle.ScrollbarWidth) * effScale

	// Static positions are relative to the containing block's border box:
	// make them relative to the inset-resolution area.
	sp := candidate.staticPosition
	sp.X.area = shiftLine(sp.X.area, -area.offset.X)
	sp.Y.area = shiftLine(sp.Y.area, -area.offset.Y)

	horizontal := oofAxis{
		cbSize:         areaWidth,
		inset:          line[optF64]{start: left, end: right},
		margin:         line[optF64]{start: margin.Left, end: margin.Right},
		staticPosition: sp.X,
		alignment:      oofAlignmentFromResolved(justifySelf),
		safety:         justifySelf.Safety(),
		isInline:       true,
		reversed:       direction.isRTL(),
		isScrollAxis:   containerOverflow.X.isScrollContainer(),
	}
	vertical := oofAxis{
		cbSize:         areaHeight,
		inset:          line[optF64]{start: top, end: bottom},
		margin:         line[optF64]{start: margin.Top, end: margin.Bottom},
		staticPosition: sp.Y,
		alignment:      oofAlignmentFromResolved(alignSelf),
		safety:         alignSelf.Safety(),
		isInline:       false,
		reversed:       false,
		isScrollAxis:   containerOverflow.Y.isScrollContainer(),
	}
	stretchFitSize := Size[float64]{Width: horizontal.stretchFitSize(), Height: vertical.stretchFitSize()}
	// The space available to the box's border box is its stretch-fit size.
	clampedAvailable := sizeMaybeClampF(stretchFitSize, minSize, maxSize)
	availableSpace := Size[availableSpace64]{Width: definite64(clampedAvailable.Width), Height: definite64(clampedAvailable.Height)}

	// Resolve automatic sizes: an auto size is the stretch-fit size if the
	// self-alignment is stretch (or normal) and neither inset is auto;
	// otherwise it is the fit-content size, measured below. The block axis
	// is the ratio-dependent axis, so a stretched inline size is transferred
	// through the aspect ratio rather than also stretching the block size.
	stretchWidth := knownDimensions.Width.isNone() && horizontal.isStretchSized(isReplaced, isTable)
	stretchHeight := knownDimensions.Height.isNone() && vertical.isStretchSized(isReplaced, isTable)
	bothExplicitStretch := horizontal.alignment == oofAlignmentStretch && vertical.alignment == oofAlignmentStretch
	stretchAspectRatio := aspectRatio
	if stretchWidth && stretchHeight && bothExplicitStretch {
		stretchAspectRatio = none
	}
	if stretchWidth {
		knownDimensions.Width = some(stretchFitSize.Width)
		knownDimensions = sizeMaybeClamp(maybeApplyAspectRatio(knownDimensions, stretchAspectRatio, effScale), minSize, maxSize)
	}
	if knownDimensions.Height.isNone() && stretchHeight {
		knownDimensions.Height = some(stretchFitSize.Height)
		knownDimensions = sizeMaybeClamp(maybeApplyAspectRatio(knownDimensions, stretchAspectRatio, effScale), minSize, maxSize)
	}

	var finalSize Size[float64]
	if knownDimensions.Width.isSome() && knownDimensions.Height.isSome() {
		finalSize = Size[float64]{Width: float64(knownDimensions.Width), Height: float64(knownDimensions.Height)}
	} else {
		measured := t.measureChildSizeBoth(candidate.node, knownDimensions, areaOpt, availableSpace, sizingModeContentSize)
		finalSize = sizeUnwrapOr(knownDimensions, measured)
	}
	finalSize = sizeMaybeClampF(finalSize, minSize, maxSize)

	layoutOutput := t.computeChildLayout(candidate.node, layoutInput{
		knownDimensions:            optSize(finalSize),
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 areaOpt,
		availableSpace:             availableSpace,
		sizingMode:                 sizingModeContentSize,
		axis:                       requestedAxisBoth,
		runMode:                    runModePerformLayout,
	})

	// Resolve auto margins.
	horizontalMargin := horizontal.resolveMargins(finalSize.Width)
	verticalMargin := vertical.resolveMargins(finalSize.Height)

	// Align the margin box within the IMCB.
	x := horizontal.span(finalSize.Width, horizontalMargin, line[float64]{start: area.offset.X, end: area.end.X},
		candidate.staticPosition.X.area)
	y := vertical.span(finalSize.Height, verticalMargin, line[float64]{start: area.offset.Y, end: area.end.Y},
		candidate.staticPosition.Y.area)

	// Scrollbars take up space in the axis opposite to the scrolling axis.
	var scrollbarSize Size[float64]
	if overflow.Y == OverflowScroll {
		scrollbarSize.Width = scrollbarWidth
	}
	if overflow.X == OverflowScroll {
		scrollbarSize.Height = scrollbarWidth
	}

	l := nodeLayout64{
		order:                  candidate.order,
		size:                   finalSize,
		scrollableOverflowRect: layoutOutput.scrollableOverflowRect,
		scrollbarSize:          scrollbarSize,
		location:               Point[float64]{X: x.start, Y: y.start},
		padding:                padding,
		border:                 border,
		margin: Rect[float64]{
			Left:   horizontalMargin.start,
			Right:  horizontalMargin.end,
			Top:    verticalMargin.start,
			Bottom: verticalMargin.end,
		},
	}
	t.setUnroundedLayout(candidate.node, &l, Point[float64]{X: x.end, Y: y.end})
	if childStyle.Display == DisplayNone {
		physBorder = Rect[int32]{}
	}
	t.setPhysBorder(candidate.node, physBorder)
	return l
}
