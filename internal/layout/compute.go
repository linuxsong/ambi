// Ported from Taffy (MIT), commit 0064bd5, src/compute/mod.rs and
// src/compute/common/scrollable_overflow.rs.

package layout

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
		t.layoutOOFBox(candidate, areaSize, Point[float32]{}, direction, Point[Overflow]{}, nil, nil)
		if t.shouldRecordPhysPlan() {
			oofPlan := t.lastRootOOF
			t.physRoot = physRootSpec{
				root:    root,
				isOOF:   true,
				icbSize: areaSize,
				oof:     oofPlan,
			}
		}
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
	output := t.computeChildLayout(root, inputs)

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
	var relInset Point[float32]
	if style.Position == PositionRelative {
		icbSize := availSizeIntoOptions(available)
		left := style.Inset.Left.maybeResolve(icbSize.Width)
		right := style.Inset.Right.maybeResolve(icbSize.Width)
		top := style.Inset.Top.maybeResolve(icbSize.Height)
		bottom := style.Inset.Bottom.maybeResolve(icbSize.Height)
		if isRTL {
			relInset.X = (-right).or(left).unwrapOr(0)
		} else {
			relInset.X = left.or(-right).unwrapOr(0)
		}
		relInset.Y = top.or(-bottom).unwrapOr(0)
		location.X += relInset.X
		location.Y += relInset.Y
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
	if t.shouldRecordPhysPlan() {
		icbSize := availSizeIntoOptions(available)
		var pbFloorW, pbFloorH bool
		if int(root) < len(t.physPlans) && t.physPlans[root].valid {
			pbFloorW = t.physPlans[root].pbFloorW
			pbFloorH = t.physPlans[root].pbFloorH
		}
		hasAR := style.aspectRatioOpt().isSome()
		wHasClamp := style.MinSize.Width.Kind != DimAuto || style.MaxSize.Width.Kind != DimAuto || hasAR
		hHasClamp := style.MinSize.Height.Kind != DimAuto || style.MaxSize.Height.Kind != DimAuto || hasAR
		wMod := wHasClamp || !rootSizeMatchesStyle(style.Size.Width, style.BoxSizing, output.size.Width, horizontalAxisSum(padding)+horizontalAxisSum(border), icbSize.Width)
		hMod := hHasClamp || !rootSizeMatchesStyle(style.Size.Height, style.BoxSizing, output.size.Height, verticalAxisSum(padding)+verticalAxisSum(border), icbSize.Height)
		t.physRoot = physRootSpec{
			root:        root,
			location:    location,
			width:       makePhysSizeDecision(style.Size.Width, style.BoxSizing, output.size.Width, horizontalAxisSum(padding), icbSize.Width, pbFloorW, wMod),
			height:      makePhysSizeDecision(style.Size.Height, style.BoxSizing, output.size.Height, verticalAxisSum(padding), icbSize.Height, pbFloorH, hMod),
			padding:     padding,
			physBorder:  physBorder,
			isRTL:       isRTL,
			availWidth:  icbSize.Width,
			hasAvailW:   icbSize.Width.isSome(),
			availHeight: icbSize.Height,
			hasAvailH:   icbSize.Height.isSome(),
			relInsetX:   relInset.X,
		}
	}
}

func rootSizeMatchesStyle(dim Dimension, boxSizing BoxSizing, actual, pbSum float32, ctx optF32) bool {
	res := dim.maybeResolve(ctx)
	if res.isNone() {
		return false
	}
	want := float32(res)
	if boxSizing == ContentBox {
		want += pbSum
	}
	return f32BitEq(actual, want)
}

// computeHiddenLayout gives a node and its descendants a zero layout while
// dropping any cached final layout and retaining valid size measurements.
func (t *Tree) computeHiddenLayout(id NodeID) layoutOutput {
	if n := &t.nodes[id]; n.cache.dropFinalLayout() {
		t.invalidatePhysAnswer(id)
		if n.hasParent {
			n.evictedGen = t.nodes[n.parent].cacheGen
		}
	}
	t.setUnroundedLayout(id, layoutWithOrder(0))
	t.setPhysBorder(id, Rect[int32]{})
	t.stageHiddenPhysPlan(id)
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
