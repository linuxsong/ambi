package core

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

const focusRingWidth float32 = 2

type paintedFocusRingTarget struct {
	nodeID NodeID
	isRoot bool
}

type frameFocusRing struct {
	target         paintedFocusRingTarget
	handoff        bool
	watchesHandles bool
}

const (
	maxPrevTabOrderRetain   = 256
	focusTabOrderMapCutover = 16
)

var (
	errInvalidFocusTarget = errors.New("core: invalid focus target")
	errNoWindowForFocus   = errors.New("core: focus operation requires a window")
)

type focusIntentKind uint8

const (
	focusIntentNone focusIntentKind = iota
	focusIntentNode
	focusIntentRef
	focusIntentBlur
)

type focusIntentSource uint8

const (
	focusSourceProgrammatic focusIntentSource = iota
	focusSourcePointer
)

type pendingFocusIntent struct {
	kind    focusIntentKind
	source  focusIntentSource
	nodeID  NodeID
	ref     *Ref
	visible bool
}

type overlayFocusEntry struct {
	overlayID          NodeID
	returnFocus        NodeID
	returnVisible      bool
	restoreFocus       bool
	isModal            bool
	triggerRef         *Ref
	triggerNode        NodeID
	triggerRovingGroup NodeID
}

type prevRovingScope struct {
	groupID       NodeID
	items         []NodeID
	lostSlot      NodeID
	lostInsertIdx int
}

// prevFocusDelegateHost records a same-layer ancestor of the pre-frame focused
// node whose focusDelegate chain ended at that node, so an overlay trigger that
// is unmounted in the same frame can still inherit the focused roving group.
type prevFocusDelegateHost struct {
	id  NodeID
	ref *Ref
}

type preFrameFocusSnapshot struct {
	hasSnapshot          bool
	tabOrder             []NodeID
	rovingScopes         []prevRovingScope
	prevFocusOverlays    []NodeID
	prevFocusedDelegates []prevFocusDelegateHost
	tabAnchor            NodeID
	tabAnchorInsertIdx   int
	prevActiveModalID    NodeID
	prevFocusedID        NodeID
	prevFocusedRef       *Ref
	focusedRestoreGroup  NodeID
}

type activeEditSession struct {
	nodeID           NodeID
	state            *TextFieldState
	onEditEnd        func(cx *Cx, ev EditEndEvent)
	editedSinceFocus bool
	readOnly         bool
	pasteEpoch       uint64
}

type deferredFocusSettlement struct {
	active             bool
	gen                uint64
	hadExplicitScroll  bool
	suppressedFocusSeq uint64
}

type pendingRovingActivateState struct {
	gen         uint64 // monotonic invalidation epoch bumped on setPendingFocus/hide/setActive(false)
	active      bool
	expectedSeq uint64
	groupID     NodeID
	targetID    NodeID
}

func (s *pendingRovingActivateState) clearPending() {
	s.active = false
	s.expectedSeq = 0
	s.groupID = 0
	s.targetID = 0
}

func (s *pendingRovingActivateState) invalidate() {
	s.gen++
	s.clearPending()
}

type focusState struct {
	nodeID                NodeID
	focusVisible          bool
	lastInputKeyboard     bool
	focusedDivHasPaste    bool
	pending               pendingFocusIntent
	pendingSeq            uint64
	pendingRovingActivate pendingRovingActivateState
	overlayStack          []overlayFocusEntry
	snap                  preFrameFocusSnapshot
	activeEdit            activeEditSession
	deferred              deferredFocusSettlement
	nextPasteEpoch        uint64
}

func nodeFocusPruned(n *RenderNode) bool {
	return n == nil || n.flags&(flagDead|flagHidden|flagDisabled|flagFocusExcluded) != 0
}

func isTabStopUnblockedByModal(n *RenderNode) bool {
	return !nodeFocusPruned(n) &&
		n.flags&flagFocusable != 0 &&
		!nodeBlockedByOwnOverlay(n)
}

func isTabStop(t *treeStore, n *RenderNode) bool {
	return isTabStopUnblockedByModal(n) && !nodeBlockedByModalOverlay(t, n)
}

func canReceiveFocusUnblockedByModal(n *RenderNode) bool {
	return !nodeFocusPruned(n) &&
		(n.flags&flagFocusable != 0 || isFocusEligibleNode(n)) &&
		!nodeBlockedByOwnOverlay(n)
}

func canReceiveFocus(t *treeStore, n *RenderNode) bool {
	return canReceiveFocusUnblockedByModal(n) && !nodeBlockedByModalOverlay(t, n)
}

type focusDelegateTrace struct {
	// terminal is the deepest live same-layer node reached along focusDelegate
	// links (starting at the input node). It is preserved even when the node or
	// an intermediate host is pruned/blocked so roving-group fallback can still
	// locate the logical owner.
	terminal *RenderNode
	// focusable is the final node eligible to receive focus under the caller's
	// modal check policy, or nil when delegation fails or any node on the path
	// is pruned/blocked.
	focusable *RenderNode
}

func nodeFocusDelegate(n *RenderNode) *Ref {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return nil
	}
	return n.cold.interact.focusDelegate
}

// traceFocusDelegate follows focusDelegate links from n. A node that can itself
// receive focus always wins over its delegate. Once any node on the path is
// pruned or blocked, the trace keeps walking to locate terminal but can no
// longer produce a focusable result.
func traceFocusDelegate(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID, checkModal bool) focusDelegateTrace {
	if t == nil || n == nil || n.flags&flagDead != 0 {
		return focusDelegateTrace{}
	}
	blocked := false
	terminal := n
	for cur := n; cur != nil; {
		terminal = cur
		if !blocked {
			ok := canReceiveFocusUnblockedByModal(cur)
			if ok && checkModal {
				ok = !nodeBlockedByModalOverlay(t, cur)
			}
			if ok {
				return focusDelegateTrace{terminal: cur, focusable: cur}
			}
			if nodeFocusPruned(cur) || nodeBlockedByOwnOverlay(cur) || (checkModal && nodeBlockedByModalOverlay(t, cur)) {
				blocked = true
			}
		}
		delegate := nodeFocusDelegate(cur)
		if delegate == nil {
			break
		}
		next := t.arena.resolve(lookupTreeRef(t, delegate, resolveRef))
		if next == nil || next.flags&flagDead != 0 || !isStrictSameLayerDescendant(next, cur) {
			break
		}
		cur = next
	}
	return focusDelegateTrace{terminal: terminal}
}

func resolveFocusTarget(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	return traceFocusDelegate(t, n, resolveRef, true).focusable
}

func resolveFocusTargetUnblockedByModal(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	return traceFocusDelegate(t, n, resolveRef, false).focusable
}

// resolveTriggerRovingOwner resolves the current roving-group restore owner for
// an overlay trigger node, following focusDelegate links.
func resolveTriggerRovingOwner(t *treeStore, trig *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	tr := traceFocusDelegate(t, trig, resolveRef, false)
	if tr.terminal == nil {
		return nil
	}
	return rovingRestoreOwner(tr.terminal)
}

func isFullKeyboardAccessEnabled(t *treeStore) bool {
	return t.app == nil || t.app.effectiveFullKeyboardAccess()
}

func isNodeSemanticallyEditable(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.semantics != nil && n.cold.semantics.spec.editable
}

func isNodeFKAExempt(n *RenderNode) bool {
	if n.kind == kindEditableText {
		return true
	}
	switch exportSemanticRole(n) {
	case RoleComboBox:
		return isNodeSemanticallyEditable(n)
	case RoleTextField, RoleSearchBox, RoleSpinButton,
		RoleDateField, RoleTimeField, RoleDateRangeField, RoleWebView,
		RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid, RoleGrid,
		RoleListItem, RoleRow, RoleOption, RoleTreeItem, RoleGridCell, RoleCell:
		return true
	case RoleButton, RoleCheckbox, RoleSwitch, RoleRadio, RoleSlider,
		RoleLink, RoleColorWell, RoleTab,
		RoleMenuItem, RoleMenuItemCheckbox, RoleMenuItemRadio,
		RoleTabList, RoleToolbar, RoleRadioGroup, RoleMenu, RoleMenuBar:
		return false
	default:
	}
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		switch exportSemanticRole(cur) {
		case RoleTabList, RoleToolbar, RoleRadioGroup, RoleMenu, RoleMenuBar:
			return false
		case RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid, RoleGrid:
			return true
		default:
		}
	}
	return false
}

func resolveTabStopForFKAWithLookup(t *treeStore, stopID NodeID, resolveRef func(*Ref) NodeID) NodeID {
	n := t.arena.resolve(stopID)
	if n == nil {
		return 0
	}
	if isFullKeyboardAccessEnabled(t) || isNodeFKAExempt(n) {
		return stopID
	}
	if owner := rovingTabOwner(n); owner != nil {
		if fallback := rovingStopForFKAWithLookup(t, owner, resolveRef); fallback != nil {
			return fallback.id
		}
	}
	return 0
}

func resolveTabStopForFKA(t *treeStore, stopID NodeID) NodeID {
	return resolveTabStopForFKAWithLookup(t, stopID, nil)
}

type effectiveTabStops struct {
	stops       []NodeID
	anchorIdx   int
	anchorExact bool
}

func buildEffectiveTabStops(stops []NodeID, matchedIdx, insertIdx int) effectiveTabStops {
	if len(stops) == 0 {
		return effectiveTabStops{stops: stops, anchorIdx: -1}
	}
	if matchedIdx >= 0 {
		return effectiveTabStops{stops: stops, anchorIdx: matchedIdx, anchorExact: true}
	}
	if insertIdx >= 0 {
		return effectiveTabStops{stops: stops, anchorIdx: insertIdx, anchorExact: false}
	}
	return effectiveTabStops{stops: stops, anchorIdx: -1}
}

func collectEffectiveTabStopsForAnchor(
	t *treeStore,
	root *RenderNode,
	anchorID NodeID,
	dst []NodeID,
	resolveRef func(*Ref) NodeID,
) effectiveTabStops {
	if t == nil {
		return effectiveTabStops{stops: dst, anchorIdx: -1}
	}
	filterFKA := !isFullKeyboardAccessEnabled(t)
	stops, matchedIdx, insertIdx := collectTabStopsWithCursorMode(t, root, anchorID, dst, resolveRef, filterFKA)
	return buildEffectiveTabStops(stops, matchedIdx, insertIdx)
}

func collectEffectiveTabStopsWithLookup(t *treeStore, root *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	return collectEffectiveTabStopsForAnchor(t, root, 0, dst, resolveRef).stops
}

func collectEligibleTabStops(t *treeStore, dst []NodeID) []NodeID {
	return collectEffectiveTabStopsWithLookup(t, t.rootNode(), dst, nil)
}

func collectEffectiveOverlayOwnTabStops(t *treeStore, ovNode *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	if t == nil || ovNode == nil {
		return dst
	}
	return collectOverlayOwnTabStopsWithMode(t, ovNode, dst, resolveRef, !isFullKeyboardAccessEnabled(t))
}

type overlayTabPlanEntry struct {
	ovID                   NodeID
	ovNode                 *RenderNode
	insertAfter            NodeID
	insertAfterHostOverlay NodeID
	emitted                bool
}

type overlayTabPlan struct {
	entries [maxActiveOverlays]overlayTabPlanEntry
	count   int
}

func (p *overlayTabPlan) findIndex(ovID NodeID) int {
	if !ovID.Valid() {
		return -1
	}
	for i := range p.count {
		if p.entries[i].ovID == ovID {
			return i
		}
	}
	return -1
}

// cycleOrRootEntry walks insertAfterHostOverlay links from startIdx to locate
// either the highest unemitted ancestor overlay or the lowest-index entry on a
// dependency cycle so cycles and their branch overlays emit in deterministic
// declaration order.
func (p *overlayTabPlan) cycleOrRootEntry(startIdx int) int {
	cur := startIdx
	inCycle := false
	for range p.count {
		next := p.findIndex(p.entries[cur].insertAfterHostOverlay)
		if next < 0 || p.entries[next].emitted {
			return cur
		}
		cur = next
		inCycle = true
	}
	if !inCycle {
		return cur
	}
	minIdx := cur
	walk := cur
	for range p.count {
		next := p.findIndex(p.entries[walk].insertAfterHostOverlay)
		if next < 0 || p.entries[next].emitted {
			break
		}
		walk = next
		if walk < minIdx {
			minIdx = walk
		}
		if walk == cur {
			break
		}
	}
	return minIdx
}

func resolveOverlayTabAnchorNode(t *treeStore, ovNode *RenderNode) *RenderNode {
	return resolveOverlayTabAnchorNodeWithLookup(t, ovNode, nil)
}

func resolveOverlayTabAnchorNodeWithLookup(t *treeStore, ovNode *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if t == nil || ovNode == nil {
		return nil
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return nil
	}
	spec := ov.spec
	if spec.hasPosition || spec.hasAnchorRect {
		return nil
	}
	var target *RenderNode
	if spec.anchorNode != 0 {
		targetID := spec.anchorNode
		if t.arena.isVerifyArena {
			rid, ok := t.verifyMainToRef[spec.anchorNode]
			if !ok {
				return nil
			}
			targetID = rid
		}
		target = t.arena.resolve(targetID)
	} else if spec.anchorRef != nil {
		target = t.arena.resolve(lookupTreeRef(t, spec.anchorRef, resolveRef))
	} else {
		for cur := ovNode.parentPtr; cur != nil; cur = cur.parentPtr {
			if cur.isOverlayHost() {
				return nil
			}
			if !cur.isTransparentHost() {
				target = cur
				break
			}
		}
	}
	if target == nil || target.isOverlayHost() || isDescendantOrSelf(target, ovNode) {
		return nil
	}
	return target
}

func buildOverlayTabPlan(t *treeStore, plan *overlayTabPlan, modalFilter *RenderNode, resolveRef func(*Ref) NodeID) {
	for _, id := range t.overlays {
		if plan.count >= len(plan.entries) {
			break
		}
		if modalFilter != nil && id == modalFilter.id {
			continue
		}
		ovNode := t.arena.resolve(id)
		if !isOverlayFocusInteractive(t, ovNode) {
			continue
		}
		if modalFilter != nil {
			ov := ovNode.overlayCold()
			if !overlayInModalInteractionScope(ov, modalFilter.id) {
				continue
			}
		}
		insertAfterNode := resolveOverlayTriggerNodeWithLookup(t, ovNode, resolveRef)
		if insertAfterNode == nil {
			if resolveRef == nil {
				insertAfterNode = resolveOverlayTabAnchorNode(t, ovNode)
			} else {
				insertAfterNode = resolveOverlayTabAnchorNodeWithLookup(t, ovNode, resolveRef)
			}
		}
		var insertAfter NodeID
		var insertAfterHost NodeID
		if !nodeFocusPruned(insertAfterNode) &&
			!nodeBlockedByOverlay(t, insertAfterNode) {
			if owner := rovingTabOwner(insertAfterNode); owner != nil {
				insertAfterNode = owner
			}
			insertAfter = insertAfterNode.id
			insertAfterHost = enclosingOverlayID(insertAfterNode)
		}
		plan.entries[plan.count] = overlayTabPlanEntry{
			ovID:                   id,
			ovNode:                 ovNode,
			insertAfter:            insertAfter,
			insertAfterHostOverlay: insertAfterHost,
		}
		plan.count++
	}
}

type tabStopCursorCollector struct {
	stops      []NodeID
	cursorID   NodeID
	cursorNode *RenderNode
	matchedIdx int
	insertIdx  int
	filterFKA  bool
}

func (c *tabStopCursorCollector) rovingStop(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if c.filterFKA {
		return rovingStopForFKAWithLookup(t, n, resolveRef)
	}
	return rovingStopWithLookup(t, n, resolveRef)
}

func (c *tabStopCursorCollector) visitRoving(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID) {
	stop := c.rovingStop(t, n, resolveRef)
	if stop != nil {
		if c.cursorID.Valid() && c.matchedIdx < 0 &&
			(stop.id == c.cursorID || (c.cursorNode != nil && isSameLayerDescendantOrSelf(c.cursorNode, n))) {
			c.matchedIdx = len(c.stops)
		}
		c.stops = append(c.stops, stop.id)
		return
	}
	if c.cursorID.Valid() && c.matchedIdx < 0 && c.insertIdx < 0 &&
		c.cursorNode != nil && isSameLayerDescendantOrSelf(c.cursorNode, n) {
		c.insertIdx = len(c.stops)
	}
}

func (c *tabStopCursorCollector) visitNode(t *treeStore, n *RenderNode) {
	if isTabStop(t, n) && (!c.filterFKA || isNodeFKAExempt(n)) {
		if c.cursorID.Valid() && n.id == c.cursorID && c.matchedIdx < 0 {
			c.matchedIdx = len(c.stops)
		}
		c.stops = append(c.stops, n.id)
		return
	}
	if c.cursorID.Valid() && n.id == c.cursorID && c.matchedIdx < 0 && c.insertIdx < 0 {
		c.insertIdx = len(c.stops)
	}
}

func collectAllTabStops(t *treeStore, root *RenderNode, dst []NodeID) []NodeID {
	return collectAllTabStopsWithLookup(t, root, dst, nil)
}

func collectAllTabStopsWithLookup(t *treeStore, root *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	stops, _, _ := collectAllTabStopsWithCursorLookup(t, root, 0, dst, resolveRef)
	return stops
}

func collectAllTabStopsWithCursorLookup(t *treeStore, root *RenderNode, cursorID NodeID, dst []NodeID, resolveRef func(*Ref) NodeID) (stops []NodeID, matchedIdx, insertIdx int) {
	return collectTabStopsWithCursorMode(t, root, cursorID, dst, resolveRef, false)
}

func collectTabStopsWithCursorMode(
	t *treeStore,
	root *RenderNode,
	cursorID NodeID,
	dst []NodeID,
	resolveRef func(*Ref) NodeID,
	filterFKA bool,
) (stops []NodeID, matchedIdx, insertIdx int) {
	if t == nil {
		return dst, -1, -1
	}
	c := tabStopCursorCollector{
		stops:      dst,
		cursorID:   cursorID,
		matchedIdx: -1,
		insertIdx:  -1,
		filterFKA:  filterFKA,
	}
	if cursorID.Valid() {
		c.cursorNode = t.arena.resolve(cursorID)
	}
	if topModal := activeModalNode(t); topModal != nil {
		collectModalTabStopsCursor(t, topModal, &c, resolveRef)
		return c.stops, c.matchedIdx, c.insertIdx
	}
	if len(t.overlays) == 0 {
		collectTabStopsCursor(t, root, &c, resolveRef)
		return c.stops, c.matchedIdx, c.insertIdx
	}
	collectTabStopsWithPlanCursor(t, root, &c, resolveRef)
	return c.stops, c.matchedIdx, c.insertIdx
}

func emitRemainingPlanOverlays(t *treeStore, plan *overlayTabPlan, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	c := tabStopCursorCollector{stops: dst, matchedIdx: -1, insertIdx: -1}
	emitRemainingPlanOverlaysCursor(t, plan, &c, resolveRef)
	return c.stops
}

func emitRemainingPlanOverlaysCursor(t *treeStore, plan *overlayTabPlan, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	// Pass 1: emit remaining overlays without an active in-plan host overlay.
	for i := range plan.count {
		if plan.entries[i].emitted {
			continue
		}
		hostID := plan.entries[i].insertAfterHostOverlay
		if hostID == 0 || plan.findIndex(hostID) < 0 {
			emitPlanOverlayCursor(t, i, plan, c, resolveRef)
		}
	}
	// Pass 2: emit any cycle-hosted or unreachable branch overlays deterministically.
	for i := range plan.count {
		if plan.entries[i].emitted {
			continue
		}
		entryIdx := plan.cycleOrRootEntry(i)
		emitPlanOverlayCursor(t, entryIdx, plan, c, resolveRef)
		if !plan.entries[i].emitted {
			emitPlanOverlayCursor(t, i, plan, c, resolveRef)
		}
	}
}

func collectModalTabStopsCursor(t *treeStore, topModal *RenderNode, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	var plan overlayTabPlan
	buildOverlayTabPlan(t, &plan, topModal, resolveRef)
	for _, ch := range topModal.children {
		collectTabStopsWithPlanNodeCursor(t, ch, &plan, c, resolveRef)
	}
	emitRemainingPlanOverlaysCursor(t, &plan, c, resolveRef)
}

func collectTabStopsWithPlanCursor(t *treeStore, root *RenderNode, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	var plan overlayTabPlan
	buildOverlayTabPlan(t, &plan, nil, resolveRef)
	if plan.count == 0 {
		collectTabStopsCursor(t, root, c, resolveRef)
		return
	}
	collectTabStopsWithPlanNodeCursor(t, root, &plan, c, resolveRef)
	emitRemainingPlanOverlaysCursor(t, &plan, c, resolveRef)
}

func skipFocusTraversalNode(n *RenderNode) bool {
	return nodeFocusPruned(n) || n.isOverlayHost()
}

func collectRovingGroupWithExcludesCursor(
	t *treeStore,
	g *RenderNode,
	plan *overlayTabPlan,
	c *tabStopCursorCollector,
	resolveRef func(*Ref) NodeID,
) {
	stop := c.rovingStop(t, g, resolveRef)
	cursorInStrictGroup := c.cursorID.Valid() &&
		c.matchedIdx < 0 &&
		c.cursorNode != nil &&
		isStrictRovingDescendant(c.cursorNode, g)
	stopEmitted := false
	emitStop := func() {
		if stop == nil || stopEmitted {
			return
		}
		stopEmitted = true
		if cursorInStrictGroup {
			c.matchedIdx = len(c.stops)
		}
		c.stops = append(c.stops, stop.id)
	}
	var walk func(cur *RenderNode)
	walk = func(cur *RenderNode) {
		if skipFocusTraversalNode(cur) {
			return
		}
		if cur != g && cur.flags&flagRovingExcluded != 0 {
			if plan != nil {
				collectTabStopsWithPlanNodeCursor(t, cur, plan, c, resolveRef)
			} else {
				collectTabStopsCursor(t, cur, c, resolveRef)
			}
			return
		}
		if cur != g && isActiveRovingGroup(cur) {
			// Preserve subgroup encapsulation: never descend into an ordinary active subgroup.
			if stop != nil && isStrictRovingDescendant(stop, cur) {
				emitStop()
			}
			if c.cursorID.Valid() && c.matchedIdx < 0 && c.insertIdx < 0 &&
				c.cursorNode != nil && isSameLayerDescendantOrSelf(c.cursorNode, cur) {
				c.insertIdx = len(c.stops)
			}
			return
		}
		if stop != nil && cur == stop {
			emitStop()
		} else if stop == nil && cursorInStrictGroup && c.insertIdx < 0 && cur == c.cursorNode {
			c.insertIdx = len(c.stops)
		}
		for _, ch := range cur.children {
			walk(ch)
		}
	}
	walk(g)
	if plan != nil {
		emitPlanOverlaysAfterCursor(t, g.id, plan, c, resolveRef)
	}
}

func collectTabStopsWithPlanNodeCursor(t *treeStore, n *RenderNode, plan *overlayTabPlan, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	if skipFocusTraversalNode(n) {
		return
	}
	if isActiveRovingGroup(n) {
		if rovingHasExcludedDescendant(n) {
			collectRovingGroupWithExcludesCursor(t, n, plan, c, resolveRef)
			return
		}
		c.visitRoving(t, n, resolveRef)
		emitPlanOverlaysAfterCursor(t, n.id, plan, c, resolveRef)
		return
	}
	c.visitNode(t, n)
	for _, ch := range n.children {
		collectTabStopsWithPlanNodeCursor(t, ch, plan, c, resolveRef)
	}
	emitPlanOverlaysAfterCursor(t, n.id, plan, c, resolveRef)
}

func emitPlanOverlaysAfterCursor(t *treeStore, afterID NodeID, plan *overlayTabPlan, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	for i := range plan.count {
		if !plan.entries[i].emitted && plan.entries[i].insertAfter == afterID {
			emitPlanOverlayCursor(t, i, plan, c, resolveRef)
		}
	}
}

func emitPlanOverlayCursor(t *treeStore, idx int, plan *overlayTabPlan, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	e := &plan.entries[idx]
	if e.emitted {
		return
	}
	e.emitted = true
	for _, ch := range e.ovNode.children {
		collectTabStopsWithPlanNodeCursor(t, ch, plan, c, resolveRef)
	}
}

func collectOverlayOwnTabStops(t *treeStore, ovNode *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	return collectOverlayOwnTabStopsWithMode(t, ovNode, dst, resolveRef, false)
}

func collectOverlayOwnTabStopsWithMode(t *treeStore, ovNode *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID, filterFKA bool) []NodeID {
	if t == nil || ovNode == nil {
		return dst
	}
	c := tabStopCursorCollector{
		stops:      dst,
		matchedIdx: -1,
		insertIdx:  -1,
		filterFKA:  filterFKA,
	}
	for _, ch := range ovNode.children {
		collectTabStopsCursor(t, ch, &c, resolveRef)
	}
	return c.stops
}

func collectTabStopsCursor(t *treeStore, n *RenderNode, c *tabStopCursorCollector, resolveRef func(*Ref) NodeID) {
	if skipFocusTraversalNode(n) {
		return
	}
	if isActiveRovingGroup(n) {
		if rovingHasExcludedDescendant(n) {
			collectRovingGroupWithExcludesCursor(t, n, nil, c, resolveRef)
			return
		}
		c.visitRoving(t, n, resolveRef)
		return
	}
	c.visitNode(t, n)
	for _, ch := range n.children {
		collectTabStopsCursor(t, ch, c, resolveRef)
	}
}

func sortOverlayIDsByPriority(tree *treeStore, ids []NodeID) {
	for i := 1; i < len(ids); i++ {
		curID := ids[i]
		curNode := tree.arena.resolve(curID)
		curIdx := indexOfNodeID(tree.overlays, curID)
		pos := i
		for pos > 0 {
			prevID := ids[pos-1]
			prevNode := tree.arena.resolve(prevID)
			prevIdx := indexOfNodeID(tree.overlays, prevID)
			if !overlayHigherPriority(curNode, prevNode, curIdx, prevIdx) {
				break
			}
			ids[pos] = prevID
			pos--
		}
		ids[pos] = curID
	}
}

// appendFocusDelegateHosts appends every same-layer ancestor of focused whose
// focusDelegate chain terminates at focused.
func appendFocusDelegateHosts(tree *treeStore, focused *RenderNode, dst []prevFocusDelegateHost) []prevFocusDelegateHost {
	for cur := focused.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if nodeFocusDelegate(cur) == nil {
			continue
		}
		if tr := traceFocusDelegate(tree, cur, nil, false); tr.terminal == focused {
			dst = append(dst, prevFocusDelegateHost{id: cur.id, ref: cur.cold.ref})
		}
	}
	return dst
}

func fillPreFrameFocusSnapshot(w *Window, tree *treeStore, dst *preFrameFocusSnapshot) {
	if w == nil || tree == nil || dst == nil {
		return
	}
	if w.focus.nodeID == 0 && !tree.activeModalID.Valid() {
		clear(dst.tabOrder)
		clear(dst.rovingScopes)
		clear(dst.prevFocusOverlays)
		clear(dst.prevFocusedDelegates)
		*dst = preFrameFocusSnapshot{
			tabOrder:             dst.tabOrder[:0],
			rovingScopes:         dst.rovingScopes[:0],
			prevFocusOverlays:    dst.prevFocusOverlays[:0],
			prevFocusedDelegates: dst.prevFocusedDelegates[:0],
			tabAnchorInsertIdx:   -1,
		}
		return
	}
	dst.prevActiveModalID = tree.activeModalID
	dst.tabAnchorInsertIdx = -1
	dst.prevFocusedID = 0
	dst.prevFocusedRef = nil
	dst.focusedRestoreGroup = 0
	clear(dst.prevFocusedDelegates)
	dst.prevFocusedDelegates = dst.prevFocusedDelegates[:0]
	if w.focus.nodeID != 0 {
		focused := tree.arena.resolve(w.focus.nodeID)
		dst.prevFocusedID = w.focus.nodeID
		if focused != nil && focused.cold != nil {
			dst.prevFocusedRef = focused.cold.ref
		}
		if owner := rovingRestoreOwner(focused); owner != nil {
			dst.focusedRestoreGroup = owner.id
			dst.prevFocusedDelegates = appendFocusDelegateHosts(tree, focused, dst.prevFocusedDelegates)
		}
		dst.tabAnchor = w.focus.nodeID
		if owner := rovingTabOwner(focused); owner != nil {
			if stop := effectiveRovingStopWithLookup(tree, owner, nil); stop != nil {
				dst.tabAnchor = stop.id
			}
		}
		eff := collectEffectiveTabStopsForAnchor(tree, tree.rootNode(), dst.tabAnchor, dst.tabOrder[:0], nil)
		dst.tabOrder = eff.stops
		if eff.anchorIdx >= 0 && !eff.anchorExact {
			dst.tabAnchorInsertIdx = eff.anchorIdx
		}
		dst.rovingScopes = capturePreFrameRovingScopes(tree, focused, dst.rovingScopes[:0])
		var ovBuf [maxActiveOverlays]NodeID
		dst.prevFocusOverlays = append(dst.prevFocusOverlays[:0], walkOverlayAncestors(tree, focused, &ovBuf)...)
		if len(dst.prevFocusOverlays) > 2 {
			sortOverlayIDsByPriority(tree, dst.prevFocusOverlays[1:])
		}
	}
	dst.hasSnapshot = true
}

func (w *Window) ensurePreFrameFocusSnapshot(tree *treeStore) {
	if w == nil || tree == nil || (w.focus.nodeID == 0 && !tree.activeModalID.Valid()) || w.focus.snap.hasSnapshot {
		return
	}
	fillPreFrameFocusSnapshot(w, tree, &w.focus.snap)
}

func (w *Window) releasePreFrameFocusSnapshot() {
	s := &w.focus.snap
	s.hasSnapshot = false
	s.tabAnchor = 0
	s.tabAnchorInsertIdx = -1
	s.prevActiveModalID = 0
	s.prevFocusedID = 0
	s.prevFocusedRef = nil
	s.focusedRestoreGroup = 0
	if cap(s.tabOrder) > maxPrevTabOrderRetain {
		s.tabOrder = nil
	} else {
		s.tabOrder = s.tabOrder[:0]
	}
	clear(s.rovingScopes)
	if cap(s.rovingScopes) > maxPrevTabOrderRetain {
		s.rovingScopes = nil
	} else {
		s.rovingScopes = s.rovingScopes[:0]
	}
	clear(s.prevFocusOverlays)
	s.prevFocusOverlays = s.prevFocusOverlays[:0]
	clear(s.prevFocusedDelegates)
	if cap(s.prevFocusedDelegates) > maxPrevTabOrderRetain {
		s.prevFocusedDelegates = nil
	} else {
		s.prevFocusedDelegates = s.prevFocusedDelegates[:0]
	}
}

func findOverlayFocusEntryIn(stack []overlayFocusEntry, ovID NodeID) (overlayFocusEntry, bool) {
	for i := range stack {
		if stack[i].overlayID == ovID {
			return stack[i], true
		}
	}
	return overlayFocusEntry{}, false
}

func recoverLostFocusFromSnapshot(tree *treeStore, root *RenderNode, snap *preFrameFocusSnapshot, stack []overlayFocusEntry, resolveRef func(*Ref) NodeID) NodeID {
	for _, sc := range snap.rovingScopes {
		g := tree.arena.resolve(sc.groupID)
		if !isActiveRovingGroup(g) {
			continue
		}
		var curBuf [32]NodeID
		curItems := collectRovingSlotIDs(tree, g, g, curBuf[:0], resolveRef)
		if len(curItems) == 0 {
			continue
		}
		return recoverSequentialNeighborAt(sc.items, curItems, sc.lostSlot, sc.lostInsertIdx)
	}
	for _, ovID := range snap.prevFocusOverlays {
		if cand := recoverLostFocusInOverlayFromSnapshot(tree, snap, ovID, stack, resolveRef); cand != 0 {
			return cand
		}
	}
	var curBuf [32]NodeID
	curOrder := collectEffectiveTabStopsWithLookup(tree, root, curBuf[:0], resolveRef)
	return recoverSequentialNeighborAt(snap.tabOrder, curOrder, snap.tabAnchor, snap.tabAnchorInsertIdx)
}

func recoverLostFocusInOverlayFromSnapshot(tree *treeStore, snap *preFrameFocusSnapshot, ovID NodeID, stack []overlayFocusEntry, resolveRef func(*Ref) NodeID) NodeID {
	ovNode := tree.arena.resolve(ovID)
	if !isOverlayFocusInteractive(tree, ovNode) {
		return 0
	}
	var curBuf [32]NodeID
	layerStops := collectEffectiveOverlayOwnTabStops(tree, ovNode, curBuf[:0], resolveRef)
	if len(layerStops) > 0 {
		return recoverSequentialNeighborAt(snap.tabOrder, layerStops, snap.tabAnchor, snap.tabAnchorInsertIdx)
	}
	if entry, ok := findOverlayFocusEntryIn(stack, ovID); ok {
		if cand, _ := resolveOverlayRestoreCandidate(tree, entry, resolveRef); cand != 0 {
			return cand
		}
	}
	return 0
}

func (w *Window) hasPendingFocusSettlement() bool {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return false
	}
	if w.focus.pending.kind != focusIntentNone || w.focus.deferred.active {
		return true
	}
	if w.focus.nodeID == 0 {
		return false
	}
	return !canReceiveFocus(w.pipeline.tree, w.pipeline.tree.arena.resolve(w.focus.nodeID))
}

func indexOfNodeID(order []NodeID, target NodeID) int {
	for i, id := range order {
		if id == target {
			return i
		}
	}
	return -1
}

// recoverSequentialNeighbor implements ADR-100 §4.4 sequential neighbor fallback:
// find the nearest predecessor before lost in prevOrder that still exists in curOrder,
// choose the slot immediately after it (clamping to the last item when at the end),
// or fall back to curOrder[0] when no predecessor remains.
func recoverSequentialNeighbor(prevOrder, curOrder []NodeID, lost NodeID) NodeID {
	return recoverSequentialNeighborAt(prevOrder, curOrder, lost, -1)
}

// recoverSequentialNeighborAt generalizes recoverSequentialNeighbor to support
// non-tab-stop focused nodes whose pre-frame ordered gap is recorded in insertIdx.
func recoverSequentialNeighborAt(prevOrder, curOrder []NodeID, lost NodeID, insertIdx int) NodeID {
	if len(curOrder) == 0 {
		return 0
	}
	anchorIdx := indexOfNodeID(prevOrder, lost)
	if anchorIdx < 0 {
		if insertIdx < 0 {
			return curOrder[0]
		}
		anchorIdx = min(insertIdx, len(prevOrder))
	}
	var curIdx map[NodeID]int
	if len(curOrder) > focusTabOrderMapCutover {
		curIdx = make(map[NodeID]int, len(curOrder))
		for i, id := range curOrder {
			curIdx[id] = i
		}
	}
	k := 0
	for j := anchorIdx - 1; j >= 0; j-- {
		pred := prevOrder[j]
		pos := -1
		if curIdx != nil {
			if idx, ok := curIdx[pred]; ok {
				pos = idx
			}
		} else {
			pos = indexOfNodeID(curOrder, pred)
		}
		if pos >= 0 {
			k = pos + 1
			break
		}
	}
	if k >= len(curOrder) {
		k = len(curOrder) - 1
	}
	return curOrder[k]
}

func resolveFocusIntentPlan(
	tree *treeStore,
	intent pendingFocusIntent,
	startFocus NodeID,
	startVisible bool,
	resolveRef func(*Ref) NodeID,
	reportInvalid func(error),
) (NodeID, bool, bool) {
	switch intent.kind {
	case focusIntentBlur:
		return 0, false, true
	case focusIntentNode:
		if target := resolveFocusTarget(tree, tree.arena.resolve(intent.nodeID), resolveRef); target != nil {
			return target.id, intent.visible, true
		}
		if reportInvalid != nil && intent.source == focusSourceProgrammatic {
			reportInvalid(fmt.Errorf("%w: node %d", errInvalidFocusTarget, intent.nodeID))
		}
		return startFocus, startVisible, false
	case focusIntentRef:
		var targetID NodeID
		if intent.ref != nil {
			targetID = lookupTreeRef(tree, intent.ref, resolveRef)
		}
		if target := resolveFocusTarget(tree, tree.arena.resolve(targetID), resolveRef); target != nil {
			return target.id, intent.visible, true
		}
		if reportInvalid != nil && intent.source == focusSourceProgrammatic {
			reportInvalid(fmt.Errorf("%w: ref resolved to node %d", errInvalidFocusTarget, targetID))
		}
		return startFocus, startVisible, false
	default:
		return startFocus, startVisible, false
	}
}

func triggerRefMatchesSnapshot(snap *preFrameFocusSnapshot, triggerRef *Ref) bool {
	if snap == nil || triggerRef == nil {
		return false
	}
	if triggerRef == snap.prevFocusedRef {
		return true
	}
	for _, d := range snap.prevFocusedDelegates {
		if d.ref != nil && triggerRef == d.ref {
			return true
		}
	}
	return false
}

func snapshotMatchesNodeID(snap *preFrameFocusSnapshot, id NodeID) bool {
	if snap == nil || !id.Valid() {
		return false
	}
	if snap.prevFocusedID.Valid() && snap.prevFocusedID == id {
		return true
	}
	for _, d := range snap.prevFocusedDelegates {
		if d.id.Valid() && d.id == id {
			return true
		}
	}
	return false
}

// triggerNodeMatchesSnapshot reports whether a numeric triggerNode matches the
// pre-frame focused node or one of its delegate hosts. When a verification
// arena clones a tree whose trigger node was already dead before the clone,
// normalizeTriggerNodeID cannot map it and falls back to the frozen main-tree
// snapshot so main and Oracle capture identical roving groups.
func triggerNodeMatchesSnapshot(t *treeStore, snap *preFrameFocusSnapshot, triggerNode NodeID) bool {
	if snap == nil || !triggerNode.Valid() {
		return false
	}
	if t == nil || !t.arena.isVerifyArena {
		return snapshotMatchesNodeID(snap, triggerNode)
	}
	if tid, ok := normalizeTriggerNodeID(t, triggerNode); ok {
		return snapshotMatchesNodeID(snap, tid)
	}
	if t.verifyHasFocusInput && snap == &t.verifyFocusInput.snap {
		return snapshotMatchesNodeID(&t.verifyMainFocusInput.snap, triggerNode)
	}
	return false
}

func captureOverlayTriggerRovingGroup(
	t *treeStore,
	triggerRef *Ref,
	triggerNode NodeID,
	ovNode *RenderNode,
	snap *preFrameFocusSnapshot,
	resolveRef func(*Ref) NodeID,
) NodeID {
	trig, status := resolveOverlayTriggerOriginNodeStatus(t, triggerRef, triggerNode, ovNode, resolveRef)
	switch status {
	case triggerResolved:
		owner := resolveTriggerRovingOwner(t, trig, resolveRef)
		if owner != nil {
			return owner.id
		}
		return 0
	case triggerRejected:
		return 0
	case triggerMissing:
	}
	if snap != nil && snap.hasSnapshot && snap.focusedRestoreGroup.Valid() {
		var matched bool
		if triggerRef != nil {
			matched = triggerRefMatchesSnapshot(snap, triggerRef)
		} else {
			matched = triggerNodeMatchesSnapshot(t, snap, triggerNode)
		}
		if matched {
			if g := t.arena.resolve(snap.focusedRestoreGroup); isActiveRovingGroup(g) {
				return g.id
			}
		}
	}
	return 0
}

func refreshOverlayTriggerRovingGroup(t *treeStore, e overlayFocusEntry, ovNode *RenderNode, specChanged bool, resolveRef func(*Ref) NodeID) NodeID {
	trig, status := resolveOverlayTriggerOriginNodeStatus(t, e.triggerRef, e.triggerNode, ovNode, resolveRef)
	switch status {
	case triggerResolved:
		if owner := resolveTriggerRovingOwner(t, trig, resolveRef); owner != nil {
			return owner.id
		}
		return 0
	case triggerRejected:
		return 0
	default:
		if specChanged {
			return 0
		}
		return e.triggerRovingGroup
	}
}

func resolveOverlayRestoreCandidate(t *treeStore, e overlayFocusEntry, resolveRef func(*Ref) NodeID) (NodeID, bool) {
	if t == nil {
		return 0, false
	}
	ovNode := t.arena.resolve(e.overlayID)
	specChanged := false
	if ovNode != nil {
		if ov := ovNode.overlayCold(); ov != nil {
			specChanged = e.triggerRef != ov.spec.triggerRef || e.triggerNode != ov.spec.triggerNode
			e.triggerRef = ov.spec.triggerRef
			e.triggerNode = ov.spec.triggerNode
		}
	}
	if e.triggerRef != nil || e.triggerNode != 0 {
		trig := resolveTriggerTargetNode(t, e.triggerRef, e.triggerNode, ovNode, resolveRef)
		tr := traceFocusDelegate(t, trig, resolveRef, true)
		if tr.focusable != nil {
			return tr.focusable.id, e.returnVisible
		}
		if tr.terminal != nil {
			if owner := rovingRestoreOwner(tr.terminal); owner != nil {
				if stop := rovingStopWithLookup(t, owner, resolveRef); canReceiveFocus(t, stop) {
					return stop.id, e.returnVisible
				}
			}
		}
		e.triggerRovingGroup = refreshOverlayTriggerRovingGroup(t, e, ovNode, specChanged, resolveRef)
		if e.triggerRovingGroup.Valid() {
			if g := t.arena.resolve(e.triggerRovingGroup); isActiveRovingGroup(g) {
				if stop := rovingStopWithLookup(t, g, resolveRef); canReceiveFocus(t, stop) {
					return stop.id, e.returnVisible
				}
			}
		}
	}
	if e.returnFocus.Valid() {
		if target := resolveFocusTarget(t, t.arena.resolve(e.returnFocus), resolveRef); target != nil {
			return target.id, e.returnVisible
		}
	}
	return 0, false
}

func overlayFocusCandidateMatches(t *treeStore, n *RenderNode, tabStopOnly bool) bool {
	if tabStopOnly {
		return isTabStop(t, n)
	}
	return canReceiveFocus(t, n)
}

func firstOverlayFocusInRovingGroup(t *treeStore, g *RenderNode, resolveRef func(*Ref) NodeID, tabStopOnly bool) NodeID {
	stop := rovingStopWithLookup(t, g, resolveRef)
	if !rovingHasExcludedDescendant(g) {
		if stop != nil && overlayFocusCandidateMatches(t, stop, tabStopOnly) {
			return stop.id
		}
		return 0
	}
	var walk func(cur *RenderNode) NodeID
	walk = func(cur *RenderNode) NodeID {
		if skipFocusTraversalNode(cur) {
			return 0
		}
		if cur != g && cur.flags&flagRovingExcluded != 0 {
			return firstOverlayDescendantFocusTarget(t, cur, resolveRef, tabStopOnly)
		}
		if cur != g && isActiveRovingGroup(cur) {
			// Preserve subgroup encapsulation: never descend into an ordinary active subgroup.
			if stop != nil && isStrictRovingDescendant(stop, cur) && overlayFocusCandidateMatches(t, stop, tabStopOnly) {
				return stop.id
			}
			return 0
		}
		if stop != nil && cur == stop && overlayFocusCandidateMatches(t, stop, tabStopOnly) {
			return stop.id
		}
		for _, ch := range cur.children {
			if id := walk(ch); id != 0 {
				return id
			}
		}
		return 0
	}
	return walk(g)
}

func firstOverlayDescendantFocusTarget(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID, tabStopOnly bool) NodeID {
	if skipFocusTraversalNode(n) {
		return 0
	}
	if isActiveRovingGroup(n) {
		return firstOverlayFocusInRovingGroup(t, n, resolveRef, tabStopOnly)
	}
	if overlayFocusCandidateMatches(t, n, tabStopOnly) {
		return n.id
	}
	for _, ch := range n.children {
		if id := firstOverlayDescendantFocusTarget(t, ch, resolveRef, tabStopOnly); id != 0 {
			return id
		}
	}
	return 0
}

func isOverlayRootRovingExcluded(visRoot *RenderNode) bool {
	for cur := visRoot; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagRovingExcluded != 0 {
			return true
		}
	}
	return false
}

func firstOverlayFocusTargetWithMode(t *treeStore, ovNode *RenderNode, resolveRef func(*Ref) NodeID, tabStopOnly bool) NodeID {
	if visRoot := firstVisibleOverlayContentNode(ovNode); visRoot != nil {
		if owner := rovingTabOwner(visRoot); owner != nil {
			if id := firstOverlayFocusInRovingGroup(t, owner, resolveRef, tabStopOnly); id != 0 {
				return id
			}
		} else if isOverlayRootRovingExcluded(visRoot) {
			if id := firstOverlayDescendantFocusTarget(t, visRoot, resolveRef, tabStopOnly); id != 0 {
				return id
			}
		} else {
			for _, ch := range visRoot.children {
				if id := firstOverlayDescendantFocusTarget(t, ch, resolveRef, tabStopOnly); id != 0 {
					return id
				}
			}
			if overlayFocusCandidateMatches(t, visRoot, tabStopOnly) {
				return visRoot.id
			}
		}
	}
	if closeBtn := overlayFaultCloseChild(ovNode); overlayFocusCandidateMatches(t, closeBtn, tabStopOnly) {
		return closeBtn.id
	}
	return 0
}

func firstOverlayFocusTarget(t *treeStore, ovNode *RenderNode, resolveRef func(*Ref) NodeID) NodeID {
	if id := firstOverlayFocusTargetWithMode(t, ovNode, resolveRef, true); id != 0 {
		return id
	}
	return firstOverlayFocusTargetWithMode(t, ovNode, resolveRef, false)
}

// validReturnFocusCandidate resolves candID (following focusDelegate links) and
// returns the final focus target ID when it is a valid overlay return target.
func validReturnFocusCandidate(t *treeStore, candID, newOvID NodeID, closedIDs []NodeID, resolveRef func(*Ref) NodeID) (NodeID, bool) {
	if !candID.Valid() {
		return 0, false
	}
	n := resolveFocusTargetUnblockedByModal(t, t.arena.resolve(candID), resolveRef)
	if n == nil {
		return 0, false
	}
	var ovBuf [maxActiveOverlays]NodeID
	anc := walkOverlayAncestorsWithLookup(t, n, &ovBuf, resolveRef)
	if indexOfNodeID(anc, newOvID) >= 0 {
		return 0, false
	}
	for _, cid := range closedIDs {
		if indexOfNodeID(anc, cid) >= 0 {
			return 0, false
		}
	}
	return n.id, true
}

func selectOverlayReturnFocus(
	t *treeStore,
	newOvID NodeID,
	closedIDs []NodeID,
	pointerHandled bool,
	curFocus NodeID,
	startFocus NodeID,
	startVisible bool,
	restoreTarget NodeID,
	restoreVisible bool,
	inheritedFallback NodeID,
	inheritedVisible bool,
	resolveRef func(*Ref) NodeID,
) (NodeID, bool) {
	if pointerHandled {
		if id, ok := validReturnFocusCandidate(t, curFocus, newOvID, closedIDs, resolveRef); ok {
			return id, false
		}
		if id, ok := validReturnFocusCandidate(t, inheritedFallback, newOvID, closedIDs, resolveRef); ok {
			return id, inheritedVisible
		}
		return 0, false
	}
	if id, ok := validReturnFocusCandidate(t, startFocus, newOvID, closedIDs, resolveRef); ok {
		return id, startVisible
	}
	if id, ok := validReturnFocusCandidate(t, restoreTarget, newOvID, closedIDs, resolveRef); ok {
		return id, restoreVisible
	}
	if id, ok := validReturnFocusCandidate(t, inheritedFallback, newOvID, closedIDs, resolveRef); ok {
		return id, inheritedVisible
	}
	return 0, false
}

type overlayStackPruneResult struct {
	closedIDs         [maxActiveOverlays]NodeID
	closedCount       int
	restoreTarget     NodeID
	restoreVisible    bool
	inheritedFallback NodeID
	inheritedVisible  bool
}

func collectRestoreFromEntry(tree *treeStore, e overlayFocusEntry, res *overlayStackPruneResult, anyRestoreWanted *bool, resolveRef func(*Ref) NodeID) {
	if res.inheritedFallback == 0 && e.returnFocus.Valid() {
		if target := resolveFocusTargetUnblockedByModal(tree, tree.arena.resolve(e.returnFocus), resolveRef); target != nil {
			res.inheritedFallback = target.id
			res.inheritedVisible = e.returnVisible
		}
	}
	if !e.restoreFocus {
		return
	}
	*anyRestoreWanted = true
	if res.restoreTarget == 0 {
		if cand, vis := resolveOverlayRestoreCandidate(tree, e, resolveRef); cand != 0 {
			res.restoreTarget = cand
			res.restoreVisible = vis
		}
	}
}

type focusSettlementInput struct {
	startFocus        NodeID
	startVisible      bool
	lastInputKeyboard bool
	pending           pendingFocusIntent
	overlayStack      []overlayFocusEntry
	snap              preFrameFocusSnapshot
}

type focusSettlementPlan struct {
	nextStack     []overlayFocusEntry
	nextFocus     NodeID
	nextVisible   bool
	intentFocus   NodeID
	intentHandled bool
}

func syncAndPruneOverlayStackPlan(tree *treeStore, snap *preFrameFocusSnapshot, stack []overlayFocusEntry, resolveRef func(*Ref) NodeID) ([]overlayFocusEntry, overlayStackPruneResult) {
	var res overlayStackPruneResult
	if len(stack) == 0 {
		return stack, res
	}
	var closedEntries [maxActiveOverlays]overlayFocusEntry
	kept := 0
	for i := range stack {
		e := stack[i]
		ovNode := tree.arena.resolve(e.overlayID)
		if !isOverlayFocusStackMember(tree, ovNode) {
			if res.closedCount < len(closedEntries) {
				closedEntries[res.closedCount] = e
				res.closedIDs[res.closedCount] = e.overlayID
				res.closedCount++
			}
			continue
		}
		ov := ovNode.overlayCold()
		specChanged := e.triggerRef != ov.spec.triggerRef || e.triggerNode != ov.spec.triggerNode
		e.restoreFocus = ov.spec.restoreFocus
		e.isModal = ov.isIndependentModal()
		e.triggerRef = ov.spec.triggerRef
		e.triggerNode = ov.spec.triggerNode
		e.triggerRovingGroup = refreshOverlayTriggerRovingGroup(tree, e, ovNode, specChanged, resolveRef)
		stack[kept] = e
		kept++
	}
	clear(stack[kept:])
	stack = stack[:kept]
	if res.closedCount == 0 {
		return stack, res
	}

	anyRestoreWanted := false
	if len(snap.prevFocusOverlays) > 0 {
		for _, ovID := range snap.prevFocusOverlays {
			if idx := indexOfNodeID(res.closedIDs[:res.closedCount], ovID); idx >= 0 {
				collectRestoreFromEntry(tree, closedEntries[idx], &res, &anyRestoreWanted, resolveRef)
			}
		}
		if res.restoreTarget == 0 && snap.prevActiveModalID.Valid() {
			collectClosedModalChainRestore(tree, closedEntries[:res.closedCount], res.closedIDs[:res.closedCount], snap.prevActiveModalID, snap.prevFocusOverlays, &res, &anyRestoreWanted, resolveRef)
		}
	} else if snap.prevActiveModalID.Valid() {
		collectClosedModalChainRestore(tree, closedEntries[:res.closedCount], res.closedIDs[:res.closedCount], snap.prevActiveModalID, nil, &res, &anyRestoreWanted, resolveRef)
	}
	if res.restoreTarget == 0 && anyRestoreWanted && res.inheritedFallback != 0 {
		if target := resolveFocusTarget(tree, tree.arena.resolve(res.inheritedFallback), resolveRef); target != nil {
			res.restoreTarget = target.id
			res.restoreVisible = res.inheritedVisible
		}
	}
	return stack, res
}

func collectClosedModalChainRestore(
	tree *treeStore,
	closedEntries []overlayFocusEntry,
	closedIDs []NodeID,
	prevActiveModalID NodeID,
	skipIDs []NodeID,
	res *overlayStackPruneResult,
	anyRestoreWanted *bool,
	resolveRef func(*Ref) NodeID,
) {
	startIdx := indexOfNodeID(closedIDs, prevActiveModalID)
	for i := startIdx; i >= 0; i-- {
		if !closedEntries[i].isModal || indexOfNodeID(skipIDs, closedEntries[i].overlayID) >= 0 {
			continue
		}
		collectRestoreFromEntry(tree, closedEntries[i], res, anyRestoreWanted, resolveRef)
	}
}

func sortOverlayFocusStack(tree *treeStore, stack []overlayFocusEntry) {
	for i := 1; i < len(stack); i++ {
		cur := stack[i]
		curNode := tree.arena.resolve(cur.overlayID)
		curIdx := indexOfNodeID(tree.overlays, cur.overlayID)
		pos := i
		for pos > 0 {
			prev := stack[pos-1]
			prevNode := tree.arena.resolve(prev.overlayID)
			prevIdx := indexOfNodeID(tree.overlays, prev.overlayID)
			if !overlayHigherPriority(prevNode, curNode, prevIdx, curIdx) {
				break
			}
			stack[pos] = prev
			pos--
		}
		stack[pos] = cur
	}
}

func enterNewOverlaysOnCommitPlan(
	tree *treeStore,
	lastInputKeyboard bool,
	snap *preFrameFocusSnapshot,
	stack []overlayFocusEntry,
	prune *overlayStackPruneResult,
	programmaticHandled bool,
	pointerHandled bool,
	curFocus NodeID,
	curVisible bool,
	startFocus NodeID,
	startVisible bool,
	resolveRef func(*Ref) NodeID,
) ([]overlayFocusEntry, NodeID, bool) {
	if len(tree.overlays) == 0 {
		return stack, curFocus, curVisible
	}
	var newIDs [maxActiveOverlays]NodeID
	newCount := 0
	for _, ovID := range tree.overlays {
		if newCount >= len(newIDs) {
			break
		}
		ovNode := tree.arena.resolve(ovID)
		if !isOverlayFocusStackMember(tree, ovNode) {
			continue
		}
		if _, exists := findOverlayFocusEntryIn(stack, ovID); exists {
			continue
		}
		ov := ovNode.overlayCold()
		retFocus, retVisible := selectOverlayReturnFocus(
			tree,
			ovID,
			prune.closedIDs[:prune.closedCount],
			pointerHandled,
			curFocus,
			startFocus,
			startVisible,
			prune.restoreTarget,
			prune.restoreVisible,
			prune.inheritedFallback,
			prune.inheritedVisible,
			resolveRef,
		)
		triggerRovingGroup := captureOverlayTriggerRovingGroup(tree, ov.spec.triggerRef, ov.spec.triggerNode, ovNode, snap, resolveRef)
		stack = append(stack, overlayFocusEntry{
			overlayID:          ovID,
			returnFocus:        retFocus,
			returnVisible:      retVisible,
			restoreFocus:       ov.spec.restoreFocus,
			isModal:            ov.isIndependentModal(),
			triggerRef:         ov.spec.triggerRef,
			triggerNode:        ov.spec.triggerNode,
			triggerRovingGroup: triggerRovingGroup,
		})
		newIDs[newCount] = ovID
		newCount++
	}
	if len(stack) > 1 {
		sortOverlayFocusStack(tree, stack)
	}
	if newCount == 0 {
		return stack, curFocus, curVisible
	}
	candidate := NodeID(0)
	for _, entry := range slices.Backward(stack) {
		node := tree.arena.resolve(entry.overlayID)
		ov := node.overlayCold()
		if ov == nil {
			continue
		}
		isNew := indexOfNodeID(newIDs[:newCount], entry.overlayID) >= 0
		if ov.spec.layer == OverlayLayerTop && (!isNew || !ov.spec.focusOnOpen) {
			continue
		}
		candidate = entry.overlayID
		break
	}
	if programmaticHandled || candidate == 0 || indexOfNodeID(newIDs[:newCount], candidate) < 0 {
		return stack, curFocus, curVisible
	}
	topNode := tree.arena.resolve(candidate)
	if !isOverlayFocusInteractive(tree, topNode) || !topNode.overlayCold().spec.focusOnOpen {
		return stack, curFocus, curVisible
	}
	if target := firstOverlayFocusTarget(tree, topNode, resolveRef); target != 0 {
		return stack, target, lastInputKeyboard
	}
	return stack, curFocus, curVisible
}

func computeFocusSettlementPlan(
	tree *treeStore,
	root *RenderNode,
	in *focusSettlementInput,
	workStack []overlayFocusEntry,
	resolveRef func(*Ref) NodeID,
	reportInvalid func(error),
) focusSettlementPlan {
	startFocus := in.startFocus
	startVisible := in.startVisible

	// Step 1: resolve explicit focus intent and distinguish programmatic vs pointer source.
	curFocus, curVisible, intentHandled := resolveFocusIntentPlan(tree, in.pending, startFocus, startVisible, resolveRef, reportInvalid)
	intentFocus := curFocus
	programmaticHandled := intentHandled && in.pending.source == focusSourceProgrammatic
	pointerHandled := intentHandled && in.pending.source == focusSourcePointer

	// Step 2: prune closed/blocked overlays and latch inner-to-outer restore & fallback targets.
	nextStack, prune := syncAndPruneOverlayStackPlan(tree, &in.snap, workStack, resolveRef)

	// Step 3: apply overlay RestoreFocus when no explicit intent won.
	if !programmaticHandled && !pointerHandled && prune.restoreTarget != 0 {
		curFocus = prune.restoreTarget
		curVisible = prune.restoreVisible
	}

	// Step 4: admit newly active interactive overlays and run stack-top FocusOnOpen.
	nextStack, curFocus, curVisible = enterNewOverlaysOnCommitPlan(
		tree, in.lastInputKeyboard, &in.snap, nextStack, &prune, programmaticHandled, pointerHandled, curFocus, curVisible, startFocus, startVisible, resolveRef,
	)

	// Step 5: lost-focus recovery when startFocus disappeared without an explicit focus winner.
	if curFocus == startFocus && startFocus != 0 && !canReceiveFocus(tree, tree.arena.resolve(startFocus)) {
		if !tree.activeModalID.Valid() || indexOfNodeID(in.snap.prevFocusOverlays, tree.activeModalID) >= 0 {
			curFocus = recoverLostFocusFromSnapshot(tree, root, &in.snap, nextStack, resolveRef)
			if curFocus == 0 {
				curVisible = false
			} else {
				curVisible = startVisible
			}
		} else {
			curFocus = 0
			curVisible = false
		}
	}
	if curFocus != 0 && !canReceiveFocus(tree, tree.arena.resolve(curFocus)) {
		curFocus = 0
		curVisible = false
	}
	return focusSettlementPlan{
		nextStack:     nextStack,
		nextFocus:     curFocus,
		nextVisible:   curVisible,
		intentFocus:   intentFocus,
		intentHandled: intentHandled,
	}
}

func (w *Window) focusSettlementInput(intent pendingFocusIntent) focusSettlementInput {
	return focusSettlementInput{
		startFocus:        w.focus.nodeID,
		startVisible:      w.focus.focusVisible,
		lastInputKeyboard: w.focus.lastInputKeyboard,
		pending:           intent,
		overlayStack:      w.focus.overlayStack,
		snap:              w.focus.snap,
	}
}

func (w *Window) computeFocusSettlement(
	tree *treeStore,
	root *RenderNode,
	intent pendingFocusIntent,
	workStack []overlayFocusEntry,
	resolveRef func(*Ref) NodeID,
	dryRun bool,
) (nextStack []overlayFocusEntry, curFocus NodeID, curVisible bool, intentFocus NodeID, intentHandled bool) {
	in := w.focusSettlementInput(intent)
	var reportInvalid func(error)
	if !dryRun {
		reportInvalid = w.reportWindowError
	}
	plan := computeFocusSettlementPlan(tree, root, &in, workStack, resolveRef, reportInvalid)
	return plan.nextStack, plan.nextFocus, plan.nextVisible, plan.intentFocus, plan.intentHandled
}

func (w *Window) willLeaveFocusedNode(tree *treeStore, root *RenderNode) bool {
	f := &w.focus
	// A focused node that can no longer receive focus always leaves, whatever
	// the pending intent resolves to; skip the full settlement dry run.
	if f.nodeID.Valid() && !canReceiveFocus(tree, tree.arena.resolve(f.nodeID)) {
		return true
	}
	var stackBuf [maxActiveOverlays]overlayFocusEntry
	workStack := append(stackBuf[:0], f.overlayStack...)
	_, nextFocus, _, _, _ := w.computeFocusSettlement(tree, root, f.pending, workStack, nil, true)
	return nextFocus != f.nodeID
}

func (w *Window) deferFocusForStrictComposition(root *RenderNode, hadExplicitScroll bool, suppressedFocusSeq uint64) bool {
	f, tree := &w.focus, w.pipeline.tree
	comp, edit := &w.ime.comp, &f.activeEdit
	if !comp.active || comp.nodeID != f.nodeID || edit.nodeID != f.nodeID || comp.statePtr != edit.state {
		return false
	}
	node := tree.arena.resolve(f.nodeID)
	if !canAcceptIMEForCommit(node, edit.state) ||
		node.cold.editable.spec.Controlled.Mode != ControlledTextStrict ||
		!w.commitsCompositionOnBlur() || !w.willLeaveFocusedNode(tree, root) {
		return false
	}
	edit.onEditEnd = node.cold.editable.spec.OnEditEnd
	gen := f.deferred.gen
	if !f.deferred.active {
		gen++
		w.pipeline.enqueuePostEvent(func() {
			if w.closed || !w.focus.deferred.active || w.focus.deferred.gen != gen {
				return
			}
			if w.pipeline != nil && w.pipeline.tree != nil {
				if root := w.pipeline.tree.rootNode(); root != nil && !w.willLeaveFocusedNode(w.pipeline.tree, root) {
					w.focus.deferred = deferredFocusSettlement{gen: w.focus.deferred.gen}
					w.wakeIfNeedsNextFrame()
					return
				}
			}
			w.finishComposition(compEndByPolicy)
		})
	}
	f.deferred = deferredFocusSettlement{
		active:             true,
		gen:                gen,
		hadExplicitScroll:  hadExplicitScroll,
		suppressedFocusSeq: suppressedFocusSeq,
	}
	return true
}

func (w *Window) settleFocusOnCommit(root *RenderNode, hadExplicitScroll bool, suppressedFocusSeq uint64) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	tree := w.pipeline.tree
	f := &w.focus
	hadExplicitScroll = hadExplicitScroll || f.deferred.hadExplicitScroll
	suppressedFocusSeq = max(suppressedFocusSeq, f.deferred.suppressedFocusSeq)
	if w.deferFocusForStrictComposition(root, hadExplicitScroll, suppressedFocusSeq) {
		return
	}
	f.deferred = deferredFocusSettlement{gen: f.deferred.gen}
	startFocus := f.nodeID
	startVisible := f.focusVisible
	intent := f.pending
	intentSeq := f.pendingSeq
	act := f.pendingRovingActivate
	f.pendingRovingActivate.clearPending()
	f.pending = pendingFocusIntent{}

	nextStack, curFocus, curVisible, intentFocus, intentHandled := w.computeFocusSettlement(
		tree, root, intent, f.overlayStack, nil, false,
	)
	f.overlayStack = nextStack

	// Step 6: finalize snapshot, roving memory, and focus dirty flags.
	w.releasePreFrameFocusSnapshot()
	recordRovingFocus(tree, curFocus)

	if curFocus != startFocus || curVisible != startVisible {
		f.nodeID = curFocus
		f.focusVisible = curVisible
		if curFocus != startFocus && w.textSel.active && w.pipeline != nil {
			w.pipeline.render.visualStale = true
		}

		oldNode := tree.arena.resolve(startFocus)
		if oldNode != nil && oldNode.id != curFocus {
			oldNode.flags &^= flagHasFocus
			if oldNode.flags&flagInteractionScope != 0 {
				oldNode.addInhDirtyMask(inhInteraction)
			}
			markFocusVisualDirty(tree, oldNode)
		}
		if startFocus != 0 && curFocus != startFocus {
			markFocusVirtualScrollAncestorsDirty(tree, startFocus)
		}
		newNode := tree.arena.resolve(curFocus)
		if newNode != nil {
			newNode.flags |= flagHasFocus
			if curFocus != startFocus && newNode.flags&flagInteractionScope != 0 {
				newNode.addInhDirtyMask(inhInteraction)
			}
			markFocusVisualDirty(tree, newNode)
		}
	}
	tree.syncFocusWithinChain(curFocus)
	if curFocus != 0 && curFocus != startFocus {
		shouldReveal := !hadExplicitScroll
		if intentHandled && curFocus == intentFocus {
			shouldReveal = intentSeq > suppressedFocusSeq
		}
		if shouldReveal {
			w.enqueueRevealFocus(curFocus)
		}
	}
	if w.input.editable.drag.active && w.input.editable.drag.targetID != curFocus {
		w.input.stopEditableDrag()
	}
	// Migrate active edit session unconditionally before any early return so
	// same-node TextFieldState swaps and OnEditEnd updates still settle.
	curFocusNode := tree.arena.resolve(curFocus)
	curDivHasPaste := hasPasteHandler(curFocusNode) && nodeEligibleForKeyInput(tree, curFocusNode)
	if curFocus != startFocus || (f.focusedDivHasPaste && !curDivHasPaste) {
		w.bumpActiveEditPasteEpoch()
	}
	f.focusedDivHasPaste = curDivHasPaste
	w.migrateActiveEditSession(tree, curFocus)
	if curFocus != startFocus {
		w.enqueueDivFocusCallbacks(tree, startFocus, curFocus)
	}

	if act.active &&
		intentHandled &&
		intentSeq == act.expectedSeq &&
		curFocus == act.targetID &&
		f.pendingRovingActivate.gen == act.gen &&
		resolvePendingRovingActivateTarget(tree, act.groupID, act.targetID) != nil {
		groupID, targetID, expectedSeq, expectedGen := act.groupID, act.targetID, act.expectedSeq, act.gen
		w.pipeline.enqueuePostEvent(func() {
			w.runPendingRovingActivate(groupID, targetID, expectedSeq, expectedGen)
		})
	}
}

func markFocusVisualDirty(tree *treeStore, n *RenderNode) {
	if tree == nil || n == nil {
		return
	}
	tree.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary|dirtySemantics)
	if n.kind == kindTextLink {
		markTextLinkVisualDirty(tree, n, true)
	}
	tree.markFocusWithinAncestorsRingDirty(n.parentPtr)
}

// bumpActiveEditPasteEpoch advances nextPasteEpoch (and activeEdit.pasteEpoch
// while an editable session is active), invalidating any in-flight
// asynchronous paste reads for both EditableText and Div OnPaste.
// Shared across Window.setActive(false), Window.hide(), and modal panel guards.
func (w *Window) bumpActiveEditPasteEpoch() {
	if w == nil {
		return
	}
	w.async.abortPasteQueue()
	w.focus.nextPasteEpoch++
	if w.focus.activeEdit.nodeID.Valid() {
		w.focus.activeEdit.pasteEpoch = w.focus.nextPasteEpoch
	}
}

// invalidateActiveEditPasteForNode drops in-flight paste reads owned by nodeID
// while leaving every other field's reads alone.
func (w *Window) invalidateActiveEditPasteForNode(nodeID NodeID) {
	if w == nil || !nodeID.Valid() || w.focus.activeEdit.nodeID != nodeID {
		return
	}
	w.focus.nextPasteEpoch++
	w.focus.activeEdit.pasteEpoch = w.focus.nextPasteEpoch
	w.pruneInvalidPasteQueue()
}

func liveDivFocusCallback(tree *treeStore, id NodeID, isFocus bool) func(cx *Cx) {
	if tree == nil || !id.Valid() {
		return nil
	}
	n := tree.arena.resolve(id)
	if n == nil || n.kind != kindDiv || n.flags&(flagDead|flagDisabled) != 0 || n.cold == nil || n.cold.interact == nil {
		return nil
	}
	if isFocus {
		return n.cold.interact.onFocus
	}
	return n.cold.interact.onBlur
}

func (w *Window) invokeDivFocusCallback(tree *treeStore, id NodeID, cb func(cx *Cx), now time.Time, requireFocused bool) {
	if w.closed || tree == nil {
		return
	}
	target := tree.arena.resolve(id)
	if target == nil || target.kind != kindDiv || target.flags&(flagDead|flagDisabled) != 0 {
		return
	}
	if requireFocused && w.focus.nodeID != id {
		return
	}
	baseCx := tree.baseCx()
	baseCx.now = now
	cx := tree.buildNodeCx(target, baseCx)
	cb(cx)
}

func (w *Window) enqueueDivFocusCallbacks(tree *treeStore, oldID, newID NodeID) {
	if w.pipeline == nil {
		return
	}
	oldBlur := liveDivFocusCallback(tree, oldID, false)
	newFocus := liveDivFocusCallback(tree, newID, true)
	if oldBlur == nil && newFocus == nil {
		return
	}
	now := w.pipeline.now
	if oldBlur != nil {
		w.pipeline.enqueuePostEvent(func() {
			w.invokeDivFocusCallback(tree, oldID, oldBlur, now, false)
		})
	}
	if newFocus != nil {
		w.pipeline.enqueuePostEvent(func() {
			w.invokeDivFocusCallback(tree, newID, newFocus, now, true)
		})
	}
}

func markFocusVirtualScrollAncestorsDirty(tree *treeStore, focusID NodeID) {
	if tree == nil || !focusID.Valid() {
		return
	}
	oldNode := tree.arena.resolveRaw(focusID)
	if oldNode == nil {
		return
	}
	for cur := oldNode.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.flags&flagDead == 0 && cur.kind == kindVirtualScroll {
			if vc := cur.virtualCold(); vc != nil && vc.pinnedFocusIdx >= 0 {
				tree.markVirtualScrollDirty(cur, 0, vsDirtyStyleLayout)
			}
		}
		if cur.isOverlayHost() {
			break
		}
	}
}

func (w *Window) migrateActiveEditSession(tree *treeStore, curFocus NodeID) {
	f := &w.focus
	old := f.activeEdit
	var newEditNode NodeID
	var newState *TextFieldState
	var newOnEditEnd func(cx *Cx, ev EditEndEvent)
	var newReadOnly bool
	if n := tree.arena.resolve(curFocus); n != nil && n.flags&flagDead == 0 && n.kind == kindEditableText && n.cold != nil && n.cold.editable != nil && n.cold.editable.state != nil {
		newEditNode = n.id
		newState = n.cold.editable.state
		newOnEditEnd = n.cold.editable.spec.OnEditEnd
		newReadOnly = n.cold.editable.spec.ReadOnly
	}
	if old.nodeID == newEditNode && old.state == newState {
		f.activeEdit.onEditEnd = newOnEditEnd
		if newEditNode.Valid() && old.readOnly != newReadOnly {
			f.activeEdit.readOnly = newReadOnly
			w.bumpActiveEditPasteEpoch()
			w.markIMESyncDirty()
		}
		if w.ime.comp.active && w.ime.comp.nodeID == newEditNode {
			if !canAcceptIME(tree, tree.arena.resolve(newEditNode)) {
				w.discardCompositionInFrame(tree)
			}
		}
		if newEditNode.Valid() {
			w.syncIMESessionForFocusedNode(tree, tree.arena.resolve(newEditNode))
		}
		return
	}
	if old.state != nil {
		old.state.breakUndoCoalescing()
	}
	if old.nodeID != 0 && old.nodeID != newEditNode {
		if oldN := tree.arena.resolve(old.nodeID); oldN != nil && oldN.flags&flagDead == 0 {
			tree.editableNeedsResolve = true
			tree.markDirty(oldN, dirtyStyle|dirtyPaint)
		}
	}
	if newEditNode != 0 && newEditNode != old.nodeID {
		if newN := tree.arena.resolve(newEditNode); newN != nil && newN.flags&flagDead == 0 {
			tree.editableNeedsResolve = true
			tree.markDirty(newN, dirtyStyle|dirtyPaint)
		}
	}
	var nextEpoch uint64
	if newEditNode.Valid() {
		f.nextPasteEpoch++
		nextEpoch = f.nextPasteEpoch
	}
	w.async.abortPasteQueue()
	w.ime.queryCache.clear()
	w.markIMESyncDirty()

	hasActiveComp := w.ime.comp.active && w.ime.comp.nodeID == old.nodeID && w.ime.comp.statePtr == old.state
	sameNodeSwap := old.nodeID.Valid() && old.nodeID == newEditNode && old.state != newState
	f.activeEdit = activeEditSession{
		nodeID:     newEditNode,
		state:      newState,
		onEditEnd:  newOnEditEnd,
		readOnly:   newReadOnly,
		pasteEpoch: nextEpoch,
	}
	if newEditNode.Valid() {
		w.syncIMESessionForFocusedNode(tree, tree.arena.resolve(newEditNode))
	} else {
		w.clearIMESession()
	}

	oldID := old.nodeID
	oldTarget := tree.arena.resolve(oldID)
	if oldTarget != nil && oldTarget.flags&flagDead == 0 && oldTarget.kind == kindEditableText && oldTarget.cold != nil && oldTarget.cold.editable != nil && oldTarget.cold.editable.state == old.state {
		old.onEditEnd = oldTarget.cold.editable.spec.OnEditEnd
	}
	if hasActiveComp {
		compText := w.ime.comp.text
		w.discardCompositionInFrame(tree)
		if !sameNodeSwap && w.commitsCompositionOnBlur() && canAcceptIMEForCommit(oldTarget, old.state) && w.pipeline != nil {
			cb := old.onEditEnd
			oldEdited := old.editedSinceFocus
			oldState := old.state
			now := w.pipeline.now
			w.pipeline.enqueuePostEvent(func() {
				w.commitIMECompositionDirect(tree, oldID, oldState, compText, cb, oldEdited, now)
			})
			return
		}
	}
	if old.onEditEnd == nil || w.pipeline == nil {
		return
	}
	if oldTarget == nil || oldTarget.flags&flagDead != 0 {
		return
	}
	disabled := oldTarget.flags&flagDisabled != 0
	cb := old.onEditEnd
	changed := old.editedSinceFocus
	now := w.pipeline.now
	w.pipeline.enqueuePostEvent(func() {
		if w.closed {
			return
		}
		target := tree.arena.resolve(oldID)
		if target == nil || target.flags&flagDead != 0 {
			return
		}
		baseCx := tree.baseCx()
		baseCx.now = now
		cx := tree.buildNodeCx(target, baseCx)
		cb(cx, EditEndEvent{Changed: changed, Disabled: disabled || target.flags&flagDisabled != 0})
	})
}

func (t *treeStore) collectFocusWithinChain(focusID NodeID, buf []NodeID) []NodeID {
	out := buf[:0]
	if t == nil || !focusID.Valid() {
		return out
	}
	for cur := t.arena.resolve(focusID); cur != nil && cur.flags&flagDead == 0 && !cur.isOverlayHost(); cur = cur.parentPtr {
		out = append(out, cur.id)
	}
	return out
}

func (t *treeStore) markFocusWithinNodeChanged(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.flags&flagInteractionScope != 0 {
		n.addInhDirtyMask(inhInteraction)
		t.markDirty(n, dirtyStyle)
	}
	if n.hasInteractiveStates() || (n.cold != nil && n.cold.dynStyle != nil && n.cold.dynStyle.lastStateFlags&flagHasFocusWithin != 0) {
		t.markDirty(n, dirtyStyle)
	}
	if nodeFocusRingMode(n) == FocusRingWithin {
		t.markDirty(n, dirtySummary|dirtyPaint)
	}
}

func (t *treeStore) markFocusWithinAncestorsRingDirty(start *RenderNode) {
	if t == nil {
		return
	}
	for cur := start; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagDead == 0 && nodeFocusRingMode(cur) == FocusRingWithin {
			t.markDirty(cur, dirtySummary|dirtyPaint)
		}
	}
}

func (t *treeStore) syncFocusWithinChain(focusID NodeID) {
	if t == nil {
		return
	}
	var buf [nodeChainStackCap]NodeID
	next := t.collectFocusWithinChain(focusID, buf[:])
	if slices.Equal(t.focusWithinChain, next) {
		return
	}
	changed := false
	for _, oldID := range t.focusWithinChain {
		if slices.Contains(next, oldID) {
			continue
		}
		if oldNode := t.arena.resolve(oldID); oldNode != nil && oldNode.flags&flagHasFocusWithin != 0 {
			oldNode.flags &^= flagHasFocusWithin
			t.markFocusWithinNodeChanged(oldNode)
			changed = true
		}
	}
	for _, newID := range next {
		if newNode := t.arena.resolve(newID); newNode != nil && newNode.flags&flagHasFocusWithin == 0 {
			newNode.flags |= flagHasFocusWithin
			t.markFocusWithinNodeChanged(newNode)
			changed = true
		}
	}
	if len(next) == 0 {
		t.focusWithinChain = t.focusWithinChain[:0]
	} else {
		t.focusWithinChain = append(t.focusWithinChain[:0], next...)
	}
	if changed && t.win != nil {
		t.win.markCursorDirty()
	}
}

func (p *framePipeline) syncFocusWithinChainIfNeeded() {
	if p == nil || p.tree == nil || (!p.verifyOnly && p.win == nil) {
		return
	}
	fid := p.focusNodeID()
	if fid == 0 && len(p.tree.focusWithinChain) == 0 {
		return
	}
	p.tree.syncFocusWithinChain(fid)
}

func resolveFocusRingOwner(t *treeStore, focusID NodeID) NodeID {
	if t == nil || !focusID.Valid() {
		return 0
	}
	focused := t.arena.resolve(focusID)
	if focused == nil || focused.flags&(flagDead|flagHidden) != 0 {
		return 0
	}
	if nodeFocusRingMode(focused) != FocusRingNone {
		return focused.id
	}
	for cur := focused.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&(flagDead|flagHidden) == 0 && !cur.isTransparentHost() && nodeFocusRingMode(cur) == FocusRingWithin {
			return cur.id
		}
	}
	return 0
}

func focusRingActiveFor(t *treeStore, focusID NodeID, focusVisible bool, n *RenderNode, th *Theme) bool {
	if n == nil || !focusVisible || th == nil || th.Focus.Resolve(th).A <= 0 {
		return false
	}
	if n.flags&(flagHasFocus|flagHasFocusWithin) == 0 {
		return false
	}
	if n.flags&flagHasFocus != 0 {
		mode := nodeFocusRingMode(n)
		return mode != FocusRingNone && mode != FocusRingActiveDescendant
	}
	if !n.isTransparentHost() && nodeFocusRingMode(n) == FocusRingWithin {
		return resolveFocusRingOwner(t, focusID) == n.id
	}
	return false
}

func (p *framePipeline) committedRingVisible(tx *presentRestartState) bool {
	return p.windowActive() && p.focusVisible() && (tx == nil || !tx.resolvedFocusRing.handoff)
}

func (p *framePipeline) suppressesLegacyFocusRing(ring frameFocusRing) bool {
	return ring.handoff && p.focusVisible() && p.windowActive()
}

func isStrictSameLayerDescendant(target, host *RenderNode) bool {
	return isSameLayerScrollDescendant(host, target)
}

func activeDescendantChainVisible(target, host *RenderNode) bool {
	for cur := target; cur != nil && cur != host; cur = cur.parentPtr {
		if cur.flags&flagHidden != 0 || cur.opacity <= 0 {
			return false
		}
	}
	return true
}

func rootFrameFocusRing(host *RenderNode, handoff bool) frameFocusRing {
	return frameFocusRing{
		target:  paintedFocusRingTarget{nodeID: host.id, isRoot: true},
		handoff: handoff,
	}
}

func (p *framePipeline) resolveFrameFocusRing(root *RenderNode) frameFocusRing {
	predFocus, predVisible := p.predictSettledFocusState(root)
	host := p.tree.arena.resolve(predFocus)
	if !predVisible || !p.windowActive() || host == nil || host.flags&(flagDead|flagHidden) != 0 ||
		nodeFocusRingMode(host) != FocusRingActiveDescendant {
		return frameFocusRing{}
	}
	handoff := predFocus != p.focusNodeID()
	spec := nodeSemSpec(host)
	if spec == nil || spec.activeDescendant == nil {
		return rootFrameFocusRing(host, handoff)
	}
	target := p.frameRefNode(spec.activeDescendant)
	if target == nil || target.flags&(flagDead|flagHidden) != 0 || target.bounds.Empty() {
		return frameFocusRing{handoff: handoff, watchesHandles: true}
	}
	if target.flags&flagDisabled != 0 || !isStrictSameLayerDescendant(target, host) {
		return frameFocusRing{
			target:         paintedFocusRingTarget{nodeID: host.id, isRoot: true},
			handoff:        handoff,
			watchesHandles: true,
		}
	}
	if !activeDescendantChainVisible(target, host) || nodeFocusRingMode(target) == FocusRingNone {
		return frameFocusRing{handoff: handoff, watchesHandles: true}
	}
	return frameFocusRing{
		target:         paintedFocusRingTarget{nodeID: target.id},
		handoff:        handoff,
		watchesHandles: true,
	}
}

func focusRingVisibleFor(t *treeStore, focusID NodeID, focusVisible bool, n *RenderNode, th *Theme) bool {
	return focusRingActiveFor(t, focusID, focusVisible, n, th) && !n.bounds.Empty()
}

func (p *framePipeline) focusNodeID() NodeID {
	if p == nil || p.tree == nil {
		return 0
	}
	if p.verifyOnly {
		return p.tree.verifyFocusNodeID
	}
	if p.win != nil {
		return p.win.focus.nodeID
	}
	return 0
}

func (p *framePipeline) focusVisible() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.verifyOnly {
		return p.tree.verifyFocusVisible
	}
	if p.win != nil {
		return p.win.focus.focusVisible
	}
	return false
}

func expandRect(r Rect, delta float32) Rect {
	return Rect{
		X:      r.X - delta,
		Y:      r.Y - delta,
		Width:  r.Width + 2*delta,
		Height: r.Height + 2*delta,
	}
}

func insetRect(r Rect, delta float32) Rect {
	return Rect{
		X:      r.X + delta,
		Y:      r.Y + delta,
		Width:  max(0, r.Width-2*delta),
		Height: max(0, r.Height-2*delta),
	}
}

func expandRadii(radii [4]float32, delta float32) [4]float32 {
	for i, r := range radii {
		if r > 0 {
			radii[i] = r + delta
		}
	}
	return radii
}

func (w *Window) setPendingFocus(intent pendingFocusIntent) {
	w.focus.pendingRovingActivate.invalidate()
	w.focus.pending = intent
	w.focus.pendingSeq++
	w.async.abortPasteQueue()
	w.wakeIfNeedsNextFrame()
}

func (w *Window) requestFocusNode(id NodeID) {
	if w == nil || w.closed {
		return
	}
	if !id.Valid() {
		w.reportWindowError(fmt.Errorf("%w: zero NodeID", errInvalidFocusTarget))
		return
	}
	w.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, nodeID: id, visible: true})
}

func (w *Window) requestFocusRef(r *Ref) {
	if w == nil || w.closed {
		return
	}
	if r == nil {
		w.reportWindowError(fmt.Errorf("%w: nil Ref", errInvalidFocusTarget))
		return
	}
	w.setPendingFocus(pendingFocusIntent{kind: focusIntentRef, ref: r, visible: true})
}

func (w *Window) requestBlur() {
	if w == nil || w.closed {
		return
	}
	w.setPendingFocus(pendingFocusIntent{kind: focusIntentBlur})
}

func checkFocusQueryAllowed(cx *Cx, op string) bool {
	if cx == nil {
		return false
	}
	if cx.app != nil {
		cx.app.checkUIThread(op)
		if cx.app.isVerifyReadOnly() {
			panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
		}
		if eff := cx.app.effectivePhase(); !phaseAllowsImmediateFlush(eff) {
			panic(lifecyclePhaseError{op: op, phase: eff.String()})
		}
	}
	return cx.win != nil && !cx.win.closed
}

func resolveFocusWriteWindow(cx *Cx, op string) *Window {
	if cx == nil {
		return nil
	}
	if cx.app == nil {
		return nil
	}
	var p *framePipeline
	if cx.win != nil {
		p = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(cx.app, p, op)
	if cx.win == nil {
		cx.app.recordAppError(fmt.Errorf("%w: %s", errNoWindowForFocus, op))
		return nil
	}
	if cx.win.closed {
		return nil
	}
	return cx.win
}

// App returns the *App associated with cx, or nil when cx is nil.
func (cx *Cx) App() *App {
	if cx == nil {
		return nil
	}
	checkReadAllowed(cx, "Cx.App")
	return cx.app
}

// FocusedNode returns the currently committed focused NodeID for cx's window,
// or 0 if cx is nil, has no window, the window is closed, or nothing is focused.
// Calling FocusedNode outside idle or post-drain phases (or during VerifyReadOnly)
// panics with lifecyclePhaseError.
func (cx *Cx) FocusedNode() NodeID {
	if !checkFocusQueryAllowed(cx, "Cx.FocusedNode") {
		return 0
	}
	return cx.win.focus.nodeID
}

// FocusVisible reports whether the committed focus ring is currently visible for
// cx's window. Calling FocusVisible outside idle or post-drain phases (or during
// VerifyReadOnly) panics with lifecyclePhaseError.
func (cx *Cx) FocusVisible() bool {
	if !checkFocusQueryAllowed(cx, "Cx.FocusVisible") {
		return false
	}
	return cx.win.focus.focusVisible
}

// Focus queues a programmatic focus request (with focusVisible=true) for id on
// cx's window. Passing 0 records a diagnostic error without clearing current focus.
func (cx *Cx) Focus(id NodeID) {
	if w := resolveFocusWriteWindow(cx, "Cx.Focus"); w != nil {
		w.requestFocusNode(id)
	}
}

// Focus queues a programmatic focus request (with focusVisible=true) for the node
// bound to r in cx's window. A nil receiver records a diagnostic error without
// clearing current focus.
func (r *Ref) Focus(cx *Cx) {
	if w := resolveFocusWriteWindow(cx, "Ref.Focus"); w != nil {
		w.requestFocusRef(r)
	}
}

// Blur queues an explicit focus clear request on cx's window.
func (cx *Cx) Blur() {
	if w := resolveFocusWriteWindow(cx, "Cx.Blur"); w != nil {
		w.requestBlur()
	}
}
