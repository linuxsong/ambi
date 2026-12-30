package chart

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/core"
)

// XYChart configures an interactive chart with X and Y axes: the container of
// layers returned by XY, Line, Area, Bar, and Sparkline. Call Element to obtain
// a core.Element suitable for inclusion in a core element tree.
//
// Options are chained and nil-receiver safe. The X data is set with one of
// XTime, XValues, or XCategories (without any, X is the point index). Times are
// labelled in time.Local.
//
// Identity and privacy split across two layers:
//   - Key, GlobalKey, and ScopeID attach to the outer mounted component shell.
//   - ID, Private, and RoleChart semantics (Label and Value) attach directly to
//     the inner chart root container so Dev/Accessibility queries on ID hit the
//     complete RoleChart node with matching privacy redaction.
//   - Prefer XYChart.ID, XYChart.Label, and XYChart.Private over wrapping
//     Element() with core.WithID or core.WithSemantics, which target the outer
//     transparent component shell instead of replacing the chart's inner root.
type XYChart struct {
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey core.GlobalKey

	xKind  xKind
	xs     []float64
	times  []time.Time
	cats   []string
	series []*Series // the chart's own series (ready-made presets)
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
	colors  []core.Color
	title   string
	label   string
	private bool
	spark   bool // Sparkline: series 0 is named after the label

	xFormat     func(float64) string
	xTimeFormat func(time.Time) string
	yFormat     func(float64) string

	onClick func(cx *core.Cx, h Hover)
	onBrush func(cx *core.Cx, r Range)

	// Layer defaults (nil: not set).
	curve       *Curve
	lineWidth   *float32
	points      *pointMode
	pointSize   *float32
	fillOpacity *float32
	gradient    *bool
	barRadius   *float32
	until       []time.Time
}

type xKind uint8

const (
	xIndex xKind = iota // no X data: the point index
	xNumber
	xTime
	xCategory
)

// pointMode selects how a Lines layer draws dots.
type pointMode uint8

const (
	pointsIsolated pointMode = iota // only values without a neighbor (default)
	pointsAll
	pointsNone
)

// XY returns an empty chart container with a default height of 200 logical
// pixels; add layers with Layers or Add and finalize with Element.
func XY() *XYChart { return &XYChart{height: 200} }

// ID sets the explicit external node ID on the chart's inner RoleChart root.
// Prefer ID over wrapping Element() with core.WithID.
func (c *XYChart) ID(id string) *XYChart {
	if c == nil {
		return nil
	}
	c.id = id
	return c
}

// ScopeID establishes a descendant semantic path namespace on the chart's outer
// mounted component shell.
func (c *XYChart) ScopeID(id string) *XYChart {
	if c == nil {
		return nil
	}
	c.scopeID = id
	return c
}

// Key sets the explicit reconciliation key (including an explicit empty key) on
// the chart's outer mounted component shell.
func (c *XYChart) Key(key string) *XYChart {
	if c == nil {
		return nil
	}
	c.key = key
	c.hasKey = true
	return c
}

// GlobalKey sets the cross-parent migration key on the chart's outer mounted
// component shell.
func (c *XYChart) GlobalKey(key core.GlobalKey) *XYChart {
	if c == nil {
		return nil
	}
	c.globalKey = key
	return c
}

// Private marks the chart's inner semantic root and descendants as
// privacy-sensitive.
func (c *XYChart) Private() *XYChart {
	if c == nil {
		return nil
	}
	c.private = true
	return c
}

// XTime sets time X values.
func (c *XYChart) XTime(t []time.Time) *XYChart {
	if c == nil {
		return nil
	}
	c.xKind, c.times, c.xs, c.cats = xTime, t, nil, nil
	return c
}

// XValues sets numeric X values.
func (c *XYChart) XValues(v []float64) *XYChart {
	if c == nil {
		return nil
	}
	c.xKind, c.xs, c.times, c.cats = xNumber, v, nil, nil
	return c
}

// XCategories sets category X values: one band per category.
func (c *XYChart) XCategories(names []string) *XYChart {
	if c == nil {
		return nil
	}
	c.xKind, c.cats, c.xs, c.times = xCategory, names, nil, nil
	return c
}

// XTimeDomain sets the X domain of an XTime chart (default: the data's range,
// including bucket ends of time-bucket bars). Points outside the domain are
// clipped at the plot edges and omitted from the default Y range and summary.
func (c *XYChart) XTimeDomain(from, to time.Time) *XYChart {
	if c == nil {
		return nil
	}
	c.xTimeDomain = &[2]time.Time{from, to}
	return c
}

// XDomain sets the X domain of a numeric chart (default: the data's range).
// Both bounds must be finite.
func (c *XYChart) XDomain(from, to float64) *XYChart {
	if c == nil {
		return nil
	}
	c.xDomain = &[2]float64{from, to}
	return c
}

// YDomain sets the Y domain (default: the data's range, extended to round tick
// values). Both bounds must be finite.
func (c *XYChart) YDomain(from, to float64) *XYChart {
	if c == nil {
		return nil
	}
	c.yDomain = &[2]float64{from, to}
	return c
}

// YMin fixes the lower Y bound while the upper bound follows visible data and
// YInclude, rounded up when an axis or grid is shown. If no value is above v,
// the upper bound starts at v + max(1, abs(v)*0.1). Values below v are clipped
// from drawing while remaining included in the semantic summary. v must be
// finite. YDomain takes precedence.
func (c *XYChart) YMin(v float64) *XYChart {
	if c == nil {
		return nil
	}
	c.yMin = &v
	return c
}

// YFromZero includes zero in the default Y domain.
func (c *XYChart) YFromZero() *XYChart {
	if c == nil {
		return nil
	}
	c.yFromZero = true
	return c
}

// YInclude makes the default Y domain include the given values (for example, a
// threshold line drawn with Draw). YDomain takes precedence.
func (c *XYChart) YInclude(v ...float64) *XYChart {
	if c == nil {
		return nil
	}
	c.yInclude = append(c.yInclude, v...)
	return c
}

// Height sets the chart's height in logical pixels, including its title and
// legend (default 200; 24 for Sparkline). Must be finite and positive.
func (c *XYChart) Height(px float32) *XYChart {
	if c == nil {
		return nil
	}
	c.height, c.fill = px, false
	return c
}

// FillHeight makes the chart take the remaining height of a column parent
// (Grow(1)) instead of a fixed height.
func (c *XYChart) FillHeight() *XYChart {
	if c == nil {
		return nil
	}
	c.fill = true
	return c
}

// Padding sets the space between the canvas edges and the plot area in logical
// pixels (default: measured from axis labels). All sides must be finite and
// non-negative.
func (c *XYChart) Padding(top, right, bottom, left float32) *XYChart {
	if c == nil {
		return nil
	}
	c.padding = &[4]float32{top, right, bottom, left}
	return c
}

// Legend shows a read-only legend of the series at Top, Bottom, or Right
// (NoLegend hides it; unknown values fall back to NoLegend).
func (c *XYChart) Legend(p Position) *XYChart {
	if c == nil {
		return nil
	}
	c.legend = p
	return c
}

// Colors replaces the default palette (see Palette); series take colors in
// order unless overridden with Series.Color.
func (c *XYChart) Colors(colors ...core.Color) *XYChart {
	if c == nil {
		return nil
	}
	c.colors = colors
	return c
}

// XFormat sets how numeric X values are formatted on the axis and summary.
func (c *XYChart) XFormat(f func(float64) string) *XYChart {
	if c == nil {
		return nil
	}
	c.xFormat = f
	return c
}

// XTimeFormat sets how time X values are formatted on the axis and summary.
func (c *XYChart) XTimeFormat(f func(time.Time) string) *XYChart {
	if c == nil {
		return nil
	}
	c.xTimeFormat = f
	return c
}

// YFormat sets how Y values are formatted on the axis, tooltip, and semantic
// summary.
func (c *XYChart) YFormat(f func(float64) string) *XYChart {
	if c == nil {
		return nil
	}
	c.yFormat = f
	return c
}

// OnClick runs fn when a point is clicked (pressing and releasing within
// 4 logical pixels), Enter or Space is pressed while a point is highlighted, or
// the semantic activate action runs on a highlighted point.
func (c *XYChart) OnClick(fn func(cx *core.Cx, h Hover)) *XYChart {
	if c == nil {
		return nil
	}
	c.onClick = fn
	return c
}

// OnBrush enables brushing: dragging across the plot area selects an X range,
// passed to fn on release (Escape cancels). Agents select a range with the
// chart.brush action.
func (c *XYChart) OnBrush(fn func(cx *core.Cx, r Range)) *XYChart {
	if c == nil {
		return nil
	}
	c.onBrush = fn
	return c
}

// Title shows a title above the chart; it also serves as the chart's semantic
// label unless Label is set.
func (c *XYChart) Title(s string) *XYChart {
	if c == nil {
		return nil
	}
	c.title = s
	return c
}

// Label sets the chart's semantic label without showing a visible title. A
// Sparkline's series is also named after it.
func (c *XYChart) Label(s string) *XYChart {
	if c == nil {
		return nil
	}
	c.label = s
	return c
}

// Layers replaces the chart's layers, silently ignoring nil and typed-nil
// built-in layers without reflection. The caller's slice is never mutated.
func (c *XYChart) Layers(layers ...Layer) *XYChart {
	if c == nil {
		return nil
	}
	c.layers = nonNilLayers(layers)
	return c
}

// Add appends layers while keeping existing layers (such as preset layers).
// Nil and typed-nil built-in layers are ignored without reflection.
func (c *XYChart) Add(layers ...Layer) *XYChart {
	if c == nil {
		return nil
	}
	filtered := nonNilLayers(layers)
	if len(filtered) == 0 {
		return c
	}
	c.layers = append(slices.Clone(c.layers), filtered...)
	return c
}

func nonNilLayers(layers []Layer) []Layer {
	if len(layers) == 0 {
		return nil
	}
	out := make([]Layer, 0, len(layers))
	for _, l := range layers {
		if classified, ok := classifyAndFreezeLayer(l, nil); ok {
			out = append(out, classified)
		}
	}
	return out
}

// Curve sets the default curve of Lines and Areas layers.
func (c *XYChart) Curve(cv Curve) *XYChart {
	if c == nil {
		return nil
	}
	c.curve = &cv
	return c
}

// LineWidth sets the default line width of Lines layers.
func (c *XYChart) LineWidth(w float32) *XYChart {
	if c == nil {
		return nil
	}
	c.lineWidth = &w
	return c
}

// Points makes Lines layers draw a dot at every value. By default they mark
// only isolated values (values with no finite neighbor).
func (c *XYChart) Points() *XYChart {
	if c == nil {
		return nil
	}
	m := pointsAll
	c.points = &m
	return c
}

// NoPoints makes Lines layers draw no dots at all, not even for isolated values.
func (c *XYChart) NoPoints() *XYChart {
	if c == nil {
		return nil
	}
	m := pointsNone
	c.points = &m
	return c
}

// PointSize sets the default dot radius of Lines (with points) and Points
// layers.
func (c *XYChart) PointSize(r float32) *XYChart {
	if c == nil {
		return nil
	}
	c.pointSize = &r
	return c
}

// FillOpacity sets the default fill opacity of Areas layers, in [0, 1].
func (c *XYChart) FillOpacity(o float32) *XYChart {
	if c == nil {
		return nil
	}
	c.fillOpacity = &o
	return c
}

// Gradient makes Areas layers fade to transparent at the bottom.
func (c *XYChart) Gradient() *XYChart {
	if c == nil {
		return nil
	}
	t := true
	c.gradient = &t
	return c
}

// BarRadius sets the default corner radius of Bars layers.
func (c *XYChart) BarRadius(r float32) *XYChart {
	if c == nil {
		return nil
	}
	c.barRadius = &r
	return c
}

// Until sets the default bucket ends of Bars layers on an XTime chart.
func (c *XYChart) Until(ends []time.Time) *XYChart {
	if c == nil {
		return nil
	}
	c.until = ends
	return c
}

// Area inserts an Areas layer of the chart's own series immediately below its
// first Lines layer (for example, Sparkline(cpu).Area()).
func (c *XYChart) Area() *XYChart {
	if c == nil {
		return nil
	}
	for i, l := range c.layers {
		if _, ok := l.(*LinesLayer); ok {
			next := make([]Layer, 0, len(c.layers)+1)
			next = append(next, c.layers[:i]...)
			next = append(next, Areas())
			next = append(next, c.layers[i:]...)
			c.layers = next
			return c
		}
	}
	c.layers = append(slices.Clone(c.layers), Areas())
	return c
}

// xyPropsSnapshot is an immutable deep-copied chart specification passed into
// core.MountWith so post-Element builder/slice mutations cannot affect
// reconciled frames.
type xyPropsSnapshot struct {
	id string

	xKind  xKind
	xs     []float64
	times  []time.Time
	cats   []string
	series []*Series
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
	colors  []core.Color
	title   string
	label   string
	private bool
	spark   bool

	xFormat     func(float64) string
	xTimeFormat func(time.Time) string
	yFormat     func(float64) string

	onClick func(cx *core.Cx, h Hover)
	onBrush func(cx *core.Cx, r Range)

	curve       *Curve
	lineWidth   *float32
	points      *pointMode
	pointSize   *float32
	fillOpacity *float32
	gradient    *bool
	barRadius   *float32
	until       []time.Time
}

func (c *XYChart) freeze() *xyPropsSnapshot {
	seriesMap := make(map[*Series]*Series, len(c.series))
	frozenSeries := cloneSeriesSlice(c.series, seriesMap)
	var frozenLayers []Layer
	if len(c.layers) > 0 {
		frozenLayers = make([]Layer, 0, len(c.layers))
		for _, l := range c.layers {
			if frozen, ok := classifyAndFreezeLayer(l, seriesMap); ok {
				frozenLayers = append(frozenLayers, frozen)
			}
		}
	}
	return &xyPropsSnapshot{
		id:          c.id,
		xKind:       c.xKind,
		xs:          slices.Clone(c.xs),
		times:       slices.Clone(c.times),
		cats:        slices.Clone(c.cats),
		series:      frozenSeries,
		layers:      frozenLayers,
		xDomain:     clonePtr(c.xDomain),
		xTimeDomain: clonePtr(c.xTimeDomain),
		yDomain:     clonePtr(c.yDomain),
		yFromZero:   c.yFromZero,
		yMin:        clonePtr(c.yMin),
		yInclude:    slices.Clone(c.yInclude),
		height:      c.height,
		fill:        c.fill,
		padding:     clonePtr(c.padding),
		legend:      c.legend,
		colors:      slices.Clone(c.colors),
		title:       c.title,
		label:       c.label,
		private:     c.private,
		spark:       c.spark,
		xFormat:     c.xFormat,
		xTimeFormat: c.xTimeFormat,
		yFormat:     c.yFormat,
		onClick:     c.onClick,
		onBrush:     c.onBrush,
		curve:       clonePtr(c.curve),
		lineWidth:   clonePtr(c.lineWidth),
		points:      clonePtr(c.points),
		pointSize:   clonePtr(c.pointSize),
		fillOpacity: clonePtr(c.fillOpacity),
		gradient:    clonePtr(c.gradient),
		barRadius:   clonePtr(c.barRadius),
		until:       slices.Clone(c.until),
	}
}

// Element freezes c into an immutable snapshot and returns a core.Element
// mounted as a stateful chart component. Calling Element on a nil *XYChart
// returns nil.
//
// Outer identity modifiers (Key, GlobalKey, ScopeID) are applied to the mounted
// component shell; ID, Private, and RoleChart semantics live on the inner chart
// root. Avoid wrapping Element() with core.WithID or core.WithSemantics; use
// XYChart.ID, XYChart.Label, and XYChart.Private instead.
func (c *XYChart) Element() core.Element {
	if c == nil {
		return nil
	}
	snap := c.freeze()
	m := core.MountWith(snap, newXYComponent)
	if c.hasKey {
		m = m.Key(c.key)
	}
	if c.globalKey.Valid() {
		m = m.GlobalKey(c.globalKey)
	}
	if c.scopeID != "" {
		m = m.ScopeID(c.scopeID)
	}
	return m
}

func (snap *xyPropsSnapshot) errorf(format string, args ...any) error {
	if snap.id == "" {
		return fmt.Errorf("chart: "+format, args...)
	}
	return fmt.Errorf("chart %q: "+format, append([]any{snap.id}, args...)...)
}

// model is a chart resolved for drawing: X data as numbers, series with
// colors, and layers with their effective styles.
type model struct {
	id       string
	kind     xKind
	n        int
	xs       []float64   // x values: numbers, Unix ms, or indices
	times    []time.Time // XTime
	cats     []string
	maxEnds  []float64   // latest end per X for the shared domain (Unix ms)
	endTimes []time.Time // first Bars layer for summary bucket formatting
	sorted   bool        // xs ascending without NaN
	buckets  bool        // has time-bucket bars
	band     bool        // has category bands

	xDomain   *[2]float64
	yDomain   *[2]float64
	yFromZero bool
	yMin      *float64
	yInclude  []float64
	barsZero  bool // a Bars layer: Y includes zero

	// Points inside the X domain: indices vis0 to vis1-1 of sorted data;
	// scanXs holds xs with out-of-domain values replaced by NaN for unsorted data.
	vis0, vis1 int
	scanXs     []float64

	series    []*rseries
	hidden    []string // names of series hidden with the legend
	layers    []rlayer
	highlight bool
	isolated  bool
	tooltip   *TooltipLayer
	hit       func(s Scales, x, y float32) (int, bool)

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
	onClick     func(cx *core.Cx, h Hover)
	onBrush     func(cx *core.Cx, r Range)

	th       themeColors
	strings  *stringSetData
	summary  string
	titleFmt func(time.Time) string // titles of XTime points in summary
	tipFmt   func(time.Time) string // titles of XTime points in tooltips and Hover.Label
}

type themeColors struct {
	muted, border, bg, accent core.Color
}

func themeOf(th *core.Theme) themeColors {
	if th == nil {
		th = core.LightTheme()
	}
	return themeColors{
		muted:  th.TextMuted,
		border: th.Border,
		bg:     th.Background,
		accent: th.Accent,
	}
}

// rseries is a series resolved for drawing.
type rseries struct {
	legendIndex int
	name        string
	values      []float64 // len n, NaN padded
	color       core.Color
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

func finite32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func isNonNegFinite32(v float32) bool {
	return finite32(v) && v >= 0
}

func isUnitFinite32(v float32) bool {
	return finite32(v) && v >= 0 && v <= 1
}

func normalizeLegendPosition(p Position) Position {
	switch p {
	case NoLegend, Top, Bottom, Right:
		return p
	default:
		return NoLegend
	}
}

func (snap *xyPropsSnapshot) resolve(th *core.Theme, strs *stringSetData) (*model, error) {
	if strs == nil {
		strs = defaultStringSetData
	}
	if err := snap.validateOptions(); err != nil {
		return nil, err
	}
	has, err := snap.validateLayers()
	if err != nil {
		return nil, err
	}
	if err := snap.checkUnusedDefaults(has); err != nil {
		return nil, err
	}

	m := &model{
		id:          snap.id,
		kind:        snap.xKind,
		cats:        snap.cats,
		times:       snap.times,
		yDomain:     snap.yDomain,
		yFromZero:   snap.yFromZero,
		yMin:        snap.yMin,
		yInclude:    snap.yInclude,
		padding:     snap.padding,
		legend:      normalizeLegendPosition(snap.legend),
		title:       snap.title,
		label:       snap.title,
		height:      snap.height,
		fill:        snap.fill,
		private:     snap.private,
		xFormat:     snap.xFormat,
		xTimeFormat: snap.xTimeFormat,
		yFormat:     snap.yFormat,
		onClick:     snap.onClick,
		onBrush:     snap.onBrush,
		th:          themeOf(th),
		strings:     strs,
	}
	if snap.label != "" {
		m.label = snap.label
	}

	snap.buildXData(m)
	if err := snap.resolveLayers(m, th); err != nil {
		return nil, err
	}
	if m.kind == xTime {
		lo, hi := m.xExtent()
		ts := scale.NewTime(scale.FromUnixMs(lo, time.Local), scale.FromUnixMs(hi, time.Local), 0, 1, nil)
		m.titleFmt = ts.TitleFormat(6)
		if snap.xTimeFormat != nil {
			m.titleFmt = snap.xTimeFormat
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

func (snap *xyPropsSnapshot) validateOptions() error {
	if snap.yDomain != nil && (!finite64(snap.yDomain[0]) || !finite64(snap.yDomain[1])) {
		return snap.errorf("YDomain must be finite")
	}
	if snap.yMin != nil && !finite64(*snap.yMin) {
		return snap.errorf("YMin must be finite")
	}
	if err := snap.checkX(); err != nil {
		return err
	}
	if !finite32(snap.height) || snap.height <= 0 {
		return snap.errorf("Height must be finite and positive, got %v", snap.height)
	}
	if snap.padding != nil {
		for _, p := range snap.padding {
			if !isNonNegFinite32(p) {
				return snap.errorf("Padding must be finite and non-negative")
			}
		}
	}
	if snap.lineWidth != nil && !isNonNegFinite32(*snap.lineWidth) {
		return snap.errorf("LineWidth must be finite and non-negative")
	}
	if snap.pointSize != nil && !isNonNegFinite32(*snap.pointSize) {
		return snap.errorf("PointSize must be finite and non-negative")
	}
	if snap.fillOpacity != nil && !isUnitFinite32(*snap.fillOpacity) {
		return snap.errorf("FillOpacity must be finite and between 0 and 1")
	}
	if snap.barRadius != nil && !isNonNegFinite32(*snap.barRadius) {
		return snap.errorf("BarRadius must be finite and non-negative")
	}
	return nil
}

func (snap *xyPropsSnapshot) validateLayers() ([kDraw + 1]bool, error) {
	var has [kDraw + 1]bool
	for _, l := range snap.layers {
		switch l := l.(type) {
		case *GridLayer:
			has[kGrid] = true
		case *AxisLayer:
			has[kAxis] = true
			if err := snap.checkAxis(l); err != nil {
				return has, err
			}
		case *LinesLayer:
			has[kLines] = true
			if l.width != nil && !isNonNegFinite32(*l.width) {
				return has, snap.errorf("Lines: LineWidth must be finite and non-negative")
			}
			if l.pointSize != nil && !isNonNegFinite32(*l.pointSize) {
				return has, snap.errorf("Lines: PointSize must be finite and non-negative")
			}
		case *AreasLayer:
			has[kAreas] = true
			if l.opacity != nil && !isUnitFinite32(*l.opacity) {
				return has, snap.errorf("Areas: FillOpacity must be finite and between 0 and 1")
			}
		case *BarsLayer:
			has[kBars] = true
			if l.radius != nil && !isNonNegFinite32(*l.radius) {
				return has, snap.errorf("Bars: Radius must be finite and non-negative")
			}
		case *PointsLayer:
			has[kPoints] = true
			if l.size != nil && !isNonNegFinite32(*l.size) {
				return has, snap.errorf("Points: Size must be finite and non-negative")
			}
		case *HighlightLayer:
			has[kHighlight] = true
			if l.pointSize != nil && !isNonNegFinite32(*l.pointSize) {
				return has, snap.errorf("Highlight: PointSize must be finite and non-negative")
			}
		case *TooltipLayer:
			has[kTooltip] = true
			if l.timeFormat != nil && snap.xKind != xTime {
				return has, snap.errorf("Tooltip: TimeFormat needs XTime")
			}
		case *BrushLayer:
			has[kBrush] = true
		case *DrawLayer:
			has[kDraw] = true
		case invalidLayer:
			return has, snap.errorf("unknown layer %s", l.typeName)
		default:
			return has, snap.errorf("unknown layer %T", l)
		}
	}
	return has, nil
}

func (snap *xyPropsSnapshot) checkUnusedDefaults(has [kDraw + 1]bool) error {
	unused := func(opt string, set bool, layers string, ok bool) error {
		if set && !ok {
			return snap.errorf("%s has no effect: no %s layer", opt, layers)
		}
		return nil
	}
	for _, e := range []error{
		unused("Curve", snap.curve != nil, "Lines or Areas", has[kLines] || has[kAreas]),
		unused("LineWidth", snap.lineWidth != nil, "Lines", has[kLines]),
		unused(pointsOption(snap.points), snap.points != nil, "Lines", has[kLines]),
		unused("PointSize", snap.pointSize != nil, "Lines or Points", has[kLines] || has[kPoints]),
		unused("FillOpacity", snap.fillOpacity != nil, "Areas", has[kAreas]),
		unused("Gradient", snap.gradient != nil, "Areas", has[kAreas]),
		unused("BarRadius", snap.barRadius != nil, "Bars", has[kBars]),
		unused("Until", snap.until != nil, "Bars", has[kBars]),
	} {
		if e != nil {
			return e
		}
	}
	return nil
}

func (snap *xyPropsSnapshot) buildXData(m *model) {
	switch snap.xKind {
	case xTime:
		m.n = len(snap.times)
		m.xs = make([]float64, m.n)
		for i, t := range snap.times {
			m.xs[i] = scale.UnixMs(t)
		}
	case xNumber:
		m.n, m.xs = len(snap.xs), snap.xs
	case xCategory:
		m.n = len(snap.cats)
		m.band = true
	case xIndex:
		for _, s := range snap.allSeries() {
			m.n = max(m.n, len(s.values))
		}
	}
	if snap.xKind == xIndex || snap.xKind == xCategory {
		m.xs = make([]float64, m.n)
		for i := range m.xs {
			m.xs[i] = float64(i)
		}
	}
	m.sorted = true
	for i, x := range m.xs {
		if !finite64(x) || (i > 0 && x < m.xs[i-1]) {
			m.sorted = false
			break
		}
	}
	if snap.xDomain != nil {
		m.xDomain = snap.xDomain
	}
	if snap.xTimeDomain != nil {
		m.xDomain = &[2]float64{scale.UnixMs(snap.xTimeDomain[0]), scale.UnixMs(snap.xTimeDomain[1])}
	}
}

func (snap *xyPropsSnapshot) resolveLayers(m *model, th *core.Theme) error {
	palette := snap.colors
	if len(palette) == 0 {
		palette = defaultPalette(th)
	}
	byPtr := map[*Series]*rseries{}
	resolveSeries := func(list []*Series) []*rseries {
		if len(list) == 0 {
			list = snap.series
		}
		var out []*rseries
		for _, s := range list {
			if s == nil {
				continue
			}
			r := byPtr[s]
			if r == nil {
				r = snap.newResolvedSeries(m, s, palette)
				byPtr[s] = r
				m.series = append(m.series, r)
			}
			out = append(out, r)
		}
		return out
	}

	m.layers = make([]rlayer, 0, len(snap.layers))
	for _, l := range snap.layers {
		var r rlayer
		switch l := l.(type) {
		case *GridLayer:
			r = rlayer{kind: kGrid, grid: l}
		case *AxisLayer:
			r = rlayer{kind: kAxis, axis: l}
		case *LinesLayer:
			r = rlayer{
				kind:      kLines,
				series:    resolveSeries(l.series),
				curve:     pick(l.curve, snap.curve, Linear),
				width:     pick(l.width, snap.lineWidth, 2),
				pointSize: pick(l.pointSize, snap.pointSize, 3),
			}
			mode := pick(l.points, snap.points, pointsIsolated)
			r.points, r.noMarks = mode == pointsAll, mode == pointsNone
			r.isolated = mode == pointsIsolated && hasIsolated(r.series)
		case *AreasLayer:
			r = rlayer{
				kind:         kAreas,
				series:       resolveSeries(l.series),
				curve:        pick(l.curve, snap.curve, Linear),
				opacity:      pick(l.opacity, snap.fillOpacity, 0.25),
				gradient:     pick(l.gradient, snap.gradient, false),
				bottomBase:   l.bottomBase,
				areaGradient: l.areaGradient,
			}
		case *BarsLayer:
			barLayer, err := snap.resolveBarsLayer(m, l, resolveSeries(l.series))
			if err != nil {
				return err
			}
			r = barLayer
		case *PointsLayer:
			r = rlayer{
				kind:      kPoints,
				series:    resolveSeries(l.series),
				pointSize: pick(l.size, snap.pointSize, 3),
			}
		case *HighlightLayer:
			r = rlayer{
				kind:      kHighlight,
				pointSize: pick(l.pointSize, nil, 3.5),
			}
			m.highlight = true
		case *TooltipLayer:
			r = rlayer{kind: kTooltip}
			m.tooltip = l // the last one wins
		case *BrushLayer:
			r = rlayer{kind: kBrush}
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
	return nil
}

func (snap *xyPropsSnapshot) newResolvedSeries(m *model, s *Series, palette []core.Color) *rseries {
	r := &rseries{
		legendIndex: len(m.series),
		name:        s.name,
		values:      make([]float64, m.n),
	}
	if snap.spark && len(snap.series) > 0 && s == snap.series[0] {
		r.name = "value"
		if snap.label != "" {
			r.name = snap.label
		}
	}
	for i := range r.values {
		r.values[i] = s.at(i)
	}
	r.color = palette[len(m.series)%len(palette)]
	if s.hasCol {
		r.color = s.color
	}
	return r
}

func (snap *xyPropsSnapshot) resolveBarsLayer(m *model, l *BarsLayer, series []*rseries) (rlayer, error) {
	r := rlayer{
		kind:   kBars,
		series: series,
		radius: pick(l.radius, snap.barRadius, 2),
	}
	if len(r.series) > 1 {
		return rlayer{}, snap.errorf("Bars draws one series, got %d (grouped and stacked bars are not supported)", len(r.series))
	}
	ends := l.until
	if ends == nil {
		ends = snap.until
	}
	switch {
	case ends != nil && snap.xKind != xTime:
		return rlayer{}, snap.errorf("Until needs XTime")
	case snap.xKind == xTime && ends == nil:
		return rlayer{}, snap.errorf("Bars on an XTime chart needs Until (the bucket ends)")
	case snap.xKind == xNumber || snap.xKind == xIndex:
		return rlayer{}, snap.errorf("Bars needs XCategories, or XTime with Until")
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
	return r, nil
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

// withHidden returns a shallow copy of m omitting the series marked hidden in
// mask (indexed by legendIndex). It returns m itself when nothing is hidden.
func (m *model) withHidden(mask []bool) *model {
	if !hasAnyTrue(mask) {
		return m
	}
	keep := func(list []*rseries) []*rseries {
		var out []*rseries
		for _, s := range list {
			if s.legendIndex >= len(mask) || !mask[s.legendIndex] {
				out = append(out, s)
			}
		}
		return out
	}
	cp := *m
	cp.series = keep(m.series)
	cp.layers = make([]rlayer, len(m.layers))
	cp.isolated = false
	var firstVisibleEnds []time.Time
	for i, l := range m.layers {
		l.series = keep(l.series)
		if l.kind == kLines && !l.points && !l.noMarks {
			l.isolated = hasIsolated(l.series)
			cp.isolated = cp.isolated || l.isolated
		}
		if l.kind == kBars && firstVisibleEnds == nil && len(l.series) > 0 && len(l.ends) > 0 {
			firstVisibleEnds = l.ends
		}
		cp.layers[i] = l
	}
	if firstVisibleEnds != nil {
		cp.endTimes = firstVisibleEnds
	}
	cp.hidden = nil
	for _, s := range m.series {
		if s.legendIndex < len(mask) && mask[s.legendIndex] {
			cp.hidden = append(cp.hidden, s.name)
		}
	}
	cp.summary = cp.describe()
	return &cp
}

func hasAnyTrue(mask []bool) bool {
	for _, b := range mask {
		if b {
			return true
		}
	}
	return false
}

// visible reports whether point i is inside the X domain: its x, or for a time
// bucket any part of the bucket.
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

// xExtent returns the X domain: the XDomain/XTimeDomain option, or the range of
// the data including bucket ends. An empty chart gives [0, 1].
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

func (snap *xyPropsSnapshot) allSeries() []*Series {
	out := append([]*Series(nil), snap.series...)
	for _, l := range snap.layers {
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
func (snap *xyPropsSnapshot) checkX() error {
	switch {
	case snap.xTimeDomain != nil && snap.xKind != xTime:
		return snap.errorf("XTimeDomain needs XTime")
	case snap.xDomain != nil && snap.xKind == xTime:
		return snap.errorf("XDomain does not apply to XTime (use XTimeDomain)")
	case snap.xDomain != nil && snap.xKind == xCategory:
		return snap.errorf("XDomain does not apply to XCategories")
	case snap.xDomain != nil && (!finite64(snap.xDomain[0]) || !finite64(snap.xDomain[1])):
		return snap.errorf("XDomain must be finite")
	case snap.xTimeFormat != nil && snap.xKind != xTime:
		return snap.errorf("XTimeFormat needs XTime")
	case snap.xFormat != nil && snap.xKind == xTime:
		return snap.errorf("XFormat does not apply to XTime (use XTimeFormat)")
	case snap.xFormat != nil && snap.xKind == xCategory:
		return snap.errorf("XFormat does not apply to XCategories")
	}
	return nil
}

// checkAxis rejects axis options that do not fit the axis.
func (snap *xyPropsSnapshot) checkAxis(a *AxisLayer) error {
	name, timeAxis, catAxis := "AxisBottom", snap.xKind == xTime, snap.xKind == xCategory
	if a.left {
		name, timeAxis, catAxis = "AxisLeft", false, false
	}
	switch {
	case a.ticks < 0 || a.ticks > maxTickCount:
		return snap.errorf("%s: Ticks must be between 0 and %d, got %d", name, maxTickCount, a.ticks)
	case (a.times != nil || a.timeFormat != nil) && !timeAxis:
		return snap.errorf("%s: TickTimes and TimeFormat need a time axis", name)
	case (a.values != nil || a.format != nil) && timeAxis:
		return snap.errorf("%s: TickValues and Format do not apply to a time axis (use TickTimes, TimeFormat)", name)
	case (a.values != nil || a.format != nil || a.ticks != 0) && catAxis:
		return snap.errorf("%s: a category axis has one tick per category (Ticks, TickValues and Format do not apply)", name)
	}
	return nil
}

func (m *model) resolvedStrings() *stringSetData {
	if m.strings != nil {
		return m.strings
	}
	return defaultStringSetData
}

func (m *model) missing() string {
	return m.resolvedStrings().missing
}

// xLabel formats x value i for the summary.
func (m *model) xLabel(i int) string {
	switch m.kind {
	case xCategory:
		if i < len(m.cats) {
			return m.cats[i]
		}
		return ""
	case xTime:
		return m.timeLabel(i, m.titleFmt, m.endTimes)
	case xIndex, xNumber:
		if m.xFormat != nil {
			return m.xFormat(m.xs[i])
		}
		return formatValueWithMissing(m.xs[i], m.missing())
	}
	return ""
}

// timeLabel formats the time of point i with f; a time bucket is written as its
// start and end.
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

func (m *model) xSummaryBounds() (lo, hi int) {
	if m.kind == xIndex {
		return -1, -1
	}
	if m.sorted && !m.buckets {
		if m.vis0 < m.vis1 {
			return m.vis0, m.vis1 - 1
		}
		return -1, -1
	}
	lo, hi = -1, -1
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
	return lo, hi
}

func (m *model) seriesSummaryStats(s *rseries) SeriesSummary {
	mn, mx, last := math.NaN(), math.NaN(), math.NaN()
	update := func(v float64) {
		if !finite64(v) {
			return
		}
		if !(v >= mn) {
			mn = v
		}
		if !(v <= mx) {
			mx = v
		}
		last = v
	}
	switch {
	case m.xDomain == nil:
		for _, v := range s.values {
			update(v)
		}
	case m.sorted && !m.buckets:
		for _, v := range s.values[m.vis0:m.vis1] {
			update(v)
		}
	default:
		for i, v := range s.values {
			if m.visible(i) {
				update(v)
			}
		}
	}
	return SeriesSummary{
		Name:   s.name,
		Min:    m.yLabel(mn),
		Max:    m.yLabel(mx),
		Latest: m.yLabel(last),
	}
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

// next returns the first point inside the X domain after i in direction
// dir (1 or -1), or -1 for none.
func (m *model) next(i, dir int) int {
	for i += dir; i >= 0 && i < m.n; i += dir {
		if m.visible(i) {
			return i
		}
	}
	return -1
}

// pointValue is the semantic value while point i is highlighted with the
// keyboard or an Agent: the x label and each visible series' value.
func (m *model) pointValue(i int) string {
	vals := make([]SeriesValue, len(m.series))
	for j, s := range m.series {
		vals[j] = SeriesValue{Series: s.name, Value: m.yLabel(s.values[i])}
	}
	return m.resolvedStrings().xyPoint(XYPoint{
		X:      m.xLabel(i),
		Values: vals,
	})
}

// describe returns the semantic summary: series, point count, x range, and each
// series' minimum, maximum, and latest value over points inside the X domain.
func (m *model) describe() string {
	lo, hi := m.xSummaryBounds()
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
		summary.Series[idx] = m.seriesSummaryStats(s)
	}
	return m.resolvedStrings().xySummary(summary)
}
