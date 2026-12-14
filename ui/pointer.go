package ui

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type pointerSpec struct {
	onDown   func(cx *Cx, e PointerEvent) bool
	onMove   func(cx *Cx, e PointerEvent) bool
	onUp     func(cx *Cx, e PointerEvent) bool
	onCancel func(cx *Cx, e PointerEvent) bool
	onEnter  func(cx *Cx, e PointerEvent)
	onLeave  func(cx *Cx, e PointerEvent)
}

func (p *pointerSpec) isZero() bool {
	return p == nil || (p.onDown == nil && p.onMove == nil && p.onUp == nil &&
		p.onCancel == nil && p.onEnter == nil && p.onLeave == nil)
}

// PointerEvent reports unified mouse, touch, and pen input (OnPointerDown,
// OnPointerMove, OnPointerUp, OnPointerCancel, OnPointerEnter, OnPointerLeave).
// X/Y are window coordinates, LocalX/LocalY relative to the element's
// top-left corner and Width/Height the element's size in logical layout units
// (unscaled by ancestor ContentTransforms); Mods are the modifier keys held.
//
// PointerID is 0 for Mouse and a unique positive identifier per Touch or Pen
// contact. Button reports the single button that transitioned on Down/Up (zero
// on Move/Enter/Leave/Cancel); Buttons is the post-transition bitmask of all
// currently held buttons. Stylus axes and contact sizes are zero when
// unavailable; Pressure defaults to 0.5 while active buttons are held without
// a hardware pressure sensor.
type PointerEvent struct {
	Phase          PointerPhase
	X, Y           float32
	LocalX, LocalY float32
	Width, Height  float32
	Mods           Modifiers
	PointerID      int
	Type           PointerType
	Primary        bool
	Button         PointerButton
	Buttons        PointerButtons

	Pressure      float32
	TiltX, TiltY  float32
	Twist         float32
	ContactWidth  float32
	ContactHeight float32
	Eraser        bool
}

// PointerPhase identifies the lifecycle stage of a pointer event.
type PointerPhase uint8

const (
	PointerMove   PointerPhase = PointerPhase(platform.PointerMove)
	PointerDown   PointerPhase = PointerPhase(platform.PointerDown)
	PointerUp     PointerPhase = PointerPhase(platform.PointerUp)
	PointerLeave  PointerPhase = PointerPhase(platform.PointerLeave)
	PointerCancel PointerPhase = PointerPhase(platform.PointerCancel)
	PointerEnter  PointerPhase = 6
)

// PointerType identifies the physical input device kind of a pointer event.
type PointerType uint8

const (
	PointerMouse PointerType = PointerType(platform.PointerMouse)
	PointerTouch PointerType = PointerType(platform.PointerTouch)
	PointerPen   PointerType = PointerType(platform.PointerPen)
)

// PointerButton identifies a pointer button or pen contact/barrel trigger.
type PointerButton uint8

const (
	PointerButtonNone      PointerButton = PointerButton(platform.PointerButtonNone)
	PointerButtonPrimary   PointerButton = PointerButton(platform.PointerButtonPrimary)
	PointerButtonSecondary PointerButton = PointerButton(platform.PointerButtonSecondary)
	PointerButtonMiddle    PointerButton = PointerButton(platform.PointerButtonMiddle)
	PointerButtonBack      PointerButton = PointerButton(platform.PointerButtonBack)
	PointerButtonForward   PointerButton = PointerButton(platform.PointerButtonForward)
)

// PointerButtons is a bitmask of buttons currently held by a pointer.
type PointerButtons uint8

const (
	PointerButtonsPrimary   PointerButtons = PointerButtons(platform.PointerButtonsPrimary)
	PointerButtonsSecondary PointerButtons = PointerButtons(platform.PointerButtonsSecondary)
	PointerButtonsMiddle    PointerButtons = PointerButtons(platform.PointerButtonsMiddle)
	PointerButtonsBack      PointerButtons = PointerButtons(platform.PointerButtonsBack)
	PointerButtonsForward   PointerButtons = PointerButtons(platform.PointerButtonsForward)
)

// Has reports whether btn is currently pressed in b.
func (b PointerButtons) Has(btn PointerButton) bool {
	return platform.PointerButtons(b).Has(platform.PointerButton(btn))
}

func pointerButtonMask(btn PointerButton) PointerButtons {
	m, _ := platform.PointerButton(btn).Mask()
	return PointerButtons(m)
}

func (d *DivElement) ensurePointer() *pointerSpec {
	if d.pointer == nil {
		d.pointer = &pointerSpec{}
	}
	return d.pointer
}

func (d *DivElement) trimPointer() {
	if d.pointer.isZero() {
		d.pointer = nil
	}
}

// OnPointerDown registers fn for pointer button presses over the element or its
// descendants (bubbling innermost first). Returning true consumes the event,
// stops propagation to ancestors, invalidates the owning view, and skips
// built-in press, drag, click, context menu, and native host forwarding.
// The element needs an ID.
func (d *DivElement) OnPointerDown(fn func(cx *Cx, e PointerEvent) bool) *DivElement {
	if fn == nil {
		if d.pointer != nil {
			d.pointer.onDown = nil
			d.trimPointer()
		}
		return d
	}
	d.ensurePointer().onDown = fn
	return d
}

// OnPointerMove registers fn for pointer movement over the element (or to it
// exclusively while it holds CapturePointer). Returning true consumes the
// event, stops propagation to ancestors, and invalidates the owning view;
// returning false passes the event on without scheduling a re-render.
// Disabled elements get no moves. The element needs an ID.
func (d *DivElement) OnPointerMove(fn func(cx *Cx, e PointerEvent) bool) *DivElement {
	if fn == nil {
		if d.pointer != nil {
			d.pointer.onMove = nil
			d.trimPointer()
		}
		return d
	}
	d.ensurePointer().onMove = fn
	return d
}

// OnPointerUp registers fn for pointer button releases over the element (or to
// it exclusively while it holds CapturePointer; implicit touch capture bubbles
// along the contact's initial target chain). Returning true stops propagation
// and invalidates the owning view. The element needs an ID.
func (d *DivElement) OnPointerUp(fn func(cx *Cx, e PointerEvent) bool) *DivElement {
	if fn == nil {
		if d.pointer != nil {
			d.pointer.onUp = nil
			d.trimPointer()
		}
		return d
	}
	d.ensurePointer().onUp = fn
	return d
}

// OnPointerCancel registers fn when an active pointer session is interrupted
// (platform cancellation, modal block, unmounting, or drag-and-drop takeover).
// Returning true stops propagation and invalidates the owning view, without
// preventing internal capture cleanup. The element needs an ID.
func (d *DivElement) OnPointerCancel(fn func(cx *Cx, e PointerEvent) bool) *DivElement {
	if fn == nil {
		if d.pointer != nil {
			d.pointer.onCancel = nil
			d.trimPointer()
		}
		return d
	}
	d.ensurePointer().onCancel = fn
	return d
}

// OnPointerEnter registers fn when a hover pointer enters the element (or when
// a touch contact starts over it). Handlers of nested elements run outermost
// first. The element needs an ID; the owning view re-renders.
func (d *DivElement) OnPointerEnter(fn func(cx *Cx, e PointerEvent)) *DivElement {
	if fn == nil {
		if d.pointer != nil {
			d.pointer.onEnter = nil
			d.trimPointer()
		}
		return d
	}
	d.ensurePointer().onEnter = fn
	return d
}

// OnPointerLeave registers fn when a pointer stops hovering over the element
// or when an active touch contact finishes or is cancelled. Handlers run
// innermost first. The element needs an ID; the owning view re-renders.
func (d *DivElement) OnPointerLeave(fn func(cx *Cx, e PointerEvent)) *DivElement {
	if fn == nil {
		if d.pointer != nil {
			d.pointer.onLeave = nil
			d.trimPointer()
		}
		return d
	}
	d.ensurePointer().onLeave = fn
	return d
}

// CapturePointer assigns explicit exclusive capture of the active pointer
// identified by pointerID to the currently handling element with full ID id.
// Subsequent move, up, and cancel events for that pointerID route exclusively
// to id until released, the primary capturing button releases with no held
// chorded release condition, or the session is cancelled. Only valid inside an
// active OnPointerDown or OnPointerMove handler for id on the same window;
// fails if another element already holds capture on pointerID.
func (cx *Cx) CapturePointer(id string, pointerID int) bool {
	if cx == nil || cx.w == nil || id == "" {
		return false
	}
	return cx.w.capturePointer(id, pointerID)
}

// ReleasePointerCapture explicitly releases an active CapturePointer held by
// id for pointerID.
func (cx *Cx) ReleasePointerCapture(id string, pointerID int) {
	if cx == nil || cx.w == nil || id == "" {
		return
	}
	cx.w.releasePointerCapture(id, pointerID)
}

// pointerMoved delivers a pointer move to active capture/hover OnPointerMove
// handlers. For mouse/pen with explicit capture it routes exclusively to the
// captured node; otherwise it walks w.hoverChain (skipping unrelated siblings
// while an element has implicit press capture). Touch moves use touchMoved.
func (w *windowRuntime) pointerMoved(f *frame, snap pointerSnapshot, p Point) bool {
	var excl *node
	if ptr := w.findPointer(snap.id); ptr != nil {
		if ptr.explicitCaptureID != "" {
			if n := f.byID.get(ptr.explicitCaptureID); n != nil && !n.disabled && !n.isHidden() && !f.blocked(n) {
				if n.pointer != nil && n.pointer.onMove != nil {
					ev := snap.uiEvent(f, n, PointerMove, PointerButtonNone, ptr.buttons, p)
					sessID := ptr.sessionID
					w.pointerDispatch = pointerDispatchState{
						active: true, window: w, pointerID: snap.id, sessionID: sessID,
						phase: PointerMove, targetID: n.id, triggerButton: ptr.primaryActiveButton(),
					}
					consumed := n.pointer.onMove(w.nodeContext(n), ev)
					w.pointerDispatch = pointerDispatchState{}
					if consumed {
						w.afterHandler(n.owner, causeEvent, n.id)
					}
					return consumed
				}
			}
			return false
		}
		if ptr.ownerID != "" {
			excl = f.byID.get(ptr.ownerID)
		}
	}
	sessID := uint64(0)
	var btns PointerButtons
	var triggerBtn PointerButton
	if ptr := w.findPointer(snap.id); ptr != nil {
		sessID = ptr.sessionID
		btns = ptr.buttons
		triggerBtn = ptr.primaryActiveButton()
	}
	for _, id := range w.hoverChain {
		if w.pointerInterrupted(f) || (sessID != 0 && w.findPointerBySession(sessID) == nil) {
			return false
		}
		n := f.byID.get(id)
		if n == nil || n.pointer == nil || n.pointer.onMove == nil || n.disabled || n.isHidden() || f.blocked(n) {
			continue
		}
		if excl != nil && !f.contains(n, excl) && !f.contains(excl, n) {
			continue // another element has the pointer
		}
		ev := snap.uiEvent(f, n, PointerMove, PointerButtonNone, btns, p)
		w.pointerDispatch = pointerDispatchState{
			active: true, window: w, pointerID: snap.id, sessionID: sessID,
			phase: PointerMove, targetID: n.id, triggerButton: triggerBtn,
		}
		consumed := n.pointer.onMove(w.nodeContext(n), ev)
		w.pointerDispatch = pointerDispatchState{}
		if consumed {
			w.afterHandler(n.owner, causeEvent, n.id)
			return true
		}
	}
	return false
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
// hover chain that are not in the new one (innermost first), then
// pointerEntered runs OnPointerEnter on newly entered elements (outermost first).
func (w *windowRuntime) pointerLeftAndEntered(old, now []string, snap pointerSnapshot, p Point) {
	if w.closed {
		return
	}
	f := w.presented
	if f == nil {
		return
	}
	deferBoundary := w.commitPhaseKind() == phaseInternal
	left, entered := hoverChanges(old, now)
	for _, id := range left {
		if w.closed {
			return
		}
		if n := f.byID.get(id); n != nil && n.pointer != nil && n.pointer.onLeave != nil {
			ev := snap.uiEvent(f, n, PointerLeave, PointerButtonNone, snap.buttons, p)
			if deferBoundary {
				w.postCommit = append(w.postCommit, postCommitEvent{
					kind:      postCommitPointerLeave,
					id:        n.id,
					owner:     n.owner,
					dir:       n.ts.layoutDirection,
					th:        w.nodeTheme(n),
					pointerEv: ev,
					onPointer: n.pointer.onLeave,
				})
				continue
			}
			n.pointer.onLeave(w.nodeContext(n), ev)
			w.afterHandler(n.owner, causeEvent, n.id)
			if w.closed {
				return
			}
		}
	}
	for i := len(entered) - 1; i >= 0; i-- {
		id := entered[i]
		if w.closed {
			return
		}
		if n := f.byID.get(id); n != nil && !n.disabled && !n.isHidden() && n.pointer != nil && n.pointer.onEnter != nil {
			ev := snap.uiEvent(f, n, PointerEnter, PointerButtonNone, snap.buttons, p)
			if deferBoundary {
				w.postCommit = append(w.postCommit, postCommitEvent{
					kind:      postCommitPointerEnter,
					id:        n.id,
					owner:     n.owner,
					dir:       n.ts.layoutDirection,
					th:        w.nodeTheme(n),
					pointerEv: ev,
					onPointer: n.pointer.onEnter,
				})
				continue
			}
			n.pointer.onEnter(w.nodeContext(n), ev)
			w.afterHandler(n.owner, causeEvent, n.id)
			if w.closed {
				return
			}
		}
	}
}

// pointerSnapshot holds normalized non-local fields for synthesizing PointerEvent.
type pointerSnapshot struct {
	id            int
	typ           PointerType
	primary       bool
	buttons       PointerButtons
	mods          Modifiers
	at            time.Time
	pressure      float32
	tiltX, tiltY  float32
	twist         float32
	contactWidth  float32
	contactHeight float32
	eraser        bool
}

func (s pointerSnapshot) uiEvent(f *frame, n *node, phase PointerPhase, btn PointerButton, btns PointerButtons, p Point) PointerEvent {
	var local Point
	var size Size
	if f != nil && n != nil {
		local = f.local(n, p)
		size = n.localSize(f.scale)
	}
	pressure := s.pressure
	if phase == PointerCancel || ((phase == PointerUp || phase == PointerLeave) && btns == 0) {
		if btns == 0 {
			pressure = 0
		}
	} else if btns != 0 && pressure == 0 {
		pressure = 0.5
	}
	return PointerEvent{
		Phase:         phase,
		X:             p.X,
		Y:             p.Y,
		LocalX:        local.X,
		LocalY:        local.Y,
		Width:         size.Width,
		Height:        size.Height,
		Mods:          s.mods,
		PointerID:     s.id,
		Type:          s.typ,
		Primary:       s.primary,
		Button:        btn,
		Buttons:       btns,
		Pressure:      pressure,
		TiltX:         s.tiltX,
		TiltY:         s.tiltY,
		Twist:         s.twist,
		ContactWidth:  s.contactWidth,
		ContactHeight: s.contactHeight,
		Eraser:        s.eraser,
	}
}

func (s pointerSnapshot) clone() pointerSnapshot {
	return s
}

func snapshotFromPlatform(e platform.PointerEvent, id int, typ PointerType, primary bool, btns PointerButtons) pointerSnapshot {
	return pointerSnapshot{
		id:            id,
		typ:           typ,
		primary:       primary,
		buttons:       btns,
		mods:          Modifiers(e.Mods),
		at:            e.Time,
		pressure:      e.Pressure,
		tiltX:         e.TiltX,
		tiltY:         e.TiltY,
		twist:         e.Twist,
		contactWidth:  e.ContactWidth,
		contactHeight: e.ContactHeight,
		eraser:        e.Eraser,
	}
}

func (s *pointerSnapshot) toPlatform(phase platform.PointerPhase, btn platform.PointerButton, p Point) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:         phase,
		X:             p.X,
		Y:             p.Y,
		Button:        btn,
		Buttons:       platform.PointerButtons(s.buttons),
		Mods:          platform.Modifiers(s.mods),
		Time:          s.at,
		PointerID:     s.id,
		Type:          platform.PointerType(s.typ),
		Primary:       s.primary,
		Pressure:      s.pressure,
		TiltX:         s.tiltX,
		TiltY:         s.tiltY,
		Twist:         s.twist,
		ContactWidth:  s.contactWidth,
		ContactHeight: s.contactHeight,
		Eraser:        s.eraser,
	}
}

// HoverAt moves the pointer to a window position without pressing a
// button, like a user moving the mouse (hover styles, OnPointerMove).
func (h *Headless) HoverAt(x, y float32) {
	h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, Primary: true, X: x, Y: y}) })
}

// LeaveWindow moves the pointer out of the window (OnPointerLeave).
func (h *Headless) LeaveWindow() {
	h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerLeave, Primary: true}) })
}

func cloneStrings(s []string) []string {
	return slices.Clone(s)
}
