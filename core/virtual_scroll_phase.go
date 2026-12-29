package core

import (
	"errors"
	"maps"
	"slices"
	"sort"

	"github.com/linuxsong/ambi/internal/layout"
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
	index                  int
	rowKind                uint8
	rowKey                 string
	action                 virtualRowBuildAction
	oldPos                 int
	oldNode                *RenderNode
	oldSub                 *nodeSubscriber
	newSub                 *nodeSubscriber
	builtEl                Element
	clearCheckOnlyInPhaseB bool
	extent                 float32
	pos                    float64
	rowW                   float32
	rowH                   float32
	rowX                   float32
	rowY                   float32
	stillMoving            bool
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

type virtualContainerTx struct {
	started           bool
	localSt           *phase1State
	emittedGlobalKeys map[GlobalKey]struct{}
	acquiredRowSubs   []*nodeSubscriber
	nextRows          []virtualRowEntry
	pendingOnError    []pendingBoundaryError
	contentChanged    bool
	placedAnyRow      bool
}

type domainHandleMaps struct {
	frameGKs        map[GlobalKey]NodeID
	frameRefs       map[*Ref]NodeID
	frameOverflow   map[*OverflowState]NodeID
	frameText       map[*TextFieldState]NodeID
	frameScroll     map[*ScrollController]NodeID
	ovPendingRefs   map[*Ref]NodeID
	ovPendingScroll map[*ScrollController]NodeID
}

type mapUndoEntry[K comparable] struct {
	key     K
	prev    NodeID
	existed bool
}

type domainHandleUndoLog struct {
	dm              domainHandleMaps
	gks             []mapUndoEntry[scopedGlobalKey]
	frameGKs        []mapUndoEntry[GlobalKey]
	refs            []mapUndoEntry[*Ref]
	ovPendingRefs   []mapUndoEntry[*Ref]
	overflows       []mapUndoEntry[*OverflowState]
	texts           []mapUndoEntry[*TextFieldState]
	scrollCtrls     []mapUndoEntry[*ScrollController]
	ovPendingScroll []mapUndoEntry[*ScrollController]
}

func (u *domainHandleUndoLog) begin(dm domainHandleMaps) {
	u.clear()
	u.dm = dm
}

func (u *domainHandleUndoLog) clear() {
	u.dm = domainHandleMaps{}
	u.gks = shrinkOrClearSlice(u.gks)
	u.frameGKs = shrinkOrClearSlice(u.frameGKs)
	u.refs = shrinkOrClearSlice(u.refs)
	u.ovPendingRefs = shrinkOrClearSlice(u.ovPendingRefs)
	u.overflows = shrinkOrClearSlice(u.overflows)
	u.texts = shrinkOrClearSlice(u.texts)
	u.scrollCtrls = shrinkOrClearSlice(u.scrollCtrls)
	u.ovPendingScroll = shrinkOrClearSlice(u.ovPendingScroll)
}

func recordMapUndo[K comparable](log *[]mapUndoEntry[K], m map[K]NodeID, k K) {
	if m == nil {
		return
	}
	prev, ok := m[k]
	*log = append(*log, mapUndoEntry[K]{key: k, prev: prev, existed: ok})
}

func undoSetMapEntry[K comparable](log *[]mapUndoEntry[K], m map[K]NodeID, k K, id NodeID) {
	if m == nil {
		return
	}
	recordMapUndo(log, m, k)
	m[k] = id
}

func undoDeleteMapEntry[K comparable](log *[]mapUndoEntry[K], m map[K]NodeID, k K) {
	if m == nil {
		return
	}
	if prev, ok := m[k]; ok {
		*log = append(*log, mapUndoEntry[K]{key: k, prev: prev, existed: true})
		delete(m, k)
	}
}

func undoDeleteMapEntryIfMatch[K comparable](log *[]mapUndoEntry[K], m map[K]NodeID, k K, id NodeID) {
	if m == nil {
		return
	}
	if prev, ok := m[k]; ok && prev == id {
		*log = append(*log, mapUndoEntry[K]{key: k, prev: prev, existed: true})
		delete(m, k)
	}
}

func (u *domainHandleUndoLog) recordGlobalKeyBeforeWrite(t *treeStore, sgk scopedGlobalKey) {
	if u == nil || t == nil {
		return
	}
	recordMapUndo(&u.gks, t.globalKeys, sgk)
}

func (u *domainHandleUndoLog) undoSetFrameGK(gk GlobalKey, id NodeID) {
	if u == nil || !gk.Valid() {
		return
	}
	undoSetMapEntry(&u.frameGKs, u.dm.frameGKs, gk, id)
}

func (u *domainHandleUndoLog) undoDeleteFrameGK(gk GlobalKey) {
	if u == nil || !gk.Valid() {
		return
	}
	undoDeleteMapEntry(&u.frameGKs, u.dm.frameGKs, gk)
}

func (u *domainHandleUndoLog) recordRefBeforeWrite(m map[*Ref]NodeID, k *Ref) {
	if u == nil || k == nil {
		return
	}
	recordMapUndo(&u.refs, m, k)
}

func (u *domainHandleUndoLog) undoSetRef(k *Ref, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoSetMapEntry(&u.refs, u.dm.frameRefs, k, id)
	u.undoSetOvPendingRef(k, id)
}

func (u *domainHandleUndoLog) undoDeleteRef(k *Ref) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntry(&u.refs, u.dm.frameRefs, k)
	undoDeleteMapEntry(&u.ovPendingRefs, u.dm.ovPendingRefs, k)
}

func (u *domainHandleUndoLog) undoSetOvPendingRef(k *Ref, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoSetMapEntry(&u.ovPendingRefs, u.dm.ovPendingRefs, k, id)
}

func (u *domainHandleUndoLog) undoDeleteOvPendingRefIfMatch(k *Ref, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntryIfMatch(&u.ovPendingRefs, u.dm.ovPendingRefs, k, id)
}

func (u *domainHandleUndoLog) recordOverflowBeforeWrite(m map[*OverflowState]NodeID, k *OverflowState) {
	if u == nil || k == nil {
		return
	}
	recordMapUndo(&u.overflows, m, k)
}

func (u *domainHandleUndoLog) undoSetOverflow(k *OverflowState, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoSetMapEntry(&u.overflows, u.dm.frameOverflow, k, id)
}

func (u *domainHandleUndoLog) undoDeleteOverflow(k *OverflowState) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntry(&u.overflows, u.dm.frameOverflow, k)
}

func (u *domainHandleUndoLog) recordTextBeforeWrite(m map[*TextFieldState]NodeID, k *TextFieldState) {
	if u == nil || k == nil {
		return
	}
	recordMapUndo(&u.texts, m, k)
}

func (u *domainHandleUndoLog) undoSetText(k *TextFieldState, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoSetMapEntry(&u.texts, u.dm.frameText, k, id)
}

func (u *domainHandleUndoLog) undoDeleteText(k *TextFieldState) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntry(&u.texts, u.dm.frameText, k)
}

func (u *domainHandleUndoLog) recordScrollCtrlBeforeWrite(m map[*ScrollController]NodeID, k *ScrollController) {
	if u == nil || k == nil {
		return
	}
	recordMapUndo(&u.scrollCtrls, m, k)
}

func (u *domainHandleUndoLog) undoSetScrollCtrl(k *ScrollController, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoSetMapEntry(&u.scrollCtrls, u.dm.frameScroll, k, id)
	u.undoSetOvPendingScrollCtrl(k, id)
}

func (u *domainHandleUndoLog) undoDeleteScrollCtrl(k *ScrollController) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntry(&u.scrollCtrls, u.dm.frameScroll, k)
	undoDeleteMapEntry(&u.ovPendingScroll, u.dm.ovPendingScroll, k)
}

func (u *domainHandleUndoLog) undoSetOvPendingScrollCtrl(k *ScrollController, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoSetMapEntry(&u.ovPendingScroll, u.dm.ovPendingScroll, k, id)
}

func (u *domainHandleUndoLog) undoDeleteOvPendingScrollCtrlIfMatch(k *ScrollController, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntryIfMatch(&u.ovPendingScroll, u.dm.ovPendingScroll, k, id)
}

func (u *domainHandleUndoLog) replay(t *treeStore) {
	if u == nil {
		return
	}
	if t != nil {
		for _, e := range slices.Backward(u.gks) {
			restoreNodeIDMap(t.globalKeys, e.key, e.prev, e.existed)
		}
	}
	for _, e := range slices.Backward(u.frameGKs) {
		restoreNodeIDMap(u.dm.frameGKs, e.key, e.prev, e.existed)
	}
	for _, e := range slices.Backward(u.refs) {
		restoreNodeIDMap(u.dm.frameRefs, e.key, e.prev, e.existed)
	}
	for _, e := range slices.Backward(u.ovPendingRefs) {
		restoreNodeIDMap(u.dm.ovPendingRefs, e.key, e.prev, e.existed)
	}
	for _, e := range slices.Backward(u.overflows) {
		restoreNodeIDMap(u.dm.frameOverflow, e.key, e.prev, e.existed)
	}
	for _, e := range slices.Backward(u.texts) {
		restoreNodeIDMap(u.dm.frameText, e.key, e.prev, e.existed)
	}
	for _, e := range slices.Backward(u.scrollCtrls) {
		restoreNodeIDMap(u.dm.frameScroll, e.key, e.prev, e.existed)
	}
	for _, e := range slices.Backward(u.ovPendingScroll) {
		restoreNodeIDMap(u.dm.ovPendingScroll, e.key, e.prev, e.existed)
	}
}

func restoreNodeIDMap[K comparable](m map[K]NodeID, k K, prev NodeID, existed bool) {
	if m == nil {
		return
	}
	if existed {
		m[k] = prev
		return
	}
	delete(m, k)
}

func sweepDeadMapEntry[K comparable](t *treeStore, m map[K]NodeID, k K) {
	if m == nil {
		return
	}
	curID, ok := m[k]
	if !ok || !curID.Valid() {
		return
	}
	owner := t.arena.resolve(curID)
	if owner == nil || owner.flags&flagDead != 0 {
		delete(m, k)
	}
}

func sweepDeadUndoOwners(t *treeStore, u *domainHandleUndoLog) {
	if t == nil || u == nil {
		return
	}
	for i := range u.gks {
		sweepDeadMapEntry(t, t.globalKeys, u.gks[i].key)
	}
	for i := range u.frameGKs {
		sweepDeadMapEntry(t, u.dm.frameGKs, u.frameGKs[i].key)
	}
	for i := range u.refs {
		sweepDeadMapEntry(t, u.dm.frameRefs, u.refs[i].key)
	}
	for i := range u.ovPendingRefs {
		sweepDeadMapEntry(t, u.dm.ovPendingRefs, u.ovPendingRefs[i].key)
	}
	for i := range u.overflows {
		sweepDeadMapEntry(t, u.dm.frameOverflow, u.overflows[i].key)
	}
	for i := range u.texts {
		sweepDeadMapEntry(t, u.dm.frameText, u.texts[i].key)
	}
	for i := range u.scrollCtrls {
		sweepDeadMapEntry(t, u.dm.frameScroll, u.scrollCtrls[i].key)
	}
	for i := range u.ovPendingScroll {
		sweepDeadMapEntry(t, u.dm.ovPendingScroll, u.ovPendingScroll[i].key)
	}
}

type postLayoutScratch struct {
	cmdProjMap           map[NodeID]*virtualProjectedMetrics
	cmdProjBuf           []virtualProjectedMetrics
	cmdSkippedNodes      map[NodeID]struct{}
	cmdAppliedNodes      map[NodeID]struct{}
	workContainers       []*RenderNode
	auditOnlyContainers  []*RenderNode
	pendingNextLevel     []*RenderNode
	retryLevelContainers []*RenderNode
	levelPlans           []virtualContainerPlan
	levelTxs             []virtualContainerTx
	handleUndo           domainHandleUndoLog
	levelSeenGlobalKeys  map[GlobalKey]NodeID
	barrierExcludeIDs    map[NodeID]struct{}
	barrierSeenGKs       map[GlobalKey]NodeID
	barrierSeenRefs      map[*Ref]NodeID
	barrierSeenOverflow  map[*OverflowState]NodeID
	barrierSeenText      map[*TextFieldState]NodeID
	barrierSeenScroll    map[*ScrollController]NodeID
	pendingDiagErrors    []pendingPostLayoutDiag
	targetIndices        []int
	scratchKeyIdx        map[string]int
	oldKeyPos            map[string]int
	mainGKs              map[GlobalKey]NodeID
	mainRefs             map[*Ref]NodeID
	mainOverflowStates   map[*OverflowState]NodeID
	mainTextStates       map[*TextFieldState]NodeID
	mainScrollCtrls      map[*ScrollController]NodeID
	domainHandlesReady   bool
	domainHandles        domainHandleMaps
	unwindDirtyIDs       []NodeID
	roVRC                verifyReadContext
	roAttached           bool
}

func shrinkOrClearSlice[T any](s []T) []T {
	if len(s) > 0 {
		clear(s)
	}
	if cap(s) > postLayoutScratchRetainCap {
		return nil
	}
	return s[:0]
}

func shrinkOrClearMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	if len(m) > postLayoutScratchRetainCap {
		return nil
	}
	clear(m)
	return m
}

func (sc *postLayoutScratch) clearCmdProjExtents() {
	for i := range sc.cmdProjBuf {
		sc.cmdProjBuf[i].releaseOwnedExtents()
	}
	sc.cmdProjBuf = shrinkOrClearSlice(sc.cmdProjBuf)
	sc.cmdProjMap = shrinkOrClearMap(sc.cmdProjMap)
	sc.cmdSkippedNodes = shrinkOrClearMap(sc.cmdSkippedNodes)
}

func (sc *postLayoutScratch) clearLevelPlans() {
	for i := range sc.levelPlans {
		sc.levelPlans[i].proj.releaseOwnedExtents()
	}
	sc.levelPlans = shrinkOrClearSlice(sc.levelPlans)
	sc.levelTxs = shrinkOrClearSlice(sc.levelTxs)
}

func (sc *postLayoutScratch) resetDomain() {
	sc.clearCmdProjExtents()
	sc.clearLevelPlans()
	sc.cmdAppliedNodes = shrinkOrClearMap(sc.cmdAppliedNodes)
	sc.workContainers = shrinkOrClearSlice(sc.workContainers)
	sc.auditOnlyContainers = shrinkOrClearSlice(sc.auditOnlyContainers)
	sc.pendingNextLevel = shrinkOrClearSlice(sc.pendingNextLevel)
	sc.retryLevelContainers = shrinkOrClearSlice(sc.retryLevelContainers)
	sc.handleUndo.clear()
	sc.levelSeenGlobalKeys = shrinkOrClearMap(sc.levelSeenGlobalKeys)
	sc.barrierExcludeIDs = shrinkOrClearMap(sc.barrierExcludeIDs)
	sc.barrierSeenGKs = shrinkOrClearMap(sc.barrierSeenGKs)
	sc.barrierSeenRefs = shrinkOrClearMap(sc.barrierSeenRefs)
	sc.barrierSeenOverflow = shrinkOrClearMap(sc.barrierSeenOverflow)
	sc.barrierSeenText = shrinkOrClearMap(sc.barrierSeenText)
	sc.barrierSeenScroll = shrinkOrClearMap(sc.barrierSeenScroll)
	sc.pendingDiagErrors = shrinkOrClearSlice(sc.pendingDiagErrors)
	sc.targetIndices = shrinkOrClearSlice(sc.targetIndices)
	sc.scratchKeyIdx = shrinkOrClearMap(sc.scratchKeyIdx)
	sc.oldKeyPos = shrinkOrClearMap(sc.oldKeyPos)
	sc.mainGKs = shrinkOrClearMap(sc.mainGKs)
	sc.mainRefs = shrinkOrClearMap(sc.mainRefs)
	sc.mainOverflowStates = shrinkOrClearMap(sc.mainOverflowStates)
	sc.mainTextStates = shrinkOrClearMap(sc.mainTextStates)
	sc.mainScrollCtrls = shrinkOrClearMap(sc.mainScrollCtrls)
	sc.domainHandlesReady = false
	sc.domainHandles = domainHandleMaps{}
	sc.unwindDirtyIDs = shrinkOrClearSlice(sc.unwindDirtyIDs)
}

func (p *framePipeline) unwindVirtualScrollDirty() {
	if p == nil || p.tree == nil {
		return
	}
	sc := &p.postLayoutScratch
	for _, id := range sc.unwindDirtyIDs {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 && n.kind == kindVirtualScroll {
			p.tree.markDirty(n, dirtyPostLayout)
		}
	}
	sc.resetDomain()
}

func (p *framePipeline) commitPostLayoutPrevBoundsAfterOracle(st *presentRestartState) {
	if p == nil || p.tree == nil || st == nil {
		return
	}
	for i := range st.postLayoutPlacedLen {
		if n := p.tree.arena.resolve(st.postLayoutPlacedBuf[i]); n != nil && n.flags&flagDead == 0 {
			commitPrevBounds(n)
		}
	}
	for _, id := range st.postLayoutPlacedExtra {
		if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			commitPrevBounds(n)
		}
	}
}

func (p *framePipeline) currentFocusedNodeID() NodeID {
	if p == nil {
		return 0
	}
	if p.verifyOnly {
		if p.tree != nil {
			return p.tree.verifyFocusedID
		}
		return 0
	}
	if p.win == nil {
		return 0
	}
	return p.win.focus.nodeID
}

func (p *framePipeline) postLayoutScopeRoot(domainOverlayID NodeID) *RenderNode {
	if domainOverlayID.Valid() {
		return p.tree.arena.resolve(domainOverlayID)
	}
	return p.tree.rootNode()
}

func (p *framePipeline) runPostLayoutPhaseForDomain(st *presentRestartState, s *overlayScratch, domainOverlayID NodeID) (needMainRestart bool) {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.virtualScrollCount == 0 {
		_ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil, nil, nil)
		return false
	}
	scopeRoot := p.postLayoutScopeRoot(domainOverlayID)
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 {
		_ = p.processScrollCommandsForDomain(st, s, domainOverlayID, nil, nil, nil)
		return false
	}
	requireFullHandleAudit := s != nil || (domainOverlayID == 0 && (st.mainRecovered || st.phase1Ran))
	hasCmds := st != nil && st.scrollBatch.hasUnconsumed()
	if !requireFullHandleAudit && !hasCmds && scopeRoot.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
		return false
	}

	sc := &p.postLayoutScratch
	defer sc.resetDomain()
	scale := normalizeScale(p.tree.presentedScale)

	for range maxTightBoxRoundsPerFrame {
		cmdProgressed := p.runPostLayoutStepACommands(st, s, domainOverlayID, scale)
		stepProgressed, restart := p.runPostLayoutStepBLevels(st, s, scopeRoot, domainOverlayID, scale, requireFullHandleAudit)
		if restart {
			return true
		}
		clearPostLayoutSubDirty(scopeRoot, domainOverlayID != 0)
		requireFullHandleAudit = false
		if !(cmdProgressed || stepProgressed) || st == nil || !st.scrollBatch.hasUnconsumed() {
			return false
		}
	}
	p.reportPostLayoutRoundsExceeded(scopeRoot, domainOverlayID != 0)
	return false
}

func (p *framePipeline) reportPostLayoutRoundsExceeded(scopeRoot *RenderNode, isOverlay bool) {
	clearAllPostLayoutDirtyInScope(scopeRoot, isOverlay)
	p.reportOverlayError(errPostLayoutRoundsExceeded)
}

func isStoppedLayerNode(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isOverlayHost()
}

func clearAllPostLayoutDirtyInScope(n *RenderNode, isOverlayRoot bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if !isOverlayRoot {
		n.dirty &^= dirtyPostLayout | subDirtyPostLayout
	}
	children := n.children
	if isOverlayRoot {
		children = overlayContentChildren(n)
	}
	for _, ch := range children {
		if isStoppedLayerNode(ch) {
			continue
		}
		clearAllPostLayoutDirtyInScope(ch, false)
	}
}

func clearPostLayoutSubDirty(n *RenderNode, isOverlayRoot bool) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	children := n.children
	if isOverlayRoot {
		children = overlayContentChildren(n)
	}
	anyDirty := false
	for _, ch := range children {
		if isStoppedLayerNode(ch) {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
			continue
		}
		if clearPostLayoutSubDirty(ch, false) {
			anyDirty = true
		}
	}
	if !isOverlayRoot && !anyDirty {
		n.dirty &^= subDirtyPostLayout
	}
	return !isOverlayRoot && (anyDirty || n.dirty&dirtyPostLayout != 0)
}

func (p *framePipeline) runPostLayoutStepACommands(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
) bool {
	p.postLayoutScratch.clearCmdProjExtents()
	p.postLayoutScratch.cmdAppliedNodes = shrinkOrClearMap(p.postLayoutScratch.cmdAppliedNodes)
	if st == nil || !st.scrollBatch.hasUnconsumed() {
		return false
	}
	p.preprojectScrollCommandContainers(st, s, domainOverlayID, scale)
	if p.postLayoutScratch.cmdAppliedNodes == nil && len(p.postLayoutScratch.cmdProjMap) > 0 {
		p.postLayoutScratch.cmdAppliedNodes = make(map[NodeID]struct{}, len(p.postLayoutScratch.cmdProjMap))
	}
	progressed := p.processScrollCommandsForDomain(st, s, domainOverlayID, p.postLayoutScratch.cmdProjMap, p.postLayoutScratch.cmdSkippedNodes, p.postLayoutScratch.cmdAppliedNodes)
	p.postLayoutScratch.clearCmdProjExtents()
	return progressed
}

func (p *framePipeline) preprojectScrollCommandContainers(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
) {
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret {
			continue
		}
		domNode, domID, found := p.resolveScrollCmdDomainNode(st, s, cmd)
		if !found || domID != domainOverlayID || domNode == nil {
			continue
		}
		if !isIntoViewCmdKind(cmd.kind) {
			if domNode.kind == kindVirtualScroll {
				p.projectVirtualScrollMetricsForCmd(domNode, scale)
			}
			continue
		}
		for cur := domNode.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
			if cur.kind == kindVirtualScroll {
				p.projectVirtualScrollMetricsForCmd(cur, scale)
			}
		}
	}
}

func (p *framePipeline) projectVirtualScrollMetricsForCmd(n *RenderNode, scale float32) {
	sc := &p.postLayoutScratch
	if sc.cmdProjMap != nil {
		if _, ok := sc.cmdProjMap[n.id]; ok {
			return
		}
	}
	if sc.cmdSkippedNodes != nil {
		if _, skipped := sc.cmdSkippedNodes[n.id]; skipped {
			return
		}
	}
	var proj virtualProjectedMetrics
	var caught any
	func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		p.projectVirtualScrollMetrics(n, scale, false, &proj)
	}()
	if caught != nil {
		proj.releaseOwnedExtents()
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		if sc.cmdSkippedNodes == nil {
			sc.cmdSkippedNodes = make(map[NodeID]struct{}, 4)
		}
		sc.cmdSkippedNodes[n.id] = struct{}{}
		return
	}
	sc.cmdProjBuf = append(sc.cmdProjBuf, proj)
	if sc.cmdProjMap == nil {
		sc.cmdProjMap = make(map[NodeID]*virtualProjectedMetrics, 4)
	}
	// Re-point map values after append in case backing array grew.
	for idx := range sc.cmdProjBuf {
		entry := &sc.cmdProjBuf[idx]
		if entry.ownsProjectedExtents {
			entry.extentsPtr = &entry.projectedExtents
		}
		sc.cmdProjMap[entry.node.id] = entry
	}
}

func virtualScrollNeedsWork(n *RenderNode, cmdApplied map[NodeID]struct{}) bool {
	if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
		return false
	}
	if n.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
		return true
	}
	vc := n.virtualCold()
	if vc == nil || !vc.hasPlacedWindow || vc.specDirty || vc.pendingInhMask != 0 {
		return true
	}
	if cmdApplied != nil {
		if _, ok := cmdApplied[n.id]; ok {
			return true
		}
	}
	return false
}

func collectTopLevelVirtualScrolls(
	scopeRoot *RenderNode,
	isOverlayRoot bool,
	requireAudit bool,
	cmdApplied map[NodeID]struct{},
	work *[]*RenderNode,
	audit *[]*RenderNode,
) {
	if isOverlayRoot {
		for _, ch := range overlayContentChildren(scopeRoot) {
			collectVirtualScrollsDFS(ch, requireAudit, cmdApplied, work, audit)
		}
		return
	}
	collectVirtualScrollsDFS(scopeRoot, requireAudit, cmdApplied, work, audit)
}

func collectVirtualScrollsDFS(
	n *RenderNode,
	requireAudit bool,
	cmdApplied map[NodeID]struct{},
	work *[]*RenderNode,
	audit *[]*RenderNode,
) {
	if isStoppedLayerNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		if virtualScrollNeedsWork(n, cmdApplied) {
			*work = append(*work, n)
		} else if requireAudit {
			*audit = append(*audit, n)
		}
		return
	}
	for _, ch := range n.children {
		collectVirtualScrollsDFS(ch, requireAudit, cmdApplied, work, audit)
	}
}

func (p *framePipeline) runPostLayoutStepBLevels(
	st *presentRestartState,
	s *overlayScratch,
	scopeRoot *RenderNode,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
) (stepProgressed bool, needMainRestart bool) {
	sc := &p.postLayoutScratch
	sc.workContainers = sc.workContainers[:0]
	sc.auditOnlyContainers = sc.auditOnlyContainers[:0]
	sc.pendingNextLevel = sc.pendingNextLevel[:0]
	sc.retryLevelContainers = sc.retryLevelContainers[:0]
	collectTopLevelVirtualScrolls(scopeRoot, domainOverlayID != 0, requireFullHandleAudit, sc.cmdAppliedNodes, &sc.workContainers, &sc.auditOnlyContainers)

	depth := 0
	passContainers := 0
	for len(sc.workContainers) > 0 || len(sc.auditOnlyContainers) > 0 {
		if depth >= maxVirtualScrollNestDepth {
			if requireFullHandleAudit && p.auditAndCommitTruncatedContainers(st, s, domainOverlayID, sc.workContainers, sc.auditOnlyContainers) {
				return false, true
			}
			p.handleDepthBudgetExceeded(sc.workContainers)
			break
		}
		batch, overflow := splitWorkContainersByBudget(sc.workContainers, passContainers)
		passContainers += len(batch)
		progressed, stop, restart := p.executeVirtualScrollLevel(st, s, domainOverlayID, scale, requireFullHandleAudit, batch, overflow, sc.auditOnlyContainers)
		if restart {
			return false, true
		}
		if progressed {
			stepProgressed = true
		}
		if stop {
			break
		}
		if len(overflow) > 0 {
			for _, retryHost := range sc.retryLevelContainers {
				p.tree.markDirty(retryHost, dirtyPostLayout)
			}
			for _, nextHost := range sc.pendingNextLevel {
				p.tree.markDirty(nextHost, dirtyPostLayout)
			}
			if requireFullHandleAudit && p.auditAndCommitTruncatedContainers(st, s, domainOverlayID, batch, sc.pendingNextLevel) {
				return false, true
			}
			break
		}
		if len(sc.retryLevelContainers) > 0 {
			sc.workContainers = append(sc.workContainers[:0], sc.retryLevelContainers...)
			sc.retryLevelContainers = sc.retryLevelContainers[:0]
			sc.auditOnlyContainers = sc.auditOnlyContainers[:0]
			continue
		}
		sc.workContainers = sc.workContainers[:0]
		sc.auditOnlyContainers = sc.auditOnlyContainers[:0]
		classifyNextLevelContainers(sc.pendingNextLevel, requireFullHandleAudit, sc.cmdAppliedNodes, &sc.workContainers, &sc.auditOnlyContainers)
		sc.pendingNextLevel = sc.pendingNextLevel[:0]
		depth++
	}
	return stepProgressed, false
}

func splitWorkContainersByBudget(work []*RenderNode, used int) (batch, overflow []*RenderNode) {
	avail := max(0, maxVirtualScrollContainersPerPass-used)
	if len(work) <= avail {
		return work, nil
	}
	return work[:avail], work[avail:]
}

func classifyNextLevelContainers(
	pending []*RenderNode,
	requireAudit bool,
	cmdApplied map[NodeID]struct{},
	work *[]*RenderNode,
	audit *[]*RenderNode,
) {
	for _, n := range pending {
		if n == nil || n.flags&flagDead != 0 || n.kind != kindVirtualScroll {
			continue
		}
		if virtualScrollNeedsWork(n, cmdApplied) {
			*work = append(*work, n)
		} else if requireAudit {
			*audit = append(*audit, n)
		}
	}
}

func (p *framePipeline) handleDepthBudgetExceeded(work []*RenderNode) {
	for _, n := range work {
		if vc := n.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		n.dirty &^= dirtyPostLayout | subDirtyPostLayout
	}
	p.flushPendingPostLayoutDiagnostics()
}

func (p *framePipeline) executeVirtualScrollLevel(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
	batch []*RenderNode,
	overflow []*RenderNode,
	auditOnly []*RenderNode,
) (progressed bool, stop bool, needMainRestart bool) {
	sc := &p.postLayoutScratch
	sc.clearLevelPlans()
	sc.levelPlans = growSliceZero(sc.levelPlans, len(batch))

	failingHost, caught := p.runVirtualScrollLevelPhaseA(st, s, domainOverlayID, scale, requireFullHandleAudit, batch, overflow, auditOnly)
	if caught != nil {
		rollbackVirtualScrollStage1(sc.levelPlans)
		sc.clearLevelPlans()
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		p.recoverPostLayoutPanic(failingHost, caught, s, st)
		return false, true, true
	}

	nonShortCount := countNonShortCircuitPlans(sc.levelPlans)
	if nonShortCount == 0 && !requireFullHandleAudit && len(auditOnly) == 0 && len(overflow) == 0 {
		for i := range sc.levelPlans {
			vsNode := sc.levelPlans[i].node
			vsNode.dirty &^= dirtyPostLayout
			if vsNode.dirty&subDirtyPostLayout != 0 {
				enqueueNestedVirtualScrollsFromMounted(p.tree, vsNode, &sc.pendingNextLevel)
			}
		}
		sc.clearLevelPlans()
		return false, false, false
	}

	if nonShortCount > 0 && st != nil && st.frameStage2Count+nonShortCount > maxVirtualScrollTotalStage2PerFrame {
		if p.handleStage2BudgetExceeded(st, s, domainOverlayID, requireFullHandleAudit, sc.levelPlans, batch, overflow, auditOnly) {
			sc.clearLevelPlans()
			return false, true, true
		}
		sc.clearLevelPlans()
		return false, true, false
	}
	if st != nil {
		st.frameStage2Count += nonShortCount
	}

	sc.levelTxs = growSliceZero(sc.levelTxs, len(sc.levelPlans))
	dm := sc.domainHandles
	sc.handleUndo.begin(dm)
	p.applyPhaseBHandleBarrier(dm)

	failingIdx, failingHost, phaseBCaught := p.runVirtualScrollLevelPhaseB(st, dm, requireFullHandleAudit, sc.levelPlans, sc.levelTxs)
	if phaseBCaught != nil {
		p.rollbackVirtualScrollLevelTx(st, s, dm, sc.levelPlans, sc.levelTxs, failingIdx, failingHost, phaseBCaught)
		sc.clearLevelPlans()
		return false, true, true
	}

	progressed = p.finalizeVirtualScrollLevel(st, s, dm, domainOverlayID, sc.levelPlans, sc.levelTxs, overflow)
	sc.handleUndo.clear()
	sc.clearLevelPlans()
	p.flushPendingPostLayoutDiagnostics()
	return progressed, false, false
}

func growSliceZero[T any](s []T, n int) []T {
	if n == 0 {
		return s[:0]
	}
	if cap(s) >= n {
		out := s[:n]
		clear(out)
		return out
	}
	return make([]T, n)
}

func countNonShortCircuitPlans(plans []virtualContainerPlan) int {
	count := 0
	for i := range plans {
		if !plans[i].shortCircuit {
			count++
		}
	}
	return count
}

func (p *framePipeline) handleStage2BudgetExceeded(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	requireFullHandleAudit bool,
	plans []virtualContainerPlan,
	batch []*RenderNode,
	overflow []*RenderNode,
	auditOnly []*RenderNode,
) (needMainRestart bool) {
	sc := &p.postLayoutScratch
	rollbackVirtualScrollStage1(plans)
	if requireFullHandleAudit {
		if p.auditAndCommitTruncatedContainers(st, s, domainOverlayID, auditOnly, batch, overflow, sc.pendingNextLevel) {
			return true
		}
	}
	for i := range plans {
		if plans[i].shortCircuit {
			plans[i].node.dirty &^= dirtyPostLayout
			continue
		}
		vc := plans[i].vc
		if vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		// Preserve dirtyPostLayout and ancestor subDirtyPostLayout for next-frame convergence.
		p.tree.markDirty(plans[i].node, dirtyPostLayout)
	}
	for _, ovHost := range overflow {
		if vc := ovHost.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		p.tree.markDirty(ovHost, dirtyPostLayout)
	}
	for _, nextHost := range sc.pendingNextLevel {
		p.tree.markDirty(nextHost, dirtyPostLayout)
	}
	p.flushPendingPostLayoutDiagnostics()
	return false
}

func (p *framePipeline) auditAndCommitTruncatedContainers(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	hostGroups ...[]*RenderNode,
) (needMainRestart bool) {
	sc := &p.postLayoutScratch
	p.ensureDomainHandles(st, s, domainOverlayID, true)
	if sc.barrierExcludeIDs != nil {
		clear(sc.barrierExcludeIDs)
	}
	p.ensureBarrierSeenMaps()
	dm := sc.domainHandles
	maps.Copy(sc.levelSeenGlobalKeys, dm.frameGKs)

	var failingHost *RenderNode
	var caught any
	func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		for _, hosts := range hostGroups {
			for _, host := range hosts {
				if host == nil || host.flags&flagDead != 0 {
					continue
				}
				failingHost = host
				p.auditContainerMountedRowsReadOnly(host, true, &failingHost)
			}
		}
	}()
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		p.recoverPostLayoutPanic(failingHost, caught, s, st)
		return true
	}
	commitBarrierSeenDeterministic(dm, sc)
	return false
}

func commitBarrierSeenDeterministic(dm domainHandleMaps, sc *postLayoutScratch) {
	maps.Copy(dm.frameGKs, sc.barrierSeenGKs)
	for r, id := range sc.barrierSeenRefs {
		dm.frameRefs[r] = id
		if dm.ovPendingRefs != nil {
			dm.ovPendingRefs[r] = id
		}
	}
	maps.Copy(dm.frameOverflow, sc.barrierSeenOverflow)
	maps.Copy(dm.frameText, sc.barrierSeenText)
	for c, id := range sc.barrierSeenScroll {
		dm.frameScroll[c] = id
		if dm.ovPendingScroll != nil {
			dm.ovPendingScroll[c] = id
		}
	}
}

// --- Barrier Phase A (100% pure read-only, zero writes to live tree or authoritative tables) ---

func (p *framePipeline) acquirePhaseAROVRC() *verifyReadContext {
	if p.oracle != nil && p.oracle.vrc != nil {
		return p.oracle.vrc
	}
	sc := &p.postLayoutScratch
	if !sc.roAttached {
		sc.roVRC = verifyReadContext{app: p.tree.app, now: p.now}
		sc.roVRC.attachUnboundGuard(p.tree.app)
		sc.roAttached = true
	}
	return &sc.roVRC
}

func (p *framePipeline) releasePhaseAROVRC() {
	sc := &p.postLayoutScratch
	if sc.roAttached {
		sc.roVRC.releaseUnboundGuard()
		sc.roVRC = verifyReadContext{}
		sc.roAttached = false
	}
}

func (p *framePipeline) runVirtualScrollLevelPhaseA(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	scale float32,
	requireFullHandleAudit bool,
	batch []*RenderNode,
	overflow []*RenderNode,
	auditOnly []*RenderNode,
) (failingHost *RenderNode, caught any) {
	sc := &p.postLayoutScratch
	defer func() {
		p.releasePhaseAROVRC()
		if r := recover(); r != nil {
			caught = r
		}
	}()

	for i, n := range batch {
		failingHost = n
		p.planVirtualScrollContainer(n, scale, &sc.levelPlans[i])
	}
	p.releasePhaseAROVRC()

	if !requireFullHandleAudit && len(auditOnly) == 0 && len(overflow) == 0 && countNonShortCircuitPlans(sc.levelPlans) == 0 {
		return nil, nil
	}

	p.ensureDomainHandles(st, s, domainOverlayID, requireFullHandleAudit)
	p.buildBarrierExcludeIDs(sc.levelPlans)
	p.auditPhaseAHandles(domainOverlayID, requireFullHandleAudit, auditOnly, overflow, sc.levelPlans, &failingHost)

	domainBaseCx := p.buildPostLayoutBaseCx()
	for i := range sc.levelPlans {
		plan := &sc.levelPlans[i]
		if plan.shortCircuit || plan.emptyOrInvalid {
			continue
		}
		failingHost = plan.node
		p.planVirtualScrollStage1(domainBaseCx, plan)
	}
	return nil, nil
}

func (p *framePipeline) buildPostLayoutBaseCx() *Cx {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	return baseCx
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
	out.isHoriz = sc.canScrollX && !sc.canScrollY
	out.rtlHoriz = out.isHoriz && out.placed.layoutDir == LayoutDirectionRightToLeft
	if out.isHoriz {
		out.vpMain = out.placed.viewport.Width
		out.originMain = out.placed.origin.X
	} else {
		out.vpMain = out.placed.viewport.Height
		out.originMain = out.placed.origin.Y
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

	totalMain64 := totalExtent64(vc, out.extentsPtr) + float64(out.placed.padMainStart) + float64(out.placed.padMainEnd)
	contentMain := clampFiniteFloat32(max(float64(out.vpMain), totalMain64))
	maxLogical64 := max(0.0, totalMain64-float64(out.vpMain))
	maxMain32 := clampFiniteFloat32(maxLogical64)
	if out.isHoriz {
		out.contentSize = Size{Width: contentMain, Height: out.placed.viewport.Height}
		if out.rtlHoriz {
			out.min = Point{X: -maxMain32}
			out.max = Point{}
		} else {
			out.min = Point{}
			out.max = Point{X: maxMain32}
		}
	} else {
		out.contentSize = Size{Width: out.placed.viewport.Width, Height: contentMain}
		out.min = Point{}
		out.max = Point{Y: maxMain32}
	}
	out.maxLogical = float64(maxMain32)

	projOffset := sc.offset
	if !skipStickToBottom && sc.stickToBottom && sc.canScrollY {
		wasAtBottom := !sc.hasPrevMax || projOffset.Y >= sc.prevMaxY-1
		if wasAtBottom && (!sc.hasPrevMax || out.max.Y > sc.prevMaxY) {
			projOffset.Y = out.max.Y
		}
	}
	projOffset = clampScrollPoint(projOffset, out.min, out.max)
	if !sc.canScrollX {
		projOffset.X = 0
	}
	if !sc.canScrollY {
		projOffset.Y = 0
	}
	out.projOffset = projOffset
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
	logicalOff := logicalScrollOffset(proj.projOffset, plan.sc.canScrollX, plan.sc.canScrollY, proj.rtlHoriz)
	sc.targetIndices = sc.targetIndices[:0]
	winRes := computeVirtualWindow(
		vc,
		proj.extentsPtr,
		logicalOff,
		proj.maxLogical,
		proj.vpMain,
		proj.placed.padMainStart,
		proj.placed.padMainEnd,
		proj.originMain,
		proj.rtlHoriz,
		vc.overscan,
		vc.pinnedTargetIdx,
		sc.targetIndices,
	)
	if winRes.indices != nil {
		sc.targetIndices = winRes.indices
	}
	plan.win = winRes
	if winRes.truncated {
		proj.nextDiagSig.rowBudgetExceeded = true
	}

	pinFocusIdx := p.resolvePinnedFocusIndex(n, vc, proj, &winRes)
	plan.pinnedFocusIdx = pinFocusIdx

	if !winRes.hasWindow && !winRes.hasPinnedTarget && pinFocusIdx < 0 {
		plan.emptyOrInvalid = true
		plan.shortCircuit = canShortCircuitEmptyValidVirtualScroll(n, vc, plan.sc, proj, winRes.nextPinnedTarget)
		if !plan.shortCircuit && len(vc.mountedRows) > 0 {
			plan.leavingRows = append([]virtualRowEntry(nil), vc.mountedRows...)
		}
		return
	}

	if p.tryShortCircuitMountedWindow(n, vc, plan.sc, proj, &winRes, pinFocusIdx) {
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
	return sc.viewport == proj.placed.viewport &&
		sc.contentSize == proj.contentSize &&
		sc.min == proj.min &&
		sc.max == proj.max &&
		sc.offset == proj.projOffset &&
		sc.hasPrevMax == proj.hasPrevMax &&
		sc.prevMaxY == proj.prevMaxY &&
		n.contentSize == proj.contentSize
}

func (p *framePipeline) resolvePinnedFocusIndex(
	vsNode *RenderNode,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	winRes *virtualWindowResult,
) int {
	if !vc.pinFocused || len(vc.mountedRows) == 0 {
		return -1
	}
	focID := p.currentFocusedNodeID()
	if !focID.Valid() {
		return -1
	}
	focNode := p.tree.arena.resolve(focID)
	if focNode == nil || focNode.flags&flagDead != 0 {
		return -1
	}
	var rowNode *RenderNode
	for cur := focNode; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.parentPtr == vsNode {
			rowNode = cur
			break
		}
	}
	if rowNode == nil {
		return -1
	}
	pos := -1
	for i := range vc.mountedRows {
		if vc.mountedRows[i].nodeID == rowNode.id {
			pos = i
			break
		}
	}
	if pos < 0 {
		return -1
	}
	entry := vc.mountedRows[pos]
	if entry.index < 0 || entry.index >= vc.itemCount {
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
	if entry.rowKind != vRowKey {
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
	for i := range vc.mountedRows {
		entry := vc.mountedRows[i]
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
	sameIndices := !vc.specDirty && !proj.needIndexRebuild && !vc.diagSig.duplicateItemKey && mountedRowsMatchExactIndices(vc.mountedRows, indices)

	items := make([]virtualRowPlanItem, len(indices))
	matchedOld := make([]bool, len(vc.mountedRows))
	forceRebuildAll := vc.specDirty || !vc.hasPlacedWindow || vc.placed.viewport != proj.placed.viewport || vc.placed.scale != proj.placed.scale

	p.assignRowKeysAndMatchOld(vc, proj, indices, sameIndices, items, matchedOld)

	for i := range items {
		item := &items[i]
		item.extent = canonicalExtent(vc, proj.extentsPtr, item.index)
		item.pos = itemOffset64(vc, proj.extentsPtr, item.index)
		computeVirtualRowBox(proj, item)
		p.classifyVirtualRowAction(item, forceRebuildAll)
	}
	plan.items = items
	for oldPos, entry := range vc.mountedRows {
		if !matchedOld[oldPos] {
			plan.leavingRows = append(plan.leavingRows, entry)
		}
	}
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
	p.assignRowKeysFull(sc, vc, proj, indices, items, matchedOld)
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
			items[i] = virtualRowPlanItem{index: idx, rowKind: vRowTempIdx, oldPos: -1}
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

func (p *framePipeline) assignRowKeysFull(
	sc *postLayoutScratch,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	indices []int,
	items []virtualRowPlanItem,
	matchedOld []bool,
) {
	for i, idx := range indices {
		key := vc.itemKey(idx)
		if _, dup := sc.scratchKeyIdx[key]; dup {
			proj.nextDiagSig.duplicateItemKey = true
			item := virtualRowPlanItem{index: idx, rowKind: vRowTempIdx, oldPos: -1}
			if oldPos := vc.findMountedRowByIndex(idx); oldPos >= 0 && !matchedOld[oldPos] && vc.mountedRows[oldPos].rowKind == vRowTempIdx {
				item.oldPos = oldPos
				item.oldNode = p.tree.arena.resolve(vc.mountedRows[oldPos].nodeID)
				item.oldSub = vc.mountedRows[oldPos].rowSub
				matchedOld[oldPos] = true
			}
			items[i] = item
			continue
		}
		sc.scratchKeyIdx[key] = i
		item := virtualRowPlanItem{index: idx, rowKind: vRowKey, rowKey: key, oldPos: -1}
		if len(vc.mountedRows) > 0 {
			if oldPos, ok := sc.oldKeyPos[key]; ok && !matchedOld[oldPos] {
				item.oldPos = oldPos
				item.oldNode = p.tree.arena.resolve(vc.mountedRows[oldPos].nodeID)
				item.oldSub = vc.mountedRows[oldPos].rowSub
				matchedOld[oldPos] = true
			}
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
	if p.nodeSubscriberNeedsRunReadOnly(item.oldSub) {
		item.action = vBuildRebuild
		return
	}
	if item.oldSub.state == computedCheck {
		item.clearCheckOnlyInPhaseB = true
	}
	if item.oldNode.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
		if p.subtreeNeedsVirtualRowReconcileReadOnly(item.oldNode) {
			item.action = vBuildReconcileExisting
			item.clearCheckOnlyInPhaseB = false
			return
		}
		item.clearCheckOnlyInPhaseB = true
	}
	item.action = vBuildReuse
}

func (p *framePipeline) nodeSubscriberNeedsRunReadOnly(s *nodeSubscriber) bool {
	if s == nil || s.state == computedDirty {
		return true
	}
	if s.state == computedClean {
		return false
	}
	vrc := p.acquirePhaseAROVRC()
	for _, rec := range s.deps {
		if rec.dep.depPeekVersionReadOnly(vrc) != rec.version {
			return true
		}
	}
	return false
}

func (p *framePipeline) subtreeNeedsVirtualRowReconcileReadOnly(n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 || n.isDeferredReconcileHost() {
		return false
	}
	if n.kind == kindErrorBoundary || n.dirty&dirtyReconcile != 0 {
		return true
	}
	if n.cold != nil && n.cold.buildSub != nil && p.nodeSubscriberNeedsRunReadOnly(n.cold.buildSub) {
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

func (p *framePipeline) ensureDomainHandles(
	st *presentRestartState,
	s *overlayScratch,
	domainOverlayID NodeID,
	requireFullHandleAudit bool,
) {
	sc := &p.postLayoutScratch
	if sc.domainHandlesReady {
		return
	}
	if s != nil {
		sc.domainHandles = domainHandleMaps{
			frameGKs:        s.frameGKs,
			frameRefs:       s.frameRefs,
			frameOverflow:   s.frameOverflowStates,
			frameText:       s.seenTextStates,
			frameScroll:     s.frameScrollControllers,
			ovPendingRefs:   s.ovPendingRefs,
			ovPendingScroll: s.ovPendingScrollControllers,
		}
		sc.domainHandlesReady = true
		return
	}
	if sc.mainGKs == nil {
		sc.mainGKs = make(map[GlobalKey]NodeID, 8)
	}
	if sc.mainRefs == nil {
		sc.mainRefs = make(map[*Ref]NodeID, 8)
	}
	if sc.mainOverflowStates == nil {
		sc.mainOverflowStates = make(map[*OverflowState]NodeID, 4)
	}
	if sc.mainTextStates == nil {
		sc.mainTextStates = make(map[*TextFieldState]NodeID, 4)
	}
	if sc.mainScrollCtrls == nil {
		sc.mainScrollCtrls = make(map[*ScrollController]NodeID, 4)
	}
	if st != nil {
		for gk := range st.tombstoneGKs {
			sc.mainGKs[gk] = 0
		}
	}
	dm := domainHandleMaps{
		frameGKs:      sc.mainGKs,
		frameRefs:     sc.mainRefs,
		frameOverflow: sc.mainOverflowStates,
		frameText:     sc.mainTextStates,
		frameScroll:   sc.mainScrollCtrls,
	}
	scanMainNonDeferredShell(p.tree.rootNode(), dm)
	if !requireFullHandleAudit {
		p.importLiveSameDomainHandles(domainOverlayID, dm)
	}
	sc.domainHandles = dm
	sc.domainHandlesReady = true
}

func scanMainNonDeferredShell(n *RenderNode, dm domainHandleMaps) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if gk := n.globalKey(); gk.Valid() {
		dm.frameGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		dm.frameRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		dm.frameOverflow[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		dm.frameText[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		dm.frameScroll[c] = n.id
	}
	if n.isDeferredReconcileHost() {
		return
	}
	for _, ch := range n.children {
		scanMainNonDeferredShell(ch, dm)
	}
}

func (p *framePipeline) importLiveSameDomainHandles(domainOverlayID NodeID, dm domainHandleMaps) {
	t := p.tree
	for r, id := range t.refs {
		if n := t.arena.resolve(id); isLiveInDomain(n, domainOverlayID) {
			dm.frameRefs[r] = id
		}
	}
	for os, id := range t.overflowStates {
		if n := t.arena.resolve(id); isLiveInDomain(n, domainOverlayID) {
			dm.frameOverflow[os] = id
		}
	}
	for ts, entry := range t.textFieldHosts {
		if n := t.arena.resolve(entry.nodeID); isLiveInDomain(n, domainOverlayID) {
			dm.frameText[ts] = entry.nodeID
		}
	}
	for c, id := range t.scrollControllers {
		if n := t.arena.resolve(id); isLiveInDomain(n, domainOverlayID) {
			dm.frameScroll[c] = id
		}
	}
}

func isLiveInDomain(n *RenderNode, domainOverlayID NodeID) bool {
	return n != nil &&
		n.flags&flagDead == 0 &&
		!nodeInInactiveOverlay(n.parentPtr) &&
		nodeDomainOverlayID(n) == domainOverlayID
}

func (p *framePipeline) buildBarrierExcludeIDs(plans []virtualContainerPlan) {
	sc := &p.postLayoutScratch
	if sc.barrierExcludeIDs == nil {
		sc.barrierExcludeIDs = make(map[NodeID]struct{}, 16)
	} else {
		clear(sc.barrierExcludeIDs)
	}
	for i := range plans {
		plan := &plans[i]
		if plan.shortCircuit {
			continue
		}
		for _, entry := range plan.leavingRows {
			collectSubtreeIDsPenetratingVirtual(p.tree.arena.resolve(entry.nodeID), sc.barrierExcludeIDs)
		}
		for j := range plan.items {
			item := &plan.items[j]
			if item.action == vBuildRebuild || item.action == vBuildReconcileExisting {
				collectSubtreeIDsPenetratingVirtual(item.oldNode, sc.barrierExcludeIDs)
			}
		}
	}
}

func collectSubtreeIDsPenetratingVirtual(n *RenderNode, dst map[NodeID]struct{}) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	dst[n.id] = struct{}{}
	if n.isOverlayHost() {
		return
	}
	for _, ch := range n.children {
		collectSubtreeIDsPenetratingVirtual(ch, dst)
	}
}

func (p *framePipeline) ensureBarrierSeenMaps() {
	sc := &p.postLayoutScratch
	if sc.levelSeenGlobalKeys == nil {
		sc.levelSeenGlobalKeys = make(map[GlobalKey]NodeID, 8)
	} else {
		clear(sc.levelSeenGlobalKeys)
	}
	if sc.barrierSeenGKs == nil {
		sc.barrierSeenGKs = make(map[GlobalKey]NodeID, 8)
	} else {
		clear(sc.barrierSeenGKs)
	}
	if sc.barrierSeenRefs == nil {
		sc.barrierSeenRefs = make(map[*Ref]NodeID, 8)
	} else {
		clear(sc.barrierSeenRefs)
	}
	if sc.barrierSeenOverflow == nil {
		sc.barrierSeenOverflow = make(map[*OverflowState]NodeID, 4)
	} else {
		clear(sc.barrierSeenOverflow)
	}
	if sc.barrierSeenText == nil {
		sc.barrierSeenText = make(map[*TextFieldState]NodeID, 4)
	} else {
		clear(sc.barrierSeenText)
	}
	if sc.barrierSeenScroll == nil {
		sc.barrierSeenScroll = make(map[*ScrollController]NodeID, 4)
	} else {
		clear(sc.barrierSeenScroll)
	}
}

func (p *framePipeline) auditPhaseAHandles(
	domainOverlayID NodeID,
	requireFullHandleAudit bool,
	auditOnly []*RenderNode,
	overflow []*RenderNode,
	plans []virtualContainerPlan,
	failingHost **RenderNode,
) {
	sc := &p.postLayoutScratch
	dm := sc.domainHandles
	p.ensureBarrierSeenMaps()

	for gk, id := range dm.frameGKs {
		if id.Valid() {
			if _, excl := sc.barrierExcludeIDs[id]; excl {
				continue
			}
		}
		sc.levelSeenGlobalKeys[gk] = id
	}

	for _, host := range auditOnly {
		*failingHost = host
		p.auditContainerMountedRowsReadOnly(host, true, failingHost)
	}
	if requireFullHandleAudit {
		for _, host := range overflow {
			*failingHost = host
			p.auditContainerMountedRowsReadOnly(host, true, failingHost)
		}
	}
	for i := range plans {
		plan := &plans[i]
		*failingHost = plan.node
		if plan.shortCircuit {
			if requireFullHandleAudit {
				p.auditContainerMountedRowsReadOnly(plan.node, false, failingHost)
			}
			continue
		}
		for j := range plan.items {
			item := &plan.items[j]
			if item.action == vBuildReuse {
				p.auditSubtreeHandlesReadOnly(item.oldNode, false, failingHost)
			}
		}
	}

	// Import any remaining live same-domain global keys (e.g. unvisited clean containers)
	// so cross-sibling GlobalKey collisions are caught identically to the Oracle.
	for sgk, ownerID := range p.tree.globalKeys {
		if _, excl := sc.barrierExcludeIDs[ownerID]; excl {
			continue
		}
		owner := p.tree.arena.resolve(ownerID)
		if !isLiveInDomain(owner, domainOverlayID) {
			continue
		}
		if prev, dup := sc.levelSeenGlobalKeys[sgk.key]; dup && prev != ownerID {
			if host := enclosingVirtualScrollInDomain(owner); host != nil {
				*failingHost = host
			}
			panic(errDuplicateGlobalKey)
		}
		sc.levelSeenGlobalKeys[sgk.key] = ownerID
	}
}

func (p *framePipeline) auditContainerMountedRowsReadOnly(host *RenderNode, penetrateNestedVirtual bool, failingHost **RenderNode) {
	vc := host.virtualCold()
	if vc == nil {
		return
	}
	for i := range vc.mountedRows {
		rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
		p.auditSubtreeHandlesReadOnly(rowNode, penetrateNestedVirtual, failingHost)
	}
}

func (p *framePipeline) auditSubtreeHandlesReadOnly(n *RenderNode, penetrateNestedVirtual bool, failingHost **RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	p.checkSingleNodeHandlesReadOnly(n)
	if n.isOverlayHost() {
		return
	}
	if n.kind == kindVirtualScroll {
		if !penetrateNestedVirtual {
			return
		}
		var prevHost *RenderNode
		if failingHost != nil {
			prevHost = *failingHost
			*failingHost = n
		}
		for _, ch := range n.children {
			p.auditSubtreeHandlesReadOnly(ch, penetrateNestedVirtual, failingHost)
		}
		if failingHost != nil {
			*failingHost = prevHost
		}
		return
	}
	for _, ch := range n.children {
		p.auditSubtreeHandlesReadOnly(ch, penetrateNestedVirtual, failingHost)
	}
}

func (p *framePipeline) checkSingleNodeHandlesReadOnly(n *RenderNode) {
	sc := &p.postLayoutScratch
	dm := sc.domainHandles
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := sc.levelSeenGlobalKeys[gk]; dup && prev != n.id {
			panic(errDuplicateGlobalKey)
		}
		sc.levelSeenGlobalKeys[gk] = n.id
		sc.barrierSeenGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		checkHandleNotConflicting(r, n.id, dm.frameRefs, sc.barrierSeenRefs, sc.barrierExcludeIDs, errDuplicateRef)
		if p.tree.refOwnerConflict(r) {
			panic(errDuplicateRef)
		}
		sc.barrierSeenRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, p.tree.app, "OverflowRow")
		checkHandleNotConflicting(os, n.id, dm.frameOverflow, sc.barrierSeenOverflow, sc.barrierExcludeIDs, errDuplicateOverflowState)
		if p.tree.overflowStateOwnerConflict(os) {
			panic(errDuplicateOverflowState)
		}
		sc.barrierSeenOverflow[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		checkHandleNotConflicting(ts, n.id, dm.frameText, sc.barrierSeenText, sc.barrierExcludeIDs, errDupTextFieldState)
		if p.tree.textFieldStateOwnerConflict(ts) {
			panic(errDupTextFieldState)
		}
		sc.barrierSeenText[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		checkHandleNotConflicting(c, n.id, dm.frameScroll, sc.barrierSeenScroll, sc.barrierExcludeIDs, errDuplicateScrollController)
		if p.tree.scrollControllerOwnerConflict(c) {
			panic(errDuplicateScrollController)
		}
		sc.barrierSeenScroll[c] = n.id
	}
}

func checkHandleNotConflicting[K comparable](
	k K,
	id NodeID,
	domainMap map[K]NodeID,
	barrierMap map[K]NodeID,
	exclude map[NodeID]struct{},
	dupErr error,
) {
	if prev, dup := barrierMap[k]; dup && prev != id {
		panic(dupErr)
	}
	if prev, dup := domainMap[k]; dup && prev != id {
		if _, excl := exclude[prev]; !excl {
			panic(dupErr)
		}
	}
}

func (p *framePipeline) planVirtualScrollStage1(domainBaseCx *Cx, plan *virtualContainerPlan) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	baseCx := t.buildNodeCx(vsNode, domainBaseCx)
	runBuild := func() {
		for i := range plan.items {
			item := &plan.items[i]
			if item.action != vBuildRebuild && item.action != vBuildNew {
				continue
			}
			newSub := peekVirtualRowSub(t, vsNode.id, vc, &plan.poolPopped)
			el := invokeVirtualBuildItem(t.app, baseCx, vc, &plan.proj, newSub, item.index)
			resolved, hasContent, err := unwrapSingleSlot(el)
			if err != nil {
				newSub.abortRecord()
				panic(err)
			}
			if !hasContent {
				resolved = Div()
			}
			item.newSub = newSub
			item.builtEl = resolved
			item.stillMoving = newSub.nextReads.stillMoving
		}
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withPhase(phaseBuild, runBuild)
	} else {
		runBuild()
	}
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
) Element {
	tok := &ctxLiveness{}
	tok.live.Store(true)
	defer tok.live.Store(false)
	rowCx := *baseCx
	rowCx.scope = nil
	rowCx.readTarget = sub.beginRecord()
	rowCx.liveness = tok
	vcCtx := &VirtualScrollContext{
		app:          app,
		cx:           &rowCx,
		vc:           vc,
		extents:      proj.extentsPtr,
		viewport:     proj.placed.viewport,
		scale:        proj.placed.scale,
		scrollOffset: proj.projOffset,
		liveness:     tok,
	}
	return vc.buildItem(vcCtx, index)
}

func rollbackVirtualScrollStage1(plans []virtualContainerPlan) {
	for i := range plans {
		plans[i].proj.releaseOwnedExtents()
		for j := range plans[i].items {
			if sub := plans[i].items[j].newSub; sub != nil {
				sub.abortRecord()
				plans[i].items[j].newSub = nil
			}
		}
	}
}

// --- Barrier Phase B (whole-level transaction: Stage 2 + Gate A + Gate B + zero-panic Finalize) ---

func (p *framePipeline) applyPhaseBHandleBarrier(dm domainHandleMaps) {
	sc := &p.postLayoutScratch
	u := &sc.handleUndo
	for id := range sc.barrierExcludeIDs {
		n := p.tree.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if gk := n.globalKey(); gk.Valid() && dm.frameGKs[gk] == id {
			u.undoDeleteFrameGK(gk)
		}
		if r := nodeRef(n); r != nil && dm.frameRefs[r] == id {
			u.undoDeleteRef(r)
		}
		if os := nodeOverflowState(n); os != nil && dm.frameOverflow[os] == id {
			u.undoDeleteOverflow(os)
		}
		if ts := nodeTextFieldState(n); ts != nil && dm.frameText[ts] == id {
			u.undoDeleteText(ts)
		}
		if c := nodeScrollController(n); c != nil && dm.frameScroll[c] == id {
			u.undoDeleteScrollCtrl(c)
		}
	}
	for gk, id := range sc.barrierSeenGKs {
		u.undoSetFrameGK(gk, id)
	}
	for r, id := range sc.barrierSeenRefs {
		u.undoSetRef(r, id)
	}
	for os, id := range sc.barrierSeenOverflow {
		u.undoSetOverflow(os, id)
	}
	for ts, id := range sc.barrierSeenText {
		u.undoSetText(ts, id)
	}
	for c, id := range sc.barrierSeenScroll {
		u.undoSetScrollCtrl(c, id)
	}
}

func (p *framePipeline) runVirtualScrollLevelPhaseB(
	st *presentRestartState,
	dm domainHandleMaps,
	requireFullHandleAudit bool,
	plans []virtualContainerPlan,
	txs []virtualContainerTx,
) (failingIdx int, failingHost *RenderNode, caught any) {
	sc := &p.postLayoutScratch
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	domainBaseCx := p.buildPostLayoutBaseCx()
	for i := range plans {
		plan := &plans[i]
		failingIdx = i
		failingHost = plan.node
		if plan.shortCircuit {
			if requireFullHandleAudit && plan.vc != nil {
				for j := range plan.vc.mountedRows {
					rowNode := p.tree.arena.resolve(plan.vc.mountedRows[j].nodeID)
					p.registerSurvivingNestedVirtualScrollsInSubtree(dm, rowNode, true, &failingHost)
				}
			}
			continue
		}
		tx := &txs[i]
		tx.started = true
		if !plan.emptyOrInvalid {
			p.runVirtualScrollStage2Container(st, dm, domainBaseCx, plan, tx)
			p.reconcileSurvivingNestedHandlesInTx(dm, plan, tx, &failingHost)
		}
	}
	failingHost = nil
	p.verifyAndClearCheckOnlyReusedInTx(plans, &sc.retryLevelContainers, &failingIdx)
	return -1, nil, nil
}

func (p *framePipeline) runVirtualScrollStage2Container(
	st *presentRestartState,
	dm domainHandleMaps,
	domainBaseCx *Cx,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	sc := &p.postLayoutScratch

	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}

	localSt := newPhase1State(t)
	localSt.baseCx = domainBaseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = func(fn func(error), err error) {
			if fn != nil {
				tx.pendingOnError = append(tx.pendingOnError, pendingBoundaryError{fn: fn, err: err})
			}
		}
	}
	localSt.seenGlobalKeys = sc.levelSeenGlobalKeys
	localSt.seenRefs = dm.frameRefs
	localSt.seenOverflowStates = dm.frameOverflow
	localSt.seenTextStates = dm.frameText
	localSt.seenScrollControllers = dm.frameScroll
	localSt.gkUndo = &sc.handleUndo
	localSt.gkExcludeIDs = sc.barrierExcludeIDs
	tx.emittedGlobalKeys = make(map[GlobalKey]struct{}, 4)
	localSt.emittedGlobalKeys = tx.emittedGlobalKeys
	tx.localSt = localSt
	tx.nextRows = make([]virtualRowEntry, 0, len(plan.items))

	parentCx := t.buildNodeCx(vsNode, domainBaseCx)
	reconcileCx := *parentCx
	reconcileCx.readTarget = nil
	styleCtx := virtualScrollInheritedCtx(vc, t)
	inhMask := vc.pendingInhMask

	var parentPath string
	if localSt.oracle != nil {
		parentPath = canonicalPathOfNode(vsNode)
	}

	prevScale := p.layoutScale
	p.layoutScale = plan.proj.placed.scale
	defer func() {
		p.layoutScale = prevScale
	}()

	for i := range plan.items {
		item := &plan.items[i]
		rowNode, activeSub := p.reconcileVirtualRowInTx(localSt, vsNode, &reconcileCx, parentPath, item, tx)
		tx.nextRows = append(tx.nextRows, virtualRowEntry{
			index:   item.index,
			rowKind: item.rowKind,
			rowKey:  item.rowKey,
			nodeID:  rowNode.id,
			rowSub:  activeSub,
		})
		p.styleLayoutPlaceVirtualRowInTx(st, vc, &plan.proj, item, rowNode, styleCtx, inhMask, tx)
	}
}

func (p *framePipeline) reconcileVirtualRowInTx(
	localSt *phase1State,
	vsNode *RenderNode,
	reconcileCx *Cx,
	parentPath string,
	item *virtualRowPlanItem,
	tx *virtualContainerTx,
) (*RenderNode, *nodeSubscriber) {
	t := p.tree
	if item.action == vBuildReuse {
		return item.oldNode, item.oldSub
	}
	tx.contentChanged = true
	if item.action == vBuildReconcileExisting {
		rowNode := item.oldNode
		var rowPath string
		if localSt.oracle != nil {
			rowPath = canonicalPathOfNode(rowNode)
		}
		runRec := func() {
			t.reconcileExistingNode(localSt, rowNode, reconcileCx, rowPath)
		}
		if t.app != nil && !t.app.isVerifyReadOnly() {
			t.app.withPhase(phaseBuild, runRec)
		} else {
			runRec()
		}
		return rowNode, item.oldSub
	}

	tx.acquiredRowSubs = append(tx.acquiredRowSubs, item.newSub)
	var candBuf [1]*RenderNode
	var usedBuf [1]bool
	rc := reconcileContext{
		cx:             reconcileCx,
		parent:         vsNode,
		slotIndex:      0,
		flowPath:       virtualRowFlowPath(item.rowKind, item.index, item.rowKey),
		virtualRowKind: item.rowKind,
		virtualRowIdx:  item.index,
		virtualRowKey:  item.rowKey,
		parentPath:     parentPath,
	}
	if item.action == vBuildRebuild && item.oldNode != nil {
		candBuf[0] = item.oldNode
		rc.candidates = candBuf[:]
		rc.used = usedBuf[:]
	}
	var rowNode *RenderNode
	runRec := func() {
		rowNode = t.reconcileSingleRoot(localSt, item.builtEl, rc)
		if rowNode == nil {
			rowNode = t.reconcileSingleRoot(localSt, Div(), rc)
		}
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withPhase(phaseBuild, runRec)
	} else {
		runRec()
	}
	if item.action == vBuildRebuild && item.oldNode != nil && !usedBuf[0] {
		localSt.queueSubtreeDetach(item.oldNode)
	}
	return rowNode, item.newSub
}

func (p *framePipeline) styleLayoutPlaceVirtualRowInTx(
	st *presentRestartState,
	vc *virtualScrollCold,
	proj *virtualProjectedMetrics,
	item *virtualRowPlanItem,
	rowNode *RenderNode,
	styleCtx inheritedStyleCtx,
	inhMask inheritedDirtyMask,
	tx *virtualContainerTx,
) {
	needStyle := item.action != vBuildReuse ||
		inhMask != 0 ||
		rowNode.dirty&(dirtyStyle|subDirtyStyle) != 0 ||
		rowNode.inhDirtyMask() != 0
	if needStyle {
		p.resolveStyleNode(rowNode, styleCtx, inhMask, false)
		tx.contentChanged = true
	}

	visRoot := firstVisualRowNode(rowNode)
	placedChanged := !vc.hasPlacedWindow ||
		vc.placed.scale != proj.placed.scale ||
		vc.placed.layoutDir != proj.placed.layoutDir ||
		vc.placed.rowCross != proj.placed.rowCross
	originChanged := !vc.hasPlacedWindow ||
		vc.placed.origin != proj.placed.origin ||
		vc.placed.padMainStart != proj.placed.padMainStart
	needLayout := item.action != vBuildReuse ||
		needStyle ||
		placedChanged ||
		originChanged ||
		rowNode.dirty&(dirtyLayout|subDirtyLayout) != 0 ||
		(visRoot != nil && visRoot.flags&flagStyleHidden == 0 && (visRoot.layoutID == invalidLayoutID ||
			visRoot.bounds.Width != item.rowW ||
			visRoot.bounds.Height != item.rowH ||
			rowNode.bounds.X != item.rowX ||
			rowNode.bounds.Y != item.rowY ||
			p.tree.layout.HasPendingInSubtree(visRoot.layoutID)))
	if needLayout {
		rowLID := p.syncLayoutTreeWithTightBox(rowNode, item.rowW, item.rowH)
		if rowLID != invalidLayoutID {
			avail := layout.Size[layout.AvailableSpace]{
				Width:  layout.Definite(item.rowW),
				Height: layout.Definite(item.rowH),
			}
			opts := layout.Options{
				RoundingScale:  proj.placed.scale,
				RoundingOrigin: layout.Point[float32]{X: item.rowX, Y: item.rowY},
			}
			if err := p.tree.layout.Compute(rowLID, avail, opts); err != nil {
				panic(err)
			}
		}
		tx.contentChanged = true
	}

	needPlace := needLayout || originChanged || rowNode.bounds.X != item.rowX || rowNode.bounds.Y != item.rowY
	if needPlace {
		p.placeNode(rowNode, item.rowX, item.rowY, proj.placed.scale, false)
		st.recordPostLayoutPlaced(rowNode.id)
		tx.placedAnyRow = true
		tx.contentChanged = true
	}
}

func firstVisualRowNode(n *RenderNode) *RenderNode {
	cur := n
	for cur != nil && cur.isTransparentHost() {
		if len(cur.children) == 0 {
			return nil
		}
		cur = cur.children[0]
	}
	return cur
}

func virtualScrollInheritedCtx(vc *virtualScrollCold, t *treeStore) inheritedStyleCtx {
	if vc != nil && vc.hasInheritedCtx {
		return vc.inheritedCtx
	}
	return baseInheritedStyleCtx(t.app.Theme(), t.effectiveLayoutDir())
}

// Gate A: immediately after container C_i finishes Stage 2, re-register handles
// of all surviving nested VirtualScroll mounted rows inside C_i within handleUndo
// so any subsequent sibling C_{i+1} colliding with C_i's nested live rows fails
// deterministically on C_{i+1} (accurate DFS ErrorBoundary attribution).
func (p *framePipeline) reconcileSurvivingNestedHandlesInTx(
	dm domainHandleMaps,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	failingHost **RenderNode,
) {
	for i := range plan.items {
		item := &plan.items[i]
		if item.action == vBuildNew {
			continue
		}
		if i >= len(tx.nextRows) {
			continue
		}
		rowNode := p.tree.arena.resolve(tx.nextRows[i].nodeID)
		if rowNode == nil || rowNode.flags&flagDead != 0 {
			continue
		}
		p.registerSurvivingNestedVirtualScrollsInSubtree(dm, rowNode, item.action == vBuildReuse, failingHost)
	}
}

func (p *framePipeline) registerSurvivingNestedVirtualScrollsInSubtree(
	dm domainHandleMaps,
	n *RenderNode,
	onlyCleanNested bool,
	failingHost **RenderNode,
) {
	if isStoppedLayerNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		if onlyCleanNested && virtualScrollNeedsWork(n, p.postLayoutScratch.cmdAppliedNodes) {
			return
		}
		vc := n.virtualCold()
		if vc == nil {
			return
		}
		var prevHost *RenderNode
		if failingHost != nil {
			prevHost = *failingHost
			*failingHost = n
		}
		for i := range vc.mountedRows {
			rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
			p.registerNestedLiveRowHandlesInTx(dm, rowNode, failingHost)
		}
		if failingHost != nil {
			*failingHost = prevHost
		}
		return
	}
	for _, ch := range n.children {
		p.registerSurvivingNestedVirtualScrollsInSubtree(dm, ch, onlyCleanNested, failingHost)
	}
}

func (p *framePipeline) registerNestedLiveRowHandlesInTx(dm domainHandleMaps, n *RenderNode, failingHost **RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	sc := &p.postLayoutScratch
	u := &sc.handleUndo
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := sc.levelSeenGlobalKeys[gk]; dup && prev != n.id {
			panic(errDuplicateGlobalKey)
		}
		sc.levelSeenGlobalKeys[gk] = n.id
		u.undoSetFrameGK(gk, n.id)
	}
	if r := nodeRef(n); r != nil {
		if prev, dup := dm.frameRefs[r]; dup && prev != n.id {
			panic(errDuplicateRef)
		}
		if p.tree.refOwnerConflict(r) {
			panic(errDuplicateRef)
		}
		u.undoSetRef(r, n.id)
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, p.tree.app, "OverflowRow")
		if prev, dup := dm.frameOverflow[os]; dup && prev != n.id {
			panic(errDuplicateOverflowState)
		}
		if p.tree.overflowStateOwnerConflict(os) {
			panic(errDuplicateOverflowState)
		}
		u.undoSetOverflow(os, n.id)
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prev, dup := dm.frameText[ts]; dup && prev != n.id {
			panic(errDupTextFieldState)
		}
		if p.tree.textFieldStateOwnerConflict(ts) {
			panic(errDupTextFieldState)
		}
		u.undoSetText(ts, n.id)
	}
	if c := nodeScrollController(n); c != nil {
		if prev, dup := dm.frameScroll[c]; dup && prev != n.id {
			panic(errDuplicateScrollController)
		}
		if p.tree.scrollControllerOwnerConflict(c) {
			panic(errDuplicateScrollController)
		}
		u.undoSetScrollCtrl(c, n.id)
	}
	if n.isOverlayHost() {
		return
	}
	if n.kind == kindVirtualScroll {
		var prevHost *RenderNode
		if failingHost != nil {
			prevHost = *failingHost
			*failingHost = n
		}
		for _, ch := range n.children {
			p.registerNestedLiveRowHandlesInTx(dm, ch, failingHost)
		}
		if failingHost != nil {
			*failingHost = prevHost
		}
		return
	}
	for _, ch := range n.children {
		p.registerNestedLiveRowHandlesInTx(dm, ch, failingHost)
	}
}

// Gate B: re-verify check-only vBuildReuse rows inside the rollback-protected
// Stage 2 transaction so any panic rolls back the whole level and any stale
// dependency schedules the container in retryLevelContainers.
func (p *framePipeline) verifyAndClearCheckOnlyReusedInTx(
	plans []virtualContainerPlan,
	retry *[]*RenderNode,
	failingIdx *int,
) {
	for i := range plans {
		plan := &plans[i]
		if plan.shortCircuit || plan.emptyOrInvalid {
			continue
		}
		*failingIdx = i
		if p.containerCheckOnlyNeedsRetry(plan) {
			plan.node.dirty |= dirtyPostLayout
			*retry = append(*retry, plan.node)
		}
	}
}

func (p *framePipeline) containerCheckOnlyNeedsRetry(plan *virtualContainerPlan) bool {
	for j := range plan.items {
		item := &plan.items[j]
		if !item.clearCheckOnlyInPhaseB {
			continue
		}
		if item.oldSub != nil && item.oldSub.needsRun(p.tree.app) {
			return true
		}
		if item.oldNode != nil && item.oldNode.flags&flagDead == 0 && item.oldNode.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			if resolveCheckOnlyDirtySubtree(p.tree, item.oldNode) {
				return true
			}
		}
	}
	return false
}

// finalizeVirtualScrollLevel performs 100% zero-user-code, zero-panic atomic commit
// for an entire level after Phase B Stage 2 + Gate A + Gate B succeed.
func (p *framePipeline) finalizeVirtualScrollLevel(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	domainOverlayID NodeID,
	plans []virtualContainerPlan,
	txs []virtualContainerTx,
	overflow []*RenderNode,
) (progressed bool) {
	sc := &p.postLayoutScratch
	for i := range plans {
		plan := &plans[i]
		vsNode := plan.node
		isRetry := slices.Contains(sc.retryLevelContainers, vsNode)
		if plan.shortCircuit {
			if !isRetry {
				vsNode.dirty &^= dirtyPostLayout
				enqueueNestedVirtualScrollsFromMounted(p.tree, vsNode, &sc.pendingNextLevel)
			}
			continue
		}
		if p.finalizeSingleVirtualScrollContainer(st, s, dm, domainOverlayID, plan, &txs[i], isRetry) {
			progressed = true
		}
	}
	for _, ovHost := range overflow {
		if vc := ovHost.virtualCold(); vc != nil {
			next := vc.diagSig
			next.nestBudgetExceeded = true
			p.queueVirtualDiagChanges(vc, next)
		}
		p.tree.markDirty(ovHost, dirtyPostLayout)
	}
	return progressed
}

func (p *framePipeline) finalizeSingleVirtualScrollContainer(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	domainOverlayID NodeID,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	isRetry bool,
) bool {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	scNode := plan.sc
	proj := &plan.proj
	trackAnim := t.canTrackAnim()

	if plan.poolPopped > 0 {
		rem := len(vc.freeRowSubs) - plan.poolPopped
		clear(vc.freeRowSubs[rem:])
		vc.freeRowSubs = vc.freeRowSubs[:rem]
	}

	// 1. Commit new row subscribers and recycle replaced old row subscribers.
	for i := range plan.items {
		item := &plan.items[i]
		if item.newSub != nil {
			item.newSub.commitRecord()
			if trackAnim {
				t.anim.setVirtualRowMoving(item.newSub, item.stillMoving)
			}
		}
		if item.action == vBuildRebuild && item.oldSub != nil && item.oldSub != item.newSub {
			recycleVirtualRowSub(t, vc, item.oldSub)
		}
	}

	// 2. Unmount leaving rows and detached nodes from Stage 2.
	unmountedAny := false
	if tx.localSt != nil {
		for i := range plan.leavingRows {
			recycleVirtualRowSub(t, vc, plan.leavingRows[i].rowSub)
			if n := t.arena.resolve(plan.leavingRows[i].nodeID); n != nil && n.flags&flagDead == 0 {
				tx.localSt.detachedRoots = append(tx.localSt.detachedRoots, n)
			}
		}
		if p.finalizeVirtualStage2LocalState(st, s, dm, tx.localSt) {
			unmountedAny = true
		}
	} else {
		unmountedAny = p.unmountLeavingVirtualRows(st, vc, plan.leavingRows)
	}
	if len(tx.pendingOnError) > 0 {
		p.lifecycle.pendingOnError = append(p.lifecycle.pendingOnError, tx.pendingOnError...)
		clear(tx.pendingOnError)
		tx.pendingOnError = nil
	}

	// 3. Hand off owned projectedExtents (or clear on empty/invalid/fixed) and update sync fields.
	p.commitVirtualScrollExtentsAndConfig(vc, proj)

	// 4. Commit scroll metrics & contentSize (unique writer for kindVirtualScroll).
	scrollChanged := p.commitVirtualScrollMetrics(vsNode, scNode, proj)

	// 5. Queue rising-edge diagnostic errors purely in memory (dispatched outside atomic commit).
	p.queueVirtualDiagChanges(vc, proj.nextDiagSig)

	// 6. Atomically project mountedRows + vsNode.children + placed snapshot.
	nextWinStart, nextWinEnd := 0, 0
	if plan.win.hasWindow && !plan.emptyOrInvalid {
		nextWinStart = plan.win.winStart
		nextWinEnd = plan.win.winEnd
	}
	nextPinTarget := -1
	nextPinFocus := -1
	if !plan.emptyOrInvalid {
		nextPinTarget = plan.win.nextPinnedTarget
		nextPinFocus = plan.pinnedFocusIdx
	}
	topoChanged := p.applyVirtualScrollWindowSnapshot(
		st,
		vsNode,
		vc,
		scNode,
		tx.nextRows,
		nextWinStart,
		nextWinEnd,
		nextPinFocus,
		nextPinTarget,
		proj.placed,
		true,
		tx.contentChanged || scrollChanged,
	)

	// 7. Clear row layout dirty bits & host dirtyPostLayout (unless retrying via Gate B).
	for i := range tx.nextRows {
		if rowNode := t.arena.resolve(tx.nextRows[i].nodeID); rowNode != nil && rowNode.flags&flagDead == 0 {
			clearOverlaySubtreeLayoutDirty(rowNode)
		}
	}
	if !isRetry {
		vsNode.dirty &^= dirtyPostLayout
		enqueueNestedVirtualScrollsFromMounted(t, vsNode, &p.postLayoutScratch.pendingNextLevel)
	}
	if unmountedAny || topoChanged || tx.contentChanged {
		st.markNeedLiveRefCommit()
		st.markNeedLiveScrollCtrlCommit()
	}
	if topoChanged || tx.contentChanged || tx.placedAnyRow {
		if st != nil {
			st.hadPostLayoutReconcile = true
			if domainOverlayID == 0 {
				st.mainPostLayoutChanged = true
			}
		}
		p.render.visualStale = true
	} else if scrollChanged {
		p.render.visualStale = true
	}
	return topoChanged || tx.contentChanged || scrollChanged
}

func recycleVirtualRowSub(t *treeStore, vc *virtualScrollCold, sub *nodeSubscriber) {
	if sub == nil {
		return
	}
	sub.clearDeps()
	if t != nil && t.canTrackAnim() {
		t.anim.clearVirtualRowSub(sub)
	}
	if vc != nil && len(vc.freeRowSubs) < maxVirtualRowSubPool {
		vc.freeRowSubs = append(vc.freeRowSubs, sub)
	}
}

func (p *framePipeline) unmountLeavingVirtualRows(
	st *presentRestartState,
	vc *virtualScrollCold,
	leaving []virtualRowEntry,
) bool {
	if len(leaving) == 0 {
		return false
	}
	var roots []*RenderNode
	for i := range leaving {
		recycleVirtualRowSub(p.tree, vc, leaving[i].rowSub)
		if n := p.tree.arena.resolve(leaving[i].nodeID); n != nil && n.flags&flagDead == 0 {
			roots = append(roots, n)
		}
	}
	if len(roots) == 0 {
		return false
	}
	st.purgeBuiltOverlaysInSubtree(roots)
	p.stageSubtreeUnmount(roots)
	return true
}

func (p *framePipeline) finalizeVirtualStage2LocalState(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	localSt *phase1State,
) bool {
	t := p.tree
	unmounted := false
	t.finalizeDetached(localSt)
	if st != nil && len(st.builtOverlays) > 0 {
		for _, u := range localSt.pendingUnmount {
			if u != nil && u.isOverlayHost() {
				delete(st.builtOverlays, u.id)
			}
		}
	}
	st.importPhase1FaultTracking(localSt)
	if len(localSt.pendingUnmount) > 0 {
		unmounted = true
	}
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, s, st)
			if dm.frameGKs != nil {
				dm.frameGKs[gk] = 0
			}
			continue
		}
		if _, active := localSt.activeNodes[id]; active && dm.frameGKs != nil {
			dm.frameGKs[gk] = id
		}
	}
	return unmounted
}

func (p *framePipeline) commitVirtualScrollExtentsAndConfig(vc *virtualScrollCold, proj *virtualProjectedMetrics) {
	if vc == nil {
		return
	}
	if proj.placed.hostHidden || proj.val.blockingErr != nil {
		proj.releaseOwnedExtents()
		if vc.extentsValid || vc.extents.len() > 0 {
			vc.extents.reset()
			vc.extentsValid = false
		}
		vc.syncedMode = virtualExtentInvalid
		vc.syncedItemCount = 0
		vc.syncedDataVersion = 0
		vc.specDirty = false
		vc.pendingInhMask = 0
		return
	}
	if proj.val.mode == virtualExtentVariable {
		if proj.ownsProjectedExtents {
			old := vc.extents
			vc.extents = proj.projectedExtents
			proj.projectedExtents = blockedExtentIndex{}
			proj.ownsProjectedExtents = false
			proj.extentsPtr = &vc.extents
			old.reset()
		}
		vc.extentsValid = true
	} else {
		proj.releaseOwnedExtents()
		if vc.extentsValid || vc.extents.len() > 0 {
			vc.extents.reset()
		}
		vc.extentsValid = false
	}
	vc.syncedMode = proj.val.mode
	vc.syncedItemCount = vc.itemCount
	vc.syncedDataVersion = vc.dataVersion
	vc.specDirty = false
	vc.pendingInhMask = 0
}

func (p *framePipeline) commitVirtualScrollMetrics(vsNode *RenderNode, sc *scrollCold, proj *virtualProjectedMetrics) bool {
	if sc == nil {
		return false
	}
	prevInfo := nodeScrollInfo(vsNode)
	prevOffset := sc.offset
	prevContent := vsNode.contentSize
	prevVP := sc.viewport
	prevMin := sc.min
	prevMax := sc.max

	if proj.placed.hostHidden || proj.val.blockingErr != nil {
		sc.viewport = Size{}
		sc.contentSize = Size{}
		sc.min = Point{}
		sc.max = Point{}
		sc.offset = Point{}
		sc.hasPrevMax = false
		sc.prevMaxY = 0
		vsNode.contentSize = Size{}
	} else {
		sc.viewport = proj.placed.viewport
		sc.contentSize = proj.contentSize
		sc.min = proj.min
		sc.max = proj.max
		sc.offset = proj.projOffset
		sc.hasPrevMax = proj.hasPrevMax
		sc.prevMaxY = proj.prevMaxY
		vsNode.contentSize = proj.contentSize
	}
	changed := sc.viewport != prevVP ||
		sc.contentSize != prevContent ||
		sc.min != prevMin ||
		sc.max != prevMax ||
		sc.offset != prevOffset
	nextInfo := nodeScrollInfo(vsNode)
	if !sc.hasPrevOffset || sc.prevOffset != sc.offset || sc.prevScale != proj.placed.scale || prevInfo != nextInfo {
		p.markScrollPrevDirty(vsNode)
	}
	if changed {
		sc.invalidateContentCache()
	}
	return changed
}

func (p *framePipeline) queueVirtualDiagChanges(vc *virtualScrollCold, next virtualDiagSig) {
	if vc == nil {
		return
	}
	prev := vc.diagSig
	vc.diagSig = next
	if p.verifyOnly {
		return
	}
	q := &p.postLayoutScratch.pendingDiagErrors
	if next.invalidCount && !prev.invalidCount {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollInvalidItemCount})
	}
	if next.variableItemCountExceeded && !prev.variableItemCountExceeded {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollVariableItemCountExceeded})
	}
	if next.invalidExtent && !prev.invalidExtent {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollInvalidExtentMode})
	}
	if next.nilBuildItem && !prev.nilBuildItem {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollNilBuildItem})
	}
	if next.invalidAxis && !prev.invalidAxis {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollInvalidAxis})
	}
	if next.rowBudgetExceeded && !prev.rowBudgetExceeded {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollRowBudgetExceeded})
	}
	if next.duplicateItemKey && !prev.duplicateItemKey {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollDuplicateItemKey})
	}
	if next.nestBudgetExceeded && !prev.nestBudgetExceeded {
		*q = append(*q, pendingPostLayoutDiag{err: errVirtualScrollNestBudgetExceeded})
	}
}

func (p *framePipeline) flushPendingPostLayoutDiagnostics() {
	q := p.postLayoutScratch.pendingDiagErrors
	if len(q) == 0 {
		return
	}
	var inline [4]pendingPostLayoutDiag
	var batch []pendingPostLayoutDiag
	if len(q) <= len(inline) {
		batch = append(inline[:0], q...)
	} else {
		batch = append([]pendingPostLayoutDiag(nil), q...)
	}
	p.postLayoutScratch.pendingDiagErrors = shrinkOrClearSlice(q)
	for i := range batch {
		p.reportOverlayError(batch[i].err)
	}
}

// applyVirtualScrollWindowSnapshot is the sole authoritative writer for
// vc.{mountedRows, windowStart, windowEnd, pinnedFocusIdx, placed, hasPlacedWindow}
// and vsNode.children during a live VirtualScroll's lifetime.
func (p *framePipeline) applyVirtualScrollWindowSnapshot(
	st *presentRestartState,
	vsNode *RenderNode,
	vc *virtualScrollCold,
	sc *scrollCold,
	nextRows []virtualRowEntry,
	winStart int,
	winEnd int,
	pinnedFocusIdx int,
	nextPinnedTarget int,
	placed virtualScrollPlacedSnapshot,
	hasPlacedWindow bool,
	contentVisualChanged bool,
) (topoChanged bool) {
	if vc.pinnedTargetIdx != nextPinnedTarget {
		if !p.verifyOnly && p.win != nil && sc != nil {
			st.recordScrollOffsetAndPinUndo(vsNode, sc.offset)
		}
		vc.pinnedTargetIdx = nextPinnedTarget
	}

	topoChanged = !mountedRowIDsEqual(vc.mountedRows, nextRows) || len(vsNode.children) != len(nextRows)
	if len(nextRows) == 0 {
		if len(vc.mountedRows) > 0 {
			clear(vc.mountedRows)
			vc.mountedRows = vc.mountedRows[:0]
		}
		if len(vsNode.children) > 0 {
			clear(vsNode.children)
			vsNode.children = vsNode.children[:0]
		}
	} else {
		if cap(vc.mountedRows) >= len(nextRows) {
			oldLen := len(vc.mountedRows)
			vc.mountedRows = vc.mountedRows[:len(nextRows)]
			copy(vc.mountedRows, nextRows)
			if oldLen > len(nextRows) {
				clear(vc.mountedRows[len(nextRows):oldLen])
			}
		} else {
			vc.mountedRows = append([]virtualRowEntry(nil), nextRows...)
		}
		if cap(vsNode.children) >= len(nextRows) {
			oldLen := len(vsNode.children)
			vsNode.children = vsNode.children[:len(nextRows)]
			if oldLen > len(nextRows) {
				clear(vsNode.children[len(nextRows):oldLen])
			}
		} else {
			vsNode.children = make([]*RenderNode, len(nextRows))
		}
		for i := range nextRows {
			ch := p.tree.arena.resolve(nextRows[i].nodeID)
			vsNode.children[i] = ch
			if ch != nil {
				ch.parentPtr = vsNode
			}
		}
	}

	vc.windowStart = winStart
	vc.windowEnd = winEnd
	vc.pinnedFocusIdx = pinnedFocusIdx
	vc.placed = placed
	vc.hasPlacedWindow = hasPlacedWindow

	if topoChanged {
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		if sc != nil {
			sc.invalidateContentCache()
		}
		p.tree.markDirty(vsNode, dirtySummary|dirtyPaint|dirtySemantics)
	} else if contentVisualChanged {
		if sc != nil {
			sc.invalidateContentCache()
		}
		p.tree.markDirty(vsNode, dirtySummary|dirtyPaint)
	}
	return topoChanged
}

func mountedRowIDsEqual(a, b []virtualRowEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].nodeID != b[i].nodeID || a[i].index != b[i].index || a[i].rowKind != b[i].rowKind || a[i].rowKey != b[i].rowKey {
			return false
		}
	}
	return true
}

func enqueueNestedVirtualScrollsFromMounted(t *treeStore, vsNode *RenderNode, dst *[]*RenderNode) {
	vc := vsNode.virtualCold()
	if vc == nil {
		return
	}
	for i := range vc.mountedRows {
		rowNode := t.arena.resolve(vc.mountedRows[i].nodeID)
		collectDirectNestedVirtualScrolls(rowNode, dst)
	}
}

func collectDirectNestedVirtualScrolls(n *RenderNode, dst *[]*RenderNode) {
	if isStoppedLayerNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		*dst = append(*dst, n)
		return
	}
	for _, ch := range n.children {
		collectDirectNestedVirtualScrolls(ch, dst)
	}
}

// --- Whole-level Stage 2 Rollback + O(|handleUndo|) Dead-Owner Sweep ---

func (p *framePipeline) rollbackVirtualScrollLevelTx(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	plans []virtualContainerPlan,
	txs []virtualContainerTx,
	failingIdx int,
	failingHost *RenderNode,
	caught any,
) {
	sc := &p.postLayoutScratch
	uncatchable := isUncatchablePanic(caught)

	nestedBoundaryRolledBack := false
	if !uncatchable && failingIdx >= 0 && failingIdx < len(plans) && txs[failingIdx].started &&
		failingHost != nil && failingHost != plans[failingIdx].node {
		err := recoveredToError(caught)
		if bn, _ := p.findEnclosingBoundary(failingHost.parentPtr, plans[failingIdx].node, err); bn != nil {
			nestedBoundaryRolledBack = true
		}
	}

	// 1. Replay domain handle undo log in reverse order.
	sc.handleUndo.replay(p.tree)

	// 2. Roll back every container whose Stage 2 started (including siblings after
	// failingIdx on Gate B panic) and abort Stage 1 builds on untouched containers.
	for i := range plans {
		if txs[i].started {
			writeTombstones := i == failingIdx && !uncatchable && !nestedBoundaryRolledBack
			p.rollbackVirtualScrollStage2Container(st, s, dm, &plans[i], &txs[i], writeTombstones)
			continue
		}
		for j := range plans[i].items {
			if sub := plans[i].items[j].newSub; sub != nil {
				sub.abortRecord()
				plans[i].items[j].newSub = nil
			}
		}
	}

	// 4. Sweep any dead owners left in authoritative/domain tables by handleUndo replay.
	sweepDeadUndoOwners(p.tree, &sc.handleUndo)
	sc.handleUndo.clear()

	// 5. Release all un-handed-off projectedExtents across the entire level.
	for i := range plans {
		plans[i].proj.releaseOwnedExtents()
	}

	// 6. Re-panic uncatchable errors after pruning dead authoritative bindings.
	if uncatchable {
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		panic(caught)
	}
	if nestedBoundaryRolledBack {
		return
	}
	if (failingHost == nil || failingHost.flags&flagDead != 0) && failingIdx >= 0 && failingIdx < len(plans) {
		failingHost = plans[failingIdx].node
	}
	p.recoverPostLayoutPanic(failingHost, caught, s, st)
}

func (p *framePipeline) rollbackVirtualScrollStage2Container(
	st *presentRestartState,
	s *overlayScratch,
	dm domainHandleMaps,
	plan *virtualContainerPlan,
	tx *virtualContainerTx,
	writeTombstones bool,
) {
	t := p.tree
	vsNode := plan.node
	vc := plan.vc
	sc := &p.postLayoutScratch

	if len(tx.pendingOnError) > 0 {
		clear(tx.pendingOnError)
		tx.pendingOnError = nil
	}
	for _, sub := range tx.acquiredRowSubs {
		if sub != nil {
			sub.abortRecord()
			sub.clearDeps()
			if t.canTrackAnim() {
				t.anim.clearVirtualRowSub(sub)
			}
		}
	}
	for i := range plan.items {
		if sub := plan.items[i].newSub; sub != nil {
			sub.abortRecord()
			plan.items[i].newSub = nil
		}
	}

	var oldRoots []*RenderNode
	if vc != nil {
		for i := range vc.mountedRows {
			if sub := vc.mountedRows[i].rowSub; sub != nil {
				sub.clearDeps()
				if t.canTrackAnim() {
					t.anim.clearVirtualRowSub(sub)
				}
			}
			if n := t.arena.resolve(vc.mountedRows[i].nodeID); n != nil && n.flags&flagDead == 0 {
				oldRoots = append(oldRoots, n)
			}
		}
	}

	localSt := tx.localSt
	st.purgeBuiltOverlaysInSubtree(oldRoots)
	if localSt != nil {
		st.purgeBuiltOverlaysInSubtree(localSt.detachedRoots)
		for _, u := range localSt.claimedOrder {
			if u != nil && u != vsNode {
				st.purgeBuiltOverlaysInSubtree([]*RenderNode{u})
			}
		}
		if len(localSt.pendingMount) > 0 {
			clear(localSt.pendingMount)
			localSt.pendingMount = localSt.pendingMount[:0]
		}
	}

	purgeSubtreeFromDomainMaps(oldRoots, dm)
	if localSt != nil {
		purgeSubtreeFromDomainMaps(localSt.detachedRoots, dm)
		purgeSubtreeFromDomainMaps(localSt.claimedOrder, dm)
	}

	if writeTombstones {
		for gk := range tx.emittedGlobalKeys {
			p.recordPostLayoutTombstone(gk, s, dm, st)
		}
		visited := make(map[NodeID]struct{}, len(oldRoots)+4)
		p.recordSubtreePostLayoutTombstones(oldRoots, vsNode.id, visited, s, dm, st)
		if localSt != nil {
			p.recordSubtreePostLayoutTombstones(localSt.detachedRoots, vsNode.id, visited, s, dm, st)
			p.recordSubtreePostLayoutTombstones(localSt.claimedOrder, vsNode.id, visited, s, dm, st)
		}
	}

	if localSt != nil {
		for _, u := range slices.Backward(localSt.claimedOrder) {
			if u != nil && u != vsNode {
				p.stageSubtreeUnmount([]*RenderNode{u})
			}
		}
		p.stageSubtreeUnmount(localSt.detachedRoots)
		if len(localSt.pendingUnmount) > 0 {
			p.stageUnmountNodes(localSt.pendingUnmount)
			localSt.pendingUnmount = localSt.pendingUnmount[:0]
		}
	}
	p.stageSubtreeUnmount(oldRoots)

	if vc != nil {
		p.applyVirtualScrollWindowSnapshot(
			st,
			vsNode,
			vc,
			plan.sc,
			nil,
			0,
			0,
			-1,
			vc.pinnedTargetIdx,
			virtualScrollPlacedSnapshot{},
			false,
			true,
		)
	} else {
		clear(vsNode.children)
		vsNode.children = vsNode.children[:0]
	}
	t.markDirty(vsNode, dirtyPostLayout)
	sc.unwindDirtyIDs = append(sc.unwindDirtyIDs, vsNode.id)
	st.markNeedLiveRefCommit()
	st.markNeedLiveScrollCtrlCommit()
}

func purgeSubtreeFromDomainMaps(roots []*RenderNode, dm domainHandleMaps) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if gk := n.globalKey(); gk.Valid() && dm.frameGKs != nil && dm.frameGKs[gk] == n.id {
			delete(dm.frameGKs, gk)
		}
		if r := nodeRef(n); r != nil {
			if dm.frameRefs != nil && dm.frameRefs[r] == n.id {
				delete(dm.frameRefs, r)
			}
			if dm.ovPendingRefs != nil && dm.ovPendingRefs[r] == n.id {
				delete(dm.ovPendingRefs, r)
			}
		}
		if os := nodeOverflowState(n); os != nil && dm.frameOverflow != nil && dm.frameOverflow[os] == n.id {
			delete(dm.frameOverflow, os)
		}
		if ts := nodeTextFieldState(n); ts != nil && dm.frameText != nil && dm.frameText[ts] == n.id {
			delete(dm.frameText, ts)
		}
		if c := nodeScrollController(n); c != nil {
			if dm.frameScroll != nil && dm.frameScroll[c] == n.id {
				delete(dm.frameScroll, c)
			}
			if dm.ovPendingScroll != nil && dm.ovPendingScroll[c] == n.id {
				delete(dm.ovPendingScroll, c)
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (p *framePipeline) recordPostLayoutTombstone(gk GlobalKey, s *overlayScratch, dm domainHandleMaps, tx *presentRestartState) {
	if !gk.Valid() {
		return
	}
	p.recordOverlayTombstone(gk, s, tx)
	if dm.frameGKs != nil {
		dm.frameGKs[gk] = 0
	}
}

func (p *framePipeline) recordSubtreePostLayoutTombstones(
	roots []*RenderNode,
	excludeID NodeID,
	visited map[NodeID]struct{},
	s *overlayScratch,
	dm domainHandleMaps,
	tx *presentRestartState,
) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		if _, seen := visited[n.id]; seen {
			return
		}
		visited[n.id] = struct{}{}
		if gk := n.globalKey(); gk.Valid() {
			p.recordPostLayoutTombstone(gk, s, dm, tx)
		}
		for _, ch := range n.children {
			if ch != nil && ch.parentPtr == n {
				walk(ch)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (p *framePipeline) recoverPostLayoutPanic(
	failingHost *RenderNode,
	caught any,
	s *overlayScratch,
	tx *presentRestartState,
) {
	var err error
	if pep, ok := caught.(phaseErrorPanic); ok {
		err = pep.err
	} else {
		err = recoveredToError(caught)
	}
	var start *RenderNode
	if failingHost != nil {
		start = failingHost.parentPtr
	}
	capCtx := faultModalCaptureCtx{scratch: s}
	if failingHost != nil && s != nil {
		capCtx.failingPrivate = overlaySubtreeHasPrivate(failingHost)
	}
	p.recoverBoundaryCascadeTx(start, err, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), s, tx, capCtx)
}

// --- Overlay Zero-Eval Fast-Path & Pending Post-Layout Helpers ---

func (p *framePipeline) canRunOverlayFastPathVirtualScroll(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	ctx *overlayRunCtx,
	st *presentRestartState,
	multiOverlay bool,
) bool {
	if !overlaySubtreeHasVirtualScroll(ovNode) {
		return true
	}
	visRoot := firstLayoutVisualChildNode(ovNode)
	needStyle := ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0
	needLayout := p.overlayNeedsLayoutAndPlace(ovNode, ov, anchor, visRoot, ctx, st, false, true) ||
		(visRoot != nil && visRoot.layoutID != invalidLayoutID && p.tree.layout.HasPendingInSubtree(visRoot.layoutID))
	if multiOverlay || needStyle || needLayout {
		return false
	}
	if ov.ovDirty&ovDirtyPostLayout == 0 {
		return true
	}
	return p.canShortCircuitOverlayVirtualScrolls(ovNode, ctx.scale)
}

func overlaySubtreeHasVirtualScroll(ovNode *RenderNode) bool {
	return slices.ContainsFunc(overlayContentChildren(ovNode), subtreeHasVirtualScrollInLayer)
}

func subtreeHasVirtualScrollInLayer(n *RenderNode) bool {
	if isStoppedLayerNode(n) {
		return false
	}
	if n.kind == kindVirtualScroll {
		return true
	}
	return slices.ContainsFunc(n.children, subtreeHasVirtualScrollInLayer)
}

func nodeSubscriberIsMaterializedClean(s *nodeSubscriber) bool {
	if s == nil || s.state != computedClean {
		return false
	}
	for _, rec := range s.deps {
		if rec.dep.depIsStale() || rec.dep.depVersion() != rec.version {
			return false
		}
	}
	return true
}

func (p *framePipeline) canShortCircuitOverlayVirtualScrolls(ovNode *RenderNode, scale float32) bool {
	normScale := normalizeScale(scale)
	for _, ch := range overlayContentChildren(ovNode) {
		if !p.canShortCircuitOverlayVirtualScrollSubtree(ch, normScale) {
			return false
		}
	}
	return true
}

func (p *framePipeline) canShortCircuitOverlayVirtualScrollSubtree(n *RenderNode, scale float32) bool {
	if isStoppedLayerNode(n) {
		return true
	}
	if n.kind == kindVirtualScroll {
		if !p.canShortCircuitSingleOverlayVirtualScroll(n, scale) {
			return false
		}
		vc := n.virtualCold()
		for i := range vc.mountedRows {
			rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
			if !p.canShortCircuitOverlayVirtualScrollSubtree(rowNode, scale) {
				return false
			}
		}
		return true
	}
	for _, ch := range n.children {
		if !p.canShortCircuitOverlayVirtualScrollSubtree(ch, scale) {
			return false
		}
	}
	return true
}

func (p *framePipeline) canShortCircuitSingleOverlayVirtualScroll(n *RenderNode, scale float32) bool {
	vc := n.virtualCold()
	sc := n.scrollCold()
	if vc == nil || sc == nil || !vc.hasPlacedWindow || vc.placed.hostHidden {
		return false
	}
	if vc.specDirty || vc.pendingInhMask != 0 {
		return false
	}
	val := validateVirtualScrollConfig(vc)
	if val.blockingErr != nil {
		return false
	}
	if val.mode == virtualExtentVariable {
		if !vc.extentsValid ||
			vc.syncedMode != virtualExtentVariable ||
			vc.syncedItemCount != vc.itemCount ||
			(vc.dataVersion != 0 && vc.syncedDataVersion != vc.dataVersion) {
			return false
		}
	}
	curPlaced := computeVirtualScrollPlacedSnapshot(n, sc, scale)
	if curPlaced.hostHidden || vc.placed != curPlaced {
		return false
	}
	var extentsPtr *blockedExtentIndex
	if val.mode == virtualExtentVariable {
		extentsPtr = &vc.extents
	}
	isHoriz := sc.canScrollX && !sc.canScrollY
	rtlHoriz := isHoriz && curPlaced.layoutDir == LayoutDirectionRightToLeft
	vpMain := curPlaced.viewport.Height
	originMain := curPlaced.origin.Y
	if isHoriz {
		vpMain = curPlaced.viewport.Width
		originMain = curPlaced.origin.X
	}
	totalMain64 := totalExtent64(vc, extentsPtr) + float64(curPlaced.padMainStart) + float64(curPlaced.padMainEnd)
	maxLogical64 := max(0.0, totalMain64-float64(vpMain))
	maxMain32 := clampFiniteFloat32(maxLogical64)
	logicalOff := logicalScrollOffset(sc.offset, sc.canScrollX, sc.canScrollY, rtlHoriz)
	scratch := &p.postLayoutScratch
	scratch.targetIndices = scratch.targetIndices[:0]
	winRes := computeVirtualWindow(
		vc,
		extentsPtr,
		logicalOff,
		float64(maxMain32),
		vpMain,
		curPlaced.padMainStart,
		curPlaced.padMainEnd,
		originMain,
		rtlHoriz,
		vc.overscan,
		vc.pinnedTargetIdx,
		scratch.targetIndices,
	)
	if winRes.indices != nil {
		scratch.targetIndices = winRes.indices
	}
	nextSig := configValidationDiagSig(val)
	if winRes.truncated {
		nextSig.rowBudgetExceeded = true
	}
	if vc.diagSig != nextSig || vc.pinnedTargetIdx != winRes.nextPinnedTarget {
		return false
	}
	if vc.pinFocused && p.currentFocusedNodeID().Valid() {
		// Avoid running user ItemKey callback during zero-eval fast-path check;
		// fall back to slow path only if focus is inside this VirtualScroll.
		if p.focusedNodeIsInsideVirtualScroll(n) {
			return false
		}
	}
	if vc.pinnedFocusIdx != -1 {
		return false
	}
	if !mountedRowsMatchWindow(vc.mountedRows, &winRes, -1) {
		return false
	}
	for i := range vc.mountedRows {
		entry := vc.mountedRows[i]
		if !nodeSubscriberIsMaterializedClean(entry.rowSub) {
			return false
		}
		rowNode := p.tree.arena.resolve(entry.nodeID)
		if rowNode == nil || rowNode.flags&flagDead != 0 {
			return false
		}
		if rowNode.dirty&(dirtyStyle|subDirtyStyle|dirtyLayout|subDirtyLayout|dirtyReconcile|subDirtyReconcile) != 0 || rowNode.inhDirtyMask() != 0 {
			return false
		}
	}
	return true
}

func (p *framePipeline) focusedNodeIsInsideVirtualScroll(vsNode *RenderNode) bool {
	focID := p.currentFocusedNodeID()
	if !focID.Valid() {
		return false
	}
	for cur := p.tree.arena.resolve(focID); cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.parentPtr == vsNode {
			return true
		}
	}
	return false
}

func clearShortCircuitedOverlayVirtualScrollDirty(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	for _, ch := range overlayContentChildren(ovNode) {
		clearPostLayoutDirtyRecursiveInLayer(ch)
	}
	if ov := ovNode.overlayCold(); ov != nil {
		ov.ovDirty &^= ovDirtyPostLayout
	}
}

func clearPostLayoutDirtyRecursiveInLayer(n *RenderNode) {
	if isStoppedLayerNode(n) {
		return
	}
	n.dirty &^= dirtyPostLayout | subDirtyPostLayout
	for _, ch := range n.children {
		clearPostLayoutDirtyRecursiveInLayer(ch)
	}
}

func overlayHasPendingPostLayout(ovNode *RenderNode) bool {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return false
	}
	for _, ch := range overlayContentChildren(ovNode) {
		if ch != nil && ch.flags&flagDead == 0 && !ch.isOverlayHost() && ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
			return true
		}
	}
	return false
}

func (p *framePipeline) restorePendingOverlayPostLayoutSubDirty() {
	if p == nil || p.tree == nil {
		return
	}
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.ovDirty&ovDirtyPostLayout == 0 {
			continue
		}
		for cur := ovNode; cur != nil; cur = cur.parentPtr {
			cur.dirty |= subDirtyOverlay
		}
	}
}
