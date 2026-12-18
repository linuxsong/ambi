package chart

import (
	"bytes"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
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
			assertChartMatchesLegacyRGBA(t, tc.name, tc.mk, 440, 260, 220)
		})
	}
}

func assertChartMatchesLegacyRGBA(t *testing.T, label string, mk func() *XYChart, winW, winH, chartH float32) {
	t.Helper()
	wOpt, _ := headless(t, func() ui.Element { return mk() }, winW, winH)
	checkGPU, gpuSkipErr := probeChartGPU(t, wOpt)
	if !checkGPU {
		t.Skipf("GPU offscreen RGBA check skipped: %v", gpuSkipErr)
	}

	// Reference window builds identical layout and layers, but replaces
	// kAreas/kLines with unshared, unsimplified shape.AreaBase + shape.Line via ui.Path.
	mRef, err := mk().resolve(ui.LightTheme())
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
		}).WidthFull().Height(chartH)
	}, winW, winH)

	imgOpt, err := wOpt.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	imgRef, err := wRef.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	if imgOpt.Rect != imgRef.Rect || !bytes.Equal(imgOpt.Pix, imgRef.Pix) {
		for y := imgOpt.Rect.Min.Y; y < imgOpt.Rect.Max.Y; y++ {
			for x := imgOpt.Rect.Min.X; x < imgOpt.Rect.Max.X; x++ {
				if c1, c2 := imgOpt.RGBAAt(x, y), imgRef.RGBAAt(x, y); c1 != c2 {
					t.Fatalf("%s: RGBA mismatch at (%d,%d): got=%v legacy=%v", label, x, y, c1, c2)
				}
			}
		}
		t.Fatalf("%s: RGBA buffer mismatch", label)
	}
}

func TestHorizontalCollinearRulesAndGuards(t *testing.T) {
	t.Run("sparse_10080_pts_compresses_plateaus_to_endpoints", func(t *testing.T) {
		const n = 10080
		vals := make([]float64, n)
		// 10 single-point spikes in a zero plateau -> 2 + 10*3 = 32 retained points.
		for k := 1; k <= 10; k++ {
			vals[k*900] = float64(50 + k*10)
		}
		s := S("sparse", vals)
		c := Area("sparse_10k", s).Curve(Monotone).Gradient()
		r, _, m := render(t, c, 800, 240, drawState{index: -1})
		strokes := r.of("stroke")
		fills := r.of("gradient")
		if len(strokes) != 1 || len(fills) != 1 {
			t.Fatalf("got strokes=%d fills=%d", len(strokes), len(fills))
		}
		// 32 points produce 1 MoveTo + 31 CubicTo = 32 line commands; area adds 3 flat-base cmds.
		if got := len(strokes[0].cmds); got != 32 {
			t.Fatalf("sparse 10,080 line cmds = %d, want 32", got)
		}
		if got := len(fills[0].cmds); got != 35 {
			t.Fatalf("sparse 10,080 area cmds = %d, want 35", got)
		}
		if len(m.series[0].values) != n {
			t.Fatalf("original rseries.values mutated: len=%d, want %d", len(m.series[0].values), n)
		}
	})

	t.Run("guards_raw_y_step_non_ascending_and_endpoints", func(t *testing.T) {
		// 1. Nearly-equal rawY values that collapse to the exact same mapped pixel Y under a wide domain must NOT simplify.
		nearVals := []float64{100.0, 100.0 + 1e-6, 100.0}
		r, p, _ := render(t, Line("raw_y", S("a", nearVals)).YDomain(0, 1e16).Curve(Linear), 300, 160, drawState{index: -1})
		if p.y.Map(nearVals[0]) != p.y.Map(nearVals[1]) {
			t.Fatalf("expected mapped pixel Y to collide under wide YDomain")
		}
		if got := len(r.of("stroke")[0].cmds); got != 3 {
			t.Fatalf("rawY distinct values unexpectedly simplified: cmds=%d, want 3", got)
		}

		// 2. Step curve must never simplify.
		stepVals := []float64{5, 5, 5, 5, 20}
		r, _, _ = render(t, Area("step", S("a", stepVals)).Curve(Step), 300, 160, drawState{index: -1})
		// Step emits MoveTo + 2 LineTo per subsequent point = 9 line cmds, + 3 baseline cmds = 12.
		if got := len(r.of("stroke")[0].cmds); got != 9 {
			t.Fatalf("Step curve unexpectedly simplified: cmds=%d, want 9", got)
		}

		// 3. Duplicate or reversed X must fall back to full unsimplified path.
		for _, tc := range []struct {
			name string
			xs   []float64
		}{
			{"duplicate_x", []float64{0, 1, 1, 2, 3}},
			{"reversed_x", []float64{0, 2, 1, 3, 4}},
			{"nan_x", []float64{0, 1, math.NaN(), 3, 4}},
		} {
			r, _, _ = render(t, Line(tc.name, S("a", []float64{10, 10, 10, 10, 10})).XValues(tc.xs).Curve(Linear), 300, 160, drawState{index: -1})
			// nan_x produces 2 + 2 = 4 line cmds; duplicate/reversed produce 5 line cmds.
			cmds := r.of("stroke")[0].cmds
			if tc.name == "nan_x" && len(cmds) != 4 {
				t.Fatalf("%s unexpectedly simplified: cmds=%d, want 4", tc.name, len(cmds))
			}
			if tc.name != "nan_x" && len(cmds) != 5 {
				t.Fatalf("%s unexpectedly simplified: cmds=%d, want 5", tc.name, len(cmds))
			}
		}

		// 4. All-constant series simplifies to 2 endpoints for both Linear and Monotone.
		for _, cv := range []Curve{Linear, Monotone} {
			r, _, _ = render(t, Area("const", S("a", []float64{7, 7, 7, 7, 7, 7})).Curve(cv), 300, 160, drawState{index: -1})
			if got := len(r.of("stroke")[0].cmds); got != 2 {
				t.Fatalf("curve=%v constant line cmds = %d, want 2", cv, got)
			}
			if got := len(r.of("fill")[0].cmds); got != 5 {
				t.Fatalf("curve=%v constant area cmds = %d, want 5", cv, got)
			}
		}

		// 5. Start/end plateaus and length 1..6 plateaus keep exact platform ends.
		vals := []float64{5, 5, 5, 5, 20, 12, 12, 30, 8, 8, 8, 8, 8, 8, 25, 2, 2, 2}
		r, _, _ = render(t, Line("plat", S("a", vals)).Curve(Linear), 400, 160, drawState{index: -1})
		// Kept indices: [0,3] (start plat4), [4] (20), [5,6] (plat2), [7] (30), [8,13] (plat6), [14] (25), [15,17] (end plat3) => 11 pts.
		if got := len(r.of("stroke")[0].cmds); got != 11 {
			t.Fatalf("mixed plateau line cmds = %d, want 11", got)
		}
	})

	t.Run("interaction_fidelity_dots_hover_tooltip_brush_and_summary", func(t *testing.T) {
		vals := []float64{10, 10, 10, 10, 10, 40, math.NaN(), 25, math.NaN(), 15, 15, 15}
		ts := times(t0, time.Minute, len(vals))
		var brushed Range
		s := S("s0", vals)
		var ch *XYChart
		w, _ := headless(t, func() ui.Element {
			ch = XY("inter").XTime(ts).Curve(Monotone).Height(220).Layers(
				Grid().Y(),
				AxisLeft(),
				AxisBottom().Rule(),
				Areas(s).Gradient(),
				Lines(s).Points(),
				Highlight(),
				Tooltip(),
				Brush(),
			).OnBrush(func(_ *ui.Cx, r Range) { brushed = r })
			return ch
		}, 520, 260)

		// Recorder verifies drawDots still emits all 10 finite points (middle points included).
		rec, plt, m := render(t, ch, 480, 220, drawState{index: -1})
		if got := len(rec.of("circle")); got != 10 {
			t.Fatalf("drawDots circles = %d, want 10 (all finite original points)", got)
		}
		if len(plt.px) != len(vals) {
			t.Fatalf("plot.px len = %d, want %d", len(plt.px), len(vals))
		}
		if !strings.Contains(m.describe(), "12 points") {
			t.Fatalf("describe() altered point count: %q", m.describe())
		}

		// Hover directly over skipped middle index 2: hit index, hover value, and tooltip must match original index 2.
		plotNode := w.Find("root/inter/plot")
		livePlot := ch.view.plot
		midX := plotNode.Bounds[0] + livePlot.px[2]
		midY := plotNode.Bounds[1] + float32(livePlot.y.Map(10))
		w.HoverAt(midX, midY)
		if !ch.view.hovering || ch.view.hoverIdx != 2 {
			t.Fatalf("hover at skipped middle point: hovering=%v idx=%d, want true, 2", ch.view.hovering, ch.view.hoverIdx)
		}
		if h := ch.view.eff.hover(2); h.Values[0].Value != 10 {
			t.Fatalf("hover value = %v, want 10", h.Values[0].Value)
		}
		tip := w.Find("root/inter/plot/tip")
		if tip == nil {
			t.Fatal("expected tooltip at skipped middle plateau point")
		}

		// Brush across skipped middle plateau points [1..4].
		x1 := plotNode.Bounds[0] + livePlot.px[1]
		x2 := plotNode.Bounds[0] + livePlot.px[4]
		w.Drag(x1, midY, x2, midY)
		if !(brushed.From < brushed.To) {
			t.Fatalf("brush range invalid: %+v", brushed)
		}
	})
}

func TestHorizontalCollinear30FuzzZeroPixelDiff(t *testing.T) {
	rng := rand.New(rand.NewPCG(11901, 20261218))
	// Probe GPU once so non-GPU targets still run the deterministic path check, then skip GPU pixel loop cleanly.
	probeWin, _ := headless(t, func() ui.Element {
		return Area("probe", S("a", []float64{0, 1, 2, 3})).Height(180)
	}, 360, 220)
	hasGPU, gpuSkipErr := probeChartGPU(t, probeWin)

	for trial := range 30 {
		n := 24 + rng.IntN(48)
		xs := make([]float64, n)
		vals := make([]float64, n)
		curX := float64(rng.IntN(10)) - 5
		for i := range n {
			// Non-uniform strictly ascending X.
			curX += 0.25 + rng.Float64()*4.5
			xs[i] = curX
		}
		// Build plateaus of length 1..6 (including start/end plateaus), negative values, NaN gaps, and isolated points.
		idx := 0
		for idx < n {
			if idx > 0 && idx < n-1 && rng.IntN(7) == 0 {
				vals[idx] = math.NaN()
				idx++
				continue
			}
			platLen := 1 + rng.IntN(6) // 1..6
			if trial%5 == 0 && idx == 0 {
				platLen = 3 + rng.IntN(4) // force start plateau
			}
			if idx+platLen > n {
				platLen = n - idx
			}
			yVal := math.Round((rng.Float64()*140-40)*100) / 100 // negative to positive values
			for k := range platLen {
				vals[idx+k] = yVal
			}
			idx += platLen
		}
		// Force an end plateau on every 3rd trial.
		if trial%3 == 0 && n >= 4 {
			yEnd := vals[n-4]
			if math.IsNaN(yEnd) {
				yEnd = 12.5
			}
			vals[n-3], vals[n-2], vals[n-1] = yEnd, yEnd, yEnd
		}

		curve := Linear
		if trial%2 == 1 {
			curve = Monotone
		}
		useGrad := trial%3 != 0
		gradInArea := trial%4 == 0
		bottomBase := trial%5 == 0
		useYMin := trial%6 == 0
		noPoints := trial%7 == 0

		mk := func() *XYChart {
			s := S("fuzz", vals)
			al := Areas(s).Curve(curve).FillOpacity(0.55)
			if useGrad {
				if gradInArea {
					al.GradientInArea()
				} else {
					al.Gradient()
				}
			}
			if bottomBase {
				al.BaselineBottom()
			}
			ll := Lines(s).Curve(curve)
			if noPoints {
				ll.NoPoints()
			}
			c := XY(fmt.Sprintf("fuzz_%d", trial)).XValues(xs).Height(200).Layers(
				Grid().Y(),
				AxisLeft(),
				AxisBottom().Rule(),
				al,
				ll,
			)
			if useYMin {
				c.YMin(0)
			}
			return c
		}

		// Deterministic command validity sanity check (runs even without GPU).
		r, _, _ := render(t, mk(), 400, 200, drawState{index: -1})
		if len(r.of("stroke")) != 1 {
			t.Fatalf("trial %d: missing stroke op", trial)
		}

		if hasGPU {
			t.Run(fmt.Sprintf("trial_%02d", trial), func(t *testing.T) {
				assertChartMatchesLegacyRGBA(t, fmt.Sprintf("fuzz_%02d", trial), mk, 440, 240, 200)
			})
		}
	}
	if !hasGPU {
		t.Skipf("GPU offscreen Fuzz RGBA checks skipped: %v", gpuSkipErr)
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

func TestBenchmarkDensePartialScrollGeometryAndDatasets(t *testing.T) {
	v := &bareChartHost{mk: func() ui.Element { return makeDensePartialRoot(2016, false) }}
	w := ui.NewHeadless(v, ui.HeadlessOptions{Width: densePartialWinW, Height: densePartialWinH, Scale: 2})
	defer w.Close()

	scrollNode := w.Find("root/scroll")
	if scrollNode == nil {
		t.Fatal("missing root/scroll node")
	}
	vpTop := scrollNode.Bounds[1]
	vpBot := scrollNode.Bounds[1] + scrollNode.Bounds[3]

	checkPartialNineVisible := func(step string) {
		t.Helper()
		visible := 0
		for i := range densePartialRows * densePartialCols {
			n := w.Find(fmt.Sprintf("root/scroll/card%d", i))
			if n == nil {
				t.Fatalf("%s: missing card%d", step, i)
			}
			top, bot := n.Bounds[1], n.Bounds[1]+n.Bounds[3]
			if bot > vpTop && top < vpBot {
				visible++
			}
			row := i / densePartialCols
			switch row {
			case 0:
				if !(top < vpTop && bot > vpTop) {
					t.Fatalf("%s: top row card%d bounds=[%v,%v] not partially clipped at vpTop=%v", step, i, top, bot, vpTop)
				}
			case 1:
				if !(top >= vpTop && bot <= vpBot) {
					t.Fatalf("%s: mid row card%d bounds=[%v,%v] not fully inside [%v,%v]", step, i, top, bot, vpTop, vpBot)
				}
			case 2:
				if !(top < vpBot && bot > vpBot) {
					t.Fatalf("%s: bottom row card%d bounds=[%v,%v] not partially clipped at vpBot=%v", step, i, top, bot, vpBot)
				}
			default:
				if top < vpBot {
					t.Fatalf("%s: offscreen row %d card%d top=%v intruded above vpBot=%v", step, row, i, top, vpBot)
				}
			}
		}
		if visible != 9 {
			t.Fatalf("%s: visible panels = %d, want 9", step, visible)
		}
	}

	if err := w.Scroll("root/scroll", densePartialInitScroll); err != nil {
		t.Fatal(err)
	}
	checkPartialNineVisible("init_140")
	if err := w.Scroll("root/scroll", 12); err != nil {
		t.Fatal(err)
	}
	checkPartialNineVisible("oscillate_+12")
	if err := w.Scroll("root/scroll", -12); err != nil {
		t.Fatal(err)
	}
	checkPartialNineVisible("oscillate_-12")
	for step := range densePartialSteps {
		if err := w.Scroll("root/scroll", 4); err != nil {
			t.Fatal(err)
		}
		checkPartialNineVisible(fmt.Sprintf("down_step_%d", step+1))
	}

	// Verify dataset characteristics: Sparse yields massive collinear compression; Saw stays dense.
	sparse := densePartialValues(10080, 0, 0, false)
	saw := densePartialValues(10080, 0, 0, true)
	ts := times(t0, 5*time.Minute, 10080)
	recSparse, _, _ := render(t, Area("sp", S("s0", sparse)).XTime(ts).Curve(Monotone).Gradient(), 460, 320, drawState{index: -1})
	recSaw, _, _ := render(t, Area("sw", S("s0", saw)).XTime(ts).Curve(Monotone).Gradient(), 460, 320, drawState{index: -1})
	sparseCmds := len(recSparse.of("stroke")[0].cmds)
	sawCmds := len(recSaw.of("stroke")[0].cmds)
	if sparseCmds >= 200 {
		t.Fatalf("expected sparse 10,080 dataset to compress well below 200 cmds, got %d", sparseCmds)
	}
	if sawCmds != 10080 {
		t.Fatalf("expected saw 10,080 dataset to retain all 10,080 line cmds, got %d", sawCmds)
	}
}
