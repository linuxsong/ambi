//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
)

// Real X11 tests need a running X server with XTEST (see
// scripts/linux/x11-test.sh) and AMBI_X11_TESTS=1.
func requireX11(t *testing.T) {
	t.Helper()
	if os.Getenv("AMBI_X11_TESTS") != "1" {
		t.Skip("set AMBI_X11_TESTS=1 with DISPLAY pointing at a disposable X server")
	}
}

func TestEventLayouts(t *testing.T) {
	check := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	var key xKeyEvent
	var motion xMotionEvent
	var cross xCrossingEvent
	var focus xFocusChangeEvent
	var expose xExposeEvent
	var conf xConfigureEvent
	var cm xClientMessageEvent
	var sreq xSelectionRequestEvent
	var sel xSelectionEvent
	var prop xPropertyEvent
	var xerr xErrorEvent
	var attrs xSetWindowAttributes
	var hints xSizeHints
	check("sizeof XEvent", unsafe.Sizeof(xEvent{}), 192)
	check("XAnyEvent.window", unsafe.Offsetof(xAnyEvent{}.Window), 32)
	check("XKeyEvent.time", unsafe.Offsetof(key.Time), 56)
	check("XKeyEvent.x", unsafe.Offsetof(key.X), 64)
	check("XKeyEvent.state", unsafe.Offsetof(key.State), 80)
	check("XKeyEvent.keycode", unsafe.Offsetof(key.Keycode), 84)
	check("XButtonEvent.button", unsafe.Offsetof(xButtonEvent{}.Button), 84)
	check("XMotionEvent.state", unsafe.Offsetof(motion.State), 80)
	check("XMotionEvent.same_screen", unsafe.Offsetof(motion.SameScreen), 88)
	check("XCrossingEvent.detail", unsafe.Offsetof(cross.Detail), 84)
	check("XCrossingEvent.state", unsafe.Offsetof(cross.State), 96)
	check("XFocusChangeEvent.mode", unsafe.Offsetof(focus.Mode), 40)
	check("XExposeEvent.count", unsafe.Offsetof(expose.Count), 56)
	check("XConfigureEvent.window", unsafe.Offsetof(conf.Window), 40)
	check("XConfigureEvent.width", unsafe.Offsetof(conf.Width), 56)
	check("XConfigureEvent.above", unsafe.Offsetof(conf.Above), 72)
	check("XClientMessageEvent.format", unsafe.Offsetof(cm.Format), 48)
	check("XClientMessageEvent.data", unsafe.Offsetof(cm.Data), 56)
	check("XSelectionRequestEvent.requestor", unsafe.Offsetof(sreq.Requestor), 40)
	check("XSelectionRequestEvent.time", unsafe.Offsetof(sreq.Time), 72)
	check("XSelectionEvent.property", unsafe.Offsetof(sel.Property), 56)
	check("XPropertyEvent.state", unsafe.Offsetof(prop.State), 56)
	check("XErrorEvent.error_code", unsafe.Offsetof(xerr.ErrorCode), 32)
	check("sizeof XSetWindowAttributes", unsafe.Sizeof(attrs), 112)
	check("XSetWindowAttributes.event_mask", unsafe.Offsetof(attrs.EventMask), 72)
	check("XSetWindowAttributes.cursor", unsafe.Offsetof(attrs.Cursor), 104)
	var wa xWindowAttributes
	check("sizeof XWindowAttributes", unsafe.Sizeof(wa), 136)
	check("XWindowAttributes.colormap", unsafe.Offsetof(wa.Colormap), 80)
	check("XWindowAttributes.map_state", unsafe.Offsetof(wa.MapState), 92)
	check("XWindowAttributes.your_event_mask", unsafe.Offsetof(wa.YourEventMask), 104)
	check("XWindowAttributes.screen", unsafe.Offsetof(wa.Screen), 128)
	check("sizeof XSizeHints", unsafe.Sizeof(hints), 80)
	check("XSizeHints.min_width", unsafe.Offsetof(hints.MinWidth), 24)
	check("XSizeHints.max_width", unsafe.Offsetof(hints.MaxWidth), 32)
	check("XSizeHints.win_gravity", unsafe.Offsetof(hints.WinGravity), 72)
	var mode xrrModeInfo
	var res xrrScreenResources
	var crtc xrrCrtcInfo
	var output xrrOutputInfo
	check("sizeof XRRModeInfo", unsafe.Sizeof(mode), 80)
	check("XRRModeInfo.dotClock", unsafe.Offsetof(mode.dotClock), 16)
	check("XRRModeInfo.hTotal", unsafe.Offsetof(mode.hTotal), 32)
	check("XRRModeInfo.vTotal", unsafe.Offsetof(mode.vTotal), 48)
	check("XRRModeInfo.name", unsafe.Offsetof(mode.name), 56)
	check("XRRModeInfo.modeFlags", unsafe.Offsetof(mode.modeFlags), 72)
	check("sizeof XRRScreenResources", unsafe.Sizeof(res), 64)
	check("XRRScreenResources.crtcs", unsafe.Offsetof(res.crtcs), 24)
	check("XRRScreenResources.nmode", unsafe.Offsetof(res.nmode), 48)
	check("XRRScreenResources.modes", unsafe.Offsetof(res.modes), 56)
	check("sizeof XRRCrtcInfo", unsafe.Sizeof(crtc), 64)
	check("XRRCrtcInfo.width", unsafe.Offsetof(crtc.width), 16)
	check("XRRCrtcInfo.mode", unsafe.Offsetof(crtc.mode), 24)
	check("XRRCrtcInfo.noutput", unsafe.Offsetof(crtc.noutput), 36)
	check("XRRCrtcInfo.possible", unsafe.Offsetof(crtc.possible), 56)
	check("sizeof XRROutputInfo", unsafe.Sizeof(output), 96)
	check("XRROutputInfo.crtc", unsafe.Offsetof(output.crtc), 8)
	check("XRROutputInfo.name", unsafe.Offsetof(output.name), 16)
	check("XRROutputInfo.nameLen", unsafe.Offsetof(output.nameLen), 24)
	check("XRROutputInfo.mmWidth", unsafe.Offsetof(output.mmWidth), 32)
	check("XRROutputInfo.connection", unsafe.Offsetof(output.connection), 48)
	check("XRROutputInfo.ncrtc", unsafe.Offsetof(output.ncrtc), 52)
	check("XRROutputInfo.crtcs", unsafe.Offsetof(output.crtcs), 56)
	check("XRROutputInfo.nmode", unsafe.Offsetof(output.nmode), 80)
	check("XRROutputInfo.modes", unsafe.Offsetof(output.modes), 88)
}

func TestX11ShortcutUsesEventLayout(t *testing.T) {
	base := [...]uint64{'y', 'z', 0x01000436, '1'}
	effective := [...]uint64{'Y', 'Z', 0x01000416, '!'}
	x := &xlibAPI{
		keycodeToKeysym: func(_ uintptr, code uint8, group, level int32) uint64 {
			if code != 29 || level != 0 {
				t.Fatalf("keycode=%d level=%d", code, level)
			}
			return base[group]
		},
		lookupString: func(ev *xEvent, _ *byte, _ int32, sym *uint64, _ uintptr) int32 {
			*sym = effective[eventAs[xKeyEvent](ev).State>>13&3]
			return 0
		},
	}
	p := &plat{x: x, held: make(map[uint32]string), detectableRepeat: true}
	h := &recorder{}
	w := &window{p: p, h: h}
	for group, want := range []string{"y", "z", "ж", "1"} {
		h.keys = nil
		var ev xEvent
		e := eventAs[xKeyEvent](&ev)
		e.Keycode = 29
		e.State = uint32(group)<<13 | stateControl | stateShift | 1<<8
		w.keyPress(&ev)
		e.State = 0 // Layout changed while the key was down.
		w.keyRelease(&ev)
		if len(h.keys) != 2 || !h.keys[0].Down || h.keys[0].Mods != platform.ModCtrl|platform.ModShift ||
			h.keys[0].Key != want || h.keys[1].Down || h.keys[1].Key != want {
			t.Fatalf("group %d: events=%+v, want press and release on %q", group, h.keys, want)
		}
	}
}

func TestX11LayoutTextAndAltModifiers(t *testing.T) {
	for _, tc := range []struct {
		state uint32
		want  platform.KeyEvent
	}{
		{stateMod1, platform.KeyEvent{Down: true, Key: "k", Text: "k", Mods: platform.ModAlt}},
		{stateMod1 | stateShift, platform.KeyEvent{Down: true, Key: "1", Text: "!", Mods: platform.ModAlt | platform.ModShift}},
		{1 << 7, platform.KeyEvent{Down: true, Key: "q", Text: "@", TextInputCandidate: true}}, // Mod5 (AltGr).
	} {
		x := &xlibAPI{
			keycodeToKeysym: func(uintptr, uint8, int32, int32) uint64 { return uint64(tc.want.Key[0]) },
			lookupString: func(_ *xEvent, buf *byte, _ int32, sym *uint64, _ uintptr) int32 {
				*buf = tc.want.Text[0]
				*sym = uint64(*buf)
				return 1
			},
		}
		h := &recorder{}
		w := &window{p: &plat{x: x, held: make(map[uint32]string)}, h: h}
		var ev xEvent
		e := eventAs[xKeyEvent](&ev)
		e.Keycode, e.State = 29, tc.state
		w.keyPress(&ev)
		var texts []string
		if tc.want.TextInputCandidate {
			texts = []string{tc.want.Text}
		}
		if len(h.keys) != 1 || h.keys[0] != tc.want || !slices.Equal(h.texts, texts) {
			t.Errorf("state %#x: keys %+v, texts %q, want %+v", tc.state, h.keys, h.texts, tc.want)
		}
	}
}

// recorder is a platform.Handler that records events. All fields are only
// touched on the UI thread (tests read them through harness.do).
type recorder struct {
	frames        int
	info          platform.FrameInfo // of the last Frame
	resized       [][3]float32
	pointers      []platform.PointerEvent
	scrolls       []platform.ScrollEvent
	keys          []platform.KeyEvent
	texts         []string
	preedits      []preeditCall
	log           []string // Text and Preedit calls in order ("text:..", "preedit:..")
	focus         []bool
	visibility    []bool
	stateChanges  int
	moves         int
	closeRequests int
	closed        int
	allowClose    bool
	consume       map[string]bool
	onFrame       func()
	onKey         func(platform.KeyEvent)
	onClosed      func()
}

type preeditCall struct {
	text  string
	caret int
}

func (r *recorder) Frame(info platform.FrameInfo) {
	r.frames++
	r.info = info
	if r.onFrame != nil {
		r.onFrame()
	}
}
func (r *recorder) Resized(w, h, s float32)         { r.resized = append(r.resized, [3]float32{w, h, s}) }
func (r *recorder) Pointer(e platform.PointerEvent) { r.pointers = append(r.pointers, e) }
func (r *recorder) Scroll(e platform.ScrollEvent)   { r.scrolls = append(r.scrolls, e) }
func (r *recorder) Key(e platform.KeyEvent) bool {
	r.keys = append(r.keys, e)
	if r.onKey != nil {
		r.onKey(e)
	}
	return r.consume[e.Key]
}
func (r *recorder) Text(s string) {
	r.texts = append(r.texts, s)
	r.log = append(r.log, "text:"+s)
}
func (r *recorder) Preedit(e platform.PreeditEvent) {
	r.preedits = append(r.preedits, preeditCall{e.Text, e.SelEnd})
	r.log = append(r.log, "preedit:"+e.Text)
}
func (r *recorder) IMECommit(e platform.IMECommitEvent) {
	if e.Text != "" {
		r.texts = append(r.texts, e.Text)
	}
	r.log = append(r.log, "imecommit:"+e.Text)
}
func (r *recorder) FocusChanged(f bool)          { r.focus = append(r.focus, f) }
func (r *recorder) VisibilityChanged(v bool)     { r.visibility = append(r.visibility, v) }
func (r *recorder) StateChanged()                { r.stateChanges++ }
func (r *recorder) Moved()                       { r.moves++ }
func (r *recorder) TitleBarChanged()             {}
func (r *recorder) CloseRequested() bool         { r.closeRequests++; return r.allowClose }
func (r *recorder) AXAction(string, string)      {}
func (r *recorder) ReplaceText(int, int, string) {}
func (r *recorder) SelectText(int, int)          {}
func (r *recorder) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (r *recorder) TextRect(int, int) (x, y, w, h float32, ok bool) { return 0, 0, 0, 0, false }
func (r *recorder) TextIndexAt(float32, float32) int                { return -1 }
func (r *recorder) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (r *recorder) Closed() {
	r.closed++
	if r.onClosed != nil {
		r.onClosed()
	}
}
func (r *recorder) HostEvent(string, any) {}

// testX is a second client connection that drives the server with XTEST
// and inspects windows, like a user and a window manager would.
type testX struct {
	x          *xlibAPI
	dpy        uintptr
	root       uint64
	fakeMotion func(dpy uintptr, screen, x, y int32, delay uint64) int32
	fakeButton func(dpy uintptr, button uint32, press int32, delay uint64) int32
	fakeKey    func(dpy uintptr, keycode uint32, press int32, delay uint64) int32
	keycode    func(dpy uintptr, sym uint64) uint8
	translate  func(dpy uintptr, src, dst uint64, x, y int32, dx, dy *int32, child *uint64) int32
	setFocus   func(dpy uintptr, w uint64, revert int32, time uint64) int32
	queryTree  func(dpy uintptr, w uint64, root, parent *uint64, children **uint64, n *uint32) int32
	geometry   func(dpy uintptr, d uint64, root *uint64, x, y *int32, w, h, border, depth *uint32) int32
	grabKeys   func(dpy uintptr, w uint64, ownerEvents, pointerMode, keyboardMode int32, time uint64) int32
	ungrabKeys func(dpy uintptr, time uint64) int32

	grabPointer   func(dpy uintptr, w uint64, ownerEvents int32, eventMask uint32, pointerMode, keyboardMode int32, confineTo, cursor, time uint64) int32
	ungrabPointer func(dpy uintptr, time uint64) int32
}

func openTestX(t *testing.T, x *xlibAPI) *testX {
	t.Helper()
	xtst, err := purego.Dlopen("libXtst.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	xl, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	tx := &testX{x: x}
	purego.RegisterLibFunc(&tx.fakeMotion, xtst, "XTestFakeMotionEvent")
	purego.RegisterLibFunc(&tx.fakeButton, xtst, "XTestFakeButtonEvent")
	purego.RegisterLibFunc(&tx.fakeKey, xtst, "XTestFakeKeyEvent")
	purego.RegisterLibFunc(&tx.keycode, xl, "XKeysymToKeycode")
	purego.RegisterLibFunc(&tx.translate, xl, "XTranslateCoordinates")
	purego.RegisterLibFunc(&tx.setFocus, xl, "XSetInputFocus")
	purego.RegisterLibFunc(&tx.queryTree, xl, "XQueryTree")
	purego.RegisterLibFunc(&tx.geometry, xl, "XGetGeometry")
	purego.RegisterLibFunc(&tx.grabKeys, xl, "XGrabKeyboard")
	purego.RegisterLibFunc(&tx.ungrabKeys, xl, "XUngrabKeyboard")
	purego.RegisterLibFunc(&tx.grabPointer, xl, "XGrabPointer")
	purego.RegisterLibFunc(&tx.ungrabPointer, xl, "XUngrabPointer")
	if tx.dpy = x.openDisplay(0); tx.dpy == 0 {
		t.Fatal("test connection: cannot open display")
	}
	tx.root = x.rootWindow(tx.dpy, x.defaultScreen(tx.dpy))
	t.Cleanup(func() { x.closeDisplay(tx.dpy) })
	return tx
}

func (tx *testX) sync() { tx.x.sync(tx.dpy, 0) }

func (tx *testX) motion(x, y int32) { tx.fakeMotion(tx.dpy, -1, x, y, 0); tx.sync() }

func (tx *testX) button(b uint32, press bool) {
	tx.fakeButton(tx.dpy, b, b2i(press), 0)
	tx.sync()
}

func (tx *testX) click(b uint32) { tx.button(b, true); tx.button(b, false) }

// tryGrabPointer reports whether the test connection can take an active
// pointer grab, and releases it at once. It fails while another client,
// such as a window manager in a system move or resize, holds one.
func (tx *testX) tryGrabPointer() bool {
	const grabModeAsync, grabSuccess = 1, 0
	if tx.grabPointer(tx.dpy, tx.root, 0, 0, grabModeAsync, grabModeAsync, 0, 0, 0) != grabSuccess {
		return false
	}
	tx.ungrabPointer(tx.dpy, 0)
	tx.sync()
	return true
}

// key fakes a key event; it panics (failing the script) for unmapped keysyms.
func (tx *testX) key(sym uint64, press bool) {
	kc := tx.keycode(tx.dpy, sym)
	if kc == 0 {
		panic(fmt.Sprintf("no keycode for keysym %#x", sym))
	}
	tx.fakeKey(tx.dpy, uint32(kc), b2i(press), 0)
	tx.sync()
}

func (tx *testX) tap(sym uint64) { tx.key(sym, true); tx.key(sym, false) }

func (tx *testX) origin(w uint64) (int32, int32) {
	var x, y int32
	var child uint64
	tx.translate(tx.dpy, w, tx.root, 0, 0, &x, &y, &child)
	return x, y
}

func (tx *testX) size(w uint64) (uint32, uint32) {
	var root uint64
	var x, y int32
	var width, height, border, depth uint32
	tx.geometry(tx.dpy, w, &root, &x, &y, &width, &height, &border, &depth)
	return width, height
}

func (tx *testX) exists(w uint64) bool {
	var root, parent uint64
	var children *uint64
	var n uint32
	if tx.queryTree(tx.dpy, tx.root, &root, &parent, &children, &n) == 0 {
		return false
	}
	if children == nil {
		return false
	}
	defer tx.x.free(unsafe.Pointer(children))
	return slices.Contains(unsafe.Slice(children, n), w)
}

func (tx *testX) property(w, prop uint64) ([]byte, uint64) {
	var typ, nitems, after uint64
	var format int32
	var data *byte
	tx.x.getWindowProperty(tx.dpy, w, prop, 0, 1<<20, 0, anyPropertyType, &typ, &format, &nitems, &after, &data)
	if data == nil {
		return nil, typ
	}
	defer tx.x.free(unsafe.Pointer(data))
	size := int(nitems)
	if format == 32 {
		size *= 8
	}
	return append([]byte(nil), unsafe.Slice(data, size)...), typ
}

// sendDelete delivers WM_DELETE_WINDOW like a window manager does.
func (tx *testX) sendDelete(w uint64, a *atoms) {
	var ev xEvent
	cm := eventAs[xClientMessageEvent](&ev)
	cm.Type, cm.Window, cm.MessageType, cm.Format = evClientMessage, w, a.wmProtocols, 32
	cm.Data[0] = int64(a.wmDeleteWindow)
	tx.x.sendEvent(tx.dpy, w, 0, 0, &ev)
	tx.sync()
}

func b2i(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

func longs(b []byte) []int64 {
	out := make([]int64, len(b)/8)
	for i := range out {
		out[i] = *(*int64)(unsafe.Pointer(&b[i*8]))
	}
	return out
}

// harness runs a platform on the test goroutine (the UI thread) while a
// script goroutine drives it through Post, like other goroutines would.
type harness struct {
	t  *testing.T
	p  *plat
	tx *testX
}

func runHarness(t *testing.T, script func(h *harness)) *plat {
	t.Helper()
	return runHarnessWithPlatform(t, New, script)
}

func runHarnessWithPlatform(t *testing.T, newPlatform func() (platform.Platform, error), script func(h *harness)) *plat {
	t.Helper()
	requireX11(t)
	pl, err := newPlatform()
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*plat)
	h := &harness{t: t, p: p, tx: openTestX(t, p.x)}
	t.Logf("scale %v, input method %v, detectable auto-repeat %v, max property %d bytes", p.scale, p.im != 0, p.detectableRepeat, p.maxPropBytes)
	go func() {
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
	errorsBefore := xErrors.Load()
	if err := p.Run(nil); err != nil {
		t.Fatal(err)
	}
	if n := xErrors.Load() - errorsBefore; n != 0 {
		t.Errorf("%d X protocol errors", n)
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

// waitFor polls cond on the UI thread; on timeout it fails with the
// optional dump of the recorded state.
func (h *harness) waitFor(what string, cond func() bool, dump ...func() string) {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var ok bool
		h.do(func() { ok = cond() })
		if ok {
			return
		}
		if time.Now().After(deadline) {
			state := ""
			for _, d := range dump {
				h.do(func() { state += "\n" + d() })
			}
			h.fatalf("timed out waiting for %s%s", what, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *harness) open(opts platform.WindowOptions, r platform.Handler) *window {
	h.t.Helper()
	var pw platform.Window
	var err error
	h.do(func() { pw, err = h.p.NewWindow(opts, r) })
	if err != nil {
		h.fatalf("NewWindow: %v", err)
	}
	w := pw.(*window)
	h.waitFor("MapNotify", func() bool { return w.isMapped() })
	return w
}

func TestX11WindowLifecycle(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		r := &recorder{}
		title := "Ambi — 窗口测试"
		w := h.open(platform.WindowOptions{Title: title, Width: 320, Height: 200, MinWidth: 100, MinHeight: 80, Resizable: true}, r)
		s := p.scale
		var lw, lh, ls float32
		var target platform.SurfaceTarget
		h.do(func() { lw, lh, ls = w.Size(); target = w.Target() })
		if lw != 320 || lh != 200 || ls != s {
			t.Errorf("Size = %v x %v @ %v", lw, lh, ls)
		}
		if target != (platform.SurfaceTarget{Kind: platform.SurfaceXlib, XDisplay: p.dpy, XWindow: w.id}) {
			t.Errorf("Target = %+v", target)
		}
		if gw, gh := tx.size(w.id); gw != physical(320, s) || gh != physical(200, s) {
			t.Errorf("X geometry %dx%d", gw, gh)
		}
		if got, typ := tx.property(w.id, p.atoms.netWMName); string(got) != title || typ != p.atoms.utf8String {
			t.Errorf("_NET_WM_NAME = %q (type %d)", got, typ)
		}
		if got, _ := tx.property(w.id, xaWMName); string(got) != title {
			t.Errorf("WM_NAME = %q", got)
		}
		if got, _ := tx.property(w.id, xaWMClass); !strings.HasSuffix(string(got), "\x00") || strings.Count(string(got), "\x00") != 2 {
			t.Errorf("WM_CLASS = %q", got)
		}
		if hints := longs(first(tx.property(w.id, 40))); len(hints) < 9 || hints[0]&pMinSize == 0 || hints[0]&pMaxSize != 0 ||
			hints[5] != int64(physical(100, s)) || hints[6] != int64(physical(80, s)) {
			t.Errorf("WM_NORMAL_HINTS = %v", hints)
		}
		if protocols := longs(first(tx.property(w.id, p.atoms.wmProtocols))); !slices.Contains(protocols, int64(p.atoms.wmDeleteWindow)) {
			t.Errorf("WM_PROTOCOLS = %v", protocols)
		}
		h.do(func() { w.SetTitle("plain") })
		if got, typ := tx.property(w.id, xaWMName); string(got) != "plain" || typ != xaString {
			t.Errorf("WM_NAME after SetTitle = %q (type %d)", got, typ)
		}
		h.do(func() {
			for c := range platform.Cursor(len(cursorShapes)) {
				w.SetCursor(c)
			}
			w.SetCursor(platform.CursorDefault)
		})

		// Resizing (as a window manager or the user would) reports Resized once.
		tx.x.resizeWindow(tx.dpy, w.id, physical(400, s), physical(260, s))
		tx.sync()
		h.waitFor("Resized", func() bool { return len(r.resized) > 0 })
		h.do(func() {
			if want := [3]float32{400, 260, s}; !reflect.DeepEqual(r.resized, [][3]float32{want}) {
				t.Errorf("Resized = %v, want [%v]", r.resized, want)
			}
			if lw, lh, _ := w.Size(); lw != 400 || lh != 260 {
				t.Errorf("Size after resize = %v x %v", lw, lh)
			}
		})

		// A refused WM_DELETE_WINDOW keeps the window.
		tx.sendDelete(w.id, &p.atoms)
		h.waitFor("CloseRequested", func() bool { return r.closeRequests == 1 })
		h.do(func() {
			if r.closed != 0 || w.closed {
				t.Errorf("refused close closed the window")
			}
		})
		if !tx.exists(w.id) {
			t.Errorf("window destroyed after refused close")
		}

		// An accepted one closes it; Closed runs before the X window is destroyed.
		existedAtClosed := false
		h.do(func() {
			r.allowClose = true
			r.onClosed = func() { existedAtClosed = tx.exists(w.id) }
		})
		tx.sendDelete(w.id, &p.atoms)
		h.waitFor("Closed", func() bool { return r.closed > 0 })
		h.waitFor("X window destroyed", func() bool { return !tx.exists(w.id) })
		h.do(func() {
			if !existedAtClosed {
				t.Errorf("X window was already gone when Closed ran")
			}
			w.Close()
			w.RequestFrame()
			w.SetTitle("after close")
			w.SetCursor(platform.CursorText)
			w.SetTextInput(&platform.TextInput{})
			if r.closed != 1 || r.closeRequests != 2 {
				t.Errorf("closed %d times after %d requests", r.closed, r.closeRequests)
			}
			if w.Target().Kind != platform.SurfaceNone || len(p.order) != 0 || len(p.windows) != 0 {
				t.Errorf("closed window still registered")
			}
		})

		// Windows still open at Quit are closed by Run, Closed first.
		r2 := &recorder{}
		w2 := h.open(platform.WindowOptions{Title: "fixed", Width: 120, Height: 90}, r2)
		if hints := longs(first(tx.property(w2.id, 40))); len(hints) < 9 || hints[0]&(pMinSize|pMaxSize) != pMinSize|pMaxSize ||
			hints[5] != hints[7] || hints[6] != hints[8] || hints[5] != int64(physical(120, s)) {
			t.Errorf("fixed-size WM_NORMAL_HINTS = %v", hints)
		}
		h.do(func() { r2.onClosed = func() { existedAtClosed = tx.exists(w2.id) } })
		h.t.Cleanup(func() {
			if r2.closed != 1 || !existedAtClosed {
				t.Errorf("shutdown: closed %d times, window existed at Closed: %v", r2.closed, existedAtClosed)
			}
		})
	})
}

func first[A, B any](a A, _ B) A { return a }

func TestX11Input(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		r := &recorder{consume: map[string]bool{"b": true}}
		w := h.open(platform.WindowOptions{Title: "input", Width: 300, Height: 200, Resizable: true}, r)
		s := p.scale
		ox, oy := tx.origin(w.id)

		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return len(r.focus) > 0 && r.focus[len(r.focus)-1] })
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 1, ID: "field", X: 10, Y: 20, W: 120, H: 24}) })
		// The event loop focuses the context and sends the spot (syncIM).
		h.waitFor("input context synced", func() bool { return w.ic == 0 || !w.focusPending && !w.spotPending })
		h.do(func() {
			t.Logf("input context %v, focused %v, spot %+v", w.ic != 0, w.icFocused, w.spot)
			if w.ic != 0 && (!w.icFocused || w.spot != (xPoint{int16(10 * s), int16(44 * s)})) {
				t.Errorf("IME state: focused %v spot %+v", w.icFocused, w.spot)
			}
		})

		// Pointer motion, clicks, double click and other buttons.
		px, py := int32(physical(60, s)), int32(physical(40, s))
		tx.motion(ox+px, oy+py)
		h.waitFor("PointerMove", func() bool {
			n := len(r.pointers)
			return n > 0 && r.pointers[n-1] == platform.PointerEvent{Phase: platform.PointerMove, Primary: true, X: 60, Y: 40}
		})
		h.do(func() { r.pointers = nil })
		tx.click(1)
		tx.click(1)
		tx.click(3)
		tx.click(2)
		h.waitFor("8 button events", func() bool { return len(r.pointers) >= 8 })
		h.do(func() {
			ev := func(p platform.PointerPhase, b platform.PointerButton, held platform.PointerButtons, clicks int) platform.PointerEvent {
				return platform.PointerEvent{Phase: p, Primary: true, X: 60, Y: 40, Button: b, Buttons: held, Clicks: clicks}
			}
			want := []platform.PointerEvent{
				ev(platform.PointerDown, platform.PointerButtonPrimary, platform.PointerButtonsPrimary, 1),
				ev(platform.PointerUp, platform.PointerButtonPrimary, 0, 1),
				ev(platform.PointerDown, platform.PointerButtonPrimary, platform.PointerButtonsPrimary, 2),
				ev(platform.PointerUp, platform.PointerButtonPrimary, 0, 2),
				ev(platform.PointerDown, platform.PointerButtonSecondary, platform.PointerButtonsSecondary, 1),
				ev(platform.PointerUp, platform.PointerButtonSecondary, 0, 1),
				ev(platform.PointerDown, platform.PointerButtonMiddle, platform.PointerButtonsMiddle, 1),
				ev(platform.PointerUp, platform.PointerButtonMiddle, 0, 1),
			}
			if !reflect.DeepEqual(r.pointers, want) {
				t.Errorf("buttons:\n got %+v\nwant %+v", r.pointers, want)
			}
		})

		// Wheel buttons; a held modifier is reported.
		tx.click(5)
		tx.click(4)
		tx.key(0xffe1, true) // Shift_L
		tx.click(6)
		tx.click(7)
		tx.key(0xffe1, false)
		h.waitFor("4 scroll events", func() bool { return len(r.scrolls) >= 4 })
		h.do(func() {
			want := []platform.ScrollEvent{
				{X: 60, Y: 40, DY: scrollLine}, {X: 60, Y: 40, DY: -scrollLine},
				{X: 60, Y: 40, DX: -scrollLine, Mods: platform.ModShift}, {X: 60, Y: 40, DX: scrollLine, Mods: platform.ModShift},
			}
			if !reflect.DeepEqual(r.scrolls, want) {
				t.Errorf("scrolls:\n got %+v\nwant %+v", r.scrolls, want)
			}
		})

		// Keys, with the input context focused (XFilterEvent + Xutf8LookupString).
		const (
			xkShiftL   = 0xffe1
			xkControlL = 0xffe3
		)
		tx.tap('a')
		tx.tap('b') // consumed by the handler: no Text
		tx.key(xkShiftL, true)
		tx.tap('1')
		tx.key(xkShiftL, false)
		tx.key(xkControlL, true)
		tx.tap('c')
		tx.key(xkControlL, false)
		for _, sym := range []uint64{xkReturn, xkBackSpace, xkLeft, 0xffc2 /* F5 */, xkTab, xkEscape, ' '} {
			tx.tap(sym)
		}
		down := func(name, text string, mods platform.Modifiers) platform.KeyEvent {
			return platform.KeyEvent{Down: true, Key: name, Text: text, Mods: mods, TextInputCandidate: text != ""}
		}
		up := func(name string, mods platform.Modifiers) platform.KeyEvent {
			return platform.KeyEvent{Key: name, Mods: mods}
		}
		want := []platform.KeyEvent{
			down("a", "a", 0), up("a", 0),
			down("b", "b", 0), up("b", 0),
			down("1", "!", platform.ModShift), up("1", platform.ModShift),
			down("c", "", platform.ModCtrl), up("c", platform.ModCtrl),
			down("enter", "", 0), up("enter", 0),
			down("backspace", "", 0), up("backspace", 0),
			down("left", "", 0), up("left", 0),
			down("f5", "", 0), up("f5", 0),
			down("tab", "", 0), up("tab", 0),
			down("escape", "", 0), up("escape", 0),
			down("space", " ", 0), up("space", 0),
		}
		h.waitFor("key events", func() bool { return len(r.keys) >= len(want) },
			func() string { return fmt.Sprintf("keys %+v\ntexts %q", r.keys, r.texts) })
		h.do(func() {
			if !reflect.DeepEqual(r.keys, want) {
				t.Errorf("keys:\n got %+v\nwant %+v", r.keys, want)
			}
			if wantText := []string{"a", "!", " "}; !reflect.DeepEqual(r.texts, wantText) {
				t.Errorf("texts = %q, want %q", r.texts, wantText)
			}
			r.keys, r.texts = nil, nil
		})

		// Holding a key past the server's auto-repeat delay (660 ms by
		// default) yields repeated presses and a single release, both with
		// XKB detectable auto-repeat and with the queue-peeking fallback.
		for _, detectable := range []bool{true, false} {
			if !detectable {
				h.do(func() {
					var supported int32
					p.x.detectableAutoRepeat(p.dpy, 0, &supported)
					p.detectableRepeat = false
				})
			}
			tx.key('x', true)
			time.Sleep(1200 * time.Millisecond)
			tx.key('x', false)
			h.waitFor("release of held key", func() bool { return len(r.keys) > 0 && !r.keys[len(r.keys)-1].Down },
				func() string { return fmt.Sprintf("keys %+v", r.keys) })
			h.do(func() {
				n := len(r.keys)
				t.Logf("held key (detectable auto-repeat %v): %d events", detectable, n)
				if n < 3 || r.keys[0] != down("x", "x", 0) || r.keys[n-1] != up("x", 0) {
					t.Errorf("held key: %+v", r.keys)
				}
				for _, e := range r.keys[1 : n-1] {
					if e != (platform.KeyEvent{Down: true, Key: "x", Text: "x", Repeat: true, TextInputCandidate: true}) {
						t.Errorf("auto-repeat event %+v", e)
					}
				}
				if len(r.texts) != n-1 {
					t.Errorf("held key produced %d texts for %d presses", len(r.texts), n-1)
				}
				r.keys, r.texts = nil, nil
			})
		}
		h.do(func() { w.SetTextInput(nil) })
		// The event loop unfocuses the context (syncIM).
		h.waitFor("input context unfocused", func() bool { return !w.icFocused })

		// Without a focused input context plain typing still produces text.
		tx.tap('z')
		h.waitFor("z", func() bool { return len(r.keys) >= 2 })
		h.do(func() {
			if !reflect.DeepEqual(r.keys, []platform.KeyEvent{down("z", "z", 0), up("z", 0)}) || !reflect.DeepEqual(r.texts, []string{"z"}) {
				t.Errorf("unfocused IC: keys %+v texts %q", r.keys, r.texts)
			}
			r.pointers = nil
		})

		// Leaving the window and losing focus.
		tx.motion(ox+int32(physical(350, s)), oy+int32(physical(250, s)))
		h.waitFor("PointerLeave", func() bool {
			return slices.ContainsFunc(r.pointers, func(e platform.PointerEvent) bool { return e.Phase == platform.PointerLeave })
		})
		tx.setFocus(tx.dpy, 0 /* None */, 0, 0)
		tx.sync()
		h.waitFor("FocusChanged(false)", func() bool { return !r.focus[len(r.focus)-1] })
		h.do(func() {
			if !reflect.DeepEqual(r.focus, []bool{true, false}) {
				t.Errorf("focus changes = %v", r.focus)
			}
		})
	})
}

// A key whose release the window never sees must not count as held: its
// next press is a new press, not an auto-repeat. That happens when a key
// press closes the focused window (no FocusOut follows) and when another
// client grabs the keyboard while the key is down (FocusOut/FocusIn with
// NotifyGrab/NotifyUngrab, which do not change focus).
func TestX11KeyPressAfterLostRelease(t *testing.T) {
	runHarness(t, func(h *harness) {
		tx := h.tx
		ra, rb := &recorder{}, &recorder{}
		a := h.open(platform.WindowOptions{Title: "closes on w", Width: 200, Height: 100}, ra)
		b := h.open(platform.WindowOptions{Title: "stays", Width: 200, Height: 100}, rb)
		h.do(func() {
			ra.onKey = func(e platform.KeyEvent) {
				if e.Down && e.Key == "w" {
					a.Close()
				}
			}
		})
		tx.motion(1000, 700) // away from both windows: the lost release goes to the root
		tx.setFocus(tx.dpy, a.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("focus on the first window", func() bool { return len(ra.focus) > 0 && ra.focus[len(ra.focus)-1] })
		tx.key('w', true)
		h.waitFor("first window closed", func() bool { return ra.closed == 1 })
		tx.key('w', false)
		tx.setFocus(tx.dpy, b.id, 2, 0)
		tx.sync()
		h.waitFor("focus on the second window", func() bool { return len(rb.focus) > 0 && rb.focus[len(rb.focus)-1] })
		tx.tap('w')
		h.waitFor("key in the second window", func() bool { return len(rb.keys) >= 2 })
		h.do(func() {
			want := []platform.KeyEvent{{Down: true, Key: "w", Text: "w", TextInputCandidate: true}, {Key: "w"}}
			if !reflect.DeepEqual(rb.keys, want) {
				t.Errorf("after closing a window: keys %+v, want %+v", rb.keys, want)
			}
			rb.keys = nil
		})

		tx.key('q', true)
		h.waitFor("q pressed", func() bool { return len(rb.keys) == 1 })
		if tx.grabKeys(tx.dpy, tx.root, 0, 1 /* GrabModeAsync */, 1, 0) != 0 {
			h.fatalf("XGrabKeyboard failed")
		}
		tx.sync()
		tx.key('q', false) // reported to the grabbing test client
		tx.ungrabKeys(tx.dpy, 0)
		tx.sync()
		tx.tap('q')
		h.waitFor("q after the grab", func() bool { return len(rb.keys) >= 3 })
		h.do(func() {
			q := platform.KeyEvent{Down: true, Key: "q", Text: "q", TextInputCandidate: true}
			want := []platform.KeyEvent{q, q, {Key: "q"}}
			if !reflect.DeepEqual(rb.keys, want) {
				t.Errorf("after a keyboard grab: keys %+v, want %+v", rb.keys, want)
			}
			if !reflect.DeepEqual(rb.focus, []bool{true}) {
				t.Errorf("a keyboard grab changed focus: %v", rb.focus)
			}
		})
	})
}

func TestX11ScaledWindow(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	// New reads Xft.dpi from RESOURCE_MANAGER on the root window.
	d := x.openDisplay(0)
	if d == 0 {
		t.Fatal("cannot open display")
	}
	root := x.rootWindow(d, x.defaultScreen(d))
	rm := x.internAtom(d, "RESOURCE_MANAGER", 0)
	res := []byte("Xft.antialias:\t1\nXft.dpi:\t192\n")
	x.changeProperty(d, root, rm, xaString, 8, propModeReplace, &res[0], int32(len(res)))
	x.sync(d, 0)
	defer func() {
		x.deleteProperty(d, root, rm)
		x.sync(d, 0)
		x.closeDisplay(d)
	}()
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		if p.scale != 2 {
			h.fatalf("scale = %v, want 2", p.scale)
		}
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "scaled", Width: 200, Height: 100, Resizable: true}, r)
		if gw, gh := tx.size(w.id); gw != 400 || gh != 200 {
			t.Errorf("physical size %dx%d, want 400x200", gw, gh)
		}
		ox, oy := tx.origin(w.id)
		tx.motion(ox+100, oy+60)
		tx.click(1)
		h.waitFor("PointerUp", func() bool {
			return slices.ContainsFunc(r.pointers, func(e platform.PointerEvent) bool { return e.Phase == platform.PointerUp })
		})
		h.do(func() {
			// An EnterNotify at the pointer's previous position may precede
			// the motion; the motion and the click must be at 50,30.
			var moved bool
			for _, e := range r.pointers {
				moved = moved || e == platform.PointerEvent{Phase: platform.PointerMove, Primary: true, X: 50, Y: 30}
				if e.Phase != platform.PointerMove && (e.X != 50 || e.Y != 30) {
					t.Errorf("%+v, want 50,30 logical", e)
				}
			}
			if !moved {
				t.Errorf("no PointerMove at 50,30: %+v", r.pointers)
			}
			w.SetTextInput(&platform.TextInput{Session: 1, X: 20, Y: 10, W: 50, H: 30})
			if w.ic != 0 && w.spot != (xPoint{40, 80}) {
				t.Errorf("spot %+v, want {40 80}", w.spot)
			}
		})
		tx.x.resizeWindow(tx.dpy, w.id, 500, 300)
		tx.sync()
		h.waitFor("Resized", func() bool { return len(r.resized) > 0 })
		h.do(func() {
			if got := r.resized[len(r.resized)-1]; got != [3]float32{250, 150, 2} {
				t.Errorf("Resized %v, want [250 150 2]", got)
			}
		})
	})
}

func TestX11FrameContentLost(t *testing.T) {
	synctest.Test(t, testX11FrameContentLost)
}

func testX11FrameContentLost(t *testing.T) {
	p, r := &plat{}, &recorder{}
	const interval = time.Second / 60
	w := &window{p: p, h: r, interval: interval}
	p.order = []*window{w}
	now := time.Now()

	var event xEvent
	expose := eventAs[xExposeEvent](&event)
	expose.Type, expose.Count = evExpose, 1
	w.handle(&event)
	p.deliverFrames(now)
	if r.frames != 0 {
		t.Fatalf("incomplete Expose batch delivered %d frames", r.frames)
	}

	expose.Count = 0
	w.handle(&event)
	p.deliverFrames(now)
	if r.frames != 1 || !r.info.ContentLost {
		t.Fatalf("completed Expose batch delivered %d frames, last info %+v", r.frames, r.info)
	}

	// A subsequent ordinary request carries no damage and keeps the cadence.
	w.RequestFrame()
	p.deliverFrames(now)
	if r.frames != 1 {
		t.Fatalf("ordinary request delivered before its tick, got %d frames", r.frames)
	}
	p.deliverFrames(now.Add(interval))
	if r.frames != 2 || r.info.ContentLost {
		t.Fatalf("ordinary request delivered %d frames, last info %+v", r.frames, r.info)
	}

	w.RequestFrame()
	w.handle(&event)
	w.RequestFrame()
	p.deliverFrames(now.Add(2 * interval))
	p.deliverFrames(now.Add(3 * interval))
	if r.frames != 3 || !r.info.ContentLost {
		t.Fatalf("coalesced request and Expose delivered %d frames, last info %+v", r.frames, r.info)
	}

	time.Sleep(10 * time.Second)
	w.handle(&event)
	if !w.frameRequested || !w.contentLost || !w.nextFrame.Equal(time.Now()) {
		t.Fatalf("Expose after idle: requested=%v contentLost=%v due=%v", w.frameRequested, w.contentLost, w.nextFrame)
	}
}

func TestX11FrameSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &recorder{}
		const interval = time.Second / 60
		due := time.Now().Add(interval)
		w := &window{h: r, interval: interval, nextFrame: due}
		p := &plat{order: []*window{w}}
		check := func(frames int, signal, target time.Time) {
			t.Helper()
			if !platform.MeasureFrameSignal {
				signal = time.Time{}
			}
			if r.frames != frames || !r.info.Signal.Equal(signal) || !r.info.Target.Equal(target) {
				t.Fatalf("delivered %d frames, last info %+v, want %d frames, signal %v, target %v", r.frames, r.info, frames, signal, target)
			}
		}

		// Coalescing a second request must not hide a two-tick overrun.
		w.RequestFrame()
		time.Sleep(3*interval + time.Millisecond)
		w.RequestFrame()
		if !w.nextFrame.Equal(due) {
			t.Fatalf("pending deadline moved from %v to %v", due, w.nextFrame)
		}
		p.deliverFrames(time.Now())
		check(1, due, time.Now().Add(interval))

		// Only the delay after resuming belongs to the new frame.
		time.Sleep(10 * time.Second)
		resumed := time.Now()
		w.RequestFrame()
		time.Sleep(time.Millisecond)
		p.deliverFrames(time.Now())
		check(2, resumed, resumed.Add(interval))
	})
}

func TestX11PostAndFrames(t *testing.T) {
	testexcl.Exclusive(t)
	p := runHarness(t, func(h *harness) {
		p := h.p
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "frames", Width: 200, Height: 150}, r)
		h.waitFor("Expose frame", func() bool { return r.frames >= 1 })

		// Repeated requests before the frame are coalesced.
		var base int
		h.do(func() {
			base = r.frames
			w.RequestFrame()
			w.RequestFrame()
			w.RequestFrame()
		})
		h.waitFor("requested frame", func() bool { return r.frames > base })
		time.Sleep(100 * time.Millisecond)
		h.do(func() {
			if r.frames != base+1 {
				t.Errorf("3 requests produced %d frames", r.frames-base)
			}
		})

		// A continuously requesting handler is paced at the display's
		// refresh rate: not faster, and not slower either (wake-up latency
		// must not accumulate).
		const n = 60
		calls, infos := pacedFrames(h, w, r, n)
		checkFramePacing(t, "window", calls, infos)

		// Idle: the loop blocks instead of polling.
		time.Sleep(presentGuard + 200*time.Millisecond)
		var it0, it1 uint64
		h.do(func() { it0 = p.iterations })
		time.Sleep(500 * time.Millisecond)
		h.do(func() { it1 = p.iterations })
		t.Logf("idle iterations over 500ms: %d", it1-it0)
		if it1-it0 > 4 {
			t.Errorf("event loop iterated %d times while idle", it1-it0)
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

// pacedFrames requests n frames back to back and returns when each Frame
// was called and its FrameInfo.
func pacedFrames(h *harness, w *window, r *recorder, n int) ([]time.Time, []platform.FrameInfo) {
	h.t.Helper()
	var calls []time.Time
	var infos []platform.FrameInfo
	h.do(func() {
		r.onFrame = func() {
			calls, infos = append(calls, time.Now()), append(infos, r.info)
			if len(calls) < n {
				w.RequestFrame()
			}
		}
		w.RequestFrame()
	})
	h.waitFor("paced frames", func() bool { return len(calls) == n })
	h.do(func() { r.onFrame = nil })
	return calls, infos
}

// checkFramePacing checks frames requested back to back: they arrive one
// frame interval apart on average, and each Target is the next tick of a
// fixed cadence within one interval of the call (ADR-021 2.3, D1083).
func checkFramePacing(t *testing.T, name string, calls []time.Time, infos []platform.FrameInfo) {
	t.Helper()
	n := len(calls)
	interval := infos[0].Interval
	if interval < time.Millisecond || interval > 100*time.Millisecond {
		t.Fatalf("%s: frame interval %v", name, interval)
	}
	elapsed := calls[n-1].Sub(calls[0])
	t.Logf("%s: %d frame intervals in %v (%.1f Hz, interval %v)", name, n-1, elapsed, float64(n-1)/elapsed.Seconds(), interval)
	// nextFrameDue keeps a fixed cadence grid: due_0 = infos[0].Target - interval.
	// If frame 0 woke late0 past due_0 and frame n-1 wakes on time at due_{n-1},
	// elapsed shrinks by late0 without exceeding the refresh rate.
	late0 := max(0, interval-infos[0].Target.Sub(calls[0]))
	if min := time.Duration(n-1)*interval - late0 - time.Millisecond; elapsed < min {
		t.Errorf("%s: %d frames took %v, faster than the refresh rate (min %v)", name, n, elapsed, min)
	}
	if max := time.Duration(n-1) * interval * 103 / 100; elapsed > max {
		t.Errorf("%s: %d frames took %v, slower than the refresh rate (max %v)", name, n, elapsed, max)
	}
	steady, late := 0, 0
	for i, info := range infos {
		if info.Interval != interval {
			t.Errorf("%s: frame %d interval %v, want %v", name, i, info.Interval, interval)
		}
		switch ahead := info.Target.Sub(calls[i]); {
		case ahead > interval:
			t.Errorf("%s: frame %d Target %v ahead, more than an interval", name, i, ahead)
		case ahead <= 0:
			late++
		}
		if i == 0 {
			continue
		}
		switch d := info.Target.Sub(infos[i-1].Target); {
		case d < interval:
			t.Errorf("%s: frame %d Target %v after the previous one, less than an interval", name, i, d)
		case d == interval:
			steady++
		}
	}
	if late > n/10 {
		t.Errorf("%s: %d of %d frames called after their Target", name, late, n)
	}
	if steady < (n-1)*9/10 {
		t.Errorf("%s: only %d of %d Targets one interval apart", name, steady, n-1)
	}
}

// Each window keeps its own cadence: a second window animating at the same
// time does not slow the first down or share its Targets' timing errors.
func TestX11FramePacingTwoWindows(t *testing.T) {
	runHarness(t, func(h *harness) {
		r1, r2 := &recorder{}, &recorder{}
		w1 := h.open(platform.WindowOptions{Title: "one", Width: 200, Height: 150}, r1)
		w2 := h.open(platform.WindowOptions{Title: "two", Width: 200, Height: 150}, r2)
		h.waitFor("Expose frames", func() bool { return r1.frames >= 1 && r2.frames >= 1 })
		const n = 60
		var calls2 []time.Time
		var infos2 []platform.FrameInfo
		h.do(func() {
			r2.onFrame = func() {
				calls2, infos2 = append(calls2, time.Now()), append(infos2, r2.info)
				if len(calls2) < n {
					w2.RequestFrame()
				}
			}
			w2.RequestFrame()
		})
		calls1, infos1 := pacedFrames(h, w1, r1, n)
		h.waitFor("second window frames", func() bool { return len(calls2) == n })
		h.do(func() { r2.onFrame = nil })
		checkFramePacing(t, "first window", calls1, infos1)
		checkFramePacing(t, "second window", calls2, infos2)
	})
}

// Against a live server: the CRTC query returns the screen, and a window on
// it gets a plausible interval. Xvfb's modes have no dot clock, so it falls
// back to defaultFrameInterval there.
func TestX11RandRRates(t *testing.T) {
	testexcl.Exclusive(t)
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "randr", Width: 200, Height: 150}, r)
		h.do(func() {
			p := h.p
			if p.rr == nil {
				t.Log("no RandR 1.3: all windows use defaultFrameInterval")
				return
			}
			crtcs := p.rr.crtcRates(p.dpy, p.root)
			t.Logf("CRTCs: %+v", crtcs)
			if len(crtcs) == 0 {
				t.Error("no active CRTCs")
			}
			iv := p.frameIntervalOf(w)
			t.Logf("window interval %v", iv)
			if iv < time.Second/maxRefreshRate || iv > time.Second/minRefreshRate {
				t.Errorf("frame interval %v out of range", iv)
			}
			w.rateStale = false
		})

		// Switching the CRTC off and on sends RandR events, which drop the
		// cached CRTCs and mark every window's interval stale. Only done on
		// Xvfb, whose single output is named "screen".
		xrandr, mode := xvfbMode()
		var hasRR bool
		h.do(func() { hasRR = h.p.rr != nil })
		if xrandr == "" || !hasRR {
			t.Log("not Xvfb with xrandr: RandR events not checked")
			return
		}
		restore := func() { exec.Command(xrandr, "--output", "screen", "--mode", mode).Run() }
		defer restore()
		// Xvfb disables the CRTC, then rejects the 0x0 screen size.
		exec.Command(xrandr, "--output", "screen", "--off").Run()
		h.waitFor("RandR event for the disabled CRTC", func() bool {
			return w.rateStale && (!h.p.crtcsValid || len(h.p.crtcs) == 0)
		})
		h.do(func() {
			if crtcs := h.p.rr.crtcRates(h.p.dpy, h.p.root); len(crtcs) != 0 {
				t.Errorf("CRTCs after --off: %+v", crtcs)
			}
			if iv := h.p.frameIntervalOf(w); iv != defaultFrameInterval {
				t.Errorf("interval without an active CRTC %v, want %v", iv, defaultFrameInterval)
			}
			w.rateStale = false
		})
		restore()
		h.waitFor("RandR event for the enabled CRTC", func() bool {
			return w.rateStale && (!h.p.crtcsValid || len(h.p.crtcs) == 1)
		})
		h.do(func() {
			if crtcs := h.p.rr.crtcRates(h.p.dpy, h.p.root); len(crtcs) != 1 {
				t.Errorf("CRTCs after --mode %s: %+v", mode, crtcs)
			}
		})
	})
}

// xvfbMode returns the xrandr path and the current mode of Xvfb's output
// "screen", or "" when the display is not Xvfb or xrandr is missing.
func xvfbMode() (xrandr, mode string) {
	path, err := exec.LookPath("xrandr")
	if err != nil {
		return "", ""
	}
	out, err := exec.Command(path, "--current").Output()
	if err != nil {
		return "", ""
	}
	lines := strings.Split(string(out), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "screen connected ") {
			continue
		}
		for _, l := range lines[i+1:] {
			if f := strings.Fields(l); len(f) >= 2 && strings.Contains(l, "*") {
				return path, f[0]
			}
		}
	}
	return "", ""
}

// clipboardOwner is another X client that owns CLIPBOARD and, while
// serving, answers UTF8_STRING requests.
type clipboardOwner struct {
	x       *xlibAPI
	dpy     uintptr
	win     uint64
	text    []byte
	serving atomic.Bool
	stop    atomic.Bool
	done    chan struct{}
}

func newClipboardOwner(t *testing.T, x *xlibAPI, a *atoms, text string) *clipboardOwner {
	o := &clipboardOwner{x: x, text: []byte(text), done: make(chan struct{})}
	if o.dpy = x.openDisplay(0); o.dpy == 0 {
		t.Fatal("owner: cannot open display")
	}
	root := x.rootWindow(o.dpy, x.defaultScreen(o.dpy))
	var attrs xSetWindowAttributes
	o.win = x.createWindow(o.dpy, root, 0, 0, 1, 1, 0, 0, classInputOnly, 0, 0, &attrs)
	x.setSelectionOwner(o.dpy, a.clipboard, o.win, 0)
	x.sync(o.dpy, 0)
	o.serving.Store(true)
	go func() {
		defer close(o.done)
		var ev xEvent
		for !o.stop.Load() {
			if x.pending(o.dpy) == 0 {
				time.Sleep(2 * time.Millisecond)
				continue
			}
			x.nextEvent(o.dpy, &ev)
			if ev.any().Type != evSelectionRequest || !o.serving.Load() {
				continue
			}
			req := eventAs[xSelectionRequestEvent](&ev)
			prop := req.Property
			if req.Target == a.utf8String {
				x.changeProperty(o.dpy, req.Requestor, prop, a.utf8String, 8, propModeReplace, &o.text[0], int32(len(o.text)))
			} else {
				prop = 0
			}
			var reply xEvent
			n := eventAs[xSelectionEvent](&reply)
			n.Type, n.Window, n.Selection, n.Target, n.Property, n.Time = evSelectionNotify, req.Requestor, req.Selection, req.Target, prop, req.Time
			x.sendEvent(o.dpy, req.Requestor, 0, 0, &reply)
			x.flush(o.dpy)
		}
	}()
	return o
}

func (o *clipboardOwner) close() {
	o.stop.Store(true)
	<-o.done
	o.x.closeDisplay(o.dpy)
}

func TestX11Clipboard(t *testing.T) {
	runHarness(t, func(h *harness) {
		p := h.p
		text := "héllo, 世界 ✓\nsecond line"
		deadline := func() time.Time { return time.Now().Add(5 * time.Second) }
		h.do(func() {
			if _, ok := p.ReadClipboard(); ok {
				t.Errorf("empty clipboard read succeeded")
			}
			p.WriteClipboard(text)
			if got, ok := p.ReadClipboard(); !ok || got != text {
				t.Errorf("ReadClipboard = %q, %v", got, ok)
			}
			// The same text through the X server: our own SelectionRequest
			// handling answers our own conversion.
			if data, st := p.convertSelection(p.atoms.utf8String, deadline()); st != convOK || string(data) != text {
				t.Errorf("UTF8_STRING conversion = %q, %v", data, st)
			}
			data, st := p.convertSelection(p.atoms.targets, deadline())
			targets := longs(data)
			if st != convOK || !slices.Contains(targets, int64(p.atoms.utf8String)) || !slices.Contains(targets, int64(p.atoms.targets)) {
				t.Errorf("TARGETS = %v, %v", targets, st)
			}
			if data, st := p.convertSelection(p.atoms.incr, deadline()); st != convRefused {
				t.Errorf("unsupported target = %q, %v", data, st)
			}
			p.WriteClipboard("café")
			if data, st := p.convertSelection(xaString, deadline()); st != convOK || latin1ToUTF8(data) != "café" {
				t.Errorf("STRING conversion = %q, %v", data, st)
			}
			big := strings.Repeat("0123456789abcdef", 1<<16) // 1 MiB in one property
			p.WriteClipboard(big)
			if data, st := p.convertSelection(p.atoms.utf8String, deadline()); st != convOK || string(data) != big {
				t.Errorf("1 MiB conversion: %d bytes, %v", len(data), st)
			}
		})

		// Another client takes the clipboard and answers.
		owner := newClipboardOwner(t, p.x, &p.atoms, "from another client")
		defer owner.close()
		h.waitFor("SelectionClear", func() bool { return !p.clip.owned })
		h.do(func() {
			if got, ok := p.ReadClipboard(); !ok || got != "from another client" {
				t.Errorf("foreign ReadClipboard = %q, %v", got, ok)
			}
		})
		// An owner that never answers times out after about a second.
		owner.serving.Store(false)
		h.do(func() {
			t0 := time.Now()
			got, ok := p.ReadClipboard()
			d := time.Since(t0)
			t.Logf("unresponsive owner: %v after %v", ok, d)
			if ok || got != "" || d < 900*time.Millisecond || d > 3*time.Second {
				t.Errorf("unresponsive owner: %q, %v after %v", got, ok, d)
			}
		})
		// Events queued during the wait are still dispatched afterwards.
		h.do(func() { p.WriteClipboard("mine again") })
		h.do(func() {
			if got, ok := p.ReadClipboard(); !ok || got != "mine again" {
				t.Errorf("after retaking: %q, %v", got, ok)
			}
		})
	})
}

// Another client takes the clipboard just before the user copies again: its
// SelectionClear is still queued when WriteClipboard re-acquires the
// selection, and must not discard the new contents afterwards.
func TestX11ClipboardStaleSelectionClear(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		var attrs xSetWindowAttributes
		other := tx.x.createWindow(tx.dpy, tx.root, 0, 0, 1, 1, 0, 0, classInputOnly, 0, 0, &attrs)
		h.do(func() {
			p.WriteClipboard("first")
			tx.x.setSelectionOwner(tx.dpy, p.atoms.clipboard, other, 0)
			tx.sync() // the SelectionClear is now on its way to the platform
			p.WriteClipboard("second")
		})
		h.do(func() {}) // let the loop dispatch the stale SelectionClear
		h.do(func() {
			if got, ok := p.ReadClipboard(); !ok || got != "second" {
				t.Errorf("ReadClipboard = %q, %v; want \"second\" (owned %v)", got, ok, p.clip.owned)
			}
		})
		tx.x.destroyWindow(tx.dpy, other)
		tx.sync()
	})
}

func TestX11OpenFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	runHarness(t, func(h *harness) {
		open := func() ([]string, error) {
			type result struct {
				paths []string
				err   error
			}
			ch := make(chan result, 1)
			h.do(func() {
				h.p.OpenFiles(nil, platform.OpenOptions{Multiple: true}, func(paths []string, err error) { ch <- result{paths, err} })
			})
			select {
			case r := <-ch:
				return r.paths, r.err
			case <-time.After(30 * time.Second):
				h.fatalf("OpenFiles callback never ran")
			}
			return nil, nil
		}
		if paths, err := open(); paths != nil || !errors.Is(err, platform.ErrUnsupported) {
			t.Errorf("no chooser: %q, %v", paths, err)
		}
		zenity := filepath.Join(dir, "zenity")
		script := "#!/bin/sh\nprintf '/tmp/a b.log\\n/tmp/c.txt\\n'\n"
		if err := os.WriteFile(zenity, []byte(script), 0o755); err != nil {
			h.fatalf("%v", err)
		}
		if paths, err := open(); err != nil || !reflect.DeepEqual(paths, []string{"/tmp/a b.log", "/tmp/c.txt"}) {
			t.Errorf("chooser: %q, %v", paths, err)
		}
		if err := os.WriteFile(zenity, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			h.fatalf("%v", err)
		}
		if paths, err := open(); paths != nil || err != nil {
			t.Errorf("cancelled chooser: %q, %v", paths, err)
		}
		if err := os.WriteFile(zenity, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
			h.fatalf("%v", err)
		}
		if paths, err := open(); paths != nil || err == nil {
			t.Errorf("failed chooser: %q, %v", paths, err)
		}
	})
}

func TestX11SaveFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	argsFile := filepath.Join(dir, "args")
	runHarness(t, func(h *harness) {
		save := func() (string, error) {
			type result struct {
				path string
				err  error
			}
			ch := make(chan result, 1)
			h.do(func() {
				h.p.SaveFile(nil, platform.SaveOptions{Name: "out.csv", Directory: dir}, func(path string, err error) { ch <- result{path, err} })
			})
			select {
			case r := <-ch:
				return r.path, r.err
			case <-time.After(30 * time.Second):
				h.fatalf("SaveFile callback never ran")
			}
			return "", nil
		}
		if path, err := save(); path != "" || !errors.Is(err, platform.ErrUnsupported) {
			t.Errorf("no chooser: %q, %v", path, err)
		}
		zenity := filepath.Join(dir, "zenity")
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\nprintf '/tmp/a b.csv\\n'\n"
		if err := os.WriteFile(zenity, []byte(script), 0o755); err != nil {
			h.fatalf("%v", err)
		}
		if path, err := save(); err != nil || path != "/tmp/a b.csv" {
			t.Errorf("chooser: %q, %v", path, err)
		}
		if b, _ := os.ReadFile(argsFile); !strings.Contains(string(b), "--save\n") ||
			!strings.Contains(string(b), "--filename="+filepath.Join(dir, "out.csv")+"\n") {
			t.Errorf("chooser arguments:\n%s", b)
		}
		if err := os.WriteFile(zenity, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			h.fatalf("%v", err)
		}
		if path, err := save(); path != "" || err != nil {
			t.Errorf("cancelled chooser: %q, %v", path, err)
		}
	})
}

// Quitting while a chooser is open must not leave the dialog behind.
func TestX11OpenFilesQuit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	pidFile := filepath.Join(dir, "pid")
	script := "#!/bin/sh\necho $$ > '" + pidFile + "'\nexec /bin/sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "zenity"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var pid int
	t.Cleanup(func() {
		if pid > 0 {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	runHarness(t, func(h *harness) {
		h.do(func() { h.p.OpenFiles(nil, platform.OpenOptions{}, func([]string, error) {}) })
		deadline := time.Now().Add(10 * time.Second)
		for pid == 0 {
			if b, err := os.ReadFile(pidFile); err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			}
			if time.Now().After(deadline) {
				h.fatalf("chooser did not start")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("chooser (pid %d) still running after Run returned", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Activate raises the window and asks the window manager to activate it
// without X errors (the harness checks them), also after Close.
func TestX11Activate(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{}
		a := h.open(platform.WindowOptions{Title: "a", Width: 200, Height: 100}, r)
		b := h.open(platform.WindowOptions{Title: "b", Width: 200, Height: 100}, &recorder{})
		h.do(func() {
			a.Activate()
			b.Activate()
			b.Close()
			b.Activate() // closed: no-op
		})
		h.tx.sync()
	})
}

func TestWindowLookupBufferOverflowBoundaries(t *testing.T) {
	const wantSym = uint64(0x1234)
	runCase := func(firstN, firstStatus, secondN, secondStatus int32, payload string) (string, uint32, int) {
		calls := 0
		w := &window{
			ic: 1,
			p: &plat{
				x: &xlibAPI{
					utf8LookupString: func(_ uintptr, _ *xEvent, buf *byte, size int32, sym *uint64, status *int32) int32 {
						calls++
						*sym = wantSym
						dst := unsafe.Slice(buf, int(size))
						if calls == 1 {
							*status = firstStatus
							if firstStatus != bufferOverflow && firstN > 0 && firstN <= size {
								copy(dst, payload[:firstN])
							}
							return firstN
						}
						*status = secondStatus
						if secondN > 0 && secondN <= size && len(payload) >= int(secondN) {
							copy(dst, payload[:secondN])
						}
						return secondN
					},
				},
			},
		}
		var ev xEvent
		gotText, gotSym := w.lookup(&ev)
		return gotText, gotSym, calls
	}

	s63 := strings.Repeat("a", 63)
	if text, sym, calls := runCase(63, lookupChars, 0, 0, s63); text != s63 || sym != 0 || calls != 1 {
		t.Fatalf("63B lookupChars: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	s64 := strings.Repeat("b", 64)
	if text, sym, calls := runCase(64, lookupChars, 0, 0, s64); text != s64 || sym != 0 || calls != 1 {
		t.Fatalf("64B lookupChars: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	s65 := strings.Repeat("c", 65)
	if text, sym, calls := runCase(65, bufferOverflow, 65, lookupChars, s65); text != s65 || sym != 0 || calls != 2 {
		t.Fatalf("65B bufferOverflow+lookupChars: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	s128 := strings.Repeat("汉", 42) + "xy" // 128 bytes UTF-8
	if text, sym, calls := runCase(int32(len(s128)), bufferOverflow, int32(len(s128)), lookupBoth, s128); text != s128 || sym != uint32(wantSym) || calls != 2 {
		t.Fatalf("128B bufferOverflow+lookupBoth: got (%dB, %#x, calls=%d)", len(text), sym, calls)
	}

	// Malformed/defensive XIM return values must never panic.
	if text, sym, calls := runCase(0, bufferOverflow, 0, 0, ""); text != "" || sym != 0 || calls != 1 {
		t.Fatalf("overflow n=0: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	if text, sym, calls := runCase(-5, bufferOverflow, 0, 0, ""); text != "" || sym != 0 || calls != 1 {
		t.Fatalf("overflow n=-5: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	if text, sym, calls := runCase(999, lookupChars, 0, 0, ""); text != "" || sym != 0 || calls != 1 {
		t.Fatalf("lookupChars n>len: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	if text, sym, calls := runCase(999, lookupBoth, 0, 0, ""); text != "" || sym != uint32(wantSym) || calls != 1 {
		t.Fatalf("lookupBoth n>len: got (%q, %#x, calls=%d)", text, sym, calls)
	}
	if text, sym, calls := runCase(-1, lookupKeySym, 0, 0, ""); text != "" || sym != uint32(wantSym) || calls != 1 {
		t.Fatalf("lookupKeySym n=-1: got (%q, %#x, calls=%d)", text, sym, calls)
	}
}
