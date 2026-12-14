package chart

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// benchChart is a 1000-point, three-series time chart in a Retina window.
func benchChart(b *testing.B, area bool, phase *float64) (*ui.Headless, **XYChart) {
	ts := times(t0, time.Second, 1000)
	var c *XYChart
	mk := func() ui.Element {
		s := []*Series{S("a", wave(1000, *phase)), S("b", wave(1000, *phase+1)), S("c", wave(1000, *phase+2))}
		if area {
			c = Area("bench", s...).XTime(ts).Gradient().Legend(Bottom)
		} else {
			c = Line("bench", s...).XTime(ts).Legend(Bottom)
		}
		return c.Height(400)
	}
	v := &host{mk: mk}
	w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1240, Height: 480, Scale: 2})
	b.Cleanup(w.Close)
	return w, &c
}

func benchHover(b *testing.B, area bool) {
	phase := 0.0
	w, c := benchChart(b, area, &phase)
	n := w.Find("root/bench/plot")
	x0, y := n.Bounds[0]+80, n.Bounds[1]+100
	before := w.PathRasterizations()
	b.ResetTimer()
	for i := range b.N {
		w.HoverAt(x0+float32(i%900), y)
	}
	b.StopTimer()
	if !(*c).view.hovering {
		b.Fatal("not hovering")
	}
	if got := w.PathRasterizations(); got != before {
		b.Fatalf("hover rasterized %d paths", got-before)
	}
}

// BenchmarkHoverLine is one hover frame of a line chart: the pointer
// event, the chart's view rendering, layout, painting and semantics.
func BenchmarkHoverLine(b *testing.B) { benchHover(b, false) }

// BenchmarkHoverArea is the same for an area chart with gradient fills.
func BenchmarkHoverArea(b *testing.B) { benchHover(b, true) }

func benchFirstDraw(b *testing.B, area bool) {
	phase := 0.0
	w, _ := benchChart(b, area, &phase)
	b.ResetTimer()
	for range b.N {
		phase += 0.01 // new data: every path is new
		w.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
	}
}

// BenchmarkFirstDrawLine is a frame showing new data: building the chart,
// laying it out and rasterizing its three 1000-point lines.
func BenchmarkFirstDrawLine(b *testing.B) { benchFirstDraw(b, false) }

// BenchmarkFirstDrawArea also fills three gradient areas.
func BenchmarkFirstDrawArea(b *testing.B) { benchFirstDraw(b, true) }

// BenchmarkXYChartSummary measures building the default summary of a
// 10,000-point, three-series time chart (ADR-081 §6).
func BenchmarkXYChartSummary(b *testing.B) {
	const n = 10000
	ts := times(t0, time.Second, n)
	c := Line("summary",
		S("p50", wave(n, 0)),
		S("p95", wave(n, 1)),
		S("p99", wave(n, 2)),
	).XTime(ts)
	m, err := c.resolve(ui.LightTheme())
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

func TestChartPointColorZeroAllocs(t *testing.T) {
	// Measure Painter repaint allocations without incremental shadow-scene cloning.
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	measure := func(n int, bars bool) float64 {
		vals := make([]float64, n)
		for i := range n {
			vals[i] = float64(i%10 + 1)
		}
		xy := XY("pts")
		if bars {
			cats := make([]string, n)
			for i := range n {
				cats[i] = "c"
			}
			xy = xy.Add(Bars(S("a", vals))).XCategories(cats)
		} else {
			xy = xy.Add(Points(S("a", vals)))
		}
		m, err := xy.resolve(ui.LightTheme())
		if err != nil {
			t.Fatal(err)
		}
		var plt *plot
		var tick ui.Value[int]
		v := &host{mk: func() ui.Element {
			return ui.Canvas(func(p *ui.Painter) {
				_ = tick.Get(p)
				s := painterSurface{p}
				if plt == nil {
					plt = m.layout(s, 400, 200)
				}
				m.draw(s, plt, drawState{index: -1})
			}).Width(400).Height(200)
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 400, Height: 200, Scale: 2})
		defer w.Close()
		step := 1
		for range 5 {
			step++
			w.Run(func(*ui.App) { tick.Set(step) })
		}
		return testing.AllocsPerRun(20, func() {
			step++
			w.Run(func(*ui.App) { tick.Set(step) })
		})
	}
	for _, bars := range []bool{false, true} {
		kind := "points"
		if bars {
			kind = "bars"
		}
		// ui allocates a fresh scene.Scene per frame, so sc.Quads grows O(log N)
		// (~10 slice doublings for 1000 items vs ~0 for 1 item). Bound <= 20
		// isolates O(log N) scene growth and fails if O(N) Color->Brush boxing returns.
		a1 := measure(1, bars)
		a1000 := measure(1000, bars)
		t.Logf("chart %s repaint allocs: 1=%.1f, 1000=%.1f", kind, a1, a1000)
		if a1000-a1 > 20 {
			t.Fatalf("%s per-item Color boxing allocation regression: 1=%.1f, 1000=%.1f", kind, a1, a1000)
		}
	}
}
