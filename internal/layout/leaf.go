// Ported from Taffy (MIT), commit 0064bd5, src/compute/leaf.rs.

package layout

import "math"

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
	effScale := t.effScale()

	// Both horizontal and vertical percentage padding/borders resolve against
	// the container's inline size (width), as specified by CSS.
	padding := resolveRectOrZero(style.Padding, parentSize.Width, effScale)
	border, _ := resolveBorder(style.Border, parentSize.Width, t.activeRoundingScale)
	paddingBorder := rectAdd(padding, border)
	pbSum := sumAxes(paddingBorder)
	var boxSizingAdjustment Size[float64]
	if style.BoxSizing == ContentBox {
		boxSizingAdjustment = pbSum
	}

	// Resolve the node's preferred/min/max sizes. In ContentSize mode the
	// size styles are ignored.
	var nodeSize, nodeMinSize, nodeMaxSize Size[optF64]
	aspectRatio := none
	switch inputs.sizingMode {
	case sizingModeContentSize:
		nodeSize = known
		nodeMinSize = sizeNone
		nodeMaxSize = sizeNone
	default:
		aspectRatio = style.aspectRatioOpt()
		styleSize := sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.Size, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
		nodeMinSize = sizeMaybeAdd(maybeApplyAspectRatio(resolveSize(style.MinSize, parentSize, effScale), aspectRatio, effScale), optSize(boxSizingAdjustment))
		nodeMaxSize = sizeMaybeAdd(resolveSize(style.MaxSize, parentSize, effScale), optSize(boxSizingAdjustment))
		nodeSize = sizeOr(known, styleSize)
	}

	// Scrollbar gutters are reserved for Overflow::Scroll. The axes are
	// transposed: a node that scrolls vertically needs horizontal space.
	var scrollbarGutter Point[float64]
	if style.Overflow.Y == OverflowScroll {
		scrollbarGutter.X = float64(style.ScrollbarWidth) * effScale
	}
	if style.Overflow.X == OverflowScroll {
		scrollbarGutter.Y = float64(style.ScrollbarWidth) * effScale
	}
	gutter := scrollbarInset(scrollbarGutter, style.Direction)
	contentBoxInset := addScrollbars(paddingBorder, scrollbarGutter, style.Direction)

	bothKnown := nodeSize.Width.isSome() && nodeSize.Height.isSome()
	if inputs.runMode == runModeComputeSize && bothKnown {
		size := Size[float64]{
			Width:  f64Max(maybeClampF(float64(nodeSize.Width), nodeMinSize.Width, nodeMaxSize.Width), pbSum.Width),
			Height: f64Max(maybeClampF(float64(nodeSize.Height), nodeMinSize.Height, nodeMaxSize.Height), pbSum.Height),
		}
		return outputFromOuterSize(size)
	}

	// With both dimensions fixed, measurement only contributes overflow.
	// Still apply the full layout's clamps and ratio height to the summary.
	var measuredSize Size[float64]
	if inputs.runMode != runModeBaseline || !bothKnown {
		// Compute available space through the same axisFrame subtraction tree
		// used by final box geometry so exact-fit leaves agree with frame spans.
		leafAvailable := func(known, nodeSize, minSize, maxSize optF64, available availableSpace64, borderAxis, gutterAxis, paddingAxis line[float64]) availableSpace64 {
			if known.isSome() {
				available = definite64(float64(known))
			}
			available = available.maybeSet(nodeSize)
			if available.Kind == AvailableDefinite {
				available.Value = newAxisFrame(
					maybeClampF(available.Value, minSize, maxSize),
					borderAxis, gutterAxis, paddingAxis,
				).contentSpan()
			}
			return available
		}
		measureAvailable := Size[availableSpace64]{
			Width:  leafAvailable(known.Width, nodeSize.Width, nodeMinSize.Width, nodeMaxSize.Width, availableSpace.Width, horizontalEdges(border), horizontalEdges(gutter), horizontalEdges(padding)),
			Height: leafAvailable(known.Height, nodeSize.Height, nodeMinSize.Height, nodeMaxSize.Height, availableSpace.Height, verticalEdges(border), verticalEdges(gutter), verticalEdges(padding)),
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
			if known.Width.isSome() {
				measureKnown.Width = some(f64Max(newAxisFrame(
					float64(known.Width),
					horizontalEdges(border), horizontalEdges(gutter), horizontalEdges(padding),
				).contentSpan(), 0))
			}
			if known.Height.isSome() {
				measureKnown.Height = some(f64Max(newAxisFrame(
					float64(known.Height),
					verticalEdges(border), verticalEdges(gutter), verticalEdges(padding),
				).contentSpan(), 0))
			}
		}
		measuredSize = t.measureLeaf(id, n, measureKnown, measureAvailable)
	}
	rawAutoSize := sizeAdd(measuredSize, sumAxes(contentBoxInset))
	clampedSize := sizeMaybeClampF(sizeUnwrapOr(sizeOr(known, nodeSize), rawAutoSize), nodeMinSize, nodeMaxSize)
	ratioHeight := 0.0
	if aspectRatio.isSome() {
		if h := clampedSize.Width / float64(aspectRatio); h >= 0 && isAspectRatioFinite(h, effScale) {
			ratioHeight = h
		}
	}
	size := Size[float64]{
		Width:  f64Max(clampedSize.Width, pbSum.Width),
		Height: f64Max(f64Max(clampedSize.Height, ratioHeight), pbSum.Height),
	}

	if inputs.runMode == runModeComputeSize {
		return outputFromOuterSize(size)
	}
	if inputs.runMode == runModeBaseline {
		if n.leaf == nil {
			return outputFromOuterSize(size)
		}
		frame := newBoxFrame(size, border, gutter, padding)
		return outputFromSizes(size, Rect[float64]{}, leafFirstBaseline(n, &frame, contentBoxInset.Top, effScale))
	}

	// A scroll container's own end padding is part of its scrollable
	// overflow region; other boxes do not extend it by their own padding.
	isScrollContainer := style.Overflow.X.isScrollContainer() || style.Overflow.Y.isScrollContainer()
	startPadding, endPadding := padding.Left, padding.Right
	if style.Direction.isRTL() {
		startPadding, endPadding = padding.Right, padding.Left
	}
	overflow := Rect[float64]{
		Right:  startPadding + measuredSize.Width,
		Bottom: padding.Top + measuredSize.Height,
	}
	hasLeaf := n.leaf != nil
	if !isScrollContainer && !hasLeaf {
		return outputFromSizes(size, overflow, none)
	}

	frame := newBoxFrame(size, border, gutter, padding)
	rtl := style.Direction.isRTL()
	contentX := frame.x[frameContentEnd] - frame.x[framePaddingStart]
	if rtl {
		contentX = frame.x[framePaddingEnd] - frame.x[frameContentStart]
	}
	contentY := frame.y[frameContentEnd] - frame.y[framePaddingStart]
	exactAutoFitX := isExactAutoFit(known.Width, nodeSize.Width, nodeMaxSize.Width, size.Width, rawAutoSize.Width)
	exactAutoFitY := isExactAutoFit(known.Height, nodeSize.Height, nodeMaxSize.Height, size.Height, rawAutoSize.Height)
	overflow.Right = leafOverflowEnd(startPadding, measuredSize.Width, frame.x.contentSpan(), contentX, effScale, hasLeaf, exactAutoFitX)
	overflow.Bottom = leafOverflowEnd(padding.Top, measuredSize.Height, frame.y.contentSpan(), contentY, effScale, hasLeaf, exactAutoFitY)
	if isScrollContainer {
		addScrollContainerEndPadding(&overflow, &frame, rtl, endPadding, padding.Bottom)
	}

	firstBaseline := none
	if inputs.runMode == runModePerformLayout && hasLeaf {
		// A summary never proves overflow or final geometry valid. Only the
		// scalar for this exact leaf question is reusable within the Compute.
		if t.baselines != nil && !t.checkActive() {
			if e := t.baselines.memo.find(id, &inputs); e != nil && size64BitEq(e.size, size) {
				return outputFromSizes(size, overflow, e.first)
			}
		}
		firstBaseline = leafFirstBaseline(n, &frame, contentBoxInset.Top, effScale)
	}
	return outputFromSizes(size, overflow, firstBaseline)
}

func isExactAutoFit(known, nodeSize, maxSize optF64, size, rawAutoSize float64) bool {
	return known.isNone() && nodeSize.isNone() &&
		size == rawAutoSize &&
		(maxSize.isNone() || rawAutoSize < float64(maxSize))
}

// leafOverflowEnd returns the end of a leaf's measured content along one axis,
// relative to its padding-box start. A measure function receives its available
// space as float32, so a leaf that exactly fills the space it was offered can
// report a size a float32 ulp above the float64 content allowance. Such a
// leaf ends at the canonical content end instead of overflowing by that
// rounding error; a size that differs in float32 terms is real overflow and
// is kept. Only measured leaves take part: a node without a Leaf reports its
// measured size unchanged.
func leafOverflowEnd(startPadding, measured, contentSpan, contentExtent, effScale float64, hasLeaf, exactAutoFit bool) float64 {
	if !hasLeaf || contentSpan < 0 || !isFinite64(measured) || !isFinite64(contentSpan) {
		return startPadding + measured
	}
	if measured == contentSpan && !math.Signbit(measured) {
		return contentExtent
	}
	if measured <= 0 {
		return startPadding + measured
	}
	if exactAutoFit || float32(measured/effScale) == float32(contentSpan/effScale) {
		return contentExtent
	}
	return startPadding + measured
}

func leafFirstBaseline(n *node, frame *boxFrame, topInset, effScale float64) optF64 {
	contentSize := Size[float32]{
		Width:  float32(f64Max(0, frame.x.contentSpan()) / effScale),
		Height: float32(f64Max(0, frame.y.contentSpan()) / effScale),
	}
	if bs := n.leaf.Baselines(contentSize); bs.HasFirst && isFinite(bs.First) {
		return some(topInset + float64(bs.First)*effScale)
	}
	return none
}
