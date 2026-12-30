package core

import (
	"maps"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

const (
	maxOverlayRounds  = 8
	maxActiveOverlays = 64
)

type overlayMatchSig struct {
	enabled      bool
	triggerWidth float32
	viewWidth    float32
	visualRootID NodeID
	rawMinWidth  layout.Dimension
}

type overlayCold struct {
	state                          overlayState
	ovDirty                        overlayDirtyFlags
	pendingInhMask                 inheritedDirtyMask
	spec                           overlaySnapshot
	inheritedCtx                   inheritedStyleCtx
	hasInheritedCtx                bool
	hasPresentedInheritedTextColor bool
	presentedInheritedTextColor    Color
	presentedTheme                 *Theme
	placed                         PlacedOverlay
	flippedHorizontal              bool
	flippedVertical                bool
	lastMatchSig                   overlayMatchSig
	layoutErr                      error
	pendingParentMigrated          bool
	anchorHostOverlay              NodeID
	openSeq                        uint64
	ownerModalID                   NodeID
	modalRank                      uint8
	faultCloseID                   NodeID
	faultActive                    bool
	faultDismiss                   faultDismissPhase
	lastAnchorDir                  LayoutDirection
	lastInheritBesideFlip          bool
	hiddenDismiss                  hiddenDismissPhase
	hiddenDismissKey               overlayPriorityKey
	// Main-tree-only interaction and observation fields (excluded from Oracle comparison,
	// except dismissTicket which is value-cloned into the Oracle reference tree for deterministic transitions).
	dismissTicket       *overlayDismissTicket
	nestedHiddenTickets []*overlayDismissTicket
	dismissedEpoch      uint64
	dismissState        overlayDismissState
	lastDeliveredPlaced PlacedOverlay
	hasDeliveredPlaced  bool
	lastDiagSig         overlayDiagSig
	hasDiagSig          bool
}

// overlayPriorityKey snapshots the single strict weak ordering shared across
// LIFO dismiss dispatch, Escape target selection, overlay focus stack order,
// and DismissOnHidden draining: modalRank desc, attachedChild first, openSeq
// desc, then declaration index desc.
type overlayPriorityKey struct {
	modalRank uint8
	attached  bool
	openSeq   uint64
	declIdx   int
}

func overlayPriorityKeyHigher(a, b overlayPriorityKey) bool {
	if a.modalRank != b.modalRank {
		return a.modalRank > b.modalRank
	}
	if a.attached != b.attached {
		return a.attached
	}
	if a.openSeq != b.openSeq {
		return a.openSeq > b.openSeq
	}
	return a.declIdx > b.declIdx
}

func snapshotOverlayPriorityKey(tx *presentRestartState, t *treeStore, ovNode *RenderNode, ov *overlayCold) overlayPriorityKey {
	if ov == nil {
		return overlayPriorityKey{}
	}
	var order []NodeID
	if tx != nil && tx.prevOverlaysInit {
		order = tx.prevOverlays[:tx.prevOverlaysLen]
	} else if t != nil {
		order = t.overlays
	}
	declIdx := -1
	if ovNode != nil {
		declIdx = slices.Index(order, ovNode.id)
	}
	return overlayPriorityKey{
		modalRank: ov.modalRank,
		attached:  ov.isAttachedChild(),
		openSeq:   ov.openSeq,
		declIdx:   declIdx,
	}
}

type hiddenDismissPhase uint8

const (
	hiddenDismissIdle hiddenDismissPhase = iota
	hiddenDismissPending
	hiddenDismissQueued
)

type overlayDismissTicketState uint8

const (
	dismissTicketOpen overlayDismissTicketState = iota
	dismissTicketInteractiveClaimed
	dismissTicketHiddenClaimed
	dismissTicketInvalidated
)

// overlayDismissTicket is the single-threaded per-open dismissal authority
// shared by interactive dismissal paths (invokeMarkedOverlayDismissFn), live
// hidden-dismissal entries, and detached nested hidden-dismissal snapshots.
type overlayDismissTicket struct {
	state overlayDismissTicketState
}

func cloneOverlayDismissTicket(src *overlayDismissTicket) *overlayDismissTicket {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func (t *overlayDismissTicket) invalidate() {
	if t != nil && t.state == dismissTicketOpen {
		t.state = dismissTicketInvalidated
	}
}

func (t *overlayDismissTicket) claimInteractive() {
	if t != nil && t.state == dismissTicketOpen {
		t.state = dismissTicketInteractiveClaimed
	}
}

func (t *overlayDismissTicket) tryClaimHidden() bool {
	if t == nil || t.state != dismissTicketOpen {
		return false
	}
	t.state = dismissTicketHiddenClaimed
	return true
}

func (ov *overlayCold) canTriggerHiddenDismiss() bool {
	return ov.dismissTicket != nil && ov.dismissTicket.state == dismissTicketOpen
}

func (ov *overlayCold) beginHiddenDismiss(key overlayPriorityKey) {
	ov.hiddenDismiss = hiddenDismissPending
	ov.hiddenDismissKey = key
}

func (ov *overlayCold) queueHiddenDismiss() {
	ov.hiddenDismiss = hiddenDismissQueued
}

func (ov *overlayCold) invalidateNestedHiddenTickets() {
	for _, tk := range ov.nestedHiddenTickets {
		tk.invalidate()
	}
	clear(ov.nestedHiddenTickets)
	ov.nestedHiddenTickets = ov.nestedHiddenTickets[:0]
}

func (ov *overlayCold) invalidateDismissTickets() {
	ov.dismissTicket.invalidate()
	ov.invalidateNestedHiddenTickets()
}

func (ov *overlayCold) resetHiddenDismiss() {
	ov.hiddenDismiss = hiddenDismissIdle
	ov.hiddenDismissKey = overlayPriorityKey{}
	ov.invalidateDismissTickets()
}

type pendingHiddenDismiss struct {
	frameGen  uint64
	priority  overlayPriorityKey
	ticket    *overlayDismissTicket
	isLive    bool
	ovID      NodeID
	onDismiss func(*Cx)
	theme     *Theme
	layoutDir LayoutDirection
}

func (ov *overlayCold) isIndependentModal() bool {
	return ov != nil && ov.state == overlayActive && ov.spec.modal && !ov.ownerModalID.Valid() && ov.modalRank > 0
}

func (ov *overlayCold) isAttachedChild() bool {
	return ov != nil && ov.state == overlayActive && ov.ownerModalID.Valid() && ov.modalRank > 0
}

func overlayFaultCloseChild(ovNode *RenderNode) *RenderNode {
	if ovNode == nil {
		return nil
	}
	ov := ovNode.overlayCold()
	if ov == nil || !ov.faultCloseID.Valid() || len(ovNode.children) == 0 {
		return nil
	}
	last := ovNode.children[len(ovNode.children)-1]
	if last != nil && last.id == ov.faultCloseID {
		return last
	}
	return nil
}

func overlayContentChildren(ovNode *RenderNode) []*RenderNode {
	if ovNode == nil {
		return nil
	}
	if overlayFaultCloseChild(ovNode) != nil {
		return ovNode.children[:len(ovNode.children)-1]
	}
	return ovNode.children
}

func topScrimHostID(t *treeStore) NodeID {
	if t == nil {
		return 0
	}
	for _, id := range slices.Backward(t.overlays) {
		ov := t.arena.resolve(id).overlayCold()
		if ov != nil && ov.isIndependentModal() && ov.spec.scrim {
			return id
		}
	}
	return 0
}

type overlayScratch struct {
	queue                      []*RenderNode
	nextQueue                  []*RenderNode
	dfs                        []NodeID
	placedOrder                []NodeID
	frameGKs                   map[GlobalKey]NodeID
	frameRefs                  map[*Ref]NodeID
	frameOverflowStates        map[*OverflowState]NodeID
	ovPendingRefs              map[*Ref]NodeID
	seenTextStates             map[*TextFieldState]NodeID
	frameScrollControllers     map[*ScrollController]NodeID
	ovPendingScrollControllers map[*ScrollController]NodeID
	ovProcessed                map[NodeID]struct{}
	placedReady                map[NodeID]struct{}
	pendingSet                 map[NodeID]struct{}
	cleanVerified              map[NodeID]struct{}
}

func (s *overlayScratch) resetFast() {
	s.queue = s.queue[:0]
	s.nextQueue = s.nextQueue[:0]
	s.dfs = s.dfs[:0]
	s.placedOrder = s.placedOrder[:0]
}

func (s *overlayScratch) ensureMaps() {
	if s.frameGKs == nil {
		s.frameGKs = make(map[GlobalKey]NodeID)
	}
	if s.frameRefs == nil {
		s.frameRefs = make(map[*Ref]NodeID)
	}
	if s.frameOverflowStates == nil {
		s.frameOverflowStates = make(map[*OverflowState]NodeID)
	}
	if s.ovPendingRefs == nil {
		s.ovPendingRefs = make(map[*Ref]NodeID)
	}
	if s.seenTextStates == nil {
		s.seenTextStates = make(map[*TextFieldState]NodeID)
	}
	if s.frameScrollControllers == nil {
		s.frameScrollControllers = make(map[*ScrollController]NodeID)
	}
	if s.ovPendingScrollControllers == nil {
		s.ovPendingScrollControllers = make(map[*ScrollController]NodeID)
	}
	if s.ovProcessed == nil {
		s.ovProcessed = make(map[NodeID]struct{})
	}
	if s.placedReady == nil {
		s.placedReady = make(map[NodeID]struct{})
	}
	if s.pendingSet == nil {
		s.pendingSet = make(map[NodeID]struct{})
	}
	if s.cleanVerified == nil {
		s.cleanVerified = make(map[NodeID]struct{})
	}
}

func (s *overlayScratch) clearAll() {
	clear(s.queue)
	s.queue = s.queue[:0]
	clear(s.nextQueue)
	s.nextQueue = s.nextQueue[:0]
	s.dfs = s.dfs[:0]
	s.placedOrder = s.placedOrder[:0]
	clear(s.frameGKs)
	clear(s.frameRefs)
	if len(s.frameOverflowStates) > overflowScratchRetainCap {
		s.frameOverflowStates = nil
	} else {
		clear(s.frameOverflowStates)
	}
	clear(s.ovPendingRefs)
	clear(s.seenTextStates)
	clear(s.frameScrollControllers)
	clear(s.ovPendingScrollControllers)
	clear(s.ovProcessed)
	clear(s.placedReady)
	clear(s.pendingSet)
	clear(s.cleanVerified)
}

type overlayPhaseResult struct {
	layoutsChanged  bool
	mainRecovered   bool
	needMainRestart bool
}

type fastPathPanic struct {
	ovID     NodeID
	pep      phaseErrorPanic
	isLayout bool
}

type presentRestartState struct {
	forceStyleAndLayout       bool
	forceSummary              bool
	forceOverlays             bool
	phase1Ran                 bool
	hadPhase1                 bool
	mainRecovered             bool
	hadOverlayReconcile       bool
	vpChanged                 bool
	vpChangedEver             bool
	overlayOrderPublished     bool
	skipPaint                 bool
	publishStage              framePublishStage
	emptyRootStaged           bool
	width                     float32
	height                    float32
	scale                     float32
	baseTheme                 *Theme
	baseDir                   LayoutDirection
	trackOracle               bool
	oracleStyleDone           bool
	oracleLayoutDone          bool
	oracleSummaryDone         bool
	builtOverlays             map[NodeID]struct{}
	tombstoneGKs              map[GlobalKey]struct{}
	purgedRefHosts            map[*Ref]NodeID
	purgedNodeHosts           map[NodeID]NodeID
	retriedFaultOverlays      []NodeID
	phase1Refs                map[*Ref]NodeID
	phase1RefsPending         bool
	needLiveRefCommit         bool
	phase1TextStates          map[*TextFieldState]NodeID
	phase1TextPending         bool
	needLiveTextCommit        bool
	phase1ScrollControllers   map[*ScrollController]NodeID
	phase1ScrollPending       bool
	needLiveScrollCtrlCommit  bool
	fastPathPanic             *fastPathPanic
	mainLayoutsChanged        bool
	overlayLayoutsChanged     bool
	mainPostLayoutChanged     bool
	hadPostLayoutReconcile    bool
	deferredHandleAuditNeeded bool
	truncatedVSIDs            map[NodeID]struct{}
	frameStage2Count          int
	postLayoutPlacedBuf       [postLayoutPlacedInlineCap]NodeID
	postLayoutPlacedLen       int
	postLayoutPlacedExtra     []NodeID
	deactivatedOverlays       []NodeID
	nestedHiddenDismissals    []pendingHiddenDismiss
	relocatedOverlays         [maxActiveOverlays]NodeID
	relocatedLen              int
	prevOverlays              [maxActiveOverlays]NodeID
	prevOverlaysLen           int
	prevOverlaysInit          bool
	frameCutoffSeq            uint64
	scrollBatch               scrollCmdBatch
	revealTx                  editableRevealRoundTx
	scrollUndo                scrollFrameUndo
	explicitBuf               [4]executedExplicitScroll
	explicitLen               int
	explicitExtra             []executedExplicitScroll
	hadExplicitScroll         bool
	suppressedFocusSeq        uint64
	consumedOwnersBuf         [4]scrollConsumedOwner
	consumedOwnersLen         int
	consumedOwnersExtra       []scrollConsumedOwner
}

func (st *presentRestartState) capturePrevOverlaysOnce(overlays []NodeID) {
	if st == nil || st.prevOverlaysInit {
		return
	}
	st.prevOverlaysInit = true
	st.prevOverlaysLen = copy(st.prevOverlays[:], overlays)
}

func (st *presentRestartState) recordNestedHiddenDismiss(item pendingHiddenDismiss) {
	if st == nil || item.ticket == nil || item.onDismiss == nil {
		return
	}
	for i := range st.nestedHiddenDismissals {
		if st.nestedHiddenDismissals[i].ticket == item.ticket {
			return
		}
	}
	st.nestedHiddenDismissals = append(st.nestedHiddenDismissals, item)
}

func (st *presentRestartState) recordRelocatedOverlay(t *treeStore, id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	for i := range st.relocatedLen {
		if st.relocatedOverlays[i] == id {
			return
		}
	}
	if st.relocatedLen >= len(st.relocatedOverlays) {
		kept := 0
		for i := range st.relocatedLen {
			candID := st.relocatedOverlays[i]
			n := t.arena.resolve(candID)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
			if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
				continue
			}
			st.relocatedOverlays[kept] = candID
			kept++
		}
		st.relocatedLen = kept
		if st.relocatedLen >= len(st.relocatedOverlays) {
			st.overlayLayoutsChanged = true
			return
		}
	}
	st.relocatedOverlays[st.relocatedLen] = id
	st.relocatedLen++
}

func (st *presentRestartState) recordTombstone(gk GlobalKey) {
	if st == nil || !gk.Valid() {
		return
	}
	if st.tombstoneGKs == nil {
		st.tombstoneGKs = make(map[GlobalKey]struct{})
	}
	st.tombstoneGKs[gk] = struct{}{}
}

func (st *presentRestartState) importPhase1Tombstones(seen map[GlobalKey]NodeID) {
	if st == nil || len(seen) == 0 {
		return
	}
	for gk, id := range seen {
		if id == 0 {
			st.recordTombstone(gk)
		}
	}
}

func (st *presentRestartState) markBuiltOverlay(id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	if st.builtOverlays == nil {
		st.builtOverlays = make(map[NodeID]struct{})
	}
	st.builtOverlays[id] = struct{}{}
}

func (st *presentRestartState) hasBuiltOverlay(id NodeID) bool {
	if st == nil || len(st.builtOverlays) == 0 {
		return false
	}
	_, ok := st.builtOverlays[id]
	return ok
}

func (st *presentRestartState) purgeBuiltOverlay(id NodeID) {
	if st == nil || len(st.builtOverlays) == 0 {
		return
	}
	delete(st.builtOverlays, id)
}

func (st *presentRestartState) purgeBuiltOverlaysInSubtree(roots []*RenderNode) {
	if st == nil || len(st.builtOverlays) == 0 || len(roots) == 0 {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if n.isOverlayHost() {
			delete(st.builtOverlays, n.id)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (st *presentRestartState) markNeedLiveRefCommit() {
	if st == nil {
		return
	}
	st.needLiveRefCommit = true
	st.phase1RefsPending = false
	st.phase1Refs = nil
	st.needLiveTextCommit = true
	st.phase1TextPending = false
	st.phase1TextStates = nil
}

func (st *presentRestartState) markNeedLiveScrollCtrlCommit() {
	if st == nil {
		return
	}
	st.needLiveScrollCtrlCommit = true
	st.phase1ScrollPending = false
	st.phase1ScrollControllers = nil
}

func (st *presentRestartState) markHandleOwnershipChanged() {
	if st != nil {
		st.deferredHandleAuditNeeded = true
	}
}

func (st *presentRestartState) recordTruncatedVS(id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	if st.truncatedVSIDs == nil {
		st.truncatedVSIDs = make(map[NodeID]struct{}, 4)
	}
	st.truncatedVSIDs[id] = struct{}{}
}

func (st *presentRestartState) recordPhase1Handles(p1 *phase1State, hadDeferred bool) {
	if st == nil || p1 == nil {
		return
	}
	st.markHandleOwnershipChanged()
	if hadDeferred {
		st.markNeedLiveRefCommit()
		st.markNeedLiveScrollCtrlCommit()
		return
	}
	st.phase1Refs = p1.seenRefs
	st.phase1RefsPending = true
	st.phase1TextStates = p1.seenTextStates
	st.phase1TextPending = true
	st.phase1ScrollControllers = p1.seenScrollControllers
	st.phase1ScrollPending = true
}

func (st *presentRestartState) recordPostLayoutPlaced(id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	if st.postLayoutPlacedLen < len(st.postLayoutPlacedBuf) {
		st.postLayoutPlacedBuf[st.postLayoutPlacedLen] = id
		st.postLayoutPlacedLen++
		return
	}
	st.postLayoutPlacedExtra = append(st.postLayoutPlacedExtra, id)
}

func (st *presentRestartState) clearFastPathPanicForOverlay(ovID NodeID) {
	if st != nil && st.fastPathPanic != nil && st.fastPathPanic.ovID == ovID {
		st.fastPathPanic = nil
	}
}

type overlayRunCtx struct {
	baseTheme       *Theme
	baseDir         LayoutDirection
	width           float32
	height          float32
	scale           float32
	viewport        Rect
	forceAll        bool
	mainLayoutsRan  bool
	vpChanged       bool
	hasPendingBuild bool
	res             overlayPhaseResult
}

func clearPendingFaultDismissIfInactive(ovNode *RenderNode) {
	if ov := ovNode.overlayCold(); ov != nil && !ov.faultActive && ov.faultDismiss.isPendingOrRetrying() {
		ov.faultDismiss = faultDismissIdle
	}
}

func (p *framePipeline) stageFinalFrameBindings(root *RenderNode, st *presentRestartState) {
	if p == nil || p.tree == nil || st == nil {
		return
	}
	t := p.tree
	sc := &p.publishScratch

	// 1. Refs (conditional staging).
	if root == nil || st.needLiveRefCommit || st.phase1RefsPending || p.pendingBindingsSync {
		sc.refsReady = true
		clear(sc.stagedRefs)
		if root == nil || st.needLiveRefCommit || p.pendingBindingsSync || len(t.overlays) > 0 {
			collectLiveRefsInto(root, &sc.stagedRefs)
		} else if len(st.phase1Refs) > 0 {
			if sc.stagedRefs == nil {
				sc.stagedRefs = make(map[*Ref]NodeID, len(st.phase1Refs))
			}
			maps.Copy(sc.stagedRefs, st.phase1Refs)
		}
		sc.refsChanged = !maps.Equal(t.refs, sc.stagedRefs)
	} else {
		sc.refsReady = false
		sc.refsChanged = false
	}

	// 2. TextFieldHosts (conditional staging + pre-PONR ownership validation + zero external writes).
	if root == nil || st.needLiveTextCommit || st.phase1TextPending || p.pendingBindingsSync {
		sc.textReady = true
		clear(sc.stagedTextStates)
		if root == nil || st.needLiveTextCommit || p.pendingBindingsSync || len(t.overlays) > 0 {
			collectLiveTextFieldHostsInto(root, &sc.stagedTextStates)
		} else if len(st.phase1TextStates) > 0 {
			if sc.stagedTextStates == nil {
				sc.stagedTextStates = make(map[*TextFieldState]NodeID, len(st.phase1TextStates))
			}
			maps.Copy(sc.stagedTextStates, st.phase1TextStates)
		}
		t.validateTextFieldHostAppOwnership(sc.stagedTextStates)
		sc.textChanged = t.stageTextFieldHosts(sc.stagedTextStates, &sc.nextTextHosts)
	} else {
		sc.textReady = false
		sc.textChanged = false
	}

	// 3. ScrollControllers (conditional staging).
	if root == nil || st.needLiveScrollCtrlCommit || st.phase1ScrollPending || p.pendingBindingsSync {
		sc.scrollReady = true
		clear(sc.stagedScrollCtrls)
		if root == nil || st.needLiveScrollCtrlCommit || p.pendingBindingsSync || len(t.overlays) > 0 {
			collectLiveScrollControllersInto(root, &sc.stagedScrollCtrls)
		} else if len(st.phase1ScrollControllers) > 0 {
			if sc.stagedScrollCtrls == nil {
				sc.stagedScrollCtrls = make(map[*ScrollController]NodeID, len(st.phase1ScrollControllers))
			}
			maps.Copy(sc.stagedScrollCtrls, st.phase1ScrollControllers)
		}
		sc.scrollChanged = !maps.Equal(t.scrollControllers, sc.stagedScrollCtrls)
	} else {
		sc.scrollReady = false
		sc.scrollChanged = false
	}
}

func (p *framePipeline) commitStagedFinalFrameState(_ *RenderNode, st *presentRestartState) {
	if p == nil || p.tree == nil || st == nil {
		return
	}
	t := p.tree
	sc := &p.publishScratch
	if sc.refsReady {
		if sc.refsChanged {
			t.commitStagedRefs(&sc.stagedRefs)
		}
		st.needLiveRefCommit = false
		st.phase1RefsPending = false
		st.phase1Refs = nil
	}
	if sc.textReady {
		if sc.textChanged {
			t.commitStagedTextFieldHosts(&sc.stagedTextStates, &sc.nextTextHosts)
		}
		st.needLiveTextCommit = false
		st.phase1TextPending = false
		st.phase1TextStates = nil
	}
	if sc.scrollReady {
		if sc.scrollChanged {
			t.commitStagedScrollControllers(&sc.stagedScrollCtrls)
		}
		st.needLiveScrollCtrlCommit = false
		st.phase1ScrollPending = false
		st.phase1ScrollControllers = nil
	}
	p.pendingBindingsSync = false
	for _, ovID := range st.retriedFaultOverlays {
		clearPendingFaultDismissIfInactive(t.arena.resolve(ovID))
	}
	for _, ovID := range t.overlays {
		clearPendingFaultDismissIfInactive(t.arena.resolve(ovID))
	}
	if !p.verifyOnly && p.win != nil {
		p.processRemainingScrollCommands(st)
		p.resolveFinalScrollFocusSuppression(st)
		p.finalizeDroppedEditableReveals(st)
		p.finalizeScrollBatchBeforeOracle(st)
	}
}

// runPresentStagesWithRestart is a thin wrapper over the shared staged + PONR
// commit core used by Oracle verification and white-box tests.
func (p *framePipeline) runPresentStagesWithRestart(st *presentRestartState) *RenderNode {
	normalReturn := false
	defer func() {
		if !normalReturn {
			p.unwindPresentFailure(st)
		}
	}()
	p.beginStyleAnimTx()
	p.beginOverlayPublishTx()
	root := p.runPresentStagesStaged(st)
	p.stageFinalFrameBindings(root, st)
	p.commitFramePublish(root, st, false)
	normalReturn = true
	return root
}

func (p *framePipeline) runPresentStagesStaged(st *presentRestartState) *RenderNode {
	p.tree.presentedScale = normalizeScale(st.scale)
	st.capturePrevOverlaysOnce(p.tree.overlays)
	p.freezeScrollBatchForFrame(st)
	for {
		st.publishStage = publishStageNone
		st.emptyRootStaged = false
		if len(st.truncatedVSIDs) > 0 {
			clear(st.truncatedVSIDs)
		}
		root := p.tree.rootNode()
		if root == nil {
			st.emptyRootStaged = true
			if !st.skipPaint && p.stageEmptyFrameClear(st.baseTheme, st.width, st.height, st.scale) {
				st.publishStage = publishStageEmptyClearStaged
			}
			return nil
		}
		if st.vpChanged {
			p.render.visualStale = true
		}
		if !p.verifyOnly && p.win != nil && (root.dirty&(dirtyStyle|subDirtyStyle) != 0 || root.inhDirtyMask() != 0) {
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		forceStyle := st.forceStyleAndLayout && !st.oracleStyleDone
		prevRounds := p.frameRecoveryRounds
		p.runStylePhaseTx(root, st.baseTheme, st.baseDir, forceStyle, st)
		if p.frameRecoveryRounds != prevRounds {
			st.mainRecovered = true
		}
		if st.trackOracle {
			st.oracleStyleDone = true
		}
		root = p.tree.rootNode()
		if root == nil {
			continue
		}
		forceLayout := st.forceStyleAndLayout && !st.oracleLayoutDone
		layoutsBefore := p.counters.Layouts
		prevRounds = p.frameRecoveryRounds
		p.runLayoutPhaseTx(root, st.width, st.height, st.scale, forceLayout, st)
		if p.frameRecoveryRounds != prevRounds {
			st.mainRecovered = true
		}
		if st.trackOracle {
			st.oracleLayoutDone = true
		}
		mainLayoutsRan := p.counters.Layouts != layoutsBefore
		if mainLayoutsRan {
			st.mainLayoutsChanged = true
		}
		root = p.tree.rootNode()
		if root == nil {
			continue
		}
		if shouldSyncMainPinnedRows(len(p.tree.pinnedRowIDs), st.forceStyleAndLayout, st.phase1Ran, st.mainRecovered, mainLayoutsRan, st.vpChanged, p.pendingBindingsSync, p.styleTx.effectActiveChanged) {
			p.syncPinnedRowBindingsForDomain(st, nil, 0, st.scale)
		}
		if p.runPostLayoutPhaseForDomain(st, nil, 0) {
			st.mainRecovered = true
			st.mainPostLayoutChanged = false
			continue
		}
		needOverlay := st.forceOverlays ||
			st.phase1Ran ||
			st.mainRecovered ||
			st.mainPostLayoutChanged ||
			mainLayoutsRan ||
			st.vpChanged ||
			!st.scrollBatch.empty() ||
			(p.win != nil && !p.verifyOnly && p.win.scroll.offsetsDirty) ||
			root.dirty&subDirtyOverlay != 0
		if needOverlay {
			if p.tree.overlayHostCount == 0 && len(p.tree.overlays) == 0 {
				clearOverlaySubDirty(root)
				p.tree.activeModalID = 0
				st.fastPathPanic = nil
				st.phase1Ran = false
				st.mainRecovered = false
				st.mainPostLayoutChanged = false
			} else {
				res := p.runOverlayPhase(root, st, mainLayoutsRan)
				if res.layoutsChanged {
					st.overlayLayoutsChanged = true
				}
				if res.mainRecovered {
					st.mainRecovered = true
				}
				if res.needMainRestart {
					st.phase1Ran = false
					st.mainRecovered = true
					st.mainPostLayoutChanged = false
					continue
				}
				st.phase1Ran = false
				st.mainRecovered = false
				st.mainPostLayoutChanged = false
			}
		}
		if st.deferredHandleAuditNeeded {
			if p.validateFinalLiveTreeUniqueHandles(st) {
				st.mainRecovered = true
				st.mainPostLayoutChanged = false
				continue
			}
		}
		p.processEditableCaretReveals(root, st)
		st.vpChanged = false
		viewport := Rect{Width: st.width, Height: st.height}
		forceSummary := st.forceSummary && !st.oracleSummaryDone
		p.runSummaryPhase(root, st.baseTheme, viewport, forceSummary)
		if st.trackOracle {
			st.oracleSummaryDone = true
		}
		p.resolveEditableFrames(root, st.scale)
		if st.skipPaint {
			return p.tree.rootNode()
		}
		p.layoutResetInPaint = false
		p.overlayUnmountedInPaint = false
		if !p.runPaintPhaseTx(root, st.baseTheme, st.width, st.height, st.scale, st) {
			return p.tree.rootNode()
		}
		p.rollbackEditableCaretRevealRound(st)
		st.mainRecovered = true
	}
}

func (p *framePipeline) runOverlayPhase(root *RenderNode, st *presentRestartState, mainLayoutsRan bool) overlayPhaseResult {
	p.checkWritablePhase("runOverlayPhase")
	ctx := &overlayRunCtx{
		baseTheme:      st.baseTheme,
		baseDir:        st.baseDir,
		width:          st.width,
		height:         st.height,
		scale:          normalizeScale(st.scale),
		viewport:       Rect{Width: st.width, Height: st.height},
		forceAll:       st.forceOverlays,
		mainLayoutsRan: mainLayoutsRan,
		vpChanged:      st.vpChanged,
	}
	if !st.forceOverlays && !st.phase1Ran && !st.mainRecovered && !st.mainPostLayoutChanged && p.canRunOverlayFastPath(root, ctx, st) {
		done, res, fp := p.runOverlayFastPath(root, ctx, st)
		if fp != nil {
			st.fastPathPanic = fp
		}
		if done {
			return res
		}
	}
	return p.runOverlaySlowPath(root, ctx, st)
}

func (p *framePipeline) overlayTriggerAndFlip(ov *overlayCold, anchor anchorGeometry) (trigger Rect, inheritBesideFlip bool) {
	trigger = anchor.rect
	if anchor.kind == anchorRootFallback || anchor.kind == anchorModalViewportCenter {
		trigger = Rect{}
	}
	if ov.spec.placement == OverlayBeside && anchor.hostOverlay != 0 {
		if hostNode := p.tree.arena.resolve(anchor.hostOverlay); hostNode != nil {
			if hostOv := hostNode.overlayCold(); hostOv != nil && hostOv.spec.placement == OverlayBeside && hostOv.flippedHorizontal {
				inheritBesideFlip = true
			}
		}
	}
	return trigger, inheritBesideFlip
}

func (p *framePipeline) overlayNeedsLayoutAndPlace(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	visRoot *RenderNode,
	ctx *overlayRunCtx,
	st *presentRestartState,
	needBuild bool,
	prevActive bool,
) bool {
	if needBuild || !prevActive || ctx.forceAll || ctx.vpChanged ||
		ov.ovDirty&(ovDirtySpec|ovDirtyLayout) != 0 ||
		p.overlayNeedsMatchResync(ov, visRoot, ctx.width) ||
		(st != nil && st.fastPathPanic != nil && st.fastPathPanic.isLayout && st.fastPathPanic.ovID == ovNode.id) {
		return true
	}
	if ov.anchorHostOverlay != anchor.hostOverlay {
		return true
	}
	if visRoot == nil {
		return ov.placed != (PlacedOverlay{}) || ov.lastAnchorDir != 0 || ov.lastInheritBesideFlip
	}
	trigger, inheritBesideFlip := p.overlayTriggerAndFlip(ov, anchor)
	if trigger != ov.placed.TriggerRect || ov.lastAnchorDir != anchor.dir {
		return true
	}
	return ov.spec.placement == OverlayBeside && anchor.hostOverlay != 0 && inheritBesideFlip != ov.lastInheritBesideFlip
}

func (p *framePipeline) canRunOverlayFastPath(root *RenderNode, ctx *overlayRunCtx, st *presentRestartState) bool {
	if root == nil {
		return true
	}
	hasVirtual := p.tree.virtualScrollCount > 0
	if hasVirtual && st != nil && st.scrollBatch.hasUnconsumed() {
		return false
	}
	if p.tree.overlayHostCount != len(p.tree.overlays) {
		return false
	}
	multiOverlay := len(p.tree.overlays) > 1
	if multiOverlay && (ctx.mainLayoutsRan || ctx.vpChanged) {
		return false
	}
	dirtyStyleCount := 0
	hasCrossLayerDep := false
	for i, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagHidden != 0 {
			return false
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive || ov.faultActive || ov.faultCloseID.Valid() || ov.faultDismiss != faultDismissIdle {
			return false
		}
		if ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(ovNode) {
			return false
		}
		if multiOverlay {
			visRoot := firstLayoutVisualChildNode(ovNode)
			if ov.ovDirty&ovDirtyLayout != 0 || ov.pendingInhMask != 0 || p.overlayNeedsMatchResync(ov, visRoot, ctx.width) {
				return false
			}
		}
		anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, nil, nil, nil, false, false)
		if !anchor.kind.isResolved() {
			return false
		}
		if hasVirtual && !p.canRunOverlayFastPathVirtualScroll(ovNode, ov, anchor, ctx, st, multiOverlay) {
			return false
		}
		// Allow forward-ordered multi-overlay pure scrolling on the fast path;
		// fall back to slow path when an overlay depends on a later sibling.
		if anchor.hostOverlay != 0 && indexOfNodeID(p.tree.overlays[:i], anchor.hostOverlay) < 0 {
			return false
		}
		if ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0 {
			dirtyStyleCount++
		}
		if anchor.hostOverlay != 0 || enclosingOverlay(ovNode.parentPtr) != nil {
			hasCrossLayerDep = true
		}
	}
	if multiOverlay && dirtyStyleCount >= 2 && hasCrossLayerDep {
		return false
	}
	return true
}

func (p *framePipeline) runOverlayFastPath(root *RenderNode, ctx *overlayRunCtx, st *presentRestartState) (bool, overlayPhaseResult, *fastPathPanic) {
	p.ovScratch.resetFast()
	if len(p.tree.overlays) == 0 {
		clearOverlaySubDirty(root)
		return true, ctx.res, nil
	}
	multiOverlay := len(p.tree.overlays) > 1
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		ov := ovNode.overlayCold()
		if ovNode == nil || ov == nil || ov.state != overlayActive || ovNode.flags&flagHidden != 0 {
			return false, overlayPhaseResult{}, nil
		}
		// Symmetric guard: an outer layer's paint-only inherited style update may populate a nested layer's pendingInhMask.
		if multiOverlay && ov.pendingInhMask != 0 {
			return false, overlayPhaseResult{}, nil
		}
		needStyle := ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0
		if needStyle {
			if !p.verifyOnly && p.win != nil {
				p.win.ensurePreFrameFocusSnapshot(p.tree)
			}
			styleCtx := overlayInheritedCtxWithFallback(ov, ctx.baseTheme, ctx.baseDir)
			pep := p.resolveOverlayStyleChildrenSafe(ovNode, styleCtx, ov.pendingInhMask, false)
			if pep != nil {
				return false, overlayPhaseResult{}, &fastPathPanic{ovID: ovNode.id, pep: *pep, isLayout: false}
			}
			ov.pendingInhMask = 0
			ov.ovDirty &^= ovDirtyStyle
		}
		visRoot := firstLayoutVisualChildNode(ovNode)
		if multiOverlay && (ov.ovDirty&ovDirtyLayout != 0 || p.overlayNeedsMatchResync(ov, visRoot, ctx.width)) {
			return false, overlayPhaseResult{}, nil
		}
		anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, nil, nil, nil, false, false)
		if !anchor.kind.isResolved() {
			return false, overlayPhaseResult{}, nil
		}
		needLayout := p.overlayNeedsLayoutAndPlace(ovNode, ov, anchor, visRoot, ctx, st, false, true)
		didLayout := false
		if needLayout {
			layoutRes, pep := p.layoutAndPlaceOverlayCore(ovNode, ov, anchor, ctx)
			if pep != nil {
				return false, overlayPhaseResult{}, &fastPathPanic{ovID: ovNode.id, pep: *pep, isLayout: true}
			}
			if layoutRes.layoutsChanged {
				st.recordRelocatedOverlay(p.tree, ovNode.id)
				didLayout = true
			}
		}
		if len(p.tree.pinnedRowIDs) > 0 && (needStyle || didLayout || ctx.vpChanged || p.pendingBindingsSync) {
			p.syncPinnedRowBindingsForDomain(st, nil, ovNode.id, ctx.scale)
		}
		_, _ = p.processScrollCommandsForDomain(st, nil, ovNode.id, nil, nil, nil, nil)
		if ov.ovDirty&ovDirtyPostLayout != 0 {
			clearShortCircuitedOverlayVirtualScrollDirty(ovNode)
		}
		if didLayout || ctx.vpChanged || ov.ovDirty&ovDirtySummary != 0 {
			p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, false)
		}
		if ov.ovDirty&ovDirtyPaint != 0 {
			p.render.visualStale = true
		}
		ov.ovDirty &= ovDirtySemantics | ovDirtySubPaint
	}
	clearOverlaySubDirty(root)
	return true, ctx.res, nil
}

func (p *framePipeline) overlayNeedsMatchResync(ov *overlayCold, visRoot *RenderNode, viewWidth float32) bool {
	if visRoot == nil {
		return ov.lastMatchSig.visualRootID != 0
	}
	if visRoot.layoutID == invalidLayoutID {
		return true
	}
	if !ov.spec.matchWidth && !ov.lastMatchSig.enabled {
		return ov.lastMatchSig.visualRootID != visRoot.id
	}
	rs, _ := visRoot.effectiveResolvedStyle()
	raw := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagStyleHidden != 0)
	return ov.lastMatchSig.enabled != ov.spec.matchWidth ||
		ov.lastMatchSig.visualRootID != visRoot.id ||
		ov.lastMatchSig.viewWidth != viewWidth ||
		ov.lastMatchSig.rawMinWidth != raw.MinSize.Width
}

func (p *framePipeline) runOverlaySlowPath(root *RenderNode, ctx *overlayRunCtx, tx *presentRestartState) overlayPhaseResult {
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
	tx.capturePrevOverlaysOnce(p.tree.overlays)
	s := &p.ovScratch
	s.ensureMaps()
	defer s.clearAll()

	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}

	runBody := func() {
		// Seed tombstones accumulated across restarts in this frame before scanning live keys.
		for gk := range tx.tombstoneGKs {
			s.frameGKs[gk] = 0
		}
		// Seed main-tree GK/Ref baseline and discover direct top-level overlay hosts only.
		s.queue = s.queue[:0]
		if p.scanMainLayerForOverlaySeed(root, s) {
			markHandleOwnershipChanged(tx)
			if p.validateMainDomainUniqueHandles(tx) {
				ctx.res.mainRecovered = true
				ctx.res.needMainRestart = true
				return
			}
		}

		// Process overlays in bounded layered rounds.
		for round := 0; round < maxOverlayRounds && len(s.queue) > 0; round++ {
			progress := p.runOverlayRound(s, ctx, tx)
			if ctx.res.needMainRestart {
				return
			}
			if !progress {
				break
			}
			s.queue, s.nextQueue = s.nextQueue, s.queue[:0]
			clear(s.pendingSet)
			for _, qn := range s.queue {
				s.pendingSet[qn.id] = struct{}{}
			}
		}

		// Monotonic pruning removes hidden/invalid/unbound overlays before reverse reachability classifies cycles vs max-rounds.
		if len(s.queue) > 0 {
			p.pruneUnresolvableOverlays(s, tx)
			p.classifyRemainingOverlays(s, tx)
		}

		// Single atomic publication of tree.overlays in unified six-order.
		p.publishOverlayOrder(root, s, tx, ctx)
		clearOverlaySubDirty(root)
		p.restorePendingOverlayPostLayoutSubDirty()
		// Anti-swallow invariant: fail loud only if the target overlay stayed live and active.
		if tx.fastPathPanic != nil {
			if ovNode := p.tree.arena.resolve(tx.fastPathPanic.ovID); ovNode != nil && ovNode.flags&flagDead == 0 {
				if ov := ovNode.overlayCold(); ov != nil && ov.state == overlayActive {
					panic(tx.fastPathPanic.pep.err)
				}
			}
			tx.fastPathPanic = nil
		}
	}

	if p.shouldTrackPhase() {
		p.tree.app.withBuildPhase(p.tree, runBody)
	} else {
		runBody()
	}
	return ctx.res
}

func (p *framePipeline) pruneUnresolvableOverlays(s *overlayScratch, tx *presentRestartState) {
	for {
		pruned := false
		for _, ovNode := range s.queue {
			if ovNode == nil || ovNode.flags&flagDead != 0 {
				continue
			}
			if _, done := s.ovProcessed[ovNode.id]; done {
				continue
			}
			ov := ovNode.overlayCold()
			if ov == nil {
				delete(s.pendingSet, ovNode.id)
				s.ovProcessed[ovNode.id] = struct{}{}
				pruned = true
				continue
			}
			if p.handleOverlayHiddenOrEmpty(ovNode, ov, s, tx) {
				delete(s.pendingSet, ovNode.id)
				pruned = true
				continue
			}
			if sig, err := validateOverlaySpec(ov.spec); err != nil {
				p.rejectOverlay(ovNode, sig, err, s, tx)
				delete(s.pendingSet, ovNode.id)
				s.ovProcessed[ovNode.id] = struct{}{}
				pruned = true
				continue
			}
			anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, false, true)
			switch anchor.kind {
			case anchorSelfRejected:
				p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectSelfAnchor}, errOverlaySelfAnchor, s, tx)
			case anchorInvalid:
				p.deactivateOverlayPreservingReject(ovNode, s, tx)
			default:
				continue
			}
			delete(s.pendingSet, ovNode.id)
			s.ovProcessed[ovNode.id] = struct{}{}
			pruned = true
		}
		if !pruned {
			return
		}
	}
}

func (p *framePipeline) classifyRemainingOverlays(s *overlayScratch, tx *presentRestartState) {
	var rem []*RenderNode
	for _, ovNode := range s.queue {
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if _, done := s.ovProcessed[ovNode.id]; done {
			continue
		}
		rem = append(rem, ovNode)
	}
	if len(rem) == 0 {
		return
	}
	maxRoundsSet := make(map[NodeID]struct{}, len(rem))
	for _, ovNode := range rem {
		ov := ovNode.overlayCold()
		anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, false, true)
		if anchor.kind.isResolved() {
			maxRoundsSet[ovNode.id] = struct{}{}
		}
	}
	for {
		added := false
		for _, ovNode := range rem {
			if _, ok := maxRoundsSet[ovNode.id]; ok {
				continue
			}
			host := p.resolveOverlayDepHost(ovNode, ovNode.overlayCold(), s)
			for cur := host; cur != nil; cur = enclosingOverlay(cur.parentPtr) {
				if _, ok := maxRoundsSet[cur.id]; ok {
					maxRoundsSet[ovNode.id] = struct{}{}
					added = true
					break
				}
			}
		}
		if !added {
			break
		}
	}
	for _, ovNode := range rem {
		if _, isMax := maxRoundsSet[ovNode.id]; isMax {
			p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectMaxRounds}, errOverlayMaxRoundsExceeded, s, tx)
		} else {
			p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectAnchorCycle}, errOverlayAnchorCycle, s, tx)
		}
		delete(s.pendingSet, ovNode.id)
		s.ovProcessed[ovNode.id] = struct{}{}
	}
}

func (p *framePipeline) resolveOverlayDepHost(ovNode *RenderNode, ov *overlayCold, s *overlayScratch) *RenderNode {
	if ov == nil {
		return nil
	}
	spec := ov.spec
	if spec.hasPosition || spec.hasAnchorRect {
		return nil
	}
	if spec.anchorNode != 0 {
		targetID := spec.anchorNode
		if p.tree.arena.isVerifyArena {
			rid, ok := p.tree.verifyMainToRef[spec.anchorNode]
			if !ok {
				return nil
			}
			targetID = rid
		}
		return enclosingOverlay(p.tree.arena.resolve(targetID))
	}
	if spec.anchorRef != nil {
		targetID, _ := p.resolveAnchorRefReadOnly(spec.anchorRef, s.frameRefs, s.ovPendingRefs, s, false)
		if !targetID.Valid() {
			return nil
		}
		return enclosingOverlay(p.tree.arena.resolve(targetID))
	}
	for cur := ovNode.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			return cur
		}
		if !cur.isTransparentHost() {
			return nil
		}
	}
	return nil
}

func (p *framePipeline) runOverlayRound(s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) bool {
	s.nextQueue = s.nextQueue[:0]
	clear(s.pendingSet)
	for _, qn := range s.queue {
		if qn != nil && qn.flags&flagDead == 0 {
			s.pendingSet[qn.id] = struct{}{}
		}
	}
	progress := false
	for idx, ovNode := range s.queue {
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if _, alreadyDone := s.ovProcessed[ovNode.id]; alreadyDone {
			continue
		}
		ctx.hasPendingBuild = p.hasRemainingOverlayWork(s, idx+1)
		status := p.processSingleOverlay(ovNode, s, ctx, tx)
		if ctx.res.needMainRestart {
			return false
		}
		switch status {
		case ovStepDeferred:
			s.nextQueue = append(s.nextQueue, ovNode)
		case ovStepProgressed:
			progress = true
		case ovStepRejectedOrInactive:
			progress = true
		default:
		}
	}
	return progress
}

type overlayStepStatus uint8

const (
	ovStepProgressed overlayStepStatus = iota
	ovStepDeferred
	ovStepRejectedOrInactive
)

func (p *framePipeline) hasRemainingOverlayWork(s *overlayScratch, fromIdx int) bool {
	if len(s.nextQueue) > 0 {
		return true
	}
	for i := fromIdx; i < len(s.queue); i++ {
		n := s.queue[i]
		if n != nil && n.flags&flagDead == 0 {
			return true
		}
	}
	return false
}

func (p *framePipeline) handleOverlayFaultDismissGate(ovNode *RenderNode, ov *overlayCold, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) bool {
	if !ov.spec.modal {
		return false
	}
	switch ov.faultDismiss {
	case faultDismissPending:
		p.forceDismissTopologyAOverlay(ovNode, ov, s, ctx, tx)
		return true
	case faultDismissRetrying:
		if tx.hasRetriedFaultOverlay(ovNode.id) && subtreeHasAnyFailedBoundary(overlayContentChildren(ovNode)) {
			p.forceDismissTopologyAOverlay(ovNode, ov, s, ctx, tx)
			return true
		}
	case faultDismissForced:
		needProbe := ctx.forceAll || ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRunSafe(ovNode)
		if needProbe && p.probeOverlayContentEmpty(ovNode, ov, ctx) {
			ov.faultDismiss = faultDismissIdle
		}
		ov.ovDirty = 0
		ov.pendingInhMask = 0
		s.ovProcessed[ovNode.id] = struct{}{}
		return true
	default:
	}
	return false
}

func (p *framePipeline) processSingleOverlay(ovNode *RenderNode, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) overlayStepStatus {
	ov := ovNode.overlayCold()
	if ov == nil {
		return ovStepRejectedOrInactive
	}
	if !ov.spec.modal {
		ov.faultDismiss = faultDismissIdle
	}
	if p.handleOverlayHiddenOrEmpty(ovNode, ov, s, tx) {
		return ovStepRejectedOrInactive
	}
	if sig, err := validateOverlaySpec(ov.spec); err != nil {
		p.rejectOverlay(ovNode, sig, err, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}
	if p.handleOverlayFaultDismissGate(ovNode, ov, s, ctx, tx) {
		return ovStepRejectedOrInactive
	}
	anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, ctx.hasPendingBuild, true)
	switch anchor.kind {
	case anchorDeferKnown, anchorDeferUnbound:
		return ovStepDeferred
	case anchorSelfRejected:
		p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectSelfAnchor}, errOverlaySelfAnchor, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	case anchorInvalid:
		p.deactivateOverlayPreservingReject(ovNode, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	default:
	}

	if len(s.placedReady) >= maxActiveOverlays {
		p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectMaxLayers, detail: maxActiveOverlays}, errOverlayMaxLayersExceeded, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}

	if ov.spec.modal && ov.faultDismiss == faultDismissRetrying {
		tx.recordRetriedFaultOverlay(ovNode.id)
	}

	needBuild := p.overlayNeedsContentBuild(ovNode, ov, ctx, tx)
	prevActive := ov.state == overlayActive
	if !prevActive {
		ov.openSeq = 0
	}
	if needBuild {
		builtOK, needRestart := p.reconcileOverlayContent(ovNode, ov, s, ctx, tx)
		if needRestart {
			ctx.res.mainRecovered = true
			ctx.res.needMainRestart = true
			return ovStepRejectedOrInactive
		}
		if !builtOK {
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		if tx != nil {
			tx.hadOverlayReconcile = true
		}
		if len(overlayContentChildren(ovNode)) == 0 {
			p.deactivateOverlay(ovNode, overlayInactive, s, tx)
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		tx.markBuiltOverlay(ovNode.id)
	} else {
		// Verify clean reused overlay descendants against frameGKs/frameRefs/frameOverflowStates for cross-domain collisions.
		if p.verifyCleanOverlayDescendants(ovNode, s, ctx, tx) {
			return ovStepRejectedOrInactive
		}
		if len(overlayContentChildren(ovNode)) == 0 {
			p.deactivateOverlay(ovNode, overlayInactive, s, tx)
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
		if !prevActive {
			p.tree.ids.dirty = true
			p.tree.actionsDirty = true
		}
	}

	hadStyleWork := ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0
	styleCtx := overlayInheritedCtxWithFallback(ov, ctx.baseTheme, ctx.baseDir)
	styleRecovered, needRestart, styleErr := p.runOverlayStylePhase(ovNode, styleCtx, s, tx, needBuild && ctx.forceAll)
	if styleErr != nil {
		panic(styleErr)
	}
	if needRestart {
		ctx.res.mainRecovered = true
		ctx.res.needMainRestart = true
		return ovStepRejectedOrInactive
	}

	visRoot := firstLayoutVisualChildNode(ovNode)
	didLayout := false
	needLayout := p.overlayNeedsLayoutAndPlace(ovNode, ov, anchor, visRoot, ctx, tx, needBuild, prevActive) ||
		(visRoot != nil && visRoot.layoutID != invalidLayoutID && p.tree.layout.HasPendingInSubtree(visRoot.layoutID))
	if needLayout {
		layoutRes := p.layoutAndPlaceOverlay(ovNode, ov, anchor, s, ctx, tx)
		if layoutRes.needMainRestart {
			ctx.res.mainRecovered = true
			ctx.res.needMainRestart = true
			return ovStepRejectedOrInactive
		}
		if layoutRes.layoutsChanged {
			tx.recordRelocatedOverlay(p.tree, ovNode.id)
			didLayout = true
		}
	} else {
		ov.ovDirty &^= ovDirtyLayout
	}

	if shouldForceDismissTopologyARetry(ovNode, ov) {
		p.forceDismissTopologyAOverlay(ovNode, ov, s, ctx, tx)
		return ovStepRejectedOrInactive
	}

	if len(p.tree.pinnedRowIDs) > 0 && (needBuild || !prevActive || hadStyleWork || styleRecovered || didLayout || ctx.vpChanged || ctx.forceAll || p.pendingBindingsSync) {
		p.syncPinnedRowBindingsForDomain(tx, s, ovNode.id, ctx.scale)
	}
	if p.runPostLayoutPhaseForDomain(tx, s, ovNode.id) {
		ctx.res.mainRecovered = true
		ctx.res.needMainRestart = true
		return ovStepRejectedOrInactive
	}
	// Publish all surviving handles in this Overlay layer (including short-circuited
	// and budget-truncated VirtualScroll rows) for downstream overlays in this frame.
	// If any handle collides with an already-winning live owner, arbitrate up through
	// this overlay layer immediately and restart so polluted maps never reach downstream overlays.
	if publishOverlayLayerFullToMaps(p.tree, s, ovNode.id, overlayContentChildren(ovNode)) {
		markHandleOwnershipChanged(tx)
		if p.validateOverlayPrefixUniqueHandles(tx, s, ovNode.id) {
			ctx.res.mainRecovered = true
			ctx.res.needMainRestart = true
			return ovStepRejectedOrInactive
		}
	}
	if shouldForceDismissTopologyARetry(ovNode, ov) {
		p.forceDismissTopologyAOverlay(ovNode, ov, s, ctx, tx)
		return ovStepRejectedOrInactive
	}
	p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, didLayout || ctx.vpChanged || needBuild || ctx.forceAll)
	if ov.ovDirty&ovDirtyPaint != 0 || needBuild || !prevActive || didLayout {
		p.render.visualStale = true
	}
	if needBuild || !prevActive {
		ov.ovDirty |= ovDirtySemantics
	}
	keepDirty := ovDirtySemantics | ovDirtySubPaint
	if overlayHasPendingPostLayout(ovNode) {
		keepDirty |= ovDirtyPostLayout
	}
	ov.ovDirty &= keepDirty
	s.ovProcessed[ovNode.id] = struct{}{}
	s.placedReady[ovNode.id] = struct{}{}
	s.placedOrder = append(s.placedOrder, ovNode.id)

	// Discover direct nested overlays inside this layer only after this layer succeeds.
	for _, ch := range overlayContentChildren(ovNode) {
		p.discoverDirectNestedOverlays(ch, s)
	}
	return ovStepProgressed
}

func shouldForceDismissTopologyARetry(ovNode *RenderNode, ov *overlayCold) bool {
	return ov.spec.modal &&
		ov.faultDismiss == faultDismissRetrying &&
		subtreeHasAnyFailedBoundary(overlayContentChildren(ovNode))
}

func (p *framePipeline) verifyCleanOverlayDescendants(ovNode *RenderNode, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) (needRestart bool) {
	if _, dup := s.cleanVerified[ovNode.id]; dup {
		return false
	}
	caught := p.scanOverlayDescendantsConflictsSafe(ovNode, s)
	if caught == nil {
		s.cleanVerified[ovNode.id] = struct{}{}
		return false
	}
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	p.recoverBoundaryCascadeTx(ovNode.parentPtr, recoveredToError(caught), ctx.baseTheme, ctx.baseDir, s, tx, nil)
	ctx.res.mainRecovered = true
	ctx.res.needMainRestart = true
	return true
}

func (p *framePipeline) overlayNeedsContentBuild(ovNode *RenderNode, ov *overlayCold, ctx *overlayRunCtx, tx *presentRestartState) bool {
	if ov.ovDirty&(ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(ovNode) {
		return true
	}
	if tx != nil && tx.hasBuiltOverlay(ovNode.id) {
		return false
	}
	return ov.state != overlayActive || ctx.forceAll
}

func (p *framePipeline) ovHostSubNeedsRun(ovNode *RenderNode) bool {
	return nodeBuildSubNeedsRun(ovNode, p.tree.app)
}

func (p *framePipeline) reconcileOverlayContent(ovNode *RenderNode, ov *overlayCold, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) (builtOK, needRestart bool) {
	tx.clearFastPathPanicForOverlay(ovNode.id)
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	savedClose := detachOverlayFaultClose(ovNode)
	oldChildren := slices.Clone(ovNode.children)
	localSt := newPhase1State(t)
	baseCx := t.baseCx()
	baseCx.now = p.now
	baseCx.theme = ctx.baseTheme
	baseCx.layoutDir = ctx.baseDir
	localSt.baseCx = baseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = p.enqueueBoundaryError
	}
	maps.Copy(localSt.seenGlobalKeys, s.frameGKs)
	for r, id := range s.frameRefs {
		localSt.recordSeenRef(r, id)
	}
	for os, id := range s.frameOverflowStates {
		localSt.recordSeenOverflowState(os, id)
	}
	for ts, id := range s.seenTextStates {
		localSt.recordSeenTextState(ts, id)
	}
	for c, id := range s.frameScrollControllers {
		localSt.recordSeenScrollController(c, id)
	}
	sub := ovNode.cold.buildSub
	rec := sub.beginRecord()
	committed := false
	var caught any
	var ovPath string
	if localSt.oracle != nil {
		ovPath = canonicalPathOfNode(ovNode)
	}
	func() {
		defer func() {
			if !committed {
				sub.abortRecord()
			}
			if r := recover(); r != nil {
				caught = r
			}
		}()
		bodyCx := t.buildNodeCx(ovNode, baseCx)
		bodyCx.readTarget = rec
		el := ov.spec.content(bodyCx)
		parentMigrated := ov.pendingParentMigrated
		ov.pendingParentMigrated = false
		ovPrevText := ColorText
		if ov.hasPresentedInheritedTextColor {
			ovPrevText = ov.presentedInheritedTextColor
		}
		ovPrevTheme := ov.presentedTheme
		if ov.state != overlayActive || ovPrevTheme == nil {
			ovPrevTheme = nodePresentedTheme(t, ovNode)
		}
		t.replaceSingleChild(localSt, ovNode, bodyCx, el, parentMigrated, ovPath, ovPrevText, ovPrevTheme)
		sub.commitRecord()
		if !p.overlayTx.deferOverlayAnimReconcile(ovNode.id, rec.stillMoving, rec.delayWakeAt) && t.canRecordAnimState() {
			t.anim.setReconcileMoving(ovNode.id, rec.stillMoving)
			t.anim.setDelayWake(ovNode.id, delaySlotReconcile, rec.delayWakeAt)
		}
		committed = true
	}()
	if caught != nil {
		if isUncatchablePanic(caught) {
			if savedClose != nil {
				ovNode.children = append(ovNode.children, savedClose)
			}
			panic(caught)
		}
		err := recoveredToError(caught)
		if savedClose != nil {
			ov.faultCloseID = 0
			p.stageSubtreeUnmount([]*RenderNode{savedClose})
		}
		var extraPurged *purgedFaultMeta
		if tx != nil && enclosingOverlay(ovNode.parentPtr) != nil {
			var meta purgedFaultMeta
			collectPurgedFaultMeta(oldChildren, ovNode.id, nil, &meta)
			collectPurgedFaultMeta(localSt.claimedOrder, ovNode.id, nil, &meta)
			collectPurgedFaultMeta(localSt.detachedRoots, ovNode.id, localSt.activeNodes, &meta)
			mergePurgedHostMapsIntoMeta(localSt.purgedRefHosts, localSt.purgedNodeHosts, &meta)
			extraPurged = &meta
		}
		p.rollbackOverlayBuild(localSt, ovNode, oldChildren, s, tx)
		p.recoverBoundaryCascadeTx(ovNode.parentPtr, err, ctx.baseTheme, ctx.baseDir, s, tx, extraPurged)
		return false, true
	}
	if savedClose != nil {
		ovNode.children = append(ovNode.children, savedClose)
	}

	t.finalizeDetached(localSt)
	tx.importPhase1FaultTracking(localSt)
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}

	// Propagate NodeID(0) tombstones and refresh overlay scratch maps via
	// read/write-separated primitives.
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, s, tx)
		}
	}
	purgeDeadOrUnmountedFromOverlayMaps(t, s, nil)
	publishLiveSubtreeToOverlayMaps(t, s, ovNode.id, overlayContentChildren(ovNode))
	markHandleOwnershipChanged(tx)
	ov.ovDirty &^= ovDirtySpec | ovDirtyContent | ovDirtySubReconcile
	return true, false
}

func (p *framePipeline) recordSubtreeOverlayTombstones(roots []*RenderNode, excludeID NodeID, visited map[NodeID]struct{}, s *overlayScratch, tx *presentRestartState) {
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
			p.recordOverlayTombstone(gk, s, tx)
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

func (p *framePipeline) rollbackOverlayBuild(localSt *phase1State, ovNode *RenderNode, oldChildren []*RenderNode, s *overlayScratch, tx *presentRestartState) {
	tx.purgeBuiltOverlay(ovNode.id)
	tx.clearFastPathPanicForOverlay(ovNode.id)
	tx.purgeBuiltOverlaysInSubtree(oldChildren)
	var inactiveDetached []*RenderNode
	for _, r := range localSt.detachedRoots {
		if r == nil || r == ovNode || r.flags&flagDead != 0 {
			continue
		}
		if _, live := localSt.activeNodes[r.id]; !live {
			inactiveDetached = append(inactiveDetached, r)
		}
	}
	tx.purgeBuiltOverlaysInSubtree(inactiveDetached)
	for _, u := range localSt.claimedOrder {
		if u != nil && u != ovNode {
			tx.purgeBuiltOverlaysInSubtree([]*RenderNode{u})
		}
	}
	if len(localSt.pendingMount) > 0 {
		clear(localSt.pendingMount)
		localSt.pendingMount = localSt.pendingMount[:0]
	}
	if s != nil {
		var unmounted []*RenderNode
		unmounted = append(unmounted, collectLiveSubtreeNodes(oldChildren)...)
		unmounted = append(unmounted, collectLiveSubtreeNodes(inactiveDetached)...)
		for _, u := range localSt.claimedOrder {
			if u != nil && u != ovNode {
				unmounted = append(unmounted, collectLiveSubtreeNodes([]*RenderNode{u})...)
			}
		}
		purgeDeadOrUnmountedFromOverlayMaps(p.tree, s, unmounted)
	}
	markHandleOwnershipChanged(tx)
	// Preserve tombstones before staging unmounts so sibling layers/fallbacks still detect collisions.
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, s, tx)
		}
	}
	visited := make(map[NodeID]struct{}, len(oldChildren)+len(inactiveDetached)+len(localSt.claimedOrder))
	p.recordSubtreeOverlayTombstones(oldChildren, ovNode.id, visited, s, tx)
	p.recordSubtreeOverlayTombstones(inactiveDetached, ovNode.id, visited, s, tx)
	p.recordSubtreeOverlayTombstones(localSt.claimedOrder, ovNode.id, visited, s, tx)
	for _, u := range slices.Backward(localSt.claimedOrder) {
		if u == nil || u == ovNode {
			continue
		}
		p.stageSubtreeUnmount([]*RenderNode{u})
	}
	if len(inactiveDetached) > 0 {
		p.stageSubtreeUnmount(inactiveDetached)
	}
	if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	if len(oldChildren) > 0 {
		p.stageSubtreeUnmount(oldChildren)
	}
	ovNode.children = nil
}

func (p *framePipeline) recordOverlayTombstone(gk GlobalKey, s *overlayScratch, tx *presentRestartState) {
	if !gk.Valid() {
		return
	}
	if s != nil {
		s.frameGKs[gk] = 0
	}
	tx.recordTombstone(gk)
}

func (p *framePipeline) scanMainLayerForOverlaySeed(n *RenderNode, s *overlayScratch) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	conflict := p.seedSingleMainNodeForOverlay(n, s)
	if n.isOverlayHost() {
		s.queue = append(s.queue, n)
		s.pendingSet[n.id] = struct{}{}
		return conflict
	}
	for _, ch := range n.children {
		if p.scanMainLayerForOverlaySeed(ch, s) {
			conflict = true
		}
	}
	return conflict
}

func (p *framePipeline) seedSingleMainNodeForOverlay(n *RenderNode, s *overlayScratch) bool {
	conflict := false
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := s.frameGKs[gk]; dup && prev != n.id {
			conflict = true
		} else {
			s.frameGKs[gk] = n.id
		}
	}
	if r := nodeRef(n); r != nil {
		if prev, dup := s.frameRefs[r]; (dup && prev != n.id) || p.tree.refOwnerConflict(r) {
			conflict = true
		} else {
			s.frameRefs[r] = n.id
		}
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, p.tree.app, "OverflowRow")
		if prev, dup := s.frameOverflowStates[os]; (dup && prev != n.id) || p.tree.overflowStateOwnerConflict(os) {
			conflict = true
		} else {
			s.frameOverflowStates[os] = n.id
		}
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prev, dup := s.seenTextStates[ts]; (dup && prev != n.id) || p.tree.textFieldStateOwnerConflict(ts) {
			conflict = true
		} else {
			s.seenTextStates[ts] = n.id
		}
	}
	if c := nodeScrollController(n); c != nil {
		if prev, dup := s.frameScrollControllers[c]; (dup && prev != n.id) || p.tree.scrollControllerOwnerConflict(c) {
			conflict = true
		} else {
			s.frameScrollControllers[c] = n.id
		}
	}
	return conflict
}

func (p *framePipeline) scanOverlayLayerConflicts(n *RenderNode, s *overlayScratch) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := s.frameGKs[gk]; dup && prev != n.id {
			panic(errDuplicateGlobalKey)
		}
		s.frameGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		if prev, dup := s.frameRefs[r]; dup && prev != n.id {
			panic(errDuplicateRef)
		}
		if p.tree.refOwnerConflict(r) {
			panic(errDuplicateRef)
		}
		s.frameRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, p.tree.app, "OverflowRow")
		if prevID, dup := s.frameOverflowStates[os]; dup && prevID != n.id {
			panic(errDuplicateOverflowState)
		}
		if p.tree.overflowStateOwnerConflict(os) {
			panic(errDuplicateOverflowState)
		}
		s.frameOverflowStates[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prev, dup := s.seenTextStates[ts]; dup && prev != n.id {
			panic(errDupTextFieldState)
		}
		if p.tree.textFieldStateOwnerConflict(ts) {
			panic(errDupTextFieldState)
		}
		s.seenTextStates[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		if prev, dup := s.frameScrollControllers[c]; dup && prev != n.id {
			panic(errDuplicateScrollController)
		}
		if p.tree.scrollControllerOwnerConflict(c) {
			panic(errDuplicateScrollController)
		}
		s.frameScrollControllers[c] = n.id
	}
	if n.isDeferredReconcileHost() {
		return
	}
	for _, ch := range n.children {
		p.scanOverlayLayerConflicts(ch, s)
	}
}

func (p *framePipeline) scanOverlayDescendantsConflicts(ovNode *RenderNode, s *overlayScratch) {
	for _, ch := range overlayContentChildren(ovNode) {
		p.scanOverlayLayerConflicts(ch, s)
	}
}

func (p *framePipeline) scanOverlayDescendantsConflictsSafe(ovNode *RenderNode, s *overlayScratch) (caught any) {
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	p.scanOverlayDescendantsConflicts(ovNode, s)
	return nil
}

func (p *framePipeline) discoverDirectNestedOverlays(n *RenderNode, s *overlayScratch) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		if _, done := s.ovProcessed[n.id]; done {
			return
		}
		if _, queued := s.pendingSet[n.id]; queued {
			return
		}
		s.nextQueue = append(s.nextQueue, n)
		s.pendingSet[n.id] = struct{}{}
		return
	}
	for _, ch := range n.children {
		p.discoverDirectNestedOverlays(ch, s)
	}
}

func (p *framePipeline) resolveVisibleAnchorGeometry(
	ovNode *RenderNode,
	ov *overlayCold,
	s *overlayScratch,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
	hasPendingBuild bool,
	allowDefer bool,
) anchorGeometry {
	spec := ov.spec
	dir := ov.inheritedCtx.layoutDir
	if !ov.hasInheritedCtx {
		dir = p.tree.effectiveLayoutDir()
	}
	if spec.hasPosition {
		return anchorGeometry{kind: anchorResolved, rect: Rect{X: spec.position.X, Y: spec.position.Y}, dir: dir}
	}
	if spec.hasAnchorRect {
		return anchorGeometry{kind: anchorResolved, rect: clampAnchorRect(spec.anchorRect), dir: dir}
	}
	if spec.anchorNode != 0 {
		targetID := spec.anchorNode
		if p.tree.arena.isVerifyArena {
			rid, ok := p.tree.verifyMainToRef[spec.anchorNode]
			if !ok {
				return anchorGeometry{kind: anchorInvalid}
			}
			targetID = rid
		}
		return p.resolveExplicitAnchorNode(targetID, ovNode, s, allowDefer)
	}
	if spec.anchorRef != nil {
		targetID, refKind := p.resolveAnchorRefReadOnly(spec.anchorRef, frameRefs, ovPendingRefs, s, hasPendingBuild)
		if refKind == anchorDeferUnbound && allowDefer {
			return anchorGeometry{kind: anchorDeferUnbound}
		}
		if !targetID.Valid() {
			return anchorGeometry{kind: anchorInvalid}
		}
		return p.resolveExplicitAnchorNode(targetID, ovNode, s, allowDefer)
	}
	if spec.modal {
		return anchorGeometry{kind: anchorModalViewportCenter, dir: dir}
	}
	return p.resolveImplicitAncestorAnchor(ovNode, s, allowDefer)
}

func (p *framePipeline) resolveAnchorRefReadOnly(
	ref *Ref,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
	s *overlayScratch,
	hasPendingBuild bool,
) (NodeID, anchorKind) {
	if ref == nil {
		return 0, anchorInvalid
	}
	if s == nil {
		if id, ok := p.tree.refs[ref]; ok {
			if p.tree.arena.resolve(id) != nil {
				return id, anchorResolved
			}
		}
		return 0, anchorInvalid
	}
	if id, ok := ovPendingRefs[ref]; ok {
		return id, anchorResolved
	}
	if id, ok := frameRefs[ref]; ok {
		return id, anchorResolved
	}
	if id, ok := p.tree.refs[ref]; ok {
		if n := p.tree.arena.resolve(id); n != nil {
			host := enclosingOverlay(n)
			if host != nil {
				if _, processed := s.ovProcessed[host.id]; !processed {
					return id, anchorResolved
				}
			}
		}
	}
	if hasPendingBuild {
		return 0, anchorDeferUnbound
	}
	return 0, anchorInvalid
}

func (p *framePipeline) resolveExplicitAnchorNode(targetID NodeID, ovNode *RenderNode, s *overlayScratch, allowDefer bool) anchorGeometry {
	n := p.tree.arena.resolve(targetID)
	if n == nil {
		return anchorGeometry{kind: anchorInvalid}
	}
	if isDescendantOrSelf(n, ovNode) {
		return anchorGeometry{kind: anchorSelfRejected}
	}
	if n.isOverlayHost() {
		return anchorGeometry{kind: anchorInvalid}
	}
	if host := enclosingOverlay(n); host != nil {
		if status := checkExplicitAnchorHostReady(host, s, allowDefer); status != anchorResolved {
			return anchorGeometry{kind: status}
		}
	}
	if n.flags&(flagDead|flagHidden) != 0 {
		return anchorGeometry{kind: anchorInvalid}
	}
	geom := firstVisibleVisualChild(n)
	if geom == nil {
		return anchorGeometry{kind: anchorInvalid}
	}
	rect, valid := nodeWindowBounds(p.tree, geom)
	if !valid {
		return anchorGeometry{kind: anchorInvalid}
	}
	return anchorGeometry{
		kind:        anchorResolved,
		rect:        rect,
		dir:         geom.effectiveLayoutDir(),
		hostOverlay: enclosingOverlayID(geom),
	}
}

func checkExplicitAnchorHostReady(host *RenderNode, s *overlayScratch, allowDefer bool) anchorKind {
	if s == nil {
		if hostOv := host.overlayCold(); hostOv == nil || hostOv.state != overlayActive {
			return anchorInvalid
		}
		return anchorResolved
	}
	if _, ready := s.placedReady[host.id]; ready {
		return anchorResolved
	}
	if !allowDefer {
		return anchorInvalid
	}
	if _, queued := s.pendingSet[host.id]; queued {
		return anchorDeferKnown
	}
	if _, done := s.ovProcessed[host.id]; !done {
		return anchorDeferKnown
	}
	return anchorInvalid
}

func (p *framePipeline) resolveImplicitAncestorAnchor(ovNode *RenderNode, s *overlayScratch, allowDefer bool) anchorGeometry {
	fallbackDir := overlayInheritedCtx(ovNode.overlayCold(), p.tree).layoutDir
	for cur := ovNode.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			if allowDefer && s != nil {
				if _, ready := s.placedReady[cur.id]; !ready {
					return anchorGeometry{kind: anchorDeferKnown}
				}
			}
			return anchorGeometry{kind: anchorRootFallback, dir: fallbackDir}
		}
		if cur.isTransparentHost() {
			continue
		}
		if cur.flags&(flagDead|flagHidden) != 0 {
			return anchorGeometry{kind: anchorInvalid}
		}
		rect, valid := nodeWindowBounds(p.tree, cur)
		if !valid {
			return anchorGeometry{kind: anchorInvalid}
		}
		return anchorGeometry{
			kind:        anchorResolved,
			rect:        rect,
			dir:         cur.effectiveLayoutDir(),
			hostOverlay: enclosingOverlayID(cur),
		}
	}
	return anchorGeometry{kind: anchorRootFallback, dir: fallbackDir}
}

func (p *framePipeline) deactivateOverlayPreservingReject(ovNode *RenderNode, s *overlayScratch, tx *presentRestartState) {
	ov := ovNode.overlayCold()
	if ov != nil && ov.state == overlayRejected && ov.ovDirty&ovDirtySpec == 0 {
		p.deactivateOverlay(ovNode, overlayRejected, s, tx)
		return
	}
	p.deactivateOverlay(ovNode, overlayInactive, s, tx)
}

func (p *framePipeline) rejectOverlay(ovNode *RenderNode, sig overlayDiagSig, err error, s *overlayScratch, tx *presentRestartState) {
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	p.deactivateOverlay(ovNode, overlayRejected, s, tx)
	if !ov.hasDiagSig || ov.lastDiagSig != sig {
		ov.lastDiagSig = sig
		ov.hasDiagSig = true
		p.reportOverlayError(err)
	}
}

func (p *framePipeline) reportOverlayError(err error) {
	if p == nil || err == nil || p.verifyOnly {
		return
	}
	if p.tree != nil && p.tree.app != nil && p.tree.app.isVerifyReadOnly() {
		return
	}
	if p.win != nil {
		p.win.reportWindowError(err)
		return
	}
	if p.tree != nil && p.tree.app != nil {
		p.tree.app.recordAppError(err)
	}
}

func (p *framePipeline) deactivateOverlay(ovNode *RenderNode, state overlayState, s *overlayScratch, tx *presentRestartState) {
	p.deactivateOverlayCore(ovNode, state, s, tx, false, false)
}

func (p *framePipeline) deactivateOverlayCore(ovNode *RenderNode, state overlayState, s *overlayScratch, tx *presentRestartState, keepBuildDeps, preserveFaultDismiss bool) {
	if ovNode == nil {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	tx.purgeBuiltOverlay(ovNode.id)
	tx.clearFastPathPanicForOverlay(ovNode.id)
	wasActive := ov.state == overlayActive
	wasReady := false
	if s != nil {
		if _, ready := s.placedReady[ovNode.id]; ready {
			delete(s.placedReady, ovNode.id)
			wasReady = true
		}
	}
	if (wasActive || wasReady) && tx != nil {
		tx.deactivatedOverlays = append(tx.deactivatedOverlays, ovNode.id)
	}
	ov.state = state
	ov.presentedTheme = nil
	ov.ovDirty = 0
	ov.pendingInhMask = 0
	ov.placed = PlacedOverlay{}
	ov.flippedHorizontal = false
	ov.flippedVertical = false
	ov.lastMatchSig = overlayMatchSig{}
	ov.layoutErr = nil
	ov.anchorHostOverlay = 0
	ov.lastAnchorDir = 0
	ov.lastInheritBesideFlip = false
	ov.openSeq = 0
	ov.ownerModalID = 0
	ov.modalRank = 0
	ov.faultActive = false
	ov.faultCloseID = 0
	if !preserveFaultDismiss {
		ov.faultDismiss = faultDismissIdle
	}
	ov.dismissedEpoch = 0
	ov.dismissState = overlayDismissIdle
	ov.hasDeliveredPlaced = false
	ov.lastDeliveredPlaced = PlacedOverlay{}
	if state != overlayRejected {
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
	}
	ovNode.bounds = Rect{}
	ovNode.clipRect = Rect{}
	ovNode.inkBounds = Rect{}
	ovNode.hitExtent = Rect{}
	ovNode.contentSize = Size{}
	ovNode.sub = 0
	ovNode.below = 0
	if !keepBuildDeps && ovNode.cold != nil && ovNode.cold.buildSub != nil {
		ovNode.cold.buildSub.clearDeps()
	}
	if !p.overlayTx.deferOverlayAnimClear(ovNode.id) && p.tree.canRecordAnimState() {
		p.tree.anim.clearNode(ovNode.id)
	}
	if len(ovNode.children) > 0 {
		p.deactivateNestedOverlays(ovNode.children, state, s, tx)
		if s != nil {
			purgeDeadOrUnmountedFromOverlayMaps(p.tree, s, collectLiveSubtreeNodes(ovNode.children))
		}
		p.stageSubtreeUnmount(ovNode.children)
		ovNode.children = nil
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		markHandleOwnershipChanged(tx)
	}
	if wasActive || wasReady {
		p.tree.removeOverlayID(ovNode.id)
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		p.render.visualStale = true
		markHandleOwnershipChanged(tx)
	}
}

func (p *framePipeline) deactivateNestedOverlays(nodes []*RenderNode, state overlayState, s *overlayScratch, tx *presentRestartState) {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if n.isOverlayHost() {
			p.deactivateOverlay(n, state, s, tx)
			continue
		}
		p.deactivateNestedOverlays(n.children, state, s, tx)
	}
}

func isOwnFaultModalLayer(ovNode *RenderNode) bool {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return false
	}
	ov := ovNode.overlayCold()
	if ov == nil || !ov.spec.modal {
		return false
	}
	return subtreeHasAnyFailedBoundary(overlayContentChildren(ovNode))
}

func subtreeHasAnyFailedBoundary(nodes []*RenderNode) bool {
	for _, n := range nodes {
		if isOverlaySubtreeBoundary(n) {
			continue
		}
		if b := n.boundaryCold(); b != nil && b.failed {
			return true
		}
		if subtreeHasAnyFailedBoundary(n.children) {
			return true
		}
	}
	return false
}

func (p *framePipeline) assignOverlayOpenSeqs(s *overlayScratch) {
	assign := func(id NodeID) {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			return
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive || ov.openSeq != 0 {
			return
		}
		p.tree.nextOverlayOpenSeq++
		ov.openSeq = p.tree.nextOverlayOpenSeq
		ov.dismissTicket.invalidate()
		ov.dismissTicket = &overlayDismissTicket{
			state: dismissTicketOpen,
		}
	}
	for _, id := range s.placedOrder {
		if _, ready := s.placedReady[id]; ready {
			assign(id)
		}
	}
	for _, id := range s.dfs {
		assign(id)
	}
}

func matchPurgedFaultHost(t *treeStore, hostOverlayID NodeID, dfs []NodeID, ownFault []bool) NodeID {
	if !hostOverlayID.Valid() {
		return 0
	}
	for cur := t.arena.resolve(hostOverlayID); cur != nil; cur = enclosingOverlay(cur.parentPtr) {
		if cur.flags&flagDead != 0 || !cur.isOverlayHost() {
			continue
		}
		if idx := slices.Index(dfs, cur.id); idx >= 0 && ownFault[idx] {
			return cur.id
		}
	}
	return 0
}

func hasLiveFrameRef(ref *Ref, s *overlayScratch) bool {
	if _, ok := s.ovPendingRefs[ref]; ok {
		return true
	}
	_, ok := s.frameRefs[ref]
	return ok
}

func (p *framePipeline) resolveTombstoneRefHost(ref *Ref, ovNode *RenderNode, s *overlayScratch, tx *presentRestartState, ownFault []bool) NodeID {
	h, ok := tx.purgedRefHosts[ref]
	if !ok {
		return 0
	}
	id := matchPurgedFaultHost(p.tree, h, s.dfs, ownFault)
	if !id.Valid() || id == ovNode.id {
		return 0
	}
	return id
}

func (p *framePipeline) resolveTombstoneNodeHost(rawID NodeID, ovNode *RenderNode, s *overlayScratch, tx *presentRestartState, ownFault []bool) NodeID {
	targetID := rawID
	if p.tree.arena.isVerifyArena {
		targetID = p.tree.verifyMainToRef[rawID]
	}
	h, ok := tx.purgedNodeHosts[targetID]
	if !ok {
		return 0
	}
	id := matchPurgedFaultHost(p.tree, h, s.dfs, ownFault)
	if !id.Valid() || id == ovNode.id {
		return 0
	}
	return id
}

func hasLostAnchorRef(ov *overlayCold, s *overlayScratch) bool {
	return ov.spec.anchorRef != nil && !ov.anchorHostOverlay.Valid() && !hasLiveFrameRef(ov.spec.anchorRef, s)
}

func (p *framePipeline) resolveTombstoneFaultHostForOverlay(
	ovNode *RenderNode,
	s *overlayScratch,
	tx *presentRestartState,
	ownFault []bool,
) NodeID {
	if tx == nil || (len(tx.purgedRefHosts) == 0 && len(tx.purgedNodeHosts) == 0) {
		return 0
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return 0
	}
	if ov.spec.triggerRef != nil && resolveTriggerTargetNodeWithRefs(p.tree, ov.spec.triggerRef, 0, ovNode, true, s.frameRefs, s.ovPendingRefs) == nil {
		if id := p.resolveTombstoneRefHost(ov.spec.triggerRef, ovNode, s, tx, ownFault); id.Valid() {
			return id
		}
	}
	if ov.spec.triggerNode != 0 && resolveTriggerTargetNodeWithRefs(p.tree, nil, ov.spec.triggerNode, ovNode, true, s.frameRefs, s.ovPendingRefs) == nil {
		if id := p.resolveTombstoneNodeHost(ov.spec.triggerNode, ovNode, s, tx, ownFault); id.Valid() {
			return id
		}
	}
	if hasLostAnchorRef(ov, s) {
		if id := p.resolveTombstoneRefHost(ov.spec.anchorRef, ovNode, s, tx, ownFault); id.Valid() {
			return id
		}
	}
	if ov.spec.anchorNode != 0 && !ov.anchorHostOverlay.Valid() {
		targetID := ov.spec.anchorNode
		if p.tree.arena.isVerifyArena {
			targetID = p.tree.verifyMainToRef[ov.spec.anchorNode]
		}
		if p.tree.arena.resolve(targetID) == nil {
			if id := p.resolveTombstoneNodeHost(ov.spec.anchorNode, ovNode, s, tx, ownFault); id.Valid() {
				return id
			}
		}
	}
	return 0
}

func (p *framePipeline) collectPublishOverlayAncestors(
	ovNode *RenderNode,
	s *overlayScratch,
	tx *presentRestartState,
	ownFault []bool,
	stickyFaultEdge []NodeID,
	dst *[maxActiveOverlays]NodeID,
) int {
	if p == nil || p.tree == nil || ovNode == nil {
		return 0
	}
	first := enclosingOverlay(ovNode)
	if first == nil {
		return 0
	}
	count := len(ownFault)
	n := appendUniqueLiveOverlay(p.tree, dst, 0, first.id)
	for head := 0; head < n; head++ {
		curOv := p.tree.arena.resolve(dst[head])
		if curOv == nil || !curOv.isOverlayHost() {
			continue
		}
		if pOv := enclosingOverlay(curOv.parentPtr); pOv != nil {
			n = appendUniqueLiveOverlay(p.tree, dst, n, pOv.id)
		}
		if ov := curOv.overlayCold(); ov != nil && ov.anchorHostOverlay.Valid() {
			n = appendUniqueLiveOverlay(p.tree, dst, n, ov.anchorHostOverlay)
		}
		if trig := resolveOverlayTriggerNodeWithRefs(p.tree, curOv, true, s.frameRefs, s.ovPendingRefs); trig != nil {
			if tOv := enclosingOverlay(trig); tOv != nil {
				n = appendUniqueLiveOverlay(p.tree, dst, n, tOv.id)
			}
		}
		if tombHost := p.resolveTombstoneFaultHostForOverlay(curOv, s, tx, ownFault); tombHost.Valid() {
			n = appendUniqueLiveOverlay(p.tree, dst, n, tombHost)
		}
		if curIdx := slices.Index(s.dfs[:count], curOv.id); curIdx >= 0 && stickyFaultEdge[curIdx].Valid() {
			n = appendUniqueLiveOverlay(p.tree, dst, n, stickyFaultEdge[curIdx])
		}
	}
	return n
}

func (p *framePipeline) overlayLostTargetRefOrNode(ovNode *RenderNode, s *overlayScratch) bool {
	ov := ovNode.overlayCold()
	if ov == nil {
		return false
	}
	if ov.spec.triggerRef != nil && resolveTriggerTargetNodeWithRefs(p.tree, ov.spec.triggerRef, 0, ovNode, true, s.frameRefs, s.ovPendingRefs) == nil {
		return true
	}
	if ov.spec.triggerNode != 0 && resolveTriggerTargetNodeWithRefs(p.tree, nil, ov.spec.triggerNode, ovNode, true, s.frameRefs, s.ovPendingRefs) == nil {
		return true
	}
	if hasLostAnchorRef(ov, s) {
		return true
	}
	if ov.spec.anchorNode != 0 && !ov.anchorHostOverlay.Valid() {
		targetID := ov.spec.anchorNode
		if p.tree.arena.isVerifyArena {
			targetID = p.tree.verifyMainToRef[ov.spec.anchorNode]
		}
		if n := p.tree.arena.resolve(targetID); n == nil || n.flags&(flagDead|flagHidden) != 0 {
			return true
		}
	}
	return false
}

func overlayLessByOpenSeqDecl(a, b *overlayCold, declA, declB int) bool {
	if a.openSeq != b.openSeq {
		return a.openSeq < b.openSeq
	}
	return declA < declB
}

func overlayLessByUnifiedOrder(a, b *overlayCold, declA, declB int) bool {
	if a.modalRank != b.modalRank {
		return a.modalRank < b.modalRank
	}
	attA, attB := a.isAttachedChild(), b.isAttachedChild()
	if attA != attB {
		return !attA
	}
	return overlayLessByOpenSeqDecl(a, b, declA, declB)
}

func (p *framePipeline) computeOverlayModalHierarchy(s *overlayScratch, tx *presentRestartState) (count int, nodes [maxActiveOverlays]*RenderNode) {
	count = min(len(s.dfs), maxActiveOverlays)
	var prevOwner [maxActiveOverlays]NodeID
	var ownFault [maxActiveOverlays]bool
	var ancList [maxActiveOverlays][maxActiveOverlays]NodeID
	var ancLen [maxActiveOverlays]int
	var hasFaultAnc [maxActiveOverlays]bool

	// Step C.1: preserve previous ownerModalID before resetting derived modal indices.
	for i := range count {
		ovNode := p.tree.arena.resolve(s.dfs[i])
		nodes[i] = ovNode
		ov := ovNode.overlayCold()
		prevOwner[i] = ov.ownerModalID
		ov.ownerModalID = 0
		ov.modalRank = 0
		ov.faultActive = false
		ownFault[i] = ov.spec.modal && isOwnFaultModalLayer(ovNode)
	}

	// Precompute conditional sticky fault edges before closure so multi-hop transitive
	// chains (e.g. B -> A -> F1) propagate deterministically regardless of declaration order.
	var stickyFaultEdge [maxActiveOverlays]NodeID
	for i := range count {
		if !prevOwner[i].Valid() {
			continue
		}
		k := slices.Index(s.dfs[:count], prevOwner[i])
		if k < 0 || k == i || !ownFault[k] {
			continue
		}
		if p.overlayLostTargetRefOrNode(nodes[i], s) {
			stickyFaultEdge[i] = prevOwner[i]
		}
	}

	// Step C.2: single-pass BFS closure across three edges, frame fault tombstones, and sticky fault edges.
	for i := range count {
		ancLen[i] = p.collectPublishOverlayAncestors(nodes[i], s, tx, ownFault[:count], stickyFaultEdge[:count], &ancList[i])
	}
	for i := range count {
		ovI := nodes[i].overlayCold()
		for _, ancID := range ancList[i][1:ancLen[i]] {
			j := slices.Index(s.dfs[:count], ancID)
			if j < 0 || !ownFault[j] {
				continue
			}
			mutual := slices.Contains(ancList[j][1:ancLen[j]], s.dfs[i])
			if !mutual || overlayLessByOpenSeqDecl(nodes[j].overlayCold(), ovI, j, i) {
				hasFaultAnc[i] = true
				break
			}
		}
	}
	for i := range count {
		ov := nodes[i].overlayCold()
		ov.faultActive = ov.spec.modal && ownFault[i] && !hasFaultAnc[i]
	}

	// Step C.3: rank independent active modals by (openSeq ASC, declIdx ASC) and publish activeModalID.
	var modalIdx [maxActiveOverlays]int
	modalCount := 0
	for i := range count {
		ov := nodes[i].overlayCold()
		if !ov.spec.modal || hasFaultAnc[i] {
			continue
		}
		pos := modalCount
		for pos > 0 {
			prev := modalIdx[pos-1]
			if !overlayLessByOpenSeqDecl(ov, nodes[prev].overlayCold(), i, prev) {
				break
			}
			modalIdx[pos] = prev
			pos--
		}
		modalIdx[pos] = i
		modalCount++
	}
	p.tree.activeModalID = 0
	for rank := range modalCount {
		idx := modalIdx[rank]
		ov := nodes[idx].overlayCold()
		ov.modalRank = uint8(rank + 1)
		ov.ownerModalID = 0
		p.tree.activeModalID = s.dfs[idx]
	}

	// Step C.4: attach remaining overlays (suppressed modals & non-modals) to highest-rank reachable modal.
	for i := range count {
		ov := nodes[i].overlayCold()
		if ov.isIndependentModal() {
			continue
		}
		var bestOwner NodeID
		var bestRank uint8
		requireFault := hasFaultAnc[i]
		for _, ancID := range ancList[i][1:ancLen[i]] {
			ancOv := p.tree.arena.resolve(ancID).overlayCold()
			if ancOv == nil || !ancOv.isIndependentModal() {
				continue
			}
			if requireFault && !ancOv.faultActive {
				continue
			}
			if ancOv.modalRank > bestRank {
				bestRank = ancOv.modalRank
				bestOwner = ancID
			}
		}
		if bestOwner.Valid() {
			ov.ownerModalID = bestOwner
			ov.modalRank = bestRank
		}
	}
	return count, nodes
}

func (p *framePipeline) publishOverlayOrder(root *RenderNode, s *overlayScratch, tx *presentRestartState, ctx *overlayRunCtx) {
	// Step 0: sample previous scrim host and active modal before Step A/C mutates overlay state.
	prevScrimHost := topScrimHostID(p.tree)
	prevActiveModal := p.tree.activeModalID
	prevHadOverlays := len(p.tree.overlays) > 0

	// Step A: collect converged active overlays in declaration preorder DFS and deactivate omitted layers.
	s.dfs = s.dfs[:0]
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if n.isOverlayHost() {
			if _, ready := s.placedReady[n.id]; !ready {
				return
			}
			ov := n.overlayCold()
			if ov == nil {
				return
			}
			if ov.state != overlayActive {
				p.styleTx.recordOverlayTextHost(n)
			}
			ov.state = overlayActive
			ov.hasDiagSig = false
			ov.lastDiagSig = overlayDiagSig{}
			s.dfs = append(s.dfs, n.id)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
	for _, oldID := range slices.Backward(p.tree.overlays) {
		if slices.Contains(s.dfs, oldID) {
			continue
		}
		if oldNode := p.tree.arena.resolve(oldID); oldNode != nil {
			if oldOv := oldNode.overlayCold(); oldOv != nil && oldOv.state == overlayActive {
				p.deactivateOverlay(oldNode, overlayInactive, s, tx)
			}
		}
	}
	if len(s.dfs) == 0 {
		if len(p.tree.overlays) > 0 {
			p.tree.sem.dirty = true
			p.tree.ids.dirty = true
			if tx != nil {
				tx.overlayOrderPublished = true
			}
		}
		p.tree.overlays = nil
		p.tree.activeModalID = 0
		if prevHadOverlays || prevScrimHost.Valid() {
			p.render.visualStale = true
		}
		return
	}
	// Step B: assign monotonic openSeq to newly active overlays.
	p.assignOverlayOpenSeqs(s)

	// Step C: derive faultActive, modalRank, ownerModalID, and activeModalID.
	count, nodes := p.computeOverlayModalHierarchy(s, tx)

	// Step D: publish tree.overlays in unified six-order (modalRank, isAttachedChild, openSeq, declIdx).
	var sortedIdx [maxActiveOverlays]int
	for i := range count {
		ov := nodes[i].overlayCold()
		pos := i
		for pos > 0 {
			prev := sortedIdx[pos-1]
			if !overlayLessByUnifiedOrder(ov, nodes[prev].overlayCold(), i, prev) {
				break
			}
			sortedIdx[pos] = prev
			pos--
		}
		sortedIdx[pos] = i
	}
	var nextOrder [maxActiveOverlays]NodeID
	for i := range count {
		nextOrder[i] = s.dfs[sortedIdx[i]]
	}
	orderChanged := !slices.Equal(p.tree.overlays, nextOrder[:count])
	if orderChanged {
		p.tree.overlays = append(p.tree.overlays[:0], nextOrder[:count]...)
		p.render.visualStale = true
		if tx != nil {
			tx.overlayOrderPublished = true
		}
	}
	if orderChanged || p.tree.activeModalID != prevActiveModal {
		p.tree.sem.dirty = true
		p.tree.ids.dirty = true
	}
	if topScrimHostID(p.tree) != prevScrimHost {
		p.render.visualStale = true
	}

	// Step E: synchronize shell-managed fault close slots.
	p.syncOverlayFaultCloseSlots(ctx)
}

func (p *framePipeline) resolveOverlayHostStyle(n *RenderNode, parentCtx inheritedStyleCtx, inhMask inheritedDirtyMask, forceAll bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	ov := n.overlayCold()
	if ov == nil {
		return
	}
	effMask := inhMask | n.inhDirtyMask()
	hadSelfDirty := n.dirty&dirtyStyle != 0
	hadSubDirty := n.dirty&subDirtyStyle != 0
	if !forceAll && !hadSelfDirty && !hadSubDirty && effMask == 0 && ov.hasInheritedCtx {
		return
	}
	p.styleTx.recordOverlayTextHost(n)
	prevFlags := n.flags
	childCtx := parentCtx
	childCtx.interactionFlags = 0
	childInh := effMask &^ inhInteraction
	if ov.spec.modal {
		childInh &^= inhFocusExcluded
	}
	if thOv := n.themeOverride(); thOv != nil {
		childCtx.theme = thOv
		themeChanged := effMask&inhTheme != 0 || forceAll
		if !childCtx.hasExplicitFontSize {
			nextSize := resolveThemeFontSize(thOv)
			if nextSize != childCtx.fontSize {
				childCtx.fontSize = nextSize
				if themeChanged {
					childInh |= inhTextStyle
				}
			}
		}
		if !childCtx.hasExplicitFamily && thOv.FontFamily.id != childCtx.family {
			childCtx.family = thOv.FontFamily.id
			if themeChanged {
				childInh |= inhTextStyle
			}
		}
	}
	effPrivate := n.flags&flagOwnPrivate != 0 || childCtx.private
	effDisabled := n.flags&flagOwnDisabled != 0 || (!ov.spec.modal && childCtx.disabled)
	effStyleHidden := n.flags&flagOwnHidden != 0 || childCtx.hidden
	effHidden := effStyleHidden || n.flags&flagCollapsed != 0
	effFocusExcluded := n.flags&flagOwnFocusExcluded != 0 || (!ov.spec.modal && childCtx.focusExcluded)
	updateFlag(&n.flags, flagPrivate, effPrivate)
	updateFlag(&n.flags, flagDisabled, effDisabled)
	updateFlag(&n.flags, flagStyleHidden, effStyleHidden)
	updateFlag(&n.flags, flagHidden, effHidden)
	updateFlag(&n.flags, flagFocusExcluded, effFocusExcluded)
	childCtx.private = effPrivate
	childCtx.disabled = effDisabled
	childCtx.hidden = effStyleHidden
	childCtx.focusExcluded = effFocusExcluded
	childCtx, fbInh := p.applyFallbackAndRedaction(n, childCtx)
	childInh |= fbInh
	if n.flags&flagPrivate != prevFlags&flagPrivate {
		childInh |= inhPrivate
	}
	if n.flags&flagDisabled != prevFlags&flagDisabled {
		childInh |= inhDisabled
	}
	if n.flags&flagFocusExcluded != prevFlags&flagFocusExcluded {
		childInh |= inhFocusExcluded
	}
	styleHiddenChanged := n.flags&flagStyleHidden != prevFlags&flagStyleHidden
	hiddenChanged := n.flags&flagHidden != prevFlags&flagHidden
	if styleHiddenChanged {
		childInh |= inhHidden
		p.tree.actionsDirty = true
		p.tree.ids.dirty = true
	}
	if hiddenChanged {
		p.tree.actionsDirty = true
	}
	n.opacity = 1
	n.setEffectiveLayoutDir(childCtx.layoutDir)

	ctxDiff := diffInheritedStyleCtx(ov.inheritedCtx, childCtx, ov.hasInheritedCtx)
	if childInh != 0 || ctxDiff != 0 || hiddenChanged || styleHiddenChanged {
		ov.pendingInhMask |= childInh | ctxDiff
		ov.ovDirty |= ovDirtyStyle
		if hiddenChanged {
			ov.ovDirty |= ovDirtySpec
		}
		if ov.spec.modal && ov.spec.scrim && (childInh|ctxDiff)&inhTheme != 0 {
			ov.ovDirty |= ovDirtyPaint
		}
		p.tree.markOverlaySubDirty(n)
	}
	ov.inheritedCtx = childCtx
	ov.hasInheritedCtx = true
	n.dirty &^= dirtyStyle | subDirtyStyle
	n.setInhDirtyMask(0)
}

func diffInheritedStyleCtx(oldCtx, nextCtx inheritedStyleCtx, hadOld bool) inheritedDirtyMask {
	if !hadOld {
		return inhAll
	}
	var m inheritedDirtyMask
	if oldCtx.theme != nextCtx.theme && (oldCtx.theme == nil || nextCtx.theme == nil || *oldCtx.theme != *nextCtx.theme) {
		m |= inhTheme
	}
	if oldCtx.layoutDir != nextCtx.layoutDir {
		m |= inhLayoutDir
	}
	if oldCtx.textColor != nextCtx.textColor {
		m |= inhTextColor
	}
	if oldCtx.fontSize != nextCtx.fontSize ||
		oldCtx.hasExplicitFontSize != nextCtx.hasExplicitFontSize ||
		oldCtx.lineHeight != nextCtx.lineHeight ||
		oldCtx.weight != nextCtx.weight ||
		oldCtx.textAlign != nextCtx.textAlign ||
		oldCtx.maxLines != nextCtx.maxLines ||
		oldCtx.truncate != nextCtx.truncate ||
		oldCtx.overflowW != nextCtx.overflowW ||
		oldCtx.lang != nextCtx.lang ||
		oldCtx.family != nextCtx.family ||
		oldCtx.hasExplicitFamily != nextCtx.hasExplicitFamily ||
		oldCtx.textScaleFixed != nextCtx.textScaleFixed {
		m |= inhTextStyle
	}
	if oldCtx.hidden != nextCtx.hidden {
		m |= inhHidden
	}
	if oldCtx.disabled != nextCtx.disabled {
		m |= inhDisabled
	}
	if oldCtx.private != nextCtx.private {
		m |= inhPrivate
	}
	if oldCtx.inErrorFallback != nextCtx.inErrorFallback {
		m |= inhFallback
	}
	if oldCtx.interactionFlags != nextCtx.interactionFlags {
		m |= inhInteraction
	}
	if oldCtx.focusExcluded != nextCtx.focusExcluded {
		m |= inhFocusExcluded
	}
	return m
}

func overlayInheritedCtx(ov *overlayCold, tree *treeStore) inheritedStyleCtx {
	var th *Theme
	var dir LayoutDirection
	if tree != nil {
		if tree.app != nil {
			th = tree.app.Theme()
		}
		dir = tree.effectiveLayoutDir()
	}
	return overlayInheritedCtxWithFallback(ov, th, dir)
}

func overlayInheritedCtxWithFallback(ov *overlayCold, baseTheme *Theme, baseDir LayoutDirection) inheritedStyleCtx {
	if ov != nil && ov.hasInheritedCtx {
		return ov.inheritedCtx
	}
	return baseInheritedStyleCtx(baseTheme, baseDir)
}

func (p *framePipeline) recoverBoundaryCascadeTx(start *RenderNode, err error, baseTheme *Theme, baseDir LayoutDirection, s *overlayScratch, tx *presentRestartState, extraPurged *purgedFaultMeta) {
	p.recoverBoundaryCascadeTxWithMode(start, err, baseTheme, baseDir, seedMainOnly, s, tx, extraPurged)
}

func (p *framePipeline) recoverBoundaryCascadeTxWithMode(start *RenderNode, err error, baseTheme *Theme, baseDir LayoutDirection, seedMode boundarySeedMode, s *overlayScratch, tx *presentRestartState, extraPurged *purgedFaultMeta) {
	p.recoverBoundaryCascadeTxWithHook(start, err, baseTheme, baseDir, seedMode, s, tx, extraPurged, nil, nil)
}

func (p *framePipeline) recoverBoundaryCascadeTxWithHook(
	start *RenderNode,
	err error,
	baseTheme *Theme,
	baseDir LayoutDirection,
	seedMode boundarySeedMode,
	s *overlayScratch,
	tx *presentRestartState,
	extraPurged *purgedFaultMeta,
	prefixStopVS *RenderNode,
	onBeforeRecover func(bn *RenderNode),
) {
	curNode := start
	curErr := err
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if onBeforeRecover != nil {
			onBeforeRecover(bn)
		}
		if fbErr := p.recoverBoundaryTxWithPrefix(bn, routedErr, baseTheme, baseDir, seedMode, s, tx, extraPurged, prefixStopVS, false); fbErr != nil {
			extraPurged = nil
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		return
	}
}

func (p *framePipeline) runOverlayStylePhase(ovNode *RenderNode, ctx inheritedStyleCtx, s *overlayScratch, tx *presentRestartState, forceAll bool) (recovered, needMainRestart bool, err error) {
	return p.runOverlayStylePhaseInternal(ovNode, nil, ctx, seedMainOnly, s, tx, forceAll)
}

func (p *framePipeline) runOverlayStylePhaseScoped(ovNode, stopAt *RenderNode, ctx inheritedStyleCtx, seedMode boundarySeedMode, tx *presentRestartState, forceAll bool) error {
	_, _, err := p.runOverlayStylePhaseInternal(ovNode, stopAt, ctx, seedMode, nil, tx, forceAll)
	return err
}

func (p *framePipeline) consumeFastPathPanic(tx *presentRestartState, ovNode *RenderNode, isLayout bool) (*RenderNode, phaseErrorPanic, bool) {
	if tx == nil || tx.fastPathPanic == nil || tx.fastPathPanic.isLayout != isLayout || tx.fastPathPanic.ovID != ovNode.id {
		return nil, phaseErrorPanic{}, false
	}
	fp := tx.fastPathPanic
	tx.fastPathPanic = nil
	target := p.tree.arena.resolve(fp.pep.nodeID)
	if target == nil || target.flags&flagDead != 0 || enclosingOverlay(target) != ovNode {
		return nil, phaseErrorPanic{}, false
	}
	// Only skip layout handoff for style-hidden (display:none) targets;
	// collapsed items still participate in layout measurement this frame, and
	// resolveStyleNode still evaluates paint bindings on hidden nodes.
	if isLayout && target.flags&flagStyleHidden != 0 {
		return nil, phaseErrorPanic{}, false
	}
	return target, fp.pep, true
}

func (p *framePipeline) runOverlayStylePhaseInternal(ovNode, stopAt *RenderNode, ctx inheritedStyleCtx, seedMode boundarySeedMode, s *overlayScratch, tx *presentRestartState, forceAll bool) (recovered, needMainRestart bool, err error) {
	if ovNode == nil {
		return false, false, nil
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return false, false, nil
	}
	inhMask := ov.pendingInhMask
	if forceAll {
		inhMask = inhAll
	}
	if closeBtn := overlayFaultCloseChild(ovNode); closeBtn != nil && inhMask != 0 {
		closeBtn.addInhDirtyMask(inhMask)
	}
	ov.pendingInhMask = 0
	for {
		var pep *phaseErrorPanic
		if stopAt == nil {
			if _, fpPep, ok := p.consumeFastPathPanic(tx, ovNode, false); ok {
				pep = &fpPep
			}
		}
		if pep == nil {
			pep = p.resolveOverlayStyleChildrenSafe(ovNode, ctx, inhMask, forceAll)
		}
		if pep == nil {
			ov.ovDirty &^= ovDirtyStyle
			return recovered, false, nil
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		curErr := pep.err
		for {
			bn, routedErr := p.findEnclosingBoundary(curNode, stopAt, curErr)
			if bn == nil {
				return recovered, false, routedErr
			}
			if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
				return recovered, false, p.collectFailedAncestors(bn.parentPtr, stopAt, routedErr)
			}
			p.frameRecoveryRounds++
			recovered = true
			if fbErr := p.recoverBoundaryTx(bn, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), seedMode, s, tx, nil); fbErr != nil {
				curNode = bn.parentPtr
				curErr = fbErr
				continue
			}
			if enclosingOverlay(bn) != ovNode {
				return true, true, nil
			}
			break
		}
	}
}

func (p *framePipeline) resolveOverlayStyleChildrenSafe(ovNode *RenderNode, ctx inheritedStyleCtx, inhMask inheritedDirtyMask, forceAll bool) (pep *phaseErrorPanic) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	for _, ch := range overlayContentChildren(ovNode) {
		p.resolveStyleNode(ch, ctx, inhMask, forceAll)
	}
	return nil
}

type overlayLayoutResult struct {
	layoutsChanged  bool
	needMainRestart bool
}

func (p *framePipeline) layoutAndPlaceOverlay(ovNode *RenderNode, ov *overlayCold, anchor anchorGeometry, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) overlayLayoutResult {
	// Consume any layout panic handed off from fast path before re-running one-shot Measure hooks.
	if target, fpPep, ok := p.consumeFastPathPanic(tx, ovNode, true); ok {
		p.resetLayoutTreeForRecovery()
		p.recoverBoundaryCascadeTx(target, fpPep.err, ctx.baseTheme, ctx.baseDir, s, tx, nil)
		return overlayLayoutResult{needMainRestart: true}
	}
	res, pep := p.layoutAndPlaceOverlayCore(ovNode, ov, anchor, ctx)
	if pep != nil {
		// Unique t.layout was reset: recover boundary and escalate to rerun main Phase 3a + 3c.
		p.resetLayoutTreeForRecovery()
		p.recoverBoundaryCascadeTx(p.tree.arena.resolve(pep.nodeID), pep.err, ctx.baseTheme, ctx.baseDir, s, tx, nil)
		return overlayLayoutResult{needMainRestart: true}
	}
	return res
}

func (p *framePipeline) layoutAndPlaceOverlayCore(ovNode *RenderNode, ov *overlayCold, anchor anchorGeometry, ctx *overlayRunCtx) (overlayLayoutResult, *phaseErrorPanic) {
	var res overlayLayoutResult
	ov.anchorHostOverlay = anchor.hostOverlay
	visRoot := firstLayoutVisualChildNode(ovNode)
	if visRoot == nil {
		prevPlaced := ov.placed
		prevBounds := ovNode.bounds
		for _, ch := range overlayContentChildren(ovNode) {
			clearOverlaySubtreeLayoutDirty(ch)
			p.clearOverlaySubtreeBounds(ch)
			p.setSubtreeCollapsed(ch, false)
		}
		ov.layoutErr = nil
		ov.lastMatchSig = overlayMatchSig{}
		ov.placed = PlacedOverlay{}
		ov.flippedHorizontal = false
		ov.flippedVertical = false
		ov.lastAnchorDir = 0
		ov.lastInheritBesideFlip = false
		ov.ovDirty &^= ovDirtyLayout
		ovNode.bounds = Rect{}
		hadBusinessBounds := prevBounds != (Rect{}) && !ov.faultCloseID.Valid()
		if prevPlaced != (PlacedOverlay{}) || hadBusinessBounds {
			ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
			res.layoutsChanged = true
		}
		return res, nil
	}
	trigger, inheritBesideFlip := p.overlayTriggerAndFlip(ov, anchor)
	matchMinW := float32(-1)
	rs, _ := visRoot.effectiveResolvedStyle()
	rawStyle := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagStyleHidden != 0)
	if ov.spec.matchWidth {
		rawMinW := float32(0)
		switch rawStyle.MinSize.Width.Kind {
		case layout.DimLength:
			rawMinW = rawStyle.MinSize.Width.Value
		case layout.DimPercent:
			rawMinW = rawStyle.MinSize.Width.Value * ctx.width
		default:
		}
		matchMinW = max(clampNonNegFloat32(trigger.Width), rawMinW)
	}
	prevScale := p.layoutScale
	p.layoutScale = ctx.scale
	defer func() {
		p.layoutScale = prevScale
	}()

	rootLID, pep, compErr := p.computeOverlayLayoutSafe(visRoot, matchMinW, ctx.width, ctx.height, ctx.scale)
	if pep != nil {
		return res, pep
	}
	if rootLID != invalidLayoutID {
		p.counters.Layouts++
	}
	ov.layoutErr = compErr
	ov.lastMatchSig = overlayMatchSig{
		enabled:      ov.spec.matchWidth,
		triggerWidth: trigger.Width,
		viewWidth:    ctx.width,
		visualRootID: visRoot.id,
		rawMinWidth:  rawStyle.MinSize.Width,
	}
	if rootLID == invalidLayoutID || compErr != nil {
		prevPlaced := ov.placed
		prevBounds := ovNode.bounds
		for _, ch := range overlayContentChildren(ovNode) {
			clearOverlaySubtreeLayoutDirty(ch)
			p.clearOverlaySubtreeBounds(ch)
			p.setSubtreeCollapsed(ch, false)
			if compErr != nil {
				clearOverlaySubtreeTextCache(p.tree, ch)
			}
		}
		ov.placed = PlacedOverlay{TriggerRect: trigger}
		ov.flippedHorizontal = false
		ov.flippedVertical = false
		ov.lastAnchorDir = 0
		ov.lastInheritBesideFlip = false
		ov.ovDirty &^= ovDirtyLayout
		ovNode.bounds = Rect{}
		hadBusinessBounds := prevBounds != (Rect{}) && !ov.faultCloseID.Valid()
		if ov.placed != prevPlaced || hadBusinessBounds {
			ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
			res.layoutsChanged = true
		}
		return res, nil
	}

	l := p.tree.layout.Layout(rootLID)
	panelSize := Size{Width: l.Size.Width, Height: l.Size.Height}
	var panelRect Rect
	var flipH, flipV bool
	if anchor.kind == anchorModalViewportCenter {
		x := snapOverlayCoord(clampAxis((ctx.width-panelSize.Width)/2, panelSize.Width, ctx.width), ctx.scale)
		y := snapOverlayCoord(clampAxis((ctx.height-panelSize.Height)/2, panelSize.Height, ctx.height), ctx.scale)
		panelRect = Rect{X: x, Y: y, Width: panelSize.Width, Height: panelSize.Height}
	} else {
		panelRect, flipH, flipV = computeOverlayPlacement(
			ov.spec.placement,
			trigger,
			panelSize,
			ov.spec.gap,
			anchor.dir,
			ctx.width,
			ctx.height,
			inheritBesideFlip,
			ctx.scale,
		)
	}

	prevPlaced := ov.placed
	if p.needsLayoutPreFrameSnapshots() {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}
	p.placeNode(visRoot, panelRect.X-l.Location.X, panelRect.Y-l.Location.Y, ctx.scale, false)
	ovNode.bounds = panelRect
	for cur := visRoot.parentPtr; cur != nil && cur != ovNode; cur = cur.parentPtr {
		p.syncNodeCollapsed(cur, false)
		if cur.bounds != panelRect {
			cur.bounds = panelRect
			p.tree.markSemanticsDirtyOnly(cur)
		}
	}
	for _, ch := range overlayContentChildren(ovNode) {
		clearOverlaySubtreeLayoutDirty(ch)
	}
	ov.placed = PlacedOverlay{
		PanelRect:   panelRect,
		TriggerRect: trigger,
		Flipped:     flipH || flipV,
	}
	ov.flippedHorizontal = flipH
	ov.flippedVertical = flipV
	ov.lastAnchorDir = anchor.dir
	ov.lastInheritBesideFlip = inheritBesideFlip
	ov.ovDirty &^= ovDirtyLayout
	if ov.placed != prevPlaced {
		ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
	}
	res.layoutsChanged = true
	return res, nil
}

func (p *framePipeline) computeOverlayLayoutSafe(visRoot *RenderNode, matchMinW, viewW, viewH, scale float32) (rootLID layout.NodeID, pep *phaseErrorPanic, compErr error) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	rootLID = p.syncLayoutTreeWithMatchMin(visRoot, matchMinW)
	if rootLID == invalidLayoutID {
		return invalidLayoutID, nil, nil
	}
	avail := layout.Size[layout.AvailableSpace]{
		Width:  layout.Definite(viewW),
		Height: layout.Definite(viewH),
	}
	if err := p.tree.layout.Compute(rootLID, avail, layout.Options{RoundingScale: scale}); err != nil {
		return rootLID, nil, err
	}
	return rootLID, nil, nil
}

func (p *framePipeline) summarizeOverlayLayer(ovNode *RenderNode, baseTheme *Theme, viewport Rect, forceAll bool) {
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	th := ov.inheritedCtx.theme
	if th == nil {
		th = baseTheme
	}
	ovNode.clipRect = viewport
	for _, ch := range ovNode.children {
		if ch != nil && !ch.isOverlayHost() {
			p.summarizeNode(ch, th, viewport, forceAll)
		}
	}
	if ov.layoutErr != nil {
		for _, ch := range overlayContentChildren(ovNode) {
			p.clearOverlaySubtreeBounds(ch)
		}
	}
	p.aggregateNodeSummary(ovNode, th, viewport)
	ov.ovDirty &^= ovDirtySummary
}

func isOverlaySubtreeBoundary(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isOverlayHost()
}

func clearOverlaySubtreeLayoutDirty(n *RenderNode) {
	if isOverlaySubtreeBoundary(n) {
		return
	}
	n.dirty &^= dirtyLayout | subDirtyLayout
	if n.kind == kindVirtualScroll {
		return
	}
	for _, ch := range n.children {
		clearOverlaySubtreeLayoutDirty(ch)
	}
}

func (p *framePipeline) clearOverlaySubtreeBounds(n *RenderNode) {
	if isOverlaySubtreeBoundary(n) {
		return
	}
	if n.kind == kindTextLink {
		p.clearTextLinkVisibility(n)
		return
	}
	if n.bounds != (Rect{}) {
		n.bounds = Rect{}
		p.tree.markSemanticsDirtyOnly(n)
	}
	n.contentSize = Size{}
	for _, ch := range n.children {
		p.clearOverlaySubtreeBounds(ch)
	}
}

func clearOverlaySubtreeTextCache(t *treeStore, n *RenderNode) {
	if isOverlaySubtreeBoundary(n) {
		return
	}
	if n.kind == kindText && n.cold != nil && n.cold.text != nil {
		tc := n.cold.text
		tc.para = nil
		tc.lastWidthMode = 0
		tc.layoutW = 0
		tc.lastScale = 0
		tc.lastMaxWidth = 0
		tc.lastWrap = false
		tc.lastBreakWords = false
		tc.lastRTL = false
		tc.lastEnv = textLayoutEnvSig{}
		if n.layoutID != invalidLayoutID && t != nil && t.layout != nil {
			t.layout.MarkDirty(n.layoutID)
		}
	} else if n.kind == kindEditableText && n.cold != nil && n.cold.editable != nil {
		ec := n.cold.editable
		ec.clearLayoutCache()
		ec.resolvedSig = editableResolvedSig{}
		ec.resolved = false
		if t != nil {
			t.editableNeedsResolve = true
			if n.layoutID != invalidLayoutID && t.layout != nil {
				t.layout.MarkDirty(n.layoutID)
			}
		}
	}
	for _, ch := range n.children {
		clearOverlaySubtreeTextCache(t, ch)
	}
}

func clearOverlayPaintDirty(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	if ov := ovNode.overlayCold(); ov != nil {
		ov.ovDirty &^= ovDirtyPaint | ovDirtySubPaint
	}
	for _, ch := range ovNode.children {
		clearPaintDirty(ch)
	}
}

func clearOverlaySubDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 || n.dirty&subDirtyOverlay == 0 {
		return
	}
	n.dirty &^= subDirtyOverlay
	for _, ch := range n.children {
		clearOverlaySubDirty(ch)
	}
}

func commitOverlayPrevBounds(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	ovNode.prevBounds = ovNode.bounds
	for _, ch := range ovNode.children {
		commitPrevBounds(ch)
	}
}

func (p *framePipeline) commitOverlayBoundsAfterOracle(root *RenderNode, st *presentRestartState) {
	if st == nil {
		return
	}
	for _, id := range st.deactivatedOverlays {
		if n := p.tree.arena.resolve(id); n != nil && n.isOverlayHost() {
			n.prevBounds = n.bounds
		}
	}
	if root == nil {
		return
	}
	if st.overlayLayoutsChanged {
		for _, id := range p.tree.overlays {
			if ovNode := p.tree.arena.resolve(id); ovNode != nil {
				commitOverlayPrevBounds(ovNode)
			}
		}
		return
	}
	for _, id := range st.relocatedOverlays[:st.relocatedLen] {
		if ovNode := p.tree.arena.resolve(id); ovNode != nil {
			commitOverlayPrevBounds(ovNode)
		}
	}
}

func (p *framePipeline) enqueueOverlayPlacedEvents() {
	if p == nil || p.verifyOnly || p.tree == nil {
		return
	}
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		if ov.spec.onPlaced == nil {
			ov.hasDeliveredPlaced = false
			ov.lastDeliveredPlaced = PlacedOverlay{}
			continue
		}
		if ov.hasDeliveredPlaced && ov.lastDeliveredPlaced == ov.placed {
			continue
		}
		placed := ov.placed
		fn := ov.spec.onPlaced
		ov.lastDeliveredPlaced = placed
		ov.hasDeliveredPlaced = true
		ovID := ovNode.id
		t := p.tree
		now := p.now
		p.enqueuePostEvent(func() {
			if p.win != nil && p.win.closed {
				return
			}
			n := t.arena.resolve(ovID)
			curOv := n.overlayCold()
			if curOv == nil || curOv.state != overlayActive {
				return
			}
			var cx Cx
			populateNodeCx(&cx, nil, t, n, now)
			cx.scope = nil
			ih := overlayInheritedCtx(curOv, t)
			cx.theme = ih.theme
			cx.layoutDir = ih.layoutDir
			fn(&cx, placed)
		})
	}
}

func (p *framePipeline) paintOverlayLayerTx(sc *scene.Scene, ovNode *RenderNode, baseTheme *Theme, viewport Rect, scale float32, tx *presentRestartState, skipCloseBtn *RenderNode) bool {
	if ovNode == nil || ovNode.flags&(flagDead|flagHidden) != 0 {
		return false
	}
	ov := ovNode.overlayCold()
	if ov == nil || ov.state != overlayActive {
		return false
	}
	ovTheme := ov.inheritedCtx.theme
	if ovTheme == nil {
		ovTheme = baseTheme
	}
	children := ovNode.children
	if skipCloseBtn != nil {
		children = overlayContentChildren(ovNode)
	}
	p.scrollbar.recordSnap = !nodeBlockedByOverlay(p.tree, ovNode)
	p.scrollbar.curXF = identityScrollbarAffine2D()
	p.scrollbar.effectDepth = 0
	p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:0]
	p.scrollbar.clipStack = p.scrollbar.clipStack[:0]
	p.paintPhys = newPhysEffectState(viewport, scale)
	m := sc.Mark()
	txMark := p.markCanvasPaintTx()
	var panicVal any
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicVal = r
			}
		}()
		for _, ch := range children {
			p.paintNodeTx(sc, ch, ovTheme, 1, viewport, scale, tx)
		}
	}()
	if panicVal == nil {
		sc.ReleaseMark(m)
		return false
	}
	sc.Rewind(m)
	p.rewindCanvasPaintTx(txMark)
	if isOverlayTopologyRestart(panicVal) || isUncatchablePanic(panicVal) {
		panic(panicVal)
	}
	err := recoveredToError(panicVal)
	curNode := ovNode.parentPtr
	curErr := err
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, p.tree.effectiveLayoutDir(), seedAllActiveOverlays, nil, tx, nil); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		return true
	}
}

func firstVisibleOverlayContentNode(ovNode *RenderNode) *RenderNode {
	if ovNode == nil {
		return nil
	}
	for _, ch := range overlayContentChildren(ovNode) {
		if vis := firstVisibleVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func firstLayoutVisualChild(n *RenderNode) *RenderNode {
	if n == nil || n.flags&(flagDead|flagStyleHidden) != 0 || n.isOverlayHost() {
		return nil
	}
	if !n.isTransparentHost() {
		return n
	}
	for _, ch := range n.children {
		if vis := firstLayoutVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func firstLayoutVisualChildNode(ovNode *RenderNode) *RenderNode {
	if ovNode == nil {
		return nil
	}
	for _, ch := range overlayContentChildren(ovNode) {
		if vis := firstLayoutVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func subtreeContainsOverlay(n *RenderNode) bool {
	if n == nil {
		return false
	}
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 {
			continue
		}
		if ch.isOverlayHost() || subtreeContainsOverlay(ch) {
			return true
		}
	}
	return false
}

func subtreeContainsDeferredReconcileHost(n *RenderNode) bool {
	if n == nil {
		return false
	}
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 {
			continue
		}
		if ch.isDeferredReconcileHost() || subtreeContainsDeferredReconcileHost(ch) {
			return true
		}
	}
	return false
}

func (p *framePipeline) detachQueuedHiddenDismiss(tk *overlayDismissTicket, th *Theme, dir LayoutDirection) bool {
	for i := range p.lifecycle.pendingHiddenDismissals {
		item := &p.lifecycle.pendingHiddenDismissals[i]
		if item.isLive && item.ticket == tk {
			item.isLive = false
			item.ovID = 0
			item.theme = th
			item.layoutDir = dir
			return true
		}
	}
	return false
}

func (p *framePipeline) transferInactiveChildHiddenDismissals(ownerOv, childOv *overlayCold, tx *presentRestartState) {
	if p.verifyOnly || tx == nil || ownerOv == nil || childOv == nil {
		return
	}
	for _, tk := range childOv.nestedHiddenTickets {
		if tk != nil && tk.state == dismissTicketOpen {
			ownerOv.nestedHiddenTickets = append(ownerOv.nestedHiddenTickets, tk)
		}
	}
	clear(childOv.nestedHiddenTickets)
	childOv.nestedHiddenTickets = childOv.nestedHiddenTickets[:0]

	tk := childOv.dismissTicket
	if tk == nil || tk.state != dismissTicketOpen {
		return
	}
	ih := overlayInheritedCtx(childOv, p.tree)
	switch childOv.hiddenDismiss {
	case hiddenDismissIdle:
	case hiddenDismissQueued:
		if p.detachQueuedHiddenDismiss(tk, ih.theme, ih.layoutDir) {
			ownerOv.nestedHiddenTickets = append(ownerOv.nestedHiddenTickets, tk)
			childOv.dismissTicket = nil
		}
		childOv.hiddenDismiss = hiddenDismissIdle
		childOv.hiddenDismissKey = overlayPriorityKey{}
	case hiddenDismissPending:
		key := childOv.hiddenDismissKey
		childOv.hiddenDismiss = hiddenDismissIdle
		childOv.hiddenDismissKey = overlayPriorityKey{}
		if childOv.spec.onDismiss != nil {
			childOv.dismissTicket = nil
			ownerOv.nestedHiddenTickets = append(ownerOv.nestedHiddenTickets, tk)
			tx.recordNestedHiddenDismiss(pendingHiddenDismiss{
				priority:  key,
				ticket:    tk,
				isLive:    false,
				onDismiss: childOv.spec.onDismiss,
				theme:     ih.theme,
				layoutDir: ih.layoutDir,
			})
		}
	}
}

func (p *framePipeline) collectNestedHiddenDismissals(ownerOv *overlayCold, nodes []*RenderNode, tx *presentRestartState) {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if !n.isOverlayHost() {
			p.collectNestedHiddenDismissals(ownerOv, n.children, tx)
			continue
		}
		childOv := n.overlayCold()
		if childOv == nil {
			continue
		}
		if childOv.spec.content == nil {
			continue
		}
		if childOv.state != overlayActive {
			p.transferInactiveChildHiddenDismissals(ownerOv, childOv, tx)
			p.collectNestedHiddenDismissals(ownerOv, n.children, tx)
			continue
		}
		p.collectNestedHiddenDismissals(ownerOv, n.children, tx)
		if childOv.hiddenDismiss == hiddenDismissIdle &&
			childOv.spec.dismissOnHidden &&
			childOv.spec.onDismiss != nil &&
			childOv.canTriggerHiddenDismiss() {
			key := snapshotOverlayPriorityKey(tx, p.tree, n, childOv)
			childOv.beginHiddenDismiss(key)
			if !p.verifyOnly && tx != nil {
				// Advance to Queued and move ticket ownership to the live owner host
				// so stageSubtreeUnmount(parent.children) preserves valid deferred
				// dismissal while owner Content=nil / re-show / unmount invalidates it.
				childOv.queueHiddenDismiss()
				tk := childOv.dismissTicket
				childOv.dismissTicket = nil
				ownerOv.nestedHiddenTickets = append(ownerOv.nestedHiddenTickets, tk)
				ih := overlayInheritedCtx(childOv, p.tree)
				tx.recordNestedHiddenDismiss(pendingHiddenDismiss{
					priority:  key,
					ticket:    tk,
					isLive:    false,
					onDismiss: childOv.spec.onDismiss,
					theme:     ih.theme,
					layoutDir: ih.layoutDir,
				})
			}
		}
	}
}

func (p *framePipeline) handleOverlayHiddenOrEmpty(ovNode *RenderNode, ov *overlayCold, s *overlayScratch, tx *presentRestartState) bool {
	if ov.spec.content == nil {
		ov.resetHiddenDismiss()
		p.deactivateOverlay(ovNode, overlayInactive, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return true
	}
	if ovNode.flags&flagHidden != 0 {
		p.collectNestedHiddenDismissals(ov, ovNode.children, tx)
		trigger := ov.hiddenDismiss == hiddenDismissIdle &&
			ov.state == overlayActive &&
			ov.spec.dismissOnHidden &&
			ov.spec.onDismiss != nil &&
			ov.canTriggerHiddenDismiss()
		prevKey := snapshotOverlayPriorityKey(tx, p.tree, ovNode, ov)
		p.deactivateOverlay(ovNode, overlayInactive, s, tx)
		if trigger {
			ov.beginHiddenDismiss(prevKey)
		}
		s.ovProcessed[ovNode.id] = struct{}{}
		return true
	}
	// Host is leaving hidden state (re-show/rebuild): unconditionally invalidate
	// any deferred nested hidden-dismiss snapshots captured under this host's prior
	// hide BEFORE early-returning for a parent still frozen in Pending/Queued
	// (preserves the parent's own ticket while cancelling stale unmounted children).
	ov.invalidateNestedHiddenTickets()
	if ov.hiddenDismiss != hiddenDismissIdle {
		ov.ovDirty = 0
		ov.pendingInhMask = 0
		s.ovProcessed[ovNode.id] = struct{}{}
		return true
	}
	return false
}

func (p *framePipeline) reviveHiddenDismissedOverlayIfVisible(ovNode *RenderNode, ov *overlayCold, allowWake bool) {
	if ovNode.flags&flagHidden == 0 && ov.spec.content != nil {
		ov.ovDirty |= ovDirtySpec
		p.tree.markDirty(ovNode, dirtyReconcile)
		if allowWake && p.win != nil {
			p.win.wakeIfNeedsNextFrame()
		}
	}
}

func (p *framePipeline) enqueueOverlayHiddenDismissEvents(st *presentRestartState, allowWake bool) {
	if p == nil || p.verifyOnly || p.tree == nil || st == nil {
		return
	}
	l := &p.lifecycle
	nextGen := l.hiddenDismissFrameGen + 1
	added := false
	for _, item := range st.nestedHiddenDismissals {
		item.frameGen = nextGen
		l.pendingHiddenDismissals = append(l.pendingHiddenDismissals, item)
		added = true
	}
	clear(st.nestedHiddenDismissals)
	st.nestedHiddenDismissals = st.nestedHiddenDismissals[:0]

	for _, id := range st.deactivatedOverlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.hiddenDismiss != hiddenDismissPending {
			continue
		}
		onDismiss := ov.spec.onDismiss
		if onDismiss == nil {
			ov.hiddenDismiss = hiddenDismissIdle
			ov.hiddenDismissKey = overlayPriorityKey{}
			_ = ov.dismissTicket.tryClaimHidden()
			p.reviveHiddenDismissedOverlayIfVisible(ovNode, ov, allowWake)
			continue
		}
		ov.queueHiddenDismiss()
		l.pendingHiddenDismissals = append(l.pendingHiddenDismissals, pendingHiddenDismiss{
			frameGen:  nextGen,
			priority:  ov.hiddenDismissKey,
			ticket:    ov.dismissTicket,
			isLive:    true,
			ovID:      id,
			onDismiss: onDismiss,
		})
		added = true
	}
	if added {
		l.hiddenDismissFrameGen = nextGen
		targetGen := nextGen
		p.enqueuePostEvent(func() {
			p.drainPendingHiddenDismissals(targetGen)
		})
	}
}

func (p *framePipeline) drainPendingHiddenDismissals(targetGen uint64) {
	l := &p.lifecycle
	if targetGen != l.hiddenDismissFrameGen {
		return
	}
	defer func() {
		if p.win != nil && p.win.closed {
			clear(l.pendingHiddenDismissals)
			l.pendingHiddenDismissals = nil
			return
		}
		if len(l.pendingHiddenDismissals) > 0 && targetGen == l.hiddenDismissFrameGen {
			l.hiddenDismissFrameGen++
			nextGen := l.hiddenDismissFrameGen
			p.enqueuePostEvent(func() {
				p.drainPendingHiddenDismissals(nextGen)
			})
		}
	}()
	for {
		if p.win != nil && p.win.closed {
			return
		}
		bestIdx := -1
		for i := range l.pendingHiddenDismissals {
			if l.pendingHiddenDismissals[i].frameGen > targetGen {
				continue
			}
			if bestIdx < 0 || overlayPriorityKeyHigher(l.pendingHiddenDismissals[i].priority, l.pendingHiddenDismissals[bestIdx].priority) {
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			return
		}
		last := len(l.pendingHiddenDismissals) - 1
		entry := l.pendingHiddenDismissals[bestIdx]
		l.pendingHiddenDismissals[bestIdx] = l.pendingHiddenDismissals[last]
		l.pendingHiddenDismissals[last] = pendingHiddenDismiss{}
		l.pendingHiddenDismissals = l.pendingHiddenDismissals[:last]
		p.runPendingHiddenDismiss(entry)
	}
}

func (p *framePipeline) runPendingHiddenDismiss(entry pendingHiddenDismiss) {
	if p.tree == nil || (p.win != nil && (p.win.closed || (p.win.app != nil && !p.win.app.isAlive()))) {
		return
	}
	if entry.isLive {
		ovNode := p.tree.arena.resolve(entry.ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			return
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.hiddenDismiss != hiddenDismissQueued || ov.dismissTicket != entry.ticket || !entry.ticket.tryClaimHidden() {
			return
		}
		ov.hiddenDismiss = hiddenDismissIdle
		ov.hiddenDismissKey = overlayPriorityKey{}
		p.reviveHiddenDismissedOverlayIfVisible(ovNode, ov, true)
		if p.win != nil {
			epoch := p.win.input.deactivateActionEpoch()
			prevEpoch := p.win.input.pushActionEpoch(epoch)
			defer p.win.input.popActionEpoch(prevEpoch)
			p.win.input.invokeMarkedOverlayDismissFn(p.tree, ovNode, epoch, entry.onDismiss)
			return
		}
		ih := overlayInheritedCtx(ov, p.tree)
		p.invokeWindowlessOverlayDismiss(ovNode, entry.onDismiss, ih.theme, ih.layoutDir)
		return
	}
	if !entry.ticket.tryClaimHidden() {
		return
	}
	if p.win != nil {
		epoch := p.win.input.deactivateActionEpoch()
		prevEpoch := p.win.input.pushActionEpoch(epoch)
		defer p.win.input.popActionEpoch(prevEpoch)
		p.win.input.invokeDetachedOverlayDismiss(p.tree, entry.onDismiss, entry.theme, entry.layoutDir)
		return
	}
	p.invokeWindowlessOverlayDismiss(nil, entry.onDismiss, entry.theme, entry.layoutDir)
}

func (p *framePipeline) invokeWindowlessOverlayDismiss(ovNode *RenderNode, fn func(*Cx), th *Theme, dir LayoutDirection) {
	if p == nil || p.tree == nil || fn == nil {
		return
	}
	app := treeApp(p.tree)
	if app != nil && !app.isAlive() {
		return
	}
	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)
	var cx Cx
	populateNodeCx(&cx, nil, p.tree, ovNode, p.now)
	cx.scope = nil
	if th != nil {
		cx.theme = th
	}
	cx.layoutDir = dir
	fn(&cx)
}
