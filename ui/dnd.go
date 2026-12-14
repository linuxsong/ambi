package ui

import "time"

// Drag and drop between elements: Draggable sources, OnDrop targets.

// DropEvent describes a drag released over a drop target.
type DropEvent struct {
	Data   any    // the source's Draggable data
	Source string // full ID of the dragged element
	// X and Y are the pointer position relative to the target's top-left
	// corner; Width and Height are the target's size (logical pixels,
	// unscaled by ContentTransforms around it), so for example
	// Y < Height/2 means "insert before".
	X, Y, Width, Height float32
	// Leave is set in the last OnDragOver call, when the drag leaves the
	// target, is dropped or is cancelled.
	Leave bool
}

// Draggable makes the element a drag source carrying data (for example a
// card ID). A drag begins when the pointer moves 4px with the left button
// held, also when it was pressed on a button inside the element; the
// element is then not clicked. Text fields and OnDrag elements inside keep
// their own pointer handling. The element needs an ID. Agents cannot drag:
// expose the same operation as an action.
func (d *DivElement) Draggable(data any) *DivElement {
	d.dragData = data
	d.flags |= divDragSource
	return d
}

// OnDrop makes the element a drop target: fn runs when a drag is released
// over it. The innermost target under the pointer receives the drop;
// released over the dragged element itself, nothing does. The element
// needs an ID.
func (d *DivElement) OnDrop(fn func(cx *Cx, e DropEvent)) *DivElement { d.onDrop = fn; return d }

// OnDragOver runs while a drag moves over this drop target, with the event
// OnDrop would get, and once more with Leave set when the drag leaves it,
// is dropped or is cancelled. Use it for indicators that depend on the
// pointer position (an insertion line before or after an item); for a
// plain highlight DragOverStyle is enough.
func (d *DivElement) OnDragOver(fn func(cx *Cx, e DropEvent)) *DivElement {
	d.onDragOver = fn
	return d
}

// DraggingStyle refines the style of a Draggable element while it is dragged.
func (d *DivElement) DraggingStyle(fn func(s *Style)) *DivElement {
	d.st.dragging = append(d.st.dragging, fn)
	return d
}

// DragOverStyle refines the style of a drop target while a drag is over it
// (for example an insertion line as a top border).
func (d *DivElement) DragOverStyle(fn func(s *Style)) *DivElement {
	d.st.dragOver = append(d.st.dragOver, fn)
	return d
}

const (
	autoScrollEdge = 32  // logical px from a scroll container's edge
	autoScrollMax  = 900 // logical px per second at the very edge
)

// dndState is a pressed or active drag of a Draggable element, or an active
// external OS drag hovering over the window.
type dndState struct {
	pointerID  int
	src        string
	data       any
	start      Point
	grab       Point // pointer offset from the source origin at press, in window pixels
	active     bool
	external   bool
	extFormats DataFormat
	extAllowed DropOperation
	extOp      DropOperation
	extMarks   discreteInputMarks // invalidations covered by the last hover
	last       Point              // pointer at the last move
	over       string             // drop target under the pointer
	// Auto-scroll of the scroll container under the pointer near its edge.
	scroll   string
	velocity float32 // px/s, negative scrolls up
	lastStep time.Time
}

// armDrag remembers a press on (or inside) a Draggable element.
func (w *windowRuntime) armDrag(pointerID int, hit, pressed *node, p Point) {
	if w.dnd != nil {
		if w.dnd.pointerID != pointerID {
			return
		}
		w.cancelDrag()
	}
	if w.presented == nil || (pressed != nil && (pressed.kind == kindTextField || pressed.onDrag != nil || pressed.selectable)) {
		return
	}
	src := target(w.presented, hit, dragSourceTarget)
	if src == nil || src.disabled || w.presented.blocked(src) {
		return
	}
	r := w.presented.windowBounds(src)
	w.dnd = &dndState{pointerID: pointerID, src: src.id, start: p, grab: Point{p.X - r.X, p.Y - r.Y}, last: p}
}

// dragMove updates a drag; it reports whether the pointer move belongs to
// an active drag (and must not reach other handlers).
func (w *windowRuntime) dragMove(pointerID int, p Point) bool {
	d := w.dnd
	if d == nil || d.external || d.pointerID != pointerID {
		return false
	}
	f := w.presented
	if f == nil {
		return false
	}
	// An active drag survives its source leaving the frame (a List row
	// auto-scrolled out of the built rows); nil src matches no node below.
	src := f.byID.get(d.src)
	if !d.active {
		if src == nil || !dragSourceTarget(src) || src.disabled || src.isHidden() ||
			f.blocked(src) || w.isModalBlocked() || !f.window(src).shows(src.bounds) {
			w.cancelDrag()
			return false
		}
		dx, dy := p.X-d.start.X, p.Y-d.start.Y
		th := w.dragThreshold()
		if dx*dx+dy*dy < th*th {
			return false
		}
		d.active, d.data = true, src.dragData
		// The press turns into a drag: cancel active pointer press/capture without clicking.
		w.cancelPointerForDragTakeover(pointerID, p)
		if w.closed || w.dnd != d || w.isModalBlocked() {
			return true
		}
		w.hideTooltip()
		w.state(d.src).setDragging(true)
	}
	moved := p != d.last
	d.last = p
	scroll := w.dragHover(d, src, moved)
	if w.dnd == d && !w.closed {
		w.updateAutoScroll(d, scroll, p)
		w.markDirty()
	}
	return true
}

func (w *windowRuntime) dragHover(d *dndState, src *node, moved bool) *node {
	f, p := w.presented, d.last
	over := ""
	var scroll *node
	hit := f.hitTest(p)
	// Over the dragged element itself nothing is a target: releasing
	// there puts it back.
	onSource := hit != nil && f.contains(src, hit)
	for n := hit; n != nil; n = f.parent(n) {
		if f.contains(src, n) || n.disabled || f.blocked(n) {
			continue
		}
		if over == "" && !onSource && n.onDrop != nil && n.id != "" {
			over = n.id
		}
		if scroll == nil && n.scrollable && n.scrollSpanY() > 0 {
			scroll = n
		}
	}
	entered := over != d.over
	w.setDragOver(over)
	if w.dnd != d || w.closed || w.presented == nil {
		return nil
	}
	if t := w.presented.byID.get(over); t != nil && t.onDragOver != nil && (moved || entered) {
		t.onDragOver(w.nodeContext(t), w.presented.dropEventFor(d, t, p, false))
		w.afterHandler(t.owner, causeEvent, t.id)
	}
	return scroll
}

func (w *windowRuntime) updateAutoScroll(d *dndState, scroll *node, p Point) {
	d.scroll, d.velocity = "", 0
	if scroll != nil {
		p := w.presented.window(scroll).unmap(p) // to scroll's space
		vp := scroll.paddingBox()
		edge := min(float32(autoScrollEdge), vp.Height/4)
		switch {
		case p.Y < vp.Y+edge:
			d.velocity = -autoScrollMax * (vp.Y + edge - p.Y) / edge
		case p.Y > vp.Y+vp.Height-edge:
			d.velocity = autoScrollMax * (p.Y - (vp.Y + vp.Height - edge)) / edge
		}
		if d.velocity != 0 {
			d.scroll = scroll.id
			d.lastStep = w.now()
		}
	}
}

func (w *windowRuntime) clearDragOverState(d *dndState) string {
	if d == nil || d.over == "" {
		return ""
	}
	prev := d.over
	d.over = ""
	if st := w.states[prev]; st != nil {
		st.setDragOver(false)
	}
	w.markDirty()
	return prev
}

func (w *windowRuntime) captureDragLeaveFor(d *dndState, targetID string) *postCommitEvent {
	if d == nil || targetID == "" || w.presented == nil {
		return nil
	}
	t := w.presented.byID.get(targetID)
	if t == nil {
		return nil
	}
	th := w.nodeTheme(t)
	if d.external {
		if t.extDnd != nil && t.extDnd.onDragOver != nil {
			fn := t.extDnd.onDragOver
			ev := w.presented.externalDropEvent(t, w.pointerPos, d.extFormats, DataPackage{}, d.extAllowed, DropNone, true)
			return &postCommitEvent{
				kind: postCommitPointerLeave, id: t.id, owner: t.owner, dir: t.ts.layoutDirection, th: th,
				onSimple: func(cx *Cx) { fn(cx, ev) },
			}
		}
		return nil
	}
	if t.onDragOver != nil {
		fn := t.onDragOver
		ev := w.presented.dropEventFor(d, t, d.last, true)
		return &postCommitEvent{
			kind: postCommitPointerLeave, id: t.id, owner: t.owner, dir: t.ts.layoutDirection, th: th,
			onSimple: func(cx *Cx) { fn(cx, ev) },
		}
	}
	return nil
}

func (w *windowRuntime) captureActiveDragLeave() *postCommitEvent {
	if w.dnd == nil || !w.dnd.active {
		return nil
	}
	return w.captureDragLeaveFor(w.dnd, w.dnd.over)
}

func (w *windowRuntime) dispatchFrozenDragLeave(ev postCommitEvent) {
	if ev.onSimple == nil || w.closed {
		return
	}
	ev.onSimple(w.targetContextDir(ev.owner, ev.dir, ev.th))
	if !w.closed {
		w.afterHandler(ev.owner, causeEvent, ev.id)
	}
}

func (w *windowRuntime) clearDragInternalState(withReleased bool) bool {
	d := w.dnd
	if d == nil {
		return false
	}
	w.dnd = nil
	if !d.active {
		return false
	}
	w.clearDragOverState(d)
	d.scroll, d.velocity = "", 0
	if !d.external {
		if st := w.states[d.src]; st != nil {
			st.setDragging(false)
			if st.anim != nil {
				st.anim.opacity.init = false // no fade from DraggingStyle
			}
		}
		if withReleased && w.presented != nil {
			// An AnimateLayout source glides back from the preview.
			if src := w.presented.byID.get(d.src); src != nil {
				r := w.presented.windowBounds(src)
				fx, _ := w.presented.motionOf(src)
				pos := d.last
				w.released = &releasedDrag{d.src, Point{
					(pos.X - d.grab.X - r.X - fx.layout.X) / src.zoom,
					(pos.Y - d.grab.Y - r.Y - fx.layout.Y) / src.zoom,
				}}
			}
		}
	}
	return true
}

func (w *windowRuntime) dispatchDragLeave(d *dndState, prev string) {
	if ev := w.captureDragLeaveFor(d, prev); ev != nil {
		w.dispatchFrozenDragLeave(*ev)
	}
}

func (w *windowRuntime) setDragOver(id string) {
	d := w.dnd
	if d == nil || d.over == id {
		return
	}
	prev := w.clearDragOverState(d)
	w.dispatchDragLeave(d, prev)
	if id == "" || w.dnd != d || w.closed || (d.external && w.externalDragBlocked()) {
		return
	}
	d.over = id
	w.state(id).setDragOver(true)
	w.markDirty()
}

// dragRelease ends a drag at p; it reports whether the release belonged to
// an active drag (and must not click).
func (w *windowRuntime) dragRelease(pointerID int, p Point) bool {
	d := w.dnd
	if d == nil || d.external || d.pointerID != pointerID {
		return false
	}
	if !d.active {
		w.dnd = nil
		return false
	}
	// Hit-test again even if the pointer did not move: auto-scroll may
	// have moved another target under it.
	w.dragMove(pointerID, p)
	d = w.dnd
	if d == nil {
		return true
	}
	var target *node
	if w.presented != nil {
		target = w.presented.byID.get(d.over)
	}
	w.cancelDrag()
	if target != nil && target.onDrop != nil && !w.closed && !w.hidden && !w.isModalBlocked() {
		e := w.presented.dropEventFor(d, target, p, false)
		target.onDrop(w.nodeContext(target), e)
		w.afterHandler(target.owner, causeEvent, target.id)
	}
	return true
}

func (f *frame) dropEventFor(d *dndState, t *node, p Point, leave bool) DropEvent {
	l, s := f.local(t, p), t.localSize(f.scale)
	return DropEvent{Data: d.data, Source: d.src, X: l.X, Y: l.Y, Width: s.Width, Height: s.Height, Leave: leave}
}

// cancelDrag ends a drag without dropping.
func (w *windowRuntime) cancelDrag() {
	w.endDrag(true)
}

func (w *windowRuntime) endDrag(notify bool) {
	var leave *postCommitEvent
	if notify {
		leave = w.captureActiveDragLeave()
	}
	if w.clearDragInternalState(notify) {
		w.markDirty()
	}
	if leave != nil {
		w.dispatchFrozenDragLeave(*leave)
	}
}

// autoScrolling reports whether a drag rests near a scroll container's
// edge or a text selection is dragged beyond a multi-line field; frames
// then keep coming like for an animation.
func (w *windowRuntime) autoScrolling() bool {
	if d := w.dnd; d != nil && d.active && d.scroll != "" {
		return true
	}
	n, _, _ := w.areaSelectionTarget()
	return n != nil
}

// autoScroll advances the auto-scroll of a drag or a text selection by the
// frame clock; it runs before each frame is built.
func (w *windowRuntime) autoScroll() {
	w.scrollAreaSelection()
	d := w.dnd
	if d == nil || !d.active || d.scroll == "" || w.presented == nil {
		return
	}
	n := w.presented.byID.get(d.scroll)
	if n == nil || n.isHidden() || n.disabled || w.presented.blocked(n) {
		d.scroll = ""
		return
	}
	now := w.now()
	dt := min(float32(now.Sub(d.lastStep).Seconds()), 0.05)
	d.lastStep = now
	st := w.state(n.id)
	w.interruptScroll(n, st)
	st.setScrollY(clampf(st.scroll.Y+d.velocity*dt, n.scrollMin.Y, n.scrollMax.Y))
}

// notifyDragScroll observes the final placed offset even for containers
// without an OnScroll handler. Keep the scroll ID through the last step
// so the target at the edge also gets a hover update.
func (w *windowRuntime) notifyDragScroll(prev, f *frame) {
	d := w.dnd
	if d == nil || !d.active || d.scroll == "" {
		return
	}
	n := f.byID.get(d.scroll)
	if n == nil || n.isHidden() || n.disabled || f.blocked(n) {
		d.scroll = ""
		return
	}
	if (d.velocity < 0 && n.scroll.Y == n.scrollMin.Y) || (d.velocity > 0 && n.scroll.Y == n.scrollMax.Y) {
		d.scroll = "" // reached the end
	}
	if delta, _ := f.scrollDelta(prev, n); delta.Y == 0 {
		return
	}
	if d.over != "" && f.byID.get(d.over) == nil {
		w.queueUnloadedDragLeave(prev, d)
	}
	// The commit is still publishing node versions. Dispatch with the
	// other scroll notifications, without restarting the edge timer.
	p := d.last
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind: postCommitScroll,
		id:   n.id,
		onScroll: func(*Cx, ScrollInfo) {
			if w.dnd != d || w.presented != f || d.last != p || w.hidden || w.isModalBlocked() {
				return
			}
			if d.external {
				w.externalDragHover(d, true)
			} else {
				w.dragHover(d, f.byID.get(d.src), true)
			}
		},
	})
}

// A virtual row can leave the built window in a single step. Capture
// its final event while the old frame still resolves its parent chain.
func (w *windowRuntime) queueUnloadedDragLeave(prev *frame, d *dndState) {
	t := prev.byID.get(d.over)
	if t == nil {
		return
	}
	var leave func(*Cx)
	if d.external && t.extDnd != nil && t.extDnd.onDragOver != nil {
		e := prev.externalDropEvent(t, d.last, d.extFormats, DataPackage{}, d.extAllowed, DropNone, true)
		leave = func(cx *Cx) { t.extDnd.onDragOver(cx, e) }
	} else if !d.external && t.onDragOver != nil {
		e := prev.dropEventFor(d, t, d.last, true)
		leave = func(cx *Cx) { t.onDragOver(cx, e) }
	} else {
		return
	}
	w.clearDragOverState(d)
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind: postCommitPointerLeave, id: t.id, owner: t.owner, dir: t.ts.layoutDirection,
		th: prev.effectiveTheme(t, w.app.theme), onSimple: leave,
	})
}
