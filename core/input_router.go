package core

import (
	"math"
	"slices"
	"time"
)

const (
	doubleClickMaxDistSq = 16.0
	eventCxStackCap      = 8
	eventEnvStackCap     = 8
	nodeChainStackCap    = 16
)

type retirementDelivery uint8

const (
	deliverySilent retirementDelivery = iota
	deliveryNotify
)

type offlineNodeCtx struct {
	targetID    NodeID
	bounds      Rect
	boundsValid bool
}

type frozenInteractNode struct {
	id            NodeID
	bounds        Rect
	boundsValid   bool
	onPointer     PointerHandler
	wrapPointers  []PointerHandler
	onDrag        DragHandler
	onExtDragOver func(cx *Cx, e ExternalDropEvent) DropOperation
	offlineCx     *Cx
}

func (f *frozenInteractNode) hasPointerHandler() bool {
	return f != nil && (f.onPointer != nil || hasNonNilPointerWrapper(f.wrapPointers))
}

type pointerCaptureKind uint8

const (
	captureNone pointerCaptureKind = iota
	captureExplicit
	captureReadOnlySelection
)

type captureClearReason uint8

const (
	captureClearUp captureClearReason = iota
	captureClearConsumedOutsideUp
	captureClearFullCancel
	captureClearSingleButtonCancel
	captureClearRetireCommit
	captureClearRetireAll
	captureClearFlushAbort
	captureClearMovePanic
	captureClearExplicitRelease
	captureClearSelectionCleared
)

type pointerCapture struct {
	kind      pointerCaptureKind
	targetID  NodeID
	owningBtn PointerButton
	gen       uint64
	onLost    func(*Cx)
}

func (c pointerCapture) isActive() bool   { return c.kind != captureNone && c.targetID.Valid() }
func (c pointerCapture) isExplicit() bool { return c.kind == captureExplicit && c.targetID.Valid() }
func (c pointerCapture) isReadOnlySelection() bool {
	return c.kind == captureReadOnlySelection && c.targetID.Valid()
}

type buttonPress struct {
	active        bool
	targetID      NodeID
	clickKey      NodeID
	startPos      Point
	clicks        int
	clickEligible bool
	downNotified  []NodeID
}

type pointerSession struct {
	id                  PointerID
	typ                 PointerType
	primary             bool
	gen                 uint64
	downButtons         PointerButtons
	retainedButtons     PointerButtons
	lastPos             Point
	hasLastPos          bool
	implicitChain       []NodeID
	presses             [5]buttonPress
	capture             pointerCapture
	drag                pointerDrag
	secondary           secondaryPress
	pendingReadOnlyLink pendingReadOnlyLink
}

type clickRecord struct {
	pointerID   PointerID
	pointerType PointerType
	targetID    NodeID
	pos         Point
	at          time.Time
	count       int
}

type cancelObligation struct {
	pointerID PointerID
	typ       PointerType
	primary   bool
	button    PointerButton
	buttons   PointerButtons
	pos       Point
	targetID  NodeID
	frozen    frozenInteractNode
	livePref  bool
}

type lostObligation struct {
	targetID NodeID
	onLost   func(*Cx)
	frozenCx *Cx
	livePref bool
}

type leaveObligation struct {
	pointerID PointerID
	typ       PointerType
	primary   bool
	buttons   PointerButtons
	pos       Point
	targetID  NodeID
	frozen    frozenInteractNode
	livePref  bool
}

type retireKey struct {
	pointerID PointerID
	typ       PointerType
	targetID  NodeID
}

type retireBatch struct {
	cancels      []cancelObligation
	dragCancels  []dragCancelObligation
	losts        []lostObligation
	leaves       []leaveObligation
	seenCancel   map[retireKey]struct{}
	seenLeave    map[retireKey]struct{}
	flags        []NodeID
	clearedHover []NodeID
}

type inputDispatchFrame struct {
	pointerID           PointerID
	pointerType         PointerType
	phase               PointerPhase
	button              PointerButton
	startCommitGen      uint64
	startHideGen        uint64
	aborted             bool
	allowHiddenInactive bool
}

type inputRouter struct {
	win *Window

	dispatchDepth             int
	commitGen                 uint64
	actionEpoch               uint64
	activeActionEpoch         uint64
	activePointerID           PointerID
	activePointerType         PointerType
	activePhase               PointerPhase
	activeButton              PointerButton
	activeInputKind           pendingInputKind
	activeStartCommitGen      uint64
	activeStartHideGen        uint64
	activeAborted             bool
	activeAllowHiddenInactive bool
	escapeConsumedByOverlay   bool
	dispatchFrameBacking      [8]inputDispatchFrame
	dispatchFrameStack        []inputDispatchFrame

	pointers              []pointerSession
	primaryTouchActive    bool
	nextCaptureGen        uint64
	nextPointerSessionGen uint64

	contextMenuPolicy      contextMenuPolicy
	ctrlPrimaryContextMenu bool

	hoverID      PointerID
	hoverType    PointerType
	hoverChain   []NodeID
	hoverScratch []NodeID
	cursorVisual cursorVisualState
	lastClick    clickRecord
	editable     editableInputState

	preFrameSnapshots         []frozenInteractNode
	preFrameSnapshotsCaptured bool

	extDrag       externalDragState
	extOutPending externalDragOutPending

	queue                   pendingInputQueue
	lastFlushedFullDirtySeq uint64
	flush                   discreteFlushState

	eventCxStack        [eventCxStackCap]Cx
	eventEnvStack       [eventCxStackCap][eventEnvStackCap]envScope
	eventActiveAppStack [eventCxStackCap]activeUIAppToken
	eventActiveAppExtra []activeUIAppToken
	eventCxDepth        int
}

func (r *inputRouter) resetHoverOwner() {
	r.hoverID = 0
	r.hoverType = PointerMouse
}

func (r *inputRouter) isHoverOwner(id PointerID, typ PointerType) bool {
	return len(r.hoverChain) > 0 && r.hoverID == id && r.hoverType == typ
}

func (r *inputRouter) wakeIfNeeded(needWake bool) {
	if needWake && r.win != nil {
		r.win.wakeOnNeedsFrame()
	}
}

func (r *inputRouter) pushActiveDispatchFrame() {
	if r.dispatchFrameStack == nil {
		r.dispatchFrameStack = r.dispatchFrameBacking[:0]
	}
	r.dispatchFrameStack = append(r.dispatchFrameStack, inputDispatchFrame{
		pointerID:           r.activePointerID,
		pointerType:         r.activePointerType,
		phase:               r.activePhase,
		button:              r.activeButton,
		startCommitGen:      r.activeStartCommitGen,
		startHideGen:        r.activeStartHideGen,
		aborted:             r.activeAborted,
		allowHiddenInactive: r.activeAllowHiddenInactive,
	})
}

func (r *inputRouter) popActiveDispatchFrame() {
	n := len(r.dispatchFrameStack)
	if n == 0 {
		return
	}
	f := r.dispatchFrameStack[n-1]
	r.dispatchFrameStack = r.dispatchFrameStack[:n-1]
	r.activePointerID = f.pointerID
	r.activePointerType = f.pointerType
	r.activePhase = f.phase
	r.activeButton = f.button
	r.activeStartCommitGen = f.startCommitGen
	r.activeStartHideGen = f.startHideGen
	r.activeAborted = f.aborted
	r.activeAllowHiddenInactive = f.allowHiddenInactive
}

func (r *inputRouter) enterInputDispatch(id PointerID, typ PointerType, phase PointerPhase, btn PointerButton) {
	if r.dispatchDepth > 0 {
		r.pushActiveDispatchFrame()
	}
	r.dispatchDepth++
	if r.win != nil && r.win.app != nil {
		r.win.app.inputDispatchDepth++
		if !r.win.closed && !r.win.app.isVerifyReadOnly() && phase != PointerLeave && phase != PointerCancel {
			r.win.app.recordLastInputWindow(r.win)
		}
	}
	r.activePointerID = id
	r.activePointerType = typ
	r.activePhase = phase
	r.activeButton = btn
	r.activeStartCommitGen = r.commitGen
	if r.win != nil {
		r.activeStartHideGen = r.win.hideGen
	} else {
		r.activeStartHideGen = 0
	}
	r.activeAborted = false
	r.activeAllowHiddenInactive = false
}

func (r *inputRouter) enterAgentDispatch() {
	if r.dispatchDepth > 0 {
		r.pushActiveDispatchFrame()
	}
	r.dispatchDepth++
	if r.win != nil && r.win.app != nil {
		r.win.app.inputDispatchDepth++
	}
	r.activePointerID = 0
	r.activePointerType = PointerMouse
	r.activePhase = 0
	r.activeButton = PointerButtonNone
	r.activeStartCommitGen = r.commitGen
	if r.win != nil {
		r.activeStartHideGen = r.win.hideGen
	} else {
		r.activeStartHideGen = 0
	}
	r.activeAborted = false
	r.activeAllowHiddenInactive = true
}

func (r *inputRouter) enterInputDispatchWithKind(kind pendingInputKind, id PointerID, typ PointerType, phase PointerPhase, btn PointerButton) pendingInputKind {
	prev := r.activeInputKind
	r.enterInputDispatch(id, typ, phase, btn)
	r.activeInputKind = kind
	return prev
}

func (r *inputRouter) popInputKind(prev pendingInputKind) {
	if r.dispatchDepth == 0 {
		r.activeInputKind = inputKindNone
		return
	}
	r.activeInputKind = prev
}

func (r *inputRouter) leaveInputDispatch() {
	if r.dispatchDepth > 0 {
		r.dispatchDepth--
		if r.win != nil && r.win.app != nil && r.win.app.inputDispatchDepth > 0 {
			r.win.app.inputDispatchDepth--
		}
	}
	if r.dispatchDepth > 0 {
		r.popActiveDispatchFrame()
		return
	}
	if r.dispatchDepth == 0 {
		r.activePointerID = 0
		r.activePointerType = PointerMouse
		r.activePhase = 0
		r.activeButton = PointerButtonNone
		r.activeInputKind = inputKindNone
		r.activeStartCommitGen = 0
		r.activeStartHideGen = 0
		r.activeAborted = false
		r.activeAllowHiddenInactive = false
		if r.dispatchFrameStack != nil {
			r.dispatchFrameStack = r.dispatchFrameStack[:0]
		}
	}
}

func (r *inputRouter) dismissDispatchAborted() bool {
	if r == nil || r.win == nil || r.win.closed {
		return true
	}
	if !r.activeAllowHiddenInactive && (r.win.effectiveHidden() || !r.win.activeSatisfiesInputKind(r.activeInputKind)) {
		return true
	}
	return r.win.hideGen != r.activeStartHideGen || r.activeAborted
}

func (r *inputRouter) dispatchRevoked() bool {
	return r.dismissDispatchAborted() || r.commitGen != r.activeStartCommitGen
}

func (r *inputRouter) tree() *treeStore {
	if r == nil || r.win == nil || r.win.pipeline == nil {
		return nil
	}
	return r.win.pipeline.tree
}

func (r *inputRouter) eventNow() time.Time {
	if r != nil && r.win != nil {
		return r.win.currentNow()
	}
	return time.Now()
}

func (r *inputRouter) findSessionIdx(id PointerID, typ PointerType) int {
	for i := range r.pointers {
		if r.pointers[i].id == id && r.pointers[i].typ == typ {
			return i
		}
	}
	return -1
}

func (r *inputRouter) ensureSessionIdx(id PointerID, typ PointerType) int {
	if idx := r.findSessionIdx(id, typ); idx >= 0 {
		return idx
	}
	primary := true
	if typ == PointerTouch {
		primary = !r.primaryTouchActive
		if primary {
			r.primaryTouchActive = true
		}
	}
	r.nextPointerSessionGen++
	r.pointers = append(r.pointers, pointerSession{
		id:      id,
		typ:     typ,
		primary: primary,
		gen:     r.nextPointerSessionGen,
	})
	return len(r.pointers) - 1
}

func (r *inputRouter) removeSessionAt(idx int) pointerSession {
	removed := r.pointers[idx]
	last := len(r.pointers) - 1
	if idx != last {
		r.pointers[idx] = r.pointers[last]
	}
	r.pointers[last] = pointerSession{}
	r.pointers = r.pointers[:last]
	if removed.typ == PointerTouch {
		r.recomputePrimaryTouchActive()
	}
	return removed
}

func (r *inputRouter) recomputePrimaryTouchActive() {
	for i := range r.pointers {
		if r.pointers[i].typ == PointerTouch {
			r.primaryTouchActive = true
			return
		}
	}
	r.primaryTouchActive = false
}

func clearSessionPendingReadOnlyLinkForButton(sess *pointerSession, btn PointerButton) {
	if sess == nil || !sess.pendingReadOnlyLink.active {
		return
	}
	if btn == PointerButtonNone || btn == sess.pendingReadOnlyLink.owningBtn || sess.downButtons == 0 {
		sess.pendingReadOnlyLink = pendingReadOnlyLink{}
	}
}

func (r *inputRouter) clearSessionCapture(sess *pointerSession, reason captureClearReason) (pointerCapture, bool) {
	if sess == nil || !sess.capture.isActive() {
		return pointerCapture{}, false
	}
	if (reason == captureClearMovePanic || reason == captureClearSelectionCleared) && !sess.capture.isReadOnlySelection() {
		return pointerCapture{}, false
	}
	if reason == captureClearExplicitRelease && !sess.capture.isExplicit() {
		return pointerCapture{}, false
	}
	capInfo := sess.capture
	sess.capture = pointerCapture{}
	if capInfo.isReadOnlySelection() && r.win != nil {
		if r.win.textSel.drag.ownedBy(sess.id, sess.typ, capInfo.gen) {
			stale := false
			if reason == captureClearSelectionCleared {
				stale = r.win.textSel.drag.stale
			}
			r.win.textSel.drag = readOnlySelectionDrag{stale: stale}
		}
		if reason == captureClearSelectionCleared || reason == captureClearMovePanic || reason == captureClearRetireCommit {
			if mask, ok := capInfo.owningBtn.Mask(); ok && sess.downButtons&mask != 0 {
				sess.secondary.suppressCanceledGesture(mask)
			}
			if sess.typ == PointerPen && visibleButtons(sess) == 0 {
				sess.implicitChain = nil
			}
		}
	}
	return capInfo, true
}

func (r *inputRouter) clearActiveReadOnlySelectionCapture() {
	if r == nil {
		return
	}
	clearedAny := false
	for i := range r.pointers {
		if _, ok := r.clearSessionCapture(&r.pointers[i], captureClearSelectionCleared); ok {
			clearedAny = true
		}
	}
	if r.win != nil && r.win.textSel.drag.active {
		r.win.textSel.drag = readOnlySelectionDrag{stale: r.win.textSel.drag.stale}
		clearedAny = true
	}
	if clearedAny && r.win != nil {
		r.win.markCursorDirty()
	}
}

func (r *inputRouter) cancelDownNotifiedForReadOnlyCapture(sess *pointerSession, btnIdx int, btn PointerButton, pos Point) {
	if sess == nil || btnIdx < 0 || btnIdx >= len(sess.presses) {
		return
	}
	press := &sess.presses[btnIdx]
	if len(press.downNotified) == 0 {
		return
	}
	remButtons := visibleButtons(sess)
	if mask, ok := btn.Mask(); ok {
		remButtons &^= mask
	}
	var cancels []cancelObligation
	var seenCancel map[retireKey]struct{}
	for _, id := range press.downNotified {
		cancels, seenCancel = r.appendCancelIfNeeded(cancels, seenCancel, sess.id, sess.typ, sess.primary, btn, remButtons, pos, id, true)
	}
	clear(press.downNotified)
	press.downNotified = press.downNotified[:0]
	for i := range cancels {
		r.enqueueCancelObligation(cancels[i])
	}
}

func (r *inputRouter) hasAnyActiveTarget() bool {
	if r.editable.drag.active || len(r.hoverChain) > 0 || (r.extDrag.active && r.extDrag.targetID.Valid()) || r.extOutPending.active || r.hasActiveExternalDragOutForWindow() {
		return true
	}
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.capture.isActive() || len(s.implicitChain) > 0 || s.drag.state != dragIdle || s.secondary.hasAnyPending() || s.pendingReadOnlyLink.active {
			return true
		}
		for b := range s.presses {
			if s.presses[b].targetID.Valid() || len(s.presses[b].downNotified) > 0 {
				return true
			}
		}
	}
	return false
}

func (r *inputRouter) isActiveFlagTarget(id NodeID) bool {
	if !id.Valid() {
		return false
	}
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.capture.isExplicit() && s.capture.targetID == id {
			return true
		}
		if s.drag.state == dragActive && s.drag.targetID == id {
			return true
		}
		for b := range s.presses {
			if s.presses[b].active && s.presses[b].targetID == id {
				return true
			}
		}
	}
	return false
}

func (r *inputRouter) isDraggingFlagTarget(id NodeID) bool {
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.drag.state == dragActive && s.drag.targetID == id {
			return true
		}
	}
	return r.isExternalDragOutFlagTarget(id)
}

func (r *inputRouter) syncInteractionFlags(id NodeID) bool {
	t := r.tree()
	if t == nil || !id.Valid() {
		return false
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	wantActive := r.isActiveFlagTarget(id)
	hadActive := n.flags&flagHasActive != 0
	wantDrag := r.isDraggingFlagTarget(id)
	hadDrag := n.flags&flagHasDragging != 0
	if wantActive == hadActive && wantDrag == hadDrag {
		return false
	}
	updateFlag(&n.flags, flagHasActive, wantActive)
	updateFlag(&n.flags, flagHasDragging, wantDrag)
	r.win.markCursorDirty()

	if n.kind == kindTextLink {
		if wantActive != hadActive && (!wantActive || nodeEligibleForPointer(t, n)) {
			markTextLinkVisualDirty(t, n, false)
			return true
		}
		return false
	}

	var clearedMask nodeFlags
	if hadActive && !wantActive {
		clearedMask |= flagHasActive
	}
	if hadDrag && !wantDrag {
		clearedMask |= flagHasDragging
	}
	added := (wantActive && !hadActive) || (wantDrag && !hadDrag)
	return r.markInteractionScopeOrStyleDirty(t, n, added, clearedMask)
}

func (r *inputRouter) markInteractionScopeOrStyleDirty(t *treeStore, n *RenderNode, added bool, clearedMask nodeFlags) bool {
	isScope := n.flags&flagInteractionScope != 0
	needWake := false
	if added && nodeEligibleForPointer(t, n) && n.hasInteractiveStates() {
		t.markDirty(n, dirtyStyle)
	}
	if clearedMask != 0 && n.hasResolvedDynStyle() && n.cold.dynStyle.lastStateFlags&clearedMask != 0 {
		t.markDirty(n, dirtyStyle)
		needWake = true
	}
	if (added || clearedMask != 0) && isScope {
		n.addInhDirtyMask(inhInteraction)
		t.markDirty(n, dirtyStyle)
		needWake = true
	}
	return needWake
}

func (r *inputRouter) clearHoverFlag(id NodeID) bool {
	t := r.tree()
	if t == nil || !id.Valid() {
		return false
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHasHover == 0 {
		return false
	}
	n.flags &^= flagHasHover
	r.win.markCursorDirty()
	if n.kind == kindTextLink {
		markTextLinkVisualDirty(t, n, false)
		return true
	}
	return r.markInteractionScopeOrStyleDirty(t, n, false, flagHasHover)
}

func (r *inputRouter) setHoverFlag(id NodeID) {
	t := r.tree()
	if t == nil || !id.Valid() {
		return
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHasHover != 0 {
		return
	}
	n.flags |= flagHasHover
	r.win.markCursorDirty()
	if n.kind == kindTextLink {
		if nodeEligibleForPointer(t, n) {
			markTextLinkVisualDirty(t, n, false)
		}
		return
	}
	_ = r.markInteractionScopeOrStyleDirty(t, n, true, 0)
}

func (r *inputRouter) appendActiveTargets(dst []NodeID) []NodeID {
	dst = appendUniqueIDs(dst, r.hoverChain)
	if r.extDrag.active {
		dst = appendUniqueID(dst, r.extDrag.targetID)
	}
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.capture.isExplicit() {
			dst = appendUniqueID(dst, s.capture.targetID)
		}
		if s.drag.state == dragActive {
			dst = appendUniqueID(dst, s.drag.targetID)
		}
		dst = appendUniqueIDs(dst, s.implicitChain)
		for b := range s.presses {
			dst = appendUniqueID(dst, s.presses[b].targetID)
			dst = appendUniqueIDs(dst, s.presses[b].downNotified)
		}
	}
	return dst
}

func appendUniqueID(dst []NodeID, id NodeID) []NodeID {
	if !id.Valid() || slices.Contains(dst, id) {
		return dst
	}
	return append(dst, id)
}

func appendUniqueIDs(dst, src []NodeID) []NodeID {
	for _, id := range src {
		dst = appendUniqueID(dst, id)
	}
	return dst
}

func (r *inputRouter) clearPreFrameSnapshots() {
	if r == nil {
		return
	}
	clear(r.preFrameSnapshots)
	r.preFrameSnapshots = r.preFrameSnapshots[:0]
	r.preFrameSnapshotsCaptured = false
}

// ensurePreFrameSnapshots records read-only snapshots of every active pointer
// target once before Phase 1 mutation or Phase 2-4a ErrorBoundary teardown.
func (r *inputRouter) ensurePreFrameSnapshots(tree *treeStore, now time.Time, usePrevBounds bool) {
	if r == nil || tree == nil || r.preFrameSnapshotsCaptured || !r.hasAnyActiveTarget() {
		return
	}
	var buf [nodeChainStackCap]NodeID
	ids := r.appendActiveTargets(buf[:0])
	snaps := r.preFrameSnapshots[:0]
	for _, id := range ids {
		n := tree.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		snaps = append(snaps, buildFrozenInteractNode(tree, n, now, usePrevBounds))
	}
	r.preFrameSnapshots = snaps
	r.preFrameSnapshotsCaptured = true
}

func (r *inputRouter) lookupPreFrameSnapshot(id NodeID) (frozenInteractNode, bool) {
	for i := range r.preFrameSnapshots {
		if r.preFrameSnapshots[i].id == id {
			return r.preFrameSnapshots[i], true
		}
	}
	return frozenInteractNode{}, false
}

func (r *inputRouter) resolveFrozenForRetire(tree *treeStore, id NodeID, now time.Time) frozenInteractNode {
	if snap, ok := r.lookupPreFrameSnapshot(id); ok {
		return snap
	}
	if tree != nil {
		if n := tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			return buildFrozenInteractNode(tree, n, now, true)
		}
	}
	return frozenInteractNode{
		id:        id,
		offlineCx: &Cx{app: treeApp(tree), win: treeWin(tree), tree: tree, now: now, offline: &offlineNodeCtx{targetID: id}},
	}
}

func treeApp(t *treeStore) *App {
	if t == nil {
		return nil
	}
	return t.app
}

func treeWin(t *treeStore) *Window {
	if t == nil {
		return nil
	}
	return t.win
}

func buildFrozenInteractNode(tree *treeStore, n *RenderNode, now time.Time, usePrevBounds bool) frozenInteractNode {
	bounds, boundsValid := nodeSnapshotBounds(tree, n, usePrevBounds)
	var onPtr PointerHandler
	var wraps []PointerHandler
	var onDrag DragHandler
	var onExtDragOver func(cx *Cx, e ExternalDropEvent) DropOperation
	if n.cold != nil && n.cold.interact != nil {
		onPtr = n.cold.interact.onPointer
		wraps = n.cold.interact.wrapPointers
		onDrag = n.cold.interact.onDrag
		if n.cold.interact.extDnd != nil {
			onExtDragOver = n.cold.interact.extDnd.onDragOver
		}
	}
	return frozenInteractNode{
		id:            n.id,
		bounds:        bounds,
		boundsValid:   boundsValid,
		onPointer:     onPtr,
		wrapPointers:  wraps,
		onDrag:        onDrag,
		onExtDragOver: onExtDragOver,
		offlineCx:     freezeOfflineNodeCx(tree, n, now, bounds, boundsValid),
	}
}

func nodeSnapshotBounds(tree *treeStore, n *RenderNode, usePrevBounds bool) (Rect, bool) {
	geom := eventGeometryNode(n)
	if geom == nil {
		return Rect{}, false
	}
	if usePrevBounds {
		return nodePrevWindowBounds(tree, geom)
	}
	if geom.flags&flagHidden != 0 {
		return Rect{}, false
	}
	return nodeWindowBounds(tree, geom)
}

func nodeLiveBounds(tree *treeStore, n *RenderNode) (Rect, bool) {
	geom := eventGeometryNode(n)
	if geom == nil || geom.flags&flagHidden != 0 {
		return Rect{}, false
	}
	return nodeWindowBounds(tree, geom)
}

func collectAncestors(n *RenderNode, buf *[nodeChainStackCap]*RenderNode) []*RenderNode {
	anc := buf[:0]
	for cur := n; cur != nil; cur = cur.parentPtr {
		anc = append(anc, cur)
	}
	slices.Reverse(anc)
	return anc
}

func nodeIDOrZero(n *RenderNode) NodeID {
	if n == nil {
		return 0
	}
	return n.id
}

func populateNodeCx(dst *Cx, envBuf *[eventEnvStackCap]envScope, tree *treeStore, n *RenderNode, now time.Time) {
	var ancBuf [nodeChainStackCap]*RenderNode
	anc := collectAncestors(n, &ancBuf)
	th := treeApp(tree).Theme()
	var envHead *envScope
	envUsed := 0
	var scope Scope
	for _, cur := range anc {
		if ov := cur.themeOverride(); ov != nil {
			th = ov
		}
		if cur.cold != nil {
			for _, es := range cur.cold.envScopes {
				if es.scope == nil {
					continue
				}
				var slot *envScope
				if envBuf != nil && envUsed < len(envBuf) {
					slot = &envBuf[envUsed]
					envUsed++
				} else {
					slot = &envScope{}
				}
				*slot = envScope{
					parent: envHead,
					keyID:  es.scope.keyID,
					val:    es.scope.val,
				}
				envHead = slot
			}
			if cur.kind == kindComponent && cur.flags&flagDead == 0 && cur.cold.comp != nil {
				scope = cur.cold.comp
			}
		}
	}
	dir := tree.effectiveLayoutDir()
	if geom := eventGeometryNode(n); geom != nil {
		dir = geom.effectiveLayoutDir()
	}
	*dst = Cx{
		app:       treeApp(tree),
		win:       treeWin(tree),
		tree:      tree,
		env:       envHead,
		theme:     th,
		layoutDir: dir,
		now:       now,
		scope:     scope,
		nodeID:    nodeIDOrZero(n),
	}
}

func freezeOfflineNodeCx(tree *treeStore, n *RenderNode, now time.Time, bounds Rect, boundsValid bool) *Cx {
	cx := &Cx{}
	populateNodeCx(cx, nil, tree, n, now)
	cx.scope = nil
	cx.offline = &offlineNodeCtx{
		targetID:    n.id,
		bounds:      bounds,
		boundsValid: boundsValid,
	}
	return cx
}

func (r *inputRouter) pushEventCx(tree *treeStore, n *RenderNode, now time.Time) (*Cx, int) {
	depth := r.eventCxDepth
	r.eventCxDepth++
	tok := pushActiveUIApp(treeApp(tree))
	if depth < len(r.eventCxStack) {
		r.eventActiveAppStack[depth] = tok
		cx := &r.eventCxStack[depth]
		populateNodeCx(cx, &r.eventEnvStack[depth], tree, n, now)
		return cx, depth
	}
	extraIdx := depth - len(r.eventCxStack)
	if extraIdx < len(r.eventActiveAppExtra) {
		r.eventActiveAppExtra[extraIdx] = tok
	} else {
		r.eventActiveAppExtra = append(r.eventActiveAppExtra, tok)
	}
	cx := &Cx{}
	populateNodeCx(cx, nil, tree, n, now)
	return cx, depth
}

func (r *inputRouter) popEventCx(depth int) {
	var tok activeUIAppToken
	if depth < len(r.eventCxStack) {
		tok = r.eventActiveAppStack[depth]
		r.eventActiveAppStack[depth] = activeUIAppToken{}
		r.eventCxStack[depth] = Cx{}
		clear(r.eventEnvStack[depth][:])
	} else if extraIdx := depth - len(r.eventCxStack); extraIdx >= 0 && extraIdx < len(r.eventActiveAppExtra) {
		tok = r.eventActiveAppExtra[extraIdx]
		r.eventActiveAppExtra[extraIdx] = activeUIAppToken{}
		if extraIdx == len(r.eventActiveAppExtra)-1 {
			r.eventActiveAppExtra = r.eventActiveAppExtra[:extraIdx]
		}
	}
	popActiveUIApp(tok)
	if r.eventCxDepth > 0 {
		r.eventCxDepth--
	}
}

func hasNonNilPointerWrapper(wraps []PointerHandler) bool {
	for _, fn := range wraps {
		if fn != nil {
			return true
		}
	}
	return false
}

func nodeHasPointerHandler(n *RenderNode) bool {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	return ic.onPointer != nil || hasNonNilPointerWrapper(ic.wrapPointers)
}

func nodeIgnorePointer(n *RenderNode) bool {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			return false
		}
		if cur.flags&flagIgnorePointer != 0 {
			return true
		}
	}
	return false
}

func nodeEligibleForPointer(t *treeStore, n *RenderNode) bool {
	if n == nil || n.flags&(flagDead|flagHidden|flagDisabled) != 0 || nodeIgnorePointer(n) || nodeBlockedByOverlay(t, n) {
		return false
	}
	if n.kind == kindTextLink && (n.cold == nil || n.cold.textLink == nil || len(n.cold.textLink.hits) == 0) {
		return false
	}
	geom := eventGeometryNode(n)
	return geom != nil && geom.flags&(flagDead|flagHidden|flagDisabled) == 0 && !nodeIgnorePointer(geom)
}

func styleSpecHasActive(sp *styleSpec) bool {
	return sp != nil && sp.states != nil && sp.states.active != nil
}

func nodeHasActiveStyle(n *RenderNode) bool {
	if styleSpecHasActive(n.declaredStyle.spec) {
		return true
	}
	if n.cold == nil {
		return false
	}
	c := &n.cold.styleChain
	if styleSpecHasActive(c.s0) || styleSpecHasActive(c.s1) {
		return true
	}
	if c.more == nil {
		return false
	}
	return slices.ContainsFunc(*c.more, styleSpecHasActive)
}

func nodeHasClickCallbacks(n *RenderNode) bool {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	return ic.onClick != nil || ic.onDoubleClick != nil || ic.onDrag != nil || !isEmptyActionCall(ic.actionCall)
}

func hasClickOrActiveTarget(n *RenderNode) bool {
	if n == nil {
		return false
	}
	if nodeHasClickCallbacks(n) {
		return true
	}
	return nodeHasActiveStyle(n)
}

func nodeClickPressStillActive(t *treeStore, n *RenderNode) bool {
	return nodeEligibleForPointer(t, n) && hasClickOrActiveTarget(n) && !nodeActivationBlocked(n)
}

func buttonIndex(b PointerButton) (int, bool) {
	if b < PointerButtonPrimary || b > PointerButtonForward {
		return -1, false
	}
	return int(b - PointerButtonPrimary), true
}

func isSingleButtonMask(m PointerButtons) (PointerButton, bool) {
	switch m {
	case PointerButtonsPrimary:
		return PointerButtonPrimary, true
	case PointerButtonsSecondary:
		return PointerButtonSecondary, true
	case PointerButtonsMiddle:
		return PointerButtonMiddle, true
	case PointerButtonsBack:
		return PointerButtonBack, true
	case PointerButtonsForward:
		return PointerButtonForward, true
	default:
		return PointerButtonNone, false
	}
}

func clampUnitFloat32(v float32) float32 {
	if !isFinite(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampTilt(v float32) float32 {
	if !isFinite(v) {
		return 0
	}
	if v < -90 {
		return -90
	}
	if v > 90 {
		return 90
	}
	return v
}

func normalizeTwist(v float32) float32 {
	if !isFinite(v) {
		return 0
	}
	m := math.Mod(float64(v), 360)
	if m < 0 {
		m += 360
	}
	out := float32(m)
	if out >= 360 || out == 0 {
		return 0
	}
	return out
}

func clampNonNegFloat32(v float32) float32 {
	if !isFinite(v) || v < 0 {
		return 0
	}
	return v
}

func distSq(a, b Point) float64 {
	dx := float64(a.X) - float64(b.X)
	dy := float64(a.Y) - float64(b.Y)
	return dx*dx + dy*dy
}

func visibleButtons(s *pointerSession) PointerButtons {
	if s == nil {
		return PointerButtonsNone
	}
	return s.downButtons &^ (s.secondary.consumedOutsideButtons | s.secondary.suppressedMoveButtons)
}

// isFullyConsumedOutside reports whether every currently held button on an
// uncaptured session is hidden from visibleButtons (either consumedOutsideButtons
// or suppressedMoveButtons).
func isFullyConsumedOutside(s *pointerSession) bool {
	return s != nil && !s.capture.isActive() && s.downButtons != 0 && visibleButtons(s) == 0
}

func (r *inputRouter) normalizeCanonicalPointerInput(ev PointerEvent) (PointerEvent, bool) {
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	var sess *pointerSession
	if sessIdx >= 0 {
		sess = &r.pointers[sessIdx]
	}
	if ev.Type == PointerTouch && ev.Phase != PointerDown && sess == nil {
		return ev, false
	}
	if (ev.Phase == PointerLeave || ev.Phase == PointerCancel) && (!isFinite(ev.Position.X) || !isFinite(ev.Position.Y)) {
		if sess != nil && sess.hasLastPos {
			ev.Position = sess.lastPos
		} else {
			ev.Position = Point{}
		}
	}
	if ev.Phase != PointerDown {
		ev.Clicks = 0
	}
	if (ev.Phase == PointerMove || ev.Phase == PointerUp) && sess != nil && sess.hasLastPos {
		ev.Delta = ev.Position.Sub(sess.lastPos)
	} else {
		ev.Delta = Point{}
	}
	var curButtons PointerButtons
	if sess != nil {
		curButtons = visibleButtons(sess)
		if ev.Type == PointerTouch {
			ev.Primary = sess.primary
		}
	} else if ev.Type == PointerTouch {
		ev.Primary = !r.primaryTouchActive
	} else {
		ev.Primary = true
	}
	ev.Buttons = curButtons
	ev.Pressure = clampUnitFloat32(ev.Pressure)
	ev.TiltX = clampTilt(ev.TiltX)
	ev.TiltY = clampTilt(ev.TiltY)
	ev.Twist = normalizeTwist(ev.Twist)
	ev.ContactSize = Size{
		Width:  clampNonNegFloat32(ev.ContactSize.Width),
		Height: clampNonNegFloat32(ev.ContactSize.Height),
	}
	return ev, true
}

func validButtonForPhase(phase PointerPhase, btn *PointerButton) bool {
	switch phase {
	case PointerDown, PointerUp:
		_, ok := btn.Mask()
		return ok
	case PointerCancel:
		if *btn == PointerButtonNone {
			return true
		}
		_, ok := btn.Mask()
		return ok
	case PointerMove, PointerLeave:
		*btn = PointerButtonNone
		return true
	default:
		return false
	}
}

func (w *Window) dispatchPointerSync(ev PointerEvent) (deferred bool) {
	r := &w.input
	if ev.Phase == PointerDown || ev.Phase == PointerUp {
		in := pendingInput{kind: inputKindPointer, pointer: ev}
		if !w.prepareDiscreteInput(in) {
			return false
		}
		if w.shouldDeferDiscreteInput() {
			r.pushFrontPendingInput(in)
			return true
		}
	}
	norm, ok := r.normalizeCanonicalPointerInput(ev)
	if !ok {
		return false
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindPointer, norm.PointerID, norm.Type, norm.Phase, norm.Button)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
	}()
	switch norm.Phase {
	case PointerMove:
		r.handleMove(norm)
	case PointerDown:
		r.dispatchPointerDown(norm)
	case PointerUp:
		r.handleUp(norm)
	case PointerCancel:
		r.handleCancel(norm)
	case PointerLeave:
		r.handleLeave(norm)
	case PointerEnter:
	default:
	}
	completed = true
	return false
}

func (r *inputRouter) dispatchPointerDown(ev PointerEvent) {
	r.win.focus.lastInputKeyboard = false
	if r.activeActionEpoch == 0 {
		r.escapeConsumedByOverlay = false
	}
	epoch := r.nextActionEpoch()
	prevEpoch := r.pushActionEpoch(epoch)
	defer r.popActionEpoch(prevEpoch)
	r.handleDown(ev, epoch)
}

func (w *Window) capturePointer(target NodeID, pointerID PointerID, onLost func(*Cx)) CaptureHandle {
	if w == nil || !w.canAcceptPointerOrWheelInput() {
		return CaptureHandle{}
	}
	if w.app.effectivePhase() != phaseIdle || w.pipeline.lifecycle.drainingPostEvents {
		return CaptureHandle{}
	}
	r := &w.input
	if r.dispatchDepth <= 0 || r.dispatchRevoked() || r.activePointerID != pointerID {
		return CaptureHandle{}
	}
	if r.activePhase != PointerDown && r.activePhase != PointerMove {
		return CaptureHandle{}
	}
	sessIdx := r.findSessionIdx(r.activePointerID, r.activePointerType)
	if sessIdx < 0 || r.pointers[sessIdx].downButtons == 0 {
		return CaptureHandle{}
	}
	sess := &r.pointers[sessIdx]
	visButtons := visibleButtons(sess)
	if visButtons == 0 {
		return CaptureHandle{}
	}
	owningBtn, ok := resolveCaptureOwningButton(r.activePhase, r.activeButton, visButtons)
	if !ok || sess.secondary.suppressedUpButtons.Has(owningBtn) {
		return CaptureHandle{}
	}
	t := r.tree()
	if t == nil || !target.Valid() || !nodeEligibleForPointer(t, t.arena.resolve(target)) {
		return CaptureHandle{}
	}
	if sess.capture.isActive() {
		if sess.capture.isExplicit() && sess.capture.targetID == target && sess.id == pointerID {
			sess.capture.onLost = onLost
			return CaptureHandle{winID: w.id, pointerID: sess.id, target: target, gen: sess.capture.gen}
		}
		return CaptureHandle{}
	}
	if sess.drag.state == dragPending {
		sess.drag = pointerDrag{}
	}
	clearSessionPendingReadOnlyLinkForButton(sess, PointerButtonNone)
	r.clearExternalDragOutPendingForButton(sess.id, sess.typ, PointerButtonNone)
	r.resetEditableInteraction()
	sess.secondary.clearAllPending()
	r.nextCaptureGen++
	gen := r.nextCaptureGen
	sess.capture = pointerCapture{
		kind:      captureExplicit,
		targetID:  target,
		owningBtn: owningBtn,
		gen:       gen,
		onLost:    onLost,
	}
	w.markCursorDirty()
	var oldTarget NodeID
	if btnIdx, valid := buttonIndex(owningBtn); valid {
		press := &sess.presses[btnIdx]
		oldTarget = press.targetID
		press.active = false
		press.targetID = 0
		press.startPos = Point{}
		press.clicks = 0
		press.clickEligible = false
		// Preserve press.downNotified so subsequent Cancel still notifies Down listeners.
	}
	if oldTarget.Valid() {
		r.syncInteractionFlags(oldTarget)
	}
	r.syncInteractionFlags(target)
	if r.win.scroll.hover.matchesPointer(sess.id, sess.typ) {
		r.clearScrollbarHover(t, true)
	}
	return CaptureHandle{winID: w.id, pointerID: sess.id, target: target, gen: gen}
}

func resolveCaptureOwningButton(phase PointerPhase, activeBtn PointerButton, down PointerButtons) (PointerButton, bool) {
	if phase == PointerDown {
		_, ok := activeBtn.Mask()
		return activeBtn, ok
	}
	return isSingleButtonMask(down)
}

func (w *Window) releasePointer(h CaptureHandle) {
	if w == nil || w.closed || !h.Valid() || w.id != h.winID {
		return
	}
	r := &w.input
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.id != h.pointerID || !s.capture.isExplicit() || s.capture.targetID != h.target || s.capture.gen != h.gen {
			continue
		}
		capInfo, _ := r.clearSessionCapture(s, captureClearExplicitRelease)
		capID, capTyp := s.id, s.typ
		w.markCursorDirty()
		r.syncInteractionFlags(capInfo.targetID)
		r.reevaluateScrollbarHoverAfterSuppressionExit(capID, capTyp)
		if capInfo.onLost != nil {
			r.enqueueLostObligation(lostObligation{
				targetID: capInfo.targetID,
				onLost:   capInfo.onLost,
				frozenCx: r.freezeFallbackCx(capInfo.targetID),
				livePref: true,
			})
		}
		w.flushPostAndPendingAtSafeExit()
		return
	}
}

func enabledHitOrNil(rawHit *RenderNode) *RenderNode {
	if rawHit == nil || rawHit.flags&flagDisabled != 0 {
		return nil
	}
	return rawHit
}

func (r *inputRouter) hitTestEnabled(pt Point) *RenderNode {
	t := r.tree()
	if t == nil {
		return nil
	}
	return enabledHitOrNil(hitTestTree(t, pt))
}

func (r *inputRouter) fillNodeChain(dst []NodeID, leaf *RenderNode) []NodeID {
	dst = dst[:0]
	for cur := leaf; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			break
		}
		dst = append(dst, cur.id)
	}
	slices.Reverse(dst)
	return dst
}

func (r *inputRouter) copyNodeChain(src []NodeID, buf *[nodeChainStackCap]NodeID) []NodeID {
	if len(src) <= len(buf) {
		out := buf[:len(src)]
		copy(out, src)
		return out
	}
	out := make([]NodeID, len(src))
	copy(out, src)
	return out
}

func nodeHasInteractiveClickAction(n *RenderNode) bool {
	if nodeHasClickCallbacks(n) {
		return true
	}
	return isToggleSemanticRole(exportSemanticRole(n))
}

func (r *inputRouter) findClickTarget(chain []NodeID) NodeID {
	t := r.tree()
	if t == nil {
		return 0
	}
	for _, id := range slices.Backward(chain) {
		n := t.arena.resolve(id)
		if !nodeEligibleForPointer(t, n) {
			continue
		}
		if n.flags&flagBlockActivation != 0 {
			return 0
		}
		if !hasClickOrActiveTarget(n) {
			continue
		}
		if nodeActivationBlocked(n) {
			if nodeHasInteractiveClickAction(n) {
				return 0
			}
			continue
		}
		return n.id
	}
	return 0
}

func (r *inputRouter) resolveDownClicks(ev PointerEvent, clickTarget NodeID) int {
	if ev.Button != PointerButtonPrimary {
		r.lastClick = clickRecord{}
		if ev.Clicks < 1 {
			return 1
		}
		return ev.Clicks
	}
	prev := r.lastClick
	r.lastClick = clickRecord{}
	if ev.Clicks >= 1 {
		return ev.Clicks
	}
	if !clickTarget.Valid() || prev.targetID != clickTarget || prev.pointerID != ev.PointerID || prev.pointerType != ev.Type {
		return 1
	}
	dt := r.eventNow().Sub(prev.at)
	if dt < 0 || dt > r.win.doubleClickInterval() || distSq(ev.Position, prev.pos) > doubleClickMaxDistSq {
		return 1
	}
	return prev.count + 1
}

func (r *inputRouter) handleMove(ev PointerEvent) {
	completed := false
	defer func() {
		if !completed {
			r.abortDragOnMovePanic(ev.PointerID, ev.Type)
		}
	}()
	r.handleMoveBody(ev)
	completed = true
}

func (r *inputRouter) handleMoveBody(ev PointerEvent) {
	r.updateCursorVisualMoveOrDown(ev)
	sessIdx := r.ensureSessionIdx(ev.PointerID, ev.Type)
	sess := &r.pointers[sessIdx]
	sess.lastPos = ev.Position
	sess.hasLastPos = true
	sess.secondary.cancelPendingBeyondThreshold(ev.Position, r.win.dragThresholdSq())
	ev.Primary = sess.primary
	outButtons := visibleButtons(sess)
	ev.Buttons = outButtons
	if r.win.scroll.drag.matchesPointer(ev.PointerID, ev.Type) {
		r.handleScrollbarDragMove(ev)
		return
	}
	if isFullyConsumedOutside(sess) {
		return
	}
	if ev.Pressure == 0 && ev.Buttons != 0 {
		ev.Pressure = 0.5
	}
	if sess.capture.isActive() {
		if sess.capture.isReadOnlySelection() {
			if r.win.textSel.drag.ownedBy(ev.PointerID, ev.Type, sess.capture.gen) && !r.win.textSel.drag.stale {
				d := &r.win.textSel.drag
				if !d.crossedThreshold && distSq(d.startPos, ev.Position) >= r.win.dragThresholdSq() {
					d.crossedThreshold = true
				}
				r.win.updateReadOnlySelectionDragAt(ev.Position)
			}
			return
		}
		r.activePhase = PointerMove
		r.activeButton = PointerButtonNone
		r.dispatchSinglePointer(sess.capture.targetID, ev)
		r.advanceDragOnMove(ev, true)
		return
	}
	var chainBuf [nodeChainStackCap]NodeID
	var chain []NodeID
	if ev.Type == PointerMouse || (ev.Type == PointerPen && len(sess.implicitChain) == 0) {
		rawHit := hitTestTree(r.tree(), ev.Position)
		r.syncScrollbarHoverFromRawHit(ev.PointerID, ev.Type, ev.Position, rawHit)
		hit := enabledHitOrNil(rawHit)
		if !r.syncHoverChain(ev.PointerID, ev.Type, ev.Primary, ev.Buttons, ev, hit) {
			return
		}
		if r.dispatchRevoked() {
			return
		}
		chain = r.copyNodeChain(r.hoverChain, &chainBuf)
	} else {
		chain = r.copyNodeChain(sess.implicitChain, &chainBuf)
	}
	if sessIdx = r.findSessionIdx(ev.PointerID, ev.Type); sessIdx >= 0 {
		sess = &r.pointers[sessIdx]
		if sess.pendingReadOnlyLink.active && !sess.pendingReadOnlyLink.crossedThreshold &&
			distSq(sess.pendingReadOnlyLink.startPos, ev.Position) >= r.win.dragThresholdSq() {
			sess.pendingReadOnlyLink.crossedThreshold = true
			if bIdx, ok := buttonIndex(sess.pendingReadOnlyLink.owningBtn); ok {
				sess.presses[bIdx].clickEligible = false
			}
		}
	}
	r.activePhase = PointerMove
	r.activeButton = PointerButtonNone
	handled := r.dispatchChainPointer(chain, ev, -1)
	if !handled && !r.dispatchRevoked() {
		if sessIdx = r.findSessionIdx(ev.PointerID, ev.Type); sessIdx >= 0 {
			sess = &r.pointers[sessIdx]
			if sess.pendingReadOnlyLink.active &&
				sess.pendingReadOnlyLink.crossedThreshold &&
				!sess.capture.isActive() {
				if r.promotePendingReadOnlyLink(sess, ev) {
					return
				}
			}
		}
	}
	r.advanceDragOnMove(ev, handled)
	if !r.isEditableDragPointer(ev.PointerID, ev.Type) {
		r.advanceExternalDragOutOnMove(ev, handled)
	} else if !r.dispatchRevoked() {
		r.updateEditableDragOnMove(ev)
	}
}

func (r *inputRouter) recordConsumedOutsideDown(sess *pointerSession, btnIdx int, mask PointerButtons, ev PointerEvent, abortDrag bool) {
	sess.lastPos = ev.Position
	sess.hasLastPos = true
	sess.downButtons |= mask
	sess.secondary.consumedOutsideButtons |= mask
	sess.secondary.clearSuppressed(mask)
	sess.secondary.clearPending(ev.Button)
	clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
	r.clearPressSlot(sess, btnIdx)
	r.lastClick = clickRecord{}
	r.clearEditableClickRecord()
	if abortDrag && ev.Button == PointerButtonPrimary {
		if sess.drag.state != dragIdle {
			r.abortExistingDrag(sess)
		}
		if r.isEditableDragPointer(ev.PointerID, ev.Type) {
			r.stopEditableDrag()
		}
		r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, ev.Button)
	}
}

func (r *inputRouter) handleDown(ev PointerEvent, epoch uint64) {
	r.updateCursorVisualMoveOrDown(ev)
	mask, _ := ev.Button.Mask()
	btnIdx, _ := buttonIndex(ev.Button)

	// Step 1: read-only session lookup before overlay dismiss so aborted downs
	// never leave orphaned sessions.
	var capTargetID NodeID
	var capActive bool
	var prevConsumedOutside PointerButtons
	var prevVisibleButtons PointerButtons
	capIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if capIdx >= 0 {
		s := &r.pointers[capIdx]
		capActive = s.capture.isActive()
		if capActive {
			capTargetID = s.capture.targetID
		}
		prevConsumedOutside = s.secondary.consumedOutsideButtons
		prevVisibleButtons = visibleButtons(s)
	}

	// Absorb chord presses on the pointer currently owning a scrollbar drag/page gesture.
	if capIdx >= 0 && r.win.scroll.drag.matchesPointer(ev.PointerID, ev.Type) {
		r.recordConsumedOutsideDown(&r.pointers[capIdx], btnIdx, mask, ev, false)
		return
	}

	// Step 2: chord presses added while an uncaptured outside click is fully
	// consumed are absorbed into the same consumed gesture (except context menu).
	if !capActive && prevConsumedOutside != 0 && prevVisibleButtons == 0 && !r.isContextMenuTrigger(ev) {
		r.recordConsumedOutsideDown(&r.pointers[capIdx], btnIdx, mask, ev, false)
		return
	}

	// Step 3: sample focus sequence before IME finish and dismiss callbacks so
	// programmatic Focus/Blur inside OnChange/OnDismiss suppresses default pointer focus below.
	seqBefore := r.win.focus.pendingSeq
	initialInPreserve := false
	if t := r.tree(); t != nil && len(t.overlays) > 0 {
		var target *RenderNode
		if capActive {
			target = t.arena.resolve(capTargetID)
		} else {
			target = hitTestTree(t, ev.Position)
		}
		initialInPreserve = nodeInPreserveFocus(target)
	}
	var pendingCommitSel deferredIMECommitSel
	defer r.flushDeferredIMECommitSel(&pendingCommitSel)
	var committedState *TextFieldState
	var committedRev uint64
	if comp := &r.win.ime.comp; comp.active {
		committedState = comp.statePtr
		pendingCommitSel = r.win.finishCompositionDeferSel(compEndByPolicy)
		if r.dispatchRevoked() {
			return
		}
		committedRev = committedState.textRev
	}
	consumedOutside, suppressTriggerClick := r.dismissOverlaysOnPointerDown(ev, capTargetID, epoch)
	if consumedOutside {
		if r.dismissDispatchAborted() {
			return
		}
		sessIdx := r.ensureSessionIdx(ev.PointerID, ev.Type)
		r.recordConsumedOutsideDown(&r.pointers[sessIdx], btnIdx, mask, ev, true)
		return
	}
	if r.dispatchRevoked() {
		return
	}

	// Step 4: materialize the pointer session only after dismiss survives liveness.
	sessIdx := r.ensureSessionIdx(ev.PointerID, ev.Type)
	sess := &r.pointers[sessIdx]
	ev.Primary = sess.primary
	prevVisibleButtons = visibleButtons(sess)

	sess.lastPos = ev.Position
	sess.hasLastPos = true

	// Step 6: captured down path clears any stale consumed mask for this button.
	if sess.capture.isActive() {
		sess.secondary.consumedOutsideButtons &^= mask
		r.handleCapturedDown(sessIdx, btnIdx, mask, prevVisibleButtons, ev)
		return
	}

	if ev.Button == PointerButtonPrimary && prevVisibleButtons == 0 && !r.isContextMenuTrigger(ev) &&
		r.tryHandlePresentedScrollbarDown(sess, btnIdx, mask, ev) {
		return
	}

	// Step 7: uncaptured down path.
	var chainBuf [nodeChainStackCap]NodeID
	chain, ok := r.prepareUnCapturedDownChain(ev, prevVisibleButtons, &chainBuf)
	if !ok || r.dispatchRevoked() {
		return
	}
	sessIdx = r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		return
	}
	sess = &r.pointers[sessIdx]
	sess.downButtons |= mask
	sess.secondary.consumedOutsideButtons &^= mask
	sess.secondary.clearSuppressed(mask)
	sess.secondary.clearPending(ev.Button)
	clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
	r.clearPressSlot(sess, btnIdx)
	if ev.Button == PointerButtonPrimary {
		if sess.drag.state != dragIdle {
			r.abortExistingDrag(sess)
		}
		if r.isEditableDragPointer(ev.PointerID, ev.Type) {
			r.stopEditableDrag()
		}
		r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, ev.Button)
	}
	rawClicks := ev.Clicks
	clickTarget := r.findClickTarget(chain)
	var ro readOnlyDownProbe
	if ev.Primary && ev.Button == PointerButtonPrimary && prevVisibleButtons == 0 && !r.isContextMenuTrigger(ev) {
		ro = r.probeReadOnlySelectionDown(chain)
	}
	clickKey := clickTarget
	if ro.won {
		clickKey = ro.clickKey
	}
	ev.Clicks = r.resolveDownClicks(ev, clickKey)
	ev.Buttons = visibleButtons(sess)
	if ev.Pressure == 0 && ev.Buttons != 0 {
		ev.Pressure = 0.5
	}
	r.activePhase = PointerDown
	r.activeButton = ev.Button
	handled := r.dispatchChainPointer(chain, ev, btnIdx)
	if handled || r.dispatchRevoked() {
		r.clearEditableClickRecord()
		return
	}
	sessIdx = r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 || r.pointers[sessIdx].capture.isActive() {
		return
	}
	isPrimaryROCandidate := ev.Primary && ev.Button == PointerButtonPrimary &&
		prevVisibleButtons == 0 && !r.isContextMenuTrigger(ev) && !suppressTriggerClick
	var editTarget *RenderNode
	if isPrimaryROCandidate {
		editTarget = r.findEditablePointerTarget(chain)
	}
	finalInPreserve := false
	if t := r.tree(); t != nil && len(t.overlays) > 0 {
		var target *RenderNode
		if len(chain) > 0 {
			target = t.arena.resolve(chain[len(chain)-1])
		}
		if target == nil {
			target = hitTestTree(t, ev.Position)
		}
		finalInPreserve = nodeInPreserveFocus(target)
	}
	preserveFocusDown := initialInPreserve || finalInPreserve
	if !(isPrimaryROCandidate && editTarget != nil && pendingCommitSel.matchesTarget(editTarget)) {
		r.flushDeferredIMECommitSel(&pendingCommitSel)
		if r.dispatchRevoked() {
			return
		}
	}
	if preserveFocusDown && editTarget != nil {
		r.clearEditableClickRecord()
		return
	}
	if !preserveFocusDown &&
		!(isPrimaryROCandidate && r.win.textSel.drag.active && r.willEnterReadOnlySelectionCapture(ev, ro, clickTarget, editTarget)) {
		r.applyDefaultPointerFocus(ev, prevVisibleButtons, seqBefore, chain)
	}
	if r.isContextMenuTrigger(ev) && len(chain) > 0 {
		r.clearEditableClickRecord()
		if r.contextMenuPolicy == contextMenuOnDown {
			if r.handleContextMenuOnDown(chain, ev, btnIdx, mask) {
				return
			}
			sessIdx = r.findSessionIdx(ev.PointerID, ev.Type)
			if sessIdx < 0 || r.pointers[sessIdx].capture.isActive() || r.dispatchRevoked() {
				return
			}
		} else {
			r.pointers[sessIdx].secondary.setPending(ev.Button, chain[len(chain)-1], ev.Position)
		}
	}
	if isPrimaryROCandidate {
		if editTarget != nil {
			r.win.clearTextSelection()
			state := editTarget.editableCold().state
			committedNow := state == committedState && state.textRev == committedRev
			r.beginEditablePointerGestureWithOldSel(editTarget, ev, rawClicks, &pendingCommitSel, committedNow)
			return
		}
		if r.willEnterReadOnlySelectionCapture(ev, ro, clickTarget, editTarget) {
			r.clearEditableClickRecord()
			r.beginReadOnlySelectionCapture(&r.pointers[sessIdx], btnIdx, ev, ro, seqBefore, preserveFocusDown)
			return
		}
		if ro.won {
			r.clearEditableClickRecord()
			sess = &r.pointers[sessIdx]
			sess.pendingReadOnlyLink = pendingReadOnlyLink{
				active:        true,
				owningBtn:     ev.Button,
				scopeID:       ro.scopeID,
				linkID:        ro.linkID,
				startPos:      ev.Position,
				clicks:        ev.Clicks,
				preserveFocus: preserveFocusDown,
			}
			sess.presses[btnIdx].active = true
			sess.presses[btnIdx].targetID = ro.linkID
			sess.presses[btnIdx].clickKey = ro.linkID
			sess.presses[btnIdx].startPos = ev.Position
			sess.presses[btnIdx].clicks = ev.Clicks
			sess.presses[btnIdx].clickEligible = true
			r.syncInteractionFlags(ro.linkID)
			return
		}
		if ro.blankHit && !clickTarget.Valid() && !r.win.textSel.drag.active {
			r.clearEditableClickRecord()
			r.win.clearTextSelection()
		}
	}
	r.clearEditableClickRecord()
	sess = &r.pointers[sessIdx]
	if clickTarget.Valid() {
		sess.presses[btnIdx].active = true
		sess.presses[btnIdx].targetID = clickTarget
		sess.presses[btnIdx].clickKey = clickKey
		sess.presses[btnIdx].startPos = ev.Position
		sess.presses[btnIdx].clicks = ev.Clicks
		sess.presses[btnIdx].clickEligible = ev.Button == PointerButtonPrimary && !suppressTriggerClick
		r.syncInteractionFlags(clickTarget)
	}
	if ev.Button == PointerButtonPrimary && !suppressTriggerClick {
		r.armInnermostDragSource(sess, chain, ev)
	}
}

func (r *inputRouter) willEnterReadOnlySelectionCapture(
	ev PointerEvent,
	ro readOnlyDownProbe,
	clickTarget NodeID,
	editTarget *RenderNode,
) bool {
	if editTarget != nil {
		return false
	}
	if ro.won {
		return !ro.isLink || ev.Clicks >= 2 || ev.Modifiers.Shift()
	}
	return ro.blankHit && !clickTarget.Valid() &&
		ev.Modifiers.Shift() && r.win.textSel.active && r.win.textSel.scopeID == ro.scopeID
}

func (r *inputRouter) canApplyDefaultPointerFocus(ev PointerEvent, prevButtons PointerButtons, seqBefore uint64) bool {
	if r == nil || r.win == nil || r.win.focus.pendingSeq != seqBefore {
		return false
	}
	return ev.Primary && ev.Button == PointerButtonPrimary && prevButtons == 0 && !r.isContextMenuTrigger(ev)
}

func (r *inputRouter) findFocusableTarget(chain []NodeID) NodeID {
	t := r.tree()
	if t == nil {
		return 0
	}
	// chain is ordered root-to-leaf; scan from innermost hit node outward.
	for _, id := range slices.Backward(chain) {
		if target := resolveFocusTarget(t, t.arena.resolve(id), nil); target != nil {
			return target.id
		}
	}
	return 0
}

// findDisabledHitDelegate resolves the focus target for a press that landed on a
// disabled node (so the dispatch chain is empty) inside a container whose
// focusDelegate points at an enabled descendant.
func (r *inputRouter) findDisabledHitDelegate(pt Point) NodeID {
	t := r.tree()
	if t == nil {
		return 0
	}
	hit := hitTestTree(t, pt)
	if hit == nil || hit.flags&flagDisabled == 0 {
		return 0
	}
	for cur := hit.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		// Never skip over an intermediate focusable ancestor (clicking a disabled
		// child inside a focusable container must keep Blur semantics), and never
		// let a focusable host with a dead delegate self-focus here.
		if canReceiveFocus(t, cur) {
			return 0
		}
		if nodeFocusDelegate(cur) == nil {
			continue
		}
		if target := resolveFocusTarget(t, cur, nil); target != nil {
			return target.id
		}
	}
	return 0
}

func (r *inputRouter) applyDefaultPointerFocus(ev PointerEvent, prevButtons PointerButtons, seqBefore uint64, chain []NodeID) {
	if !r.canApplyDefaultPointerFocus(ev, prevButtons, seqBefore) {
		return
	}
	f := &r.win.focus
	target := r.findFocusableTarget(chain)
	if !target.Valid() && len(chain) == 0 {
		target = r.findDisabledHitDelegate(ev.Position)
	}
	if target.Valid() {
		if f.nodeID == target && !f.focusVisible && f.pending.kind == focusIntentNone {
			return
		}
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: target, visible: false})
		return
	}
	if f.nodeID == 0 && !f.focusVisible && f.pending.kind == focusIntentNone {
		return
	}
	r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentBlur, source: focusSourcePointer})
}

func (r *inputRouter) handleCapturedDown(sessIdx, btnIdx int, mask, prevVisibleButtons PointerButtons, ev PointerEvent) {
	sess := &r.pointers[sessIdx]
	isReadOnly := sess.capture.isReadOnlySelection()
	capTarget := sess.capture.targetID
	sess.downButtons |= mask
	sess.secondary.clearPending(ev.Button)
	clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
	r.clearPressSlot(sess, btnIdx)
	r.clearEditableClickRecord()
	if isReadOnly {
		if ev.Button == sess.capture.owningBtn {
			sess.secondary.clearSuppressed(mask)
			return
		}
		if prevVisibleButtons&mask == 0 {
			// Secondary/chorded presses absorbed under read-only capture never deliver
			// PointerDown to underlying nodes, so suppress their matching Move/Up even
			// if the primary capture ends first.
			sess.secondary.suppressCanceledGesture(mask)
		}
		return
	}
	sess.secondary.clearSuppressed(mask)
	if ev.Button == PointerButtonPrimary {
		if sess.drag.state != dragIdle {
			r.abortExistingDrag(sess)
		}
		if r.isEditableDragPointer(ev.PointerID, ev.Type) {
			r.stopEditableDrag()
		}
		r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, ev.Button)
	}
	ev.Clicks = r.resolveDownClicks(ev, 0)
	ev.Buttons = visibleButtons(sess)
	if ev.Pressure == 0 && ev.Buttons != 0 {
		ev.Pressure = 0.5
	}
	r.activePhase = PointerDown
	r.activeButton = ev.Button
	if t := r.tree(); t != nil {
		n := t.arena.resolve(capTarget)
		if nodeEligibleForPointer(t, n) && nodeHasPointerHandler(n) {
			r.recordDownNotified(ev.PointerID, ev.Type, btnIdx, capTarget)
		}
	}
	r.dispatchSinglePointer(capTarget, ev)
}

func (r *inputRouter) prepareUnCapturedDownChain(ev PointerEvent, prevButtons PointerButtons, buf *[nodeChainStackCap]NodeID) ([]NodeID, bool) {
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		return nil, false
	}
	hoverEv := ev
	if prevButtons != 0 && hoverEv.Pressure == 0 {
		hoverEv.Pressure = 0.5
	}
	if ev.Type == PointerTouch {
		if len(r.pointers[sessIdx].implicitChain) == 0 {
			hit := r.hitTestEnabled(ev.Position)
			if !r.enterTouchImplicitChain(hoverEv, prevButtons, hit) {
				return nil, false
			}
		}
		sessIdx = r.findSessionIdx(ev.PointerID, ev.Type)
		if sessIdx < 0 {
			return nil, false
		}
		return r.copyNodeChain(r.pointers[sessIdx].implicitChain, buf), true
	}
	if ev.Type == PointerPen && prevButtons != 0 && len(r.pointers[sessIdx].implicitChain) > 0 {
		return r.copyNodeChain(r.pointers[sessIdx].implicitChain, buf), true
	}
	rawHit := hitTestTree(r.tree(), ev.Position)
	r.syncScrollbarHoverFromRawHit(ev.PointerID, ev.Type, ev.Position, rawHit)
	hit := enabledHitOrNil(rawHit)
	if !r.syncHoverChain(ev.PointerID, ev.Type, ev.Primary, prevButtons, hoverEv, hit) {
		return nil, false
	}
	if ev.Type == PointerPen {
		sessIdx = r.findSessionIdx(ev.PointerID, ev.Type)
		if sessIdx < 0 {
			return nil, false
		}
		r.pointers[sessIdx].implicitChain = append(r.pointers[sessIdx].implicitChain[:0], r.hoverChain...)
	}
	return r.copyNodeChain(r.hoverChain, buf), true
}

func (r *inputRouter) enterTouchImplicitChain(ev PointerEvent, buttons PointerButtons, hit *RenderNode) bool {
	var chainBuf [nodeChainStackCap]NodeID
	chain := r.fillNodeChain(chainBuf[:0], hit)
	enterCommitted := false
	defer func() {
		if !enterCommitted {
			r.abortPendingTouchEnter(ev.PointerID, ev.Type, ev.Position, buttons)
		}
	}()
	for _, id := range chain {
		if r.dispatchRevoked() {
			return false
		}
		sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
		if sessIdx < 0 {
			return false
		}
		t := r.tree()
		n := t.arena.resolve(id)
		if !nodeEligibleForPointer(t, n) {
			continue
		}
		r.pointers[sessIdx].implicitChain = append(r.pointers[sessIdx].implicitChain, id)
		r.activePhase = PointerEnter
		r.activeButton = PointerButtonNone
		enterEv := PointerEvent{
			Phase:       PointerEnter,
			Type:        ev.Type,
			Primary:     r.pointers[sessIdx].primary,
			Button:      PointerButtonNone,
			Buttons:     buttons,
			Eraser:      ev.Eraser,
			Modifiers:   ev.Modifiers,
			PointerID:   ev.PointerID,
			Position:    ev.Position,
			Pressure:    ev.Pressure,
			TiltX:       ev.TiltX,
			TiltY:       ev.TiltY,
			Twist:       ev.Twist,
			ContactSize: ev.ContactSize,
		}
		r.dispatchSinglePointer(id, enterEv)
		if r.dispatchRevoked() {
			return false
		}
	}
	enterCommitted = true
	return true
}

func (r *inputRouter) abortPendingTouchEnter(id PointerID, typ PointerType, pos Point, buttons PointerButtons) {
	sessIdx := r.findSessionIdx(id, typ)
	if sessIdx < 0 || r.pointers[sessIdx].downButtons != 0 {
		return
	}
	removed := r.removeSessionAt(sessIdx)
	r.enqueueTouchLeaves(removed, pos, buttons)
}

func (r *inputRouter) handleConsumedOutsideUp(sessIdx, btnIdx int, mask PointerButtons, ev PointerEvent) {
	sess := &r.pointers[sessIdx]
	sess.secondary.consumedOutsideButtons &^= mask
	sess.secondary.clearSuppressed(mask)
	r.clearPressSlot(sess, btnIdx)
	sess.downButtons &^= mask
	clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
	ev.Buttons = visibleButtons(sess)
	if ev.Pressure == 0 && ev.Buttons != 0 {
		ev.Pressure = 0.5
	}
	if sess.capture.isActive() && (ev.Button == sess.capture.owningBtn || sess.downButtons == 0) {
		capInfo, _ := r.clearSessionCapture(sess, captureClearConsumedOutsideUp)
		r.win.markCursorDirty()
		if capInfo.isExplicit() {
			r.syncInteractionFlags(capInfo.targetID)
			if capInfo.onLost != nil {
				r.enqueueLostObligation(lostObligation{
					targetID: capInfo.targetID,
					onLost:   capInfo.onLost,
					frozenCx: r.freezeFallbackCx(capInfo.targetID),
					livePref: true,
				})
			}
		}
	}
	if ev.Type == PointerTouch && sess.downButtons == 0 {
		removed := r.removeSessionAt(sessIdx)
		if len(removed.implicitChain) > 0 {
			r.enqueueTouchLeaves(removed, ev.Position, 0)
		}
		return
	}
	if !sess.capture.isActive() {
		r.afterNonTouchUp(ev)
	}
}

func (r *inputRouter) handleUp(ev PointerEvent) {
	r.updateCursorVisualUp(ev)
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		return
	}
	mask, _ := ev.Button.Mask()
	sess := &r.pointers[sessIdx]
	if sess.downButtons&mask == 0 {
		return
	}
	r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, ev.Button)
	if ev.Button == PointerButtonPrimary && r.isEditableDragPointer(ev.PointerID, ev.Type) {
		r.stopEditableDrag()
	}
	sess.lastPos = ev.Position
	sess.hasLastPos = true
	ev.Primary = sess.primary
	btnIdx, _ := buttonIndex(ev.Button)
	var endedDragTarget scrollbarTarget
	if r.win.scroll.drag.matchesPointer(ev.PointerID, ev.Type) && ev.Button == r.win.scroll.drag.owningButton {
		endedDragTarget = r.win.scroll.drag.target
		r.win.scroll.drag = scrollbarDragState{}
	}
	defer r.finishEndedScrollbarDrag(r.tree(), endedDragTarget)
	if sess.secondary.consumedOutsideButtons.Has(ev.Button) {
		r.handleConsumedOutsideUp(sessIdx, btnIdx, mask, ev)
		return
	}
	if sess.secondary.suppressedUpButtons.Has(ev.Button) {
		sess.secondary.clearSuppressed(mask)
		r.clearPressSlot(sess, btnIdx)
		sess.downButtons &^= mask
		clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
		ev.Buttons = visibleButtons(sess)
		if ev.Pressure == 0 && ev.Buttons != 0 {
			ev.Pressure = 0.5
		}
		if ev.Type == PointerTouch && sess.downButtons == 0 {
			removed := r.removeSessionAt(sessIdx)
			if len(removed.implicitChain) > 0 {
				r.enqueueTouchLeaves(removed, ev.Position, 0)
			}
			return
		}
		if !sess.capture.isActive() {
			r.afterNonTouchUp(ev)
		}
		return
	}
	if sess.capture.isActive() {
		r.handleCapturedUp(sessIdx, btnIdx, mask, ev)
		return
	}
	drag := r.takeUpDrag(sess, ev.Button)
	sec, hadPending := sess.secondary.takePending(ev.Button)
	press := sess.presses[btnIdx]
	sess.presses[btnIdx] = buttonPress{}
	sess.downButtons &^= mask
	clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
	ev.Buttons = visibleButtons(sess)
	if ev.Pressure == 0 && ev.Buttons != 0 {
		ev.Pressure = 0.5
	}
	if press.active && press.targetID.Valid() {
		r.syncInteractionFlags(press.targetID)
	}
	var chainBuf [nodeChainStackCap]NodeID
	var chain []NodeID
	if ev.Type == PointerTouch || (ev.Type == PointerPen && len(sess.implicitChain) > 0) {
		chain = r.copyNodeChain(sess.implicitChain, &chainBuf)
	} else {
		chain = r.fillNodeChain(chainBuf[:0], r.hitTestEnabled(ev.Position))
	}
	var touchLeaves []leaveObligation
	if ev.Type == PointerTouch && sess.downButtons == 0 {
		removed := r.removeSessionAt(sessIdx)
		touchLeaves, _ = r.collectLeaves(nil, nil, removed.id, removed.typ, removed.primary, 0, ev.Position, removed.implicitChain)
	}
	mark := r.postEventsLen()
	defer r.flushUpPostEvents(mark, &drag, nil, touchLeaves)
	r.activePhase = PointerUp
	r.activeButton = ev.Button
	handled := r.dispatchChainPointer(chain, ev, -1)
	r.tryDeliverDragEnd(&drag, ev)
	if hadPending && !handled && !r.dispatchRevoked() && distSq(sec.startPos, ev.Position) < r.win.dragThresholdSq() {
		if r.dispatchPendingContextMenuOnUp(sec, ev) {
			press.clickEligible = false
		}
	}
	if !handled && !r.dispatchRevoked() && press.clickEligible && press.targetID.Valid() {
		r.dispatchClickAndDoubleClick(press, ev)
	}
	r.afterNonTouchUp(ev)
}

func (r *inputRouter) dispatchPendingContextMenuOnUp(sec contextMenuPending, ev PointerEvent) bool {
	t := r.tree()
	if t == nil {
		return false
	}
	upHit := r.hitTestEnabled(ev.Position)
	anchorNode := t.arena.resolve(sec.anchorID)
	if upHit == nil || !nodeEligibleForPointer(t, anchorNode) {
		return false
	}
	var upBuf [nodeChainStackCap]NodeID
	upChain := r.fillNodeChain(upBuf[:0], upHit)
	return r.dispatchContextMenu(upChain, sec.anchorID, anchorNode, ContextMenuPointer, ev.Modifiers, ev.Position)
}

func (r *inputRouter) handleCapturedUp(sessIdx, btnIdx int, mask PointerButtons, ev PointerEvent) {
	sess := &r.pointers[sessIdx]
	capInfo := sess.capture
	if capInfo.isReadOnlySelection() {
		r.clearPressSlot(sess, btnIdx)
		sess.downButtons &^= mask
		if ev.Button != capInfo.owningBtn && sess.downButtons != 0 {
			return
		}
		if r.win.textSel.drag.ownedBy(sess.id, sess.typ, capInfo.gen) {
			d := r.win.textSel.drag
			if !d.stale {
				if d.crossedThreshold || d.unit != roSelectChar {
					r.win.updateReadOnlySelectionDragAt(ev.Position)
				}
				if !d.crossedThreshold && d.clickKey.Valid() {
					r.lastClick = clickRecord{
						pointerID:   ev.PointerID,
						pointerType: ev.Type,
						targetID:    d.clickKey,
						pos:         d.startPos,
						at:          r.eventNow(),
						count:       d.clicks,
					}
				}
			}
		}
		r.clearSessionCapture(sess, captureClearUp)
		r.win.markCursorDirty()
		var touchLeaves []leaveObligation
		if ev.Type == PointerTouch && sess.downButtons == 0 {
			removed := r.removeSessionAt(sessIdx)
			touchLeaves, _ = r.collectLeaves(nil, nil, removed.id, removed.typ, removed.primary, 0, ev.Position, removed.implicitChain)
		}
		for i := range touchLeaves {
			r.enqueueLeaveObligation(touchLeaves[i])
		}
		r.afterNonTouchUp(ev)
		return
	}
	drag := r.takeUpDrag(sess, ev.Button)
	r.clearPressSlot(sess, btnIdx)
	sess.downButtons &^= mask
	ev.Buttons = visibleButtons(sess)
	if ev.Pressure == 0 && ev.Buttons != 0 {
		ev.Pressure = 0.5
	}
	if ev.Button != capInfo.owningBtn && sess.downButtons != 0 {
		mark := r.postEventsLen()
		defer r.flushUpPostEvents(mark, &drag, nil, nil)
		r.activePhase = PointerUp
		r.activeButton = ev.Button
		r.dispatchSinglePointer(capInfo.targetID, ev)
		r.tryDeliverDragEnd(&drag, ev)
		return
	}
	r.clearSessionCapture(sess, captureClearUp)
	r.win.markCursorDirty()
	r.syncInteractionFlags(capInfo.targetID)
	var lostOb *lostObligation
	if capInfo.onLost != nil {
		ob := lostObligation{
			targetID: capInfo.targetID,
			onLost:   capInfo.onLost,
			frozenCx: r.freezeFallbackCx(capInfo.targetID),
			livePref: true,
		}
		lostOb = &ob
	}
	var touchLeaves []leaveObligation
	if ev.Type == PointerTouch && sess.downButtons == 0 {
		removed := r.removeSessionAt(sessIdx)
		touchLeaves, _ = r.collectLeaves(nil, nil, removed.id, removed.typ, removed.primary, 0, ev.Position, removed.implicitChain)
	}
	// Defer-insert DragCancel -> onLost -> touchLeaves at mark so panics or
	// reentrant Frame()/hide() calls inside OnPointer(Up) keep exact ordering.
	mark := r.postEventsLen()
	defer r.flushUpPostEvents(mark, &drag, lostOb, touchLeaves)
	r.activePhase = PointerUp
	r.activeButton = ev.Button
	r.dispatchSinglePointer(capInfo.targetID, ev)
	r.tryDeliverDragEnd(&drag, ev)
	r.afterNonTouchUp(ev)
}

func (r *inputRouter) afterNonTouchUp(ev PointerEvent) {
	if ev.Type == PointerTouch || r.dispatchRevoked() {
		return
	}
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if ev.Type == PointerPen && sessIdx >= 0 && visibleButtons(&r.pointers[sessIdx]) == 0 {
		r.pointers[sessIdx].implicitChain = nil
	}
	if sessIdx >= 0 && r.pointers[sessIdx].downButtons != 0 && visibleButtons(&r.pointers[sessIdx]) == 0 {
		return
	}
	if ev.Type == PointerMouse || (ev.Type == PointerPen && (sessIdx < 0 || r.pointers[sessIdx].downButtons == 0)) {
		var buttons PointerButtons
		if sessIdx >= 0 {
			buttons = visibleButtons(&r.pointers[sessIdx])
		}
		rawHit := hitTestTree(r.tree(), ev.Position)
		r.syncScrollbarHoverFromRawHit(ev.PointerID, ev.Type, ev.Position, rawHit)
		hit := enabledHitOrNil(rawHit)
		r.syncHoverChain(ev.PointerID, ev.Type, ev.Primary, buttons, ev, hit)
	}
}

func (r *inputRouter) dispatchClickAndDoubleClick(press buttonPress, ev PointerEvent) {
	t := r.tree()
	if t == nil {
		return
	}
	upHit := r.hitTestEnabled(ev.Position)
	targetNode := t.arena.resolve(press.targetID)
	if upHit == nil || !nodeEligibleForPointer(t, targetNode) || nodeActivationBlocked(targetNode) || !isSameLayerDescendantOrSelf(upHit, targetNode) {
		return
	}
	recTarget := press.clickKey
	if !recTarget.Valid() {
		recTarget = press.targetID
	}
	r.lastClick = clickRecord{
		pointerID:   ev.PointerID,
		pointerType: ev.Type,
		targetID:    recTarget,
		pos:         ev.Position,
		at:          r.eventNow(),
		count:       press.clicks,
	}
	r.activateNode(t, targetNode)
	if press.clicks != 2 || r.dispatchRevoked() {
		return
	}
	targetNode = t.arena.resolve(press.targetID)
	if !nodeEligibleForPointer(t, targetNode) || nodeActivationBlocked(targetNode) || targetNode.cold == nil || targetNode.cold.interact == nil || targetNode.cold.interact.onDoubleClick == nil {
		return
	}
	fn := targetNode.cold.interact.onDoubleClick
	cx, depth := r.pushEventCx(t, targetNode, r.eventNow())
	defer r.popEventCx(depth)
	fn(cx)
}

func (r *inputRouter) handleCancel(ev PointerEvent) {
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if ev.Button == PointerButtonNone {
		r.handleFullCancel(sessIdx, ev)
		return
	}
	r.handleSingleButtonCancel(sessIdx, ev)
}

func (r *inputRouter) handleFullCancel(sessIdx int, ev PointerEvent) {
	r.updateCursorVisualFullCancel(ev)
	r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, PointerButtonNone)
	var cancels []cancelObligation
	var dragCancels []dragCancelObligation
	var losts []lostObligation
	var leaves []leaveObligation
	var seenCancel map[retireKey]struct{}
	var seenLeave map[retireKey]struct{}
	var flagTargets [nodeChainStackCap]NodeID
	flags := flagTargets[:0]
	hadCursorOwner := false

	if sessIdx >= 0 {
		sp := &r.pointers[sessIdx]
		cancels, _ = r.collectSessionCancels(cancels, seenCancel, sp, PointerButtonNone, 0, ev.Position, true)
		if sp.drag.state == dragActive {
			hadCursorOwner = true
			flags = appendUniqueID(flags, sp.drag.targetID)
			dragCancels = append(dragCancels, r.makeDragCancelObligation(sp.id, sp.typ, sp.drag, ev.Modifiers))
		}
		if sp.capture.isActive() {
			hadCursorOwner = true
			capInfo, _ := r.clearSessionCapture(sp, captureClearFullCancel)
			if capInfo.isExplicit() {
				flags = appendUniqueID(flags, capInfo.targetID)
				if capInfo.onLost != nil {
					losts = append(losts, lostObligation{
						targetID: capInfo.targetID,
						onLost:   capInfo.onLost,
						frozenCx: r.freezeFallbackCx(capInfo.targetID),
						livePref: true,
					})
				}
			}
		}
		clearSessionPendingReadOnlyLinkForButton(sp, PointerButtonNone)
		for b := range sp.presses {
			flags = appendUniqueID(flags, sp.presses[b].targetID)
		}
		switch sp.typ {
		case PointerTouch:
			leaves, seenLeave = r.collectLeaves(leaves, seenLeave, sp.id, sp.typ, sp.primary, 0, ev.Position, sp.implicitChain)
			r.removeSessionAt(sessIdx)
		case PointerPen:
			r.removeSessionAt(sessIdx)
		case PointerMouse:
			sp.downButtons = 0
			clear(sp.presses[:])
			sp.drag = pointerDrag{}
			sp.secondary = secondaryPress{}
		default:
		}
	}
	if hadCursorOwner {
		r.win.markCursorDirty()
	}
	r.lastClick = clickRecord{}
	r.clearEditableClickRecord()
	if r.isEditableDragPointer(ev.PointerID, ev.Type) {
		r.stopEditableDrag()
	}
	if ev.Type != PointerTouch && r.isHoverOwner(ev.PointerID, ev.Type) {
		var hBuf [nodeChainStackCap]NodeID
		oldHover := r.copyNodeChain(r.hoverChain, &hBuf)
		r.hoverChain = r.hoverChain[:0]
		r.resetHoverOwner()
		for _, id := range slices.Backward(oldHover) {
			r.clearHoverFlag(id)
		}
		leaves, _ = r.collectLeaves(leaves, seenLeave, ev.PointerID, ev.Type, ev.Primary, 0, ev.Position, oldHover)
	}
	if r.win.scroll.drag.matchesPointer(ev.PointerID, ev.Type) {
		r.cancelActiveScrollbarDrag(r.tree())
	}
	if r.win.scroll.hover.matchesPointer(ev.PointerID, ev.Type) {
		r.clearScrollbarHover(r.tree(), true)
	}
	for _, id := range flags {
		r.syncInteractionFlags(id)
	}
	r.enqueueRetireObligations(cancels, dragCancels, losts, leaves)
}

func (r *inputRouter) handleSingleButtonCancel(sessIdx int, ev PointerEvent) {
	if sessIdx < 0 {
		return
	}
	mask, ok := ev.Button.Mask()
	if !ok {
		return
	}
	btnIdx, _ := buttonIndex(ev.Button)
	sess := &r.pointers[sessIdx]
	hasBtnDown := sess.downButtons&mask != 0
	hasPress := sess.presses[btnIdx].active || sess.presses[btnIdx].targetID.Valid() || len(sess.presses[btnIdx].downNotified) > 0
	hasCap := sess.capture.isActive() && sess.capture.owningBtn == ev.Button
	hasDrag := ev.Button == PointerButtonPrimary && sess.drag.state != dragIdle
	hasEditableDrag := ev.Button == PointerButtonPrimary && r.isEditableDragPointer(ev.PointerID, ev.Type)
	hasScrollbarDrag := r.win.scroll.drag.matchesPointer(ev.PointerID, ev.Type) && ev.Button == r.win.scroll.drag.owningButton
	hasSecondary := sess.secondary.hasForButton(ev.Button)
	hasPendingROLink := sess.pendingReadOnlyLink.active && sess.pendingReadOnlyLink.owningBtn == ev.Button
	if !hasBtnDown && !hasPress && !hasCap && !hasDrag && !hasEditableDrag && !hasScrollbarDrag && !hasSecondary && !hasPendingROLink {
		r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, ev.Button)
		return
	}
	r.clearExternalDragOutPendingForButton(ev.PointerID, ev.Type, ev.Button)
	r.lastClick = clickRecord{}
	r.clearEditableClickRecord()
	if hasEditableDrag {
		r.stopEditableDrag()
	}
	sess.downButtons &^= mask
	sess.secondary.clearSuppressed(mask)
	sess.secondary.consumedOutsideButtons &^= mask
	sess.secondary.clearPending(ev.Button)
	clearSessionPendingReadOnlyLinkForButton(sess, ev.Button)
	var endedDragTarget scrollbarTarget
	if hasScrollbarDrag {
		endedDragTarget = r.win.scroll.drag.target
		r.win.scroll.drag = scrollbarDragState{}
	}
	remainingButtons := visibleButtons(sess)
	var cancels []cancelObligation
	var dragCancels []dragCancelObligation
	var losts []lostObligation
	var leaves []leaveObligation
	var seenCancel map[retireKey]struct{}
	var flagTargets [nodeChainStackCap]NodeID
	flags := flagTargets[:0]

	if hasDrag {
		d := sess.drag
		sess.drag = pointerDrag{}
		if d.state == dragActive {
			r.win.markCursorDirty()
			flags = appendUniqueID(flags, d.targetID)
			dragCancels = append(dragCancels, r.makeDragCancelObligation(sess.id, sess.typ, d, ev.Modifiers))
		}
	}
	if hasCap {
		capInfo, _ := r.clearSessionCapture(sess, captureClearSingleButtonCancel)
		r.win.markCursorDirty()
		if capInfo.isExplicit() {
			flags = appendUniqueID(flags, capInfo.targetID)
			cancels, seenCancel = r.appendCancelIfNeeded(cancels, seenCancel, sess.id, sess.typ, sess.primary, ev.Button, remainingButtons, ev.Position, capInfo.targetID, true)
			if capInfo.onLost != nil {
				losts = append(losts, lostObligation{
					targetID: capInfo.targetID,
					onLost:   capInfo.onLost,
					frozenCx: r.freezeFallbackCx(capInfo.targetID),
					livePref: true,
				})
			}
		}
	}
	press := sess.presses[btnIdx]
	sess.presses[btnIdx] = buttonPress{}
	flags = appendUniqueID(flags, press.targetID)
	cancels, seenCancel = r.appendCancelIfNeeded(cancels, seenCancel, sess.id, sess.typ, sess.primary, ev.Button, remainingButtons, ev.Position, press.targetID, true)
	for _, id := range press.downNotified {
		cancels, seenCancel = r.appendCancelIfNeeded(cancels, seenCancel, sess.id, sess.typ, sess.primary, ev.Button, remainingButtons, ev.Position, id, true)
	}
	if sess.downButtons == 0 {
		switch sess.typ {
		case PointerPen:
			sess.implicitChain = nil
		case PointerTouch:
			removed := r.removeSessionAt(sessIdx)
			leaves, _ = r.collectLeaves(leaves, nil, removed.id, removed.typ, removed.primary, 0, ev.Position, removed.implicitChain)
		case PointerMouse:
		default:
		}
	}
	for _, id := range flags {
		r.syncInteractionFlags(id)
	}
	r.enqueueRetireObligations(cancels, dragCancels, losts, leaves)
	r.reevaluateScrollbarHoverAfterSuppressionExit(ev.PointerID, ev.Type)
	r.finishEndedScrollbarDrag(r.tree(), endedDragTarget)
}

func isPenSessionIdle(s *pointerSession) bool {
	if s.downButtons != 0 || s.capture.isActive() || len(s.implicitChain) != 0 ||
		s.drag.state != dragIdle || s.secondary.hasAnyPending() ||
		s.pendingReadOnlyLink.active ||
		s.secondary.suppressedUpButtons != PointerButtonsNone ||
		s.secondary.consumedOutsideButtons != PointerButtonsNone {
		return false
	}
	for b := range s.presses {
		p := &s.presses[b]
		if p.active || p.targetID.Valid() || len(p.downNotified) != 0 {
			return false
		}
	}
	return true
}

func (r *inputRouter) handleLeave(ev PointerEvent) {
	r.updateCursorVisualLeave(ev)
	r.lastClick = clickRecord{}
	r.clearEditableClickRecord()
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	var sess *pointerSession
	if sessIdx >= 0 {
		sess = &r.pointers[sessIdx]
	}
	hoverable := ev.Type == PointerMouse || (ev.Type == PointerPen && (sess == nil || (sess.downButtons == 0 && len(sess.implicitChain) == 0)))
	if !hoverable || (sess != nil && sess.capture.isActive()) {
		return
	}
	if r.win.scroll.hover.matchesPointer(ev.PointerID, ev.Type) {
		r.clearScrollbarHover(r.tree(), true)
	}
	if r.isHoverOwner(ev.PointerID, ev.Type) {
		var buttons PointerButtons
		if sess != nil {
			buttons = visibleButtons(sess)
		}
		if buttons != 0 && ev.Pressure == 0 {
			ev.Pressure = 0.5
		}
		r.syncHoverChain(ev.PointerID, ev.Type, ev.Primary, buttons, ev, nil)
	}
	if sessIdx = r.findSessionIdx(ev.PointerID, ev.Type); sessIdx >= 0 {
		s := &r.pointers[sessIdx]
		s.hasLastPos = false
		if ev.Type == PointerPen && isPenSessionIdle(s) && !r.isHoverOwner(ev.PointerID, ev.Type) {
			r.removeSessionAt(sessIdx)
		}
	}
}

func (r *inputRouter) syncHoverChain(id PointerID, typ PointerType, primary bool, buttons PointerButtons, ev PointerEvent, hit *RenderNode) bool {
	r.hoverScratch = r.fillNodeChain(r.hoverScratch, hit)
	sameOwner := len(r.hoverChain) == 0 || (r.hoverID == id && r.hoverType == typ)
	common := 0
	if sameOwner {
		limit := min(len(r.hoverChain), len(r.hoverScratch))
		for common < limit && r.hoverChain[common] == r.hoverScratch[common] {
			common++
		}
	}
	leaveCount := len(r.hoverChain) - common
	enterCount := len(r.hoverScratch) - common
	if leaveCount == 0 && enterCount == 0 {
		if len(r.hoverChain) == 0 {
			r.resetHoverOwner()
		}
		return true
	}
	var leaveBuf [nodeChainStackCap]NodeID
	var enterBuf [nodeChainStackCap]NodeID
	leaveNodes := r.copyNodeChain(r.hoverChain[common:], &leaveBuf)
	enterNodes := r.copyNodeChain(r.hoverScratch[common:], &enterBuf)
	oldID, oldType := r.hoverID, r.hoverType
	oldPrimary, oldButtons := r.hoverOwnerState(oldID, oldType, primary, buttons)
	oldPos := ev.Position
	if !sameOwner {
		oldPos = Point{}
		if idx := r.findSessionIdx(oldID, oldType); idx >= 0 && r.pointers[idx].hasLastPos {
			oldPos = r.pointers[idx].lastPos
		}
	}

	// Phase 1: truncate hoverChain, reset owner if emptied, and clear flags
	// before dispatching Leave so reentrant hide()/setActive(false)/Frame() or
	// panics never leave a stale owner or fake Leave on un-entered nodes.
	r.hoverChain = r.hoverChain[:common]
	if len(r.hoverChain) == 0 {
		r.resetHoverOwner()
	}
	for _, nid := range slices.Backward(leaveNodes) {
		r.clearHoverFlag(nid)
	}
	for _, nid := range slices.Backward(leaveNodes) {
		if r.dispatchRevoked() {
			return false
		}
		r.activePhase = PointerLeave
		r.activeButton = PointerButtonNone
		leaveEv := PointerEvent{
			Phase:     PointerLeave,
			Type:      oldType,
			Primary:   oldPrimary,
			Button:    PointerButtonNone,
			Buttons:   oldButtons,
			PointerID: oldID,
			Position:  oldPos,
		}
		if sameOwner {
			leaveEv.Eraser = ev.Eraser
			leaveEv.Modifiers = ev.Modifiers
			leaveEv.Pressure = ev.Pressure
			leaveEv.TiltX = ev.TiltX
			leaveEv.TiltY = ev.TiltY
			leaveEv.Twist = ev.Twist
			leaveEv.ContactSize = ev.ContactSize
		}
		r.dispatchSinglePointer(nid, leaveEv)
		if r.dispatchRevoked() {
			return false
		}
	}
	// Phase 2: append entered nodes one at a time and assign owner only on actual append.
	for _, nid := range enterNodes {
		if r.dispatchRevoked() {
			return false
		}
		t := r.tree()
		n := t.arena.resolve(nid)
		if !nodeEligibleForPointer(t, n) {
			continue
		}
		r.hoverChain = append(r.hoverChain, nid)
		r.hoverID = id
		r.hoverType = typ
		r.setHoverFlag(nid)
		r.activePhase = PointerEnter
		r.activeButton = PointerButtonNone
		enterEv := PointerEvent{
			Phase:       PointerEnter,
			Type:        typ,
			Primary:     primary,
			Button:      PointerButtonNone,
			Buttons:     buttons,
			Eraser:      ev.Eraser,
			Modifiers:   ev.Modifiers,
			PointerID:   id,
			Position:    ev.Position,
			Pressure:    ev.Pressure,
			TiltX:       ev.TiltX,
			TiltY:       ev.TiltY,
			Twist:       ev.Twist,
			ContactSize: ev.ContactSize,
		}
		r.dispatchSinglePointer(nid, enterEv)
		if r.dispatchRevoked() {
			return false
		}
	}
	return true
}

func (r *inputRouter) hoverOwnerState(id PointerID, typ PointerType, fallbackPrimary bool, fallbackButtons PointerButtons) (bool, PointerButtons) {
	if idx := r.findSessionIdx(id, typ); idx >= 0 {
		s := &r.pointers[idx]
		return s.primary, visibleButtons(s)
	}
	if len(r.hoverChain) == 0 {
		return fallbackPrimary, fallbackButtons
	}
	return typ == PointerMouse || typ == PointerPen, 0
}

func (r *inputRouter) recordDownNotified(id PointerID, typ PointerType, btnIdx int, targetID NodeID) {
	sessIdx := r.findSessionIdx(id, typ)
	if sessIdx < 0 || !targetID.Valid() {
		return
	}
	press := &r.pointers[sessIdx].presses[btnIdx]
	if !slices.Contains(press.downNotified, targetID) {
		press.downNotified = append(press.downNotified, targetID)
	}
}

func (r *inputRouter) clearPressSlot(sess *pointerSession, btnIdx int) {
	old := sess.presses[btnIdx]
	sess.presses[btnIdx] = buttonPress{}
	if old.active && old.targetID.Valid() {
		r.syncInteractionFlags(old.targetID)
	}
}

func (r *inputRouter) dispatchChainPointer(chain []NodeID, ev PointerEvent, downBtnIdx int) bool {
	t := r.tree()
	if t == nil {
		return false
	}
	for _, id := range slices.Backward(chain) {
		if r.dispatchRevoked() {
			return false
		}
		n := t.arena.resolve(id)
		if !nodeEligibleForPointer(t, n) || !nodeHasPointerHandler(n) {
			continue
		}
		if downBtnIdx >= 0 {
			r.recordDownNotified(ev.PointerID, ev.Type, downBtnIdx, n.id)
		}
		if r.invokeNodePointer(t, n, ev) {
			return true
		}
	}
	return false
}

func (r *inputRouter) dispatchSinglePointer(id NodeID, ev PointerEvent) {
	t := r.tree()
	if t == nil || !id.Valid() {
		return
	}
	n := t.arena.resolve(id)
	if !nodeEligibleForPointer(t, n) || !nodeHasPointerHandler(n) {
		return
	}
	r.invokeNodePointer(t, n, ev)
}

func (r *inputRouter) invokeNodePointer(t *treeStore, n *RenderNode, ev PointerEvent) bool {
	ic := n.cold.interact
	bounds, valid := nodeLiveBounds(t, n)
	ev.Target = n.id
	if valid {
		ev.TargetSize = Size{Width: bounds.Width, Height: bounds.Height}
		if local, ok := windowToNodeLocal(t, n, ev.Position); ok {
			ev.LocalPosition = local
		} else {
			ev.LocalPosition = Point{}
		}
	} else {
		ev.TargetSize = Size{}
		ev.LocalPosition = Point{}
	}
	cx, depth := r.pushEventCx(t, n, r.eventNow())
	defer r.popEventCx(depth)
	return invokePointerHandlers(cx, ev, ic.onPointer, ic.wrapPointers)
}

func invokePointerHandlers(cx *Cx, ev PointerEvent, onPointer PointerHandler, wraps []PointerHandler) bool {
	if onPointer != nil && onPointer(cx, ev) {
		return true
	}
	for _, fn := range slices.Backward(wraps) {
		if fn != nil && fn(cx, ev) {
			return true
		}
	}
	return false
}

func (r *inputRouter) markDispatchAborted() {
	if r.dispatchDepth <= 0 {
		return
	}
	r.activeAborted = true
	for idx := range r.dispatchFrameStack {
		r.dispatchFrameStack[idx].aborted = true
	}
}

func (r *inputRouter) retireAll(delivery retirementDelivery) {
	r.markDispatchAborted()
	if r.flush.phase != flushIdle {
		r.flush.aborted = true
	}
	r.discardPendingInputsOnExit()
	t := r.tree()
	var cancels []cancelObligation
	var dragCancels []dragCancelObligation
	var losts []lostObligation
	var leaves []leaveObligation
	var seenCancel map[retireKey]struct{}
	var seenLeave map[retireKey]struct{}
	var flagTargets [nodeChainStackCap]NodeID
	flags := flagTargets[:0]

	if delivery == deliveryNotify {
		for i := range r.pointers {
			s := &r.pointers[i]
			pos := Point{}
			if s.hasLastPos {
				pos = s.lastPos
			}
			cancels, seenCancel = r.collectSessionCancels(cancels, seenCancel, s, PointerButtonNone, 0, pos, true)
			if s.drag.state == dragActive {
				flags = appendUniqueID(flags, s.drag.targetID)
				dragCancels = append(dragCancels, r.makeDragCancelObligation(s.id, s.typ, s.drag, s.drag.lastMods))
			}
			if s.capture.isExplicit() {
				flags = appendUniqueID(flags, s.capture.targetID)
				if s.capture.onLost != nil {
					losts = append(losts, lostObligation{
						targetID: s.capture.targetID,
						onLost:   s.capture.onLost,
						frozenCx: r.freezeFallbackCx(s.capture.targetID),
						livePref: true,
					})
				}
			}
			for b := range s.presses {
				flags = appendUniqueID(flags, s.presses[b].targetID)
			}
			if s.typ == PointerTouch && len(s.implicitChain) > 0 {
				leaves, seenLeave = r.collectLeaves(leaves, seenLeave, s.id, s.typ, s.primary, 0, pos, s.implicitChain)
			}
		}
		if len(r.hoverChain) > 0 {
			pos := Point{}
			if idx := r.findSessionIdx(r.hoverID, r.hoverType); idx >= 0 && r.pointers[idx].hasLastPos {
				pos = r.pointers[idx].lastPos
			}
			primary := r.hoverType == PointerMouse || r.hoverType == PointerPen
			leaves, _ = r.collectLeaves(leaves, seenLeave, r.hoverID, r.hoverType, primary, 0, pos, r.hoverChain)
		}
	} else {
		for i := range r.pointers {
			s := &r.pointers[i]
			if s.capture.isExplicit() {
				flags = appendUniqueID(flags, s.capture.targetID)
			}
			if s.drag.state == dragActive {
				flags = appendUniqueID(flags, s.drag.targetID)
			}
			for b := range s.presses {
				flags = appendUniqueID(flags, s.presses[b].targetID)
			}
		}
	}
	for i := range r.pointers {
		s := &r.pointers[i]
		r.clearSessionCapture(s, captureClearRetireAll)
		clearSessionPendingReadOnlyLinkForButton(s, PointerButtonNone)
	}

	var hBuf [nodeChainStackCap]NodeID
	oldHover := r.copyNodeChain(r.hoverChain, &hBuf)
	r.hoverChain = r.hoverChain[:0]
	r.resetHoverOwner()
	clear(r.hoverScratch)
	r.hoverScratch = r.hoverScratch[:0]
	clear(r.pointers)
	r.pointers = r.pointers[:0]
	r.primaryTouchActive = false
	r.lastClick = clickRecord{}
	r.resetEditableInteraction()
	r.escapeConsumedByOverlay = false
	r.extOutPending = externalDragOutPending{}
	r.resetCursorVisual()
	if delivery == deliverySilent {
		r.clearPreFrameSnapshots()
	}

	needWake := false
	if r.retireScrollbarStateSilently(t) && !r.win.hidden {
		needWake = true
	}
	if t != nil {
		for _, id := range oldHover {
			if r.clearHoverFlag(id) {
				needWake = true
			}
		}
		for _, id := range flags {
			if r.syncInteractionFlags(id) {
				needWake = true
			}
		}
	}
	if delivery == deliveryNotify {
		r.enqueueRetireObligations(cancels, dragCancels, losts, leaves)
		r.wakeIfNeeded(needWake)
	}
}

func (r *inputRouter) retireOnCommit(_ *RenderNode) {
	r.commitGen++
	defer r.clearPreFrameSnapshots()
	t := r.tree()
	r.retireEditableOnCommit(t)
	if r.lastClick.targetID.Valid() {
		if t == nil {
			r.lastClick = clickRecord{}
		} else {
			n := t.arena.resolve(r.lastClick.targetID)
			if !r.hasMultiClickTarget(t, n) {
				r.lastClick = clickRecord{}
			}
		}
	}
	r.retireScrollbarTargets(t)
	if !r.hasAnyActiveTarget() {
		return
	}
	now := r.eventNow()
	var flagTargets [nodeChainStackCap]NodeID
	var hoverCleared [nodeChainStackCap]NodeID
	batch := retireBatch{
		flags:        flagTargets[:0],
		clearedHover: hoverCleared[:0],
	}

	for i := range r.pointers {
		s := &r.pointers[i]
		pos := Point{}
		if s.hasLastPos {
			pos = s.lastPos
		}
		// Never clear sess.downButtons on commit retirement because physical buttons remain held.
		batch = r.retireSessionCapture(batch, s, t, now, pos)
		batch = r.retireSessionDrag(batch, s, t, now)
		r.retireSessionSecondary(s, t)
		if s.pendingReadOnlyLink.active {
			if t == nil ||
				!isValidSelectionScopeRoot(t, t.arena.resolve(s.pendingReadOnlyLink.scopeID)) ||
				!nodeEligibleForPointer(t, t.arena.resolve(s.pendingReadOnlyLink.linkID)) {
				s.pendingReadOnlyLink = pendingReadOnlyLink{}
			}
		}
		batch = r.retireSessionPresses(batch, s, t, now, pos)
		if len(s.implicitChain) == 0 {
			continue
		}
		if s.typ == PointerTouch {
			batch = r.retireChainSlice(batch, &s.implicitChain, t, now, s.id, s.typ, s.primary, 0, pos, false)
		} else {
			compactEligibleChain(&s.implicitChain, t)
		}
	}

	if len(r.hoverChain) > 0 {
		pos := Point{}
		if idx := r.findSessionIdx(r.hoverID, r.hoverType); idx >= 0 && r.pointers[idx].hasLastPos {
			pos = r.pointers[idx].lastPos
		}
		primary := r.hoverType == PointerMouse || r.hoverType == PointerPen
		batch = r.retireChainSlice(batch, &r.hoverChain, t, now, r.hoverID, r.hoverType, primary, 0, pos, true)
		if len(r.hoverChain) == 0 {
			r.resetHoverOwner()
		}
	}

	needWake := r.retireExternalDragOnCommit(t, now)
	batch = r.retireExternalDragOutOnCommit(batch, t)
	for _, id := range batch.clearedHover {
		if r.clearHoverFlag(id) {
			needWake = true
		}
	}
	for _, id := range batch.flags {
		if r.syncInteractionFlags(id) {
			needWake = true
		}
	}
	r.enqueueRetireObligations(batch.cancels, batch.dragCancels, batch.losts, batch.leaves)
	r.wakeIfNeeded(needWake)
}

func compactEligibleChain(chainPtr *[]NodeID, t *treeStore) {
	chain := *chainPtr
	kept := chain[:0]
	for _, nid := range chain {
		if nodeEligibleForPointer(t, t.arena.resolve(nid)) {
			kept = append(kept, nid)
		}
	}
	clear(chain[len(kept):])
	*chainPtr = kept
}

func (r *inputRouter) retireSessionCapture(batch retireBatch, s *pointerSession, t *treeStore, now time.Time, pos Point) retireBatch {
	if !s.capture.isActive() {
		return batch
	}
	if s.capture.isReadOnlySelection() {
		scope := t.arena.resolve(s.capture.targetID)
		alive := isValidSelectionScopeRoot(t, scope) &&
			r.win != nil &&
			r.win.textSel.drag.ownedBy(s.id, s.typ, s.capture.gen) &&
			!r.win.textSel.drag.stale
		if alive {
			return batch
		}
		r.clearSessionCapture(s, captureClearRetireCommit)
		if r.win != nil {
			r.win.markCursorDirty()
		}
		return batch
	}
	n := t.arena.resolve(s.capture.targetID)
	preSnap, hadSnap := r.lookupPreFrameSnapshot(s.capture.targetID)
	droppedHandler := hadSnap && preSnap.hasPointerHandler() && !nodeHasPointerHandler(n)
	if nodeEligibleForPointer(t, n) && !droppedHandler {
		return batch
	}
	capInfo, _ := r.clearSessionCapture(s, captureClearRetireCommit)
	r.win.markCursorDirty()
	batch.flags = appendUniqueID(batch.flags, capInfo.targetID)
	snap := r.resolveFrozenForRetire(t, capInfo.targetID, now)
	if snap.hasPointerHandler() {
		batch.cancels, batch.seenCancel = r.appendFrozenCancel(batch.cancels, batch.seenCancel, s.id, s.typ, s.primary, PointerButtonNone, 0, pos, snap, false)
	}
	if capInfo.onLost != nil {
		batch.losts = append(batch.losts, lostObligation{
			targetID: capInfo.targetID,
			onLost:   capInfo.onLost,
			frozenCx: snap.offlineCx,
			livePref: false,
		})
	}
	return batch
}

func (r *inputRouter) retireSessionPresses(batch retireBatch, s *pointerSession, t *treeStore, now time.Time, pos Point) retireBatch {
	for b := range s.presses {
		p := &s.presses[b]
		if p.targetID.Valid() {
			n := t.arena.resolve(p.targetID)
			if !nodeClickPressStillActive(t, n) {
				batch.flags = appendUniqueID(batch.flags, p.targetID)
				p.active = false
				p.targetID = 0
				p.clickEligible = false
			}
		}
		kept := p.downNotified[:0]
		for _, id := range p.downNotified {
			n := t.arena.resolve(id)
			if nodeEligibleForPointer(t, n) && nodeHasPointerHandler(n) {
				kept = append(kept, id)
				continue
			}
			snap := r.resolveFrozenForRetire(t, id, now)
			if snap.hasPointerHandler() {
				batch.cancels, batch.seenCancel = r.appendFrozenCancel(batch.cancels, batch.seenCancel, s.id, s.typ, s.primary, PointerButtonNone, 0, pos, snap, false)
			}
		}
		clear(p.downNotified[len(kept):])
		p.downNotified = kept
	}
	return batch
}

func (r *inputRouter) retireChainSlice(
	batch retireBatch,
	chainPtr *[]NodeID,
	t *treeStore,
	now time.Time,
	id PointerID,
	typ PointerType,
	primary bool,
	buttons PointerButtons,
	pos Point,
	trackHover bool,
) retireBatch {
	chain := *chainPtr
	// Collect Leave obligations inner-to-outer before compacting the chain.
	for _, nid := range slices.Backward(chain) {
		n := t.arena.resolve(nid)
		if !nodeEligibleForPointer(t, n) {
			if trackHover {
				batch.clearedHover = appendUniqueID(batch.clearedHover, nid)
			}
			snap := r.resolveFrozenForRetire(t, nid, now)
			if snap.hasPointerHandler() {
				batch.leaves, batch.seenLeave = appendUniqueLeave(batch.leaves, batch.seenLeave, leaveObligation{
					pointerID: id, typ: typ, primary: primary, buttons: buttons, pos: pos,
					targetID: nid, frozen: snap, livePref: false,
				})
			}
			continue
		}
		if !nodeHasPointerHandler(n) {
			// Live eligible node dropped OnPointer: keep hoverChain/flagHasHover
			// intact, but deliver one offline Leave to the previous handler.
			if snap, ok := r.lookupPreFrameSnapshot(nid); ok && snap.hasPointerHandler() {
				batch.leaves, batch.seenLeave = appendUniqueLeave(batch.leaves, batch.seenLeave, leaveObligation{
					pointerID: id, typ: typ, primary: primary, buttons: buttons, pos: pos,
					targetID: nid, frozen: snap, livePref: false,
				})
			}
		}
	}
	compactEligibleChain(chainPtr, t)
	return batch
}

func (r *inputRouter) freezeFallbackCx(id NodeID) *Cx {
	t := r.tree()
	now := r.eventNow()
	if t != nil {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			bounds, valid := nodeLiveBounds(t, n)
			return freezeOfflineNodeCx(t, n, now, bounds, valid)
		}
	}
	if snap, ok := r.lookupPreFrameSnapshot(id); ok && snap.offlineCx != nil {
		return snap.offlineCx
	}
	return &Cx{app: treeApp(t), win: treeWin(t), tree: t, now: now, offline: &offlineNodeCtx{targetID: id}}
}

func (r *inputRouter) buildLiveFrozenNode(id NodeID) (frozenInteractNode, bool) {
	t := r.tree()
	if t == nil || !id.Valid() {
		return frozenInteractNode{}, false
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 || !nodeHasPointerHandler(n) {
		return frozenInteractNode{}, false
	}
	return buildFrozenInteractNode(t, n, r.eventNow(), false), true
}

func (r *inputRouter) collectSessionCancels(
	cancels []cancelObligation,
	seen map[retireKey]struct{},
	s *pointerSession,
	button PointerButton,
	buttons PointerButtons,
	pos Point,
	livePref bool,
) ([]cancelObligation, map[retireKey]struct{}) {
	if s.capture.isExplicit() {
		cancels, seen = r.appendCancelIfNeeded(cancels, seen, s.id, s.typ, s.primary, button, buttons, pos, s.capture.targetID, livePref)
	}
	for b := range s.presses {
		cancels, seen = r.appendCancelIfNeeded(cancels, seen, s.id, s.typ, s.primary, button, buttons, pos, s.presses[b].targetID, livePref)
		for _, id := range s.presses[b].downNotified {
			cancels, seen = r.appendCancelIfNeeded(cancels, seen, s.id, s.typ, s.primary, button, buttons, pos, id, livePref)
		}
	}
	return cancels, seen
}

func (r *inputRouter) appendCancelIfNeeded(
	cancels []cancelObligation,
	seen map[retireKey]struct{},
	id PointerID,
	typ PointerType,
	primary bool,
	button PointerButton,
	buttons PointerButtons,
	pos Point,
	targetID NodeID,
	livePref bool,
) ([]cancelObligation, map[retireKey]struct{}) {
	if !targetID.Valid() {
		return cancels, seen
	}
	frozen, ok := r.buildLiveFrozenNode(targetID)
	if !ok {
		return cancels, seen
	}
	return r.appendFrozenCancel(cancels, seen, id, typ, primary, button, buttons, pos, frozen, livePref)
}

func (r *inputRouter) appendFrozenCancel(
	cancels []cancelObligation,
	seen map[retireKey]struct{},
	id PointerID,
	typ PointerType,
	primary bool,
	button PointerButton,
	buttons PointerButtons,
	pos Point,
	frozen frozenInteractNode,
	livePref bool,
) ([]cancelObligation, map[retireKey]struct{}) {
	key := retireKey{pointerID: id, typ: typ, targetID: frozen.id}
	if seen == nil {
		seen = make(map[retireKey]struct{})
	}
	if _, dup := seen[key]; dup {
		return cancels, seen
	}
	seen[key] = struct{}{}
	return append(cancels, cancelObligation{
		pointerID: id,
		typ:       typ,
		primary:   primary,
		button:    button,
		buttons:   buttons,
		pos:       pos,
		targetID:  frozen.id,
		frozen:    frozen,
		livePref:  livePref,
	}), seen
}

func (r *inputRouter) collectLeaves(
	leaves []leaveObligation,
	seen map[retireKey]struct{},
	id PointerID,
	typ PointerType,
	primary bool,
	buttons PointerButtons,
	pos Point,
	chain []NodeID,
) ([]leaveObligation, map[retireKey]struct{}) {
	for _, nid := range slices.Backward(chain) {
		frozen, ok := r.buildLiveFrozenNode(nid)
		if !ok {
			continue
		}
		leaves, seen = appendUniqueLeave(leaves, seen, leaveObligation{
			pointerID: id,
			typ:       typ,
			primary:   primary,
			buttons:   buttons,
			pos:       pos,
			targetID:  nid,
			frozen:    frozen,
			livePref:  true,
		})
	}
	return leaves, seen
}

func appendUniqueLeave(leaves []leaveObligation, seen map[retireKey]struct{}, ob leaveObligation) ([]leaveObligation, map[retireKey]struct{}) {
	key := retireKey{pointerID: ob.pointerID, typ: ob.typ, targetID: ob.targetID}
	if seen == nil {
		seen = make(map[retireKey]struct{})
	}
	if _, dup := seen[key]; dup {
		return leaves, seen
	}
	seen[key] = struct{}{}
	return append(leaves, ob), seen
}

func (r *inputRouter) enqueueTouchLeaves(removed pointerSession, pos Point, buttons PointerButtons) {
	leaves, _ := r.collectLeaves(nil, nil, removed.id, removed.typ, removed.primary, buttons, pos, removed.implicitChain)
	for _, ob := range leaves {
		r.enqueueLeaveObligation(ob)
	}
}

func (r *inputRouter) enqueueRetireObligations(cancels []cancelObligation, dragCancels []dragCancelObligation, losts []lostObligation, leaves []leaveObligation) {
	for i := range cancels {
		r.enqueueCancelObligation(cancels[i])
	}
	for i := range dragCancels {
		r.enqueueDragCancelObligation(dragCancels[i])
	}
	for _, ob := range losts {
		r.enqueueLostObligation(ob)
	}
	for _, ob := range leaves {
		r.enqueueLeaveObligation(ob)
	}
}

func (r *inputRouter) buildCancelClosure(ob cancelObligation) func() {
	if r.win == nil || r.win.pipeline == nil {
		return nil
	}
	w := r.win
	return func() {
		if w.closed {
			return
		}
		ev := PointerEvent{
			Phase:     PointerCancel,
			Type:      ob.typ,
			Primary:   ob.primary,
			Button:    ob.button,
			Buttons:   ob.buttons,
			PointerID: ob.pointerID,
			Position:  ob.pos,
		}
		w.input.deliverDeferredPointer(ob.frozen, ev, ob.livePref)
	}
}

func (r *inputRouter) enqueueCancelObligation(ob cancelObligation) {
	if r.win == nil || r.win.pipeline == nil {
		return
	}
	r.win.pipeline.enqueuePostEvent(r.buildCancelClosure(ob))
}

func (r *inputRouter) buildLeaveClosure(ob leaveObligation) func() {
	if r.win == nil || r.win.pipeline == nil {
		return nil
	}
	w := r.win
	return func() {
		if w.closed {
			return
		}
		ev := PointerEvent{
			Phase:     PointerLeave,
			Type:      ob.typ,
			Primary:   ob.primary,
			Button:    PointerButtonNone,
			Buttons:   ob.buttons,
			PointerID: ob.pointerID,
			Position:  ob.pos,
		}
		w.input.deliverDeferredPointer(ob.frozen, ev, ob.livePref)
	}
}

func (r *inputRouter) enqueueLeaveObligation(ob leaveObligation) {
	if r.win == nil || r.win.pipeline == nil {
		return
	}
	r.win.pipeline.enqueuePostEvent(r.buildLeaveClosure(ob))
}

func (r *inputRouter) buildLostClosure(ob lostObligation) func() {
	if r.win == nil || r.win.pipeline == nil || ob.onLost == nil {
		return nil
	}
	w := r.win
	return func() {
		if w.closed {
			return
		}
		t := w.input.tree()
		if ob.livePref && t != nil {
			if n := t.arena.resolve(ob.targetID); nodeEligibleForPointer(t, n) {
				cx, depth := w.input.pushEventCx(t, n, w.input.eventNow())
				defer w.input.popEventCx(depth)
				ob.onLost(cx)
				return
			}
		}
		ob.onLost(ob.frozenCx)
	}
}

func (r *inputRouter) enqueueLostObligation(ob lostObligation) {
	if fn := r.buildLostClosure(ob); fn != nil {
		r.win.pipeline.enqueuePostEvent(fn)
	}
}

func (r *inputRouter) deliverDeferredPointer(frozen frozenInteractNode, ev PointerEvent, livePref bool) {
	t := r.tree()
	if livePref && t != nil {
		if n := t.arena.resolve(frozen.id); nodeEligibleForPointer(t, n) && nodeHasPointerHandler(n) {
			r.invokeNodePointer(t, n, ev)
			return
		}
	}
	if !frozen.hasPointerHandler() || frozen.offlineCx == nil {
		return
	}
	ev.Target = frozen.id
	if frozen.boundsValid {
		ev.TargetSize = Size{Width: frozen.bounds.Width, Height: frozen.bounds.Height}
		ev.LocalPosition = ev.Position.Sub(Point{X: frozen.bounds.X, Y: frozen.bounds.Y})
	} else {
		ev.TargetSize = Size{}
		ev.LocalPosition = Point{}
	}
	invokePointerHandlers(frozen.offlineCx, ev, frozen.onPointer, frozen.wrapPointers)
}

func (r *inputRouter) preInterruptPresentedScrollbarScroll(ev PointerEvent) {
	if r == nil || !r.win.canAcceptPointerOrWheelInput() {
		return
	}
	if len(r.win.scroll.commands) == 0 || r.win.scroll.drag.active() {
		return
	}
	if ev.Button != PointerButtonPrimary || r.isContextMenuTrigger(ev) {
		return
	}
	if capIdx := r.findSessionIdx(ev.PointerID, ev.Type); capIdx >= 0 {
		s := &r.pointers[capIdx]
		if s.capture.isActive() || s.secondary.consumedOutsideButtons != 0 || visibleButtons(s) != 0 {
			return
		}
	}
	t := r.tree()
	if t == nil || t.rootNode() == nil {
		return
	}
	if plan := r.planOutsideClickDismiss(t, ev, 0, 0); plan.consumedOutside {
		return
	}
	hit, _, _, ok := livePresentedScrollbarAxisAtPoint(t, ev.Position, hitTestTree(t, ev.Position))
	if !ok {
		return
	}
	r.win.interruptScrollForNode(t, hit.nodeID)
	r.win.scroll.preInterruptTarget = hit.nodeID
}

func (r *inputRouter) canWakeForScrollbar() bool {
	return r != nil && r.win != nil && !r.win.hidden && !r.win.closed
}

func (r *inputRouter) recordScrollbarHoldRelease(t *treeStore, target scrollbarTarget) {
	if r == nil || r.win == nil || r.win.closed || t == nil || !target.nodeID.Valid() {
		return
	}
	if r.win.scroll.hover.target == target {
		return
	}
	if r.win.scroll.drag.active() && r.win.scroll.drag.target == target {
		return
	}
	n := t.arena.resolve(target.nodeID)
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	sc := n.scrollCold()
	if sc == nil || !sc.scrollbar[target.axis].wasHeld {
		return
	}
	sc.scrollbarRelease[target.axis] = scrollbarReleasePending{
		at:            r.win.currentNow(),
		hasReleasedAt: true,
	}
	if !slices.Contains(r.win.scroll.pendingReleaseNodes, target.nodeID) {
		r.win.scroll.pendingReleaseNodes = append(r.win.scroll.pendingReleaseNodes, target.nodeID)
	}
}

func (r *inputRouter) clearScrollbarHover(t *treeStore, wake bool) bool {
	oldTarget := r.win.scroll.hover.target
	if !oldTarget.nodeID.Valid() {
		return false
	}
	r.win.scroll.hover = scrollbarHoverState{}
	r.recordScrollbarHoldRelease(t, oldTarget)
	if t != nil {
		if n := t.arena.resolve(oldTarget.nodeID); n != nil && n.flags&flagDead == 0 {
			t.markDirty(n, dirtyPaint)
		}
	}
	r.win.markCursorDirty()
	if wake && r.canWakeForScrollbar() {
		r.wakeIfNeeded(true)
	}
	return true
}

func (r *inputRouter) resyncEditableEdgeScrollAfterScrollbarDragEnd(nodeID NodeID) {
	if r.win != nil && r.win.canAcceptPointerOrWheelInput() && r.editable.drag.active && r.editable.drag.targetID == nodeID {
		r.rearmEditableEdgeScrollAfterDiscard(r.eventNow())
	}
}

func (r *inputRouter) cancelActiveScrollbarDrag(t *treeStore) {
	if !r.win.scroll.drag.active() {
		return
	}
	oldDrag := r.win.scroll.drag.target
	r.win.scroll.drag = scrollbarDragState{}
	r.recordScrollbarHoldRelease(t, oldDrag)
	r.resyncEditableEdgeScrollAfterScrollbarDragEnd(oldDrag.nodeID)
	if t != nil {
		if n := t.arena.resolve(oldDrag.nodeID); n != nil && n.flags&flagDead == 0 {
			t.markDirty(n, dirtyPaint)
		}
	}
	r.win.markCursorDirty()
	if r.canWakeForScrollbar() {
		r.wakeIfNeeded(true)
	}
}

func (r *inputRouter) finishEndedScrollbarDrag(t *treeStore, oldDrag scrollbarTarget) {
	if r == nil || r.win == nil || r.win.closed || !oldDrag.nodeID.Valid() {
		return
	}
	r.recordScrollbarHoldRelease(t, oldDrag)
	r.resyncEditableEdgeScrollAfterScrollbarDragEnd(oldDrag.nodeID)
	r.win.markCursorDirty()
	if r.win.scroll.hover.target == oldDrag {
		return
	}
	if t != nil {
		if n := t.arena.resolve(oldDrag.nodeID); n != nil && n.flags&flagDead == 0 {
			t.markDirty(n, dirtyPaint)
		}
	}
	if r.canWakeForScrollbar() {
		r.wakeIfNeeded(true)
	}
}

func (r *inputRouter) retireScrollbarStateSilently(t *treeStore) bool {
	if r == nil || r.win == nil {
		return false
	}
	changed := false
	if r.win.scroll.drag.active() {
		oldDrag := r.win.scroll.drag.target
		r.win.scroll.drag = scrollbarDragState{}
		r.recordScrollbarHoldRelease(t, oldDrag)
		if t != nil {
			if n := t.arena.resolve(oldDrag.nodeID); n != nil && n.flags&flagDead == 0 {
				t.markDirty(n, dirtyPaint)
			}
		}
		r.win.markCursorDirty()
		changed = true
	}
	if r.clearScrollbarHover(t, false) {
		changed = true
	}
	return changed
}

func (r *inputRouter) retireScrollbarTargets(t *treeStore) {
	if r == nil || r.win == nil || r.win.closed {
		return
	}
	needWake := false
	if r.win.scroll.drag.active() {
		oldDrag := r.win.scroll.drag.target
		if !scrollbarAxisLiveForInteraction(t, oldDrag.nodeID, oldDrag.axis) {
			r.win.scroll.drag = scrollbarDragState{}
			r.recordScrollbarHoldRelease(t, oldDrag)
			r.resyncEditableEdgeScrollAfterScrollbarDragEnd(oldDrag.nodeID)
			if t != nil {
				if n := t.arena.resolve(oldDrag.nodeID); n != nil && n.flags&flagDead == 0 {
					t.markDirty(n, dirtyPaint)
				}
			}
			r.win.markCursorDirty()
			if r.canWakeForScrollbar() {
				needWake = true
			}
		}
	}
	if r.win.scroll.hover.target.nodeID.Valid() {
		oldHover := r.win.scroll.hover.target
		if !scrollbarAxisLiveForInteraction(t, oldHover.nodeID, oldHover.axis) {
			if r.clearScrollbarHover(t, false) && r.canWakeForScrollbar() {
				needWake = true
			}
		}
	}
	if needWake && r.canWakeForScrollbar() {
		r.wakeIfNeeded(true)
	}
}

func (r *inputRouter) syncScrollbarHoverFromRawHit(id PointerID, typ PointerType, pos Point, rawHit *RenderNode) {
	if r == nil || r.win == nil || r.win.closed || r.win.scroll.drag.active() {
		return
	}
	t := r.tree()
	newTarget, ok := resolveScrollbarHoverTarget(t, rawHit, pos)
	if !ok {
		if r.win.scroll.hover.matchesPointer(id, typ) {
			r.clearScrollbarHover(t, true)
		}
		return
	}
	oldTarget := r.win.scroll.hover.target
	if oldTarget == newTarget && r.win.scroll.hover.matchesPointer(id, typ) {
		return
	}
	r.win.scroll.hover = scrollbarHoverState{target: newTarget, pointerID: id, pointerType: typ}
	if oldTarget.nodeID.Valid() && oldTarget != newTarget {
		r.recordScrollbarHoldRelease(t, oldTarget)
		if n := t.arena.resolve(oldTarget.nodeID); n != nil && n.flags&flagDead == 0 {
			t.markDirty(n, dirtyPaint)
		}
	}
	if n := t.arena.resolve(newTarget.nodeID); n != nil && n.flags&flagDead == 0 {
		t.markDirty(n, dirtyPaint)
	}
	r.win.markCursorDirty()
	if r.canWakeForScrollbar() {
		r.wakeIfNeeded(true)
	}
}

func (r *inputRouter) commitDirectScrollOffset(t *treeStore, n *RenderNode, sc *scrollCold, next Point) {
	if next == sc.offset {
		return
	}
	sc.offset = next
	clearVirtualScrollPinnedTarget(n)
	t.markScrollOffsetDirty(n)
	r.win.pipeline.markScrollPrevDirty(n)
	r.win.scroll.offsetsDirty = true
	r.win.wakeIfNeedsNextFrame()
}

func (r *inputRouter) reevaluateScrollbarHoverAfterSuppressionExit(id PointerID, typ PointerType) {
	if typ == PointerTouch || r == nil || !r.win.canAcceptPointerOrWheelInput() {
		return
	}
	if r.win.scroll.drag.active() {
		return
	}
	sessIdx := r.findSessionIdx(id, typ)
	if sessIdx < 0 {
		return
	}
	sess := &r.pointers[sessIdx]
	if !sess.hasLastPos || sess.capture.isActive() || isFullyConsumedOutside(sess) {
		return
	}
	if typ == PointerPen && len(sess.implicitChain) > 0 {
		return
	}
	t := r.tree()
	if t == nil {
		return
	}
	rawHit := hitTestTree(t, sess.lastPos)
	r.syncScrollbarHoverFromRawHit(id, typ, sess.lastPos, rawHit)
}

func liveScrollbarAxisGeom(t *treeStore, id NodeID, axis scrollbarAxis, active bool) (*RenderNode, scrollbarAxisGeom, bool) {
	if t == nil || !id.Valid() {
		return nil, scrollbarAxisGeom{}, false
	}
	n := t.arena.resolve(id)
	if n == nil || !nodeEligibleForPointer(t, n) || effectiveNodeOpacity(n) <= 0 {
		return nil, scrollbarAxisGeom{}, false
	}
	if n.flags&flagScrollable == 0 || n.scrollCold() == nil {
		return nil, scrollbarAxisGeom{}, false
	}
	rs, _ := n.effectiveResolvedStyle()
	var activeAxes [2]bool
	activeAxes[axis] = active
	geom := computeScrollbarGeometry(t, n, rs, normalizeScale(t.presentedScale), activeAxes)[axis]
	if !geom.ok || geom.trackSpan <= 0 {
		return nil, scrollbarAxisGeom{}, false
	}
	return n, geom, true
}

func scrollbarAxisLiveForInteraction(t *treeStore, id NodeID, axis scrollbarAxis) bool {
	_, _, ok := liveScrollbarAxisGeom(t, id, axis, false)
	return ok
}

func livePresentedScrollbarAxisAtPoint(
	t *treeStore,
	pt Point,
	rawHit *RenderNode,
) (scrollbarTarget, *RenderNode, scrollbarAxisGeom, bool) {
	return resolveLiveScrollbarTarget(t, rawHit, pt, true)
}

func (r *inputRouter) tryHandlePresentedScrollbarDown(sess *pointerSession, btnIdx int, mask PointerButtons, ev PointerEvent) bool {
	if r.win.scroll.drag.active() {
		return false
	}
	t := r.tree()
	target, n, geom, ok := livePresentedScrollbarAxisAtPoint(t, ev.Position, hitTestTree(t, ev.Position))
	if !ok {
		return false
	}
	hitPt := ev.Position
	if geom.localLogical {
		var okMap bool
		hitPt, okMap = windowToNodeHitPoint(t, n, ev.Position)
		if !okMap {
			return false
		}
	}
	sc := n.scrollCold()
	inThumb := pointInScrollbarThumbBand(target.axis, geom.winHitRect, geom.winThumbRect, hitPt)
	if inThumb {
		startLocal, okStart := windowToNodeHitPoint(t, n, ev.Position)
		if !okStart {
			return false
		}
		ptrAxis, startOff := startLocal.Y, sc.offset.Y
		if target.axis == scrollbarHorizontal {
			ptrAxis, startOff = startLocal.X, sc.offset.X
		}
		r.win.scroll.drag = scrollbarDragState{
			mode:             scrollbarDragThumb,
			target:           target,
			pointerID:        ev.PointerID,
			pointerType:      ev.Type,
			owningButton:     ev.Button,
			startPointerAxis: ptrAxis,
			startOffset:      startOff,
		}
	} else {
		r.win.scroll.drag = scrollbarDragState{
			mode:         scrollbarDragTrackPage,
			target:       target,
			pointerID:    ev.PointerID,
			pointerType:  ev.Type,
			owningButton: ev.Button,
		}
		next := sc.offset
		if target.axis == scrollbarHorizontal {
			pageStep := max(float32(1), sc.viewport.Width*keyScrollPageRatio)
			if hitPt.X < geom.winThumbRect.X {
				next.X = clampScrollAxis(sc.offset.X-pageStep, sc.min.X, sc.max.X)
			} else {
				next.X = clampScrollAxis(sc.offset.X+pageStep, sc.min.X, sc.max.X)
			}
		} else {
			pageStep := max(float32(1), sc.viewport.Height*keyScrollPageRatio)
			if hitPt.Y < geom.winThumbRect.Y {
				next.Y = clampScrollAxis(sc.offset.Y-pageStep, sc.min.Y, sc.max.Y)
			} else {
				next.Y = clampScrollAxis(sc.offset.Y+pageStep, sc.min.Y, sc.max.Y)
			}
		}
		r.commitDirectScrollOffset(t, n, sc, next)
	}
	r.recordConsumedOutsideDown(sess, btnIdx, mask, ev, true)
	r.win.interruptScrollForNode(t, target.nodeID)
	r.clearScrollbarHover(t, false)
	t.markDirty(n, dirtyPaint)
	r.win.markCursorDirty()
	if r.canWakeForScrollbar() {
		r.wakeIfNeeded(true)
	}
	return true
}

func (r *inputRouter) handleScrollbarDragMove(ev PointerEvent) {
	drag := r.win.scroll.drag
	if drag.mode == scrollbarDragTrackPage {
		return
	}
	t := r.tree()
	n, geom, ok := liveScrollbarAxisGeom(t, drag.target.nodeID, drag.target.axis, true)
	if !ok {
		r.cancelActiveScrollbarDrag(t)
		return
	}
	curLocal, ok := windowToNodeHitPoint(t, n, ev.Position)
	if !ok {
		r.cancelActiveScrollbarDrag(t)
		return
	}
	sc := n.scrollCold()
	next := sc.offset
	if drag.target.axis == scrollbarHorizontal {
		deltaPx := curLocal.X - drag.startPointerAxis
		nextX := float64(drag.startOffset) + float64(deltaPx)*(float64(sc.max.X)-float64(sc.min.X))/float64(geom.trackSpan)
		next.X = clampScrollAxis64(nextX, sc.min.X, sc.max.X)
	} else {
		deltaPx := curLocal.Y - drag.startPointerAxis
		nextY := float64(drag.startOffset) + float64(deltaPx)*(float64(sc.max.Y)-float64(sc.min.Y))/float64(geom.trackSpan)
		next.Y = clampScrollAxis64(nextY, sc.min.Y, sc.max.Y)
	}
	r.commitDirectScrollOffset(t, n, sc, next)
}

func clampScrollAxis64(v float64, lo, hi float32) float32 {
	if math.IsNaN(v) {
		return lo
	}
	if v < float64(lo) {
		return lo
	}
	if v > float64(hi) {
		return hi
	}
	return clampScrollAxis(float32(v), lo, hi)
}
