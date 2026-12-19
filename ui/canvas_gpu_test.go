//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func hasErrNoRendererSentinel(err error) bool {
	if err == nil {
		return false
	}
	if err == ErrNoRenderer {
		return true
	}
	type multiUnwrapper interface{ Unwrap() []error }
	if mu, ok := err.(multiUnwrapper); ok {
		for _, sub := range mu.Unwrap() {
			if hasErrNoRendererSentinel(sub) {
				return true
			}
		}
		return false
	}
	return hasErrNoRendererSentinel(errors.Unwrap(err))
}

func isGPURendererUnavailable(err error) bool {
	if !hasErrNoRendererSentinel(err) {
		return false
	}
	var ge *GPUError
	return !errors.As(err, &ge) ||
		ge.Stage == GPUStageLibrary || ge.Stage == GPUStageAdapter || ge.Stage == GPUStageDevice
}

func requireCanvasGPURenderer(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	if isGPURendererUnavailable(err) {
		if os.Getenv("AMBI_REQUIRE_GPU") != "" {
			t.Fatalf("AMBI_REQUIRE_GPU is set, but GPU renderer unavailable: %v", err)
		}
		t.Skip(err)
	}
	t.Fatal(err)
}

func TestRequireCanvasGPURendererErrorClassification(t *testing.T) {
	if !isGPURendererUnavailable(ErrNoRenderer) {
		t.Error("plain ErrNoRenderer should classify as renderer unavailable")
	}
	for _, st := range []GPUStage{GPUStageLibrary, GPUStageAdapter, GPUStageDevice} {
		err := fmt.Errorf("%w: %w", ErrNoRenderer, &GPUError{Stage: st})
		if !isGPURendererUnavailable(err) {
			t.Errorf("stage %v should classify as renderer unavailable", st)
		}
	}
	for _, st := range []GPUStage{GPUStageSurface, GPUStageDeviceLost} {
		err := fmt.Errorf("%w: %w", ErrNoRenderer, &GPUError{Stage: st})
		if isGPURendererUnavailable(err) {
			t.Errorf("runtime GPUError stage %v must not classify as renderer unavailable", st)
		}
	}
	// Bare runtime *GPUError{Stage: GPUStageDevice} (e.g. MapRead failure via wrapOffscreenRenderError)
	// satisfies errors.Is(err, ErrNoRenderer) via (*GPUError).Is, yet lacks ErrNoRenderer sentinel.
	bareRuntimeDevice := &GPUError{Stage: GPUStageDevice, Err: errors.New("mapRead failed")}
	if !errors.Is(bareRuntimeDevice, ErrNoRenderer) {
		t.Fatal("expected bare *GPUError to match ErrNoRenderer via GPUError.Is")
	}
	if isGPURendererUnavailable(bareRuntimeDevice) {
		t.Error("bare runtime GPUError{Stage: GPUStageDevice} must not classify as renderer unavailable")
	}
}

func renderHeadlessOffscreen(t *testing.T, h *Headless) *image.RGBA {
	t.Helper()
	img, err := h.Screenshot()
	requireCanvasGPURenderer(t, err)
	return img
}

// TestCanvasScreenshot renders a canvas with the GPU renderer offscreen and
// checks its pixels, then renders again on a fresh device (empty texture
// and mask caches, as after device loss): the scene still carries the
// pixels, so nothing goes missing.
func TestCanvasScreenshot(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Canvas(func(p *Painter) {
			p.FillPath(NewPath().MoveTo(0, 0).LineTo(40, 0).LineTo(0, 40).Close(), red)
			p.StrokePath(NewPath().MoveTo(50, 10).LineTo(90, 10), Stroke{Width: 6}, blue)
			p.FillPath(NewPath().MoveTo(0, 50).LineTo(100, 50).LineTo(100, 60).LineTo(0, 60).Close(),
				LinearGradient(0, 0, 100, 0, Stop(0, Black), Stop(1, White)))
			p.FillCircle(70, 35, 6, red)
		}).ID("cv").Width(100).Height(60).Background(White))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 140, Height: 90, Scale: 2})
	defer h.Close()
	shot := func() *image.RGBA { return renderHeadlessOffscreen(t, h) }
	check := func(img *image.RGBA) {
		t.Helper()
		at := func(x, y int) [3]uint8 {
			c := img.RGBAAt(x, y)
			return [3]uint8{c.R, c.G, c.B}
		}
		// Canvas origin (10, 10) logical = (20, 20) physical.
		for _, c := range []struct {
			x, y int
			want [3]uint8
		}{
			{30, 30, [3]uint8{255, 0, 0}},     // inside the triangle
			{90, 70, [3]uint8{255, 255, 255}}, // outside it: canvas background
			{140, 40, [3]uint8{0, 0, 255}},    // the stroke (y 34..46)
			{140, 50, [3]uint8{255, 255, 255}},
			{160, 90, [3]uint8{255, 0, 0}}, // the circle
		} {
			if got := at(c.x, c.y); got != c.want {
				t.Errorf("(%d,%d) = %v, want %v", c.x, c.y, got, c.want)
			}
		}
		// The gradient brightens left to right.
		l, m, r := at(24, 130)[0], at(120, 130)[0], at(216, 130)[0]
		if !(l < 20 && m > 100 && m < 160 && r > 235) {
			t.Errorf("gradient %d %d %d", l, m, r)
		}
	}
	check(shot())
	h.Run(func(a *App) {
		if c, ok := a.offscreen.(*gpu.Context); ok {
			// The 2-stop linear gradient, fill, and stroke all share mask tiles.
			if s := c.Stats(); s.ImageUploads != 0 || s.MaskUploads < 3 {
				t.Errorf("%d image and %d mask uploads", s.ImageUploads, s.MaskUploads)
			}
			c.Close()
			a.offscreen = nil
		}
	})
	check(shot())
}

func fgBounds(img *image.RGBA) (minX, minY, maxX, maxY int, count int) {
	b := img.Bounds()
	minX, minY = math.MaxInt, math.MaxInt
	maxX, maxY = math.MinInt, math.MinInt
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			// White background is (255,255,255); any tinted pixel is foreground.
			if c.R < 245 || c.G < 245 {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
				count++
			}
		}
	}
	return minX, minY, maxX, maxY, count
}

func isAAEdgeNeighborhood(img *image.RGBA, x, y int) bool {
	b := img.Bounds()
	c0 := img.RGBAAt(x, y)
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			nx, ny := x+dx, y+dy
			if nx < b.Min.X || nx >= b.Max.X || ny < b.Min.Y || ny >= b.Max.Y {
				continue
			}
			c1 := img.RGBAAt(nx, ny)
			if absDiffU8(c0.R, c1.R) > 6 || absDiffU8(c0.G, c1.G) > 6 || absDiffU8(c0.B, c1.B) > 6 {
				return true
			}
		}
	}
	return false
}

func absDiffU8(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func assertStrokePixelsMatch(t *testing.T, name string, got, want *image.RGBA, exact bool) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("%s: bounds %v != %v", name, got.Bounds(), want.Bounds())
	}
	b := got.Bounds()
	nonAAToleratedDiffs := 0
	edgeMaxDiff := 0
	edgeCount := 0
	signedDarkDiff := 0.0
	maxDark := 0.0
	var firstBad, firstEdgeBad string
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			g := got.RGBAAt(x, y)
			w := want.RGBAAt(x, y)
			wDark := float64(255-w.R) + float64(255-w.G) + float64(255-w.B)
			if wDark > maxDark {
				maxDark = wDark
			}
			d := max(absDiffU8(g.R, w.R), absDiffU8(g.G, w.G), absDiffU8(g.B, w.B), absDiffU8(g.A, w.A))
			if exact {
				if d > 0 {
					t.Fatalf("%s: fallback pixel (%d,%d) = %v, want exact %v", name, x, y, g, w)
				}
				continue
			}
			if isAAEdgeNeighborhood(want, x, y) {
				edgeCount++
				gDark := float64(255-g.R) + float64(255-g.G) + float64(255-g.B)
				signedDarkDiff += gDark - wDark
				if d > edgeMaxDiff {
					edgeMaxDiff = d
					firstEdgeBad = fmt.Sprintf("(%d,%d) got=%v want=%v (diff=%d)", x, y, g, w, d)
				}
				continue
			}
			if d > 2 {
				nonAAToleratedDiffs++
				if firstBad == "" {
					firstBad = fmt.Sprintf("(%d,%d) got=%v want=%v (diff=%d)", x, y, g, w, d)
				}
			}
		}
	}
	if nonAAToleratedDiffs > 0 {
		t.Fatalf("%s: %d interior/exterior non-edge pixel mismatches; first at %s", name, nonAAToleratedDiffs, firstBad)
	}
	if !exact && edgeMaxDiff > 96 {
		t.Fatalf("%s: AA edge mismatch too large (%d > 96) at %s", name, edgeMaxDiff, firstEdgeBad)
	}
	if !exact && edgeCount > 0 && maxDark > 0 {
		meanCovBias := math.Abs(signedDarkDiff) / (float64(edgeCount) * maxDark)
		if meanCovBias > 0.10 {
			t.Fatalf("%s: cumulative AA edge coverage bias %.4f > 0.10 (edges=%d signedDarkDiff=%.1f)", name, meanCovBias, edgeCount, signedDarkDiff)
		}
	}
	gx0, gy0, gx1, gy1, gCount := fgBounds(got)
	wx0, wy0, wx1, wy1, wCount := fgBounds(want)
	if gCount == 0 || wCount == 0 {
		t.Fatalf("%s: empty stroke pixels got=%d want=%d", name, gCount, wCount)
	}
	if absDiffInt(gx0, wx0) > 1 || absDiffInt(gy0, wy0) > 1 || absDiffInt(gx1, wx1) > 1 || absDiffInt(gy1, wy1) > 1 {
		t.Fatalf("%s: foreground bbox got=[%d..%d]x[%d..%d], want=[%d..%d]x[%d..%d]",
			name, gx0, gx1, gy0, gy1, wx0, wx1, wy0, wy1)
	}
}

func absDiffInt(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}

func TestCanvasStrokeQuadMatchesPathGPU(t *testing.T) {
	blue := RGB(0x0033cc)
	sameBlueGrad := LinearGradient(0, 0, 80, 80, Stop(0, blue), Stop(1, blue))
	type strokeCase struct {
		name         string
		expectQuad   bool
		solidCore    bool
		subpixelCore bool // non-hollow subpixel core checked continuous (not white)
		outerClear   *[2]float32
		center       [2]float32
		drawShape    func(p *Painter)
		drawPath     func(p *Painter)
	}
	cases := []strokeCase{
		{
			name:       "circle_ring",
			expectQuad: true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeCircle(40, 40, 20, Stroke{Width: 6}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 20), Stroke{Width: 6}, blue) },
		},
		{
			name:       "circle_exact_solid",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeCircle(40, 40, 14, Stroke{Width: 28}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 14), Stroke{Width: 28}, blue) },
		},
		{
			name:       "circle_over_solid",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeCircle(40, 40, 10, Stroke{Width: 26}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 10), Stroke{Width: 26}, blue) },
		},
		{
			name:       "small_circle_wide",
			expectQuad: true,
			solidCore:  true,
			outerClear: &[2]float32{59, 40},
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeCircle(40, 40, 0.25, Stroke{Width: 32}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 0.25), Stroke{Width: 32}, blue) },
		},
		{
			name:       "small_circle_wide_same_grad",
			expectQuad: true,
			solidCore:  true,
			outerClear: &[2]float32{59, 40},
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeCircle(40, 40, 0.25, Stroke{Width: 32}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 0.25), Stroke{Width: 32}, sameBlueGrad) },
		},
		{
			name:       "small_ellipse_circle",
			expectQuad: true,
			solidCore:  true,
			outerClear: &[2]float32{59, 40},
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeEllipse(40, 40, 0.25, 0.25, Stroke{Width: 32}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 0.25), Stroke{Width: 32}, blue) },
		},
		{
			name:       "rect_miter",
			expectQuad: true,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRect(20, 22, 40, 32, Stroke{Width: 6, Join: JoinMiter}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 22, 40, 32), Stroke{Width: 6, Join: JoinMiter}, blue) },
		},
		{
			name:       "rect_round",
			expectQuad: true,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRect(20, 22, 40, 32, Stroke{Width: 8, Join: JoinRound}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 22, 40, 32), Stroke{Width: 8, Join: JoinRound}, blue) },
		},
		{
			name:       "rect_bevel_fallback",
			expectQuad: false,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRect(20, 22, 40, 32, Stroke{Width: 8, Join: JoinBevel}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 22, 40, 32), Stroke{Width: 8, Join: JoinBevel}, blue) },
		},
		{
			name:       "rounded_rect_zero_radius",
			expectQuad: true,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 22, 40, 32, 0, Stroke{Width: 6, Join: JoinMiter}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 22, 40, 32), Stroke{Width: 6, Join: JoinMiter}, blue) },
		},
		{
			name:       "rounded_rect_r_lt_hw",
			expectQuad: true,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 22, 40, 32, 3, Stroke{Width: 10}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(roundedRectPath(20, 22, 40, 32, 3), Stroke{Width: 10}, blue) },
		},
		{
			name:       "rounded_rect_r_gt_hw",
			expectQuad: true,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 22, 40, 32, 12, Stroke{Width: 6}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(roundedRectPath(20, 22, 40, 32, 12), Stroke{Width: 6}, blue) },
		},
		{
			name:       "rounded_rect_huge_r",
			expectQuad: true,
			center:     [2]float32{40, 38},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 22, 40, 32, 1000, Stroke{Width: 6}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(roundedRectPath(20, 22, 40, 32, 16), Stroke{Width: 6}, blue) },
		},
		{
			name:       "rounded_rect_solid",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{38, 40},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(24, 24, 28, 32, 8, Stroke{Width: 28}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(roundedRectPath(24, 24, 28, 32, 8), Stroke{Width: 28}, blue) },
		},
		{
			name:       "tiny_rounded_rect_solid",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(39.75, 39.75, 0.5, 0.5, 0.25, Stroke{Width: 10}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(roundedRectPath(39.75, 39.75, 0.5, 0.5, 0.25), Stroke{Width: 10}, blue) },
		},
		{
			name:       "ulp_rounded_rect_miter",
			expectQuad: true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 20, 40, 40, 1e-7, Stroke{Width: 8, Join: JoinMiter}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 20, 40, 40), Stroke{Width: 8, Join: JoinMiter}, blue) },
		},
		{
			name:       "ulp_rounded_rect_round",
			expectQuad: true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 20, 40, 40, 1e-7, Stroke{Width: 8, Join: JoinRound}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 20, 40, 40), Stroke{Width: 8, Join: JoinRound}, blue) },
		},
		{
			name:       "ulp_rounded_rect_bevel",
			expectQuad: false,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 20, 40, 40, 1e-7, Stroke{Width: 8, Join: JoinBevel}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 20, 40, 40), Stroke{Width: 8, Join: JoinBevel}, blue) },
		},
		{
			name:         "rect_subpixel_hole_miter",
			expectQuad:   false,
			subpixelCore: true,
			center:       [2]float32{25, 40},
			drawShape:    func(p *Painter) { p.StrokeRect(20, 10, 11, 60, Stroke{Width: 10.9375, Join: JoinMiter}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(rectPath(20, 10, 11, 60), Stroke{Width: 10.9375, Join: JoinMiter}, blue)
			},
		},
		{
			name:         "rect_subpixel_hole_round",
			expectQuad:   false,
			subpixelCore: true,
			center:       [2]float32{25, 40},
			drawShape:    func(p *Painter) { p.StrokeRect(20, 10, 11, 60, Stroke{Width: 10.9375, Join: JoinRound}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(rectPath(20, 10, 11, 60), Stroke{Width: 10.9375, Join: JoinRound}, blue)
			},
		},
		{
			name:         "rounded_rect_subpixel_hole",
			expectQuad:   false,
			subpixelCore: true,
			center:       [2]float32{25, 40},
			drawShape:    func(p *Painter) { p.StrokeRoundedRect(20, 10, 11, 60, 3, Stroke{Width: 10.9375}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(roundedRectPath(20, 10, 11, 60, 3), Stroke{Width: 10.9375, Join: JoinRound}, blue)
			},
		},
		{
			name:       "rect_exact_solid_miter",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{25, 40},
			drawShape:  func(p *Painter) { p.StrokeRect(20, 10, 11, 60, Stroke{Width: 11, Join: JoinMiter}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(rectPath(20, 10, 11, 60), Stroke{Width: 11, Join: JoinMiter}, blue) },
		},
		{
			name:       "rect_over_solid_round",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{25, 40},
			drawShape:  func(p *Painter) { p.StrokeRect(20, 10, 11, 60, Stroke{Width: 11.0625, Join: JoinRound}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(rectPath(20, 10, 11, 60), Stroke{Width: 11.0625, Join: JoinRound}, blue)
			},
		},
		{
			name:       "rounded_rect_over_solid",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{25, 40},
			drawShape:  func(p *Painter) { p.StrokeRoundedRect(20, 10, 11, 60, 3, Stroke{Width: 11.0625}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(roundedRectPath(20, 10, 11, 60, 3), Stroke{Width: 11.0625}, blue) },
		},
		{
			name:       "line_butt",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeLine(16, 40, 64, 40, Stroke{Width: 10, Cap: CapButt}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(NewPath().MoveTo(16, 40).LineTo(64, 40), Stroke{Width: 10, Cap: CapButt}, blue)
			},
		},
		{
			name:       "line_round",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeLine(16, 40, 64, 40, Stroke{Width: 10, Cap: CapRound}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(NewPath().MoveTo(16, 40).LineTo(64, 40), Stroke{Width: 10, Cap: CapRound}, blue)
			},
		},
		{
			name:       "line_square",
			expectQuad: true,
			solidCore:  true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeLine(16, 40, 64, 40, Stroke{Width: 10, Cap: CapSquare}, blue) },
			drawPath: func(p *Painter) {
				p.StrokePath(NewPath().MoveTo(16, 40).LineTo(64, 40), Stroke{Width: 10, Cap: CapSquare}, blue)
			},
		},
		{
			name:       "ellipse_circle",
			expectQuad: true,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeEllipse(40, 40, 18, 18, Stroke{Width: 6}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(circlePath(40, 40, 18), Stroke{Width: 6}, blue) },
		},
		{
			name:       "ellipse_aniso_fallback",
			expectQuad: false,
			center:     [2]float32{40, 40},
			drawShape:  func(p *Painter) { p.StrokeEllipse(40, 40, 24, 14, Stroke{Width: 6}, blue) },
			drawPath:   func(p *Painter) { p.StrokePath(ellipsePath(40, 40, 24, 14), Stroke{Width: 6, Join: JoinRound}, blue) },
		},
	}

	for _, scale := range []float32{1, 2} {
		for _, tc := range cases {
			label := fmt.Sprintf("scale=%.0f/%s", scale, tc.name)
			t.Run(label, func(t *testing.T) {
				renderCase := func(fn func(*Painter), wantQuad, checkFallback bool) *image.RGBA {
					v := newView(func(*Cx) Element {
						return Canvas(fn).Width(80).Height(80).Background(White)
					})
					h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
					defer h.Close()
					sc := sceneOf(h)
					if wantQuad {
						if rasters(h) != 0 || len(sc.Masks) != 0 || len(sc.Quads) < 2 {
							t.Fatalf("%s: expected Quad fast path (rasters=%d masks=%d quads=%d)", label, rasters(h), len(sc.Masks), len(sc.Quads))
						}
					} else if checkFallback {
						if rasters(h) == 0 || (len(sc.Masks) == 0 && len(sc.GradMasks) == 0 && len(sc.Images) == 0) || len(sc.Quads) > 1 {
							t.Fatalf("%s: expected StrokePath fallback (rasters=%d masks=%d gradMasks=%d images=%d quads=%d)", label, rasters(h), len(sc.Masks), len(sc.GradMasks), len(sc.Images), len(sc.Quads))
						}
					}
					return renderHeadlessOffscreen(t, h)
				}
				imgShape := renderCase(tc.drawShape, tc.expectQuad, !tc.expectQuad)
				imgPath := renderCase(tc.drawPath, false, false)
				assertStrokePixelsMatch(t, label, imgShape, imgPath, !tc.expectQuad && tc.name != "small_circle_wide_same_grad")

				// Center pixel check: solid degenerate vs continuous subpixel core vs hollow center.
				cx, cy := int(tc.center[0]*scale), int(tc.center[1]*scale)
				cShape := imgShape.RGBAAt(cx, cy)
				cPath := imgPath.RGBAAt(cx, cy)
				if tc.subpixelCore {
					if cShape.R > 40 || cShape.B < 170 || cPath.R > 40 || cPath.B < 170 {
						t.Errorf("%s subpixel core (%d,%d): shape=%v path=%v, expected continuous stroke without hollow seam", label, cx, cy, cShape, cPath)
					}
				} else {
					wantCenter := color.RGBA{255, 255, 255, 255}
					if tc.solidCore {
						wantCenter = color.RGBA{0, 0x33, 0xcc, 255}
					}
					if cShape != wantCenter || cPath != wantCenter {
						t.Errorf("%s center (%d,%d): shape=%v path=%v, want %v", label, cx, cy, cShape, cPath, wantCenter)
					}
				}
				if tc.outerClear != nil {
					ox, oy := int(tc.outerClear[0]*scale), int(tc.outerClear[1]*scale)
					wantBg := color.RGBA{255, 255, 255, 255}
					if gS, gP := imgShape.RGBAAt(ox, oy), imgPath.RGBAAt(ox, oy); gS != wantBg || gP != wantBg {
						t.Errorf("%s outer (%d,%d): shape=%v path=%v, want background %v", label, ox, oy, gS, gP, wantBg)
					}
				}
			})
		}
	}
}

func TestCanvasTranslucentOverlay75AlphaGPU(t *testing.T) {
	halfRed := RGBA(0xff0000, 0.5)

	// 1. Over black background in Headless: 50% fill followed by 50% stroke produces
	// ~50% (128) in pure fill/stroke regions and ~75% (191) in the overlap band.
	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.FillCircle(40, 40, 24, halfRed)
			p.StrokeCircle(40, 40, 24, Stroke{Width: 10}, halfRed)
		}).Width(80).Height(80).Background(Black)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
	defer h.Close()
	imgBlack := renderHeadlessOffscreen(t, h)

	// Inner fill only: (40, 40) (dist=0 <= 19).
	if r := imgBlack.RGBAAt(40, 40).R; r < 122 || r > 134 {
		t.Errorf("pure 50%% fill center R = %d, want ~128", r)
	}
	// Outer stroke only: (40, 13) (dist=27 in [24, 29]).
	if r := imgBlack.RGBAAt(40, 13).R; r < 122 || r > 134 {
		t.Errorf("pure 50%% stroke outer R = %d, want ~128", r)
	}
	// Overlap band: (40, 19) (dist=21 in [19, 24]): 0.5 + 0.5*(1 - 0.5) = 0.75 -> ~191.
	if r := imgBlack.RGBAAt(40, 19).R; r < 185 || r > 198 {
		t.Errorf("overlap band R = %d, want ~191 (75%%)", r)
	}

	// 2. Directly render the two overlay Quads onto a transparent scene to verify the
	// alpha channel itself reaches ~75% (191/255).
	var sc scene.Scene
	sc.Reset(80, 80, scene.Color{})
	src := sceneOf(h)
	for _, q := range src.Quads {
		if q.Fill == (scene.Color{A: 1}) && q.BorderWidth == 0 {
			continue // skip Canvas's opaque Black background quad
		}
		sc.AddQuad(q)
	}
	var shotTransparent *image.RGBA
	var renderErr error
	h.Run(func(a *App) {
		shotTransparent, renderErr = renderOffscreenScene(a, &sc)
	})
	requireCanvasGPURenderer(t, renderErr)
	if a := shotTransparent.RGBAAt(40, 40).A; a < 122 || a > 134 {
		t.Errorf("transparent pure fill alpha = %d, want ~128", a)
	}
	if a := shotTransparent.RGBAAt(40, 13).A; a < 122 || a > 134 {
		t.Errorf("transparent pure stroke alpha = %d, want ~128", a)
	}
	if a := shotTransparent.RGBAAt(40, 19).A; a < 185 || a > 198 {
		t.Errorf("transparent overlap band alpha = %d, want ~191 (75%%)", a)
	}
}

func TestCanvasStrokeR2ConvergenceGPU(t *testing.T) {
	blue := RGB(0x0033cc)
	sameBlueGrad := LinearGradient(0, 0, 80, 80, Stop(0, blue), Stop(1, blue))
	wantBg := color.RGBA{255, 255, 255, 255}
	wantBlue := color.RGBA{0, 0x33, 0xcc, 255}
	renderShot := func(t *testing.T, w, h int, scale float32, fn func(*Painter)) *image.RGBA {
		t.Helper()
		v := newView(func(*Cx) Element {
			return Canvas(fn).Width(float32(w)).Height(float32(h)).Background(White)
		})
		hd := NewHeadless(v, HeadlessOptions{Width: float32(w), Height: float32(h), Scale: scale})
		defer hd.Close()
		return renderHeadlessOffscreen(t, hd)
	}

	for _, scale := range []float32{1, 2} {
		sPrefix := fmt.Sprintf("scale=%.0f", scale)

		// 1. P1-R1-01: Large circle arc (r=52000, Width=2) matches Quad & path without >0.25px sagitta regression.
		t.Run(sPrefix+"/large_circle_arc", func(t *testing.T) {
			imgQuad := renderShot(t, 80, 80, scale, func(p *Painter) {
				p.StrokeCircle(52040, 40, 52000, Stroke{Width: 2}, blue)
			})
			imgPath := renderShot(t, 80, 80, scale, func(p *Painter) {
				p.StrokePath(circlePath(52040, 40, 52000), Stroke{Width: 2}, blue)
			})
			imgGrad := renderShot(t, 80, 80, scale, func(p *Painter) {
				p.StrokeCircle(52040, 40, 52000, Stroke{Width: 2}, sameBlueGrad)
			})
			assertStrokePixelsMatch(t, sPrefix+"/large_circle_quad_vs_path", imgQuad, imgPath, false)
			assertStrokePixelsMatch(t, sPrefix+"/large_circle_grad_vs_solid", imgGrad, imgQuad, false)
			px, py := int(39*scale), int(40*scale)
			gQ, gP, gG := imgQuad.RGBAAt(px, py), imgPath.RGBAAt(px, py), imgGrad.RGBAAt(px, py)
			if gQ == wantBg || gP == wantBg || gG == wantBg {
				t.Fatalf("%s (39,40) unexpectedly white: quad=%v path=%v grad=%v", sPrefix, gQ, gP, gG)
			}
		})

		// 2. P1-R1-02: Flat ellipse (24 x 2^-7, Width=32) has zero miter spikes past outer envelope <= 81.
		for _, fc := range []struct {
			name  string
			rx    float32
			ry    float32
			join  LineJoin
			brush Brush
			swap  bool
		}{
			{"miter", 24, 0x1p-7, JoinMiter, blue, false},
			{"bevel", 24, 0x1p-7, JoinBevel, blue, false},
			{"grad", 24, 0x1p-7, JoinMiter, sameBlueGrad, false},
			{"swapped", 0x1p-7, 24, JoinMiter, blue, true},
		} {
			t.Run(sPrefix+"/flat_ellipse_"+fc.name, func(t *testing.T) {
				img := renderShot(t, 120, 120, scale, func(p *Painter) {
					p.StrokeEllipse(40, 40, fc.rx, fc.ry, Stroke{Width: 32, Join: fc.join}, fc.brush)
				})
				_, _, maxX, maxY, count := fgBounds(img)
				if count == 0 {
					t.Fatal("flat ellipse produced empty foreground")
				}
				limit := int(81 * scale)
				if !fc.swap && maxX > limit {
					t.Errorf("%s maxX=%d > %d (miter spike)", fc.name, maxX, limit)
				}
				if fc.swap && maxY > limit {
					t.Errorf("%s maxY=%d > %d (miter spike)", fc.name, maxY, limit)
				}
				farX, farY := int(90*scale), int(40*scale)
				if fc.swap {
					farX, farY = int(40*scale), int(90*scale)
				}
				if got := img.RGBAAt(farX, farY); got != wantBg {
					t.Errorf("%s far pixel (%d,%d) = %v, want %v (transparent/bg)", fc.name, farX, farY, got, wantBg)
				}
			})
		}

		// 3. P1-R1-03 + R3 Blocking #4 & P2: Tiny positive closed circle (r=2^-34) & unequal oval (2^-34 x 2^-35)
		// fall back to solid outer disc under rotated ClipRect slow paths (verified zero foreground Quad) & gradients.
		tinyR := float32(0x1p-34)
		rotClip := func(draw func(*Painter)) func(*Painter) {
			return func(p *Painter) {
				p.Save()
				p.Translate(40, 40)
				p.Rotate(math.Pi / 4)
				p.ClipRect(-60, -60, 120, 120, func() { draw(p) })
				p.Restore()
			}
		}
		for _, tc := range []struct {
			name     string
			slowMask bool
			draw     func(*Painter)
		}{
			{"fast_butt", false, func(p *Painter) { p.StrokeCircle(40, 40, tinyR, Stroke{Width: 32, Cap: CapButt}, blue) }},
			{"clip_butt", true, rotClip(func(p *Painter) { p.StrokeCircle(0, 0, tinyR, Stroke{Width: 32, Cap: CapButt}, blue) })},
			{"clip_round", true, rotClip(func(p *Painter) { p.StrokeCircle(0, 0, tinyR, Stroke{Width: 32, Cap: CapRound}, blue) })},
			{"clip_square", true, rotClip(func(p *Painter) { p.StrokeCircle(0, 0, tinyR, Stroke{Width: 32, Cap: CapSquare}, blue) })},
			{"grad_butt", false, func(p *Painter) { p.StrokeCircle(40, 40, tinyR, Stroke{Width: 32, Cap: CapButt}, sameBlueGrad) }},
			{"grad_square", false, func(p *Painter) { p.StrokeCircle(40, 40, tinyR, Stroke{Width: 32, Cap: CapSquare}, sameBlueGrad) }},
			{"ellipse_equal_clip", true, rotClip(func(p *Painter) { p.StrokeEllipse(0, 0, tinyR, tinyR, Stroke{Width: 32, Cap: CapButt}, blue) })},
			{"oval_unequal_clip_butt", true, rotClip(func(p *Painter) { p.StrokeEllipse(0, 0, tinyR, tinyR*0.5, Stroke{Width: 32, Cap: CapButt}, blue) })},
			{"oval_unequal_clip_round", true, rotClip(func(p *Painter) { p.StrokeEllipse(0, 0, tinyR, tinyR*0.5, Stroke{Width: 32, Cap: CapRound}, blue) })},
			{"oval_unequal_clip_square", true, rotClip(func(p *Painter) { p.StrokeEllipse(0, 0, tinyR, tinyR*0.5, Stroke{Width: 32, Cap: CapSquare}, blue) })},
			{"oval_unequal_grad_butt", false, func(p *Painter) {
				p.StrokeEllipse(40, 40, tinyR, tinyR*0.5, Stroke{Width: 32, Cap: CapButt}, sameBlueGrad)
			}},
			{"oval_unequal_grad_square", false, func(p *Painter) {
				p.StrokeEllipse(40, 40, tinyR, tinyR*0.5, Stroke{Width: 32, Cap: CapSquare}, sameBlueGrad)
			}},
		} {
			t.Run(sPrefix+"/tiny_circle_"+tc.name, func(t *testing.T) {
				wantDisc := renderShot(t, 80, 80, scale, func(p *Painter) {
					p.FillCircle(40, 40, 16, blue)
				})
				v := newView(func(*Cx) Element {
					return Canvas(tc.draw).Width(80).Height(80).Background(White)
				})
				hd := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
				defer hd.Close()
				if tc.slowMask {
					sc := sceneOf(hd)
					if rasters(hd) == 0 || len(sc.Masks) == 0 || len(sc.Quads) > 1 {
						t.Fatalf("%s expected solid mask slow path (0 fg quads), got rasters=%d masks=%d quads=%d",
							tc.name, rasters(hd), len(sc.Masks), len(sc.Quads))
					}
				}
				img := renderHeadlessOffscreen(t, hd)
				assertStrokePixelsMatch(t, sPrefix+"/tiny_circle_"+tc.name, img, wantDisc, false)
				if got := img.RGBAAt(int(40*scale), int(40*scale)); got != wantBlue {
					t.Errorf("center = %v, want %v", got, wantBlue)
				}
				if got := img.RGBAAt(int(58*scale), int(40*scale)); got != wantBg {
					t.Errorf("outer = %v, want %v", got, wantBg)
				}
			})
		}

		// 4. DE-02: Partial ULP folding preserves visible left r=8 rounded corners at w=0x1p28.
		t.Run(sPrefix+"/partial_rounded_rect_ulp", func(t *testing.T) {
			img := renderShot(t, 80, 80, scale, func(p *Painter) {
				p.FillRoundedRect(20, 20, 0x1p28, 40, 8, sameBlueGrad)
			})
			if got := img.RGBAAt(int(20*scale), int(20*scale)); got != wantBg {
				t.Errorf("top-left rounded outer corner (20,20) = %v, want %v", got, wantBg)
			}
			if got := img.RGBAAt(int(28*scale), int(28*scale)); got != wantBlue {
				t.Errorf("inside rounded corner (28,28) = %v, want %v", got, wantBlue)
			}
			if got := img.RGBAAt(int(40*scale), int(40*scale)); got != wantBlue {
				t.Errorf("interior (40,40) = %v, want %v", got, wantBlue)
			}
		})

		// 5. R3 Blocking #1: Anisotropically scaled tiny-user-radius ring keeps visible hollow center.
		for _, ac := range []struct {
			name string
			draw func(*Painter)
		}{
			{"circle_color", func(p *Painter) { p.StrokeCircle(0, 0, 0x1p-21, Stroke{Width: 0x1p-23}, blue) }},
			{"circle_grad", func(p *Painter) { p.StrokeCircle(0, 0, 0x1p-21, Stroke{Width: 0x1p-23}, sameBlueGrad) }},
			{"ellipse_equal_color", func(p *Painter) { p.StrokeEllipse(0, 0, 0x1p-21, 0x1p-21, Stroke{Width: 0x1p-23}, blue) }},
		} {
			t.Run(sPrefix+"/aniso_hollow_"+ac.name, func(t *testing.T) {
				img := renderShot(t, 80, 80, scale, func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(0x1p25, 0x1p24)
					ac.draw(p)
					p.Restore()
				})
				if got := img.RGBAAt(int(40*scale), int(40*scale)); got != wantBg {
					t.Errorf("%s center (40,40) = %v, want white hollow interior %v", ac.name, got, wantBg)
				}
				if got := img.RGBAAt(int(56*scale), int(40*scale)); got != wantBlue {
					t.Errorf("%s ring (56,40) = %v, want blue %v", ac.name, got, wantBlue)
				}
			})
		}

		// 6. R3 Blocking #3: Wide negative-origin strokes fall back cleanly and paint visible right border at (2, 40).
		for _, wc := range []struct {
			name string
			draw func(*Painter)
			grad func(*Painter)
		}{
			{
				"rounded_rect",
				func(p *Painter) { p.StrokeRoundedRect(-0x1p28, 20, 0x1p28, 40, 8, Stroke{Width: 8}, blue) },
				func(p *Painter) {
					p.StrokeRoundedRect(-0x1p28, 20, 0x1p28, 40, 8, Stroke{Width: 8}, sameBlueGrad)
				},
			},
			{
				"rect",
				func(p *Painter) { p.StrokeRect(-0x1p28, 20, 0x1p28, 40, Stroke{Width: 8}, blue) },
				func(p *Painter) { p.StrokeRect(-0x1p28, 20, 0x1p28, 40, Stroke{Width: 8}, sameBlueGrad) },
			},
		} {
			t.Run(sPrefix+"/wide_neg_origin_"+wc.name, func(t *testing.T) {
				imgSolid := renderShot(t, 80, 80, scale, wc.draw)
				imgGrad := renderShot(t, 80, 80, scale, wc.grad)
				assertStrokePixelsMatch(t, sPrefix+"/wide_neg_origin_"+wc.name, imgSolid, imgGrad, false)
				if got := imgSolid.RGBAAt(int(2*scale), int(40*scale)); got != wantBlue {
					t.Errorf("%s right stroke (2,40) = %v, want %v", wc.name, got, wantBlue)
				}
			})
		}
	}

	// 7. R3 Blocking #2: Composite rotated + extreme-aspect linear gradient on 128x128 scale=1 GPU render.
	t.Run("scale=1/composite_linear_grad_has_user_dir", func(t *testing.T) {
		red, pureBlue := RGB(0xff0000), RGB(0x0000ff)
		img := renderShot(t, 128, 128, 1, func(p *Painter) {
			p.Save()
			p.Scale(3, 0x1p32)
			p.Rotate(0x1p-30)
			p.Scale(0x1p14, 0x1p-46)
			g := LinearGradient(0, 0, 0x1p-10, 0, Stop(0, red), Stop(1, pureBlue))
			p.FillRect(0, 0, 0x1p-10, 0x1p20, g)
			p.Restore()
		})
		px := img.RGBAAt(24, 64)
		if px.R < 100 || px.R > 155 || px.B < 100 || px.B > 155 || px.G > 10 {
			t.Fatalf("GPU pixel (24,64) = %v, want ~0.51 red/blue mix", px)
		}
	})

	// 8. R4 Unified Convergence GPU checks across scale=1 and scale=2 (P1-R3-01, P1-R3-02, P1-R3-03).
	for _, scale := range []float32{1, 2} {
		sPrefix := fmt.Sprintf("scale=%.0f", scale)

		// P1-R3-01: Power-of-two StrokeInUserSpace rescaling for extreme zoom & symmetric extreme shrink.
		for _, pc := range []struct {
			name string
			sx   float32
			sy   float32
			r    float32
			w    float32
		}{
			{"high_zoom_aniso_ring", 0x1p38, 0x1p37, 0x1p-34, 0x1p-36},
			{"low_zoom_aniso_ring", 0x1p-20, 0x1p-21, 0x1p24, 0x1p22},
		} {
			t.Run(sPrefix+"/r4_"+pc.name, func(t *testing.T) {
				draw := func(br Brush) func(*Painter) {
					return func(p *Painter) {
						p.Save()
						p.Translate(40, 40)
						p.Scale(pc.sx, pc.sy)
						p.StrokeCircle(0, 0, pc.r, Stroke{Width: pc.w}, br)
						p.Restore()
					}
				}
				imgSolid := renderShot(t, 80, 80, scale, draw(blue))
				imgGrad := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
				assertStrokePixelsMatch(t, sPrefix+"/r4_"+pc.name, imgSolid, imgGrad, false)
				if got := imgSolid.RGBAAt(int(40*scale), int(40*scale)); got != wantBg {
					t.Errorf("center (40,40) = %v, want white hollow interior %v", got, wantBg)
				}
				if got := imgSolid.RGBAAt(int(24*scale), int(40*scale)); got != wantBlue {
					t.Errorf("ring (24,40) = %v, want blue %v", got, wantBlue)
				}
			})
		}

		// P1-R3-02: Physical diameter > 1e-6 unequal-radii oval renders true ellipse (X=32, Y=10) not disc.
		t.Run(sPrefix+"/r4_aniso_unequal_oval", func(t *testing.T) {
			draw := func(br Brush) func(*Painter) {
				return func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(0x1p25, 0x1p24)
					p.StrokeEllipse(0, 0, 0x1p-21, 0x1p-23, Stroke{Width: 0x1p-20}, br)
					p.Restore()
				}
			}
			imgSolid := renderShot(t, 80, 80, scale, draw(blue))
			imgGrad := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
			assertStrokePixelsMatch(t, sPrefix+"/r4_aniso_unequal_oval", imgSolid, imgGrad, false)
			if got := imgSolid.RGBAAt(int(40*scale), int(48*scale)); got != wantBlue {
				t.Errorf("oval interior (40,48) = %v, want blue %v", got, wantBlue)
			}
			if got := imgSolid.RGBAAt(int(40*scale), int(49*scale)); got.R > 16 || got.B < 190 {
				t.Errorf("bottom edge (40,49) = %v, want high-coverage blue", got)
			}
			if got := imgSolid.RGBAAt(int(40*scale), int(53*scale)); got != wantBg {
				t.Errorf("outside Y=50 at (40,53) = %v, want white %v", got, wantBg)
			}
			_, _, maxX, maxY, _ := fgBounds(imgSolid)
			if maxX < int(71*scale) || maxY > int(51*scale) {
				t.Errorf("unexpected ellipse bounds maxX=%d (<%d) maxY=%d (>%d)", maxX, int(71*scale), maxY, int(51*scale))
			}
		})

		// P1-R3-03: Huge 2^28 wide strokes fall back cleanly and paint left borders matching path ref.
		for _, hc := range []struct {
			name string
			x    float32
			w    float32
			r    float32
			inX  int
			outX int
		}{
			{"rect_34_2p28m16", 34, 0x1p28 - 16, 0, 34, 24},
			{"rect_56_2p28m64", 56, 0x1p28 - 64, 0, 56, 46},
			{"rrect_34_2p28m16", 34, 0x1p28 - 16, 8, 34, 24},
			{"rrect_56_2p28m64", 56, 0x1p28 - 64, 8, 56, 46},
		} {
			t.Run(sPrefix+"/r4_"+hc.name, func(t *testing.T) {
				draw := func(br Brush) func(*Painter) {
					return func(p *Painter) {
						if hc.r == 0 {
							p.StrokeRect(hc.x, 20, hc.w, 40, Stroke{Width: 16}, br)
						} else {
							p.StrokeRoundedRect(hc.x, 20, hc.w, 40, hc.r, Stroke{Width: 16}, br)
						}
					}
				}
				imgSolid := renderShot(t, 80, 80, scale, draw(blue))
				imgGrad := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
				assertStrokePixelsMatch(t, sPrefix+"/r4_"+hc.name, imgSolid, imgGrad, false)
				if got := imgSolid.RGBAAt(int(float32(hc.inX)*scale), int(40*scale)); got != wantBlue {
					t.Errorf("left border (%d,40) = %v, want %v", hc.inX, got, wantBlue)
				}
				if got := imgSolid.RGBAAt(int(float32(hc.outX)*scale), int(40*scale)); got != wantBg {
					t.Errorf("outside left (%d,40) = %v, want %v", hc.outX, got, wantBg)
				}
			})
		}
	}
}

func TestCanvasR5FinalConvergenceGPU(t *testing.T) {
	blue, red := RGB(0x0033cc), RGB(0xff0000)
	sameBlueGrad := LinearGradient(0, 0, 80, 80, Stop(0, blue), Stop(1, blue))
	gradRB := LinearGradient(32, 40, 48, 40, Stop(0, red), Stop(1, blue))
	wantBg := color.RGBA{255, 255, 255, 255}
	wantBlue := color.RGBA{0, 0x33, 0xcc, 255}
	renderShot := func(t *testing.T, w, h int, scale float32, fn func(*Painter)) *image.RGBA {
		t.Helper()
		v := newView(func(*Cx) Element {
			return Canvas(fn).Width(float32(w)).Height(float32(h)).Background(White)
		})
		hd := NewHeadless(v, HeadlessOptions{Width: float32(w), Height: float32(h), Scale: scale})
		defer hd.Close()
		return renderHeadlessOffscreen(t, hd)
	}

	for _, scale := range []float32{1, 2} {
		sPrefix := fmt.Sprintf("scale=%.0f", scale)

		// T01: Scale(512, 1024) tiny ellipse keeps full stroke (solid == sameBlueGrad & R->B grad).
		t.Run(sPrefix+"/T01_scale_512_1024_tiny_ellipse", func(t *testing.T) {
			draw := func(br Brush) func(*Painter) {
				return func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(512, 1024)
					p.StrokeEllipse(0, 0, 0x1p-32, 0x1p-30, Stroke{Width: 0x1p-5}, br)
					p.Restore()
				}
			}
			imgS := renderShot(t, 80, 80, scale, draw(blue))
			imgG := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
			assertStrokePixelsMatch(t, sPrefix+"/T01", imgS, imgG, false)
			if got := imgS.RGBAAt(int(40*scale), int(40*scale)); got != wantBlue {
				t.Errorf("T01 center = %v, want %v", got, wantBlue)
			}
			if got := imgS.RGBAAt(int(40*scale), int(52*scale)); got != wantBlue {
				t.Errorf("T01 tip = %v, want %v", got, wantBlue)
			}
			if got := imgS.RGBAAt(int(55*scale), int(40*scale)); got != wantBg {
				t.Errorf("T01 outer = %v, want %v", got, wantBg)
			}
		})

		// T02: Scale(2, 1) flat ellipse rx=2^-21, ry=2^-51, W=16.
		t.Run(sPrefix+"/T02_flat_ellipse", func(t *testing.T) {
			draw := func(br Brush) func(*Painter) {
				return func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(2, 1)
					p.StrokeEllipse(0, 0, 0x1p-21, 0x1p-51, Stroke{Width: 16}, br)
					p.Restore()
				}
			}
			imgS := renderShot(t, 80, 80, scale, draw(blue))
			imgG := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
			assertStrokePixelsMatch(t, sPrefix+"/T02", imgS, imgG, false)
			if got := imgS.RGBAAt(int(40*scale), int(40*scale)); got != wantBlue {
				t.Errorf("T02 center = %v, want %v", got, wantBlue)
			}
			if got := imgS.RGBAAt(int(40*scale), int(52*scale)); got != wantBg {
				t.Errorf("T02 outer = %v, want %v", got, wantBg)
			}
		})

		// T03: Scale(2^-20, 2^-21) diagonal CapSquare keeps 45-degree tangent covering (60,40).
		t.Run(sPrefix+"/T03_shrink_diagonal_cap_square", func(t *testing.T) {
			img := renderShot(t, 80, 80, scale, func(p *Painter) {
				p.Save()
				p.Translate(40, 40)
				p.Scale(0x1p-20, 0x1p-21)
				p.StrokeLine(0, 0, 0x1p-12, 0x1p-12, Stroke{Width: 0x1p25, Cap: CapSquare}, blue)
				p.Restore()
			})
			if got := img.RGBAAt(int(58*scale), int(40*scale)); got != wantBlue {
				t.Errorf("T03 (58,40) = %v, want %v", got, wantBlue)
			}
			if got := img.RGBAAt(int(60*scale), int(40*scale)); got.R > 40 || got.B < 200 {
				t.Errorf("T03 (60,40) = %v, want high-coverage blue", got)
			}
		})

		// T09 & T10: Huge canceling offset x=0x1p60 + Translate(-0x1p60, 0), with and without ScaleEffect(2).
		for _, scaleEff := range []float32{1, 2} {
			for _, sc := range []struct {
				name  string
				origX float32
				outX  int
				outX2 int
				draw  func(*Painter, Brush)
			}{
				{"StrokeRect", 0.5, 52, 60, func(p *Painter, br Brush) { p.StrokeRect(0x1p60, 20, 40, 40, Stroke{Width: 16}, br) }},
				{"StrokeCircle", 0.5, 32, 24, func(p *Painter, br Brush) { p.StrokeCircle(0x1p60, 40, 20, Stroke{Width: 16}, br) }},
				{"StrokeLineV", 0, 12, 20, func(p *Painter, br Brush) { p.StrokeLine(0x1p60, 20, 0x1p60, 60, Stroke{Width: 16}, br) }},
			} {
				label := fmt.Sprintf("%s/T09_T10_scaleEff=%.0f_%s", sPrefix, scaleEff, sc.name)
				t.Run(label, func(t *testing.T) {
					renderCancel := func(br Brush) *image.RGBA {
						v := newView(func(*Cx) Element {
							cv := Canvas(func(p *Painter) {
								p.Save()
								p.Translate(-0x1p60, 0)
								sc.draw(p, br)
								p.Restore()
							}).Width(80).Height(80).Background(White)
							if scaleEff != 1 {
								return Div().Width(80).Height(80).ScaleEffect(scaleEff).EffectOrigin(sc.origX, sc.origX).Child(cv)
							}
							return cv
						})
						h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
						defer h.Close()
						return renderHeadlessOffscreen(t, h)
					}
					imgQ := renderCancel(blue)
					imgP := renderCancel(sameBlueGrad)
					assertStrokePixelsMatch(t, label, imgQ, imgP, false)
					outX := sc.outX
					if scaleEff == 2 {
						outX = sc.outX2
					}
					if got := imgQ.RGBAAt(int(float32(outX)*scale), int(40*scale)); got != wantBg {
						t.Errorf("%s outer (%d,40) = %v, want white %v", label, outX, got, wantBg)
					}
				})
			}
		}

		// T12: StrokeRect(-16777230,-16777230, 33554460,33554460, W:33554400) -> [-30,30]^2 inner hole with zero 4px translucent band at x=28..31.
		t.Run(sPrefix+"/T12_no_4px_translucent_band", func(t *testing.T) {
			draw := func(br Brush) func(*Painter) {
				return func(p *Painter) {
					p.StrokeRect(-16777230, -16777230, 33554460, 33554460, Stroke{Width: 33554400}, br)
				}
			}
			imgS := renderShot(t, 80, 80, scale, draw(blue))
			imgG := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
			assertStrokePixelsMatch(t, sPrefix+"/T12", imgS, imgG, false)
			y := int(10 * scale)
			for _, x := range []int{28, 29} {
				if got := imgS.RGBAAt(int(float32(x)*scale), y); got != wantBg {
					t.Errorf("T12 inside hole x=%d = %v, want white %v", x, got, wantBg)
				}
			}
			for _, x := range []int{30, 31} {
				if got := imgS.RGBAAt(int(float32(x)*scale), y); got != wantBlue {
					t.Errorf("T12 stroke x=%d = %v, want blue %v", x, got, wantBlue)
				}
			}
		})

		// T13: Oversized circle (-33554390, 0, 33554430) must reject analytic Quad and stay clean.
		t.Run(sPrefix+"/T13_oversized_circle_fallback", func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.FillCircle(-33554390, 0, 33554430, blue)
				}).Width(80).Height(80).Background(White)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
			defer h.Close()
			sc := sceneOf(h)
			if len(sc.Quads) > 1 || rasters(h) == 0 {
				t.Fatalf("T13 expected path fallback (<=1 bg quad), got quads=%d rasters=%d", len(sc.Quads), rasters(h))
			}
			_ = renderHeadlessOffscreen(t, h)
		})

		// T14: Analytic large circle (-6360, 2^21+30, 2^21) FillCircle & StrokeCircle vs exact analytical circle distance.
		for _, stroked := range []bool{false, true} {
			name := fmt.Sprintf("%s/T14_analytic_circle_stroke=%v", sPrefix, stroked)
			t.Run(name, func(t *testing.T) {
				v := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						if stroked {
							p.StrokeCircle(-6360, 0x1p21+30, 0x1p21, Stroke{Width: 4}, blue)
						} else {
							p.FillCircle(-6360, 0x1p21+30, 0x1p21, blue)
						}
					}).Width(80).Height(80).Background(White)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
				defer h.Close()
				sc := sceneOf(h)
				if len(sc.Quads) != 2 || rasters(h) != 0 {
					t.Fatalf("%s expected 2 quads (bg + analytic circle), got quads=%d rasters=%d", name, len(sc.Quads), rasters(h))
				}
				imgGPU := renderHeadlessOffscreen(t, h)

				wPx, hPx := int(80*scale), int(80*scale)
				cxP, cyP, rP := -6360.0*float64(scale), (float64(0x1p21)+30.0)*float64(scale), float64(0x1p21)*float64(scale)
				hwP := 2.0 * float64(scale)
				maxDiff := 0
				var maxAt string
				for y := range hPx {
					for x := range wPx {
						d := math.Hypot(float64(x)+0.5-cxP, float64(y)+0.5-cyP) - rP
						var cov float64
						if stroked {
							outer := min(1, max(0, 0.5-(d-hwP)))
							inner := min(1, max(0, 0.5-(d+hwP)))
							cov = outer - min(outer, inner)
						} else {
							cov = min(1, max(0, 0.5-d))
						}
						want := color.RGBA{
							R: uint8(math.Round(255 * (1 - cov))),
							G: uint8(math.Round(51*cov + 255*(1-cov))),
							B: uint8(math.Round(204*cov + 255*(1-cov))),
							A: 255,
						}
						got := imgGPU.RGBAAt(x, y)
						diff := max(absDiffU8(got.R, want.R), absDiffU8(got.G, want.G), absDiffU8(got.B, want.B), absDiffU8(got.A, want.A))
						if diff > maxDiff {
							maxDiff = diff
							maxAt = fmt.Sprintf("(%d,%d) got=%v want=%v cov=%.4f", x, y, got, want, cov)
						}
					}
				}
				if maxDiff > 3 {
					t.Fatalf("%s diverged from exact analytic circle coverage: maxDiff=%d at %s", name, maxDiff, maxAt)
				}
			})
		}
		t.Run(sPrefix+"/T14_analytic_circle_mask_and_layer", func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Div().Width(80).Height(80).Background(White).Child(
					Div().Padding(10).Child(
						Div().Width(60).Height(60).Radius(12).OverflowHidden().Opacity(0.5).Child(
							Canvas(func(p *Painter) {
								p.FillCircle(-6360, 0x1p21+30, 0x1p21, blue)
								p.FillRect(30, 48, 8, 8, RGB(0xff0000)) // overlap keeps Opacity layer non-elided
							}).Width(60).Height(60),
						),
					),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
			defer h.Close()
			sc := sceneOf(h)
			if len(sc.ClipMasks) == 0 || len(sc.Layers) == 0 || rasters(h) != 0 {
				t.Fatalf("expected rounded ClipMask + Opacity layer + 0 rasters, got masks=%d layers=%d rasters=%d",
					len(sc.ClipMasks), len(sc.Layers), rasters(h))
			}
			img := renderHeadlessOffscreen(t, h)
			// Inside rounded clip and below upper circle arc (~y=50), away from red overlap rect, blends 50% blue over white.
			if px := img.RGBAAt(int(20*scale), int(60*scale)); px.R < 110 || px.R > 145 || px.B < 210 {
				t.Errorf("masked/layered circle interior (20,60) = %v, want ~50%% blue over white", px)
			}
			// Outer rounded corner outside clip at (11,11) must stay pure white.
			if got := img.RGBAAt(int(11*scale), int(11*scale)); got != wantBg {
				t.Errorf("outside rounded clip corner (11,11) = %v, want white %v", got, wantBg)
			}
		})

		// T15: ScaleEffect(2^19) half-pixel clip boundary must preserve rightmost pixel column coverage.
		t.Run(sPrefix+"/T15_scaleEffect_half_pixel_clip", func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Div().Width(80).Height(80).ScaleEffect(0x1p19).EffectOrigin(0.5, 0.5).Child(Canvas(func(p *Painter) {
					p.Translate(40, 40)
					p.FillRect(float32(39.5/0x1p19), -float32(20/0x1p19), float32(2/0x1p19), float32(40/0x1p19), blue)
				}).Width(80).Height(80).Background(White))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
			defer h.Close()
			img := renderHeadlessOffscreen(t, h)
			col := int(80*scale) - 1
			if got := img.RGBAAt(col, int(40*scale)); got == wantBg {
				t.Errorf("T15 rightmost pixel (%d,%d) is white %v, lost coverage on half-pixel clip", col, int(40*scale), got)
			}
		})

		// T16: Dual 2^-34 and thin 2^-34 x 32 rects match between Color and Gradient across Joins/Rotate/Aniso.
		for _, tc := range []struct {
			name   string
			w, h   float32
			x, y   float32
			width  float32
			join   LineJoin
			rotate float32
			sx, sy float32
		}{
			{"dual_miter", 0x1p-34, 0x1p-34, 40, 40, 32, JoinMiter, 0, 1, 1},
			{"dual_round", 0x1p-34, 0x1p-34, 40, 40, 32, JoinRound, 0, 1, 1},
			{"dual_bevel", 0x1p-34, 0x1p-34, 40, 40, 32, JoinBevel, 0, 1, 1},
			{"thin_miter", 0x1p-34, 32, 40, 24, 16, JoinMiter, 0, 1, 1},
			{"thin_bevel", 0x1p-34, 32, 40, 24, 16, JoinBevel, 0, 1, 1},
			{"thin_aniso", 0x1p-34, 32, 0, -16, 16, JoinMiter, 0, 2, 1},
			{"thin_rot", 0x1p-34, 32, 0, -16, 16, JoinMiter, 0.7, 1, 1},
		} {
			t.Run(sPrefix+"/T16_"+tc.name, func(t *testing.T) {
				draw := func(br Brush) func(*Painter) {
					return func(p *Painter) {
						p.Save()
						if tc.rotate != 0 || tc.sx != 1 || tc.sy != 1 {
							p.Translate(40, 40)
							if tc.rotate != 0 {
								p.Rotate(tc.rotate)
							}
							p.Scale(tc.sx, tc.sy)
						}
						p.StrokeRect(tc.x, tc.y, tc.w, tc.h, Stroke{Width: tc.width, Join: tc.join}, br)
						p.Restore()
					}
				}
				imgS := renderShot(t, 80, 80, scale, draw(blue))
				imgG := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
				assertStrokePixelsMatch(t, sPrefix+"/T16_"+tc.name, imgS, imgG, false)
				_ = renderShot(t, 80, 80, scale, draw(gradRB))
			})
		}

		// T17: True zero-length open lines preserve ADR-093 cap semantics across Color & Gradient.
		for _, ccap := range []LineCap{CapButt, CapRound, CapSquare} {
			t.Run(fmt.Sprintf("%s/T17_zero_line_cap=%d", sPrefix, ccap), func(t *testing.T) {
				draw := func(br Brush) func(*Painter) {
					return func(p *Painter) {
						p.StrokeLine(40, 40, 40, 40, Stroke{Width: 16, Cap: ccap}, br)
					}
				}
				imgS := renderShot(t, 80, 80, scale, draw(blue))
				imgG := renderShot(t, 80, 80, scale, draw(sameBlueGrad))
				if ccap == CapButt {
					if _, _, _, _, cnt := fgBounds(imgS); cnt != 0 {
						t.Errorf("T17 CapButt expected blank canvas, got %d fg pixels", cnt)
					}
					if _, _, _, _, cnt := fgBounds(imgG); cnt != 0 {
						t.Errorf("T17 CapButt grad expected blank canvas, got %d fg pixels", cnt)
					}
					return
				}
				assertStrokePixelsMatch(t, fmt.Sprintf("%s/T17_cap=%d", sPrefix, ccap), imgS, imgG, false)
				if got := imgS.RGBAAt(int(40*scale), int(40*scale)); got != wantBlue {
					t.Errorf("T17 center = %v, want %v", got, wantBlue)
				}
			})
		}
	}
}
