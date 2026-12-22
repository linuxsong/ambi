//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type seatDirectInput struct {
	touchProxy uintptr
	contacts   map[int32]bool
	primary    int32
	touchPoint directPointer
	directGrab *directPointer

	tabletSeat    uintptr
	tabletObjects map[uintptr]uint32
	tabletTools   map[uintptr]*tabletTool
}

// directPointer adapts one touch contact or tablet tool to the existing
// pointer events. A seat keeps one drag owner across these devices.
type directPointer struct {
	window    *window
	typ       platform.PointerType
	pointerID int
	x, y      float32

	lastWindow   *window // surface of the last press, retained across directLeave
	lastX, lastY float32
	lastPress    uint32
	clicks       int
	chromeOnly   bool

	at time.Time // input time of the event being reported; zero when synthesized
}

func (s *inputSeat) touchCapabilities(enabled bool) {
	if enabled && s.touchProxy == 0 {
		s.touchProxy = s.p.create(s.proxy, 2, "wl_touch", 0)
		s.p.listen(s.touchProxy, s.touchEvent)
	}
	if !enabled && s.touchProxy != 0 {
		s.cancelTouch()
		s.releaseDevice(s.touchProxy, 0, 3)
		s.touchProxy = 0
	}
}

func (s *inputSeat) allocPointerID() int {
	s.input.nextPointerID++
	return s.input.nextPointerID
}

func (s *inputSeat) touchEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // down
		id := int32(a[3])
		if len(s.contacts) == 0 {
			if s.contacts == nil {
				s.contacts = make(map[int32]bool)
			}
			s.primary = id
			d := &s.touchPoint
			d.typ = platform.PointerTouch
			d.pointerID = s.allocPointerID()
			d.window, d.x, d.y = s.p.windows[a[2]], inputFixed(a[4]), inputFixed(a[5])
			d.at = inputTime(uint32(a[1]))
			s.directDown(d, uint32(a[0]), uint32(a[1]))
			if s.directGrab != d {
				// Rejected touch never entered the UI; clear window so later up/cancel does not emit an orphan leave.
				d.window = nil
			}
			d.at = time.Time{}
		}
		s.contacts[id] = true
	case 1: // up
		id := int32(a[2])
		if s.contacts[id] && id == s.primary {
			d := &s.touchPoint
			d.at = inputTime(uint32(a[1]))
			s.directUp(d, false)
			s.directLeave(d)
			d.at = time.Time{}
		}
		delete(s.contacts, id)
	case 2: // motion
		if id := int32(a[1]); s.contacts[id] && id == s.primary {
			s.touchPoint.x, s.touchPoint.y = inputFixed(a[2]), inputFixed(a[3])
			if s.directGrab == &s.touchPoint {
				s.touchPoint.at = inputTime(uint32(a[0]))
				s.directMove(&s.touchPoint)
				s.touchPoint.at = time.Time{}
			}
		}
	case 4: // cancel
		s.cancelTouch()
	}
}

func (s *inputSeat) cancelTouch() {
	d := &s.touchPoint
	s.directUp(d, true)
	s.directLeave(d)
	clear(s.contacts)
}

func (s *inputSeat) directDown(d *directPointer, serial, time uint32) {
	w := d.window
	if w == nil || w.closed || w.hidden || w.handler == nil {
		return
	}
	s.flushPendingMotion(true)
	if w.closed || w.hidden || w.handler == nil || s.ffiTripped() {
		return
	}
	s.recordSerial(serial, w)
	if s.directGrab != nil || s.pressedButtons != 0 || s.captionGrabs[w] != nil {
		return
	}
	s.directGrab = d
	dx, dy := d.x-d.lastX, d.y-d.lastY
	if d.lastWindow == w && d.clicks > 0 && time-d.lastPress <= s.doubleClickLimitMs() &&
		dx >= -4 && dx <= 4 && dy >= -4 && dy <= 4 {
		d.clicks++
	} else {
		d.clicks = 1
	}
	d.lastWindow, d.lastX, d.lastY, d.lastPress = w, d.x, d.y, time
	region := platform.WindowRegionClient
	if w.current.csd {
		region = w.handler.WindowRegionAt(d.x, d.y)
	}
	e := s.directEvent(d, platform.PointerDown)
	d.chromeOnly = w.pointerChrome(s.proxy, serial, e, region)
	if d.chromeOnly {
		return
	}
	if region == platform.WindowRegionMove {
		if s.captionGrabs == nil {
			s.captionGrabs = make(map[*window]*inputSeat)
		}
		s.captionGrabs[w] = s
	}
	w.resumeInput()
	w.handler.Pointer(e)
}

func (s *inputSeat) directMove(d *directPointer) {
	s.flushPendingMotion(true)
	if w := d.window; w != nil && !w.closed && !w.hidden && w.handler != nil && !s.ffiTripped() &&
		s.pressedButtons == 0 && (s.directGrab == nil || s.directGrab == d) && !d.chromeOnly {
		w.resumeInput()
		w.handler.Pointer(s.directEvent(d, platform.PointerMove))
	}
}

func (s *inputSeat) directUp(d *directPointer, cancelled bool) {
	if s.directGrab != d {
		return
	}
	// Flush pointer motions received under directGrab before clearing it so
	// suppressed mouse moves cannot leak out as post-release events.
	s.flushPendingMotion(true)
	if s.directGrab != d {
		return
	}
	s.directGrab = nil
	w := d.window
	if w == nil || w.closed || w.handler == nil {
		return
	}
	if s.captionGrabs[w] == s {
		delete(s.captionGrabs, w)
	}
	e := s.directEvent(d, platform.PointerUp)
	w.pointerChrome(s.proxy, 0, e, platform.WindowRegionClient)
	if !d.chromeOnly {
		if cancelled {
			d.clicks = 0
			e = s.directEvent(d, platform.PointerCancel)
		}
		w.handler.Pointer(e)
	}
	d.chromeOnly = false
}

func (s *inputSeat) directLeave(d *directPointer) {
	s.flushPendingMotion(true)
	w := d.window
	d.window = nil
	if w != nil && !w.closed && w.handler != nil && !s.ffiTripped() && s.pressedButtons == 0 && s.directGrab == nil {
		w.handler.Pointer(s.directEvent(d, platform.PointerLeave))
	}
}

func (s *inputSeat) directEvent(d *directPointer, phase platform.PointerPhase) platform.PointerEvent {
	button := platform.PointerButtonNone
	var held platform.PointerButtons
	var clicks int
	switch phase {
	case platform.PointerDown:
		button = platform.PointerButtonPrimary
		held = platform.PointerButtonsPrimary
		clicks = d.clicks
	case platform.PointerUp:
		button = platform.PointerButtonPrimary
		clicks = d.clicks
	case platform.PointerMove:
		if s.directGrab == d {
			held = platform.PointerButtonsPrimary
		}
	}
	return platform.PointerEvent{
		Phase:     phase,
		Type:      d.typ,
		Primary:   true,
		PointerID: d.pointerID,
		X:         d.x,
		Y:         d.y,
		Button:    button,
		Buttons:   held,
		Clicks:    clicks,
		Mods:      s.mods,
		Time:      d.at,
	}
}

type tabletTool struct {
	directPointer
	downs   []uint32
	up      bool
	motion  bool
	leaving bool
}

func (s *inputSeat) bindTablet() {
	if s.p.tabletManager == 0 || s.tabletSeat != 0 {
		return
	}
	s.tabletSeat = s.p.create(s.p.tabletManager, 0, "zwp_tablet_seat_v2", 0, s.proxy)
	s.tabletObjects = make(map[uintptr]uint32)
	s.tabletTools = make(map[uintptr]*tabletTool)
	s.p.listen(s.tabletSeat, s.tabletSeatEvent)
}

func (s *inputSeat) tabletSeatEvent(op uint32, a []uintptr) {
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
				s.directUp(&tool.directPointer, true)
				s.directLeave(&tool.directPointer)
				delete(s.tabletTools, proxy)
				s.releaseTabletObject(proxy)
				return
			}
			s.tabletToolEvent(tool, op, a)
		})
	case 2: // pad_added
		s.tabletObjects[proxy] = 1
		s.watchTabletPad(proxy)
	}
}

func (s *inputSeat) watchTabletPad(proxy uintptr) {
	var groups []uintptr
	s.p.listen(proxy, func(op uint32, a []uintptr) {
		switch op {
		case 0: // group
			group := a[0]
			groups = append(groups, group)
			s.p.proxies[group] = struct{}{}
			s.tabletObjects[group] = 0
			s.p.listen(group, func(op uint32, a []uintptr) {
				if op == 1 || op == 2 { // unsupported ring/strip
					s.p.release(a[0], 1)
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
	s.p.release(proxy, s.tabletObjects[proxy])
	delete(s.tabletObjects, proxy)
}

func (s *inputSeat) tabletToolEvent(t *tabletTool, op uint32, a []uintptr) {
	d := &t.directPointer
	switch op {
	case 6: // proximity_in
		d.typ = platform.PointerPen
		d.pointerID = s.allocPointerID()
		d.window = s.p.windows[a[2]]
	case 7: // proximity_out
		t.leaving = true
	case 8: // down
		t.downs = append(t.downs, uint32(a[0]))
	case 9: // up
		t.up = true
	case 10: // motion
		d.x, d.y, t.motion = inputFixed(a[0]), inputFixed(a[1]), true
	case 18: // frame
		d.at = inputTime(uint32(a[0]))
		defer func() { d.at = time.Time{} }()
		if t.motion {
			s.directMove(d)
		}
		for _, serial := range t.downs {
			s.directDown(d, serial, uint32(a[0]))
		}
		if t.up {
			s.directUp(d, t.leaving)
		}
		if t.leaving {
			s.directUp(d, true)
			s.directLeave(d)
		}
		t.downs = t.downs[:0]
		t.up, t.motion, t.leaving = false, false, false
	}
}

func (s *inputSeat) closeTablet() {
	for _, tool := range s.tabletTools {
		s.directUp(&tool.directPointer, true)
		s.directLeave(&tool.directPointer)
	}
	for proxy := range s.tabletObjects {
		s.releaseTabletObject(proxy)
	}
	s.p.release(s.tabletSeat, 0)
	s.tabletSeat = 0
}

func (s *inputSeat) directWindowClosed(w *window) {
	if s.directGrab != nil && s.directGrab.window == w {
		s.directGrab = nil
	}
	s.touchPoint.windowClosed(w)
	for _, tool := range s.tabletTools {
		tool.windowClosed(w)
	}
}

func (d *directPointer) windowClosed(w *window) {
	if d.window == w {
		d.window = nil
	}
	if d.lastWindow == w {
		d.lastWindow = nil
		d.clicks = 0
	}
}
