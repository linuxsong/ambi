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

	if style.Position == PositionAbsolute && icbSize.Width.isSome() && icbSize.Height.isSome() {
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
		area := oofPositioningArea{size: areaSize, end: Point[float64]{X: areaSize.Width, Y: areaSize.Height}}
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
	t.setUnroundedLayout(root, &rootLayout, Point[float64]{X: location.X + output.size.Width, Y: location.Y + output.size.Height})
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
	t.physRects = ensureSliceLen(t.physRects, len(t.nodes))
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
// integer physical border-box edges into t.physRects. forcePhys is set below a
// changed ancestor: its frame may have moved even if id's origin did not.
func (t *Tree) roundLayoutInner(id NodeID, parent *physicalFrame, scale float32, scale64 float64, all, forcePhys bool) bool {
	n := &t.nodes[id]
	origin := Point[float64]{X: parent.x.origin, Y: parent.y.origin}
	self := all || n.layoutChanged || !f32BitEq(n.roundScale, scale) || !point64BitEq(n.roundOrigin, origin)
	if !self && !forcePhys && !n.subtreeChanged {
		return false
	}
	unroundedChanged := n.layoutChanged
	n.layoutChanged, n.subtreeChanged = false, false
	changed := false
	childForcePhys := forcePhys
	u := &n.unrounded
	end := t.physEnd(id)
	snapped := Rect[float64]{
		Left:   parent.x.snap(u.location.X),
		Right:  parent.x.snap(end.X),
		Top:    parent.y.snap(u.location.Y),
		Bottom: parent.y.snap(end.Y),
	}
	if self || forcePhys {
		oldScale := n.roundScale
		oldOrigin := n.roundOrigin
		oldPhys := t.physRects[id]
		newPhys := PhysRect{
			X0: roundPhysCoord(snapped.Left, 1),
			Y0: roundPhysCoord(snapped.Top, 1),
			X1: roundPhysCoord(snapped.Right, 1),
			Y1: roundPhysCoord(snapped.Bottom, 1),
		}
		t.physRects[id] = newPhys
		n.roundOrigin = origin
		n.roundScale = scale
		old := n.final
		oldCollapsed := n.collapsed
		roundInto(&n.final, u, parent, &snapped, scale64)
		n.collapsed = n.unroundedCollapsed
		changed = oldScale <= 0 || !nodeLayoutBitEq(&n.final, &old) || newPhys != oldPhys || n.collapsed != oldCollapsed || (unroundedChanged && n.leaf != nil)
		if unroundedChanged || !point64BitEq(oldOrigin, origin) || !f32BitEq(oldScale, scale) {
			childForcePhys = true
		}
	}

	// Taffy visits in-flow children here and out-of-flow boxes through their
	// containing block's hoisted child list. Every absolute box's
	// containing block is its parent in this port, so visiting all children
	// is equivalent.
	if children := t.childIDs(id); len(children) > 0 {
		gutter := scrollbarInset(Point[float64]{X: u.scrollbarSize.Width, Y: u.scrollbarSize.Height}, n.style.Direction)
		frame := physicalFrame{
			x: parent.x.childFrame(line[float64]{start: u.location.X, end: end.X}, horizontalEdges(snapped), u.size.Width,
				horizontalEdges(u.border), horizontalEdges(gutter), horizontalEdges(u.padding)),
			y: parent.y.childFrame(line[float64]{start: u.location.Y, end: end.Y}, verticalEdges(snapped), u.size.Height,
				verticalEdges(u.border), verticalEdges(gutter), verticalEdges(u.padding)),
		}
		for _, child := range children {
			if t.roundLayoutInner(child, &frame, scale, scale64, all, childForcePhys) {
				changed = true
			}
		}
	}
	if changed {
		n.changed = t.generation + 1
	}
	return changed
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

// roundInto projects a physical-domain unrounded layout u into the logical
// float32 rounded layout l, given the parent's frame and u's snapped
// border-box edges. Padding, scrollbars and overflow are still snapped from
// u's own cumulative position, independently of the shared edges.
func roundInto(l *nodeLayout, u *nodeLayout64, parent *physicalFrame, snapped *Rect[float64], scale float64) {
	scale32 := float32(scale)
	r := snapPhys

	cumX := parent.x.origin + u.location.X
	cumY := parent.y.origin + u.location.Y
	rCumX, rCumY := r(cumX), r(cumY)
	rRight, rBottom := r(cumX+u.size.Width), r(cumY+u.size.Height)

	l.order = u.order
	l.location.X = logicalEdgeDiff(parent.x.snapped[frameBorderStart], snapped.Left, scale, scale32)
	l.location.Y = logicalEdgeDiff(parent.y.snapped[frameBorderStart], snapped.Top, scale, scale32)
	l.size.Width = logicalEdgeDiff(snapped.Left, snapped.Right, scale, scale32)
	l.size.Height = logicalEdgeDiff(snapped.Top, snapped.Bottom, scale, scale32)
	l.scrollbarSize.Width = logicalEdgeDiff(0, r(u.scrollbarSize.Width), scale, scale32)
	l.scrollbarSize.Height = logicalEdgeDiff(0, r(u.scrollbarSize.Height), scale, scale32)
	l.border.Left = logicalEdgeDiff(snapped.Left, snapped.Left+u.border.Left, scale, scale32)
	l.border.Right = logicalEdgeDiff(snapped.Right-u.border.Right, snapped.Right, scale, scale32)
	l.border.Top = logicalEdgeDiff(snapped.Top, snapped.Top+u.border.Top, scale, scale32)
	l.border.Bottom = logicalEdgeDiff(snapped.Bottom-u.border.Bottom, snapped.Bottom, scale, scale32)
	l.padding.Left = logicalEdgeDiff(rCumX, r(cumX+u.padding.Left), scale, scale32)
	l.padding.Right = logicalEdgeDiff(r(cumX+u.size.Width-u.padding.Right), rRight, scale, scale32)
	l.padding.Top = logicalEdgeDiff(rCumY, r(cumY+u.padding.Top), scale, scale32)
	l.padding.Bottom = logicalEdgeDiff(r(cumY+u.size.Height-u.padding.Bottom), rBottom, scale, scale32)
	l.scrollableOverflowRect.Left = logicalEdgeDiff(rCumX, r(cumX+u.scrollableOverflowRect.Left), scale, scale32)
	l.scrollableOverflowRect.Right = logicalEdgeDiff(rCumX, r(cumX+u.scrollableOverflowRect.Right), scale, scale32)
	l.scrollableOverflowRect.Top = logicalEdgeDiff(rCumY, r(cumY+u.scrollableOverflowRect.Top), scale, scale32)
	l.scrollableOverflowRect.Bottom = logicalEdgeDiff(rCumY, r(cumY+u.scrollableOverflowRect.Bottom), scale, scale32)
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
// location is the node's border-box position measured from the parent's
// scroll origin (mirrored for RTL). The node's own scrollable overflow
// propagates only where its overflow is visible; a scroll container
// contributes only its border box. Boxes wholly before the scroll origin add
// no forward extent to a scroll container. (Taffy also
// handles CSS containment, which is not supported here.)
func computeScrollableOverflowContribution(location Point[float64], size Size[float64], scrollableOverflowRect Rect[float64], overflow Point[Overflow], parentIsScrollContainer, reverseInline bool) Rect[float64] {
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
		endWidth = f64Max(size.Width, scrollableOverflowRect.Right)
	}
	if propagatesY {
		endHeight = f64Max(size.Height, scrollableOverflowRect.Bottom)
	}
	var startX, startY float64
	if propagatesX {
		startX = f64Min(0, scrollableOverflowRect.Left)
	}
	if propagatesY {
		startY = f64Min(0, scrollableOverflowRect.Top)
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
		contribution.Right = location.X + endWidth
	}
	if hasY {
		contribution.Top = location.Y + startY
		contribution.Bottom = location.Y + endHeight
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
