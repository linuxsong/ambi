package paint

import (
	"cmp"
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

// unionScene returns overlapping convex polygons, rotated bars and rings in
// a 40×40 square, wound either way, so nonzero overlaps both merge and cut.
func unionScene(rng *rand.Rand) *Shape {
	s := &Shape{}
	add := func(pts []Pt, reverse bool) {
		if reverse {
			slices.Reverse(pts)
		}
		s.add(pts...)
	}
	for range 2 + rng.IntN(5) {
		cx, cy := 4+rng.Float64()*32, 4+rng.Float64()*32
		switch rng.IntN(3) {
		case 0: // convex polygon
			n, r := 5+rng.IntN(8), 2+rng.Float64()*8
			a0 := rng.Float64() * 2 * math.Pi
			pts := make([]Pt, n)
			for i := range pts {
				a := a0 + (float64(i)+0.3*rng.Float64())*2*math.Pi/float64(n)
				pts[i] = Pt{cx + r*math.Cos(a), cy + r*math.Sin(a)}
			}
			add(pts, rng.IntN(4) == 0)
		case 1: // bar
			a := rng.Float64() * math.Pi
			l, w := 3+rng.Float64()*20, 1.5+rng.Float64()*5
			dx, dy := math.Cos(a)*l/2, math.Sin(a)*l/2
			nx, ny := -math.Sin(a)*w/2, math.Cos(a)*w/2
			add([]Pt{{cx - dx - nx, cy - dy - ny}, {cx + dx - nx, cy + dy - ny}, {cx + dx + nx, cy + dy + ny}, {cx - dx + nx, cy - dy + ny}}, rng.IntN(4) == 0)
		default: // ring: the inner circle winds the other way
			ro := 3 + rng.Float64()*8
			ri := ro - 1.5 - rng.Float64()*(ro-2)
			ring := func(r float64, reverse bool) {
				pts := make([]Pt, 48)
				for i := range pts {
					a := float64(i) * 2 * math.Pi / 48
					pts[i] = Pt{cx + r*math.Cos(a), cy + r*math.Sin(a)}
				}
				add(pts, reverse)
			}
			ring(ro, false)
			if ri > 0.5 {
				ring(ri, true)
			}
		}
	}
	return s
}

// sampledNonzero returns the nonzero coverage of each pixel of r, in 1/255
// steps, sampled on an n×n grid per pixel; it finds the same sample points
// as exactCoverage, a scanline at a time.
func sampledNonzero(s *Shape, r image.Rectangle, n int) func(x, y int) float64 {
	w, h := r.Dx(), r.Dy()
	hits := make([]int, w*h)
	type crossing struct {
		x    float64
		wind int
	}
	var xs []crossing
	for sy := range h * n {
		py := float64(r.Min.Y) + (float64(sy)+0.5)/float64(n)
		xs = xs[:0]
		for k := range s.Polygons() {
			poly := s.Polygon(k)
			for e := range poly {
				a, b := poly[e], poly[(e+1)%len(poly)]
				if (a.Y <= py) != (b.Y <= py) {
					d := 1
					if a.Y > b.Y {
						d = -1
					}
					xs = append(xs, crossing{a.X + (py-a.Y)*(b.X-a.X)/(b.Y-a.Y), d})
				}
			}
		}
		slices.SortFunc(xs, func(a, b crossing) int { return cmp.Compare(a.x, b.x) })
		wind, i := 0, 0
		for sx := range w * n {
			px := float64(r.Min.X) + (float64(sx)+0.5)/float64(n)
			for ; i < len(xs) && xs[i].x <= px; i++ {
				wind += xs[i].wind
			}
			if wind != 0 {
				hits[sy/n*w+sx/n]++
			}
		}
	}
	return func(x, y int) float64 { return float64(hits[(y-r.Min.Y)*w+x-r.Min.X]) / float64(n*n) * 255 }
}

// edgeError compares coverage got with the reference want over the pixels
// where they do not both agree on empty (0) or full (255), returning the
// mean and largest difference in 1/255 steps and the number of such pixels.
// Full-pixel flips (0 vs 255) are counted rather than skipped.
func edgeError(got *image.Alpha, want func(x, y int) float64) (mean, worst float64, n int) {
	b := got.Bounds()
	sum := 0.0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			g, w := float64(got.AlphaAt(x, y).A), want(x, y)
			if (g == 0 && w < 0.5) || (g == 255 && w > 254.5) {
				continue
			}
			d := math.Abs(g - w)
			sum += d
			worst = max(worst, d)
			n++
		}
	}
	if n > 0 {
		mean = sum / float64(n)
	}
	return mean, worst, n
}

func TestEdgeErrorCatchesFullPixelFlip(t *testing.T) {
	mk := func(a ...uint8) *image.Alpha {
		m := image.NewAlpha(image.Rect(0, 0, len(a), 1))
		copy(m.Pix, a)
		return m
	}
	wantFn := func(vals ...float64) func(x, y int) float64 {
		return func(x, y int) float64 { return vals[x] }
	}
	if mean, worst, n := edgeError(mk(0, 255), wantFn(0, 255)); n != 0 || mean != 0 || worst != 0 {
		t.Fatalf("matching endpoints: got n=%d mean=%v worst=%v, want 0", n, mean, worst)
	}
	if mean, worst, n := edgeError(mk(0, 255, 0), wantFn(0, 255, 255)); n != 1 || mean != 255 || worst != 255 {
		t.Fatalf("dropped full pixel (0 vs 255): got n=%d mean=%v worst=%v, want 1/255/255", n, mean, worst)
	}
	if mean, worst, n := edgeError(mk(0, 255, 255), wantFn(0, 255, 0)); n != 1 || mean != 255 || worst != 255 {
		t.Fatalf("filled empty pixel (255 vs 0): got n=%d mean=%v worst=%v, want 1/255/255", n, mean, worst)
	}
}

type ySlabEdge struct {
	x0, y0, x1, y1 float64
	dir            int
}

func (e ySlabEdge) xAt(y float64) float64 {
	if y <= e.y0 {
		return e.x0
	}
	if y >= e.y1 {
		return e.x1
	}
	return e.x0 + (y-e.y0)/(e.y1-e.y0)*(e.x1-e.x0)
}

type ySlabActive struct {
	xTop, xBot, xMid float64
	dir              int
}

// exactNonzeroYSlab computes the exact analytic nonzero coverage of s over r
// in 1/255 steps by splitting each pixel row into crossing-free y-slabs and
// integrating each nonzero horizontal span analytically.
func exactNonzeroYSlab(s *Shape, r image.Rectangle) func(x, y int) float64 {
	w, h := r.Dx(), r.Dy()
	cov := make([]float64, w*h)
	if s == nil || w <= 0 || h <= 0 {
		return func(x, y int) float64 { return 0 }
	}
	rMinY, rMaxY := float64(r.Min.Y), float64(r.Max.Y)
	var edges []ySlabEdge
	for k := range s.Polygons() {
		poly := s.Polygon(k)
		if len(poly) < 2 {
			continue
		}
		prev := poly[len(poly)-1]
		for _, cur := range poly {
			a, b := prev, cur
			prev = cur
			if !finite(a.X) || !finite(a.Y) || !finite(b.X) || !finite(b.Y) || a.Y == b.Y {
				continue
			}
			dir := 1
			if a.Y > b.Y {
				a, b, dir = b, a, -1
			}
			if b.Y <= rMinY || a.Y >= rMaxY {
				continue
			}
			edges = append(edges, ySlabEdge{x0: a.X, y0: a.Y, x1: b.X, y1: b.Y, dir: dir})
		}
	}
	ox := float64(r.Min.X)
	rowDiff := make([]float64, w+2)
	var active []ySlabEdge
	var ys []float64
	var slab []ySlabActive
	for row := range h {
		fy := float64(r.Min.Y + row)
		fy1 := fy + 1
		active = active[:0]
		for _, e := range edges {
			if e.y0 < fy1 && e.y1 > fy {
				active = append(active, e)
			}
		}
		if len(active) < 2 {
			continue
		}
		ys = append(ys[:0], fy, fy1)
		for _, e := range active {
			if e.y0 > fy && e.y0 < fy1 {
				ys = append(ys, e.y0)
			}
			if e.y1 > fy && e.y1 < fy1 {
				ys = append(ys, e.y1)
			}
		}
		for i := 0; i < len(active); i++ {
			ei := active[i]
			for j := i + 1; j < len(active); j++ {
				ej := active[j]
				lo := max(fy, max(ei.y0, ej.y0))
				hi := min(fy1, min(ei.y1, ej.y1))
				if !(lo < hi) {
					continue
				}
				dlo := ei.xAt(lo) - ej.xAt(lo)
				dhi := ei.xAt(hi) - ej.xAt(hi)
				if (dlo < 0 && dhi > 0) || (dlo > 0 && dhi < 0) {
					yInt := lo + (hi-lo)*dlo/(dlo-dhi)
					if yInt > fy && yInt < fy1 {
						ys = append(ys, yInt)
					}
				}
			}
		}
		slices.Sort(ys)
		m := 0
		for _, v := range ys {
			if m == 0 || v != ys[m-1] {
				ys[m] = v
				m++
			}
		}
		ys = ys[:m]
		clear(rowDiff)
		for k := 0; k+1 < len(ys); k++ {
			sa, sb := ys[k], ys[k+1]
			hs := sb - sa
			if hs <= 0 {
				continue
			}
			slab = slab[:0]
			for _, e := range active {
				if e.y0 <= sa && e.y1 >= sb {
					xTop, xBot := e.xAt(sa), e.xAt(sb)
					slab = append(slab, ySlabActive{
						xTop: xTop,
						xBot: xBot,
						xMid: 0.5 * (xTop + xBot),
						dir:  e.dir,
					})
				}
			}
			if len(slab) < 2 {
				continue
			}
			slices.SortFunc(slab, func(a, b ySlabActive) int {
				if c := cmp.Compare(a.xMid, b.xMid); c != 0 {
					return c
				}
				if c := cmp.Compare(a.xTop, b.xTop); c != 0 {
					return c
				}
				return cmp.Compare(a.xBot, b.xBot)
			})
			wind := 0
			var left ySlabActive
			for _, e := range slab {
				was := wind
				wind += e.dir
				switch {
				case was == 0 && wind != 0:
					left = e
				case was != 0 && wind == 0:
					addExactSlabEdge(rowDiff, w, hs, left.xTop-ox, left.xBot-ox, 1)
					addExactSlabEdge(rowDiff, w, hs, e.xTop-ox, e.xBot-ox, -1)
				}
			}
		}
		acc := 0.0
		rowOut := cov[row*w : row*w+w]
		for x := range w {
			acc += rowDiff[x]
			rowOut[x] = max(0, min(1, acc)) * 255
		}
	}
	return func(x, y int) float64 {
		return cov[(y-r.Min.Y)*w+x-r.Min.X]
	}
}

// addExactSlabEdge accumulates the signed analytic area derivative of one
// y-slab edge segment (from x0 to x1 over height dy) into rowDiff.
func addExactSlabEdge(rowDiff []float64, w int, dy, x0, x1, dir float64) {
	signedDy := dir * dy
	xLo, xHi := x0, x1
	if xLo > xHi {
		xLo, xHi = xHi, xLo
	}
	fw := float64(w)
	if xHi <= 0 {
		rowDiff[0] += signedDy
		return
	}
	if xLo >= fw {
		return
	}
	if xHi-xLo <= 1e-15 {
		xm := 0.5 * (xLo + xHi)
		if xm <= 0 {
			rowDiff[0] += signedDy
		} else if xm < fw {
			ix := int(math.Floor(xm))
			area := signedDy * (float64(ix+1) - xm)
			rowDiff[ix] += area
			rowDiff[ix+1] += signedDy - area
		}
		return
	}
	if xLo >= 0 && xHi <= fw {
		if ix := int(math.Floor(xLo)); xHi <= float64(ix+1) {
			area := signedDy * (float64(ix+1) - 0.5*(xLo+xHi))
			rowDiff[ix] += area
			rowDiff[ix+1] += signedDy - area
			return
		}
	}
	signedDydx := signedDy / (xHi - xLo)
	cx0 := xLo
	if cx0 < 0 {
		rowDiff[0] += signedDydx * (0 - cx0)
		cx0 = 0
	}
	cx1 := min(xHi, fw)
	for ix := int(math.Floor(cx0)); float64(ix) < cx1 && ix < w; ix++ {
		px0 := max(cx0, float64(ix))
		px1 := min(cx1, float64(ix+1))
		subDy := signedDydx * (px1 - px0)
		area := subDy * (float64(ix+1) - 0.5*(px0+px1))
		rowDiff[ix] += area
		rowDiff[ix+1] += subDy - area
	}
}

// TestFillUnionMatchesExact compares CoverageUnion with exact analytic
// nonzero y-slab coverage over random overlapping shapes (ADR-093 §10.1
// thresholds: mean ≤ 3/255, max ≤ 40/255 over non-matching pixels).
func TestFillUnionMatchesExact(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 1))
	r := image.Rect(0, 0, 40, 40)
	sum, total, worst := 0.0, 0, 0.0
	for i := range 40 {
		s := unionScene(rng)
		got := CoverageUnion(s, r)
		mean, w, n := edgeError(got, exactNonzeroYSlab(s, r))
		if w > 40 {
			t.Errorf("scene %d: max error %.1f/255", i, w)
		}
		sum += mean * float64(n)
		total += n
		worst = max(worst, w)
	}
	if mean := sum / float64(total); mean > 3 {
		t.Errorf("mean error %.2f/255", mean)
	}
	t.Logf("%d edge pixels, mean %.2f/255, max %.1f/255", total, sum/float64(total), worst)
}

// TestFillUnionMatchesSampledCrossCheck keeps the 64×64 grid sampling
// comparison as a cross-check alongside exactNonzeroYSlab.
func TestFillUnionMatchesSampledCrossCheck(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 1))
	r := image.Rect(0, 0, 40, 40)
	sum, total, worst := 0.0, 0, 0.0
	for i := range 40 {
		s := unionScene(rng)
		got := CoverageUnion(s, r)
		mean, w, n := edgeError(got, sampledNonzero(s, r, 64))
		if w > 40 {
			t.Errorf("scene %d: max error %.1f/255", i, w)
		}
		sum += mean * float64(n)
		total += n
		worst = max(worst, w)
	}
	if mean := sum / float64(total); mean > 3 {
		t.Errorf("mean error %.2f/255", mean)
	}
	t.Logf("%d edge pixels, mean %.2f/255, max %.1f/255", total, sum/float64(total), worst)
}

func TestExactNonzeroYSlab(t *testing.T) {
	const tol = 1e-9
	rectPts := func(x0, y0, x1, y1 float64) []Pt {
		return []Pt{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	}

	// 1. Overlapping same-wound rectangles count the union once, not twice.
	overlap := &Shape{}
	overlap.add(rectPts(0.25, 0.25, 2.5, 1.75)...)
	overlap.add(rectPts(0.75, 0.25, 2.5, 1.75)...)
	cov := exactNonzeroYSlab(overlap, image.Rect(0, 0, 3, 2))
	wantOverlap := [2][3]float64{
		{0.75 * 0.75, 0.75, 0.5 * 0.75},
		{0.75 * 0.75, 0.75, 0.5 * 0.75},
	}
	for y := range 2 {
		for x := range 3 {
			if got, want := cov(x, y), wantOverlap[y][x]*255; math.Abs(got-want) > tol {
				t.Fatalf("overlap (%d,%d): got %.12f, want %.12f", x, y, got, want)
			}
		}
	}

	// 2. Oppositely wound inner rectangle carves an exact hole.
	hole := &Shape{}
	hole.add(rectPts(0, 0, 3, 3)...)
	hole.add([]Pt{{0.5, 0.5}, {0.5, 2.5}, {2.5, 2.5}, {2.5, 0.5}}...)
	cov = exactNonzeroYSlab(hole, image.Rect(0, 0, 3, 3))
	wantHole := [3][3]float64{
		{0.75, 0.5, 0.75},
		{0.5, 0, 0.5},
		{0.75, 0.5, 0.75},
	}
	for y := range 3 {
		for x := range 3 {
			if got, want := cov(x, y), wantHole[y][x]*255; math.Abs(got-want) > tol {
				t.Fatalf("hole (%d,%d): got %.12f, want %.12f", x, y, got, want)
			}
		}
	}

	// 3. Crossing diagonal edges inside pixel (0,0): a symmetric bowtie whose
	// top and bottom half-triangles each cover area 0.25 inside [0,1]×[0,1].
	bowtie := &Shape{}
	bowtie.add([]Pt{{0, 0}, {1, 0}, {0, 1}, {1, 1}}...)
	cov = exactNonzeroYSlab(bowtie, image.Rect(0, 0, 1, 1))
	if got, want := cov(0, 0), 0.5*255; math.Abs(got-want) > tol {
		t.Fatalf("crossing bowtie (0,0): got %.12f, want %.12f", got, want)
	}

	// 4. Non-zero region origin and polygon overhanging left and right bounds.
	r := image.Rect(3, 5, 8, 9)
	overhang := &Shape{}
	overhang.add(rectPts(-10, -2, 20, 15)...)
	overhang.add([]Pt{{4, 6}, {4, 8}, {6.5, 8}, {6.5, 6}}...)
	cov = exactNonzeroYSlab(overhang, r)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			want := 255.0
			if y >= 6 && y < 8 {
				switch x {
				case 4, 5:
					want = 0
				case 6:
					want = 0.5 * 255
				}
			}
			if got := cov(x, y); math.Abs(got-want) > tol {
				t.Fatalf("overhang (%d,%d): got %.12f, want %.12f", x, y, got, want)
			}
		}
	}

	// 5. Collinear overlapping edges produce exact coverage without NaN/Inf.
	collinear := &Shape{}
	collinear.add([]Pt{{0, 0}, {2, 0}, {1, 1}, {0, 1}}...)
	collinear.add([]Pt{{0, 0}, {2, 0}, {1, 1}, {0, 1}}...)
	cov = exactNonzeroYSlab(collinear, image.Rect(0, 0, 2, 1))
	if got, want := cov(0, 0), 255.0; math.Abs(got-want) > tol {
		t.Fatalf("collinear (0,0): got %.12f, want %.12f", got, want)
	}
	if got, want := cov(1, 0), 0.5*255; math.Abs(got-want) > tol {
		t.Fatalf("collinear (1,0): got %.12f, want %.12f", got, want)
	}

	// 6. Cross-check against 64×64 grid sampling on random union scenes.
	rng := rand.New(rand.NewPCG(93, 1))
	sceneRect := image.Rect(0, 0, 40, 40)
	worstDiff := 0.0
	for i := range 10 {
		s := unionScene(rng)
		exact := exactNonzeroYSlab(s, sceneRect)
		sampled := sampledNonzero(s, sceneRect, 64)
		for y := sceneRect.Min.Y; y < sceneRect.Max.Y; y++ {
			for x := sceneRect.Min.X; x < sceneRect.Max.X; x++ {
				diff := math.Abs(exact(x, y) - sampled(x, y))
				worstDiff = max(worstDiff, diff)
				if diff > 4.5 {
					t.Fatalf("scene %d (%d,%d): exact %.2f, sampled %.2f, diff %.2f", i, x, y, exact(x, y), sampled(x, y), diff)
				}
			}
		}
	}
	t.Logf("exact y-slab vs 64×64 sampled max diff: %.2f/255", worstDiff)
}

// TestFillUnionWindows checks that rasterizing a region in parts gives the
// same pixels as rasterizing it whole, so tiles and clipped icons agree.
func TestFillUnionWindows(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 2))
	full := image.Rect(-3, -5, 45, 41)
	for i := range 20 {
		s := unionScene(rng)
		for j := range s.Pts {
			s.Pts[j].X += rng.Float64() - 0.5
			s.Pts[j].Y += rng.Float64() - 0.5
		}
		whole := CoverageUnion(s, full)
		for range 8 {
			x0, y0 := full.Min.X+rng.IntN(full.Dx()), full.Min.Y+rng.IntN(full.Dy())
			win := image.Rect(x0, y0, x0+1+rng.IntN(20), y0+1+rng.IntN(20)).Intersect(full)
			part := CoverageUnion(s, win)
			for y := range win.Dy() {
				for x := range win.Dx() {
					if g, w := part.AlphaAt(x, y).A, whole.AlphaAt(x+win.Min.X-full.Min.X, y+win.Min.Y-full.Min.Y).A; g != w {
						t.Fatalf("scene %d window %v: pixel (%d,%d) %d, whole %d", i, win, x+win.Min.X, y+win.Min.Y, g, w)
					}
				}
			}
		}
	}
}

func TestFillUnionEdgeCases(t *testing.T) {
	sq := &Shape{FillRule: FillEvenOdd}
	sq.add([]Pt{{1, 1}, {5, 1}, {5, 5}, {1, 5}}...)
	sq.add([]Pt{{2, 2}, {4, 2}, {4, 4}, {2, 4}}...) // same winding: nonzero keeps it filled
	m := CoverageUnion(sq, image.Rect(0, 0, 6, 6))
	if a := m.AlphaAt(3, 3).A; a != 255 {
		t.Errorf("overlap alpha %d, want 255 whatever FillRule says", a)
	}
	if a := m.AlphaAt(0, 0).A; a != 0 {
		t.Errorf("outside alpha %d", a)
	}
	for _, r := range []image.Rectangle{{}, image.Rect(0, 0, MaxSize+1, 1), image.Rect(0, 0, 1, MaxSize+1)} {
		if CoverageUnion(sq, r) != nil {
			t.Errorf("region %v rasterized", r)
		}
	}
	if CoverageUnion(nil, image.Rect(0, 0, 1, 1)) != nil {
		t.Error("nil shape rasterized")
	}
	// Non-finite and degenerate edges are skipped; a shape far off the
	// region leaves it empty.
	bad := &Shape{}
	bad.add([]Pt{{math.NaN(), 1}, {3, math.Inf(1)}, {2, 2}}...)
	bad.add([]Pt{{-1e9, -1e9}, {1e9, -1e9}, {1e9, -1e9 + 1}}...)
	bad.add()
	bad.add(Pt{1, 1})
	for _, a := range CoverageUnion(bad, image.Rect(0, 0, 4, 4)).Pix {
		if a != 0 {
			t.Fatalf("degenerate shape drew %d", a)
		}
	}
	// Coverage reaches the region edges when the shape overhangs them.
	big := &Shape{}
	big.add([]Pt{{-10, -10}, {100, -10}, {100, 100}, {-10, 100}}...)
	for _, a := range CoverageUnion(big, image.Rect(3, 3, 9, 7)).Pix {
		if a != 255 {
			t.Fatalf("overhanging shape alpha %d", a)
		}
	}
	// Sub-scanlines with up to unionSortRun crossings are sorted by
	// insertion, longer ones by slices.Sort; crossings come in pairs, so
	// unionSortRun and unionSortRun+2 are the boundary cases.
	for _, teeth := range []int{unionSortRun / 2, unionSortRun/2 + 1, unionSortRun} {
		comb := &Shape{}
		for i := teeth - 1; i >= 0; i-- { // added right to left so the crossings arrive unsorted
			x := float64(i) * 2
			comb.add([]Pt{{x + 0.25, 0}, {x + 1.5, 0}, {x + 1.5, 4}, {x + 0.25, 4}}...)
		}
		m = CoverageUnion(comb, image.Rect(0, 0, 2*teeth, 4))
		for i := range teeth {
			if a, b := m.AlphaAt(2*i, 1).A, m.AlphaAt(2*i+1, 1).A; a != 191 || b != 128 {
				t.Fatalf("%d teeth: tooth %d alpha %d %d, want 191 128", teeth, i, a, b)
			}
		}
	}
	// The sampled reference agrees with exactCoverage.
	s := unionScene(rand.New(rand.NewPCG(93, 1)))
	r := image.Rect(10, 10, 22, 22)
	ref := sampledNonzero(s, r, 64)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if a, b := ref(x, y), exactCoverage(s, x, y); math.Abs(a-b) > 0.5 {
				t.Fatalf("reference (%d,%d) %.2f, exactCoverage %.2f", x, y, a, b)
			}
		}
	}
}

func BenchmarkCoverageUnion(b *testing.B) {
	rng := rand.New(rand.NewPCG(93, 3))
	s := unionScene(rng)
	r := image.Rect(0, 0, 40, 40)
	b.ReportAllocs()
	for b.Loop() {
		CoverageUnion(s, r)
	}
}

func TestFillNonZeroMatchesExact(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 1))
	r := image.Rect(0, 0, 40, 40)
	var sum, worst float64
	var total int
	for i := range 40 {
		s := unionScene(rng)
		got := Coverage(s, r)
		ref := exactNonzeroYSlab(s, r)
		want := func(x, y int) float64 { return ref(x+r.Min.X, y+r.Min.Y) }
		m, w, n := edgeError(got, want)
		if w > 40 {
			t.Errorf("scene %d worst %.2f/255, want <= 40", i, w)
		}
		sum += m * float64(n)
		total += n
		worst = max(worst, w)
	}
	mean := sum / float64(total)
	t.Logf("Coverage unionScene: %d edges, mean %.4f/255, max %.2f/255", total, mean, worst)
	if mean > 3 {
		t.Errorf("mean error %.4f/255, want <= 3", mean)
	}
}

func TestFillNonZeroConvexExactness(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 2))
	r := image.Rect(0, 0, 40, 40)
	var simpleShapes []*Shape
	for idx := range 200 {
		p := &Path{}
		cx, cy := 20.0, 20.0
		nPts := 3 + rng.IntN(6)
		angs := make([]float64, nPts)
		for k := range nPts {
			angs[k] = rng.Float64() * 2 * math.Pi
		}
		slices.Sort(angs)
		if idx%2 == 1 {
			slices.Reverse(angs)
		}
		rx := 4 + 13*rng.Float64()
		ry := 4 + 13*rng.Float64()
		rot := rng.Float64() * math.Pi
		cosR, sinR := math.Cos(rot), math.Sin(rot)
		for k, a := range angs {
			lx, ly := rx*math.Cos(a), ry*math.Sin(a)
			x, y := float32(cx+lx*cosR-ly*sinR), float32(cy+lx*sinR+ly*cosR)
			if k == 0 {
				p.MoveTo(x, y)
			} else {
				p.LineTo(x, y)
			}
		}
		p.Close()
		cs, _ := Flatten(p, Transform{Scale: 1}, 0.25)
		simpleShapes = append(simpleShapes, FillShape(cs))
	}
	// Include the 4 non-overlapping components from goldenSheet.
	tr := Transform{Scale: 2, DX: 0.5}
	dash := &Path{}
	dash.MoveTo(8, 112)
	dash.LineTo(232, 112)
	if cs, ok := Flatten(dash, tr, 0.25); ok {
		simpleShapes = append(simpleShapes, Stroke(cs, StrokeStyle{Width: 3, Dash: []float64{12, 6, 2, 6}, Cap: CapButt}, 0.25))
	}
	pie := &Path{}
	pie.MoveTo(190, 32)
	pie.Arc(190, 32, 14, 0, 2)
	pie.Close()
	if cs, ok := Flatten(pie, tr, 0.25); ok {
		simpleShapes = append(simpleShapes, FillShape(cs))
	}
	areaP := &Path{}
	areaP.MoveTo(130, 100)
	areaP.QuadTo(150, 60, 180, 85)
	areaP.CubicTo(200, 95, 210, 70, 232, 75)
	areaP.LineTo(232, 100)
	areaP.Close()
	if cs, ok := Flatten(areaP, tr, 0.25); ok {
		simpleShapes = append(simpleShapes, FillShape(cs))
	}
	hair := &Path{}
	hair.MoveTo(8, 124)
	hair.LineTo(232, 118)
	if cs, ok := Flatten(hair, tr, 0.25); ok {
		simpleShapes = append(simpleShapes, Stroke(cs, StrokeStyle{Width: 0.5}, 0.25))
	}

	var starShapes []*Shape
	for range 200 {
		p := &Path{}
		cx, cy := 20.0, 20.0
		nPts := 3 + rng.IntN(6)
		angs := make([]float64, nPts)
		for k := range nPts {
			angs[k] = rng.Float64() * 2 * math.Pi
		}
		slices.Sort(angs)
		for k, a := range angs {
			rad := 4 + 14*rng.Float64()
			if rng.IntN(3) == 0 && k < 2 {
				rad = 16
			}
			x, y := float32(cx+rad*math.Cos(a)), float32(cy+rad*math.Sin(a))
			if k == 0 {
				p.MoveTo(x, y)
			} else {
				p.LineTo(x, y)
			}
		}
		p.Close()
		cs, _ := Flatten(p, Transform{Scale: 1}, 0.25)
		starShapes = append(starShapes, FillShape(cs))
	}

	checkBatch := func(name string, list []*Shape, maxMean, maxWorst float64) {
		var sum, worst float64
		var total int
		for i, s := range list {
			rect := r
			if list[i] != nil && i >= 200 {
				rect = Region(s, scene.Rect{W: 480, H: 260})
			}
			got := Coverage(s, rect)
			ref := exactNonzeroYSlab(s, rect)
			want := func(x, y int) float64 { return ref(x+rect.Min.X, y+rect.Min.Y) }
			m, w, n := edgeError(got, want)
			sum += m * float64(n)
			total += n
			worst = max(worst, w)
		}
		mean := sum / float64(total)
		t.Logf("Coverage %s: %d edges, mean %.4f/255, max %.2f/255", name, total, mean, worst)
		if mean > maxMean || worst > maxWorst {
			t.Errorf("%s error mean=%.4f max=%.2f exceeds tolerance (%.4f, %.2f)", name, mean, worst, maxMean, maxWorst)
		}
	}
	checkBatch("non-overlapping convex+golden", simpleShapes, 0.5, 1.0)
	checkBatch("random polar star+selfx", starShapes, 0.5, 3.0)
}

func TestFillNonZeroWindows(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 12))
	full := image.Rect(-3, -5, 45, 41)
	maxDiff := 0
	for range 20 {
		s := unionScene(rng)
		whole := Coverage(s, full)
		for range 8 {
			x0, y0 := full.Min.X+rng.IntN(full.Dx()), full.Min.Y+rng.IntN(full.Dy())
			win := image.Rect(x0, y0, x0+1+rng.IntN(20), y0+1+rng.IntN(20)).Intersect(full)
			part := Coverage(s, win)
			for y := range win.Dy() {
				for x := range win.Dx() {
					g := int(part.AlphaAt(x, y).A)
					w := int(whole.AlphaAt(x+win.Min.X-full.Min.X, y+win.Min.Y-full.Min.Y).A)
					d := g - w
					if d < 0 {
						d = -d
					}
					if d > maxDiff {
						maxDiff = d
					}
					if d > 1 {
						t.Fatalf("win %v (%d,%d): part=%d whole=%d (diff %d > 1)", win, x+win.Min.X, y+win.Min.Y, g, w, d)
					}
				}
			}
		}
	}
	t.Logf("TestFillNonZeroWindows maxDiff=%d", maxDiff)

	// Compare grid path (> unionGridThreshold) against direct single-region path.
	cs, _ := Flatten(series(), Transform{Scale: 0.25}, 0.25)
	sBig := Stroke(cs, StrokeStyle{Width: 3, Join: JoinRound, Cap: CapRound}, 0.25)
	rBig := image.Rect(0, 0, 300, 140)
	gridMask := Coverage(sBig, rBig)
	singleMask := image.NewAlpha(rBig)
	sc := scratches.Get().(*scratch)
	sc.fillUnionSingle(sBig, nil, 0, 0, rBig.Dx(), rBig.Dy(), singleMask.Pix, singleMask.Stride)
	scratches.Put(sc)
	for y := range rBig.Dy() {
		for x := range rBig.Dx() {
			g, w := int(gridMask.Pix[y*gridMask.Stride+x]), int(singleMask.Pix[y*singleMask.Stride+x])
			if d := g - w; d > 1 || d < -1 {
				t.Fatalf("grid vs single (%d,%d): grid=%d single=%d", x, y, g, w)
			}
		}
	}
}

func TestFillUnionHybridBoundaries(t *testing.T) {
	// 1. Exact unionSortCutoff boundary (cap=24 vs cap+1=25 crossings inside a single sub-band
	// for sortUnionSlab) and sortFloat64s boundary (cap=16 vs cap+1=17 distinct Y
	// breakpoints for sortFloat64s in an isolated X-band).
	for _, nEdges := range []int{unionSortCutoff, unionSortCutoff + 1} {
		fan := &Shape{}
		for i := nEdges/2 - 1; i >= 0; i-- {
			dx := float64(i) * 0.2
			fan.add([]Pt{{4 + dx, 0}, {5 + dx, 0}, {21 - 6*dx, 4}, {20 - 6*dx, 4}}...)
		}
		if nEdges%2 == 1 {
			// Left side at x=-5 clips to leftWind, adding exactly 1 active edge inside [0, 24].
			fan.add([]Pt{{-5, 0}, {6.1, 0}, {6.2, 4}, {-5, 4}}...)
		}
		// Small interior triangle overlapping the same X-band forces row 0 through
		// rasterUnionBandSubSlabs so sub-slabs [0,0.25] & [0.5,1] hit sortUnionSlab with 24 vs 25 edges.
		fan.add([]Pt{{6.0, 0.25}, {6.2, 0.25}, {6.1, 0.5}}...)
		rFan := image.Rect(0, 0, 24, 4)
		m := Coverage(fan, rFan)
		ref := exactNonzeroYSlab(fan, rFan)
		for y := range 4 {
			for x := range 24 {
				d := math.Abs(float64(m.AlphaAt(x, y).A) - ref(x, y))
				if d > 1.5 {
					t.Fatalf("%d active edges fan (%d,%d) mismatch: got=%d exact=%.2f", nEdges, x, y, m.AlphaAt(x, y).A, ref(x, y))
				}
			}
		}
		if m.AlphaAt(6, 0).A < 200 || m.AlphaAt(23, 2).A != 0 {
			t.Fatalf("%d active edges fan bounds mismatch: in=%d out=%d", nEdges, m.AlphaAt(6, 0).A, m.AlphaAt(23, 2).A)
		}
	}
	for _, wantLen := range []int{16, 17} {
		// Separator bar at x=[1,2] occupies band 0 (includeLeft=true), isolating band 1 at x=[6.1,6.9]
		// where includeLeft=false: 2 crossed strips + 5 disjoint strips yield 14 + 2(fy,fy1) = 16
		// distinct Y entries in sortFloat64s(ys); the final half-crossing strip adds 1 entry => 17.
		zig := &Shape{}
		zig.add([]Pt{{1, -1}, {2, -1}, {2, 2}, {1, 2}}...)
		zig.add([]Pt{{-5, 0.10}, {6.9, 0.10}, {6.1, 0.20}, {-5, 0.20}}...)
		zig.add([]Pt{{-5, 0.12}, {6.1, 0.12}, {6.9, 0.22}, {-5, 0.22}}...)
		for k := range 5 {
			y0 := 0.26 + 0.10*float64(k)
			y1 := y0 + 0.05
			zig.add([]Pt{{-5, y0}, {6.5, y0}, {6.5, y1}, {-5, y1}}...)
		}
		if wantLen == 17 {
			zig.add([]Pt{{-5, 0.92}, {6.5, 0.92}, {6.5, 2.0}, {-5, 2.0}}...)
		}
		r := image.Rect(0, 0, 10, 2)
		got := Coverage(zig, r)
		ref := exactNonzeroYSlab(zig, r)
		for y := range 2 {
			for x := range 10 {
				d := math.Abs(float64(got.AlphaAt(x, y).A) - ref(x, y))
				if d > 1.5 {
					t.Fatalf("sortFloat64s(%d) mismatch at (%d,%d): got=%d exact=%.2f", wantLen, x, y, got.AlphaAt(x, y).A, ref(x, y))
				}
			}
		}
		if got.AlphaAt(1, 0).A != 255 || got.AlphaAt(9, 0).A != 0 {
			t.Fatalf("sortFloat64s(%d) check failed: in=%d out=%d", wantLen, got.AlphaAt(1, 0).A, got.AlphaAt(9, 0).A)
		}
	}

	// 2. Explicit single-scratch 64 vs 65 px boundary (TileSize vs TileSize+1) and
	// unionGridThreshold boundary (cap=128 vs cap+1=129) + full interior cell (200x200).
	sc := &scratch{}
	for _, dim := range []int{TileSize, TileSize + 1} {
		sq := &Shape{}
		sq.add([]Pt{{1.25, 1.25}, {float64(dim - 1), 1.25}, {float64(dim - 1), float64(dim - 1)}, {1.25, float64(dim - 1)}}...)
		r := image.Rect(0, 0, dim, dim)
		out := sc.coverageNonZero(sq, nil, 0, 0, dim, dim)
		want := Coverage(sq, r)
		if string(out.Pix) != string(want.Pix) || out.AlphaAt(dim/2, dim/2).A != 255 {
			t.Fatalf("dim=%d single-scratch mismatch or interior=%d", dim, out.AlphaAt(dim/2, dim/2).A)
		}
	}
	for _, dim := range []int{unionGridThreshold, unionGridThreshold + 1, 3*TileSize + 8} {
		sq := &Shape{}
		sq.add([]Pt{{10.25, 10.25}, {float64(dim - 10), 10.25}, {float64(dim - 10), float64(dim - 10)}, {10.25, float64(dim - 10)}}...)
		r := image.Rect(0, 0, dim, dim)
		cov := Coverage(sq, r)
		if cov.AlphaAt(dim/2, dim/2).A != 255 || cov.AlphaAt(2, 2).A != 0 {
			t.Fatalf("dim=%d Coverage interior/outside mismatch", dim)
		}
		rgba := Rasterize(sq, r, black)
		if rgba.RGBAAt(dim/2, dim/2).A != 255 || rgba.RGBAAt(2, 2).A != 0 {
			t.Fatalf("dim=%d Rasterize solid mismatch", dim)
		}
		rgbaEmpty := Rasterize(sq, r, Paint{})
		if rgbaEmpty.RGBAAt(dim/2, dim/2).A != 0 {
			t.Fatalf("dim=%d transparent Rasterize non-zero pixel", dim)
		}
		rgbaClipped := RasterizeClipped(sq, r, black, [][]Pt{{{0, 0}, {float64(dim), 0}, {float64(dim), float64(dim)}, {0, float64(dim)}}})
		if rgbaClipped.RGBAAt(dim/2, dim/2).A != 255 || rgbaClipped.RGBAAt(2, 2).A != 0 {
			t.Fatalf("dim=%d RasterizeClipped mismatch", dim)
		}
	}

	// 3. Exact unionTileGridMinPts (32 vs 33 vertices), unionMaxGridTiles (128x128=16384
	// vs 145x113=16385 tiles), maxPooledGridEdges / maxPooledGridLinks pool caps,
	// Tiles.Discard() on partially-drawn grids, and MaxSize/maxTileSpan boundaries.
	tinyPoly := &Shape{}
	tinyPoly.add([]Pt{{10, 10}, {50, 10}, {50, 50}, {10, 50}}...)
	makeCirclePts := func(n int, cx, cy, r float64) []Pt {
		pts := make([]Pt, n)
		for i := range n {
			ang := 2 * math.Pi * float64(i) / float64(n)
			pts[i] = Pt{cx + r*math.Cos(ang), cy + r*math.Sin(ang)}
		}
		return pts
	}
	for _, nPts := range []int{unionTileGridMinPts, unionTileGridMinPts + 1} {
		sh := &Shape{}
		sh.add(makeCirclePts(nPts, 64, 64, 30)...)
		r := image.Rect(0, 0, 128, 128)
		tl := NewTiles(sh, r)
		wantGrid := nPts > unionTileGridMinPts
		if (tl.grid != nil) != wantGrid {
			t.Fatalf("unionTileGridMinPts(%d): got grid=%v want %v", nPts, tl.grid != nil, wantGrid)
		}
		cov := Coverage(sh, r)
		tiled := image.NewAlpha(r)
		// Only draw the first tile first to exercise Discard() while t.todo > 0.
		tl.Draw(image.Rect(0, 0, TileSize, TileSize), func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		if wantGrid && tl.todo == 0 {
			t.Fatal("expected partial Draw to leave unseen tiles before Discard")
		}
		tl.Discard()
		if tl.grid != nil {
			t.Fatal("Discard left non-nil grid")
		}
		clear(tiled.Pix)
		tl2 := NewTiles(sh, r)
		tl2.Draw(r, func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		if string(tiled.Pix) != string(cov.Pix) {
			t.Fatalf("unionTileGridMinPts(%d) tile coverage mismatch", nPts)
		}
		tl2.Discard()
	}

	gridPoly := &Shape{}
	gridPoly.add(makeCirclePts(unionTileGridMinPts+2, 30, 30, 20)...)
	if singleTile := NewTiles(gridPoly, image.Rect(0, 0, TileSize, TileSize)); singleTile.grid != nil {
		t.Fatal("cols*rows == 1 should not allocate unionGrid")
	}
	for _, tc := range []struct {
		cols, rows int
		wantGrid   bool
	}{
		{128, 128, true},  // 16384 == unionMaxGridTiles
		{145, 113, false}, // 16385 == unionMaxGridTiles + 1
	} {
		r := image.Rect(0, 0, tc.cols*TileSize, tc.rows*TileSize)
		tl := NewTiles(gridPoly, r)
		if (tl.grid != nil) != tc.wantGrid {
			t.Fatalf("%dx%d=%d tiles: got grid=%v want %v", tc.cols, tc.rows, tc.cols*tc.rows, tl.grid != nil, tc.wantGrid)
		}
		got := image.NewAlpha(image.Rect(0, 0, TileSize, TileSize))
		tl.Draw(image.Rect(0, 0, TileSize, TileSize), func(_ int, _ image.Point, m *image.Alpha) {
			copy(got.Pix, m.Pix)
		})
		if got.AlphaAt(30, 30).A != 255 || got.AlphaAt(2, 2).A != 0 {
			t.Fatalf("%dx%d tile coverage mismatch: in=%d out=%d", tc.cols, tc.rows, got.AlphaAt(30, 30).A, got.AlphaAt(2, 2).A)
		}
		tl.Discard()
	}
	for _, g := range []*unionGrid{
		nil,
		{edges: make([]unionHybridEdge, 0, maxPooledGridEdges), gridEdge: make([]int32, 0, maxPooledGridLinks), colEvs: make([]unionLeftEvent, 0, maxPooledGridLinks)},
		{edges: make([]unionHybridEdge, 0, maxPooledGridEdges+1), gridEdge: make([]int32, 0, maxPooledGridLinks), colEvs: make([]unionLeftEvent, 0, maxPooledGridLinks)},
		{edges: make([]unionHybridEdge, 0, maxPooledGridEdges), gridEdge: make([]int32, 0, maxPooledGridLinks+1), colEvs: make([]unionLeftEvent, 0, maxPooledGridLinks)},
		{edges: make([]unionHybridEdge, 0, maxPooledGridEdges), gridEdge: make([]int32, 0, maxPooledGridLinks), colEvs: make([]unionLeftEvent, 0, maxPooledGridLinks+1)},
	} {
		releaseUnionGrid(g)
	}
	reuseGrid := &unionGrid{}
	reuseGrid.build(gridPoly, 0, 0, 1280, 1280)
	largeBytes := reuseGrid.bytes()
	reuseGrid.build(gridPoly, 0, 0, 128, 128)
	if len(reuseGrid.gridHeads) != 4 || len(reuseGrid.colHeads) != 4 || len(reuseGrid.tileBase) != 4 {
		t.Fatalf("grid reuse slice len mismatch: heads=%d colHeads=%d tileBase=%d want 4",
			len(reuseGrid.gridHeads), len(reuseGrid.colHeads), len(reuseGrid.tileBase))
	}
	// bytes() accounts by backing capacity so retained pooled buffers cannot hide memory from cache budgets.
	if reuseGrid.bytes() != largeBytes {
		t.Fatalf("grid reuse bytes should reflect retained capacity: got=%d want=%d", reuseGrid.bytes(), largeBytes)
	}
	freshSmallGrid := &unionGrid{}
	freshSmallGrid.build(gridPoly, 0, 0, 128, 128)
	if freshSmallGrid.bytes() >= largeBytes {
		t.Fatalf("fresh small grid bytes should be smaller than large grid: small=%d large=%d", freshSmallGrid.bytes(), largeBytes)
	}
	zeroLenGrid := &unionGrid{
		gridHeads: make([]int32, 0, 16),
		colHeads:  make([]int32, 0, 16),
		tileBase:  make([]int32, 0, 16),
	}
	zeroLenGrid.build(gridPoly, 0, 0, 128, 128)
	if len(zeroLenGrid.gridHeads) != 4 || len(zeroLenGrid.colHeads) != 4 || len(zeroLenGrid.tileBase) != 4 {
		t.Fatalf("zero-len pre-cap grid build mismatch: %d %d %d",
			len(zeroLenGrid.gridHeads), len(zeroLenGrid.colHeads), len(zeroLenGrid.tileBase))
	}
	// Large-to-small pooled cycle via NewTiles + Discard must shrink grid header slices to target cols*rows.
	largeTile := NewTiles(gridPoly, image.Rect(0, 0, 1280, 1280))
	largeTile.Discard()
	smallTile := NewTiles(gridPoly, image.Rect(0, 0, 128, 128))
	if smallTile.grid == nil || len(smallTile.grid.gridHeads) != 4 || len(smallTile.grid.colHeads) != 4 || len(smallTile.grid.tileBase) != 4 {
		t.Fatal("pooled large-to-small NewTiles/Discard failed to shrink header slices")
	}
	smallTile.Discard()
	// Subnormal/underflow (1e-200) directionSlow and segmentLength paths.
	u := 1e-200
	if gotL := segmentLength(Pt{0, 0}, Pt{u, u}); math.Abs(gotL-math.Hypot(u, u)) > 1e-215 {
		t.Fatalf("segmentLength underflow mismatch: got=%g want=%g", gotL, math.Hypot(u, u))
	}
	if gotL0 := segmentLength(Pt{1, 1}, Pt{1, 1}); gotL0 != 0 {
		t.Fatalf("segmentLength zero mismatch: got=%g", gotL0)
	}
	if gotDir := directionSlow(Pt{0, 0}, Pt{u, u}, u, u); math.Abs(gotDir.X-math.Sqrt(0.5)) > 1e-12 || math.Abs(gotDir.Y-math.Sqrt(0.5)) > 1e-12 {
		t.Fatalf("directionSlow underflow mismatch: got=%v", gotDir)
	}
	reuseShape := Stroke([]Contour{{Pts: makeCirclePts(unionTileGridMinPts+4, 30, 30, 20), Closed: true}}, StrokeStyle{Width: 4, Join: JoinRound}, 0.25)
	for range 4 {
		r := image.Rect(0, 0, 128, 128)
		tl := NewTiles(reuseShape, r)
		tl.Draw(r, func(int, image.Point, *image.Alpha) {})
		tl.Discard()
	}
	if maxCov := Coverage(tinyPoly, image.Rect(0, 0, MaxSize, 64)); maxCov == nil || maxCov.AlphaAt(30, 30).A != 255 {
		t.Fatal("exact MaxSize coverage failed")
	}
	if Coverage(tinyPoly, image.Rect(0, 0, MaxSize+1, 4)) != nil {
		t.Fatal("MaxSize+1 should return nil")
	}
	if rOK, ok := TileRegion(Pt{0, 0}, Pt{maxTileSpan * TileSize, 1}); !ok || rOK.Dx() != maxTileSpan*TileSize {
		t.Fatalf("exact maxTileSpan TileRegion failed: ok=%v r=%v", ok, rOK)
	}
	if _, ok := TileRegion(Pt{0, 0}, Pt{maxTileSpan*TileSize + 1, 1}); ok {
		t.Fatal("maxTileSpan*TileSize+1 should be rejected")
	}

	// 4. Subnormal dy / slope=Inf and 0*Inf=NaN guards in both CoverageUnion (D3462)
	// and Coverage (union_hybrid), including row-boundary crossing (-1e-310..+1e-310),
	// nil/empty shapes, and cross-frame scratch reuse.
	subEdge := &Shape{}
	dyTiny := 2.220446049250313e-16
	subEdge.add([]Pt{{1.0, 1.125}, {1e295, 1.125 + dyTiny}, {1e295, 3.0}, {1.0, 3.0}}...)
	subEdge.add([]Pt{{1.5, -1e-310}, {3.5, 1e-310}, {3.5, 2.5}, {1.5, 2.5}}...)
	subRect := image.Rect(0, -1, 5, 4)
	for _, fn := range []func(*Shape, image.Rectangle) *image.Alpha{CoverageUnion, Coverage} {
		out := fn(subEdge, subRect)
		if out.AlphaAt(2, 1).A != 255 || out.AlphaAt(0, -1).A != 0 || out.AlphaAt(2, -1).A != 0 {
			t.Fatalf("subnormal dy fill corruption: in=%d out0=%d outTop=%d", out.AlphaAt(2, 1).A, out.AlphaAt(0, -1).A, out.AlphaAt(2, -1).A)
		}
	}
	if Rasterize(nil, image.Rect(0, 0, 4, 4), black) == nil {
		t.Error("Rasterize(nil) returned nil")
	}

	// Cross-frame scratch reuse check after large grid and subnormal edge fill.
	small := &Shape{}
	small.add([]Pt{{0.5, 0.5}, {3.5, 0.5}, {3.5, 3.5}, {0.5, 3.5}}...)
	want := Coverage(small, image.Rect(0, 0, 4, 4))
	Coverage(tinyPoly, image.Rect(0, 0, 300, 300))
	Coverage(subEdge, subRect)
	got := Coverage(small, image.Rect(0, 0, 4, 4))
	if string(got.Pix) != string(want.Pix) {
		t.Fatal("scratch reuse leaked state across calls")
	}
}

func TestFillUnionSeamExtremeAndNaNGuards(t *testing.T) {
	// 1. Vertical edges directly on x=0 / x=64 / x=128 tile seams (left-abutting
	// and right-abutting, both CW and CCW) must match full Coverage, Tiles, and crops.
	seamShape := &Shape{}
	seamShape.add([]Pt{{0, 10}, {32, 10}, {32, 50}, {0, 50}}...)         // left vertical edge on x=0
	seamShape.add([]Pt{{64, 10}, {100, 10}, {100, 50}, {64, 50}}...)     // left vertical edge on x=64
	seamShape.add([]Pt{{32, 70}, {64, 70}, {64, 110}, {32, 110}}...)     // right vertical edge on x=64
	seamShape.add([]Pt{{128, 70}, {128, 110}, {160, 110}, {160, 70}}...) // CCW left vertical edge on x=128
	fullRect := image.Rect(0, 0, 192, 192)
	fullCov := Coverage(seamShape, fullRect)
	singleCov := image.NewAlpha(fullRect)
	sc := &scratch{}
	sc.fillUnionSingle(seamShape, nil, 0, 0, fullRect.Dx(), fullRect.Dy(), singleCov.Pix, singleCov.Stride)
	if string(fullCov.Pix) != string(singleCov.Pix) {
		t.Fatal("tile seam grid fill differs from fillUnionSingle")
	}
	tiledCov := image.NewAlpha(fullRect)
	tl := NewTiles(seamShape, fullRect)
	tl.Draw(fullRect, func(_ int, at image.Point, m *image.Alpha) {
		for y := range m.Rect.Dy() {
			dstOff := (at.Y+y)*tiledCov.Stride + at.X
			srcOff := y * m.Stride
			copy(tiledCov.Pix[dstOff:dstOff+m.Rect.Dx()], m.Pix[srcOff:srcOff+m.Rect.Dx()])
		}
	})
	if string(fullCov.Pix) != string(tiledCov.Pix) {
		t.Fatal("tile seam NewTiles output differs from full Coverage")
	}
	for _, crop := range []image.Rectangle{
		image.Rect(0, 0, 64, 128),
		image.Rect(64, 0, 128, 128),
		image.Rect(128, 0, 192, 128),
		image.Rect(32, 0, 96, 128),
	} {
		sub := Coverage(seamShape, crop)
		for y := crop.Min.Y; y < crop.Max.Y; y++ {
			for x := crop.Min.X; x < crop.Max.X; x++ {
				if g, w := sub.AlphaAt(x-crop.Min.X, y-crop.Min.Y).A, fullCov.AlphaAt(x, y).A; g != w {
					t.Fatalf("crop %v (%d,%d): got=%d want=%d", crop, x, y, g, w)
				}
			}
		}
	}
	if fullCov.AlphaAt(63, 30).A != 0 || fullCov.AlphaAt(64, 30).A != 255 || fullCov.AlphaAt(110, 30).A != 0 ||
		fullCov.AlphaAt(63, 90).A != 255 || fullCov.AlphaAt(64, 90).A != 0 || fullCov.AlphaAt(128, 90).A != 255 {
		t.Fatalf("seam boundary sample wrong: (63,30)=%d (64,30)=%d (110,30)=%d (63,90)=%d (64,90)=%d (128,90)=%d",
			fullCov.AlphaAt(63, 30).A, fullCov.AlphaAt(64, 30).A, fullCov.AlphaAt(110, 30).A,
			fullCov.AlphaAt(63, 90).A, fullCov.AlphaAt(64, 90).A, fullCov.AlphaAt(128, 90).A)
	}

	// 2. Wind-in row spanning right past >= w where closing edge does not mark
	// columns < w dirty must still flush rowDiff[0] to 255 and zero rowDiff[0]
	// before subsequent reuse on the same explicit scratch.
	for _, tc := range []struct {
		pts  []Pt
		rect image.Rectangle
	}{
		{[]Pt{{-10, -2}, {8, -2}, {12, 1.5}, {8, 4}, {-10, 4}}, image.Rect(0, 0, 8, 4)},
		{[]Pt{{-5, 0}, {9.5, 0}, {10.5, 1.5}, {9.5, 3}, {-5, 3}}, image.Rect(0, 0, 9, 3)},
		{[]Pt{{-5, 0.25}, {9.5, 0.25}, {10.5, 1.5}, {9.5, 2.75}, {-5, 2.75}}, image.Rect(0, 0, 9, 3)},
	} {
		sh := &Shape{}
		sh.add(tc.pts...)
		out := sc.coverageNonZero(sh, nil, tc.rect.Min.X, tc.rect.Min.Y, tc.rect.Dx(), tc.rect.Dy())
		for x := range tc.rect.Dx() {
			if out.AlphaAt(x, 1).A != 255 {
				t.Fatalf("rect=%v pixel (%d,1)=%d, want 255", tc.rect, x, out.AlphaAt(x, 1).A)
			}
		}
		// Immediately reuse exact same scratch on an empty shape to prove rowDiff[0] was cleared.
		emptyOut := sc.coverageNonZero(&Shape{}, nil, 0, 0, tc.rect.Dx(), tc.rect.Dy())
		for i, a := range emptyOut.Pix {
			if a != 0 {
				t.Fatalf("scratch reuse leaked rowDiff[0] after %v: byte %d = %d", tc.rect, i, a)
			}
		}
	}

	// 3. Extreme finite coordinates (+/-1e30, +/-3e38, +/-1e308, vertical +/-1e20 across ioy > 0)
	// must clamp cleanly across architectures without integer conversion overflow or dropped rows.
	hugeRect := image.Rect(10, 100, 150, 240) // > unionGridThreshold, ioy > 0
	for _, pts := range [][]Pt{
		{{-1e30, -1e20}, {1e30, -1e20}, {1e30, 1e20}, {-1e30, 1e20}},
		{{-3e38, 120}, {3e38, 120}, {3e38, 220}, {-3e38, 220}},
		{{-1e308, 120}, {1e308, 120}, {1e308, 220}, {-1e308, 220}},
		{{-1e12, -1e12}, {1e12, -1e12}, {1e12, 1e12}},
		{{-1e308, -1e308}, {1e308, -1e308}, {1e308, 1e308}},
		{{-1e308, -1e308}, {1.5e308, -1e308}, {1.5e308, 1.5e308}},
	} {
		sh := &Shape{}
		sh.add(pts...)
		gridOut := Coverage(sh, hugeRect)
		singleOut := image.NewAlpha(image.Rect(0, 0, hugeRect.Dx(), hugeRect.Dy()))
		sc.fillUnionSingle(sh, nil, hugeRect.Min.X, hugeRect.Min.Y, hugeRect.Dx(), hugeRect.Dy(), singleOut.Pix, singleOut.Stride)
		maxD, bx, by, bg, bs := 0, 0, 0, uint8(0), uint8(0)
		for y := range hugeRect.Dy() {
			for x := range hugeRect.Dx() {
				g, sVal := gridOut.AlphaAt(x, y).A, singleOut.AlphaAt(x, y).A
				d := int(g) - int(sVal)
				if d < 0 {
					d = -d
				}
				if d > maxD {
					maxD, bx, by, bg, bs = d, x, y, g, sVal
				}
			}
		}
		allowed := 0
		if len(pts) == 3 {
			allowed = 1
		}
		if maxD > allowed {
			t.Fatalf("extreme shape %v grid differs from single-region: maxDiff=%d > %d at (%d,%d) grid=%d single=%d", pts[0], maxD, allowed, bx, by, bg, bs)
		}
		if len(pts) == 4 && gridOut.AlphaAt(70, 70).A != 255 {
			t.Fatalf("extreme fill dropped row at (80,170): got=%d", gridOut.AlphaAt(70, 70).A)
		}
		if len(pts) == 3 && (gridOut.AlphaAt(10, 10).A != 0 || gridOut.AlphaAt(102, 10).A != 255 || gridOut.AlphaAt(130, 10).A != 255 || gridOut.AlphaAt(10, 120).A != 0) {
			t.Fatalf("%v diagonal triangle corrupted: (20,110)=%d (112,110)=%d (140,110)=%d (20,220)=%d",
				pts[0], gridOut.AlphaAt(10, 10).A, gridOut.AlphaAt(102, 10).A, gridOut.AlphaAt(130, 10).A, gridOut.AlphaAt(10, 120).A)
		}
	}

	// 3a. Intra-frame rowDiff[0] zero-leak check across both maxDirty==-1 branches
	// (union_hybrid.go:834 wind-in fast row and :1270 sub-slab crossed >= rMaxX branch where
	// no edge inside slab marks dirty columns) verified against independent exactNonzeroYSlab.
	// Row 3 starts at x=0.25 so flushUnionRow reads rowDiff[0] (loX=0) inside the same call.
	scLeak := &scratch{}
	for ti, tc := range []struct {
		name string
		make func() *Shape
		rect image.Rectangle
	}{
		{
			name: "clean-wind-in-and-row3-x0",
			rect: image.Rect(0, 0, 9, 4),
			make: func() *Shape {
				sh := &Shape{}
				sh.add([]Pt{{-5, 0}, {9.5, 0}, {9.5, 2}, {-5, 2}}...)
				sh.add([]Pt{{-5, 0}, {10.5, 0}, {10.5, 2}, {-5, 2}}...)
				sh.add([]Pt{{0.25, 3}, {2, 3}, {2, 4}, {0.25, 4}}...)
				return sh
			},
		},
		{
			name: "subslab-crossed-maxdirty-at-x0",
			rect: image.Rect(0, 0, 9, 4),
			make: func() *Shape {
				sh := &Shape{}
				sh.add([]Pt{{-5, 0.25}, {8.997, 0.25}, {9.6, 1.0}, {9.6, 2.5}, {-5, 2.5}}...)
				sh.add([]Pt{{8.998, 0.25}, {8.999, 0.25}, {9.2, 1.0}, {9.4, 1.0}}...)
				sh.add([]Pt{{0.25, 3}, {2, 3}, {2, 4}, {0.25, 4}}...)
				return sh
			},
		},
	} {
		sh := tc.make()
		ref := exactNonzeroYSlab(sh, tc.rect)
		got := scLeak.coverageNonZero(sh, nil, tc.rect.Min.X, tc.rect.Min.Y, tc.rect.Dx(), tc.rect.Dy())
		for y := range tc.rect.Dy() {
			for x := range tc.rect.Dx() {
				d := math.Abs(float64(got.AlphaAt(x, y).A) - ref(tc.rect.Min.X+x, tc.rect.Min.Y+y))
				if d > 1.5 {
					t.Fatalf("%s (%d,%d) mismatch: got=%d exact=%.2f", tc.name, x, y, got.AlphaAt(x, y).A, ref(tc.rect.Min.X+x, tc.rect.Min.Y+y))
				}
			}
		}
		wantRow0, wantRow2 := uint8(255), uint8(0)
		if ti == 1 {
			wantRow0, wantRow2 = 191, 128
		}
		if got.AlphaAt(0, 0).A != wantRow0 || got.AlphaAt(0, 2).A != wantRow2 || got.AlphaAt(0, 3).A != 191 || got.AlphaAt(3, 3).A != 0 {
			t.Fatalf("%s (%d) leak check failed: row0=%d(want %d) row2=%d(want %d) row3_0=%d row3_3=%d",
				tc.name, ti, got.AlphaAt(0, 0).A, wantRow0, got.AlphaAt(0, 2).A, wantRow2, got.AlphaAt(0, 3).A, got.AlphaAt(3, 3).A)
		}
		emptyOut := scLeak.coverageNonZero(&Shape{}, nil, 0, 0, tc.rect.Dx(), tc.rect.Dy())
		for i, a := range emptyOut.Pix {
			if a != 0 {
				t.Fatalf("%s reuse leaked: byte %d = %d", tc.name, i, a)
			}
		}
	}

	// 3b. Large grid > maxTileGrid (145x113 > 16384) forces NewTilesClipped box fallback with
	// +/-1e308 coordinates and filters a non-finite contour cleanly without NaN-dropped rows.
	largeRect := image.Rect(0, 0, 145*TileSize, 113*TileSize)
	triTile := &Shape{}
	triTile.add([]Pt{{8960, -1e308}, {9280, -1e308}, {9280, 1e308}}...)
	triTile.add([]Pt{{0, math.NaN()}, {10, math.Inf(1)}, {10, 20}}...)
	tl = NewTiles(triTile, largeRect)
	if tl.grid != nil {
		t.Fatalf("expected nil grid fallback for %dx%d rect", 145, 113)
	}
	if tl.Touched() == 0 {
		t.Fatal("expected touched tiles in box fallback")
	}
	var seenFirstRow, seenMidRow, seenLastRow, badLeft bool
	drawn := tl.Draw(largeRect, func(_ int, p image.Point, m *image.Alpha) {
		if p.X == 9216 && p.Y == 0 {
			seenFirstRow = m.AlphaAt(0, 0).A == 255
		}
		if p.X == 9216 && p.Y == 3008 {
			seenMidRow = m.AlphaAt(0, 0).A == 255
		}
		if p.X == 9216 && p.Y == 112*TileSize {
			seenLastRow = m.AlphaAt(0, 0).A == 255
		}
		if p.X < 9088 {
			badLeft = true
		}
	})
	if drawn != tl.Touched() || !seenFirstRow || !seenMidRow || !seenLastRow || badLeft {
		t.Fatalf("box fallback 1e308 tile draw failed: drawn=%d/%d rows=(%v,%v,%v) badLeft=%v", drawn, tl.Touched(), seenFirstRow, seenMidRow, seenLastRow, badLeft)
	}

	// 4. Whole-polygon rejection when any vertex is NaN or Inf (with valid sibling contour).
	validOnly := &Shape{}
	validOnly.add([]Pt{{1, 1}, {4, 1}, {4, 4}, {1, 4}}...)
	withBad := &Shape{}
	withBad.add([]Pt{{-10, 0}, {5, 0}, {math.NaN(), 2}, {-10, 2}}...)
	withBad.add([]Pt{{-10, 0}, {math.Inf(1), 0}, {5, 3}, {-10, 3}}...)
	withBad.add([]Pt{{1, 1}, {4, 1}, {4, 4}, {1, 4}}...)
	for _, r := range []image.Rectangle{image.Rect(0, 0, 6, 6), image.Rect(0, 0, 140, 140)} {
		gotBad := Coverage(withBad, r)
		wantGood := Coverage(validOnly, r)
		if string(gotBad.Pix) != string(wantGood.Pix) {
			t.Fatalf("non-finite vertex contour corrupted sibling polygon in %v", r)
		}
	}

	// 5. Extreme 1e155 segment normalization in Stroke must not overflow Hypot to +Inf/NaN.
	longStroke := Stroke([]Contour{{Pts: []Pt{{0, 0}, {1e155, 1e155}}}}, StrokeStyle{Width: 4, Cap: CapButt, Join: JoinMiter}, 0.25)
	for i, p := range longStroke.Pts {
		if !finite(p.X) || !finite(p.Y) {
			t.Fatalf("1e155 stroke point %d not finite: %v", i, p)
		}
	}
	longCov := Coverage(longStroke, image.Rect(0, 0, 8, 8))
	if longCov.AlphaAt(4, 4).A != 255 || longCov.AlphaAt(0, 7).A != 0 {
		t.Fatalf("1e155 stroke coverage wrong: diag=%d far=%d", longCov.AlphaAt(4, 4).A, longCov.AlphaAt(0, 7).A)
	}
}

func TestCoverageExtremeIntegerOrigin(t *testing.T) {
	// Enclosing shape spans beyond math.MaxInt in float64 so every region near
	// math.MaxInt-7 (2^63-8 on 64-bit, where float64(r.Min.X) rounds up to 2^63)
	// must render solidly without int(ox) UB or js/wasm float-to-int trap.
	enclosing := &Shape{}
	enclosing.add([]Pt{{-1e20, -1e20}, {1e20, -1e20}, {1e20, 1e20}, {-1e20, 1e20}}...)
	col := scene.Color{R: 1, G: 0, B: 0, A: 1}
	for _, r := range []image.Rectangle{
		image.Rect(math.MaxInt-7, 0, math.MaxInt-3, 4),
		image.Rect(0, math.MaxInt-7, 4, math.MaxInt-3),
		image.Rect(math.MaxInt-135, math.MaxInt-135, math.MaxInt-3, math.MaxInt-3), // > unionGridThreshold
	} {
		cov := Coverage(enclosing, r)
		if cov == nil || cov.AlphaAt(0, 0).A != 255 || cov.AlphaAt(r.Dx()-1, r.Dy()-1).A != 255 {
			t.Fatalf("Coverage(%v) failed at huge int origin: got=%v", r, cov)
		}
		dst := image.NewAlpha(image.Rect(0, 0, r.Dx(), r.Dy()))
		BlendCoverage(dst, enclosing, r, 1)
		if dst.AlphaAt(0, 0).A != 255 {
			t.Fatalf("BlendCoverage(%v) failed: got=%d", r, dst.AlphaAt(0, 0).A)
		}
		rgba := Rasterize(enclosing, r, Paint{Color: col})
		if rgba == nil || rgba.RGBAAt(0, 0).R != 255 || rgba.RGBAAt(0, 0).A != 255 {
			t.Fatalf("Rasterize(%v) failed: rgba=%v", r, rgba)
		}
	}
	eo := &Shape{FillRule: FillEvenOdd}
	eo.add(enclosing.Polygon(0)...)
	eoCov := Coverage(eo, image.Rect(math.MaxInt-7, math.MaxInt-7, math.MaxInt-3, math.MaxInt-3))
	if eoCov == nil || eoCov.AlphaAt(0, 0).A != 255 {
		t.Fatalf("EvenOdd huge int origin failed: %v", eoCov)
	}
}

func TestInterpClampedPrecisionAndAsymmetricExtreme(t *testing.T) {
	u := math.SmallestNonzeroFloat64
	if got := interpClamped(0, 0, 3*u, 3, 2*u); got != 2.0 {
		t.Fatalf("subnormal 3*u interpolation = %v, want 2.0", got)
	}
	if got := interpClamped(0, 0, 5*u, 5, 2*u); got != 2.0 {
		t.Fatalf("subnormal 5*u interpolation = %v, want 2.0", got)
	}
	if got := interpClamped(0, 0, 3, 3*u, 2); got != 2*u {
		t.Fatalf("subnormal q=3*u interpolation = %v, want %v", got, 2*u)
	}
	if got := interpClamped(1000.125, 10.25, 1001.125, 14.25, 1000.375); got != 11.25 {
		t.Fatalf("normal shifted segment = %v, want 11.25", got)
	}
	// Asymmetric extreme diagonals straddling viewport p=110.25 must not swallow p.
	if got := interpClamped(-1e308, -1e308, 1.5e308, 1.5e308, 110.25); got != 110.25 {
		t.Fatalf("asymmetric (-1e308, 1.5e308) diagonal = %v, want 110.25", got)
	}
	if got := interpClamped(-1.5e308, -1.5e308, 1e308, 1e308, 110.25); got != 110.25 {
		t.Fatalf("asymmetric (-1.5e308, 1e308) diagonal = %v, want 110.25", got)
	}
	if got := interpClamped(-1e308, 10, 1.5e308, 20, 110); got != 14.0 {
		t.Fatalf("asymmetric p=1e308 q=[10,20] = %v, want 14.0", got)
	}
	if got := interpClamped(-1e20, -1e20, 1.5e20, 1.5e20, 110.25); got != 110.25 {
		t.Fatalf("asymmetric (-1e20, 1.5e20) diagonal = %v, want 110.25", got)
	}
	if got := interpClamped(0, -1e308, 10, 1e308, 9.5); math.Abs(got-0.9e308) > 1e294 {
		t.Fatalf("overflow q-only near top (9.5) = %v, want ~0.9e308", got)
	}
	if got := interpClamped(0, -1e308, 10, 1e308, 0.5); math.Abs(got-(-0.9e308)) > 1e294 {
		t.Fatalf("overflow q-only near bottom (0.5) = %v, want ~-0.9e308", got)
	}
	if got := interpClamped(-100, -100, 1.5e308, 1.5e308, 110); got != 110.0 {
		t.Fatalf("one-sided extreme (-100, 1.5e308) = %v, want 110.0", got)
	}
}

// Each strip covers 1/64 of pixel (62, 0), but all 16 sample centers
// land inside the strips. Only the right half contains a bow tie.
func parallelStrips(rule FillRule) *Shape {
	s := &Shape{FillRule: rule}
	for i := range 16 {
		x := float64(4 * i)
		s.add(Pt{x, 0}, Pt{x + 1, 0}, Pt{x + 65, 1}, Pt{x + 64, 1})
	}
	s.add(Pt{96, 0}, Pt{102, 1}, Pt{96, 1}, Pt{102, 0})
	return s
}

func TestParallelStripsWindows(t *testing.T) {
	for _, rule := range []FillRule{FillNonZero, FillEvenOdd} {
		s := parallelStrips(rule)
		// The left crop excludes the bow tie. Other crops cut through
		// the strips, the crossing itself, and the grid boundary.
		left := Coverage(s, image.Rect(0, 0, 64, 1)).AlphaAt(62, 0).A
		for _, width := range []int{127, 128, 129} {
			full := image.Rect(0, 0, width, 2)
			whole := Coverage(s, full)
			got := whole.AlphaAt(62, 0).A
			if got != 64 || left != 64 {
				t.Errorf("rule=%v width=%d (62,0) whole=%d left=%d, want 64", rule, width, got, left)
			}
			for _, r := range []image.Rectangle{
				image.Rect(62, 0, 63, 1), image.Rect(17, 0, 80, 2),
				image.Rect(51, 0, 99, 1), image.Rect(98, 0, 117, 1),
				image.Rect(3, 0, width, 1),
			} {
				part := Coverage(s, r)
				for x := r.Min.X; x < r.Max.X; x++ {
					a, b := part.AlphaAt(x-r.Min.X, 0).A, whole.AlphaAt(x, 0).A
					if d := int(a) - int(b); d < -1 || d > 1 {
						t.Errorf("rule=%v width=%d window=%v x=%d part=%d whole=%d", rule, width, r, x, a, b)
						break
					}
				}
			}
		}
	}
}

// A single diagonal crosses n vertical edges in reverse order. Each
// crossing changes parity, so the diagonal emits n+1 equal segments.
func TestSlabCrossingSortBoundary(t *testing.T) {
	var sc scratch
	for _, n := range []int{unionSortCutoff, unionSortCutoff + 1, unionSortCutoff} {
		slab := make([]unionSlabEdge, n+1)
		for i := range n {
			x := float64(i + 1)
			slab[i] = unionSlabEdge{x, x, 1}
		}
		slab[n] = unionSlabEdge{float64(n + 1), 0, 1}
		count := 0
		sc.integrateSlab(slab, 0, FillEvenOdd, func(x0, x1, weight float64) {
			if x0 == x1 {
				return
			}
			want := float64(1-2*((n-count)&1)) / float64(n+1)
			if math.Abs(x0-x1-1) > 1e-12 || math.Abs(weight-want) > 1e-12 {
				t.Fatalf("n=%d segment=%d: %g -> %g, weight=%g want=%g", n, count, x0, x1, weight, want)
			}
			count++
		})
		if count != n+1 {
			t.Fatalf("n=%d segments=%d want=%d", n, count, n+1)
		}
	}
}

func TestUnionGridPreallocAndReuseBoundaries(t *testing.T) {
	// 1. reserveGridSlice boundary matrix: cold exact, warm reuse, doubled within poolCap,
	// clamped to poolCap, and over-poolCap exact allocation.
	var buf []int32
	reserveGridSlice(&buf, 0, 16)
	if cap(buf) != 0 || len(buf) != 0 {
		t.Fatalf("zero need allocated cap=%d len=%d", cap(buf), len(buf))
	}
	reserveGridSlice(&buf, 5, 16)
	if cap(buf) != 5 || len(buf) != 0 {
		t.Fatalf("cold exact cap=%d, want 5", cap(buf))
	}
	buf = append(buf, 1, 2, 3)
	reserveGridSlice(&buf, 4, 16)
	if cap(buf) != 5 || len(buf) != 0 {
		t.Fatalf("warm reuse mutated cap=%d len=%d, want (5, 0)", cap(buf), len(buf))
	}
	reserveGridSlice(&buf, 6, 16)
	if cap(buf) != 10 {
		t.Fatalf("pooled doubling cap=%d, want 10", cap(buf))
	}
	reserveGridSlice(&buf, 12, 16)
	if cap(buf) != 16 {
		t.Fatalf("pooled doubling should clamp at poolCap=16, got %d", cap(buf))
	}
	reserveGridSlice(&buf, 17, 16)
	if cap(buf) != 17 {
		t.Fatalf("over-poolCap should allocate exact 17, got %d", cap(buf))
	}

	// 2. estimateGridCounts guards: nil, zero-dim, non-finite, horizontal seam edge.
	if e, l, c := estimateGridCounts(nil, 0, 0, 128, 128, 2, 2); e != 0 || l != 0 || c != 0 {
		t.Fatalf("nil shape estimate = (%d,%d,%d), want (0,0,0)", e, l, c)
	}
	bad := &Shape{}
	bad.add(Pt{0, 0}, Pt{math.NaN(), 10}, Pt{100, 10})
	bad.add(Pt{0, 10}, Pt{200, 10}, Pt{200, 10}) // horizontal crossing seam at x=64,128
	if e, l, c := estimateGridCounts(bad, 0, 0, 256, 128, 0, 2); e != 0 || l != 0 || c != 0 {
		t.Fatalf("zero cols estimate = (%d,%d,%d), want (0,0,0)", e, l, c)
	}
	if e, l, c := estimateGridCounts(bad, 0, 0, 256, 128, 4, 2); e != 0 || l != 0 || c == 0 {
		t.Fatalf("horizontal seam estimate = (%d,%d,%d), want edges=0 links=0 colEvs>0", e, l, c)
	}

	// 3. Dense stroked wave cold build must pre-size edges/links/colEvs without growth churn
	// and reuse all buffers with 0 allocations on subsequent identical builds.
	p := new(Path)
	for i := range 2000 {
		x := float32(8 + float64(i)*0.36)
		y := float32(128 + 110*math.Sin(float64(i)*0.85))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Stroke:    &StrokeStyle{Width: 3, Cap: CapRound, Join: JoinRound},
		Tolerance: 0.25,
	}
	dense, ok := op.Shape()
	if !ok {
		t.Fatal("failed to build dense stroke shape")
	}
	r := image.Rect(0, 0, 768, 256)
	var g unionGrid
	allocsCold := testing.AllocsPerRun(1, func() {
		g = unionGrid{}
		g.build(dense, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
	})
	if len(g.edges) == 0 || cap(g.edges) != len(g.edges) {
		t.Fatalf("cold build edges cap=%d != exact len=%d", cap(g.edges), len(g.edges))
	}
	if cap(g.gridEdge) < len(g.gridEdge) || cap(g.gridNext) != cap(g.gridEdge) {
		t.Fatalf("cold build grid link caps inconsistent: edge=%d next=%d len=%d", cap(g.gridEdge), cap(g.gridNext), len(g.gridEdge))
	}
	// 3 header slices + 5 data slices = 8 allocations on cold build (allowing at most a few growth fallback allocs on corner touches).
	if allocsCold > 12 {
		t.Fatalf("cold unionGrid.build did too many allocations: %.0f (edges=%d links=%d colEvs=%d)",
			allocsCold, len(g.edges), len(g.gridEdge), len(g.colEvs))
	}
	if !paintRaceDetector() {
		allocsWarm := testing.AllocsPerRun(5, func() {
			g.build(dense, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
		})
		if allocsWarm != 0 {
			t.Fatalf("warm unionGrid.build allocated %.1f times, want 0", allocsWarm)
		}
	}

	// 4. Cap and cap+1 clamp boundary on maxPreallocGridLinks.
	// Each tilted quad has 4 edges spanning 128 tiles each => 512 links/poly and 254 colEvs/poly.
	// 2047 polys => 1,048,064 links (< maxPreallocGridLinks = 1,048,576);
	// 2048 polys => exact maxPreallocGridLinks; 2049 polys => clamped to maxPreallocGridLinks.
	wideShape := &Shape{}
	const wideDim = 128 * TileSize
	for range 2047 {
		wideShape.add(Pt{1, 1}, Pt{wideDim - 1, 2}, Pt{wideDim - 2, wideDim - 1}, Pt{2, wideDim - 2})
	}
	_, linksBelow, _ := estimateGridCounts(wideShape, 0, 0, wideDim, wideDim, 128, 128)
	if linksBelow != 2047*512 || linksBelow >= maxPreallocGridLinks {
		t.Fatalf("expected linksBelow == %d (< %d), got %d", 2047*512, maxPreallocGridLinks, linksBelow)
	}
	wideShape.add(Pt{1, 1}, Pt{wideDim - 1, 2}, Pt{wideDim - 2, wideDim - 1}, Pt{2, wideDim - 2})
	_, linksExact, _ := estimateGridCounts(wideShape, 0, 0, wideDim, wideDim, 128, 128)
	if linksExact != maxPreallocGridLinks {
		t.Fatalf("expected linksExact == maxPreallocGridLinks (%d), got %d", maxPreallocGridLinks, linksExact)
	}
	wideShape.add(Pt{1, 1}, Pt{wideDim - 1, 2}, Pt{wideDim - 2, wideDim - 1}, Pt{2, wideDim - 2})
	_, linksClamped, _ := estimateGridCounts(wideShape, 0, 0, wideDim, wideDim, 128, 128)
	if linksClamped != maxPreallocGridLinks {
		t.Fatalf("expected linksClamped == maxPreallocGridLinks (%d), got %d", maxPreallocGridLinks, linksClamped)
	}

	// 5. Adversarial slanted edges outside the clipped vertical band [0, 1] x [0, 8192]:
	// (-1000, -100) -> (10000, 1) sits at x in [9891, 10000] > 8192 inside y in [0, 1],
	// so clipped estimation must yield 0 edges, 0 links, 0 colEvs and tiny bounded allocation.
	advShape := &Shape{}
	for range 4096 {
		advShape.add(Pt{-1000, -100}, Pt{10000, 1}, Pt{10000, 2})
	}
	const advW, advH = 8192, 1
	advCols, advRows := ceilDiv(advW), ceilDiv(advH)
	if ae, al, ac := estimateGridCounts(advShape, 0, 0, advW, advH, advCols, advRows); ae != 0 || al != 0 || ac != 0 {
		t.Fatalf("adversarial out-of-band slanted triangles overestimated: edges=%d links=%d colEvs=%d, want (0,0,0)", ae, al, ac)
	}
	var advGrid unionGrid
	advAllocs := testing.AllocsPerRun(1, func() {
		advGrid = unionGrid{}
		advGrid.build(advShape, 0, 0, advW, advH)
	})
	wantAdvHeaderBytes := advCols * advRows * 3 * 4
	if cap(advGrid.edges) != 0 || cap(advGrid.gridEdge) != 0 || cap(advGrid.gridNext) != 0 ||
		cap(advGrid.colEvs) != 0 || cap(advGrid.colNext) != 0 {
		t.Fatalf("adversarial build allocated data buffers: edges=%d links=%d colEvs=%d",
			cap(advGrid.edges), cap(advGrid.gridEdge), cap(advGrid.colEvs))
	}
	if advGrid.bytes() != wantAdvHeaderBytes || advAllocs > 4 {
		t.Fatalf("adversarial build exceeded header-only budget: bytes=%d(want %d) allocs=%.0f",
			advGrid.bytes(), wantAdvHeaderBytes, advAllocs)
	}
	// Verify Coverage on adversarial triangles matches exact empty mask (all 0).
	advCov := Coverage(advShape, image.Rect(0, 0, advW, advH))
	if !blank(advCov.Pix) {
		t.Fatal("adversarial out-of-band triangles produced non-zero coverage")
	}

	// 6. Empty/nil shape resets existing lengths while bytes() still reports retained capacity.
	g.build(nil, 0, 0, 128, 128)
	if len(g.edges) != 0 || len(g.gridEdge) != 0 || len(g.gridNext) != 0 || len(g.colEvs) != 0 || len(g.colNext) != 0 {
		t.Fatalf("nil build did not reset lengths: edges=%d links=%d colEvs=%d", len(g.edges), len(g.gridEdge), len(g.colEvs))
	}
	wantRetainedBytes := cap(g.edges)*48 +
		(cap(g.gridHeads)+cap(g.gridNext)+cap(g.gridEdge)+cap(g.colHeads)+cap(g.colNext)+cap(g.tileBase))*4 +
		cap(g.colEvs)*16
	if g.bytes() != wantRetainedBytes || g.bytes() <= 0 {
		t.Fatalf("bytes() should account by cap even when len==0: got=%d want=%d", g.bytes(), wantRetainedBytes)
	}
	g.build(bad, 0, 0, 256, 128)
	if len(g.edges) != 0 || len(g.colEvs) == 0 {
		t.Fatalf("non-finite/horizontal build unexpected: edges=%d colEvs=%d", len(g.edges), len(g.colEvs))
	}

	// 7. canPoolUnionGrid explicitly verifies cap and cap+1 on every paired slice.
	poolCases := []struct {
		name string
		g    *unionGrid
		want bool
	}{
		{name: "nil", g: nil, want: false},
		{
			name: "all_at_cap",
			g: &unionGrid{
				edges:    make([]unionHybridEdge, 0, maxPooledGridEdges),
				gridEdge: make([]int32, 0, maxPooledGridLinks),
				gridNext: make([]int32, 0, maxPooledGridLinks),
				colEvs:   make([]unionLeftEvent, 0, maxPooledGridLinks),
				colNext:  make([]int32, 0, maxPooledGridLinks),
			},
			want: true,
		},
		{name: "edges_over", g: &unionGrid{edges: make([]unionHybridEdge, 0, maxPooledGridEdges+1)}, want: false},
		{name: "gridEdge_over", g: &unionGrid{gridEdge: make([]int32, 0, maxPooledGridLinks+1)}, want: false},
		{name: "gridNext_over", g: &unionGrid{gridNext: make([]int32, 0, maxPooledGridLinks+1)}, want: false},
		{name: "colEvs_over", g: &unionGrid{colEvs: make([]unionLeftEvent, 0, maxPooledGridLinks+1)}, want: false},
		{name: "colNext_over", g: &unionGrid{colNext: make([]int32, 0, maxPooledGridLinks+1)}, want: false},
	}
	for _, tc := range poolCases {
		if got := canPoolUnionGrid(tc.g); got != tc.want {
			t.Fatalf("canPoolUnionGrid(%s) = %v, want %v", tc.name, got, tc.want)
		}
		releaseUnionGrid(tc.g)
	}
}
