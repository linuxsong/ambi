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

type menuAimState struct {
	active       bool
	depth        int
	origin       core.Point
	hasLastPos   bool
	lastPos      core.Point
	lastPtrDepth int
}

func (a *menuAimState) clear() {
	a.active = false
	a.depth = 0
	a.origin = core.Point{}
}

type menuLevel struct {
	active    int
	activeID  string
	openSub   int
	openSubID string
	listRef   *core.Ref
	rowRefs   []*core.Ref
	placed    core.PlacedOverlay
	hasPlaced bool
	levelGen  uint64
}

func newMenuLevel(gen uint64) menuLevel {
	return menuLevel{
		active:   -1,
		openSub:  -1,
		listRef:  core.NewRef(),
		levelGen: gen,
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

	open     bool
	byKey    bool
	pick     menuPickMode
	hasKeyAt bool
	keyAt    core.Point

	triggerMode menuTriggerMode
	anchorPos   core.Point
	anchorRect  core.Rect
	triggerNode core.NodeID

	rootItems    []MenuItem
	levels       []menuLevel
	focusDepth   int
	nextLevelGen uint64
	aim          menuAimState

	timer          core.TimerHandle
	timerKind      menuTimerKind
	timerSeq       uint64
	timerDepth     int
	timerItemID    string
	typeaheadBuf   string
	typeaheadTimer core.TimerHandle
	typeaheadSeq   uint64
}

func newMenuController() *menuController {
	return &menuController{
		rev: core.NewState[uint64](0),
		aim: menuAimState{lastPtrDepth: -1},
	}
}

func (mc *menuController) allocLevelGen() uint64 {
	mc.nextLevelGen++
	return mc.nextLevelGen
}

func (mc *menuController) validDepth(depth int) bool {
	return mc.open && depth >= 0 && depth < len(mc.levels)
}

func (mc *menuController) validLevelItem(depth, idx int, items []MenuItem) bool {
	return mc.validDepth(depth) && idx >= 0 && idx < len(items)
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
	mc.timerItemID = ""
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
	mc.rootItems = nil
}

func (mc *menuController) openRoot(mode menuTriggerMode, pos core.Point, rect core.Rect, triggerNode core.NodeID, byKey bool, pick menuPickMode, firstIdx int, firstID string) {
	mc.cancelTimer()
	mc.clearTypeahead()
	mc.aim.clear()
	mc.open = true
	mc.byKey = byKey
	mc.pick = pick
	mc.hasKeyAt = byKey && mc.aim.hasLastPos
	if mc.hasKeyAt {
		mc.keyAt = mc.aim.lastPos
	} else {
		mc.keyAt = core.Point{}
	}
	mc.aim.lastPtrDepth = -1
	mc.triggerMode = mode
	mc.anchorPos = pos
	mc.anchorRect = rect
	mc.triggerNode = triggerNode
	root := newMenuLevel(mc.allocLevelGen())
	root.active = firstIdx
	root.activeID = firstID
	mc.levels = []menuLevel{root}
	mc.focusDepth = 0
	mc.bump()
}

func (mc *menuController) closeAll() {
	mc.cancelTimer()
	mc.clearTypeahead()
	mc.aim.clear()
	if !mc.open {
		return
	}
	mc.open = false
	mc.byKey = false
	mc.pick = menuPickNone
	mc.hasKeyAt = false
	mc.keyAt = core.Point{}
	mc.aim.lastPtrDepth = -1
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
	if mc.aim.active && mc.aim.depth >= keepLevels-1 {
		mc.aim.clear()
	}
	return changed
}

func (mc *menuController) openChild(depth, itemIdx int, itemID string, focusChild bool, firstActive int, firstID string) bool {
	if !mc.validDepth(depth) || depth+1 >= maxMenuDepth {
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
				mc.levels[depth+1].activeID = firstID
				changed = true
			}
		}
		return changed
	}
	mc.truncate(depth + 1)
	mc.levels[depth].openSub = itemIdx
	mc.levels[depth].openSubID = itemID
	child := newMenuLevel(mc.allocLevelGen())
	child.active = firstActive
	child.activeID = firstID
	mc.levels = append(mc.levels, child)
	if focusChild {
		mc.focusDepth = depth + 1
	}
	return true
}

func (mc *menuController) recordPlaced(depth int, gen uint64, placed core.PlacedOverlay) {
	if !mc.validDepth(depth) {
		return
	}
	lvl := &mc.levels[depth]
	if lvl.levelGen != gen {
		return
	}
	lvl.placed = placed
	lvl.hasPlaced = true
}

func validSubmenuTarget(depth, idx int, items []MenuItem) bool {
	return depth+1 < maxMenuDepth && idx >= 0 && idx < len(items) &&
		menuItemChoosable(&items[idx]) && items[idx].Items != nil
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
		if !validSubmenuTarget(d, i, cur) {
			break
		}
		ids := resolveUniqueMenuIDs(cur)
		if mc.levels[d].openSubID != "" && mc.levels[d].openSubID != ids.full[i] {
			break
		}
		cur = cur[i].Items
		count++
	}
	return count
}

func (mc *menuController) validatePath(rootItems []MenuItem) bool {
	if !mc.open || len(mc.levels) <= 1 {
		return false
	}
	if keep := mc.validLevelCount(rootItems); keep < len(mc.levels) {
		return mc.truncate(keep)
	}
	return false
}

func (mc *menuController) levelItems(depth int) []MenuItem {
	if depth < 0 {
		return nil
	}
	cur := mc.rootItems
	for d := range depth {
		if d >= len(mc.levels) {
			return nil
		}
		idx := mc.levels[d].openSub
		if !validSubmenuTarget(d, idx, cur) {
			return nil
		}
		cur = cur[idx].Items
	}
	return cur
}

func (mc *menuController) syncLevelActiveAndTimers(depth int, items []MenuItem) bool {
	lvl := &mc.levels[depth]
	changed := false
	if lvl.activeID != "" {
		idx := resolveItemIndexByID(items, lvl.activeID)
		if idx < 0 || !menuItemChoosable(&items[idx]) {
			lvl.active = -1
			lvl.activeID = ""
			changed = true
		} else if lvl.active != idx {
			lvl.active = idx
			changed = true
		}
	} else if lvl.active >= len(items) || (lvl.active >= 0 && !menuItemChoosable(&items[lvl.active])) {
		lvl.active = -1
		changed = true
	}
	if mc.timerKind != menuTimerNone && mc.timerDepth == depth {
		idx := resolveItemIndexByID(items, mc.timerItemID)
		invalidOpen := mc.timerKind == menuTimerOpen && !validSubmenuTarget(depth, idx, items)
		invalidGrace := mc.timerKind == menuTimerAimGrace && (idx < 0 || !menuItemChoosable(&items[idx]))
		if invalidOpen || invalidGrace {
			mc.cancelTimer()
		}
	}
	return changed
}

// syncItems updates the committed item snapshot for event and timer callbacks,
// reconciling stable openSubID/activeID bindings against dynamic item edits.
// Must only be called from Effect or event callbacks, never from Build.
func (mc *menuController) syncItems(items []MenuItem) {
	mc.rootItems = items
	if !mc.open || len(mc.levels) == 0 {
		return
	}
	changed := false
	cur := items
	for d := 0; d < len(mc.levels); d++ {
		if d > 0 {
			parentIdx := mc.levels[d-1].openSub
			if !validSubmenuTarget(d-1, parentIdx, cur) {
				if mc.truncate(d) {
					changed = true
				}
				break
			}
			cur = cur[parentIdx].Items
		}
		if d < len(mc.levels)-1 && mc.levels[d].openSubID != "" {
			nextIdx := resolveItemIndexByID(cur, mc.levels[d].openSubID)
			if !validSubmenuTarget(d, nextIdx, cur) {
				if mc.truncate(d + 1) {
					changed = true
				}
			} else if mc.levels[d].openSub != nextIdx {
				mc.levels[d].openSub = nextIdx
				changed = true
			}
		}
		if mc.syncLevelActiveAndTimers(d, cur) {
			changed = true
		}
	}
	if mc.validatePath(items) {
		changed = true
	}
	if changed {
		mc.cancelTimer()
		mc.aim.clear()
		mc.bump()
	}
}

func (mc *menuController) effectiveActive(depth int, items []MenuItem) int {
	if !mc.validDepth(depth) {
		return -1
	}
	lvl := &mc.levels[depth]
	if lvl.activeID != "" {
		if idx := resolveItemIndexByID(items, lvl.activeID); idx >= 0 && menuItemChoosable(&items[idx]) {
			return idx
		}
		return -1
	}
	if depth == 0 && mc.pick != menuPickNone {
		if mc.pick == menuPickLast {
			return menuStep(items, len(items), -1)
		}
		return menuStep(items, -1, 1)
	}
	if lvl.active >= 0 && lvl.active < len(items) && menuItemChoosable(&items[lvl.active]) {
		return lvl.active
	}
	return -1
}

func (mc *menuController) shouldHoldAimCone(depth, itemIdx int, pos, prevPos core.Point, rtl bool) bool {
	if depth >= len(mc.levels)-1 {
		return false
	}
	if mc.aim.lastPtrDepth > depth {
		mc.aim.clear()
		mc.cancelTimer()
		return false
	}
	parent := &mc.levels[depth]
	child := &mc.levels[depth+1]
	if itemIdx == parent.openSub {
		mc.aim.clear()
		mc.cancelTimer()
		mc.aim.origin = pos
		return false
	}
	if !parent.hasPlaced || !child.hasPlaced {
		return false
	}
	if mc.aim.active && mc.aim.depth == depth {
		if menuAimProtected(parent.placed, child.placed, mc.aim.origin, pos, prevPos, rtl) {
			return true
		}
		mc.aim.clear()
		mc.cancelTimer()
		return false
	}
	if rectContains(child.placed.TriggerRect, prevPos) &&
		menuAimProtected(parent.placed, child.placed, prevPos, pos, prevPos, rtl) {
		mc.aim.active = true
		mc.aim.depth = depth
		mc.aim.origin = prevPos
		return true
	}
	return false
}

func (mc *menuController) scheduleOpen(cx *core.Cx, depth int, itemID string) {
	if !mc.open || depth+1 >= maxMenuDepth {
		return
	}
	if mc.timerKind == menuTimerOpen && mc.timerDepth == depth && mc.timerItemID == itemID {
		return
	}
	mc.cancelTimer()
	seq := mc.timerSeq
	mc.timerKind = menuTimerOpen
	mc.timerDepth = depth
	mc.timerItemID = itemID
	mc.timer = cx.After(menuSubOpenDelay, func(*core.Cx) {
		if !mc.open || mc.timerSeq != seq || mc.timerKind != menuTimerOpen {
			return
		}
		mc.timer = core.TimerHandle{}
		mc.timerKind = menuTimerNone
		if mc.hasKeyAt || mc.aim.active || !mc.validDepth(depth) {
			return
		}
		items := mc.levelItems(depth)
		idx := resolveItemIndexByID(items, itemID)
		if !validSubmenuTarget(depth, idx, items) || mc.levels[depth].activeID != itemID {
			return
		}
		if mc.openChild(depth, idx, itemID, false, -1, "") {
			mc.bump()
		}
	})
}

func (mc *menuController) scheduleAimGrace(cx *core.Cx, depth int, itemID string) {
	if !mc.open || !mc.aim.active {
		return
	}
	// Always renew the grace timer on each protected pointer move.
	mc.cancelTimer()
	seq := mc.timerSeq
	mc.timerKind = menuTimerAimGrace
	mc.timerDepth = depth
	mc.timerItemID = itemID
	mc.timer = cx.After(menuAimGrace, func(tcx *core.Cx) {
		if !mc.open || mc.timerSeq != seq || mc.timerKind != menuTimerAimGrace {
			return
		}
		mc.timer = core.TimerHandle{}
		mc.timerKind = menuTimerNone
		mc.timerItemID = ""
		mc.aim.clear()
		if !mc.validDepth(depth) {
			return
		}
		items := mc.levelItems(depth)
		idx := resolveItemIndexByID(items, itemID)
		if idx >= 0 {
			mc.applyHoverTarget(tcx, items, depth, idx, itemID, mc.aim.lastPos)
		}
	})
}

func (mc *menuController) handleRowPointer(cx *core.Cx, ev core.PointerEvent, items []MenuItem, depth, itemIdx int, itemID string) {
	if !mc.validLevelItem(depth, itemIdx, items) {
		return
	}
	if ev.Phase != core.PointerEnter && ev.Phase != core.PointerMove {
		return
	}
	if !menuItemChoosable(&items[itemIdx]) {
		// Preserve lastPos across separators and section headers so crossing
		// them from a submenu trigger row does not break the aiming cone.
		if mc.timerKind == menuTimerOpen && mc.timerDepth == depth {
			mc.cancelTimer()
		}
		return
	}
	prevPos := ev.Position
	hadPrev := mc.aim.hasLastPos
	if hadPrev {
		prevPos = mc.aim.lastPos
	}
	mc.aim.hasLastPos = true
	mc.aim.lastPos = ev.Position

	if mc.hasKeyAt {
		if ev.Position == mc.keyAt {
			return
		}
		mc.hasKeyAt = false
		mc.keyAt = core.Point{}
	}

	if mc.aim.active && depth != mc.aim.depth {
		mc.aim.clear()
		mc.cancelTimer()
	}

	rtl := cx.LayoutDirection() == core.LayoutDirectionRightToLeft
	if hadPrev && mc.shouldHoldAimCone(depth, itemIdx, ev.Position, prevPos, rtl) {
		mc.scheduleAimGrace(cx, depth, itemID)
		mc.aim.lastPtrDepth = depth
		return
	}
	mc.applyHoverTarget(cx, items, depth, itemIdx, itemID, ev.Position)
	mc.aim.lastPtrDepth = depth
}

func (mc *menuController) handlePanelPointer(ev core.PointerEvent, depth int) {
	if !mc.validDepth(depth) {
		return
	}
	switch ev.Phase {
	case core.PointerEnter, core.PointerMove:
		if mc.aim.active && depth != mc.aim.depth {
			mc.aim.clear()
			mc.cancelTimer()
		}
		mc.aim.lastPtrDepth = depth
	case core.PointerLeave:
		if mc.timerKind == menuTimerOpen && mc.timerDepth == depth {
			mc.cancelTimer()
		}
		if mc.aim.active && mc.aim.depth == depth {
			mc.aim.clear()
			if mc.timerKind == menuTimerAimGrace && mc.timerDepth == depth {
				mc.cancelTimer()
			}
		}
	case core.PointerDown, core.PointerUp, core.PointerCancel:
	}
}

func (mc *menuController) applyHoverTarget(cx *core.Cx, items []MenuItem, depth, itemIdx int, itemID string, pos core.Point) {
	if !mc.validLevelItem(depth, itemIdx, items) {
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
	changed := lvl.active != itemIdx || lvl.activeID != itemID || mc.focusDepth != depth
	lvl.active = itemIdx
	lvl.activeID = itemID
	mc.focusDepth = depth
	mc.pick = menuPickNone
	if it.Items != nil && depth+1 < maxMenuDepth {
		if lvl.openSub == itemIdx {
			mc.cancelTimer()
			mc.aim.origin = pos
		} else {
			if len(mc.levels) > depth+1 {
				mc.truncate(depth + 1)
				changed = true
			}
			mc.scheduleOpen(cx, depth, itemID)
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
