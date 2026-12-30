package chart_test

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestXYPaintRecomputesOnUnrelatedDirtyFrame(t *testing.T) {
	tick := core.NewState(0)
	paintCalls := 0
	var lastLeft, lastRight float32

	vals := []float64{10, 40, 25, 60}
	chartEl := chart.Line(chart.S("s", vals)).
		ID("chart").
		Height(140).
		Add(chart.Draw(func(_ *core.Painter, sc chart.Scales) {
			paintCalls++
			lastLeft, lastRight = sc.Left(), sc.Right()
		})).Element()

	sibling := core.Func(func(cx *core.Cx) core.Element {
		return core.Text(fmt.Sprintf("sibling=%d", tick.Get(cx))).ID("sibling")
	})

	root := core.Column(sibling, chartEl).Style(core.NewStyle().WidthFull().HeightFull().Build())

	h := newHeadlessVerify(t, root, dev.WithSize(400, 220))
	if paintCalls == 0 {
		t.Fatal("expected initial chart paint")
	}
	firstLeft, firstRight := lastLeft, lastRight
	mustVerifyIncremental(t, h)

	// Dirty an unrelated sibling that causes a full frame paint cycle.
	callsBefore := paintCalls
	h.Run(func(_ *core.App) { tick.Set(1) })
	if paintCalls <= callsBefore {
		t.Fatalf("expected chart paint callback to recompute on dirty frame: before=%d after=%d", callsBefore, paintCalls)
	}
	if lastLeft != firstLeft || lastRight != firstRight {
		t.Fatalf("plot bounds unexpectedly changed on sibling update: (%v,%v) -> (%v,%v)", firstLeft, firstRight, lastLeft, lastRight)
	}
	mustVerifyIncremental(t, h)

	// Resizing updates plot bounds dynamically without stale cached plot geometry.
	h.Resize(560, 220, 1)
	if lastRight <= firstRight {
		t.Fatalf("expected resized plot right edge to grow: before=%v after=%v", firstRight, lastRight)
	}
	mustVerifyIncremental(t, h)
}

func TestXYPlotInvalidatesOnPixelScaleAndTextContext(t *testing.T) {
	t.Run("pixel_scale_change", func(t *testing.T) {
		var observedSX, observedSY float32
		root := chart.Line(chart.S("v", []float64{0, 100, 10000})).
			ID("scale-chart").
			Height(140).
			Add(chart.Draw(func(p *core.Painter, _ chart.Scales) {
				observedSX, observedSY = p.PixelScale()
			})).Element()

		h := newHeadlessVerify(t, root, dev.WithSize(400, 200), dev.WithScale(1))
		if observedSX != 1 || observedSY != 1 {
			t.Fatalf("initial PixelScale = (%v, %v), want (1, 1)", observedSX, observedSY)
		}
		mustVerifyIncremental(t, h)

		h.Resize(400, 200, 2)
		if observedSX != 2 || observedSY != 2 {
			t.Fatalf("updated PixelScale = (%v, %v), want (2, 2)", observedSX, observedSY)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("text_context_and_theme_change", func(t *testing.T) {
		dark := core.NewState(false)
		useMono := core.NewState(false)
		var measuredLeft float32
		var paintCount int

		// Static reused chart element outside core.Func so theme and inherited
		// text-context invalidations are exercised without parent-rebuilt props.
		chartEl := chart.Line(chart.S("metric", []float64{0, 111111})).
			ScopeID("ctx").
			ID("ctx-chart").
			Legend(chart.Bottom).
			Height(140).
			Add(chart.Draw(func(_ *core.Painter, sc chart.Scales) {
				paintCount++
				measuredLeft = sc.Left()
			})).Element()

		root := core.Func(func(cx *core.Cx) core.Element {
			th := core.LightTheme()
			if dark.Get(cx) {
				th = core.DarkTheme()
			}
			wrapStyle := core.NewStyle().WidthFull().HeightFull()
			if useMono.Get(cx) {
				wrapStyle.FontFamily(core.FontFamilies(core.FontMonospace)).FontSize(18)
			} else {
				wrapStyle.FontFamily(core.FontFamilies(core.FontSansSerif)).FontSize(12)
			}
			return core.WithTheme(th,
				core.Column(chartEl).Style(wrapStyle.Build()),
			)
		})

		h := newHeadlessVerify(t, root, dev.WithSize(420, 200))
		if paintCount == 0 || measuredLeft <= 0 {
			t.Fatalf("expected valid initial paint and left margin, count=%d left=%v", paintCount, measuredLeft)
		}
		lightSwatch, err := dev.InspectPath(h, "ctx/ctx-chart/legend/~div[1]")
		if err != nil {
			t.Fatalf("InspectPath light swatch failed: %v", err)
		}
		wantLight := chart.Palette(core.LightTheme())[0].Resolve(core.LightTheme())
		if lightSwatch.Style.Background != wantLight {
			t.Fatalf("initial palette swatch = %+v, want light %+v", lightSwatch.Style.Background, wantLight)
		}
		mustVerifyIncremental(t, h)

		beforeTheme := paintCount
		h.Run(func(_ *core.App) { dark.Set(true) })
		if paintCount <= beforeTheme {
			t.Fatalf("expected repaint on theme change: before=%d after=%d", beforeTheme, paintCount)
		}
		darkSwatch, err := dev.InspectPath(h, "ctx/ctx-chart/legend/~div[1]")
		if err != nil {
			t.Fatalf("InspectPath dark swatch failed: %v", err)
		}
		wantDark := chart.Palette(core.DarkTheme())[0].Resolve(core.DarkTheme())
		if darkSwatch.Style.Background != wantDark || darkSwatch.Style.Background == lightSwatch.Style.Background {
			t.Fatalf("dark theme did not update chart palette swatch: got=%+v want=%+v", darkSwatch.Style.Background, wantDark)
		}
		mustVerifyIncremental(t, h)

		beforeFont := paintCount
		leftBeforeFont := measuredLeft
		h.Run(func(_ *core.App) { useMono.Set(true) })
		if paintCount <= beforeFont {
			t.Fatalf("expected repaint on text context change: before=%d after=%d", beforeFont, paintCount)
		}
		if measuredLeft == leftBeforeFont {
			t.Fatalf("expected Y-axis label margin to change on font family switch: stayed %v", measuredLeft)
		}
		mustVerifyIncremental(t, h)
	})
}

func BenchmarkXYWithAnimatedSibling(b *testing.B) {
	const n = 200
	xs := make([]float64, n)
	y1 := make([]float64, n)
	y2 := make([]float64, n)
	for i := range n {
		xs[i] = float64(i)
		y1[i] = 50 + 30*math.Sin(float64(i)*0.1)
		y2[i] = 40 + 20*math.Cos(float64(i)*0.08)
	}
	s1 := chart.S("p50", y1)
	s2 := chart.S("p99", y2)

	tick := core.NewState(0)
	root := core.Column(
		core.Div().
			Style(core.NewStyle().Width(40).Height(20).Build()).
			Paint(core.PaintBindings{
				Style: func(at core.FrameClock, sb *core.PaintStyleBuilder) {
					v := uint32(tick.Get(at) % 255)
					sb.Background(core.RGB((v << 16) | (v << 8) | v))
				},
			}),
		chart.Area(s1, s2).
			XValues(xs).
			Curve(chart.Monotone).
			Gradient().
			Legend(chart.Bottom).
			Height(200).
			Element(),
	).Style(core.NewStyle().WidthFull().HeightFull().Build())

	h := dev.NewHeadless(root, dev.WithSize(640, 280), dev.WithManualClock())
	defer h.Close()

	// Warm up path rasterization cache before timing steady-state sibling frames.
	h.Run(func(_ *core.App) { tick.Set(1) })
	h.Advance(16 * time.Millisecond)

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		step := i + 2
		h.Run(func(_ *core.App) { tick.Set(step) })
		h.Advance(16 * time.Millisecond)
	}
}
