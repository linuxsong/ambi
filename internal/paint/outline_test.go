package paint

import (
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

// strokeScene returns 1 to 3 random contours inside a 40×40 region: open and
// closed polylines with sharp turns and short segments, finely flattened
// circles and arcs (inner joins of curves, radii below the half width), and
// lone points.
func strokeScene(rng *rand.Rand) []Contour {
	var cs []Contour
	for range 1 + rng.IntN(3) {
		pt := func() Pt { return Pt{4 + 32*rng.Float64(), 4 + 32*rng.Float64()} }
		switch rng.IntN(5) {
		case 0, 1:
			c := Contour{Closed: rng.IntN(3) == 0}
			for range 2 + rng.IntN(6) {
				p := pt()
				if n := len(c.Pts); n > 0 && rng.IntN(6) == 0 {
					p = Pt{c.Pts[n-1].X + rng.Float64() - 0.5, c.Pts[n-1].Y + rng.Float64() - 0.5}
				}
				c.Pts = append(c.Pts, p)
			}
			cs = append(cs, c)
		case 2, 3:
			ctr, r := pt(), 0.3+9*rng.Float64()
			sweep := 2 * math.Pi
			if rng.IntN(2) == 0 {
				sweep = (rng.Float64()*2 - 1) * 1.8 * math.Pi
			}
			n := max(3, int(math.Ceil(math.Abs(sweep)/(2*math.Sqrt(0.04/r)))))
			a0 := rng.Float64() * 2 * math.Pi
			c := Contour{Closed: math.Abs(sweep) == 2*math.Pi}
			for i := range n + 1 {
				if c.Closed && i == n {
					break
				}
				a := a0 + sweep*float64(i)/float64(n)
				c.Pts = append(c.Pts, Pt{ctr.X + r*math.Cos(a), ctr.Y + r*math.Sin(a)})
			}
			cs = append(cs, c)
		default:
			p := pt()
			cs = append(cs, Contour{Pts: []Pt{p, p}})
		}
	}
	return cs
}

// segmentDistance returns the distance from p to the segment a-b.
func segmentDistance(p, a, b Pt) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	t := 0.0
	if l := dx*dx + dy*dy; l > 0 {
		t = max(0, min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/l))
	}
	return math.Hypot(p.X-a.X-t*dx, p.Y-a.Y-t*dy)
}

// eachSegment calls f with every segment of cs; a contour of one distinct
// point is a segment from the point to itself.
func eachSegment(cs []Contour, f func(a, b Pt)) {
	for _, c := range cs {
		for i := range c.Pts {
			if i > 0 {
				f(c.Pts[i-1], c.Pts[i])
			}
		}
		if len(c.Pts) == 1 {
			f(c.Pts[0], c.Pts[0])
		}
		if c.Closed && len(c.Pts) > 1 {
			f(c.Pts[len(c.Pts)-1], c.Pts[0])
		}
	}
}

// sampledDistance returns the round-capped, round-joined stroke of cs with
// half width hw over r: the share of n×n samples per pixel within hw of a
// segment, as alpha in 0..255.
func sampledDistance(cs []Contour, hw float64, r image.Rectangle, n int) func(x, y int) float64 {
	w, h := r.Dx(), r.Dy()
	in := make([]bool, w*n*h*n)
	eachSegment(cs, func(a, b Pt) {
		x0 := max(0, int(math.Floor((min(a.X, b.X)-hw-float64(r.Min.X))*float64(n))))
		x1 := min(w*n, int(math.Ceil((max(a.X, b.X)+hw-float64(r.Min.X))*float64(n))))
		y0 := max(0, int(math.Floor((min(a.Y, b.Y)-hw-float64(r.Min.Y))*float64(n))))
		y1 := min(h*n, int(math.Ceil((max(a.Y, b.Y)+hw-float64(r.Min.Y))*float64(n))))
		for sy := y0; sy < y1; sy++ {
			for sx := x0; sx < x1; sx++ {
				p := Pt{float64(r.Min.X) + (float64(sx)+0.5)/float64(n), float64(r.Min.Y) + (float64(sy)+0.5)/float64(n)}
				if segmentDistance(p, a, b) <= hw {
					in[sy*w*n+sx] = true
				}
			}
		}
	})
	hits := make([]int, w*h)
	for sy := range h * n {
		for sx := range w * n {
			if in[sy*w*n+sx] {
				hits[sy/n*w+sx/n]++
			}
		}
	}
	return func(x, y int) float64 { return float64(hits[(y-r.Min.Y)*w+x-r.Min.X]) / float64(n*n) * 255 }
}

func outlineCoverage(cs []Contour, st StrokeStyle, tol float64, r image.Rectangle) *image.Alpha {
	var s Shape
	StrokeOutline(&s, cs, st, tol)
	return CoverageUnion(&s, r)
}

// TestStrokeRoundMatchesDistance checks round-capped, round-joined outlines
// filled with CoverageUnion against the stroke's definition: points within
// half the width of the centerline (ADR-093 §10.1).
func TestStrokeRoundMatchesDistance(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 3))
	r := image.Rect(0, 0, 40, 40)
	var sum, worst float64
	var total int
	for i := range 60 {
		cs := strokeScene(rng)
		hw := 0.5 + 3.5*rng.Float64()
		got := outlineCoverage(cs, StrokeStyle{Width: 2 * hw, Cap: CapRound, Join: JoinRound}, 0.02, r)
		mean, w, n := edgeError(got, sampledDistance(cs, hw, r, 16))
		if w > 40 {
			t.Errorf("scene %d (half width %.2f): worst edge error %.1f/255", i, hw, w)
		}
		sum += mean * float64(n)
		total += n
		worst = max(worst, w)
	}
	mean := sum / float64(total)
	t.Logf("%d edge pixels: mean %.2f/255, worst %.1f/255", total, mean, worst)
	if mean > 3 {
		t.Errorf("mean edge error %.2f/255, want at most 3", mean)
	}
}

// windingAt returns the winding number of s around p, positive for
// polygons with positive area.
func windingAt(s *Shape, p Pt) int {
	wind := 0
	for k := range s.Polygons() {
		poly := s.Polygon(k)
		for e := range poly {
			a, b := poly[e], poly[(e+1)%len(poly)]
			if (a.Y <= p.Y) == (b.Y <= p.Y) {
				continue
			}
			x := a.X + (p.Y-a.Y)*(b.X-a.X)/(b.Y-a.Y)
			if x > p.X {
				continue
			}
			if b.Y < a.Y {
				wind++ // clockwise on screen, like positive area
			} else {
				wind--
			}
		}
	}
	return wind
}

// TestStrokeOutlineWinding checks that every piece of an outline winds the
// same way (ADR-093 §4.4 invariant 1): no point has a negative winding
// number, points on the stroke have a positive one and points beyond it
// zero, whatever the caps and joins; the polygon of an open subpath and the
// rings of a closed one have a positive total area.
func TestStrokeOutlineWinding(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 4))
	for i := range 80 {
		cs := strokeScene(rng)
		st := StrokeStyle{
			Width: 1 + 7*rng.Float64(),
			Cap:   Cap(rng.IntN(3)),
			Join:  Join(rng.IntN(3)),
		}
		hw := st.Width / 2
		var s Shape
		StrokeOutline(&s, cs, st, 0.02)
		for y := range 40 {
			for x := range 40 {
				p := Pt{float64(x) + 0.37, float64(y) + 0.61}
				wind := windingAt(&s, p)
				if wind < 0 {
					t.Fatalf("scene %d %+v: winding %d at %v", i, st, wind, p)
				}
				body, near := false, math.Inf(1)
				eachSegment(cs, func(a, b Pt) {
					d := segmentDistance(p, a, b)
					near = min(near, d)
					dx, dy := b.X-a.X, b.Y-a.Y
					if l := dx*dx + dy*dy; l > 0 {
						u := ((p.X-a.X)*dx + (p.Y-a.Y)*dy) / l
						body = body || (u > 0 && u < 1 && d < hw-0.05)
					}
				})
				round := st.Cap == CapRound && st.Join == JoinRound
				if (body || round && near < hw-0.05) && wind == 0 {
					t.Fatalf("scene %d %+v: %v is on the stroke but not covered", i, st, p)
				}
				if near > hw*MiterLimit+0.05 && wind != 0 {
					t.Fatalf("scene %d %+v: %v is beyond the stroke but has winding %d", i, st, p, wind)
				}
				if round && near > hw+0.05 && wind != 0 {
					t.Fatalf("scene %d %+v: %v is beyond the round stroke but has winding %d", i, st, p, wind)
				}
			}
		}
		for _, c := range cs {
			var one Shape
			StrokeOutline(&one, []Contour{c}, st, 0.02)
			a := 0.0
			for k := range one.Polygons() {
				a += area(one.Polygon(k))
			}
			if one.Polygons() > 0 && !(a > 0) {
				t.Errorf("scene %d %+v: contour %v has outline area %v", i, st, c, a)
			}
		}
	}
	// Closed rings: the outer one winds clockwise on screen (positive) and
	// the inner one the other way, whichever way the path goes; discs, round
	// caps and joins wind like outer rings.
	square := []Pt{{10, 10}, {30, 10}, {30, 30}, {10, 30}}
	for _, rev := range []bool{false, true} {
		pts := append([]Pt(nil), square...)
		if rev {
			pts = []Pt{square[3], square[2], square[1], square[0]}
		}
		for _, join := range []Join{JoinMiter, JoinRound, JoinBevel} {
			var s Shape
			StrokeOutline(&s, []Contour{{Pts: pts, Closed: true}}, StrokeStyle{Width: 4, Join: join}, 0.02)
			if s.Polygons() != 2 {
				t.Fatalf("closed square: %d polygons", s.Polygons())
			}
			outer, inner := area(s.Polygon(0)), area(s.Polygon(1))
			if rev {
				outer, inner = inner, outer
			}
			if !(outer > 0 && inner < 0 && outer > -inner) {
				t.Errorf("closed square reversed=%v join %d: ring areas %v, %v", rev, join, outer, inner)
			}
		}
	}
	for _, c := range []Cap{CapRound, CapSquare} {
		var s Shape
		StrokeOutline(&s, []Contour{{Pts: []Pt{{5, 5}}}}, StrokeStyle{Width: 4, Cap: c}, 0.02)
		if s.Polygons() != 1 || !(area(s.Polygon(0)) > 0) {
			t.Errorf("cap %d dot: %d polygons, area %v", c, s.Polygons(), area(s.Polygon(0)))
		}
	}
}

// TestStrokeOutlineSemantics repeats the probes of TestCaps, TestJoins,
// TestMiterLimit, TestDash and TestZeroLengthSubpath on StrokeOutline, and
// compares straight strokes, which Stroke covers without overlaps, pixel by
// pixel.
func TestStrokeOutlineSemantics(t *testing.T) {
	outline := func(p *Path, st StrokeStyle, w, h int) *image.Alpha {
		t.Helper()
		cs, ok := Flatten(p, Transform{Scale: 1}, 0.25)
		if !ok {
			t.Fatal("flatten rejected the path")
		}
		return outlineCoverage(cs, st, 0.02, image.Rect(0, 0, w, h))
	}
	at := func(m *image.Alpha, x, y int) uint8 { return m.AlphaAt(x, y).A }
	same := func(name string, p *Path, st StrokeStyle, w, h int) {
		t.Helper()
		got, want := outline(p, st, w, h), render(t, p, &st, w, h)
		for y := range h {
			for x := range w {
				if g, e := at(got, x, y), alpha(want, x, y); g != e {
					t.Errorf("%s: alpha(%d,%d) = %d, Stroke gives %d", name, x, y, g, e)
					return
				}
			}
		}
	}

	// Caps.
	for _, c := range []struct {
		cap        Cap
		left, edge uint8
	}{{CapButt, 0, 255}, {CapSquare, 255, 255}} {
		img := outline(hline(2, 8, 5), StrokeStyle{Width: 2, Cap: c.cap}, 12, 10)
		if at(img, 1, 4) != c.left || at(img, 2, 5) != c.edge || at(img, 5, 3) != 0 {
			t.Errorf("cap %d: %d %d %d", c.cap, at(img, 1, 4), at(img, 2, 5), at(img, 5, 3))
		}
		same("cap", hline(2, 8, 5), StrokeStyle{Width: 2, Cap: c.cap}, 12, 10)
	}
	img := outline(hline(2, 8, 5), StrokeStyle{Width: 2, Cap: CapRound}, 12, 10)
	if a := at(img, 1, 4); a < 60 || a > 200 {
		t.Errorf("round cap alpha(1,4) = %d, want partial", a)
	}
	if a := at(img, 0, 4); a != 0 {
		t.Errorf("round cap reaches x=0: %d", a)
	}

	// Joins.
	corner := func(join Join) *image.Alpha {
		p := &Path{}
		p.MoveTo(2, 10)
		p.LineTo(10, 10)
		p.LineTo(10, 2)
		return outline(p, StrokeStyle{Width: 4, Join: join}, 16, 16)
	}
	if a := at(corner(JoinMiter), 11, 11); a != 255 {
		t.Errorf("miter corner = %d, want 255", a)
	}
	if a := at(corner(JoinBevel), 11, 11); a != 0 {
		t.Errorf("bevel corner = %d, want 0", a)
	}
	if a := at(corner(JoinBevel), 10, 10); a != 255 {
		t.Errorf("bevel inner corner pixel = %d, want 255", a)
	}
	if a := at(corner(JoinRound), 11, 11); a < 30 || a > 200 {
		t.Errorf("round corner = %d, want partial", a)
	}

	// Miter limit: a 10 degree spike is beveled.
	p := &Path{}
	a := 5 * math.Pi / 180
	p.MoveTo(float32(10+40*math.Cos(a)), float32(30-40*math.Sin(a)))
	p.LineTo(10, 30)
	p.LineTo(float32(10+40*math.Cos(a)), float32(30+40*math.Sin(a)))
	img = outline(p, StrokeStyle{Width: 4, Join: JoinMiter}, 60, 60)
	if at(img, 5, 30) != 0 || at(img, 11, 30) != 255 {
		t.Errorf("miter limit: beyond tip %d, at tip %d", at(img, 5, 30), at(img, 11, 30))
	}
	img = outline(p, StrokeStyle{Width: 4, Join: JoinMiter, MiterLimit: 30}, 60, 60)
	if at(img, 5, 30) != 255 {
		t.Errorf("miter limit 30: beyond tip %d, want 255", at(img, 5, 30))
	}

	// Dashes.
	img = outline(hline(0, 24, 5), StrokeStyle{Width: 2, Dash: []float64{4, 4}}, 26, 10)
	for x := range 24 {
		want := uint8(255)
		if x%8 >= 4 {
			want = 0
		}
		if got := at(img, x, 5); got != want {
			t.Errorf("dash x=%d alpha %d want %d", x, got, want)
		}
	}
	same("dash", hline(0, 24, 5), StrokeStyle{Width: 2, Dash: []float64{4, 4}}, 26, 10)
	same("dash offset", hline(0, 24, 5), StrokeStyle{Width: 2, Dash: []float64{4, 2, 1}, DashOffset: -3, Cap: CapSquare}, 26, 10)
	img = outline(hline(0, 24, 5), StrokeStyle{Width: 2, Dash: []float64{3}}, 26, 10)
	if at(img, 1, 5) != 255 || at(img, 4, 5) != 0 || at(img, 7, 5) != 255 {
		t.Errorf("odd dash pattern: %d %d %d", at(img, 1, 5), at(img, 4, 5), at(img, 7, 5))
	}
	for _, d := range [][]float64{{0, 0}, {-1, 2}, {math.Inf(1), 1}, {math.NaN()}, {1e-6, 1e-6}} {
		img = outline(hline(0, 24, 5), StrokeStyle{Width: 2, Dash: d}, 26, 10)
		if at(img, 5, 5) != 255 || at(img, 13, 5) != 255 {
			t.Errorf("dash %v should be solid", d)
		}
	}
	// Zero-length dashes are dots.
	img = outline(hline(0, 24, 5), StrokeStyle{Width: 4, Cap: CapRound, Dash: []float64{0, 8}}, 26, 10)
	if at(img, 7, 4) != 255 || at(img, 8, 5) != 255 || at(img, 12, 5) != 0 {
		t.Errorf("zero-length dashes: %d %d %d", at(img, 7, 4), at(img, 8, 5), at(img, 12, 5))
	}
	// Dashes follow corners and closing segments.
	p = &Path{}
	p.MoveTo(4, 4)
	p.LineTo(12, 4)
	p.LineTo(12, 12)
	p.LineTo(4, 12)
	p.Close()
	img = outline(p, StrokeStyle{Width: 2, Dash: []float64{4, 4}}, 16, 16)
	if at(img, 5, 4) != 255 || at(img, 9, 4) != 0 || at(img, 12, 6) != 255 || at(img, 12, 10) != 0 ||
		at(img, 4, 6) != 0 || at(img, 4, 10) != 255 {
		t.Errorf("dashed square: %d %d %d %d %d %d", at(img, 5, 4), at(img, 9, 4), at(img, 12, 6), at(img, 12, 10), at(img, 4, 6), at(img, 4, 10))
	}

	// Zero-length subpaths.
	dot := func(c Cap) *image.Alpha {
		p := &Path{}
		p.MoveTo(5, 5)
		p.LineTo(5, 5)
		return outline(p, StrokeStyle{Width: 4, Cap: c}, 10, 10)
	}
	if a := at(dot(CapButt), 5, 5); a != 0 {
		t.Errorf("butt dot = %d", a)
	}
	if a := at(dot(CapSquare), 3, 3); a != 255 {
		t.Errorf("square dot = %d", a)
	}
	if a := at(dot(CapRound), 5, 5); a != 255 {
		t.Errorf("round dot = %d", a)
	}
	p = &Path{}
	p.MoveTo(5, 5)
	if a := at(outline(p, StrokeStyle{Width: 4, Cap: CapRound}, 10, 10), 5, 5); a != 0 {
		t.Errorf("lone MoveTo = %d", a)
	}

	// A closed two-point subpath has joins, not caps: a bevel at a
	// reversal leaves a flat end.
	p = &Path{}
	p.MoveTo(4, 5)
	p.LineTo(12, 5)
	p.Close()
	img = outline(p, StrokeStyle{Width: 2, Cap: CapSquare, Join: JoinMiter}, 16, 10)
	if at(img, 3, 4) != 0 || at(img, 4, 4) != 255 || at(img, 12, 5) != 0 {
		t.Errorf("closed two-point subpath: %d %d %d", at(img, 3, 4), at(img, 4, 4), at(img, 12, 5))
	}
}

func TestZeroDashPhaseAndCaps(t *testing.T) {
	short := []Contour{{Pts: []Pt{{0, 0}, {3, 0}}}}
	for _, c := range []Cap{CapRound, CapSquare, CapButt} {
		for _, tc := range []struct {
			dash   []float64
			offset float64
			dot    bool
		}{
			{[]float64{0, 8}, 0, true},
			{[]float64{0, 8}, -8, true},
			{[]float64{0, 8}, 2, false},
			{[]float64{2, 1, 0, 8}, 3, true},
			{[]float64{2, 1, 0, 8}, -8, true},
		} {
			st := StrokeStyle{Width: 2, Cap: c, Dash: tc.dash, DashOffset: tc.offset}
			s := Stroke(short, st, 0.02)
			want := tc.dot && c != CapButt
			if (windingAt(s, Pt{-0.5, 0}) > 0) != want || (windingAt(s, Pt{0.5, 0}) > 0) != want ||
				windingAt(s, Pt{2, 0}) != 0 {
				t.Errorf("style %+v: want start dot=%v only, got %v", st, want, s.Pts)
			}
		}
	}
	// On a diagonal both square caps follow the segment tangent.
	st := StrokeStyle{Width: 2, Cap: CapSquare, Dash: []float64{0, 8}}
	s := Stroke([]Contour{{Pts: []Pt{{0, 0}, {8, 8}}}}, st, 0.02)
	for _, x := range []float64{0, 8 / math.Sqrt2} {
		if windingAt(s, Pt{x + 1.25, x}) != 1 || windingAt(s, Pt{x + 0.9, x + 0.9}) != 0 {
			t.Errorf("square dash at %v ignored its tangent: %v", x, s.Pts)
		}
	}
	point := []Contour{{Pts: []Pt{{0, 0}, {0, 0}}}}
	if Stroke(point, st, 0.02).Polygons() != 1 {
		t.Error("zero-length path lost its starting dot")
	}
	st.DashOffset = 1
	if Stroke(point, st, 0.02).Polygons() != 0 {
		t.Error("zero-length path painted inside a gap")
	}
}

func TestZeroDashBudget(t *testing.T) {
	// The long final entry keeps the period estimate low even with many
	// zero dashes. Earlier dashes of this contour must be discarded on overflow.
	line := []Contour{{Pts: []Pt{{0, 0}, {4, 0}}}}
	for _, n := range []int{maxDashes, maxDashes + 1, maxDashes} {
		pat := make([]float64, maxDashes+2)
		pat[0], pat[n-1] = 1, 16
		s := Stroke(line, StrokeStyle{Width: 2, Dash: pat}, 0.25)
		if s.Polygons() != 1 || (windingAt(s, Pt{2, 0}) > 0) != (n > maxDashes) {
			t.Errorf("%d entries: got %d polygons, want one (solid=%v)", n, s.Polygons(), n > maxDashes)
		}
	}
}

func TestStrokeMiterLimitInclusive(t *testing.T) {
	for _, tc := range []struct {
		end   Pt
		limit float64
	}{
		{Pt{-1, math.Sqrt(3)}, 2},
		{Pt{-7, math.Sqrt(15)}, 4},
	} {
		cs := []Contour{{Pts: []Pt{{-8, 0}, {0, 0}, tc.end}}}
		tip := Pt{math.Sqrt(tc.limit*tc.limit - 1), -1}
		for _, limit := range []float64{tc.limit - 1e-8, tc.limit, tc.limit + 1e-8} {
			st := StrokeStyle{Width: 2, Join: JoinMiter, MiterLimit: limit}
			var outline Shape
			StrokeOutline(&outline, cs, st, 0.25)
			for _, s := range []*Shape{&outline, Stroke(cs, st, 0.25)} {
				if slices.ContainsFunc(s.Pts, func(p Pt) bool { return near(p, tip) }) != (limit >= tc.limit) {
					t.Errorf("limit %v, critical %v: unexpected join %v", limit, tc.limit, s.Pts)
				}
			}
		}
	}
}

// TestStrokeOutlineEdgeCases covers widths that stroke nothing, the
// tolerance bounds of round steps and the maxDashes limit.
func TestStrokeOutlineEdgeCases(t *testing.T) {
	line := []Contour{{Pts: []Pt{{1, 1}, {9, 1}}}}
	for _, w := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		s := Shape{Pts: []Pt{{1, 2}}, Ends: []int{1}}
		StrokeOutline(&s, line, StrokeStyle{Width: w}, 0.02)
		if len(s.Pts) != 1 || len(s.Ends) != 1 {
			t.Errorf("width %v: %d points", w, len(s.Pts))
		}
	}
	var s Shape
	StrokeOutline(&s, []Contour{{}, {Closed: true}}, StrokeStyle{Width: 2, Cap: CapRound}, 0.02)
	StrokeOutline(&s, nil, StrokeStyle{Width: 2, Cap: CapRound}, 0.02)
	if s.Polygons() != 0 {
		t.Errorf("empty contours: %d polygons", s.Polygons())
	}

	// A round dot has two points plus the steps of two half turns. Steps
	// are at most a quarter turn: at tol/hw = 1-cos(π/4) and beyond, a
	// diamond; just finer, three steps per half turn.
	dotPoints := func(hw, tol float64) int {
		var s Shape
		StrokeOutline(&s, []Contour{{Pts: []Pt{{0, 0}}}}, StrokeStyle{Width: 2 * hw, Cap: CapRound}, tol)
		return len(s.Pts)
	}
	coarse := 1 - math.Sqrt(0.5)
	for _, c := range []struct {
		tol  float64
		want int
	}{{coarse, 4}, {coarse * 1.001, 4}, {1, 4}, {coarse * 0.999, 6}} {
		if got := dotPoints(1, c.tol); got != c.want {
			t.Errorf("tol/hw %v: %d dot points, want %d", c.tol, got, c.want)
		}
	}
	// Steps are at least 0.0126 rad: at tol/hw = 2e-5 and finer (and for a
	// tolerance that is not positive), at most 249 steps per half turn.
	limit := dotPoints(1, 2e-5)
	if limit != 2+2*248 {
		t.Errorf("finest steps: %d dot points, want %d", limit, 2+2*248)
	}
	for _, tol := range []float64{1e-6, 0, -1, math.NaN()} {
		if got := dotPoints(1, tol); got != limit {
			t.Errorf("tol %v: %d dot points, want %d", tol, got, limit)
		}
	}
	if got := dotPoints(1, 2.1e-5); got >= limit {
		t.Errorf("tol 2.1e-5: %d dot points, want fewer than %d", got, limit)
	}

	// maxDashes: 1-unit dashes and gaps along 100000 units make exactly
	// maxDashes dashes and gaps; one unit more draws solid, as do the
	// contours after it.
	dashes := func(length float64, extra int) int {
		cs := []Contour{{Pts: []Pt{{0, 0}, {length, 0}}}}
		for range extra {
			cs = append(cs, Contour{Pts: []Pt{{0, 4}, {10, 4}}})
		}
		var s Shape
		StrokeOutline(&s, cs, StrokeStyle{Width: 1, Dash: []float64{1, 1}}, 0.02)
		return s.Polygons()
	}
	if got := dashes(maxDashes, 0); got != maxDashes/2 {
		t.Errorf("maxDashes: %d polygons, want %d", got, maxDashes/2)
	}
	if got := dashes(maxDashes+1, 1); got != 2 {
		t.Errorf("maxDashes+1: %d polygons, want 2 solid lines", got)
	}
	if got := dashes(10, 1); got != 10 {
		t.Errorf("short dashed lines: %d polygons, want 10", got)
	}

	// Repeated points, and a closed contour's last point repeating its
	// first, are dropped.
	tri := []Pt{{4, 4}, {12, 4}, {12, 12}}
	var want, got Shape
	StrokeOutline(&want, []Contour{{Pts: tri, Closed: true}}, StrokeStyle{Width: 2, Join: JoinRound}, 0.02)
	StrokeOutline(&got, []Contour{{Pts: []Pt{tri[0], tri[1], tri[1], tri[2], tri[0]}, Closed: true}}, StrokeStyle{Width: 2, Join: JoinRound}, 0.02)
	if !slices.Equal(got.Pts, want.Pts) || !slices.Equal(got.Ends, want.Ends) {
		t.Error("repeated points changed the outline")
	}

	// The pooled scratch carries no state between calls.
	a := outlineCoverage(line, StrokeStyle{Width: 3, Cap: CapRound}, 0.02, image.Rect(0, 0, 12, 4))
	dashes(maxDashes, 0)
	b := outlineCoverage(line, StrokeStyle{Width: 3, Cap: CapRound}, 0.02, image.Rect(0, 0, 12, 4))
	if string(a.Pix) != string(b.Pix) {
		t.Error("stroking after a large outline changed the result")
	}
}

func TestStrokeDashBudgetAcrossContours(t *testing.T) {
	line := func(length, y float64) Contour {
		return Contour{Pts: []Pt{{0, y}, {length, y}}}
	}
	st := StrokeStyle{Width: 2, Dash: []float64{1, 1}}
	cs := []Contour{line(maxDashes-4, 0), line(4, 4)}
	s := Stroke(cs, st, 0.25)
	if got := s.Polygons(); got != maxDashes/2 {
		t.Fatalf("at cap: got %d polygons, want %d", got, maxDashes/2)
	}
	// One more interval makes the entire second contour and all later
	// contours solid. The first contour must keep its dashes.
	cs[1] = line(5, 4)
	cs = append(cs, line(6, 8))
	s = Stroke(cs, st, 0.25)
	const first = (maxDashes - 4) / 2
	if got := s.Polygons(); got != first+2 {
		t.Fatalf("cap+1: got %d polygons, want %d", got, first+2)
	}
	for i, width := range []float64{5, 6} {
		if p := s.Polygon(first + i); len(p) != 4 || p[1].X-p[0].X != width {
			t.Fatalf("solid fallback %d: %v", i, p)
		}
	}

	// Each contour starts halfway through a dash. The final half unit
	// starts a fifth interval even though four units fit two periods.
	st.DashOffset = 0.5
	cs = []Contour{line(maxDashes-4.5, 0), line(4, 4)}
	s.Pts, s.Ends = s.Pts[:0], s.Ends[:0]
	StrokeOutline(s, cs, st, 0.25)
	if s.Polygons() != first+1 || len(s.Polygon(first)) != 4 || s.Polygon(first)[1].X != 4 {
		t.Fatalf("partial dashes leaked into fallback: %d polygons, %d points", s.Polygons(), len(s.Pts))
	}
	// A fresh stroke gets a fresh budget, even when appending to the same shape.
	StrokeOutline(s, cs[1:], st, 0.25)
	if s.Polygons() != first+4 || s.Polygon(first + 1)[1].X != 0.5 {
		t.Fatalf("dash budget or phase carried over: %d polygons", s.Polygons())
	}
}

// BenchmarkStrokeOutline1000Round outlines the series of
// BenchmarkStroke1000Round at scale 2 into a reused shape.
func BenchmarkStrokeOutline1000Round(b *testing.B) {
	cs, _ := Flatten(series(), Transform{Scale: 2}, 0.25)
	st := StrokeStyle{Width: 6, Join: JoinRound, Cap: CapRound}
	var s Shape
	b.ReportAllocs()
	for b.Loop() {
		s.Pts, s.Ends = s.Pts[:0], s.Ends[:0]
		StrokeOutline(&s, cs, st, 0.25)
	}
	b.ReportMetric(float64(len(s.Pts)), "points")
}

// TestStrokeMatchesExactUnion025 checks the general caller stroke+coverage
// pipeline (Canvas/SVG tolerance 0.25) against the exact nonzero y-slab of
// the same stroke outline (ADR-093 stage 2, 93-A).
func TestStrokeMatchesExactUnion025(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 3))
	r := image.Rect(0, 0, 40, 40)
	var sum, worst float64
	var total int
	for i := range 60 {
		cs := strokeScene(rng)
		hw := 0.5 + 3.5*rng.Float64()
		s := Stroke(cs, StrokeStyle{Width: 2 * hw, Cap: CapRound, Join: JoinRound}, 0.25)
		got := Coverage(s, r)
		ref := exactNonzeroYSlab(s, r)
		want := func(x, y int) float64 { return ref(x+r.Min.X, y+r.Min.Y) }
		mean, w, n := edgeError(got, want)
		if w > 40 {
			t.Errorf("scene %d (hw %.2f): worst error %.2f/255, want <= 40", i, hw, w)
		}
		sum += mean * float64(n)
		total += n
		worst = max(worst, w)
	}
	mean := sum / float64(total)
	t.Logf("Stroke+Coverage (tol=0.25 vs exact y-slab): %d edges, mean %.4f/255, max %.2f/255", total, mean, worst)
	if mean > 3 {
		t.Errorf("mean edge error %.4f/255, want <= 3", mean)
	}
}

// TestStrokeRoundMatchesDistance005 checks general paint.Stroke+Coverage against
// the stroke's distance definition at 0.05 px flattening tolerance (ADR-093 93-A).
func TestStrokeRoundMatchesDistance005(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 3))
	r := image.Rect(0, 0, 40, 40)
	var sum, worst float64
	var total int
	for i := range 60 {
		cs := strokeScene(rng)
		hw := 0.5 + 3.5*rng.Float64()
		s := Stroke(cs, StrokeStyle{Width: 2 * hw, Cap: CapRound, Join: JoinRound}, 0.05)
		got := Coverage(s, r)
		mean, w, n := edgeError(got, sampledDistance(cs, hw, r, 16))
		if w > 40 {
			t.Errorf("scene %d (half width %.2f): worst edge error %.1f/255", i, hw, w)
		}
		sum += mean * float64(n)
		total += n
		worst = max(worst, w)
	}
	mean := sum / float64(total)
	t.Logf("Stroke+Coverage (tol=0.05 vs distance): %d edge pixels: mean %.2f/255, worst %.1f/255", total, mean, worst)
	if mean > 3 {
		t.Errorf("mean edge error %.2f/255, want <= 3", mean)
	}
}

// TestGoldenRoundAndArcStrokeAccuracy independently checks the stroked shapes
// whose output changed in TestGolden (CapRound joins, dashed CapRound, stroked
// circular Arc) against both the 16x16 centerline distance reference at tol=0.05
// and the exact nonzero y-slab of their outline at tol=0.25.
func TestGoldenRoundAndArcStrokeAccuracy(t *testing.T) {
	tr := Transform{Scale: 2, DX: 0.5}
	zig := func(x, y float32) *Path {
		p := &Path{}
		p.MoveTo(x, y+20)
		p.LineTo(x+12, y)
		p.LineTo(x+24, y+20)
		p.LineTo(x+30, y+4)
		return p
	}
	ring := &Path{}
	ring.Arc(190, 32, 22, -math.Pi/2, math.Pi)

	roundCases := []struct {
		name      string
		p         *Path
		st        StrokeStyle
		checkDist bool
	}{
		{"zigMiterCapRound", zig(8, 34), StrokeStyle{Width: 6, Join: JoinMiter, Cap: CapRound}, false},
		{"zigRoundCapRound", zig(50, 34), StrokeStyle{Width: 6, Join: JoinRound, Cap: CapRound}, true},
		{"zigBevelCapRound", zig(92, 34), StrokeStyle{Width: 6, Join: JoinBevel, Cap: CapRound}, false},
		{"ringArcCapRound", ring, StrokeStyle{Width: 5, Cap: CapRound}, true},
	}
	for _, tc := range roundCases {
		st05 := tc.st
		st05.Width *= tr.Scale
		if tc.checkDist {
			cs05, ok := Flatten(tc.p, tr, 0.05)
			if !ok {
				t.Fatalf("%s flatten failed", tc.name)
			}
			s05 := Stroke(cs05, st05, 0.05)
			r := Region(s05, scene.Rect{W: 480, H: 260})
			got05 := Coverage(s05, r)
			distRef := sampledDistance(cs05, st05.Width/2, r, 16)
			mean, worst, n := edgeError(got05, func(x, y int) float64 { return distRef(x+r.Min.X, y+r.Min.Y) })
			t.Logf("%s (tol=0.05 vs distance): edges=%d mean=%.2f/255 max=%.1f/255", tc.name, n, mean, worst)
			if mean > 3 || worst > 40 {
				t.Errorf("%s distance error mean=%.2f max=%.1f exceeds (3, 40)", tc.name, mean, worst)
			}
		}

		cs25, _ := Flatten(tc.p, tr, 0.25)
		s25 := Stroke(cs25, st05, 0.25)
		r25 := Region(s25, scene.Rect{W: 480, H: 260})
		got25 := Coverage(s25, r25)
		ref := exactNonzeroYSlab(s25, r25)
		want := func(x, y int) float64 { return ref(x+r25.Min.X, y+r25.Min.Y) }
		m25, w25, n25 := edgeError(got25, want)
		t.Logf("%s (tol=0.25 vs exact y-slab): edges=%d mean=%.4f/255 max=%.2f/255", tc.name, n25, m25, w25)
		if m25 > 1 || w25 > 12 {
			t.Errorf("%s y-slab error mean=%.4f max=%.2f exceeds (1, 12)", tc.name, m25, w25)
		}
	}

	// Dashed CapRound straight line: tol=0.25 vs exact y-slab, plus tol=0.05 vs distance.
	dash := &Path{}
	dash.MoveTo(8, 112)
	dash.LineTo(232, 112)
	dashSt := StrokeStyle{Width: 3 * tr.Scale, Dash: []float64{12 * tr.Scale, 6 * tr.Scale, 2 * tr.Scale, 6 * tr.Scale}, Cap: CapRound}
	csDash, _ := Flatten(dash, tr, 0.25)
	sDash := Stroke(csDash, dashSt, 0.25)
	rDash := Region(sDash, scene.Rect{W: 480, H: 260})
	gotDash := Coverage(sDash, rDash)
	refDash := exactNonzeroYSlab(sDash, rDash)
	mD, wD, nD := edgeError(gotDash, func(x, y int) float64 { return refDash(x+rDash.Min.X, y+rDash.Min.Y) })
	t.Logf("dashCapRound (tol=0.25 vs exact y-slab): edges=%d mean=%.4f/255 max=%.2f/255", nD, mD, wD)
	if mD > 1 || wD > 6 {
		t.Errorf("dashCapRound y-slab error mean=%.4f max=%.2f exceeds (1, 6)", mD, wD)
	}
	var dashSegs []Contour
	for x := 2*8.0 + 0.5; x < 2*232.0+0.5; {
		for k := 0; k < len(dashSt.Dash); k += 2 {
			on := dashSt.Dash[k]
			endX := min(2*232.0+0.5, x+on)
			if endX > x {
				dashSegs = append(dashSegs, Contour{Pts: []Pt{{x, 2 * 112.0}, {endX, 2 * 112.0}}})
			}
			x += on
			if k+1 < len(dashSt.Dash) {
				x += dashSt.Dash[k+1]
			}
		}
	}
	sDash02 := Stroke(csDash, dashSt, 0.02)
	gotDash02 := Coverage(sDash02, rDash)
	distDash := sampledDistance(dashSegs, dashSt.Width/2, rDash, 16)
	mDD, wDD, nDD := edgeError(gotDash02, func(x, y int) float64 { return distDash(x+rDash.Min.X, y+rDash.Min.Y) })
	t.Logf("dashCapRound (tol=0.02 vs distance): edges=%d mean=%.2f/255 max=%.1f/255", nDD, mDD, wDD)
	if mDD > 3 || wDD > 40 {
		t.Errorf("dashCapRound distance error mean=%.2f max=%.1f exceeds (3, 40)", mDD, wDD)
	}
}

func TestStrokeExtremeCoordsAndInfiniteDash(t *testing.T) {
	allFinite := func(s *Shape) bool {
		for _, p := range s.Pts {
			if math.IsNaN(p.X) || math.IsInf(p.X, 0) || math.IsNaN(p.Y) || math.IsInf(p.Y, 0) {
				return false
			}
		}
		return true
	}

	// 1. Span across +/-1e308 overflows naive dx = b.X - a.X -> +Inf; scaled direction
	// must remain finite and produce solid coverage across [-4, 4].
	longLine := []Contour{{Pts: []Pt{{-1e308, 0}, {1e308, 0}}}}
	rOrigin := image.Rect(0, -4, 8, 4)
	sLong := Stroke(longLine, StrokeStyle{Width: 4, Cap: CapButt}, 0.25)
	if len(sLong.Pts) == 0 || !allFinite(sLong) {
		t.Fatalf("long +/-1e308 stroke produced empty or non-finite shape: len=%d", len(sLong.Pts))
	}
	covLong := Coverage(sLong, rOrigin)
	if covLong.AlphaAt(4, 4).A != 255 || covLong.AlphaAt(4, 0).A != 0 {
		t.Fatalf("long +/-1e308 stroke coverage mismatch: in=%d out=%d", covLong.AlphaAt(4, 4).A, covLong.AlphaAt(4, 0).A)
	}
	sDiag := Stroke([]Contour{{Pts: []Pt{{-10, -10}, {1.5e308, 1.5e308}}}}, StrokeStyle{Width: 4, Cap: CapButt}, 0.25)
	if len(sDiag.Pts) == 0 || !allFinite(sDiag) {
		t.Fatalf("long +/-1.5e308 diagonal stroke produced empty or non-finite shape: len=%d", len(sDiag.Pts))
	}
	covDiag := Coverage(sDiag, rOrigin)
	if covDiag.AlphaAt(2, 6).A != 255 || covDiag.AlphaAt(7, 0).A != 0 {
		t.Fatalf("long 1.5e308 diagonal coverage mismatch: on=%d off=%d", covDiag.AlphaAt(2, 6).A, covDiag.AlphaAt(7, 0).A)
	}

	// 2. Infinite-period dash pattern with negative/positive offset must terminate promptly
	// without +Inf loop/NaN, placing the 1px off-gap at [0,1] for DashOffset=-1.
	runStrokeBounded := func(cs []Contour, st StrokeStyle) *Shape {
		t.Helper()
		ch := make(chan *Shape, 1)
		go func() {
			ch <- Stroke(cs, st, 0.25)
		}()
		select {
		case out := <-ch:
			return out
		case <-time.After(2 * time.Second):
			t.Fatalf("Stroke hung for dash=%v offset=%v", st.Dash, st.DashOffset)
			return nil
		}
	}

	shortSeg := []Contour{{Pts: []Pt{{0, 10}, {10, 10}}}}
	rDash := image.Rect(0, 8, 10, 12)
	sNeg := runStrokeBounded(shortSeg, StrokeStyle{Width: 2, Cap: CapButt, Dash: []float64{1e308, 1e308}, DashOffset: -1})
	if !allFinite(sNeg) {
		t.Fatal("infinite-period negative offset dash produced non-finite shape")
	}
	covNeg := Coverage(sNeg, rDash)
	if covNeg.AlphaAt(0, 2).A != 0 || covNeg.AlphaAt(5, 2).A != 255 {
		t.Fatalf("infinite-period DashOffset=-1 mismatch: x0=%d x5=%d", covNeg.AlphaAt(0, 2).A, covNeg.AlphaAt(5, 2).A)
	}

	sPos := runStrokeBounded(shortSeg, StrokeStyle{Width: 2, Cap: CapButt, Dash: []float64{1e308, 1e308}, DashOffset: 1})
	if !allFinite(sPos) {
		t.Fatal("infinite-period positive offset dash produced non-finite shape")
	}
	covPos := Coverage(sPos, rDash)
	if covPos.AlphaAt(0, 2).A != 255 || covPos.AlphaAt(5, 2).A != 255 {
		t.Fatalf("infinite-period DashOffset=+1 mismatch: x0=%d x5=%d", covPos.AlphaAt(0, 2).A, covPos.AlphaAt(5, 2).A)
	}

	sPosStep := runStrokeBounded(shortSeg, StrokeStyle{Width: 2, Cap: CapButt, Dash: []float64{2, 1e308}, DashOffset: 3})
	covPosStep := Coverage(sPosStep, rDash)
	if !allFinite(sPosStep) || covPosStep.AlphaAt(0, 2).A != 0 || covPosStep.AlphaAt(5, 2).A != 0 {
		t.Fatalf("infinite-period multi-step +offset mismatch: x0=%d x5=%d", covPosStep.AlphaAt(0, 2).A, covPosStep.AlphaAt(5, 2).A)
	}
	sNegStep := runStrokeBounded(shortSeg, StrokeStyle{Width: 2, Cap: CapButt, Dash: []float64{1e308, 2}, DashOffset: -3})
	covNegStep := Coverage(sNegStep, rDash)
	if !allFinite(sNegStep) || covNegStep.AlphaAt(0, 2).A != 255 || covNegStep.AlphaAt(1, 2).A != 0 || covNegStep.AlphaAt(5, 2).A != 255 {
		t.Fatalf("huge-period multi-step -offset mismatch: x0=%d x1=%d x5=%d", covNegStep.AlphaAt(0, 2).A, covNegStep.AlphaAt(1, 2).A, covNegStep.AlphaAt(5, 2).A)
	}
	sInfStep := runStrokeBounded(shortSeg, StrokeStyle{Width: 2, Cap: CapButt, Dash: []float64{1e308, 1e308, 2, 1}, DashOffset: -4})
	covInfStep := Coverage(sInfStep, rDash)
	if !allFinite(sInfStep) || covInfStep.AlphaAt(0, 2).A != 0 || covInfStep.AlphaAt(5, 2).A != 255 {
		t.Fatalf("infinite-period multi-step -offset mismatch: x0=%d x5=%d", covInfStep.AlphaAt(0, 2).A, covInfStep.AlphaAt(5, 2).A)
	}

	// 3. Non-finite total length falls back to solid stroke cleanly; finite segment with
	// non-finite dash period steps through the pattern instead of miscomputing total/period.
	sInfTotal := runStrokeBounded(longLine, StrokeStyle{Width: 4, Cap: CapButt, Dash: []float64{4, 4}})
	if !allFinite(sInfTotal) || Coverage(sInfTotal, rOrigin).AlphaAt(4, 4).A != 255 {
		t.Fatal("dashed +/-1e308 line did not cleanly fall back to solid finite stroke")
	}
	sHugeFin := runStrokeBounded([]Contour{{Pts: []Pt{{0, 0}, {1e308, 0}}}}, StrokeStyle{Width: 4, Cap: CapButt, Dash: []float64{1e308, 4}})
	if !allFinite(sHugeFin) || Coverage(sHugeFin, rOrigin).AlphaAt(4, 4).A != 255 {
		t.Fatal("finite 1e308 line with infinite period dash failed")
	}
}
