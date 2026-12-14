package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type windowRegion uint8

const (
	windowContent windowRegion = iota
	windowControl
	windowDrag
)

func pointerPressTarget(n *node) bool {
	return n.id != "" && (n.isBusy() || n.activatable() || n.kind == kindTextField || n.onDrag != nil || n.selectable || n.onDoubleClick != nil)
}

func dragSourceTarget(n *node) bool { return n.draggable && n.id != "" }

// windowHit shares the hit and its window classification between pointer
// presses and the platform's synchronous query.
func (f *frame) windowHit(p Point) (*node, windowRegion, *node) {
	hit := f.hitTest(p)
	region, regionNode := f.windowRegion(hit, p)
	return hit, region, regionNode
}

// windowRegion classifies an input hit using the presented frame. It stops
// at disabled controls even without an ID, and at layer roots. A drag
// marker also bounds the search for application context menus.
func (f *frame) windowRegion(hit *node, p Point) (windowRegion, *node) {
	if f.titleBarHeight <= 0 || f.standardTitleBar && (p.Y < 0 || p.Y >= f.titleBarHeight) {
		return windowContent, nil
	}
	for n := hit; n != nil; n = f.parent(n) {
		if n.windowControl != 0 {
			return windowControl, n
		}
		if pointerPressTarget(n) || dragSourceTarget(n) || n.kind == kindWebView || (n.pointer != nil && n.pointer.onDown != nil) {
			return windowContent, nil
		}
		if n.movesWindow {
			return windowDrag, n
		}
		if n.isBusy() || n.layer != nil || (n.disabled && n.interactive()) {
			return windowContent, nil
		}
	}
	if p.Y >= 0 && p.Y < min(f.titleBarHeight, f.height) && p.X >= 0 && p.X < f.width {
		return windowDrag, nil
	}
	return windowContent, nil
}

func (w *windowRuntime) titleBarPress(e platform.PointerEvent, p Point, pointerID int) {
	t := w.titleBar
	first := t.firstPress
	t.firstPress = time.Time{}
	switch e.Button {
	case platform.PointerButtonPrimary:
		// Native click counts span the entire window. Only pair presses
		// delivered to the drag region, excluding layer dismissals.
		at := e.Time
		if at.IsZero() {
			at = w.now()
		}
		dismissed := w.dismissedIn == w.presented && len(w.dismissed) > 0
		if e.Clicks == 2 && !dismissed && !first.IsZero() && !at.Before(first) && at.Sub(first) <= w.app.doubleClickInterval() {
			w.cancelTitleBarPressFor(pointerID)
			t.window.TitleBarGesture(platform.TitleBarDoubleClick, p.X, p.Y)
		} else {
			t.moveStart, t.moveArmed = p, true
			if e.Clicks == 1 && !dismissed {
				t.firstPress = at
			}
		}
	case platform.PointerButtonSecondary:
		t.window.TitleBarGesture(platform.TitleBarSecondaryClick, p.X, p.Y)
	case platform.PointerButtonMiddle:
		w.clearMiddlePress(pointerID)
		t.window.TitleBarGesture(platform.TitleBarMiddleClick, p.X, p.Y)
	}
}

func (w *windowRuntime) moveFromTitleBar(pointerID int, p Point) bool {
	t := w.titleBar
	if t == nil || !t.moveArmed {
		return false
	}
	ptr := w.findPointer(pointerID)
	if ptr == nil || !ptr.titleBarMove {
		return false
	}
	dx, dy := p.X-t.moveStart.X, p.Y-t.moveStart.Y
	th := w.dragThreshold()
	if dx*dx+dy*dy < th*th {
		return false
	}
	if ptr.hoverEligible() {
		w.updateHover(w.presented, p)
		w.hideTooltip()
	}
	w.cancelTitleBarPressFor(pointerID)
	t.window.BeginMove()
	return true
}

func (w *windowRuntime) cancelTitleBarPress() {
	w.cancelTitleBarPressFor(0)
}

// cancelTitleBarPressFor releases UI capture owned by pointerID before the
// system takes over a title-bar move or double click, leaving any other active
// pointer sessions untouched.
func (w *windowRuntime) resetTitleBarPress() {
	if w.titleBar != nil {
		w.titleBar.moveArmed = false
		w.titleBar.firstPress = time.Time{}
	}
}

func (w *windowRuntime) cancelTitleBarPressFor(pointerID int) {
	w.resetTitleBarPress()
	if w.dnd != nil && !w.dnd.external && w.dnd.pointerID == pointerID {
		w.cancelDrag()
	}
	if p := w.findPointer(pointerID); p != nil {
		did := p.dragOwnerID
		p.titleBarMove = false
		p.scrollDragID = ""
		p.scrollDragX = false
		p.scrollGrab = 0
		p.buttons &^= PointerButtonsPrimary
		if p.ownerID != "" {
			id := p.ownerID
			p.ownerID = ""
			p.ownerButton = PointerButtonNone
			p.dragStarted = false
			p.dragOwnerID = ""
			w.endSelecting(id)
			w.syncPressedState(id, false)
			w.clearCaptureStateIfSession(id, p.sessionID)
		}
		if did != "" {
			w.clearSplitDragFor(did)
		}
		if p.explicitCaptureID != "" {
			id := p.explicitCaptureID
			p.explicitCaptureID = ""
			p.explicitButton = PointerButtonNone
			w.syncPressedState(id, false)
			w.clearCaptureStateIfSession(id, p.sessionID)
		}
		if p.buttons == 0 {
			p.touchEntered = false
			p.touchInside = false
			p.downChain = nil
		}
	}
	w.compactPointers()
}
