//go:build linux && !android && (amd64 || arm64)

package wayland

import (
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
	seat   *inputSeat
	window *window
	x, y   float32
	at     time.Time
	mods   platform.Modifiers
	valid  bool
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
		s.closeDataDevice()
		prevText := s.textWindow
		s.textWindow = nil
		s.resetTextInputForWindow(prevText, false, false)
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

func (i *input) windowLeftDrag(w *window) {
	if i == nil {
		return
	}
	for _, s := range i.seats {
		s.windowLeftDrag(w)
	}
}

func (i *input) windowLeftDragForClose(w *window) {
	if i == nil {
		return
	}
	for _, s := range i.seats {
		s.windowLeftDragForClose(w)
	}
}

func (i *input) windowClosed(w *window) {
	if w != nil {
		w.pressSeat, w.pressPointerID, w.pressSerial = 0, 0, 0
	}
	if i == nil {
		return
	}
	i.discardPendingMotionForWindow(w)
	delete(i.captionGrabs, w)
	for _, s := range i.seats {
		s.windowLeftDrag(w)
		s.directWindowClosed(w)
		if s.pointed == w {
			s.pointed = nil
			s.ignoredButtons = 0
			s.pressedButtons = 0
			s.clicks = 0
			s.downClicks = [platform.PointerButtonCount]int{}
			s.scroll = pointerScroll{}
		}
		if s.pinchWindow == w {
			s.endPinch()
		}
		if s.textWindow == w {
			s.textWindow = nil
			s.resetTextInputForWindow(w, true, false)
		}
		if s.focused == w {
			s.resetKeys()
			s.focused = nil
		}
	}
}

func (w *window) acceptsInput() bool {
	return w != nil && !w.closed && w.handler != nil
}

func (s *inputSeat) ffiTripped() bool {
	return s != nil && s.input != nil && s.input.p != nil && s.input.p.ffiTripped()
}

func (s *inputSeat) inputStopped() bool {
	return s.ffiTripped() || (s != nil && s.input != nil && s.input.p != nil && s.input.p.shuttingDown)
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
	if pm.window == w {
		i.discardPendingMotion()
		return
	}
	if pm.seat != nil && pm.seat.hasDirectContactOn(w) {
		pm.seat.xPos, pm.seat.yPos = pm.x, pm.y
		i.discardPendingMotion()
	}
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
	pressed := s.pressedButtons
	s.pressedButtons = 0
	if s.pinchWindow != nil && s.pinchWindow == w {
		if s.inputStopped() {
			s.pinchWindow, s.pinchScale = nil, 0
		} else {
			s.endPinch()
		}
	}
	s.pointed = nil
	s.appliedShape = 0
	s.ignoredButtons = 0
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
	w.pointerChrome(s.proxy, 0, e, platform.WindowRegionClient)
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
		cancel := e
		cancel.Phase = platform.PointerCancel
		cancel.Button = platform.PointerButtonNone
		cancel.Buttons = 0
		w.handler.Pointer(cancel)
		if !s.acceptsPointer(w) {
			return
		}
	}
	w.handler.Pointer(e)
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
		if w != s.pointed {
			s.pointerLeave()
			if s.inputStopped() {
				return
			}
		}
		if w != nil && w.closed {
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
		if len(a) < 4 || !s.flushPendingForPointedEvent() {
			return
		}
		if s.pointed != nil && s.pointed.closed {
			s.pointerLeave()
		}
		if s.pointed != nil {
			s.recordSerial(uint32(a[0]), s.pointed)
		}
		button, ok := waylandPointerButton(uint32(a[2]))
		if !ok {
			return
		}
		idx, okIdx := button.Index()
		if !okIdx {
			return
		}
		phase := platform.PointerUp
		clicks := max(s.downClicks[idx], 1)
		if uint32(a[3]) != 0 {
			phase = platform.PointerDown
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
	case 4: // axis
		if len(a) < 3 || !s.flushPendingForPointedEvent() {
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
		if len(a) < 1 || !s.flushPendingForPointedEvent() {
			return
		}
		s.scroll.finger = uint32(a[0]) == 1
	case 7: // axis_stop
		if len(a) < 2 || !s.flushPendingForPointedEvent() {
			return
		}
		if axis := uint32(a[1]); axis < 2 {
			s.scroll.noteTime(uint32(a[0]))
			s.scroll.stopped |= 1 << axis
		}
	case 8: // axis_discrete
		if len(a) < 2 || !s.flushPendingForPointedEvent() {
			return
		}
		if index := uint32(a[0]); index < 2 {
			axis := &s.scroll.axes[index]
			axis.discrete += int32(a[1])
			axis.hasDiscrete = true
		}
	case 9: // axis_value120
		if len(a) < 2 || !s.flushPendingForPointedEvent() {
			return
		}
		if index := uint32(a[0]); index < 2 {
			axis := &s.scroll.axes[index]
			axis.value120 += int32(a[1])
			axis.has120 = true
		}
	}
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
	if pm.valid && (pm.seat != s || pm.window != s.pointed || pm.mods != s.mods) {
		s.input.flushPendingMotion(true)
		if s.inputStopped() {
			return
		}
	}
	if !s.pointed.acceptsInput() {
		if pm.valid && pm.seat == s {
			s.input.discardPendingMotion()
		}
		s.xPos, s.yPos = fx, fy
		return
	}
	if pm.valid && pm.seat == s && pm.window == s.pointed && pm.mods == s.mods {
		pm.x, pm.y = fx, fy
		if pm.at.IsZero() && ts != 0 {
			pm.at = inputTime(ts)
		}
		return
	}
	*pm = pendingPointerMotion{
		seat:   s,
		window: s.pointed,
		x:      fx,
		y:      fy,
		at:     inputTime(ts),
		mods:   s.mods,
		valid:  true,
	}
}

func (s *inputSeat) dispatchMotion(x, y float32, at time.Time, mods platform.Modifiers, applyCursor bool) {
	w := s.pointed
	s.xPos, s.yPos = x, y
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
	if i.p != nil && (i.p.ffiTripped() || i.p.shuttingDown) {
		return
	}
	if pm.seat == nil || pm.window == nil || pm.window != pm.seat.pointed || !pm.seat.acceptsPointer(pm.window) {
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
		if e.Phase == platform.PointerDown && s.pressedButtons&bit == 0 {
			s.ignoredButtons |= bit
		} else if e.Phase == platform.PointerUp {
			s.ignoredButtons &^= bit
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
		s.pressedButtons &^= bit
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
		return
	}
	// The UI represents one active caption drag per window. Keep that drag
	// on its triggering seat until release, including the threshold motion.
	if e.Phase == platform.PointerUp && s.ignoredButtons&bit != 0 {
		s.ignoredButtons &^= bit
		return
	}
	if e.Phase == platform.PointerDown {
		// A compositor grab may have consumed the previous release.
		s.ignoredButtons &^= bit
	}
	if owner.seat != nil && (owner.seat != s || owner.pointerID != 0 || e.Phase == platform.PointerDown) {
		if e.Phase == platform.PointerDown {
			s.ignoredButtons |= bit
		}
		return
	}
	if e.Phase == platform.PointerDown {
		if !s.dispatchPointerDownChrome(w, serial, e, bit) {
			return
		}
	} else {
		if endsCaptionGrab {
			s.releaseCaptionGrab(w, 0)
		}
		w.pointerChrome(s.proxy, serial, e, platform.WindowRegionClient)
	}
	if s.pointed != w || !s.acceptsPointer(w) {
		return
	}
	s.applyMouseButtonState(e.Phase, bit)
	e.Buttons = s.pressedButtons
	w.handler.Pointer(e)
}

func (s *inputSeat) dispatchPointerDownChrome(w *window, serial uint32, e platform.PointerEvent, bit platform.PointerButtons) bool {
	region := platform.WindowRegionClient
	if e.Button == platform.PointerButtonPrimary && s.canClaimChromeOn(w, 0) {
		region = w.handler.WindowRegionAt(e.X, e.Y)
		if s.pointed != w || !s.acceptsPointer(w) {
			return false
		}
		if s.hasActiveDirectContact() || s.captionGrabs[w].seat != nil {
			s.ignoredButtons |= bit
			return false
		}
	}
	if !s.canClaimChromeOn(w, 0) {
		return true
	}
	if w.pointerChrome(s.proxy, serial, e, region) {
		s.ignoredButtons |= bit
		return false
	}
	if region == platform.WindowRegionMove {
		s.setCaptionGrab(w, 0)
	}
	return true
}

func (s *inputSeat) applyMouseButtonState(phase platform.PointerPhase, bit platform.PointerButtons) {
	switch phase {
	case platform.PointerDown:
		s.pressedButtons |= bit
	case platform.PointerUp:
		s.pressedButtons &^= bit
	case platform.PointerCancel:
		if bit == 0 {
			s.pressedButtons = 0
		} else {
			s.pressedButtons &^= bit
		}
	case platform.PointerMove, platform.PointerLeave:
	}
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
	e, end := s.scroll.finish()
	w := s.pointed
	if !s.acceptsPointer(w) || (e.DX == 0 && e.DY == 0 && !end) {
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
	if end && s.pointed == w && s.acceptsPointer(w) {
		e.DX, e.DY, e.Precise, e.Phase = 0, 0, true, platform.ScrollEnd
		w.handler.Scroll(e)
	}
}
