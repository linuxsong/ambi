package widgets

import (
	"slices"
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

func (a *menuAimState) reset() {
	a.active = false
	a.depth = 0
	a.origin = core.Point{}
	a.hasLastPos = false
	a.lastPos = core.Point{}
	a.lastPtrDepth = -1
}

type menuLevel struct {
	active      menuItemToken
	openSub     menuItemToken
	structEpoch uint64
	itemsDesc   []menuItemDesc
	listRef     *core.Ref
	rowRefs     map[menuItemToken]*core.Ref
	placed      core.PlacedOverlay
	hasPlaced   bool
	levelGen    uint64
}

func newMenuLevel(gen uint64, desc []menuItemDesc) menuLevel {
	return menuLevel{
		structEpoch: 1,
		itemsDesc:   desc,
		listRef:     core.NewRef(),
		levelGen:    gen,
	}
}

func (l *menuLevel) viewEpoch(desc []menuItemDesc) uint64 {
	if !slices.Equal(desc, l.itemsDesc) {
		return l.structEpoch + 1
	}
	return l.structEpoch
}

// rowRefForBuild returns the stable Ref bound to key during rendering.
// On main builds it lazily allocates and caches missing keys; during
// VerifyReadOnly oracle passes it returns nil on cache misses without mutating rowRefs.
func (l *menuLevel) rowRefForBuild(cx *core.Cx, key menuItemToken) *core.Ref {
	if key.fullID == "" {
		return nil
	}
	if r, ok := l.rowRefs[key]; ok {
		return r
	}
	if core.IsVerifyReadOnly(cx) {
		return nil
	}
	if l.rowRefs == nil {
		l.rowRefs = make(map[menuItemToken]*core.Ref)
	}
	r := core.NewRef()
	l.rowRefs[key] = r
	return r
}

// rowRefLookup reads an existing Ref for callbacks without mutating rowRefs.
func (l *menuLevel) rowRefLookup(key menuItemToken) *core.Ref {
	if key.fullID == "" || l.rowRefs == nil {
		return nil
	}
	return l.rowRefs[key]
}

func (l *menuLevel) pruneRowRefs(ids resolvedMenuIDs) {
	if len(l.rowRefs) == 0 {
		return
	}
	for k := range l.rowRefs {
		if _, ok := resolveToken(k, ids, l.structEpoch); !ok {
			delete(l.rowRefs, k)
		}
	}
}

func (l *menuLevel) resolveIndices(ids resolvedMenuIDs, epoch uint64) (activeIdx, openSubIdx int) {
	activeIdx = -1
	if idx, ok := resolveToken(l.active, ids, epoch); ok {
		activeIdx = idx
	}
	openSubIdx = -1
	if idx, ok := resolveToken(l.openSub, ids, epoch); ok {
		openSubIdx = idx
	}
	return activeIdx, openSubIdx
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
// ContextMenu, MenuButton, and Toolbar overflow menus. Navigation identity is
// keyed solely by menuItemToken without parallel integer index sources.
type menuController struct {
	rev *core.State[uint64]

	open          bool
	byKey         bool
	hasKeyAt      bool
	keyAt         core.Point
	hasLastPtrPos bool
	lastPtrPos    core.Point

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
	timerLevelGen  uint64
	timerToken     menuItemToken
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

func (mc *menuController) bump() {
	mc.rev.Set(mc.rev.Peek() + 1)
}

func (mc *menuController) cancelTimer() {
	mc.timer.Stop()
	mc.timer = core.TimerHandle{}
	mc.timerKind = menuTimerNone
	mc.timerSeq++
	mc.timerDepth = 0
	mc.timerLevelGen = 0
	mc.timerToken = menuItemToken{}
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
	mc.hasLastPtrPos = false
	mc.lastPtrPos = core.Point{}
	mc.aim.reset()
	mc.rootItems = nil
}

func (mc *menuController) openRoot(
	mode menuTriggerMode,
	pos core.Point,
	rect core.Rect,
	triggerNode core.NodeID,
	byKey bool,
	items []MenuItem,
	firstIdx int,
) {
	mc.cancelTimer()
	mc.clearTypeahead()
	mc.aim.clear()
	mc.open = true
	mc.byKey = byKey
	mc.hasKeyAt = byKey && mc.hasLastPtrPos
	if mc.hasKeyAt {
		mc.keyAt = mc.lastPtrPos
	} else {
		mc.keyAt = core.Point{}
	}
	mc.aim.lastPtrDepth = -1
	mc.triggerMode = mode
	mc.anchorPos = pos
	mc.anchorRect = rect
	mc.triggerNode = triggerNode
	mc.rootItems = items
	ids := resolveUniqueMenuIDs(items)
	root := newMenuLevel(mc.allocLevelGen(), buildMenuItemsDesc(items, ids))
	if byKey && firstIdx >= 0 && firstIdx < len(items) {
		root.active = tokenFor(ids, firstIdx, root.structEpoch)
	}
	mc.levels = []menuLevel{root}
	mc.focusDepth = 0
	mc.bump()
}

func (mc *menuController) closeAll() {
	mc.cancelTimer()
	mc.clearTypeahead()
	mc.hasLastPtrPos = false
	mc.lastPtrPos = core.Point{}
	mc.aim.reset()
	if !mc.open {
		return
	}
	mc.open = false
	mc.byKey = false
	mc.hasKeyAt = false
	mc.keyAt = core.Point{}
	mc.triggerMode = menuTriggerAnchor
	mc.anchorPos = core.Point{}
	mc.anchorRect = core.Rect{}
	mc.triggerNode = 0
	mc.levels = nil
	mc.focusDepth = 0
	mc.bump()
}

func (mc *menuController) setFocusDepth(cx *core.Cx, depth int) bool {
	if !mc.validDepth(depth) {
		return false
	}
	changed := mc.focusDepth != depth
	mc.focusDepth = depth
	if ref := mc.levels[depth].listRef; ref != nil && ref.NodeID().Valid() && (changed || cx.FocusedNode() != ref.NodeID()) {
		ref.Focus(cx)
	}
	return changed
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
	if last.openSub != (menuItemToken{}) {
		last.openSub = menuItemToken{}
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

func (mc *menuController) openChild(
	depth int,
	parentTok menuItemToken,
	focusChild bool,
	childItems []MenuItem,
	firstIdx int,
) bool {
	if !mc.validDepth(depth) || depth+1 >= maxMenuDepth {
		return false
	}
	childIDs := resolveUniqueMenuIDs(childItems)
	if len(mc.levels) > depth+1 && mc.levels[depth].openSub == parentTok {
		changed := false
		if focusChild {
			if mc.focusDepth != depth+1 {
				mc.focusDepth = depth + 1
				changed = true
			}
			if mc.levels[depth+1].active == (menuItemToken{}) && firstIdx >= 0 && firstIdx < len(childItems) {
				mc.levels[depth+1].active = tokenFor(childIDs, firstIdx, mc.levels[depth+1].structEpoch)
				changed = true
			}
		}
		return changed
	}
	mc.truncate(depth + 1)
	mc.levels[depth].openSub = parentTok
	child := newMenuLevel(mc.allocLevelGen(), buildMenuItemsDesc(childItems, childIDs))
	if focusChild && firstIdx >= 0 && firstIdx < len(childItems) {
		child.active = tokenFor(childIDs, firstIdx, child.structEpoch)
	}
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
	if !lvl.hasPlaced || lvl.placed != placed {
		// Unconditionally reset pointer history on first placement or any geometry
		// shift (including flip changes) so stale positions cannot trigger aim lock.
		mc.aim.reset()
		if mc.timerKind != menuTimerNone && (mc.timerDepth == depth || mc.timerDepth+1 == depth) {
			mc.cancelTimer()
		}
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
		ids := resolveUniqueMenuIDs(cur)
		viewEpoch := mc.levels[d].viewEpoch(buildMenuItemsDesc(cur, ids))
		idx, ok := resolveToken(mc.levels[d].openSub, ids, viewEpoch)
		if !ok || !validSubmenuTarget(d, idx, cur) {
			break
		}
		cur = cur[idx].Items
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
		ids := resolveUniqueMenuIDs(cur)
		idx, ok := resolveToken(mc.levels[d].openSub, ids, mc.levels[d].structEpoch)
		if !ok || !validSubmenuTarget(d, idx, cur) {
			return nil
		}
		cur = cur[idx].Items
	}
	return cur
}

func (mc *menuController) syncLevelState(depth int, items []MenuItem, ids resolvedMenuIDs, desc []menuItemDesc) bool {
	lvl := &mc.levels[depth]
	changed := false
	if !slices.Equal(desc, lvl.itemsDesc) {
		lvl.structEpoch++
		lvl.itemsDesc = desc
		changed = true
	}
	if lvl.active != (menuItemToken{}) {
		idx, ok := resolveToken(lvl.active, ids, lvl.structEpoch)
		if !ok || !menuItemChoosable(&items[idx]) {
			lvl.active = menuItemToken{}
			changed = true
		}
	}
	if mc.timerKind != menuTimerNone && mc.timerDepth == depth {
		idx, ok := resolveToken(mc.timerToken, ids, lvl.structEpoch)
		invalidOpen := mc.timerKind == menuTimerOpen && (!ok || !validSubmenuTarget(depth, idx, items))
		invalidGrace := mc.timerKind == menuTimerAimGrace && (!ok || !menuItemChoosable(&items[idx]))
		if mc.timerLevelGen != lvl.levelGen || invalidOpen || invalidGrace {
			mc.cancelTimer()
		}
	}
	lvl.pruneRowRefs(ids)
	return changed
}

// syncItems commits normalized item descriptors and structEpoch transitions,
// reconciling token bindings and pruning stale rowRefs. Called only from Effect.
func (mc *menuController) syncItems(items []MenuItem) {
	mc.rootItems = items
	if !mc.open || len(mc.levels) == 0 {
		return
	}
	changed := false
	cur := items
	for d := 0; d < len(mc.levels); d++ {
		ids := resolveUniqueMenuIDs(cur)
		desc := buildMenuItemsDesc(cur, ids)
		if mc.syncLevelState(d, cur, ids, desc) {
			changed = true
		}
		if d >= len(mc.levels)-1 {
			break
		}
		nextIdx, ok := resolveToken(mc.levels[d].openSub, ids, mc.levels[d].structEpoch)
		if !ok || !validSubmenuTarget(d, nextIdx, cur) {
			if mc.truncate(d + 1) {
				changed = true
			}
			break
		}
		cur = cur[nextIdx].Items
	}
	if changed {
		mc.bump()
	}
}

func (mc *menuController) deepestPanelDepthAt(pos core.Point) int {
	validCount := mc.validLevelCount(mc.rootItems)
	for d := validCount - 1; d >= 0; d-- {
		lvl := &mc.levels[d]
		if lvl.hasPlaced && rectContains(lvl.placed.PanelRect, pos) {
			return d
		}
	}
	return -1
}

func (mc *menuController) shouldHoldAimCone(depth int, itemTok menuItemToken, pos, prevPos core.Point, rtl bool) bool {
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
	if itemTok == parent.openSub {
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

func (mc *menuController) scheduleOpen(cx *core.Cx, depth int, itemTok menuItemToken) {
	if !mc.validDepth(depth) || depth+1 >= maxMenuDepth {
		return
	}
	gen := mc.levels[depth].levelGen
	if mc.timerKind == menuTimerOpen && mc.timerDepth == depth && mc.timerLevelGen == gen && mc.timerToken == itemTok {
		return
	}
	mc.cancelTimer()
	seq := mc.timerSeq
	mc.timerKind = menuTimerOpen
	mc.timerDepth = depth
	mc.timerLevelGen = gen
	mc.timerToken = itemTok
	mc.timer = cx.After(menuSubOpenDelay, func(*core.Cx) {
		if !mc.open || mc.timerSeq != seq || mc.timerKind != menuTimerOpen {
			return
		}
		mc.timer = core.TimerHandle{}
		mc.timerKind = menuTimerNone
		mc.timerLevelGen = 0
		mc.timerToken = menuItemToken{}
		if mc.hasKeyAt || mc.aim.active || !mc.validDepth(depth) || mc.levels[depth].levelGen != gen {
			return
		}
		items := mc.levelItems(depth)
		ids := resolveUniqueMenuIDs(items)
		lvl := &mc.levels[depth]
		idx, ok := resolveToken(itemTok, ids, lvl.structEpoch)
		if !ok || !validSubmenuTarget(depth, idx, items) || lvl.active != itemTok {
			return
		}
		if mc.openChild(depth, itemTok, false, items[idx].Items, -1) {
			mc.bump()
		}
	})
}

func (mc *menuController) scheduleAimGrace(cx *core.Cx, depth int, itemTok menuItemToken) {
	if !mc.validDepth(depth) || !mc.aim.active {
		return
	}
	gen := mc.levels[depth].levelGen
	// Always renew the grace timer on each protected pointer move.
	mc.cancelTimer()
	seq := mc.timerSeq
	mc.timerKind = menuTimerAimGrace
	mc.timerDepth = depth
	mc.timerLevelGen = gen
	mc.timerToken = itemTok
	mc.timer = cx.After(menuAimGrace, func(tcx *core.Cx) {
		if !mc.open || mc.timerSeq != seq || mc.timerKind != menuTimerAimGrace {
			return
		}
		mc.timer = core.TimerHandle{}
		mc.timerKind = menuTimerNone
		mc.timerLevelGen = 0
		mc.timerToken = menuItemToken{}
		if !mc.aim.active || !mc.validDepth(depth) || mc.levels[depth].levelGen != gen {
			mc.aim.clear()
			return
		}
		mc.aim.clear()
		items := mc.levelItems(depth)
		ids := resolveUniqueMenuIDs(items)
		idx, ok := resolveToken(itemTok, ids, mc.levels[depth].structEpoch)
		if ok && menuItemChoosable(&items[idx]) {
			mc.applyHoverTarget(tcx, items, depth, idx, itemTok, mc.aim.lastPos)
		}
	})
}

func (mc *menuController) handleRowPointer(
	cx *core.Cx,
	ev core.PointerEvent,
	items []MenuItem,
	depth, itemIdx int,
	rowGen uint64,
	itemTok menuItemToken,
) {
	if !mc.validDepth(depth) || mc.levels[depth].levelGen != rowGen {
		return
	}
	if ev.Phase == core.PointerLeave {
		if (mc.timerKind == menuTimerOpen || mc.timerKind == menuTimerAimGrace) &&
			mc.timerDepth == depth && mc.timerLevelGen == rowGen && mc.timerToken == itemTok {
			mc.cancelTimer()
		}
		return
	}
	if ev.Phase != core.PointerEnter && ev.Phase != core.PointerMove {
		return
	}
	if mc.deepestPanelDepthAt(ev.Position) != depth {
		return
	}
	if itemIdx < 0 || itemIdx >= len(items) || !menuItemChoosable(&items[itemIdx]) {
		// Preserve lastPos across separators and section headers so crossing
		// them from a submenu trigger row does not break the aiming cone.
		if (mc.timerKind == menuTimerOpen || mc.timerKind == menuTimerAimGrace) && mc.timerDepth == depth {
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
	if hadPrev && mc.shouldHoldAimCone(depth, itemTok, ev.Position, prevPos, rtl) {
		mc.scheduleAimGrace(cx, depth, itemTok)
		mc.aim.lastPtrDepth = depth
		return
	}
	mc.applyHoverTarget(cx, items, depth, itemIdx, itemTok, ev.Position)
	mc.aim.lastPtrDepth = depth
}

func (mc *menuController) handlePanelPointer(cx *core.Cx, ev core.PointerEvent, depth int, panelGen uint64) {
	if !mc.validDepth(depth) || mc.levels[depth].levelGen != panelGen {
		return
	}
	switch ev.Phase {
	case core.PointerEnter, core.PointerMove:
		targetDepth := mc.deepestPanelDepthAt(ev.Position)
		if targetDepth != depth {
			return
		}
		if mc.hasKeyAt {
			if ev.Position == mc.keyAt {
				return
			}
			mc.hasKeyAt = false
			mc.keyAt = core.Point{}
		}
		mc.hasLastPtrPos = true
		mc.lastPtrPos = ev.Position
		if mc.aim.active && targetDepth != mc.aim.depth {
			mc.aim.clear()
			mc.cancelTimer()
		}
		mc.aim.lastPtrDepth = targetDepth
		mc.setFocusDepth(cx, targetDepth)
	case core.PointerLeave:
		mc.hasLastPtrPos = false
		mc.lastPtrPos = core.Point{}
		mc.aim.reset()
		mc.cancelTimer()
	case core.PointerDown, core.PointerUp, core.PointerCancel:
	}
}

func (mc *menuController) applyHoverTarget(cx *core.Cx, items []MenuItem, depth, itemIdx int, itemTok menuItemToken, pos core.Point) {
	if !mc.validDepth(depth) || itemIdx < 0 || itemIdx >= len(items) {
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
	changed := lvl.active != itemTok || mc.focusDepth != depth
	lvl.active = itemTok
	mc.focusDepth = depth
	if it.Items != nil && depth+1 < maxMenuDepth {
		if lvl.openSub == itemTok {
			mc.cancelTimer()
			mc.aim.origin = pos
		} else {
			if len(mc.levels) > depth+1 {
				mc.truncate(depth + 1)
				changed = true
			}
			mc.scheduleOpen(cx, depth, itemTok)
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
