//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// doubleClickLimitMs returns the active pointer/tablet multi-click interval in ms.
func (s *inputSeat) doubleClickLimitMs() uint32 {
	var d time.Duration
	if s != nil && s.input != nil && s.input.p != nil {
		d = s.input.p.DoubleClickInterval()
	}
	return uint32(platform.ClampDoubleClickInterval(d) / time.Millisecond)
}

// Each seat has its own focus, modifiers, pointer frame and key repeat.
type input struct {
	p             *Platform
	x             *xkbLibrary
	seats         map[uint32]*inputSeat
	captionGrabs  map[*window]captionGrabOwner
	inputOrder    uint64
	nextPointerID int
	dispatching   bool
	pendingMotion pendingPointerMotion
}

// pendingPointerMotion coalesces consecutive wl_pointer.motion events within a
// single main-queue dispatch batch.
type pendingPointerMotion struct {
	seat      *inputSeat
	window    *window
	windowGen uint64
	x, y      float32
	at        time.Time
	mods      platform.Modifiers
	valid     bool
}

type inputSeat struct {
	*input
	seatClipboard
	seatCursor
	seatTextInput
	seatPinch
	seatDirectInput
	serial                   inputSerial
	proxy, pointer, keyboard uintptr
	version                  uint32
	pointed, focused         *window
	retiringMouse            *retireMouseLeave
	trayLoss                 trayFocusLoss
	xPos, yPos               float32
	clicks                   int
	downClicks               [platform.PointerButtonCount]int
	ignoredButtons           platform.PointerButtons
	pressedButtons           platform.PointerButtons // downs delivered to the handler, excluding compositor grabs
	clickButton              platform.PointerButton
	clickTime                uint32
	clickX, clickY           float32
	scroll                   pointerScroll
	keymap, state, compose   uintptr
	mods                     platform.Modifiers
	repeatRate, repeatDelay  time.Duration
	repeatKey                uint32
	repeatEpoch              uint64
	timer                    *time.Timer
}

// inputSerial identifies an event in this connection. Local ordering also
// distinguishes a valid serial of zero after the compositor counter wraps.
type inputSerial struct {
	value  uint32
	order  uint64
	window *window
}

func (s *inputSeat) recordSerial(value uint32, w *window) {
	s.inputOrder++
	s.serial = inputSerial{value: value, order: s.inputOrder, window: w}
}

func newInput(p *Platform) (*input, error) {
	x, err := openXKB()
	if err != nil {
		return nil, err
	}
	return &input{p: p, x: x, seats: make(map[uint32]*inputSeat)}, nil
}

func (i *input) addSeat(name uint32, proxy uintptr, version uint32) {
	s := &inputSeat{input: i, proxy: proxy, version: version}
	// Older seats do not advertise repeat_info; use a desktop default.
	if version < 4 {
		s.repeatRate, s.repeatDelay = time.Second/25, 600*time.Millisecond
	}
	i.seats[name] = s
	s.bindDataDevice()
	s.bindTextInput()
	s.bindTablet()
	i.p.listen(proxy, func(op uint32, args []uintptr) {
		if op == 0 {
			s.capabilities(uint32(args[0]))
		}
	})
}

func (s *inputSeat) releaseDevice(proxy uintptr, opcode, since uint32) {
	if s.version >= since {
		s.p.release(proxy, opcode)
	} else {
		s.p.destroy(proxy)
	}
}

func (s *inputSeat) capabilities(caps uint32) {
	s.touchCapabilities(caps&4 != 0)
	if caps&1 != 0 && s.pointer == 0 {
		s.pointer = s.p.create(s.proxy, 0, "wl_pointer", 0)
		if s.pointer != 0 {
			s.p.listenPointer(s, s.pointer, s.pointerEvent)
			s.bindCursorShape()
			s.bindPinch()
		}
	} else if caps&1 == 0 && s.pointer != 0 {
		s.pointerLeave()
		s.resetMouseButtons()
		s.releaseCursor()
		s.p.release(s.pinchProxy, 0)
		s.pinchProxy = 0
		s.releaseDevice(s.pointer, 1, 3)
		s.pointer = 0
	}

	if caps&2 != 0 && s.keyboard == 0 {
		s.keyboard = s.p.create(s.proxy, 1, "wl_keyboard", 0)
		if s.keyboard != 0 {
			s.p.listen(s.keyboard, s.keyboardEvent)
		}
	} else if caps&2 == 0 && s.keyboard != 0 {
		s.focus(nil)
		s.clearKeymap()
		s.releaseDevice(s.keyboard, 0, 3)
		s.keyboard = 0
	}
}

func (i *input) removeSeat(name uint32) {
	if s := i.seats[name]; s != nil {
		s.capabilities(0)
		s.resetMouseButtons()
		s.closeDataDevice()
		prevText := s.textWindow
		s.textWindow = nil
		s.freezeUnboundWindow(prevText, true)
		s.p.release(s.textInputProxy, 0)
		s.textInputProxy = 0
		s.closeTablet()
		s.releaseDevice(s.proxy, 3, 5)
		delete(i.seats, name)
	}
}

func (i *input) close(skipNative bool) {
	if i == nil {
		return
	}
	if skipNative {
		// Stop local key-repeat timers and xkb state without sending Wayland proxy requests.
		i.discardPendingMotion()
		for _, s := range i.seats {
			s.clearKeymap()
		}
		clear(i.seats)
		clear(i.captionGrabs)
	} else {
		for name := range i.seats {
			i.removeSeat(name)
		}
	}
	i.x.close()
}

type windowRetireMode uint8

const (
	retireHide windowRetireMode = iota + 1
	retireClose
)

type retireMouseLeave struct {
	w             *window
	deferredLeave bool
	leaveEvent    platform.PointerEvent
}

type seatRetireSnapshot struct {
	seat            *inputSeat
	x, y            float32
	mods            platform.Modifiers
	hadDrag         bool
	drag            seatDragState
	hadPinch        bool
	mouseScroll     bool
	mousePressed    platform.PointerButtons
	mouseHooked     bool
	prevMouse       *retireMouseLeave
	mouseLeave      retireMouseLeave
	retiredTouch    []wlTouchContact
	tabletPlans     []tabletRetirePlan
	prevTextSession uint64
	deferDisable    bool
}

func (i *input) windowClosed(w *window) {
	i.retireWindow(w, retireClose)
}

func (i *input) retireWindow(w *window, mode windowRetireMode) {
	if w != nil {
		w.pressSeat, w.pressPointerID, w.pressSerial = 0, 0, 0
		w.textWindowRev++
	}
	if i == nil || w == nil {
		return
	}
	prev := w.retiringInput
	w.retiringInput = true
	defer func() { w.retiringInput = prev }()

	i.discardPendingMotionForWindow(w)
	delete(i.captionGrabs, w)

	keys := make([]uint32, 0, len(i.seats))
	for name := range i.seats {
		keys = append(keys, name)
	}
	slices.Sort(keys)

	snaps := make([]seatRetireSnapshot, 0, len(keys))
	for _, name := range keys {
		if s := i.seats[name]; s != nil {
			snaps = append(snaps, s.retirePhase1(w, mode))
		}
	}
	for idx := range snaps {
		sn := &snaps[idx]
		s := sn.seat
		if sn.prevTextSession == 0 || s.textInputProxy == 0 || s.p == nil || s.p.skipNativeCleanup() {
			continue
		}
		if sn.deferDisable {
			continue
		}
		s.p.send(s.textInputProxy, 2)
		s.commitTextInput("disable")
		if mode == retireHide {
			s.wirePhase = wireAwaitingDisableDone
			s.waitForDone = true
		}
	}
	if mode == retireHide {
		for idx := range snaps {
			if snaps[idx].mouseScroll || snaps[idx].mousePressed != 0 {
				s := snaps[idx].seat
				snaps[idx].mouseLeave.w = w
				snaps[idx].prevMouse = s.retiringMouse
				s.retiringMouse = &snaps[idx].mouseLeave
				snaps[idx].mouseHooked = true
			}
		}
		defer func() {
			for idx := range snaps {
				if snaps[idx].mouseHooked {
					snaps[idx].seat.retiringMouse = snaps[idx].prevMouse
					snaps[idx].mouseHooked = false
				}
			}
		}()
	}
	for idx := range snaps {
		retirePhase2(w, mode, &snaps[idx])
	}
	w.retiringInput = prev
	if !prev && w.acceptsVisibleInput() {
		w.applyCursorForSeats()
	}
}

func (s *inputSeat) retirePhase1(w *window, mode windowRetireMode) seatRetireSnapshot {
	snap := seatRetireSnapshot{seat: s, x: s.xPos, y: s.yPos, mods: s.mods}
	if s.drag.window == w {
		snap.hadDrag = true
		snap.drag = s.drag
		s.drag = seatDragState{}
	}
	if s.pinchWindow == w {
		snap.hadPinch = true
		s.pinchWindow, s.pinchScale = nil, 0
	}
	if s.pointed == w {
		snap.mouseScroll = s.scroll.active != 0
		s.scroll = pointerScroll{}
		snap.mousePressed = s.retireMouseHeld()
		s.clicks = 0
		s.downClicks = [platform.PointerButtonCount]int{}
		if mode == retireClose {
			s.pointed = nil
			s.appliedShape = 0
		}
	}
	if mode == retireHide {
		snap.retiredTouch = s.detachTouchContacts(func(c *wlTouchContact) bool { return c.window == w }, nil)
		s.clearTouchWindowRefs(w)
		snap.tabletPlans = s.detachTabletsForWindow(w)
		for _, t := range s.tabletTools {
			if t != nil {
				t.clearWindowRefs(w)
			}
		}
	} else {
		s.directWindowClosed(w)
	}
	if s.textWindow == w {
		snap.prevTextSession = s.session
		wasWaiting := s.waitForDone
		s.seatTargetRev++
		if mode == retireClose {
			s.clearAllLocalState()
			s.textWindow = nil
		} else {
			s.clearSessionLocalState()
			s.pendingWindow, s.pendingWinRev = nil, 0
			if snap.prevTextSession != 0 && wasWaiting {
				snap.deferDisable = true
				s.wirePhase = wireNeedDisable
				s.waitForDone = true
			}
		}
	}
	if s.focused == w {
		if mode == retireHide {
			s.stopRepeat()
		} else {
			s.resetKeys()
			s.focused = nil
		}
	}
	if mode == retireClose && s.serial.window == w {
		s.serial.window = nil
	}
	return snap
}

func retirePhase2(w *window, mode windowRetireMode, sn *seatRetireSnapshot) {
	s := sn.seat
	if sn.hadDrag {
		emit := (mode == retireClose && w.handler != nil && !s.ffiTripped()) ||
			(mode == retireHide && w.acceptsInput() && !s.inputStopped())
		if emit {
			if eh, ok := w.handler.(platform.ExternalDragHandler); ok {
				eh.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			}
		}
		s.releaseOffer(sn.drag.offer)
	}
	if mode != retireHide {
		return
	}
	if sn.hadPinch && s.acceptsPointer(w) {
		w.handler.Scroll(platform.ScrollEvent{
			X: sn.x, Y: sn.y, Mods: sn.mods, Phase: platform.ScrollEnd, Precise: true, Pinch: true,
		})
	}
	if sn.mouseScroll && s.acceptsPointer(w) {
		w.handler.Scroll(platform.ScrollEvent{
			X: sn.x, Y: sn.y, Mods: sn.mods, Phase: platform.ScrollEnd, Precise: true,
		})
	}
	if sn.mousePressed != 0 && s.acceptsPointer(w) {
		cancel := platform.PointerEvent{
			Phase:   platform.PointerCancel,
			Type:    platform.PointerMouse,
			Primary: true,
			X:       sn.x,
			Y:       sn.y,
			Button:  platform.PointerButtonNone,
			Buttons: 0,
			Mods:    sn.mods,
		}
		w.pointerChrome(s.proxy, 0, cancel, platform.WindowRegionClient)
		if s.acceptsPointer(w) {
			w.handler.Pointer(cancel)
		}
	}
	if sn.mouseHooked {
		s.retiringMouse = sn.prevMouse
		sn.mouseHooked = false
		if sn.mouseLeave.deferredLeave && s.acceptsPointer(w) {
			s.deliverPointerLeave(w, sn.mouseLeave.leaveEvent, 0)
		}
	}
	s.deliverTouchCancels(sn.retiredTouch)
	for _, plan := range sn.tabletPlans {
		s.deliverTabletRetire(plan)
	}
	if sn.prevTextSession != 0 && s.session == 0 && !s.inputStopped() && w != nil && !w.closed && w.handler != nil &&
		platform.ActiveIMESession(w.currentTextInput()) == sn.prevTextSession {
		w.handler.Preedit(platform.PreeditEvent{Session: sn.prevTextSession})
	}
}

func (w *window) acceptsInput() bool {
	return w != nil && !w.closed && w.handler != nil
}

func (s *inputSeat) ffiTripped() bool {
	return s != nil && s.input != nil && s.input.p != nil && s.input.p.ffiTripped()
}

func (s *inputSeat) inputStopped() bool {
	return s.ffiTripped() || (s != nil && s.input != nil && s.input.p != nil && s.input.p.isShuttingDown())
}

func (s *inputSeat) skipNativeCleanup() bool {
	return s != nil && s.input != nil && s.input.p.skipNativeCleanup()
}

func (s *inputSeat) acceptsPointer(w *window) bool {
	return w.acceptsInput() && !s.inputStopped()
}

func (p *Platform) hasOtherSeatPendingMotion(s *inputSeat) bool {
	return p.input != nil && p.input.pendingMotion.valid && p.input.pendingMotion.seat != s
}

func (i *input) discardPendingMotion() {
	if i != nil {
		i.pendingMotion = pendingPointerMotion{}
	}
}

func (i *input) discardPendingMotionForWindow(w *window) {
	if i == nil || w == nil || !i.pendingMotion.valid {
		return
	}
	pm := i.pendingMotion
	if pm.window == w || (pm.seat != nil && pm.seat.hasDirectContactOn(w)) {
		if pm.seat != nil {
			pm.seat.xPos, pm.seat.yPos = pm.x, pm.y
		}
		i.discardPendingMotion()
	}
}

func (s *inputSeat) suppressMouseButton(bit platform.PointerButtons) {
	if bit != 0 && s.pressedButtons&bit == 0 {
		s.ignoredButtons |= bit
	}
}

func (s *inputSeat) consumeSuppressedRelease(bit platform.PointerButtons) bool {
	if bit == 0 || s.ignoredButtons&bit == 0 {
		return false
	}
	s.ignoredButtons &^= bit
	return true
}

func (s *inputSeat) clearSuppressedDown(bit platform.PointerButtons) {
	s.ignoredButtons &^= bit
}

func (s *inputSeat) commitMouseDown(bit platform.PointerButtons) {
	s.ignoredButtons &^= bit
	s.pressedButtons |= bit
}

func (s *inputSeat) releaseMouseButton(phase platform.PointerPhase, bit platform.PointerButtons) {
	if phase == platform.PointerCancel && bit == 0 {
		s.pressedButtons = 0
		return
	}
	s.pressedButtons &^= bit
}

func (s *inputSeat) retireMouseHeld() platform.PointerButtons {
	pressed := s.pressedButtons
	s.ignoredButtons |= pressed
	s.pressedButtons = 0
	return pressed
}

func (s *inputSeat) resetMouseButtons() {
	s.pressedButtons = 0
	s.ignoredButtons = 0
}

func (s *inputSeat) captionGrabBlocksMouseDown(w *window) bool {
	return s != nil && s.input != nil && w != nil && s.captionGrabs[w].seat != nil
}

func (s *inputSeat) prepareScrollAxisEvent() bool {
	return s.flushPendingForPointedEvent() && s.acceptsVisiblePointer(s.pointed)
}

func (s *inputSeat) flushPendingForPointedEvent() bool {
	if s.inputStopped() {
		return false
	}
	if s.input == nil || !s.input.pendingMotion.valid {
		return true
	}
	hadPointed := s.pointed != nil
	s.input.flushPendingMotion(true)
	if s.inputStopped() {
		return false
	}
	if s.pointed != nil && s.pointed.closed {
		s.pointerLeave()
		if s.inputStopped() {
			return false
		}
	}
	return !hadPointed || s.pointed.acceptsInput()
}

func (s *inputSeat) pointerLeave() {
	if s.input != nil && s.input.pendingMotion.valid {
		s.input.flushPendingMotion(s.input.pendingMotion.seat != s)
	}
	w := s.pointed
	pressed := s.retireMouseHeld()
	if s.pinchWindow != nil && s.pinchWindow == w {
		if s.inputStopped() {
			s.pinchWindow, s.pinchScale = nil, 0
		} else {
			s.endPinch()
		}
	}
	s.pointed = nil
	s.appliedShape = 0
	s.clicks = 0
	s.downClicks = [platform.PointerButtonCount]int{}
	wasScrolling := s.scroll.active != 0
	s.scroll = pointerScroll{}
	if !s.acceptsPointer(w) {
		return
	}
	// Grabs suppress pointer events, but not the scroll stream from flushScroll.
	if wasScrolling {
		w.handler.Scroll(platform.ScrollEvent{X: s.xPos, Y: s.yPos, Mods: s.mods, Precise: true, Phase: platform.ScrollEnd})
	}
	hasDirect := s.hasActiveDirectContact()
	if !s.acceptsPointer(w) || (hasDirect && pressed == 0) {
		return
	}
	if hasDirect {
		s.releaseCaptionGrab(w, 0)
		cancel := platform.PointerEvent{
			Phase:   platform.PointerCancel,
			Type:    platform.PointerMouse,
			Primary: true,
			X:       s.xPos,
			Y:       s.yPos,
			Button:  platform.PointerButtonNone,
			Buttons: 0,
			Mods:    s.mods,
		}
		w.pointerChrome(s.proxy, 0, cancel, platform.WindowRegionClient)
		if s.acceptsPointer(w) {
			w.handler.Pointer(cancel)
		}
		return
	}
	e := platform.PointerEvent{
		Phase:   platform.PointerLeave,
		Type:    platform.PointerMouse,
		Primary: true,
		X:       s.xPos,
		Y:       s.yPos,
		Mods:    s.mods,
	}
	if s.retiringMouse != nil && s.retiringMouse.w == w {
		s.retiringMouse.deferredLeave = true
		s.retiringMouse.leaveEvent = e
		s.releaseCaptionGrab(w, 0)
		return
	}
	s.deliverPointerLeave(w, e, pressed)
}

func (s *inputSeat) deliverPointerLeave(w *window, leaveEv platform.PointerEvent, pressed platform.PointerButtons) {
	w.pointerChrome(s.proxy, 0, leaveEv, platform.WindowRegionClient)
	if !s.acceptsPointer(w) {
		return
	}
	if owner := s.captionGrabs[w]; owner.seat != nil && (owner.seat != s || owner.pointerID != 0) {
		return
	}
	s.releaseCaptionGrab(w, 0)
	// Capability loss and compositor grabs can both end a pointer
	// stream without a matching button release.
	if pressed != 0 {
		cancel := leaveEv
		cancel.Phase = platform.PointerCancel
		cancel.Button = platform.PointerButtonNone
		cancel.Buttons = 0
		w.handler.Pointer(cancel)
		if !s.acceptsPointer(w) {
			return
		}
	}
	w.handler.Pointer(leaveEv)
}

func (s *inputSeat) pointerEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // enter
		if len(a) < 4 {
			return
		}
		if s.input != nil && s.input.pendingMotion.valid {
			s.input.flushPendingMotion(s.input.pendingMotion.seat != s)
		}
		if s.inputStopped() {
			return
		}
		w := s.p.windows[a[1]]
		if w != nil && w.closed {
			w = nil
		}
		if w != nil && w.retiringInput {
			if w == s.pointed {
				return
			}
			w = nil
		}
		if w != s.pointed {
			s.pointerLeave()
			if s.inputStopped() {
				return
			}
		}
		if w != nil && w.closed {
			w = nil
		}
		if w != nil && w.retiringInput {
			if w == s.pointed {
				return
			}
			w = nil
		}
		s.pointed = w
		if w == nil {
			s.appliedShape = 0
			return
		}
		s.pointerSerial = uint32(a[0])
		s.appliedShape = 0
		s.dispatchMotion(inputFixed(a[2]), inputFixed(a[3]), time.Time{}, s.mods, true) // enter carries no time
	case 1: // leave
		if len(a) < 2 {
			return
		}
		if s.pointed != nil && s.p.windows[a[1]] == s.pointed {
			s.pointerLeave()
		}
	case 2: // motion
		if len(a) < 3 {
			return
		}
		s.motion(uint32(a[0]), a[1], a[2])
	case 3: // button
		if len(a) < 4 {
			return
		}
		if s.input != nil && s.input.pendingMotion.valid {
			s.input.flushPendingMotion(true)
		}
		if s.pointed != nil && s.pointed.closed {
			s.pointerLeave()
		}
		if s.inputStopped() {
			return
		}
		button, ok := waylandPointerButton(uint32(a[2]))
		if !ok {
			return
		}
		bit, okMask := button.Mask()
		idx, okIdx := button.Index()
		if !okMask || !okIdx {
			return
		}
		phase := platform.PointerUp
		if uint32(a[3]) != 0 {
			phase = platform.PointerDown
		}
		if phase == platform.PointerUp && s.consumeSuppressedRelease(bit) {
			return
		}
		if phase == platform.PointerDown && !s.acceptPressOrSuppress(bit) {
			return
		}
		if phase == platform.PointerUp && s.dropOrphanMouseRelease(bit) {
			return
		}
		s.recordMouseButtonAndDispatch(a, button, idx, phase)
	case 4: // axis
		if len(a) < 3 || !s.prepareScrollAxisEvent() {
			return
		}
		if axis := uint32(a[1]); axis < 2 {
			s.scroll.noteTime(uint32(a[0]))
			s.scroll.axes[axis].distance += inputFixed(a[2])
			if s.version < 5 {
				s.flushScroll()
			}
		}
	case 5: // frame
		if s.inputStopped() {
			return
		}
		if s.input != nil && s.input.pendingMotion.valid && (s.input.pendingMotion.seat != s || s.scroll.hasFrameState()) {
			s.input.flushPendingMotion(true)
			if s.inputStopped() {
				return
			}
		}
		if s.scroll.hasFrameState() {
			s.flushScroll()
		}
	case 6: // axis_source
		if len(a) < 1 || !s.prepareScrollAxisEvent() {
			return
		}
		s.scroll.finger = uint32(a[0]) == 1
	case 7: // axis_stop
		if len(a) < 2 || !s.prepareScrollAxisEvent() {
			return
		}
		if axis := uint32(a[1]); axis < 2 {
			s.scroll.noteTime(uint32(a[0]))
			s.scroll.stopped |= 1 << axis
		}
	case 8: // axis_discrete
		if len(a) < 2 || !s.prepareScrollAxisEvent() {
			return
		}
		if index := uint32(a[0]); index < 2 {
			axis := &s.scroll.axes[index]
			axis.discrete += int32(a[1])
			axis.hasDiscrete = true
		}
	case 9: // axis_value120
		if len(a) < 2 || !s.prepareScrollAxisEvent() {
			return
		}
		if index := uint32(a[0]); index < 2 {
			axis := &s.scroll.axes[index]
			axis.value120 += int32(a[1])
			axis.has120 = true
		}
	}
}

func (s *inputSeat) acceptPressOrSuppress(bit platform.PointerButtons) bool {
	if !s.acceptsVisiblePointer(s.pointed) || s.hasActiveDirectContact() || s.captionGrabBlocksMouseDown(s.pointed) {
		if s.pressedButtons&bit == 0 {
			s.suppressMouseButton(bit)
		}
		return false
	}
	s.clearSuppressedDown(bit)
	return true
}

func (s *inputSeat) dropOrphanMouseRelease(bit platform.PointerButtons) bool {
	if s.pointed == nil {
		return true
	}
	if !s.acceptsVisiblePointer(s.pointed) && s.pressedButtons&bit == 0 {
		return true
	}
	return s.hasActiveDirectContact() && s.pressedButtons&bit == 0
}

func (s *inputSeat) recordMouseButtonAndDispatch(a []uintptr, button platform.PointerButton, idx int, phase platform.PointerPhase) {
	if s.pointed != nil {
		s.recordSerial(uint32(a[0]), s.pointed)
	}
	clicks := max(s.downClicks[idx], 1)
	if phase == platform.PointerDown {
		dx, dy := s.xPos-s.clickX, s.yPos-s.clickY
		if s.clicks != 0 && button == s.clickButton && uint32(a[1])-s.clickTime <= s.doubleClickLimitMs() && dx >= -4 && dx <= 4 && dy >= -4 && dy <= 4 {
			s.clicks++
		} else {
			s.clicks = 1
		}
		s.clickButton, s.clickTime, s.clickX, s.clickY = button, uint32(a[1]), s.xPos, s.yPos
		s.downClicks[idx] = s.clicks
		clicks = s.clicks
	}
	s.dispatchPointer(uint32(a[0]), platform.PointerEvent{Phase: phase, Button: button, Clicks: clicks, Mods: s.mods, Time: inputTime(uint32(a[1]))})
}

func waylandPointerButton(code uint32) (platform.PointerButton, bool) {
	switch code {
	case 0x110: // BTN_LEFT
		return platform.PointerButtonPrimary, true
	case 0x111: // BTN_RIGHT
		return platform.PointerButtonSecondary, true
	case 0x112: // BTN_MIDDLE
		return platform.PointerButtonMiddle, true
	case 0x113: // BTN_SIDE
		return platform.PointerButtonBack, true
	case 0x114: // BTN_EXTRA
		return platform.PointerButtonForward, true
	}
	return platform.PointerButtonNone, false
}

func inputFixed(v uintptr) float32 { return float32(int32(v)) / 256 }

func (s *inputSeat) shouldCoalesceMotion() bool {
	return s != nil && s.input != nil && s.input.dispatching
}

func (s *inputSeat) motion(ts uint32, x, y uintptr) {
	if s.inputStopped() {
		return
	}
	fx, fy := inputFixed(x), inputFixed(y)
	if !s.shouldCoalesceMotion() {
		if s.input != nil && s.input.pendingMotion.valid {
			s.input.flushPendingMotion(true)
			if s.inputStopped() {
				return
			}
		}
		s.dispatchMotion(fx, fy, inputTime(ts), s.mods, true)
		return
	}
	pm := &s.input.pendingMotion
	if pm.valid && (pm.seat != s || pm.window == nil || s.pointed == nil || pm.window != s.pointed || pm.windowGen != s.pointed.inputGen || pm.mods != s.mods) {
		s.input.flushPendingMotion(true)
		if s.inputStopped() {
			return
		}
	}
	if !s.acceptsVisiblePointer(s.pointed) {
		if pm.valid && pm.seat == s {
			s.input.discardPendingMotion()
		}
		s.xPos, s.yPos = fx, fy
		return
	}
	if pm.valid && pm.seat == s && pm.window == s.pointed && pm.windowGen == s.pointed.inputGen && pm.mods == s.mods {
		pm.x, pm.y = fx, fy
		if pm.at.IsZero() && ts != 0 {
			pm.at = inputTime(ts)
		}
		return
	}
	*pm = pendingPointerMotion{
		seat:      s,
		window:    s.pointed,
		windowGen: s.pointed.inputGen,
		x:         fx,
		y:         fy,
		at:        inputTime(ts),
		mods:      s.mods,
		valid:     true,
	}
}

func (s *inputSeat) dispatchMotion(x, y float32, at time.Time, mods platform.Modifiers, applyCursor bool) {
	w := s.pointed
	s.xPos, s.yPos = x, y
	if !s.acceptsVisiblePointer(w) {
		return
	}
	s.dispatchPointer(0, platform.PointerEvent{Phase: platform.PointerMove, Time: at, Mods: mods})
	if applyCursor && s.pointed == w && !s.inputStopped() && !s.skipNativeCleanup() {
		s.applyCursor()
	}
}

func (i *input) flushPendingMotion(applyCursor bool) {
	if i == nil || !i.pendingMotion.valid {
		return
	}
	pm := i.pendingMotion
	i.pendingMotion = pendingPointerMotion{}
	if i.p != nil && (i.p.ffiTripped() || i.p.isShuttingDown()) {
		return
	}
	if pm.seat == nil || pm.window == nil || pm.window != pm.seat.pointed ||
		pm.window.inputGen != pm.windowGen || !pm.seat.acceptsVisiblePointer(pm.window) {
		return
	}
	pm.seat.dispatchMotion(pm.x, pm.y, pm.at, pm.mods, applyCursor)
}

func (s *inputSeat) dispatchPointer(serial uint32, e platform.PointerEvent) {
	w := s.pointed
	if !s.acceptsPointer(w) {
		return
	}
	bit, _ := e.Button.Mask()
	releaseOrCancelHeld := (e.Phase == platform.PointerUp || e.Phase == platform.PointerCancel) && bit != 0 && s.pressedButtons&bit != 0
	hasDirect := s.hasActiveDirectContact()
	if hasDirect && !releaseOrCancelHeld {
		switch e.Phase {
		case platform.PointerDown:
			s.suppressMouseButton(bit)
		case platform.PointerUp:
			s.consumeSuppressedRelease(bit)
		case platform.PointerMove, platform.PointerLeave, platform.PointerCancel:
		}
		return
	}
	e.Type, e.Primary = platform.PointerMouse, true
	e.X, e.Y = s.xPos, s.yPos
	if e.Phase == platform.PointerMove {
		e.Button = platform.PointerButtonNone
	}
	w.resumeInput()
	if s.pointed != w || !s.acceptsPointer(w) {
		return
	}
	owner := s.captionGrabs[w]
	endsCaptionGrab := (e.Phase == platform.PointerUp && e.Button == platform.PointerButtonPrimary) ||
		(e.Phase == platform.PointerCancel && (e.Button == platform.PointerButtonPrimary || e.Button == platform.PointerButtonNone))
	if releaseOrCancelHeld && hasDirect {
		s.finishMouseRelease(w, serial, e, bit, endsCaptionGrab)
		return
	}
	// The UI represents one active caption drag per window. Keep that drag
	// on its triggering seat until release, including the threshold motion.
	if e.Phase == platform.PointerUp && s.consumeSuppressedRelease(bit) {
		return
	}
	if e.Phase == platform.PointerDown {
		// A compositor grab may have consumed the previous release.
		s.clearSuppressedDown(bit)
	}
	if owner.seat != nil && (owner.seat != s || owner.pointerID != 0 || e.Phase == platform.PointerDown) {
		if e.Phase == platform.PointerDown {
			s.suppressMouseButton(bit)
		}
		return
	}
	if e.Phase == platform.PointerDown {
		if !s.dispatchPointerDownChrome(w, serial, e, bit) {
			return
		}
		if s.pointed != w || !s.acceptsPointer(w) {
			return
		}
		s.commitMouseDown(bit)
		e.Buttons = s.pressedButtons
		w.handler.Pointer(e)
		return
	}
	if e.Phase == platform.PointerUp || e.Phase == platform.PointerCancel {
		s.finishMouseRelease(w, serial, e, bit, endsCaptionGrab)
		return
	}
	e.Buttons = s.pressedButtons
	w.handler.Pointer(e)
}

func (s *inputSeat) finishMouseRelease(w *window, serial uint32, e platform.PointerEvent, bit platform.PointerButtons, endsCaptionGrab bool) {
	s.releaseMouseButton(e.Phase, bit)
	e.Buttons = s.pressedButtons
	if endsCaptionGrab {
		s.releaseCaptionGrab(w, 0)
	}
	if endsCaptionGrab || s.pressedButtons == 0 {
		w.pointerChrome(s.proxy, serial, e, platform.WindowRegionClient)
		if s.pointed != w || !s.acceptsPointer(w) {
			return
		}
	}
	w.handler.Pointer(e)
}

func (s *inputSeat) dispatchPointerDownChrome(w *window, serial uint32, e platform.PointerEvent, bit platform.PointerButtons) bool {
	region := platform.WindowRegionClient
	if e.Button == platform.PointerButtonPrimary && s.canClaimChromeOn(w, 0) {
		ptrBefore := s.pointer
		gen := w.inputGen
		region = w.handler.WindowRegionAt(e.X, e.Y)
		if s.inputStopped() || (ptrBefore != 0 && s.pointer != ptrBefore) {
			return false
		}
		if s.pointed != w || !s.acceptsVisiblePointer(w) || w.inputGen != gen || s.hasActiveDirectContact() || s.captionGrabs[w].seat != nil {
			s.suppressMouseButton(bit)
			return false
		}
	}
	if !s.canClaimChromeOn(w, 0) {
		return true
	}
	if w.pointerChrome(s.proxy, serial, e, region) {
		s.suppressMouseButton(bit)
		return false
	}
	if region == platform.WindowRegionMove {
		s.setCaptionGrab(w, 0)
	}
	return true
}

type scrollAxis struct {
	distance            float32
	value120, discrete  int32
	has120, hasDiscrete bool
}

func (a scrollAxis) delta(finger bool) float32 {
	if !finger {
		if a.has120 {
			return float32(a.value120) / 120 * 40
		}
		if a.hasDiscrete {
			return float32(a.discrete) * 40
		}
	}
	return a.distance
}

// active spans wl_pointer.frame boundaries; all other fields describe one frame.
type pointerScroll struct {
	axes            [2]scrollAxis // vertical, horizontal
	time            uint32        // first axis or axis_stop timestamp; 0 if none
	finger          bool
	stopped, active uint8
}

func (s *pointerScroll) hasFrameState() bool {
	return *s != pointerScroll{active: s.active}
}

func (s *pointerScroll) noteTime(ms uint32) {
	if s.time == 0 {
		s.time = ms
	}
}

func (s *pointerScroll) finish() (delta platform.ScrollEvent, end bool) {
	delta.Precise = s.finger
	delta.DY, delta.DX = s.axes[0].delta(s.finger), s.axes[1].delta(s.finger)
	delta.Time = inputTime(s.time)
	active := s.active
	if s.finger && (delta.DX != 0 || delta.DY != 0) {
		delta.Phase = platform.ScrollUpdate
		if active == 0 {
			delta.Phase = platform.ScrollBegin
		}
		if delta.DY != 0 {
			active |= 1
		}
		if delta.DX != 0 {
			active |= 2
		}
	}
	end = active != 0 && active&^s.stopped == 0
	*s = pointerScroll{active: active &^ s.stopped}
	return delta, end
}

func (s *inputSeat) flushScroll() {
	w := s.pointed
	if !s.acceptsVisiblePointer(w) {
		s.scroll = pointerScroll{}
		return
	}
	e, end := s.scroll.finish()
	if e.DX == 0 && e.DY == 0 && !end {
		return
	}
	w.resumeInput()
	if w != s.pointed || !s.acceptsPointer(w) {
		return
	}
	e.X, e.Y, e.Mods = s.xPos, s.yPos, s.mods
	if e.DX != 0 || e.DY != 0 {
		w.handler.Scroll(e)
	}
	if end && s.pointed == w && s.acceptsPointer(w) && s.scroll.active == 0 {
		e.DX, e.DY, e.Precise, e.Phase = 0, 0, true, platform.ScrollEnd
		w.handler.Scroll(e)
	}
}
