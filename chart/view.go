package chart

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/ui"
)

// Agent actions of charts, dispatched to the chart element (invoke with
// target set to the chart's ID).
var (
	// brushAction selects an X range like brushing: {"from": ..., "to": ...}
	// with numbers in X units (Unix ms for XTime), RFC 3339 times on XTime
	// charts or category names on XCategories charts. Charts offer it when
	// OnBrush is set.
	brushAction = ui.NewActionOf[brushArg]("chart.brush", ui.Interact)
	// pointAction highlights point i (slice i of a pie chart) as the arrow
	// keys do; the chart's Value then describes that point.
	pointAction = ui.NewActionOf[int]("chart.point", ui.Interact)
	// legendAction clicks legend entry i (series in legend order) of an
	// XYChart with a legend: the action of the entries, offered on the
	// chart too. Cmd and Shift held during a pointer click toggle.
	legendAction = ui.NewActionOf[int]("chart.legend", ui.Interact)
)

type brushArg struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

const (
	clickSlop = 4  // a press moving less than this is a click, not a brush
	tipGap    = 12 // between the hovered point and its tooltip
)

type dragMode uint8

const (
	dragNone dragMode = iota
	dragActive
	dragCancelled // Escape: ignore the rest of the drag
)

// chartView keeps a stable child view for chart-only redraws. Only a
// presented canvas publishes its Ref, so a failed build cannot seed the
// next snapshot.
type chartView[T interface {
	render(*ui.Cx, *ui.Ref) ui.Element
}] struct {
	shown, attempt *chartFrame[T]
}

type chartFrame[T any] struct {
	view   T
	canvas *ui.Ref // attached when the child output is built
}

// bind installs the snapshot only when the returned component is built.
// Rechecking that component reuses the same child without restaging it.
func (v *chartView[T]) bind(snapshot func(T) T) ui.Element {
	var child ui.Element
	return ui.Observe(func(cx *ui.Cx) ui.Element {
		if child == nil {
			if f := v.attempt; f != nil && f.canvas != nil && f.canvas.ID() != "" {
				v.shown = f
			}
			var shown T
			if v.shown != nil {
				shown = v.shown.view
			}
			v.attempt = &chartFrame[T]{view: snapshot(shown)}
			child = ui.Embed(v)
			cx.NotifyView(v)
		}
		return child
	})
}

func (v *chartView[T]) Render(*ui.Cx) ui.Element {
	// Bind each built output to one frame, including its Ref. Unused
	// Render results never attach a canvas. A later child-only redraw
	// falls back to the shown frame if the attempted canvas never appeared.
	var frame *chartFrame[T]
	return ui.Observe(func(cx *ui.Cx) ui.Element {
		if frame == nil {
			frame = v.attempt
			if frame.canvas == nil {
				frame.canvas = new(ui.Ref)
			} else if frame.canvas.ID() == "" && v.shown != nil {
				frame = v.shown
			}
		}
		return frame.view.render(cx, frame.canvas)
	})
}

// xyView holds one build's model, layout and interaction state.
type xyView struct {
	m       *model       // as resolved by Build
	eff     *model       // m without the series hidden with the legend
	hidden  map[int]bool // legend slots in m.series; shared read-only across builds, replaced on each legend click
	gen     uint64
	plot    *plot
	plotGen uint64

	hovering bool // the pointer is over a point (hoverIdx)
	hoverIdx int
	ax, ay   float32 // pointer position on the canvas
	keyed    bool    // a point is highlighted with the keyboard or an Agent
	keyIdx   int

	drag     dragMode
	bx0, bx1 float32
}

func (v *xyView) set(m *model) {
	if v.m != nil && !slices.EqualFunc(v.m.series, m.series, func(a, b *rseries) bool { return a.name == b.name }) {
		v.hidden = nil // other series: show them all
	}
	v.m = m
	v.derive()
	if v.hoverIdx >= m.n {
		v.hovering = false
	}
	if v.keyIdx >= m.n {
		v.keyed = false
	}
}

// derive applies the hidden series and invalidates the layout.
func (v *xyView) derive() {
	v.eff = v.m.withHidden(v.hidden)
	v.gen++
}

// legendClick shows only series index, or all series when it is already
// the only one; with Cmd or Shift it hides or shows just that series,
// keeping at least one visible (Welog's AnalysisChart).
func (v *xyView) legendClick(index int, mods ui.Modifiers) {
	all := v.m.series
	next := map[int]bool{}
	for k := range v.hidden {
		next[k] = true
	}
	if mods&(ui.ModCmd|ui.ModShift) != 0 {
		switch {
		case next[index]:
			delete(next, index)
		case len(next) < len(all)-1:
			next[index] = true
		}
	} else {
		only := len(next) == len(all)-1 && !next[index]
		clear(next)
		if !only {
			for i := range all {
				if i != index {
					next[i] = true
				}
			}
		}
	}
	v.hidden = next
	v.derive()
	if v.keyIdx >= v.eff.n {
		v.keyed = false
	}
}

// current returns the highlighted point: hovered, else chosen with keys.
func (v *xyView) current() int {
	switch {
	case v.hovering:
		return v.hoverIdx
	case v.keyed:
		return v.keyIdx
	}
	return -1
}

func (v *xyView) focusable() bool {
	m := v.eff
	return m.highlight || m.tooltip != nil || m.onClick != nil || m.onBrush != nil
}

func (v *xyView) render(cx *ui.Cx, ref *ui.Ref) ui.Element {
	if cur := stringsFor(cx.App()); v.m.strings != cur {
		v.m.strings = cur
		v.m.summary = v.m.describe()
		if v.eff != v.m {
			v.eff.strings = cur
			v.eff.summary = v.eff.describe()
		}
	}
	m, gen, th := v.eff, v.gen, cx.Theme()
	// The cache may still describe data last painted before the canvas
	// scrolled out of view. Only reuse measurements for this generation.
	var measured *plot
	if v.plotGen == gen && v.plot != nil && len(v.plot.px) == m.n {
		measured = v.plot
	}
	idx := v.current()
	ends := m.endTimes
	if v.hovering && m.buckets && m.hit == nil && measured != nil {
		ends = measured.bucketAt(m, idx, v.ax)
	}
	value := m.summary
	if v.keyed {
		value = m.pointValue(v.keyIdx)
	}
	root := ui.Div().ID(m.id).Column().Gap(6).WidthFull().MinWidth(0).
		Role(RoleChart).Label(m.label).Value(value).
		On(pointAction.Handle(func(cx *ui.Cx, i int) error { return v.point(i) }))
	if m.fill {
		root.Grow(1).MinHeight(0)
	} else {
		root.Height(m.height).Shrink(0)
	}
	if v.focusable() {
		root.Focusable().OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool { return v.key(e) })
	}
	if m.onClick != nil {
		// Enter, Space and Agents activate the highlighted point; pointer
		// clicks arrive through the canvas' OnDrag.
		root.OnClick(func(cx *ui.Cx) {
			if i := v.current(); i >= 0 {
				emit(m.owner, cx, func(cx *ui.Cx) { m.onClick(cx, m.hoverWithEnds(i, ends)) })
			}
		})
	}
	if m.onBrush != nil {
		root.On(brushAction.Handle(m.agentBrush))
	}
	if m.private {
		root.Private()
	}
	if m.title != "" {
		root.Child(ui.Text(m.title).FontSize(13).FontWeight(ui.Semibold).Truncate())
	}
	st := drawState{index: idx, ends: ends}
	if v.drag == dragActive && m.onBrush != nil {
		st.brush, st.bx0, st.bx1 = true, v.bx0, v.bx1
	}
	// Each output owns its hit geometry. A later output may finish drawing
	// and update the cache even if a sibling then rejects the whole frame.
	var tooltipReady *ui.Value[bool]
	app := cx.App()
	canvas := ui.Canvas(func(painter *ui.Painter) {
		w, h := painter.Size()
		s := painterSurface{painter}
		p := measured
		if p == nil || p.w != w || p.h != h {
			p = m.layout(s, w, h)
		}
		m.draw(s, p, st)
		if p == measured {
			return
		}
		measured = p
		if tooltipReady != nil {
			// Publish the measurement and notify the waiting output together,
			// outside paint. Discard superseded measurements.
			app.Post(func() {
				if gen == v.gen && measured == p {
					v.plot, v.plotGen = p, gen
					tooltipReady.Set(true)
				}
			})
		} else if gen == v.gen {
			v.plot, v.plotGen = p, gen
		}
	}).ID("plot").Ref(ref).Grow(1).MinWidth(0).MinHeight(0).
		OnPointerMove(func(cx *ui.Cx, e ui.PointerEvent) bool { v.pointer(m, measured, e.LocalX, e.LocalY); return true }).
		OnPointerLeave(func(cx *ui.Cx, _ ui.PointerEvent) { v.hovering = false })
	if m.onBrush != nil || m.onClick != nil {
		canvas.OnDrag(func(cx *ui.Cx, e ui.DragEvent) {
			// Cancelling or unmounting drops active brush state cleanly.
			if e.Phase == ui.DragCancel || (e.Phase == ui.DragEnd && ref.ID() == "") {
				v.drag = dragNone
				return
			}
			v.dragged(cx, m, measured, e)
		})
	}
	if m.tooltip != nil && idx >= 0 && idx < m.n {
		if measured == nil {
			// Scrolling back can paint without rebuilding the chart. Subscribe
			// only this output to the first measurement of its data.
			tooltipReady = new(ui.Value[bool])
			tooltipReady.Get(cx)
		} else if ax, ay, ok := v.anchor(measured, idx); ok {
			// Skip empty default cards where every visible series is missing.
			if h := m.hoverWithEnds(idx, ends); m.tooltip.content != nil || len(tooltipRows(h, tipFormatOf(h))) > 0 {
				canvas.Child(tooltipAt(cx, ax, ay, h, m.tooltip.content))
			}
		}
	}
	body := ui.Div().Row().Gap(12).Grow(1).MinHeight(0).Child(canvas)
	var lg ui.Element
	if m.legend != 0 {
		var items []legendItem
		for i, s := range v.m.series {
			items = append(items, legendItem{name: s.name, color: s.color, hidden: v.hidden[i]})
		}
		lg = legend(th, items, m.legend == Right, true)
		root.On(legendAction.Handle(func(cx *ui.Cx, i int) error {
			if i < 0 || i >= len(v.m.series) {
				return fmt.Errorf("%w: chart %q has legend entries 0 to %d, not %d", ui.ErrInvalidInput, m.id, len(v.m.series)-1, i)
			}
			v.legendClick(i, cx.Modifiers())
			return nil
		}))
	}
	switch m.legend {
	case Top:
		root.Child(lg)
	case Right:
		body.Child(lg)
	}
	root.Child(body)
	if m.legend == Bottom {
		root.Child(lg)
	}
	return root
}

// tooltipAt returns the tooltip of h anchored at canvas point (x, y): the
// card with content, or DefaultTooltip without one.
func tooltipAt(cx *ui.Cx, x, y float32, h Hover, content func(*ui.Cx, Hover) ui.Element) ui.Element {
	if content == nil {
		content = DefaultTooltip
	}
	return ui.Div().Absolute().Left(x).Top(y + tipGap).Size(0).
		Child(ui.Anchored(ui.Div().ID("tip").Child(tooltipCard(cx.Theme(), content(cx, h)))).
			Beside().Gap(tipGap).PassThrough())
}

// anchor returns where the tooltip of point i goes: the pointer, or the
// point itself when it was chosen with the keyboard.
func (v *xyView) anchor(p *plot, i int) (x, y float32, ok bool) {
	m := v.eff
	if p == nil || i < 0 || i >= m.n || i >= len(p.px) {
		return 0, 0, false
	}
	if v.hovering {
		return v.ax, v.ay, true
	}
	x, y = p.px[i], (p.top+p.bottom)/2
	if x0, x1, ok := p.bandX(i, m.endTimes); ok {
		x = (x0 + x1) / 2
	}
	for _, s := range m.series {
		if val := s.values[i]; !math.IsNaN(val) && !math.IsInf(val, 0) {
			y = float32(p.y.Map(val))
			break
		}
	}
	return x, y, true
}

func (v *xyView) pointer(m *model, p *plot, x, y float32) {
	v.ax, v.ay = x, y
	if p == nil {
		return
	}
	v.hoverIdx, v.hovering = p.index(m, x, y)
	if v.hovering {
		v.keyed = false
	}
}

// clampX keeps a brush edge inside the plot area.
func (p *plot) clampX(x float32) float32 { return max(p.left, min(p.right, x)) }

func (v *xyView) dragged(cx *ui.Cx, m *model, p *plot, e ui.DragEvent) {
	if p == nil {
		return
	}
	switch e.Phase {
	case ui.DragStart:
		v.drag = dragNone
		if e.LocalX >= p.left && e.LocalX <= p.right && e.LocalY >= p.top && e.LocalY <= p.bottom {
			v.drag = dragActive
			v.bx0, v.bx1 = p.clampX(e.LocalX), p.clampX(e.LocalX)
		}
	case ui.DragMove:
		if v.drag == dragActive {
			v.bx1 = p.clampX(e.LocalX)
		}
	case ui.DragCancel:
		v.drag = dragNone
	case ui.DragEnd:
		was := v.drag
		v.drag = dragNone
		if was != dragActive {
			return
		}
		v.bx1 = p.clampX(e.LocalX)
		if math.Hypot(float64(e.DX), float64(e.DY)) < clickSlop {
			if m.onClick != nil {
				if i, ok := p.index(m, e.LocalX, e.LocalY); ok {
					ends := m.endTimes
					if m.buckets && m.hit == nil {
						ends = p.bucketAt(m, i, e.LocalX)
					}
					emit(m.owner, cx, func(cx *ui.Cx) { m.onClick(cx, m.hoverWithEnds(i, ends)) })
				}
			}
			return
		}
		if m.onBrush != nil && v.bx0 != v.bx1 {
			emit(m.owner, cx, func(cx *ui.Cx) { m.onBrush(cx, p.rangeOf(v.bx0, v.bx1)) })
		}
	}
}

// emit runs OnClick or OnBrush as a handler of the view showing the chart.
// Tests with no owner use cx directly.
func emit(owner *ui.Handle, cx *ui.Cx, fn func(*ui.Cx)) {
	if owner == nil {
		fn(cx)
		return
	}
	cx.RunInView(owner, fn)
}

// rangeOf converts a brushed pixel range to X units.
func (p *plot) rangeOf(x0, x1 float32) Range {
	a, b := p.invertX(x0), p.invertX(x1)
	return Range{From: min(a, b), To: max(a, b)}
}

// key handles the arrow keys, Home, End and Escape.
func (v *xyView) key(e ui.KeyEvent) bool {
	if e.Mods != 0 {
		return false
	}
	n := v.m.n
	switch e.Key {
	case "escape":
		switch {
		case v.drag == dragActive:
			v.drag = dragCancelled
		case v.keyed || v.hovering:
			v.keyed, v.hovering = false, false
		default:
			return false
		}
		return true
	case "left", "right", "home", "end":
		m := v.eff
		first, last := m.next(-1, 1), m.next(n, -1)
		if first < 0 {
			return false
		}
		cur := v.current()
		var i int
		switch e.Key {
		case "home":
			i = first
		case "end":
			i = last
		case "left":
			i = last
			if cur >= 0 {
				i = max(first, m.next(cur, -1))
			}
		case "right":
			i = first
			if cur >= 0 {
				if i = m.next(cur, 1); i < 0 {
					i = last
				}
			}
		}
		v.keyIdx, v.keyed, v.hovering = i, true, false
		return true
	}
	return false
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

func (v *xyView) point(i int) error {
	if i < 0 || i >= v.eff.n {
		return fmt.Errorf("%w: chart %q has points 0 to %d, not %d", ui.ErrInvalidInput, v.eff.id, v.eff.n-1, i)
	}
	v.keyIdx, v.keyed, v.hovering = i, true, false
	return nil
}

func (m *model) agentBrush(cx *ui.Cx, a brushArg) error {
	if m == nil || m.onBrush == nil {
		return fmt.Errorf("%w: chart.brush requires OnBrush", ui.ErrInvalidInput)
	}
	from, err := m.parseX(a.From)
	if err != nil {
		return fmt.Errorf("%w: chart.brush from: %v", ui.ErrInvalidInput, err)
	}
	to, err := m.parseX(a.To)
	if err != nil {
		return fmt.Errorf("%w: chart.brush to: %v", ui.ErrInvalidInput, err)
	}
	if from > to {
		from, to = to, from
	}
	emit(m.owner, cx, func(cx *ui.Cx) { m.onBrush(cx, Range{From: from, To: to}) })
	return nil
}

// parseX reads an x value given by an Agent: a number in X units, an RFC
// 3339 time (XTime) or a category name (XCategories).
func (m *model) parseX(raw json.RawMessage) (float64, error) {
	// JSON null leaves a float unchanged. Keep it distinct from a valid zero.
	f := math.NaN()
	if err := json.Unmarshal(raw, &f); err == nil {
		return finiteX(f)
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
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return finiteX(f)
}

func finiteX(f float64) (float64, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("not a finite number")
	}
	return f, nil
}

// DefaultTooltip returns the default tooltip content of h, without the
// card around it: the title (h.Label), a divider and one row per series
// value (color, name, value written with the chart's YFormat, in the
// Tooltip layer's Sort order); missing (NaN) values are left out. On a pie
// chart the row shows the slice's value and share. Use it in
// TooltipLayer.Content or PieChart.Tooltip to add lines to the default.
func DefaultTooltip(cx *ui.Cx, h Hover) ui.Element {
	th := cx.Theme()
	f := tipFormatOf(h)
	body := ui.Div().Column().Gap(6).
		Child(ui.Text(h.Label).FontSize(13).FontWeight(ui.Semibold)).
		Child(ui.Div().Height(1).Background(th.Border))
	for _, it := range tooltipRows(h, f) {
		body.Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).
			Child(swatch(it.color, 10, false)).
			Child(ui.Text(it.name).FontSize(13).TextColor(th.TextMuted).Truncate().Grow(1)).
			Child(ui.Text(it.value).FontSize(13).Bold().PaddingLeft(16)))
	}
	return body
}

// tipFormatOf returns h's tooltip format (the zero format when unset).
func tipFormatOf(h Hover) *tipFormat {
	if h.tip == nil {
		return &tipFormat{}
	}
	return h.tip
}

// tooltipRows returns the rows of h's tooltip: values that are not
// missing, sorted by f.sort.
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
		out[i] = legendItem{name: val.Series, color: val.Color, value: format(val.Value)}
		if f.share != "" {
			out[i] = legendItem{name: format(val.Value), color: val.Color, value: f.share}
		}
	}
	return out
}

// legendItem is a row of a legend or tooltip: color, name and value.
type legendItem struct {
	name   string
	color  ui.Color
	value  string
	hidden bool // a series hidden with the legend: hollow swatch
}

func swatch(c ui.Color, size float32, hollow bool) *ui.DivElement {
	d := ui.Div().Size(size).Radius(2).Shrink(0)
	if hollow {
		return d.Border(1.5, c)
	}
	return d.Background(c)
}

// tooltipCard is the box around tooltip content.
func tooltipCard(th *ui.Theme, content ui.Element) ui.Element {
	return ui.Div().Column().PaddingX(12).PaddingY(8).MinWidth(140).MaxWidth(420).
		Background(th.Surface).Border(1, th.Border).Radius(8).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}).TextColor(th.Text).
		Child(content)
}

// legend lists items in a wrapping row, or a column when vertical. With
// buttons, the items are buttons (legend/0, legend/1, ...) running
// legendAction with their index.
func legend(th *ui.Theme, items []legendItem, vertical, buttons bool) ui.Element {
	d := ui.Div().ID("legend").Gap(4).Shrink(0)
	if vertical {
		d.Column().JustifyContent(ui.Center).MaxWidth(200)
	} else {
		d.Row().FlexWrap().GapX(14).PaddingX(4)
	}
	for i, it := range items {
		text := th.TextMuted
		if it.hidden {
			text = text.WithAlpha(text.A * 0.6)
		}
		row := ui.Div().Row().Gap(6).AlignItems(ui.Center).MinWidth(0).
			Child(swatch(it.color, 10, it.hidden)).
			Child(ui.Text(it.name).FontSize(12).TextColor(text).Truncate())
		if it.value != "" {
			row.Child(ui.Text(it.value).FontSize(12).TextColor(th.TextMuted).Shrink(0))
		}
		if buttons {
			row.ID(strconv.Itoa(i)).Role(ui.RoleButton).Label(it.name).Checked(!it.hidden).Focusable().
				Cursor(ui.CursorPointer).Radius(4).Action(legendAction.With(i))
		}
		d.Child(row)
	}
	return d
}
