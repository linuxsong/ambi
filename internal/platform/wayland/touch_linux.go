//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	maxActiveTouchContacts = 64
	maxPendingTouchOps     = 128
	inlineTouchFrameCap    = 8
	inlineTouchCancelCap   = 8
	maxQueuedTouchFrames   = 8
	defaultContactPressure = float32(0.5)
)

type wlTouchContact struct {
	id          int32
	pointerID   int
	window      *window
	primary     bool
	x, y        float32
	major       float32
	minor       float32
	orientation float32
	clicks      int
	chromeOnly  bool
}

type pendingTouchOp struct {
	id             int32
	hasDown        bool
	downSerial     uint32
	downTime       uint32
	downWindow     *window
	downGen        uint64
	downX, downY   float32
	hasMotion      bool
	motionTime     uint32
	motionX        float32
	motionY        float32
	hasShape       bool
	major, minor   float32
	hasOrientation bool
	orientation    float32
	hasUp          bool
	upSerial       uint32
	upTime         uint32
}

type wlTouchState struct {
	contacts        []wlTouchContact
	pending         []pendingTouchOp
	readyFrames     [][]pendingTouchOp
	flushing        bool
	readyOverflowed bool
	cancelGen       uint64
	lastWindow      *window
	lastX           float32
	lastY           float32
	lastPress       uint32
	clicks          int
}

func (st *wlTouchState) hasContactOn(w *window) bool {
	for i := range st.contacts {
		if st.contacts[i].window == w {
			return true
		}
	}
	return false
}

func (s *inputSeat) touchCapabilities(enabled bool) {
	if enabled && s.touchProxy == 0 {
		s.touchProxy = s.p.create(s.proxy, 2, "wl_touch", 0)
		if s.touchProxy != 0 {
			s.p.listen(s.touchProxy, s.touchEvent)
		}
		return
	}
	if !enabled && s.touchProxy != 0 {
		s.touch.cancelGen++
		s.clearTouchPending()
		s.clearTouchReadyFrames()
		var stack [inlineTouchCancelCap]wlTouchContact
		retired := s.detachTouchContacts(func(*wlTouchContact) bool { return true }, stack[:0])
		proxy := s.touchProxy
		s.touchProxy = 0
		if s.skipNativeCleanup() {
			s.p.forget(proxy)
		} else {
			s.releaseDevice(proxy, 0, 3)
		}
		s.deliverTouchCancels(retired)
	}
}

func (s *inputSeat) clearTouchPending() {
	clear(s.touch.pending)
	s.touch.pending = s.touch.pending[:0]
}

func (s *inputSeat) clearTouchReadyFrames() {
	clear(s.touch.readyFrames)
	s.touch.readyFrames = s.touch.readyFrames[:0]
}

func (s *inputSeat) touchEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // down
		if len(a) >= 6 {
			s.queueTouchDown(a)
		}
	case 1: // up
		if len(a) >= 3 {
			s.queueTouchUp(a)
		}
	case 2: // motion
		if len(a) >= 4 {
			s.queueTouchMotion(a)
		}
	case 3: // frame
		s.flushTouchFrame()
	case 4: // cancel
		s.cancelTouch()
	case 5: // shape
		if len(a) >= 3 {
			s.queueTouchShape(a)
		}
	case 6: // orientation
		if len(a) >= 2 {
			s.queueTouchOrientation(a)
		}
	}
}

func (s *inputSeat) queueTouchDown(a []uintptr) {
	if len(s.touch.pending) >= maxPendingTouchOps {
		return
	}
	op := pendingTouchOp{
		id:         int32(a[3]),
		hasDown:    true,
		downSerial: uint32(a[0]),
		downTime:   uint32(a[1]),
		downX:      inputFixed(a[4]),
		downY:      inputFixed(a[5]),
	}
	if w := s.p.windows[a[2]]; s.acceptsVisiblePointer(w) {
		op.downWindow = w
		op.downGen = w.inputGen
	}
	s.touch.pending = append(s.touch.pending, op)
}

func (s *inputSeat) pendingTouchTarget(id int32, allowActiveOverflow bool) *pendingTouchOp {
	for i := len(s.touch.pending) - 1; i >= 0; i-- {
		op := &s.touch.pending[i]
		if op.id != id {
			continue
		}
		if !op.hasUp {
			return op
		}
		if allowActiveOverflow {
			return nil
		}
	}
	if len(s.touch.pending) >= maxPendingTouchOps {
		if !allowActiveOverflow || s.touchIndexByID(id) < 0 {
			return nil
		}
	}
	s.touch.pending = append(s.touch.pending, pendingTouchOp{id: id})
	return &s.touch.pending[len(s.touch.pending)-1]
}

func (s *inputSeat) queueTouchUp(a []uintptr) {
	if op := s.pendingTouchTarget(int32(a[2]), true); op != nil {
		op.hasUp = true
		op.upSerial = uint32(a[0])
		op.upTime = uint32(a[1])
	}
}

func (s *inputSeat) queueTouchMotion(a []uintptr) {
	if op := s.pendingTouchTarget(int32(a[1]), false); op != nil {
		op.hasMotion = true
		op.motionTime = uint32(a[0])
		op.motionX = inputFixed(a[2])
		op.motionY = inputFixed(a[3])
	}
}

func (s *inputSeat) queueTouchShape(a []uintptr) {
	if op := s.pendingTouchTarget(int32(a[0]), false); op != nil {
		op.hasShape = true
		op.major = inputFixed(a[1])
		op.minor = inputFixed(a[2])
	}
}

func (s *inputSeat) queueTouchOrientation(a []uintptr) {
	if op := s.pendingTouchTarget(int32(a[0]), false); op != nil {
		op.hasOrientation = true
		op.orientation = inputFixed(a[1])
	}
}

func (s *inputSeat) touchIndexByID(id int32) int {
	for i := range s.touch.contacts {
		if s.touch.contacts[i].id == id {
			return i
		}
	}
	return -1
}

func (s *inputSeat) touchIndexByPointerID(pointerID int) int {
	for i := range s.touch.contacts {
		if s.touch.contacts[i].pointerID == pointerID {
			return i
		}
	}
	return -1
}

func (s *inputSeat) touchTargetIndex(op *pendingTouchOp, pointerID int, hasDown bool) int {
	if hasDown {
		return s.touchIndexByPointerID(pointerID)
	}
	return s.touchIndexByID(op.id)
}

func (s *inputSeat) removeTouchContactAt(idx int) {
	last := len(s.touch.contacts) - 1
	copy(s.touch.contacts[idx:], s.touch.contacts[idx+1:])
	s.touch.contacts[last] = wlTouchContact{}
	s.touch.contacts = s.touch.contacts[:last]
}

func (s *inputSeat) touchFrameStale(frameCancelGen uint64) bool {
	return s.inputStopped() || s.touch.cancelGen != frameCancelGen || s.touch.readyOverflowed
}

func (s *inputSeat) touchDownStillValid(op *pendingTouchOp, frameCancelGen uint64) bool {
	w := op.downWindow
	return w != nil && s.touch.cancelGen == frameCancelGen && w.inputGen == op.downGen &&
		s.directCanStartOn(w) && s.touchIndexByID(op.id) < 0
}

func (s *inputSeat) advanceTouchClicks(w *window, primary bool, x, y float32, ms uint32) int {
	if !primary {
		s.touch.clicks = 0
		return 1
	}
	dx, dy := x-s.touch.lastX, y-s.touch.lastY
	if s.touch.lastWindow == w && s.touch.clicks > 0 && ms-s.touch.lastPress <= s.doubleClickLimitMs() &&
		dx >= -4 && dx <= 4 && dy >= -4 && dy <= 4 {
		s.touch.clicks++
	} else {
		s.touch.clicks = 1
	}
	s.touch.lastWindow, s.touch.lastX, s.touch.lastY, s.touch.lastPress = w, x, y, ms
	return s.touch.clicks
}

func (s *inputSeat) snapshotTouchPending(stack *[inlineTouchFrameCap]pendingTouchOp) []pendingTouchOp {
	pending := s.touch.pending
	var snap []pendingTouchOp
	if len(pending) <= len(stack) {
		n := copy(stack[:], pending)
		snap = stack[:n]
	} else {
		snap = make([]pendingTouchOp, len(pending))
		copy(snap, pending)
	}
	s.clearTouchPending()
	return snap
}

func (s *inputSeat) flushTouchFrame() {
	if s.inputStopped() || len(s.touch.pending) == 0 {
		return
	}
	if s.touch.flushing {
		if s.touch.readyOverflowed || len(s.touch.readyFrames) >= maxQueuedTouchFrames {
			s.clearTouchPending()
			s.touch.readyOverflowed = true
			return
		}
		s.touch.readyFrames = append(s.touch.readyFrames, slices.Clone(s.touch.pending))
		s.clearTouchPending()
		return
	}
	s.touch.flushing = true
	defer func() {
		s.touch.flushing = false
		s.touch.readyOverflowed = false
		s.clearTouchReadyFrames()
	}()
	var stack [inlineTouchFrameCap]pendingTouchOp
	snap := s.snapshotTouchPending(&stack)
	for {
		s.runTouchFrameOps(snap)
		if s.inputStopped() {
			break
		}
		if s.touch.readyOverflowed {
			s.clearTouchPending()
			s.clearTouchReadyFrames()
			// Keep readyOverflowed set across cancelTouch callbacks so late reentrant frames drop immediately.
			s.cancelTouch()
			break
		}
		if len(s.touch.readyFrames) == 0 {
			break
		}
		snap = s.touch.readyFrames[0]
		s.touch.readyFrames[0] = nil
		s.touch.readyFrames = s.touch.readyFrames[1:]
		if len(s.touch.readyFrames) == 0 {
			s.touch.readyFrames = s.touch.readyFrames[:0]
		}
	}
}

func (s *inputSeat) runTouchFrameOps(snap []pendingTouchOp) {
	frameCancelGen := s.touch.cancelGen
	for i := range snap {
		if s.touchFrameStale(frameCancelGen) {
			break
		}
		op := &snap[i]
		targetID, hasDown := 0, false
		if op.hasDown {
			id, ok := s.applyTouchDown(op, frameCancelGen)
			if !ok {
				continue
			}
			targetID, hasDown = id, true
			if s.touchFrameStale(frameCancelGen) {
				break
			}
		}
		s.applyTouchUpdate(op, targetID, hasDown)
		if s.touchFrameStale(frameCancelGen) {
			break
		}
		s.applyTouchUp(op, targetID, hasDown)
	}
}

func (s *inputSeat) applyTouchDown(op *pendingTouchOp, frameCancelGen uint64) (pointerID int, ok bool) {
	w := op.downWindow
	if w == nil || w.inputGen != op.downGen || !s.acceptsVisiblePointer(w) {
		return 0, false
	}
	if s.touchIndexByID(op.id) >= 0 {
		var stack [1]wlTouchContact
		retired := s.detachTouchContacts(func(c *wlTouchContact) bool { return c.id == op.id }, stack[:0])
		s.deliverTouchCancels(retired)
		if !s.touchDownStillValid(op, frameCancelGen) {
			return 0, false
		}
	}
	if !s.directCanStartOn(w) || len(s.touch.contacts) >= maxActiveTouchContacts {
		return 0, false
	}
	var maj, minr, ori float32
	if op.hasShape {
		maj, minr = op.major, op.minor
	}
	if op.hasOrientation {
		ori = op.orientation
	}
	cw, ch := touchContactSize(maj, minr, ori)
	primary := !s.hasActiveTouchOn(w)
	region := platform.WindowRegionClient
	if primary && s.canClaimChromeOn(w, -1) {
		region = w.handler.WindowRegionAt(op.downX, op.downY)
		if !s.touchDownStillValid(op, frameCancelGen) || len(s.touch.contacts) >= maxActiveTouchContacts {
			return 0, false
		}
		primary = !s.hasActiveTouchOn(w)
	}
	pointerID = s.allocPointerID()
	downEv := platform.PointerEvent{
		Phase:         platform.PointerDown,
		Type:          platform.PointerTouch,
		Primary:       primary,
		PointerID:     pointerID,
		X:             op.downX,
		Y:             op.downY,
		Button:        platform.PointerButtonPrimary,
		Buttons:       platform.PointerButtonsPrimary,
		Mods:          s.mods,
		Pressure:      defaultContactPressure,
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          inputTime(op.downTime),
	}
	chromeOnly, claimedChrome := false, false
	if primary && s.canClaimChromeOn(w, pointerID) {
		chromeOnly = w.pointerChrome(s.proxy, op.downSerial, downEv, region)
		claimedChrome = true
		if s.inputStopped() {
			return 0, false
		}
	}
	clicks := 0
	if !chromeOnly {
		clicks = s.advanceTouchClicks(w, primary, op.downX, op.downY, op.downTime)
		downEv.Clicks = clicks
	}
	s.recordSerial(op.downSerial, w)
	s.touch.contacts = append(s.touch.contacts, wlTouchContact{
		id:          op.id,
		pointerID:   pointerID,
		window:      w,
		primary:     primary,
		x:           op.downX,
		y:           op.downY,
		major:       maj,
		minor:       minr,
		orientation: ori,
		clicks:      clicks,
		chromeOnly:  chromeOnly,
	})
	if claimedChrome && !chromeOnly && region == platform.WindowRegionMove {
		s.setCaptionGrab(w, pointerID)
	}
	if !chromeOnly {
		w.resumeInput()
		if s.touch.cancelGen == frameCancelGen && w.inputGen == op.downGen &&
			s.acceptsVisiblePointer(w) && s.touchIndexByPointerID(pointerID) >= 0 {
			w.handler.Pointer(downEv)
		}
	}
	return pointerID, true
}

func (s *inputSeat) applyTouchUpdate(op *pendingTouchOp, targetID int, hasDown bool) {
	idx := s.touchTargetIndex(op, targetID, hasDown)
	if idx < 0 {
		return
	}
	c := &s.touch.contacts[idx]
	if op.hasMotion {
		c.x, c.y = op.motionX, op.motionY
	}
	if !op.hasDown {
		if op.hasShape {
			c.major, c.minor = op.major, op.minor
		}
		if op.hasOrientation {
			c.orientation = op.orientation
		}
	}
	shouldMove := op.hasMotion || (!op.hasDown && (op.hasShape || op.hasOrientation) && !op.hasUp)
	if !shouldMove || c.chromeOnly {
		return
	}
	w := c.window
	if !s.acceptsVisiblePointer(w) {
		return
	}
	ptrID := c.pointerID
	w.resumeInput()
	idx = s.touchIndexByPointerID(ptrID)
	if idx < 0 || !s.acceptsVisiblePointer(w) {
		return
	}
	c = &s.touch.contacts[idx]
	if c.chromeOnly || c.window != w {
		return
	}
	cw, ch := touchContactSize(c.major, c.minor, c.orientation)
	var at time.Time
	if op.hasMotion {
		at = inputTime(op.motionTime)
	}
	w.handler.Pointer(platform.PointerEvent{
		Phase:         platform.PointerMove,
		Type:          platform.PointerTouch,
		Primary:       c.primary,
		PointerID:     c.pointerID,
		X:             c.x,
		Y:             c.y,
		Buttons:       platform.PointerButtonsPrimary,
		Mods:          s.mods,
		Pressure:      defaultContactPressure,
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          at,
	})
}

func (s *inputSeat) applyTouchUp(op *pendingTouchOp, targetID int, hasDown bool) {
	if !op.hasUp {
		return
	}
	idx := s.touchTargetIndex(op, targetID, hasDown)
	if idx < 0 {
		return
	}
	c := s.touch.contacts[idx]
	s.removeTouchContactAt(idx)
	w := c.window
	s.releaseCaptionGrab(w, c.pointerID)
	s.recordSerial(op.upSerial, w)
	cw, ch := touchContactSize(c.major, c.minor, c.orientation)
	at := inputTime(op.upTime)
	upEv := platform.PointerEvent{
		Phase:         platform.PointerUp,
		Type:          platform.PointerTouch,
		Primary:       c.primary,
		PointerID:     c.pointerID,
		X:             c.x,
		Y:             c.y,
		Button:        platform.PointerButtonPrimary,
		Clicks:        c.clicks,
		Mods:          s.mods,
		ContactWidth:  cw,
		ContactHeight: ch,
		Time:          at,
	}
	w.pointerChrome(s.proxy, op.upSerial, upEv, platform.WindowRegionClient)
	if c.chromeOnly || !s.acceptsPointer(w) {
		return
	}
	w.handler.Pointer(upEv)
	if !s.acceptsPointer(w) {
		return
	}
	w.handler.Pointer(platform.PointerEvent{
		Phase:     platform.PointerLeave,
		Type:      platform.PointerTouch,
		Primary:   c.primary,
		PointerID: c.pointerID,
		X:         c.x,
		Y:         c.y,
		Mods:      s.mods,
		Time:      at,
	})
}

func (s *inputSeat) cancelTouch() {
	s.touch.cancelGen++
	s.clearTouchPending()
	s.clearTouchReadyFrames()
	var stack [inlineTouchCancelCap]wlTouchContact
	retired := s.detachTouchContacts(func(*wlTouchContact) bool { return true }, stack[:0])
	s.deliverTouchCancels(retired)
}

func (s *inputSeat) detachTouchContacts(pred func(*wlTouchContact) bool, dst []wlTouchContact) []wlTouchContact {
	contacts := s.touch.contacts
	if len(contacts) == 0 {
		return dst
	}
	kept := 0
	for i := range contacts {
		if pred(&contacts[i]) {
			dst = append(dst, contacts[i])
		} else {
			contacts[kept] = contacts[i]
			kept++
		}
	}
	clear(contacts[kept:])
	s.touch.contacts = contacts[:kept]
	sawNonChrome := false
	for i := range dst {
		c := &dst[i]
		s.releaseCaptionGrab(c.window, c.pointerID)
		c.window.pointerChrome(s.proxy, 0, platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerTouch,
			Primary:   c.primary,
			PointerID: c.pointerID,
			X:         c.x,
			Y:         c.y,
			Mods:      s.mods,
		}, platform.WindowRegionClient)
		if !c.chromeOnly {
			sawNonChrome = true
		}
	}
	if sawNonChrome {
		s.touch.clicks = 0
	}
	return dst
}

func (s *inputSeat) deliverTouchCancels(retired []wlTouchContact) {
	for i := range retired {
		c := &retired[i]
		if c.chromeOnly || !s.acceptsPointer(c.window) {
			continue
		}
		c.window.handler.Pointer(platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerTouch,
			Primary:   c.primary,
			PointerID: c.pointerID,
			X:         c.x,
			Y:         c.y,
			Mods:      s.mods,
		})
		if !s.acceptsPointer(c.window) {
			continue
		}
		c.window.handler.Pointer(platform.PointerEvent{
			Phase:     platform.PointerLeave,
			Type:      platform.PointerTouch,
			Primary:   c.primary,
			PointerID: c.pointerID,
			X:         c.x,
			Y:         c.y,
			Mods:      s.mods,
		})
	}
}

func clearTouchOpsWindow(ops []pendingTouchOp, w *window) {
	for i := range ops {
		if ops[i].downWindow == w {
			ops[i].downWindow = nil
		}
	}
}

func (s *inputSeat) clearTouchWindowRefs(w *window) {
	if s.touch.lastWindow == w {
		s.touch.lastWindow = nil
		s.touch.clicks = 0
	}
	clearTouchOpsWindow(s.touch.pending, w)
	for _, frame := range s.touch.readyFrames {
		clearTouchOpsWindow(frame, w)
	}
}

func (s *inputSeat) detachTouchWindowClosed(w *window) {
	contacts := s.touch.contacts
	if len(contacts) > 0 {
		kept := 0
		for i := range contacts {
			if contacts[i].window == w {
				continue
			}
			contacts[kept] = contacts[i]
			kept++
		}
		clear(contacts[kept:])
		s.touch.contacts = contacts[:kept]
	}
	s.clearTouchWindowRefs(w)
}
