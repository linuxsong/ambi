//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"image"
	"math"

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

	winEpoch       uint64
	pubEpoch       uint64
	policyGen      uint64
	active         bool
	closed         bool
	focused        bool
	root           *platform.AXNode
	dirty          bool
	byKey          map[nodeKey]nodeEntry
	focusedFieldID string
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
			a.dirty = false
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
		a.dirty = a.root != nil
		a.notifyChanged()
		return
	}
	if targetEpoch != a.winEpoch {
		// Same-state epoch swap: clear previous key mappings and force a full
		// rebuild on the next RequestFrame() -> Update() pass.
		a.byKey = nil
		a.focusedFieldID = ""
		a.winEpoch = targetEpoch
		a.policyGen = targetPolicyGen
		a.pubEpoch++
		a.dirty = a.root != nil
		a.notifyChanged()
		return
	}
	if targetPolicyGen != a.policyGen {
		a.policyGen = targetPolicyGen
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
	if a.active && a.root != nil && !a.dirty {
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
	if a.active && a.root != nil && !a.dirty {
		a.publishCurrentTree()
	}
}

// Announce is a no-op until ADR-135 stage 1C.
func (a *WindowAdapter) Announce(string, bool) {}

// ClearAnnouncements is a no-op until ADR-135 stage 1C.
func (a *WindowAdapter) ClearAnnouncements() {}

// Update builds and publishes the latest staged tree if active and dirty.
func (a *WindowAdapter) Update() {
	if a == nil || a.closed || !a.active || !a.dirty {
		return
	}
	a.dirty = false
	if a.root == nil {
		a.byKey = nil
		a.focusedFieldID = ""
		a.mgr.clearWindowTree(a.winID, a.policyGen, a.winEpoch)
		return
	}
	a.publishCurrentTree()
}

func (a *WindowAdapter) publishCurrentTree() {
	ws, nextKeys, focusedFieldID := buildWindowSnapshot(
		a.winID,
		a.winEpoch,
		a.pubEpoch,
		a.order,
		a.root,
		a.focused,
		a.scale,
		a.hasBounds,
		a.inner,
		a.byKey,
		&a.mgr.nextID,
		&a.mgr.nextIncarnation,
	)
	if a.mgr.commitWindowSnapshot(a.winID, a.policyGen, a.winEpoch, ws) {
		a.byKey = nextKeys
		a.focusedFieldID = focusedFieldID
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

func (a *WindowAdapter) executeWriteSlot(q *epochWriteQueue, slot *writeSlot) {
	if a.closed || !a.active || a.winEpoch != q.winEpoch || slot.req.pubEpoch != a.pubEpoch {
		q.settle(slot.seq, false)
		return
	}
	if a.handler == nil || slot.req.actionNodeID == "" {
		q.settle(slot.seq, false)
		return
	}
	node := a.liveActionNode(slot.req)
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
	default:
		q.settle(slot.seq, false)
	}
}

func (a *WindowAdapter) liveActionNode(req writeRequest) *platform.AXNode {
	entry, ok := a.byKey[nodeKey{hasRawID: true, rawID: req.actionNodeID}]
	if !ok || entry.id != req.nodeID || entry.incarnation != req.incarnation {
		return nil
	}
	node := findUniqueAXNodeByID(a.root, req.actionNodeID)
	if !req.fp.matches(node) {
		return nil
	}
	return node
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
	childTP := planTablePtr(n)
	if !isRoot && isRetainedTableWrapper(tp, n) {
		childTP = tp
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
	a.mgr.unregisterWindow(a)
}
