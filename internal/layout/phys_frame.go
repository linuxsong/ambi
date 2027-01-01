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

// edgeTolerance bounds the rounding error of a coordinate accumulated over ops
// boxes, lines or tracks whose largest operand has the given magnitude. It is
// many orders of magnitude below any authored distance.
func edgeTolerance(ops int, magnitude float64) float64 {
	return float64(ops+4) * 4e-15 * magnitude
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
	if tol-tol != 0 {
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

// edgeSettler gives the edges of one box along one axis their canonical
// values: those of the lines of the area it is aligned in and of its
// container's frame.
type edgeSettler struct {
	area, margin line[float64]
	frame        *axisFrame
	tol          float64
}

func newEdgeSettler(area, margin line[float64], frame *axisFrame, ops int, position, size float64) edgeSettler {
	magnitude := max(math.Abs(frame[frameBorderEnd]), math.Abs(position), math.Abs(size))
	return edgeSettler{area: area, margin: margin, frame: frame, tol: edgeTolerance(ops, magnitude)}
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

// fromStart returns the edges of a box of the given size placed at start.
func (s *edgeSettler) fromStart(start, size float64) line[float64] {
	start = s.settle(start)
	return line[float64]{start: start, end: s.settle(start + size)}
}

// fromEnd returns the edges of a box of the given size ending at end.
func (s *edgeSettler) fromEnd(end, size float64) line[float64] {
	end = s.settle(end)
	return line[float64]{start: s.settle(end - size), end: end}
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
// padding keeps the pixel of the edge around it.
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
		c.snapped[frameScrollportStart] = snapPhys(c.origin + c.local[frameScrollportStart])
	}
	if gutter.end != 0 {
		c.snapped[frameScrollportEnd] = snapPhys(c.end - border.end - gutter.end)
	}
	c.snapped[frameContentStart], c.snapped[frameContentEnd] = c.snapped[frameScrollportStart], c.snapped[frameScrollportEnd]
	if padding.start != 0 {
		c.snapped[frameContentStart] = snapPhys(c.origin + c.local[frameContentStart])
	}
	if padding.end != 0 {
		c.snapped[frameContentEnd] = snapPhys(c.end - border.end - gutter.end - padding.end)
	}
	return c
}
