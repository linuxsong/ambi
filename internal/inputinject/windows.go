//go:build windows

package inputinject

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ModPrimary is the platform's command modifier: Command on macOS, Control
// elsewhere.
const ModPrimary = ModControl

var (
	user32                        = windows.NewLazySystemDLL("user32.dll")
	procSendInput                 = user32.NewProc("SendInput")
	procMapVirtualKeyW            = user32.NewProc("MapVirtualKeyW")
	procGetSystemMetrics          = user32.NewProc("GetSystemMetrics")
	procGetCursorPos              = user32.NewProc("GetCursorPos")
	procSetCursorPos              = user32.NewProc("SetCursorPos")
	procEnumWindows               = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId  = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible           = user32.NewProc("IsWindowVisible")
	procGetWindowTextW            = user32.NewProc("GetWindowTextW")
	procGetClientRect             = user32.NewProc("GetClientRect")
	procClientToScreen            = user32.NewProc("ClientToScreen")
	procGetForegroundWindow       = user32.NewProc("GetForegroundWindow")
	procSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	procPostMessageW              = user32.NewProc("PostMessageW")
	procSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetThreadDpiAwarenessCtx  = user32.NewProc("GetThreadDpiAwarenessContext")
	procGetDpiAwareness           = user32.NewProc("GetAwarenessFromDpiAwarenessContext")
)

// Keep pointer arguments stable across stack growth and callbacks, just as
// LazyProc.Call does for conversions made directly at its call site.
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) uintptr {
	r, _, _ := p.Call(args...)
	return r
}

// INPUT type and KEYBDINPUT/MOUSEINPUT flags.
const (
	inputMouse    = 0
	inputKeyboard = 1

	keyExtended = 0x1
	keyUp       = 0x2
	keyUnicode  = 0x4

	MouseMove        = 0x0001
	MouseLeftDown    = 0x0002
	MouseLeftUp      = 0x0004
	MouseRightDown   = 0x0008
	MouseRightUp     = 0x0010
	MouseMiddleDown  = 0x0020
	MouseMiddleUp    = 0x0040
	MouseWheel       = 0x0800
	MouseHWheel      = 0x1000
	MouseVirtualDesk = 0x4000
	MouseAbsolute    = 0x8000

	// WheelDelta is one notch of a mouse wheel (WHEEL_DELTA).
	WheelDelta = 120

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
	mapvkVKToVSC      = 0
)

// Virtual-key codes used by the named keys and modifiers.
const (
	VKBack     = 0x08
	VKTab      = 0x09
	VKReturn   = 0x0d
	VKShift    = 0x10
	VKControl  = 0x11
	VKMenu     = 0x12
	VKEscape   = 0x1b
	VKSpace    = 0x20
	VKPrior    = 0x21
	VKNext     = 0x22
	VKEnd      = 0x23
	VKHome     = 0x24
	VKLeft     = 0x25
	VKUp       = 0x26
	VKRight    = 0x27
	VKDown     = 0x28
	VKInsert   = 0x2d
	VKDelete   = 0x2e
	VKLWin     = 0x5b
	VKRWin     = 0x5c
	VKApps     = 0x5d
	VKDivide   = 0x6f
	VKF10      = 0x79
	VKLShift   = 0xa0
	VKLControl = 0xa2
	VKRControl = 0xa3
	VKLMenu    = 0xa4
	VKRMenu    = 0xa5
)

// Input is INPUT: a type and a union whose largest member is MOUSEINPUT
// (40 bytes in all on 64-bit Windows, 28 on 32-bit).
type Input struct {
	kind uint32
	data mouseInput
}

type mouseInput struct {
	dx, dy                 int32
	mouseData, flags, time uint32
	extra                  uintptr
}

type keyboardInput struct {
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
}

// extendedKeys are sent with KEYEVENTF_EXTENDEDKEY, as a keyboard sends
// them; without it the arrows would be keypad keys.
var extendedKeys = map[uint16]bool{
	VKPrior: true, VKNext: true, VKEnd: true, VKHome: true, VKLeft: true, VKUp: true, VKRight: true, VKDown: true,
	VKInsert: true, VKDelete: true, VKRMenu: true, VKRControl: true, VKLWin: true, VKRWin: true, VKApps: true,
	VKDivide: true,
}

// KeyInput is a key press or release of virtual key vk with its scan code.
func KeyInput(vk uint16, down bool) Input {
	scan := uint16(call(procMapVirtualKeyW, uintptr(vk), mapvkVKToVSC))
	var flags uint32
	if extendedKeys[vk] {
		flags |= keyExtended
	}
	if !down {
		flags |= keyUp
	}
	r := Input{kind: inputKeyboard}
	*(*keyboardInput)(unsafe.Pointer(&r.data)) = keyboardInput{vk: vk, scan: scan, flags: flags}
	return r
}

// UnicodeInput is a KEYEVENTF_UNICODE press or release of UTF-16 unit u,
// as on-screen keyboards and automation tools type.
func UnicodeInput(u uint16, down bool) Input {
	flags := uint32(keyUnicode)
	if !down {
		flags |= keyUp
	}
	r := Input{kind: inputKeyboard}
	*(*keyboardInput)(unsafe.Pointer(&r.data)) = keyboardInput{scan: u, flags: flags}
	return r
}

// MouseInput is a mouse event with MOUSEEVENTF flags and mouseData (wheel
// delta or X button).
func MouseInput(flags uint32, data int32) Input {
	r := Input{kind: inputMouse}
	r.data = mouseInput{mouseData: uint32(data), flags: flags}
	return r
}

func moveInputFor(x, y, x0, y0, cx, cy int32) (Input, error) {
	if cx <= 0 || cy <= 0 {
		return Input{}, fmt.Errorf("%w: invalid virtual screen size %dx%d", ErrUnsupported, cx, cy)
	}
	norm := func(v, origin, size int32) int32 {
		return int32((int64(v-origin)*65536 + int64(size) - 1) / int64(size))
	}
	return Input{
		kind: inputMouse,
		data: mouseInput{
			dx:    norm(x, x0, cx),
			dy:    norm(y, y0, cy),
			flags: MouseMove | MouseAbsolute | MouseVirtualDesk,
		},
	}, nil
}

func virtualScreenMoveInput(x, y int32) (Input, error) {
	metric := func(i uintptr) int32 { return int32(call(procGetSystemMetrics, i)) }
	return moveInputFor(x, y, metric(smXVirtualScreen), metric(smYVirtualScreen), metric(smCXVirtualScreen), metric(smCYVirtualScreen))
}

// MoveInput is an absolute move to screen pixel (x, y) of the virtual
// screen. Absolute coordinates are 0..65535 across the virtual screen; a
// coordinate maps to pixel floor(c*size/65536), so it rounds up.
// If the virtual screen metrics are invalid, it returns a zero Input.
func MoveInput(x, y int32) Input {
	in, err := virtualScreenMoveInput(x, y)
	if err != nil {
		return Input{}
	}
	return in
}

// Send injects the records in one SendInput call, so no other input comes
// between them.
func Send(in ...Input) error {
	n, err := sendInput(in)
	if err != nil && n > 0 {
		// Never replay a press. Undo only unmatched downs in the accepted prefix.
		for _, up := range slices.Backward(pendingReleases(in[:n])) {
			_, releaseErr := sendInput([]Input{up})
			err = errors.Join(err, releaseErr)
		}
	}
	return err
}

func pendingReleases(in []Input) []Input {
	var pending []Input
	record := func(up Input, down bool) {
		i := slices.Index(pending, up)
		if down && i < 0 {
			pending = append(pending, up)
		} else if !down && i >= 0 {
			pending = slices.Delete(pending, i, i+1)
		}
	}
	for _, r := range in {
		if r.kind == inputKeyboard {
			k := (*keyboardInput)(unsafe.Pointer(&r.data))
			down := k.flags&keyUp == 0
			k.flags |= keyUp
			record(r, down)
			continue
		}
		// Each button-up flag is the bit following its down flag.
		for _, flag := range []uint32{MouseLeftDown, MouseRightDown, MouseMiddleDown, 0x0080 /* X button */} {
			if r.data.flags&flag != 0 {
				record(MouseInput(flag<<1, int32(r.data.mouseData)), true)
			}
			if r.data.flags&(flag<<1) != 0 {
				record(MouseInput(flag<<1, int32(r.data.mouseData)), false)
			}
		}
	}
	return pending
}

func sendInput(in []Input) (int, error) {
	if len(in) == 0 {
		return 0, nil
	}
	n, _, err := procSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	if int(n) != len(in) {
		return int(n), fmt.Errorf("%w: SendInput injected %d of %d events (is the desktop locked?): %v", ErrNotTrusted, n, len(in), err)
	}
	return int(n), nil
}

// MoveTo moves the pointer to screen pixel (x, y) like a mouse would: the
// window under it, or the window with the capture, gets the moves. If
// pointer acceleration or rounding misses the pixel, it puts the pointer
// in place with SetCursorPos and reports the miss.
func MoveTo(x, y int32) (missed bool, err error) {
	in, err := virtualScreenMoveInput(x, y)
	if err != nil {
		return false, err
	}
	if err := Send(in); err != nil {
		return false, err
	}
	var got struct{ x, y int32 }
	for range 20 {
		if call(procGetCursorPos, uintptr(unsafe.Pointer(&got))) != 0 && got.x == x && got.y == y {
			return false, nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	if call(procSetCursorPos, uintptr(x), uintptr(y)) == 0 {
		return true, fmt.Errorf("inputinject: SetCursorPos(%d, %d) failed", x, y)
	}
	return true, nil
}

// ---- Driver backend ----

var (
	enumLock   sync.Mutex
	enumFound  []uintptr
	enumPID    uint32
	enumCB     uintptr
	enumCBOnce sync.Once
)

type winWindow struct {
	hwnd uintptr
	mods Mods
}

var setProcessDPI = sync.OnceValue(func() error {
	if err := procSetProcessDpiAwarenessCtx.Find(); err != nil {
		return err
	}
	const perMonitorAwareV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	if ok, _, err := procSetProcessDpiAwarenessCtx.Call(perMonitorAwareV2); ok == 0 {
		return err
	}
	return nil
})

// A manifest or an earlier call can already have set the process default.
// Both per-monitor modes give the caller physical screen coordinates.
func checkDPIAwareness(setErr error, awareness int32) error {
	if setErr != nil && setErr != windows.ERROR_ACCESS_DENIED {
		return fmt.Errorf("%w: SetProcessDpiAwarenessContext: %v", ErrUnsupported, setErr)
	}
	const perMonitorAware = 2 // DPI_AWARENESS_PER_MONITOR_AWARE
	if awareness != perMonitorAware {
		return fmt.Errorf("%w: need per-monitor DPI awareness, got %d", ErrUnsupported, awareness)
	}
	return nil
}

// Threads can override the process default. Keep the goroutine on the
// checked thread while reading window geometry or virtual screen metrics.
func requirePerMonitorDPI() error {
	setErr := setProcessDPI()
	for _, p := range []*windows.LazyProc{procGetThreadDpiAwarenessCtx, procGetDpiAwareness} {
		if err := p.Find(); err != nil {
			return fmt.Errorf("%w: %v", ErrUnsupported, err)
		}
	}
	ctx := call(procGetThreadDpiAwarenessCtx)
	return checkDPIAwareness(setErr, int32(call(procGetDpiAwareness, ctx)))
}

func open(pid int, title string) (backend, error) {
	if err := requirePerMonitorDPI(); err != nil {
		return nil, err
	}
	enumCBOnce.Do(func() {
		enumCB = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
			var owner uint32
			call(procGetWindowThreadProcessId, hwnd, uintptr(unsafe.Pointer(&owner)))
			if owner == enumPID && call(procIsWindowVisible, hwnd) != 0 {
				enumFound = append(enumFound, hwnd)
			}
			return 1
		})
	})
	enumLock.Lock()
	enumPID, enumFound = uint32(pid), nil
	call(procEnumWindows, enumCB, 0)
	found := enumFound
	enumFound = nil
	enumLock.Unlock()
	for _, hwnd := range found {
		if title == "" || windowText(hwnd) == title {
			return &winWindow{hwnd: hwnd}, nil
		}
	}
	return nil, ErrNoWindow
}

func windowText(hwnd uintptr) string {
	var buf [256]uint16
	n := call(procGetWindowTextW, hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

func (w *winWindow) close() {
	releaseModifiers(&w.mods, winKeySender(0))
}

func (w *winWindow) closeWindow() error {
	const wmClose = 0x0010
	if call(procPostMessageW, w.hwnd, wmClose, 0, 0) == 0 {
		return fmt.Errorf("inputinject: PostMessage WM_CLOSE failed")
	}
	return nil
}

func (w *winWindow) content() (Rect, bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := requirePerMonitorDPI(); err != nil {
		return Rect{}, false, err
	}
	var r struct{ left, top, right, bottom int32 }
	if call(procGetClientRect, w.hwnd, uintptr(unsafe.Pointer(&r))) == 0 {
		return Rect{}, false, fmt.Errorf("inputinject: GetClientRect failed")
	}
	p := struct{ x, y int32 }{}
	if call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&p))) == 0 {
		return Rect{}, false, fmt.Errorf("inputinject: ClientToScreen failed")
	}
	return Rect{float64(p.x), float64(p.y), float64(r.right - r.left), float64(r.bottom - r.top)}, false, nil
}

// activate brings the window to the foreground. Windows lets a process
// take the foreground only right after input, so it holds Alt meanwhile.
func (w *winWindow) activate() error {
	front := func() bool { return call(procGetForegroundWindow) == w.hwnd }
	deadline := time.Now().Add(5 * time.Second)
	for !front() {
		if time.Now().After(deadline) {
			return ErrNotFrontmost
		}
		pressAlt := w.mods&ModAlt == 0
		if pressAlt {
			if err := Send(KeyInput(VKLMenu, true)); err != nil {
				return err
			}
			w.mods |= ModAlt
		}
		call(procSetForegroundWindow, w.hwnd)
		if pressAlt {
			if err := releaseKeys(&w.mods, []Mods{ModAlt}, winKeySender(0)); err != nil {
				return errors.Join(err, releaseKeys(&w.mods, []Mods{ModAlt}, winKeySender(0)))
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

func (w *winWindow) move(x, y float64, _ []Button, _ bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := requirePerMonitorDPI(); err != nil {
		return err
	}
	_, err := MoveTo(int32(x), int32(y))
	return err
}

var winButtonFlags = [...][2]uint32{
	ButtonLeft:   {MouseLeftDown, MouseLeftUp},
	ButtonRight:  {MouseRightDown, MouseRightUp},
	ButtonMiddle: {MouseMiddleDown, MouseMiddleUp},
}

func (w *winWindow) button(_, _ float64, b Button, down bool) error {
	if err := validateButton(b); err != nil {
		return err
	}
	flags := winButtonFlags[b]
	if down {
		return Send(MouseInput(flags[0], 0))
	}
	return Send(MouseInput(flags[1], 0))
}

func (w *winWindow) wheel(_, _ float64, dx, dy int) error {
	var in []Input
	if dy != 0 {
		// A positive WM_MOUSEWHEEL delta turns the wheel away from the user.
		in = append(in, MouseInput(MouseWheel, int32(-dy*WheelDelta)))
	}
	if dx != 0 {
		in = append(in, MouseInput(MouseHWheel, int32(dx*WheelDelta)))
	}
	return Send(in...)
}

func (w *winWindow) scroll(_, _, _, _ float64, _ Phase) error {
	return fmt.Errorf("%w: Windows has no precise scroll input", ErrUnsupported)
}

var winKeys = [keyNamed]uint16{KeyTab: VKTab, KeyReturn: VKReturn, KeyEscape: VKEscape, KeyBackspace: VKBack,
	KeyDelete: VKDelete, KeySpace: VKSpace, KeyLeft: VKLeft, KeyRight: VKRight, KeyUp: VKUp, KeyDown: VKDown,
	KeyHome: VKHome, KeyEnd: VKEnd, KeyPageUp: VKPrior, KeyPageDown: VKNext, KeyF10: VKF10}

var winModKeys = [...]uint16{ModShift: VKLShift, ModControl: VKLControl, ModAlt: VKLMenu, ModMeta: VKLWin}

func winVK(k Key) (uint16, bool) {
	if k < keyNamed {
		return winKeys[k], k != 0
	}
	if Char(rune(k)) != k {
		return 0, false
	}
	if k >= 'a' && k <= 'z' {
		return uint16(k - 'a' + 'A'), true
	}
	return uint16(k), true // '0'..'9' are their own virtual keys
}

func (w *winWindow) key(k Key, mods Mods, down bool) error {
	vk, ok := winVK(k)
	if !ok {
		return fmt.Errorf("%w: key %v", ErrUnsupported, k)
	}
	return chord(&w.mods, mods, down, winKeySender(vk))
}

func winKeySender(vk uint16) sendKeys {
	return func(keys []Mods, down bool) (int, error) {
		in := make([]Input, len(keys))
		for i, m := range keys {
			code := vk
			if m != 0 {
				code = winModKeys[m]
			}
			in[i] = KeyInput(code, down)
		}
		return sendInput(in)
	}
}

func (w *winWindow) text(r rune) error {
	var in []Input
	for _, u := range utf16.AppendRune(nil, r) {
		in = append(in, UnicodeInput(u, true), UnicodeInput(u, false))
	}
	return Send(in...)
}
