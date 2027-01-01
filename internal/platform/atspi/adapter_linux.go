//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"image"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var (
	_ linuxdesktop.AccessibilityAdapter = (*WindowAdapter)(nil)
	_ linuxdesktop.BoundsAdapter        = (*WindowAdapter)(nil)
)

// WindowAdapter bridges one platform window's UI thread to the shared native
// AT-SPI2 busManager. All fields are owned exclusively by the window UI thread.
type WindowAdapter struct {
	mgr     *busManager
	winID   uint64
	order   uint64
	handler platform.Handler
	post    func(func())
	changed func()
	scale   float64

	hasBounds bool
	outer     image.Rectangle
	inner     image.Rectangle

	winEpoch         uint64
	pubEpoch         uint64
	policyGen        uint64
	active           bool
	closed           bool
	focused          bool
	root             *platform.AXNode
	dirty            bool
	byKey            map[nodeKey]nodeEntry
	focusedFieldID   string
	textCache        map[uint64]*fieldTextState
	announceQueue    []announceItem
	fallbackAnnounce fallbackAnnounceState
	stateSeq         uint64
}

// NewWindowAdapter registers a window with the shared native AT-SPI2 manager.
func NewWindowAdapter(handler platform.Handler, scale float64, post func(func()), changed func()) *WindowAdapter {
	return newWindowAdapter(sharedBusManager, handler, scale, post, changed)
}

func newWindowAdapter(mgr *busManager, handler platform.Handler, scale float64, post func(func()), changed func()) *WindowAdapter {
	if mgr == nil || post == nil {
		return nil
	}
	a := &WindowAdapter{
		mgr:     mgr,
		winID:   mgr.nextWinID.Add(1),
		order:   mgr.nextOrder.Add(1),
		handler: handler,
		post:    post,
		changed: changed,
		scale:   normalizeScale(scale),
	}
	mgr.registerWindow(a)
	return a
}

func (a *WindowAdapter) notifyChanged() {
	if a.changed != nil {
		a.changed()
	}
}

func (a *WindowAdapter) publishBarrierChanged(snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch uint64) bool {
	return a.closed || !a.active || a.stateSeq != snapSeq ||
		a.winEpoch != snapWinEpoch || a.policyGen != snapPolicyGen || a.pubEpoch != snapPubEpoch
}

func (a *WindowAdapter) syncFromManager() {
	if a.closed {
		return
	}
	targetActive, targetEpoch, targetPolicyGen := a.mgr.windowTarget(a.winID)
	if !targetActive {
		if a.active || a.winEpoch != 0 {
			a.active = false
			a.winEpoch = 0
			a.policyGen = targetPolicyGen
			a.pubEpoch++
			a.root = nil
			a.byKey = nil
			a.focusedFieldID = ""
			a.textCache = nil
			a.resetAnnouncements()
			a.dirty = false
			a.stateSeq++
			a.notifyChanged()
		}
		return
	}
	if !a.active {
		a.active = true
		a.winEpoch = targetEpoch
		a.policyGen = targetPolicyGen
		a.pubEpoch++
		a.byKey = nil
		a.focusedFieldID = ""
		a.textCache = nil
		a.resetAnnouncements()
		a.dirty = a.root != nil
		a.stateSeq++
		a.notifyChanged()
		return
	}
	if targetEpoch != a.winEpoch {
		// Same-state epoch swap: clear previous key mappings and force a full
		// rebuild on the next RequestFrame() -> Update() pass.
		a.byKey = nil
		a.focusedFieldID = ""
		a.textCache = nil
		a.resetAnnouncements()
		a.winEpoch = targetEpoch
		a.policyGen = targetPolicyGen
		a.pubEpoch++
		a.dirty = a.root != nil
		a.stateSeq++
		a.notifyChanged()
		return
	}
	if targetPolicyGen != a.policyGen {
		a.policyGen = targetPolicyGen
		a.stateSeq++
	}
	wasDirty := a.dirty
	if a.detachFallbackIfListenerOnline() {
		if !wasDirty {
			a.publishCurrentTree()
		}
		return
	}
	if a.fallbackAnnounce.slotID == 0 && a.mgr.hasAnnounceListener.Load() && len(a.announceQueue) > 0 && !a.dirty {
		a.flushOrPublishAnnouncements()
		return
	}
}

// Publishes reports whether this window is actively publishing on AT-SPI2.
func (a *WindowAdapter) Publishes() bool {
	return a != nil && a.active && !a.closed
}

// SetRoot stages the committed semantic root for the end-of-frame Update pass.
func (a *WindowAdapter) SetRoot(root *platform.AXNode) {
	if a == nil || a.closed {
		return
	}
	a.root = root
	if root == nil {
		a.resetAnnouncements()
	}
	a.stateSeq++
	if a.active {
		a.dirty = true
	}
}

// SetFocused updates the window focus state.
func (a *WindowAdapter) SetFocused(focused bool) {
	if a == nil || a.closed || a.focused == focused {
		return
	}
	a.focused = focused
	a.stateSeq++
	if a.active && a.root != nil && !a.dirty {
		a.dirty = true
		a.publishCurrentTree()
	}
}

// SetWindowBounds updates X11 window screen bounds and refreshes the published
// snapshot immediately when active.
func (a *WindowAdapter) SetWindowBounds(outer, inner image.Rectangle) {
	if a == nil || a.closed {
		return
	}
	if a.hasBounds && a.outer == outer && a.inner == inner {
		return
	}
	a.hasBounds = true
	a.outer = outer
	a.inner = inner
	a.stateSeq++
	if a.active && a.root != nil && !a.dirty {
		a.dirty = true
		a.publishCurrentTree()
	}
}

// Update builds and publishes the latest staged tree if active and dirty,
// or refreshes live text snapshots when only text state changed.
func (a *WindowAdapter) Update() {
	if a == nil || a.closed || !a.active {
		return
	}
	a.detachFallbackIfListenerOnline()
	if !a.dirty {
		if len(a.announceQueue) > 0 && a.root != nil {
			a.flushOrPublishAnnouncements()
			return
		}
		if len(a.textCache) > 0 && a.root != nil {
			a.refreshTextSnapshots()
		}
		return
	}
	if a.root == nil {
		if a.mgr.clearWindowTree(a.winID, a.policyGen, a.winEpoch) {
			a.byKey = nil
			a.focusedFieldID = ""
			a.textCache = nil
			a.resetAnnouncements()
			a.dirty = false
			a.stateSeq++
		}
		return
	}
	a.publishCurrentTree()
}

func (a *WindowAdapter) publishCurrentTree() {
	snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch := a.stateSeq, a.winEpoch, a.policyGen, a.pubEpoch
	abort := func() bool {
		return a.publishBarrierChanged(snapSeq, snapWinEpoch, snapPolicyGen, snapPubEpoch)
	}
	ws, nextKeys, focusedFieldID, nextTextCache, aborted := buildWindowSnapshotWithText(
		a.winID,
		snapWinEpoch,
		snapPubEpoch,
		a.order,
		a.root,
		a.focused,
		a.scale,
		a.hasBounds,
		a.inner,
		a.byKey,
		&a.mgr.nextID,
		&a.mgr.nextIncarnation,
		a.handler,
		a.textCache,
		abort,
	)
	if aborted || abort() {
		return
	}
	nextFallback, consumed := a.applyFallbackAnnouncementForBuild(ws)
	preserveStep := nextFallback.attached && (nextFallback.publishedMsg != a.fallbackAnnounce.publishedMsg || nextFallback.liveMode != a.fallbackAnnounce.liveMode)
	if a.mgr.commitWindowSnapshotMode(a.winID, snapPolicyGen, snapWinEpoch, ws, preserveStep) {
		a.byKey = nextKeys
		a.focusedFieldID = focusedFieldID
		a.textCache = nextTextCache
		a.fallbackAnnounce = nextFallback
		if consumed > 0 {
			a.announceQueue = a.announceQueue[consumed:]
			if len(a.announceQueue) == 0 {
				a.announceQueue = nil
			}
		}
		a.dirty = false
		a.stateSeq++
		if !a.flushDirectAnnouncements() && ws.rootID != 0 && len(a.announceQueue) > 0 && a.post != nil {
			a.post(func() {
				if !a.closed && a.active && a.winEpoch == snapWinEpoch && len(a.announceQueue) > 0 && !a.dirty {
					a.Update()
				}
			})
		}
	}
}

func (a *WindowAdapter) drainWriteQueue(q *epochWriteQueue) {
	if a == nil || a.closed || !a.active || a.winEpoch != q.winEpoch {
		return
	}
	for {
		slot := q.drainReady()
		if slot == nil {
			return
		}
		a.runWriteSlot(q, slot)
	}
}

// runWriteSlot guards against panics after the queue drain entrance checks have
// passed, retiring the queue without swallowing the panic.
func (a *WindowAdapter) runWriteSlot(q *epochWriteQueue, slot *writeSlot) {
	completed := false
	defer func() {
		if !completed {
			q.retire()
		}
	}()
	a.executeWriteSlot(q, slot)
	completed = true
}

func (a *WindowAdapter) writeSlotActive(q *epochWriteQueue, slot *writeSlot) bool {
	return !a.closed && a.active && a.winEpoch == q.winEpoch && slot.req.pubEpoch == a.pubEpoch
}

func (a *WindowAdapter) executeWriteSlot(q *epochWriteQueue, slot *writeSlot) {
	if !a.writeSlotActive(q, slot) {
		q.settle(slot.seq, false)
		return
	}
	if a.handler == nil || slot.req.actionNodeID == "" {
		q.settle(slot.seq, false)
		return
	}
	var node *platform.AXNode
	if slot.req.kind == writeGrabFocus {
		node = a.liveFocusNode(slot.req)
	} else {
		node = a.liveActionNode(slot.req)
	}
	if node == nil {
		q.settle(slot.seq, false)
		return
	}
	switch slot.req.kind {
	case writeGrabFocus:
		if !isFocusableNode(node) {
			q.settle(slot.seq, false)
			return
		}
		a.mgr.noteExternal()
		a.handler.AXAction(slot.req.actionNodeID, "focus")
		q.settle(slot.seq, true)
	case writeDoAction:
		if !isActionValidNow(node, slot.req.actionName) {
			q.settle(slot.seq, false)
			return
		}
		a.mgr.noteExternal()
		a.handler.AXAction(slot.req.actionNodeID, slot.req.actionName)
		q.settle(slot.seq, true)
	case writeSetValue:
		vh, ok := a.handler.(platform.AXValueHandler)
		if !ok || !axplan.CanAXSetValue(node) || !axplan.IsRangedControl(node) {
			q.settle(slot.seq, false)
			return
		}
		v := slot.req.valueFloat
		if math.IsNaN(v) || math.IsInf(v, 0) || v < *node.Min || v > *node.Max {
			q.settle(slot.seq, false)
			return
		}
		if axplan.TargetIsComposing(slot.req.actionNodeID, a.handler, a.focusedFieldID) {
			q.settle(slot.seq, false)
			return
		}
		a.mgr.noteExternal()
		vh.AXSetValue(slot.req.actionNodeID, slot.req.valueStr)
		q.settle(slot.seq, true)
	case writeAddRowSelection:
		a.executeRowSelectionWrite(q, slot, node, true)
	case writeRemoveRowSelection:
		a.executeRowSelectionWrite(q, slot, node, false)
	case writeSelectChild:
		a.executeSingleSelectionWrite(q, slot, node, true)
	case writeDeselectChild:
		a.executeSingleSelectionWrite(q, slot, node, false)
	case writeSelectAll:
		a.executeBatchSelectionWrite(q, slot, node, true)
	case writeClearSelection:
		a.executeBatchSelectionWrite(q, slot, node, false)
	case writeSetCaretOffset, writeSetSelection, writeAddSelection, writeRemoveSelection:
		a.executeTextWriteSlot(q, slot, node)
	case writeSetTextContents, writeInsertText, writeDeleteText:
		a.executeEditableTextWriteSlot(q, slot, node)
	default:
		q.settle(slot.seq, false)
	}
}

func (a *WindowAdapter) liveNodeByIdentity(rawID string, nodeID, incarnation uint64, fp actionFingerprint, focus bool) *platform.AXNode {
	if rawID == "" {
		return nil
	}
	entry, ok := a.byKey[nodeKey{hasRawID: true, rawID: rawID}]
	if !ok || entry.id != nodeID || entry.incarnation != incarnation {
		return nil
	}
	node := findUniqueAXNodeByID(a.root, rawID)
	matched := fp.matches(node)
	if focus {
		matched = fp.matchesFocus(node)
	}
	if !matched {
		return nil
	}
	return node
}

func (a *WindowAdapter) liveActionNode(req writeRequest) *platform.AXNode {
	return a.liveNodeByIdentity(req.actionNodeID, req.nodeID, req.incarnation, req.fp, false)
}

func (a *WindowAdapter) liveFocusNode(req writeRequest) *platform.AXNode {
	return a.liveNodeByIdentity(req.actionNodeID, req.nodeID, req.incarnation, req.fp, true)
}

func (a *WindowAdapter) liveTargetNode(req writeRequest) *platform.AXNode {
	return a.liveNodeByIdentity(req.targetActionID, req.targetNodeID, req.targetIncarnation, req.targetFP, false)
}

func isContainerEligibleForSelection(container *platform.AXNode, tp *axplan.TablePlan, requireMulti bool) bool {
	if container == nil || container.Disabled {
		return false
	}
	if container.Role == "list" && !axplan.IsInteractiveList(container) {
		return false
	}
	if requireMulti {
		return container.Multiselectable || (tp != nil && tp.DataListMultiselectable)
	}
	return true
}

func selectionActionForWrite(n *platform.AXNode, containerRole string, inInteractiveList, wantSelected bool) (action string, alreadyAtGoal bool, ok bool) {
	if wantSelected {
		return selectActionForNode(n, containerRole, inInteractiveList)
	}
	return deselectActionForNode(n)
}

func (a *WindowAdapter) executeRowSelectionWrite(q *epochWriteQueue, slot *writeSlot, container *platform.AXNode, wantSelected bool) {
	if !axplan.IsTableContainerRole(container.Role) {
		q.settle(slot.seq, false)
		return
	}
	row := a.liveTargetNode(slot.req)
	if row == nil || row.Role != "row" {
		q.settle(slot.seq, false)
		return
	}
	tp := axplan.PlanTable(container)
	if !isNonHeaderTableRow(&tp, row) {
		q.settle(slot.seq, false)
		return
	}
	action, alreadyAtGoal, ok := selectionActionForWrite(row, container.Role, false, wantSelected)
	if !ok {
		q.settle(slot.seq, false)
		return
	}
	if alreadyAtGoal {
		q.settle(slot.seq, true)
		return
	}
	a.mgr.noteExternal()
	a.handler.AXAction(slot.req.targetActionID, action)
	q.settle(slot.seq, true)
}

func isNonHeaderTableRow(tp *axplan.TablePlan, row *platform.AXNode) bool {
	for _, tc := range tp.Children {
		if tc.Node == row {
			return !tc.IsHeader
		}
	}
	return false
}

func (a *WindowAdapter) executeSingleSelectionWrite(q *epochWriteQueue, slot *writeSlot, container *platform.AXNode, wantSelected bool) {
	tp := planTablePtr(container)
	if !isContainerEligibleForSelection(container, tp, false) {
		q.settle(slot.seq, false)
		return
	}
	target := a.liveTargetNode(slot.req)
	if target == nil {
		q.settle(slot.seq, false)
		return
	}
	members := collectDirectSelectableChildren(container, tp)
	if !slices.Contains(members, target) {
		q.settle(slot.seq, false)
		return
	}
	inInteractiveList := container.Role == "list"
	action, alreadyAtGoal, ok := selectionActionForWrite(target, container.Role, inInteractiveList, wantSelected)
	if !ok {
		q.settle(slot.seq, false)
		return
	}
	if alreadyAtGoal {
		q.settle(slot.seq, true)
		return
	}
	a.mgr.noteExternal()
	a.handler.AXAction(slot.req.targetActionID, action)
	q.settle(slot.seq, true)
}

type plannedSelectTarget struct {
	id         string
	entry      nodeEntry
	hasEntry   bool
	fp         actionFingerprint
	actionName string
}

func (a *WindowAdapter) planBatchSelection(container *platform.AXNode, tp *axplan.TablePlan, wantSelected bool) ([]plannedSelectTarget, bool) {
	members := collectDirectSelectableChildren(container, tp)
	inInteractiveList := container.Role == "list"
	var planned []plannedSelectTarget
	for _, m := range members {
		if m.Selected == wantSelected {
			continue
		}
		if m.Disabled || findUniqueAXNodeByID(a.root, m.ID) != m {
			return nil, false
		}
		action, alreadyAtGoal, ok := selectionActionForWrite(m, container.Role, inInteractiveList, wantSelected)
		if !ok {
			return nil, false
		}
		if alreadyAtGoal || action == "" {
			continue
		}
		entry, hasEntry := a.byKey[nodeKey{hasRawID: true, rawID: m.ID}]
		planned = append(planned, plannedSelectTarget{
			id:         m.ID,
			entry:      entry,
			hasEntry:   hasEntry,
			fp:         captureFingerprint(m),
			actionName: action,
		})
	}
	return planned, true
}

func (a *WindowAdapter) revalidateBatchContainer(q *epochWriteQueue, slot *writeSlot, wantSelected bool) (*platform.AXNode, *axplan.TablePlan, string) {
	if !a.writeSlotActive(q, slot) {
		return nil, nil, "window became inactive during batch selection"
	}
	container := a.liveActionNode(slot.req)
	if container == nil {
		return nil, nil, "selection container changed or closed during batch update"
	}
	tp := planTablePtr(container)
	if !isContainerEligibleForSelection(container, tp, wantSelected) {
		return nil, nil, "selection container lost eligibility during batch update"
	}
	return container, tp, ""
}

func (a *WindowAdapter) revalidateBatchTarget(
	container *platform.AXNode,
	members []*platform.AXNode,
	item *plannedSelectTarget,
	wantSelected bool,
) (skip bool, errMsg string) {
	target := findUniqueAXNodeByID(a.root, item.id)
	if target == nil || !slices.Contains(members, target) {
		return false, "selection member removed or ambiguous during batch update"
	}
	if item.hasEntry {
		curEntry, ok := a.byKey[nodeKey{hasRawID: true, rawID: item.id}]
		if !ok || curEntry != item.entry {
			return false, "selection member identity changed during batch update"
		}
	}
	// Check non-Actions identity fields before comparing Selected so a legitimate
	// select->deselect action toggle after a synchronous SetRoot never causes a false failure.
	if !item.fp.matchesIdentity(target) {
		return false, "selection member state drifted during batch update"
	}
	if target.Selected == wantSelected {
		return true, ""
	}
	if !item.fp.matches(target) {
		return false, "selection member actions drifted during batch update"
	}
	action, alreadyAtGoal, ok := selectionActionForWrite(target, container.Role, container.Role == "list", wantSelected)
	if !ok || (!alreadyAtGoal && action != item.actionName) {
		return false, "selection action became unavailable during batch update"
	}
	return false, ""
}

func (a *WindowAdapter) executeBatchSelectionWrite(q *epochWriteQueue, slot *writeSlot, container *platform.AXNode, wantSelected bool) {
	tp := planTablePtr(container)
	if !isContainerEligibleForSelection(container, tp, wantSelected) {
		q.settle(slot.seq, false)
		return
	}
	initialRoot := a.root
	planned, ok := a.planBatchSelection(container, tp, wantSelected)
	if !ok {
		q.settle(slot.seq, false)
		return
	}
	if len(planned) == 0 {
		q.settle(slot.seq, true)
		return
	}
	for i := range planned {
		item := &planned[i]
		curContainer, curTP, errMsg := a.revalidateBatchContainer(q, slot, wantSelected)
		if errMsg != "" {
			q.settleErr(slot.seq, errFailed, errMsg)
			return
		}
		members := collectDirectSelectableChildren(curContainer, curTP)
		skip, errMsg := a.revalidateBatchTarget(curContainer, members, item, wantSelected)
		if errMsg != "" {
			q.settleErr(slot.seq, errFailed, errMsg)
			return
		}
		if skip {
			continue
		}
		a.mgr.noteExternal()
		a.handler.AXAction(item.id, item.actionName)
	}
	finalContainer, finalTP, errMsg := a.revalidateBatchContainer(q, slot, wantSelected)
	if errMsg != "" {
		q.settleErr(slot.seq, errFailed, errMsg)
		return
	}
	if a.root != initialRoot {
		for _, m := range collectDirectSelectableChildren(finalContainer, finalTP) {
			if m.Selected != wantSelected {
				q.settleErr(slot.seq, errFailed, "selection changed during batch update")
				return
			}
		}
	}
	q.settle(slot.seq, true)
}

type uniqueNodeFinder struct {
	target    string
	visiting  map[*platform.AXNode]struct{}
	found     *platform.AXNode
	ambiguous bool
}

// findUniqueAXNodeByID traverses the semantic tree identically to scanUniqueIDs
// and buildNode (skipping nil/webview, cycles, flattened groups, table wrappers,
// and nodes deeper than maxTreeDepth), returning a node only when its ID is unique.
func findUniqueAXNodeByID(root *platform.AXNode, id string) *platform.AXNode {
	if root == nil || root.Role == "webview" || id == "" {
		return nil
	}
	f := uniqueNodeFinder{
		target:   id,
		visiting: make(map[*platform.AXNode]struct{}),
	}
	f.walk(root, nil, 0)
	if f.ambiguous {
		return nil
	}
	return f.found
}

func (f *uniqueNodeFinder) walk(n *platform.AXNode, tp *axplan.TablePlan, depth int) {
	if f.ambiguous || n == nil || n.Role == "webview" || depth > maxTreeDepth {
		return
	}
	if _, seen := f.visiting[n]; seen {
		return
	}
	f.visiting[n] = struct{}{}
	defer delete(f.visiting, n)

	isRoot := depth == 0
	if !isRoot && isTablePassthrough(tp, n) {
		for _, child := range n.Children {
			f.walk(child, tp, depth+1)
		}
		return
	}
	if shouldFlattenGroup(n, isRoot) {
		for _, child := range n.Children {
			f.walk(child, nil, depth+1)
		}
		return
	}
	if n.ID == f.target {
		if f.found != nil {
			f.ambiguous = true
			return
		}
		f.found = n
	}
	var childTP *axplan.TablePlan
	if !isRoot {
		childTP = planTablePtr(n)
		if isRetainedTableWrapper(tp, n) {
			childTP = tp
		}
	}
	for _, child := range n.Children {
		f.walk(child, childTP, depth+1)
	}
}

// Close detaches the window from busManager, removes any unsynchronized
// winEpoch mapping immediately, and retires associated write queues.
func (a *WindowAdapter) Close() {
	if a == nil || a.closed {
		return
	}
	a.closed = true
	a.active = false
	a.root = nil
	a.dirty = false
	a.byKey = nil
	a.focusedFieldID = ""
	a.textCache = nil
	a.resetAnnouncements()
	a.stateSeq++
	a.mgr.unregisterWindow(a)
}
