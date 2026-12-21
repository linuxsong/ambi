package ui

import (
	"math"
	"strings"
)

// SplitElement lays out resizable panes in a row or column. Create it with Split.
type SplitElement struct {
	base
	panes    []*PaneElement
	vertical bool
}

func (*SplitElement) isElement() {}

// Split lays out at least two panes side by side. At least one must be flexible.
// Each pane has ID <split>/<pane>, with its content beneath that path. The
// divider after it has ID <split>/<pane>-divider. Drag it, focus it and use
// the arrow keys (10 logical pixels), Home or End, or set its primary pane's
// size in pixels with the Agent set_value action.
func Split(id string, panes ...*PaneElement) *SplitElement {
	return &SplitElement{base: base{id: id}, panes: panes}
}

// Vertical stacks the panes from top to bottom and resizes their heights.
func (s *SplitElement) Vertical() *SplitElement { s.vertical = true; return s }

// PaneElement describes one pane of a Split. Apply styles to its content.
type PaneElement struct {
	id      string
	content Element
	label   string

	value, min, max float32
	fixed, hasMax   bool
	onResize        func(*Cx, float32)
	onResizeEnd     func(*Cx, float32)

	collapsible, collapsed, hasCollapsed, hasOnCollapse bool
	onCollapse                                          func(*Cx, bool)
}

// Pane creates a flexible pane with weight 1. Its ID must be unique in the
// split and may not end in "-divider". A nil content leaves the pane empty.
func Pane(id string, content Element) *PaneElement {
	return &PaneElement{id: id, content: content, value: 1}
}

// Size sets the initial size in logical pixels, or the current desired size
// when OnResize is set. The window may compress the pane down to its minimum.
// The last call to Size or Flex wins.
func (p *PaneElement) Size(px float32) *PaneElement { p.fixed, p.value = true, px; return p }

// Flex sets the initial relative weight (default 1), or the current weight
// when OnResize is set. Zero is valid if another flexible pane has a positive
// weight. The last call to Size or Flex wins.
func (p *PaneElement) Flex(weight float32) *PaneElement { p.fixed, p.value = false, weight; return p }

// MinSize sets the smallest size along the split's axis in logical pixels.
func (p *PaneElement) MinSize(px float32) *PaneElement { p.min = px; return p }

// MaxSize sets the largest size along the split's axis in logical pixels.
// By default the pane has no maximum.
func (p *PaneElement) MaxSize(px float32) *PaneElement { p.max, p.hasMax = px, true; return p }

// OnResize makes the size controlled. A fixed pane reports logical pixels
// and a flexible pane reports its weight. Pass the new value back to Size
// or Flex to apply it. Without a callback the split remembers adjustments
// by pane ID. A split with only one flexible pane never reports its weight.
func (p *PaneElement) OnResize(fn func(cx *Cx, value float32)) *PaneElement {
	p.onResize = fn
	return p
}

// OnResizeEnd runs once for this pane on release or cancellation and after
// each sizing key, Agent set_value or accessibility adjustment, even at a
// limit. It receives the pane's last value in the same units as OnResize.
// Use it to save controlled or uncontrolled sizes. A snap closed preserves
// the starting value. Window resizing and collapse commands do not call it.
func (p *PaneElement) OnResizeEnd(fn func(cx *Cx, value float32)) *PaneElement {
	p.onResizeEnd = fn
	return p
}

// Collapsible lets a fixed pane snap closed below half its MinSize and open
// above that threshold. Enter on its divider toggles it. Increasing the
// divider value with the arrow key also reopens it. Its divider and
// remembered size survive, and hidden content keeps its element state.
func (p *PaneElement) Collapsible() *PaneElement { p.collapsible = true; return p }

// Collapsed sets the initial collapse state, or the current state when
// OnCollapse is set. It requires Collapsible.
func (p *PaneElement) Collapsed(collapsed bool) *PaneElement {
	p.collapsed, p.hasCollapsed = collapsed, true
	return p
}

// OnCollapse makes collapse controlled independently of sizing. Pass a
// requested state back to Collapsed to apply it. Updating the declaration
// does not call fn. Without fn the split remembers collapse changes.
func (p *PaneElement) OnCollapse(fn func(cx *Cx, collapsed bool)) *PaneElement {
	p.onCollapse, p.hasOnCollapse = fn, true
	return p
}

// Label names the pane's semantic group. A divider resizing this pane gets
// the label "Resize " followed by the name. Without a name, only the pane's
// content appears in the semantic tree.
func (p *PaneElement) Label(label string) *PaneElement { p.label = label; return p }

const splitDividerSize = 6

// The split owns these values even during frames that omit an individual pane.
type splitPaneMemory struct {
	value           float32
	fixed, hasValue bool
	size            Size // published primary-pane size

	savedCollapse, hasSavedCollapse bool
}

type splitState struct {
	panes map[string]splitPaneMemory
	drag  splitAdjustment

	// Keep the previous positive weight in panes until the controlled
	// neighbor's response is known on the next build.
	pendingZero string
}

// A gesture keeps its original pixels and weights across renders. Each pair
// is ordered primary first, regardless of its order on screen.
type splitSample struct{ pixels, value float32 }
type splitAdjustment struct {
	token       gestureToken
	initHideGen uint64
	dividerID   string // divider that owns the pointer gesture
	ids         [2]string
	fixed       [2]bool
	vertical    bool
	reverseAxis bool
	start, last [2]splitSample
	exactStart  [2]float32      // layout pixels before device rounding when available
	endPanes    [2]*PaneElement // original recipients, even if a render replaces a neighbor
	weightPerPx float64         // application weight per logical pixel at the start
	collapsed   bool            // most recent snap request during this gesture
}

type splitPane struct {
	*PaneElement
	fullID string
	last   splitSample
	closed bool
}

func (p *PaneElement) maximum() float32 {
	if p.hasMax {
		return p.max
	}
	return float32(math.Inf(1))
}

func (s *SplitElement) lowerFrame(b *builder, scope string) (*DivElement, bool) {
	d := &DivElement{base: s.base, defaults: (&Style{}).Row().AlignItems(Stretch).OverflowHidden()}
	if s.vertical {
		d.defaults.Column()
	}
	full := joinID(scope, s.id)
	if s.id == "" {
		b.errorf("Split %q needs an ID", full)
		return d, false
	}
	if len(s.panes) < 2 {
		b.errorf("Split %q needs at least two panes", full)
		return d, false
	}
	// frameLowerable dispatch excludes reuse before reading component state.
	es := b.w.state(full)
	st, _ := es.comp.(*splitState)
	if st == nil {
		st = &splitState{panes: make(map[string]splitPaneMemory)}
		es.comp = st
	}

	flexCount := s.validate(b, full, st)
	if len(b.errs) != 0 {
		return d, false
	}
	panes := make([]splitPane, len(s.panes))
	minWeight, totalWeight := float32(math.MaxFloat32), 0.0
	for i, p := range s.panes {
		m := st.panes[p.id]
		if m.fixed != p.fixed {
			m = splitPaneMemory{fixed: p.fixed, size: m.size}
		}
		value := p.effectiveValue(m)
		if p.onResize == nil {
			m.value, m.hasValue = value, true
		}
		if !p.fixed && value > 0 {
			minWeight = min(minWeight, value)
			totalWeight += float64(value)
		}
		panes[i] = splitPane{PaneElement: p, fullID: joinID(full, p.id), last: splitSample{splitAxis(m.size, s.vertical), value}}
		panes[i].readCollapse(&m)
		st.panes[p.id] = m
	}
	growScale := splitGrowScale(panes, minWeight, totalWeight)
	flexSeen := 0
	previousControlsPane := false
	for i := range panes {
		p := &panes[i]
		if !p.fixed {
			flexSeen++
		}
		container := p.container(s.vertical, growScale)
		d.Child(container)
		primary := previousControlsPane
		if i+1 < len(panes) {
			handle := splitHandle{state: st, all: panes, pair: [2]*splitPane{p, &panes[i+1]}, vertical: s.vertical, flexCount: flexCount}
			if splitTrailingPrimary(p.PaneElement, panes[i+1].PaneElement, flexSeen, flexCount) {
				handle.pair[0], handle.pair[1] = handle.pair[1], p
				handle.reversed = true
			}
			primary = primary || !handle.reversed
			previousControlsPane = handle.reversed
			d.Child(handle.divider(b.th, b.appStrings(), p.id+"-divider", joinID(full, p.id+"-divider")))
		}
		if primary {
			p.observeSize(container, st, s.vertical)
		}
	}
	return d, false
}

// Keep every positive factor at least one, even after larger panes freeze.
// Extremely disparate weights may instead reach the sum limit, which leaves
// ample float32 headroom for layout arithmetic.
func splitGrowScale(panes []splitPane, minWeight float32, totalWeight float64) float64 {
	const limit = 0x1p64
	scale := math.Ldexp(1, -math.Ilogb(float64(minWeight)))
	if totalWeight*scale < limit/2 {
		return scale
	}
	if totalWeight*scale > limit {
		scale = math.Ldexp(1, math.Ilogb(limit/totalWeight))
	}
	// The engine sums in pane order in float32. Its rounded sum can be
	// slightly larger than the float64 estimate at the limit.
	var sum float32
	for _, p := range panes {
		if !p.fixed {
			sum += float32(float64(p.last.value) * scale)
		}
	}
	if sum > limit {
		scale *= 0.5
	}
	return scale
}

func (p *PaneElement) effectiveValue(m splitPaneMemory) float32 {
	if p.onResize == nil && m.fixed == p.fixed && m.hasValue {
		return m.value
	}
	return p.value
}

// Validate the full declaration before a change of pane kind can discard
// remembered values. A failed build leaves the last good frame interactive.
func (s *SplitElement) validate(b *builder, full string, st *splitState) int {
	seen := make(map[string]bool, len(s.panes))
	flexCount := 0
	hasPositive, canRestore := false, false
	for i, p := range s.panes {
		if p == nil {
			b.errorf("Split %q: nil pane at index %d", full, i)
			continue
		}
		switch {
		case p.id == "" || strings.Contains(p.id, "/"):
			b.errorf("Split %q: pane ID %q must be a nonempty path segment", full, p.id)
		case seen[p.id]:
			b.errorf("Split %q: duplicate pane ID %q", full, p.id)
		case strings.HasSuffix(p.id, "-divider"):
			b.errorf("Split %q: pane ID %q must not end in -divider", full, p.id)
		case p.fixed && (!allFinite(p.value) || p.value < 0):
			b.errorf("Split %q pane %q: Size must be finite and nonnegative", full, p.id)
		case !p.fixed && (!allFinite(p.value) || p.value < 0):
			b.errorf("Split %q pane %q: Flex requires a finite nonnegative weight", full, p.id)
		case !allFinite(p.min) || p.min < 0:
			b.errorf("Split %q pane %q: MinSize must be finite and nonnegative", full, p.id)
		case p.hasMax && (!allFinite(p.max) || p.max < 0):
			b.errorf("Split %q pane %q: MaxSize must be finite and nonnegative", full, p.id)
		case p.hasMax && p.min > p.max:
			b.errorf("Split %q pane %q: MinSize exceeds MaxSize", full, p.id)
		case p.collapsible && !p.fixed:
			b.errorf("Split %q pane %q: Collapsible requires a fixed pane", full, p.id)
		case !p.collapsible && (p.hasCollapsed || p.hasOnCollapse):
			b.errorf("Split %q pane %q: Collapsed and OnCollapse require Collapsible", full, p.id)
		}
		seen[p.id] = true
		if !p.fixed {
			flexCount++
			if st.pendingZero != "" && p.id == st.pendingZero && p.onResize == nil {
				canRestore = true
			} else {
				hasPositive = hasPositive || p.effectiveValue(st.panes[p.id]) > 0
			}
		}
	}
	if flexCount == 0 {
		b.errorf("Split %q needs at least one flexible pane", full)
	} else if !hasPositive && !canRestore {
		b.errorf("Split %q needs at least one positive flexible weight", full)
	}
	if st.pendingZero != "" && len(b.errs) == 0 {
		if hasPositive {
			m := st.panes[st.pendingZero]
			m.value = 0
			st.panes[st.pendingZero] = m
		}
		st.pendingZero = ""
	}
	return flexCount
}

// Outside the flexible panes, each fixed pane owns the divider towards the
// flexible region. Between flexible panes, prefer the sole collapsible pane.
func splitTrailingPrimary(left, right *PaneElement, flexSeen, flexCount int) bool {
	switch {
	case !right.fixed:
		return false
	case !left.fixed || flexSeen == flexCount:
		return true
	case flexSeen == 0:
		return false
	default:
		return !left.collapsible && right.collapsible
	}
}

func splitAxis(size Size, vertical bool) float32 {
	if vertical {
		return size.Height
	}
	return size.Width
}

func (p *splitPane) readCollapse(m *splitPaneMemory) {
	if p.onCollapse != nil {
		p.closed = p.collapsed
	} else if p.collapsible {
		if !m.hasSavedCollapse {
			m.savedCollapse, m.hasSavedCollapse = p.collapsed, true
		}
		p.closed = m.savedCollapse
	}
}

func (p *splitPane) container(vertical bool, growScale float64) *DivElement {
	d := Div().ID(p.id)
	p.layoutStyle(&d.style, vertical, growScale)
	d.fillChild = true
	if p.collapsible {
		content := Div().Column().Hidden(p.closed).Child(p.content)
		content.fillChild = true
		d.Child(content)
	} else {
		d.Child(p.content)
	}
	if p.label != "" {
		d.Role(RoleGroup).Label(p.label)
	} else {
		d.attrs().exposure = semanticChildrenOnly
	}
	return d
}

func (p *splitPane) layoutStyle(s *Style, vertical bool, growScale float64) {
	s.Column().OverflowHidden()
	value, minimum, maximum, hasMax := p.last.value, p.min, p.max, p.hasMax
	if p.closed {
		value, minimum, maximum, hasMax = 0, 0, 0, true
	}
	if p.fixed {
		s.Shrink(1)
		if vertical {
			s.Height(value)
		} else {
			s.Width(value)
		}
	} else {
		s.Grow(float32(float64(value) * growScale)).Basis(0)
	}
	if vertical {
		s.MinHeight(minimum)
		if hasMax {
			s.MaxHeight(maximum)
		}
	} else {
		s.MinWidth(minimum)
		if hasMax {
			s.MaxWidth(maximum)
		}
	}
}

// A primary pane publishes its size through one or more dividers. Compare
// against the value built into those dividers, even when a controlled pane
// rejected an adjustment and its actual geometry stayed the same.
func (p *splitPane) observeSize(d *DivElement, st *splitState, vertical bool) {
	id, published := p.id, p.last.pixels
	d.setSizeObserver(&sizeObserver{
		differs: func(size Size) bool { return splitAxis(size, vertical) != published },
		report: func(_ *Cx, size Size) {
			m := st.panes[id]
			m.size = size
			st.panes[id] = m
		},
	})
}

type splitHandle struct {
	state     *splitState
	all       []splitPane
	pair      [2]*splitPane // primary and its neighbor
	vertical  bool
	reversed  bool
	flexCount int
}

func (h *splitHandle) reports(p *splitPane) bool { return p.fixed || h.flexCount > 1 }

// sample reads the last presented size of p.
func (p *splitPane) sample(w *windowRuntime, vertical bool) (splitSample, float32, bool) {
	n := w.presentedNode(p.fullID)
	if n == nil {
		return splitSample{}, 0, false
	}
	s := p.last
	s.pixels = splitAxis(n.localSize(w.scale), vertical)
	if size, ok := w.presentedUnroundedSize(n); ok {
		return s, splitAxis(size, vertical), true
	}
	return s, s.pixels, true
}

func (h *splitHandle) begin(cx *Cx) splitAdjustment {
	if cx == nil || cx.w == nil {
		return splitAdjustment{}
	}
	var a splitAdjustment
	a.initHideGen = cx.w.hideGeneration
	for i, p := range h.pair {
		s, exact, ok := p.sample(cx.w, h.vertical)
		if !ok {
			return splitAdjustment{}
		}
		a.ids[i], a.fixed[i], a.start[i], a.exactStart[i] = p.id, p.fixed, s, exact
		if h.reports(p) && p.onResizeEnd != nil {
			a.endPanes[i] = p.PaneElement
		}
	}
	a.last, a.vertical = a.start, h.vertical
	a.collapsed = h.pair[0].closed
	if h.flexCount > 1 && (!a.fixed[0] || !a.fixed[1]) {
		a.weightPerPx = h.weightPerPixel(cx.w, &a)
	}
	return a
}

// Layout rounds both edges. A size at either device pixel bordering a
// fractional limit may have been clamped before rounding.
func (p *splitPane) free(s splitSample, scale float32) bool {
	px := math.Round(float64(s.pixels * scale))
	return !p.fixed && s.value > 0 && px > math.Ceil(float64(p.min*scale)) &&
		px < math.Floor(float64(p.maximum()*scale))
}

func (h *splitHandle) weightPerPixel(w *windowRuntime, a *splitAdjustment) float64 {
	var pairWeight, pairPixels float64
	for i := range h.pair {
		if !a.fixed[i] {
			pairWeight += float64(a.start[i].value)
			pairPixels += float64(a.exactStart[i])
		}
	}
	if h.pair[0].free(a.start[0], w.scale) && h.pair[1].free(a.start[1], w.scale) {
		return pairWeight / pairPixels
	}

	var freeWeight, freePixels, totalWeight, totalPixels float64
	for i := range h.all {
		p := &h.all[i]
		if p.fixed {
			continue
		}
		s, exact, ok := p.sample(w, h.vertical)
		if !ok {
			continue
		}
		totalWeight += float64(s.value)
		totalPixels += float64(exact)
		if p.free(s, w.scale) {
			freeWeight += float64(s.value)
			freePixels += float64(exact)
		}
	}
	switch {
	case freePixels > 0:
		return freeWeight / freePixels
	case pairPixels > 0:
		return pairWeight / pairPixels
	case totalPixels > 0:
		return totalWeight / totalPixels
	default:
		return 0 // no pixel basis; keep the starting weights
	}
}

func (h *splitHandle) bounds(total float32) (float32, float32) {
	p, other := h.pair[0], h.pair[1]
	minOther, maxOther := other.min, other.maximum()
	if other.closed {
		minOther, maxOther = 0, 0
	}
	return max(p.min, total-maxOther), min(p.maximum(), total-minOther)
}

func canContinueSplit(cx *Cx, tok gestureToken) bool {
	if cx == nil {
		return false
	}
	return canContinueControlGesture(cx.w, tok)
}

func canContinueSplitAdjustment(cx *Cx, tok gestureToken, initHideGen uint64) bool {
	if cx == nil || cx.w == nil {
		return false
	}
	w := cx.w
	if tok != 0 {
		return w.canContinueGesture(tok)
	}
	return !w.isClosingOrClosed() && !w.frozenTrayPanel() && !w.isModalBlocked() &&
		w.hideGeneration == initHideGen && (!w.inInputDispatch() || !w.activeDispatchAborted)
}

func (h *splitHandle) setCollapse(cx *Cx, tok gestureToken, initHideGen uint64, closed bool) bool {
	if !canContinueSplitAdjustment(cx, tok, initHideGen) {
		return false
	}
	p := h.pair[0]
	if p.onCollapse != nil {
		p.onCollapse(cx, closed)
		return canContinueSplitAdjustment(cx, tok, initHideGen)
	}
	m := h.state.panes[p.id]
	m.savedCollapse, m.hasSavedCollapse = closed, true
	h.state.panes[p.id] = m
	cx.w.markDirty()
	return true
}

func (h *splitHandle) change(cx *Cx, a *splitAdjustment, target float32, allowSnap bool) {
	tok, initHideGen := a.token, a.initHideGen
	if !canContinueSplitAdjustment(cx, tok, initHideGen) {
		return
	}
	total := a.start[0].pixels + a.start[1].pixels
	lo, hi := h.bounds(total)
	if allowSnap {
		snapped := h.snapCollapse(cx, a, target, lo <= hi)
		if !canContinueSplitAdjustment(cx, tok, initHideGen) || snapped {
			return
		}
	}
	if a.collapsed || lo > hi {
		return
	}
	pixels, exact, exactTotal := h.exactTarget(a, target, total, lo, hi)
	next := a.nextSamples(pixels, exact, total, exactTotal, h.flexCount > 1)
	h.keepLastPositiveWeight(a, &next)
	for i, sample := range next {
		if !canContinueSplitAdjustment(cx, tok, initHideGen) {
			return
		}
		h.report(cx, a, i, sample)
	}
}

// snapCollapse reports whether the gesture snapped closed at this target.
func (h *splitHandle) snapCollapse(cx *Cx, a *splitAdjustment, target float32, canExpand bool) bool {
	tok, initHideGen := a.token, a.initHideGen
	p := h.pair[0]
	if !p.collapsible || !canContinueSplitAdjustment(cx, tok, initHideGen) {
		return false
	}
	threshold := p.min / 2
	switch {
	case !a.collapsed && target < threshold:
		for i, start := range a.start {
			if !canContinueSplitAdjustment(cx, tok, initHideGen) {
				return false
			}
			h.report(cx, a, i, start)
		}
		if !h.setCollapse(cx, tok, initHideGen, true) {
			return true
		}
		a.collapsed = true
		return true
	case a.collapsed && target > threshold && canExpand:
		if !h.setCollapse(cx, tok, initHideGen, false) {
			return true
		}
		a.collapsed = false
	}
	return false
}

func (h *splitHandle) exactTarget(a *splitAdjustment, target, total, lo, hi float32) (float32, float32, float32) {
	px := target
	if target != a.start[0].pixels {
		px = float32(math.Round(float64(target)))
	}
	px = clampf(px, lo, hi)
	// Apply pointer motion in the displayed coordinate system, but convert
	// weights in layout units. Use the exact bounds when a target hits a
	// limit, including a limit imposed by the opposite pane.
	exactTotal := a.exactStart[0] + a.exactStart[1]
	exactLo, exactHi := h.bounds(exactTotal)
	exact := px
	if exactLo > exactHi {
		// Compression can leave no exact solution. The feasible displayed
		// pair still has a common total and nonnegative peer size.
		exactTotal = total
	} else {
		switch {
		case px == lo:
			exact = exactLo
		case px == hi:
			exact = exactHi
		case a.fixed[0]:
			exact = clampf(px, exactLo, exactHi)
		default:
			exact = clampf(a.exactStart[0]+(px-a.start[0].pixels), exactLo, exactHi)
		}
	}
	return px, exact, exactTotal
}

func (a *splitAdjustment) nextSamples(px, exact, total, exactTotal float32, reportFlexible bool) [2]splitSample {
	var next [2]splitSample
	moved := px != a.start[0].pixels
	for i, start := range a.start {
		value := start.value
		if moved && (a.fixed[i] || reportFlexible) {
			switch {
			case a.fixed[0] && a.fixed[1]:
				value = px
			case a.fixed[i]:
				// Use the same exact target that determines the peer's weight.
				value = exact
			case a.weightPerPx > 0:
				value = float32(min(math.MaxFloat32, a.weightPerPx*float64(exact)))
			}
		}
		next[i] = splitSample{px, value}
		px, exact = total-px, exactTotal-exact
	}
	return next
}

func (h *splitHandle) keepLastPositiveWeight(a *splitAdjustment, next *[2]splitSample) {
	// No free pixels need not mean no weight. Keep the last positive
	// weight so newly available space still has a recipient.
	for i, start := range a.start {
		if !a.fixed[i] && start.value > 0 && next[i].value == 0 &&
			(a.fixed[1-i] || next[1-i].value == 0) && !h.otherPositiveWeight() {
			next[i].value = start.value
			break
		}
	}
}

func (h *splitHandle) otherPositiveWeight() bool {
	for i := range h.all {
		p := &h.all[i]
		if p != h.pair[0] && p != h.pair[1] && !p.fixed && p.last.value > 0 {
			return true
		}
	}
	return false
}

func (h *splitHandle) report(cx *Cx, a *splitAdjustment, i int, next splitSample) {
	p := h.pair[i]
	report := a.last[i].value != next.value && h.reports(p)
	a.last[i] = next
	m := h.state.panes[p.id]
	if h.vertical {
		m.size.Height = next.pixels
	} else {
		m.size.Width = next.pixels
	}
	if report && p.onResize == nil {
		peer := h.pair[1-i]
		if !p.fixed && m.value > 0 && next.value == 0 && !peer.fixed && peer.onResize != nil && !h.otherPositiveWeight() {
			h.state.pendingZero = p.id
		} else {
			h.state.pendingZero = ""
			m.value, m.hasValue = next.value, true
		}
		cx.w.markDirty()
	}
	h.state.panes[p.id] = m
	if report && p.onResize != nil {
		p.onResize(cx, next.value)
	}
}

func (a *splitAdjustment) end(cx *Cx) {
	for i, p := range a.endPanes {
		if !canContinueSplitAdjustment(cx, a.token, a.initHideGen) {
			return
		}
		if p != nil {
			p.onResizeEnd(cx, a.last[i].value)
		}
	}
}

func splitDividerStyle(s *Style, vertical bool) {
	s.Shrink(0).JustifyContent(Center)
	if vertical {
		s.Height(splitDividerSize).Column()
	} else {
		s.Width(splitDividerSize).Row()
	}
}

const splitKeyStep = 10

// reverseAxis reports whether growing the primary pane moves the divider
// toward smaller physical coordinates on its axis.
func (h *splitHandle) reverseAxis(direction LayoutDirection) bool {
	return h.reversed != (!h.vertical && direction == LayoutDirectionRightToLeft)
}

func (h *splitHandle) divider(th *Theme, str *Strings, id, fullID string) *DivElement {
	p, other := h.pair[0], h.pair[1]
	spec := &sliderSpec{value: p.last.pixels, min: p.min, max: p.maximum(), layoutMax: true}
	if p.collapsible {
		spec.min = 0
	}
	div := Div().ID(id).Role(RoleSeparator).Focusable().Background(Transparent)
	if h.state.drag.dividerID == fullID {
		div.Background(th.Selection)
	} else {
		div.HoverStyle(func(x *Style) { x.Background(th.SurfaceHover) })
	}
	line := Div().Background(th.Border)
	splitDividerStyle(&div.style, h.vertical)
	if h.vertical {
		div.Cursor(CursorResizeNS)
		div.ownAttrs().orientation = semanticOrientationHorizontal
		line.Height(1)
	} else {
		div.Cursor(CursorResizeEW)
		div.ownAttrs().orientation = semanticOrientationVertical
		line.Width(1)
	}
	if p.label != "" {
		div.Label(str.ResizePane(p.label))
	}
	div.slider = spec
	spec.set = func(cx *Cx, value float32, relative bool) {
		applySet := func() {
			if relative && value > 0 && p.closed {
				var initHideGen uint64
				if cx != nil && cx.w != nil {
					initHideGen = cx.w.hideGeneration
				}
				h.setCollapse(cx, 0, initHideGen, false)
				return
			}
			a := h.begin(cx)
			if a.ids[0] != "" {
				if relative {
					value = a.start[0].pixels + value*splitKeyStep
				}
				h.change(cx, &a, value, !relative)
				a.end(cx)
			}
		}
		if cx != nil && cx.w != nil && !cx.w.inInputDispatch() {
			w := cx.w
			scope := w.enterInputDispatch(false)
			defer w.abortInputDispatch(scope)
			applySet()
			w.finishInputDispatch(scope)
			return
		}
		applySet()
	}
	div.onKeyDown = func(cx *Cx, e KeyEvent) bool {
		if e.Mods != 0 {
			return false
		}
		less, more := KeyLeft, KeyRight
		if h.vertical {
			less, more = KeyUp, KeyDown
		}
		if h.reverseAxis(cx.LayoutDirection()) {
			less, more = more, less
		}
		if e.Key == KeyEnter || p.closed && (e.Key == more || e.Key == KeyEnd) {
			if !p.collapsible {
				return false
			}
			var initHideGen uint64
			if cx != nil && cx.w != nil {
				initHideGen = cx.w.hideGeneration
			}
			h.setCollapse(cx, 0, initHideGen, !p.closed)
			return true
		}
		a := h.begin(cx)
		if a.ids[0] == "" {
			return false
		}
		var target float32
		switch e.Key {
		case less:
			target = a.start[0].pixels - splitKeyStep
		case more:
			target = a.start[0].pixels + splitKeyStep
		case KeyHome:
			target = p.min
		case KeyEnd:
			_, target = h.bounds(a.start[0].pixels + a.start[1].pixels)
		default:
			return false
		}
		h.change(cx, &a, target, false)
		a.end(cx)
		return true
	}
	div.onDrag = func(cx *Cx, e DragEvent) {
		reverse := h.reverseAxis(cx.LayoutDirection())
		if e.Phase == DragStart {
			a := &h.state.drag
			tok := cx.w.interact.activeTokenFor(fullID)
			*a = h.begin(cx)
			a.token = tok
			a.dividerID = fullID
			a.reverseAxis = reverse
			cx.w.interact.bindSplitUnlock(tok, h.state)
			return
		}
		var a *splitAdjustment
		var local splitAdjustment
		if e.Phase == DragEnd {
			if up, ok := cx.w.interact.normalUpSplit(fullID); ok {
				local = up
				a = &local
			} else {
				if h.state.drag.dividerID != fullID || !canContinueSplit(cx, h.state.drag.token) {
					return
				}
				local = h.state.drag
				h.state.drag = splitAdjustment{}
				a = &local
			}
			if a.dividerID != fullID || !canContinueSplit(cx, a.token) {
				return
			}
		} else {
			a = &h.state.drag
			if a.dividerID != fullID || !canContinueSplit(cx, a.token) {
				return
			}
		}
		delta := e.DX
		if h.vertical {
			delta = e.DY
		}
		if reverse {
			delta = -delta
		}
		if n := cx.w.presentedNode(p.fullID); n != nil && a.vertical == h.vertical && a.reverseAxis == reverse &&
			a.ids == [2]string{p.id, other.id} && a.fixed == [2]bool{p.fixed, other.fixed} {
			delta /= n.zoom
			h.change(cx, a, a.start[0].pixels+delta, true)
		}
		if e.Phase == DragEnd {
			a.end(cx)
		}
	}
	return div.Child(line)
}
