package main

import (
	"fmt"
	"math"
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/ui"
)

// chartsPage shows the ready-made charts of package chart and a log
// histogram built from its layers (time buckets, brushing).
type chartsPage struct {
	ts       []time.Time
	p50, p99 []float64
	qps      []float64
	starts   []time.Time
	ends     []time.Time
	counts   []float64
	from, to time.Time // the histogram's domain
	status   string
	cpu      []float64
}

func newChartsPage() *chartsPage {
	p := &chartsPage{status: "Drag across the histogram to select a time range."}
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	for i := range 180 {
		x := float64(i)
		p.ts = append(p.ts, t0.Add(time.Duration(i)*time.Minute))
		p.p50 = append(p.p50, 40+12*math.Sin(x/14)+5*math.Sin(x/3.1))
		p.p99 = append(p.p99, 110+30*math.Sin(x/17+1)+12*math.Sin(x/4.3))
		p.qps = append(p.qps, 800+300*math.Sin(x/25)+90*math.Sin(x/5.7))
	}
	for i := 95; i < 102; i++ {
		p.p50[i] = math.NaN() // a gap in the data
	}
	p.from, p.to = t0, t0.Add(3*time.Hour)
	for i := range 36 {
		s := t0.Add(time.Duration(i) * 5 * time.Minute)
		p.starts = append(p.starts, s)
		p.ends = append(p.ends, s.Add(5*time.Minute))
		p.counts = append(p.counts, math.Round(120+80*math.Sin(float64(i)/5)+40*math.Sin(float64(i)*1.7)))
	}
	for i := range 60 {
		p.cpu = append(p.cpu, 35+20*math.Sin(float64(i)/6)+8*math.Sin(float64(i)*0.9))
	}
	return p
}

func (p *chartsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(10).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).Child(children...)
	}
	mid := p.from.Add(p.to.Sub(p.from) / 2)
	hist := chart.XY("histogram").Title("Log histogram (5-minute buckets)").
		XTime(p.starts).XTimeDomain(p.from, p.to).YFromZero().Height(150).
		Layers(
			chart.Grid().Y(),
			chart.AxisLeft().Ticks(3),
			chart.AxisBottom().TickTimes(p.from, mid, p.to).Rule(),
			chart.Bars(chart.S("logs", p.counts)).Until(p.ends),
			chart.Highlight(),
			chart.Tooltip(),
			chart.Brush(),
		).
		OnClick(func(cx *ui.Cx, h chart.Hover) {
			p.status = fmt.Sprintf("Clicked bucket %s: %.0f logs", h.Label, h.Values[0].Value)
		}).
		OnBrush(func(cx *ui.Cx, r chart.Range) {
			p.status = fmt.Sprintf("Selected %s – %s", r.FromTime().Format("15:04:05"), r.ToTime().Format("15:04:05"))
		})
	return ui.Div().ID("charts").Column().Gap(16).
		Child(card(chart.Line("latency", chart.S("p50", p.p50), chart.S("p99", p.p99)).
			Title("Latency (ms)").XTime(p.ts).Curve(chart.Monotone).YFromZero().Legend(chart.Bottom).
			Add(chart.Draw(func(pt *ui.Painter, s chart.Scales) { // an SLO line drawn with the same scales
				y := s.Y(150)
				pt.StrokeLine(s.Left(), y, s.Right(), y, ui.Stroke{Dash: []float32{4, 4}}, th.Danger)
			})))).
		Child(card(chart.Area("qps", chart.S("qps", p.qps)).Title("Requests per second").XTime(p.ts).Gradient())).
		Child(ui.Div().Row().Gap(16).
			Child(card(chart.Bar("status", chart.S("requests", []float64{930, 120, 48, 12, 3})).
				Title("Status codes").XCategories([]string{"200", "301", "404", "500", "503"})).Grow(1).Basis(0)).
			Child(card(chart.Pie("share", chart.Slice("200", 930), chart.Slice("301", 120), chart.Slice("404", 48),
				chart.Slice("500", 12)).Title("Share").Donut(0.6).PadAngle(0.02)).Grow(1).Basis(0))).
		Child(card(hist, ui.Text(p.status).ID("selection").TextColor(th.TextMuted))).
		Child(card(ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Text("CPU").Width(48)).
			Child(ui.Div().Width(220).Child(chart.Sparkline("cpu", p.cpu).Area())).
			Child(ui.Text(fmt.Sprintf("%.0f%%", p.cpu[len(p.cpu)-1])).TextColor(th.TextMuted))))
}
