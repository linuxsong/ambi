package chart

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/ui"
)

func TestTypedNilLayers(t *testing.T) {
	type otherLayer struct{ Layer }
	tip := Tooltip()
	layers := []Layer{
		nil, (*AxisLayer)(nil), (*GridLayer)(nil), Grid(), (*LinesLayer)(nil),
		(*AreasLayer)(nil), (*BarsLayer)(nil), Lines(S("a", []float64{1, 2})),
		(*PointsLayer)(nil), (*HighlightLayer)(nil), (*BrushLayer)(nil),
		(*DrawLayer)(nil), tip, (*TooltipLayer)(nil), (*otherLayer)(nil),
	}
	c := XY("nil").Layers(layers...).Add((*LinesLayer)(nil), Highlight())
	r, _, m := render(t, c, 300, 150, drawState{index: -1})
	if len(m.layers) != 4 || m.layers[0].kind != kGrid || m.layers[1].kind != kLines ||
		m.tooltip != tip || !m.highlight || len(r.of("stroke")) != 1 {
		t.Fatalf("unexpected layers after filtering: %+v", m.layers)
	}
	if layers[0] != nil || layers[12] != tip {
		t.Error("Layers modified the caller's slice")
	}
	if _, err := XY("empty").Layers((*LinesLayer)(nil)).Points().resolve(ui.LightTheme()); err == nil {
		t.Error("nil Lines layer masked an unused Points option")
	}
	if _, err := XY("unknown").Layers(&otherLayer{}).resolve(ui.LightTheme()); err == nil {
		t.Error("accepted an unknown non-nil layer")
	}
}

func TestYMinDomain(t *testing.T) {
	for _, tc := range []struct {
		name     string
		values   []float64
		min, max float64
	}{
		{"positive", []float64{12, 37}, 0, 40},
		{"mixed", []float64{-20, 37}, 0, 40},
		{"negative", []float64{-20, -3}, 0, 1},
		{"zero", []float64{0, 0}, 0, 1},
		{"constant", []float64{10, 10}, 0, 10},
		{"empty", nil, 0, 1},
		{"missing", []float64{math.NaN(), math.Inf(1)}, 0, 1},
		{"fractional minimum", []float64{3, 37}, 2.3, 40},
		{"below minimum", []float64{1, 2}, 100, 110},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p, _ := render(t, XY("y").YMin(tc.min).Layers(AxisLeft().Ticks(4), Lines(S("v", tc.values))), 300, 200, drawState{index: -1})
			if p.y.Domain != [2]float64{tc.min, tc.max} {
				t.Fatalf("domain %v, want [%v %v]", p.y.Domain, tc.min, tc.max)
			}
		})
	}
	_, p, _ := render(t, Line("y", S("v", []float64{-5, 37})).YMin(0).YInclude(53), 300, 200, drawState{index: -1})
	if p.y.Domain[0] != 0 || p.y.Domain[1] < 53 {
		t.Fatalf("YInclude: %v", p.y.Domain)
	}
	_, p, _ = render(t, Line("y", S("v", []float64{-5, 37})).YDomain(-10, 43).YMin(0), 300, 200, drawState{index: -1})
	if p.y.Domain != [2]float64{-10, 43} {
		t.Fatalf("YDomain: %v", p.y.Domain)
	}
	_, p, _ = render(t, Line("y", S("v", []float64{-5, 37})).YFromZero(), 300, 200, drawState{index: -1})
	if p.y.Domain[0] > -5 {
		t.Fatalf("YFromZero changed: %v", p.y.Domain)
	}
	_, p, _ = render(t, Sparkline("y", []float64{12, 37}).YMin(2.3), 300, 200, drawState{index: -1})
	if p.y.Domain != [2]float64{2.3, 37} {
		t.Fatalf("axis-free domain: %v", p.y.Domain)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := Line("bad", S("v", nil)).YMin(v).resolve(ui.LightTheme()); err == nil {
			t.Fatalf("accepted YMin(%v)", v)
		}
	}
}

func TestYMinVisibleDataAndInteraction(t *testing.T) {
	var c *XYChart
	w, _ := headless(t, func() ui.Element {
		c = Line("y", S("low", []float64{1000, -5, 20}), S("high", []float64{2000, 100, 200})).
			XDomain(1, 2).YMin(0).Legend(Bottom)
		return c
	}, 600, 300)
	if c.view.plot.y.Domain != [2]float64{0, 200} {
		t.Fatalf("zoom: %v", c.view.plot.y.Domain)
	}
	w.Click("root/y/legend/0")
	if c.view.plot.y.Domain != [2]float64{0, 20} {
		t.Fatalf("hidden: %v", c.view.plot.y.Domain)
	}
	w.Focus("root/y")
	w.Press("home")
	if got := w.Find("root/y").Value; got != "1: low -5" {
		t.Fatalf("keyboard value: %s", got)
	}
	ac := w.Agent()
	if _, err := ac.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/y", Arg: json.RawMessage(`2`)}); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("root/y").Value; got != "2: low 20" {
		t.Fatalf("Agent value: %s", got)
	}
}

func TestYMinClipsMarksAndAreas(t *testing.T) {
	sr := S("v", []float64{-0.01, math.NaN(), 10, 20})
	for _, layer := range []Layer{Lines(sr), Lines(sr).Points(), Points(sr), Areas(sr)} {
		r, p, m := render(t, XY("y").YMin(0).Layers(layer, Highlight().PointSize(8)), 300, 200, drawState{index: 0})
		for _, c := range r.of("clip") {
			if !near(c.y+c.h, p.bottom) {
				t.Errorf("clip bottom %v, want %v", c.y+c.h, p.bottom)
			}
		}
		for _, c := range r.of("circle") {
			if c.y > p.bottom {
				t.Errorf("below-bound mark: %+v", c)
			}
		}
		for _, stroke := range r.of("stroke") {
			if len(stroke.cmds) > 0 && near(float32(stroke.cmds[0].P.X), p.px[0]) {
				t.Error("below-bound isolated point still has a round line cap")
			}
		}
		if h := m.hover(0); h.Values[0].Value != -0.01 {
			t.Fatalf("lost tooltip value: %+v", h)
		}
	}
}

func TestAreaBaselineAndGradientBounds(t *testing.T) {
	for _, bottom := range []bool{false, true} {
		a := Areas(S("mixed", []float64{-4, 8, math.NaN(), 3})).GradientInArea().FillOpacity(0.6)
		if bottom {
			a.BaselineBottom()
		}
		r, p, _ := render(t, XY("area").YDomain(-10, 10).Layers(a), 300, 200, drawState{index: -1})
		g := r.of("gradient")[0]
		base := float32(p.y.Map(0))
		if bottom {
			base = p.bottom
		}
		if g.color.A != 0.6 || !near(g.y, float32(p.y.Map(8))) || !near(g.h, max(base, float32(p.y.Map(-4)))) {
			t.Fatalf("bottom=%v gradient %+v", bottom, g)
		}
		if subpaths(g.cmds) != 2 {
			t.Fatalf("missing-value segments: %v", g.cmds)
		}
		for i, cmd := range g.cmds {
			if cmd.Op == shape.Close && !near(float32(g.cmds[i-1].P.Y), base) {
				t.Errorf("baseline %v, want %v", g.cmds[i-1].P.Y, base)
			}
		}
	}
	// A shorter series starts its own gradient at full opacity. A peak
	// outside the X domain still belongs to the complete area bounds.
	r, p, _ := render(t, XY("g").YDomain(0, 100).XDomain(1, 2).Layers(Areas(
		S("high", []float64{80, 40, 20}), S("low", []float64{20, 10, 5})).BaselineBottom().GradientInArea()), 300, 200, drawState{index: -1})
	g := r.of("gradient")
	if len(g) != 2 || !near(g[0].y, float32(p.y.Map(80))) || !near(g[1].y, float32(p.y.Map(20))) || g[0].h != p.bottom || g[1].h != p.bottom {
		t.Fatalf("series gradients: %+v", g)
	}
	// The last gradient method wins; the existing plot gradient is unchanged.
	r, p, _ = render(t, XY("g").YDomain(0, 100).Layers(Areas(S("low", []float64{20, 10})).GradientInArea().Gradient()), 300, 200, drawState{index: -1})
	if g = r.of("gradient"); g[0].y != p.top || g[0].h != p.bottom {
		t.Fatalf("plot gradient: %+v", g)
	}
	// Default zero baseline clamps to the top for an entirely negative domain.
	r, p, _ = render(t, XY("g").YDomain(-10, -1).Layers(Areas(S("v", []float64{-8, -4}))), 300, 200, drawState{index: -1})
	cmds := r.of("fill")[0].cmds
	if !near(float32(cmds[len(cmds)-2].P.Y), p.top) {
		t.Fatalf("default negative baseline: %v", cmds)
	}
}

func TestHighlightPointSize(t *testing.T) {
	for _, size := range []float32{3.5, 8} {
		h := Highlight()
		if size != 3.5 {
			h.PointSize(size)
		}
		r, p, _ := render(t, XY("h").Layers(Lines(S("v", []float64{10, 20})), h), 300, 200, drawState{index: 0})
		dots := r.of("circle")
		if len(dots) != 2 || dots[0].r != size+1.5 || dots[1].r != size || p.edge < size+2.5 {
			t.Fatalf("size %v: %+v edge %v", size, dots, p.edge)
		}
	}
	for _, bucket := range []bool{false, true} {
		c := Bar("b", S("v", []float64{10, 20})).XCategories([]string{"a", "b"}).Layers(Bars(), Highlight().PointSize(20))
		if bucket {
			c.XTime(times(t0, time.Minute, 2)).Until(times(t0.Add(time.Minute), time.Minute, 2))
		}
		r, p, _ := render(t, c, 300, 200, drawState{index: 0})
		if len(r.of("circle")) != 0 || len(r.of("rect")) != 3 || p.edge != 6 {
			t.Fatalf("band changed: rects=%v edge=%v", r.of("rect"), p.edge)
		}
	}
}

func TestNoPointsOmitsIsolatedLineCaps(t *testing.T) {
	r, p, _ := render(t, Line("n", S("v", []float64{1, math.NaN(), 10, 20})).NoPoints(), 300, 200, drawState{index: -1})
	cmds := r.of("stroke")[0].cmds
	if len(r.of("circle")) != 0 || subpaths(cmds) != 1 || !near(float32(cmds[0].P.X), p.px[2]) {
		t.Fatalf("NoPoints left an isolated line cap: %v", cmds)
	}
}

func TestDomainValidationAndExtremes(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := Line("xbad", S("v", nil)).XValues([]float64{0, 1}).XDomain(v, 1).resolve(ui.LightTheme()); err == nil {
			t.Errorf("accepted XDomain(%v, 1)", v)
		}
		if _, err := Line("xbad2", S("v", nil)).XValues([]float64{0, 1}).XDomain(0, v).resolve(ui.LightTheme()); err == nil {
			t.Errorf("accepted XDomain(0, %v)", v)
		}
		if _, err := Line("ybad", S("v", nil)).YDomain(v, 1).resolve(ui.LightTheme()); err == nil {
			t.Errorf("accepted YDomain(%v, 1)", v)
		}
		if _, err := Line("ybad2", S("v", nil)).YDomain(0, v).resolve(ui.LightTheme()); err == nil {
			t.Errorf("accepted YDomain(0, %v)", v)
		}
	}

	m, err := Line("infx", S("v", []float64{1, 2, 3, 4})).XValues([]float64{math.Inf(-1), 1, 2, math.Inf(1)}).resolve(ui.LightTheme())
	if err != nil {
		t.Fatal(err)
	}
	if lo, hi := m.xExtent(); lo != 1 || hi != 2 {
		t.Fatalf("xExtent = [%v, %v], want [1, 2]", lo, hi)
	}
	if m.sorted {
		t.Fatal("non-finite X values must not be treated as sorted")
	}
	if m.summary == "" || !containsNone(m.summary, "Inf") {
		t.Fatalf("summary leaked non-finite X range: %q", m.summary)
	}

	for _, tc := range []struct {
		name string
		c    *XYChart
	}{
		{"equal-large-positive", Line("hi", S("v", []float64{1.7e308, 1.7e308}))},
		{"equal-large-negative", Line("lo", S("v", []float64{-1.7e308, -1.7e308}))},
		{"equal-max-float", Line("max", S("v", []float64{math.MaxFloat64, math.MaxFloat64}))},
		{"ymin-large", Line("ymin", S("v", nil)).YMin(1.7e308)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod, err := tc.c.resolve(ui.LightTheme())
			if err != nil {
				t.Fatal(err)
			}
			lo, hi := mod.yExtent()
			if !finite64(lo) || !finite64(hi) || lo > hi {
				t.Fatalf("yExtent = [%v, %v], want finite lo <= hi", lo, hi)
			}
		})
	}
}

func containsNone(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return false
		}
	}
	return true
}

func TestTimeBucketOverlapCount(t *testing.T) {
	starts := []time.Time{t0, t0.Add(2 * time.Minute), t0.Add(4 * time.Minute)}
	ends := []time.Time{t0.Add(10 * time.Minute), t0.Add(3 * time.Minute), t0.Add(10 * time.Minute)}
	c := XY("buckets").
		XTime(starts).
		XTimeDomain(t0.Add(5*time.Minute), t0.Add(6*time.Minute)).
		Layers(Bars(S("n", []float64{1, 2, 3})).Until(ends))
	m, err := c.resolve(ui.LightTheme())
	if err != nil {
		t.Fatal(err)
	}
	if got := m.count(); got != 2 {
		t.Fatalf("count() = %d, want 2 visible overlapping buckets", got)
	}
}
