package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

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

// DragIgnore prevents a press on this element or its descendants from arming
// an ancestor's Draggable drag (for example a close button inside a draggable
// tab). It does not prevent dragging a Draggable nested inside this element.
func (d *DivElement) DragIgnore() *DivElement {
	d.flags |= divDragIgnore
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

type dragAxisLock uint8

const (
	dragAxisNone dragAxisLock = iota
	dragAxisX
	dragAxisY
)

// dragPreview holds a lightweight capsule snapshot so a drag preview stays
// visible when its virtualized or scrolled source leaves the frame, or when
// dragging multiple items.
type dragPreview struct {
	label string
	count int
}

type indicatorKind uint8

const (
	indicatorNone indicatorKind = iota
	indicatorLine
	indicatorRing
)

// dragIndicator describes an insertion line or drop-target highlight box drawn
// in the overlay pass after the main tree and before the drag ghost.
type dragIndicator struct {
	active   bool
	kind     indicatorKind
	rect     Rect
	clip     Rect
	startDot bool
	vertical bool
}

// dndState is a pressed or active drag of a Draggable element, or an active
// external OS drag hovering over the window.
type dndState struct {
	src        string
	pressID    string
	pressToken gestureToken
	pointerID  pointerID
	axisLock   dragAxisLock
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
	preview    *dragPreview
	indicator  dragIndicator
	// Auto-scroll of scroll containers under the pointer near their edges.
	scroll    string  // vertical scroll container ID
	velocity  float32 // vertical px/s, negative scrolls up
	scrollX   string  // horizontal scroll container ID
	velocityX float32 // horizontal px/s, negative scrolls left
	lastStep  time.Time
}

func (d *dndState) isActiveInternal() bool {
	return d != nil && d.active && !d.external
}

func (w *windowRuntime) dragStillActive(d *dndState) bool {
	return w.interact.dnd == d && !w.inputRevoked()
}

func (d *dndState) previewOrigin(p Point) Point {
	x, y := p.X-d.grab.X, p.Y-d.grab.Y
	switch d.axisLock {
	case dragAxisNone:
	case dragAxisX:
		y = d.start.Y - d.grab.Y
	case dragAxisY:
		x = d.start.X - d.grab.X
	}
	return Point{X: x, Y: y}
}

func (d *dndState) clearTransient() {
	d.scroll, d.velocity = "", 0
	d.scrollX, d.velocityX = "", 0
	d.indicator = dragIndicator{}
	d.preview = nil
}

// dragSourceBeforeIgnore walks from hit toward the root and returns the
// nearest drag source unless a closer non-source descendant is marked DragIgnore.
func dragSourceBeforeIgnore(f *frame, hit *node) *node {
	for n := hit; n != nil; n = f.parent(n) {
		if dragSourceTarget(n) {
			return n
		}
		if n.dragIgnore() {
			return nil
		}
	}
	return nil
}

// armDrag remembers a press on (or inside) a Draggable element.
func (w *windowRuntime) armDrag(hit, pressed *node, p Point) {
	f := w.presented
	w.cancelDrag()
	if w.inputRevoked() || (w.interact.inputCtx.hasTrigger && w.buttonCanceled(w.interact.inputCtx.triggerBtn)) ||
		w.presented != f || f == nil || w.interact.dnd != nil ||
		(pressed != nil && (pressed.kind == kindTextField || pressed.onDrag != nil || pressed.selectable)) {
		return
	}
	src := dragSourceBeforeIgnore(f, hit)
	if src == nil || src.disabled || f.blocked(src) {
		return
	}
	r := f.windowBounds(src)
	w.interact.dnd = &dndState{
		src:       src.id,
		pointerID: primaryPointerID,
		start:     p,
		grab:      Point{p.X - r.X, p.Y - r.Y},
	}
}

// dragMove updates a drag; it reports whether the pointer move belongs to
// an active drag (and must not reach other handlers).
func (w *windowRuntime) dragMove(p Point) bool {
	d := w.interact.dnd
	if d == nil || d.external || w.inputRevoked() {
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
			f.blocked(src) || !f.window(src).shows(src.bounds) ||
			(d.pressToken != 0 && w.interact.activeTokenFor(d.pressID) != d.pressToken) {
			w.cancelDrag()
			return false
		}
		dx, dy := p.X-d.start.X, p.Y-d.start.Y
		th := w.dragThreshold()
		if dx*dx+dy*dy < th*th {
			return false
		}
		d.active, d.data = true, src.dragData
		if drag, ok := d.data.(tabDragData); ok {
			d.axisLock = dragAxisX
			if drag.vertical {
				d.axisLock = dragAxisY
			}
			d.preview = &dragPreview{label: drag.label, count: 1}
		}
		// The press turns into a drag: nothing gets clicked.
		var plan teardownPlan
		w.retirePrimaryGestureInternal(&plan, false, false, true)
		w.cancelTextClickInternal()
		w.applyTeardownPaintOnly(&plan)
		w.hideTooltip()
		w.state(d.src).setDragging(true)
	}
	moved := p != d.last
	d.last = p
	scrollY, scrollX := w.dragHover(d, src, moved)
	if w.dragStillActive(d) {
		w.updateAutoScroll(d, scrollY, scrollX, p)
		w.markDirty()
	}
	return true
}

func (w *windowRuntime) dragHover(d *dndState, src *node, moved bool) (*node, *node) {
	f, p := w.presented, d.last
	over := ""
	var scrollY, scrollX *node
	hit := f.hitTest(p)
	tabDrag, isTabDrag := d.data.(tabDragData)
	// Over the dragged element itself nothing is a target: releasing
	// there puts it back.
	onSource := hit != nil && f.contains(src, hit)
	for n := hit; n != nil; n = f.parent(n) {
		if f.contains(src, n) || n.disabled || f.blocked(n) {
			continue
		}
		if !isTabDrag && over == "" && !onSource && n.onDrop != nil && n.id != "" {
			over = n.id
		}
		if scrollY == nil && n.scrollable && n.scrollSpanY() > 0 {
			scrollY = n
		}
		if scrollX == nil && n.scrollable && n.scrollSpanX() > 0 {
			scrollX = n
		}
	}
	if isTabDrag {
		w.updateTabDragIndicator(d, tabDrag, hit, p)
	}
	entered := over != d.over
	w.setDragOver(over)
	if !w.dragStillActive(d) || w.presented == nil {
		return nil, nil
	}
	if t := w.presented.byID.get(over); t != nil && t.onDragOver != nil && (moved || entered) {
		t.onDragOver(w.nodeContext(t), w.presented.dropEventFor(d, t, p, false))
		w.afterHandler(t.owner, causeEvent, t.id)
		if !w.dragStillActive(d) {
			return nil, nil
		}
	}
	return scrollY, scrollX
}

func axisEdgeVelocity(pos, start, size float32) float32 {
	edge := min(float32(autoScrollEdge), size/4)
	if edge <= 0 {
		return 0
	}
	switch {
	case pos < start+edge:
		return -autoScrollMax * (start + edge - pos) / edge
	case pos > start+size-edge:
		return autoScrollMax * (pos - (start + size - edge)) / edge
	default:
		return 0
	}
}

func (w *windowRuntime) updateAutoScroll(d *dndState, scrollY, scrollX *node, p Point) {
	d.scroll, d.velocity = "", 0
	d.scrollX, d.velocityX = "", 0
	if scrollY != nil {
		local := w.presented.window(scrollY).unmap(p)
		vp := scrollY.paddingBox()
		if v := axisEdgeVelocity(local.Y, vp.Y, vp.Height); v != 0 {
			d.scroll, d.velocity = scrollY.id, v
		}
	}
	if scrollX != nil {
		local := w.presented.window(scrollX).unmap(p)
		vp := scrollX.paddingBox()
		if v := axisEdgeVelocity(local.X, vp.X, vp.Width); v != 0 {
			d.scrollX, d.velocityX = scrollX.id, v
		}
	}
	if d.scroll != "" || d.scrollX != "" {
		d.lastStep = w.now()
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

func (w *windowRuntime) dispatchDragLeave(d *dndState, prev string) {
	if d == nil || prev == "" || w.presented == nil {
		return
	}
	t := w.presented.byID.get(prev)
	if t == nil {
		return
	}
	if d.external {
		if t.extDnd != nil && t.extDnd.onDragOver != nil {
			t.extDnd.onDragOver(w.nodeContext(t), w.presented.externalDropEvent(t, w.interact.pointerPos, d.extFormats, DataPackage{}, d.extAllowed, DropNone, true))
			w.afterHandler(t.owner, causeEvent, t.id)
		}
		return
	}
	if t.onDragOver != nil {
		t.onDragOver(w.nodeContext(t), w.presented.dropEventFor(d, t, w.interact.pointerPos, true))
		w.afterHandler(t.owner, causeEvent, t.id)
	}
}

func (w *windowRuntime) setDragOver(id string) {
	d := w.interact.dnd
	if d == nil || d.over == id {
		return
	}
	prev := w.clearDragOverState(d)
	w.dispatchDragLeave(d, prev)
	if id == "" || w.interact.dnd != d || w.closed || (d.external && w.externalDragBlocked()) || (!d.external && w.inputRevoked()) {
		return
	}
	d.over = id
	w.state(id).setDragOver(true)
	w.markDirty()
}

// dragRelease ends a drag at p; it reports whether the release belonged to
// an active drag (and must not click).
func (w *windowRuntime) dragRelease(p Point) bool {
	d := w.interact.dnd
	if d == nil || d.external || !d.active {
		if d != nil && !d.external {
			w.interact.dnd = nil
		}
		return false
	}
	// Hit-test again even if the pointer did not move: auto-scroll may
	// have moved another target under it.
	w.dragMove(p)
	if drag, ok := d.data.(tabDragData); ok {
		return w.finishTabDragRelease(d, drag, p)
	}
	if !w.dragStillActive(d) || w.buttonCanceled(platform.ButtonLeft) {
		if w.interact.dnd == d {
			w.cancelDrag()
		}
		return true
	}
	var target *node
	if w.presented != nil {
		target = w.presented.byID.get(d.over)
	}
	w.cancelDrag()
	if w.inputRevoked() || w.buttonCanceled(platform.ButtonLeft) || w.presented == nil || target == nil || target.onDrop == nil ||
		target.isHidden() || target.disabled || target.isBusy() || w.presented.blocked(target) {
		return true
	}
	e := w.presented.dropEventFor(d, target, p, false)
	target.onDrop(w.nodeContext(target), e)
	w.afterHandler(target.owner, causeEvent, target.id)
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
	d := w.interact.dnd
	if d == nil {
		return
	}
	w.interact.dnd = nil
	if !d.active {
		return
	}
	prev := w.clearDragOverState(d)
	d.clearTransient()
	if !d.external {
		if st := w.states[d.src]; st != nil {
			st.setDragging(false)
			if st.anim != nil {
				st.anim.opacity.init = false // no fade from DraggingStyle
			}
		}
		if notify && w.presented != nil {
			// An AnimateLayout source glides back from the preview.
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
	w.markDirty()
	if notify {
		w.dispatchDragLeave(d, prev)
	}
}

// autoScrolling reports whether a drag rests near a scroll container's
// edge or a text selection is dragged beyond a multi-line field; frames
// then keep coming like for an animation.
func (w *windowRuntime) autoScrolling() bool {
	if d := w.interact.dnd; d != nil && d.active && (d.scroll != "" || d.scrollX != "") {
		return true
	}
	n, _, _ := w.areaSelectionTarget()
	return n != nil
}

// autoScroll advances the auto-scroll of a drag or a text selection by the
// frame clock; it runs before each frame is built.
func (w *windowRuntime) autoScroll() {
	w.scrollAreaSelection()
	d := w.interact.dnd
	if d == nil || !d.active || (d.scroll == "" && d.scrollX == "") || w.presented == nil {
		return
	}
	now := w.now()
	dt := min(float32(now.Sub(d.lastStep).Seconds()), 0.05)
	d.lastStep = now
	w.stepDragAutoScroll(&d.scroll, d.velocity, dt, false)
	w.stepDragAutoScroll(&d.scrollX, d.velocityX, dt, true)
}

func (w *windowRuntime) stepDragAutoScroll(targetID *string, velocity float32, dt float32, horizontal bool) {
	if *targetID == "" {
		return
	}
	n := w.presented.byID.get(*targetID)
	if n == nil || n.isHidden() || n.disabled || w.presented.blocked(n) {
		*targetID = ""
		return
	}
	st := w.state(n.id)
	w.interruptScroll(n, st)
	if horizontal {
		st.setScrollX(clampf(st.scroll.X+velocity*dt, n.scrollMin.X, n.scrollMax.X))
		return
	}
	st.setScrollY(clampf(st.scroll.Y+velocity*dt, n.scrollMin.Y, n.scrollMax.Y))
}

func (w *windowRuntime) checkDragScrollAxis(prev, f *frame, targetID *string, velocity float32, horizontal bool) (string, bool) {
	if *targetID == "" {
		return "", false
	}
	n := f.byID.get(*targetID)
	if n == nil || n.isHidden() || n.disabled || f.blocked(n) {
		*targetID = ""
		return "", false
	}
	if horizontal {
		if (velocity < 0 && n.scroll.X == n.scrollMin.X) || (velocity > 0 && n.scroll.X == n.scrollMax.X) {
			*targetID = ""
		}
		delta, _ := f.scrollDelta(prev, n)
		return n.id, delta.X != 0
	}
	if (velocity < 0 && n.scroll.Y == n.scrollMin.Y) || (velocity > 0 && n.scroll.Y == n.scrollMax.Y) {
		*targetID = ""
	}
	delta, _ := f.scrollDelta(prev, n)
	return n.id, delta.Y != 0
}

// notifyDragScroll observes the final placed offset even for containers
// without an OnScroll handler. Keep the scroll ID through the last step
// so the target at the edge also gets a hover update.
func (w *windowRuntime) notifyDragScroll(prev, f *frame) {
	d := w.interact.dnd
	if d == nil || !d.active || (d.scroll == "" && d.scrollX == "") {
		return
	}
	yID, yMoved := w.checkDragScrollAxis(prev, f, &d.scroll, d.velocity, false)
	xID, xMoved := w.checkDragScrollAxis(prev, f, &d.scrollX, d.velocityX, true)
	if !yMoved && !xMoved {
		return
	}
	id := yID
	if !yMoved {
		id = xID
	}
	if d.over != "" && f.byID.get(d.over) == nil {
		w.queueUnloadedDragLeave(prev, d)
	}
	// The commit is still publishing node versions. Dispatch with the
	// other scroll notifications, without restarting the edge timer.
	p := d.last
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind: postCommitScroll,
		id:   id,
		onScroll: func(*Cx, ScrollInfo) {
			if w.interact.dnd != d || w.presented != f || d.last != p || w.hidden || w.isModalBlocked() {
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
