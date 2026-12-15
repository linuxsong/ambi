package ui

import (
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
// platform.ButtonLeft (0) is never confused with "no button".
type buttonMask uint8

const (
	buttonLeftMask buttonMask = 1 << iota
	buttonRightMask
	buttonMiddleMask
)

func buttonBit(b platform.MouseButton) buttonMask {
	switch b {
	case platform.ButtonLeft:
		return buttonLeftMask
	case platform.ButtonRight:
		return buttonRightMask
	case platform.ButtonMiddle:
		return buttonMiddleMask
	default:
		return 0
	}
}

func firstButtonInMask(m buttonMask) platform.MouseButton {
	switch {
	case m&buttonLeftMask != 0:
		return platform.ButtonLeft
	case m&buttonRightMask != 0:
		return platform.ButtonRight
	case m&buttonMiddleMask != 0:
		return platform.ButtonMiddle
	default:
		return 0
	}
}

func (m buttonMask) has(b platform.MouseButton) bool { return m&buttonBit(b) != 0 }
func (m *buttonMask) set(b platform.MouseButton)     { *m |= buttonBit(b) }
func (m *buttonMask) clear(b platform.MouseButton)   { *m &^= buttonBit(b) }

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
		return controlDragSlider
	case n.role == RoleGroup && n.onDrag != nil:
		for _, c := range n.children {
			if c.slider != nil && c.slider.rangeThumb {
				return controlDragRangeSlider
			}
		}
	}
	return controlDragNone
}

type gestureKind uint8

const (
	gestureNone gestureKind = iota
	gestureUIControl
	gestureSplit
	gestureTable
	gestureSlider
	gestureRangeSlider
)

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
// exact session without affecting rebuilt controls or adding backpointers.
type gestureUnlock struct {
	kind   gestureUnlockKind
	split  *splitState
	table  *tableState
	slider *sliderDragState
}

type gestureState struct {
	token         gestureToken
	id            string
	kind          gestureKind
	triggerBtn    platform.MouseButton
	hasTrigger    bool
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
	pressSeq    uint64
	gesture     gestureState
}

type scrollbarDragState struct {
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
	captureBtn   platform.MouseButton
	buttons      buttonMask
	retainedID   string
	retainedSt   *hostState
	retainedBtn  platform.MouseButton
	retainedMask buttonMask
	scrollLatch  [2]string
}

// discreteInputCtx carries the stack-scoped trigger context while a discrete
// input event is flushing pending logical state.
type discreteInputCtx struct {
	active       bool
	inFlush      bool
	hasTrigger   bool
	triggerBtn   platform.MouseButton
	kind         platform.PointerKind
	slotID       pointerID
	gestureToken gestureToken
}

// normalUpState holds the pre-unlocked control snapshot for a normal PointerUp
// while its final coordinate sampling and End callbacks execute.
type normalUpState struct {
	active      bool
	dragStarted bool
	token       gestureToken
	id          string
	kind        gestureKind
	dragStart   Point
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
// Stage 1 internal retirement so Stage 2/3 cancellation delivery never reads or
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
// Stage 2 delivery neither reads a rebuilt frame nor retains *frame / *node.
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

type trayClosePayload struct {
	plan teardownPlan
}

type retireReason uint8

const (
	retireHide retireReason = iota
	retireDeactivate
	retireModalBlock
	retireTrayFreeze
	retireClose
	retireTitleBarTakeover
	retireCompletionReplace
)

// interactionLedger owns per-window pointer, capture, gesture unlock, drag,
// text-click, scroll-drag, hover, and composited host session state.
type interactionLedger struct {
	nextToken     gestureToken
	nextPressSeq  uint64
	primary       pointerSlot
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
	normalUp      normalUpState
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

func (l *interactionLedger) hostHoverID() string {
	return l.host.hoverID
}

// hostMatchedCaptureID reports either the currently active forwarded host
// capture ID or the flush-abort retained ID awaiting a silent release Up.
func (l *interactionLedger) hostMatchedCaptureID() string {
	if l.host.captureID != "" {
		return l.host.captureID
	}
	return l.host.retainedID
}

func (l *interactionLedger) hostMatchedCaptureBtn() platform.MouseButton {
	if l.host.captureID != "" {
		if l.host.buttons != 0 {
			return firstButtonInMask(l.host.buttons)
		}
		return l.host.captureBtn
	}
	if l.host.retainedMask != 0 {
		return firstButtonInMask(l.host.retainedMask)
	}
	return l.host.retainedBtn
}

func (l *interactionLedger) hasActiveHostCapture() bool {
	return l.host.captureID != ""
}

func (l *interactionLedger) recordPointerEdge(e platform.PointerEvent) {
	slot := l.ensurePrimarySlot()
	switch e.Kind {
	case platform.PointerDown:
		slot.downButtons.set(e.Button)
		if e.Button == platform.ButtonLeft {
			l.nextPressSeq++
			slot.pressSeq = l.nextPressSeq
		}
	case platform.PointerUp, platform.PointerCancel:
		slot.downButtons.clear(e.Button)
		if e.Button == platform.ButtonLeft {
			slot.pressSeq = 0
		}
	}
}

func (l *interactionLedger) pressMatches(btn platform.MouseButton, seq uint64) bool {
	if !l.primary.downButtons.has(btn) {
		return false
	}
	if btn == platform.ButtonLeft {
		return seq != 0 && l.primary.pressSeq == seq
	}
	return true
}

func (l *interactionLedger) leftPressMatches(seq uint64) bool {
	return l.pressMatches(platform.ButtonLeft, seq)
}

func (l *interactionLedger) pushDiscreteInputCtx(e platform.PointerEvent) discreteInputCtx {
	prev := l.inputCtx
	ctx := discreteInputCtx{
		active:       true,
		kind:         e.Kind,
		slotID:       primaryPointerID,
		gestureToken: l.primary.gesture.token,
	}
	if e.Kind == platform.PointerDown || e.Kind == platform.PointerUp || e.Kind == platform.PointerCancel {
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

func (l *interactionLedger) armCapture(id string, btn platform.MouseButton, hasBtn bool, start Point) gestureToken {
	slot := l.ensurePrimarySlot()
	l.normalUp = normalUpState{}
	l.nextToken++
	tok := l.nextToken
	suppress := slot.gesture.suppressPress
	linkID, linkAt := slot.gesture.linkPressID, slot.gesture.linkPressAt
	slot.gesture = gestureState{
		token:         tok,
		id:            id,
		kind:          gestureUIControl,
		triggerBtn:    btn,
		hasTrigger:    hasBtn,
		dragStarted:   true,
		dragStart:     start,
		suppressPress: suppress,
		linkPressID:   linkID,
		linkPressAt:   linkAt,
	}
	return tok
}

func (l *interactionLedger) clearDragStarted(tok gestureToken) {
	if tok != 0 && l.primary.gesture.token == tok {
		l.primary.gesture.dragStarted = false
	}
}

func (w *windowRuntime) aliveInFrame(f *frame) bool {
	return w != nil && !w.closed && !w.hidden && !w.frozenTrayPanel() && !w.isModalBlocked() && w.presented == f
}

func (w *windowRuntime) aliveInFramePress(f *frame, btn platform.MouseButton, seq uint64) bool {
	return w.aliveInFrame(f) && w.interact.pressMatches(btn, seq)
}

func (w *windowRuntime) aliveInFrameLeftPress(f *frame, seq uint64) bool {
	return w.aliveInFrame(f) && w.interact.leftPressMatches(seq)
}

func (l *interactionLedger) bindSplitUnlock(tok gestureToken, st *splitState) {
	if tok == 0 || l.primary.gesture.token != tok {
		return
	}
	l.primary.gesture.kind = gestureSplit
	l.primary.gesture.unlock = gestureUnlock{
		kind:  unlockSplit,
		split: st,
	}
}

func (l *interactionLedger) bindTableUnlock(tok gestureToken, st *tableState) {
	if tok == 0 || l.primary.gesture.token != tok {
		return
	}
	l.primary.gesture.kind = gestureTable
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
		l.primary.gesture.kind = gestureRangeSlider
		l.primary.gesture.unlock = gestureUnlock{kind: unlockRangeSlider, slider: drag}
		return
	}
	l.primary.gesture.kind = gestureSlider
	l.primary.gesture.unlock = gestureUnlock{kind: unlockSlider, slider: drag}
}

func (l *interactionLedger) setHostHover(id string, st *hostState) {
	l.host.hoverID = id
	l.host.hoverSt = st
}

func (w *windowRuntime) canAcquireHostCapture(id string, st *hostState) bool {
	if id == "" || st == nil {
		return false
	}
	l := &w.interact
	if l.host.captureID == "" {
		return true
	}
	if l.host.captureID == id && l.host.captureSt == st {
		return true
	}
	if l.host.captureSt != nil && w.hosts != nil && w.hosts[l.host.captureID] == l.host.captureSt {
		return false
	}
	l.clearHostCapture()
	return true
}

func (l *interactionLedger) setHostCapture(id string, st *hostState, btn platform.MouseButton) {
	if l.host.captureID == id && l.host.captureSt == st && id != "" {
		l.host.buttons.set(btn)
	} else {
		l.host.captureID = id
		l.host.captureSt = st
		l.host.captureBtn = btn
		l.host.buttons = buttonBit(btn)
	}
	l.host.retainedID = ""
	l.host.retainedSt = nil
	l.host.retainedBtn = 0
	l.host.retainedMask = 0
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

// matchHostUp checks whether an incoming PointerUp/Cancel closes either an
// active forwarded host capture or a flush-abort retained release match.
func (l *interactionLedger) matchHostUp(btn platform.MouseButton) (id string, st *hostState, shouldForward bool, matched bool) {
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

// canContinueGesture reports whether a gesture token is still authorized to
// deliver subsequent updates or end notifications (including normalUp).
func (w *windowRuntime) canContinueGesture(tok gestureToken) bool {
	if w == nil || tok == 0 || w.closed || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() {
		return false
	}
	if w.interact.primary.gesture.token == tok {
		return true
	}
	return w.interact.normalUp.active && w.interact.normalUp.token == tok && w.interact.primary.gesture.token == 0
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
		st.setPressed(false)
		st.clearSliderDrag()
	}
}

func (w *windowRuntime) unlockGestureMemory(id string, cancelState *elemState, u gestureUnlock, tok gestureToken) bool {
	if st := w.states[id]; st != nil {
		st.setPressed(false)
		switch u.kind {
		case unlockSlider, unlockRangeSlider:
			if u.slider != nil && st.comp == u.slider {
				st.clearSliderDrag()
			}
		default:
			st.clearSliderDrag()
		}
	} else if cancelState != nil {
		cancelState.setPressed(false)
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

func (w *windowRuntime) endSelectingInternal(id string) (needDirty bool) {
	w.interact.selectUnit = selectUnit{}
	w.interact.areaDrag = areaSelectionDrag{}
	if id != "" && w.interact.lastSelectingDirty(w, id) {
		return true
	}
	return false
}

func (l *interactionLedger) lastSelectingDirty(w *windowRuntime, id string) bool {
	return w.lastTextInput.active && w.lastTextInput.selecting && w.lastTextInput.id == id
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
			st.setDragOver(false)
		}
	}
	d.scroll, d.velocity = "", 0
	if !d.external {
		if st := w.states[d.src]; st != nil {
			st.setDragging(false)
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
			st.setHovered(false)
		}
	}
	w.interact.hover.chain = nil
	return chain
}

func (w *windowRuntime) freezeHoverLeaves(chain []string) []frozenPointerLeave {
	if len(chain) == 0 || w.presented == nil {
		return nil
	}
	var baseTheme *Theme
	if w.app != nil {
		baseTheme = w.app.theme
	}
	var out []frozenPointerLeave
	for _, id := range chain {
		if n := w.presented.byID.get(id); n != nil && n.onPointerLeave != nil {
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

func (w *windowRuntime) dispatchFrozenHoverLeaves(leaves []frozenPointerLeave, trayCloseGen uint64) {
	deferLeave := trayCloseGen == 0 && w.commitPhaseKind() == phaseInternal
	for _, lv := range leaves {
		if w.closed || (trayCloseGen != 0 && !w.trayPanelClosingGen(trayCloseGen)) {
			return
		}
		if lv.onLeave == nil {
			continue
		}
		if deferLeave {
			w.postCommit = append(w.postCommit, postCommitEvent{
				kind:     postCommitPointerLeave,
				id:       lv.id,
				owner:    lv.owner,
				dir:      lv.dir,
				th:       lv.th,
				onSimple: lv.onLeave,
			})
			continue
		}
		lv.onLeave(w.targetContextDir(lv.owner, lv.dir, lv.th))
		if w.closed {
			return
		}
		w.afterHandler(lv.owner, causeEvent, lv.id)
		if w.closed || (trayCloseGen != 0 && !w.trayPanelClosingGen(trayCloseGen)) {
			return
		}
	}
}

func (w *windowRuntime) freezeDragEndForUnlock(id string, gs gestureState, prevFrame *frame, cancelState *elemState, reqDisabled bool) (frozenDragEnd, bool) {
	if id == "" || !gs.dragStarted {
		return frozenDragEnd{}, false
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
				if hasEnd {
					var owner View
					var dir LayoutDirection
					var th *Theme
					if prevFrame != nil {
						if old := prevFrame.byID.get(id); old != nil {
							if reqDisabled && old.disabled {
								return frozenDragEnd{}, false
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
					}, true
				}
			}
		}
	case unlockSlider:
		if gs.unlock.slider != nil && gs.unlock.slider.token == gs.token {
			var owner View
			var dir LayoutDirection
			var th *Theme
			if prevFrame != nil {
				if old := prevFrame.byID.get(id); old != nil {
					if reqDisabled && old.disabled {
						return frozenDragEnd{}, false
					}
					owner, dir, th = old.owner, old.ts.layoutDirection, w.nodeTheme(old)
				}
			}
			return frozenDragEnd{
				kind:         frozenDragSlider,
				id:           id,
				owner:        owner,
				dir:          dir,
				th:           th,
				sliderValues: gs.unlock.slider.values,
				onSliderEnd:  gs.unlock.slider.onEndSingle,
			}, true
		}
	case unlockRangeSlider:
		if gs.unlock.slider != nil && gs.unlock.slider.token == gs.token {
			var owner View
			var dir LayoutDirection
			var th *Theme
			if prevFrame != nil {
				if old := prevFrame.byID.get(id); old != nil {
					if reqDisabled && old.disabled {
						return frozenDragEnd{}, false
					}
					owner, dir, th = old.owner, old.ts.layoutDirection, w.nodeTheme(old)
				}
			}
			return frozenDragEnd{
				kind:         frozenDragRangeSlider,
				id:           id,
				owner:        owner,
				dir:          dir,
				th:           th,
				sliderValues: gs.unlock.slider.values,
				onRangeEnd:   gs.unlock.slider.onEndRange,
			}, true
		}
	case unlockTable:
		if gs.unlock.table != nil && gs.unlock.table.drag.token == gs.token {
			return frozenDragEnd{kind: frozenDragTable, id: id}, false
		}
	}
	if prevFrame == nil {
		return frozenDragEnd{}, false
	}
	old := prevFrame.byID.get(id)
	if old == nil || old.onDrag == nil || (reqDisabled && old.disabled) {
		return frozenDragEnd{}, false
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
	}, true
}

// beginNormalUp transitions the active primary gesture from live capture into
// the unlocked normalUp holder inside Stage 1 before any DragEnd callback runs.
func (w *windowRuntime) beginNormalUp() (id string, gs gestureState, needDirty bool) {
	gs = w.interact.primary.gesture
	id = gs.id
	if id == "" {
		return "", gestureState{}, false
	}
	// Snapshot control session state before clearing live capture/locks.
	up := normalUpState{
		active:      true,
		dragStarted: gs.dragStarted,
		token:       gs.token,
		id:          id,
		kind:        gs.kind,
		dragStart:   gs.dragStart,
	}
	switch gs.unlock.kind {
	case unlockSplit:
		if gs.unlock.split != nil && gs.unlock.split.drag.token == gs.token {
			up.split = gs.unlock.split.drag
			up.hasSplit = true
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
		st.setPressed(false)
	}
	if w.endSelectingInternal(id) {
		needDirty = true
	}
	w.interact.primary.gesture = gestureState{}
	w.interact.normalUp = up
	return id, gs, needDirty
}

func (w *windowRuntime) finishNormalUp(tok gestureToken) {
	if w.interact.normalUp.active && (tok == 0 || w.interact.normalUp.token == tok) {
		w.interact.normalUp = normalUpState{}
	}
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

func (l *interactionLedger) normalUpDragStarted(tok gestureToken) bool {
	return l.normalUp.active && (tok == 0 || l.normalUp.token == tok) && l.normalUp.dragStarted
}

func (w *windowRuntime) clearTitleBarGesture() {
	if w != nil && w.titleBar != nil {
		w.titleBar.moveArmed = false
		w.titleBar.movePressSeq = 0
		w.titleBar.firstPress = time.Time{}
	}
}

// isHostForwardCandidate reports without querying the platform whether n is an
// eligible live composited host candidate for Stage 1 retirement bookkeeping.
func (w *windowRuntime) isHostForwardCandidate(n *node) bool {
	if n == nil || n.kind != kindWebView || n.disabled || n.isHidden() || n.wv == nil || n.wv.stopped {
		return false
	}
	if n.wv.spec.Mode != platform.HostLive || webDialogCard(n) != nil {
		return false
	}
	if w.presented != nil && w.presented.blocked(n) {
		return false
	}
	return w.hosts[n.id] != nil
}

func (w *windowRuntime) retirePrimaryGestureInternal(plan *teardownPlan, freeze, reqDisabled, trackPaint bool) {
	gs := w.interact.primary.gesture
	if gs.id == "" {
		return
	}
	if freeze {
		if frozen, ok := w.freezeDragEndForUnlock(gs.id, gs, w.presented, nil, reqDisabled); ok {
			plan.dragEnd = frozen
			plan.hasDragEnd = true
		}
	}
	if w.endSelectingInternal(gs.id) {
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

func (w *windowRuntime) retireCompositionInternal(plan *teardownPlan) {
	if w.composing {
		fn := w.focusedNode()
		if w.isHostForwardCandidate(fn) {
			plan.hostCompositionID = fn.id
			plan.hostCompositionSt = w.hosts[fn.id]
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
	if st != nil && w.hosts[id] == st {
		plan.hostLeaveID = id
		plan.hostLeaveSt = st
	}
}

// retireAllInternal executes strictly callback-free, outbound-free, and
// frame-schedule-free Stage 1 retirement for teardown boundaries.
func (w *windowRuntime) retireAllInternal(reason retireReason) teardownPlan {
	var plan teardownPlan
	w.cancelTextClickInternal()

	switch reason {
	case retireCompletionReplace:
		// Clear only pressed capture owned by the replaced completion list.
		w.retirePrimaryGestureInternal(&plan, false, false, true)
		return plan

	case retireTitleBarTakeover:
		w.clearTitleBarGesture()
		if w.interact.scroll.id != "" {
			w.interact.scroll = scrollbarDragState{}
		}
		leave, dragDirty := w.retireDragInternal(true, true)
		plan.dragLeave = leave
		if dragDirty {
			plan.needDirty = true
		}
		w.retirePrimaryGestureInternal(&plan, false, false, true)
		w.interact.normalUp = normalUpState{}
		return plan

	case retireDeactivate:
		w.interact.areaDrag = areaSelectionDrag{}
		w.interact.wheelScrolled = false
		w.clearTitleBarGesture()
		return plan
	}

	// Common transient pointer state resets.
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
	w.interact.normalUp = normalUpState{}

	if reason == retireModalBlock || reason == retireClose || reason == retireHide {
		w.clearTitleBarGesture()
	}

	switch reason {
	case retireModalBlock:
		w.retireCompositionInternal(&plan)
		w.interact.pointerIn = false
		leave, dragDirty := w.retireDragInternal(true, true)
		plan.dragLeave = leave
		if dragDirty {
			plan.needDirty = true
		}
		if w.interact.host.captureID != "" {
			id, st, btns, btn := w.interact.host.captureID, w.interact.host.captureSt, w.interact.host.buttons, w.interact.host.captureBtn
			w.interact.clearHostCapture()
			w.interact.clearHostRetained()
			if btns == 0 {
				btns = buttonBit(btn)
			}
			if st == nil {
				st = w.hosts[id]
			}
			if st != nil && w.hosts[id] == st {
				var x, y float32
				if w.presented != nil {
					if n := w.presented.byID.get(id); n != nil && n.wv != nil {
						x, y = hostLocalPoint(n, w.interact.pointerPos)
					}
				}
				plan.hostRelease = hostReleasePlan{id: id, st: st, buttons: btns, x: x, y: y}
			}
		} else {
			w.interact.clearHostRetained()
		}
		w.retireHostHoverInternal(&plan)
		w.retirePrimaryGestureInternal(&plan, true, false, true)
		hoverLeft := w.retireHoverInternal()
		plan.hoverLeft = hoverLeft
		plan.frozenHoverLeaves = w.freezeHoverLeaves(hoverLeft)
		w.interact.primary.pressSeq = 0

	case retireTrayFreeze:
		w.retireCompositionInternal(&plan)
		w.interact.pointerIn = false
		w.interact.clearHostCapture()
		w.interact.clearHostRetained()
		w.retireHostHoverInternal(&plan)
		leave, dragDirty := w.retireDragInternal(true, true)
		plan.dragLeave = leave
		if dragDirty {
			plan.needDirty = true
		}
		w.retirePrimaryGestureInternal(&plan, true, true, true)
		hoverLeft := w.retireHoverInternal()
		plan.hoverLeft = hoverLeft
		plan.frozenHoverLeaves = w.freezeHoverLeaves(hoverLeft)
		w.interact.primary.pressSeq = 0

	case retireHide:
		inFlush := w.interact.inputCtx.inFlush
		w.interact.pointerIn = false
		w.interact.host.hoverID = ""
		w.interact.host.hoverSt = nil
		d := w.interact.dnd
		freezeLeave := d != nil && (d.external || !inFlush)
		leave, dragDirty := w.retireDragInternal(false, freezeLeave)
		plan.dragLeave = leave
		if dragDirty {
			plan.needDirty = true
		}
		// Host capture: retain only non-trigger physically held keys during flush-abort.
		if w.interact.host.captureID != "" {
			slot := &w.interact.primary
			var triggerMask buttonMask
			if w.interact.inputCtx.hasTrigger {
				triggerMask = buttonBit(w.interact.inputCtx.triggerBtn)
			}
			btns := w.interact.host.buttons
			if btns == 0 {
				btns = buttonBit(w.interact.host.captureBtn)
			}
			keepMask := btns & slot.downButtons &^ triggerMask
			if inFlush && keepMask != 0 {
				w.interact.host.retainedID = w.interact.host.captureID
				w.interact.host.retainedSt = w.interact.host.captureSt
				w.interact.host.retainedBtn = firstButtonInMask(keepMask)
				w.interact.host.retainedMask = keepMask
				w.interact.clearHostCapture()
			} else {
				w.interact.clearHostCapture()
				w.interact.clearHostRetained()
			}
		} else if !inFlush {
			w.interact.clearHostRetained()
		}
		w.retirePrimaryGestureInternal(&plan, false, false, true)
		plan.hoverLeft = w.retireHoverInternal()
		w.interact.primary.pressSeq = 0

	case retireClose:
		w.clearComposition()
		w.interact.pointerIn = false
		w.interact.clearAllHostSessions()
		freezeLeave := w.app == nil || !w.app.inShutdown
		leave, dragDirty := w.retireDragInternal(false, freezeLeave)
		plan.dragLeave = leave
		if dragDirty {
			plan.needDirty = true
		}
		w.retirePrimaryGestureInternal(&plan, false, false, false)
		w.retireHoverInternal()
		w.interact.primary.downButtons = 0
		w.interact.primary.pressSeq = 0
		w.interact.normalUp = normalUpState{}
	}
	return plan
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

// applyTeardownPaintAndDirty executes Stage 2 deferred pure-paint / dirty scheduling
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

func (w *windowRuntime) dispatchFrozenDragEnd(frozen frozenDragEnd, trayCloseGen uint64, stopIfHidden bool) {
	if w.closed || (trayCloseGen != 0 && !w.trayPanelClosingGen(trayCloseGen)) || (stopIfHidden && (w.hidden || w.frozenTrayPanel())) {
		return
	}
	cx := w.targetContextDir(frozen.owner, frozen.dir, frozen.th)
	switch frozen.kind {
	case frozenDragSplit:
		for i, p := range frozen.splitPanes {
			if p == nil {
				continue
			}
			if w.closed || (trayCloseGen != 0 && !w.trayPanelClosingGen(trayCloseGen)) || (stopIfHidden && (w.hidden || w.frozenTrayPanel())) {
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
		// Stage 1 unlocked ts.drag cleanly; cancelled table resize does not recalculate.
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
