//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// XI 2.2 touch delivery uses passive event selection with XI_TouchOwnership
// rather than XIGrabTouchBegin, so the client never calls XIAllowTouchEvents.
// If a window manager passively grabs a sequence, the client still receives
// XI_TouchBegin and XI_TouchUpdate (including XITouchPendingEnd on lift);
// receiving XI_TouchOwnership before XI_TouchEnd commits the lift as
// PointerUp+PointerLeave, while XI_TouchEnd without ownership is delivered as
// PointerCancel+PointerLeave.
//
// Protocol limitation: XWayland synthesizes a plain XI_TouchEnd when translating
// wl_touch.cancel after granting initial XI_TouchOwnership, so native Wayland
// cancellation is handled by the Wayland backend instead.

const (
	maxActiveTouchContacts = 64
	inlineTouchCancelCap   = 8
	defaultContactPressure = float32(0.5)
)

type xiTouchKey struct {
	source  int32
	touchID uint32
}

type xiTouchContact struct {
	source     int32
	touchID    uint32
	window     *window
	pointerID  int
	primary    bool
	owned      bool
	pendingEnd bool
	x, y       float32
	pressure   float32
	clicks     int
}

func (c xiTouchContact) key() xiTouchKey {
	return xiTouchKey{source: c.source, touchID: c.touchID}
}

type xiTouchClick struct {
	window  *window
	counter clickCounter
}

func (c *xiTouchClick) reset() {
	c.window = nil
	c.counter.reset()
}

type xiTouchState struct {
	nextPointerID  int
	selected       map[uint64]struct{}
	contacts       []xiTouchContact
	primaryBatches map[*window]bool
	click          xiTouchClick
}

// xiTouchBatch is a value-typed emission plan produced after state mutation so
// user callbacks never observe pointers into the contacts slice.
type xiTouchBatch struct {
	window *window
	events [2]platform.PointerEvent
	n      int
}

func deliverTouchBatch(b xiTouchBatch) {
	for i := range b.n {
		if !canDeliverTouch(b.window) {
			return
		}
		b.window.h.Pointer(b.events[i])
	}
}

func canAcceptTouch(w *window) bool {
	return w != nil && !w.closed && !w.hidden && w.h != nil && !windowFFITripped(w)
}

func canDeliverTouch(w *window) bool {
	return w != nil && !w.closed && w.h != nil && !windowFFITripped(w)
}

func windowFFITripped(w *window) bool {
	return w != nil && w.p != nil && w.p.ffiTripped()
}

func windowDoubleClickInterval(w *window) time.Duration {
	if w != nil && w.p != nil {
		return w.p.DoubleClickInterval()
	}
	return platform.DefaultDoubleClickInterval
}

func (s *xiTouchState) markSelected(windowID uint64) {
	if windowID == 0 {
		return
	}
	if s.selected == nil {
		s.selected = make(map[uint64]struct{})
	}
	s.selected[windowID] = struct{}{}
}

func (s *xiTouchState) clearSelected(windowID uint64) {
	if windowID == 0 || s.selected == nil {
		return
	}
	delete(s.selected, windowID)
}

func (s *xiTouchState) isSelected(windowID uint64) bool {
	if windowID == 0 || s.selected == nil {
		return false
	}
	_, ok := s.selected[windowID]
	return ok
}

func (s *xiTouchState) indexOf(source int32, touchID uint32) int {
	want := xiTouchKey{source: source, touchID: touchID}
	for i := range s.contacts {
		if s.contacts[i].key() == want {
			return i
		}
	}
	return -1
}

func (s *xiTouchState) hasActiveSource(source int32) bool {
	for i := range s.contacts {
		if s.contacts[i].source == source {
			return true
		}
	}
	return false
}

func (s *xiTouchState) hasActiveWindow(w *window) bool {
	for i := range s.contacts {
		if s.contacts[i].window == w {
			return true
		}
	}
	return false
}

func (s *xiTouchState) hasActivePointerID(id int) bool {
	for i := range s.contacts {
		if s.contacts[i].pointerID == id {
			return true
		}
	}
	return false
}

func (s *xiTouchState) allocPointerID() int {
	for {
		if s.nextPointerID == math.MaxInt || s.nextPointerID <= 0 {
			s.nextPointerID = 1
		} else {
			s.nextPointerID++
		}
		if !s.hasActivePointerID(s.nextPointerID) {
			return s.nextPointerID
		}
	}
}

func (s *xiTouchState) removeAt(idx int) xiTouchContact {
	entry := s.contacts[idx]
	copy(s.contacts[idx:], s.contacts[idx+1:])
	last := len(s.contacts) - 1
	s.contacts[last] = xiTouchContact{}
	s.contacts = s.contacts[:last]
	if !s.hasActiveWindow(entry.window) {
		delete(s.primaryBatches, entry.window)
	}
	return entry
}

// drainContacts removes every contact matching pred into stack (zero heap
// allocation up to cap(stack)) or a heap slice when more contacts match,
// clears trailing slots, and prunes affected window tracking state.
func (s *xiTouchState) drainContacts(stack []xiTouchContact, pred func(xiTouchContact) bool) []xiTouchContact {
	dst := stack[:0]
	var heap []xiTouchContact
	kept := 0
	for i := range s.contacts {
		c := s.contacts[i]
		if pred(c) {
			if heap != nil {
				heap = append(heap, c)
			} else if len(dst) < cap(dst) {
				dst = append(dst, c)
			} else {
				newCap := max(cap(dst)*2, inlineTouchCancelCap)
				heap = make([]xiTouchContact, len(dst)+1, newCap)
				copy(heap, dst)
				heap[len(dst)] = c
			}
			continue
		}
		s.contacts[kept] = c
		kept++
	}
	clear(s.contacts[kept:])
	s.contacts = s.contacts[:kept]
	if heap != nil {
		dst = heap
	}
	for i := range dst {
		win := dst[i].window
		if !s.hasActiveWindow(win) {
			delete(s.primaryBatches, win)
		}
		if s.click.window == win {
			s.click.reset()
		}
	}
	return dst
}

func touchLogicalPoint(w *window, rawX, rawY float64) (float32, float32, bool) {
	if !isFinite(rawX) || !isFinite(rawY) {
		return 0, 0, false
	}
	scale := float32(1)
	if w != nil && w.p != nil && isFinite(float64(w.p.scale)) && w.p.scale > 0 {
		scale = w.p.scale
	}
	lx := float32(rawX / float64(scale))
	ly := float32(rawY / float64(scale))
	if !isFinite(float64(lx)) || !isFinite(float64(ly)) {
		return 0, 0, false
	}
	return lx, ly, true
}

func samplePressure(d *xiDevice, v xiValuatorState) (float32, bool) {
	if d == nil || !d.pressure.valid {
		return 0, false
	}
	mask, values, ok := decodeXIValuators(v)
	if !ok {
		return 0, false
	}
	raw, present := xiValuatorSample(mask, values, d.pressure.number)
	if !present || !isFinite(raw) {
		return 0, false
	}
	p := d.pressure
	if raw <= p.min {
		return 0, true
	}
	if raw >= p.max {
		return 1, true
	}
	norm := float32((raw - p.min) / (p.max - p.min))
	if norm <= 0 || math.IsNaN(float64(norm)) {
		return 0, true
	}
	if norm >= 1 {
		return 1, true
	}
	return norm, true
}

func touchDownBatch(c xiTouchContact, mods platform.Modifiers, at time.Time) xiTouchBatch {
	return xiTouchBatch{
		window: c.window,
		n:      1,
		events: [2]platform.PointerEvent{{
			Phase:     platform.PointerDown,
			Type:      platform.PointerTouch,
			Primary:   c.primary,
			Button:    platform.PointerButtonPrimary,
			Buttons:   platform.PointerButtonsPrimary,
			PointerID: c.pointerID,
			X:         c.x,
			Y:         c.y,
			Clicks:    c.clicks,
			Mods:      mods,
			Pressure:  c.pressure,
			Time:      at,
		}},
	}
}

func touchMoveBatch(c xiTouchContact, mods platform.Modifiers, at time.Time) xiTouchBatch {
	return xiTouchBatch{
		window: c.window,
		n:      1,
		events: [2]platform.PointerEvent{{
			Phase:     platform.PointerMove,
			Type:      platform.PointerTouch,
			Primary:   c.primary,
			Button:    platform.PointerButtonNone,
			Buttons:   platform.PointerButtonsPrimary,
			PointerID: c.pointerID,
			X:         c.x,
			Y:         c.y,
			Mods:      mods,
			Pressure:  c.pressure,
			Time:      at,
		}},
	}
}

func touchEndBatch(c xiTouchContact, mods platform.Modifiers, at time.Time) xiTouchBatch {
	phase := platform.PointerCancel
	button := platform.PointerButtonNone
	clicks := 0
	if c.owned {
		phase = platform.PointerUp
		button = platform.PointerButtonPrimary
		clicks = c.clicks
	}
	return xiTouchBatch{
		window: c.window,
		n:      2,
		events: [2]platform.PointerEvent{
			{
				Phase:     phase,
				Type:      platform.PointerTouch,
				Primary:   c.primary,
				Button:    button,
				Buttons:   platform.PointerButtonsNone,
				PointerID: c.pointerID,
				X:         c.x,
				Y:         c.y,
				Clicks:    clicks,
				Mods:      mods,
				Pressure:  0,
				Time:      at,
			},
			{
				Phase:     platform.PointerLeave,
				Type:      platform.PointerTouch,
				Primary:   c.primary,
				Button:    platform.PointerButtonNone,
				Buttons:   platform.PointerButtonsNone,
				PointerID: c.pointerID,
				X:         c.x,
				Y:         c.y,
				Mods:      mods,
				Pressure:  0,
				Time:      at,
			},
		},
	}
}

func touchCancelBatch(c xiTouchContact, at time.Time) xiTouchBatch {
	c.owned = false
	return touchEndBatch(c, 0, at)
}

func (xi *xInput) dispatchTouch(w *window, e *xiDeviceEvent) {
	switch e.EventType {
	case xiTouchBegin:
		xi.touchBegin(w, e)
	case xiTouchUpdate:
		xi.touchUpdate(w, e)
	case xiTouchEnd:
		xi.touchEnd(w, e)
	}
}

func (xi *xInput) touchBegin(w *window, e *xiDeviceEvent) {
	if !canAcceptTouch(w) || !xi.acceptsDirectTouch(e.Source) {
		return
	}
	lx, ly, ok := touchLogicalPoint(w, e.X, e.Y)
	if !ok {
		return
	}
	touchID := uint32(e.Detail)
	if oldIdx := xi.touch.indexOf(e.Source, touchID); oldIdx >= 0 {
		old := xi.touch.removeAt(oldIdx)
		if xi.touch.click.window == old.window {
			xi.touch.click.reset()
		}
		deliverTouchBatch(touchCancelBatch(old, time.Time{}))
		if !canAcceptTouch(w) || xi.touch.indexOf(e.Source, touchID) >= 0 {
			return
		}
	}
	if len(xi.touch.contacts) >= maxActiveTouchContacts {
		return
	}
	if xi.touch.primaryBatches == nil {
		xi.touch.primaryBatches = make(map[*window]bool)
	}
	primary := !xi.touch.primaryBatches[w]
	clicks := 1
	if primary {
		if xi.touch.click.window != w {
			xi.touch.click.reset()
		}
		clicks = xi.touch.click.counter.press(
			platform.PointerButtonPrimary,
			uint32(e.Time),
			lx, ly,
			windowDoubleClickInterval(w),
		)
		xi.touch.click.window = w
	} else {
		xi.touch.click.reset()
	}
	pressure, okP := samplePressure(xi.devices[e.Source], e.Valuators)
	if !okP {
		pressure = defaultContactPressure
	}
	entry := xiTouchContact{
		source:    e.Source,
		touchID:   touchID,
		window:    w,
		pointerID: xi.touch.allocPointerID(),
		primary:   primary,
		x:         lx,
		y:         ly,
		pressure:  pressure,
		clicks:    clicks,
	}
	xi.touch.contacts = append(xi.touch.contacts, entry)
	xi.touch.primaryBatches[w] = true
	deliverTouchBatch(touchDownBatch(entry, modifiersFromState(e.Mods.Effective), inputTime(e.Time)))
}

func (xi *xInput) dispatchTouchOwnership(w *window, e *xiTouchOwnershipEvent) {
	if w == nil || w.closed || w.hidden {
		return
	}
	idx := xi.touch.indexOf(e.Source, e.TouchID)
	if idx < 0 || xi.touch.contacts[idx].window != w {
		return
	}
	xi.touch.contacts[idx].owned = true
}

func (xi *xInput) touchUpdate(w *window, e *xiDeviceEvent) {
	idx := xi.touch.indexOf(e.Source, uint32(e.Detail))
	if idx < 0 || xi.touch.contacts[idx].window != w {
		return
	}
	if w.closed || w.hidden {
		xi.cancelWindowTouches(w)
		return
	}
	c := &xi.touch.contacts[idx]
	if c.pendingEnd {
		return
	}
	lx, ly, okPos := touchLogicalPoint(w, e.X, e.Y)
	pressure, okP := samplePressure(xi.devices[e.Source], e.Valuators)
	pendingEnd := e.Flags&xiTouchPendingEnd != 0
	if !pendingEnd && !okPos && !okP {
		return
	}
	changed := (okPos && (lx != c.x || ly != c.y)) || (okP && pressure != c.pressure)
	if okPos {
		c.x, c.y = lx, ly
	}
	if okP {
		c.pressure = pressure
	}
	if pendingEnd {
		c.pendingEnd = true
		if !changed {
			return
		}
	}
	entry := *c
	deliverTouchBatch(touchMoveBatch(entry, modifiersFromState(e.Mods.Effective), inputTime(e.Time)))
}

func (xi *xInput) touchEnd(w *window, e *xiDeviceEvent) {
	idx := xi.touch.indexOf(e.Source, uint32(e.Detail))
	if idx < 0 || xi.touch.contacts[idx].window != w {
		return
	}
	if w.closed || w.hidden {
		xi.cancelWindowTouches(w)
		return
	}
	if lx, ly, okPos := touchLogicalPoint(w, e.X, e.Y); okPos {
		xi.touch.contacts[idx].x, xi.touch.contacts[idx].y = lx, ly
	}
	entry := xi.touch.removeAt(idx)
	if !entry.owned && xi.touch.click.window == w {
		xi.touch.click.reset()
	}
	deliverTouchBatch(touchEndBatch(entry, modifiersFromState(e.Mods.Effective), inputTime(e.Time)))
}

func (xi *xInput) cancelWindowTouches(w *window) {
	if w == nil {
		return
	}
	if xi.touch.click.window == w {
		xi.touch.click.reset()
	}
	var stack [inlineTouchCancelCap]xiTouchContact
	removed := xi.touch.drainContacts(stack[:0], func(c xiTouchContact) bool {
		return c.window == w
	})
	if w.closed {
		xi.touch.clearSelected(w.id)
		return
	}
	for i := range removed {
		deliverTouchBatch(touchCancelBatch(removed[i], time.Time{}))
		if windowFFITripped(w) {
			return
		}
	}
}

func (xi *xInput) cancelRemovedDeviceTouches(p *plat) {
	var stack [inlineTouchCancelCap]xiTouchContact
	removed := xi.touch.drainContacts(stack[:0], func(c xiTouchContact) bool {
		d := xi.devices[c.source]
		return d == nil || d.touchMode != xiTouchDirect
	})
	for i := range removed {
		deliverTouchBatch(touchCancelBatch(removed[i], time.Time{}))
		if p != nil && p.ffiTripped() {
			return
		}
	}
}
