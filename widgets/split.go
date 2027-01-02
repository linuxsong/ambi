package widgets

import (
	"encoding/binary"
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

type splitOperationResult uint8

const (
	splitRejected splitOperationResult = iota
	splitUnchanged
	splitChanged
)

type splitDragMode uint8

const (
	splitDragExchange splitDragMode = iota
	splitDragReopen
)

type splitCollapseCommit uint8

const (
	splitCollapseOpen splitCollapseCommit = iota
	splitCollapseClosing
	splitCollapseClosed
	splitCollapseOpening
)

func (s splitCollapseCommit) gestureClosed() bool {
	return s == splitCollapseClosing || s == splitCollapseClosed
}

func (s splitCollapseCommit) committedClosed() bool {
	return s == splitCollapseClosed || s == splitCollapseOpening
}

func nextSplitCollapseCommit(current splitCollapseCommit, closed bool) splitCollapseCommit {
	if closed {
		if current.committedClosed() {
			return splitCollapseClosed
		}
		return splitCollapseClosing
	}
	if current.committedClosed() {
		return splitCollapseOpening
	}
	return splitCollapseOpen
}

type splitPairSnapshot struct {
	panes         [2]paneProps
	collapsed     [2]bool
	startPx       [2]float32
	startVal      [2]float32
	initialVal    [2]float32
	weightPerPx   float64
	flexCount     int
	budget        float32
	budgetKnown   bool
	otherPositive bool
}

type splitDragOrigin struct {
	dividerKey  string
	primaryKey  string
	neighborKey string
	vertical    bool
	reverse     bool
	mode        splitDragMode
	startPos    float32
	pair        splitPairSnapshot
}

type splitDragShape struct {
	vertical    bool
	reverse     bool
	flexCount   int
	budget      float32
	budgetKnown bool
	declaration string
}

type splitDragProgress struct {
	lastVal  [2]float32
	collapse splitCollapseCommit
}

type splitDragEnds struct {
	callbacks [2]func(*core.Cx, float32)
}

type splitDragState struct {
	session  pointerDragSession
	origin   splitDragOrigin
	shape    splitDragShape
	progress splitDragProgress
	ends     splitDragEnds
}

type splitComp struct {
	props            core.ReadSource[splitViewProps]
	version          *core.State[uint64]
	panes            map[string]splitPaneMemory
	paneRefs         map[string]*core.Ref
	drag             splitDragState
	containerSize    core.Size
	hasContainerSize bool
	pendingZero      string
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
		p := c.props.Get(cx)
		c.syncInitialPaneMemory(p.panes)
		c.abortDragIfInvalid(cx, &p)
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
			if c.pendingZero == pane.key {
				c.pendingZero = ""
			}
			c.panes[pane.key] = splitPaneMemory{
				initialized:      true,
				initialKind:      pane.kind,
				initialValue:     pane.value,
				kind:             pane.kind,
				value:            pane.value,
				hasValue:         pane.onResize == nil,
				observedSize:     m.observedSize,
				hasObserved:      m.hasObserved,
				savedCollapse:    pane.collapsed,
				hasSavedCollapse: pane.collapsible && pane.onCollapse == nil,
			}
		}
	}
	if c.pendingZero != "" {
		hasPositive := false
		for i := range panes {
			pane := &panes[i]
			if pane.kind != paneKindFixed && pane.key != c.pendingZero && c.effectiveValue(pane) > 0 {
				hasPositive = true
				break
			}
		}
		if hasPositive {
			m := c.panes[c.pendingZero]
			m.value = 0
			m.hasValue = true
			c.panes[c.pendingZero] = m
		}
		c.pendingZero = ""
		if hasPositive {
			c.bump()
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

func splitExchangeBounds(snap splitPairSnapshot) (lo, hi float32) {
	primary, neighbor := &snap.panes[0], &snap.panes[1]
	total := snap.startPx[0] + snap.startPx[1]
	minOther, maxOther := neighbor.minSize, neighbor.maxPx()
	if snap.collapsed[1] {
		minOther, maxOther = 0, 0
	}
	return max(primary.minSize, total-maxOther), min(primary.maxPx(), total-minOther)
}

func splitReopenBounds(snap splitPairSnapshot) (lo, hi float32, ok bool) {
	if !snap.budgetKnown {
		return 0, 0, false
	}
	primary, neighbor := &snap.panes[0], &snap.panes[1]
	minOther := neighbor.minSize
	if snap.collapsed[1] {
		minOther = 0
	}
	lo = primary.minSize
	hi = min(primary.maxPx(), snap.budget-minOther)
	return lo, hi, lo <= hi
}

func (c *splitComp) pairAvailableBudget(p *splitViewProps, primaryIdx, neighborIdx int) (float32, bool) {
	available, known := c.splitContentBudget(p)
	if !known {
		return 0, false
	}
	for i := range p.panes {
		if i == primaryIdx || i == neighborIdx {
			continue
		}
		pane := &p.panes[i]
		if c.isCollapsed(pane) {
			continue
		}
		if pane.kind == paneKindFixed {
			available -= float64(clampSliderValue(c.effectiveValue(pane), pane.minSize, pane.maxPx()))
		} else {
			available -= float64(pane.minSize)
		}
	}
	return float32(available), true
}

func (c *splitComp) splitContentBudget(p *splitViewProps) (float64, bool) {
	if !c.hasContainerSize || len(p.panes) < 2 {
		return 0, false
	}
	return max(0, float64(splitAxisDim(c.containerSize, p.vertical))-float64(len(p.panes)-1)*float64(splitDividerSize)), true
}

func (c *splitComp) initialPaneValue(pane *paneProps) float32 {
	if m := c.panes[pane.key]; m.initialized {
		return m.initialValue
	}
	return pane.value
}

func (c *splitComp) pairSnapshot(
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	startPx [2]float32,
	weightPerPx float64,
) splitPairSnapshot {
	primary, neighbor := &p.panes[primaryIdx], &p.panes[neighborIdx]
	if available, known := c.splitContentBudget(p); known {
		availablePx := float32(available)
		if startPx[0]+startPx[1] > availablePx {
			startPx[0] = min(startPx[0], availablePx)
			startPx[1] = max(0, availablePx-startPx[0])
		}
	}
	budget, budgetKnown := c.pairAvailableBudget(p, primaryIdx, neighborIdx)
	return splitPairSnapshot{
		panes:         [2]paneProps{*primary, *neighbor},
		collapsed:     [2]bool{c.isCollapsed(primary), c.isCollapsed(neighbor)},
		startPx:       startPx,
		startVal:      [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)},
		initialVal:    [2]float32{c.initialPaneValue(primary), c.initialPaneValue(neighbor)},
		weightPerPx:   weightPerPx,
		flexCount:     countFlexPanes(p),
		budget:        budget,
		budgetKnown:   budgetKnown,
		otherPositive: c.otherPositiveWeight(p, primary.key, neighbor.key),
	}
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

func protectSplitPositiveWeight(snap splitPairSnapshot, next [2]float32) [2]float32 {
	if snap.otherPositive {
		return next
	}
	for i := range 2 {
		if snap.panes[i].kind != paneKindFixed && next[i] > 0 {
			return next
		}
	}
	for i := range 2 {
		if snap.panes[i].kind != paneKindFixed && snap.startVal[i] > 0 {
			next[i] = snap.startVal[i]
			return next
		}
	}
	return next
}

func solveExchange(snap splitPairSnapshot, targetPx float32) ([2]float32, splitOperationResult) {
	lo, hi := splitExchangeBounds(snap)
	if lo > hi {
		return snap.startVal, splitRejected
	}
	primaryPx := clampSliderValue(targetPx, lo, hi)
	if primaryPx == snap.startPx[0] {
		return snap.startVal, splitUnchanged
	}
	pairPx := [2]float32{primaryPx, snap.startPx[0] + snap.startPx[1] - primaryPx}
	next := snap.startVal
	for i := range 2 {
		pane := &snap.panes[i]
		if !shouldReportPane(pane, snap.flexCount) {
			continue
		}
		if pane.kind == paneKindFixed {
			next[i] = pairPx[i]
		} else if snap.flexCount > 1 && snap.weightPerPx > 0 {
			next[i] = float32(min(math.MaxFloat32, float64(pairPx[i])*snap.weightPerPx))
		}
	}
	next = protectSplitPositiveWeight(snap, next)
	if next == snap.startVal {
		return next, splitUnchanged
	}
	return next, splitChanged
}

func solveReopen(snap splitPairSnapshot, targetPx float32) ([2]float32, splitOperationResult) {
	lo, hi, ok := splitReopenBounds(snap)
	if !ok || snap.panes[0].kind != paneKindFixed {
		return snap.startVal, splitRejected
	}
	primaryPx := clampSliderValue(targetPx, lo, hi)
	next := snap.startVal
	next[0] = primaryPx
	neighbor := &snap.panes[1]
	if neighbor.kind == paneKindFixed && !snap.collapsed[1] {
		neighborStart := clampSliderValue(snap.startVal[1], neighbor.minSize, neighbor.maxPx())
		next[1] = min(neighborStart, snap.budget-primaryPx)
	}
	if next == snap.startVal {
		return next, splitUnchanged
	}
	return next, splitChanged
}

func solveReset(snap splitPairSnapshot) ([2]float32, splitOperationResult) {
	primary, neighbor := &snap.panes[0], &snap.panes[1]
	next := snap.startVal
	switch {
	case primary.kind == paneKindFixed && neighbor.kind == paneKindFixed:
		if !snap.budgetKnown || snap.budget < primary.minSize+neighbor.minSize {
			return snap.startVal, splitRejected
		}
		primaryTarget := clampSliderValue(snap.initialVal[0], primary.minSize, primary.maxPx())
		neighborTarget := clampSliderValue(snap.initialVal[1], neighbor.minSize, neighbor.maxPx())
		next[0] = min(primaryTarget, snap.budget-neighbor.minSize)
		next[1] = min(neighborTarget, snap.budget-next[0])
	case primary.kind == paneKindFixed && neighbor.kind != paneKindFixed:
		if !snap.budgetKnown || snap.budget < primary.minSize+neighbor.minSize {
			return snap.startVal, splitRejected
		}
		next[0] = min(
			clampSliderValue(snap.initialVal[0], primary.minSize, primary.maxPx()),
			snap.budget-neighbor.minSize,
		)
		if snap.flexCount > 1 {
			next[1] = snap.initialVal[1]
		}
	case primary.kind != paneKindFixed && neighbor.kind != paneKindFixed:
		next = snap.initialVal
		next = protectSplitPositiveWeight(snap, next)
	default:
		return snap.startVal, splitRejected
	}
	if next == snap.startVal {
		return next, splitUnchanged
	}
	return next, splitChanged
}

func shouldDelaySplitZero(snap splitPairSnapshot, next [2]float32, index int) bool {
	other := 1 - index
	return snap.panes[index].kind != paneKindFixed && snap.panes[index].onResize == nil &&
		snap.startVal[index] > 0 && next[index] == 0 &&
		snap.panes[other].kind != paneKindFixed && snap.startVal[other] == 0 && next[other] > 0 &&
		snap.panes[other].onResize != nil && !snap.otherPositive
}

func (c *splitComp) reportPaneValue(
	cx *core.Cx,
	pane *paneProps,
	flexCount int,
	prevVal, nextVal float32,
	deferZero bool,
) bool {
	if !shouldReportPane(pane, flexCount) || nextVal == prevVal {
		return false
	}
	if deferZero {
		c.pendingZero = pane.key
		return false
	}
	if c.pendingZero == pane.key && nextVal != 0 {
		c.pendingZero = ""
	}
	if pane.onResize != nil {
		pane.onResize(cx, nextVal)
		return false
	}
	m := c.panes[pane.key]
	m.value = nextVal
	m.hasValue = true
	c.panes[pane.key] = m
	return true
}

func (c *splitComp) setCollapse(cx *core.Cx, pane *paneProps, collapsed bool) bool {
	if !pane.collapsible {
		return false
	}
	if pane.onCollapse != nil {
		pane.onCollapse(cx, collapsed)
		return false
	}
	m := c.panes[pane.key]
	if m.hasSavedCollapse && m.savedCollapse == collapsed {
		return false
	}
	m.savedCollapse = collapsed
	m.hasSavedCollapse = true
	c.panes[pane.key] = m
	return true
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

func (c *splitComp) commitSolvedPair(
	cx *core.Cx,
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	snap splitPairSnapshot,
	next [2]float32,
	result splitOperationResult,
	openNeighbor bool,
) {
	if result == splitRejected {
		return
	}
	primary, neighbor := &p.panes[primaryIdx], &p.panes[neighborIdx]
	dirty := false
	if c.isCollapsed(primary) {
		dirty = c.setCollapse(cx, primary, false)
	}
	if openNeighbor && c.isCollapsed(neighbor) {
		dirty = c.setCollapse(cx, neighbor, false) || dirty
	}
	dirty = c.reportPaneValue(cx, primary, snap.flexCount, snap.startVal[0], next[0], shouldDelaySplitZero(snap, next, 0)) || dirty
	dirty = c.reportPaneValue(cx, neighbor, snap.flexCount, snap.startVal[1], next[1], shouldDelaySplitZero(snap, next, 1)) || dirty
	if dirty {
		c.bump()
	}
	if result == splitChanged {
		c.emitPairResizeEnd(cx, p, primary.key, neighbor.key, next)
	}
}

func (c *splitComp) resetPair(cx *core.Cx, p *splitViewProps, primaryIdx, neighborIdx int) {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return
	}
	snap := c.pairSnapshot(p, primaryIdx, neighborIdx, startPx, 0)
	next, result := solveReset(snap)
	c.commitSolvedPair(cx, p, primaryIdx, neighborIdx, snap, next, result, true)
}

func (c *splitComp) applyAdjustment(
	cx *core.Cx,
	p *splitViewProps,
	primaryIdx, neighborIdx int,
	snap splitPairSnapshot,
	lastVal [2]float32,
	mode splitDragMode,
	collapse splitCollapseCommit,
	targetPx float32,
	allowSnapCollapse bool,
	emitEnd bool,
) ([2]float32, splitCollapseCommit, splitOperationResult) {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	nextCollapse := collapse
	if allowSnapCollapse && primary.collapsible {
		threshold := primary.minSize / 2
		switch {
		case !collapse.gestureClosed() && targetPx < threshold:
			nextCollapse = nextSplitCollapseCommit(collapse, true)
		case collapse.gestureClosed() && targetPx > threshold:
			nextCollapse = nextSplitCollapseCommit(collapse, false)
		}
	}
	if nextCollapse.gestureClosed() {
		if nextCollapse == collapse {
			return lastVal, collapse, splitUnchanged
		}
		dirty := c.reportPaneValue(cx, primary, snap.flexCount, lastVal[0], snap.startVal[0], false)
		dirty = c.reportPaneValue(cx, neighbor, snap.flexCount, lastVal[1], snap.startVal[1], false) || dirty
		dirty = c.setCollapse(cx, primary, true) || dirty
		if dirty {
			c.bump()
		}
		if emitEnd {
			c.emitPairResizeEnd(cx, p, primary.key, neighbor.key, snap.startVal)
		}
		return snap.startVal, nextCollapse, splitChanged
	}
	if collapse.gestureClosed() && nextCollapse == collapse {
		return lastVal, collapse, splitUnchanged
	}
	var next [2]float32
	var result splitOperationResult
	if mode == splitDragReopen {
		next, result = solveReopen(snap, targetPx)
	} else {
		next, result = solveExchange(snap, targetPx)
	}
	if result == splitRejected {
		return lastVal, collapse, result
	}
	dirty := false
	if collapse.gestureClosed() {
		dirty = c.setCollapse(cx, primary, false)
	}
	for i, pane := range []*paneProps{primary, neighbor} {
		dirty = c.reportPaneValue(cx, pane, snap.flexCount, lastVal[i], next[i], shouldDelaySplitZero(snap, next, i)) || dirty
	}
	if dirty {
		c.bump()
	}
	if emitEnd && result == splitChanged {
		c.emitPairResizeEnd(cx, p, primary.key, neighbor.key, next)
	}
	return next, nextCollapse, result
}

func (c *splitComp) abortDragIfInvalid(cx *core.Cx, p *splitViewProps) {
	if !c.drag.session.active {
		return
	}
	if p.disabled || !c.dragPairStillValid(p) {
		c.finishDrag(cx)
	} else if primaryIdx, _, ok := findPanePair(p, c.drag.origin.primaryKey, c.drag.origin.neighborKey); ok {
		c.syncPrimaryCommittedCollapsed(&p.panes[primaryIdx])
	}
}

func (c *splitComp) finishDrag(cx *core.Cx) {
	if !c.drag.session.active {
		return
	}
	ends := c.drag.ends.callbacks
	lastVal := c.drag.progress.lastVal
	c.drag.session.release(cx)
	session := c.drag.session
	c.drag = splitDragState{session: session}
	c.bump()
	for i := range 2 {
		if ends[i] != nil {
			ends[i](cx, lastVal[i])
		}
	}
}

func (c *splitComp) currentDragShape(p *splitViewProps, primaryIdx, neighborIdx int) splitDragShape {
	budget, budgetKnown := c.pairAvailableBudget(p, primaryIdx, neighborIdx)
	shape := splitDragShape{
		vertical:    p.vertical,
		reverse:     c.drag.origin.reverse,
		flexCount:   countFlexPanes(p),
		budget:      budget,
		budgetKnown: budgetKnown,
	}
	declaration := make([]byte, 0, len(p.panes)*48)
	for i := range p.panes {
		pane := &p.panes[i]
		value, collapsed := pane.value, c.isCollapsed(pane)
		if i == primaryIdx || i == neighborIdx {
			value = 0
		}
		if i == primaryIdx {
			collapsed = false
		}
		var flags byte
		if pane.hasMaxSize {
			flags |= 1
		}
		if pane.collapsible {
			flags |= 2
		}
		if collapsed {
			flags |= 4
		}
		declaration = binary.LittleEndian.AppendUint32(declaration, uint32(len(pane.key)))
		declaration = append(declaration, pane.key...)
		declaration = append(declaration, byte(pane.kind))
		declaration = binary.LittleEndian.AppendUint32(declaration, math.Float32bits(pane.minSize))
		declaration = binary.LittleEndian.AppendUint32(declaration, math.Float32bits(pane.maxSize))
		declaration = binary.LittleEndian.AppendUint32(declaration, math.Float32bits(value))
		declaration = append(declaration, flags)
	}
	shape.declaration = string(declaration)
	return shape
}

func (c *splitComp) dragPairShapeMatches(p *splitViewProps, primaryIdx, neighborIdx int) bool {
	diff := primaryIdx - neighborIdx
	if diff != 1 && diff != -1 {
		return false
	}
	current := c.currentDragShape(p, primaryIdx, neighborIdx)
	expected := c.drag.shape
	if current != expected {
		return false
	}
	curPrimaryCollapsed := c.isCollapsed(&p.panes[primaryIdx])
	if curPrimaryCollapsed != c.drag.progress.collapse.committedClosed() &&
		curPrimaryCollapsed != c.drag.progress.collapse.gestureClosed() {
		return false
	}
	curFlexCount := countFlexPanes(p)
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
	progress := &c.drag.progress
	if curPrimaryCollapsed == progress.collapse.gestureClosed() &&
		curPrimaryCollapsed != progress.collapse.committedClosed() {
		if curPrimaryCollapsed {
			progress.collapse = splitCollapseClosed
		} else {
			progress.collapse = splitCollapseOpen
		}
	}
}

func (c *splitComp) dragPairStillValid(p *splitViewProps) bool {
	primaryIdx, neighborIdx, ok := findPanePair(p, c.drag.origin.primaryKey, c.drag.origin.neighborKey)
	if !ok || !c.dragPairShapeMatches(p, primaryIdx, neighborIdx) {
		return false
	}
	divIdx := min(primaryIdx, neighborIdx)
	return divIdx < len(p.dividerKeys) && p.dividerKeys[divIdx] == c.drag.origin.dividerKey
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
		if dividerKey != c.drag.origin.dividerKey || reverse != c.drag.origin.reverse || !c.dragPairShapeMatches(&p, primaryIdx, neighborIdx) {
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
	var ends [2]func(*core.Cx, float32)
	for i := range 2 {
		if shouldReportPane(pair[i], flexCount) {
			ends[i] = pair[i].onResizeEnd
		}
	}
	startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
	collapsed := c.isCollapsed(primary)
	mode := splitDragExchange
	collapse := splitCollapseOpen
	if collapsed {
		mode = splitDragReopen
		collapse = splitCollapseClosed
	}
	weightPerPx := c.sampleWeightPerPx(cx, p, primaryIdx, neighborIdx, startPx, startVal)
	c.drag.origin = splitDragOrigin{
		dividerKey:  dividerKey,
		primaryKey:  primary.key,
		neighborKey: neighbor.key,
		vertical:    p.vertical,
		reverse:     reverse,
		mode:        mode,
		startPos:    splitAxisVal(ev.Position, p.vertical),
		pair:        c.pairSnapshot(p, primaryIdx, neighborIdx, startPx, weightPerPx),
	}
	c.drag.progress = splitDragProgress{lastVal: startVal, collapse: collapse}
	c.drag.ends.callbacks = ends
	c.drag.shape = c.currentDragShape(p, primaryIdx, neighborIdx)
	c.bump()
	return true
}

func (c *splitComp) handlePointerMove(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.session.matchesPointer(ev) {
		return false
	}
	primaryIdx, neighborIdx, ok := resolveActivePair(p, c.drag.origin.primaryKey, c.drag.origin.neighborKey)
	if !ok || !c.dragPairShapeMatches(p, primaryIdx, neighborIdx) {
		c.finishDrag(cx)
		return true
	}
	c.syncPrimaryCommittedCollapsed(&p.panes[primaryIdx])
	delta := splitAxisVal(ev.Position, c.drag.origin.vertical) - c.drag.origin.startPos
	if c.drag.origin.reverse {
		delta = -delta
	}
	c.drag.progress.lastVal, c.drag.progress.collapse, _ = c.applyAdjustment(
		cx, p,
		primaryIdx, neighborIdx,
		c.drag.origin.pair, c.drag.progress.lastVal,
		c.drag.origin.mode, c.drag.progress.collapse,
		c.drag.origin.pair.startPx[0]+delta,
		true, false,
	)
	return true
}

func (c *splitComp) handlePointerUp(cx *core.Cx, ev core.PointerEvent, p *splitViewProps) bool {
	if !c.drag.session.matchesPointer(ev) || ev.Button != core.PointerButtonPrimary {
		return false
	}
	primaryIdx, neighborIdx, ok := resolveActivePair(p, c.drag.origin.primaryKey, c.drag.origin.neighborKey)
	if !ok {
		c.finishDrag(cx)
		return true
	}
	delta := splitAxisVal(ev.Position, c.drag.origin.vertical) - c.drag.origin.startPos
	if c.drag.origin.reverse {
		delta = -delta
	}
	last, collapse, _ := c.applyAdjustment(
		cx, p,
		primaryIdx, neighborIdx,
		c.drag.origin.pair, c.drag.progress.lastVal,
		c.drag.origin.mode, c.drag.progress.collapse,
		c.drag.origin.pair.startPx[0]+delta,
		true, false,
	)
	c.drag.progress.lastVal = last
	c.drag.progress.collapse = collapse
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
) splitOperationResult {
	p := c.props.Peek()
	primaryIdx, neighborIdx, ok := resolveActivePair(&p, primaryKey, neighborKey)
	if !ok {
		return splitRejected
	}
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	closed := c.isCollapsed(primary)
	if closed && !allowSnapCollapse {
		return splitUnchanged
	}
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return splitRejected
	}
	startVal := [2]float32{c.effectiveValue(primary), c.effectiveValue(neighbor)}
	wpp := c.sampleWeightPerPx(cx, &p, primaryIdx, neighborIdx, startPx, startVal)
	snap := c.pairSnapshot(&p, primaryIdx, neighborIdx, startPx, wpp)
	mode := splitDragExchange
	collapse := splitCollapseOpen
	lo, hi := splitExchangeBounds(snap)
	if closed {
		mode = splitDragReopen
		collapse = splitCollapseClosed
		lo, hi, ok = splitReopenBounds(snap)
		if !ok {
			return splitRejected
		}
	}
	_, _, result := c.applyAdjustment(
		cx, &p, primaryIdx, neighborIdx,
		snap, snap.startVal, mode, collapse,
		target(startPx[0], lo, hi), allowSnapCollapse, true,
	)
	if result == splitChanged {
		c.abortDragIfInvalid(cx, &p)
	}
	return result
}

func (c *splitComp) reopenCollapsedPrimary(cx *core.Cx, p *splitViewProps, primaryIdx, neighborIdx int) {
	primary := &p.panes[primaryIdx]
	neighbor := &p.panes[neighborIdx]
	startPx, ok := c.samplePairPx(cx, primary, neighbor, p.vertical)
	if !ok {
		return
	}
	snap := c.pairSnapshot(p, primaryIdx, neighborIdx, startPx, 0)
	next, result := solveReopen(snap, snap.startVal[0])
	c.commitSolvedPair(cx, p, primaryIdx, neighborIdx, snap, next, result, false)
	if result != splitRejected {
		c.abortDragIfInvalid(cx, p)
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
		if c.setCollapse(cx, primary, true) {
			c.bump()
			c.abortDragIfInvalid(cx, &p)
		}
		return true
	}
	if closed {
		return false
	}
	switch ev.Key {
	case less:
		return c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(cur, _, _ float32) float32 { return cur - splitKeyStep }, false) != splitRejected
	case more:
		return c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(cur, _, _ float32) float32 { return cur + splitKeyStep }, false) != splitRejected
	case core.KeyHome:
		return c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(_, lo, _ float32) float32 { return lo }, false) != splitRejected
	case core.KeyEnd:
		return c.adjustDiscreteTarget(cx, primaryKey, neighborKey, func(_, _, hi float32) float32 { return hi }, false) != splitRejected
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
	if c.drag.session.active && c.drag.origin.dividerKey == dividerKey {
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
	startPx := [2]float32{splitAxisDim(pm.observedSize, p.vertical), splitAxisDim(nm.observedSize, p.vertical)}
	snap := c.pairSnapshot(p, primaryIdx, neighborIdx, startPx, 0)
	lo, hi := splitExchangeBounds(snap)
	if closed {
		var feasible bool
		lo, hi, feasible = splitReopenBounds(snap)
		if !feasible {
			return
		}
	} else if lo > hi {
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
	sem.OnSetValue(func(ecx *core.Cx, raw string) bool {
		target, ok := parseSemanticFloat32(raw)
		if !ok {
			return false
		}
		res := c.adjustDiscreteTarget(ecx, primaryKey, neighborKey, func(_, _, _ float32) float32 { return target }, true)
		if res == splitRejected {
			return false
		}
		return res == splitChanged || res == splitUnchanged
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
	inner := core.Div(children...).Style(innerSB.Build()).OnSizeChange(func(obsCx *core.Cx, sz core.Size) {
		if !isFiniteFloat32(sz.Width) || !isFiniteFloat32(sz.Height) {
			return
		}
		if c.hasContainerSize && c.containerSize == sz {
			return
		}
		c.containerSize = sz
		c.hasContainerSize = true
		c.bump()
		if c.drag.session.active {
			curProps := c.props.Peek()
			c.abortDragIfInvalid(obsCx, &curProps)
		}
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
