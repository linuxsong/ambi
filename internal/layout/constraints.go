package layout

// Constraint observation.
//
// An axis of a node is external when the node's size in it does not depend on
// what the observed nodes of its subtree contain. Every question that sizes an
// external axis counts those nodes as empty boxes, so an observed node with an
// external axis can be told its final content size before it has any content.
// Other axes are sized by content as usual and only get an upper bound.
//
// Content can still reach an external axis through the other one (a taller
// node may move a sibling that shares its line). The caller has to lay out
// again to settle that.

// layoutCtx tells a node which of its axes are external. It is part of the
// cache key, and zero for every node without observed nodes in its subtree.
type layoutCtx uint8

const (
	ctxExternalX layoutCtx = 1 << iota
	ctxExternalY
	// ctxEmpty marks a question about an external axis: observed nodes count
	// as empty boxes. It is passed down unchanged and excludes the other bits.
	ctxEmpty
)

// observedFlags is the per-node state of constraint observation.
type observedFlags uint8

const (
	nodeObserved observedFlags = 1 << iota
	// nodeHasObserved: the node or one of its descendants is observed.
	nodeHasObserved
	// nodeExternalX and nodeExternalY are the axes of the latest final layout.
	nodeExternalX
	nodeExternalY
	// nodeLaidOut: the latest layout gave the node a box.
	nodeLaidOut
)

func externalBit(axis absoluteAxis) layoutCtx {
	if axis == absoluteAxisHorizontal {
		return ctxExternalX
	}
	return ctxExternalY
}

// isLeaf reports whether n is laid out as a leaf. An observed node is a
// container even while it is empty, so that its first child does not move it.
func (n *node) isLeaf() bool {
	return len(n.children) == 0 && (n.leaf != nil || n.observed&nodeObserved == 0)
}

func externalAxes(x, y bool) layoutCtx {
	var ctx layoutCtx
	if x {
		ctx |= ctxExternalX
	}
	if y {
		ctx |= ctxExternalY
	}
	return ctx
}

// givesExternal reports whether a container with this context bounds its
// children by an external size. Content may extend a scrolled axis freely.
func (ctx layoutCtx) givesExternal(style *Style, axis absoluteAxis) bool {
	return ctx&externalBit(axis) != 0 && style.Overflow.getAbs(axis) != OverflowScroll
}

// resolveCtx normalizes the context of a question to n before it is used as a
// cache key, and records the one of a final layout. A baseline question keeps
// its axes: it has to see the same content as the final layout.
func (n *node) resolveCtx(in *layoutInput) {
	if n.observed&nodeHasObserved == 0 {
		in.ctx = 0
		return
	}
	if in.ctx&ctxEmpty != 0 ||
		in.runMode == runModeComputeSize && in.axis != requestedAxisBoth && in.ctx&externalBit(absoluteAxis(in.axis)) != 0 {
		in.ctx = ctxEmpty
	}
	if in.runMode != runModePerformLayout {
		return
	}
	n.observed = n.observed&(nodeObserved|nodeHasObserved) | nodeLaidOut
	if in.ctx&ctxExternalX != 0 {
		n.observed |= nodeExternalX
	}
	if in.ctx&ctxExternalY != 0 {
		n.observed |= nodeExternalY
	}
}

// hasFixedSize reports whether the preferred size is a length that no open
// limit can change.
func (s *Style) hasFixedSize(axis absoluteAxis, containing layoutCtx) bool {
	return s.Size.getAbs(axis).Kind == DimLength && !s.hasOpenLimit(axis, containing)
}

// hasOpenLimit reports whether a percentage limit refers to an axis of the
// containing block that is not external, so that content may change it.
func (s *Style) hasOpenLimit(axis absoluteAxis, containing layoutCtx) bool {
	return s.hasPercentLimit(axis) && containing&externalBit(axis) == 0
}

func (s *Style) hasPercentLimit(axis absoluteAxis) bool {
	return s.MinSize.getAbs(axis).Kind == DimPercent || s.MaxSize.getAbs(axis).Kind == DimPercent
}

func (s *Style) hasPercentPadding(axis absoluteAxis) bool {
	start, end := s.Padding.Left, s.Padding.Right
	if axis == absoluteAxisVertical {
		start, end = s.Padding.Top, s.Padding.Bottom
	}
	return start.Kind == DimPercent || end.Kind == DimPercent
}

func rootCtx(style *Style, available Size[availableSpace64]) layoutCtx {
	external := func(axis absoluteAxis) bool {
		size := style.Size.getAbs(axis)
		return size.Kind == DimLength || !size.IsAuto() && available.getAbs(axis).isDefinite()
	}
	x, y := external(absoluteAxisHorizontal), external(absoluteAxisVertical)
	if style.aspectRatioOpt().isSome() {
		x, y = x || y && style.Size.Width.IsAuto(), y || x && style.Size.Height.IsAuto()
	}
	return externalAxes(x, y)
}

// flexItemCtx returns the context of an item. basisIsResolved reports whether
// its flex base size comes from its style, and crossIsDefinite whether its
// cross size can be transferred through an aspect ratio.
func flexItemCtx(it *flexItem, style *Style, c *algoConstants, basisIsResolved, crossIsDefinite bool) layoutCtx {
	if c.ctx&ctxEmpty != 0 {
		return ctxEmpty
	}
	dir := c.dir
	mainAxis, crossAxis := dir.mainAxis(), dir.crossAxis()
	hasRatio := it.aspectRatio.isSome()
	if hasRatio && (style.hasOpenLimit(mainAxis, c.ctx) || style.hasOpenLimit(crossAxis, c.ctx)) {
		return 0
	}
	givesMain := c.ctx.givesExternal(c.style, mainAxis) && !c.toolbarOverflow
	givesCross := c.ctx.givesExternal(c.style, crossAxis) && !c.isWrap

	cross := style.hasFixedSize(crossAxis, c.ctx) || givesCross && (it.isStretched(dir) || it.size.cross(dir).isSome())
	if hasRatio && style.Size.getAbs(crossAxis).IsAuto() {
		// Only a main size from the style is transferred to the cross axis. A
		// stretched item still has it as its share of the line.
		cross = givesCross && it.isStretched(dir) ||
			it.size.cross(dir).isSome() && (style.hasFixedSize(mainAxis, c.ctx) || givesMain)
	}

	basis := style.FlexBasis
	if basis.IsAuto() {
		basis = style.Size.getAbs(mainAxis)
	}
	basisIsFixed := basis.Kind == DimLength && !style.hasOpenLimit(mainAxis, c.ctx)
	if hasRatio && basis.IsAuto() {
		basisIsFixed = cross && (it.size.main(dir).isSome() || crossIsDefinite)
		basisIsResolved = basisIsFixed
	}
	main := it.flexGrow == 0 && basisIsFixed ||
		givesMain && (basisIsResolved || !hasRatio && !c.isWrap && it.flexGrow > 0)
	if dir.isRow() {
		return externalAxes(main, cross)
	}
	return externalAxes(cross, main)
}

func gridItemCtx(it *gridItem, style, container *Style, c *gridContainerConstants, ctx layoutCtx, columns, rows []gridTrack) layoutCtx {
	if ctx&ctxEmpty != 0 {
		return ctxEmpty
	}
	stretches := func(self AlignItems, autoMargin bool) bool {
		k := self.keyword()
		return !autoMargin && (k == AlignItemsNormal || k == AlignItemsStretch)
	}
	stretchX := stretches(it.justifySelf, it.margin.Left.IsAuto() || it.margin.Right.IsAuto())
	stretchY := stretches(it.alignSelf, it.hasAutoBlockMargin())
	area := externalAxes(
		hasExternalArea(columns, it.columnIndexes, c.justifyContent, ctx.givesExternal(container, absoluteAxisHorizontal)),
		hasExternalArea(rows, it.rowIndexes, c.alignContent, ctx.givesExternal(container, absoluteAxisVertical)))
	external := func(axis absoluteAxis, stretch bool) bool {
		return style.hasFixedSize(axis, area) || (stretch || !style.Size.getAbs(axis).IsAuto()) && area&externalBit(axis) != 0
	}
	x, y := external(absoluteAxisHorizontal, stretchX), external(absoluteAxisVertical, stretchY)
	if it.aspectRatio.isSome() {
		autoX, autoY := style.Size.Width.IsAuto(), style.Size.Height.IsAuto()
		switch {
		case style.hasOpenLimit(absoluteAxisHorizontal, area) || style.hasOpenLimit(absoluteAxisVertical, area):
			return 0
		case !autoX && !autoY:
		case autoX && (!autoY || !stretchX && stretchY && it.alignSelf.keyword() == AlignItemsStretch):
			x = y
		case !autoX || stretchX:
			y = x
		default:
			return 0
		}
	}
	return externalAxes(x, y)
}

// hasExternalArea reports whether the size of a grid area is fixed by its
// tracks, or by the container's external size.
func hasExternalArea(tracks []gridTrack, span line[uint16], align AlignContent, containerIsExternal bool) bool {
	lo, hi := int(span.start)+1, int(span.end)
	if !containerIsExternal && hi-lo > 1 && isDistributedTrackAlignment(align) {
		return false
	}
	for i := lo; i < hi; i++ {
		minFn, maxFn := tracks[i].minTrackSizingFunction, tracks[i].maxTrackSizingFunction
		switch {
		case minFn.Kind == MinTrackLength && maxFn.Kind == MaxTrackLength:
		case !containerIsExternal:
			return false
		case minFn.isLengthOrPercent() && maxFn.isLengthOrPercent(), maxFn.isFr():
		case maxFn.isAuto() && align.keyword() == AlignContentStretch && takesFreeSpace(tracks, i):
		default:
			return false
		}
	}
	return true
}

// takesFreeSpace reports whether the auto track i is the only one that grows
// into the container's free space.
func takesFreeSpace(tracks []gridTrack, i int) bool {
	for j := range tracks {
		if fn := tracks[j].maxTrackSizingFunction; j != i && (fn.isAuto() || fn.isFr()) {
			return false
		}
	}
	return true
}

// gridSpace is what the tracks of one axis leave to a grid item whatever the
// item contains: the size of its area, if that is known, and the least size of
// the tracks and gaps outside the area.
type gridSpace struct {
	area    optF64
	outside float64
}

// recordGridSpace stores the space of an item in the final layout of a grid
// with this context and content box.
func (t *Tree) recordGridSpace(it *gridItem, container *Style, c *gridContainerConstants, ctx layoutCtx, columns, rows []gridTrack, area Rect[float64], content Size[float64]) {
	effScale := t.effScale()
	spaceIn := func(axis absoluteAxis, tracks []gridTrack, span line[uint16], align AlignContent, size float64) gridSpace {
		basis := none
		if ctx&externalBit(axis) != 0 {
			basis = some(content.getAbs(axis))
		}
		known, outside := hasExternalArea(tracks, span, align, ctx.givesExternal(container, axis)), 0.0
		for i := range tracks {
			minFn, maxFn := tracks[i].minTrackSizingFunction, tracks[i].maxTrackSizingFunction
			if i > int(span.start) && i < int(span.end) {
				known = known && minFn.isLengthOrPercent() && !maxFn.isIntrinsic()
			} else {
				outside += minFn.definiteValue(basis, effScale).unwrapOr(0)
			}
		}
		if !known {
			return gridSpace{area: none, outside: outside}
		}
		return gridSpace{area: some(size), outside: outside}
	}
	t.setGridSpace(it.node, Size[gridSpace]{
		Width:  spaceIn(absoluteAxisHorizontal, columns, it.columnIndexes, c.justifyContent, area.Right-area.Left),
		Height: spaceIn(absoluteAxisVertical, rows, it.rowIndexes, c.alignContent, area.Bottom-area.Top),
	})
}

func (t *Tree) setGridSpace(id NodeID, space Size[gridSpace]) {
	if t.gridSpaces == nil {
		t.gridSpaces = make(map[NodeID]Size[gridSpace])
	}
	t.gridSpaces[id] = space
}

// updateObservedConstraints derives the constraints of the observed nodes
// under root from the final layout that was just computed.
func (t *Tree) updateObservedConstraints(root NodeID, available Size[availableSpace64]) {
	scale := t.effScale()
	for id, obs := range t.observedConstraints {
		if !t.isInSubtree(id, root) {
			continue
		}
		obs.Active = t.nodes[id].observed&nodeLaidOut != 0
		if obs.Active {
			minW, maxW := t.axisConstraints(id, root, absoluteAxisHorizontal, available)
			minH, maxH := t.axisConstraints(id, root, absoluteAxisVertical, available)
			obs.MinWidth, obs.MaxWidth = minW/scale, maxW/scale
			obs.MinHeight, obs.MaxHeight = minH/scale, maxH/scale
		}
		t.observedConstraints[id] = obs
	}
}

func (t *Tree) isInSubtree(id, root NodeID) bool {
	for id != root {
		n := &t.nodes[id]
		if !n.hasParent {
			return false
		}
		id = n.parent
	}
	return true
}

func (n *node) isExternal(axis absoluteAxis) bool {
	if axis == absoluteAxisHorizontal {
		return n.observed&nodeExternalX != 0
	}
	return n.observed&nodeExternalY != 0
}

// contentBoxSize returns the size children resolve percentages against.
func (n *node) contentBoxSize() Size[float64] {
	u := &n.unrounded
	inset := sumAxes(addScrollbars(rectAdd(u.padding, u.border),
		Point[float64]{X: u.scrollbarSize.Width, Y: u.scrollbarSize.Height}, n.style.Direction))
	return Size[float64]{Width: f64Max(u.size.Width-inset.Width, 0), Height: f64Max(u.size.Height-inset.Height, 0)}
}

// percentBasis returns what percentages of id resolve against, as far as
// that does not depend on id's content.
func (t *Tree) percentBasis(id, root NodeID, available Size[availableSpace64]) Size[optF64] {
	if id == root {
		return availSizeIntoOptions(available)
	}
	n := &t.nodes[id]
	parent := &t.nodes[n.parent]
	if parent.style.Display == DisplayGrid {
		space := t.gridSpaces[id]
		return Size[optF64]{Width: space.Width.area, Height: space.Height.area}
	}
	if n.style.Position == PositionAbsolute {
		u := &parent.unrounded
		box := sizeSub(sizeSub(u.size, sumAxes(u.border)), u.scrollbarSize)
		return optSize(Size[float64]{Width: f64Max(box.Width, 0), Height: f64Max(box.Height, 0)})
	}
	basis := sizeNone
	content := parent.contentBoxSize()
	if parent.isExternal(absoluteAxisHorizontal) {
		basis.Width = some(content.Width)
	}
	if parent.isExternal(absoluteAxisVertical) {
		basis.Height = some(content.Height)
	}
	return basis
}

// axisConstraints returns the bounds of an observed node's content box: its
// final size if the axis is external, otherwise its own minimum and the space
// that the limits of its ancestors leave to it. The bounds also meet when no
// space is left beyond the minimum; content may still exceed them then.
func (t *Tree) axisConstraints(id, root NodeID, axis absoluteAxis, available Size[availableSpace64]) (lo, hi float64) {
	n := &t.nodes[id]
	if n.style.Overflow.getAbs(axis) == OverflowScroll {
		return 0, posInf64
	}
	if n.isExternal(axis) {
		size := n.contentBoxSize().getAbs(axis)
		return size, size
	}
	effScale := t.effScale()
	hi = posInf64
	inset, counted := 0.0, id
	// limit applies a bound on the content or border box of ancestor. Siblings
	// are only looked at when there is a bound to take them from.
	limit := func(ancestor NodeID, size optF64) {
		if size.isNone() {
			return
		}
		for ; counted != ancestor; counted = t.nodes[counted].parent {
			inset += t.siblingSpace(counted, root, axis, available)
		}
		hi = f64Min(hi, float64(size)-inset)
	}
	for cur := id; ; cur = t.nodes[cur].parent {
		n := &t.nodes[cur]
		style := &n.style
		basis := t.percentBasis(cur, root, available)
		border, _ := resolveBorder(style.Border, basis.Width, t.activeRoundingScale)
		paddingBorder := sumAxes(rectAdd(resolveRectOrZero(style.Padding, basis.Width, effScale), border))
		sizeAdjustment := none
		if style.BoxSizing == ContentBox {
			sizeAdjustment = some(paddingBorder.getAbs(axis))
		}
		withRatio := func(size Size[Dimension]) optF64 {
			return maybeApplyAspectRatio(resolveSize(size, basis, effScale), style.aspectRatioOpt(), effScale).getAbs(axis).maybeAdd(sizeAdjustment)
		}
		ownMin := style.MinSize.getAbs(axis).maybeResolve(basis.getAbs(axis), effScale).maybeAdd(sizeAdjustment)
		minSize := withRatio(style.MinSize)
		maxSize := style.MaxSize.getAbs(axis).maybeResolve(basis.getAbs(axis), effScale).maybeAdd(sizeAdjustment)

		inset += paddingBorder.getAbs(axis) + n.unrounded.scrollbarSize.getAbs(axis)
		if cur == id && (basis.Width.isSome() || !style.hasPercentPadding(axis)) {
			lo = f64Max(ownMin.unwrapOr(0)-inset, 0)
		}
		limit(cur, maxSize.maybeMax(minSize))
		if size := withRatio(style.Size); size.isSome() && (cur == root || !t.flexesFromStyleSize(cur, axis)) {
			limit(cur, size.maybeMax(minSize))
			break
		}
		inset += sumAxes(resolveRectOrZero(style.Margin, basis.Width, effScale)).getAbs(axis)

		if cur == root || style.Position == PositionAbsolute {
			// The insets of a root without a definite containing block only move it.
			if style.Position == PositionAbsolute && basis.Width.isSome() && basis.Height.isSome() {
				in := style.Inset
				start, end := in.Left, in.Right
				if axis == absoluteAxisVertical {
					start, end = in.Top, in.Bottom
				}
				inset += start.resolveOrZero(basis.getAbs(axis), effScale) + end.resolveOrZero(basis.getAbs(axis), effScale)
			}
			limit(cur, basis.getAbs(axis))
			break
		}
		parent := &t.nodes[n.parent]
		if parent.style.Display == DisplayGrid && basis.getAbs(axis).isSome() {
			limit(cur, basis.getAbs(axis))
			break
		}
		if parent.style.Overflow.getAbs(axis) == OverflowScroll {
			break
		}
		if parent.isExternal(axis) {
			limit(n.parent, some(parent.contentBoxSize().getAbs(axis)))
			break
		}
	}
	return lo, f64Max(hi, lo)
}

// flexesFromStyleSize reports whether an item may end up larger than its
// preferred size: it grows, or starts from a flex basis.
func (t *Tree) flexesFromStyleSize(id NodeID, axis absoluteAxis) bool {
	style, parent := &t.nodes[id].style, &t.nodes[t.nodes[id].parent].style
	return parent.Display == DisplayFlex && style.Position != PositionAbsolute && parent.FlexDirection.mainAxis() == axis &&
		(style.FlexGrow > 0 || !style.FlexBasis.IsAuto())
}

// siblingSpace returns the space that the siblings of an item take whatever it
// contains: on a single flex line the gaps and the items that cannot flex, in
// a grid the least size of the other tracks. Percentages of a content-sized
// container would count the item's own content.
func (t *Tree) siblingSpace(id, root NodeID, axis absoluteAxis, available Size[availableSpace64]) float64 {
	line := t.nodes[id].parent
	style := &t.nodes[line].style
	if style.Display == DisplayGrid {
		return t.gridSpaces[id].getAbs(axis).outside
	}
	if style.Display != DisplayFlex || style.FlexDirection.mainAxis() != axis || style.FlexWrap != FlexNoWrap || style.ToolbarOverflow {
		return 0
	}
	effScale := t.effScale()
	basis := t.percentBasis(id, root, available)
	gap := style.Gap.getAbs(axis).resolveOrZero(basis.getAbs(axis), effScale)
	space := 0.0
	for _, sibling := range t.childIDs(line) {
		style := &t.nodes[sibling].style
		if sibling == id || style.Position == PositionAbsolute || style.Display == DisplayNone {
			continue
		}
		space += gap
		if style.FlexGrow != 0 || style.FlexShrink != 0 ||
			basis.getAbs(axis).isNone() && (style.FlexBasis.Kind == DimPercent || style.Size.getAbs(axis).Kind == DimPercent || style.hasPercentLimit(axis)) ||
			basis.Width.isNone() && style.hasPercentPadding(axis) {
			continue
		}
		space += t.nodes[sibling].unrounded.size.getAbs(axis) + sumAxes(resolveRectOrZero(style.Margin, basis.Width, effScale)).getAbs(axis)
	}
	return space
}
