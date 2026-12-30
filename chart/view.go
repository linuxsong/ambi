package chart

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/core"
)

// Agent actions of charts, dispatched to the chart element (invoke with target
// set to the chart's ID).
var (
	// brushAction selects an X range like brushing: {"from": ..., "to": ...}
	// with numbers in X units (Unix ms for XTime), RFC 3339 times on XTime
	// charts, or category names on XCategories charts. Charts offer it when
	// OnBrush is set.
	brushAction = core.NewActionOf[brushArg]("chart.brush", core.Interact)
	// pointAction highlights point i (slice i of a pie chart) as the arrow
	// keys do; the chart's Value then describes that point.
	pointAction = core.NewActionOf[int]("chart.point", core.Interact)
	// legendAction clicks legend entry i (series in legend order) of an
	// XYChart with a legend: the action of the entries, offered on the chart
	// too. Command and Shift held during a pointer click toggle.
	legendAction = core.NewActionOf[int]("chart.legend", core.Interact)
)

type brushArg struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

const (
	clickSlop = 4  // a press moving less than this is a click, not a brush
	tipGap    = 12 // between the anchor point and its tooltip
)

type dragMode uint8

const (
	dragNone dragMode = iota
	dragActive
	dragCancelled // Escape: ignore the rest of the drag
)

type plotBoxState struct {
	rect  core.Rect
	valid bool
}

type hiddenState struct {
	names  []string
	hidden []bool
}

func (h hiddenState) hasHidden() bool {
	return hasAnyTrue(h.hidden)
}

func hiddenStateEqual(a, b hiddenState) bool {
	return slices.Equal(a.names, b.names) && slices.Equal(a.hidden, b.hidden)
}

func (h hiddenState) effectiveMask(series []*rseries) []bool {
	if !h.hasHidden() || !seriesNamesEqual(h.names, series) {
		return nil
	}
	return h.hidden
}

func seriesNamesEqual(names []string, series []*rseries) bool {
	if len(names) != len(series) {
		return false
	}
	for i, s := range series {
		if names[i] != s.name {
			return false
		}
	}
	return true
}

func collectSeriesNames(series []*rseries) []string {
	names := make([]string, len(series))
	for i, s := range series {
		names[i] = s.name
	}
	return names
}

// activePointer tracks the sole pointer stream currently owning an active
// drag, press, or legend gesture so concurrent pointers, unrelated PointerUp
// events, secondary-button cancels, and stale onLost callbacks cannot interfere.
type activePointer struct {
	active bool
	id     core.PointerID
	typ    core.PointerType
	gen    uint64
	cap    core.CaptureHandle
}

func (p *activePointer) matches(ev core.PointerEvent) bool {
	return p.active && p.id == ev.PointerID && p.typ == ev.Type
}

func (p *activePointer) matchesGen(gen uint64) bool {
	return p.active && p.gen == gen
}

func (p *activePointer) clear() {
	*p = activePointer{}
}

func isPrimaryOrZeroCancel(btn core.PointerButton) bool {
	return btn == core.PointerButtonNone || btn == core.PointerButtonPrimary
}

type xyInteractState struct {
	hovering         bool
	hoverIdx         int
	hoverBucketLayer int // 1-based layer index for overlapping time buckets (0: m.endTimes)
	ax, ay           float32

	keyed  bool
	keyIdx int

	drag         dragMode
	downX, downY float32
	bx0, bx1     float32
}

func (s xyInteractState) bucketEnds(m *model) []time.Time {
	if s.hovering && m.buckets && m.hit == nil && s.hoverBucketLayer > 0 {
		if j := s.hoverBucketLayer - 1; j < len(m.layers) && len(m.layers[j].ends) > 0 {
			return m.layers[j].ends
		}
	}
	return m.endTimes
}

func (s xyInteractState) current(n int) int {
	switch {
	case s.hovering && s.hoverIdx >= 0 && s.hoverIdx < n:
		return s.hoverIdx
	case s.keyed && s.keyIdx >= 0 && s.keyIdx < n:
		return s.keyIdx
	default:
		return -1
	}
}

func (s xyInteractState) isBrushing() bool {
	return s.drag == dragActive && s.bx0 != s.bx1 &&
		math.Hypot(float64(s.ax-s.downX), float64(s.ay-s.downY)) >= clickSlop
}

func (s xyInteractState) clampToCount(n int) xyInteractState {
	if s.hoverIdx >= n {
		s.hovering = false
		s.hoverIdx = 0
		s.hoverBucketLayer = 0
	}
	if s.keyIdx >= n {
		s.keyed = false
		s.keyIdx = 0
	}
	return s
}

// xyComponent is the framework-owned component instance backing an *XYChart.
// Build reads only props and core.State/CustomState and never mutates instance
// fields; paint-written hit-test caches (lastPlot, lastPlotModel,
// lastPostedMetrics) are never read by Build.
type xyComponent struct {
	props      core.ReadSource[*xyPropsSnapshot]
	interact   *core.State[xyInteractState]
	hidden     *core.CustomState[hiddenState]
	plotBox    *core.State[plotBoxState]
	padMetrics *core.State[padMetricsState]

	rootRef      *core.Ref
	plotRef      *core.Ref
	tipAnchorRef *core.Ref
	handle       *core.Handle

	// Event-only pointer capture bookkeeping.
	ptrSeq        uint64
	dragPtr       activePointer
	legendPtr     activePointer
	pressedLeg    int
	lastPlot      *plot
	lastPlotModel *model
	lastPlotMode  bool // true when lastPlot came from Paint (real MeasureText)

	// Paint-only last posted metrics to avoid redundant Handle.Update calls.
	lastPostedMetrics padMetricsState
}

func newXYComponent(ic *core.InitContext, props core.ReadSource[*xyPropsSnapshot]) *xyComponent {
	comp := &xyComponent{
		props:        props,
		interact:     core.NewState(xyInteractState{}),
		hidden:       core.NewCustomState(hiddenState{}, hiddenStateEqual),
		plotBox:      core.NewState(plotBoxState{}),
		padMetrics:   core.NewState(padMetricsState{}),
		rootRef:      core.NewRef(),
		plotRef:      core.NewRef(),
		tipAnchorRef: core.NewRef(),
		pressedLeg:   -1,
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		snap := comp.props.Get(cx)
		if snap == nil {
			return nil
		}
		hs := comp.hidden.Peek()
		if !hs.hasHidden() {
			return nil
		}
		strs := core.ReadEnvironment(cx, stringsEnvKey).resolved()
		m, err := snap.resolve(cx.Theme(), strs)
		if err != nil {
			return nil
		}
		if !seriesNamesEqual(hs.names, m.series) {
			comp.hidden.Set(hiddenState{names: collectSeriesNames(m.series)})
		}
		return nil
	})
	return comp
}

func (comp *xyComponent) OnMount(cx *core.Cx) {
	comp.handle = cx.Handle()
}

func (comp *xyComponent) OnUnmount() {
	comp.dragPtr.clear()
	comp.legendPtr.clear()
	comp.pressedLeg = -1
}

func (comp *xyComponent) Build(cx *core.Cx) core.Element {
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

func (m *model) focusable() bool {
	return m.highlight || m.tooltip != nil || m.onClick != nil || m.onBrush != nil
}

var (
	chartRootFillStyle         = core.NewStyle().Gap(6).WidthFull().MinWidth(0).Grow(1).MinHeight(0).Build()
	chartRootBaseStyle         = core.NewStyle().Gap(6).WidthFull().MinWidth(0).Shrink(0).Build()
	chartRootDefaultHStyle     = core.NewStyle().Gap(6).WidthFull().MinWidth(0).Shrink(0).Height(200).Build()
	chartRootSparkHStyle       = core.NewStyle().Gap(6).WidthFull().MinWidth(0).Shrink(0).Height(24).Build()
	chartTitleStyle            = core.NewStyle().FontSize(13).FontWeight(core.Semibold).Truncate().Build()
	chartBodyStyle             = core.NewStyle().Row().AlignItems(core.Stretch).Gap(12).Grow(1).MinHeight(0).Build()
	chartScopeStyle            = core.NewStyle().Gap(6).WidthFull().MinWidth(0).Grow(1).MinHeight(0).Build()
	chartCanvasWrapStyle       = core.NewStyle().Grow(1).MinWidth(0).MinHeight(0).Build()
	chartCanvasFillStyle       = core.NewStyle().SizeFull().Build()
	legendVerticalStyle        = core.NewStyle().Gap(4).Shrink(0).JustifyContent(core.Center).MaxWidth(200).Build()
	legendOuterVerticalStyle   = core.NewStyle().Shrink(0).JustifyContent(core.Center).MaxWidth(200).Build()
	legendOuterHorizontalStyle = core.NewStyle().Shrink(0).WidthFull().MinWidth(0).Build()
	legendInnerHorizontalStyle = core.NewStyle().Gap(4).Grow(1).MinWidth(0).FlexWrap().GapX(14).PaddingX(4).Build()
	legendItemRowStyle         = core.NewStyle().Gap(6).AlignItems(core.Center).MinWidth(0).Build()
	legendItemButtonStyle      = core.NewStyle().Gap(6).AlignItems(core.Center).MinWidth(0).Radius(4).Cursor(core.CursorPointer).Build()
	legendSwatchBaseStyle      = core.NewStyle().Width(10).Height(10).Radius(2).Shrink(0).Build()
	legendTextStyle            = core.NewStyle().FontSize(12).TextColor(core.ColorTextMuted).Truncate().Build()
	tooltipCardStyle           = core.NewStyle().
					PaddingX(12).PaddingY(8).MinWidth(140).MaxWidth(420).
					Background(core.ColorSurface).Border(1, core.ColorBorder).Radius(8).
					Shadow(core.BoxShadow{Offset: core.Point{Y: 4}, Blur: 12, Color: core.RGBA(0x000000, 0.16)}).
					TextColor(core.ColorText).Build()
	tooltipDividerStyle = core.NewStyle().Height(1).Background(core.ColorBorder).Build()
	tooltipBodyStyle    = core.NewStyle().Gap(6).Build()
	tooltipTitleStyle   = core.NewStyle().FontSize(13).FontWeight(core.Semibold).Build()
	tooltipRowStyle     = core.NewStyle().Gap(8).AlignItems(core.Center).Build()
	tooltipNameStyle    = core.NewStyle().FontSize(13).TextColor(core.ColorTextMuted).Truncate().Grow(1).Build()
	tooltipValueStyle   = core.NewStyle().FontSize(13).Bold().PaddingLeft(16).Build()
)

func (comp *xyComponent) buildView(cx *core.Cx, base *model) core.Element {
	hs := comp.hidden.Get(cx)
	mask := hs.effectiveMask(base.series)
	m := base.withHidden(mask)

	st := comp.interact.Get(cx).clampToCount(m.n)
	idx := st.current(m.n)
	hoverEnds := st.bucketEnds(m)

	value := m.summary
	if st.keyed && st.keyIdx >= 0 && st.keyIdx < m.n {
		value = m.pointValue(st.keyIdx)
	}

	root := core.Column().Ref(comp.rootRef)
	if m.id != "" {
		root.ID(m.id)
	}
	if m.private {
		root.Private()
	}
	applyChartRootStyle(root, m)
	root.On(pointAction.Handle(func(cx *core.Cx, i int) error {
		return comp.handlePointAction(cx, m, i)
	}))
	if m.focusable() {
		root.Focusable(true).
			OnSizeChange(func(cx *core.Cx, _ core.Size) {
				comp.syncPlotBoundsFromEvent(cx)
			}).
			OnKeyDown(func(cx *core.Cx, ev core.KeyEvent) bool {
				return comp.handleKey(cx, m, ev)
			})
	}
	if m.onBrush != nil {
		root.On(brushAction.Handle(func(cx *core.Cx, a brushArg) error {
			return m.agentBrush(cx, a)
		}))
	}

	ds := drawState{index: idx, ends: hoverEnds}
	if m.onBrush != nil && st.isBrushing() {
		ds.brush, ds.bx0, ds.bx1 = true, st.bx0, st.bx1
	}

	var box plotBoxState
	var pm padMetricsState
	if m.tooltip != nil && st.keyed && idx >= 0 {
		box = comp.plotBox.Get(cx)
		pm = comp.padMetrics.Get(cx)
	}

	plotDiv := comp.buildPlotDiv(m, st, ds, idx, hoverEnds, box, pm)

	body := core.Div(plotDiv).Style(chartBodyStyle)
	var lg core.Element
	if m.legend != NoLegend {
		lg = comp.buildLegend(base, mask, cx.Theme(), m.legend == Right)
		root.On(legendAction.Handle(func(_ *core.Cx, i int) error {
			return comp.handleLegendAction(base, i)
		}))
	}
	attachChartChildren(root, m.id, m.title, m.legend, body, lg)

	sem := core.NewSemantics().Role(RoleChart).Label(m.label).Value(value)
	if m.onClick != nil {
		sem.OnActivate(func(cx *core.Cx) {
			cur := comp.interact.Peek().clampToCount(m.n)
			if i := cur.current(m.n); i >= 0 {
				clickEnds := comp.resolveClickEnds(m, i, cur)
				m.onClick(cx, m.hoverWithEnds(i, clickEnds))
			}
		})
	}
	return core.WithSemantics(sem.Build(), root)
}

func applyChartRootStyle(root *core.DivElement, m *model) {
	switch {
	case m.fill:
		root.Style(chartRootFillStyle)
	case m.height == 200:
		root.Style(chartRootDefaultHStyle)
	case m.height == 24:
		root.Style(chartRootSparkHStyle)
	default:
		root.Style(chartRootBaseStyle, core.NewStyle().Height(m.height).Build())
	}
}

func attachChartChildren(
	root *core.DivElement,
	chartID, title string,
	pos Position,
	body *core.DivElement,
	lg core.Element,
) {
	target := root
	if chartID != "" {
		target = core.Column().ScopeID(chartID).Style(chartScopeStyle)
	}
	if title != "" {
		target.Child(core.Text(title).Style(chartTitleStyle))
	}
	switch pos {
	case Top:
		target.Child(lg)
	case Right:
		body.Child(lg)
	case NoLegend, Bottom:
	}
	target.Child(body)
	if pos == Bottom {
		target.Child(lg)
	}
	if chartID != "" {
		root.Child(target)
	}
}

func (comp *xyComponent) buildPlotDiv(
	m *model,
	st xyInteractState,
	ds drawState,
	idx int,
	ends []time.Time,
	box plotBoxState,
	pm padMetricsState,
) *core.DivElement {
	canvas := core.Canvas(func(painter *core.Painter) {
		sz := painter.Size()
		s := painterSurface{painter}
		p := m.layout(s, sz.Width, sz.Height)
		m.draw(s, p, ds)
		comp.recordPaintMetrics(m, p)
	}).Style(chartCanvasFillStyle)

	plotDiv := core.Div(canvas).
		Ref(comp.plotRef).
		Style(chartCanvasWrapStyle).
		OnSizeChange(func(cx *core.Cx, sz core.Size) {
			comp.syncPlotBounds(cx, sz)
		})
	if m.id != "" {
		plotDiv.ID("plot")
	}

	if m.focusable() {
		plotDiv.OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
			return comp.handlePointer(cx, m, ev)
		})
	}

	if m.tooltip != nil && idx >= 0 && idx < m.n {
		if anchorX, anchorY, ok := m.tooltipAnchor(st, idx, box, pm); ok {
			h := m.hoverWithEnds(idx, ends)
			if m.tooltip.content != nil || len(tooltipRows(h, tipFormatOf(h))) > 0 {
				anchorEl, overlayEl := tooltipOverlay(m.id != "", comp.tipAnchorRef, anchorX, anchorY, h, m.tooltip.content, m.private)
				plotDiv.Child(anchorEl)
				plotDiv.Child(overlayEl)
			}
		}
	}
	return plotDiv
}

func (comp *xyComponent) recordPaintMetrics(m *model, p *plot) {
	comp.lastPlot = p
	comp.lastPlotModel = m
	comp.lastPlotMode = true
	next := padMetricsState{labelH: p.labelH, labelW: p.labelW, valid: true}
	if comp.handle == nil || next == comp.lastPostedMetrics {
		return
	}
	if comp.handle.Update(func(_ *core.Cx) {
		comp.padMetrics.Set(next)
	}) {
		comp.lastPostedMetrics = next
	}
}

func (comp *xyComponent) syncPlotBounds(cx *core.Cx, sz core.Size) {
	rect := core.Rect{Width: sz.Width, Height: sz.Height}
	if bounds, ok := cx.NodeBounds(comp.plotRef.NodeID()); ok {
		rect = bounds
	}
	comp.plotBox.Set(plotBoxState{rect: rect, valid: true})
	if comp.lastPlot != nil && comp.lastPlotMode {
		comp.padMetrics.Set(padMetricsState{
			labelH: comp.lastPlot.labelH,
			labelW: comp.lastPlot.labelW,
			valid:  true,
		})
	}
}

func (comp *xyComponent) syncPlotBoundsFromEvent(cx *core.Cx) {
	if bounds, ok := cx.NodeBounds(comp.plotRef.NodeID()); ok {
		comp.plotBox.Set(plotBoxState{rect: bounds, valid: true})
	}
	if comp.lastPlot != nil && comp.lastPlotMode {
		comp.padMetrics.Set(padMetricsState{
			labelH: comp.lastPlot.labelH,
			labelW: comp.lastPlot.labelW,
			valid:  true,
		})
	}
}

func (comp *xyComponent) plotForEvent(m *model, sz core.Size) *plot {
	if comp.lastPlot != nil && comp.lastPlotModel == m && comp.lastPlot.w == sz.Width && comp.lastPlot.h == sz.Height && len(comp.lastPlot.px) == m.n {
		return comp.lastPlot
	}
	return m.layoutAnchor(sz.Width, sz.Height, comp.padMetrics.Peek())
}

func (comp *xyComponent) resolveClickEnds(m *model, i int, st xyInteractState) []time.Time {
	if st.hovering && m.buckets && m.hit == nil && comp.lastPlot != nil && comp.lastPlotModel == m {
		if b := comp.lastPlot.bucketAt(m, i, st.ax); b != nil {
			return b
		}
	}
	return m.endTimes
}

func (m *model) tooltipAnchor(st xyInteractState, i int, box plotBoxState, pm padMetricsState) (x, y float32, ok bool) {
	if i < 0 || i >= m.n {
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
	p := m.layoutAnchor(box.rect.Width, box.rect.Height, pm)
	if i >= len(p.px) {
		return 0, 0, false
	}
	ax, ay := p.px[i], (p.top+p.bottom)/2
	if x0, x1, ok := p.bandX(i, m.endTimes); ok {
		ax = (x0 + x1) / 2
	}
	for _, s := range m.series {
		if val := s.values[i]; finite64(val) {
			ay = float32(p.y.Map(val))
			break
		}
	}
	if !finite32(ax) || !finite32(ay) {
		return 0, 0, false
	}
	return ax, ay, true
}

func (comp *xyComponent) handlePointer(cx *core.Cx, m *model, ev core.PointerEvent) bool {
	p := comp.plotForEvent(m, ev.TargetSize)
	switch ev.Phase {
	case core.PointerMove:
		return comp.handlePointerMove(m, p, ev)
	case core.PointerLeave:
		return comp.handlePointerLeave()
	case core.PointerDown:
		return comp.handlePointerDown(cx, m, p, ev)
	case core.PointerUp:
		return comp.handlePointerUp(cx, m, p, ev)
	case core.PointerCancel:
		return comp.handlePointerCancel(ev)
	default:
		return false
	}
}

func (p *plot) hoverBucketLayer(m *model, idx int, ok bool, x float32) int {
	if !ok || !m.buckets || m.hit != nil {
		return 0
	}
	return p.bucketLayerAt(m, idx, x) + 1
}

func (comp *xyComponent) handlePointerMove(m *model, p *plot, ev core.PointerEvent) bool {
	cur := comp.interact.Peek()
	if comp.dragPtr.active || cur.drag != dragNone {
		if !comp.dragPtr.matches(ev) {
			return false
		}
		cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
		cur.bx1 = p.clampX(ev.LocalPosition.X)
		comp.interact.Set(cur)
		return true
	}
	cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
	idx, ok := p.index(m, ev.LocalPosition.X, ev.LocalPosition.Y)
	bucketLayer := p.hoverBucketLayer(m, idx, ok, ev.LocalPosition.X)
	if m.tooltip == nil && idx == cur.hoverIdx && ok == cur.hovering && bucketLayer == cur.hoverBucketLayer && !cur.keyed {
		return false
	}
	cur.hoverIdx, cur.hovering, cur.hoverBucketLayer = idx, ok, bucketLayer
	if ok {
		cur.keyed = false
	}
	comp.interact.Set(cur)
	return false
}

func (comp *xyComponent) handlePointerLeave() bool {
	cur := comp.interact.Peek()
	if comp.dragPtr.active || cur.drag == dragActive || !cur.hovering {
		return false
	}
	cur.hovering = false
	cur.hoverBucketLayer = 0
	comp.interact.Set(cur)
	return false
}

func (comp *xyComponent) handlePointerDown(cx *core.Cx, m *model, p *plot, ev core.PointerEvent) bool {
	if ev.Button != core.PointerButtonPrimary {
		return false
	}
	cur := comp.interact.Peek()
	if comp.dragPtr.active || cur.drag != dragNone {
		return false
	}
	cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
	idx, ok := p.index(m, ev.LocalPosition.X, ev.LocalPosition.Y)
	bucketLayer := p.hoverBucketLayer(m, idx, ok, ev.LocalPosition.X)
	cur.hoverIdx, cur.hovering, cur.hoverBucketLayer = idx, ok, bucketLayer
	if ok {
		cur.keyed = false
	}
	if m.onBrush == nil && m.onClick == nil {
		comp.interact.Set(cur)
		return false
	}
	inPlot := ev.LocalPosition.X >= p.left && ev.LocalPosition.X <= p.right &&
		ev.LocalPosition.Y >= p.top && ev.LocalPosition.Y <= p.bottom
	if !inPlot {
		comp.interact.Set(cur)
		return false
	}
	gen := comp.ptrSeq + 1
	comp.ptrSeq = gen
	comp.dragPtr = activePointer{active: true, id: ev.PointerID, typ: ev.Type, gen: gen}
	handle := cx.CapturePointer(ev.Target, ev.PointerID, func(_ *core.Cx) {
		comp.loseDrag(gen)
	})
	if !handle.Valid() {
		if comp.dragPtr.matchesGen(gen) {
			comp.dragPtr.clear()
		}
		comp.interact.Set(cur)
		return false
	}
	comp.dragPtr.cap = handle
	cur.drag = dragActive
	cur.downX, cur.downY = ev.LocalPosition.X, ev.LocalPosition.Y
	cur.bx0 = p.clampX(ev.LocalPosition.X)
	cur.bx1 = cur.bx0
	comp.interact.Set(cur)
	if comp.rootRef.NodeID().Valid() {
		cx.Focus(comp.rootRef.NodeID())
	}
	return true
}

func (comp *xyComponent) handlePointerUp(cx *core.Cx, m *model, p *plot, ev core.PointerEvent) bool {
	if ev.Button != core.PointerButtonPrimary || !comp.dragPtr.matches(ev) {
		return false
	}
	cur := comp.interact.Peek()
	was := cur.drag
	handle := comp.dragPtr.cap
	comp.dragPtr.clear()
	cur.drag = dragNone
	cur.ax, cur.ay = ev.LocalPosition.X, ev.LocalPosition.Y
	cur.bx1 = p.clampX(ev.LocalPosition.X)
	idx, ok := p.index(m, ev.LocalPosition.X, ev.LocalPosition.Y)
	bucketLayer := 0
	if ok && m.buckets && m.hit == nil {
		bucketLayer = p.bucketLayerAt(m, idx, ev.LocalPosition.X) + 1
	}
	cur.hoverIdx, cur.hovering, cur.hoverBucketLayer = idx, ok, bucketLayer
	if ok {
		cur.keyed = false
	}
	comp.interact.Set(cur)
	if handle.Valid() {
		cx.ReleasePointer(handle)
	}
	if was != dragActive {
		return true
	}
	dist := math.Hypot(float64(ev.LocalPosition.X-cur.downX), float64(ev.LocalPosition.Y-cur.downY))
	if dist < clickSlop {
		if m.onClick != nil && ok {
			ends := m.endTimes
			if m.buckets && m.hit == nil {
				ends = p.bucketAt(m, idx, ev.LocalPosition.X)
			}
			m.onClick(cx, m.hoverWithEnds(idx, ends))
		}
		return true
	}
	if m.onBrush != nil && cur.bx0 != cur.bx1 {
		m.onBrush(cx, p.rangeOf(cur.bx0, cur.bx1))
	}
	return true
}

func (comp *xyComponent) handlePointerCancel(ev core.PointerEvent) bool {
	if !comp.dragPtr.matches(ev) || !isPrimaryOrZeroCancel(ev.Button) {
		return false
	}
	return comp.cancelDrag()
}

func (comp *xyComponent) loseDrag(gen uint64) bool {
	if !comp.dragPtr.matchesGen(gen) {
		return false
	}
	return comp.cancelDrag()
}

func (comp *xyComponent) cancelDrag() bool {
	comp.dragPtr.clear()
	cur := comp.interact.Peek()
	if cur.drag == dragNone {
		return false
	}
	cur.drag = dragNone
	comp.interact.Set(cur)
	return true
}

func (comp *xyComponent) handleKey(cx *core.Cx, m *model, ev core.KeyEvent) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	cur := comp.interact.Peek().clampToCount(m.n)
	switch ev.Key {
	case core.KeyEnter, core.KeySpace:
		i := cur.current(m.n)
		if m.onClick == nil || i < 0 {
			return false
		}
		ends := comp.resolveClickEnds(m, i, cur)
		m.onClick(cx, m.hoverWithEnds(i, ends))
		return true
	case core.KeyEscape:
		return comp.handleEscapeKey(cur)
	case core.KeyLeft, core.KeyRight, core.KeyHome, core.KeyEnd:
		return comp.handleNavKey(cx, m, cur, ev.Key)
	default:
		return false
	}
}

func (comp *xyComponent) handleEscapeKey(cur xyInteractState) bool {
	switch {
	case cur.drag == dragActive:
		cur.drag = dragCancelled
	case cur.keyed || cur.hovering:
		cur.keyed, cur.hovering, cur.hoverBucketLayer = false, false, 0
	default:
		return false
	}
	comp.interact.Set(cur)
	return true
}

func (comp *xyComponent) handleNavKey(cx *core.Cx, m *model, cur xyInteractState, key core.KeyName) bool {
	first, last := m.next(-1, 1), m.next(m.n, -1)
	if first < 0 {
		return false
	}
	pos := cur.current(m.n)
	var i int
	switch key {
	case core.KeyHome:
		i = first
	case core.KeyEnd:
		i = last
	case core.KeyLeft:
		i = last
		if pos >= 0 {
			i = max(first, m.next(pos, -1))
		}
	case core.KeyRight:
		i = first
		if pos >= 0 {
			if i = m.next(pos, 1); i < 0 {
				i = last
			}
		}
	default:
		return false
	}
	comp.syncPlotBoundsFromEvent(cx)
	cur.keyIdx, cur.keyed, cur.hovering, cur.hoverBucketLayer = i, true, false, 0
	comp.interact.Set(cur)
	return true
}

func (comp *xyComponent) handlePointAction(cx *core.Cx, m *model, i int) error {
	if m.n == 0 {
		return fmt.Errorf("%w: chart %q has no points", core.ErrInvalidInput, m.id)
	}
	if i < 0 || i >= m.n {
		return fmt.Errorf("%w: chart %q has points 0 to %d, not %d", core.ErrInvalidInput, m.id, m.n-1, i)
	}
	comp.syncPlotBoundsFromEvent(cx)
	cur := comp.interact.Peek()
	cur.keyIdx, cur.keyed, cur.hovering, cur.hoverBucketLayer = i, true, false, 0
	comp.interact.Set(cur)
	return nil
}

func (comp *xyComponent) handleLegendAction(base *model, i int) error {
	if len(base.series) == 0 {
		return fmt.Errorf("%w: chart %q has no legend entries", core.ErrInvalidInput, base.id)
	}
	if i < 0 || i >= len(base.series) {
		return fmt.Errorf("%w: chart %q has legend entries 0 to %d, not %d", core.ErrInvalidInput, base.id, len(base.series)-1, i)
	}
	comp.legendClick(base, i, core.ModifierNone)
	return nil
}

// legendClick shows only series index, or all series when it is already the
// only visible one; with Command or Shift it toggles just that series while
// keeping at least one visible.
func (comp *xyComponent) legendClick(base *model, index int, mods core.Modifiers) {
	all := base.series
	if index < 0 || index >= len(all) {
		return
	}
	curMask := comp.hidden.Peek().effectiveMask(all)
	next := make([]bool, len(all))
	hiddenCount := 0
	for i := range all {
		if i < len(curMask) && curMask[i] {
			next[i] = true
			hiddenCount++
		}
	}
	if mods&(core.ModifierCommand|core.ModifierShift) != 0 {
		switch {
		case next[index]:
			next[index] = false
		case hiddenCount < len(all)-1:
			next[index] = true
		}
	} else {
		only := hiddenCount == len(all)-1 && !next[index]
		clear(next)
		if !only {
			for i := range all {
				if i != index {
					next[i] = true
				}
			}
		}
	}
	comp.hidden.Set(hiddenState{names: collectSeriesNames(all), hidden: next})
}

func (comp *xyComponent) buildLegend(base *model, mask []bool, th *core.Theme, vertical bool) core.Element {
	items := make([]legendItem, len(base.series))
	for i, s := range base.series {
		items[i] = legendItem{
			name:   s.name,
			color:  s.color,
			hidden: i < len(mask) && mask[i],
		}
	}
	return buildLegend(base.id != "", th, items, vertical, true, func(i int) core.PointerHandler {
		return func(cx *core.Cx, ev core.PointerEvent) bool {
			return comp.handleLegendPointer(cx, base, i, ev)
		}
	})
}

func (comp *xyComponent) loseLegend(i int, gen uint64) bool {
	if comp.pressedLeg != i || !comp.legendPtr.matchesGen(gen) {
		return false
	}
	comp.pressedLeg = -1
	comp.legendPtr.clear()
	return true
}

func (comp *xyComponent) handleLegendPointer(cx *core.Cx, base *model, i int, ev core.PointerEvent) bool {
	switch ev.Phase {
	case core.PointerDown:
		if ev.Button != core.PointerButtonPrimary || comp.pressedLeg >= 0 || comp.legendPtr.active {
			return false
		}
		gen := comp.ptrSeq + 1
		comp.ptrSeq = gen
		comp.pressedLeg = i
		comp.legendPtr = activePointer{active: true, id: ev.PointerID, typ: ev.Type, gen: gen}
		handle := cx.CapturePointer(ev.Target, ev.PointerID, func(_ *core.Cx) {
			comp.loseLegend(i, gen)
		})
		if !handle.Valid() {
			comp.loseLegend(i, gen)
			return false
		}
		comp.legendPtr.cap = handle
		return true
	case core.PointerUp:
		if ev.Button != core.PointerButtonPrimary || comp.pressedLeg != i || !comp.legendPtr.matches(ev) {
			return false
		}
		handle := comp.legendPtr.cap
		comp.pressedLeg = -1
		comp.legendPtr.clear()
		if handle.Valid() {
			cx.ReleasePointer(handle)
		}
		inside := ev.LocalPosition.X >= 0 && ev.LocalPosition.X <= ev.TargetSize.Width &&
			ev.LocalPosition.Y >= 0 && ev.LocalPosition.Y <= ev.TargetSize.Height
		if inside {
			comp.legendClick(base, i, ev.Modifiers)
		}
		return true
	case core.PointerCancel:
		if comp.pressedLeg != i || !comp.legendPtr.matches(ev) || !isPrimaryOrZeroCancel(ev.Button) {
			return false
		}
		comp.pressedLeg = -1
		comp.legendPtr.clear()
		return true
	default:
		return false
	}
}

func (m *model) agentBrush(cx *core.Cx, a brushArg) error {
	if m == nil || m.onBrush == nil {
		return fmt.Errorf("%w: chart.brush requires OnBrush", core.ErrInvalidInput)
	}
	from, err := m.parseX(a.From)
	if err != nil {
		return fmt.Errorf("%w: chart.brush from: %w", core.ErrInvalidInput, err)
	}
	to, err := m.parseX(a.To)
	if err != nil {
		return fmt.Errorf("%w: chart.brush to: %w", core.ErrInvalidInput, err)
	}
	if from > to {
		from, to = to, from
	}
	m.onBrush(cx, Range{From: from, To: to})
	return nil
}

// parseX reads an x value given by an Agent: a number in X units, an RFC 3339
// time (XTime), or a category name (XCategories).
func (m *model) parseX(raw json.RawMessage) (float64, error) {
	f := math.NaN()
	if err := json.Unmarshal(raw, &f); err == nil {
		return m.validateParsedX(f)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("want a number or a string, got %s", raw)
	}
	switch m.kind {
	case xTime:
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return 0, err
		}
		return scale.UnixMs(t), nil
	case xCategory:
		if i := slices.Index(m.cats, s); i >= 0 {
			return float64(i), nil
		}
		return 0, fmt.Errorf("no category %q", s)
	case xIndex, xNumber:
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return m.validateParsedX(f)
}

func (m *model) validateParsedX(f float64) (float64, error) {
	if _, err := finiteX(f); err != nil {
		return 0, err
	}
	if m.kind != xCategory {
		return f, nil
	}
	if len(m.cats) == 0 {
		return 0, errors.New("chart has no categories")
	}
	if f != math.Trunc(f) || f < 0 || f >= float64(len(m.cats)) {
		return 0, fmt.Errorf("category index %v out of range 0 to %d", f, len(m.cats)-1)
	}
	return f, nil
}

func finiteX(f float64) (float64, error) {
	if !finite64(f) {
		return 0, errors.New("not a finite number")
	}
	return f, nil
}

func tooltipOverlay(
	named bool,
	anchorRef *core.Ref,
	localX, localY float32,
	h Hover,
	content func(*core.Cx, Hover) core.Element,
	private bool,
) (anchor, overlay core.Element) {
	if content == nil {
		content = DefaultTooltip
	}
	anchorNode := core.Div().
		Ref(anchorRef).
		Style(core.NewStyle().Absolute().Left(localX).Top(localY).Size(0).Build())
	overlay = core.Overlay(core.OverlaySpec{
		AnchorRef:   anchorRef,
		Placement:   core.OverlayBeside,
		Gap:         tipGap,
		PassThrough: true,
		Content: func(cx *core.Cx) core.Element {
			tip := core.Div(tooltipCard(content(cx, h)))
			if named {
				tip.ID("tip")
			}
			if private {
				tip.Private()
			}
			if !named {
				return tip
			}
			return core.Div(tip).ScopeID("plot")
		},
	})
	return core.IgnorePointer(anchorNode), overlay
}

// DefaultTooltip returns the default tooltip content of h, without the card
// around it: the title (h.Label), a divider, and one row per series value
// (color, name, value written with the chart's YFormat in the Tooltip layer's
// Sort order); missing (NaN) values are left out. On a pie chart the row shows
// the slice's value and share. Use it in TooltipLayer.Content or
// PieChart.Tooltip to extend the default content.
func DefaultTooltip(_ *core.Cx, h Hover) core.Element {
	f := tipFormatOf(h)
	body := core.Column(
		core.Text(h.Label).Style(tooltipTitleStyle),
		core.Div().Style(tooltipDividerStyle),
	).Style(tooltipBodyStyle)
	for _, it := range tooltipRows(h, f) {
		body.Child(core.Row(
			swatch(it.color, 10, false),
			core.Text(it.name).Style(tooltipNameStyle),
			core.Text(it.value).Style(tooltipValueStyle),
		).Style(tooltipRowStyle))
	}
	return body
}

func tipFormatOf(h Hover) *tipFormat {
	if h.tip == nil {
		return &tipFormat{}
	}
	return h.tip
}

func tooltipRows(h Hover, f *tipFormat) []legendItem {
	vals := slices.DeleteFunc(slices.Clone(h.Values), func(v Value) bool { return math.IsNaN(v.Value) })
	if f.sort != 0 {
		slices.SortStableFunc(vals, func(a, b Value) int {
			c := 0
			if a.Value < b.Value {
				c = -1
			} else if a.Value > b.Value {
				c = 1
			}
			if f.sort == Desc {
				c = -c
			}
			return c
		})
	}
	format := formatValue
	if f.value != nil {
		format = f.value
	}
	out := make([]legendItem, len(vals))
	for i, val := range vals {
		if f.share != "" {
			out[i] = legendItem{name: format(val.Value), color: val.Color, value: f.share}
			continue
		}
		out[i] = legendItem{name: val.Series, color: val.Color, value: format(val.Value)}
	}
	return out
}

type legendItem struct {
	name   string
	color  core.Color
	value  string
	hidden bool
}

func swatch(c core.Color, size float32, hollow bool) *core.DivElement {
	if hollow {
		return core.Div().Style(
			core.NewStyle().Size(size).Radius(2).Shrink(0).Border(1.5, c).Build(),
		)
	}
	if size == 10 {
		return core.Div().Style(legendSwatchBaseStyle, core.NewStyle().Background(c).Build())
	}
	return core.Div().Style(core.NewStyle().Size(size).Radius(2).Shrink(0).Background(c).Build())
}

func tooltipCard(content core.Element) core.Element {
	return core.Column(content).Style(tooltipCardStyle)
}

func buildLegend(
	named bool,
	th *core.Theme,
	items []legendItem,
	vertical, buttons bool,
	pointerFor func(i int) core.PointerHandler,
) core.Element {
	if th == nil {
		th = core.LightTheme()
	}
	target := newLegendContainer(vertical, false)
	for i, it := range items {
		labelStyle := legendTextStyle
		if it.hidden {
			labelStyle = core.NewStyle().FontSize(12).TextColor(th.TextMuted.ScaleAlpha(0.6)).Truncate().Build()
		}
		row := core.Row(
			swatch(it.color, 10, it.hidden),
			core.Text(it.name).Style(labelStyle),
		)
		if it.value != "" {
			row.Child(core.Text(it.value).Style(core.NewStyle().FontSize(12).TextColor(core.ColorTextMuted).Shrink(0).Build()))
		}
		if !buttons {
			row.Style(legendItemRowStyle)
			target.Child(row)
			continue
		}
		if named {
			row.ID(strconv.Itoa(i))
		}
		row.Style(legendItemButtonStyle).
			Focusable(true).
			Action(legendAction.With(i)).
			OnPointer(pointerFor(i))
		checked := core.TriStateFalse
		if !it.hidden {
			checked = core.TriStateTrue
		}
		sem := core.NewSemantics().Role(core.RoleButton).Label(it.name).Checked(checked).Build()
		target.Child(core.WithSemantics(sem, row))
	}
	if !named {
		return target
	}
	outer := newLegendContainer(vertical, true).ID("legend")
	outer.Child(target.ScopeID("legend"))
	return outer
}

func newLegendContainer(vertical, outer bool) *core.DivElement {
	if vertical {
		if outer {
			return core.Column().Style(legendOuterVerticalStyle)
		}
		return core.Column().Style(legendVerticalStyle)
	}
	if outer {
		return core.Row().Style(legendOuterHorizontalStyle)
	}
	return core.Row().Style(legendInnerHorizontalStyle)
}
