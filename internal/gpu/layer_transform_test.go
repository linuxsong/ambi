//go:build !wasm && !android && !ios

package gpu

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// Row-major 4×4 matrices for building layer transforms, +z towards the
// viewer as in scene.NewLayerTransform.

func ident4() [16]float64 { return [16]float64{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1} }

func mul4(a, b [16]float64) [16]float64 {
	var m [16]float64
	for i := range 4 {
		for j := range 4 {
			for k := range 4 {
				m[i*4+j] += a[i*4+k] * b[k*4+j]
			}
		}
	}
	return m
}

// perspective4 is CSS perspective(d): w = 1 − z/d.
func perspective4(d float64) [16]float64 { m := ident4(); m[14] = -1 / d; return m }

func rotateY4(a float64) [16]float64 {
	s, c := math.Sincos(a)
	return [16]float64{c, 0, s, 0, 0, 1, 0, 0, -s, 0, c, 0, 0, 0, 0, 1}
}

func rotateX4(a float64) [16]float64 {
	s, c := math.Sincos(a)
	return [16]float64{1, 0, 0, 0, 0, c, -s, 0, 0, s, c, 0, 0, 0, 0, 1}
}

func rotateZ4(a float64) [16]float64 {
	s, c := math.Sincos(a)
	return [16]float64{c, -s, 0, 0, s, c, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}
}

func translate4(x, y float64) [16]float64 { m := ident4(); m[3], m[7] = x, y; return m }

func scale4(x, y float64) [16]float64 { m := ident4(); m[0], m[5] = x, y; return m }

func deg(a float64) float64 { return a * math.Pi / 180 }

// Pixel classes of the reference model: unsure, background, and the
// colors content is drawn in.
const (
	classUnsure = -1
	classNone   = 0 // the black background, or nothing composited
	classRed    = 1
	classGreen  = 2
	classBlue   = 3
)

var classColors = [...]color.RGBA{rgba(black), rgba(red), rgba(green), rgba(blue)}

// classifier returns the class of what shows at a point.
type classifier func(scene.Point) int

// splitRG is a rectangle drawn red left of its middle and green right of it.
func splitRG(r scene.Rect) classifier {
	return func(p scene.Point) int {
		switch {
		case !(p.X >= r.X && p.X < r.X+r.W && p.Y >= r.Y && p.Y < r.Y+r.H):
			return classNone
		case p.X < r.X+r.W/2:
			return classRed
		default:
			return classGreen
		}
	}
}

// addSplitRG draws splitRG(r).
func addSplitRG(sc *scene.Scene, r scene.Rect) {
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: r.X, Y: r.Y, W: r.W / 2, H: r.H}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: r.X + r.W/2, Y: r.Y, W: r.W / 2, H: r.H}, Fill: green})
}

// robust is f where f is the same within d of the point along both axes
// and the diagonals, and unsure elsewhere: near edges filtering mixes
// classes.
func robust(f classifier, d float32) classifier {
	return func(p scene.Point) int {
		c := f(p)
		for _, o := range [8][2]float32{{-d, 0}, {d, 0}, {0, -d}, {0, d}, {-d, -d}, {d, -d}, {-d, d}, {d, d}} {
			if f(scene.Point{X: p.X + o[0], Y: p.Y + o[1]}) != c {
				return classUnsure
			}
		}
		return c
	}
}

// through is what a layer with transform lt and the given origin shows of
// content, robust in content coordinates, at a point it composites to:
// nothing where no content point in front of the near plane maps there.
func through(lt *scene.LayerTransform, origin scene.Point, content classifier) classifier {
	content = robust(content, 1.5)
	return func(q scene.Point) int {
		p, ok := lt.Unmap(origin, q)
		if !ok {
			return classNone
		}
		return content(p)
	}
}

// over is f where it shows something, else g.
func over(f, g classifier) classifier {
	return func(p scene.Point) int {
		if c := f(p); c != classNone {
			return c
		}
		return g(p)
	}
}

func filled(r scene.Rect, class int) classifier {
	return func(p scene.Point) int {
		if p.X >= r.X && p.X < r.X+r.W && p.Y >= r.Y && p.Y < r.Y+r.H {
			return class
		}
		return classNone
	}
}

// checkClasses compares every pixel whose class want (in scene
// coordinates, scale pixels to the unit) is sure with the class's color,
// checks that every pixel is opaque and a mix of the class colors, and
// returns how many pixels of each class it compared.
func checkClasses(t *testing.T, name string, img *image.RGBA, scale float32, want classifier) (counts [len(classColors)]int) {
	t.Helper()
	want = robust(want, 1.5/scale)
	bad := 0
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			got := img.RGBAAt(x, y)
			if got.A != 255 || int(got.R)+int(got.G)+int(got.B) > 257 {
				if bad++; bad <= 5 {
					t.Errorf("%s: pixel (%d, %d) = %v, not a mix of the content colors", name, x, y, got)
				}
				continue
			}
			c := want(scene.Point{X: (float32(x) + 0.5) / scale, Y: (float32(y) + 0.5) / scale})
			if c == classUnsure {
				continue
			}
			counts[c]++
			if !near(got, classColors[c], 1) {
				if bad++; bad <= 5 {
					t.Errorf("%s: pixel (%d, %d) = %v, want %v", name, x, y, got, classColors[c])
				}
			}
		}
	}
	if bad > 5 {
		t.Errorf("%s: %d pixels wrong", name, bad)
	}
	return counts
}

// columnHeight counts the pixels of column x that are mostly red or green.
func columnHeight(img *image.RGBA, x int) int {
	n := 0
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		if p := img.RGBAAt(x, y); int(p.R)+int(p.G) >= 128 {
			n++
		}
	}
	return n
}

func allBlack(t *testing.T, name string, img *image.RGBA) {
	t.Helper()
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			if p := img.RGBAAt(x, y); p != rgba(black) {
				t.Errorf("%s: pixel (%d, %d) = %v, want black", name, x, y, p)
				return
			}
		}
	}
}

// TestPerspectiveLayerRotations turns a red-left, green-right layer about
// its vertical axis under perspective: it shows foreshortened, near side
// taller, then edge-on, then its back, mirrored, unless its back face is
// hidden.
func TestPerspectiveLayerRotations(t *testing.T) {
	c := newTestContext(t)
	content := scene.Rect{X: 24, Y: 24, W: 80, H: 48}
	origin := scene.Point{X: 64, Y: 48}
	const d = 200
	plain := func(scale float32) *image.RGBA {
		var sc scene.Scene
		sc.Reset(int(128*scale), int(96*scale), black)
		sc.SetTransform(scene.Transform{Scale: scale})
		sc.PushLayer(scene.Layer{Bounds: content, Opacity: 1, Scale: 1, Origin: origin})
		addSplitRG(&sc, content)
		sc.PopLayer()
		return render(t, c, &sc, nil)
	}
	for _, scale := range []float32{1, 2} {
		flat := plain(scale)
		for _, angle := range []float64{0, 45, 89, 90, 135, 180} {
			for _, hideBack := range []bool{false, true} {
				name := fmt.Sprintf("scale %g, %v°, back hidden %v", scale, angle, hideBack)
				lt := scene.NewLayerTransform(mul4(perspective4(d), rotateY4(deg(angle))), hideBack)
				var sc scene.Scene
				sc.Reset(int(128*scale), int(96*scale), black)
				sc.SetTransform(scene.Transform{Scale: scale})
				sc.PushTransformedLayer(scene.Layer{Bounds: content, Opacity: 1, Scale: 1, Origin: origin}, lt)
				addSplitRG(&sc, content)
				sc.PopLayer()
				before := c.Stats()
				img := render(t, c, &sc, nil)
				layers := c.Stats().Layers - before.Layers
				hidden := angle == 90 || (hideBack && angle > 90)
				if hidden {
					if layers != 0 {
						t.Errorf("%s: composited %d layers, want none", name, layers)
					}
					allBlack(t, name, img)
					continue
				}
				if layers != 1 {
					t.Errorf("%s: composited %d layers, want 1", name, layers)
				}
				counts := checkClasses(t, name, img, scale, through(&lt, origin, splitRG(content)))
				switch angle {
				case 0:
					if diff, at := maxDiff(img, flat); diff != 0 {
						t.Errorf("%s: differs from an untransformed layer by %d at %v", name, diff, at)
					}
				case 89:
					// A sliver about the vertical through the origin.
					n := 0
					for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
						for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
							if img.RGBAAt(x, y) == rgba(black) {
								continue
							}
							n++
							if dx := (float32(x)+0.5)/scale - origin.X; dx < -3 || dx > 3 {
								t.Errorf("%s: pixel (%d, %d) = %v, %.1f from the axis", name, x, y, img.RGBAAt(x, y), dx)
							}
						}
					}
					if n == 0 {
						t.Errorf("%s: nothing drawn", name)
					}
					continue
				}
				for class, n := range counts[:classBlue] {
					if n < 100 {
						t.Errorf("%s: %d pixels of class %d compared, want at least 100", name, n, class)
					}
				}
				if angle != 45 || scale != 1 {
					continue
				}
				// The column at target x shows content column dx with
				// w' = 1 + sin·dx/d, 48/w' pixels tall.
				height := func(x int) float64 {
					s, co := math.Sincos(deg(angle))
					q := float64(x) + 0.5 - float64(origin.X)
					dx := q / (co - s*q/d)
					return float64(content.H) / (1 + s*dx/d)
				}
				nearX, farX := 36, 86
				hn, hf := columnHeight(img, nearX), columnHeight(img, farX)
				if want := height(nearX); math.Abs(float64(hn)-want) > 2 {
					t.Errorf("%s: near column %d is %d pixels tall, want %.1f", name, nearX, hn, want)
				}
				if want := height(farX); math.Abs(float64(hf)-want) > 2 {
					t.Errorf("%s: far column %d is %d pixels tall, want %.1f", name, farX, hf, want)
				}
				if float64(hn) < 1.2*float64(hf) {
					t.Errorf("%s: near column %d pixels tall, far %d: not foreshortened", name, hn, hf)
				}
			}
		}
	}
}

// TestPerspectiveLayerNearPlane composites layers with one to three
// corners behind the near plane: the GPU clips them there, and what is in
// front lands where the reference model maps it, without stray pixels.
func TestPerspectiveLayerNearPlane(t *testing.T) {
	c := newTestContext(t)
	content := scene.Rect{X: 32, Y: 24, W: 64, H: 48}
	origin := scene.Point{X: 64, Y: 48}
	// H = [[1, 0, 0], [0, 1, 0], [gx, gy, g22]]: w' = gx·dx + gy·dy + g22
	// over the corners dx = ±32, dy = ±24.
	for _, tc := range []struct {
		name        string
		gx, gy, g22 float64
		minRed      int
	}{
		{"none behind", 1.0 / 200, 1.0 / 200, 1, 100},
		{"one behind", 1.0 / 40, 1.0 / 40, 1, 100},
		{"two behind", 1.0 / 20, 0, 1, 100},
		{"three behind", 1.0 / 40, 1.0 / 40, -0.5, 0},
	} {
		m := ident4()
		m[12], m[13], m[15] = tc.gx, tc.gy, tc.g22
		behind := 0
		for _, p := range [4][2]float64{{-32, -24}, {32, -24}, {-32, 24}, {32, 24}} {
			if tc.gx*p[0]+tc.gy*p[1]+tc.g22 < scene.NearPlane {
				behind++
			}
		}
		if want := map[string]int{"none behind": 0, "one behind": 1, "two behind": 2, "three behind": 3}[tc.name]; behind != want {
			t.Fatalf("%s: %d corners behind the near plane", tc.name, behind)
		}
		lt := scene.NewLayerTransform(m, true)
		var sc scene.Scene
		sc.Reset(128, 96, black)
		sc.PushTransformedLayer(scene.Layer{Bounds: content, Opacity: 1, Scale: 1, Origin: origin}, lt)
		addSplitRG(&sc, content)
		sc.PopLayer()
		before := c.Stats()
		img := render(t, c, &sc, nil)
		if d := c.Stats().Layers - before.Layers; d != 1 {
			t.Errorf("%s: composited %d layers, want 1", tc.name, d)
		}
		counts := checkClasses(t, tc.name, img, 1, through(&lt, origin, splitRG(content)))
		if counts[classNone] < 100 || counts[classGreen] < 100 || counts[classRed] < tc.minRed {
			t.Errorf("%s: compared %v pixels per class, too few", tc.name, counts)
		}
	}
}

// TestPerspectiveLayerMirror checks that a mirrored layer faces the
// viewer, so hiding back faces keeps it, with and without perspective.
func TestPerspectiveLayerMirror(t *testing.T) {
	c := newTestContext(t)
	content := scene.Rect{X: 24, Y: 24, W: 80, H: 48}
	origin := scene.Point{X: 64, Y: 48}
	for name, m := range map[string][16]float64{
		"scale(-1, 1)":             scale4(-1, 1),
		"perspective, scale(-1,1)": mul4(mul4(perspective4(200), rotateY4(deg(30))), scale4(-1, 1)),
	} {
		lt := scene.NewLayerTransform(m, true)
		if !lt.FrontFacing || lt.Hidden() {
			t.Fatalf("%s: front facing %v, hidden %v", name, lt.FrontFacing, lt.Hidden())
		}
		var sc scene.Scene
		sc.Reset(128, 96, black)
		sc.PushTransformedLayer(scene.Layer{Bounds: content, Opacity: 1, Scale: 1, Origin: origin}, lt)
		addSplitRG(&sc, content)
		sc.PopLayer()
		before := c.Stats()
		img := render(t, c, &sc, nil)
		if d := c.Stats().Layers - before.Layers; d != 1 {
			t.Errorf("%s: composited %d layers, want 1", name, d)
		}
		counts := checkClasses(t, name, img, 1, through(&lt, origin, splitRG(content)))
		if counts[classRed] < 100 || counts[classGreen] < 100 || counts[classNone] < 100 {
			t.Errorf("%s: compared %v pixels per class, too few", name, counts)
		}
		// Mirrored: red is right of the origin.
		expect(t, img, 1, map[[2]int]color.RGBA{{80, 48}: rgba(red), {48, 48}: rgba(green)})
	}
}

// TestPerspectiveLayerUnderClip is TestLayerUnderClip with the layer
// turned in perspective: the rounded clip around it applies.
func TestPerspectiveLayerUnderClip(t *testing.T) {
	c := newTestContext(t)
	lt := scene.NewLayerTransform(mul4(perspective4(100), rotateY4(0.3)), false)
	var sc scene.Scene
	sc.Reset(48, 48, black)
	sc.PushRoundedClip(scene.Rect{X: 4, Y: 4, W: 40, H: 40}, scene.UniformRadii(16))
	sc.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{W: 48, H: 48}, Opacity: 1, Scale: 1, Origin: scene.Point{X: 24, Y: 24}}, lt)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: -20, Y: -20, W: 88, H: 88}, Fill: white})
	sc.PopLayer()
	sc.PopClip()
	before := c.Stats()
	img := render(t, c, &sc, nil)
	if d := c.Stats().Layers - before.Layers; d != 1 {
		t.Errorf("composited %d layers, want 1", d)
	}
	expect(t, img, 0, map[[2]int]color.RGBA{
		{24, 24}: rgba(white), {24, 5}: rgba(white), {5, 24}: rgba(white),
		{5, 5}: rgba(black), {42, 42}: rgba(black), {2, 24}: rgba(black), {45, 24}: rgba(black),
	})
}

// TestNestedPerspectiveLayers composites a layer turned about its vertical
// axis inside one tilted about its horizontal axis.
func TestNestedPerspectiveLayers(t *testing.T) {
	c := newTestContext(t)
	outerBounds := scene.Rect{X: 16, Y: 16, W: 96, H: 64}
	innerBounds := scene.Rect{X: 40, Y: 32, W: 48, H: 32}
	origin := scene.Point{X: 64, Y: 48}
	outer := scene.NewLayerTransform(mul4(perspective4(300), rotateX4(deg(25))), false)
	inner := scene.NewLayerTransform(mul4(perspective4(150), rotateY4(deg(35))), false)
	var sc scene.Scene
	sc.Reset(128, 96, black)
	sc.PushTransformedLayer(scene.Layer{Bounds: outerBounds, Opacity: 1, Scale: 1, Origin: origin}, outer)
	sc.AddQuad(scene.Quad{Bounds: outerBounds, Fill: blue})
	sc.PushTransformedLayer(scene.Layer{Bounds: innerBounds, Opacity: 1, Scale: 1, Origin: origin}, inner)
	addSplitRG(&sc, innerBounds)
	sc.PopLayer()
	sc.PopLayer()
	before := c.Stats()
	img := render(t, c, &sc, nil)
	st := c.Stats()
	if d := st.Layers - before.Layers; d != 2 {
		t.Errorf("composited %d layers, want 2", d)
	}
	if d := st.LayerPasses - before.LayerPasses; d != 2 {
		t.Errorf("layer passes = %d, want 2", d)
	}
	content := over(through(&inner, origin, splitRG(innerBounds)), filled(outerBounds, classBlue))
	counts := checkClasses(t, "nested", img, 1, through(&outer, origin, content))
	for class, n := range counts {
		if n < 50 {
			t.Errorf("%d pixels of class %d compared, want at least 50", n, class)
		}
	}
}

// transformedFixture draws quads, rounded and bordered, and an image at
// (dx, dy) into a 64×48 target, in a layer with transform lt when it is not
// nil, a plain layer when plain, or directly.
func transformedFixture(lt *scene.LayerTransform, plain bool, dx, dy float32) *scene.Scene {
	var sc scene.Scene
	sc.Reset(64, 48, scene.Color{R: 0.2, G: 0.3, B: 0.4, A: 1})
	l := scene.Layer{Bounds: scene.Rect{X: 2, Y: 2, W: 60, H: 44}, Opacity: 1, Scale: 1, Origin: scene.Point{X: 32, Y: 24}}
	switch {
	case lt != nil:
		sc.PushTransformedLayer(l, *lt)
	case plain:
		sc.PushLayer(l)
	}
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 6 + dx, Y: 6 + dy, W: 24, H: 16}, Fill: white, BorderColor: blue, BorderWidth: 1.5, Radii: scene.UniformRadii(4)})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 33.3 + dx, Y: 6.7 + dy, W: 20.4, H: 10.2}, Fill: scene.Color{R: 1, G: 0.5, A: 0.5}, Radii: scene.UniformRadii(3)})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 10 + dx, Y: 26 + dy, W: 18, H: 14}, Src: patternImage(9, 7), Key: 7, Opacity: 1, Radii: scene.UniformRadii(2)})
	if lt != nil || plain {
		sc.PopLayer()
	}
	return &sc
}

// TestTransformedLayerIdentity checks that a layer with the identity as its
// general transform composites like an untransformed layer, texel for
// texel, and that one with a 2D rotation and scale composites like the
// layer's own Scale and Rotation.
func TestTransformedLayerIdentity(t *testing.T) {
	c := newTestContext(t)
	id := scene.NewLayerTransform(ident4(), true)
	direct := render(t, c, transformedFixture(nil, false, 0, 0), nil)
	plain := render(t, c, transformedFixture(nil, true, 0, 0), nil)
	got := render(t, c, transformedFixture(&id, false, 0, 0), nil)
	if d, at := maxDiff(got, plain); d != 0 {
		t.Errorf("identity differs from an untransformed layer by %d at %v", d, at)
	}
	if d, at := maxDiff(got, direct); d > 1 {
		t.Errorf("identity differs from direct drawing by %d at %v", d, at)
	}

	const scale, rotation = float32(1.25), float32(0.4)
	var legacy scene.Scene
	legacy.Reset(64, 48, black)
	legacy.PushLayer(scene.Layer{Bounds: scene.Rect{X: 16, Y: 12, W: 32, H: 24}, Opacity: 1, Scale: scale, Rotation: rotation, Origin: scene.Point{X: 32, Y: 24}})
	addSplitRG(&legacy, scene.Rect{X: 16, Y: 12, W: 32, H: 24})
	legacy.PopLayer()
	lt := scene.NewLayerTransform(mul4(rotateZ4(float64(rotation)), scale4(float64(scale), float64(scale))), true)
	var general scene.Scene
	general.Reset(64, 48, black)
	general.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: 16, Y: 12, W: 32, H: 24}, Opacity: 1, Scale: 1, Origin: scene.Point{X: 32, Y: 24}}, lt)
	addSplitRG(&general, scene.Rect{X: 16, Y: 12, W: 32, H: 24})
	general.PopLayer()
	if d, at := maxDiff(render(t, c, &general, nil), render(t, c, &legacy, nil)); d != 0 {
		t.Errorf("general 2D transform differs from Scale and Rotation by %d at %v", d, at)
	}
}

// TestTransformedLayerTranslation checks that a translating transform,
// composited in the projective mode, moves the layer by whole pixels
// without filtering it.
func TestTransformedLayerTranslation(t *testing.T) {
	c := newTestContext(t)
	lt := scene.NewLayerTransform(translate4(5, 3), true)
	got := render(t, c, transformedFixture(&lt, false, 0, 0), nil)
	want := render(t, c, transformedFixture(nil, false, 5, 3), nil)
	// The layer's bounds clip what moves: compare inside where they land.
	sub := image.Rect(7, 5, 62, 46)
	if d, at := maxDiff(got.SubImage(sub).(*image.RGBA), want.SubImage(sub).(*image.RGBA)); d > 1 {
		t.Errorf("translated layer differs from moved drawing by %d at %v", d, at)
	}
}

// TestHiddenTransformedLayers checks that layers whose general transform
// shows nothing are not drawn, nor are the layers inside them.
func TestHiddenTransformedLayers(t *testing.T) {
	c := newTestContext(t)
	behind := ident4()
	behind[15] = -1
	nan := float32(math.NaN())
	for name, lt := range map[string]scene.LayerTransform{
		"back face":  scene.NewLayerTransform(mul4(perspective4(200), rotateY4(math.Pi)), true),
		"edge-on":    scene.NewLayerTransform(mul4(perspective4(200), rotateY4(math.Pi/2)), false),
		"behind":     scene.NewLayerTransform(behind, false),
		"NaN matrix": {H: [9]float32{nan, 0, 0, 0, 1, 0, 0, 0, 1}, FrontFacing: true},
	} {
		if name == "behind" && lt.Hidden() {
			t.Fatalf("behind: hidden by its flags, want hidden by the near plane")
		}
		var sc scene.Scene
		sc.Reset(32, 32, black)
		l := scene.Layer{Bounds: scene.Rect{W: 32, H: 32}, Opacity: 1, Scale: 1, Origin: scene.Point{X: 16, Y: 16}, TransformPlusOne: 1}
		sc.Layers = append(sc.Layers, l, plainLayer(scene.Rect{W: 32, H: 32}, 1))
		sc.LayerTransforms = append(sc.LayerTransforms, lt)
		sc.Quads = append(sc.Quads, scene.Quad{Bounds: scene.Rect{W: 32, H: 32}, Fill: white})
		sc.Cmds = append(sc.Cmds,
			scene.Cmd{Kind: scene.CmdLayer, Start: 0, End: 1},
			scene.Cmd{Kind: scene.CmdLayer, Start: 1, End: 2},
			scene.Cmd{Kind: scene.CmdQuads, Start: 0, End: 1},
			scene.Cmd{Kind: scene.CmdLayerEnd, Start: 1, End: 2},
			scene.Cmd{Kind: scene.CmdLayerEnd, Start: 0, End: 1},
			scene.Cmd{Kind: scene.CmdQuads, Start: 0, End: 0})
		before := c.Stats()
		img := render(t, c, &sc, nil)
		st := c.Stats()
		if st.Layers != before.Layers || st.LayerPasses != before.LayerPasses || st.Draws != before.Draws {
			t.Errorf("%s: drew %d layers in %d passes with %d draws, want none", name,
				st.Layers-before.Layers, st.LayerPasses-before.LayerPasses, st.Draws-before.Draws)
		}
		allBlack(t, name, img)
	}
}

func TestRenderRejectsInvalidLayerTransform(t *testing.T) {
	c := newTestContext(t)
	l := plainLayer(scene.Rect{W: 4, H: 4}, 1)
	l.TransformPlusOne = 2
	sc := &scene.Scene{Width: 4, Height: 4, Layers: []scene.Layer{l},
		LayerTransforms: []scene.LayerTransform{scene.NewLayerTransform(ident4(), false)},
		Cmds:            []scene.Cmd{{Kind: scene.CmdLayer, Start: 0, End: 1}, {Kind: scene.CmdLayerEnd, Start: 0, End: 1}}}
	if _, err := c.RenderImage(sc, nil); err == nil {
		t.Error("no error for a transform index out of range")
	}
	sc.Layers[0].TransformPlusOne = 1
	if _, err := c.RenderImage(sc, nil); err != nil {
		t.Errorf("valid transform index: %v", err)
	}
}

// TestPlanTransformedLayers checks page assignment of layers with a general
// transform without a GPU: they get the transparent border, and those
// entirely behind the near plane are not drawn, nor anything inside them.
func TestPlanTransformedLayers(t *testing.T) {
	behind := ident4()
	behind[15] = -1
	var sc scene.Scene
	sc.LayerTransforms = []scene.LayerTransform{
		scene.NewLayerTransform(mul4(perspective4(200), rotateY4(0.5)), false),
		scene.NewLayerTransform(behind, false),
	}
	l := plainLayer(scene.Rect{X: 10.5, Y: 10.5, W: 20, H: 20}, 1)
	l.Origin = scene.Point{X: 20, Y: 20}
	shown, hidden := l, l
	shown.TransformPlusOne, hidden.TransformPlusOne = 1, 2
	sc.Layers = []scene.Layer{shown, hidden, l}
	cmd := func(k scene.CmdKind, i int) scene.Cmd { return scene.Cmd{Kind: k, Start: i, End: i + 1} }
	sc.Cmds = []scene.Cmd{
		cmd(scene.CmdLayer, 0), cmd(scene.CmdLayerEnd, 0),
		cmd(scene.CmdLayer, 1), cmd(scene.CmdLayer, 2), cmd(scene.CmdLayerEnd, 2), cmd(scene.CmdLayerEnd, 1),
	}
	var c Context
	c.planLayers(&sc)
	if p := c.layerPlans[0]; p.page != 0 || p.pad != layerPadding || p.x != 10 || p.y != 10 || p.w != 21 || p.h != 21 {
		t.Errorf("perspective layer plan %+v, want page 0 with pixels 10,10 21x21 and the border", p)
	}
	if c.layerPlans[1].page != -1 || c.layerPlans[2].page != -1 {
		t.Errorf("layer behind the near plane plans %+v %+v, want not drawn", c.layerPlans[1], c.layerPlans[2])
	}
	if len(c.pages) != 1 {
		t.Errorf("%d pages, want 1", len(c.pages))
	}
}

// BenchmarkLayerCompositePerspective measures the frame of
// BenchmarkLayerComposite (60 quads, 800×600 target) drawn directly, in a
// 400×300 layer that turns in the plane, and in one that turns about its
// vertical axis under a perspective of 800 (ADR-091 §6 item 7); opacity and
// angle change from frame to frame. "frame" prepares, encodes and submits
// without readback or window pacing; "prepare" runs the CPU side and flushes
// the queued writes without drawing.
func BenchmarkLayerCompositePerspective(b *testing.B) {
	for _, kind := range []string{"direct", "rotated", "perspective"} {
		for _, full := range []bool{true, false} {
			name := kind + "/frame"
			if !full {
				name = kind + "/prepare"
			}
			b.Run(name, func(b *testing.B) {
				c := newTestContext(b)
				const w, h = 800, 600
				tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
					Usage:  webgpu.TextureUsageRenderAttachment,
					Size:   webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
					Format: webgpu.TextureFormatRGBA8Unorm,
				})
				if tex == 0 {
					b.Fatal(c.faultOr("gpu: benchmark render target creation failed"))
				}
				defer c.draw.ReleaseTexture(tex)
				view := c.draw.CreateTextureView(tex)
				if view == 0 {
					b.Fatal(c.faultOr("gpu: benchmark render target view creation failed"))
				}
				defer c.draw.ReleaseTextureView(view)
				var sc scene.Scene
				box := scene.Rect{X: 200, Y: 150, W: 400, H: 300}
				origin := scene.Point{X: 400, Y: 300}
				draw := func(i int) {
					sc.Reset(w, h, black)
					t := float32(i%60) / 60
					switch kind {
					case "rotated":
						sc.PushLayer(scene.Layer{Bounds: box, Opacity: 0.5 + t/2, Scale: 0.95 + t/20, Rotation: t / 10, Origin: origin})
					case "perspective":
						lt := scene.NewLayerTransform(mul4(perspective4(800), rotateY4(deg(30+30*float64(t)))), true)
						sc.PushTransformedLayer(scene.Layer{Bounds: box, Opacity: 0.5 + t/2, Scale: 1, Origin: origin}, lt)
					}
					for j := range 60 {
						x, y := float32(200+j%10*40), float32(150+j/10*50)
						sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x + 2, Y: y + 2, W: 36, H: 46}, Fill: white, BorderColor: blue, BorderWidth: 1, Radii: scene.UniformRadii(4)})
					}
					if kind != "direct" {
						sc.PopLayer()
					}
					if err := c.prepare(&sc, nil, w, h, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
						b.Fatal(err)
					}
					if !full {
						c.flushWrites()
						return
					}
					enc := c.draw.CreateCommandEncoder()
					if enc == 0 {
						b.Fatal(c.faultOr("gpu: benchmark command encoder creation failed"))
					}
					err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, w, h, &sc)
					if err == nil {
						err = c.submit(enc)
					}
					c.draw.ReleaseCommandEncoder(enc)
					if err != nil {
						b.Fatal(err)
					}
				}
				draw(0)
				b.ReportAllocs()
				for i := 1; b.Loop(); i++ {
					draw(i)
				}
				c.draw.WaitIdle()
			})
		}
	}
}

func TestLayerInverseHomogeneousScale(t *testing.T) {
	c := newTestContext(t)
	r := scene.Rect{X: 8, Y: 8, W: 48, H: 16}
	draw := func(x, k float64) *image.RGBA {
		m := scale4(x, 1)
		for i := range m {
			m[i] *= k
		}
		var sc scene.Scene
		sc.Reset(64, 32, black)
		sc.PushTransformedLayer(scene.Layer{Bounds: r, Origin: scene.Point{X: 32, Y: 16}, Scale: 1, Opacity: 1}, scene.NewLayerTransform(m, true))
		addSplitRG(&sc, r)
		sc.PopLayer()
		return render(t, c, &sc, nil)
	}
	for _, x := range []float64{1, -1} {
		base := draw(x, 1)
		for _, k := range []float64{1 << 32, 1 << 33, 1 << 44} {
			img := draw(x, k)
			if diff, at := maxDiff(img, base); diff != 0 || columnHeight(img, 16) != 16 {
				t.Fatalf("x=%g k=%g: max diff %d at %v, height %d", x, k, diff, at, columnHeight(img, 16))
			}
		}
	}
}
