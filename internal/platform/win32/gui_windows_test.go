//go:build windows

package win32

import (
	"fmt"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/linuxsong/ambi/internal/inputinject"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
	"golang.org/x/sys/windows"
)

// GUI tests open real windows on the interactive desktop and drive them
// like a user: SetCursorPos and SendInput move the pointer, click and type.
// They also switch the keyboard layout of the process and write the
// clipboard, so they run only with AMBI_GUI_TESTS=1 (scripts/windows/
// vm-test.sh sets it in its throwaway virtual machine).
func requireGUI(t *testing.T) {
	t.Helper()
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows and send them input")
	}
}

// Functions and constants only the tests use.
var (
	procGetCursor           = user32.NewProc("GetCursor")
	procGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	procGetWindowTextW      = user32.NewProc("GetWindowTextW")
	procLoadKeyboardLayoutW = user32.NewProc("LoadKeyboardLayoutW")
)

const (
	klfActivate           = 0x1
	klfSetForProcess      = 0x100
	guiInMenuMode         = 0x4
	guiSystemMenuMode     = 0x8
	endSessionLogoff      = 0x80000000
	spiGetDragFullWindows = 0x0026
	spiSetDragFullWindows = 0x0025

	vkB      = 'B'
	vkC      = 'C'
	vkF5     = vkF1 + 4
	vkOEM1   = 0xba // ";" on the US layout
	layoutUS = "00000409"
	layoutDE = "00000407" // German, with AltGr
)

// ---- Recording ----

type recordedFrame struct {
	platform.FrameInfo
	received time.Time
}

// recorder is a platform.Handler that records what it receives. Its
// fields are touched on the UI thread (tests read them through harness.do).
type recorder struct {
	w             *window // when set, frames delivered inside WM_SIZE are counted
	frames        []recordedFrame
	syncFrames    int // frames delivered right after Resized, inside the resize loop
	resized       [][3]float32
	pointers      []platform.PointerEvent
	scrolls       []platform.ScrollEvent
	keys          []platform.KeyEvent
	texts         []string
	focus         []bool
	log           []string // preedits, texts, presses and focus changes in order
	visibility    []bool
	closeRequests int
	closed        int
	allowClose    bool
	consume       map[string]bool
	onFrame       func()
	onResized     func()
	onClosed      func()
	// textState and textRect answer TextState and TextRect when set.
	textState *platform.TextState
	textRect  func(start, end int) (x, y, height float32, ok bool)

	titleBarChanges int
	stateChanges    int
	moves           int
	regionAt        func(x, y float32) platform.WindowRegion
}

func (r *recorder) Frame(info platform.FrameInfo) {
	r.frames = append(r.frames, recordedFrame{FrameInfo: info, received: time.Now()})
	// A frame tick clears frameArmed before delivering; the frame that
	// resized delivers itself after Resized asked for one finds it set.
	if r.w != nil && r.w.inSizeMove && r.w.p.frameArmed {
		r.syncFrames++
	}
	if r.onFrame != nil {
		r.onFrame()
	}
}

func (r *recorder) Resized(w, h, s float32) {
	r.resized = append(r.resized, [3]float32{w, h, s})
	if r.onResized != nil {
		r.onResized()
	}
}

func (r *recorder) StateChanged()    { r.stateChanges++ }
func (r *recorder) Moved()           { r.moves++ }
func (r *recorder) TitleBarChanged() { r.titleBarChanges++ }

func (r *recorder) WindowRegionAt(x, y float32) platform.WindowRegion {
	if r.regionAt != nil {
		return r.regionAt(x, y)
	}
	return platform.WindowRegionClient
}

func (r *recorder) Pointer(e platform.PointerEvent) {
	if e.Phase == platform.PointerDown {
		r.log = append(r.log, "down")
	}
	r.pointers = append(r.pointers, e)
}
func (r *recorder) Scroll(e platform.ScrollEvent) { r.scrolls = append(r.scrolls, e) }
func (r *recorder) Key(e platform.KeyEvent) bool {
	note("Key %s", keyLog([]platform.KeyEvent{e})[0])
	r.keys = append(r.keys, e)
	return r.consume[e.Key]
}
func (r *recorder) Text(s string) {
	note("Text %q", s)
	r.texts = append(r.texts, s)
	r.log = append(r.log, fmt.Sprintf("text %q", s))
}
func (r *recorder) Preedit(e platform.PreeditEvent) {
	note("Preedit %q %d", e.Text, e.SelEnd)
	r.log = append(r.log, fmt.Sprintf("preedit %q %d", e.Text, e.SelEnd))
}
func (r *recorder) IMECommit(e platform.IMECommitEvent) {
	note("IMECommit %q next=%t", e.Text, e.HasNextPreedit)
	if e.Text != "" {
		r.texts = append(r.texts, e.Text)
	}
	r.log = append(r.log, fmt.Sprintf("imecommit %q", e.Text))
	if e.HasNextPreedit {
		r.log = append(r.log, fmt.Sprintf("preedit %q %d", e.NextPreedit.Text, e.NextPreedit.SelEnd))
	}
}
func (r *recorder) FocusChanged(f bool) {
	note("FocusChanged %v", f)
	r.focus = append(r.focus, f)
	r.log = append(r.log, fmt.Sprintf("focus %v", f))
}
func (r *recorder) VisibilityChanged(v bool)     { r.visibility = append(r.visibility, v) }
func (r *recorder) CloseRequested() bool         { r.closeRequests++; return r.allowClose }
func (r *recorder) AXAction(string, string)      {}
func (r *recorder) ReplaceText(int, int, string) {}
func (r *recorder) SelectText(int, int)          {}
func (r *recorder) TextState() (platform.TextState, bool) {
	if r.textState == nil {
		return platform.TextState{}, false
	}
	return *r.textState, true
}
func (r *recorder) TextRect(start, end int) (x, y, w, h float32, ok bool) {
	if r.textRect == nil {
		return 0, 0, 0, 0, false
	}
	x, y, h, ok = r.textRect(start, end)
	return x, y, 0, h, ok
}
func (r *recorder) TextIndexAt(float32, float32) int { return -1 }
func (r *recorder) TextStateFor(session uint64) (platform.TextState, bool) {
	if session == 0 {
		return platform.TextState{}, false
	}
	return r.TextState()
}
func (r *recorder) TextRectFor(session uint64, start, end int) (x, y, w, h float32, ok bool) {
	if session == 0 {
		return 0, 0, 0, 0, false
	}
	return r.TextRect(start, end)
}
func (r *recorder) TextIndexAtFor(session uint64, x, y float32) int {
	if session == 0 {
		return -1
	}
	return r.TextIndexAt(x, y)
}
func (r *recorder) HostEvent(string, any) {}
func (r *recorder) Closed() {
	r.closed++
	if r.onClosed != nil {
		r.onClosed()
	}
}

// keyLog writes key events as "+S-a\"A\"" (press, Shift, key a, text "A")
// and "-a" (release).
func keyLog(keys []platform.KeyEvent) []string {
	var out []string
	for _, e := range keys {
		var b strings.Builder
		if e.Down {
			b.WriteByte('+')
		} else {
			b.WriteByte('-')
		}
		for _, m := range []struct {
			mod  platform.Modifiers
			name string
		}{{platform.ModShift, "S-"}, {platform.ModCtrl, "C-"}, {platform.ModAlt, "A-"}, {platform.ModCmd, "W-"}} {
			if e.Mods&m.mod != 0 {
				b.WriteString(m.name)
			}
		}
		b.WriteString(e.Key)
		if e.Text != "" {
			fmt.Fprintf(&b, "%q", e.Text)
		}
		if e.Repeat {
			b.WriteString(" repeat")
		}
		out = append(out, b.String())
	}
	return out
}

// buttonLog writes presses, releases, and cancels as "down1x2" / "cancel0x0".
func buttonLog(events []platform.PointerEvent) []string {
	var out []string
	for _, e := range events {
		switch e.Phase {
		case platform.PointerDown:
			out = append(out, fmt.Sprintf("down%dx%d", e.Button, e.Clicks))
		case platform.PointerUp:
			out = append(out, fmt.Sprintf("up%dx%d", e.Button, e.Clicks))
		case platform.PointerCancel:
			out = append(out, fmt.Sprintf("cancel%dx%d", e.Button, e.Clicks))
		}
	}
	return out
}

func lastPointer(r *recorder) platform.PointerEvent {
	if len(r.pointers) == 0 {
		return platform.PointerEvent{}
	}
	return r.pointers[len(r.pointers)-1]
}

func near(a, b float32) bool { return a-b <= 1 && b-a <= 1 }

// appRecorder is a platform.AppHandler that logs its calls.
type appRecorder struct{ log *[]string }

func (a appRecorder) QuitRequested()            { *a.log = append(*a.log, "quit requested") }
func (a appRecorder) Terminate()                { *a.log = append(*a.log, "terminate") }
func (a appRecorder) Reopen(bool) bool          { return false }
func (a appRecorder) TrayAvailableChanged(bool) {}

// ---- Harness ----

// harness runs a platform on the test goroutine (the UI thread) while a
// script goroutine drives it through Post and the system's input.
type harness struct {
	t *testing.T
	p *plat
}

func runHarness(t *testing.T, script func(h *harness)) *plat {
	t.Helper()
	requireGUI(t)
	pl, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*plat)
	h := &harness{t: t, p: p}
	// The trace hooks the thread Run will use.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer startTrace(t)()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer p.Quit()
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("script panic: %v\n%s", r, debug.Stack())
			}
		}()
		script(h)
	}()
	watchdog := time.AfterFunc(2*time.Minute, func() {
		t.Errorf("watchdog: test did not finish")
		p.Quit()
	})
	defer watchdog.Stop()
	if err := p.Run(nil); err != nil {
		t.Error(err)
	}
	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Errorf("script still running a minute after Run returned")
	}
	return p
}

// fatalf fails the test from the script goroutine.
func (h *harness) fatalf(format string, args ...any) {
	h.t.Helper()
	h.t.Errorf(format, args...)
	runtime.Goexit()
}

// do runs fn on the UI thread and waits for it.
func (h *harness) do(fn func()) {
	h.t.Helper()
	done := make(chan struct{})
	h.p.Post(func() { defer close(done); fn() })
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		h.fatalf("UI thread did not run a posted function")
	}
}

// poll reports whether cond, checked on the UI thread, became true within d.
func (h *harness) poll(d time.Duration, cond func() bool) bool {
	h.t.Helper()
	deadline := time.Now().Add(d)
	for {
		var ok bool
		h.do(func() { ok = cond() })
		if ok {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitFor polls cond on the UI thread; on timeout it fails with the
// optional dump of the recorded state.
func (h *harness) waitFor(what string, cond func() bool, dump ...func() string) {
	h.t.Helper()
	if h.poll(20*time.Second, cond) {
		return
	}
	state := ""
	for _, d := range dump {
		h.do(func() { state += "\n" + d() })
	}
	h.fatalf("timed out waiting for %s%s", what, state)
}

func (h *harness) open(opts platform.WindowOptions, r *recorder) *window {
	h.t.Helper()
	var pw platform.Window
	var err error
	h.do(func() { pw, err = h.p.NewWindow(opts, r) })
	if err != nil {
		h.fatalf("NewWindow: %v", err)
	}
	return pw.(*window)
}

// place moves w's top-left corner to screen position (x, y), in physical
// pixels, so the tests know where the desktop around it is.
func (h *harness) place(w *window, x, y int32) {
	h.do(func() {
		call(procSetWindowPos, w.hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
	})
}

// screen converts a logical point of w's client area to the screen.
func (h *harness) screen(w *window, x, y float32) point {
	var pt point
	h.do(func() {
		s := w.scale()
		pt = point{physical(x, s), physical(y, s)}
		call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&pt)))
	})
	return pt
}

func windowRect(hwnd uintptr) rect {
	var r rect
	call(procGetWindowRect, hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func windowText(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n := call(procGetWindowTextW, hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

// describe names a window for failure messages.
func describe(hwnd uintptr) string {
	if hwnd == 0 {
		return "no window"
	}
	buf := make([]uint16, 256)
	n := call(procGetClassNameW, hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return fmt.Sprintf("%#x (class %q, title %q)", hwnd, windows.UTF16ToString(buf[:n]), windowText(hwnd))
}

// menuMode reports whether the UI thread is in a menu loop (it can be
// asked from any thread while the UI thread runs the loop).
func (h *harness) menuMode() bool {
	gi, ok := threadInfo(uintptr(h.p.thread.Load()))
	if !ok {
		h.fatalf("GetGUIThreadInfo failed")
	}
	return gi.flags&(guiInMenuMode|guiSystemMenuMode) != 0
}

// threadInfo returns the GUI state of a thread; thread 0 is the thread of
// the foreground window.
func threadInfo(thread uintptr) (guiThreadInfo, bool) {
	gi := guiThreadInfo{}
	gi.size = uint32(unsafe.Sizeof(gi))
	return gi, call(procGetGUIThreadInfo, thread, uintptr(unsafe.Pointer(&gi))) != 0
}

// threadState describes the input state of the UI thread and of the
// foreground thread for failure messages.
func (h *harness) threadState() string {
	gi, ok := threadInfo(uintptr(h.p.thread.Load()))
	if !ok {
		return "GetGUIThreadInfo failed"
	}
	s := fmt.Sprintf("thread flags %#x, active %s, focus %s, capture %s, move/size %s, foreground %s",
		gi.flags, describe(gi.active), describe(gi.focus), describe(gi.capture), describe(gi.moveSize),
		describe(call(procGetForegroundWindow)))
	if fg, ok := threadInfo(0); ok {
		s += fmt.Sprintf(" (its thread: flags %#x, capture %s, move/size %s)", fg.flags, describe(fg.capture), describe(fg.moveSize))
	}
	return s
}

// activate brings w to the foreground and waits for its focus. Windows
// lets a process take the foreground only in some cases (it was started
// by the foreground process, or got the last input); a press of Alt, as
// a user would make, lifts that lock when Activate alone is refused.
func (h *harness) activate(w *window) {
	h.t.Helper()
	foreground := func() bool { return holdsForeground(w) }
	h.do(func() { w.Activate() })
	if h.poll(time.Second, foreground) {
		return
	}
	h.t.Logf("Activate did not take the foreground from %s; pressing Alt", describe(call(procGetForegroundWindow)))
	h.send(keyInput(vkLMenu, true))
	time.Sleep(50 * time.Millisecond)
	h.do(func() { call(procSetForegroundWindow, w.hwnd) })
	h.send(keyInput(vkLMenu, false))
	if !h.poll(5*time.Second, foreground) {
		h.fatalf("window not focused; the foreground window is %s", describe(call(procGetForegroundWindow)))
	}
}

// holdsForeground reports, on the UI thread, whether w is the foreground
// window and has the focus. A background thread can still have a focused
// window; SendInput delivers keys to the foreground thread, which may
// belong to another process or have no active window at all.
func holdsForeground(w *window) bool {
	return w.focused && call(procGetForegroundWindow) == w.hwnd
}

// ensureForeground activates w again if it lost the foreground since it
// was activated, and logs who has it now. In the Windows 11 VM a freshly
// activated window sometimes loses the foreground, usually to no window
// at all, about 0.1s after an injected pointer move and before the press
// that follows it arrives; the source is not known. It reports whether w
// had to be activated again.
func (h *harness) ensureForeground(w *window) bool {
	h.t.Helper()
	var held bool
	var foreground uintptr
	h.do(func() { held, foreground = holdsForeground(w), call(procGetForegroundWindow) })
	if held {
		return false
	}
	h.t.Logf("%s has the foreground instead of %s; activating the test window again", describe(foreground), describe(w.hwnd))
	h.activate(w)
	return true
}

// sentinelOrLost is sentinel for w, except that it reports false instead
// of failing when w lost the foreground before the F12 release arrived:
// the keys sent after the switch went to the other window.
func (h *harness) sentinelOrLost(w *window, r *recorder) bool {
	h.t.Helper()
	h.press(vkF12)
	var released, held bool
	h.poll(20*time.Second, func() bool {
		released, held = r.f12Released(), holdsForeground(w)
		return released || !held
	})
	if !released && !held {
		// Keys sent before the switch may still be on their way.
		released = h.poll(200*time.Millisecond, r.f12Released)
	}
	if !released && held {
		var state string
		h.do(func() { state = fmt.Sprintf("keys %v, texts %q", keyLog(r.keys), r.texts) })
		h.fatalf("timed out waiting for F12 release\n%s\n%s", state, h.threadState())
	}
	return released
}

// useLayout activates the keyboard layout id (a KLID such as "00000409")
// for the process, so the injected keys type the same characters on any
// display language of Windows and no input method takes them. The high
// word of the HKL is the layout (Wine keeps the language of the system in
// the low word).
func (h *harness) useLayout(id string) {
	h.t.Helper()
	want, err := strconv.ParseUint(id[len(id)-4:], 16, 16)
	if err != nil {
		h.fatalf("layout %q: %v", id, err)
	}
	var got uintptr
	h.do(func() {
		call(procLoadKeyboardLayoutW, uintptr(unsafe.Pointer(utf16Ptr(id))), klfActivate|klfSetForProcess)
		got = call(procGetKeyboardLayout, 0)
	})
	if uint16(got>>16) != uint16(want) {
		h.fatalf("keyboard layout %#x after loading %s", got, id)
	}
}

// ---- Input ----

// The tests inject input through the shared package (D1170).
type inputRecord = inputinject.Input

const (
	mouseLeftDown   = inputinject.MouseLeftDown
	mouseLeftUp     = inputinject.MouseLeftUp
	mouseRightDown  = inputinject.MouseRightDown
	mouseRightUp    = inputinject.MouseRightUp
	mouseMiddleDown = inputinject.MouseMiddleDown
	mouseMiddleUp   = inputinject.MouseMiddleUp
	mouseWheel      = inputinject.MouseWheel
	mouseHWheel     = inputinject.MouseHWheel
)

func keyInput(vk uint16, down bool) inputRecord { return inputinject.KeyInput(vk, down) }

func mouseRecord(flags uint32, data int32) inputRecord { return inputinject.MouseInput(flags, data) }

// send injects the records in one SendInput call, so no other input comes
// between them.
func (h *harness) send(records ...inputRecord) {
	h.t.Helper()
	if err := inputinject.Send(records...); err != nil {
		h.fatalf("%v", err)
	}
}

// press types vk while the modifier keys mods are held.
func (h *harness) press(vk uint16, mods ...uint16) {
	h.t.Helper()
	var in []inputRecord
	for _, m := range mods {
		in = append(in, keyInput(m, true))
	}
	in = append(in, keyInput(vk, true), keyInput(vk, false))
	for i := len(mods) - 1; i >= 0; i-- {
		in = append(in, keyInput(mods[i], false))
	}
	h.send(in...)
}

// typeUnicode types s with KEYEVENTF_UNICODE, as on-screen keyboards and
// automation tools do.
func (h *harness) typeUnicode(s string) {
	h.t.Helper()
	var in []inputRecord
	for _, u := range utf16.Encode([]rune(s)) {
		in = append(in, inputinject.UnicodeInput(u, true), inputinject.UnicodeInput(u, false))
	}
	h.send(in...)
}

// sentinel presses F12 and waits for its release, so every key sent
// before it has been handled.
func (h *harness) sentinel(r *recorder) {
	h.t.Helper()
	h.press(vkF12)
	h.waitFor("F12 release", r.f12Released,
		func() string { return fmt.Sprintf("keys %v, texts %q", keyLog(r.keys), r.texts) }, h.threadState)
}

func (r *recorder) f12Released() bool {
	return len(r.keys) > 0 && !r.keys[len(r.keys)-1].Down && r.keys[len(r.keys)-1].Key == "f12"
}

// moveTo moves the pointer to screen point pt like a mouse would: the
// window under it, or the window with the capture, gets the moves, and
// the system's resize loop follows them.
func (h *harness) moveTo(pt point) {
	h.t.Helper()
	missed, err := inputinject.MoveTo(pt.x, pt.y)
	if err != nil {
		h.fatalf("%v", err)
	}
	if missed {
		// Pointer acceleration or rounding: it was put in place.
		h.t.Logf("absolute move to %v missed", pt)
	}
}

func (h *harness) button(b platform.PointerButton, down bool) {
	h.t.Helper()
	var flag uint32
	switch b {
	case platform.PointerButtonPrimary:
		if down {
			flag = mouseLeftDown
		} else {
			flag = mouseLeftUp
		}
	case platform.PointerButtonSecondary:
		if down {
			flag = mouseRightDown
		} else {
			flag = mouseRightUp
		}
	case platform.PointerButtonMiddle:
		if down {
			flag = mouseMiddleDown
		} else {
			flag = mouseMiddleUp
		}
	default:
		h.fatalf("unsupported simulated button %v", b)
		return
	}
	h.send(mouseRecord(flag, 0))
}

func (h *harness) click(b platform.PointerButton) {
	h.t.Helper()
	h.button(b, true)
	h.button(b, false)
}

// onWine reports whether the tests run under Wine, which can run them
// on Linux with a few differences.
func onWine() bool {
	return windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
}

func sendMessage(hwnd, m, wParam, lParam uintptr) uintptr {
	return call(procSendMessageW, hwnd, m, wParam, lParam)
}

// outside is a screen point left of and above the windows the tests
// place at (100, 100).
var outside = point{40, 40}

// ---- Tests ----

func TestWin32WindowLifecycle(t *testing.T) {
	var shutdown struct {
		r       *recorder
		existed bool
	}
	p := runHarness(t, func(h *harness) {
		p := h.p
		r := &recorder{}
		title := "Ambi — 窗口测试 😀"
		w := h.open(platform.WindowOptions{Title: title, Width: 320, Height: 200, MinWidth: 100, MinHeight: 80, Resizable: true}, r)
		var s float32
		h.do(func() {
			s = w.scale()
			t.Logf("scale %v (window DPI %d, system DPI %d)", s, w.dpi, call(procGetDpiForSystem))
			if lw, lh, ls := w.Size(); lw != 320 || lh != 200 || ls != s {
				t.Errorf("Size = %v x %v @ %v", lw, lh, ls)
			}
			if c := clientRect(w.hwnd); c.width() != physical(320, s) || c.height() != physical(200, s) {
				t.Errorf("client area %d x %d", c.width(), c.height())
			}
			want := platform.SurfaceTarget{Kind: platform.SurfaceWin32, Win32Instance: p.instance, Win32Window: w.hwnd}
			if got := w.Target(); got != want {
				t.Errorf("Target = %+v, want %+v", got, want)
			}
			if call(procIsWindowVisible, w.hwnd) == 0 {
				t.Errorf("window not shown")
			}
			if style := call(procGetWindowLongPtrW, w.hwnd, gwlStyle); style&(wsThickFrame|wsMaximizeBox) != wsThickFrame|wsMaximizeBox {
				t.Errorf("resizable window style %#x", style)
			}
			if got := windowText(w.hwnd); got != title {
				t.Errorf("title %q", got)
			}
			w.SetTitle("plain\x00text")
			if got := windowText(w.hwnd); got != "plaintext" {
				t.Errorf("title after SetTitle %q", got)
			}
			for c := range platform.Cursor(len(cursorIDs)) {
				w.SetCursor(c)
				if p.cursor(c) == 0 {
					t.Errorf("no system cursor for %d", c)
				}
			}
			w.SetCursor(platform.CursorDefault)

			// A resize by the system reports Resized once.
			r.resized = nil
			o := w.outer(physical(400, s), physical(260, s))
			call(procSetWindowPos, w.hwnd, 0, 0, 0, uintptr(o.width()), uintptr(o.height()), swpNoMove|swpNoZOrder|swpNoActivate)
			if want := [][3]float32{{400, 260, s}}; !reflect.DeepEqual(r.resized, want) {
				t.Errorf("Resized = %v, want %v", r.resized, want)
			}
			// The minimum size holds.
			call(procSetWindowPos, w.hwnd, 0, 0, 0, 10, 10, swpNoMove|swpNoZOrder|swpNoActivate)
			if lw, lh, _ := w.Size(); lw < 99.5 || lh < 79.5 {
				t.Errorf("Size below the minimum: %v x %v", lw, lh)
			}
		})

		// A refused WM_CLOSE keeps the window.
		postMessage(w.hwnd, wmClose, 0, 0)
		h.waitFor("CloseRequested", func() bool { return r.closeRequests == 1 })
		h.do(func() {
			if r.closed != 0 || w.closed || call(procIsWindow, w.hwnd) == 0 {
				t.Errorf("refused close closed the window")
			}
		})

		// An accepted one closes it: Closed runs while the window exists,
		// hidden, and then it is destroyed.
		var existed, visible bool
		h.do(func() {
			r.allowClose = true
			r.onClosed = func() {
				existed = call(procIsWindow, w.hwnd) != 0
				visible = call(procIsWindowVisible, w.hwnd) != 0
			}
		})
		postMessage(w.hwnd, wmClose, 0, 0)
		h.waitFor("Closed", func() bool { return r.closed > 0 })
		h.do(func() {
			if !existed || visible {
				t.Errorf("at Closed the window existed %v, visible %v", existed, visible)
			}
			if call(procIsWindow, w.hwnd) != 0 {
				t.Errorf("window not destroyed")
			}
			w.Close()
			w.RequestFrame()
			w.SetTitle("after close")
			w.SetCursor(platform.CursorText)
			w.SetTextInput(&platform.TextInput{})
			w.Hide()
			w.Activate()
			if r.closed != 1 || r.closeRequests != 2 || len(r.visibility) != 0 {
				t.Errorf("closed %d times after %d requests, visibility %v", r.closed, r.closeRequests, r.visibility)
			}
			if w.Target().Kind != platform.SurfaceNone || w.Occluded() || len(p.order) != 0 || len(p.windows) != 0 {
				t.Errorf("closed window still registered")
			}
			if _, _, _, _, ok := w.VisibleRect(); ok {
				t.Errorf("VisibleRect of a closed window")
			}
		})

		// A window destroyed by other means reports Closed once.
		r2 := &recorder{}
		w2 := h.open(platform.WindowOptions{Title: "destroyed", Width: 150, Height: 100}, r2)
		h.do(func() {
			call(procDestroyWindow, w2.hwnd)
			if r2.closed != 1 || !w2.closed || len(p.windows) != 0 {
				t.Errorf("DestroyWindow: closed %d times, still registered %v", r2.closed, len(p.windows) != 0)
			}
			w2.Close()
			if r2.closed != 1 {
				t.Errorf("Close after DestroyWindow called Closed again")
			}
		})

		// A fixed-size window opened hidden stays open until Run returns,
		// which closes it, Closed first. (Its size is above the system's
		// minimum tracking size, which CreateWindowExW enforces.)
		r3 := &recorder{}
		w3 := h.open(platform.WindowOptions{Title: "fixed", Width: 200, Height: 150, Hidden: true}, r3)
		h.do(func() {
			if style := call(procGetWindowLongPtrW, w3.hwnd, gwlStyle); style&(wsThickFrame|wsMaximizeBox) != 0 {
				t.Errorf("fixed-size window style %#x", style)
			}
			if call(procIsWindowVisible, w3.hwnd) != 0 {
				t.Errorf("hidden window shown")
			}
			if lw, lh, _ := w3.Size(); lw != 200 || lh != 150 {
				t.Errorf("hidden window Size = %v x %v", lw, lh)
			}
			shutdown.r = r3
			r3.onClosed = func() { shutdown.existed = call(procIsWindow, w3.hwnd) != 0 }
		})
	})
	if shutdown.r == nil || shutdown.r.closed != 1 || !shutdown.existed {
		t.Errorf("shutdown: window closed %+v", shutdown)
	}
	if _, err := p.NewWindow(platform.WindowOptions{}, &recorder{}); err == nil {
		t.Errorf("NewWindow after Run returned succeeded")
	}
}

func TestWin32PostAndFrames(t *testing.T) {
	testexcl.Exclusive(t)
	p := runHarness(t, func(h *harness) {
		p := h.p
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "frames", Width: 200, Height: 150}, r)
		// In front, so that no other window covers it while the frames are
		// timed.
		h.activate(w)
		t.Logf("DwmFlush waits for compositions: %v", waitComposition())

		// Repeated requests before the frame are coalesced.
		var base int
		h.do(func() {
			base = len(r.frames)
			w.RequestFrame()
			w.RequestFrame()
			w.RequestFrame()
		})
		h.waitFor("requested frame", func() bool { return len(r.frames) > base })
		time.Sleep(100 * time.Millisecond)
		h.do(func() {
			if got := len(r.frames) - base; got != 1 {
				t.Errorf("3 requests produced %d frames", got)
			}
		})

		// A continuously requesting handler is paced by the compositor
		// (or the fallback timer): neither unthrottled nor stalled.
		const n = 60
		h.do(func() {
			base = len(r.frames)
			r.onFrame = func() {
				if len(r.frames)-base < n {
					w.RequestFrame()
				}
			}
			w.RequestFrame()
		})
		h.waitFor("paced frames", func() bool { return len(r.frames)-base == n })
		var frames []recordedFrame
		h.do(func() { frames, r.onFrame = r.frames[base:base+n], nil })
		elapsed := frames[n-1].received.Sub(frames[0].received)
		hz := float64(n-1) / elapsed.Seconds()
		t.Logf("%d frame intervals in %v (%.1f Hz)", n-1, elapsed, hz)
		if hz > 250 || hz < 30 {
			t.Errorf("frames at %.1f Hz", hz)
		}
		var leads [n]time.Duration
		for i, f := range frames {
			leads[i] = f.Target.Sub(f.received)
			if f.Target.IsZero() {
				t.Errorf("frame %d has zero Target", i+1)
			} else if leads[i] < 0 || leads[i] > 50*time.Millisecond {
				t.Errorf("frame %d Target leads callback by %v, want 0 to 50ms", i+1, leads[i])
			}
			if i > 0 && f.Target.Before(frames[i-1].Target) {
				t.Errorf("frame %d Target precedes the previous Target by %v", i+1, frames[i-1].Target.Sub(f.Target))
			}
		}
		t.Logf("Target lead over %d callbacks: min %v, max %v", n, slices.Min(leads[:]), slices.Max(leads[:]))

		// Send WM_SIZE from the script thread: a posted UI callback would
		// suppress synchronous frame delivery while it is running.
		var size uintptr
		h.do(func() {
			base = len(r.frames)
			r.w, r.onResized = w, w.RequestFrame
			size = uintptr(w.width+1) | uintptr(w.height)<<16
		})
		sendMessage(w.hwnd, wmEnterSizeMove, 0, 0)
		sendMessage(w.hwnd, wmSize, 0, size)
		sendMessage(w.hwnd, wmExitSizeMove, 0, 0)
		h.do(func() {
			r.onResized = nil
			if got := len(r.frames) - base; got != 1 || r.syncFrames != 1 {
				t.Errorf("resize produced %d frames, %d inside WM_SIZE, want one synchronous frame", got, r.syncFrames)
			} else if target := r.frames[base].Target; !target.IsZero() {
				t.Errorf("WM_SIZE frame Target = %v, want zero", target)
			}
		})

		// Idle: the loop blocks instead of polling. Each h.do takes one
		// message.
		time.Sleep(200 * time.Millisecond)
		var it0, it1 uint64
		h.do(func() { it0 = p.iterations })
		time.Sleep(500 * time.Millisecond)
		h.do(func() { it1 = p.iterations })
		t.Logf("messages over 500ms of idle: %d", it1-it0)
		if it1-it0 > 10 {
			t.Errorf("event loop dispatched %d messages while idle", it1-it0)
		}

		// Post wakes the blocked loop promptly.
		t0 := time.Now()
		h.do(func() {})
		if d := time.Since(t0); d > 500*time.Millisecond {
			t.Errorf("Post wakeup took %v", d)
		} else {
			t.Logf("Post wakeup %v", d)
		}

		// Concurrent posters: every function runs once, each poster in order.
		const posters, per = 4, 250
		var got [posters][]int
		var wg sync.WaitGroup
		for g := range posters {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range per {
					p.Post(func() { got[g] = append(got[g], i) })
				}
			}()
		}
		wg.Wait()
		h.waitFor("posted functions", func() bool {
			total := 0
			for _, s := range got {
				total += len(s)
			}
			return total == posters*per
		})
		h.do(func() {
			for g, s := range got {
				if !slices.IsSorted(s) || len(s) != per {
					t.Errorf("poster %d: %d functions, in order %v", g, len(s), slices.IsSorted(s))
				}
			}
		})
	})
	// After Run returned, Post and Quit are harmless no-ops.
	var ran atomic.Bool
	p.Post(func() { ran.Store(true) })
	p.Quit()
	if ran.Load() {
		t.Error("function posted after shutdown ran")
	}
	if err := p.Run(nil); err == nil {
		t.Error("second Run succeeded")
	}
}

func TestWin32Input(t *testing.T) {
	runHarness(t, func(h *harness) {
		p := h.p
		r := &recorder{consume: map[string]bool{"b": true}}
		w := h.open(platform.WindowOptions{Title: "input", Width: 300, Height: 200, Resizable: true}, r)
		h.place(w, 100, 100)
		h.activate(w)
		h.useLayout(layoutUS)
		h.do(func() {
			if len(r.focus) == 0 || !r.focus[len(r.focus)-1] {
				t.Errorf("FocusChanged = %v", r.focus)
			}
		})
		reset := func() {
			h.do(func() { r.pointers, r.scrolls, r.keys, r.texts = nil, nil, nil, nil })
		}
		pointerDump := func() string { return fmt.Sprintf("pointers %+v", r.pointers) }

		// A move into the client area; the window's cursor shows there.
		h.moveTo(outside)
		h.moveTo(h.screen(w, 50, 40))
		h.waitFor("Move", func() bool {
			e := lastPointer(r)
			return e.Phase == platform.PointerMove && near(e.X, 50) && near(e.Y, 40)
		}, pointerDump)
		h.do(func() { w.SetCursor(platform.CursorText) })
		h.moveTo(h.screen(w, 52, 40)) // WM_SETCURSOR sets it again
		h.waitFor("Move", func() bool { e := lastPointer(r); return near(e.X, 52) }, pointerDump)
		h.do(func() {
			if got := call(procGetCursor); got != p.cursor(platform.CursorText) {
				t.Errorf("cursor %#x, want the I-beam %#x", got, p.cursor(platform.CursorText))
			}
			w.SetCursor(platform.CursorDefault)
		})

		// Clicks in a row count up; after the double-click time they start
		// again, and other buttons count on their own.
		reset()
		h.click(platform.PointerButtonPrimary)
		h.click(platform.PointerButtonPrimary)
		h.click(platform.PointerButtonPrimary)
		h.waitFor("3 clicks", func() bool { return len(buttonLog(r.pointers)) == 6 }, pointerDump)
		time.Sleep(time.Duration(call(procGetDoubleClickTime)+100) * time.Millisecond)
		h.click(platform.PointerButtonPrimary)
		h.click(platform.PointerButtonSecondary)
		h.click(platform.PointerButtonMiddle)
		h.waitFor("more clicks", func() bool { return len(buttonLog(r.pointers)) == 12 }, pointerDump)
		h.do(func() {
			want := []string{"down1x1", "up1x1", "down1x2", "up1x2", "down1x3", "up1x3",
				"down1x1", "up1x1", "down2x1", "up2x1", "down3x1", "up3x1"}
			if got := buttonLog(r.pointers); !reflect.DeepEqual(got, want) {
				t.Errorf("buttons %v, want %v", got, want)
			}
			for _, e := range r.pointers {
				if e.Phase == platform.PointerDown && (!near(e.X, 52) || !near(e.Y, 40)) {
					t.Errorf("press at %v, %v", e.X, e.Y)
				}
			}
		})

		// A drag keeps reporting outside the window; the release there
		// reports Up and then Leave.
		reset()
		h.button(platform.PointerButtonPrimary, true)
		h.moveTo(outside)
		h.waitFor("captured move", func() bool { e := lastPointer(r); return e.Phase == platform.PointerMove && e.X < 0 }, pointerDump)
		h.button(platform.PointerButtonPrimary, false)
		h.waitFor("Leave", func() bool { return lastPointer(r).Phase == platform.PointerLeave }, pointerDump)
		h.do(func() {
			if got := buttonLog(r.pointers); !reflect.DeepEqual(got, []string{"down1x1", "up1x1"}) {
				t.Errorf("drag buttons %v", got)
			}
			for _, e := range r.pointers {
				if e.Phase == platform.PointerUp && (e.X >= 0 || e.Y >= 0) {
					t.Errorf("release outside %+v", e)
				}
			}
		})

		// Losing capture cancels the held button outside the window;
		// the real release then reports nothing.
		h.moveTo(h.screen(w, 60, 50))
		h.waitFor("Move", func() bool { e := lastPointer(r); return e.Phase == platform.PointerMove && near(e.X, 60) }, pointerDump)
		reset()
		h.button(platform.PointerButtonPrimary, true)
		h.waitFor("Down", func() bool { return len(buttonLog(r.pointers)) == 1 }, pointerDump)
		h.do(func() { call(procReleaseCapture) })
		h.button(platform.PointerButtonPrimary, false)
		h.moveTo(h.screen(w, 61, 50))
		h.waitFor("Move", func() bool { return near(lastPointer(r).X, 61) }, pointerDump)
		h.do(func() {
			if got := buttonLog(r.pointers); !reflect.DeepEqual(got, []string{"down1x1", "cancel0x0"}) {
				t.Errorf("capture lost: buttons %v", got)
			}
			for _, e := range r.pointers {
				if e.Phase == platform.PointerCancel && (e.X >= 0 || e.Y >= 0) {
					t.Errorf("capture lost inside window: %+v", e)
				}
			}
		})

		// Wheels: one notch toward the user scrolls content up by a line.
		reset()
		h.send(mouseRecord(mouseWheel, -wheelDelta))
		h.send(mouseRecord(mouseHWheel, wheelDelta))
		h.waitFor("2 scrolls", func() bool { return len(r.scrolls) == 2 }, func() string { return fmt.Sprintf("%+v", r.scrolls) })
		h.do(func() {
			v, hz := r.scrolls[0], r.scrolls[1]
			if v.DX != 0 || v.DY != scrollLine || hz.DX != scrollLine || hz.DY != 0 || v.Precise ||
				!near(v.X, 61) || !near(v.Y, 50) {
				t.Errorf("scrolls %+v", r.scrolls)
			}
		})

		// Keys: names, text and modifiers on the US layout.
		dump := func() string { return fmt.Sprintf("keys %v, texts %q", keyLog(r.keys), r.texts) }
		reset()
		note("== keys on the US layout")
		h.press('A')
		h.press('A', vkLShift)
		h.press(vkB) // consumed: no Text
		h.press(vkC, vkLControl)
		h.press(vkReturn)
		h.press(vkLeft)
		h.press(vkEscape)
		h.press(vkF5)
		h.press(vkSpace)
		h.press(vkOEM1)
		h.sentinel(r)
		h.do(func() {
			want := []string{`+a"a"`, `-a`, `+S-a"A"`, `-S-a`, `+b"b"`, `-b`, `+C-c`, `-C-c`, `+enter`, `-enter`,
				`+left`, `-left`, `+escape`, `-escape`, `+f5`, `-f5`, `+space" "`, `-space`, `+;";"`, `-;`, `+f12`, `-f12`}
			if got := keyLog(r.keys); !reflect.DeepEqual(got, want) {
				t.Errorf("keys %v\nwant %v", got, want)
			}
			if want := []string{"a", "A", " ", ";"}; !reflect.DeepEqual(r.texts, want) {
				t.Errorf("texts %q, want %q", r.texts, want)
			}
			// The consumed B is still a candidate when Key is called.
			for _, e := range r.keys {
				if e.TextInputCandidate != (e.Text != "") {
					t.Errorf("unexpected text input candidate: %+v", e)
				}
			}
		})

		// Characters without a key (KEYEVENTF_UNICODE) arrive as Text,
		// surrogate pairs joined.
		reset()
		h.typeUnicode("é😀")
		h.sentinel(r)
		h.do(func() {
			if want := []string{"é", "😀"}; !reflect.DeepEqual(r.texts, want) {
				t.Errorf("unicode texts %q, want %q", r.texts, want)
			}
			if got := keyLog(r.keys); !reflect.DeepEqual(got, []string{"+f12", "-f12"}) {
				t.Errorf("unicode keys %v", got)
			}
		})

		// A window without an HMENU reports Alt without entering native
		// menu mode. Alt+letter is a shortcut and types nothing.
		reset()
		h.press(vkLMenu)
		h.press('A')
		h.press('X', vkLMenu)
		h.sentinel(r)
		h.do(func() {
			if want := []string{`+alt`, `+a"a"`, `-a`, `+A-x"x"`, `-A-x`, `+f12`, `-f12`}; !reflect.DeepEqual(keyLog(r.keys), want) {
				t.Errorf("after Alt: keys %v, want %v", keyLog(r.keys), want)
			} else if r.keys[3].TextInputCandidate {
				t.Errorf("Alt+X marked as text input: %+v", r.keys[3])
			}
			if !reflect.DeepEqual(r.texts, []string{"a"}) {
				t.Errorf("after Alt: texts %q", r.texts)
			}
		})
		if h.menuMode() {
			t.Errorf("in menu mode after Alt")
		}

		// Alt+F4 the application takes keeps the window; otherwise it asks
		// to close it.
		reset()
		h.do(func() { r.consume["f4"] = true })
		h.press(vkF4, vkLMenu)
		h.sentinel(r)
		h.do(func() {
			if r.closeRequests != 0 {
				t.Errorf("consumed Alt+F4 asked to close")
			}
			r.consume["f4"] = false
		})
		h.press(vkF4, vkLMenu)
		h.waitFor("CloseRequested", func() bool { return r.closeRequests == 1 }, dump)
		h.do(func() {
			if got := keyLog(r.keys); !slices.Contains(got, "+A-f4") || w.closed {
				t.Errorf("Alt+F4: keys %v, closed %v", got, w.closed)
			}
		})

		// Alt+Space opens the window menu; Escape closes it.
		note("== window menu")
		h.press(vkSpace, vkLMenu)
		deadline := time.Now().Add(10 * time.Second)
		for !h.menuMode() {
			if time.Now().After(deadline) {
				h.fatalf("Alt+Space did not open the window menu")
			}
			time.Sleep(10 * time.Millisecond)
		}
		for i := 0; h.menuMode(); i++ {
			if i == 20 {
				h.fatalf("window menu still open after %d Escapes", i)
			}
			h.press(vkEscape)
			time.Sleep(100 * time.Millisecond)
		}
		h.sentinel(r) // the release of the last Escape may reach the window
		reset()
		note("== after the window menu")
		h.press('A')
		h.sentinel(r)
		h.do(func() {
			if got := keyLog(r.keys); !reflect.DeepEqual(got, []string{`+a"a"`, `-a`, `+f12`, `-f12`}) {
				t.Errorf("after the window menu: keys %v", got)
			}
		})

		// AltGr (right Alt on a German layout) types characters: the left
		// Ctrl that Windows adds to it does not count as a modifier. Wine
		// maps keys with the X keyboard whatever layout is loaded.
		if onWine() {
			t.Log("Wine: AltGr not checked")
		} else {
			h.useLayout(layoutDE)
			reset()
			note("== AltGr+Q")
			h.press('Q', vkRMenu)
			h.sentinel(r)
			h.useLayout(layoutUS)
			h.do(func() {
				if got := keyLog(r.keys); !reflect.DeepEqual(got, []string{`+q"@"`, `-q`, `+f12`, `-f12`}) {
					t.Errorf("AltGr+Q: keys %v", got)
				} else if !r.keys[0].TextInputCandidate {
					t.Errorf("AltGr+Q not marked as text input: %+v", r.keys[0])
				}
				if !reflect.DeepEqual(r.texts, []string{"@"}) {
					t.Errorf("AltGr+Q: texts %q", r.texts)
				}
			})
		}

		// Activating another window takes the focus.
		r2 := &recorder{}
		w2 := h.open(platform.WindowOptions{Title: "second", Width: 150, Height: 100}, r2)
		h.place(w2, 500, 100)
		h.activate(w2)
		h.waitFor("FocusChanged(false)", func() bool { return len(r.focus) > 0 && !r.focus[len(r.focus)-1] },
			func() string { return fmt.Sprintf("focus %v", r.focus) })
		h.do(func() { w2.Close() })
	})
}

// The system's resize loop runs inside DefWindowProc: posted functions and
// frames must still run, and the content must keep up with the edge.
func TestWin32ModalResize(t *testing.T) {
	requireGUI(t)
	// Without "Show window contents while dragging" Windows resizes only
	// at the end; the setting is changed for the session only.
	var full uint32
	call(procSystemParametersInfoW, spiGetDragFullWindows, 0, uintptr(unsafe.Pointer(&full)), 0)
	if full == 0 {
		call(procSystemParametersInfoW, spiSetDragFullWindows, 1, 0, 0)
		defer call(procSystemParametersInfoW, spiSetDragFullWindows, 0, 0, 0)
	}
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "resize", Width: 300, Height: 200, Resizable: true}, r)
		h.place(w, 100, 100)
		// On Windows 11 the window sometimes loses the foreground after the
		// activation (see ensureForeground); keep other windows off the edge.
		h.do(func() {
			call(procSetWindowPos, w.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		})
		h.activate(w)
		continuous := false
		var edge point
		var s float32
		h.do(func() {
			s = w.scale()
			r.w = w
			r.onResized = func() { w.RequestFrame() } // as the ui runtime does
			r.onFrame = func() {
				if continuous {
					w.RequestFrame()
				}
			}
			// The resize border lies between the client area and the
			// window rectangle.
			c := point{w.width, w.height / 2}
			call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&c)))
			edge = point{(c.x + windowRect(w.hwnd).right) / 2, c.y}
			if hit := sendMessage(w.hwnd, wmNCHitTest, 0, uintptr(uint16(edge.x))|uintptr(uint16(edge.y))<<16); hit != htRight {
				t.Errorf("hit test at %v: %d, want HTRIGHT", edge, hit)
			}
			// POINT is passed by value, x in the low half.
			if under := call(procWindowFromPoint, uintptr(uint32(edge.x))|uintptr(uint32(edge.y))<<32); under != w.hwnd {
				t.Errorf("the window under %v is %s, not %#x", edge, describe(under), w.hwnd)
			}
		})
		state := func() string {
			under := call(procWindowFromPoint, uintptr(uint32(edge.x))|uintptr(uint32(edge.y))<<32)
			return fmt.Sprintf("%s, under the edge %s", h.threadState(), describe(under))
		}
		h.moveTo(edge)
		if call(procGetForegroundWindow) != w.hwnd {
			h.activate(w)
		}
		held := true
		note("== press on the right edge")
		h.button(platform.PointerButtonPrimary, true)
		// A failed wait must release capture before the harness can quit.
		defer func() {
			if held {
				h.button(platform.PointerButtonPrimary, false)
			}
		}()
		if !h.poll(2*time.Second, func() bool { return w.inSizeMove }) {
			// The press did not reach the window (it lost the foreground
			// meanwhile, see ensureForeground); this test is about the loop,
			// not about who has the foreground, so press once more and
			// keep the trace to see where the first press went.
			t.Logf("no resize loop 2s after the press (%s); pressing again", state())
			keepTrace()
			h.button(platform.PointerButtonPrimary, false)
			h.activate(w)
			h.moveTo(edge)
			note("== press on the right edge again")
			h.button(platform.PointerButtonPrimary, true)
		}
		h.waitFor("the resize loop", func() bool { return w.inSizeMove }, state)

		// Frames keep coming while the pointer rests.
		var f0, f1 int
		h.do(func() { continuous, f0 = true, len(r.frames); w.RequestFrame() })
		time.Sleep(300 * time.Millisecond)
		h.do(func() { f1 = len(r.frames) })
		t.Logf("%d frames in 300ms inside the resize loop", f1-f0)
		if f1-f0 < 5 {
			t.Errorf("%d frames in 300ms inside the resize loop", f1-f0)
		}

		// Each step of the edge reports the new size and draws it at once.
		for i := int32(1); i <= 5; i++ {
			h.moveTo(point{edge.x + 20*i, edge.y})
			h.waitFor("Resized", func() bool { return w.width >= physical(300, s)+20*i-1 },
				func() string { return fmt.Sprintf("width %d, resized %v", w.width, r.resized) })
		}
		h.button(platform.PointerButtonPrimary, false)
		held = false
		h.waitFor("the end of the resize loop", func() bool { return !w.inSizeMove })
		h.do(func() {
			continuous = false
			t.Logf("%d Resized, %d frames delivered inside WM_SIZE", len(r.resized), r.syncFrames)
			if r.syncFrames == 0 {
				t.Errorf("no frame was delivered with the new size inside the resize loop")
			}
			c := clientRect(w.hwnd)
			if last := r.resized[len(r.resized)-1]; last != [3]float32{float32(c.width()) / s, float32(c.height()) / s, s} {
				t.Errorf("last Resized %v for a %d x %d client area", last, c.width(), c.height())
			}
		})
	})
}

func TestWin32DPIChangeWithoutSize(t *testing.T) {
	w := &window{ready: true, dpi: 96, width: 300, height: 180, normalWidth: 300, normalHeight: 180}
	client := rect{right: w.width, bottom: w.height}
	w.dpi = 144
	for _, state := range []platform.WindowState{platform.WindowStateMinimized, platform.WindowStateMaximized, platform.WindowStateFullScreen} {
		w.updateNormalSizeAfterDPI(client, state)
		if width, height := w.NormalSize(); width != 300 || height != 180 {
			t.Fatalf("state %v changed restore size to %v x %v", state, width, height)
		}
	}
	for _, phase := range []win32GeometryPhase{win32PhaseEnteringFullScreen, win32PhaseFullScreen, win32PhaseExitingFullScreen} {
		w.geomPhase = phase
		w.updateNormalSizeAfterDPI(client, platform.WindowStateNormal)
		if width, height := w.NormalSize(); width != 300 || height != 180 {
			t.Fatalf("phase %v changed restore size to %v x %v", phase, width, height)
		}
	}
	w.geomPhase = win32PhaseIdle
	for _, pending := range []win32PendingGeometryAction{win32PendingMaximized, win32PendingFullScreen, win32PendingReenterFullScreen} {
		w.pendingGeom = pending
		w.updateNormalSizeAfterDPI(client, platform.WindowStateNormal)
		if width, height := w.NormalSize(); width != 300 || height != 180 {
			t.Fatalf("pending action %v changed restore size to %v x %v", pending, width, height)
		}
	}
	w.pendingGeom = win32PendingNone
	tok := w.geomInit.begin()
	w.updateNormalSizeAfterDPI(client, platform.WindowStateNormal)
	if width, height := w.NormalSize(); width != 300 || height != 180 {
		t.Fatalf("active geomInit changed restore size to %v x %v", width, height)
	}
	w.geomInit.end(tok)
	w.updateNormalSizeAfterDPI(client, platform.WindowStateNormal)
	width, height := w.NormalSize()
	if width != 200 || height != 120 {
		t.Fatalf("normal size at 144 DPI = %v x %v", width, height)
	}
	plan := win32ResolveRestorePlacement(w.Placement(), width, height, 0, 0, 0, 0, nil, w.dpi, nil)
	if plan.clampedW != width || plan.clampedH != height || physical(plan.clampedW, w.scale()) != client.width() || physical(plan.clampedH, w.scale()) != client.height() {
		t.Fatalf("restore plan = %+v, client = %+v", plan, client)
	}
}

func TestWin32DPIChange(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "dpi", Width: 300, Height: 200, Resizable: true}, r)
		h.do(func() {
			dpi := w.dpi
			wr := windowRect(w.hwnd)
			// The system suggests the same rectangle: only the scale changes.
			r.resized = nil
			high := dpi * 3 / 2
			s := scaleForDPI(high)
			sendMessage(w.hwnd, wmDPIChanged, uintptr(high|high<<16), uintptr(unsafe.Pointer(&wr)))
			c := clientRect(w.hwnd)
			if want := [][3]float32{{float32(c.width()) / s, float32(c.height()) / s, s}}; !reflect.DeepEqual(r.resized, want) {
				t.Errorf("Resized = %v, want %v", r.resized, want)
			}
			if width, height := w.NormalSize(); width != float32(c.width())/s || height != float32(c.height())/s {
				t.Errorf("NormalSize = %v x %v, client = %+v at scale %v", width, height, c, s)
			}
			// A larger suggestion resizes the window as well.
			r.resized = nil
			o := w.outer(physical(300, s), physical(200, s))
			larger := rect{wr.left, wr.top, wr.left + o.width(), wr.top + o.height()}
			sendMessage(w.hwnd, wmDPIChanged, uintptr(high|high<<16), uintptr(unsafe.Pointer(&larger)))
			c = clientRect(w.hwnd)
			if got := windowRect(w.hwnd); got.width() != o.width() || got.height() != o.height() {
				t.Errorf("window %v after the suggestion %v", got, larger)
			}
			if want := [][3]float32{{float32(c.width()) / s, float32(c.height()) / s, s}}; !reflect.DeepEqual(r.resized, want) {
				t.Errorf("Resized = %v, want %v", r.resized, want)
			}
			// And back.
			r.resized = nil
			sendMessage(w.hwnd, wmDPIChanged, uintptr(dpi|dpi<<16), uintptr(unsafe.Pointer(&wr)))
			if lw, lh, ls := w.Size(); ls != scaleForDPI(dpi) || !near(lw, 300) || !near(lh, 200) {
				t.Errorf("Size after the DPI came back: %v x %v @ %v", lw, lh, ls)
			}
		})
	})
}

func TestWin32VisibilityAndOcclusion(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "visibility", Width: 240, Height: 160}, r)
		h.place(w, 100, 100)
		h.do(func() {
			if w.Occluded() {
				t.Errorf("new window occluded")
			}
			x, y, vw, vh, ok := w.VisibleRect()
			if lw, lh, _ := w.Size(); !ok || x != 0 || y != 0 || vw != lw || vh != lh {
				t.Errorf("VisibleRect = %v, %v, %v x %v, %v", x, y, vw, vh, ok)
			}
		})

		// Minimizing occludes the window without resizing it; restoring
		// asks for a frame.
		var base int
		h.do(func() {
			r.resized = nil
			call(procShowWindow, w.hwnd, swMinimize)
			if !w.Occluded() {
				t.Errorf("minimized window not occluded")
			}
			if lw, lh, _ := w.Size(); lw != 240 || lh != 160 {
				t.Errorf("minimized Size = %v x %v", lw, lh)
			}
			base = len(r.frames)
			call(procShowWindow, w.hwnd, swRestore)
			if w.Occluded() {
				t.Errorf("restored window occluded")
			}
			if len(r.resized) != 0 {
				t.Errorf("Resized while minimized: %v", r.resized)
			}
		})
		h.waitFor("frame after restore", func() bool { return len(r.frames) > base })

		// Hide and Activate report visibility; a hidden window still gets
		// frames.
		h.do(func() {
			w.Hide()
			w.Hide()
			if call(procIsWindowVisible, w.hwnd) != 0 {
				t.Errorf("hidden window visible")
			}
			base = len(r.frames)
			w.RequestFrame()
		})
		h.waitFor("frame while hidden", func() bool { return len(r.frames) > base })
		h.do(func() {
			w.Activate()
			if call(procIsWindowVisible, w.hwnd) == 0 {
				t.Errorf("activated window not visible")
			}
			if !reflect.DeepEqual(r.visibility, []bool{false, true}) {
				t.Errorf("VisibilityChanged = %v", r.visibility)
			}
		})

		// A window opened hidden is shown by Activate.
		r2 := &recorder{}
		w2 := h.open(platform.WindowOptions{Title: "hidden", Width: 100, Height: 80, Hidden: true}, r2)
		h.do(func() {
			w2.Activate()
			if call(procIsWindowVisible, w2.hwnd) == 0 || !reflect.DeepEqual(r2.visibility, []bool{true}) {
				t.Errorf("Activate of a hidden window: visibility %v", r2.visibility)
			}
		})
	})
}

func TestWin32MinimizeAndToggleMaximize(t *testing.T) {
	runHarness(t, func(h *harness) {
		w := h.open(platform.WindowOptions{
			Title: "window state", Width: 240, Height: 160, Resizable: true,
			TitleBar: platform.TitleBarOverlay,
		}, &recorder{})
		h.do(func() {
			if area := w.TitleBarArea(); area.Height == 0 {
				t.Error("Overlay window has no title bar area")
			}
			w.ToggleMaximize()
			if call(procIsZoomed, w.hwnd) == 0 {
				t.Error("ToggleMaximize did not maximize the window")
			}
			w.ToggleMaximize()
			if call(procIsZoomed, w.hwnd) != 0 {
				t.Error("ToggleMaximize did not restore the window")
			}
			if width, height, _ := w.Size(); !near(width, 240) || !near(height, 160) {
				t.Errorf("restored Size = %v x %v, want 240 x 160", width, height)
			}

			w.Minimize()
			if call(procIsIconic, w.hwnd) == 0 {
				t.Error("Minimize did not minimize the window")
			}
			w.Minimize()
			w.ToggleMaximize()
			if call(procIsIconic, w.hwnd) == 0 || call(procIsZoomed, w.hwnd) != 0 {
				t.Error("window state changed while minimized")
			}
			w.Activate()
			if call(procIsIconic, w.hwnd) != 0 {
				t.Error("Activate did not restore the window")
			}

			w.Hide()
			w.Minimize()
			w.ToggleMaximize()
			if call(procIsWindowVisible, w.hwnd) != 0 || call(procIsIconic, w.hwnd) != 0 || call(procIsZoomed, w.hwnd) != 0 {
				t.Error("hidden window state changed")
			}
		})

		fixed := h.open(platform.WindowOptions{Title: "fixed", Width: 240, Height: 160}, &recorder{})
		h.do(func() {
			fixed.ToggleMaximize()
			if call(procIsZoomed, fixed.hwnd) != 0 {
				t.Error("fixed-size window maximized")
			}
			fixed.Minimize()
			if call(procIsIconic, fixed.hwnd) == 0 {
				t.Error("fixed-size window did not minimize")
			}
		})
	})
}

func TestWin32Clipboard(t *testing.T) {
	runHarness(t, func(h *harness) {
		p := h.p
		h.do(func() {
			p.WriteClipboard("line 1\nline 2 — 中文 😀\r\nend\x00!")
			got, ok := p.ReadClipboard()
			if want := "line 1\r\nline 2 — 中文 😀\r\nend!"; !ok || got != want {
				t.Errorf("ReadClipboard = %q, %v; want %q", got, ok, want)
			}
			p.WriteClipboard("")
			if got, ok := p.ReadClipboard(); !ok || got != "" {
				t.Errorf("empty text: ReadClipboard = %q, %v", got, ok)
			}
			if !p.openClipboard() {
				t.Errorf("OpenClipboard failed")
				return
			}
			call(procEmptyClipboard)
			call(procCloseClipboard)
			if got, ok := p.ReadClipboard(); ok {
				t.Errorf("empty clipboard: ReadClipboard = %q, %v", got, ok)
			}
		})
	})
}

// The session ends without asking the application; Terminate comes once,
// before the windows close.
func TestWin32SessionEnd(t *testing.T) {
	var log []string
	runHarness(t, func(h *harness) {
		p := h.p
		r := &recorder{onClosed: func() { log = append(log, "closed") }}
		h.open(platform.WindowOptions{Title: "session", Width: 200, Height: 120}, r)
		h.do(func() {
			p.SetAppHandler(appRecorder{&log})
			changed, locale := 0, 0
			p.WatchAppearance(func() { changed++ })
			p.WatchLocale(func() { locale++ })
			for _, s := range []string{"ImmersiveColorSet", "Environment", "intl"} {
				sendMessage(p.helper, wmSettingChange, 0, uintptr(unsafe.Pointer(utf16Ptr(s))))
			}
			sendMessage(p.helper, wmSettingChange, 0, 0)
			sendMessage(p.helper, wmSettingChange, spiSetClientAreaAnimation, 0)
			if changed != 2 || locale != 1 {
				t.Errorf("appearance changed %d times, locale %d times", changed, locale)
			}
			t.Logf("dark appearance %v, reduced motion %v", p.DarkAppearance(), p.MotionMode(false))

			if got := sendMessage(p.helper, wmQueryEndSession, 0, endSessionLogoff); got != 1 {
				t.Errorf("WM_QUERYENDSESSION = %d", got)
			}
			sendMessage(p.helper, wmEndSession, 0, endSessionLogoff) // cancelled
			if len(log) != 0 {
				t.Errorf("before the session ended: %v", log)
			}
			sendMessage(p.helper, wmEndSession, 1, endSessionLogoff)
			sendMessage(p.helper, wmEndSession, 1, endSessionLogoff)
		})
	})
	if want := []string{"terminate", "closed"}; !reflect.DeepEqual(log, want) {
		t.Errorf("calls %v, want %v", log, want)
	}
}
