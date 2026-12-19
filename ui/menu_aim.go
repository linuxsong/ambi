package ui

import (
	"slices"
	"strings"
	"time"
)

const (
	maxMenuDepth     = 8 // depths 0..7 (8 menu levels total)
	menuSubOpenDelay = 100 * time.Millisecond
	menuAimGrace     = 250 * time.Millisecond
	menuAimPad       = float32(4) // vertical tolerance for aiming-cone vertices (logical px)
)

type menuTimerKind uint8

const (
	menuTimerNone menuTimerKind = iota
	menuTimerOpen
	menuTimerAimGrace
)

type menuAimRuntime struct {
	cancel           func()
	timerMS          *menuState
	timerKind        menuTimerKind
	timerDepth       int
	timerItem        string
	timerSeq         uint64
	lastPointerMS    *menuState
	lastPointerDepth int
}

type menuLayerHook struct {
	ms    *menuState
	depth int
}

func (mh *menuLayerHook) parentFlipped() bool {
	if mh == nil || mh.depth <= 0 {
		return false
	}
	if parent := mh.ms.level(mh.depth - 1); parent != nil {
		return parent.flipped
	}
	return false
}

func (w *windowRuntime) menuTimerAllowed() bool {
	return !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && !w.isModalBlocked()
}

// cancelMenuTimer stops any pending submenu open or aiming-cone grace timer.
// Passing a non-nil ms cancels only when that menu owns the active timer.
func (w *windowRuntime) cancelMenuTimer(ms *menuState) {
	if w.verifying() || w.rechecking {
		return
	}
	a := &w.menuAim
	if ms != nil && a.timerMS != ms {
		return
	}
	prev := a.timerMS
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.timerMS = nil
	a.timerKind = menuTimerNone
	a.timerDepth = 0
	a.timerItem = ""
	a.timerSeq++
	if prev != nil && prev.stack != nil {
		prev.stack.aimTimerSeq++
	}
}

func (w *windowRuntime) clearMenuPointerState(ms *menuState) {
	if w.verifying() || w.rechecking {
		return
	}
	prevTimerMS := w.menuAim.timerMS
	prevLastMS := w.menuAim.lastPointerMS
	w.cancelMenuTimer(ms)
	if ms != nil {
		ms.clearAim()
	} else {
		prevTimerMS.clearAim()
		prevLastMS.clearAim()
		if active := w.activePopupMenu(w.presented); active != nil {
			active.clearAim()
		}
	}
	if ms == nil || w.menuAim.lastPointerMS == ms {
		w.menuAim.lastPointerMS = nil
		w.menuAim.lastPointerDepth = -1
	}
}

func (w *windowRuntime) menuTimerCurrent(ms *menuState, st *menuStack, winSeq, seq uint64) bool {
	a := &w.menuAim
	return w.menuTimerAllowed() && a.timerSeq == winSeq && a.timerMS == ms &&
		ms.open && ms.stack == st && st.aimTimerSeq == seq
}

func (w *windowRuntime) scheduleMenuOpen(ms *menuState, depth, itemIdx int, itemID, parentMenuID, childMenuID string) {
	if w.verifying() || w.rechecking || !w.menuTimerAllowed() || ms == nil || !ms.open || ms.stack == nil {
		return
	}
	if depth+1 >= maxMenuDepth {
		return
	}
	a := &w.menuAim
	if a.timerKind == menuTimerOpen && a.timerMS == ms && a.timerDepth == depth && a.timerItem == childMenuID {
		return
	}
	w.cancelMenuTimer(nil)
	st := ms.stack
	st.aimTimerSeq++
	seq := st.aimTimerSeq
	a.timerSeq++
	winSeq := a.timerSeq
	a.timerMS = ms
	a.timerKind = menuTimerOpen
	a.timerDepth = depth
	a.timerItem = childMenuID
	a.cancel = w.app.after(menuSubOpenDelay, func() {
		if !w.menuTimerCurrent(ms, st, winSeq, seq) {
			return
		}
		a.cancel = nil
		a.timerMS = nil
		a.timerKind = menuTimerNone
		a.timerDepth = 0
		a.timerItem = ""
		if ms.keyAt != nil || st.aimActive {
			return
		}
		lvl := ms.level(depth)
		if lvl == nil || lvl.menuID != parentMenuID || lvl.active != itemIdx {
			return
		}
		ms.openChild(depth, itemIdx, itemID, childMenuID, false, -1)
		w.markDirty()
	})
}

func (w *windowRuntime) scheduleMenuAimGrace(ms *menuState) {
	if w.verifying() || w.rechecking || !w.menuTimerAllowed() || ms == nil || !ms.open || ms.stack == nil || !ms.stack.aimActive {
		return
	}
	w.cancelMenuTimer(nil)
	a := &w.menuAim
	st := ms.stack
	st.aimTimerSeq++
	seq := st.aimTimerSeq
	a.timerSeq++
	winSeq := a.timerSeq
	a.timerMS = ms
	a.timerKind = menuTimerAimGrace
	a.timerDepth = st.aimDepth
	a.timerItem = ""
	a.cancel = w.app.after(menuAimGrace, func() {
		if !w.menuTimerCurrent(ms, st, winSeq, seq) {
			return
		}
		a.cancel = nil
		a.timerMS = nil
		a.timerKind = menuTimerNone
		a.timerDepth = 0
		a.timerItem = ""
		st.aimActive = false
		if f := w.presented; f != nil {
			p := w.interact.pointerPos
			w.applyMenuPointerAt(f, f.hitTest(p), p, p, false, true)
		}
	})
}

func (w *windowRuntime) activePopupMenu(f *frame) *menuState {
	if f == nil || f.root == nil {
		return nil
	}
	for i := len(f.root.children) - 1; i >= 1; i-- {
		l := f.root.children[i]
		if l.layer == nil || l.layer.menuHook == nil || l.layer.menuHook.depth != 0 {
			continue
		}
		if ms := l.layer.menuHook.ms; ms != nil && ms.open {
			return ms
		}
	}
	return nil
}

func (w *windowRuntime) cancelMenuPointerOnLeave() {
	if f := w.presented; f != nil {
		if ms := w.activePopupMenu(f); ms != nil {
			ms.clearAim()
			w.clearMenuPointerState(ms)
			return
		}
	}
	w.clearMenuPointerState(nil)
}

func (w *windowRuntime) handleMenuPointerMove(f *frame, hit *node, p, prevP Point, hadPrev, clearedKeyAt bool) {
	w.applyMenuPointerAt(f, hit, p, prevP, hadPrev && !clearedKeyAt, false)
}

func (w *windowRuntime) applyMenuPointerAt(f *frame, hit *node, p, prevP Point, allowAim, fromGrace bool) {
	ms := w.activePopupMenu(f)
	if ms == nil || ms.stack == nil || len(ms.stack.levels) == 0 {
		w.clearMenuPointerState(nil)
		return
	}
	if ms.keyAt != nil || w.captureID() != "" {
		ms.clearAim()
		w.cancelMenuTimer(ms)
		return
	}
	st := ms.stack
	hoverDepth := menuPanelDepthAt(st, p)
	rtl := f.directionAtMenu(st.levels[0].menuID)
	if hoverDepth < 0 {
		if allowAim && st.aimActive && menuAimProtected(ms, st.aimDepth, st.aimOrigin, p, prevP, rtl) {
			w.scheduleMenuAimGrace(ms)
			return
		}
		ms.clearAim()
		w.cancelMenuTimer(ms)
		return
	}

	if st.aimActive && hoverDepth != st.aimDepth {
		ms.clearAim()
		w.cancelMenuTimer(ms)
	}
	lvl := &st.levels[hoverDepth]
	itemIdx, relID, itemChoosable, hasSub := findMenuHoverItem(f, hit, lvl.menuID)
	if w.shouldHoldAimCone(ms, hoverDepth, itemIdx, p, prevP, rtl, allowAim, fromGrace) {
		w.scheduleMenuAimGrace(ms)
		w.recordMenuPointer(ms, hoverDepth)
		return
	}
	w.updateMenuHoverTarget(ms, hoverDepth, itemIdx, relID, itemChoosable, hasSub, p)
	w.recordMenuPointer(ms, hoverDepth)
}

func (w *windowRuntime) recordMenuPointer(ms *menuState, depth int) {
	w.menuAim.lastPointerMS = ms
	w.menuAim.lastPointerDepth = depth
}

func (w *windowRuntime) shouldHoldAimCone(ms *menuState, hoverDepth, itemIdx int, p, prevP Point, rtl, allowAim, fromGrace bool) bool {
	if fromGrace || !allowAim {
		ms.clearAim()
		w.cancelMenuTimer(ms)
		return false
	}
	st := ms.stack
	if hoverDepth >= len(st.levels)-1 {
		return false
	}
	lvl := &st.levels[hoverDepth]
	returnedFromChild := w.menuAim.lastPointerMS == ms && w.menuAim.lastPointerDepth > hoverDepth
	if returnedFromChild {
		ms.clearAim()
		w.cancelMenuTimer(ms)
		return false
	}
	if itemIdx == lvl.openSub {
		ms.clearAim()
		w.cancelMenuTimer(ms)
		st.aimOrigin = p
		return false
	}
	if st.aimActive && st.aimDepth == hoverDepth {
		if menuAimProtected(ms, hoverDepth, st.aimOrigin, p, prevP, rtl) {
			return true
		}
		ms.clearAim()
		w.cancelMenuTimer(ms)
		return false
	}
	child := ms.level(hoverDepth + 1)
	if child != nil && child.triggerRect.Contains(prevP) && menuAimProtected(ms, hoverDepth, prevP, p, prevP, rtl) {
		st.aimActive = true
		st.aimDepth = hoverDepth
		st.aimOrigin = prevP
		return true
	}
	return false
}

func (w *windowRuntime) updateMenuHoverTarget(ms *menuState, hoverDepth, itemIdx int, relID string, itemChoosable, hasSub bool, p Point) {
	st := ms.stack
	lvl := &st.levels[hoverDepth]
	if itemIdx < 0 || !itemChoosable {
		if w.menuAim.timerKind == menuTimerOpen && w.menuAim.timerMS == ms {
			w.cancelMenuTimer(ms)
		}
		return
	}
	changed := lvl.active != itemIdx || st.focusDepth != hoverDepth
	lvl.active = itemIdx
	st.focusDepth = hoverDepth
	if hasSub {
		if lvl.openSub == itemIdx {
			w.cancelMenuTimer(ms)
			st.aimOrigin = p
		} else {
			if len(st.levels) > hoverDepth+1 {
				ms.truncate(hoverDepth + 1)
				changed = true
			}
			childMenuID := joinID(joinID(lvl.menuID, relID), "menu")
			w.scheduleMenuOpen(ms, hoverDepth, itemIdx, relID, lvl.menuID, childMenuID)
		}
	} else {
		w.cancelMenuTimer(ms)
		if len(st.levels) > hoverDepth+1 {
			ms.truncate(hoverDepth + 1)
			changed = true
		}
	}
	if changed {
		w.markDirty()
	}
}

func (f *frame) directionAtMenu(menuID string) bool {
	if f == nil {
		return false
	}
	if n := f.byID.get(menuID); n != nil {
		return n.ts.layoutDirection == LayoutDirectionRightToLeft
	}
	return false
}

func menuPanelDepthAt(st *menuStack, p Point) int {
	for d, lvl := range slices.Backward(st.levels) {
		if lvl.panelRect.Contains(p) {
			return d
		}
	}
	return -1
}

func findMenuHoverItem(f *frame, hit *node, menuID string) (idx int, relID string, choosable, hasSub bool) {
	if f == nil || hit == nil {
		return -1, "", false, false
	}
	prefix := menuID + "/"
	var rowNode *node
	for p := hit; p != nil; p = f.parent(p) {
		if p.id == menuID {
			break
		}
		if isMenuItemRole(p.role) && strings.HasPrefix(p.id, prefix) {
			rowNode = p
			break
		}
	}
	if rowNode == nil {
		return -1, "", false, false
	}
	menuNode := f.byID.get(menuID)
	if menuNode == nil {
		return -1, "", false, false
	}
	idx = menuNodeItemIndex(menuNode, rowNode)
	if idx < 0 {
		return -1, "", false, false
	}
	return idx, strings.TrimPrefix(rowNode.id, prefix), !rowNode.disabled, rowNode.expanded != 0
}

func menuNodeItemIndex(menuNode, target *node) int {
	idx := 0
	for _, c := range menuNode.children {
		if c.role == RoleGroup {
			for _, opt := range c.children {
				if opt == target {
					return idx
				}
				idx++
			}
			continue
		}
		if c == target {
			return idx
		}
		idx++
	}
	return -1
}

func aimChildSide(parentPanel, childPanel Rect, rtl, childFlipped bool) (edgeX float32, childOnRight bool) {
	if childPanel.X >= parentPanel.X+parentPanel.Width-1 {
		return childPanel.X, true
	}
	if childPanel.X+childPanel.Width <= parentPanel.X+1 {
		return childPanel.X + childPanel.Width, false
	}
	// Overlapping panels on ultra-narrow viewports fall back to the resolved side.
	childOnRight = rtl == childFlipped
	if childOnRight {
		return childPanel.X, true
	}
	return childPanel.X + childPanel.Width, false
}

func movingAwayFromChild(p, prevP Point, childOnRight bool) bool {
	if childOnRight {
		return p.X < prevP.X
	}
	return p.X > prevP.X
}

func menuAimProtected(ms *menuState, depth int, origin, p, prevP Point, rtl bool) bool {
	parent := ms.level(depth)
	child := ms.level(depth + 1)
	if parent == nil || child == nil || parent.panelRect.Empty() || child.panelRect.Empty() {
		return false
	}
	edgeX, childOnRight := aimChildSide(parent.panelRect, child.panelRect, rtl, child.flipped)
	if (childOnRight && origin.X >= edgeX) || (!childOnRight && origin.X <= edgeX) {
		return false
	}
	if movingAwayFromChild(p, prevP, childOnRight) {
		return false
	}
	top := Point{edgeX, child.panelRect.Y - menuAimPad}
	bottom := Point{edgeX, child.panelRect.Y + child.panelRect.Height + menuAimPad}
	return pointInTriangle(p, origin, top, bottom)
}

func pointInTriangle(p, a, b, c Point) bool {
	cross := func(u, v, w Point) float32 {
		return (u.X-w.X)*(v.Y-w.Y) - (v.X-w.X)*(u.Y-w.Y)
	}
	if cross(a, b, c) == 0 {
		return false
	}
	d1 := cross(p, a, b)
	d2 := cross(p, b, c)
	d3 := cross(p, c, a)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}
