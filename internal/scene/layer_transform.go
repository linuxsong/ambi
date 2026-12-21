package scene

import "math"

// NearPlane is the smallest homogeneous w at which a transformed layer
// draws: the part of a layer whose w' is below it is behind the viewer's
// near plane and not drawn. The renderer clips at the same plane.
const NearPlane = 1e-3

// edgeOnRatio is the normalized projected area below which a layer is seen
// edge-on (see LayerTransform.Degenerate): 2|det J| / |J|², for the
// Jacobian J of the projection at the layer's origin, is 2σ₁σ₂/(σ₁²+σ₂²),
// 1 for a similarity and about 2/κ for a large condition number κ. 1e-4
// keeps RotationY(89.99°) visible and hides RotationY(90°), whose ratio is
// rounding error.
const edgeOnRatio = 1e-4

// maxProjected bounds the coordinates ProjectRect returns, so that layers
// reaching towards the vanishing line keep finite bounds.
const maxProjected = 1 << 30

// LayerTransform is a layer's general plane transform: a 2D projective map
// (homography) such as a 3D rotation under perspective projects a flat
// layer by. It is stored in Scene.LayerTransforms and referenced by
// Layer.TransformPlusOne. H maps a content point p of the layer to the
// homogeneous point (x', y', w') = H·(p.X−o.X, p.Y−o.Y, 1), row-major, for
// the layer's Origin o, and the layer composites p at o + (x'/w', y'/w').
// The parts with w' < NearPlane are behind the viewer and not drawn.
//
// NewLayerTransform derives it from the full 4×4 matrix, which alone
// decides the facing: whatever holds only H must not recompute it.
type LayerTransform struct {
	H [9]float32
	// Perspective reports whether H is not affine: h20 or h21 is not
	// zero, or h22 is not one.
	Perspective bool
	// BackfaceHidden hides the layer when it faces away from the viewer.
	BackfaceHidden bool
	// FrontFacing reports whether the layer faces the viewer.
	FrontFacing bool
	// Degenerate reports whether the layer is seen edge-on, or H is not
	// finite or not invertible: the layer shows nothing.
	Degenerate bool
}

// NewLayerTransform returns the transform of a layer whose content plane
// z = 0 is transformed by the row-major 4×4 matrix m about the layer's
// origin, in the coordinates the layer's Bounds and Origin are given in,
// perspective included, with +z towards the viewer. H keeps m's rows and
// columns 0, 1 and 3. The layer faces away from the viewer when
// cof₃₃(m)·det(m) < 0, where the cofactor cof₃₃(m) is det(H) (Chromium's
// IsBackFaceVisible); a singular m faces the viewer. So Scale(−1, 1) faces
// the viewer and RotationY(π), with the same H, does not.
func NewLayerTransform(m [16]float64, backfaceHidden bool) LayerTransform {
	h := [9]float64{m[0], m[1], m[3], m[4], m[5], m[7], m[12], m[13], m[15]}
	t := LayerTransform{BackfaceHidden: backfaceHidden}
	for i, v := range h {
		t.H[i] = float32(v)
	}
	t.Perspective = h[6] != 0 || h[7] != 0 || h[8] != 1
	det := det3(h)
	if d := det4(m); d != 0 && det*d < 0 {
		t.FrontFacing = false
	} else {
		t.FrontFacing = true
	}
	t.Degenerate = !t.finite() || edgeOn(t.h64())
	return t
}

// Hidden reports whether a layer with transform t shows nothing: it is
// degenerate, or faces away from the viewer with its back face hidden.
func (t *LayerTransform) Hidden() bool {
	return t.Degenerate || (t.BackfaceHidden && !t.FrontFacing)
}

// hFinite reports whether all entries of t.H are finite float32 values.
func (t *LayerTransform) hFinite() bool {
	for _, v := range t.H {
		if !finite32(v) {
			return false
		}
	}
	return true
}

// Map returns where a layer with transform t and the given origin
// composites content point p, and false when p is behind the near plane.
func (t *LayerTransform) Map(origin, p Point) (Point, bool) {
	if !t.hFinite() {
		return Point{}, false
	}
	h := t.h64()
	dx, dy := float64(p.X)-float64(origin.X), float64(p.Y)-float64(origin.Y)
	x, y, w := h[0]*dx+h[1]*dy+h[2], h[3]*dx+h[4]*dy+h[5], h[6]*dx+h[7]*dy+h[8]
	if !(w >= NearPlane) {
		return Point{}, false
	}
	px, py := float32(float64(origin.X)+x/w), float32(float64(origin.Y)+y/w)
	if !finite32(px) || !finite32(py) {
		return Point{}, false
	}
	return Point{px, py}, true
}

// Unmap returns the content point that a layer with transform t and the
// given origin composites at q, and false when there is none in front of
// the near plane or t is not invertible.
func (t *LayerTransform) Unmap(origin, q Point) (Point, bool) {
	inv, ok := invert3(t.h64())
	if !ok {
		return Point{}, false
	}
	dx, dy := float64(q.X)-float64(origin.X), float64(q.Y)-float64(origin.Y)
	u, v, s := inv[0]*dx+inv[1]*dy+inv[2], inv[3]*dx+inv[4]*dy+inv[5], inv[6]*dx+inv[7]*dy+inv[8]
	// s is 1/w' of the content point.
	if !(s > 0) || s*NearPlane > 1 {
		return Point{}, false
	}
	px, py := float32(float64(origin.X)+u/s), float32(float64(origin.Y)+v/s)
	if !finite32(px) || !finite32(py) {
		return Point{}, false
	}
	return Point{px, py}, true
}

// ProjectRect returns the bounding box of where a layer with transform t
// and the given origin composites the content rectangle r: the part of r
// in front of the near plane, projected. It is empty when no part of r is
// in front, and its coordinates are finite.
func (t *LayerTransform) ProjectRect(origin Point, r Rect) Rect {
	if !t.hFinite() {
		return Rect{}
	}
	h := t.h64()
	var pg polygon
	if !pg.rect(origin, r) {
		return Rect{}
	}
	pg.clip(h[6], h[7], h[8]-NearPlane)
	if pg.n < 3 {
		return Rect{}
	}
	inf := math.Inf(1)
	x0, y0, x1, y1 := inf, inf, -inf, -inf
	for _, p := range pg.p[:pg.n] {
		w := max(h[6]*p[0]+h[7]*p[1]+h[8], NearPlane)
		x, y := (h[0]*p[0]+h[1]*p[1]+h[2])/w, (h[3]*p[0]+h[4]*p[1]+h[5])/w
		if !finite64(x) || !finite64(y) {
			return Rect{}
		}
		x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
	}
	ox, oy := float64(origin.X), float64(origin.Y)
	if !finite64(ox+x0) || !finite64(ox+x1) || !finite64(oy+y0) || !finite64(oy+y1) {
		return Rect{}
	}
	x0, x1 = clampProjected(ox+x0), clampProjected(ox+x1)
	y0, y1 = clampProjected(oy+y0), clampProjected(oy+y1)
	return Rect{float32(x0), float32(y0), float32(x1 - x0), float32(y1 - y0)}
}

// visible returns the part of the content rectangle bounds that a layer
// with transform t and the given origin samples when compositing inside
// clip: bounds cut by the near plane and by the clip's four sides grown by
// a pixel, each a half-plane linear in the content point
// (x' − (x₀ − o.X)·w' ≥ 0 for the left side x₀ once w' > 0), then grown by
// the linear filter's footprint and rounded out to the texel grid, so that
// every texel a composited pixel reads is drawn whole. No point is mapped
// back from the target, so nothing reaches infinity.
func (t *LayerTransform) visible(origin Point, bounds, clip Rect) Rect {
	if t.Hidden() {
		return Rect{}
	}
	h := t.h64()
	var pg polygon
	if !pg.rect(origin, bounds) {
		return Rect{}
	}
	pg.clip(h[6], h[7], h[8]-NearPlane)
	c := clip.Inset(-1)
	ox, oy := float64(origin.X), float64(origin.Y)
	l, r := float64(c.X)-ox, float64(c.X)+float64(c.W)-ox
	top, bottom := float64(c.Y)-oy, float64(c.Y)+float64(c.H)-oy
	pg.clip(h[0]-l*h[6], h[1]-l*h[7], h[2]-l*h[8])       // x' ≥ l·w'
	pg.clip(r*h[6]-h[0], r*h[7]-h[1], r*h[8]-h[2])       // x' ≤ r·w'
	pg.clip(h[3]-top*h[6], h[4]-top*h[7], h[5]-top*h[8]) // y' ≥ top·w'
	pg.clip(bottom*h[6]-h[3], bottom*h[7]-h[4], bottom*h[8]-h[5])
	if pg.n < 3 {
		return Rect{}
	}
	inf := math.Inf(1)
	x0, y0, x1, y1 := inf, inf, -inf, -inf
	for _, p := range pg.p[:pg.n] {
		x0, y0, x1, y1 = min(x0, p[0]), min(y0, p[1]), max(x1, p[0]), max(y1, p[1])
	}
	// A pixel sampling content point p reads the texels within one texel
	// of p. Layers are rasterized at one texel per unit of bounds, whose
	// integer grid is the texel grid.
	const footprint = 1
	x0, x1 = math.Floor(ox+x0-footprint), math.Ceil(ox+x1+footprint)
	y0, y1 = math.Floor(oy+y0-footprint), math.Ceil(oy+y1+footprint)
	if !finite64(x0) || !finite64(x1) || !finite64(y0) || !finite64(y1) {
		return Rect{}
	}
	return Rect{float32(x0), float32(y0), float32(x1 - x0), float32(y1 - y0)}.Intersect(bounds)
}

// finite reports whether every entry of H is finite and its inverse in
// float32, as the renderer computes it, is too.
func (t *LayerTransform) finite() bool {
	for _, v := range t.H {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	inv, ok := invert3(t.h64())
	if !ok {
		return false
	}
	for _, v := range inv {
		if f := float32(v); math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return false
		}
	}
	return true
}

// fold makes t apply after compositing's own scale k and clockwise
// rotation r about the origin: H becomes H·diag(k·R(r), 1). The facing
// and the edge-on ratio do not change (det k·R(r) > 0).
func (t *LayerTransform) fold(k, r float32) {
	h := t.h64()
	sin, cos := math.Sincos(float64(r))
	a, b := float64(k)*cos, float64(k)*sin
	for row := 0; row < 9; row += 3 {
		x, y := h[row], h[row+1]
		t.H[row], t.H[row+1] = float32(x*a+y*b), float32(-x*b+y*a)
	}
}

// conjugate carries t over a uniform scale s of the scene's coordinates:
// H becomes B·H·B⁻¹ for B = diag(s, s, 1), so that w' and the facing stay.
// Translations commute with H, which is relative to the origin.
func (t *LayerTransform) conjugate(s float32) {
	t.H[2], t.H[5] = t.H[2]*s, t.H[5]*s
	t.H[6], t.H[7] = t.H[6]/s, t.H[7]/s
}

func (t *LayerTransform) h64() [9]float64 {
	var h [9]float64
	for i, v := range t.H {
		h[i] = float64(v)
	}
	return h
}

// edgeOn reports whether the plane the invertible H projects is seen
// edge-on. With the origin in front of the near plane it compares the
// normalized area of the projection's Jacobian there, J = (A·h22 −
// t·gᵀ)/h22² for H = [A t; gᵀ h22], with edgeOnRatio: 2|det J|/|J|² =
// 2·h22·|det H| / |A·h22 − t·gᵀ|², invariant under a uniform scale or a
// rotation of either side. A layer whose origin is behind the near plane
// is not edge-on: the part in front is seen at an angle.
func edgeOn(h [9]float64) bool {
	h22 := h[8]
	if !(h22 >= NearPlane) {
		return false
	}
	det := det3(h)
	j00, j01 := h[0]*h22-h[2]*h[6], h[1]*h22-h[2]*h[7]
	j10, j11 := h[3]*h22-h[5]*h[6], h[4]*h22-h[5]*h[7]
	n := j00*j00 + j01*j01 + j10*j10 + j11*j11
	return !(2*h22*math.Abs(det) >= edgeOnRatio*n)
}

func det3(h [9]float64) float64 {
	return h[0]*(h[4]*h[8]-h[5]*h[7]) - h[1]*(h[3]*h[8]-h[5]*h[6]) + h[2]*(h[3]*h[7]-h[4]*h[6])
}

func det4(m [16]float64) float64 {
	s0, s1, s2 := m[0]*m[5]-m[4]*m[1], m[0]*m[6]-m[4]*m[2], m[0]*m[7]-m[4]*m[3]
	s3, s4, s5 := m[1]*m[6]-m[5]*m[2], m[1]*m[7]-m[5]*m[3], m[2]*m[7]-m[6]*m[3]
	c5, c4, c3 := m[10]*m[15]-m[14]*m[11], m[9]*m[15]-m[13]*m[11], m[9]*m[14]-m[13]*m[10]
	c2, c1, c0 := m[8]*m[15]-m[12]*m[11], m[8]*m[14]-m[12]*m[10], m[8]*m[13]-m[12]*m[9]
	return s0*c5 - s1*c4 + s2*c3 + s3*c2 - s4*c1 + s5*c0
}

// invert3 returns h⁻¹, and false when h is singular or not finite. The
// inverse of an h with float32 entries is finite in float64.
func invert3(h [9]float64) ([9]float64, bool) {
	adj := [9]float64{
		h[4]*h[8] - h[5]*h[7], h[2]*h[7] - h[1]*h[8], h[1]*h[5] - h[2]*h[4],
		h[5]*h[6] - h[3]*h[8], h[0]*h[8] - h[2]*h[6], h[2]*h[3] - h[0]*h[5],
		h[3]*h[7] - h[4]*h[6], h[1]*h[6] - h[0]*h[7], h[0]*h[4] - h[1]*h[3],
	}
	det := h[0]*adj[0] + h[1]*adj[3] + h[2]*adj[6]
	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return adj, false
	}
	for i := range adj {
		adj[i] /= det
		if !finite64(adj[i]) {
			return adj, false
		}
	}
	return adj, true
}

func clampProjected(v float64) float64 { return min(max(v, -maxProjected), maxProjected) }

// maxPolygon is the most vertices a polygon keeps: a rectangle cut by the
// near plane and a clip's four sides, each cut adding at most one vertex to
// a convex polygon.
const maxPolygon = 9

// polygon is a convex polygon in content coordinates relative to a layer's
// origin, cut by half-planes in place.
type polygon struct {
	n int
	p [maxPolygon][2]float64
}

// rect sets pg to r relative to origin, and reports whether r is finite
// and not empty.
func (pg *polygon) rect(origin Point, r Rect) bool {
	x0, y0 := float64(r.X)-float64(origin.X), float64(r.Y)-float64(origin.Y)
	x1, y1 := x0+float64(r.W), y0+float64(r.H)
	if !(x1 > x0) || !(y1 > y0) || math.IsInf(x1-x0, 0) || math.IsInf(y1-y0, 0) ||
		math.IsInf(x0, 0) || math.IsInf(y0, 0) {
		pg.n = 0
		return false
	}
	pg.n = 4
	pg.p[0], pg.p[1], pg.p[2], pg.p[3] = [2]float64{x0, y0}, [2]float64{x1, y0}, [2]float64{x1, y1}, [2]float64{x0, y1}
	return true
}

// clip keeps the part of pg where a·x + b·y + c ≥ 0 (Sutherland–Hodgman).
// A vertex on the line is kept and adds no crossing, so a convex polygon
// gains at most one vertex. Vertices past maxPolygon, which only rounding
// on a nearly degenerate polygon could produce, are dropped.
func (pg *polygon) clip(a, b, c float64) {
	var out [maxPolygon][2]float64
	m := 0
	add := func(v [2]float64) {
		if m < maxPolygon {
			out[m] = v
			m++
		}
	}
	for i := 0; i < pg.n; i++ {
		p, q := pg.p[i], pg.p[(i+1)%pg.n]
		fp, fq := a*p[0]+b*p[1]+c, a*q[0]+b*q[1]+c
		if fp >= 0 {
			add(p)
		}
		if fp > 0 && fq < 0 || fp < 0 && fq > 0 {
			diff := fp - fq
			s := fp / diff
			if !finite64(diff) {
				s = (0.5 * fp) / (0.5*fp - 0.5*fq)
			}
			if finite64(s) {
				vx := p[0] + s*(q[0]-p[0])
				vy := p[1] + s*(q[1]-p[1])
				if finite64(vx) && finite64(vy) {
					add([2]float64{vx, vy})
				}
			}
		}
	}
	pg.n, pg.p = m, out
}
