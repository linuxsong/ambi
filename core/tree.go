package core

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type subscriberKind uint8

const (
	subReconcile subscriberKind = iota
	subPaint
	subEditableText
	subEditableSelection
	subCanvas
	subVirtualRow
)

type nodeSubscriber struct {
	tree      *treeStore
	nodeID    NodeID
	kind      subscriberKind
	isRoot    bool
	state     computedState
	recording bool
	deps      []depRecord
	nextReads readRecorder
}

type postFrameReconcileEntry struct {
	nodeID NodeID
	dirty  bool
}

func (t *treeStore) enqueuePostFrameReconcileDirty(nodeID NodeID, dirty bool) {
	if t == nil || nodeID == 0 || t.arena.isVerifyArena || t.app.isVerifyReadOnly() {
		return
	}
	for i := range t.postFrameReconcileDirty {
		if t.postFrameReconcileDirty[i].nodeID == nodeID {
			if dirty {
				t.postFrameReconcileDirty[i].dirty = true
			}
			return
		}
	}
	t.postFrameReconcileDirty = append(t.postFrameReconcileDirty, postFrameReconcileEntry{
		nodeID: nodeID,
		dirty:  dirty,
	})
}

func (p *framePipeline) flushPostFrameReconcileDirty() {
	if p == nil || p.verifyOnly || p.tree == nil {
		return
	}
	t := p.tree
	if t.postFrameRootDirty {
		t.postFrameRootDirty = false
		if t.rootSub != nil && t.rootSub.state != computedClean {
			t.fullDirtySeq++
		}
	}
	if len(t.postFrameReconcileDirty) == 0 {
		return
	}
	for _, e := range t.postFrameReconcileDirty {
		target := t.arena.resolve(e.nodeID)
		if target == nil || target.flags&flagDead != 0 {
			continue
		}
		if target.cold != nil && target.cold.buildSub != nil && target.cold.buildSub.state == computedClean {
			continue
		}
		flag := subDirtyReconcile
		if e.dirty {
			flag = dirtyReconcile
		}
		t.markDirty(target, flag)
	}
	clear(t.postFrameReconcileDirty)
	t.postFrameReconcileDirty = t.postFrameReconcileDirty[:0]
}

func (s *nodeSubscriber) onInvalidate(pass *notifyPass, dirty bool) {
	if s.recording {
		return
	}
	rollback := pass != nil && pass.unwindRollback
	if rollback {
		dirty = true
	}
	if dirty {
		s.state = computedDirty
	} else if s.state == computedClean {
		s.state = computedCheck
	}
	if s.tree == nil {
		return
	}
	app := s.tree.app
	otherTreeBuilding := !rollback && app != nil && app.motion.activeBuildTree != nil && app.motion.activeBuildTree != s.tree
	if otherTreeBuilding {
		app.pendingOverflowWake = true
	}
	inBuild := !rollback && app != nil && app.effectivePhase() == phaseBuild && !otherTreeBuilding
	if s.isRoot {
		if inBuild && app.motion.declarativeNotifyDepth > 0 {
			if dirty {
				s.tree.postFrameRootDirty = true
			}
			return
		}
		if dirty {
			s.tree.fullDirtySeq++
		}
		if !rollback {
			s.wakeWindowIfNeeded()
		}
		return
	}
	if s.kind == subReconcile && inBuild {
		s.tree.enqueuePostFrameReconcileDirty(s.nodeID, dirty)
		if app.motion.declarativeNotifyDepth > 0 {
			return
		}
	}
	target := s.tree.arena.resolve(s.nodeID)
	if target == nil {
		return
	}
	switch s.kind {
	case subPaint:
		// Both dirty writes and check-only signals only mark dirtyStyle;
		// Phase 2 checks whether values changed before marking dirtyPaint.
		s.tree.markDirty(target, dirtyStyle)
	case subReconcile:
		// Propagate only subDirtyReconcile for check-only invalidations so clean
		// components can short-circuit Check->Clean without a forced rebuild.
		flag := subDirtyReconcile
		if dirty {
			flag = dirtyReconcile
		}
		s.tree.markDirty(target, flag)
	case subEditableText:
		if target.layoutID != invalidLayoutID && s.tree.layout != nil {
			s.tree.layout.MarkDirty(target.layoutID)
		}
		s.tree.editableNeedsResolve = true
		s.tree.markDirty(target, dirtyLayout|dirtyPaint|dirtySemantics)
	case subEditableSelection:
		s.tree.editableNeedsResolve = true
		s.tree.markDirty(target, dirtyPaint)
	case subCanvas:
		flag := subDirtyCanvasCheck
		if dirty {
			flag = dirtyPaint
		}
		s.tree.markDirty(target, flag)
	case subVirtualRow:
		s.tree.markVirtualRowSubDirty(target, dirty)
	default:
		panic("core: invalid subscriberKind")
	}
	if !rollback {
		s.wakeWindowIfNeeded()
	}
}

func (s *nodeSubscriber) wakeWindowIfNeeded() {
	if s.tree.win != nil && (s.tree.app == nil || !s.tree.app.isVerifyReadOnly()) {
		s.tree.win.wakeOnNeedsFrame()
	}
}

func (s *nodeSubscriber) beginRecord() *readRecorder {
	clear(s.nextReads.reads)
	s.nextReads.reads = s.nextReads.reads[:0]
	if s.nextReads.index != nil {
		clear(s.nextReads.index)
	}
	s.nextReads.readScope = false
	s.nextReads.stillMoving = false
	s.nextReads.verifyShadow = s.tree != nil && s.tree.arena.isVerifyArena && s.kind == subVirtualRow
	s.nextReads.delayWakeAt = time.Time{}
	s.recording = true
	return &s.nextReads
}

func sameDepSet(a, b []depRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].dep != b[i].dep {
			return false
		}
	}
	return true
}

func (s *nodeSubscriber) commitRecord() {
	if !s.recording {
		return
	}
	s.recording = false
	next := s.nextReads.reads
	old := s.deps
	if sameDepSet(old, next) {
		copy(old, next)
		clear(next)
		s.nextReads.reads = next[:0]
		if s.nextReads.index != nil {
			clear(s.nextReads.index)
		}
		s.nextReads.verifyShadow = false
		s.finishCommitDeps(s.deps)
		return
	}
	if s.tree == nil || !s.tree.arena.isVerifyArena {
		if tx := s.tree.activeReactiveTx(); tx != nil {
			tx.recordNodeSub(s)
		}
		for _, oldRec := range old {
			if !containsDep(next, oldRec.dep) {
				oldRec.dep.depUnsubscribe(s)
			}
		}
		for _, newRec := range next {
			if !containsDep(old, newRec.dep) {
				newRec.dep.depSubscribe(s)
			}
		}
	}
	clear(old)
	s.deps = next
	s.nextReads.reads = old[:0]
	if s.nextReads.index != nil {
		clear(s.nextReads.index)
	}
	s.nextReads.verifyShadow = false
	s.finishCommitDeps(s.deps)
}

func isColdComputedInitialEval(rec depRecord) bool {
	if rec.version != 0 || rec.dep.depIsStale() {
		return false
	}
	_, ok := rec.dep.(*computedCore)
	return ok
}

func (s *nodeSubscriber) finishCommitDeps(recorded []depRecord) {
	staleDirty := false
	staleCheck := false
	for _, rec := range recorded {
		if rec.dep.depVersion() != rec.version && !isColdComputedInitialEval(rec) {
			staleDirty = true
			break
		}
		if rec.dep.depIsStale() {
			staleCheck = true
		}
	}
	if !staleDirty && !staleCheck {
		s.state = computedClean
		return
	}
	if staleDirty {
		s.state = computedDirty
	} else {
		s.state = computedCheck
	}
	if s.tree == nil || s.tree.arena.isVerifyArena || s.tree.app.isVerifyReadOnly() {
		return
	}
	if s.isRoot {
		if staleDirty {
			s.tree.postFrameRootDirty = true
		}
		return
	}
	if s.kind == subReconcile {
		s.tree.enqueuePostFrameReconcileDirty(s.nodeID, staleDirty)
		return
	}
	s.onInvalidate(nil, staleDirty)
}

// commitRecordMergeOnPanic preserves all existing subscriptions while merging
// newly recorded reads collected before a catchable panic so invalidated
// dependencies (such as a panicking Computed) can still wake future probes.
func (s *nodeSubscriber) commitRecordMergeOnPanic() {
	if !s.recording {
		return
	}
	s.recording = false
	next := s.nextReads.reads
	recordedTx := false
	for _, newRec := range next {
		updated := false
		for i := range s.deps {
			if s.deps[i].dep == newRec.dep {
				s.deps[i].version = newRec.version
				updated = true
				break
			}
		}
		if updated {
			continue
		}
		if s.tree == nil || !s.tree.arena.isVerifyArena {
			if !recordedTx {
				recordedTx = true
				if tx := s.tree.activeReactiveTx(); tx != nil {
					tx.recordNodeSub(s)
				}
			}
			newRec.dep.depSubscribe(s)
		}
		s.deps = append(s.deps, newRec)
	}
	s.finishCommitDeps(next)
	clear(next)
	s.nextReads.reads = next[:0]
	if s.nextReads.index != nil {
		clear(s.nextReads.index)
	}
	s.nextReads.readScope = false
	s.nextReads.stillMoving = false
	s.nextReads.verifyShadow = false
	s.nextReads.delayWakeAt = time.Time{}
}

func (s *nodeSubscriber) abortRecord() {
	if !s.recording {
		return
	}
	s.recording = false
	clear(s.nextReads.reads)
	s.nextReads.reads = s.nextReads.reads[:0]
	if s.nextReads.index != nil {
		clear(s.nextReads.index)
	}
	s.nextReads.readScope = false
	s.nextReads.stillMoving = false
	s.nextReads.verifyShadow = false
	s.nextReads.delayWakeAt = time.Time{}
}

func (s *nodeSubscriber) clearDeps() {
	if s.tree == nil || !s.tree.arena.isVerifyArena {
		for _, rec := range s.deps {
			rec.dep.depUnsubscribe(s)
		}
	}
	clear(s.deps)
	s.deps = nil
	clear(s.nextReads.reads)
	s.nextReads.reads = nil
	s.nextReads.index = nil
	s.nextReads.readScope = false
	s.nextReads.stillMoving = false
	s.nextReads.verifyShadow = false
	s.nextReads.delayWakeAt = time.Time{}
	s.recording = false
	s.state = computedDirty
}

func (s *nodeSubscriber) needsRun(app *App) bool {
	if s == nil || s.state == computedDirty {
		return true
	}
	if s.state == computedClean {
		return false
	}
	var localSink notifyPass
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	for _, rec := range s.deps {
		rec.dep.depPull(&localSink, "", app, nil)
		if rec.dep.depVersion() != rec.version {
			completed = true
			// Upgrade to computedDirty so repeated queries in the same frame skip depPull.
			s.state = computedDirty
			return true
		}
	}
	completed = true
	s.state = computedClean
	return false
}

// idIndex maps canonical external paths to live NodeIDs and back.
// Explicit IDs name only their own node; ScopeID segments and keyed Each rows
// establish descendant namespaces with segment-wise escaping.
type idIndex struct {
	pathByID         map[NodeID]string
	idByPath         map[string]NodeID
	explicitByBareID map[string][]NodeID
	disambigByID     map[NodeID]string
	byDisambigID     map[string]NodeID
	semIDByNode      map[NodeID]string
	semNodeByID      map[string]NodeID
	duplicateErrors  []error
	rev              uint64
	dirty            bool
}

type idIndexScratch struct {
	staged        bool
	idx           idIndex
	semDirtyNodes map[NodeID]struct{}
	semSubDirty   map[NodeID]struct{}
	semDirtyOvs   map[NodeID]struct{}
}

func (s *idIndexScratch) reset() {
	if s == nil {
		return
	}
	s.staged = false
	s.idx.reset()
	clear(s.semDirtyNodes)
	clear(s.semSubDirty)
	clear(s.semDirtyOvs)
}

func (s *idIndexScratch) hasNodeSelfDirty(id NodeID) bool {
	if s == nil || len(s.semDirtyNodes) == 0 {
		return false
	}
	_, ok := s.semDirtyNodes[id]
	return ok
}

func (s *idIndexScratch) hasNodeSubDirty(id NodeID) bool {
	if s == nil || len(s.semSubDirty) == 0 {
		return false
	}
	_, ok := s.semSubDirty[id]
	return ok
}

// recordSemDirtyNode mirrors markSemanticsDirtyOnly's exact ancestor and
// overlay-host closure without mutating live node or overlay dirty bits.
func (s *idIndexScratch) recordSemDirtyNode(t *treeStore, n *RenderNode) {
	if s == nil || t == nil || n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		if _, ok := isActiveVisibleOverlayHost(n); ok {
			if s.semDirtyOvs == nil {
				s.semDirtyOvs = make(map[NodeID]struct{}, 4)
			}
			s.semDirtyOvs[n.id] = struct{}{}
		}
		return
	}
	if s.semDirtyNodes == nil {
		s.semDirtyNodes = make(map[NodeID]struct{}, 8)
	}
	s.semDirtyNodes[n.id] = struct{}{}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if p.isOverlayHost() {
			if _, ok := isActiveVisibleOverlayHost(p); ok {
				if s.semDirtyOvs == nil {
					s.semDirtyOvs = make(map[NodeID]struct{}, 4)
				}
				s.semDirtyOvs[p.id] = struct{}{}
			}
			return
		}
		if p.dirty&subDirtySemantics != 0 || s.hasNodeSubDirty(p.id) {
			return
		}
		if s.semSubDirty == nil {
			s.semSubDirty = make(map[NodeID]struct{}, 8)
		}
		s.semSubDirty[p.id] = struct{}{}
	}
}

type idEntry struct {
	id           NodeID
	parentID     NodeID // non-zero only when isSynthetic == true
	rawPath      string
	bareID       string
	syntheticSeg string // e.g., "link0"
	isExplicit   bool
	isSynthetic  bool
}

func textLinkSyntheticSeg(n *RenderNode) (NodeID, string, bool) {
	if n == nil || n.kind != kindTextLink || n.cold == nil || n.cold.textLink == nil {
		return 0, "", false
	}
	p := n.parentPtr
	if p == nil || p.cold == nil || p.cold.explicitID == "" {
		return 0, "", false
	}
	return p.id, "link" + strconv.Itoa(n.cold.textLink.linkIndex), true
}

type idScope struct {
	prefix   string
	hasScope bool
}

func appendScopeSegment(prefix string, hasScope bool, seg string, allowEmpty bool) (string, bool) {
	if !allowEmpty && seg == "" {
		return prefix, hasScope
	}
	esc := EscapePathSegment(seg)
	if !hasScope {
		return esc, true
	}
	return prefix + "/" + esc, true
}

func appendRawScopeSegment(prefix string, hasScope bool, rawSeg string) string {
	if !hasScope {
		return rawSeg
	}
	return prefix + "/" + rawSeg
}

func virtualRowScopeSegment(kind uint8, idx int, key string) (string, bool) {
	switch kind {
	case vRowInt:
		return "%i" + strconv.Itoa(idx), true
	case vRowKey:
		return "%k" + EscapePathSegment(key), true
	case vRowTempIdx:
		return "%t" + strconv.Itoa(idx), true
	default:
		return "", false
	}
}

func joinScopeAndName(prefix string, hasScope bool, name string) string {
	esc := EscapePathSegment(name)
	if !hasScope {
		return esc
	}
	return prefix + "/" + esc
}

func (idx *idIndex) resetMaps() {
	if idx.pathByID == nil {
		idx.pathByID = make(map[NodeID]string)
	} else {
		clear(idx.pathByID)
	}
	if idx.idByPath == nil {
		idx.idByPath = make(map[string]NodeID)
	} else {
		clear(idx.idByPath)
	}
	if idx.explicitByBareID == nil {
		idx.explicitByBareID = make(map[string][]NodeID)
	} else {
		clear(idx.explicitByBareID)
	}
	if idx.disambigByID == nil {
		idx.disambigByID = make(map[NodeID]string)
	} else {
		clear(idx.disambigByID)
	}
	if idx.byDisambigID == nil {
		idx.byDisambigID = make(map[string]NodeID)
	} else {
		clear(idx.byDisambigID)
	}
	if idx.semIDByNode == nil {
		idx.semIDByNode = make(map[NodeID]string)
	} else {
		clear(idx.semIDByNode)
	}
	if idx.semNodeByID == nil {
		idx.semNodeByID = make(map[string]NodeID)
	} else {
		clear(idx.semNodeByID)
	}
}

func (idx *idIndex) reset() {
	if idx == nil {
		return
	}
	clear(idx.pathByID)
	clear(idx.idByPath)
	clear(idx.explicitByBareID)
	clear(idx.disambigByID)
	clear(idx.byDisambigID)
	clear(idx.semIDByNode)
	clear(idx.semNodeByID)
	clear(idx.duplicateErrors)
	idx.duplicateErrors = idx.duplicateErrors[:0]
	idx.rev = 0
	idx.dirty = false
}

func (t *treeStore) stageIDIndexRebuild(s *idIndexScratch) *idIndex {
	if t == nil {
		return nil
	}
	if s == nil {
		return &t.ids
	}
	if !t.ids.dirty {
		s.staged = false
		return &t.ids
	}
	s.reset()
	s.idx.resetMaps()
	s.idx.rev = t.ids.rev + 1
	s.idx.dirty = false

	root := t.rootNode()
	if root != nil {
		t.rebuildTrackA(root, &s.idx)
		t.rebuildTrackB(root, &s.idx)
	}
	t.diffSemIDChanges(t.ids.semIDByNode, s.idx.semIDByNode, s)
	s.staged = true
	return &s.idx
}

// commitIDIndexRebuild atomically swaps the 7-map candidate index into t.ids
// after PONR without heap allocation.
func (t *treeStore) commitIDIndexRebuild(s *idIndexScratch) {
	if t == nil || s == nil || !s.staged {
		return
	}
	t.ids.pathByID, s.idx.pathByID = s.idx.pathByID, t.ids.pathByID
	t.ids.idByPath, s.idx.idByPath = s.idx.idByPath, t.ids.idByPath
	t.ids.explicitByBareID, s.idx.explicitByBareID = s.idx.explicitByBareID, t.ids.explicitByBareID
	t.ids.disambigByID, s.idx.disambigByID = s.idx.disambigByID, t.ids.disambigByID
	t.ids.byDisambigID, s.idx.byDisambigID = s.idx.byDisambigID, t.ids.byDisambigID
	t.ids.semIDByNode, s.idx.semIDByNode = s.idx.semIDByNode, t.ids.semIDByNode
	t.ids.semNodeByID, s.idx.semNodeByID = s.idx.semNodeByID, t.ids.semNodeByID
	t.ids.duplicateErrors, s.idx.duplicateErrors = s.idx.duplicateErrors, t.ids.duplicateErrors
	t.ids.rev = s.idx.rev
	t.ids.dirty = false
	for id := range s.semDirtyNodes {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			n.dirty |= dirtySemantics
		}
	}
	for id := range s.semSubDirty {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			n.dirty |= subDirtySemantics
		}
	}
	for id := range s.semDirtyOvs {
		if ovNode := t.arena.resolve(id); ovNode != nil && ovNode.flags&flagDead == 0 {
			if ov := ovNode.overlayCold(); ov != nil {
				ov.ovDirty |= ovDirtySemantics
			}
		}
	}
	s.reset()
}

// rebuildIDIndex is the single authoritative entry point for rebuilding both
// Track A (low-level HitTest/Inspect addressing) and Track B (semantic export
// IDs & exclusive duplicateErrors) with bidirectional semantic dirty diffing.
func (t *treeStore) rebuildIDIndex() {
	if t == nil {
		return
	}
	var s idIndexScratch
	t.ids.dirty = true
	t.stageIDIndexRebuild(&s)
	t.commitIDIndexRebuild(&s)
}

func (t *treeStore) rebuildTrackA(root *RenderNode, idx *idIndex) {
	var entries []idEntry
	reserved := make(map[string]struct{})
	scopeCounts := make(map[string]map[nodeKind]int)
	collectIDEntries(root, idScope{}, scopeCounts, &entries, reserved)

	taken := make(map[string]struct{}, len(entries))
	// Pass 1: user-explicit IDs (never displaced by synthetic link IDs).
	for _, entry := range entries {
		if !entry.isExplicit {
			continue
		}
		finalPath, suffix := assignUniqueIDPath(entry.rawPath, true, taken, reserved)
		taken[finalPath] = struct{}{}
		idx.pathByID[entry.id] = finalPath
		idx.idByPath[finalPath] = entry.id
		idx.explicitByBareID[entry.bareID] = append(idx.explicitByBareID[entry.bareID], entry.id)
		if suffix != "" {
			disambig := entry.bareID + suffix
			idx.disambigByID[entry.id] = disambig
			if _, ok := idx.byDisambigID[disambig]; !ok {
				idx.byDisambigID[disambig] = entry.id
			}
		}
	}
	// Pass 2: synthetic link IDs derived from their parent's final path.
	for _, entry := range entries {
		if !entry.isSynthetic {
			continue
		}
		if parentFinal := idx.pathByID[entry.parentID]; parentFinal != "" {
			candBase := parentFinal + "/" + EscapePathSegment(entry.syntheticSeg)
			finalPath, _ := assignUniqueIDPath(candBase, false, taken, reserved)
			taken[finalPath] = struct{}{}
			idx.pathByID[entry.id] = finalPath
			idx.idByPath[finalPath] = entry.id
		}
	}
	// Pass 3: anonymous paths yield to both explicit and synthetic paths.
	for _, entry := range entries {
		if entry.isExplicit || entry.isSynthetic {
			continue
		}
		finalPath, _ := assignUniqueIDPath(entry.rawPath, false, taken, reserved)
		taken[finalPath] = struct{}{}
		idx.pathByID[entry.id] = finalPath
		idx.idByPath[finalPath] = entry.id
	}
}

func (t *treeStore) rebuildTrackB(root *RenderNode, idx *idIndex) {
	var semEntries []idEntry
	semReserved := make(map[string]struct{})
	collectSemIDEntries(root, idScope{}, false, false, false, &semEntries, semReserved)
	for _, ovID := range t.overlays {
		ovNode := t.arena.resolve(ovID)
		if _, ok := isActiveVisibleOverlayHost(ovNode); !ok {
			continue
		}
		ovScope := computeOverlayInheritedScope(ovNode)
		for _, ch := range ovNode.children {
			collectSemIDEntries(ch, ovScope, false, false, false, &semEntries, semReserved)
		}
	}

	semTaken := make(map[string]struct{}, len(semEntries))
	// Pass 1: user-explicit semantic IDs (may emit duplicateErrors).
	for _, entry := range semEntries {
		if !entry.isExplicit {
			continue
		}
		finalPath, _ := idx.assignTrackBPath(entry, semTaken, semReserved, t.allowDuplicateIDs)
		semTaken[finalPath] = struct{}{}
		idx.semIDByNode[entry.id] = finalPath
		idx.semNodeByID[finalPath] = entry.id
	}
	// Pass 2: synthetic link semantic IDs yield to explicit IDs without duplicateErrors.
	for _, entry := range semEntries {
		if !entry.isSynthetic {
			continue
		}
		if parentFinal := idx.semIDByNode[entry.parentID]; parentFinal != "" {
			candBase := parentFinal + "/" + EscapePathSegment(entry.syntheticSeg)
			finalPath, _ := assignUniqueIDPath(candBase, false, semTaken, semReserved)
			semTaken[finalPath] = struct{}{}
			idx.semIDByNode[entry.id] = finalPath
			idx.semNodeByID[finalPath] = entry.id
		}
	}
}

func (t *treeStore) diffSemIDChanges(prevSemID, nextSemID map[NodeID]string, s *idIndexScratch) {
	for nid, nextID := range nextSemID {
		if prevID, existed := prevSemID[nid]; !existed || prevID != nextID {
			if n := t.arena.resolve(nid); n != nil {
				s.recordSemDirtyNode(t, n)
			}
		}
	}
	for nid := range prevSemID {
		if _, still := nextSemID[nid]; !still {
			if n := t.arena.resolve(nid); n != nil {
				s.recordSemDirtyNode(t, n)
			}
		}
	}
}

func assignUniqueIDPath(rawPath string, isExplicit bool, taken, reserved map[string]struct{}) (finalPath, suffix string) {
	_, used := taken[rawPath]
	if !used && (isExplicit || !containsString(reserved, rawPath)) {
		return rawPath, ""
	}
	for n := 2; ; n++ {
		suf := "#" + strconv.Itoa(n)
		cand := rawPath + suf
		if !containsString(taken, cand) && !containsString(reserved, cand) {
			return cand, suf
		}
	}
}

func (idx *idIndex) assignTrackBPath(entry idEntry, taken, reserved map[string]struct{}, allowDuplicates bool) (finalPath, suffix string) {
	if !containsString(taken, entry.rawPath) {
		return entry.rawPath, ""
	}
	if !allowDuplicates {
		idx.duplicateErrors = append(idx.duplicateErrors, fmt.Errorf("core: duplicate id %q", entry.rawPath))
	}
	return assignUniqueIDPath(entry.rawPath, true, taken, reserved)
}

// computeOverlayInheritedScope computes the semantic ID scope inherited by
// ovNode's content, including any ScopeID or Each row scope declared on ovNode
// itself as well as its ancestors.
func computeOverlayInheritedScope(ovNode *RenderNode) idScope {
	if ovNode == nil {
		return idScope{}
	}
	var stack [16]*RenderNode
	anc := stack[:0]
	for cur := ovNode; cur != nil; cur = cur.parentPtr {
		anc = append(anc, cur)
	}
	var scope idScope
	for _, node := range slices.Backward(anc) {
		if node.cold != nil {
			scope = advanceNodeIDScope(scope, node.cold)
		}
	}
	return scope
}

func collectSemIDEntries(
	n *RenderNode,
	scope idScope,
	parentOpacityZero bool,
	parentSemHidden bool,
	parentExcludeDesc bool,
	entries *[]idEntry,
	reserved map[string]struct{},
) {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
		return
	}
	effOpacityZero := advanceOpacityZero(n, parentOpacityZero)
	effSemHidden := parentSemHidden || nodeSemHidden(n)
	if effOpacityZero || effSemHidden || parentExcludeDesc {
		return
	}
	nodeScope := scope
	if n.cold != nil {
		nodeScope = advanceNodeIDScope(scope, n.cold)
	}
	if parentID, seg, ok := textLinkSyntheticSeg(n); ok {
		*entries = append(*entries, idEntry{
			id:           n.id,
			parentID:     parentID,
			syntheticSeg: seg,
			isSynthetic:  true,
		})
	} else if n.cold != nil && n.cold.explicitID != "" {
		rawPath := joinScopeAndName(nodeScope.prefix, nodeScope.hasScope, n.cold.explicitID)
		reserved[rawPath] = struct{}{}
		*entries = append(*entries, idEntry{
			id:         n.id,
			rawPath:    rawPath,
			bareID:     n.cold.explicitID,
			isExplicit: true,
		})
	}
	if nodeSemPrunesDescendants(n) {
		return
	}
	for _, ch := range n.children {
		collectSemIDEntries(ch, nodeScope, effOpacityZero, effSemHidden, false, entries, reserved)
	}
}

func containsString(set map[string]struct{}, s string) bool {
	_, ok := set[s]
	return ok
}

func collectIDEntries(n *RenderNode, scope idScope, scopeCounts map[string]map[nodeKind]int, entries *[]idEntry, reserved map[string]struct{}) {
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden != 0 {
		return
	}
	if n.isOverlayHost() {
		if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
			return
		}
	}
	nodeScope := scope
	if n.cold != nil {
		nodeScope = advanceNodeIDScope(scope, n.cold)
	}
	if parentID, seg, ok := textLinkSyntheticSeg(n); ok {
		*entries = append(*entries, idEntry{
			id:           n.id,
			parentID:     parentID,
			syntheticSeg: seg,
			isSynthetic:  true,
		})
	} else {
		rawPath, isExplicit := computeNodeRawPath(n, nodeScope, scopeCounts)
		var bareID string
		if isExplicit {
			reserved[rawPath] = struct{}{}
			bareID = n.cold.explicitID
		}
		*entries = append(*entries, idEntry{
			id:         n.id,
			rawPath:    rawPath,
			bareID:     bareID,
			isExplicit: isExplicit,
		})
	}
	for _, ch := range n.children {
		collectIDEntries(ch, nodeScope, scopeCounts, entries, reserved)
	}
}

func advanceNodeIDScope(scope idScope, c *nodeCold) idScope {
	next := scope
	if seg, ok := virtualRowScopeSegment(c.virtualRowKind, c.virtualRowIdx, c.virtualRowKey); ok {
		next.prefix = appendRawScopeSegment(next.prefix, next.hasScope, seg)
		next.hasScope = true
	}
	if c.inEachRow {
		pos := min(max(c.eachRowScopePos, 0), len(c.scopeIDs))
		for _, seg := range c.scopeIDs[:pos] {
			if seg != "" {
				next.prefix, next.hasScope = appendScopeSegment(next.prefix, next.hasScope, seg, false)
			}
		}
		next.prefix, next.hasScope = appendScopeSegment(next.prefix, next.hasScope, c.eachRowKey, true)
		for _, seg := range c.scopeIDs[pos:] {
			if seg != "" {
				next.prefix, next.hasScope = appendScopeSegment(next.prefix, next.hasScope, seg, false)
			}
		}
		return next
	}
	for _, seg := range c.scopeIDs {
		if seg == "" {
			continue
		}
		next.prefix, next.hasScope = appendScopeSegment(next.prefix, next.hasScope, seg, false)
	}
	return next
}

func computeNodeRawPath(n *RenderNode, scope idScope, scopeCounts map[string]map[nodeKind]int) (path string, isExplicit bool) {
	if n.cold != nil && n.cold.explicitID != "" {
		return joinScopeAndName(scope.prefix, scope.hasScope, n.cold.explicitID), true
	}
	scopeKey := ""
	if scope.hasScope {
		// Prefix with NUL so an empty-key Each row never shares counters with the root scope.
		scopeKey = "\x00" + scope.prefix
	}
	counts := scopeCounts[scopeKey]
	if counts == nil {
		counts = make(map[nodeKind]int)
		scopeCounts[scopeKey] = counts
	}
	seq := counts[n.kind]
	counts[n.kind] = seq + 1
	label := "~" + kindTagName(n.kind) + "[" + strconv.Itoa(seq) + "]"
	return joinScopeAndName(scope.prefix, scope.hasScope, label), false
}

func (idx *idIndex) resolveByPath(path string) NodeID {
	if idx == nil {
		return 0
	}
	return idx.idByPath[path]
}

func (idx *idIndex) pathOf(id NodeID) string {
	if idx == nil {
		return ""
	}
	return idx.pathByID[id]
}

type scopedGlobalKey struct {
	hostID NodeID
	key    GlobalKey
}

type textFieldHostEntry struct {
	nodeID  NodeID
	textSub *nodeSubscriber
	selSub  *nodeSubscriber
}

// treeStore owns the live RenderNode arena, root subscription, GlobalKey table,
// external ID index, and scope dependency roots for a single tree instance.
type treeStore struct {
	app                      *App
	win                      *Window
	pipeline                 *framePipeline
	arena                    nodeArena
	layout                   *layout.Tree
	root                     NodeID
	rootSub                  *nodeSubscriber
	globalKeys               map[scopedGlobalKey]NodeID
	overlays                 []NodeID
	overlayPlacedOrder       []NodeID
	overlayHostIDs           []NodeID
	virtualScrollIDs         []NodeID
	pendingCommitEffects     []*effectNode
	frameCandidateEffects    []*effectNode
	drainingCommitEffects    bool
	activeCommitDrain        *commitEffectDrain
	commitDrain              commitEffectDrain
	reactiveTx               frameReactiveTx
	nextOverlayOpenSeq       uint64
	activeModalID            NodeID
	refs                     map[*Ref]NodeID
	scrollControllers        map[*ScrollController]NodeID
	textFieldHosts           map[*TextFieldState]textFieldHostEntry
	overflowRowIDs           []NodeID
	overflowStates           map[*OverflowState]NodeID
	overflowSlotScratch      []overflowSlotMeta
	pinnedRowIDs             []NodeID
	migratedPrevOps          map[NodeID][]migratedPrevOp
	editableNodeCount        int
	textLinkCount            int
	editableNeedsResolve     bool
	imeNeedsResolve          bool
	presentedScale           float32
	verifyWindowActive       bool
	verifyIME                verifyIMESnapshot
	verifySourceTree         *treeStore
	verifyMainToRef          map[NodeID]NodeID
	verifyFocusNodeID        NodeID
	verifyFocusVisible       bool
	focusWithinChain         []NodeID
	verifyNoAnimClock        bool
	verifyInsets             WindowInsets
	verifyMotionMode         platform.MotionMode
	verifyMotionEpoch        motionEpochState
	verifyScale              float32
	verifyScrollbarAutoHide  bool
	verifyScrollbarHover     scrollbarHoverState
	verifyScrollbarDrag      scrollbarDragState
	verifyPreInterruptTarget NodeID
	verifyTextSel            frameTextSelectionInput
	verifyFocusInput         focusSettlementInput
	verifyMainFocusInput     focusSettlementInput
	verifyHasFocusInput      bool
	verifyPreSem             verifyPreSemBaseline
	postFrameReconcileDirty  []postFrameReconcileEntry
	postFrameRootDirty       bool
	ids                      idIndex
	sem                      semExportState
	observers                observerTreeState
	themeDep                 *sourceCore
	layoutDirDep             *sourceCore
	defaultEnvDeps           map[uint32]*sourceCore
	nodeErrors               []error
	fullDirtySeq             uint64
	windowDir                LayoutDirection
	allowDuplicateIDs        bool
	actionsDirty             bool
	anim                     animClockState
	presented                presentedStyleState
	styleTx                  *styleFrameTx
	leafMeasureHook          func(NodeID, layout.Size[float32], layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool)
	beforePaintNode          func(*scene.Scene, *RenderNode)
}

func newTreeStore(app *App) *treeStore {
	if app == nil {
		app = newInitializedApp()
	}
	t := &treeStore{
		app:            app,
		globalKeys:     make(map[scopedGlobalKey]NodeID),
		ids:            idIndex{dirty: true},
		themeDep:       &sourceCore{ownerApp: app},
		layoutDirDep:   &sourceCore{ownerApp: app},
		defaultEnvDeps: make(map[uint32]*sourceCore),
		actionsDirty:   true,
	}
	t.rootSub = &nodeSubscriber{
		tree:   t,
		isRoot: true,
		state:  computedDirty,
	}
	return t
}

func (t *treeStore) effectiveLayoutDir() LayoutDirection {
	if t == nil {
		return LayoutDirectionLeftToRight
	}
	if t.windowDir != LayoutDirectionAutomatic {
		return t.windowDir
	}
	return t.app.LayoutDirection()
}

func (t *treeStore) lookupByID(id string) (NodeID, error) {
	if t == nil {
		return 0, errors.New("core: tree is nil")
	}
	if id == "" {
		return 0, errors.New("core: empty node id")
	}
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	if ids := t.ids.explicitByBareID[id]; len(ids) > 0 {
		if len(ids) > 1 && !t.allowDuplicateIDs {
			return 0, fmt.Errorf("core: ambiguous id %q (%d matching nodes); use InspectPath", id, len(ids))
		}
		return ids[0], nil
	}
	if t.allowDuplicateIDs {
		if nid, ok := t.ids.byDisambigID[id]; ok {
			return nid, nil
		}
	}
	return 0, fmt.Errorf("core: node id %q not found", id)
}

func (t *treeStore) lookupByPath(path string) (NodeID, error) {
	if t == nil {
		return 0, errors.New("core: tree is nil")
	}
	if path == "" {
		return 0, errors.New("core: empty node path")
	}
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	if nid := t.ids.resolveByPath(path); nid != 0 {
		return nid, nil
	}
	return 0, fmt.Errorf("core: node path %q not found", path)
}

func (t *treeStore) explicitDisplayID(n *RenderNode) string {
	if n == nil || n.cold == nil {
		return ""
	}
	if t != nil {
		if d, ok := t.ids.disambigByID[n.id]; ok {
			return d
		}
	}
	return n.cold.explicitID
}

func (t *treeStore) rootNode() *RenderNode {
	if t == nil {
		return nil
	}
	return t.arena.resolve(t.root)
}

func (t *treeStore) baseCx() *Cx {
	return &Cx{
		app:            t.app,
		win:            t.win,
		tree:           t,
		theme:          t.app.Theme(),
		themeDep:       t.themeDep,
		layoutDir:      t.effectiveLayoutDir(),
		layoutDirDep:   t.layoutDirDep,
		defaultEnvDeps: t.defaultEnvDeps,
	}
}

func (t *treeStore) onThemeChanged() {
	if t == nil {
		return
	}
	t.themeDep.notifyChanged()
	if root := t.rootNode(); root != nil {
		root.addInhDirtyMask(inhTheme)
		t.markDirty(root, dirtyStyle|dirtyPaint|dirtySummary)
	}
}

func (t *treeStore) onLayoutDirectionChanged() {
	if t == nil {
		return
	}
	t.layoutDirDep.notifyChanged()
	if root := t.rootNode(); root != nil {
		root.addInhDirtyMask(inhLayoutDir)
		t.markDirty(root, dirtyStyle|dirtyLayout|dirtyPaint|dirtySummary)
	}
}

func (t *treeStore) clearOverlays() {
	if t == nil {
		return
	}
	if len(t.overlays) > 0 {
		t.sem.dirty = true
		t.ids.dirty = true
	}
	t.overlays = nil
	t.overlayPlacedOrder = nil
	t.activeModalID = 0
}

func (t *treeStore) removeOverlayID(id NodeID) {
	if t == nil {
		return
	}
	removed := false
	if idx := slices.Index(t.overlays, id); idx >= 0 {
		copy(t.overlays[idx:], t.overlays[idx+1:])
		t.overlays = t.overlays[:len(t.overlays)-1]
		removed = true
	}
	if idx := slices.Index(t.overlayPlacedOrder, id); idx >= 0 {
		copy(t.overlayPlacedOrder[idx:], t.overlayPlacedOrder[idx+1:])
		t.overlayPlacedOrder = t.overlayPlacedOrder[:len(t.overlayPlacedOrder)-1]
	}
	if t.activeModalID == id {
		t.recomputeActiveModalID()
	}
	if removed {
		t.sem.dirty = true
		t.ids.dirty = true
	}
}

func (t *treeStore) recomputeActiveModalID() {
	var bestID NodeID
	var bestRank uint8
	for _, ovID := range t.overlays {
		ov := t.arena.resolve(ovID).overlayCold()
		if ov != nil && ov.isIndependentModal() && ov.modalRank >= bestRank {
			bestRank = ov.modalRank
			bestID = ovID
		}
	}
	t.activeModalID = bestID
}

func activeModalNode(t *treeStore) *RenderNode {
	if t == nil || !t.activeModalID.Valid() {
		return nil
	}
	n := t.arena.resolve(t.activeModalID)
	if n == nil || n.flags&(flagDead|flagHidden) != 0 {
		return nil
	}
	ov := n.overlayCold()
	if ov == nil || !ov.isIndependentModal() {
		return nil
	}
	return n
}

func activeFaultEscapeCloseNode(t *treeStore) (topModal, closeBtn *RenderNode) {
	topModal = activeModalNode(t)
	if topModal == nil {
		return nil, nil
	}
	ov := topModal.overlayCold()
	if ov == nil || !ov.faultActive {
		return nil, nil
	}
	closeBtn = overlayFaultCloseChild(topModal)
	if closeBtn == nil || closeBtn.flags&(flagDead|flagHidden) != 0 {
		return nil, nil
	}
	return topModal, closeBtn
}

func enclosingOverlay(n *RenderNode) *RenderNode {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			return cur
		}
	}
	return nil
}

func enclosingOverlayID(n *RenderNode) NodeID {
	if ov := enclosingOverlay(n); ov != nil {
		return ov.id
	}
	return 0
}

func outermostOverlay(n *RenderNode) *RenderNode {
	var top *RenderNode
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			top = cur
		}
	}
	return top
}

func nodeDomainOverlayID(n *RenderNode) NodeID {
	if n == nil {
		return 0
	}
	return enclosingOverlayID(n.parentPtr)
}

func outermostDeferredReconcileHost(n *RenderNode) *RenderNode {
	if n == nil {
		return nil
	}
	var top *RenderNode
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isDeferredReconcileHost() {
			top = cur
		}
	}
	return top
}

func enclosingDeferredReconcileHost(n *RenderNode) *RenderNode {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isDeferredReconcileHost() {
			return cur
		}
	}
	return nil
}

func enclosingDeferredReconcileHostID(n *RenderNode) NodeID {
	if host := enclosingDeferredReconcileHost(n); host != nil {
		return host.id
	}
	return 0
}

func nodeDeferredHostID(n *RenderNode) NodeID {
	if n == nil {
		return 0
	}
	return enclosingDeferredReconcileHostID(n.parentPtr)
}

func isDeferredDescendantPreservedByPhase1(st *phase1State, n *RenderNode) bool {
	outer := outermostDeferredReconcileHost(n)
	if outer == nil {
		return false
	}
	_, active := st.activeNodes[outer.id]
	return active
}

func nodeInInactiveOverlay(n *RenderNode) bool {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			if ov := cur.overlayCold(); ov == nil || ov.state != overlayActive {
				return true
			}
		}
	}
	return false
}

func nodeBlockedByOwnOverlay(n *RenderNode) bool {
	ignorePassThrough := false
	for cur := n; cur != nil; cur = cur.parentPtr {
		if !cur.isOverlayHost() {
			continue
		}
		ov := cur.overlayCold()
		if ov == nil || ov.state != overlayActive {
			return true
		}
		if ov.spec.passThrough && !ignorePassThrough {
			return true
		}
		if ov.isIndependentModal() {
			ignorePassThrough = true
		}
	}
	return false
}

func nodeBlockedByOverlay(t *treeStore, n *RenderNode) bool {
	return nodeBlockedByOwnOverlay(n) || nodeBlockedByModalOverlay(t, n)
}

func isSameLayerDescendantOrSelf(n, ancestor *RenderNode) bool {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur == ancestor {
			return true
		}
		if cur.isOverlayHost() {
			return false
		}
	}
	return false
}

func toOverlayDirtyFlags(flags dirtyFlags) overlayDirtyFlags {
	var out overlayDirtyFlags
	if flags&dirtyReconcile != 0 {
		out |= ovDirtyContent
	}
	if flags&subDirtyReconcile != 0 {
		out |= ovDirtySubReconcile
	}
	if flags&(dirtyStyle|subDirtyStyle) != 0 {
		out |= ovDirtyStyle
	}
	if flags&(dirtyLayout|subDirtyLayout) != 0 {
		out |= ovDirtyLayout
	}
	if flags&(dirtySummary|subDirtySummary) != 0 {
		out |= ovDirtySummary
	}
	if flags&(dirtyPaint|subDirtyPaint) != 0 {
		out |= ovDirtyPaint
	}
	if flags&(dirtySemantics|subDirtySemantics) != 0 {
		out |= ovDirtySemantics
	}
	if flags&subDirtyCanvasCheck != 0 {
		out |= ovDirtySubPaint
	}
	if flags&(dirtyPostLayout|subDirtyPostLayout) != 0 {
		out |= ovDirtyPostLayout
	}
	return out
}

func isActiveVisibleOverlayHost(n *RenderNode) (*overlayCold, bool) {
	if !n.isOverlayHost() || n.flags&flagHidden != 0 {
		return nil, false
	}
	ov := n.overlayCold()
	if ov == nil || ov.state != overlayActive {
		return nil, false
	}
	return ov, true
}

func applyOverlayDirtyFlags(host *RenderNode, ovFlags overlayDirtyFlags) (hasNonSem bool) {
	nonSem := ovFlags &^ ovDirtySemantics
	if ov := host.overlayCold(); ov != nil {
		if nonSem != 0 {
			ov.ovDirty |= nonSem
		}
		if ovFlags&ovDirtySemantics != 0 && host.flags&flagHidden == 0 && ov.state == overlayActive {
			ov.ovDirty |= ovDirtySemantics
		}
	}
	return nonSem != 0
}

func (t *treeStore) hasDirtyOverlaySemantics() bool {
	if t == nil || len(t.overlays) == 0 {
		return false
	}
	for _, id := range t.overlays {
		ovNode := t.arena.resolve(id)
		if ov, ok := isActiveVisibleOverlayHost(ovNode); ok && ov.ovDirty&ovDirtySemantics != 0 {
			return true
		}
	}
	return false
}

// markSemanticsDirtyOnly propagates semantic dirty flags without touching
// ids.dirty, fullDirtySeq, or subDirtyOverlay so Track B bidirectional diffing
// never triggers self-exciting loops or irrelevant Phase 3c overlay relayouts.
func (t *treeStore) markSemanticsDirtyOnly(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		if ov, ok := isActiveVisibleOverlayHost(n); ok {
			ov.ovDirty |= ovDirtySemantics
		}
		return
	}
	n.dirty |= dirtySemantics
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if p.isOverlayHost() {
			if ov, ok := isActiveVisibleOverlayHost(p); ok {
				ov.ovDirty |= ovDirtySemantics
			}
			return
		}
		if p.dirty&subDirtySemantics != 0 {
			return
		}
		p.dirty |= subDirtySemantics
	}
}

func toOverlayNonStyleDirtyFlags(flags dirtyFlags) overlayDirtyFlags {
	return toOverlayDirtyFlags(flags &^ (dirtyStyle | subDirtyStyle))
}

func (t *treeStore) markOverlaySubDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	for p := n; p != nil; p = p.parentPtr {
		if p.dirty&subDirtyOverlay != 0 {
			return
		}
		p.dirty |= subDirtyOverlay
	}
}

func (t *treeStore) markScrollOffsetDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	t.fullDirtySeq++
	if t.canDeliverObservers() && len(t.observers.active) > 0 {
		t.observers.dirty = true
	}
	n.dirty |= dirtySummary | dirtyPaint
	bubble := subDirtySummary | subDirtyPaint
	if n.kind == kindVirtualScroll {
		if vc := n.virtualCold(); vc != nil {
			vc.vsDirty |= vsDirtyStyleLayout
		}
		n.dirty |= dirtyPostLayout
		bubble |= subDirtyPostLayout
	}
	crossedOverlay := n.isOverlayHost()
	if crossedOverlay {
		if ov := n.overlayCold(); ov != nil {
			ov.ovDirty |= ovDirtySummary | ovDirtyPaint
		}
		n.dirty |= subDirtyOverlay
		bubble = subDirtyOverlay
	}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if !crossedOverlay {
			if sc := p.scrollCold(); sc != nil {
				sc.invalidateContentCache()
			}
		}
		if p.isOverlayHost() {
			crossedOverlay = true
			if ov := p.overlayCold(); ov != nil {
				ov.ovDirty |= toOverlayDirtyFlags(bubble)
			}
			bubble = subDirtyOverlay
		}
		if p.kind == kindVirtualScroll && bubble&subDirtyPostLayout != 0 {
			if vc := p.virtualCold(); vc != nil {
				vc.vsDirty |= vsDirtyStyleLayout
			}
		}
		missing := bubble &^ p.dirty
		if missing == 0 {
			if crossedOverlay {
				return
			}
			continue
		}
		p.dirty |= missing
	}
}

func (t *treeStore) markDirty(n *RenderNode, flags dirtyFlags) {
	if n == nil || flags == 0 || n.flags&flagDead != 0 {
		return
	}
	const logicalDirtyFlags = dirtyReconcile | dirtyLayout | dirtySummary | dirtySemantics | dirtyPostLayout
	const scrollCacheDirtyFlags = dirtyReconcile | subDirtyReconcile | dirtyLayout | subDirtyLayout | dirtySummary | subDirtySummary | dirtyPostLayout | subDirtyPostLayout
	const virtualAbsorbedBubble = subDirtyReconcile | subDirtyStyle | subDirtyLayout
	if flags&logicalDirtyFlags != 0 {
		t.fullDirtySeq++
	}
	if flags&dirtyLayout != 0 {
		if sc := n.scrollCold(); sc != nil {
			sc.invalidateContentCache()
		}
	}
	invalidatesScrollCache := flags&scrollCacheDirtyFlags != 0
	crossedOverlay := n.isOverlayHost()
	var bubble dirtyFlags
	if n.isOverlayHost() {
		stylePart := flags & (dirtyStyle | subDirtyStyle)
		if stylePart != 0 {
			n.dirty |= stylePart
			bubble |= subDirtyStyle
		}
		ovFlags := toOverlayNonStyleDirtyFlags(flags)
		hasNonSem := applyOverlayDirtyFlags(n, ovFlags)
		if hasNonSem || flags&subDirtyOverlay != 0 {
			n.dirty |= subDirtyOverlay
			bubble |= subDirtyOverlay
		}
	} else {
		n.dirty |= flags
		if n.kind == kindVirtualScroll && flags&(dirtyPostLayout|subDirtyPostLayout) != 0 {
			if vc := n.virtualCold(); vc != nil && vc.vsDirty == 0 {
				vc.vsDirty |= vsDirtyStyleLayout
			}
		}
		bubble = subDirtyBubbleMask(flags)
	}
	if bubble == 0 {
		return
	}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if !crossedOverlay && invalidatesScrollCache {
			if sc := p.scrollCold(); sc != nil {
				sc.invalidateContentCache()
			}
		}
		if p.kind == kindVirtualScroll {
			bubble = absorbVirtualScrollBubble(p, flags, bubble, virtualAbsorbedBubble)
		}
		if p.isOverlayHost() {
			crossedOverlay = true
			ovFlags := toOverlayDirtyFlags(bubble)
			hasNonSem := applyOverlayDirtyFlags(p, ovFlags)
			if !hasNonSem && bubble&subDirtyOverlay == 0 {
				return
			}
			bubble = subDirtyOverlay
		}
		missing := bubble &^ p.dirty
		if missing == 0 {
			if crossedOverlay || !invalidatesScrollCache {
				return
			}
			continue
		}
		p.dirty |= missing
	}
}

func subDirtyBubbleMask(flags dirtyFlags) dirtyFlags {
	var bubble dirtyFlags
	if flags&(dirtyReconcile|subDirtyReconcile) != 0 {
		bubble |= subDirtyReconcile
	}
	if flags&(dirtyStyle|subDirtyStyle) != 0 {
		bubble |= subDirtyStyle
	}
	if flags&(dirtyLayout|subDirtyLayout) != 0 {
		bubble |= subDirtyLayout
	}
	if flags&(dirtyPaint|subDirtyPaint) != 0 {
		bubble |= subDirtyPaint
	}
	if flags&(dirtySummary|subDirtySummary) != 0 {
		bubble |= subDirtySummary
	}
	if flags&(dirtySemantics|subDirtySemantics) != 0 {
		bubble |= subDirtySemantics
	}
	if flags&subDirtyOverlay != 0 {
		bubble |= subDirtyOverlay
	}
	if flags&subDirtyCanvasCheck != 0 {
		bubble |= subDirtyCanvasCheck
	}
	if flags&(dirtyPostLayout|subDirtyPostLayout) != 0 {
		bubble |= subDirtyPostLayout
	}
	return bubble
}

func absorbVirtualScrollBubble(host *RenderNode, srcFlags, bubble, absorbedMask dirtyFlags) dirtyFlags {
	absorbed := bubble & absorbedMask
	if absorbed == 0 {
		if bubble&subDirtyPostLayout != 0 {
			if vc := host.virtualCold(); vc != nil {
				vc.vsDirty |= vsDirtyStyleLayout
			}
		}
		return bubble
	}
	kept := bubble &^ absorbedMask
	var vsMask virtualDirtyFlags
	if absorbed&subDirtyReconcile != 0 || srcFlags&(dirtyReconcile|subDirtyReconcile) != 0 {
		vsMask |= vsDirtyBuild
	}
	if absorbed&(subDirtyStyle|subDirtyLayout) != 0 || bubble&subDirtyPostLayout != 0 {
		vsMask |= vsDirtyStyleLayout
	}
	if vsMask != 0 {
		if vc := host.virtualCold(); vc != nil {
			vc.vsDirty |= vsMask
		}
	}
	if absorbed&(subDirtyStyle|subDirtyLayout) != 0 || srcFlags&dirtyReconcile != 0 {
		host.dirty |= dirtyPostLayout
	}
	return kept | subDirtyPostLayout
}

func subtreeSubscriberDirtyFlag(kind subscriberKind) dirtyFlags {
	if kind == subVirtualRow {
		return dirtyPostLayout
	}
	return dirtyReconcile
}

func isDescendantOrSelf(n, ancestor *RenderNode) bool {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur == ancestor {
			return true
		}
	}
	return false
}

func (t *treeStore) markDepSubscribersInSubtree(ancestor *RenderNode, dep *sourceCore) {
	if t == nil || ancestor == nil || dep == nil {
		return
	}
	root := t.rootNode()
	dep.subs.forEach(func(sub subscriber) {
		t.invalidateSubtreeSubscriber(ancestor, root, sub)
	})
}

func (t *treeStore) invalidateSubtreeSubscriber(ancestor, root *RenderNode, sub subscriber) {
	switch s := sub.(type) {
	case *nodeSubscriber:
		if s == nil || s.tree != t {
			return
		}
		if s.isRoot {
			if ancestor == root {
				s.state = computedDirty
				t.fullDirtySeq++
			}
			return
		}
		if target := t.arena.resolve(s.nodeID); target != nil && isDescendantOrSelf(target, ancestor) {
			s.state = computedDirty
			if s.kind == subVirtualRow {
				t.markVirtualRowSubDirty(target, true)
			} else {
				t.markDirty(target, subtreeSubscriberDirtyFlag(s.kind))
			}
		}
	case *effectNode:
		if s == nil || !s.isEligibleForInvalidation() {
			return
		}
		slot, ok := s.scope.(*componentSlot)
		if !ok || slot == nil || slot.ownerTree != t {
			return
		}
		target := t.arena.resolve(slot.ownerNodeID)
		if target == nil || !isDescendantOrSelf(target, ancestor) {
			return
		}
		t.invalidateTreeEffect(s)
	default:
	}
}

func (t *treeStore) findEnvDep(parent *envScope, keyID uint32) *sourceCore {
	for s := parent; s != nil; s = s.parent {
		if s.keyID == keyID {
			return s.dep
		}
	}
	switch keyID {
	case controlSizeEnvKey.id:
		return t.app.ensureControlSizeDep()
	case componentStylesEnvKey.id:
		return t.app.ensureComponentStylesDep()
	default:
		return t.defaultEnvDeps[keyID]
	}
}

func collectSubtreeSlotsPostOrder(n *RenderNode, out *[]*RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	for _, ch := range slices.Backward(n.children) {
		collectSubtreeSlotsPostOrder(ch, out)
	}
	if n.cold != nil && n.cold.comp != nil {
		*out = append(*out, n)
	}
}

func (t *treeStore) removeOverflowRowID(id NodeID) {
	if t == nil || len(t.overflowRowIDs) == 0 {
		return
	}
	// Linear scan + swap-remove: O(R) where R is the number of active OverflowRow nodes.
	idx := slices.Index(t.overflowRowIDs, id)
	if idx < 0 {
		return
	}
	last := len(t.overflowRowIDs) - 1
	t.overflowRowIDs[idx] = t.overflowRowIDs[last]
	t.overflowRowIDs = t.overflowRowIDs[:last]
}

func (t *treeStore) removePinnedRowID(id NodeID) {
	if t == nil || len(t.pinnedRowIDs) == 0 {
		return
	}
	idx := slices.Index(t.pinnedRowIDs, id)
	if idx < 0 {
		return
	}
	last := len(t.pinnedRowIDs) - 1
	t.pinnedRowIDs[idx] = t.pinnedRowIDs[last]
	t.pinnedRowIDs = t.pinnedRowIDs[:last]
}

func (t *treeStore) overflowStateOwnerConflict(s *OverflowState) bool {
	if s == nil || s.ownerTree == nil || s.ownerTree == t {
		return false
	}
	return t.verifySourceTree == nil || s.ownerTree != t.verifySourceTree
}

func (t *treeStore) refOwnerConflict(r *Ref) bool {
	if r == nil || r.ownerTree == nil || r.ownerTree == t {
		return false
	}
	return t.verifySourceTree == nil || r.ownerTree != t.verifySourceTree
}

// commitRefs is the sole authoritative mutator of treeStore.refs and Ref bindings.
// Verification arenas and VerifyReadOnly passes never write external Ref state.
func (t *treeStore) commitRefs(nextRefs map[*Ref]NodeID) {
	if t == nil || (len(t.refs) == 0 && len(nextRefs) == 0) {
		return
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	for r, oldID := range t.refs {
		if _, stillHere := nextRefs[r]; !stillHere && writeExternal && r.ownerTree == t && r.boundNode == oldID {
			r.unbind()
		}
	}
	if writeExternal {
		for r, newID := range nextRefs {
			r.bindToTree(t, newID)
		}
	}
	if len(nextRefs) == 0 {
		t.refs = nil
		return
	}
	t.refs = nextRefs
}

func (t *treeStore) commitStagedRefs(staged *map[*Ref]NodeID) {
	if t == nil || staged == nil || (len(t.refs) == 0 && len(*staged) == 0) {
		return
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	for r, oldID := range t.refs {
		if _, stillHere := (*staged)[r]; !stillHere && writeExternal && r.ownerTree == t && r.boundNode == oldID {
			r.unbind()
		}
	}
	if writeExternal {
		for r, newID := range *staged {
			r.bindToTree(t, newID)
		}
	}
	if len(*staged) == 0 {
		if t.refs != nil {
			clear(t.refs)
			if *staged == nil {
				*staged = t.refs
			}
			t.refs = nil
		}
		return
	}
	t.refs, *staged = *staged, t.refs
	clear(*staged)
}

func (t *treeStore) pruneDeadRefs() {
	if t == nil || len(t.refs) == 0 {
		return
	}
	var next map[*Ref]NodeID
	for r, id := range t.refs {
		if n := t.arena.resolve(id); n == nil || nodeRef(n) != r {
			continue
		}
		if next == nil {
			next = make(map[*Ref]NodeID, len(t.refs))
		}
		next[r] = id
	}
	if len(next) == len(t.refs) {
		return
	}
	t.commitRefs(next)
}

func (t *treeStore) hostsLiveTextFieldState(s *TextFieldState) (NodeID, *RenderNode, bool) {
	if t == nil || s == nil {
		return 0, nil, false
	}
	entry, ok := t.textFieldHosts[s]
	if !ok {
		return 0, nil, false
	}
	n := t.arena.resolve(entry.nodeID)
	if n == nil || n.flags&flagDead != 0 || nodeTextFieldState(n) != s {
		return 0, nil, false
	}
	// An aborted reconcile can detach a host before it is marked dead.
	if t.win != nil && t.win.pipeline != nil && t.win.pipeline.pendingBindingsSync {
		attached := false
		t.walkLiveEditables(func(_ *editableCold, _ *treeStore, live *RenderNode) {
			attached = attached || live == n
		})
		if !attached {
			return 0, nil, false
		}
	}
	return entry.nodeID, n, true
}

func (t *treeStore) textFieldStateOwnerConflict(s *TextFieldState) bool {
	if s == nil || s.ownerApp == nil || s.ownerApp == t.app {
		// Still check whether another live window/tree in the same App already hosts s.
		if s == nil || s.ownerApp == nil || t == nil {
			return false
		}
		for _, w := range s.ownerApp.windows {
			if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
				continue
			}
			other := w.pipeline.tree
			if other == t || other == t.verifySourceTree {
				continue
			}
			if _, _, ok := other.hostsLiveTextFieldState(s); ok {
				return true
			}
		}
		return false
	}
	return true
}

func nodeTextFieldState(n *RenderNode) *TextFieldState {
	if n == nil || n.kind != kindEditableText || n.cold == nil || n.cold.editable == nil {
		return nil
	}
	return n.cold.editable.state
}

// commitTextFieldHosts is the sole authoritative mutator of
// treeStore.textFieldHosts and TextFieldState node subscriptions.
// Phase 1 unsubscribes via oldEntry.textSub/selSub without relying on
// arena.resolve, and clears committedState on surviving nodes before phase 2
// rebinds so same-frame S1 <-> S2 swaps always succeed cleanly.
func (t *treeStore) commitTextFieldHosts(nextStates map[*TextFieldState]NodeID) {
	if t == nil || (len(t.textFieldHosts) == 0 && len(nextStates) == 0) {
		return
	}
	if len(t.textFieldHosts) == len(nextStates) {
		unchanged := true
		for st, newID := range nextStates {
			oldEntry, ok := t.textFieldHosts[st]
			if !ok || oldEntry.nodeID != newID {
				unchanged = false
				break
			}
		}
		if unchanged {
			return
		}
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	// Phase 1: unsubscribe removed or moved entries without relying on arena.resolve,
	// and clear committedState on surviving nodes so same-frame S1 <-> S2 swaps work.
	for st, oldEntry := range t.textFieldHosts {
		if newID, keep := nextStates[st]; keep && newID == oldEntry.nodeID {
			continue
		}
		if writeExternal {
			st.breakUndoCoalescing()
			if oldEntry.textSub != nil {
				st.textDep.src.subs.remove(oldEntry.textSub)
			}
			if oldEntry.selSub != nil {
				st.selDep.src.subs.remove(oldEntry.selSub)
			}
		}
		if oldNode := t.arena.resolve(oldEntry.nodeID); oldNode != nil && oldNode.cold != nil && oldNode.cold.editable != nil {
			if oldNode.cold.editable.committedState == st {
				oldNode.cold.editable.committedState = nil
			}
		}
	}
	if len(nextStates) == 0 {
		t.textFieldHosts = nil
		return
	}
	// Phase 2: retain unchanged entries and subscribe newly bound or moved ones.
	nextHosts := make(map[*TextFieldState]textFieldHostEntry, len(nextStates))
	for st, newID := range nextStates {
		if oldEntry, ok := t.textFieldHosts[st]; ok && oldEntry.nodeID == newID {
			nextHosts[st] = oldEntry
			continue
		}
		entry := textFieldHostEntry{nodeID: newID}
		if writeExternal {
			st.initDeps()
			st.bindApp(t.app, "EditableText")
			entry.textSub = &nodeSubscriber{
				tree:   t,
				nodeID: newID,
				kind:   subEditableText,
				state:  computedClean,
			}
			entry.selSub = &nodeSubscriber{
				tree:   t,
				nodeID: newID,
				kind:   subEditableSelection,
				state:  computedClean,
			}
			st.textDep.src.subs.add(entry.textSub)
			st.selDep.src.subs.add(entry.selSub)
			if newNode := t.arena.resolve(newID); newNode != nil && newNode.cold != nil && newNode.cold.editable != nil {
				newNode.cold.editable.committedState = st
			}
		}
		nextHosts[st] = entry
	}
	t.textFieldHosts = nextHosts
}

// validateTextFieldHostAppOwnership verifies cross-App ownership before PONR
// without mutating any external TextFieldState field (no initDeps/bindApp).
func (t *treeStore) validateTextFieldHostAppOwnership(nextStates map[*TextFieldState]NodeID) {
	if t == nil || len(nextStates) == 0 {
		return
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	if !writeExternal || t.app == nil {
		return
	}
	for st, newID := range nextStates {
		if oldEntry, ok := t.textFieldHosts[st]; ok && oldEntry.nodeID == newID {
			continue
		}
		checkOwnerMatch(st.ownerApp, t.app, "EditableText")
	}
}

func (t *treeStore) textFieldHostsEqual(nextStates map[*TextFieldState]NodeID) bool {
	if len(t.textFieldHosts) != len(nextStates) {
		return false
	}
	for st, newID := range nextStates {
		oldEntry, ok := t.textFieldHosts[st]
		if !ok || oldEntry.nodeID != newID {
			return false
		}
	}
	return true
}

// stageTextFieldHosts pre-allocates subscriber structs before PONR without
// mutating external TextFieldState objects (st.initDeps/bindApp run after PONR).
func (t *treeStore) stageTextFieldHosts(nextStates map[*TextFieldState]NodeID, nextHosts *map[*TextFieldState]textFieldHostEntry) (changed bool) {
	if t == nil || nextHosts == nil {
		return false
	}
	if (len(t.textFieldHosts) == 0 && len(nextStates) == 0) || t.textFieldHostsEqual(nextStates) {
		clear(*nextHosts)
		return false
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	clear(*nextHosts)
	if len(nextStates) == 0 {
		return true
	}
	if *nextHosts == nil {
		*nextHosts = make(map[*TextFieldState]textFieldHostEntry, len(nextStates))
	}
	for st, newID := range nextStates {
		if oldEntry, ok := t.textFieldHosts[st]; ok && oldEntry.nodeID == newID {
			(*nextHosts)[st] = oldEntry
			continue
		}
		entry := textFieldHostEntry{nodeID: newID}
		if writeExternal {
			entry.textSub = &nodeSubscriber{
				tree:   t,
				nodeID: newID,
				kind:   subEditableText,
				state:  computedClean,
			}
			entry.selSub = &nodeSubscriber{
				tree:   t,
				nodeID: newID,
				kind:   subEditableSelection,
				state:  computedClean,
			}
		}
		(*nextHosts)[st] = entry
	}
	return true
}

func (t *treeStore) commitStagedTextFieldHosts(stagedStates *map[*TextFieldState]NodeID, stagedHosts *map[*TextFieldState]textFieldHostEntry) {
	if t == nil || stagedStates == nil || stagedHosts == nil {
		return
	}
	nextStates := *stagedStates
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	for st, oldEntry := range t.textFieldHosts {
		if newID, keep := nextStates[st]; keep && newID == oldEntry.nodeID {
			continue
		}
		if writeExternal {
			st.breakUndoCoalescing()
			if oldEntry.textSub != nil {
				st.textDep.src.subs.remove(oldEntry.textSub)
			}
			if oldEntry.selSub != nil {
				st.selDep.src.subs.remove(oldEntry.selSub)
			}
		}
		if oldNode := t.arena.resolve(oldEntry.nodeID); oldNode != nil && oldNode.cold != nil && oldNode.cold.editable != nil {
			if oldNode.cold.editable.committedState == st {
				oldNode.cold.editable.committedState = nil
			}
		}
	}
	if len(nextStates) == 0 {
		if t.textFieldHosts != nil {
			clear(t.textFieldHosts)
			if *stagedHosts == nil {
				*stagedHosts = t.textFieldHosts
			}
			t.textFieldHosts = nil
		}
		return
	}
	for st, entry := range *stagedHosts {
		if oldEntry, ok := t.textFieldHosts[st]; ok && oldEntry.nodeID == entry.nodeID {
			continue
		}
		if writeExternal {
			st.initDeps()
			st.bindApp(t.app, "EditableText")
			st.textDep.src.subs.add(entry.textSub)
			st.selDep.src.subs.add(entry.selSub)
			if newNode := t.arena.resolve(entry.nodeID); newNode != nil && newNode.cold != nil && newNode.cold.editable != nil {
				newNode.cold.editable.committedState = st
			}
		}
	}
	t.textFieldHosts, *stagedHosts = *stagedHosts, t.textFieldHosts
	clear(*stagedHosts)
}

func (t *treeStore) pruneDeadTextFieldHosts() {
	t.pruneTextFieldHosts(false)
}

// pruneDeadNodeTextFieldHosts drops only entries whose host RenderNode is dead,
// preserving committed subscriptions of live nodes whose in-place state swap
// unwound before PONR.
func (t *treeStore) pruneDeadNodeTextFieldHosts() {
	t.pruneTextFieldHosts(true)
}

func (t *treeStore) pruneTextFieldHosts(keepLiveSwap bool) {
	if t == nil || len(t.textFieldHosts) == 0 {
		return
	}
	var next map[*TextFieldState]NodeID
	for st, entry := range t.textFieldHosts {
		n := t.arena.resolve(entry.nodeID)
		if n == nil || (!keepLiveSwap && nodeTextFieldState(n) != st) {
			continue
		}
		if next == nil {
			next = make(map[*TextFieldState]NodeID, len(t.textFieldHosts))
		}
		next[st] = entry.nodeID
	}
	if len(next) == len(t.textFieldHosts) {
		return
	}
	t.commitTextFieldHosts(next)
}

func markNodeDead(t *treeStore, n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if t.canRecordAnimState() {
		t.anim.clearNode(n.id)
		delete(t.presented.prevMap, n.id)
	}
	if t.isLiveAnimTree() && t.win != nil {
		t.win.timers.cancelByOwner(n.id)
		t.win.timers.cancelInternalByOwner(n.id)
		t.win.async.cancelByOwner(n.id)
		t.win.app.cancelSystemOpsByOwner(t.win, n.id)
		t.win.cancelFilePanelsByOwnerNode(n.id)
		t.win.onNodeDeadExternalDragOut(n.id)
	}
	delete(t.sem.relationHosts, n.id)
	delete(t.migratedPrevOps, n.id)
	if n.layoutID != invalidLayoutID {
		if t.layout != nil {
			t.layout.Remove(n.layoutID)
		}
		n.layoutID = invalidLayoutID
	}
	if n.kind == kindOverlay {
		t.removeOverlayHostID(n.id)
		t.removeOverlayID(n.id)
	}
	if n.kind == kindVirtualScroll {
		t.removeVirtualScrollID(n.id)
	}
	if n.kind == kindEditableText {
		t.editableNodeCount--
	}
	if n.kind == kindTextLink {
		t.textLinkCount--
	}
	if n.kind == kindOverflowRow {
		t.removeOverflowRowID(n.id)
	}
	if n.kind == kindPinnedRow {
		t.removePinnedRowID(n.id)
	}
	if c := n.cold; c != nil {
		if c.text != nil {
			c.text.rich = nil
		}
		c.textLink = nil
		if c.editable != nil {
			c.editable.clearLayoutCache()
			c.editable.leaf = nil
			c.editable.committedState = nil
			c.editable = nil
		}
		if c.globalKey.Valid() {
			sgk := scopedGlobalKey{hostID: nodeDeferredHostID(n), key: c.globalKey}
			if t.globalKeys[sgk] == n.id {
				delete(t.globalKeys, sgk)
			}
		}
		// Never mutate t.refs or external *Ref here; commitRefs owns all Ref unbinds.
		c.ref = nil
		if c.buildSub != nil {
			c.buildSub.clearDeps()
			c.buildSub = nil
		}
		if c.dynStyle != nil {
			if c.dynStyle.paintSub != nil {
				c.dynStyle.paintSub.clearDeps()
				c.dynStyle.paintSub = nil
			}
			c.dynStyle = nil
		}
		if c.canvas != nil {
			if c.canvas.sub != nil {
				c.canvas.sub.clearDeps()
				c.canvas.sub = nil
			}
			c.canvas = nil
		}
		if c.comp != nil {
			c.comp.ownerTree = nil
			c.comp.ownerNodeID = 0
		}
		clear(c.envScopes)
		c.envScopes = nil
		c.theme = nil
		c.anim = nil
		clear(c.eachMap)
		c.eachMap = nil
		c.boundary = nil
		if c.overlay != nil {
			c.overlay.invalidateDismissTickets()
			c.overlay.layoutErr = nil
			c.overlay = nil
		}
		if interactHasActions(c.interact) {
			t.actionsDirty = true
		}
		c.interact = nil
		c.roving = nil
		c.semantics = nil
		if c.scroll != nil || c.pinnedRow != nil {
			freezePrevProjectionForDeadSource(t, n)
		}
		if c.scroll != nil {
			if c.scroll.contentLayoutID != invalidLayoutID && t.layout != nil {
				t.layout.Remove(c.scroll.contentLayoutID)
			}
			c.scroll.contentLayoutID = invalidLayoutID
			c.scroll = nil
		}
		if c.virtual != nil {
			c.virtual.teardownOnDead(t)
			c.virtual = nil
		}
		// Never mutate t.overflowStates or external *OverflowState here; commit/unwind/close owns unbinds.
		c.overflow = nil
		c.pinnedRow = nil
		if c.observer != nil {
			retireNodeObserver(t, n)
		}
	}
	delete(t.sem.cache, n.id)
	n.children = nil
	t.arena.markDead(n)
}

func markSubtreeDead(t *treeStore, n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	for _, ch := range slices.Backward(n.children) {
		markSubtreeDead(t, ch)
	}
	markNodeDead(t, n)
}

func enclosingVirtualScrollInDomain(n *RenderNode) *RenderNode {
	if n == nil {
		return nil
	}
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.kind == kindVirtualScroll {
			return cur
		}
	}
	return nil
}

func (t *treeStore) buildNodeCx(n *RenderNode, baseCx *Cx) *Cx {
	if n == nil {
		return baseCx
	}
	var stack [16]*RenderNode
	anc := stack[:0]
	for cur := n; cur != nil; cur = cur.parentPtr {
		anc = append(anc, cur)
	}
	cx := baseCx
	for _, ancNode := range slices.Backward(anc) {
		cx = childCxForNode(cx, ancNode)
	}
	if cx != nil {
		cp := *cx
		cp.nodeID = n.id
		return &cp
	}
	return nil
}

func classifyUnmountSlot(n *RenderNode, unmountSlots, discardSlots *[]*componentSlot) {
	if n == nil || n.cold == nil || n.cold.comp == nil {
		return
	}
	if n.flags&flagMounted != 0 {
		n.flags &^= flagMounted
		*unmountSlots = append(*unmountSlots, n.cold.comp)
		return
	}
	*discardSlots = append(*discardSlots, n.cold.comp)
}

func commitReconcileLifecycle(t *treeStore, st *phase1State, baseCx *Cx) {
	if t == nil || st == nil {
		return
	}
	if len(st.pendingUnmount) == 0 && len(st.pendingMount) == 0 && !t.ids.dirty && !t.hasPendingCommitEffects() {
		t.arena.drainPendingFree(nil)
		return
	}
	var unmountSlots, discardSlots []*componentSlot
	for _, u := range st.pendingUnmount {
		if u == nil || u.flags&flagDead != 0 {
			continue
		}
		classifyUnmountSlot(u, &unmountSlots, &discardSlots)
		markNodeDead(t, u)
	}
	st.pendingUnmount = st.pendingUnmount[:0]
	t.arena.drainPendingFree(nil)
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	if t.app != nil && t.app.activeReactiveTx != nil {
		panic("core: frame reactive tx must be committed or rolled back before commitReconcileLifecycle")
	}

	t.app.withPhase(phaseDraining, func() {
		drain := t.beginCommitEffectDrain()
		drain.attach()
		drainCompleted := false
		defer drain.finish(&drainCompleted)

		discardPanic := runSlotDiscardsCollectPanic(discardSlots)
		unmountPanic := runComponentUnmountsCollectPanic(t.app, unmountSlots)
		if merged := mergePanic(discardPanic, unmountPanic); merged != nil {
			panic(merged)
		}
		for _, n := range st.pendingMount {
			if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.comp == nil {
				continue
			}
			nodeCx := t.buildNodeCx(n, baseCx)
			n.flags |= flagMounted
			n.cold.comp.commitMount(nodeCx)
		}
		st.pendingMount = st.pendingMount[:0]
		t.runCommitEffectBatch(drain, baseCx)
		drainCompleted = true
	})
}
