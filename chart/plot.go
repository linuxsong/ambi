package chart

import (
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/ui"
)

// Scales converts between data values and canvas coordinates (logical
// pixels, origin at the chart canvas' top-left corner) for Draw layers and
// Hit functions.
type Scales struct{ p *plot }

// Left returns the x coordinate of the plot area's left edge.
func (s Scales) Left() float32 { return s.p.left }

// Right returns the x coordinate of the plot area's right edge.
func (s Scales) Right() float32 { return s.p.right }

// Top returns the y coordinate of the plot area's top edge.
func (s Scales) Top() float32 { return s.p.top }

// Bottom returns the y coordinate of the plot area's bottom edge.
func (s Scales) Bottom() float32 { return s.p.bottom }

// X returns the x coordinate of x value v: a number for XValues and charts
// without X data (the point index), Unix milliseconds for XTime, and the
// category index for XCategories (the center of its band).
func (s Scales) X(v float64) float32 { return s.p.x(v) }

// XTime returns the x coordinate of time t (XTime charts).
func (s Scales) XTime(t time.Time) float32 { return float32(s.p.xl.Map(scale.UnixMs(t))) }

// Y returns the y coordinate of y value v.
func (s Scales) Y(v float64) float32 { return float32(s.p.y.Map(v)) }

// InvertX returns the x value at coordinate px, in the units of X (the
// nearest category index for XCategories).
func (s Scales) InvertX(px float32) float64 { return s.p.invertX(px) }

// InvertY returns the y value at coordinate py.
func (s Scales) InvertY(py float32) float64 { return s.p.y.Invert(float64(py)) }

// Band returns the left edge and width of category i's band (XCategories
// charts); other charts have no bands and return X(i) and 0.
func (s Scales) Band(i int) (x, w float32) {
	if s.p.kind != xCategory {
		return s.p.x(float64(i)), 0
	}
	return float32(s.p.band.Map(i)), float32(s.p.band.Bandwidth())
}

// plot is the layout of a chart on a canvas of one size: the plot area,
// scales, ticks and the paths of the series (kept while the size and data
// stay the same, so hover frames redraw identical geometry).
type plot struct {
	w, h                     float32
	left, top, right, bottom float32
	edge                     float32 // room strokes and dots need outside the plot area
	kind                     xKind
	strictAscX               bool         // raw m.xs are finite and strictly ascending
	xl                       scale.Linear // x values (numbers, Unix ms, indices) to px
	band                     scale.Band
	y                        scale.Linear
	xt                       scale.Time
	yTicks                   []float64
	yLabels                  []string
	xTicks                   []float32 // px
	xLabels                  []string  // "" for a tick without label
	labelH                   float32
	px                       []float32 // x coordinate of every point
	paths                    map[int][]*vpath
}

const (
	labelSize  = 11  // axis label font size
	labelGap   = 8   // between labels and the plot area
	labelSpace = 6   // minimum space between adjacent X labels
	yTickPx    = 40  // default Y tick spacing
	xTickPx    = 90  // default X tick spacing
	bandInner  = 0.2 // category band padding (fraction of the step)
	bandOuter  = 0.1
)

// Bound both tick generation and the number of fitTicks retries.
const maxTickCount = 1024

var labelStyle = ui.TextStyle{Size: labelSize}

func (p *plot) x(v float64) float32 {
	if p.kind == xCategory {
		i := int(math.Round(v))
		return float32(p.band.Map(i) + p.band.Bandwidth()/2)
	}
	return float32(p.xl.Map(v))
}

func (p *plot) invertX(px float32) float64 {
	if p.kind == xCategory {
		best, bd := -1, math.Inf(1)
		for i := 0; i < p.band.N; i++ {
			if d := math.Abs(float64(p.x(float64(i)) - px)); d < bd {
				best, bd = i, d
			}
		}
		return float64(best)
	}
	return p.xl.Invert(float64(px))
}

func (m *model) has(k layerKind) bool {
	for _, l := range m.layers {
		if l.kind == k {
			return true
		}
	}
	return false
}

// axes returns the chart's first left and bottom axis layers.
func (m *model) axes() (left, bottom *AxisLayer) {
	for _, l := range m.layers {
		if l.kind != kAxis {
			continue
		}
		if l.axis.left && left == nil {
			left = l.axis
		} else if !l.axis.left && bottom == nil {
			bottom = l.axis
		}
	}
	return left, bottom
}

// edge is the space strokes and dots need beyond the plot area.
func (m *model) edge() float32 {
	e := float32(1)
	for _, l := range m.layers {
		switch l.kind {
		case kLines:
			e = max(e, l.width/2+1)
			if l.points {
				e = max(e, l.pointSize+1)
			}
			if l.isolated {
				e = max(e, isolatedRadius(l.pointSize)+1.5)
			}
		case kPoints:
			e = max(e, l.pointSize+1)
		case kHighlight:
			if m.band || m.buckets {
				e = max(e, 6)
			} else {
				e = max(e, l.pointSize+2.5)
			}
		}
	}
	return e
}

// yExtent returns the Y domain before nice: the values of the points
// inside the X domain, YInclude values and zero for YFromZero and bars.
func (m *model) yExtent() (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, s := range m.series {
		for i, v := range s.values {
			if math.IsNaN(v) || math.IsInf(v, 0) || !m.visible(i) {
				continue
			}
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	for _, v := range m.yInclude {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	if m.yFromZero || m.barsZero {
		lo, hi = min(lo, 0), max(hi, 0)
	}
	if m.yMin != nil {
		lo = *m.yMin
		if hi <= lo {
			hi = expandUpper(lo)
		}
		return lo, hi
	}
	switch {
	case lo > hi:
		return 0, 1
	case lo == hi:
		return expandEqualExtent(lo)
	}
	return lo, hi
}

func expandUpper(lo float64) float64 {
	hi := lo + max(1, math.Abs(lo)*0.1)
	if finite64(hi) && hi > lo {
		return hi
	}
	if lo < math.MaxFloat64 {
		return math.MaxFloat64
	}
	return lo
}

func expandEqualExtent(v float64) (lo, hi float64) {
	d := math.Abs(v) * 0.1
	if d == 0 {
		return 0, 1
	}
	lo, hi = v-d, v+d
	if !finite64(lo) {
		lo = -math.MaxFloat64
	}
	if !finite64(hi) {
		hi = math.MaxFloat64
	}
	return lo, hi
}

// tickCount also bounds automatic counts for unusually large canvases.
func (a *AxisLayer) tickCount(automatic int) int {
	count := max(2, automatic)
	if a != nil && a.ticks > 0 {
		count = a.ticks
	}
	return min(count, maxTickCount)
}

// layout computes the plot for a canvas of size w×h, measuring labels with
// s.
func (m *model) layout(s surface, w, h float32) *plot {
	p := &plot{
		w:          w,
		h:          h,
		kind:       m.kind,
		strictAscX: isStrictlyAscendingFinite(m.xs),
		paths:      map[int][]*vpath{},
	}
	left, bottom := m.axes()
	edge := m.edge()
	p.edge = edge
	_, p.labelH = s.MeasureText("0", labelStyle)
	pad := [4]float32{edge, edge, edge, edge} // top, right, bottom, left
	if left != nil {
		pad[0] = max(edge, p.labelH/2+1)
	}
	if bottom != nil {
		pad[1] = max(edge, 12)
		pad[2] = p.labelH + labelGap
	}
	if m.padding != nil {
		pad = *m.padding
	}
	p.top, p.bottom = pad[0], max(pad[0], h-pad[2])

	// Y scale and ticks.
	count := left.tickCount(int((p.bottom - p.top) / yTickPx))
	var y0, y1 float64
	if m.yDomain != nil {
		y0, y1 = m.yDomain[0], m.yDomain[1]
	} else {
		y0, y1 = m.yExtent()
	}
	p.y = scale.NewLinear(y0, y1, float64(p.bottom), float64(p.top))
	// Round the domain to tick values when ticks show (an axis or grid);
	// a sparkline uses the data's range.
	if m.yDomain == nil && (left != nil || m.has(kGrid)) {
		p.y = p.y.Nice(count)
		if m.yMin != nil {
			p.y.Domain[0] = *m.yMin
		}
	}
	var yfmt func(float64) string
	if left != nil && left.values != nil {
		p.yTicks = left.values
		yfmt = scale.FormatNumber
	} else {
		p.yTicks = p.y.Ticks(count)
		yfmt = p.y.TickFormat(count)
	}
	if m.yFormat != nil {
		yfmt = m.yFormat
	}
	if left != nil && left.format != nil {
		yfmt = left.format
	}
	p.yLabels = make([]string, len(p.yTicks))
	var labelW float32
	hasLast := false
	var lastY float32
	for i, v := range p.yTicks {
		py := float32(p.y.Map(v))
		if hasLast && left != nil && left.values != nil && math.Abs(float64(py-lastY)) < float64(p.labelH) {
			continue // would overlap the previous label
		}
		hasLast, lastY = true, py
		p.yLabels[i] = yfmt(v)
		if left != nil {
			lw, _ := s.MeasureText(p.yLabels[i], labelStyle)
			labelW = max(labelW, lw)
		}
	}
	if left != nil && m.padding == nil {
		pad[3] = max(edge, float32(math.Ceil(float64(labelW)))+labelGap)
	}
	p.left, p.right = pad[3], max(pad[3], w-pad[1])

	// X scale.
	lo, hi := m.xExtent()
	p.xl = scale.NewLinear(lo, hi, float64(p.left), float64(p.right))
	if m.kind == xCategory {
		p.band = scale.Band{N: m.n, Range: [2]float64{float64(p.left), float64(p.right)},
			PaddingInner: bandInner, PaddingOuter: bandOuter, Align: 0.5}
	}
	if m.kind == xTime {
		p.xt = scale.NewTime(scale.FromUnixMs(lo, time.Local), scale.FromUnixMs(hi, time.Local),
			float64(p.left), float64(p.right), nil)
	}
	p.px = make([]float32, m.n)
	for i, x := range m.xs {
		p.px[i] = p.x(x)
	}
	m.xAxisTicks(p, s, bottom)
	return p
}

// xAxisTicks chooses the X ticks and labels: about one per xTickPx pixels,
// fewer while labels would overlap.
func (m *model) xAxisTicks(p *plot, s surface, axis *AxisLayer) {
	measure := func(l string) float32 {
		if axis == nil {
			return 0
		}
		lw, _ := s.MeasureText(l, labelStyle)
		return lw
	}
	// fits reports whether the labels at xs leave labelSpace between them;
	// with thin set, it blanks the labels that would overlap instead.
	fits := func(xs []float32, labels []string, thin bool) bool {
		lastR := float32(math.Inf(-1))
		for i, x := range xs {
			if labels[i] == "" {
				continue
			}
			lw := measure(labels[i])
			l := clampLabel(x-lw/2, lw, p.w)
			if l < lastR+labelSpace {
				if !thin {
					return false
				}
				labels[i] = ""
				continue
			}
			lastR = l + lw
		}
		return true
	}
	width := p.right - p.left
	count := axis.tickCount(int(width / xTickPx))
	if axis != nil && axis.ticks > 0 && axis.values == nil && axis.times == nil {
		// Even zero-width labels need labelSpace. Allow a factor of
		// two for rounding the requested spacing to a tick interval.
		count = min(count, max(10, 2*(int(width/labelSpace)+1)))
	}
	switch m.kind {
	case xCategory:
		xs := make([]float32, m.n)
		for i := range xs {
			xs[i] = p.x(float64(i))
		}
		// Every k-th category, truncated with an ellipsis to the room it
		// has: every category while that room fits two characters and an
		// ellipsis (or the whole labels).
		step := float32(p.band.Step())
		minW := measure("00…")
		for k := 1; ; k++ {
			room := float32(k)*step - labelSpace
			whole := true
			for i := 0; i < m.n && whole; i += k {
				whole = measure(m.cats[i]) <= room
			}
			if !whole && room < minW && k < m.n {
				continue
			}
			labels := make([]string, m.n)
			for i := 0; i < m.n; i += k {
				labels[i] = truncateLabel(m.cats[i], room, measure)
			}
			p.xTicks, p.xLabels = xs, labels
			fits(xs, labels, true)
			return
		}
	case xTime:
		f := p.xt.TickFormat()
		if m.xTimeFormat != nil {
			f = m.xTimeFormat
		}
		if axis != nil && axis.timeFormat != nil {
			f = axis.timeFormat
		}
		gen := func(n int) ([]float32, []string) {
			var ts []time.Time
			if axis != nil && axis.times != nil {
				ts = axis.times
			} else {
				ts = p.xt.Ticks(n)
			}
			xs, labels := make([]float32, len(ts)), make([]string, len(ts))
			for i, t := range ts {
				xs[i], labels[i] = float32(p.xl.Map(scale.UnixMs(t))), f(t)
			}
			return xs, labels
		}
		step := func(n int) scale.Interval {
			iv, _ := p.xt.TickInterval(n)
			return iv
		}
		p.xTicks, p.xLabels = fitTicks(count, axis != nil && axis.times != nil, step, gen, fits)
	default:
		gen := func(n int) ([]float32, []string) {
			var vs []float64
			f := p.xl.TickFormat(n)
			if axis != nil && axis.values != nil {
				vs, f = axis.values, scale.FormatNumber
			} else {
				for _, v := range p.xl.Ticks(n) {
					if m.kind == xIndex && v != math.Trunc(v) {
						continue
					}
					vs = append(vs, v)
				}
			}
			if m.xFormat != nil {
				f = m.xFormat
			}
			if axis != nil && axis.format != nil {
				f = axis.format
			}
			xs, labels := make([]float32, len(vs)), make([]string, len(vs))
			for i, v := range vs {
				xs[i], labels[i] = float32(p.xl.Map(v)), f(v)
			}
			return xs, labels
		}
		step := func(n int) float64 {
			return scale.TickStep(p.xl.Domain[0], p.xl.Domain[1], float64(n))
		}
		p.xTicks, p.xLabels = fitTicks(count, axis != nil && axis.values != nil, step, gen, fits)
	}
}

// fitTicks tries each distinct interval once, from dense to sparse. Keep
// explicit ticks and the last candidate, blanking overlapping labels.
func fitTicks[T comparable](count int, explicit bool, step func(int) T, gen func(int) ([]float32, []string),
	fits func([]float32, []string, bool) bool) ([]float32, []string) {
	var xs []float32
	var labels []string
	var prev T
	for n := count; n > 0; n-- {
		if !explicit {
			k := step(n)
			if n < count && k == prev {
				continue
			}
			prev = k
		}
		xs, labels = gen(n)
		if explicit || n == 1 {
			break
		}
		if fits(xs, labels, false) {
			return xs, labels
		}
	}
	fits(xs, labels, true)
	return xs, labels
}

// truncateLabel shortens s with an ellipsis until it is at most room wide.
func truncateLabel(s string, room float32, measure func(string) float32) string {
	if len(s) == 0 || measure(s) <= room {
		return s
	}
	r := []rune(s)
	for n := len(r) - 1; n > 0; n-- {
		if t := string(r[:n]) + "…"; measure(t) <= room {
			return t
		}
	}
	return string(r[:1]) + "…"
}

// clampLabel keeps a label of width lw starting at l inside [0, w].
func clampLabel(l, lw, w float32) float32 { return max(0, min(l, w-lw)) }

// index returns the point at canvas position (x, y), if any.
func (p *plot) index(m *model, x, y float32) (int, bool) {
	if p == nil || m.n == 0 || len(p.px) != m.n || x < p.left-0.5 || x > p.right+0.5 || y < p.top-0.5 || y > p.bottom+0.5 {
		return -1, false
	}
	if m.hit != nil {
		i, ok := m.hit(Scales{p}, x, y)
		return i, ok && i >= 0 && i < m.n
	}
	switch {
	case m.kind == xCategory:
		i, ok := p.band.Index(float64(x))
		if !ok || !m.barsZero {
			return i, ok
		}
		x0, x1, ok := p.barX(i, nil)
		return i, ok && x0 <= x && x < x1
	case m.buckets:
		for i := range m.xs {
			if p.px[i] <= x && p.bucketAt(m, i, x) != nil {
				return i, true
			}
		}
		return -1, false
	}
	v := p.xl.Invert(float64(x))
	var i int
	switch {
	case m.sorted:
		// Only the points inside the X domain.
		i = scale.Nearest(m.xs[m.vis0:m.vis1], v)
		if i >= 0 {
			i += m.vis0
		}
	case m.scanXs != nil:
		i = scale.NearestScan(m.scanXs, v)
	default:
		i = scale.NearestScan(m.xs, v)
	}
	return i, i >= 0
}

// bucketAt picks the narrowest visible bucket containing x at index i,
// so overlapping layers give the same result in either drawing order.
func (p *plot) bucketAt(m *model, i int, x float32) []time.Time {
	if p == nil || i < 0 || i >= m.n || i >= len(p.px) {
		return nil
	}
	var best []time.Time
	for j := range m.layers {
		l := &m.layers[j]
		if len(l.series) == 0 || i >= len(l.ends) {
			continue
		}
		if x0, x1, ok := p.barX(i, l.ends); ok && x0 <= x && x < x1 &&
			(best == nil || l.ends[i].Before(best[i])) {
			best = l.ends
		}
	}
	return best
}

// hasIsolated reports whether a series has a value with no value on either
// side: a line through it draws nothing visible.
func hasIsolated(series []*rseries) bool {
	for _, s := range series {
		for i := range s.values {
			if isolatedAt(s.values, i) {
				return true
			}
		}
	}
	return false
}

func isolatedAt(v []float64, i int) bool {
	ok := func(j int) bool { return j >= 0 && j < len(v) && !math.IsNaN(v[j]) && !math.IsInf(v[j], 0) }
	return ok(i) && !ok(i-1) && !ok(i+1)
}

// isolatedRadius is the radius of an isolated point's marker (Welog's
// AnalysisChart: one more than the point size, at least 4).
func isolatedRadius(pointSize float32) float32 { return max(pointSize+1, 4) }

// linePath omits isolated values when their marks are disabled or clipped.
// Otherwise a one-point subpath's round cap would leave a visible dot.
func (m *model) linePath(p *plot, s *rseries, l rlayer) *vpath {
	xs, ys := p.coords(s)
	return m.buildLinePath(p, s, l, xs, ys, nil)
}

// areaPath returns the area between series s and the baseline.
func (p *plot) areaPath(s *rseries, c Curve, bottom bool) *vpath {
	xs, ys := p.coords(s)
	return p.buildAreaPath(s, c, bottom, xs, ys, nil)
}

type topEdgeKey struct {
	series *rseries
	curve  Curve
}

type xyCoords struct {
	xs, ys []float64
}

type seriesPathBuilder struct {
	coords     map[*rseries]xyCoords
	simplified map[*rseries]xyCoords
	sharedTop  map[topEdgeKey]bool
	topCmds    map[topEdgeKey][]shape.Cmd
}

func (m *model) newSeriesPathBuilder() *seriesPathBuilder {
	type usage struct {
		hasArea bool
		hasLine bool
	}
	byKey := make(map[topEdgeKey]usage)
	for _, l := range m.layers {
		if l.kind != kAreas && l.kind != kLines {
			continue
		}
		for _, sr := range l.series {
			k := topEdgeKey{sr, l.curve}
			u := byKey[k]
			if l.kind == kAreas {
				u.hasArea = true
			} else if !m.lineDropsIsolated(sr, l) {
				u.hasLine = true
			}
			byKey[k] = u
		}
	}
	var shared map[topEdgeKey]bool
	for k, u := range byKey {
		if u.hasArea && u.hasLine {
			if shared == nil {
				shared = make(map[topEdgeKey]bool)
			}
			shared[k] = true
		}
	}
	return &seriesPathBuilder{
		coords:     make(map[*rseries]xyCoords),
		simplified: make(map[*rseries]xyCoords),
		sharedTop:  shared,
		topCmds:    make(map[topEdgeKey][]shape.Cmd),
	}
}

func (b *seriesPathBuilder) getCoords(p *plot, s *rseries) ([]float64, []float64) {
	if xy, ok := b.coords[s]; ok {
		return xy.xs, xy.ys
	}
	xs, ys := p.coords(s)
	b.coords[s] = xyCoords{xs, ys}
	return xs, ys
}

func (m *model) buildLayerPaths(p *plot, l rlayer, shared *seriesPathBuilder) []*vpath {
	paths := make([]*vpath, 0, len(l.series))
	for _, sr := range l.series {
		xs, ys := shared.getCoords(p, sr)
		if l.kind == kLines {
			paths = append(paths, m.buildLinePath(p, sr, l, xs, ys, shared))
		} else {
			paths = append(paths, p.buildAreaPath(sr, l.curve, l.bottomBase, xs, ys, shared))
		}
	}
	return paths
}

func (m *model) lineDropsIsolated(sr *rseries, l rlayer) bool {
	if !l.noMarks && (m.yDomain != nil || m.yMin == nil) {
		return false
	}
	for i, v := range sr.values {
		if (l.noMarks || m.belowYMin(v)) && isolatedAt(sr.values, i) {
			return true
		}
	}
	return false
}

func (m *model) buildLinePath(p *plot, s *rseries, l rlayer, xs, ys []float64, shared *seriesPathBuilder) *vpath {
	// Line layers always emit solid strokes (len(Dash)==0), so horizontal
	// collinear simplification applies safely to Linear and Monotone curves.
	if m.lineDropsIsolated(s, l) {
		ysCopy := slices.Clone(ys)
		for i, v := range s.values {
			if (l.noMarks || m.belowYMin(v)) && isolatedAt(s.values, i) {
				ysCopy[i] = math.NaN()
			}
		}
		sx, sy := simplifyForSeries(p, s, l.curve, xs, ysCopy, nil)
		return &vpath{cmds: shape.Line(sx, sy, shapeCurve(l.curve)), sealable: true}
	}
	if shared != nil {
		k := topEdgeKey{s, l.curve}
		if cmds, ok := shared.topCmds[k]; ok {
			return &vpath{cmds: cmds, sealable: true}
		}
		if shared.sharedTop[k] {
			sx, sy := simplifyForSeries(p, s, l.curve, xs, ys, shared)
			cmds := shape.Line(sx, sy, shapeCurve(l.curve))
			shared.topCmds[k] = cmds
			return &vpath{cmds: cmds, sealable: true}
		}
	}
	sx, sy := simplifyForSeries(p, s, l.curve, xs, ys, shared)
	return &vpath{cmds: shape.Line(sx, sy, shapeCurve(l.curve)), sealable: true}
}

func (p *plot) buildAreaPath(s *rseries, c Curve, bottom bool, xs, ys []float64, shared *seriesPathBuilder) *vpath {
	base := p.areaBase(bottom)
	bounds := areaBounds(xs, ys, base)
	if shared != nil {
		k := topEdgeKey{s, c}
		if shared.sharedTop[k] {
			cmds, ok := shared.topCmds[k]
			if !ok {
				sx, sy := simplifyForSeries(p, s, c, xs, ys, shared)
				cmds = shape.Line(sx, sy, shapeCurve(c))
				shared.topCmds[k] = cmds
			}
			return &vpath{cmds: shape.AreaFlatBaseFromTop(cmds, base), yBounds: bounds, sealable: true}
		}
	}
	sx, sy := simplifyForSeries(p, s, c, xs, ys, shared)
	return &vpath{cmds: shape.AreaFlatBase(sx, sy, base, shapeCurve(c)), yBounds: bounds, sealable: true}
}

func isStrictlyAscendingFinite(xs []float64) bool {
	for i, x := range xs {
		if !finite64(x) {
			return false
		}
		if i > 0 && x <= xs[i-1] {
			return false
		}
	}
	return true
}

func finite64(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func canSimplifyHorizontal(p *plot, c Curve, rawY, xs, ys []float64) bool {
	return p.strictAscX &&
		(c == Linear || c == Monotone) &&
		len(rawY) >= 3 &&
		len(xs) == len(rawY) &&
		len(ys) == len(rawY)
}

func horizontalMiddleSkip(rawY, xs, ys []float64, i int) bool {
	if i <= 0 || i+1 >= len(rawY) {
		return false
	}
	y0, y1, y2 := rawY[i-1], rawY[i], rawY[i+1]
	if y0 != y1 || y1 != y2 {
		return false
	}
	return finite64(y0) &&
		finite64(xs[i-1]) && finite64(ys[i-1]) &&
		finite64(xs[i]) && finite64(ys[i]) &&
		finite64(xs[i+1]) && finite64(ys[i+1])
}

func simplifyHorizontalCollinear(rawY, xs, ys []float64) (outX, outY []float64) {
	firstSkip := -1
	for i := 1; i+1 < len(rawY); i++ {
		if horizontalMiddleSkip(rawY, xs, ys, i) {
			firstSkip = i
			break
		}
	}
	if firstSkip < 0 {
		return xs, ys
	}
	outX = make([]float64, firstSkip, len(xs)-1)
	outY = make([]float64, firstSkip, len(ys)-1)
	copy(outX, xs[:firstSkip])
	copy(outY, ys[:firstSkip])
	for i := firstSkip + 1; i < len(rawY); i++ {
		if horizontalMiddleSkip(rawY, xs, ys, i) {
			continue
		}
		outX = append(outX, xs[i])
		outY = append(outY, ys[i])
	}
	return outX, outY
}

func simplifyForSeries(p *plot, s *rseries, c Curve, xs, ys []float64, shared *seriesPathBuilder) ([]float64, []float64) {
	if !canSimplifyHorizontal(p, c, s.values, xs, ys) {
		return xs, ys
	}
	if shared != nil {
		if xy, ok := shared.simplified[s]; ok {
			return xy.xs, xy.ys
		}
		sx, sy := simplifyHorizontalCollinear(s.values, xs, ys)
		shared.simplified[s] = xyCoords{sx, sy}
		return sx, sy
	}
	return simplifyHorizontalCollinear(s.values, xs, ys)
}

func (p *plot) areaBase(bottom bool) float64 {
	if bottom {
		return float64(p.bottom)
	}
	return p.baseline()
}

func areaBounds(xs, ys []float64, base float64) [2]float32 {
	lo, hi := base, base
	for i, y := range ys {
		if !math.IsNaN(xs[i]) && !math.IsInf(xs[i], 0) && !math.IsNaN(y) && !math.IsInf(y, 0) {
			lo, hi = min(lo, y), max(hi, y)
		}
	}
	return [2]float32{float32(lo), float32(hi)}
}

// baseline is the y coordinate of zero, clamped to the plot area.
func (p *plot) baseline() float64 {
	b := p.y.Map(0)
	lo, hi := float64(p.top), float64(p.bottom)
	if math.IsNaN(b) {
		return hi
	}
	return max(lo, min(hi, b))
}

func (p *plot) coords(s *rseries) (xs, ys []float64) {
	xs, ys = make([]float64, len(s.values)), make([]float64, len(s.values))
	for i, v := range s.values {
		xs[i], ys[i] = float64(p.px[i]), p.y.Map(v)
	}
	return xs, ys
}

func shapeCurve(c Curve) shape.Curve {
	switch c {
	case Monotone:
		return shape.MonotoneX
	case Step:
		return shape.StepAfter
	}
	return shape.Linear
}
