// Ported from Taffy (MIT), commit 0064bd5, src/compute/mod.rs and
// src/compute/common/scrollable_overflow.rs.

package layout

import "math"

// computeRootLayout lays out the root node of a layout run.
//
// The root's containing block is the initial containing block (ICB), which
// has the size of the viewport (available) and is anchored at the origin:
//
//   - an absolute root is laid out by the out-of-flow positioning routine
//     with its static position at the ICB origin, if available is definite
//     in both axes (otherwise it is laid out as if it were in flow);
//   - a relative root is laid out in flow and then offset by its insets.
//
// Taffy then lays out out-of-flow boxes with no positioned ancestor against
// the ICB. In this port every node is positioned (there is no
// `position: static`), so every node is the containing block of its own
// absolute children and nothing is left for that final pass.
func (t *Tree) computeRootLayout(root NodeID, available Size[AvailableSpace]) {
	style := &t.nodes[root].style
	direction := style.Direction
	icbSize := availSizeIntoOptions(available)

	if style.Position == PositionAbsolute && icbSize.Width.isSome() && icbSize.Height.isSome() {
		areaSize := Size[float32]{Width: float32(icbSize.Width), Height: float32(icbSize.Height)}
		// The static position of the root places its margin box at the ICB origin.
		var start, end float32
		edge := axisStaticEdgeStart
		if direction.isRTL() {
			start, end = areaSize.Width, areaSize.Width
			edge = axisStaticEdgeEnd
		}
		candidate := oofCandidate{
			node:  root,
			order: 0,
			staticPosition: Point[axisStaticPosition]{
				X: axisStaticPosition{area: line[float32]{start: start, end: end}, align: alignFromKeyword(edge)},
				Y: staticPositionFromEdge(0, axisStaticEdgeStart),
			},
		}
		// The initial containing block is not a scroll container.
		t.layoutOOFBox(candidate, areaSize, Point[float32]{}, direction, Point[Overflow]{}, nil)
		return
	}
	t.computeInFlowRootLayout(root, available)
}

// computeInFlowRootLayout lays out an in-flow (or relative) root node against
// the available space and stores its layout.
func (t *Tree) computeInFlowRootLayout(root NodeID, available Size[AvailableSpace]) {
	style := &t.nodes[root].style
	availableWidth := available.Width.intoOption()

	// The available space passed to the root excludes the root's margins.
	rootMargin := resolveRectOrZero(style.Margin, availableWidth)
	rootAvailable := Size[AvailableSpace]{
		Width:  available.Width.maybeSubF(horizontalAxisSum(rootMargin)).maybeMaxF(0),
		Height: available.Height.maybeSubF(verticalAxisSum(rootMargin)).maybeMaxF(0),
	}

	inputs := layoutInput{
		knownDimensions:            sizeNone,
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 availSizeIntoOptions(available),
		availableSpace:             rootAvailable,
		sizingMode:                 sizingModeInherentSize,
		axis:                       requestedAxisBoth,
		runMode:                    runModePerformLayout,
	}
	prevFF := t.curFeedForward
	t.curFeedForward = newFeedForwardCtx(
		rootAxisFeedForward(rootAvailable.Width),
		rootAxisFeedForward(rootAvailable.Height),
	)
	output := t.computeChildLayout(root, inputs)
	t.curFeedForward = prevFF

	style = &t.nodes[root].style
	padding := resolveRectOrZero(style.Padding, availableWidth)
	border, physBorder := resolveBorder(style.Border, availableWidth, t.activeRoundingScale)
	margin := resolveRectOrZero(style.Margin, availableWidth)
	var scrollbarSize Size[float32]
	if style.Overflow.Y == OverflowScroll {
		scrollbarSize.Width = style.ScrollbarWidth
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarSize.Height = style.ScrollbarWidth
	}
	isRTL := style.Direction.isRTL()

	// The root's margin box is placed at the origin of the ICB.
	location := Point[float32]{X: margin.Left, Y: margin.Top}
	if isRTL && availableWidth.isSome() {
		location.X = float32(availableWidth) - output.size.Width - margin.Right
	}

	// A relatively positioned root is offset by its insets (resolved
	// against the ICB).
	if style.Position == PositionRelative {
		icbSize := availSizeIntoOptions(available)
		left := style.Inset.Left.maybeResolve(icbSize.Width)
		right := style.Inset.Right.maybeResolve(icbSize.Width)
		top := style.Inset.Top.maybeResolve(icbSize.Height)
		bottom := style.Inset.Bottom.maybeResolve(icbSize.Height)
		if isRTL {
			location.X += (-right).or(left).unwrapOr(0)
		} else {
			location.X += left.or(-right).unwrapOr(0)
		}
		location.Y += top.or(-bottom).unwrapOr(0)
	}

	t.setUnroundedCollapsed(root, false)
	t.setUnroundedLayout(root, nodeLayout{
		order:                  0,
		location:               location,
		size:                   output.size,
		scrollableOverflowRect: output.scrollableOverflowRect,
		scrollbarSize:          scrollbarSize,
		padding:                padding,
		border:                 border,
		margin:                 margin,
	})
	if style.Display == DisplayNone {
		physBorder = Rect[int32]{}
	}
	t.setPhysBorder(root, physBorder)
}

// computeHiddenLayout gives a node and its descendants a zero layout while
// dropping any cached final layout and retaining valid size measurements.
func (t *Tree) computeHiddenLayout(id NodeID) layoutOutput {
	if n := &t.nodes[id]; n.cache.dropFinalLayout() && n.hasParent {
		n.evictedGen = t.nodes[n.parent].cacheGen
	}
	if len(t.observedConstraints) > 0 {
		delete(t.observedFeedForward, id)
		if obs, ok := t.observedConstraints[id]; ok {
			obs.Active = false
			t.observedConstraints[id] = obs
		}
	}
	t.setUnroundedLayout(id, layoutWithOrder(0))
	t.setPhysBorder(id, Rect[int32]{})
	for _, child := range t.childIDs(id) {
		t.computeChildLayout(child, hiddenLayoutInput)
	}
	return hiddenLayoutOutput
}

// roundLayout snaps the computed layout to multiples of 1/scale.
//
// To avoid gaps, rounding is based on cumulative (viewport-relative)
// coordinates rather than parent-relative ones, and widths/heights are the
// difference of rounded edges. Unrounded layouts are kept separately so
// already-rounded values are never rounded again.
//
// A node's rounded layout depends only on its unrounded layout and its
// parent's cumulative position, so subtrees where neither changed since the
// last pass are skipped (unless a full pass is due).
func (t *Tree) roundLayout(root NodeID, scale float32, origin Point[float32]) {
	t.physRects = ensureSliceLen(t.physRects, len(t.nodes))
	t.roundLayoutInner(root, origin.X, origin.Y, float64(origin.X), float64(origin.Y), scale, float64(scale), t.roundAll, false)
	t.roundAll = false
}

// roundLayoutInner reports whether a rounded layout in id's subtree changed,
// and marks the nodes whose subtree's did (see ChangedSince). It also writes
// integer physical border-box edges into t.physRects using float64 cumulative
// origins so deep trees never accumulate float32 drift.
func (t *Tree) roundLayoutInner(id NodeID, cumulativeX, cumulativeY float32, cumulativeX64, cumulativeY64 float64, scale float32, scale64 float64, all, forcePhys bool) bool {
	n := &t.nodes[id]
	origin := Point[float32]{X: cumulativeX, Y: cumulativeY}
	self := all || n.layoutChanged || !f32BitEq(n.roundScale, scale) || !pointBitEq(n.roundOrigin, origin)
	if !self && !forcePhys && !n.subtreeChanged {
		return false
	}
	unroundedChanged := n.layoutChanged
	n.layoutChanged, n.subtreeChanged = false, false
	changed := false
	childForcePhys := forcePhys
	nodeX64 := cumulativeX64 + float64(n.unrounded.location.X)
	nodeY64 := cumulativeY64 + float64(n.unrounded.location.Y)
	if self || forcePhys {
		oldScale := n.roundScale
		oldOrigin := n.roundOrigin
		oldPhys := t.physRects[id]
		newPhys := PhysRect{
			X0: roundPhysCoord(nodeX64, scale64),
			Y0: roundPhysCoord(nodeY64, scale64),
			// Match the solver's float32(loc+size) for sibling end edges while
			// preserving float64 cumulative origins across tree depth.
			X1: roundPhysCoord(cumulativeX64+float64(n.unrounded.location.X+n.unrounded.size.Width), scale64),
			Y1: roundPhysCoord(cumulativeY64+float64(n.unrounded.location.Y+n.unrounded.size.Height), scale64),
		}
		t.physRects[id] = newPhys
		n.roundOrigin = origin
		n.roundScale = scale
		old := n.final
		oldCollapsed := n.collapsed
		roundInto(&n.final, &n.unrounded, cumulativeX, cumulativeY, scale)
		n.collapsed = n.unroundedCollapsed
		changed = oldScale <= 0 || !nodeLayoutBitEq(n.final, old) || newPhys != oldPhys || n.collapsed != oldCollapsed || (unroundedChanged && n.leaf != nil)
		// Propagate physical recomputation if the ancestor moved or changed
		// scale, even if float32 rounding absorbed the delta in child origins.
		if unroundedChanged || !pointBitEq(oldOrigin, origin) || !f32BitEq(oldScale, scale) {
			childForcePhys = true
		}
	}
	cumulativeX += n.unrounded.location.X
	cumulativeY += n.unrounded.location.Y

	// Taffy visits in-flow children here and out-of-flow boxes through their
	// containing block's hoisted child list. Every absolute box's
	// containing block is its parent in this port, so visiting all children
	// is equivalent.
	for _, child := range t.childIDs(id) {
		if t.roundLayoutInner(child, cumulativeX, cumulativeY, nodeX64, nodeY64, scale, scale64, all, childForcePhys) {
			changed = true
		}
	}
	if changed {
		n.changed = t.generation + 1
	}
	return changed
}

// roundInto sets l to the unrounded layout u rounded given the parent's
// cumulative position.
func roundInto(l, u *nodeLayout, parentX, parentY, scale float32) {
	*l = *u
	r := func(v float32) float32 { return roundf(v*scale) / scale }

	cumulativeX := parentX + u.location.X
	cumulativeY := parentY + u.location.Y

	l.location.X = r(cumulativeX) - r(parentX)
	l.location.Y = r(cumulativeY) - r(parentY)
	l.size.Width = r(cumulativeX+u.size.Width) - r(cumulativeX)
	l.size.Height = r(cumulativeY+u.size.Height) - r(cumulativeY)
	l.scrollbarSize.Width = r(u.scrollbarSize.Width)
	l.scrollbarSize.Height = r(u.scrollbarSize.Height)
	l.border.Left = r(cumulativeX+u.border.Left) - r(cumulativeX)
	l.border.Right = r(cumulativeX+u.size.Width) - r(cumulativeX+u.size.Width-u.border.Right)
	l.border.Top = r(cumulativeY+u.border.Top) - r(cumulativeY)
	l.border.Bottom = r(cumulativeY+u.size.Height) - r(cumulativeY+u.size.Height-u.border.Bottom)
	l.padding.Left = r(cumulativeX+u.padding.Left) - r(cumulativeX)
	l.padding.Right = r(cumulativeX+u.size.Width) - r(cumulativeX+u.size.Width-u.padding.Right)
	l.padding.Top = r(cumulativeY+u.padding.Top) - r(cumulativeY)
	l.padding.Bottom = r(cumulativeY+u.size.Height) - r(cumulativeY+u.size.Height-u.padding.Bottom)
	l.scrollableOverflowRect.Left = r(cumulativeX+u.scrollableOverflowRect.Left) - r(cumulativeX)
	l.scrollableOverflowRect.Right = r(cumulativeX+u.scrollableOverflowRect.Right) - r(cumulativeX)
	l.scrollableOverflowRect.Top = r(cumulativeY+u.scrollableOverflowRect.Top) - r(cumulativeY)
	l.scrollableOverflowRect.Bottom = r(cumulativeY+u.scrollableOverflowRect.Bottom) - r(cumulativeY)
}

// computeScrollableOverflowContribution returns the rectangle a node
// contributes to its parent's scrollable overflow rectangle.
//
// location is the node's border-box position measured from the parent's
// scroll origin (mirrored for RTL). The node's own scrollable overflow
// propagates only where its overflow is visible; a scroll container
// contributes only its border box. Boxes wholly before the scroll origin add
// no forward extent to a scroll container. (Taffy also
// handles CSS containment, which is not supported here.)
func computeScrollableOverflowContribution(location Point[float32], size Size[float32], scrollableOverflowRect Rect[float32], overflow Point[Overflow], parentIsScrollContainer, reverseInline bool) Rect[float32] {
	// Each overflow rect is relative to its own inline start. Express the
	// child's extent in its parent's axes before applying the child's origin.
	if reverseInline {
		scrollableOverflowRect.Left, scrollableOverflowRect.Right = size.Width-scrollableOverflowRect.Right, size.Width-scrollableOverflowRect.Left
	}
	isScrollContainer := overflow.X.isScrollContainer() || overflow.Y.isScrollContainer()
	propagatesX := !isScrollContainer && overflow.X == OverflowVisible
	propagatesY := !isScrollContainer && overflow.Y == OverflowVisible
	endWidth, endHeight := size.Width, size.Height
	if propagatesX {
		endWidth = f32Max(size.Width, scrollableOverflowRect.Right)
	}
	if propagatesY {
		endHeight = f32Max(size.Height, scrollableOverflowRect.Bottom)
	}
	var startX, startY float32
	if propagatesX {
		startX = f32Min(0, scrollableOverflowRect.Left)
	}
	if propagatesY {
		startY = f32Min(0, scrollableOverflowRect.Top)
	}
	// Evaluate each axis independently so a zero forward extent on one axis
	// never discards negative overflow on the other axis.
	hasX := endWidth > 0 || startX < 0
	hasY := endHeight > 0 || startY < 0
	if !hasX && !hasY {
		return Rect[float32]{}
	}
	var contribution Rect[float32]
	if hasX {
		contribution.Left = location.X + startX
		contribution.Right = location.X + endWidth
	}
	if hasY {
		contribution.Top = location.Y + startY
		contribution.Bottom = location.Y + endHeight
	}
	if parentIsScrollContainer {
		return Rect[float32]{
			Left:   f32Min(0, contribution.Left),
			Right:  f32Max(0, contribution.Right),
			Top:    f32Min(0, contribution.Top),
			Bottom: f32Max(0, contribution.Bottom),
		}
	}
	return contribution
}

// feedForwardAxis describes the feed-forward constraint on one axis of a node's
// outer border box (or inner content box after toInnerFeedForward).
type feedForwardAxis struct {
	min             float32
	max             float32
	tight           bool
	basisKnown      bool
	unboundedScroll bool
}

// feedForwardCtx carries the two-axis feed-forward provenance for the node
// currently being laid out. valid is always true when constructed by
// newFeedForwardCtx.
type feedForwardCtx struct {
	x, y  feedForwardAxis
	valid bool
}

func newFeedForwardCtx(x, y feedForwardAxis) feedForwardCtx {
	return feedForwardCtx{x: x, y: y, valid: true}
}

func (c feedForwardCtx) getAbs(axis absoluteAxis) feedForwardAxis {
	if axis == absoluteAxisHorizontal {
		return c.x
	}
	return c.y
}

func (c feedForwardCtx) main(dir FlexDirection) feedForwardAxis {
	if dir.isRow() {
		return c.x
	}
	return c.y
}

func (c feedForwardCtx) cross(dir FlexDirection) feedForwardAxis {
	if dir.isRow() {
		return c.y
	}
	return c.x
}

func sanitizeFFNonNeg(v float32) float32 {
	if v != v || v <= 0 || math.IsInf(float64(v), 1) {
		return 0
	}
	return v
}

func tightFFAxis(v float32, basisKnown bool) feedForwardAxis {
	v = sanitizeFFNonNeg(v)
	return feedForwardAxis{min: v, max: v, tight: true, basisKnown: basisKnown}
}

func looseFFAxis(lo, hi float32, basisKnown, unboundedScroll bool) feedForwardAxis {
	lo = sanitizeFFNonNeg(lo)
	if hi != hi || hi <= 0 {
		hi = 0
	}
	if hi <= lo {
		hi = posInf32
	}
	return feedForwardAxis{
		min:             lo,
		max:             hi,
		tight:           false,
		basisKnown:      basisKnown,
		unboundedScroll: unboundedScroll,
	}
}

func rootAxisFeedForward(av AvailableSpace) feedForwardAxis {
	basisKnown := av.IsDefinite()
	if basisKnown {
		hi := sanitizeFFNonNeg(av.Value)
		if hi <= 0 {
			return feedForwardAxis{min: 0, max: posInf32, tight: false, basisKnown: basisKnown}
		}
		return feedForwardAxis{min: 0, max: hi, tight: false, basisKnown: basisKnown}
	}
	return feedForwardAxis{min: 0, max: posInf32, tight: false, basisKnown: basisKnown}
}

func hasPercentEdgesX(style *Style) bool {
	return style.Padding.Left.Kind == DimPercent || style.Padding.Right.Kind == DimPercent ||
		style.Border.Left.Kind == DimPercent || style.Border.Right.Kind == DimPercent
}

func hasPercentEdgesY(style *Style) bool {
	return style.Padding.Top.Kind == DimPercent || style.Padding.Bottom.Kind == DimPercent ||
		style.Border.Top.Kind == DimPercent || style.Border.Bottom.Kind == DimPercent
}

func axisDimUnknown(d Dimension, axisBasisKnown, unknownPB bool, boxSizing BoxSizing) bool {
	if d.Kind == DimPercent && !axisBasisKnown {
		return true
	}
	return d.Kind != DimAuto && boxSizing == ContentBox && unknownPB
}

func resolveKnownSizePair(s Size[Dimension], parentSize Size[optF32], unknownX, unknownY bool, aspectRatio optF32, boxSizing BoxSizing, pb Size[float32], unknownPBX, unknownPBY bool) Size[optF32] {
	var raw Size[optF32]
	if !unknownX {
		raw.Width = s.Width.maybeResolve(parentSize.Width)
	}
	if !unknownY {
		raw.Height = s.Height.maybeResolve(parentSize.Height)
	}
	if aspectRatio.isSome() {
		// Only transfer across axes when the source axis is known (not an unknown percentage).
		if raw.Width.isSome() && s.Height.IsAuto() && !unknownX {
			raw = maybeApplyAspectRatio(raw, aspectRatio)
		} else if raw.Height.isSome() && s.Width.IsAuto() && !unknownY {
			raw = maybeApplyAspectRatio(raw, aspectRatio)
		}
	}
	if boxSizing == ContentBox {
		if !unknownPBX {
			raw.Width = raw.Width.maybeAdd(some(pb.Width))
		} else {
			raw.Width = none
		}
		if !unknownPBY {
			raw.Height = raw.Height.maybeAdd(some(pb.Height))
		} else {
			raw.Height = none
		}
	}
	return raw
}

type selfAxisFFInput struct {
	parent               feedForwardAxis
	definitePB           float32
	safePreferred        optF32
	safeMin              optF32
	safeMax              optF32
	leafMin              optF32
	leafMax              optF32
	unknownPB            bool
	unknownPref          bool
	unknownMin           bool
	unknownMax           bool
	aspectPolluted       bool
	inherentMode         bool
	containerClampsKnown bool
	ratioHeightCap       optF32
}

func refineSingleSelfAxis(in selfAxisFFInput) feedForwardAxis {
	polluted := func(cand float32) bool {
		if in.aspectPolluted {
			return true
		}
		return in.ratioHeightCap.isSome() && float32(in.ratioHeightCap) > cand
	}

	// Branch 1: inherit parent Tight.
	if in.parent.tight {
		if !in.unknownPB && !in.unknownMin && !in.unknownMax {
			base := f32Max(in.parent.min, in.definitePB)
			leafVal := f32Max(maybeClampF(in.parent.min, in.leafMin, in.leafMax), in.definitePB)
			containerVal := base
			if in.containerClampsKnown {
				containerVal = f32Max(maybeClampF(in.parent.min, in.safeMin, in.safeMax), in.definitePB)
			}
			if leafVal == base && containerVal == base && !polluted(base) {
				return tightFFAxis(base, in.parent.basisKnown)
			}
		}
		var lo float32
		if !in.unknownPB {
			lo = in.definitePB
		}
		return looseFFAxis(lo, posInf32, in.parent.basisKnown, in.parent.unboundedScroll)
	}

	// minMaxLocked: max <= max(safeMin, definitePB) forces Tight even when preferred is unknown.
	if in.inherentMode && !in.unknownPB && !in.unknownMin && !in.unknownMax && in.safeMax.isSome() && in.leafMax.isSome() {
		locked := f32Max(in.safeMin.unwrapOr(0), in.definitePB)
		if float32(in.safeMax) <= locked && float32(in.leafMax) <= locked && !polluted(locked) {
			return tightFFAxis(locked, in.parent.basisKnown)
		}
	}

	// Branch 2: self Tight from own definite preferred size.
	if in.inherentMode && !in.unknownPB && !in.unknownPref && !in.unknownMin && !in.unknownMax && in.safePreferred.isSome() {
		containerVal := f32Max(maybeClampF(float32(in.safePreferred), in.safeMin, in.safeMax), in.definitePB)
		leafVal := f32Max(maybeClampF(float32(in.safePreferred), in.leafMin, in.leafMax), in.definitePB)
		if leafVal == containerVal && !polluted(containerVal) {
			return tightFFAxis(containerVal, in.parent.basisKnown)
		}
	}

	// Branch 3: Loose / Unbounded preserving independent resolvable absolute Min / Max.
	lo := in.parent.min
	if !in.unknownPB {
		lo = f32Max(lo, in.definitePB)
	}
	if !in.unknownMin && in.leafMin.isSome() {
		lo = f32Max(lo, float32(in.leafMin))
	}
	hi := in.parent.max
	if in.unknownPB || in.unknownMin || in.aspectPolluted {
		hi = posInf32
	} else if !in.unknownMax && in.leafMax.isSome() {
		hi = f32Min(hi, float32(in.leafMax))
	}
	if isFinite(hi) && (polluted(hi) || (!in.unknownMin && in.safeMin.isSome() && float32(in.safeMin) > hi)) {
		hi = posInf32
	}
	return looseFFAxis(lo, hi, in.parent.basisKnown, in.parent.unboundedScroll)
}

func refineSelfFeedForward(style *Style, inputs layoutInput, incoming feedForwardCtx) feedForwardCtx {
	if !incoming.valid {
		return feedForwardCtx{}
	}
	inherent := inputs.sizingMode == sizingModeInherentSize
	aspectRatio := style.aspectRatioOpt()

	unknownPBX := hasPercentEdgesX(style) && !incoming.x.basisKnown
	unknownPBY := hasPercentEdgesY(style) && !incoming.x.basisKnown

	padding := resolveRectOrZero(style.Padding, inputs.parentSize.Width)
	border := resolveRectOrZero(style.Border, inputs.parentSize.Width)
	pbSum := sumAxes(rectAdd(padding, border))

	rawUnkPrefX := inherent && axisDimUnknown(style.Size.Width, incoming.x.basisKnown, unknownPBX, style.BoxSizing)
	rawUnkPrefY := inherent && axisDimUnknown(style.Size.Height, incoming.y.basisKnown, unknownPBY, style.BoxSizing)
	rawUnkMinX := axisDimUnknown(style.MinSize.Width, incoming.x.basisKnown, unknownPBX, style.BoxSizing)
	rawUnkMinY := axisDimUnknown(style.MinSize.Height, incoming.y.basisKnown, unknownPBY, style.BoxSizing)
	rawUnkMaxX := axisDimUnknown(style.MaxSize.Width, incoming.x.basisKnown, unknownPBX, style.BoxSizing)
	rawUnkMaxY := axisDimUnknown(style.MaxSize.Height, incoming.y.basisKnown, unknownPBY, style.BoxSizing)

	unkPrefX, unkPrefY := rawUnkPrefX, rawUnkPrefY
	unkMinX, unkMinY := rawUnkMinX, rawUnkMinY
	unkMaxX, unkMaxY := rawUnkMaxX, rawUnkMaxY
	var aspectPollutedX, aspectPollutedY bool
	if aspectRatio.isSome() {
		if inherent && style.Size.Width.IsAuto() && style.Size.Height.Kind != DimAuto && (rawUnkPrefY || (style.BoxSizing == ContentBox && unknownPBX)) {
			unkPrefX = true
			aspectPollutedX = true
		}
		if inherent && style.Size.Height.IsAuto() && style.Size.Width.Kind != DimAuto && (rawUnkPrefX || (style.BoxSizing == ContentBox && unknownPBY)) {
			unkPrefY = true
			aspectPollutedY = true
		}
		if style.MinSize.Width.IsAuto() && style.MinSize.Height.Kind != DimAuto && (rawUnkMinY || (style.BoxSizing == ContentBox && unknownPBX)) {
			unkMinX = true
			aspectPollutedX = true
		}
		if style.MinSize.Height.IsAuto() && style.MinSize.Width.Kind != DimAuto && (rawUnkMinX || (style.BoxSizing == ContentBox && unknownPBY)) {
			unkMinY = true
			aspectPollutedY = true
		}
		if style.MaxSize.Width.IsAuto() && style.MaxSize.Height.Kind != DimAuto && (rawUnkMaxY || (style.BoxSizing == ContentBox && unknownPBX)) {
			unkMaxX = true
			aspectPollutedX = true
		}
		if style.MaxSize.Height.IsAuto() && style.MaxSize.Width.Kind != DimAuto && (rawUnkMaxX || (style.BoxSizing == ContentBox && unknownPBY)) {
			unkMaxY = true
			aspectPollutedY = true
		}
	}

	safeMin := resolveKnownSizePair(style.MinSize, inputs.parentSize, rawUnkMinX, rawUnkMinY, aspectRatio, style.BoxSizing, pbSum, unknownPBX, unknownPBY)
	safeMax := resolveKnownSizePair(style.MaxSize, inputs.parentSize, rawUnkMaxX, rawUnkMaxY, aspectRatio, style.BoxSizing, pbSum, unknownPBX, unknownPBY)
	safePref := sizeNone
	if inherent {
		safePref = resolveKnownSizePair(style.Size, inputs.parentSize, rawUnkPrefX, rawUnkPrefY, aspectRatio, style.BoxSizing, pbSum, unknownPBX, unknownPBY)
	}
	if unkMinX {
		safeMin.Width = none
	}
	if unkMinY {
		safeMin.Height = none
	}
	if unkMaxX {
		safeMax.Width = none
	}
	if unkMaxY {
		safeMax.Height = none
	}
	if unkPrefX {
		safePref.Width = none
	}
	if unkPrefY {
		safePref.Height = none
	}

	leafMin, leafMax := sizeNone, sizeNone
	if inherent {
		leafMin = safeMin
		leafMax = safeMax
		if aspectRatio.isSome() && style.MaxSize.Width.IsAuto() {
			leafMax.Width = none
		}
		if aspectRatio.isSome() && style.MaxSize.Height.IsAuto() {
			leafMax.Height = none
		}
	}
	containerClampsKnownX := style.Display == DisplayGrid || style.FlexDirection.isColumn()
	containerClampsKnownY := style.Display == DisplayGrid || style.FlexDirection.isRow()

	outX := refineSingleSelfAxis(selfAxisFFInput{
		parent:               incoming.x,
		definitePB:           pbSum.Width,
		safePreferred:        safePref.Width,
		safeMin:              safeMin.Width,
		safeMax:              safeMax.Width,
		leafMin:              leafMin.Width,
		leafMax:              leafMax.Width,
		unknownPB:            unknownPBX,
		unknownPref:          unkPrefX,
		unknownMin:           unkMinX,
		unknownMax:           unkMaxX,
		aspectPolluted:       aspectPollutedX,
		inherentMode:         inherent,
		containerClampsKnown: containerClampsKnownX,
		ratioHeightCap:       none,
	})

	ratioHeightCap := none
	if inherent && aspectRatio.isSome() {
		if !outX.tight {
			aspectPollutedY = true
		} else {
			ratioHeightCap = some(sanitizeNonNegFinite(outX.min / float32(aspectRatio)))
		}
	}

	outY := refineSingleSelfAxis(selfAxisFFInput{
		parent:               incoming.y,
		definitePB:           pbSum.Height,
		safePreferred:        safePref.Height,
		safeMin:              safeMin.Height,
		safeMax:              safeMax.Height,
		leafMin:              leafMin.Height,
		leafMax:              leafMax.Height,
		unknownPB:            unknownPBY,
		unknownPref:          unkPrefY,
		unknownMin:           unkMinY,
		unknownMax:           unkMaxY,
		aspectPolluted:       aspectPollutedY,
		inherentMode:         inherent,
		containerClampsKnown: containerClampsKnownY,
		ratioHeightCap:       ratioHeightCap,
	})

	return newFeedForwardCtx(outX, outY)
}

func toInnerSingleAxis(self feedForwardAxis, overflow Overflow, inset float32, unknownPB bool) feedForwardAxis {
	if overflow == OverflowScroll {
		return feedForwardAxis{
			min:             0,
			max:             posInf32,
			tight:           false,
			basisKnown:      self.tight && !unknownPB,
			unboundedScroll: true,
		}
	}
	if unknownPB {
		return looseFFAxis(0, self.max, false, self.unboundedScroll)
	}
	if self.tight {
		return tightFFAxis(f32Max(self.min-inset, 0), true)
	}
	lo := f32Max(self.min-inset, 0)
	hi := posInf32
	if !math.IsInf(float64(self.max), 1) {
		hi = f32Max(self.max-inset, 0)
	}
	return looseFFAxis(lo, hi, false, self.unboundedScroll)
}

func toInnerFeedForward(style *Style, inputs layoutInput, selfFF feedForwardCtx) feedForwardCtx {
	if !selfFF.valid {
		return feedForwardCtx{}
	}
	unknownPBX := hasPercentEdgesX(style) && !selfFF.x.basisKnown
	unknownPBY := hasPercentEdgesY(style) && !selfFF.x.basisKnown

	padding := resolveRectOrZero(style.Padding, inputs.parentSize.Width)
	border := resolveRectOrZero(style.Border, inputs.parentSize.Width)
	inset := sumAxes(rectAdd(padding, border))
	if style.Overflow.Y == OverflowScroll {
		inset.Width += style.ScrollbarWidth
	}
	if style.Overflow.X == OverflowScroll {
		inset.Height += style.ScrollbarWidth
	}
	return newFeedForwardCtx(
		toInnerSingleAxis(selfFF.x, style.Overflow.X, inset.Width, unknownPBX),
		toInnerSingleAxis(selfFF.y, style.Overflow.Y, inset.Height, unknownPBY),
	)
}

func axisToObservedBounds(a feedForwardAxis) (minV, maxV float32) {
	if a.tight {
		v := sanitizeFFNonNeg(a.min)
		return v, v
	}
	lo := sanitizeFFNonNeg(a.min)
	hi := a.max
	if hi != hi || hi <= lo {
		hi = posInf32
	}
	return lo, hi
}

func (t *Tree) recordObservedConstraints(id NodeID, n *node, inputs layoutInput) {
	selfFF := refineSelfFeedForward(&n.style, inputs, t.curFeedForward)
	innerFF := toInnerFeedForward(&n.style, inputs, selfFF)
	minW, maxW := axisToObservedBounds(innerFF.x)
	minH, maxH := axisToObservedBounds(innerFF.y)
	t.observedConstraints[id] = ObservedConstraints{
		MinWidth:  minW,
		MaxWidth:  maxW,
		MinHeight: minH,
		MaxHeight: maxH,
		Active:    true,
	}
}
