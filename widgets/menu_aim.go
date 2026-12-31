package widgets

import (
	"time"

	"github.com/linuxsong/ambi/core"
)

const (
	menuSubOpenDelay     = 100 * time.Millisecond
	menuAimGrace         = 250 * time.Millisecond
	menuTypeaheadTimeout = 500 * time.Millisecond
	menuAimPad           = float32(4)
)

type menuTimerKind uint8

const (
	menuTimerNone menuTimerKind = iota
	menuTimerOpen
	menuTimerAimGrace
)

type menuTriggerMode uint8

const (
	menuTriggerAnchor menuTriggerMode = iota
	menuTriggerPoint
	menuTriggerRect
)

type menuPickMode uint8

const (
	menuPickNone menuPickMode = iota
	menuPickFirst
	menuPickLast
)

type menuLevel struct {
	active    int
	openSub   int
	openSubID string
	listRef   *core.Ref
	subRef    *core.Ref
	rowRefs   []*core.Ref
	placed    core.PlacedOverlay
	hasPlaced bool
	levelGen  uint64
}

func newMenuLevel() menuLevel {
	return menuLevel{
		active:  -1,
		openSub: -1,
		listRef: core.NewRef(),
		subRef:  core.NewRef(),
	}
}

func (l *menuLevel) ensureRowRef(idx int) *core.Ref {
	for len(l.rowRefs) <= idx {
		l.rowRefs = append(l.rowRefs, core.NewRef())
	}
	return l.rowRefs[idx]
}

// rectContains reports whether pt lies within r (inclusive start, exclusive end).
func rectContains(r core.Rect, pt core.Point) bool {
	return r.Width > 0 && r.Height > 0 &&
		pt.X >= r.X && pt.X < r.X+r.Width &&
		pt.Y >= r.Y && pt.Y < r.Y+r.Height
}

func rectEmpty(r core.Rect) bool {
	return r.Width <= 0 || r.Height <= 0
}

func aimChildSide(parentPanel, childPanel core.Rect, rtl, childFlipped bool) (edgeX float32, childOnRight bool) {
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

func movingAwayFromChild(p, prevP core.Point, childOnRight bool) bool {
	if childOnRight {
		return p.X < prevP.X
	}
	return p.X > prevP.X
}

func pointInTriangle(p, a, b, c core.Point) bool {
	cross := func(u, v, w core.Point) float32 {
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

func menuAimProtected(parent, child core.PlacedOverlay, origin, p, prevP core.Point, rtl bool) bool {
	if rectEmpty(parent.PanelRect) || rectEmpty(child.PanelRect) {
		return false
	}
	edgeX, childOnRight := aimChildSide(parent.PanelRect, child.PanelRect, rtl, child.Flipped)
	if (childOnRight && origin.X >= edgeX) || (!childOnRight && origin.X <= edgeX) {
		return false
	}
	if movingAwayFromChild(p, prevP, childOnRight) {
		return false
	}
	top := core.Point{X: edgeX, Y: child.PanelRect.Y - menuAimPad}
	bottom := core.Point{X: edgeX, Y: child.PanelRect.Y + child.PanelRect.Height + menuAimPad}
	return pointInTriangle(p, origin, top, bottom)
}

// menuController owns all interactive state for one popup menu instance across
// ContextMenu, MenuButton, and Toolbar overflow menus. Its rev state drives
// rebuilds while geometry snapshots written by OverlaySpec.OnPlaced stay pure
// event-time metadata without scheduling extra frames.
type menuController struct {
	rev *core.State[uint64]

	open         bool
	byKey        bool
	pick         menuPickMode
	hasKeyAt     bool
	keyAt        core.Point
	hasLastPos   bool
	lastPos      core.Point
	lastPtrDepth int
	lastHoverIdx int

	triggerMode menuTriggerMode
	anchorPos   core.Point
	anchorRect  core.Rect
	triggerNode core.NodeID

	levels     []menuLevel
	focusDepth int

	aimActive bool
	aimDepth  int
	aimOrigin core.Point

	timer          core.TimerHandle
	timerKind      menuTimerKind
	timerSeq       uint64
	timerDepth     int
	timerItemIdx   int
	timerItemID    string
	typeaheadBuf   string
	typeaheadTimer core.TimerHandle
	typeaheadSeq   uint64

	pendingGraceItems []MenuItem
	pendingGraceDepth int
	pendingGraceIdx   int
	pendingGraceID    string
}

func newMenuController() *menuController {
	return &menuController{
		rev:          core.NewState[uint64](0),
		lastPtrDepth: -1,
		lastHoverIdx: -1,
	}
}

func (mc *menuController) bump() {
	mc.rev.Set(mc.rev.Peek() + 1)
}

func (mc *menuController) cancelTimer() {
	mc.timer.Stop()
	mc.timer = core.TimerHandle{}
	mc.timerKind = menuTimerNone
	mc.timerSeq++
	mc.timerDepth = 0
	mc.timerItemIdx = -1
	mc.timerItemID = ""
	mc.pendingGraceItems = nil
	mc.pendingGraceDepth = 0
	mc.pendingGraceIdx = -1
	mc.pendingGraceID = ""
}

func (mc *menuController) clearTypeahead() {
	mc.typeaheadTimer.Stop()
	mc.typeaheadTimer = core.TimerHandle{}
	mc.typeaheadSeq++
	mc.typeaheadBuf = ""
}

func (mc *menuController) dispose() {
	mc.cancelTimer()
	mc.clearTypeahead()
}

func (mc *menuController) clearAim() {
	mc.aimActive = false
	mc.aimDepth = 0
	mc.aimOrigin = core.Point{}
}

func (mc *menuController) openRoot(mode menuTriggerMode, pos core.Point, rect core.Rect, triggerNode core.NodeID, byKey bool, pick menuPickMode, firstActive int) {
	mc.cancelTimer()
	mc.clearTypeahead()
	mc.clearAim()
	mc.open = true
	mc.byKey = byKey
	mc.pick = pick
	mc.hasKeyAt = byKey && mc.hasLastPos
	if mc.hasKeyAt {
		mc.keyAt = mc.lastPos
	} else {
		mc.keyAt = core.Point{}
	}
	mc.lastPtrDepth = -1
	mc.lastHoverIdx = -1
	mc.triggerMode = mode
	mc.anchorPos = pos
	mc.anchorRect = rect
	mc.triggerNode = triggerNode
	root := newMenuLevel()
	root.active = firstActive
	mc.levels = []menuLevel{root}
	mc.focusDepth = 0
	mc.bump()
}

func (mc *menuController) closeAll() {
	mc.cancelTimer()
	mc.clearTypeahead()
	mc.clearAim()
	if !mc.open {
		return
	}
	mc.open = false
	mc.byKey = false
	mc.pick = menuPickNone
	mc.hasKeyAt = false
	mc.keyAt = core.Point{}
	mc.lastPtrDepth = -1
	mc.lastHoverIdx = -1
	mc.triggerMode = menuTriggerAnchor
	mc.anchorPos = core.Point{}
	mc.anchorRect = core.Rect{}
	mc.triggerNode = 0
	mc.levels = nil
	mc.focusDepth = 0
	mc.bump()
}

func (mc *menuController) truncate(keepLevels int) bool {
	if len(mc.levels) == 0 {
		return false
	}
	if keepLevels < 1 {
		keepLevels = 1
	}
	changed := false
	if len(mc.levels) > keepLevels {
		clear(mc.levels[keepLevels:])
		mc.levels = mc.levels[:keepLevels]
		changed = true
	}
	last := &mc.levels[keepLevels-1]
	if last.openSub != -1 || last.openSubID != "" {
		last.openSub = -1
		last.openSubID = ""
		changed = true
	}
	if mc.focusDepth >= keepLevels {
		mc.focusDepth = keepLevels - 1
		changed = true
	}
	if mc.aimActive && mc.aimDepth >= keepLevels-1 {
		mc.clearAim()
	}
	return changed
}

func (mc *menuController) openChild(depth, itemIdx int, itemID string, focusChild bool, firstActive int) bool {
	if !mc.open || depth < 0 || depth >= len(mc.levels) || depth+1 >= maxMenuDepth {
		return false
	}
	if len(mc.levels) > depth+1 && mc.levels[depth].openSub == itemIdx && mc.levels[depth].openSubID == itemID {
		changed := false
		if focusChild {
			if mc.focusDepth != depth+1 {
				mc.focusDepth = depth + 1
				changed = true
			}
			if mc.levels[depth+1].active < 0 && firstActive >= 0 {
				mc.levels[depth+1].active = firstActive
				changed = true
			}
		}
		return changed
	}
	mc.truncate(depth + 1)
	mc.levels[depth].openSub = itemIdx
	mc.levels[depth].openSubID = itemID
	child := newMenuLevel()
	child.active = firstActive
	child.levelGen = mc.levels[depth].levelGen + 1
	mc.levels = append(mc.levels, child)
	if focusChild {
		mc.focusDepth = depth + 1
	}
	return true
}

func (mc *menuController) recordPlaced(depth int, gen uint64, placed core.PlacedOverlay) {
	if !mc.open || depth < 0 || depth >= len(mc.levels) {
		return
	}
	lvl := &mc.levels[depth]
	if lvl.levelGen != gen {
		return
	}
	lvl.placed = placed
	lvl.hasPlaced = true
}

func (mc *menuController) validatePath(rootItems []MenuItem) bool {
	if !mc.open || len(mc.levels) <= 1 {
		return false
	}
	cur := rootItems
	for d := 0; d < len(mc.levels)-1; d++ {
		i := mc.levels[d].openSub
		if d+1 >= maxMenuDepth || i < 0 || i >= len(cur) || !menuItemChoosable(&cur[i]) || cur[i].Items == nil {
			return mc.truncate(d + 1)
		}
		ids := resolveUniqueMenuIDs(cur)
		if mc.levels[d].openSubID != "" && mc.levels[d].openSubID != ids[i] {
			return mc.truncate(d + 1)
		}
		cur = cur[i].Items
	}
	return false
}

// validLevelCount computes the valid open submenu prefix without mutating mc,
// keeping Build purely read-only.
func (mc *menuController) validLevelCount(rootItems []MenuItem) int {
	if !mc.open || len(mc.levels) == 0 {
		return 0
	}
	count := 1
	cur := rootItems
	for d := 0; d < len(mc.levels)-1; d++ {
		i := mc.levels[d].openSub
		if d+1 >= maxMenuDepth || i < 0 || i >= len(cur) || !menuItemChoosable(&cur[i]) || cur[i].Items == nil {
			break
		}
		ids := resolveUniqueMenuIDs(cur)
		if mc.levels[d].openSubID != "" && mc.levels[d].openSubID != ids[i] {
			break
		}
		cur = cur[i].Items
		count++
	}
	return count
}

func (mc *menuController) effectiveActive(depth int, items []MenuItem) int {
	if depth < 0 || depth >= len(mc.levels) {
		return -1
	}
	if depth == 0 && mc.pick != menuPickNone {
		if mc.pick == menuPickLast {
			return menuStep(items, len(items), -1)
		}
		return menuStep(items, -1, 1)
	}
	return mc.levels[depth].active
}

func (mc *menuController) shouldHoldAimCone(depth, itemIdx int, pos, prevPos core.Point, rtl bool) bool {
	if depth >= len(mc.levels)-1 {
		return false
	}
	if mc.lastPtrDepth > depth {
		mc.clearAim()
		mc.cancelTimer()
		return false
	}
	parent := &mc.levels[depth]
	child := &mc.levels[depth+1]
	if itemIdx == parent.openSub {
		mc.clearAim()
		mc.cancelTimer()
		mc.aimOrigin = pos
		return false
	}
	if !parent.hasPlaced || !child.hasPlaced {
		return false
	}
	if mc.aimActive && mc.aimDepth == depth {
		if menuAimProtected(parent.placed, child.placed, mc.aimOrigin, pos, prevPos, rtl) {
			return true
		}
		mc.clearAim()
		mc.cancelTimer()
		return false
	}
	if rectContains(child.placed.TriggerRect, prevPos) &&
		menuAimProtected(parent.placed, child.placed, prevPos, pos, prevPos, rtl) {
		mc.aimActive = true
		mc.aimDepth = depth
		mc.aimOrigin = prevPos
		return true
	}
	return false
}

func (mc *menuController) scheduleOpen(cx *core.Cx, depth, itemIdx int, itemID string) {
	if !mc.open || depth+1 >= maxMenuDepth {
		return
	}
	if mc.timerKind == menuTimerOpen && mc.timerDepth == depth && mc.timerItemIdx == itemIdx && mc.timerItemID == itemID {
		return
	}
	mc.cancelTimer()
	seq := mc.timerSeq
	mc.timerKind = menuTimerOpen
	mc.timerDepth = depth
	mc.timerItemIdx = itemIdx
	mc.timerItemID = itemID
	mc.timer = cx.After(menuSubOpenDelay, func(*core.Cx) {
		if !mc.open || mc.timerSeq != seq || mc.timerKind != menuTimerOpen {
			return
		}
		mc.timer = core.TimerHandle{}
		mc.timerKind = menuTimerNone
		if mc.hasKeyAt || mc.aimActive || depth >= len(mc.levels) {
			return
		}
		if mc.levels[depth].active != itemIdx {
			return
		}
		if mc.openChild(depth, itemIdx, itemID, false, -1) {
			mc.bump()
		}
	})
}

func (mc *menuController) scheduleAimGrace(cx *core.Cx, items []MenuItem, depth, itemIdx int, itemID string) {
	if !mc.open || !mc.aimActive {
		return
	}
	if mc.timerKind != menuTimerAimGrace || mc.timerDepth != mc.aimDepth {
		mc.cancelTimer()
		seq := mc.timerSeq
		mc.timerKind = menuTimerAimGrace
		mc.timerDepth = mc.aimDepth
		mc.timer = cx.After(menuAimGrace, func(tcx *core.Cx) {
			if !mc.open || mc.timerSeq != seq || mc.timerKind != menuTimerAimGrace {
				return
			}
			gItems := mc.pendingGraceItems
			gDepth := mc.pendingGraceDepth
			gIdx := mc.pendingGraceIdx
			gID := mc.pendingGraceID
			mc.timer = core.TimerHandle{}
			mc.timerKind = menuTimerNone
			mc.pendingGraceItems = nil
			mc.pendingGraceDepth = 0
			mc.pendingGraceIdx = -1
			mc.pendingGraceID = ""
			mc.clearAim()
			if gDepth >= 0 && gDepth < len(mc.levels) && gIdx >= 0 && gIdx < len(gItems) {
				mc.applyHoverTarget(tcx, gItems, gDepth, gIdx, gID, mc.lastPos)
			}
		})
	}
	mc.pendingGraceItems = items
	mc.pendingGraceDepth = depth
	mc.pendingGraceIdx = itemIdx
	mc.pendingGraceID = itemID
}

func (mc *menuController) handleRowPointer(cx *core.Cx, ev core.PointerEvent, items []MenuItem, depth, itemIdx int, itemID string) {
	if !mc.open || depth < 0 || depth >= len(mc.levels) || itemIdx < 0 || itemIdx >= len(items) {
		return
	}
	if ev.Phase != core.PointerEnter && ev.Phase != core.PointerMove {
		return
	}
	prevPos := ev.Position
	hadPrev := mc.hasLastPos
	if hadPrev {
		prevPos = mc.lastPos
	}
	mc.hasLastPos = true
	mc.lastPos = ev.Position

	if mc.hasKeyAt {
		if ev.Position == mc.keyAt {
			return
		}
		mc.hasKeyAt = false
		mc.keyAt = core.Point{}
	}

	if mc.aimActive && depth != mc.aimDepth {
		mc.clearAim()
		mc.cancelTimer()
	}

	rtl := cx.LayoutDirection() == core.LayoutDirectionRightToLeft
	if hadPrev && mc.shouldHoldAimCone(depth, itemIdx, ev.Position, prevPos, rtl) {
		mc.scheduleAimGrace(cx, items, depth, itemIdx, itemID)
		mc.lastPtrDepth = depth
		mc.lastHoverIdx = itemIdx
		return
	}
	mc.applyHoverTarget(cx, items, depth, itemIdx, itemID, ev.Position)
	mc.lastPtrDepth = depth
	mc.lastHoverIdx = itemIdx
}

func (mc *menuController) handlePanelPointer(ev core.PointerEvent, depth int) {
	if !mc.open || depth < 0 || depth >= len(mc.levels) {
		return
	}
	switch ev.Phase {
	case core.PointerEnter, core.PointerMove:
		mc.hasLastPos = true
		mc.lastPos = ev.Position
		if mc.aimActive && depth != mc.aimDepth {
			mc.clearAim()
			mc.cancelTimer()
		}
		mc.lastPtrDepth = depth
	case core.PointerLeave:
		if mc.timerKind == menuTimerOpen && mc.timerDepth == depth {
			mc.cancelTimer()
		}
	case core.PointerDown, core.PointerUp, core.PointerCancel:
	}
}

func (mc *menuController) applyHoverTarget(cx *core.Cx, items []MenuItem, depth, itemIdx int, itemID string, pos core.Point) {
	if depth < 0 || depth >= len(mc.levels) || itemIdx < 0 || itemIdx >= len(items) {
		return
	}
	it := &items[itemIdx]
	if !menuItemChoosable(it) {
		if mc.timerKind == menuTimerOpen && mc.timerDepth == depth {
			mc.cancelTimer()
		}
		return
	}
	lvl := &mc.levels[depth]
	changed := lvl.active != itemIdx || mc.focusDepth != depth
	lvl.active = itemIdx
	mc.focusDepth = depth
	if it.Items != nil && depth+1 < maxMenuDepth {
		if lvl.openSub == itemIdx {
			mc.cancelTimer()
			mc.aimOrigin = pos
		} else {
			if len(mc.levels) > depth+1 {
				mc.truncate(depth + 1)
				changed = true
			}
			mc.scheduleOpen(cx, depth, itemIdx, itemID)
		}
	} else {
		mc.cancelTimer()
		if len(mc.levels) > depth+1 {
			mc.truncate(depth + 1)
			changed = true
		}
	}
	if changed {
		mc.bump()
	}
}
