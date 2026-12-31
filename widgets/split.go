package widgets

import (
	"math"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

const (
	splitDividerSize float32 = 6
	splitKeyStep     float32 = 10
)

type paneSizeKind uint8

const (
	paneKindFlex paneSizeKind = iota
	paneKindFixed
	paneKindRatio
)

// PaneElement configures one pane inside a SplitView.
type PaneElement struct {
	id            string
	key           string
	content       core.Element
	label         string
	kind          paneSizeKind
	value         float32
	minSize       float32
	maxSize       float32
	hasMaxSize    bool
	minRatio      float32
	hasMinRatio   bool
	maxRatio      float32
	hasMaxRatio   bool
	onResize      func(*core.Cx, float32)
	onResizeEnd   func(*core.Cx, float32)
	collapsible   bool
	collapsed     bool
	hasCollapsed  bool
	onCollapse    func(*core.Cx, bool)
	hasOnCollapse bool
}

type paneProps struct {
	id            string
	key           string
	content       core.Element
	hasContent    bool
	label         string
	kind          paneSizeKind
	value         float32
	minSize       float32
	maxSize       float32
	hasMaxSize    bool
	minRatio      float32
	hasMinRatio   bool
	maxRatio      float32
	hasMaxRatio   bool
	onResize      func(*core.Cx, float32)
	onResizeEnd   func(*core.Cx, float32)
	collapsible   bool
	collapsed     bool
	onCollapse    func(*core.Cx, bool)
	hasOnCollapse bool
}

// Pane creates a flexible pane builder with default weight 1.
func Pane(content core.Element) *PaneElement {
	return &PaneElement{
		content: content,
		kind:    paneKindFlex,
		value:   1,
	}
}

// ID sets an explicit external node ID on the pane container.
func (p *PaneElement) ID(id string) *PaneElement {
	if p == nil {
		return nil
	}
	p.id = id
	return p
}

// Key sets a stable state key for remembering uncontrolled pane size and
// collapse state across rebuilds.
func (p *PaneElement) Key(key string) *PaneElement {
	if p == nil {
		return nil
	}
	p.key = key
	return p
}

// Size sets a fixed size in logical pixels (last of Size/Flex/Ratio wins).
func (p *PaneElement) Size(px float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.kind = paneKindFixed
	p.value = max(float32(0), sanitizeFinite(px))
	return p
}

// Flex sets a relative flex weight (default 1; last of Size/Flex/Ratio wins).
func (p *PaneElement) Flex(weight float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.kind = paneKindFlex
	p.value = max(float32(0), sanitizeFinite(weight))
	return p
}

// Ratio sets a proportional weight in [0, 1] whose OnResize callback reports
// the pane's share of the adjacent pair's main-axis span.
func (p *PaneElement) Ratio(ratio float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.kind = paneKindRatio
	p.value = clamp01(sanitizeFinite(ratio))
	return p
}

// MinSize sets the minimum size along the split axis in logical pixels.
func (p *PaneElement) MinSize(px float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.minSize = max(float32(0), sanitizeFinite(px))
	return p
}

// MaxSize sets the maximum size along the split axis in logical pixels.
func (p *PaneElement) MaxSize(px float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.maxSize = max(float32(0), sanitizeFinite(px))
	p.hasMaxSize = true
	return p
}

// MinRatio sets the minimum share [0, 1] of the adjacent pair's main-axis span.
func (p *PaneElement) MinRatio(ratio float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.minRatio = clamp01(sanitizeFinite(ratio))
	p.hasMinRatio = true
	return p
}

// MaxRatio sets the maximum share [0, 1] of the adjacent pair's main-axis span.
func (p *PaneElement) MaxRatio(ratio float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.maxRatio = clamp01(sanitizeFinite(ratio))
	p.hasMaxRatio = true
	return p
}

// OnResize switches the pane into controlled resize mode. Fixed panes report
// logical pixels; flexible panes report weight; ratio panes report pair share.
func (p *PaneElement) OnResize(fn func(*core.Cx, float32)) *PaneElement {
	if p == nil {
		return nil
	}
	p.onResize = fn
	return p
}

// OnResizeEnd runs once when a resize drag or keyboard/semantic adjustment ends.
func (p *PaneElement) OnResizeEnd(fn func(*core.Cx, float32)) *PaneElement {
	if p == nil {
		return nil
	}
	p.onResizeEnd = fn
	return p
}

// Collapsible allows a fixed pane to collapse when dragged below half of MinSize
// or toggled via Enter on its divider.
func (p *PaneElement) Collapsible() *PaneElement {
	if p == nil {
		return nil
	}
	p.collapsible = true
	return p
}

// Collapsed sets the initial (or controlled when OnCollapse is set) collapsed state.
func (p *PaneElement) Collapsed(collapsed bool) *PaneElement {
	if p == nil {
		return nil
	}
	p.collapsed = collapsed
	p.hasCollapsed = true
	return p
}

// OnCollapse switches collapse state into controlled mode.
func (p *PaneElement) OnCollapse(fn func(*core.Cx, bool)) *PaneElement {
	if p == nil {
		return nil
	}
	p.onCollapse = fn
	p.hasOnCollapse = fn != nil
	return p
}

// Label sets the accessible label for the pane and formats its divider label
// via localized ResizePane.
func (p *PaneElement) Label(label string) *PaneElement {
	if p == nil {
		return nil
	}
	p.label = label
	return p
}

func (p *PaneElement) freeze(idx int) paneProps {
	content, hasContent := core.SingleSlot(p.content)
	key := p.key
	if key == "" {
		if p.id != "" {
			key = p.id
		} else {
			key = strconv.Itoa(idx)
		}
	}
	return paneProps{
		id:            p.id,
		key:           key,
		content:       content,
		hasContent:    hasContent,
		label:         p.label,
		kind:          p.kind,
		value:         p.value,
		minSize:       p.minSize,
		maxSize:       p.maxSize,
		hasMaxSize:    p.hasMaxSize,
		minRatio:      p.minRatio,
		hasMinRatio:   p.hasMinRatio,
		maxRatio:      p.maxRatio,
		hasMaxRatio:   p.hasMaxRatio,
		onResize:      p.onResize,
		onResizeEnd:   p.onResizeEnd,
		collapsible:   p.collapsible && p.kind == paneKindFixed,
		collapsed:     p.collapsed,
		onCollapse:    p.onCollapse,
		hasOnCollapse: p.hasOnCollapse,
	}
}

// SplitViewElement lays out two or more resizable panes separated by draggable
// keyboard-accessible dividers.
type SplitViewElement struct {
	common   commonConfig
	panes    []paneProps
	vertical bool
	disabled bool
}

type splitViewProps struct {
	common   commonConfig
	panes    []paneProps
	vertical bool
	disabled bool
}

// SplitView returns a horizontal split view builder containing panes.
func SplitView(panes ...*PaneElement) *SplitViewElement {
	sv := &SplitViewElement{}
	for i, p := range panes {
		if p != nil {
			sv.panes = append(sv.panes, p.freeze(i))
		}
	}
	return sv
}

// Vertical stacks panes top-to-bottom and resizes their heights.
func (e *SplitViewElement) Vertical() *SplitViewElement {
	if e == nil {
		return nil
	}
	e.vertical = true
	return e
}

// Disabled disables all split dividers.
func (e *SplitViewElement) Disabled(disabled bool) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Style appends custom styles onto the split view root.
func (e *SplitViewElement) Style(styles ...core.Style) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the split view root.
func (e *SplitViewElement) Paint(b core.PaintBindings) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the split view root node.
func (e *SplitViewElement) Ref(r *core.Ref) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the split view root as privacy-sensitive.
func (e *SplitViewElement) Private() *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the split view root.
func (e *SplitViewElement) ID(id string) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the split view shell.
func (e *SplitViewElement) ScopeID(scope string) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the split view shell.
func (e *SplitViewElement) Key(key string) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the split view shell.
func (e *SplitViewElement) GlobalKey(key core.GlobalKey) *SplitViewElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type splitPaneMemory struct {
	initialized      bool
	initialKind      paneSizeKind
	initialValue     float32
	kind             paneSizeKind
	value            float32
	hasValue         bool
	savedCollapse    bool
	hasSavedCollapse bool
}

type splitDragSession struct {
	active      bool
	seq         uint64
	handle      core.CaptureHandle
	pointerID   core.PointerID
	dividerIdx  int
	primaryIdx  int
	neighborIdx int
	vertical    bool
	reverse     bool
	startPos    float32
	startPx     [2]float32
	startVal    [2]float32
	lastVal     [2]float32
	collapsed   bool
	weightPerPx float64
}

type splitComp struct {
	props    core.ReadSource[splitViewProps]
	version  *core.State[uint64]
	panes    map[string]splitPaneMemory
	paneRefs map[string]*core.Ref
	dragSeq  uint64
	drag     splitDragSession
}

func newSplitComp(ic *core.InitContext, props core.ReadSource[splitViewProps]) *splitComp {
	c := &splitComp{
		props:    props,
		version:  core.NewState(uint64(0)),
		panes:    make(map[string]splitPaneMemory),
		paneRefs: make(map[string]*core.Ref),
	}
	c.syncInitialPaneMemory(props.Peek().panes)
	core.Effect(ic, func(cx *core.Cx) func() {
		p := c.props.Get(cx)
		c.syncInitialPaneMemory(p.panes)
		return nil
	})
	return c
}

func (c *splitComp) syncInitialPaneMemory(panes []paneProps) {
	if len(c.paneRefs) > len(panes) || len(c.panes) > len(panes) {
		keep := make(map[string]struct{}, len(panes))
		for i := range panes {
			keep[panes[i].key] = struct{}{}
		}
		for k := range c.paneRefs {
			if _, ok := keep[k]; !ok {
				delete(c.paneRefs, k)
			}
		}
		for k := range c.panes {
			if _, ok := keep[k]; !ok {
				delete(c.panes, k)
			}
		}
	}
	for i := range panes {
		pane := &panes[i]
		m := c.panes[pane.key]
		if !m.initialized || m.initialKind != pane.kind {
			c.panes[pane.key] = splitPaneMemory{
				initialized:  true,
				initialKind:  pane.kind,
				initialValue: pane.value,
				kind:         pane.kind,
			}
		}
	}
}

func (c *splitComp) bump() {
	c.version.Set(c.version.Peek() + 1)
}

func (c *splitComp) paneRef(cx *core.Cx, key string) *core.Ref {
	if ref := c.paneRefs[key]; ref != nil {
		return ref
	}
	if core.IsVerifyReadOnly(cx) {
		return nil
	}
	ref := core.NewRef()
	c.paneRefs[key] = ref
	return ref
}

func (c *splitComp) readPaneMemory(pane paneProps) (value float32, closed bool) {
	return c.effectiveValue(pane), c.isCollapsed(pane)
}

func (c *splitComp) effectiveValue(pane paneProps) float32 {
	if pane.onResize != nil {
		return pane.value
	}
	if m, ok := c.panes[pane.key]; ok && m.hasValue && m.kind == pane.kind {
		return m.value
	}
	return pane.value
}

func (c *splitComp) isCollapsed(pane paneProps) bool {
	if !pane.collapsible {
		return false
	}
	if pane.onCollapse != nil {
		return pane.collapsed
	}
	if m, ok := c.panes[pane.key]; ok && m.hasSavedCollapse {
		return m.savedCollapse
	}
	return pane.collapsed
}

func splitTrailingPrimary(left, right paneProps, flexSeen, flexCount int) bool {
	switch {
	case right.kind != paneKindFixed:
		return false
	case left.kind != paneKindFixed || flexSeen == flexCount:
		return true
	case flexSeen == 0:
		return false
	default:
		return !left.collapsible && right.collapsible
	}
}

func splitAxisVal(p core.Point, vertical bool) float32 {
	if vertical {
		return p.Y
	}
	return p.X
}

func splitAxisDim(sz core.Size, vertical bool) float32 {
	if vertical {
		return sz.Height
	}
	return sz.Width
}

func splitPairBounds(primary, neighbor paneProps, total float32) (lo, hi float32) {
	lo = primary.minSize
	if primary.hasMinRatio && total > 0 {
		lo = max(lo, primary.minRatio*total)
	}
	hi = total - neighbor.minSize
	if primary.hasMaxSize {
		hi = min(hi, primary.maxSize)
	}
	if primary.hasMaxRatio && total > 0 {
		hi = min(hi, primary.maxRatio*total)
	}
	if neighbor.hasMaxSize {
		lo = max(lo, total-neighbor.maxSize)
	}
	if neighbor.hasMaxRatio && total > 0 {
		lo = max(lo, total-neighbor.maxRatio*total)
	}
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

func (c *splitComp) samplePairPx(cx *core.Cx, primary, neighbor paneProps, vertical bool) ([2]float32, bool) {
	rb0, ok0 := cx.NodeBounds(c.paneRef(cx, primary.key).NodeID())
	rb1, ok1 := cx.NodeBounds(c.paneRef(cx, neighbor.key).NodeID())
	if !ok0 || !ok1 {
		return [2]float32{}, false
	}
	return [2]float32{
		splitAxisDim(core.Size{Width: rb0.Width, Height: rb0.Height}, vertical),
		splitAxisDim(core.Size{Width: rb1.Width, Height: rb1.Height}, vertical),
	}, true
}

func splitComputeNextValues(
	primary, neighbor paneProps,
	startPx, startVal [2]float32,
	targetPx float32,
	weightPerPx float64,
) (next [2]float32, clampedPx float32) {
	total := startPx[0] + startPx[1]
	lo, hi := splitPairBounds(primary, neighbor, total)
	clampedPx = clampSliderValue(targetPx, lo, hi)
	deltaPx := clampedPx - startPx[0]
	next = startVal
	switch primary.kind {
	case paneKindFixed:
		next[0] = clampedPx
	case paneKindRatio:
		if total > 0 {
			next[0] = clamp01(clampedPx / total)
		}
	default:
		next[0] = max(float32(0), float32(float64(startVal[0])+float64(deltaPx)*weightPerPx))
	}
	switch neighbor.kind {
	case paneKindFixed:
		next[1] = max(float32(0), total-clampedPx)
	case paneKindRatio:
		if total > 0 {
			next[1] = clamp01((total - clampedPx) / total)
		}
	default:
		next[1] = max(float32(0), float32(float64(startVal[1])-float64(deltaPx)*weightPerPx))
	}
	return next, clampedPx
}

func splitWeightPerPx(startPx, startVal [2]float32, primary, neighbor paneProps) float64 {
	if primary.kind == paneKindFlex && startPx[0] > 0 && startVal[0] > 0 {
		return float64(startVal[0]) / float64(startPx[0])
	}
	if neighbor.kind == paneKindFlex && startPx[1] > 0 && startVal[1] > 0 {
		return float64(startVal[1]) / float64(startPx[1])
	}
	return 1
}

func (c *splitComp) applyPaneValue(cx *core.Cx, pane paneProps, nextVal float32) {
	if pane.onResize != nil {
		pane.onResize(cx, nextVal)
		return
	}
	m := c.panes[pane.key]
	if m.value != nextVal || !m.hasValue {
		m.value = nextVal
		m.hasValue = true
		c.panes[pane.key] = m
		c.bump()
	}
}

func (c *splitComp) setCollapse(cx *core.Cx, pane paneProps, collapsed bool) {
	if !pane.collapsible {
		return
	}
	if pane.onCollapse != nil {
		pane.onCollapse(cx, collapsed)
		return
	}
	m := c.panes[pane.key]
	if m.savedCollapse != collapsed || !m.hasSavedCollapse {
		m.savedCollapse = collapsed
		m.hasSavedCollapse = true
		c.panes[pane.key] = m
		c.bump()
	}
}

func (c *splitComp) resetPair(cx *core.Cx, primary, neighbor paneProps) {
	if primary.collapsible && c.isCollapsed(primary) {
		c.setCollapse(cx, primary, false)
	}
	pm := c.panes[primary.key]
	initVal := primary.value
	if pm.initialized {
		initVal = pm.initialValue
	}
	c.applyPaneValue(cx, primary, initVal)
	if neighbor.kind == paneKindRatio {
		if nm := c.panes[neighbor.key]; nm.initialized {
			c.applyPaneValue(cx, neighbor, nm.initialValue)
		}
	}
	if primary.onResizeEnd != nil {
		primary.onResizeEnd(cx, initVal)
	}
}

func (c *splitComp) applyAdjustment(
	cx *core.Cx,
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	startPx, startVal [2]float32,
	weightPerPx float64,
	targetPx float32,
	allowSnapCollapse bool,
) ([2]float32, bool) {
	primary := p.panes[primaryIdx]
	neighbor := p.panes[neighborIdx]
	if allowSnapCollapse && primary.collapsible && primary.minSize > 0 {
		closed := c.isCollapsed(primary)
		if !closed && targetPx < primary.minSize/2 {
			c.setCollapse(cx, primary, true)
			return startVal, true
		}
		if closed && targetPx >= primary.minSize/2 {
			c.setCollapse(cx, primary, false)
			return startVal, false
		}
		if closed {
			return startVal, true
		}
	}
	next, _ := splitComputeNextValues(primary, neighbor, startPx, startVal, targetPx, weightPerPx)
	c.applyPaneValue(cx, primary, next[0])
	if primary.kind != paneKindFixed && neighbor.kind != paneKindFixed {
		c.applyPaneValue(cx, neighbor, next[1])
	}
	return next, false
}

func (c *splitComp) handleLost(cx *core.Cx, tok uint64) {
	if !c.drag.active || c.drag.seq != tok {
		return
	}
	snap := c.drag
	c.drag = splitDragSession{}
	p := c.props.Peek()
	c.emitResizeEnd(cx, &p, snap.primaryIdx, snap.neighborIdx, snap.lastVal)
}

func (c *splitComp) emitResizeEnd(cx *core.Cx, p *splitViewProps, primaryIdx, neighborIdx int, vals [2]float32) {
	if primaryIdx >= 0 && primaryIdx < len(p.panes) {
		if fn := p.panes[primaryIdx].onResizeEnd; fn != nil {
			fn(cx, vals[0])
		}
	}
	if neighborIdx >= 0 && neighborIdx < len(p.panes) {
		primary := p.panes[primaryIdx]
		neighbor := p.panes[neighborIdx]
		if primary.kind != paneKindFixed && neighbor.kind != paneKindFixed && neighbor.onResizeEnd != nil {
			neighbor.onResizeEnd(cx, vals[1])
		}
	}
}

func (p *splitViewProps) validActivePair(primaryIdx, neighborIdx int) bool {
	return !p.disabled && primaryIdx >= 0 && neighborIdx >= 0 &&
		primaryIdx < len(p.panes) && neighborIdx < len(p.panes)
}

func (c *splitComp) handleDividerPointer(
	cx *core.Cx,
	ev core.PointerEvent,
	dividerIdx, primaryIdx, neighborIdx int,
	reverse bool,
) bool {
	p := c.props.Peek()
	if !p.validActivePair(primaryIdx, neighborIdx) {
		return false
	}
	switch ev.Phase {
	case core.PointerDown:
		return c.handlePointerDown(cx, ev, &p, dividerIdx, primaryIdx, neighborIdx, reverse)
	case core.PointerMove:
		return c.handlePointerMove(cx, ev, &p)
	case core.PointerUp:
		return c.handlePointerUp(cx, ev, &p)
	case core.PointerCancel:
		return c.handlePointerCancel(cx, ev, &p)
	default:
		return false
	}
}

func (c *splitComp) handlePointerDown(
	cx *core.Cx,
	ev core.PointerEvent,
	p *splitViewProps,
	dividerIdx, primaryIdx, neighborIdx int,
	reverse bool,
) bool {
	if !shouldStartPrimaryDrag(ev, p.disabled, false) {
		return false
	}
	primary := p.panes[primaryIdx]
	neighbor := p.panes[neighborIdx]
	if ev.Clicks >= 2 {
		c.resetPair(cx, primary, neighbor)
		return true
	}
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return false
	}
	startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
	c.dragSeq++
	tok := c.dragSeq
	h := cx.CapturePointer(ev.Target, ev.PointerID, func(ecx *core.Cx) {
		c.handleLost(ecx, tok)
	})
	if !h.Valid() {
		return false
	}
	c.drag = splitDragSession{
		active:      true,
		seq:         tok,
		handle:      h,
		pointerID:   ev.PointerID,
		dividerIdx:  dividerIdx,
		primaryIdx:  primaryIdx,
		neighborIdx: neighborIdx,
		vertical:    p.vertical,
		reverse:     reverse,
		startPos:    splitAxisVal(ev.Position, p.vertical),
		startPx:     startPx,
		startVal:    startVal,
		lastVal:     startVal,
		collapsed:   c.isCollapsed(primary),
		weightPerPx: splitWeightPerPx(startPx, startVal, primary, neighbor),
	}
	c.bump()
	return true
}

func (c *splitComp) handlePointerMove(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.active || ev.PointerID != c.drag.pointerID {
		return false
	}
	delta := splitAxisVal(ev.Position, c.drag.vertical) - c.drag.startPos
	if c.drag.reverse {
		delta = -delta
	}
	next, collapsed := c.applyAdjustment(
		cx, p,
		c.drag.primaryIdx, c.drag.neighborIdx,
		c.drag.startPx, c.drag.startVal,
		c.drag.weightPerPx,
		c.drag.startPx[0]+delta,
		true,
	)
	c.drag.lastVal = next
	c.drag.collapsed = collapsed
	return true
}

func (c *splitComp) handlePointerUp(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.active || ev.PointerID != c.drag.pointerID || ev.Button != core.PointerButtonPrimary {
		return false
	}
	snap := c.drag
	c.drag = splitDragSession{}
	delta := splitAxisVal(ev.Position, snap.vertical) - snap.startPos
	if snap.reverse {
		delta = -delta
	}
	last, _ := c.applyAdjustment(
		cx, p,
		snap.primaryIdx, snap.neighborIdx,
		snap.startPx, snap.startVal,
		snap.weightPerPx,
		snap.startPx[0]+delta,
		true,
	)
	c.bump()
	c.emitResizeEnd(cx, p, snap.primaryIdx, snap.neighborIdx, last)
	return true
}

func (c *splitComp) handlePointerCancel(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.active || ev.PointerID != c.drag.pointerID {
		return false
	}
	snap := c.drag
	c.drag = splitDragSession{}
	c.bump()
	c.emitResizeEnd(cx, p, snap.primaryIdx, snap.neighborIdx, snap.lastVal)
	return true
}

func (c *splitComp) adjustDiscrete(cx *core.Cx, primaryIdx, neighborIdx int, target func(startPx, lo, hi float32) float32) {
	p := c.props.Peek()
	if !p.validActivePair(primaryIdx, neighborIdx) {
		return
	}
	primary := p.panes[primaryIdx]
	neighbor := p.panes[neighborIdx]
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return
	}
	startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
	lo, hi := splitPairBounds(primary, neighbor, startPx[0]+startPx[1])
	next, _ := c.applyAdjustment(
		cx, &p,
		primaryIdx, neighborIdx,
		startPx, startVal,
		splitWeightPerPx(startPx, startVal, primary, neighbor),
		target(startPx[0], lo, hi),
		false,
	)
	c.emitResizeEnd(cx, &p, primaryIdx, neighborIdx, next)
}

func (c *splitComp) handleDividerKeyDown(
	cx *core.Cx,
	ev core.KeyEvent,
	primaryIdx, neighborIdx int,
	reverse bool,
) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	p := c.props.Peek()
	if !p.validActivePair(primaryIdx, neighborIdx) {
		return false
	}
	primary := p.panes[primaryIdx]
	less, more := core.KeyLeft, core.KeyRight
	if p.vertical {
		less, more = core.KeyUp, core.KeyDown
	}
	if reverse {
		less, more = more, less
	}
	closed := c.isCollapsed(primary)
	if ev.Key == core.KeyEnter || (closed && (ev.Key == more || ev.Key == core.KeyEnd)) {
		if !primary.collapsible {
			return false
		}
		c.setCollapse(cx, primary, !closed)
		return true
	}
	switch ev.Key {
	case less:
		c.adjustDiscrete(cx, primaryIdx, neighborIdx, func(cur, _, _ float32) float32 { return cur - splitKeyStep })
		return true
	case more:
		c.adjustDiscrete(cx, primaryIdx, neighborIdx, func(cur, _, _ float32) float32 { return cur + splitKeyStep })
		return true
	case core.KeyHome:
		c.adjustDiscrete(cx, primaryIdx, neighborIdx, func(_, lo, _ float32) float32 { return lo })
		return true
	case core.KeyEnd:
		c.adjustDiscrete(cx, primaryIdx, neighborIdx, func(_, _, hi float32) float32 { return hi })
		return true
	default:
		return false
	}
}

func (c *splitComp) buildPaneElement(cx *core.Cx, pane paneProps, value float32, closed, vertical bool, growScale float64) core.Element {
	sb := core.NewStyle().Column().OverflowHidden()
	effVal, minSz, maxSz, hasMax := value, pane.minSize, pane.maxSize, pane.hasMaxSize
	if closed {
		effVal, minSz, maxSz, hasMax = 0, 0, 0, true
	}
	if pane.kind == paneKindFixed {
		sb.Shrink(1)
		if vertical {
			sb.Height(effVal)
		} else {
			sb.Width(effVal)
		}
	} else {
		sb.Grow(float32(float64(effVal) * growScale)).Basis(0)
	}
	if vertical {
		sb.MinHeight(minSz)
		if hasMax {
			sb.MaxHeight(maxSz)
		}
	} else {
		sb.MinWidth(minSz)
		if hasMax {
			sb.MaxWidth(maxSz)
		}
	}

	var child core.Element
	if pane.collapsible {
		innerSB := core.NewStyle().Column().Grow(1).Shrink(1).MinWidth(0).MinHeight(0)
		if closed {
			innerSB.Hidden(true)
		}
		var innerKids []core.Element
		if pane.hasContent {
			innerKids = append(innerKids, pane.content)
		}
		child = core.Div(innerKids...).Style(innerSB.Build())
	} else if pane.hasContent {
		child = pane.content
	}

	d := core.Div(child).Ref(c.paneRef(cx, pane.key)).Style(sb.Build())
	if pane.id != "" {
		d.ID(pane.id)
	}
	if pane.label != "" {
		return core.Keyed(pane.key, core.WithSemantics(
			core.NewSemantics().Role(core.RoleGroup).Label(pane.label).Build(),
			d,
		))
	}
	return core.Keyed(pane.key, d)
}

func (c *splitComp) buildDivider(
	cx *core.Cx,
	p *splitViewProps,
	dividerIdx, primaryIdx, neighborIdx int,
	reversed bool,
) core.Element {
	primary := p.panes[primaryIdx]
	dir := cx.LayoutDirection()
	effReverse := reversed != (!p.vertical && dir == core.LayoutDirectionRightToLeft)

	divSB := core.NewStyle().Shrink(0).JustifyContent(core.Center).AlignItems(core.Stretch)
	lineSB := core.NewStyle().Background(core.ColorBorder)
	semOrient := core.OrientationVertical
	if p.vertical {
		divSB.Height(splitDividerSize).Column()
		lineSB.Height(1)
		semOrient = core.OrientationHorizontal
		if !p.disabled {
			divSB.Cursor(core.CursorResizeNS)
		}
	} else {
		divSB.Width(splitDividerSize).Row()
		lineSB.Width(1)
		if !p.disabled {
			divSB.Cursor(core.CursorResizeEW)
		}
	}
	if c.drag.active && c.drag.dividerIdx == dividerIdx {
		divSB.Background(core.ColorSelection)
	} else if !p.disabled {
		divSB.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) })
	}
	divSB.FocusRing(core.FocusRingAuto)

	line := core.IgnorePointer(core.Div().Style(lineSB.Build()))
	d := core.Div(line).Disabled(p.disabled).Focusable(!p.disabled).Style(divSB.Build())
	if primary.id != "" {
		d.ID(primary.id + "-divider")
	}
	if !p.disabled {
		d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			return c.handleDividerPointer(ecx, ev, dividerIdx, primaryIdx, neighborIdx, effReverse)
		})
		d.OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			return c.handleDividerKeyDown(ecx, ev, primaryIdx, neighborIdx, effReverse)
		})
	}

	sem := core.NewSemantics().Role(core.RoleSeparator).Orientation(semOrient)
	if primary.label != "" {
		sem.Label(readStrings(cx).resizePane(primary.label))
	}
	val := c.effectiveValue(primary)
	if c.isCollapsed(primary) {
		val = 0
	}
	sem.Value(formatFloat32(val))
	if !p.disabled {
		sem.OnIncrement(func(ecx *core.Cx) {
			curP := c.props.Peek()
			curPrimary := curP.panes[primaryIdx]
			if c.isCollapsed(curPrimary) {
				c.setCollapse(ecx, curPrimary, false)
				return
			}
			c.adjustDiscrete(ecx, primaryIdx, neighborIdx, func(cur, _, _ float32) float32 { return cur + splitKeyStep })
		})
		sem.OnDecrement(func(ecx *core.Cx) {
			c.adjustDiscrete(ecx, primaryIdx, neighborIdx, func(cur, _, _ float32) float32 { return cur - splitKeyStep })
		})
		sem.OnSetValue(func(ecx *core.Cx, raw string) {
			if target, ok := parseSemanticFloat32(raw); ok {
				c.adjustDiscrete(ecx, primaryIdx, neighborIdx, func(_, _, _ float32) float32 { return target })
			}
		})
	}
	return core.WithSemantics(sem.Build(), d)
}

func (c *splitComp) computeGrowScale(p *splitViewProps, vals []float32) float64 {
	minW := float32(math.MaxFloat32)
	totalW := 0.0
	for i := range p.panes {
		pane := &p.panes[i]
		if pane.kind != paneKindFixed && vals[i] > 0 {
			minW = min(minW, vals[i])
			totalW += float64(vals[i])
		}
	}
	if totalW == 0 {
		return 1
	}
	const limit = 0x1p64
	scale := math.Ldexp(1, -math.Ilogb(float64(minW)))
	if totalW*scale < limit/2 {
		return scale
	}
	if totalW*scale > limit {
		scale = math.Ldexp(1, math.Ilogb(limit/totalW))
	}
	return scale
}

func (c *splitComp) Build(cx *core.Cx) core.Element {
	_ = c.version.Get(cx)
	p := c.props.Get(cx)

	vals := make([]float32, len(p.panes))
	closed := make([]bool, len(p.panes))
	flexCount := 0
	for i := range p.panes {
		pane := p.panes[i]
		vals[i], closed[i] = c.readPaneMemory(pane)
		if pane.kind != paneKindFixed {
			flexCount++
		}
	}
	growScale := c.computeGrowScale(&p, vals)

	children := make([]core.Element, 0, max(0, len(p.panes)*2-1))
	flexSeen := 0
	for i := range p.panes {
		pane := p.panes[i]
		if pane.kind != paneKindFixed {
			flexSeen++
		}
		children = append(children, c.buildPaneElement(cx, pane, vals[i], closed[i], p.vertical, growScale))
		if i+1 < len(p.panes) {
			primaryIdx, neighborIdx := i, i+1
			reversed := splitTrailingPrimary(pane, p.panes[i+1], flexSeen, flexCount)
			if reversed {
				primaryIdx, neighborIdx = i+1, i
			}
			children = append(children, c.buildDivider(cx, &p, i, primaryIdx, neighborIdx, reversed))
		}
	}

	rootSB := core.NewStyle().AlignItems(core.Stretch).OverflowHidden()
	if p.vertical {
		rootSB.Column()
	} else {
		rootSB.Row()
	}
	root := core.Div(children...)
	return applyRootVisual(root, rootSB.Build(), p.common)
}

// Element freezes the SplitView builder into an immutable core.Element.
func (e *SplitViewElement) Element() core.Element {
	if e == nil {
		return nil
	}
	panes := make([]paneProps, len(e.panes))
	copy(panes, e.panes)
	p := splitViewProps{
		common:   e.common.freeze(),
		panes:    panes,
		vertical: e.vertical,
		disabled: e.disabled,
	}
	el := core.MountWith(p, newSplitComp)
	return applyShellIdentity(el, p.common.ident)
}
