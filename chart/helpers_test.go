package chart

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/ui"
)

// op is one recorded drawing call.
type op struct {
	kind       string // text, rect, circle, line, fill, gradient, stroke
	x, y, w, h float32
	r          float32
	text       string
	color      ui.Color
	cmds       []shape.Cmd
	width      float32
}

// recorder is a surface that records calls; text is 6 pixels per byte
// wide and 13 high.
type recorder struct{ ops []op }

func (r *recorder) MeasureText(s string, st ui.TextStyle) (float32, float32) {
	return 6 * float32(len(s)), 13
}
func (r *recorder) DrawText(x, y float32, text string, style ui.TextStyle) {
	r.ops = append(r.ops, op{kind: "text", x: x, y: y, text: text, color: style.Color})
}
func (r *recorder) fillRect(x, y, w, h float32, c ui.Color) {
	r.ops = append(r.ops, op{kind: "rect", x: x, y: y, w: w, h: h, color: c})
}
func (r *recorder) fillRoundedRect(x, y, w, h, rad float32, c ui.Color) {
	r.ops = append(r.ops, op{kind: "rect", x: x, y: y, w: w, h: h, r: rad, color: c})
}
func (r *recorder) fillCircle(cx, cy, rad float32, c ui.Color) {
	r.ops = append(r.ops, op{kind: "circle", x: cx, y: cy, r: rad, color: c})
}
func (r *recorder) strokeLine(x0, y0, x1, y1 float32, stroke ui.Stroke, c ui.Color) {
	r.ops = append(r.ops, op{kind: "line", x: x0, y: y0, w: x1, h: y1, color: c})
}
func (r *recorder) fill(p *vpath, c ui.Color) {
	r.ops = append(r.ops, op{kind: "fill", cmds: p.cmds, color: c})
}
func (r *recorder) fillSeries(p *vpath, c ui.Color) { r.fill(p, c) }
func (r *recorder) fillSeriesGradient(p *vpath, g gradient) {
	r.ops = append(r.ops, op{kind: "gradient", cmds: p.cmds, color: g.c0, y: g.y0, h: g.y1})
}
func (r *recorder) strokeSeries(p *vpath, s ui.Stroke, c ui.Color) {
	r.ops = append(r.ops, op{kind: "stroke", cmds: p.cmds, color: c, width: s.Width})
}
func (r *recorder) ClipRect(x, y, w, h float32, draw func()) {
	r.ops = append(r.ops, op{kind: "clip", x: x, y: y, w: w, h: h})
	draw()
}
func (r *recorder) painter() *ui.Painter { return nil }

func (r *recorder) of(kind string) []op {
	var out []op
	for _, o := range r.ops {
		if o.kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func (r *recorder) texts() []string {
	var out []string
	for _, o := range r.of("text") {
		out = append(out, o.text)
	}
	return out
}

// render resolves c with the light theme and draws it on a w×h canvas.
func render(t *testing.T, c *XYChart, w, h float32, st drawState) (*recorder, *plot, *model) {
	t.Helper()
	m, err := c.resolve(ui.LightTheme())
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	p := m.layout(r, w, h)
	m.draw(r, p, st)
	return r, p, m
}

// host is a view showing one chart built by mk.
type host struct {
	mk      func() ui.Element
	renders int
}

func (h *host) Render(cx *ui.Cx) ui.Element {
	// Count host outputs that reach Build. Test factories often save the
	// chart pointer for assertions, so a diagnostic rerun must not replace
	// it with a chart that will never be built.
	var chart ui.Element
	return ui.Div().ID("root").Column().Padding(20).SizeFull().Child(ui.Observe(func(*ui.Cx) ui.Element {
		if chart == nil {
			h.renders++
			chart = h.mk()
		}
		return chart
	}))
}

func headless(t testing.TB, mk func() ui.Element, w, h float32) (*ui.Headless, *host) {
	t.Helper()
	v := &host{mk: mk}
	hw := ui.NewHeadless(v, ui.HeadlessOptions{Width: w, Height: h})
	t.Cleanup(hw.Close)
	if errs := hw.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	return hw, v
}

// subpaths counts the MoveTo commands of a path.
func subpaths(cmds []shape.Cmd) int {
	n := 0
	for _, c := range cmds {
		if c.Op == shape.MoveTo {
			n++
		}
	}
	return n
}

func times(start time.Time, step time.Duration, n int) []time.Time {
	out := make([]time.Time, n)
	for i := range out {
		out[i] = start.Add(time.Duration(i) * step)
	}
	return out
}

func wave(n int, phase float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = 50 + 30*math.Sin(float64(i)/float64(n)*9+phase) + 10*math.Sin(float64(i)*0.37+phase)
	}
	return out
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }
