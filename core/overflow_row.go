package core

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

// OverflowItemKind classifies how an item participates in an OverflowRow.
type OverflowItemKind uint8

const (
	// OverflowItemNormal is a regular item that collapses by Priority when
	// main-axis space is tight, unless Pinned is true.
	OverflowItemNormal OverflowItemKind = iota
	// OverflowItemSeparator separates visible item groups. Leading, trailing,
	// and consecutive visible separators collapse automatically and never
	// appear in OverflowState.Collapsed.
	OverflowItemSeparator
	// OverflowItemSpacer distributes flexible main-axis space between items.
	// Redundant spacers collapse when overflowing and never appear in
	// OverflowState.Collapsed.
	OverflowItemSpacer
)

// OverflowItemSpec declares one logical item slot in an OverflowRow.
// Indexes reported by OverflowState.Collapsed refer to positions in
// OverflowRowSpec.Items.
type OverflowItemSpec struct {
	// Kind selects normal, separator, or spacer overflow behavior.
	// Unrecognized values fall back to OverflowItemNormal.
	Kind OverflowItemKind
	// Priority controls collapse order for OverflowItemNormal items: higher
	// values stay visible longer; lower values collapse first. Ties collapse
	// from the logical end toward the start. Values outside int32 range are
	// saturated to [math.MinInt32, math.MaxInt32]. Ignored for Separator/Spacer.
	Priority int
	// Pinned keeps an OverflowItemNormal item visible on the main axis and
	// excludes it from OverflowState.Collapsed (for example, while an anchored
	// popover is open or an embedded input is composing). Ignored for
	// Separator and Spacer items.
	Pinned bool
	// Child is the single-root element for this slot. Empty slots are skipped;
	// multi-element control flow (Fragment/Each) panics with
	// errMultiElementInSingleSlot.
	Child Element
}

// OverflowRowSpec configures a single-pass priority overflow container.
type OverflowRowSpec struct {
	// Items declares the ordered logical items of the row.
	Items []OverflowItemSpec
	// OverflowTrigger is a static single-root element (such as a "..." button)
	// measured in the same layout pass as Items. When no collapsible item
	// overflows and AlwaysShowOverflow is false, the layout engine collapses
	// and hides OverflowTrigger automatically.
	//
	// Layout stability note: if OverflowTrigger (or a badge inside it) reads
	// OverflowState (for example, OverflowCount), keep OverflowTrigger's
	// main-axis size stable (such as via a fixed Width/MinWidth or an overlaid
	// badge) so count updates do not resize the trigger and perturb the next
	// frame's partition.
	OverflowTrigger Element
	// State optionally observes the committed overflow result of this row.
	// At most one active OverflowRow across all windows of an App may attach
	// to a given OverflowState at a time.
	State *OverflowState
	// AlwaysShowOverflow keeps OverflowTrigger visible even when all
	// collapsible items fit on the main axis.
	AlwaysShowOverflow bool
}

// OverflowRowElement describes a single-pass priority overflow container node.
// By default it lays out as a horizontal flex row with centered cross-axis
// alignment (matching Row); callers may override direction (for example,
// vertical overflow via Column style), gap, padding, and visual styles via Style.
type OverflowRowElement struct {
	items              []OverflowItemSpec
	overflowTrigger    Element
	state              *OverflowState
	style              styleChain
	paint              *PaintBindings
	ref                *Ref
	id                 string
	scopeID            string
	key                string
	globalKey          GlobalKey
	alwaysShowOverflow bool
	hasKey             bool
	private            bool
	disabled           bool
}

func (*OverflowRowElement) isElement() {}

func (e *OverflowRowElement) isNilElem() bool { return e == nil }

// OverflowRow constructs a single-pass priority overflow row element.
func OverflowRow(spec OverflowRowSpec) *OverflowRowElement {
	return &OverflowRowElement{
		items:              spec.Items,
		overflowTrigger:    spec.OverflowTrigger,
		state:              spec.State,
		style:              styleChain{s0: rowSpec},
		alwaysShowOverflow: spec.AlwaysShowOverflow,
	}
}

// Style appends immutable styles left-to-right onto e, skipping zero styles.
func (e *OverflowRowElement) Style(styles ...Style) *OverflowRowElement {
	if e == nil {
		return nil
	}
	for _, s := range styles {
		e.style.appendStyle(s)
	}
	return e
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (e *OverflowRowElement) Paint(b PaintBindings) *OverflowRowElement {
	if e == nil {
		return nil
	}
	if b.isEmpty() {
		e.paint = nil
		return e
	}
	cp := b
	e.paint = &cp
	return e
}

// Ref binds r to the reconciled NodeID of this overflow container.
func (e *OverflowRowElement) Ref(r *Ref) *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.ref = r
	return e
}

// ID sets the explicit external node ID of this overflow container.
func (e *OverflowRowElement) ID(id string) *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.id = id
	return e
}

// ScopeID establishes a descendant semantic path namespace on this container.
func (e *OverflowRowElement) ScopeID(scope string) *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.scopeID = scope
	return e
}

// Key sets the explicit reconciliation key (allowing '/') of this container.
func (e *OverflowRowElement) Key(key string) *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.key = key
	e.hasKey = true
	return e
}

// GlobalKey sets the cross-parent migration key of this container.
func (e *OverflowRowElement) GlobalKey(key GlobalKey) *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.globalKey = key
	return e
}

// Private marks this container and its descendants as privacy-sensitive.
func (e *OverflowRowElement) Private() *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.private = true
	return e
}

// Disabled sets whether this container and its descendants are explicitly disabled.
func (e *OverflowRowElement) Disabled(disabled bool) *OverflowRowElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

const overflowTriggerSlotIndex int32 = -1

const overflowScratchRetainCap = 64

var overflowTriggerFlowPath = mixFlowTagged(0, flowTagOverflowTrigger, 0)

type overflowDepNode struct {
	src  sourceCore
	host *OverflowState
}

func (d *overflowDepNode) depOwner() *App {
	if d.host != nil {
		return d.host.ownerApp
	}
	return d.src.ownerApp
}

func (d *overflowDepNode) depValidateOwner(app *App, op string, _ map[depNode]struct{}) {
	checkOwnerMatch(d.depOwner(), app, op)
}

func (d *overflowDepNode) depCollectApp(found **App, op string, _ *map[depNode]struct{}) {
	owner := d.depOwner()
	if owner == nil {
		return
	}
	if *found != nil && *found != owner {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
	*found = owner
}

func (d *overflowDepNode) depBind(app *App, op string) {
	if d.host != nil {
		d.host.bindApp(app, op)
		return
	}
	d.src.depBind(app, op)
}

func (d *overflowDepNode) depAssignOwner(app *App, _ map[depNode]struct{}) {
	if d.host != nil {
		if d.host.ownerApp == nil {
			d.host.ownerApp = app
			d.host.countDep.src.ownerApp = app
			d.host.listDep.src.ownerApp = app
		}
		return
	}
	if d.src.ownerApp == nil {
		d.src.ownerApp = app
	}
}

func (d *overflowDepNode) depVersion() uint64 { return d.src.version }

func (d *overflowDepNode) depIsStale() bool { return false }

func (d *overflowDepNode) depPull(*notifyPass, string, *App, *computedContext) {}

func (d *overflowDepNode) depHasDrift(*map[depNode]struct{}, bool) bool { return false }

func (d *overflowDepNode) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc != nil {
		owner := d.depOwner()
		checkOwnerMatch(owner, requireVerifyReadApp(vrc), "OverflowState")
		vrc.observeUnboundApp(owner, "OverflowState")
	}
	return d.src.version
}

func (d *overflowDepNode) depSubscribe(sub subscriber) { d.src.subs.add(sub) }

func (d *overflowDepNode) depUnsubscribe(sub subscriber) { d.src.subs.remove(sub) }

// OverflowState observes the committed single-pass overflow result of one
// mounted OverflowRow. It is lazily bound to the first App that reads or
// mounts it and enforces strict 1:1 active host ownership across windows.
type OverflowState struct {
	ownerApp  *App
	ownerTree *treeStore
	nodeID    NodeID
	collapsed []int
	countDep  overflowDepNode
	listDep   overflowDepNode
}

// NewOverflowState allocates an unbound OverflowState.
func NewOverflowState() *OverflowState {
	s := &OverflowState{}
	s.initDeps()
	return s
}

func (s *OverflowState) initDeps() {
	if s.countDep.host == nil {
		s.countDep.host = s
		s.listDep.host = s
	}
}

func (s *OverflowState) bindApp(app *App, op string) {
	s.initDeps()
	bindOwnerApp(&s.ownerApp, app, op)
	s.countDep.src.ownerApp = s.ownerApp
	s.listDep.src.ownerApp = s.ownerApp
}

func (s *OverflowState) readSourceRef(rc ReadContext, dep *overflowDepNode, op string) {
	s.initDeps()
	readSourceDep(rc, dep, op)
}

func (s *OverflowState) setCollapsed(next []int) {
	s.collapsed = assignShrinkableSlice(s.collapsed, next)
}

func (s *OverflowState) clearCollapsed() {
	if cap(s.collapsed) > overflowScratchRetainCap {
		s.collapsed = nil
		return
	}
	s.collapsed = s.collapsed[:0]
}

// Attached reports whether s is currently bound to a mounted OverflowRow.
// Like Ref.NodeID, Attached is a non-reactive external projection intended for
// event handlers, effects, and imperative queries; do not branch Build
// structure on it.
func (s *OverflowState) Attached() bool {
	if s == nil {
		return false
	}
	if s.ownerApp != nil {
		s.ownerApp.checkUIThread("OverflowState.Attached")
	}
	return s.ownerTree != nil && s.nodeID != 0
}

// NodeID returns the mounted OverflowRow's NodeID, or 0 when s is nil or unbound.
// Like Ref.NodeID, NodeID is a non-reactive external projection.
func (s *OverflowState) NodeID() NodeID {
	if s == nil {
		return 0
	}
	if s.ownerApp != nil {
		s.ownerApp.checkUIThread("OverflowState.NodeID")
	}
	if s.ownerTree == nil {
		return 0
	}
	return s.nodeID
}

// HasOverflow reports whether at least one collapsible OverflowItemNormal item
// is currently collapsed. Subscribes rc only to count changes (countDep), so
// swapping which items collapse without changing the count does not invalidate
// callers that only inspect HasOverflow or OverflowCount.
func (s *OverflowState) HasOverflow(rc ReadContext) bool {
	if s == nil {
		return false
	}
	s.readSourceRef(rc, &s.countDep, "OverflowState.HasOverflow")
	return len(s.collapsed) > 0
}

// OverflowCount returns the number of currently collapsed OverflowItemNormal
// items. Subscribes rc only to count changes (countDep).
//
// When rendering a dynamic count badge inside OverflowRowSpec.OverflowTrigger,
// keep the trigger's main-axis size stable (for example, fixed Width/MinWidth
// or an overlaid badge) so count changes update content without altering the
// layout budget of the row.
func (s *OverflowState) OverflowCount(rc ReadContext) int {
	if s == nil {
		return 0
	}
	s.readSourceRef(rc, &s.countDep, "OverflowState.OverflowCount")
	return len(s.collapsed)
}

// Collapsed returns a defensive copy of the ascending OverflowRowSpec.Items
// indexes currently collapsed, or nil when no item is collapsed. Subscribes rc
// to list changes (listDep).
func (s *OverflowState) Collapsed(rc ReadContext) []int {
	if s == nil {
		return nil
	}
	s.readSourceRef(rc, &s.listDep, "OverflowState.Collapsed")
	if len(s.collapsed) == 0 {
		return nil
	}
	return slices.Clone(s.collapsed)
}

// IsCollapsed reports whether OverflowRowSpec.Items[index] is currently
// collapsed. Negative or out-of-range indexes return false. Subscribes rc to
// list changes (listDep).
func (s *OverflowState) IsCollapsed(rc ReadContext, index int) bool {
	if s == nil {
		return false
	}
	s.readSourceRef(rc, &s.listDep, "OverflowState.IsCollapsed")
	if index < 0 {
		return false
	}
	_, ok := slices.BinarySearch(s.collapsed, index)
	return ok
}

// PeekHasOverflow returns HasOverflow without subscribing. Forbidden during
// Build and Computed phases when bound to an App.
func (s *OverflowState) PeekHasOverflow() bool {
	if s == nil {
		return false
	}
	checkPeekAllowed(s.ownerApp, "OverflowState.PeekHasOverflow")
	return len(s.collapsed) > 0
}

// PeekOverflowCount returns OverflowCount without subscribing. Forbidden during
// Build and Computed phases when bound to an App.
func (s *OverflowState) PeekOverflowCount() int {
	if s == nil {
		return 0
	}
	checkPeekAllowed(s.ownerApp, "OverflowState.PeekOverflowCount")
	return len(s.collapsed)
}

// PeekCollapsed returns a defensive copy of Collapsed (or nil when empty)
// without subscribing. Forbidden during Build and Computed phases when bound to
// an App.
func (s *OverflowState) PeekCollapsed() []int {
	if s == nil {
		return nil
	}
	checkPeekAllowed(s.ownerApp, "OverflowState.PeekCollapsed")
	if len(s.collapsed) == 0 {
		return nil
	}
	return slices.Clone(s.collapsed)
}

// PeekIsCollapsed returns IsCollapsed(index) without subscribing. Forbidden
// during Build and Computed phases when bound to an App.
func (s *OverflowState) PeekIsCollapsed(index int) bool {
	if s == nil {
		return false
	}
	checkPeekAllowed(s.ownerApp, "OverflowState.PeekIsCollapsed")
	if index < 0 {
		return false
	}
	_, ok := slices.BinarySearch(s.collapsed, index)
	return ok
}

// overflowSlotMeta stores per-child overflow configuration packed into 16 B on 64-bit.
type overflowSlotMeta struct {
	itemIndex int
	priority  int32
	kind      OverflowItemKind
	pinned    bool
}

type overflowCold struct {
	state          *OverflowState
	alwaysShow     bool
	slots          []overflowSlotMeta
	frameCollapsed []int
}

func (oc *overflowCold) clearFrameCollapsed() {
	if oc == nil {
		return
	}
	if cap(oc.frameCollapsed) > overflowScratchRetainCap {
		oc.frameCollapsed = nil
		return
	}
	oc.frameCollapsed = oc.frameCollapsed[:0]
}

type overflowStateBinding struct {
	state *OverflowState
	node  *RenderNode
}

type overflowStateNotify struct {
	state        *OverflowState
	countChanged bool
	listChanged  bool
}

type overflowCommitScratch struct {
	liveBindings []overflowStateBinding
	liveSeen     map[*OverflowState]struct{}
	detached     []*OverflowState
	notify       []overflowStateNotify
}

func assignShrinkableSlice[T any](dst, src []T) []T {
	if len(src) == 0 {
		if cap(dst) > overflowScratchRetainCap {
			return nil
		}
		return dst[:0]
	}
	if len(src) <= overflowScratchRetainCap && cap(dst) > 2*overflowScratchRetainCap {
		out := make([]T, len(src))
		copy(out, src)
		return out
	}
	return append(dst[:0], src...)
}

func resetOverflowSlice[T any](s []T) []T {
	n := len(s)
	clear(s)
	// Pointer-bearing 16 B elements (e.g. overflowStateBinding) round up to
	// cap=71 at len=33..64 under Go's malloc header size classes; checking len
	// against overflowScratchRetainCap prevents frame-to-frame thrashing while
	// still shrinking immediately whenever >64 entries are used.
	if n > overflowScratchRetainCap || cap(s) > 2*overflowScratchRetainCap {
		return nil
	}
	return s[:0]
}

func (sc *overflowCommitScratch) reset() {
	sc.liveBindings = resetOverflowSlice(sc.liveBindings)
	sc.detached = resetOverflowSlice(sc.detached)
	sc.notify = resetOverflowSlice(sc.notify)
	if len(sc.liveSeen) > overflowScratchRetainCap {
		sc.liveSeen = nil
	} else {
		clear(sc.liveSeen)
	}
}

func normalizeOverflowItemKind(k OverflowItemKind) OverflowItemKind {
	switch k {
	case OverflowItemNormal, OverflowItemSeparator, OverflowItemSpacer:
		return k
	default:
		return OverflowItemNormal
	}
}

func clampToolbarPriority(p int) int32 {
	if p > math.MaxInt32 {
		return math.MaxInt32
	}
	if p < math.MinInt32 {
		return math.MinInt32
	}
	return int32(p)
}

func toLayoutToolbarItem(meta overflowSlotMeta) (layout.ToolbarItemKind, int32) {
	if meta.itemIndex < 0 {
		return layout.ToolbarItemOverflow, 0
	}
	switch meta.kind {
	case OverflowItemSeparator:
		return layout.ToolbarItemDivider, 0
	case OverflowItemSpacer:
		return layout.ToolbarItemSpacer, 0
	default:
		if meta.pinned {
			return layout.ToolbarItemFixed, 0
		}
		return layout.ToolbarItemCollapsible, meta.priority
	}
}

func nodeIsPositionAbsolute(n *RenderNode) bool {
	rs, _ := n.effectiveResolvedStyle()
	return rs != nil && rs.set[0]&sAbsolute != 0 && rs.absolute
}

func nodeOverflowState(n *RenderNode) *OverflowState {
	if oc := n.overflowCold(); oc != nil {
		return oc.state
	}
	return nil
}

func (t *treeStore) reconcileOverflowRow(st *phase1State, elem *OverflowRowElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindOverflowRow, nil, nil)
	var candID NodeID
	if node != nil {
		candID = node.id
	}
	st.checkOverflowStateAvailable(elem.state, candID)

	created := node == nil
	if created {
		node = st.allocNode(kindOverflowRow)
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, false, nil, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)

	c := node.ensureCold()
	if c.overflow == nil {
		c.overflow = &overflowCold{}
	}
	oc := c.overflow
	if oc.state != nil && oc.state != elem.state {
		st.removeSeenOverflowStateIfMatch(oc.state, node.id)
	}
	oc.state = elem.state
	st.recordSeenOverflowState(elem.state, node.id)

	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)

	slotBase := len(t.overflowSlotScratch)
	defer func() {
		if slotBase == 0 && cap(t.overflowSlotScratch) > overflowScratchRetainCap {
			t.overflowSlotScratch = nil
		} else {
			t.overflowSlotScratch = t.overflowSlotScratch[:slotBase]
		}
	}()

	oldChildren := node.children
	newChildren := t.reconcileOverflowRowChildren(st, node, elem, rc, migrated, childPrevText, childPrevTheme)
	nextSlots := t.overflowSlotScratch[slotBase:]
	metaChanged := oc.alwaysShow != elem.alwaysShowOverflow || !slices.Equal(oc.slots, nextSlots)
	childrenChanged := !slices.Equal(oldChildren, newChildren)
	oc.alwaysShow = elem.alwaysShowOverflow
	if metaChanged {
		oc.slots = assignShrinkableSlice(oc.slots, nextSlots)
	}
	if childrenChanged {
		node.children = newChildren
	}
	if metaChanged || childrenChanged {
		t.markDirty(node, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) reconcileOverflowRowChildren(
	st *phase1State,
	node *RenderNode,
	elem *OverflowRowElement,
	rc reconcileContext,
	migrated bool,
	prevText Color,
	prevTheme *Theme,
) []*RenderNode {
	oldChildren := node.children
	hasTrigger := !isEmptyElement(elem.overflowTrigger)
	if len(elem.items) == 0 && !hasTrigger && len(oldChildren) == 0 {
		return nil
	}
	childCx := childCxForNode(rc.cx, node)
	childMigrated := migrated || rc.parentMigrated
	var usedStack [16]bool
	var used []bool
	if len(oldChildren) > 0 {
		if len(oldChildren) <= len(usedStack) {
			used = usedStack[:len(oldChildren)]
		} else {
			used = make([]bool, len(oldChildren))
		}
	}
	var sibCounts map[string]int
	if st.oracle != nil && (len(elem.items) > 0 || hasTrigger) {
		sibCounts = make(map[string]int, len(elem.items)+1)
	}

	var newChildren []*RenderNode
	for i, item := range elem.items {
		if isEmptyElement(item.Child) {
			continue
		}
		childRC := reconcileContext{
			cx:                     childCx,
			parent:                 node,
			candidates:             oldChildren,
			used:                   used,
			slotIndex:              int32(i),
			childIndex:             len(newChildren),
			parentMigrated:         childMigrated,
			parentPath:             rc.nodePath,
			siblingCounts:          sibCounts,
			prevInheritedTextColor: prevText,
			prevPresentedTheme:     prevTheme,
		}
		ch := t.reconcileSingleRoot(st, item.Child, childRC)
		if ch == nil {
			continue
		}
		kind := normalizeOverflowItemKind(item.Kind)
		newChildren = append(newChildren, ch)
		t.overflowSlotScratch = append(t.overflowSlotScratch, overflowSlotMeta{
			itemIndex: i,
			priority:  clampToolbarPriority(item.Priority),
			kind:      kind,
			pinned:    item.Pinned && kind == OverflowItemNormal,
		})
	}
	if hasTrigger {
		trigRC := reconcileContext{
			cx:                     childCx,
			parent:                 node,
			candidates:             oldChildren,
			used:                   used,
			slotIndex:              overflowTriggerSlotIndex,
			childIndex:             len(newChildren),
			flowPath:               overflowTriggerFlowPath,
			parentMigrated:         childMigrated,
			parentPath:             rc.nodePath,
			siblingCounts:          sibCounts,
			prevInheritedTextColor: prevText,
			prevPresentedTheme:     prevTheme,
		}
		if ch := t.reconcileSingleRoot(st, elem.overflowTrigger, trigRC); ch != nil {
			newChildren = append(newChildren, ch)
			t.overflowSlotScratch = append(t.overflowSlotScratch, overflowSlotMeta{
				itemIndex: int(overflowTriggerSlotIndex),
			})
		}
	}
	for ci, cand := range oldChildren {
		if cand == nil || used[ci] {
			continue
		}
		if _, active := st.activeNodes[cand.id]; active {
			continue
		}
		st.queueSubtreeDetach(cand)
	}
	return newChildren
}

func (p *framePipeline) isOverflowSlotCollapsed(ch *RenderNode) bool {
	vis := firstVisualChild(ch)
	if vis == nil || vis.flags&flagDead != 0 || vis.layoutID == invalidLayoutID {
		return false
	}
	if vis.flags&flagStyleHidden != 0 || nodeIsPositionAbsolute(vis) {
		return false
	}
	return p.tree.layout.Collapsed(vis.layoutID)
}

func (p *framePipeline) placeOverflowRowChildren(n *RenderNode, scale float32, ancestorCollapsed bool) {
	rowVisible := !ancestorCollapsed && n.flags&flagStyleHidden == 0
	for _, ch := range n.children {
		slotCollapsed := ancestorCollapsed || (rowVisible && p.isOverflowSlotCollapsed(ch))
		p.placeNode(ch, n.bounds.X, n.bounds.Y, scale, slotCollapsed)
	}
	p.collectOverflowRowFrameCollapsed(n, ancestorCollapsed)
}

func (p *framePipeline) collectOverflowRowFrameCollapsed(n *RenderNode, rowCollapsed bool) {
	oc := n.overflowCold()
	if oc == nil {
		return
	}
	if n.flags&flagHidden != 0 || rowCollapsed {
		oc.clearFrameCollapsed()
		return
	}
	oc.frameCollapsed = oc.frameCollapsed[:0]
	for i, ch := range n.children {
		meta := oc.slots[i]
		if meta.itemIndex < 0 || meta.kind != OverflowItemNormal || meta.pinned {
			continue
		}
		if p.isOverflowSlotCollapsed(ch) {
			oc.frameCollapsed = append(oc.frameCollapsed, meta.itemIndex)
		}
	}
	if len(oc.frameCollapsed) == 0 && cap(oc.frameCollapsed) > overflowScratchRetainCap {
		oc.frameCollapsed = nil
	} else if len(oc.frameCollapsed) > 0 && len(oc.frameCollapsed) <= overflowScratchRetainCap && cap(oc.frameCollapsed) > 2*overflowScratchRetainCap {
		oc.frameCollapsed = slices.Clone(oc.frameCollapsed)
	}
}

func (p *framePipeline) canMutateExternalOverflowState() bool {
	return p != nil && !p.verifyOnly && p.tree != nil &&
		!p.tree.arena.isVerifyArena && !p.tree.app.isVerifyReadOnly()
}

func unbindOverflowStateEntry(t *treeStore, s *OverflowState, oldID NodeID, notify *[]overflowStateNotify) {
	delete(t.overflowStates, s)
	if s.ownerTree != t || s.nodeID != oldID {
		return
	}
	s.ownerTree = nil
	s.nodeID = 0
	if len(s.collapsed) == 0 {
		return
	}
	s.clearCollapsed()
	if notify != nil {
		*notify = append(*notify, overflowStateNotify{
			state:        s,
			countChanged: true,
			listChanged:  true,
		})
	}
}

func emitOverflowStateNotifications(items []overflowStateNotify) {
	for _, item := range items {
		if item.countChanged {
			item.state.countDep.src.notifyChanged()
		}
		if item.listChanged {
			item.state.listDep.src.notifyChanged()
		}
	}
}

func (p *framePipeline) commitOverflowStates(root *RenderNode) {
	if !p.canMutateExternalOverflowState() {
		return
	}
	t := p.tree
	if len(t.overflowRowIDs) == 0 && len(t.overflowStates) == 0 {
		return
	}
	sc := &p.overflowCommit
	defer sc.reset()

	if root != nil {
		for _, id := range t.overflowRowIDs {
			n := t.arena.resolve(id)
			if n == nil || n.flags&flagDead != 0 || nodeInInactiveOverlay(n) {
				continue
			}
			oc := n.overflowCold()
			if oc == nil || oc.state == nil {
				continue
			}
			sc.liveBindings = append(sc.liveBindings, overflowStateBinding{state: oc.state, node: n})
			if sc.liveSeen == nil {
				sc.liveSeen = make(map[*OverflowState]struct{}, min(len(t.overflowRowIDs), overflowScratchRetainCap))
			}
			sc.liveSeen[oc.state] = struct{}{}
		}
	}
	for s := range t.overflowStates {
		if _, stillLive := sc.liveSeen[s]; !stillLive {
			sc.detached = append(sc.detached, s)
		}
	}
	for _, s := range sc.detached {
		unbindOverflowStateEntry(t, s, t.overflowStates[s], &sc.notify)
	}
	if len(sc.liveBindings) > 0 && t.overflowStates == nil {
		t.overflowStates = make(map[*OverflowState]NodeID, len(sc.liveBindings))
	}
	for _, b := range sc.liveBindings {
		s, n := b.state, b.node
		s.bindApp(t.app, "OverflowRow")
		s.ownerTree = t
		s.nodeID = n.id
		t.overflowStates[s] = n.id
		next := n.overflowCold().frameCollapsed
		countChanged := len(s.collapsed) != len(next)
		listChanged := countChanged || !slices.Equal(s.collapsed, next)
		if listChanged {
			s.setCollapsed(next)
			sc.notify = append(sc.notify, overflowStateNotify{
				state:        s,
				countChanged: countChanged,
				listChanged:  true,
			})
		}
	}
	if len(t.overflowStates) == 0 {
		t.overflowStates = nil
	}
	if len(sc.notify) == 0 {
		return
	}
	emitOverflowStateNotifications(sc.notify)
	if t.app != nil {
		t.app.pendingOverflowWake = true
	}
}

func (p *framePipeline) unbindDeadOverflowStatesOnUnwind() {
	if !p.canMutateExternalOverflowState() || len(p.tree.overflowStates) == 0 {
		return
	}
	t := p.tree
	sc := &p.overflowCommit
	defer sc.reset()

	for s, oldID := range t.overflowStates {
		n := t.arena.resolve(oldID)
		if n == nil || n.flags&flagDead != 0 || nodeOverflowState(n) != s || nodeInInactiveOverlay(n) {
			sc.detached = append(sc.detached, s)
		}
	}
	for _, s := range sc.detached {
		unbindOverflowStateEntry(t, s, t.overflowStates[s], &sc.notify)
	}
	if len(t.overflowStates) == 0 {
		t.overflowStates = nil
	}
	if len(sc.notify) == 0 || t.app == nil || !t.app.isAlive() {
		return
	}
	emitOverflowStateNotifications(sc.notify)
	t.app.pendingOverflowWake = true
}

type unboundOverflowState struct {
	state       *OverflowState
	listVersion uint64
}

func (t *treeStore) unbindOverflowStatesForClose() []unboundOverflowState {
	if t == nil {
		return nil
	}
	t.overflowRowIDs = nil
	if len(t.overflowStates) == 0 {
		t.overflowStates = nil
		return nil
	}
	old := t.overflowStates
	t.overflowStates = nil
	var unbound []unboundOverflowState
	for s, oldID := range old {
		if s == nil || s.ownerTree != t || s.nodeID != oldID {
			continue
		}
		s.ownerTree = nil
		s.nodeID = 0
		if len(s.collapsed) > 0 {
			s.clearCollapsed()
			unbound = append(unbound, unboundOverflowState{
				state:       s,
				listVersion: s.listDep.src.version,
			})
		}
	}
	return unbound
}

func notifyUnboundOverflowStates(app *App, unbound []unboundOverflowState, unwinding bool) {
	if len(unbound) == 0 || app == nil || !app.isAlive() {
		return
	}
	emit := func() {
		notified := false
		for _, entry := range unbound {
			s := entry.state
			if s == nil || s.ownerApp != app || s.listDep.src.version != entry.listVersion {
				continue
			}
			s.countDep.src.notifyChanged()
			s.listDep.src.notifyChanged()
			notified = true
		}
		if notified {
			app.pendingOverflowWake = true
		}
	}
	if unwinding {
		tok := app.beginBatch()
		emit()
		app.endBatch(false, tok)
		app.flushOverflowStateWakes()
		return
	}
	app.Batch(emit)
	app.flushOverflowStateWakes()
}

func (a *App) flushOverflowStateWakes() {
	if a == nil || !a.pendingOverflowWake || !a.isAlive() ||
		a.batchDepth > 0 || a.flushingSelDepth > 0 || a.draining || !a.canFlushNow() {
		return
	}
	a.pendingOverflowWake = false
	var stack [8]*Window
	var wins []*Window
	if len(a.windows) <= len(stack) {
		wins = append(stack[:0], a.windows...)
	} else {
		wins = slices.Clone(a.windows)
	}
	for _, w := range wins {
		if !w.canWakeHost() {
			continue
		}
		if a.hasPendingPostWork() {
			w.input.wakeIfNeeded(true)
			continue
		}
		w.wakeIfNeedsNextFrame()
	}
}

var (
	_ Element      = (*OverflowRowElement)(nil)
	_ nilCheckable = (*OverflowRowElement)(nil)
	_ depNode      = (*overflowDepNode)(nil)
)
