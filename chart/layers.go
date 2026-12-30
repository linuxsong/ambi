package chart

import (
	"fmt"
	"slices"
	"time"

	"github.com/linuxsong/ambi/core"
)

// Layer is one drawing step of an XY chart. Layers draw in declaration order.
// Create them with Grid, AxisLeft, AxisBottom, Lines, Areas, Bars, Points,
// Highlight, Tooltip, Brush, or Draw.
type Layer interface{ layer() }

// invalidLayer preserves an unknown or externally wrapped Layer's concrete
// type name from Layers/Add through Element snapshot freezing so resolve can
// report the caller's actual type name without invoking methods on it.
type invalidLayer struct {
	typeName string
}

func (invalidLayer) layer() {}

// GridLayer draws grid lines at the axis ticks. Create it with Grid.
type GridLayer struct{ x, y bool }

// Grid returns a layer of grid lines: horizontal lines at the Y ticks and
// vertical lines at the X ticks, or only those chosen with X and Y.
func Grid() *GridLayer { return &GridLayer{} }

// X draws vertical lines at the X ticks.
func (g *GridLayer) X() *GridLayer {
	if g == nil {
		return nil
	}
	g.x = true
	return g
}

// Y draws horizontal lines at the Y ticks.
func (g *GridLayer) Y() *GridLayer {
	if g == nil {
		return nil
	}
	g.y = true
	return g
}

func (*GridLayer) layer() {}

// AxisLayer draws an axis: tick labels and optionally the axis line.
// Create it with AxisLeft or AxisBottom.
type AxisLayer struct {
	left       bool
	ticks      int
	values     []float64
	times      []time.Time
	format     func(float64) string
	timeFormat func(time.Time) string
	rule       bool
}

// AxisLeft returns the Y axis, labelled left of the plot area.
func AxisLeft() *AxisLayer { return &AxisLayer{left: true} }

// AxisBottom returns the X axis, labelled below the plot area. On a category
// axis every category is a tick (labels that would overlap are thinned out).
func AxisBottom() *AxisLayer { return &AxisLayer{} }

// Ticks sets the approximate number of ticks (1 to 1024). Zero selects the
// default: one per 40 pixels of height on the Y axis, one per 90 pixels of
// width on the X axis, fewer when labels would overlap.
func (a *AxisLayer) Ticks(n int) *AxisLayer {
	if a == nil {
		return nil
	}
	a.ticks = n
	return a
}

// TickValues sets the ticks of a numeric axis explicitly. Labels that would
// overlap a previous one are left out.
func (a *AxisLayer) TickValues(v ...float64) *AxisLayer {
	if a == nil {
		return nil
	}
	a.values = v
	return a
}

// TickTimes sets the ticks of a time axis explicitly (for example the start,
// middle, and end of the domain).
func (a *AxisLayer) TickTimes(t ...time.Time) *AxisLayer {
	if a == nil {
		return nil
	}
	a.times = t
	return a
}

// Format sets the label format of a numeric axis (default: compact, with as
// many decimals as the tick step needs, as 0, 200, 1.2k).
func (a *AxisLayer) Format(f func(float64) string) *AxisLayer {
	if a == nil {
		return nil
	}
	a.format = f
	return a
}

// TimeFormat sets the label format of a time axis (default: by the calendar
// boundary each tick falls on, as 22:00, 23:00, 11-05, 01:00).
func (a *AxisLayer) TimeFormat(f func(time.Time) string) *AxisLayer {
	if a == nil {
		return nil
	}
	a.timeFormat = f
	return a
}

// Rule draws the axis line along the plot area.
func (a *AxisLayer) Rule() *AxisLayer {
	if a == nil {
		return nil
	}
	a.rule = true
	return a
}

func (*AxisLayer) layer() {}

// LinesLayer strokes series as lines. Create it with Lines.
type LinesLayer struct {
	series    []*Series
	curve     *Curve
	width     *float32
	points    *pointMode
	pointSize *float32
}

// Lines returns a layer drawing each series as a line, broken at missing
// values. Without series it draws the chart's own series (those given to Line,
// Area, Bar, or Sparkline).
func Lines(series ...*Series) *LinesLayer { return &LinesLayer{series: series} }

// Curve sets how points are joined (default Linear).
func (l *LinesLayer) Curve(c Curve) *LinesLayer {
	if l == nil {
		return nil
	}
	l.curve = &c
	return l
}

// LineWidth sets the line width in logical pixels (default 2).
func (l *LinesLayer) LineWidth(w float32) *LinesLayer {
	if l == nil {
		return nil
	}
	l.width = &w
	return l
}

// Points also draws a dot at every value. By default only isolated values (no
// value before or after them) get a dot, since a line cannot show them.
func (l *LinesLayer) Points() *LinesLayer {
	if l == nil {
		return nil
	}
	m := pointsAll
	l.points = &m
	return l
}

// NoPoints draws no dots at all, not even for isolated values.
func (l *LinesLayer) NoPoints() *LinesLayer {
	if l == nil {
		return nil
	}
	m := pointsNone
	l.points = &m
	return l
}

// PointSize sets the radius of the dots drawn by Points (default 3).
func (l *LinesLayer) PointSize(r float32) *LinesLayer {
	if l == nil {
		return nil
	}
	l.pointSize = &r
	return l
}

func (*LinesLayer) layer() {}

// AreasLayer fills the area below each series. Create it with Areas.
type AreasLayer struct {
	series       []*Series
	curve        *Curve
	opacity      *float32
	gradient     *bool
	bottomBase   bool
	areaGradient bool
}

// Areas returns a layer filling the area between each series and zero, clamped
// to the plot area. Without series it fills the chart's own series.
func Areas(series ...*Series) *AreasLayer { return &AreasLayer{series: series} }

// Curve sets how points are joined (default Linear).
func (a *AreasLayer) Curve(c Curve) *AreasLayer {
	if a == nil {
		return nil
	}
	a.curve = &c
	return a
}

// FillOpacity sets the opacity of the fill, 0 to 1 (default 0.25).
func (a *AreasLayer) FillOpacity(o float32) *AreasLayer {
	if a == nil {
		return nil
	}
	a.opacity = &o
	return a
}

// Gradient fades the fill from FillOpacity at the top of the plot to
// transparent at the bottom.
func (a *AreasLayer) Gradient() *AreasLayer {
	if a == nil {
		return nil
	}
	t := true
	a.gradient, a.areaGradient = &t, false
	return a
}

// BaselineBottom fills to the bottom of the plot instead of clamped zero.
func (a *AreasLayer) BaselineBottom() *AreasLayer {
	if a == nil {
		return nil
	}
	a.bottomBase = true
	return a
}

// GradientInArea fades from FillOpacity at the top of each series' area to
// transparent at its bottom, including the baseline and all segments. Bounds
// use the full path before clipping, as with an SVG object bounding box.
// Gradient and GradientInArea override each other; the last call wins.
func (a *AreasLayer) GradientInArea() *AreasLayer {
	if a == nil {
		return nil
	}
	t := true
	a.gradient, a.areaGradient = &t, true
	return a
}

func (*AreasLayer) layer() {}

// BarsLayer draws one series as bars from zero. Create it with Bars.
type BarsLayer struct {
	series []*Series
	until  []time.Time
	radius *float32
}

// Bars returns a layer drawing a series as bars: one per category on an
// XCategories chart, or one per time bucket on an XTime chart, from the X time
// to the matching Until time. Without a series it draws the chart's own series.
// Grouped and stacked bars are not supported: give one series.
func Bars(series ...*Series) *BarsLayer { return &BarsLayer{series: series} }

// Until sets the end of each time bucket: bar i spans from the X time i to
// ends[i].
func (b *BarsLayer) Until(ends []time.Time) *BarsLayer {
	if b == nil {
		return nil
	}
	b.until = ends
	return b
}

// Radius sets the corner radius of the bars (default 2).
func (b *BarsLayer) Radius(r float32) *BarsLayer {
	if b == nil {
		return nil
	}
	b.radius = &r
	return b
}

func (*BarsLayer) layer() {}

// PointsLayer draws a dot at every value of each series. Create it with Points.
type PointsLayer struct {
	series []*Series
	size   *float32
}

// Points returns a layer of dots. Without series it draws the chart's own
// series.
func Points(series ...*Series) *PointsLayer { return &PointsLayer{series: series} }

// Size sets the dot radius (default 3).
func (p *PointsLayer) Size(r float32) *PointsLayer {
	if p == nil {
		return nil
	}
	p.size = &r
	return p
}

func (*PointsLayer) layer() {}

// HighlightLayer marks the hovered or keyboard-highlighted point. Create it
// with Highlight.
type HighlightLayer struct{ pointSize *float32 }

// Highlight returns a layer marking the point under the pointer (or chosen with
// the keyboard): a vertical line and a dot on each series, or a shaded band on
// category and time-bucket charts.
func Highlight() *HighlightLayer { return &HighlightLayer{} }

// PointSize sets the colored dot radius in logical pixels (default 3.5).
// The background ring extends 1.5 pixels beyond it. Category and time-bucket
// charts draw a band instead and ignore this option.
func (h *HighlightLayer) PointSize(r float32) *HighlightLayer {
	if h == nil {
		return nil
	}
	h.pointSize = &r
	return h
}

func (*HighlightLayer) layer() {}

// TooltipLayer shows the hovered or keyboard-highlighted point's values next
// to the anchor point in a pass-through core.Overlay. Create it with Tooltip.
type TooltipLayer struct {
	sort       Order
	timeFormat func(time.Time) string
	content    func(cx *core.Cx, h Hover) core.Element
}

// Tooltip returns a layer showing a tooltip for the hovered point: a card with
// the formatted x as the title and one row per visible series (color, name,
// value; missing values are left out). It is a pass-through overlay beside the
// point that flips horizontally at the window edge. A chart uses its last
// Tooltip layer, so one added to a ready-made chart replaces the preset's.
func Tooltip() *TooltipLayer { return &TooltipLayer{} }

// Sort orders the rows by value (missing values last).
func (t *TooltipLayer) Sort(o Order) *TooltipLayer {
	if t == nil {
		return nil
	}
	t.sort = o
	return t
}

// TimeFormat formats the tooltip title on an XTime chart (default: by the tick
// interval, as 11-10 09:30). It changes only the tooltip and Hover.Label, not
// the axis or the semantic summary.
func (t *TooltipLayer) TimeFormat(f func(time.Time) string) *TooltipLayer {
	if t == nil {
		return nil
	}
	t.timeFormat = f
	return t
}

// Content replaces what the tooltip card shows; the card itself (background,
// border, corners, padding, shadow) stays. Call DefaultTooltip to include or
// extend the default title and rows.
func (t *TooltipLayer) Content(fn func(cx *core.Cx, h Hover) core.Element) *TooltipLayer {
	if t == nil {
		return nil
	}
	t.content = fn
	return t
}

func (*TooltipLayer) layer() {}

// BrushLayer draws the selection while brushing. Create it with Brush.
type BrushLayer struct{}

// Brush returns the layer drawing the brushed range. Brushing itself is enabled
// by XYChart.OnBrush; without a Brush layer the selection is drawn on top of
// all layers.
func Brush() *BrushLayer { return &BrushLayer{} }

func (*BrushLayer) layer() {}

// DrawLayer paints custom content with the chart's scales. Create it with Draw.
type DrawLayer struct {
	fn  func(p *core.Painter, s Scales)
	hit func(s Scales, x, y float32) (int, bool)
}

// Draw returns a layer calling fn to paint, with the scales of the chart
// (for example, a threshold line: p.StrokeLine(s.Left(), s.Y(v), s.Right(), s.Y(v), ...)).
// fn runs on every frame the chart is drawn; keep it free of side effects.
func Draw(fn func(p *core.Painter, s Scales)) *DrawLayer { return &DrawLayer{fn: fn} }

// Hit replaces the chart's hover lookup: fn returns the index of the X data
// point at canvas position (x, y), or false for none.
func (d *DrawLayer) Hit(fn func(s Scales, x, y float32) (index int, ok bool)) *DrawLayer {
	if d == nil {
		return nil
	}
	d.hit = fn
	return d
}

func (*DrawLayer) layer() {}

// classifyAndFreezeLayer is the single closed-set dispatch point for Layer
// values across Layers/Add filtering and Element snapshot freezing.
//
// When seriesMap is nil (classify-only mode, used by nonNilLayers), valid
// non-nil built-in layers are returned untouched so shared *Series pointer
// identity across layers stays intact until Element() freezes the full chart
// snapshot. When seriesMap is non-nil (freeze mode, used by Element), each
// built-in layer is deep-cloned using seriesMap so shared *Series pointers
// resolve to identical cloned pointers while isolating post-Element mutations.
//
// Nil interfaces and typed-nil built-in layer pointers are dropped without
// reflection. Unknown or externally wrapped Layer implementations (including
// typed-nil wrappers) are wrapped as invalidLayer without calling any methods
// on them; an existing invalidLayer is returned as-is to preserve its original
// type name.
func classifyAndFreezeLayer(l Layer, seriesMap map[*Series]*Series) (Layer, bool) {
	switch v := l.(type) {
	case nil:
		return nil, false
	case *GridLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		cp := *v
		return &cp, true
	case *AxisLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		return cloneAxisLayer(v), true
	case *LinesLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		return cloneLinesLayer(v, seriesMap), true
	case *AreasLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		return cloneAreasLayer(v, seriesMap), true
	case *BarsLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		return cloneBarsLayer(v, seriesMap), true
	case *PointsLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		return clonePointsLayer(v, seriesMap), true
	case *HighlightLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		return &HighlightLayer{pointSize: clonePtr(v.pointSize)}, true
	case *TooltipLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		cp := *v
		return &cp, true
	case *BrushLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		cp := *v
		return &cp, true
	case *DrawLayer:
		if v == nil {
			return nil, false
		}
		if seriesMap == nil {
			return v, true
		}
		cp := *v
		return &cp, true
	case invalidLayer:
		return v, true
	default:
		return invalidLayer{typeName: fmt.Sprintf("%T", l)}, true
	}
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneSeries(s *Series, seriesMap map[*Series]*Series) *Series {
	if s == nil {
		return nil
	}
	if cp, ok := seriesMap[s]; ok {
		return cp
	}
	cp := &Series{
		name:   s.name,
		values: slices.Clone(s.values),
		color:  s.color,
		hasCol: s.hasCol,
	}
	seriesMap[s] = cp
	return cp
}

func cloneSeriesSlice(list []*Series, seriesMap map[*Series]*Series) []*Series {
	if list == nil {
		return nil
	}
	out := make([]*Series, len(list))
	for i, s := range list {
		out[i] = cloneSeries(s, seriesMap)
	}
	return out
}

func cloneAxisLayer(a *AxisLayer) *AxisLayer {
	return &AxisLayer{
		left:       a.left,
		ticks:      a.ticks,
		values:     slices.Clone(a.values),
		times:      slices.Clone(a.times),
		format:     a.format,
		timeFormat: a.timeFormat,
		rule:       a.rule,
	}
}

func cloneLinesLayer(l *LinesLayer, seriesMap map[*Series]*Series) *LinesLayer {
	return &LinesLayer{
		series:    cloneSeriesSlice(l.series, seriesMap),
		curve:     clonePtr(l.curve),
		width:     clonePtr(l.width),
		points:    clonePtr(l.points),
		pointSize: clonePtr(l.pointSize),
	}
}

func cloneAreasLayer(a *AreasLayer, seriesMap map[*Series]*Series) *AreasLayer {
	return &AreasLayer{
		series:       cloneSeriesSlice(a.series, seriesMap),
		curve:        clonePtr(a.curve),
		opacity:      clonePtr(a.opacity),
		gradient:     clonePtr(a.gradient),
		bottomBase:   a.bottomBase,
		areaGradient: a.areaGradient,
	}
}

func cloneBarsLayer(b *BarsLayer, seriesMap map[*Series]*Series) *BarsLayer {
	return &BarsLayer{
		series: cloneSeriesSlice(b.series, seriesMap),
		until:  slices.Clone(b.until),
		radius: clonePtr(b.radius),
	}
}

func clonePointsLayer(p *PointsLayer, seriesMap map[*Series]*Series) *PointsLayer {
	return &PointsLayer{
		series: cloneSeriesSlice(p.series, seriesMap),
		size:   clonePtr(p.size),
	}
}
