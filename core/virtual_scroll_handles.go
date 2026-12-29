package core

import (
	"maps"
	"slices"
)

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
