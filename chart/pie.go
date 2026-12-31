package chart

import (
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/chart/internal/shape"
	"github.com/linuxsong/ambi/core"
)

// PieSlice is one value of a pie chart. Create it with Slice.
type PieSlice struct {
	label  string
	value  float64
	color  core.Color
	hasCol bool
}

// Slice returns a pie slice. Values that are not positive (or NaN) get no area.
func Slice(label string, value float64) *PieSlice {
	return &PieSlice{label: label, value: value}
}

// Color sets the slice color instead of the chart's palette color.
// Calling Color on a nil *PieSlice is a safe no-op returning nil.
func (s *PieSlice) Color(c core.Color) *PieSlice {
	if s == nil {
		return nil
	}
	s.color, s.hasCol = c, true
	return s
}

// PieChart configures an interactive pie or donut chart. Call Element to obtain
// a core.Element suitable for inclusion in a core element tree.
//
// Slices start at 12 o'clock and run clockwise in the given order; hovering
// shows a tooltip with the slice's value and share inside a pass-through
// core.Overlay.
//
// Identity and privacy match XYChart:
//   - Key, GlobalKey, and ScopeID attach to the outer mounted component shell.
//   - ID, Private, and RoleChart semantics attach directly to the inner chart
//     root container.
//
// Highlighting: the arrow keys, Home, and End (and the Agent action
// chart.point with the slice index) highlight a slice: its tooltip shows and
// the chart's Value describes it; Escape clears it. Hovering shows the tooltip
// without changing Value. With OnClick, clicking a slice, pressing Enter or
// Space on a highlighted slice, or triggering semantic activate on a
// highlighted slice invokes OnClick.
type PieChart struct {
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey core.GlobalKey

	slices  []*PieSlice
	donut   float32
	pad     float32
	legend  Position
	colors  []core.Color
	tooltip func(cx *core.Cx, h Hover) core.Element
	onClick func(cx *core.Cx, h Hover)
	title   string
	label   string
	height  float32
	private bool
}

// Pie returns a pie chart of slices with a default height of 200 logical pixels
// and a legend on the right. Use ID, Key, GlobalKey, or ScopeID to identify it
// and finalize with Element.
func Pie(slices ...*PieSlice) *PieChart {
	return &PieChart{slices: slices, height: 200, legend: Right}
}

// ID sets the explicit external node ID on the chart's inner RoleChart root.
func (c *PieChart) ID(id string) *PieChart {
	if c == nil {
		return nil
	}
	c.id = id
	return c
}

// ScopeID establishes a descendant semantic path namespace on the chart's outer
// mounted component shell.
func (c *PieChart) ScopeID(id string) *PieChart {
	if c == nil {
		return nil
	}
	c.scopeID = id
	return c
}

// Key sets the explicit reconciliation key on the chart's outer mounted
// component shell.
func (c *PieChart) Key(key string) *PieChart {
	if c == nil {
		return nil
	}
	c.key = key
	c.hasKey = true
	return c
}

// GlobalKey sets the cross-parent migration key on the chart's outer mounted
// component shell.
func (c *PieChart) GlobalKey(key core.GlobalKey) *PieChart {
	if c == nil {
		return nil
	}
	c.globalKey = key
	return c
}

// Donut makes a ring: the inner radius is ratio times the outer radius, clamped
// to [0, 0.95]. Non-finite values fail during reconciliation.
func (c *PieChart) Donut(ratio float32) *PieChart {
	if c == nil {
		return nil
	}
	c.donut = ratio
	return c
}

// PadAngle sets the gap between slices in radians (0.02 is a thin gap).
// Negative values clamp to 0; non-finite values fail during reconciliation.
func (c *PieChart) PadAngle(rad float32) *PieChart {
	if c == nil {
		return nil
	}
	c.pad = rad
	return c
}

// Legend places the read-only legend (default Right; NoLegend hides it; unknown
// values fall back to NoLegend). Legend rows show each slice's share.
func (c *PieChart) Legend(p Position) *PieChart {
	if c == nil {
		return nil
	}
	c.legend = p
	return c
}

// Colors replaces the default palette (see Palette).
func (c *PieChart) Colors(colors ...core.Color) *PieChart {
	if c == nil {
		return nil
	}
	c.colors = colors
	return c
}

// Tooltip replaces what the tooltip card shows (the card stays); DefaultTooltip
// returns the default content (slice label, value, and share).
func (c *PieChart) Tooltip(content func(cx *core.Cx, h Hover) core.Element) *PieChart {
	if c == nil {
		return nil
	}
	c.tooltip = content
	return c
}

// OnClick runs fn when a slice is clicked, Enter or Space is pressed while a
// slice is highlighted, or semantic activate runs on a highlighted slice.
func (c *PieChart) OnClick(fn func(cx *core.Cx, h Hover)) *PieChart {
	if c == nil {
		return nil
	}
	c.onClick = fn
	return c
}

// Title shows a title above the chart; it also serves as the semantic label
// unless Label is set.
func (c *PieChart) Title(s string) *PieChart {
	if c == nil {
		return nil
	}
	c.title = s
	return c
}

// Label sets the semantic label without showing a visible title.
func (c *PieChart) Label(s string) *PieChart {
	if c == nil {
		return nil
	}
	c.label = s
	return c
}

// Height sets the chart's height in logical pixels (default 200). Must be
// finite and positive.
func (c *PieChart) Height(px float32) *PieChart {
	if c == nil {
		return nil
	}
	c.height = px
	return c
}

// Private marks the chart's inner semantic root and descendants as
// privacy-sensitive.
func (c *PieChart) Private() *PieChart {
	if c == nil {
		return nil
	}
	c.private = true
	return c
}

type piePropsSnapshot struct {
	id      string
	slices  []PieSlice
	hasItem []bool
	donut   float32
	pad     float32
	legend  Position
	colors  []core.Color
	tooltip func(cx *core.Cx, h Hover) core.Element
	onClick func(cx *core.Cx, h Hover)
	title   string
	label   string
	height  float32
	private bool
}

func (c *PieChart) freeze() *piePropsSnapshot {
	snap := &piePropsSnapshot{
		id:      c.id,
		donut:   c.donut,
		pad:     c.pad,
		legend:  c.legend,
		colors:  slices.Clone(c.colors),
		tooltip: c.tooltip,
		onClick: c.onClick,
		title:   c.title,
		label:   c.label,
		height:  c.height,
		private: c.private,
	}
	if len(c.slices) > 0 {
		snap.slices = make([]PieSlice, len(c.slices))
		snap.hasItem = make([]bool, len(c.slices))
		for i, s := range c.slices {
			if s != nil {
				snap.slices[i] = *s
				snap.hasItem[i] = true
			}
		}
	}
	return snap
}

// Element freezes c into an immutable snapshot and returns a core.Element
// mounted as a stateful pie chart component. Calling Element on a nil *PieChart
// returns nil.
func (c *PieChart) Element() core.Element {
	if c == nil {
		return nil
	}
	snap := c.freeze()
	m := core.MountWith(snap, newPieComponent)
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

func (snap *piePropsSnapshot) errorf(format string, args ...any) error {
	if snap.id == "" {
		return fmt.Errorf("chart: "+format, args...)
	}
	return fmt.Errorf("chart %q: "+format, append([]any{snap.id}, args...)...)
}

func (snap *piePropsSnapshot) resolve(th *core.Theme, strs *stringSetData) (*pieModel, error) {
	if strs == nil {
		strs = defaultStringSetData
	}
	if !finite32(snap.height) || snap.height <= 0 {
		return nil, snap.errorf("Height must be finite and positive, got %v", snap.height)
	}
	if !finite32(snap.donut) {
		return nil, snap.errorf("Donut must be finite, got %v", snap.donut)
	}
	if !finite32(snap.pad) {
		return nil, snap.errorf("PadAngle must be finite, got %v", snap.pad)
	}
	m := &pieModel{
		id:      snap.id,
		title:   snap.title,
		label:   snap.title,
		donut:   max(0, min(snap.donut, 0.95)),
		pad:     max(0, snap.pad),
		legend:  normalizeLegendPosition(snap.legend),
		tooltip: snap.tooltip,
		onClick: snap.onClick,
		height:  snap.height,
		private: snap.private,
		th:      themeOf(th),
		strings: strs,
	}
	if snap.label != "" {
		m.label = snap.label
	}
	palette := snap.colors
	if len(palette) == 0 {
		palette = defaultPalette(th)
	}
	values := make([]float64, 0, len(snap.slices))
	for i, s := range snap.slices {
		if !snap.hasItem[i] {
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
		// Keep percentages independent of padding when raw sum overflows float64.
		for _, v := range values {
			if isPositiveFinite(v) {
				m.scaledTotal += v / 1e308
			}
		}
	}
	m.layout = shape.Pie(values, 0, 2*math.Pi, float64(m.pad), shape.Unsorted)
	m.summary = m.describe()
	return m, nil
}

type pieModel struct {
	id, title   string
	label       string
	slices      []rseries
	total       float64
	scaledTotal float64 // in units of 1e308 when total overflows
	layout      []shape.Slice
	donut       float32
	pad         float32
	legend      Position
	tooltip     func(cx *core.Cx, h Hover) core.Element
	onClick     func(cx *core.Cx, h Hover)
	height      float32
	private     bool
	th          themeColors
	strings     *stringSetData
	summary     string
}

func (m *pieModel) resolvedStrings() *stringSetData {
	if m.strings != nil {
		return m.strings
	}
	return defaultStringSetData
}

func (m *pieModel) missing() string {
	return m.resolvedStrings().missing
}

func (m *pieModel) value(i int) float64 { return m.slices[i].values[0] }

func isPositiveFinite(v float64) bool { return v > 0 && finite64(v) }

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
	return Hover{
		Index:  i,
		X:      float64(i),
		Label:  s.name,
		Values: []Value{{Series: s.name, Value: s.values[0], Color: s.color}},
		tip:    &tipFormat{share: m.share(i)},
	}
}

func (m *pieModel) sliceSummary(i int) SliceSummary {
	return SliceSummary{
		Name:  m.slices[i].name,
		Value: formatValueWithMissing(m.value(i), m.missing()),
		Share: m.share(i),
	}
}

func (m *pieModel) pointValue(i int) string {
	return m.resolvedStrings().pieSlice(m.sliceSummary(i))
}

func (m *pieModel) describe() string {
	sl := make([]SliceSummary, len(m.slices))
	for i := range m.slices {
		sl[i] = m.sliceSummary(i)
	}
	total := formatValueWithMissing(m.total, m.missing())
	if m.scaledTotal != 0 {
		total = strconv.FormatFloat(m.scaledTotal, 'f', -1, 64) + "e+308"
	}
	return m.resolvedStrings().pieSummary(PieSummary{
		Slices: sl,
		Total:  total,
	})
}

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
	g.paths = make([]*vpath, len(m.layout))
	for i, sl := range m.layout {
		g.paths[i] = &vpath{cmds: shape.Sector(
			float64(g.cx), float64(g.cy), float64(g.inner),
			float64(g.outer), sl.StartAngle, sl.EndAngle, sl.PadAngle,
		)}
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

func (m *pieModel) index(g *pieGeom, x, y float32) (int, bool) {
	return m.indexWithRadii(g.cx, g.cy, g.inner, g.outer, x, y)
}

func (m *pieModel) indexAt(w, h, x, y float32) (int, bool) {
	cx, cy, inner, outer := m.radii(w, h)
	return m.indexWithRadii(cx, cy, inner, outer, x, y)
}

func (m *pieModel) indexWithRadii(cx, cy, inner, outer, x, y float32) (int, bool) {
	dx, dy := float64(x-cx), float64(y-cy)
	r := math.Hypot(dx, dy)
	if outer <= 0 || r > float64(outer) || r < float64(inner) || m.total == 0 {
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

type pressMode uint8

const (
	pressNone pressMode = iota
	pressActive
	pressCancelled // Escape: ignore the rest of the press
)

type pieInteractState struct {
	hovering bool
	hoverIdx int
	ax, ay   float32

	keyed  bool
	keyIdx int

	press        pressMode
	downX, downY float32
}

func (s pieInteractState) current(n int) int {
	switch {
	case s.hovering && s.hoverIdx >= 0 && s.hoverIdx < n:
		return s.hoverIdx
	case s.keyed && s.keyIdx >= 0 && s.keyIdx < n:
		return s.keyIdx
	default:
		return -1
	}
}

func (s pieInteractState) clampToCount(n int) pieInteractState {
	if s.hoverIdx >= n {
		s.hovering = false
		s.hoverIdx = 0
	}
	if s.keyIdx >= n {
		s.keyed = false
		s.keyIdx = 0
	}
	return s
}

type pieComponent struct {
	props        core.ReadSource[*piePropsSnapshot]
	interact     *core.State[pieInteractState]
	plotBox      *core.State[plotBoxState]
	rootRef      *core.Ref
	plotRef      *core.Ref
	tipAnchorRef *core.Ref

	ptrSeq   uint64
	pressPtr activePointer
}

func newPieComponent(_ *core.InitContext, props core.ReadSource[*piePropsSnapshot]) *pieComponent {
	return &pieComponent{
		props:        props,
		interact:     core.NewState(pieInteractState{}),
		plotBox:      core.NewState(plotBoxState{}),
		rootRef:      core.NewRef(),
		plotRef:      core.NewRef(),
		tipAnchorRef: core.NewRef(),
	}
}

func (comp *pieComponent) OnUnmount() {
	comp.pressPtr.clear()
}

var (
	pieBodyStyle = core.NewStyle().Row().Gap(16).Grow(1).MinHeight(0).JustifyContent(core.Center).AlignItems(core.Stretch).Build()
	piePlotBase  = core.NewStyle().Shrink(1).MinWidth(0).MinHeight(0).Build()
)

func (comp *pieComponent) Build(cx *core.Cx) core.Element {
	snap := comp.props.Get(cx)
	if snap == nil {
		return nil
	}
	strs := core.ReadEnvironment(cx, stringsEnvKey).resolved()
	m, err := snap.resolve(cx.Theme(), strs)
	if err != nil {
		return core.Fail(err)
	}
	return comp.buildView(cx, m)
}

func (comp *pieComponent) buildView(cx *core.Cx, m *pieModel) core.Element {
	st := comp.interact.Get(cx).clampToCount(len(m.slices))
	value := m.summary
	if st.keyed && st.keyIdx >= 0 && st.keyIdx < len(m.slices) {
		value = m.pointValue(st.keyIdx)
	}

	root := core.Column().Ref(comp.rootRef).Focusable(true)
	if m.id != "" {
		root.ID(m.id)
	}
	if m.private {
		root.Private()
	}
	if m.height == 200 {
		root.Style(chartRootDefaultHStyle)
	} else {
		root.Style(chartRootBaseStyle, core.NewStyle().Height(m.height).Build())
	}
	root.OnSizeChange(func(cx *core.Cx, _ core.Size) {
		comp.syncPlotBoundsFromEvent(cx)
	}).OnKeyDown(func(cx *core.Cx, ev core.KeyEvent) bool {
		return comp.handleKey(cx, m, ev)
	}).On(pointAction.Handle(func(cx *core.Cx, i int) error {
		return comp.handlePointAction(cx, m, i)
	}))

	side := m.height
	if m.title != "" {
		side -= 24
	}
	side = max(0, side)

	var box plotBoxState
	if st.keyed && !st.hovering {
		box = comp.plotBox.Get(cx)
	}
	plotDiv := comp.buildPlotDiv(m, st, side, box)

	items := make([]legendItem, len(m.slices))
	for i, s := range m.slices {
		items[i] = legendItem{name: s.name, color: s.color, value: m.share(i)}
	}
	body := core.Div(plotDiv).Style(pieBodyStyle)
	var lg core.Element
	if m.legend != NoLegend {
		lg = buildLegend(m.id != "", cx.Theme(), items, m.legend == Right, false, nil)
	}
	attachChartChildren(root, m.id, m.title, m.legend, body, lg)

	sem := core.NewSemantics().Role(RoleChart).Label(m.label).Value(value)
	if m.onClick != nil {
		sem.OnActivate(func(cx *core.Cx) {
			if i := comp.interact.Peek().current(len(m.slices)); i >= 0 {
				m.onClick(cx, m.hover(i))
			}
		})
	}
	return core.WithSemantics(sem.Build(), root)
}

func (comp *pieComponent) buildPlotDiv(m *pieModel, st pieInteractState, side float32, box plotBoxState) *core.DivElement {
	canvas := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		g := m.geometry(sz.Width, sz.Height)
		m.draw(painterSurface{p}, g)
	}).Style(chartCanvasFillStyle)

	plotDiv := core.Div(canvas).
		Ref(comp.plotRef).
		Style(piePlotBase, core.NewStyle().Width(side).Build()).
		OnSizeChange(func(cx *core.Cx, sz core.Size) {
			comp.syncPlotBounds(cx, sz)
		}).
		OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
			return comp.handlePointer(cx, m, ev)
		})
	if m.id != "" {
		plotDiv.ID("plot")
	}

	if i := st.current(len(m.slices)); i >= 0 {
		if anchorX, anchorY, ok := m.tooltipAnchor(st, i, box); ok {
			h := m.hover(i)
			if m.tooltip != nil || len(tooltipRows(h, tipFormatOf(h))) > 0 {
				anchorEl, overlayEl := tooltipOverlay(m.id != "", comp.tipAnchorRef, anchorX, anchorY, h, m.tooltip, m.private)
				plotDiv.Child(anchorEl)
				plotDiv.Child(overlayEl)
			}
		}
	}
	return plotDiv
}

func (comp *pieComponent) syncPlotBounds(cx *core.Cx, sz core.Size) {
	rect := core.Rect{Width: sz.Width, Height: sz.Height}
	if bounds, ok := cx.NodeBounds(comp.plotRef.NodeID()); ok {
		rect = bounds
	}
	comp.plotBox.Set(plotBoxState{rect: rect, valid: true})
}

func (comp *pieComponent) syncPlotBoundsFromEvent(cx *core.Cx) {
	if bounds, ok := cx.NodeBounds(comp.plotRef.NodeID()); ok {
		comp.plotBox.Set(plotBoxState{rect: bounds, valid: true})
	}
}

func (m *pieModel) tooltipAnchor(st pieInteractState, i int, box plotBoxState) (x, y float32, ok bool) {
	if i < 0 || i >= len(m.layout) {
		return 0, 0, false
	}
	if st.hovering {
		if !finite32(st.ax) || !finite32(st.ay) {
			return 0, 0, false
		}
		return st.ax, st.ay, true
	}
	if !box.valid {
		return 0, 0, false
	}
	cx0, cy0, inner, outer := m.radii(box.rect.Width, box.rect.Height)
	sl := m.layout[i]
	mid := (sl.StartAngle + sl.EndAngle) / 2
	r := float64(inner+outer) / 2
	ax := cx0 + float32(r*math.Sin(mid))
	ay := cy0 - float32(r*math.Cos(mid))
	if !finite32(ax) || !finite32(ay) {
		return 0, 0, false
	}
	return ax, ay, true
}

func (comp *pieComponent) handlePointer(cx *core.Cx, m *pieModel, ev core.PointerEvent) bool {
	switch ev.Phase {
	case core.PointerMove:
		return comp.handlePointerMove(m, ev)
	case core.PointerLeave:
		return comp.handlePointerLeave()
	case core.PointerDown:
		return comp.handlePointerDown(cx, m, ev)
	case core.PointerUp:
		return comp.handlePointerUp(cx, m, ev)
	case core.PointerCancel:
		return comp.handlePointerCancel(ev)
	default:
		return false
	}
}

func (comp *pieComponent) handlePointerMove(m *pieModel, ev core.PointerEvent) bool {
	cur := comp.interact.Peek()
	if comp.pressPtr.active || cur.press != pressNone {
		if !comp.pressPtr.matches(ev) {
			return false
		}
		cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
		comp.interact.Set(cur)
		return true
	}
	cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
	idx, ok := m.indexAt(ev.TargetSize.Width, ev.TargetSize.Height, ev.LocalPosition.X, ev.LocalPosition.Y)
	cur.hoverIdx, cur.hovering = idx, ok
	if ok {
		cur.keyed = false
	}
	comp.interact.Set(cur)
	return false
}

func (comp *pieComponent) handlePointerLeave() bool {
	cur := comp.interact.Peek()
	if comp.pressPtr.active || cur.press != pressNone || !cur.hovering {
		return false
	}
	cur.hovering = false
	comp.interact.Set(cur)
	return false
}

func (comp *pieComponent) handlePointerDown(cx *core.Cx, m *pieModel, ev core.PointerEvent) bool {
	if ev.Button != core.PointerButtonPrimary || m.onClick == nil {
		return false
	}
	cur := comp.interact.Peek()
	if comp.pressPtr.active || cur.press != pressNone {
		return false
	}
	cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
	idx, ok := m.indexAt(ev.TargetSize.Width, ev.TargetSize.Height, ev.LocalPosition.X, ev.LocalPosition.Y)
	cur.hoverIdx, cur.hovering = idx, ok
	if ok {
		cur.keyed = false
	}
	gen := comp.ptrSeq + 1
	comp.ptrSeq = gen
	comp.pressPtr = activePointer{active: true, id: ev.PointerID, typ: ev.Type, gen: gen}
	handle := cx.CapturePointer(ev.Target, ev.PointerID, func(_ *core.Cx) {
		comp.losePress(gen)
	})
	if !handle.Valid() {
		if comp.pressPtr.matchesGen(gen) {
			comp.pressPtr.clear()
		}
		comp.interact.Set(cur)
		return false
	}
	comp.pressPtr.cap = handle
	cur.press = pressActive
	cur.downX, cur.downY = ev.LocalPosition.X, ev.LocalPosition.Y
	comp.interact.Set(cur)
	if comp.rootRef.NodeID().Valid() {
		cx.Focus(comp.rootRef.NodeID())
	}
	return true
}

func (comp *pieComponent) handlePointerUp(cx *core.Cx, m *pieModel, ev core.PointerEvent) bool {
	if ev.Button != core.PointerButtonPrimary || !comp.pressPtr.matches(ev) {
		return false
	}
	cur := comp.interact.Peek()
	was := cur.press
	handle := comp.pressPtr.cap
	comp.pressPtr.clear()
	cur.press = pressNone
	cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
	idx, ok := m.indexAt(ev.TargetSize.Width, ev.TargetSize.Height, ev.LocalPosition.X, ev.LocalPosition.Y)
	cur.hoverIdx, cur.hovering = idx, ok
	if ok {
		cur.keyed = false
	}
	comp.interact.Set(cur)
	if handle.Valid() {
		cx.ReleasePointer(handle)
	}
	if was == pressActive && m.onClick != nil && ok &&
		math.Hypot(float64(ev.LocalPosition.X-cur.downX), float64(ev.LocalPosition.Y-cur.downY)) < clickSlop {
		m.onClick(cx, m.hover(idx))
	}
	return true
}

func (comp *pieComponent) handlePointerCancel(ev core.PointerEvent) bool {
	if !comp.pressPtr.matches(ev) || !isPrimaryOrZeroCancel(ev.Button) {
		return false
	}
	return comp.cancelPress()
}

func (comp *pieComponent) losePress(gen uint64) bool {
	if !comp.pressPtr.matchesGen(gen) {
		return false
	}
	return comp.cancelPress()
}

func (comp *pieComponent) cancelPress() bool {
	comp.pressPtr.clear()
	cur := comp.interact.Peek()
	if cur.press == pressNone {
		return false
	}
	cur.press = pressNone
	comp.interact.Set(cur)
	return true
}

func (comp *pieComponent) handleKey(cx *core.Cx, m *pieModel, ev core.KeyEvent) bool {
	n := len(m.slices)
	if ev.Modifiers != core.ModifierNone || n == 0 {
		return false
	}
	cur := comp.interact.Peek().clampToCount(n)
	pos := cur.current(n)
	switch ev.Key {
	case core.KeyEnter, core.KeySpace:
		if m.onClick == nil || pos < 0 {
			return false
		}
		m.onClick(cx, m.hover(pos))
		return true
	case core.KeyEscape:
		return comp.handleEscapeKey(cur)
	case core.KeyLeft, core.KeyRight, core.KeyHome, core.KeyEnd:
		i := 0
		switch ev.Key {
		case core.KeyLeft:
			i = n - 1
			if pos >= 0 {
				i = max(0, pos-1)
			}
		case core.KeyRight:
			if pos >= 0 {
				i = min(n-1, pos+1)
			}
		case core.KeyEnd:
			i = n - 1
		default:
			i = 0
		}
		comp.syncPlotBoundsFromEvent(cx)
		cur.keyIdx, cur.keyed, cur.hovering = i, true, false
		comp.interact.Set(cur)
		return true
	default:
		return false
	}
}

func (comp *pieComponent) handleEscapeKey(cur pieInteractState) bool {
	switch {
	case cur.press == pressActive:
		cur.press = pressCancelled
	case cur.keyed || cur.hovering:
		cur.keyed, cur.hovering = false, false
	default:
		return false
	}
	comp.interact.Set(cur)
	return true
}

func (comp *pieComponent) handlePointAction(cx *core.Cx, m *pieModel, i int) error {
	if len(m.slices) == 0 {
		return fmt.Errorf("%w: chart %q has no slices", core.ErrInvalidInput, m.id)
	}
	if i < 0 || i >= len(m.slices) {
		return fmt.Errorf("%w: chart %q has slices 0 to %d, not %d", core.ErrInvalidInput, m.id, len(m.slices)-1, i)
	}
	comp.syncPlotBoundsFromEvent(cx)
	cur := comp.interact.Peek()
	cur.keyIdx, cur.keyed, cur.hovering = i, true, false
	comp.interact.Set(cur)
	return nil
}
