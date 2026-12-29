package core

import (
	"errors"
	"fmt"
	"slices"
)

const focusRingWidth float32 = 2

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
	groupID  NodeID
	items    []NodeID
	lostSlot NodeID
}

type preFrameFocusSnapshot struct {
	hasSnapshot       bool
	tabOrder          []NodeID
	rovingScopes      []prevRovingScope
	prevFocusOverlays []NodeID
	tabAnchor         NodeID
	prevActiveModalID NodeID
}

type activeEditSession struct {
	nodeID           NodeID
	state            *TextFieldState
	onEditEnd        func(cx *Cx, ev EditEndEvent)
	editedSinceFocus bool
	readOnly         bool
	pasteEpoch       uint64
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
	pending               pendingFocusIntent
	pendingSeq            uint64
	pendingRovingActivate pendingRovingActivateState
	overlayStack          []overlayFocusEntry
	snap                  preFrameFocusSnapshot
	activeEdit            activeEditSession
	nextPasteEpoch        uint64
}

func nodeFocusPruned(n *RenderNode) bool {
	return n == nil || n.flags&(flagDead|flagHidden|flagDisabled|flagFocusExcluded) != 0
}

func canReceiveFocusUnblockedByModal(n *RenderNode) bool {
	return !nodeFocusPruned(n) &&
		n.flags&flagFocusable != 0 &&
		!nodeBlockedByOwnOverlay(n)
}

func canReceiveFocus(t *treeStore, n *RenderNode) bool {
	return canReceiveFocusUnblockedByModal(n) && !nodeBlockedByModalOverlay(t, n)
}

func isTabStop(t *treeStore, n *RenderNode) bool {
	return canReceiveFocus(t, n)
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

func filterTabStopsForFKAWithAnchor(
	t *treeStore,
	stops []NodeID,
	anchorID NodeID,
	resolveRef func(*Ref) NodeID,
) effectiveTabStops {
	if len(stops) == 0 {
		return effectiveTabStops{stops: stops, anchorIdx: -1}
	}
	rawIdx := -1
	if anchorID.Valid() {
		rawIdx = findFocusedTabStopIndex(t, stops, anchorID)
	}
	if isFullKeyboardAccessEnabled(t) {
		return effectiveTabStops{stops: stops, anchorIdx: rawIdx, anchorExact: rawIdx >= 0}
	}
	outLen := 0
	anchorIdx := -1
	anchorExact := false
	for i, stopID := range stops {
		resolved := resolveTabStopForFKAWithLookup(t, stopID, resolveRef)
		if !resolved.Valid() {
			if i == rawIdx {
				anchorIdx = outLen
			}
			continue
		}
		if i == rawIdx {
			anchorIdx = outLen
			anchorExact = true
		}
		stops[outLen] = resolved
		outLen++
	}
	return effectiveTabStops{
		stops:       stops[:outLen],
		anchorIdx:   anchorIdx,
		anchorExact: anchorExact,
	}
}

func collectEffectiveTabStopsForAnchor(
	t *treeStore,
	root *RenderNode,
	anchorID NodeID,
	dst []NodeID,
	resolveRef func(*Ref) NodeID,
) effectiveTabStops {
	raw := collectAllTabStopsWithLookup(t, root, dst, resolveRef)
	return filterTabStopsForFKAWithAnchor(t, raw, anchorID, resolveRef)
}

func collectEffectiveTabStopsWithLookup(t *treeStore, root *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	return collectEffectiveTabStopsForAnchor(t, root, 0, dst, resolveRef).stops
}

func collectEligibleTabStops(t *treeStore, dst []NodeID) []NodeID {
	return collectEffectiveTabStopsWithLookup(t, t.rootNode(), dst, nil)
}

func collectEffectiveOverlayOwnTabStops(t *treeStore, ovNode *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	raw := collectOverlayOwnTabStops(t, ovNode, dst, resolveRef)
	return filterTabStopsForFKAWithAnchor(t, raw, 0, resolveRef).stops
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
			if ov == nil || !ov.isAttachedChild() || ov.ownerModalID != modalFilter.id {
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

func collectAllTabStops(t *treeStore, root *RenderNode, dst []NodeID) []NodeID {
	return collectAllTabStopsWithLookup(t, root, dst, nil)
}

func collectAllTabStopsWithLookup(t *treeStore, root *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	if t == nil {
		return dst
	}
	if topModal := activeModalNode(t); topModal != nil {
		return collectModalTabStops(t, topModal, dst, resolveRef)
	}
	if len(t.overlays) == 0 {
		return collectTabStops(t, root, dst, resolveRef)
	}
	return collectTabStopsWithPlan(t, root, dst, resolveRef)
}

func emitRemainingPlanOverlays(t *treeStore, plan *overlayTabPlan, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	// Pass 1: emit remaining overlays without an active in-plan host overlay.
	for i := range plan.count {
		if plan.entries[i].emitted {
			continue
		}
		hostID := plan.entries[i].insertAfterHostOverlay
		if hostID == 0 || plan.findIndex(hostID) < 0 {
			dst = emitPlanOverlay(t, i, plan, dst, resolveRef)
		}
	}
	// Pass 2: emit any cycle-hosted or unreachable branch overlays deterministically.
	for i := range plan.count {
		if plan.entries[i].emitted {
			continue
		}
		entryIdx := plan.cycleOrRootEntry(i)
		dst = emitPlanOverlay(t, entryIdx, plan, dst, resolveRef)
		if !plan.entries[i].emitted {
			dst = emitPlanOverlay(t, i, plan, dst, resolveRef)
		}
	}
	return dst
}

func collectModalTabStops(t *treeStore, topModal *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	var plan overlayTabPlan
	buildOverlayTabPlan(t, &plan, topModal, resolveRef)
	for _, ch := range topModal.children {
		dst = collectTabStopsWithPlanNode(t, ch, &plan, dst, resolveRef)
	}
	return emitRemainingPlanOverlays(t, &plan, dst, resolveRef)
}

func collectTabStopsWithPlan(t *treeStore, root *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	var plan overlayTabPlan
	buildOverlayTabPlan(t, &plan, nil, resolveRef)
	if plan.count == 0 {
		return collectTabStops(t, root, dst, resolveRef)
	}
	dst = collectTabStopsWithPlanNode(t, root, &plan, dst, resolveRef)
	return emitRemainingPlanOverlays(t, &plan, dst, resolveRef)
}

func skipFocusTraversalNode(n *RenderNode) bool {
	return nodeFocusPruned(n) || n.isOverlayHost()
}

func collectTabStopsWithPlanNode(t *treeStore, n *RenderNode, plan *overlayTabPlan, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	if skipFocusTraversalNode(n) {
		return dst
	}
	if isActiveRovingGroup(n) {
		if stop := rovingStopWithLookup(t, n, resolveRef); stop != nil {
			dst = append(dst, stop.id)
		}
		return emitPlanOverlaysAfter(t, n.id, plan, dst, resolveRef)
	}
	if isTabStop(t, n) {
		dst = append(dst, n.id)
	}
	for _, ch := range n.children {
		dst = collectTabStopsWithPlanNode(t, ch, plan, dst, resolveRef)
	}
	return emitPlanOverlaysAfter(t, n.id, plan, dst, resolveRef)
}

func emitPlanOverlaysAfter(t *treeStore, afterID NodeID, plan *overlayTabPlan, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	for i := range plan.count {
		if !plan.entries[i].emitted && plan.entries[i].insertAfter == afterID {
			dst = emitPlanOverlay(t, i, plan, dst, resolveRef)
		}
	}
	return dst
}

func emitPlanOverlay(t *treeStore, idx int, plan *overlayTabPlan, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	e := &plan.entries[idx]
	if e.emitted {
		return dst
	}
	e.emitted = true
	for _, ch := range e.ovNode.children {
		dst = collectTabStopsWithPlanNode(t, ch, plan, dst, resolveRef)
	}
	return dst
}

func collectOverlayOwnTabStops(t *treeStore, ovNode *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	if t == nil || ovNode == nil {
		return dst
	}
	for _, ch := range ovNode.children {
		dst = collectTabStops(t, ch, dst, resolveRef)
	}
	return dst
}

func collectTabStops(t *treeStore, n *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	if skipFocusTraversalNode(n) {
		return dst
	}
	if isActiveRovingGroup(n) {
		if stop := rovingStopWithLookup(t, n, resolveRef); stop != nil {
			dst = append(dst, stop.id)
		}
		return dst
	}
	if isTabStop(t, n) {
		dst = append(dst, n.id)
	}
	for _, ch := range n.children {
		dst = collectTabStops(t, ch, dst, resolveRef)
	}
	return dst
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

func (w *Window) ensurePreFrameFocusSnapshot(tree *treeStore) {
	if w == nil || tree == nil || (w.focus.nodeID == 0 && !tree.activeModalID.Valid()) || w.focus.snap.hasSnapshot {
		return
	}
	s := &w.focus.snap
	s.prevActiveModalID = tree.activeModalID
	if w.focus.nodeID != 0 {
		eff := collectEffectiveTabStopsForAnchor(tree, tree.rootNode(), w.focus.nodeID, s.tabOrder[:0], nil)
		focused := tree.arena.resolve(w.focus.nodeID)
		s.rovingScopes = capturePreFrameRovingScopes(tree, focused, s.rovingScopes[:0])
		var ovBuf [maxActiveOverlays]NodeID
		s.prevFocusOverlays = append(s.prevFocusOverlays[:0], walkOverlayAncestors(tree, focused, &ovBuf)...)
		if len(s.prevFocusOverlays) > 2 {
			sortOverlayIDsByPriority(tree, s.prevFocusOverlays[1:])
		}
		s.tabAnchor = w.focus.nodeID
		if owner := rovingTabOwner(focused); owner != nil {
			if stop := effectiveRovingStopWithLookup(tree, owner, nil); stop != nil {
				s.tabAnchor = stop.id
			}
		}
		if eff.anchorIdx >= 0 && !eff.anchorExact {
			eff.stops = slices.Insert(eff.stops, eff.anchorIdx, s.tabAnchor)
		}
		s.tabOrder = eff.stops
	}
	s.hasSnapshot = true
}

func (w *Window) releasePreFrameFocusSnapshot() {
	s := &w.focus.snap
	s.hasSnapshot = false
	s.tabAnchor = 0
	s.prevActiveModalID = 0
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
}

func findOverlayFocusEntryIn(stack []overlayFocusEntry, ovID NodeID) (overlayFocusEntry, bool) {
	for i := range stack {
		if stack[i].overlayID == ovID {
			return stack[i], true
		}
	}
	return overlayFocusEntry{}, false
}

func (w *Window) recoverLostFocus(tree *treeStore, root *RenderNode, stack []overlayFocusEntry, resolveRef func(*Ref) NodeID) NodeID {
	s := &w.focus.snap
	for _, sc := range s.rovingScopes {
		g := tree.arena.resolve(sc.groupID)
		if !isActiveRovingGroup(g) {
			continue
		}
		var curBuf [32]NodeID
		curItems := collectRovingSlotIDs(tree, g, g, curBuf[:0], resolveRef)
		if len(curItems) == 0 {
			continue
		}
		return recoverSequentialNeighbor(sc.items, curItems, sc.lostSlot)
	}
	for _, ovID := range s.prevFocusOverlays {
		if cand := w.recoverLostFocusInOverlay(tree, ovID, stack, resolveRef); cand != 0 {
			return cand
		}
	}
	var curBuf [32]NodeID
	curOrder := collectEffectiveTabStopsWithLookup(tree, root, curBuf[:0], resolveRef)
	return recoverSequentialNeighbor(s.tabOrder, curOrder, s.tabAnchor)
}

func (w *Window) recoverLostFocusInOverlay(tree *treeStore, ovID NodeID, stack []overlayFocusEntry, resolveRef func(*Ref) NodeID) NodeID {
	ovNode := tree.arena.resolve(ovID)
	if !isOverlayFocusInteractive(tree, ovNode) {
		return 0
	}
	var curBuf [32]NodeID
	layerStops := collectEffectiveOverlayOwnTabStops(tree, ovNode, curBuf[:0], resolveRef)
	if len(layerStops) > 0 {
		return recoverSequentialNeighbor(w.focus.snap.tabOrder, layerStops, w.focus.snap.tabAnchor)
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
	if w.focus.pending.kind != focusIntentNone {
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
	if len(curOrder) == 0 {
		return 0
	}
	lostIdx := indexOfNodeID(prevOrder, lost)
	if lostIdx < 0 {
		return curOrder[0]
	}
	var curIdx map[NodeID]int
	if len(curOrder) > focusTabOrderMapCutover {
		curIdx = make(map[NodeID]int, len(curOrder))
		for i, id := range curOrder {
			curIdx[id] = i
		}
	}
	k := 0
	for j := lostIdx - 1; j >= 0; j-- {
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

func (w *Window) resolveFocusIntent(
	tree *treeStore,
	intent pendingFocusIntent,
	startFocus NodeID,
	startVisible bool,
	resolveRef func(*Ref) NodeID,
	dryRun bool,
) (NodeID, bool, bool) {
	switch intent.kind {
	case focusIntentBlur:
		return 0, false, true
	case focusIntentNode:
		if canReceiveFocus(tree, tree.arena.resolve(intent.nodeID)) {
			return intent.nodeID, intent.visible, true
		}
		if !dryRun && intent.source == focusSourceProgrammatic {
			w.reportWindowError(fmt.Errorf("%w: node %d", errInvalidFocusTarget, intent.nodeID))
		}
		return startFocus, startVisible, false
	case focusIntentRef:
		var targetID NodeID
		if intent.ref != nil {
			targetID = lookupTreeRef(tree, intent.ref, resolveRef)
		}
		if canReceiveFocus(tree, tree.arena.resolve(targetID)) {
			return targetID, intent.visible, true
		}
		if !dryRun && intent.source == focusSourceProgrammatic {
			w.reportWindowError(fmt.Errorf("%w: ref resolved to node %d", errInvalidFocusTarget, targetID))
		}
		return startFocus, startVisible, false
	default:
		return startFocus, startVisible, false
	}
}

func resolveTriggerRovingGroupID(t *treeStore, triggerRef *Ref, triggerNode NodeID, ovNode *RenderNode, resolveRef func(*Ref) NodeID) NodeID {
	trig := resolveTriggerTargetNode(t, triggerRef, triggerNode, ovNode, resolveRef)
	if trig == nil {
		return 0
	}
	if owner := rovingTabOwner(trig); owner != nil {
		return owner.id
	}
	return 0
}

func resolveOverlayRestoreCandidate(t *treeStore, e overlayFocusEntry, resolveRef func(*Ref) NodeID) (NodeID, bool) {
	if t == nil {
		return 0, false
	}
	if e.triggerRef != nil || e.triggerNode != 0 {
		trig := resolveTriggerTargetNode(t, e.triggerRef, e.triggerNode, t.arena.resolve(e.overlayID), resolveRef)
		if canReceiveFocus(t, trig) {
			return trig.id, e.returnVisible
		}
		if trig != nil {
			if owner := rovingTabOwner(trig); owner != nil {
				if stop := rovingStopWithLookup(t, owner, resolveRef); canReceiveFocus(t, stop) {
					return stop.id, e.returnVisible
				}
			}
		}
		if e.triggerRovingGroup.Valid() {
			if g := t.arena.resolve(e.triggerRovingGroup); isActiveRovingGroup(g) {
				if stop := rovingStopWithLookup(t, g, resolveRef); canReceiveFocus(t, stop) {
					return stop.id, e.returnVisible
				}
			}
		}
	}
	if e.returnFocus.Valid() && canReceiveFocus(t, t.arena.resolve(e.returnFocus)) {
		return e.returnFocus, e.returnVisible
	}
	return 0, false
}

func firstOverlayDescendantFocusTarget(t *treeStore, n *RenderNode, resolveRef func(*Ref) NodeID) NodeID {
	if skipFocusTraversalNode(n) {
		return 0
	}
	if isActiveRovingGroup(n) {
		if stop := rovingStopWithLookup(t, n, resolveRef); stop != nil {
			return stop.id
		}
		return 0
	}
	if canReceiveFocus(t, n) {
		return n.id
	}
	for _, ch := range n.children {
		if id := firstOverlayDescendantFocusTarget(t, ch, resolveRef); id != 0 {
			return id
		}
	}
	return 0
}

func firstOverlayFocusTarget(t *treeStore, ovNode *RenderNode, resolveRef func(*Ref) NodeID) NodeID {
	if visRoot := firstVisibleOverlayContentNode(ovNode); visRoot != nil {
		if owner := rovingTabOwner(visRoot); owner != nil {
			if stop := rovingStopWithLookup(t, owner, resolveRef); stop != nil {
				return stop.id
			}
		} else {
			for _, ch := range visRoot.children {
				if id := firstOverlayDescendantFocusTarget(t, ch, resolveRef); id != 0 {
					return id
				}
			}
			if canReceiveFocus(t, visRoot) {
				return visRoot.id
			}
		}
	}
	if closeBtn := overlayFaultCloseChild(ovNode); canReceiveFocus(t, closeBtn) {
		return closeBtn.id
	}
	return 0
}

func validReturnFocusCandidate(t *treeStore, candID, newOvID NodeID, closedIDs []NodeID, resolveRef func(*Ref) NodeID) bool {
	if !candID.Valid() {
		return false
	}
	n := t.arena.resolve(candID)
	if !canReceiveFocusUnblockedByModal(n) {
		return false
	}
	var ovBuf [maxActiveOverlays]NodeID
	anc := walkOverlayAncestorsWithLookup(t, n, &ovBuf, resolveRef)
	if indexOfNodeID(anc, newOvID) >= 0 {
		return false
	}
	for _, cid := range closedIDs {
		if indexOfNodeID(anc, cid) >= 0 {
			return false
		}
	}
	return true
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
		if validReturnFocusCandidate(t, curFocus, newOvID, closedIDs, resolveRef) {
			return curFocus, false
		}
		if validReturnFocusCandidate(t, inheritedFallback, newOvID, closedIDs, resolveRef) {
			return inheritedFallback, inheritedVisible
		}
		return 0, false
	}
	if validReturnFocusCandidate(t, startFocus, newOvID, closedIDs, resolveRef) {
		return startFocus, startVisible
	}
	if validReturnFocusCandidate(t, restoreTarget, newOvID, closedIDs, resolveRef) {
		return restoreTarget, restoreVisible
	}
	if validReturnFocusCandidate(t, inheritedFallback, newOvID, closedIDs, resolveRef) {
		return inheritedFallback, inheritedVisible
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
	if res.inheritedFallback == 0 && e.returnFocus.Valid() && canReceiveFocusUnblockedByModal(tree.arena.resolve(e.returnFocus)) {
		res.inheritedFallback = e.returnFocus
		res.inheritedVisible = e.returnVisible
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

func (w *Window) syncAndPruneOverlayStack(tree *treeStore, stack []overlayFocusEntry, resolveRef func(*Ref) NodeID) ([]overlayFocusEntry, overlayStackPruneResult) {
	var res overlayStackPruneResult
	f := &w.focus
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
		if specChanged {
			e.triggerRovingGroup = resolveTriggerRovingGroupID(tree, e.triggerRef, e.triggerNode, ovNode, resolveRef)
		} else if trig := resolveTriggerTargetNode(tree, e.triggerRef, e.triggerNode, ovNode, resolveRef); trig != nil {
			if owner := rovingTabOwner(trig); owner != nil {
				e.triggerRovingGroup = owner.id
			} else {
				e.triggerRovingGroup = 0
			}
		}
		stack[kept] = e
		kept++
	}
	clear(stack[kept:])
	stack = stack[:kept]
	if res.closedCount == 0 {
		return stack, res
	}

	anyRestoreWanted := false
	if len(f.snap.prevFocusOverlays) > 0 {
		for _, ovID := range f.snap.prevFocusOverlays {
			if idx := indexOfNodeID(res.closedIDs[:res.closedCount], ovID); idx >= 0 {
				collectRestoreFromEntry(tree, closedEntries[idx], &res, &anyRestoreWanted, resolveRef)
			}
		}
		if res.restoreTarget == 0 && f.snap.prevActiveModalID.Valid() {
			collectClosedModalChainRestore(tree, closedEntries[:res.closedCount], res.closedIDs[:res.closedCount], f.snap.prevActiveModalID, f.snap.prevFocusOverlays, &res, &anyRestoreWanted, resolveRef)
		}
	} else if f.snap.prevActiveModalID.Valid() {
		collectClosedModalChainRestore(tree, closedEntries[:res.closedCount], res.closedIDs[:res.closedCount], f.snap.prevActiveModalID, nil, &res, &anyRestoreWanted, resolveRef)
	}
	if res.restoreTarget == 0 && anyRestoreWanted && res.inheritedFallback != 0 &&
		canReceiveFocus(tree, tree.arena.resolve(res.inheritedFallback)) {
		res.restoreTarget = res.inheritedFallback
		res.restoreVisible = res.inheritedVisible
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

func (w *Window) enterNewOverlaysOnCommit(
	tree *treeStore,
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
	f := &w.focus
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
		stack = append(stack, overlayFocusEntry{
			overlayID:          ovID,
			returnFocus:        retFocus,
			returnVisible:      retVisible,
			restoreFocus:       ov.spec.restoreFocus,
			isModal:            ov.isIndependentModal(),
			triggerRef:         ov.spec.triggerRef,
			triggerNode:        ov.spec.triggerNode,
			triggerRovingGroup: resolveTriggerRovingGroupID(tree, ov.spec.triggerRef, ov.spec.triggerNode, ovNode, resolveRef),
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
	topID := stack[len(stack)-1].overlayID
	if programmaticHandled || indexOfNodeID(newIDs[:newCount], topID) < 0 {
		return stack, curFocus, curVisible
	}
	topNode := tree.arena.resolve(topID)
	if !isOverlayFocusInteractive(tree, topNode) || !topNode.overlayCold().spec.focusOnOpen {
		return stack, curFocus, curVisible
	}
	if target := firstOverlayFocusTarget(tree, topNode, resolveRef); target != 0 {
		return stack, target, f.lastInputKeyboard
	}
	return stack, curFocus, curVisible
}

func (w *Window) computeFocusSettlement(
	tree *treeStore,
	root *RenderNode,
	intent pendingFocusIntent,
	workStack []overlayFocusEntry,
	resolveRef func(*Ref) NodeID,
	dryRun bool,
) (nextStack []overlayFocusEntry, curFocus NodeID, curVisible bool, intentFocus NodeID, intentHandled bool) {
	f := &w.focus
	startFocus := f.nodeID
	startVisible := f.focusVisible

	// Step 1: resolve explicit focus intent and distinguish programmatic vs pointer source.
	curFocus, curVisible, intentHandled = w.resolveFocusIntent(tree, intent, startFocus, startVisible, resolveRef, dryRun)
	intentFocus = curFocus
	programmaticHandled := intentHandled && intent.source == focusSourceProgrammatic
	pointerHandled := intentHandled && intent.source == focusSourcePointer

	// Step 2: prune closed/blocked overlays and latch inner-to-outer restore & fallback targets.
	nextStack, prune := w.syncAndPruneOverlayStack(tree, workStack, resolveRef)

	// Step 3: apply overlay RestoreFocus when no explicit intent won.
	if !programmaticHandled && !pointerHandled && prune.restoreTarget != 0 {
		curFocus = prune.restoreTarget
		curVisible = prune.restoreVisible
	}

	// Step 4: admit newly active interactive overlays and run stack-top FocusOnOpen.
	nextStack, curFocus, curVisible = w.enterNewOverlaysOnCommit(
		tree, nextStack, &prune, programmaticHandled, pointerHandled, curFocus, curVisible, startFocus, startVisible, resolveRef,
	)

	// Step 5: lost-focus recovery when startFocus disappeared without an explicit focus winner.
	if curFocus == startFocus && startFocus != 0 && !canReceiveFocus(tree, tree.arena.resolve(startFocus)) {
		if !tree.activeModalID.Valid() || indexOfNodeID(f.snap.prevFocusOverlays, tree.activeModalID) >= 0 {
			curFocus = w.recoverLostFocus(tree, root, nextStack, resolveRef)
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
	return nextStack, curFocus, curVisible, intentFocus, intentHandled
}

func (w *Window) settleFocusOnCommit(root *RenderNode, hadExplicitScroll bool, suppressedFocusSeq uint64) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	tree := w.pipeline.tree
	f := &w.focus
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

		const focusDirty = dirtyStyle | dirtyPaint | dirtySummary | dirtySemantics
		if oldNode := tree.arena.resolve(startFocus); oldNode != nil && oldNode.id != curFocus {
			oldNode.flags &^= flagHasFocus
			if oldNode.flags&flagInteractionScope != 0 {
				oldNode.addInhDirtyMask(inhInteraction)
			}
			tree.markDirty(oldNode, focusDirty)
			if oldNode.kind == kindTextLink {
				markTextLinkVisualDirty(tree, oldNode, true)
			}
		}
		if startFocus != 0 && curFocus != startFocus {
			markFocusVirtualScrollAncestorsDirty(tree, startFocus)
		}
		if newNode := tree.arena.resolve(curFocus); newNode != nil {
			newNode.flags |= flagHasFocus
			if curFocus != startFocus && newNode.flags&flagInteractionScope != 0 {
				newNode.addInhDirtyMask(inhInteraction)
			}
			tree.markDirty(newNode, focusDirty)
			if newNode.kind == kindTextLink {
				markTextLinkVisualDirty(tree, newNode, true)
			}
		}
	}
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
	w.migrateActiveEditSession(tree, curFocus)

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

// bumpActiveEditPasteEpoch advances activeEdit.pasteEpoch while an editable
// session is active, invalidating any in-flight asynchronous paste reads.
// Shared across Window.setActive(false), Window.hide(), and modal panel guards.
func (w *Window) bumpActiveEditPasteEpoch() {
	if w == nil {
		return
	}
	w.async.abortPasteQueue()
	if !w.focus.activeEdit.nodeID.Valid() {
		return
	}
	w.focus.nextPasteEpoch++
	w.focus.activeEdit.pasteEpoch = w.focus.nextPasteEpoch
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
				tree.markDirty(cur, dirtyPostLayout)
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
	f.activeEdit = activeEditSession{
		nodeID:     newEditNode,
		state:      newState,
		onEditEnd:  newOnEditEnd,
		readOnly:   newReadOnly,
		pasteEpoch: nextEpoch,
	}
	if old.onEditEnd == nil || w.pipeline == nil {
		return
	}
	oldID := old.nodeID
	if oldTarget := tree.arena.resolve(oldID); oldTarget == nil || oldTarget.flags&flagDead != 0 {
		return
	}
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
		cb(cx, EditEndEvent{Changed: changed})
	})
}

func focusRingVisibleFor(n *RenderNode, th *Theme, focusVisible bool) bool {
	if n == nil ||
		n.flags&flagHasFocus == 0 ||
		!focusVisible ||
		n.bounds.Empty() ||
		th == nil ||
		th.Focus.Resolve(th).A <= 0 {
		return false
	}
	rs, _ := n.effectiveResolvedStyle()
	return !rs.focusRingHidden()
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
	if cx.guardExpired(op) {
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
	if cx.guardExpired(op) {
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
	if cx.guardExpired("Cx.App") {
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
