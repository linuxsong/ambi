package chart

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

// vpath is a path in canvas coordinates; the ui.Path or sealed credential is
// built once and reused, so hover and scroll frames reuse the same geometry.
type vpath struct {
	cmds     []shape.Cmd
	up       *ui.Path
	sealed   uibridge.SealedPath
	yBounds  [2]float32 // area bounds, including the baseline, before clipping
	sealable bool
}

type uiPathSink struct{ p *ui.Path }

func (s uiPathSink) MoveTo(x, y float32)                      { s.p.MoveTo(x, y) }
func (s uiPathSink) LineTo(x, y float32)                      { s.p.LineTo(x, y) }
func (s uiPathSink) QuadTo(cx, cy, x, y float32)              { s.p.QuadTo(cx, cy, x, y) }
func (s uiPathSink) CubicTo(c1x, c1y, c2x, c2y, x, y float32) { s.p.CubicTo(c1x, c1y, c2x, c2y, x, y) }
func (s uiPathSink) Close()                                   { s.p.Close() }

func (v *vpath) writeCommands(s uibridge.PathSink) {
	for _, c := range v.cmds {
		switch c.Op {
		case shape.MoveTo:
			s.MoveTo(float32(c.P.X), float32(c.P.Y))
		case shape.LineTo:
			s.LineTo(float32(c.P.X), float32(c.P.Y))
		case shape.CubicTo:
			s.CubicTo(float32(c.C1.X), float32(c.C1.Y), float32(c.C2.X), float32(c.C2.Y), float32(c.P.X), float32(c.P.Y))
		case shape.Close:
			s.Close()
		}
	}
}

func (v *vpath) argsCap() int {
	n := 0
	for _, c := range v.cmds {
		switch c.Op {
		case shape.MoveTo, shape.LineTo:
			n += 2
		case shape.CubicTo:
			n += 6
		}
	}
	return n
}

func (v *vpath) path() *ui.Path {
	if v.up == nil {
		p := ui.NewPath()
		v.writeCommands(uiPathSink{p})
		v.up = p
	}
	return v.up
}

func (v *vpath) sealedPath() uibridge.SealedPath {
	if v.sealed != nil {
		return v.sealed
	}
	if !v.sealable || len(v.cmds) < uibridge.PathDerivedMinCommands() {
		return nil
	}
	v.sealed = uibridge.NewSealedPath(len(v.cmds), v.argsCap(), v.writeCommands)
	if v.sealed != nil {
		// Drop the float64 command slice once an immutable sealed path exists.
		v.cmds = nil
	}
	return v.sealed
}

// gradient is a vertical two-stop gradient for area fills.
type gradient struct {
	y0, y1 float32
	c0, c1 ui.Color
}

// surface is what charts draw on: a ui.Painter, or a recorder in tests.
type surface interface {
	MeasureText(s string, st ui.TextStyle) (w, h float32)
	DrawText(x, y float32, text string, style ui.TextStyle)
	fillRect(x, y, w, h float32, c ui.Color)
	fillRoundedRect(x, y, w, h, r float32, c ui.Color)
	fillCircle(cx, cy, r float32, c ui.Color)
	strokeLine(x0, y0, x1, y1 float32, stroke ui.Stroke, c ui.Color)
	fill(p *vpath, c ui.Color)
	fillSeries(p *vpath, c ui.Color)
	fillSeriesGradient(p *vpath, g gradient)
	strokeSeries(p *vpath, s ui.Stroke, c ui.Color)
	ClipRect(x, y, w, h float32, draw func())
	painter() *ui.Painter
}

type painterSurface struct{ *ui.Painter }

func sealedColor(c ui.Color) uibridge.SealedColor {
	return uibridge.SealedColor{R: c.R, G: c.G, B: c.B, A: c.A}
}

func (s painterSurface) fillRect(x, y, w, h float32, c ui.Color) { s.FillRect(x, y, w, h, c) }
func (s painterSurface) fillRoundedRect(x, y, w, h, r float32, c ui.Color) {
	s.FillRoundedRect(x, y, w, h, r, c)
}
func (s painterSurface) fillCircle(cx, cy, r float32, c ui.Color) { s.FillCircle(cx, cy, r, c) }
func (s painterSurface) strokeLine(x0, y0, x1, y1 float32, st ui.Stroke, c ui.Color) {
	s.StrokeLine(x0, y0, x1, y1, st, c)
}
func (s painterSurface) fill(p *vpath, c ui.Color) { s.FillPath(p.path(), c) }
func (s painterSurface) fillSeries(p *vpath, c ui.Color) {
	if sp := p.sealedPath(); sp != nil {
		uibridge.FillSealedColor(s.Painter, sp, sealedColor(c))
		return
	}
	s.fill(p, c)
}
func (s painterSurface) fillSeriesGradient(p *vpath, g gradient) {
	if sp := p.sealedPath(); sp != nil {
		uibridge.FillSealedLinearGradient(s.Painter, sp, 0, g.y0, 0, g.y1, sealedColor(g.c0), sealedColor(g.c1))
		return
	}
	s.FillPath(p.path(), ui.LinearGradient(0, g.y0, 0, g.y1, ui.Stop(0, g.c0), ui.Stop(1, g.c1)))
}
func (s painterSurface) strokeSeries(p *vpath, st ui.Stroke, c ui.Color) {
	if len(st.Dash) == 0 {
		if sp := p.sealedPath(); sp != nil {
			uibridge.StrokeSealedColor(s.Painter, sp, st.Width, uint8(st.Cap), uint8(st.Join), sealedColor(c))
			return
		}
	}
	s.StrokePath(p.path(), st, c)
}
func (s painterSurface) painter() *ui.Painter { return s.Painter }

// drawState is the interaction state a frame draws: the highlighted point
// and the brushed range.
type drawState struct {
	index    int         // highlighted point, -1 for none
	ends     []time.Time // bucket ends of the layer under the pointer
	brush    bool
	bx0, bx1 float32
}

// draw paints the chart's layers.
func (m *model) draw(s surface, p *plot, st drawState) {
	brushed := false
	// Series are clipped to the plot area plus the room strokes and dots
	// need; with an X domain (zoomed), exactly at the left and right edges
	// so points outside the domain do not show.
	e := p.edge
	ex := e
	if m.xDomain != nil {
		ex = 0
	}
	bottom := p.bottom + e
	if m.yMin != nil && m.yDomain == nil {
		bottom = p.bottom
	}
	clip := func(draw func()) { s.ClipRect(p.left-ex, p.top-e, p.right-p.left+2*ex, bottom-p.top+e, draw) }
	var shared *seriesPathBuilder
	for li, l := range m.layers {
		switch l.kind {
		case kGrid:
			m.drawGrid(s, p, l.grid)
		case kAxis:
			m.drawAxis(s, p, l.axis)
		case kLines, kAreas:
			paths := p.paths[li]
			if paths == nil {
				if shared == nil {
					shared = m.newSeriesPathBuilder()
				}
				paths = m.buildLayerPaths(p, l, shared)
				p.paths[li] = paths
			}
			clip(func() { m.drawSeries(s, p, l, paths) })
		case kPoints:
			clip(func() {
				for _, sr := range l.series {
					m.drawDots(s, p, sr, l.pointSize)
				}
			})
		case kBars:
			clip(func() { m.drawBars(s, p, l) })
		case kHighlight:
			if m.yMin != nil && m.yDomain == nil {
				clip(func() { m.drawHighlight(s, p, st, l.pointSize) })
			} else {
				m.drawHighlight(s, p, st, l.pointSize)
			}
		case kBrush:
			m.drawBrush(s, p, st)
			brushed = true
		case kDraw:
			if l.draw.fn != nil {
				l.draw.fn(s.painter(), Scales{p})
			}
		}
	}
	if !brushed {
		m.drawBrush(s, p, st)
	}
}

// drawSeries fills or strokes the paths of a Lines or Areas layer.
func (m *model) drawSeries(s surface, p *plot, l rlayer, paths []*vpath) {
	for i, sr := range l.series {
		if l.kind == kAreas {
			c := sr.color.WithAlpha(sr.color.A * l.opacity)
			if l.gradient {
				y0, y1 := p.top, p.bottom
				if l.areaGradient {
					y0, y1 = paths[i].yBounds[0], paths[i].yBounds[1]
				}
				s.fillSeriesGradient(paths[i], gradient{y0, y1, c, c.WithAlpha(0)})
			} else {
				s.fillSeries(paths[i], c)
			}
			continue
		}
		s.strokeSeries(paths[i], ui.Stroke{Width: l.width, Join: ui.JoinRound, Cap: ui.CapRound}, sr.color)
		if l.points {
			m.drawDots(s, p, sr, l.pointSize)
		} else if l.isolated {
			m.drawIsolated(s, p, sr, l.pointSize)
		}
	}
}

// drawIsolated marks the values with no value on either side, which a
// line without points would leave invisible: a dot ringed with the
// background color.
func (m *model) drawIsolated(s surface, p *plot, sr *rseries, size float32) {
	r := isolatedRadius(size)
	for i, v := range sr.values {
		if isolatedAt(sr.values, i) && !m.belowYMin(v) {
			x, y := p.px[i], float32(p.y.Map(v))
			s.fillCircle(x, y, r+0.75, m.th.bg)
			s.fillCircle(x, y, r-0.75, sr.color)
		}
	}
}

func (m *model) gridColor() ui.Color { return m.th.border.WithAlpha(m.th.border.A * 0.7) }

func (m *model) drawGrid(s surface, p *plot, g *GridLayer) {
	both := !g.x && !g.y
	c := m.gridColor()
	if g.y || both {
		for _, v := range p.yTicks {
			y := snap(float32(p.y.Map(v)))
			s.strokeLine(p.left, y, p.right, y, ui.Stroke{}, c)
		}
	}
	if g.x || both {
		for _, x := range p.xTicks {
			x = snap(x)
			s.strokeLine(x, p.top, x, p.bottom, ui.Stroke{}, c)
		}
	}
}

func (m *model) belowYMin(v float64) bool {
	return m.yDomain == nil && m.yMin != nil && v < *m.yMin
}

// snap moves a 1-pixel line to the middle of a pixel.
func snap(v float32) float32 { return float32(math.Floor(float64(v))) + 0.5 }

func (m *model) drawAxis(s surface, p *plot, a *AxisLayer) {
	st := labelStyle
	st.Color = m.th.muted
	if a.left {
		st.Align, st.Baseline = ui.End, ui.BaselineMiddle
		for i, v := range p.yTicks {
			if p.yLabels[i] != "" {
				s.DrawText(p.left-labelGap, float32(p.y.Map(v)), p.yLabels[i], st)
			}
		}
		if a.rule {
			s.strokeLine(snap(p.left), p.top, snap(p.left), p.bottom, ui.Stroke{}, m.th.border)
		}
		return
	}
	st.Baseline = ui.BaselineTop
	for i, x := range p.xTicks {
		l := p.xLabels[i]
		if l == "" {
			continue
		}
		lw, _ := s.MeasureText(l, st)
		s.DrawText(clampLabel(x-lw/2, lw, p.w), p.bottom+labelGap/2+1, l, st)
	}
	if a.rule {
		y := snap(p.bottom)
		s.strokeLine(p.left, y, p.right, y, ui.Stroke{}, m.th.border)
	}
}

func (m *model) drawDots(s surface, p *plot, sr *rseries, r float32) {
	for i, v := range sr.values {
		if math.IsNaN(v) || math.IsInf(v, 0) || m.belowYMin(v) {
			continue
		}
		s.fillCircle(p.px[i], float32(p.y.Map(v)), r, sr.color)
	}
}

// barRect returns bar i's rectangle, or false for none (a missing value
// or bucket end).
func (l *rlayer) barRect(p *plot, i int, v float64) (x, y, w, h float32, ok bool) {
	if !finite64(v) {
		return 0, 0, 0, 0, false
	}
	x0, x1, ok := p.barX(i, l.ends)
	if !ok {
		return 0, 0, 0, 0, false
	}
	rawY := p.y.Map(v)
	if math.IsNaN(rawY) {
		return 0, 0, 0, 0, false
	}
	// Keep scaled off-chart bars finite in float32 while placing any rounded
	// end strictly outside the clip region.
	pad := float64(max(0, p.edge) + max(0, l.radius) + 1)
	rawY = max(float64(p.top)-pad, min(float64(p.bottom)+pad, rawY))
	y1 := p.baseline()
	y0 := float32(rawY)
	return x0, min(y0, float32(y1)), x1 - x0, float32(math.Abs(y1 - rawY)), true
}

// barX is the half-open span shared by drawing and hit testing. Only
// spend space on a bucket gap when a full pixel of bar would remain.
func (p *plot) barX(i int, ends []time.Time) (x0, x1 float32, ok bool) {
	x0, x1, ok = p.bandX(i, ends)
	if ok && p.kind == xTime {
		inset := min(float32(0.5), max(0, (x1-x0-1)/2))
		x0, x1 = x0+inset, x1-inset
	}
	return x0, x1, ok
}

// bandX returns the horizontal extent of point i's band (category or time
// bucket, clamped to the plot area).
func (p *plot) bandX(i int, ends []time.Time) (x0, x1 float32, ok bool) {
	if p == nil || i < 0 || i >= len(p.px) {
		return 0, 0, false
	}
	if p.kind == xCategory {
		left := p.band.Map(i)
		right := left + p.band.Bandwidth()
		if !finite64(left) || !finite64(right) {
			return 0, 0, false
		}
		x0 = float32(left)
		x1 = min(p.right, float32(right))
		return x0, x1, finite64(float64(x0)) && finite64(float64(x1)) && x1 > x0
	}
	if i >= len(ends) {
		return 0, 0, false
	}
	startPx := float64(p.px[i])
	endPx := p.xl.Map(scale.UnixMs(ends[i]))
	if math.IsNaN(startPx) || math.IsNaN(endPx) {
		return 0, 0, false
	}
	x0 = float32(max(float64(p.left), startPx))
	x1 = float32(min(float64(p.right), endPx))
	return x0, x1, finite64(float64(x0)) && finite64(float64(x1)) && x1 > x0
}

func (m *model) drawBars(s surface, p *plot, l rlayer) {
	for _, sr := range l.series {
		for i, v := range sr.values {
			if x, y, w, h, ok := l.barRect(p, i, v); ok && w > 0 && h > 0 {
				s.fillRoundedRect(x, y, w, h, min(l.radius, w/2, h/2), sr.color)
			}
		}
	}
}

func (m *model) drawHighlight(s surface, p *plot, st drawState, size float32) {
	i := st.index
	if i < 0 || i >= m.n {
		return
	}
	if m.band || m.buckets {
		ends := st.ends
		if ends == nil {
			ends = m.endTimes
		}
		if x0, x1, ok := p.bandX(i, ends); ok {
			s.fillRect(x0, p.top, x1-x0, p.bottom-p.top, m.th.muted.WithAlpha(0.14))
		}
		return
	}
	x := p.px[i]
	if x < p.left-0.5 || x > p.right+0.5 {
		return
	}
	s.strokeLine(snap(x), p.top, snap(x), p.bottom, ui.Stroke{}, m.th.muted.WithAlpha(0.6))
	for _, sr := range m.series {
		v := sr.values[i]
		if math.IsNaN(v) || math.IsInf(v, 0) || m.belowYMin(v) {
			continue
		}
		y := float32(p.y.Map(v))
		s.fillCircle(x, y, size+1.5, m.th.bg)
		s.fillCircle(x, y, size, sr.color)
	}
}

func (m *model) drawBrush(s surface, p *plot, st drawState) {
	if !st.brush {
		return
	}
	x0, x1 := min(st.bx0, st.bx1), max(st.bx0, st.bx1)
	x0, x1 = max(x0, p.left), min(x1, p.right)
	if x1 <= x0 {
		return
	}
	a := m.th.accent
	s.fillRect(x0, p.top, x1-x0, p.bottom-p.top, a.WithAlpha(0.12))
	s.fillRect(x0, p.top, 1, p.bottom-p.top, a.WithAlpha(0.45))
	s.fillRect(x1-1, p.top, 1, p.bottom-p.top, a.WithAlpha(0.45))
}
