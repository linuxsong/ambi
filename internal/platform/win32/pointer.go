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

	// maxActivePointers bounds per-window concurrent touch and pen entries to
	// guard against stuck or malformed digitizer streams.
	maxActivePointers = 64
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
	leaving    bool
	buttons    platform.PointerButtons
	lastX      float32
	lastY      float32
	downClicks [platform.PointerButtonCount]int
}

func (e *win32PointerEntry) isContact() bool {
	return e.inContact || e.buttons != 0
}

// win32PointerState tracks active touch contacts and pen sessions for one
// window. All transitions mutate state purely and return value events so
// callers always finish state retirement before invoking reentrant handlers.
type win32PointerState struct {
	entries            []win32PointerEntry
	nextID             int
	touchPrimaryActive bool
	cancelMods         platform.Modifiers
	cancelModsValid    bool
	touchClicks        clickCounter
	penClicks          clickCounter
}

func (s *win32PointerState) hasActive(osID uint32) bool {
	return s.indexByOSID(osID) >= 0
}

func (s *win32PointerState) hasActiveContact(osID uint32) bool {
	idx := s.indexByOSID(osID)
	return idx >= 0 && s.entries[idx].isContact()
}

func (s *win32PointerState) hasCrossTypeConflict(osID uint32, expectedType platform.PointerType) bool {
	idx := s.indexByOSID(osID)
	return idx >= 0 && s.entries[idx].typ != expectedType
}

func (s *win32PointerState) hasPenHoverConflict(osID uint32) bool {
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return false
	}
	entry := &s.entries[idx]
	return entry.typ != platform.PointerPen || entry.leaving
}

func (s *win32PointerState) hasDownConflict(osID uint32, expectedType platform.PointerType) bool {
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return false
	}
	entry := &s.entries[idx]
	if entry.typ != expectedType || expectedType == platform.PointerTouch || entry.leaving {
		return true
	}
	return entry.isContact()
}

//nolint:unparam // Returns the matched index alongside ok for callers inspecting step continuity.
func (s *win32PointerState) penStepIndex(osID uint32, trackedID int, expectedButtons platform.PointerButtons) (int, bool) {
	idx := s.indexByOSIDAndType(osID, platform.PointerPen)
	if idx < 0 {
		return -1, false
	}
	entry := &s.entries[idx]
	if entry.leaving || entry.pointerID != trackedID || entry.buttons != expectedButtons {
		return -1, false
	}
	return idx, true
}

func (s *win32PointerState) indexByOSID(osID uint32) int {
	for i := range s.entries {
		if s.entries[i].osID == osID {
			return i
		}
	}
	return -1
}

func (s *win32PointerState) indexByOSIDAndType(osID uint32, typ platform.PointerType) int {
	for i := range s.entries {
		if s.entries[i].osID == osID && s.entries[i].typ == typ {
			return i
		}
	}
	return -1
}

func (s *win32PointerState) hasActiveType(typ platform.PointerType) bool {
	for i := range s.entries {
		if s.entries[i].typ == typ && !s.entries[i].leaving {
			return true
		}
	}
	return false
}

func (s *win32PointerState) penUpdateNeedsClickMetrics(osID, flags, penFlags uint32) bool {
	if flags&pointerFlagCanceled != 0 {
		return false
	}
	idx := s.indexByOSIDAndType(osID, platform.PointerPen)
	if idx < 0 || !s.entries[idx].isContact() {
		return false
	}
	newButtons := penButtonsFromFlags(flags, penFlags)
	return newButtons&^s.entries[idx].buttons != 0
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

func (s *win32PointerState) clearCancelMods() {
	s.cancelMods = 0
	s.cancelModsValid = false
}

func (s *win32PointerState) markHalfRetired(idx int) {
	entry := &s.entries[idx]
	entry.inContact = false
	entry.leaving = true
	entry.buttons = platform.PointerButtonsNone
	entry.downClicks = [platform.PointerButtonCount]int{}
	if entry.typ == platform.PointerTouch && !s.hasActiveTouchContact() {
		s.touchPrimaryActive = false
	}
}

func (s *win32PointerState) consumePendingLeave(pointerID int) bool {
	if pointerID == 0 {
		return false
	}
	for i := range s.entries {
		if s.entries[i].pointerID == pointerID {
			if !s.entries[i].leaving || s.entries[i].isContact() {
				return false
			}
			s.removeAt(i)
			return true
		}
	}
	return false
}

func (s *win32PointerState) removeAt(idx int) win32PointerEntry {
	entry := s.entries[idx]
	s.entries = slices.Delete(s.entries, idx, idx+1)
	if entry.typ == platform.PointerTouch && !s.hasActiveTouchContact() {
		s.touchPrimaryActive = false
	}
	if len(s.entries) == 0 {
		s.clearCancelMods()
	}
	return entry
}

func (s *win32PointerState) resetClicksFor(typ platform.PointerType) {
	if typ == platform.PointerTouch {
		s.touchClicks.reset()
	} else {
		s.penClicks.reset()
	}
}

// retireAt is the single retirement primitive for active entries: contacts
// mark the entry half-retired and return [PointerCancel, PointerLeave] with
// pendingLeaveID so reentrant teardown during PointerCancel delivers the
// trailing PointerLeave before Handler.Closed without duplicating it; hovering
// or already half-retired entries remove immediately and emit [PointerLeave].
func (s *win32PointerState) retireAt(idx int, mods platform.Modifiers, at time.Time) win32PointerBatch {
	var out win32PointerBatch
	entry := &s.entries[idx]
	if entry.isContact() {
		snapshot := *entry
		s.markHalfRetired(idx)
		s.resetClicksFor(snapshot.typ)
		out.add(cancelEventForEntry(snapshot, mods, at))
		out.add(leaveEventForEntry(snapshot, mods, at))
		out.pendingLeaveID = snapshot.pointerID
		return out
	}
	old := s.removeAt(idx)
	out.add(leaveEventForEntry(old, mods, at))
	return out
}

// retireConflictingPointer retires any existing entry sharing osID except a
// live (non-leaving) hovering pen session reused by a subsequent pen down or hover update.
func (s *win32PointerState) retireConflictingPointer(osID uint32, expectedType platform.PointerType, mods platform.Modifiers, at time.Time) win32PointerBatch {
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return win32PointerBatch{}
	}
	entry := &s.entries[idx]
	if entry.typ == expectedType && expectedType == platform.PointerPen && !entry.isContact() && !entry.leaving {
		return win32PointerBatch{}
	}
	return s.retireAt(idx, mods, at)
}

type win32PointerInput struct {
	msg           uint32
	clientPt      point
	scale         float32
	mods          platform.Modifiers
	msgTime       uint32
	doubleClickMS uint32
	slopX, slopY  int32
	at            time.Time
}

type win32PointerBatch struct {
	events         [2]platform.PointerEvent
	n              int
	pendingLeaveID int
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
	s.clearCancelMods()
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
	if canceled {
		if idx := s.indexByOSIDAndType(pi.pointerID, platform.PointerTouch); idx >= 0 {
			return s.retireAt(idx, in.mods, in.at)
		}
		return out
	}
	// Callers retire conflicting entries first via retireConflictingPointer so
	// terminal events run before a new contact starts.
	if s.hasDownConflict(pi.pointerID, platform.PointerTouch) || len(s.entries) >= maxActivePointers {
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
			clickEventTime(pi.dwTime, in.msgTime),
			in.clientPt.x,
			in.clientPt.y,
			in.doubleClickMS,
			in.slopX,
			in.slopY,
		)
	} else {
		s.touchClicks.reset()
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
	idx := s.indexByOSIDAndType(pi.pointerID, platform.PointerTouch)
	if idx < 0 {
		return out
	}
	if canceled {
		return s.retireAt(idx, in.mods, in.at)
	}
	entry := &s.entries[idx]
	if !entry.isContact() {
		return out
	}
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
	idx := s.indexByOSIDAndType(osID, platform.PointerTouch)
	if idx < 0 {
		return out
	}
	entry := &s.entries[idx]
	entry.lastX, entry.lastY = x, y
	if canceled {
		return s.retireAt(idx, in.mods, in.at)
	}
	if !entry.isContact() {
		old := s.removeAt(idx)
		out.add(leaveEventForEntry(old, in.mods, in.at))
		return out
	}
	snapshot := *entry
	s.markHalfRetired(idx)
	out.add(platform.PointerEvent{
		Phase:         platform.PointerUp,
		Type:          platform.PointerTouch,
		Primary:       snapshot.primary,
		Button:        platform.PointerButtonPrimary,
		Buttons:       platform.PointerButtonsNone,
		PointerID:     snapshot.pointerID,
		X:             x,
		Y:             y,
		Clicks:        snapshot.downClicks[0],
		Mods:          in.mods,
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          in.at,
	})
	out.add(leaveEventForEntry(snapshot, in.mods, in.at))
	out.pendingLeaveID = snapshot.pointerID
	return out
}

func (s *win32PointerState) touchLeave(osID uint32, in win32PointerInput) win32PointerBatch {
	idx := s.indexByOSIDAndType(osID, platform.PointerTouch)
	if idx < 0 {
		return win32PointerBatch{}
	}
	return s.retireAt(idx, in.mods, in.at)
}

type penStepResult struct {
	batch           win32PointerBatch
	trackedID       int
	expectedButtons platform.PointerButtons
	more            bool
}

func (s *win32PointerState) stepPen(info *pointerPenInfo, in win32PointerInput) penStepResult {
	if info == nil {
		return penStepResult{}
	}
	s.clearCancelMods()
	pi := &info.pointerInfo
	x, y := logicalPoint(in.clientPt, in.scale)
	axes := extractPenAxes(info)
	canceled := pi.pointerFlags&pointerFlagCanceled != 0

	switch in.msg {
	case wmPointerEnter:
		return penStepResult{batch: s.penEnter(pi, x, y, axes, in, canceled)}
	case wmPointerDown:
		return s.penDownStep(pi, info.penFlags, x, y, axes, in, canceled)
	case wmPointerUpdate:
		return s.penUpdateStep(pi, info.penFlags, x, y, axes, in, canceled)
	case wmPointerUp:
		return s.penUpStep(pi, x, y, axes, in, canceled)
	case wmPointerLeave:
		return penStepResult{batch: s.penLeave(pi.pointerID, in)}
	default:
		return penStepResult{}
	}
}

func (s *win32PointerState) ensurePenHover(pi *pointerInfo, x, y float32) int {
	if idx := s.indexByOSIDAndType(pi.pointerID, platform.PointerPen); idx >= 0 {
		if s.entries[idx].leaving {
			return -1
		}
		s.entries[idx].lastX, s.entries[idx].lastY = x, y
		return idx
	}
	if s.hasCrossTypeConflict(pi.pointerID, platform.PointerPen) || len(s.entries) >= maxActivePointers {
		return -1
	}
	primary := !s.hasActiveType(platform.PointerPen)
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
	if idx < 0 {
		return out
	}
	out.add(penMoveEvent(&s.entries[idx], x, y, axes, s.entries[idx].isContact(), in))
	return out
}

func (s *win32PointerState) penDownStep(
	pi *pointerInfo, penFlags uint32,
	x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) penStepResult {
	var res penStepResult
	idx := s.indexByOSIDAndType(pi.pointerID, platform.PointerPen)
	if canceled {
		if idx >= 0 {
			res.batch = s.retireAt(idx, in.mods, in.at)
		}
		return res
	}
	if idx < 0 {
		idx = s.ensurePenHover(pi, x, y)
		if idx < 0 {
			return res
		}
	} else if s.entries[idx].leaving {
		return res
	}
	entry := &s.entries[idx]
	target := penButtonsFromFlags(pi.pointerFlags, penFlags)
	if target == 0 {
		target = platform.PointerButtonsPrimary
	}
	pending := target &^ entry.buttons
	if pending == 0 {
		return res
	}
	btn := pickPenDownButton(pi.buttonChangeType, pending)
	mask, _ := btn.Mask()
	entry.inContact = true
	entry.buttons |= mask
	entry.lastX, entry.lastY = x, y
	clicks := s.recordPenPress(entry, btn, pi, in)
	res.batch.add(penButtonEvent(entry, platform.PointerDown, btn, entry.buttons, x, y, clicks, axes, true, in))
	res.trackedID = entry.pointerID
	res.expectedButtons = entry.buttons
	res.more = target&^entry.buttons != 0
	return res
}

func (s *win32PointerState) penUpdateStep(
	pi *pointerInfo, penFlags uint32,
	x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) penStepResult {
	var res penStepResult
	idx := s.indexByOSIDAndType(pi.pointerID, platform.PointerPen)
	if canceled {
		if idx >= 0 {
			res.batch = s.retireAt(idx, in.mods, in.at)
		}
		return res
	}
	if idx >= 0 && s.entries[idx].leaving {
		return res
	}
	newButtons := penButtonsFromFlags(pi.pointerFlags, penFlags)
	wantsContact := penWantsContact(pi.pointerFlags, penFlags)

	// Never synthesize PointerDown from a WM_POINTERUPDATE without a prior Down.
	if idx < 0 || !s.entries[idx].isContact() {
		if wantsContact {
			return res
		}
		if idx < 0 {
			idx = s.ensurePenHover(pi, x, y)
			if idx < 0 {
				return res
			}
		} else {
			s.entries[idx].lastX, s.entries[idx].lastY = x, y
		}
		res.batch.add(penMoveEvent(&s.entries[idx], x, y, axes, false, in))
		return res
	}

	entry := &s.entries[idx]
	entry.lastX, entry.lastY = x, y
	if entry.buttons == newButtons {
		res.batch.add(penMoveEvent(entry, x, y, axes, entry.buttons != 0, in))
		return res
	}

	// Process newly pressed buttons before releases so transitions such as
	// Primary -> Secondary keep implicit capture continuously held.
	if toPress := newButtons &^ entry.buttons; toPress != 0 {
		btn := pickPenDownButton(pi.buttonChangeType, toPress)
		mask, _ := btn.Mask()
		entry.buttons |= mask
		entry.inContact = entry.buttons != 0
		clicks := s.recordPenPress(entry, btn, pi, in)
		res.batch.add(penButtonEvent(entry, platform.PointerDown, btn, entry.buttons, x, y, clicks, axes, entry.buttons != 0, in))
	} else {
		toRelease := entry.buttons &^ newButtons
		btn := pickPenUpButton(pi.buttonChangeType, toRelease)
		mask, _ := btn.Mask()
		entry.buttons &^= mask
		entry.inContact = entry.buttons != 0
		btnIdx, _ := btn.Index()
		clicks := entry.downClicks[btnIdx]
		entry.downClicks[btnIdx] = 0
		res.batch.add(penButtonEvent(entry, platform.PointerUp, btn, entry.buttons, x, y, clicks, axes, entry.buttons != 0, in))
	}
	res.trackedID = entry.pointerID
	res.expectedButtons = entry.buttons
	res.more = entry.buttons != newButtons
	return res
}

func (s *win32PointerState) penUpStep(
	pi *pointerInfo, x, y float32, axes penAxes, in win32PointerInput, canceled bool,
) penStepResult {
	var res penStepResult
	idx := s.indexByOSIDAndType(pi.pointerID, platform.PointerPen)
	if idx < 0 {
		return res
	}
	if canceled {
		s.entries[idx].lastX, s.entries[idx].lastY = x, y
		res.batch = s.retireAt(idx, in.mods, in.at)
		return res
	}
	inRange := pi.pointerFlags&pointerFlagInRange != 0
	entry := &s.entries[idx]
	entry.lastX, entry.lastY = x, y
	if !entry.isContact() {
		if !inRange || entry.leaving {
			res.batch.add(leaveEventForEntry(s.removeAt(idx), in.mods, in.at))
		}
		return res
	}

	rem := entry.buttons
	if rem == 0 {
		rem = platform.PointerButtonsPrimary
	}
	btn := pickPenUpButton(pi.buttonChangeType, rem)
	mask, _ := btn.Mask()
	nextRem := rem &^ mask
	btnIdx, _ := btn.Index()
	clicks := entry.downClicks[btnIdx]
	entry.downClicks[btnIdx] = 0

	if nextRem != 0 {
		entry.buttons = nextRem
		entry.inContact = true
		res.batch.add(penButtonEvent(entry, platform.PointerUp, btn, nextRem, x, y, clicks, axes, false, in))
		res.trackedID = entry.pointerID
		res.expectedButtons = nextRem
		res.more = true
		return res
	}

	snapshot := *entry
	if !inRange {
		s.markHalfRetired(idx)
		res.batch.pendingLeaveID = snapshot.pointerID
	} else {
		entry.inContact = false
		entry.buttons = platform.PointerButtonsNone
		entry.downClicks = [platform.PointerButtonCount]int{}
	}
	res.batch.add(penButtonEvent(&snapshot, platform.PointerUp, btn, platform.PointerButtonsNone, x, y, clicks, axes, false, in))
	if !inRange {
		res.batch.add(leaveEventForEntry(snapshot, in.mods, in.at))
	}
	return res
}

func (s *win32PointerState) penLeave(osID uint32, in win32PointerInput) win32PointerBatch {
	idx := s.indexByOSIDAndType(osID, platform.PointerPen)
	if idx < 0 {
		return win32PointerBatch{}
	}
	return s.retireAt(idx, in.mods, in.at)
}

func (s *win32PointerState) recordPenPress(entry *win32PointerEntry, b platform.PointerButton, pi *pointerInfo, in win32PointerInput) int {
	if !entry.primary {
		s.penClicks.reset()
		return 1
	}
	return s.penClicks.press(b, clickEventTime(pi.dwTime, in.msgTime), in.clientPt.x, in.clientPt.y, in.doubleClickMS, in.slopX, in.slopY)
}

// cancelByOSID removes an active touch or pen entry after WM_POINTERCAPTURECHANGED,
// modal blocking, or a failed info query and returns its terminal events.
//
//nolint:unparam // Windows callers in pointer_windows.go pass postedTime() when available.
func (s *win32PointerState) cancelByOSID(osID uint32, mods platform.Modifiers, at time.Time) win32PointerBatch {
	idx := s.indexByOSID(osID)
	if idx < 0 {
		return win32PointerBatch{}
	}
	return s.retireAt(idx, mods, at)
}

func (s *win32PointerState) hasActiveTouchContact() bool {
	for i := range s.entries {
		if s.entries[i].typ == platform.PointerTouch && s.entries[i].isContact() {
			return true
		}
	}
	return false
}

// popNextTerminalEvent retires one terminal event from the oldest active
// touch/pen entry, mutating state before returning the event so reentrant or
// panicking callbacks never duplicate an already-emitted event and retries
// resume cleanly at the next pending terminal event. It freezes the modifier
// snapshot on the first pending terminal event and clears it once all entries
// have retired.
func (s *win32PointerState) popNextTerminalEvent(mods platform.Modifiers) (platform.PointerEvent, bool) {
	if len(s.entries) == 0 {
		s.cancelMods = 0
		s.cancelModsValid = false
		return platform.PointerEvent{}, false
	}
	if !s.cancelModsValid {
		s.cancelMods = mods
		s.cancelModsValid = true
	}
	frozenMods := s.cancelMods
	entry := &s.entries[0]
	if entry.isContact() {
		ev := cancelEventForEntry(*entry, frozenMods, time.Time{})
		s.markHalfRetired(0)
		s.resetClicksFor(entry.typ)
		return ev, true
	}
	old := s.removeAt(0)
	return leaveEventForEntry(old, frozenMods, time.Time{}), true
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

func penButtonsFromFlags(flags, penFlags uint32) platform.PointerButtons {
	var buttons platform.PointerButtons
	if flags&pointerFlagFirstButton != 0 {
		buttons |= platform.PointerButtonsPrimary
	}
	if flags&pointerFlagSecondButton != 0 || (flags&pointerFlagInContact != 0 && penFlags&penFlagBarrel != 0) {
		buttons |= platform.PointerButtonsSecondary
	}
	if flags&pointerFlagInContact != 0 && buttons == 0 {
		buttons = platform.PointerButtonsPrimary
	}
	return buttons
}

func penWantsContact(flags, penFlags uint32) bool {
	return flags&pointerFlagInContact != 0 || penButtonsFromFlags(flags, penFlags) != 0
}

func pickPenDownButton(change int32, buttons platform.PointerButtons) platform.PointerButton {
	if change == pointerChangeSecondButtonDown && buttons.Has(platform.PointerButtonSecondary) {
		return platform.PointerButtonSecondary
	}
	if change == pointerChangeFirstButtonDown && buttons.Has(platform.PointerButtonPrimary) {
		return platform.PointerButtonPrimary
	}
	if buttons.Has(platform.PointerButtonPrimary) {
		return platform.PointerButtonPrimary
	}
	return platform.PointerButtonSecondary
}

func pickPenUpButton(change int32, buttons platform.PointerButtons) platform.PointerButton {
	if change == pointerChangeSecondButtonUp && buttons.Has(platform.PointerButtonSecondary) {
		return platform.PointerButtonSecondary
	}
	if change == pointerChangeFirstButtonUp && buttons.Has(platform.PointerButtonPrimary) {
		return platform.PointerButtonPrimary
	}
	if buttons.Has(platform.PointerButtonPrimary) {
		return platform.PointerButtonPrimary
	}
	return platform.PointerButtonSecondary
}

func clickEventTime(dwTime, msgTime uint32) uint32 {
	if dwTime != 0 {
		return dwTime
	}
	return msgTime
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

func win32CallRecover(fn func()) (caught any) {
	if fn == nil {
		return nil
	}
	defer func() {
		caught = recover()
	}()
	fn()
	return nil
}

func win32MergePanic(first, next any) any {
	if first != nil {
		return first
	}
	return next
}
