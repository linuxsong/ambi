package core

import (
	"cmp"
	"maps"
	"slices"
)

const dfsOrderStackCap = 32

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

func undoDeleteMapEntryIfMatch[K comparable](log *[]mapUndoEntry[K], m map[K]NodeID, k K, id NodeID) {
	if m == nil || !id.Valid() {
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

func (u *domainHandleUndoLog) recordFrameGKBeforeWrite(m map[GlobalKey]NodeID, gk GlobalKey) {
	if u == nil || !gk.Valid() {
		return
	}
	recordMapUndo(&u.frameGKs, m, gk)
}

func (u *domainHandleUndoLog) undoSetFrameGK(gk GlobalKey, id NodeID) {
	if u == nil || !gk.Valid() {
		return
	}
	undoSetMapEntry(&u.frameGKs, u.dm.frameGKs, gk, id)
}

func (u *domainHandleUndoLog) undoDeleteFrameGKIfMatch(gk GlobalKey, id NodeID) {
	if u == nil || !gk.Valid() {
		return
	}
	undoDeleteMapEntryIfMatch(&u.frameGKs, u.dm.frameGKs, gk, id)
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

func (u *domainHandleUndoLog) undoDeleteRefIfMatch(k *Ref, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntryIfMatch(&u.refs, u.dm.frameRefs, k, id)
	u.undoDeleteOvPendingRefIfMatch(k, id)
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

func (u *domainHandleUndoLog) undoDeleteOverflowIfMatch(k *OverflowState, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntryIfMatch(&u.overflows, u.dm.frameOverflow, k, id)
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

func (u *domainHandleUndoLog) undoDeleteTextIfMatch(k *TextFieldState, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntryIfMatch(&u.texts, u.dm.frameText, k, id)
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

func (u *domainHandleUndoLog) undoDeleteScrollCtrlIfMatch(k *ScrollController, id NodeID) {
	if u == nil || k == nil {
		return
	}
	undoDeleteMapEntryIfMatch(&u.scrollCtrls, u.dm.frameScroll, k, id)
	u.undoDeleteOvPendingScrollCtrlIfMatch(k, id)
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

type domainHandleUndoMark struct {
	gks             int
	frameGKs        int
	refs            int
	ovPendingRefs   int
	overflows       int
	texts           int
	scrollCtrls     int
	ovPendingScroll int
}

type phase3bSeedSnap struct {
	frameGKs              map[GlobalKey]NodeID
	frameRefs             map[*Ref]NodeID
	frameOverflow         map[*OverflowState]NodeID
	frameText             map[*TextFieldState]NodeID
	frameScroll           map[*ScrollController]NodeID
	deferDetachBoundaryID NodeID
}

func clonePhase3bSeedSnap(dm domainHandleMaps) *phase3bSeedSnap {
	return &phase3bSeedSnap{
		frameGKs:      maps.Clone(dm.frameGKs),
		frameRefs:     maps.Clone(dm.frameRefs),
		frameOverflow: maps.Clone(dm.frameOverflow),
		frameText:     maps.Clone(dm.frameText),
		frameScroll:   maps.Clone(dm.frameScroll),
	}
}

func setSnapMapIfMissing[K comparable](dst *map[K]NodeID, k K, id NodeID) {
	if *dst == nil {
		*dst = make(map[K]NodeID, 4)
	}
	if _, exists := (*dst)[k]; !exists {
		(*dst)[k] = id
	}
}

func addNodeHandlesToSnapIfMissing(snap *phase3bSeedSnap, n *RenderNode) {
	if gk := n.globalKey(); gk.Valid() {
		setSnapMapIfMissing(&snap.frameGKs, gk, n.id)
	}
	if r := nodeRef(n); r != nil {
		setSnapMapIfMissing(&snap.frameRefs, r, n.id)
	}
	if os := nodeOverflowState(n); os != nil {
		setSnapMapIfMissing(&snap.frameOverflow, os, n.id)
	}
	if ts := nodeTextFieldState(n); ts != nil {
		setSnapMapIfMissing(&snap.frameText, ts, n.id)
	}
	if c := nodeScrollController(n); c != nil {
		setSnapMapIfMissing(&snap.frameScroll, c, n.id)
	}
}

func (p *framePipeline) fillPhase3bSnapBeforeCutoff(
	snap *phase3bSeedSnap,
	scopeRoot *RenderNode,
	domainOverlayID NodeID,
	cutoffNode *RenderNode,
) {
	stopped := false
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if stopped || n == nil || n.flags&flagDead != 0 {
			return
		}
		if n == cutoffNode {
			stopped = true
			return
		}
		addNodeHandlesToSnapIfMissing(snap, n)
		if n.isOverlayHost() {
			return
		}
		for _, ch := range n.children {
			walk(ch)
			if stopped {
				return
			}
		}
	}
	if domainOverlayID != 0 {
		for _, ch := range overlayContentChildren(scopeRoot) {
			walk(ch)
			if stopped {
				break
			}
		}
		return
	}
	walk(scopeRoot)
}

func (p *framePipeline) buildPhase3bEscapeSeedSnap(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	dm domainHandleMaps,
	dmReady bool,
	cutoffNode *RenderNode,
) *phase3bSeedSnap {
	var snap *phase3bSeedSnap
	if dmReady {
		snap = clonePhase3bSeedSnap(dm)
	} else {
		snap = &phase3bSeedSnap{
			frameGKs:      make(map[GlobalKey]NodeID, 8),
			frameRefs:     make(map[*Ref]NodeID, 8),
			frameOverflow: make(map[*OverflowState]NodeID, 4),
			frameText:     make(map[*TextFieldState]NodeID, 4),
			frameScroll:   make(map[*ScrollController]NodeID, 4),
		}
		if s != nil {
			maps.Copy(snap.frameGKs, s.frameGKs)
			maps.Copy(snap.frameRefs, s.frameRefs)
			maps.Copy(snap.frameOverflow, s.frameOverflowStates)
			maps.Copy(snap.frameText, s.seenTextStates)
			maps.Copy(snap.frameScroll, s.frameScrollControllers)
		} else {
			if st != nil {
				for gk := range st.tombstoneGKs {
					snap.frameGKs[gk] = 0
				}
			}
			scanMainNonDeferredShell(p.tree.rootNode(), snap.asDomainMaps())
		}
	}
	if pass != nil && pass.scopeRoot != nil && (!pass.requireFullHandleAudit || !dmReady) {
		p.fillPhase3bSnapBeforeCutoff(snap, pass.scopeRoot, pass.domainOverlayID, cutoffNode)
	}
	return snap
}

func (p *framePipeline) recordPhase3bSnapTombstone(gk GlobalKey, snap *phase3bSeedSnap, s *overlayScratch, st *presentRestartState) {
	if snap.frameGKs == nil {
		snap.frameGKs = make(map[GlobalKey]NodeID, 4)
	}
	snap.frameGKs[gk] = 0
	p.recordOverlayTombstone(gk, s, st)
}

func isOwnedLiveChild(n, expectedParent *RenderNode) bool {
	return n != nil && n.flags&flagDead == 0 && n.parentPtr == expectedParent
}

func (p *framePipeline) recordAuditFailureTombstones(
	bn *RenderNode,
	host *RenderNode,
	vc *virtualScrollCold,
	seedSnap *phase3bSeedSnap,
	s *overlayScratch,
	st *presentRestartState,
) {
	if bn != nil && bn != host && isDescendantOrSelf(bn, host) {
		seedSnap.deferDetachBoundaryID = bn.id
		var walkClaimed func(n, expectedParent *RenderNode)
		walkClaimed = func(n, expectedParent *RenderNode) {
			if !isOwnedLiveChild(n, expectedParent) {
				return
			}
			if gk := n.globalKey(); gk.Valid() && seedSnap.frameGKs != nil && seedSnap.frameGKs[gk] == n.id {
				p.recordPhase3bSnapTombstone(gk, seedSnap, s, st)
			}
			if n.isOverlayHost() {
				return
			}
			for _, ch := range n.children {
				walkClaimed(ch, n)
			}
		}
		for _, ch := range bn.children {
			walkClaimed(ch, bn)
		}
		return
	}
	var walkAll func(n, expectedParent *RenderNode)
	walkAll = func(n, expectedParent *RenderNode) {
		if !isOwnedLiveChild(n, expectedParent) {
			return
		}
		if gk := n.globalKey(); gk.Valid() {
			curOwner, exists := seedSnap.frameGKs[gk]
			if !exists || curOwner == 0 || curOwner == n.id {
				p.recordPhase3bSnapTombstone(gk, seedSnap, s, st)
			}
		}
		if n.isOverlayHost() {
			return
		}
		for _, ch := range n.children {
			walkAll(ch, n)
		}
	}
	for i := range vc.mountedRows {
		walkAll(p.tree.arena.resolve(vc.mountedRows[i].nodeID), host)
	}
}

func (s *phase3bSeedSnap) asDomainMaps() domainHandleMaps {
	if s == nil {
		return domainHandleMaps{}
	}
	return domainHandleMaps{
		frameGKs:      s.frameGKs,
		frameRefs:     s.frameRefs,
		frameOverflow: s.frameOverflow,
		frameText:     s.frameText,
		frameScroll:   s.frameScroll,
	}
}

func (u *domainHandleUndoLog) mark() domainHandleUndoMark {
	if u == nil {
		return domainHandleUndoMark{}
	}
	return domainHandleUndoMark{
		gks:             len(u.gks),
		frameGKs:        len(u.frameGKs),
		refs:            len(u.refs),
		ovPendingRefs:   len(u.ovPendingRefs),
		overflows:       len(u.overflows),
		texts:           len(u.texts),
		scrollCtrls:     len(u.scrollCtrls),
		ovPendingScroll: len(u.ovPendingScroll),
	}
}

func replayMapUndoSliceTo[K comparable](log *[]mapUndoEntry[K], target map[K]NodeID, mark int) {
	s := *log
	if mark < 0 {
		mark = 0
	}
	if mark >= len(s) {
		return
	}
	for i := len(s) - 1; i >= mark; i-- {
		e := s[i]
		restoreNodeIDMap(target, e.key, e.prev, e.existed)
	}
	clear(s[mark:])
	*log = s[:mark]
}

func (u *domainHandleUndoLog) replayTo(t *treeStore, m domainHandleUndoMark) {
	if u == nil {
		return
	}
	if t != nil {
		replayMapUndoSliceTo(&u.gks, t.globalKeys, m.gks)
	}
	replayMapUndoSliceTo(&u.frameGKs, u.dm.frameGKs, m.frameGKs)
	replayMapUndoSliceTo(&u.refs, u.dm.frameRefs, m.refs)
	replayMapUndoSliceTo(&u.ovPendingRefs, u.dm.ovPendingRefs, m.ovPendingRefs)
	replayMapUndoSliceTo(&u.overflows, u.dm.frameOverflow, m.overflows)
	replayMapUndoSliceTo(&u.texts, u.dm.frameText, m.texts)
	replayMapUndoSliceTo(&u.scrollCtrls, u.dm.frameScroll, m.scrollCtrls)
	replayMapUndoSliceTo(&u.ovPendingScroll, u.dm.ovPendingScroll, m.ovPendingScroll)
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

func (p *framePipeline) ensureDomainHandles(st *presentRestartState, s *overlayScratch, _ NodeID) {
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
	sc.domainHandles = dm
	sc.domainHandlesReady = true
}

func (p *framePipeline) resetMainDomainHandlesForReprobe(st *presentRestartState) {
	sc := &p.postLayoutScratch
	sc.mainGKs = shrinkOrClearMap(sc.mainGKs)
	sc.mainRefs = shrinkOrClearMap(sc.mainRefs)
	sc.mainOverflowStates = shrinkOrClearMap(sc.mainOverflowStates)
	sc.mainTextStates = shrinkOrClearMap(sc.mainTextStates)
	sc.mainScrollCtrls = shrinkOrClearMap(sc.mainScrollCtrls)
	sc.domainHandlesReady = false
	sc.domainHandles = domainHandleMaps{}
	p.ensureDomainHandles(st, nil, 0)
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

func isLiveInDomain(n *RenderNode, domainOverlayID NodeID) bool {
	return n != nil &&
		n.flags&flagDead == 0 &&
		!nodeInInactiveOverlay(n.parentPtr) &&
		nodeDomainOverlayID(n) == domainOverlayID
}

// --- Unified 5-handle purge / undo-strip helpers ---

func deleteNodeHandlesFromDomainMaps(n *RenderNode, dm domainHandleMaps) {
	if n == nil || !n.id.Valid() {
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
}

func undoDeleteNodeHandlesFromDomainMaps(n *RenderNode, u *domainHandleUndoLog) {
	if n == nil || !n.id.Valid() || u == nil {
		return
	}
	if gk := n.globalKey(); gk.Valid() {
		u.undoDeleteFrameGKIfMatch(gk, n.id)
	}
	if r := nodeRef(n); r != nil {
		u.undoDeleteRefIfMatch(r, n.id)
	}
	if os := nodeOverflowState(n); os != nil {
		u.undoDeleteOverflowIfMatch(os, n.id)
	}
	if ts := nodeTextFieldState(n); ts != nil {
		u.undoDeleteTextIfMatch(ts, n.id)
	}
	if c := nodeScrollController(n); c != nil {
		u.undoDeleteScrollCtrlIfMatch(c, n.id)
	}
}

func purgeNodesFromDomainMaps(nodes []*RenderNode, dm domainHandleMaps, s *overlayScratch) {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		deleteNodeHandlesFromDomainMaps(n, dm)
		if s != nil && n.isOverlayHost() {
			delete(s.placedReady, n.id)
			delete(s.ovProcessed, n.id)
			delete(s.cleanVerified, n.id)
		}
	}
}

func purgeSubtreeFromDomainMaps(roots []*RenderNode, dm domainHandleMaps, s *overlayScratch) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		deleteNodeHandlesFromDomainMaps(n, dm)
		if s != nil && n.isOverlayHost() {
			delete(s.placedReady, n.id)
			delete(s.ovProcessed, n.id)
			delete(s.cleanVerified, n.id)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

// purgeDomainVirtualRowsFromOverlayMaps strips handles belonging to surviving
// mounted rows of top-level VirtualScroll containers inside scopeRoot (an
// active Overlay) between Step A and Step B on round >= 1.
// It preserves Tombstone 0, main tree, prior overlays, the overlay shell, top-level
// VirtualScroll host nodes themselves, child overlay subtrees, and child overlay
// readiness flags (placedReady/ovProcessed/cleanVerified).
func (p *framePipeline) purgeDomainVirtualRowsFromOverlayMaps(scopeRoot *RenderNode, s *overlayScratch) {
	if scopeRoot == nil || scopeRoot.flags&flagDead != 0 || s == nil {
		return
	}
	dm := domainHandleMaps{
		frameGKs:        s.frameGKs,
		frameRefs:       s.frameRefs,
		frameOverflow:   s.frameOverflowStates,
		frameText:       s.seenTextStates,
		frameScroll:     s.frameScrollControllers,
		ovPendingRefs:   s.ovPendingRefs,
		ovPendingScroll: s.ovPendingScrollControllers,
	}
	for _, ch := range overlayContentChildren(scopeRoot) {
		p.purgeTopLevelVirtualRowsInDomain(ch, dm)
	}
}

func (p *framePipeline) purgeTopLevelVirtualRowsInDomain(n *RenderNode, dm domainHandleMaps) {
	if isStoppedLayerNode(n) {
		return
	}
	if n.kind == kindVirtualScroll {
		vc := n.virtualCold()
		if vc == nil {
			return
		}
		for i := range vc.mountedRows {
			rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
			purgeVirtualRowSubtreeFromDomainMaps(rowNode, dm)
		}
		return
	}
	for _, ch := range n.children {
		p.purgeTopLevelVirtualRowsInDomain(ch, dm)
	}
}

func purgeVirtualRowSubtreeFromDomainMaps(n *RenderNode, dm domainHandleMaps) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	deleteNodeHandlesFromDomainMaps(n, dm)
	if n.isOverlayHost() {
		return
	}
	for _, ch := range n.children {
		purgeVirtualRowSubtreeFromDomainMaps(ch, dm)
	}
}

// stripContainerMountedRowsFromDomainMapsUndo strips C's surviving non-nested
// mounted row handles from dm.frame*/dm.ovPending* through handleUndo before
// a post-Gate-B retry attempt (preserving Tombstone 0 and t.globalKeys).
func (p *framePipeline) stripContainerMountedRowsFromDomainMapsUndo(vsNode *RenderNode, u *domainHandleUndoLog) {
	vc := vsNode.virtualCold()
	if vc == nil || u == nil {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		undoDeleteNodeHandlesFromDomainMaps(n, u)
		if n.isDeferredReconcileHost() {
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for i := range vc.mountedRows {
		rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
		walk(rowNode)
	}
}

// --- Physical DFS Tree Order & Incremental Pre-Frame Owner Conflict Check ---

func collectAncestorChain(n *RenderNode, stack *[dfsOrderStackCap]*RenderNode) []*RenderNode {
	var out []*RenderNode
	count := 0
	for cur := n; cur != nil; cur = cur.parentPtr {
		if out == nil {
			if count < dfsOrderStackCap {
				stack[count] = cur
				count++
				continue
			}
			out = make([]*RenderNode, dfsOrderStackCap, dfsOrderStackCap*2)
			copy(out, stack[:])
		}
		out = append(out, cur)
	}
	if out != nil {
		return out
	}
	return stack[:count]
}

// compareTreeDFSOrder compares two live nodes by physical pre-order DFS
// (strict ancestor < descendant; siblings ordered by lca.children index).
func compareTreeDFSOrder(a, b *RenderNode) int {
	if a == b {
		return 0
	}
	var stackA, stackB [dfsOrderStackCap]*RenderNode
	chainA := collectAncestorChain(a, &stackA)
	chainB := collectAncestorChain(b, &stackB)
	ia := len(chainA) - 1
	ib := len(chainB) - 1
	for ia >= 0 && ib >= 0 && chainA[ia] == chainB[ib] {
		ia--
		ib--
	}
	if ia < 0 {
		return -1
	}
	if ib < 0 {
		return 1
	}
	if ia+1 >= len(chainA) {
		return cmp.Compare(a.id, b.id)
	}
	lca := chainA[ia+1]
	childA := chainA[ia]
	childB := chainB[ib]
	for _, ch := range lca.children {
		if ch == childA {
			return -1
		}
		if ch == childB {
			return 1
		}
	}
	return cmp.Compare(a.id, b.id)
}

func (p *framePipeline) markForcedAuditAncestors(start, scopeRoot *RenderNode) {
	sc := &p.postLayoutScratch
	for cur := start; cur != nil; cur = cur.parentPtr {
		if sc.forcedAuditAncestors == nil {
			sc.forcedAuditAncestors = make(map[NodeID]struct{}, 8)
		}
		sc.forcedAuditAncestors[cur.id] = struct{}{}
		if cur == scopeRoot || cur.isOverlayHost() {
			break
		}
	}
}

func (p *framePipeline) markForcedAuditHost(host, scopeRoot *RenderNode) {
	if host == nil || host.flags&flagDead != 0 {
		return
	}
	sc := &p.postLayoutScratch
	if sc.forcedAuditHosts == nil {
		sc.forcedAuditHosts = make(map[NodeID]struct{}, 4)
	}
	sc.forcedAuditHosts[host.id] = struct{}{}
	p.markForcedAuditAncestors(host.parentPtr, scopeRoot)
}

func (p *framePipeline) ensureDomainGlobalKeyOwners(domainOverlayID NodeID) map[GlobalKey][]NodeID {
	sc := &p.postLayoutScratch
	if sc.domainGlobalKeyOwnersReady {
		return sc.domainGlobalKeyOwners
	}
	if sc.domainGlobalKeyOwners == nil && len(p.tree.globalKeys) > 0 {
		sc.domainGlobalKeyOwners = make(map[GlobalKey][]NodeID, len(p.tree.globalKeys))
	}
	for sgk, id := range p.tree.globalKeys {
		n := p.tree.arena.resolve(id)
		if !isLiveInDomain(n, domainOverlayID) || n.globalKey() != sgk.key {
			continue
		}
		sc.domainGlobalKeyOwners[sgk.key] = append(sc.domainGlobalKeyOwners[sgk.key], id)
	}
	sc.domainGlobalKeyOwnersReady = true
	return sc.domainGlobalKeyOwners
}

type vsIncrementalAuditCtx struct {
	pipeline        *framePipeline
	host            *RenderNode
	scopeRoot       *RenderNode
	domainOverlayID NodeID
}

func (a *vsIncrementalAuditCtx) resolveForeignLiveHost(
	oldID NodeID,
	curNodeID NodeID,
	holdsHandle func(*RenderNode) bool,
) *RenderNode {
	if a == nil || !oldID.Valid() || oldID == curNodeID {
		return nil
	}
	oldNode := a.pipeline.tree.arena.resolve(oldID)
	if !isLiveInDomain(oldNode, a.domainOverlayID) || !holdsHandle(oldNode) {
		return nil
	}
	otherHost := enclosingVirtualScrollInDomain(oldNode)
	if otherHost == nil || otherHost == a.host {
		return nil
	}
	return otherHost
}

func (a *vsIncrementalAuditCtx) checkPreFrameOwner(
	oldID NodeID,
	curNodeID NodeID,
	holdsHandle func(*RenderNode) bool,
	dupErr error,
) {
	otherHost := a.resolveForeignLiveHost(oldID, curNodeID, holdsHandle)
	if otherHost == nil {
		return
	}
	if compareTreeDFSOrder(otherHost, a.host) < 0 {
		panic(dupErr)
	}
	a.pipeline.markForcedAuditHost(otherHost, a.scopeRoot)
}

func (a *vsIncrementalAuditCtx) checkPreFrameGlobalKey(gk GlobalKey, curNodeID NodeID) {
	if a == nil || !gk.Valid() {
		return
	}
	owners := a.pipeline.ensureDomainGlobalKeyOwners(a.domainOverlayID)[gk]
	if len(owners) == 0 {
		return
	}
	holds := func(n *RenderNode) bool { return n.globalKey() == gk }
	for _, oldID := range owners {
		otherHost := a.resolveForeignLiveHost(oldID, curNodeID, holds)
		if otherHost != nil && compareTreeDFSOrder(otherHost, a.host) < 0 {
			panic(errDuplicateGlobalKey)
		}
	}
	for _, oldID := range owners {
		if otherHost := a.resolveForeignLiveHost(oldID, curNodeID, holds); otherHost != nil {
			a.pipeline.markForcedAuditHost(otherHost, a.scopeRoot)
		}
	}
}

func (a *vsIncrementalAuditCtx) checkPreFrameRef(r *Ref, curNodeID NodeID) {
	if a == nil || r == nil {
		return
	}
	a.checkPreFrameOwner(
		a.pipeline.tree.refs[r],
		curNodeID,
		func(n *RenderNode) bool { return nodeRef(n) == r },
		errDuplicateRef,
	)
}

func (a *vsIncrementalAuditCtx) checkPreFrameOverflowState(os *OverflowState, curNodeID NodeID) {
	if a == nil || os == nil {
		return
	}
	a.checkPreFrameOwner(
		a.pipeline.tree.overflowStates[os],
		curNodeID,
		func(n *RenderNode) bool { return nodeOverflowState(n) == os },
		errDuplicateOverflowState,
	)
}

func (a *vsIncrementalAuditCtx) checkPreFrameTextState(ts *TextFieldState, curNodeID NodeID) {
	if a == nil || ts == nil {
		return
	}
	entry, ok := a.pipeline.tree.textFieldHosts[ts]
	if !ok {
		return
	}
	a.checkPreFrameOwner(
		entry.nodeID,
		curNodeID,
		func(n *RenderNode) bool { return nodeTextFieldState(n) == ts },
		errDupTextFieldState,
	)
}

func (a *vsIncrementalAuditCtx) checkPreFrameScrollController(c *ScrollController, curNodeID NodeID) {
	if a == nil || c == nil {
		return
	}
	a.checkPreFrameOwner(
		a.pipeline.tree.scrollControllers[c],
		curNodeID,
		func(n *RenderNode) bool { return nodeScrollController(n) == c },
		errDuplicateScrollController,
	)
}

// --- Unified Single-Node 5-Handle Check + Record & Read-Only Container Audit ---

func (p *framePipeline) checkAndRecordNodeHandlesInDomain(
	dm domainHandleMaps,
	n *RenderNode,
	u *domainHandleUndoLog,
	incAudit *vsIncrementalAuditCtx,
) {
	t := p.tree
	gk := n.globalKey()
	if gk.Valid() {
		if prevID, dup := dm.frameGKs[gk]; dup {
			if prevID != n.id {
				panic(errDuplicateGlobalKey)
			}
		} else if incAudit != nil {
			incAudit.checkPreFrameGlobalKey(gk, n.id)
		}
	}
	ref := nodeRef(n)
	if ref != nil {
		if prevID, dup := dm.frameRefs[ref]; dup {
			if prevID != n.id {
				panic(errDuplicateRef)
			}
		} else if incAudit != nil {
			incAudit.checkPreFrameRef(ref, n.id)
		}
		if t.refOwnerConflict(ref) {
			panic(errDuplicateRef)
		}
	}
	os := nodeOverflowState(n)
	if os != nil {
		checkOwnerMatch(os.ownerApp, t.app, "OverflowRow")
		if prevID, dup := dm.frameOverflow[os]; dup {
			if prevID != n.id {
				panic(errDuplicateOverflowState)
			}
		} else if incAudit != nil {
			incAudit.checkPreFrameOverflowState(os, n.id)
		}
		if t.overflowStateOwnerConflict(os) {
			panic(errDuplicateOverflowState)
		}
	}
	ts := nodeTextFieldState(n)
	if ts != nil {
		if prevID, dup := dm.frameText[ts]; dup {
			if prevID != n.id {
				panic(errDupTextFieldState)
			}
		} else if incAudit != nil {
			incAudit.checkPreFrameTextState(ts, n.id)
		}
		if t.textFieldStateOwnerConflict(ts) {
			panic(errDupTextFieldState)
		}
	}
	ctrl := nodeScrollController(n)
	if ctrl != nil {
		if prevID, dup := dm.frameScroll[ctrl]; dup {
			if prevID != n.id {
				panic(errDuplicateScrollController)
			}
		} else if incAudit != nil {
			incAudit.checkPreFrameScrollController(ctrl, n.id)
		}
		if t.scrollControllerOwnerConflict(ctrl) {
			panic(errDuplicateScrollController)
		}
	}

	if gk.Valid() {
		u.undoSetFrameGK(gk, n.id)
	}
	if ref != nil {
		u.undoSetRef(ref, n.id)
	}
	if os != nil {
		u.undoSetOverflow(os, n.id)
	}
	if ts != nil {
		u.undoSetText(ts, n.id)
	}
	if ctrl != nil {
		u.undoSetScrollCtrl(ctrl, n.id)
	}
}

func (p *framePipeline) auditContainerReadOnlyAndCommit(
	st *presentRestartState,
	s *overlayScratch,
	pass *vsDFSPassState,
	host *RenderNode,
	penetrateNestedVirtual bool,
) (needRestart bool) {
	if host == nil || host.flags&flagDead != 0 {
		return false
	}
	vc := host.virtualCold()
	if vc == nil || len(vc.mountedRows) == 0 {
		return false
	}
	sc := &p.postLayoutScratch
	p.ensureDomainHandles(st, s, pass.domainOverlayID)
	dm := sc.domainHandles
	sc.handleUndo.begin(dm)

	var incAudit *vsIncrementalAuditCtx
	var incAuditVal vsIncrementalAuditCtx
	if !pass.requireFullHandleAudit {
		incAuditVal = vsIncrementalAuditCtx{
			pipeline:        p,
			host:            host,
			scopeRoot:       pass.scopeRoot,
			domainOverlayID: pass.domainOverlayID,
		}
		incAudit = &incAuditVal
	}

	failingNode := host
	lastGoodMark := sc.handleUndo.mark()
	var caught any
	func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		for i := range vc.mountedRows {
			lastGoodMark = sc.handleUndo.mark()
			rowNode := p.tree.arena.resolve(vc.mountedRows[i].nodeID)
			p.auditSubtreeHandlesReadOnly(dm, rowNode, penetrateNestedVirtual, &sc.handleUndo, incAudit, &failingNode, &lastGoodMark)
		}
	}()
	if caught != nil {
		if isUncatchablePanic(caught) {
			sc.handleUndo.replay(p.tree)
			sc.handleUndo.clear()
			panic(caught)
		}
		sc.handleUndo.replayTo(p.tree, lastGoodMark)
		seedSnap := p.buildPhase3bEscapeSeedSnap(st, s, pass, dm, true, failingNode)
		// Type B: handle conflict on failingNode uses exclusive failingNode.parentPtr
		// and NEVER rolls back the clean container host.
		var start *RenderNode
		if failingNode != nil {
			start = failingNode.parentPtr
		}
		bn, _ := p.findEnclosingBoundary(start, nil, recoveredToError(caught))
		p.recordAuditFailureTombstones(bn, host, vc, seedSnap, s, st)
		sc.handleUndo.replay(p.tree)
		sc.handleUndo.clear()
		p.recoverPostLayoutPanic(start, nil, seedSnap, caught, s, st)
		pass.needMainRestart = true
		return true
	}
	sc.handleUndo.clear()
	return false
}

func (p *framePipeline) auditSubtreeHandlesReadOnly(
	dm domainHandleMaps,
	n *RenderNode,
	penetrateNestedVirtual bool,
	u *domainHandleUndoLog,
	incAudit *vsIncrementalAuditCtx,
	failingNode **RenderNode,
	lastGoodMark *domainHandleUndoMark,
) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	*lastGoodMark = u.mark()
	*failingNode = n
	p.checkAndRecordNodeHandlesInDomain(dm, n, u, incAudit)
	if n.isOverlayHost() {
		return
	}
	if n.kind == kindVirtualScroll {
		if !penetrateNestedVirtual {
			return
		}
		var prevHost *RenderNode
		if incAudit != nil {
			prevHost = incAudit.host
			incAudit.host = n
		}
		for _, ch := range n.children {
			p.auditSubtreeHandlesReadOnly(dm, ch, penetrateNestedVirtual, u, incAudit, failingNode, lastGoodMark)
		}
		if incAudit != nil {
			incAudit.host = prevHost
		}
		return
	}
	for _, ch := range n.children {
		p.auditSubtreeHandlesReadOnly(dm, ch, penetrateNestedVirtual, u, incAudit, failingNode, lastGoodMark)
	}
}
