package core

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"sync/atomic"
)

const (
	maxVirtualRowSubPool                       = 512
	maxTightBoxRoundsPerFrame                  = 4
	maxVirtualScrollNestDepth                  = 16
	maxVirtualScrollContainersPerPass          = 256
	maxVirtualScrollTotalStage2PerFrame        = 512
	postLayoutPlacedInlineCap                  = 8
	postLayoutScratchRetainCap                 = 64
	flowTagVirtualInt                   uint64 = 0x9b05688c2b3e6c1f
	flowTagVirtualKey                   uint64 = 0x1f83d9abfb41bd6b
	flowTagVirtualTemp                  uint64 = 0x5be0cd19137e2179
)

var (
	errVirtualScrollInvalidItemCount          = errors.New("core: VirtualScroll ItemCount must be >= 0")
	errVirtualScrollVariableItemCountExceeded = fmt.Errorf("core: VirtualScroll variable-extent ItemCount exceeds %d: %w", maxVariableExtentItems, ErrInvalidInput)
	errVirtualScrollInvalidExtentMode         = errors.New("core: VirtualScroll requires exactly one of positive finite ItemExtent or ItemExtentAt")
	errVirtualScrollNilBuildItem              = errors.New("core: VirtualScroll requires a non-nil BuildItem callback")
	errVirtualScrollInvalidAxis               = errors.New("core: VirtualScroll Axis must be ScrollAxisVertical or ScrollAxisHorizontal")
	errVirtualScrollRowBudgetExceeded         = errors.New("core: VirtualScroll visible row count exceeds maximum window budget")
	errVirtualScrollDuplicateItemKey          = errors.New("core: VirtualScroll ItemKey returned duplicate key within mounted window")
	errVirtualScrollNestBudgetExceeded        = errors.New("core: VirtualScroll nested or per-frame container budget exceeded")
	errPostLayoutRoundsExceeded               = errors.New("core: VirtualScroll post-layout fixed-point rounds exceeded")
)

// VirtualScrollSpec configures a single-axis tight-box virtual scroll container.
//
// Fixed-extent mode (positive finite ItemExtent and ItemExtentAt == nil) scales
// in O(1) up to math.MaxInt items within float32 coordinate precision bounds
// (2^24 px mantissa precision). Variable-extent mode (ItemExtent == 0 and
// ItemExtentAt != nil) enforces a hard cap of 1,000,000 items (3.94 MiB single
// index, <= 7.87 MiB single-container double-buffered rebuild peak).
//
// Overscan is clamped to [0, 64]. Invalid Axis values emit a deduplicated
// diagnostic and normalize to ScrollAxisVertical. Horizontal RTL containers
// follow CSSOM View negative scrollLeft semantics (Min.X <= Offset.X <= 0,
// Max.X == 0).
//
// When DataVersion == 0, variable extents are re-scanned only when parent
// reconciliation commits a new spec (steady scrolling and row-local reactive
// updates do not re-scan). When DataVersion != 0, variable extents re-scan only
// when DataVersion, ItemCount, or extent mode changes.
//
// When ItemKey == nil, row identities lazily use index keys; when ItemKey != nil,
// it is evaluated only for entering rows and duplicates fall back to temporary
// index identities with a deduplicated diagnostic. BuildItem must return at most
// one root element (multi-root returns fail with errMultiElementInSingleSlot;
// empty/nil normalizes to an empty Div).
type VirtualScrollSpec struct {
	Axis          ScrollAxis
	Controller    *ScrollController
	Chain         ScrollChainBehavior
	ScrollbarX    ScrollbarVisibility
	ScrollbarY    ScrollbarVisibility
	StickToBottom bool
	PinFocused    bool
	ItemCount     int
	ItemExtent    float32
	ItemExtentAt  func(index int) float32
	DataVersion   uint64
	Overscan      int
	ItemKey       func(index int) string
	BuildItem     func(vc *VirtualScrollContext, index int) Element
	OnScroll      func(cx *Cx, info ScrollInfo)
}

// VirtualScrollElement describes a single-axis virtual scroll container whose
// visible rows are reconciled after outer-box layout in Phase 3b.
type VirtualScrollElement struct {
	spec      VirtualScrollSpec
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey GlobalKey
	private   bool
	disabled  bool
	focusable bool
	onWheel   WheelHandler
}

func (*VirtualScrollElement) isElement() {}

func (v *VirtualScrollElement) isNilElem() bool { return v == nil }

// VirtualScroll constructs a single-axis tight-box virtual scroll container.
func VirtualScroll(spec VirtualScrollSpec) *VirtualScrollElement {
	return &VirtualScrollElement{spec: spec}
}

// Style appends immutable styles left-to-right onto v, skipping zero styles.
func (v *VirtualScrollElement) Style(styles ...Style) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	for _, st := range styles {
		v.style.appendStyle(st)
	}
	return v
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (v *VirtualScrollElement) Paint(b PaintBindings) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	if b.isEmpty() {
		v.paint = nil
		return v
	}
	cp := b
	v.paint = &cp
	return v
}

// Ref binds r to the reconciled NodeID of this virtual scroll container.
func (v *VirtualScrollElement) Ref(r *Ref) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.ref = r
	return v
}

// ID sets the explicit external node ID of this virtual scroll container.
func (v *VirtualScrollElement) ID(id string) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.id = id
	return v
}

// ScopeID establishes a descendant semantic path namespace on this virtual scroll container.
func (v *VirtualScrollElement) ScopeID(scope string) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.scopeID = scope
	return v
}

// Key sets the explicit reconciliation key of this virtual scroll container.
func (v *VirtualScrollElement) Key(key string) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.key = key
	v.hasKey = true
	return v
}

// GlobalKey sets the cross-parent migration key of this virtual scroll container.
func (v *VirtualScrollElement) GlobalKey(key GlobalKey) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.globalKey = key
	return v
}

// Private marks this virtual scroll container and its descendants as privacy-sensitive.
func (v *VirtualScrollElement) Private() *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.private = true
	return v
}

// Disabled sets whether this virtual scroll container and its descendants are explicitly disabled.
func (v *VirtualScrollElement) Disabled(disabled bool) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.disabled = disabled
	return v
}

// Focusable sets whether this virtual scroll container opts into keyboard focus.
func (v *VirtualScrollElement) Focusable(focusable bool) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.focusable = focusable
	return v
}

// OnWheel sets the wheel event handler for this virtual scroll container; passing nil clears it.
func (v *VirtualScrollElement) OnWheel(fn WheelHandler) *VirtualScrollElement {
	if v == nil {
		return nil
	}
	v.onWheel = fn
	return v
}

type ctxLiveness struct {
	live atomic.Bool
}

func checkTransientCtxAppSafe(app *App, op string) {
	if app == nil {
		return
	}
	app.checkUIThread(op)
	if gid := currentGoroutineID(); gid != 0 {
		if activeApp, ok := currentActiveUIApp(gid); ok && activeApp != app {
			panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
		}
	}
	checkNotDisposing(app, op)
}

// VirtualScrollContext is an immutable, single-invocation context passed to
// VirtualScrollSpec.BuildItem. It implements ReadContext and EnvironmentContext.
//
// Calls on either a live or expired context validate UI thread, cross-App
// isolation, and App disposal state first. On the owning App's UI thread after
// BuildItem returns, all methods become zero-value no-ops without panicking.
type VirtualScrollContext struct {
	app              *App
	cx               *Cx
	vc               *virtualScrollCold
	extents          *blockedExtentIndex
	viewport         Size
	scale            float32
	scrollOffset     Point
	readScrollOffset *bool
	liveness         *ctxLiveness
}

func (vc *VirtualScrollContext) live() bool {
	return vc != nil && vc.liveness != nil && vc.liveness.live.Load()
}

func (vc *VirtualScrollContext) guardLive(op string) bool {
	if vc == nil {
		return false
	}
	checkTransientCtxAppSafe(vc.app, op)
	return vc.live()
}

// Cx returns the transient row build context, or nil if vc is nil or expired.
func (vc *VirtualScrollContext) Cx() *Cx {
	if !vc.guardLive("VirtualScrollContext.Cx") {
		return nil
	}
	return vc.cx
}

// Viewport returns the container's inner padding-box viewport size in logical pixels.
func (vc *VirtualScrollContext) Viewport() Size {
	if !vc.guardLive("VirtualScrollContext.Viewport") {
		return Size{}
	}
	return vc.viewport
}

// Scale returns the active device pixel ratio for the container.
func (vc *VirtualScrollContext) Scale() float32 {
	if !vc.guardLive("VirtualScrollContext.Scale") {
		return 0
	}
	return vc.scale
}

// ScrollOffset returns the container's projected frame scroll offset in logical pixels.
func (vc *VirtualScrollContext) ScrollOffset() Point {
	if !vc.guardLive("VirtualScrollContext.ScrollOffset") {
		return Point{}
	}
	if vc.readScrollOffset != nil {
		*vc.readScrollOffset = true
	}
	return vc.scrollOffset
}

// ItemExtent returns the sanitized extent for item index and whether index is in range.
func (vc *VirtualScrollContext) ItemExtent(index int) (float32, bool) {
	if !vc.guardLive("VirtualScrollContext.ItemExtent") {
		return 0, false
	}
	if vc.extents != nil {
		if index < 0 || index >= vc.extents.len() {
			return 0, false
		}
		return vc.extents.itemExtent(index), true
	}
	if vc.vc != nil {
		if index < 0 || index >= vc.vc.itemCount {
			return 0, false
		}
		return sanitizeExtent(vc.vc.itemExtent), true
	}
	return 0, false
}

func (vc *VirtualScrollContext) recordRead(dep depNode) {
	if vc == nil || !vc.live() || vc.cx == nil {
		return
	}
	vc.cx.recordRead(dep)
}

func (vc *VirtualScrollContext) readEnvironment(keyID uint32) (any, bool) {
	if !vc.guardLive("VirtualScrollContext.readEnvironment") {
		return nil, false
	}
	if vc.cx == nil {
		return nil, false
	}
	return vc.cx.readEnvironment(keyID)
}

var (
	_ Element            = (*VirtualScrollElement)(nil)
	_ nilCheckable       = (*VirtualScrollElement)(nil)
	_ ReadContext        = (*VirtualScrollContext)(nil)
	_ EnvironmentContext = (*VirtualScrollContext)(nil)
)

type virtualExtentMode uint8

const (
	virtualExtentInvalid virtualExtentMode = iota
	virtualExtentFixed
	virtualExtentVariable
)

const (
	vRowNone uint8 = iota
	vRowInt
	vRowKey
	vRowTempIdx
)

type virtualRowBuildAction uint8

const (
	vBuildReuse virtualRowBuildAction = iota
	vBuildReconcileExisting
	vBuildRebuild
	vBuildNew
)

type virtualDiagSig struct {
	invalidCount              bool
	variableItemCountExceeded bool
	invalidExtent             bool
	nilBuildItem              bool
	invalidAxis               bool
	rowBudgetExceeded         bool
	duplicateItemKey          bool
	nestBudgetExceeded        bool
}

type virtualRowEntry struct {
	index             int
	rowKind           uint8
	hasLayoutBox      bool
	readScrollOffset  bool
	rowKey            string
	nodeID            NodeID
	rowSub            *nodeSubscriber
	lastLayoutW       float32
	lastLayoutH       float32
	lastPlacedX       float32
	lastPlacedY       float32
	builtScrollOffset Point
}

type pendingPostLayoutDiag struct {
	nodeID NodeID
	err    error
}

type pendingDiagSigUndoEntry struct {
	nodeID NodeID
	prev   virtualDiagSig
}

type pendingPostLayoutOnError struct {
	nodeID NodeID
	cb     pendingBoundaryError
}

type virtualScrollPlacedSnapshot struct {
	hostBounds   Rect
	hostHidden   bool
	viewport     Size
	rowCross     float32
	origin       Point
	padMainStart float32
	padMainEnd   float32
	layoutDir    LayoutDirection
	scale        float32
}

type virtualConfigValidation struct {
	mode        virtualExtentMode
	blockingErr error
	axisErr     error
}

type virtualWindowResult struct {
	hasWindow        bool
	sparse           bool
	winStart         int
	winEnd           int
	rawStart         int
	rawEnd           int
	indices          []int
	hasPinnedTarget  bool
	pinnedTargetIdx  int
	nextPinnedTarget int
	truncated        bool
}

type virtualDirtyFlags uint8

const (
	vsDirtyBuild       virtualDirtyFlags = 1 << iota // Layer 1: row build/reconcile, specDirty, truncated, rounds-exceeded, FIFO projection failure, reset, restored migration
	vsDirtyStyleLayout                               // Layer 2: row style/layout, post-layout bubble, nested VS scroll bubble, inherited style, placement, scroll, pin
)

type virtualScrollCold struct {
	itemCount         int
	itemExtent        float32
	itemExtentAt      func(int) float32
	dataVersion       uint64
	overscan          int
	itemKey           func(int) string
	buildItem         func(*VirtualScrollContext, int) Element
	pinFocused        bool
	rawAxisInvalid    bool
	extents           blockedExtentIndex
	extentsValid      bool
	syncedMode        virtualExtentMode
	syncedItemCount   int
	syncedDataVersion uint64
	mountedRows       []virtualRowEntry
	windowStart       int
	windowEnd         int
	pinnedTargetIdx   int
	pinnedFocusIdx    int
	specDirty         bool
	vsDirty           virtualDirtyFlags
	diagSig           virtualDiagSig
	freeRowSubs       []*nodeSubscriber
	inheritedCtx      inheritedStyleCtx
	hasInheritedCtx   bool
	pendingInhMask    inheritedDirtyMask
	placed            virtualScrollPlacedSnapshot
	hasPlacedWindow   bool
}

func (t *treeStore) markVirtualScrollDirty(n *RenderNode, extraFlags dirtyFlags, vsMask virtualDirtyFlags) {
	if t == nil || !isLiveNode(n) {
		return
	}
	if n.kind == kindVirtualScroll && vsMask != 0 {
		if vc := n.virtualCold(); vc != nil {
			vc.vsDirty |= vsMask
		}
	}
	t.markDirty(n, dirtyPostLayout|extraFlags)
}

func (t *treeStore) markVirtualRowSubDirty(n *RenderNode, dirty bool) {
	if t == nil || !isLiveNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		if vc := n.virtualCold(); vc != nil {
			vc.vsDirty |= vsDirtyBuild
		}
	}
	flag := subDirtyPostLayout
	if dirty {
		flag = dirtyPostLayout
	}
	t.markDirty(n, flag)
}

func clearVirtualScrollSelfDirty(t *treeStore, vsNode *RenderNode) {
	if vsNode == nil {
		return
	}
	vsNode.dirty &^= dirtyPostLayout
	vc := vsNode.virtualCold()
	if vc == nil {
		return
	}
	if vsNode.dirty&subDirtyPostLayout == 0 {
		vc.vsDirty = 0
		return
	}
	if t != nil && !virtualScrollMountedRowsHaveLocalWork(t, vc) {
		vc.vsDirty &^= vsDirtyBuild
	}
	if vc.vsDirty == 0 {
		vc.vsDirty = vsDirtyStyleLayout
	}
}

func clearVirtualScrollPostLayoutBits(n *RenderNode, clearFlags dirtyFlags) {
	if n == nil {
		return
	}
	n.dirty &^= clearFlags
	if n.kind == kindVirtualScroll && n.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
		if vc := n.virtualCold(); vc != nil {
			vc.vsDirty = 0
		}
	}
}

func newVirtualScrollCold() *virtualScrollCold {
	return &virtualScrollCold{
		pinnedTargetIdx: -1,
		pinnedFocusIdx:  -1,
	}
}

func normalizeVirtualScrollAxis(axis ScrollAxis) (ScrollAxis, bool) {
	switch axis {
	case ScrollAxisVertical:
		return ScrollAxisVertical, false
	case ScrollAxisHorizontal:
		return ScrollAxisHorizontal, false
	default:
		return ScrollAxisVertical, true
	}
}

func clampVirtualOverscan(overscan int) int {
	if overscan < 0 {
		return 0
	}
	if overscan > maxVirtualOverscan {
		return maxVirtualOverscan
	}
	return overscan
}

func (vc *virtualScrollCold) invalidatePlacedSnapshot() {
	if vc != nil {
		vc.hasPlacedWindow = false
	}
}

func (vc *virtualScrollCold) teardownOnDead(t *treeStore) {
	if vc == nil {
		return
	}
	trackAnim := t != nil && t.canRecordAnimState()
	var styleTx *styleFrameTx
	if t != nil {
		styleTx = t.styleTx
	}
	for i := range vc.mountedRows {
		if sub := vc.mountedRows[i].rowSub; sub != nil {
			sub.clearDeps()
			styleTx.clearVirtualRowAnim(sub)
			if trackAnim {
				t.anim.clearVirtualRowSub(sub)
			}
		}
	}
	clear(vc.mountedRows)
	vc.mountedRows = nil
	for i := range vc.freeRowSubs {
		if sub := vc.freeRowSubs[i]; sub != nil {
			sub.clearDeps()
			styleTx.clearVirtualRowAnim(sub)
			if trackAnim {
				t.anim.clearVirtualRowSub(sub)
			}
		}
	}
	clear(vc.freeRowSubs)
	vc.freeRowSubs = nil
	vc.extents.reset()
	vc.extentsValid = false
	vc.syncedMode = virtualExtentInvalid
	vc.syncedItemCount = 0
	vc.syncedDataVersion = 0
	vc.windowStart = 0
	vc.windowEnd = 0
	vc.itemExtentAt = nil
	vc.itemKey = nil
	vc.buildItem = nil
	vc.inheritedCtx = inheritedStyleCtx{}
	vc.hasInheritedCtx = false
	vc.pendingInhMask = 0
	vc.placed = virtualScrollPlacedSnapshot{}
	vc.hasPlacedWindow = false
	vc.pinnedTargetIdx = -1
	vc.pinnedFocusIdx = -1
	vc.specDirty = false
	vc.vsDirty = 0
	vc.diagSig = virtualDiagSig{}
}

func (vc *virtualScrollCold) findMountedRowByIndex(index int) int {
	if vc == nil || len(vc.mountedRows) == 0 {
		return -1
	}
	pos := sort.Search(len(vc.mountedRows), func(i int) bool {
		return vc.mountedRows[i].index >= index
	})
	if pos < len(vc.mountedRows) && vc.mountedRows[pos].index == index {
		return pos
	}
	return -1
}

func (vc *virtualScrollCold) hasMountedRow(index int) bool {
	return vc.findMountedRowByIndex(index) >= 0
}

func clearVirtualScrollPinnedTarget(n *RenderNode) {
	if n == nil {
		return
	}
	if vc := n.virtualCold(); vc != nil {
		vc.pinnedTargetIdx = -1
	}
}

func virtualRowFlowPath(kind uint8, idx int, key string) uint64 {
	switch kind {
	case vRowKey:
		// Hash key only so keyed rows keep localCandidateMatches identity across index shifts.
		return mixFlowKey(mixFlowTagged(0, flowTagVirtualKey, 1), key)
	case vRowTempIdx:
		return mixFlowTagged(0, flowTagVirtualTemp, uint64(idx))
	default:
		return mixFlowTagged(0, flowTagVirtualInt, uint64(idx))
	}
}

func clampFiniteFloat32(v float64) float32 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= math.MaxFloat32 {
		return math.MaxFloat32
	}
	return float32(v)
}

func computeVirtualScrollPlacedSnapshot(n *RenderNode, sc *scrollCold, scale float32) virtualScrollPlacedSnapshot {
	dir := n.effectiveLayoutDir()
	if n.flags&flagHidden != 0 || n.layoutID == invalidLayoutID {
		return virtualScrollPlacedSnapshot{
			hostBounds: n.bounds,
			hostHidden: true,
			layoutDir:  dir,
			scale:      scale,
		}
	}
	rs, _ := n.effectiveResolvedStyle()
	borderW := resolvedQuantizedBorderWidths(rs, dir, scale)
	pad := resolvedPadding(rs, dir)
	padBox := paddingBoxRect(n.bounds, borderW)
	isHoriz := sc != nil && sc.canScrollX && !sc.canScrollY
	rtlHoriz := isHoriz && dir == LayoutDirectionRightToLeft

	var padStart, padEnd, rowCross float32
	var origin Point
	switch {
	case !isHoriz:
		padStart = pad[0]
		padEnd = pad[2]
		rowCross = max(0, padBox.Width-pad[3]-pad[1])
		origin = Point{X: padBox.X + pad[3], Y: padBox.Y + pad[0]}
	case !rtlHoriz:
		padStart = pad[3]
		padEnd = pad[1]
		rowCross = max(0, padBox.Height-pad[0]-pad[2])
		origin = Point{X: padBox.X + pad[3], Y: padBox.Y + pad[0]}
	default:
		padStart = pad[1]
		padEnd = pad[3]
		rowCross = max(0, padBox.Height-pad[0]-pad[2])
		origin = Point{X: padBox.X + padBox.Width - pad[1], Y: padBox.Y + pad[0]}
	}
	return virtualScrollPlacedSnapshot{
		hostBounds:   n.bounds,
		hostHidden:   false,
		viewport:     Size{Width: padBox.Width, Height: padBox.Height},
		rowCross:     rowCross,
		origin:       origin,
		padMainStart: padStart,
		padMainEnd:   padEnd,
		layoutDir:    dir,
		scale:        scale,
	}
}

func isFiniteFloat32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func validateVirtualScrollConfig(vc *virtualScrollCold) virtualConfigValidation {
	if vc == nil {
		return virtualConfigValidation{blockingErr: errVirtualScrollNilBuildItem}
	}
	var res virtualConfigValidation
	if vc.rawAxisInvalid {
		res.axisErr = errVirtualScrollInvalidAxis
	}
	if vc.itemCount < 0 {
		res.blockingErr = errVirtualScrollInvalidItemCount
		return res
	}
	hasFixed := vc.itemExtent > 0 && isFiniteFloat32(vc.itemExtent)
	hasBadFixed := vc.itemExtent < 0 || !isFiniteFloat32(vc.itemExtent)
	hasVar := vc.itemExtentAt != nil

	var mode virtualExtentMode
	switch {
	case hasFixed && !hasVar:
		mode = virtualExtentFixed
	case !hasFixed && !hasBadFixed && hasVar:
		mode = virtualExtentVariable
	default:
		res.blockingErr = errVirtualScrollInvalidExtentMode
		return res
	}
	if mode == virtualExtentVariable && vc.itemCount > maxVariableExtentItems {
		res.blockingErr = errVirtualScrollVariableItemCountExceeded
		return res
	}
	if vc.buildItem == nil {
		res.blockingErr = errVirtualScrollNilBuildItem
		return res
	}
	res.mode = mode
	return res
}

func canonicalExtent(vc *virtualScrollCold, idx *blockedExtentIndex, index int) float32 {
	if vc == nil || index < 0 || index >= vc.itemCount {
		return 0
	}
	if idx != nil {
		return idx.itemExtent(index)
	}
	return sanitizeExtent(vc.itemExtent)
}

func itemOffset64(vc *virtualScrollCold, idx *blockedExtentIndex, index int) float64 {
	if vc == nil || index <= 0 {
		return 0
	}
	if idx != nil {
		return idx.itemOffset(index)
	}
	if index > vc.itemCount {
		index = vc.itemCount
	}
	return float64(index) * float64(sanitizeExtent(vc.itemExtent))
}

func totalExtent64(vc *virtualScrollCold, idx *blockedExtentIndex) float64 {
	if vc == nil || vc.itemCount <= 0 {
		return 0
	}
	if idx != nil {
		return idx.totalExtent()
	}
	return float64(vc.itemCount) * float64(sanitizeExtent(vc.itemExtent))
}

func isFiniteRowPlacement(originMain float32, pos float64, ext float32, rtlHoriz bool) bool {
	if math.IsNaN(pos) || math.IsInf(pos, 0) || !isFiniteFloat32(originMain) || !isFiniteFloat32(ext) {
		return false
	}
	p32 := float32(pos)
	if !isFiniteFloat32(p32) {
		return false
	}
	if rtlHoriz {
		end := originMain - p32
		start := end - ext
		return isFiniteFloat32(start) && isFiniteFloat32(end)
	}
	start := originMain + p32
	end := start + ext
	return isFiniteFloat32(start) && isFiniteFloat32(end)
}

func clampFloatFloorToIndex(val float64, count int) int {
	if count <= 0 || math.IsNaN(val) || val <= 0 {
		return 0
	}
	fl := math.Floor(val)
	if fl >= float64(count) {
		return count
	}
	return int(fl)
}

func clampFloatCeilMinusOneToIndex(val float64, count int) int {
	if count <= 0 || math.IsNaN(val) || val <= 0 {
		return 0
	}
	ceilMinusOne := math.Ceil(val) - 1
	if ceilMinusOne <= 0 {
		return 0
	}
	if ceilMinusOne >= float64(count-1) {
		return count - 1
	}
	return int(ceilMinusOne)
}

func logicalScrollOffset(offset Point, canScrollX, canScrollY, rtlHoriz bool) float64 {
	var val float64
	if canScrollX && !canScrollY {
		if rtlHoriz {
			val = -float64(offset.X)
		} else {
			val = float64(offset.X)
		}
	} else {
		val = float64(offset.Y)
	}
	if val == 0 {
		return 0
	}
	return val
}

func splitOverscanBudget(wantBefore, wantAfter, budget int) (int, int) {
	if budget <= 0 {
		return 0, 0
	}
	if wantBefore+wantAfter <= budget {
		return wantBefore, wantAfter
	}
	before := min(wantBefore, budget/2)
	after := min(wantAfter, budget-before)
	if rem := budget - before - after; rem > 0 {
		before = min(wantBefore, before+rem)
	}
	return before, after
}

func computeFixedVirtualWindow(
	res *virtualWindowResult,
	count int,
	extent64 float64,
	viewStart float64,
	total float64,
	vpMain float32,
	bottomRowBudget float64,
	atBottom bool,
	overscan int,
) {
	if extent64 <= 0 || (atBottom && bottomRowBudget <= 0) {
		return
	}
	var rawStart, rawCount int
	if atBottom {
		reqF := math.Ceil(bottomRowBudget / extent64)
		if reqF > float64(maxVirtualWindowRows) {
			if count > maxVirtualWindowRows {
				rawCount = maxVirtualWindowRows
				res.truncated = true
			} else {
				rawCount = count
			}
		} else {
			rawCount = min(count, max(1, int(reqF)))
		}
		rawStart = count - rawCount
	} else {
		if viewStart >= total || viewStart+float64(vpMain) <= 0 {
			return
		}
		remBudget := float64(vpMain) - max(0.0, -viewStart)
		var inRowOffset float64
		if viewStart >= 0 {
			rawStart = clampFloatFloorToIndex(viewStart/extent64, count)
			if rawStart >= count {
				rawStart = count - 1
			}
			inRowOffset = max(0.0, viewStart-float64(rawStart)*extent64)
		}
		maxAvail := count - rawStart
		reqF := math.Ceil((inRowOffset + remBudget) / extent64)
		if reqF > float64(maxVirtualWindowRows) {
			if maxAvail > maxVirtualWindowRows {
				rawCount = maxVirtualWindowRows
				res.truncated = true
			} else {
				rawCount = maxAvail
			}
		} else {
			rawCount = min(maxAvail, max(1, int(reqF)))
		}
	}
	res.hasWindow = true
	res.rawStart = rawStart
	res.rawEnd = rawStart + rawCount - 1
	res.winStart = res.rawStart
	res.winEnd = res.rawEnd
	if !res.truncated && overscan > 0 {
		before, after := splitOverscanBudget(min(overscan, res.rawStart), min(overscan, (count-1)-res.rawEnd), maxVirtualWindowRows-rawCount)
		res.winStart = res.rawStart - before
		res.winEnd = res.rawEnd + after
	}
}

func assembleVariableOverscan(
	idx *blockedExtentIndex,
	vis []int,
	overscan int,
) []int {
	var beforeBuf [maxVirtualOverscan]int
	bLen := 0
	for cur := idx.prevPositiveFrom(vis[0] - 1); cur >= 0 && bLen < overscan; cur = idx.prevPositiveFrom(cur - 1) {
		beforeBuf[bLen] = cur
		bLen++
	}
	var afterBuf [maxVirtualOverscan]int
	aLen := 0
	for cur := idx.nextPositiveFrom(vis[len(vis)-1] + 1); cur < idx.len() && aLen < overscan; cur = idx.nextPositiveFrom(cur + 1) {
		afterBuf[aLen] = cur
		aLen++
	}
	useB, useA := splitOverscanBudget(bLen, aLen, maxVirtualWindowRows-len(vis))
	if useB == 0 && useA == 0 {
		return vis
	}
	visLen := len(vis)
	totalLen := useB + visLen + useA
	var out []int
	if cap(vis) >= totalLen {
		out = vis[:totalLen]
	} else {
		out = make([]int, totalLen)
	}
	copy(out[useB:useB+visLen], vis[:visLen])
	for i := range useB {
		out[i] = beforeBuf[useB-1-i]
	}
	copy(out[useB+visLen:], afterBuf[:useA])
	return out
}

func computeVariableVirtualWindow(
	res *virtualWindowResult,
	idx *blockedExtentIndex,
	viewStart float64,
	total float64,
	vpMain float32,
	bottomRowBudget float64,
	atBottom bool,
	overscan int,
	dstIndices []int,
) {
	if atBottom && bottomRowBudget <= 0 {
		return
	}
	var vis []int
	if atBottom {
		vis, res.truncated = idx.tailWindowFromEnd(bottomRowBudget, maxVirtualWindowRows, dstIndices[:0])
	} else {
		if viewStart > total || viewStart+float64(vpMain) <= 0 {
			return
		}
		first, firstRem := idx.firstPositiveAtWithRemain(viewStart)
		if first >= idx.len() {
			return
		}
		remBudget := float64(vpMain) - max(0.0, -viewStart)
		vis = dstIndices[:0]
		vis = append(vis, first)
		remBudget -= firstRem
		cur := first
		for remBudget > 0 {
			next := idx.nextPositiveFrom(cur + 1)
			if next >= idx.len() {
				break
			}
			if len(vis) >= maxVirtualWindowRows {
				res.truncated = true
				break
			}
			vis = append(vis, next)
			remBudget -= float64(idx.itemExtent(next))
			cur = next
		}
	}
	if len(vis) == 0 {
		return
	}
	res.hasWindow = true
	res.rawStart = vis[0]
	res.rawEnd = vis[len(vis)-1]
	if !res.truncated && overscan > 0 {
		vis = assembleVariableOverscan(idx, vis, overscan)
	}
	res.indices = vis
	res.winStart = vis[0]
	res.winEnd = vis[len(vis)-1]
	res.sparse = (res.winEnd - res.winStart + 1) != len(vis)
}

func evaluatePinnedTarget(
	res *virtualWindowResult,
	vc *virtualScrollCold,
	idx *blockedExtentIndex,
	viewStart float64,
	vpMain float32,
	originMain float32,
	rtlHoriz bool,
	pinnedTargetIdx int,
) {
	if pinnedTargetIdx < 0 || pinnedTargetIdx >= vc.itemCount {
		return
	}
	if canonicalExtent(vc, idx, pinnedTargetIdx) != 0 {
		return
	}
	pos := itemOffset64(vc, idx, pinnedTargetIdx)
	if !isFiniteRowPlacement(originMain, pos, 0, rtlHoriz) {
		return
	}
	rel := pos - viewStart
	if rel < 0 || rel > float64(vpMain) {
		return
	}
	res.hasPinnedTarget = true
	res.pinnedTargetIdx = pinnedTargetIdx
	res.nextPinnedTarget = pinnedTargetIdx
	enforceVirtualWindowRowBudget(res, -1)
}

func virtualWindowBaseRowCount(res *virtualWindowResult) int {
	if !res.hasWindow {
		return 0
	}
	if res.indices != nil {
		return len(res.indices)
	}
	return res.winEnd - res.winStart + 1
}

func evictOneVirtualWindowRow(res *virtualWindowResult) {
	if res.indices != nil {
		switch {
		case res.winEnd > res.rawEnd:
			res.indices = res.indices[:len(res.indices)-1]
			res.winEnd = res.indices[len(res.indices)-1]
		case res.winStart < res.rawStart:
			copy(res.indices, res.indices[1:])
			res.indices = res.indices[:len(res.indices)-1]
			res.winStart = res.indices[0]
		default:
			res.indices = res.indices[:len(res.indices)-1]
			res.truncated = true
			if len(res.indices) == 0 {
				res.hasWindow = false
				res.winStart, res.winEnd, res.rawStart, res.rawEnd = 0, 0, 0, 0
				res.sparse = false
				return
			}
			res.rawEnd = res.indices[len(res.indices)-1]
			res.winEnd = res.rawEnd
		}
		res.sparse = (res.winEnd - res.winStart + 1) != len(res.indices)
		return
	}
	switch {
	case res.winEnd > res.rawEnd:
		res.winEnd--
	case res.winStart < res.rawStart:
		res.winStart++
	default:
		res.rawEnd--
		res.winEnd = res.rawEnd
		res.truncated = true
	}
	if res.winStart > res.winEnd {
		res.hasWindow = false
		res.winStart, res.winEnd, res.rawStart, res.rawEnd = 0, 0, 0, 0
	}
}

// enforceVirtualWindowRowBudget deterministically evicts trailing overscan,
// leading overscan, then trailing raw rows (synchronizing winStart/winEnd/rawStart/rawEnd)
// so base window + discrete pinnedTargetIdx + discrete pinFocusIdx stays <= maxVirtualWindowRows.
func enforceVirtualWindowRowBudget(res *virtualWindowResult, pinFocusIdx int) {
	if res == nil || !res.hasWindow {
		return
	}
	extra := 0
	if res.hasPinnedTarget && !windowBaseContains(res, res.pinnedTargetIdx) {
		extra++
	}
	if pinFocusIdx >= 0 && !windowBaseContains(res, pinFocusIdx) && (!res.hasPinnedTarget || pinFocusIdx != res.pinnedTargetIdx) {
		extra++
	}
	for res.hasWindow && virtualWindowBaseRowCount(res)+extra > maxVirtualWindowRows {
		evictOneVirtualWindowRow(res)
	}
}

// computeVirtualWindow computes the pure Scheme-I visible window and optional
// discrete zero-extent pinned target without mutating container state.
func computeVirtualWindow(
	vc *virtualScrollCold,
	idx *blockedExtentIndex,
	logicalOffset float64,
	maxLogical float64,
	vpMain float32,
	padMainStart float32,
	padMainEnd float32,
	originMain float32,
	rtlHoriz bool,
	overscan int,
	pinnedTargetIdx int,
	dstIndices []int,
) virtualWindowResult {
	res := virtualWindowResult{nextPinnedTarget: -1}
	if vc == nil {
		return res
	}
	count := vc.itemCount
	if count <= 0 || !(vpMain > 0) || math.IsInf(float64(vpMain), 0) {
		return res
	}
	overscan = clampVirtualOverscan(overscan)
	total := totalExtent64(vc, idx)
	viewStart := logicalOffset - float64(padMainStart)
	bottomRowBudget := float64(vpMain) - float64(padMainEnd)
	atBottom := logicalOffset >= maxLogical && maxLogical > 0

	if idx != nil {
		computeVariableVirtualWindow(&res, idx, viewStart, total, vpMain, bottomRowBudget, atBottom, overscan, dstIndices)
	} else {
		computeFixedVirtualWindow(&res, count, float64(sanitizeExtent(vc.itemExtent)), viewStart, total, vpMain, bottomRowBudget, atBottom, overscan)
	}
	filterFiniteVirtualWindow(&res, vc, idx, originMain, rtlHoriz)
	evaluatePinnedTarget(&res, vc, idx, viewStart, vpMain, originMain, rtlHoriz, pinnedTargetIdx)
	return res
}

func filterFiniteVirtualWindow(
	res *virtualWindowResult,
	vc *virtualScrollCold,
	idx *blockedExtentIndex,
	originMain float32,
	rtlHoriz bool,
) {
	if !res.hasWindow {
		return
	}
	if len(res.indices) > 0 {
		out := res.indices[:0]
		for _, rowIdx := range res.indices {
			if isFiniteRowPlacement(originMain, itemOffset64(vc, idx, rowIdx), canonicalExtent(vc, idx, rowIdx), rtlHoriz) {
				out = append(out, rowIdx)
			}
		}
		if len(out) == 0 {
			res.hasWindow = false
			res.indices = out
			res.winStart, res.winEnd, res.rawStart, res.rawEnd = 0, 0, 0, 0
			res.sparse = false
			return
		}
		res.indices = out
		res.winStart = out[0]
		res.winEnd = out[len(out)-1]
		res.rawStart = max(res.rawStart, res.winStart)
		res.rawEnd = min(res.rawEnd, res.winEnd)
		if res.rawStart > res.rawEnd {
			res.rawStart = res.winStart
			res.rawEnd = res.winEnd
		}
		res.sparse = (res.winEnd - res.winStart + 1) != len(out)
		return
	}
	ext := canonicalExtent(vc, nil, res.winStart)
	for res.winStart <= res.winEnd && !isFiniteRowPlacement(originMain, itemOffset64(vc, nil, res.winStart), ext, rtlHoriz) {
		res.winStart++
	}
	for res.winEnd >= res.winStart && !isFiniteRowPlacement(originMain, itemOffset64(vc, nil, res.winEnd), ext, rtlHoriz) {
		res.winEnd--
	}
	if res.winStart > res.winEnd {
		res.hasWindow = false
		res.winStart, res.winEnd, res.rawStart, res.rawEnd = 0, 0, 0, 0
		return
	}
	res.rawStart = max(res.rawStart, res.winStart)
	res.rawEnd = min(res.rawEnd, res.winEnd)
	if res.rawStart > res.rawEnd {
		res.rawStart = res.winStart
		res.rawEnd = res.winEnd
	}
}

// computeVirtualScrollToIndexOffset64 computes the minimal logical scroll offset
// that reveals index in [0, vc.itemCount), enforcing float32 placement finiteness
// and oversized-item idempotence when the item already covers the viewport.
func computeVirtualScrollToIndexOffset64(
	vc *virtualScrollCold,
	idx *blockedExtentIndex,
	logicalOffset float64,
	maxLogical float64,
	vpMain float32,
	padMainStart float32,
	originMain float32,
	rtlHoriz bool,
	index int,
) (targetLogical float64, isZeroExtent bool, ok bool) {
	if vc == nil || index < 0 || index >= vc.itemCount {
		return 0, false, false
	}
	if !(vpMain > 0) || math.IsInf(float64(vpMain), 0) {
		return 0, false, false
	}
	pos := itemOffset64(vc, idx, index)
	ext := canonicalExtent(vc, idx, index)
	if !isFiniteRowPlacement(originMain, pos, ext, rtlHoriz) {
		return 0, false, false
	}
	viewStart := logicalOffset - float64(padMainStart)
	viewEnd := viewStart + float64(vpMain)
	target := logicalOffset
	if ext == 0 {
		isZeroExtent = true
		if pos < viewStart {
			target = pos + float64(padMainStart)
		} else if pos > viewEnd {
			target = pos + float64(padMainStart) - float64(vpMain)
		}
	} else {
		target = computePositiveExtentRevealLogical(pos, float64(ext), viewStart, viewEnd, float64(vpMain), float64(padMainStart), logicalOffset)
	}
	target = clampLogicalOffset64(target, maxLogical)
	if math.IsNaN(target) || math.IsInf(target, 0) || target > math.MaxFloat32 {
		return 0, false, false
	}
	if isZeroExtent {
		target = nudgeZeroExtentTargetIntoViewport32(target, pos, maxLogical, vpMain, padMainStart)
	}
	return target, isZeroExtent, true
}

func nudgeZeroExtentTargetIntoViewport32(target, pos, maxLogical float64, vpMain, padMainStart float32) float64 {
	t32 := float32(target)
	if !isFiniteFloat32(t32) {
		return target
	}
	rel := pos - (float64(t32) - float64(padMainStart))
	if rel >= 0 && rel <= float64(vpMain) {
		return target
	}
	var cand float32
	if rel < 0 {
		cand = math.Nextafter32(t32, float32(math.Inf(-1)))
	} else {
		cand = math.Nextafter32(t32, float32(math.Inf(1)))
	}
	if !isFiniteFloat32(cand) {
		return target
	}
	c64 := float64(cand)
	if c64 < 0 || c64 > maxLogical {
		return target
	}
	candRel := pos - (c64 - float64(padMainStart))
	if candRel >= 0 && candRel <= float64(vpMain) {
		return c64
	}
	return target
}

func computePositiveExtentRevealLogical(pos, ext, viewStart, viewEnd, vpMain, padMainStart, logicalOffset float64) float64 {
	itemEnd := pos + ext
	if pos <= viewStart && itemEnd >= viewEnd {
		return logicalOffset
	}
	if pos < viewStart {
		return pos + padMainStart
	}
	if itemEnd > viewEnd {
		if ext >= vpMain {
			return pos + padMainStart
		}
		return itemEnd + padMainStart - vpMain
	}
	return logicalOffset
}

func clampLogicalOffset64(v, maxLogical float64) float64 {
	if v < 0 {
		return 0
	}
	if v > maxLogical {
		return maxLogical
	}
	return v
}

// physicalScrollOffset maps a non-negative logical scroll offset back into the
// container's physical Point offset, normalizing RTL horizontal zero to +0.
func physicalScrollOffset(targetLogical float64, canScrollX, canScrollY, rtlHoriz bool) (Point, bool) {
	if math.IsNaN(targetLogical) || math.IsInf(targetLogical, 0) || targetLogical < 0 || targetLogical > math.MaxFloat32 {
		return Point{}, false
	}
	val := float32(targetLogical)
	if math.IsNaN(float64(val)) || math.IsInf(float64(val), 0) {
		return Point{}, false
	}
	if canScrollX && !canScrollY {
		if rtlHoriz {
			if val == 0 {
				return Point{}, true
			}
			return Point{X: -val}, true
		}
		return Point{X: val}, true
	}
	if canScrollY && !canScrollX {
		return Point{Y: val}, true
	}
	return Point{}, false
}
