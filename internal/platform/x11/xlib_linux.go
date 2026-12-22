//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// Variadic Xlib entry points (XCreateIC, XGetICValues, XSetICValues,
// XSetIMValues, XVaCreateNestedList) are bound with fixed-arity signatures. purego has no
// C-variadic API, but on linux/amd64 its call trampoline zeroes %al ("no
// vector registers"), which is exactly what the SysV ABI requires of a
// variadic call whose arguments are all integers or pointers, as here.
// On linux/arm64, AAPCS64 passes variadic integers and pointers in the same
// registers and stack slots as fixed parameters. The NULL terminator is
// passed explicitly.

// xlibAPI holds the libX11 (and few libc) functions, bound once per process.
type xlibAPI struct {
	initThreads            func() int32
	openDisplay            func(name uintptr) uintptr
	closeDisplay           func(dpy uintptr) int32
	queryExtension         func(dpy uintptr, name string, opcode, events, errors *int32) int32
	getEventData           func(dpy uintptr, cookie *xiCookie) int32
	freeEventData          func(dpy uintptr, cookie *xiCookie)
	connectionNumber       func(dpy uintptr) int32
	defaultScreen          func(dpy uintptr) int32
	rootWindow             func(dpy uintptr, screen int32) uint64
	createWindow           func(dpy uintptr, parent uint64, x, y int32, w, h, border uint32, depth int32, class uint32, visual uintptr, mask uint64, attrs *xSetWindowAttributes) uint64
	destroyWindow          func(dpy uintptr, w uint64) int32
	mapWindow              func(dpy uintptr, w uint64) int32
	unmapWindow            func(dpy uintptr, w uint64) int32
	withdrawWindow         func(dpy uintptr, w uint64, screen int32) int32
	moveWindow             func(dpy uintptr, w uint64, x, y int32) int32
	resizeWindow           func(dpy uintptr, w uint64, width, height uint32) int32
	moveResizeWindow       func(dpy uintptr, w uint64, x, y int32, width, height uint32) int32
	selectInput            func(dpy uintptr, w uint64, mask int64) int32
	changeProperty         func(dpy uintptr, w, prop, typ uint64, format, mode int32, data *byte, n int32) int32
	deleteProperty         func(dpy uintptr, w, prop uint64) int32
	getWindowProperty      func(dpy uintptr, w, prop uint64, offset, length int64, del int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32
	internAtom             func(dpy uintptr, name string, onlyIfExists int32) uint64
	setWMProtocols         func(dpy uintptr, w uint64, protocols *uint64, count int32) int32
	setWMNormalHints       func(dpy uintptr, w uint64, hints *xSizeHints)
	setTransientForHint    func(dpy uintptr, w, propWindow uint64) int32
	bell                   func(dpy uintptr, percent int32) int32
	pending                func(dpy uintptr) int32
	eventsQueued           func(dpy uintptr, mode int32) int32
	nextEvent              func(dpy uintptr, ev *xEvent) int32
	peekEvent              func(dpy uintptr, ev *xEvent) int32
	checkTypedEvent        func(dpy uintptr, typ int32, ev *xEvent) int32
	checkTypedWindowEvent  func(dpy uintptr, w uint64, typ int32, ev *xEvent) int32
	nextRequest            func(dpy uintptr) uint64
	flush                  func(dpy uintptr) int32
	sync                   func(dpy uintptr, discard int32) int32
	filterEvent            func(ev *xEvent, w uint64) int32
	keycodeToKeysym        func(dpy uintptr, code uint8, group, level int32) uint64
	lookupString           func(ev *xEvent, buf *byte, n int32, sym *uint64, status uintptr) int32
	utf8LookupString       func(ic uintptr, ev *xEvent, buf *byte, n int32, sym *uint64, status *int32) int32
	refreshKeyboardMapping func(ev *xEvent) int32
	supportsLocale         func() int32
	setLocaleModifiers     func(mods string) uintptr
	openIM                 func(dpy, db, resName, resClass uintptr) uintptr
	closeIM                func(im uintptr) int32
	setIMValues            func(im, n1 uintptr, v1 unsafe.Pointer, end uintptr) uintptr
	getIMValues            func(im, n1 uintptr, v1 *unsafe.Pointer, end uintptr) uintptr
	registerIMWatch        func(dpy, db, resName, resClass, callback, clientData uintptr) int32
	unregisterIMWatch      func(dpy, db, resName, resClass, callback, clientData uintptr) int32
	createIC               func(im, n1, v1, n2, v2, n3, v3, n4, v4, end uintptr) uintptr
	destroyIC              func(ic uintptr)
	setICFocus             func(ic uintptr)
	unsetICFocus           func(ic uintptr)
	mbResetIC              func(ic uintptr) unsafe.Pointer
	getICValues            func(ic, n1 uintptr, v1 *uint64, end uintptr) uintptr
	setICValues            func(ic, n1 uintptr, v1 unsafe.Pointer, end uintptr) uintptr
	vaCreateNestedList     func(unused int32, n1, v1, n2, v2, n3, v3, n4, v4, end uintptr) unsafe.Pointer
	resourceManagerString  func(dpy uintptr) string
	setSelectionOwner      func(dpy uintptr, sel, owner, time uint64) int32
	getSelectionOwner      func(dpy uintptr, sel uint64) uint64
	convertSelection       func(dpy uintptr, sel, target, prop, requestor, time uint64) int32
	sendEvent              func(dpy uintptr, w uint64, propagate int32, mask int64, ev *xEvent) int32
	raiseWindow            func(dpy uintptr, w uint64) int32
	lowerWindow            func(dpy uintptr, w uint64) int32
	setInputFocus          func(dpy uintptr, w uint64, revertTo int32, time uint64) int32
	ungrabPointer          func(dpy uintptr, time uint64) int32
	queryPointer           func(dpy uintptr, w uint64, root, child *uint64, rx, ry, wx, wy *int32, mask *uint32) int32
	queryTree              func(dpy uintptr, w uint64, root, parent *uint64, children **uint64, n *uint32) int32
	grabServer             func(dpy uintptr) int32
	getWindowAttributes    func(dpy uintptr, w uint64, attrs *xWindowAttributes) int32
	getGeometry            func(dpy uintptr, d uint64, root *uint64, x, y *int32, width, height, border, depth *uint32) int32
	translateCoordinates   func(dpy uintptr, src, dst uint64, x, y int32, dx, dy *int32, child *uint64) int32
	ungrabServer           func(dpy uintptr) int32
	createFontCursor       func(dpy uintptr, shape uint32) uint64
	defineCursor           func(dpy uintptr, w, cursor uint64) int32
	freeCursor             func(dpy uintptr, cursor uint64) int32
	free                   func(p unsafe.Pointer) int32
	getAtomName            func(dpy uintptr, atom uint64) unsafe.Pointer
	setErrorHandler        func(handler uintptr) uintptr
	maxRequestSize         func(dpy uintptr) int64
	extendedMaxRequestSize func(dpy uintptr) int64
	detectableAutoRepeat   func(dpy uintptr, detectable int32, supported *int32) int32

	// libc
	setlocale func(category int32, locale string) string
	malloc    func(n uintptr) unsafe.Pointer
	cfree     func(p unsafe.Pointer)
}

var (
	xlibOnce sync.Once
	xlib     *xlibAPI
	xlibErr  error

	// xErrors counts X protocol errors reported to errorHandler.
	xErrors atomic.Int64
)

// loadXlib binds libX11 once, makes Xlib thread-safe (Mesa's Vulkan WSI uses
// the same connection from its own threads), selects a UTF-8 capable
// LC_CTYPE for XIM and installs a non-fatal X error handler.
func loadXlib() (*xlibAPI, error) {
	xlibOnce.Do(func() { xlib, xlibErr = bindXlib() })
	return xlib, xlibErr
}

func bindXlib() (*xlibAPI, error) {
	lib, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("x11: load libX11.so.6: %w", err)
	}
	libc, err := purego.Dlopen("libc.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("x11: load libc.so.6: %w", err)
	}
	x := new(xlibAPI)
	for _, f := range []struct {
		lib  uintptr
		name string
		fn   any
	}{
		{lib, "XInitThreads", &x.initThreads},
		{lib, "XOpenDisplay", &x.openDisplay},
		{lib, "XCloseDisplay", &x.closeDisplay},
		{lib, "XQueryExtension", &x.queryExtension},
		{lib, "XGetEventData", &x.getEventData},
		{lib, "XFreeEventData", &x.freeEventData},
		{lib, "XConnectionNumber", &x.connectionNumber},
		{lib, "XDefaultScreen", &x.defaultScreen},
		{lib, "XRootWindow", &x.rootWindow},
		{lib, "XCreateWindow", &x.createWindow},
		{lib, "XDestroyWindow", &x.destroyWindow},
		{lib, "XMapWindow", &x.mapWindow},
		{lib, "XNextRequest", &x.nextRequest},
		{lib, "XUnmapWindow", &x.unmapWindow},
		{lib, "XWithdrawWindow", &x.withdrawWindow},
		{lib, "XMoveWindow", &x.moveWindow},
		{lib, "XResizeWindow", &x.resizeWindow},
		{lib, "XMoveResizeWindow", &x.moveResizeWindow},
		{lib, "XSelectInput", &x.selectInput},
		{lib, "XChangeProperty", &x.changeProperty},
		{lib, "XDeleteProperty", &x.deleteProperty},
		{lib, "XGetWindowProperty", &x.getWindowProperty},
		{lib, "XInternAtom", &x.internAtom},
		{lib, "XSetWMProtocols", &x.setWMProtocols},
		{lib, "XSetWMNormalHints", &x.setWMNormalHints},
		{lib, "XSetTransientForHint", &x.setTransientForHint},
		{lib, "XBell", &x.bell},
		{lib, "XPending", &x.pending},
		{lib, "XEventsQueued", &x.eventsQueued},
		{lib, "XNextEvent", &x.nextEvent},
		{lib, "XPeekEvent", &x.peekEvent},
		{lib, "XCheckTypedEvent", &x.checkTypedEvent},
		{lib, "XCheckTypedWindowEvent", &x.checkTypedWindowEvent},
		{lib, "XFlush", &x.flush},
		{lib, "XSync", &x.sync},
		{lib, "XFilterEvent", &x.filterEvent},
		{lib, "XkbKeycodeToKeysym", &x.keycodeToKeysym},
		{lib, "XLookupString", &x.lookupString},
		{lib, "Xutf8LookupString", &x.utf8LookupString},
		{lib, "XRefreshKeyboardMapping", &x.refreshKeyboardMapping},
		{lib, "XSupportsLocale", &x.supportsLocale},
		{lib, "XSetLocaleModifiers", &x.setLocaleModifiers},
		{lib, "XOpenIM", &x.openIM},
		{lib, "XCloseIM", &x.closeIM},
		{lib, "XSetIMValues", &x.setIMValues},
		{lib, "XGetIMValues", &x.getIMValues},
		{lib, "XRegisterIMInstantiateCallback", &x.registerIMWatch},
		{lib, "XUnregisterIMInstantiateCallback", &x.unregisterIMWatch},
		{lib, "XCreateIC", &x.createIC},
		{lib, "XDestroyIC", &x.destroyIC},
		{lib, "XSetICFocus", &x.setICFocus},
		{lib, "XUnsetICFocus", &x.unsetICFocus},
		{lib, "XmbResetIC", &x.mbResetIC},
		{lib, "XGetICValues", &x.getICValues},
		{lib, "XSetICValues", &x.setICValues},
		{lib, "XVaCreateNestedList", &x.vaCreateNestedList},
		{lib, "XResourceManagerString", &x.resourceManagerString},
		{lib, "XSetSelectionOwner", &x.setSelectionOwner},
		{lib, "XGetSelectionOwner", &x.getSelectionOwner},
		{lib, "XConvertSelection", &x.convertSelection},
		{lib, "XSendEvent", &x.sendEvent},
		{lib, "XRaiseWindow", &x.raiseWindow},
		{lib, "XLowerWindow", &x.lowerWindow},
		{lib, "XSetInputFocus", &x.setInputFocus},
		{lib, "XUngrabPointer", &x.ungrabPointer},
		{lib, "XQueryPointer", &x.queryPointer},
		{lib, "XQueryTree", &x.queryTree},
		{lib, "XGrabServer", &x.grabServer},
		{lib, "XGetWindowAttributes", &x.getWindowAttributes},
		{lib, "XGetGeometry", &x.getGeometry},
		{lib, "XTranslateCoordinates", &x.translateCoordinates},
		{lib, "XUngrabServer", &x.ungrabServer},
		{lib, "XCreateFontCursor", &x.createFontCursor},
		{lib, "XDefineCursor", &x.defineCursor},
		{lib, "XFreeCursor", &x.freeCursor},
		{lib, "XFree", &x.free},
		{lib, "XGetAtomName", &x.getAtomName},
		{lib, "XSetErrorHandler", &x.setErrorHandler},
		{lib, "XMaxRequestSize", &x.maxRequestSize},
		{lib, "XExtendedMaxRequestSize", &x.extendedMaxRequestSize},
		{lib, "XkbSetDetectableAutoRepeat", &x.detectableAutoRepeat},
		{libc, "setlocale", &x.setlocale},
		{libc, "malloc", &x.malloc},
		{libc, "free", &x.cfree},
	} {
		sym, err := purego.Dlsym(f.lib, f.name)
		if err != nil {
			return nil, fmt.Errorf("x11: missing symbol %s: %w", f.name, err)
		}
		purego.RegisterFunc(f.fn, sym)
	}
	// Must precede every other Xlib call of the process (libX11 >= 1.8 also
	// does this implicitly in XOpenDisplay).
	if x.initThreads() == 0 {
		return nil, fmt.Errorf("x11: XInitThreads failed")
	}
	x.selectLocale()
	x.setErrorHandler(purego.NewCallback(errorHandler))
	return x, nil
}

const lcCtype = 0 // glibc LC_CTYPE

// selectLocale picks the environment's LC_CTYPE, falling back to C.UTF-8
// when it is plain C/POSIX, so XIM exchanges UTF-8 rather than ASCII. Only
// LC_CTYPE is changed; Go itself does not use the C locale.
func (x *xlibAPI) selectLocale() {
	set := func(name string) string { return x.setlocale(lcCtype, name) }
	cur := set("")
	if cur == "" || cur == "C" || cur == "POSIX" {
		if set("C.UTF-8") == "" {
			set("C")
		}
	}
	if x.supportsLocale() == 0 {
		set("C")
	}
}

// errorHandler replaces Xlib's default handler, which exits the process.
// Errors are counted and the first few are logged.
func errorHandler(_ uintptr, e *xErrorEvent) int32 {
	if platform.ActiveFFITripped() {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if n := xErrors.Add(1); n <= 16 {
		fmt.Fprintf(os.Stderr, "x11: X error code %d (request %d.%d, resource 0x%x)\n",
			e.ErrorCode, e.RequestCode, e.MinorCode, e.ResourceID)
	}
	return 0
}

// cString returns a NUL-terminated copy of s that stays valid while the
// returned slice is referenced (package-level names are never collected).
func cString(s string) []byte { return append([]byte(s), 0) }

func cPtr(b []byte) uintptr { return uintptr(unsafe.Pointer(&b[0])) }

// XIM attribute names; package-level so the pointers stored in nested lists
// stay valid.
var (
	xnInputStyle        = cString("inputStyle")
	xnClientWindow      = cString("clientWindow")
	xnFocusWindow       = cString("focusWindow")
	xnFilterEvents      = cString("filterEvents")
	xnPreeditAttributes = cString("preeditAttributes")
	xnSpotLocation      = cString("spotLocation")
	xnDestroyCallback   = cString("destroyCallback")
	xnQueryInputStyle   = cString("queryInputStyle")
	xnPreeditStartCB    = cString("preeditStartCallback")
	xnPreeditDoneCB     = cString("preeditDoneCallback")
	xnPreeditDrawCB     = cString("preeditDrawCallback")
	xnPreeditCaretCB    = cString("preeditCaretCallback")
)

// XIMStyle bits.
const (
	ximPreeditCallbacks = 0x0002
	ximPreeditNothing   = 0x0008
	ximStatusNothing    = 0x0400
	ximStatusNone       = 0x0800
)

// Event types (X.h).
const (
	evKeyPress         = 2
	evKeyRelease       = 3
	evButtonPress      = 4
	evButtonRelease    = 5
	evMotionNotify     = 6
	evEnterNotify      = 7
	evLeaveNotify      = 8
	evFocusIn          = 9
	evFocusOut         = 10
	evExpose           = 12
	evVisibilityNotify = 15
	evDestroyNotify    = 17
	evUnmapNotify      = 18
	evMapNotify        = 19
	evConfigureNotify  = 22
	evPropertyNotify   = 28
	evSelectionClear   = 29
	evSelectionRequest = 30
	evSelectionNotify  = 31
	evClientMessage    = 33
	evMappingNotify    = 34
)

// Event masks (X.h).
const (
	maskKeyPress         = 1 << 0
	maskKeyRelease       = 1 << 1
	maskButtonPress      = 1 << 2
	maskButtonRelease    = 1 << 3
	maskEnterWindow      = 1 << 4
	maskLeaveWindow      = 1 << 5
	maskPointerMotion    = 1 << 6
	maskExposure         = 1 << 15
	maskVisibilityChange = 1 << 16
	maskStructure        = 1 << 17
	maskFocusChange      = 1 << 21
	maskPropertyChange   = 1 << 22
)

// Miscellaneous protocol constants.
const (
	cwEventMask                        = 1 << 11
	visibilityUnobscured               = 0
	visibilityPartiallyObscured        = 1
	visibilityFullyObscured            = 2
	icccmIconicState                   = 3
	classInputOut                      = 1
	classInputOnly                     = 2
	propModeReplace                    = 0
	queuedAlready                      = 0
	queuedAfterRead                    = 1
	notifyNormal                       = 0
	notifyGrab                         = 1
	notifyUngrab                       = 2
	notifyInferior                     = 2
	propertyNewVal                     = 0
	propertyDelete                     = 1
	anyPropertyType                    = 0
	usPosition                         = 1 << 0
	pPosition                          = 1 << 2
	pSize                              = 1 << 3
	pMinSize                           = 1 << 4
	pMaxSize                           = 1 << 5
	pWinGravity                        = 1 << 9
	revertToPointerRoot                = 1
	xaAtom                             = 4
	xaCardinal                         = 6
	xaString                           = 31
	xaWindow                           = 33
	xaWMIconName                       = 37
	xaWMName                           = 39
	xaWMClass                          = 67
	xaWMTransientFor                   = 68
	isViewableState                    = 2
	xCurrentTime                uint64 = 0
	lookupChars                        = 2
	lookupKeySym                       = 3
	lookupBoth                         = 4
	bufferOverflow                     = -1
)

// xEvent is the 192-byte XEvent union; the typed views below mirror the
// Linux LP64 layouts of the event structures that are used.
type xEvent struct{ data [24]uint64 }

type xAnyEvent struct {
	Type      int32
	_         int32
	Serial    uint64
	SendEvent int32
	_         int32
	Display   uintptr
	Window    uint64
}

type xKeyEvent struct {
	xAnyEvent
	Root, Subwindow, Time uint64
	X, Y, XRoot, YRoot    int32
	State, Keycode        uint32
	SameScreen            int32
}

type xButtonEvent struct {
	xAnyEvent
	Root, Subwindow, Time uint64
	X, Y, XRoot, YRoot    int32
	State, Button         uint32
	SameScreen            int32
}

type xMotionEvent struct {
	xAnyEvent
	Root, Subwindow, Time uint64
	X, Y, XRoot, YRoot    int32
	State                 uint32
	IsHint                uint8
	_                     [3]uint8
	SameScreen            int32
}

type xCrossingEvent struct {
	xAnyEvent
	Root, Subwindow, Time uint64
	X, Y, XRoot, YRoot    int32
	Mode, Detail          int32
	SameScreen, Focus     int32
	State                 uint32
}

type xFocusChangeEvent struct {
	xAnyEvent
	Mode, Detail int32
}

type xExposeEvent struct {
	xAnyEvent
	X, Y, Width, Height, Count int32
}

type xConfigureEvent struct {
	xAnyEvent                        // Window is the event window
	Window                           uint64
	X, Y, Width, Height, BorderWidth int32
	_                                int32
	Above                            uint64
	OverrideRedirect                 int32
}

type xDestroyWindowEvent struct {
	xAnyEvent
	Window uint64
}

type xClientMessageEvent struct {
	xAnyEvent
	MessageType uint64
	Format      int32
	_           int32
	Data        [5]int64
}

type xSelectionRequestEvent struct {
	xAnyEvent                                    // Window is the owner
	Requestor, Selection, Target, Property, Time uint64
}

type xSelectionEvent struct {
	xAnyEvent                         // Window is the requestor
	Selection, Target, Property, Time uint64
}

type xSelectionClearEvent struct {
	xAnyEvent
	Selection, Time uint64
}

type xPropertyEvent struct {
	xAnyEvent
	Atom, Time uint64
	State      int32
}

type xVisibilityEvent struct {
	xAnyEvent
	State int32
}

type xErrorEvent struct {
	Type                              int32
	_                                 int32
	Display                           uintptr
	ResourceID                        uint64
	Serial                            uint64
	ErrorCode, RequestCode, MinorCode uint8
}

type xSetWindowAttributes struct {
	BackgroundPixmap, BackgroundPixel uint64
	BorderPixmap, BorderPixel         uint64
	BitGravity, WinGravity            int32
	BackingStore                      int32
	_                                 int32
	BackingPlanes, BackingPixel       uint64
	SaveUnder                         int32
	_                                 int32
	EventMask, DoNotPropagateMask     int64
	OverrideRedirect                  int32
	_                                 int32
	Colormap, Cursor                  uint64
}

// xWindowAttributes mirrors XWindowAttributes; YourEventMask is read (and
// MapState by tests).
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

type xSizeHints struct {
	Flags                  int64
	X, Y, Width, Height    int32
	MinWidth, MinHeight    int32
	MaxWidth, MaxHeight    int32
	WidthInc, HeightInc    int32
	MinAspectX, MinAspectY int32
	MaxAspectX, MaxAspectY int32
	BaseWidth, BaseHeight  int32
	WinGravity             int32
}

// xPoint is XPoint; it lives in C memory because XIM nested lists keep a
// pointer to it.
type xPoint struct{ X, Y int16 }

func (e *xEvent) any() *xAnyEvent { return (*xAnyEvent)(unsafe.Pointer(e)) }

func eventAs[T any](e *xEvent) *T { return (*T)(unsafe.Pointer(e)) }
