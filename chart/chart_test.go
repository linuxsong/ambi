package chart

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/ui"
)

var t0 = time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)

func TestExtremeChartValues(t *testing.T) {
	for _, xs := range [][]float64{{0.25}, {0.25, 0.25}} {
		_, p, _ := render(t, XY("single").XValues(xs).Layers(AxisBottom()), 300, 100, drawState{index: -1})
		if len(p.xLabels) != 1 || p.xLabels[0] != "0.25" {
			t.Errorf("%v: labels %q", xs, p.xLabels)
		}
	}
	c := XY("wide").XValues([]float64{-1e308, 0, 1e308}).Layers(AxisBottom())
	_, p, _ := render(t, c, 300, 100, drawState{index: -1})
	if !near(p.px[0], p.left) || !near(p.px[1], (p.left+p.right)/2) || !near(p.px[2], p.right) {
		t.Errorf("x pixels %v", p.px)
	}
	pie := Pie("large", Slice("a", 1e308), Slice("b", 1e308)).PadAngle(0.02)
	w, _ := headless(t, func() ui.Element { return pie }, 500, 300)
	if v := w.Find("root/large").Value; !strings.Contains(v, "total 2e+308") || strings.Count(v, "(50%)") != 2 {
		t.Errorf("summary %q", v)
	}
	g := pie.view.geom
	for i, x := range []float32{g.cx + g.outer/2, g.cx - g.outer/2} {
		if j, ok := pie.view.m.index(g, x, g.cy); !ok || i != j {
			t.Errorf("slice %d: got %d, %v", i, j, ok)
		}
	}
}

func TestLinePreset(t *testing.T) {
	p50 := []float64{10, 20, math.NaN(), 40, 30}
	p99 := []float64{50, 60, 70, 80, 90}
	red := ui.RGB(0xff0000)
	r, p, m := render(t, Line("lat", S("p50", p50), S("p99", p99).Color(red)).XTime(times(t0, time.Minute, 5)), 400, 200, drawState{index: -1})
	strokes := r.of("stroke")
	if len(strokes) != 2 {
		t.Fatalf("strokes %d", len(strokes))
	}
	if strokes[0].color != lightPalette[0] || strokes[1].color != red || strokes[0].width != 2 {
		t.Errorf("colors %v %v width %v", strokes[0].color, strokes[1].color, strokes[0].width)
	}
	// The missing value splits p50 into two subpaths; p99 is one.
	if n := subpaths(strokes[0].cmds); n != 2 {
		t.Errorf("p50 subpaths %d", n)
	}
	if n := subpaths(strokes[1].cmds); n != 1 {
		t.Errorf("p99 subpaths %d", n)
	}
	// Points map through the scales: first at the plot's left, last at its right.
	c := strokes[1].cmds
	if !near(float32(c[0].P.X), p.left) || !near(float32(c[len(c)-1].P.X), p.right) {
		t.Errorf("x %v..%v, plot %v..%v", c[0].P.X, c[len(c)-1].P.X, p.left, p.right)
	}
	if !near(float32(c[len(c)-1].P.Y), float32(p.y.Map(90))) {
		t.Errorf("y of 90: %v", c[len(c)-1].P.Y)
	}
	// Y is nice and starts at a round value; grid lines at each Y tick.
	if p.y.Domain != [2]float64{0, 100} && p.y.Domain != [2]float64{10, 90} {
		t.Errorf("y domain %v", p.y.Domain)
	}
	if lines := r.of("line"); len(lines) < len(p.yTicks) {
		t.Errorf("grid lines %d, ticks %d", len(lines), len(p.yTicks))
	}
	// Time labels.
	if got := strings.Join(r.texts(), " "); !strings.Contains(got, "09:00") || !strings.Contains(got, "09:04") {
		t.Errorf("labels %q", got)
	}
	if len(m.series) != 2 || m.series[1].name != "p99" {
		t.Errorf("series %+v", m.series)
	}
}

func TestAreaPresetAndGradient(t *testing.T) {
	r, p, _ := render(t, Area("a", S("qps", []float64{1, 3, 2})), 300, 150, drawState{index: -1})
	fills := r.of("fill")
	if len(fills) != 1 || len(r.of("stroke")) != 1 {
		t.Fatalf("fills %d strokes %d", len(fills), len(r.of("stroke")))
	}
	if fills[0].color.A != 0.25 || fills[0].color.R != lightPalette[0].R {
		t.Errorf("fill %v", fills[0].color)
	}
	// The area closes along zero (the plot bottom here).
	var maxY float64
	for _, c := range fills[0].cmds {
		maxY = max(maxY, c.P.Y)
	}
	if !near(float32(maxY), p.bottom) {
		t.Errorf("baseline %v, bottom %v", maxY, p.bottom)
	}
	r, p, _ = render(t, Area("a", S("qps", []float64{1, 3, 2})).Gradient().FillOpacity(0.5), 300, 150, drawState{index: -1})
	g := r.of("gradient")
	if len(g) != 1 || g[0].color.A != 0.5 || g[0].y != p.top || g[0].h != p.bottom {
		t.Fatalf("gradient %+v", g)
	}
}

func TestBarPresetCategories(t *testing.T) {
	r, p, _ := render(t, Bar("b", S("n", []float64{10, math.NaN(), 30})).XCategories([]string{"a", "b", "c"}), 300, 150, drawState{index: -1})
	bars := r.of("rect")
	if len(bars) != 2 {
		t.Fatalf("bars %d", len(bars))
	}
	if !near(bars[0].x, float32(p.band.Map(0))) || !near(bars[1].x, float32(p.band.Map(2))) ||
		!near(bars[0].w, float32(p.band.Bandwidth())) || bars[0].r != 2 {
		t.Errorf("bars %+v band %v", bars, p.band)
	}
	if !near(bars[1].y+bars[1].h, float32(p.y.Map(0))) || !near(bars[1].y, float32(p.y.Map(30))) {
		t.Errorf("bar 2 %+v", bars[1])
	}
	if got := strings.Join(r.texts(), " "); !strings.Contains(got, "a") || !strings.Contains(got, "c") {
		t.Errorf("labels %q", got)
	}
	if i, ok := p.index(&model{n: 3, kind: xCategory}, float32(p.band.Map(2))+1, p.top+5); !ok || i != 2 {
		t.Errorf("band hit %d %v", i, ok)
	}
}

func TestTimeBucketBars(t *testing.T) {
	starts := times(t0, 10*time.Minute, 3)
	ends := times(t0.Add(10*time.Minute), 10*time.Minute, 3)
	c := XY("h").XTime(starts).Until(ends).Layers(AxisLeft(), AxisBottom(), Bars(S("n", []float64{5, 0, 8})).Radius(1), Highlight())
	r, p, m := render(t, c, 400, 150, drawState{index: 2})
	bars := r.of("rect")
	// Two bars (zero height draws nothing) and the highlight band.
	if len(bars) != 3 {
		t.Fatalf("rects %+v", bars)
	}
	x0, x1 := float32(p.xl.Map(float64(starts[2].UnixMilli()))), float32(p.xl.Map(float64(ends[2].UnixMilli())))
	if !near(bars[1].x, x0+0.5) || !near(bars[1].w, x1-x0-1) || bars[1].r != 1 {
		t.Errorf("bucket bar %+v, want x %v w %v", bars[1], x0+0.5, x1-x0-1)
	}
	if hl := bars[2]; !near(hl.x, x0) || !near(hl.w, x1-x0) || hl.y != p.top {
		t.Errorf("highlight %+v", hl)
	}
	// Hit: inside bucket 1, and the domain ends at the last bucket's end.
	mid := float32(p.xl.Map(float64(starts[1].Add(5 * time.Minute).UnixMilli())))
	if i, ok := p.index(m, mid, p.top+5); !ok || i != 1 {
		t.Errorf("bucket hit %d %v", i, ok)
	}
	if !near(p.right, float32(p.xl.Map(float64(ends[2].UnixMilli())))) {
		t.Errorf("domain does not end at the last bucket")
	}
	if h := m.hover(1); h.Label != "11-10 09:10 – 09:20" || !h.Time.Equal(starts[1]) || !h.End.Equal(ends[1]) {
		t.Errorf("hover %+v", h)
	}
}

func TestSparkline(t *testing.T) {
	r, p, _ := render(t, Sparkline("cpu", []float64{1, 5, 3}), 100, 24, drawState{index: -1})
	if len(r.of("text")) != 0 || len(r.of("stroke")) != 1 || len(r.of("line")) != 0 {
		t.Fatalf("ops %+v", r.ops)
	}
	// No axes: the data range fills the canvas but for the stroke's room.
	if p.y.Domain != [2]float64{1, 5} || p.left != 2 || p.top != 2 {
		t.Errorf("domain %v plot %v,%v", p.y.Domain, p.left, p.top)
	}
	r, _, _ = render(t, Sparkline("cpu", []float64{1, 5, 3}).Area(), 100, 24, drawState{index: -1})
	if len(r.of("fill")) != 1 || r.ops[len(r.ops)-1].kind != "stroke" {
		t.Errorf("area below line: %+v", r.ops)
	}
}

func TestPoints(t *testing.T) {
	r, _, _ := render(t, Line("l", S("a", []float64{1, math.NaN(), 3})).Points().PointSize(4), 200, 100, drawState{index: -1})
	if c := r.of("circle"); len(c) != 2 || c[0].r != 4 {
		t.Fatalf("dots %+v", c)
	}
	r, _, _ = render(t, XY("p").Layers(Points(S("a", []float64{1, 2})).Size(5)), 200, 100, drawState{index: -1})
	if c := r.of("circle"); len(c) != 2 || c[0].r != 5 {
		t.Fatalf("points layer %+v", c)
	}
}

func TestAutoPadding(t *testing.T) {
	// Recorder text is 6 px per byte: Y labels "0" … "1,000"? Labels are
	// compact: the widest is "1k" or "800" (3 bytes, 18 px) → left 26.
	_, p, _ := render(t, Line("l", S("a", []float64{0, 1000})), 400, 200, drawState{index: -1})
	widest := 0
	for _, l := range p.yLabels {
		widest = max(widest, len(l))
	}
	if want := float32(6*widest + labelGap); p.left != want {
		t.Errorf("left %v, want %v (labels %q)", p.left, want, p.yLabels)
	}
	if want := 200 - 13 - float32(labelGap); p.bottom != want {
		t.Errorf("bottom %v, want %v", p.bottom, want)
	}
	// Longer labels widen the left padding.
	_, p2, _ := render(t, Line("l", S("a", []float64{0, 1000})).YFormat(func(v float64) string { return "########" }), 400, 200, drawState{index: -1})
	if p2.left != 6*8+labelGap {
		t.Errorf("formatted left %v", p2.left)
	}
	// Explicit padding wins.
	_, p3, _ := render(t, Line("l", S("a", []float64{0, 1})).Padding(1, 2, 3, 4), 400, 200, drawState{index: -1})
	if p3.top != 1 || p3.right != 398 || p3.bottom != 197 || p3.left != 4 {
		t.Errorf("padding %v %v %v %v", p3.top, p3.right, p3.bottom, p3.left)
	}
}

// labelsDisjoint checks that the X labels drawn below the plot keep apart.
func labelsDisjoint(t *testing.T, r *recorder, p *plot) int {
	t.Helper()
	var spans [][2]float32
	for _, o := range r.of("text") {
		if o.y > p.bottom {
			spans = append(spans, [2]float32{o.x, o.x + 6*float32(len(o.text))})
		}
	}
	for i := 1; i < len(spans); i++ {
		if spans[i][0] < spans[i-1][1]+labelSpace {
			t.Errorf("labels overlap: %v", spans)
		}
	}
	for _, s := range spans {
		if s[0] < 0 || s[1] > p.w {
			t.Errorf("label outside canvas: %v", s)
		}
	}
	return len(spans)
}

func TestAxisTickCountBounds(t *testing.T) {
	for _, axis := range []*AxisLayer{AxisLeft(), AxisBottom()} {
		c := XY("ticks").XValues([]float64{0, 1}).YDomain(0, 1).Layers(axis, Lines(S("v", []float64{0, 1})))
		for _, n := range []int{-1, maxTickCount + 1, 1_000_000_000, math.MaxInt} {
			axis.Ticks(n)
			if _, err := c.resolve(ui.LightTheme()); err == nil || !strings.Contains(err.Error(), "Ticks") {
				t.Errorf("left=%t Ticks(%d): want configuration error, got %v", axis.left, n, err)
			}
		}
		for _, tc := range []struct{ request, automatic, want int }{
			{0, 3, 3}, {0, maxTickCount, maxTickCount}, {0, maxTickCount + 1, maxTickCount},
			{1, 3, 1}, {maxTickCount, 3, maxTickCount},
		} {
			axis.Ticks(tc.request)
			if _, err := c.resolve(ui.LightTheme()); err != nil {
				t.Errorf("left=%t Ticks(%d): %v", axis.left, tc.request, err)
			}
			if got := axis.tickCount(tc.automatic); got != tc.want {
				t.Errorf("Ticks(%d) automatic %d: got %d, want %d", tc.request, tc.automatic, got, tc.want)
			}
		}
	}
}

func TestTickLabelsDoNotOverlap(t *testing.T) {
	for _, w := range []float32{120, 200, 400, 900} {
		c := Line("l", S("a", wave(500, 0))).XTime(times(t0, 17*time.Second, 500))
		r, p, _ := render(t, c, w, 150, drawState{index: -1})
		if n := labelsDisjoint(t, r, p); n < 1 || w > 200 && n < 3 {
			t.Errorf("width %v: %d labels", w, n)
		}
	}
	cats := make([]string, 40)
	vals := make([]float64, 40)
	for i := range cats {
		cats[i] = "category" + string(rune('A'+i%26))
		vals[i] = float64(i)
	}
	r, p, _ := render(t, Bar("b", S("n", vals)).XCategories(cats), 400, 150, drawState{index: -1})
	if n := labelsDisjoint(t, r, p); n < 2 || n >= 40 {
		t.Errorf("category labels %d", n)
	}
	// Explicit ticks that would collide are thinned.
	c := XY("e").XValues([]float64{0, 100}).Layers(AxisBottom().TickValues(0, 1, 2, 50, 100), Lines(S("a", []float64{0, 1})))
	r, p, _ = render(t, c, 300, 100, drawState{index: -1})
	if n := labelsDisjoint(t, r, p); n != 3 {
		t.Errorf("explicit ticks: %d labels %q", n, r.texts())
	}
}

func TestLayerOptionsOverrideChart(t *testing.T) {
	c := XY("o").Curve(Step).LineWidth(3).Layers(Lines(S("a", []float64{1, 2, 3})).LineWidth(1), Lines(S("b", []float64{3, 2, 1})))
	r, _, m := render(t, c, 200, 100, drawState{index: -1})
	s := r.of("stroke")
	if s[0].width != 1 || s[1].width != 3 || m.layers[0].curve != Step {
		t.Errorf("widths %v %v curve %v", s[0].width, s[1].width, m.layers[0].curve)
	}
	// Step: a horizontal then a vertical segment per point.
	if s[1].cmds[1].Op != shape.LineTo || s[1].cmds[1].P.Y != s[1].cmds[0].P.Y {
		t.Errorf("step curve %+v", s[1].cmds[:3])
	}
}

func TestInvalidOptions(t *testing.T) {
	cats := []string{"a"}
	for _, c := range []struct {
		c    *XYChart
		want string
	}{
		{Bar("status", S("n", []float64{1})).XCategories(cats).Curve(Monotone), `chart "status": Curve has no effect: no Lines or Areas layer`},
		{Line("l", S("a", nil)).Gradient(), `chart "l": Gradient has no effect: no Areas layer`},
		{Line("l", S("a", nil)).BarRadius(2), `BarRadius has no effect: no Bars layer`},
		{Line("l", S("a", nil)).FillOpacity(0.2), `FillOpacity has no effect`},
		{Bar("b", S("a", nil)).XCategories(cats).PointSize(2), `PointSize has no effect: no Lines or Points layer`},
		{Line("l", S("a", nil)).XTimeDomain(t0, t0), `XTimeDomain needs XTime`},
		{Line("l", S("a", nil)).XTime(nil).XDomain(0, 1), `XDomain does not apply to XTime`},
		{Bar("b", S("a", nil)).XTime(nil), `Bars on an XTime chart needs Until`},
		{Bar("b", S("a", nil)).XCategories(cats).Until([]time.Time{}), `Until needs XTime`},
		{Bar("b", S("a", nil)), `Bars needs XCategories, or XTime with Until`},
		{XY("x").XCategories(cats).Layers(Bars(S("a", nil), S("b", nil))), `Bars draws one series`},
		{Line("l", S("a", nil)).Add(Brush()), `Brush has no effect: no OnBrush`},
		{Line("l", S("a", nil)).Add(AxisBottom().TickTimes(t0)), `TickTimes and TimeFormat need a time axis`},
		{Line("l", S("a", nil)).XTime(nil).Add(AxisBottom().Format(scaleFmt)), `do not apply to a time axis`},
		{Bar("b", S("a", nil)).XCategories(cats).Add(AxisBottom().Ticks(3)), `category axis`},
		{Line("l", S("a", nil)).XFormat(scaleFmt).XTime(nil), `XFormat does not apply to XTime`},
	} {
		_, err := c.c.resolve(ui.LightTheme())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("err %v, want %q", err, c.want)
		}
	}
	// The error fails the frame through the usual channel; the old frame stays.
	bad := false
	w, _ := headless(t, func() ui.Element {
		if bad {
			return Line("status", S("a", []float64{1})).Gradient()
		}
		return Line("status", S("a", []float64{1}))
	}, 400, 300)
	w.Run(func(app *ui.App) { bad = true; app.SetTheme(ui.LightTheme()) }) // re-renders every view
	errs := w.Errors()
	if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), `chart "status": Gradient has no effect`) {
		t.Fatalf("errors %v", errs)
	}
	if w.Find("root/status") == nil {
		t.Error("old frame not kept")
	}
}

func scaleFmt(v float64) string { return "" }

// plotPoint returns the window position of point i of a chart's plot.
func plotPoint(t *testing.T, w *ui.Headless, c *XYChart, i int) (x, y float32) {
	t.Helper()
	n := w.Find("root/" + c.id + "/plot")
	if n == nil || c.view == nil || c.view.plot == nil {
		t.Fatal("no plot")
	}
	p := c.view.plot
	return n.Bounds[0] + p.px[i], n.Bounds[1] + (p.top+p.bottom)/2
}

func TestHoverTooltipAndRenderCount(t *testing.T) {
	var c *XYChart
	ts := times(t0, time.Minute, 5)
	w, host := headless(t, func() ui.Element {
		c = Line("lat", S("p50", []float64{10, 20, math.NaN(), 40, 30}), S("p99", []float64{50, 60, 70, 80, 90})).
			XTime(ts).Add(Tooltip().Sort(Desc))
		return c
	}, 600, 300)
	r0, h0 := w.Renders(), host.renders
	x, y := plotPoint(t, w, c, 2)
	w.HoverAt(x+3, y) // nearest is point 2
	if c.view.hoverIdx != 2 || !c.view.hovering {
		t.Fatalf("hover %d %v", c.view.hoverIdx, c.view.hovering)
	}
	tip := w.Find("root/lat/plot/tip")
	if tip == nil {
		t.Fatal("no tooltip")
	}
	var texts []string
	tip.Walk(func(n *agent.Node) {
		if n.Role == "statictext" {
			texts = append(texts, n.Label)
		}
	})
	// Title, then rows sorted by value; the missing p50 is left out of the
	// tooltip but stays in Hover.Values.
	if got := strings.Join(texts, "|"); got != "09:02:00|p99|70" {
		t.Errorf("tooltip %q", got)
	}
	if h := c.view.eff.hover(2); len(h.Values) != 2 || !math.IsNaN(h.Values[0].Value) {
		t.Errorf("hover values %+v", h.Values)
	}
	// Only the chart's own view re-rendered.
	if host.renders != h0 || w.Renders() != r0+1 {
		t.Errorf("renders: host %d→%d, total %d→%d", h0, host.renders, r0, w.Renders())
	}
	x4, _ := plotPoint(t, w, c, 4)
	w.HoverAt(x4-1, y)
	if c.view.hoverIdx != 4 {
		t.Errorf("hover %d", c.view.hoverIdx)
	}
	w.LeaveWindow()
	if w.Find("root/lat/plot/tip") != nil || c.view.hovering {
		t.Error("tooltip after leaving")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestHoverDoesNotRasterize(t *testing.T) {
	var c *XYChart
	ts := times(t0, time.Minute, 300)
	w, _ := headless(t, func() ui.Element {
		c = Area("a", S("a", wave(300, 0)), S("b", wave(300, 1))).XTime(ts).Gradient().Curve(Monotone).Legend(Bottom)
		return c
	}, 700, 320)
	before := w.PathRasterizations()
	if before == 0 {
		t.Fatal("first frame rasterized nothing")
	}
	n := w.Find("root/a/plot")
	for i := range 30 {
		w.HoverAt(n.Bounds[0]+40+float32(i*17), n.Bounds[1]+50)
	}
	if !c.view.hovering {
		t.Fatal("not hovering")
	}
	if got := w.PathRasterizations(); got != before {
		t.Errorf("hover frames rasterized %d paths", got-before)
	}
}

func TestMissingHoverValueAndUnsortedX(t *testing.T) {
	m, err := XY("u").XValues([]float64{3, 1, 2}).Layers(Lines(S("a", []float64{30, 10, 20}))).resolve(ui.LightTheme())
	if err != nil {
		t.Fatal(err)
	}
	if m.sorted {
		t.Fatal("sorted")
	}
	p := m.layout(&recorder{}, 300, 100)
	if i, ok := p.index(m, float32(p.xl.Map(1.1)), p.top+1); !ok || i != 1 {
		t.Errorf("unsorted nearest %d", i)
	}
	if _, ok := p.index(m, p.left-5, p.top+1); ok {
		t.Error("hit outside the plot")
	}
}

func TestClickAndBrush(t *testing.T) {
	var c *XYChart
	var clicked []int
	var brushed []Range
	ts := times(t0, time.Minute, 11)
	w, host := headless(t, func() ui.Element {
		c = Line("l", S("a", wave(11, 0))).XTime(ts).
			OnClick(func(cx *ui.Cx, h Hover) { clicked = append(clicked, h.Index) }).
			OnBrush(func(cx *ui.Cx, r Range) { brushed = append(brushed, r) })
		return c
	}, 600, 300)
	x3, y := plotPoint(t, w, c, 3)
	h0 := host.renders
	w.ClickAt(x3, y)
	if len(clicked) != 1 || clicked[0] != 3 || len(brushed) != 0 {
		t.Fatalf("click: %v %v", clicked, brushed)
	}
	// The callback changes application state: the view showing the chart
	// re-renders, as after any handler of its own elements.
	if host.renders != h0+1 {
		t.Errorf("host renders %d → %d", h0, host.renders)
	}
	// A press that moves less than 4 pixels is still a click.
	w.Drag(x3, y, x3+3, y)
	if len(clicked) != 2 || len(brushed) != 0 {
		t.Fatalf("small drag: %v %v", clicked, brushed)
	}
	x7, _ := plotPoint(t, w, c, 7)
	w.Drag(x7, y, x3, y)
	if len(brushed) != 1 || len(clicked) != 2 {
		t.Fatalf("brush: %v %v", clicked, brushed)
	}
	r := brushed[0]
	if d := r.FromTime().Sub(ts[3]); d < -time.Second || d > time.Second {
		t.Errorf("from %v", r.FromTime())
	}
	if d := r.ToTime().Sub(ts[7]); d < -time.Second || d > time.Second {
		t.Errorf("to %v", r.ToTime())
	}
	// Brushing past the plot clamps to its edge (the domain end).
	n := w.Find("root/l/plot")
	w.Drag(x7, y, n.Bounds[0]+n.Bounds[2]+50, y)
	if got := brushed[len(brushed)-1].ToTime(); !got.Equal(ts[10]) {
		t.Errorf("clamped to %v", got)
	}
	if c.view.drag != dragNone {
		t.Error("drag state left over")
	}
}

func TestBrushCancel(t *testing.T) {
	var brushed int
	m, _ := Line("l", S("a", []float64{1, 2, 3})).OnBrush(func(cx *ui.Cx, r Range) { brushed++ }).resolve(ui.LightTheme())
	v := &xyView{}
	v.set(m)
	p := m.layout(&recorder{}, 300, 150)
	v.dragged(nil, m, p, ui.DragEvent{Phase: ui.DragStart, LocalX: p.left + 10, LocalY: p.top + 10})
	v.dragged(nil, m, p, ui.DragEvent{Phase: ui.DragMove, LocalX: p.left + 100, LocalY: p.top + 10, DX: 90})
	if v.drag != dragActive || v.bx1 != p.left+100 {
		t.Fatalf("drag %v %v", v.drag, v.bx1)
	}
	// The selection draws while dragging.
	r := &recorder{}
	m.draw(r, p, drawState{index: -1, brush: true, bx0: v.bx0, bx1: v.bx1})
	if rs := r.of("rect"); len(rs) != 3 || !near(rs[0].x, p.left+10) || !near(rs[0].w, 90) {
		t.Errorf("selection %+v", rs)
	}
	if !v.key(ui.KeyEvent{Key: "escape"}) || v.drag != dragCancelled {
		t.Fatal("escape did not cancel")
	}
	v.dragged(nil, m, p, ui.DragEvent{Phase: ui.DragMove, LocalX: p.left + 120, DX: 110})
	v.dragged(nil, m, p, ui.DragEvent{Phase: ui.DragEnd, LocalX: p.left + 120, DX: 110})
	if brushed != 0 || v.drag != dragNone {
		t.Errorf("brushed %d after cancel, drag %v", brushed, v.drag)
	}
	// Starting outside the plot (on the axis labels) does not brush.
	v.dragged(nil, m, p, ui.DragEvent{Phase: ui.DragStart, LocalX: 1, LocalY: p.top + 10})
	if v.drag != dragNone {
		t.Error("brush started outside the plot")
	}
}

func TestKeyboardNavigation(t *testing.T) {
	var c *XYChart
	var clicked []int
	w, _ := headless(t, func() ui.Element {
		c = Line("l", S("a", []float64{1, 2, 3}), S("b", []float64{4, math.NaN(), 6})).
			XCategories([]string{"x", "y", "z"}).Title("Demo").
			OnClick(func(cx *ui.Cx, h Hover) { clicked = append(clicked, h.Index) })
		return c
	}, 600, 300)
	n := w.Find("root/l")
	if n.Role != "chart" || n.Label != "Demo" || !strings.HasPrefix(n.Value, "2 series (a, b), 3 points; x x to z; a: min 1, max 3, latest 3; b: min 4, max 6, latest 6") {
		t.Fatalf("node %+v", n)
	}
	w.Focus("root/l")
	value := func() string { return w.Find("root/l").Value }
	for _, step := range []struct{ key, want string }{
		{"right", "x: a 1, b 4"},
		{"right", "y: a 2, b –"},
		{"end", "z: a 3, b 6"},
		{"right", "z: a 3, b 6"},
		{"home", "x: a 1, b 4"},
		{"left", "x: a 1, b 4"},
	} {
		if err := w.Press(step.key); err != nil {
			t.Fatal(err)
		}
		if got := value(); got != step.want {
			t.Errorf("%s: %q, want %q", step.key, got, step.want)
		}
	}
	if w.Find("root/l/plot/tip") == nil {
		t.Error("no tooltip for the keyboard point")
	}
	if err := w.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if len(clicked) != 1 || clicked[0] != 0 {
		t.Errorf("enter clicked %v", clicked)
	}
	if err := w.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(value(), "2 series") || w.Find("root/l/plot/tip") != nil {
		t.Errorf("after escape %q", value())
	}
}

func TestAgentBrushCoordinates(t *testing.T) {
	var brushed []Range
	v := xyView{eff: &model{kind: xNumber, onBrush: func(_ *ui.Cx, r Range) { brushed = append(brushed, r) }}}
	brush := func(from, to string) error {
		return v.eff.agentBrush(nil, brushArg{From: json.RawMessage(from), To: json.RawMessage(to)})
	}
	for _, raw := range []string{`null`, `"NaN"`, `"+Inf"`, `"-Inf"`, `1e400`, `"1e400"`} {
		if err := brush(raw, "1"); !errors.Is(err, ui.ErrInvalidInput) {
			t.Errorf("from %s: %v", raw, err)
		}
		if err := brush("0", raw); !errors.Is(err, ui.ErrInvalidInput) {
			t.Errorf("to %s: %v", raw, err)
		}
	}
	if len(brushed) != 0 {
		t.Fatalf("invalid coordinates triggered OnBrush: %v", brushed)
	}
	if err := brush("0", `"1.5"`); err != nil || len(brushed) != 1 || brushed[0] != (Range{From: 0, To: 1.5}) {
		t.Fatalf("numeric brush: %v, %v", brushed, err)
	}
	v.eff.kind, v.eff.cats = xCategory, []string{"NaN", "b"}
	if err := brush(`"b"`, `"missing"`); !errors.Is(err, ui.ErrInvalidInput) {
		t.Errorf("unknown category: %v", err)
	}
	if err := brush(`"b"`, `"NaN"`); err != nil || len(brushed) != 2 || brushed[1] != (Range{From: 0, To: 1}) {
		t.Fatalf("category brush: %v, %v", brushed, err)
	}
}

func TestAgentBrushAndPoint(t *testing.T) {
	var brushed []Range
	ts := times(t0, time.Minute, 10)
	w, _ := headless(t, func() ui.Element {
		return Area("a", S("qps", wave(10, 0))).XTime(ts).OnBrush(func(cx *ui.Cx, r Range) { brushed = append(brushed, r) })
	}, 600, 300)
	c := w.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	n := obs.Tree.Find("root/a")
	if n == nil || n.Role != "chart" || !strings.Contains(n.Value, "qps: min") {
		t.Fatalf("node %+v", n)
	}
	acts := strings.Join(n.Actions, " ")
	if !strings.Contains(acts, "chart.brush") || !strings.Contains(acts, "chart.point") {
		t.Errorf("actions %q", acts)
	}
	arg, _ := json.Marshal(map[string]any{"from": ts[6].Format(time.RFC3339), "to": float64(ts[2].UnixMilli())})
	if _, err := c.Invoke(agent.InvokeParams{Action: "chart.brush", Target: "root/a", Arg: arg}); err != nil {
		t.Fatal(err)
	}
	if len(brushed) != 1 || !brushed[0].FromTime().Equal(ts[2]) || !brushed[0].ToTime().Equal(ts[6]) {
		t.Fatalf("brushed %+v", brushed)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "chart.brush", Target: "root/a", Arg: json.RawMessage(`{"from":"yesterday","to":1}`)}); err == nil {
		t.Error("bad time accepted")
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/a", Arg: json.RawMessage(`3`)}); err != nil {
		t.Fatal(err)
	}
	if v := w.Find("root/a").Value; !strings.HasPrefix(v, "11-10 09:03: qps ") {
		t.Errorf("point value %q", v)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/a", Arg: json.RawMessage(`99`)}); err == nil {
		t.Error("out of range point accepted")
	}
}

func TestPrivateChart(t *testing.T) {
	w, _ := headless(t, func() ui.Element {
		return ui.Div().Column().Child(Line("secret", S("revenue", []float64{1, 2})).Title("Revenue").Private()).
			Child(ui.Div().Private().Child(Pie("pie", Slice("a", 1)).Title("Share")))
	}, 600, 500)
	w.Run(func(app *ui.App) { app.SetAgentCapability(ui.Sensitive) })
	for _, cp := range []string{agent.CapInteract, agent.CapSensitive} {
		c := w.Agent()
		if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{cp}}); err != nil {
			t.Fatal(err)
		}
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		js, _ := json.Marshal(obs)
		leak := strings.Contains(string(js), "revenue") || strings.Contains(string(js), "Share")
		if leak != (cp == agent.CapSensitive) {
			t.Errorf("%s: leak=%v", cp, leak)
		}
		for _, id := range []string{"root/secret", "root/pie"} {
			if n := obs.Tree.Find(id); n == nil || !n.Private || n.Role != "chart" {
				t.Errorf("%s: %s %+v", cp, id, n)
			}
		}
	}
}

func TestPie(t *testing.T) {
	var clicked []string
	var c *PieChart
	w, _ := headless(t, func() ui.Element {
		c = Pie("share", Slice("200", 930), Slice("500", 12).Color(ui.RGB(0xff0000)), Slice("none", 0)).Donut(0.5).Title("Status").
			OnClick(func(cx *ui.Cx, h Hover) { clicked = append(clicked, h.Label) })
		return c
	}, 600, 300)
	n := w.Find("root/share")
	if n.Role != "chart" || n.Value != "3 slices, total 942; 200: 930 (98.7%); 500: 12 (1.3%); none: 0 (0%)" {
		t.Fatalf("node %+v", n)
	}
	r := &recorder{}
	g := c.view.geom
	c.view.m.draw(r, g)
	fills := r.of("fill")
	if len(fills) != 2 || fills[0].color != lightPalette[0] || fills[1].color != ui.RGB(0xff0000) {
		t.Fatalf("fills %+v", fills)
	}
	// Hover the ring at 3 o'clock: inside slice 200.
	plot := w.Find("root/share/plot")
	x, y := plot.Bounds[0]+g.cx+(g.inner+g.outer)/2, plot.Bounds[1]+g.cy
	w.HoverAt(x, y)
	tip := w.Find("root/share/plot/tip")
	if tip == nil || !strings.Contains(tipText(tip), "200|930|98.7%") {
		t.Fatalf("tip %v", tip)
	}
	w.HoverAt(plot.Bounds[0]+g.cx, plot.Bounds[1]+g.cy) // the hole
	if w.Find("root/share/plot/tip") != nil {
		t.Error("tooltip in the hole")
	}
	w.ClickAt(x, y)
	w.Focus("root/share")
	w.Press("end")
	if v := w.Find("root/share").Value; v != "none: 0 (0%)" {
		t.Errorf("end: %q", v)
	}
	w.Press("left")
	w.Press("enter")
	if strings.Join(clicked, ",") != "200,500" {
		t.Errorf("clicked %v", clicked)
	}
}

func tipText(n *agent.Node) string {
	var parts []string
	n.Walk(func(n *agent.Node) {
		if n.Role == "statictext" {
			parts = append(parts, n.Label)
		}
	})
	return strings.Join(parts, "|")
}

func TestDrawLayerAndHit(t *testing.T) {
	var scales Scales
	c := XY("d").XValues([]float64{0, 10}).YDomain(0, 100).Layers(
		Lines(S("a", []float64{0, 100})),
		Draw(func(p *ui.Painter, s Scales) { scales = s }).Hit(func(s Scales, x, y float32) (int, bool) { return 1, y < s.Y(50) }))
	_, p, m := render(t, c, 300, 100, drawState{index: -1})
	if scales.p == nil || scales.X(10) != p.right || scales.Y(0) != p.bottom || scales.Left() != p.left {
		t.Fatalf("scales %+v", scales)
	}
	if v := scales.InvertX(scales.X(5)); math.Abs(v-5) > 1e-6 {
		t.Errorf("invert %v", v)
	}
	if i, ok := p.index(m, p.left+1, p.top+1); !ok || i != 1 {
		t.Errorf("hit %d %v", i, ok)
	}
	if _, ok := p.index(m, p.left+1, p.bottom-1); ok {
		t.Error("hit below 50")
	}
	cat, err := XY("c").XCategories([]string{"a", "b"}).Layers(Bars(S("n", []float64{1, 2}))).resolve(ui.LightTheme())
	if err != nil {
		t.Fatal(err)
	}
	cp := cat.layout(&recorder{}, 200, 100)
	if x, w := (Scales{cp}).Band(1); !near(x, float32(cp.band.Map(1))) || w <= 0 {
		t.Errorf("band %v %v", x, w)
	}
}

func TestFormatValue(t *testing.T) {
	for v, want := range map[float64]string{0: "0", 1234567.891: "1,234,567.891", -0.00001: "0", 12.5: "12.5", -1500: "-1,500", math.NaN(): "–"} {
		if math.IsNaN(v) {
			continue
		}
		if got := formatValue(v); got != want {
			t.Errorf("%v: %q", v, got)
		}
	}
	if formatValue(math.NaN()) != "–" {
		t.Error("NaN")
	}
}

func TestPaletteFollowsTheme(t *testing.T) {
	if Palette(ui.LightTheme())[0] != lightPalette[0] || Palette(ui.DarkTheme())[0] != darkPalette[0] {
		t.Error("palette")
	}
	m, _ := Line("l", S("a", nil)).Colors(ui.RGB(1), ui.RGB(2)).resolve(ui.DarkTheme())
	if m.series[0].color != ui.RGB(1) {
		t.Error("Colors")
	}
}

func TestPaletteReturnsCopy(t *testing.T) {
	for _, th := range []*ui.Theme{ui.LightTheme(), ui.DarkTheme()} {
		colors := Palette(th)
		first := colors[0]
		colors[0] = ui.RGB(0xff0000)
		if got := Palette(th)[0]; got != first {
			t.Errorf("mutating the returned palette changed the default from %v to %v", first, got)
		}
	}
}

func TestEmptyAndMissingData(t *testing.T) {
	nan := math.NaN()
	for _, c := range []*XYChart{
		Line("e"),
		Line("e", S("a", nil)).XTime(nil),
		Area("e", S("a", []float64{nan, nan})),
		Bar("e", S("a", nil)).XCategories(nil),
		Line("e", S("a", []float64{5})).XTime([]time.Time{t0}),
	} {
		_, p, m := render(t, c, 300, 120, drawState{index: 0})
		if _, ok := p.index(m, (p.left+p.right)/2, (p.top+p.bottom)/2); ok != (m.n > 0) {
			t.Errorf("%q n=%d: hit %v", m.summary, m.n, ok)
		}
	}
	w, _ := headless(t, func() ui.Element {
		return ui.Div().Column().Child(Line("l", S("a", nil)).XTime(nil)).Child(Pie("p", Slice("x", 0)))
	}, 500, 500)
	w.Focus("root/l")
	w.Press("right")
	w.Focus("root/p")
	w.Press("right")
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	if v := w.Find("root/l").Value; v != "1 series (a), 0 points; a: min –, max –, latest –" {
		t.Errorf("empty value %q", v)
	}
}

func assertHoverEndExact(t *testing.T, label string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) || got.Nanosecond() != want.Nanosecond() || got.Location() != want.Location() {
		t.Fatalf("%s: Hover.End = %v (ns=%d loc=%v), want %v (ns=%d loc=%v)",
			label, got, got.Nanosecond(), got.Location(), want, want.Nanosecond(), want.Location())
	}
}

func TestHoverEnd(t *testing.T) {
	t.Run("layer-override-and-first-bucket-model", func(t *testing.T) {
		starts := times(t0, 10*time.Minute, 3)
		chartEnds := times(t0.Add(5*time.Minute), 10*time.Minute, 3)
		layerEnds := times(t0.Add(8*time.Minute), 10*time.Minute, 3)
		secondEnds := times(t0.Add(9*time.Minute), 10*time.Minute, 3)

		// BarsLayer.Until overrides chart-level Until, and the first resolved
		// time-bucket layer defines the model's ends.
		c := XY("override").XTime(starts).Until(chartEnds).Layers(
			Lines(S("trend", []float64{1, 2, 3})),
			Bars(S("primary", []float64{4, 5, 6})).Until(layerEnds),
			Bars(S("secondary", []float64{7, 8, 9})).Until(secondEnds),
		)
		m, err := c.resolve(ui.LightTheme())
		if err != nil {
			t.Fatal(err)
		}
		for i := range starts {
			h := m.hover(i)
			if !h.Time.Equal(starts[i]) {
				t.Fatalf("point %d Time = %v, want %v", i, h.Time, starts[i])
			}
			assertHoverEndExact(t, "layer-override", h.End, layerEnds[i])
		}

		// When the first BarsLayer omits Until, it falls back to chart-level Until.
		c2 := XY("fallback").XTime(starts).Until(chartEnds).Layers(
			Bars(S("primary", []float64{4, 5, 6})),
			Bars(S("secondary", []float64{7, 8, 9})).Until(secondEnds),
		)
		m2, err := c2.resolve(ui.LightTheme())
		if err != nil {
			t.Fatal(err)
		}
		assertHoverEndExact(t, "chart-fallback", m2.hover(1).End, chartEnds[1])
	})

	t.Run("missing-tail-returns-zero-end", func(t *testing.T) {
		starts := times(t0, 10*time.Minute, 3)
		shortEnds := times(t0.Add(10*time.Minute), 10*time.Minute, 2)
		var c *XYChart
		var tipHovers, clickHovers []Hover
		w, _ := headless(t, func() ui.Element {
			c = XY("short").XTime(starts).Until(shortEnds).Layers(
				Lines(S("line", []float64{2, 4, 6})),
				Bars(S("bars", []float64{1, 2, 3})),
				Tooltip().Content(func(_ *ui.Cx, h Hover) ui.Element {
					tipHovers = append(tipHovers, h)
					return ui.Text(h.Label)
				}),
			).OnClick(func(_ *ui.Cx, h Hover) {
				clickHovers = append(clickHovers, h)
			})
			return c
		}, 500, 220)

		assertHoverEndExact(t, "tail-present-0", c.view.eff.hover(0).End, shortEnds[0])
		assertHoverEndExact(t, "tail-present-1", c.view.eff.hover(1).End, shortEnds[1])
		if h2 := c.view.eff.hover(2); !h2.End.IsZero() || !h2.Time.Equal(starts[2]) {
			t.Fatalf("missing tail hover(2) = Time:%v End:%v, want Time:%v End:zero", h2.Time, h2.End, starts[2])
		}

		// Keyboard navigation and Enter on index 2 (missing tail end) keep zero End.
		w.Focus("root/short")
		w.Press("end")
		w.Press("enter")
		if len(tipHovers) == 0 || !tipHovers[len(tipHovers)-1].End.IsZero() || tipHovers[len(tipHovers)-1].Index != 2 {
			t.Fatalf("tooltip on missing tail = %+v", tipHovers)
		}
		if len(clickHovers) != 1 || !clickHovers[0].End.IsZero() || clickHovers[0].Index != 2 {
			t.Fatalf("click on missing tail = %+v", clickHovers)
		}

		// Empty non-nil Until yields zero End for all points.
		mEmpty, err := XY("empty-until").XTime(starts).Until([]time.Time{}).Layers(Bars(S("n", []float64{1, 2, 3}))).resolve(ui.LightTheme())
		if err != nil {
			t.Fatal(err)
		}
		if got := mEmpty.hover(0).End; !got.IsZero() {
			t.Fatalf("empty Until End = %v, want zero", got)
		}
	})

	t.Run("non-bucket-and-pie-return-zero-end", func(t *testing.T) {
		starts := times(t0, time.Minute, 3)
		for _, tc := range []struct {
			name string
			c    *XYChart
		}{
			{"xtime-line", Line("xt", S("a", []float64{1, 2, 3})).XTime(starts)},
			{"xvalues", Line("xv", S("a", []float64{1, 2, 3})).XValues([]float64{10, 20, 30})},
			{"xcategories-bar", Bar("xc", S("a", []float64{1, 2, 3})).XCategories([]string{"a", "b", "c"})},
			{"xindex", Line("xi", S("a", []float64{1, 2, 3}))},
		} {
			m, err := tc.c.resolve(ui.LightTheme())
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got := m.hover(1).End; !got.IsZero() {
				t.Fatalf("%s: Hover.End = %v, want zero", tc.name, got)
			}
		}

		var pieTipEnd, pieClickEnd time.Time
		var pieTipCalled, pieClickCalled bool
		var pc *PieChart
		w, _ := headless(t, func() ui.Element {
			pc = Pie("pie", Slice("A", 30), Slice("B", 70)).
				Tooltip(func(_ *ui.Cx, h Hover) ui.Element {
					pieTipCalled = true
					pieTipEnd = h.End
					return ui.Text(h.Label)
				}).
				OnClick(func(_ *ui.Cx, h Hover) {
					pieClickCalled = true
					pieClickEnd = h.End
				})
			return pc
		}, 500, 260)
		plot := w.Find("root/pie/plot")
		g := pc.view.geom
		w.HoverAt(plot.Bounds[0]+g.cx+(g.inner+g.outer)/2, plot.Bounds[1]+g.cy)
		w.ClickAt(plot.Bounds[0]+g.cx+(g.inner+g.outer)/2, plot.Bounds[1]+g.cy)
		if !pieTipCalled || !pieTipEnd.IsZero() {
			t.Fatalf("pie tooltip called=%v End=%v, want zero", pieTipCalled, pieTipEnd)
		}
		if !pieClickCalled || !pieClickEnd.IsZero() {
			t.Fatalf("pie click called=%v End=%v, want zero", pieClickCalled, pieClickEnd)
		}
	})

	t.Run("timezone-and-nanosecond-precision", func(t *testing.T) {
		zoneA := time.FixedZone("UTC+5:30", 5*3600+1800)
		zoneB := time.FixedZone("UTC-4", -4*3600)
		starts := []time.Time{
			time.Date(2026, 11, 10, 9, 0, 0, 111222333, zoneA),
			time.Date(2026, 11, 10, 9, 10, 0, 444555666, zoneA),
		}
		ends := []time.Time{
			time.Date(2026, 11, 10, 9, 10, 0, 987654321, zoneB),
			time.Date(2026, 11, 10, 9, 20, 0, 123456789, zoneB),
		}
		m, err := XY("tz").XTime(starts).Layers(Bars(S("n", []float64{5, 8})).Until(ends)).resolve(ui.LightTheme())
		if err != nil {
			t.Fatal(err)
		}
		for i := range starts {
			assertHoverEndExact(t, "tz-ns", m.hover(i).End, ends[i])
		}
	})

	t.Run("until-slice-mutation-does-not-pollute-hover-end", func(t *testing.T) {
		zone := time.FixedZone("UTC+2", 2*3600)
		base := time.Date(2026, 11, 10, 9, 0, 0, 0, zone)
		starts := []time.Time{base, base.Add(10 * time.Minute)}
		origEnds := []time.Time{
			base.Add(10*time.Minute + 123456789*time.Nanosecond),
			base.Add(20*time.Minute + 234567891*time.Nanosecond),
		}
		ends := append([]time.Time(nil), origEnds...)

		var c *XYChart
		var lastTip Hover
		var clicks []Hover
		w, _ := headless(t, func() ui.Element {
			c = XY("immutable").XTime(starts).Layers(
				Bars(S("hits", []float64{10, 20})).Until(ends),
				Tooltip().Content(func(_ *ui.Cx, h Hover) ui.Element {
					lastTip = h
					return ui.Text(h.Label)
				}),
			).OnClick(func(_ *ui.Cx, h Hover) {
				clicks = append(clicks, h)
			})
			return c
		}, 500, 220)

		// Mutate the caller's Until slice in place after initial build/resolve.
		ends[0] = base.Add(2 * time.Hour)
		ends[1] = base.Add(3 * time.Hour)

		assertHoverEndExact(t, "snapshot-model-hover-0", c.view.eff.hover(0).End, origEnds[0])

		// Without re-building the host view, pointer hover & click on bucket 0 must still observe origEnds[0].
		plotNode := w.Find("root/immutable/plot")
		p := c.view.plot
		midY := plotNode.Bounds[1] + (p.top+p.bottom)/2
		hitMs := float64(base.Add(5 * time.Minute).UnixMilli())
		hitX := plotNode.Bounds[0] + float32(p.xl.Map(hitMs))
		w.HoverAt(hitX, midY)
		assertHoverEndExact(t, "snapshot-tooltip-0", lastTip.End, origEnds[0])
		w.ClickAt(hitX, midY)
		if len(clicks) != 1 {
			t.Fatalf("clicks = %d, want 1", len(clicks))
		}
		assertHoverEndExact(t, "snapshot-click-0", clicks[0].End, origEnds[0])
	})

	t.Run("x-domain-clipped-and-all-callbacks-consistent", func(t *testing.T) {
		zone := time.FixedZone("JST", 9*3600)
		base := time.Date(2026, 11, 10, 9, 0, 0, 0, zone)
		starts := []time.Time{
			base.Add(0),
			base.Add(10 * time.Minute),
			base.Add(20 * time.Minute),
		}
		ends := []time.Time{
			base.Add(10*time.Minute + 123456789*time.Nanosecond),
			base.Add(20*time.Minute + 234567891*time.Nanosecond),
			base.Add(30*time.Minute + 345678912*time.Nanosecond),
		}
		// Clip XTimeDomain into the middle of bucket 0 (09:05) and bucket 2 (09:25).
		domFrom := base.Add(5 * time.Minute)
		domTo := base.Add(25 * time.Minute)

		var c *XYChart
		var lastTip Hover
		var tipCalls int
		var clicks []Hover
		w, _ := headless(t, func() ui.Element {
			c = XY("zoomed").XTime(starts).XTimeDomain(domFrom, domTo).Layers(
				AxisLeft(), AxisBottom(),
				Bars(S("hits", []float64{10, 20, 30})).Until(ends),
				Highlight(),
				Tooltip().Content(func(_ *ui.Cx, h Hover) ui.Element {
					lastTip = h
					tipCalls++
					return ui.Text(h.Label).ID("tip-text")
				}),
			).OnClick(func(_ *ui.Cx, h Hover) {
				clicks = append(clicks, h)
			})
			return c
		}, 600, 260)

		plotNode := w.Find("root/zoomed/plot")
		if plotNode == nil || c.view == nil || c.view.plot == nil {
			t.Fatal("missing plot")
		}
		p := c.view.plot
		midY := plotNode.Bounds[1] + (p.top+p.bottom)/2
		pxAt := func(tm time.Time) float32 {
			ms := float64(tm.UnixMilli()) + float64(tm.Nanosecond()%int(time.Millisecond))/1e6
			return plotNode.Bounds[0] + float32(p.xl.Map(ms))
		}

		// 1. Pointer hover & Tooltip on clipped tail bucket 2 (at 09:22, inside [09:20, 09:25]).
		tipCalls = 0
		w.HoverAt(pxAt(base.Add(22*time.Minute)), midY)
		if tipCalls == 0 || lastTip.Index != 2 {
			t.Fatalf("pointer hover tipCalls=%d lastTip=%+v, want index 2", tipCalls, lastTip)
		}
		assertHoverEndExact(t, "pointer-hover-tooltip-clipped-2", lastTip.End, ends[2])

		// 2. Pointer click on clipped head bucket 0 (at 09:07, inside [09:05, 09:10)).
		w.ClickAt(pxAt(base.Add(7*time.Minute)), midY)
		if len(clicks) != 1 || clicks[0].Index != 0 {
			t.Fatalf("pointer click = %+v, want index 0", clicks)
		}
		assertHoverEndExact(t, "pointer-click-clipped-0", clicks[0].End, ends[0])

		// 3. Keyboard navigation & Enter on clipped tail bucket 2.
		w.LeaveWindow()
		w.Focus("root/zoomed")
		tipCalls = 0
		w.Press("end")
		if tipCalls == 0 || lastTip.Index != 2 {
			t.Fatalf("keyboard end tooltip tipCalls=%d lastTip=%+v, want index 2", tipCalls, lastTip)
		}
		assertHoverEndExact(t, "keyboard-tooltip-clipped-2", lastTip.End, ends[2])
		w.Press("enter")
		if len(clicks) != 2 || clicks[1].Index != 2 {
			t.Fatalf("keyboard enter click = %+v, want index 2", clicks)
		}
		assertHoverEndExact(t, "keyboard-click-clipped-2", clicks[1].End, ends[2])

		// 4. Agent chart.point + activate on clipped head bucket 0.
		ac := w.Agent()
		if _, err := ac.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract, agent.CapMutate}}); err != nil {
			t.Fatal(err)
		}
		tipCalls = 0
		if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/zoomed", Arg: json.RawMessage(`0`)}); err != nil {
			t.Fatal(err)
		}
		if tipCalls == 0 || lastTip.Index != 0 {
			t.Fatalf("agent point tooltip tipCalls=%d lastTip=%+v, want index 0", tipCalls, lastTip)
		}
		assertHoverEndExact(t, "agent-tooltip-clipped-0", lastTip.End, ends[0])
		activate(t, ac, "root/zoomed")
		if len(clicks) != 3 || clicks[2].Index != 0 {
			t.Fatalf("agent activate click = %+v, want index 0", clicks)
		}
		assertHoverEndExact(t, "agent-click-clipped-0", clicks[2].End, ends[0])
	})

	t.Run("hidden-first-bars-layer-preserves-bucket-ends", func(t *testing.T) {
		starts := times(t0, 10*time.Minute, 3)
		firstEnds := times(t0.Add(6*time.Minute), 10*time.Minute, 3)
		secondEnds := times(t0.Add(9*time.Minute), 10*time.Minute, 3)

		var c *XYChart
		var lastTip Hover
		var clicked Hover
		w, _ := headless(t, func() ui.Element {
			c = XY("two-bars").XTime(starts).Legend(Bottom).Layers(
				Bars(S("primary", []float64{10, 20, 30})).Until(firstEnds),
				Bars(S("secondary", []float64{5, 15, 25})).Until(secondEnds),
				Tooltip().Content(func(_ *ui.Cx, h Hover) ui.Element {
					lastTip = h
					return ui.Text(h.Label)
				}),
			).OnClick(func(_ *ui.Cx, h Hover) {
				clicked = h
			})
			return c
		}, 600, 260)

		// Click legend entry 1 ("secondary") to solo it and hide the first BarsLayer's series ("primary").
		if err := w.Click("root/two-bars/legend/1"); err != nil {
			t.Fatal(err)
		}
		if len(c.view.eff.series) != 1 || c.view.eff.series[0].name != "secondary" {
			t.Fatalf("hidden primary series = %+v, want only secondary", c.view.eff.series)
		}
		assertHoverEndExact(t, "hidden-first-bars-eff-hover-1", c.view.eff.hover(1).End, firstEnds[1])

		w.Focus("root/two-bars")
		w.Press("right")
		w.Press("enter")
		assertHoverEndExact(t, "hidden-first-bars-tooltip-0", lastTip.End, firstEnds[0])
		assertHoverEndExact(t, "hidden-first-bars-click-0", clicked.End, firstEnds[0])
		if len(clicked.Values) != 1 || clicked.Values[0].Series != "secondary" {
			t.Fatalf("hidden-first-bars Values = %+v, want only secondary", clicked.Values)
		}
	})

	t.Run("descending-xtime-and-missing-points", func(t *testing.T) {
		starts := []time.Time{
			t0.Add(20 * time.Minute),
			t0.Add(10 * time.Minute),
			t0,
		}
		ends := []time.Time{
			t0.Add(30 * time.Minute),
			t0.Add(20 * time.Minute),
			// index 2 intentionally omitted (missing tail)
		}
		var c *XYChart
		var lastTip Hover
		var clicked Hover
		w, _ := headless(t, func() ui.Element {
			c = XY("desc").XTime(starts).Layers(
				Lines(S("trend", []float64{30, math.NaN(), 10})),
				Bars(S("bars", []float64{30, math.NaN(), 10})).Until(ends),
				Tooltip().Content(func(_ *ui.Cx, h Hover) ui.Element {
					lastTip = h
					return ui.Text(h.Label)
				}),
			).OnClick(func(_ *ui.Cx, h Hover) {
				clicked = h
			})
			return c
		}, 600, 240)

		if c.view.eff.sorted {
			t.Fatal("descending XTime unexpectedly marked sorted")
		}
		// Bucket 1 has NaN series value and valid bucket [t0+10m, t0+20m).
		plotNode := w.Find("root/desc/plot")
		p := c.view.plot
		midY := plotNode.Bounds[1] + (p.top+p.bottom)/2
		hit1X := plotNode.Bounds[0] + float32(p.xl.Map(float64(t0.Add(15*time.Minute).UnixMilli())))
		w.HoverAt(hit1X, midY)
		w.ClickAt(hit1X, midY)
		if lastTip.Index != 1 || clicked.Index != 1 {
			t.Fatalf("descending bucket 1 hit: tip=%+v click=%+v", lastTip, clicked)
		}
		assertHoverEndExact(t, "desc-bucket1-tooltip", lastTip.End, ends[1])
		assertHoverEndExact(t, "desc-bucket1-click", clicked.End, ends[1])
		if len(clicked.Values) != 2 || !math.IsNaN(clicked.Values[0].Value) || !math.IsNaN(clicked.Values[1].Value) {
			t.Fatalf("descending missing value = %+v, want both NaN", clicked.Values)
		}

		// Index 2 (earliest time, missing tail end): keyboard End selects index 2 with zero End.
		w.LeaveWindow()
		w.Focus("root/desc")
		w.Press("end")
		w.Press("enter")
		if lastTip.Index != 2 || !lastTip.Time.Equal(starts[2]) || !lastTip.End.IsZero() {
			t.Fatalf("desc missing tail tooltip = %+v", lastTip)
		}
		if clicked.Index != 2 || !clicked.Time.Equal(starts[2]) || !clicked.End.IsZero() {
			t.Fatalf("desc missing tail click = %+v", clicked)
		}
	})
}

func TestPieSafetyAndTouchSelection(t *testing.T) {
	t.Run("pos-inf-ignored-consistently", func(t *testing.T) {
		var c *PieChart
		headless(t, func() ui.Element {
			c = Pie("inf-pie", Slice("valid", 10), Slice("inf", math.Inf(1))).PadAngle(0.4).Legend(NoLegend)
			return c
		}, 300, 200)
		g := c.view.geom
		r := &recorder{}
		c.view.m.draw(r, g)
		if fills := r.of("fill"); len(fills) != 1 {
			t.Fatalf("drew %d slices, want 1 finite slice", len(fills))
		}
		if c.view.m.share(1) != "0%" {
			t.Fatalf("inf slice share = %q, want 0%%", c.view.m.share(1))
		}
		sl := c.view.m.layout[1]
		mid := (sl.StartAngle + sl.EndAngle) / 2
		rad := float64(g.inner+g.outer) / 2
		hx := g.cx + float32(rad*math.Sin(mid))
		hy := g.cy - float32(rad*math.Cos(mid))
		if idx, ok := c.view.m.index(g, hx, hy); ok {
			t.Fatalf("index hit +Inf slice %d", idx)
		}
	})

	t.Run("short-height-clamps-canvas-side", func(t *testing.T) {
		w, _ := headless(t, func() ui.Element {
			return Pie("short", Slice("A", 1)).Title("T").Height(20)
		}, 300, 100)
		if errs := w.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected build/layout errors for Height(20)+Title: %v", errs)
		}
		plot := w.Find("root/short/plot")
		if plot == nil || plot.Bounds[2] < 0 || plot.Bounds[3] < 0 {
			t.Fatalf("invalid short pie plot bounds: %+v", plot)
		}
	})

	t.Run("first-keyboard-or-agent-tooltip-without-geom", func(t *testing.T) {
		var c *PieChart
		w, _ := headless(t, func() ui.Element {
			c = Pie("first-key", Slice("A", 30), Slice("B", 70))
			return c
		}, 400, 240)
		// Clear cached geometry to simulate keyboard/Agent selection before the first canvas paint.
		c.view.geom = nil
		ac := w.Agent()
		if _, err := ac.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/first-key", Arg: json.RawMessage(`0`)}); err != nil {
			t.Fatal(err)
		}
		if tip := w.Find("root/first-key/plot/tip"); tip == nil || !strings.Contains(tipText(tip), "A") {
			t.Fatalf("tooltip missing after first Agent selection without geom: %v", tip)
		}
	})

	t.Run("readonly-pie-does-not-hijack-ancestor", func(t *testing.T) {
		cardClicks := 0
		var c *PieChart
		w, _ := headless(t, func() ui.Element {
			c = Pie("ro", Slice("A", 50), Slice("B", 50)).Donut(0.4)
			return ui.Div().ID("card").Width(400).Height(240).
				OnClick(func(*ui.Cx) { cardClicks++ }).
				Draggable("pie-card").
				Child(c)
		}, 400, 240)
		plot := w.Find("root/card/ro/plot")
		g := c.view.geom
		ax := plot.Bounds[0] + g.cx + (g.inner+g.outer)/2
		ay := plot.Bounds[1] + g.cy
		w.ClickAt(ax, ay)
		if cardClicks != 1 {
			t.Fatalf("ancestor card clicks = %d, want 1", cardClicks)
		}
		if err := w.StartDrag("root/card/ro/plot"); err != nil {
			t.Fatalf("readonly pie blocked ancestor Draggable: %v", err)
		}
		w.Press("escape")
	})

	t.Run("drag-release-and-touch-direct-click", func(t *testing.T) {
		var clicked []string
		var c *PieChart
		ref := new(ui.Ref)
		var probeErr string
		var probeRan bool
		w, _ := headless(t, func() ui.Element {
			c = Pie("touch", Slice("A", 50), Slice("B", 50)).Donut(0.4).
				OnClick(func(_ *ui.Cx, h Hover) { clicked = append(clicked, h.Label) })
			return ui.Div().Column().Width(400).Height(280).
				Child(c).
				Child(ui.Canvas(func(*ui.Painter) {}).ID("probe").Size(16).Ref(ref).
					OnClick(func(cx *ui.Cx) {
						probeRan = true
						g := c.view.geom
						lx := g.cx + (g.inner+g.outer)/2
						ly := g.cy
						// White-box nil-geometry guard must not mutate ax/ay.
						c.view.ax, c.view.ay = 7, 9
						if c.view.pointer(nil, 42, 43) || c.view.ax != 7 || c.view.ay != 9 {
							probeErr = "pointer(nil) mutated state when not hovering"
							return
						}
						// White-box touch path with no prior PointerMove.
						c.view.hovering, c.view.hoverIdx = false, -1
						c.view.drag(cx, c.view.m, ref, c.view.geom, ui.DragEvent{Phase: ui.DragStart, LocalX: lx, LocalY: ly})
						if !c.view.hovering || c.view.hoverIdx != 0 {
							probeErr = "DragStart did not select slice A"
							return
						}
						c.view.drag(cx, c.view.m, ref, c.view.geom, ui.DragEvent{Phase: ui.DragEnd, LocalX: lx, LocalY: ly})
						// Touch inside the donut hole must clear hover without firing OnClick.
						c.view.drag(cx, c.view.m, ref, c.view.geom, ui.DragEvent{Phase: ui.DragStart, LocalX: g.cx, LocalY: g.cy})
						c.view.drag(cx, c.view.m, ref, c.view.geom, ui.DragEvent{Phase: ui.DragEnd, LocalX: g.cx, LocalY: g.cy})
						if c.view.hovering {
							probeErr = "hole DragStart/DragEnd left hovering true"
						}
					}))
		}, 400, 280)

		plot := w.Find("root/touch/plot")
		g := c.view.geom
		ax := plot.Bounds[0] + g.cx + (g.inner+g.outer)/2
		ay := plot.Bounds[1] + g.cy
		bx := plot.Bounds[0] + g.cx - (g.inner+g.outer)/2
		by := plot.Bounds[1] + g.cy
		hx := plot.Bounds[0] + g.cx
		hy := plot.Bounds[1] + g.cy

		// Press on slice A, release inside the hole: no OnClick and tooltip cleared.
		w.PressAt(ax, ay)
		w.ReleaseAt(hx, hy)
		if len(clicked) != 0 || c.view.hovering || w.Find("root/touch/plot/tip") != nil {
			t.Fatalf("press-slice release-hole: clicked=%v hovering=%v tip=%v", clicked, c.view.hovering, w.Find("root/touch/plot/tip"))
		}

		// Long drag from slice A to slice B: no OnClick.
		w.Drag(ax, ay, bx, by)
		if len(clicked) != 0 {
			t.Fatalf("long drag fired OnClick: %v", clicked)
		}

		// Desktop hover + click fires OnClick exactly once.
		w.HoverAt(ax, ay)
		w.ClickAt(ax, ay)
		if strings.Join(clicked, ",") != "A" {
			t.Fatalf("hover+click clicked = %v, want [A]", clicked)
		}

		// White-box direct touch DragStart+DragEnd without prior PointerMove.
		clicked = nil
		w.Click("root/probe")
		if !probeRan || probeErr != "" {
			t.Fatalf("white-box touch probe failed: ran=%v err=%q", probeRan, probeErr)
		}
		if strings.Join(clicked, ",") != "A" {
			t.Fatalf("white-box touch clicked = %v, want [A]", clicked)
		}
	})
}

func expectedFirstSliceTooltipRel(m *pieModel, plotW, plotH float32) (relX, relY float32) {
	cx0, cy0, inner, outer := m.radii(plotW, plotH)
	sl := m.layout[0]
	mid := (sl.StartAngle + sl.EndAngle) / 2
	r := float64(inner+outer) / 2
	ax := cx0 + float32(r*math.Sin(mid))
	ay := cy0 - float32(r*math.Cos(mid))
	// tooltipAt places a 0x0 anchor at (ax, ay+tipGap), and Beside().Gap(tipGap)
	// positions the tooltip card tipGap right of it and tipGap above its top.
	return ax + tipGap, ay
}

func assertTipRelNear(t *testing.T, label string, tip, plot [4]float32, wantX, wantY, winW, winH float32) {
	t.Helper()
	if tip[0]+tip[2] >= winW || tip[1]+tip[3] >= winH {
		t.Fatalf("%s tooltip was clamped against window %vx%v: tip=%v", label, winW, winH, tip)
	}
	gotX, gotY := tip[0]-plot[0], tip[1]-plot[1]
	if math.Abs(float64(gotX-wantX)) > 1.5 || math.Abs(float64(gotY-wantY)) > 1.5 {
		t.Fatalf("%s tooltip rel = (%.2f, %.2f), want (%.2f, %.2f) (plot=%v tip=%v)",
			label, gotX, gotY, wantX, wantY, plot, tip)
	}
}

func TestPieKeyboardHighlightResize(t *testing.T) {
	const winW1, winW2, winH = 420, 640, 360
	var c *PieChart
	w, _ := headless(t, func() ui.Element {
		// Long legend labels force plot width compression at 420px while leaving
		// enough room on the right and bottom so the tooltip never flips or clamps.
		c = Pie("resize-pie", Slice("Alpha-series-label", 25), Slice("Beta-series-label", 75)).Height(280)
		return c
	}, winW1, winH)
	w.Focus("root/resize-pie")
	w.Press("right")
	plot1 := w.Find("root/resize-pie/plot").Bounds
	tip1 := w.Find("root/resize-pie/plot/tip")
	if tip1 == nil || !strings.Contains(tipText(tip1), "Alpha") {
		t.Fatalf("initial keyboard tooltip missing: %v", tip1)
	}
	oldRelX, oldRelY := expectedFirstSliceTooltipRel(c.view.m, plot1[2], plot1[3])
	assertTipRelNear(t, "initial", tip1.Bounds, plot1, oldRelX, oldRelY, winW1, winH)

	w.Resize(winW2, winH, 1)
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatalf("resize errors: %v", errs)
	}
	plot2 := w.Find("root/resize-pie/plot").Bounds
	tip2 := w.Find("root/resize-pie/plot/tip")
	if tip2 == nil || !strings.Contains(tipText(tip2), "Alpha") {
		t.Fatalf("resized keyboard tooltip missing: %v", tip2)
	}
	if plot2[2] == plot1[2] && plot2[3] == plot1[3] {
		t.Fatalf("plot size did not change after resize: before=%v after=%v", plot1, plot2)
	}
	newRelX, newRelY := expectedFirstSliceTooltipRel(c.view.m, plot2[2], plot2[3])
	if math.Abs(float64(newRelX-oldRelX)) < 10 || math.Abs(float64(newRelY-oldRelY)) < 10 {
		t.Fatalf("expected >=10px shift on both axes: old=(%.2f, %.2f) new=(%.2f, %.2f)",
			oldRelX, oldRelY, newRelX, newRelY)
	}
	assertTipRelNear(t, "resized", tip2.Bounds, plot2, newRelX, newRelY, winW2, winH)
	if c.view.geom == nil {
		t.Fatal("expected measured geometry after resize")
	}
	t.Logf("plot1=%v tip1=%v wantRel1=(%.2f, %.2f); plot2=%v tip2=%v wantRel2=(%.2f, %.2f)",
		plot1, tip1.Bounds, oldRelX, oldRelY, plot2, tip2.Bounds, newRelX, newRelY)
}

type pieObservedParent struct {
	ui.Observed
	height float32
	title  string
	sliceA float64
	chart  *PieChart
}

func (p *pieObservedParent) Render(*ui.Cx) ui.Element {
	// Save the chart pointer only when the output reaches Build, so diagnostic
	// Notify reruns never replace it with an unbuilt twin.
	var chart *PieChart
	height, title, sliceA := p.height, p.title, p.sliceA
	return ui.Div().Column().Width(400).Height(360).
		Child(ui.Div().ID("apply").Size(16).OnClick(func(cx *ui.Cx) {
			p.height = 280
			p.title = "Updated"
			p.sliceA = 80
			cx.Notify()
		})).
		Child(ui.Observe(func(*ui.Cx) ui.Element {
			if chart == nil {
				chart = Pie("rebuild-pie", Slice("A", sliceA), Slice("B", 70)).Height(height).Title(title)
				p.chart = chart
			}
			return chart
		}))
}

func TestPieKeyboardHighlightRebuildHeightTitle(t *testing.T) {
	parent := &pieObservedParent{height: 180, title: "Initial", sliceA: 30}
	w, _ := headless(t, func() ui.Element { return ui.Embed(parent) }, 400, 360)
	w.Focus("root/rebuild-pie")
	w.Press("right")
	tip1 := w.Find("root/rebuild-pie/plot/tip")
	if tip1 == nil || !strings.Contains(tipText(tip1), "30%") {
		t.Fatalf("initial tooltip = %v, want 30%%", tip1)
	}
	if parent.chart.view.geom == nil {
		t.Fatal("expected initial measured geometry")
	}
	oldH := parent.chart.view.geom.h
	b1 := tip1.Bounds

	// Update via the Observed parent's own cx.Notify so Pass 1 reuses pieChartView
	// without falling back to the previous shown frame.
	w.Click("root/apply")
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatalf("rebuild errors: %v", errs)
	}
	if got := w.Find("root/rebuild-pie").Label; got != "Updated" {
		t.Fatalf("label = %q, want Updated (must not fall back to stale shown frame)", got)
	}
	tip2 := w.Find("root/rebuild-pie/plot/tip")
	if tip2 == nil || !strings.Contains(tipText(tip2), "80") {
		t.Fatalf("updated tooltip = %v, want new slice data", tip2)
	}
	if tip2.Bounds == b1 {
		t.Fatalf("tooltip did not update for new Height: before=%v after=%v", b1, tip2.Bounds)
	}
	if parent.chart.view.geom == nil || parent.chart.view.geom.h <= oldH {
		t.Fatalf("measured geom height did not grow: before=%v after=%+v", oldH, parent.chart.view.geom)
	}
}

func TestPiePass0SizeChangeRollbackRecover(t *testing.T) {
	const winW, winH = 560, 600
	var tripped ui.Value[bool]
	failArmed := false
	height := float32(200)
	pass0ProbeCalls := 0
	pass1FailBuilds := 0
	var c *PieChart
	w, _ := headless(t, func() ui.Element {
		c = Pie("rb-pie", Slice("A", 25), Slice("B", 75)).Height(height)
		root := ui.Div().ID("wrap").Column().WidthFull().Child(c)
		root.Child(ui.Div().ID("probe").Height(height).OnSizeChange(func(_ *ui.Cx, _ ui.Size) {
			if failArmed {
				pass0ProbeCalls++
				tripped.Set(true)
			}
		}))
		root.Child(ui.Observe(func(cx *ui.Cx) ui.Element {
			if failArmed && tripped.Get(cx) {
				pass1FailBuilds++
				return ui.Fail(errors.New("pass1 sibling failure"))
			}
			return ui.Div()
		}))
		return root
	}, winW, winH)
	w.Focus("root/wrap/rb-pie")
	w.Press("right")
	plot1 := w.Find("root/wrap/rb-pie/plot").Bounds
	tip1 := w.Find("root/wrap/rb-pie/plot/tip")
	if tip1 == nil {
		t.Fatal("expected initial keyboard tooltip")
	}
	oldRelX, oldRelY := expectedFirstSliceTooltipRel(c.view.m, plot1[2], plot1[3])
	assertTipRelNear(t, "initial", tip1.Bounds, plot1, oldRelX, oldRelY, winW, winH)

	// Height changes so Pass 0 completes layout and fires OnSizeChange for both
	// rb-pie/plot (updating plotSize) and probe; Pass 1 then injects sibling failure.
	w.Run(func(app *ui.App) {
		height = 260
		failArmed = true
		app.SetTheme(ui.LightTheme())
	})
	if pass0ProbeCalls != 1 || pass1FailBuilds < 1 {
		t.Fatalf("expected Pass 0 OnSizeChange before Pass 1 failure: probeCalls=%d failBuilds=%d", pass0ProbeCalls, pass1FailBuilds)
	}
	errs := w.Errors()
	if len(errs) == 0 {
		t.Fatal("expected Pass 1 sibling build failure")
	}
	errsBefore := len(errs)

	// Recover without calling Resize; plotSize and tooltip must match the 260px pie.
	w.Run(func(app *ui.App) {
		failArmed = false
		app.SetTheme(ui.LightTheme())
	})
	if got := w.Errors(); len(got) != errsBefore {
		t.Fatalf("recovery errors: %v", got[errsBefore:])
	}
	plot2 := w.Find("root/wrap/rb-pie/plot").Bounds
	tip2 := w.Find("root/wrap/rb-pie/plot/tip")
	if tip2 == nil || !strings.Contains(tipText(tip2), "A") {
		t.Fatalf("tooltip missing after rollback recovery: %v", tip2)
	}
	if c.view.geom == nil || c.view.geom.h != 260 {
		t.Fatalf("recovered geom = %+v, want height 260", c.view.geom)
	}
	newRelX, newRelY := expectedFirstSliceTooltipRel(c.view.m, plot2[2], plot2[3])
	if math.Abs(float64(newRelX-oldRelX)) < 10 || math.Abs(float64(newRelY-oldRelY)) < 10 {
		t.Fatalf("expected >=10px shift on both axes: old=(%.2f, %.2f) new=(%.2f, %.2f)",
			oldRelX, oldRelY, newRelX, newRelY)
	}
	assertTipRelNear(t, "recovered", tip2.Bounds, plot2, newRelX, newRelY, winW, winH)
	t.Logf("plot1=%v tip1=%v wantRel1=(%.2f, %.2f); plot2=%v tip2=%v wantRel2=(%.2f, %.2f)",
		plot1, tip1.Bounds, oldRelX, oldRelY, plot2, tip2.Bounds, newRelX, newRelY)

	// Subsequent Resize must keep tracking cleanly.
	plotBefore := plot2
	w.Resize(200, winH, 1)
	if got := w.Errors(); len(got) != errsBefore {
		t.Fatalf("post-recovery resize errors: %v", got[errsBefore:])
	}
	if plotAfter := w.Find("root/wrap/rb-pie/plot").Bounds; plotAfter == plotBefore {
		t.Fatalf("plot bounds unchanged on post-recovery resize: %v", plotAfter)
	}
	if tip3 := w.Find("root/wrap/rb-pie/plot/tip"); tip3 == nil || !strings.Contains(tipText(tip3), "A") {
		t.Fatalf("tooltip missing after post-recovery resize: %v", tip3)
	}
}

type pieTabView struct {
	id     string
	slices []*PieSlice
	chart  *PieChart
}

func (v *pieTabView) Render(*ui.Cx) ui.Element {
	v.chart = Pie(v.id, v.slices...).Height(200)
	return v.chart
}

func TestPieCrossViewSameIDSameSizeReplace(t *testing.T) {
	tabA := &pieTabView{id: "shared-pie", slices: []*PieSlice{Slice("Alpha", 50), Slice("Beta", 50)}}
	tabB := &pieTabView{id: "shared-pie", slices: []*PieSlice{Slice("Gamma", 60), Slice("Delta", 40)}}
	showB := false
	w, _ := headless(t, func() ui.Element {
		if showB {
			return ui.Embed(tabB)
		}
		return ui.Embed(tabA)
	}, 400, 240)
	w.Focus("root/shared-pie")
	w.Press("right")
	if tip := w.Find("root/shared-pie/plot/tip"); tip == nil || !strings.Contains(tipText(tip), "Alpha") {
		t.Fatalf("tabA tooltip = %v, want Alpha", tip)
	}
	// Swap to tabB with identical chart ID and dimensions without an empty gap frame.
	w.Run(func(app *ui.App) {
		showB = true
		app.SetTheme(ui.LightTheme())
	})
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatalf("tab swap errors: %v", errs)
	}
	w.Focus("root/shared-pie")
	w.Press("right")
	if tip := w.Find("root/shared-pie/plot/tip"); tip == nil || !strings.Contains(tipText(tip), "Gamma") {
		t.Fatalf("tabB tooltip missing or stale after cross-view same-ID swap: %v", tip)
	}
}
