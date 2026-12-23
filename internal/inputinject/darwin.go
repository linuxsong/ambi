//go:build darwin && !ios && (amd64 || arm64)

package inputinject

import (
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// ModPrimary is the platform's command modifier: Command on macOS, Control
// elsewhere.
const ModPrimary = ModMeta

type cgPoint struct{ X, Y float64 }

var mac struct {
	once sync.Once
	err  error

	trusted       func() bool
	createApp     func(pid int32) uintptr
	copyAttr      func(el, attr uintptr, value *uintptr) int32
	setAttr       func(el, attr, value uintptr) int32
	perform       func(el, action uintptr) int32
	valueGet      func(value uintptr, kind uint32, out unsafe.Pointer) bool
	windowID      func(el uintptr, id *uint32) int32 // _AXUIElementGetWindow, private
	release       func(uintptr)
	retain        func(uintptr) uintptr
	stringCreate  func(alloc uintptr, s string, encoding uint32) uintptr
	stringGet     func(s uintptr, buf []byte, n int, encoding uint32) bool
	arrayCount    func(arr uintptr) int
	arrayGet      func(arr uintptr, i int) uintptr
	boolValue     func(b uintptr) bool
	cfTrue        uintptr
	sourceCreate  func(state int32) uintptr
	mouseEvent    func(source uintptr, kind uint32, at cgPoint, button uint32) uintptr
	keyEvent      func(source uintptr, code uint16, down bool) uintptr
	scrollEvent   func(source uintptr, units, count uint32, w1, w2, w3 int32) uintptr
	setFlags      func(event uintptr, flags uint64)
	setField      func(event uintptr, field uint32, value int64)
	setLocation   func(event uintptr, at cgPoint)
	setUnicode    func(event uintptr, n uintptr, s *uint16)
	postToPid     func(pid int32, event uintptr)
	eventCreate   func(source uintptr) uintptr
	location      func(event uintptr) cgPoint
	warp          func(at cgPoint) int32
	setWindowLoc  func(event uintptr, at cgPoint) // CGEventSetWindowLocation, private
	attrNames     map[string]uintptr
	attrNamesLock sync.Mutex

	doubleClickInterval func() time.Duration
}

func loadMac() error {
	mac.once.Do(func() {
		as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			mac.err = err
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			mac.err = err
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			mac.err = err
			return
		}
		var getClass, registerName func(string) uintptr
		var msgDouble func(uintptr, uintptr) float64
		for _, f := range []struct {
			lib  uintptr
			name string
			fn   any
		}{
			{purego.RTLD_DEFAULT, "objc_getClass", &getClass},
			{purego.RTLD_DEFAULT, "sel_registerName", &registerName},
			{purego.RTLD_DEFAULT, "objc_msgSend", &msgDouble},
			{as, "AXIsProcessTrusted", &mac.trusted},
			{as, "AXUIElementCreateApplication", &mac.createApp},
			{as, "AXUIElementCopyAttributeValue", &mac.copyAttr},
			{as, "AXUIElementSetAttributeValue", &mac.setAttr},
			{as, "AXUIElementPerformAction", &mac.perform},
			{as, "AXValueGetValue", &mac.valueGet},
			{as, "CGEventSourceCreate", &mac.sourceCreate},
			{as, "CGEventCreateMouseEvent", &mac.mouseEvent},
			{as, "CGEventCreateKeyboardEvent", &mac.keyEvent},
			{as, "CGEventCreateScrollWheelEvent2", &mac.scrollEvent},
			{as, "CGEventSetFlags", &mac.setFlags},
			{as, "CGEventSetIntegerValueField", &mac.setField},
			{as, "CGEventSetLocation", &mac.setLocation},
			{as, "CGEventKeyboardSetUnicodeString", &mac.setUnicode},
			{as, "CGEventPostToPid", &mac.postToPid},
			{as, "CGEventCreate", &mac.eventCreate},
			{as, "CGEventGetLocation", &mac.location},
			{as, "CGWarpMouseCursorPosition", &mac.warp},
			{cf, "CFRelease", &mac.release},
			{cf, "CFRetain", &mac.retain},
			{cf, "CFStringCreateWithCString", &mac.stringCreate},
			{cf, "CFStringGetCString", &mac.stringGet},
			{cf, "CFArrayGetCount", &mac.arrayCount},
			{cf, "CFArrayGetValueAtIndex", &mac.arrayGet},
			{cf, "CFBooleanGetValue", &mac.boolValue},
		} {
			if _, err := purego.Dlsym(f.lib, f.name); err != nil {
				mac.err = fmt.Errorf("inputinject: %s: %w", f.name, err)
				return
			}
			purego.RegisterLibFunc(f.fn, f.lib, f.name)
		}
		event, interval := getClass("NSEvent"), registerName("doubleClickInterval")
		mac.doubleClickInterval = func() time.Duration {
			// Match the interval and bounds used by the Darwin platform.
			d := time.Duration(msgDouble(event, interval) * float64(time.Second))
			if d <= 0 {
				return 500 * time.Millisecond
			}
			return min(max(d, 100*time.Millisecond), 2*time.Second)
		}
		if _, err := purego.Dlsym(as, "_AXUIElementGetWindow"); err == nil {
			purego.RegisterLibFunc(&mac.windowID, as, "_AXUIElementGetWindow")
		}
		if _, err := purego.Dlsym(as, "CGEventSetWindowLocation"); err == nil {
			purego.RegisterLibFunc(&mac.setWindowLoc, as, "CGEventSetWindowLocation")
		}
		p, err := purego.Dlsym(cf, "kCFBooleanTrue")
		if err != nil {
			mac.err = err
			return
		}
		mac.cfTrue = **(**uintptr)(unsafe.Pointer(&p)) // p is the address of the kCFBooleanTrue variable
		mac.attrNames = map[string]uintptr{}
	})
	return mac.err
}

// cfString returns a CFString for s, kept for the life of the process
// (attribute names are few and fixed).
func cfString(s string) uintptr {
	mac.attrNamesLock.Lock()
	defer mac.attrNamesLock.Unlock()
	if v, ok := mac.attrNames[s]; ok {
		return v
	}
	const utf8 = 0x08000100
	v := mac.stringCreate(0, s, utf8)
	mac.attrNames[s] = v
	return v
}

// attr returns the retained value of attribute name of el, or 0.
func attr(el uintptr, name string) uintptr {
	var v uintptr
	if el == 0 || mac.copyAttr(el, cfString(name), &v) != 0 {
		return 0
	}
	return v
}

func attrText(el uintptr, name string) string {
	v := attr(el, name)
	if v == 0 {
		return ""
	}
	defer mac.release(v)
	var buf [512]byte
	if !mac.stringGet(v, buf[:], len(buf), 0x08000100) {
		return ""
	}
	for i := range buf {
		if buf[i] == 0 {
			return string(buf[:i])
		}
	}
	return string(buf[:])
}

func attrTrue(el uintptr, name string) bool {
	v := attr(el, name)
	if v == 0 {
		return false
	}
	defer mac.release(v)
	return v == mac.cfTrue || mac.boolValue(v)
}

type macWindow struct {
	pid    int32
	app    uintptr // AXUIElement of the application, retained
	win    uintptr // AXUIElement of the window, retained
	id     uint32  // CGWindowID, 0 if unknown
	source uintptr
	mods   Mods // modifiers held by KeyDown

	frame  Rect    // window frame read by the last content
	cursor cgPoint // real cursor position before the first hover move
	warped bool    // a hover move has moved the real cursor

	clicks          macClicks
	scrollRemainder cgPoint
}

func open(pid int, title string) (backend, error) {
	if err := loadMac(); err != nil {
		return nil, err
	}
	if !mac.trusted() {
		return nil, fmt.Errorf("%w: grant Accessibility to the process running the test", ErrNotTrusted)
	}
	app := mac.createApp(int32(pid))
	if app == 0 {
		return nil, ErrNoWindow
	}
	wins := attr(app, "AXWindows")
	if wins == 0 {
		mac.release(app)
		return nil, ErrNoWindow
	}
	defer mac.release(wins)
	for i := range mac.arrayCount(wins) {
		win := mac.arrayGet(wins, i)
		if attrText(win, "AXRole") != "AXWindow" || (title != "" && attrText(win, "AXTitle") != title) {
			continue
		}
		// The array owns win; retain it beyond the array.
		w := &macWindow{pid: int32(pid), app: app, win: mac.retain(win)}
		if mac.windowID != nil {
			mac.windowID(win, &w.id)
		}
		// A private source keeps the host's held modifiers out of the events.
		const privateState = -1
		w.source = mac.sourceCreate(privateState)
		if w.source == 0 {
			w.close()
			return nil, fmt.Errorf("inputinject: CGEventSourceCreate failed")
		}
		return w, nil
	}
	mac.release(app)
	return nil, ErrNoWindow
}

func (w *macWindow) close() {
	releaseModifiers(&w.mods, w.keySender(0))
	if w.warped {
		mac.warp(w.cursor)
	}
	for _, v := range []uintptr{w.source, w.win, w.app} {
		if v != 0 {
			mac.release(v)
		}
	}
	*w = macWindow{}
}

func (w *macWindow) content() (Rect, bool, error) {
	const pointType, sizeType = 1, 2 // kAXValueCGPointType, kAXValueCGSizeType
	var at cgPoint
	var size struct{ W, H float64 }
	pos, sz := attr(w.win, "AXPosition"), attr(w.win, "AXSize")
	if pos != 0 {
		defer mac.release(pos)
	}
	if sz != 0 {
		defer mac.release(sz)
	}
	if pos == 0 || sz == 0 || !mac.valueGet(pos, pointType, unsafe.Pointer(&at)) || !mac.valueGet(sz, sizeType, unsafe.Pointer(&size)) {
		return Rect{}, false, fmt.Errorf("inputinject: window frame unavailable")
	}
	w.frame = Rect{at.X, at.Y, size.W, size.H}
	return w.frame, true, nil
}

func (w *macWindow) closeWindow() error {
	b := attr(w.win, "AXCloseButton")
	if b == 0 {
		return fmt.Errorf("inputinject: the window has no close button")
	}
	defer mac.release(b)
	if code := mac.perform(b, cfString("AXPress")); code != 0 {
		return fmt.Errorf("inputinject: AXPress on the close button: AXError %d", code)
	}
	return nil
}

func (w *macWindow) activate() error {
	front := func() bool { return attrTrue(w.app, "AXFrontmost") && attrTrue(w.win, "AXMain") }
	deadline := time.Now().Add(2 * time.Second)
	for !front() {
		if time.Now().After(deadline) {
			return ErrNotFrontmost
		}
		mac.setAttr(w.app, cfString("AXFrontmost"), mac.cfTrue)
		mac.setAttr(w.win, cfString("AXMain"), mac.cfTrue)
		mac.perform(w.win, cfString("AXRaise"))
		time.Sleep(25 * time.Millisecond)
	}
	return nil
}

// CGEventType and CGEventField values.
const (
	cgLeftDown, cgLeftUp, cgRightDown, cgRightUp, cgMoved = 1, 2, 3, 4, 5
	cgLeftDragged, cgRightDragged                         = 6, 7
	cgOtherDown, cgOtherUp, cgOtherDragged                = 25, 26, 27

	fieldClickState       = 1
	fieldButtonNumber     = 3
	fieldWindowNumber     = 51 // undocumented: what AppKit reads as NSEvent.windowNumber
	fieldWindowUnder      = 91 // kCGMouseEventWindowUnderMousePointer
	fieldWindowThatCanUse = 92 // ...ThatCanHandleThisEvent
	fieldScrollPhase      = 99
	fieldMomentumPhase    = 123
)

func (w *macWindow) post(ev uintptr) error {
	return w.postWithMods(ev, w.mods)
}

func (w *macWindow) postWithMods(ev uintptr, mods Mods) error {
	if ev == 0 {
		return fmt.Errorf("inputinject: creating CGEvent failed")
	}
	mac.setFlags(ev, macFlags(mods))
	mac.postToPid(w.pid, ev)
	mac.release(ev)
	return nil
}

// pointer reports whether pointer events can reach the window without the
// real cursor: AppKit drops events posted to a process unless they carry
// the window number and the window-local location, which only the private
// CGEventSetWindowLocation sets (D1170).
func (w *macWindow) pointer() error {
	if mac.setWindowLoc == nil || w.id == 0 {
		return fmt.Errorf("%w: macOS pointer input needs the window number and CGEventSetWindowLocation", ErrUnsupported)
	}
	return nil
}

// postPointer posts pointer event ev at global point (x, y) to the window.
func (w *macWindow) postPointer(ev uintptr, x, y float64) error {
	if ev != 0 {
		for _, f := range [...]uint32{fieldWindowNumber, fieldWindowUnder, fieldWindowThatCanUse} {
			mac.setField(ev, f, int64(w.id))
		}
		// Relative to the frame's top left, title bar included.
		mac.setWindowLoc(ev, cgPoint{x - w.frame.X, y - w.frame.Y})
	}
	return w.post(ev)
}

// mouseEvent returns a new mouse event of kind with button b's number.
func (w *macWindow) mouseEvent(kind uint32, x, y float64, b Button) uintptr {
	ev := mac.mouseEvent(w.source, kind, cgPoint{x, y}, uint32(b))
	if ev != 0 {
		mac.setField(ev, fieldButtonNumber, int64(b))
	}
	return ev
}

func (w *macWindow) move(x, y float64, held []Button, hover bool) error {
	if err := w.pointer(); err != nil {
		return err
	}
	if len(held) == 0 {
		if !hover {
			return nil
		}
		// AppKit's tracking areas follow the real cursor: a move reaches
		// the window only while the cursor is over it.
		if err := w.warpCursor(x, y); err != nil {
			return err
		}
		return w.postPointer(w.mouseEvent(cgMoved, x, y, ButtonLeft), x, y)
	}
	kinds := [...]uint32{ButtonLeft: cgLeftDragged, ButtonRight: cgRightDragged, ButtonMiddle: cgOtherDragged}
	b := held[len(held)-1]
	if int(b) >= len(kinds) {
		return fmt.Errorf("%w: button %d", ErrUnsupported, b)
	}
	return w.postPointer(w.mouseEvent(kinds[b], x, y, b), x, y)
}

// warpCursor moves the real cursor to (x, y) without an event, after
// noting where it was for close.
func (w *macWindow) warpCursor(x, y float64) error {
	if !w.warped {
		ev := mac.eventCreate(0)
		if ev == 0 {
			return fmt.Errorf("inputinject: CGEventCreate failed")
		}
		w.cursor = mac.location(ev)
		mac.release(ev)
		w.warped = true
	}
	if code := mac.warp(cgPoint{x, y}); code != 0 {
		return fmt.Errorf("inputinject: CGWarpMouseCursorPosition: CGError %d", code)
	}
	return nil
}

type macClicks struct {
	last   time.Time
	at     cgPoint
	button Button
	count  int64
}

func (c *macClicks) state(at cgPoint, b Button, down bool, now time.Time, interval time.Duration) int64 {
	if !down {
		if b == c.button && c.count != 0 {
			return c.count
		}
		return 1
	}
	// Match the four-logical-pixel multi-click tolerance on X11.
	if b == c.button && now.Sub(c.last) <= interval && math.Abs(at.X-c.at.X) <= 4 && math.Abs(at.Y-c.at.Y) <= 4 {
		c.count++
	} else {
		c.count = 1
	}
	c.last, c.at, c.button = now, at, b
	return c.count
}

func (w *macWindow) button(x, y float64, b Button, down bool) error {
	if err := validateButton(b); err != nil {
		return err
	}
	if err := w.pointer(); err != nil {
		return err
	}
	kinds := [...][2]uint32{ButtonLeft: {cgLeftDown, cgLeftUp}, ButtonRight: {cgRightDown, cgRightUp}, ButtonMiddle: {cgOtherDown, cgOtherUp}}
	kind := kinds[b][1]
	if down {
		kind = kinds[b][0]
	}
	ev := w.mouseEvent(kind, x, y, b)
	if ev != 0 {
		count := w.clicks.state(cgPoint{x, y}, b, down, time.Now(), mac.doubleClickInterval())
		mac.setField(ev, fieldClickState, count)
	}
	return w.postPointer(ev, x, y)
}

func (w *macWindow) wheel(x, y float64, dx, dy int) error {
	if err := w.pointer(); err != nil {
		return err
	}
	const lineUnits = 1
	// CG wheel counts are positive toward scrolling up and left.
	ev := mac.scrollEvent(w.source, lineUnits, 2, int32(-dy), int32(-dx), 0)
	if ev != 0 {
		mac.setLocation(ev, cgPoint{x, y})
	}
	return w.postPointer(ev, x, y)
}

// Carry both fractional axes within a gesture. Round ties to even so a
// zero delta cannot turn an exact half-pixel remainder into motion.
func (w *macWindow) scrollPixels(dx, dy float64, phase Phase) (int32, int32) {
	if phase != PhaseBegin && phase != PhaseMomentumBegin {
		dx += w.scrollRemainder.X
		dy += w.scrollRemainder.Y
	}
	x, y := math.RoundToEven(dx), math.RoundToEven(dy)
	w.scrollRemainder = cgPoint{dx - x, dy - y}
	if phase == PhaseEnd || phase == PhaseMomentumEnd {
		w.scrollRemainder = cgPoint{}
	}
	return int32(x), int32(y)
}

func (w *macWindow) scroll(x, y, dx, dy float64, phase Phase) error {
	if err := validatePhase(phase); err != nil {
		return err
	}
	if err := w.pointer(); err != nil {
		return err
	}
	const pixelUnits = 0
	px, py := w.scrollPixels(dx, dy, phase)
	ev := mac.scrollEvent(w.source, pixelUnits, 2, -py, -px, 0)
	if ev == 0 {
		return w.post(ev)
	}
	mac.setLocation(ev, cgPoint{x, y})
	// kCGScrollPhase* and kCGMomentumScrollPhase* values.
	scroll := [...]int64{PhaseBegin: 1, PhaseChange: 2, PhaseEnd: 4}
	momentum := [...]int64{PhaseMomentumBegin: 1, PhaseMomentum: 2, PhaseMomentumEnd: 3}
	if int(phase) < len(scroll) {
		mac.setField(ev, fieldScrollPhase, scroll[phase])
	} else {
		mac.setField(ev, fieldMomentumPhase, momentum[phase])
	}
	return w.postPointer(ev, x, y)
}

// macKeys are virtual key codes (kVK_*) of the named keys.
var macKeys = [keyNamed]uint16{KeyTab: 48, KeyReturn: 36, KeyEscape: 53, KeyBackspace: 51, KeyDelete: 117,
	KeySpace: 49, KeyLeft: 123, KeyRight: 124, KeyUp: 126, KeyDown: 125, KeyHome: 115, KeyEnd: 119,
	KeyPageUp: 116, KeyPageDown: 121, KeyF10: 109}

// macChars are the ANSI virtual key codes of letters, digits and space.
var macChars = map[rune]uint16{
	'a': 0, 's': 1, 'd': 2, 'f': 3, 'h': 4, 'g': 5, 'z': 6, 'x': 7, 'c': 8, 'v': 9, 'b': 11, 'q': 12,
	'w': 13, 'e': 14, 'r': 15, 'y': 16, 't': 17, '1': 18, '2': 19, '3': 20, '4': 21, '6': 22, '5': 23,
	'9': 25, '7': 26, '8': 28, '0': 29, 'o': 31, 'u': 32, 'i': 34, 'p': 35, 'l': 37, 'j': 38, 'k': 40,
	'n': 45, 'm': 46, ' ': 49,
}

// modifier key codes: Shift, Control, Option, Command (left keys).
var macModKeys = [...]uint16{ModShift: 56, ModControl: 59, ModAlt: 58, ModMeta: 55}

func macFlags(m Mods) uint64 {
	var f uint64
	for _, b := range [...]struct {
		mod  Mods
		flag uint64
	}{{ModShift, 1 << 17}, {ModControl, 1 << 18}, {ModAlt, 1 << 19}, {ModMeta, 1 << 20}} {
		if m&b.mod != 0 {
			f |= b.flag
		}
	}
	return f
}

func macCode(k Key) (uint16, bool) {
	if k < keyNamed {
		return macKeys[k], k != 0
	}
	c, ok := macChars[rune(k)]
	return c, ok && Char(rune(k)) == k
}

func (w *macWindow) key(k Key, mods Mods, down bool) error {
	code, ok := macCode(k)
	if !ok {
		return fmt.Errorf("%w: key %v", ErrUnsupported, k)
	}
	return chord(&w.mods, mods, down, w.keySender(code))
}

func (w *macWindow) keySender(code uint16) sendKeys {
	return func(keys []Mods, down bool) (int, error) {
		flags := w.mods
		for i, m := range keys {
			c := code
			if m != 0 {
				c = macModKeys[m]
			}
			if down {
				flags |= m
			} else {
				flags &^= m
			}
			if err := w.postWithMods(mac.keyEvent(w.source, c, down), flags); err != nil {
				return i, err
			}
		}
		return len(keys), nil
	}
}

// text types r with the key that has it on an ANSI keyboard (or key 0),
// and sets the character explicitly so that the input source does not
// matter.
func (w *macWindow) text(r rune) error {
	lower := r
	shift := false
	if r >= 'A' && r <= 'Z' {
		lower, shift = r-'A'+'a', true
	}
	code := macChars[lower]
	units := utf16Units(r)
	flags := w.mods
	if shift {
		flags |= ModShift
	}
	// Create both events before posting either so a failed allocation
	// cannot leave a character key down.
	down := mac.keyEvent(w.source, code, true)
	if down == 0 {
		return w.post(0)
	}
	up := mac.keyEvent(w.source, code, false)
	if up == 0 {
		mac.release(down)
		return w.post(0)
	}
	for _, ev := range []uintptr{down, up} {
		mac.setUnicode(ev, uintptr(len(units)), &units[0])
		_ = w.postWithMods(ev, flags)
	}
	return nil
}
