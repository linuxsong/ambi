package widgets

import (
	"math"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

const (
	splitDividerSize   float32 = 6
	splitKeyStep       float32 = 10
	splitAutoKeyPrefix         = "\x00split-idx:"
)

type paneSizeKind uint8

const (
	paneKindFlex paneSizeKind = iota
	paneKindFixed
)

// PaneElement configures one pane inside a SplitView.
type PaneElement struct {
	id          string
	key         string
	content     core.Element
	label       string
	kind        paneSizeKind
	value       float32
	minSize     float32
	maxSize     float32
	hasMaxSize  bool
	onResize    func(*core.Cx, float32)
	onResizeEnd func(*core.Cx, float32)
	collapsible bool
	collapsed   bool
	onCollapse  func(*core.Cx, bool)
}

type paneProps struct {
	id          string
	key         string
	content     core.Element
	hasContent  bool
	label       string
	kind        paneSizeKind
	value       float32
	minSize     float32
	maxSize     float32
	hasMaxSize  bool
	onResize    func(*core.Cx, float32)
	onResizeEnd func(*core.Cx, float32)
	collapsible bool
	collapsed   bool
	onCollapse  func(*core.Cx, bool)
}

func (p *paneProps) maxPx() float32 {
	if p.hasMaxSize {
		return p.maxSize
	}
	return float32(math.Inf(1))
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

// Size sets a fixed size in logical pixels (last of Size/Flex wins).
func (p *PaneElement) Size(px float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.kind = paneKindFixed
	p.value = max(float32(0), sanitizeFinite(px))
	return p
}

// Flex sets a relative flex weight (default 1; last of Size/Flex wins).
func (p *PaneElement) Flex(weight float32) *PaneElement {
	if p == nil {
		return nil
	}
	p.kind = paneKindFlex
	p.value = max(float32(0), sanitizeFinite(weight))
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

// OnResize switches the pane into controlled resize mode. Fixed panes report
// logical pixels; flexible panes report weight when more than one flexible pane
// exists.
func (p *PaneElement) OnResize(fn func(*core.Cx, float32)) *PaneElement {
	if p == nil {
		return nil
	}
	p.onResize = fn
	return p
}

// OnResizeEnd runs once when a resize drag or keyboard/semantic adjustment ends.
// In controlled mode it reports the gesture's last requested value (matching
// Slider/RangeSlider OnChangeEnd); if a controlled OnCollapse vetoes a collapse
// change, the next PointerDown re-converges from the committed props.
func (p *PaneElement) OnResizeEnd(fn func(*core.Cx, float32)) *PaneElement {
	if p == nil {
		return nil
	}
	p.onResizeEnd = fn
	return p
}

// Collapsible allows a fixed pane to collapse when dragged below half of MinSize
// (or below 0 when MinSize is 0) or toggled via Enter on its divider. When all
// panes are fixed-size and both sides of a divider are collapsible, that
// divider deterministically binds keyboard and semantic resize actions to its
// leading (left/top) pane; double-clicking resets and expands both panes.
// Reopening a collapsed fixed pane and its semantic Range are limited to the
// contiguous budget other panes can currently yield while respecting their
// minimum sizes.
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
	return p
}

// OnCollapse switches collapse state into controlled mode.
func (p *PaneElement) OnCollapse(fn func(*core.Cx, bool)) *PaneElement {
	if p == nil {
		return nil
	}
	p.onCollapse = fn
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
			key = splitAutoKeyPrefix + strconv.Itoa(idx)
		}
	}
	return paneProps{
		id:          p.id,
		key:         key,
		content:     content,
		hasContent:  hasContent,
		label:       p.label,
		kind:        p.kind,
		value:       p.value,
		minSize:     p.minSize,
		maxSize:     p.maxSize,
		hasMaxSize:  p.hasMaxSize,
		onResize:    p.onResize,
		onResizeEnd: p.onResizeEnd,
		collapsible: p.collapsible && p.kind == paneKindFixed,
		collapsed:   p.collapsed,
		onCollapse:  p.onCollapse,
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
	common      commonConfig
	panes       []paneProps
	dividerKeys []string
	vertical    bool
	disabled    bool
}

// SplitView returns a horizontal split view builder containing panes. When all
// panes are fixed-size and both sides of a divider are collapsible, the
// divider deterministically targets its leading (left/top) pane for keyboard
// and semantic adjustments, and double-clicking resets both panes and expands
// any collapsed side. Reopening a collapsed fixed pane and its semantic Range
// are limited to the contiguous budget other panes can currently yield while
// respecting their minimum sizes.
func SplitView(panes ...*PaneElement) *SplitViewElement {
	sv := &SplitViewElement{}
	for _, p := range panes {
		if p != nil {
			sv.panes = append(sv.panes, p.freeze(len(sv.panes)))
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
	observedSize     core.Size
	hasObserved      bool
	savedCollapse    bool
	hasSavedCollapse bool
}

type splitDragState struct {
	session                   pointerDragSession
	dividerKey                string
	primaryKey                string
	neighborKey               string
	vertical                  bool
	reverse                   bool
	collapsed                 bool
	primaryCommittedCollapsed bool
	neighborCollapsed         bool
	reopenFixedPair           bool
	reopenBudget              float32
	flexCount                 int
	kinds                     [2]paneSizeKind
	collapsible               [2]bool
	startPos                  float32
	startPx                   [2]float32
	startVal                  [2]float32
	lastVal                   [2]float32
	weightPerPx               float64
	reportMask                [2]bool
	endCallbacks              [2]func(*core.Cx, float32)
}

type splitComp struct {
	props            core.ReadSource[splitViewProps]
	version          *core.State[uint64]
	panes            map[string]splitPaneMemory
	paneRefs         map[string]*core.Ref
	drag             splitDragState
	containerSize    core.Size
	hasContainerSize bool
}

func newSplitComp(ic *core.InitContext, props core.ReadSource[splitViewProps]) *splitComp {
	c := &splitComp{
		props:    props,
		version:  core.NewState(uint64(0)),
		panes:    make(map[string]splitPaneMemory),
		paneRefs: make(map[string]*core.Ref),
	}
	initProps := props.Peek()
	c.syncInitialPaneMemory(initProps.panes)
	core.Effect(ic, func(cx *core.Cx) func() {
		_ = c.version.Get(cx)
		p := c.props.Get(cx)
		c.syncInitialPaneMemory(p.panes)
		if c.drag.session.active {
			if p.disabled || !c.dragPairStillValid(&p) {
				c.finishDrag(cx)
			} else if primaryIdx, _, ok := findPanePair(&p, c.drag.primaryKey, c.drag.neighborKey); ok {
				c.syncPrimaryCommittedCollapsed(&p.panes[primaryIdx])
			}
		}
		return nil
	})
	return c
}

// syncInitialPaneMemory records first-seen values, preserves observed sizes,
// prunes stale refs, and clears hasObserved for temporarily absent panes while
// keeping their user size and collapse memory until unmount (M1c-DE3).
func (c *splitComp) syncInitialPaneMemory(panes []paneProps) {
	keep := make(map[string]struct{}, len(panes))
	for i := range panes {
		keep[panes[i].key] = struct{}{}
	}
	for k := range c.paneRefs {
		if _, ok := keep[k]; !ok {
			delete(c.paneRefs, k)
		}
	}
	for k, m := range c.panes {
		if _, ok := keep[k]; !ok && m.hasObserved {
			m.hasObserved = false
			c.panes[k] = m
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
				observedSize: m.observedSize,
				hasObserved:  m.hasObserved,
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

func (c *splitComp) effectiveValue(pane *paneProps) float32 {
	if pane.onResize != nil {
		return pane.value
	}
	if m, ok := c.panes[pane.key]; ok && m.hasValue && m.kind == pane.kind {
		return m.value
	}
	return pane.value
}

func (c *splitComp) isCollapsed(pane *paneProps) bool {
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

func countFlexPanes(p *splitViewProps) int {
	n := 0
	for i := range p.panes {
		if p.panes[i].kind != paneKindFixed {
			n++
		}
	}
	return n
}

func shouldReportPane(pane *paneProps, flexCount int) bool {
	return pane.kind == paneKindFixed || flexCount > 1
}

func findPanePair(p *splitViewProps, primaryKey, neighborKey string) (primaryIdx, neighborIdx int, ok bool) {
	primaryIdx, neighborIdx = -1, -1
	for i := range p.panes {
		switch p.panes[i].key {
		case primaryKey:
			primaryIdx = i
		case neighborKey:
			neighborIdx = i
		}
	}
	if primaryIdx < 0 || neighborIdx < 0 {
		return -1, -1, false
	}
	return primaryIdx, neighborIdx, true
}

func resolveActivePair(p *splitViewProps, primaryKey, neighborKey string) (primaryIdx, neighborIdx int, ok bool) {
	if p.disabled {
		return -1, -1, false
	}
	return findPanePair(p, primaryKey, neighborKey)
}

func splitTrailingPrimary(left, right *paneProps, flexSeen, flexCount int) bool {
	switch {
	case right.kind != paneKindFixed:
		return false
	case left.kind != paneKindFixed:
		return true
	case flexCount == 0:
		return !left.collapsible && right.collapsible
	case flexSeen == flexCount:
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

func splitPairBounds(primary, neighbor *paneProps, total float32, neighborClosed, reopenFixedPair bool) (lo, hi float32) {
	if reopenFixedPair && neighborClosed {
		return primary.minSize, min(primary.maxPx(), total)
	}
	minOther, maxOther := neighbor.minSize, neighbor.maxPx()
	if neighborClosed {
		minOther, maxOther = 0, 0
	}
	return max(primary.minSize, total-maxOther), min(primary.maxPx(), total-minOther)
}

func (c *splitComp) samplePanePx(cx *core.Cx, key string, vertical bool) (float32, bool) {
	ref := c.paneRefs[key]
	if ref == nil {
		return 0, false
	}
	rb, ok := cx.NodeBounds(ref.NodeID())
	if !ok {
		return 0, false
	}
	return splitAxisDim(core.Size{Width: rb.Width, Height: rb.Height}, vertical), true
}

func (c *splitComp) samplePairPx(cx *core.Cx, primary, neighbor *paneProps, vertical bool) ([2]float32, bool) {
	p0, ok0 := c.samplePanePx(cx, primary.key, vertical)
	p1, ok1 := c.samplePanePx(cx, neighbor.key, vertical)
	if !ok0 || !ok1 {
		return [2]float32{}, false
	}
	return [2]float32{p0, p1}, true
}

func paneIsFree(pane *paneProps, value, px float32) bool {
	return pane.kind != paneKindFixed && value > 0 && px > pane.minSize && px < pane.maxPx()
}

func (c *splitComp) sampleWeightPerPx(
	cx *core.Cx,
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	startPx, startVal [2]float32,
) float64 {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	if primary.kind == paneKindFixed && neighbor.kind == paneKindFixed {
		return 0
	}
	var pairWeight, pairPx float64
	if primary.kind != paneKindFixed {
		pairWeight += float64(startVal[0])
		pairPx += float64(startPx[0])
	}
	if neighbor.kind != paneKindFixed {
		pairWeight += float64(startVal[1])
		pairPx += float64(startPx[1])
	}
	if paneIsFree(primary, startVal[0], startPx[0]) && paneIsFree(neighbor, startVal[1], startPx[1]) && pairPx > 0 {
		return pairWeight / pairPx
	}

	var freeWeight, freePx, totalWeight, totalPx float64
	for i := range p.panes {
		pane := &p.panes[i]
		if pane.kind == paneKindFixed {
			continue
		}
		px, ok := c.samplePanePx(cx, pane.key, p.vertical)
		if !ok {
			continue
		}
		val := c.effectiveValue(pane)
		totalWeight += float64(val)
		totalPx += float64(px)
		if paneIsFree(pane, val, px) {
			freeWeight += float64(val)
			freePx += float64(px)
		}
	}
	switch {
	case freePx > 0:
		return freeWeight / freePx
	case pairPx > 0:
		return pairWeight / pairPx
	case totalPx > 0:
		return totalWeight / totalPx
	default:
		return 0
	}
}

func (c *splitComp) otherPositiveWeight(p *splitViewProps, primaryKey, neighborKey string) bool {
	for i := range p.panes {
		pane := &p.panes[i]
		if pane.kind == paneKindFixed || pane.key == primaryKey || pane.key == neighborKey {
			continue
		}
		if c.effectiveValue(pane) > 0 {
			return true
		}
	}
	return false
}

// collapsedFixedPairBudget returns the contiguous budget other panes can
// currently yield while respecting their minimum sizes.
func (c *splitComp) collapsedFixedPairBudget(
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	pairObservedPx float32,
) float32 {
	if !c.hasContainerSize || len(p.panes) < 2 {
		return pairObservedPx
	}
	avail := max(float32(0), splitAxisDim(c.containerSize, p.vertical)-float32(len(p.panes)-1)*splitDividerSize)
	var otherFloor float32
	for i := range p.panes {
		if i == primaryIdx || i == neighborIdx {
			continue
		}
		other := &p.panes[i]
		if c.isCollapsed(other) {
			continue
		}
		if other.kind == paneKindFixed {
			if m := c.panes[other.key]; m.hasObserved {
				otherFloor += splitAxisDim(m.observedSize, p.vertical)
			} else {
				otherFloor += c.effectiveValue(other)
			}
			continue
		}
		otherFloor += other.minSize
	}
	return max(pairObservedPx, avail-otherFloor)
}

func (c *splitComp) computeNextPairValues(
	p *splitViewProps,
	primary, neighbor *paneProps,
	startPx, startVal [2]float32,
	targetPx, lo, hi float32,
	weightPerPx float64,
	flexCount int,
	reopenFixedPair bool,
	budgetPx float32,
	expandClosedPair bool,
) [2]float32 {
	total := startPx[0] + startPx[1]
	if reopenFixedPair {
		total = budgetPx
	}
	clampedPx := clampSliderValue(targetPx, lo, hi)
	moved := clampedPx != startPx[0] || expandClosedPair
	next := startVal
	if moved {
		neighborPx := max(float32(0), total-clampedPx)
		if reopenFixedPair && !expandClosedPair {
			// Keep the fixed neighbor's size intact while flexible panes absorb the reopened space.
			neighborPx = min(startPx[1], neighborPx)
		}
		pairPx := [2]float32{clampedPx, neighborPx}
		pair := [2]*paneProps{primary, neighbor}
		bothFixed := primary.kind == paneKindFixed && neighbor.kind == paneKindFixed
		for i := range 2 {
			if reopenFixedPair && i == 1 && !expandClosedPair && c.isCollapsed(neighbor) {
				continue
			}
			if !shouldReportPane(pair[i], flexCount) {
				continue
			}
			switch {
			case bothFixed:
				next[i] = pairPx[i]
			case pair[i].kind == paneKindFixed:
				next[i] = pairPx[i]
			case weightPerPx > 0:
				next[i] = float32(min(math.MaxFloat32, float64(pairPx[i])*weightPerPx))
			}
		}
		// Keep at least one positive flexible weight so freed space keeps a recipient.
		for i := range 2 {
			other := 1 - i
			if pair[i].kind != paneKindFixed && startVal[i] > 0 && next[i] == 0 &&
				(pair[other].kind == paneKindFixed || next[other] == 0) &&
				!c.otherPositiveWeight(p, primary.key, neighbor.key) {
				next[i] = startVal[i]
				break
			}
		}
	}
	return next
}

func (c *splitComp) reportPaneValue(cx *core.Cx, pane *paneProps, flexCount int, prevVal, nextVal float32) {
	if !shouldReportPane(pane, flexCount) || nextVal == prevVal {
		return
	}
	if pane.onResize != nil {
		pane.onResize(cx, nextVal)
		return
	}
	m := c.panes[pane.key]
	m.value = nextVal
	m.hasValue = true
	c.panes[pane.key] = m
	c.bump()
}

func (c *splitComp) setCollapse(cx *core.Cx, pane *paneProps, collapsed bool) {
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

func (c *splitComp) emitPairResizeEnd(cx *core.Cx, p *splitViewProps, primaryKey, neighborKey string, vals [2]float32) {
	primaryIdx, neighborIdx, ok := resolveActivePair(p, primaryKey, neighborKey)
	if !ok {
		return
	}
	flexCount := countFlexPanes(p)
	pair := [2]*paneProps{&p.panes[primaryIdx], &p.panes[neighborIdx]}
	for i := range 2 {
		if shouldReportPane(pair[i], flexCount) && pair[i].onResizeEnd != nil {
			pair[i].onResizeEnd(cx, vals[i])
		}
	}
}

func (c *splitComp) resetPair(cx *core.Cx, p *splitViewProps, primaryIdx, neighborIdx int) {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	primaryClosed := primary.collapsible && c.isCollapsed(primary)
	neighborClosed := neighbor.collapsible && c.isCollapsed(neighbor)
	flexCount := countFlexPanes(p)
	pair := [2]*paneProps{primary, neighbor}
	var resetVals [2]float32
	for i := range 2 {
		curVal := c.effectiveValue(pair[i])
		initVal := curVal
		if m := c.panes[pair[i].key]; m.initialized {
			initVal = m.initialValue
		}
		resetVals[i] = initVal
		if !primaryClosed && !neighborClosed {
			c.reportPaneValue(cx, pair[i], flexCount, curVal, initVal)
		}
	}
	if !primaryClosed && !neighborClosed {
		c.emitPairResizeEnd(cx, p, primary.key, neighbor.key, resetVals)
		return
	}

	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if ok {
		startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
		total := startPx[0] + startPx[1]
		reopenFixed := primary.kind == paneKindFixed && neighbor.kind == paneKindFixed
		if reopenFixed {
			total = c.collapsedFixedPairBudget(p, primaryIdx, neighborIdx, total)
		} else if c.hasContainerSize && len(p.panes) >= 2 {
			avail := max(float32(0), splitAxisDim(c.containerSize, p.vertical)-float32(len(p.panes)-1)*splitDividerSize)
			total = min(total, avail)
		}
		lo, hi := splitPairBounds(primary, neighbor, total, false, reopenFixed)
		if lo > hi {
			return
		}
		target := resetVals[0]
		weightPerPx := c.sampleWeightPerPx(cx, p, primaryIdx, neighborIdx, startPx, startVal)
		if primaryClosed {
			c.setCollapse(cx, primary, false)
		}
		if neighborClosed {
			c.setCollapse(cx, neighbor, false)
		}
		next := c.computeNextPairValues(p, primary, neighbor, startPx, startVal, target, lo, hi, weightPerPx, flexCount, true, total, true)
		c.reportPaneValue(cx, primary, flexCount, startVal[0], next[0])
		c.reportPaneValue(cx, neighbor, flexCount, startVal[1], next[1])
		if next != startVal {
			c.emitPairResizeEnd(cx, p, primary.key, neighbor.key, next)
		}
	}
}

func (c *splitComp) applyAdjustment(
	cx *core.Cx,
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	startPx, startVal, lastVal [2]float32,
	weightPerPx float64,
	targetPx float32,
	closed bool,
	allowSnapCollapse bool,
	reopenFixedPair bool,
	budgetPx float32,
) ([2]float32, bool) {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	flexCount := countFlexPanes(p)
	total := startPx[0] + startPx[1]
	if reopenFixedPair {
		total = budgetPx
	}
	neighborClosed := c.isCollapsed(neighbor)
	lo, hi := splitPairBounds(primary, neighbor, total, neighborClosed, reopenFixedPair)

	if allowSnapCollapse && primary.collapsible {
		threshold := primary.minSize / 2
		if !closed && targetPx < threshold {
			c.reportPaneValue(cx, primary, flexCount, lastVal[0], startVal[0])
			c.reportPaneValue(cx, neighbor, flexCount, lastVal[1], startVal[1])
			c.setCollapse(cx, primary, true)
			return startVal, true
		}
		if closed && targetPx > threshold && lo <= hi {
			c.setCollapse(cx, primary, false)
			closed = false
		}
	}
	// Collapsed panes or infeasible bounds never rewrite remembered sizes.
	if closed || lo > hi {
		return lastVal, closed
	}
	next := c.computeNextPairValues(p, primary, neighbor, startPx, startVal, targetPx, lo, hi, weightPerPx, flexCount, reopenFixedPair, budgetPx, false)
	c.reportPaneValue(cx, primary, flexCount, lastVal[0], next[0])
	if !reopenFixedPair || !neighborClosed {
		c.reportPaneValue(cx, neighbor, flexCount, lastVal[1], next[1])
	}
	return next, false
}

func (c *splitComp) finishDrag(cx *core.Cx) {
	ends := c.drag.endCallbacks
	mask := c.drag.reportMask
	lastVal := c.drag.lastVal
	c.drag.session.release(cx)
	c.drag.dividerKey = ""
	c.drag.reopenFixedPair = false
	c.drag.reopenBudget = 0
	c.drag.endCallbacks = [2]func(*core.Cx, float32){}
	c.drag.reportMask = [2]bool{}
	c.bump()
	for i := range 2 {
		if mask[i] && ends[i] != nil {
			ends[i](cx, lastVal[i])
		}
	}
}

func (c *splitComp) dragPairShapeMatches(p *splitViewProps, primaryIdx, neighborIdx int) bool {
	diff := primaryIdx - neighborIdx
	if diff != 1 && diff != -1 {
		return false
	}
	if p.vertical != c.drag.vertical ||
		p.panes[primaryIdx].kind != c.drag.kinds[0] ||
		p.panes[neighborIdx].kind != c.drag.kinds[1] ||
		p.panes[primaryIdx].collapsible != c.drag.collapsible[0] ||
		p.panes[neighborIdx].collapsible != c.drag.collapsible[1] {
		return false
	}
	if c.isCollapsed(&p.panes[neighborIdx]) != c.drag.neighborCollapsed {
		return false
	}
	curPrimaryCollapsed := c.isCollapsed(&p.panes[primaryIdx])
	if curPrimaryCollapsed != c.drag.primaryCommittedCollapsed && curPrimaryCollapsed != c.drag.collapsed {
		return false
	}
	curFlexCount := countFlexPanes(p)
	if c.drag.reopenFixedPair {
		if curFlexCount != c.drag.flexCount {
			return false
		}
		budget := c.collapsedFixedPairBudget(p, primaryIdx, neighborIdx, c.drag.startPx[0]+c.drag.startPx[1])
		if budget != c.drag.reopenBudget {
			return false
		}
	} else if (c.drag.kinds[0] != paneKindFixed || c.drag.kinds[1] != paneKindFixed) && curFlexCount != c.drag.flexCount {
		return false
	}
	divIdx := min(primaryIdx, neighborIdx)
	flexSeen := 0
	for i := 0; i <= divIdx; i++ {
		if p.panes[i].kind != paneKindFixed {
			flexSeen++
		}
	}
	reversed := splitTrailingPrimary(&p.panes[divIdx], &p.panes[divIdx+1], flexSeen, curFlexCount)
	expPrimary, expNeighbor := divIdx, divIdx+1
	if reversed {
		expPrimary, expNeighbor = divIdx+1, divIdx
	}
	return expPrimary == primaryIdx && expNeighbor == neighborIdx
}

func (c *splitComp) syncPrimaryCommittedCollapsed(primary *paneProps) {
	curPrimaryCollapsed := c.isCollapsed(primary)
	if curPrimaryCollapsed == c.drag.collapsed && curPrimaryCollapsed != c.drag.primaryCommittedCollapsed {
		c.drag.primaryCommittedCollapsed = curPrimaryCollapsed
	}
}

func (c *splitComp) dragPairStillValid(p *splitViewProps) bool {
	primaryIdx, neighborIdx, ok := findPanePair(p, c.drag.primaryKey, c.drag.neighborKey)
	if !ok || !c.dragPairShapeMatches(p, primaryIdx, neighborIdx) {
		return false
	}
	divIdx := min(primaryIdx, neighborIdx)
	return divIdx < len(p.dividerKeys) && p.dividerKeys[divIdx] == c.drag.dividerKey
}

func (c *splitComp) handleLost(cx *core.Cx, tok uint64) {
	if !c.drag.session.matchesToken(tok) {
		return
	}
	c.finishDrag(cx)
}

func (c *splitComp) handleDividerPointer(
	cx *core.Cx,
	ev core.PointerEvent,
	dividerKey, primaryKey, neighborKey string,
	reverse bool,
) bool {
	p := c.props.Peek()
	primaryIdx, neighborIdx, ok := findPanePair(&p, primaryKey, neighborKey)
	if p.disabled || !ok {
		if c.drag.session.matchesPointer(ev) {
			c.finishDrag(cx)
			return true
		}
		return false
	}
	if ev.Phase != core.PointerDown && c.drag.session.matchesPointer(ev) {
		if dividerKey != c.drag.dividerKey || reverse != c.drag.reverse || !c.dragPairShapeMatches(&p, primaryIdx, neighborIdx) {
			c.finishDrag(cx)
			return true
		}
	}
	switch ev.Phase {
	case core.PointerDown:
		return c.handlePointerDown(cx, ev, &p, dividerKey, primaryIdx, neighborIdx, reverse)
	case core.PointerMove:
		return c.handlePointerMove(cx, ev, &p)
	case core.PointerUp:
		return c.handlePointerUp(cx, ev, &p)
	case core.PointerCancel:
		return c.handlePointerCancel(cx, ev)
	default:
		return false
	}
}

func (c *splitComp) handlePointerDown(
	cx *core.Cx,
	ev core.PointerEvent,
	p *splitViewProps,
	dividerKey string,
	primaryIdx, neighborIdx int,
	reverse bool,
) bool {
	if !shouldStartPrimaryDrag(ev, p.disabled, false) || c.drag.session.active {
		return false
	}
	if ev.Clicks >= 2 {
		cx.Focus(ev.Target)
		c.resetPair(cx, p, primaryIdx, neighborIdx)
		return true
	}
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return false
	}
	if !c.drag.session.begin(cx, ev, c.handleLost) {
		return false
	}
	cx.Focus(ev.Target)
	flexCount := countFlexPanes(p)
	pair := [2]*paneProps{primary, neighbor}
	var mask [2]bool
	var ends [2]func(*core.Cx, float32)
	for i := range 2 {
		if shouldReportPane(pair[i], flexCount) {
			mask[i] = true
			ends[i] = pair[i].onResizeEnd
		}
	}
	startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
	collapsed := c.isCollapsed(primary)
	reopenFixed := collapsed && primary.kind == paneKindFixed && neighbor.kind == paneKindFixed
	var reopenBudget float32
	if reopenFixed {
		reopenBudget = c.collapsedFixedPairBudget(p, primaryIdx, neighborIdx, startPx[0]+startPx[1])
	}
	c.drag.dividerKey = dividerKey
	c.drag.primaryKey = primary.key
	c.drag.neighborKey = neighbor.key
	c.drag.vertical = p.vertical
	c.drag.reverse = reverse
	c.drag.collapsed = collapsed
	c.drag.primaryCommittedCollapsed = collapsed
	c.drag.neighborCollapsed = c.isCollapsed(neighbor)
	c.drag.reopenFixedPair = reopenFixed
	c.drag.reopenBudget = reopenBudget
	c.drag.flexCount = flexCount
	c.drag.kinds = [2]paneSizeKind{primary.kind, neighbor.kind}
	c.drag.collapsible = [2]bool{primary.collapsible, neighbor.collapsible}
	c.drag.startPos = splitAxisVal(ev.Position, p.vertical)
	c.drag.startPx = startPx
	c.drag.startVal = startVal
	c.drag.lastVal = startVal
	c.drag.weightPerPx = c.sampleWeightPerPx(cx, p, primaryIdx, neighborIdx, startPx, startVal)
	c.drag.reportMask = mask
	c.drag.endCallbacks = ends
	c.bump()
	return true
}

func (c *splitComp) handlePointerMove(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.session.matchesPointer(ev) {
		return false
	}
	primaryIdx, neighborIdx, ok := resolveActivePair(p, c.drag.primaryKey, c.drag.neighborKey)
	if !ok || !c.dragPairShapeMatches(p, primaryIdx, neighborIdx) {
		c.finishDrag(cx)
		return true
	}
	c.syncPrimaryCommittedCollapsed(&p.panes[primaryIdx])
	delta := splitAxisVal(ev.Position, c.drag.vertical) - c.drag.startPos
	if c.drag.reverse {
		delta = -delta
	}
	c.drag.lastVal, c.drag.collapsed = c.applyAdjustment(
		cx, p,
		primaryIdx, neighborIdx,
		c.drag.startPx, c.drag.startVal, c.drag.lastVal,
		c.drag.weightPerPx,
		c.drag.startPx[0]+delta,
		c.drag.collapsed,
		true,
		c.drag.reopenFixedPair,
		c.drag.reopenBudget,
	)
	return true
}

func (c *splitComp) handlePointerUp(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.session.matchesPointer(ev) || ev.Button != core.PointerButtonPrimary {
		return false
	}
	primaryIdx, neighborIdx, ok := resolveActivePair(p, c.drag.primaryKey, c.drag.neighborKey)
	if !ok {
		c.finishDrag(cx)
		return true
	}
	delta := splitAxisVal(ev.Position, c.drag.vertical) - c.drag.startPos
	if c.drag.reverse {
		delta = -delta
	}
	last, closed := c.applyAdjustment(
		cx, p,
		primaryIdx, neighborIdx,
		c.drag.startPx, c.drag.startVal, c.drag.lastVal,
		c.drag.weightPerPx,
		c.drag.startPx[0]+delta,
		c.drag.collapsed,
		true,
		c.drag.reopenFixedPair,
		c.drag.reopenBudget,
	)
	c.drag.lastVal = last
	c.drag.collapsed = closed
	c.finishDrag(cx)
	return true
}

func (c *splitComp) handlePointerCancel(cx *core.Cx, ev core.PointerEvent) bool {
	if !c.drag.session.matchesPointer(ev) {
		return false
	}
	c.finishDrag(cx)
	return true
}

func (c *splitComp) adjustDiscreteTarget(
	cx *core.Cx,
	primaryKey, neighborKey string,
	target func(startPx, lo, hi float32) float32,
	allowSnapCollapse bool,
) {
	p := c.props.Peek()
	primaryIdx, neighborIdx, ok := resolveActivePair(&p, primaryKey, neighborKey)
	if !ok {
		return
	}
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	closed := c.isCollapsed(primary)
	if closed && !allowSnapCollapse {
		return
	}
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return
	}
	startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
	total := startPx[0] + startPx[1]
	reopenFixed := closed && primary.kind == paneKindFixed && neighbor.kind == paneKindFixed
	if reopenFixed {
		total = c.collapsedFixedPairBudget(&p, primaryIdx, neighborIdx, total)
	}
	lo, hi := splitPairBounds(primary, neighbor, total, c.isCollapsed(neighbor), reopenFixed)
	wpp := c.sampleWeightPerPx(cx, &p, primaryIdx, neighborIdx, startPx, startVal)
	next, _ := c.applyAdjustment(
		cx, &p, primaryIdx, neighborIdx,
		startPx, startVal, startVal, wpp,
		target(startPx[0], lo, hi), closed, allowSnapCollapse, reopenFixed, total,
	)
	c.emitPairResizeEnd(cx, &p, primaryKey, neighborKey, next)
}

func (c *splitComp) reopenCollapsedPrimary(cx *core.Cx, p *splitViewProps, primaryIdx, neighborIdx int) {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if ok {
		startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
		total := startPx[0] + startPx[1]
		reopenFixed := primary.kind == paneKindFixed && neighbor.kind == paneKindFixed
		if reopenFixed {
			total = c.collapsedFixedPairBudget(p, primaryIdx, neighborIdx, total)
		} else if c.hasContainerSize && len(p.panes) >= 2 {
			avail := max(float32(0), splitAxisDim(c.containerSize, p.vertical)-float32(len(p.panes)-1)*splitDividerSize)
			total = min(total, avail)
		}
		neighborClosed := c.isCollapsed(neighbor)
		lo, hi := splitPairBounds(primary, neighbor, total, neighborClosed, reopenFixed)
		if lo > hi {
			return
		}
		target := clampSliderValue(c.effectiveValue(primary), lo, hi)
		weightPerPx := c.sampleWeightPerPx(cx, p, primaryIdx, neighborIdx, startPx, startVal)
		flexCount := countFlexPanes(p)
		c.setCollapse(cx, primary, false)
		next := c.computeNextPairValues(p, primary, neighbor, startPx, startVal, target, lo, hi, weightPerPx, flexCount, reopenFixed, total, false)
		c.reportPaneValue(cx, primary, flexCount, startVal[0], next[0])
		if !reopenFixed || !neighborClosed {
			c.reportPaneValue(cx, neighbor, flexCount, startVal[1], next[1])
		}
		if next != startVal {
			c.emitPairResizeEnd(cx, p, primary.key, neighbor.key, next)
		}
	}
}

func (c *splitComp) handleDividerKeyDown(
	cx *core.Cx,
	ev core.KeyEvent,
	primaryKey, neighborKey string,
	reverse bool,
) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	p := c.props.Peek()
	primaryIdx, neighborIdx, ok := resolveActivePair(&p, primaryKey, neighborKey)
	if !ok {
		return false
	}
	primary := &p.panes[primaryIdx]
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
		if ev.Key == core.KeyEnter && ev.Repeat {
			return true
		}
		if closed {
			c.reopenCollapsedPrimary(cx, &p, primaryIdx, neighborIdx)
			return true
		}
		c.setCollapse(cx, primary, true)
		return true
	}
	if closed {
		return false
	}
	switch ev.Key {
	case less:
		c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(cur, _, _ float32) float32 { return cur - splitKeyStep }, false)
		return true
	case more:
		c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(cur, _, _ float32) float32 { return cur + splitKeyStep }, false)
		return true
	case core.KeyHome:
		c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(_, lo, _ float32) float32 { return lo }, false)
		return true
	case core.KeyEnd:
		c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(_, _, hi float32) float32 { return hi }, false)
		return true
	default:
		return false
	}
}

func (c *splitComp) buildPaneElement(cx *core.Cx, pane *paneProps, value float32, closed, vertical bool, growScale float64) core.Element {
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
	if pane.id != "" && child != nil {
		child = core.WithScopeID(pane.id, child)
	}

	paneKey := pane.key
	d := core.Div(child).Ref(c.paneRef(cx, paneKey)).Style(sb.Build()).
		OnSizeChange(func(_ *core.Cx, sz core.Size) {
			if !isFiniteFloat32(sz.Width) || !isFiniteFloat32(sz.Height) {
				return
			}
			m := c.panes[paneKey]
			if m.hasObserved && m.observedSize == sz {
				return
			}
			m.observedSize = sz
			m.hasObserved = true
			c.panes[paneKey] = m
			c.bump()
		})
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
	dividerKey string,
	siblingIDs map[string]struct{},
	leadingPane, primary, neighbor *paneProps,
	primaryIdx, neighborIdx int,
	reversed bool,
) core.Element {
	dir := cx.LayoutDirection()
	effReverse := reversed != (!p.vertical && dir == core.LayoutDirectionRightToLeft)
	primaryKey, neighborKey := primary.key, neighbor.key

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
	if c.drag.session.active && c.drag.dividerKey == dividerKey {
		divSB.Background(core.ColorSelection)
	} else if !p.disabled {
		divSB.HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) })
	}
	divSB.FocusRing(core.FocusRingAuto)

	line := core.IgnorePointer(core.Div().Style(lineSB.Build()))
	d := core.Div(line).Disabled(p.disabled).Focusable(!p.disabled).Style(divSB.Build())
	// Align divider external ID with the leading pane unless a sibling pane already owns it.
	if leadingPane.id != "" {
		candID := leadingPane.id + "-divider"
		if _, clash := siblingIDs[candID]; !clash {
			d.ID(candID)
		}
	}
	if !p.disabled {
		d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			return c.handleDividerPointer(ecx, ev, dividerKey, primaryKey, neighborKey, effReverse)
		})
		d.OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool {
			return c.handleDividerKeyDown(ecx, ev, primaryKey, neighborKey, effReverse)
		})
	}

	sem := core.NewSemantics().Role(core.RoleSeparator).Orientation(semOrient)
	if primary.label != "" {
		sem.Label(readStrings(cx).resizePane(primary.label))
	}
	c.applyDividerSemanticValueAndRange(sem, p, primary, neighbor, primaryIdx, neighborIdx)
	if !p.disabled {
		c.wireDividerSemantics(sem, primaryKey, neighborKey)
	}
	return core.Keyed(dividerKey, core.WithSemantics(sem.Build(), d))
}

func (c *splitComp) applyDividerSemanticValueAndRange(
	sem *core.SemanticsBuilder,
	p *splitViewProps,
	primary, neighbor *paneProps,
	primaryIdx, neighborIdx int,
) {
	pm := c.panes[primary.key]
	closed := c.isCollapsed(primary)
	if closed {
		sem.Value("0")
	} else if pm.hasObserved {
		sem.Value(formatFloat32(splitAxisDim(pm.observedSize, p.vertical)))
	}
	nm := c.panes[neighbor.key]
	if !pm.hasObserved || !nm.hasObserved {
		return
	}
	total := splitAxisDim(pm.observedSize, p.vertical) + splitAxisDim(nm.observedSize, p.vertical)
	if closed && primary.kind == paneKindFixed && neighbor.kind == paneKindFixed {
		total = c.collapsedFixedPairBudget(p, primaryIdx, neighborIdx, total)
	} else if c.hasContainerSize && len(p.panes) >= 2 {
		avail := max(float32(0), splitAxisDim(c.containerSize, p.vertical)-float32(len(p.panes)-1)*splitDividerSize)
		total = min(total, avail)
	}
	reopenFixed := closed && primary.kind == paneKindFixed && neighbor.kind == paneKindFixed
	lo, hi := splitPairBounds(primary, neighbor, total, c.isCollapsed(neighbor), reopenFixed)
	if lo > hi {
		return
	}
	if primary.collapsible {
		sem.Range(0, float64(hi))
		return
	}
	sem.Range(float64(lo), float64(hi))
}

func (c *splitComp) wireDividerSemantics(sem *core.SemanticsBuilder, primaryKey, neighborKey string) {
	sem.OnIncrement(func(ecx *core.Cx) {
		curP := c.props.Peek()
		primaryIdx, neighborIdx, ok := resolveActivePair(&curP, primaryKey, neighborKey)
		if !ok {
			return
		}
		if c.isCollapsed(&curP.panes[primaryIdx]) {
			c.reopenCollapsedPrimary(ecx, &curP, primaryIdx, neighborIdx)
			return
		}
		c.adjustDiscreteTarget(ecx, primaryKey, neighborKey, func(cur, _, _ float32) float32 { return cur + splitKeyStep }, false)
	})
	sem.OnDecrement(func(ecx *core.Cx) {
		c.adjustDiscreteTarget(ecx, primaryKey, neighborKey, func(cur, _, _ float32) float32 { return cur - splitKeyStep }, false)
	})
	sem.OnSetValue(func(ecx *core.Cx, raw string) {
		if target, ok := parseSemanticFloat32(raw); ok {
			c.adjustDiscreteTarget(ecx, primaryKey, neighborKey, func(_, _, _ float32) float32 { return target }, true)
		}
	})
}

func (c *splitComp) computeGrowScale(p *splitViewProps, vals []float32) float64 {
	minW := float32(math.MaxFloat32)
	totalW := 0.0
	for i := range p.panes {
		if p.panes[i].kind != paneKindFixed && vals[i] > 0 {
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
	siblingIDs := make(map[string]struct{}, len(p.panes))
	flexCount := 0
	for i := range p.panes {
		pane := &p.panes[i]
		vals[i] = c.effectiveValue(pane)
		closed[i] = c.isCollapsed(pane)
		if pane.id != "" {
			siblingIDs[pane.id] = struct{}{}
		}
		if pane.kind != paneKindFixed {
			flexCount++
		}
	}
	growScale := c.computeGrowScale(&p, vals)

	children := make([]core.Element, 0, max(0, len(p.panes)*2-1))
	flexSeen := 0
	for i := range p.panes {
		pane := &p.panes[i]
		if pane.kind != paneKindFixed {
			flexSeen++
		}
		children = append(children, c.buildPaneElement(cx, pane, vals[i], closed[i], p.vertical, growScale))
		if i+1 < len(p.panes) {
			right := &p.panes[i+1]
			primary, neighbor := pane, right
			primaryIdx, neighborIdx := i, i+1
			reversed := splitTrailingPrimary(pane, right, flexSeen, flexCount)
			if reversed {
				primary, neighbor = right, pane
				primaryIdx, neighborIdx = i+1, i
			}
			children = append(children, c.buildDivider(cx, &p, p.dividerKeys[i], siblingIDs, pane, primary, neighbor, primaryIdx, neighborIdx, reversed))
		}
	}

	rootSB := core.NewStyle().AlignItems(core.Stretch).OverflowHidden()
	innerSB := core.NewStyle().AlignItems(core.Stretch).Grow(1).Shrink(1).
		MinWidth(0).MinHeight(0).WidthFull().HeightFull()
	if p.vertical {
		rootSB.Column()
		innerSB.Column()
	} else {
		rootSB.Row()
		innerSB.Row()
	}
	inner := core.Div(children...).Style(innerSB.Build()).OnSizeChange(func(_ *core.Cx, sz core.Size) {
		if !isFiniteFloat32(sz.Width) || !isFiniteFloat32(sz.Height) {
			return
		}
		if c.hasContainerSize && c.containerSize == sz {
			return
		}
		c.containerSize = sz
		c.hasContainerSize = true
		c.bump()
	})
	root := core.Div(inner)
	return applyRootVisual(root, rootSB.Build(), p.common)
}

// Element freezes the SplitView builder into an immutable core.Element.
func (e *SplitViewElement) Element() core.Element {
	if e == nil {
		return nil
	}
	panes := make([]paneProps, len(e.panes))
	used := make(map[string]struct{}, max(0, len(e.panes)*2-1))
	isDup := make([]bool, len(e.panes))
	for i := range e.panes {
		panes[i] = e.panes[i]
		if _, exists := used[panes[i].key]; exists {
			isDup[i] = true
			continue
		}
		used[panes[i].key] = struct{}{}
	}
	seen := make(map[string]int)
	for i := range panes {
		if isDup[i] {
			panes[i].key = disambiguateKeyUnique(panes[i].key, used, seen)
		}
	}
	// Derive divider keys after all user pane keys are reserved so dividers never collide with or displace them.
	dividerKeys := make([]string, max(0, len(panes)-1))
	for i := range dividerKeys {
		dividerKeys[i] = disambiguateKeyUnique(panes[i].key+"\x00"+panes[i+1].key, used, seen)
	}
	p := splitViewProps{
		common:      e.common.freeze(),
		panes:       panes,
		dividerKeys: dividerKeys,
		vertical:    e.vertical,
		disabled:    e.disabled,
	}
	el := core.MountWith(p, newSplitComp)
	return applyShellIdentity(el, p.common.ident)
}
