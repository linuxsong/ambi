package layout

import "math"

// Not part of Taffy: shared-edge identity for physical pixel snapping
// (ADR-137, FOLLOWUPS #136 Stage A2a).
//
// Edges that coincide in CSS must snap to the same physical pixel, but float64
// addition is not associative: two routes to one line can land on different
// sides of k+0.5. The solver therefore stores coinciding edges as the same
// value, and the commit maps every stored value through one pure function per
// parent and axis. Equal values then always share a pixel, without recording
// which boxes, tracks or lines met there.

// The edges of a box's nested border, padding, scrollport and content boxes
// along one axis.
const (
	frameBorderStart = iota
	frameBorderEnd
	framePaddingStart
	framePaddingEnd
	frameScrollportStart
	frameScrollportEnd
	frameContentStart
	frameContentEnd
	frameEdgeCount
)

// axisFrame holds a box's frame edges along one axis, relative to the start
// of its border box.
type axisFrame [frameEdgeCount]float64

// newAxisFrame derives each box from the one around it, so a zero inset
// repeats the outer edge bit for bit. The solver and the commit must both use
// it: another summation order would break the identity.
func newAxisFrame(size float64, border, gutter, padding line[float64]) axisFrame {
	var f axisFrame
	f[frameBorderEnd] = size
	f[framePaddingStart] = border.start
	f[framePaddingEnd] = size - border.end
	f[frameScrollportStart] = f[framePaddingStart] + gutter.start
	f[frameScrollportEnd] = f[framePaddingEnd] - gutter.end
	f[frameContentStart] = f[frameScrollportStart] + padding.start
	f[frameContentEnd] = f[frameScrollportEnd] - padding.end
	return f
}

func (f *axisFrame) scrollport() line[float64] {
	return line[float64]{start: f[frameScrollportStart], end: f[frameScrollportEnd]}
}

func (f *axisFrame) content() line[float64] {
	return line[float64]{start: f[frameContentStart], end: f[frameContentEnd]}
}

func (f axisFrame) contentSpan() float64 {
	return f[frameContentEnd] - f[frameContentStart]
}

// flowArea returns the content box as the area lines, items and tracks flow
// in. A scrollbar wider than the box gives it a negative size. If the caller
// clamped innerSize to zero, the area is empty at the edge the flow starts
// from, which is the end edge if fromEnd is set.
func (f *axisFrame) flowArea(innerSize float64, fromEnd bool) line[float64] {
	area := f.content()
	if area.end >= area.start || innerSize < 0 {
		return area
	}
	if fromEnd {
		return line[float64]{start: area.end, end: area.end}
	}
	return line[float64]{start: area.start, end: area.start}
}

// tolerance is the edgeTolerance of a box of the given size at position, after
// ops boxes, lines or tracks.
func (f *axisFrame) tolerance(ops int, position, size float64) float64 {
	return edgeTolerance(ops, max(math.Abs(f[frameBorderEnd]), math.Abs(position), math.Abs(size)))
}

// isInside reports whether x is more than tol inside the content box. Insets
// are not negative, so x is then that far from every edge of the frame.
func (f *axisFrame) isInside(x, tol float64) bool {
	return x-tol > f[frameContentStart] && x+tol < f[frameContentEnd]
}

// settle returns the edge of the frame within tol of x, or x if there is none.
func (f *axisFrame) settle(x, tol float64) float64 {
	if f.isInside(x, tol) {
		return x
	}
	return snapEdge(x, tol, f[:]...)
}

type boxFrame struct{ x, y axisFrame }

func newBoxFrame(size Size[float64], border, gutter, padding Rect[float64]) boxFrame {
	return boxFrame{
		x: newAxisFrame(size.Width, horizontalEdges(border), horizontalEdges(gutter), horizontalEdges(padding)),
		y: newAxisFrame(size.Height, verticalEdges(border), verticalEdges(gutter), verticalEdges(padding)),
	}
}

// addScrollContainerEndPadding includes end padding without reintroducing
// rounding drift when the overflow already reaches the canonical content end.
func addScrollContainerEndPadding(overflow *Rect[float64], frame *boxFrame, rtl bool, endPaddingX, endPaddingY float64) {
	contentX := frame.x[frameContentEnd] - frame.x[framePaddingStart]
	scrollportX := frame.x[frameScrollportEnd] - frame.x[framePaddingStart]
	if rtl {
		contentX = frame.x[framePaddingEnd] - frame.x[frameContentStart]
		scrollportX = frame.x[framePaddingEnd] - frame.x[frameScrollportStart]
	}
	overflow.Right = addCanonicalEndPadding(overflow.Right, contentX, scrollportX, endPaddingX)
	overflow.Bottom = addCanonicalEndPadding(
		overflow.Bottom,
		frame.y[frameContentEnd]-frame.y[framePaddingStart],
		frame.y[frameScrollportEnd]-frame.y[framePaddingStart],
		endPaddingY,
	)
}

func addCanonicalEndPadding(end, contentExtent, scrollportExtent, padding float64) float64 {
	if end == contentExtent && !(scrollportExtent == 0 && math.Signbit(end+padding)) {
		return scrollportExtent
	}
	return end + padding
}

func (f *boxFrame) main(dir FlexDirection) *axisFrame {
	if dir.isRow() {
		return &f.x
	}
	return &f.y
}

func (f *boxFrame) cross(dir FlexDirection) *axisFrame {
	if dir.isRow() {
		return &f.y
	}
	return &f.x
}

func horizontalEdges(r Rect[float64]) line[float64] {
	return line[float64]{start: r.Left, end: r.Right}
}

func verticalEdges(r Rect[float64]) line[float64] {
	return line[float64]{start: r.Top, end: r.Bottom}
}

func shiftLine(l line[float64], offset float64) line[float64] {
	return line[float64]{start: l.start + offset, end: l.end + offset}
}

// addScrollbars adds the scrollbar gutters to inset: the vertical scrollbar is
// on the inline-end side and the horizontal one at the bottom. The other sides
// keep their exact bits, including a negative zero.
func addScrollbars(inset Rect[float64], gutter Point[float64], direction Direction) Rect[float64] {
	if direction.isRTL() {
		inset.Left += gutter.X
	} else {
		inset.Right += gutter.X
	}
	inset.Bottom += gutter.Y
	return inset
}

func scrollbarInset(gutter Point[float64], direction Direction) Rect[float64] {
	return addScrollbars(Rect[float64]{}, gutter, direction)
}

// maxEdgeTolerance keeps the tolerance far below any real gap, however large
// the coordinates are.
const maxEdgeTolerance = 1e-5

// edgeTolerance bounds the rounding error of a coordinate accumulated over ops
// boxes, lines or tracks whose largest operand has the given magnitude. Edges
// that coincide by construction are anchored to one value instead; this only
// absorbs arithmetic coincidences such as ten boxes of 10%. It is not finite
// if magnitude is not, which disables snapping.
func edgeTolerance(ops int, magnitude float64) float64 {
	tol := float64(ops+4) * 5e-16 * magnitude
	// tol-tol is no test for infinity here: fused with the product above, it
	// would be the rounding error of tol.
	if tol > maxEdgeTolerance && tol <= math.MaxFloat64 {
		return maxEdgeTolerance
	}
	return tol
}

// snapEdge returns the target nearest to x within tol, or x if there is none.
func snapEdge(x, tol float64, targets ...float64) float64 {
	if !isFinite64(tol) {
		return x
	}
	nearest, distance := x, tol
	for _, target := range targets {
		d := math.Abs(x - target)
		if d == 0 {
			return target
		}
		if d <= distance {
			nearest, distance = target, d
		}
	}
	return nearest
}

// snapEdge2 is the inlinable two-target specialization of snapEdge for hot
// solver edge settling.
func snapEdge2(x, tol, a, b float64) float64 {
	if !(tol >= -math.MaxFloat64 && tol <= math.MaxFloat64) {
		return x
	}
	if x == a {
		return a
	}
	if x == b {
		return b
	}
	nearest, dist := x, tol
	if d := math.Abs(x - a); d <= dist {
		nearest, dist = a, d
	}
	if d := math.Abs(x - b); d <= dist {
		nearest = b
	}
	return nearest
}

// boxAnchor tells which edges of a box are known lines. The other edge, if
// any, is derived from the size.
type boxAnchor uint8

const (
	anchorStart boxAnchor = iota
	anchorEnd
	anchorBoth
)

// edgeSettler gives the edges of one box along one axis their canonical
// values: those of the lines of the area it is aligned in and of its
// container's frame.
type edgeSettler struct {
	area, margin line[float64]
	frame        *axisFrame
	tol          float64
	// Between clearFrom and clearTo no canonical line is within tol.
	clearFrom, clearTo float64
}

func newEdgeSettler(area, margin line[float64], frame *axisFrame, tol float64) edgeSettler {
	return edgeSettler{
		area: area, margin: margin, frame: frame, tol: tol,
		clearFrom: max(area.start, area.start+margin.start, frame[frameContentStart]) + tol,
		clearTo:   min(area.end, area.end-margin.end, frame[frameContentEnd]) - tol,
	}
}

// settle moves from derived to canonical lines, so a margin line that meets
// an area or frame edge also ends up with that edge's value.
func (s *edgeSettler) settle(x float64) float64 {
	if s.margin.start != 0 || s.margin.end != 0 {
		x = snapEdge2(x, s.tol, s.area.start+s.margin.start, s.area.end-s.margin.end)
	}
	x = snapEdge2(x, s.tol, s.area.start, s.area.end)
	if s.frame.isInside(x, s.tol) {
		return x
	}
	return snapEdge(x, s.tol, s.frame[:]...)
}

func (s *edgeSettler) settleLine(l line[float64]) line[float64] {
	return line[float64]{start: s.settle(l.start), end: s.settle(l.end)}
}

// place returns the canonical edges of a box of the given size. start and end
// are its edges so far; a names those that come from a line and not from the
// size. Most boxes touch no line: that check is inlined, which takes the whole
// inlining budget.
func (s *edgeSettler) place(a boxAnchor, start, end, size float64) line[float64] {
	if start > s.clearFrom && end < s.clearTo {
		return line[float64]{start: start, end: end}
	}
	return s.placeAtLine(a, start, end, size)
}

// placeAtLine derives the edge that comes from the size again, now from the
// canonical value of the other one.
func (s *edgeSettler) placeAtLine(a boxAnchor, start, end, size float64) line[float64] {
	if a == anchorEnd {
		end = s.settle(end)
		return line[float64]{start: s.settle(end - size), end: end}
	}
	start = s.settle(start)
	if a == anchorStart {
		end = start + size
	}
	return line[float64]{start: start, end: s.settle(end)}
}

// snapPhys rounds a cumulative physical coordinate to a pixel, halves up. The
// result stays in float64, as Layout covers more than the int32 range.
func snapPhys(v float64) float64 { return math.Floor(v + 0.5) }

// physicalAxisFrame maps a parent's local coordinates along one axis to
// physical pixels. origin and end are the cumulative unsnapped edges of its
// border box; snapped holds the pixels of the edges in local.
type physicalAxisFrame struct {
	origin, end float64
	local       axisFrame
	snapped     [frameEdgeCount]float64
}

type physicalFrame struct{ x, y physicalAxisFrame }

// rootAxisFrame is the frame of a root's containing block, which only has an
// origin.
func rootAxisFrame(origin float64) physicalAxisFrame {
	f := physicalAxisFrame{origin: origin, end: origin}
	for i := range f.snapped {
		f.snapped[i] = snapPhys(origin)
	}
	return f
}

// snap is the only mapping from a child's stored edge to a pixel. It depends
// on nothing but x, so the visiting order of siblings does not matter.
func (f *physicalAxisFrame) snap(x float64) float64 {
	if f.local.isInside(x, 0) {
		return snapPhys(f.origin + x)
	}
	for i := range f.local {
		if f.local[i] == x {
			return f.snapped[i]
		}
	}
	return snapPhys(f.origin + x)
}

// childFrame returns the frame of a child with the given stored and snapped
// border-box edges. Borders are whole pixels here, and a zero gutter or
// padding keeps the pixel of the edge around it. A non-zero inset that is
// below the float64 resolution of the coordinates must not move an inner edge
// across the edge around it, so each inner edge is clamped to its outer one.
// The scrollport is the exception on its far side: a scrollbar wider than the
// box reverses it on purpose, so only its near edges are bounded by the
// padding box.
func (f *physicalAxisFrame) childFrame(edges, snapped line[float64], size float64, border, gutter, padding line[float64]) physicalAxisFrame {
	c := physicalAxisFrame{
		origin: f.origin + edges.start,
		end:    f.origin + edges.end,
		local:  newAxisFrame(size, border, gutter, padding),
	}
	c.snapped[frameBorderStart], c.snapped[frameBorderEnd] = snapped.start, snapped.end
	c.snapped[framePaddingStart] = snapped.start + border.start
	c.snapped[framePaddingEnd] = snapped.end - border.end
	c.snapped[frameScrollportStart], c.snapped[frameScrollportEnd] = c.snapped[framePaddingStart], c.snapped[framePaddingEnd]
	if gutter.start != 0 {
		c.snapped[frameScrollportStart] = max(snapPhys(c.origin+c.local[frameScrollportStart]), c.snapped[framePaddingStart])
	}
	if gutter.end != 0 {
		c.snapped[frameScrollportEnd] = min(snapPhys(c.end-border.end-gutter.end), c.snapped[framePaddingEnd])
	}
	c.snapped[frameContentStart], c.snapped[frameContentEnd] = c.snapped[frameScrollportStart], c.snapped[frameScrollportEnd]
	if padding.start != 0 {
		c.snapped[frameContentStart] = max(snapPhys(c.origin+c.local[frameContentStart]), c.snapped[frameScrollportStart])
	}
	if padding.end != 0 {
		c.snapped[frameContentEnd] = min(snapPhys(c.end-border.end-gutter.end-padding.end), c.snapped[frameScrollportEnd])
	}
	return c
}

// finiteOverflowEdge maps NaN to zero and an infinity to the largest finite
// magnitude, so the tolerance and the snapping below stay finite.
func finiteOverflowEdge(v float64) float64 {
	switch {
	case math.IsNaN(v):
		return 0
	case v > math.MaxFloat64:
		return math.MaxFloat64
	case v < -math.MaxFloat64:
		return -math.MaxFloat64
	}
	return v
}

// axisOverflowResult holds one committed overflow axis in both the unclamped
// float64 physical domain (for Layout projections) and the saturated int32
// physical domain (for PhysicalGeometry).
type axisOverflowResult struct {
	startPhys      float64
	contentEndPhys float64
	scrollMaxPhys  float64
	qStart         int32
	qContentEnd    int32
}

// snappedScrollportBounds returns the direction-aware snapped scroll origin,
// far scrollport edge, and non-negative scrollport span in float64 physical
// pixels.
func (f *physicalAxisFrame) snappedScrollportBounds(rtl bool) (snappedOrigin, snappedFar, span float64) {
	if rtl {
		snappedOrigin = f.snapped[framePaddingEnd]
		farEdge := max(f.snapped[frameScrollportStart], f.snapped[framePaddingStart])
		snappedFar = min(farEdge, snappedOrigin)
		span = snappedOrigin - snappedFar
	} else {
		snappedOrigin = f.snapped[framePaddingStart]
		farEdge := min(f.snapped[frameScrollportEnd], f.snapped[framePaddingEnd])
		snappedFar = max(farEdge, snappedOrigin)
		span = snappedFar - snappedOrigin
	}
	if !(span >= 0) {
		span = 0
	}
	return snappedOrigin, snappedFar, span
}

// commitAxisOverflowAll commits one overflow axis in both unclamped float64
// physical pixels and saturated int32 physical pixels. ovStart and ovEnd are
// relative to the direction-aware scroll origin.
func commitAxisOverflowAll(f *physicalAxisFrame, qScrollportSpan int32, ovStart, ovEnd float64, rtl bool) axisOverflowResult {
	ovStart, ovEnd = finiteOverflowEdge(ovStart), finiteOverflowEdge(ovEnd)
	if ovStart == 0 && ovEnd == 0 {
		return axisOverflowResult{}
	}
	originIndex, farIndex := framePaddingStart, frameScrollportEnd
	if rtl {
		originIndex, farIndex = framePaddingEnd, frameScrollportStart
	}
	origin := f.local[originIndex]
	snappedOrigin, snappedFar, snappedScrollportSpan := f.snappedScrollportBounds(rtl)
	scrollportSpan := f.local[farIndex] - origin
	if rtl {
		scrollportSpan = -scrollportSpan
	}
	effScrollportSpan := max(scrollportSpan, 0)
	magnitude := math.Abs(f.local[frameBorderEnd])
	tol := edgeTolerance(0, max(magnitude, math.Abs(ovEnd)))
	tolStart := edgeTolerance(0, max(magnitude, math.Abs(ovStart)))

	rawPos := ovEnd - effScrollportSpan
	localEnd := origin + ovEnd
	localStart := origin + ovStart
	if rtl {
		localEnd = origin - ovEnd
		localStart = origin - ovStart
	}

	var res axisOverflowResult
	switch {
	case rawPos > tol:
		snappedOver := signedPhysicalDelta64(f.snap(localEnd), snappedFar, rtl)
		physOver := ovEnd - snappedScrollportSpan
		ceilOver := math.Ceil(max(physOver-tol, 0))
		over := f64Max(1, f64Max(ceilOver, snappedOver))
		res.scrollMaxPhys = over
		res.contentEndPhys = snappedScrollportSpan + over
		qOver := clampPhysicalFloat64(over)
		res.qContentEnd = clampPhysicalInt64(int64(qScrollportSpan) + int64(qOver))
	case math.Abs(rawPos) <= tol && scrollportSpan >= 0:
		res.contentEndPhys = snappedScrollportSpan
		res.qContentEnd = qScrollportSpan
	default:
		endPhys := min(snappedScrollportSpan, signedPhysicalDelta64(f.snap(localEnd), snappedOrigin, rtl))
		if ovEnd >= -tol {
			endPhys = max(endPhys, 0)
		}
		res.contentEndPhys = endPhys
		res.qContentEnd = min(qScrollportSpan, clampPhysicalFloat64(endPhys))
	}

	switch {
	case ovStart < -tolStart:
		snappedNeg := signedPhysicalDelta64(snappedOrigin, f.snap(localStart), rtl)
		ceilNeg := math.Ceil(max(-ovStart-tolStart, 0))
		neg := f64Max(1, f64Max(ceilNeg, snappedNeg))
		res.startPhys = -neg
		res.qStart = -clampPhysicalFloat64(neg)
	case ovStart > tolStart:
		startPhys := max(0.0, signedPhysicalDelta64(f.snap(localStart), snappedOrigin, rtl))
		res.startPhys = startPhys
		res.qStart = clampPhysicalFloat64(startPhys)
	}
	if ovStart <= ovEnd {
		res.startPhys = min(res.startPhys, res.contentEndPhys)
		res.qStart = min(res.qStart, res.qContentEnd)
	}
	return res
}

// commitAxisOverflow commits one overflow axis in the integer physical domain.
// ovStart and ovEnd are relative to the direction-aware scroll origin.
func commitAxisOverflow(f *physicalAxisFrame, qScrollportSpan int32, ovStart, ovEnd float64, rtl bool) (qStart, qContentEnd int32) {
	res := commitAxisOverflowAll(f, qScrollportSpan, ovStart, ovEnd, rtl)
	return res.qStart, res.qContentEnd
}

func physicalAxisSpan(start, end int32) int32 {
	span := int64(end) - int64(start)
	if span <= 0 {
		return 0
	}
	return clampPhysicalInt64(span)
}

func signedPhysicalDelta64(value, origin float64, rtl bool) float64 {
	delta := value - origin
	if rtl {
		delta = -delta
	}
	return snapPhys(delta)
}

func clampPhysicalFloat64(v float64) int32 {
	if math.IsNaN(v) {
		return 0
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}
