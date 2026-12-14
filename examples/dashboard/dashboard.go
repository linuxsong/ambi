package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/ui"
)

var (
	// ResetZoom shows the whole hour again.
	ResetZoom = ui.NewAction("dash.reset", ui.Interact)
	// FilterStatus shows only one status class ("2xx" to "5xx"; "" clears).
	FilterStatus = ui.NewActionOf[string]("dash.filter", ui.Interact)
)

// classColors are the pie colors of classes.
var classColors = []ui.Color{ui.RGB(0x2e9e5b), ui.RGB(0x3b7dd8), ui.RGB(0xe0a030), ui.RGB(0xd64545)}

// Dashboard is a service monitoring dashboard: KPI cards, request rate,
// latency, status codes, errors by endpoint and log volume. Brushing a time
// chart zooms every time chart; clicking a status slice filters by class.
type Dashboard struct {
	m      *Metrics
	lo, hi int    // zoomed minutes, inclusive
	filter string // status class, "" for all
}

// NewDashboard returns a dashboard of m showing the whole hour.
func NewDashboard(m *Metrics) *Dashboard {
	return &Dashboard{m: m, hi: len(m.Times) - 1}
}

// Zoomed reports whether the dashboard shows less than the whole hour.
func (d *Dashboard) Zoomed() bool { return d.lo > 0 || d.hi < len(d.m.Times)-1 }

// Range returns the first and last minute shown.
func (d *Dashboard) Range() (from, to time.Time) { return d.m.Times[d.lo], d.m.Times[d.hi] }

// zoom shows the minutes between from and to (at least two).
func (d *Dashboard) zoom(from, to time.Time) {
	lo, hi := d.m.Index(from), d.m.Index(to)
	if hi == lo {
		if hi < len(d.m.Times)-1 {
			hi++
		} else {
			lo--
		}
	}
	d.lo, d.hi = lo, hi
}

func (d *Dashboard) brush(cx *ui.Cx, r chart.Range) { d.zoom(r.FromTime(), r.ToTime()) }

func (d *Dashboard) toggleFilter(cx *ui.Cx, h chart.Hover) {
	if d.filter == h.Label {
		d.filter = ""
	} else {
		d.filter = h.Label
	}
}

// class returns the filtered class index, or -1.
func (d *Dashboard) class() int { return slices.Index(classes, d.filter) }

// title adds the filter state to a chart title. split tells whether the
// chart's data is split by status class.
func (d *Dashboard) title(s string, split bool) string {
	switch {
	case d.filter == "":
		return s
	case split:
		return s + " - " + d.filter + " only"
	default:
		return s + " - all statuses (filter " + d.filter + " n/a)"
	}
}

func (d *Dashboard) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	root := ui.Div().ID("dash").Column().Gap(12).Padding(16).Background(th.Background).OverflowYScroll().
		On(ResetZoom.Handle(func(cx *ui.Cx) error {
			d.lo, d.hi = 0, len(d.m.Times)-1
			return nil
		})).
		On(FilterStatus.Handle(func(cx *ui.Cx, class string) error {
			if class != "" && !slices.Contains(classes, class) {
				return fmt.Errorf("%w: unknown status class %q (want one of %s)", ui.ErrInvalidInput, class, strings.Join(classes, ", "))
			}
			d.filter = class
			return nil
		})).
		On(CopyErrors.Handle(d.copyErrors))
	root.Child(d.header(cx)).
		Child(d.kpis(cx)).
		Child(ui.Div().Row().Gap(12).
			Child(panel(th).Flex1().Grow(2).Child(d.qpsChart(cx))).
			Child(panel(th).Flex1().Child(d.statusChart(cx)))).
		Child(ui.Div().Row().Gap(12).
			Child(panel(th).Flex1().Grow(2).Child(d.latencyChart(cx))).
			Child(panel(th).Flex1().Child(d.endpointChart(cx)).
				Child(ui.Button("copy-errors", "Copy as image").AlignSelf(ui.End).Action(CopyErrors)))).
		Child(panel(th).Child(d.logChart(cx)))
	return root
}

func panel(th *ui.Theme) *ui.DivElement {
	return ui.Div().Column().Padding(12).Background(th.Surface).Border(1, th.Border).Radius(10)
}

func (d *Dashboard) header(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	from, to := d.Range()
	span := fmt.Sprintf("%s - %s (%d min)", from.Format("15:04"), to.Format("15:04"), d.hi-d.lo+1)
	if !d.Zoomed() {
		span = "Last hour, " + span
	}
	h := ui.Div().ID("header").Row().Gap(12).AlignItems(ui.Center).
		Child(ui.Text("checkout-api").TextRole(ui.TextRoleTitle)).
		Child(ui.Text(span).ID("range").TextColor(th.TextMuted)).
		Child(ui.Spacer())
	if d.filter != "" {
		h.Child(ui.Button("clear-filter", "Status "+d.filter).Icon(ui.IconClose).Action(FilterStatus.With("")))
	}
	return h.Child(ui.Button("reset", "Reset zoom").Disabled(!d.Zoomed()).Action(ResetZoom))
}

// kpis returns the four metric cards, computed over the zoomed range.
func (d *Dashboard) kpis(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	lo, hi := d.lo, d.hi+1
	qps := d.m.TotalQPS(d.class())[lo:hi]
	p99 := d.m.P99[lo:hi]
	errs := d.m.ErrorRate()[lo:hi]
	logs := d.m.Logs[lo:hi]
	row := ui.Div().ID("kpis").Row().Gap(12)
	card := func(id, label, value string, values []float64, c ui.Color) {
		row.Child(panel(th).ID(id).Flex1().Gap(4).
			Child(ui.Text(label).TextColor(th.TextMuted).TextRole(ui.TextRoleCaption)).
			Child(ui.Text(value).ID("value").TextRole(ui.TextRoleTitleLarge)).
			Child(ui.Div().WidthFull().Child(chart.Sparkline("spark", values).Label(label).Area().Colors(c).Height(32))))
	}
	qpsLabel := "Requests/s"
	if d.filter != "" {
		qpsLabel += " (" + d.filter + ")"
	}
	card("qps", qpsLabel, compact(mean(qps)), qps, th.Accent)
	card("p99", "p99 latency", fmt.Sprintf("%.0f ms", mean(p99)), p99, classColors[2])
	card("errors", "Error rate", fmt.Sprintf("%.2f%%", mean(errs)), errs, th.Danger)
	card("logs", "Log lines", compact(sum(logs)), logs, classColors[1])
	return row
}

// The time charts get the whole hour and zoom with XTimeDomain: the Y
// range, hover and summary follow the zoomed range.

func (d *Dashboard) qpsChart(cx *ui.Cx) ui.Element {
	from, to := d.Range()
	color := cx.Theme().Accent
	if c := d.class(); c >= 0 {
		color = classColors[c]
	}
	return chart.Area("qps", chart.S("req/s", d.m.TotalQPS(d.class())).Color(color)).
		Title(d.title("Requests/s (drag to zoom)", true)).XTime(d.m.Times).XTimeDomain(from, to).
		Curve(chart.Monotone).Gradient().FillOpacity(0.45).YFromZero().Height(220).
		YFormat(compact).OnBrush(d.brush)
}

func (d *Dashboard) latencyChart(cx *ui.Cx) ui.Element {
	from, to := d.Range()
	return chart.Line("latency", chart.S("p50", d.m.P50), chart.S("p95", d.m.P95), chart.S("p99", d.m.P99).Color(cx.Theme().Danger)).
		Title(d.title("Latency", false)).XTime(d.m.Times).XTimeDomain(from, to).Curve(chart.Monotone).YFromZero().
		Legend(chart.Bottom).YFormat(func(v float64) string { return fmt.Sprintf("%.0f ms", v) }).Height(240)
}

func (d *Dashboard) statusChart(cx *ui.Cx) ui.Element {
	var slices []*chart.PieSlice
	for c, name := range classes {
		col := classColors[c]
		if d.filter != "" && d.filter != name {
			col = col.WithAlpha(0.3)
		}
		slices = append(slices, chart.Slice(name, sum(d.m.QPS[c][d.lo:d.hi+1])*60).Color(col))
	}
	title := "Status codes (click to filter)"
	if d.filter != "" {
		title = "Status codes - " + d.filter + " selected"
	}
	return chart.Pie("status", slices...).Title(title).Donut(0.6).PadAngle(0.02).Height(220).OnClick(d.toggleFilter)
}

func (d *Dashboard) endpointChart(cx *ui.Cx) ui.Element {
	return chart.Bar("endpoints", chart.S("errors", d.endpointErrors()).Color(cx.Theme().Danger)).
		Title(d.title("Errors by endpoint", true)).XCategories(endpoints).YFromZero().
		YFormat(compact).Height(240)
}

// endpointErrors returns the 4xx and 5xx responses of each endpoint in the
// zoomed range, of the filtered class only.
func (d *Dashboard) endpointErrors() []float64 {
	counts := make([]float64, len(endpoints))
	for e := range endpoints {
		for c, name := range []string{"4xx", "5xx"} {
			if d.filter == "" || d.filter == name {
				counts[e] += sum(d.m.Errors[e][c][d.lo : d.hi+1])
			}
		}
	}
	return counts
}

// logChart is the log volume histogram composed from layers: time buckets
// (re-bucketed for the zoomed range), a dashed threshold line, a tooltip
// with an extra line and brushing.
func (d *Dashboard) logChart(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	n := d.hi - d.lo + 1
	size := max(1, (n+29)/30) // minutes per bucket: at most 30 buckets
	var starts, ends []time.Time
	var rates []float64
	for i := d.lo; i <= d.hi; i += size {
		j := min(i+size, d.hi+1)
		starts = append(starts, d.m.Times[i])
		ends = append(ends, d.m.Times[j-1].Add(time.Minute))
		rates = append(rates, math.Round(sum(d.m.Logs[i:j])/float64(j-i)))
	}
	threshold := chart.Draw(func(p *ui.Painter, s chart.Scales) {
		y := s.Y(logThreshold)
		p.StrokeLine(s.Left(), y, s.Right(), y, ui.Stroke{Width: 1.5, Dash: []float32{6, 4}}, th.Danger)
		p.DrawText(s.Right()-4, y-3, "alert 1k/min", ui.TextStyle{Size: 11, Color: th.Danger, Align: ui.End, Baseline: ui.BaselineBottom})
	})
	// The default title and row, plus a warning above the threshold.
	tooltip := chart.Tooltip().TimeFormat(func(t time.Time) string { return t.Format("15:04") }).Content(func(cx *ui.Cx, h chart.Hover) ui.Element {
		body := ui.Div().Column().Gap(6).Child(chart.DefaultTooltip(cx, h))
		if rates[h.Index] >= logThreshold {
			body.Child(ui.Text("above alert threshold").TextColor(cx.Theme().Danger))
		}
		return body
	})
	return chart.XY("logs").Title(d.title(fmt.Sprintf("Log volume, lines/min per %d-min bucket (drag to zoom)", size), false)).
		XTime(starts).XTimeDomain(starts[0], ends[len(ends)-1]).Height(180).
		YInclude(logThreshold*1.2). // the threshold line and its label stay visible
		YFormat(compact).
		Layers(
			chart.Grid().Y(),
			chart.AxisLeft().Ticks(3),
			chart.AxisBottom().Rule(),
			chart.Bars(chart.S("lines/min", rates).Color(classColors[1])).Until(ends),
			threshold,
			chart.Highlight(),
			tooltip,
			chart.Brush(),
		).
		OnBrush(d.brush)
}

func sum(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s
}

func mean(v []float64) float64 { return sum(v) / float64(len(v)) }

// compact formats 1234 as 1.2k and 12345678 as 12.3M.
func compact(v float64) string {
	switch a := math.Abs(v); {
	case a >= 1e6:
		return trimZero(fmt.Sprintf("%.1f", v/1e6)) + "M"
	case a >= 1e3:
		return trimZero(fmt.Sprintf("%.1f", v/1e3)) + "k"
	default:
		return trimZero(fmt.Sprintf("%.1f", v))
	}
}

func trimZero(s string) string { return strings.TrimSuffix(s, ".0") }
