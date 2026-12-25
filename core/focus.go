package core

import (
	"errors"
	"fmt"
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

type pendingFocusIntent struct {
	kind    focusIntentKind
	nodeID  NodeID
	ref     *Ref
	visible bool
}

type prevRovingScope struct {
	groupID  NodeID
	items    []NodeID
	lostSlot NodeID
}

type preFrameFocusSnapshot struct {
	hasSnapshot  bool
	tabOrder     []NodeID
	rovingScopes []prevRovingScope
	tabAnchor    NodeID
}

type focusState struct {
	nodeID       NodeID
	focusVisible bool
	pending      pendingFocusIntent
	pendingSeq   uint64
	snap         preFrameFocusSnapshot
}

func canReceiveFocus(_ *treeStore, n *RenderNode) bool {
	return n != nil &&
		n.flags&flagDead == 0 &&
		n.flags&flagFocusable != 0 &&
		n.flags&flagHidden == 0 &&
		n.flags&flagDisabled == 0 &&
		!nodeBlockedByOverlay(n)
}

func isTabStop(t *treeStore, n *RenderNode) bool {
	return canReceiveFocus(t, n)
}

func collectAllTabStops(t *treeStore, root *RenderNode, dst []NodeID) []NodeID {
	dst = collectTabStops(t, root, dst)
	if t == nil {
		return dst
	}
	for _, id := range t.overlays {
		ovNode := t.arena.resolve(id)
		if ovNode == nil || ovNode.flags&(flagDead|flagHidden|flagDisabled) != 0 || nodeBlockedByOverlay(ovNode) {
			continue
		}
		for _, ch := range ovNode.children {
			dst = collectTabStops(t, ch, dst)
		}
	}
	return dst
}

func collectTabStops(t *treeStore, n *RenderNode, dst []NodeID) []NodeID {
	if n == nil || n.flags&(flagDead|flagHidden|flagDisabled) != 0 || n.isOverlayHost() {
		return dst
	}
	if isActiveRovingGroup(n) {
		if stop := rovingStop(t, n); stop != nil {
			dst = append(dst, stop.id)
		}
		return dst
	}
	if isTabStop(t, n) {
		dst = append(dst, n.id)
	}
	for _, ch := range n.children {
		dst = collectTabStops(t, ch, dst)
	}
	return dst
}

func (w *Window) ensurePreFrameFocusSnapshot(tree *treeStore) {
	if w == nil || tree == nil || w.focus.nodeID == 0 || w.focus.snap.hasSnapshot {
		return
	}
	s := &w.focus.snap
	s.tabOrder = collectAllTabStops(tree, tree.rootNode(), s.tabOrder[:0])
	focused := tree.arena.resolve(w.focus.nodeID)
	s.rovingScopes = capturePreFrameRovingScopes(tree, focused, s.rovingScopes[:0])
	s.tabAnchor = w.focus.nodeID
	if owner := rovingTabOwner(focused); owner != nil {
		if stop := rovingStop(tree, owner); stop != nil {
			s.tabAnchor = stop.id
		}
	}
	s.hasSnapshot = true
}

func (w *Window) releasePreFrameFocusSnapshot() {
	s := &w.focus.snap
	s.hasSnapshot = false
	s.tabAnchor = 0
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
}

func (w *Window) recoverLostFocus(tree *treeStore, root *RenderNode) NodeID {
	s := &w.focus.snap
	for _, sc := range s.rovingScopes {
		g := tree.arena.resolve(sc.groupID)
		if !isActiveRovingGroup(g) {
			continue
		}
		var curBuf [32]NodeID
		curItems := collectRovingSlotIDs(tree, g, g, curBuf[:0])
		if len(curItems) == 0 {
			continue
		}
		if next := recoverSequentialNeighbor(sc.items, curItems, sc.lostSlot); next != 0 {
			return next
		}
	}
	var curBuf [32]NodeID
	curOrder := collectAllTabStops(tree, root, curBuf[:0])
	return recoverSequentialNeighbor(s.tabOrder, curOrder, s.tabAnchor)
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

func (w *Window) resolveFocusIntent(tree *treeStore, intent pendingFocusIntent, startFocus NodeID, startVisible bool) (NodeID, bool, bool) {
	switch intent.kind {
	case focusIntentBlur:
		return 0, false, true
	case focusIntentNode:
		if canReceiveFocus(tree, tree.arena.resolve(intent.nodeID)) {
			return intent.nodeID, intent.visible, true
		}
		w.reportWindowError(fmt.Errorf("%w: node %d", errInvalidFocusTarget, intent.nodeID))
		return startFocus, startVisible, false
	case focusIntentRef:
		var targetID NodeID
		if intent.ref != nil && tree.refs != nil {
			targetID = tree.refs[intent.ref]
		}
		if canReceiveFocus(tree, tree.arena.resolve(targetID)) {
			return targetID, intent.visible, true
		}
		w.reportWindowError(fmt.Errorf("%w: ref resolved to node %d", errInvalidFocusTarget, targetID))
		return startFocus, startVisible, false
	default:
		return startFocus, startVisible, false
	}
}

func (w *Window) settleFocusOnCommit(root *RenderNode) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	tree := w.pipeline.tree
	f := &w.focus
	startFocus := f.nodeID
	startVisible := f.focusVisible
	intent := f.pending
	f.pending = pendingFocusIntent{}

	newID, newVisible, handled := w.resolveFocusIntent(tree, intent, startFocus, startVisible)
	if !handled && newID == startFocus && startFocus != 0 && !canReceiveFocus(tree, tree.arena.resolve(startFocus)) {
		newID = w.recoverLostFocus(tree, root)
		if newID == 0 {
			newVisible = false
		} else {
			newVisible = startVisible
		}
	}

	w.releasePreFrameFocusSnapshot()
	recordRovingFocus(tree, newID)

	if newID == startFocus && newVisible == startVisible {
		return
	}
	f.nodeID = newID
	f.focusVisible = newVisible

	const focusDirty = dirtyStyle | dirtyPaint | dirtySummary | dirtySemantics
	if oldNode := tree.arena.resolve(startFocus); oldNode != nil && oldNode.id != newID {
		oldNode.flags &^= flagHasFocus
		tree.markDirty(oldNode, focusDirty)
	}
	if newNode := tree.arena.resolve(newID); newNode != nil {
		newNode.flags |= flagHasFocus
		tree.markDirty(newNode, focusDirty)
	}
}

func focusRingVisibleFor(n *RenderNode, th *Theme, focusVisible bool) bool {
	return n != nil &&
		n.flags&flagHasFocus != 0 &&
		focusVisible &&
		!n.bounds.Empty() &&
		th != nil &&
		th.Focus.Resolve(th).A > 0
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

func (w *Window) requestFocusNode(id NodeID) {
	if w == nil || w.closed {
		return
	}
	if !id.Valid() {
		w.reportWindowError(fmt.Errorf("%w: zero NodeID", errInvalidFocusTarget))
		return
	}
	w.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: id, visible: true}
	w.focus.pendingSeq++
	w.wakeIfNeedsNextFrame()
}

func (w *Window) requestFocusRef(r *Ref) {
	if w == nil || w.closed {
		return
	}
	if r == nil {
		w.reportWindowError(fmt.Errorf("%w: nil Ref", errInvalidFocusTarget))
		return
	}
	w.focus.pending = pendingFocusIntent{kind: focusIntentRef, ref: r, visible: true}
	w.focus.pendingSeq++
	w.wakeIfNeedsNextFrame()
}

func (w *Window) requestBlur() {
	if w == nil || w.closed {
		return
	}
	w.focus.pending = pendingFocusIntent{kind: focusIntentBlur}
	w.focus.pendingSeq++
	w.wakeIfNeedsNextFrame()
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
	if cx == nil || cx.app == nil {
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
