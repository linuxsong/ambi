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

func (w *windowRuntime) pointer(e platform.PointerEvent) {
	if w.isClosingOrClosed() {
		return
	}
	if e.Kind == platform.PointerDown {
		w.imeCommitPending = false
	}
	if !w.canAcceptSyncInput() {
		if e.Kind == platform.PointerCancel {
			w.pointerCancelBusy(e)
		} else {
			w.enqueuePendingPointer(e)
		}
		return
	}
	if e.Kind == platform.PointerCancel {
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.pointerCancelBody(e)
		w.finishInputDispatch(scope)
		return
	}
	if w.presented == nil {
		return
	}
	scope := w.enterInputDispatch(e.Kind == platform.PointerDown || e.Kind == platform.PointerUp)
	defer w.abortInputDispatch(scope)
	w.pointerBody(e, false, w.hideGeneration)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) pointerBody(e platform.PointerEvent, fromQueue bool, expectedHideGen uint64) {
	if w.presented == nil || w.isClosingOrClosed() {
		return
	}
	w.interact.recordPointerEdge(e)
	prevCtx := w.interact.pushDiscreteInputCtx(e)
	defer w.interact.popDiscreteInputCtx(prevCtx)
	if e.Kind == platform.PointerDown || e.Kind == platform.PointerUp {
		marks, flushScope, ok := w.preparePointerDiscreteInput()
		w.lockInputAfterFlush()
		if !ok {
			if e.Kind == platform.PointerUp && !w.closed {
				w.flushAbortReleaseUp(flushScope, e)
			}
			return
		}
		if fromQueue && w.hideGeneration != expectedHideGen {
			return
		}
		if w.isModalBlocked() {
			if fromQueue {
				return
			}
			if e.Kind == platform.PointerDown && e.Button == platform.ButtonLeft {
				blocker, byFP := w.modalBlock()
				w.bounceModalBlock(blocker, byFP)
			}
			return
		}
		defer w.markDiscreteInput(marks)
	}
	f := w.presented
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		if e.Kind == platform.PointerDown && e.Button == platform.ButtonLeft {
			w.bounceModalBlock(blocker, byFP)
		}
		return
	}
	p := Point{e.X, e.Y}
	var downHit, downRegionNode *node
	var downRegion windowRegion
	if e.Kind == platform.PointerDown {
		downHit, downRegion, downRegionNode = f.windowHit(p)
		if w.hostDownCaptureConflict(f, downHit, downRegion, downRegionNode, e, p) {
			return
		}
	}
	w.interact.pointerPos, w.interact.pointerIn = p, e.Kind != platform.PointerLeave
	w.clearMovedMenuKeyAt(f, p, !w.interact.pointerIn)
	w.interact.pointerMods = Modifiers(e.Mods)
	defer func() { w.interact.pointerMods = 0 }()
	if w.app.scrollbarPolicyKnown || f.autoHideScrollbars() {
		defer w.scrollbarPointerChanged(f)
	}
	switch e.Kind {
	case platform.PointerMove:
		if c := &w.interact.textClick; c.id != "" && c.stop == nil && w.beyondDragThreshold(Point{c.event.X, c.event.Y}, p) {
			w.cancelTextClick()
		}
		if w.interact.primary.gesture.linkPressID != "" && w.beyondDragThreshold(w.interact.primary.gesture.linkPressAt, p) {
			w.interact.primary.gesture.linkPressID = ""
		}
		if w.moveFromTitleBar(p) {
			return
		}
		if w.interact.scroll.id != "" {
			if n := f.byID.get(w.interact.scroll.id); n != nil && !n.isHidden() && !n.isBusy() && !f.blocked(n) && (!n.multilineField() || !n.disabled) {
				w.dragScrollbar(f, n, p)
			} else {
				w.interact.scroll = scrollbarDragState{}
			}
			return
		}
		if w.dragMove(p) {
			return
		}
		if hc := w.interact.host.captureID; hc != "" {
			if n := f.byID.get(hc); n != nil && (w.interact.host.captureSt == nil || (w.hosts[hc] == w.interact.host.captureSt && !w.closedHosts[hc])) {
				if fwd := w.compositedHostForwarder(n); fwd != nil {
					w.updateCursor(f, n)
					local := e
					local.X, local.Y = hostLocalPoint(n, p)
					fwd.HostPointer(n.id, local)
					return
				}
			}
			w.interact.clearHostCapture()
		}
		hit := w.updateHover(f, p)
		if w.inputRevoked() || w.presented != f {
			return
		}
		if w.menuBarFocus != nil && w.captureID() == "" {
			w.hoverMenuBar(f, hit)
		}
		w.pointerMoved(f, p, Modifiers(e.Mods))
		if w.inputRevoked() || w.presented != f {
			return
		}
		capID := w.captureID()
		if capID == "" {
			if fwd := w.compositedHostForwarder(hit); fwd != nil {
				w.interact.setHostHover(hit.id, w.hosts[hit.id])
				local := e
				local.X, local.Y = hostLocalPoint(hit, p)
				fwd.HostPointer(hit.id, local)
			}
		}
		if n := f.byID.get(capID); n != nil {
			if n.kind == kindTextField {
				// Beyond a multi-line field's top or bottom the frame
				// clock scrolls it (autoScroll) and the selection ends on
				// the edge line, which the scroll keeps in view.
				at, auto := w.trackAreaSelection(n, p)
				w.fieldPointer(n, at, true)
				if ed := w.fieldEdit(n); ed != nil {
					if w.interact.matchesSelectUnit(n.id) {
						ed.extendUnit(w.interact.selectUnit, ed.caret)
					}
					if !auto {
						w.requestAreaCaret(n, ed, 0)
					}
				}
			}
			if n.selectable && (w.interact.textClick.id != n.id || w.interact.textClick.stop != nil) {
				w.textPointer(n, p, true)
			}
			if n.onDrag != nil && !n.disabled && w.interact.isCapturedID(n.id) {
				w.drag(n, DragMove, p)
			}
		}
	case platform.PointerDown:
		w.cancelTextClick()
		primary := e.Button == platform.ButtonLeft
		if primary {
			w.interact.primary.gesture.suppressPress = false
			w.interact.primary.gesture.linkPressID = ""
		}
		hit, region, regionNode := downHit, downRegion, downRegionNode
		w.updateHoverHit(f, hit)
		w.hideTooltip()
		suppress := w.dismissLayers(hit, p, primary)
		// OnDismiss can open a modal and cancel the press on this stack.
		if w.inputRevoked() || w.buttonCanceled(e.Button) || w.presented != f && w.presented.blocked(hit) {
			return
		}
		if w.presented == f && w.hostDownCaptureConflict(f, hit, region, regionNode, e, p) {
			return
		}
		if primary {
			w.interact.primary.gesture.suppressPress = suppress
		}
		if w.titleBar != nil {
			if e.Button == platform.ButtonLeft {
				w.titleBar.moveArmed = false
			}
			if region != windowDrag || w.interact.primary.gesture.suppressPress || e.Button != platform.ButtonLeft {
				w.titleBar.firstPress = time.Time{}
			}
		}
		if region == windowControl {
			if e.Button == platform.ButtonLeft {
				w.cancelDrag()
				w.capturePress(regionNode)
			}
			return
		}
		if e.Button == platform.ButtonRight {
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
			if fwd := w.compositedHostForwarder(hit); fwd != nil {
				origSt := w.hosts[hit.id]
				if hit.focusable && hit.id != "" {
					w.leavePreedit(hit.id)
					w.setFocus(hit.id, false)
				}
				w.forwardHostPointerDown(f, hit, e, p, origSt, true)
				return
			}
			if region == windowDrag {
				w.titleBarPress(e, p)
			}
			return
		}
		if region == windowDrag && !w.interact.primary.gesture.suppressPress {
			w.titleBarPress(e, p)
			return
		}
		if hit == nil {
			return
		}
		if e.Button == platform.ButtonMiddle {
			w.interact.middlePress = ""
			if t := target(f, hit, func(n *node) bool { return n.onMiddle != nil && n.id != "" }); t != nil {
				w.interact.middlePress = t.id
				return
			}
			if !w.interact.primary.gesture.suppressPress {
				w.forwardHostPointerDown(f, hit, e, p, nil, false)
			}
			return
		}
		if e.Button != platform.ButtonLeft {
			return
		}
		if n, axis := f.scrollbarAt(hit, p, true); n != nil {
			g := f.window(n)
			q, vis := g.unmap(p), g.visible() // in n's space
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
			w.interact.nextToken++
			w.interact.scroll = scrollbarDragState{
				token:      w.interact.nextToken,
				id:         n.id,
				grab:       grab,
				horizontal: axis == scrollbarHorizontal,
			}
			w.dragScrollbar(f, n, p)
			return
		}
		linkText := f.richLinkParent(hit)
		wasFocused := w.focus
		fn := target(f, hit, func(n *node) bool { return n.focusable && n.id != "" })
		if fn == hit && linkText != nil && linkText.selectable && e.Clicks >= 2 {
			fn = linkText
		}
		if fn != nil {
			w.leavePreedit(fn.id)
			// The title's activation moves focus after saving where it was.
			if fn.menuOpener != menuOpenerBarTitle {
				w.setFocus(fn.id, false)
			}
		} else if c := labelTarget(f, hit); c != nil {
			w.leavePreedit(c.id)
			w.setFocus(c.id, false)
		} else if card := webDialogOf(f, hit); card != nil {
			// A press on a WebView's built-in dialog or the page under it
			// moves focus into the dialog.
			if fo := f.byID.get(w.focus); fo == nil || !f.contains(card, fo) {
				if t := webDialogFocus(f, card); t != nil {
					w.leavePreedit(t.id)
					w.setFocus(t.id, false)
				}
			}
		} else if fo := f.byID.get(w.focus); fo != nil && !f.contains(fo, hit) && !f.inToast(hit) {
			// Toasts do not take focus, and clicking them keeps it.
			w.leavePreedit("")
			w.setFocus("", false)
		}
		if w.focus != wasFocused {
			w.refAsk.userMovedFocus()
		}
		if w.inputRevoked() || w.buttonCanceled(e.Button) || w.presented != f {
			return
		}
		t := target(f, hit, pointerPressTarget)
		if t == hit && linkText != nil {
			if linkText.selectable && e.Clicks >= 2 {
				t = linkText
			} else if e.Clicks == 1 && !w.interact.primary.gesture.suppressPress {
				w.interact.primary.gesture.linkPressID, w.interact.primary.gesture.linkPressAt = t.id, p
			}
		}
		w.armDrag(hit, t, p)
		if w.inputRevoked() || w.buttonCanceled(e.Button) || w.presented != f {
			return
		}
		if t == nil {
			if !w.interact.primary.gesture.suppressPress {
				w.forwardHostPointerDown(f, hit, e, p, nil, false)
			}
			return
		}
		if t.isBusy() {
			return
		}
		tok := w.capturePress(t)
		if d := w.interact.dnd; d != nil && !d.active && !d.external {
			d.pressID, d.pressToken = t.id, tok
		}
		if t.onDrag != nil {
			w.drag(t, DragStart, p)
			if !w.canContinueGesture(tok) || w.presented != f {
				return
			}
		}
		if t.selectable {
			w.setSelectionOwner(t.id)
			w.interact.selectUnit = selectUnit{}
			w.textPointer(t, p, e.Mods&platform.ModShift != 0)
			if e.Clicks >= 2 {
				w.interact.selectUnit = w.textSelection(t).selectClicks(e.Clicks, true, false)
				w.interact.selectUnit.token = tok
				w.interact.selectUnit.id = t.id
			}
			if t.hasTextClick() && t == hit && !w.interact.primary.gesture.suppressPress && e.Clicks == 1 && e.Mods == 0 {
				w.beginTextClick(t, p, tok)
			}
		}
		if t.kind == kindTextField {
			w.setSelectionOwner("")
			w.fieldPointer(t, p, e.Mods&platform.ModShift != 0)
			w.interact.selectUnit = selectUnit{}
			if ed := w.fieldEdit(t); ed != nil {
				if e.Clicks >= 2 && t.tf != nil {
					w.interact.selectUnit = ed.selectClicks(e.Clicks, t.tf.multiline, t.tf.secure)
					w.interact.selectUnit.token = tok
					w.interact.selectUnit.id = t.id
				}
				w.requestAreaCaret(t, ed, 0)
			}
		}
	case platform.PointerUp:
		w.pointerUp(f, p, e, true)
	case platform.PointerLeave:
		w.leaveHostHover(e.Mods)
		w.setHoverChain(nil)
		w.scheduleTooltip("")
	}
}

func (w *windowRuntime) pointerUp(f *frame, p Point, e platform.PointerEvent, deliver bool) {
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	w.pointerUpBody(f, p, e, deliver)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) pointerUpBody(f *frame, p Point, e platform.PointerEvent, deliver bool) {
	if id, st, shouldForward, matched := w.interact.matchHostUp(e.Button); matched {
		if deliver && shouldForward {
			if n := f.byID.get(id); n != nil && (st == nil || (w.hosts[id] == st && !w.closedHosts[id])) {
				if fwd := w.compositedHostForwarder(n); fwd != nil {
					local := e
					local.X, local.Y = hostLocalPoint(n, p)
					fwd.HostPointer(n.id, local)
				}
			}
			w.updateHover(f, p)
		}
		return
	}
	if e.Button == platform.ButtonRight {
		return // Right presses open menus on down and do not own left capture.
	}
	if deliver && e.Button == platform.ButtonLeft && w.titleBar != nil && w.titleBar.moveArmed {
		w.titleBar.moveArmed = false
		return
	}
	if e.Button == platform.ButtonMiddle {
		id := w.interact.middlePress
		w.interact.middlePress = ""
		if deliver {
			if n := f.byID.get(id); n != nil && !n.disabled && !n.isBusy() && n.onMiddle != nil {
				if hit := f.hitTest(p); hit != nil && f.contains(n, hit) {
					n.onMiddle(w.nodeContext(n))
					w.afterHandler(n.owner, causeEvent, n.id)
				}
			}
		}
		return
	}
	suppressed := w.interact.primary.gesture.suppressPress
	linkID, linkAt := w.interact.primary.gesture.linkPressID, w.interact.primary.gesture.linkPressAt
	w.interact.primary.gesture.suppressPress = false
	w.interact.primary.gesture.linkPressID = ""
	if deliver && w.buttonCanceled(e.Button) {
		return
	}
	if w.interact.scroll.id != "" {
		w.interact.scroll = scrollbarDragState{}
		return
	}
	if deliver && w.dragRelease(p) {
		return
	}
	if !deliver && w.interact.dnd != nil && !w.interact.dnd.external {
		w.endDrag(false)
	}
	if !deliver {
		plan := w.retireButtonCaptureInternal(e.Button)
		w.applyTeardownPaintOnly(&plan)
		return
	}
	id, gs, needDirty := w.beginNormalUp()
	if id == "" {
		return
	}
	defer w.interact.finishNormalUp(gs.token)
	if needDirty {
		w.markDirty()
	}
	if n := w.presentedNode(id); n.pressStyle() {
		w.markPaintState(id)
	}
	n := f.byID.get(id)
	if n != nil && n.onDrag != nil && !n.disabled {
		w.dragWithStart(n, DragEnd, p, gs.dragStart)
		if !w.canContinueGesture(gs.token) {
			return
		}
	}
	if suppressed {
		return
	}
	hit := f.hitTest(p)
	w.releaseTextClick(f, id, hit, p, gs.token)
	if !w.canContinueGesture(gs.token) {
		return
	}
	if n != nil && !n.disabled && !n.isBusy() && hit != nil && f.contains(n, hit) {
		if n.activatable() {
			if f.richLinkParent(n) == nil || linkID == id && !w.beyondDragThreshold(linkAt, p) {
				w.activate(n)
				if !w.canContinueGesture(gs.token) {
					return
				}
			}
		}
		if e.Clicks == 2 && n.onDoubleClick != nil {
			n.onDoubleClick(w.nodeContext(n))
			w.afterHandler(n.owner, causeEvent, n.id)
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

func (w *windowRuntime) capturePress(n *node) gestureToken {
	w.interact.areaDrag = areaSelectionDrag{}
	press := n.pressStyle()
	st := w.states[n.id]
	if st == nil && press {
		st = w.state(n.id)
	}
	if st != nil {
		st.setPressed(true)
	}
	tok := w.interact.armCapture(n.id, w.interact.pointerPos, n.onDrag != nil)
	if press {
		w.markPaintState(n.id)
	}
	return tok
}

func (w *windowRuntime) releasePress(endSelection bool) string {
	id := w.captureID()
	if id == "" {
		return ""
	}
	w.interact.primary.gesture = gestureState{}
	if endSelection {
		w.endSelecting(id)
	}
	if st := w.states[id]; st != nil {
		st.setPressed(false)
	}
	if n := w.presentedNode(id); n.pressStyle() {
		w.markPaintState(id)
	}
	return id
}

func (w *windowRuntime) updateHover(f *frame, p Point) *node {
	hit := f.hitTest(p)
	w.updateHoverHit(f, hit)
	return hit
}

func (w *windowRuntime) updateHoverHit(f *frame, hit *node) {
	if w.interact.host.hoverID != "" && !w.interact.hasActiveHostCapture() && (hit == nil || hit.id != w.interact.host.hoverID) {
		w.leaveHostHover(platform.Modifiers(w.interact.pointerMods))
	}
	var chain []string
	if !w.interact.hover.scratchOwned {
		w.interact.hover.scratchOwned = true
		chain = w.interact.hover.scratch[:0]
		w.interact.hover.scratch = nil
	}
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
	if n, _ := f.scrollbarAt(hit, w.interact.pointerPos, true); n != nil && n.multilineField() {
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
	owned := w.interact.hover.scratchOwned
	if slices.Equal(chain, w.interact.hover.chain) {
		if owned {
			clear(chain)
			w.interact.hover.scratch = chain[:0]
			w.interact.hover.scratchOwned = false
		}
		return
	}
	next := chain
	if owned {
		if len(chain) > 0 {
			next = slices.Clone(chain)
		} else {
			next = nil
		}
		clear(chain)
		w.interact.hover.scratch = chain[:0]
		w.interact.hover.scratchOwned = false
	}
	old := w.interact.hover.chain
	left, entered := hoverChanges(old, next)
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
	w.interact.hover.chain = next
	if len(left) != 0 {
		w.pointerLeft(old, next)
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

func (w *windowRuntime) drag(n *node, phase DragPhase, p Point) {
	w.dragWithStart(n, phase, p, w.interact.primary.gesture.dragStart)
}

func (w *windowRuntime) dragWithStart(n *node, phase DragPhase, p, start Point) {
	f := w.presented
	l, s := f.local(n, p), n.localSize(f.scale)
	n.onDrag(w.nodeContext(n), DragEvent{Phase: phase, X: p.X, Y: p.Y, DX: p.X - start.X, DY: p.Y - start.Y,
		LocalX: l.X, LocalY: l.Y, Width: s.Width, Height: s.Height})
	w.afterHandler(n.owner, causeEvent, n.id)
}

// dragScrollbar scrolls n so the thumb follows the pointer at p, in window
// coordinates (f: the presented frame).
func (w *windowRuntime) dragScrollbar(f *frame, n *node, p Point) {
	sc := w.interact.scroll
	if sc.id == "" || w.inputRevoked() {
		return
	}
	if n == nil || n.id != sc.id || n.isHidden() || n.isBusy() || f.blocked(n) || (n.multilineField() && n.disabled) {
		w.interact.scroll = scrollbarDragState{}
		return
	}
	g := f.window(n)
	p, vis := g.unmap(p), g.visible()
	st := w.state(n.id)
	w.interruptScroll(n, st)
	if w.inputRevoked() || w.interact.scroll.id != sc.id || w.interact.scroll.token != sc.token {
		return
	}
	if sc.horizontal {
		track, ok := n.hScrollbar(vis)
		th := n.hThumb(vis)
		if !ok || n.scrollSpanX() <= 0 {
			w.interact.scroll = scrollbarDragState{}
			return
		}
		if span := track.Width - th.Width; span > 0 {
			st.setScrollX(clampf(n.scrollMin.X+(p.X-sc.grab-track.X)/span*n.scrollSpanX(), n.scrollMin.X, n.scrollMax.X))
			w.markDirty()
		}
		return
	}
	track, ok := n.scrollbar(vis)
	th := n.thumb(vis)
	if !ok || n.scrollSpanY() <= 0 {
		w.interact.scroll = scrollbarDragState{}
		return
	}
	if span := track.Height - th.Height; span > 0 {
		st.setScrollY(clampf(n.scrollMin.Y+(p.Y-sc.grab-track.Y)/span*n.scrollSpanY(), n.scrollMin.Y, n.scrollMax.Y))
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
	if !w.inInputDispatch() && !w.producingFrame && !w.building && !w.closed && w.hasPendingSafeExitWork() {
		w.runInputSafeExit()
	} else if len(w.waiters) != 0 {
		w.resolveWaiters()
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
			if !w.inInputDispatch() && !w.producingFrame && !w.building && !w.closed && w.hasPendingSafeExitWork() {
				w.runInputSafeExit()
			} else if len(w.waiters) != 0 && (w.closed || !w.focusTargetValid(target.id)) {
				w.resolveWaiters()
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
	if w.isClosingOrClosed() || w.presented == nil {
		return false
	}
	if pe.Down {
		w.imeCommitPending = false
	}
	if w.isModalBlocked() {
		return true
	}
	if !w.canAcceptSyncInput() {
		return pe.Down
	}
	scope := w.enterInputDispatch(pe.Down)
	defer w.abortInputDispatch(scope)
	handled := w.keyBody(pe)
	w.finishInputDispatch(scope)
	return handled
}

func (w *windowRuntime) keyBody(pe platform.KeyEvent) bool {
	if w.isClosingOrClosed() || w.presented == nil {
		return false
	}
	if pe.Down {
		marks, ok := w.prepareDiscreteInput()
		w.lockInputAfterFlush()
		if !ok {
			return !w.isClosingOrClosed() && w.presented != nil && (w.hidden || w.frozenTrayPanel() || w.isModalBlocked())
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
					if w.interact.dnd != nil && w.interact.dnd.active {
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
	if e.Key == "escape" && e.Mods == 0 && w.interact.dnd != nil && !w.interact.dnd.external && w.interact.dnd.active {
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
	if w.isClosingOrClosed() {
		return
	}
	if !w.canAcceptSyncInput() && !w.inNativeIMETransaction() {
		w.enqueuePendingText(s)
		return
	}
	scope := w.enterIMEInputDispatch()
	defer w.abortInputDispatch(scope)
	w.textInputBody(s)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) textInputBody(s string) {
	w.imeCommitPending = false
	if w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() {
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

func (w *windowRuntime) hostDownCaptureConflict(f *frame, hit *node, region windowRegion, regionNode *node, e platform.PointerEvent, p Point) bool {
	if region == windowControl || hit == nil || hit.id == "" || w.compositedHostForwarder(hit) == nil {
		return false
	}
	st := w.hosts[hit.id]
	l := &w.interact
	if st == nil || l.host.captureID == "" || (l.host.captureID == hit.id && l.host.captureSt == st) ||
		l.host.captureSt == nil || w.hosts == nil || w.hosts[l.host.captureID] != l.host.captureSt || w.closedHosts[l.host.captureID] {
		return false
	}
	// Preserve dismissable layer teardown before blocking cross-host presses.
	primary := e.Button == platform.ButtonLeft
	for i := len(f.root.children) - 1; i >= 1; i-- {
		layerNode := f.root.children[i]
		if layerNode.layer != nil && layerNode.layer.scrim {
			if primary && f.scrimPress(layerNode, hit, p) && (w.dismissedIn != f || !w.dismissed[layerNode]) {
				return false
			}
			continue
		}
		if dismiss, _ := f.layerPress(layerNode, hit); dismiss && (w.dismissedIn != f || !w.dismissed[layerNode]) {
			return false
		}
	}
	switch e.Button {
	case platform.ButtonRight:
		for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
			if n.menuOpener == menuOpenerBlockedTab || n.hasContextMenu() || n.hasBuiltinSelectableMenu() {
				return false
			}
			if n.kind == kindWebView && w.compositedHostForwarder(n) != nil {
				break
			}
			if region == windowDrag && (n == regionNode || n.layer != nil || n.kind == kindWebView) {
				break
			}
		}
		return true
	case platform.ButtonMiddle:
		return target(f, hit, func(n *node) bool { return n.onMiddle != nil && n.id != "" }) == nil
	case platform.ButtonLeft:
		if region == windowDrag || target(f, hit, pointerPressTarget) != nil {
			return false
		}
		sb, _ := f.scrollbarAt(hit, p, true)
		return sb == nil
	default:
		return false
	}
}

func (w *windowRuntime) forwardHostPointerDown(f *frame, hit *node, e platform.PointerEvent, p Point, origSt *hostState, matchOrig bool) {
	if hit == nil || hit.id == "" || w.inputRevoked() || w.buttonCanceled(e.Button) || w.presented != f {
		return
	}
	fwd := w.compositedHostForwarder(hit)
	if fwd == nil {
		return
	}
	st := w.hosts[hit.id]
	if st == nil || (matchOrig && st != origSt) {
		return
	}
	if !w.canAcquireHostCapture(hit.id, st) {
		return
	}
	w.interact.setHostHover(hit.id, st)
	w.interact.setHostCapture(hit.id, st, e.Button)
	local := e
	local.X, local.Y = hostLocalPoint(hit, p)
	fwd.HostPointer(hit.id, local)
}

// preeditInput shows the input method's composition in the focused
// self-drawn field; while it is not empty, focus cannot be moved
// programmatically. The bound value only changes when text is committed.
func (w *windowRuntime) preeditInput(s string, caret int) {
	if w.isClosingOrClosed() {
		return
	}
	scope := w.enterIMEInputDispatch()
	defer w.abortInputDispatch(scope)
	editScope := w.enterNativeEdit()
	defer w.abortNativeEdit(editScope)
	w.preeditInputBody(s, caret)
	w.finishNativeEdit(editScope)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) preeditInputBody(s string, caret int) {
	if w.isClosingOrClosed() || w.isModalBlocked() {
		w.imeCommitPending = false
		if w.composing {
			w.cancelComposition()
		}
		return
	}
	wasComposing := w.composing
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
		if w.composing {
			w.imeCommitPending = false
		} else if wasComposing {
			w.imeCommitPending = true
		}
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
	if w.composing {
		w.imeCommitPending = false
	} else if wasComposing {
		w.imeCommitPending = true
	}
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
			if st := w.hosts[fn.id]; st != nil {
				*hostIMEs = append(*hostIMEs, pendingHostIME{id: fn.id, st: st, ev: ev})
			}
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
