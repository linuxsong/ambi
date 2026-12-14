package text

import (
	"image"
	"math"
	"sync"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

// IconFace is the scene.GlyphKey Face of the built-in vector icons; the
// key's Glyph is an Icon and Size the icon's square size in physical
// pixels. An icon glyph's (X, Y) is the top-left corner of that square.
// Icons do not depend on any font, so they look the same everywhere,
// including headless screenshots with the bundled fonts.
const IconFace = math.MaxUint32

// Icon identifies a built-in icon. The built-in shapes and their constants
// are generated from Lucide SVGs into icons_gen.go (ADR-068 §15.5.3).
type Icon uint32

//go:generate go run ../gen/icongen

const mirroredIcon = 1 << 31

// BuiltInIconCount returns the exclusive upper bound of built-in icon indices
// in this package.
func BuiltInIconCount() int { return int(iconCount) }

// IconGlyphKey identifies an icon's raster, including its local reflection.
func IconGlyphKey(icon Icon, size float32, mirrored bool) scene.GlyphKey {
	glyph := uint32(icon)
	if mirrored {
		glyph |= mirroredIcon
	}
	return scene.GlyphKey{Face: IconFace, Glyph: glyph, Size: size}
}

type pt struct{ x, y float32 }

// iconShape is a design on a 24-unit grid, stroked 2 units wide with round
// caps and joins as SVG strokes it (the style of Lucide icons). It is a list
// of subpaths: ops holds one byte per path command and args the commands'
// arguments in order:
//
//	M x y                start a subpath at (x, y)
//	L x y                line to (x, y)
//	A cx cy r sweep x y  circular arc around (cx, cy) to (x, y), turning
//	                     sweep degrees, clockwise on screen (+y down) when
//	                     positive
//	Q cx cy x y          quadratic Bézier curve to (x, y)
//	C x1 y1 x2 y2 x y    cubic Bézier curve to (x, y)
//	Z                    close the subpath
//	O cx cy r            circle, a closed subpath of its own
//
// Every subpath starts with M or O, and only M or O follows Z.
type iconShape struct {
	ops  string
	args []float32
}

// iconStroke is the stroke width in physical pixels for an icon of size px:
// 2 grid units, rounded to whole pixels so that, with the points snapped by
// iconSnap, horizontal and vertical strokes are crisp.
func iconStroke(size float32) float32 { return max(1, float32(math.Round(float64(size/12)))) }

// iconSnap moves v so that a stroke of half-width hw centered on it starts
// on a pixel boundary.
func iconSnap(v, hw float32) float32 { return float32(math.Round(float64(v-hw))) + hw }

// iconTolerance is how far, in pixels, the flattened centerline and the
// outline's round joins and caps may sag from the true curves (ADR-093
// §4.2).
const iconTolerance = 0.02

// rasterizeIcon renders an icon glyph. The mask covers the icon square,
// shifted right by the subpixel phase; its origin is the glyph position.
//
// Following ADR-093 §4.4, the centerline is snapped (iconSnap) and
// flattened, paint.StrokeOutline outlines it as SVG strokes it, and
// paint.CoverageUnion fills the outline once, so overlapping parts of the
// stroke are covered once. No trigonometric function is called and every
// product feeding a sum is rounded explicitly (D1108), so the mask is the
// same on every architecture.
func rasterizeIcon(key scene.GlyphKey) (*image.Alpha, int, int, bool) {
	icon := key.Glyph &^ mirroredIcon
	if icon == 0 || icon >= uint32(iconCount) || !(key.Size > 0) || key.Size > maxMask {
		return nil, 0, 0, false
	}
	size := key.Size
	sub := float32(float32(key.SubX%scene.SubpixelPhases) / scene.SubpixelPhases)
	n := int(math.Ceil(float64(size+sub))) + 1 // snapping may move ink half a pixel
	hw := float32(iconStroke(size) / 2)
	b := iconBuilders.Get().(*iconBuilder)
	b.init(size/24, hw, sub, key.Glyph&mirroredIcon != 0)
	b.build(icons[icon])
	b.shape.Pts, b.shape.Ends = b.shape.Pts[:0], b.shape.Ends[:0]
	paint.StrokeOutline(&b.shape, b.cs, paint.StrokeStyle{
		Width: float64(2 * hw), Cap: paint.CapRound, Join: paint.JoinRound,
	}, iconTolerance)
	mask := paint.CoverageUnion(&b.shape, image.Rect(0, 0, n, n))
	iconBuilders.Put(b)
	return mask, 0, 0, mask != nil
}

// iconBuilder flattens an iconShape's snapped centerline to contours in
// pixels. Its slices are scratch reused through iconBuilders.
type iconBuilder struct {
	s, hw, sub float32
	mirrored   bool
	pts        []paint.Pt
	starts     []int  // index in pts of each subpath's first point
	closed     []bool // whether each subpath is closed
	cs         []paint.Contour
	shape      paint.Shape
}

var iconBuilders = sync.Pool{New: func() any { return new(iconBuilder) }}

func (b *iconBuilder) init(s, hw, sub float32, mirrored bool) {
	b.s, b.hw, b.sub, b.mirrored = s, hw, sub, mirrored
	b.pts, b.starts, b.closed, b.cs = b.pts[:0], b.starts[:0], b.closed[:0], b.cs[:0]
}

// mirror reflects a grid x coordinate when the icon is mirrored.
func (b *iconBuilder) mirror(x float32) float32 {
	if b.mirrored {
		return 24 - x
	}
	return x
}

// at returns the snapped pixel position of grid point p.
func (b *iconBuilder) at(p pt) pt {
	return pt{iconSnap(float32(b.mirror(p.x)*b.s), b.hw) + b.sub, iconSnap(float32(p.y*b.s), b.hw)}
}

// rawAt returns the unsnapped pixel position of grid point p.
func (b *iconBuilder) rawAt(p pt) pt {
	return pt{float32(b.mirror(p.x)*b.s) + b.sub, float32(p.y * b.s)}
}

// offset is how far snapping moves p. Curve control points are not snapped
// but move with their endpoints, so curves keep their shape and tangents
// where they meet snapped lines.
func (b *iconBuilder) offset(p pt) pt {
	snapped, raw := b.at(p), b.rawAt(p)
	return pt{snapped.x - raw.x, snapped.y - raw.y}
}

func (b *iconBuilder) add(p pt) {
	b.pts = append(b.pts, paint.Pt{X: float64(p.x), Y: float64(p.y)})
}

func (b *iconBuilder) begin() {
	b.starts = append(b.starts, len(b.pts))
	b.closed = append(b.closed, false)
}

// build flattens shape into b.cs.
func (b *iconBuilder) build(shape iconShape) {
	args := shape.args
	var cur, start pt
	for i := 0; i < len(shape.ops); i++ {
		switch shape.ops[i] {
		case 'M':
			cur = pt{args[0], args[1]}
			start = cur
			b.begin()
			b.add(b.at(cur))
			args = args[2:]
		case 'L':
			cur = pt{args[0], args[1]}
			b.add(b.at(cur))
			args = args[2:]
		case 'A':
			end := pt{args[4], args[5]}
			b.arc(cur, pt{args[0], args[1]}, args[2], args[3], end)
			cur = end
			args = args[6:]
		case 'Q':
			end := pt{args[2], args[3]}
			b.quad(cur, pt{args[0], args[1]}, end)
			cur = end
			args = args[4:]
		case 'C':
			end := pt{args[4], args[5]}
			b.cubic(cur, pt{args[0], args[1]}, pt{args[2], args[3]}, end)
			cur = end
			args = args[6:]
		case 'Z':
			b.closed[len(b.closed)-1] = true
			cur = start
		case 'O':
			b.circle(pt{args[0], args[1]}, args[2])
			args = args[3:]
		}
	}
	for i, s := range b.starts {
		e := len(b.pts)
		if i+1 < len(b.starts) {
			e = b.starts[i+1]
		}
		b.cs = append(b.cs, paint.Contour{Pts: b.pts[s:e:e], Closed: b.closed[i]})
	}
}

// arcSteps returns how many equal steps of at most a quarter turn flatten
// an arc of radius r pixels turning sweep radians, so that chords sag at
// most iconTolerance: a chord of angle θ sags r·(1-cos(θ/2)) < r·θ²/8.
func arcSteps(r, sweep float64) int {
	sweep = math.Abs(sweep)
	n := math.Ceil(sweep / (math.Pi / 4))
	if r > 0 {
		n = max(n, math.Ceil(sweep/(2*math.Sqrt(2*iconTolerance/r))))
	}
	return max(1, int(min(n, 1024)))
}

// sinCos returns sin x and cos x for |x| <= π/4 from their Taylor series,
// with an error below 1e-13 and, unlike math.Sin and math.Cos, the same
// result on every architecture.
func sinCos(x float64) (sin, cos float64) {
	x2 := float64(x * x)
	s, c := 1.0, 1.0
	for k := 7; k >= 1; k-- {
		s = 1 - float64(x2*s)/float64((2*k)*(2*k+1))
		c = 1 - float64(x2*c)/float64((2*k-1)*(2*k))
	}
	return float64(x * s), c
}

// arc adds the circular arc around c with radius r grid units from p0 to
// p1, turning sweep degrees, without its start point. Its ends are the
// snapped endpoints; the offsets between them and the circle blend linearly
// along the arc, so arcs meet snapped lines seamlessly.
func (b *iconBuilder) arc(p0, c pt, r, sweep float32, p1 pt) {
	start, end := b.at(p0), b.at(p1)
	// Unit vectors from the center to the endpoints, mirrored like them.
	ux, uy, ok0 := unit(b.mirror(p0.x)-b.mirror(c.x), p0.y-c.y)
	vx, vy, ok1 := unit(b.mirror(p1.x)-b.mirror(c.x), p1.y-c.y)
	if !ok0 || !ok1 || !(r > 0) || sweep == 0 {
		b.add(end)
		return
	}
	phi := float64(sweep) * (math.Pi / 180)
	if b.mirrored {
		phi = -phi
	}
	rad := float64(float64(r) * float64(b.s))
	n := arcSteps(rad, phi)
	sinPhi, cosPhi := sinCos(phi / float64(n))
	center := b.rawAt(c)
	cx, cy := float64(center.x), float64(center.y)
	e0x := float64(start.x) - (cx + float64(rad*ux))
	e0y := float64(start.y) - (cy + float64(rad*uy))
	e1x := float64(end.x) - (cx + float64(rad*vx))
	e1y := float64(end.y) - (cy + float64(rad*vy))
	for i := 1; i < n; i++ {
		ux, uy = float64(ux*cosPhi)-float64(uy*sinPhi), float64(ux*sinPhi)+float64(uy*cosPhi)
		t := float64(i) / float64(n)
		b.pts = append(b.pts, paint.Pt{
			X: cx + float64(rad*ux) + float64((1-t)*e0x) + float64(t*e1x),
			Y: cy + float64(rad*uy) + float64((1-t)*e0y) + float64(t*e1y),
		})
	}
	b.add(end)
}

// unit returns (x, y) scaled to unit length, and false for (0, 0).
func unit(x, y float32) (float64, float64, bool) {
	fx, fy := float64(x), float64(y)
	l := math.Sqrt(float64(fx*fx) + float64(fy*fy))
	if !(l > 0) {
		return 0, 0, false
	}
	return fx / l, fy / l, true
}

// circle adds the circle around c with radius r grid units as a closed
// subpath. Its center is snapped like a point. An even number of points
// starting at angle 0 makes the polygon symmetric under mirroring.
func (b *iconBuilder) circle(c pt, r float32) {
	b.begin()
	b.closed[len(b.closed)-1] = true
	center := b.at(c)
	cx, cy := float64(center.x), float64(center.y)
	rad := float64(float64(r) * float64(b.s))
	if !(rad > 0) {
		b.add(center)
		return
	}
	n := arcSteps(rad, 2*math.Pi)
	n += n & 1
	sinPhi, cosPhi := sinCos(2 * math.Pi / float64(n))
	ux, uy := 1.0, 0.0
	for range n {
		b.pts = append(b.pts, paint.Pt{X: cx + float64(rad*ux), Y: cy + float64(rad*uy)})
		ux, uy = float64(ux*cosPhi)-float64(uy*sinPhi), float64(ux*sinPhi)+float64(uy*cosPhi)
	}
}

// curveSteps returns how many equal parameter steps flatten a Bézier curve
// whose second derivative is at most d2 pixels long: a chord over a
// parameter step h sags at most d2·h²/8 from the curve.
func curveSteps(d2 float64) int {
	n := math.Ceil(math.Sqrt(d2 / (8 * iconTolerance)))
	return max(1, int(min(n, 1024)))
}

// quad adds the quadratic Bézier curve p0–ctrl–p1 without its start point.
func (b *iconBuilder) quad(p0, ctrl, p1 pt) {
	start, end := b.at(p0), b.at(p1)
	d0, d1, c := b.offset(p0), b.offset(p1), b.rawAt(ctrl)
	c = pt{c.x + float32((d0.x+d1.x)/2), c.y + float32((d0.y+d1.y)/2)}
	x0, y0 := float64(start.x), float64(start.y)
	x1, y1 := float64(c.x), float64(c.y)
	x2, y2 := float64(end.x), float64(end.y)
	// B'' = 2·(P0 - 2·P1 + P2).
	n := curveSteps(2 * length(x0-float64(2*x1)+x2, y0-float64(2*y1)+y2))
	for i := 1; i < n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		b0, b1, b2 := float64(u*u), float64(float64(2*u)*t), float64(t*t)
		b.pts = append(b.pts, paint.Pt{
			X: float64(b0*x0) + float64(b1*x1) + float64(b2*x2),
			Y: float64(b0*y0) + float64(b1*y1) + float64(b2*y2),
		})
	}
	b.add(end)
}

// cubic adds the cubic Bézier curve p0–c1–c2–p1 without its start point.
func (b *iconBuilder) cubic(p0, c1, c2, p1 pt) {
	start, end := b.at(p0), b.at(p1)
	d0, d1 := b.offset(p0), b.offset(p1)
	k1, k2 := b.rawAt(c1), b.rawAt(c2)
	k1 = pt{k1.x + d0.x, k1.y + d0.y}
	k2 = pt{k2.x + d1.x, k2.y + d1.y}
	x0, y0 := float64(start.x), float64(start.y)
	x1, y1 := float64(k1.x), float64(k1.y)
	x2, y2 := float64(k2.x), float64(k2.y)
	x3, y3 := float64(end.x), float64(end.y)
	// B'' = 6·((1-t)·(P0 - 2·P1 + P2) + t·(P1 - 2·P2 + P3)) is largest at an
	// end.
	n := curveSteps(6 * max(
		length(x0-float64(2*x1)+x2, y0-float64(2*y1)+y2),
		length(x1-float64(2*x2)+x3, y1-float64(2*y2)+y3)))
	for i := 1; i < n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		uu, tt := float64(u*u), float64(t*t)
		b0, b1 := float64(uu*u), float64(float64(3*uu)*t)
		b2, b3 := float64(float64(3*u)*tt), float64(tt*t)
		b.pts = append(b.pts, paint.Pt{
			X: float64(b0*x0) + float64(b1*x1) + float64(b2*x2) + float64(b3*x3),
			Y: float64(b0*y0) + float64(b1*y1) + float64(b2*y2) + float64(b3*y3),
		})
	}
	b.add(end)
}

func length(x, y float64) float64 { return math.Sqrt(float64(x*x) + float64(y*y)) }
