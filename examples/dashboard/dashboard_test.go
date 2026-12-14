package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/ui"
)

// testMetrics returns the fixed test data: the hour ending 10:00 local time.
func testMetrics() *Metrics {
	return Generate(time.Date(2026, 11, 10, 10, 0, 0, 0, time.Local), 42)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// brush drags across the plot area of chart id, from fraction a to b of its width.
func brush(t *testing.T, w *ui.Headless, id string, a, b float32) {
	t.Helper()
	n := w.Find(id + "/plot")
	if n == nil {
		t.Fatalf("no %s/plot", id)
	}
	x, y, wd, h := n.Bounds[0], n.Bounds[1], n.Bounds[2], n.Bounds[3]
	w.Drag(x+wd*a, y+h/2, x+wd*b, y+h/2)
}

func open(t *testing.T) (*Dashboard, *ui.Headless) {
	t.Helper()
	d := NewDashboard(testMetrics())
	w := ui.NewHeadless(d, ui.HeadlessOptions{Width: 1280, Height: 940})
	t.Cleanup(w.Close)
	w.Run(setup)
	return d, w
}

func value(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil {
		return n.Value
	}
	return "<missing " + id + ">"
}

func label(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil {
		return n.Label
	}
	return "<missing " + id + ">"
}

func noErrors(t *testing.T, w *ui.Headless) {
	t.Helper()
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
}

func TestBrushZoomAndReset(t *testing.T) {
	d, w := open(t)
	if d.Zoomed() || !w.Find("dash/header/reset").Disabled {
		t.Fatal("reset should be disabled before zooming")
	}
	if v := value(w, "dash/latency"); !strings.Contains(v, "60 points; x 11-10 09:00 to 11-10 09:59") {
		t.Fatalf("latency summary = %q", v)
	}

	// Drag across the middle of the request rate chart.
	brush(t, w, "dash/qps", 0.3, 0.6)
	noErrors(t, w)
	if !d.Zoomed() {
		t.Fatal("brushing did not zoom")
	}
	from, to := d.Range()
	n := d.hi - d.lo + 1
	if n < 10 || n > 25 || from.Minute() < 10 || to.Minute() > 45 {
		t.Fatalf("zoomed to %v - %v (%d points)", from, to, n)
	}
	// The time charts zoom with XTimeDomain: their summaries count the
	// points in the zoomed range.
	want := fmt.Sprintf("%d of 60 points; x 11-10 %s to 11-10 %s", n, from.Format("15:04"), to.Format("15:04"))
	for _, id := range []string{"dash/qps", "dash/latency"} {
		if v := value(w, id); !strings.Contains(v, want) {
			t.Fatalf("%s summary = %q, want %q", id, v, want)
		}
	}
	if v := value(w, "dash/kpis/p99/spark"); !strings.Contains(v, fmt.Sprintf("%d points", n)) {
		t.Fatalf("sparkline summary = %q", v)
	}
	if v := value(w, "dash/logs"); !strings.Contains(v, "x 11-10 "+from.Format("15:04")+" ") {
		t.Fatalf("histogram summary = %q", v)
	}
	if l := label(w, "dash/header/range"); l != fmt.Sprintf("%s - %s (%d min)", from.Format("15:04"), to.Format("15:04"), n) {
		t.Fatalf("range label = %q", l)
	}

	// Zoom further in from the histogram.
	brush(t, w, "dash/logs", 0.4, 0.7)
	if d.hi-d.lo+1 >= n {
		t.Fatalf("histogram brush did not zoom in: %d >= %d points", d.hi-d.lo+1, n)
	}

	// Reset with the button, zoom again and reset with the keyboard.
	must(t, w.Click("dash/header/reset"))
	if d.Zoomed() || !strings.Contains(value(w, "dash/latency"), "60 points") {
		t.Fatalf("reset failed: %d-%d", d.lo, d.hi)
	}
	brush(t, w, "dash/qps", 0.3, 0.6)
	if !d.Zoomed() {
		t.Fatal("second brush did not zoom")
	}
	must(t, w.Press("mod-0"))
	if d.Zoomed() {
		t.Fatal("mod-0 did not reset the zoom")
	}

	// A click without dragging does not zoom.
	b := w.Find("dash/qps/plot").Bounds
	w.ClickAt(b[0]+b[2]/2, b[1]+b[3]/2)
	if d.Zoomed() {
		t.Fatal("a click zoomed")
	}
	noErrors(t, w)
}

// pieAt returns the window position of a point in the ring of the status
// chart at angle deg (clockwise from 12 o'clock). The pie is centered in its
// plot area; 80% of the radius is inside the ring for Donut(0.6).
func pieAt(w *ui.Headless, deg float64) (x, y float32) {
	b := w.Find("dash/status/plot").Bounds
	cx, cy := float64(b[0]+b[2]/2), float64(b[1]+b[3]/2)
	r := 0.8 * float64(min(b[2], b[3])) / 2
	a := deg * math.Pi / 180
	return float32(cx + r*math.Sin(a)), float32(cy - r*math.Cos(a))
}

func TestPieClickFilters(t *testing.T) {
	d, w := open(t)
	titles := map[string]string{
		"dash/qps":       "Requests/s (drag to zoom)",
		"dash/endpoints": "Errors by endpoint",
		"dash/latency":   "Latency",
	}
	for id, want := range titles {
		if l := label(w, id); l != want {
			t.Fatalf("%s title = %q", id, l)
		}
	}
	total := value(w, "dash/endpoints")

	// 5xx is the last slice: just left of 12 o'clock.
	w.ClickAt(pieAt(w, 355))
	noErrors(t, w)
	if d.filter != "5xx" {
		t.Fatalf("filter = %q after clicking the 5xx slice", d.filter)
	}
	for id, want := range map[string]string{
		"dash/qps":       "Requests/s (drag to zoom) - 5xx only",
		"dash/endpoints": "Errors by endpoint - 5xx only",
		"dash/latency":   "Latency - all statuses (filter 5xx n/a)",
		"dash/status":    "Status codes - 5xx selected",
	} {
		if l := label(w, id); l != want {
			t.Fatalf("%s title = %q, want %q", id, l, want)
		}
	}
	if v := value(w, "dash/endpoints"); v == total {
		t.Fatal("endpoint errors did not change with the filter")
	}
	if w.Find("dash/header/clear-filter") == nil {
		t.Fatal("no clear-filter button")
	}

	// Clicking the selected slice again clears; 2xx is the big slice.
	w.ClickAt(pieAt(w, 355))
	if d.filter != "" {
		t.Fatalf("filter = %q after clicking 5xx again", d.filter)
	}
	w.ClickAt(pieAt(w, 180))
	if d.filter != "2xx" {
		t.Fatalf("filter = %q after clicking the 2xx slice", d.filter)
	}

	// Keyboard: End highlights the last slice, Enter clicks it.
	w.Focus("dash/status")
	must(t, w.Press("end"))
	if v := value(w, "dash/status"); !strings.HasPrefix(v, "5xx: ") {
		t.Fatalf("highlighted value = %q", v)
	}
	must(t, w.Press("enter"))
	if d.filter != "5xx" {
		t.Fatalf("filter = %q after Enter", d.filter)
	}
	must(t, w.Click("dash/header/clear-filter"))
	if d.filter != "" || label(w, "dash/qps") != titles["dash/qps"] {
		t.Fatalf("clear filter failed: %q", d.filter)
	}
	noErrors(t, w)
}

func TestKeyboardHighlight(t *testing.T) {
	_, w := open(t)
	must(t, w.Press("tab"))
	if w.Focused() != "dash/qps" {
		t.Fatalf("first tab stop = %q", w.Focused())
	}
	must(t, w.Press("tab"))
	must(t, w.Press("tab"))
	if w.Focused() != "dash/latency" {
		t.Fatalf("third tab stop = %q", w.Focused())
	}
	must(t, w.Press("home"))
	must(t, w.Press("right"))
	if v := value(w, "dash/latency"); !strings.HasPrefix(v, "11-10 09:01: p50 ") || !strings.Contains(v, " ms") {
		t.Fatalf("highlighted latency = %q", v)
	}
}

func TestAgentReadsCharts(t *testing.T) {
	d, w := open(t)
	c := w.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}})
	must(t, err)

	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	charts := map[string]string{}
	obs.Tree.Walk(func(n *agent.Node) {
		if n.Role == string(chart.RoleChart) {
			charts[n.ID] = n.Value
		}
	})
	for id, want := range map[string]string{
		"dash/qps":       "1 series (req/s), 60 points",
		"dash/latency":   "3 series (p50, p95, p99), 60 points",
		"dash/status":    "4 slices, total ",
		"dash/endpoints": "1 series (errors), 6 points; x /api/orders to /healthz",
		"dash/logs":      "1 series (lines/min), 30 points",
	} {
		if !strings.HasPrefix(charts[id], want) {
			t.Fatalf("%s summary = %q, want prefix %q", id, charts[id], want)
		}
	}
	if !strings.Contains(charts["dash/latency"], "p99: min 119 ms, max 536 ms") {
		t.Fatalf("latency summary = %q", charts["dash/latency"])
	}

	// Read one point.
	_, err = c.Invoke(agent.InvokeParams{Action: "chart.point", Target: "dash/latency", Arg: json.RawMessage(`42`)})
	must(t, err)
	want := fmt.Sprintf("11-10 09:42: p50 %.0f ms, p95 %.0f ms, p99 %.0f ms", d.m.P50[42], d.m.P95[42], d.m.P99[42])
	if v := value(w, "dash/latency"); v != want {
		t.Fatalf("point value = %q, want %q", v, want)
	}

	// Brush a range by time, filter, then reset.
	from := d.m.Times[40].Format(time.RFC3339)
	to := d.m.Times[45].Format(time.RFC3339)
	_, err = c.Invoke(agent.InvokeParams{Action: "chart.brush", Target: "dash/qps", Arg: json.RawMessage(`{"from":"` + from + `","to":"` + to + `"}`)})
	must(t, err)
	if d.lo != 40 || d.hi != 45 {
		t.Fatalf("agent brush zoomed to %d-%d", d.lo, d.hi)
	}
	if v := value(w, "dash/qps"); !strings.Contains(v, "6 of 60 points; x 11-10 09:40 to 11-10 09:45") {
		t.Fatalf("zoomed summary = %q", v)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "dash.filter", Arg: json.RawMessage(`"5xx"`)})
	must(t, err)
	if label(w, "dash/endpoints") != "Errors by endpoint - 5xx only" {
		t.Fatalf("title = %q", label(w, "dash/endpoints"))
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "dash.filter", Arg: json.RawMessage(`"6xx"`)})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("bad class: %v", err)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "dash.reset"})
	must(t, err)
	if d.Zoomed() || d.filter != "5xx" {
		t.Fatalf("after reset: zoomed=%v filter=%q", d.Zoomed(), d.filter)
	}
	noErrors(t, w)
}

func TestCopyErrorsAsImage(t *testing.T) {
	d, w := open(t)
	must(t, w.Dispatch(FilterStatus.With("5xx")))
	must(t, w.Click("dash/copy-errors"))
	w.Settle()
	// Another program pasting gets both representations.
	c, err := w.ClipboardData()
	must(t, err)
	counts := d.endpointErrors()
	lines := strings.Split(strings.TrimSuffix(c.Text, "\n"), "\n")
	if len(lines) != len(endpoints)+1 || lines[0] != "endpoint\terrors" ||
		lines[4] != fmt.Sprintf("/api/pay\t%.0f", counts[3]) {
		t.Fatalf("table = %q", c.Text)
	}
	if c.Image == nil || c.Image.Bounds() != image.Rect(0, 0, copyWidth, copyHeight) {
		t.Fatalf("image %v", c.Image)
	}
	// Just below the top, only the bar of the largest count is drawn.
	th := ui.LightTheme()
	tallest := slices.Index(counts, slices.Max(counts))
	slot := (copyWidth - 2*copyPadding) / len(endpoints)
	for e := range endpoints {
		want := th.Surface
		if e == tallest {
			want = th.Danger
		}
		x := copyPadding + e*slot + slot/2
		if got := color.NRGBAModel.Convert(c.Image.At(x, copyPadding+2)); got != nrgba(want) {
			t.Fatalf("endpoint %d at the top: %v, want %v", e, got, nrgba(want))
		}
	}
	noErrors(t, w)
}

func TestChartDetails(t *testing.T) {
	_, w := open(t)
	// Sparklines are labelled for Agents and screen readers, without a title.
	if l, v := label(w, "dash/kpis/p99/spark"), value(w, "dash/kpis/p99/spark"); l != "p99 latency" ||
		!strings.HasPrefix(v, "1 series (p99 latency), 60 points; p99 latency: min ") {
		t.Fatalf("sparkline %q %q", l, v)
	}
	// The log tooltip keeps the default title and row and adds a warning
	// during the incident.
	b := w.Find("dash/logs/plot").Bounds
	w.HoverAt(b[0]+b[2]*0.72, b[1]+b[3]*0.5)
	tip := w.Find("dash/logs/plot/tip")
	if tip == nil {
		t.Fatal("no log tooltip")
	}
	var texts []string
	tip.Walk(func(n *agent.Node) {
		if n.Role == "statictext" {
			texts = append(texts, n.Label)
		}
	})
	got := strings.Join(texts, "|")
	if !strings.HasPrefix(got, "09:4") || !strings.Contains(got, "|lines/min|") || !strings.HasSuffix(got, "|above alert threshold") {
		t.Fatalf("log tooltip %q", got)
	}
	w.LeaveWindow()
	// The latency legend shows one percentile at a time.
	must(t, w.Click("dash/latency/legend/2"))
	if v := value(w, "dash/latency"); !strings.HasPrefix(v, "1 series (p99; hidden: p50, p95), 60 points") {
		t.Fatalf("latency after legend click = %q", v)
	}
	must(t, w.Click("dash/latency/legend/2"))
	if v := value(w, "dash/latency"); !strings.HasPrefix(v, "3 series (p50, p95, p99), 60 points") {
		t.Fatalf("latency after second click = %q", v)
	}
	noErrors(t, w)
}
