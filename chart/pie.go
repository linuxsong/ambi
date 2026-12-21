package chart

import (
	"fmt"
	"math"
	"strconv"

	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/ui"
)

// PieSlice is one value of a pie chart. Create it with Slice.
type PieSlice struct {
	label  string
	value  float64
	color  ui.Color
	hasCol bool
}

// Slice returns a pie slice. Values that are not positive (or NaN) get no
// area.
func Slice(label string, value float64) *PieSlice { return &PieSlice{label: label, value: value} }

// Color sets the slice color instead of the chart's palette color.
func (s *PieSlice) Color(c ui.Color) *PieSlice { s.color, s.hasCol = c, true; return s }

// NoLegend hides the legend of a pie chart (Legend(chart.NoLegend)).
const NoLegend Position = 0

// PieChart is a pie or donut chart. It is a component: put it in
// .Child(...). Slices start at 12 o'clock and run clockwise in the given
// order; hovering shows a tooltip with the slice's value and share.
//
// Geometry: the pie is centered in the canvas <id>/plot (about square,
// next to the legend); its outer radius is half the canvas' smaller side
// minus 2 pixels, the inner radius Donut times that.
//
// Highlighting: the arrow keys, Home and End (and the Agent action
// chart.point, argument the slice index) highlight a slice: its tooltip
// shows and the chart's Value describes it ("500: 12 (1.3%)"); Escape
// clears it. Hovering with the pointer only shows the tooltip and does
// not change the Value. The slices are not redrawn either way. With
// OnClick, clicking a slice, Enter or Space on a highlighted slice, and
// the Agent action activate on the chart (after chart.point) call it.
type PieChart struct {
	ui.ComponentBase
	id        string
	slices    []*PieSlice
	donut     float32
	pad       float32
	legend    Position
	legendSet bool
	colors    []ui.Color
	tooltip   func(cx *ui.Cx, h Hover) ui.Element
	onClick   func(cx *ui.Cx, h Hover)
	title     string
	label     string
	height    float32
	private   bool

	view *pieView // the child view of the last Build (tests)
}

// Pie returns a pie chart of the slices with a legend on the right.
func Pie(id string, slices ...*PieSlice) *PieChart {
	return &PieChart{id: id, slices: slices, height: 200, legend: Right}
}

// Donut makes a ring: the inner radius is ratio times the outer one
// (0 to 1).
func (c *PieChart) Donut(ratio float32) *PieChart { c.donut = max(0, min(ratio, 0.95)); return c }

// PadAngle sets the gap between slices, in radians (0.02 is a thin gap).
func (c *PieChart) PadAngle(rad float32) *PieChart { c.pad = max(0, rad); return c }

// Legend places the legend (default Right; NoLegend hides it). Legend rows
// show each slice's share.
func (c *PieChart) Legend(p Position) *PieChart { c.legend, c.legendSet = p, true; return c }

// Colors replaces the default palette (see Palette).
func (c *PieChart) Colors(colors ...ui.Color) *PieChart { c.colors = colors; return c }

// Tooltip replaces what the tooltip card shows (the card stays, as with
// TooltipLayer.Content); DefaultTooltip returns the default content: the
// slice label, its value and share.
func (c *PieChart) Tooltip(content func(cx *ui.Cx, h Hover) ui.Element) *PieChart {
	c.tooltip = content
	return c
}

// OnClick runs fn when a slice is clicked, or Enter is pressed while a
// slice is highlighted with the keyboard.
func (c *PieChart) OnClick(fn func(cx *ui.Cx, h Hover)) *PieChart { c.onClick = fn; return c }

// Title shows a title above the chart; it is also the semantic label
// (unless Label is set).
func (c *PieChart) Title(s string) *PieChart { c.title = s; return c }

// Label sets the semantic label without showing a title.
func (c *PieChart) Label(s string) *PieChart { c.label = s; return c }

// Height sets the chart's height in logical pixels (default 200).
func (c *PieChart) Height(px float32) *PieChart { c.height = px; return c }

// Private marks the chart private, like XYChart.Private.
func (c *PieChart) Private() *PieChart { c.private = true; return c }

// Build implements ui.ComponentBase.
func (c *PieChart) Build(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	m := &pieModel{id: c.id, title: c.title, label: c.title, donut: c.donut, pad: c.pad, legend: c.legend, tooltip: c.tooltip,
		onClick: c.onClick, height: c.height, private: c.private, th: themeOf(th), strings: stringsFor(cx.App())}
	if c.label != "" {
		m.label = c.label
	}
	palette := c.colors
	if len(palette) == 0 {
		palette = Palette(th)
	}
	var values []float64
	for _, s := range c.slices {
		if s == nil {
			continue
		}
		col := palette[len(m.slices)%len(palette)]
		if s.hasCol {
			col = s.color
		}
		m.slices = append(m.slices, rseries{name: s.label, values: []float64{s.value}, color: col})
		values = append(values, s.value)
		if isPositiveFinite(s.value) {
			m.total += s.value
		}
	}
	if math.IsInf(m.total, 1) {
		// Keep percentages independent of the padding between slices.
		for _, v := range values {
			if isPositiveFinite(v) {
				m.scaledTotal += v / 1e308
			}
		}
	}
	m.layout = shape.Pie(values, 0, 2*math.Pi, float64(m.pad), shape.Unsorted)
	m.summary = m.describe()
	m.owner = cx.Handle()
	child := ui.KeyedState[pieChartView](cx, c.id)
	return child.bind(func(shown *pieView) *pieView {
		v := new(pieView)
		if shown != nil {
			*v = *shown
		}
		v.set(m)
		c.view = v
		return v
	})
}

type pieMeasuredSize struct {
	w, h  float32
	valid bool
}

// pieChartView keeps a stable Observed child view for pie-only redraws and
// stores the measured plot canvas size shared between OnSizeChange and Build.
type pieChartView struct {
	ui.Observed
	shown, attempt *chartFrame[*pieView]
	plotSize       ui.Value[pieMeasuredSize]
}

func (v *pieChartView) bind(snapshot func(*pieView) *pieView) ui.Element {
	var child ui.Element
	return ui.Observe(func(cx *ui.Cx) ui.Element {
		if child == nil {
			if f := v.attempt; f != nil && f.canvas != nil && f.canvas.ID() != "" {
				v.shown = f
			}
			var shown *pieView
			if v.shown != nil {
				shown = v.shown.view
			}
			v.attempt = &chartFrame[*pieView]{view: snapshot(shown)}
			child = ui.Embed(v)
			cx.NotifyView(v)
		}
		return child
	})
}

func (v *pieChartView) Render(*ui.Cx) ui.Element {
	// Bind each built output to one frame, including its Ref. Unused
	// Render results never attach a canvas. A later child-only redraw
	// falls back to the shown frame if the attempted canvas never appeared.
	var frame *chartFrame[*pieView]
	return ui.Observe(func(cx *ui.Cx) ui.Element {
		if frame == nil {
			frame = v.attempt
			if frame.canvas == nil {
				frame.canvas = new(ui.Ref)
			} else if frame.canvas.ID() == "" && v.shown != nil {
				frame = v.shown
			}
		}
		return frame.view.render(cx, frame.canvas, &v.plotSize)
	})
}

type pieModel struct {
	id, title   string
	label       string    // semantic label
	slices      []rseries // one value each
	total       float64
	scaledTotal float64 // in units of 1e308 when total overflows
	layout      []shape.Slice
	donut       float32
	pad         float32
	legend      Position
	tooltip     func(cx *ui.Cx, h Hover) ui.Element
	onClick     func(cx *ui.Cx, h Hover)
	owner       *ui.Handle
	height      float32
	private     bool
	th          themeColors
	strings     *Strings
	summary     string
}

func (m *pieModel) resolvedStrings() *Strings {
	if m.strings != nil {
		return m.strings
	}
	return &defaultStringsValue
}

func (m *pieModel) missing() string {
	return m.resolvedStrings().Missing
}

func (m *pieModel) value(i int) float64 { return m.slices[i].values[0] }

func isPositiveFinite(v float64) bool { return v > 0 && finite64(v) }

// share returns slice i's percentage of the total.
func (m *pieModel) share(i int) string {
	v := m.value(i)
	if !isPositiveFinite(v) || m.total == 0 {
		return "0%"
	}
	ratio := v / m.total
	if m.scaledTotal != 0 {
		ratio = (v / 1e308) / m.scaledTotal
	}
	return formatValue(math.Round(ratio*1000)/10) + "%"
}

func (m *pieModel) hover(i int) Hover {
	s := m.slices[i]
	return Hover{Index: i, X: float64(i), Label: s.name,
		Values: []Value{{Series: s.name, Value: s.values[0], Color: s.color}}, tip: &tipFormat{share: m.share(i)}}
}

func (m *pieModel) sliceSummary(i int) SliceSummary {
	return SliceSummary{
		Name:  m.slices[i].name,
		Value: formatValueWithMissing(m.value(i), m.missing()),
		Share: m.share(i),
	}
}

func (m *pieModel) pointValue(i int) string {
	return m.resolvedStrings().PieSlice(m.sliceSummary(i))
}

func (m *pieModel) describe() string {
	slices := make([]SliceSummary, len(m.slices))
	for i := range m.slices {
		slices[i] = m.sliceSummary(i)
	}
	total := formatValueWithMissing(m.total, m.missing())
	if m.scaledTotal != 0 {
		total = strconv.FormatFloat(m.scaledTotal, 'f', -1, 64) + "e+308"
	}
	return m.resolvedStrings().PieSummary(PieSummary{
		Slices: slices,
		Total:  total,
	})
}

// pieGeom is the pie laid out on a canvas of one size.
type pieGeom struct {
	w, h, cx, cy, inner, outer float32
	paths                      []*vpath
}

func (m *pieModel) radii(w, h float32) (cx, cy, inner, outer float32) {
	outer = max(0, min(w, h)/2-2)
	return w / 2, h / 2, outer * m.donut, outer
}

func (m *pieModel) geometry(w, h float32) *pieGeom {
	cx, cy, inner, outer := m.radii(w, h)
	g := &pieGeom{w: w, h: h, cx: cx, cy: cy, inner: inner, outer: outer}
	for _, sl := range m.layout {
		g.paths = append(g.paths, &vpath{cmds: shape.Sector(float64(g.cx), float64(g.cy), float64(g.inner),
			float64(g.outer), sl.StartAngle, sl.EndAngle, sl.PadAngle)})
	}
	return g
}

func (m *pieModel) draw(s surface, g *pieGeom) {
	if m.total == 0 {
		s.fillCircle(g.cx, g.cy, g.outer, m.th.border.WithAlpha(0.5))
		return
	}
	for i, p := range g.paths {
		if isPositiveFinite(m.value(i)) {
			s.fill(p, m.slices[i].color)
		}
	}
}

// index returns the slice at canvas position (x, y).
func (m *pieModel) index(g *pieGeom, x, y float32) (int, bool) {
	dx, dy := float64(x-g.cx), float64(y-g.cy)
	r := math.Hypot(dx, dy)
	if r > float64(g.outer) || r < float64(g.inner) || m.total == 0 {
		return -1, false
	}
	a := math.Atan2(dx, -dy) // clockwise from 12 o'clock
	if a < 0 {
		a += 2 * math.Pi
	}
	for i, sl := range m.layout {
		if isPositiveFinite(m.value(i)) && a >= sl.StartAngle && a < sl.EndAngle {
			return i, true
		}
	}
	return -1, false
}

// pieView holds one build's model, geometry and interaction state.
type pieView struct {
	m        *pieModel
	gen      uint64
	geom     *pieGeom
	geomGen  uint64
	hovering bool
	hoverIdx int
	ax, ay   float32
	keyed    bool
	keyIdx   int
}

func (v *pieView) set(m *pieModel) {
	v.m = m
	v.gen++
	if v.hoverIdx >= len(m.slices) {
		v.hovering = false
	}
	if v.keyIdx >= len(m.slices) {
		v.keyed = false
	}
}

func (v *pieView) current() int {
	switch {
	case v.hovering:
		return v.hoverIdx
	case v.keyed:
		return v.keyIdx
	}
	return -1
}

func (v *pieView) render(cx *ui.Cx, ref *ui.Ref, plotSize *ui.Value[pieMeasuredSize]) ui.Element {
	if cur := stringsFor(cx.App()); v.m.strings != cur {
		v.m.strings = cur
		v.m.summary = v.m.describe()
	}
	m, gen, th := v.m, v.gen, cx.Theme()
	// Measured geometry is owned by paint and pointer hit-testing closures;
	// element tree construction never reads v.geom directly.
	var measured *pieGeom
	if v.geomGen == gen && v.geom != nil {
		measured = v.geom
	}
	value := m.summary
	if v.keyed {
		value = m.pointValue(v.keyIdx)
	}
	root := ui.Div().ID(m.id).Column().Gap(6).WidthFull().MinWidth(0).Height(m.height).Shrink(0).
		Role(RoleChart).Label(m.label).Value(value).Focusable().
		OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool {
			handled, changed := v.key(e)
			if changed {
				cx.Notify()
			}
			return handled
		}).
		On(pointAction.Handle(func(cx *ui.Cx, i int) error {
			changed, err := v.point(i)
			if err != nil {
				return err
			}
			if changed {
				cx.Notify()
			}
			return nil
		}))
	if m.onClick != nil {
		root.OnClick(func(cx *ui.Cx) {
			if i := v.current(); i >= 0 {
				emit(m.owner, cx, func(cx *ui.Cx) { m.onClick(cx, m.hover(i)) })
			}
		})
	}
	if m.private {
		root.Private()
	}
	if m.title != "" {
		root.Child(ui.Text(m.title).FontSize(13).FontWeight(ui.Semibold).Truncate())
	}
	// The canvas is about square, so the legend sits next to the pie and
	// both are centered.
	side := m.height
	if m.title != "" {
		side -= 24
	}
	side = max(0, side)
	canvas := ui.Canvas(func(p *ui.Painter) {
		w, h := p.Size()
		g := measured
		if g == nil || g.w != w || g.h != h {
			g = m.geometry(w, h)
		}
		m.draw(painterSurface{p}, g)
		if g != measured {
			measured = g
			if gen == v.gen {
				v.geom, v.geomGen = g, gen
			}
		}
	}).ID("plot").Ref(ref).Width(side).Shrink(1).MinWidth(0).MinHeight(0).
		OnPointerMove(func(cx *ui.Cx, e ui.PointerEvent) {
			if v.pointer(measured, e.LocalX, e.LocalY) {
				cx.Notify()
			}
		}).
		OnPointerLeave(func(cx *ui.Cx) {
			if v.hovering {
				v.hovering = false
				cx.Notify()
			}
		})
	if m.onClick != nil {
		canvas.OnDrag(func(cx *ui.Cx, e ui.DragEvent) { v.drag(cx, m, ref, measured, e) })
	}
	if i := v.current(); i >= 0 {
		if v.hovering {
			canvas.Child(tooltipAt(cx, v.ax, v.ay, m.hover(i), m.tooltip))
		} else {
			canvas.OnSizeChange(func(_ *ui.Cx, s ui.Size) {
				plotSize.Set(pieMeasuredSize{w: s.Width, h: s.Height, valid: true})
			})
			if sz := plotSize.Get(cx); sz.valid {
				cx0, cy0, inner, outer := m.radii(sz.w, sz.h)
				sl := m.layout[i]
				mid := (sl.StartAngle + sl.EndAngle) / 2
				r := float64(inner+outer) / 2
				ax := cx0 + float32(r*math.Sin(mid))
				ay := cy0 - float32(r*math.Cos(mid))
				canvas.Child(tooltipAt(cx, ax, ay, m.hover(i), m.tooltip))
			}
		}
	}
	var items []legendItem
	for i, s := range m.slices {
		items = append(items, legendItem{name: s.name, color: s.color, value: m.share(i)})
	}
	body := ui.Div().Row().Gap(16).Grow(1).MinHeight(0).JustifyContent(ui.Center).Child(canvas)
	switch m.legend {
	case Top:
		root.Child(legend(th, items, false, false))
	case Right:
		body.Child(legend(th, items, true, false))
	}
	root.Child(body)
	if m.legend == Bottom {
		root.Child(legend(th, items, false, false))
	}
	return root
}

func (v *pieView) pointer(g *pieGeom, x, y float32) bool {
	if g == nil {
		if !v.hovering {
			return false
		}
		v.hovering = false
		return true
	}
	wasHovering, wasHoverIdx := v.hovering, v.hoverIdx
	wasKeyed := v.keyed
	wasAX, wasAY := v.ax, v.ay
	v.ax, v.ay = x, y
	v.hoverIdx, v.hovering = v.m.index(g, x, y)
	if v.hovering {
		v.keyed = false
	}
	return v.hovering != wasHovering ||
		v.keyed != wasKeyed ||
		(v.hovering && (v.hoverIdx != wasHoverIdx || v.ax != wasAX || v.ay != wasAY))
}

func (v *pieView) drag(cx *ui.Cx, m *pieModel, ref *ui.Ref, g *pieGeom, e ui.DragEvent) {
	switch e.Phase {
	case ui.DragStart:
		if v.pointer(g, e.LocalX, e.LocalY) {
			cx.Notify()
		}
	case ui.DragMove:
	case ui.DragEnd:
		if ref.ID() == "" {
			return
		}
		if v.pointer(g, e.LocalX, e.LocalY) {
			cx.Notify()
		}
		if v.hovering && math.Hypot(float64(e.DX), float64(e.DY)) < clickSlop {
			emit(m.owner, cx, func(cx *ui.Cx) { m.onClick(cx, m.hover(v.hoverIdx)) })
		}
	}
}

func (v *pieView) key(e ui.KeyEvent) (handled, changed bool) {
	n := len(v.m.slices)
	if e.Mods != 0 || n == 0 {
		return false, false
	}
	cur := v.current()
	i := 0
	switch e.Key {
	case "escape":
		if !v.keyed && !v.hovering {
			return false, false
		}
		v.keyed, v.hovering = false, false
		return true, true
	case "left":
		i = n - 1
		if cur >= 0 {
			i = max(0, cur-1)
		}
	case "right":
		if cur >= 0 {
			i = min(n-1, cur+1)
		}
	case "home":
	case "end":
		i = n - 1
	default:
		return false, false
	}
	changed = !v.keyed || v.keyIdx != i || v.hovering
	v.keyIdx, v.keyed, v.hovering = i, true, false
	return true, changed
}

func (v *pieView) point(i int) (bool, error) {
	if i < 0 || i >= len(v.m.slices) {
		return false, fmt.Errorf("%w: chart %q has slices 0 to %d, not %d", ui.ErrInvalidInput, v.m.id, len(v.m.slices)-1, i)
	}
	if v.keyed && v.keyIdx == i && !v.hovering {
		return false, nil
	}
	v.keyIdx, v.keyed, v.hovering = i, true, false
	return true, nil
}
