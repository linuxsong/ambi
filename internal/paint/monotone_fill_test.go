package paint

import (
	"bytes"
	"image"
	"math"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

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

func composeTilesMask(tl *Tiles, r image.Rectangle) (*image.Alpha, int) {
	out := image.NewAlpha(image.Rect(0, 0, r.Dx(), r.Dy()))
	n := tl.Draw(r, func(_ int, at image.Point, m *image.Alpha) {
		dx, dy := at.X-r.Min.X, at.Y-r.Min.Y
		for y := range m.Rect.Dy() {
			copy(out.Pix[(dy+y)*out.Stride+dx:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
		}
	})
	return out, n
}

func referenceClippedUnionMask(s *Shape, r image.Rectangle, clips [][]Pt) *image.Alpha {
	mask := referenceUnionMask(s, r)
	if len(clips) > 0 {
		applyClipPolys(mask, clips, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
	}
	return mask
}

func TestTilesMonotoneDirectPathParityAndZeroUnionGrid(t *testing.T) {
	prev := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prev)

	// 1. Large CW area (> minParallelEdges) across negative origin & partial edge tiles.
	cwLarge := makeShapeFromPolys(FillNonZero, buildMonotoneAreaPoly(1400, -29.25, 0.25, 178.375, false, 1.5))

	// 2. Large CCW area (> minParallelEdges) across negative origin & partial edge tiles.
	ccwLarge := makeShapeFromPolys(FillNonZero, buildMonotoneAreaPoly(1400, -25.125, 0.25, 175.625, true, 1.25))

	// 3. Slanted single-segment bottom baseline spanning 6 tile columns (clips both left & right seams).
	slantedTop := make([]Pt, 0, 128)
	for i := range 126 {
		x := 10.25 + float64(i)*3.0
		y := 30.0 + 18.0*math.Sin(float64(i)*0.27)
		slantedTop = append(slantedTop, Pt{X: x, Y: y})
	}
	slantedBot := append(slantedTop,
		Pt{X: slantedTop[len(slantedTop)-1].X, Y: 185.75},
		Pt{X: slantedTop[0].X, Y: 112.25},
	)
	slantedShape := makeShapeFromPolys(FillNonZero, slantedBot)

	// 4. Step-area with vertical risers landing directly on tile seams x=64, x=128, x=192
	// on BOTH forward and backward chains.
	stepSeam := make([]Pt, 0, 120)
	stepX := 0.0
	for i := range 48 {
		y := 70.0 - 25.0 - float64((i%4)*8)
		stepSeam = append(stepSeam, Pt{X: stepX, Y: y})
		stepX += 4.0 // hits x=64, 128, 192 exactly
		stepSeam = append(stepSeam, Pt{X: stepX, Y: y})
	}
	// Backward chain with vertical steps directly on x=128 and x=64.
	stepSeam = append(stepSeam,
		Pt{X: stepX, Y: 110.0},
		Pt{X: 128.0, Y: 110.0},
		Pt{X: 128.0, Y: 124.0},
		Pt{X: 64.0, Y: 124.0},
		Pt{X: 64.0, Y: 96.0},
		Pt{X: 0.0, Y: 96.0},
	)
	stepSeamShape := makeShapeFromPolys(FillNonZero, stepSeam)

	// 5. Multi-contour (NaN breaks + zero-width degenerate + flat degenerate), exercising heap slice spill.
	seg1 := buildMonotoneAreaPoly(40, 6.25, 1.5, 118.5, false, 1.0)
	zeroW := []Pt{{X: 70.0, Y: 40}, {X: 70.0, Y: 118.5}, {X: 70.0, Y: 118.5}, {X: 70.0, Y: 40}}
	flatP := []Pt{{X: 75.0, Y: 80}, {X: 85.0, Y: 80}, {X: 80.0, Y: 80}}
	seg2 := buildMonotoneAreaPoly(40, 92.0, 1.5, 118.5, false, 1.0)
	seg3 := buildMonotoneAreaPoly(40, 180.5, 1.5, 118.5, false, 1.0)
	multiShape := makeShapeFromPolys(FillNonZero, seg1, zeroW, flatP, seg2, seg3)

	// 6. Left cap directly on x=64 and right cap directly on x=128.
	seamCapsPoly := make([]Pt, 0, 72)
	for i := range 65 {
		x := 64.0 + float64(i)
		y := 48.0 - 20.0*math.Sin(float64(i)*0.15)
		seamCapsPoly = append(seamCapsPoly, Pt{X: x, Y: y})
	}
	seamCapsPoly = append(seamCapsPoly, Pt{X: 128.0, Y: 115.0}, Pt{X: 64.0, Y: 115.0})
	seamCapsShape := makeShapeFromPolys(FillNonZero, seamCapsPoly)

	// 7. 10,080-point dense chart area across 768x448 (12x7 = 84 tiles > maxParTileBatch=64).
	dense10kPoly := make([]Pt, 0, 10082)
	for i := range 10080 {
		x := 12.0 + 744.0*float64(i)/10079.0
		y := 410.0 - 20.0
		if i%173 == 0 {
			y = 410.0 - 320.0 + float64(i%29)*2.0
		} else if i%5 == 0 {
			y -= float64((43*i+7*(i/11))%13) * 3.0
		}
		dense10kPoly = append(dense10kPoly, Pt{X: x, Y: y})
	}
	dense10kPoly = append(dense10kPoly, Pt{X: dense10kPoly[len(dense10kPoly)-1].X, Y: 410.0}, Pt{X: 12.0, Y: 410.0})
	dense10kShape := makeShapeFromPolys(FillNonZero, dense10kPoly)

	// 8. inlineTileRows boundary: 16 rows (inline cap) vs 17 rows (heap spill slow path).
	makeTallArea := func(rows int) (*Shape, image.Rectangle) {
		h := float64(rows * TileSize)
		poly := make([]Pt, 0, 70)
		for i := range 68 {
			x := 8.5 + float64(i)*1.75
			y := 12.25 + 8.0*math.Sin(float64(i)*0.4)
			poly = append(poly, Pt{X: x, Y: y})
		}
		poly = append(poly, Pt{X: poly[len(poly)-1].X, Y: h - 10.25}, Pt{X: poly[0].X, Y: h - 10.25})
		return makeShapeFromPolys(FillNonZero, poly), image.Rect(0, 0, 128, rows*TileSize)
	}
	tall16S, tall16R := makeTallArea(inlineTileRows)
	tall17S, tall17R := makeTallArea(inlineTileRows + 1)

	// 9. Extreme coordinate & subnormal dy (badSlope == true) monotone contour.
	extremePoly := make([]Pt, 0, 70)
	dyTiny := 2.220446049250313e-16
	extremePoly = append(extremePoly, Pt{X: -1e295, Y: 20.125})
	for i := range 65 {
		x := 2.0 + float64(i)*2.0
		y := 20.125 + dyTiny*float64(i+1) + float64(i%3)*5.0
		extremePoly = append(extremePoly, Pt{X: x, Y: y})
	}
	extremePoly = append(extremePoly, Pt{X: 1e295, Y: 30.0}, Pt{X: 1e295, Y: 100.0}, Pt{X: -1e295, Y: 100.0})
	extremeShape := makeShapeFromPolys(FillNonZero, extremePoly)

	// 10. Rotated vertex ring (starts mid-chain so forward/backward walks wrap around slice end).
	rotRing := buildMonotoneAreaPoly(120, 10.5, 2.2, 118.25, false, 1.0)
	rotRing = append(slices.Clone(rotRing[45:]), rotRing[:45]...)
	rotRingShape := makeShapeFromPolys(FillNonZero, rotRing)

	rotClip := [][]Pt{{{X: 20, Y: 20}, {X: 300, Y: 35}, {X: 280, Y: 170}, {X: 10, Y: 150}}}
	invalidClip := [][]Pt{{{X: 0, Y: 0}, {X: 10, Y: 10}}}

	cases := []struct {
		name         string
		shape        *Shape
		region       image.Rectangle
		clips        [][]Pt
		wantParallel bool
	}{
		{name: "cw_large_neg_origin", shape: cwLarge, region: image.Rect(-37, -19, 340, 194), wantParallel: true},
		{name: "ccw_large_neg_origin", shape: ccwLarge, region: image.Rect(-33, -15, 344, 198), wantParallel: true},
		{name: "slanted_baseline", shape: slantedShape, region: image.Rect(0, 0, 400, 200)},
		{name: "step_seam_risers", shape: stepSeamShape, region: image.Rect(0, 0, 256, 140)},
		{name: "multi_contour_with_degenerates", shape: multiShape, region: image.Rect(0, 0, 260, 140)},
		{name: "exact_seam_caps", shape: seamCapsShape, region: image.Rect(0, 0, 192, 128)},
		{name: "dense_10080_chart_area", shape: dense10kShape, region: image.Rect(0, 0, 768, 448), wantParallel: true},
		{name: "cw_large_rotated_clip", shape: cwLarge, region: image.Rect(-37, -19, 340, 194), clips: rotClip, wantParallel: true},
		{name: "cw_large_invalid_clip", shape: cwLarge, region: image.Rect(-37, -19, 340, 194), clips: invalidClip},
		{name: "tall_inline_cap_16_rows", shape: tall16S, region: tall16R},
		{name: "tall_heap_spill_17_rows", shape: tall17S, region: tall17R},
		{name: "extreme_coords_subnormal_dy", shape: extremeShape, region: image.Rect(0, 0, 140, 128)},
		{name: "rotated_vertex_ring_wraparound", shape: rotRingShape, region: image.Rect(0, 0, 300, 140)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GOMAXPROCS(1)
			tlSer := NewTilesClipped(tc.shape, tc.region, tc.clips)
			if tlSer.grid != nil || tlSer.monotone == nil {
				t.Fatalf("expected monotone direct Tiles with 0 unionGrid: grid=%v monotone=%v",
					tlSer.grid != nil, tlSer.monotone != nil)
			}
			if tlSer.GeometryBytes() <= 0 || tlSer.PixelBytes()+tlSer.GeometryBytes() != tlSer.Bytes() {
				t.Fatalf("byte accounting mismatch: pixel=%d geom=%d total=%d",
					tlSer.PixelBytes(), tlSer.GeometryBytes(), tlSer.Bytes())
			}
			gotSer, nSer := composeTilesMask(tlSer, tc.region)
			if nSer == 0 {
				t.Fatal("expected touched tiles to be rasterized")
			}
			tlSer.Discard()

			// Pixel-exact parity vs general unionGrid scanline reference.
			wantUnion := referenceClippedUnionMask(tc.shape, tc.region, tc.clips)
			if maxDiff, diffCnt := maxAlphaDiff(gotSer, wantUnion); maxDiff != 0 || diffCnt != 0 {
				t.Fatalf("monotone Tiles vs unionGrid reference mismatch: maxDiff=%d diffCnt=%d", maxDiff, diffCnt)
			}
			// Consistency vs whole-region Coverage (at most +/-1 LSB when upstream
			// contours across tile boundaries accumulate a 2^-30 fixed-point LSB
			// on an exact half-integer x=k+0.5 edge).
			if len(tc.clips) == 0 {
				wantCov := Coverage(tc.shape, tc.region)
				if maxDiff, diffCnt := maxAlphaDiff(gotSer, wantCov); maxDiff > 1 {
					t.Fatalf("monotone Tiles vs Coverage mismatch: maxDiff=%d diffCnt=%d", maxDiff, diffCnt)
				}
			}

			// Parallel execution parity (identical pixels, callback trace, todo, bytes, fixed).
			sn, sTrace, sBytes, sFixed := recordTilesTrace(t, tc.shape, tc.region, tc.region, tc.clips)
			for _, procs := range []int{2, 4, 8} {
				runtime.GOMAXPROCS(procs)
				if tc.wantParallel && runtime.GOOS != "js" {
					probe := NewTilesClipped(tc.shape, tc.region, tc.clips)
					c0, c1 := int32(0), int32(ceilDiv(tc.region.Dx())-1)
					k0, k1 := 0, ceilDiv(tc.region.Dy())-1
					if !probe.shouldParallelDraw(k0, k1, c0, c1) {
						probe.Discard()
						t.Fatalf("procs=%d expected shouldParallelDraw=true for %s", procs, tc.name)
					}
					probe.Discard()
				}
				pn, pTrace, pBytes, pFixed := recordTilesTrace(t, tc.shape, tc.region, tc.region, tc.clips)
				if pn != sn || pBytes != sBytes || pFixed != sFixed || len(pTrace) != len(sTrace) {
					t.Fatalf("procs=%d summary mismatch: n=%d/%d bytes=%d/%d fixed=%d/%d cb=%d/%d",
						procs, pn, sn, pBytes, sBytes, pFixed, sFixed, len(pTrace), len(sTrace))
				}
				for i := range sTrace {
					a, b := sTrace[i], pTrace[i]
					if a.i != b.i || a.at != b.at || a.todo != b.todo || a.bytes != b.bytes || a.fixed != b.fixed || !bytes.Equal(a.pix, b.pix) {
						t.Fatalf("procs=%d cb %d diverged from serial", procs, i)
					}
				}
			}
		})
	}

	// Whole-pixel translation invariance on monotone Tiles.
	dx, dy := 43, -27
	shifted := shiftShape(cwLarge, float64(dx), float64(dy))
	r0 := image.Rect(-37, -19, 340, 194)
	r1 := r0.Add(image.Pt(dx, dy))
	tl0 := NewTiles(cwLarge, r0)
	tl1 := NewTiles(shifted, r1)
	m0, _ := composeTilesMask(tl0, r0)
	m1, _ := composeTilesMask(tl1, r1)
	tl0.Discard()
	tl1.Discard()
	if !bytes.Equal(m0.Pix, m1.Pix) {
		t.Fatal("whole-pixel translation changed monotone Tiles mask bytes")
	}

	// Completely outside region: releases monotoneTiles cleanly back to pool with HasGeometry == false.
	outRect := image.Rect(1000, 1000, 1256, 1256)
	tlOut := NewTiles(cwLarge, outRect)
	if tlOut.HasGeometry() || tlOut.Touched() != 0 || tlOut.GeometryBytes() != 0 {
		t.Fatalf("out-of-bounds monotone Tiles unexpected state: hasGeom=%v touched=%d geom=%d",
			tlOut.HasGeometry(), tlOut.Touched(), tlOut.GeometryBytes())
	}
	tlOut.Discard()
}

func TestTilesMonotoneParallelZeroGrowthAndBudgetGuards(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	prev := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prev)

	// 1. Verify zero scratch growth and exact plan bytes across concurrent monotone workers.
	sh := makeShapeFromPolys(FillNonZero, buildMonotoneAreaPoly(2400, 8.25, 0.25, 230.5, false, 1.5))
	reg := image.Rect(0, 0, 640, 256) // 10x4 = 40 tiles
	clips := [][]Pt{{{X: 16, Y: 16}, {X: 620, Y: 24}, {X: 610, Y: 240}, {X: 12, Y: 232}}}
	tl := NewTilesClipped(sh, reg, clips)
	defer tl.Discard()
	if tl.grid != nil || tl.monotone == nil {
		t.Fatalf("expected monotone Tiles, got grid=%v monotone=%v", tl.grid != nil, tl.monotone != nil)
	}
	var mu sync.Mutex
	tracked := make(map[*scratch][]parFieldRecord)
	workerClaims := make(map[*scratch]int)
	var puts int
	var errs []string
	workerBar := newParSyncBarrier(4)
	defer workerBar.cancel()

	defer func() { testParScratchHook = nil }()
	testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, _ int32) {
		switch stage {
		case parStageAfterPrepare:
			mu.Lock()
			tracked[sc] = snapshotScratchFields(sc)
			mu.Unlock()
		case parStageBeforeTile:
			if isClip {
				return
			}
			mu.Lock()
			workerClaims[sc]++
			first := workerClaims[sc] == 1
			arrived := len(workerClaims)
			mu.Unlock()
			if first && arrived <= 4 {
				if !workerBar.await(10*time.Second, nil) {
					mu.Lock()
					errs = append(errs, "monotone worker barrier timed out")
					mu.Unlock()
				}
			}
		case parStageAfterTile, parStageBeforePut:
			mu.Lock()
			if base, ok := tracked[sc]; ok {
				cur := snapshotScratchFields(sc)
				for i := range base {
					if base[i] != cur[i] {
						errs = append(errs, "monotone worker mutated/grew field: "+base[i].name)
						break
					}
				}
			}
			mu.Unlock()
		case parStageAfterTrim:
			mu.Lock()
			if scratchCapBytes(sc) > TileSize*TileSize+(TileSize+2)*8 {
				errs = append(errs, "trimmed monotone scratch exceeded base budget")
			}
			puts++
			mu.Unlock()
		}
	}

	got, n := composeTilesMask(tl, reg)
	testParScratchHook = nil
	workerBar.cancel()
	if len(errs) > 0 {
		t.Fatalf("monotone parallel scratch errors: %v", errs)
	}
	if n < 20 || len(workerClaims) < 4 || puts != len(tracked) {
		t.Fatalf("monotone parallel invariant failed: n=%d workers=%d puts=%d tracked=%d",
			n, len(workerClaims), puts, len(tracked))
	}
	want := referenceClippedUnionMask(sh, reg, clips)
	if maxDiff, diffCnt := maxAlphaDiff(got, want); maxDiff != 0 || diffCnt != 0 {
		t.Fatalf("clipped parallel monotone mismatch: maxDiff=%d diffCnt=%d", maxDiff, diffCnt)
	}

	// 2. planMonotoneRowsWorkspace boundary & saturation guards.
	if p := planMonotoneRowsWorkspace(-1); p.bytes <= maxParWorkspaceBytes {
		t.Fatalf("negative maxEdges must saturate, got %d", p.bytes)
	}
	if p := planMonotoneRowsWorkspace(maxParWorkspaceBytes/8 + 1); p.bytes <= maxParWorkspaceBytes {
		t.Fatalf("oversized maxEdges must saturate, got %d", p.bytes)
	}
	if p := planMonotoneRowsWorkspace(maxParWorkspaceBytes / 100); p.bytes <= maxParWorkspaceBytes {
		t.Fatalf("byte-overflow maxEdges must saturate, got %d", p.bytes)
	}

	// 3. Huge clipPolys forces monotone Tiles back to serial cleanly.
	hugeClip := make([][]Pt, 1)
	hugeClip[0] = make([]Pt, 210_000)
	for i := range hugeClip[0] {
		ang := 2 * math.Pi * float64(i) / float64(len(hugeClip[0]))
		hugeClip[0][i] = Pt{320 + 100*math.Cos(ang), 128 + 100*math.Sin(ang)}
	}
	tlHugeClip := NewTilesClipped(sh, reg, hugeClip)
	if tlHugeClip.shouldParallelDraw(0, 3, 0, 9) {
		t.Fatal("huge clipPolys must keep monotone Tiles serial")
	}
	jobs2 := []tileJob{{i: 0, k: 0, c: 0}, {i: 1, k: 0, c: 1}}
	if w, _ := tlHugeClip.batchWorkerLimit(jobs2); w != 1 {
		t.Fatalf("huge clipPolys batchWorkerLimit = %d, want 1", w)
	}
	tlHugeClip.Discard()

	// 4. Mid-sized clipPolys throttles monotone parallel workers within 32 MiB and exercises
	// non-fastGlobal per-cell scanning plus maxEdges early-stop and > maxParTileBatch cold count.
	midClip := [][]Pt{hugeClip[0][:28_000]}
	wideReg := image.Rect(0, 0, 12*TileSize, 7*TileSize) // 84 tiles > maxParTileBatch=64
	wideSh := makeShapeFromPolys(FillNonZero, buildMonotoneAreaPoly(2400, 8.25, 0.3, 410.5, false, 1.5))
	tlMid := NewTilesClipped(wideSh, wideReg, midClip)
	if !tlMid.shouldParallelDraw(0, 6, 0, 11) {
		t.Fatal("mid clipPolys on 84-tile monotone shape should admit throttled parallel")
	}
	if ce := countMonotoneCellEdges(tlMid.monotone, 64, 320, TileSize, TileSize, 5); ce < 5 {
		t.Fatalf("countMonotoneCellEdges maxEdges cap = %d, want >= 5", ce)
	}
	// Warm 1 tile and draw only 1 cold tile -> shouldParallelDraw must be false.
	tlOne := NewTiles(wideSh, wideReg)
	if tlOne.shouldParallelDraw(5, 5, 1, 1) {
		t.Fatal("single cold tile must not enter parallel draw")
	}
	tlOne.Discard()
	tlMid.Discard()

	// 5. Dense single-tile monotone shape (300k pts in 1 column) triggers worker-limit <= 1 serial fallback.
	denseColPoly := make([]Pt, 0, 260_000)
	for i := range 259_998 {
		x := 8.0 + 48.0*float64(i)/259_997.0
		y := 32.0 + float64(i&1)*12.0
		denseColPoly = append(denseColPoly, Pt{X: x, Y: y})
	}
	denseColPoly = append(denseColPoly, Pt{X: 56.0, Y: 120.0}, Pt{X: 8.0, Y: 120.0})
	denseColSh := makeShapeFromPolys(FillNonZero, denseColPoly)
	denseColReg := image.Rect(0, 0, TileSize, 2*TileSize)
	tlDenseCol := NewTiles(denseColSh, denseColReg)
	if tlDenseCol.monotone == nil {
		t.Fatal("expected dense single-column area to classify as monotone")
	}
	if tlDenseCol.shouldParallelDraw(0, 1, 0, 0) {
		t.Fatal("260k-edge/tile monotone shape must fall back to serial")
	}
	if w, _ := tlDenseCol.batchWorkerLimit([]tileJob{{i: 0, k: 0, c: 0}, {i: 1, k: 1, c: 0}}); w != 1 {
		t.Fatalf("260k-edge/tile batchWorkerLimit = %d, want 1", w)
	}
	tlDenseCol.Discard()

	// 6. releaseMonotoneTiles pool retention boundary: cap (256) vs cap+1 (257) and nil safety.
	releaseMonotoneTiles(nil)
	makeMulti := func(nPolys int) *Shape {
		shM := &Shape{FillRule: FillNonZero}
		for i := range nPolys {
			x0 := float64(i) * 4.0
			shM.add(Pt{x0, 20}, Pt{x0 + 2, 10}, Pt{x0 + 2, 40}, Pt{x0, 40})
		}
		return shM
	}
	for _, nPolys := range []int{maxPooledMonotonePolys, maxPooledMonotonePolys + 1} {
		shM := makeMulti(nPolys)
		mt := buildMonotoneTiles(shM)
		if mt == nil || len(mt.polys) != nPolys || mt.bytes() <= 0 {
			t.Fatalf("nPolys=%d unexpected monotoneTiles: mt=%v", nPolys, mt)
		}
		releaseMonotoneTiles(mt)
		if mt.shape != nil || len(mt.polys) != 0 {
			t.Fatalf("nPolys=%d releaseMonotoneTiles left retained state", nPolys)
		}
		if nPolys > maxPooledMonotonePolys && cap(mt.polys) != 0 {
			t.Fatalf("nPolys=%d (> cap %d) should drop oversized polys slice", nPolys, maxPooledMonotonePolys)
		}
	}
	var nilMT *monotoneTiles
	if nilMT.bytes() != 0 {
		t.Fatal("nil monotoneTiles.bytes() != 0")
	}
}

func TestTilesMonotoneNegativeFallbacks(t *testing.T) {
	base := func() []Pt { return buildMonotoneAreaPoly(80, 10, 2.0, 100.0, false, 0.5) }
	r := image.Rect(0, 0, 256, 128)

	crossBase := base()
	crossBase[20].Y = 120.0
	foldX := base()
	foldX[20].X = foldX[18].X - 2.0
	nonFin := base()
	nonFin[10].Y = math.Inf(1)
	segA := buildMonotoneAreaPoly(40, 10, 2.0, 100.0, false, 0.5)
	segOverlap := buildMonotoneAreaPoly(40, 80, 2.0, 100.0, false, 0.5)
	segOpp := buildMonotoneAreaPoly(40, 120, 2.0, 100.0, true, 0.5)

	negatives := []struct {
		name  string
		shape *Shape
	}{
		{name: "empty_shape", shape: &Shape{FillRule: FillNonZero}},
		{name: "even_odd", shape: makeShapeFromPolys(FillEvenOdd, base())},
		{name: "below_min_pts", shape: makeShapeFromPolys(FillNonZero, buildMonotoneAreaPoly(minSimpleFillPts-1, 10, 2.0, 100.0, false, 0.5))},
		{name: "cross_baseline", shape: makeShapeFromPolys(FillNonZero, crossBase)},
		{name: "x_foldback", shape: makeShapeFromPolys(FillNonZero, foldX)},
		{name: "non_finite", shape: makeShapeFromPolys(FillNonZero, nonFin)},
		{name: "overlapping_contours", shape: makeShapeFromPolys(FillNonZero, segA, segOverlap)},
		{name: "opposing_sign_contours", shape: makeShapeFromPolys(FillNonZero, segA, segOpp)},
	}

	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			tl := NewTiles(tc.shape, r)
			defer tl.Discard()
			if tl.monotone != nil {
				t.Fatalf("%s unexpectedly entered monotone Tiles fast path", tc.name)
			}
			got, _ := composeTilesMask(tl, r)
			want := Coverage(tc.shape, r)
			if maxDiff, diffCnt := maxAlphaDiff(got, want); maxDiff != 0 || diffCnt != 0 {
				t.Fatalf("%s fallback diverged from Coverage: maxDiff=%d diffCnt=%d", tc.name, maxDiff, diffCnt)
			}
		})
	}
}
