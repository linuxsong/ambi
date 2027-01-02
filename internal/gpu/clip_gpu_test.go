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

func TestRenderClipMaskIntersectionsC2(t *testing.T) {
	c := newTestContext(t)
	W, K := rgba(white), rgba(black)

	t.Run("repeatedMaskIsIdempotent", func(t *testing.T) {
		var single, double scene.Scene
		single.Reset(64, 64, black)
		single.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 48, H: 48}, scene.UniformRadii(16))
		single.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: white})
		single.PopClip()
		double.Reset(64, 64, black)
		double.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 48, H: 48}, scene.UniformRadii(16))
		double.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 48, H: 48}, scene.UniformRadii(16))
		double.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: white})
		double.PopClip()
		double.PopClip()
		img1 := render(t, c, &single, nil)
		img2 := render(t, c, &double, nil)
		if len(c.clipMasks) != 2 {
			t.Fatalf("double clip uploaded %d masks, want 2", len(c.clipMasks))
		}
		if p, a, b := firstDifference(img1, img2); p != nil {
			t.Fatalf("pixel %v single=%v double=%v: m != m^2 at the edge must not happen", p, a, b)
		}
	})

	t.Run("separatedContoursLeakNothing", func(t *testing.T) {
		// Two 20x20 r=10 circles 0.506 px apart (at least 0.25 px, see
		// TestRenderClipMaskSubpixelGapBound): pixel (20,20) is inside the
		// common scissor and within the anti-aliased band of both, but no
		// point is in both, so it stays black.
		var sc scene.Scene
		sc.Reset(48, 48, black)
		sc.PushRoundedClip(scene.Rect{X: 3.25, Y: 3.25, W: 20, H: 20}, scene.UniformRadii(10))
		sc.PushRoundedClip(scene.Rect{X: 17.75, Y: 17.75, W: 20, H: 20}, scene.UniformRadii(10))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 48, H: 48}, Fill: white})
		sc.PopClip()
		sc.PopClip()
		img := render(t, c, &sc, nil)
		for y := 18; y <= 22; y++ {
			for x := 18; x <= 22; x++ {
				if got := img.RGBAAt(x, y); got != K {
					t.Fatalf("pixel (%d,%d) = %v, want black", x, y, got)
				}
			}
		}
	})

	t.Run("tangentTwoContours", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.PushRoundedClip(scene.Rect{X: 12, Y: 12, W: 40, H: 40}, scene.UniformRadii(20))
		sc.PushRoundedClip(scene.Rect{X: 12, Y: 22, W: 40, H: 20}, scene.UniformRadii(10))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: white})
		sc.PopClip()
		sc.PopClip()
		img := render(t, c, &sc, nil)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{32, 32}: W, {16, 32}: W, {48, 32}: W,
			{32, 16}: K, {13, 23}: K, {10, 32}: K,
		})
		// On the inner cap's edge (d = -0.08), inside the outer circle.
		if got := img.RGBAAt(15, 24).R; got < 120 || got > 160 {
			t.Fatalf("tangent pixel (15,24) R=%d, want anti-aliased gray in [120, 160]", got)
		}
	})

	t.Run("threeMasksAcrossExplicitLayer", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(96, 96, black)
		sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 80, H: 80}, scene.UniformRadii(20))
		sc.PushInsetClip(scene.Rect{X: 12, Y: 12, W: 72, H: 72}, [4]float32{0, 28, 0, 0}, [4]float32{4, 4, 4, 4})
		sc.PushLayer(plainLayer(scene.Rect{X: 10, Y: 10, W: 76, H: 76}, 1))
		sc.PushRoundedClip(scene.Rect{X: 16, Y: 16, W: 64, H: 64}, [4]float32{0, 0, 24, 16})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 96, H: 96}, Fill: white})
		sc.PopClip()
		sc.PopLayer()
		sc.PopClip()
		sc.PopClip()
		img := render(t, c, &sc, nil)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{48, 48}: W,
			{14, 14}: K, // outer TL r=20
			{80, 16}: K, // inset TR
			{78, 78}: K, // layer clip BR r=24
			{18, 78}: K, // layer clip BL r=16
		})
	})
}

// TestRenderClipMaskSubpixelGapBound pins how much an empty intersection of
// two disjoint rounded-rectangle masks without insets (exact distances) can
// leak (ADR-057 §4.2). A tap's ramp is
// positive within 0.125 px outside a contour, so with a gap g no tap is
// positive for both masks once g >= 0.25 px. Below that, the taps positive
// for both lie in a strip 0.25-g px wide, each worth at most 0.5-2g, and no
// three rotated-grid taps fit in such a strip: coverage <= (0.25-g).
func TestRenderClipMaskSubpixelGapBound(t *testing.T) {
	c := newTestContext(t)
	leak := func(r, g, angle, phase float64) float64 {
		th := angle * math.Pi / 180
		cx, cy := 24+phase+0.03, 24+phase/2+0.07
		d := r + g/2
		var sc scene.Scene
		sc.Reset(48, 48, black)
		for _, sign := range []float64{-1, 1} {
			x, y := cx+sign*d*math.Cos(th)-r, cy+sign*d*math.Sin(th)-r
			sc.PushRoundedClip(scene.Rect{X: float32(x), Y: float32(y), W: float32(2 * r), H: float32(2 * r)}, scene.UniformRadii(float32(r)))
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 48, H: 48}, Fill: white})
		sc.PopClip()
		sc.PopClip()
		img := render(t, c, &sc, nil)
		worst := 0
		for i := 0; i < len(img.Pix); i += 4 {
			worst = max(worst, int(img.Pix[i]))
		}
		return float64(worst) / 255
	}
	peak := 0.0
	for _, g := range []float64{0, 0.1, 0.2, 0.25, 0.3} {
		for _, r := range []float64{2, 10, 200} {
			for angle := 0.0; angle < 90; angle += 15 {
				for _, phase := range []float64{0, 0.25, 0.5, 0.75} {
					got := leak(r, g, angle, phase)
					if bound := max(0.25-g, 0); got > bound+1.0/255 {
						t.Fatalf("gap %.2f r %.0f angle %.0f phase %.2f: leak %.3f, bound %.3f", g, r, angle, phase, got, bound)
					}
					if g == 0 {
						peak = max(peak, got)
					}
				}
			}
		}
	}
	// The bound is nearly reached: the strip can hold two taps.
	if peak < 0.15 {
		t.Fatalf("largest leak at gap 0 = %.3f: the sweep misses the worst case", peak)
	}
	// The review's case: r=10 circles about 0.153 px apart leak about 0.05.
	var sc scene.Scene
	sc.Reset(48, 48, black)
	sc.PushRoundedClip(scene.Rect{X: 3, Y: 3.25, W: 20, H: 20}, scene.UniformRadii(10))
	sc.PushRoundedClip(scene.Rect{X: 17.25, Y: 17.5, W: 20, H: 20}, scene.UniformRadii(10))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 48, H: 48}, Fill: white})
	sc.PopClip()
	sc.PopClip()
	got := float64(render(t, c, &sc, nil).RGBAAt(20, 20).R) / 255
	t.Logf("largest leak at gap 0: %.3f; review case at (20,20): %.3f", peak, got)
	if got <= 0 || got > 0.25-0.153 {
		t.Fatalf("pixel (20,20) = %.3f, want a leak within (0, %.3f]", got, 0.25-0.153)
	}
}

// firstDifference returns the first pixel where a and b differ.
func firstDifference(a, b *image.RGBA) (*image.Point, color.RGBA, color.RGBA) {
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x++ {
			if pa, pb := a.RGBAAt(x, y), b.RGBAAt(x, y); pa != pb {
				return &image.Point{X: x, Y: y}, pa, pb
			}
		}
	}
	return nil, color.RGBA{}, color.RGBA{}
}

func TestRenderC2EdgeSweepGrayStep(t *testing.T) {
	c := newTestContext(t)
	// Pixel (4,4), center (4.5,4.5). Clip 1's right edge at x=4.60 gives
	// 0.60 coverage; clip 2's bottom edge sweeps y = 4.5+t for t = 0.500 to
	// 0.490. Coverage must fall smoothly, without a step where the second
	// contour starts to matter.
	steps := make([]uint8, 11)
	maxStep := 0
	for k := range 11 {
		tVal := 0.500 - float64(k)*0.001
		var sc scene.Scene
		sc.Reset(16, 16, scene.Color{})
		sc.PushRoundedClip(scene.Rect{X: 2.5, Y: 2.5, W: 2.10, H: 4.0}, scene.UniformRadii(0.5))
		sc.PushRoundedClip(scene.Rect{X: 3.5, Y: 3.5, W: 3.0, H: float32(1.0 + tVal)}, [4]float32{0.65, 0, 0, 0})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 1, H: 1}, Fill: white})
		sc.PopClip()
		sc.PopClip()
		steps[k] = render(t, c, &sc, nil).RGBAAt(4, 4).R
		if k > 0 {
			maxStep = max(maxStep, int(steps[k-1])-int(steps[k]), int(steps[k])-int(steps[k-1]))
		}
	}
	if math.Abs(float64(steps[0])-153) > 1 || steps[10] < 148 || steps[10] > 153 {
		t.Fatalf("sweep = %v, want 153 falling smoothly to about 150", steps)
	}
	for k := 1; k < len(steps); k++ {
		if steps[k] > steps[k-1] {
			t.Fatalf("coverage rose at step %d: %v", k, steps)
		}
	}
	if maxStep > 3 {
		t.Fatalf("largest step %d in %v, want <= 3", maxStep, steps)
	}
}

func TestRenderC2EdgeSweepMonotonic(t *testing.T) {
	c := newTestContext(t)
	// Clip 1's right edge at x=4.63 covers pixel (4,4) by 0.63; clip 2's
	// bottom edge tightens from y=5 to y=4. Coverage never rises above 0.63
	// and never increases.
	bottoms := []float64{5.000, 4.999, 4.990, 4.900, 4.876, 4.874, 4.800, 4.626, 4.624, 4.500, 4.376, 4.374, 4.126, 4.124, 4.000}
	steps := make([]uint8, len(bottoms))
	for k, bot := range bottoms {
		var sc scene.Scene
		sc.Reset(16, 16, scene.Color{})
		sc.PushRoundedClip(scene.Rect{X: 2.0, Y: 2.0, W: 2.63, H: 12.0}, scene.UniformRadii(0.5))
		sc.PushRoundedClip(scene.Rect{X: 2.0, Y: 2.0, W: 12.0, H: float32(bot - 2.0)}, scene.UniformRadii(0.5))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 1, H: 1}, Fill: white})
		sc.PopClip()
		sc.PopClip()
		steps[k] = render(t, c, &sc, nil).RGBAAt(4, 4).R
		if k > 0 && steps[k] > steps[k-1] {
			t.Fatalf("coverage rose while tightening: %v", steps[:k+1])
		}
	}
	if math.Abs(float64(steps[0])-161) > 1 || math.Abs(float64(steps[1])-161) > 1 || steps[len(steps)-1] != 0 {
		t.Fatalf("sweep = %v, want 161, 161, ..., 0", steps)
	}
}

func TestRenderRewindAppendGPUValid(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 48, H: 48}, [4]float32{16, 0, 0, 0})
	mark := sc.Mark()
	sc.PopClip()
	sc.PushRoundedClip(scene.Rect{X: 20, Y: 20, W: 24, H: 24}, scene.UniformRadii(8))
	sc.Rewind(mark)
	sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 48, H: 48}, [4]float32{0, 0, 16, 0})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 8, W: 48, H: 48}, Fill: white})
	sc.PopClip()
	sc.PopClip()
	img := render(t, c, &sc, nil)
	if len(c.clipMasks) != 2 || c.clipMasks[0].meta[0] != -1 || c.clipMasks[1].meta[0] != 0 {
		t.Fatalf("mask table after Rewind = %+v", c.clipMasks)
	}
	W, K := rgba(white), rgba(black)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{32, 32}: W, {12, 32}: W, {50, 14}: W, {14, 50}: W,
		{10, 10}: K, // A's TL
		{53, 53}: K, // C's BR
	})
}

func TestRenderLayerRewind(t *testing.T) {
	c := newTestContext(t)
	W, K := rgba(white), rgba(black)
	// A popped layer reopens on Rewind.
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.PushLayer(plainLayer(scene.Rect{W: 64, H: 64}, 1))
	m := sc.Mark()
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 8, H: 8}, Fill: white})
	sc.PopLayer()
	sc.Rewind(m)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 28, H: 28}, Fill: white})
	sc.PopLayer()
	expect(t, render(t, c, &sc, nil), 0, map[[2]int]color.RGBA{{32, 32}: W, {24, 24}: W, {8, 8}: K})

	// Rewind inside a layer cuts a merged quad command back.
	sc.Reset(64, 64, black)
	sc.PushLayer(plainLayer(scene.Rect{W: 64, H: 64}, 1))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 12, H: 12}, Fill: white})
	m = sc.Mark()
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 40, Y: 40, W: 12, H: 12}, Fill: white})
	sc.PopLayer()
	sc.Rewind(m)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 12, H: 12}, Fill: white})
	sc.PopLayer()
	expect(t, render(t, c, &sc, nil), 0, map[[2]int]color.RGBA{{8, 8}: W, {24, 24}: W, {44, 44}: K})
}

// levelClip is the rounded clip of nesting level i in the depth tests: each
// level shifts and rounds a different corner, so every level, including the
// ones past each segment boundary, shapes the result.
func levelClip(i int) (scene.Rect, [4]float32) {
	r := scene.Rect{X: float32(i % 5), Y: float32(i % 7), W: 240 - float32(i%5) - float32(i%3), H: 240 - float32(i%7) - float32(i%4)}
	var radii [4]float32
	radii[i%4] = float32(6 + 5*(i%13))
	return r, radii
}

// roundedSide classifies pixel center p against the rounded rectangle r:
// 1 inside by at least margin, -1 outside by at least margin, else 0.
func roundedSide(px, py float64, r scene.Rect, radii [4]float32, margin float64) int {
	n := scene.NormalizeRadii(r, radii)
	x0, y0 := float64(r.X), float64(r.Y)
	x1, y1 := x0+float64(r.W), y0+float64(r.H)
	sx, sy := max(x0-px, px-x1), max(y0-py, py-y1)
	d := math.Hypot(max(sx, 0), max(sy, 0)) + min(max(sx, sy), 0)
	centers := [4][2]float64{{x0 + float64(n[0]), y0 + float64(n[0])}, {x1 - float64(n[1]), y0 + float64(n[1])}, {x1 - float64(n[2]), y1 - float64(n[2])}, {x0 + float64(n[3]), y1 - float64(n[3])}}
	for i, c := range centers {
		in := (i == 0 || i == 3) && px < c[0] || (i == 1 || i == 2) && px > c[0]
		in = in && (i <= 1 && py < c[1] || i >= 2 && py > c[1])
		if n[i] > 0 && in {
			d = max(d, math.Hypot(px-c[0], py-c[1])-float64(n[i]))
		}
	}
	switch {
	case d <= -margin:
		return 1
	case d >= margin:
		return -1
	}
	return 0
}

// TestRenderClipDepthBoundaries renders MaxClipMaskDepth nested clips and one
// more, and twice that and one more, checking every pixel away from the
// anti-aliased edges against the intersection of all levels.
func TestRenderClipDepthBoundaries(t *testing.T) {
	c := newTestContext(t)
	for _, depth := range []int{scene.MaxClipMaskDepth, scene.MaxClipMaskDepth + 1, 2 * scene.MaxClipMaskDepth, 2*scene.MaxClipMaskDepth + 1} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			var sc scene.Scene
			sc.Reset(240, 240, black)
			for i := range depth {
				sc.PushRoundedClip(levelClip(i))
			}
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 240, H: 240}, Fill: white})
			for range depth {
				sc.PopClip()
			}
			before := c.Stats()
			img := render(t, c, &sc, nil)
			passes := c.Stats().LayerPasses - before.LayerPasses
			if want := uint64((depth - 1) / scene.MaxClipMaskDepth); passes != want {
				t.Fatalf("layer passes = %d, want %d", passes, want)
			}
			checked, cut := 0, 0
			for y := range 240 {
				for x := range 240 {
					side := 1
					for i := range depth {
						r, radii := levelClip(i)
						side = min(side, roundedSide(float64(x)+0.5, float64(y)+0.5, r, radii, 1))
					}
					if side == 0 {
						continue
					}
					want := rgba(black)
					if side > 0 {
						want = rgba(white)
					} else {
						cut++
					}
					if got := img.RGBAAt(x, y); got != want {
						t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
					}
					checked++
				}
			}
			if checked < 50000 || cut < 1000 {
				t.Fatalf("checked %d pixels, %d cut: geometry too weak", checked, cut)
			}
		})
	}
}

// TestRenderSegmentEdgeDifference documents the accepted difference past
// MaxClipMaskDepth (ADR-057 §4.2): inside a segment layer overlapping
// primitives blend first and the outer chain's anti-aliased coverage m
// applies once, giving the exact geometric m where per-primitive masking
// gives 1-(1-m)^2. Interior pixels do not change.
func TestRenderSegmentEdgeDifference(t *testing.T) {
	c := newTestContext(t)
	build := func(depth, quads int) *scene.Scene {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.PushRoundedClip(scene.Rect{W: 64, H: 64}, [4]float32{20, 0, 0, 0})
		for range depth - 1 {
			sc.PushRoundedClip(scene.Rect{W: 64, H: 64}, [4]float32{0, 0, 4, 0})
		}
		for range quads {
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: white})
		}
		for range depth {
			sc.PopClip()
		}
		return &sc
	}
	edge := func(depth, quads int) (uint8, uint8) {
		img := render(t, c, build(depth, quads), nil)
		return img.RGBAAt(7, 4).R, img.RGBAAt(32, 32).R
	}
	m, inside := edge(1, 1)
	if m < 30 || m > 225 || inside != 255 {
		t.Fatalf("single quad: edge %d interior %d", m, inside)
	}
	cover := float64(m) / 255
	cap32, inside32 := edge(scene.MaxClipMaskDepth, 2)
	cap33, inside33 := edge(scene.MaxClipMaskDepth+1, 2)
	if want := 255 * (1 - (1-cover)*(1-cover)); math.Abs(float64(cap32)-want) > 2 {
		t.Fatalf("depth %d edge = %d, want per-primitive %.1f", scene.MaxClipMaskDepth, cap32, want)
	}
	if math.Abs(float64(cap33)-float64(m)) > 1 {
		t.Fatalf("depth %d edge = %d, want the group's exact coverage %d", scene.MaxClipMaskDepth+1, cap33, m)
	}
	if inside32 != 255 || inside33 != 255 {
		t.Fatalf("interiors %d, %d, want 255", inside32, inside33)
	}
}

// TestRenderSegmentFullTarget checks that a segment layer covers a whole
// 8192-pixel-wide or -tall target, last column or row included.
func TestRenderSegmentFullTarget(t *testing.T) {
	c := newTestContext(t)
	W, K := rgba(white), rgba(black)
	for _, size := range [][2]int{{maxLayerTexture, 16}, {16, maxLayerTexture}} {
		w, h := size[0], size[1]
		var sc scene.Scene
		sc.Reset(w, h, black)
		for range scene.MaxClipMaskDepth + 1 {
			sc.PushRoundedClip(scene.Rect{W: float32(w), H: float32(h)}, [4]float32{4, 0, 0, 0})
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: float32(w), H: float32(h)}, Fill: white})
		for range scene.MaxClipMaskDepth + 1 {
			sc.PopClip()
		}
		before := c.Stats()
		img := render(t, c, &sc, nil)
		if c.Stats().LayerPasses-before.LayerPasses != 1 {
			t.Fatalf("%dx%d: no segment layer", w, h)
		}
		expect(t, img, 0, map[[2]int]color.RGBA{
			{0, 0}: K, {w / 2, h / 2}: W, {w - 1, h - 1}: W,
			{w - 2, h / 2}: W, {w - 1, h / 2}: W, // last two columns
			{w / 2, h - 2}: W, {w / 2, h - 1}: W, // last two rows
			{8, h - 1}: W, {w - 1, 8}: W,
		})
	}
}

// TestRenderCopyFromWrapUnderCurrentChain copies a clip on the left and a
// MaxClipMaskDepth-deep chain on the right under a rounded clip: the segment
// layer the second needs is composited under the current chain, so the
// right content shows.
func TestRenderCopyFromWrapUnderCurrentChain(t *testing.T) {
	c := newTestContext(t)
	var src scene.Scene
	src.Reset(200, 100, black)
	from := src.Pos()
	src.PushRoundedClip(scene.Rect{X: 10, Y: 10, W: 40, H: 40}, scene.UniformRadii(4))
	src.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 40, H: 40}, Fill: red})
	src.PopClip()
	for range scene.MaxClipMaskDepth {
		src.PushRoundedClip(scene.Rect{X: 110, Y: 10, W: 40, H: 40}, scene.UniformRadii(4))
	}
	src.AddQuad(scene.Quad{Bounds: scene.Rect{X: 110, Y: 10, W: 40, H: 40}, Fill: green})
	for range scene.MaxClipMaskDepth {
		src.PopClip()
	}
	to := src.Pos()
	var dst scene.Scene
	dst.Reset(200, 100, black)
	dst.PushRoundedClip(scene.Rect{W: 200, H: 100}, scene.UniformRadii(8))
	dst.CopyFrom(&src, from, to, 0, 0, 1)
	dst.PopClip()
	if len(dst.Layers) != 1 {
		t.Fatalf("layers = %d, want the wrapping segment", len(dst.Layers))
	}
	expect(t, render(t, c, &dst, nil), 0, map[[2]int]color.RGBA{
		{30, 30}: rgba(red), {130, 30}: rgba(green), {10, 10}: rgba(black), {110, 10}: rgba(black), {80, 30}: rgba(black),
	})
}

// TestRenderAlternatingTargetsAndClips renders, on one Context, frames with
// different clips into targets of the two surface formats in turn, growing
// the mask table in between; each frame matches the same frame rendered
// alone on a fresh Context.
func TestRenderAlternatingTargetsAndClips(t *testing.T) {
	frames := []func() *scene.Scene{
		func() *scene.Scene { // a few masks
			var sc scene.Scene
			sc.Reset(96, 96, black)
			sc.PushRoundedClip(scene.Rect{X: 4, Y: 4, W: 88, H: 88}, [4]float32{30, 0, 0, 0})
			sc.PushLayer(plainLayer(scene.Rect{X: 8, Y: 8, W: 80, H: 80}, 0.8))
			sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 80, H: 80}, [4]float32{0, 0, 24, 0})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 96, H: 96}, Fill: white})
			sc.PopClip()
			sc.PopLayer()
			sc.PopClip()
			return &sc
		},
		func() *scene.Scene { // more masks than one table row, and a segment
			var sc scene.Scene
			sc.Reset(96, 96, black)
			for i := range clipMasksPerRow + 4 {
				x := float32(i % 8 * 12)
				y := float32(i / 8 % 8 * 12)
				sc.PushRoundedClip(scene.Rect{X: x, Y: y, W: 12, H: 12}, scene.UniformRadii(5))
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: y, W: 12, H: 12}, Fill: green})
				sc.PopClip()
			}
			for i := range scene.MaxClipMaskDepth + 1 {
				sc.PushRoundedClip(scene.Rect{X: 20, Y: 20, W: 56, H: 56}, [4]float32{float32(4 + i%5), 0, 18, 0})
			}
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 96, H: 96}, Fill: red})
			for range scene.MaxClipMaskDepth + 1 {
				sc.PopClip()
			}
			return &sc
		},
	}
	formats := []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm}
	want := make([]*image.RGBA, len(frames))
	for i, f := range frames {
		fresh := newTestContext(t)
		img, err := fresh.renderImage(f(), nil, formats[i])
		if err != nil {
			t.Fatal(err)
		}
		want[i] = img
	}
	c := newTestContext(t)
	for round := range 3 {
		for i, f := range frames {
			// Each target takes the other format in odd rounds.
			format := formats[(i+round)%2]
			got, err := c.renderImage(f(), nil, format)
			if err != nil {
				t.Fatal(err)
			}
			if p, a, b := firstDifference(got, want[i]); p != nil {
				t.Fatalf("round %d frame %d format %v: pixel %v = %v, alone %v", round, i, format, p, a, b)
			}
		}
	}
	if s := c.activeSlot(); s.maskTexHeight < 2 {
		t.Fatalf("mask table height %d: the frames did not grow it", s.maskTexHeight)
	}
}

// TestRenderSegmentKeepsGlyphInk draws a glyph whose ink reaches four font
// sizes from its origin inside a segment layer.
func TestRenderSegmentKeepsGlyphInk(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	f.solid(1, 64, 64, 255)
	W := rgba(white)
	for _, depth := range []int{scene.MaxClipMaskDepth, scene.MaxClipMaskDepth + 1} {
		var sc scene.Scene
		sc.Reset(64, 64, black)
		for range depth {
			sc.PushRoundedClip(scene.Rect{W: 64, H: 64}, scene.UniformRadii(4))
		}
		sc.AddGlyph(scene.Glyph{Key: key(1), Y: 64, Color: white}) // size 16, ink [0,64)²
		for range depth {
			sc.PopClip()
		}
		expect(t, render(t, c, &sc, f), 0, map[[2]int]color.RGBA{
			{45, 16}: W, {32, 32}: W, {2, 40}: W, {61, 20}: W, {40, 61}: W, {20, 2}: W,
		})
	}
}

// TestRenderCopyFromSegmentAlpha checks that a drag preview (CopyTranslated
// with alpha) of content past MaxClipMaskDepth blends like the same content
// in one chain: alpha passes through the segment layers to each primitive.
func TestRenderCopyFromSegmentAlpha(t *testing.T) {
	c := newTestContext(t)
	build := func(dstDepth, srcDepth int) *scene.Scene {
		var sc scene.Scene
		sc.Reset(128, 64, black)
		from := sc.Pos()
		for range srcDepth {
			sc.PushRoundedClip(scene.Rect{W: 48, H: 48}, scene.UniformRadii(4))
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 30, H: 30}, Fill: red})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 14, Y: 14, W: 30, H: 30}, Fill: green})
		for range srcDepth {
			sc.PopClip()
		}
		to := sc.Pos()
		// The preview is clipped by the current chain too; its BR corner
		// cuts the copy.
		for range dstDepth {
			sc.PushRoundedClip(scene.Rect{W: 104, H: 40}, [4]float32{0, 0, 12, 0})
		}
		sc.CopyTranslated(from, to, 64, 0, 0.5)
		for range dstDepth {
			sc.PopClip()
		}
		return &sc
	}
	want := map[[2]int]color.RGBA{
		{88, 24}:  {64, 128, 0, 255}, // overlap: half green over half red
		{72, 8}:   {128, 0, 0, 255},  // red only
		{100, 20}: {0, 128, 0, 255},  // green only
		{100, 38}: {0, 0, 0, 255},    // cut by the current BR r=12
		{24, 24}:  {0, 255, 0, 255},  // the original
	}
	for _, tc := range []struct{ dst, src int }{{1, 1}, {1, scene.MaxClipMaskDepth + 1}, {20, 15}} {
		sc := build(tc.dst, tc.src)
		if tc.src > scene.MaxClipMaskDepth || tc.dst+tc.src > scene.MaxClipMaskDepth {
			if len(sc.Layers) == 0 {
				t.Fatalf("dst %d src %d: no segment layer", tc.dst, tc.src)
			}
		}
		img := render(t, c, sc, nil)
		for p, w := range want {
			if got := img.RGBAAt(p[0], p[1]); !near(got, w, 1) {
				t.Errorf("dst %d src %d: pixel %v = %v, want %v", tc.dst, tc.src, p, got, w)
			}
		}
	}
}

// TestRenderClipSkipPixelsUnchanged renders a scene exercising every
// instance kind, transforms, layers and segments with the per-draw chain
// reduction on and off: the pixels must be identical.
func TestRenderClipSkipPixelsUnchanged(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	f.solid(1, 6, 9, 200)
	pixels, coverage := patternImage(8, 8), coverageMask(8, 8)
	var sc scene.Scene
	sc.Reset(200, 200, black)
	grid := func(x0, y0, x1, y1, step float32) {
		for y := y0; y < y1; y += step {
			for x := x0; x < x1; x += step {
				switch int(x/step+y/step) % 5 {
				case 0:
					sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: y, W: step - 2, H: step - 2}, Fill: white, Radii: scene.UniformRadii(2)})
				case 1:
					sc.AddGlyph(scene.Glyph{Key: key(1), X: x, Y: y + 9, Color: red})
				case 2:
					sc.AddImage(scene.Image{Bounds: scene.Rect{X: x, Y: y, W: 8, H: 8}, Src: pixels, Key: 1, Opacity: 1})
				case 3:
					sc.AddMask(scene.Mask{X: x, Y: y, Src: coverage, Key: 2, Color: blue})
				default:
					sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: x + 2, Y: y + 2, W: 6, H: 6}, Blur: 3, Color: green})
				}
			}
		}
	}
	sc.PushRoundedClip(scene.Rect{X: 6, Y: 6, W: 188, H: 188}, [4]float32{40, 12, 56, 20})
	sc.PushInsetClip(scene.Rect{X: 14, Y: 14, W: 172, H: 172}, scene.UniformRadii(30), [4]float32{3, 5, 3, 5})
	grid(0, 0, 200, 100, 11)
	// Scaled down: the clip and draws are in physical pixels after the transform.
	sc.SetTransform(scene.Transform{Scale: 0.5, X: 20, Y: 100})
	sc.PushRoundedClip(scene.Rect{W: 200, H: 160}, scene.UniformRadii(36))
	grid(0, 0, 200, 160, 13)
	sc.PopClip()
	sc.SetTransform(scene.Identity)
	// A rotated, scaled layer with its own clip.
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 110, Y: 100, W: 80, H: 80}, Opacity: 0.9, Scale: 0.8, Rotation: 0.3, Origin: scene.Point{X: 150, Y: 140}})
	sc.PushRoundedClip(scene.Rect{X: 112, Y: 102, W: 76, H: 76}, [4]float32{0, 30, 0, 18})
	grid(105, 95, 195, 185, 9)
	sc.PopClip()
	sc.PopLayer()
	// A segment layer.
	for i := range scene.MaxClipMaskDepth - 1 {
		sc.PushRoundedClip(scene.Rect{X: 100, Y: 20, W: 80, H: 70}, [4]float32{float32(4 + i%9), 0, float32(3 + i%7), 0})
	}
	grid(95, 15, 185, 95, 10)
	sc.PopLayer() // no explicit layer: a no-op
	for range scene.MaxClipMaskDepth - 1 {
		sc.PopClip()
	}
	sc.PopClip()
	sc.PopClip()
	if len(sc.Layers) != 2 {
		t.Fatalf("layers = %d, want the rotated one and a segment", len(sc.Layers))
	}

	// work sums the chain lengths of every instance: the masks the shaders
	// evaluate per fragment.
	work := func() (masks, draws int) {
		var idx []float32
		for _, q := range c.quadData {
			idx = append(idx, q.params[1])
		}
		for _, g := range c.glyphData {
			idx = append(idx, g.uv[2])
		}
		for _, m := range c.maskData {
			idx = append(idx, m.uv[2])
		}
		for _, sh := range c.shadowData {
			idx = append(idx, sh.params[1])
		}
		for _, im := range c.imageData {
			idx = append(idx, im.params[1])
		}
		for _, l := range c.layerData {
			idx = append(idx, l.params[3])
		}
		for _, i := range idx {
			masks += chainLength(c, i)
		}
		return masks, len(idx)
	}
	skipped := render(t, c, &sc, f)
	masks, draws := work()
	disableClipSkip = true
	t.Cleanup(func() { disableClipSkip = false })
	full := render(t, c, &sc, f)
	fullMasks, fullDraws := work()
	if p, a, b := firstDifference(skipped, full); p != nil {
		t.Fatalf("pixel %v with chain reduction %v, without %v", p, a, b)
	}
	t.Logf("masks evaluated per fragment, summed over instances: %d -> %d; instances %d -> %d", fullMasks, masks, fullDraws, draws)
	if masks*4 >= fullMasks || draws >= fullDraws {
		t.Fatalf("reduction too weak: masks %d/%d draws %d/%d", masks, fullMasks, draws, fullDraws)
	}
}

// TestRenderLargeCoordRoundedClips verifies both CPU float64 safe-box clamping
// and GPU WGSL safe_length / ellipse_corner_dist overflow protection across
// huge-coordinate rounded clips on the active GPU backend (Metal or wgpu).
func TestRenderLargeCoordRoundedClips(t *testing.T) {
	c := newTestContext(t)
	W, K := rgba(white), rgba(black)

	renderMaskScene := func(w, h int, mask scene.ClipMask, clipRect scene.Rect) *image.RGBA {
		sc := scene.Scene{
			Width: w, Height: h, Clear: black,
			Quads:     []scene.Quad{{Bounds: scene.Rect{W: float32(w), H: float32(h)}, Fill: white}},
			Clips:     []scene.Clip{{Rect: clipRect, MaskIndex: 0}},
			ClipMasks: []scene.ClipMask{mask},
			Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 1}},
		}
		return render(t, c, &sc, nil)
	}

	renderMaskSceneNoSkip := func(w, h int, mask scene.ClipMask, clipRect scene.Rect) *image.RGBA {
		disableClipSkip = true
		defer func() { disableClipSkip = false }()
		return renderMaskScene(w, h, mask, clipRect)
	}

	assertAllColor := func(t *testing.T, img *image.RGBA, want color.RGBA) {
		t.Helper()
		for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
			for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
				if got := img.RGBAAt(x, y); got != want {
					t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
				}
			}
		}
	}

	t.Run("fullCoverageBoxAndHugeArc", func(t *testing.T) {
		fullRect := scene.Rect{W: 64, H: 64}
		// Large box with normal radii + huge TL arc whose interior contains the viewport
		// (center (1.4e20, 2.0e20), hypot ~= 2.441e20 < 2.5e20, where raw length(q) overflows +Inf).
		masks := []struct {
			name string
			mask scene.ClipMask
		}{
			{
				name: "hugeBox",
				mask: scene.ClipMask{Rect: scene.Rect{X: -2e20, Y: -2e20, W: 4e20, H: 4e20}, Radii: scene.UniformRadii(20), Parent: -1},
			},
			{
				name: "insideHugeArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -1.1e20, Y: -0.5e20, W: 5e20, H: 5e20}, Radii: [4]float32{2.5e20, 0, 0, 0}, Parent: -1},
			},
			{
				name: "insideHugeInsetEllipse",
				mask: scene.ClipMask{
					Rect: scene.Rect{X: -1.1e20, Y: -0.5e20, W: 5e20, H: 5e20}, Radii: [4]float32{2.5e20, 0, 0, 0},
					Insets: [4]float32{4, 4, 4, 4}, Parent: -1,
				},
			},
		}
		for _, tc := range masks {
			// Layer 1 CPU classification skips the mask cleanly.
			assertAllColor(t, renderMaskScene(64, 64, tc.mask, fullRect), W)
			// With skip disabled, hugeBox uploads its clamped safe box while insideHugeArc and
			// insideHugeInsetEllipse preserve their 2.5e20 radii and execute WGSL safe_length / ellipse_corner_dist.
			assertAllColor(t, renderMaskSceneNoSkip(64, 64, tc.mask, fullRect), W)
		}
	})

	t.Run("emptyDisjointAndOutsideHugeArc", func(t *testing.T) {
		fullRect := scene.Rect{W: 64, H: 64}
		masks := []struct {
			name string
			mask scene.ClipMask
		}{
			{
				name: "disjointFar",
				mask: scene.ClipMask{Rect: scene.Rect{X: 2e20, Y: 2e20, W: 100, H: 100}, Radii: scene.UniformRadii(20), Parent: -1},
			},
			{
				name: "outsideHugeTLArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: 0, Y: 0, W: 4e20, H: 4e20}, Radii: [4]float32{2e20, 0, 0, 0}, Parent: -1},
			},
			{
				// Huge inset ellipse where raw q/er (~4e-21) squares to 0 under FTZ and would falsely pass.
				name: "outsideHugeInsetEllipse",
				mask: scene.ClipMask{
					Rect: scene.Rect{X: 0, Y: 0, W: 4e20, H: 4e20}, Radii: [4]float32{2e20, 0, 0, 0},
					Insets: [4]float32{4, 4, 4, 4}, Parent: -1,
				},
			},
		}
		for _, tc := range masks {
			assertAllColor(t, renderMaskScene(64, 64, tc.mask, fullRect), K)
			assertAllColor(t, renderMaskSceneNoSkip(64, 64, tc.mask, fullRect), K)
		}
	})

	t.Run("edgesAndNearCornersMatchReference", func(t *testing.T) {
		fullRect := scene.Rect{W: 64, H: 64}
		// Straight left edge at x=20 from a 2e20-scale rounded container.
		imgEdge := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: 20, Y: -2e20, W: 2e20, H: 4e20}, Radii: scene.UniformRadii(16), Parent: -1,
		}, fullRect)
		for y := range 64 {
			for x := range 64 {
				want := K
				if x >= 20 {
					want = W
				}
				if got := imgEdge.RGBAAt(x, y); got != want {
					t.Fatalf("straight edge pixel (%d,%d) = %v, want %v", x, y, got, want)
				}
			}
		}

		// Near TL corner r=16 with far right/bottom edges at 2e20 matches local reference pixel-for-pixel.
		gotTL := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: 20, Y: 20, W: 2e20, H: 2e20}, Radii: scene.UniformRadii(16), Parent: -1,
		}, fullRect)
		refTL := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: 20, Y: 20, W: 100, H: 100}, Radii: [4]float32{16, 0, 0, 0}, Parent: -1,
		}, fullRect)
		if p, a, b := firstDifference(gotTL, refTL); p != nil {
			t.Fatalf("TL near-corner huge clip pixel %v = %v, ref %v", p, a, b)
		}

		// Near TL inset ellipse corner with far right/bottom edges at 2e20 matches local reference.
		gotInset := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: 20, Y: 20, W: 2e20, H: 2e20}, Radii: scene.UniformRadii(24),
			Insets: [4]float32{4, 4, 4, 4}, Parent: -1,
		}, fullRect)
		refInset := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: 20, Y: 20, W: 100, H: 100}, Radii: [4]float32{24, 0, 0, 0},
			Insets: [4]float32{4, 0, 0, 4}, Parent: -1,
		}, fullRect)
		if p, a, b := firstDifference(gotInset, refInset); p != nil {
			t.Fatalf("TL inset huge clip pixel %v = %v, ref %v", p, a, b)
		}

		// Negative 2e20 origin canceling back to right/bottom edge at (0, 0) + layer translation (32, 32)
		// preserves the BR r=16 corner inside the layer instead of swallowing pixel coordinates in f32.
		var scLayer, scRef scene.Scene
		for i, rect := range []scene.Rect{
			{X: -2e20, Y: -2e20, W: 2e20, H: 2e20},
			{X: -64, Y: -64, W: 64, H: 64},
		} {
			dst := &scLayer
			if i == 1 {
				dst = &scRef
			}
			dst.Reset(64, 64, black)
			dst.PushLayer(plainLayer(scene.Rect{X: -32, Y: -32, W: 64, H: 64}, 1))
			// Manually supply ClipMask in scene coords so X=-2e20, W=2e20 survives without PushRoundedClip clamping.
			dst.ClipMasks = append(dst.ClipMasks, scene.ClipMask{Rect: rect, Radii: scene.UniformRadii(16), Parent: -1})
			dst.Clips = append(dst.Clips, scene.Clip{Rect: scene.Rect{X: -32, Y: -32, W: 64, H: 64}, MaskIndex: 0})
			dst.Cmds = append(dst.Cmds, scene.Cmd{Kind: scene.CmdClip, Start: 0, End: 1})
			dst.AddQuad(scene.Quad{Bounds: scene.Rect{X: -32, Y: -32, W: 64, H: 64}, Fill: white})
			dst.PopLayer()
		}
		gotLayer := render(t, c, &scLayer, nil)
		refLayer := render(t, c, &scRef, nil)
		if p, a, b := firstDifference(gotLayer, refLayer); p != nil {
			t.Fatalf("layer cancellation huge clip pixel %v = %v, ref %v", p, a, b)
		}
	})

	t.Run("hugeRadiusArcCrossingViewportEvaluatedByWGSL", func(t *testing.T) {
		fullRect := scene.Rect{W: 64, H: 64}
		// Case 1: Radius > clipSafeCoordLimit (1<<20) diagonally slicing through (32, 32):
		// CPU rebases inactive far edges while preserving the exact rDiag arc with zero insets,
		// and WGSL safe_length renders a crisp 45-degree diagonal.
		const center = 1_000_000.0
		rDiag := float32(math.Hypot(center-32.0, center-32.0))
		x0 := float32(center - float64(rDiag))
		imgDiag := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: x0, Y: x0, W: 2e20, H: 2e20}, Radii: [4]float32{rDiag, 0, 0, 0}, Parent: -1,
		}, fullRect)
		if len(c.clipMasks) != 1 || c.clipMasks[0].radii[0] != rDiag || c.clipMasks[0].insets != [4]float32{} {
			t.Fatalf("diagonal huge arc should preserve rDiag with zero insets: masks=%+v", c.clipMasks)
		}
		expect(t, imgDiag, 0, map[[2]int]color.RGBA{
			{4, 4}:   K, // outside the TL arc
			{10, 10}: K,
			{54, 54}: W, // inside the TL arc
			{60, 60}: W,
		})

		// Case 2: 2.5e20 radius arc right across the viewport (center (1.5e20, 2.0e20),
		// |q_tl| > 1.84e19 so raw length(q_tl) overflows +Inf). Slightly inside renders solid white,
		// slightly outside renders solid black, proving safe_length avoids +Inf/NaN on GPU.
		for _, tc := range []struct {
			name   string
			radius float32
			insets [4]float32
			want   color.RGBA
		}{
			{"roundInside2e20", 2.50001e20, [4]float32{}, W},
			{"roundOutside2e20", 2.49999e20, [4]float32{}, K},
			{"insetInside2e20", 2.50001e20, [4]float32{4, 4, 4, 4}, W},
			{"insetOutside2e20", 2.49999e20, [4]float32{4, 4, 4, 4}, K},
		} {
			// Place center at (1.5e20, 2.0e20): origin = center - radius.
			ox := float32(1.5e20 - float64(tc.radius))
			oy := float32(2.0e20 - float64(tc.radius))
			mask := scene.ClipMask{
				Rect:   scene.Rect{X: ox, Y: oy, W: 5e20, H: 5e20},
				Radii:  [4]float32{tc.radius, 0, 0, 0},
				Insets: tc.insets,
				Parent: -1,
			}
			// Disable CPU skip so the 2.5e20 mask is guaranteed to execute on GPU shaders.
			img := renderMaskSceneNoSkip(64, 64, mask, fullRect)
			if len(c.clipMasks) != 1 {
				t.Fatalf("%s: expected 1 GPU mask, got %d", tc.name, len(c.clipMasks))
			}
			assertAllColor(t, img, tc.want)
		}
	})

	t.Run("sameLargeMaskAcrossTwoScissorsRendersBothCorrectly", func(t *testing.T) {
		sc := scene.Scene{
			Width: 64, Height: 128, Clear: black,
			Quads: []scene.Quad{
				{Bounds: scene.Rect{X: 0, Y: 0, W: 64, H: 32}, Fill: white},
				{Bounds: scene.Rect{X: 0, Y: 80, W: 64, H: 32}, Fill: white},
			},
			Clips: []scene.Clip{
				{Rect: scene.Rect{X: 0, Y: 0, W: 64, H: 32}, MaskIndex: 0},
				{Rect: scene.Rect{X: 0, Y: 80, W: 64, H: 32}, MaskIndex: 0},
			},
			ClipMasks: []scene.ClipMask{
				{Rect: scene.Rect{X: 20, Y: -2e20, W: 2e20, H: 4e20}, Radii: scene.UniformRadii(16), Parent: -1},
			},
			Cmds: []scene.Cmd{
				{Kind: scene.CmdClip, Start: 0, End: 1},
				{Kind: scene.CmdQuads, Start: 0, End: 1},
				{Kind: scene.CmdClip, Start: 1, End: 2},
				{Kind: scene.CmdQuads, Start: 1, End: 2},
			},
		}
		img := render(t, c, &sc, nil)
		expect(t, img, 0, map[[2]int]color.RGBA{
			{10, 16}: K, {40, 16}: W,
			{10, 96}: K, {40, 96}: W,
			{40, 56}: K,
		})
	})

	t.Run("highEccentricityEllipseAndRebasedLargeRadiusAndBarrierCull", func(t *testing.T) {
		// 1. High-eccentricity inner ellipse tip (ax=200000, ay=0.5): visible edge pixel at (0,0)
		// must not be falsely culled by CPU outsideScissor and must match no-skip rendering.
		eccMask := scene.ClipMask{
			Rect:   scene.Rect{X: 0.45, Y: -199998.921875, W: 2e6, H: 2e6},
			Radii:  [4]float32{200000, 0, 0, 0},
			Insets: [4]float32{199999.5, 0, 0, 0},
			Parent: -1,
		}
		gotEcc := renderMaskScene(4, 4, eccMask, scene.Rect{W: 1, H: 1})
		refEcc := renderMaskSceneNoSkip(4, 4, eccMask, scene.Rect{W: 1, H: 1})
		if p, a, b := firstDifference(gotEcc, refEcc); p != nil {
			t.Fatalf("high-eccentricity ellipse pixel %v = %v, no-skip ref %v", p, a, b)
		}
		if gotEcc.RGBAAt(0, 0).R < 3 {
			t.Fatalf("high-eccentricity tip pixel (0,0) = %v, want visible edge coverage", gotEcc.RGBAAt(0, 0))
		}

		// 2. Pure rounded clip clamped on far edges with r=250 > clipClampPad keeps zero insets
		// and matches the exact local reference pixel-for-pixel.
		gotZeroIns := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: -50, Y: -50, W: 2e20, H: 2e20}, Radii: [4]float32{250, 0, 0, 0}, Parent: -1,
		}, scene.Rect{W: 64, H: 64})
		if len(c.clipMasks) != 1 || c.clipMasks[0].insets != [4]float32{} {
			t.Fatalf("pure rounded clip synthesized non-zero insets: %+v", c.clipMasks)
		}
		refZeroIns := renderMaskScene(64, 64, scene.ClipMask{
			Rect: scene.Rect{X: -50, Y: -50, W: 250, H: 250}, Radii: [4]float32{250, 0, 0, 0}, Parent: -1,
		}, scene.Rect{W: 64, H: 64})
		if p, a, b := firstDifference(gotZeroIns, refZeroIns); p != nil {
			t.Fatalf("pure rounded clamped clip pixel %v = %v, ref %v", p, a, b)
		}

		// 3. Large radius (>1<<20) with distant -1e9 origin rebases to -1049936 so the right edge
		// at x=64 renders cleanly without a 45px f32 quantization gray band.
		gotRebase := renderMaskScene(128, 64, scene.ClipMask{
			Rect: scene.Rect{X: -1e9, Y: -1049936, W: 1000000064, H: 2000000}, Radii: [4]float32{0, 1050000, 0, 0}, Parent: -1,
		}, scene.Rect{W: 128, H: 64})
		refRebase := renderMaskScene(128, 64, scene.ClipMask{
			Rect: scene.Rect{X: -1049936, Y: -1049936, W: 1050000, H: 1050064}, Radii: [4]float32{0, 1050000, 0, 0}, Parent: -1,
		}, scene.Rect{W: 128, H: 64})
		if p, a, b := firstDifference(gotRebase, refRebase); p != nil {
			t.Fatalf("rebased large TR radius pixel %v = %v, ref %v", p, a, b)
		}
		expect(t, gotRebase, 0, map[[2]int]color.RGBA{
			{32, 32}:  W,
			{60, 32}:  W,
			{65, 32}:  K,
			{100, 32}: K,
		})

		// 4. Oversized barrier quad under an empty large mask must be culled cleanly (all black, no 50% gray leak).
		scBarrier := scene.Scene{
			Width: 64, Height: 64, Clear: black,
			Quads:     []scene.Quad{{Bounds: scene.Rect{X: -2e20, Y: -2e20, W: 4e20, H: 4e20}, Fill: white}},
			Clips:     []scene.Clip{{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: 0}},
			ClipMasks: []scene.ClipMask{{Rect: scene.Rect{X: -2e20, Y: -2e20, W: 1e20, H: 1e20}, Radii: scene.UniformRadii(16), Parent: -1}},
			Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 1}},
		}
		assertAllColor(t, render(t, c, &scBarrier, nil), K)

		// 5. Large-radius ellipse axis endpoint (er=(1e8, 59171596), toward=(1e8, ~11840), exact dist ~= +2px):
		// on a 2x2 target (pt.x in [0.625, 2.375] < 0.5*ulp32(1e8)=4.0), all RGSS taps evaluate exact
		// toward.x == 1e8f and must render strictly black with no pre-rounded k*toward sign inversion.
		ellipseSignMask := scene.ClipMask{
			Rect:   scene.Rect{X: -0.5, Y: -99988160, W: 2e8, H: 2e8},
			Radii:  [4]float32{1e8, 0, 0, 0},
			Insets: [4]float32{40828404, 0, 0, 0},
			Parent: -1,
		}
		assertAllColor(t, renderMaskSceneNoSkip(2, 2, ellipseSignMask, scene.Rect{W: 2, H: 2}), K)
		assertAllColor(t, renderMaskScene(2, 2, ellipseSignMask, scene.Rect{W: 2, H: 2}), K)
	})
}
