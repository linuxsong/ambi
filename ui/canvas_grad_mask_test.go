package ui

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/uibridge"
)

func TestLinearGradientTilePlanAndGuardrails(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	clearColor := RGBA(0xff0000, 0)
	box := rectPath(0, 0, 200, 64)

	t.Run("empty_single_same_transparent_and_degenerate_stops", func(t *testing.T) {
		cases := []struct {
			name      string
			grad      Gradient
			opacity   float32
			wantMasks int
			wantGrad  int
			wantImgs  int
			wantColor scene.Color
		}{
			{"empty_stops", LinearGradient(0, 0, 100, 0), 1, 0, 0, 0, scene.Color{}},
			{"single_stop_solid", LinearGradient(0, 0, 100, 0, Stop(0.3, red)), 1, 1, 0, 0, toSceneColor(red, 1)},
			{"single_stop_transparent", LinearGradient(0, 0, 100, 0, Stop(0, clearColor)), 1, 0, 0, 0, scene.Color{}},
			{"two_equal_stops_solid", LinearGradient(0, 0, 100, 0, Stop(0, blue), Stop(1, blue)), 0.5, 1, 0, 0, toSceneColor(blue, 0.5)},
			{"zero_length_uses_last_sorted_stop", LinearGradient(10, 10, 10, 10, Stop(1, blue), Stop(0, red)), 1, 1, 0, 0, toSceneColor(blue, 1)},
			{"both_transparent_skips_outline", LinearGradient(0, 0, 100, 0, Stop(0, clearColor), Stop(1, RGBA(0x0000ff, 0))), 1, 0, 0, 0, scene.Color{}},
			{"zero_opacity_skips_outline", LinearGradient(0, 0, 100, 0, Stop(0, red), Stop(1, blue)), 0, 0, 0, 0, scene.Color{}},
			{"three_stops_fallback_cpu", LinearGradient(0, 0, 100, 0, Stop(0, red), Stop(0.5, RGB(0x00ff00)), Stop(1, blue)), 1, 0, 0, 1, scene.Color{}},
			{"radial_fallback_cpu", RadialGradient(50, 32, 40, Stop(0, red), Stop(1, blue)), 1, 0, 0, 1, scene.Color{}},
			{"zero_span_hard_step_fallback_cpu", LinearGradient(0, 0, 100, 0, Stop(0.5, red), Stop(0.5, blue)), 1, 0, 0, 1, scene.Color{}},
			{"steep_slope_gt_64_fallback_cpu", LinearGradient(0, 0, 1.0/65.0, 0, Stop(0, red), Stop(1, blue)), 1, 0, 0, 1, scene.Color{}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				v := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						p.FillPath(box, tc.grad)
					}).Width(200).Height(64).Opacity(tc.opacity)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 64, Scale: 1})
				defer h.Close()
				sc := sceneOf(h)
				if tc.wantMasks == 0 && len(sc.Masks) != 0 {
					t.Errorf("got %d masks, want 0", len(sc.Masks))
				}
				if tc.wantMasks > 0 && len(sc.Masks) == 0 {
					t.Errorf("expected solid Masks path, got 0")
				}
				if tc.wantGrad == 0 && len(sc.GradMasks) != 0 {
					t.Errorf("got %d gradMasks, want 0", len(sc.GradMasks))
				}
				if tc.wantImgs != len(sc.Images) {
					t.Errorf("got %d images, want %d", len(sc.Images), tc.wantImgs)
				}
				if tc.wantMasks > 0 && len(sc.Masks) > 0 && sc.Masks[0].Color != tc.wantColor {
					t.Errorf("solid fallback color = %+v, want %+v", sc.Masks[0].Color, tc.wantColor)
				}
				if tc.name == "both_transparent_skips_outline" || tc.name == "zero_opacity_skips_outline" {
					if st := uibridge.WindowPathCacheStats(h); st.Outlines != 0 || st.TileRasters != 0 || st.GradientRasters != 0 {
						t.Errorf("expected skipped shape/raster, got stats=%+v", st)
					}
				}
			})
		}
	})

	t.Run("slope_at_exact_cap_uses_grad_masks", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.FillPath(box, LinearGradient(0, 0, 1.0/paint.MaxLinearGradientTileSlope, 0, Stop(0, red), Stop(1, blue)))
			}).Width(200).Height(64)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 64, Scale: 1})
		defer h.Close()
		sc := sceneOf(h)
		if len(sc.GradMasks) == 0 || len(sc.Images) != 0 {
			t.Fatalf("slope == %d should stay on GradMasks, got gradMasks=%d images=%d",
				paint.MaxLinearGradientTileSlope, len(sc.GradMasks), len(sc.Images))
		}
	})

	t.Run("tile_range_clamping_and_transparent_tile_skip", func(t *testing.T) {
		// Gradient spans x in [64, 128] across a 256px wide bar (4 tiles of 64px):
		// tile 0 (0..64): tMax <= 0 -> clamped constant T0=0, GX=0, GY=0
		// tile 1 (64..128): active linear gradient
		// tile 2..3 (128..256): tMin >= 1 -> clamped constant T0=1, GX=0, GY=0
		wide := rectPath(0, 0, 256, 32)
		vClamp := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.FillPath(wide, LinearGradient(64, 0, 128, 0, Stop(0, red), Stop(1, blue)))
			}).Width(256).Height(32)
		})
		hClamp := NewHeadless(vClamp, HeadlessOptions{Width: 256, Height: 32, Scale: 1})
		defer hClamp.Close()
		gms := sceneOf(hClamp).GradMasks
		if len(gms) != 4 {
			t.Fatalf("got %d gradMasks across 4 tiles, want 4", len(gms))
		}
		if gms[0].T0 != 0 || gms[0].GX != 0 || gms[0].GY != 0 {
			t.Errorf("left tile not clamped to 0: %+v", gms[0])
		}
		if !(gms[1].GX > 0) {
			t.Errorf("middle tile should keep positive GX: %+v", gms[1])
		}
		for _, gm := range gms[2:] {
			if gm.T0 != 1 || gm.GX != 0 || gm.GY != 0 {
				t.Errorf("right tile not clamped to 1: %+v", gm)
			}
		}

		// When C0.A == 0, tiles with tMax <= 0 must be skipped; when C1.A == 0, tiles with tMin >= 1 must be skipped.
		vSkip := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.FillPath(wide, LinearGradient(64, 0, 128, 0, Stop(0, clearColor), Stop(1, RGBA(0x0000ff, 0))))
				p.FillPath(wide, LinearGradient(64, 0, 128, 0, Stop(0, RGBA(0xff0000, 0)), Stop(1, blue)))
			}).Width(256).Height(32)
		})
		hSkip := NewHeadless(vSkip, HeadlessOptions{Width: 256, Height: 32, Scale: 1})
		defer hSkip.Close()
		gmsSkip := sceneOf(hSkip).GradMasks
		if len(gmsSkip) != 3 {
			t.Fatalf("expected tile 0 skipped when C0.A==0 leaving 3 tiles (64..256), got %d", len(gmsSkip))
		}

		vSkipRight := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.FillPath(wide, LinearGradient(64, 0, 128, 0, Stop(0, red), Stop(1, RGBA(0x0000ff, 0))))
			}).Width(256).Height(32)
		})
		hSkipRight := NewHeadless(vSkipRight, HeadlessOptions{Width: 256, Height: 32, Scale: 1})
		defer hSkipRight.Close()
		if got := len(sceneOf(hSkipRight).GradMasks); got != 2 {
			t.Fatalf("expected tiles 2..3 skipped when C1.A==0 leaving 2 tiles (0..128), got %d", got)
		}
	})

	t.Run("oversized_tile_region_falls_back_to_cpu_images", func(t *testing.T) {
		huge := rectPath(0, 0, 70000, 40)
		v := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.FillPath(huge, LinearGradient(0, 0, 200, 0, Stop(0, red), Stop(1, blue)))
			}).Width(200).Height(40)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 40, Scale: 1})
		defer h.Close()
		sc := sceneOf(h)
		if len(sc.GradMasks) != 0 || len(sc.Images) != 1 {
			t.Fatalf("oversized TileRegion should fall back to CPU Images, got gradMasks=%d images=%d", len(sc.GradMasks), len(sc.Images))
		}
	})
}

func TestLinearGradientTilesGPUMatchesCPUReference(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	mkView := func(forceCPU bool) View {
		grad := func(x0, y0, x1, y1 float32, c0, c1 Color, off0, off1 float32) Gradient {
			if forceCPU {
				midOff := (off0 + off1) * 0.5
				mid := Color{
					R: (c0.R*c0.A + c1.R*c1.A) * 0.5,
					G: (c0.G*c0.A + c1.G*c1.A) * 0.5,
					B: (c0.B*c0.A + c1.B*c1.A) * 0.5,
					A: (c0.A + c1.A) * 0.5,
				}
				if mid.A > 0 {
					mid.R /= mid.A
					mid.G /= mid.A
					mid.B /= mid.A
				}
				return LinearGradient(x0, y0, x1, y1, Stop(off0, c0), Stop(midOff, mid), Stop(off1, c1))
			}
			return LinearGradient(x0, y0, x1, y1, Stop(off0, c0), Stop(off1, c1))
		}
		return newView(func(*Cx) Element {
			return Div().Width(200).Height(160).Radius(16).OverflowHidden().Background(White).Child(
				Canvas(func(p *Painter) {
					// 1. Color -> transparent over white background.
					p.FillPath(rectPath(8, 8, 88, 60), grad(8, 8, 96, 8, RGB(0x2563eb), RGBA(0x2563eb, 0), 0, 1))
					// 2. Custom offset range [0.25, 0.75].
					p.FillPath(rectPath(104, 8, 88, 60), grad(104, 8, 192, 68, red, blue, 0.25, 0.75))
					// 3. Affine rotate + non-uniform scale inside rounded clip.
					p.Save()
					p.Translate(48, 96)
					p.Rotate(0.35)
					p.Scale(1.8, 0.9)
					p.FillPath(rectPath(-20, -16, 60, 40), grad(-20, 0, 40, 24, RGBA(0x10b981, 0.9), RGBA(0x7c3aed, 0.6), 0, 1))
					p.Restore()
				}).Width(200).Height(160).Opacity(0.85),
			)
		})
	}
	hGPU := NewHeadless(mkView(false), HeadlessOptions{Width: 200, Height: 160, Scale: 2})
	defer hGPU.Close()
	hCPU := NewHeadless(mkView(true), HeadlessOptions{Width: 200, Height: 160, Scale: 2})
	defer hCPU.Close()
	if len(sceneOf(hGPU).GradMasks) == 0 || len(sceneOf(hGPU).Images) != 0 {
		t.Fatalf("expected GPU GradMasks path, got gradMasks=%d images=%d", len(sceneOf(hGPU).GradMasks), len(sceneOf(hGPU).Images))
	}
	if len(sceneOf(hCPU).Images) == 0 || len(sceneOf(hCPU).GradMasks) != 0 {
		t.Fatalf("expected CPU 3-stop Images path, got images=%d gradMasks=%d", len(sceneOf(hCPU).Images), len(sceneOf(hCPU).GradMasks))
	}
	imgGPU := renderHeadlessOffscreen(t, hGPU)
	imgCPU := renderHeadlessOffscreen(t, hCPU)
	maxDiff := 0
	var worstPt image.Point
	var worstA, worstB color.RGBA
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	b := imgGPU.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a, c := imgGPU.RGBAAt(x, y), imgCPU.RGBAAt(x, y)
			d := max(abs(int(a.R)-int(c.R)), abs(int(a.G)-int(c.G)), abs(int(a.B)-int(c.B)), abs(int(a.A)-int(c.A)))
			if d > maxDiff {
				maxDiff, worstPt, worstA, worstB = d, image.Pt(x, y), a, c
			}
		}
	}
	if maxDiff > 1 {
		t.Fatalf("GPU 2-stop GradMask vs CPU reference maxDiff=%d > 1 at %v: gpu=%v cpu=%v", maxDiff, worstPt, worstA, worstB)
	}
}

func TestDenseMonotoneGradientPartialClipRoundTripZeroRasters(t *testing.T) {
	const points = 10080
	// Span ~403 logical px (806 physical px at 2x), well inside TileRegion's 65,536 px bound.
	mkCurve := func(closed bool) uibridge.SealedPath {
		return uibridge.NewSealedPath(points+2, (points+2)*2, func(s uibridge.PathSink) {
			for i := range points {
				x := float32(i) * 0.04
				y := 80 + 35*float32(math.Sin(float64(i)*0.02))
				if i == 0 {
					s.MoveTo(x, y)
				} else {
					s.LineTo(x, y)
				}
			}
			if closed {
				s.LineTo(float32(points-1)*0.04, 160)
				s.LineTo(0, 160)
				s.Close()
			}
		})
	}
	line := mkCurve(false)
	area := mkCurve(true)
	v := &sealedHarnessView{line: line, area: area, gradArea: area, rounded: true}
	h := NewHeadless(v, HeadlessOptions{Width: 440, Height: 260, Scale: 2})
	defer h.Close()

	// Prewarm the partial-clip scroll band (both endpoints).
	for _, dy := range []float32{170, 24, -24} {
		if err := h.Scroll("scroll", dy); err != nil {
			t.Fatal(err)
		}
	}
	// Steady round-trip across partially clipped tiles must incur 0 rasters, 0 key misses, 0 scans.
	beforeCache := uibridge.WindowPathCacheStats(h)
	beforeDerived := uibridge.WindowDerivedCacheStats(h)
	for i, dy := range []float32{24, -24, 16, -16} {
		if err := h.Scroll("scroll", dy); err != nil {
			t.Fatalf("step %d scroll %v: %v", i, dy, err)
		}
	}
	afterCache := uibridge.WindowPathCacheStats(h)
	afterDerived := uibridge.WindowDerivedCacheStats(h)
	if afterCache.GradientRasters != 0 || afterCache.TileRasters != beforeCache.TileRasters {
		t.Fatalf("expected 0 CPU gradient rasters and 0 new tile rasters during round-trip: before=%+v after=%+v", beforeCache, afterCache)
	}
	if afterDerived.KeyMisses != beforeDerived.KeyMisses ||
		afterDerived.CommandScans != beforeDerived.CommandScans {
		t.Fatalf("expected 0 key misses and 0 scans during round-trip: before=%+v after=%+v", beforeDerived, afterDerived)
	}
}

func TestThreeStopLinearGradientKeepsCPUImagesPath(t *testing.T) {
	area := NewPath().MoveTo(0, 0).LineTo(240, 0).LineTo(240, 120).LineTo(0, 120).Close()
	grad := LinearGradient(0, 0, 240, 0,
		Stop(0, RGB(0xff0000)), Stop(0.5, RGB(0x00ff00)), Stop(1, RGB(0x0000ff)))
	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.FillPath(area, grad)
		}).Width(240).Height(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 120, Scale: 2})
	defer h.Close()
	sc := sceneOf(h)
	if len(sc.Images) != 1 || len(sc.GradMasks) != 0 {
		t.Fatalf("3-stop linear gradient expected CPU Images fallback, got images=%d gradMasks=%d",
			len(sc.Images), len(sc.GradMasks))
	}
	st := uibridge.WindowPathCacheStats(h)
	if st.GradientRasters != 1 {
		t.Fatalf("expected GradientRasters == 1, got %+v", st)
	}
}
