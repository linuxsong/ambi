package chart

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart/internal/shape"
)

func TestSharedTopEdgeIsolatedAndBelowYMinGuard(t *testing.T) {
	t.Run("no_points_isolated_does_not_leak_between_area_and_line", func(t *testing.T) {
		vals := []float64{15, math.NaN(), 25, 45, 30}
		s := S("a", vals)
		c := XY().ID("iso_guard").YDomain(0, 60).Layers(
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
		c := XY().ID("ymin_guard").YMin(0).Layers(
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
		c := XY().ID("diff_curve").YDomain(0, 80).Layers(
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
		c := XY().ID("line_first").YDomain(0, 70).Layers(
			Lines(s).Curve(Monotone),
			Areas(s).Curve(Monotone),
		)
		r, p, m := render(t, c, 300, 160, drawState{index: -1})
		strokes := r.of("stroke")
		fills := r.of("fill")
		if len(strokes) != 1 || len(fills) != 1 {
			t.Fatalf("got strokes=%d fills=%d", len(strokes), len(fills))
		}
		xs, ys := p.coords(m.series[0])
		direct := p.buildAreaPath(m.series[0], Monotone, false, xs, ys, nil)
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

func TestHorizontalCollinearRulesAndGuards(t *testing.T) {
	t.Run("sparse_10080_pts_compresses_plateaus_to_endpoints", func(t *testing.T) {
		const n = 10080
		vals := make([]float64, n)
		for k := 1; k <= 10; k++ {
			vals[k*900] = float64(50 + k*10)
		}
		c := Area(S("sparse", vals)).ID("sparse_10k").Curve(Monotone).Gradient()
		r, _, m := render(t, c, 800, 240, drawState{index: -1})
		strokes := r.of("stroke")
		fills := r.of("gradient")
		if len(strokes) != 1 || len(fills) != 1 {
			t.Fatalf("got strokes=%d fills=%d", len(strokes), len(fills))
		}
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
		nearVals := []float64{100.0, 100.0 + 1e-6, 100.0}
		r, p, _ := render(t, Line(S("a", nearVals)).ID("raw_y").YDomain(0, 1e16).Curve(Linear), 300, 160, drawState{index: -1})
		if p.y.Map(nearVals[0]) != p.y.Map(nearVals[1]) {
			t.Fatalf("expected mapped pixel Y to collide under wide YDomain")
		}
		if got := len(r.of("stroke")[0].cmds); got != 3 {
			t.Fatalf("rawY distinct values unexpectedly simplified: cmds=%d, want 3", got)
		}

		stepVals := []float64{5, 5, 5, 5, 20}
		r, _, _ = render(t, Area(S("a", stepVals)).ID("step").Curve(Step), 300, 160, drawState{index: -1})
		if got := len(r.of("stroke")[0].cmds); got != 9 {
			t.Fatalf("Step curve unexpectedly simplified: cmds=%d, want 9", got)
		}

		for _, tc := range []struct {
			name string
			xs   []float64
		}{
			{"duplicate_x", []float64{0, 1, 1, 2, 3}},
			{"reversed_x", []float64{0, 2, 1, 3, 4}},
			{"nan_x", []float64{0, 1, math.NaN(), 3, 4}},
		} {
			r, _, _ = render(t, Line(S("a", []float64{10, 10, 10, 10, 10})).ID(tc.name).XValues(tc.xs).Curve(Linear), 300, 160, drawState{index: -1})
			cmds := r.of("stroke")[0].cmds
			if tc.name == "nan_x" && len(cmds) != 4 {
				t.Fatalf("%s unexpectedly simplified: cmds=%d, want 4", tc.name, len(cmds))
			}
			if tc.name != "nan_x" && len(cmds) != 5 {
				t.Fatalf("%s unexpectedly simplified: cmds=%d, want 5", tc.name, len(cmds))
			}
		}

		for _, cv := range []Curve{Linear, Monotone} {
			r, _, _ = render(t, Area(S("a", []float64{7, 7, 7, 7, 7, 7})).ID("const").Curve(cv), 300, 160, drawState{index: -1})
			if got := len(r.of("stroke")[0].cmds); got != 2 {
				t.Fatalf("curve=%v constant line cmds = %d, want 2", cv, got)
			}
			if got := len(r.of("fill")[0].cmds); got != 5 {
				t.Fatalf("curve=%v constant area cmds = %d, want 5", cv, got)
			}
		}

		vals := []float64{5, 5, 5, 5, 20, 12, 12, 30, 8, 8, 8, 8, 8, 8, 25, 2, 2, 2}
		r, _, _ = render(t, Line(S("a", vals)).ID("plat").Curve(Linear), 400, 160, drawState{index: -1})
		if got := len(r.of("stroke")[0].cmds); got != 11 {
			t.Fatalf("mixed plateau line cmds = %d, want 11", got)
		}
	})

	t.Run("dots_and_summary_keep_all_original_points", func(t *testing.T) {
		vals := []float64{10, 10, 10, 10, 10, 40, math.NaN(), 25, math.NaN(), 15, 15, 15}
		ts := times(t0, time.Minute, len(vals))
		s := S("s0", vals)
		c := XY().ID("inter").XTime(ts).Curve(Monotone).Height(220).Layers(
			Grid().Y(),
			AxisLeft(),
			AxisBottom().Rule(),
			Areas(s).Gradient(),
			Lines(s).Points(),
			Highlight(),
			Tooltip(),
			Brush(),
		)
		rec, plt, m := render(t, c, 480, 220, drawState{index: -1})
		if got := len(rec.of("circle")); got != 10 {
			t.Fatalf("drawDots circles = %d, want 10", got)
		}
		if len(plt.px) != len(vals) {
			t.Fatalf("plot.px len = %d, want %d", len(plt.px), len(vals))
		}
		if !strings.Contains(m.describe(), "12 points") {
			t.Fatalf("describe() altered point count: %q", m.describe())
		}
	})
}

func TestHorizontalCollinear30FuzzGeom(t *testing.T) {
	rng := rand.New(rand.NewPCG(11901, 20261218))
	for trial := range 30 {
		n := 24 + rng.IntN(48)
		xs := make([]float64, n)
		vals := make([]float64, n)
		curX := float64(rng.IntN(10)) - 5
		for i := range n {
			curX += 0.25 + rng.Float64()*4.5
			xs[i] = curX
		}
		idx := 0
		for idx < n {
			if idx > 0 && idx < n-1 && rng.IntN(7) == 0 {
				vals[idx] = math.NaN()
				idx++
				continue
			}
			v := float64(rng.IntN(120) - 20)
			runLen := 1 + rng.IntN(6)
			for k := 0; k < runLen && idx < n; k++ {
				vals[idx] = v
				idx++
			}
		}
		curve := Linear
		if trial%2 == 1 {
			curve = Monotone
		}
		c := Area(S("a", vals)).XValues(xs).Curve(curve).Gradient()
		rec, p, m := render(t, c, 440, 200, drawState{index: -1})
		strokes := rec.of("stroke")
		fills := rec.of("gradient")
		if len(strokes) != 1 || len(fills) != 1 {
			t.Fatalf("trial %d: strokes=%d fills=%d", trial, len(strokes), len(fills))
		}
		xs0, ys0 := p.coords(m.series[0])
		fullLine := shape.Line(xs0, ys0, shapeCurve(curve))
		if subpaths(strokes[0].cmds) != subpaths(fullLine) {
			t.Fatalf("trial %d: simplified subpaths %d != full %d", trial, subpaths(strokes[0].cmds), subpaths(fullLine))
		}
		if len(strokes[0].cmds) > len(fullLine) {
			t.Fatalf("trial %d: simplified cmds %d > full %d", trial, len(strokes[0].cmds), len(fullLine))
		}
		if len(fills[0].cmds) < len(strokes[0].cmds) {
			t.Fatalf("trial %d: area cmds %d < line cmds %d", trial, len(fills[0].cmds), len(strokes[0].cmds))
		}
	}
}

func TestHorizontalCollinearSparseVsSaw(t *testing.T) {
	const n = 10080
	sparse := make([]float64, n)
	saw := make([]float64, n)
	for i := range n {
		if i%900 == 450 {
			sparse[i] = float64(40 + (i/900)%30)
		}
		saw[i] = float64(i % 100)
	}
	ts := times(t0, 5*time.Minute, n)
	recSparse, _, _ := render(t, Area(S("s0", sparse)).ID("sp").XTime(ts).Curve(Monotone).Gradient(), 460, 320, drawState{index: -1})
	recSaw, _, _ := render(t, Area(S("s0", saw)).ID("sw").XTime(ts).Curve(Monotone).Gradient(), 460, 320, drawState{index: -1})
	if got := len(recSparse.of("stroke")[0].cmds); got >= 200 {
		t.Fatalf("expected sparse 10,080 dataset to compress well below 200 cmds, got %d", got)
	}
	if got := len(recSaw.of("stroke")[0].cmds); got != n {
		t.Fatalf("expected saw 10,080 dataset to retain all %d line cmds, got %d", n, got)
	}
}
