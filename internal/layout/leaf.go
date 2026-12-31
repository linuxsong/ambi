// Ported from Taffy (MIT), commit 0064bd5, src/compute/leaf.rs.

package layout

// computeLeafLayout computes the size of a leaf node (a node with no
// children) from its styles and its measure function.
//
// A definite inputs.availableSpace is the space available to the node's
// border box: the caller has already subtracted the node's margins.
func (t *Tree) computeLeafLayout(id NodeID, n *node, inputs layoutInput) layoutOutput {
	style := &n.style
	known := inputs.knownDimensions
	parentSize := inputs.parentSize
	availableSpace := inputs.availableSpace

	// Both horizontal and vertical percentage padding/borders resolve against
	// the container's inline size (width), as specified by CSS.
	padding := resolveRectOrZero(style.Padding, parentSize.Width)
	border, physBorder := resolveBorder(style.Border, parentSize.Width, t.activeRoundingScale)
	paddingBorder := rectAdd(padding, border)
	pbSum := sumAxes(paddingBorder)
	var boxSizingAdjustment Size[float32]
	if style.BoxSizing == ContentBox {
		boxSizingAdjustment = pbSum
	}

	// Resolve the node's preferred/min/max sizes. In ContentSize mode the
	// size styles are ignored.
	var nodeSize, nodeMinSize, nodeMaxSize Size[optF32]
	aspectRatio := none
	switch inputs.sizingMode {
	case sizingModeContentSize:
		nodeSize = known
		nodeMinSize = sizeNone
		nodeMaxSize = sizeNone
	default:
		aspectRatio = style.aspectRatioOpt()
		styleSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.Size, parentSize), aspectRatio), optSize(boxSizingAdjustment))
		nodeMinSize = sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MinSize, parentSize), aspectRatio), optSize(boxSizingAdjustment))
		nodeMaxSize = sizeMaybeAdd(resolveSize(style.MaxSize, parentSize), optSize(boxSizingAdjustment))
		nodeSize = sizeOr(known, styleSize)
	}

	// Scrollbar gutters are reserved for Overflow::Scroll. The axes are
	// transposed: a node that scrolls vertically needs horizontal space.
	var scrollbarGutter Point[float32]
	if style.Overflow.Y == OverflowScroll {
		scrollbarGutter.X = style.ScrollbarWidth
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarGutter.Y = style.ScrollbarWidth
	}
	// TODO (upstream): make the side configurable based on `direction`.
	contentBoxInset := paddingBorder
	contentBoxInset.Right += scrollbarGutter.X
	contentBoxInset.Bottom += scrollbarGutter.Y

	bothKnown := nodeSize.Width.isSome() && nodeSize.Height.isSome()
	if inputs.runMode == runModeComputeSize && bothKnown {
		size := Size[float32]{
			Width:  f32Max(maybeClampF(float32(nodeSize.Width), nodeMinSize.Width, nodeMaxSize.Width), pbSum.Width),
			Height: f32Max(maybeClampF(float32(nodeSize.Height), nodeMinSize.Height, nodeMaxSize.Height), pbSum.Height),
		}
		return outputFromOuterSize(size)
	}

	// With both dimensions fixed, measurement only contributes overflow.
	// Still apply the full layout's clamps and ratio height to the summary.
	var measuredSize Size[float32]
	if inputs.runMode != runModeBaseline || !bothKnown {
		// Compute available space.
		leafAvailable := func(known, nodeSize, minSize, maxSize optF32, available AvailableSpace, inset float32) AvailableSpace {
			if known.isSome() {
				available = Definite(float32(known))
			}
			available = available.maybeSet(nodeSize)
			if available.Kind == AvailableDefinite {
				available.Value = maybeClampF(available.Value, minSize, maxSize) - inset
			}
			return available
		}
		measureAvailable := Size[AvailableSpace]{
			Width:  leafAvailable(known.Width, nodeSize.Width, nodeMinSize.Width, nodeMaxSize.Width, availableSpace.Width, horizontalAxisSum(contentBoxInset)),
			Height: leafAvailable(known.Height, nodeSize.Height, nodeMinSize.Height, nodeMaxSize.Height, availableSpace.Height, verticalAxisSum(contentBoxInset)),
		}

		// Measure node.
		//
		// Deviation from Taffy: Taffy passes the border-box known dimensions to
		// the measure function while the available space is content-box. Here
		// both are content-box, so a padded text leaf measures its height at the
		// same width it is later laid out (and painted) at. This is identical
		// for leaves without padding, border or scrollbar gutters.
		measureKnown := sizeNone
		if inputs.runMode == runModeComputeSize {
			measureKnown = Size[optF32]{
				Width:  known.Width.maybeSub(some(horizontalAxisSum(contentBoxInset))).maybeMax(some(0)),
				Height: known.Height.maybeSub(some(verticalAxisSum(contentBoxInset))).maybeMax(some(0)),
			}
		}
		measuredSize = t.measureLeaf(id, n, measureKnown, measureAvailable)
	}
	clampedSize := sizeMaybeClampF(
		sizeUnwrapOr(sizeOr(known, nodeSize), sizeAdd(measuredSize, sumAxes(contentBoxInset))),
		nodeMinSize, nodeMaxSize)
	ratioHeight := float32(0)
	if aspectRatio.isSome() {
		ratioHeight = sanitizeNonNegFinite(clampedSize.Width / float32(aspectRatio))
	}
	size := Size[float32]{
		Width:  f32Max(clampedSize.Width, pbSum.Width),
		Height: f32Max(f32Max(clampedSize.Height, ratioHeight), pbSum.Height),
	}

	if inputs.runMode == runModeBaseline {
		if n.leaf == nil {
			return outputFromOuterSize(size)
		}
		return outputFromSizes(size, Rect[float32]{}, leafFirstBaseline(n, size, contentBoxInset))
	}

	// A scroll container's own end padding is part of its scrollable
	// overflow region; other boxes do not extend it by their own padding.
	isScrollContainer := style.Overflow.X.isScrollContainer() || style.Overflow.Y.isScrollContainer()
	startPadding, endPadding := padding.Left, padding.Right
	if style.Direction.isRTL() {
		startPadding, endPadding = padding.Right, padding.Left
	}
	overflow := Rect[float32]{
		Right:  startPadding + measuredSize.Width,
		Bottom: padding.Top + measuredSize.Height,
	}
	if isScrollContainer {
		overflow.Right += endPadding
		overflow.Bottom += padding.Bottom
	}

	firstBaseline := none
	if inputs.runMode == runModePerformLayout {
		if t.shouldRecordPhysPlan() {
			insetX := horizontalAxisSum(contentBoxInset)
			insetY := verticalAxisSum(contentBoxInset)
			tailClosesX := size.Width-insetX >= 0
			tailClosesY := size.Height-insetY >= 0
			pbFloorW := f32BitEq(size.Width, pbSum.Width) && clampedSize.Width < pbSum.Width
			pbFloorH := f32BitEq(size.Height, pbSum.Height) && f32Max(clampedSize.Height, ratioHeight) < pbSum.Height
			// Only certify contentFitsFlow when the final border-box size still
			// equals known and measuredSize matches the exact known content box
			// without clamping or rounding drift (root cause of P1-10).
			contentFitsX := tailClosesX && known.Width.isSome() &&
				f32BitEq(size.Width, float32(known.Width)) &&
				f32BitEq(measuredSize.Width, float32(known.Width)-insetX)
			contentFitsY := tailClosesY && known.Height.isSome() &&
				f32BitEq(size.Height, float32(known.Height)) &&
				f32BitEq(measuredSize.Height, float32(known.Height)-insetY)
			t.stageLeafPhysPlan(padding, physBorder, scrollbarGutter, style.Overflow, style.Direction.isRTL(), tailClosesX, tailClosesY, pbFloorW, pbFloorH, measuredSize, contentFitsX, contentFitsY)
		}
		if n.leaf != nil {
			// A summary never proves overflow or final geometry valid. Only the
			// scalar for this exact leaf question is reusable within the Compute.
			if t.baselines != nil && !t.checkActive() {
				if e := t.baselines.memo.find(id, &inputs); e != nil && sizeBitEq(e.size, size) {
					return outputFromSizes(size, overflow, e.first)
				}
			}
			firstBaseline = leafFirstBaseline(n, size, contentBoxInset)
		}
	}
	return outputFromSizes(size, overflow, firstBaseline)
}

func leafFirstBaseline(n *node, size Size[float32], inset Rect[float32]) optF32 {
	sum := sumAxes(inset)
	contentSize := Size[float32]{
		Width:  f32Max(0, size.Width-sum.Width),
		Height: f32Max(0, size.Height-sum.Height),
	}
	if bs := n.leaf.Baselines(contentSize); bs.HasFirst && isFinite(bs.First) {
		return some(inset.Top + bs.First)
	}
	return none
}
