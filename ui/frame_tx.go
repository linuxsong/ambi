package ui

import (
	"fmt"
	"slices"
)

// candidateFocusSnapshot captures the window's pre-candidate focus state and
// deduplicates build-time layer dismissals so a failed full build can restore
// focus cleanly without mutating committed dismissal state.
type candidateFocusSnapshot struct {
	saved        bool
	focus        string
	focusBefore  string
	focusVisible bool
	focusWant    string
	revealFocus  bool
	addedDismiss []*node
}

func (s *candidateFocusSnapshot) clearFocusFields() {
	s.saved = false
	s.focus = ""
	s.focusBefore = ""
	s.focusVisible = false
	s.focusWant = ""
	s.revealFocus = false
}

func (s *candidateFocusSnapshot) clearAddedDismiss() {
	if len(s.addedDismiss) != 0 {
		clear(s.addedDismiss)
		s.addedDismiss = s.addedDismiss[:0]
	}
}

func (s *candidateFocusSnapshot) reset() {
	s.clearFocusFields()
	s.clearAddedDismiss()
}

type pendingStyleWatchOp struct {
	st *elemState
	nb *nodeBuild // nil sentinel clears the watch
}

const (
	pendingStyleIdxShrinkThreshold = 256
	frameTxSliceShrinkMax          = 32768
	frameTxMapShrinkMax            = 16384
	frameTxCompsPoolMax            = 16384
	resetViewLinearLimit           = 8
)

type viewEntrySnap struct {
	el            Element
	scope         string
	readDirection LayoutDirection
	direction     LayoutDirection
	windowDeps    viewWindowDeps
	dirty         bool
	readFlags     viewReadFlags
	themeSnapshot *Theme
	rendered      uint64
	output        uint64
	nodes         nodeHint
}

type savedViewOp struct {
	entry *viewEntry
	snap  viewEntrySnap
}

type freshStateRecord struct {
	id string
	st *elemState
}

type savedTwinEntry struct {
	existed bool
	prev    notifyTwin
}

type savedViewCompsEntry struct {
	owner        *viewEntry
	origComps    map[Element]builtComponent
	origChildren map[uint64]map[Element]struct{}
}

type compWriteOp struct {
	use     componentUse
	prevIdx int32 // -1 means the entry did not exist before this write
}

type pendingComponentChild struct {
	owner  *viewEntry
	output uint64
	child  Element
}

type retiredOutputKey struct {
	owner  *viewEntry
	output uint64
}

type noBuildOuterOp struct {
	use    componentUse
	outer  *viewBuildCache
	output uint64
}

type noBuildKeptKey struct {
	use    componentUse
	output uint64
}

type componentSiteBackup struct {
	site  componentSite
	alias *componentSite
}

// frameTx holds uncommitted per-build-attempt candidate state that must stay
// isolated from committed window state until Boundary 1 reconciliation.
type frameTx struct {
	// pendingStyleOps records style-watch updates appended during this build
	// attempt. Steady single-pass builds append directly without hashing;
	// pendingStyleIdx indexes ops lazily by ID only on multi-pass, clear,
	// detach, or build-time state-change lookups.
	pendingStyleOps      []pendingStyleWatchOp
	pendingStyleIdx      map[string]int
	pendingStyleIndexed  int
	pendingStyleSlowPath bool
	passCount            int
	commitGen            uint64
	// candidateStyleDirty records element IDs whose state style fields changed
	// during the build attempt while matched by pendingStyleOps or by a
	// build-time focus change. Consumed by classifyRestyle on the next pass,
	// or promoted to committed styleDirty on commit if no subsequent pass ran.
	candidateStyleDirty map[string]struct{}
	// commitPending marks that frameTxScratch holds a successfully built
	// candidate frame awaiting Boundary 1 reconciliation.
	commitPending bool
	// focusNeedsFrame defers build-time focus markDirty requests until
	// Boundary 1 commit so a failed build cannot leave an idle frame spin.
	focusNeedsFrame bool
	focus           candidateFocusSnapshot

	addedViews    []*viewEntry
	savedViewOps  []savedViewOp
	lastSavedView *viewEntry
	freshStates   []freshStateRecord
	animViewsMark int
	areaIDsMark   int
	decoIDsMark   int
	savedTwins    map[any]savedTwinEntry

	savedViewComps         []savedViewCompsEntry
	resetViewIdx           map[*viewEntry]int
	resetViewIndexed       bool
	lastResetView          *viewEntry
	lastResetIdx           int
	compWriteOps           []compWriteOp
	savedCompPrevs         []builtComponent
	compWriteSet           map[componentUse]struct{}
	compWriteIndexed       int
	noBuildOuterOps        []noBuildOuterOp
	noBuildKept            map[noBuildKeptKey]struct{}
	noBuildKeptPass        uint64
	pendingChildren        []pendingComponentChild
	pendingChildrenByOut   map[retiredOutputKey][]Element
	pendingChildIdx        int
	retiredPendingChildIdx int
	retiredOutputs         []retiredOutputKey
	retiredOutputSet       map[retiredOutputKey]struct{}
	retiredExpandedIdx     int
	retiredQueue           []retiredOutputKey
	addedSites             []componentSiteBackup
	addedManaged           []componentUse
	addedLayerComps        []componentUse
	existingNewComps       map[componentUse]struct{}
	newCompMark            int
}

func resetFrameTxSlice[T any](s []T) []T {
	if len(s) != 0 {
		clear(s)
	}
	if cap(s) > frameTxSliceShrinkMax {
		return nil
	}
	return s[:0]
}

func resetFrameTxMap[K comparable, V any](m map[K]V) map[K]V {
	if len(m) > frameTxMapShrinkMax {
		return nil
	}
	clear(m)
	return m
}

func (tx *frameTx) reset() {
	if tx == nil {
		return
	}
	if len(tx.pendingStyleOps) != 0 {
		clear(tx.pendingStyleOps)
		tx.pendingStyleOps = tx.pendingStyleOps[:0]
	}
	if tx.pendingStyleIdx != nil {
		if tx.pendingStyleIndexed > pendingStyleIdxShrinkThreshold || len(tx.pendingStyleIdx) > pendingStyleIdxShrinkThreshold {
			tx.pendingStyleIdx = nil
		} else {
			clear(tx.pendingStyleIdx)
		}
	}
	tx.pendingStyleIndexed = 0
	tx.pendingStyleSlowPath = false
	tx.passCount = 0
	tx.commitGen = 0
	clear(tx.candidateStyleDirty)
	tx.commitPending = false
	tx.focusNeedsFrame = false
	tx.focus.reset()

	tx.addedViews = resetFrameTxSlice(tx.addedViews)
	tx.savedViewOps = resetFrameTxSlice(tx.savedViewOps)
	tx.lastSavedView = nil
	tx.freshStates = resetFrameTxSlice(tx.freshStates)
	tx.animViewsMark = 0
	tx.areaIDsMark = 0
	tx.decoIDsMark = 0
	tx.savedTwins = resetFrameTxMap(tx.savedTwins)

	tx.savedViewComps = resetFrameTxSlice(tx.savedViewComps)
	tx.resetViewIdx = resetFrameTxMap(tx.resetViewIdx)
	tx.resetViewIndexed = false
	tx.lastResetView = nil
	tx.lastResetIdx = -1
	tx.compWriteOps = resetFrameTxSlice(tx.compWriteOps)
	tx.savedCompPrevs = resetFrameTxSlice(tx.savedCompPrevs)
	tx.compWriteSet = resetFrameTxMap(tx.compWriteSet)
	tx.compWriteIndexed = 0
	tx.noBuildOuterOps = resetFrameTxSlice(tx.noBuildOuterOps)
	tx.noBuildKept = resetFrameTxMap(tx.noBuildKept)
	tx.noBuildKeptPass = 0
	tx.pendingChildren = resetFrameTxSlice(tx.pendingChildren)
	tx.pendingChildrenByOut = resetFrameTxMap(tx.pendingChildrenByOut)
	tx.pendingChildIdx = 0
	tx.retiredPendingChildIdx = 0
	tx.retiredOutputs = resetFrameTxSlice(tx.retiredOutputs)
	tx.retiredOutputSet = resetFrameTxMap(tx.retiredOutputSet)
	tx.retiredExpandedIdx = 0
	tx.retiredQueue = resetFrameTxSlice(tx.retiredQueue)
	tx.addedSites = resetFrameTxSlice(tx.addedSites)
	tx.addedManaged = resetFrameTxSlice(tx.addedManaged)
	tx.addedLayerComps = resetFrameTxSlice(tx.addedLayerComps)
	tx.existingNewComps = resetFrameTxMap(tx.existingNewComps)
	tx.newCompMark = 0
}

func (tx *frameTx) noteAddedView(e *viewEntry) {
	tx.addedViews = append(tx.addedViews, e)
}

func (tx *frameTx) saveView(e *viewEntry) {
	if tx == nil || e == nil || !e.committed || tx.lastSavedView == e {
		return
	}
	tx.lastSavedView = e
	tx.savedViewOps = append(tx.savedViewOps, savedViewOp{
		entry: e,
		snap: viewEntrySnap{
			el:            e.el,
			scope:         e.scope,
			readDirection: e.readDirection,
			direction:     e.direction,
			windowDeps:    e.windowDeps,
			dirty:         e.dirty,
			readFlags:     e.readFlags,
			themeSnapshot: e.themeSnapshot,
			rendered:      e.rendered,
			output:        e.output,
			nodes:         e.nodes,
		},
	})
}

func (tx *frameTx) noteFreshState(id string, st *elemState) {
	tx.freshStates = append(tx.freshStates, freshStateRecord{id: id, st: st})
}

func (tx *frameTx) saveTwin(key any, twins map[any]notifyTwin) {
	if _, exists := tx.savedTwins[key]; exists {
		return
	}
	if tx.savedTwins == nil {
		tx.savedTwins = make(map[any]savedTwinEntry)
	}
	prev, existed := twins[key]
	tx.savedTwins[key] = savedTwinEntry{existed: existed, prev: prev}
}

func (w *windowRuntime) saveViewWindowDep(e *viewEntry, flag viewWindowDeps) {
	if e == nil || e.windowDeps&flag != 0 {
		return
	}
	if tx := w.activeFrameTx(); tx != nil {
		tx.saveView(e)
	}
	e.windowDeps |= flag
}

func (tx *frameTx) resetViewEntryIdx(e *viewEntry) int {
	if e == nil || len(tx.savedViewComps) == 0 {
		return -1
	}
	if tx.lastResetView == e {
		return tx.lastResetIdx
	}
	if tx.resetViewIndexed {
		if idx, ok := tx.resetViewIdx[e]; ok {
			tx.lastResetView = e
			tx.lastResetIdx = idx
			return idx
		}
		return -1
	}
	for i := range tx.savedViewComps {
		if tx.savedViewComps[i].owner == e {
			tx.lastResetView = e
			tx.lastResetIdx = i
			return i
		}
	}
	return -1
}

func (tx *frameTx) isResetView(e *viewEntry) bool {
	return tx.resetViewEntryIdx(e) >= 0
}

func (tx *frameTx) recordResetViewComps(e *viewEntry, origComps map[Element]builtComponent, origChildren map[uint64]map[Element]struct{}) {
	idx := len(tx.savedViewComps)
	tx.savedViewComps = append(tx.savedViewComps, savedViewCompsEntry{
		owner:        e,
		origComps:    origComps,
		origChildren: origChildren,
	})
	tx.lastResetView = e
	tx.lastResetIdx = idx
	if idx >= resetViewLinearLimit {
		if !tx.resetViewIndexed {
			if tx.resetViewIdx == nil {
				tx.resetViewIdx = make(map[*viewEntry]int, len(tx.savedViewComps))
			}
			for i := range tx.savedViewComps {
				tx.resetViewIdx[tx.savedViewComps[i].owner] = i
			}
			tx.resetViewIndexed = true
			return
		}
		tx.resetViewIdx[e] = idx
	}
}

func (tx *frameTx) saveComp(e *viewEntry, c Element, prev builtComponent, existed bool) {
	if tx == nil || e == nil || c == nil || !e.committed || tx.isResetView(e) {
		return
	}
	use := componentUse{owner: e, component: c}
	if !existed {
		tx.compWriteOps = append(tx.compWriteOps, compWriteOp{use: use, prevIdx: -1})
		return
	}
	prev.build = nil
	idx := int32(len(tx.savedCompPrevs))
	tx.savedCompPrevs = append(tx.savedCompPrevs, prev)
	tx.compWriteOps = append(tx.compWriteOps, compWriteOp{use: use, prevIdx: idx})
}

func (w *windowRuntime) recordCompWrite(e *viewEntry, c Element, prev builtComponent, existed bool) {
	if tx := w.activeFrameTx(); tx != nil {
		tx.saveComp(e, c, prev, existed)
	}
}

func (tx *frameTx) wasCompWritten(use componentUse) bool {
	if len(tx.compWriteOps) == 0 {
		return false
	}
	if tx.compWriteIndexed < len(tx.compWriteOps) {
		if tx.compWriteSet == nil {
			tx.compWriteSet = make(map[componentUse]struct{}, len(tx.compWriteOps))
		}
		for i := tx.compWriteIndexed; i < len(tx.compWriteOps); i++ {
			tx.compWriteSet[tx.compWriteOps[i].use] = struct{}{}
		}
		tx.compWriteIndexed = len(tx.compWriteOps)
	}
	_, ok := tx.compWriteSet[use]
	return ok
}

func (tx *frameTx) appendNoBuildOuter(use componentUse, outer *viewBuildCache, output uint64) {
	tx.noBuildOuterOps = append(tx.noBuildOuterOps, noBuildOuterOp{
		use:    use,
		outer:  outer,
		output: output,
	})
	if tx.noBuildKeptPass != 0 {
		tx.noBuildKeptPass = 0
	}
}

func (tx *frameTx) noBuildOuterKept(use componentUse, output, pass uint64) bool {
	if len(tx.noBuildOuterOps) == 0 {
		return false
	}
	if tx.noBuildKeptPass != pass {
		if tx.noBuildKept == nil {
			tx.noBuildKept = make(map[noBuildKeptKey]struct{})
		} else {
			clear(tx.noBuildKept)
		}
		for _, op := range tx.noBuildOuterOps {
			if op.outer != nil && op.outer.used == pass {
				tx.noBuildKept[noBuildKeptKey{use: op.use, output: op.output}] = struct{}{}
			}
		}
		tx.noBuildKeptPass = pass
	}
	_, ok := tx.noBuildKept[noBuildKeptKey{use: use, output: output}]
	return ok
}

func (tx *frameTx) noteExistingNewComps(uses []componentUse) {
	if tx.existingNewComps == nil {
		tx.existingNewComps = make(map[componentUse]struct{}, len(uses))
	}
	for _, use := range uses {
		tx.existingNewComps[use] = struct{}{}
	}
}

func (tx *frameTx) isExistingNewComp(use componentUse) bool {
	if len(tx.existingNewComps) == 0 {
		return false
	}
	_, ok := tx.existingNewComps[use]
	return ok
}

func (w *windowRuntime) recordNoBuildOuter(e *viewEntry, c Element, outer *viewBuildCache, output uint64, isDynamic, always bool) {
	tx := w.activeFrameTx()
	if tx == nil {
		return
	}
	use := componentUse{owner: e, component: c}
	keep := always || isDynamic || w.isManagedComponent(e, c) || tx.isExistingNewComp(use)
	if !keep && tx.passCount > 1 {
		keep = !e.committed || tx.isResetView(e) || tx.wasCompWritten(use)
	}
	if !keep {
		return
	}
	tx.appendNoBuildOuter(use, outer, output)
}

func (w *windowRuntime) pendingFrameTx(gen uint64) *frameTx {
	tx := w.frameTxScratch
	if tx == nil || !tx.commitPending || tx.commitGen != gen {
		return nil
	}
	return tx
}

func (w *windowRuntime) frameTxNoBuildKept(use componentUse, output, gen, pass uint64) bool {
	tx := w.pendingFrameTx(gen)
	if tx == nil {
		return false
	}
	return tx.noBuildOuterKept(use, output, pass)
}

func (tx *frameTx) notePendingChild(e *viewEntry, output uint64, child Element) {
	if e == nil || output == 0 || child == nil {
		return
	}
	tx.pendingChildren = append(tx.pendingChildren, pendingComponentChild{owner: e, output: output, child: child})
}

func (tx *frameTx) noteRetiredOutput(e *viewEntry, output uint64) {
	if e == nil || output == 0 {
		return
	}
	tx.retiredOutputs = append(tx.retiredOutputs, retiredOutputKey{owner: e, output: output})
}

func (tx *frameTx) enqueueRetiredChildOutputs(w *windowRuntime, key retiredOutputKey, child Element) {
	if w.isManagedComponent(key.owner, child) {
		return
	}
	r, ok := key.owner.comps[child]
	if !ok || r.parentOutput != key.output || r.output == 0 {
		return
	}
	ck := retiredOutputKey{owner: key.owner, output: r.output}
	if _, seen := tx.retiredOutputSet[ck]; seen {
		return
	}
	tx.retiredOutputSet[ck] = struct{}{}
	tx.retiredQueue = append(tx.retiredQueue, ck)
}

func (tx *frameTx) syncPendingChildrenByOut() {
	if tx.pendingChildIdx >= len(tx.pendingChildren) {
		return
	}
	if tx.pendingChildrenByOut == nil {
		tx.pendingChildrenByOut = make(map[retiredOutputKey][]Element)
	}
	for i := tx.pendingChildIdx; i < len(tx.pendingChildren); i++ {
		ch := tx.pendingChildren[i]
		pk := retiredOutputKey{owner: ch.owner, output: ch.output}
		tx.pendingChildrenByOut[pk] = append(tx.pendingChildrenByOut[pk], ch.child)
	}
	tx.pendingChildIdx = len(tx.pendingChildren)
}

func (tx *frameTx) syncRetiredOutputSet(w *windowRuntime) {
	if tx.retiredExpandedIdx == len(tx.retiredOutputs) && tx.retiredPendingChildIdx == len(tx.pendingChildren) {
		return
	}
	if tx.retiredOutputSet == nil {
		tx.retiredOutputSet = make(map[retiredOutputKey]struct{}, len(tx.retiredOutputs))
	}
	tx.retiredQueue = tx.retiredQueue[:0]
	for i := tx.retiredExpandedIdx; i < len(tx.retiredOutputs); i++ {
		key := tx.retiredOutputs[i]
		if _, seen := tx.retiredOutputSet[key]; !seen {
			tx.retiredOutputSet[key] = struct{}{}
			tx.retiredQueue = append(tx.retiredQueue, key)
		}
	}
	tx.retiredExpandedIdx = len(tx.retiredOutputs)
	tx.syncPendingChildrenByOut()
	for i := tx.retiredPendingChildIdx; i < len(tx.pendingChildren); i++ {
		ch := tx.pendingChildren[i]
		pk := retiredOutputKey{owner: ch.owner, output: ch.output}
		if _, retired := tx.retiredOutputSet[pk]; retired {
			tx.enqueueRetiredChildOutputs(w, pk, ch.child)
		}
	}
	tx.retiredPendingChildIdx = len(tx.pendingChildren)
	for head := 0; head < len(tx.retiredQueue); head++ {
		key := tx.retiredQueue[head]
		if key.owner == nil || key.owner.comps == nil {
			continue
		}
		for child := range w.componentChildren[key.owner][key.output] {
			tx.enqueueRetiredChildOutputs(w, key, child)
		}
		for _, child := range tx.pendingChildrenByOut[key] {
			tx.enqueueRetiredChildOutputs(w, key, child)
		}
	}
	clear(tx.retiredQueue)
	tx.retiredQueue = tx.retiredQueue[:0]
}

func (tx *frameTx) isRetiredOutput(w *windowRuntime, e *viewEntry, output uint64) bool {
	if tx == nil || e == nil || output == 0 || len(tx.retiredOutputs) == 0 {
		return false
	}
	tx.syncRetiredOutputSet(w)
	_, ok := tx.retiredOutputSet[retiredOutputKey{owner: e, output: output}]
	return ok
}

func (w *windowRuntime) isRetiredNonManagedComp(e *viewEntry, c Element, r builtComponent) bool {
	tx := w.activeFrameTx()
	if tx == nil || len(tx.retiredOutputs) == 0 || r.seenPass == w.passSeq || w.isManagedComponent(e, c) {
		return false
	}
	return tx.isRetiredOutput(w, e, r.parentOutput)
}

func (tx *frameTx) noteAddedSite(site componentSite, alias *componentSite) {
	tx.addedSites = append(tx.addedSites, componentSiteBackup{site: site, alias: alias})
}

func (tx *frameTx) noteAddedManaged(e *viewEntry, c Element) {
	tx.addedManaged = append(tx.addedManaged, componentUse{owner: e, component: c})
}

func (tx *frameTx) noteAddedLayerComp(use componentUse) {
	tx.addedLayerComps = append(tx.addedLayerComps, use)
}

func (tx *frameTx) appendPendingStyleWatch(st *elemState, nb *nodeBuild) {
	tx.pendingStyleOps = append(tx.pendingStyleOps, pendingStyleWatchOp{st: st, nb: nb})
}

func (tx *frameTx) syncPendingStyleIdx() {
	if tx.pendingStyleIndexed >= len(tx.pendingStyleOps) {
		return
	}
	if tx.pendingStyleIdx == nil {
		tx.pendingStyleIdx = make(map[string]int, len(tx.pendingStyleOps))
	}
	for i := tx.pendingStyleIndexed; i < len(tx.pendingStyleOps); i++ {
		if nb := tx.pendingStyleOps[i].nb; nb != nil && nb.id != "" {
			tx.pendingStyleIdx[nb.id] = i
		}
	}
	tx.pendingStyleIndexed = len(tx.pendingStyleOps)
}

func (tx *frameTx) setPendingStyleWatch(id string, st *elemState, nb *nodeBuild) {
	if id == "" {
		return
	}
	tx.pendingStyleSlowPath = true
	tx.syncPendingStyleIdx()
	if tx.pendingStyleIdx == nil {
		tx.pendingStyleIdx = make(map[string]int)
	}
	if idx, ok := tx.pendingStyleIdx[id]; ok {
		tx.pendingStyleOps[idx] = pendingStyleWatchOp{st: st, nb: nb}
		return
	}
	idx := len(tx.pendingStyleOps)
	tx.pendingStyleOps = append(tx.pendingStyleOps, pendingStyleWatchOp{st: st, nb: nb})
	tx.pendingStyleIdx[id] = idx
	tx.pendingStyleIndexed = len(tx.pendingStyleOps)
}

func (tx *frameTx) pendingStyleWatchOf(id string) (*nodeBuild, bool) {
	if tx == nil || id == "" || len(tx.pendingStyleOps) == 0 {
		return nil, false
	}
	tx.syncPendingStyleIdx()
	idx, ok := tx.pendingStyleIdx[id]
	if !ok {
		return nil, false
	}
	return tx.pendingStyleOps[idx].nb, true
}

func (tx *frameTx) hasPendingStyleWatch(id string) bool {
	_, ok := tx.pendingStyleWatchOf(id)
	return ok
}

func (tx *frameTx) canFastCommit(w *windowRuntime, gen uint64) bool {
	return tx.passCount == 1 && !tx.pendingStyleSlowPath && w.dropStyleWatch == "" && gen != 0
}

func (tx *frameTx) noteCandidateStyleDirty(id string) {
	if id == "" {
		return
	}
	if tx.candidateStyleDirty == nil {
		tx.candidateStyleDirty = make(map[string]struct{})
	}
	tx.candidateStyleDirty[id] = struct{}{}
}

// styleWatchAllowed reports whether live style-watch and build-transaction
// state may be updated on w.
func (w *windowRuntime) styleWatchAllowed() bool {
	return w != nil && !w.verifying() && !w.rechecking && !w.closed
}

// activeFrameTx returns the active candidate build transaction when a full
// build attempt is running on a live, non-verifying, non-rechecking window.
func (w *windowRuntime) activeFrameTx() *frameTx {
	if !w.styleWatchAllowed() || w.frameTx == nil {
		return nil
	}
	return w.frameTx
}

func (w *windowRuntime) acquireFrameTx() *frameTx {
	tx := w.frameTxScratch
	if tx == nil {
		tx = &frameTx{}
		w.frameTxScratch = tx
	}
	tx.reset()
	tx.animViewsMark = len(w.animViews)
	tx.areaIDsMark = len(w.areaIDs)
	tx.decoIDsMark = len(w.decoIDs)
	tx.newCompMark = len(w.newComponents)
	if len(w.newComponents) != 0 {
		tx.noteExistingNewComps(w.newComponents)
	}
	return tx
}

// noteCandidateStyleState checks whether an element state change during a
// candidate build attempt matches an uncommitted style watch and records it
// in candidateStyleDirty without polluting committed styleDirty.
func (w *windowRuntime) noteCandidateStyleState(id string, field stateFields) {
	if id == "" || field&stateStyleFields == 0 {
		return
	}
	tx := w.activeFrameTx()
	if tx == nil || len(tx.pendingStyleOps) == 0 {
		return
	}
	nb, ok := tx.pendingStyleWatchOf(id)
	if !ok || nb == nil || stateFields(nb.styleReads)&field == 0 {
		return
	}
	tx.noteCandidateStyleDirty(id)
	delete(w.paintStyles, id)
	delete(w.verifyPaintFallback, id)
}

func (w *windowRuntime) setStateHovered(id string, st *elemState, v bool) {
	if st != nil && st.setHovered(v) {
		w.noteCandidateStyleState(id, stateHover)
	}
}

func (w *windowRuntime) setStatePressed(id string, st *elemState, v bool) {
	if st != nil && st.setPressed(v) {
		w.noteCandidateStyleState(id, statePress)
	}
}

func (w *windowRuntime) setStateDragging(id string, st *elemState, v bool) {
	if st != nil && st.setDragging(v) {
		w.noteCandidateStyleState(id, stateDragging)
	}
}

func (w *windowRuntime) setStateDragOver(id string, st *elemState, v bool) {
	if st != nil && st.setDragOver(v) {
		w.noteCandidateStyleState(id, stateDragOver)
	}
}

// setCommittedStyleWatch installs or updates st's committed styleWatch and
// intrusive activeStyleWatches membership. It returns true only when st is
// newly added or its generation advances from != gen to == gen (gen != 0).
func (w *windowRuntime) setCommittedStyleWatch(st *elemState, nb *nodeBuild, gen uint64) bool {
	if st == nil || nb == nil || nb.id == "" {
		return false
	}
	sw := st.styleWatch
	if sw == nil {
		sw = &styleWatch{w: w, activeIdx: -1}
		st.styleWatch = sw
	}
	sw.nb = nb
	advanced := gen != 0 && sw.gen != gen
	if gen != 0 {
		sw.gen = gen
	}
	if sw.activeIdx < 0 {
		sw.activeIdx = int32(len(w.activeStyleWatches))
		w.activeStyleWatches = append(w.activeStyleWatches, st)
		return true
	}
	return advanced
}

func (w *windowRuntime) removeActiveStyleWatchAt(idx int) {
	last := len(w.activeStyleWatches) - 1
	if idx != last {
		moved := w.activeStyleWatches[last]
		w.activeStyleWatches[idx] = moved
		if moved != nil && moved.styleWatch != nil {
			moved.styleWatch.activeIdx = int32(idx)
		}
	}
	w.activeStyleWatches[last] = nil
	w.activeStyleWatches = w.activeStyleWatches[:last]
}

// clearCommittedStyleWatch detaches st's committed styleWatch and swap-removes
// it from w.activeStyleWatches in O(1). It returns true if the removed watch
// had already been marked with generation gen (gen != 0).
func (w *windowRuntime) clearCommittedStyleWatch(st *elemState, gen uint64) bool {
	if st == nil || st.styleWatch == nil {
		return false
	}
	sw := st.styleWatch
	wasCurrentGen := gen != 0 && sw.gen == gen
	idx := int(sw.activeIdx)
	if idx >= 0 && idx < len(w.activeStyleWatches) && w.activeStyleWatches[idx] == st {
		w.removeActiveStyleWatchAt(idx)
	}
	sw.activeIdx = -1
	st.styleWatch = nil
	return wasCurrentGen
}

// unwatchStyle records a clear sentinel for id during a candidate build or
// clears the committed watch directly outside a build transaction. Single-pass
// builds with no existing watch perform zero index lookups.
func (w *windowRuntime) unwatchStyle(id string, st *elemState) {
	if id == "" || !w.styleWatchAllowed() {
		return
	}
	if st == nil && len(w.activeStyleWatches) != 0 {
		st = w.states[id]
	}
	tx := w.activeFrameTx()
	if tx == nil {
		if st != nil && st.styleWatch != nil {
			w.clearCommittedStyleWatch(st, 0)
		}
		return
	}
	if st != nil && st.styleWatch != nil {
		tx.setPendingStyleWatch(id, st, nil)
		return
	}
	if tx.passCount > 1 && tx.hasPendingStyleWatch(id) {
		tx.setPendingStyleWatch(id, st, nil)
	}
}

// markStyleWatchPendingClear records a nil sentinel when an element that does
// not run registerStyleRead takes over an ID holding a committed or earlier-pass
// candidate watch.
func (w *windowRuntime) markStyleWatchPendingClear(id string) {
	tx := w.activeFrameTx()
	if tx == nil {
		return
	}
	if len(w.activeStyleWatches) != 0 {
		if st := w.states[id]; st != nil && st.styleWatch != nil {
			tx.setPendingStyleWatch(id, st, nil)
			return
		}
	}
	if tx.passCount > 1 && len(tx.pendingStyleOps) != 0 {
		if nb, ok := tx.pendingStyleWatchOf(id); ok && nb != nil {
			tx.setPendingStyleWatch(id, nil, nil)
		}
	}
}

func (w *windowRuntime) consumeCandidateStyleDirty() {
	tx := w.activeFrameTx()
	if tx == nil || len(tx.candidateStyleDirty) == 0 {
		return
	}
	for id := range tx.candidateStyleDirty {
		if st := w.states[id]; st != nil {
			st.staleReaders()
		}
		delete(w.paintStyles, id)
		delete(w.verifyPaintFallback, id)
	}
	clear(tx.candidateStyleDirty)
}

func (w *windowRuntime) styleWatchSupersededInTx(id string, committed *nodeBuild) bool {
	tx := w.activeFrameTx()
	if tx == nil || len(tx.pendingStyleOps) == 0 {
		return false
	}
	nb, ok := tx.pendingStyleWatchOf(id)
	return ok && nb != committed
}

func (w *windowRuntime) activeStyleWatchMatching(id string, nb *nodeBuild) *elemState {
	st := w.states[id]
	if st != nil && st.styleWatch != nil && st.styleWatch.nb == nb {
		return st
	}
	return nil
}

// migrateStyleWatchOnDetach redirects an active candidate or committed watch
// matching old to the cloned construction data without overwriting a pending
// nil sentinel or mutating committed styleWatch before commit.
func (w *windowRuntime) migrateStyleWatchOnDetach(id string, old, cloned *nodeBuild) {
	if id == "" || !w.styleWatchAllowed() {
		return
	}
	if tx := w.activeFrameTx(); tx != nil {
		// Across relayout passes pendingStyleOps preserves the same styleReads
		// provenance, and Boundary 1 reconciles solely against winning f.byID.get(id).
		if pending, ok := tx.pendingStyleWatchOf(id); ok {
			if pending == old {
				tx.setPendingStyleWatch(id, w.states[id], cloned)
			}
			return
		}
		if st := w.activeStyleWatchMatching(id, old); st != nil {
			tx.setPendingStyleWatch(id, st, cloned)
		}
		return
	}
	if st := w.activeStyleWatchMatching(id, old); st != nil {
		st.styleWatch.nb = cloned
	}
}

func (w *windowRuntime) verifyFastStyleWatchOp(f *frame, op pendingStyleWatchOp) {
	if op.nb == nil || op.st == nil {
		panic("ui: fast styleWatch commit encountered nil op")
	}
	fn := f.byID.get(op.nb.id)
	if fn == nil || fn.nodeBuild != op.nb || w.states[op.nb.id] != op.st {
		panic(fmt.Sprintf("ui: fast styleWatch identity mismatch for %q", op.nb.id))
	}
}

// reconcileStyleWatchID synchronizes id's committed styleWatch and intrusive
// activeStyleWatches entry against the winning frame f as the single source of
// truth.
func (w *windowRuntime) reconcileStyleWatchID(f *frame, id string, gen uint64, refreshed *int) {
	if id == "" {
		return
	}
	fn := f.byID.get(id)
	st := w.states[id]
	if fn != nil && fn.styleReads != 0 && id != w.dropStyleWatch && st != nil {
		if w.setCommittedStyleWatch(st, fn.nodeBuild, gen) {
			*refreshed++
		}
		return
	}
	if st != nil && w.clearCommittedStyleWatch(st, gen) {
		*refreshed--
	}
}

func (w *windowRuntime) reconcilePendingStyleWatches(f *frame, tx *frameTx, refreshed *int) {
	if len(tx.pendingStyleOps) == 0 {
		return
	}
	if tx.canFastCommit(w, f.gen) {
		for _, op := range tx.pendingStyleOps {
			if w.verifyIncremental {
				w.verifyFastStyleWatchOp(f, op)
			}
			if w.setCommittedStyleWatch(op.st, op.nb, f.gen) {
				*refreshed++
			}
		}
		return
	}
	tx.syncPendingStyleIdx()
	for id := range tx.pendingStyleIdx {
		w.reconcileStyleWatchID(f, id, f.gen, refreshed)
	}
}

func (w *windowRuntime) reconcileNonInheritedStyleWatches(f *frame) {
	for i := len(w.activeStyleWatches) - 1; i >= 0; i-- { //nolint:modernize // in-place swap-remove shrinks w.activeStyleWatches
		st := w.activeStyleWatches[i]
		if st == nil || st.styleWatch == nil {
			w.removeActiveStyleWatchAt(i)
			continue
		}
		sw := st.styleWatch
		if f.gen != 0 && sw.gen == f.gen {
			continue
		}
		id := ""
		if sw.nb != nil {
			id = sw.nb.id
		}
		fn := f.byID.get(id)
		if fn == nil || fn.styleReads == 0 || id == w.dropStyleWatch || w.states[id] != st {
			w.clearCommittedStyleWatch(st, 0)
			continue
		}
		if sw.nb != fn.nodeBuild || (f.gen != 0 && sw.gen != f.gen) {
			w.setCommittedStyleWatch(st, fn.nodeBuild, f.gen)
		}
	}
}

// reconcileStyleWatches commits sparse candidate styleWatch updates and clears
// watches on removed or replaced nodes against the winning frame f before
// commitLiveness, focus reconciliation, and capture cancellation run. It returns
// whether deferred build-time focus scheduling must be triggered after tx.reset.
func (w *windowRuntime) reconcileStyleWatches(f *frame, cancelState *elemState) bool {
	if cancelState != nil {
		w.clearCommittedStyleWatch(cancelState, 0)
	}
	tx := w.pendingFrameTx(f.gen)
	hasTx := tx != nil
	if !hasTx && len(w.styleDirty) == 0 && len(w.activeStyleWatches) == 0 && len(w.dropBuf) == 0 {
		return false
	}
	refreshed := 0
	if hasTx {
		w.reconcilePendingStyleWatches(f, tx, &refreshed)
	}
	for id := range w.styleDirty {
		w.reconcileStyleWatchID(f, id, f.gen, &refreshed)
	}
	if f.inherited {
		for _, o := range w.dropBuf {
			if o != nil && o.id != "" && o.styleReads != 0 {
				w.reconcileStyleWatchID(f, o.id, f.gen, &refreshed)
			}
		}
	} else if len(w.activeStyleWatches) != 0 && !(hasTx && f.gen != 0 && refreshed == len(w.activeStyleWatches)) {
		w.reconcileNonInheritedStyleWatches(f)
	}
	w.pruneStyleDirty(w.styleFrameSeq)
	if !hasTx {
		return false
	}
	for id := range tx.candidateStyleDirty {
		if st := w.states[id]; st != nil && st.styleWatch != nil {
			w.styleStateChanged(id)
		}
	}
	return tx.focusNeedsFrame
}

func (w *windowRuntime) finishFrameTxCommit(f *frame, focusNeedsFrame bool) {
	if tx := w.pendingFrameTx(f.gen); tx != nil {
		for _, entry := range tx.savedViewComps {
			w.recycleComps(entry.origComps)
		}
		tx.reset()
	}
	if focusNeedsFrame && !w.closed {
		w.markDirty()
	}
}

// reconcileCandidateFocusSideEffects applies deferred build-time focus side
// effects once at Boundary 1 against the transition from the pre-candidate
// focus baseline to the winning frame's focus.
func (w *windowRuntime) reconcileCandidateFocusSideEffects(prev, f *frame) {
	tx := w.pendingFrameTx(f.gen)
	if tx == nil || !tx.focus.saved {
		return
	}
	oldFocus, oldVisible := tx.focus.focus, tx.focus.focusVisible
	tx.focus.reset()
	if oldFocus != w.focus {
		w.applyFocusSideEffects(oldFocus, oldVisible, w.focus, prev, f)
	}
}

func (w *windowRuntime) promoteCommittedFocusStyleDirty(id string) {
	if id == "" {
		return
	}
	st := w.states[id]
	if st == nil || st.styleWatch == nil || st.styleWatch.nb == nil {
		return
	}
	if stateFields(st.styleWatch.nb.styleReads)&stateFocus != 0 {
		w.styleStateChanged(id)
	}
}

// noteCandidateFocusMutation captures the pre-candidate focus fields on the
// first build-time focus mutation, or hands off any deferred build-time focus
// effects and style dirtying when a legitimate inter-pass handler mutates focus
// between passes.
func (w *windowRuntime) noteCandidateFocusMutation() {
	tx := w.activeFrameTx()
	if tx == nil {
		return
	}
	if !w.building {
		if tx.focus.saved {
			oldFocus, oldVisible := tx.focus.focus, tx.focus.focusVisible
			if oldFocus != w.focus {
				w.applyFocusSideEffects(oldFocus, oldVisible, w.focus, w.presented, w.presented)
			}
			w.promoteCommittedFocusStyleDirty(oldFocus)
			if w.focus != oldFocus {
				w.promoteCommittedFocusStyleDirty(w.focus)
			}
			focusChanged := oldFocus != w.focus ||
				oldVisible != w.focusVisible ||
				tx.focus.focusWant != w.focusWant ||
				tx.focus.revealFocus != w.revealFocus ||
				tx.focusNeedsFrame
			if focusChanged && w.interPass != nil {
				w.interPass.notePairedMarkDirty()
			}
		}
		tx.focus.clearFocusFields()
		tx.focusNeedsFrame = false
		return
	}
	if !tx.focus.saved {
		tx.focus.saved = true
		tx.focus.focus = w.focus
		tx.focus.focusBefore = w.focusBefore
		tx.focus.focusVisible = w.focusVisible
		tx.focus.focusWant = w.focusWant
		tx.focus.revealFocus = w.revealFocus
	}
}

// markFocusDirty defers build-time focus scheduling until Boundary 1 commit so
// a failed build cannot leave an idle frame spin, pairs inter-pass focus
// updates with the upcoming pass, and marks dirty immediately outside builds.
func (w *windowRuntime) markFocusDirty() {
	if tx := w.activeFrameTx(); tx != nil && w.building {
		tx.focusNeedsFrame = true
		return
	}
	if w.interPass != nil {
		w.markDirtyPaired()
		return
	}
	w.markDirty()
}

// restoreCandidateFocus reverts uncommitted build-time focus fields after a
// failed full build on a live window.
func (w *windowRuntime) restoreCandidateFocus(tx *frameTx) {
	if tx == nil || w.closed {
		return
	}
	snap := &tx.focus
	if snap.saved {
		oldFocus := w.focus
		w.focus = snap.focus
		w.focusBefore = snap.focusBefore
		w.focusVisible = snap.focusVisible
		w.focusWant = snap.focusWant
		w.revealFocus = snap.revealFocus
		if oldFocus != w.focus {
			w.accessibleText = nil
			w.bumpKillSeq()
		}
	}
	snap.reset()
}

func (w *windowRuntime) releaseCandidateAddedView(e *viewEntry) {
	if e == nil {
		return
	}
	v := e.view
	for c, r := range e.comps {
		if r.build != nil {
			w.staleView(r.build)
		}
		w.forgetKeyedUses(v, c)
	}
	w.recycleComps(e.comps)
	e.comps = nil
	delete(w.dynamicComponents, e.build)
	w.clearViewBuild(e)
	w.forgetKeyedUses(v, nil)
	delete(w.componentChildren, e)
	w.dropViewValues(v)
	w.dropSizeOwner(v)
	w.cancelTasks(v)
	w.dropViewFrameCallbacks(v)
	if w.views[v] == e {
		delete(w.views, v)
	}
}

// restoreCandidateViews restores viewEntry truth fields individually (never
// assigning the whole struct, preserving build/comps/seen/pass) and releases
// views newly created during the failed build attempt.
func (w *windowRuntime) restoreCandidateViews(tx *frameTx) {
	for _, op := range slices.Backward(tx.savedViewOps) {
		e, snap := op.entry, op.snap
		e.el = snap.el
		e.scope = snap.scope
		e.readDirection = snap.readDirection
		e.direction = snap.direction
		e.windowDeps = snap.windowDeps
		e.dirty = snap.dirty
		e.readFlags = snap.readFlags
		e.themeSnapshot = snap.themeSnapshot
		e.rendered = snap.rendered
		e.output = snap.output
		e.nodes = snap.nodes
	}
	for _, e := range slices.Backward(tx.addedViews) {
		w.releaseCandidateAddedView(e)
	}
}

func (w *windowRuntime) restoreCandidateFreshStates(tx *frameTx, ip *interPassRecord) {
	for _, rec := range tx.freshStates {
		if ip != nil && ip.states[rec.id] == rec.st {
			continue
		}
		if w.states[rec.id] == rec.st {
			delete(w.states, rec.id)
			delete(w.sizeOwners, rec.id)
		}
	}
}

func (w *windowRuntime) pruneIDSliceFrom(ids []string, mark int, keep func(*elemState) bool) []string {
	if mark >= len(ids) {
		return ids
	}
	dst := mark
	for _, id := range ids[mark:] {
		if st := w.states[id]; st != nil && keep(st) {
			ids[dst] = id
			dst++
		}
	}
	clear(ids[dst:])
	return ids[:dst]
}

func (w *windowRuntime) restoreCandidateMarkers(tx *frameTx) {
	if tx.animViewsMark < len(w.animViews) {
		clear(w.animViews[tx.animViewsMark:])
		w.animViews = w.animViews[:tx.animViewsMark]
	}
	w.areaIDs = w.pruneIDSliceFrom(w.areaIDs, tx.areaIDsMark, func(st *elemState) bool {
		return st.area != nil
	})
	w.decoIDs = w.pruneIDSliceFrom(w.decoIDs, tx.decoIDsMark, func(st *elemState) bool {
		return st.deco != nil
	})
}

func (w *windowRuntime) restoreCandidateTwins(tx *frameTx) {
	if !w.twins {
		return
	}
	for k, entry := range tx.savedTwins {
		if !entry.existed {
			delete(w.notifyTwins, k)
			continue
		}
		if w.notifyTwins == nil {
			w.notifyTwins = map[any]notifyTwin{}
		}
		w.notifyTwins[k] = entry.prev
	}
	clear(w.compOrders)
}

func (w *windowRuntime) publishPendingComponentChildren(tx *frameTx) {
	for _, ch := range tx.pendingChildren {
		e := ch.owner
		if e == nil || w.views[e.view] != e {
			continue
		}
		if r, ok := e.comps[ch.child]; ok && r.parentOutput == ch.output {
			w.addComponentChildEdge(e, ch.output, ch.child)
		}
	}
}

func (w *windowRuntime) evictIfExitedStaticComp(f *frame, tx *frameTx, e *viewEntry, c Element) {
	if e == nil || w.views[e.view] != e || isSpecialCompSlot(c) || w.isManagedComponent(e, c) {
		return
	}
	r, ok := e.comps[c]
	if !ok || r.seenPass == f.pass || w.held(r.build, f.gen) || tx.noBuildOuterKept(componentUse{owner: e, component: c}, r.output, f.pass) {
		return
	}
	delete(e.comps, c)
	w.forgetComponentChild(e, r.parentOutput, c)
	w.retireComponentChildrenImmediate(e, r.output)
}

func (w *windowRuntime) evictExitedCandidateStaticComps(f *frame, tx *frameTx) {
	if tx.passCount <= 1 {
		return
	}
	for _, op := range tx.compWriteOps {
		w.evictIfExitedStaticComp(f, tx, op.use.owner, op.use.component)
	}
	for _, entry := range tx.savedViewComps {
		e := entry.owner
		if e == nil {
			continue
		}
		for c, r := range e.comps {
			if orig, inOrig := entry.origComps[c]; inOrig && r.output == orig.output {
				continue
			}
			w.evictIfExitedStaticComp(f, tx, e, c)
		}
	}
	for _, e := range tx.addedViews {
		if e == nil {
			continue
		}
		for c := range e.comps {
			w.evictIfExitedStaticComp(f, tx, e, c)
		}
	}
}

// reconcileDeferredComponentRetirements applies deferred build-time component
// edges and output retirements once at Boundary 1 against the winning frame f,
// before commitForEaches and commitLiveness run.
func (w *windowRuntime) reconcileDeferredComponentRetirements(f *frame) {
	tx := w.pendingFrameTx(f.gen)
	if tx == nil {
		return
	}
	// Step A: publish edges belonging to winning parent outputs first so later
	// retirements cascade across multi-pass replacements.
	w.publishPendingComponentChildren(tx)
	// Step B: retire outputs superseded by component-level rebuilds.
	for _, key := range tx.retiredOutputs {
		if key.owner != nil && w.views[key.owner.view] == key.owner {
			w.retireComponentChildrenImmediate(key.owner, key.output)
		}
	}
	// Step C: evict non-managed static components created in losing passes.
	w.evictExitedCandidateStaticComps(f, tx)
}

func (w *windowRuntime) restoreCandidateResetViews(tx *frameTx) {
	for _, entry := range slices.Backward(tx.savedViewComps) {
		e := entry.owner
		if e == nil {
			continue
		}
		temp := e.comps
		for c, cur := range temp {
			orig, inOrig := entry.origComps[c]
			if cur.build != nil && (!inOrig || cur.build != orig.build) {
				w.staleView(cur.build)
			}
			if !inOrig {
				w.forgetKeyedUses(e.view, c)
			}
		}
		w.recycleComps(temp)
		e.comps = entry.origComps
		if entry.origChildren != nil {
			if w.componentChildren == nil {
				w.componentChildren = make(map[*viewEntry]map[uint64]map[Element]struct{})
			}
			w.componentChildren[e] = entry.origChildren
		} else {
			delete(w.componentChildren, e)
		}
	}
}

func (w *windowRuntime) restoreCandidateComps(tx *frameTx) {
	// Step 1: swap reset views back to their pre-frame origComps/origChildren
	// before replaying per-entry undo ops written prior to the view reset.
	w.restoreCandidateResetViews(tx)
	// Step 2: replay per-entry component writes in reverse chronological order.
	for _, op := range slices.Backward(tx.compWriteOps) {
		e, c := op.use.owner, op.use.component
		if e == nil {
			continue
		}
		if cur, ok := e.comps[c]; ok && cur.build != nil {
			w.staleView(cur.build)
		}
		if op.prevIdx >= 0 {
			prev := tx.savedCompPrevs[op.prevIdx]
			prev.build = nil
			if e.comps == nil {
				e.comps = w.ensureComps(e)
			}
			e.comps[c] = prev
		} else {
			delete(e.comps, c)
			w.forgetKeyedUses(e.view, c)
		}
	}
	for _, b := range slices.Backward(tx.addedSites) {
		if w.componentSites[b.site] == b.alias {
			delete(w.componentSites, b.site)
		}
	}
	for _, use := range slices.Backward(tx.addedManaged) {
		w.unmanageComponent(use.owner, use.component)
		if use.owner != nil {
			if _, ok := use.owner.comps[use.component]; !ok {
				w.forgetKeyedUses(use.owner.view, use.component)
			}
		}
	}
	for _, use := range slices.Backward(tx.addedLayerComps) {
		delete(w.layerComponents, use)
	}
	if tx.newCompMark < len(w.newComponents) {
		clear(w.newComponents[tx.newCompMark:])
		w.newComponents = w.newComponents[:tx.newCompMark]
	}
}

func (w *windowRuntime) rollbackCandidateTruth(tx *frameTx, ip *interPassRecord) {
	if tx == nil || w.closed {
		return
	}
	w.restoreCandidateFocus(tx)
	w.restoreCandidateComps(tx)
	w.restoreCandidateViews(tx)
	w.restoreCandidateFreshStates(tx, ip)
	w.restoreCandidateMarkers(tx)
	w.restoreCandidateTwins(tx)
}
