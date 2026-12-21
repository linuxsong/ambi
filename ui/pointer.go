package ui

import "github.com/linuxsong/ambi/internal/platform"

// PointerEvent reports the pointer moving over an element (OnPointerMove).
// X/Y are window coordinates, LocalX/LocalY relative to the element's
// top-left corner and Width/Height the element's size (logical pixels, as
// in DragEvent: local ones are unscaled by ContentTransforms around the
// element); Mods are the modifier keys held.
type PointerEvent struct {
	X, Y           float32
	LocalX, LocalY float32
	Width, Height  float32
	Mods           Modifiers
}

// OnPointerMove runs fn each time the pointer moves while over the element
// (on it or on a descendant, not covered by another element; tooltips and
// other PassThrough layers do not cover). It also runs while a button is
// held, as long as the press started on this element, inside it or on an
// ancestor; it does not run while another element has the pointer (a
// slider or splitter being dragged elsewhere), during drag and drop or
// while a scrollbar is dragged. Moving the pointer onto the element runs fn
// too: there is no separate enter event. Disabled elements get no moves.
// Handlers of nested elements run innermost first. The element needs an
// ID; the owning view re-renders.
func (d *DivElement) OnPointerMove(fn func(cx *Cx, e PointerEvent)) *DivElement {
	d.onPointerMove = fn
	return d
}

// OnPointerLeave runs fn when the pointer stops being over the element:
// it moves off, leaves the window, or the element moves away from under it
// or gets covered (by a modal or another element). It does not run when
// the element itself goes away. Use it to clear hover state set in
// OnPointerMove. The element needs an ID; the owning view re-renders.
func (d *DivElement) OnPointerLeave(fn func(cx *Cx)) *DivElement { d.onPointerLeave = fn; return d }

// pointerMoved delivers a pointer move at p to the OnPointerMove handlers
// of the hovered elements (innermost first).
func (w *windowRuntime) pointerMoved(f *frame, p Point, mods Modifiers) {
	var capt *node
	if capID := w.captureID(); capID != "" {
		capt = f.byID.get(capID)
	}
	for _, id := range w.interact.hover.chain {
		n := f.byID.get(id)
		if n == nil || n.onPointerMove == nil || n.disabled {
			continue
		}
		if capt != nil && !f.contains(n, capt) && !f.contains(capt, n) {
			continue // another element has the pointer
		}
		l, s := f.local(n, p), n.localSize(f.scale)
		n.onPointerMove(w.nodeContext(n), PointerEvent{X: p.X, Y: p.Y, LocalX: l.X, LocalY: l.Y,
			Width: s.Width, Height: s.Height, Mods: mods})
		if n.buildFlags&nodeBuiltInPointer == 0 {
			w.afterHandler(n.owner, causeEvent, n.id)
		}
		if w.pointerFrameAborted(f) {
			return
		}
	}
}

// Hover chains run from the hit to the root. Shared ancestors form a
// common suffix, leaving two disjoint prefixes in innermost-first order.
func hoverChanges(old, now []string) (left, entered []string) {
	for len(old) > 0 && len(now) > 0 && old[len(old)-1] == now[len(now)-1] {
		old, now = old[:len(old)-1], now[:len(now)-1]
	}
	return old, now
}

// pointerLeft runs the OnPointerLeave handlers of elements in the old
// hover chain that are not in the new one.
func (w *windowRuntime) pointerLeft(old, now []string) {
	if w.closed {
		return
	}
	f := w.presented
	if f == nil {
		return
	}
	deferLeave := w.commitPhaseKind() == phaseInternal
	left, _ := hoverChanges(old, now)
	for _, id := range left {
		if w.closed {
			return
		}
		if n := f.byID.get(id); n != nil && n.onPointerLeave != nil {
			builtIn := n.buildFlags&nodeBuiltInPointer != 0
			if deferLeave {
				src := leaveSourceHover
				if builtIn {
					src = leaveSourceHoverBuiltIn
				}
				w.postCommit = append(w.postCommit, postCommitEvent{
					kind:        postCommitPointerLeave,
					leaveSource: src,
					id:          n.id,
					owner:       n.owner,
					dir:         n.ts.layoutDirection,
					th:          w.nodeTheme(n),
					onSimple:    n.onPointerLeave,
				})
				continue
			}
			n.onPointerLeave(w.nodeContext(n))
			if !builtIn {
				w.afterHandler(n.owner, causeEvent, n.id)
			}
			if w.closed {
				return
			}
		}
	}
}

// HoverAt moves the pointer to a window position without pressing a
// button, like a user moving the mouse (hover styles, OnPointerMove).
func (h *Headless) HoverAt(x, y float32) {
	h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: x, Y: y}) })
}

// LeaveWindow moves the pointer out of the window (OnPointerLeave).
func (h *Headless) LeaveWindow() {
	h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerLeave}) })
}
