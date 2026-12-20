package ui

import (
	"container/list"
	"image"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// Canvas returns a Div that draws itself with paint: its background and
// border first, then paint, then its children. Every Div method (style,
// layout, events) works as usual; give it a size, since paint does not
// add any. paint runs whenever the window draws a frame with the element
// visible, so keep it free of side effects. Drawing is clipped to the
// element's bounds.
func Canvas(paint func(p *Painter)) *DivElement { return &DivElement{canvas: paint} }

const (
	// inlineTransformDepth is the inline capacity of Painter's Save/Restore stack
	// before spilling to a heap slice.
	inlineTransformDepth = 8
	// maxTransformDepth bounds Save/Restore nesting so unbalanced or cyclic Save
	// calls cannot grow stackOverflow unboundedly.
	maxTransformDepth = 256
)

type affine2D struct {
	a, b, c, d, tx, ty float64
	invalid            bool
}

// Painter draws on a Canvas element during its paint function. Coordinates
// are logical pixels with the origin at the element's top-left corner (as
// DragEvent.LocalX/LocalY and PointerEvent.LocalX/LocalY). A Painter is
// only valid during the paint call; calls made later do nothing.
//
// FillRect, FillRoundedRect, FillCircle and compliant solid StrokeRect,
// StrokeRoundedRect, StrokeCircle and axis-aligned StrokeLine calls without
// dashes are drawn as rounded rectangles (scene.Quad) when no rotation, skew,
// non-uniform scaling or rotated clip is active, the cheapest primitive;
// otherwise they fall back to affine path rasterization. Paths are rasterized
// on the CPU and cached by content, so frames that redraw the same paths (a
// hover moving a crosshair) do not rasterize them again.
type Painter struct {
	b             *builder
	sc            *scene.Scene
	n             *node
	opacity       float32
	moving        bool // an Animated value read still moves (see FrameClock)
	ctm           affine2D
	stackInline   [inlineTransformDepth]affine2D
	stackOverflow []affine2D
	stackLen      int
	clipPolys     [][]paint.Pt
}

// Path is a vector path for Painter.FillPath, FillPathEvenOdd and StrokePath,
// built with chained calls: NewPath().MoveTo(0, 10).LineTo(20, 0).Close().
// Filling uses the nonzero winding rule by default. A path holding a NaN or
// infinite coordinate is not drawn.
type Path struct{ p paint.Path }

// NewPath returns an empty path.
func NewPath() *Path { return &Path{} }

// MoveTo starts a new subpath at (x, y).
func (p *Path) MoveTo(x, y float32) *Path { p.p.MoveTo(x, y); return p }

// LineTo adds a straight line to (x, y). Without a current point it starts
// a subpath at (x, y).
func (p *Path) LineTo(x, y float32) *Path { p.p.LineTo(x, y); return p }

// QuadTo adds a quadratic Bézier curve to (x, y) with control point
// (cx, cy).
func (p *Path) QuadTo(cx, cy, x, y float32) *Path { p.p.QuadTo(cx, cy, x, y); return p }

// CubicTo adds a cubic Bézier curve to (x, y) with control points
// (c1x, c1y) and (c2x, c2y).
func (p *Path) CubicTo(c1x, c1y, c2x, c2y, x, y float32) *Path {
	p.p.CubicTo(c1x, c1y, c2x, c2y, x, y)
	return p
}

// Arc adds a circular arc around (cx, cy) with radius r from angle start to
// angle end, in radians. Angle 0 points right and angles grow clockwise
// (y points down); end < start draws counterclockwise, and at most one full
// turn is drawn. The arc is joined to the current point by a straight line,
// so MoveTo(cx, cy).Arc(...).Close() is a pie slice.
func (p *Path) Arc(cx, cy, r, start, end float32) *Path { p.p.Arc(cx, cy, r, start, end); return p }

// Close closes the current subpath with a straight line to its start.
func (p *Path) Close() *Path { p.p.Close(); return p }

// LineCap is the shape at the ends of open lines and dashes.
type LineCap uint8

// Line caps.
const (
	CapButt   LineCap = iota // ends exactly at the end point (default)
	CapRound                 // a half disc around the end point
	CapSquare                // extends half the width past the end point
)

// LineJoin is the shape where two segments of a line meet.
type LineJoin uint8

// Line joins.
const (
	// JoinMiter extends the outer edges to a point (default). Corners
	// whose miter would be longer than 4 times the line width are beveled.
	JoinMiter LineJoin = iota
	JoinRound          // a disc around the corner
	JoinBevel          // cuts the corner off straight
)

// ImageFilter selects texel filtering when Painter.DrawImage samples pixels.
type ImageFilter uint8

const (
	// FilterLinear bilinearly interpolates texels (zero-value default) with
	// source-region half-texel clamping to prevent atlas bleeding.
	FilterLinear ImageFilter = iota
	// FilterNearest selects the nearest texel without blending adjacent texels.
	FilterNearest
)

// DrawImageOptions configures Painter.DrawImage.
type DrawImageOptions struct {
	// Source selects the source region in image pixel coordinates. Zero
	// samples the entire image.
	Source Rect
	// Filter selects texel filtering (default FilterLinear).
	Filter ImageFilter
}

// Stroke describes how Painter.Stroke* methods draw outlines and lines.
type Stroke struct {
	// Width in logical pixels; 0 means 1. A negative width draws nothing.
	Width float32
	Cap   LineCap
	Join  LineJoin
	// Dash alternates dash and gap lengths (logical pixels), starting with
	// a dash; an odd count repeats. Nil draws a solid line, as do patterns
	// with negative lengths or a zero total.
	Dash []float32
}

// GradientStop is one color of a gradient (see Stop).
type GradientStop struct {
	Offset float32
	Color  Color
}

// Stop returns a gradient stop: color at offset (0 at the start of the
// gradient line, 1 at its end).
func Stop(offset float32, color Color) GradientStop { return GradientStop{offset, color} }

// Brush is a paint fill or stroke source for Painter: Color or Gradient.
// A nil Brush or typed nil pointer draws nothing.
type Brush interface {
	brush()
}

func (Color) brush()    {}
func (Gradient) brush() {}

// Gradient is a linear or radial gradient for Painter.Fill* and
// Painter.Stroke*. Create it with LinearGradient or RadialGradient.
type Gradient struct {
	x0, y0, x1, y1 float32
	cx, cy, radius float32
	radial         bool
	stops          []GradientStop
}

// LinearGradient returns a gradient along the line from (x0, y0) to
// (x1, y1) (element coordinates, like the path it fills). Colors blend
// between the stops (premultiplied, so fading to a transparent color has no
// dark fringe) and the end colors extend beyond them.
func LinearGradient(x0, y0, x1, y1 float32, stops ...GradientStop) Gradient {
	return Gradient{x0: x0, y0: y0, x1: x1, y1: y1, stops: stops}
}

// RadialGradient returns a gradient radiating from center (cx, cy) to radius
// (element coordinates, like the path it fills). Colors blend premultiplied
// from offset 0 at the center to offset 1 at radius, extending end colors
// beyond them. A non-positive or non-finite radius draws nothing.
func RadialGradient(cx, cy, radius float32, stops ...GradientStop) Gradient {
	return Gradient{cx: cx, cy: cy, radius: radius, radial: true, stops: stops}
}

// TextBaseline says which part of the text Painter.DrawText puts at y.
type TextBaseline uint8

// Text baselines.
const (
	BaselineAlphabetic TextBaseline = iota // the first line's baseline (default)
	BaselineTop                            // the top of the first line box
	BaselineMiddle                         // the middle of the text
	BaselineBottom                         // the bottom of the last line box
)

// TextStyle styles Painter.DrawText and Cx.MeasureText. Zero values inherit
// from the canvas element (or Theme for Cx.MeasureText): Role selects a
// semantic typographic role (overridden per field by finite positive Size and
// Bold), Size its font size, Color its text color, Family its font family.
type TextStyle struct {
	Role   TextRole
	Size   float32
	Color  Color
	Bold   bool
	Mono   bool
	Family FontFamily
	// Align places the text horizontally at x: Start (default) begins at
	// x, Center centers on x, End ends at x.
	Align    Align
	Baseline TextBaseline
}

// live reports whether the Painter is inside its paint call.
func (p *Painter) live() bool { return p != nil && p.b != nil }

// ready reports whether the Painter is live and has a valid transform state.
func (p *Painter) ready() bool { return p.live() && !p.ctm.invalid }

func finite64(vs ...float64) bool {
	for _, v := range vs {
		if v != v || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// Save pushes the current 2D transform state onto the transform stack.
// Nesting beyond maxTransformDepth keeps tracking depth for balanced Restore
// calls without growing the backing slice.
func (p *Painter) Save() {
	if !p.live() {
		return
	}
	if p.stackLen < len(p.stackInline) {
		p.stackInline[p.stackLen] = p.ctm
		p.stackLen++
		return
	}
	if p.stackLen >= maxTransformDepth {
		if p.stackLen < math.MaxInt {
			p.stackLen++
		}
		return
	}
	p.stackOverflow = append(p.stackOverflow, p.ctm)
	p.stackLen++
}

// Restore pops the most recently saved 2D transform state. Calling Restore
// when the stack is empty is a safe no-op.
func (p *Painter) Restore() {
	if !p.live() || p.stackLen == 0 {
		return
	}
	p.stackLen--
	if p.stackLen < len(p.stackInline) {
		p.ctm = p.stackInline[p.stackLen]
		return
	}
	if p.stackLen >= maxTransformDepth {
		return
	}
	idx := p.stackLen - len(p.stackInline)
	p.ctm = p.stackOverflow[idx]
	p.stackOverflow = p.stackOverflow[:idx]
}

func (p *Painter) mulAffine(a2, b2, c2, d2, tx2, ty2 float64) {
	m := &p.ctm
	if m.invalid {
		return
	}
	na := m.a*a2 + m.b*c2
	nb := m.a*b2 + m.b*d2
	nc := m.c*a2 + m.d*c2
	nd := m.c*b2 + m.d*d2
	ntx := m.a*tx2 + m.b*ty2 + m.tx
	nty := m.c*tx2 + m.d*ty2 + m.ty
	if !finite64(na, nb, nc, nd, ntx, nty) {
		m.invalid = true
		return
	}
	m.a, m.b, m.c, m.d, m.tx, m.ty = na, nb, nc, nd, ntx, nty
}

// Translate moves the origin of subsequent drawings by (dx, dy) in the
// current coordinate system. Non-finite arguments mark the current transform
// invalid until Restore.
func (p *Painter) Translate(dx, dy float32) {
	if !p.live() {
		return
	}
	if !allFinite(dx, dy) {
		p.ctm.invalid = true
		return
	}
	p.mulAffine(1, 0, 0, 1, float64(dx), float64(dy))
}

// Scale scales subsequent drawings by (sx, sy) around the current origin.
// Non-finite arguments mark the current transform invalid until Restore.
func (p *Painter) Scale(sx, sy float32) {
	if !p.live() {
		return
	}
	if !allFinite(sx, sy) {
		p.ctm.invalid = true
		return
	}
	p.mulAffine(float64(sx), 0, 0, float64(sy), 0, 0)
}

// Rotate rotates subsequent drawings clockwise (with y pointing down) by
// radians around the current origin. Non-finite arguments mark the current
// transform invalid until Restore.
func (p *Painter) Rotate(radians float32) {
	if !p.live() {
		return
	}
	if !allFinite(radians) {
		p.ctm.invalid = true
		return
	}
	sn, cs := math.Sincos(float64(radians))
	p.mulAffine(cs, -sn, sn, cs, 0, 0)
}

func (p *Painter) ctmUniformScale() (scale, tx, ty float64, ok bool) {
	m := p.ctm
	if !m.invalid && m.b == 0 && m.c == 0 && m.a == m.d && m.a > 0 {
		return m.a, m.tx, m.ty, true
	}
	return 0, 0, 0, false
}

func (p *Painter) canUseQuad() bool {
	if len(p.clipPolys) > 0 {
		return false
	}
	_, _, _, ok := p.ctmUniformScale()
	return ok
}

// Size returns the element's size in logical pixels (its border box),
// unscaled by ContentTransforms around it: the Painter draws in its layout
// units.
func (p *Painter) Size() (w, h float32) {
	if !p.live() {
		return 0, 0
	}
	s := p.n.localSize(p.b.scale)
	return s.Width, s.Height
}

// phys converts an element rectangle to physical window pixels.
func (p *Painter) phys(x, y, w, h float32) scene.Rect {
	o, k := p.n.bounds, p.n.zoom
	return p.b.phys(Rect{o.X + k*x, o.Y + k*y, k * w, k * h})
}

func allFinite(vs ...float32) bool {
	for _, v := range vs {
		if v != v || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

const (
	ellipseKappa        = 4.0 * (math.Sqrt2 - 1.0) / 3.0
	maxSafeQuadCoord    = 1 << 20
	maxSafeCircleRadius = 1 << 22
	maxSafeCircleCenter = 1 << 23
)

// addQuad draws an axis-aligned rounded rectangle, circle, or uniform stroke
// border anchored at logical element coordinates (ox, oy) padded outward by
// (padX, padY) after applying the uniform positive CTM.
func (p *Painter) addQuad(ox, oy, ow, oh, padX, padY, orad, bw float64, fill, border Color) bool {
	cs, tx, ty, ok := p.ctmUniformScale()
	if !ok || !finite64(ox, oy, ow, oh, padX, padY, orad, bw) || !(ow > 0 && oh > 0) || padX < 0 || padY < 0 || bw < 0 {
		return false
	}
	ax, ay := ox*cs+tx, oy*cs+ty
	cxLog, cyLog := ax+(ow*0.5-padX)*cs, ay+(oh*0.5-padY)*cs
	ox, oy = ax-padX*cs, ay-padY*cs
	ow, oh, orad, bw = ow*cs, oh*cs, orad*cs, bw*cs
	if !finite64(ox, oy, ow, oh, cxLog, cyLog, orad, bw) || !(ow > 0 && oh > 0) {
		return false
	}
	// Clamp radius against half-extents in logical space before converting to
	// float32 physical pixels so a huge radius (e.g. MaxFloat32) does not
	// overflow to +Inf when scaled.
	orad = max(0, min(orad, ow/2, oh/2))
	fx, fy, fw, fh, fr, fbw := float32(ox), float32(oy), float32(ow), float32(oh), float32(orad), float32(bw)
	if !allFinite(fx, fy, fw, fh, fr, fbw) || !(fw > 0 && fh > 0) {
		return false
	}
	bounds := p.phys(fx, fy, fw, fh)
	scaleZoom := p.b.scale * p.n.zoom
	rad, physBW := max(0, min(fr, fw/2, fh/2))*scaleZoom, fbw*scaleZoom
	if fw == fh && orad == ow/2 {
		rad = bounds.W * 0.5
	}
	if !allFinite(bounds.X, bounds.Y, bounds.W, bounds.H, rad, physBW) || !(bounds.W > 0 && bounds.H > 0) || (bw > 0 && !(physBW > 0)) {
		return false
	}
	xf := p.sc.Transform()
	tb, tRad, tBW := bounds, rad, physBW
	xfs, xfx, xfy := 1.0, 0.0, 0.0
	if xf != scene.Identity {
		tb = xf.Rect(bounds)
		tRad, tBW = rad*xf.Scale, physBW*xf.Scale
		xfs, xfx, xfy = float64(xf.Scale), float64(xf.X), float64(xf.Y)
		if !allFinite(tb.X, tb.Y, tb.W, tb.H, tRad, tBW) || !(tb.W > 0 && tb.H > 0) || (bw > 0 && !(tBW > 0)) {
			return false
		}
	}
	s, k := float64(p.b.scale), float64(p.n.zoom)
	sk := s * k * xfs
	ex0 := (float64(p.n.bounds.X)+k*ox)*s*xfs + xfx
	ey0 := (float64(p.n.bounds.Y)+k*oy)*s*xfs + xfy
	ex1, ey1 := ex0+ow*sk, ey0+oh*sk
	if !finite64(ex0, ey0, ex1, ey1) || !allFinite(tb.X+tb.W, tb.Y+tb.H) {
		return false
	}
	if tb.W == tb.H && tRad == tb.W*0.5 && tRad > 0 {
		// True circles share an analytic circle distance shader using params.zw;
		// keep centerline radius <= 1<<22, center <= 1<<23, and <0.25px float32 error.
		cxPhys := (float64(p.n.bounds.X)+k*cxLog)*s*xfs + xfx
		cyPhys := (float64(p.n.bounds.Y)+k*cyLog)*s*xfs + xfy
		oradPhys, bwPhys := orad*sk, bw*sk
		if !finite64(cxPhys, cyPhys, oradPhys, bwPhys) ||
			!(oradPhys-bwPhys*0.5 <= maxSafeCircleRadius && oradPhys <= maxSafeCircleCenter) ||
			math.Abs(cxPhys) > maxSafeCircleCenter || math.Abs(cyPhys) > maxSafeCircleCenter ||
			math.Abs(float64(float32(float64(tb.X)+float64(tb.W)*0.5))-cxPhys) >= 0.25 ||
			math.Abs(float64(float32(float64(tb.Y)+float64(tb.H)*0.5))-cyPhys) >= 0.25 ||
			math.Abs(float64(tRad)-oradPhys) >= 0.25 ||
			(bwPhys > 0 && math.Abs(float64(tBW)-bwPhys) >= 0.25) {
			return false
		}
	} else if math.Abs(float64(tb.X)) > maxSafeQuadCoord || math.Abs(float64(tb.Y)) > maxSafeQuadCoord ||
		float64(tb.W) > maxSafeQuadCoord || float64(tb.H) > maxSafeQuadCoord ||
		math.Abs(float64(tb.X+tb.W)) > maxSafeQuadCoord || math.Abs(float64(tb.Y+tb.H)) > maxSafeQuadCoord {
		return false
	}
	if math.Abs(float64(tb.X)-ex0) >= 0.5 || math.Abs(float64(tb.Y)-ey0) >= 0.5 ||
		math.Abs(float64(tb.X+tb.W)-ex1) >= 0.5 || math.Abs(float64(tb.Y+tb.H)-ey1) >= 0.5 {
		return false
	}
	physClip := p.sc.CurrentClip()
	if xf != scene.Identity {
		p.sc.SetTransform(scene.Identity)
		physClip = p.sc.CurrentClip()
		p.sc.SetTransform(xf)
	}
	exactIntersects := !physClip.Empty() &&
		ex1 > float64(physClip.X) && ex0 < float64(physClip.X)+float64(physClip.W) &&
		ey1 > float64(physClip.Y) && ey0 < float64(physClip.Y)+float64(physClip.H)
	if exactIntersects != !tb.Intersect(physClip).Empty() {
		return false
	}
	p.sc.AddQuad(scene.Quad{
		Bounds:      bounds,
		Fill:        toSceneColor(fill, p.opacity),
		BorderColor: toSceneColor(border, p.opacity),
		BorderWidth: physBW,
		Radii:       scene.UniformRadii(rad),
	})
	return true
}

func effectiveStrokeWidth(w float32) (float32, bool) {
	if !allFinite(w) || w < 0 {
		return 0, false
	}
	if w == 0 {
		return 1, true
	}
	return w, true
}

func rectPath(x, y, w, h float32) *Path {
	return NewPath().MoveTo(x, y).LineTo(x+w, y).LineTo(x+w, y+h).LineTo(x, y+h).Close()
}

func clampCornerRadius(w, h, r float32, scale float64) (float32, float64) {
	r64 := min(float64(r), float64(w)*0.5, float64(h)*0.5)
	if !(r64 > 0 && r64*scale > 1e-6) {
		return 0, 0
	}
	return float32(r64), r64
}

func roundedRectPath(x, y, w, h, rr float32) *Path {
	r64 := min(float64(rr), float64(w)*0.5, float64(h)*0.5)
	if !(r64 > 0) {
		return rectPath(x, y, w, h)
	}
	k := r64 * ellipseKappa
	cx1, cy1 := max(r64, float64(w)-r64), max(r64, float64(h)-r64)
	l0, lx1, ly1 := float32(r64), float32(cx1), float32(cy1)
	k0, kx1, ky1 := float32(r64-k), float32(cx1+k), float32(cy1+k)
	tl := l0 > 0 && k0 > 0 && k0 < l0
	rxOK := lx1 < w && kx1 > lx1 && kx1 < w
	byOK := ly1 < h && ky1 > ly1 && ky1 < h
	tr, br, bl := tl && rxOK, rxOK && byOK, tl && byOK
	if !tl && !br {
		return rectPath(x, y, w, h)
	}
	sx := float32(0)
	if tl {
		sx = l0
	}
	px, py := sx, float32(0)
	p := NewPath().MoveTo(x+sx, y)
	corner := func(ok bool, ax, ay, c1x, c1y, c2x, c2y, bx, by, vx, vy float32, last bool) {
		ix, iy := vx, vy
		if ok {
			ix, iy = ax, ay
		}
		if (ix != px || iy != py) && (!last || ok) {
			p.LineTo(x+ix, y+iy)
		}
		if ok {
			p.CubicTo(x+c1x, y+c1y, x+c2x, y+c2y, x+bx, y+by)
			px, py = bx, by
		} else {
			px, py = vx, vy
		}
	}
	corner(tr, lx1, 0, kx1, 0, w, k0, w, l0, w, 0, false)
	corner(br, w, ly1, w, ky1, kx1, h, lx1, h, w, h, false)
	corner(bl, l0, h, k0, h, 0, ky1, 0, ly1, 0, h, false)
	corner(tl, 0, l0, 0, k0, k0, 0, l0, 0, 0, 0, true)
	return p.Close()
}

func circlePath(cx, cy, r float32) *Path {
	return NewPath().Arc(cx, cy, r, 0, 2*math.Pi).Close()
}

func ellipsePath(cx, cy, rx, ry float32) *Path {
	kx := float32(float64(rx) * ellipseKappa)
	ky := float32(float64(ry) * ellipseKappa)
	return NewPath().
		MoveTo(cx+rx, cy).
		CubicTo(cx+rx, cy+ky, cx+kx, cy+ry, cx, cy+ry).
		CubicTo(cx-kx, cy+ry, cx-rx, cy+ky, cx-rx, cy).
		CubicTo(cx-rx, cy-ky, cx-kx, cy-ry, cx, cy-ry).
		CubicTo(cx+kx, cy-ry, cx+rx, cy-ky, cx+rx, cy).
		Close()
}

// FillRect fills the rectangle (x, y, w, h) with brush.
func (p *Painter) FillRect(x, y, w, h float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillRectColor(x, y, w, h, b)
	case *Color:
		if b != nil {
			p.fillRectColor(x, y, w, h, *b)
		}
	case Gradient:
		p.fillRectGradient(x, y, w, h, b)
	case *Gradient:
		if b != nil {
			p.fillRectGradient(x, y, w, h, *b)
		}
	}
}

func (p *Painter) fillRectColor(x, y, w, h float32, c Color) {
	if !p.ready() || !allFinite(x, y, w, h) || !(w > 0 && h > 0) || !(c.A > 0) {
		return
	}
	if p.canUseQuad() && p.addQuad(float64(x), float64(y), float64(w), float64(h), 0, 0, 0, 0, c, Color{}) {
		return
	}
	p.fillColor(rectPath(0, 0, w, h), c, paint.FillNonZero, float64(x), float64(y))
}

func (p *Painter) fillRectGradient(x, y, w, h float32, g Gradient) {
	if !p.ready() || !allFinite(x, y, w, h) || !(w > 0 && h > 0) {
		return
	}
	p.fillGradient(rectPath(0, 0, w, h), g, paint.FillNonZero, float64(x), float64(y))
}

// FillRoundedRect fills the rectangle (x, y, w, h) with corner radius r using
// brush. Finite radii <= 0 fall back to a sharp-cornered rectangle.
func (p *Painter) FillRoundedRect(x, y, w, h, r float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillRoundedRectColor(x, y, w, h, r, b)
	case *Color:
		if b != nil {
			p.fillRoundedRectColor(x, y, w, h, r, *b)
		}
	case Gradient:
		p.fillRoundedRectGradient(x, y, w, h, r, b)
	case *Gradient:
		if b != nil {
			p.fillRoundedRectGradient(x, y, w, h, r, *b)
		}
	}
}

func (p *Painter) fillRoundedRectColor(x, y, w, h, r float32, c Color) {
	if !p.ready() || !allFinite(x, y, w, h, r) || !(w > 0 && h > 0) || !(c.A > 0) {
		return
	}
	r, r64 := clampCornerRadius(w, h, r, p.transform().MaxScale())
	if p.canUseQuad() && p.addQuad(float64(x), float64(y), float64(w), float64(h), 0, 0, r64, 0, c, Color{}) {
		return
	}
	p.fillColor(roundedRectPath(0, 0, w, h, r), c, paint.FillNonZero, float64(x), float64(y))
}

func (p *Painter) fillRoundedRectGradient(x, y, w, h, r float32, g Gradient) {
	if !p.ready() || !allFinite(x, y, w, h, r) || !(w > 0 && h > 0) {
		return
	}
	r, _ = clampCornerRadius(w, h, r, p.transform().MaxScale())
	p.fillGradient(roundedRectPath(0, 0, w, h, r), g, paint.FillNonZero, float64(x), float64(y))
}

// FillCircle fills a disc of radius r around (cx, cy) with brush.
func (p *Painter) FillCircle(cx, cy, r float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillCircleColor(cx, cy, r, b)
	case *Color:
		if b != nil {
			p.fillCircleColor(cx, cy, r, *b)
		}
	case Gradient:
		p.fillCircleGradient(cx, cy, r, b)
	case *Gradient:
		if b != nil {
			p.fillCircleGradient(cx, cy, r, *b)
		}
	}
}

func (p *Painter) fillCircleColor(cx, cy, r float32, c Color) {
	if !p.ready() || !allFinite(cx, cy, r) || !(r > 0) || !(c.A > 0) {
		return
	}
	if p.canUseQuad() && p.addQuad(float64(cx), float64(cy), 2*float64(r), 2*float64(r), float64(r), float64(r), float64(r), 0, c, Color{}) {
		return
	}
	p.fillColor(circlePath(0, 0, r), c, paint.FillNonZero, float64(cx), float64(cy))
}

func (p *Painter) fillCircleGradient(cx, cy, r float32, g Gradient) {
	if !p.ready() || !allFinite(cx, cy, r) || !(r > 0) {
		return
	}
	p.fillGradient(circlePath(0, 0, r), g, paint.FillNonZero, float64(cx), float64(cy))
}

// FillEllipse fills an ellipse centered at (cx, cy) with radii (rx, ry) using
// brush. When rx == ry it shares the circle fast path.
func (p *Painter) FillEllipse(cx, cy, rx, ry float32, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillEllipseColor(cx, cy, rx, ry, b)
	case *Color:
		if b != nil {
			p.fillEllipseColor(cx, cy, rx, ry, *b)
		}
	case Gradient:
		p.fillEllipseGradient(cx, cy, rx, ry, b)
	case *Gradient:
		if b != nil {
			p.fillEllipseGradient(cx, cy, rx, ry, *b)
		}
	}
}

func (p *Painter) fillEllipseColor(cx, cy, rx, ry float32, c Color) {
	if !p.ready() || !allFinite(cx, cy, rx, ry) || !(rx > 0 && ry > 0) || !(c.A > 0) {
		return
	}
	if rx == ry {
		p.fillCircleColor(cx, cy, rx, c)
		return
	}
	p.fillColor(ellipsePath(0, 0, rx, ry), c, paint.FillNonZero, float64(cx), float64(cy))
}

func (p *Painter) fillEllipseGradient(cx, cy, rx, ry float32, g Gradient) {
	if !p.ready() || !allFinite(cx, cy, rx, ry) || !(rx > 0 && ry > 0) {
		return
	}
	if rx == ry {
		p.fillCircleGradient(cx, cy, rx, g)
		return
	}
	p.fillGradient(ellipsePath(0, 0, rx, ry), g, paint.FillNonZero, float64(cx), float64(cy))
}

// FillPath fills path with brush using the nonzero winding rule.
func (p *Painter) FillPath(path *Path, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillColor(path, b, paint.FillNonZero, 0, 0)
	case *Color:
		if b != nil {
			p.fillColor(path, *b, paint.FillNonZero, 0, 0)
		}
	case Gradient:
		p.fillGradient(path, b, paint.FillNonZero, 0, 0)
	case *Gradient:
		if b != nil {
			p.fillGradient(path, *b, paint.FillNonZero, 0, 0)
		}
	}
}

// FillPathEvenOdd fills path with brush using the even-odd winding rule.
func (p *Painter) FillPathEvenOdd(path *Path, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.fillColor(path, b, paint.FillEvenOdd, 0, 0)
	case *Color:
		if b != nil {
			p.fillColor(path, *b, paint.FillEvenOdd, 0, 0)
		}
	case Gradient:
		p.fillGradient(path, b, paint.FillEvenOdd, 0, 0)
	case *Gradient:
		if b != nil {
			p.fillGradient(path, *b, paint.FillEvenOdd, 0, 0)
		}
	}
}

func (p *Painter) addStrokeQuadBox(ox, oy, anchorPad, rw, rh, r64 float64, s Stroke, w float32, c Color) bool {
	if len(s.Dash) != 0 || len(p.clipPolys) != 0 {
		return false
	}
	cs, _, _, ok := p.ctmUniformScale()
	if !ok {
		return false
	}
	fw := float64(w)
	physScale := cs * float64(p.b.scale) * float64(p.n.zoom) * float64(p.sc.Transform().Scale)
	inner := (min(rw, rh) - fw) * physScale
	if inner > 0 && inner < 1 {
		return false
	}
	hw := fw * 0.5
	orad := r64 + hw
	if r64 == 0 && s.Join != JoinRound {
		orad = 0
	}
	pad := anchorPad + hw
	if inner <= 0 {
		return p.addQuad(ox, oy, rw+fw, rh+fw, pad, pad, orad, 0, c, Color{})
	}
	return p.addQuad(ox, oy, rw+fw, rh+fw, pad, pad, orad, fw, Color{}, c)
}

func (p *Painter) collapsedClosedOvalOuterRadius(rx, ry, w float32, s Stroke, t paint.Transform) (float32, bool) {
	dashSum := 0.0
	for _, d := range s.Dash {
		v := float64(d)
		if !(v >= 0) || math.IsInf(v, 0) {
			dashSum = 0
			break
		}
		dashSum += v
	}
	maxR := max(float64(rx), float64(ry))
	if dashSum > 0 || !t.Finite() || !(float64(w) >= 2*maxR) {
		return 0, false
	}
	diam := 2 * maxR * t.MaxScale()
	outerR := float32(maxR + float64(w)*0.5)
	if !(diam <= 1e-6) || !allFinite(outerR) || !(outerR > 0) {
		return 0, false
	}
	return outerR, true
}

// StrokeRect strokes the outline of rectangle (x, y, w, h) centered on its
// edges using stroke and brush.
func (p *Painter) StrokeRect(x, y, w, h float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeRectColor(x, y, w, h, stroke, b)
	case *Color:
		if b != nil {
			p.strokeRectColor(x, y, w, h, stroke, *b)
		}
	case Gradient:
		p.strokeRectGradient(x, y, w, h, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeRectGradient(x, y, w, h, stroke, *b)
		}
	}
}

func (p *Painter) strokeRectColor(x, y, rw, rh float32, s Stroke, c Color) {
	if !p.ready() || !allFinite(x, y, rw, rh) || !(rw > 0 && rh > 0) || !(c.A > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if (s.Join == JoinMiter || s.Join == JoinRound) && p.addStrokeQuadBox(float64(x), float64(y), 0, float64(rw), float64(rh), 0, s, w, c) {
		return
	}
	p.strokePathColor(rectPath(0, 0, rw, rh), s, c, float64(x), float64(y))
}

func (p *Painter) strokeRectGradient(x, y, rw, rh float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite(x, y, rw, rh) || !(rw > 0 && rh > 0) {
		return
	}
	if _, ok := effectiveStrokeWidth(s.Width); !ok {
		return
	}
	p.strokePathGradient(rectPath(0, 0, rw, rh), s, g, float64(x), float64(y))
}

// StrokeRoundedRect strokes the outline of rounded rectangle (x, y, w, h, r)
// centered on its edges using stroke and brush. Finite radii <= 0 fall back
// to StrokeRect semantics.
func (p *Painter) StrokeRoundedRect(x, y, w, h, r float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeRoundedRectColor(x, y, w, h, r, stroke, b)
	case *Color:
		if b != nil {
			p.strokeRoundedRectColor(x, y, w, h, r, stroke, *b)
		}
	case Gradient:
		p.strokeRoundedRectGradient(x, y, w, h, r, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeRoundedRectGradient(x, y, w, h, r, stroke, *b)
		}
	}
}

func (p *Painter) strokeRoundedRectColor(x, y, rw, rh, r float32, s Stroke, c Color) {
	if !p.ready() || !allFinite(x, y, rw, rh, r) || !(rw > 0 && rh > 0) || !(c.A > 0) {
		return
	}
	r, r64 := clampCornerRadius(rw, rh, r, p.transform().MaxScale())
	if !(r64 > 0) {
		p.strokeRectColor(x, y, rw, rh, s, c)
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if p.addStrokeQuadBox(float64(x), float64(y), 0, float64(rw), float64(rh), r64, s, w, c) {
		return
	}
	s.Join = JoinRound
	p.strokePathColor(roundedRectPath(0, 0, rw, rh, r), s, c, float64(x), float64(y))
}

func (p *Painter) strokeRoundedRectGradient(x, y, rw, rh, r float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite(x, y, rw, rh, r) || !(rw > 0 && rh > 0) {
		return
	}
	if _, ok := effectiveStrokeWidth(s.Width); !ok {
		return
	}
	if r, _ = clampCornerRadius(rw, rh, r, p.transform().MaxScale()); r > 0 {
		s.Join = JoinRound
	}
	p.strokePathGradient(roundedRectPath(0, 0, rw, rh, r), s, g, float64(x), float64(y))
}

// StrokeCircle strokes a circle centered at (cx, cy) with radius r using
// stroke and brush.
func (p *Painter) StrokeCircle(cx, cy, r float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeEllipseColor(cx, cy, r, r, stroke, b)
	case *Color:
		if b != nil {
			p.strokeEllipseColor(cx, cy, r, r, stroke, *b)
		}
	case Gradient:
		p.strokeEllipseGradient(cx, cy, r, r, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeEllipseGradient(cx, cy, r, r, stroke, *b)
		}
	}
}

// StrokeEllipse strokes an ellipse centered at (cx, cy) with radii (rx, ry)
// using stroke and brush. When rx == ry it shares the circle fast path.
func (p *Painter) StrokeEllipse(cx, cy, rx, ry float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeEllipseColor(cx, cy, rx, ry, stroke, b)
	case *Color:
		if b != nil {
			p.strokeEllipseColor(cx, cy, rx, ry, stroke, *b)
		}
	case Gradient:
		p.strokeEllipseGradient(cx, cy, rx, ry, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeEllipseGradient(cx, cy, rx, ry, stroke, *b)
		}
	}
}

func ovalPath(rx, ry float32) *Path {
	if rx == ry {
		return circlePath(0, 0, rx)
	}
	return ellipsePath(0, 0, rx, ry)
}

func (p *Painter) strokeEllipseColor(cx, cy, rx, ry float32, s Stroke, c Color) {
	if !p.ready() || !allFinite(cx, cy, rx, ry) || !(rx > 0 && ry > 0) || !(c.A > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if rx == ry && p.addStrokeQuadBox(float64(cx), float64(cy), float64(rx), 2*float64(rx), 2*float64(rx), float64(rx), s, w, c) {
		return
	}
	if outerR, ok := p.collapsedClosedOvalOuterRadius(rx, ry, w, s, p.transform()); ok {
		p.fillColor(circlePath(0, 0, outerR), c, paint.FillNonZero, float64(cx), float64(cy))
		return
	}
	s.Join = JoinRound
	p.strokePathColor(ovalPath(rx, ry), s, c, float64(cx), float64(cy))
}

func (p *Painter) strokeEllipseGradient(cx, cy, rx, ry float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite(cx, cy, rx, ry) || !(rx > 0 && ry > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if outerR, ok := p.collapsedClosedOvalOuterRadius(rx, ry, w, s, p.transform()); ok {
		p.fillGradient(circlePath(0, 0, outerR), g, paint.FillNonZero, float64(cx), float64(cy))
		return
	}
	s.Join = JoinRound
	p.strokePathGradient(ovalPath(rx, ry), s, g, float64(cx), float64(cy))
}

// StrokeLine draws a line from (x0, y0) to (x1, y1) with stroke and brush.
// Non-zero-length axis-aligned solid lines with a Color brush under a
// non-rotated uniform transform are drawn as scene.Quad; others fall back to
// StrokePath.
func (p *Painter) StrokeLine(x0, y0, x1, y1 float32, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokeLineColor(x0, y0, x1, y1, stroke, b)
	case *Color:
		if b != nil {
			p.strokeLineColor(x0, y0, x1, y1, stroke, *b)
		}
	case Gradient:
		p.strokeLineGradient(x0, y0, x1, y1, stroke, b)
	case *Gradient:
		if b != nil {
			p.strokeLineGradient(x0, y0, x1, y1, stroke, *b)
		}
	}
}

func (p *Painter) strokeLineColor(x0, y0, x1, y1 float32, s Stroke, c Color) {
	if !p.ready() || !allFinite(x0, y0, x1, y1) || !(c.A > 0) {
		return
	}
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok {
		return
	}
	if p.canUseQuad() && len(s.Dash) == 0 && (x0 == x1 || y0 == y1) && !(x0 == x1 && y0 == y1) {
		fw := float64(w)
		hw := fw * 0.5
		ext, r := 0.0, 0.0 // butt
		switch s.Cap {
		case CapSquare:
			ext = hw
		case CapRound:
			ext, r = hw, hw
		}
		var quadOK bool
		if x0 == x1 {
			top := min(float64(y0), float64(y1))
			quadOK = p.addQuad(float64(x0), top, fw, math.Abs(float64(y1)-float64(y0))+2*ext, hw, ext, r, 0, c, Color{})
		} else {
			left := min(float64(x0), float64(x1))
			quadOK = p.addQuad(left, float64(y0), math.Abs(float64(x1)-float64(x0))+2*ext, fw, ext, hw, r, 0, c, Color{})
		}
		if quadOK {
			return
		}
	}
	p.strokePathColor(NewPath().MoveTo(x0, y0).LineTo(x1, y1), s, c, 0, 0)
}

func (p *Painter) strokeLineGradient(x0, y0, x1, y1 float32, s Stroke, g Gradient) {
	if !p.ready() || !allFinite(x0, y0, x1, y1) {
		return
	}
	if _, ok := effectiveStrokeWidth(s.Width); !ok {
		return
	}
	p.strokePathGradient(NewPath().MoveTo(x0, y0).LineTo(x1, y1), s, g, 0, 0)
}

// StrokePath strokes the outline of path with stroke and brush.
func (p *Painter) StrokePath(path *Path, stroke Stroke, brush Brush) {
	switch b := brush.(type) {
	case Color:
		p.strokePathColor(path, stroke, b, 0, 0)
	case *Color:
		if b != nil {
			p.strokePathColor(path, stroke, *b, 0, 0)
		}
	case Gradient:
		p.strokePathGradient(path, stroke, b, 0, 0)
	case *Gradient:
		if b != nil {
			p.strokePathGradient(path, stroke, *b, 0, 0)
		}
	}
}

func (p *Painter) fillColor(path *Path, c Color, rule paint.FillRule, ox, oy float64) {
	if path == nil {
		return
	}
	p.fillRawColor(&path.p, 0, c, rule, ox, oy)
}

func (p *Painter) fillRawColor(raw *paint.Path, pathID uint64, c Color, rule paint.FillRule, ox, oy float64) {
	if !p.ready() || raw == nil || !(c.A > 0) {
		return
	}
	p.draw(&paint.Operation{
		Path:      raw,
		Transform: p.transformAt(ox, oy),
		FillRule:  rule,
		Paint:     paint.Paint{Color: toSceneColor(c, 1)},
		Tolerance: flattenTolerance,
		PathID:    pathID,
	})
}

func (p *Painter) makePaintGradient(g Gradient, t paint.Transform) (*paint.Gradient, bool) {
	if len(g.stops) == 0 || !t.Finite() {
		return nil, false
	}
	var pg *paint.Gradient
	a, b, sc, d, _, _ := t.Matrix()
	if g.radial {
		if !allFinite(g.cx, g.cy, g.radius) || !(g.radius > 0) {
			return nil, false
		}
		c := t.Apply(float64(g.cx), float64(g.cy))
		pg = &paint.Gradient{
			X0:        c.X,
			Y0:        c.Y,
			Radius:    float64(g.radius),
			Radial:    true,
			HasMatrix: true,
			A:         a, B: b, C: sc, D: d,
		}
	} else {
		if !allFinite(g.x0, g.y0, g.x1, g.y1) {
			return nil, false
		}
		p0 := t.Apply(float64(g.x0), float64(g.y0))
		p1 := t.Apply(float64(g.x1), float64(g.y1))
		pg = &paint.Gradient{
			X0: p0.X, Y0: p0.Y, X1: p1.X, Y1: p1.Y,
			UX: float64(g.x1) - float64(g.x0), UY: float64(g.y1) - float64(g.y0),
			HasMatrix: true, HasUserDir: true,
			A: a, B: b, C: sc, D: d,
		}
	}
	pg.Stops = make([]paint.Stop, len(g.stops))
	for i, s := range g.stops {
		pg.Stops[i] = paint.Stop{Offset: float64(s.Offset), Color: toSceneColor(s.Color, 1)}
	}
	return pg, true
}

func (p *Painter) fillGradient(path *Path, g Gradient, rule paint.FillRule, ox, oy float64) {
	if path == nil {
		return
	}
	p.fillRawGradient(&path.p, 0, g, rule, ox, oy)
}

func (p *Painter) fillRawGradient(raw *paint.Path, pathID uint64, g Gradient, rule paint.FillRule, ox, oy float64) {
	if !p.ready() || raw == nil {
		return
	}
	t := p.transform()
	pg, ok := p.makePaintGradient(g, t)
	if !ok {
		return
	}
	p.draw(&paint.Operation{
		Path:      raw,
		Transform: p.transformAt(ox, oy),
		FillRule:  rule,
		Paint:     paint.Paint{Gradient: pg},
		Tolerance: flattenTolerance,
		PathID:    pathID,
	})
}

func (p *Painter) strokeSpaceScale(s Stroke, t paint.Transform) (float64, bool) {
	// A zero-length square cap has no segment tangent. Rotate its local
	// axes with the outline instead of drawing a device-aligned square.
	rotateCaps := s.Cap == CapSquare && (p.ctm.b != 0 || p.ctm.c != 0)
	if simScale, ok := t.IsConformal(); ok && !rotateCaps {
		return simScale, false
	}
	return 0, true
}

func (p *Painter) makePaintStroke(s Stroke, t paint.Transform) (paint.StrokeStyle, bool, bool) {
	w, ok := effectiveStrokeWidth(s.Width)
	if !ok || !t.Finite() {
		return paint.StrokeStyle{}, false, false
	}
	simScale, inUser := p.strokeSpaceScale(s, t)
	scale := 1.0
	if !inUser {
		scale = simScale
	}
	st := paint.StrokeStyle{Width: float64(w) * scale, Cap: paint.Cap(s.Cap), Join: paint.Join(s.Join)}
	if len(s.Dash) > 0 {
		st.Dash = make([]float64, len(s.Dash))
		for i, d := range s.Dash {
			st.Dash[i] = float64(d) * scale
		}
	}
	return st, inUser, true
}

func (p *Painter) strokePathColor(path *Path, s Stroke, c Color, ox, oy float64) {
	if path == nil {
		return
	}
	p.strokeRawColor(&path.p, 0, s, c, ox, oy)
}

func (p *Painter) strokeRawColor(raw *paint.Path, pathID uint64, s Stroke, c Color, ox, oy float64) {
	if !p.ready() || raw == nil || !(c.A > 0) {
		return
	}
	t := p.transform()
	st, inUser, ok := p.makePaintStroke(s, t)
	if !ok {
		return
	}
	p.draw(&paint.Operation{
		Path:              raw,
		Transform:         p.transformAt(ox, oy),
		Stroke:            &st,
		StrokeInUserSpace: inUser,
		Paint:             paint.Paint{Color: toSceneColor(c, 1)},
		Tolerance:         flattenTolerance,
		PathID:            pathID,
	})
}

func (p *Painter) strokePathGradient(path *Path, s Stroke, g Gradient, ox, oy float64) {
	if !p.ready() || path == nil {
		return
	}
	t := p.transform()
	st, inUser, ok := p.makePaintStroke(s, t)
	if !ok {
		return
	}
	pg, ok := p.makePaintGradient(g, t)
	if !ok {
		return
	}
	p.draw(&paint.Operation{
		Path:              &path.p,
		Transform:         p.transformAt(ox, oy),
		Stroke:            &st,
		StrokeInUserSpace: inUser,
		Paint:             paint.Paint{Gradient: pg},
		Tolerance:         flattenTolerance,
	})
}

// flattenTolerance is the largest distance, in physical pixels, between a
// curve and the polyline drawn for it.
const flattenTolerance = 0.25

func (p *Painter) transform() paint.Transform { return p.transformAt(0, 0) }

// transformAt maps canvas local coordinates shifted by (ox, oy) under the
// Painter's CTM to device pixels, composing local origin shifts before scene
// scale and translation so large cancelling offsets preserve precision.
func (p *Painter) transformAt(ox, oy float64) paint.Transform {
	s, k, xf := float64(p.b.scale), float64(p.n.zoom), p.sc.Transform()
	ds := s * k * float64(xf.Scale)
	sx := float64(p.n.bounds.X)*s*float64(xf.Scale) + float64(xf.X)
	sy := float64(p.n.bounds.Y)*s*float64(xf.Scale) + float64(xf.Y)
	m := p.ctm
	tx := m.a*ox + m.b*oy + m.tx
	ty := m.c*ox + m.d*oy + m.ty
	return paint.AffineTransform(ds*m.a, ds*m.b, ds*m.c, ds*m.d, sx+ds*tx, sy+ds*ty)
}

// draw paints a path operation within the current clip from cached
// pixels, rasterizing those it has not cached yet. Operations outside the
// clip neither flatten nor stroke (D156).
//
// Solid fills and strokes are cut into coverage tiles drawn as scene masks
// (D158): the tiles of an outline are cached by its coverage key, without
// color, on a grid anchored at its unclipped bounds, so moving it by whole
// pixels, recoloring it or showing another part of it reuses the tiles
// already rasterized. Gradient fills are rasterized as images keyed by
// operation and the region their bounds cover within the clip.
//
// o is in device pixels (transform): its masks and images are added
// without the scene transform.
func (p *Painter) draw(o *paint.Operation) {
	if len(p.clipPolys) > 0 {
		o.ClipPolys = slices.Clone(p.clipPolys)
	}
	if o.PathID != 0 && p.b.w != nil && !p.b.w.closed && o.Path != nil {
		c := p.b.w.pathDerived
		if c == nil && o.Path.CommandCount() >= paint.DefaultDerivedMinVerbs() {
			c = paint.NewPathDerivedCache()
			p.b.w.pathDerived = c
		}
		if c != nil && !c.Disabled() {
			o.DerivedCache = c
			if len(o.ClipPolys) > 0 {
				o.ForceUncached = true
			}
		}
	}
	lo, hi, ok := o.Bounds()
	if !ok {
		return
	}
	if xf := p.sc.Transform(); xf != scene.Identity {
		p.sc.SetTransform(scene.Identity)
		defer p.sc.SetTransform(xf)
	}
	vis := paint.BoxRegion(lo, hi, p.sc.CurrentClip())
	if vis.Empty() {
		return
	}
	c := p.b.w.paths
	if c == nil {
		c = newPathCache()
		p.b.w.paths = c
	}
	if o.Paint.Gradient == nil {
		p.drawTiles(c, o, lo, hi, vis, o.Paint.Color)
		return
	}
	plan := paint.LinearGradientTilePlan(o.Paint.Gradient)
	switch plan.Kind {
	case paint.LinearGradientTileFallback:
	case paint.LinearGradientTileSkip:
		return
	case paint.LinearGradientTileSolid:
		if !(p.opacity > 0) || !(plan.Solid.A > 0) {
			return
		}
		p.drawTiles(c, o, lo, hi, vis, plan.Solid)
		return
	case paint.LinearGradientTileLinear:
		if !(p.opacity > 0) {
			return
		}
		if _, ok := paint.TileRegion(lo, hi); ok {
			p.drawLinearGradientTiles(c, o, lo, hi, vis, plan)
			return
		}
	}
	if vis.Dx() > paint.MaxSize || vis.Dy() > paint.MaxSize {
		return
	}
	key := pathKeyBit | gradientImageKey(o, vis)&(pathKeyBit-1)
	e := c.get(key)
	if e == nil {
		s, ok := o.Shape()
		if !ok {
			return
		}
		c.outlines++
		t := paint.Region(s, scene.Rect{X: float32(vis.Min.X), Y: float32(vis.Min.Y), W: float32(vis.Dx()), H: float32(vis.Dy())})
		var img *image.RGBA
		if !t.Empty() {
			if img = paint.RasterizeClipped(s, t, o.Paint, o.ClipPolys); img != nil {
				c.rasters++
				c.gradientRasters++
			}
		}
		// An empty outline is cached too, so it is not computed again.
		e = c.put(&pathEntry{key: key, img: img, off: t.Min.Sub(vis.Min)})
	}
	if e.img == nil {
		return
	}
	at := vis.Min.Add(e.off)
	p.sc.AddImage(scene.Image{
		Bounds: scene.Rect{X: float32(at.X), Y: float32(at.Y), W: float32(e.img.Rect.Dx()), H: float32(e.img.Rect.Dy())},
		Src:    e.img, Key: key, Opacity: p.opacity,
	})
}

// Operation.Key includes the exact matrix, radius and stops, but rounds
// coordinates to 1/64 px. Shading uses the full origin and direction: even
// opposite vectors can round to the same point. Keep the origin relative to
// the raster region so whole-pixel translations still share the image.
func gradientImageKey(o *paint.Operation, vis image.Rectangle) uint64 {
	h := canvasHash(o.Key(vis))
	g := o.Paint.Gradient
	h.f64(g.X0 - float64(vis.Min.X))
	h.f64(g.Y0 - float64(vis.Min.Y))
	if !g.Radial {
		h.f64(g.X1 - g.X0)
		h.f64(g.Y1 - g.Y0)
	}
	return h.sum()
}

func shiftClipPolys(polys [][]paint.Pt, dx, dy float64) [][]paint.Pt {
	out := make([][]paint.Pt, len(polys))
	for i, poly := range polys {
		cp := make([]paint.Pt, len(poly))
		for j, pt := range poly {
			cp[j] = paint.Pt{X: pt.X + dx, Y: pt.Y + dy}
		}
		out[i] = cp
	}
	return out
}

func rebuildTilesGeometry(o *paint.Operation, shift image.Point) (*paint.Shape, [][]paint.Pt, bool) {
	op := *o
	op.Transform.DX -= float64(shift.X)
	op.Transform.DY -= float64(shift.Y)
	s, ok := op.Shape()
	if !ok {
		return nil, nil, false
	}
	clips := o.ClipPolys
	if len(clips) > 0 && shift != (image.Point{}) {
		clips = shiftClipPolys(clips, -float64(shift.X), -float64(shift.Y))
	}
	return s, clips, true
}

// drawTilesWith resolves cached coverage tiles for o and calls emit for each
// visible tile placed at whole-pixel physical coordinates.
func (p *Painter) drawTilesWith(c *pathCache, o *paint.Operation, lo, hi paint.Pt, vis image.Rectangle, emit func(key uint64, i int, at image.Point, m *image.Alpha)) {
	anchor, ok := paint.TileRegion(lo, hi)
	if !ok {
		// Too large to tile whole: tile the visible region, which moves
		// with the outline, so its tiles are not reused across moves.
		anchor = vis
	}
	key := pathKeyBit | o.CoverageKey(anchor)&(pathKeyBit-1)
	e := c.get(key)
	if e == nil {
		s, ok := o.Shape()
		if !ok {
			return
		}
		c.outlines++
		e = c.put(&pathEntry{key: key, tiles: paint.NewTilesClipped(s, anchor, o.ClipPolys)})
	}
	// The tiles may have been made for the outline at another whole-pixel
	// position.
	d := anchor.Min.Sub(e.tiles.Region().Min)
	n, rebuilt := e.tiles.DrawOrRebuild(vis.Sub(d), func() (*paint.Shape, [][]paint.Pt, bool) {
		return rebuildTilesGeometry(o, d)
	}, func(i int, at image.Point, m *image.Alpha) {
		emit(key, i, at.Add(d), m)
	})
	if rebuilt {
		c.outlines++
		c.gridRebuilds++
	}
	if n > 0 || rebuilt {
		if n > 0 {
			c.rasters += n
			c.tileRasters += n
		}
		c.touchGrid(e)
		c.resize(e)
	}
}

// drawTiles draws the visible tiles of a solid fill, stroke, or degenerate gradient.
func (p *Painter) drawTiles(c *pathCache, o *paint.Operation, lo, hi paint.Pt, vis image.Rectangle, col scene.Color) {
	col.A *= p.opacity
	p.drawTilesWith(c, o, lo, hi, vis, func(key uint64, i int, at image.Point, m *image.Alpha) {
		p.sc.AddMask(scene.Mask{X: float32(at.X), Y: float32(at.Y), Src: m, Key: paint.TileKey(key, i), Color: col})
	})
}

// drawLinearGradientTiles emits 2-stop linear gradient tiles sharing the
// coverage cache with solid paths, clamping each tile's affine range in f64.
func (p *Painter) drawLinearGradientTiles(c *pathCache, o *paint.Operation, lo, hi paint.Pt, vis image.Rectangle, plan paint.LinearGradientPlan) {
	baseT := plan.BaseOffset / plan.Span
	p.drawTilesWith(c, o, lo, hi, vis, func(key uint64, i int, at image.Point, m *image.Alpha) {
		w, h := m.Rect.Dx(), m.Rect.Dy()
		if w <= 0 || h <= 0 {
			return
		}
		t00 := (float64(at.X)-plan.X0)*plan.GX + (float64(at.Y)-plan.Y0)*plan.GY - baseT
		dxMin, dxMax := 0.5*plan.GX, (float64(w)-0.5)*plan.GX
		if dxMin > dxMax {
			dxMin, dxMax = dxMax, dxMin
		}
		dyMin, dyMax := 0.5*plan.GY, (float64(h)-0.5)*plan.GY
		if dyMin > dyMax {
			dyMin, dyMax = dyMax, dyMin
		}
		tMin := t00 + dxMin + dyMin
		tMax := t00 + dxMax + dyMax
		gm := scene.GradMask{
			X: float32(at.X), Y: float32(at.Y), Src: m, Key: paint.TileKey(key, i),
			Opacity: p.opacity, C0: plan.C0, C1: plan.C1,
		}
		switch {
		case tMax <= 0:
			if !(plan.C0.A > 0) {
				return
			}
			gm.T0 = 0
		case tMin >= 1:
			if !(plan.C1.A > 0) {
				return
			}
			gm.T0 = 1
		default:
			gm.T0, gm.GX, gm.GY = float32(t00), float32(plan.GX), float32(plan.GY)
		}
		p.sc.AddGradMask(gm)
	})
}

// ClipRect restricts what draw paints to the rectangle (x, y, w, h) in the
// current transform, within any enclosing clip.
func (p *Painter) ClipRect(x, y, w, h float32, draw func()) {
	if !p.ready() || draw == nil {
		return
	}
	if !allFinite(x, y, w, h) {
		return
	}
	rw, rh := max(0, float64(w)), max(0, float64(h))
	m := p.ctm
	x0, y0 := float64(x), float64(y)
	x1, y1 := x0+rw, y0+rh
	corners := [4][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range corners {
		ex := m.a*c[0] + m.b*c[1] + m.tx
		ey := m.c*c[0] + m.d*c[1] + m.ty
		minX, minY = min(minX, ex), min(minY, ey)
		maxX, maxY = max(maxX, ex), max(maxY, ey)
	}
	if !finite64(minX, minY, maxX, maxY) {
		return
	}
	p.sc.PushClip(p.phys(float32(minX), float32(minY), float32(maxX-minX), float32(maxY-minY)))
	defer p.sc.PopClip()
	if m.b != 0 || m.c != 0 {
		t := p.transform()
		if !t.Finite() {
			return
		}
		poly := []paint.Pt{
			t.Apply(x0, y0),
			t.Apply(x1, y0),
			t.Apply(x1, y1),
			t.Apply(x0, y1),
		}
		p.clipPolys = append(p.clipPolys, poly)
		defer func() { p.clipPolys = p.clipPolys[:len(p.clipPolys)-1] }()
	}
	draw()
}

// layoutText lays out s for DrawText and MeasureText. TextStyle.Size is
// interpreted in element logical pixels without implicitly multiplying by
// Cx.TextScale().
func (p *Painter) layoutText(s string, st TextStyle) (*text.Paragraph, float32) {
	size := p.n.ts.size
	wt := text.WeightRegular
	var lh float32
	if roleSize, roleWeight, roleLH, ok := resolveTextRole(st.Role, p.b.th); ok {
		size = roleSize
		wt = text.Weight(roleWeight)
		lh = roleLH
	}
	if st.Size > 0 && !nan(st.Size) && !math.IsInf(float64(st.Size), 0) {
		size = st.Size
	}
	if st.Bold {
		wt = text.WeightBold
	}
	const maxFontSize = 4096 // matches internal/text.maxFontSize
	ps := size * p.b.scale
	if !(ps > 0) {
		ps = 0
	} else if ps > maxFontSize {
		ps = maxFontSize
	}
	opt := text.LayoutOptions{}
	if lh > 0 && ps > 0 {
		opt.LineHeight = lh * ps
	}
	family := resolveTextStyleFamily(st, p.n.ts.family)
	return p.b.fonts.Layout(s, text.Style{Size: ps, Weight: wt, Scale: p.b.scale,
		Lang: p.n.ts.lang.String(), Family: family.String(),
		FallbackRightToLeft: p.n.ts.layoutDirection == LayoutDirectionRightToLeft}, opt), ps
}

// MeasureText returns the size of s drawn with st, in element logical pixels
// (without implicitly multiplying by Cx.TextScale()).
func (p *Painter) MeasureText(s string, st TextStyle) (w, h float32) {
	if !p.live() {
		return 0, 0
	}
	para, _ := p.layoutText(s, st)
	return para.Width / p.b.scale, para.Height / p.b.scale
}

// DrawText draws text at (x, y), placed by style.Align and style.Baseline.
// It does not wrap; "\n" starts a new line. TextStyle.Size is interpreted in
// element logical pixels (not implicitly scaled by Cx.TextScale()); callers
// that want system text scaling can multiply by cx.TextScale() explicitly.
func (p *Painter) DrawText(x, y float32, text string, style TextStyle) {
	if !p.ready() || text == "" || !allFinite(x, y) {
		return
	}
	col := style.Color
	if col == (Color{}) {
		// The painted color, not the built one: a style overlay or a
		// dynamic text-color binding above the Canvas changes it.
		col = p.b.effectiveTextColor(p.n)
	}
	if !(col.A > 0) {
		return
	}
	m := p.ctm
	// Fast path: uniform positive scale + translation, and no polygon clips.
	if len(p.clipPolys) == 0 && m.b == 0 && m.c == 0 && m.a == m.d && m.a > 0 {
		p.textSimple(x, y, text, style, col, float32(m.a), 0, false)
		return
	}
	sx := math.Hypot(m.a, m.c)
	sy := math.Hypot(m.b, m.d)
	if !(sx > 0 && sy > 0) {
		return
	}
	// Pure positive similarity (uniform scale + rotation, det > 0) without
	// polygon clips keeps using scene.Layer + addGlyphs so atlas text stays crisp.
	eps := 1e-6 * max(1, sx)
	if len(p.clipPolys) == 0 && math.Abs(m.a-m.d) <= eps && math.Abs(m.b+m.c) <= eps {
		p.textSimple(x, y, text, style, col, float32(sx), float32(math.Atan2(m.c, m.a)), true)
		return
	}
	p.textAffineClipped(x, y, text, style, col)
}

func textTopOffset(para *text.Paragraph, baseline TextBaseline) float64 {
	switch baseline {
	case BaselineAlphabetic:
		return -float64(para.Baseline)
	case BaselineMiddle:
		return -float64(para.Height) / 2
	case BaselineBottom:
		return -float64(para.Height)
	}
	return 0
}

func textAlignOffset(align Align, lineWidth float32) float64 {
	switch align {
	case Center:
		return -float64(lineWidth) / 2
	case End:
		return -float64(lineWidth)
	}
	return 0
}

func (p *Painter) textSimple(x, y float32, s string, st TextStyle, col Color, textScale, rot float32, rotated bool) {
	m := p.ctm
	lx := float32(m.a*float64(x) + m.b*float64(y) + m.tx)
	ly := float32(m.c*float64(x) + m.d*float64(y) + m.ty)
	if !allFinite(lx, ly) {
		return
	}
	// The text is laid out unscaled and drawn keff times as large.
	para, size := p.layoutText(s, st)
	sc, k := p.b.scale, p.n.zoom
	keff := k * textScale
	px := (p.n.bounds.X + k*lx) * sc
	py := (p.n.bounds.Y + k*ly) * sc
	if rotated {
		p.sc.PushLayer(scene.Layer{
			Opacity:  1,
			Scale:    1,
			Rotation: rot,
			Origin:   scene.Point{X: px, Y: py},
		})
		defer p.sc.PopLayer()
	}
	top := py + keff*float32(textTopOffset(para, st.Baseline))
	color := toSceneColor(col, p.opacity)
	for i := range para.Lines {
		line := &para.Lines[i]
		lineX := px + keff*float32(textAlignOffset(st.Align, line.Width))
		p.b.addGlyphs(p.sc, line, lineX, top+keff*line.Baseline, size, keff, color)
	}
}

func (p *Painter) textAffineClipped(x, y float32, s string, st TextStyle, col Color) {
	para, baseSize := p.layoutText(s, st)
	if len(para.Lines) == 0 {
		return
	}
	t := p.transform()
	if !t.Finite() {
		return
	}
	sc := float64(p.b.scale)
	if !(sc > 0) {
		return
	}
	ta, tb, tc, td, _, _ := t.Matrix()
	ag, bg, cg, dg := ta/sc, tb/sc, tc/sc, td/sc
	sx := math.Hypot(ag, cg)
	sy := math.Hypot(bg, dg)
	det := ag*dg - bg*cg
	if !(sx > 0 && sy > 0) || !finite64(ag, bg, cg, dg) || math.Abs(det) <= 1e-12*max(1, sx*sy) {
		return
	}
	anchor := t.Apply(float64(x), float64(y))
	if !finite64(anchor.X, anchor.Y) {
		return
	}

	topOff := textTopOffset(para, st.Baseline)
	uMin, vMin := math.Inf(1), math.Inf(1)
	uMax, vMax := math.Inf(-1), math.Inf(-1)
	hasGlyphs := false
	for i := range para.Lines {
		line := &para.Lines[i]
		if len(line.Glyphs) == 0 {
			continue
		}
		hasGlyphs = true
		lineXOff := textAlignOffset(st.Align, line.Width)
		lineYOff := topOff + float64(line.Baseline)
		maxSz := float64(baseSize)
		for _, g := range line.Glyphs {
			if g.Size > 0 {
				maxSz = max(maxSz, float64(g.Size))
			}
		}
		// Match ui/paint_cull.go margin: 2 * max(size, ascent+descent).
		m := 2 * max(maxSz, float64(line.Ascent+line.Descent))
		gLeft := min(float64(line.GlyphLeft), float64(line.InkLeft))
		gRight := max(float64(line.GlyphRight), float64(line.InkRight))
		uMin, uMax = min(uMin, lineXOff+gLeft-m), max(uMax, lineXOff+gRight+m)
		vMin, vMax = min(vMin, lineYOff-m), max(vMax, lineYOff+m)
	}
	if !hasGlyphs || !finite64(uMin, vMin, uMax, vMax) {
		return
	}

	lo := paint.Pt{X: math.Inf(1), Y: math.Inf(1)}
	hi := paint.Pt{X: math.Inf(-1), Y: math.Inf(-1)}
	for _, c := range [4][2]float64{{uMin, vMin}, {uMax, vMin}, {uMax, vMax}, {uMin, vMax}} {
		px := anchor.X + ag*c[0] + bg*c[1]
		py := anchor.Y + cg*c[0] + dg*c[1]
		lo.X, lo.Y = min(lo.X, px), min(lo.Y, py)
		hi.X, hi.Y = max(hi.X, px), max(hi.Y, py)
	}
	lo.X--
	lo.Y--
	hi.X++
	hi.Y++
	if !finite64(lo.X, lo.Y, hi.X, hi.Y) {
		return
	}
	if len(p.clipPolys) > 0 {
		var ok bool
		lo, hi, ok = paint.ClipBounds(p.clipPolys, lo, hi)
		if !ok {
			return
		}
	}
	if xf := p.sc.Transform(); xf != scene.Identity {
		p.sc.SetTransform(scene.Identity)
		defer p.sc.SetTransform(xf)
	}
	vis := paint.BoxRegion(lo, hi, p.sc.CurrentClip())
	if vis.Empty() || vis.Dx() > paint.MaxSize || vis.Dy() > paint.MaxSize {
		return
	}

	c := p.b.w.paths
	if c == nil {
		c = newPathCache()
		p.b.w.paths = c
	}
	scCol := toSceneColor(col, 1)
	key := pathKeyBit | affineTextKey(vis, anchor, ag, bg, cg, dg, baseSize, st, scCol, para, p.clipPolys)&(pathKeyBit-1)
	e := c.get(key)
	if e == nil {
		sMax := max(sx, sy)
		var sprites []paint.AffineSprite
		for i := range para.Lines {
			line := &para.Lines[i]
			if len(line.Glyphs) == 0 {
				continue
			}
			lineXOff := textAlignOffset(st.Align, line.Width)
			lineYOff := topOff + float64(line.Baseline)
			for _, g := range line.Glyphs {
				ux := lineXOff + float64(g.X)
				uy := lineYOff + float64(g.Y)
				gSize := baseSize
				if g.Size > 0 {
					gSize = g.Size
				}
				if !(gSize > 0) {
					continue
				}
				switch p.b.fonts.ColorFormat(g.Face) {
				case text.ColorBitmap:
					targetSize := float32(min(float64(gSize)*sMax, 512))
					if cgm, ok := p.b.fonts.ColorGlyph(g.Face, g.ID, targetSize); ok && cgm.Image != nil {
						sUsed := float64(targetSize) / float64(gSize)
						bw, bh := cgm.Image.Rect.Dx(), cgm.Image.Rect.Dy()
						if sUsed > 0 && bw > 0 && bh > 0 && cgm.W > 0 && cgm.H > 0 {
							u0 := ux + float64(cgm.X)/sUsed
							v0 := uy + float64(cgm.Y)/sUsed
							su := (float64(cgm.W) / sUsed) / float64(bw)
							sv := (float64(cgm.H) / sUsed) / float64(bh)
							sprites = append(sprites, paint.AffineSprite{
								RGBA:  cgm.Image,
								Color: scCol,
								A:     ag * su, B: bg * sv, C: cg * su, D: dg * sv,
								TX: anchor.X + ag*u0 + bg*v0,
								TY: anchor.Y + cg*u0 + dg*v0,
							})
							continue
						}
					}
				case text.ColorLayers:
					if layers := p.b.fonts.GlyphLayers(g.Face, g.ID); len(layers) != 0 {
						for _, layer := range layers {
							sprites = p.appendAffineGlyphSprite(sprites, g.Face, uint32(layer.Glyph), gSize, sMax, ux, uy, anchor, ag, bg, cg, dg, layer.Color(scCol))
						}
						continue
					}
				}
				sprites = p.appendAffineGlyphSprite(sprites, g.Face, g.ID, gSize, sMax, ux, uy, anchor, ag, bg, cg, dg, scCol)
			}
		}
		img, origin := paint.RasterizeSpritesClipped(sprites, vis, p.clipPolys)
		if img != nil {
			c.rasters++
		}
		e = c.put(&pathEntry{key: key, img: img, off: origin.Sub(vis.Min)})
	}
	if e.img == nil {
		return
	}
	at := vis.Min.Add(e.off)
	p.sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: float32(at.X), Y: float32(at.Y), W: float32(e.img.Rect.Dx()), H: float32(e.img.Rect.Dy())},
		Src:     e.img,
		Key:     key,
		Opacity: p.opacity,
	})
}

func (p *Painter) appendAffineGlyphSprite(
	sprites []paint.AffineSprite,
	face, gid uint32,
	gSize float32, sMax, ux, uy float64,
	anchor paint.Pt,
	ag, bg, cg, dg float64,
	col scene.Color,
) []paint.AffineSprite {
	if !(col.A > 0) {
		return sprites
	}
	target := min(max(float64(gSize)*sMax, min(float64(gSize), 8)), 512)
	rasterSize := float32(math.Round(target*64) / 64)
	if !(rasterSize > 0) {
		return sprites
	}
	mask, offX, offY, ok := p.b.fonts.RasterizeGlyph(scene.GlyphKey{Face: face, Glyph: gid, Size: rasterSize})
	if !ok || mask == nil || mask.Rect.Dx() <= 0 || mask.Rect.Dy() <= 0 {
		return sprites
	}
	rScale := float64(rasterSize) / float64(gSize)
	invR := 1.0 / rScale
	u0 := ux + float64(offX)*invR
	v0 := uy + float64(offY)*invR
	return append(sprites, paint.AffineSprite{
		Alpha: mask,
		Color: col,
		A:     ag * invR, B: bg * invR, C: cg * invR, D: dg * invR,
		TX: anchor.X + ag*u0 + bg*v0,
		TY: anchor.Y + cg*u0 + dg*v0,
	})
}

type canvasHash uint64

func (h *canvasHash) word(v uint64) {
	x := (uint64(*h) ^ v) * 0x9e3779b97f4a7c15
	*h = canvasHash(x ^ x>>29)
}

func (h *canvasHash) f32(v float32) {
	if v == 0 {
		v = 0
	}
	h.word(uint64(math.Float32bits(v)))
}

func (h *canvasHash) f64(v float64) {
	if v == 0 {
		v = 0
	}
	h.word(uint64(math.Float64bits(v)))
}

func (h *canvasHash) q(v, origin float64) {
	d := max(-1e12, min(1e12, v-origin))
	h.word(uint64(int64(math.Round(d * 64))))
}

func (h *canvasHash) sum() uint64 {
	x := uint64(*h)
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

func affineTextKey(
	vis image.Rectangle, anchor paint.Pt,
	ag, bg, cg, dg float64,
	baseSize float32, st TextStyle, col scene.Color,
	para *text.Paragraph, clipPolys [][]paint.Pt,
) uint64 {
	h := canvasHash(0x517cc1b727220a95)
	h.word(0x54455854) // "TEXT"
	ox, oy := float64(vis.Min.X), float64(vis.Min.Y)
	h.word(uint64(vis.Dx())<<32 | uint64(uint32(vis.Dy())))
	h.q(anchor.X, ox)
	h.q(anchor.Y, oy)
	h.f64(ag)
	h.f64(bg)
	h.f64(cg)
	h.f64(dg)
	h.f32(baseSize)
	h.word(uint64(st.Align)<<8 | uint64(st.Baseline))
	h.f32(col.R)
	h.f32(col.G)
	h.f32(col.B)
	h.f32(col.A)
	h.f32(para.Baseline)
	h.f32(para.Height)
	h.word(uint64(len(para.Lines)))
	for i := range para.Lines {
		line := &para.Lines[i]
		h.f32(line.Width)
		h.f32(line.Baseline)
		h.word(uint64(len(line.Glyphs)))
		for _, g := range line.Glyphs {
			h.word(uint64(g.Face)<<32 | uint64(g.ID))
			h.f32(g.X)
			h.f32(g.Y)
			h.f32(g.Size)
		}
	}
	h.word(uint64(len(clipPolys)))
	for _, poly := range clipPolys {
		h.word(uint64(len(poly)))
		for _, pt := range poly {
			h.q(pt.X, ox)
			h.q(pt.Y, oy)
		}
	}
	return h.sum()
}

// DrawImage draws img mapped into dst in the current transform and clip. Zero
// DrawImageOptions.Source samples the entire image with FilterLinear.
// A nil img, non-positive or non-finite dst, or non-finite Source silently
// skips drawing while still retaining Canvas subscription to img (when img != nil
// and options are valid) so subsequent ImageData.Update calls repaint the
// Canvas. Passing more than one DrawImageOptions or an invalid ImageFilter
// reports a frame error and skips drawing.
func (p *Painter) DrawImage(img *ImageData, dst Rect, opts ...DrawImageOptions) {
	if !p.live() {
		return
	}
	if len(opts) > 1 {
		p.b.errorf("ui: DrawImage: at most one DrawImageOptions may be passed (got %d)", len(opts))
		return
	}
	var opt DrawImageOptions
	if len(opts) == 1 {
		opt = opts[0]
	}
	if opt.Filter > FilterNearest {
		p.b.errorf("ui: DrawImage: invalid ImageFilter %d", opt.Filter)
		return
	}
	if img == nil {
		return
	}
	rgba, key, ver := img.snapshot()
	if !p.b.uncull {
		p.b.w.recordCanvasImage(img, ver)
	}
	if p.ctm.invalid || rgba == nil || !(p.opacity > 0) {
		return
	}
	imgW, imgH := rgba.Rect.Dx(), rgba.Rect.Dy()
	if imgW <= 0 || imgH <= 0 {
		return
	}
	if !allFinite(dst.X, dst.Y, dst.Width, dst.Height) || !(dst.Width > 0 && dst.Height > 0) {
		return
	}
	src := opt.Source
	fullSrc := src == (Rect{})
	if fullSrc {
		src = Rect{Width: float32(imgW), Height: float32(imgH)}
	} else if !allFinite(src.X, src.Y, src.Width, src.Height) || !(src.Width > 0 && src.Height > 0) {
		return
	}

	sx0, sy0 := float64(src.X), float64(src.Y)
	sx1, sy1 := sx0+float64(src.Width), sy0+float64(src.Height)
	cx0, cy0 := max(sx0, 0), max(sy0, 0)
	cx1, cy1 := min(sx1, float64(imgW)), min(sy1, float64(imgH))
	if !(cx1 > cx0 && cy1 > cy0) {
		return
	}
	srcW, srcH := float64(src.Width), float64(src.Height)
	dx0 := float64(dst.X) + (cx0-sx0)/srcW*float64(dst.Width)
	dy0 := float64(dst.Y) + (cy0-sy0)/srcH*float64(dst.Height)
	dw := (cx1 - cx0) / srcW * float64(dst.Width)
	dh := (cy1 - cy0) / srcH * float64(dst.Height)
	if !finite64(dx0, dy0, dw, dh) || !(dw > 0 && dh > 0) {
		return
	}

	var srcRect scene.Rect
	if !fullSrc {
		srcRect = scene.Rect{
			X: float32(cx0),
			Y: float32(cy0),
			W: float32(cx1 - cx0),
			H: float32(cy1 - cy0),
		}
		if !allFinite(srcRect.X, srcRect.Y, srcRect.W, srcRect.H) || !(srcRect.W > 0 && srcRect.H > 0) {
			return
		}
	}

	if len(p.clipPolys) > 0 {
		p.drawImageClipped(rgba, key, ver, cx0, cy0, cx1, cy1, dx0, dy0, dw, dh, opt.Filter)
		return
	}

	m := p.ctm
	if m.b == 0 && m.c == 0 && m.a > 0 && m.d > 0 {
		fx := float32(dx0*m.a + m.tx)
		fy := float32(dy0*m.d + m.ty)
		fw := float32(dw * m.a)
		fh := float32(dh * m.d)
		if !allFinite(fx, fy, fw, fh) || !(fw > 0 && fh > 0) {
			return
		}
		bounds := p.phys(fx, fy, fw, fh)
		if !scene.ImageRectSafe(p.sc.Transform().Rect(bounds)) {
			return
		}
		p.sc.AddImage(scene.Image{
			Bounds:  bounds,
			SrcRect: srcRect,
			Src:     rgba,
			Key:     key,
			Version: ver,
			Opacity: p.opacity,
			Filter:  scene.ImageFilter(opt.Filter),
		})
		return
	}

	det := m.a*m.d - m.b*m.c
	if !finite64(det) || det == 0 {
		return
	}
	t := p.transformAt(dx0, dy0)
	if !t.Finite() {
		return
	}
	ta, tb, tc, td, ttx, tty := t.Matrix()
	e1x, e1y := ta*dw, tc*dw
	e2x, e2y := tb*dh, td*dh
	outW, outH := math.Hypot(e1x, e1y), math.Hypot(e2x, e2y)
	if !finite64(ttx, tty, e1x, e1y, e2x, e2y, outW, outH) || !(outW > 0 && outH > 0) {
		return
	}
	bounds := scene.Rect{X: float32(ttx), Y: float32(tty), W: float32(outW), H: float32(outH)}
	aff := [4]float32{
		float32(e1x / outW), float32(e2x / outH),
		float32(e1y / outW), float32(e2y / outH),
	}
	if !scene.ImageAffineSafe(bounds, aff) {
		return
	}
	if xf := p.sc.Transform(); xf != scene.Identity {
		p.sc.SetTransform(scene.Identity)
		defer p.sc.SetTransform(xf)
	}
	p.sc.AddImage(scene.Image{
		Bounds:    bounds,
		SrcRect:   srcRect,
		Src:       rgba,
		Key:       key,
		Version:   ver,
		Affine:    aff,
		Opacity:   p.opacity,
		Filter:    scene.ImageFilter(opt.Filter),
		HasAffine: true,
	})
}

func (p *Painter) drawImageClipped(
	rgba *image.RGBA, key, ver uint64,
	cx0, cy0, cx1, cy1 float64,
	dx0, dy0, dw, dh float64,
	filter ImageFilter,
) {
	t := p.transformAt(dx0, dy0)
	if !t.Finite() {
		return
	}
	ta, tb, tc, td, ttx, tty := t.Matrix()
	lo := paint.Pt{X: math.Inf(1), Y: math.Inf(1)}
	hi := paint.Pt{X: math.Inf(-1), Y: math.Inf(-1)}
	for _, corner := range [4][2]float64{{0, 0}, {dw, 0}, {dw, dh}, {0, dh}} {
		px := ttx + ta*corner[0] + tb*corner[1]
		py := tty + tc*corner[0] + td*corner[1]
		lo.X, lo.Y = min(lo.X, px), min(lo.Y, py)
		hi.X, hi.Y = max(hi.X, px), max(hi.Y, py)
	}
	lo.X--
	lo.Y--
	hi.X++
	hi.Y++
	if !finite64(lo.X, lo.Y, hi.X, hi.Y) {
		return
	}
	var ok bool
	lo, hi, ok = paint.ClipBounds(p.clipPolys, lo, hi)
	if !ok {
		return
	}
	if xf := p.sc.Transform(); xf != scene.Identity {
		p.sc.SetTransform(scene.Identity)
		defer p.sc.SetTransform(xf)
	}
	vis := paint.BoxRegion(lo, hi, p.sc.CurrentClip())
	if vis.Empty() || vis.Dx() > paint.MaxSize || vis.Dy() > paint.MaxSize {
		return
	}

	uxScale := dw / (cx1 - cx0)
	uyScale := dh / (cy1 - cy0)
	a, b := ta*uxScale, tb*uyScale
	c, d := tc*uxScale, td*uyScale
	tx := ttx - (a*cx0 + b*cy0)
	ty := tty - (c*cx0 + d*cy0)
	if !finite64(a, b, c, d, tx, ty) {
		return
	}

	cache := p.b.w.paths
	if cache == nil {
		cache = newPathCache()
		p.b.w.paths = cache
	}
	cacheKey := pathKeyBit | affineImageKey(vis, ttx, tty, a, b, c, d, key, ver, cx0, cy0, cx1, cy1, filter, p.clipPolys)&(pathKeyBit-1)
	e := cache.get(cacheKey)
	if e == nil {
		sprites := []paint.AffineSprite{{
			RGBA:          rgba,
			Color:         scene.Color{A: 1},
			A:             a,
			B:             b,
			C:             c,
			D:             d,
			TX:            tx,
			TY:            ty,
			Source:        scene.Rect{X: float32(cx0), Y: float32(cy0), W: float32(cx1 - cx0), H: float32(cy1 - cy0)},
			ClampToSource: true,
			Nearest:       filter == FilterNearest,
		}}
		out, origin := paint.RasterizeSpritesClipped(sprites, vis, p.clipPolys)
		if out != nil {
			cache.rasters++
		}
		e = cache.put(&pathEntry{key: cacheKey, img: out, off: origin.Sub(vis.Min)})
	}
	if e.img == nil {
		return
	}
	at := vis.Min.Add(e.off)
	p.sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: float32(at.X), Y: float32(at.Y), W: float32(e.img.Rect.Dx()), H: float32(e.img.Rect.Dy())},
		Src:     e.img,
		Key:     cacheKey,
		Opacity: p.opacity,
	})
}

func affineImageKey(
	vis image.Rectangle, tx, ty, a, b, c, d float64,
	imgKey, imgVer uint64,
	cx0, cy0, cx1, cy1 float64,
	filter ImageFilter,
	clipPolys [][]paint.Pt,
) uint64 {
	h := canvasHash(0x517cc1b727220a95)
	h.word(0x494d4743) // "IMGC"
	ox, oy := float64(vis.Min.X), float64(vis.Min.Y)
	h.word(uint64(vis.Dx())<<32 | uint64(uint32(vis.Dy())))
	h.word(imgKey)
	h.word(imgVer)
	if filter == FilterNearest {
		// Nearest sampling steps discretely at integer texel boundaries; avoid
		// 1/64 px quantization aliasing across subpixel shifts like 10.499 vs 10.501.
		h.f64(tx - ox)
		h.f64(ty - oy)
	} else {
		h.q(tx, ox)
		h.q(ty, oy)
	}
	h.f64(a)
	h.f64(b)
	h.f64(c)
	h.f64(d)
	h.f64(cx0)
	h.f64(cy0)
	h.f64(cx1)
	h.f64(cy1)
	h.word(uint64(filter))
	h.word(uint64(len(clipPolys)))
	for _, poly := range clipPolys {
		h.word(uint64(len(poly)))
		for _, pt := range poly {
			h.q(pt.X, ox)
			h.q(pt.Y, oy)
		}
	}
	return h.sum()
}

// paintCanvas runs a Canvas element's paint function, clipped to its
// bounds. Canvases outside the clip are not painted at all.
func (b *builder) paintCanvas(sc *scene.Scene, n *node, opacity float32) {
	r := b.phys(n.bounds)
	if r.Intersect(sc.CurrentClip()).Empty() {
		return
	}
	if b.uncull {
		b.errorf("incremental verification: culled Canvas %s is visible", describeNode(n))
		return
	}
	p := &Painter{b: b, sc: sc, n: n, opacity: opacity, ctm: affine2D{a: 1, d: 1}}
	sc.PushClip(r)
	defer func() {
		p.stackLen = 0
		p.stackOverflow = nil
		p.ctm = affine2D{a: 1, d: 1}
		p.clipPolys = nil
		p.b = nil
		sc.PopClip()
	}()
	if b.w.verify == nil {
		n.canvas(p)
	} else {
		b.verifyCanvas(p)
	}
	if p.moving {
		b.paintMoving = true
	}
}

// pathKeyBit marks scene image keys of rasterized paths: ImageData keys
// count up from 1 and color glyph keys set bit 63, so the spaces are
// disjoint. Tile entries use it too, so the cache keys of tiles and
// images come from the same space.
const pathKeyBit = 1 << 62

const (
	pathCacheBudget      = 64 << 20 // bytes of cached path pixels per window
	pathCacheGridBudget  = 32 << 20 // soft budget for regenerable Tiles geometry indices
	pathCacheMaxIdle     = 600      // frames an unused entry survives
	pathCacheGridMaxIdle = 60       // idle frames before releasing regenerable Tiles geometry
)

// pathCache keeps the pixels of rasterized paths by content key, least
// recently used first out, so frames that redraw the same paths reuse
// them. Regenerable Tiles geometry indices are tracked under a separate
// budget and idle window so unfinished paths cannot starve pixel caching.
// The scene always carries the pixels, so the renderer can upload them again
// after evicting its texture or losing its device.
type pathCache struct {
	entries         map[uint64]*pathEntry
	lru             list.List // of *pathEntry; front is the most recently used
	gridLRU         list.List // of *pathEntry with live Tiles geometry; front has newest gridUsed
	pixelBytes      int
	gridBytes       int
	frame           uint64 // paint passes so far
	rasters         int    // images and tiles rasterized so far (tests)
	gradientRasters int    // gradient images rasterized so far
	tileRasters     int    // coverage tiles rasterized so far
	outlines        int    // outlines computed (flattened and filled or stroked) so far (tests)
	evictions       int    // entries dropped from pixel LRU
	gridReleases    int    // regenerable Tiles geometries released while retaining masks
	gridRebuilds    int    // released Tiles geometries rebuilt on cold tile exposure
}

// pathEntry holds the tiles of a solid fill or stroke, or the image of a
// gradient fill.
type pathEntry struct {
	key       uint64
	tiles     *paint.Tiles
	img       *image.RGBA // nil when the outline covers no pixel
	off       image.Point // of img within the keyed region
	pixelSize int         // bytes counted in pathCache.pixelBytes
	gridSize  int         // bytes counted in pathCache.gridBytes
	used      uint64      // frame of the last use
	gridUsed  uint64      // frame when Tiles was created or rasterized cold tiles
	elem      *list.Element
	gridElem  *list.Element
}

func (e *pathEntry) pixelBytes() int {
	switch {
	case e.tiles != nil:
		return e.tiles.PixelBytes()
	case e.img != nil:
		return len(e.img.Pix)
	}
	return 0
}

func (e *pathEntry) geometryBytes() int {
	if e.tiles != nil {
		return e.tiles.GeometryBytes()
	}
	return 0
}

func (e *pathEntry) bytes() int {
	return e.pixelBytes() + e.geometryBytes()
}

func newPathCache() *pathCache { return &pathCache{entries: map[uint64]*pathEntry{}} }

func (c *pathCache) totalBytes() int { return c.pixelBytes + c.gridBytes }

func (c *pathCache) get(key uint64) *pathEntry {
	e := c.entries[key]
	if e == nil {
		return nil
	}
	e.used = c.frame
	c.lru.MoveToFront(e.elem)
	return e
}

func (c *pathCache) put(e *pathEntry) *pathEntry {
	e.used = c.frame
	e.elem = c.lru.PushFront(e)
	c.entries[e.key] = e
	if e.tiles != nil && e.tiles.HasGeometry() {
		e.gridUsed = c.frame
		e.gridElem = c.gridLRU.PushFront(e)
	}
	c.resize(e)
	return e
}

func (c *pathCache) touchGrid(e *pathEntry) {
	e.gridUsed = c.frame
	if e.tiles == nil || !e.tiles.HasGeometry() {
		return
	}
	if e.gridElem == nil {
		e.gridElem = c.gridLRU.PushFront(e)
		return
	}
	c.gridLRU.MoveToFront(e.gridElem)
}

// resize counts the pixel and regenerable geometry bytes e holds now.
func (c *pathCache) resize(e *pathEntry) {
	px := e.pixelBytes()
	gr := e.geometryBytes()
	c.pixelBytes += px - e.pixelSize
	c.gridBytes += gr - e.gridSize
	e.pixelSize = px
	e.gridSize = gr
	if gr == 0 && e.gridElem != nil {
		c.gridLRU.Remove(e.gridElem)
		e.gridElem = nil
	}
}

func (c *pathCache) evictEntry(e *pathEntry) {
	c.lru.Remove(e.elem)
	e.elem = nil
	if e.gridElem != nil {
		c.gridLRU.Remove(e.gridElem)
		e.gridElem = nil
	}
	delete(c.entries, e.key)
	c.pixelBytes -= e.pixelSize
	c.gridBytes -= e.gridSize
	e.pixelSize = 0
	e.gridSize = 0
	if e.tiles != nil {
		e.tiles.Discard()
	}
	c.evictions++
}

// releaseStaleGrids releases regenerable Tiles geometries that have either
// stayed idle without cold tile rasterization for pathCacheGridMaxIdle frames,
// or are off-screen this frame (used != frame) while gridBytes exceeds
// pathCacheGridBudget. Entries actively drawn this frame (used == frame) are
// protected from over-budget eviction so intermediate scroll frames that reuse
// existing tiles do not thrash active geometries.
func (c *pathCache) releaseStaleGrids() {
	for el := c.gridLRU.Back(); el != nil; {
		e, ok := el.Value.(*pathEntry)
		el = el.Prev()
		if !ok {
			continue
		}
		idleExpired := c.frame-e.gridUsed >= pathCacheGridMaxIdle
		overBudget := c.gridBytes > pathCacheGridBudget && e.used != c.frame
		if !idleExpired && !overBudget {
			if c.gridBytes <= pathCacheGridBudget {
				break
			}
			continue
		}
		if e.tiles != nil && e.tiles.ReleaseGeometry() {
			c.gridReleases++
		}
		c.resize(e)
	}
}

// endFrame ends a paint pass: first releasing idle or over-budget regenerable
// Tiles geometries (while keeping finished tile masks), then dropping pixel LRU
// entries over the pixel budget or idle limit except those drawn this frame.
func (c *pathCache) endFrame() {
	c.releaseStaleGrids()
	for el := c.lru.Back(); el != nil; {
		e := el.Value.(*pathEntry)
		if e.used == c.frame || (c.frame-e.used <= pathCacheMaxIdle && c.pixelBytes <= pathCacheBudget) {
			break
		}
		el = el.Prev()
		c.evictEntry(e)
	}
	c.frame++
}

func (c *pathCache) discardAll() {
	for _, e := range c.entries {
		if e.tiles != nil {
			e.tiles.Discard()
		}
	}
	clear(c.entries)
	c.lru.Init()
	c.gridLRU.Init()
	c.pixelBytes = 0
	c.gridBytes = 0
}

// trimPaths ends the paint pass for the window's path cache.
func (b *builder) trimPaths() {
	if c := b.w.paths; c != nil {
		c.endFrame()
	}
}
