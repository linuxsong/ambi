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
		if pointerPressTarget(n) || dragSourceTarget(n) || n.kind == kindWebView {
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

func (w *windowRuntime) titleBarPress(e platform.PointerEvent, p Point) {
	t := w.titleBar
	first := t.firstPress
	t.firstPress = time.Time{}
	switch e.Button {
	case platform.PointerButtonPrimary:
		// Native click counts span the entire window. Only pair presses
		// delivered to the drag region, excluding layer dismissals.
		at := e.Time
		if at.IsZero() {
			at = w.wallNow()
		}
		dismissed := w.dismissedIn == w.presented && len(w.dismissed) > 0
		if e.Clicks == 2 && !dismissed && !first.IsZero() && !at.Before(first) && at.Sub(first) <= w.app.doubleClickInterval() {
			f := w.presented
			hideGen := w.hideGeneration
			wasActive := w.winActive.value
			w.cancelTitleBarPress()
			if w.inputRevoked() || w.buttonCanceled(e.Button) ||
				w.titleBar != t || t.moveArmed ||
				w.captureID() != "" || w.interact.dnd != nil || w.interact.scroll.id != "" ||
				w.presented != f || w.hideGeneration != hideGen || (wasActive && !w.winActive.value) {
				w.clearTitleBarGesture()
				return
			}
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
		w.interact.middlePress = ""
		t.window.TitleBarGesture(platform.TitleBarMiddleClick, p.X, p.Y)
	}
}

func (w *windowRuntime) moveFromTitleBar(p Point) bool {
	t := w.titleBar
	if t == nil || !t.moveArmed {
		return false
	}
	dx, dy := p.X-t.moveStart.X, p.Y-t.moveStart.Y
	th := w.dragThreshold()
	if dx*dx+dy*dy < th*th {
		return false
	}
	f := w.presented
	hideGen := w.hideGeneration
	wasActive := w.winActive.value
	w.updateHover(f, p)
	if w.inputRevoked() || w.buttonCanceled(platform.PointerButtonPrimary) ||
		w.titleBar != t || !t.moveArmed || w.presented != f ||
		w.hideGeneration != hideGen || (wasActive && !w.winActive.value) {
		w.clearTitleBarGesture()
		return true
	}
	w.cancelTitleBarPress()
	if w.inputRevoked() || w.buttonCanceled(platform.PointerButtonPrimary) ||
		w.titleBar != t || t.moveArmed ||
		w.captureID() != "" || w.interact.dnd != nil || w.interact.scroll.id != "" ||
		w.presented != f || w.hideGeneration != hideGen || (wasActive && !w.winActive.value) {
		w.clearTitleBarGesture()
		return true
	}
	w.hideTooltip()
	if w.inputRevoked() || w.buttonCanceled(platform.PointerButtonPrimary) ||
		w.titleBar != t || t.moveArmed {
		w.clearTitleBarGesture()
		return true
	}
	t.window.BeginMove()
	return true
}

// cancelTitleBarPress releases UI capture before the system takes over. A
// native drag or zoom can consume the matching mouse-up event.
func (w *windowRuntime) cancelTitleBarPress() {
	plan := w.retireAllInternal(retireTitleBarTakeover)
	w.applyTeardownPaintAndDirty(&plan)
}
