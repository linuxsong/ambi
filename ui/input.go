package ui

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// hitBy reports whether p is on the visible part of n (any of its hit
// rectangles for links), following n's rounded outer contour when rounded.
func (n *node) hitBy(p Point) bool {
	if n.kind == kindWebView && n.wv != nil && n.wv.spec.Mode == platform.HostLive {
		// The spec is in window coordinates, p in n's space.
		d, spec := n.wv.shift, n.wv.spec
		p.X, p.Y = p.X+d.X, p.Y+d.Y
		if !fromPlatformRect(spec.Clip).Contains(p) {
			return false
		}
		if n.style.radii == ([4]float32{}) {
			return true
		}
		// The live host may also be translated by a layout animation.
		box := n.contentBox()
		return n.hitInnerRounded(Point{box.X + (p.X - spec.Rect.X), box.Y + (p.Y - spec.Rect.Y)})
	}
	if n.hits == nil {
		if !n.bounds.Intersect(n.clip).Contains(p) {
			return false
		}
		if n.style.radii != ([4]float32{}) {
			return n.hitOuterRounded(p)
		}
		return true
	}
	for _, r := range n.hits {
		if r.Intersect(n.clip).Contains(p) {
			if n.style.radii != ([4]float32{}) {
				return n.hitOuterRounded(p)
			}
			return true
		}
	}
	return false
}

// blocked reports whether n is outside the shown modal scope. Toasts
// and window control buttons remain reachable while a modal is open.
func (f *frame) blocked(n *node) bool {
	return f.modal != nil && n != nil && !f.contains(f.modal, n) && !f.inToast(n) && f.windowControlButton(n) == nil
}

// target returns the nearest ancestor of hit (inclusive) matching ok, or nil
// if a disabled node blocks the path first. The search stops at the root
// of an anchored layer: a press on a menu's padding or separator does not
// reach the element the menu was declared in.
func target(f *frame, hit *node, ok func(*node) bool) *node {
	for n := hit; n != nil; n = f.parent(n) {
		// Anonymous buttons and checkboxes still own their hit area.
		if n.disabled && n.interactive() && (n.id != "" || n.role == RoleButton || n.role == RoleCheckbox) {
			return nil
		}
		if ok(n) {
			return n
		}
		if n.isBusy() || n.layer != nil || n.kind == kindWebView {
			return nil
		}
	}
	return nil
}

func rawPointerID(e platform.PointerEvent) int {
	if PointerType(e.Type) == PointerMouse {
		return 0
	}
	return e.PointerID
}

func (w *windowRuntime) pointer(e platform.PointerEvent) {
	if w.presented == nil || w.closed {
		return
	}
	if w.drainingInterrupts {
		w.deferredPointerInputs = append(w.deferredPointerInputs, e)
		return
	}
	if e.Phase == platform.PointerCancel {
		pid, _, _ := w.normalizedPointerIdentity(e)
		w.pointerCancel(pid, e)
		return
	}
	if e.Phase == platform.PointerDown || e.Phase == platform.PointerUp {
		var up *discretePendingRelease
		if e.Phase == platform.PointerUp {
			up = &discretePendingRelease{
				active: true,
				rawID:  rawPointerID(e),
				typ:    PointerType(e.Type),
				btn:    PointerButton(e.Button),
			}
		}
		marks, ok := w.prepareDiscreteInputFor(up)
		if !ok {
			if e.Phase == platform.PointerUp && !w.closed {
				pid, typ, primary := w.normalizedPointerIdentity(e)
				w.pointerUp(nil, Point{}, pid, typ, primary, typ != PointerTouch, pointerSnapshot{}, e, false)
			}
			return
		}
		defer w.markDiscreteInput(marks)
	}
	f := w.presented
	if f == nil || w.closed {
		return
	}
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		if e.Phase == platform.PointerDown && e.Button == platform.PointerButtonPrimary {
			w.bounceModalBlock(blocker, byFP)
		}
		return
	}
	pid, typ, primary := w.normalizedPointerIdentity(e)
	p := Point{e.X, e.Y}
	hoverEligible := typ != PointerTouch
	var snap pointerSnapshot
	if hoverEligible {
		w.pointerPos, w.pointerIn = p, e.Phase != platform.PointerLeave
		w.clearMovedMenuKeyAt(f, p, !w.pointerIn)
		snap = w.updateHoverSnap(pid, typ, primary, e)
	} else {
		snap = w.currentPointerSnap(pid, typ, primary, e)
	}
	w.pointerMods = Modifiers(e.Mods)
	defer func() { w.pointerMods = 0 }()
	if w.app.scrollbarPolicyKnown || f.autoHideScrollbars() {
		defer w.scrollbarPointerChanged(f)
	}
	switch e.Phase {
	case platform.PointerMove:
		w.pointerMove(f, p, pid, hoverEligible, snap, e)
	case platform.PointerDown:
		w.pointerDown(f, p, pid, typ, primary, hoverEligible, snap, e)
	case platform.PointerUp:
		w.pointerUp(f, p, pid, typ, primary, hoverEligible, snap, e, true)
	case platform.PointerLeave:
		if hoverEligible {
			if w.hostHover == "" || !w.hasHostCaptureOn(w.hostHover) {
				w.leaveHostHover(e.Mods)
			}
			w.setHoverChain(nil)
			w.scheduleTooltip("")
		}
	}
}

func (w *windowRuntime) pointerCancel(pid int, e platform.PointerEvent) {
	if pid == 0 && w.titleBar != nil {
		w.titleBar.moveArmed = false
	}
	if w.dnd != nil && !w.dnd.external && w.dnd.pointerID == pid {
		w.endDrag(!w.closed && !w.hidden && !w.frozenTrayPanel())
	}
	rp, ok := w.retirePointer(pid)
	if !ok {
		return
	}
	w.cancelTextClick()
	if rp.pointer.hostCaptureID != "" && !w.closed && w.hosts[rp.pointer.hostCaptureID] != nil && w.hostIsComposited(platform.HostWebView) {
		if fwd, ok := w.plat.(platform.HostInputForwarder); ok {
			snap := rp.pointer.snapshot()
			snap.buttons = 0
			ev := snap.toPlatform(platform.PointerCancel, platform.PointerButtonNone, rp.pointer.lastPos)
			if w.presented != nil {
				if hn := w.presented.byID.get(rp.pointer.hostCaptureID); hn != nil && hn.wv != nil {
					ev.X, ev.Y = hostLocalPoint(hn, rp.pointer.lastPos)
				}
			}
			fwd.HostPointer(rp.pointer.hostCaptureID, ev)
			if w.closed {
				return
			}
			if !w.pointerIn && w.hostHover == rp.pointer.hostCaptureID && !w.hasHostCapture() {
				w.leaveHostHover(e.Mods)
				if w.closed {
					return
				}
			}
		}
	}
	w.dispatchRetiredPointerCallbacks(rp.pointer, nil, false)
}

func (w *windowRuntime) pointerMove(f *frame, p Point, pid int, hoverEligible bool, snap pointerSnapshot, e platform.PointerEvent) {
	ptr := w.findPointer(pid)
	var sessID uint64
	if ptr != nil {
		ptr.snapshotFromPlatformAxes(e, p)
		if e.Buttons != 0 {
			ptr.buttons |= PointerButtons(e.Buttons)
		}
		snap = ptr.snapshot()
		sessID = ptr.sessionID
	}
	if c := &w.textClick; c.id != "" && c.stop == nil && w.beyondDragThreshold(Point{c.event.X, c.event.Y}, p) {
		w.cancelTextClick()
	}
	if ptr != nil && ptr.linkPressID != "" && w.beyondDragThreshold(ptr.linkPressAt, p) {
		ptr.linkPressID = ""
	}
	if w.moveFromTitleBar(pid, p) {
		return
	}
	if ptr != nil && ptr.scrollDragID != "" {
		if n := f.byID.get(ptr.scrollDragID); n != nil {
			w.dragScrollbarPtr(f, ptr, n, p)
		}
		return
	}
	if w.dragMove(pid, p) {
		return
	}
	if ptr != nil && ptr.explicitCaptureID != "" {
		w.updateTouchInside(f, ptr, p)
		if hoverEligible {
			w.pinExplicitCaptureHoverByID(f, ptr.explicitCaptureID, p)
			if !w.pointerSessionAlive(f, sessID) {
				return
			}
		}
		w.pointerMoved(f, snap, p)
		if !w.pointerSessionAlive(f, sessID) {
			return
		}
		w.updateActiveOwnerDrag(f, w.findPointerBySession(sessID), p)
		return
	}
	if ptr != nil && ptr.hostCaptureID != "" {
		if n := f.byID.get(ptr.hostCaptureID); n != nil && w.webViewHost(n) != nil {
			if fwd := w.compositedHostForwarder(n); fwd != nil {
				if hoverEligible {
					w.updateCursor(f, n)
				}
				if w.pointerInterrupted(f) || w.isModalBlocked() {
					return
				}
				local := e
				local.X, local.Y = hostLocalPoint(n, p)
				fwd.HostPointer(n.id, local)
				return
			}
		}
		w.invalidatePointerHostCapture(ptr)
		if w.pointerInterrupted(f) || (sessID != 0 && w.findPointerBySession(sessID) == nil) {
			return
		}
		ptr = w.findPointerBySession(sessID)
	}
	if ptr != nil && !hoverEligible {
		w.updateTouchInside(f, ptr, p)
		w.touchMoved(f, ptr, snap, p)
		if !w.pointerSessionAlive(f, sessID) {
			return
		}
		w.updateActiveOwnerDrag(f, w.findPointerBySession(sessID), p)
		return
	}
	if !hoverEligible {
		return
	}
	hit := w.updateHover(f, p)
	if w.pointerInterrupted(f) || (sessID != 0 && w.findPointerBySession(sessID) == nil) {
		return
	}
	if w.menuBarFocus != nil && (ptr == nil || ptr.ownerID == "") {
		w.hoverMenuBar(f, hit)
		if !w.pointerSessionAlive(f, sessID) {
			return
		}
	}
	consumed := w.pointerMoved(f, snap, p)
	if !w.pointerSessionAlive(f, sessID) {
		return
	}
	ptr = w.findPointerBySession(sessID)
	if ptr == nil || (ptr.ownerID == "" && ptr.explicitCaptureID == "") {
		if !consumed {
			if fwd := w.compositedHostForwarder(hit); fwd != nil && !w.isModalBlocked() {
				w.hostHover = hit.id
				local := e
				local.X, local.Y = hostLocalPoint(hit, p)
				fwd.HostPointer(hit.id, local)
			}
		}
		return
	}
	w.updateActiveOwnerDrag(f, ptr, p)
}

func (w *windowRuntime) touchMoved(f *frame, ptr *activePointer, snap pointerSnapshot, p Point) {
	sessID := ptr.sessionID
	for _, id := range ptr.downChain {
		if !w.pointerSessionAlive(f, sessID) {
			return
		}
		n := f.byID.get(id)
		if n == nil || n.pointer == nil || n.pointer.onMove == nil || n.disabled || n.isHidden() || f.blocked(n) {
			continue
		}
		ev := snap.uiEvent(f, n, PointerMove, PointerButtonNone, ptr.buttons, p)
		w.pointerDispatch = pointerDispatchState{
			active: true, window: w, pointerID: ptr.id, sessionID: sessID,
			phase: PointerMove, targetID: n.id, triggerButton: ptr.primaryActiveButton(),
		}
		consumed := n.pointer.onMove(w.nodeContext(n), ev)
		w.pointerDispatch = pointerDispatchState{}
		if consumed {
			w.afterHandler(n.owner, causeEvent, n.id)
			return
		}
	}
}

func (w *windowRuntime) updateActiveOwnerDrag(f *frame, ptr *activePointer, p Point) {
	if ptr == nil || ptr.ownerID == "" {
		return
	}
	n := f.byID.get(ptr.ownerID)
	if n == nil {
		return
	}
	if n.kind == kindTextField {
		at, auto := w.trackAreaSelection(n, p)
		w.fieldPointer(n, at, true)
		if ed := w.fieldEdit(n); ed != nil {
			if w.selectUnit.id == n.id {
				ed.extendUnit(w.selectUnit, ed.caret)
			}
			if !auto {
				w.requestAreaCaret(n, ed, 0)
			}
		}
	}
	if n.selectable && (w.textClick.id != n.id || w.textClick.stop != nil) {
		w.textPointer(n, p, true)
	}
	if ptr.dragStarted && ptr.dragOwnerID == n.id && n.onDrag != nil && !n.disabled {
		w.dragPtr(ptr, n, DragMove, p)
	}
}

func (w *windowRuntime) forwardHostPointerDown(ptr *activePointer, host *node, p Point, btn PointerButton, e platform.PointerEvent, updateButtons bool) bool {
	if ptr == nil || host == nil {
		return false
	}
	fwd := w.compositedHostForwarder(host)
	if fwd == nil || w.webViewHost(host) == nil {
		return false
	}
	mask := pointerButtonMask(btn)
	if mask == 0 {
		return false
	}
	if updateButtons {
		ptr.buttons |= mask | PointerButtons(e.Buttons)
		ptr.snapshotFromPlatformAxes(e, p)
	}
	w.hostHover = host.id
	ptr.hostCaptureID = host.id
	if ptr.hostButtons.Has(btn) {
		return true
	}
	ptr.hostButtons |= mask
	local := e
	local.X, local.Y = hostLocalPoint(host, p)
	local.Buttons = platform.PointerButtons(ptr.buttons)
	fwd.HostPointer(host.id, local)
	return true
}

func (w *windowRuntime) pointerDown(f *frame, p Point, pid int, typ PointerType, primary, hoverEligible bool, snap pointerSnapshot, e platform.PointerEvent) {
	w.cancelTextClick()
	btn := PointerButton(e.Button)
	primaryBtn := btn == PointerButtonPrimary
	existing := w.findPointer(pid)
	hasValidExplicitCapture := w.hasValidExplicitCapture(f, existing)
	if existing != nil && !hasValidExplicitCapture && existing.hostCaptureID != "" && existing.hostButtons != 0 {
		host := f.byID.get(existing.hostCaptureID)
		if host != nil && w.compositedHostForwarder(host) != nil && w.webViewHost(host) != nil {
			if pointerButtonMask(btn) != 0 {
				w.forwardHostPointerDown(existing, host, p, btn, e, true)
			}
			return
		}
		w.invalidatePointerHostCapture(existing)
		if w.pointerInterrupted(f) {
			return
		}
		f = w.presented
		if f == nil {
			return
		}
	}
	hit, region, regionNode := f.windowHit(p)
	if hoverEligible {
		if hasValidExplicitCapture {
			w.hideTooltip()
		} else {
			w.updateHoverHit(f, hit)
			if w.pointerInterrupted(f) {
				return
			}
		}
	}
	suppress := w.dismissLayers(hit, p, primaryBtn)
	if w.closed || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() || (w.presented != f && w.presented.blocked(hit)) {
		return
	}
	if w.presented != f {
		f = w.presented
		if f == nil {
			return
		}
		hit, region, regionNode = f.windowHit(p)
	}
	if w.titleBar != nil {
		if primaryBtn {
			w.titleBar.moveArmed = false
		}
		if region != windowDrag || suppress || !primaryBtn {
			w.titleBar.firstPress = time.Time{}
		}
	}
	// If this active pointer already holds an explicit capture (chorded secondary button press),
	// deliver Down directly to the capture holder without falling through to other elements.
	if existing := w.findPointer(pid); existing != nil && existing.explicitCaptureID != "" {
		existing.buttons |= pointerButtonMask(btn) | PointerButtons(e.Buttons)
		existing.snapshotFromPlatformAxes(e, p)
		sessID := existing.sessionID
		if n := f.byID.get(existing.explicitCaptureID); n != nil && !n.disabled && !n.isHidden() && !f.blocked(n) && n.pointer != nil && n.pointer.onDown != nil {
			ev := existing.snapshot().uiEvent(f, n, PointerDown, btn, existing.buttons, p)
			w.pointerDispatch = pointerDispatchState{
				active: true, window: w, pointerID: pid, sessionID: sessID,
				phase: PointerDown, targetID: n.id, triggerButton: btn,
			}
			consumed := n.pointer.onDown(w.nodeContext(n), ev)
			w.pointerDispatch = pointerDispatchState{}
			if consumed {
				w.afterHandler(n.owner, causeEvent, n.id)
			}
		}
		return
	}

	if region == windowControl {
		if primaryBtn && regionNode != nil && !w.hasBuiltInOwner(regionNode.id, pid) {
			w.cancelDrag()
			ptr := w.ensureDownPointer(pid, typ, primary, p, e, nil)
			w.assignOwnerPress(ptr, regionNode, btn)
		}
		return
	}
	if region == windowDrag && !suppress && primaryBtn {
		w.ensureDownPointer(pid, typ, primary, p, e, nil).titleBarMove = true
		w.titleBarPress(e, p, pid)
		return
	}
	if hit == nil {
		w.ensureDownPointer(pid, typ, primary, p, e, nil)
		if region == windowDrag && (btn == PointerButtonSecondary || btn == PointerButtonMiddle) {
			w.titleBarPress(e, p, pid)
		}
		return
	}
	if primaryBtn {
		if n, axis := f.scrollbarAt(hit, p, true); n != nil && !w.scrollbarDragOwnedByOther(n.id, pid) {
			g := f.window(n)
			q, vis := g.unmap(p), g.visible()
			var grab float32
			if axis == scrollbarVertical {
				th := n.thumb(vis)
				grab = th.Height / 2
				if th.Contains(q) {
					grab = q.Y - th.Y
				}
			} else {
				th := n.hThumb(vis)
				grab = th.Width / 2
				if th.Contains(q) {
					grab = q.X - th.X
				}
			}
			ptr := w.ensureDownPointer(pid, typ, primary, p, e, nil)
			ptr.scrollDragID, ptr.scrollDragX, ptr.scrollGrab = n.id, axis == scrollbarHorizontal, grab
			w.dragScrollbarPtr(f, ptr, n, p)
			return
		}
	}

	var linkText *node
	if primaryBtn {
		linkText = f.richLinkParent(hit)
		wasFocused := w.focus
		fn := target(f, hit, func(n *node) bool { return n.focusable && n.id != "" })
		if fn == hit && linkText != nil && linkText.selectable && e.Clicks >= 2 {
			fn = linkText
		}
		if fn != nil {
			w.leavePreedit(fn.id)
			if fn.menuOpener != menuOpenerBarTitle {
				w.setFocus(fn.id, false)
			}
		} else if c := labelTarget(f, hit); c != nil {
			w.leavePreedit(c.id)
			w.setFocus(c.id, false)
		} else if card := webDialogOf(f, hit); card != nil {
			if fo := f.byID.get(w.focus); fo == nil || !f.contains(card, fo) {
				if t := webDialogFocus(f, card); t != nil {
					w.leavePreedit(t.id)
					w.setFocus(t.id, false)
				}
			}
		} else if fo := f.byID.get(w.focus); fo != nil && !f.contains(fo, hit) && !f.inToast(hit) {
			w.leavePreedit("")
			w.setFocus("", false)
		}
		if w.focus != wasFocused {
			w.refAsk.userMovedFocus()
		}
		// Focus/blur synchronous callbacks may close/hide/modal-block the window or mutate frames.
		if w.pointerInterrupted(f) {
			return
		}
	}

	chain := collectChainIDs(f, hit)
	ptr := w.ensureDownPointer(pid, typ, primary, p, e, chain)
	sessID := ptr.sessionID
	if primaryBtn {
		ptr.suppressPress = suppress
	}
	if ptr.typ == PointerTouch && !ptr.touchEntered {
		ptr.touchEntered = true
		if !w.setTouchEnteredChain(f, sessID, ptr.snapshot(), ptr.downChain, p) {
			return
		}
		ptr = w.findPointerBySession(sessID)
		if ptr == nil {
			return
		}
	}

	consumed := false
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if !n.disabled && !n.isHidden() && !n.isBusy() && n.pointer != nil && n.pointer.onDown != nil && n.id != "" {
			ev := ptr.snapshot().uiEvent(f, n, PointerDown, btn, ptr.buttons, p)
			w.pointerDispatch = pointerDispatchState{
				active: true, window: w, pointerID: pid, sessionID: sessID,
				phase: PointerDown, targetID: n.id, triggerButton: btn,
			}
			hitConsumed := n.pointer.onDown(w.nodeContext(n), ev)
			w.pointerDispatch = pointerDispatchState{}
			if hitConsumed {
				consumed = true
				w.afterHandler(n.owner, causeEvent, n.id)
			}
			if !w.pointerSessionAlive(f, sessID) {
				return
			}
			if consumed {
				break
			}
		}
		if n.layer != nil || n.kind == kindWebView {
			break
		}
	}

	ptr = w.findPointerBySession(sessID)
	if ptr == nil {
		return
	}
	if consumed || ptr.explicitCaptureID != "" {
		w.updateTouchInside(f, ptr, p)
		return
	}

	switch btn {
	case PointerButtonSecondary:
		var fallback *node
		for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
			if n.menuOpener == menuOpenerBlockedTab {
				return
			}
			if n.hasContextMenu() {
				n.onContextMenu(w.nodeContext(n), p.X, p.Y)
				w.afterHandler(n.owner, causeEvent, n.id)
				return
			}
			if fallback == nil && n.hasBuiltinSelectableMenu() {
				fallback = n
			}
			if n.kind == kindWebView && w.compositedHostForwarder(n) != nil {
				break
			}
			if region == windowDrag && (n == regionNode || n.layer != nil || n.kind == kindWebView) {
				break
			}
		}
		if fallback != nil {
			w.openSelectableTextMenu(fallback, p, false)
			return
		}
		if !w.pointerSessionAlive(f, sessID) {
			return
		}
		if fwd := w.compositedHostForwarder(hit); fwd != nil {
			if hit.focusable && hit.id != "" {
				w.leavePreedit(hit.id)
				w.setFocus(hit.id, false)
				if !w.pointerSessionAlive(f, sessID) {
					return
				}
			}
			ptr = w.findPointerBySession(sessID)
			if ptr == nil || w.isModalBlocked() {
				return
			}
			w.forwardHostPointerDown(ptr, hit, p, btn, e, false)
			return
		}
		if region == windowDrag {
			w.titleBarPress(e, p, pid)
		}
		return

	case PointerButtonMiddle:
		if t := target(f, hit, func(n *node) bool { return n.onMiddle != nil && n.id != "" }); t != nil && !t.isBusy() {
			ptr.middlePressID = t.id
			return
		}
		if !suppress && !w.isModalBlocked() {
			if w.forwardHostPointerDown(ptr, hit, p, btn, e, false) {
				return
			}
		}
		if region == windowDrag {
			w.titleBarPress(e, p, pid)
		}
		return

	case PointerButtonBack, PointerButtonForward:
		if !suppress && !w.isModalBlocked() {
			w.forwardHostPointerDown(ptr, hit, p, btn, e, false)
		}
		return

	case PointerButtonPrimary:
		t := target(f, hit, pointerPressTarget)
		if t == hit && linkText != nil {
			if linkText.selectable && e.Clicks >= 2 {
				t = linkText
			} else if e.Clicks == 1 && !suppress {
				ptr.linkPressID, ptr.linkPressAt = t.id, p
			}
		}
		w.armDrag(pid, hit, t, p)
		if t == nil {
			if !suppress && !w.isModalBlocked() {
				w.forwardHostPointerDown(ptr, hit, p, btn, e, false)
			}
			return
		}
		if t.isBusy() || w.hasBuiltInOwner(t.id, pid) {
			return
		}
		ptr.startPos = p
		w.assignOwnerPress(ptr, t, btn)
		if t.onDrag != nil {
			ptr.dragStarted = true
			ptr.dragOwnerID = t.id
			w.dragPtr(ptr, t, DragStart, p)
			if !w.pointerSessionAlive(f, sessID) {
				return
			}
			ptr = w.findPointerBySession(sessID)
			if ptr == nil {
				return
			}
		}
		if t.selectable {
			w.setSelectionOwner(t.id)
			w.selectUnit = selectUnit{}
			w.textPointer(t, p, e.Mods&platform.ModShift != 0)
			if e.Clicks >= 2 {
				w.selectUnit = w.textSelection(t).selectClicks(e.Clicks, true, false)
				w.selectUnit.id = t.id
			}
			if t.hasTextClick() && t == hit && !suppress && e.Clicks == 1 && e.Mods == 0 {
				w.beginTextClick(t, p)
			}
		}
		if t.kind == kindTextField {
			w.setSelectionOwner("")
			w.fieldPointer(t, p, e.Mods&platform.ModShift != 0)
			w.selectUnit = selectUnit{}
			if ed := w.fieldEdit(t); ed != nil {
				if e.Clicks >= 2 && t.tf != nil {
					w.selectUnit = ed.selectClicks(e.Clicks, t.tf.multiline, t.tf.secure)
					w.selectUnit.id = t.id
				}
				w.requestAreaCaret(t, ed, 0)
			}
		}
	}
}

func (w *windowRuntime) pointerUp(f *frame, p Point, pid int, typ PointerType, primary, hoverEligible bool, snap pointerSnapshot, e platform.PointerEvent, deliver bool) {
	btn := PointerButton(e.Button)
	if !deliver && e.Phase == platform.PointerCancel && btn == PointerButtonNone {
		w.pointerCancel(pid, e)
		return
	}
	ptr := w.findPointer(pid)
	if ptr == nil {
		if !deliver && btn == PointerButtonPrimary && w.dnd != nil && !w.dnd.external && w.dnd.pointerID == pid {
			w.endDrag(false)
		}
		return
	}
	sessID := ptr.sessionID
	ptr.buttons &^= pointerButtonMask(btn)
	if deliver {
		ptr.snapshotFromPlatformAxes(e, p)
	}
	snap = ptr.snapshot()
	if !deliver {
		if btn == PointerButtonPrimary && ptr.titleBarMove {
			ptr.titleBarMove = false
			if w.titleBar != nil {
				w.titleBar.moveArmed = false
			}
		}
		if ptr.hostCaptureID != "" && ptr.hostButtons.Has(btn) {
			ptr.hostButtons &^= pointerButtonMask(btn)
			if ptr.hostButtons == 0 {
				ptr.hostCaptureID = ""
			}
		}
		if btn == PointerButtonMiddle {
			ptr.middlePressID = ""
		}
		if btn == ptr.explicitButton || ptr.buttons == 0 {
			if eid := ptr.explicitCaptureID; eid != "" {
				ptr.explicitCaptureID = ""
				ptr.explicitButton = PointerButtonNone
				w.syncPressedState(eid, false)
				w.clearCaptureStateIfSession(eid, sessID)
			}
		}
		if btn == PointerButtonPrimary {
			ptr.suppressPress = false
			ptr.linkPressID = ""
			ptr.scrollDragID = ""
			ptr.scrollDragX = false
			if w.dnd != nil && !w.dnd.external && w.dnd.pointerID == pid {
				w.endDrag(false)
			}
		}
		if btn == ptr.ownerButton || ptr.buttons == 0 {
			if oid := ptr.ownerID; oid != "" {
				did := ptr.dragOwnerID
				ptr.ownerID = ""
				ptr.ownerButton = PointerButtonNone
				ptr.dragStarted = false
				ptr.dragOwnerID = ""
				w.endSelecting(oid)
				w.syncPressedState(oid, false)
				w.clearSplitDragFor(did)
				w.clearCaptureStateIfSession(oid, sessID)
				w.cancelTextClick()
			}
		}
		if ptr.buttons == 0 {
			ptr.touchEntered = false
			ptr.downChain = nil
		}
		w.compactPointers()
		return
	}

	if btn == PointerButtonPrimary && ptr.titleBarMove {
		ptr.titleBarMove = false
		if w.titleBar != nil {
			w.titleBar.moveArmed = false
		}
		w.compactPointers()
		return
	}

	wasHostBtn := ptr.hostCaptureID != "" && ptr.hostButtons.Has(btn)
	if wasHostBtn {
		hostID := ptr.hostCaptureID
		ptr.hostButtons &^= pointerButtonMask(btn)
		if ptr.hostButtons == 0 {
			ptr.hostCaptureID = ""
		}
		if n := f.byID.get(hostID); n != nil && w.webViewHost(n) != nil {
			if fwd := w.compositedHostForwarder(n); fwd != nil {
				local := e
				local.X, local.Y = hostLocalPoint(n, p)
				local.Buttons = platform.PointerButtons(snap.buttons)
				fwd.HostPointer(n.id, local)
			}
		}
		if ptr = w.findPointerBySession(sessID); ptr != nil {
			if hoverEligible && ptr.hostCaptureID == "" && w.pointerSessionAlive(f, sessID) {
				w.updateHover(f, p)
			} else if ptr.typ == PointerTouch && ptr.touchEntered && ptr.buttons == 0 && ptr.hostButtons == 0 {
				chain := ptr.downChain
				ptr.touchEntered = false
				ptr.downChain = nil
				if w.pointerSessionAlive(f, sessID) {
					w.touchLeftChain(f, sessID, snap, chain, p)
				}
			}
		}
		w.compactPointers()
		return
	}

	// Deliver OnPointerUp along explicit capture target or implicit/hit chain.
	consumedUp := false
	explicitID := ptr.explicitCaptureID
	releaseExplicit := explicitID != "" && (btn == ptr.explicitButton || ptr.buttons == 0)
	if explicitID != "" {
		if n := f.byID.get(explicitID); n != nil && !n.disabled && !n.isHidden() && !f.blocked(n) && n.pointer != nil && n.pointer.onUp != nil {
			ev := snap.uiEvent(f, n, PointerUp, btn, snap.buttons, p)
			if n.pointer.onUp(w.nodeContext(n), ev) {
				consumedUp = true
				w.afterHandler(n.owner, causeEvent, n.id)
			}
		}
		if !w.pointerSessionAlive(f, sessID) {
			// Still ensure explicit capture cleared if alive; modal already retired.
			if ptr = w.findPointerBySession(sessID); ptr != nil && releaseExplicit {
				ptr.explicitCaptureID = ""
				ptr.explicitButton = PointerButtonNone
				w.syncPressedState(explicitID, false)
				w.clearCaptureStateIfSession(explicitID, sessID)
				w.compactPointers()
			}
			return
		}
		ptr = w.findPointerBySession(sessID)
		if releaseExplicit {
			ptr.explicitCaptureID = ""
			ptr.explicitButton = PointerButtonNone
			w.syncPressedState(explicitID, false)
			if ptr.ownerID != explicitID {
				w.clearCaptureStateIfSession(explicitID, sessID)
			}
		}
		if explicitID != "" && ptr.ownerID == "" && (!hoverEligible || ptr.buttons == 0) {
			if hoverEligible && ptr.buttons == 0 && ptr.typ != PointerTouch {
				w.updateHover(f, p)
			}
			if ptr.typ == PointerTouch && ptr.touchEntered && ptr.buttons == 0 {
				w.touchLeftChain(f, sessID, snap, ptr.downChain, p)
			}
			if ptr = w.findPointerBySession(sessID); ptr != nil && ptr.buttons == 0 {
				ptr.touchEntered = false
				ptr.downChain = nil
			}
			w.compactPointers()
			return
		}
	} else {
		var hit *node
		if ptr.typ != PointerTouch {
			hit = f.hitTest(p)
			for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
				if !n.disabled && !n.isHidden() && !n.isBusy() && n.pointer != nil && n.pointer.onUp != nil && n.id != "" {
					ev := snap.uiEvent(f, n, PointerUp, btn, snap.buttons, p)
					if n.pointer.onUp(w.nodeContext(n), ev) {
						consumedUp = true
						w.afterHandler(n.owner, causeEvent, n.id)
					}
					if !w.pointerSessionAlive(f, sessID) {
						return
					}
					if consumedUp {
						break
					}
				}
				if n.layer != nil || n.kind == kindWebView {
					break
				}
			}
		} else {
			for _, id := range ptr.downChain {
				n := f.byID.get(id)
				if n == nil || n.disabled || n.isHidden() || n.isBusy() || f.blocked(n) || n.pointer == nil || n.pointer.onUp == nil {
					continue
				}
				ev := snap.uiEvent(f, n, PointerUp, btn, snap.buttons, p)
				if n.pointer.onUp(w.nodeContext(n), ev) {
					consumedUp = true
					w.afterHandler(n.owner, causeEvent, n.id)
				}
				if !w.pointerSessionAlive(f, sessID) {
					return
				}
				if consumedUp {
					break
				}
			}
		}
	}

	ptr = w.findPointerBySession(sessID)
	if ptr == nil {
		return
	}

	if btn == PointerButtonMiddle {
		id := ptr.middlePressID
		ptr.middlePressID = ""
		if id != "" && !consumedUp {
			if n := f.byID.get(id); n != nil && !n.disabled && !n.isBusy() && n.onMiddle != nil {
				if hit := f.hitTest(p); hit != nil && f.contains(n, hit) {
					n.onMiddle(w.nodeContext(n))
					w.afterHandler(n.owner, causeEvent, n.id)
					if !w.pointerSessionAlive(f, sessID) {
						return
					}
				}
			}
		}
		w.compactPointers()
		return
	}

	if btn == PointerButtonPrimary {
		if ptr.scrollDragID != "" {
			ptr.scrollDragID, ptr.scrollDragX = "", false
			if ptr.typ == PointerTouch && ptr.touchEntered && ptr.buttons == 0 {
				w.touchLeftChain(f, sessID, snap, ptr.downChain, p)
				ptr = w.findPointerBySession(sessID)
			}
			if ptr != nil && ptr.buttons == 0 {
				ptr.touchEntered = false
				ptr.downChain = nil
			}
			w.compactPointers()
			return
		}
		if w.dragRelease(pid, p) {
			if !w.pointerSessionAlive(f, sessID) {
				return
			}
			ptr = w.findPointerBySession(sessID)
			if ptr != nil && ptr.typ == PointerTouch && ptr.touchEntered && ptr.buttons == 0 {
				w.touchLeftChain(f, sessID, snap, ptr.downChain, p)
				ptr = w.findPointerBySession(sessID)
			}
			if ptr != nil && ptr.buttons == 0 {
				ptr.touchEntered = false
				ptr.downChain = nil
			}
			w.compactPointers()
			return
		}
	}

	if btn != ptr.ownerButton || btn == PointerButtonNone {
		if ptr.typ == PointerTouch && ptr.touchEntered && ptr.buttons == 0 {
			w.touchLeftChain(f, sessID, snap, ptr.downChain, p)
		}
		if ptr = w.findPointerBySession(sessID); ptr != nil && ptr.buttons == 0 {
			ptr.touchEntered = false
			ptr.downChain = nil
		}
		w.compactPointers()
		return
	}

	suppressed, linkPressID, linkPressAt := ptr.suppressPress, ptr.linkPressID, ptr.linkPressAt
	ptr.suppressPress, ptr.linkPressID = false, ""

	ownerID := ptr.ownerID
	dragStarted := ptr.dragStarted
	dragOwnerID := ptr.dragOwnerID
	dragStartPos := ptr.startPos
	dragTyp := ptr.typ
	ptr.ownerID = ""
	ptr.ownerButton = PointerButtonNone
	ptr.dragStarted = false
	ptr.dragOwnerID = ""
	if ownerID != "" {
		w.endSelecting(ownerID)
		w.syncPressedState(ownerID, false)
	}

	if dragStarted && dragOwnerID != "" {
		if dn := f.byID.get(dragOwnerID); dn != nil && dn.onDrag != nil && !dn.disabled {
			w.dragWithStart(dn, DragEnd, p, dragStartPos, dragTyp)
			if !w.pointerSessionAlive(f, sessID) {
				w.clearCaptureStateIfSession(dragOwnerID, sessID)
				w.clearCaptureStateIfSession(ownerID, sessID)
				return
			}
		}
	}

	if ownerID != "" && !w.hasCaptureOn(ownerID) {
		w.clearCaptureState(ownerID)
	}
	if dragOwnerID != "" && dragOwnerID != ownerID && !w.hasCaptureOn(dragOwnerID) {
		w.clearCaptureState(dragOwnerID)
	}

	if ownerID != "" && !suppressed && !consumedUp {
		n := f.byID.get(ownerID)
		hit := f.hitTest(p)
		w.releaseTextClick(f, ownerID, hit, p)
		if n != nil && !n.disabled && !n.isBusy() && hit != nil && f.contains(n, hit) {
			if n.activatable() {
				if f.richLinkParent(n) == nil || linkPressID == ownerID && !w.beyondDragThreshold(linkPressAt, p) {
					w.activate(n)
					if !w.pointerSessionAlive(f, sessID) {
						return
					}
				}
			}
			if e.Clicks == 2 && n.onDoubleClick != nil {
				n.onDoubleClick(w.nodeContext(n))
				w.afterHandler(n.owner, causeEvent, n.id)
				if !w.pointerSessionAlive(f, sessID) {
					return
				}
			}
		}
	}

	ptr = w.findPointerBySession(sessID)
	if ptr != nil && ptr.typ == PointerTouch && ptr.touchEntered && ptr.buttons == 0 {
		ptr.touchEntered = false
		w.touchLeftChain(f, sessID, snap, ptr.downChain, p)
		if ptr = w.findPointerBySession(sessID); ptr != nil {
			ptr.downChain = nil
		}
	}
	if hoverEligible && w.findPointerBySession(sessID) != nil && w.findPointerBySession(sessID).explicitCaptureID == "" && !w.pointerInterrupted(f) {
		w.updateHover(f, p)
	}
	w.compactPointers()
}

func (w *windowRuntime) touchLeftChain(f *frame, sessID uint64, snap pointerSnapshot, chain []string, p Point) {
	if w.closed {
		return
	}
	snap.buttons = 0
	for _, id := range chain {
		if w.closed {
			return
		}
		if cur := w.presented; cur != nil {
			f = cur
		}
		if n := f.byID.get(id); n != nil && n.pointer != nil && n.pointer.onLeave != nil {
			ev := snap.uiEvent(f, n, PointerLeave, PointerButtonNone, 0, p)
			n.pointer.onLeave(w.nodeContext(n), ev)
			w.afterHandler(n.owner, causeEvent, n.id)
			if w.closed {
				return
			}
		}
	}
}

// richLinkParent returns the text that owns a Rich link hit node.
func (f *frame) richLinkParent(n *node) *node {
	if n.role == RoleLink {
		if parent := f.parent(n); parent != nil && parent.kind == kindText {
			return parent
		}
	}
	return nil
}

func (w *windowRuntime) dragThreshold() float32 {
	if w != nil {
		if dw, ok := w.plat.(interface{ DragThreshold() float32 }); ok {
			if th := dw.DragThreshold(); th > 0 && !math.IsInf(float64(th), 0) {
				return clampPreferenceFloat(th, minDragThreshold, maxDragThreshold)
			}
		}
		if w.app != nil {
			return w.app.dragThreshold()
		}
	}
	return defaultDragThreshold
}

// beyondDragThreshold reports whether a press moved more than the drag slop.
func (w *windowRuntime) beyondDragThreshold(from, to Point) bool {
	dx, dy := to.X-from.X, to.Y-from.Y
	th := w.dragThreshold()
	return dx*dx+dy*dy > th*th
}

func (w *windowRuntime) updateHover(f *frame, p Point) *node {
	hit := f.hitTest(p)
	w.updateHoverHit(f, hit)
	return hit
}

func (w *windowRuntime) updateHoverHit(f *frame, hit *node) {
	if w.hostHover != "" && !w.hasHostCapture() && (hit == nil || hit.id != w.hostHover) {
		w.leaveHostHover(platform.Modifiers(w.pointerMods))
	}
	var chain []string
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if n.id != "" {
			chain = append(chain, n.id)
		}
	}
	w.setHoverChain(chain)
	tip := ""
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if n.tooltip != "" && n.id != "" {
			tip = n.id
			break
		}
	}
	w.scheduleTooltip(tip)
	w.updateCursor(f, hit)
}

// updateCursor shows the cursor of the nearest node from hit outwards that
// sets one, including state styles such as ActiveStyle.
func (w *windowRuntime) updateCursor(f *frame, hit *node) {
	if w.plat == nil {
		return
	}
	if n, _ := f.scrollbarAt(hit, w.pointerPos, true); n != nil && n.multilineField() {
		// Over its scrollbar a text field shows the arrow, not the I-beam.
		w.plat.SetCursor(platform.Cursor(CursorDefault))
		return
	}
	cur := CursorDefault
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		style := n.style
		if override, ok := f.paintOverrides[n]; ok {
			style = override
		}
		if style.set[0]&sCursor != 0 {
			cur = style.cursor
			break
		}
		if n.kind == kindWebView && w.compositedHostForwarder(n) != nil {
			if st := w.hosts[n.id]; st != nil && st.hasCursor {
				cur = Cursor(st.cursor)
				break
			}
		}
	}
	w.plat.SetCursor(platform.Cursor(cur))
}

// tooltipDelay is how long the pointer must rest before a tooltip shows.
const tooltipDelay = 600 * time.Millisecond

func (w *windowRuntime) scheduleTooltip(id string) {
	if w.tipSuspended || w.closed {
		id = ""
	}
	if id == w.tipCandidate {
		return
	}
	w.tipCandidate = id
	w.hideTooltip()
	if id == "" {
		return
	}
	gen := w.tipGen
	w.tipCancel = w.app.after(tooltipDelay, func() {
		if w.tipGen == gen && w.tipCandidate == id && !w.closed {
			w.tipCancel = nil
			w.setTooltip(id)
			w.markDirty()
		}
	})
}

func (w *windowRuntime) hideTooltip() {
	w.tipGen++
	if w.tipCancel != nil {
		w.tipCancel()
		w.tipCancel = nil
	}
	if w.tooltip != "" {
		w.setTooltip("")
		w.markDirty()
	}
}

func (w *windowRuntime) setHoverChain(chain []string) {
	if slices.Equal(chain, w.hoverChain) {
		return
	}
	old := w.hoverChain
	left, entered := hoverChanges(old, chain)
	for _, id := range left {
		if st := w.states[id]; st != nil {
			st.setHovered(false)
		}
		w.scheduleHoverInvalidation(id)
	}
	for _, id := range entered {
		n := w.presentedNode(id)
		st := w.states[id]
		if st == nil && n.hoverStyle() {
			st = w.newHoverState(id)
		}
		if st != nil {
			st.setHovered(true)
		}
		w.scheduleHoverInvalidation(id)
	}
	w.hoverChain = chain
	if len(left) != 0 || len(entered) != 0 {
		snap := w.hoverSnap
		if snap.typ == PointerMouse && !snap.primary {
			snap.primary = true
		}
		w.pointerLeftAndEntered(old, chain, snap, w.pointerPos)
	}
}

func (w *windowRuntime) scheduleHoverInvalidation(id string) {
	n := w.presentedNode(id)
	switch {
	case n.hoverFullFrame():
		w.markDirty()
	case n.hoverStyle():
		w.markPaintState(id)
	}
}

func (w *windowRuntime) dragPtr(ptr *activePointer, n *node, phase DragPhase, p Point) {
	w.dragWithStart(n, phase, p, ptr.startPos, ptr.typ)
}

// dragScrollbarPtr scrolls n so the thumb follows the pointer at p, in window
// coordinates (f: the presented frame).
func (w *windowRuntime) dragScrollbarPtr(f *frame, ptr *activePointer, n *node, p Point) {
	g := f.window(n)
	p, vis := g.unmap(p), g.visible()
	if n.multilineField() && n.disabled {
		ptr.scrollDragID = "" // disabled while dragging
		ptr.scrollDragX = false
		return
	}
	st := w.state(n.id)
	w.interruptScroll(n, st)
	if ptr.scrollDragX {
		track, ok := n.hScrollbar(vis)
		th := n.hThumb(vis)
		if span := track.Width - th.Width; ok && span > 0 {
			st.setScrollX(clampf(n.scrollMin.X+(p.X-ptr.scrollGrab-track.X)/span*n.scrollSpanX(), n.scrollMin.X, n.scrollMax.X))
			w.markDirty()
		}
		return
	}
	track, ok := n.scrollbar(vis)
	th := n.thumb(vis)
	if span := track.Height - th.Height; ok && span > 0 {
		st.setScrollY(clampf(n.scrollMin.Y+(p.Y-ptr.scrollGrab-track.Y)/span*n.scrollSpanY(), n.scrollMin.Y, n.scrollMax.Y))
		w.markDirty()
	}
}

// press runs the default Agent/AX action. A collection can open an item
// independently of the selection made by clicking it.
func (w *windowRuntime) press(n *node) error {
	if w.dismissForActivation(n) {
		return nil
	}
	if n.hasTextClick() {
		w.cancelTextClick()
		anchor := w.textClickAnchor(n, nil)
		center := anchor.Center()
		w.runTextClick(n, TextClickEvent{X: center.X, Y: center.Y, Anchor: anchor})
		return nil
	}
	if l, i := n.liveCollectionItem(); l != nil {
		if i < 0 {
			return errGridItemGone
		}
		if l.activate != nil {
			l.activate(w.nodeContext(n), i)
			w.afterHandler(n.owner, causeEvent, n.id)
			return nil
		}
	}
	return w.activate(n)
}

// activate runs a node's click action.
func (w *windowRuntime) activate(n *node) error {
	if n.role == RoleRadio && n.checked == 1 {
		return nil
	}
	owner := n.owner
	var radioTarget radioSelectTarget
	if n.role == RoleRadio {
		if g := w.presented.radioGroup(n); g != nil {
			owner = g.owner
			radioTarget = w.presented.radioTarget(g.nodeBuild)
		}
	}
	cx := w.targetContext(owner, n)
	cx.radioTarget = radioTarget
	barItem := false
	if isMenuItemRole(n.role) && n.expanded == 0 {
		barItem = w.menuItemChosen(n) // closes its menu before the item runs
	}
	if n.toggle != nil {
		n.toggle(cx)
	}
	if n.onClick != nil {
		n.onClick(cx)
	}
	var err error
	if n.action != nil {
		if act, ok := n.action.(builtinTextMenuAction); ok {
			act.run(w)
		} else if barItem {
			err = w.dispatchMenuItem(n.action)
		} else {
			err = w.dispatch(n, n.action)
		}
		if err != nil {
			w.app.reportError(err)
		} else if t, ok := n.action.(thenCall); ok && t.then != nil {
			t.then(cx) // a Dialog's OnDismiss
		}
	}
	w.afterHandler(owner, causeEvent, n.id)
	return err
}

// setNodeExpanded changes an expandable node through the same action as
// its disclosure control.
func (w *windowRuntime) setNodeExpanded(n *node, open bool) error {
	if (n.expanded == 2) == open {
		return nil
	}
	if n.hasTextClick() {
		return w.press(n)
	}
	if w.dismissForActivation(n) {
		return nil
	}
	if list, index := n.collectionItem(); list != nil && list.tree != nil {
		list.tree.expand(w.nodeContext(n), index, open)
		w.afterHandler(n.owner, causeEvent, n.id)
		return nil
	}
	return w.activate(n)
}

// dispatch delivers an action along the ancestor chain starting at from,
// then to application-level handlers.
func (w *windowRuntime) dispatch(from *node, call ActionCall) error {
	if call == nil {
		return errors.New("ui: missing action")
	}
	if a, ok := call.(*Action); ok && a.actionMeta() == nil {
		return errors.New("ui: invalid action")
	}
	name := call.actionName()
	callMeta := actionMetaOfCall(call)
	for n := from; n != nil; n = w.presented.parent(n) {
		for _, h := range n.handlers {
			if h.name == name && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
				err := h.run(w.targetContext(n.owner, from), call.actionArg())
				w.afterHandler(n.owner, causeAction, name)
				return err
			}
		}
	}
	if h, ok := w.app.handlers[name]; ok && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
		err := h.run(w.targetContext(w.root, from), call.actionArg())
		w.afterHandler(w.root, causeAction, name)
		return err
	}
	return ErrNoHandler{Action: name}
}

func (w *windowRuntime) focusedNode() *node {
	if w.presented == nil {
		return nil
	}
	if n := w.presented.byID.get(w.focus); n != nil && !n.isHidden() && !w.presented.blocked(n) {
		return n
	}
	return nil
}

func (w *windowRuntime) dispatchFromFocus(call ActionCall, _ *node) error {
	from := w.focusedNode()
	if from == nil {
		from = w.rootElement()
	}
	return w.dispatch(from, call)
}

// dispatchIndirect delivers an action that no element triggered (key
// bindings, menu items, Agent invoke) from from. While a modal (either an
// in-window modal layer or a cross-window modal) is active, it runs only if it
// is handled inside the modal scope or bound to one of the modal's elements, so
// shortcuts, menu bars, and Agents cannot escape into blocked content or
// unrelated App-level handlers.
func (w *windowRuntime) dispatchIndirect(from *node, call ActionCall) error {
	if err := w.checkIndirect(from, call); err != nil {
		return err
	}
	return w.dispatch(from, call)
}

func (w *windowRuntime) checkIndirect(from *node, call ActionCall) error {
	name := call.actionName()
	if w.isModalBlocked() {
		return errModalBlocked{name}
	}
	crossModal := w.app.activeAppModal() != nil || w.modality != WindowModalityNone
	if w.presented == nil {
		if crossModal {
			return errModalBlocked{name}
		}
		return nil
	}
	scope := w.presented.modal
	if scope == nil && crossModal {
		scope = w.presented.root
	}
	if scope != nil && !w.modalExposes(scope, from, name, actionMetaOfCall(call)) {
		return errModalBlocked{name}
	}
	return nil
}

// errModalBlocked reports an indirect action withheld by a modal.
type errModalBlocked struct{ action string }

func (e errModalBlocked) Error() string {
	return "ui: action " + e.action + " is not available while a modal dialog is shown"
}

func (w *windowRuntime) modalExposes(m, from *node, name string, callMeta *actionMeta) bool {
	for n := from; n != nil; n = w.presented.parent(n) {
		for _, h := range n.handlers {
			if h.name == name && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
				return w.presented.contains(m, n) || w.presented.boundInMeta(m, name, callMeta)
			}
		}
	}
	if h, ok := w.app.handlers[name]; ok && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
		return w.presented.boundInMeta(m, name, callMeta)
	}
	return true // no handler: dispatch reports it
}

// Anchored layers are painted under the window root. Only their logical
// parent chain can establish membership in an interactive modal scope.
func (f *frame) boundInMeta(scope *node, name string, callMeta *actionMeta) bool {
	if boundInSubtree(scope, name, callMeta) {
		return true
	}
	for _, layer := range f.root.children {
		if layer.layer == nil {
			continue
		}
		for p := f.parent(layer); canExposeAction(p); p = f.parent(p) {
			if p == scope {
				if boundInSubtree(layer, name, callMeta) {
					return true
				}
				break
			}
		}
	}
	return false
}

func canExposeAction(n *node) bool {
	return n != nil && !n.isHidden() && !n.disabled && !n.isBusy() && (n.layer == nil || !n.layer.passThrough)
}

// boundIn reports whether an element in n's subtree triggers action name.
func boundIn(n *node, name string) bool {
	return boundInSubtree(n, name, nil)
}

func boundInSubtree(n *node, name string, callMeta *actionMeta) bool {
	if !canExposeAction(n) {
		return false
	}
	if n.action != nil && n.action.actionName() == name {
		if m := actionMetaOfCall(n.action); callMeta == nil || m == nil || m == callMeta {
			return true
		}
	}
	for _, c := range n.children {
		if c.layer == nil && boundInSubtree(c, name, callMeta) {
			return true
		}
	}
	return false
}

// rootElement is the dispatch origin when nothing has focus: the node of the
// root view's element (or the window node when empty).
func (w *windowRuntime) rootElement() *node {
	if w.presented == nil {
		return nil
	}
	if m := w.presented.modal; m != nil {
		return m
	}
	if r := w.presented.root; len(r.children) > 0 {
		return r.children[0]
	}
	return w.presented.root
}

// focusSemantic handles Agent/AX focus on a built item or control.
func (w *windowRuntime) focusSemantic(n *node) error {
	if !n.semanticFocusable() {
		return errors.New("element is not focusable")
	}
	if n.focusesRow {
		for row := w.presented.parent(n); row != nil; row = w.presented.parent(row) {
			if l, _ := row.collectionItem(); l != nil {
				n = row
				break
			}
		}
	}
	switch l, i := n.liveCollectionItem(); {
	case l != nil && l.grid != nil:
		if i < 0 {
			return errGridItemGone
		}
		if l.gridPick(w.nodeContext(n), i, n.gridItemKey(), pickMove, true) {
			return nil
		}
		if _, i := n.liveCollectionItem(); i < 0 {
			return errGridItemGone // dropped by a blur callback
		}
	case l != nil:
		if i < 0 {
			return errGridItemGone
		}
		if w.setFocus(l.id, true) {
			l, i = n.liveCollectionItem()
			if l == nil || i < 0 {
				return errGridItemGone // dropped by a blur callback
			}
			l.moveTo(w.nodeContext(n), i, pickOnly)
			w.afterHandler(n.owner, causeEvent, n.id)
			return nil
		}
	case w.setFocus(n.id, true):
		return nil
	}
	return errors.New("focus is held by IME composition")
}

// setFocus moves focus; IME composition blocks moving focus elsewhere.
func (w *windowRuntime) setFocus(id string, keyboard bool) bool {
	if w.building {
		return w.setFocusCore(id, keyboard, true)
	}
	if w.commitPhase != phaseIdle {
		return w.setFocusCore(id, keyboard, false)
	}
	w.commitPhase = phaseInternal
	drained := false
	defer func() {
		if !drained {
			w.postCommitFocusDepth = 0
			clear(w.postCommit)
			if cap(w.postCommit) > postQueueShrinkCap {
				w.postCommit = nil
			} else {
				w.postCommit = w.postCommit[:0]
			}
			w.commitPhase = phaseIdle
		}
	}()
	ok := w.setFocusCore(id, keyboard, false)
	drained = true
	w.drainPostCommit()
	if len(w.waiters) != 0 {
		w.resolveWaiters()
	}
	if w.canDeliverCancelCallbacks() {
		w.drainPointerInterrupts()
	}
	return ok
}

//go:noinline
func discardPostCommitEvents() *[]postCommitEvent {
	var discard []postCommitEvent
	return &discard
}

func (w *windowRuntime) setFocusCore(id string, keyboard bool, inBuild bool) bool {
	if w.rechecking {
		return false
	}
	w.verifyMutation()
	if id == w.focus {
		w.focusWant = "" // the latest request wins
		if keyboard && id != "" {
			w.revealFocus = true // scrolled into view at the next commit
		}
		wasVisible := w.focusVisible
		w.focusVisible = w.focusVisible || keyboard
		if w.revealFocus && wasVisible && !w.building && !inBuild && w.commitPhase&phasePrePublish == 0 && !w.needsFrame && w.focusAsked == "" && w.presented != nil && (w.app == nil || !w.app.values.hasPendingDerived()) && !w.refAsk.pending() {
			if n := w.presented.byID.get(id); n != nil {
				w.revealFocus = false
				w.scrollIntoView(n)
				return true
			}
		}
		if w.revealFocus && !w.building && !inBuild && w.commitPhase&phasePrePublish == 0 {
			w.revealFocus = false
			w.scrollCommands = append(w.scrollCommands, scrollCommand{id: id, kind: scrollCommandReveal, keyboard: true})
			w.markDirty()
		} else if !wasVisible && w.focusVisible || w.revealFocus {
			w.markDirty()
		}
		return true
	}
	if w.composing {
		return false
	}
	draining := !inBuild && w.commitPhaseKind() == phaseDraining
	if draining && w.postCommitFocusDepth >= maxPostCommitFocusDepth {
		// Do not let attachRef replay a rejected move on the next build.
		if n := w.presentedRef(w.refAsk.focus); n != nil && n.id == id {
			w.refAsk.clearFocus()
		}
		if !w.focusDepthWarned() {
			w.markFocusDepthWarned()
			w.enqueuePostCommitError(fmt.Errorf("ui: Focus reentrancy depth exceeded %d while draining post-commit callbacks; ignoring move to %q", maxPostCommitFocusDepth, id))
		}
		return false
	}
	if f := w.presented; f != nil && id != "" && f.blocked(f.byID.get(id)) {
		w.focusWant = id // applied at the next frame if the modal is gone then
		w.markDirty()
		return false
	}
	w.focusWant = "" // the latest request wins
	if keyboard && id != "" {
		w.revealFocus = true // scrolled into view at the next commit
	}
	if draining {
		w.postCommitFocusDepth++
	}
	dst := w.postCommitTarget(inBuild)
	if dst == nil {
		dst = discardPostCommitEvents()
	}
	if keyboard && w.presented != nil {
		// Tab, cx.Focus, Agents and accessibility moving focus outside a
		// popup close it, as a click outside does (D057), except Popover.
		w.enqueueDismissFromFocus(w.presented.byID.get(id), dst)
	}
	prev := w.focusedNode()
	w.leaveDateSegmentTo(prev, id, dst)
	// Focus moving into the field's own menu is not a blur: the menu's Paste
	// must find the text as the user left it.
	if prev != nil && prev.kind == kindTextField && prev.tf.number != nil && !prev.tf.readOnly && !prev.disabled &&
		!onOrIn(id, joinID(prev.id, "menu")) {
		w.numberCommitTo(prev, dst) // on blur
	}
	if prev != nil && prev.kind == kindTextField && prev.tf.onBlur != nil && !prev.tf.readOnly && !prev.disabled &&
		!onOrIn(id, joinID(prev.id, "menu")) {
		*dst = append(*dst, postCommitEvent{
			kind:   postCommitFocusBlur,
			id:     prev.id,
			owner:  prev.owner,
			dir:    prev.ts.layoutDirection,
			th:     w.nodeTheme(prev),
			onBlur: prev.tf.onBlur,
		})
	}
	// Focus coming back from the element's own popup menu (a text field's
	// Copy) finds the field as the menu left it: selection and undo kept.
	back := id != "" && onOrIn(w.focus, joinID(id, "menu"))
	if prev != nil && prev.tf != nil && prev.tf.combo != nil {
		prev.tf.combo.state.close()
	}
	w.setFocusID(id)
	w.focusVisible = keyboard
	if isEditor(prev) {
		if st := w.states[prev.id]; st != nil && st.edit != nil {
			w.closeCompletion(prev, st.edit)
		}
	}
	if id != "" && !back {
		if n := w.focusedNode(); n != nil && n.kind == kindTextField {
			if ed := w.fieldEdit(n); ed != nil {
				if isEditor(n) {
					w.prepareFocusCompletion(n, ed, dst)
				}
			}
		}
	}
	w.markDirty()
	return true
}

func (w *windowRuntime) requestFocus(id string) { w.setFocus(id, true) }

// focusState is the window's focus at some point: the focused ID, the one
// before it and whether the ring shows.
type focusState struct {
	focus, before string
	visible       bool
}

// modalReturn is where focus returns when a modal closes.
type modalReturn struct {
	modal, focus string
	visible      bool
}

// commitModalFocus returns the focus to where it was when a modal that has
// closed appeared, if the focus was lost with it (APG dialog pattern), and
// remembers where it is when a modal appears; at is the focus at the start
// of the commit. A Dialog or an Overlay closed by a button gives the focus
// back to the element that opened it.
func (w *windowRuntime) commitModalFocus(f *frame, newModal bool, at focusState) {
	// Each Popover gets a fresh layer on a full build. Apply Escape's modal
	// scope to pointer and non-pointer light dismissal, leaving menus alone.
	if f.modal != nil {
		for _, root := range f.root.children[1:] {
			if a := root.layer; a != nil && a.popover && f.blocked(root) {
				a.noBackdropDismiss = true
			}
		}
	}

	back, fallback := modalReturn{}, ""
	var closed []string // modals closed in this commit
	for len(w.modalFocus) > 0 {
		top := w.modalFocus[len(w.modalFocus)-1]
		if m := f.byID.get(top.modal); m != nil && m.modal && !m.isHidden() {
			break
		}
		w.modalFocus = w.modalFocus[:len(w.modalFocus)-1]
		closed = append(closed, top.modal)
		if n := f.byID.get(top.focus); back.focus == "" && n != nil && n.focusable && !n.isHidden() && !n.disabled {
			if f.blocked(n) {
				// Under a modal that appeared meanwhile: it returns
				// there when that one closes.
				fallback = top.focus
			} else {
				back = top
			}
		}
	}
	if back.focus != "" && w.focus == "" {
		w.setFocusID(back.focus)
		w.focusVisible = back.visible
		w.markDirty()
	}
	if !newModal || f.modal.id == "" {
		return
	}
	saved := ""
	for _, id := range [...]string{at.focus, at.before, fallback} {
		// An element of a modal that closed meanwhile (a dialog replaced
		// by another) is gone for good; one merely absent may come back.
		inClosed := slices.ContainsFunc(closed, func(m string) bool { return onOrIn(id, m) })
		if n := f.byID.get(id); id != "" && !inClosed && (n == nil || !f.contains(f.modal, n)) {
			saved = id
			break
		}
	}
	w.modalFocus = append(w.modalFocus, modalReturn{modal: f.modal.id, focus: saved, visible: at.visible})
}

func (w *windowRuntime) moveFocus(delta int) {
	f := w.presented
	if f == nil {
		return
	}
	// After the move: closing a popup on the way may ask for focus too.
	defer w.refAsk.userMovedFocus()
	if cell := f.gridCellOf(f.byID.get(w.focus), f.modal); cell != nil {
		w.moveGridTab(cell, delta)
		return
	}
	list := f.focusOrderWith(w.toolbarFocus)
	if len(list) == 0 {
		return
	}
	if fo := f.byID.get(w.focus); fo != nil {
		// Tab cycles inside a WebView's built-in dialog.
		if card := webDialogOf(f, fo); card != nil && f.contains(card, fo) {
			inside := list[:0]
			for _, n := range list {
				if f.contains(card, n) {
					inside = append(inside, n)
				}
			}
			if list = inside; len(list) == 0 {
				return
			}
		}
	}
	idx := -1
	for i, n := range list {
		if n.id == w.focus {
			idx = i
			break
		}
	}
	if idx < 0 {
		if g := f.rovingTabOwner(f.byID.get(w.focus)); g != nil {
			// Focus is on a non-stop item inside a roving group (e.g. an
			// unselected radio): Tab moves on from the group's stop.
			idx = slices.IndexFunc(list, func(n *node) bool { return f.rovingTabOwner(n) == g })
		}
	}
	if !w.app.effectiveFullKeyboardAccess() {
		start := idx
		if start < 0 {
			if delta > 0 {
				start = len(list) - 1
			} else {
				start = 0
			}
		}
		for step := 1; step <= len(list); step++ {
			cand := (start + step*delta + len(list)) % len(list)
			if partialKeyboardFocusTarget(list[cand]) {
				w.moveFocusTo(list[cand])
				return
			}
		}
		return
	}
	switch {
	case idx < 0 && delta > 0:
		idx = 0
	case idx < 0:
		idx = len(list) - 1
	default:
		idx = (idx + delta + len(list)) % len(list)
	}
	w.moveFocusTo(list[idx])
}

func (w *windowRuntime) focusTargetValid(id string) bool {
	f := w.presented
	if f == nil || id == "" {
		return false
	}
	n := f.byID.get(id)
	return n != nil && n.takesFocus() && !n.isHidden() && !f.blocked(n)
}

func (w *windowRuntime) moveFocusTo(target *node) {
	if target == nil {
		return
	}
	if target.id == w.focus {
		w.setFocus(target.id, true)
		return
	}
	if w.rechecking || w.composing {
		return
	}
	if f := w.presented; f != nil && f.blocked(target) {
		w.setFocus(target.id, true)
		return
	}
	if w.presented != nil {
		if w.commitPhase == phaseIdle && !w.building {
			w.commitPhase = phaseInternal
			drained := false
			defer func() {
				if !drained {
					w.postCommitFocusDepth = 0
					clear(w.postCommit)
					if cap(w.postCommit) > postQueueShrinkCap {
						w.postCommit = nil
					} else {
						w.postCommit = w.postCommit[:0]
					}
					w.commitPhase = phaseIdle
				}
			}()
			w.enqueueDismissFromFocus(target, &w.postCommit)
			drained = true
			w.drainPostCommit()
			if len(w.waiters) != 0 && (w.closed || !w.focusTargetValid(target.id)) {
				w.resolveWaiters()
			}
			if w.canDeliverCancelCallbacks() {
				w.drainPointerInterrupts()
			}
		} else if dst := w.postCommitTarget(w.building); dst != nil {
			w.enqueueDismissFromFocus(target, dst)
		}
	}
	if w.closed || !w.focusTargetValid(target.id) {
		return
	}
	w.setFocus(target.id, true)
}

func partialKeyboardFocusTarget(n *node) bool {
	if n == nil {
		return false
	}
	if n.tf != nil || n.kind == kindWebView || n.list != nil {
		return true
	}
	switch n.role {
	case RoleTextField, RoleSearchBox, RoleSpinButton, RoleList, RoleTable, RoleTree, RoleGrid:
		return true
	}
	return false
}

func toKeyEvent(e platform.KeyEvent) KeyEvent {
	return KeyEvent{Key: KeyName(e.Key), Text: e.Text, Mods: Modifiers(e.Mods), Repeat: e.Repeat}
}

// editableTextInputKey reports whether a field should keep the key for
// text input. Some platforms deliver the text separately from the key.
func editableTextInputKey(e platform.KeyEvent) bool {
	if e.Mods&(platform.ModCmd|platform.ModCtrl) != 0 {
		return false
	}
	if e.Mods&^platform.ModShift == 0 {
		if e.Key == string(KeySpace) {
			return true
		}
		r, size := utf8.DecodeRuneInString(e.Key)
		if size == len(e.Key) && r != utf8.RuneError && unicode.IsPrint(r) {
			return true
		}
	}
	// Alt shortcuts can carry layout text even when only Option types it.
	return e.TextInputCandidate && strings.IndexFunc(e.Text, unicode.IsPrint) >= 0
}

// keyRecorder returns the focused element or ancestor that records
// keystrokes (DivElement.RecordKeys), not past a modal, or nil.
func (w *windowRuntime) keyRecorder() *node {
	for n := w.focusedNode(); n != nil && !w.presented.blocked(n); n = w.presented.parent(n) {
		if n.recordKeys != nil && !n.disabled {
			return n
		}
	}
	return nil
}

// syncKeyCapture tells the platform whether a recorder has focus, so that
// it also delivers keys it would otherwise handle itself (macOS menu
// shortcuts).
func (w *windowRuntime) syncKeyCapture() {
	if on := !w.isModalBlocked() && w.keyRecorder() != nil; on != w.keyCapture {
		w.keyCapture = on
		w.plat.SetKeyCapture(on)
	}
}

// key handles a key press or release; it returns true when consumed.
func (w *windowRuntime) key(pe platform.KeyEvent) bool {
	if w.presented == nil || w.closed {
		return false
	}
	if pe.Down {
		marks, ok := w.prepareDiscreteInput()
		if !ok {
			return !w.closed && (w.hidden || w.frozenTrayPanel())
		}
		defer w.markDiscreteInput(marks)
		w.metricKeyReclassify(pe)
	}
	if w.isModalBlocked() {
		return true
	}
	if !pe.Down {
		if fn := w.focusedNode(); fn != nil {
			if fwd := w.compositedHostForwarder(fn); fwd != nil {
				return fwd.HostKey(fn.id, pe)
			}
		}
		return false
	}
	e := toKeyEvent(pe)
	if e.Key == KeyEscape && e.Mods == 0 {
		w.cancelTextClick()
	}
	fn := w.focusedNode()
	if w.composing && e.Mods == 0 && fn != nil &&
		(fn.kind == kindTextField || (fn.kind == kindWebView && w.hostIsComposited(platform.HostWebView))) {
		switch e.Key {
		case KeyEnter, KeyEscape, KeyUp, KeyDown, KeyPageUp, KeyPageDown:
			// The input method owns confirmation, cancellation and candidate
			// navigation before any menu, layer or scroll container sees the key.
			return true
		}
	}
	if rec := w.keyRecorder(); rec != nil {
		// Recording a shortcut: every key goes to the recorder, nothing
		// else sees it.
		if !e.Repeat && validKey(e.Key) {
			rec.recordKeys(w.nodeContext(rec), e.Keystroke())
			w.afterHandler(rec.owner, causeEvent, rec.id)
		}
		return true
	}
	// The grid owns F2 and Tab in cell interaction, even in a multiline
	// editor that would otherwise insert a tab. Escape reaches the child first.
	if (e.Key == KeyF2 && e.Mods == 0) || (e.Key == KeyTab && e.Mods&^ModShift == 0) {
		if cell := w.presented.gridCellOf(fn, w.presented.modal); cell != nil && (e.Key != KeyF2 || fn.list == nil || fn.list.grid == nil) {
			if e.Key == KeyF2 {
				w.setFocus(cell.attrs.collection.id, true)
			} else if e.Mods == ModShift {
				w.moveGridTab(cell, -1)
			} else {
				w.moveGridTab(cell, 1)
			}
			return true
		}
	}
	if fn != nil && fn.kind == kindWebView && fn.wv.spec.Mode == platform.HostLive && w.supportsHost(platform.HostWebView) {
		if webViewExitKey(e.Keystroke()) {
			delta := 1
			if e.Mods&ModShift != 0 {
				delta = -1
			}
			w.moveFocus(delta)
			return true
		}
		if e.Mods&(ModCmd|ModCtrl) == 0 {
			if fwd := w.compositedHostForwarder(fn); fwd != nil {
				if e.Key == KeyEscape && e.Mods == 0 {
					if w.dnd != nil && w.dnd.active {
						w.cancelDrag()
						return true
					}
					if w.escapeMenuBar() || w.dismissTopLayer() {
						return true
					}
				}
				return fwd.HostKey(fn.id, pe)
			}
			return false
		}
	}
	if e.Key == "escape" && e.Mods == 0 && w.dnd != nil && !w.dnd.external && w.dnd.active {
		w.cancelDrag()
		return true
	}
	if e.Key == "escape" && e.Mods == 0 && (w.escapeSearch(fn) || w.escapeRangeCalendar(fn) || w.escapeMenuBar() || w.dismissTopLayer()) {
		return true
	}
	if fn != nil && fn.kind == kindTextField && !fn.disabled {
		if isEditor(fn) {
			// While composing, keys the input method let through (macOS
			// command chords, Edit menu actions) must not edit the text
			// under the composition.
			if !w.composing && w.editorKey(fn, e) {
				return true
			}
		} else if w.editKey(fn, e) {
			return true
		}
	}
	if fn != nil && w.selectableTextKey(fn, e) {
		return true
	}
	from := fn
	if from == nil {
		from = w.rootElement()
	}
	if (e.Key == "enter" || e.Key == "space") && e.Mods == 0 && fn != nil && fn.isBusy() &&
		fn.kind != kindTextField && (fn.role == RoleButton || fn.activatable() || fn.hasTextClick()) {
		return true
	}
	// The focused element and its ancestors first (as keydown bubbles in a
	// browser), then the application's key bindings.
	if w.bubbleKeyDown(from, e) {
		return true
	}
	if e.Key == KeyF10 && e.Mods == 0 && w.menuBarFocus != nil {
		// The application can bind F10 to an action in the content
		// which had focus before the menu bar received it.
		from = w.focusBeforeMenuBar()
		if from == nil {
			from = w.rootElement()
		}
	}
	// Skip both shortcut sources without consuming the key: the platform
	// delivers committed text only after an unhandled key press.
	editable := fn != nil && fn.kind == kindTextField && !fn.disabled && !fn.tf.readOnly
	if !editable || !editableTextInputKey(pe) {
		keys := e.Keystroke()
		for _, b := range w.app.bindings {
			if b.keys == keys && w.dispatchKeyAction(from, b.call) {
				return true
			}
		}
		for _, b := range w.app.menuBindings {
			if b.keys != keys {
				continue
			}
			if b.edit != MenuItemRoleNone {
				if w.runEditMenuRole(b.edit) {
					return true
				}
			} else if w.dispatchKeyAction(from, b.call) {
				return true
			}
		}
	}
	switch {
	case e.Key == "tab" && e.Mods == 0:
		w.leaveMenuBar()
		w.moveFocus(1)
		return true
	case e.Key == "tab" && e.Mods == ModShift:
		w.leaveMenuBar()
		w.moveFocus(-1)
		return true
	case e.Key == KeyF10 && e.Mods == 0:
		return !e.Repeat && w.toggleMenuBarFromKey(true)
	case e.Key == "alt" && e.Mods == 0 && !e.Repeat:
		// Backends deliver an isolated Alt gesture as a bare key press.
		return w.toggleMenuBarFromKey(false)
	case (e.Key == "enter" || e.Key == "space") && e.Mods == 0 && fn != nil && fn.keyActivatable():
		if fn.hasTextClick() {
			w.press(fn)
		} else if !w.dismissForActivation(fn) {
			w.activate(fn)
		}
		return true
	case e.Key == "escape" && e.Mods == 0 && w.trayPanel != nil:
		w.trayPanel.tray.ClosePanel()
		return true
	case e.Key == "escape" && fn != nil && fn.kind != kindWebView:
		w.setFocus("", false)
		return true
	case fn != nil && ((e.Key == "f10" && e.Mods == ModShift) || (e.Key == "menu" && e.Mods == 0)):
		return w.openContextMenu(fn)
	case e.Mods == 0 && fn != nil && !fn.disabled && fn.kind != kindTextField && fn.kind != kindWebView && w.rovingArrow(fn, e.Key):
		return true
	case e.Mods == 0 && fn != nil && fn.kind != kindTextField && fn.kind != kindWebView:
		return w.keyScroll(fn, e.Key)
	}
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		return fwd.HostKey(fn.id, pe)
	}
	return false
}

func (w *windowRuntime) dispatchKeyAction(from *node, call ActionCall) bool {
	err := w.dispatchIndirect(from, call)
	if err != nil {
		var nh ErrNoHandler
		var mb errModalBlocked
		if errors.As(err, &nh) || errors.As(err, &mb) {
			return false
		}
		w.app.reportError(err)
	}
	return true
}

// findContextMenu returns the first node in n's subtree with an explicit or
// widget context menu, ignoring fallback selectable-text menus.
func findContextMenu(n *node) *node {
	if n.isHidden() {
		return nil
	}
	if n.hasContextMenu() {
		return n
	}
	for _, c := range n.children {
		if m := findContextMenu(c); m != nil {
			return m
		}
	}
	return nil
}

// openContextMenu runs the context menu handler of n or its nearest
// ancestor with one, at n's center (keyboard, Agents).
func (f *frame) contextMenuTarget(n *node) (target, anchor *node, ok bool) {
	if row := menuRow(n); row != nil {
		if m := findContextMenu(row); m != nil {
			n = m
		}
	}
	if n.menuOpener == menuOpenerTabList {
		for _, tab := range n.children {
			if tab.selected && !tab.isHidden() && tab.hasContextMenu() {
				n = tab
				break
			}
		}
	}
	var fallback *node
	// Not past a modal: its ancestors are the content behind the dialog.
	for m := n; m != nil && !f.blocked(m); m = f.parent(m) {
		if m.menuOpener == menuOpenerBlockedTab {
			return nil, nil, true
		}
		if m.hasContextMenu() {
			return m, n, true
		}
		if fallback == nil && m.hasBuiltinSelectableMenu() {
			fallback = m
		}
	}
	return fallback, n, fallback != nil
}

func (w *windowRuntime) openContextMenu(n *node) bool {
	target, anchor, ok := w.presented.contextMenuTarget(n)
	if !ok || target == nil {
		return ok
	}
	p := w.presented.windowBounds(anchor).Center()
	if target.hasContextMenu() {
		w.dismissFrom(target) // a new menu closes other popups (D057)
		w.menuByKey = true
		target.onContextMenu(w.nodeContext(target), p.X, p.Y)
		w.menuByKey = false
		w.afterHandler(target.owner, causeEvent, target.id)
		return true
	}
	w.openSelectableTextMenu(target, p, true)
	return true
}

// menuRow returns the row of selectable List n whose menu the keyboard
// opens: the selected row or, with Selection, the row the keyboard is on.
func menuRow(n *node) *node {
	l := n.list
	if l == nil || !l.selectable {
		return nil
	}
	for _, c := range n.children {
		for _, row := range c.children {
			if l.multi == nil && row.selected {
				return row
			}
			if a := row.attrs; l.multi != nil && a != nil && a.row && a.index == l.cursorRow {
				return row
			}
		}
	}
	return nil
}

// leaveDateSegment commits a segment's edit before changing focus.
func (w *windowRuntime) leaveDateSegment(n *node, next string) {
	w.leaveDateSegmentTo(n, next, nil)
}

func (w *windowRuntime) leaveDateSegmentTo(n *node, next string, dst *[]postCommitEvent) {
	if n != nil && n.attrs != nil && n.attrs.dateSegment != nil && !n.disabled {
		n.attrs.dateSegment.leave(w.nodeContext(n), next, dst)
	}
}

// textInput delivers committed text (typing or IME commit).
func (w *windowRuntime) textInput(s string) {
	if w.closed || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() {
		return
	}
	if w.composing && w.menuAfterIME != "" {
		// A commit can also arrive without a preceding empty preedit.
		w.clearComposition()
		w.markDirty()
		w.discreteInputPending = true
	}
	fn := w.focusedNode()
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		w.clearComposition()
		fwd.HostIME(fn.id, platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: s})
		return
	}
	if fn == nil || fn.kind != kindTextField || fn.disabled || fn.tf.readOnly {
		return
	}
	if a := fn.attrs; a != nil && a.dateSegment != nil {
		a.dateSegment.text(w.nodeContext(fn), s)
		w.afterHandler(fn.owner, causeEvent, fn.id)
		return
	}
	ed := w.fieldEdit(fn)
	if ed == nil {
		return
	}
	s = sanitizeFor(fn, s)
	if s == "" && !ed.hasSelection() {
		return
	}
	prev := ed.text
	ed.record(editTyping)
	ed.insert(s)
	w.fieldChanged(fn, ed)
	if isEditor(fn) && ed.text != prev {
		w.requestCompletion(fn, ed, TriggerTyping)
	}
}

// preeditInput shows the input method's composition in the focused
// self-drawn field; while it is not empty, focus cannot be moved
// programmatically. The bound value only changes when text is committed.
func (w *windowRuntime) preeditInput(s string, caret int) {
	if w.closed || w.isModalBlocked() {
		if w.composing {
			w.cancelComposition()
		}
		return
	}
	if s == "" && w.composing && w.menuAfterIME != "" {
		// Flush the handoff before a key arriving in the same platform turn.
		w.discreteInputPending = true
		w.markDirty()
	}
	fn := w.focusedNode()
	caret = max(0, min(len(s), caret))
	for caret > 0 && caret < len(s) && !utf8.RuneStart(s[caret]) {
		caret--
	}
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		if s == w.preedit && caret == w.preeditCaret && w.composing == (s != "") {
			return
		}
		w.preedit, w.preeditCaret = s, caret
		w.composing = s != ""
		w.compRevision++
		fwd.HostIME(fn.id, platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: s, Caret: caret})
		return
	}
	if fn == nil || fn.kind != kindTextField || fn.disabled || fn.tf.readOnly || w.fieldEdit(fn) == nil {
		s, caret = "", 0
	} else {
		raw := s
		s = sanitizeLine(raw)
		if len(s) != len(raw) {
			caret = len(sanitizeLine(raw[:caret]))
		}
	}
	if s == w.preedit && caret == w.preeditCaret && w.composing == (s != "") {
		return
	}
	w.preedit, w.preeditCaret = s, caret
	w.composing = s != ""
	w.compRevision++
	if w.composing && isEditor(fn) {
		w.closeCompletion(fn, w.fieldEdit(fn)) // the candidate window takes its place
	}
	if fn != nil && fn.kind == kindTextField {
		w.requestAreaCaret(fn, w.fieldEdit(fn), 0)
	}
	w.markDirty()
}

// leavePreedit ends the composition of a self-drawn field when the user
// clicks focus to id elsewhere: committed to the field where the platform
// does that (macOS), dropped otherwise. The platform cancels it in the
// input method when the focused field changes. Programmatic focus moves
// stay blocked.
func (w *windowRuntime) leavePreedit(id string) {
	w.leavePreeditTo(id, nil)
}

func (w *windowRuntime) leavePreeditTo(id string, hostIMEs *[]pendingHostIME) {
	if !w.composing || id == w.focus {
		return
	}
	fn := w.focusedNode()
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		pre := w.preedit
		w.clearComposition()
		ev := platform.HostIMEEvent{Kind: platform.HostIMEPreedit}
		if pre != "" && w.plat != nil && w.plat.CommitsCompositionOnBlur() {
			ev = platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: pre}
		}
		if hostIMEs != nil {
			*hostIMEs = append(*hostIMEs, pendingHostIME{id: fn.id, ev: ev})
		} else {
			fwd.HostIME(fn.id, ev)
		}
		return
	}
	pre := w.preedit
	w.clearComposition()
	w.markDirty()
	if pre == "" || fn == nil || fn.kind != kindTextField || fn.disabled || w.plat == nil || !w.plat.CommitsCompositionOnBlur() {
		return
	}
	if ed := w.fieldEdit(fn); ed != nil {
		ed.record(editTyping)
		ed.insert(sanitizeFor(fn, pre))
		if w.commitPhaseKind() == phaseInternal {
			w.fieldChangedTo(fn, ed, &w.postCommit)
		} else {
			w.fieldChanged(fn, ed)
		}
	}
}

// cancelComposition discards any active self-drawn IME composition and resets
// the platform's text input state when hiding a tray panel.
func (w *windowRuntime) cancelComposition() {
	if w.composing {
		w.endHostComposition(w.focus)
		w.clearComposition()
		w.markDirty()
	}
	if w.plat != nil && w.lastTextInput.active {
		w.plat.SetTextInput(nil)
		w.lastTextInput = textInputSyncState{}
	}
}

// preeditIn returns the composition to show in field n and its caret.
func (w *windowRuntime) preeditIn(n *node) (string, int) {
	if !w.composing || w.preedit == "" || n.id == "" || w.focus != n.id {
		return "", 0
	}
	return w.preedit, w.preeditCaret
}

// withPreedit returns the editor text with the composition pre in place of
// the selection, the composition's start and the display caret.
func withPreedit(ed *editState, pre string, preCaret int) (shown string, start, caret int) {
	a, c := ed.selRange()
	return ed.text[:a] + pre + ed.text[c:], a, a + preCaret
}

// selectableTextKey handles mod-a (select all) and mod-c (copy when a
// selection exists) on a selectable text node.
func (w *windowRuntime) selectableTextKey(fn *node, e KeyEvent) bool {
	if !fn.selectable || e.Mods != modKey() {
		return false
	}
	// mod-c copies a selection; without one it falls through so key
	// bindings (for example an app-level copy action) still work.
	sel := w.textSelection(fn)
	switch {
	case e.Key == "a":
		w.cancelTextClick()
		w.setSelectionOwner(fn.id)
		sel.selectAll()
		w.markDirty()
		return true
	case e.Key == "c" && sel.hasSelection():
		w.app.writeClipboardText(sel.selected())
		return true
	}
	return false
}

// bubbleKeyDown offers e to the OnKeyDown handlers of from and its
// ancestors, nearest first, and reports whether one handled it. Not past a
// modal: its ancestors are the content behind the dialog.
func (w *windowRuntime) bubbleKeyDown(from *node, e KeyEvent) bool {
	for n := from; n != nil && !w.presented.blocked(n); n = w.presented.parent(n) {
		if n.onKeyDown != nil && !n.disabled && n.onKeyDown(w.targetContext(n.owner, from), e) {
			w.afterHandler(n.owner, causeEvent, n.id)
			return true
		}
	}
	return false
}

func (w *windowRuntime) submitField(n *node) {
	cx := w.nodeContext(n)
	if isEditor(n) {
		if ed := w.fieldEdit(n); ed != nil {
			w.closeCompletion(n, ed)
		}
	}
	if n.tf.onSubmit != nil {
		n.tf.onSubmit(cx)
	}
	if n.action != nil {
		if err := w.dispatch(n, n.action); err != nil {
			w.app.reportError(err)
		}
	}
	if n.role == RoleSearchBox && n.tf.combo != nil {
		n.tf.combo.state.close()
		w.markDirty()
	}
	w.afterHandler(n.owner, causeEvent, n.id)
}

// scrollIntoView adjusts scroll containers so n is visible.
func (w *windowRuntime) scrollIntoView(n *node) {
	box := n.bounds
	changed := false
	for f, c := w.presented, n; f.parent(c) != nil; c = f.parent(c) {
		p := f.parent(c)
		box = box.translate(f.toParentSpace(c)) // past a layer root: to its anchor's content
		if p.scrollable {
			box = box.translate(p.scrollShift()) // to p's own space
			to, scrolled := w.scrollToShow(p, box)
			changed = changed || scrolled
			box.X -= (to.X - p.scroll.X) * p.zoom
			box.Y -= (to.Y - p.scroll.Y) * p.zoom
			if visible := box.Intersect(p.paddingBox()); !visible.Empty() {
				box = visible
			}
		}
	}
	if changed {
		w.markDirty()
	}
}

// scrollToShow immediately scrolls p to reveal box, the bounds in p's own
// space of a descendant after any inner containers are scrolled.
func (w *windowRuntime) scrollToShow(p *node, box Rect) (Point, bool) {
	st := w.state(p.id)
	before := st.scroll
	canceled := w.cancelScroll(p.id)
	if canceled {
		st.setScroll(p.scroll)
	}
	to := revealScrollTarget(p, box, st.scroll, w.presented.scale)
	st.setScroll(to)
	return to, canceled || to != before || to != p.scroll
}
