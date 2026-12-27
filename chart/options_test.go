package chart_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestXYOptionsErrorBoundaryAndEdgeNumbers(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	s1 := chart.S("a", []float64{1, 2})
	s2 := chart.S("b", []float64{3, 4})

	t.Run("all_validation_error_branches", func(t *testing.T) {
		cases := []struct {
			name    string
			build   func() *chart.XYChart
			wantSub string
		}{
			// Domain validation + anonymous prefix check.
			{
				name:    "anonymous_ydomain_nan",
				build:   func() *chart.XYChart { return chart.Line(s1).YDomain(math.NaN(), 10) },
				wantSub: "chart: YDomain must be finite",
			},
			{
				name:    "named_ydomain_inf",
				build:   func() *chart.XYChart { return chart.Line(s1).ID("yinf").YDomain(0, math.Inf(1)) },
				wantSub: `chart "yinf": YDomain must be finite`,
			},
			{
				name:    "ymin_non_finite",
				build:   func() *chart.XYChart { return chart.Line(s1).YMin(math.Inf(-1)) },
				wantSub: "YMin must be finite",
			},
			{
				name:    "xdomain_non_finite",
				build:   func() *chart.XYChart { return chart.Line(s1).XValues([]float64{0, 1}).XDomain(0, math.NaN()) },
				wantSub: "XDomain must be finite",
			},
			// X axis option combinations (7 rules).
			{
				name:    "xtimedomain_needs_xtime",
				build:   func() *chart.XYChart { return chart.Line(s1).XTimeDomain(t0, t1) },
				wantSub: "XTimeDomain needs XTime",
			},
			{
				name:    "xdomain_disallowed_on_xtime",
				build:   func() *chart.XYChart { return chart.Line(s1).XTime([]time.Time{t0, t1}).XDomain(0, 1) },
				wantSub: "XDomain does not apply to XTime",
			},
			{
				name:    "xdomain_disallowed_on_xcategories",
				build:   func() *chart.XYChart { return chart.Line(s1).XCategories([]string{"x", "y"}).XDomain(0, 1) },
				wantSub: "XDomain does not apply to XCategories",
			},
			{
				name: "xtimeformat_needs_xtime",
				build: func() *chart.XYChart {
					return chart.Line(s1).XTimeFormat(func(t time.Time) string { return t.String() })
				},
				wantSub: "XTimeFormat needs XTime",
			},
			{
				name: "xformat_disallowed_on_xtime",
				build: func() *chart.XYChart {
					return chart.Line(s1).XTime([]time.Time{t0, t1}).XFormat(func(v float64) string { return fmt.Sprint(v) })
				},
				wantSub: "XFormat does not apply to XTime",
			},
			{
				name: "xformat_disallowed_on_xcategories",
				build: func() *chart.XYChart {
					return chart.Line(s1).XCategories([]string{"x", "y"}).XFormat(func(v float64) string { return fmt.Sprint(v) })
				},
				wantSub: "XFormat does not apply to XCategories",
			},
			// Axis validation (4 rules across AxisLeft and AxisBottom).
			{
				name:    "axis_left_negative_ticks",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.AxisLeft().Ticks(-1), chart.Lines(s1)) },
				wantSub: "AxisLeft: Ticks must be between 0 and 1024",
			},
			{
				name:    "axis_bottom_too_many_ticks",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.AxisBottom().Ticks(2000), chart.Lines(s1)) },
				wantSub: "AxisBottom: Ticks must be between 0 and 1024",
			},
			{
				name:    "axis_left_ticktimes_needs_time",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.AxisLeft().TickTimes(t0), chart.Lines(s1)) },
				wantSub: "AxisLeft: TickTimes and TimeFormat need a time axis",
			},
			{
				name: "axis_bottom_timeformat_needs_time",
				build: func() *chart.XYChart {
					return chart.XY().Layers(chart.AxisBottom().TimeFormat(func(time.Time) string { return "" }), chart.Lines(s1))
				},
				wantSub: "AxisBottom: TickTimes and TimeFormat need a time axis",
			},
			{
				name: "axis_bottom_tickvalues_disallowed_on_time",
				build: func() *chart.XYChart {
					return chart.XY().XTime([]time.Time{t0, t1}).Layers(chart.AxisBottom().TickValues(1, 2), chart.Lines(s1))
				},
				wantSub: "AxisBottom: TickValues and Format do not apply to a time axis",
			},
			{
				name: "axis_bottom_format_disallowed_on_category",
				build: func() *chart.XYChart {
					return chart.XY().XCategories([]string{"a", "b"}).Layers(chart.AxisBottom().Ticks(2), chart.Lines(s1))
				},
				wantSub: "AxisBottom: a category axis has one tick per category",
			},
			// Bars validation (4 rules).
			{
				name:    "bars_single_series_only",
				build:   func() *chart.XYChart { return chart.XY().XCategories([]string{"a", "b"}).Layers(chart.Bars(s1, s2)) },
				wantSub: "Bars draws one series, got 2",
			},
			{
				name:    "bars_until_needs_xtime",
				build:   func() *chart.XYChart { return chart.Bar(s1).XCategories([]string{"a", "b"}).Until([]time.Time{t1}) },
				wantSub: "Until needs XTime",
			},
			{
				name:    "bars_xtime_needs_until",
				build:   func() *chart.XYChart { return chart.Bar(s1).XTime([]time.Time{t0, t1}) },
				wantSub: "Bars on an XTime chart needs Until",
			},
			{
				name:    "bars_rejects_xnumber",
				build:   func() *chart.XYChart { return chart.Bar(s1).XValues([]float64{1, 2}) },
				wantSub: "Bars needs XCategories, or XTime with Until",
			},
			{
				name:    "bars_rejects_xindex",
				build:   func() *chart.XYChart { return chart.Bar(s1) },
				wantSub: "Bars needs XCategories, or XTime with Until",
			},
			// Unused default options (8 options).
			{
				name:    "unused_curve",
				build:   func() *chart.XYChart { return chart.Bar(s1).XCategories([]string{"a", "b"}).Curve(chart.Monotone) },
				wantSub: "Curve has no effect: no Lines or Areas layer",
			},
			{
				name:    "unused_linewidth",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Areas(s1)).LineWidth(3) },
				wantSub: "LineWidth has no effect: no Lines layer",
			},
			{
				name:    "unused_points",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Areas(s1)).Points() },
				wantSub: "Points has no effect: no Lines layer",
			},
			{
				name:    "unused_nopoints",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Areas(s1)).NoPoints() },
				wantSub: "NoPoints has no effect: no Lines layer",
			},
			{
				name:    "unused_pointsize",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Areas(s1)).PointSize(4) },
				wantSub: "PointSize has no effect: no Lines or Points layer",
			},
			{
				name:    "unused_fillopacity",
				build:   func() *chart.XYChart { return chart.Line(s1).FillOpacity(0.5) },
				wantSub: "FillOpacity has no effect: no Areas layer",
			},
			{
				name:    "unused_gradient",
				build:   func() *chart.XYChart { return chart.Line(s1).Gradient() },
				wantSub: "Gradient has no effect: no Areas layer",
			},
			{
				name:    "unused_barradius",
				build:   func() *chart.XYChart { return chart.Line(s1).BarRadius(4) },
				wantSub: "BarRadius has no effect: no Bars layer",
			},
			{
				name:    "unused_until",
				build:   func() *chart.XYChart { return chart.Line(s1).Until([]time.Time{t1}) },
				wantSub: "Until has no effect: no Bars layer",
			},
			// Style numeric validation: container-level + all 5 layer-level overrides.
			{
				name:    "height_zero",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(0) },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "height_nan",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(float32(math.NaN())) },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "height_zero_then_fillheight",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(0).FillHeight() },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "height_negative_then_fillheight",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(-1).FillHeight() },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "height_nan_then_fillheight",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(float32(math.NaN())).FillHeight() },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "height_pos_inf_then_fillheight",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(float32(math.Inf(1))).FillHeight() },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "height_neg_inf_then_fillheight",
				build:   func() *chart.XYChart { return chart.Line(s1).Height(float32(math.Inf(-1))).FillHeight() },
				wantSub: "Height must be finite and positive",
			},
			{
				name:    "padding_negative",
				build:   func() *chart.XYChart { return chart.Line(s1).Padding(4, 4, -1, 4) },
				wantSub: "Padding must be finite and non-negative",
			},
			{
				name:    "padding_inf",
				build:   func() *chart.XYChart { return chart.Line(s1).Padding(float32(math.Inf(1)), 0, 0, 0) },
				wantSub: "Padding must be finite and non-negative",
			},
			{
				name:    "container_linewidth_negative",
				build:   func() *chart.XYChart { return chart.Line(s1).LineWidth(-2) },
				wantSub: "LineWidth must be finite and non-negative",
			},
			{
				name:    "container_pointsize_nan",
				build:   func() *chart.XYChart { return chart.Line(s1).PointSize(float32(math.NaN())) },
				wantSub: "PointSize must be finite and non-negative",
			},
			{
				name:    "container_fillopacity_over_one",
				build:   func() *chart.XYChart { return chart.Area(s1).FillOpacity(1.2) },
				wantSub: "FillOpacity must be finite and between 0 and 1",
			},
			{
				name:    "container_fillopacity_negative",
				build:   func() *chart.XYChart { return chart.Area(s1).FillOpacity(-0.1) },
				wantSub: "FillOpacity must be finite and between 0 and 1",
			},
			{
				name:    "container_barradius_negative",
				build:   func() *chart.XYChart { return chart.Bar(s1).XCategories([]string{"a", "b"}).BarRadius(-1) },
				wantSub: "BarRadius must be finite and non-negative",
			},
			{
				name:    "layer_lines_linewidth_negative",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Lines(s1).LineWidth(-0.5)) },
				wantSub: "Lines: LineWidth must be finite and non-negative",
			},
			{
				name:    "layer_lines_pointsize_inf",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Lines(s1).PointSize(float32(math.Inf(1)))) },
				wantSub: "Lines: PointSize must be finite and non-negative",
			},
			{
				name:    "layer_areas_fillopacity_nan",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Areas(s1).FillOpacity(float32(math.NaN()))) },
				wantSub: "Areas: FillOpacity must be finite and between 0 and 1",
			},
			{
				name: "layer_bars_radius_negative",
				build: func() *chart.XYChart {
					return chart.XY().XCategories([]string{"a", "b"}).Layers(chart.Bars(s1).Radius(-3))
				},
				wantSub: "Bars: Radius must be finite and non-negative",
			},
			{
				name:    "layer_points_size_negative",
				build:   func() *chart.XYChart { return chart.XY().Layers(chart.Points(s1).Size(-1)) },
				wantSub: "Points: Size must be finite and non-negative",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotErr error
				root := core.ErrorBoundary(
					func(_ *core.Cx) core.Element { return tc.build().Element() },
					func(err error, _ func()) core.Element {
						gotErr = err
						return core.Text("err").ID("fb")
					},
				)
				h := newHeadlessVerify(t, root)
				if gotErr == nil {
					t.Fatalf("expected error containing %q, got nil", tc.wantSub)
				}
				if !strings.Contains(gotErr.Error(), tc.wantSub) {
					t.Fatalf("error = %q, want substring %q", gotErr.Error(), tc.wantSub)
				}
				mustVerifyIncremental(t, h)
			})
		}
	})

	t.Run("edge_numbers_presets_layouts_and_palette", func(t *testing.T) {
		// Palette nil/light/dark + custom dark semantic background + slice copy isolation.
		if chart.S("named", nil).Name() != "named" {
			t.Fatal("Series.Name() mismatch")
		}
		pNil := chart.Palette(nil)
		pLight := chart.Palette(core.LightTheme())
		pDark := chart.Palette(core.DarkTheme())
		if len(pNil) != 10 || len(pLight) != 10 || len(pDark) != 10 {
			t.Fatalf("unexpected palette lengths: %d %d %d", len(pNil), len(pLight), len(pDark))
		}
		if pNil[0] != pLight[0] || pLight[0] == pDark[0] {
			t.Fatal("Palette(nil) must match LightTheme and differ from DarkTheme")
		}
		customDark := core.LightTheme()
		customDark.Surface = core.RGB(0x0a0a0a)
		customDark.Background = core.ColorSurface
		if chart.Palette(customDark)[0] != pDark[0] {
			t.Fatal("isDark must resolve semantic Background color")
		}
		orig0 := pLight[0]
		pLight[0] = core.Black
		if chart.Palette(core.LightTheme())[0] != orig0 {
			t.Fatal("Palette returned aliased slice")
		}

		// Unknown Position(99) falls back to NoLegend without errors.
		posChart := chart.Line(chart.S("p", []float64{1, 2})).ID("pos99").Legend(chart.Position(99)).Element()
		hPos := newHeadlessVerify(t, posChart)
		if errs := hPos.Errors(); len(errs) != 0 {
			t.Fatalf("Position(99) errors: %v", errs)
		}
		mustVerifyIncremental(t, hPos)

		// Sparkline naming (default "value" vs explicit Label) + Area() helper.
		hSpark := newHeadlessVerify(t, core.Column(
			chart.Sparkline([]float64{1, 3, 2}).ID("spark-default").Area().Element(),
			chart.Sparkline([]float64{4, 8, 6}).ID("spark-cpu").Label("cpu").Element(),
			chart.XY().ID("area-only").Area().Layers(chart.Areas(chart.S("a", []float64{1, 2}))).Element(),
		).Style(core.NewStyle().WidthFull().Build()))
		sd, _ := hSpark.Find("spark-default")
		if !strings.Contains(sd.Value(), "1 series (value), 3 points") {
			t.Fatalf("sparkline default name = %q", sd.Value())
		}
		sc, _ := hSpark.Find("spark-cpu")
		if sc.Label() != "cpu" || !strings.Contains(sc.Value(), "1 series (cpu), 3 points") {
			t.Fatalf("sparkline labeled = label:%q val:%q", sc.Label(), sc.Value())
		}
		mustVerifyIncremental(t, hSpark)

		// Extreme numbers: all NaN, +/-Inf, single point, equal constants (0, non-zero, huge), 0x0 viewport.
		zeroViewportRoot := core.Column(
			chart.Line(chart.S("nan", []float64{math.NaN(), math.Inf(1), math.Inf(-1)})).ID("all-nan").Height(60).Element(),
			chart.Line(chart.S("single", []float64{42})).ID("single-pt").Height(60).Element(),
			chart.Line(chart.S("zero", []float64{0, 0, 0})).ID("all-zero").Height(60).Element(),
			chart.Line(chart.S("const", []float64{50, 50, 50})).ID("const-pos").Height(60).Element(),
			chart.Line(chart.S("below", []float64{1, 2})).ID("ymin-above").YMin(100).Height(60).Element(),
			chart.Line(chart.S("huge", []float64{math.MaxFloat64, math.MaxFloat64})).ID("huge-const").YMin(math.MaxFloat64).Height(60).Element(),
			chart.Line(chart.S("empty", nil)).ID("empty-series").Height(60).Element(),
			chart.XY().ID("cleared-layers").Layers().Add(nil).Height(40).Element(),
		).Style(core.NewStyle().WidthFull().Build())
		hZero := newHeadlessVerify(t, zeroViewportRoot, dev.WithSize(0, 0))
		if errs := hZero.Errors(); len(errs) != 0 {
			t.Fatalf("0x0 viewport errors: %v", errs)
		}
		nanNode, _ := hZero.Find("all-nan")
		if !strings.Contains(nanNode.Value(), "min –, max –, latest –") {
			t.Fatalf("all-nan summary = %q", nanNode.Value())
		}
		mustVerifyIncremental(t, hZero)

		// Exercise expandUpper, expandEqualExtent, nil series elements, short series padding,
		// AxisLayer.Ticks/Format/TimeFormat, LinesLayer.Curve, AreasLayer.Gradient,
		// Lines+Areas shared top edge, empty zoomed XDomain, negative zero and Inf X values,
		// and short Until slice on time bars.
		edgeBase := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
		edgeTimes := []time.Time{edgeBase, edgeBase.Add(time.Hour), edgeBase.Add(2 * time.Hour)}
		sharedEdgeSeries := chart.S("shared-top", []float64{10, 20}) // shorter than 3 X values -> NaN pad
		edgeDrawRoot := core.Column(
			chart.XY().
				ID("edge-features").
				XValues([]float64{math.Copysign(0, -1), 1, 2}).
				Height(110).
				Layers(
					chart.Grid(),
					chart.AxisLeft().Ticks(4).Format(func(v float64) string { return fmt.Sprintf("%.0f", v) }),
					chart.AxisBottom().Ticks(3).Format(func(v float64) string { return fmt.Sprintf("#%.0f", v) }).Rule(),
					chart.Areas(nil, sharedEdgeSeries).Gradient().Curve(chart.Monotone),
					chart.Lines(nil, sharedEdgeSeries).Curve(chart.Monotone),
					chart.Points(sharedEdgeSeries).Size(2),
				).Element(),
			chart.Line(chart.S("c50", []float64{50, 50})).ID("eq-50").Height(80).Element(),
			chart.Line(chart.S("cmax", []float64{math.MaxFloat64, math.MaxFloat64})).ID("eq-max").Height(80).Element(),
			chart.Line(chart.S("below-ymin", []float64{1, 2})).ID("ymin-expand").YMin(100).Height(80).Element(),
			chart.Line(chart.S("empty-zoom", []float64{1, 2})).ID("empty-zoom").XValues([]float64{0, 1}).XDomain(10, 20).Height(70).Element(),
			chart.Bar(chart.S("short-until", []float64{5, math.NaN(), 8})).
				ID("short-until-bars").
				XTime(edgeTimes).
				Until([]time.Time{edgeBase.Add(30 * time.Minute)}). // shorter than XTime
				Height(90).
				Add(chart.AxisBottom().TimeFormat(func(tm time.Time) string { return tm.Format("15:04") })).
				Element(),
			chart.Bar(chart.S("narrow-cats", []float64{1, 2, 3, 4, 5, 6, 7, 8})).
				ID("narrow-cats").
				XCategories([]string{"AlphaLongName", "BetaLongName", "GammaLongName", "DeltaLongName", "EpsilonLong", "ZetaLong", "EtaLong", "ThetaLong"}).
				Height(80).
				Element(),
		).Style(core.NewStyle().WidthFull().Build())
		hEdgeDraw := newHeadlessVerify(t, edgeDrawRoot, dev.WithSize(140, 620))
		if errs := hEdgeDraw.Errors(); len(errs) != 0 {
			t.Fatalf("edge draw errors: %v", errs)
		}
		emptyZoomNode, _ := hEdgeDraw.Find("empty-zoom")
		if !strings.Contains(emptyZoomNode.Value(), "0 of 2 points") {
			t.Fatalf("empty zoom summary = %q", emptyZoomNode.Value())
		}
		mustVerifyIncremental(t, hEdgeDraw)

		// Comprehensive rendering features: curves, isolated dots, NoPoints, YMin, YFromZero,
		// XDomain (sorted + unsorted), XTime + XTimeDomain + time-bucket Bars (same-day + cross-day),
		// category Bars (narrow truncation), Gradient + GradientInArea + BaselineBottom,
		// FillHeight, Legend Top/Right/Bottom, custom formatters and ticks, Scales methods.
		base := time.Date(2026, 7, 10, 23, 30, 0, 0, time.UTC)
		ts := []time.Time{base, base.Add(15 * time.Minute), base.Add(45 * time.Minute)}
		ends := []time.Time{base.Add(15 * time.Minute), base.Add(45 * time.Minute), base.Add(90 * time.Minute)}
		var scalesChecked bool

		richRoot := core.Column(
			chart.Area(chart.S("flat", []float64{5, 5, 5, 5, math.NaN(), 12, math.NaN(), -5, 1234.5678})).
				ID("rich-area").
				XValues([]float64{0, 1, 2, 3, 4, 5, 6, 7, 8}).
				XDomain(1, 7).
				YMin(0).
				YFromZero().
				YInclude(20).
				Curve(chart.Monotone).
				FillOpacity(0.3).
				Gradient().
				Legend(chart.Top).
				XFormat(func(v float64) string { return fmt.Sprintf("x=%.0f", v) }).
				YFormat(func(v float64) string { return fmt.Sprintf("y=%.1f", v) }).
				Height(120).
				Add(
					chart.Grid().X(),
					chart.Areas(chart.S("grad-area", []float64{1, 4, 2, 2, 2, 3, 1, 2, 3})).
						Curve(chart.Step).BaselineBottom().GradientInArea(),
					chart.Lines(chart.S("nomarks", []float64{math.NaN(), 3, math.NaN(), 1, 2, 2, 2, 4, 5})).
						NoPoints().LineWidth(1.5),
					chart.Lines(chart.S("allpts", []float64{2, 6, 4, 4, 4, 8, 2, 3, 1})).
						Points().PointSize(2.5),
					chart.Draw(func(_ *core.Painter, sc chart.Scales) {
						scalesChecked = sc.Right() > sc.Left() && sc.Bottom() > sc.Top()
						_ = sc.InvertX(sc.X(3))
						_ = sc.InvertY(sc.Y(5))
						_, _ = sc.Band(0)
					}),
				).Element(),
			chart.XY().
				ID("unsorted-x").
				XValues([]float64{10, 2, 8, math.NaN(), math.Copysign(0, -1)}).
				XDomain(1, 9).
				Padding(8, 8, 20, 32).
				Height(90).
				Layers(
					chart.AxisLeft().TickValues(0, 5, 5.01, 10).Rule(),
					chart.AxisBottom().TickValues(2, 8).Ticks(0).Rule(),
					chart.Lines(chart.S("u", []float64{-12345.5, 0, 1000, 5, 1})),
				).Element(),
			chart.Bar(chart.S("buckets", []float64{10, 25, 1000000})).
				ID("time-bars").
				XTime(ts).
				Until(ends).
				XTimeDomain(base.Add(5*time.Minute), base.Add(80*time.Minute)).
				XTimeFormat(func(tm time.Time) string { return tm.Format("01-02 15:04") }).
				BarRadius(3).
				Legend(chart.Right).
				Height(110).
				Add(
					chart.AxisBottom().TickTimes(ts[0], ts[2]),
					chart.Draw(func(_ *core.Painter, sc chart.Scales) {
						_ = sc.XTime(ts[1])
					}),
				).Element(),
			chart.Bar(chart.S("cats", []float64{3, 7, 5, 9, 2, 8})).
				ID("cat-bars").
				XCategories([]string{"VeryLongCategoryOne", "VeryLongCategoryTwo", "Three", "Four", "Five", "Six"}).
				FillHeight().
				Legend(chart.Bottom).
				Add(chart.Draw(func(_ *core.Painter, sc chart.Scales) {
					bx, bw := sc.Band(1)
					if bw <= 0 || math.IsNaN(float64(bx)) {
						t.Errorf("invalid category band: x=%v w=%v", bx, bw)
					}
					if idx := sc.InvertX(bx + bw/2); idx != 1 {
						t.Errorf("category InvertX = %v, want 1", idx)
					}
				})).Element(),
		).Style(core.NewStyle().WidthFull().Height(520).Build())

		hRich := newHeadlessVerify(t, richRoot, dev.WithSize(360, 520))
		if errs := hRich.Errors(); len(errs) != 0 {
			t.Fatalf("rich charts produced errors: %v", errs)
		}
		if !scalesChecked {
			t.Fatal("DrawLayer Scales check did not run")
		}
		areaNode, _ := hRich.Find("rich-area")
		if !strings.Contains(areaNode.Value(), "7 of 9 points") {
			t.Fatalf("expected zoomed point count in summary, got %q", areaNode.Value())
		}
		timeNode, _ := hRich.Find("time-bars")
		if !strings.Contains(timeNode.Value(), "–") {
			t.Fatalf("expected time bucket range separator in summary, got %q", timeNode.Value())
		}
		mustVerifyIncremental(t, hRich)

		// Reversed XTimeDomain time-bucket bars + valid FillHeight regressions.
		revT0 := time.Date(2026, 7, 11, 10, 0, 0, 0, time.UTC)
		revT1 := revT0.Add(30 * time.Minute)
		revT2 := revT1.Add(30 * time.Minute)
		var revAxisChecked bool
		revRoot := core.Column(
			chart.Bar(chart.S("rev-buckets", []float64{12, 34})).
				ID("rev-time-bars").
				XTime([]time.Time{revT0, revT1}).
				Until([]time.Time{revT1, revT2}).
				XTimeDomain(revT2, revT0).
				Height(100).
				Add(chart.Draw(func(_ *core.Painter, sc chart.Scales) {
					revAxisChecked = sc.XTime(revT0) > sc.XTime(revT2) &&
						math.Abs(float64(sc.XTime(revT2)-sc.Left())) <= 1 &&
						math.Abs(float64(sc.XTime(revT0)-sc.Right())) <= 1
				})).Element(),
			chart.Sparkline([]float64{2, 5, 3}).ID("spark-fill").FillHeight().Element(),
		).Style(core.NewStyle().WidthFull().Height(180).Build())
		hRev := newHeadlessVerify(t, revRoot, dev.WithSize(320, 180))
		if errs := hRev.Errors(); len(errs) != 0 {
			t.Fatalf("reversed time bars errors: %v", errs)
		}
		if !revAxisChecked {
			t.Fatal("reversed XTimeDomain axis orientation check failed")
		}
		revNode, ok := hRev.Find("rev-time-bars")
		if !ok || !strings.Contains(revNode.Value(), "2 points") {
			t.Fatalf("reversed time bars summary = ok:%v val:%q", ok, revNode.Value())
		}
		mustVerifyIncremental(t, hRev)
	})
}
