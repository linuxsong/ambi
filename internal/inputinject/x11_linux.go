//go:build linux && !android && (amd64 || arm64)

package inputinject

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// ModPrimary is the platform's command modifier: Command on macOS, Control
// elsewhere.
const ModPrimary = ModControl

var xl struct {
	once sync.Once
	err  error

	openDisplay   func(name uintptr) uintptr
	closeDisplay  func(dpy uintptr) int32
	defaultRoot   func(dpy uintptr) uint64
	internAtom    func(dpy uintptr, name string, onlyIfExists int32) uint64
	getProperty   func(dpy uintptr, w, prop uint64, offset, length int64, del int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32
	free          func(p unsafe.Pointer) int32
	queryTree     func(dpy uintptr, w uint64, root, parent *uint64, children **uint64, n *uint32) int32
	attributes    func(dpy uintptr, w uint64, attrs *xWindowAttributes) int32
	getGeometry   func(dpy uintptr, d uint64, root *uint64, x, y *int32, w, h, border, depth *uint32) int32
	translate     func(dpy uintptr, src, dst uint64, x, y int32, dx, dy *int32, child *uint64) int32
	raise         func(dpy uintptr, w uint64) int32
	setFocus      func(dpy uintptr, w uint64, revert int32, time uint64) int32
	getFocus      func(dpy uintptr, w *uint64, revert *int32) int32
	keysymToCode  func(dpy uintptr, sym uint64) uint8
	codeToKeysym  func(dpy uintptr, code uint32, group, level int32) uint64
	flush         func(dpy uintptr) int32
	sync          func(dpy uintptr, discard int32) int32
	setErrHandler func(cb uintptr) uintptr

	fakeKey    func(dpy uintptr, keycode uint32, press int32, delay uint64) int32
	fakeMotion func(dpy uintptr, screen int32, x, y int32, delay uint64) int32
	fakeButton func(dpy uintptr, button uint32, press int32, delay uint64) int32
}

const (
	badWindow   uint8 = 3
	badMatch    uint8 = 8
	badDrawable uint8 = 9
)

// xErrorEvent mirrors XErrorEvent on LP64, as in internal/platform/x11.
type xErrorEvent struct {
	Type                              int32
	_                                 int32
	Display                           uintptr
	ResourceID                        uint64
	Serial                            uint64
	ErrorCode, RequestCode, MinorCode uint8
}

type x11ErrorRecord struct {
	seq   uint64
	dpy   uintptr
	resID uint64
	code  uint8
}

var (
	x11ErrMu       sync.Mutex
	x11LastErr     x11ErrorRecord
	x11Unexpected  uint64
	x11ErrCallback uintptr
)

func recordX11Error(dpy uintptr, resID uint64, code uint8) {
	var count uint64
	x11ErrMu.Lock()
	x11LastErr = x11ErrorRecord{
		seq:   x11LastErr.seq + 1,
		dpy:   dpy,
		resID: resID,
		code:  code,
	}
	if code != badWindow && code != badMatch && code != badDrawable {
		x11Unexpected++
		count = x11Unexpected
	}
	x11ErrMu.Unlock()
	if count != 0 && (count <= 10 || count%100 == 0) {
		fmt.Fprintf(os.Stderr, "inputinject: X11 error code=%d resource=%#x (count=%d)\n", code, resID, count)
	}
}

func handleX11ErrorEvent(dpy uintptr, e *xErrorEvent) uintptr {
	defer func() { _ = recover() }()
	if e == nil {
		return 0
	}
	errDpy := e.Display
	if errDpy == 0 {
		errDpy = dpy
	}
	recordX11Error(errDpy, e.ResourceID, e.ErrorCode)
	return 0
}

func x11ErrSeq() uint64 {
	x11ErrMu.Lock()
	seq := x11LastErr.seq
	x11ErrMu.Unlock()
	return seq
}

func x11LastError() x11ErrorRecord {
	x11ErrMu.Lock()
	rec := x11LastErr
	x11ErrMu.Unlock()
	return rec
}

func loadX() error {
	xl.once.Do(func() {
		x11, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			xl.err = fmt.Errorf("%w: %v", ErrUnsupported, err)
			return
		}
		xt, err := purego.Dlopen("libXtst.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			xl.err = fmt.Errorf("%w: %v", ErrUnsupported, err)
			return
		}
		for _, f := range []struct {
			lib  uintptr
			name string
			fn   any
		}{
			{x11, "XOpenDisplay", &xl.openDisplay},
			{x11, "XCloseDisplay", &xl.closeDisplay},
			{x11, "XDefaultRootWindow", &xl.defaultRoot},
			{x11, "XInternAtom", &xl.internAtom},
			{x11, "XGetWindowProperty", &xl.getProperty},
			{x11, "XFree", &xl.free},
			{x11, "XQueryTree", &xl.queryTree},
			{x11, "XGetWindowAttributes", &xl.attributes},
			{x11, "XGetGeometry", &xl.getGeometry},
			{x11, "XTranslateCoordinates", &xl.translate},
			{x11, "XRaiseWindow", &xl.raise},
			{x11, "XSetInputFocus", &xl.setFocus},
			{x11, "XGetInputFocus", &xl.getFocus},
			{x11, "XKeysymToKeycode", &xl.keysymToCode},
			{x11, "XkbKeycodeToKeysym", &xl.codeToKeysym},
			{x11, "XFlush", &xl.flush},
			{x11, "XSync", &xl.sync},
			{x11, "XSetErrorHandler", &xl.setErrHandler},
			{xt, "XTestFakeKeyEvent", &xl.fakeKey},
			{xt, "XTestFakeMotionEvent", &xl.fakeMotion},
			{xt, "XTestFakeButtonEvent", &xl.fakeButton},
		} {
			if _, err := purego.Dlsym(f.lib, f.name); err != nil {
				xl.err = fmt.Errorf("%w: %s: %v", ErrUnsupported, f.name, err)
				return
			}
			purego.RegisterLibFunc(f.fn, f.lib, f.name)
		}
		// Register once for the life of the process to avoid exhausting purego callback slots.
		x11ErrCallback = purego.NewCallback(func(dpy uintptr, e *xErrorEvent) uintptr {
			return handleX11ErrorEvent(dpy, e)
		})
		xl.setErrHandler(x11ErrCallback)
	})
	return xl.err
}

type xWindow struct {
	dpy  uintptr
	root uint64
	w    uint64
	mods Mods
}

// XWindowAttributes on LP64, as in internal/platform/x11. Only map_state
// (offset 92) is needed, but Xlib writes the entire 136-byte structure.
type xWindowAttributes struct {
	_        [11]uint64
	_        int32
	mapState int32
	_        [5]uint64
}

const isViewable = 2

var errAmbiguous = errors.New("inputinject: several visible windows match the requested process or title")

// Match ui/platform_linux.go: auto currently prefers X11 with DISPLAY.
// Only disposable test displays can identify ambi windows by title alone.
func x11TitleFallback() (bool, error) {
	mode, set := os.LookupEnv("AMBI_WINDOW_BACKEND")
	if os.Getenv("DISPLAY") == "" || set && mode != "auto" && mode != "x11" {
		return false, ErrUnsupported
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("WAYLAND_SOCKET") != "" {
		return false, nil
	}
	if os.Getenv("AMBI_X11_TESTS") == "1" {
		return true, nil
	}
	// The loads and WPE runners start private Xvfb servers without
	// AMBI_X11_TESTS (container-test.sh and wpe-e2e-test.sh).
	if mode != "x11" || os.Getenv("AMBI_GUI_TESTS") != "1" {
		return false, nil
	}
	authDir := filepath.Base(filepath.Dir(os.Getenv("XAUTHORITY")))
	return os.Getenv("AMBI_LOAD_TESTS") == "1" && strings.HasPrefix(authDir, "xvfb-run.") ||
		os.Getenv("AMBI_WPE_GUI_STRICT") == "1" && os.Getenv("DISPLAY") == ":97", nil
}

type xCandidate struct {
	id, pid  uint64
	hasPID   bool
	title    string
	mapState int32
}

func chooseXWindow(windows []xCandidate, pid int, title string, fallback bool) (uint64, error) {
	var matches, titled []uint64
	for _, w := range windows {
		if w.mapState != isViewable || title != "" && w.title != title {
			continue
		}
		if w.hasPID {
			if int(w.pid) == pid {
				matches = append(matches, w.id)
			}
		} else if fallback && w.title != "" {
			titled = append(titled, w.id)
		}
	}
	if len(matches) == 0 {
		matches = titled
	}
	switch len(matches) {
	case 0:
		return 0, ErrNoWindow
	case 1:
		return matches[0], nil
	default:
		return 0, errAmbiguous
	}
}

func open(pid int, title string) (backend, error) {
	fallback, err := x11TitleFallback()
	if err != nil {
		return nil, err
	}
	if err := loadX(); err != nil {
		return nil, err
	}
	dpy := xl.openDisplay(0)
	if dpy == 0 {
		return nil, fmt.Errorf("%w: no X display", ErrUnsupported)
	}
	x := &xWindow{dpy: dpy, root: xl.defaultRoot(dpy)}
	pidAtom := xl.internAtom(dpy, "_NET_WM_PID", 1)
	nameAtom := xl.internAtom(dpy, "_NET_WM_NAME", 1)
	var windows []xCandidate
	// A window manager reparents clients into frames, so look two levels
	// down.
	for _, top := range x.children(x.root) {
		for _, w := range append([]uint64{top}, x.children(top)...) {
			var attrs xWindowAttributes
			if xl.attributes(dpy, w, &attrs) == 0 {
				continue
			}
			p, ok := x.cardinal(w, pidAtom)
			windows = append(windows, xCandidate{w, p, ok, x.propText(w, nameAtom), attrs.mapState})
		}
	}
	x.w, err = chooseXWindow(windows, pid, title, fallback)
	if err != nil {
		x.close()
		return nil, err
	}
	return x, nil
}

func (x *xWindow) children(w uint64) []uint64 {
	var root, parent uint64
	var list *uint64
	var n uint32
	if xl.queryTree(x.dpy, w, &root, &parent, &list, &n) == 0 || list == nil {
		return nil
	}
	defer xl.free(unsafe.Pointer(list))
	return append([]uint64(nil), unsafe.Slice(list, n)...)
}

func (x *xWindow) property(w, prop uint64) (format int32, items []byte, n uint64) {
	if prop == 0 {
		return 0, nil, 0
	}
	const anyPropertyType = 0
	var typ, after uint64
	var data *byte
	if xl.getProperty(x.dpy, w, prop, 0, 1024, 0, anyPropertyType, &typ, &format, &n, &after, &data) != 0 || data == nil {
		return 0, nil, 0
	}
	defer xl.free(unsafe.Pointer(data))
	if n == 0 {
		return format, nil, 0
	}
	var itemSize uint64
	switch format {
	case 8:
		itemSize = 1
	case 16:
		itemSize = 2
	case 32:
		itemSize = 8 // Xlib returns 32-bit items as longs
	default:
		return 0, nil, 0
	}
	return format, append([]byte(nil), unsafe.Slice(data, n*itemSize)...), n
}

func (x *xWindow) cardinal(w, prop uint64) (uint64, bool) {
	format, b, n := x.property(w, prop)
	if format != 32 || n == 0 || len(b) < 8 {
		return 0, false
	}
	return *(*uint64)(unsafe.Pointer(&b[0])), true
}

func (x *xWindow) propText(w, prop uint64) string {
	format, b, _ := x.property(w, prop)
	if format != 8 {
		return ""
	}
	return string(b)
}

func (x *xWindow) close() {
	if x.dpy != 0 {
		releaseModifiers(&x.mods, x.keySender(0))
		xl.closeDisplay(x.dpy)
		x.dpy = 0
	}
}

func (x *xWindow) content() (Rect, bool, error) {
	var root uint64
	var px, py int32
	var w, h, border, depth uint32
	if xl.getGeometry(x.dpy, x.w, &root, &px, &py, &w, &h, &border, &depth) == 0 {
		return Rect{}, false, fmt.Errorf("inputinject: XGetGeometry failed")
	}
	var child uint64
	if xl.translate(x.dpy, x.w, x.root, 0, 0, &px, &py, &child) == 0 {
		return Rect{}, false, fmt.Errorf("inputinject: XTranslateCoordinates failed")
	}
	return Rect{float64(px), float64(py), float64(w), float64(h)}, false, nil
}

func waitXWindowFocus(
	dpy uintptr,
	win uint64,
	getFocus func() uint64,
	raiseAndFocus func(),
	errSeq func() uint64,
	lastErr func() x11ErrorRecord,
	now func() time.Time,
	sleep func(time.Duration),
	timeout time.Duration,
) error {
	deadline := now().Add(timeout)
	for {
		if getFocus() == win {
			return nil
		}
		before := errSeq()
		raiseAndFocus()
		if rec := lastErr(); rec.seq > before && rec.dpy == dpy && rec.resID == win && rec.code == badWindow {
			return fmt.Errorf("%w: target window %#x destroyed during activation", ErrNoWindow, win)
		}
		if getFocus() == win {
			return nil
		}
		if now().After(deadline) {
			return ErrNotFrontmost
		}
		sleep(20 * time.Millisecond)
	}
}

// activate raises the window and gives it the input focus directly, which
// is what a window manager would do; with a window manager running, it may
// override this.
func (x *xWindow) activate() error {
	const revertToParent, currentTime = 2, 0
	return waitXWindowFocus(
		x.dpy,
		x.w,
		func() uint64 {
			var focus uint64
			var revert int32
			xl.getFocus(x.dpy, &focus, &revert)
			return focus
		},
		func() {
			xl.raise(x.dpy, x.w)
			xl.setFocus(x.dpy, x.w, revertToParent, currentTime)
			xl.sync(x.dpy, 0)
		},
		x11ErrSeq,
		x11LastError,
		time.Now,
		time.Sleep,
		2*time.Second,
	)
}

func (x *xWindow) move(px, py float64, _ []Button, _ bool) error {
	if xl.fakeMotion(x.dpy, -1, int32(px), int32(py), 0) == 0 {
		return fmt.Errorf("%w: XTestFakeMotionEvent failed", ErrUnsupported)
	}
	xl.flush(x.dpy)
	return nil
}

// xButtons are the core protocol buttons: 1 left, 2 middle, 3 right.
var xButtons = [...]uint32{ButtonLeft: 1, ButtonRight: 3, ButtonMiddle: 2}

func (x *xWindow) button(_, _ float64, b Button, down bool) error {
	if err := validateButton(b); err != nil {
		return err
	}
	defer xl.flush(x.dpy)
	return x.fakeButton(xButtons[b], down)
}

func (x *xWindow) fakeButton(b uint32, down bool) error {
	if xl.fakeButton(x.dpy, b, xBool(down), 0) == 0 {
		return fmt.Errorf("%w: XTestFakeButtonEvent failed", ErrUnsupported)
	}
	return nil
}

func xBool(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

// wheel clicks buttons 4 and 5 (up, down) and 6 and 7 (left, right), one
// press and release per notch.
func (x *xWindow) wheel(_, _ float64, dx, dy int) error {
	defer xl.flush(x.dpy)
	click := func(button uint32, n int) error {
		if n < 0 {
			button--
			n = -n
		}
		for range n {
			if err := x.fakeButton(button, true); err != nil {
				return err
			}
			if err := x.fakeButton(button, false); err != nil {
				return errors.Join(err, x.fakeButton(button, false))
			}
		}
		return nil
	}
	if err := click(5, dy); err != nil {
		return err
	}
	return click(7, dx)
}

func (x *xWindow) scroll(_, _, _, _ float64, _ Phase) error {
	return fmt.Errorf("%w: X11 has no precise scroll input without XInput2", ErrUnsupported)
}

var xKeys = [keyNamed]uint64{KeyTab: 0xff09, KeyReturn: 0xff0d, KeyEscape: 0xff1b, KeyBackspace: 0xff08,
	KeyDelete: 0xffff, KeySpace: 0x20, KeyLeft: 0xff51, KeyRight: 0xff53, KeyUp: 0xff52, KeyDown: 0xff54,
	KeyHome: 0xff50, KeyEnd: 0xff57, KeyPageUp: 0xff55, KeyPageDown: 0xff56, KeyF10: 0xffc7}

// xModKeys are the keysyms of the left modifier keys.
var xModKeys = [...]uint64{ModShift: 0xffe1, ModControl: 0xffe3, ModAlt: 0xffe9, ModMeta: 0xffeb}

func (x *xWindow) code(sym uint64) (uint32, error) {
	kc := uint32(xl.keysymToCode(x.dpy, sym))
	if kc == 0 {
		return 0, fmt.Errorf("%w: keysym %#x is not in the keymap", ErrUnsupported, sym)
	}
	return kc, nil
}

func (x *xWindow) fake(sym uint64, down bool) error {
	kc, err := x.code(sym)
	if err != nil {
		return err
	}
	if xl.fakeKey(x.dpy, kc, xBool(down), 0) == 0 {
		return fmt.Errorf("%w: XTestFakeKeyEvent failed", ErrUnsupported)
	}
	return nil
}

func (x *xWindow) key(k Key, mods Mods, down bool) error {
	var sym uint64
	switch {
	case k < keyNamed && k != 0:
		sym = xKeys[k]
	case k != 0 && Char(rune(k)) == k:
		sym = uint64(k) // Latin-1 keysyms equal their code points
	default:
		return fmt.Errorf("%w: key %v", ErrUnsupported, k)
	}
	defer xl.flush(x.dpy)
	return chord(&x.mods, mods, down, x.keySender(sym))
}

func (x *xWindow) keySender(sym uint64) sendKeys {
	return func(keys []Mods, down bool) (int, error) {
		for i, m := range keys {
			s := sym
			if m != 0 {
				s = xModKeys[m]
			}
			if err := x.fake(s, down); err != nil {
				return i, err
			}
		}
		return len(keys), nil
	}
}

// text types r with the key that has it in the current keymap, with
// Shift if r is on the shifted level.
func (x *xWindow) text(r rune) error {
	if r < 0x20 || (r > 0x7e && r < 0xa0) || r > 0xff {
		return fmt.Errorf("%w: X11 types only Latin-1 characters, not %q", ErrUnsupported, r)
	}
	sym := uint64(r)
	kc, err := x.code(sym)
	if err != nil {
		return err
	}
	var mods Mods
	switch sym {
	case xl.codeToKeysym(x.dpy, kc, 0, 0):
	case xl.codeToKeysym(x.dpy, kc, 0, 1):
		mods = ModShift &^ x.mods
	default:
		return fmt.Errorf("%w: %q needs a keymap level other than Shift", ErrUnsupported, r)
	}
	defer xl.flush(x.dpy)
	send := x.keySender(sym)
	if err := chord(&x.mods, mods, true, send); err != nil {
		return err
	}
	return chord(&x.mods, mods, false, send)
}
