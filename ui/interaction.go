package ui

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type pointerID uint64

const primaryPointerID pointerID = 1

type pointerDeviceKind uint8

const (
	pointerDeviceMouse pointerDeviceKind = iota
)

// buttonMask tracks physically held mouse buttons using a bitmask so
// button state checks are decoupled from platform enum numeric values.
type buttonMask uint8

const (
	buttonLeftMask buttonMask = 1 << iota
	buttonRightMask
	buttonMiddleMask
)

func buttonBit(b platform.PointerButton) buttonMask {
	switch b {
	case platform.PointerButtonPrimary:
		return buttonLeftMask
	case platform.PointerButtonSecondary:
		return buttonRightMask
	case platform.PointerButtonMiddle:
		return buttonMiddleMask
	default:
		return 0
	}
}

func firstButtonInMask(m buttonMask) platform.PointerButton {
	switch {
	case m&buttonLeftMask != 0:
		return platform.PointerButtonPrimary
	case m&buttonRightMask != 0:
		return platform.PointerButtonSecondary
	case m&buttonMiddleMask != 0:
		return platform.PointerButtonMiddle
	default:
		return platform.PointerButtonNone
	}
}

func (m buttonMask) has(b platform.PointerButton) bool { return m&buttonBit(b) != 0 }
func (m *buttonMask) set(b platform.PointerButton)     { *m |= buttonBit(b) }
func (m *buttonMask) clear(b platform.PointerButton)   { *m &^= buttonBit(b) }

type gestureToken uint64

type controlDragKind uint8

const (
	controlDragNone controlDragKind = iota
	controlDragSlider
	controlDragSplit
	controlDragRangeSlider
)

func sliderDragKind(n *node) controlDragKind {
	switch {
	case n == nil:
	case n.slider != nil:
		if n.role == RoleSeparator {
			return controlDragSplit
		}
		if n.slider.singleSlider {
			return controlDragSlider
		}
	case n.role == RoleGroup && n.onDrag != nil:
		for _, c := range n.children {
			if c.slider != nil && c.slider.rangeThumb {
				return controlDragRangeSlider
			}
		}
	}
	return controlDragNone
}

type gestureUnlockKind uint8

const (
	unlockNone gestureUnlockKind = iota
	unlockSplit
	unlockTable
	unlockSlider
	unlockRangeSlider
)

// gestureUnlock binds an active pointer gesture to the private control session
// lock it owns so teardown and same-ID replacements can cleanly retire that
// exact session without affecting rebuilt controls or adding element backpointers.
type gestureUnlock struct {
	kind   gestureUnlockKind
	split  *splitState
	table  *tableState
	slider *sliderDragState
}

type gestureState struct {
	token         gestureToken
	id            string
	dragStarted   bool
	dragStart     Point
	suppressPress bool
	linkPressID   string
	linkPressAt   Point
	unlock        gestureUnlock
}

type pointerSlot struct {
	active      bool
	id          pointerID
	kind        pointerDeviceKind
	downButtons buttonMask
	gesture     gestureState
}

type scrollbarDragState struct {
	token      gestureToken
	id         string
	grab       float32
	horizontal bool
}

type hoverOwnership struct {
	chain        []string
	scratch      []string
	scratchOwned bool
}

// hostSession tracks composited host hover, active forwarded capture, scroll
// latching, and flush-abort retained release matching bound to a *hostState.
type hostSession struct {
	hoverID      string
	hoverSt      *hostState
	captureID    string
	captureSt    *hostState
	captureBtn   platform.PointerButton
	buttons      buttonMask
	retainedID   string
	retainedSt   *hostState
	retainedBtn  platform.PointerButton
	retainedMask buttonMask
	scrollLatch  [2]string
}

// discreteInputCtx carries the stack-scoped trigger context while a discrete
// input event is flushing pending logical state.
type discreteInputCtx struct {
	active     bool
	inFlush    bool
	hasTrigger bool
	triggerBtn platform.PointerButton
}

// normalUpState holds the pre-unlocked control snapshot for a normal PointerUp
// while its final coordinate sampling and End callbacks execute.
type normalUpState struct {
	active      bool
	token       gestureToken
	id          string
	split       splitAdjustment
	hasSplit    bool
	table       tableResize
	hasTable    bool
	slider      *sliderDragState
	sliderThumb uint8
}

type frozenDragKind uint8

const (
	frozenDragNone frozenDragKind = iota
	frozenDragNode
	frozenDragSplit
	frozenDragSlider
	frozenDragRangeSlider
	frozenDragTable
)

// frozenDragEnd preserves the original control recipient and final values from
// Stage 1 internal retirement so deferred cancellation delivery never reads or
// recalculates newly committed frames or components.
type frozenDragEnd struct {
	kind         frozenDragKind
	id           string
	owner        View
	dir          LayoutDirection
	th           *Theme
	cancelState  *elemState
	onDrag       func(*Cx, DragEvent)
	drag         DragEvent
	splitPanes   [2]*PaneElement
	splitLast    [2]splitSample
	sliderValues [2]float32
	onSliderEnd  func(*Cx, float32)
	onRangeEnd   func(*Cx, float32, float32)
}

// frozenDragLeave preserves the original drop-over target's callback, owner,
// theme context, and old-frame geometry across Stage 1 retirement so deferred
// delivery neither reads a rebuilt frame nor retains *frame / *node.
type frozenDragLeave struct {
	id            string
	owner         View
	dir           LayoutDirection
	th            *Theme
	external      bool
	onDragOver    func(*Cx, DropEvent)
	dropEvent     DropEvent
	onExtDragOver func(*Cx, ExternalDropEvent) DropOperation
	extDropEvent  ExternalDropEvent
}

type hostReleasePlan struct {
	id      string
	st      *hostState
	buttons buttonMask
	x       float32
	y       float32
}

type frozenPointerLeave struct {
	id      string
	owner   View
	dir     LayoutDirection
	th      *Theme
	onLeave func(*Cx)
}

// teardownPlan returns all post-retirement scheduling, host notifications, and
// frozen cancellation deliveries prepared during pure-memory Stage 1 unlock.
type teardownPlan struct {
	pressPaintID      string
	needDirty         bool
	hoverInvalidated  bool
	hasDragEnd        bool
	dragEnd           frozenDragEnd
	dragLeave         *frozenDragLeave
	hostRelease       hostReleasePlan
	hostLeaveID       string
	hostLeaveSt       *hostState
	hostCompositionID string
	hostCompositionSt *hostState
	clearTextInput    bool
	hoverLeft         []string
	frozenHoverLeaves []frozenPointerLeave
}

type retireReason uint8

const (
	retireHide retireReason = iota
	retireDeactivate
	retireModalBlock
	retireTrayFreeze
	retireClose
	retireCommitInvalidation
	retireCaptureLost
	retireTitleBarTakeover
	retireCompletionReplace
)

type interruptScopeKind uint8

const (
	interruptScopeWindow interruptScopeKind = iota
	interruptScopeButton
	interruptScopeGesture
	interruptScopeHost
	interruptScopeTarget
)

type interruptDelivery uint8

const (
	interruptDeliver interruptDelivery = iota
	interruptSilent
	interruptRetainPhysicalRelease
)

// interruptRequest captures the orthogonal reason, target scope, and delivery
// policy of an ownership teardown request.
type interruptRequest struct {
	reason   retireReason
	scope    interruptScopeKind
	delivery interruptDelivery
	button   platform.PointerButton
	token    gestureToken
	hostID   string
	targetID string
}

// interactionLedger owns per-window pointer, capture, gesture unlock, drag,
// text-click, scroll-drag, hover, and composited host session state.
type interactionLedger struct {
	nextToken     gestureToken
	primary       pointerSlot
	normalUp      normalUpState
	pointerPos    Point
	pointerIn     bool
	pointerMods   Modifiers
	middlePress   string
	hover         hoverOwnership
	scroll        scrollbarDragState
	dnd           *dndState
	wheelLatch    [2]string
	wheelScrolled bool
	areaDrag      areaSelectionDrag
	selectUnit    selectUnit
	textClick     pendingTextClick
	textClickGen  uint64
	host          hostSession
	inputCtx      discreteInputCtx
}

func (l *interactionLedger) ensurePrimarySlot() *pointerSlot {
	if !l.primary.active {
		l.primary.active = true
		l.primary.id = primaryPointerID
		l.primary.kind = pointerDeviceMouse
	}
	return &l.primary
}

func (l *interactionLedger) captureID() string {
	return l.primary.gesture.id
}

func (l *interactionLedger) isCapturedID(id string) bool {
	return id != "" && l.primary.gesture.id == id
}

func (l *interactionLedger) activeTokenFor(id string) gestureToken {
	if id == "" || l.primary.gesture.id != id {
		return 0
	}
	return l.primary.gesture.token
}

func (l *interactionLedger) matchesSelectUnit(id string) bool {
	u := l.selectUnit
	if id == "" || u.id != id {
		return false
	}
	return u.token == 0 || u.token == l.activeTokenFor(id)
}

func (l *interactionLedger) normalUpSplit(id string) (splitAdjustment, bool) {
	if !l.normalUp.active || l.normalUp.id != id || !l.normalUp.hasSplit {
		return splitAdjustment{}, false
	}
	return l.normalUp.split, true
}

func (l *interactionLedger) normalUpTable(handleID string) (tableResize, bool) {
	if !l.normalUp.active || l.normalUp.id != handleID || !l.normalUp.hasTable {
		return tableResize{}, false
	}
	return l.normalUp.table, true
}

func (l *interactionLedger) normalUpSlider(id string) (*sliderDragState, uint8, gestureToken, bool) {
	if !l.normalUp.active || l.normalUp.id != id || l.normalUp.slider == nil {
		return nil, rangeThumbNone, 0, false
	}
	return l.normalUp.slider, l.normalUp.sliderThumb, l.normalUp.token, true
}

func (w *windowRuntime) canContinueGesture(tok gestureToken) bool {
	if w == nil || tok == 0 || w.inputRevoked() {
		return false
	}
	if w.interact.inputCtx.hasTrigger && w.buttonCanceled(w.interact.inputCtx.triggerBtn) {
		return false
	}
	if w.interact.primary.gesture.token == tok {
		return true
	}
	return w.interact.normalUp.active &&
		w.interact.normalUp.token == tok &&
		w.interact.primary.gesture.token == 0
}

func canContinueControlGesture(w *windowRuntime, tok gestureToken) bool {
	if tok != 0 {
		return w.canContinueGesture(tok)
	}
	return w != nil && !w.inputRevoked()
}

func (l *interactionLedger) hostHoverID() string {
	return l.host.hoverID
}

func (l *interactionLedger) hasActiveHostCapture() bool {
	return l.host.captureID != ""
}

func (l *interactionLedger) hostMatchedCaptureID() string {
	if l.host.captureID != "" {
		return l.host.captureID
	}
	return l.host.retainedID
}

func (l *interactionLedger) hostMatchedCaptureBtn() platform.PointerButton {
	if l.host.captureID != "" {
		return l.host.captureBtn
	}
	return l.host.retainedBtn
}

func (l *interactionLedger) recordPointerEdge(e platform.PointerEvent) {
	slot := l.ensurePrimarySlot()
	switch e.Phase {
	case platform.PointerDown:
		slot.downButtons.set(e.Button)
	case platform.PointerUp:
		slot.downButtons.clear(e.Button)
	case platform.PointerCancel:
		if e.Button == platform.PointerButtonNone {
			slot.downButtons = 0
		} else {
			slot.downButtons.clear(e.Button)
		}
	case platform.PointerMove, platform.PointerLeave:
	}
}

func (l *interactionLedger) pushDiscreteInputCtx(e platform.PointerEvent) discreteInputCtx {
	prev := l.inputCtx
	ctx := discreteInputCtx{
		active: true,
	}
	if e.Phase == platform.PointerDown || e.Phase == platform.PointerUp ||
		(e.Phase == platform.PointerCancel && e.Button != platform.PointerButtonNone) {
		ctx.hasTrigger = true
		ctx.triggerBtn = e.Button
	}
	l.inputCtx = ctx
	return prev
}

func (l *interactionLedger) setInFlush(inFlush bool) bool {
	prev := l.inputCtx.inFlush
	l.inputCtx.inFlush = inFlush
	return prev
}

func (l *interactionLedger) popDiscreteInputCtx(prev discreteInputCtx) {
	l.inputCtx = prev
}

func (l *interactionLedger) armCapture(id string, start Point, hasDrag bool) gestureToken {
	l.normalUp = normalUpState{}
	slot := l.ensurePrimarySlot()
	l.nextToken++
	tok := l.nextToken
	suppress := slot.gesture.suppressPress
	linkID, linkAt := slot.gesture.linkPressID, slot.gesture.linkPressAt
	slot.gesture = gestureState{
		token:         tok,
		id:            id,
		dragStarted:   hasDrag,
		dragStart:     start,
		suppressPress: suppress,
		linkPressID:   linkID,
		linkPressAt:   linkAt,
	}
	return tok
}

func (l *interactionLedger) bindSplitUnlock(tok gestureToken, st *splitState) {
	if tok == 0 || l.primary.gesture.token != tok {
		return
	}
	l.primary.gesture.unlock = gestureUnlock{
		kind:  unlockSplit,
		split: st,
	}
}

func (l *interactionLedger) bindTableUnlock(tok gestureToken, st *tableState) {
	if tok == 0 || l.primary.gesture.token != tok {
		return
	}
	l.primary.gesture.unlock = gestureUnlock{
		kind:  unlockTable,
		table: st,
	}
}

func (l *interactionLedger) bindSliderUnlock(tok gestureToken, drag *sliderDragState, isRange bool) {
	if tok == 0 || l.primary.gesture.token != tok {
		return
	}
	if isRange {
		l.primary.gesture.unlock = gestureUnlock{kind: unlockRangeSlider, slider: drag}
		return
	}
	l.primary.gesture.unlock = gestureUnlock{kind: unlockSlider, slider: drag}
}

func (l *interactionLedger) setHostHover(id string, st *hostState) {
	l.host.hoverID = id
	l.host.hoverSt = st
}

// hostCaptureHeldByOther reports whether another live, non-closed composited
// host currently owns forwarded capture without mutating interact state.
func (w *windowRuntime) hostCaptureHeldByOther(id string, st *hostState) bool {
	if id == "" || st == nil {
		return false
	}
	l := &w.interact
	if l.host.captureID == "" || (l.host.captureID == id && l.host.captureSt == st) {
		return false
	}
	return l.host.captureSt != nil && w.hosts != nil && w.hosts[l.host.captureID] == l.host.captureSt && !w.closedHosts[l.host.captureID]
}

func (w *windowRuntime) canAcquireHostCapture(id string, st *hostState) bool {
	if id == "" || st == nil {
		return false
	}
	if w.hostCaptureHeldByOther(id, st) {
		return false
	}
	l := &w.interact
	if l.host.captureID != "" && !(l.host.captureID == id && l.host.captureSt == st) {
		l.clearHostCapture()
	}
	return true
}

func (l *interactionLedger) setHostCapture(id string, st *hostState, btn platform.PointerButton) {
	if l.host.captureID == id && l.host.captureSt == st && id != "" {
		l.host.buttons.set(btn)
	} else {
		l.host.captureID = id
		l.host.captureSt = st
		l.host.captureBtn = btn
		l.host.buttons = buttonBit(btn)
	}
	l.clearHostRetained()
	l.ensurePrimarySlot().downButtons.set(btn)
}

func (l *interactionLedger) clearHostCapture() {
	l.host.captureID = ""
	l.host.captureSt = nil
	l.host.captureBtn = 0
	l.host.buttons = 0
}

func (l *interactionLedger) clearHostRetained() {
	l.host.retainedID = ""
	l.host.retainedSt = nil
	l.host.retainedBtn = 0
	l.host.retainedMask = 0
}

func (l *interactionLedger) clearHostSessionForID(id string) {
	if id == "" {
		return
	}
	if l.host.hoverID == id {
		l.host.hoverID = ""
		l.host.hoverSt = nil
	}
	if l.host.captureID == id {
		l.clearHostCapture()
	}
	if l.host.retainedID == id {
		l.clearHostRetained()
	}
	for i := range l.host.scrollLatch {
		if l.host.scrollLatch[i] == id {
			l.host.scrollLatch[i] = ""
		}
	}
}

func (l *interactionLedger) clearAllHostSessions() {
	l.host.hoverID = ""
	l.host.hoverSt = nil
	l.clearHostCapture()
	l.clearHostRetained()
	l.host.scrollLatch = [2]string{}
}

// matchHostUp checks whether an incoming PointerUp or PointerCancel closes either
// an active forwarded host capture or a flush-abort retained release match.
func (l *interactionLedger) matchHostUp(btn platform.PointerButton) (id string, st *hostState, shouldForward bool, matched bool) {
	if btn == platform.PointerButtonNone {
		return "", nil, false, false
	}
	if l.host.captureID != "" && (l.host.buttons.has(btn) || (l.host.buttons == 0 && l.host.captureBtn == btn)) {
		id, st = l.host.captureID, l.host.captureSt
		l.host.buttons.clear(btn)
		if l.host.buttons == 0 {
			l.clearHostCapture()
		} else if l.host.captureBtn == btn {
			l.host.captureBtn = firstButtonInMask(l.host.buttons)
		}
		return id, st, true, true
	}
	if l.host.retainedID != "" && l.host.retainedMask.has(btn) {
		id, st = l.host.retainedID, l.host.retainedSt
		l.host.retainedMask.clear(btn)
		if l.host.retainedMask == 0 {
			l.clearHostRetained()
		} else if l.host.retainedBtn == btn {
			l.host.retainedBtn = firstButtonInMask(l.host.retainedMask)
		}
		return id, st, false, true
	}
	return "", nil, false, false
}

func (w *windowRuntime) captureID() string {
	if w == nil {
		return ""
	}
	return w.interact.captureID()
}

func (w *windowRuntime) cancelTextClickInternal() {
	if w.interact.textClick.id == "" {
		return
	}
	if w.interact.textClick.stop != nil {
		w.interact.textClick.stop()
	}
	w.interact.textClick = pendingTextClick{}
	w.interact.textClickGen++
}

// clearCaptureState clears pressed and any transient slider drag state when
// pointer capture ends or is cancelled without a completed DragEnd delivery.
func (w *windowRuntime) clearCaptureState(id string) {
	if id == "" {
		return
	}
	if st := w.states[id]; st != nil {
		w.setStatePressed(id, st, false)
		st.clearSliderDrag()
	}
}

func (w *windowRuntime) unlockGestureMemory(id string, cancelState *elemState, u gestureUnlock, tok gestureToken) bool {
	if st := w.states[id]; st != nil {
		w.setStatePressed(id, st, false)
		switch u.kind {
		case unlockSlider, unlockRangeSlider:
			if u.slider != nil && st.comp == u.slider {
				st.clearSliderDrag()
			}
		default:
			st.clearSliderDrag()
		}
	} else if cancelState != nil {
		w.setStatePressed(id, cancelState, false)
		switch u.kind {
		case unlockSlider, unlockRangeSlider:
			if u.slider != nil && cancelState.comp == u.slider {
				cancelState.clearSliderDrag()
			}
		default:
			cancelState.clearSliderDrag()
		}
	}
	var needRelayout bool
	switch u.kind {
	case unlockSplit:
		if u.split != nil && (tok == 0 || u.split.drag.token == tok) {
			if u.split.drag.dividerID != "" {
				needRelayout = true
			}
			u.split.drag = splitAdjustment{}
		}
	case unlockTable:
		if u.table != nil && (tok == 0 || u.table.drag.token == tok) {
			if u.table.drag.handle != "" {
				needRelayout = true
			}
			u.table.drag = tableResize{}
		}
	}
	return needRelayout
}

func (w *windowRuntime) endSelectingInternal(id string) bool {
	w.interact.selectUnit = selectUnit{}
	w.interact.areaDrag = areaSelectionDrag{}
	return id != "" && w.lastTextInput.active && w.lastTextInput.selecting && w.lastTextInput.id == id
}

func (w *windowRuntime) freezeDragLeave(d *dndState, prev string) *frozenDragLeave {
	if d == nil || prev == "" || w.presented == nil {
		return nil
	}
	t := w.presented.byID.get(prev)
	if t == nil {
		return nil
	}
	var baseTheme *Theme
	if w.app != nil {
		baseTheme = w.app.theme
	}
	if d.external {
		if t.extDnd == nil || t.extDnd.onDragOver == nil {
			return nil
		}
		return &frozenDragLeave{
			id:            t.id,
			owner:         t.owner,
			dir:           t.ts.layoutDirection,
			th:            w.presented.effectiveTheme(t, baseTheme),
			external:      true,
			onExtDragOver: t.extDnd.onDragOver,
			extDropEvent:  w.presented.externalDropEvent(t, w.interact.pointerPos, d.extFormats, DataPackage{}, d.extAllowed, DropNone, true),
		}
	}
	if t.onDragOver == nil {
		return nil
	}
	return &frozenDragLeave{
		id:         t.id,
		owner:      t.owner,
		dir:        t.ts.layoutDirection,
		th:         w.presented.effectiveTheme(t, baseTheme),
		onDragOver: t.onDragOver,
		dropEvent:  w.presented.dropEventFor(d, t, w.interact.pointerPos, true),
	}
}

func (w *windowRuntime) dispatchFrozenDragLeave(leave *frozenDragLeave) {
	if leave == nil || w.closed {
		return
	}
	cx := w.targetContextDir(leave.owner, leave.dir, leave.th)
	if leave.external {
		if leave.onExtDragOver != nil {
			leave.onExtDragOver(cx, leave.extDropEvent)
			if !w.closed {
				w.afterHandler(leave.owner, causeEvent, leave.id)
			}
		}
		return
	}
	if leave.onDragOver != nil {
		leave.onDragOver(cx, leave.dropEvent)
		if !w.closed {
			w.afterHandler(leave.owner, causeEvent, leave.id)
		}
	}
}

func (w *windowRuntime) retireDragInternal(preserveReleaseAnim, freezeLeave bool) (leave *frozenDragLeave, needDirty bool) {
	d := w.interact.dnd
	if d == nil {
		return nil, false
	}
	var prev string
	if d.active && d.over != "" {
		prev = d.over
		if freezeLeave {
			leave = w.freezeDragLeave(d, prev)
		}
	}
	w.interact.dnd = nil
	if !d.active {
		return nil, false
	}
	if prev != "" {
		d.over = ""
		if st := w.states[prev]; st != nil {
			w.setStateDragOver(prev, st, false)
		}
	}
	d.scroll, d.velocity = "", 0
	if !d.external {
		if st := w.states[d.src]; st != nil {
			w.setStateDragging(d.src, st, false)
			if st.anim != nil {
				st.anim.opacity.init = false
			}
		}
		if preserveReleaseAnim && w.presented != nil {
			if src := w.presented.byID.get(d.src); src != nil {
				r := w.presented.windowBounds(src)
				fx, _ := w.presented.motionOf(src)
				w.released = &releasedDrag{d.src, Point{
					(w.interact.pointerPos.X - d.grab.X - r.X - fx.layout.X) / src.zoom,
					(w.interact.pointerPos.Y - d.grab.Y - r.Y - fx.layout.Y) / src.zoom,
				}}
			}
		}
	}
	return leave, true
}

func (w *windowRuntime) retireHoverInternal() []string {
	chain := w.interact.hover.chain
	if len(chain) == 0 {
		return nil
	}
	for _, id := range chain {
		if st := w.states[id]; st != nil {
			w.setStateHovered(id, st, false)
		}
	}
	w.interact.hover.chain = nil
	return chain
}

func (w *windowRuntime) retireTooltipInternal(plan *teardownPlan) {
	w.tipGen++
	if w.tipCancel != nil {
		w.tipCancel()
		w.tipCancel = nil
	}
	w.tipCandidate = ""
	if w.tooltip != "" {
		w.setTooltip("")
		if plan != nil {
			plan.needDirty = true
		}
	}
}

func (w *windowRuntime) freezeHoverLeaves(left []string) []frozenPointerLeave {
	if len(left) == 0 || w.presented == nil {
		return nil
	}
	var baseTheme *Theme
	if w.app != nil {
		baseTheme = w.app.theme
	}
	var out []frozenPointerLeave
	for _, id := range left {
		n := w.presented.byID.get(id)
		if n != nil && n.onPointerLeave != nil {
			out = append(out, frozenPointerLeave{
				id:      n.id,
				owner:   n.owner,
				dir:     n.ts.layoutDirection,
				th:      w.presented.effectiveTheme(n, baseTheme),
				onLeave: n.onPointerLeave,
			})
		}
	}
	return out
}

func (w *windowRuntime) trayClosingPredicate(trayCloseGen uint64) func() bool {
	if trayCloseGen == 0 {
		return nil
	}
	return func() bool { return w.trayPanelClosingGen(trayCloseGen) }
}

func (w *windowRuntime) dispatchFrozenHoverLeaves(leaves []frozenPointerLeave, trayCloseGen uint64) {
	w.dispatchFrozenHoverLeavesWhile(leaves, trayCloseGen == 0, w.trayClosingPredicate(trayCloseGen))
}

func (w *windowRuntime) dispatchFrozenHoverLeavesWhile(leaves []frozenPointerLeave, allowPostCommitDefer bool, keepGoing func() bool) {
	deferLeave := allowPostCommitDefer && w.commitPhaseKind() == phaseInternal
	for _, lv := range leaves {
		if w.closed || (keepGoing != nil && !keepGoing()) {
			return
		}
		if lv.onLeave == nil {
			continue
		}
		if deferLeave {
			w.postCommit = append(w.postCommit, postCommitEvent{
				kind:        postCommitPointerLeave,
				leaveSource: leaveSourceModalOrTray,
				id:          lv.id,
				owner:       lv.owner,
				dir:         lv.dir,
				th:          lv.th,
				onSimple:    lv.onLeave,
			})
			continue
		}
		lv.onLeave(w.targetContextDir(lv.owner, lv.dir, lv.th))
		if w.closed {
			return
		}
		w.afterHandler(lv.owner, causeEvent, lv.id)
		if w.closed || (keepGoing != nil && !keepGoing()) {
			return
		}
	}
}

func (w *windowRuntime) freezeDragEndForUnlock(id string, gs gestureState, prevFrame *frame, cancelState *elemState, reqDisabled bool) (frozenDragEnd, bool, bool) {
	if id == "" || !gs.dragStarted {
		return frozenDragEnd{}, false, false
	}
	switch gs.unlock.kind {
	case unlockSplit:
		if gs.unlock.split != nil {
			a := gs.unlock.split.drag
			if a.dividerID == id && a.token == gs.token {
				hasEnd := false
				for _, p := range a.endPanes {
					if p != nil {
						hasEnd = true
						break
					}
				}
				if !hasEnd {
					return frozenDragEnd{}, false, true
				}
				var owner View
				var dir LayoutDirection
				var th *Theme
				if prevFrame != nil {
					if old := prevFrame.byID.get(id); old != nil {
						if reqDisabled && old.disabled {
							return frozenDragEnd{}, false, true
						}
						owner, dir, th = old.owner, old.ts.layoutDirection, w.nodeTheme(old)
					}
				}
				return frozenDragEnd{
					kind:       frozenDragSplit,
					id:         id,
					owner:      owner,
					dir:        dir,
					th:         th,
					splitPanes: a.endPanes,
					splitLast:  a.last,
				}, true, true
			}
		}
	case unlockSlider:
		if gs.unlock.slider != nil && gs.unlock.slider.token == gs.token {
			var owner View
			var dir LayoutDirection
			var th *Theme
			onEnd := gs.unlock.slider.onEndSingle
			if prevFrame != nil {
				if old := prevFrame.byID.get(id); old != nil {
					if reqDisabled && old.disabled {
						return frozenDragEnd{}, false, true
					}
					owner, dir, th = old.owner, old.ts.layoutDirection, w.nodeTheme(old)
					if old.slider != nil && !old.slider.rangeThumb && old.slider.singleSlider {
						onEnd = old.slider.onEndSingle
					}
				}
			}
			if onEnd == nil {
				return frozenDragEnd{}, false, true
			}
			return frozenDragEnd{
				kind:         frozenDragSlider,
				id:           id,
				owner:        owner,
				dir:          dir,
				th:           th,
				sliderValues: gs.unlock.slider.values,
				onSliderEnd:  onEnd,
			}, true, true
		}
	case unlockRangeSlider:
		if gs.unlock.slider != nil && gs.unlock.slider.token == gs.token {
			var owner View
			var dir LayoutDirection
			var th *Theme
			onEnd := gs.unlock.slider.onEndRange
			if prevFrame != nil {
				if old := prevFrame.byID.get(id); old != nil {
					if reqDisabled && old.disabled {
						return frozenDragEnd{}, false, true
					}
					owner, dir, th = old.owner, old.ts.layoutDirection, w.nodeTheme(old)
					if old.role == RoleGroup && old.onDrag != nil {
						if stThumb := prevFrame.byID.get(joinID(id, rangeThumbIDs[0])); stThumb != nil && stThumb.slider != nil && stThumb.slider.rangeThumb {
							onEnd = stThumb.slider.onEndRange
						}
					}
				}
			}
			if onEnd == nil {
				return frozenDragEnd{}, false, true
			}
			return frozenDragEnd{
				kind:         frozenDragRangeSlider,
				id:           id,
				owner:        owner,
				dir:          dir,
				th:           th,
				sliderValues: gs.unlock.slider.values,
				onRangeEnd:   onEnd,
			}, true, true
		}
	case unlockTable:
		if gs.unlock.table != nil && gs.unlock.table.drag.token == gs.token {
			return frozenDragEnd{kind: frozenDragTable, id: id}, false, true
		}
	}
	if prevFrame == nil {
		return frozenDragEnd{}, false, false
	}
	old := prevFrame.byID.get(id)
	if old == nil || old.onDrag == nil || (reqDisabled && old.disabled) {
		return frozenDragEnd{}, false, false
	}
	local := prevFrame.local(old, w.interact.pointerPos)
	size := old.localSize(prevFrame.scale)
	return frozenDragEnd{
		kind:        frozenDragNode,
		id:          id,
		owner:       old.owner,
		dir:         old.ts.layoutDirection,
		th:          w.nodeTheme(old),
		cancelState: cancelState,
		onDrag:      old.onDrag,
		drag: DragEvent{
			Phase:  DragEnd,
			X:      w.interact.pointerPos.X,
			Y:      w.interact.pointerPos.Y,
			DX:     w.interact.pointerPos.X - gs.dragStart.X,
			DY:     w.interact.pointerPos.Y - gs.dragStart.Y,
			LocalX: local.X,
			LocalY: local.Y,
			Width:  size.Width,
			Height: size.Height,
		},
	}, true, true
}

func (w *windowRuntime) clearTitleBarGesture() {
	if w.titleBar != nil {
		w.titleBar.moveArmed = false
		w.titleBar.firstPress = time.Time{}
	}
}

func (w *windowRuntime) hoverChainHasOtherFullFrame(capturedID string) bool {
	for _, id := range w.interact.hover.chain {
		if id != capturedID && w.presentedNode(id).hoverFullFrame() {
			return true
		}
	}
	return false
}

func (w *windowRuntime) retirePrimaryGestureInternal(plan *teardownPlan, deliverDragEnd, reqDisabled, trackPaint bool) {
	gs := w.interact.primary.gesture
	if gs.id == "" {
		w.interact.primary.gesture = gestureState{}
		return
	}
	if deliverDragEnd && w.presented != nil {
		if frozen, ok, _ := w.freezeDragEndForUnlock(gs.id, gs, w.presented, nil, reqDisabled); ok {
			plan.dragEnd = frozen
			plan.hasDragEnd = true
		}
	}
	if w.endSelectingInternal(gs.id) {
		plan.needDirty = true
	}
	if w.hoverChainHasOtherFullFrame(gs.id) {
		plan.needDirty = true
	}
	if w.unlockGestureMemory(gs.id, nil, gs.unlock, gs.token) {
		plan.needDirty = true
	}
	if trackPaint {
		if n := w.presentedNode(gs.id); n.pressStyle() {
			plan.pressPaintID = gs.id
		}
	}
	w.interact.primary.gesture = gestureState{}
}

func (w *windowRuntime) beginNormalUp() (id string, gs gestureState, needDirty bool) {
	gs = w.interact.primary.gesture
	id = gs.id
	if id == "" {
		return "", gestureState{}, false
	}
	up := normalUpState{
		active: true,
		token:  gs.token,
		id:     id,
	}
	switch gs.unlock.kind {
	case unlockSplit:
		if gs.unlock.split != nil && gs.unlock.split.drag.token == gs.token {
			up.split = gs.unlock.split.drag
			up.hasSplit = true
			if up.split.dividerID != "" {
				needDirty = true
			}
			gs.unlock.split.drag = splitAdjustment{}
		}
	case unlockTable:
		if gs.unlock.table != nil && gs.unlock.table.drag.token == gs.token {
			up.table = gs.unlock.table.drag
			up.hasTable = true
			gs.unlock.table.drag = tableResize{}
		}
	case unlockSlider, unlockRangeSlider:
		if st := w.states[id]; st != nil && gs.unlock.slider != nil && st.comp == gs.unlock.slider {
			up.slider = gs.unlock.slider
			up.sliderThumb = st.thumb
			st.clearSliderDrag()
		}
	default:
		if st := w.states[id]; st != nil {
			st.clearSliderDrag()
		}
	}
	if st := w.states[id]; st != nil {
		w.setStatePressed(id, st, false)
	}
	if w.endSelectingInternal(id) {
		needDirty = true
	}
	if w.hoverChainHasOtherFullFrame(id) {
		needDirty = true
	}
	w.interact.primary.gesture = gestureState{}
	w.interact.normalUp = up
	return id, gs, needDirty
}

func (l *interactionLedger) finishNormalUp(tok gestureToken) {
	if l.normalUp.active && (tok == 0 || l.normalUp.token == tok) {
		l.normalUp = normalUpState{}
	}
}

func (w *windowRuntime) retireCompositionInternal(plan *teardownPlan) {
	if w.composing {
		fn := w.focusedNode()
		var hostSt *hostState
		if fn != nil && fn.kind == kindWebView && !w.closedHosts[fn.id] {
			hostSt = w.hosts[fn.id]
		}
		if hostSt != nil {
			plan.hostCompositionID = fn.id
			plan.hostCompositionSt = hostSt
		} else {
			plan.needDirty = true
		}
		w.clearComposition()
	}
	if w.lastTextInput.active {
		plan.clearTextInput = true
	}
}

func (w *windowRuntime) retireHostHoverInternal(plan *teardownPlan) {
	if w.interact.host.hoverID == "" {
		return
	}
	id, st := w.interact.host.hoverID, w.interact.host.hoverSt
	w.interact.host.hoverID = ""
	w.interact.host.hoverSt = nil
	if st == nil {
		st = w.hosts[id]
	}
	if st != nil && w.hosts[id] == st && !w.closedHosts[id] {
		plan.hostLeaveID = id
		plan.hostLeaveSt = st
	}
}

// retireCommitInvalidatedCaptureInternal unlocks an invalidated capture during
// commit boundary 1 in pure memory and freezes any deliverable DragEnd payload.
func (w *windowRuntime) retireCommitInvalidatedCaptureInternal(prev *frame, nextNode *node, cancelState *elemState) (frozen frozenDragEnd, hasFrozen bool, needDirty bool, pressPaintID string) {
	w.interact.normalUp = normalUpState{}
	gs := w.interact.primary.gesture
	id := gs.id
	if id == "" {
		return frozenDragEnd{}, false, false, ""
	}
	var old *node
	if prev != nil {
		old = prev.byID.get(id)
	}
	if old != nil && old.onDrag != nil && !w.closed && !w.hidden && !w.frozenTrayPanel() {
		// Commit invalidation delivers legacy OnDrag(DragEnd) (or frozen control end).
		// Freeze control session state before unlockGestureMemory clears it.
		var freezeOK, handled bool
		if gs.dragStarted {
			frozen, freezeOK, handled = w.freezeDragEndForUnlock(id, gs, prev, cancelState, false)
		}
		if !handled && prev != nil {
			local := prev.local(old, w.interact.pointerPos)
			size := old.localSize(prev.scale)
			frozen = frozenDragEnd{
				kind:        frozenDragNode,
				id:          id,
				owner:       old.owner,
				dir:         old.ts.layoutDirection,
				th:          w.nodeTheme(old),
				cancelState: cancelState,
				onDrag:      old.onDrag,
				drag: DragEvent{
					Phase:  DragEnd,
					X:      w.interact.pointerPos.X,
					Y:      w.interact.pointerPos.Y,
					DX:     w.interact.pointerPos.X - gs.dragStart.X,
					DY:     w.interact.pointerPos.Y - gs.dragStart.Y,
					LocalX: local.X,
					LocalY: local.Y,
					Width:  size.Width,
					Height: size.Height,
				},
			}
			freezeOK = true
		}
		hasFrozen = freezeOK
	}
	selDirty := w.endSelectingInternal(id)
	relayout := w.unlockGestureMemory(id, cancelState, gs.unlock, gs.token)
	if nextNode != nil && (old.pressStyle() || nextNode.pressStyle()) {
		pressPaintID = id
	}
	w.interact.primary.gesture = gestureState{}
	needDirty = selDirty || (gs.unlock.kind == unlockSplit && nextNode != nil) || (gs.unlock.kind == unlockTable && relayout) || w.hoverChainHasOtherFullFrame(id)
	return frozen, hasFrozen, needDirty, pressPaintID
}

// retireButtonCaptureInternal executes pure-memory Stage 1 cleanup for a
// single canceled pointer button without dispatching user callbacks or outbound
// host forwarding.
func (w *windowRuntime) retireButtonCaptureInternal(btn platform.PointerButton) teardownPlan {
	return w.retireInterruptInternal(interruptRequest{
		reason:   retireCaptureLost,
		scope:    interruptScopeButton,
		delivery: interruptSilent,
		button:   btn,
	})
}

func (w *windowRuntime) defaultWindowDelivery(reason retireReason) interruptDelivery {
	switch reason {
	case retireModalBlock, retireTrayFreeze, retireTitleBarTakeover:
		return interruptDeliver
	case retireClose:
		if w.app == nil || !w.app.inShutdown {
			return interruptDeliver
		}
		return interruptSilent
	case retireHide:
		if !w.interact.inputCtx.inFlush {
			return interruptDeliver
		}
		if w.hideRetainMask() != 0 {
			return interruptRetainPhysicalRelease
		}
		return interruptSilent
	default:
		return interruptSilent
	}
}

func (w *windowRuntime) hideRetainMask() buttonMask {
	if w.interact.host.captureID == "" {
		return 0
	}
	var triggerMask buttonMask
	if w.interact.inputCtx.hasTrigger {
		triggerMask = buttonBit(w.interact.inputCtx.triggerBtn)
	}
	btns := w.interact.host.buttons
	if btns == 0 {
		btns = buttonBit(w.interact.host.captureBtn)
	}
	return btns & w.interact.primary.downButtons &^ triggerMask
}

// retireAllInternal executes strictly callback-free, outbound-free, and
// frame-schedule-free Stage 1 retirement for teardown boundaries.
func (w *windowRuntime) retireAllInternal(reason retireReason) teardownPlan {
	return w.retireInterruptInternal(interruptRequest{
		reason:   reason,
		scope:    interruptScopeWindow,
		delivery: w.defaultWindowDelivery(reason),
	})
}

// retireInterruptInternal dispatches pure-memory Stage 1 ownership retirement
// according to the three-dimensional interrupt request (reason x scope x delivery).
func (w *windowRuntime) retireInterruptInternal(req interruptRequest) teardownPlan {
	switch req.scope {
	case interruptScopeButton:
		return w.retireButtonScopeInternal(req.button)
	case interruptScopeGesture:
		var plan teardownPlan
		if req.token == 0 || w.interact.normalUp.token == req.token {
			w.interact.normalUp = normalUpState{}
		}
		if req.token == 0 || w.interact.primary.gesture.token == req.token {
			w.retirePrimaryGestureInternal(&plan, req.delivery == interruptDeliver, false, true)
		}
		return plan
	case interruptScopeHost:
		if req.hostID != "" {
			w.interact.clearHostSessionForID(req.hostID)
		}
		return teardownPlan{}
	case interruptScopeTarget:
		return w.retireTargetScopeInternal(req)
	default:
		return w.retireWindowScopeInternal(req.reason, req.delivery)
	}
}

func (w *windowRuntime) retireButtonScopeInternal(btn platform.PointerButton) teardownPlan {
	var plan teardownPlan
	if btn == platform.PointerButtonNone {
		w.interact.clearHostCapture()
		w.interact.clearHostRetained()
		w.interact.middlePress = ""
		w.retirePrimaryButtonScope(&plan)
		return plan
	}
	w.interact.matchHostUp(btn)
	switch btn {
	case platform.PointerButtonMiddle:
		w.interact.middlePress = ""
	case platform.PointerButtonPrimary:
		w.retirePrimaryButtonScope(&plan)
	}
	return plan
}

func (w *windowRuntime) retirePrimaryButtonScope(plan *teardownPlan) {
	w.interact.normalUp = normalUpState{}
	w.clearTitleBarGesture()
	if w.interact.scroll.id != "" {
		w.interact.scroll = scrollbarDragState{}
	}
	if d := w.interact.dnd; d != nil && !d.external {
		_, dragDirty := w.retireDragInternal(false, false)
		if dragDirty {
			plan.needDirty = true
		}
	}
	w.retirePrimaryGestureInternal(plan, false, false, true)
	w.cancelTextClickInternal()
}

func (w *windowRuntime) retireTargetScopeInternal(req interruptRequest) teardownPlan {
	var plan teardownPlan
	if req.targetID == "" {
		return plan
	}
	if w.interact.scroll.id == req.targetID {
		w.interact.scroll = scrollbarDragState{}
		plan.needDirty = true
	}
	if w.interact.middlePress == req.targetID {
		w.interact.middlePress = ""
	}
	if w.interact.normalUp.active && w.interact.normalUp.id == req.targetID &&
		(req.token == 0 || w.interact.normalUp.token == req.token) {
		w.interact.normalUp = normalUpState{}
	}
	if w.interact.primary.gesture.id == req.targetID && (req.token == 0 || w.interact.primary.gesture.token == req.token) {
		w.retirePrimaryGestureInternal(&plan, req.delivery == interruptDeliver, false, true)
	}
	return plan
}

func (w *windowRuntime) retireWindowScopeInternal(reason retireReason, delivery interruptDelivery) teardownPlan {
	var plan teardownPlan
	deliver := delivery == interruptDeliver
	w.interact.normalUp = normalUpState{}
	w.cancelTextClickInternal()
	switch reason {
	case retireClose:
		w.bumpKillSeq()
		w.app.releaseKillWindow(w)
	case retireDeactivate, retireModalBlock, retireHide, retireTrayFreeze:
		w.bumpKillSeq()
	default:
	}

	switch reason {
	case retireCompletionReplace:
		w.retirePrimaryGestureInternal(&plan, false, false, true)
		return plan

	case retireTitleBarTakeover:
		w.clearTitleBarGesture()
		if w.interact.scroll.id != "" {
			w.interact.scroll = scrollbarDragState{}
		}
		leave, dragDirty := w.retireDragInternal(true, deliver)
		plan.dragLeave = leave
		if dragDirty {
			plan.needDirty = true
		}
		w.retirePrimaryGestureInternal(&plan, false, false, true)
		return plan

	case retireCaptureLost:
		if w.interact.primary.gesture.id != "" {
			w.retirePrimaryGestureInternal(&plan, deliver, false, true)
		}
		return plan

	case retireDeactivate:
		w.clearMenuPointerState(nil)
		w.interact.areaDrag = areaSelectionDrag{}
		w.interact.wheelScrolled = false
		w.clearTitleBarGesture()
		return plan
	}

	w.clearMenuPointerState(nil)
	if w.interact.scroll.id != "" {
		w.interact.scroll = scrollbarDragState{}
		if reason == retireModalBlock {
			plan.needDirty = true
		}
	}
	w.interact.middlePress = ""
	w.interact.wheelLatch = [2]string{}
	w.interact.wheelScrolled = false
	w.interact.host.scrollLatch = [2]string{}

	if reason == retireModalBlock || reason == retireClose || reason == retireHide {
		w.clearTitleBarGesture()
	}

	switch reason {
	case retireModalBlock:
		w.retireModalBlockWindow(&plan, deliver)
	case retireTrayFreeze:
		w.retireTrayFreezeWindow(&plan, deliver)
	case retireHide:
		w.retireHideWindow(&plan, delivery)
	case retireClose, retireCommitInvalidation:
		w.retireCloseOrCommitWindow(&plan, reason, deliver)
	}
	return plan
}

func (w *windowRuntime) retireModalBlockWindow(plan *teardownPlan, deliver bool) {
	w.retireCompositionInternal(plan)
	w.interact.pointerIn = false
	leave, dragDirty := w.retireDragInternal(true, deliver)
	plan.dragLeave = leave
	if dragDirty {
		plan.needDirty = true
	}
	w.retireModalHostCapture(plan, deliver)
	w.retireHostHoverInternal(plan)
	w.retirePrimaryGestureInternal(plan, deliver, false, true)
	hoverLeft := w.retireHoverInternal()
	plan.hoverLeft = hoverLeft
	if deliver {
		plan.frozenHoverLeaves = w.freezeHoverLeaves(hoverLeft)
	}
}

func (w *windowRuntime) retireModalHostCapture(plan *teardownPlan, deliver bool) {
	if w.interact.host.captureID == "" {
		w.interact.clearHostRetained()
		return
	}
	id, st, btns, btn := w.interact.host.captureID, w.interact.host.captureSt, w.interact.host.buttons, w.interact.host.captureBtn
	w.interact.clearHostCapture()
	w.interact.clearHostRetained()
	if !deliver {
		return
	}
	if btns == 0 {
		btns = buttonBit(btn)
	}
	if st == nil {
		st = w.hosts[id]
	}
	if st == nil || w.hosts[id] != st || w.closedHosts[id] {
		return
	}
	var x, y float32
	if w.presented != nil {
		if n := w.presented.byID.get(id); n != nil && n.wv != nil {
			x, y = hostLocalPoint(n, w.interact.pointerPos)
		}
	}
	plan.hostRelease = hostReleasePlan{id: id, st: st, buttons: btns, x: x, y: y}
}

func (w *windowRuntime) retireTrayFreezeWindow(plan *teardownPlan, deliver bool) {
	w.retireCompositionInternal(plan)
	w.interact.pointerIn = false
	w.interact.clearHostCapture()
	w.interact.clearHostRetained()
	w.retireHostHoverInternal(plan)
	leave, dragDirty := w.retireDragInternal(true, deliver)
	plan.dragLeave = leave
	if dragDirty {
		plan.needDirty = true
	}
	w.retirePrimaryGestureInternal(plan, deliver, true, true)
	hoverLeft := w.retireHoverInternal()
	plan.hoverLeft = hoverLeft
	if deliver {
		plan.frozenHoverLeaves = w.freezeHoverLeaves(hoverLeft)
	}
}

func (w *windowRuntime) retireHideWindow(plan *teardownPlan, delivery interruptDelivery) {
	deliver := delivery == interruptDeliver
	retain := delivery == interruptRetainPhysicalRelease
	w.interact.pointerIn = false
	w.interact.host.hoverID = ""
	w.interact.host.hoverSt = nil
	d := w.interact.dnd
	freezeLeave := d != nil && (d.external || deliver)
	leave, dragDirty := w.retireDragInternal(false, freezeLeave)
	plan.dragLeave = leave
	if dragDirty {
		plan.needDirty = true
	}
	// Retain only non-trigger physically held host buttons during flush-abort hide.
	if w.interact.host.captureID != "" {
		keepMask := buttonMask(0)
		if retain {
			keepMask = w.hideRetainMask()
		}
		if retain && keepMask != 0 {
			w.interact.host.retainedID = w.interact.host.captureID
			w.interact.host.retainedSt = w.interact.host.captureSt
			w.interact.host.retainedBtn = firstButtonInMask(keepMask)
			w.interact.host.retainedMask = keepMask
			w.interact.clearHostCapture()
		} else {
			w.interact.clearHostCapture()
			w.interact.clearHostRetained()
		}
	} else if deliver {
		w.interact.clearHostRetained()
	}
	w.retirePrimaryGestureInternal(plan, false, false, true)
	hoverLeft := w.retireHoverInternal()
	plan.hoverLeft = hoverLeft
	if deliver {
		plan.frozenHoverLeaves = w.freezeHoverLeaves(hoverLeft)
	}
}

func (w *windowRuntime) retireCloseOrCommitWindow(plan *teardownPlan, reason retireReason, deliver bool) {
	w.clearComposition()
	w.interact.pointerIn = false
	w.interact.clearAllHostSessions()
	freezeLeave := reason == retireClose && deliver
	leave, dragDirty := w.retireDragInternal(false, freezeLeave)
	plan.dragLeave = leave
	if dragDirty {
		plan.needDirty = true
	}
	w.retirePrimaryGestureInternal(plan, false, false, false)
	w.retireHoverInternal()
	w.interact.primary.downButtons = 0
	w.interact.primary.active = false
}

func (w *windowRuntime) enqueueTeardownLeaves(plan *teardownPlan, source postCommitLeaveSource) {
	if plan.dragLeave != nil {
		w.postCommit = append(w.postCommit, postCommitEvent{
			kind:        postCommitDragLeave,
			leaveSource: source,
			id:          plan.dragLeave.id,
			dragLeave:   plan.dragLeave,
		})
		plan.dragLeave = nil
	}
	for _, lv := range plan.frozenHoverLeaves {
		if lv.onLeave == nil {
			continue
		}
		w.postCommit = append(w.postCommit, postCommitEvent{
			kind:        postCommitPointerLeave,
			leaveSource: source,
			id:          lv.id,
			owner:       lv.owner,
			dir:         lv.dir,
			th:          lv.th,
			onSimple:    lv.onLeave,
		})
	}
	plan.frozenHoverLeaves = nil
}

// applyTeardownPaintOnly commits irreversible in-memory dirty/paint
// invalidations from plan and clears the consumed fields without running
// callbacks or dispatching DnD Leave.
func (w *windowRuntime) applyTeardownPaintOnly(plan *teardownPlan) {
	if w.closed {
		return
	}
	if plan.needDirty {
		w.markDirty()
		plan.needDirty = false
	}
	if plan.pressPaintID != "" {
		w.markPaintState(plan.pressPaintID)
		plan.pressPaintID = ""
	}
	if !plan.hoverInvalidated {
		plan.hoverInvalidated = true
		for _, id := range plan.hoverLeft {
			w.scheduleHoverInvalidation(id)
		}
	}
}

// applyTeardownPaintAndDirty executes Stage 2 deferred paint/dirty scheduling
// and frozen DnD Leave accumulated during a Stage 1 internal retirement.
func (w *windowRuntime) applyTeardownPaintAndDirty(plan *teardownPlan) {
	if w.closed {
		return
	}
	w.applyTeardownPaintOnly(plan)
	if plan.dragLeave != nil && !w.closed {
		leave := plan.dragLeave
		plan.dragLeave = nil
		w.dispatchFrozenDragLeave(leave)
	}
}

func (w *windowRuntime) deliverTeardownHostIMEAndTextInput(plan *teardownPlan, trayCloseGen uint64) {
	w.deliverTeardownHostIMEAndTextInputWhile(plan, w.trayClosingPredicate(trayCloseGen))
}

func (w *windowRuntime) deliverTeardownHostIMEAndTextInputWhile(plan *teardownPlan, keepGoing func() bool) {
	if w.closed || (keepGoing != nil && !keepGoing()) {
		return
	}
	if id, st := plan.hostCompositionID, plan.hostCompositionSt; id != "" && st != nil {
		plan.hostCompositionID, plan.hostCompositionSt = "", nil
		if !w.closedHosts[id] && w.hosts[id] == st && w.hostIsComposited(platform.HostWebView) && w.plat != nil {
			if fwd, ok := w.plat.(platform.HostInputForwarder); ok {
				fwd.HostIME(id, platform.HostIMEEvent{Kind: platform.HostIMEPreedit})
			}
		}
	}
	if w.closed || (keepGoing != nil && !keepGoing()) {
		return
	}
	if plan.clearTextInput {
		plan.clearTextInput = false
		if w.plat != nil && w.lastTextInput.active {
			w.lastTextInput = textInputSyncState{}
			w.setPlatTextInput(nil)
		}
	}
}

func (w *windowRuntime) deliverHostLeavePlan(plan *teardownPlan, mods platform.Modifiers, trayCloseGen uint64) {
	w.deliverHostLeavePlanWhile(plan, mods, w.trayClosingPredicate(trayCloseGen))
}

func (w *windowRuntime) deliverHostLeavePlanWhile(plan *teardownPlan, mods platform.Modifiers, keepGoing func() bool) {
	id, st := plan.hostLeaveID, plan.hostLeaveSt
	plan.hostLeaveID, plan.hostLeaveSt = "", nil
	if id == "" || st == nil || w.closed || w.plat == nil || (keepGoing != nil && !keepGoing()) {
		return
	}
	if w.closedHosts[id] || w.hosts[id] != st || !w.hostIsComposited(platform.HostWebView) {
		return
	}
	if fwd, ok := w.plat.(platform.HostInputForwarder); ok {
		fwd.HostPointer(id, platform.PointerEvent{Phase: platform.PointerLeave, Mods: mods})
	}
}

func (w *windowRuntime) deliverHostReleasePlan(rel hostReleasePlan) {
	w.deliverHostReleasePlanWhile(rel, nil)
}

func (w *windowRuntime) deliverHostReleasePlanWhile(rel hostReleasePlan, keepGoing func() bool) {
	if rel.id == "" || rel.st == nil || w.closed || w.plat == nil {
		return
	}
	fwd, ok := w.plat.(platform.HostInputForwarder)
	if !ok {
		return
	}
	btns := rel.buttons
	if btns == 0 {
		return
	}
	for _, btn := range [...]platform.PointerButton{platform.PointerButtonPrimary, platform.PointerButtonSecondary, platform.PointerButtonMiddle} {
		if !btns.has(btn) {
			continue
		}
		if w.closed || (keepGoing != nil && !keepGoing()) || w.closedHosts[rel.id] || w.hosts[rel.id] != rel.st || !w.hostIsComposited(platform.HostWebView) {
			break
		}
		fwd.HostPointer(rel.id, platform.PointerEvent{
			Phase:  platform.PointerUp,
			Button: btn,
			X:      rel.x,
			Y:      rel.y,
		})
	}
}

func (w *windowRuntime) dispatchFrozenDragEnd(frozen frozenDragEnd, trayCloseGen uint64, stopIfHidden bool) {
	var keepGoing func() bool
	if trayCloseGen != 0 || stopIfHidden {
		keepGoing = func() bool {
			return (trayCloseGen == 0 || w.trayPanelClosingGen(trayCloseGen)) && (!stopIfHidden || (!w.hidden && !w.frozenTrayPanel()))
		}
	}
	w.dispatchFrozenDragEndWhile(frozen, keepGoing)
}

func (w *windowRuntime) dispatchFrozenDragEndWhile(frozen frozenDragEnd, keepGoing func() bool) {
	if w.closed || (keepGoing != nil && !keepGoing()) {
		return
	}
	cx := w.targetContextDir(frozen.owner, frozen.dir, frozen.th)
	switch frozen.kind {
	case frozenDragSplit:
		for i, p := range frozen.splitPanes {
			if p == nil {
				continue
			}
			if w.closed || (keepGoing != nil && !keepGoing()) {
				return
			}
			p.onResizeEnd(cx, frozen.splitLast[i].value)
			if !w.closed {
				w.afterHandler(frozen.owner, causeEvent, frozen.id)
			}
		}
	case frozenDragSlider:
		if frozen.onSliderEnd != nil {
			frozen.onSliderEnd(cx, frozen.sliderValues[0])
			if !w.closed {
				w.afterHandler(frozen.owner, causeEvent, frozen.id)
			}
		}
	case frozenDragRangeSlider:
		if frozen.onRangeEnd != nil {
			frozen.onRangeEnd(cx, frozen.sliderValues[0], frozen.sliderValues[1])
			if !w.closed {
				w.afterHandler(frozen.owner, causeEvent, frozen.id)
			}
		}
	case frozenDragTable:
		// Cancelled table resize unlocks ts.drag purely in Stage 1 without recalculation.
	case frozenDragNode:
		if frozen.onDrag != nil {
			w.withTempCancelState(frozen.id, frozen.cancelState, func() {
				frozen.onDrag(cx, frozen.drag)
				if !w.closed {
					w.afterHandler(frozen.owner, causeEvent, frozen.id)
				}
			})
		}
	}
}

func slicesHoverChainContains(chain []string, id string) bool {
	return slices.Contains(chain, id)
}
