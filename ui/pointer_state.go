package ui

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type touchBatchState struct {
	active    bool
	primaryID int
}

type pointerDispatchState struct {
	active        bool
	window        *windowRuntime
	pointerID     int
	sessionID     uint64
	phase         PointerPhase
	targetID      string
	triggerButton PointerButton
}

type activePointer struct {
	sessionID uint64
	id        int
	typ       PointerType
	primary   bool
	buttons   PointerButtons

	startPos      Point
	lastPos       Point
	lastMods      Modifiers
	lastTime      time.Time
	pressure      float32
	tiltX, tiltY  float32
	twist         float32
	contactWidth  float32
	contactHeight float32
	eraser        bool

	downChain         []string
	ownerID           string
	ownerButton       PointerButton
	explicitCaptureID string
	explicitButton    PointerButton
	dragOwnerID       string
	dragStarted       bool

	middlePressID string
	linkPressID   string
	linkPressAt   Point
	suppressPress bool
	titleBarMove  bool
	scrollDragID  string
	scrollGrab    float32
	scrollDragX   bool

	hostCaptureID string
	hostButtons   PointerButtons

	touchEntered bool
	touchInside  bool
}

func (p *activePointer) clone() activePointer {
	c := *p
	c.downChain = slices.Clone(p.downChain)
	return c
}

func (p *activePointer) hoverEligible() bool {
	return p.typ != PointerTouch
}

func (p *activePointer) snapshot() pointerSnapshot {
	return pointerSnapshot{
		id:            p.id,
		typ:           p.typ,
		primary:       p.primary,
		buttons:       p.buttons,
		mods:          p.lastMods,
		at:            p.lastTime,
		pressure:      p.pressure,
		tiltX:         p.tiltX,
		tiltY:         p.tiltY,
		twist:         p.twist,
		contactWidth:  p.contactWidth,
		contactHeight: p.contactHeight,
		eraser:        p.eraser,
	}
}

func (p *activePointer) snapshotFromPlatformAxes(e platform.PointerEvent, pos Point) {
	p.lastPos = pos
	p.lastMods = Modifiers(e.Mods)
	p.lastTime = e.Time
	p.pressure = e.Pressure
	p.tiltX = e.TiltX
	p.tiltY = e.TiltY
	p.twist = e.Twist
	p.contactWidth = e.ContactWidth
	p.contactHeight = e.ContactHeight
	p.eraser = e.Eraser
}

func (p *activePointer) primaryActiveButton() PointerButton {
	if p.explicitButton != PointerButtonNone {
		return p.explicitButton
	}
	if p.ownerButton != PointerButtonNone {
		return p.ownerButton
	}
	return lowestPressedButton(p.buttons)
}

func lowestPressedButton(b PointerButtons) PointerButton {
	for _, btn := range [...]PointerButton{
		PointerButtonPrimary,
		PointerButtonSecondary,
		PointerButtonMiddle,
		PointerButtonBack,
		PointerButtonForward,
	} {
		if b.Has(btn) {
			return btn
		}
	}
	return PointerButtonNone
}

func (p *activePointer) isIdle() bool {
	return p.buttons == 0 &&
		p.ownerID == "" &&
		p.explicitCaptureID == "" &&
		!p.dragStarted &&
		p.dragOwnerID == "" &&
		p.middlePressID == "" &&
		p.scrollDragID == "" &&
		p.hostCaptureID == "" &&
		p.hostButtons == 0 &&
		!p.titleBarMove &&
		!p.touchEntered
}

func (p *activePointer) hasTouchActiveOn(id string) bool {
	if id == "" || p.typ != PointerTouch || !p.touchInside {
		return false
	}
	if p.explicitCaptureID == id && p.buttons != 0 {
		return true
	}
	return p.ownerID == id && p.ownerButton != PointerButtonNone && p.buttons.Has(p.ownerButton)
}

func (w *windowRuntime) findPointerIndex(id int) int {
	for i := range w.pointers {
		if w.pointers[i].id == id {
			return i
		}
	}
	return -1
}

func (w *windowRuntime) findPointer(id int) *activePointer {
	if idx := w.findPointerIndex(id); idx >= 0 {
		return &w.pointers[idx]
	}
	return nil
}

func (w *windowRuntime) findPointerBySession(sess uint64) *activePointer {
	if sess == 0 {
		return nil
	}
	for i := range w.pointers {
		if w.pointers[i].sessionID == sess {
			return &w.pointers[i]
		}
	}
	return nil
}

func (w *windowRuntime) removePointerIndex(idx int) {
	n := len(w.pointers) - 1
	if idx < n {
		w.pointers[idx] = w.pointers[n]
	}
	w.pointers[n] = activePointer{}
	w.pointers = w.pointers[:n]
}

func (w *windowRuntime) compactPointers() {
	anyTouch := false
	for i := 0; i < len(w.pointers); {
		if w.pointers[i].isIdle() {
			w.removePointerIndex(i)
			continue
		}
		if w.pointers[i].typ == PointerTouch {
			anyTouch = true
		}
		i++
	}
	if !anyTouch {
		w.touchBatch = touchBatchState{}
	}
}

func (w *windowRuntime) syncTouchBatch() {
	for i := range w.pointers {
		if w.pointers[i].typ == PointerTouch {
			return
		}
	}
	w.touchBatch = touchBatchState{}
}

func (w *windowRuntime) normalizedPointerIdentity(e platform.PointerEvent) (id int, typ PointerType, primary bool) {
	typ = PointerType(e.Type)
	if typ == PointerMouse {
		return 0, PointerMouse, true
	}
	id = e.PointerID
	if p := w.findPointer(id); p != nil {
		return id, p.typ, p.primary
	}
	if typ == PointerTouch {
		if e.Phase == platform.PointerDown {
			if !w.touchBatch.active {
				w.touchBatch = touchBatchState{active: true, primaryID: id}
				return id, typ, true
			}
			return id, typ, false
		}
		return id, typ, w.touchBatch.active && w.touchBatch.primaryID == id
	}
	return id, typ, e.Primary
}

func (w *windowRuntime) allocatePointer(id int, typ PointerType, primary bool, pos Point, e platform.PointerEvent) *activePointer {
	if p := w.findPointer(id); p != nil {
		return p
	}
	w.nextPointerSession++
	ap := activePointer{
		sessionID: w.nextPointerSession,
		id:        id,
		typ:       typ,
		primary:   primary,
		startPos:  pos,
	}
	ap.snapshotFromPlatformAxes(e, pos)
	w.pointers = append(w.pointers, ap)
	return &w.pointers[len(w.pointers)-1]
}

func (w *windowRuntime) pointerInterrupted(f *frame) bool {
	return w.closed || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() || w.presented != f
}

func (w *windowRuntime) pointerSessionAlive(f *frame, sessID uint64) bool {
	if w.pointerInterrupted(f) {
		return false
	}
	return sessID == 0 || w.findPointerBySession(sessID) != nil
}

func (w *windowRuntime) hasCaptureOn(id string) bool {
	if id == "" {
		return false
	}
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.ownerID == id || p.explicitCaptureID == id {
			return true
		}
	}
	return false
}

func (w *windowRuntime) hasOwnerCapture(id string) bool {
	if id == "" {
		return false
	}
	for i := range w.pointers {
		if w.pointers[i].ownerID == id {
			return true
		}
	}
	return false
}

func (w *windowRuntime) activeCaptureID() string {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.explicitCaptureID != "" {
			return p.explicitCaptureID
		}
		if p.ownerID != "" {
			return p.ownerID
		}
	}
	return ""
}

func (w *windowRuntime) activeExplicitCapture(id int) string {
	if p := w.findPointer(id); p != nil {
		return p.explicitCaptureID
	}
	return ""
}

func (w *windowRuntime) hasAnyExplicitCapture() bool {
	for i := range w.pointers {
		if w.pointers[i].explicitCaptureID != "" {
			return true
		}
	}
	return false
}

func (w *windowRuntime) hasBuiltInOwner(id string, excludePointerID int) bool {
	if id == "" {
		return false
	}
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.id == excludePointerID {
			continue
		}
		if p.ownerID == id || p.dragOwnerID == id {
			return true
		}
	}
	return false
}

func (w *windowRuntime) hasHostCapture() bool {
	return w.activeHostCaptureID() != ""
}

func (w *windowRuntime) hasHostCaptureOn(id string) bool {
	if id == "" {
		return false
	}
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.hostCaptureID == id && p.hostButtons != 0 {
			return true
		}
	}
	return false
}

func (w *windowRuntime) activeHostCaptureID() string {
	for i := range w.pointers {
		if id := w.pointers[i].hostCaptureID; id != "" {
			return id
		}
	}
	return ""
}

func (w *windowRuntime) activeHoverHostCaptureID() string {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.hoverEligible() && p.hostCaptureID != "" {
			return p.hostCaptureID
		}
	}
	return ""
}

func (w *windowRuntime) hasAnyCapture() bool {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.ownerID != "" || p.explicitCaptureID != "" || p.hostCaptureID != "" || p.scrollDragID != "" {
			return true
		}
	}
	return false
}

func (w *windowRuntime) hasHoverCapture() bool {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.hoverEligible() && (p.ownerID != "" || p.explicitCaptureID != "" || p.hostCaptureID != "" || p.scrollDragID != "") {
			return true
		}
	}
	return false
}

func (w *windowRuntime) hasScrollDrag() bool {
	id, _, _ := w.scrollDragTarget()
	return id != ""
}

func (w *windowRuntime) hasHoverScrollDrag() bool {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.hoverEligible() && p.scrollDragID != "" {
			return true
		}
	}
	return false
}

func clonePointers(src []activePointer) []activePointer {
	if len(src) == 0 {
		return nil
	}
	out := make([]activePointer, len(src))
	for i := range src {
		out[i] = src[i].clone()
	}
	return out
}

func (w *windowRuntime) scrollDragTarget() (id string, horizontal bool, grab float32) {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.scrollDragID != "" {
			return p.scrollDragID, p.scrollDragX, p.scrollGrab
		}
	}
	return "", false, 0
}

func (w *windowRuntime) clearScrollDragTarget() {
	for i := range w.pointers {
		w.pointers[i].scrollDragID = ""
		w.pointers[i].scrollDragX = false
		w.pointers[i].scrollGrab = 0
	}
	w.compactPointers()
}

func (w *windowRuntime) touchActive(id string) bool {
	if id == "" {
		return false
	}
	for i := range w.pointers {
		if w.pointers[i].hasTouchActiveOn(id) {
			return true
		}
	}
	return false
}

func (w *windowRuntime) syncPressedState(id string, pressStyleHint bool) {
	if id == "" {
		return
	}
	pressed := w.hasCaptureOn(id)
	st := w.states[id]
	if pressed && st == nil && pressStyleHint {
		st = w.state(id)
	}
	if st == nil || !st.setPressed(pressed) {
		return
	}
	if pressStyleHint {
		w.markPaintState(id)
	} else if n := w.presentedNode(id); n.pressStyle() {
		w.markPaintState(id)
	}
}

func (w *windowRuntime) clearCaptureStateIfUnowned(id string) {
	if id == "" || w.hasCaptureOn(id) {
		return
	}
	w.clearCaptureState(id)
}

func (w *windowRuntime) clearCaptureStateIfSession(id string, retiredSess uint64) {
	if id == "" || w.hasCaptureOn(id) {
		return
	}
	if retiredSess != 0 {
		for i := range w.pointers {
			p := &w.pointers[i]
			if p.sessionID != retiredSess && (p.ownerID == id || p.explicitCaptureID == id || p.dragOwnerID == id) {
				return
			}
		}
	}
	w.clearCaptureState(id)
}

func (w *windowRuntime) capturePointer(id string, pointerID int) bool {
	d := &w.pointerDispatch
	if !d.active || d.window != w || w.closed || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() {
		return false
	}
	if d.pointerID != pointerID || (d.phase != PointerDown && d.phase != PointerMove) {
		return false
	}
	if id != d.targetID || w.presented == nil {
		return false
	}
	p := w.findPointerBySession(d.sessionID)
	if p == nil || p.id != pointerID || p.buttons == 0 {
		return false
	}
	n := w.presented.byID.get(id)
	if n == nil || n.disabled || n.isHidden() || n.isBusy() || w.presented.blocked(n) {
		return false
	}
	if p.explicitCaptureID != "" {
		return p.explicitCaptureID == id
	}
	p.explicitCaptureID = id
	p.explicitButton = d.triggerButton
	if p.explicitButton == PointerButtonNone {
		p.explicitButton = lowestPressedButton(p.buttons)
	}
	// Release any armed unarmed DnD owned by this pointer once explicit capture begins.
	if w.dnd != nil && !w.dnd.active && !w.dnd.external && w.dnd.pointerID == p.id {
		w.dnd = nil
	}
	// Update touch Inside flag so ActiveStyle tracks explicit capture bounds cleanly.
	if p.typ == PointerTouch {
		wasInside := p.touchInside
		hit := w.presented.hitTest(p.lastPos)
		nowInside := hit != nil && w.presented.contains(n, hit)
		p.touchInside = nowInside
		if wasInside != nowInside && n.pressStyle() {
			if st := w.states[id]; st != nil {
				st.changed(statePress)
			}
			w.markPaintState(id)
		}
	}
	if p.hoverEligible() && w.hostHover != "" && w.hostHover != id {
		w.leaveHostHover(platform.Modifiers(w.pointerMods))
	}
	w.syncPressedState(id, n.pressStyle())
	return true
}

func (w *windowRuntime) releasePointerCapture(id string, pointerID int) {
	if w.closed || id == "" {
		return
	}
	idx := w.findPointerIndex(pointerID)
	if idx < 0 {
		return
	}
	p := &w.pointers[idx]
	if p.explicitCaptureID != id {
		return
	}
	p.explicitCaptureID = ""
	p.explicitButton = PointerButtonNone
	if p.typ == PointerTouch {
		if owner := p.ownerID; owner != "" {
			if on := w.presentedNode(owner); on != nil {
				hit := w.presented.hitTest(p.lastPos)
				p.touchInside = hit != nil && w.presented.contains(on, hit)
			} else {
				p.touchInside = false
			}
		} else {
			p.touchInside = false
		}
	}
	w.syncPressedState(id, false)
	w.compactPointers()
}

func (w *windowRuntime) updateTouchInside(f *frame, p *activePointer, pos Point) {
	if p.typ != PointerTouch {
		return
	}
	targetID := p.explicitCaptureID
	if targetID == "" {
		targetID = p.ownerID
	}
	var inside bool
	var targetNode *node
	if targetID != "" && f != nil {
		targetNode = f.byID.get(targetID)
		if targetNode != nil && !targetNode.disabled && !targetNode.isHidden() && !f.blocked(targetNode) {
			hit := f.hitTest(pos)
			inside = hit != nil && f.contains(targetNode, hit)
		}
	}
	if p.touchInside == inside {
		return
	}
	p.touchInside = inside
	if targetID != "" && targetNode != nil && targetNode.pressStyle() {
		if st := w.states[targetID]; st != nil {
			st.changed(statePress)
		}
		w.markPaintState(targetID)
	}
}

type retiredPointer struct {
	pointer activePointer
}

func (w *windowRuntime) clearMiddlePress(pointerID int) {
	if p := w.findPointer(pointerID); p != nil {
		p.middlePressID = ""
		w.compactPointers()
	}
}

func (w *windowRuntime) cancelPointerForDragTakeover(pointerID int, pos Point) {
	idx := w.findPointerIndex(pointerID)
	if idx < 0 {
		return
	}
	p := &w.pointers[idx]
	rp := p.clone()
	rp.buttons = 0
	oldOwner := p.ownerID
	oldExplicit := p.explicitCaptureID
	p.ownerID = ""
	p.ownerButton = PointerButtonNone
	p.explicitCaptureID = ""
	p.explicitButton = PointerButtonNone
	p.dragStarted = false
	p.dragOwnerID = ""
	p.middlePressID = ""
	p.linkPressID = ""
	p.suppressPress = false
	p.touchEntered = false
	p.touchInside = false
	p.downChain = nil
	if oldOwner != "" {
		w.endSelecting(oldOwner)
		w.syncPressedState(oldOwner, false)
		w.clearCaptureStateIfSession(oldOwner, p.sessionID)
	}
	if oldExplicit != "" && oldExplicit != oldOwner {
		w.syncPressedState(oldExplicit, false)
		w.clearCaptureStateIfSession(oldExplicit, p.sessionID)
	}
	rp.lastPos = pos
	w.dispatchRetiredPointerCallbacks(rp, nil, false)
}

func (w *windowRuntime) activeHoverExplicitCaptureID() string {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.hoverEligible() && p.explicitCaptureID != "" {
			return p.explicitCaptureID
		}
	}
	return ""
}

func (w *windowRuntime) ensureDownPointer(id int, typ PointerType, primary bool, pos Point, e platform.PointerEvent, downChain []string) *activePointer {
	btn := PointerButton(e.Button)
	btnMask := pointerButtonMask(btn) | PointerButtons(e.Buttons)
	if p := w.findPointer(id); p != nil {
		p.buttons |= btnMask
		p.snapshotFromPlatformAxes(e, pos)
		if len(p.downChain) == 0 && len(downChain) > 0 {
			p.downChain = downChain
		}
		if p.startPos == (Point{}) && p.ownerID == "" && !p.dragStarted {
			p.startPos = pos
		}
		if p.typ == PointerTouch && !w.touchBatch.active {
			w.touchBatch = touchBatchState{active: true, primaryID: id}
		}
		return p
	}
	w.nextPointerSession++
	ap := activePointer{
		sessionID: w.nextPointerSession,
		id:        id,
		typ:       typ,
		primary:   primary,
		buttons:   btnMask,
		startPos:  pos,
		downChain: downChain,
	}
	ap.snapshotFromPlatformAxes(e, pos)
	w.pointers = append(w.pointers, ap)
	if typ == PointerTouch && !w.touchBatch.active {
		w.touchBatch = touchBatchState{active: true, primaryID: id}
	}
	return &w.pointers[len(w.pointers)-1]
}

func (w *windowRuntime) updateHoverSnap(pid int, typ PointerType, primary bool, e platform.PointerEvent) pointerSnapshot {
	var held PointerButtons
	if p := w.findPointer(pid); p != nil {
		held = p.buttons
	}
	btns := held | PointerButtons(e.Buttons)
	if e.Phase == platform.PointerDown {
		btns |= pointerButtonMask(PointerButton(e.Button))
	} else if e.Phase == platform.PointerUp {
		btns &^= pointerButtonMask(PointerButton(e.Button))
	} else if e.Phase == platform.PointerCancel {
		btns = 0
	}
	snap := snapshotFromPlatform(e, pid, typ, primary, btns)
	w.hoverSnap = snap
	return snap
}

func (w *windowRuntime) currentPointerSnap(pid int, typ PointerType, primary bool, e platform.PointerEvent) pointerSnapshot {
	var held PointerButtons
	if p := w.findPointer(pid); p != nil {
		held = p.buttons
	}
	btns := held | PointerButtons(e.Buttons)
	if e.Phase == platform.PointerDown {
		btns |= pointerButtonMask(PointerButton(e.Button))
	} else if e.Phase == platform.PointerUp {
		btns &^= pointerButtonMask(PointerButton(e.Button))
	} else if e.Phase == platform.PointerCancel {
		btns = 0
	}
	return snapshotFromPlatform(e, pid, typ, primary, btns)
}

func collectChainIDs(f *frame, hit *node) []string {
	var chain []string
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if n.id != "" {
			chain = append(chain, n.id)
		}
	}
	return chain
}

func (w *windowRuntime) assignOwnerPress(ptr *activePointer, n *node, btn PointerButton) {
	w.areaDrag = areaSelectionDrag{}
	ptr.ownerID = n.id
	ptr.ownerButton = btn
	if ptr.typ == PointerTouch {
		ptr.touchInside = true
	}
	w.syncPressedState(n.id, n.pressStyle())
}

func (w *windowRuntime) capturePress(n *node) {
	if n == nil || n.id == "" {
		return
	}
	pos := Point{}
	if w.presented != nil {
		pos = w.presented.windowBounds(n).Center()
	}
	ev := platform.PointerEvent{Phase: platform.PointerDown, Primary: true, Button: platform.PointerButtonPrimary, X: pos.X, Y: pos.Y}
	ptr := w.ensureDownPointer(0, PointerMouse, true, pos, ev, collectChainIDs(w.presented, n))
	w.assignOwnerPress(ptr, n, PointerButtonPrimary)
}

func (w *windowRuntime) hasValidExplicitCapture(f *frame, p *activePointer) bool {
	if f == nil || p == nil || p.explicitCaptureID == "" {
		return false
	}
	n := f.byID.get(p.explicitCaptureID)
	return n != nil && !n.disabled && !n.isHidden() && !f.blocked(n)
}

func (w *windowRuntime) clearSplitDragFor(dragID string, frames ...*frame) {
	if dragID == "" {
		return
	}
	for _, fr := range frames {
		if fr == nil {
			continue
		}
		if n := fr.byID.get(dragID); n != nil && n.slider != nil && n.slider.splitState != nil {
			n.slider.splitState.resetDragFor(n.slider.splitDividerID)
			return
		}
	}
	if w.presented != nil {
		if n := w.presented.byID.get(dragID); n != nil && n.slider != nil && n.slider.splitState != nil {
			n.slider.splitState.resetDragFor(n.slider.splitDividerID)
		}
	}
}

func (w *windowRuntime) captureCancelElemState(id string) *elemState {
	if id == "" {
		return nil
	}
	return w.states[id]
}

func (w *windowRuntime) releasePress(endSelection bool) string {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.ownerID == "" {
			continue
		}
		id := p.ownerID
		p.ownerID = ""
		p.ownerButton = PointerButtonNone
		if did := p.dragOwnerID; did != "" {
			p.dragStarted = false
			p.dragOwnerID = ""
			w.clearSplitDragFor(did)
		}
		p.buttons &^= PointerButtonsPrimary
		if endSelection {
			w.endSelecting(id)
		}
		w.syncPressedState(id, false)
		w.compactPointers()
		return id
	}
	return ""
}

func (w *windowRuntime) dragWithStart(n *node, phase DragPhase, p, start Point, typ PointerType) {
	f := w.presented
	l, s := f.local(n, p), n.localSize(f.scale)
	n.onDrag(w.nodeContext(n), DragEvent{
		Phase: phase, Type: typ,
		X: p.X, Y: p.Y, DX: p.X - start.X, DY: p.Y - start.Y,
		LocalX: l.X, LocalY: l.Y, Width: s.Width, Height: s.Height,
	})
	w.afterHandler(n.owner, causeEvent, n.id)
}

func (w *windowRuntime) scrollbarDragOwnedByOther(id string, pid int) bool {
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.id != pid && p.scrollDragID == id {
			return true
		}
	}
	return false
}

func (w *windowRuntime) setTouchEnteredChain(f *frame, sessID uint64, snap pointerSnapshot, chain []string, pos Point) bool {
	for i := len(chain) - 1; i >= 0; i-- {
		if !w.pointerSessionAlive(f, sessID) {
			return false
		}
		cid := chain[i]
		n := f.byID.get(cid)
		if n == nil || n.disabled || n.isHidden() || f.blocked(n) || n.pointer == nil || n.pointer.onEnter == nil {
			continue
		}
		ev := snap.uiEvent(f, n, PointerEnter, PointerButtonNone, snap.buttons, pos)
		n.pointer.onEnter(w.nodeContext(n), ev)
		w.afterHandler(n.owner, causeEvent, n.id)
		if !w.pointerSessionAlive(f, sessID) {
			return false
		}
	}
	return true
}

func (w *windowRuntime) pinExplicitCaptureHoverByID(f *frame, ec string, p Point) {
	if f == nil || ec == "" {
		return
	}
	n := f.byID.get(ec)
	if n == nil {
		return
	}
	w.setHoverChain(collectChainIDs(f, n))
	w.updateCursor(f, n)
}

func (w *windowRuntime) commitPointers(prev, f *frame, cancelStates map[string]*elemState) {
	canDeliver := !w.closed && !w.hidden && !w.frozenTrayPanel()
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.middlePressID != "" {
			if n := f.byID.get(p.middlePressID); n == nil || n.disabled || n.isHidden() || n.isBusy() || n.onMiddle == nil {
				p.middlePressID = ""
			}
		}
		if p.scrollDragID != "" {
			if w.scrollbarTargetFor(f, p.scrollDragID, p.scrollDragX).id == "" {
				p.scrollDragID = ""
				p.scrollDragX = false
			}
		}
		if p.hostCaptureID != "" {
			hn := f.byID.get(p.hostCaptureID)
			if hn == nil || w.compositedHostForwarder(hn) == nil || w.webViewHost(hn) == nil {
				if cancel, ok := w.captureHostCancel(p, false); ok && canDeliver {
					// If commit reaches here with an invalidated host capture (e.g. modified mid-commit),
					// still clean fields without leaving a stale active capture.
					_ = cancel
				}
			}
		}

		pos := p.lastPos

		explicitID := p.explicitCaptureID
		explicitInvalid := false
		if explicitID != "" {
			if n := f.byID.get(explicitID); n == nil || n.disabled || n.isHidden() || n.isBusy() || f.blocked(n) || n.pointer == nil {
				explicitInvalid = true
			}
		}
		ownerInvalid := false
		if p.ownerID != "" {
			var oldOwner *node
			if prev != nil {
				oldOwner = prev.byID.get(p.ownerID)
			}
			n := f.byID.get(p.ownerID)
			if n == nil || n.disabled || n.isHidden() || n.isBusy() || f.blocked(n) || (oldOwner != nil && sliderDragKind(oldOwner) != sliderDragKind(n)) {
				ownerInvalid = true
			} else if n.onDrag == nil && !p.dragStarted {
				if st := w.states[p.ownerID]; st != nil {
					st.clearSliderDrag()
				}
			}
		}
		dragInvalid := false
		if p.dragStarted && p.dragOwnerID != "" {
			var oldDrag *node
			if prev != nil {
				oldDrag = prev.byID.get(p.dragOwnerID)
			}
			dn := f.byID.get(p.dragOwnerID)
			if dn == nil || dn.disabled || dn.isHidden() || dn.isBusy() || f.blocked(dn) || dn.onDrag == nil || (oldDrag != nil && sliderDragKind(oldDrag) != sliderDragKind(dn)) {
				dragInvalid = true
			}
		}
		touchChainInvalid := false
		if p.ownerID == "" && explicitID == "" && p.typ == PointerTouch && len(p.downChain) > 0 {
			if n := f.byID.get(p.downChain[0]); n == nil || n.disabled || n.isHidden() || n.isBusy() || f.blocked(n) {
				touchChainInvalid = true
			}
		}

		if !explicitInvalid && !ownerInvalid && !dragInvalid && !touchChainInvalid {
			continue
		}

		snap := p.snapshot()
		snap.buttons = 0

		if explicitInvalid || ((ownerInvalid || dragInvalid) && explicitID != "") {
			p.explicitCaptureID = ""
			p.explicitButton = PointerButtonNone
			w.syncPressedState(explicitID, false)
			if canDeliver {
				var old *node
				var geomFrame *frame
				var th *Theme
				var dir LayoutDirection
				if prev != nil {
					old = prev.byID.get(explicitID)
				}
				if old != nil {
					geomFrame, th, dir = prev, w.nodeTheme(old), old.ts.layoutDirection
				} else if cur := f.byID.get(explicitID); cur != nil {
					old, geomFrame, th, dir = cur, f, w.nodeTheme(cur), cur.ts.layoutDirection
				}
				if old != nil && old.pointer != nil && old.pointer.onCancel != nil {
					w.postCommit = append(w.postCommit, postCommitEvent{
						kind:        postCommitPointerCancel,
						id:          explicitID,
						pointerSess: p.sessionID,
						pointerList: []postCommitPointerTarget{{
							id:          explicitID,
							owner:       old.owner,
							dir:         dir,
							th:          th,
							cancelState: cancelStates[explicitID],
							pointerEv:   snap.uiEvent(geomFrame, old, PointerCancel, PointerButtonNone, 0, pos),
							onCancel:    old.pointer.onCancel,
						}},
					})
				}
			}
			w.clearCaptureStateIfSession(explicitID, p.sessionID)
		}

		if ownerInvalid || dragInvalid || touchChainInvalid || (explicitInvalid && p.ownerID != "") {
			oldOwnerID := p.ownerID
			p.ownerID = ""
			p.ownerButton = PointerButtonNone
			p.linkPressID = ""
			p.suppressPress = false
			if oldOwnerID != "" {
				w.syncPressedState(oldOwnerID, false)
			}
			if canDeliver && explicitID == "" {
				var targets []postCommitPointerTarget
				for _, cid := range p.downChain {
					var cn *node
					var geomFrame *frame
					var cth *Theme
					if prev != nil {
						if oldc := prev.byID.get(cid); oldc != nil {
							cn, geomFrame, cth = oldc, prev, w.nodeTheme(oldc)
						}
					}
					if cn == nil {
						if cur := f.byID.get(cid); cur != nil && !cur.disabled && !cur.isHidden() && !f.blocked(cur) {
							cn, geomFrame, cth = cur, f, w.nodeTheme(cur)
						}
					}
					if cn != nil && cn.pointer != nil && cn.pointer.onCancel != nil {
						targets = append(targets, postCommitPointerTarget{
							id:          cid,
							owner:       cn.owner,
							dir:         cn.ts.layoutDirection,
							th:          cth,
							cancelState: cancelStates[cid],
							pointerEv:   snap.uiEvent(geomFrame, cn, PointerCancel, PointerButtonNone, 0, pos),
							onCancel:    cn.pointer.onCancel,
						})
					}
				}
				if len(targets) > 0 {
					w.postCommit = append(w.postCommit, postCommitEvent{
						kind:        postCommitPointerCancel,
						id:          oldOwnerID,
						pointerSess: p.sessionID,
						pointerList: targets,
					})
				}
			}
			if oldOwnerID != "" && (!p.dragStarted || p.dragOwnerID != oldOwnerID) {
				w.clearCaptureStateIfSession(oldOwnerID, p.sessionID)
			}
		}

		if p.dragStarted && (ownerInvalid || dragInvalid || explicitInvalid) {
			dragID := p.dragOwnerID
			p.dragStarted = false
			p.dragOwnerID = ""
			w.clearSplitDragFor(dragID, prev, f)
			var old *node
			if prev != nil {
				old = prev.byID.get(dragID)
			}
			w.syncPressedState(dragID, false)
			if old != nil && old.onDrag != nil && canDeliver {
				local := prev.local(old, pos)
				size := old.localSize(prev.scale)
				w.postCommit = append(w.postCommit, postCommitEvent{
					kind:        postCommitDragCancel,
					id:          dragID,
					owner:       old.owner,
					dir:         old.ts.layoutDirection,
					th:          w.nodeTheme(old),
					cancelState: cancelStates[dragID],
					pointerSess: p.sessionID,
					onDrag:      old.onDrag,
					drag: DragEvent{
						Phase:  DragCancel,
						Type:   p.typ,
						X:      pos.X,
						Y:      pos.Y,
						DX:     pos.X - p.startPos.X,
						DY:     pos.Y - p.startPos.Y,
						LocalX: local.X,
						LocalY: local.Y,
						Width:  size.Width,
						Height: size.Height,
					},
				})
			} else {
				w.clearCaptureStateIfSession(dragID, p.sessionID)
			}
		}

		if p.typ == PointerTouch && p.touchEntered && (explicitInvalid || ownerInvalid || dragInvalid || touchChainInvalid) {
			p.touchEntered = false
			if canDeliver {
				for _, cid := range p.downChain {
					var cn *node
					var geomFrame *frame
					var cth *Theme
					if prev != nil {
						if oldc := prev.byID.get(cid); oldc != nil {
							cn, geomFrame, cth = oldc, prev, w.nodeTheme(oldc)
						}
					}
					if cn == nil {
						if cur := f.byID.get(cid); cur != nil {
							cn, geomFrame, cth = cur, f, w.nodeTheme(cur)
						}
					}
					if cn != nil && cn.pointer != nil && cn.pointer.onLeave != nil {
						w.postCommit = append(w.postCommit, postCommitEvent{
							kind:        postCommitPointerLeave,
							id:          cid,
							owner:       cn.owner,
							dir:         cn.ts.layoutDirection,
							th:          cth,
							cancelState: cancelStates[cid],
							pointerEv:   snap.uiEvent(geomFrame, cn, PointerLeave, PointerButtonNone, 0, pos),
							onPointer:   cn.pointer.onLeave,
						})
					}
				}
			}
			p.downChain = nil
		}
	}
	w.compactPointers()
}

func (w *windowRuntime) dispatchRetiredPointers(retired []retiredPointer, canContinue func() bool, ignoreHidden bool) {
	for i := range retired {
		if canContinue != nil && !canContinue() {
			return
		}
		w.dispatchRetiredPointerCallbacks(retired[i].pointer, canContinue, ignoreHidden)
		if canContinue != nil && !canContinue() {
			return
		}
	}
}

func (w *windowRuntime) dispatchRetiredPointerCallbacks(rp activePointer, canContinue func() bool, ignoreHidden bool) {
	defer func() {
		w.clearCaptureStateIfSession(rp.dragOwnerID, rp.sessionID)
		w.clearCaptureStateIfSession(rp.ownerID, rp.sessionID)
		w.clearCaptureStateIfSession(rp.explicitCaptureID, rp.sessionID)
	}()
	snap := rp.snapshot()
	snap.buttons = 0
	f := w.presented
	activeUI := f != nil && !w.closed && (ignoreHidden || (!w.hidden && !w.frozenTrayPanel()))
	if activeUI {
		if rp.explicitCaptureID != "" {
			if n := f.byID.get(rp.explicitCaptureID); n != nil && n.pointer != nil && n.pointer.onCancel != nil && !n.disabled && !n.isHidden() && !f.blocked(n) {
				ev := snap.uiEvent(f, n, PointerCancel, PointerButtonNone, 0, rp.lastPos)
				if n.pointer.onCancel(w.nodeContext(n), ev) {
					w.afterHandler(n.owner, causeEvent, n.id)
				}
				if w.closed || (canContinue != nil && !canContinue()) {
					return
				}
			}
		} else {
			for _, cid := range rp.downChain {
				if n := f.byID.get(cid); n != nil && n.pointer != nil && n.pointer.onCancel != nil && !n.disabled && !n.isHidden() && !f.blocked(n) {
					ev := snap.uiEvent(f, n, PointerCancel, PointerButtonNone, 0, rp.lastPos)
					if n.pointer.onCancel(w.nodeContext(n), ev) {
						w.afterHandler(n.owner, causeEvent, n.id)
						break
					}
					if w.closed || (canContinue != nil && !canContinue()) {
						return
					}
				}
				if canContinue == nil && w.closed {
					return
				}
			}
		}
	}
	if w.closed || (canContinue != nil && !canContinue()) {
		return
	}
	if rp.dragStarted && rp.dragOwnerID != "" && w.presented != nil && (ignoreHidden || (!w.hidden && !w.frozenTrayPanel())) {
		if dn := w.presented.byID.get(rp.dragOwnerID); dn != nil && dn.onDrag != nil && !dn.disabled {
			w.dragWithStart(dn, DragCancel, rp.lastPos, rp.startPos, rp.typ)
			if w.closed || (canContinue != nil && !canContinue()) {
				return
			}
		}
	}
	if rp.typ == PointerTouch && rp.touchEntered && w.presented != nil && !w.closed && (ignoreHidden || (!w.hidden && !w.frozenTrayPanel())) {
		f = w.presented
		for _, cid := range rp.downChain {
			if n := f.byID.get(cid); n != nil && n.pointer != nil && n.pointer.onLeave != nil {
				ev := snap.uiEvent(f, n, PointerLeave, PointerButtonNone, 0, rp.lastPos)
				n.pointer.onLeave(w.nodeContext(n), ev)
				w.afterHandler(n.owner, causeEvent, n.id)
				if w.closed || (canContinue != nil && !canContinue()) {
					return
				}
			}
		}
	}
}

func (w *windowRuntime) canDeliverCancelCallbacks() bool {
	return !w.producingFrame && !w.building && w.commitPhase == phaseIdle && !w.drainingInterrupts && !w.frozenTrayPanel()
}

func (w *windowRuntime) canContinueRetiredInterrupt() bool {
	return !w.isClosingOrClosed() && !w.frozenTrayPanel()
}

func (w *windowRuntime) hasPendingHideFinish() bool {
	for _, b := range w.pendingInterrupts {
		if b.hasHideFinish && b.hideGeneration == w.hideGeneration {
			return true
		}
	}
	return false
}

type pointerInterruptBatch struct {
	dragLeave       *postCommitEvent
	hostCancels     []pendingHostPointer
	retired         []retiredInterrupt
	forClose        bool
	hasHideFinish   bool
	hideGeneration  uint64
	hideCascadeKids bool
}

type retiredInterrupt struct {
	sessionID         uint64
	explicitCaptureID string
	ownerID           string
	dragOwnerID       string
	cancelTargets     []postCommitPointerTarget
	dragCancel        *postCommitEvent
	touchLeaves       []postCommitPointerTarget
}

func (w *windowRuntime) freezeRetiredInterrupt(rp activePointer) (retiredInterrupt, bool) {
	hasWork := rp.explicitCaptureID != "" || len(rp.downChain) > 0 || (rp.dragStarted && rp.dragOwnerID != "") || (rp.typ == PointerTouch && rp.touchEntered)
	if !hasWork {
		return retiredInterrupt{}, false
	}
	out := retiredInterrupt{
		sessionID:         rp.sessionID,
		explicitCaptureID: rp.explicitCaptureID,
		ownerID:           rp.ownerID,
		dragOwnerID:       rp.dragOwnerID,
	}
	f := w.presented
	if f == nil {
		return out, true
	}
	snap := rp.snapshot()
	snap.buttons = 0
	pos := rp.lastPos
	addCancelTarget := func(cid string) {
		n := f.byID.get(cid)
		if n == nil || n.pointer == nil || n.pointer.onCancel == nil || n.disabled || n.isHidden() || f.blocked(n) {
			return
		}
		out.cancelTargets = append(out.cancelTargets, postCommitPointerTarget{
			id:          cid,
			owner:       n.owner,
			dir:         n.ts.layoutDirection,
			th:          w.nodeTheme(n),
			cancelState: w.captureCancelElemState(cid),
			pointerEv:   snap.uiEvent(f, n, PointerCancel, PointerButtonNone, 0, pos),
			onCancel:    n.pointer.onCancel,
		})
	}
	if rp.explicitCaptureID != "" {
		addCancelTarget(rp.explicitCaptureID)
	} else {
		for _, cid := range rp.downChain {
			addCancelTarget(cid)
		}
	}
	if rp.dragStarted && rp.dragOwnerID != "" {
		if dn := f.byID.get(rp.dragOwnerID); dn != nil && dn.onDrag != nil && !dn.disabled {
			local, size := f.local(dn, pos), dn.localSize(f.scale)
			out.dragCancel = &postCommitEvent{
				kind:        postCommitDragCancel,
				id:          dn.id,
				owner:       dn.owner,
				dir:         dn.ts.layoutDirection,
				th:          w.nodeTheme(dn),
				cancelState: w.captureCancelElemState(dn.id),
				pointerSess: rp.sessionID,
				onDrag:      dn.onDrag,
				drag: DragEvent{
					Phase:  DragCancel,
					Type:   rp.typ,
					X:      pos.X,
					Y:      pos.Y,
					DX:     pos.X - rp.startPos.X,
					DY:     pos.Y - rp.startPos.Y,
					LocalX: local.X,
					LocalY: local.Y,
					Width:  size.Width,
					Height: size.Height,
				},
			}
		}
	}
	if rp.typ == PointerTouch && rp.touchEntered {
		for _, cid := range rp.downChain {
			n := f.byID.get(cid)
			if n == nil || n.pointer == nil || n.pointer.onLeave == nil {
				continue
			}
			out.touchLeaves = append(out.touchLeaves, postCommitPointerTarget{
				id:          cid,
				owner:       n.owner,
				dir:         n.ts.layoutDirection,
				th:          w.nodeTheme(n),
				cancelState: w.captureCancelElemState(cid),
				pointerEv:   snap.uiEvent(f, n, PointerLeave, PointerButtonNone, 0, pos),
				onLeave:     n.pointer.onLeave,
			})
		}
	}
	return out, true
}

// tearDownPointerInterrupt atomically strips all active pointer, drag, scroll,
// title-bar, and host captures before any reentrant user or host callback runs.
func (w *windowRuntime) tearDownPointerInterrupt(forClose bool) *pointerInterruptBatch {
	batch := &pointerInterruptBatch{forClose: forClose}
	if w.dnd != nil && w.dnd.active {
		batch.dragLeave = w.captureActiveDragLeave()
	}
	for i := range w.pointers {
		if cancel, ok := w.captureHostCancel(&w.pointers[i], true); ok {
			batch.hostCancels = append(batch.hostCancels, cancel)
		}
	}
	w.clearScrollDragTarget()
	w.resetTitleBarPress()
	retired := w.retireAllPointers()
	for i := range retired {
		p := &retired[i].pointer
		w.clearSplitDragFor(p.dragOwnerID)
		if snap, ok := w.freezeRetiredInterrupt(*p); ok {
			batch.retired = append(batch.retired, snap)
		}
	}
	if w.clearDragInternalState(true) {
		w.markDirty()
	}
	return batch
}

func (w *windowRuntime) enqueueAndDrainInterrupt(batch *pointerInterruptBatch) {
	if batch == nil {
		return
	}
	w.pendingInterrupts = append(w.pendingInterrupts, batch)
	if w.canDeliverCancelCallbacks() {
		w.drainPointerInterrupts()
	}
}

func (w *windowRuntime) drainPointerInterrupts() {
	if !w.canDeliverCancelCallbacks() {
		return
	}
	if len(w.pendingInterrupts) == 0 && len(w.deferredPointerInputs) == 0 {
		return
	}
	w.drainingInterrupts = true
	defer func() {
		w.drainingInterrupts = false
	}()
	for len(w.pendingInterrupts) > 0 || len(w.deferredPointerInputs) > 0 {
		if len(w.pendingInterrupts) > 0 {
			batch := w.pendingInterrupts[0]
			w.pendingInterrupts[0] = nil
			w.pendingInterrupts = w.pendingInterrupts[1:]
			if len(w.pendingInterrupts) == 0 {
				w.pendingInterrupts = nil
			}
			w.dispatchInterruptBatch(batch)
			continue
		}
		w.drainingInterrupts = false
		queued := w.deferredPointerInputs
		w.deferredPointerInputs = nil
		for i, ev := range queued {
			if w.closed || w.presented == nil {
				break
			}
			if w.drainingInterrupts || len(w.pendingInterrupts) > 0 {
				w.deferredPointerInputs = append(w.deferredPointerInputs, queued[i:]...)
				break
			}
			if (w.hidden || w.frozenTrayPanel()) && ev.Phase != platform.PointerUp && ev.Phase != platform.PointerCancel {
				continue
			}
			w.pointer(ev)
		}
		if len(w.pendingInterrupts) == 0 {
			break
		}
		w.drainingInterrupts = true
	}
}

func (w *windowRuntime) dispatchInterruptBatch(batch *pointerInterruptBatch) {
	if batch == nil {
		return
	}
	canContinue := w.canContinueRetiredInterrupt
	if batch.forClose {
		canContinue = func() bool { return !w.closed }
	}
	if batch.dragLeave != nil && canContinue() {
		w.dispatchFrozenDragLeave(*batch.dragLeave)
	}
	if len(batch.hostCancels) > 0 && canContinue() {
		w.dispatchHostPointerCancels(batch.hostCancels, nil)
		if !w.pointerIn && w.hostHover != "" && !w.hasHostCapture() && canContinue() && !batch.hasHideFinish {
			w.leaveHostHover(0)
		}
	}
	for i := range batch.retired {
		if !canContinue() {
			break
		}
		w.dispatchRetiredInterrupt(batch.retired[i], canContinue)
	}
	if batch.hasHideFinish {
		w.finishHideVisibility(batch.hideGeneration, batch.hideCascadeKids)
	}
}

func (w *windowRuntime) dispatchRetiredInterrupt(r retiredInterrupt, canContinue func() bool) {
	defer func() {
		if w.closed {
			return
		}
		w.clearCaptureStateIfSession(r.dragOwnerID, r.sessionID)
		w.clearCaptureStateIfSession(r.ownerID, r.sessionID)
		w.clearCaptureStateIfSession(r.explicitCaptureID, r.sessionID)
	}()
	for _, t := range r.cancelTargets {
		if !canContinue() {
			return
		}
		if t.onCancel == nil {
			continue
		}
		if t.cancelState != nil && w.states[t.id] == nil {
			t.cancelState.setPressed(false)
			w.states[t.id] = t.cancelState
		}
		consumed := t.onCancel(w.targetContextDir(t.owner, t.dir, t.th), t.pointerEv)
		if t.cancelState != nil && w.states[t.id] == t.cancelState {
			delete(w.states, t.id)
		}
		if consumed {
			w.afterHandler(t.owner, causeEvent, t.id)
			break
		}
	}
	if !canContinue() {
		return
	}
	if ev := r.dragCancel; ev != nil && ev.onDrag != nil {
		if ev.cancelState != nil && w.states[ev.id] == nil {
			ev.cancelState.setPressed(false)
			w.states[ev.id] = ev.cancelState
		}
		ev.onDrag(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.drag)
		if ev.cancelState != nil && w.states[ev.id] == ev.cancelState {
			delete(w.states, ev.id)
		}
		w.afterHandler(ev.owner, causeEvent, ev.id)
		if !canContinue() {
			return
		}
	}
	for _, t := range r.touchLeaves {
		if !canContinue() {
			return
		}
		if t.onLeave == nil {
			continue
		}
		if t.cancelState != nil && w.states[t.id] == nil {
			t.cancelState.setPressed(false)
			w.states[t.id] = t.cancelState
		}
		t.onLeave(w.targetContextDir(t.owner, t.dir, t.th), t.pointerEv)
		if t.cancelState != nil && w.states[t.id] == t.cancelState {
			delete(w.states, t.id)
		}
		w.afterHandler(t.owner, causeEvent, t.id)
	}
}

// cancelPressCapturesForHide silently clears UI press/explicit/drag captures
// when hiding during an aborted discrete-input flush while preserving native
// host capture and primary-held DnD for the upcoming release.
func (w *windowRuntime) cancelPressCapturesForHide() {
	for i := range w.pointers {
		p := &w.pointers[i]
		p.buttons &= p.hostButtons
		p.scrollDragID = ""
		p.scrollDragX = false
		p.scrollGrab = 0
		p.linkPressID = ""
		p.suppressPress = false
		p.middlePressID = ""
		p.titleBarMove = false
		p.touchEntered = false
		p.touchInside = false
		p.downChain = nil
		if p.dragOwnerID != "" {
			did := p.dragOwnerID
			p.dragStarted = false
			p.dragOwnerID = ""
			w.syncPressedState(did, false)
			w.clearSplitDragFor(did)
			w.clearCaptureStateIfSession(did, p.sessionID)
		}
		if p.explicitCaptureID != "" {
			eid := p.explicitCaptureID
			p.explicitCaptureID = ""
			p.explicitButton = PointerButtonNone
			w.syncPressedState(eid, false)
			w.clearCaptureStateIfSession(eid, p.sessionID)
		}
		if p.ownerID != "" {
			oid := p.ownerID
			p.ownerID = ""
			p.ownerButton = PointerButtonNone
			w.endSelecting(oid)
			w.syncPressedState(oid, false)
			w.clearCaptureStateIfSession(oid, p.sessionID)
		}
	}
	w.pointerDispatch = pointerDispatchState{}
	w.compactPointers()
}

// clearSilentStateBeforeShow silently removes any residual DnD or host capture
// retained by an earlier flush-abort hide before the window becomes visible again.
func (w *windowRuntime) clearSilentStateBeforeShow() {
	if w.dnd != nil {
		w.endDrag(false)
	}
	if len(w.pointers) == 0 {
		return
	}
	for i := range w.pointers {
		p := &w.pointers[i]
		p.buttons = 0
		p.hostCaptureID = ""
		p.hostButtons = 0
	}
	w.compactPointers()
}

func (w *windowRuntime) retirePointer(id int) (retiredPointer, bool) {
	idx := w.findPointerIndex(id)
	if idx < 0 {
		return retiredPointer{}, false
	}
	rp := w.pointers[idx].clone()
	w.removePointerIndex(idx)
	w.syncTouchBatch()
	if w.pointerDispatch.active && w.pointerDispatch.pointerID == id {
		w.pointerDispatch = pointerDispatchState{}
	}
	rp.buttons = 0
	if rp.ownerID != "" {
		w.endSelecting(rp.ownerID)
		w.syncPressedState(rp.ownerID, false)
		w.clearCaptureStateIfSession(rp.ownerID, rp.sessionID)
	}
	if rp.dragOwnerID != "" {
		if rp.dragOwnerID != rp.ownerID {
			w.syncPressedState(rp.dragOwnerID, false)
		}
		w.clearSplitDragFor(rp.dragOwnerID)
		w.clearCaptureStateIfSession(rp.dragOwnerID, rp.sessionID)
	}
	if rp.explicitCaptureID != "" {
		w.syncPressedState(rp.explicitCaptureID, false)
		w.clearCaptureStateIfSession(rp.explicitCaptureID, rp.sessionID)
	}
	return retiredPointer{pointer: rp}, true
}

func (w *windowRuntime) retireAllPointers() []retiredPointer {
	if len(w.pointers) == 0 {
		w.touchBatch = touchBatchState{}
		w.pointerDispatch = pointerDispatchState{}
		return nil
	}
	retired := make([]retiredPointer, len(w.pointers))
	for i := range w.pointers {
		retired[i] = retiredPointer{pointer: w.pointers[i]}
	}
	clear(w.pointers)
	w.pointers = w.pointers[:0]
	w.touchBatch = touchBatchState{}
	w.pointerDispatch = pointerDispatchState{}
	for i := range retired {
		p := &retired[i].pointer
		p.buttons = 0
		if p.ownerID != "" {
			w.endSelecting(p.ownerID)
			w.syncPressedState(p.ownerID, false)
			w.clearCaptureStateIfSession(p.ownerID, p.sessionID)
		}
		if p.dragOwnerID != "" && p.dragOwnerID != p.ownerID {
			w.syncPressedState(p.dragOwnerID, false)
			w.clearCaptureStateIfSession(p.dragOwnerID, p.sessionID)
		}
		if p.explicitCaptureID != "" {
			w.syncPressedState(p.explicitCaptureID, false)
			w.clearCaptureStateIfSession(p.explicitCaptureID, p.sessionID)
		}
	}
	return retired
}

// cancelCapturesMatching cancels active captures targeting matching element IDs
// without delivering pointer release or click callbacks (e.g. replaced editor completions).
func (w *windowRuntime) cancelCapturesMatching(match func(string) bool) {
	if len(w.pointers) == 0 {
		return
	}
	for i := range w.pointers {
		p := &w.pointers[i]
		if p.explicitCaptureID != "" && match(p.explicitCaptureID) {
			id := p.explicitCaptureID
			p.explicitCaptureID = ""
			p.explicitButton = PointerButtonNone
			w.syncPressedState(id, false)
			w.clearCaptureStateIfSession(id, p.sessionID)
		}
		if p.ownerID != "" && match(p.ownerID) {
			id := p.ownerID
			did := p.dragOwnerID
			p.ownerID = ""
			p.ownerButton = PointerButtonNone
			p.dragStarted = false
			p.dragOwnerID = ""
			p.linkPressID = ""
			w.endSelecting(id)
			w.syncPressedState(id, false)
			w.clearSplitDragFor(did)
			w.clearCaptureStateIfSession(id, p.sessionID)
		}
		if p.middlePressID != "" && match(p.middlePressID) {
			p.middlePressID = ""
		}
		if p.scrollDragID != "" && match(p.scrollDragID) {
			p.scrollDragID = ""
			p.scrollDragX = false
		}
	}
	w.compactPointers()
}
