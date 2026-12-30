package core

import (
	"errors"
	"sort"
	"time"
)

type virtualProjectedMetrics struct {
	node                 *RenderNode
	vc                   *virtualScrollCold
	sc                   *scrollCold
	val                  virtualConfigValidation
	placed               virtualScrollPlacedSnapshot
	contentSize          Size
	min                  Point
	max                  Point
	projOffset           Point
	maxLogical           float64
	isHoriz              bool
	rtlHoriz             bool
	vpMain               float32
	originMain           float32
	extentsPtr           *blockedExtentIndex
	projectedExtents     blockedExtentIndex
	ownsProjectedExtents bool
	needIndexRebuild     bool
	hasPrevMax           bool
	prevMaxY             float32
	nextDiagSig          virtualDiagSig
}

func (m *virtualProjectedMetrics) releaseOwnedExtents() {
	if m != nil && m.ownsProjectedExtents {
		m.projectedExtents.reset()
		m.ownsProjectedExtents = false
		m.extentsPtr = nil
	}
}

type virtualRowPlanItem struct {
	index            int
	rowKind          uint8
	rowKey           string
	action           virtualRowBuildAction
	oldPos           int
	oldNode          *RenderNode
	oldSub           *nodeSubscriber
	newSub           *nodeSubscriber
	extent           float32
	pos              float64
	rowW             float32
	rowH             float32
	rowX             float32
	rowY             float32
	stillMoving      bool
	delayWakeAt      time.Time
	readScrollOffset bool
}

type virtualContainerPlan struct {
	node           *RenderNode
	vc             *virtualScrollCold
	sc             *scrollCold
	proj           virtualProjectedMetrics
	win            virtualWindowResult
	pinnedFocusIdx int
	shortCircuit   bool
	emptyOrInvalid bool
	poolPopped     int
	items          []virtualRowPlanItem
	leavingRows    []virtualRowEntry
}

type virtualAxisGeom struct {
	isHoriz    bool
	rtlHoriz   bool
	vpMain     float32
	originMain float32
	totalMain  float64
	maxLogical float64
	maxMain32  float32
}

func computeVirtualAxisGeom(
	vc *virtualScrollCold,
	sc *scrollCold,
	placed virtualScrollPlacedSnapshot,
	extents *blockedExtentIndex,
) virtualAxisGeom {
	isHoriz := sc.canScrollX && !sc.canScrollY
	rtlHoriz := isHoriz && placed.layoutDir == LayoutDirectionRightToLeft
	vpMain := placed.viewport.Height
	originMain := placed.origin.Y
	if isHoriz {
		vpMain = placed.viewport.Width
		originMain = placed.origin.X
	}
	totalMain := totalExtent64(vc, extents) + float64(placed.padMainStart) + float64(placed.padMainEnd)
	maxLogical64 := max(0.0, totalMain-float64(vpMain))
	maxMain32 := clampFiniteFloat32(maxLogical64)
	return virtualAxisGeom{
		isHoriz:    isHoriz,
		rtlHoriz:   rtlHoriz,
		vpMain:     vpMain,
		originMain: originMain,
		totalMain:  totalMain,
		maxLogical: maxLogical64,
		maxMain32:  maxMain32,
	}
}

func computeVirtualWindowForAxis(
	vc *virtualScrollCold,
	extents *blockedExtentIndex,
	sc *scrollCold,
	placed virtualScrollPlacedSnapshot,
	geom virtualAxisGeom,
	offset Point,
	scratchIndices *[]int,
) virtualWindowResult {
	logicalOff := logicalScrollOffset(offset, sc.canScrollX, sc.canScrollY, geom.rtlHoriz)
	*scratchIndices = (*scratchIndices)[:0]
	winRes := computeVirtualWindow(
		vc,
		extents,
		logicalOff,
		geom.maxLogical,
		geom.vpMain,
		placed.padMainStart,
		placed.padMainEnd,
		geom.originMain,
		geom.rtlHoriz,
		vc.overscan,
		vc.pinnedTargetIdx,
		*scratchIndices,
	)
	if winRes.indices != nil {
		*scratchIndices = winRes.indices
	}
	return winRes
}

func computeProjectedScrollBounds(
	sc *scrollCold,
	placed virtualScrollPlacedSnapshot,
	geom virtualAxisGeom,
	skipStickToBottom bool,
) (contentSize Size, minPt, maxPt, projOffset Point) {
	contentMain := clampFiniteFloat32(max(float64(geom.vpMain), geom.totalMain))
	if geom.isHoriz {
		contentSize = Size{Width: contentMain, Height: placed.viewport.Height}
		if geom.rtlHoriz {
			minPt = Point{X: -geom.maxMain32}
		} else {
			maxPt = Point{X: geom.maxMain32}
		}
	} else {
		contentSize = Size{Width: placed.viewport.Width, Height: contentMain}
		maxPt = Point{Y: geom.maxMain32}
	}
	projOffset = sc.offset
	if !skipStickToBottom && sc.stickToBottom && sc.canScrollY {
		wasAtBottom := !sc.hasPrevMax || projOffset.Y >= sc.prevMaxY-1
		if wasAtBottom && (!sc.hasPrevMax || maxPt.Y > sc.prevMaxY) {
			projOffset.Y = maxPt.Y
		}
	}
	projOffset = clampScrollPoint(projOffset, minPt, maxPt)
	if !sc.canScrollX {
		projOffset.X = 0
	}
	if !sc.canScrollY {
		projOffset.Y = 0
	}
	return contentSize, minPt, maxPt, projOffset
}

// tryShortCircuitFromExistingState performs a zero-callback, zero-allocation
// preflight check using only cached placed/extents/window state.
func (p *framePipeline) tryShortCircuitFromExistingState(n *RenderNode, scale float32) bool {
	vc := n.virtualCold()
	sc := n.scrollCold()
	if vc == nil || sc == nil || !vc.hasPlacedWindow || vc.specDirty || vc.pendingInhMask != 0 {
		return false
	}
	if _, cmdApplied := p.postLayoutScratch.cmdAppliedNodes[n.id]; cmdApplied {
		return false
	}
	val := validateVirtualScrollConfig(vc)
	curPlaced := computeVirtualScrollPlacedSnapshot(n, sc, scale)
	nextSig := configValidationDiagSig(val)
	if curPlaced.hostHidden || val.blockingErr != nil {
		return isEmptyHiddenVirtualScrollSteady(n, vc, sc, curPlaced, nextSig)
	}
	var extentsPtr *blockedExtentIndex
	if val.mode == virtualExtentVariable {
		if !vc.extentsValid ||
			vc.syncedMode != virtualExtentVariable ||
			vc.syncedItemCount != vc.itemCount ||
			(vc.dataVersion != 0 && vc.syncedDataVersion != vc.dataVersion) {
			return false
		}
		extentsPtr = &vc.extents
	}
	if vc.placed != curPlaced {
		return false
	}
	geom := computeVirtualAxisGeom(vc, sc, curPlaced, extentsPtr)
	contentSize, minPt, maxPt, projOffset := computeProjectedScrollBounds(sc, curPlaced, geom, false)
	if !scrollStateMatchesValues(n, sc, curPlaced.viewport, contentSize, minPt, maxPt, projOffset, true, maxPt.Y) {
		return false
	}
	winRes := computeVirtualWindowForAxis(vc, extentsPtr, sc, curPlaced, geom, projOffset, &p.postLayoutScratch.targetIndices)
	if winRes.truncated {
		nextSig.rowBudgetExceeded = true
	}
	if vc.diagSig != nextSig || vc.pinnedTargetIdx != winRes.nextPinnedTarget || vc.pinnedFocusIdx != -1 {
		return false
	}
	if vc.pinFocused && p.currentFocusedNodeID().Valid() {
		if entry, ok := p.findFocusedMountedRow(n, vc); ok && !windowContainsIndex(&winRes, entry.index) {
			return false
		}
	}
	if !winRes.hasWindow && !winRes.hasPinnedTarget {
		return len(vc.mountedRows) == 0 && len(n.children) == 0
	}
	if !mountedRowsMatchWindow(vc.mountedRows, &winRes, -1) {
		return false
	}
	return p.allMountedRowsCleanForShortCircuit(vc, projOffset)
}

func isEmptyHiddenVirtualScrollSteady(
	n *RenderNode,
	vc *virtualScrollCold,
	sc *scrollCold,
	curPlaced virtualScrollPlacedSnapshot,
	nextSig virtualDiagSig,
) bool {
	return len(vc.mountedRows) == 0 &&
		len(n.children) == 0 &&
		!vc.extentsValid &&
		vc.placed == curPlaced &&
		vc.diagSig == nextSig &&
		vc.pinnedTargetIdx == -1 &&
		vc.pinnedFocusIdx == -1 &&
		sc.contentSize == (Size{}) &&
		sc.min == (Point{}) &&
		sc.max == (Point{}) &&
		sc.offset == (Point{}) &&
		n.contentSize == (Size{})
}

func scrollStateMatchesValues(
	n *RenderNode,
	sc *scrollCold,
	viewport Size,
	contentSize Size,
	minPt Point,
	maxPt Point,
	projOffset Point,
	hasPrevMax bool,
	prevMaxY float32,
) bool {
	return sc.viewport == viewport &&
		sc.contentSize == contentSize &&
		sc.min == minPt &&
		sc.max == maxPt &&
		sc.offset == projOffset &&
		sc.hasPrevMax == hasPrevMax &&
		sc.prevMaxY == prevMaxY &&
		n.contentSize == contentSize
}

func (p *framePipeline) allMountedRowsCleanForShortCircuit(vc *virtualScrollCold, projOffset Point) bool {
	for i := range vc.mountedRows {
		entry := vc.mountedRows[i]
		if entry.rowKind == vRowTempIdx && !vc.diagSig.duplicateItemKey {
			return false
		}
		if entry.readScrollOffset && entry.builtScrollOffset != projOffset {
			return false
		}
		if entry.rowSub == nil || entry.rowSub.state != computedClean {
			return false
		}
		rowNode := p.tree.arena.resolve(entry.nodeID)
		if rowNode == nil || rowNode.flags&flagDead != 0 {
			return false
		}
		if rowNode.dirty&(dirtyReconcile|subDirtyReconcile|dirtyStyle|subDirtyStyle|dirtyLayout|subDirtyLayout) != 0 || rowNode.inhDirtyMask() != 0 {
			return false
		}
	}
	return true
}

func (p *framePipeline) projectVirtualScrollMetrics(
	n *RenderNode,
	scale float32,
	skipStickToBottom bool,
	out *virtualProjectedMetrics,
) {
	vc := n.virtualCold()
	sc := n.scrollCold()
	*out = virtualProjectedMetrics{
		node: n,
		vc:   vc,
		sc:   sc,
	}
	val := validateVirtualScrollConfig(vc)
	out.val = val
	out.placed = computeVirtualScrollPlacedSnapshot(n, sc, scale)
	out.nextDiagSig = configValidationDiagSig(val)
	if out.placed.hostHidden || val.blockingErr != nil || sc == nil || vc == nil {
		return
	}

	needRebuild := val.mode == virtualExtentVariable &&
		(!vc.extentsValid ||
			vc.syncedMode != virtualExtentVariable ||
			vc.syncedItemCount != vc.itemCount ||
			(vc.dataVersion == 0 && vc.specDirty) ||
			(vc.dataVersion != 0 && vc.syncedDataVersion != vc.dataVersion))
	out.needIndexRebuild = needRebuild
	if val.mode == virtualExtentVariable {
		if needRebuild {
			out.projectedExtents.rebuild(vc.itemCount, vc.itemExtentAt)
			out.ownsProjectedExtents = true
			out.extentsPtr = &out.projectedExtents
		} else {
			out.extentsPtr = &vc.extents
		}
	}

	geom := computeVirtualAxisGeom(vc, sc, out.placed, out.extentsPtr)
	out.isHoriz = geom.isHoriz
	out.rtlHoriz = geom.rtlHoriz
	out.vpMain = geom.vpMain
	out.originMain = geom.originMain
	out.maxLogical = geom.maxLogical

	out.contentSize, out.min, out.max, out.projOffset = computeProjectedScrollBounds(sc, out.placed, geom, skipStickToBottom)
	out.hasPrevMax = true
	out.prevMaxY = out.max.Y
}

func configValidationDiagSig(val virtualConfigValidation) virtualDiagSig {
	var sig virtualDiagSig
	if val.axisErr != nil {
		sig.invalidAxis = true
	}
	switch {
	case errors.Is(val.blockingErr, errVirtualScrollInvalidItemCount):
		sig.invalidCount = true
	case errors.Is(val.blockingErr, errVirtualScrollVariableItemCountExceeded):
		sig.variableItemCountExceeded = true
	case errors.Is(val.blockingErr, errVirtualScrollInvalidExtentMode):
		sig.invalidExtent = true
	case errors.Is(val.blockingErr, errVirtualScrollNilBuildItem):
		sig.nilBuildItem = true
	}
	return sig
}

func (p *framePipeline) planVirtualScrollContainer(
	n *RenderNode,
	scale float32,
	plan *virtualContainerPlan,
	forceStep1 bool,
) {
	sc := &p.postLayoutScratch
	_, cmdApplied := sc.cmdAppliedNodes[n.id]
	plan.node = n
	plan.vc = n.virtualCold()
	plan.sc = n.scrollCold()
	plan.pinnedFocusIdx = -1
	p.projectVirtualScrollMetrics(n, scale, cmdApplied, &plan.proj)
	if plan.vc == nil || plan.sc == nil || plan.proj.placed.hostHidden || plan.proj.val.blockingErr != nil {
		plan.emptyOrInvalid = true
		plan.shortCircuit = canShortCircuitEmptyVirtualScroll(n, plan.vc, plan.sc, &plan.proj)
		if !plan.shortCircuit && plan.vc != nil && len(plan.vc.mountedRows) > 0 {
			plan.leavingRows = append([]virtualRowEntry(nil), plan.vc.mountedRows...)
		}
		return
	}

	vc := plan.vc
	proj := &plan.proj
	geom := virtualAxisGeom{
		isHoriz:    proj.isHoriz,
		rtlHoriz:   proj.rtlHoriz,
		vpMain:     proj.vpMain,
		originMain: proj.originMain,
		maxLogical: proj.maxLogical,
	}
	winRes := computeVirtualWindowForAxis(vc, proj.extentsPtr, plan.sc, proj.placed, geom, proj.projOffset, &sc.targetIndices)
	plan.win = winRes
	if winRes.truncated {
		proj.nextDiagSig.rowBudgetExceeded = true
	}

	pinFocusIdx := p.resolvePinnedFocusIndex(n, vc, proj, &winRes)
	enforceVirtualWindowRowBudget(&winRes, pinFocusIdx)
	plan.win = winRes
	if winRes.truncated {
		proj.nextDiagSig.rowBudgetExceeded = true
	}
	plan.pinnedFocusIdx = pinFocusIdx

	if !winRes.hasWindow && !winRes.hasPinnedTarget && pinFocusIdx < 0 {
		plan.emptyOrInvalid = true
		plan.shortCircuit = canShortCircuitEmptyValidVirtualScroll(n, vc, plan.sc, proj, winRes.nextPinnedTarget)
		if !plan.shortCircuit && len(vc.mountedRows) > 0 {
			plan.leavingRows = append([]virtualRowEntry(nil), vc.mountedRows...)
		}
		return
	}

	if !forceStep1 && p.tryShortCircuitMountedWindow(n, vc, plan.sc, proj, &winRes, pinFocusIdx) {
		plan.shortCircuit = true
		return
	}

	p.populateVirtualContainerPlanItems(vc, proj, &winRes, pinFocusIdx, plan)
}

func canShortCircuitEmptyVirtualScroll(n *RenderNode, vc *virtualScrollCold, sc *scrollCold, proj *virtualProjectedMetrics) bool {
	if vc == nil || sc == nil {
		return false
	}
	return len(vc.mountedRows) == 0 &&
		len(n.children) == 0 &&
		!vc.extentsValid &&
		!vc.specDirty &&
		vc.pendingInhMask == 0 &&
		vc.hasPlacedWindow &&
		vc.placed == proj.placed &&
		vc.diagSig == proj.nextDiagSig &&
		vc.pinnedTargetIdx == -1 &&
		vc.pinnedFocusIdx == -1 &&
		sc.contentSize == (Size{}) &&
		sc.min == (Point{}) &&
		sc.max == (Point{}) &&
		sc.offset == (Point{}) &&
		n.contentSize == (Size{})
}

func canShortCircuitEmptyValidVirtualScroll(n *RenderNode, vc *virtualScrollCold, sc *scrollCold, proj *virtualProjectedMetrics, nextPin int) bool {
	return len(vc.mountedRows) == 0 &&
		len(n.children) == 0 &&
		!proj.needIndexRebuild &&
		!vc.specDirty &&
		vc.pendingInhMask == 0 &&
		vc.hasPlacedWindow &&
		vc.placed == proj.placed &&
		vc.diagSig == proj.nextDiagSig &&
		vc.pinnedTargetIdx == nextPin &&
		vc.pinnedFocusIdx == -1 &&
		scrollMetricsEqual(n, sc, proj)
}

func scrollMetricsEqual(n *RenderNode, sc *scrollCold, proj *virtualProjectedMetrics) bool {
	return scrollStateMatchesValues(
		n,
		sc,
		proj.placed.viewport,
		proj.contentSize,
		proj.min,
		proj.max,
		proj.projOffset,
		proj.hasPrevMax,
		proj.prevMaxY,
	)
}

func (p *framePipeline) findFocusedMountedRow(vsNode *RenderNode, vc *virtualScrollCold) (virtualRowEntry, bool) {
	if !vc.pinFocused || len(vc.mountedRows) == 0 {
		return virtualRowEntry{}, false
	}
	focID := p.currentFocusedNodeID()
	if !focID.Valid() {
		return virtualRowEntry{}, false
	}
	focNode := p.tree.arena.resolve(focID)
	if focNode == nil || focNode.flags&flagDead != 0 {
		return virtualRowEntry{}, false
	}
	var rowNode *RenderNode
	for cur := focNode; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.parentPtr == vsNode {
			rowNode = cur
			break
		}
	}
	if rowNode == nil {
		return virtualRowEntry{}, false
	}
	for i := range vc.mountedRows {
		if vc.mountedRows[i].nodeID == rowNode.id {
			return vc.mountedRows[i], true
		}
	}
	return virtualRowEntry{}, false
}

func (p *framePipeline) resolvePinnedFocusIndex(
	vsNode *RenderNode,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	winRes *virtualWindowResult,
) int {
	entry, ok := p.findFocusedMountedRow(vsNode, vc)
	if !ok || entry.index < 0 || entry.index >= vc.itemCount {
		return -1
	}
	ext := canonicalExtent(vc, proj.extentsPtr, entry.index)
	itemPos := itemOffset64(vc, proj.extentsPtr, entry.index)
	if !isFiniteRowPlacement(proj.originMain, itemPos, ext, proj.rtlHoriz) {
		return -1
	}
	if windowContainsIndex(winRes, entry.index) {
		return -1
	}
	if !isPinnedFocusIdentityValid(vc, entry) {
		return -1
	}
	return entry.index
}

func isPinnedFocusIdentityValid(vc *virtualScrollCold, entry virtualRowEntry) bool {
	if vc.itemKey == nil {
		return entry.rowKind == vRowInt
	}
	if entry.rowKind != vRowKey && entry.rowKind != vRowTempIdx {
		return false
	}
	return vc.itemKey(entry.index) == entry.rowKey
}

func windowContainsIndex(win *virtualWindowResult, idx int) bool {
	if win.hasPinnedTarget && win.pinnedTargetIdx == idx {
		return true
	}
	if !win.hasWindow {
		return false
	}
	if win.indices == nil {
		return idx >= win.winStart && idx <= win.winEnd
	}
	pos := sort.SearchInts(win.indices, idx)
	return pos < len(win.indices) && win.indices[pos] == idx
}

func mountedRowsMatchWindow(mounted []virtualRowEntry, win *virtualWindowResult, pinFocusIdx int) bool {
	expected := 0
	if win.hasWindow {
		if win.indices != nil {
			expected += len(win.indices)
		} else {
			expected += win.winEnd - win.winStart + 1
		}
	}
	if win.hasPinnedTarget && !windowBaseContains(win, win.pinnedTargetIdx) {
		expected++
	}
	if pinFocusIdx >= 0 {
		expected++
	}
	if len(mounted) != expected {
		return false
	}
	for i := range mounted {
		idx := mounted[i].index
		if i > 0 && idx <= mounted[i-1].index {
			return false
		}
		if idx == pinFocusIdx {
			continue
		}
		if !windowContainsIndex(win, idx) {
			return false
		}
	}
	return true
}

func windowBaseContains(win *virtualWindowResult, idx int) bool {
	if !win.hasWindow {
		return false
	}
	if win.indices == nil {
		return idx >= win.winStart && idx <= win.winEnd
	}
	pos := sort.SearchInts(win.indices, idx)
	return pos < len(win.indices) && win.indices[pos] == idx
}

func (p *framePipeline) tryShortCircuitMountedWindow(
	n *RenderNode,
	vc *virtualScrollCold,
	sc *scrollCold,
	proj *virtualProjectedMetrics,
	winRes *virtualWindowResult,
	pinFocusIdx int,
) bool {
	if proj.needIndexRebuild || vc.specDirty || vc.pendingInhMask != 0 || !vc.hasPlacedWindow {
		return false
	}
	if vc.placed != proj.placed || vc.diagSig != proj.nextDiagSig {
		return false
	}
	if vc.pinnedTargetIdx != winRes.nextPinnedTarget || vc.pinnedFocusIdx != pinFocusIdx {
		return false
	}
	if !scrollMetricsEqual(n, sc, proj) {
		return false
	}
	if !mountedRowsMatchWindow(vc.mountedRows, winRes, pinFocusIdx) {
		return false
	}
	return p.allMountedRowsCleanForShortCircuit(vc, proj.projOffset)
}

func assembleSortedTargetIndices(win *virtualWindowResult, pinFocusIdx int, dst []int) []int {
	out := dst[:0]
	if win.hasWindow {
		if win.indices != nil {
			out = append(out, win.indices...)
		} else {
			for idx := win.winStart; idx <= win.winEnd; idx++ {
				out = append(out, idx)
			}
		}
	}
	if win.hasPinnedTarget {
		out = insertSortedUniqueInt(out, win.pinnedTargetIdx)
	}
	if pinFocusIdx >= 0 {
		out = insertSortedUniqueInt(out, pinFocusIdx)
	}
	return out
}

func insertSortedUniqueInt(s []int, v int) []int {
	pos := sort.SearchInts(s, v)
	if pos < len(s) && s[pos] == v {
		return s
	}
	s = append(s, 0)
	copy(s[pos+1:], s[pos:])
	s[pos] = v
	return s
}

func (p *framePipeline) populateVirtualContainerPlanItems(
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	winRes *virtualWindowResult,
	pinFocusIdx int,
	plan *virtualContainerPlan,
) {
	sc := &p.postLayoutScratch
	var idxBuf []int
	if winRes.indices != nil {
		// Copy out before assembling because sc.targetIndices aliases winRes.indices.
		idxBuf = make([]int, 0, len(winRes.indices)+2)
	} else {
		idxBuf = sc.targetIndices[:0]
	}
	indices := assembleSortedTargetIndices(winRes, pinFocusIdx, idxBuf)
	sameIndices := !vc.specDirty &&
		!proj.needIndexRebuild &&
		!vc.diagSig.duplicateItemKey &&
		!(vc.itemKey != nil && !vc.diagSig.duplicateItemKey && mountedRowsHaveTempIdx(vc.mountedRows)) &&
		mountedRowsMatchExactIndices(vc.mountedRows, indices)

	items := make([]virtualRowPlanItem, len(indices))
	matchedOld := make([]bool, len(vc.mountedRows))
	forceRebuildAll := vc.specDirty || !vc.hasPlacedWindow || vc.placed.viewport != proj.placed.viewport || vc.placed.scale != proj.placed.scale

	focusedTempIdx := -1
	if entry, ok := p.findFocusedMountedRow(plan.node, vc); ok && entry.rowKind == vRowTempIdx {
		focusedTempIdx = entry.index
	}
	p.assignRowKeysAndMatchOld(vc, proj, indices, sameIndices, focusedTempIdx, items, matchedOld)

	for i := range items {
		item := &items[i]
		item.extent = canonicalExtent(vc, proj.extentsPtr, item.index)
		item.pos = itemOffset64(vc, proj.extentsPtr, item.index)
		computeVirtualRowBox(proj, item)
		var prevEntry *virtualRowEntry
		if item.oldPos >= 0 && item.oldPos < len(vc.mountedRows) {
			prevEntry = &vc.mountedRows[item.oldPos]
		}
		p.classifyVirtualRowAction(item, prevEntry, proj.projOffset, forceRebuildAll)
	}
	plan.items = items
	for oldPos, entry := range vc.mountedRows {
		if !matchedOld[oldPos] {
			plan.leavingRows = append(plan.leavingRows, entry)
		}
	}
}

func mountedRowsHaveTempIdx(mounted []virtualRowEntry) bool {
	for i := range mounted {
		if mounted[i].rowKind == vRowTempIdx {
			return true
		}
	}
	return false
}

func mountedRowsMatchExactIndices(mounted []virtualRowEntry, indices []int) bool {
	if len(mounted) != len(indices) {
		return false
	}
	for i := range indices {
		if mounted[i].index != indices[i] {
			return false
		}
	}
	return true
}

func (p *framePipeline) assignRowKeysAndMatchOld(
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	indices []int,
	sameIndices bool,
	focusedTempIdx int,
	items []virtualRowPlanItem,
	matchedOld []bool,
) {
	if sameIndices {
		for i, idx := range indices {
			old := vc.mountedRows[i]
			items[i] = virtualRowPlanItem{
				index:   idx,
				rowKind: old.rowKind,
				rowKey:  old.rowKey,
				oldPos:  i,
				oldNode: p.tree.arena.resolve(old.nodeID),
				oldSub:  old.rowSub,
			}
			matchedOld[i] = true
		}
		return
	}
	if vc.itemKey == nil {
		p.assignRowIntKeys(vc, indices, items, matchedOld)
		return
	}
	sc := &p.postLayoutScratch
	prepareRowKeyScratch(sc, vc, len(indices))
	if !vc.specDirty && !proj.needIndexRebuild && !vc.diagSig.duplicateItemKey && len(vc.mountedRows) > 0 {
		if p.assignRowKeysSteadyWindow(sc, vc, proj, indices, items, matchedOld) {
			return
		}
		clear(matchedOld)
		clear(sc.scratchKeyIdx)
	}
	p.assignRowKeysFull(sc, vc, proj, indices, focusedTempIdx, items, matchedOld)
}

func (p *framePipeline) assignRowIntKeys(
	vc *virtualScrollCold,
	indices []int,
	items []virtualRowPlanItem,
	matchedOld []bool,
) {
	for i, idx := range indices {
		item := virtualRowPlanItem{index: idx, rowKind: vRowInt, oldPos: -1}
		if oldPos := vc.findMountedRowByIndex(idx); oldPos >= 0 && vc.mountedRows[oldPos].rowKind == vRowInt {
			item.oldPos = oldPos
			item.oldNode = p.tree.arena.resolve(vc.mountedRows[oldPos].nodeID)
			item.oldSub = vc.mountedRows[oldPos].rowSub
			matchedOld[oldPos] = true
		}
		items[i] = item
	}
}

func prepareRowKeyScratch(sc *postLayoutScratch, vc *virtualScrollCold, n int) {
	if sc.scratchKeyIdx == nil {
		sc.scratchKeyIdx = make(map[string]int, n)
	} else {
		clear(sc.scratchKeyIdx)
	}
	if len(vc.mountedRows) > 0 {
		if sc.oldKeyPos == nil {
			sc.oldKeyPos = make(map[string]int, len(vc.mountedRows))
		} else {
			clear(sc.oldKeyPos)
		}
		for oldPos, entry := range vc.mountedRows {
			if entry.rowKind == vRowKey {
				sc.oldKeyPos[entry.rowKey] = oldPos
			}
		}
	}
}

func (p *framePipeline) assignRowKeysSteadyWindow(
	sc *postLayoutScratch,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	indices []int,
	items []virtualRowPlanItem,
	matchedOld []bool,
) bool {
	for i, idx := range indices {
		oldPos := vc.findMountedRowByIndex(idx)
		if oldPos < 0 {
			items[i] = virtualRowPlanItem{index: idx, oldPos: -1}
			continue
		}
		old := vc.mountedRows[oldPos]
		if old.rowKind != vRowKey {
			return false
		}
		sc.scratchKeyIdx[old.rowKey] = i
		items[i] = virtualRowPlanItem{
			index:   idx,
			rowKind: old.rowKind,
			rowKey:  old.rowKey,
			oldPos:  oldPos,
			oldNode: p.tree.arena.resolve(old.nodeID),
			oldSub:  old.rowSub,
		}
		matchedOld[oldPos] = true
	}
	for i, idx := range indices {
		if items[i].oldPos >= 0 {
			continue
		}
		key := vc.itemKey(idx)
		if prevIdx, dup := sc.scratchKeyIdx[key]; dup {
			if prevIdx > i {
				return false
			}
			proj.nextDiagSig.duplicateItemKey = true
			items[i] = virtualRowPlanItem{index: idx, rowKind: vRowTempIdx, rowKey: key, oldPos: -1}
			continue
		}
		sc.scratchKeyIdx[key] = i
		item := virtualRowPlanItem{index: idx, rowKind: vRowKey, rowKey: key, oldPos: -1}
		if oldPos, ok := sc.oldKeyPos[key]; ok && !matchedOld[oldPos] {
			item.oldPos = oldPos
			item.oldNode = p.tree.arena.resolve(vc.mountedRows[oldPos].nodeID)
			item.oldSub = vc.mountedRows[oldPos].rowSub
			matchedOld[oldPos] = true
		}
		items[i] = item
	}
	return true
}

func (p *framePipeline) matchExistingTempIdxRow(
	vc *virtualScrollCold,
	idx int,
	key string,
	matchedOld []bool,
) (virtualRowPlanItem, bool) {
	oldPos := vc.findMountedRowByIndex(idx)
	if oldPos < 0 || matchedOld[oldPos] || vc.mountedRows[oldPos].rowKind != vRowTempIdx || vc.mountedRows[oldPos].rowKey != key {
		return virtualRowPlanItem{index: idx, rowKind: vRowTempIdx, rowKey: key, oldPos: -1}, false
	}
	matchedOld[oldPos] = true
	return virtualRowPlanItem{
		index:   idx,
		rowKind: vRowTempIdx,
		rowKey:  key,
		oldPos:  oldPos,
		oldNode: p.tree.arena.resolve(vc.mountedRows[oldPos].nodeID),
		oldSub:  vc.mountedRows[oldPos].rowSub,
	}, true
}

func (p *framePipeline) assignRowKeysFull(
	sc *postLayoutScratch,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	indices []int,
	focusedTempIdx int,
	items []virtualRowPlanItem,
	matchedOld []bool,
) {
	for i, idx := range indices {
		key := vc.itemKey(idx)
		if _, dup := sc.scratchKeyIdx[key]; dup {
			proj.nextDiagSig.duplicateItemKey = true
			items[i], _ = p.matchExistingTempIdxRow(vc, idx, key, matchedOld)
			continue
		}
		sc.scratchKeyIdx[key] = i
		if idx == focusedTempIdx {
			if item, ok := p.matchExistingTempIdxRow(vc, idx, key, matchedOld); ok {
				items[i] = item
				continue
			}
		}
		item := virtualRowPlanItem{index: idx, rowKind: vRowKey, rowKey: key, oldPos: -1}
		if oldPos, ok := sc.oldKeyPos[key]; len(vc.mountedRows) > 0 && ok && !matchedOld[oldPos] {
			item.oldPos = oldPos
			item.oldNode = p.tree.arena.resolve(vc.mountedRows[oldPos].nodeID)
			item.oldSub = vc.mountedRows[oldPos].rowSub
			matchedOld[oldPos] = true
		}
		items[i] = item
	}
}

func computeVirtualRowBox(proj *virtualProjectedMetrics, item *virtualRowPlanItem) {
	if proj.isHoriz {
		item.rowW = item.extent
		item.rowH = proj.placed.rowCross
		item.rowY = proj.placed.origin.Y
		if proj.rtlHoriz {
			item.rowX = proj.placed.origin.X - float32(item.pos) - item.extent
		} else {
			item.rowX = proj.placed.origin.X + float32(item.pos)
		}
		return
	}
	item.rowW = proj.placed.rowCross
	item.rowH = item.extent
	item.rowX = proj.placed.origin.X
	item.rowY = proj.placed.origin.Y + float32(item.pos)
}

func (p *framePipeline) classifyVirtualRowAction(
	item *virtualRowPlanItem,
	prevEntry *virtualRowEntry,
	projOffset Point,
	forceRebuildAll bool,
) {
	if item.oldPos < 0 || item.oldNode == nil || item.oldNode.flags&flagDead != 0 {
		item.action = vBuildNew
		return
	}
	// Keyed row migrated to a different index must re-run BuildItem with the new index.
	if item.oldNode.cold != nil && item.oldNode.cold.virtualRowIdx != item.index {
		item.action = vBuildRebuild
		return
	}
	if forceRebuildAll || item.oldSub == nil {
		item.action = vBuildRebuild
		return
	}
	if prevEntry != nil && prevEntry.readScrollOffset && prevEntry.builtScrollOffset != projOffset {
		item.action = vBuildRebuild
		return
	}
	if p.nodeSubscriberNeedsRunForVS(item.oldSub) {
		item.action = vBuildRebuild
		return
	}
	if item.oldNode.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
		if p.subtreeNeedsVirtualRowReconcile(item.oldNode) {
			item.action = vBuildReconcileExisting
			return
		}
	}
	item.action = vBuildReuse
}

func (p *framePipeline) nodeSubscriberNeedsRunForVS(s *nodeSubscriber) bool {
	if s == nil || s.state == computedDirty {
		return true
	}
	if s.state == computedClean {
		return false
	}
	if p.tree.app != nil && p.tree.app.isVerifyReadOnly() {
		vrc := p.tree.app.verifyCtxForReadOnly()
		if vrc == nil {
			return true
		}
		for _, rec := range s.deps {
			if rec.dep.depPeekVersionReadOnly(vrc) != rec.version {
				return true
			}
		}
		return false
	}
	return s.needsRun(p.tree.app)
}

func (p *framePipeline) subtreeNeedsVirtualRowReconcile(n *RenderNode) bool {
	if p.tree.app == nil || !p.tree.app.isVerifyReadOnly() {
		return resolveCheckOnlyDirtySubtree(p.tree, n)
	}
	return p.subtreeNeedsVirtualRowReconcileReadOnly(n)
}

func (p *framePipeline) subtreeNeedsVirtualRowReconcileReadOnly(n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 || n.isDeferredReconcileHost() {
		return false
	}
	if n.kind == kindErrorBoundary || n.dirty&dirtyReconcile != 0 {
		return true
	}
	if n.cold != nil && n.cold.buildSub != nil && p.nodeSubscriberNeedsRunForVS(n.cold.buildSub) {
		return true
	}
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 || ch.isDeferredReconcileHost() {
			continue
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) == 0 {
			continue
		}
		if p.subtreeNeedsVirtualRowReconcileReadOnly(ch) {
			return true
		}
	}
	return false
}

func peekVirtualRowSub(t *treeStore, hostID NodeID, vc *virtualScrollCold, popped *int) *nodeSubscriber {
	if idx := len(vc.freeRowSubs) - 1 - *popped; idx >= 0 {
		*popped++
		sub := vc.freeRowSubs[idx]
		sub.tree = t
		sub.nodeID = hostID
		sub.kind = subVirtualRow
		sub.state = computedDirty
		return sub
	}
	return &nodeSubscriber{
		tree:   t,
		nodeID: hostID,
		kind:   subVirtualRow,
		state:  computedDirty,
	}
}

func invokeVirtualBuildItem(
	app *App,
	baseCx *Cx,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	sub *nodeSubscriber,
	index int,
	readScrollOffset *bool,
) Element {
	tok := &ctxLiveness{}
	tok.live.Store(true)
	rowCx := *baseCx
	rowCx.scope = nil
	rowCx.readTarget = sub.beginRecord()
	rowCx.liveness = tok
	defer func() {
		tok.live.Store(false)
		rowCx.readTarget = nil
	}()
	vcCtx := &VirtualScrollContext{
		app:              app,
		cx:               &rowCx,
		vc:               vc,
		extents:          proj.extentsPtr,
		viewport:         proj.placed.viewport,
		scale:            proj.placed.scale,
		scrollOffset:     proj.projOffset,
		readScrollOffset: readScrollOffset,
		liveness:         tok,
	}
	return vc.buildItem(vcCtx, index)
}
