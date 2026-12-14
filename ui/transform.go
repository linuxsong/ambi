package ui

import (
	"math"

	"github.com/linuxsong/ambi/internal/layout"
)

// Transform scales and moves an element's content; see
// DivElement.ContentTransform.
type Transform struct {
	// Scale multiplies the content's sizes; it must be > 0.
	Scale float32
	// X and Y move the content, in the element's logical pixels.
	X, Y float32
}

// ContentTransform maps the element's children, for zoomable, pannable
// views such as a graph: a child laid out at (x, y) in the element's
// padding box appears at (X + x·Scale, Y + y·Scale), and everything in it
// (borders, radii, shadows, text, icons, images, canvases) is drawn Scale
// times as large. The zero Transform sets none; Scale must be > 0, and all
// fields finite.
//
// Layout ignores the transform: the content keeps its laid-out sizes. So
// OnSizeChange, Painter.Size and the LocalX, LocalY, Width and Height of
// pointer, wheel, drag and drop events inside it stay in the content's own
// logical pixels, while X, Y, DX and DY stay in window pixels (divide them
// by the scale to move content). Hit testing, focus, layers anchored to the
// content, accessibility and Agents see the content where it appears.
//
// The content's offset (including X and Y) is rounded to device pixels, so
// panning moves it by whole pixels and keeps cached canvas paths; Scale 1
// at a whole-pixel offset draws exactly as without a transform. Text is
// laid out once at the content's size and drawn scaled; text under about
// 2 device pixels is drawn as bars. Clip the element (OverflowHidden) to
// keep the content inside it.
//
// A scroll container cannot have a transform (put one on an element in it,
// or scroll containers inside the content). The content must not hold a
// WebView or a text field other than an Editor, which the platform draws
// unscaled; an Editor inside works as elsewhere. Layout animations inside
// the content are relative to it, so changing the transform never animates.
func (d *DivElement) ContentTransform(t Transform) *DivElement { d.transform = t; return d }

// valid reports whether t can be applied.
func (t Transform) valid() bool {
	finite := func(v float32) bool { return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }
	return t.Scale > 0 && finite(t.Scale) && finite(t.X) && finite(t.Y)
}

// snapPx rounds a length in logical pixels to device pixels.
func snapPx(v, scale float32) float32 { return float32(math.Round(float64(v*scale))) / scale }

// placedBounds is the bounds of a node laid out as l in a parent whose
// children are laid out from origin at zoom (see childOrigin).
func placedBounds(origin Point, zoom float32, l layout.Layout) Rect {
	return Rect{origin.X + zoom*l.Location.X, origin.Y + zoom*l.Location.Y, zoom * l.Size.Width, zoom * l.Size.Height}
}

// childOrigin returns where n's children are laid out from and their zoom:
// n's bounds less its scroll offset, mapped by its ContentTransform. The
// transform's offset in window pixels is rounded to device pixels (scale).
// A plain scroll container's children are laid out at the zero offset, in
// its content space (see plainScroller).
func (n *node) childOrigin(scale float32) (Point, float32) {
	k := n.zoom
	o := Point{n.bounds.X, n.bounds.Y}
	if !n.plainScroller() {
		o = Point{n.bounds.X - k*n.scroll.X, n.bounds.Y - k*n.scroll.Y}
	}
	t := n.transform
	if t.Scale == 0 {
		return o, k
	}
	// The padding box's corner stays: children are mapped around it.
	w, originScale := n.style.borderW, 1-t.Scale
	return Point{o.X + snapPx(k*(w[3]*originScale+t.X), scale), o.Y + snapPx(k*(w[0]*originScale+t.Y), scale)}, k * t.Scale
}

// localSize is n's border box size in its layout units: its bounds' size
// without the ancestors' ContentTransforms, rounded to device pixels
// (scale) as layout rounds sizes. The rounding drops the float error of
// zooming, so the size is the same at every zoom, 1 included.
func (n *node) localSize(scale float32) Size {
	return Size{snapPx(n.bounds.Width/n.zoom, scale), snapPx(n.bounds.Height/n.zoom, scale)}
}

// viewport is the size of n's padding box in its layout units: what a scroll
// container shows of its content.
func (n *node) viewport(scale float32) Size {
	s, w := n.localSize(scale), n.style.borderW
	return Size{max(0, s.Width-w[3]-w[1]), max(0, s.Height-w[0]-w[2])}
}

// local converts a point in window coordinates to n's layout units,
// relative to its border box. f is the presented frame or the frame being
// built (see window).
func (f *frame) local(n *node, p Point) Point {
	p = f.window(n).unmap(p)
	return Point{(p.X - n.bounds.X) / n.zoom, (p.Y - n.bounds.Y) / n.zoom}
}

// Content spaces (ADR-096). The descendants of a plain scroll container
// store their geometry (bounds, clip, extent, ink, hits) relative to its
// content: as if its offset were zero, and with only the clips inside the
// content. Its offset and viewport apply when traversing: paint translates
// the scene and clips to the viewport, hit testing maps the point and checks
// the viewport, summaries map the children's extent and clip it. Random
// access in window coordinates goes through frame.window, which walks up
// the parents (D120: the presented frame and the frame being built only).
// So a scroll moves no descendant, and the frame shares them all.
//
// A layer root is placed in window coordinates, although its parent link
// names its anchor. Walks that map geometry upwards take the space parent
// (spaceParent), which ends there, or convert to the anchor's content
// (toParentSpace) when they go on past it (D3590).

// plainScroller reports whether n is a scroll container whose content is in
// its own content space: neither a List (ADR-096 stage 3) nor a text field,
// which paints its own text at its offset (stage 2).
func (n *node) plainScroller() bool {
	return n.scrollable && n.list == nil && n.kind != kindTextField
}

// contentClip covers every finite content coordinate. Keep the lower
// edges finite so Rect.Intersect sees +Inf, not NaN, at the upper edges.
var contentClip = Rect{-math.MaxFloat32, -math.MaxFloat32, inf, inf}

// childClip returns the clip n's children are placed with, n being placed
// with clip.
func (n *node) childClip(clip Rect) Rect {
	if n.plainScroller() {
		return contentClip
	}
	if n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible || n.kind == kindTextField {
		return clip.Intersect(n.paddingBox())
	}
	return clip
}

// scrollShift returns the translation from n's content space to its own:
// its offset, negated and zoomed, when n is a plain scroll container.
func (n *node) scrollShift() Point {
	if !n.plainScroller() {
		return Point{}
	}
	return Point{-n.zoom * n.scroll.X, -n.zoom * n.scroll.Y}
}

// viewportClip is the region of n's own space a plain scroll container n
// shows its content in: its clip and padding box.
func (n *node) viewportClip() Rect { return n.clip.Intersect(n.paddingBox()) }

// translate returns r moved by d.
func (r Rect) translate(d Point) Rect { return Rect{r.X + d.X, r.Y + d.Y, r.Width, r.Height} }

// add returns p moved by d.
func (p Point) add(d Point) Point { return Point{p.X + d.X, p.Y + d.Y} }

// windowGeom is a node's geometry mapped to window coordinates.
type windowGeom struct {
	// shift maps n's space to the window's: the sum of the plain scroll
	// containers' shifts above n.
	shift Point
	// clip is n's visible region: its clip and the viewports and clips of
	// the plain scroll containers above it.
	clip Rect
}

// windowSpace reports whether n's geometry is in window coordinates
// although its parent link names another node: a layer root, whose parent
// link names its anchor.
func (n *node) windowSpace() bool { return n.layer != nil }

// spaceParent returns the node whose children's space n's geometry is in:
// n's parent, or nil when n is in window coordinates (the root and layer
// roots, whose parent link names their anchor). It and windowSpace are the
// only places that decide where a walk up the coordinate spaces ends
// (D3590).
func (f *frame) spaceParent(n *node) *node {
	if n.windowSpace() {
		return nil
	}
	return f.parent(n)
}

// toParentSpace returns what maps n's space to its parent's children space,
// for walks that go on past a layer root to its anchor: zero for any other
// node, from the window to the anchor's content for a layer root.
func (f *frame) toParentSpace(n *node) Point {
	a := f.parent(n)
	if a == nil || f.spaceParent(n) != nil {
		return Point{}
	}
	s, d := f.window(a).shift, a.scrollShift()
	return Point{-s.X - d.X, -s.Y - d.Y}
}

// window maps n's space to window coordinates. Only the presented frame and
// the frame being built resolve parents (D120); f is one of them.
func (f *frame) window(n *node) windowGeom {
	g := windowGeom{clip: n.clip}
	for p := f.spaceParent(n); p != nil; p = f.spaceParent(p) {
		if p.plainScroller() {
			d := p.scrollShift()
			g.shift = Point{g.shift.X + d.X, g.shift.Y + d.Y}
			if g.clip == contentClip {
				// An unbounded clip stays unbounded under translation.
				g.clip = p.viewportClip()
			} else {
				g.clip = g.clip.translate(d).Intersect(p.viewportClip())
			}
		}
	}
	return g
}

// rect maps r, in the node's space, to window coordinates.
func (g windowGeom) rect(r Rect) Rect { return r.translate(g.shift) }

// point maps p, in the node's space, to window coordinates.
func (g windowGeom) point(p Point) Point { return Point{p.X + g.shift.X, p.Y + g.shift.Y} }

// unmap maps p, in window coordinates, to the node's space.
func (g windowGeom) unmap(p Point) Point { return Point{p.X - g.shift.X, p.Y - g.shift.Y} }

// shows reports whether any of r, in the node's space, is visible.
func (g windowGeom) shows(r Rect) bool { return !g.rect(r).Intersect(g.clip).Empty() }

// visible returns the node's visible region in its own space.
func (g windowGeom) visible() Rect { return g.clip.translate(Point{-g.shift.X, -g.shift.Y}) }

// visible returns n's visible region in n's space: n.clip and the
// viewports and clips of the plain scroll containers above it (see window).
func (f *frame) visible(n *node) Rect { return f.window(n).visible() }

// windowBounds returns n's bounds in window coordinates (see window).
func (f *frame) windowBounds(n *node) Rect { return f.window(n).rect(n.bounds) }

// shiftBelow returns what maps n's space to the children space of its
// ancestor a (nil: the window): the shifts of the plain scroll containers
// above n and below a, added, converted at the layer roots on the way when
// a is past them.
func (f *frame) shiftBelow(n, a *node) Point {
	var d Point
	for c := n; ; {
		p := f.spaceParent(c)
		if p == nil {
			if a == nil {
				return d // c is in window coordinates
			}
			if p = f.parent(c); p == nil {
				return d
			}
			d = d.add(f.toParentSpace(c))
		}
		if p == a {
			return d
		}
		d, c = d.add(p.scrollShift()), p
	}
}
