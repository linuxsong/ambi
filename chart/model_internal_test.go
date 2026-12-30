package chart

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

func TestExtremeChartValuesInternal(t *testing.T) {
	for _, xs := range [][]float64{{0.25}, {0.25, 0.25}} {
		_, p, _ := render(t, XY().ID("single").XValues(xs).Layers(AxisBottom()), 300, 100, drawState{index: -1})
		if len(p.xLabels) != 1 || p.xLabels[0] != "0.25" {
			t.Errorf("%v: labels %q", xs, p.xLabels)
		}
	}
	c := XY().ID("wide").XValues([]float64{-1e308, 0, 1e308}).Layers(AxisBottom())
	_, p, _ := render(t, c, 300, 100, drawState{index: -1})
	if !near(p.px[0], p.left) || !near(p.px[1], (p.left+p.right)/2) || !near(p.px[2], p.right) {
		t.Errorf("x pixels %v", p.px)
	}
	pm, err := Pie(Slice("a", 1e308), Slice("b", 1e308)).ID("large").PadAngle(0.02).freeze().resolve(core.LightTheme(), defaultStringSetData)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pm.summary, "total 2e+308") || strings.Count(pm.summary, "(50%)") != 2 {
		t.Errorf("summary %q", pm.summary)
	}
	g := pm.geometry(300, 200)
	for i, x := range []float32{g.cx + g.outer/2, g.cx - g.outer/2} {
		if j, ok := pm.index(g, x, g.cy); !ok || i != j {
			t.Errorf("slice %d: got %d, %v", i, j, ok)
		}
	}
}

func TestLineAreaBarSparklinePointsPresets(t *testing.T) {
	p50 := []float64{10, 20, math.NaN(), 40, 30}
	p99 := []float64{50, 60, 70, 80, 90}
	red := core.RGB(0xff0000)
	r, p, m := render(t, Line(S("p50", p50), S("p99", p99).Color(red)).ID("lat").XTime(times(t0, time.Minute, 5)), 400, 200, drawState{index: -1})
	strokes := r.of("stroke")
	if len(strokes) != 2 {
		t.Fatalf("strokes %d", len(strokes))
	}
	if strokes[0].color != lightPalette[0] || strokes[1].color != red || strokes[0].width != 2 {
		t.Errorf("colors %v %v width %v", strokes[0].color, strokes[1].color, strokes[0].width)
	}
	if n := subpaths(strokes[0].cmds); n != 2 {
		t.Errorf("p50 subpaths %d", n)
	}
	if n := subpaths(strokes[1].cmds); n != 1 {
		t.Errorf("p99 subpaths %d", n)
	}
	c := strokes[1].cmds
	if !near(float32(c[0].P.X), p.left) || !near(float32(c[len(c)-1].P.X), p.right) {
		t.Errorf("x %v..%v, plot %v..%v", c[0].P.X, c[len(c)-1].P.X, p.left, p.right)
	}
	if !near(float32(c[len(c)-1].P.Y), float32(p.y.Map(90))) {
		t.Errorf("y of 90: %v", c[len(c)-1].P.Y)
	}
	if len(m.series) != 2 || m.series[1].name != "p99" {
		t.Errorf("series %+v", m.series)
	}

	r, p, _ = render(t, Area(S("qps", []float64{1, 3, 2})).ID("a"), 300, 150, drawState{index: -1})
	fills := r.of("fill")
	if len(fills) != 1 || len(r.of("stroke")) != 1 {
		t.Fatalf("fills %d strokes %d", len(fills), len(r.of("stroke")))
	}
	if c0, base := fills[0].color.Resolve(core.LightTheme()), lightPalette[0].Resolve(core.LightTheme()); c0.A != 0.25 || c0.R != base.R {
		t.Errorf("fill %+v", c0)
	}
	var maxY float64
	for _, cmd := range fills[0].cmds {
		maxY = max(maxY, cmd.P.Y)
	}
	if !near(float32(maxY), p.bottom) {
		t.Errorf("baseline %v, bottom %v", maxY, p.bottom)
	}
	r, p, _ = render(t, Area(S("qps", []float64{1, 3, 2})).ID("a").Gradient().FillOpacity(0.5), 300, 150, drawState{index: -1})
	g := r.of("gradient")
	if len(g) != 1 || g[0].color.Resolve(core.LightTheme()).A != 0.5 || g[0].y != p.top || g[0].h != p.bottom {
		t.Fatalf("gradient %+v", g)
	}

	r, p, _ = render(t, Bar(S("n", []float64{10, math.NaN(), 30})).ID("b").XCategories([]string{"a", "b", "c"}), 300, 150, drawState{index: -1})
	bars := r.of("rect")
	if len(bars) != 2 {
		t.Fatalf("bars %d", len(bars))
	}
	if !near(bars[0].x, float32(p.band.Map(0))) || !near(bars[1].x, float32(p.band.Map(2))) ||
		!near(bars[0].w, float32(p.band.Bandwidth())) || bars[0].r != 2 {
		t.Errorf("bars %+v band %v", bars, p.band)
	}

	r, _, m = render(t, Sparkline([]float64{1, 3, 2}).ID("sp").Area(), 120, 24, drawState{index: -1})
	if len(r.texts()) != 0 || len(r.of("fill")) != 1 || len(r.of("stroke")) != 1 {
		t.Fatalf("sparkline texts=%v fills=%d strokes=%d", r.texts(), len(r.of("fill")), len(r.of("stroke")))
	}
	if !strings.Contains(m.summary, "3 points") {
		t.Fatalf("sparkline summary %q", m.summary)
	}

	r, _, _ = render(t, Line(S("a", []float64{1, 2, 3})).ID("pt").Points().PointSize(4), 300, 150, drawState{index: -1})
	if dots := r.of("circle"); len(dots) != 3 || dots[0].r != 4 {
		t.Fatalf("points dots %+v", dots)
	}
}

func TestHighlightAndBrushDrawing(t *testing.T) {
	// Line highlight draws vertical guideline plus haloed series dots (clipping below YMin).
	c := Line(S("a", []float64{10, 50, -5})).ID("hl").YMin(0)
	r, p, _ := render(t, c, 300, 150, drawState{index: 1, brush: true, bx0: 80, bx1: 180})
	if len(r.of("line")) == 0 || len(r.of("circle")) != 2 {
		t.Fatalf("expected vertical highlight line + 2 halo/dot circles: lines=%d circles=%d", len(r.of("line")), len(r.of("circle")))
	}
	// Three brush rectangles: fill + left edge + right edge.
	if rects := r.of("rect"); len(rects) != 3 {
		t.Fatalf("expected 3 brush rects, got %d (%+v)", len(rects), rects)
	}
	// Below YMin highlighted point skips dot.
	r2, _, _ := render(t, c, 300, 150, drawState{index: 2})
	if len(r2.of("circle")) != 0 {
		t.Fatalf("below YMin highlight must not draw circle, got %d", len(r2.of("circle")))
	}
	// Out-of-bounds X highlight is skipped cleanly.
	r3, _, _ := render(t, Line(S("a", []float64{1, 2, 3})).XValues([]float64{0, 1, 2}).XDomain(10, 20), 300, 150, drawState{index: 0})
	if len(r3.of("circle")) != 0 {
		t.Fatalf("out-of-domain highlight must skip drawing")
	}
	// Category highlight draws band rect.
	rb, _, _ := render(t, Bar(S("n", []float64{10, 20})).XCategories([]string{"a", "b"}), 300, 150, drawState{index: 1})
	if len(rb.of("rect")) != 3 {
		t.Fatalf("expected 2 bars + 1 highlight band rect, got %d", len(rb.of("rect")))
	}
	// Reversed brush zero-width skips drawing.
	r4, _, _ := render(t, Line(S("a", []float64{1, 2})), 300, 150, drawState{index: -1, brush: true, bx0: p.left, bx1: p.left})
	if len(r4.of("rect")) != 0 {
		t.Fatalf("zero-width brush should draw 0 rects, got %d", len(r4.of("rect")))
	}
}

func TestAutoPaddingAndTickBounds(t *testing.T) {
	_, pSmall, _ := render(t, Line(S("a", []float64{0, 10})), 300, 150, drawState{index: -1})
	_, pLarge, _ := render(t, Line(S("a", []float64{0, 1000000})), 300, 150, drawState{index: -1})
	if pLarge.left <= pSmall.left {
		t.Fatalf("expected wider Y margin for larger labels: small=%v large=%v", pSmall.left, pLarge.left)
	}
	_, pCustom, _ := render(t, XY().XValues([]float64{0, 1}).Layers(AxisLeft().Ticks(4), AxisBottom().Ticks(3)), 300, 150, drawState{index: -1})
	if len(pCustom.yTicks) == 0 || len(pCustom.xTicks) == 0 {
		t.Fatalf("expected ticks: y=%v x=%v", pCustom.yTicks, pCustom.xTicks)
	}
}

func TestMissingHoverValueAndUnsortedX(t *testing.T) {
	m := resolveChart(t, XY().ID("u").XValues([]float64{3, 1, 2}).Layers(Lines(S("a", []float64{30, 10, 20}))))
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
	// Unsorted X with XDomain exercises scanXs nearest lookup.
	mz := resolveChart(t, XY().ID("uz").XValues([]float64{10, 2, 8, 1}).XDomain(1, 9).Layers(Lines(S("a", []float64{1, 2, 3, 4}))))
	pz := mz.layout(&recorder{}, 300, 100)
	if i, ok := pz.index(mz, float32(pz.xl.Map(7.9)), pz.top+1); !ok || i != 2 {
		t.Fatalf("unsorted zoomed nearest = (%d, %v), want (2, true)", i, ok)
	}
}

func TestDrawLayerAndHit(t *testing.T) {
	var scales Scales
	c := XY().ID("d").XValues([]float64{0, 10}).YDomain(0, 100).Layers(
		Lines(S("a", []float64{0, 100})),
		Draw(func(_ *core.Painter, s Scales) { scales = s }).Hit(func(s Scales, _, y float32) (int, bool) { return 1, y < s.Y(50) }),
	)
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
	cat := resolveChart(t, XY().ID("c").XCategories([]string{"a", "b"}).Layers(Bars(S("n", []float64{1, 2}))))
	cp := cat.layout(&recorder{}, 200, 100)
	if x, w := (Scales{cp}).Band(1); !near(x, float32(cp.band.Map(1))) || w <= 0 {
		t.Errorf("band %v %v", x, w)
	}
}

func TestFormatValueAndIsolatedAndZoom(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{
		{0, "0"},
		{math.Copysign(0, -1), "0"},
		{1234.56789, "1,234.5679"},
		{-1000000, "-1,000,000"},
		{math.NaN(), "–"},
		{math.Inf(1), "Inf"},
		{math.Inf(-1), "-Inf"},
	} {
		if got := formatValue(tc.v); got != tc.want {
			t.Errorf("formatValue(%v) = %q, want %q", tc.v, got, tc.want)
		}
	}

	nan := math.NaN()
	r, _, m := render(t, Line(S("a", []float64{1, nan, 5, nan, 3, 4})).ID("i"), 300, 150, drawState{index: -1})
	dots := r.of("circle")
	if len(dots) != 4 || dots[0].r != 4.75 || dots[0].color != m.th.bg || dots[1].r != 3.25 || dots[1].color != lightPalette[0] {
		t.Fatalf("isolated dots %+v", dots)
	}

	ts := times(t0, time.Minute, 60)
	vals := make([]float64, 60)
	for i := range vals {
		vals[i] = float64(i)
	}
	vals[5] = 1000
	_, zp, _ := render(t, Line(S("v", vals)).ID("z").XTime(ts).XTimeDomain(ts[38], ts[49]), 600, 200, drawState{index: -1})
	if zp.y.Domain[1] > 60 || zp.y.Domain[0] > 38 {
		t.Errorf("zoomed y domain %v", zp.y.Domain)
	}
	// Empty data & all-missing data render safely.
	rEmpty, _, mEmpty := render(t, Line(S("e", nil)), 200, 100, drawState{index: -1})
	if len(rEmpty.of("stroke")) != 1 || !strings.Contains(mEmpty.summary, "0 points") {
		t.Fatalf("empty chart summary=%q", mEmpty.summary)
	}
}

func TestAgentBrushCoordinates(t *testing.T) {
	var brushed []Range
	m := &model{kind: xNumber, onBrush: func(_ *core.Cx, r Range) { brushed = append(brushed, r) }}
	brush := func(from, to string) error {
		return m.agentBrush(nil, brushArg{From: json.RawMessage(from), To: json.RawMessage(to)})
	}
	for _, raw := range []string{`null`, `"NaN"`, `"+Inf"`, `"-Inf"`, `1e400`, `"1e400"`, `{}`} {
		if err := brush(raw, "1"); !errors.Is(err, core.ErrInvalidInput) {
			t.Errorf("from %s: %v", raw, err)
		}
		if err := brush("0", raw); !errors.Is(err, core.ErrInvalidInput) {
			t.Errorf("to %s: %v", raw, err)
		}
	}
	if len(brushed) != 0 {
		t.Fatalf("invalid coordinates triggered OnBrush: %v", brushed)
	}
	if err := brush("0", `"1.5"`); err != nil || !slices.Equal(brushed, []Range{{0, 1.5}}) {
		t.Fatalf("numeric brush: %v, %v", brushed, err)
	}
	if err := brush("5", "2"); err != nil || brushed[1] != (Range{From: 2, To: 5}) {
		t.Fatalf("reversed brush: %v, %v", brushed, err)
	}
	m.kind, m.cats = xCategory, []string{"NaN", "b"}
	if err := brush(`"b"`, `"missing"`); !errors.Is(err, core.ErrInvalidInput) {
		t.Errorf("unknown category: %v", err)
	}
	if err := brush(`"b"`, `"NaN"`); err != nil || brushed[2] != (Range{From: 0, To: 1}) {
		t.Fatalf("category brush: %v, %v", brushed, err)
	}
	ts := times(t0, time.Minute, 5)
	mTime := &model{kind: xTime, times: ts, onBrush: func(_ *core.Cx, r Range) { brushed = append(brushed, r) }}
	if err := mTime.agentBrush(nil, brushArg{From: json.RawMessage(`"bad-time"`), To: json.RawMessage(`0`)}); !errors.Is(err, core.ErrInvalidInput) {
		t.Fatalf("bad time accepted: %v", err)
	}
	arg, _ := json.Marshal(ts[3].Format(time.RFC3339))
	if err := mTime.agentBrush(nil, brushArg{From: arg, To: json.RawMessage(`0`)}); err != nil {
		t.Fatalf("valid RFC3339 time rejected: %v", err)
	}
	// Missing OnBrush handler returns ErrInvalidInput.
	if err := (&model{}).agentBrush(nil, brushArg{}); !errors.Is(err, core.ErrInvalidInput) {
		t.Fatalf("missing OnBrush returned %v, want ErrInvalidInput", err)
	}
}

func TestHoverEndAndPieOverflowInternal(t *testing.T) {
	starts := times(t0, 10*time.Minute, 3)
	chartEnds := times(t0.Add(5*time.Minute), 10*time.Minute, 3)
	layerEnds := times(t0.Add(8*time.Minute), 10*time.Minute, 3)
	m := resolveChart(t, XY().ID("override").XTime(starts).Until(chartEnds).Layers(
		Bars(S("primary", []float64{1, 2, 3})).Until(layerEnds),
	))
	for i := range starts {
		assertHoverEndExact(t, "layer-override", m.hover(i).End, layerEnds[i])
	}
	m2 := resolveChart(t, XY().ID("fallback").XTime(starts).Until(chartEnds).Layers(
		Bars(S("primary", []float64{4, 5, 6})),
	))
	assertHoverEndExact(t, "chart-fallback", m2.hover(1).End, chartEnds[1])

	// Zero-total pie draws translucent placeholder ring; +Inf slice gets 0% and no fill.
	pmZero, err := Pie(Slice("zero", 0), Slice("neg", -5), Slice("nan", math.NaN())).freeze().resolve(core.LightTheme(), defaultStringSetData)
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	g := pmZero.geometry(200, 200)
	pmZero.draw(r, g)
	if len(r.of("circle")) != 1 || pmZero.share(0) != "0%" {
		t.Fatalf("zero pie circles=%d share=%q", len(r.of("circle")), pmZero.share(0))
	}
	if _, ok := pmZero.index(g, g.cx+g.outer/2, g.cy); ok {
		t.Fatal("zero pie should not hit any slice")
	}

	pmInf, err := Pie(Slice("valid", 10), Slice("inf", math.Inf(1)), nil).PadAngle(0.4).Legend(NoLegend).freeze().resolve(core.LightTheme(), defaultStringSetData)
	if err != nil {
		t.Fatal(err)
	}
	r2 := &recorder{}
	g2 := pmInf.geometry(300, 200)
	pmInf.draw(r2, g2)
	if len(r2.of("fill")) != 1 || pmInf.share(1) != "0%" {
		t.Fatalf("+Inf pie fills=%d share=%q", len(r2.of("fill")), pmInf.share(1))
	}
}

func TestTooltipRowsSortAndDefaultFormat(t *testing.T) {
	h := Hover{
		Label: "t",
		Values: []Value{
			{Series: "mid", Value: 20},
			{Series: "nan", Value: math.NaN()},
			{Series: "lo", Value: 5},
			{Series: "hi", Value: 50},
		},
	}
	asc := tooltipRows(h, &tipFormat{sort: Asc})
	if len(asc) != 3 || asc[0].name != "lo" || asc[2].name != "hi" {
		t.Fatalf("asc sort = %+v", asc)
	}
	desc := tooltipRows(h, &tipFormat{sort: Desc, value: func(v float64) string { return formatValue(v) + "ms" }})
	if len(desc) != 3 || desc[0].name != "hi" || desc[0].value != "50ms" || desc[2].name != "lo" {
		t.Fatalf("desc sort = %+v", desc)
	}
	share := tooltipRows(Hover{Values: []Value{{Series: "200", Value: 930}}}, &tipFormat{share: "98.7%"})
	if len(share) != 1 || share[0].name != "930" || share[0].value != "98.7%" {
		t.Fatalf("share row = %+v", share)
	}
}

func TestXYBuildLayoutAnchorEstimatesAndFallbacks(t *testing.T) {
	m := resolveChart(t, Line(S("a", []float64{1, 200, 3000})).XValues([]float64{0, 1, 2}))
	pEst := m.layoutAnchor(320, 180, padMetricsState{})
	if pEst.right <= pEst.left || pEst.bottom <= pEst.top {
		t.Fatalf("invalid estimated layout: %+v", pEst)
	}
	// With YDomain + custom format + TickValues.
	m2 := resolveChart(t, XY().YDomain(0, 100).YFormat(func(v float64) string { return formatValue(v) + "%" }).Layers(
		AxisLeft().TickValues(0, 50, 100),
		Lines(S("a", []float64{10, 50, 90})),
	))
	pEst2 := m2.layoutAnchor(300, 160, padMetricsState{})
	if pEst2.left <= 0 {
		t.Fatalf("expected positive estimated left margin, got %v", pEst2.left)
	}
	// Calling layoutAnchor with measured metrics reuses them directly.
	pMeas := m2.layoutAnchor(300, 160, padMetricsState{labelH: 14, labelW: 42, valid: true})
	if pMeas.labelW != 42 || pMeas.labelH != 14 {
		t.Fatalf("measured metrics ignored: labelW=%v labelH=%v", pMeas.labelW, pMeas.labelH)
	}
}

func TestPieValidationAndNilSafety(t *testing.T) {
	var nilSlice *PieSlice
	var nilPie *PieChart
	if nilSlice.Color(core.Black) != nil {
		t.Fatal("nil PieSlice.Color returned non-nil")
	}
	if nilPie.ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Private().
		Donut(0.5).PadAngle(0.02).Legend(Bottom).Colors(core.Black).
		Tooltip(nil).OnClick(nil).Title("t").Label("l").Height(100).Element() != nil {
		t.Fatal("nil PieChart chain returned non-nil")
	}
	for _, tc := range []struct {
		name    string
		pie     *PieChart
		wantSub string
	}{
		{"height_zero", Pie(Slice("a", 1)).Height(0), "Height must be finite and positive"},
		{"height_named", Pie(Slice("a", 1)).ID("p").Height(-1), `chart "p": Height must be finite and positive`},
		{"donut_nan", Pie(Slice("a", 1)).Donut(float32(math.NaN())), "Donut must be finite"},
		{"pad_inf", Pie(Slice("a", 1)).PadAngle(float32(math.Inf(1))), "PadAngle must be finite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.pie.freeze().resolve(core.LightTheme(), defaultStringSetData)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("resolve err = %v, want %q", err, tc.wantSub)
			}
		})
	}
	// Highlight / Tooltip layer validation.
	for _, tc := range []struct {
		name    string
		xy      *XYChart
		wantSub string
	}{
		{"highlight_neg_size", XY().Layers(Highlight().PointSize(-1)), "Highlight: PointSize must be finite and non-negative"},
		{"tooltip_timefmt_no_xtime", Line(S("a", nil)).Add(Tooltip().TimeFormat(func(tm time.Time) string { return tm.Format("15:04") })), "Tooltip: TimeFormat needs XTime"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.xy.freeze().resolve(core.LightTheme(), defaultStringSetData)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("resolve err = %v, want %q", err, tc.wantSub)
			}
		})
	}
	// Typed-nil Highlight, Tooltip, Brush layers are dropped safely without reflect.
	var (
		nilHL    *HighlightLayer
		nilTip   *TooltipLayer
		nilBrush *BrushLayer
		nilDraw  *DrawLayer
	)
	if nilHL.PointSize(4) != nil || nilTip.Sort(Asc).TimeFormat(nil).Content(nil) != nil || nilDraw.Hit(nil) != nil {
		t.Fatal("typed-nil interactive layers failed nil safety")
	}
	c := XY().Layers(nilHL, nilTip, nilBrush, Lines(S("a", []float64{1, 2})))
	if len(c.layers) != 1 {
		t.Fatalf("expected typed-nil interactive layers dropped except Lines, got %d", len(c.layers))
	}
}

func BenchmarkXYChartSummary(b *testing.B) {
	const n = 10000
	ts := times(t0, time.Second, n)
	c := Line(
		S("p50", wave(n, 0)),
		S("p95", wave(n, 1)),
		S("p99", wave(n, 2)),
	).ID("summary").XTime(ts)
	m, err := c.freeze().resolve(core.LightTheme(), defaultStringSetData)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink string
	for range b.N {
		sink = m.describe()
	}
	if sink == "" {
		b.Fatal("empty summary")
	}
}
