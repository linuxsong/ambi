package chart

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

// Tests for the API changes made after the first real uses of the
// package (the dashboard example and Welog), ADR-006 section 9.

func TestTooltipContentKeepsCard(t *testing.T) {
	var c *XYChart
	ts := times(t0, time.Minute, 5)
	content := func(cx *ui.Cx, h Hover) ui.Element {
		return ui.Div().Column().Gap(6).Child(DefaultTooltip(cx, h)).
			Child(ui.Text("extra").ID("extra"))
	}
	w, _ := headless(t, func() ui.Element {
		c = Line("lat", S("p50", []float64{10, 20, math.NaN(), 40, 30}), S("p99", []float64{50, 60, 70, 80, 90})).
			XTime(ts).YFormat(func(v float64) string { return formatValue(v) + " ms" }).
			Add(Tooltip().Sort(Asc).TimeFormat(func(t time.Time) string { return t.Format("15:04:05.000") }).Content(content))
		return c
	}, 600, 300)
	x, y := plotPoint(t, w, c, 1)
	w.HoverAt(x, y)
	tip, extra := w.Find("root/lat/plot/tip"), w.Find("root/lat/plot/tip/extra")
	if tip == nil || extra == nil {
		t.Fatal("no tooltip")
	}
	// Default rows (YFormat, Sort) plus the extra line, with the
	// TimeFormat title.
	if got := tipText(tip); got != "09:01:00.000|p50|20 ms|p99|60 ms|extra" {
		t.Errorf("tooltip %q", got)
	}
	// The card (padding 12, border 1) is still around the content.
	if d := extra.Bounds[0] - tip.Bounds[0]; d < 12 {
		t.Errorf("content at %v in the card", d)
	}
	// TimeFormat changes only the tooltip: Hover.Label too, not the Value.
	if h := c.view.eff.hover(1); h.Label != "09:01:00.000" {
		t.Errorf("hover label %q", h.Label)
	}
	w.LeaveWindow()
	w.Focus("root/lat")
	w.Press("right")
	if v := w.Find("root/lat").Value; v != "09:00:00: p50 10 ms, p99 50 ms" {
		t.Errorf("value %q", v)
	}
	if _, err := Line("l", S("a", nil)).Add(Tooltip().TimeFormat(func(t time.Time) string { return t.Format("15:04") })).resolve(ui.LightTheme()); err == nil ||
		!strings.Contains(err.Error(), "Tooltip: TimeFormat needs XTime") {
		t.Errorf("TimeFormat without XTime: %v", err)
	}
}

func TestPieTooltipContentKeepsCard(t *testing.T) {
	var c *PieChart
	w, _ := headless(t, func() ui.Element {
		c = Pie("share", Slice("200", 930), Slice("500", 12)).Tooltip(func(cx *ui.Cx, h Hover) ui.Element {
			return ui.Div().Column().Child(DefaultTooltip(cx, h)).Child(ui.Text("more").ID("more"))
		})
		return c
	}, 600, 300)
	plot := w.Find("root/share/plot")
	g := c.view.geom
	w.HoverAt(plot.Bounds[0]+g.cx+g.outer/2, plot.Bounds[1]+g.cy)
	tip, more := w.Find("root/share/plot/tip"), w.Find("root/share/plot/tip/more")
	if tip == nil || more == nil {
		t.Fatal("no tooltip")
	}
	if got := tipText(tip); got != "200|930|98.7%|more" {
		t.Errorf("tooltip %q", got)
	}
	if d := more.Bounds[0] - tip.Bounds[0]; d < 12 {
		t.Errorf("content at %v in the card", d)
	}
}

func TestZoomWithDomain(t *testing.T) {
	ts := times(t0, time.Minute, 60)
	vals := make([]float64, 60)
	for i := range vals {
		vals[i] = float64(i)
	}
	vals[5] = 1000 // a spike outside the zoomed range
	from, to := ts[38], ts[49]
	c := Line("z", S("v", vals)).XTime(ts).XTimeDomain(from, to)
	r, p, m := render(t, c, 600, 200, drawState{index: -1})
	// Y covers only the points inside the domain.
	if p.y.Domain[1] > 60 || p.y.Domain[0] > 38 {
		t.Errorf("y domain %v", p.y.Domain)
	}
	// Series are clipped exactly at the left and right of the plot area,
	// with room above and below for the stroke.
	clips := r.of("clip")
	if len(clips) != 1 || clips[0].x != p.left || !near(clips[0].x+clips[0].w, p.right) || clips[0].y >= p.top {
		t.Errorf("clip %+v, plot %v..%v top %v", clips, p.left, p.right, p.top)
	}
	if want := "1 series (v), 12 of 60 points; x 11-10 09:38 to 11-10 09:49; v: min 38, max 49, latest 49"; m.summary != want {
		t.Errorf("summary %q", m.summary)
	}
	// Hover past the left edge snaps to the first point inside.
	if i, ok := p.index(m, p.left, p.top+5); !ok || i != 38 {
		t.Errorf("hover %d", i)
	}
	// Without a domain, the stroke has room on every side.
	r, p, _ = render(t, Line("z", S("v", vals)).XTime(ts), 600, 200, drawState{index: -1})
	if cl := r.of("clip")[0]; cl.x >= p.left {
		t.Errorf("clip %+v left %v", cl, p.left)
	}

	// Keyboard navigation stays inside the domain.
	var xc *XYChart
	w, _ := headless(t, func() ui.Element {
		xc = Line("z", S("v", vals)).XTime(ts).XTimeDomain(from, to)
		return xc
	}, 600, 300)
	w.Focus("root/z")
	for _, step := range []struct{ key, want string }{
		{"right", "11-10 09:38: v 38"},
		{"left", "11-10 09:38: v 38"},
		{"end", "11-10 09:49: v 49"},
		{"right", "11-10 09:49: v 49"},
		{"home", "11-10 09:38: v 38"},
	} {
		w.Press(step.key)
		if v := w.Find("root/z").Value; v != step.want {
			t.Errorf("%s: %q, want %q", step.key, v, step.want)
		}
	}

	// Unsorted X: hover also only finds points inside the domain.
	m2, err := XY("u").XValues([]float64{9, 1, 5, 3}).XDomain(2, 6).Layers(Lines(S("a", []float64{9, 1, 5, 3}))).resolve(ui.LightTheme())
	if err != nil {
		t.Fatal(err)
	}
	p2 := m2.layout(&recorder{}, 300, 100)
	if i, ok := p2.index(m2, p2.right, p2.top+1); !ok || i != 2 {
		t.Errorf("unsorted hover %d", i)
	}
	if !strings.HasPrefix(m2.summary, "1 series (a), 2 of 4 points; x 3 to 5; a: min 3, max 5") {
		t.Errorf("unsorted summary %q", m2.summary)
	}
}

func TestYInclude(t *testing.T) {
	_, p, _ := render(t, Line("y", S("a", []float64{10, 40})).YInclude(100), 300, 200, drawState{index: -1})
	if p.y.Domain[1] < 100 {
		t.Errorf("y domain %v", p.y.Domain)
	}
	_, p, _ = render(t, Line("y", S("a", []float64{10, 40})).YInclude(100).YDomain(0, 50), 300, 200, drawState{index: -1})
	if p.y.Domain != [2]float64{0, 50} {
		t.Errorf("YDomain lost to YInclude: %v", p.y.Domain)
	}
}

func TestLabelAndSparklineSummary(t *testing.T) {
	w, _ := headless(t, func() ui.Element {
		return ui.Div().Column().
			Child(Sparkline("cpu", []float64{1, 5, 3}).Label("CPU")).
			Child(Sparkline("mem", []float64{1, 2})).
			Child(Line("both", S("a", []float64{1})).Title("Shown").Label("Read"))
	}, 400, 400)
	n := w.Find("root/cpu")
	if n.Label != "CPU" || n.Value != "1 series (CPU), 3 points; CPU: min 1, max 5, latest 3" {
		t.Errorf("sparkline %q %q", n.Label, n.Value)
	}
	if v := w.Find("root/mem").Value; !strings.HasPrefix(v, "1 series (value), 2 points; value:") {
		t.Errorf("unlabelled sparkline %q", v)
	}
	// Label adds no visible text; Title still shows.
	var texts []string
	w.Find("root").Walk(func(n *agent.Node) {
		if n.Role == "statictext" {
			texts = append(texts, n.Label)
		}
	})
	if got := strings.Join(texts, "|"); got != "Shown" {
		t.Errorf("visible texts %q", got)
	}
	if l := w.Find("root/both").Label; l != "Read" {
		t.Errorf("label %q", l)
	}
	w2, _ := headless(t, func() ui.Element { return Pie("pie", Slice("a", 1)).Label("Share") }, 400, 300)
	if l := w2.Find("root/pie").Label; l != "Share" {
		t.Errorf("pie label %q", l)
	}
}

// activate observes and activates target as an Agent.
func activate(t *testing.T, c *agent.Client, target string) {
	t.Helper()
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Op: agent.OpActivate, Target: target}); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateLegendNames(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			w, _ := headless(t, func() ui.Element {
				var ss []*Series
				for i := range n {
					ss = append(ss, S("cpu", []float64{float64(i + 1), 10}))
				}
				return Area("dup", ss...).Legend(Bottom)
			}, 600, 300)
			id := func(i int) string { return "root/dup/legend/" + strconv.Itoa(i) }
			check := func(first, last int) {
				t.Helper()
				for i := range n {
					item := w.Find(id(i))
					if item == nil || item.Checked == nil || *item.Checked != (first <= i && i <= last) {
						t.Fatalf("want visible slots %d..%d, got item %d: %+v", first, last, i, item)
					}
				}
				summary := w.Find("root/dup").Value
				if !strings.HasPrefix(summary, strconv.Itoa(last-first+1)+" series") ||
					!strings.Contains(summary, "cpu: min "+strconv.Itoa(first+1)+",") {
					t.Fatalf("want visible slots %d..%d, got %q", first, last, summary)
				}
			}
			click := func(i int, mods ui.Modifiers) {
				t.Helper()
				if err := w.ClickWith(id(i), mods); err != nil {
					t.Fatal(err)
				}
			}
			click(1, 0)
			check(1, 1)
			w.Run(func(app *ui.App) { app.SetTheme(ui.DarkTheme()) })
			check(1, 1)
			click(1, 0)
			check(0, n-1)
			for i := range n {
				click(i, ui.ModShift)
				check(min(i+1, n-1), n-1)
			}
			click(n-2, ui.ModCmd)
			check(n-2, n-1)
		})
	}
}

func TestInteractiveLegend(t *testing.T) {
	var c *XYChart
	names := []string{"a", "b", "c"}
	w, _ := headless(t, func() ui.Element {
		var ss []*Series
		for i, n := range names {
			ss = append(ss, S(n, []float64{float64(i + 1), float64(10 * (i + 1))}))
		}
		c = Line("l", ss...).Legend(Bottom)
		return c
	}, 600, 300)
	value := func() string { return w.Find("root/l").Value }
	item := w.Find("root/l/legend/1")
	if item == nil || item.Role != "button" || item.Label != "b" || item.Value != "" || item.Checked == nil || !*item.Checked {
		t.Fatalf("legend item %+v", item)
	}
	actions := strings.Join(item.Actions, " ")
	if !strings.Contains(actions, agent.OpActivate) || !strings.Contains(actions, agent.OpToggle) {
		t.Errorf("legend actions %v, want activate and toggle", item.Actions)
	}
	// Click: only b.
	if err := w.Click("root/l/legend/1"); err != nil {
		t.Fatal(err)
	}
	if v := value(); !strings.HasPrefix(v, "1 series (b; hidden: a, c), 2 points; b: min 2, max 20") {
		t.Errorf("solo: %q", v)
	}
	if a := w.Find("root/l/legend/0"); a == nil || a.Value != "" || a.Checked == nil || *a.Checked {
		t.Errorf("hidden legend item a = %+v, want Checked=false Value=\"\"", a)
	}
	if b := w.Find("root/l/legend/1"); b == nil || b.Value != "" || b.Checked == nil || !*b.Checked {
		t.Errorf("visible legend item b = %+v, want Checked=true Value=\"\"", b)
	}
	r := &recorder{}
	c.view.eff.draw(r, c.view.plot, drawState{index: -1})
	if s := r.of("stroke"); len(s) != 1 || s[0].color != lightPalette[1] {
		t.Errorf("strokes %+v", s)
	}
	// Y covers only b (2..20), not c's 30.
	if c.view.plot.y.Domain[1] >= 30 {
		t.Errorf("y domain %v", c.view.plot.y.Domain)
	}
	// Hover and tooltip leave hidden series out.
	if h := c.view.eff.hover(0); len(h.Values) != 1 || h.Values[0].Series != "b" {
		t.Errorf("hover %+v", h.Values)
	}
	// Click again: all.
	w.Click("root/l/legend/1")
	if v := value(); !strings.HasPrefix(v, "3 series (a, b, c),") {
		t.Errorf("all again: %q", v)
	}
	// Cmd-click toggles one; the last visible one stays.
	w.ClickWith("root/l/legend/0", ui.ModCmd)
	w.ClickWith("root/l/legend/1", ui.ModShift)
	if v := value(); !strings.HasPrefix(v, "1 series (c; hidden: a, b),") {
		t.Errorf("toggled: %q", v)
	}
	w.ClickWith("root/l/legend/2", ui.ModCmd)
	if v := value(); !strings.HasPrefix(v, "1 series (c;") {
		t.Errorf("hid the last series: %q", v)
	}
	w.ClickWith("root/l/legend/0", ui.ModCmd)
	if v := value(); !strings.HasPrefix(v, "2 series (a, c; hidden: b),") {
		t.Errorf("shown again: %q", v)
	}
	// Keyboard: Enter on a focused item is a plain click; Agents activate.
	w.Focus("root/l/legend/0")
	w.Press("enter")
	if v := value(); !strings.HasPrefix(v, "1 series (a; hidden: b, c),") {
		t.Errorf("enter: %q", v)
	}
	ac := w.Agent()
	if _, err := ac.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	activate(t, ac, "root/l/legend/0")
	if v := value(); !strings.HasPrefix(v, "3 series") {
		t.Errorf("agent activate: %q", v)
	}
	obs, err := ac.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ac.Act(agent.ActParams{Rev: obs.Rev, Op: agent.OpToggle, Target: "root/l/legend/1"}); err != nil {
		t.Fatal(err)
	}
	if v := value(); !strings.HasPrefix(v, "1 series (b; hidden: a, c),") {
		t.Errorf("agent toggle: %q", v)
	}
	if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/l", Arg: json.RawMessage(`2`)}); err != nil {
		t.Fatal(err)
	}
	if v := value(); !strings.HasPrefix(v, "1 series (c;") {
		t.Errorf("chart.legend: %q", v)
	}
	if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/l", Arg: json.RawMessage(`3`)}); err == nil {
		t.Error("chart.legend 3 accepted")
	}
	ac.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/l", Arg: json.RawMessage(`2`)})
	// The choice stays while the names do, and resets when they change.
	w.Click("root/l/legend/2")
	w.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
	if v := value(); !strings.HasPrefix(v, "1 series (c;") {
		t.Errorf("after re-render: %q", v)
	}
	names = []string{"a", "b", "d"}
	w.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
	if v := value(); !strings.HasPrefix(v, "3 series (a, b, d),") {
		t.Errorf("after new names: %q", v)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestIsolatedPoints(t *testing.T) {
	nan := math.NaN()
	r, p, m := render(t, Line("i", S("a", []float64{1, nan, 5, nan, 3, 4})), 300, 150, drawState{index: -1})
	dots := r.of("circle")
	// Values 0 and 2 have no neighbours; 4 and 5 form a segment.
	if len(dots) != 4 || dots[0].r != 4.75 || dots[0].color != m.th.bg || dots[1].r != 3.25 || dots[1].color != lightPalette[0] {
		t.Fatalf("dots %+v", dots)
	}
	if !near(dots[2].x, p.px[2]) || !near(dots[2].y, float32(p.y.Map(5))) {
		t.Errorf("dot at %v,%v", dots[2].x, dots[2].y)
	}
	// The plot leaves room for the marker.
	if p.edge < 5 {
		t.Errorf("edge %v", p.edge)
	}
	// Lines with points draw ordinary dots only; PointSize sets the radius.
	r, _, _ = render(t, Line("i", S("a", []float64{1, nan, 5})).Points(), 300, 150, drawState{index: -1})
	if dots := r.of("circle"); len(dots) != 2 || dots[0].r != 3 {
		t.Errorf("with points %+v", dots)
	}
	r, _, _ = render(t, Line("i", S("a", []float64{1, nan, 5})).PointSize(5), 300, 150, drawState{index: -1})
	if dots := r.of("circle"); len(dots) != 4 || dots[1].r != 5.25 {
		t.Errorf("point size 5 %+v", dots)
	}
	// NoPoints: no dots at all, not even for isolated values (the
	// layer setting wins over the chart default).
	r, _, _ = render(t, Line("i", S("a", []float64{1, nan, 5, nan, 3, 4})).NoPoints(), 300, 150, drawState{index: -1})
	if dots := r.of("circle"); len(dots) != 0 {
		t.Errorf("NoPoints %+v", dots)
	}
	r, _, _ = render(t, XY("i").Points().Layers(Lines(S("a", []float64{1, nan, 5})).NoPoints()), 300, 150, drawState{index: -1})
	if dots := r.of("circle"); len(dots) != 0 {
		t.Errorf("layer NoPoints over chart Points %+v", dots)
	}
	if _, err := Bar("b", S("a", []float64{1})).NoPoints().resolve(ui.LightTheme()); err == nil ||
		!strings.Contains(err.Error(), "NoPoints has no effect") {
		t.Errorf("NoPoints on a bar chart: %v", err)
	}
	// No isolated points: no markers, no extra room.
	r, p, _ = render(t, Sparkline("i", []float64{1, 2}), 300, 150, drawState{index: -1})
	if len(r.of("circle")) != 0 || p.edge != 2 {
		t.Errorf("plain line: %d dots, edge %v", len(r.of("circle")), p.edge)
	}
	if _, p, _ = render(t, Sparkline("i", []float64{1, nan, 2}), 300, 150, drawState{index: -1}); p.edge != 5.5 {
		t.Errorf("isolated sparkline edge %v", p.edge)
	}
}

func TestCategoryLabelsTruncate(t *testing.T) {
	cats := []string{"/api/orders/list", "/api/users/me", "/api/search", "/api/pay", "/api/login", "/healthz"}
	r, p, _ := render(t, Bar("b", S("n", []float64{1, 2, 3, 4, 5, 6})).XCategories(cats), 400, 150, drawState{index: -1})
	var below []string
	for _, o := range r.of("text") {
		if o.y > p.bottom {
			below = append(below, o.text)
		}
	}
	if len(below) != len(cats) {
		t.Fatalf("labels %q", below)
	}
	step := float32(p.band.Step())
	for i, l := range below {
		if 6*float32(len(l)) > step-labelSpace {
			t.Errorf("label %q wider than %v", l, step-labelSpace)
		}
		if l != cats[i] && !strings.HasSuffix(l, "…") {
			t.Errorf("label %q", l)
		}
	}
	if below[5] != "/healthz" || below[0] == cats[0] {
		t.Errorf("labels %q", below)
	}
	labelsDisjoint(t, r, p)
	// Too narrow for three characters: every other category.
	many := make([]string, 30)
	for i := range many {
		many[i] = "endpoint" + string(rune('A'+i))
	}
	r, p, _ = render(t, Bar("b", S("n", make([]float64, 30))).XCategories(many), 400, 150, drawState{index: -1})
	if n := labelsDisjoint(t, r, p); n < 10 || n > 15 {
		t.Errorf("%d labels: %q", n, r.texts())
	}
}

func TestPieHighlightAndAgentClick(t *testing.T) {
	var clicked []string
	var c *PieChart
	w, _ := headless(t, func() ui.Element {
		c = Pie("share", Slice("200", 930), Slice("500", 12)).Donut(0.5).
			OnClick(func(cx *ui.Cx, h Hover) { clicked = append(clicked, h.Label) })
		return c
	}, 600, 300)
	summary := w.Find("root/share").Value
	// Geometry: centered in the plot canvas, outer radius half the smaller
	// side minus 2.
	plot := w.Find("root/share/plot")
	g := c.view.geom
	if !near(g.cx, plot.Bounds[2]/2) || !near(g.cy, plot.Bounds[3]/2) || !near(g.outer, min(plot.Bounds[2], plot.Bounds[3])/2-2) || !near(g.inner, g.outer/2) {
		t.Errorf("geometry %+v, plot %v", g, plot.Bounds)
	}
	// Hovering shows the tooltip but keeps the summary.
	w.HoverAt(plot.Bounds[0]+g.cx+(g.inner+g.outer)/2, plot.Bounds[1]+g.cy)
	if w.Find("root/share/plot/tip") == nil || w.Find("root/share").Value != summary {
		t.Error("hover changed the value or showed no tooltip")
	}
	w.LeaveWindow()
	// Activating the chart clicks the highlighted slice; OnClick has no
	// action, so activate needs the mutate capability.
	ac := w.Agent()
	if _, err := ac.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/share", Arg: json.RawMessage(`1`)}); err != nil {
		t.Fatal(err)
	}
	if v := w.Find("root/share").Value; v != "500: 12 (1.3%)" || w.Find("root/share/plot/tip") == nil {
		t.Errorf("point value %q", v)
	}
	activate(t, ac, "root/share")
	if strings.Join(clicked, ",") != "500" {
		t.Errorf("clicked %v", clicked)
	}
}

// Pressing Escape halfway through a pointer drag cancels the brush.
func TestBrushEscapeWithPointer(t *testing.T) {
	var c *XYChart
	var brushed int
	w, _ := headless(t, func() ui.Element {
		c = Line("l", S("a", wave(11, 0))).XTime(times(t0, time.Minute, 11)).
			OnBrush(func(cx *ui.Cx, r Range) { brushed++ })
		return c
	}, 600, 300)
	x2, y := plotPoint(t, w, c, 2)
	x8, _ := plotPoint(t, w, c, 8)
	w.PressAt(x2, y)
	w.MoveAt(x8, y)
	if c.view.drag != dragActive || w.Focused() != "root/l" {
		t.Fatalf("drag %v focus %q", c.view.drag, w.Focused())
	}
	if err := w.Press("escape"); err != nil {
		t.Fatal(err)
	}
	w.MoveAt(x8+10, y)
	w.ReleaseAt(x8+10, y)
	if brushed != 0 || c.view.drag != dragNone {
		t.Errorf("brushed %d after Escape, drag %v", brushed, c.view.drag)
	}
	// The same steps without Escape brush.
	w.PressAt(x2, y)
	w.MoveAt(x8, y)
	w.ReleaseAt(x8, y)
	if brushed != 1 {
		t.Errorf("brushed %d", brushed)
	}
}

// The default tooltip shows no empty card where every visible series is
// missing; custom content still shows.
func TestTooltipSkipsAllMissing(t *testing.T) {
	nan := math.NaN()
	ts := times(t0, time.Minute, 4)
	for _, custom := range []bool{false, true} {
		var c *XYChart
		w, _ := headless(t, func() ui.Element {
			c = Line("m", S("a", []float64{1, nan, 3, 4}), S("b", []float64{2, nan, nan, 5})).XTime(ts)
			if custom {
				c.Add(Tooltip().Content(func(cx *ui.Cx, h Hover) ui.Element { return ui.Text("custom").ID("custom") }))
			}
			return c
		}, 600, 300)
		x, y := plotPoint(t, w, c, 1)
		w.HoverAt(x, y)
		if got := w.Find("root/m/plot/tip") != nil; got != custom {
			t.Errorf("custom %v: tooltip shown %v where every series is missing", custom, got)
		}
		if custom {
			continue
		}
		x, y = plotPoint(t, w, c, 2)
		w.HoverAt(x, y)
		if tip := w.Find("root/m/plot/tip"); tip == nil || !strings.HasSuffix(tipText(tip), "|a|3") {
			t.Errorf("tooltip at 2: %v", tip)
		}
	}
}
