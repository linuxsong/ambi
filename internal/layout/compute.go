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
	}
	prevFF := t.curFeedForward
	t.curFeedForward = newFeedForwardCtx(
		rootAxisFeedForward(rootAvailable.Width),
		rootAxisFeedForward(rootAvailable.Height),
	)
	output := t.computeChildLayout(root, inputs)
	t.curFeedForward = prevFF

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
		delete(t.observedFeedForward, id)
		if obs, ok := t.observedConstraints[id]; ok {
			obs.Active = false
			t.observedConstraints[id] = obs
		}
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
// The node's own scrollable overflow
// propagates only where its overflow is visible; a scroll container
// contributes only its border box. Boxes wholly before the scroll origin add
// no forward extent to a scroll container. (Taffy also
// handles CSS containment, which is not supported here.)
func computeScrollableOverflowContribution(spanX, spanY line[float64], size Size[float64], scrollableOverflowRect Rect[float64], overflow Point[Overflow], parentIsScrollContainer bool, direction Direction, reverseInline bool, frame *boxFrame) Rect[float64] {
	originX := frame.x[framePaddingStart]
	locationX, endX := spanX.start-originX, spanX.end-originX
	if direction.isRTL() {
		originX = frame.x[framePaddingEnd]
		locationX, endX = originX-spanX.end, originX-spanX.start
	}
	location := Point[float64]{X: locationX, Y: spanY.start - frame.y[framePaddingStart]}
	canonicalEnd := Point[float64]{X: endX, Y: spanY.end - frame.y[framePaddingStart]}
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

// feedForwardAxis describes the feed-forward constraint on one axis of a node's
// outer border box (or inner content box after toInnerFeedForward).
type feedForwardAxis struct {
	min             float64
	max             float64
	tight           bool
	basisKnown      bool
	unboundedScroll bool
	fills           bool
}

func (a feedForwardAxis) withFills(fills bool) feedForwardAxis {
	a.fills = fills && !a.tight && isFinite64(a.max)
	return a
}

// feedForwardCtx carries the two-axis feed-forward provenance for the node
// currently being laid out. valid is always true when constructed by
// newFeedForwardCtx. gridItem reports that the parent clamps the final size of
// the node with minimums that were not transferred through its aspect ratio.
type feedForwardCtx struct {
	x, y            feedForwardAxis
	valid, gridItem bool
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

func sanitizeFFNonNeg(v float64) float64 {
	if v != v || v <= 0 || math.IsInf(v, 1) {
		return 0
	}
	return v
}

func tightFFAxis(v float64, basisKnown bool) feedForwardAxis {
	v = sanitizeFFNonNeg(v)
	return feedForwardAxis{min: v, max: v, tight: true, basisKnown: basisKnown}
}

func looseFFAxis(lo, hi float64, basisKnown, unboundedScroll bool) feedForwardAxis {
	lo = sanitizeFFNonNeg(lo)
	if hi != hi || hi <= 0 {
		hi = 0
	}
	if hi <= lo {
		hi = posInf64
	}
	return feedForwardAxis{
		min:             lo,
		max:             hi,
		tight:           false,
		basisKnown:      basisKnown,
		unboundedScroll: unboundedScroll,
	}
}

func rootAxisFeedForward(av availableSpace64) feedForwardAxis {
	basisKnown := av.isDefinite()
	if basisKnown {
		hi := sanitizeFFNonNeg(av.Value)
		if hi <= 0 {
			return feedForwardAxis{min: 0, max: posInf64, tight: false, basisKnown: basisKnown}
		}
		return feedForwardAxis{min: 0, max: hi, tight: false, basisKnown: basisKnown}
	}
	return feedForwardAxis{min: 0, max: posInf64, tight: false, basisKnown: basisKnown}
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

func resolveKnownSizePair(s Size[Dimension], parentSize Size[optF64], unknownX, unknownY bool, aspectRatio optF64, boxSizing BoxSizing, pb Size[float64], unknownPBX, unknownPBY bool, effScale float64) Size[optF64] {
	var raw Size[optF64]
	if !unknownX {
		raw.Width = s.Width.maybeResolve(parentSize.Width, effScale)
	}
	if !unknownY {
		raw.Height = s.Height.maybeResolve(parentSize.Height, effScale)
	}
	if aspectRatio.isSome() {
		// Only transfer across axes when the source axis is known (not an unknown percentage).
		if raw.Width.isSome() && s.Height.IsAuto() && !unknownX {
			raw = maybeApplyAspectRatio(raw, aspectRatio, effScale)
		} else if raw.Height.isSome() && s.Width.IsAuto() && !unknownY {
			raw = maybeApplyAspectRatio(raw, aspectRatio, effScale)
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
	definitePB           float64
	safePreferred        optF64
	safeMin              optF64
	safeMax              optF64
	leafMin              optF64
	leafMax              optF64
	unknownPB            bool
	unknownPref          bool
	unknownMin           bool
	unknownMax           bool
	aspectPolluted       bool
	inherentMode         bool
	containerClampsKnown bool
	minNotEnforced       bool
	ratioHeightCap       optF64
}

func refineSingleSelfAxis(in selfAxisFFInput) feedForwardAxis {
	polluted := func(cand float64) bool {
		if in.aspectPolluted {
			return true
		}
		return in.ratioHeightCap.isSome() && float64(in.ratioHeightCap) > cand
	}

	// Branch 1: inherit parent Tight.
	if in.parent.tight {
		if !in.unknownPB && !in.unknownMin && !in.unknownMax {
			base := f64Max(in.parent.min, in.definitePB)
			leafVal := f64Max(maybeClampF(in.parent.min, in.leafMin, in.leafMax), in.definitePB)
			containerVal := base
			if in.containerClampsKnown {
				containerVal = f64Max(maybeClampF(in.parent.min, in.safeMin, in.safeMax), in.definitePB)
			}
			if leafVal == base && containerVal == base && !polluted(base) {
				return tightFFAxis(base, in.parent.basisKnown)
			}
		}
		var lo float64
		if !in.unknownPB {
			lo = in.definitePB
		}
		return looseFFAxis(lo, posInf64, in.parent.basisKnown, in.parent.unboundedScroll)
	}

	// minMaxLocked: max <= max(safeMin, definitePB) forces Tight even when preferred is unknown.
	if in.inherentMode && !in.minNotEnforced && !in.unknownPB && !in.unknownMin && !in.unknownMax && in.safeMax.isSome() && in.leafMax.isSome() {
		locked := f64Max(in.safeMin.unwrapOr(0), in.definitePB)
		if float64(in.safeMax) <= locked && float64(in.leafMax) <= locked && !polluted(locked) {
			return tightFFAxis(locked, in.parent.basisKnown)
		}
	}

	// Branch 2: self Tight from own definite preferred size.
	if in.inherentMode && !in.unknownPB && !in.unknownPref && !in.unknownMin && !in.unknownMax && in.safePreferred.isSome() {
		containerVal := f64Max(maybeClampF(float64(in.safePreferred), in.safeMin, in.safeMax), in.definitePB)
		leafVal := f64Max(maybeClampF(float64(in.safePreferred), in.leafMin, in.leafMax), in.definitePB)
		if leafVal == containerVal && !polluted(containerVal) {
			return tightFFAxis(containerVal, in.parent.basisKnown)
		}
	}

	// Branch 3: Loose / Unbounded preserving independent resolvable absolute Min / Max.
	lo := in.parent.min
	if !in.unknownPB {
		lo = f64Max(lo, in.definitePB)
	}
	if !in.unknownMin && !in.minNotEnforced && in.leafMin.isSome() {
		lo = f64Max(lo, float64(in.leafMin))
	}
	hi := in.parent.max
	if in.unknownPB || in.unknownMin || in.aspectPolluted {
		hi = posInf64
	} else if !in.unknownMax && in.leafMax.isSome() {
		hi = f64Min(hi, float64(in.leafMax))
	}
	if isFinite64(hi) && (polluted(hi) || (!in.unknownMin && in.safeMin.isSome() && float64(in.safeMin) > hi)) {
		hi = posInf64
	}
	return looseFFAxis(lo, hi, in.parent.basisKnown, in.parent.unboundedScroll)
}

func refineSelfFeedForward(style *Style, inputs layoutInput, incoming feedForwardCtx, pbSum Size[float64], effScale float64) feedForwardCtx {
	if !incoming.valid {
		return feedForwardCtx{}
	}
	inherent := inputs.sizingMode == sizingModeInherentSize
	aspectRatio := style.aspectRatioOpt()

	unknownPBX := hasPercentEdgesX(style) && !incoming.x.basisKnown
	unknownPBY := hasPercentEdgesY(style) && !incoming.x.basisKnown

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

	safeMin := resolveKnownSizePair(style.MinSize, inputs.parentSize, rawUnkMinX, rawUnkMinY, aspectRatio, style.BoxSizing, pbSum, unknownPBX, unknownPBY, effScale)
	safeMax := resolveKnownSizePair(style.MaxSize, inputs.parentSize, rawUnkMaxX, rawUnkMaxY, aspectRatio, style.BoxSizing, pbSum, unknownPBX, unknownPBY, effScale)
	safePref := sizeNone
	if inherent {
		safePref = resolveKnownSizePair(style.Size, inputs.parentSize, rawUnkPrefX, rawUnkPrefY, aspectRatio, style.BoxSizing, pbSum, unknownPBX, unknownPBY, effScale)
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
		minNotEnforced:       incoming.gridItem && style.MinSize.Width.IsAuto() && safeMin.Width.isSome(),
		ratioHeightCap:       none,
	}).withFills(incoming.x.fills)

	ratioHeightCap := none
	if inherent && aspectRatio.isSome() {
		if !outX.tight {
			aspectPollutedY = true
		} else {
			ratioHeightCap = some(outX.min / float64(aspectRatio))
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
		minNotEnforced:       incoming.gridItem && style.MinSize.Height.IsAuto() && safeMin.Height.isSome(),
		ratioHeightCap:       ratioHeightCap,
	}).withFills(incoming.y.fills)

	return newFeedForwardCtx(outX, outY)
}

func toInnerSingleAxis(self feedForwardAxis, overflow Overflow, inset float64, unknownPB bool) feedForwardAxis {
	if overflow == OverflowScroll {
		return feedForwardAxis{
			min:             0,
			max:             posInf64,
			tight:           false,
			basisKnown:      self.tight && !unknownPB,
			unboundedScroll: true,
		}
	}
	if unknownPB {
		return looseFFAxis(0, self.max, false, self.unboundedScroll)
	}
	if self.tight {
		return tightFFAxis(f64Max(self.min-inset, 0), true)
	}
	lo := f64Max(self.min-inset, 0)
	hi := posInf64
	if !math.IsInf(self.max, 1) {
		hi = f64Max(self.max-inset, 0)
	}
	return looseFFAxis(lo, hi, false, self.unboundedScroll).withFills(self.fills)
}

func toInnerFeedForward(style *Style, selfFF feedForwardCtx, inset Size[float64], effScale float64) feedForwardCtx {
	if !selfFF.valid {
		return feedForwardCtx{}
	}
	unknownPBX := hasPercentEdgesX(style) && !selfFF.x.basisKnown
	unknownPBY := hasPercentEdgesY(style) && !selfFF.x.basisKnown

	if style.Overflow.Y == OverflowScroll {
		inset.Width += float64(style.ScrollbarWidth) * effScale
	}
	if style.Overflow.X == OverflowScroll {
		inset.Height += float64(style.ScrollbarWidth) * effScale
	}
	return newFeedForwardCtx(
		toInnerSingleAxis(selfFF.x, style.Overflow.X, inset.Width, unknownPBX),
		toInnerSingleAxis(selfFF.y, style.Overflow.Y, inset.Height, unknownPBY),
	)
}

func axisToObservedBounds(a feedForwardAxis) (minV, maxV float64) {
	if a.tight {
		v := sanitizeFFNonNeg(a.min)
		return v, v
	}
	lo := sanitizeFFNonNeg(a.min)
	hi := a.max
	if hi != hi || hi <= lo {
		hi = posInf64
	}
	return lo, hi
}

func (t *Tree) recordObservedConstraints(id NodeID, n *node, inputs layoutInput) {
	effScale := t.effScale()
	padding := resolveRectOrZero(n.style.Padding, inputs.parentSize.Width, effScale)
	border, _ := resolveBorder(n.style.Border, inputs.parentSize.Width, t.activeRoundingScale)
	pbSum := sumAxes(rectAdd(padding, border))
	selfFF := refineSelfFeedForward(&n.style, inputs, t.curFeedForward, pbSum, effScale)
	innerFF := toInnerFeedForward(&n.style, selfFF, pbSum, effScale)
	minW, maxW := axisToObservedBounds(innerFF.x)
	minH, maxH := axisToObservedBounds(innerFF.y)
	t.observedConstraints[id] = ObservedConstraints{
		MinWidth:  minW / effScale,
		MaxWidth:  maxW / effScale,
		MinHeight: minH / effScale,
		MaxHeight: maxH / effScale,
		Active:    true,
	}
}
