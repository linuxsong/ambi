// Ported from Taffy (MIT), commit 0064bd5, src/compute/mod.rs and
// src/compute/common/scrollable_overflow.rs.

package layout

import "math"

// computeRootLayout lays out the root node of a layout run in the solver's
// continuous float64 domain (physical px when scale > 0, logical px when 0).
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
func (t *Tree) computeRootLayout(root NodeID, available Size[availableSpace64]) {
	style := &t.nodes[root].style
	direction := style.Direction
	icbSize := availSizeIntoOptions(available)

	// A hidden root has no box: it always takes the in-flow path, which stores
	// its zero layout.
	if style.Display != DisplayNone && style.Position == PositionAbsolute && icbSize.Width.isSome() && icbSize.Height.isSome() {
		areaSize := Size[float64]{Width: float64(icbSize.Width), Height: float64(icbSize.Height)}
		// The static position of the root places its margin box at the ICB origin.
		var start, end float64
		edge := axisStaticEdgeStart
		if direction.isRTL() {
			start, end = areaSize.Width, areaSize.Width
			edge = axisStaticEdgeEnd
		}
		candidate := oofCandidate{
			node:  root,
			order: 0,
			staticPosition: Point[axisStaticPosition]{
				X: axisStaticPosition{area: line[float64]{start: start, end: end}, align: alignFromKeyword(edge)},
				Y: staticPositionFromEdge(0, axisStaticEdgeStart),
			},
		}
		// The initial containing block is not a scroll container.
		icbFrame := newBoxFrame(areaSize, Rect[float64]{}, Rect[float64]{}, Rect[float64]{})
		area := newOOFPositioningArea(areaSize, &icbFrame)
		t.layoutOOFBox(candidate, area, direction, Point[Overflow]{}, nil)
		return
	}
	t.computeInFlowRootLayout(root, available)
}

// computeInFlowRootLayout lays out an in-flow (or relative) root node against
// the available space and stores its layout.
func (t *Tree) computeInFlowRootLayout(root NodeID, available Size[availableSpace64]) {
	style := &t.nodes[root].style
	availableWidth := available.Width.intoOption()
	effScale := t.effScale()

	// The available space passed to the root excludes the root's margins.
	rootMargin := resolveRectOrZero(style.Margin, availableWidth, effScale)
	rootAvailable := Size[availableSpace64]{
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
		ctx:                        rootCtx(style, available),
	}
	output := t.computeChildLayout(root, inputs)

	style = &t.nodes[root].style
	padding := resolveRectOrZero(style.Padding, availableWidth, effScale)
	border, physBorder := resolveBorder(style.Border, availableWidth, t.activeRoundingScale)
	margin := resolveRectOrZero(style.Margin, availableWidth, effScale)
	var scrollbarSize Size[float64]
	if style.Overflow.Y == OverflowScroll {
		scrollbarSize.Width = float64(style.ScrollbarWidth) * effScale
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarSize.Height = float64(style.ScrollbarWidth) * effScale
	}
	isRTL := style.Direction.isRTL()

	// The root's margin box is placed at the origin of the ICB.
	location := Point[float64]{X: margin.Left, Y: margin.Top}
	if isRTL && availableWidth.isSome() {
		location.X = float64(availableWidth) - output.size.Width - margin.Right
	}

	// A relatively positioned root is offset by its insets (resolved
	// against the ICB).
	if style.Position == PositionRelative {
		icbSize := availSizeIntoOptions(available)
		left := style.Inset.Left.maybeResolve(icbSize.Width, effScale)
		right := style.Inset.Right.maybeResolve(icbSize.Width, effScale)
		top := style.Inset.Top.maybeResolve(icbSize.Height, effScale)
		bottom := style.Inset.Bottom.maybeResolve(icbSize.Height, effScale)
		if isRTL {
			location.X += (-right).or(left).unwrapOr(0)
		} else {
			location.X += left.or(-right).unwrapOr(0)
		}
		location.Y += top.or(-bottom).unwrapOr(0)
	}

	t.setUnroundedCollapsed(root, false)
	rootLayout := nodeLayout64{
		order:                  0,
		location:               location,
		size:                   output.size,
		scrollableOverflowRect: output.scrollableOverflowRect,
		scrollbarSize:          scrollbarSize,
		padding:                padding,
		border:                 border,
		margin:                 margin,
	}
	end := Point[float64]{X: location.X + output.size.Width, Y: location.Y + output.size.Height}
	if style.Display == DisplayNone {
		rootLayout = layoutWithOrder64(0)
		end = Point[float64]{}
	}
	t.setUnroundedLayout(root, &rootLayout, end)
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
		t.nodes[id].observed &^= nodeLaidOut
	}
	hiddenLayout := layoutWithOrder64(0)
	t.setUnroundedLayout(id, &hiddenLayout, Point[float64]{})
	t.setPhysBorder(id, Rect[int32]{})
	for _, child := range t.childIDs(id) {
		t.computeChildLayout(child, hiddenLayoutInput)
	}
	return hiddenLayoutOutput
}

// roundLayout snaps the physical-domain computed layout to integer physical
// pixels and projects logical compatible Layout values into node.final.
//
// Because n.unrounded is already solved in continuous physical float64 pixels
// when scale > 0, edges are snapped directly via cumulative physical
// coordinates without re-multiplying by scale. Both edges of each box go
// through the parent's physicalFrame, so edges stored with the same value get
// the same pixel. Subtrees whose unrounded layout, cumulative origin and
// ancestors' layouts did not change since the last pass are skipped.
func (t *Tree) roundLayout(root NodeID, scale float32, origin Point[float32]) {
	t.physGeoms = ensureSliceLen(t.physGeoms, len(t.nodes))
	t.physBorders = ensureSliceLen(t.physBorders, len(t.nodes))
	scale64 := float64(scale)
	frame := physicalFrame{
		x: rootAxisFrame(float64(origin.X) * scale64),
		y: rootAxisFrame(float64(origin.Y) * scale64),
	}
	t.roundLayoutInner(root, &frame, scale, scale64, t.roundAll, false)
	t.roundAll = false
}

// roundLayoutInner reports whether a rounded layout in id's subtree changed,
// and marks the nodes whose subtree's did (see ChangedSince). It writes
// integer physical geometry into t.physGeoms. forcePhys is set below a
// changed ancestor: its frame may have moved even if id's origin did not.
func (t *Tree) roundLayoutInner(id NodeID, parent *physicalFrame, scale float32, scale64 float64, all, forcePhys bool) bool {
	n := &t.nodes[id]
	origin := Point[float64]{X: parent.x.origin, Y: parent.y.origin}
	rtl := n.style.Direction.isRTL()
	self := all || n.layoutChanged || n.roundRTL != rtl || !f32BitEq(n.roundScale, scale) || !point64BitEq(n.roundOrigin, origin)
	if !self && !forcePhys && !n.subtreeChanged {
		return false
	}
	unroundedChanged := n.layoutChanged
	n.layoutChanged, n.subtreeChanged = false, false
	changed := false
	childForcePhys := forcePhys
	u := &n.unrounded
	end := t.physEnd(id)
	snapped := line[float64]{start: parent.x.snap(u.location.X), end: parent.x.snap(end.X)}
	snappedY := line[float64]{start: parent.y.snap(u.location.Y), end: parent.y.snap(end.Y)}
	gutter := scrollbarInset(Point[float64]{X: u.scrollbarSize.Width, Y: u.scrollbarSize.Height}, n.style.Direction)
	selfFrame := physicalFrame{
		x: parent.x.childFrame(line[float64]{start: u.location.X, end: end.X}, snapped, u.size.Width,
			horizontalEdges(u.border), horizontalEdges(gutter), horizontalEdges(u.padding)),
		y: parent.y.childFrame(line[float64]{start: u.location.Y, end: end.Y}, snappedY, u.size.Height,
			verticalEdges(u.border), verticalEdges(gutter), verticalEdges(u.padding)),
	}
	if self || forcePhys {
		oldScale := n.roundScale
		oldOrigin := n.roundOrigin
		oldRTL := n.roundRTL
		oldGeom := t.physGeoms[id]
		border := t.physBorders[id]
		newGeom, layoutPhys := commitPhysicalNode(u, &selfFrame, border, rtl, scale64, scale)
		t.physGeoms[id] = newGeom
		n.roundOrigin = origin
		n.roundRTL = rtl
		n.roundScale = scale
		old := n.final
		oldCollapsed := n.collapsed
		roundInto(&n.final, u, parent, &selfFrame, &layoutPhys, scale64)
		n.collapsed = n.unroundedCollapsed
		// A direction flip moves the scrollbar side or a collapsed padding box
		// in PhysicalGeometry even if every stored box is unchanged.
		paddingReversed := int64(newGeom.borderBox.X1)-int64(newGeom.borderBox.X0) < int64(border.Left)+int64(border.Right)
		rtlMoved := oldRTL != rtl && (newGeom.scrollbar.Width != 0 || oldGeom.scrollbar.Width != 0 || paddingReversed)
		scaleChanged := !f32BitEq(oldScale, scale)
		changed = oldScale <= 0 || scaleChanged || !nodeLayoutBitEq(&n.final, &old) || newGeom != oldGeom || rtlMoved || n.collapsed != oldCollapsed || (unroundedChanged && n.leaf != nil)
		if unroundedChanged || oldRTL != rtl || !point64BitEq(oldOrigin, origin) || scaleChanged {
			childForcePhys = true
		}
	}

	// Taffy visits in-flow children here and out-of-flow boxes through their
	// containing block's hoisted child list. Every absolute box's
	// containing block is its parent in this port, so visiting all children
	// is equivalent.
	if children := t.childIDs(id); len(children) > 0 {
		for _, child := range children {
			if t.roundLayoutInner(child, &selfFrame, scale, scale64, all, childForcePhys) {
				changed = true
			}
		}
	}
	if changed {
		n.changed = t.generation + 1
	}
	return changed
}

// committedLayoutPhys carries unclamped float64 physical scrollbar and overflow
// values on the stack from commitPhysicalNode to roundInto so Layout stays in
// one consistent float32 logical domain without enlarging node.
type committedLayoutPhys struct {
	scrollbar Size[float64]
	overflow  Rect[float64]
}

// committedAxisSpan computes a non-negative physical span from start to end in
// both the unclamped float64 domain and the saturated int32 domain.
func committedAxisSpan(start, end float64) (float64, int32) {
	phys := end - start
	if !(phys > 0) {
		phys = 0
	}
	return phys, max(subPhysicalCoord(roundPhysCoord(end, 1), roundPhysCoord(start, 1)), 0)
}

func commitPhysicalNode(u *nodeLayout64, frame *physicalFrame, border Rect[int32], rtl bool, scale64 float64, scale32 float32) (physNodeGeom, committedLayoutPhys) {
	geom := physNodeGeom{
		borderBox: clampPhysicalBox(PhysRect{
			X0: roundPhysCoord(frame.x.snapped[frameBorderStart], 1),
			Y0: roundPhysCoord(frame.y.snapped[frameBorderStart], 1),
			X1: roundPhysCoord(frame.x.snapped[frameBorderEnd], 1),
			Y1: roundPhysCoord(frame.y.snapped[frameBorderEnd], 1),
		}, rtl),
	}
	var sbWPhys, sbHPhys float64
	if rtl {
		sbWPhys, geom.scrollbar.Width = committedAxisSpan(frame.x.snapped[framePaddingStart], frame.x.snapped[frameScrollportStart])
	} else {
		sbWPhys, geom.scrollbar.Width = committedAxisSpan(frame.x.snapped[frameScrollportEnd], frame.x.snapped[framePaddingEnd])
	}
	sbHPhys, geom.scrollbar.Height = committedAxisSpan(frame.y.snapped[frameScrollportEnd], frame.y.snapped[framePaddingEnd])
	_, scrollport := physicalInnerBoxes(geom.borderBox, border, geom.scrollbar, rtl)
	scrollportW := physicalAxisSpan(scrollport.X0, scrollport.X1)
	scrollportH := physicalAxisSpan(scrollport.Y0, scrollport.Y1)
	ovX := commitAxisOverflow(&frame.x, scrollportW, u.scrollableOverflowRect.Left, u.scrollableOverflowRect.Right, rtl)
	ovY := commitAxisOverflow(&frame.y, scrollportH, u.scrollableOverflowRect.Top, u.scrollableOverflowRect.Bottom, false)
	geom.overflow = Rect[int32]{Left: ovX.qStart, Right: ovX.qContentEnd, Top: ovY.qStart, Bottom: ovY.qContentEnd}
	geom.scrollMax = Size[float32]{
		Width:  logicalPhysScalar(ovX.scrollMaxPhys, scale64, scale32),
		Height: logicalPhysScalar(ovY.scrollMaxPhys, scale64, scale32),
	}
	geom.content = clampPhysicalBox(PhysRect{
		X0: min(max(roundPhysCoord(frame.x.snapped[frameContentStart], 1), scrollport.X0), scrollport.X1),
		Y0: min(max(roundPhysCoord(frame.y.snapped[frameContentStart], 1), scrollport.Y0), scrollport.Y1),
		X1: min(max(roundPhysCoord(frame.x.snapped[frameContentEnd], 1), scrollport.X0), scrollport.X1),
		Y1: min(max(roundPhysCoord(frame.y.snapped[frameContentEnd], 1), scrollport.Y0), scrollport.Y1),
	}, rtl)
	layoutPhys := committedLayoutPhys{
		scrollbar: Size[float64]{Width: sbWPhys, Height: sbHPhys},
		overflow:  Rect[float64]{Left: ovX.startPhys, Right: ovX.contentEndPhys, Top: ovY.startPhys, Bottom: ovY.contentEndPhys},
	}
	return geom, layoutPhys
}

// logicalEdgeDiff projects a snapped physical integer span [startPhys, endPhys]
// into logical float32 pixels. Strictly below 2^23, ULP(|v|/s) < 1/s for all
// positive scales, so subtracting endpoint-divided float32 values keeps
// cumulative parent+delta boundaries consistent without collapsing 1-px edges
// or overflowing finite diffs at sub-1 scales; at >= 2^23 (or when endpoint
// subtraction collapses to 0 or overflows on finite diffs), subtracting first
// in float64 preserves the span.
func logicalEdgeDiff(startPhys, endPhys, scale float64, scale32 float32) float32 {
	if startPhys == endPhys {
		return 0
	}
	const f32HalfExactIntMax = 1 << 23
	if math.Abs(startPhys) < f32HalfExactIntMax && math.Abs(endPhys) < f32HalfExactIntMax {
		diff := float32(endPhys)/scale32 - float32(startPhys)/scale32
		if diff != 0 && isFinite(diff) {
			return diff
		}
	}
	return float32((endPhys - startPhys) / scale)
}

// logicalPhysScalar projects a committed physical scalar into logical float32
// pixels. Within the int32 range it divides in float32 to match PhysicalGeometry
// projections bit for bit; outside the int32 range it divides in float64 first
// to preserve values up to the float32 logical domain without intermediate
// overflow.
func logicalPhysScalar(v, scale float64, scale32 float32) float32 {
	if v == 0 {
		return 0
	}
	if v >= math.MinInt32 && v <= math.MaxInt32 {
		return float32(v) / scale32
	}
	return float32(v / scale)
}

// roundInto projects a physical-domain unrounded layout u into the logical
// float32 rounded layout l from its committed physical frame. Scrollbar and
// overflow values are projected from the unclamped float64 physical domain so
// Layout remains consistent across the full float32 range while matching
// PhysicalGeometry bit for bit within the int32 range.
func roundInto(l *nodeLayout, u *nodeLayout64, parent, self *physicalFrame, layoutPhys *committedLayoutPhys, scale float64) {
	scale32 := float32(scale)

	l.order = u.order
	l.location.X = logicalEdgeDiff(parent.x.snapped[frameBorderStart], self.x.snapped[frameBorderStart], scale, scale32)
	l.location.Y = logicalEdgeDiff(parent.y.snapped[frameBorderStart], self.y.snapped[frameBorderStart], scale, scale32)
	l.size.Width = logicalEdgeDiff(self.x.snapped[frameBorderStart], self.x.snapped[frameBorderEnd], scale, scale32)
	l.size.Height = logicalEdgeDiff(self.y.snapped[frameBorderStart], self.y.snapped[frameBorderEnd], scale, scale32)
	l.border.Left = logicalEdgeDiff(self.x.snapped[frameBorderStart], self.x.snapped[framePaddingStart], scale, scale32)
	l.border.Right = logicalEdgeDiff(self.x.snapped[framePaddingEnd], self.x.snapped[frameBorderEnd], scale, scale32)
	l.border.Top = logicalEdgeDiff(self.y.snapped[frameBorderStart], self.y.snapped[framePaddingStart], scale, scale32)
	l.border.Bottom = logicalEdgeDiff(self.y.snapped[framePaddingEnd], self.y.snapped[frameBorderEnd], scale, scale32)
	l.padding.Left = logicalEdgeDiff(self.x.snapped[frameScrollportStart], self.x.snapped[frameContentStart], scale, scale32)
	l.padding.Right = logicalEdgeDiff(self.x.snapped[frameContentEnd], self.x.snapped[frameScrollportEnd], scale, scale32)
	l.padding.Top = logicalEdgeDiff(self.y.snapped[frameScrollportStart], self.y.snapped[frameContentStart], scale, scale32)
	l.padding.Bottom = logicalEdgeDiff(self.y.snapped[frameContentEnd], self.y.snapped[frameScrollportEnd], scale, scale32)
	l.scrollbarSize.Width = logicalPhysScalar(layoutPhys.scrollbar.Width, scale, scale32)
	l.scrollbarSize.Height = logicalPhysScalar(layoutPhys.scrollbar.Height, scale, scale32)
	l.scrollableOverflowRect = Rect[float32]{
		Left:   logicalPhysScalar(layoutPhys.overflow.Left, scale, scale32),
		Right:  logicalPhysScalar(layoutPhys.overflow.Right, scale, scale32),
		Top:    logicalPhysScalar(layoutPhys.overflow.Top, scale, scale32),
		Bottom: logicalPhysScalar(layoutPhys.overflow.Bottom, scale, scale32),
	}
	// Margins are never rounded.
	l.margin = Rect[float32]{
		Left:   float32(u.margin.Left / scale),
		Right:  float32(u.margin.Right / scale),
		Top:    float32(u.margin.Top / scale),
		Bottom: float32(u.margin.Bottom / scale),
	}
}

// computeScrollableOverflowContribution returns the rectangle a node
// contributes to its parent's scrollable overflow rectangle.
//
// spanX and spanY are the node's canonical border-box spans in the parent's
// frame. They are converted to the parent's scroll origin (mirrored for RTL).
// size is the node's own border-box size: it can differ from the span by a few
// ULP, and the node's overflow rect is measured against it, not the span.
// scrollableOverflowRect is relative to the child's own padding-box start
// (childBorder.Left in LTR, childBorder.Right in RTL; childBorder.Top
// vertically), so propagating axes shift it into the child's border-box frame
// before mirroring when childDirection differs from direction.
// The node's own scrollable overflow propagates only where its overflow is
// visible; a scroll container contributes only its border box. Boxes wholly
// before the scroll origin add no forward extent to a scroll container.
// (Taffy also handles CSS containment, which is not supported here.)
func computeScrollableOverflowContribution(spanX, spanY line[float64], size Size[float64], childBorder, scrollableOverflowRect Rect[float64], overflow Point[Overflow], parentIsScrollContainer bool, direction, childDirection Direction, frame *boxFrame) Rect[float64] {
	originX := frame.x[framePaddingStart]
	locationX, endX := spanX.start-originX, spanX.end-originX
	if direction.isRTL() {
		originX = frame.x[framePaddingEnd]
		locationX, endX = originX-spanX.end, originX-spanX.start
	}
	location := Point[float64]{X: locationX, Y: spanY.start - frame.y[framePaddingStart]}
	canonicalEnd := Point[float64]{X: endX, Y: spanY.end - frame.y[framePaddingStart]}
	isScrollContainer := overflow.X.isScrollContainer() || overflow.Y.isScrollContainer()
	propagatesX := !isScrollContainer && overflow.X == OverflowVisible
	propagatesY := !isScrollContainer && overflow.Y == OverflowVisible
	endWidth, endHeight := size.Width, size.Height
	var startX, startY float64
	if propagatesX {
		childStartBorder := childBorder.Left
		if childDirection.isRTL() {
			childStartBorder = childBorder.Right
		}
		ovLeft := scrollableOverflowRect.Left + childStartBorder
		ovRight := scrollableOverflowRect.Right + childStartBorder
		if childDirection != direction {
			ovLeft, ovRight = size.Width-ovRight, size.Width-ovLeft
		}
		endWidth = f64Max(size.Width, ovRight)
		startX = f64Min(0, ovLeft)
	}
	if propagatesY {
		ovTop := scrollableOverflowRect.Top + childBorder.Top
		ovBottom := scrollableOverflowRect.Bottom + childBorder.Top
		endHeight = f64Max(size.Height, ovBottom)
		startY = f64Min(0, ovTop)
	}
	// Evaluate each axis independently so a zero forward extent on one axis
	// never discards negative overflow on the other axis.
	hasX := endWidth > 0 || startX < 0
	hasY := endHeight > 0 || startY < 0
	if !hasX && !hasY {
		return Rect[float64]{}
	}
	var contribution Rect[float64]
	if hasX {
		contribution.Left = location.X + startX
		contribution.Right = canonicalEnd.X
		if propagatesX && endWidth > size.Width {
			contribution.Right = location.X + endWidth
		}
	}
	if hasY {
		contribution.Top = location.Y + startY
		contribution.Bottom = canonicalEnd.Y
		if propagatesY && endHeight > size.Height {
			contribution.Bottom = location.Y + endHeight
		}
	}
	if parentIsScrollContainer {
		return Rect[float64]{
			Left:   f64Min(0, contribution.Left),
			Right:  f64Max(0, contribution.Right),
			Top:    f64Min(0, contribution.Top),
			Bottom: f64Max(0, contribution.Bottom),
		}
	}
	return contribution
}
