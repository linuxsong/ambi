package paint

import (
	"bytes"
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

func TestCurveStrokeSmoothInteriorJoins(t *testing.T) {
	t.Run("high_curvature_cubic_and_quad_suppress_miter_spikes_and_bevel_facets", func(t *testing.T) {
		// Narrow hairpin curves whose flattened polyline turns sharply at the apex:
		// without smooth interior flags, JoinMiter emits a spike far past apex+hw
		// and JoinBevel flattens the apex compared to a true round bend.
		cases := []struct {
			name    string
			build   func() *Path
			apexX   float64
			apexY   float64
			hw      float64
			tol     float64
			maxOver float64
		}{
			{
				name: "cubic_high_curvature_spike",
				build: func() *Path {
					var p Path
					p.MoveTo(10, 40)
					// High-curvature turn where max-depth discrete chords meet at ~144 deg:
					// unsmoothed JoinMiter (default MiterLimit=4) shoots a ~3*hw spike, while
					// unsmoothed JoinBevel chops off the apex.
					p.CubicTo(90, 39.95, 90, 40.05, 10, 40)
					return &p
				},
				// Peak at t=0.5: x = 0.125*10 + 0.375*90 + 0.375*90 + 0.125*10 = 70.
				apexX:   70,
				apexY:   40,
				hw:      8,
				tol:     0.25,
				maxOver: 0.5,
			},
			{
				name: "quad_high_curvature_spike",
				build: func() *Path {
					var p Path
					p.MoveTo(10, 40)
					p.QuadTo(130, 40, 10, 40.08)
					return &p
				},
				// Peak at t=0.5: x = 0.25*10 + 0.5*130 + 0.25*10 = 70.
				apexX:   70,
				apexY:   40,
				hw:      8,
				tol:     0.25,
				maxOver: 0.5,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := tc.build()
				stMiter := StrokeStyle{Width: 2 * tc.hw, Join: JoinMiter}
				stBevel := StrokeStyle{Width: 2 * tc.hw, Join: JoinBevel}
				stRound := StrokeStyle{Width: 2 * tc.hw, Join: JoinRound}

				opMiter := Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: &stMiter, Tolerance: tc.tol}
				opBevel := Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: &stBevel, Tolerance: tc.tol}
				opRound := Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: &stRound, Tolerance: tc.tol}

				shMiter, okM := opMiter.Shape()
				shBevel, okB := opBevel.Shape()
				shRound, okR := opRound.Shape()
				if !okM || !okB || !okR {
					t.Fatalf("Shape failed: miter=%v bevel=%v round=%v", okM, okB, okR)
				}

				_, hiM, _ := shMiter.Bounds()
				_, hiB, _ := shBevel.Bounds()
				_, hiR, _ := shRound.Bounds()
				if hiM.X > tc.apexX+tc.hw+tc.maxOver {
					t.Errorf("JoinMiter curve spiked past apex+hw: hi.X=%.3f, want <= %.3f", hiM.X, tc.apexX+tc.hw+tc.maxOver)
				}
				// Interior smooth samples share JoinRound semantics, so apex reach matches JoinRound.
				if math.Abs(hiM.X-hiR.X) > 1e-9 || math.Abs(hiB.X-hiR.X) > 1e-9 {
					t.Errorf("smooth interior apex mismatch: miter=%.6f bevel=%.6f round=%.6f", hiM.X, hiB.X, hiR.X)
				}

				// Control check: forcing Smooth=nil proves raw sharp joins produce a >2*hw miter spike
				// and chop off the apex under JoinBevel at standard tolerance.
				csRaw, _ := flatten(p, Transform{Scale: 1}, tc.tol, tc.hw, false)
				shRawMiter := Stroke(csRaw, stMiter, tc.tol)
				_, hiRawM, _ := shRawMiter.Bounds()
				if hiRawM.X <= tc.apexX+2*tc.hw {
					t.Errorf("expected unsmoothed hairpin control to spike past %.1f, got %.3f", tc.apexX+2*tc.hw, hiRawM.X)
				}
				shRawBevel := Stroke(csRaw, stBevel, tc.tol)
				_, hiRawB, _ := shRawBevel.Bounds()
				if hiRawB.X >= tc.apexX+tc.hw-2.0 {
					t.Errorf("expected unsmoothed bevel hairpin control to flatten below %.1f, got %.3f", tc.apexX+tc.hw-2.0, hiRawB.X)
				}

				// Verify identical coverage across JoinMiter, JoinBevel, and JoinRound for an open single curve.
				r := image.Rect(0, 0, 100, 80)
				covM := Coverage(shMiter, r)
				covR := Coverage(shRound, r)
				covB := Coverage(shBevel, r)
				if !bytes.Equal(covM.Pix, covR.Pix) || !bytes.Equal(covB.Pix, covR.Pix) {
					t.Errorf("open single-curve coverage differs across JoinMiter/JoinBevel/JoinRound")
				}
			})
		}

		// Near-180-degree reversal hairpin (exceeds MiterLimit if unsmoothed) must still produce
		// a full smooth round bend at apex+hw rather than a beveled flat chop.
		var rev Path
		rev.MoveTo(10, 40)
		rev.CubicTo(90, 39.999, 90, 40.001, 10, 40)
		shRevM, okRM := (&Operation{Path: &rev, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 16, Join: JoinMiter}, Tolerance: 0.25}).Shape()
		shRevR, okRR := (&Operation{Path: &rev, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 16, Join: JoinRound}, Tolerance: 0.25}).Shape()
		if !okRM || !okRR {
			t.Fatalf("near-180 hairpin Shape failed: miter=%v round=%v", okRM, okRR)
		}
		_, hiRevM, _ := shRevM.Bounds()
		_, hiRevR, _ := shRevR.Bounds()
		if hiRevM.X < 77.5 || math.Abs(hiRevM.X-hiRevR.X) > 1e-9 {
			t.Errorf("near-180 hairpin miter apex = %.4f, round = %.4f (want ~78.0)", hiRevM.X, hiRevR.X)
		}
	})

	t.Run("explicit_curve_junctions_and_closed_seam_preserve_miter_and_bevel", func(t *testing.T) {
		// Lemon/eye closed contour made of two quadratic arcs meeting at sharp explicit corners
		// (20, 50) [Close seam] and (100, 50) [QuadTo junction].
		var p Path
		p.MoveTo(20, 50)
		p.QuadTo(60, 10, 100, 50)
		p.QuadTo(60, 90, 20, 50)
		p.Close()

		const width = 12.0
		const hw = width / 2
		r := image.Rect(0, 0, 120, 100)

		renderJoin := func(j Join) (*Shape, *image.Alpha) {
			st := StrokeStyle{Width: width, Join: j, MiterLimit: 10}
			op := Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &st, Tolerance: 0.25}
			sh, ok := op.Shape()
			if !ok {
				t.Fatalf("Shape failed for join %v", j)
			}
			return sh, Coverage(sh, r)
		}

		shMiter, covMiter := renderJoin(JoinMiter)
		shBevel, covBevel := renderJoin(JoinBevel)
		shRound, covRound := renderJoin(JoinRound)

		loM, hiM, _ := shMiter.Bounds()
		loB, hiB, _ := shBevel.Bounds()
		loR, hiR, _ := shRound.Bounds()

		// Explicit sharp corners at x=20 (close seam) and x=100 (curve junction) meet at 90 deg:
		// miter reaches hw*sqrt(2) ≈ 8.485 px beyond x=20 and x=100 (vs round hw=6, bevel hw/sqrt(2)≈4.24).
		if !(loM.X < 20-hw-1.5 && hiM.X > 100+hw+1.5) {
			t.Errorf("explicit miter corners lost: loM.X=%.2f hiM.X=%.2f", loM.X, hiM.X)
		}
		if !(loB.X > loR.X+0.5 && hiB.X < hiR.X-0.5) {
			t.Errorf("explicit bevel corners not beveled vs round: bevel=[%.2f..%.2f] round=[%.2f..%.2f]",
				loB.X, hiB.X, loR.X, hiR.X)
		}
		// Miter tips beyond round radius must be painted only in JoinMiter (tip reaches x=108.49 / x=11.51).
		if covMiter.AlphaAt(106, 50).A != 255 || covMiter.AlphaAt(107, 50).A < 200 ||
			covRound.AlphaAt(107, 50).A != 0 || covBevel.AlphaAt(107, 50).A != 0 {
			t.Errorf("junction miter tip (106..107,50): miter=(%d,%d) round=%d bevel=%d",
				covMiter.AlphaAt(106, 50).A, covMiter.AlphaAt(107, 50).A,
				covRound.AlphaAt(107, 50).A, covBevel.AlphaAt(107, 50).A)
		}
		if covMiter.AlphaAt(13, 50).A != 255 || covMiter.AlphaAt(12, 50).A < 200 ||
			covRound.AlphaAt(12, 50).A != 0 || covBevel.AlphaAt(12, 50).A != 0 {
			t.Errorf("close-seam miter tip (13..12,50): miter=(%d,%d) round=%d bevel=%d",
				covMiter.AlphaAt(13, 50).A, covMiter.AlphaAt(12, 50).A,
				covRound.AlphaAt(12, 50).A, covBevel.AlphaAt(12, 50).A)
		}
		// Top/bottom curve midpoints (x=60, y=30 and y=70) are smooth interior samples:
		// vertical reach matches JoinRound for both JoinMiter and JoinBevel.
		if math.Abs(loM.Y-loR.Y) > 1e-6 || math.Abs(hiM.Y-hiR.Y) > 1e-6 ||
			math.Abs(loB.Y-loR.Y) > 1e-6 || math.Abs(hiB.Y-hiR.Y) > 1e-6 {
			t.Errorf("smooth curve top/bottom mismatch: miter=[%.4f..%.4f] bevel=[%.4f..%.4f] round=[%.4f..%.4f]",
				loM.Y, hiM.Y, loB.Y, hiB.Y, loR.Y, hiR.Y)
		}
	})

	t.Run("arc_interior_smooth_while_line_arc_junctions_keep_miter_and_bevel", func(t *testing.T) {
		// Semicircle closed with a diameter chord: arc interior is smooth, while the two
		// 90-degree corners between the arc endpoints and closing chord are explicit corners.
		var p Path
		p.Arc(60, 60, 20, 0, math.Pi)
		p.Close()

		const width = 12.0
		stM := StrokeStyle{Width: width, Join: JoinMiter, MiterLimit: 10}
		stB := StrokeStyle{Width: width, Join: JoinBevel}
		stR := StrokeStyle{Width: width, Join: JoinRound}

		shM, okM := (&Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &stM, Tolerance: 0.25}).Shape()
		shB, okB := (&Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &stB, Tolerance: 0.25}).Shape()
		shR, okR := (&Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &stR, Tolerance: 0.25}).Shape()
		if !okM || !okB || !okR {
			t.Fatalf("arc D-shape failed: miter=%v bevel=%v round=%v", okM, okB, okR)
		}
		// At (80, 60) the arc meets the closing horizontal chord at 90 degrees -> outer corner (86, 54).
		r := image.Rect(0, 0, 120, 120)
		covM, covB, covR := Coverage(shM, r), Coverage(shB, r), Coverage(shR, r)
		if covM.AlphaAt(85, 55).A != 255 || covB.AlphaAt(85, 55).A != 0 {
			t.Errorf("arc-chord explicit corner (85,55): miter=%d bevel=%d round=%d",
				covM.AlphaAt(85, 55).A, covB.AlphaAt(85, 55).A, covR.AlphaAt(85, 55).A)
		}
		// Along the bottom arc interior (y > 75), JoinMiter and JoinBevel match JoinRound.
		_, hiM, _ := shM.Bounds()
		_, hiB, _ := shB.Bounds()
		_, hiR, _ := shR.Bounds()
		if math.Abs(hiM.Y-hiR.Y) > 1e-6 || math.Abs(hiB.Y-hiR.Y) > 1e-6 {
			t.Errorf("arc interior bottom mismatch: miter=%.4f bevel=%.4f round=%.4f", hiM.Y, hiB.Y, hiR.Y)
		}
	})

	t.Run("stroke_in_user_space_anisotropic_scale", func(t *testing.T) {
		// Combine a high-curvature cubic hairpin with an explicit right-angle LineTo corner,
		// stroked in user space and stretched anisotropically (3x in X, 1x in Y).
		var p Path
		p.MoveTo(10, 40)
		p.CubicTo(40, 39.8, 40, 40.2, 10, 40)
		p.LineTo(10, 70)

		tr := AffineTransform(3, 0, 0, 1, 10, 10)
		stM := StrokeStyle{Width: 10, Join: JoinMiter, MiterLimit: 20}
		stB := StrokeStyle{Width: 10, Join: JoinBevel}
		stR := StrokeStyle{Width: 10, Join: JoinRound}

		shM, okM := (&Operation{Path: &p, Transform: tr, Stroke: &stM, StrokeInUserSpace: true, Tolerance: 0.25}).Shape()
		shB, okB := (&Operation{Path: &p, Transform: tr, Stroke: &stB, StrokeInUserSpace: true, Tolerance: 0.25}).Shape()
		shR, okR := (&Operation{Path: &p, Transform: tr, Stroke: &stR, StrokeInUserSpace: true, Tolerance: 0.25}).Shape()
		if !okM || !okB || !okR {
			t.Fatalf("user-space anisotropic Shape failed: miter=%v bevel=%v round=%v", okM, okB, okR)
		}

		// User-space cubic peak is at x=32.5, hw=5 -> max user x <= 37.5 -> physical x <= 10 + 3*37.5 = 122.5.
		_, hiM, _ := shM.Bounds()
		_, hiR, _ := shR.Bounds()
		if hiM.X > 124 || math.Abs(hiM.X-hiR.X) > 1e-6 {
			t.Errorf("anisotropic user-space cubic hairpin spiked: hiM.X=%.4f hiR.X=%.4f", hiM.X, hiR.X)
		}
		// Explicit 90-degree corner at user (10, 40) -> physical (40, 50), outer miter corner reaches
		// user (5, 35) -> physical (25, 45). JoinMiter covers it; JoinBevel does not.
		r := image.Rect(0, 0, 140, 100)
		covM, covB := Coverage(shM, r), Coverage(shB, r)
		if covM.AlphaAt(26, 46).A != 255 || covB.AlphaAt(26, 46).A != 0 {
			t.Errorf("anisotropic explicit corner (26,46): miter=%d bevel=%d",
				covM.AlphaAt(26, 46).A, covB.AlphaAt(26, 46).A)
		}
	})
}

func TestOutlinerDedupSmoothConservativeMerge(t *testing.T) {
	t.Run("adjacent_and_closing_collapse_uses_logical_and", func(t *testing.T) {
		var o outliner
		o.eps = 1e-6

		// Mix NaN skip, adjacent collapses (T&&T, T&&F, F&&T, F&&F), and closing collapse (T&&F -> F).
		pts := []Pt{
			{0, 0},
			{math.NaN(), 5},
			{10, 0}, {10 + 1e-9, 0}, // T && T -> T
			{20, 0}, {20 + 1e-9, 0}, // T && F -> F
			{30, 0}, {30 + 1e-9, 0}, // F && T -> F
			{40, 0}, {40 + 1e-9, 0}, // F && F -> F
			{0 + 1e-9, 0}, // closes onto index 0 (T && F -> F)
		}
		smooth := []bool{
			true,
			true,
			true, true,
			true, false,
			false, true,
			false, false,
			false,
		}
		gotPts, gotSmooth := o.dedup(pts, smooth, true)
		wantSmooth := []bool{false, true, false, false, false}
		if len(gotPts) != len(wantSmooth) || !slices.Equal(gotSmooth, wantSmooth) {
			t.Fatalf("dedup conservative merge got pts=%d smooth=%v, want %v", len(gotPts), gotSmooth, wantSmooth)
		}

		// Closing collapse with both true stays true.
		ptsClosedTrue := []Pt{{0, 0}, {10, 0}, {5, 10}, {0, 0}}
		gotPts2, gotSmooth2 := o.dedup(ptsClosedTrue, []bool{true, true, true, true}, true)
		if len(gotPts2) != 3 || !slices.Equal(gotSmooth2, []bool{true, true, true}) {
			t.Fatalf("closed all-smooth dedup got pts=%d smooth=%v", len(gotPts2), gotSmooth2)
		}

		// Mismatched smooth length is ignored safely without panic.
		gotPts3, gotSmooth3 := o.dedup([]Pt{{0, 0}, {10, 0}}, []bool{true}, false)
		if len(gotPts3) != 2 || gotSmooth3 != nil {
			t.Fatalf("mismatched smooth length got pts=%d smooth=%v, want nil", len(gotPts3), gotSmooth3)
		}
	})

	t.Run("coincident_curve_sample_cannot_swallow_explicit_hard_corner", func(t *testing.T) {
		// Explicit 90-degree corner at (20, 20) immediately preceded by a coincident smooth sample
		// and followed by another coincident smooth sample: smooth && false && smooth must stay false.
		c := Contour{
			Pts:    []Pt{{4, 20}, {20 - 1e-11, 20}, {20, 20}, {20, 20 - 1e-11}, {20, 4}},
			Smooth: []bool{false, true, false, true, false},
		}
		st := StrokeStyle{Width: 10, Join: JoinMiter, MiterLimit: 10}
		sh := Stroke([]Contour{c}, st, 0.25)
		cov := Coverage(sh, image.Rect(0, 0, 32, 32))
		// Outer miter corner at (24, 24) must remain fully covered (would be 0 if corner turned smooth/round).
		if got := cov.AlphaAt(24, 24).A; got != 255 {
			t.Errorf("coincident smooth sample swallowed hard miter corner at (24,24): alpha=%d, want 255", got)
		}

		// Symmetric explicit peak cusp built from two cubics whose zero-length end control handles
		// (c2 == end, next c1 == start) bunch dense smooth samples right against the explicit peak (40, 20).
		var p Path
		p.MoveTo(10, 60)
		p.CubicTo(30, 60, 40, 20, 40, 20)
		p.CubicTo(40, 20, 50, 60, 70, 60)
		op := Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 10, Join: JoinMiter, MiterLimit: 10}, Tolerance: 0.25}
		shCusp, ok := op.Shape()
		if !ok {
			t.Fatal("symmetric cusp Shape failed")
		}
		opBevel := Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 10, Join: JoinBevel}, Tolerance: 0.25}
		shCuspBevel, _ := opBevel.Shape()
		loM, _, _ := shCusp.Bounds()
		loB, _, _ := shCuspBevel.Bounds()
		// Peak at (40, 20) points upward (-y): JoinMiter must extend strictly above JoinBevel/JoinRound.
		if !(loM.Y < loB.Y-3.0) {
			t.Errorf("symmetric explicit cusp lost upward miter extension: miterLoY=%.2f bevelLoY=%.2f",
				loM.Y, loB.Y)
		}
	})
}

func TestCurveStrokeDashSmoothPreservation(t *testing.T) {
	t.Run("dash_preserves_smooth_interior_and_explicit_corner_and_cut_caps", func(t *testing.T) {
		// Contour with a smooth 90-degree curve bend at (40, 20) and an explicit 90-degree corner at (40, 60).
		c := Contour{
			Pts:    []Pt{{10, 20}, {40, 20}, {40, 60}, {10, 60}},
			Smooth: []bool{false, true, false, false},
		}
		// Long dash covering both vertices, preceded/followed by cut gaps so cut endpoints exercise capAt.
		st := StrokeStyle{
			Width:      10,
			Cap:        CapButt,
			Join:       JoinMiter,
			MiterLimit: 10,
			Dash:       []float64{5, 5, 85, 5},
		}
		sh := Stroke([]Contour{c}, st, 0.25)
		cov := Coverage(sh, image.Rect(0, 0, 60, 80))

		// At smooth vertex (40, 20), outer corner pixel (44, 15) must NOT be covered by a miter spike.
		if got := cov.AlphaAt(44, 15).A; got != 0 {
			t.Errorf("dashed smooth vertex (40,20) emitted miter spike at (44,15): alpha=%d, want 0", got)
		}
		// At explicit corner (40, 60), outer miter corner pixel (44, 64) MUST stay covered.
		if got := cov.AlphaAt(44, 64).A; got != 255 {
			t.Errorf("dashed explicit corner (40,60) lost miter at (44,64): alpha=%d, want 255", got)
		}
		// Gap [15..20] on top segment must remain empty, proving cut endpoints received CapButt (not extended).
		if got := cov.AlphaAt(17, 20).A; got != 0 {
			t.Errorf("dash gap at (17,20) not cut cleanly: alpha=%d, want 0", got)
		}
	})

	t.Run("closed_curve_dash_and_in_dash_dedup_and_zero_dot", func(t *testing.T) {
		// Closed curve contour with dashed miter stroke covers closed&&track walkSmooth wrapping.
		var p Path
		p.MoveTo(20, 40)
		p.QuadTo(60, 5, 100, 40)
		p.QuadTo(60, 75, 20, 40)
		p.Close()
		st := StrokeStyle{Width: 8, Cap: CapRound, Join: JoinMiter, Dash: []float64{18, 6}}
		sh, ok := (&Operation{Path: &p, Transform: Transform{Scale: 1}, Stroke: &st, Tolerance: 0.25}).Shape()
		if !ok || sh.Polygons() < 4 {
			t.Fatalf("closed dashed curve failed: ok=%v polys=%d", ok, sh.Polygons())
		}

		// Directly exercise dash() in-place near-point dedup with smooth flags and zero-length dot.
		var dst Shape
		o := outliner{eps: 1e-6}
		o.init(&dst, StrokeStyle{Width: 6, Cap: CapRound, Join: JoinMiter}, 0.25, 1e-6)
		piece := []Pt{{0, 0}, {10, 0}, {10 + 1e-9, 0}, {10, 10}}
		pieceSmooth := []bool{false, true, false, false}
		o.dash(piece, pieceSmooth, Pt{10, 0}, Pt{10, 10})
		// Collapsed (10,0) had true && false -> false, so outer miter point (13, -3) must appear.
		if !slices.ContainsFunc(dst.Pts, func(pt Pt) bool { return near(pt, Pt{13, -3}) }) {
			t.Errorf("in-dash dedup failed to preserve hard corner miter (13,-3): %v", dst.Pts)
		}
		// Zero-length dash dot with smooth slice aligned.
		before := dst.Polygons()
		o.dash([]Pt{{5, 5}, {5 + 1e-9, 5}}, []bool{false, true}, Pt{0, 5}, Pt{10, 5})
		if dst.Polygons() != before+1 {
			t.Errorf("zero-length dash dot with smooth slice did not emit dot")
		}
	})

	t.Run("multi_contour_dash_preflight_and_budget_overflow_fallback", func(t *testing.T) {
		// Multi-contour path with curves + duplicate vertices exercises operation.go:strokePath
		// in-place dedup of both Pts and Smooth, plus overflow fallback preserving smooth joins.
		buildMultiCurve := func(lineLen float32) *Path {
			var p Path
			// Contour 0: high-curvature cubic hairpin + duplicate vertex.
			p.MoveTo(10, 40)
			p.LineTo(10, 40)
			p.CubicTo(90, 39.6, 90, 40.4, 10, 40)
			// Contour 1: second subpath with lineLen controlling dash budget.
			p.MoveTo(10, 80)
			p.LineTo(10+lineLen, 80)
			return &p
		}

		// Normal multi-contour dash (within budget).
		stOK := StrokeStyle{Width: 8, Join: JoinMiter, MiterLimit: 20, Dash: []float64{20, 4}}
		shOK, ok := (&Operation{Path: buildMultiCurve(40), Transform: Transform{Scale: 1}, Stroke: &stOK, Tolerance: 0.25}).Shape()
		if !ok || shOK.Polygons() < 3 {
			t.Fatalf("multi-contour dashed curve failed: ok=%v polys=%d", ok, shOK.Polygons())
		}
		_, hiOK, _ := shOK.Bounds()
		if hiOK.X > 75 {
			t.Errorf("multi-contour dashed cubic hairpin spiked: hi.X=%.3f, want <= 75", hiOK.X)
		}

		// Overflow budget directly inside outliner.dashed with track=true (exercises budget==0 && track
		// early exit and solid fallback still keeping smooth curve joins without miter spike).
		var pCurve Path
		pCurve.MoveTo(10, 40)
		pCurve.CubicTo(90, 39.6, 90, 40.4, 10, 40)
		cs, okF := flatten(&pCurve, Transform{Scale: 1}, 0.25, 4, true)
		if !okF || len(cs) != 1 || cs[0].Smooth == nil {
			t.Fatalf("curve flatten failed: ok=%v", okF)
		}
		patOverflow := make([]float64, maxDashes+2)
		patOverflow[0], patOverflow[maxDashes] = 1, 1e6
		shFallback := Stroke(cs, StrokeStyle{Width: 8, Join: JoinMiter, MiterLimit: 20, Dash: patOverflow}, 0.25)
		_, hiFB, _ := shFallback.Bounds()
		if hiFB.X > 75 {
			t.Errorf("dash-overflow solid fallback lost smooth flags and spiked: hi.X=%.3f, want <= 75", hiFB.X)
		}
	})
}

func TestOutlinerPoolTrimBoundaries(t *testing.T) {
	// Nil receiver must be a no-op.
	(*outliner)(nil).trim()

	// Exact pool cap must retain all scratch buffers.
	atCap := outliner{
		s:           &Shape{},
		pts:         make([]Pt, 0, maxPooledOutlinerPts),
		dirs:        make([]Pt, 0, maxPooledOutlinerPts),
		piece:       make([]Pt, 0, maxPooledOutlinerPts),
		smooth:      make([]bool, 0, maxPooledOutlinerSmooth),
		pieceSmooth: make([]bool, 0, maxPooledOutlinerSmooth),
	}
	atCap.trim()
	if atCap.s != nil {
		t.Fatal("outliner.trim did not clear target Shape pointer")
	}
	if atCap.pts == nil || atCap.dirs == nil || atCap.piece == nil || atCap.smooth == nil || atCap.pieceSmooth == nil {
		t.Fatal("outliner.trim dropped scratch buffers at exact pool cap")
	}
	if cap(atCap.pts) != maxPooledOutlinerPts || cap(atCap.smooth) != maxPooledOutlinerSmooth || cap(atCap.pieceSmooth) != maxPooledOutlinerSmooth {
		t.Fatalf("unexpected retained caps: pts=%d smooth=%d pieceSmooth=%d",
			cap(atCap.pts), cap(atCap.smooth), cap(atCap.pieceSmooth))
	}

	// Cap + 1 must drop all oversized scratch buffers.
	overCap := outliner{
		pts:         make([]Pt, 0, maxPooledOutlinerPts+1),
		dirs:        make([]Pt, 0, maxPooledOutlinerPts+1),
		piece:       make([]Pt, 0, maxPooledOutlinerPts+1),
		smooth:      make([]bool, 0, maxPooledOutlinerSmooth+1),
		pieceSmooth: make([]bool, 0, maxPooledOutlinerSmooth+1),
	}
	overCap.trim()
	if overCap.pts != nil || overCap.dirs != nil || overCap.piece != nil || overCap.smooth != nil || overCap.pieceSmooth != nil {
		t.Fatalf("outliner.trim retained oversized buffers: pts=%d dirs=%d piece=%d smooth=%d pieceSmooth=%d",
			cap(overCap.pts), cap(overCap.dirs), cap(overCap.piece), cap(overCap.smooth), cap(overCap.pieceSmooth))
	}

	// End-to-end oversized smooth dashed contour drives outliner growth past pool caps
	// and verifies trim() executes on pool return without error.
	nOver := maxPooledOutlinerSmooth + 32
	pts := make([]Pt, nOver)
	smooth := make([]bool, nOver)
	for i := range nOver {
		pts[i] = Pt{float64(i) * 0.5, math.Sin(float64(i) * 0.05)}
		smooth[i] = i > 0 && i < nOver-1
	}
	var dst Shape
	// One dash spans all nOver vertices so piece and pieceSmooth both grow past maxPooledOutlinerSmooth.
	StrokeOutline(&dst, []Contour{{Pts: pts, Smooth: smooth}}, StrokeStyle{
		Width: 2,
		Join:  JoinMiter,
		Dash:  []float64{float64(nOver), 10},
	}, 0.25)
	if dst.Polygons() != 1 {
		t.Fatalf("oversized smooth dashed outline polygons = %d, want 1", dst.Polygons())
	}
}
