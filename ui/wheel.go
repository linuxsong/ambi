package ui

import (
	"math"

	"github.com/linuxsong/ambi/internal/platform"
)

// WheelEvent reports a mouse wheel step, a trackpad scroll or a trackpad
// pinch over an element (OnWheel). X/Y are window coordinates,
// LocalX/LocalY relative to the element's top-left corner and
// Width/Height the element's size (logical pixels, as in PointerEvent:
// local ones are unscaled by ContentTransforms around the element).
type WheelEvent struct {
	X, Y           float32
	LocalX, LocalY float32
	Width, Height  float32
	// DeltaX and DeltaY are in logical window pixels; positive DeltaY
	// scrolls down (reveals content further down), as for scroll
	// containers. A mouse wheel notch is 40 pixels on Windows and Linux.
	// macOS accelerates wheel scrolling: a slow notch is a tenth of a
	// 40-pixel line (about 4 pixels, as in Chromium), faster spins more.
	DeltaX, DeltaY float32
	// Zoom is the scale step of a pinch (> 1 zooms in); 1 otherwise.
	Zoom float32
	// Precise reports a trackpad-like device (a trackpad or Magic Mouse;
	// pinches too), not merely smooth deltas: a high-resolution mouse
	// wheel reports fractions of a notch with Precise false. It tells a
	// mouse wheel from trackpad scrolling, say to zoom on the one and pan
	// on the other. Windows reports false when no precision touchpad or
	// DirectManipulation support is available. X11 cannot tell them apart
	// yet and reports false.
	Precise  bool
	Phase    WheelPhase
	Momentum bool // inertial scrolling after the fingers lifted
	Mods     Modifiers
}

// WheelPhase places a WheelEvent within a trackpad gesture.
type WheelPhase uint8

// A trackpad scroll is a WheelStart, WheelMove events and a WheelEnd, then
// possibly inertial WheelMove events and a WheelEnd with Momentum set. A
// pinch is a WheelStart, WheelMove events and a WheelEnd. Mouse wheel
// notches are single WheelMove events.
const (
	WheelMove  WheelPhase = iota // a wheel notch or a step of a gesture
	WheelStart                   // a trackpad gesture began; no deltas, Zoom 1
	WheelEnd                     // a trackpad gesture ended; no deltas, Zoom 1
)

// OnWheel handles mouse wheel, trackpad scroll and pinch events over the
// element (on it or on a descendant). Events go from the element under the
// pointer outwards: scroll containers on the way scroll first and fn gets
// what is left of the deltas; a scroll with nothing left reaches no
// handler, while pinches, WheelStart and WheelEnd always do. fn returns
// true when it consumed the event, which then goes no further out and
// re-renders the owning view; false passes the event on unchanged (call
// cx.Notify if fn changed state anyway).
//
// Once fn consumes an event of a trackpad gesture, the rest of the gesture
// (momentum included) goes to fn alone, wherever the pointer is and
// whatever fn returns; scroll and pinch gestures are latched separately.
// The latch ends with the next gesture, a mouse wheel notch, or when the
// element goes away, is disabled or is covered by a modal. Mouse wheel
// notches are routed one by one. Once a trackpad scroll has scrolled a
// scroll container, its moves (momentum included) reach no handler: what
// scroll containers leave of them goes to the scroll containers further
// out only, so the sideways part of a diagonal swipe over a vertical list
// is dropped. Its WheelEnd still reaches handlers but does not latch the
// gesture. WheelStart passes scroll containers untouched, so a handler
// that consumes it takes the whole gesture before any of them can scroll:
// a pannable view with scrollable content should return false for
// WheelStart and WheelEnd (Phase != WheelMove) and act on WheelMove only.
//
// For a zoomable view, multiply the scale by Zoom, and treat Ctrl with the
// wheel as zoom too (the browser convention), for example scale ×
// exp(-DeltaY/200). The framework does not rewrite Ctrl+wheel. Disabled
// elements get no events. The element needs an ID.
func (d *DivElement) OnWheel(fn func(cx *Cx, e WheelEvent) bool) *DivElement {
	d.onWheel = fn
	return d
}

// Gesture kinds, latched separately (windowRuntime.wheelLatch).
const (
	gestureScroll = iota
	gesturePinch
)

func (w *windowRuntime) wheelBlocked() bool {
	return w.presented == nil || w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.activeDispatchAborted || w.isModalBlocked()
}

func (w *windowRuntime) scrollEvent(e platform.ScrollEvent) {
	if w.isClosingOrClosed() {
		return
	}
	if !w.canAcceptSyncInput() {
		w.enqueuePendingScroll(e)
		return
	}
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	w.scrollEventBody(e)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) scrollEventBody(e platform.ScrollEvent) {
	if w.wheelBlocked() {
		return
	}
	ev := WheelEvent{X: e.X, Y: e.Y, DeltaX: e.DX, DeltaY: e.DY, Zoom: 1, Precise: e.Precise, Mods: Modifiers(e.Mods)}
	kind := gestureScroll
	if e.Pinch {
		kind = gesturePinch
		ev.DeltaX, ev.DeltaY, ev.Precise = 0, 0, true
		if ev.Zoom = 1 + e.Magnify; !(ev.Zoom > 0) || math.IsInf(float64(ev.Zoom), 0) {
			return
		}
	}
	moved := ev.DeltaX != 0 || ev.DeltaY != 0 || ev.Zoom != 1
	edge := ev
	edge.DeltaX, edge.DeltaY, edge.Zoom = 0, 0, 1
	if e.Phase == platform.ScrollNoPhase || e.Phase == platform.ScrollBegin {
		w.interact.wheelLatch[kind] = ""
		w.interact.host.scrollLatch[kind] = ""
		if kind == gestureScroll {
			w.interact.wheelScrolled = false
		}
	}
	if id := w.interact.host.scrollLatch[kind]; id != "" {
		if n := w.presented.byID.get(id); n != nil {
			if fwd := w.compositedHostForwarder(n); fwd != nil {
				local := e
				local.X, local.Y = hostLocalPoint(n, Point{e.X, e.Y})
				fwd.HostScroll(n.id, local)
				if e.Phase == platform.ScrollMomentumEnd || kind == gesturePinch && e.Phase == platform.ScrollEnd {
					w.interact.host.scrollLatch[kind] = ""
				}
				return
			}
		}
		w.interact.host.scrollLatch[kind] = ""
	}
	// Momentum continues the original host gesture across ScrollEnd. It
	// must never acquire a new host after the old instance has gone away.
	if w.interact.wheelLatch[kind] == "" && e.Phase != platform.ScrollMomentum && e.Phase != platform.ScrollMomentumEnd {
		if hit := w.presented.hitTest(Point{e.X, e.Y}); hit != nil {
			if fwd := w.compositedHostForwarder(hit); fwd != nil {
				local := e
				local.X, local.Y = hostLocalPoint(hit, Point{e.X, e.Y})
				handled := fwd.HostScroll(hit.id, local)
				if w.wheelBlocked() {
					return
				}
				if handled {
					if e.Phase == platform.ScrollBegin || e.Phase == platform.ScrollUpdate {
						w.interact.host.scrollLatch[kind] = hit.id
					}
					return
				}
			}
		}
	}
	switch e.Phase {
	case platform.ScrollNoPhase:
		w.wheel(kind, ev, false)
	case platform.ScrollBegin:
		edge.Phase = WheelStart
		w.wheel(kind, edge, true)
		if moved {
			w.wheel(kind, ev, true)
		}
	case platform.ScrollUpdate, platform.ScrollMomentum:
		ev.Momentum = e.Phase == platform.ScrollMomentum
		w.wheel(kind, ev, true)
	case platform.ScrollEnd, platform.ScrollMomentumEnd:
		ev.Momentum = e.Phase == platform.ScrollMomentumEnd
		if moved {
			w.wheel(kind, ev, true)
		}
		edge.Phase, edge.Momentum = WheelEnd, ev.Momentum
		w.wheel(kind, edge, true)
	}
}

// wheel routes one event: during a latched gesture to its handler, else
// from the element under the pointer outwards through scroll containers
// and OnWheel handlers. A handler consuming a gesture event latches it,
// unless the gesture has scrolled a scroll container.
func (w *windowRuntime) wheel(kind int, ev WheelEvent, gesture bool) {
	// A single platform event can deliver two phases. The first handler
	// may have opened a modal window or closed this one.
	if w.wheelBlocked() {
		return
	}
	f := w.presented
	if id := w.interact.wheelLatch[kind]; id != "" {
		if n := f.byID.get(id); n != nil && n.onWheel != nil && !n.disabled && !n.isHidden() && !f.blocked(n) {
			w.callWheel(n, ev)
			return
		}
		w.interact.wheelLatch[kind] = ""
	}
	always := kind == gesturePinch || ev.Phase != WheelMove
	for n := f.hitTest(Point{ev.X, ev.Y}); n != nil && !f.blocked(n); n = f.parent(n) {
		// A disabled multi-line field passes the wheel outwards.
		if !always && n.scrollable && (!n.multilineField() || !n.disabled) {
			moved, done := w.scrollContainer(n, &ev.DeltaX, &ev.DeltaY)
			w.interact.wheelScrolled = w.interact.wheelScrolled || moved && gesture
			if done {
				return
			}
		}
		if !always && ev.DeltaX == 0 && ev.DeltaY == 0 {
			return
		}
		scrolled := gesture && kind == gestureScroll && w.interact.wheelScrolled
		if scrolled && !always {
			continue // what scroll containers left goes on to scroll containers only
		}
		if n.onWheel == nil || n.disabled {
			continue
		}
		handled := w.callWheel(n, ev)
		if w.wheelBlocked() || w.presented != f {
			return // stop bubbling and do not restore a cancelled latch
		}
		if handled {
			if gesture && !scrolled {
				w.interact.wheelLatch[kind] = n.id
			}
			return
		}
	}
}

// scrollContainer scrolls n by what it can of *dx, *dy and clears each
// axis it moved along, so a vertical list inside a horizontal scroller
// (Table) passes the horizontal part of a diagonal trackpad gesture
// outwards. It reports whether n moved and whether the event is used up.
// The deltas are in window pixels: under a ContentTransform the content
// moves with them.
func (w *windowRuntime) scrollContainer(n *node, dx, dy *float32) (moved, done bool) {
	if *dx == 0 && *dy == 0 {
		return false, true
	}
	st := w.state(n.id)
	k := n.zoom
	if *dx == 0 && n.role == RoleTabList && n.scrollSpanX() > 0 && n.scrollSpanY() <= 0 {
		// A vertical wheel scrolls a tab bar sideways.
		w.interruptScroll(n, st)
		old := st.scroll
		st.setScroll(n.clampScroll(Point{st.scroll.X + *dy/k, st.scroll.Y}))
		if st.scroll != old {
			w.markDirty()
			return true, true
		}
		return false, false
	}
	// A multi-line field scrolls only vertically, whatever its overflow.
	if *dx != 0 && n.style.overflowX == overflowScroll && !n.multilineField() ||
		*dy != 0 && (n.style.overflowY == overflowScroll || n.multilineField()) {
		w.interruptScroll(n, st)
	}
	old := st.scroll
	st.setScroll(n.clampScroll(Point{st.scroll.X + *dx/k, st.scroll.Y + *dy/k}))
	if st.scroll != old {
		w.markDirty()
	}
	if st.scroll.X != old.X {
		*dx = 0
	}
	if st.scroll.Y != old.Y {
		*dy = 0
	}
	return st.scroll != old, *dx == 0 && *dy == 0
}

func (w *windowRuntime) callWheel(n *node, ev WheelEvent) bool {
	f := w.presented
	l, s := f.local(n, Point{ev.X, ev.Y}), n.localSize(f.scale)
	ev.LocalX, ev.LocalY, ev.Width, ev.Height = l.X, l.Y, s.Width, s.Height
	if !n.onWheel(w.nodeContext(n), ev) {
		return false
	}
	w.afterHandler(n.owner, causeEvent, n.id)
	return true
}
