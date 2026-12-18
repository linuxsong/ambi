package chart

import (
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/ui"
)

func TestSharedTopEdgeIsolatedAndBelowYMinGuard(t *testing.T) {
	t.Run("no_points_isolated_does_not_leak_between_area_and_line", func(t *testing.T) {
		vals := []float64{15, math.NaN(), 25, 45, 30}
		s := S("a", vals)
		c := XY("iso_guard").YDomain(0, 60).Layers(
			Areas(s).Curve(Monotone),
			Lines(s).Curve(Monotone).NoPoints(),
		)
		r, p, _ := render(t, c, 320, 180, drawState{index: -1})
		fills := r.of("fill")
		strokes := r.of("stroke")
		if len(fills) != 1 || len(strokes) != 1 {
			t.Fatalf("got fills=%d strokes=%d, want 1, 1", len(fills), len(strokes))
		}
		if got := subpaths(fills[0].cmds); got != 2 {
			t.Fatalf("area subpaths = %d, want 2 (isolated point stays in area)", got)
		}
		if got := subpaths(strokes[0].cmds); got != 1 {
			t.Fatalf("line subpaths = %d, want 1 (NoPoints drops isolated point)", got)
		}
		if near(float32(strokes[0].cmds[0].P.X), p.px[0]) {
			t.Fatalf("NoPoints line unexpectedly started at isolated px[0]=%v", p.px[0])
		}
		if !near(float32(strokes[0].cmds[0].P.X), p.px[2]) {
			t.Fatalf("NoPoints line started at %v, want px[2]=%v", strokes[0].cmds[0].P.X, p.px[2])
		}
	})

	t.Run("below_ymin_isolated_preserved_in_area_and_hover_but_dropped_in_line", func(t *testing.T) {
		vals := []float64{-5, math.NaN(), 10, 40, 20}
		s := S("a", vals)
		c := XY("ymin_guard").YMin(0).Layers(
			Areas(s).Curve(Monotone).GradientInArea(),
			Lines(s).Curve(Monotone),
		)
		r, p, m := render(t, c, 320, 180, drawState{index: -1})
		grads := r.of("gradient")
		strokes := r.of("stroke")
		if len(grads) != 1 || len(strokes) != 1 {
			t.Fatalf("got grads=%d strokes=%d, want 1, 1", len(grads), len(strokes))
		}
		if got := subpaths(grads[0].cmds); got != 2 {
			t.Fatalf("area subpaths = %d, want 2", got)
		}
		if got := subpaths(strokes[0].cmds); got != 1 || !near(float32(strokes[0].cmds[0].P.X), p.px[2]) {
			t.Fatalf("line subpaths=%d start=%v, want 1 starting at px[2]=%v", subpaths(strokes[0].cmds), strokes[0].cmds[0].P.X, p.px[2])
		}
		if !near(grads[0].h, float32(p.y.Map(-5))) {
			t.Fatalf("GradientInArea bottom = %v, want mapped(-5)=%v", grads[0].h, p.y.Map(-5))
		}
		if h := m.hover(0); h.Values[0].Value != -5 {
			t.Fatalf("hover value[0] = %v, want -5", h.Values[0].Value)
		}
	})

	t.Run("different_curves_do_not_share_top_edge", func(t *testing.T) {
		vals := []float64{10, 50, 20, 60}
		s := S("a", vals)
		c := XY("diff_curve").YDomain(0, 80).Layers(
			Areas(s).Curve(Monotone),
			Lines(s).Curve(Linear),
		)
		r, _, _ := render(t, c, 300, 160, drawState{index: -1})
		areaCmds := r.of("fill")[0].cmds
		lineCmds := r.of("stroke")[0].cmds
		hasCubic := func(cmds []shape.Cmd) bool {
			for _, cmd := range cmds {
				if cmd.Op == shape.CubicTo {
					return true
				}
			}
			return false
		}
		if !hasCubic(areaCmds) {
			t.Fatalf("Monotone area missing CubicTo: %v", areaCmds)
		}
		if hasCubic(lineCmds) {
			t.Fatalf("Linear line unexpectedly received CubicTo: %v", lineCmds)
		}
	})

	t.Run("lines_before_areas_shares_top_edge_reverse_order", func(t *testing.T) {
		vals := []float64{10, 45, 20, 55, 30}
		s := S("a", vals)
		c := XY("line_first").YDomain(0, 70).Layers(
			Lines(s).Curve(Monotone),
			Areas(s).Curve(Monotone),
		)
		r, p, m := render(t, c, 300, 160, drawState{index: -1})
		strokes := r.of("stroke")
		fills := r.of("fill")
		if len(strokes) != 1 || len(fills) != 1 {
			t.Fatalf("got strokes=%d fills=%d", len(strokes), len(fills))
		}
		direct := p.areaPath(m.series[0], Monotone, false)
		if len(fills[0].cmds) != len(direct.cmds) {
			t.Fatalf("shared area cmds=%d != direct=%d", len(fills[0].cmds), len(direct.cmds))
		}
		for i := range direct.cmds {
			if fills[0].cmds[i] != direct.cmds[i] {
				t.Fatalf("cmd[%d] mismatch: got %+v, want %+v", i, fills[0].cmds[i], direct.cmds[i])
			}
		}
	})
}

func TestVpathSealedReleaseAndFallbackPreservation(t *testing.T) {
	t.Run("sealed_area_and_line_release_cmds_and_survive_redraw", func(t *testing.T) {
		const pts = 120
		ts := times(t0, time.Second, pts)
		var ch *XYChart
		w, _ := headless(t, func() ui.Element {
			ch = Area("rel", S("a", wave(pts, 0))).XTime(ts).Curve(Monotone).Gradient().Height(200)
			return ch
		}, 480, 240)

		if ch.view == nil || ch.view.plot == nil {
			t.Fatal("chart did not lay out plot")
		}
		checked := 0
		for li, l := range ch.view.eff.layers {
			if l.kind != kAreas && l.kind != kLines {
				continue
			}
			for _, vp := range ch.view.plot.paths[li] {
				checked++
				if !vp.sealable {
					t.Fatalf("layer %d path not sealable", li)
				}
				if vp.sealed == nil {
					t.Fatalf("layer %d expected sealed path for %d-pt series", li, pts)
				}
				if vp.cmds != nil {
					t.Fatalf("layer %d expected vpath.cmds == nil after seal, got len=%d", li, len(vp.cmds))
				}
			}
		}
		if checked != 2 {
			t.Fatalf("checked %d paths, want 2 (area + line)", checked)
		}

		// Subsequent hover frame must reuse v.sealed cleanly without re-rasterizing or panicking.
		rastersBefore := w.PathRasterizations()
		n := w.Find("root/rel/plot")
		w.HoverAt(n.Bounds[0]+n.Bounds[2]*0.5, n.Bounds[1]+n.Bounds[3]*0.5)
		if !ch.view.hovering {
			t.Fatal("expected hover to hit plot")
		}
		if got := w.PathRasterizations(); got != rastersBefore {
			t.Fatalf("hover rasterized %d paths after cmds release", got-rastersBefore)
		}
	})

	t.Run("short_path_and_dashed_stroke_preserve_cmds", func(t *testing.T) {
		const shortPts = 20
		var ch *XYChart
		w, _ := headless(t, func() ui.Element {
			ch = Area("short", S("a", wave(shortPts, 0))).Curve(Monotone).Height(180)
			return ch
		}, 400, 220)

		for li, l := range ch.view.eff.layers {
			if l.kind != kAreas && l.kind != kLines {
				continue
			}
			for _, vp := range ch.view.plot.paths[li] {
				if vp.sealed != nil {
					t.Fatalf("short path layer %d unexpectedly sealed", li)
				}
				if len(vp.cmds) == 0 {
					t.Fatalf("short path layer %d lost cmds on fallback", li)
				}
			}
		}

		// Dashed stroke through painterSurface must never seal or release cmds.
		longCmds := shape.Line(
			[]float64{0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110, 120, 130, 140, 150, 160, 170, 180, 190,
				200, 210, 220, 230, 240, 250, 260, 270, 280, 290, 300, 310, 320, 330, 340, 350, 360, 370, 380, 390,
				400, 410, 420, 430, 440, 450, 460, 470, 480, 490},
			wave(50, 0), shape.Linear,
		)
		vpDash := &vpath{cmds: longCmds, sealable: true}
		hw := ui.NewHeadless(&host{mk: func() ui.Element {
			return ui.Canvas(func(p *ui.Painter) {
				painterSurface{p}.strokeSeries(vpDash, ui.Stroke{Width: 2, Dash: []float32{6, 4}}, ui.RGB(0x2563eb))
			}).Width(300).Height(150)
		}}, ui.HeadlessOptions{Width: 340, Height: 190})
		t.Cleanup(hw.Close)
		if vpDash.sealed != nil {
			t.Fatal("dashed stroke must not seal path")
		}
		if len(vpDash.cmds) != len(longCmds) {
			t.Fatalf("dashed stroke released or altered cmds: got %d, want %d", len(vpDash.cmds), len(longCmds))
		}
		if vpDash.up == nil {
			t.Fatal("dashed stroke expected fallback ui.Path to be built")
		}
		_ = w
	})
}

func TestAreaFlatBaseVsAreaBaseZeroPixelDiff(t *testing.T) {
	nan := math.NaN()
	cases := []struct {
		name string
		mk   func() *XYChart
	}{
		{
			name: "monotone_gradient_with_gaps_and_negative",
			mk: func() *XYChart {
				vals := []float64{-12, 18, 45, 30, nan, 5, nan, 22, 60, 48, 12, 35}
				for len(vals) < 80 {
					vals = append(vals, wave(80-len(vals), 0.3)...)
				}
				return Area("flat_cmp", S("a", vals)).
					Curve(Monotone).
					Gradient().
					FillOpacity(0.55).
					Height(220)
			},
		},
		{
			name: "linear_gradient_in_area_bottom_base_ymin_isolated",
			mk: func() *XYChart {
				vals := append([]float64{-5, nan, 15, 50, 35, nan, 20, 70, 40}, wave(75, 1.1)...)
				s := S("s0", vals)
				return XY("flat_cmp").YMin(0).Height(220).Layers(
					Grid().Y(),
					AxisLeft(),
					AxisBottom().Rule(),
					Areas(s).Curve(Linear).BaselineBottom().GradientInArea().FillOpacity(0.6),
					Lines(s).Curve(Linear),
				)
			},
		},
		{
			name: "step_solid_multi_run",
			mk: func() *XYChart {
				vals := append([]float64{10, 40, nan, 25, 65, 15}, wave(70, 2.0)...)
				return Area("flat_cmp", S("a", vals)).Curve(Step).Height(220)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wOpt, _ := headless(t, func() ui.Element { return tc.mk() }, 440, 260)
			checkGPU, gpuSkipErr := probeChartGPU(t, wOpt)
			if !checkGPU {
				t.Skipf("GPU offscreen RGBA check skipped: %v", gpuSkipErr)
			}

			// Reference window builds identical layout and layers, but replaces
			// kAreas/kLines with unshared shape.AreaBase + shape.Line via ui.Path.
			mRef, err := tc.mk().resolve(ui.LightTheme())
			if err != nil {
				t.Fatal(err)
			}
			var plt *plot
			wRef, _ := headless(t, func() ui.Element {
				return ui.Canvas(func(p *ui.Painter) {
					w, h := p.Size()
					s := painterSurface{p}
					if plt == nil || plt.w != w || plt.h != h {
						plt = mRef.layout(s, w, h)
					}
					drawChartWithLegacyAreaBase(mRef, s, plt)
				}).WidthFull().Height(220)
			}, 440, 260)

			imgOpt, err := wOpt.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			imgRef, err := wRef.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if imgOpt.Rect != imgRef.Rect || !bytes.Equal(imgOpt.Pix, imgRef.Pix) {
				t.Fatalf("%s: AreaFlatBase+sharedTop diverged from legacy AreaBase+Line RGBA", tc.name)
			}
		})
	}
}

func drawChartWithLegacyAreaBase(m *model, s surface, p *plot) {
	e := p.edge
	ex := e
	if m.xDomain != nil {
		ex = 0
	}
	bottom := p.bottom + e
	if m.yMin != nil && m.yDomain == nil {
		bottom = p.bottom
	}
	clip := func(draw func()) { s.ClipRect(p.left-ex, p.top-e, p.right-p.left+2*ex, bottom-p.top+e, draw) }
	for _, l := range m.layers {
		switch l.kind {
		case kGrid:
			m.drawGrid(s, p, l.grid)
		case kAxis:
			m.drawAxis(s, p, l.axis)
		case kAreas:
			clip(func() {
				for _, sr := range l.series {
					xs, ys := p.coords(sr)
					base := p.areaBase(l.bottomBase)
					bounds := areaBounds(xs, ys, base)
					vp := &vpath{cmds: shape.AreaBase(xs, ys, base, shapeCurve(l.curve)), yBounds: bounds}
					c := sr.color.WithAlpha(sr.color.A * l.opacity)
					if l.gradient {
						y0, y1 := p.top, p.bottom
						if l.areaGradient {
							y0, y1 = vp.yBounds[0], vp.yBounds[1]
						}
						s.fillSeriesGradient(vp, gradient{y0, y1, c, c.WithAlpha(0)})
					} else {
						s.fill(vp, c)
					}
				}
			})
		case kLines:
			clip(func() {
				for _, sr := range l.series {
					xs, ys := p.coords(sr)
					for i, v := range sr.values {
						if (l.noMarks || m.belowYMin(v)) && isolatedAt(sr.values, i) {
							ys[i] = math.NaN()
						}
					}
					vp := &vpath{cmds: shape.Line(xs, ys, shapeCurve(l.curve))}
					s.painter().StrokePath(vp.path(), ui.Stroke{Width: l.width, Join: ui.JoinRound, Cap: ui.CapRound}, sr.color)
					if l.points {
						m.drawDots(s, p, sr, l.pointSize)
					} else if l.isolated {
						m.drawIsolated(s, p, sr, l.pointSize)
					}
				}
			})
		}
	}
}
