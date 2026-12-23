//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"cmp"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	tabletSegmentsInlineCap  = 2
	maxPendingTabletSegments = 8
	tabletStepsInlineCap     = 4
	maxPendingTabletSteps    = 64
	maxQueuedTabletFrames    = 8

	tabletCapTilt     uint8 = 1 << 0
	tabletCapPressure uint8 = 1 << 1
	tabletCapRotation uint8 = 1 << 2

	tabletToolTypeEraser uint32 = 0x141
)

type tabletStepKind uint8

const (
	tabletStepDown tabletStepKind = iota + 1
	tabletStepUp
)

type tabletStep struct {
	kind      tabletStepKind
	button    platform.PointerButton
	serial    uint32
	hasSerial bool
}

type tabletFrameSegment struct {
	hasProxIn    bool
	proxInSerial uint32
	proxInWindow *window
	proxInGen    uint64

	hasMotion    bool
	x, y         float32
	hasPressure  bool
	pressure     float32
	hasTilt      bool
	tiltX, tiltY float32
	hasRotation  bool
	twist        float32

	inlineSteps [tabletStepsInlineCap]tabletStep
	stepCount   int
	extraSteps  []tabletStep

	leaveAfter bool
	overflowed bool
}

func (seg *tabletFrameSegment) totalSteps() int {
	return seg.stepCount + len(seg.extraSteps)
}

func (seg *tabletFrameSegment) hasContent() bool {
	return seg.hasProxIn || seg.hasMotion || seg.hasPressure || seg.hasTilt ||
		seg.hasRotation || seg.stepCount > 0 || len(seg.extraSteps) > 0 || seg.leaveAfter || seg.overflowed
}

func (seg *tabletFrameSegment) forEachStep(fn func(tabletStep) bool) {
	for i := range seg.stepCount {
		if !fn(seg.inlineSteps[i]) {
			return
		}
	}
	for i := range seg.extraSteps {
		if !fn(seg.extraSteps[i]) {
			return
		}
	}
}

type tabletFrameQueue struct {
	inline     [tabletSegmentsInlineCap]tabletFrameSegment
	count      int
	extra      []tabletFrameSegment
	overflowed bool
}

func (q *tabletFrameQueue) total() int {
	return q.count + len(q.extra)
}

func (q *tabletFrameQueue) tail() *tabletFrameSegment {
	if len(q.extra) > 0 {
		return &q.extra[len(q.extra)-1]
	}
	if q.count > 0 {
		return &q.inline[q.count-1]
	}
	return nil
}

func (q *tabletFrameQueue) pushSegment() *tabletFrameSegment {
	if q.total() >= maxPendingTabletSegments {
		q.overflowed = true
		return nil
	}
	if q.count < len(q.inline) {
		seg := &q.inline[q.count]
		q.count++
		return seg
	}
	q.extra = append(q.extra, tabletFrameSegment{})
	return &q.extra[len(q.extra)-1]
}

func (q *tabletFrameQueue) activeSegment() *tabletFrameSegment {
	if q.overflowed {
		return nil
	}
	if tail := q.tail(); tail != nil {
		if tail.leaveAfter {
			return nil
		}
		return tail
	}
	return q.pushSegment()
}

func (q *tabletFrameQueue) appendStep(st tabletStep) {
	seg := q.activeSegment()
	if seg == nil {
		return
	}
	if seg.totalSteps() >= maxPendingTabletSteps {
		seg.overflowed = true
		q.overflowed = true
		return
	}
	if seg.stepCount < len(seg.inlineSteps) {
		seg.inlineSteps[seg.stepCount] = st
		seg.stepCount++
		return
	}
	seg.extraSteps = append(seg.extraSteps, st)
}

func (q *tabletFrameQueue) clearWindow(w *window) {
	for i := range q.count {
		if q.inline[i].proxInWindow == w {
			q.inline[i].proxInWindow = nil
		}
	}
	for i := range q.extra {
		if q.extra[i].proxInWindow == w {
			q.extra[i].proxInWindow = nil
		}
	}
}

func (q *tabletFrameQueue) forEach(fn func(*tabletFrameSegment) bool) {
	for i := range q.count {
		if !fn(&q.inline[i]) {
			return
		}
	}
	for i := range q.extra {
		if !fn(&q.extra[i]) {
			return
		}
	}
}

type queuedTabletFrame struct {
	q  tabletFrameQueue
	ms uint32
}

type tabletTool struct {
	eraser  bool
	caps    uint8
	done    bool
	removed bool

	window     *window
	sessionGen uint64
	pointerID  int
	primary    bool
	entered    bool
	chromeOnly bool

	x, y       float32
	pressure   float32
	tiltX      float32
	tiltY      float32
	twist      float32
	buttons    platform.PointerButtons
	downClicks [platform.PointerButtonCount]int
	lastWindow *window
	lastButton platform.PointerButton
	lastX      float32
	lastY      float32
	lastPress  uint32
	clicks     int

	pending         tabletFrameQueue
	readyFrames     []queuedTabletFrame
	flushing        bool
	readyOverflowed bool
}

func (t *tabletTool) clearReadyFrames() {
	clear(t.readyFrames)
	t.readyFrames = t.readyFrames[:0]
}

func (t *tabletTool) clearWindowRefs(w *window) {
	if t.lastWindow == w {
		t.lastWindow = nil
		t.clicks = 0
	}
	t.pending.clearWindow(w)
	for i := range t.readyFrames {
		t.readyFrames[i].q.clearWindow(w)
	}
}

type tabletRetirePlan struct {
	w          *window
	pointerID  int
	primary    bool
	eraser     bool
	x, y       float32
	mods       platform.Modifiers
	at         time.Time
	emitCancel bool
	emitLeave  bool
}

func (t *tabletTool) sameSession(w *window, sessionGen uint64) bool {
	return !t.removed && !t.readyOverflowed && t.window == w && t.sessionGen == sessionGen
}

func (t *tabletTool) effectivePressure(buttons platform.PointerButtons) float32 {
	if !buttons.Has(platform.PointerButtonPrimary) {
		return 0
	}
	if t.caps&tabletCapPressure != 0 {
		return t.pressure
	}
	return defaultContactPressure
}

func waylandTabletButton(code uint32) (platform.PointerButton, bool) {
	switch code {
	case 0x14b: // BTN_STYLUS
		return platform.PointerButtonSecondary, true
	case 0x14c: // BTN_STYLUS2
		return platform.PointerButtonBack, true
	case 0x149: // BTN_STYLUS3
		return platform.PointerButtonForward, true
	default:
		return waylandPointerButton(code)
	}
}

func (s *inputSeat) hasActivePenOn(w *window, exclude *tabletTool) bool {
	for _, t := range s.tabletTools {
		if t != nil && t != exclude && !t.removed && t.window == w {
			return true
		}
	}
	return false
}

func (s *inputSeat) hasPressedTabletOn(w *window) bool {
	for _, t := range s.tabletTools {
		if t != nil && !t.removed && t.window == w && t.buttons != 0 {
			return true
		}
	}
	return false
}

func (s *inputSeat) hasAnyPressedTablet() bool {
	for _, t := range s.tabletTools {
		if t != nil && !t.removed && t.buttons != 0 {
			return true
		}
	}
	return false
}

func (s *inputSeat) bindTablet() {
	if s.p.tabletManager == 0 || s.tabletSeat != 0 {
		return
	}
	seat := s.p.create(s.p.tabletManager, 0, "zwp_tablet_seat_v2", 0, s.proxy)
	if seat == 0 {
		return
	}
	s.tabletSeat = seat
	s.tabletObjects = make(map[uintptr]uint32)
	s.tabletTools = make(map[uintptr]*tabletTool)
	s.p.listen(s.tabletSeat, s.tabletSeatEvent)
}

func (s *inputSeat) tabletSeatEvent(op uint32, a []uintptr) {
	if len(a) < 1 || op > 2 {
		return
	}
	proxy := a[0]
	s.p.proxies[proxy] = struct{}{}
	switch op {
	case 0: // tablet_added
		s.tabletObjects[proxy] = 0
		s.p.listen(proxy, func(op uint32, _ []uintptr) {
			if op == 4 { // removed
				s.releaseTabletObject(proxy)
			}
		})
	case 1: // tool_added
		s.tabletObjects[proxy] = 1
		tool := new(tabletTool)
		s.tabletTools[proxy] = tool
		s.p.listen(proxy, func(op uint32, a []uintptr) {
			if op == 5 { // removed
				s.removeTabletTool(proxy, tool)
				return
			}
			s.tabletToolEvent(tool, op, a)
		})
	case 2: // pad_added
		s.tabletObjects[proxy] = 1
		s.watchTabletPad(proxy)
	}
}

func (s *inputSeat) removeTabletTool(proxy uintptr, tool *tabletTool) {
	tool.removed = true
	tool.pending = tabletFrameQueue{}
	tool.clearReadyFrames()
	plan := s.detachTabletSession(tool, time.Time{})
	delete(s.tabletTools, proxy)
	s.releaseTabletObject(proxy)
	s.deliverTabletRetire(plan)
}

func (s *inputSeat) watchTabletPad(proxy uintptr) {
	var groups []uintptr
	s.p.listen(proxy, func(op uint32, a []uintptr) {
		switch op {
		case 0: // group
			if len(a) < 1 {
				return
			}
			group := a[0]
			groups = append(groups, group)
			s.p.proxies[group] = struct{}{}
			s.tabletObjects[group] = 0
			s.p.listen(group, func(op uint32, a []uintptr) {
				if (op == 1 || op == 2) && len(a) >= 1 { // unsupported ring/strip
					if s.skipNativeCleanup() {
						s.p.forget(a[0])
					} else {
						s.p.release(a[0], 1)
					}
				}
			})
		case 7: // removed
			for _, group := range groups {
				s.releaseTabletObject(group)
			}
			s.releaseTabletObject(proxy)
		}
	})
}

func (s *inputSeat) releaseTabletObject(proxy uintptr) {
	op, ok := s.tabletObjects[proxy]
	if !ok {
		return
	}
	delete(s.tabletObjects, proxy)
	if s.skipNativeCleanup() {
		s.p.forget(proxy)
		return
	}
	s.p.release(proxy, op)
}

func (s *inputSeat) tabletToolEvent(t *tabletTool, op uint32, a []uintptr) {
	switch op {
	case 0: // type
		if len(a) >= 1 {
			t.eraser = uint32(a[0]) == tabletToolTypeEraser
		}
	case 3: // capability
		if len(a) >= 1 {
			switch uint32(a[0]) {
			case 1:
				t.caps |= tabletCapTilt
			case 2:
				t.caps |= tabletCapPressure
			case 4:
				t.caps |= tabletCapRotation
			}
		}
	case 4: // done
		t.done = true
	case 6: // proximity_in
		if len(a) >= 3 {
			s.queueTabletProximityIn(t, a)
		}
	case 7: // proximity_out
		s.queueTabletProximityOut(t)
	case 8: // down
		if len(a) >= 1 {
			t.pending.appendStep(tabletStep{kind: tabletStepDown, button: platform.PointerButtonPrimary, serial: uint32(a[0]), hasSerial: true})
		}
	case 9: // up
		t.pending.appendStep(tabletStep{kind: tabletStepUp, button: platform.PointerButtonPrimary})
	case 10: // motion
		if len(a) >= 2 {
			if seg := t.pending.activeSegment(); seg != nil {
				seg.x, seg.y, seg.hasMotion = inputFixed(a[0]), inputFixed(a[1]), true
			}
		}
	case 11: // pressure
		if len(a) >= 1 && (!t.done || t.caps&tabletCapPressure != 0) {
			if seg := t.pending.activeSegment(); seg != nil {
				seg.pressure = clampFloat32(float32(uint32(a[0]))/65535.0, 0, 1)
				seg.hasPressure = true
			}
		}
	case 13: // tilt
		if len(a) >= 2 && (!t.done || t.caps&tabletCapTilt != 0) {
			if seg := t.pending.activeSegment(); seg != nil {
				seg.tiltX = clampFloat32(inputFixed(a[0]), -90, 90)
				seg.tiltY = clampFloat32(inputFixed(a[1]), -90, 90)
				seg.hasTilt = true
			}
		}
	case 14: // rotation
		if len(a) >= 1 && (!t.done || t.caps&tabletCapRotation != 0) {
			if seg := t.pending.activeSegment(); seg != nil {
				seg.twist = normalizeTwist(inputFixed(a[0]))
				seg.hasRotation = true
			}
		}
	case 17: // button
		if len(a) >= 3 {
			s.queueTabletButton(t, a)
		}
	case 18: // frame
		if len(a) >= 1 {
			s.flushTabletFrame(t, uint32(a[0]))
		}
	}
}

func (s *inputSeat) queueTabletProximityIn(t *tabletTool, a []uintptr) {
	if t.pending.overflowed {
		return
	}
	tail := t.pending.tail()
	var seg *tabletFrameSegment
	if tail != nil && tail.hasContent() {
		if t.pending.total() >= maxPendingTabletSegments {
			tail.leaveAfter = true
			t.pending.overflowed = true
			return
		}
		seg = t.pending.pushSegment()
	} else {
		seg = tail
		if seg == nil {
			seg = t.pending.pushSegment()
		}
	}
	if seg == nil {
		return
	}
	seg.hasProxIn = true
	seg.proxInSerial = uint32(a[0])
	if w := s.p.windows[a[2]]; s.acceptsVisiblePointer(w) {
		seg.proxInWindow = w
		seg.proxInGen = w.inputGen
	}
}

func (s *inputSeat) queueTabletProximityOut(t *tabletTool) {
	if t.pending.overflowed {
		return
	}
	tail := t.pending.tail()
	if tail != nil && tail.leaveAfter {
		if t.pending.total() >= maxPendingTabletSegments {
			t.pending.overflowed = true
		}
		return
	}
	seg := tail
	if seg == nil {
		seg = t.pending.pushSegment()
	}
	if seg != nil {
		seg.leaveAfter = true
	}
}

func (s *inputSeat) queueTabletButton(t *tabletTool, a []uintptr) {
	state := uint32(a[2])
	if state > 1 {
		return
	}
	btn, ok := waylandTabletButton(uint32(a[1]))
	if !ok {
		return
	}
	kind := tabletStepUp
	if state == 1 {
		kind = tabletStepDown
	}
	t.pending.appendStep(tabletStep{kind: kind, button: btn, serial: uint32(a[0]), hasSerial: true})
}

func (s *inputSeat) flushTabletFrame(t *tabletTool, ms uint32) {
	if t == nil || t.removed || s.inputStopped() || t.pending.total() == 0 {
		return
	}
	if t.flushing {
		if t.readyOverflowed || len(t.readyFrames) >= maxQueuedTabletFrames {
			t.pending = tabletFrameQueue{}
			t.readyOverflowed = true
			return
		}
		t.readyFrames = append(t.readyFrames, queuedTabletFrame{q: t.pending, ms: ms})
		t.pending = tabletFrameQueue{}
		return
	}
	t.flushing = true
	defer func() {
		t.flushing = false
		t.readyOverflowed = false
		t.clearReadyFrames()
	}()
	cur := queuedTabletFrame{q: t.pending, ms: ms}
	t.pending = tabletFrameQueue{}
	for {
		at := inputTime(cur.ms)
		cur.q.forEach(func(seg *tabletFrameSegment) bool {
			if t.removed || t.readyOverflowed || s.inputStopped() {
				return false
			}
			s.applyTabletSegment(t, seg, cur.ms, at)
			return true
		})
		if t.removed || s.inputStopped() {
			break
		}
		if t.readyOverflowed {
			t.pending = tabletFrameQueue{}
			t.clearReadyFrames()
			// Keep readyOverflowed set across retire callbacks so late reentrant frames drop immediately.
			if t.window != nil {
				w := t.window
				plan := s.detachTabletSession(t, at)
				if !w.closed {
					s.deliverTabletRetire(plan)
				}
			}
			break
		}
		if len(t.readyFrames) == 0 {
			break
		}
		cur = t.readyFrames[0]
		t.readyFrames[0] = queuedTabletFrame{}
		t.readyFrames = t.readyFrames[1:]
		if len(t.readyFrames) == 0 {
			t.readyFrames = t.readyFrames[:0]
		}
	}
}

func (s *inputSeat) tabletSessionAlive(t *tabletTool, w *window, gen uint64) bool {
	return t.sameSession(w, gen) && s.acceptsVisiblePointer(w)
}

func (s *inputSeat) tabletEvent(t *tabletTool, phase platform.PointerPhase, btn platform.PointerButton, buttons platform.PointerButtons, clicks int, at time.Time) platform.PointerEvent {
	return platform.PointerEvent{
		Phase:     phase,
		Type:      platform.PointerPen,
		Primary:   t.primary,
		Button:    btn,
		Buttons:   buttons,
		Eraser:    t.eraser,
		PointerID: t.pointerID,
		X:         t.x,
		Y:         t.y,
		Clicks:    clicks,
		Mods:      s.mods,
		Pressure:  t.effectivePressure(buttons),
		TiltX:     t.tiltX,
		TiltY:     t.tiltY,
		Twist:     t.twist,
		Time:      at,
	}
}

func (s *inputSeat) advanceTabletClicks(t *tabletTool, w *window, btn platform.PointerButton, ms uint32) int {
	if !t.primary {
		t.clicks = 0
		return 1
	}
	dx, dy := t.x-t.lastX, t.y-t.lastY
	if t.lastWindow == w && t.lastButton == btn && t.clicks > 0 &&
		ms-t.lastPress <= s.doubleClickLimitMs() && dx >= -4 && dx <= 4 && dy >= -4 && dy <= 4 {
		t.clicks++
	} else {
		t.clicks = 1
	}
	t.lastWindow, t.lastButton, t.lastX, t.lastY, t.lastPress = w, btn, t.x, t.y, ms
	return t.clicks
}

func (s *inputSeat) applyTabletSegment(t *tabletTool, seg *tabletFrameSegment, ms uint32, at time.Time) {
	if seg.overflowed {
		if t.window != nil {
			w := t.window
			plan := s.detachTabletSession(t, at)
			if !w.closed {
				s.deliverTabletRetire(plan)
			}
		}
		return
	}
	if seg.hasProxIn {
		if t.window != nil {
			plan := s.detachTabletSession(t, at)
			s.deliverTabletRetire(plan)
		}
		w := seg.proxInWindow
		if t.removed || t.readyOverflowed || s.inputStopped() || w == nil || w.inputGen != seg.proxInGen || !s.acceptsVisiblePointer(w) {
			return
		}
		t.window = w
		t.sessionGen++
		t.pointerID = s.allocPointerID()
		t.primary = !s.hasOtherActivePenOn(w, t)
		t.x, t.y = 0, 0
		t.pressure, t.tiltX, t.tiltY, t.twist = 0, 0, 0, 0
		t.buttons = 0
		t.downClicks = [platform.PointerButtonCount]int{}
		t.entered = false
		t.chromeOnly = false
		s.recordSerial(seg.proxInSerial, w)
	}
	w, gen := t.window, t.sessionGen
	if t.removed || t.readyOverflowed || w == nil {
		return
	}
	if s.tabletSessionAlive(t, w, gen) {
		s.applyTabletAxesAndMove(t, seg, w, gen, at)
		seg.forEachStep(func(st tabletStep) bool {
			if st.kind == tabletStepDown {
				return s.tabletStepButtonDown(t, w, gen, st, ms, at)
			}
			return s.tabletStepButtonUp(t, w, gen, st, at)
		})
		if t.sameSession(w, gen) && !t.buttons.Has(platform.PointerButtonPrimary) {
			t.pressure = 0
		}
	}
	if t.sameSession(w, gen) && (seg.leaveAfter || w.closed) {
		plan := s.detachTabletSession(t, at)
		if !w.closed {
			s.deliverTabletRetire(plan)
		}
	}
}

func (s *inputSeat) applyTabletAxesAndMove(t *tabletTool, seg *tabletFrameSegment, w *window, gen uint64, at time.Time) {
	if seg.hasMotion {
		t.x, t.y = seg.x, seg.y
	}
	if seg.hasPressure {
		t.caps |= tabletCapPressure
		t.pressure = seg.pressure
	}
	if seg.hasTilt {
		t.tiltX, t.tiltY = seg.tiltX, seg.tiltY
	}
	if seg.hasRotation {
		t.twist = seg.twist
	}
	shouldMove := seg.hasMotion || seg.hasTilt || seg.hasRotation || (seg.hasPressure && t.buttons.Has(platform.PointerButtonPrimary))
	if !shouldMove || t.chromeOnly || (t.buttons == 0 && !s.directCanStartOn(w)) {
		return
	}
	w.resumeInput()
	if !s.tabletSessionAlive(t, w, gen) || t.chromeOnly || (t.buttons == 0 && !s.directCanStartOn(w)) {
		return
	}
	t.entered = true
	w.handler.Pointer(s.tabletEvent(t, platform.PointerMove, platform.PointerButtonNone, t.buttons, 0, at))
}

func (s *inputSeat) tabletStepButtonDown(t *tabletTool, w *window, gen uint64, st tabletStep, ms uint32, at time.Time) bool {
	if !s.tabletSessionAlive(t, w, gen) {
		return false
	}
	bit, ok := st.button.Mask()
	idx, _ := st.button.Index()
	if !ok || t.buttons&bit != 0 {
		return true
	}
	if t.chromeOnly {
		t.buttons |= bit
		if st.hasSerial {
			s.recordSerial(st.serial, w)
		}
		return true
	}
	if t.buttons == 0 && !s.directCanStartOn(w) {
		return true
	}
	region := platform.WindowRegionClient
	if st.button == platform.PointerButtonPrimary && s.canClaimChromeOn(w, t.pointerID) {
		prevButtons := t.buttons
		region = w.handler.WindowRegionAt(t.x, t.y)
		if !s.tabletSessionAlive(t, w, gen) {
			return false
		}
		if t.buttons != prevButtons || t.chromeOnly || (prevButtons == 0 && !s.directCanStartOn(w)) {
			return true
		}
	}
	chromeOnly, claimedChrome := false, false
	probe := s.tabletEvent(t, platform.PointerDown, st.button, t.buttons|bit, 0, at)
	if (t.buttons == 0 || st.button == platform.PointerButtonPrimary) && s.canClaimChromeOn(w, t.pointerID) {
		chromeOnly = w.pointerChrome(s.proxy, st.serial, probe, region)
		claimedChrome = true
		if s.inputStopped() {
			return false
		}
	}
	if chromeOnly && t.buttons != 0 {
		if st.hasSerial {
			s.recordSerial(st.serial, w)
		}
		return true
	}
	clicks := 0
	if !chromeOnly {
		clicks = s.advanceTabletClicks(t, w, st.button, ms)
		t.downClicks[idx] = clicks
	}
	if st.hasSerial {
		s.recordSerial(st.serial, w)
	}
	t.buttons |= bit
	if chromeOnly {
		t.chromeOnly = true
		return true
	}
	if claimedChrome && st.button == platform.PointerButtonPrimary && region == platform.WindowRegionMove {
		s.setCaptionGrab(w, t.pointerID)
	}
	w.resumeInput()
	if !s.tabletSessionAlive(t, w, gen) {
		return false
	}
	t.entered = true
	w.handler.Pointer(s.tabletEvent(t, platform.PointerDown, st.button, t.buttons, clicks, at))
	return true
}

func (s *inputSeat) tabletStepButtonUp(t *tabletTool, w *window, gen uint64, st tabletStep, at time.Time) bool {
	if !t.sameSession(w, gen) || !s.acceptsPointer(w) {
		return false
	}
	bit, ok := st.button.Mask()
	idx, _ := st.button.Index()
	if !ok || t.buttons&bit == 0 {
		return true
	}
	t.buttons &^= bit
	clicks := t.downClicks[idx]
	t.downClicks[idx] = 0
	if st.hasSerial {
		s.recordSerial(st.serial, w)
	}
	if st.button == platform.PointerButtonPrimary || t.buttons == 0 {
		s.releaseCaptionGrab(w, t.pointerID)
	}
	ev := s.tabletEvent(t, platform.PointerUp, st.button, t.buttons, clicks, at)
	if t.buttons == 0 {
		w.pointerChrome(s.proxy, 0, ev, platform.WindowRegionClient)
	}
	if t.chromeOnly {
		if t.buttons == 0 {
			t.chromeOnly = false
		}
		return true
	}
	if !s.acceptsPointer(w) {
		return false
	}
	w.handler.Pointer(ev)
	return true
}

func (s *inputSeat) detachTabletSession(t *tabletTool, at time.Time) tabletRetirePlan {
	w := t.window
	if w == nil {
		t.sessionGen++
		t.x, t.y = 0, 0
		t.pressure, t.tiltX, t.tiltY, t.twist = 0, 0, 0, 0
		t.buttons = 0
		t.downClicks = [platform.PointerButtonCount]int{}
		t.entered = false
		t.chromeOnly = false
		return tabletRetirePlan{}
	}
	prevPointerID := t.pointerID
	plan := tabletRetirePlan{
		w:          w,
		pointerID:  prevPointerID,
		primary:    t.primary,
		eraser:     t.eraser,
		x:          t.x,
		y:          t.y,
		mods:       s.mods,
		at:         at,
		emitCancel: t.buttons != 0 && !t.chromeOnly,
		emitLeave:  t.entered,
	}
	s.releaseCaptionGrab(w, prevPointerID)
	phase := platform.PointerLeave
	if t.buttons != 0 {
		phase = platform.PointerCancel
	}
	w.pointerChrome(s.proxy, 0, platform.PointerEvent{
		Phase:     phase,
		Type:      platform.PointerPen,
		Primary:   t.primary,
		Eraser:    t.eraser,
		PointerID: prevPointerID,
		X:         t.x,
		Y:         t.y,
		Mods:      s.mods,
		Time:      at,
	}, platform.WindowRegionClient)
	if plan.emitCancel {
		t.clicks = 0
	}
	t.window = nil
	t.sessionGen++
	t.pointerID = 0
	t.primary = false
	t.x, t.y = 0, 0
	t.pressure, t.tiltX, t.tiltY, t.twist = 0, 0, 0, 0
	t.buttons = 0
	t.downClicks = [platform.PointerButtonCount]int{}
	t.entered = false
	t.chromeOnly = false
	return plan
}

func (s *inputSeat) deliverTabletRetire(plan tabletRetirePlan) {
	if plan.w == nil {
		return
	}
	if plan.emitCancel && s.acceptsPointer(plan.w) {
		plan.w.handler.Pointer(platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerPen,
			Primary:   plan.primary,
			Eraser:    plan.eraser,
			PointerID: plan.pointerID,
			X:         plan.x,
			Y:         plan.y,
			Mods:      plan.mods,
			Time:      plan.at,
		})
	}
	if plan.emitLeave && s.acceptsPointer(plan.w) {
		plan.w.handler.Pointer(platform.PointerEvent{
			Phase:     platform.PointerLeave,
			Type:      platform.PointerPen,
			Primary:   plan.primary,
			Eraser:    plan.eraser,
			PointerID: plan.pointerID,
			X:         plan.x,
			Y:         plan.y,
			Mods:      plan.mods,
			Time:      plan.at,
		})
	}
}

func (s *inputSeat) detachTabletsForWindow(w *window) []tabletRetirePlan {
	var plans []tabletRetirePlan
	for _, t := range s.tabletTools {
		if t != nil && !t.removed && t.window == w {
			if plan := s.detachTabletSession(t, time.Time{}); plan.w != nil {
				plans = append(plans, plan)
			}
		}
	}
	slices.SortFunc(plans, func(a, b tabletRetirePlan) int {
		return cmp.Compare(a.pointerID, b.pointerID)
	})
	return plans
}

func (s *inputSeat) detachTabletsWindowClosed(w *window) {
	for _, t := range s.tabletTools {
		if t == nil {
			continue
		}
		if t.window == w {
			s.detachTabletSession(t, time.Time{})
		}
		t.clearWindowRefs(w)
	}
}

func (s *inputSeat) closeTablet() {
	var plans []tabletRetirePlan
	for _, tool := range s.tabletTools {
		if tool == nil {
			continue
		}
		tool.removed = true
		tool.pending = tabletFrameQueue{}
		tool.clearReadyFrames()
		if plan := s.detachTabletSession(tool, time.Time{}); plan.w != nil {
			plans = append(plans, plan)
		}
	}
	clear(s.tabletTools)
	for proxy := range s.tabletObjects {
		s.releaseTabletObject(proxy)
	}
	seatProxy := s.tabletSeat
	s.tabletSeat = 0
	if seatProxy != 0 {
		if s.skipNativeCleanup() {
			s.p.forget(seatProxy)
		} else {
			s.p.release(seatProxy, 0)
		}
	}
	slices.SortFunc(plans, func(a, b tabletRetirePlan) int {
		return cmp.Compare(a.pointerID, b.pointerID)
	})
	for _, plan := range plans {
		s.deliverTabletRetire(plan)
	}
}
