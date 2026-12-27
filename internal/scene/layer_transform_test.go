package scene

import (
	"math"
	"testing"
	"unsafe"
)

// mul4 returns the row-major product of 4×4 matrices, applied right to left.
func mul4(ms ...[16]float64) [16]float64 {
	r := [16]float64{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}
	for _, m := range ms {
		var p [16]float64
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				for k := 0; k < 4; k++ {
					p[i*4+j] += r[i*4+k] * m[k*4+j]
				}
			}
		}
		r = p
	}
	return r
}

// perspective4 is CSS perspective(d): w = 1 − z/d.
func perspective4(d float64) [16]float64 {
	return [16]float64{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, -1 / d, 1}
}

// rotateY4 is CSS rotateY(a).
func rotateY4(a float64) [16]float64 {
	sin, cos := math.Sincos(a)
	return [16]float64{cos, 0, sin, 0, 0, 1, 0, 0, -sin, 0, cos, 0, 0, 0, 0, 1}
}

// rotateX4 is CSS rotateX(a).
func rotateX4(a float64) [16]float64 {
	sin, cos := math.Sincos(a)
	return [16]float64{1, 0, 0, 0, 0, cos, -sin, 0, 0, sin, cos, 0, 0, 0, 0, 1}
}

func translate4(x, y, z float64) [16]float64 {
	return [16]float64{1, 0, 0, x, 0, 1, 0, y, 0, 0, 1, z, 0, 0, 0, 1}
}

func scale4(x, y, z float64) [16]float64 {
	return [16]float64{x, 0, 0, 0, 0, y, 0, 0, 0, 0, z, 0, 0, 0, 0, 1}
}

func deg(a float64) float64 { return a * math.Pi / 180 }

// apply4 maps content point p of a layer with origin o by m, about o.
func apply4(m [16]float64, o, p Point) (Point, float64) {
	x, y := float64(p.X)-float64(o.X), float64(p.Y)-float64(o.Y)
	X, Y, W := m[0]*x+m[1]*y+m[3], m[4]*x+m[5]*y+m[7], m[12]*x+m[13]*y+m[15]
	return Point{float32(float64(o.X) + X/W), float32(float64(o.Y) + Y/W)}, W
}

func nearPoint(a, b Point, tol float64) bool {
	return math.Abs(float64(a.X-b.X)) <= tol && math.Abs(float64(a.Y-b.Y)) <= tol
}

func finiteRect(r Rect) bool {
	for _, v := range [4]float32{r.X, r.Y, r.W, r.H} {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

// Layer stays at 44 bytes (ADR-091 §4.4): TransformPlusOne fills four of
// them and the segment flag the rest.
func TestLayerSize(t *testing.T) {
	if got := unsafe.Sizeof(Layer{}); got != 44 {
		t.Fatalf("Layer is %d bytes, want 44", got)
	}
}

// NewLayerTransform keeps H from the full matrix and takes the facing from
// it alone: Scale(−1, 1) and RotationY(π) have the same H and opposite
// facings. A layer seen edge-on, or whose H or inverse is not finite in
// float32, is degenerate.
func TestNewLayerTransform(t *testing.T) {
	for _, c := range []struct {
		name                           string
		m                              [16]float64
		perspective, front, degenerate bool
		hiddenWithBackfaceHidden       bool
	}{
		{"identity", mul4(), false, true, false, false},
		{"rotateY 45 perspective", mul4(perspective4(800), rotateY4(deg(45))), true, true, false, false},
		{"rotateY 89 perspective", mul4(perspective4(800), rotateY4(deg(89))), true, true, false, false},
		{"rotateY 89.99", mul4(rotateY4(deg(89.99))), false, true, false, false},
		{"rotateY 90 perspective", mul4(perspective4(800), rotateY4(deg(90))), true, true, true, true},
		{"rotateY 135 perspective", mul4(perspective4(800), rotateY4(deg(135))), true, false, false, true},
		{"rotateY 180", mul4(rotateY4(math.Pi)), false, false, false, true},
		{"scale -1 1", mul4(scale4(-1, 1, 1)), false, true, false, false},
		{"scale -1 1 rotateY 180", mul4(scale4(-1, 1, 1), rotateY4(math.Pi)), false, false, false, true}, // H is I
		{"flat z", mul4(scale4(1, 1, 0)), false, true, false, false},
		{"singular", mul4(scale4(0, 1, 1)), false, true, true, true},
		// Singular but for rounding: seen edge-on.
		{"nearly singular", [16]float64{1, 1.0 / 3, 0, 0, 3, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}, false, true, true, true},
		// The origin is behind the near plane, the layer's right part in
		// front: the projected area at the origin does not apply.
		{"origin behind", mul4(perspective4(100), rotateY4(deg(60)), translate4(-300, 0, 0)), true, true, false, false},
		{"not finite", translate4(math.NaN(), 0, 0), false, true, true, true},
		{"overflows float32", mul4(scale4(1e39, 1, 1)), false, true, true, true},
		{"inverse overflows float32", mul4(scale4(1e-40, 1e-40, 1)), false, true, true, true},
	} {
		lt := NewLayerTransform(c.m, false)
		if lt.Perspective != c.perspective || lt.FrontFacing != c.front || lt.Degenerate != c.degenerate {
			t.Errorf("%s: perspective %v front %v degenerate %v, want %v %v %v", c.name,
				lt.Perspective, lt.FrontFacing, lt.Degenerate, c.perspective, c.front, c.degenerate)
		}
		if lt.Hidden() != c.degenerate {
			t.Errorf("%s: Hidden %v without BackfaceHidden", c.name, lt.Hidden())
		}
		if lt := NewLayerTransform(c.m, true); !lt.BackfaceHidden || lt.Hidden() != c.hiddenWithBackfaceHidden {
			t.Errorf("%s: Hidden %v with BackfaceHidden, want %v", c.name, lt.Hidden(), c.hiddenWithBackfaceHidden)
		}
	}
	m := mul4(perspective4(600), translate4(3, 4, 5), rotateY4(0.3))
	lt := NewLayerTransform(m, false)
	want := [9]float32{float32(m[0]), float32(m[1]), float32(m[3]), float32(m[4]), float32(m[5]), float32(m[7]), float32(m[12]), float32(m[13]), float32(m[15])}
	if lt.H != want {
		t.Fatalf("H = %v, want %v", lt.H, want)
	}
}

// Map agrees with the full matrix, Unmap inverts it, and points behind
// the near plane map nowhere.
func TestLayerTransformMapUnmap(t *testing.T) {
	o := Point{37, -12}
	for _, m := range [][16]float64{
		mul4(),
		mul4(perspective4(500), rotateY4(deg(30))),
		mul4(perspective4(400), translate4(20, -10, 50), rotateX4(deg(-40)), rotateY4(deg(25))),
		mul4(perspective4(300), rotateY4(deg(75))),
		mul4(perspective4(150), rotateY4(deg(70))), // crosses the near plane
		mul4(scale4(-1, 1, 1), rotateY4(deg(20))),
	} {
		lt := NewLayerTransform(m, false)
		for x := float32(-200); x <= 200; x += 25 {
			for y := float32(-200); y <= 200; y += 25 {
				p := Point{o.X + x, o.Y + y}
				want, w := apply4(m, o, p)
				q, ok := lt.Map(o, p)
				if ok != (w >= NearPlane) {
					t.Fatalf("Map(%v) ok %v with w' %v", p, ok, w)
				}
				if !ok {
					if _, ok := lt.Unmap(o, want); ok {
						t.Fatalf("Unmap(%v) found a point in front for one behind", want)
					}
					continue
				}
				tol := 1e-4 * max(1, math.Abs(float64(want.X-o.X)), math.Abs(float64(want.Y-o.Y)))
				if !nearPoint(q, want, tol) {
					t.Fatalf("Map(%v) = %v, want %v", p, q, want)
				}
				back, ok := lt.Unmap(o, q)
				if !ok || !nearPoint(back, p, 2e-3*max(1, 1/w)) {
					t.Fatalf("Unmap(Map(%v)) = %v, %v (w' %v)", p, back, ok, w)
				}
			}
		}
	}
	singular := LayerTransform{}
	if _, ok := singular.Unmap(Point{}, Point{1, 1}); ok {
		t.Fatal("Unmap of a singular transform")
	}
}

// wPlane returns a transform that leaves x and y and has w' = a·x + b·y + c
// about the origin.
func wPlane(a, b, c float32) LayerTransform {
	return LayerTransform{H: [9]float32{1, 0, 0, 0, 1, 0, a, b, c}, Perspective: true, FrontFacing: true}
}

// ProjectRect cuts the rectangle at the near plane before projecting, for
// none to all four corners behind it, and stays finite.
func TestProjectRectNearPlane(t *testing.T) {
	r := Rect{0, 0, 100, 100}
	near := func(got, want float32) bool {
		return math.Abs(float64(got-want)) <= 1e-3*max(1, math.Abs(float64(want)))
	}
	for _, c := range []struct {
		name    string
		lt      LayerTransform
		behind  int
		x1, y1  float32 // bottom right of the projection; the top left is the origin
		corners int     // vertices of the cut polygon
	}{
		{"none", wPlane(0, 0, 1), 0, 100, 100, 4},
		{"none with perspective", wPlane(0.001, 0.002, 1), 0, 100 / 1.1, 100 / 1.2, 4},
		{"one", wPlane(-0.006, -0.006, 1), 1, 100 / NearPlane, 100 / NearPlane, 5},
		{"two", wPlane(-0.015, 0, 1), 2, (1 - NearPlane) / 0.015 / NearPlane, 100 / NearPlane, 4},
		{"three", wPlane(-0.008, -0.008, 0.5), 3, (0.5 - NearPlane) / 0.008 / NearPlane, (0.5 - NearPlane) / 0.008 / NearPlane, 3},
		{"four", wPlane(0, 0, -1), 4, 0, 0, 0},
	} {
		h := c.lt.h64()
		behind := 0
		for _, p := range [4][2]float64{{0, 0}, {100, 0}, {100, 100}, {0, 100}} {
			if h[6]*p[0]+h[7]*p[1]+h[8] < NearPlane {
				behind++
			}
		}
		if behind != c.behind {
			t.Fatalf("%s: %d corners behind, want %d", c.name, behind, c.behind)
		}
		var pg polygon
		pg.rect(Point{}, r)
		pg.clip(h[6], h[7], h[8]-NearPlane)
		if pg.n != c.corners {
			t.Fatalf("%s: cut to %d vertices, want %d", c.name, pg.n, c.corners)
		}
		got := c.lt.ProjectRect(Point{}, r)
		if !finiteRect(got) {
			t.Fatalf("%s: %+v not finite", c.name, got)
		}
		if c.behind == 4 {
			if got != (Rect{}) {
				t.Fatalf("%s: %+v, want empty", c.name, got)
			}
			continue
		}
		if got.X != 0 || got.Y != 0 || !near(got.W, c.x1) || !near(got.H, c.y1) {
			t.Fatalf("%s: %+v, want {0 0 %v %v}", c.name, got, c.x1, c.y1)
		}
	}
	// Projections reaching past the vanishing line are clamped.
	far, flat := wPlane(-0.5, 0, 1), wPlane(0, 0, 1)
	if got := far.ProjectRect(Point{}, Rect{0, 0, 2, 1e9}); !finiteRect(got) || got.H > maxProjected {
		t.Fatalf("far projection %+v", got)
	}
	if got := flat.ProjectRect(Point{}, Rect{0, 0, float32(math.Inf(1)), 1}); got != (Rect{}) {
		t.Fatalf("infinite rect projected to %+v", got)
	}
}

// A vertex on a cutting line is kept once and adds no crossing; a rectangle
// cut by five lines keeps all nine vertices; vertices past nine, which only
// a polygon that is not convex produces, are dropped.
func TestPolygonClip(t *testing.T) {
	var pg polygon
	pg.rect(Point{}, Rect{0, 0, 100, 100})
	pg.clip(-1, -1, 100) // x + y ≤ 100 through two corners
	if pg.n != 3 || pg.p[0] != [2]float64{0, 0} || pg.p[1] != [2]float64{100, 0} || pg.p[2] != [2]float64{0, 100} {
		t.Fatalf("cut through corners: %v", pg.p[:pg.n])
	}

	pg.rect(Point{}, Rect{0, 0, 100, 100})
	pg.clip(1, 1, -10)   // x + y ≥ 10
	pg.clip(-1, 1, 90)   // x − y ≤ 90
	pg.clip(-1, -1, 190) // x + y ≤ 190
	pg.clip(1, -1, 90)   // y − x ≤ 90
	if pg.n != 8 {
		t.Fatalf("four corner cuts: %d vertices", pg.n)
	}
	pg.clip(-2, 1, 189) // 2x − y ≤ 189 cuts the vertex (100, 10) of the octagon alone
	if pg.n != maxPolygon {
		t.Fatalf("five cuts: %d vertices, want %d", pg.n, maxPolygon)
	}

	// A zigzag crossed eight times needs thirteen vertices.
	pg.n = 9
	for i := range 9 {
		pg.p[i] = [2]float64{float64(i), float64(i%2) * 10}
	}
	pg.clip(0, -1, 5) // y ≤ 5
	if pg.n != maxPolygon {
		t.Fatalf("zigzag: %d vertices, want %d", pg.n, maxPolygon)
	}
	for _, p := range pg.p[:pg.n] {
		if p[1] > 5 {
			t.Fatalf("zigzag kept %v", p)
		}
	}
}

// visible bounds the filter footprint of every content point that
// composites inside the clip in front of the near plane, within the
// layer's bounds, on the texel grid, with no point mapped back from the
// target.
func TestLayerTransformVisible(t *testing.T) {
	o := Point{200, 150}
	bounds := Rect{100, 50.5, 200, 200}
	clip := Rect{120, 60, 150, 120}
	for _, m := range [][16]float64{
		mul4(perspective4(400), rotateY4(deg(60))),
		mul4(perspective4(150), rotateY4(deg(70))), // crosses the near plane
		mul4(perspective4(300), rotateX4(deg(-50)), rotateY4(deg(30))),
		mul4(rotateY4(deg(30))),
	} {
		lt := NewLayerTransform(m, false)
		vis := lt.visible(o, bounds, clip)
		if !finiteRect(vis) || vis.Empty() {
			t.Fatalf("visible %+v", vis)
		}
		if vis.Intersect(bounds) != vis {
			t.Fatalf("visible %+v outside the bounds %+v", vis, bounds)
		}
		onGrid := func(v, edge float32) bool { return v == float32(math.Round(float64(v))) || v == edge }
		if !onGrid(vis.X, bounds.X) || !onGrid(vis.Y, bounds.Y) || !onGrid(vis.X+vis.W, bounds.X+bounds.W) || !onGrid(vis.Y+vis.H, bounds.Y+bounds.H) {
			t.Fatalf("visible %+v off the texel grid within %+v", vis, bounds)
		}
		c := clip.Inset(-1)
		for x := bounds.X; x <= bounds.X+bounds.W; x += 2 {
			for y := bounds.Y; y <= bounds.Y+bounds.H; y += 2 {
				q, ok := lt.Map(o, Point{x, y})
				if !ok || q.X < c.X+1e-2 || q.Y < c.Y+1e-2 || q.X > c.X+c.W-1e-2 || q.Y > c.Y+c.H-1e-2 {
					continue
				}
				fp := Rect{x - 1, y - 1, 2, 2}.Intersect(bounds)
				if fp.X < vis.X-1e-3 || fp.Y < vis.Y-1e-3 || fp.X+fp.W > vis.X+vis.W+1e-3 || fp.Y+fp.H > vis.Y+vis.H+1e-3 {
					t.Fatalf("(%v, %v) composites at %v inside the clip, its footprint %+v outside visible %+v", x, y, q, fp, vis)
				}
			}
		}
	}
	behind := wPlane(0, 0, -1)
	if vis := behind.visible(o, bounds, clip); vis != (Rect{}) {
		t.Fatalf("visible behind the viewer: %+v", vis)
	}
	hidden := NewLayerTransform(mul4(rotateY4(deg(120))), true)
	if vis := hidden.visible(o, bounds, clip); vis != (Rect{}) {
		t.Fatalf("visible back face: %+v", vis)
	}
	front := NewLayerTransform(mul4(), true)
	if vis := front.visible(o, Rect{0, 0, float32(math.NaN()), 10}, clip); vis != (Rect{}) {
		t.Fatalf("visible NaN bounds: %+v", vis)
	}
}

// PushTransformedLayer carries the transform over the scene transform and
// takes over the layer's own scale and rotation: content composites where
// the scene transform takes where the transform alone composites it.
func TestPushTransformedLayer(t *testing.T) {
	xf := Transform{Scale: 2, X: 10, Y: 5}
	m := mul4(perspective4(300), rotateY4(0.5))
	lt := NewLayerTransform(m, false)
	o := Point{50, 40}
	own := Layer{Scale: 1.5, Rotation: 0.3, Origin: o}

	var s Scene
	s.Reset(1000, 1000, Color{})
	s.SetTransform(xf)
	s.PushTransformedLayer(Layer{Bounds: Rect{0, 0, 100, 80}, Opacity: 1, Scale: own.Scale, Rotation: own.Rotation, Origin: o}, lt)
	s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
	s.PopLayer()
	l := s.Layers[0]
	if l.TransformPlusOne != 1 || len(s.LayerTransforms) != 1 || l.Scale != 1 || l.Rotation != 0 || l.Origin != xf.Apply(o) {
		t.Fatalf("layer %+v, %d transforms", l, len(s.LayerTransforms))
	}
	st := s.LayerTransforms[0]
	if st.Perspective != lt.Perspective || st.FrontFacing != lt.FrontFacing || st.Degenerate {
		t.Fatalf("stored %+v from %+v", st, lt)
	}
	for _, p := range []Point{{0, 0}, {100, 0}, {100, 80}, {0, 80}, {30, 50}} {
		want, ok := lt.Map(o, own.Map(p))
		got, ok2 := st.Map(l.Origin, xf.Apply(p))
		if !ok || !ok2 || !nearPoint(got, xf.Apply(want), 1e-2) {
			t.Fatalf("%v composites at %v, want %v", p, got, xf.Apply(want))
		}
	}
	// The bounds shrank to the quad, grown by a pixel.
	if b := l.Bounds; b != (Rect{29, 24, 42, 42}) {
		t.Fatalf("bounds %+v", b)
	}

	for _, c := range []struct {
		name string
		l    Layer
		lt   LayerTransform
	}{
		{"zero bounds", Layer{Opacity: 1, Scale: 1}, lt},
		{"zero scale", Layer{Bounds: Rect{0, 0, 100, 80}, Opacity: 1}, lt},
		{"back face", Layer{Bounds: Rect{0, 0, 100, 80}, Opacity: 1, Scale: 1}, NewLayerTransform(mul4(rotateY4(deg(120))), true)},
		{"edge-on", Layer{Bounds: Rect{0, 0, 100, 80}, Opacity: 1, Scale: 1}, NewLayerTransform(mul4(rotateY4(deg(90))), false)},
	} {
		s.Reset(1000, 1000, Color{})
		s.PushTransformedLayer(c.l, c.lt)
		if b := s.Layers[0].Bounds; b != (Rect{}) || s.Layers[0].TransformPlusOne != 1 {
			t.Fatalf("%s: layer %+v", c.name, s.Layers[0])
		}
		if c.name == "zero scale" && !s.LayerTransforms[0].Degenerate {
			t.Fatalf("zero scale left %+v", s.LayerTransforms[0])
		}
		// Its content is clipped away, and with it the layer and its transform.
		s.AddQuad(Quad{Bounds: Rect{10, 10, 20, 20}, Fill: Color{A: 1}})
		s.PopLayer()
		if len(s.Layers) != 0 || len(s.LayerTransforms) != 0 || len(s.Cmds) != 0 || len(s.Quads) != 0 {
			t.Fatalf("%s: left layers %+v cmds %+v", c.name, s.Layers, s.Cmds)
		}
	}
}

// A layer in front of the near plane in part composites within finite
// bounds, and so does an enclosing layer that shrinks to it. PushLayer
// ignores TransformPlusOne.
func TestTransformedLayerExtent(t *testing.T) {
	var s Scene
	s.Reset(400, 300, Color{})
	s.PushLayer(Layer{Opacity: 1, Scale: 1, TransformPlusOne: 7})
	if s.Layers[0].TransformPlusOne != 0 {
		t.Fatalf("PushLayer kept TransformPlusOne %d", s.Layers[0].TransformPlusOne)
	}
	o := Point{200, 150}
	lt := NewLayerTransform(mul4(perspective4(150), rotateY4(deg(70))), false)
	s.PushTransformedLayer(Layer{Bounds: Rect{100, 50, 200, 200}, Opacity: 1, Scale: 1, Origin: o}, lt)
	s.AddQuad(Quad{Bounds: Rect{100, 50, 200, 200}, Fill: Color{A: 1}})
	s.PopLayer()
	s.PopLayer()
	inner, outer := s.Layers[1], s.Layers[0]
	comp := inner.composited(&s.LayerTransforms[0])
	if !finiteRect(inner.Bounds) || inner.Bounds.Empty() || !finiteRect(comp) || comp.Empty() {
		t.Fatalf("inner bounds %+v composited %+v", inner.Bounds, comp)
	}
	if want := comp.Inset(-1).Intersect(Rect{0, 0, 400, 300}); outer.Bounds != want {
		t.Fatalf("outer bounds %+v, want %+v", outer.Bounds, want)
	}
	if inner.composited(nil) == comp {
		t.Fatal("composited ignores the transform")
	}
	hidden := NewLayerTransform(mul4(rotateY4(deg(120))), true)
	if c := inner.composited(&hidden); c != (Rect{}) {
		t.Fatalf("back face composites at %+v", c)
	}
	inner.Opacity = 0
	if c := inner.composited(&s.LayerTransforms[0]); c != (Rect{}) {
		t.Fatalf("transparent layer composites at %+v", c)
	}
}

// ADR-002 Phase A.2 removes the layer of a lone quad by folding the
// opacity into it, which a transform does not commute with: such a layer
// must stay (the removal has to check TransformPlusOne == 0).
func TestTransformedLayerWithOneQuadStays(t *testing.T) {
	var s Scene
	s.Reset(400, 300, Color{})
	lt := NewLayerTransform(mul4(perspective4(400), rotateY4(deg(30))), false)
	s.PushTransformedLayer(Layer{Bounds: Rect{100, 50, 200, 200}, Opacity: 0.5, Scale: 1, Origin: Point{200, 150}}, lt)
	s.AddQuad(Quad{Bounds: Rect{120, 60, 50, 50}, Fill: Color{R: 1, A: 1}})
	s.PopLayer()
	layers, ends := 0, 0
	for _, c := range s.Cmds {
		switch c.Kind {
		case CmdLayer:
			layers++
		case CmdLayerEnd:
			ends++
		}
	}
	if layers != 1 || ends != 1 || len(s.Layers) != 1 || s.Layers[0].TransformPlusOne != 1 ||
		s.Layers[0].Opacity != 0.5 || s.Quads[0].Fill.A != 1 {
		t.Fatalf("layer folded: cmds %+v layers %+v quads %+v", s.Cmds, s.Layers, s.Quads)
	}
}

// Rewind drops the transforms of the layers it drops, empty layers
// included, and Reset and Clone handle the table like the others.
func TestLayerTransformsRewindCloneReset(t *testing.T) {
	var s Scene
	lt := NewLayerTransform(mul4(perspective4(400), rotateY4(deg(30))), false)
	push := func(x float32) {
		s.PushTransformedLayer(Layer{Bounds: Rect{x, 0, 50, 50}, Opacity: 1, Scale: 1, Origin: Point{x + 25, 25}}, lt)
	}
	quad := func(x float32) { s.AddQuad(Quad{Bounds: Rect{x + 10, 10, 10, 10}, Fill: Color{A: 1}}) }
	fill := func() {
		s.Reset(400, 300, Color{})
		push(0)
		quad(0)
		s.PopLayer()
		m := s.Mark()
		push(100)
		quad(100)
		s.PopLayer()
		s.Rewind(m)
		// Empty, inside a plain layer, and on its own.
		s.PushLayer(Layer{Opacity: 1, Scale: 1})
		push(200)
		s.PopLayer()
		quad(200)
		s.PopLayer()
		push(300)
		s.PopLayer()
	}
	fill()
	if len(s.Layers) != 2 || len(s.LayerTransforms) != 1 || s.Layers[0].TransformPlusOne != 1 || s.Layers[1].TransformPlusOne != 0 {
		t.Fatalf("layers %+v, %d transforms", s.Layers, len(s.LayerTransforms))
	}

	c := s.Clone()
	c.LayerTransforms[0].H[0] = 5
	if s.LayerTransforms[0].H[0] == 5 {
		t.Fatal("Clone shares LayerTransforms")
	}
	s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Redact: true})
	if r := s.Redacted(); len(r.LayerTransforms) != 1 || r.LayerTransforms[0] != s.LayerTransforms[0] || &r.LayerTransforms[0] == &s.LayerTransforms[0] {
		t.Fatal("Redacted copy lost or shared LayerTransforms")
	}

	if a := testing.AllocsPerRun(100, fill); a != 0 {
		t.Fatalf("reused scene allocates %v times", a)
	}
}

// CopyFrom gives a copied layer its own entry in the destination's table,
// the transform unchanged since it is relative to the moved origin; layers
// that show nothing are not copied.
func TestCopyFromTransformedLayers(t *testing.T) {
	var s Scene
	s.Reset(800, 600, Color{})
	lt := NewLayerTransform(mul4(perspective4(400), rotateY4(deg(30))), false)
	o := Point{100, 100}
	from := s.Pos()
	s.PushTransformedLayer(Layer{Bounds: Rect{50, 50, 100, 100}, Opacity: 0.8, Scale: 1, Origin: o}, lt)
	s.AddQuad(Quad{Bounds: Rect{60, 60, 50, 50}, Fill: Color{A: 1}})
	s.PopLayer()
	// Drawn into, showing nothing: kept with empty bounds.
	s.PushTransformedLayer(Layer{Bounds: Rect{50, 50, 100, 100}, Opacity: 1, Scale: 1}, lt)
	s.PushLayer(Layer{Opacity: 0, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{60, 60, 50, 50}, Fill: Color{A: 1}})
	s.PopLayer()
	s.PopLayer()
	to := s.Pos()
	if len(s.Layers) != 3 || len(s.LayerTransforms) != 2 || !s.Layers[1].Bounds.Empty() {
		t.Fatalf("source layers %+v", s.Layers)
	}

	check := func(d *Scene, i int, dx, dy, opacity float32) {
		t.Helper()
		l, src := d.Layers[i], s.Layers[0]
		if l.TransformPlusOne == 0 || d.LayerTransforms[l.TransformPlusOne-1] != s.LayerTransforms[0] {
			t.Fatalf("copied layer %+v", l)
		}
		if l.Origin != (Point{o.X + dx, o.Y + dy}) || l.Bounds != (Rect{src.Bounds.X + dx, src.Bounds.Y + dy, src.Bounds.W, src.Bounds.H}) || l.Opacity != opacity {
			t.Fatalf("copied layer %+v from %+v", l, src)
		}
	}
	s.CopyTranslated(from, to, 30, 20, 0.5)
	if len(s.Layers) != 4 || len(s.LayerTransforms) != 3 || s.Layers[3].TransformPlusOne != 3 {
		t.Fatalf("copy within the scene: layers %+v, %d transforms", s.Layers, len(s.LayerTransforms))
	}
	check(&s, 3, 30, 20, 0.4)

	var d Scene
	d.Reset(800, 600, Color{})
	d.SetTransform(Transform{Scale: 3})
	d.PushTransformedLayer(Layer{Bounds: Rect{0, 0, 10, 10}, Opacity: 1, Scale: 1}, lt)
	d.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
	d.PopLayer()
	d.CopyFrom(&s, from, to, -10, 5, 1)
	if len(d.Layers) != 2 || len(d.LayerTransforms) != 2 || d.Layers[1].TransformPlusOne != 2 {
		t.Fatalf("copy into another scene: layers %+v, %d transforms", d.Layers, len(d.LayerTransforms))
	}
	check(&d, 1, -10, 5, 0.8)
}

func TestLayerTransformHomogeneousScale(t *testing.T) {
	const k = 1 << 44
	origin, p := Point{16, 16}, Point{8, 12}
	for _, x := range []float64{1, -1, 1e-6} {
		m := scale4(x, 1, 1)
		base := NewLayerTransform(m, true)
		for i := range m {
			m[i] *= k
		}
		large := NewLayerTransform(m, true)
		if !large.Perspective || large.Hidden() != (x == 1e-6) || base.Hidden() != large.Hidden() {
			t.Fatalf("x=%g: base=%+v scaled=%+v", x, base, large)
		}
		if large.Hidden() {
			continue
		}
		q, ok := large.Map(origin, p)
		want, _ := base.Map(origin, p)
		back, inverse := large.Unmap(origin, q)
		if !ok || !inverse || q != want || back != p {
			t.Fatalf("x=%g: map %v, want %v, inverse %v", x, q, want, back)
		}
	}
	// The near plane uses the original w, even when the inverse needs scaling.
	m := scale4(k, k, 1)
	m[15] = NearPlane / 2
	lt := NewLayerTransform(m, false)
	if _, ok := lt.Map(origin, origin); ok || !lt.ProjectRect(origin, Rect{W: 32, H: 32}).Empty() {
		t.Fatal("normalization moved a hidden layer in front of the near plane")
	}
}
