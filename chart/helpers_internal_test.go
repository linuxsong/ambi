package chart

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/core"
)

var t0 = time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)

// op records one drawing call emitted to recorder.
type op struct {
	kind       string // text, rect, circle, line, fill, gradient, stroke, clip
	x, y, w, h float32
	r          float32
	text       string
	color      core.Color
	cmds       []shape.Cmd
	width      float32
}

// recorder is a surface recording calls; text measures 6 px per byte wide and 13 px high.
type recorder struct{ ops []op }

func (r *recorder) MeasureText(s string, _ core.TextStyle) (float32, float32) {
	return 6 * float32(len(s)), 13
}

func (r *recorder) DrawText(x, y float32, text string, style core.TextStyle) {
	r.ops = append(r.ops, op{kind: "text", x: x, y: y, text: text, color: style.Color})
}

func (r *recorder) fillRect(x, y, w, h float32, c core.Color) {
	r.ops = append(r.ops, op{kind: "rect", x: x, y: y, w: w, h: h, color: c})
}

func (r *recorder) fillRoundedRect(x, y, w, h, rad float32, c core.Color) {
	r.ops = append(r.ops, op{kind: "rect", x: x, y: y, w: w, h: h, r: rad, color: c})
}

func (r *recorder) fillCircle(cx, cy, rad float32, c core.Color) {
	r.ops = append(r.ops, op{kind: "circle", x: cx, y: cy, r: rad, color: c})
}

func (r *recorder) strokeLine(x0, y0, x1, y1 float32, _ core.Stroke, c core.Color) {
	r.ops = append(r.ops, op{kind: "line", x: x0, y: y0, w: x1, h: y1, color: c})
}

func (r *recorder) fill(p *vpath, c core.Color) {
	r.ops = append(r.ops, op{kind: "fill", cmds: p.cmds, color: c})
}

func (r *recorder) fillSeries(p *vpath, c core.Color) { r.fill(p, c) }

func (r *recorder) fillSeriesGradient(p *vpath, g gradient) {
	r.ops = append(r.ops, op{kind: "gradient", cmds: p.cmds, color: g.c0, y: g.y0, h: g.y1})
}

func (r *recorder) strokeSeries(p *vpath, s core.Stroke, c core.Color) {
	r.ops = append(r.ops, op{kind: "stroke", cmds: p.cmds, color: c, width: s.Width})
}

func (r *recorder) ClipRect(x, y, w, h float32, draw func()) {
	r.ops = append(r.ops, op{kind: "clip", x: x, y: y, w: w, h: h})
	draw()
}

func (r *recorder) painter() *core.Painter { return nil }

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

func resolveChart(t *testing.T, c *XYChart) *model {
	t.Helper()
	m, err := c.freeze().resolve(core.LightTheme(), defaultStringSetData)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func render(t *testing.T, c *XYChart, w, h float32, st drawState) (*recorder, *plot, *model) {
	t.Helper()
	m := resolveChart(t, c)
	r := &recorder{}
	p := m.layout(r, w, h)
	m.draw(r, p, st)
	return r, p, m
}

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

func assertHoverEndExact(t *testing.T, label string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Fatalf("%s: Hover.End = %v, want %v", label, got, want)
	}
}
