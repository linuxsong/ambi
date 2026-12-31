// Ported from Taffy (MIT), commit 0064bd5, src/compute/oof.rs and the
// out-of-flow types of src/tree/layout.rs.

package layout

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
	area  line[float32]
	align axisStaticAlign
}

func staticPositionFromEdge(anchor float32, edge axisStaticEdge) axisStaticPosition {
	return axisStaticPosition{area: line[float32]{start: anchor, end: anchor}, align: alignFromKeyword(edge)}
}

// staticPositionFromAlignment converts a resolved alignment keyword (with
// self-start/self-end already resolved against container direction) and a
// static-position rectangle in one axis into an axisStaticPosition.
func staticPositionFromAlignment(alignment AlignItems, area line[float32], axisIsRTL bool) axisStaticPosition {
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
// gutters, offset from the border box origin.
type oofPositioningArea struct {
	size   Size[float32]
	offset Point[float32]
}

// alignInLine positions a box of size within container, aligned to edge.
func alignInLine(container line[float32], size float32, edge axisStaticEdge) float32 {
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
	cbSize         float32
	inset          line[optF32]
	margin         line[optF32]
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

// insetModifiedContainingBlock returns the IMCB in this axis along with
// flags indicating whether overconstrained insets collapsed an edge and which
// edge (start vs end) was collapsed.
// https://www.w3.org/TR/css-position-3/#resolving-insets
func (a *oofAxis) insetModifiedContainingBlock() (line[float32], bool, bool) {
	var imcb line[float32]
	var weakerEdge axisStaticEdge
	switch start, end := a.inset.start, a.inset.end; {
	case start.isSome() && end.isSome():
		imcb, weakerEdge = line[float32]{start: float32(start), end: a.cbSize - float32(end)}, a.endEdge()
	case start.isSome():
		// A lone auto inset resolves to zero and is the weaker inset.
		imcb, weakerEdge = line[float32]{start: float32(start), end: a.cbSize}, axisStaticEdgeEnd
	case end.isSome():
		imcb, weakerEdge = line[float32]{start: 0, end: a.cbSize - float32(end)}, axisStaticEdgeStart
	default:
		// Both insets are auto: resolve them from the static position
		// rectangle and the alignment within it.
		sp := a.staticPosition
		switch sp.align.keyword {
		case axisStaticEdgeStart:
			imcb = line[float32]{start: sp.area.start, end: a.cbSize}
		case axisStaticEdgeEnd:
			imcb = line[float32]{start: 0, end: sp.area.end}
		case axisStaticEdgeCenter:
			// Center the IMCB on the static position rectangle's center,
			// bounded by the nearer edge of the containing block.
			center := (sp.area.start + sp.area.end) / 2
			startDistance := center
			endDistance := a.cbSize - center
			if absf(startDistance) <= absf(endDistance) {
				imcb = line[float32]{start: 0, end: 2 * startDistance}
			} else {
				imcb = line[float32]{start: a.cbSize - 2*endDistance, end: a.cbSize}
			}
		}
		weakerEdge = a.endEdge()
	}

	// Overconstrained insets: the weaker inset is reduced to bring the IMCB
	// size up to zero.
	collapsed := false
	collapseStart := false
	if imcb.end < imcb.start {
		collapsed = true
		if weakerEdge == axisStaticEdgeStart {
			imcb.start = imcb.end
			collapseStart = true
		} else {
			imcb.end = imcb.start
		}
	}
	return imcb, collapsed, collapseStart
}

func (a *oofAxis) insetModifiedContainingBlockSize() float32 {
	imcb, _, _ := a.insetModifiedContainingBlock()
	return imcb.end - imcb.start
}

// stretchFitSize is the IMCB minus the non-auto margins.
// https://www.w3.org/TR/css-position-3/#abspos-auto-size
func (a *oofAxis) stretchFitSize() float32 {
	nonAutoMarginSum := a.margin.start.unwrapOr(0) + a.margin.end.unwrapOr(0)
	return f32Max(a.insetModifiedContainingBlockSize()-nonAutoMarginSum, 0)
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
func (a *oofAxis) resolveMargins(size float32) line[float32] {
	bothInsets := a.inset.start.isSome() && a.inset.end.isSome()
	imcb, _, _ := a.insetModifiedContainingBlock()
	freeSpace := imcb.end - imcb.start - size
	start, end := a.margin.start, a.margin.end
	switch {
	case start.isSome() && end.isSome():
		return line[float32]{start: float32(start), end: float32(end)}
	case !bothInsets:
		// If either inset is auto then auto margins resolve to zero.
		return line[float32]{start: start.unwrapOr(0), end: end.unwrapOr(0)}
	case start.isSome():
		return line[float32]{start: float32(start), end: freeSpace - float32(start)}
	case end.isSome():
		return line[float32]{start: freeSpace - float32(end), end: float32(end)}
	}
	// In the inline axis, negative free space is absorbed by the end margin.
	if freeSpace < 0 && a.isInline {
		if a.reversed {
			return line[float32]{start: freeSpace, end: 0}
		}
		return line[float32]{start: 0, end: freeSpace}
	}
	return line[float32]{start: freeSpace / 2, end: freeSpace / 2}
}

// position returns the physical start of the box's border box given its
// final size and margins.
// https://www.w3.org/TR/css-position-3/#abspos-alignment
func (a *oofAxis) position(size float32, margin line[float32]) float32 {
	imcb, _, _ := a.insetModifiedContainingBlock()
	startSome, endSome := a.inset.start.isSome(), a.inset.end.isSome()
	switch {
	case !startSome && !endSome:
		// Static alignment, with safe overflow relative to the IMCB.
		sp := a.staticPosition
		marginBoxSize := size + margin.start + margin.end
		var offset float32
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
	var marginBoxStart float32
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
			limit := line[float32]{start: f32Min(imcb.start, 0), end: f32Max(imcb.end, a.cbSize)}
			if a.isScrollAxis {
				if a.reversed {
					limit.start = negInf32
				} else {
					limit.end = posInf32
				}
			}
			if marginBoxSize <= limit.end-limit.start {
				// 2. Fits within the overflow limit rect: cover the IMCB and
				// align as far as possible without overflowing the limit.
				start := alignInLine(imcb, marginBoxSize, edge)
				marginBoxStart = f32Max(f32Min(start, limit.end-marginBoxSize), limit.start)
			} else {
				// 3. Start-align within the overflow limit rect.
				marginBoxStart = alignInLine(limit, marginBoxSize, a.startEdge())
			}
		}
	}
	return marginBoxStart + margin.start
}

// buildDecision freezes the exact positioning branch taken for this axis so
// physical projection performs pure algebra without re-evaluating CSS rules.
func (a *oofAxis) buildDecision(size float32, sizeDec physSizeDecision, margin line[float32], stretchApplied bool) oofAxisDecision {
	imcb, collapsed, collapseStart := a.insetModifiedContainingBlock()
	dec := oofAxisDecision{
		imcbCollapsed: collapsed,
		collapseStart: collapseStart,
		insetStart:    a.inset.start,
		insetEnd:      a.inset.end,
		marginStart:   a.margin.start,
		marginEnd:     a.margin.end,
		size:          sizeDec,
		limitUnbStart: a.isScrollAxis && a.reversed,
		limitUnbEnd:   a.isScrollAxis && !a.reversed,
		isInline:      a.isInline,
		reversed:      a.reversed,
	}
	startSome, endSome := a.inset.start.isSome(), a.inset.end.isSome()
	switch {
	case !startSome && !endSome:
		dec.mode = oofModeStatic
		sp := a.staticPosition
		marginBoxSize := size + margin.start + margin.end
		var offset float32
		if sp.align.safety == SafetySafe && marginBoxSize > imcb.end-imcb.start {
			offset = alignInLine(imcb, marginBoxSize, a.startEdge())
		} else {
			offset = alignInLine(sp.area, marginBoxSize, sp.align.keyword)
		}
		dec.staticOffset = offset + margin.start
		return dec
	case startSome && !endSome:
		dec.mode = oofModeStartOnly
		return dec
	case !startSome && endSome:
		dec.mode = oofModeEndOnly
		return dec
	}
	if stretchApplied {
		dec.mode = oofModeBothStretch
		return dec
	}
	if a.margin.start.isNone() || a.margin.end.isNone() {
		dec.mode = oofModeBothAutoMargin
		return dec
	}
	marginBoxSize := size + margin.start + margin.end
	imcbSize := imcb.end - imcb.start
	edge := a.alignment.physicalEdge(a.reversed)
	switch a.safety {
	case SafetyUnsafe:
		dec.mode = oofModeBothAlignIMCB
		dec.alignEdge = edge
	case SafetySafe:
		if marginBoxSize > imcbSize {
			edge = a.startEdge()
		}
		dec.mode = oofModeBothAlignIMCB
		dec.alignEdge = edge
	default:
		if marginBoxSize <= imcbSize || a.alignment == oofAlignmentNormal {
			dec.mode = oofModeBothAlignIMCB
			dec.alignEdge = edge
			return dec
		}
		limit := line[float32]{start: f32Min(imcb.start, 0), end: f32Max(imcb.end, a.cbSize)}
		if a.isScrollAxis {
			if a.reversed {
				limit.start = negInf32
			} else {
				limit.end = posInf32
			}
		}
		dec.mode = oofModeBothAlignLimit
		if marginBoxSize <= limit.end-limit.start {
			dec.clampLimit = true
			dec.alignEdge = edge
		} else {
			dec.clampLimit = false
			dec.alignEdge = a.startEdge()
		}
	}
	return dec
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
	area := out.oofPositioningArea
	overflowRect := t.performOOFLayout(candidates, area.size, area.offset, style.Direction, style.Overflow, gridInfo)
	t.putCandidates(candidates)
	out.scrollableOverflowRect = rectUnion(out.scrollableOverflowRect, overflowRect)
}

// performOOFLayout lays out the given out-of-flow candidates against an
// inset-resolution area and returns their scrollable overflow contribution.
func (t *Tree) performOOFLayout(candidates []oofCandidate, areaSize Size[float32], areaOffset Point[float32], direction Direction, containerOverflow Point[Overflow], gridInfo *gridOOFInfo) Rect[float32] {
	var overflowRect Rect[float32]
	isScrollContainer := containerOverflow.X.isScrollContainer() || containerOverflow.Y.isScrollContainer()
	for _, candidate := range candidates {
		var oofPlan physOOFPlan
		var planPtr *physOOFPlan
		if t.shouldRecordPhysPlan() {
			planPtr = &oofPlan
		}
		l := t.layoutOOFBox(candidate, areaSize, areaOffset, direction, containerOverflow, gridInfo, planPtr)
		if planPtr != nil {
			t.stageOOFPhysPlan(oofPlan)
		}

		// Location is measured from the scroll origin (the inline-start
		// edge: right side in RTL).
		relative := Point[float32]{X: l.location.X - areaOffset.X, Y: l.location.Y - areaOffset.Y}
		if direction.isRTL() {
			relative.X = areaSize.Width - (l.location.X - areaOffset.X) - l.size.Width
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
// areaSize/areaOffset describe the inset-resolution area of the containing
// block (border box minus borders and scrollbar gutters), relative to the
// containing block's border box.
func (t *Tree) layoutOOFBox(candidate oofCandidate, areaSize Size[float32], areaOffset Point[float32], direction Direction, containerOverflow Point[Overflow], gridInfo *gridOOFInfo, outPlan *physOOFPlan) nodeLayout {
	childStyle := &t.nodes[candidate.node].style
	var colRefs, rowRefs [2]gridOOFLineRef
	if gridInfo != nil {
		areaRect := Rect[float32]{
			Left:   areaOffset.X,
			Right:  areaOffset.X + areaSize.Width,
			Top:    areaOffset.Y,
			Bottom: areaOffset.Y + areaSize.Height,
		}
		gridArea := gridInfo.resolveAbsoluteGridArea(childStyle.GridRow, childStyle.GridColumn, direction, areaRect)
		if t.shouldRecordPhysPlan() {
			colRefs = gridInfo.columns.resolveAbsoluteGridAxisRefs(childStyle.GridColumn, direction.isRTL())
			rowRefs = gridInfo.rows.resolveAbsoluteGridAxisRefs(childStyle.GridRow, false)
		}
		areaOffset = Point[float32]{X: gridArea.Left, Y: gridArea.Top}
		areaSize = Size[float32]{
			Width:  f32Max(0, gridArea.Right-gridArea.Left),
			Height: f32Max(0, gridArea.Bottom-gridArea.Top),
		}
	}
	areaWidth, areaHeight := areaSize.Width, areaSize.Height
	areaOpt := optSize(areaSize)

	aspectRatio := childStyle.aspectRatioOpt()
	margin := Rect[optF32]{
		Left:   childStyle.Margin.Left.resolveToOption(areaWidth),
		Right:  childStyle.Margin.Right.resolveToOption(areaWidth),
		Top:    childStyle.Margin.Top.resolveToOption(areaWidth),
		Bottom: childStyle.Margin.Bottom.resolveToOption(areaWidth),
	}
	padding := resolveRectOrZero(childStyle.Padding, some(areaWidth))
	border, physBorder := resolveBorder(childStyle.Border, some(areaWidth), t.activeRoundingScale)
	paddingBorderSum := sumAxes(rectAdd(padding, border))
	var boxSizingAdjustment Size[float32]
	if childStyle.BoxSizing == ContentBox {
		boxSizingAdjustment = paddingBorderSum
	}

	// Resolve inset.
	left := childStyle.Inset.Left.maybeResolve(some(areaWidth))
	right := childStyle.Inset.Right.maybeResolve(some(areaWidth))
	top := childStyle.Inset.Top.maybeResolve(some(areaHeight))
	bottom := childStyle.Inset.Bottom.maybeResolve(some(areaHeight))

	// Compute known dimensions from min/max/inherent size styles.
	styleSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.Size, areaOpt), aspectRatio), optSize(boxSizingAdjustment))
	minSize := sizeMaybeMax(
		sizeOr(sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.MinSize, areaOpt), aspectRatio), optSize(boxSizingAdjustment)), optSize(paddingBorderSum)),
		optSize(paddingBorderSum))
	maxSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.MaxSize, areaOpt), aspectRatio), optSize(boxSizingAdjustment))
	knownDimensions := sizeMaybeClamp(styleSize, minSize, maxSize)

	// Replaced elements and tables are not modelled.
	const isReplaced, isTable = false, false
	itemDirection := childStyle.Direction
	// Only horizontal-tb is supported, so only the inline axis can be
	// reversed. `auto` behaves as `normal` for absolutely positioned boxes.
	justifySelf := childStyle.JustifySelf.resolve(AlignItemsNormal).resolveSelfRelative(itemDirection, direction, true)
	alignSelf := childStyle.AlignSelf.resolve(AlignItemsNormal).resolveSelfRelative(itemDirection, direction, false)
	overflow := childStyle.Overflow
	scrollbarWidth := childStyle.ScrollbarWidth

	// Static positions are relative to the containing block's border box:
	// make them relative to the inset-resolution area.
	sp := candidate.staticPosition
	sp.X.area = line[float32]{start: sp.X.area.start - areaOffset.X, end: sp.X.area.end - areaOffset.X}
	sp.Y.area = line[float32]{start: sp.Y.area.start - areaOffset.Y, end: sp.Y.area.end - areaOffset.Y}

	horizontal := oofAxis{
		cbSize:         areaWidth,
		inset:          line[optF32]{start: left, end: right},
		margin:         line[optF32]{start: margin.Left, end: margin.Right},
		staticPosition: sp.X,
		alignment:      oofAlignmentFromResolved(justifySelf),
		safety:         justifySelf.Safety(),
		isInline:       true,
		reversed:       direction.isRTL(),
		isScrollAxis:   containerOverflow.X.isScrollContainer(),
	}
	vertical := oofAxis{
		cbSize:         areaHeight,
		inset:          line[optF32]{start: top, end: bottom},
		margin:         line[optF32]{start: margin.Top, end: margin.Bottom},
		staticPosition: sp.Y,
		alignment:      oofAlignmentFromResolved(alignSelf),
		safety:         alignSelf.Safety(),
		isInline:       false,
		reversed:       false,
		isScrollAxis:   containerOverflow.Y.isScrollContainer(),
	}
	stretchFitSize := Size[float32]{Width: horizontal.stretchFitSize(), Height: vertical.stretchFitSize()}
	// The space available to the box's border box is its stretch-fit size.
	clampedAvailable := sizeMaybeClampF(stretchFitSize, minSize, maxSize)
	availableSpace := Size[AvailableSpace]{Width: Definite(clampedAvailable.Width), Height: Definite(clampedAvailable.Height)}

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
		knownDimensions = sizeMaybeClamp(maybeApplyAspectRatio(knownDimensions, stretchAspectRatio), minSize, maxSize)
	}
	if knownDimensions.Height.isNone() && stretchHeight {
		knownDimensions.Height = some(stretchFitSize.Height)
		knownDimensions = sizeMaybeClamp(maybeApplyAspectRatio(knownDimensions, stretchAspectRatio), minSize, maxSize)
	}

	var finalSize, preFloorSize Size[float32]
	if knownDimensions.Width.isSome() && knownDimensions.Height.isSome() {
		preFloorSize = Size[float32]{Width: float32(knownDimensions.Width), Height: float32(knownDimensions.Height)}
	} else {
		measured := t.measureChildSizeBoth(candidate.node, knownDimensions, areaOpt, availableSpace, sizingModeContentSize)
		preFloorSize = sizeUnwrapOr(knownDimensions, measured)
	}
	finalSize = sizeMaybeClampF(preFloorSize, minSize, maxSize)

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
	location := Point[float32]{
		X: horizontal.position(finalSize.Width, horizontalMargin) + areaOffset.X,
		Y: vertical.position(finalSize.Height, verticalMargin) + areaOffset.Y,
	}

	// Scrollbars take up space in the axis opposite to the scrolling axis.
	var scrollbarSize Size[float32]
	if overflow.Y == OverflowScroll {
		scrollbarSize.Width = scrollbarWidth
	}
	if overflow.X == OverflowScroll {
		scrollbarSize.Height = scrollbarWidth
	}

	l := nodeLayout{
		order:                  candidate.order,
		size:                   finalSize,
		scrollableOverflowRect: layoutOutput.scrollableOverflowRect,
		scrollbarSize:          scrollbarSize,
		location:               location,
		padding:                padding,
		border:                 border,
		margin: Rect[float32]{
			Left:   horizontalMargin.start,
			Right:  horizontalMargin.end,
			Top:    verticalMargin.start,
			Bottom: verticalMargin.end,
		},
	}
	t.setUnroundedLayout(candidate.node, l)
	if childStyle.Display == DisplayNone {
		physBorder = Rect[int32]{}
	}
	t.setPhysBorder(candidate.node, physBorder)
	if t.shouldRecordPhysPlan() {
		rawStyleMin := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(childStyle.MinSize, areaOpt), aspectRatio), optSize(boxSizingAdjustment))
		pbFloorW := f32BitEq(finalSize.Width, paddingBorderSum.Width) && maybeClampF(preFloorSize.Width, rawStyleMin.Width, maxSize.Width) < paddingBorderSum.Width
		pbFloorH := f32BitEq(finalSize.Height, paddingBorderSum.Height) && maybeClampF(preFloorSize.Height, rawStyleMin.Height, maxSize.Height) < paddingBorderSum.Height
		nonAutoMW := margin.Left.unwrapOr(0) + margin.Right.unwrapOr(0)
		nonAutoMH := margin.Top.unwrapOr(0) + margin.Bottom.unwrapOr(0)
		stretchXOK := stretchWidth && aspectRatio.isNone() &&
			f32BitEq(finalSize.Width, stretchFitSize.Width) &&
			horizontal.insetModifiedContainingBlockSize()-nonAutoMW >= 0
		stretchYOK := stretchHeight && aspectRatio.isNone() &&
			f32BitEq(finalSize.Height, stretchFitSize.Height) &&
			vertical.insetModifiedContainingBlockSize()-nonAutoMH >= 0
		wMod := stretchWidth || aspectRatio.isSome() || !rootSizeMatchesStyle(childStyle.Size.Width, childStyle.BoxSizing, finalSize.Width, paddingBorderSum.Width, areaOpt.Width)
		hMod := stretchHeight || aspectRatio.isSome() || !rootSizeMatchesStyle(childStyle.Size.Height, childStyle.BoxSizing, finalSize.Height, paddingBorderSum.Height, areaOpt.Height)
		wDec := makePhysSizeDecision(childStyle.Size.Width, childStyle.BoxSizing, finalSize.Width, horizontalAxisSum(padding), areaOpt.Width, pbFloorW, wMod)
		hDec := makePhysSizeDecision(childStyle.Size.Height, childStyle.BoxSizing, finalSize.Height, verticalAxisSum(padding), areaOpt.Height, pbFloorH, hMod)
		p := physOOFPlan{
			node:       candidate.node,
			isGrid:     gridInfo != nil,
			colRefs:    colRefs,
			rowRefs:    rowRefs,
			x:          horizontal.buildDecision(finalSize.Width, wDec, horizontalMargin, stretchXOK),
			y:          vertical.buildDecision(finalSize.Height, hDec, verticalMargin, stretchYOK),
			padding:    padding,
			physBorder: physBorder,
		}
		if outPlan != nil {
			*outPlan = p
		} else {
			t.lastRootOOF = p
		}
	}
	return l
}
