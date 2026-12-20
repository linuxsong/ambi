package chart

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/ui"
)

// XYChart is a chart with X and Y axes: the container of layers that
// XY, Line, Area, Bar and Sparkline return. It is a component: put it in
// .Child(...). Options are chained; the X data is set with one of XTime,
// XValues and XCategories (without any, X is the point index). Times are
// labelled in time.Local.
//
// The chart is one semantic node with role RoleChart, focusable when it
// has a Highlight or Tooltip layer, OnClick or OnBrush: the arrow keys,
// Home and End highlight a point and its values become the node's Value;
// Agents do the same with the action chart.point (argument: the index).
// OnClick and OnBrush run as handlers of the view showing the chart,
// including the usual notification rules for [ui.Observed] views.
//
// With Legend, legend entries are toggle buttons (Checked is true while the
// series is visible): clicking one shows only that series (clicking it again
// shows all), Cmd- or Shift-clicking one hides or shows just that series (at
// least one stays visible). Hidden series are not drawn and are left out of
// the Y range, the tooltip, Hover and the summary. Enter, Space and the Agent
// actions activate or toggle on an entry (legend/<i>) work as a plain click,
// as does the action chart.legend (argument: the entry index) on the chart;
// both need only the interact capability. The choice is kept while the set of
// series names stays the same.
type XYChart struct {
	ui.ComponentBase
	id string

	xKind  xKind
	xs     []float64
	times  []time.Time
	cats   []string
	series []*Series // the chart's own series (ready-made charts)
	layers []Layer

	xDomain     *[2]float64
	xTimeDomain *[2]time.Time
	yDomain     *[2]float64
	yFromZero   bool
	yMin        *float64
	yInclude    []float64

	height  float32
	fill    bool
	padding *[4]float32
	legend  Position
	colors  []ui.Color
	title   string
	label   string
	private bool
	spark   bool // Sparkline: series 0 is named after the label

	xFormat     func(float64) string
	xTimeFormat func(time.Time) string
	yFormat     func(float64) string

	onClick func(cx *ui.Cx, h Hover)
	onBrush func(cx *ui.Cx, r Range)

	// Layer defaults (nil: not set).
	curve       *Curve
	lineWidth   *float32
	points      *pointMode
	pointSize   *float32
	fillOpacity *float32
	gradient    *bool
	barRadius   *float32
	until       []time.Time

	view *xyView // the child view of the last Build (tests)
}

type xKind uint8

const (
	xIndex xKind = iota // no X data: the point index
	xNumber
	xTime
	xCategory
)

// XY returns an empty chart container; add layers with Layers. id is the
// element ID of the chart.
func XY(id string) *XYChart { return &XYChart{id: id, height: 200} }

// XTime sets time X values (ascending for the fastest hover lookup).
func (c *XYChart) XTime(t []time.Time) *XYChart { c.xKind, c.times = xTime, t; return c }

// XValues sets numeric X values.
func (c *XYChart) XValues(v []float64) *XYChart { c.xKind, c.xs = xNumber, v; return c }

// XCategories sets category X values: one band per category.
func (c *XYChart) XCategories(names []string) *XYChart { c.xKind, c.cats = xCategory, names; return c }

// XTimeDomain sets the X domain of an XTime chart (default: the data's
// range, including the bucket ends of time-bucket bars). To zoom, set the
// domain and keep the data: points outside it are clipped at the plot
// edges and left out of the default Y range, hover, keyboard navigation
// and the summary ("12 of 60 points").
func (c *XYChart) XTimeDomain(from, to time.Time) *XYChart {
	c.xTimeDomain = &[2]time.Time{from, to}
	return c
}

// XDomain sets the X domain of a numeric chart (default: the data's
// range); zooming works as with XTimeDomain. Both bounds must be finite.
func (c *XYChart) XDomain(from, to float64) *XYChart { c.xDomain = &[2]float64{from, to}; return c }

// YDomain sets the Y domain (default: the data's range, extended to round
// tick values). Both bounds must be finite.
func (c *XYChart) YDomain(from, to float64) *XYChart { c.yDomain = &[2]float64{from, to}; return c }

// YMin fixes the lower Y bound while the upper bound follows visible data
// and YInclude, rounded up when an axis or grid is shown. If no value is
// above v, the upper bound starts at v + max(1, abs(v)*0.1). Values below
// v are clipped but remain available in tooltips and the semantic value.
// v must be finite. YDomain takes precedence.
func (c *XYChart) YMin(v float64) *XYChart { c.yMin = &v; return c }

// YFromZero includes zero in the default Y domain.
func (c *XYChart) YFromZero() *XYChart { c.yFromZero = true; return c }

// YInclude makes the default Y domain include the values (a threshold line
// drawn with Draw stays visible when the data is lower). YDomain wins.
func (c *XYChart) YInclude(v ...float64) *XYChart { c.yInclude = append(c.yInclude, v...); return c }

// Height sets the chart's height in logical pixels, including its title
// and legend (default 200; 24 for Sparkline).
func (c *XYChart) Height(px float32) *XYChart { c.height, c.fill = px, false; return c }

// FillHeight makes the chart take the remaining height of a column parent
// (Grow(1)) instead of a fixed height.
func (c *XYChart) FillHeight() *XYChart { c.fill = true; return c }

// Padding sets the space between the canvas edges and the plot area, in
// logical pixels (default: measured from the axis labels).
func (c *XYChart) Padding(top, right, bottom, left float32) *XYChart {
	c.padding = &[4]float32{top, right, bottom, left}
	return c
}

// Legend shows a legend of the series at Top, Bottom or Right.
func (c *XYChart) Legend(p Position) *XYChart { c.legend = p; return c }

// Colors replaces the default palette (see Palette); series take colors in
// order, unless set with Series.Color.
func (c *XYChart) Colors(colors ...ui.Color) *XYChart { c.colors = colors; return c }

// XFormat sets how numeric x values are written on the axis and in the
// tooltip.
func (c *XYChart) XFormat(f func(float64) string) *XYChart { c.xFormat = f; return c }

// XTimeFormat sets how time x values are written on the axis and in the
// tooltip.
func (c *XYChart) XTimeFormat(f func(time.Time) string) *XYChart { c.xTimeFormat = f; return c }

// YFormat sets how y values are written: on the axis, in the tooltip, in
// the Agent summary and in the highlighted point's Value.
func (c *XYChart) YFormat(f func(float64) string) *XYChart { c.yFormat = f; return c }

// Title shows a title above the chart; it is also the chart's semantic
// label (unless Label is set).
func (c *XYChart) Title(s string) *XYChart { c.title = s; return c }

// Label sets the chart's semantic label (what screen readers and Agents
// read) without showing a title. A Sparkline's series is named after it.
func (c *XYChart) Label(s string) *XYChart { c.label = s; return c }

// Private marks the chart private: Agent sessions below Sensitive
// get neither its summary nor its values, and screenshots mask it.
func (c *XYChart) Private() *XYChart { c.private = true; return c }

// Layers replaces the chart's layers, ignoring nil layers.
func (c *XYChart) Layers(layers ...Layer) *XYChart {
	c.layers = nonNilLayers(layers)
	return c
}

// Add appends layers (a ready-made chart keeps its preset layers).
func (c *XYChart) Add(layers ...Layer) *XYChart {
	c.layers = append(c.layers, nonNilLayers(layers)...)
	return c
}

func nonNilLayers(layers []Layer) []Layer {
	isNil := func(l Layer) bool {
		v := reflect.ValueOf(l)
		return l == nil || v.Kind() == reflect.Pointer && v.IsNil()
	}
	if slices.ContainsFunc(layers, isNil) {
		return slices.DeleteFunc(slices.Clone(layers), isNil)
	}
	return layers
}

// OnClick runs fn when a point is clicked (pressing and releasing without
// moving 4 pixels), or Enter is pressed while a point is highlighted with
// the keyboard.
func (c *XYChart) OnClick(fn func(cx *ui.Cx, h Hover)) *XYChart { c.onClick = fn; return c }

// OnBrush enables brushing: dragging across the plot area selects an X
// range, passed to fn on release (Escape cancels). Agents select a range
// with the action chart.brush.
func (c *XYChart) OnBrush(fn func(cx *ui.Cx, r Range)) *XYChart { c.onBrush = fn; return c }

// Curve sets the default curve of Lines and Areas layers.
func (c *XYChart) Curve(cv Curve) *XYChart { c.curve = &cv; return c }

// LineWidth sets the default line width of Lines layers.
func (c *XYChart) LineWidth(w float32) *XYChart { c.lineWidth = &w; return c }

// Points makes Lines layers draw a dot at every value. By default they
// mark only isolated values (no value before or after them), which a line
// cannot show.
func (c *XYChart) Points() *XYChart { m := pointsAll; c.points = &m; return c }

// NoPoints makes Lines layers draw no dots at all, not even for isolated
// values.
func (c *XYChart) NoPoints() *XYChart { m := pointsNone; c.points = &m; return c }

// pointMode is how a Lines layer draws dots.
type pointMode uint8

const (
	pointsIsolated pointMode = iota // only values without a neighbor (default)
	pointsAll
	pointsNone
)

// PointSize sets the default dot radius of Lines (with points) and Points
// layers.
func (c *XYChart) PointSize(r float32) *XYChart { c.pointSize = &r; return c }

// FillOpacity sets the default fill opacity of Areas layers.
func (c *XYChart) FillOpacity(o float32) *XYChart { c.fillOpacity = &o; return c }

// Gradient makes Areas layers fade to transparent at the bottom.
func (c *XYChart) Gradient() *XYChart { t := true; c.gradient = &t; return c }

// BarRadius sets the default corner radius of Bars layers.
func (c *XYChart) BarRadius(r float32) *XYChart { c.barRadius = &r; return c }

// Until sets the default bucket ends of Bars layers on an XTime chart.
func (c *XYChart) Until(ends []time.Time) *XYChart { c.until = ends; return c }

// Area adds an Areas layer of the chart's own series below its first
// Lines layer (Sparkline("cpu", cpu).Area()).
func (c *XYChart) Area() *XYChart {
	for i, l := range c.layers {
		if _, ok := l.(*LinesLayer); ok {
			c.layers = append(c.layers[:i], append([]Layer{Areas()}, c.layers[i:]...)...)
			return c
		}
	}
	c.layers = append(c.layers, Areas())
	return c
}

// Build implements ui.ComponentBase.
func (c *XYChart) Build(cx *ui.Cx) ui.Element {
	m, err := c.resolveWithStrings(cx.Theme(), stringsFor(cx.App()))
	if err != nil {
		return ui.Fail(err)
	}
	m.owner = cx.Handle()
	child := ui.KeyedState[chartView[*xyView]](cx, c.id)
	return child.bind(func(shown *xyView) *xyView {
		v := new(xyView)
		if shown != nil {
			*v = *shown
		}
		v.set(m)
		c.view = v
		return v
	})
}

func (c *XYChart) errorf(format string, args ...any) error {
	return fmt.Errorf("chart %q: "+format, append([]any{c.id}, args...)...)
}

// model is a chart resolved for drawing: X data as numbers, series with
// colors, layers with their effective styles.
type model struct {
	id       string
	kind     xKind
	n        int
	xs       []float64   // x values: numbers, Unix ms, or indices
	times    []time.Time // XTime
	cats     []string
	maxEnds  []float64   // latest end per X for the shared domain (Unix ms)
	endTimes []time.Time // first Bars layer for index-only selection
	sorted   bool        // xs ascending without NaN
	buckets  bool        // hover by time bucket
	band     bool        // hover by category band

	xDomain   *[2]float64
	yDomain   *[2]float64
	yFromZero bool
	yMin      *float64
	yInclude  []float64
	barsZero  bool // a Bars layer: Y includes zero

	// Points inside the X domain: indices vis0 to vis1-1 of sorted data;
	// scanXs is xs with the points outside it set to NaN (unsorted data).
	vis0, vis1 int
	scanXs     []float64

	series []*rseries
	layers []rlayer

	padding *[4]float32
	legend  Position
	title   string
	label   string // semantic label
	height  float32
	fill    bool
	private bool

	xFormat     func(float64) string
	xTimeFormat func(time.Time) string
	yFormat     func(float64) string

	onClick   func(cx *ui.Cx, h Hover)
	onBrush   func(cx *ui.Cx, r Range)
	owner     *ui.Handle
	tooltip   *TooltipLayer
	highlight bool
	hit       func(s Scales, x, y float32) (int, bool)
	brushDraw bool // a Brush layer draws the selection

	th       themeColors
	strings  *Strings
	summary  string
	titleFmt func(time.Time) string // titles of XTime points (summary, Value)
	tipFmt   func(time.Time) string // tooltip titles (Tooltip().TimeFormat)
	hidden   []string               // names of series hidden with the legend
	isolated bool                   // a Lines layer marks isolated points
}

type themeColors struct {
	text, muted, border, accent, surface, bg ui.Color
}

func themeOf(th *ui.Theme) themeColors {
	return themeColors{th.Text, th.TextMuted, th.Border, th.Accent, th.Surface, th.Background}
}

// rseries is a series resolved for drawing.
type rseries struct {
	legendIndex int // first appearance of this Series across all XY layers
	name        string
	values      []float64 // len n, NaN padded
	color       ui.Color
}

type layerKind uint8

const (
	kGrid layerKind = iota
	kAxis
	kLines
	kAreas
	kBars
	kPoints
	kHighlight
	kTooltip
	kBrush
	kDraw
)

// rlayer is a layer with its effective style.
type rlayer struct {
	kind         layerKind
	series       []*rseries
	grid         *GridLayer
	axis         *AxisLayer
	draw         *DrawLayer
	curve        Curve
	width        float32
	points       bool
	pointSize    float32
	opacity      float32
	gradient     bool
	bottomBase   bool
	areaGradient bool
	radius       float32
	ends         []time.Time // this Bars layer's effective Until snapshot
	isolated     bool        // a Lines layer without points has isolated points to mark
	noMarks      bool        // a Lines layer with NoPoints: no isolated markers either
}

// pointsOption names the option that set m, for errors.
func pointsOption(m *pointMode) string {
	if m != nil && *m == pointsNone {
		return "NoPoints"
	}
	return "Points"
}

func pick[T any](layer, chart *T, def T) T {
	if layer != nil {
		return *layer
	}
	if chart != nil {
		return *chart
	}
	return def
}

// resolve checks the options and resolves the chart for drawing with the
// default English summary strings.
func (c *XYChart) resolve(th *ui.Theme) (*model, error) {
	return c.resolveWithStrings(th, &defaultStringsValue)
}

func (c *XYChart) resolveWithStrings(th *ui.Theme, strs *Strings) (*model, error) {
	if strs == nil {
		strs = &defaultStringsValue
	}
	m := &model{id: c.id, kind: c.xKind, cats: c.cats, times: c.times, yDomain: c.yDomain, yFromZero: c.yFromZero, yMin: c.yMin,
		yInclude: c.yInclude, padding: c.padding, legend: c.legend, title: c.title, label: c.title, height: c.height,
		fill: c.fill, private: c.private,
		xFormat: c.xFormat, xTimeFormat: c.xTimeFormat, yFormat: c.yFormat, onClick: c.onClick, onBrush: c.onBrush,
		th: themeOf(th), strings: strs}
	if c.label != "" {
		m.label = c.label
	}
	if c.yDomain != nil && (!finite64(c.yDomain[0]) || !finite64(c.yDomain[1])) {
		return nil, c.errorf("YDomain must be finite")
	}
	if c.yMin != nil && !finite64(*c.yMin) {
		return nil, c.errorf("YMin must be finite")
	}
	if err := c.checkX(); err != nil {
		return nil, err
	}
	// Which layers use the chart-level defaults.
	var has [kDraw + 1]bool
	pointsLayer := false
	for _, l := range c.layers {
		switch l := l.(type) {
		case *GridLayer:
			has[kGrid] = true
		case *AxisLayer:
			has[kAxis] = true
			if err := c.checkAxis(l); err != nil {
				return nil, err
			}
		case *LinesLayer:
			has[kLines] = true
		case *AreasLayer:
			has[kAreas] = true
		case *BarsLayer:
			has[kBars] = true
		case *PointsLayer:
			has[kPoints], pointsLayer = true, true
		case *HighlightLayer:
			has[kHighlight] = true
		case *TooltipLayer:
			has[kTooltip] = true
			if l.timeFormat != nil && c.xKind != xTime {
				return nil, c.errorf("Tooltip: TimeFormat needs XTime")
			}
		case *BrushLayer:
			has[kBrush] = true
		case *DrawLayer:
			has[kDraw] = true
		default:
			return nil, c.errorf("unknown layer %T", l)
		}
	}
	unused := func(opt string, set bool, layers string, ok bool) error {
		if set && !ok {
			return c.errorf("%s has no effect: no %s layer", opt, layers)
		}
		return nil
	}
	for _, e := range []error{
		unused("Curve", c.curve != nil, "Lines or Areas", has[kLines] || has[kAreas]),
		unused("LineWidth", c.lineWidth != nil, "Lines", has[kLines]),
		unused(pointsOption(c.points), c.points != nil, "Lines", has[kLines]),
		unused("PointSize", c.pointSize != nil, "Lines or Points", has[kLines] || pointsLayer),
		unused("FillOpacity", c.fillOpacity != nil, "Areas", has[kAreas]),
		unused("Gradient", c.gradient != nil, "Areas", has[kAreas]),
		unused("BarRadius", c.barRadius != nil, "Bars", has[kBars]),
		unused("Until", c.until != nil, "Bars", has[kBars]),
	} {
		if e != nil {
			return nil, e
		}
	}
	if has[kBrush] && c.onBrush == nil {
		return nil, c.errorf("Brush has no effect: no OnBrush")
	}

	// X data.
	switch c.xKind {
	case xTime:
		m.n = len(c.times)
		m.xs = make([]float64, m.n)
		for i, t := range c.times {
			m.xs[i] = scale.UnixMs(t)
		}
	case xNumber:
		m.n, m.xs = len(c.xs), c.xs
	case xCategory:
		m.n = len(c.cats)
		m.band = true
	}
	if c.xKind == xIndex {
		for _, s := range c.allSeries() {
			m.n = max(m.n, len(s.values))
		}
	}
	if c.xKind == xIndex || c.xKind == xCategory {
		m.xs = make([]float64, m.n)
		for i := range m.xs {
			m.xs[i] = float64(i)
		}
	}
	m.sorted = true
	for i, x := range m.xs {
		if !finite64(x) || i > 0 && x < m.xs[i-1] {
			m.sorted = false
			break
		}
	}
	if c.xDomain != nil {
		m.xDomain = c.xDomain
	}
	if c.xTimeDomain != nil {
		m.xDomain = &[2]float64{scale.UnixMs(c.xTimeDomain[0]), scale.UnixMs(c.xTimeDomain[1])}
	}

	// Series and colors, in order of first appearance.
	palette := c.colors
	if len(palette) == 0 {
		palette = defaultPalette(th)
	}
	byPtr := map[*Series]*rseries{}
	resolveSeries := func(list []*Series) []*rseries {
		if len(list) == 0 {
			list = c.series
		}
		var out []*rseries
		for _, s := range list {
			if s == nil {
				continue
			}
			r := byPtr[s]
			if r == nil {
				r = &rseries{legendIndex: len(m.series), name: s.name, values: make([]float64, m.n)}
				if c.spark && len(c.series) > 0 && s == c.series[0] {
					r.name = "value"
					if c.label != "" {
						r.name = c.label
					}
				}
				for i := range r.values {
					r.values[i] = s.at(i)
				}
				r.color = palette[len(m.series)%len(palette)]
				if s.hasCol {
					r.color = s.color
				}
				byPtr[s] = r
				m.series = append(m.series, r)
			}
			out = append(out, r)
		}
		return out
	}
	for _, l := range c.layers {
		var r rlayer
		switch l := l.(type) {
		case *GridLayer:
			r = rlayer{kind: kGrid, grid: l}
		case *AxisLayer:
			r = rlayer{kind: kAxis, axis: l}
		case *LinesLayer:
			r = rlayer{kind: kLines, series: resolveSeries(l.series), curve: pick(l.curve, c.curve, Linear),
				width: pick(l.width, c.lineWidth, 2), pointSize: pick(l.pointSize, c.pointSize, 3)}
			mode := pick(l.points, c.points, pointsIsolated)
			r.points, r.noMarks = mode == pointsAll, mode == pointsNone
			r.isolated = mode == pointsIsolated && hasIsolated(r.series)
		case *AreasLayer:
			r = rlayer{kind: kAreas, series: resolveSeries(l.series), curve: pick(l.curve, c.curve, Linear),
				opacity: pick(l.opacity, c.fillOpacity, 0.25), gradient: pick(l.gradient, c.gradient, false),
				bottomBase: l.bottomBase, areaGradient: l.areaGradient}
		case *BarsLayer:
			r = rlayer{kind: kBars, series: resolveSeries(l.series), radius: pick(l.radius, c.barRadius, 2)}
			if len(r.series) > 1 {
				return nil, c.errorf("Bars draws one series, got %d (grouped and stacked bars are not supported)", len(r.series))
			}
			ends := l.until
			if ends == nil {
				ends = c.until
			}
			switch {
			case ends != nil && c.xKind != xTime:
				return nil, c.errorf("Until needs XTime")
			case c.xKind == xTime && ends == nil:
				return nil, c.errorf("Bars on an XTime chart needs Until (the bucket ends)")
			case c.xKind == xNumber || c.xKind == xIndex:
				return nil, c.errorf("Bars needs XCategories, or XTime with Until")
			}
			if ends != nil {
				r.ends = slices.Clone(ends[:min(len(ends), m.n)])
				if !m.buckets {
					m.buckets = true
					m.endTimes = r.ends
					m.maxEnds = make([]float64, m.n)
					for i := range m.maxEnds {
						m.maxEnds[i] = math.NaN()
					}
				}
				for i, end := range r.ends {
					if ms := scale.UnixMs(end); math.IsNaN(m.maxEnds[i]) || ms > m.maxEnds[i] {
						m.maxEnds[i] = ms
					}
				}
			}
			m.barsZero = true
		case *PointsLayer:
			r = rlayer{kind: kPoints, series: resolveSeries(l.series), pointSize: pick(l.size, c.pointSize, 3)}
		case *HighlightLayer:
			r = rlayer{kind: kHighlight, pointSize: pick(l.pointSize, nil, 3.5)}
			m.highlight = true
		case *TooltipLayer:
			r = rlayer{kind: kTooltip}
			m.tooltip = l // the last one wins (a customized one added to a preset)
		case *BrushLayer:
			r = rlayer{kind: kBrush}
			m.brushDraw = true
		case *DrawLayer:
			r = rlayer{kind: kDraw, draw: l}
			if m.hit == nil && l.hit != nil {
				m.hit = l.hit
			}
		default:
			continue
		}
		m.layers = append(m.layers, r)
	}
	if m.kind == xTime {
		lo, hi := m.xExtent()
		ts := scale.NewTime(scale.FromUnixMs(lo, time.Local), scale.FromUnixMs(hi, time.Local), 0, 1, nil)
		m.titleFmt = ts.TitleFormat(6)
		if c.xTimeFormat != nil {
			m.titleFmt = c.xTimeFormat
		}
		m.tipFmt = m.titleFmt
		if m.tooltip != nil && m.tooltip.timeFormat != nil {
			m.tipFmt = m.tooltip.timeFormat
		}
	}
	m.visibleRange()
	for _, l := range m.layers {
		if l.kind == kLines && !l.points && l.isolated {
			m.isolated = true
		}
	}
	m.summary = m.describe()
	return m, nil
}

// visibleRange finds the points inside the X domain (all without one).
func (m *model) visibleRange() {
	m.vis0, m.vis1, m.scanXs = 0, m.n, nil
	if m.xDomain == nil {
		return
	}
	if !m.sorted {
		m.scanXs = make([]float64, m.n)
		for i, x := range m.xs {
			m.scanXs[i] = math.NaN()
			if m.visible(i) {
				m.scanXs[i] = x
			}
		}
		return
	}
	for m.vis0 < m.n && !m.visible(m.vis0) {
		m.vis0++
	}
	for m.vis1 > m.vis0 && !m.visible(m.vis1-1) {
		m.vis1--
	}
}

// visible reports whether point i is inside the X domain: its x, or for a
// time bucket any part of the bucket.
func (m *model) visible(i int) bool {
	if m.xDomain == nil {
		return true
	}
	lo, hi := min(m.xDomain[0], m.xDomain[1]), max(m.xDomain[0], m.xDomain[1])
	x := m.xs[i]
	if m.buckets && !math.IsNaN(m.maxEnds[i]) {
		return x < hi && m.maxEnds[i] > lo
	}
	return x >= lo && x <= hi
}

// count returns the number of points inside the X domain.
func (m *model) count() int {
	if m.xDomain == nil {
		return m.n
	}
	if m.sorted && !m.buckets {
		return m.vis1 - m.vis0
	}
	k := 0
	for i := range m.n {
		if m.visible(i) {
			k++
		}
	}
	return k
}

// withHidden returns the model without the selected series (hidden with the
// legend): not drawn, not in the Y range, tooltip, Hover or summary.
func (m *model) withHidden(hidden map[int]bool) *model {
	if len(hidden) == 0 {
		return m
	}
	c := *m
	keep := func(list []*rseries) []*rseries {
		var out []*rseries
		for _, s := range list {
			if !hidden[s.legendIndex] {
				out = append(out, s)
			}
		}
		return out
	}
	c.series = keep(m.series)
	c.layers = make([]rlayer, len(m.layers))
	c.isolated = false
	for i, l := range m.layers {
		l.series = keep(l.series)
		if l.kind == kLines && !l.points && !l.noMarks {
			l.isolated = hasIsolated(l.series)
			c.isolated = c.isolated || l.isolated
		}
		c.layers[i] = l
	}
	c.hidden = nil
	for _, s := range m.series {
		if hidden[s.legendIndex] {
			c.hidden = append(c.hidden, s.name)
		}
	}
	c.summary = c.describe()
	return &c
}

// xExtent returns the X domain: the XDomain/XTimeDomain option, or the
// range of the data including bucket ends. An empty chart gives [0, 1].
func (m *model) xExtent() (lo, hi float64) {
	if m.xDomain != nil {
		return m.xDomain[0], m.xDomain[1]
	}
	lo, hi = math.Inf(1), math.Inf(-1)
	for i, x := range m.xs {
		if !finite64(x) {
			continue
		}
		lo, hi = min(lo, x), max(hi, x)
		if m.buckets && finite64(m.maxEnds[i]) {
			hi = max(hi, m.maxEnds[i])
		}
	}
	if lo > hi {
		return 0, 1
	}
	return lo, hi
}

func (c *XYChart) allSeries() []*Series {
	out := append([]*Series(nil), c.series...)
	for _, l := range c.layers {
		switch l := l.(type) {
		case *LinesLayer:
			out = append(out, l.series...)
		case *AreasLayer:
			out = append(out, l.series...)
		case *BarsLayer:
			out = append(out, l.series...)
		case *PointsLayer:
			out = append(out, l.series...)
		}
	}
	var res []*Series
	for _, s := range out {
		if s != nil {
			res = append(res, s)
		}
	}
	return res
}

// checkX rejects domain and format options that do not fit the X data.
func (c *XYChart) checkX() error {
	switch {
	case c.xTimeDomain != nil && c.xKind != xTime:
		return c.errorf("XTimeDomain needs XTime")
	case c.xDomain != nil && c.xKind == xTime:
		return c.errorf("XDomain does not apply to XTime (use XTimeDomain)")
	case c.xDomain != nil && c.xKind == xCategory:
		return c.errorf("XDomain does not apply to XCategories")
	case c.xDomain != nil && (!finite64(c.xDomain[0]) || !finite64(c.xDomain[1])):
		return c.errorf("XDomain must be finite")
	case c.xTimeFormat != nil && c.xKind != xTime:
		return c.errorf("XTimeFormat needs XTime")
	case c.xFormat != nil && c.xKind == xTime:
		return c.errorf("XFormat does not apply to XTime (use XTimeFormat)")
	case c.xFormat != nil && c.xKind == xCategory:
		return c.errorf("XFormat does not apply to XCategories")
	}
	return nil
}

// checkAxis rejects axis options that do not fit the axis.
func (c *XYChart) checkAxis(a *AxisLayer) error {
	name, timeAxis, catAxis := "AxisBottom", c.xKind == xTime, c.xKind == xCategory
	if a.left {
		name, timeAxis, catAxis = "AxisLeft", false, false
	}
	switch {
	case a.ticks < 0 || a.ticks > maxTickCount:
		return c.errorf("%s: Ticks must be between 0 and %d, got %d", name, maxTickCount, a.ticks)
	case (a.times != nil || a.timeFormat != nil) && !timeAxis:
		return c.errorf("%s: TickTimes and TimeFormat need a time axis", name)
	case (a.values != nil || a.format != nil) && timeAxis:
		return c.errorf("%s: TickValues and Format do not apply to a time axis (use TickTimes, TimeFormat)", name)
	case (a.values != nil || a.format != nil || a.ticks != 0) && catAxis:
		return c.errorf("%s: a category axis has one tick per category (Ticks, TickValues and Format do not apply)", name)
	}
	return nil
}

func (m *model) resolvedStrings() *Strings {
	if m.strings != nil {
		return m.strings
	}
	return &defaultStringsValue
}

func (m *model) missing() string {
	return m.resolvedStrings().Missing
}

// xLabel formats x value i for the tooltip title and the summary.
func (m *model) xLabel(i int) string {
	switch m.kind {
	case xCategory:
		if i < len(m.cats) {
			return m.cats[i]
		}
		return ""
	case xTime:
		return m.timeLabel(i, m.titleFmt, m.endTimes)
	}
	if m.xFormat != nil {
		return m.xFormat(m.xs[i])
	}
	return formatValueWithMissing(m.xs[i], m.missing())
}

// timeLabel formats the time of point i with f; a time bucket is written
// as its start and end.
func (m *model) timeLabel(i int, f func(time.Time) string, ends []time.Time) string {
	s := f(m.times[i])
	if i < len(ends) {
		e := f(ends[i].In(m.times[i].Location()))
		// "11-10 10:00 – 10:05": drop the end's date when it is the same.
		if d, rest, ok := strings.Cut(e, " "); ok && strings.HasPrefix(s, d+" ") {
			e = rest
		}
		s += " – " + e
	}
	return s
}

func (m *model) yLabel(v float64) string {
	if math.IsNaN(v) {
		return m.missing()
	}
	if m.yFormat != nil {
		return m.yFormat(v)
	}
	return formatValue(v)
}

// hover returns the Hover for point i.
func (m *model) hover(i int) Hover {
	return m.hoverWithEnds(i, m.endTimes)
}

func (m *model) hoverWithEnds(i int, ends []time.Time) Hover {
	h := Hover{Index: i, X: m.xs[i], Label: m.xLabel(i), tip: &tipFormat{value: m.yFormat}}
	if m.tooltip != nil {
		h.tip.sort = m.tooltip.sort
	}
	if m.kind == xTime {
		h.Time = m.times[i]
		if i < len(ends) {
			h.End = ends[i]
		}
		h.Label = m.timeLabel(i, m.tipFmt, ends)
	}
	for _, s := range m.series {
		h.Values = append(h.Values, Value{Series: s.name, Value: s.values[i], Color: s.color})
	}
	return h
}

// describe returns the semantic summary: series, point count, x range and
// each series' minimum, maximum and latest value, over the points inside
// the X domain.
func (m *model) describe() string {
	lo, hi := -1, -1
	if m.kind != xIndex {
		if m.sorted && !m.buckets {
			if m.vis0 < m.vis1 {
				lo, hi = m.vis0, m.vis1-1
			}
		} else {
			for i, x := range m.xs {
				if !m.visible(i) || !finite64(x) {
					continue
				}
				if lo < 0 || x < m.xs[lo] {
					lo = i
				}
				if hi < 0 || x > m.xs[hi] {
					hi = i
				}
			}
		}
	}
	summary := XYSummary{
		Series: make([]SeriesSummary, len(m.series)),
		Points: m.count(),
		Total:  m.n,
	}
	if len(m.hidden) > 0 {
		summary.Hidden = slices.Clone(m.hidden)
	}
	if lo >= 0 {
		summary.XFrom, summary.XTo = m.xLabel(lo), m.xLabel(hi)
	}
	for idx, s := range m.series {
		mn, mx, last := math.NaN(), math.NaN(), math.NaN()
		switch {
		case m.xDomain == nil:
			for _, v := range s.values {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					continue
				}
				if !(v >= mn) {
					mn = v
				}
				if !(v <= mx) {
					mx = v
				}
				last = v
			}
		case m.sorted && !m.buckets:
			for _, v := range s.values[m.vis0:m.vis1] {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					continue
				}
				if !(v >= mn) {
					mn = v
				}
				if !(v <= mx) {
					mx = v
				}
				last = v
			}
		default:
			for i, v := range s.values {
				if math.IsNaN(v) || math.IsInf(v, 0) || !m.visible(i) {
					continue
				}
				if !(v >= mn) {
					mn = v
				}
				if !(v <= mx) {
					mx = v
				}
				last = v
			}
		}
		summary.Series[idx] = SeriesSummary{
			Name:   s.name,
			Min:    m.yLabel(mn),
			Max:    m.yLabel(mx),
			Latest: m.yLabel(last),
		}
	}
	return m.resolvedStrings().XYSummary(summary)
}

// pointValue is the semantic value while point i is highlighted with the
// keyboard: the x label and each series' value.
func (m *model) pointValue(i int) string {
	vals := make([]SeriesValue, len(m.series))
	for j, s := range m.series {
		vals[j] = SeriesValue{Series: s.name, Value: m.yLabel(s.values[i])}
	}
	return m.resolvedStrings().XYPoint(XYPoint{
		X:      m.xLabel(i),
		Values: vals,
	})
}
