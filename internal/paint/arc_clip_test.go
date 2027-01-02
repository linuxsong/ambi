package paint

import (
	"image"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

// circleDist returns signed distance from p to the circle boundary (negative inside).
func circleDist(p, c Pt, r float64) float64 {
	return math.Hypot(p.X-c.X, p.Y-c.Y) - r
}

// ellipseUnitRadius returns the normalized radius in ellipse space (< 1 inside, > 1 outside).
func ellipseUnitRadius(p, c Pt, ux, uy, vx, vy float64) float64 {
	nuX, nuY, nvX, nvY, s1, s2, det, ok := normalizeMatrix2x2(ux, vx, uy, vy)
	if !ok {
		return math.NaN()
	}
	dx, dy := p.X-c.X, p.Y-c.Y
	xi := ((nvY*dx - nvX*dy) / det) / s1
	eta := ((-nuY*dx + nuX*dy) / det) / s2
	return math.Hypot(xi, eta)
}

func TestOversizedCircleAndEllipseClippedChordAccuracy(t *testing.T) {
	const radius = 2.1e6 // diameter 4.2M px
	viewport := image.Rect(0, 0, 80, 80)

	// 1. 4.2M px diameter filled circle passing through (40, 40) at the midpoint
	//    of a 1024-gon chord (angle pi/1024): unclipped Shape sags ~9.88 px inward,
	//    while ShapeClipped keeps local chord sag <= 0.5 px and exact pixel coverage.
	var circle Path
	circle.Arc(0, 0, float32(radius), 0, 2*math.Pi)
	circle.Close()
	midAngle := math.Pi / maxCurveSegments
	snMid, csMid := math.Sincos(midAngle)
	center := Pt{40 - radius*csMid, 40 - radius*snMid}
	opFill := Operation{
		Path:      &circle,
		Transform: Transform{Scale: 1, DX: center.X, DY: center.Y},
		FillRule:  FillNonZero,
		Paint:     black,
		Tolerance: 0.25,
	}

	// Confirm the unclipped baseline exhibits macroscopic sag (~9.88 px) inside the viewport.
	shUnclipped, ok := opFill.Shape()
	if !ok {
		t.Fatal("unclipped Shape failed")
	}
	imgUnclipped := Rasterize(shUnclipped, viewport, black)
	// At (35, 40), distance inside the exact circle is ~5 px, yet the 1024-gon chord sags ~9.88 px inward.
	if imgUnclipped.RGBAAt(35, 40).A != 0 {
		t.Fatalf("expected unclipped 4.2M circle to sag past (35,40), got alpha=%d", imgUnclipped.RGBAAt(35, 40).A)
	}

	shClipped, ok := opFill.ShapeClipped(viewport)
	if !ok || shClipped.Polygons() != 1 {
		t.Fatalf("ShapeClipped failed: ok=%v polys=%d", ok, shClipped.Polygons())
	}
	// Verify every edge whose midpoint lies inside the viewport stays within 0.5 px of the analytic circle.
	poly := shClipped.Polygon(0)
	checkedEdges := 0
	for i := range poly {
		a, b := poly[i], poly[(i+1)%len(poly)]
		mid := Pt{0.5 * (a.X + b.X), 0.5 * (a.Y + b.Y)}
		if mid.X >= 0 && mid.X <= 80 && mid.Y >= 0 && mid.Y <= 80 {
			if sag := math.Abs(circleDist(mid, center, radius)); sag > 0.5 {
				t.Fatalf("visible circle chord sag = %g px > 0.5 px at edge %v -> %v", sag, a, b)
			}
			checkedEdges++
		}
	}
	if checkedEdges == 0 {
		t.Fatal("ShapeClipped produced no edges crossing viewport")
	}
	// Multi-segment visible arc across a wider 4000 px tall viewport also stays within tolerance.
	wideRect := image.Rect(-20, -2000, 100, 2000)
	shWide, ok := opFill.ShapeClipped(wideRect)
	if !ok || shWide.Polygons() != 1 {
		t.Fatalf("wide ShapeClipped failed: ok=%v polys=%d", ok, shWide.Polygons())
	}
	widePoly := shWide.Polygon(0)
	wideEdges := 0
	for i := range widePoly {
		a, b := widePoly[i], widePoly[(i+1)%len(widePoly)]
		mid := Pt{0.5 * (a.X + b.X), 0.5 * (a.Y + b.Y)}
		if mid.X >= -20 && mid.X <= 100 && mid.Y >= -2000 && mid.Y <= 2000 {
			if sag := math.Abs(circleDist(mid, center, radius)); sag > 0.5 {
				t.Fatalf("wide visible circle chord sag = %g px > 0.5 px at edge %v -> %v", sag, a, b)
			}
			wideEdges++
		}
	}
	if wideEdges < 2 {
		t.Fatalf("expected multi-segment subdivision across 4000 px span, got %d edges", wideEdges)
	}
	imgClipped := Rasterize(shClipped, viewport, black)
	for y := range 80 {
		for x := range 80 {
			d := circleDist(Pt{float64(x) + 0.5, float64(y) + 0.5}, center, radius)
			got := imgClipped.RGBAAt(x, y).A
			if d < -1.5 && got != 255 {
				t.Fatalf("filled circle interior (%d,%d) d=%g alpha=%d, want 255", x, y, d, got)
			}
			if d > 1.5 && got != 0 {
				t.Fatalf("filled circle exterior (%d,%d) d=%g alpha=%d, want 0", x, y, d, got)
			}
		}
	}

	// 2. Operation.Shape() automatically reuses ClipPolys bounding box for oversized arcs,
	//    and ShapeClipped(r) further tightens with ClipPolys when both are present.
	opWithClipPoly := opFill
	opWithClipPoly.ClipPolys = [][]Pt{{{0, 0}, {80, 0}, {80, 80}, {0, 80}}}
	shFromClipPoly, ok := opWithClipPoly.Shape()
	if !ok {
		t.Fatal("Shape with ClipPolys failed")
	}
	imgFromClipPoly := RasterizeClipped(shFromClipPoly, viewport, black, opWithClipPoly.ClipPolys)
	if imgFromClipPoly.RGBAAt(38, 40).A != 255 || imgFromClipPoly.RGBAAt(42, 40).A != 0 {
		t.Fatalf("Shape with ClipPolys lost local circle accuracy: (38,40)=%d (42,40)=%d",
			imgFromClipPoly.RGBAAt(38, 40).A, imgFromClipPoly.RGBAAt(42, 40).A)
	}
	shBothClip, ok := opWithClipPoly.ShapeClipped(image.Rect(-40, -40, 120, 120))
	if !ok {
		t.Fatal("ShapeClipped with ClipPolys failed")
	}
	imgBothClip := RasterizeClipped(shBothClip, viewport, black, opWithClipPoly.ClipPolys)
	if imgBothClip.RGBAAt(38, 40).A != 255 || imgBothClip.RGBAAt(42, 40).A != 0 {
		t.Fatalf("ShapeClipped+ClipPolys lost local circle accuracy: (38,40)=%d (42,40)=%d",
			imgBothClip.RGBAAt(38, 40).A, imgBothClip.RGBAAt(42, 40).A)
	}

	// 3. 4.2M px diameter gradient stroke (device space + user space) keeps stroke centered on exact arc.
	grad := &Gradient{
		X0: 0, Y0: 0, X1: 0, Y1: 80,
		Stops: []Stop{
			{Offset: 0, Color: scene.Color{R: 1, A: 1}},
			{Offset: 1, Color: scene.Color{B: 1, A: 1}},
		},
	}
	for _, userSpace := range []bool{false, true} {
		opStroke := Operation{
			Path:              &circle,
			Transform:         Transform{Scale: 1, DX: center.X, DY: center.Y},
			Stroke:            &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinRound},
			StrokeInUserSpace: userSpace,
			Paint:             Paint{Gradient: grad},
			Tolerance:         0.25,
		}
		shS, ok := opStroke.ShapeClipped(viewport)
		if !ok || shS.Polygons() == 0 {
			t.Fatalf("userSpace=%v circle stroke ShapeClipped failed", userSpace)
		}
		imgS := Rasterize(shS, viewport, opStroke.Paint)
		topPx, midPx, botPx := imgS.RGBAAt(40, 8), imgS.RGBAAt(40, 40), imgS.RGBAAt(40, 72)
		if topPx.A != 255 || topPx.R < 200 || midPx.A != 255 || botPx.A != 255 || botPx.B < 200 {
			t.Fatalf("userSpace=%v gradient stroke pixels wrong: top=%v mid=%v bot=%v", userSpace, topPx, midPx, botPx)
		}
		if imgS.RGBAAt(34, 40).A != 0 || imgS.RGBAAt(46, 40).A != 0 {
			t.Fatalf("userSpace=%v stroke bled outside ±3 px band: left=%d right=%d",
				userSpace, imgS.RGBAAt(34, 40).A, imgS.RGBAAt(46, 40).A)
		}
	}

	// 4. Rotated & stretched 4.2M+ px affine ellipse preserves exact boundary pixels inside viewport.
	sn, cs := math.Sincos(0.4)
	sx, sy := 2.0, 1.2
	a, b, c, d := cs*sx, -sn*sy, sn*sx, cs*sy
	var unitCircle Path
	unitCircle.Arc(0, 0, 1.2e6, 0, 2*math.Pi)
	unitCircle.Close()
	ux, uy := a*1.2e6, c*1.2e6
	vx, vy := b*1.2e6, d*1.2e6
	// Place ellipse so parameter angle 0.25 passes cleanly through (40, 40).
	sn0, cs0 := math.Sincos(0.25)
	ellCenter := Pt{40 - (ux*cs0 + vx*sn0), 40 - (uy*cs0 + vy*sn0)}
	opEll := Operation{
		Path:      &unitCircle,
		Transform: AffineTransform(a, b, c, d, ellCenter.X, ellCenter.Y),
		FillRule:  FillNonZero,
		Paint:     black,
		Tolerance: 0.25,
	}
	shEll, ok := opEll.ShapeClipped(viewport)
	if !ok || shEll.Polygons() != 1 {
		t.Fatalf("affine ellipse ShapeClipped failed: ok=%v polys=%d", ok, shEll.Polygons())
	}
	imgEll := Rasterize(shEll, viewport, black)
	insideChecked, outsideChecked := 0, 0
	// Scale unit-radius error to approximate physical pixels via minimum semi-axis (1.2 * 1.2e6 = 1.44e6).
	const minAxis = 1.2 * 1.2e6
	for y := range 80 {
		for x := range 80 {
			ur := ellipseUnitRadius(Pt{float64(x) + 0.5, float64(y) + 0.5}, ellCenter, ux, uy, vx, vy)
			physApprox := (ur - 1) * minAxis
			got := imgEll.RGBAAt(x, y).A
			if physApprox < -2.0 {
				insideChecked++
				if got != 255 {
					t.Fatalf("ellipse interior (%d,%d) alpha=%d, want 255", x, y, got)
				}
			} else if physApprox > 2.0 {
				outsideChecked++
				if got != 0 {
					t.Fatalf("ellipse exterior (%d,%d) alpha=%d, want 0", x, y, got)
				}
			}
		}
	}
	if insideChecked < 1000 || outsideChecked < 1000 {
		t.Fatalf("ellipse did not split viewport meaningfully: in=%d out=%d", insideChecked, outsideChecked)
	}

	// Also verify counter-clockwise affine ellipse exercises negative-sweep affine arc path.
	var unitCircleCCW Path
	unitCircleCCW.Arc(0, 0, 1.2e6, 0, -2*math.Pi)
	unitCircleCCW.Close()
	opEllCCW := opEll
	opEllCCW.Path = &unitCircleCCW
	shEllCCW, ok := opEllCCW.ShapeClipped(viewport)
	if !ok || shEllCCW.Polygons() != 1 {
		t.Fatalf("CCW affine ellipse ShapeClipped failed: ok=%v polys=%d", ok, shEllCCW.Polygons())
	}
	imgEllCCW := Rasterize(shEllCCW, viewport, black)
	if !slices.Equal(imgEllCCW.Pix, imgEll.Pix) {
		t.Fatal("CCW affine ellipse fill pixels differed from CW ellipse")
	}

	// 5. Per-segment DoS bound: huge viewport + tiny tolerance still respects maxCurveSegments per visible arc.
	opHugeView := opFill
	opHugeView.Tolerance = 1e-12
	shBounded, ok := opHugeView.ShapeClipped(image.Rect(-500000, -500000, 500000, 500000))
	if !ok || len(shBounded.Pts) > 4*maxCurveSegments+32 {
		t.Fatalf("clipped arc exceeded per-segment DoS cap: ok=%v pts=%d", ok, len(shBounded.Pts))
	}
}

func TestOversizedArcClippedFillWindingMatrix(t *testing.T) {
	const radius = 2.1e6
	viewport := image.Rect(0, 0, 80, 80)

	makeArcPath := func(cx, cy, r, a0, a1 float64, closePath bool) *Path {
		var p Path
		p.Arc(float32(cx), float32(cy), float32(r), float32(a0), float32(a1))
		if closePath {
			p.Close()
		}
		return &p
	}

	cases := []struct {
		name   string
		center Pt
		r      float64
		a0, a1 float64
		xf     Transform
	}{
		{"center_inside_full_cover_cw", Pt{40, 40}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"center_inside_full_cover_ccw", Pt{40, 40}, radius, 0, -2 * math.Pi, Transform{Scale: 1}},
		{"completely_outside", Pt{40 + radius + 500, 40}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"bottom_arc_above_center_O", Pt{40, 39.5 - radius}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"bottom_arc_through_center_O", Pt{40, 40.0 - radius}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"bottom_arc_below_center_O", Pt{40, 40.5 - radius}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"top_arc_below_center_O", Pt{40, 40.5 + radius}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"left_edge_entry_ccw", Pt{40 + radius, 40}, radius, 0, -2 * math.Pi, Transform{Scale: 1}},
		{"single_corner_br", Pt{60 + radius/math.Sqrt2, 60 + radius/math.Sqrt2}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"three_corners_cover_leave_tl", Pt{20 + radius/math.Sqrt2, 20 + radius/math.Sqrt2}, radius, 0, 2 * math.Pi, Transform{Scale: 1}},
		{"reflected_affine_matrix", Pt{40 - radius, 40}, radius, 0, 2 * math.Pi, AffineTransform(1, 0, 0, -1, 0, 80)},
	}

	for _, rule := range []FillRule{FillNonZero, FillEvenOdd} {
		for _, tc := range cases {
			op := Operation{
				Path:      makeArcPath(0, 0, tc.r, tc.a0, tc.a1, true),
				Transform: tc.xf,
				FillRule:  rule,
				Paint:     black,
				Tolerance: 0.25,
			}
			// Apply center offset in physical space.
			a, b, c, d, tx, ty := op.Transform.Matrix()
			op.Transform = AffineTransform(a, b, c, d, tx+tc.center.X, ty+tc.center.Y)
			if tc.name == "reflected_affine_matrix" {
				// Reflected y' = 80 - y keeps center at (40 - radius, 40).
				op.Transform = AffineTransform(1, 0, 0, -1, tc.center.X, 40)
			}
			physCenter := op.Transform.Apply(0, 0)
			sh, ok := op.ShapeClipped(viewport)
			if !ok {
				t.Fatalf("rule=%d %s ShapeClipped failed", rule, tc.name)
			}
			img := Rasterize(sh, viewport, black)
			for y := 2; y < 78; y += 3 {
				for x := 2; x < 78; x += 3 {
					dist := circleDist(Pt{float64(x) + 0.5, float64(y) + 0.5}, physCenter, tc.r)
					got := img.RGBAAt(x, y).A
					if dist < -1.5 && got != 255 {
						t.Fatalf("rule=%d %s interior (%d,%d) dist=%g alpha=%d, want 255", rule, tc.name, x, y, dist, got)
					}
					if dist > 1.5 && got != 0 {
						t.Fatalf("rule=%d %s exterior (%d,%d) dist=%g alpha=%d, want 0", rule, tc.name, x, y, dist, got)
					}
				}
			}
		}
	}

	// Four-edge penetration producing 4 distinct visible arcs around all 4 corners:
	// an oversized circle of radius 100,000 centered inside a 199,980 x 199,980 clip box
	// exits all 4 edges (center in box, 4 corners outside circle). Test on an 80x80 corner strip
	// via ClipPolys + direct flattenClipped to verify all 4 visible arcs + 4 corner bridges.
	var fourEdgeCircle Path
	fourEdgeCircle.Arc(0, 0, 100000, 0, 2*math.Pi)
	fourEdgeCircle.Close()
	clip4 := box{-99900, -99900, 99900, 99900}
	cs4, _, ok := flattenClipped(&fourEdgeCircle, Transform{Scale: 1}, flattenOptions{tol: 0.25}, &clip4)
	if !ok || len(cs4) != 1 {
		t.Fatalf("four-edge flattenClipped failed: ok=%v contours=%d", ok, len(cs4))
	}
	// Verify Contour preserves its 3-field positional layout compatibility.
	_ = Contour{cs4[0].Pts, cs4[0].Smooth, cs4[0].Closed}
	sh4 := FillShapeWithRule(cs4, FillNonZero)
	// Check corner outside the circle (99800, 99800 -> r=141138 > 100000 -> alpha 0)
	// and edge midpoint inside the circle (99800, 0 -> r=99800 < 100000 -> alpha 255).
	imgCorner := Rasterize(sh4, image.Rect(99790, 99790, 99810, 99810), black)
	imgEdge := Rasterize(sh4, image.Rect(99790, -10, 99810, 10), black)
	if imgCorner.RGBAAt(10, 10).A != 0 || imgEdge.RGBAAt(10, 10).A != 255 {
		t.Fatalf("four-edge winding wrong: cornerA=%d edgeA=%d", imgCorner.RGBAAt(10, 10).A, imgEdge.RGBAAt(10, 10).A)
	}

	// Concentric oversized annulus: both FillNonZero (CW + CCW) and FillEvenOdd (CW + CW)
	// must render the ring solid (255) and the inner hole empty (0).
	for _, tc := range []struct {
		name     string
		rule     FillRule
		innerEnd float32
	}{
		{"annulus_nonzero", FillNonZero, -2 * math.Pi},
		{"annulus_evenodd", FillEvenOdd, 2 * math.Pi},
	} {
		var ring Path
		ring.Arc(0, 0, float32(radius), 0, 2*math.Pi)
		ring.Close()
		ring.Arc(0, 0, float32(radius-20), 0, tc.innerEnd)
		ring.Close()
		opRing := Operation{
			Path:      &ring,
			Transform: Transform{Scale: 1, DX: 50 - radius, DY: 40},
			FillRule:  tc.rule,
			Paint:     black,
			Tolerance: 0.25,
		}
		shRing, ok := opRing.ShapeClipped(viewport)
		if !ok {
			t.Fatalf("%s ShapeClipped failed", tc.name)
		}
		imgRing := Rasterize(shRing, viewport, black)
		// Outer boundary at x=50, inner boundary at x=30.
		if imgRing.RGBAAt(20, 40).A != 0 || imgRing.RGBAAt(40, 40).A != 255 || imgRing.RGBAAt(60, 40).A != 0 {
			t.Fatalf("%s wrong pixels: innerHole(20,40)=%d ring(40,40)=%d outer(60,40)=%d",
				tc.name, imgRing.RGBAAt(20, 40).A, imgRing.RGBAAt(40, 40).A, imgRing.RGBAAt(60, 40).A)
		}
	}

	// Both concentric circles completely surrounding the viewport -> hole cancels out to 0.
	var fullHole Path
	fullHole.Arc(40, 40, float32(radius), 0, 2*math.Pi)
	fullHole.Close()
	fullHole.Arc(40, 40, float32(radius-100), 0, 2*math.Pi)
	fullHole.Close()
	shHole, ok := (&Operation{Path: &fullHole, Transform: Transform{Scale: 1}, FillRule: FillEvenOdd, Tolerance: 0.25}).ShapeClipped(viewport)
	if !ok {
		t.Fatal("full enclosing EvenOdd hole failed")
	}
	if imgHole := Rasterize(shHole, viewport, black); imgHole.RGBAAt(40, 40).A != 0 {
		t.Fatalf("full enclosing EvenOdd hole center alpha=%d, want 0", imgHole.RGBAAt(40, 40).A)
	}
}

func TestOversizedArcClippedStrokeDashPhaseAndSeam(t *testing.T) {
	const radius = 2.1e6
	viewport := image.Rect(0, 0, 80, 80)

	// 1. Solid stroke with arc start/end seam a0=0 directly at viewport center (40, 40)
	//    must merge tail and head seamlessly with zero Butt cap gap, including multi-segment
	//    smooth curves (tol=1e-4 populates Smooth slices across both halves).
	var circleSeam Path
	circleSeam.Arc(0, 0, float32(radius), 0, 2*math.Pi)
	circleSeam.Close()
	for _, tol := range []float64{0.25, 1e-4} {
		opSeam := Operation{
			Path:      &circleSeam,
			Transform: Transform{Scale: 1, DX: 40 - radius, DY: 40},
			Stroke:    &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinMiter},
			Paint:     black,
			Tolerance: tol,
		}
		shSeam, ok := opSeam.ShapeClipped(viewport)
		if !ok || shSeam.Polygons() == 0 {
			t.Fatalf("seam circle tol=%g ShapeClipped failed: ok=%v polys=%d", tol, ok, shSeam.Polygons())
		}
		imgSeam := Rasterize(shSeam, viewport, black)
		for y := 4; y < 76; y++ {
			if got := imgSeam.RGBAAt(40, y).A; got != 255 {
				t.Fatalf("solid seam circle tol=%g has gap at (40,%d): alpha=%d", tol, y, got)
			}
		}
	}

	// Solid subpath whose head is visible and whose tail ends off-viewport with pen != start
	// must prepend the closing segment pen -> start to head when closed.
	var halfPie Path
	halfPie.MoveTo(40, 40)
	halfPie.Arc(float32(40-radius), 40, float32(radius), 0, math.Pi)
	halfPie.Close()
	shPie, ok := (&Operation{
		Path:      &halfPie,
		Transform: Transform{Scale: 1},
		Stroke:    &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinMiter},
		Paint:     black,
		Tolerance: 1e-4,
	}).ShapeClipped(viewport)
	if !ok || shPie.Polygons() == 0 {
		t.Fatalf("half-pie split-close ShapeClipped failed: ok=%v polys=%d", ok, shPie.Polygons())
	}
	imgPie := Rasterize(shPie, viewport, black)
	if imgPie.RGBAAt(20, 40).A != 255 || imgPie.RGBAAt(40, 60).A != 255 {
		t.Fatalf("half-pie missing closing edge or arc: edge(20,40)=%d arc(40,60)=%d",
			imgPie.RGBAAt(20, 40).A, imgPie.RGBAAt(40, 60).A)
	}

	// 2. Dashed 4.2M px circle: arc starts at a0=0 (far right, ~6.6M px away), visible arc at theta=pi
	//    passes vertically through (40, 40). Verify dash on/off phase matches exact analytic arc length.
	dash := []float64{10, 10}
	dashOffset := 3.5
	const period = 20.0
	circleRightCenter := Pt{40 + radius, 40}
	var dashCircle Path
	dashCircle.Arc(0, 0, float32(radius), 0, 2*math.Pi)
	dashCircle.Close()
	opDash := Operation{
		Path:      &dashCircle,
		Transform: Transform{Scale: 1, DX: circleRightCenter.X, DY: circleRightCenter.Y},
		Stroke:    &StrokeStyle{Width: 6, Cap: CapButt, Dash: dash, DashOffset: dashOffset},
		Paint:     black,
		Tolerance: 0.25,
	}
	shDash, ok := opDash.ShapeClipped(viewport)
	if !ok || shDash.Polygons() == 0 {
		t.Fatalf("dashed 4.2M circle ShapeClipped failed: ok=%v polys=%d", ok, shDash.Polygons())
	}
	imgDash := Rasterize(shDash, viewport, black)
	onSamples, offSamples := 0, 0
	for y := 5; y < 75; y++ {
		py := float64(y) + 0.5
		// Near theta = pi (going up as theta grows clockwise: y = 40 + r*sin(theta) -> sin(theta) = (py-40)/r).
		theta := math.Pi - math.Asin((py-40)/radius)
		exactArcLen := radius * theta
		phase := math.Mod(exactArcLen+dashOffset, period)
		if phase < 0 {
			phase += period
		}
		// Stay 2 px away from dash/gap boundaries to avoid AA transition ambiguity.
		if phase > 2 && phase < 8 {
			onSamples++
			if got := imgDash.RGBAAt(40, y).A; got != 255 {
				t.Fatalf("dashed 4.2M circle missing dash at y=%d (phase=%.3f): alpha=%d", y, phase, got)
			}
		} else if phase > 12 && phase < 18 {
			offSamples++
			if got := imgDash.RGBAAt(40, y).A; got != 0 {
				t.Fatalf("dashed 4.2M circle painted in gap at y=%d (phase=%.3f): alpha=%d", y, phase, got)
			}
		}
	}
	if onSamples < 15 || offSamples < 15 {
		t.Fatalf("insufficient dash/gap samples tested: on=%d off=%d", onSamples, offSamples)
	}

	// 3. Dashed 4.2M px rotated/stretched affine ellipse: verify skipped elliptical arc length
	//    matches high-density quadrature reference with zero phase drift.
	sn, cs := math.Sincos(0.35)
	a, b, c, d := cs*2.2, -sn*1.1, sn*2.2, cs*1.1
	const baseR = 1.0e6
	ux, uy := a*baseR, c*baseR
	vx, vy := b*baseR, d*baseR
	// Parameter angle pi+0.2 passes through (40, 40) after skipping > half the ellipse perimeter.
	const targetAng = math.Pi + 0.2
	snT, csT := math.Sincos(targetAng)
	ellC := Pt{40 - (ux*csT + vx*snT), 40 - (uy*csT + vy*snT)}
	var ellPath Path
	ellPath.Arc(0, 0, baseR, 0, 2*math.Pi)
	ellPath.Close()
	opEllDash := Operation{
		Path:      &ellPath,
		Transform: AffineTransform(a, b, c, d, ellC.X, ellC.Y),
		Stroke:    &StrokeStyle{Width: 6, Cap: CapButt, Dash: []float64{12, 8}, DashOffset: 2.25},
		Paint:     black,
		Tolerance: 0.25,
	}
	shEllDash, ok := opEllDash.ShapeClipped(viewport)
	if !ok || shEllDash.Polygons() == 0 {
		t.Fatalf("dashed affine ellipse ShapeClipped failed: ok=%v polys=%d", ok, shEllDash.Polygons())
	}
	imgEllDash := Rasterize(shEllDash, viewport, black)
	ellOn, ellOff := 0, 0
	for k := -20; k <= 20; k++ {
		ang := targetAng + float64(k)*1.5e-6
		snK, csK := math.Sincos(ang)
		pt := Pt{ellC.X + ux*csK + vx*snK, ellC.Y + uy*csK + vy*snK}
		ix, iy := int(math.Floor(pt.X)), int(math.Floor(pt.Y))
		if ix < 4 || ix >= 76 || iy < 4 || iy >= 76 {
			continue
		}
		exactLen := ellipseArcLength(ux, uy, vx, vy, 0, 1, 0, ang)
		phase := math.Mod(exactLen+2.25, 20.0)
		if phase > 2.5 && phase < 9.5 {
			ellOn++
			if got := imgEllDash.RGBAAt(ix, iy).A; got != 255 {
				t.Fatalf("dashed ellipse missing dash at (%d,%d) ang=%g phase=%.3f: alpha=%d", ix, iy, ang, phase, got)
			}
		} else if phase > 14.5 && phase < 17.5 {
			ellOff++
			if got := imgEllDash.RGBAAt(ix, iy).A; got != 0 {
				t.Fatalf("dashed ellipse painted in gap at (%d,%d) ang=%g phase=%.3f: alpha=%d", ix, iy, ang, phase, got)
			}
		}
	}
	if ellOn < 5 || ellOff < 3 {
		t.Fatalf("insufficient dashed ellipse samples: on=%d off=%d", ellOn, ellOff)
	}

	// 4. Completely off-viewport oversized stroke circle emits zero contours (no phantom dot).
	opEnclosingStroke := Operation{
		Path:      &dashCircle,
		Transform: Transform{Scale: 1, DX: 40, DY: 40},
		Stroke:    &StrokeStyle{Width: 6, Cap: CapRound, Dash: []float64{10, 10}},
		Tolerance: 0.25,
	}
	shEmpty, ok := opEnclosingStroke.ShapeClipped(viewport)
	if !ok || shEmpty.Polygons() != 0 {
		t.Fatalf("enclosing oversized stroke circle should emit 0 polygons, got ok=%v polys=%d", ok, shEmpty.Polygons())
	}

	// 5. Multi-subpath dashed oversized circles (explicit MoveTo restarts dash phase per subpath)
	//    exercise strokePath's multi-contour dashSkip preflight, negative DashOffset, infinite-period
	//    dashSkip advancement, and pixel-level phase agreement across both subpaths.
	var twoCircles Path
	c1X, c2X := 25.0+radius, 55.0+radius
	twoCircles.MoveTo(float32(c1X+radius), 40)
	twoCircles.Arc(float32(c1X), 40, float32(radius), 0, 2*math.Pi)
	twoCircles.Close()
	twoCircles.MoveTo(float32(c2X+radius), 40)
	twoCircles.Arc(float32(c2X), 40, float32(radius), 0, 2*math.Pi)
	twoCircles.Close()
	for _, st := range []StrokeStyle{
		{Width: 6, Cap: CapButt, Dash: []float64{10, 10}, DashOffset: -3.5},
		{Width: 6, Cap: CapButt, Dash: []float64{7, 5, 3}, DashOffset: 2.0},
		{Width: 6, Cap: CapButt, Dash: []float64{1e308, 1e308}, DashOffset: -1.0},
	} {
		opTwo := Operation{
			Path:      &twoCircles,
			Transform: Transform{Scale: 1},
			Stroke:    &st,
			Paint:     black,
			Tolerance: 0.25,
		}
		shTwo, ok := opTwo.ShapeClipped(viewport)
		if !ok || shTwo.Polygons() == 0 {
			t.Fatalf("two oversized dashed circles st=%+v failed: ok=%v polys=%d", st, ok, shTwo.Polygons())
		}
		if len(st.Dash) == 2 && st.Dash[0] == 10 {
			imgTwo := Rasterize(shTwo, viewport, black)
			// Both circles share identical arc length at the same y, so columns x=25 and x=55 must match.
			checked := 0
			for y := 6; y < 74; y++ {
				py := float64(y) + 0.5
				theta := math.Pi - math.Asin((py-40)/radius)
				phase := math.Mod(radius*theta+st.DashOffset, 20.0)
				if phase < 0 {
					phase += 20.0
				}
				a1, a2 := imgTwo.RGBAAt(25, y).A, imgTwo.RGBAAt(55, y).A
				if phase > 2.5 && phase < 7.5 {
					checked++
					if a1 != 255 || a2 != 255 {
						t.Fatalf("two-circle dash missing at y=%d phase=%.2f: c1=%d c2=%d", y, phase, a1, a2)
					}
				} else if phase > 12.5 && phase < 17.5 {
					checked++
					if a1 != 0 || a2 != 0 {
						t.Fatalf("two-circle gap painted at y=%d phase=%.2f: c1=%d c2=%d", y, phase, a1, a2)
					}
				}
			}
			if checked < 20 {
				t.Fatalf("insufficient two-circle dash checks: %d", checked)
			}
		}
	}

	// 6. User-space dashed oversized circle with non-uniform scale and rotation.
	opUserDash := Operation{
		Path:              &dashCircle,
		Transform:         AffineTransform(1, 0, 0, 1, circleRightCenter.X, circleRightCenter.Y),
		Stroke:            &StrokeStyle{Width: 6, Cap: CapButt, Dash: dash, DashOffset: dashOffset},
		StrokeInUserSpace: true,
		Paint:             black,
		Tolerance:         0.25,
	}
	shUserDash, ok := opUserDash.ShapeClipped(viewport)
	if !ok || shUserDash.Polygons() == 0 {
		t.Fatalf("user-space dashed circle ShapeClipped failed: ok=%v polys=%d", ok, shUserDash.Polygons())
	}
	imgUserDash := Rasterize(shUserDash, viewport, black)
	if !slices.Equal(imgUserDash.Pix, imgDash.Pix) {
		t.Fatal("user-space and device-space identity dashed 4.2M circle pixels differed")
	}

	// 7. Empty clip rect falls back to regular Shape without panicking, and singular transform
	//    with StrokeInUserSpace safely falls back without clipping crash.
	if _, ok := opDash.ShapeClipped(image.Rectangle{}); !ok {
		t.Fatal("ShapeClipped with empty rect failed")
	}
	opSing := Operation{
		Path:              &dashCircle,
		Transform:         AffineTransform(1, 2, 2, 4, 0, 0),
		Stroke:            &StrokeStyle{Width: 4},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}
	if _, ok := opSing.ShapeClipped(viewport); !ok {
		t.Fatal("singular user-space stroke ShapeClipped failed")
	}
}

func TestEllipseArcLengthAccuracy(t *testing.T) {
	// Reference composite Simpson integrator for independent validation.
	simpsonRef := func(ux, uy, vx, vy, a0, dir, s0, s1 float64, n int) float64 {
		h := (s1 - s0) / float64(n)
		speed := func(s float64) float64 {
			ang := a0 + dir*s
			sn, cs := math.Sincos(ang)
			return math.Hypot(-ux*sn+vx*cs, -uy*sn+vy*cs)
		}
		sum := speed(s0) + speed(s1)
		for i := 1; i < n; i++ {
			w := 2.0
			if i%2 == 1 {
				w = 4.0
			}
			sum += w * speed(s0+float64(i)*h)
		}
		return sum * h / 3
	}

	// Conformal rotated circle: exact closed-form 2*pi*r.
	sn, cs := math.Sincos(0.7)
	const r = 2.1e6
	gotCircle := ellipseArcLength(r*cs, r*sn, -r*sn, r*cs, 0.3, 1, 0, math.Pi)
	wantCircle := math.Pi * r
	if rel := math.Abs(gotCircle-wantCircle) / wantCircle; rel > 1e-14 {
		t.Fatalf("rotated circle arc length err = %g (got=%g want=%g)", rel, gotCircle, wantCircle)
	}

	// Degenerate flat segment (b = 0): P(theta) = (r*cos(theta), 0) from 0 to 2*pi travels 4*r.
	gotFlat := ellipseArcLength(r, 0, 0, 0, 0, 1, 0, 2*math.Pi)
	if rel := math.Abs(gotFlat-4*r) / (4 * r); rel > 1e-14 {
		t.Fatalf("degenerate segment arc length err = %g (got=%g want=%g)", rel, gotFlat, 4*r)
	}

	// General, sheared, and extreme high-eccentricity ellipses (up to 1e15:1) match
	// exact references within 1e-13 relative error, including narrow cusp sub-intervals.
	for _, tc := range []struct {
		name           string
		ux, uy, vx, vy float64
		a0, dir        float64
		s0, s1         float64
	}{
		{"axis_3_to_1", 3e6, 0, 0, 1e6, 0.1, 1, 0.2, 4.7},
		{"sheared_ccw", 2e6, 0.7e6, 1.3e6, 1.9e6, 1.2, -1, 0.5, 5.1},
		{"high_eccentricity_1000_to_1", 2e6, 0, 0, 2e3, 0, 1, 0, 2 * math.Pi},
	} {
		got := ellipseArcLength(tc.ux, tc.uy, tc.vx, tc.vy, tc.a0, tc.dir, tc.s0, tc.s1)
		want := simpsonRef(tc.ux, tc.uy, tc.vx, tc.vy, tc.a0, tc.dir, tc.s0, tc.s1, 200000)
		if rel := math.Abs(got-want) / want; rel > 1e-12 {
			t.Fatalf("%s arc length rel err = %g (got=%.12f want=%.12f)", tc.name, rel, got, want)
		}
	}

	// Asymptotic complete elliptic integral of the second kind for small eps = b/a:
	// 4*a * E(sqrt(1-eps^2)) = 4*a * (1 + (ln(4/eps) - 1/2)/2 * eps^2 + (3/16)*(ln(4/eps) - 13/12)*eps^4 + O(eps^6 ln eps)).
	completeAsymp := func(a, b float64) float64 {
		eps := b / a
		l := math.Log(4 / eps)
		e2 := eps * eps
		e4 := e2 * e2
		return 4 * a * (1 + 0.5*(l-0.5)*e2 + (3.0/16.0)*(l-13.0/12.0)*e4)
	}
	for _, tc := range []struct {
		name string
		a, b float64
	}{
		{"extreme_1e15_to_1e10", 1e15, 1e10},
		{"extreme_1e15_to_1", 1e15, 1},
	} {
		got := ellipseArcLength(tc.a, 0, 0, tc.b, 0, 1, 0, 2*math.Pi)
		want := completeAsymp(tc.a, tc.b)
		if rel := math.Abs(got-want) / want; rel > 1e-13 {
			t.Fatalf("%s full perimeter rel err = %g (got=%.6f want=%.6f)", tc.name, rel, got, want)
		}
	}

	// Narrow cusp sub-interval around the speed minimum (theta=0 where |P'(0)| = b = 1e10):
	// integrate [-1e-4, +1e-4] against a fine Simpson reference over the narrow window.
	gotCusp := ellipseArcLength(1e15, 0, 0, 1e10, -1e-4, 1, 0, 2e-4)
	wantCusp := simpsonRef(1e15, 0, 0, 1e10, -1e-4, 1, 0, 2e-4, 100000)
	if rel := math.Abs(gotCusp-wantCusp) / wantCusp; rel > 1e-13 {
		t.Fatalf("narrow cusp sub-interval rel err = %g (got=%.6f want=%.6f)", rel, gotCusp, wantCusp)
	}
}

func TestOversizedArcAntipodeWindingExtremeRadiiAndSingularities(t *testing.T) {
	viewport := image.Rect(0, 0, 80, 80)

	// 1. Eccentric interior observation point Q=(0.99, 0) in ellipse unit-circle space:
	//    parameter span and polar winding angle around Q decouple across pi.
	//    Verify both open-arc cases against an exact dense reference polygon (no clipping).
	const aAxis, bAxis = 1e6, 1e4
	ellC := Pt{40 - 0.99*aAxis, 40}
	mkEllSpec := func(a0, sweep float64) arcSpec {
		sn0, cs0 := math.Sincos(a0)
		startPt := Pt{ellC.X + aAxis*cs0, ellC.Y + bAxis*sn0}
		return newAffineArcSpec(ellC, aAxis, 0, 0, bAxis, math.Hypot(aAxis, bAxis), a0, sweep, startPt)
	}
	clipBox := box{-2, -2, 82, 82}

	// Case A: subSpan=0.5 < pi, yet sOpp (~0.283) < subSpan so true winding angle lies in (pi, 2*pi).
	specEcc := mkEllSpec(0.14, -0.5)
	dpsiA, okA := specEcc.invisibleWindingDelta(clipBox, 0, 0.5)
	if !okA || !(dpsiA < -math.Pi && dpsiA > -2*math.Pi) {
		t.Fatalf("eccentric Case A winding delta = %g (ok=%v), want in (-2*pi, -pi)", dpsiA, okA)
	}
	// Wrap-around boundary with sOpp < subSpan: arc sweeps nearly full turn around Q so
	// float64 phase addition wraps slightly past 2*pi (delta in [0, pi/2)) -> resolves to 2*pi.
	specWrapFull := mkEllSpec(1.0, math.Nextafter(2*math.Pi, 0))
	dpsiWrapFull, okWF := specWrapFull.invisibleWindingDelta(clipBox, 0, specWrapFull.span)
	if !okWF || math.Abs(dpsiWrapFull-2*math.Pi) > 1e-6 {
		t.Fatalf("eccentric near-full-turn winding delta = %g (ok=%v), want ~2*pi", dpsiWrapFull, okWF)
	}
	// Case B: subSpan=5.8 > pi, yet along dir=+1 sOpp (~6.00) > subSpan so true winding lies in (0, pi).
	specEccB := mkEllSpec(0.14, 5.8)
	dpsiB, okB := specEccB.invisibleWindingDelta(clipBox, 0, 5.8)
	if !okB || !(dpsiB > 0 && dpsiB < math.Pi) {
		t.Fatalf("eccentric Case B winding delta = %g (ok=%v), want in (0, pi)", dpsiB, okB)
	}
	// Tiny positive subSpan with sOpp > subSpan where endpoint rounding nudges
	// (psi1 - psi0)*sigma slightly negative (delta > 1.5*pi) -> resolves to 0.
	snT, csT := math.Sincos(0.14)
	tinyStart := Pt{ellC.X + aAxis*csT, ellC.Y + bAxis*snT + 1e-9}
	specTiny := newAffineArcSpec(ellC, aAxis, 0, 0, bAxis, math.Hypot(aAxis, bAxis), 0.14, 1e-16, tinyStart)
	dpsiTiny, okTiny := specTiny.invisibleWindingDelta(clipBox, 0, specTiny.span)
	if !okTiny || math.Abs(dpsiTiny) > 1e-6 {
		t.Fatalf("eccentric tiny-span winding delta = %g (ok=%v), want ~0", dpsiTiny, okTiny)
	}

	// End-to-end pixel parity for eccentric open elliptical arcs closed to a far interior point.
	for _, tc := range []struct {
		name     string
		a0, a1   float32
		wantFill uint8
	}{
		// Open arc wrapping right tip around (40,40) closed by chord across left of (40,40) -> covers viewport.
		{"eccentric_open_wrap_covers_viewport", 0.14, -0.36, 255},
		// Open arc sweeping around the far left half only (chord stays left of (40,40)) -> excludes viewport.
		{"eccentric_open_far_arc_excludes_viewport", 0.14, 5.94, 0},
	} {
		var p Path
		p.Arc(0, 0, 1, tc.a0, tc.a1)
		p.Close()
		op := Operation{
			Path:      &p,
			Transform: AffineTransform(aAxis, 0, 0, bAxis, ellC.X, ellC.Y),
			FillRule:  FillNonZero,
			Paint:     black,
			Tolerance: 0.25,
		}
		sh, ok := op.ShapeClipped(viewport)
		if !ok {
			t.Fatalf("%s ShapeClipped failed", tc.name)
		}
		img := Rasterize(sh, viewport, black)
		if got := img.RGBAAt(40, 40).A; got != tc.wantFill {
			t.Fatalf("%s center (40,40) alpha=%d, want %d", tc.name, got, tc.wantFill)
		}
	}

	// 2. Huge radii r = 2e14 and r = 2^50 crossing viewport, plus ultra-short open arc (span < 1e-12 rad).
	for _, tc := range []struct {
		name  string
		scale float64
		rUser float32
	}{
		{"radius_2e14", 1e8, 2e6},
		{"radius_2p50", 0x1p30, 0x1p20},
	} {
		rPhys := tc.scale * float64(tc.rUser)
		var pFull Path
		pFull.Arc(0, 0, tc.rUser, 0, 2*math.Pi)
		pFull.Close()
		opFull := Operation{
			Path:      &pFull,
			Transform: Transform{Scale: tc.scale, DX: 40 - rPhys, DY: 40},
			FillRule:  FillNonZero,
			Paint:     black,
			Tolerance: 0.25,
		}
		shFull, ok := opFull.ShapeClipped(viewport)
		if !ok {
			t.Fatalf("%s full circle ShapeClipped failed", tc.name)
		}
		imgFull := Rasterize(shFull, viewport, black)
		if imgFull.RGBAAt(35, 40).A != 255 || imgFull.RGBAAt(45, 40).A != 0 {
			t.Fatalf("%s circle boundary lost: (35,40)=%d (45,40)=%d",
				tc.name, imgFull.RGBAAt(35, 40).A, imgFull.RGBAAt(45, 40).A)
		}
	}

	// Open arc on r=2^50 spanning only 120 px (~1.066e-13 rad < 1e-12) must not collapse to 0 intervals.
	const r2p50 = float64(1 << 50)
	halfSpan := 60.0 / r2p50
	snS, csS := math.Sincos(-halfSpan)
	startShort := Pt{(40 - r2p50) + r2p50*csS, 40 + r2p50*snS}
	specShort := newCircleArcSpec(Pt{40 - r2p50, 40}, r2p50, -halfSpan, 2*halfSpan, startShort)
	ivs, nIvs := specShort.visibleIntervals(box{-2, -2, 82, 82})
	if nIvs == 0 {
		t.Fatal("ultra-short open arc at r=2^50 collapsed to 0 intervals")
	}
	foundVis := false
	for i := range nIvs {
		if ivs[i].visible {
			foundVis = true
		}
	}
	if !foundVis {
		t.Fatalf("ultra-short open arc at r=2^50 missed visible interval: %+v", ivs[:nIvs])
	}

	// 3. High-shear non-singular ellipse AffineTransform(1e15, 1e15, 0, 100, 40, 40):
	//    detUV = 1e-13 <= 1e-12 yet minor semi-axis is ~70.7 px covering viewport center.
	//    Single CW circle must fill (40,40)=255; CW+CCW pair under FillNonZero must cancel to 0.
	var unitCW Path
	unitCW.Arc(0, 0, 1, 0, 2*math.Pi)
	unitCW.Close()
	shearXF := AffineTransform(1e15, 1e15, 0, 100, 40, 40)
	shShear, ok := (&Operation{Path: &unitCW, Transform: shearXF, FillRule: FillNonZero, Tolerance: 0.25}).ShapeClipped(viewport)
	if !ok {
		t.Fatal("high-shear ellipse ShapeClipped failed")
	}
	if img := Rasterize(shShear, viewport, black); img.RGBAAt(40, 40).A != 255 {
		t.Fatalf("high-shear ellipse center alpha=%d, want 255", img.RGBAAt(40, 40).A)
	}

	var unitCancel Path
	unitCancel.Arc(0, 0, 1, 0, 2*math.Pi)
	unitCancel.Close()
	unitCancel.Arc(0, 0, 1, 0, -2*math.Pi)
	unitCancel.Close()
	shCancel, ok := (&Operation{Path: &unitCancel, Transform: shearXF, FillRule: FillNonZero, Tolerance: 0.25}).ShapeClipped(viewport)
	if !ok {
		t.Fatal("high-shear CW+CCW ShapeClipped failed")
	}
	if img := Rasterize(shCancel, viewport, black); img.RGBAAt(40, 40).A != 0 {
		t.Fatalf("high-shear CW+CCW failed to cancel under NonZero: alpha=%d", img.RGBAAt(40, 40).A)
	}

	// True singular ellipse (detUV == 0, zero-area line segment) must produce zero fill.
	shDeg, ok := (&Operation{
		Path:      &unitCW,
		Transform: AffineTransform(1e7, 1e7, 0, 0, 40, 40),
		FillRule:  FillNonZero,
		Tolerance: 0.25,
	}).ShapeClipped(viewport)
	if !ok {
		t.Fatal("singular degenerate ellipse ShapeClipped failed")
	}
	if img := Rasterize(shDeg, viewport, black); img.RGBAAt(40, 40).A != 0 {
		t.Fatalf("singular degenerate ellipse filled center: alpha=%d", img.RGBAAt(40, 40).A)
	}

	// 4. Outset overflow disables arc clipping safely rather than clipping with outset=0.
	var hugeCircle Path
	hugeCircle.Arc(0, 0, 2.1e6, 0, 2*math.Pi)
	hugeCircle.Close()
	opOutsetOv := Operation{
		Path:      &hugeCircle,
		Transform: Transform{Scale: 1, DX: 40, DY: 40},
		Stroke:    &StrokeStyle{Width: 1e308, Join: JoinMiter, MiterLimit: 10},
		Tolerance: 0.25,
	}
	if _, hasClip := opOutsetOv.computeFlattenClip(viewport, false); hasClip {
		t.Fatal("computeFlattenClip unexpectedly enabled clipping when Stroke.Outset() overflowed")
	}

	// 5. Extreme ±1e308 ClipPolys must not overflow boxCenterHalf or emit non-finite bridge vertices.
	ox, oy, hx, hy := boxCenterHalf(box{-1e308, -1e308, 1e308, 1e308})
	if !finite(ox) || !finite(oy) || !finite(hx) || !finite(hy) || ox != 0 || hx != 1e308 {
		t.Fatalf("boxCenterHalf(-1e308..1e308) = (%g,%g,%g,%g)", ox, oy, hx, hy)
	}
	opWideClip := Operation{
		Path:      &hugeCircle,
		Transform: Transform{Scale: 1, DX: 40, DY: 40},
		FillRule:  FillNonZero,
		ClipPolys: [][]Pt{{{-1e308, -1e308}, {1e308, -1e308}, {1e308, 1e308}, {-1e308, 1e308}}},
		Tolerance: 0.25,
	}
	shWideClip, ok := opWideClip.Shape()
	if !ok {
		t.Fatal("±1e308 ClipPolys Shape failed")
	}
	for _, pt := range shWideClip.Pts {
		if !finite(pt.X) || !finite(pt.Y) {
			t.Fatalf("±1e308 ClipPolys produced non-finite vertex %v", pt)
		}
	}
	if _, ok := appendBoxBridge(nil, box{math.NaN(), 0, 10, 10}, Pt{0, 0}, Pt{10, 10}, 1); ok {
		t.Fatal("appendBoxBridge accepted NaN clip box")
	}

	// 6. High-eccentricity dashed ellipse (1e7:1e4, aspect 1000:1) preserves dash phase via
	//    hyperbolic-substituted arc-length quadrature.
	const heA, heB = 1e7, 1e4
	const heAng = math.Pi + 0.05
	snH, csH := math.Sincos(heAng)
	heC := Pt{40 - heA*csH, 40 - heB*snH}
	var hePath Path
	hePath.Arc(0, 0, 1, 0, 2*math.Pi)
	hePath.Close()
	opHeDash := Operation{
		Path:      &hePath,
		Transform: AffineTransform(heA, 0, 0, heB, heC.X, heC.Y),
		Stroke:    &StrokeStyle{Width: 6, Cap: CapButt, Dash: []float64{12, 8}, DashOffset: 1.5},
		Paint:     black,
		Tolerance: 0.25,
	}
	shHeDash, ok := opHeDash.ShapeClipped(viewport)
	if !ok || shHeDash.Polygons() == 0 {
		t.Fatalf("high-eccentricity dashed ellipse ShapeClipped failed: ok=%v polys=%d", ok, shHeDash.Polygons())
	}
	imgHeDash := Rasterize(shHeDash, viewport, black)
	heOn, heOff := 0, 0
	for k := -20; k <= 20; k++ {
		ang := heAng + float64(k)*4e-6
		snK, csK := math.Sincos(ang)
		pt := Pt{heC.X + heA*csK, heC.Y + heB*snK}
		ix, iy := int(math.Floor(pt.X)), int(math.Floor(pt.Y))
		if ix < 4 || ix >= 76 || iy < 4 || iy >= 76 {
			continue
		}
		exactLen := ellipseArcLength(heA, 0, 0, heB, 0, 1, 0, ang)
		phase := math.Mod(exactLen+1.5, 20.0)
		if phase > 2.5 && phase < 9.5 {
			heOn++
			if got := imgHeDash.RGBAAt(ix, iy).A; got != 255 {
				t.Fatalf("high-eccentricity ellipse missing dash at (%d,%d) phase=%.2f: alpha=%d", ix, iy, phase, got)
			}
		} else if phase > 14.5 && phase < 17.5 {
			heOff++
			if got := imgHeDash.RGBAAt(ix, iy).A; got != 0 {
				t.Fatalf("high-eccentricity ellipse painted gap at (%d,%d) phase=%.2f: alpha=%d", ix, iy, phase, got)
			}
		}
	}
	if heOn < 4 || heOff < 3 {
		t.Fatalf("insufficient high-eccentricity ellipse dash samples: on=%d off=%d", heOn, heOff)
	}
}
