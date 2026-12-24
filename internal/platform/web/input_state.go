package web

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const doubleClickSlop float32 = 4

const (
	maxActivePointers = 64
	maxPointerBatch   = 12
)

// pointerBatch is a stack-allocated event sequence returned by pure pointer
// transitions so callers finish state updates before invoking reentrant handlers.
type pointerBatch struct {
	events [maxPointerBatch]platform.PointerEvent
	n      int
}

func (b *pointerBatch) add(ev platform.PointerEvent) {
	if b.n < len(b.events) {
		b.events[b.n] = ev
		b.n++
	}
}

func (b *pointerBatch) slice() []platform.PointerEvent {
	return b.events[:b.n]
}

type clickCounter struct {
	valid  bool
	button platform.PointerButton
	tsMs   float64
	x, y   float32
	count  int
}

func (c *clickCounter) press(b platform.PointerButton, tsMs float64, x, y float32, interval time.Duration) int {
	limitMs := float64(platform.ClampDoubleClickInterval(interval) / time.Millisecond)
	dx, dy := x-c.x, y-c.y
	inTime := tsMs > 0 && c.tsMs > 0 && tsMs-c.tsMs >= 0 && tsMs-c.tsMs <= limitMs
	inSlop := dx <= doubleClickSlop && dx >= -doubleClickSlop && dy <= doubleClickSlop && dy >= -doubleClickSlop
	if c.valid && c.button == b && inTime && inSlop {
		c.count++
	} else {
		c.count = 1
	}
	c.valid = true
	c.button = b
	c.tsMs = tsMs
	c.x = x
	c.y = y
	return c.count
}

func (c *clickCounter) reset() {
	*c = clickCounter{}
}

type webPointerEntry struct {
	osID       int32
	pointerID  int
	typ        platform.PointerType
	primary    bool
	inContact  bool
	eraser     bool
	buttons    platform.PointerButtons
	lastX      float32
	lastY      float32
	downClicks [platform.PointerButtonCount]int
}

func (e *webPointerEntry) isContact() bool {
	return e.inContact || e.buttons != 0
}

// webPointerState owns pointer primary assignment, active contact tracking,
// chorded button expansion, leave/cancel pairing, and per-device click counts.
// Every method mutates state purely without invoking external callbacks.
type webPointerState struct {
	entries            []webPointerEntry
	nextID             int
	touchPrimaryActive bool

	mouseInside     bool
	mouseButtons    platform.PointerButtons
	mouseLastX      float32
	mouseLastY      float32
	mouseDownClicks [platform.PointerButtonCount]int

	mouseClicks clickCounter
	touchClicks clickCounter
	penClicks   clickCounter
}

func (s *webPointerState) reset() {
	*s = webPointerState{}
}

func (s *webPointerState) indexByOSID(osID int32) int {
	for i := range s.entries {
		if s.entries[i].osID == osID {
			return i
		}
	}
	return -1
}

func (s *webPointerState) indexByOSIDAndType(osID int32, typ platform.PointerType) int {
	for i := range s.entries {
		if s.entries[i].osID == osID && s.entries[i].typ == typ {
			return i
		}
	}
	return -1
}

func (s *webPointerState) hasActiveType(typ platform.PointerType) bool {
	for i := range s.entries {
		if s.entries[i].typ == typ {
			return true
		}
	}
	return false
}

func (s *webPointerState) removeAt(idx int) webPointerEntry {
	entry := s.entries[idx]
	s.entries = slices.Delete(s.entries, idx, idx+1)
	if entry.typ == platform.PointerTouch && entry.primary {
		s.touchPrimaryActive = false
	}
	return entry
}

func (s *webPointerState) resetClicksFor(typ platform.PointerType) {
	switch typ {
	case platform.PointerMouse:
		s.mouseClicks.reset()
	case platform.PointerTouch:
		s.touchClicks.reset()
	case platform.PointerPen:
		s.penClicks.reset()
	}
}

func (s *webPointerState) allocEntry(osID int32, typ platform.PointerType, x, y float32, eraser bool) int {
	if len(s.entries) >= maxActivePointers {
		return -1
	}
	s.nextID++
	var primary bool
	if typ == platform.PointerTouch {
		primary = !s.touchPrimaryActive
		if primary {
			s.touchPrimaryActive = true
		}
	} else {
		primary = !s.hasActiveType(platform.PointerPen)
	}
	s.entries = append(s.entries, webPointerEntry{
		osID:      osID,
		pointerID: s.nextID,
		typ:       typ,
		primary:   primary,
		eraser:    eraser,
		lastX:     x,
		lastY:     y,
	})
	return len(s.entries) - 1
}

func pickButtonFromMask(preferred platform.PointerButton, mask platform.PointerButtons) platform.PointerButton {
	if mask.Has(preferred) {
		return preferred
	}
	for b := platform.PointerButtonPrimary; b <= platform.PointerButtonForward; b++ {
		if mask.Has(b) {
			return b
		}
	}
	return platform.PointerButtonNone
}

func entryLeaveEvent(e webPointerEntry, mods platform.Modifiers, at time.Time) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:     platform.PointerLeave,
		Type:      e.typ,
		Primary:   e.primary,
		PointerID: e.pointerID,
		X:         e.lastX,
		Y:         e.lastY,
		Mods:      mods,
		Time:      at,
	}
}

func entryCancelEvent(e webPointerEntry, mods platform.Modifiers, at time.Time) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:     platform.PointerCancel,
		Type:      e.typ,
		Primary:   e.primary,
		PointerID: e.pointerID,
		X:         e.lastX,
		Y:         e.lastY,
		Mods:      mods,
		Time:      at,
	}
}

func pointerEventFromMsg(
	phase platform.PointerPhase,
	pointerID int,
	primary bool,
	btn platform.PointerButton,
	buttons platform.PointerButtons,
	clicks int,
	pressure float32,
	msg ControlMessage,
	at time.Time,
) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:         phase,
		Type:          msg.PointerType,
		Primary:       primary,
		Button:        btn,
		Buttons:       buttons,
		Eraser:        msg.PointerType == platform.PointerPen && msg.Eraser,
		PointerID:     pointerID,
		X:             msg.X,
		Y:             msg.Y,
		Clicks:        clicks,
		Mods:          msg.Mods,
		Pressure:      pressure,
		TiltX:         msg.TiltX,
		TiltY:         msg.TiltY,
		Twist:         msg.Twist,
		ContactWidth:  msg.ContactWidth,
		ContactHeight: msg.ContactHeight,
		Time:          at,
	}
}

func (s *webPointerState) retireEntry(idx int, mods platform.Modifiers, at time.Time) pointerBatch {
	var batch pointerBatch
	entry := s.removeAt(idx)
	s.resetClicksFor(entry.typ)
	if entry.isContact() {
		batch.add(entryCancelEvent(entry, mods, at))
	}
	batch.add(entryLeaveEvent(entry, mods, at))
	return batch
}

// retireConflictingPointer retires any existing touch/pen slot that collides
// with msg's osID (cross-type collision on Down/Move, or active same-type
// collision on Down). Callers dispatch the returned batch before calling step.
func (s *webPointerState) retireConflictingPointer(msg ControlMessage, at time.Time) pointerBatch {
	if msg.PointerPhase != platform.PointerDown && msg.PointerPhase != platform.PointerMove {
		return pointerBatch{}
	}
	idx := s.indexByOSID(msg.PointerID)
	if idx < 0 {
		return pointerBatch{}
	}
	entry := &s.entries[idx]
	crossType := entry.typ != msg.PointerType
	activeSameDown := !crossType && msg.PointerPhase == platform.PointerDown && entry.isContact()
	if !crossType && !activeSameDown {
		return pointerBatch{}
	}
	return s.retireEntry(idx, msg.Mods, at)
}

func (s *webPointerState) step(msg ControlMessage, at time.Time, dblClick time.Duration) pointerBatch {
	switch msg.PointerType {
	case platform.PointerMouse:
		return s.stepMouse(msg, at, dblClick)
	case platform.PointerTouch:
		return s.stepTouch(msg, at, dblClick)
	case platform.PointerPen:
		return s.stepPen(msg, at, dblClick)
	default:
		return pointerBatch{}
	}
}

func (s *webPointerState) applyChordedTransitions(
	batch *pointerBatch,
	cur *platform.PointerButtons,
	downClicks *[platform.PointerButtonCount]int,
	clicks *clickCounter,
	primary bool,
	pointerID int,
	msg ControlMessage,
	at time.Time,
	dblClick time.Duration,
) {
	// Process newly pressed buttons before releases so transitions such as
	// Primary -> Secondary keep implicit capture continuously held.
	for toPress := msg.Buttons &^ *cur; toPress != 0; toPress = msg.Buttons &^ *cur {
		btn := pickButtonFromMask(msg.Button, toPress)
		mask, _ := btn.Mask()
		btnIdx, _ := btn.Index()
		*cur |= mask
		count := 1
		if primary {
			count = clicks.press(btn, msg.TimestampMs, msg.X, msg.Y, dblClick)
		} else {
			clicks.reset()
		}
		downClicks[btnIdx] = count
		batch.add(pointerEventFromMsg(platform.PointerDown, pointerID, primary, btn, *cur, count, msg.Pressure, msg, at))
	}
	for toRelease := *cur &^ msg.Buttons; toRelease != 0; toRelease = *cur &^ msg.Buttons {
		btn := pickButtonFromMask(msg.Button, toRelease)
		mask, _ := btn.Mask()
		btnIdx, _ := btn.Index()
		*cur &^= mask
		count := downClicks[btnIdx]
		downClicks[btnIdx] = 0
		pressure := msg.Pressure
		if msg.PointerType == platform.PointerPen && *cur == 0 {
			pressure = 0
		}
		batch.add(pointerEventFromMsg(platform.PointerUp, pointerID, primary, btn, *cur, count, pressure, msg, at))
	}
}

func (s *webPointerState) releaseButtons(
	batch *pointerBatch,
	cur *platform.PointerButtons,
	downClicks *[platform.PointerButtonCount]int,
	primary bool,
	pointerID int,
	msg ControlMessage,
	at time.Time,
) {
	if msg.Button != platform.PointerButtonNone && cur.Has(msg.Button) {
		mask, _ := msg.Button.Mask()
		btnIdx, _ := msg.Button.Index()
		*cur &^= mask
		count := downClicks[btnIdx]
		downClicks[btnIdx] = 0
		pressure := msg.Pressure
		if msg.PointerType == platform.PointerPen && *cur == 0 {
			pressure = 0
		}
		batch.add(pointerEventFromMsg(platform.PointerUp, pointerID, primary, msg.Button, *cur, count, pressure, msg, at))
	}
	for toRelease := *cur &^ msg.Buttons; toRelease != 0; toRelease = *cur &^ msg.Buttons {
		btn := pickButtonFromMask(platform.PointerButtonNone, toRelease)
		mask, _ := btn.Mask()
		btnIdx, _ := btn.Index()
		*cur &^= mask
		count := downClicks[btnIdx]
		downClicks[btnIdx] = 0
		pressure := msg.Pressure
		if msg.PointerType == platform.PointerPen && *cur == 0 {
			pressure = 0
		}
		batch.add(pointerEventFromMsg(platform.PointerUp, pointerID, primary, btn, *cur, count, pressure, msg, at))
	}
}

func (s *webPointerState) stepMouse(msg ControlMessage, at time.Time, dblClick time.Duration) pointerBatch {
	var batch pointerBatch
	switch msg.PointerPhase {
	case platform.PointerDown:
		s.mouseInside = true
		s.mouseLastX, s.mouseLastY = msg.X, msg.Y
		btn := msg.Button
		if btn == platform.PointerButtonNone {
			btn = pickButtonFromMask(platform.PointerButtonNone, msg.Buttons)
		}
		mask, ok := btn.Mask()
		if !ok || s.mouseButtons.Has(btn) {
			return batch
		}
		btnIdx, _ := btn.Index()
		s.mouseButtons |= mask
		count := s.mouseClicks.press(btn, msg.TimestampMs, msg.X, msg.Y, dblClick)
		s.mouseDownClicks[btnIdx] = count
		batch.add(pointerEventFromMsg(platform.PointerDown, 0, true, btn, s.mouseButtons, count, msg.Pressure, msg, at))
	case platform.PointerMove:
		s.mouseInside = true
		s.mouseLastX, s.mouseLastY = msg.X, msg.Y
		if s.mouseButtons == 0 {
			// Never synthesize PointerDown from a move entering with buttons held.
			batch.add(pointerEventFromMsg(platform.PointerMove, 0, true, platform.PointerButtonNone, 0, 0, msg.Pressure, msg, at))
			return batch
		}
		if s.mouseButtons == msg.Buttons {
			batch.add(pointerEventFromMsg(platform.PointerMove, 0, true, platform.PointerButtonNone, s.mouseButtons, 0, msg.Pressure, msg, at))
			return batch
		}
		s.applyChordedTransitions(&batch, &s.mouseButtons, &s.mouseDownClicks, &s.mouseClicks, true, 0, msg, at, dblClick)
	case platform.PointerUp:
		s.mouseInside = true
		s.mouseLastX, s.mouseLastY = msg.X, msg.Y
		if s.mouseButtons == 0 {
			return batch
		}
		s.releaseButtons(&batch, &s.mouseButtons, &s.mouseDownClicks, true, 0, msg, at)
	case platform.PointerLeave:
		if !s.mouseInside && s.mouseButtons == 0 {
			return batch
		}
		s.mouseLastX, s.mouseLastY = msg.X, msg.Y
		s.mouseInside = false
		s.mouseClicks.reset()
		if s.mouseButtons != 0 {
			s.mouseButtons = 0
			s.mouseDownClicks = [platform.PointerButtonCount]int{}
			batch.add(pointerEventFromMsg(platform.PointerCancel, 0, true, platform.PointerButtonNone, 0, 0, 0, msg, at))
		}
		batch.add(pointerEventFromMsg(platform.PointerLeave, 0, true, platform.PointerButtonNone, 0, 0, 0, msg, at))
	case platform.PointerCancel:
		s.mouseLastX, s.mouseLastY = msg.X, msg.Y
		s.mouseClicks.reset()
		if s.mouseButtons != 0 {
			s.mouseButtons = 0
			s.mouseDownClicks = [platform.PointerButtonCount]int{}
			batch.add(pointerEventFromMsg(platform.PointerCancel, 0, true, platform.PointerButtonNone, 0, 0, 0, msg, at))
		}
	}
	return batch
}

func (s *webPointerState) stepTouch(msg ControlMessage, at time.Time, dblClick time.Duration) pointerBatch {
	var batch pointerBatch
	switch msg.PointerPhase {
	case platform.PointerDown:
		idx := s.allocEntry(msg.PointerID, platform.PointerTouch, msg.X, msg.Y, false)
		if idx < 0 {
			return batch
		}
		entry := &s.entries[idx]
		buttons := msg.Buttons
		if buttons == 0 {
			buttons = platform.PointerButtonsPrimary
		}
		btn := msg.Button
		if btn == platform.PointerButtonNone {
			btn = platform.PointerButtonPrimary
		}
		entry.inContact = true
		entry.buttons = buttons
		count := 1
		if entry.primary {
			count = s.touchClicks.press(btn, msg.TimestampMs, msg.X, msg.Y, dblClick)
		} else {
			s.touchClicks.reset()
		}
		if btnIdx, ok := btn.Index(); ok {
			entry.downClicks[btnIdx] = count
		}
		batch.add(pointerEventFromMsg(platform.PointerDown, entry.pointerID, entry.primary, btn, buttons, count, msg.Pressure, msg, at))
	case platform.PointerMove:
		idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerTouch)
		if idx < 0 {
			return batch
		}
		entry := &s.entries[idx]
		entry.lastX, entry.lastY = msg.X, msg.Y
		buttons := msg.Buttons
		if buttons == 0 {
			buttons = entry.buttons
		}
		entry.buttons = buttons
		batch.add(pointerEventFromMsg(platform.PointerMove, entry.pointerID, entry.primary, platform.PointerButtonNone, buttons, 0, msg.Pressure, msg, at))
	case platform.PointerUp:
		idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerTouch)
		if idx < 0 {
			return batch
		}
		entry := s.removeAt(idx)
		entry.lastX, entry.lastY = msg.X, msg.Y
		btn := msg.Button
		if btn == platform.PointerButtonNone {
			btn = platform.PointerButtonPrimary
		}
		count := 1
		if btnIdx, ok := btn.Index(); ok && entry.downClicks[btnIdx] > 0 {
			count = entry.downClicks[btnIdx]
		}
		batch.add(pointerEventFromMsg(platform.PointerUp, entry.pointerID, entry.primary, btn, 0, count, msg.Pressure, msg, at))
		batch.add(entryLeaveEvent(entry, msg.Mods, at))
	case platform.PointerCancel, platform.PointerLeave:
		idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerTouch)
		if idx < 0 {
			return batch
		}
		s.entries[idx].lastX, s.entries[idx].lastY = msg.X, msg.Y
		return s.retireEntry(idx, msg.Mods, at)
	}
	return batch
}

func (s *webPointerState) stepPen(msg ControlMessage, at time.Time, dblClick time.Duration) pointerBatch {
	var batch pointerBatch
	switch msg.PointerPhase {
	case platform.PointerDown:
		idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerPen)
		if idx < 0 {
			idx = s.allocEntry(msg.PointerID, platform.PointerPen, msg.X, msg.Y, msg.Eraser)
			if idx < 0 {
				return batch
			}
		}
		entry := &s.entries[idx]
		entry.lastX, entry.lastY = msg.X, msg.Y
		entry.eraser = msg.Eraser
		btn := msg.Button
		if btn == platform.PointerButtonNone {
			btn = pickButtonFromMask(platform.PointerButtonNone, msg.Buttons)
		}
		if btn == platform.PointerButtonNone {
			btn = platform.PointerButtonPrimary
		}
		mask, _ := btn.Mask()
		if entry.buttons.Has(btn) {
			return batch
		}
		entry.buttons |= mask
		entry.inContact = true
		count := 1
		if entry.primary {
			count = s.penClicks.press(btn, msg.TimestampMs, msg.X, msg.Y, dblClick)
		} else {
			s.penClicks.reset()
		}
		btnIdx, _ := btn.Index()
		entry.downClicks[btnIdx] = count
		batch.add(pointerEventFromMsg(platform.PointerDown, entry.pointerID, entry.primary, btn, entry.buttons, count, msg.Pressure, msg, at))
	case platform.PointerMove:
		s.stepPenMove(&batch, msg, at, dblClick)
	case platform.PointerUp:
		idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerPen)
		if idx < 0 || !s.entries[idx].isContact() {
			return batch
		}
		entry := &s.entries[idx]
		entry.lastX, entry.lastY = msg.X, msg.Y
		entry.eraser = msg.Eraser
		s.releaseButtons(&batch, &entry.buttons, &entry.downClicks, entry.primary, entry.pointerID, msg, at)
		entry.inContact = entry.buttons != 0
	case platform.PointerCancel, platform.PointerLeave:
		idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerPen)
		if idx < 0 {
			return batch
		}
		s.entries[idx].lastX, s.entries[idx].lastY = msg.X, msg.Y
		return s.retireEntry(idx, msg.Mods, at)
	}
	return batch
}

func (s *webPointerState) stepPenMove(batch *pointerBatch, msg ControlMessage, at time.Time, dblClick time.Duration) {
	idx := s.indexByOSIDAndType(msg.PointerID, platform.PointerPen)
	if idx < 0 || !s.entries[idx].isContact() {
		// Never synthesize PointerDown from a move entering with buttons held.
		if msg.Buttons != 0 {
			return
		}
		if idx < 0 {
			idx = s.allocEntry(msg.PointerID, platform.PointerPen, msg.X, msg.Y, msg.Eraser)
			if idx < 0 {
				return
			}
		}
		entry := &s.entries[idx]
		entry.lastX, entry.lastY = msg.X, msg.Y
		entry.eraser = msg.Eraser
		batch.add(pointerEventFromMsg(platform.PointerMove, entry.pointerID, entry.primary, platform.PointerButtonNone, 0, 0, 0, msg, at))
		return
	}
	entry := &s.entries[idx]
	entry.lastX, entry.lastY = msg.X, msg.Y
	entry.eraser = msg.Eraser
	if entry.buttons == msg.Buttons {
		batch.add(pointerEventFromMsg(platform.PointerMove, entry.pointerID, entry.primary, platform.PointerButtonNone, entry.buttons, 0, msg.Pressure, msg, at))
		return
	}
	s.applyChordedTransitions(batch, &entry.buttons, &entry.downClicks, &s.penClicks, entry.primary, entry.pointerID, msg, at, dblClick)
	entry.inContact = entry.buttons != 0
}

func (s *webPointerState) cancelAll(at time.Time) []platform.PointerEvent {
	var out []platform.PointerEvent
	s.mouseClicks.reset()
	s.touchClicks.reset()
	s.penClicks.reset()
	s.mouseInside = false
	if s.mouseButtons != 0 {
		s.mouseButtons = 0
		s.mouseDownClicks = [platform.PointerButtonCount]int{}
		out = append(out, platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerMouse,
			Primary:   true,
			PointerID: 0,
			X:         s.mouseLastX,
			Y:         s.mouseLastY,
			Time:      at,
		})
	}
	if len(s.entries) == 0 {
		return out
	}
	entries := s.entries
	s.entries = nil
	s.touchPrimaryActive = false
	for _, entry := range entries {
		if entry.isContact() {
			out = append(out, entryCancelEvent(entry, 0, at))
		}
		out = append(out, entryLeaveEvent(entry, 0, at))
	}
	return out
}

// webPinchState tracks Safari phased gesturestart/gesturechange/gestureend pinch
// streams so orphaned updates/ends are dropped and interrupted gestures close
// cleanly with ScrollEnd.
type webPinchState struct {
	active bool
	lastX  float32
	lastY  float32
	mods   platform.Modifiers
}

func (s *webPinchState) reset() {
	*s = webPinchState{}
}

func (s *webPinchState) endEvent(at time.Time) platform.ScrollEvent {
	ev := platform.ScrollEvent{
		X:       s.lastX,
		Y:       s.lastY,
		Precise: true,
		Mods:    s.mods,
		Phase:   platform.ScrollEnd,
		Pinch:   true,
		Time:    at,
	}
	*s = webPinchState{}
	return ev
}

func (s *webPinchState) cancel(at time.Time) (platform.ScrollEvent, bool) {
	if !s.active {
		return platform.ScrollEvent{}, false
	}
	return s.endEvent(at), true
}

func (s *webPinchState) retireIfNeeded(msg ControlMessage, at time.Time) (platform.ScrollEvent, bool) {
	if !s.active {
		return platform.ScrollEvent{}, false
	}
	interrupt := !msg.Pinch ||
		msg.ScrollPhase == platform.ScrollBegin ||
		msg.ScrollPhase == platform.ScrollNoPhase
	if !interrupt {
		return platform.ScrollEvent{}, false
	}
	return s.endEvent(at), true
}

func (s *webPinchState) step(msg ControlMessage, at time.Time) (platform.ScrollEvent, bool) {
	if !msg.Pinch {
		return platform.ScrollEvent{
			X:       msg.X,
			Y:       msg.Y,
			DX:      msg.DX,
			DY:      msg.DY,
			Precise: msg.Precise,
			Mods:    msg.Mods,
			Phase:   msg.ScrollPhase,
			Time:    at,
		}, true
	}
	switch msg.ScrollPhase {
	case platform.ScrollNoPhase:
		return platform.ScrollEvent{
			X:       msg.X,
			Y:       msg.Y,
			Precise: true,
			Mods:    msg.Mods,
			Phase:   platform.ScrollNoPhase,
			Pinch:   true,
			Magnify: msg.Magnify,
			Time:    at,
		}, true
	case platform.ScrollBegin:
		*s = webPinchState{active: true, lastX: msg.X, lastY: msg.Y, mods: msg.Mods}
		return platform.ScrollEvent{
			X:       msg.X,
			Y:       msg.Y,
			Precise: true,
			Mods:    msg.Mods,
			Phase:   platform.ScrollBegin,
			Pinch:   true,
			Magnify: msg.Magnify,
			Time:    at,
		}, true
	case platform.ScrollUpdate:
		if !s.active {
			return platform.ScrollEvent{}, false
		}
		s.lastX, s.lastY, s.mods = msg.X, msg.Y, msg.Mods
		return platform.ScrollEvent{
			X:       msg.X,
			Y:       msg.Y,
			Precise: true,
			Mods:    msg.Mods,
			Phase:   platform.ScrollUpdate,
			Pinch:   true,
			Magnify: msg.Magnify,
			Time:    at,
		}, true
	case platform.ScrollEnd:
		if !s.active {
			return platform.ScrollEvent{}, false
		}
		*s = webPinchState{}
		return platform.ScrollEvent{
			X:       msg.X,
			Y:       msg.Y,
			Precise: true,
			Mods:    msg.Mods,
			Phase:   platform.ScrollEnd,
			Pinch:   true,
			Magnify: msg.Magnify,
			Time:    at,
		}, true
	default:
		return platform.ScrollEvent{}, false
	}
}
