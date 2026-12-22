package win32

import (
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// Win32 WM_POINTER* messages (winuser.h).
const (
	wmPointerUpdate         uint32 = 0x0245
	wmPointerDown           uint32 = 0x0246
	wmPointerUp             uint32 = 0x0247
	wmPointerEnter          uint32 = 0x0249
	wmPointerLeave          uint32 = 0x024a
	wmPointerCaptureChanged uint32 = 0x024c
)

// POINTER_INPUT_TYPE values (winuser.h).
const (
	ptPointer  uint32 = 1
	ptTouch    uint32 = 2
	ptPen      uint32 = 3
	ptMouse    uint32 = 4
	ptTouchpad uint32 = 5
)

// POINTER_FLAGS values (winuser.h).
const (
	pointerFlagNew            uint32 = 0x00000001
	pointerFlagInRange        uint32 = 0x00000002
	pointerFlagInContact      uint32 = 0x00000004
	pointerFlagFirstButton    uint32 = 0x00000010
	pointerFlagSecondButton   uint32 = 0x00000020
	pointerFlagThirdButton    uint32 = 0x00000040
	pointerFlagFourthButton   uint32 = 0x00000080
	pointerFlagFifthButton    uint32 = 0x00000100
	pointerFlagPrimary        uint32 = 0x00002000
	pointerFlagConfidence     uint32 = 0x00004000
	pointerFlagCanceled       uint32 = 0x00008000
	pointerFlagDown           uint32 = 0x00010000
	pointerFlagUpdate         uint32 = 0x00020000
	pointerFlagUp             uint32 = 0x00040000
	pointerFlagWheel          uint32 = 0x00080000
	pointerFlagHWheel         uint32 = 0x00100000
	pointerFlagCaptureChanged uint32 = 0x00200000
)

// TOUCH_FLAGS and TOUCH_MASK values (winuser.h).
const (
	touchFlagNone          uint32 = 0x00000000
	touchMaskNone          uint32 = 0x00000000
	touchMaskContactArea   uint32 = 0x00000001
	touchMaskOrientation   uint32 = 0x00000002
	touchMaskPressure      uint32 = 0x00000004
	defaultContactPressure        = float32(0.5)
	maxPointerPressure            = float32(1024)
)

// PEN_FLAGS and PEN_MASK values (winuser.h).
const (
	penFlagNone     uint32 = 0x00000000
	penFlagBarrel   uint32 = 0x00000001
	penFlagInverted uint32 = 0x00000002
	penFlagEraser   uint32 = 0x00000004

	penMaskNone     uint32 = 0x00000000
	penMaskPressure uint32 = 0x00000001
	penMaskRotation uint32 = 0x00000002
	penMaskTiltX    uint32 = 0x00000004
	penMaskTiltY    uint32 = 0x00000008
)

// POINTER_BUTTON_CHANGE_TYPE values (winuser.h).
const (
	pointerChangeNone int32 = iota
	pointerChangeFirstButtonDown
	pointerChangeFirstButtonUp
	pointerChangeSecondButtonDown
	pointerChangeSecondButtonUp
	pointerChangeThirdButtonDown
	pointerChangeThirdButtonUp
	pointerChangeFourthButtonDown
	pointerChangeFourthButtonUp
	pointerChangeFifthButtonDown
	pointerChangeFifthButtonUp
)

// Legacy tablet/touch extra-info signature returned by GetMessageExtraInfo for
// mouse messages synthesized from touch or pen input.
const (
	miWPSignature     uint32 = 0xff515700
	miWPSignatureMask uint32 = 0xffffff00
)

// pointerInfo matches Win32 POINTER_INFO (96 B on 64-bit, 88 B on 32-bit).
// MSVC aligns UINT64 to 8 bytes even on x86, so the trailing padding word
// preserves sizeof(POINTER_INFO) == 88 on 32-bit Go targets where uint64 has
// 4-byte alignment; on 64-bit targets it occupies the existing tail padding.
type pointerInfo struct {
	pointerType           uint32
	pointerID             uint32
	frameID               uint32
	pointerFlags          uint32
	sourceDevice          uintptr
	hwndTarget            uintptr
	ptPixelLocation       point
	ptHimetricLocation    point
	ptPixelLocationRaw    point
	ptHimetricLocationRaw point
	dwTime                uint32
	historyCount          uint32
	inputData             int32
	dwKeyStates           uint32
	performanceCount      uint64
	buttonChangeType      int32
	_                     uint32
}

// pointerTouchInfo matches Win32 POINTER_TOUCH_INFO (144 B on 64-bit, 136 B on 32-bit).
type pointerTouchInfo struct {
	pointerInfo  pointerInfo
	touchFlags   uint32
	touchMask    uint32
	rcContact    rect
	rcContactRaw rect
	orientation  uint32
	pressure     uint32
}

// pointerPenInfo matches Win32 POINTER_PEN_INFO (120 B on 64-bit, 112 B on 32-bit).
type pointerPenInfo struct {
	pointerInfo pointerInfo
	penFlags    uint32
	penMask     uint32
	pressure    uint32
	rotation    uint32
	tiltX       int32
	tiltY       int32
}

func pointerIDFromWParam(wParam uintptr) uint32 {
	return uint32(wParam & 0xffff)
}

func shouldHandlePointerType(pt uint32) bool {
	return pt == ptTouch || pt == ptPen
}

func isSynthesizedMouseExtraInfo(extra uintptr) bool {
	return uint32(extra)&miWPSignatureMask == miWPSignature
}

type win32PointerEntry struct {
	osID       uint32
	pointerID  int
	typ        platform.PointerType
	primary    bool
	inContact  bool
	buttons    platform.PointerButtons
	lastX      float32
	lastY      float32
	downClicks [platform.PointerButtonCount]int
}

// win32PointerState tracks active touch contacts and pen sessions for one
// window. All transitions mutate state purely and return value events so
// callers always finish state retirement before invoking reentrant handlers.
type win32PointerState struct {
	entries            []win32PointerEntry
	nextID             int
	touchPrimaryActive bool
	touchClicks        clickCounter
	penClicks          clickCounter
}

func (s *win32PointerState) hasActive(osID uint32) bool {
	return s.indexByOSID(osID) >= 0
}

func (s *win32PointerState) indexByOSID(osID uint32) int {
	for i := range s.entries {
		if s.entries[i].osID == osID {
			return i
		}
	}
	return -1
}

func (s *win32PointerState) hasActiveType(typ platform.PointerType) bool {
	for i := range s.entries {
		if s.entries[i].typ == typ {
			return true
		}
	}
	return false
}

func (s *win32PointerState) allocID() int {
	for {
		if s.nextID == math.MaxInt {
			s.nextID = 1
		} else {
			s.nextID++
		}
		if !s.pointerIDInUse(s.nextID) {
			return s.nextID
		}
	}
}

func (s *win32PointerState) pointerIDInUse(id int) bool {
	for i := range s.entries {
		if s.entries[i].pointerID == id {
			return true
		}
	}
	return false
}

func (s *win32PointerState) removeAt(idx int) win32PointerEntry {
	entry := s.entries[idx]
	s.entries = slices.Delete(s.entries, idx, idx+1)
	if entry.typ == platform.PointerTouch && !s.hasActiveType(platform.PointerTouch) {
		s.touchPrimaryActive = false
	}
	return entry
}

type win32PointerInput struct {
	msg           uint32
	clientPt      point
	scale         float32
	mods          platform.Modifiers
	doubleClickMS uint32
	slopX, slopY  int32
	at            time.Time
}

type win32PointerBatch struct {
	events [3]platform.PointerEvent
	n      int
}

func (b *win32PointerBatch) add(ev platform.PointerEvent) {
	if b.n < len(b.events) {
		b.events[b.n] = ev
		b.n++
	}
}

func (s *win32PointerState) handleTouch(info *pointerTouchInfo, in win32PointerInput) win32PointerBatch {
	var out win32PointerBatch
	if info == nil {
		return out
	}
	pi := &info.pointerInfo
	x, y := logicalPoint(in.clientPt, in.scale)
	cw, ch := touchContactSize(info, in.scale)
	canceled := pi.pointerFlags&pointerFlagCanceled != 0

	switch in.msg {
	case wmPointerEnter:
		return out
	case wmPointerDown:
		return s.touchDown(pi, info, x, y, cw, ch, in, canceled)
	case wmPointerUpdate:
		return s.touchUpdate(pi, info, x, y, cw, ch, in, canceled)
	case wmPointerUp:
		return s.touchUp(pi.pointerID, x, y, cw, ch, in, canceled)
	case wmPointerLeave:
		return s.touchLeave(pi.pointerID, in)
	default:
		return out
	}
}

func (s *win32PointerState) touchDown(
	pi *pointerInfo, info *pointerTouchInfo,
	x, y, cw, ch float32, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	if idx := s.indexByOSID(pi.pointerID); idx >= 0 {
		old := s.removeAt(idx)
		s.touchClicks.reset()
		out.add(cancelEventForEntry(old, in.mods, in.at))
	}
	if canceled {
		return out
	}
	primary := !s.touchPrimaryActive
	if primary {
		s.touchPrimaryActive = true
	}
	clicks := 1
	if primary {
		clicks = s.touchClicks.press(
			platform.PointerButtonPrimary,
			pi.dwTime,
			pi.ptPixelLocation.x,
			pi.ptPixelLocation.y,
			in.doubleClickMS,
			in.slopX,
			in.slopY,
		)
	}
	entry := win32PointerEntry{
		osID:      pi.pointerID,
		pointerID: s.allocID(),
		typ:       platform.PointerTouch,
		primary:   primary,
		inContact: true,
		buttons:   platform.PointerButtonsPrimary,
		lastX:     x,
		lastY:     y,
	}
	entry.downClicks[0] = clicks
	s.entries = append(s.entries, entry)
	out.add(platform.PointerEvent{
		Phase:         platform.PointerDown,
		Type:          platform.PointerTouch,
		Primary:       primary,
		Button:        platform.PointerButtonPrimary,
		Buttons:       platform.PointerButtonsPrimary,
		PointerID:     entry.pointerID,
		X:             x,
		Y:             y,
		Clicks:        clicks,
		Mods:          in.mods,
		Pressure:      touchPressure(info, true),
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          in.at,
	})
	return out
}

func (s *win32PointerState) touchUpdate(
	pi *pointerInfo, info *pointerTouchInfo,
	x, y, cw, ch float32, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(pi.pointerID)
	if idx < 0 {
		return out
	}
	if canceled {
		entry := s.removeAt(idx)
		s.touchClicks.reset()
		out.add(cancelEventForEntry(entry, in.mods, in.at))
		out.add(leaveEventForEntry(entry, in.mods, in.at))
		return out
	}
	entry := &s.entries[idx]
	entry.lastX, entry.lastY = x, y
	out.add(platform.PointerEvent{
		Phase:         platform.PointerMove,
		Type:          platform.PointerTouch,
		Primary:       entry.primary,
		Button:        platform.PointerButtonNone,
		Buttons:       entry.buttons,
		PointerID:     entry.pointerID,
		X:             x,
		Y:             y,
		Mods:          in.mods,
		Pressure:      touchPressure(info, true),
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          in.at,
	})
	return out
}

func (s *win32PointerState) touchUp(
	osID uint32, x, y, cw, ch float32, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return out
	}
	entry := s.removeAt(idx)
	entry.lastX, entry.lastY = x, y
	if canceled {
		s.touchClicks.reset()
		out.add(cancelEventForEntry(entry, in.mods, in.at))
		out.add(leaveEventForEntry(entry, in.mods, in.at))
		return out
	}
	out.add(platform.PointerEvent{
		Phase:         platform.PointerUp,
		Type:          platform.PointerTouch,
		Primary:       entry.primary,
		Button:        platform.PointerButtonPrimary,
		Buttons:       platform.PointerButtonsNone,
		PointerID:     entry.pointerID,
		X:             x,
		Y:             y,
		Clicks:        entry.downClicks[0],
		Mods:          in.mods,
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          in.at,
	})
	out.add(leaveEventForEntry(entry, in.mods, in.at))
	return out
}

func (s *win32PointerState) touchLeave(osID uint32, in win32PointerInput) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return out
	}
	entry := s.removeAt(idx)
	s.touchClicks.reset()
	out.add(cancelEventForEntry(entry, in.mods, in.at))
	out.add(leaveEventForEntry(entry, in.mods, in.at))
	return out
}

func (s *win32PointerState) handlePen(info *pointerPenInfo, in win32PointerInput) win32PointerBatch {
	var out win32PointerBatch
	if info == nil {
		return out
	}
	pi := &info.pointerInfo
	x, y := logicalPoint(in.clientPt, in.scale)
	axes := extractPenAxes(info)
	canceled := pi.pointerFlags&pointerFlagCanceled != 0

	switch in.msg {
	case wmPointerEnter:
		return s.penEnter(pi, x, y, axes, in, canceled)
	case wmPointerDown:
		return s.penDown(pi, x, y, axes, in, canceled)
	case wmPointerUpdate:
		return s.penUpdate(pi, x, y, axes, in, canceled)
	case wmPointerUp:
		return s.penUp(pi, x, y, axes, in, canceled)
	case wmPointerLeave:
		return s.penLeave(pi.pointerID, in)
	default:
		return out
	}
}

func (s *win32PointerState) ensurePenHover(pi *pointerInfo, x, y float32) int {
	if idx := s.indexByOSID(pi.pointerID); idx >= 0 {
		s.entries[idx].lastX, s.entries[idx].lastY = x, y
		return idx
	}
	primary := pi.pointerFlags&pointerFlagPrimary != 0 || !s.hasActiveType(platform.PointerPen)
	s.entries = append(s.entries, win32PointerEntry{
		osID:      pi.pointerID,
		pointerID: s.allocID(),
		typ:       platform.PointerPen,
		primary:   primary,
		lastX:     x,
		lastY:     y,
	})
	return len(s.entries) - 1
}

func (s *win32PointerState) penEnter(
	pi *pointerInfo, x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	if canceled {
		return s.penLeave(pi.pointerID, in)
	}
	if pi.pointerFlags&pointerFlagInContact != 0 {
		return out
	}
	idx := s.ensurePenHover(pi, x, y)
	out.add(penMoveEvent(&s.entries[idx], x, y, axes, false, in))
	return out
}

func (s *win32PointerState) penDown(
	pi *pointerInfo, x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(pi.pointerID)
	if idx >= 0 && s.entries[idx].inContact {
		old := s.removeAt(idx)
		s.penClicks.reset()
		out.add(cancelEventForEntry(old, in.mods, in.at))
		idx = -1
	}
	if canceled {
		if idx >= 0 {
			old := s.removeAt(idx)
			out.add(leaveEventForEntry(old, in.mods, in.at))
		}
		return out
	}
	if idx < 0 {
		idx = s.ensurePenHover(pi, x, y)
	}
	newButtons := penButtonsFromFlags(pi.pointerFlags)
	if newButtons == 0 {
		newButtons = platform.PointerButtonsPrimary
	}
	btn := pickPenDownButton(pi.buttonChangeType, newButtons)
	entry := &s.entries[idx]
	entry.inContact = true
	entry.buttons = newButtons
	entry.lastX, entry.lastY = x, y
	clicks := s.recordPenPress(btn, pi, in)
	out.add(penButtonEvent(entry, platform.PointerDown, btn, newButtons, x, y, clicks, axes, true, in))
	return out
}

func (s *win32PointerState) penUpdate(
	pi *pointerInfo, x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(pi.pointerID)
	if canceled {
		return s.penLeave(pi.pointerID, in)
	}
	if idx < 0 {
		idx = s.ensurePenHover(pi, x, y)
	}
	entry := &s.entries[idx]
	prevButtons := entry.buttons
	newButtons := penButtonsFromFlags(pi.pointerFlags)
	inContact := pi.pointerFlags&pointerFlagInContact != 0 || newButtons != 0
	entry.inContact = inContact
	entry.buttons = newButtons
	entry.lastX, entry.lastY = x, y

	if prevButtons == newButtons {
		out.add(penMoveEvent(entry, x, y, axes, inContact, in))
		return out
	}
	s.emitPenButtonTransitions(&out, entry, prevButtons, newButtons, pi, x, y, axes, in)
	return out
}

func (s *win32PointerState) emitPenButtonTransitions(
	out *win32PointerBatch, entry *win32PointerEntry,
	prevButtons, newButtons platform.PointerButtons,
	pi *pointerInfo, x, y float32, axes penAxes, in win32PointerInput,
) {
	buttons := [2]platform.PointerButton{platform.PointerButtonPrimary, platform.PointerButtonSecondary}
	for _, b := range buttons {
		mask, _ := b.Mask()
		wasDown := prevButtons&mask != 0
		isDown := newButtons&mask != 0
		if wasDown == isDown {
			continue
		}
		if isDown {
			clicks := s.recordPenPress(b, pi, in)
			out.add(penButtonEvent(entry, platform.PointerDown, b, newButtons, x, y, clicks, axes, true, in))
			continue
		}
		idx, _ := b.Index()
		clicks := entry.downClicks[idx]
		entry.downClicks[idx] = 0
		out.add(penButtonEvent(entry, platform.PointerUp, b, newButtons, x, y, clicks, axes, newButtons != 0, in))
	}
}

func (s *win32PointerState) penUp(
	pi *pointerInfo, x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(pi.pointerID)
	if idx < 0 {
		return out
	}
	inRange := pi.pointerFlags&pointerFlagInRange != 0
	entry := s.entries[idx]
	entry.lastX, entry.lastY = x, y
	if canceled || !inRange {
		s.removeAt(idx)
	} else {
		s.entries[idx].inContact = false
		s.entries[idx].buttons = platform.PointerButtonsNone
		s.entries[idx].downClicks = [platform.PointerButtonCount]int{}
		s.entries[idx].lastX, s.entries[idx].lastY = x, y
	}
	if canceled {
		s.penClicks.reset()
		out.add(cancelEventForEntry(entry, in.mods, in.at))
		out.add(leaveEventForEntry(entry, in.mods, in.at))
		return out
	}
	s.emitPenUpButtons(&out, &entry, pi.buttonChangeType, x, y, axes, in)
	if !inRange {
		out.add(leaveEventForEntry(entry, in.mods, in.at))
	}
	return out
}

func (s *win32PointerState) emitPenUpButtons(
	out *win32PointerBatch, entry *win32PointerEntry,
	change int32, x, y float32, axes penAxes, in win32PointerInput,
) {
	first, second := platform.PointerButtonPrimary, platform.PointerButtonSecondary
	if change == pointerChangeSecondButtonUp {
		first, second = second, first
	}
	rem := entry.buttons
	if rem == 0 {
		rem = platform.PointerButtonsPrimary
	}
	for _, b := range [2]platform.PointerButton{first, second} {
		mask, _ := b.Mask()
		if rem&mask == 0 {
			continue
		}
		rem &^= mask
		btnIdx, _ := b.Index()
		out.add(penButtonEvent(entry, platform.PointerUp, b, rem, x, y, entry.downClicks[btnIdx], axes, false, in))
	}
}

func (s *win32PointerState) penLeave(osID uint32, in win32PointerInput) win32PointerBatch {
	var out win32PointerBatch
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return out
	}
	entry := s.removeAt(idx)
	if entry.inContact || entry.buttons != 0 {
		s.penClicks.reset()
		out.add(cancelEventForEntry(entry, in.mods, in.at))
	}
	out.add(leaveEventForEntry(entry, in.mods, in.at))
	return out
}

func (s *win32PointerState) recordPenPress(b platform.PointerButton, pi *pointerInfo, in win32PointerInput) int {
	return s.penClicks.press(b, pi.dwTime, pi.ptPixelLocation.x, pi.ptPixelLocation.y, in.doubleClickMS, in.slopX, in.slopY)
}

// cancelByOSID removes an active touch or pen entry after WM_POINTERCAPTURECHANGED
// (or a failed info query) and returns its cancellation or leave event.
func (s *win32PointerState) cancelByOSID(osID uint32, mods platform.Modifiers, at time.Time) (platform.PointerEvent, bool) {
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return platform.PointerEvent{}, false
	}
	entry := s.removeAt(idx)
	if entry.inContact || entry.buttons != 0 {
		if entry.typ == platform.PointerTouch {
			s.touchClicks.reset()
		} else {
			s.penClicks.reset()
		}
		return cancelEventForEntry(entry, mods, at), true
	}
	return leaveEventForEntry(entry, mods, at), true
}

// drainAll retires every active touch and pen entry before any user callback
// runs and appends their terminal PointerCancel (or PointerLeave for hovering
// pens) events to dst.
func (s *win32PointerState) drainAll(dst []platform.PointerEvent, mods platform.Modifiers, at time.Time) []platform.PointerEvent {
	if len(s.entries) == 0 {
		return dst
	}
	for i := range s.entries {
		entry := s.entries[i]
		if entry.inContact || entry.buttons != 0 {
			dst = append(dst, cancelEventForEntry(entry, mods, at))
		} else {
			dst = append(dst, leaveEventForEntry(entry, mods, at))
		}
	}
	clear(s.entries)
	s.entries = s.entries[:0]
	s.touchPrimaryActive = false
	s.touchClicks.reset()
	s.penClicks.reset()
	return dst
}

type penAxes struct {
	hasPressure bool
	pressure    float32
	tiltX       float32
	tiltY       float32
	twist       float32
	eraser      bool
}

func extractPenAxes(info *pointerPenInfo) penAxes {
	a := penAxes{
		eraser: info.penFlags&(penFlagEraser|penFlagInverted) != 0,
	}
	if info.penMask&penMaskPressure != 0 {
		a.hasPressure = true
		a.pressure = clampFloat32(float32(info.pressure)/maxPointerPressure, 0, 1)
	}
	if info.penMask&penMaskTiltX != 0 {
		a.tiltX = clampFloat32(float32(info.tiltX), -90, 90)
	}
	if info.penMask&penMaskTiltY != 0 {
		a.tiltY = clampFloat32(float32(info.tiltY), -90, 90)
	}
	if info.penMask&penMaskRotation != 0 {
		a.twist = float32(info.rotation % 360)
	}
	return a
}

func (a penAxes) pressureFor(active bool) float32 {
	if !active {
		return 0
	}
	if a.hasPressure {
		return a.pressure
	}
	return defaultContactPressure
}

func penButtonsFromFlags(flags uint32) platform.PointerButtons {
	var buttons platform.PointerButtons
	if flags&pointerFlagFirstButton != 0 {
		buttons |= platform.PointerButtonsPrimary
	}
	if flags&pointerFlagSecondButton != 0 {
		buttons |= platform.PointerButtonsSecondary
	}
	if flags&pointerFlagInContact != 0 && buttons == 0 {
		buttons = platform.PointerButtonsPrimary
	}
	return buttons
}

func pickPenDownButton(change int32, buttons platform.PointerButtons) platform.PointerButton {
	switch change {
	case pointerChangeSecondButtonDown:
		return platform.PointerButtonSecondary
	case pointerChangeFirstButtonDown:
		return platform.PointerButtonPrimary
	default:
		if buttons.Has(platform.PointerButtonSecondary) && !buttons.Has(platform.PointerButtonPrimary) {
			return platform.PointerButtonSecondary
		}
		return platform.PointerButtonPrimary
	}
}

func penMoveEvent(entry *win32PointerEntry, x, y float32, axes penAxes, inContact bool, in win32PointerInput) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:     platform.PointerMove,
		Type:      platform.PointerPen,
		Primary:   entry.primary,
		Button:    platform.PointerButtonNone,
		Buttons:   entry.buttons,
		Eraser:    axes.eraser,
		PointerID: entry.pointerID,
		X:         x,
		Y:         y,
		Mods:      in.mods,
		Pressure:  axes.pressureFor(inContact),
		TiltX:     axes.tiltX,
		TiltY:     axes.tiltY,
		Twist:     axes.twist,
		Time:      in.at,
	}
}

func penButtonEvent(
	entry *win32PointerEntry, phase platform.PointerPhase,
	btn platform.PointerButton, buttons platform.PointerButtons,
	x, y float32, clicks int, axes penAxes, pressureActive bool, in win32PointerInput,
) platform.PointerEvent {
	if idx, ok := btn.Index(); ok && phase == platform.PointerDown {
		entry.downClicks[idx] = clicks
	}
	return platform.PointerEvent{
		Phase:     phase,
		Type:      platform.PointerPen,
		Primary:   entry.primary,
		Button:    btn,
		Buttons:   buttons,
		Eraser:    axes.eraser,
		PointerID: entry.pointerID,
		X:         x,
		Y:         y,
		Clicks:    clicks,
		Mods:      in.mods,
		Pressure:  axes.pressureFor(pressureActive),
		TiltX:     axes.tiltX,
		TiltY:     axes.tiltY,
		Twist:     axes.twist,
		Time:      in.at,
	}
}

func touchPressure(info *pointerTouchInfo, active bool) float32 {
	if !active {
		return 0
	}
	if info.touchMask&touchMaskPressure != 0 {
		return clampFloat32(float32(info.pressure)/maxPointerPressure, 0, 1)
	}
	return defaultContactPressure
}

func touchContactSize(info *pointerTouchInfo, scale float32) (w, h float32) {
	if info.touchMask&touchMaskContactArea == 0 {
		return 0, 0
	}
	s := normalizeScale(scale)
	rw := max(0, info.rcContact.width())
	rh := max(0, info.rcContact.height())
	return float32(rw) / s, float32(rh) / s
}

func logicalPoint(pt point, scale float32) (x, y float32) {
	s := normalizeScale(scale)
	return float32(pt.x) / s, float32(pt.y) / s
}

func normalizeScale(scale float32) float32 {
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return 1
	}
	return scale
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func cancelEventForEntry(entry win32PointerEntry, mods platform.Modifiers, at time.Time) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:     platform.PointerCancel,
		Type:      entry.typ,
		Primary:   entry.primary,
		Button:    platform.PointerButtonNone,
		Buttons:   platform.PointerButtonsNone,
		PointerID: entry.pointerID,
		X:         entry.lastX,
		Y:         entry.lastY,
		Mods:      mods,
		Time:      at,
	}
}

func leaveEventForEntry(entry win32PointerEntry, mods platform.Modifiers, at time.Time) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:     platform.PointerLeave,
		Type:      entry.typ,
		Primary:   entry.primary,
		Button:    platform.PointerButtonNone,
		Buttons:   platform.PointerButtonsNone,
		PointerID: entry.pointerID,
		X:         entry.lastX,
		Y:         entry.lastY,
		Mods:      mods,
		Time:      at,
	}
}
