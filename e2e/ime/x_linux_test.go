//go:build linux && !android && (amd64 || arm64)

package ime

import (
	"fmt"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// xconn is a second X connection that types and clicks through XTEST and
// inspects windows, like the user and a window manager would.
type xconn struct {
	dpy  uintptr
	root uint64

	open        func(name uintptr) uintptr
	close       func(dpy uintptr) int32
	defaultRoot func(dpy uintptr) uint64
	keycode     func(dpy uintptr, keysym uint64) uint8
	sync        func(dpy uintptr, discard int32) int32
	setFocus    func(dpy uintptr, w uint64, revert int32, time uint64) int32
	internAtom  func(dpy uintptr, name string, onlyIfExists int32) uint64
	selOwner    func(dpy uintptr, selection uint64) uint64
	queryTree   func(dpy uintptr, w uint64, root, parent *uint64, children **uint64, n *uint32) int32
	attributes  func(dpy uintptr, w uint64, attrs *xWindowAttributes) int32
	translate   func(dpy uintptr, src, dst uint64, x, y int32, dx, dy *int32, child *uint64) int32
	free        func(p unsafe.Pointer) int32
	fakeKey     func(dpy uintptr, keycode uint32, press int32, delay uint64) int32
	fakeMotion  func(dpy uintptr, screen, x, y int32, delay uint64) int32
	fakeButton  func(dpy uintptr, button uint32, press int32, delay uint64) int32
}

// xWindowAttributes is XWindowAttributes (LP64).
type xWindowAttributes struct {
	X, Y, Width, Height, BorderWidth, Depth int32
	Visual                                  uintptr
	Root                                    uint64
	Class, BitGravity, WinGravity           int32
	BackingStore                            int32
	BackingPlanes, BackingPixel             uint64
	SaveUnder                               int32
	_                                       int32
	Colormap                                uint64
	MapInstalled, MapState                  int32
	AllEventMasks, YourEventMask            int64
	DoNotPropagateMask                      int64
	OverrideRedirect                        int32
	_                                       int32
	Screen                                  uintptr
}

const isViewable = 2

func openX(t *testing.T) *xconn {
	t.Helper()
	xl, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	xt, err := purego.Dlopen("libXtst.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	x := &xconn{}
	for name, fn := range map[string]any{
		"XOpenDisplay": &x.open, "XCloseDisplay": &x.close, "XDefaultRootWindow": &x.defaultRoot,
		"XKeysymToKeycode": &x.keycode, "XSync": &x.sync, "XSetInputFocus": &x.setFocus,
		"XInternAtom": &x.internAtom, "XGetSelectionOwner": &x.selOwner, "XQueryTree": &x.queryTree,
		"XGetWindowAttributes": &x.attributes, "XTranslateCoordinates": &x.translate, "XFree": &x.free,
	} {
		purego.RegisterLibFunc(fn, xl, name)
	}
	purego.RegisterLibFunc(&x.fakeKey, xt, "XTestFakeKeyEvent")
	purego.RegisterLibFunc(&x.fakeMotion, xt, "XTestFakeMotionEvent")
	purego.RegisterLibFunc(&x.fakeButton, xt, "XTestFakeButtonEvent")
	if x.dpy = x.open(0); x.dpy == 0 {
		t.Fatal("cannot open the X display")
	}
	x.root = x.defaultRoot(x.dpy)
	t.Cleanup(func() { x.close(x.dpy) })
	return x
}

// Keysyms used by the tests besides Latin-1 characters.
const (
	keyBackSpace = 0xff08
	keyReturn    = 0xff0d
	keyEscape    = 0xff1b
	keyShiftL    = 0xffe1
	keyControl   = 0xffe3
)

// key presses and releases a key; with mods, those are held around it.
func (x *xconn) key(sym uint64, mods ...uint64) {
	code := func(s uint64) uint32 {
		c := x.keycode(x.dpy, s)
		if c == 0 {
			panic(fmt.Sprintf("no keycode for keysym %#x", s))
		}
		return uint32(c)
	}
	for _, m := range mods {
		x.fakeKey(x.dpy, code(m), 1, 0)
	}
	x.fakeKey(x.dpy, code(sym), 1, 0)
	x.fakeKey(x.dpy, code(sym), 0, 0)
	for _, m := range mods {
		x.fakeKey(x.dpy, code(m), 0, 0)
	}
	x.sync(x.dpy, 0)
	time.Sleep(40 * time.Millisecond)
}

// typeKeys types lower-case letters, digits and spaces.
func (x *xconn) typeKeys(s string) {
	for _, r := range s {
		x.key(uint64(r))
	}
}

// typeFast types like typeKeys without pausing between keys.
func (x *xconn) typeFast(s string) {
	for _, r := range s {
		c := uint32(x.keycode(x.dpy, uint64(r)))
		x.fakeKey(x.dpy, c, 1, 0)
		x.fakeKey(x.dpy, c, 0, 0)
	}
	x.sync(x.dpy, 0)
}

func (x *xconn) click(rx, ry int32) {
	x.fakeMotion(x.dpy, -1, rx, ry, 0)
	x.sync(x.dpy, 0)
	time.Sleep(40 * time.Millisecond)
	x.fakeButton(x.dpy, 1, 1, 0)
	x.sync(x.dpy, 0)
	x.fakeButton(x.dpy, 1, 0, 0)
	x.sync(x.dpy, 0)
}

func (x *xconn) focus(w uint64) {
	x.setFocus(x.dpy, w, 2 /* RevertToParent */, 0)
	x.sync(x.dpy, 0)
}

// toRoot converts window coordinates to root coordinates.
func (x *xconn) toRoot(w uint64, wx, wy int32) (int32, int32) {
	var rx, ry int32
	var child uint64
	x.translate(x.dpy, w, x.root, wx, wy, &rx, &ry, &child)
	return rx, ry
}

// hasOwner reports whether the selection (an XIM server name such as
// @server=fcitx) has an owner.
func (x *xconn) hasOwner(selection string) bool {
	return x.selOwner(x.dpy, x.internAtom(x.dpy, selection, 0)) != 0
}

type rect struct{ X, Y, W, H int32 }

// popups returns the viewable override-redirect top-level windows other
// than skip (candidate and preedit windows of input methods), in root
// coordinates.
func (x *xconn) popups(skip uint64) []rect {
	var root, parent uint64
	var children *uint64
	var n uint32
	if x.queryTree(x.dpy, x.root, &root, &parent, &children, &n) == 0 || children == nil {
		return nil
	}
	defer x.free(unsafe.Pointer(children))
	var out []rect
	for _, w := range unsafe.Slice(children, n) {
		var a xWindowAttributes
		if w == skip || x.attributes(x.dpy, w, &a) == 0 {
			continue
		}
		if a.MapState == isViewable && a.OverrideRedirect != 0 && a.Width >= 20 && a.Height >= 12 {
			out = append(out, rect{a.X, a.Y, a.Width, a.Height})
		}
	}
	return out
}

func (x *xconn) size(w uint64) (int32, int32) {
	var a xWindowAttributes
	x.attributes(x.dpy, w, &a)
	return a.Width, a.Height
}
