package paint

import (
	"bytes"
	"image"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func buildMonotoneAreaPoly(n int, x0, dx, baseY float64, ccw bool, stepY float64) []Pt {
	// Ensure n vertices total along top + bottom baseline.
	topN := max(3, n-2)
	top := make([]Pt, topN)
	for i := range topN {
		x := x0 + float64(i)*dx
		amp := 22.0 + 20.0*math.Sin(float64(i)*0.31) + float64(i%3)*stepY
		top[i] = Pt{X: x, Y: baseY - amp}
	}
	botR := Pt{X: top[len(top)-1].X, Y: baseY}
	botL := Pt{X: top[0].X, Y: baseY}
	poly := make([]Pt, 0, len(top)+2)
	if !ccw {
		poly = append(poly, top...)
		poly = append(poly, botR, botL)
		return poly
	}
	poly = append(poly, botL, botR)
	for _, p := range slices.Backward(top) {
		poly = append(poly, p)
	}
	return poly
}

func makeShapeFromPolys(rule FillRule, polys ...[]Pt) *Shape {
	sh := &Shape{FillRule: rule}
	for _, p := range polys {
		sh.add(p...)
	}
	return sh
}

func referenceUnionMask(s *Shape, r image.Rectangle) *image.Alpha {
	w, h := r.Dx(), r.Dy()
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return mask
	}
	sc := scratches.Get().(*scratch)
	defer putScratch(sc)
	if w > unionGridThreshold || h > unionGridThreshold {
		sc.fillUnionGrid(s, r, mask, nil, scene.Color{})
	} else {
		sc.fillUnionSingle(s, nil, r.Min.X, r.Min.Y, w, h, mask.Pix, mask.Stride)
	}
	return mask
}

func maxAlphaDiff(a, b *image.Alpha) (maxDiff, diffCount int) {
	for i := range a.Pix {
		d := int(a.Pix[i]) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		if d > 0 {
			diffCount++
			if d > maxDiff {
				maxDiff = d
			}
		}
	}
	return maxDiff, diffCount
}

func shiftShape(s *Shape, dx, dy float64) *Shape {
	out := &Shape{
		Pts:      make([]Pt, len(s.Pts)),
		Ends:     append([]int(nil), s.Ends...),
		FillRule: s.FillRule,
	}
	for i, pt := range s.Pts {
		out.Pts[i] = Pt{X: pt.X + dx, Y: pt.Y + dy}
	}
	return out
}

func TestMonotoneSimpleFillThresholdAndClipMatrix(t *testing.T) {
	// Boundary around minSimpleFillPts (63 = fallback, 64 = fast path, 65 = fast path).
	for _, pts := range []int{minSimpleFillPts - 1, minSimpleFillPts, minSimpleFillPts + 1} {
		poly := make([]Pt, 0, pts)
		topN := pts - 2
		for i := range topN {
			x := 10.25 + float64(i)*1.5
			y := 90.0 - 20.0 - 15.0*math.Sin(float64(i)*0.25)
			poly = append(poly, Pt{X: x, Y: y})
		}
		poly = append(poly, Pt{X: poly[len(poly)-1].X, Y: 90.0}, Pt{X: poly[0].X, Y: 90.0})
		sh := makeShapeFromPolys(FillNonZero, poly)
		if gotLen := len(sh.Pts); gotLen != pts {
			t.Fatalf("constructed poly len=%d, want %d", gotLen, pts)
		}
		sign, ok := classifyMonotoneSimpleFill(sh)
		wantOK := pts >= minSimpleFillPts
		if ok != wantOK {
			t.Fatalf("pts=%d classify ok=%v, want %v", pts, ok, wantOK)
		}
		if ok && sign != -1 {
			t.Fatalf("pts=%d sign=%d, want -1", pts, sign)
		}
		r := image.Rect(0, 0, 128, 110)
		got := Coverage(sh, r)
		want := referenceUnionMask(sh, r)
		maxDiff, _ := maxAlphaDiff(got, want)
		if !wantOK && maxDiff != 0 {
			t.Fatalf("pts=%d below threshold maxDiff=%d, want 0", pts, maxDiff)
		}
		if wantOK && maxDiff > 1 {
			t.Fatalf("pts=%d fast path maxDiff=%d > 1", pts, maxDiff)
		}
	}

	// Single CW, single CCW, multi-segment (NaN breaks + isolated single point),
	// tangent baseline touch, and step-area vertical risers across varied clip boxes.
	cwPoly := buildMonotoneAreaPoly(80, 10.125, 2.5, 95.375, false, 1.5)
	ccwPoly := buildMonotoneAreaPoly(80, 10.375, 2.5, 95.625, true, 1.5)

	tangentPoly := buildMonotoneAreaPoly(76, 12.25, 2.25, 100.0, false, 0)
	tangentPoly[len(tangentPoly)/2].Y = 100.0 // exact baseline touch without crossing

	stepPoly := make([]Pt, 0, 80)
	x := 10.0
	for i := range 38 {
		y := 80.0 - 15.0 - float64((i%5)*7)
		stepPoly = append(stepPoly, Pt{X: x, Y: y})
		x += 3.0
		stepPoly = append(stepPoly, Pt{X: x, Y: y})
	}
	stepPoly = append(stepPoly, Pt{X: x, Y: 80.0}, Pt{X: 10.0, Y: 80.0})

	seg1 := buildMonotoneAreaPoly(40, 8.25, 2.0, 92.5, false, 1.0)
	zeroWidthPt := []Pt{{X: 95.5, Y: 60}, {X: 95.5, Y: 92.5}, {X: 95.5, Y: 92.5}, {X: 95.5, Y: 60}}
	seg2 := buildMonotoneAreaPoly(40, 102.75, 2.0, 92.5, false, 1.0)

	cases := []struct {
		name     string
		shape    *Shape
		wantSign int8
	}{
		{name: "cw_single", shape: makeShapeFromPolys(FillNonZero, cwPoly), wantSign: -1},
		{name: "ccw_single", shape: makeShapeFromPolys(FillNonZero, ccwPoly), wantSign: 1},
		{name: "tangent_touch", shape: makeShapeFromPolys(FillNonZero, tangentPoly), wantSign: -1},
		{name: "step_area", shape: makeShapeFromPolys(FillNonZero, stepPoly), wantSign: -1},
		{name: "multi_segment_with_point", shape: makeShapeFromPolys(FillNonZero, seg1, zeroWidthPt, seg2), wantSign: -1},
	}

	clips := []image.Rectangle{
		image.Rect(0, 0, 64, 64),     // <= unionGridThreshold left+top clip
		image.Rect(30, 50, 94, 114),  // clips left of xMin..interior and crosses top/bottom
		image.Rect(35, 45, 99, 109),  // lands directly on interior vertex X == ox (slanted edge a.X == ox)
		image.Rect(95, 45, 220, 120), // > unionGridThreshold crossing zeroWidth + seg2
		image.Rect(200, 40, 260, 90), // right clip / mostly empty
		image.Rect(10, 40, 11, 105),  // 1px wide strip
		image.Rect(0, 0, 240, 120),   // full unclipped > unionGridThreshold
		image.Rect(-20, -20, 5, 10),  // completely outside
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sign, ok := classifyMonotoneSimpleFill(tc.shape)
			if !ok || sign != tc.wantSign {
				t.Fatalf("classify = (%d, %v), want (%d, true)", sign, ok, tc.wantSign)
			}
			for _, clip := range clips {
				// Classifier never inspects clip, guaranteeing 0 path-switching flicker.
				s2, ok2 := classifyMonotoneSimpleFill(tc.shape)
				if !ok2 || s2 != sign {
					t.Fatalf("clip %v changed classification (%d, %v)", clip, s2, ok2)
				}
				got := Coverage(tc.shape, clip)
				want := referenceUnionMask(tc.shape, clip)
				maxDiff, _ := maxAlphaDiff(got, want)
				if maxDiff > 1 {
					t.Fatalf("clip=%v maxDiff=%d > 1", clip, maxDiff)
				}
			}

			// Whole-pixel translation yields bit-exact identical Coverage output.
			baseRect := image.Rect(15, 48, 175, 112)
			dx, dy := 37, -19
			shifted := shiftShape(tc.shape, float64(dx), float64(dy))
			m0 := Coverage(tc.shape, baseRect)
			m1 := Coverage(shifted, baseRect.Add(image.Pt(dx, dy)))
			if !bytes.Equal(m0.Pix, m1.Pix) {
				t.Fatalf("whole-pixel translation changed coverage bytes")
			}
		})
	}
}

func TestMonotoneSimpleFillRejectionsAndZeroDiffFallback(t *testing.T) {
	base := func() []Pt {
		return buildMonotoneAreaPoly(70, 10, 2.0, 90.0, false, 0.5)
	}

	crossBaseline := base()
	crossBaseline[15].Y = 115.0 // crosses below baseline y=90

	xFoldF := base()
	xFoldF[20].X = xFoldF[18].X - 1.0 // backward X in forward chain

	xFoldB := base()
	botL := xFoldB[len(xFoldB)-1]
	xFoldB = append(xFoldB[:len(xFoldB)-1], Pt{X: 70, Y: 90}, Pt{X: 90, Y: 90}, botL)

	bowtie := base()
	bowtie[0], bowtie[len(bowtie)-1] = bowtie[len(bowtie)-1], bowtie[0] // cross ends at left cap

	vertFoldF := base()
	vertFoldF[10] = Pt{X: 30, Y: 50}
	vertFoldF[11] = Pt{X: 30, Y: 70}
	vertFoldF[12] = Pt{X: 30, Y: 60}
	vertFoldF[13] = Pt{X: 30, Y: 80}

	leftCapEar := make([]Pt, 0, 72)
	leftCapEar = append(leftCapEar,
		Pt{X: 10, Y: 90},
		Pt{X: 10, Y: 40},
		Pt{X: 10, Y: 65}, // vertical ear fold on left cap
		Pt{X: 10, Y: 30},
	)
	for i := 1; i < 66; i++ {
		leftCapEar = append(leftCapEar, Pt{X: 10 + float64(i)*2, Y: 30 + float64(i%4)*5})
	}
	leftCapEar = append(leftCapEar, Pt{X: 140, Y: 90})

	segA := buildMonotoneAreaPoly(40, 10, 2.0, 90.0, false, 0.5)
	segBTouch := buildMonotoneAreaPoly(40, segA[len(segA)-2].X, 2.0, 90.0, false, 0.5)
	segBOverlap := buildMonotoneAreaPoly(40, segA[len(segA)-2].X-5.0, 2.0, 90.0, false, 0.5)
	segBDisjointCCW := buildMonotoneAreaPoly(40, 120, 2.0, 90.0, true, 0.5)

	nonFinite := base()
	nonFinite[25].Y = math.NaN()

	flatDegenerate := make([]Pt, 70)
	for i := range flatDegenerate {
		x := float64(i)
		if i >= 35 {
			x = float64(69 - i)
		}
		flatDegenerate[i] = Pt{X: x, Y: 50}
	}

	segA66 := buildMonotoneAreaPoly(66, 10, 2.0, 90.0, false, 0.5)
	counterexamples := []struct {
		name  string
		shape *Shape
	}{
		{name: "cross_baseline", shape: makeShapeFromPolys(FillNonZero, crossBaseline)},
		{name: "x_foldback_forward", shape: makeShapeFromPolys(FillNonZero, xFoldF)},
		{name: "x_foldback_return", shape: makeShapeFromPolys(FillNonZero, xFoldB)},
		{name: "bowtie_cross", shape: makeShapeFromPolys(FillNonZero, bowtie)},
		{name: "interior_vertical_fold", shape: makeShapeFromPolys(FillNonZero, vertFoldF)},
		{name: "left_cap_vertical_ear", shape: makeShapeFromPolys(FillNonZero, leftCapEar)},
		{name: "multi_contour_touching_x", shape: makeShapeFromPolys(FillNonZero, segA, segBTouch)},
		{name: "multi_contour_overlapping_x", shape: makeShapeFromPolys(FillNonZero, segA, segBOverlap)},
		{name: "multi_contour_opposing_sign", shape: makeShapeFromPolys(FillNonZero, segA, segBDisjointCCW)},
		{name: "non_finite", shape: makeShapeFromPolys(FillNonZero, nonFinite)},
		{name: "even_odd_rule", shape: makeShapeFromPolys(FillEvenOdd, base())},
		{name: "flat_degenerate", shape: makeShapeFromPolys(FillNonZero, flatDegenerate)},
		{name: "zero_polygons", shape: &Shape{FillRule: FillNonZero, Pts: make([]Pt, 70)}},
		{name: "short_poly_in_shape", shape: makeShapeFromPolys(FillNonZero, segA66, []Pt{{X: 200, Y: 10}, {X: 210, Y: 20}})},
	}

	clips := []image.Rectangle{
		image.Rect(0, 0, 64, 64),
		image.Rect(0, 0, 220, 125),
	}

	for _, tc := range counterexamples {
		t.Run(tc.name, func(t *testing.T) {
			if sign, ok := classifyMonotoneSimpleFill(tc.shape); ok {
				t.Fatalf("%s unexpectedly accepted with sign=%d", tc.name, sign)
			}
			for _, clip := range clips {
				got := Coverage(tc.shape, clip)
				want := referenceUnionMask(tc.shape, clip)
				maxDiff, diffCnt := maxAlphaDiff(got, want)
				if maxDiff != 0 || diffCnt != 0 {
					t.Fatalf("%s clip=%v fallback mismatch: maxDiff=%d diffCnt=%d", tc.name, clip, maxDiff, diffCnt)
				}
			}
		})
	}
}

func TestMonotoneSimpleFillGradientParity(t *testing.T) {
	sh := makeShapeFromPolys(FillNonZero, buildMonotoneAreaPoly(120, 12.25, 1.75, 108.5, false, 2.0))
	if sign, ok := classifyMonotoneSimpleFill(sh); !ok || sign != -1 {
		t.Fatalf("classify = (%d, %v), want (-1, true)", sign, ok)
	}
	grad := &Gradient{
		X0: 10, Y0: 30, X1: 210, Y1: 110,
		Stops: []Stop{
			{Offset: 0, Color: scene.Color{R: 0.2, G: 0.5, B: 0.9, A: 0.9}},
			{Offset: 1, Color: scene.Color{R: 0.2, G: 0.5, B: 0.9, A: 0.1}},
		},
	}
	r := image.Rect(0, 0, 220, 120)
	got := Rasterize(sh, r, Paint{Gradient: grad})

	maskRef := referenceUnionMask(sh, r)
	want := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	shadeGradient(want, maskRef, grad, float64(r.Min.X), float64(r.Min.Y))

	for i := range got.Pix {
		d := int(got.Pix[i]) - int(want.Pix[i])
		if d < 0 {
			d = -d
		}
		if d > 1 {
			t.Fatalf("gradient byte %d diverged: got=%d want=%d (|Δ|=%d > 1)", i, got.Pix[i], want.Pix[i], d)
		}
	}
}

func TestMonotoneSimpleFillTilesWithBoxesParity(t *testing.T) {
	// Strictly X-disjoint CW monotone polygons arranged around [0, TileSize]^2 so
	// NewTiles keeps grid == nil (cols*rows == 1) and fillMonotoneSimple exercises
	// every boxes[i] culling arm (x < ox-1, y < rMinY-1, in-box, y > rMaxY+1, x > rMaxX+1).
	leftPoly := buildMonotoneAreaPoly(15, -60.5, 3.0, 50.0, false, 1.0)
	abovePoly := buildMonotoneAreaPoly(15, 5.25, 1.0, -10.0, false, 1.0)
	inPoly := buildMonotoneAreaPoly(15, 22.25, 2.5, 56.5, false, 1.0)
	belowPoly := buildMonotoneAreaPoly(15, 54.0, 0.75, 110.0, false, 1.0)
	rightPoly := buildMonotoneAreaPoly(15, 85.25, 3.0, 50.0, false, 1.0)

	sh := makeShapeFromPolys(FillNonZero, leftPoly, abovePoly, inPoly, belowPoly, rightPoly)
	if sign, ok := classifyMonotoneSimpleFill(sh); !ok || sign != -1 {
		t.Fatalf("classify = (%d, %v), want (-1, true)", sign, ok)
	}
	r := image.Rect(0, 0, TileSize, TileSize)
	tiles := NewTiles(sh, r)
	if tiles == nil {
		t.Fatalf("NewTiles returned nil")
	}
	defer tiles.Discard()
	if tiles.grid != nil || len(tiles.boxes) != sh.Polygons() {
		t.Fatalf("expected non-grid Tiles with boxes: grid=%v len(boxes)=%d want=%d",
			tiles.grid != nil, len(tiles.boxes), sh.Polygons())
	}
	if b := tiles.boxes[3]; b.x0 > float64(r.Max.X+1) || b.x1 < float64(r.Min.X-1) || b.y1 < float64(r.Min.Y-1) || b.y0 <= float64(r.Max.Y+1) {
		t.Fatalf("belowPoly box=%+v did not isolate b.y0 > rMaxY+1 arm", b)
	}

	got := image.NewAlpha(r)
	tiles.Draw(r, func(_ int, pt image.Point, mask *image.Alpha) {
		for y := range mask.Rect.Dy() {
			for x := range mask.Rect.Dx() {
				got.SetAlpha(pt.X+x, pt.Y+y, mask.AlphaAt(x, y))
			}
		}
	})
	want := referenceUnionMask(sh, r)
	maxDiff, _ := maxAlphaDiff(got, want)
	if maxDiff > 1 {
		t.Fatalf("Tiles monotone vs union reference maxDiff=%d > 1", maxDiff)
	}
}

func FuzzMonotoneSimpleFillVsUnion(f *testing.F) {
	f.Add(uint8(0), uint8(40), int8(10), int8(12), uint8(80), uint8(80), int8(0), int16(1234))
	f.Add(uint8(1), uint8(35), int8(-8), int8(20), uint8(96), uint8(40), int8(3), int16(-5678))
	f.Add(uint8(2), uint8(50), int8(0), int8(0), uint8(64), uint8(64), int8(7), int16(99))
	f.Add(uint8(3), uint8(42), int8(15), int8(35), uint8(110), uint8(70), int8(-5), int16(42))
	f.Add(uint8(1), uint8(39), int8(115), int8(-34), uint8(7), uint8(79), int8(-19), int16(-5668))

	f.Fuzz(func(t *testing.T, mode uint8, rawPts uint8, oxRaw, oyRaw int8, wRaw, hRaw uint8, perturb int8, seed int16) {
		topCount := 64 + int(rawPts%60)
		ccw := mode&1 != 0
		multi := mode&2 != 0
		corrupt := (mode>>2)&7 != 0

		var sh *Shape
		if !multi {
			poly := make([]Pt, 0, topCount+4)
			x := 5.0 + float64(seed&15)*0.125
			baseY := 72.0 + float64((seed>>4)&7)*0.25
			for i := range topCount {
				dx := 1.0 + float64((uint32(i)*7+uint32(seed))&3)*0.5
				x += dx
				hgt := 5.0 + float64(((i*13)+int(seed))&31) + float64(i&3)*0.125
				poly = append(poly, Pt{X: x, Y: baseY - hgt})
			}
			poly = append(poly, Pt{X: x, Y: baseY}, Pt{X: poly[0].X, Y: baseY})
			if ccw {
				for i, j := 0, len(poly)-1; i < j; i, j = i+1, j-1 {
					poly[i], poly[j] = poly[j], poly[i]
				}
			}
			if corrupt && len(poly) >= 12 {
				idx := 4 + int(uint8(perturb))%(len(poly)-8)
				switch (mode >> 2) % 4 {
				case 0: // cross baseline
					poly[idx].Y = baseY + 12 + float64(perturb&7)
				case 1: // X foldback
					poly[idx].X -= 6.0
				case 2: // vertical interior spike reversal
					cx := poly[idx].X
					poly[idx] = Pt{X: cx, Y: baseY - 30}
					poly[idx+1] = Pt{X: cx, Y: baseY - 5}
					poly[idx+2] = Pt{X: cx, Y: baseY - 22}
				case 3: // left-cap ear
					poly[0] = Pt{X: poly[0].X, Y: baseY + 5}
				}
			}
			sh = makeShapeFromPolys(FillNonZero, poly)
		} else {
			p1 := buildMonotoneAreaPoly(topCount, 4.25, 1.5, 70.5, ccw, 0.5)
			gap := 6.0
			if corrupt {
				if mode&4 != 0 {
					gap = -4.0 // X overlap
				} else {
					ccw = !ccw // opposing sign
				}
			}
			x2 := p1[0].X
			for _, pt := range p1 {
				x2 = max(x2, pt.X)
			}
			p2 := buildMonotoneAreaPoly(topCount, x2+gap, 1.5, 70.5, ccw, 0.5)
			sh = makeShapeFromPolys(FillNonZero, p1, p2)
		}

		w := 1 + int(wRaw%120)
		h := 1 + int(hRaw%96)
		iox := int(oxRaw)
		ioy := 20 + int(oyRaw)
		r := image.Rect(iox, ioy, iox+w, ioy+h)

		_, accepted := classifyMonotoneSimpleFill(sh)
		got := Coverage(sh, r)
		want := referenceUnionMask(sh, r)
		maxDiff, diffCnt := maxAlphaDiff(got, want)
		if accepted {
			if maxDiff > 1 {
				t.Fatalf("accepted monotone fill maxDiff=%d > 1 (diffCnt=%d rect=%v)", maxDiff, diffCnt, r)
			}
		} else if maxDiff != 0 || diffCnt != 0 {
			t.Fatalf("fallback shape diverged from reference: maxDiff=%d diffCnt=%d rect=%v", maxDiff, diffCnt, r)
		}
	})
}
