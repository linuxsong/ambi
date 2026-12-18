package chart

import (
	"fmt"
	"runtime"
	"slices"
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

func makeDashGrid(rows, cols, pts int, phase float64, gradient bool) ui.Element {
	return makeDashGridSized(rows, cols, pts, phase, gradient, 220)
}

func makeDashGridSized(rows, cols, pts int, phase float64, gradient bool, chartH float32) ui.Element {
	ts := times(t0, time.Second, pts)
	grid := ui.Div().Column().Gap(8).WidthFull().Shrink(0)
	for r := range rows {
		row := ui.Div().Row().Gap(8).WidthFull().Shrink(0)
		for c := range cols {
			idx := r*cols + c
			p := phase + float64(idx)*0.4
			s := []*Series{
				S("a", wave(pts, p)),
				S("b", wave(pts, p+1)),
				S("c", wave(pts, p+2)),
			}
			var ch *XYChart
			if pts < 48 {
				ch = Line(fmt.Sprintf("c%d", idx), s...).XTime(ts)
			} else if gradient && idx%2 == 0 {
				ch = Area(fmt.Sprintf("c%d", idx), s...).XTime(ts).Gradient()
			} else {
				ch = Area(fmt.Sprintf("c%d", idx), s...).XTime(ts)
			}
			row.Child(ui.Div().Grow(1).MinWidth(0).Child(ch.Height(chartH)))
		}
		grid.Child(row)
	}
	return grid
}

// BenchmarkChartPathScroll measures scroll-frame CPU and allocations across a
// nine-chart dashboard, subpixel step sizes, fractional initial phase,
// partial viewport clipping, per-frame data replacement, short paths, and an
// unsealed Canvas control.
func BenchmarkChartPathScroll(b *testing.B) {
	dashHost := func(b *testing.B, scale float32, pts int, initScroll float32) *ui.Headless {
		b.Helper()
		v := &host{mk: func() ui.Element {
			// Keep all 3x3 charts completely inside the 800 px viewport when
			// scrollY stays in [16, 48] so steady-state tests measure full visibility.
			return ui.Div().ID("scroll").Column().Width(1160).Height(800).OverflowYScroll().
				Child(ui.Div().Height(56).Shrink(0)).
				Child(makeDashGrid(3, 3, pts, 0, true)).
				Child(ui.Div().Height(260).Shrink(0))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1200, Height: 840, Scale: scale})
		b.Cleanup(w.Close)
		if initScroll != 0 {
			if err := w.Scroll("root/scroll", initScroll); err != nil {
				b.Fatal(err)
			}
		}
		return w
	}

	runOscillate := func(b *testing.B, scale float32, pts int, initScroll, step float32) {
		b.Helper()
		w := dashHost(b, scale, pts, initScroll)
		// Warm up both positive and negative directions cleanly inside [16, 48].
		_ = w.Scroll("root/scroll", step)
		_ = w.Scroll("root/scroll", -step)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			dy := step
			if i&1 == 1 {
				dy = -step
			}
			if err := w.Scroll("root/scroll", dy); err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("Dashboard/Scale=2/Step=2", func(b *testing.B) { runOscillate(b, 2, 1000, 32, 2) })
	b.Run("Dashboard/Scale=1/Step=2", func(b *testing.B) { runOscillate(b, 1, 1000, 32, 2) })
	b.Run("Dashboard/Scale=1.25/Step=2", func(b *testing.B) { runOscillate(b, 1.25, 1000, 32, 2) })
	b.Run("Subpixel/Scale=2/Step=0.5", func(b *testing.B) { runOscillate(b, 2, 1000, 32, 0.5) })
	b.Run("Subpixel/Scale=2/Step=0.25", func(b *testing.B) { runOscillate(b, 2, 1000, 32, 0.25) })
	b.Run("Subpixel/Scale=2/Step=0.125", func(b *testing.B) { runOscillate(b, 2, 1000, 32, 0.125) })
	b.Run("FracInitialPhase/Scale=2/Step=2", func(b *testing.B) { runOscillate(b, 2, 1000, 32.125, 2) })
	b.Run("Short24Pts/Scale=2/Step=2", func(b *testing.B) { runOscillate(b, 2, 24, 32, 2) })

	b.Run("PartialExpose/Scale=2/Step=12", func(b *testing.B) {
		v := &host{mk: func() ui.Element {
			return ui.Div().ID("scroll").Column().Width(1160).Height(520).OverflowYScroll().
				Child(makeDashGrid(3, 3, 1000, 0, true)).
				Child(ui.Div().Height(260).Shrink(0))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1200, Height: 560, Scale: 2})
		b.Cleanup(w.Close)
		_ = w.Scroll("root/scroll", 120)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			dy := float32(12)
			if i&1 == 1 {
				dy = -12
			}
			if err := w.Scroll("root/scroll", dy); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("NewDataEveryFrame/Scale=2", func(b *testing.B) {
		ts := times(t0, time.Second, 1000)
		phase := 0.0
		v := &host{mk: func() ui.Element {
			s := []*Series{
				S("a", wave(1000, phase)),
				S("b", wave(1000, phase+1)),
				S("c", wave(1000, phase+2)),
			}
			return ui.Div().ID("scroll").Column().Width(1160).Height(420).OverflowYScroll().
				Child(Area("fresh", s...).XTime(ts).Gradient().Height(360)).
				Child(ui.Div().Height(200).Shrink(0))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1200, Height: 460, Scale: 2})
		b.Cleanup(w.Close)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			phase += 0.01
			w.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		}
	})

	b.Run("OrdinaryCanvas/Scale=2/Step=2", func(b *testing.B) {
		paths := make([]*ui.Path, 27)
		for idx := range paths {
			p := ui.NewPath()
			vals := wave(1000, float64(idx)*0.4)
			for i, val := range vals {
				x := float32(i) * 350 / 999
				y := 20 + float32(val)*1.6
				if i == 0 {
					p.MoveTo(x, y)
				} else {
					p.LineTo(x, y)
				}
			}
			paths[idx] = p
		}
		v := &host{mk: func() ui.Element {
			grid := ui.Div().Column().Gap(8).WidthFull().Shrink(0)
			for r := range 3 {
				row := ui.Div().Row().Gap(8).WidthFull().Shrink(0)
				for c := range 3 {
					idx := r*3 + c
					row.Child(ui.Div().Grow(1).MinWidth(0).Child(ui.Canvas(func(p *ui.Painter) {
						for s := range 3 {
							p.StrokePath(paths[idx*3+s], ui.Stroke{Width: 2, Cap: ui.CapRound, Join: ui.JoinRound}, ui.RGB(0x2563eb))
						}
					}).WidthFull().Height(220)))
				}
				grid.Child(row)
			}
			return ui.Div().ID("scroll").Column().Width(1160).Height(800).OverflowYScroll().
				Child(ui.Div().Height(56).Shrink(0)).
				Child(grid).
				Child(ui.Div().Height(260).Shrink(0))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1200, Height: 840, Scale: 2})
		b.Cleanup(w.Close)
		_ = w.Scroll("root/scroll", 32)
		_ = w.Scroll("root/scroll", 2)
		_ = w.Scroll("root/scroll", -2)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			dy := float32(2)
			if i&1 == 1 {
				dy = -2
			}
			if err := w.Scroll("root/scroll", dy); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkChartNineGridColdScroll measures initial render and 32-step cold-tile
// unidirectional downward scroll across the 3x3 2,016-point 27-series Monotone
// dashboard (fresh Headless window per iteration, screenshots excluded from timing).
func BenchmarkChartNineGridColdScroll(b *testing.B) {
	newWin := func() *ui.Headless {
		v := &bareChartHost{mk: makeDenseMonotoneRoot2016}
		return ui.NewHeadless(v, ui.HeadlessOptions{Width: denseGridWinW, Height: denseGridWinH, Scale: denseGridScale})
	}
	b.Run("FirstDraw", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		b.StopTimer()
		for range b.N {
			b.StartTimer()
			w := newWin()
			b.StopTimer()
			w.Close()
		}
	})
	b.Run("Scroll32", func(b *testing.B) {
		b.ReportAllocs()
		var maxStepTotal float64
		b.ResetTimer()
		b.StopTimer()
		for range b.N {
			w := newWin()
			var maxStep time.Duration
			b.StartTimer()
			for range denseGridScrollCnt {
				tStep := time.Now()
				if err := w.Scroll("root/scroll", denseGridScrollStep); err != nil {
					b.Fatal(err)
				}
				if dt := time.Since(tStep); dt > maxStep {
					maxStep = dt
				}
			}
			b.StopTimer()
			maxStepTotal += float64(maxStep.Nanoseconds())
			w.Close()
		}
		b.ReportMetric(maxStepTotal/float64(b.N), "slowest-step-ns/op")
	})
}

const (
	densePartialWinW       = 1440
	densePartialWinH       = 820
	densePartialRows       = 5
	densePartialCols       = 3
	densePartialCardH      = 340
	densePartialGap        = 12
	densePartialInitScroll = 140
	densePartialSteps      = 16
)

func densePartialValues(pts, panel, series int, saw bool) []float64 {
	vals := make([]float64, pts)
	mod := 9
	switch series % 3 {
	case 1:
		mod = 5
	case 2:
		mod = 7
	}
	for i := range pts {
		k := i + 17*panel + 79*series
		if saw {
			if k%997 == 0 {
				vals[i] = 1200
			} else {
				vals[i] = float64(k % mod)
			}
			continue
		}
		if k%997 == 0 {
			vals[i] = float64(120 + k%41)
		} else if k%499 == 0 {
			vals[i] = float64(8 + k%13)
		}
	}
	return vals
}

func makeDensePartialRoot(pts int, saw bool) ui.Element {
	ts := times(time.UnixMilli(1750000000000).UTC(), 5*time.Minute, pts)
	grid := ui.Div().Column().Gap(densePartialGap).Width(densePartialWinW).Shrink(0)
	for row := range densePartialRows {
		lineRow := ui.Div().Row().Gap(densePartialGap).Width(densePartialWinW).Height(densePartialCardH).Shrink(0)
		for col := range densePartialCols {
			p := row*densePartialCols + col
			var series [3]*Series
			for s := range 3 {
				series[s] = S(fmt.Sprintf("s%d", s), densePartialValues(pts, p, s, saw))
			}
			ch := XY(fmt.Sprintf("p%d", p)).
				XTime(ts).XTimeFormat(formatDenseMonotoneUTCTick).Curve(Monotone).YFromZero().FillHeight().
				Layers(
					Grid().Y(),
					AxisLeft(),
					AxisBottom().TimeFormat(formatDenseMonotoneUTCTick).Rule(),
					Areas(series[0], series[1], series[2]).Gradient(),
					Lines(series[0], series[1], series[2]),
				)
			card := ui.Div().ID(fmt.Sprintf("card%d", p)).
				Column().Grow(1).MinWidth(0).Height(densePartialCardH).
				Radius(6).OverflowHidden().Padding(8).
				Child(ch)
			lineRow.Child(card)
		}
		grid.Child(lineRow)
	}
	return ui.Div().Column().Width(densePartialWinW).Height(densePartialWinH).
		Child(ui.Div().ID("scroll").Column().Width(densePartialWinW).Height(densePartialWinH).OverflowYScroll().
			Child(grid))
}

func reportDensePartialMetrics(b *testing.B, stepDurs []time.Duration, totalRasters, totalSteps int, liveHeapBytes uint64) {
	b.Helper()
	if len(stepDurs) == 0 || totalSteps == 0 {
		return
	}
	slices.Sort(stepDurs)
	p50 := stepDurs[(50*(len(stepDurs)-1)+50)/100]
	p95 := stepDurs[(95*(len(stepDurs)-1)+50)/100]
	maxDur := stepDurs[len(stepDurs)-1]
	b.ReportMetric(float64(p50.Nanoseconds()), "p50-step-ns/op")
	b.ReportMetric(float64(p95.Nanoseconds()), "p95-step-ns/op")
	b.ReportMetric(float64(maxDur.Nanoseconds()), "max-step-ns/op")
	b.ReportMetric(float64(totalRasters)/float64(totalSteps), "rasters/step")
	b.ReportMetric(float64(liveHeapBytes), "live-heap-bytes")
}

// BenchmarkChartDensePartialScroll measures dense multi-panel gradient area
// scrolling (9 visible panels x 3 Monotone curves inside Radius(6).OverflowHidden()
// cards, with persistent top- and bottom-row partial clipping) across 2,016 and
// 10,080 points, 1x and 2x scale, sparse spikes and high-frequency sawtooth data,
// and oscillating (+-12 px) vs unidirectional downward (4 px x 16 steps) scrolls.
func BenchmarkChartDensePartialScroll(b *testing.B) {
	for _, pts := range []int{2016, 10080} {
		for _, scale := range []float32{1, 2} {
			for _, saw := range []bool{false, true} {
				dataKind := "Sparse"
				if saw {
					dataKind = "Saw"
				}
				newWin := func() *ui.Headless {
					v := &bareChartHost{mk: func() ui.Element { return makeDensePartialRoot(pts, saw) }}
					return ui.NewHeadless(v, ui.HeadlessOptions{Width: densePartialWinW, Height: densePartialWinH, Scale: scale})
				}
				prefix := fmt.Sprintf("Pts=%d/Scale=%g/Data=%s", pts, scale, dataKind)

				b.Run(prefix+"/Oscillate", func(b *testing.B) {
					w := newWin()
					defer w.Close()
					if err := w.Scroll("root/scroll", densePartialInitScroll); err != nil {
						b.Fatal(err)
					}
					if err := w.Scroll("root/scroll", 12); err != nil {
						b.Fatal(err)
					}
					if err := w.Scroll("root/scroll", -12); err != nil {
						b.Fatal(err)
					}
					stepDurs := make([]time.Duration, 0, b.N*densePartialSteps)
					totalRasters := 0
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						r0 := w.PathRasterizations()
						for s := range densePartialSteps {
							dy := float32(12)
							if s&1 == 1 {
								dy = -12
							}
							tStep := time.Now()
							if err := w.Scroll("root/scroll", dy); err != nil {
								b.Fatal(err)
							}
							stepDurs = append(stepDurs, time.Since(tStep))
						}
						totalRasters += w.PathRasterizations() - r0
					}
					b.StopTimer()
					runtime.GC()
					var ms runtime.MemStats
					runtime.ReadMemStats(&ms)
					reportDensePartialMetrics(b, stepDurs, totalRasters, b.N*densePartialSteps, ms.HeapAlloc)
				})

				b.Run(prefix+"/Down16", func(b *testing.B) {
					stepDurs := make([]time.Duration, 0, b.N*densePartialSteps)
					totalRasters := 0
					var liveHeapBytes uint64
					b.ReportAllocs()
					b.ResetTimer()
					b.StopTimer()
					for i := range b.N {
						w := newWin()
						if err := w.Scroll("root/scroll", densePartialInitScroll); err != nil {
							b.Fatal(err)
						}
						r0 := w.PathRasterizations()
						b.StartTimer()
						for range densePartialSteps {
							tStep := time.Now()
							if err := w.Scroll("root/scroll", 4); err != nil {
								b.Fatal(err)
							}
							stepDurs = append(stepDurs, time.Since(tStep))
						}
						b.StopTimer()
						totalRasters += w.PathRasterizations() - r0
						if i == b.N-1 {
							runtime.GC()
							var ms runtime.MemStats
							runtime.ReadMemStats(&ms)
							liveHeapBytes = ms.HeapAlloc
						}
						w.Close()
					}
					reportDensePartialMetrics(b, stepDurs, totalRasters, b.N*densePartialSteps, liveHeapBytes)
				})
			}
		}
	}
}
