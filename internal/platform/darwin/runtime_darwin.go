//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// AppKit requires the process main thread. Locking in init keeps the main
// goroutine (which runs init and main) on that thread.
func init() { runtime.LockOSThread() }

var (
	loadOnce sync.Once
	loadErr  error

	objcMsgSend, pthreadMainNP uintptr
	selOcclusionState          objc.SEL
	selTimestamp               objc.SEL // CADisplayLink
	selTargetTimestamp         objc.SEL

	// Typed objc_msgSend variants for results objc.ID.Send cannot carry
	// (floating point and struct returns). Bound once at load.
	msgRect       func(objc.ID, objc.SEL) nsRect
	msgPoint      func(objc.ID, objc.SEL) nsPoint
	msgSize       func(objc.ID, objc.SEL) nsSize
	msgF64        func(objc.ID, objc.SEL) float64
	msgPtr        func(objc.ID, objc.SEL) unsafe.Pointer
	msgConvPoint  func(objc.ID, objc.SEL, nsPoint, objc.ID) nsPoint
	msgConvRect   func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect
	msgRectToRect func(objc.ID, objc.SEL, nsRect) nsRect
	msgRectToSize func(objc.ID, objc.SEL, nsRect) nsSize
	msgPointToPt  func(objc.ID, objc.SEL, nsPoint) nsPoint
	msgRange      func(objc.ID, objc.SEL) nsRange
	msgRangeAt    func(objc.ID, objc.SEL, uint64) nsRange
	msgRangeOf    func(objc.ID, objc.SEL, nsRange) nsRange
	msgSetRange   func(objc.ID, objc.SEL, nsRange)
	msgSetFrame   func(objc.ID, objc.SEL, nsRect, bool)
	// showRelativeToRect:ofView:preferredEdge: (NSSharingServicePicker).
	msgShowRelativeToRect func(objc.ID, objc.SEL, nsRect, objc.ID, uint64)
	// keyEventWithType:… has BOOL/unsigned short arguments on the stack. A
	// non-variadic binding lets purego apply Darwin's packed stack layout.
	msgKeyEvent func(cls objc.ID, sel objc.SEL, typ uint64, loc nsPoint, flags uint64, ts float64,
		window int64, ctx, chars, charsIgnoring objc.ID, repeat bool, code uint16) objc.ID
	// initWithBitmapDataPlanes:… passes its last BOOL and the arguments
	// after it on the stack (Darwin's packed layout, see msgKeyEvent).
	msgBitmapRep func(rep objc.ID, sel objc.SEL, planes uintptr, wide, high, bps, spp int64,
		hasAlpha, isPlanar bool, colorSpace objc.ID, bytesPerRow, bitsPerPixel int64) objc.ID

	// objc_msgSendSuper2 variants used by overriding methods to call the
	// superclass implementation.
	msgSuperVoid    func(sup *objcSuper, sel objc.SEL)
	msgSuperID      func(sup *objcSuper, sel objc.SEL, arg objc.ID)
	msgSuperRetID   func(sup *objcSuper, sel objc.SEL) objc.ID
	msgSuperIDRetID func(sup *objcSuper, sel objc.SEL, arg objc.ID) objc.ID
	msgSuperBool    func(sup *objcSuper, sel objc.SEL) bool
	msgSuperSetBool func(sup *objcSuper, sel objc.SEL, v bool)
	msgSuperIDBool  func(sup *objcSuper, sel objc.SEL, arg objc.ID) bool
	msgSuperRange   func(sup *objcSuper, sel objc.SEL, r nsRange)

	selGetName func(sel objc.SEL) string
	memcpyFn   func(dst unsafe.Pointer, src uintptr, n uintptr) uintptr

	cfRunLoopGetMain      func() uintptr
	cfRunLoopSourceCreate func(alloc uintptr, order int64, ctx *cfRunLoopSourceContext) uintptr
	cfRunLoopAddSource    func(rl, src, mode uintptr)
	cfRunLoopRemoveSource func(rl, src, mode uintptr)
	cfRunLoopSourceSignal func(src uintptr)
	cfRunLoopWakeUp       func(rl uintptr)
	cfRunLoopRunInMode    func(mode uintptr, seconds float64, returnAfterSourceHandled bool) int32

	cfUUIDCreateString               func(alloc, uuid uintptr) uintptr
	cfReleaseDisplay                 func(cf uintptr)
	cgDisplayCreateUUIDFromDisplayID func(displayID uint32) uintptr
	cgColorSpaceCreateWithName       func(name uintptr) uintptr
	cgColorSpaceRelease              func(cs uintptr)

	nsAccessibilityPostNotification             func(element, name objc.ID)
	nsAccessibilityPostNotificationWithUserInfo func(element, name, userInfo objc.ID)
	nsBeep                                      func()
	caCurrentMediaTime                          func() float64 // nil when QuartzCore lacks it

	kCFRunLoopDefaultMode                            uintptr // CFStringRef
	kCFRunLoopCommonModes                            uintptr // CFStringRef
	kCGColorSpaceSRGB                                uintptr // CFStringRef
	nsRunLoopCommonModes                             objc.ID // NSString*
	nsPasteboardTypeString                           objc.ID // NSString*
	nsPasteboardTypeHTML                             objc.ID // NSString*
	nsPasteboardTypePNG                              objc.ID // NSString*
	nsPasteboardTypeTIFF                             objc.ID // NSString*
	nsPasteboardTypeFileURL                          objc.ID // NSString*
	nsPasteboardTypeURL                              objc.ID // NSString*
	nsAppearanceNameAqua                             objc.ID // NSString*
	nsAppearanceNameDarkAqua                         objc.ID // NSString*
	nsCurrentLocaleDidChange                         objc.ID // NSString* NSCurrentLocaleDidChangeNotification
	nsPreferredScrollerStyleDidChange                objc.ID // NSString* NSPreferredScrollerStyleDidChangeNotification
	nsAccessibilityAnnouncementRequestedNotification objc.ID // NSString*
	nsAccessibilityAnnouncementKey                   objc.ID // NSString*
	nsAccessibilityPriorityKey                       objc.ID // NSString*
	nsKeyScreenNumber                                objc.ID // retained NSString* "NSScreenNumber"

	hasUTType bool
)

// objcSuper is struct objc_super for objc_msgSendSuper2: lookup starts at
// the superclass of class. Passing the defining class explicitly (rather
// than the receiver's dynamic class) stays correct under KVO subclassing.
type objcSuper struct {
	receiver objc.ID
	class    objc.Class
}

// cfRunLoopSourceContext is CFRunLoopSourceContext (version 0).
type cfRunLoopSourceContext struct {
	Version         int64
	Info            uintptr
	Retain          uintptr
	Release         uintptr
	CopyDescription uintptr
	Equal           uintptr
	Hash            uintptr
	Schedule        uintptr
	Cancel          uintptr
	Perform         uintptr
}

const (
	pathObjC        = "/usr/lib/libobjc.A.dylib"
	pathSystem      = "/usr/lib/libSystem.B.dylib"
	pathAppKit      = "/System/Library/Frameworks/AppKit.framework/AppKit"
	pathFoundation  = "/System/Library/Frameworks/Foundation.framework/Foundation"
	pathCF          = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"
	pathCG          = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	pathColorSync   = "/System/Library/Frameworks/ColorSync.framework/ColorSync"
	pathQuartzCore  = "/System/Library/Frameworks/QuartzCore.framework/QuartzCore"
	pathUTI         = "/System/Library/Frameworks/UniformTypeIdentifiers.framework/UniformTypeIdentifiers"
	nsUTF8Encoding  = uint64(4)
	maxStringLength = 1 << 26
)

// loadRuntime opens the system frameworks and binds functions and exported
// constants exactly once per process.
func loadRuntime() error {
	loadOnce.Do(func() { loadErr = doLoadRuntime() })
	return loadErr
}

func doLoadRuntime() error {
	open := func(path string) (uintptr, error) {
		h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return 0, fmt.Errorf("darwin: dlopen %s: %w", path, err)
		}
		return h, nil
	}
	libobjc, err := open(pathObjC)
	if err != nil {
		return err
	}
	libSystem, err := open(pathSystem)
	if err != nil {
		return err
	}
	appKit, err := open(pathAppKit)
	if err != nil {
		return err
	}
	foundation, err := open(pathFoundation)
	if err != nil {
		return err
	}
	cf, err := open(pathCF)
	if err != nil {
		return err
	}
	cg, err := open(pathCG)
	if err != nil {
		return err
	}
	quartzCore, err := open(pathQuartzCore)
	if err != nil {
		return err
	}
	if _, err := purego.Dlopen(pathUTI, purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
		hasUTType = objc.GetClass("UTType") != 0
	}

	msgSend, err := purego.Dlsym(libobjc, "objc_msgSend")
	if err != nil {
		return fmt.Errorf("darwin: objc_msgSend: %w", err)
	}
	objcMsgSend = msgSend
	selOcclusionState = sel("occlusionState")
	selTimestamp, selTargetTimestamp = sel("timestamp"), sel("targetTimestamp")
	if _, err := purego.Dlsym(quartzCore, "CACurrentMediaTime"); err == nil {
		purego.RegisterLibFunc(&caCurrentMediaTime, quartzCore, "CACurrentMediaTime")
	}
	purego.RegisterFunc(&msgRect, msgSend)
	purego.RegisterFunc(&msgPoint, msgSend)
	purego.RegisterFunc(&msgSize, msgSend)
	purego.RegisterFunc(&msgF64, msgSend)
	purego.RegisterFunc(&msgPtr, msgSend)
	purego.RegisterFunc(&msgConvPoint, msgSend)
	purego.RegisterFunc(&msgConvRect, msgSend)
	purego.RegisterFunc(&msgRectToRect, msgSend)
	purego.RegisterFunc(&msgRectToSize, msgSend)
	purego.RegisterFunc(&msgPointToPt, msgSend)
	purego.RegisterFunc(&msgRange, msgSend)
	purego.RegisterFunc(&msgRangeAt, msgSend)
	purego.RegisterFunc(&msgRangeOf, msgSend)
	purego.RegisterFunc(&msgSetRange, msgSend)
	purego.RegisterFunc(&msgSetFrame, msgSend)
	purego.RegisterFunc(&msgShowRelativeToRect, msgSend)
	purego.RegisterFunc(&msgKeyEvent, msgSend)
	purego.RegisterFunc(&msgBitmapRep, msgSend)
	initPresentationRuntime(msgSend)
	msgSendSuper2, err := purego.Dlsym(libobjc, "objc_msgSendSuper2")
	if err != nil {
		return fmt.Errorf("darwin: objc_msgSendSuper2: %w", err)
	}
	purego.RegisterFunc(&msgSuperVoid, msgSendSuper2)
	purego.RegisterFunc(&msgSuperID, msgSendSuper2)
	purego.RegisterFunc(&msgSuperRetID, msgSendSuper2)
	purego.RegisterFunc(&msgSuperIDRetID, msgSendSuper2)
	purego.RegisterFunc(&msgSuperBool, msgSendSuper2)
	purego.RegisterFunc(&msgSuperSetBool, msgSendSuper2)
	purego.RegisterFunc(&msgSuperIDBool, msgSendSuper2)
	purego.RegisterFunc(&msgSuperRange, msgSendSuper2)

	purego.RegisterLibFunc(&selGetName, libobjc, "sel_getName")
	if pthreadMainNP, err = purego.Dlsym(libSystem, "pthread_main_np"); err != nil {
		return err
	}
	purego.RegisterLibFunc(&memcpyFn, libSystem, "memcpy")
	purego.RegisterLibFunc(&cfRunLoopGetMain, cf, "CFRunLoopGetMain")
	purego.RegisterLibFunc(&cfRunLoopSourceCreate, cf, "CFRunLoopSourceCreate")
	purego.RegisterLibFunc(&cfRunLoopAddSource, cf, "CFRunLoopAddSource")
	purego.RegisterLibFunc(&cfRunLoopRemoveSource, cf, "CFRunLoopRemoveSource")
	purego.RegisterLibFunc(&cfRunLoopSourceSignal, cf, "CFRunLoopSourceSignal")
	purego.RegisterLibFunc(&cfRunLoopWakeUp, cf, "CFRunLoopWakeUp")
	purego.RegisterLibFunc(&cfRunLoopRunInMode, cf, "CFRunLoopRunInMode")
	purego.RegisterLibFunc(&cfUUIDCreateString, cf, "CFUUIDCreateString")
	purego.RegisterLibFunc(&cfReleaseDisplay, cf, "CFRelease")
	if cs, err := purego.Dlopen(pathColorSync, purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
		if sym, err := purego.Dlsym(cs, "CGDisplayCreateUUIDFromDisplayID"); err == nil {
			purego.RegisterFunc(&cgDisplayCreateUUIDFromDisplayID, sym)
		}
	}
	if cgDisplayCreateUUIDFromDisplayID == nil {
		if sym, err := purego.Dlsym(cg, "CGDisplayCreateUUIDFromDisplayID"); err == nil {
			purego.RegisterFunc(&cgDisplayCreateUUIDFromDisplayID, sym)
		}
	}
	purego.RegisterLibFunc(&cgColorSpaceCreateWithName, cg, "CGColorSpaceCreateWithName")
	purego.RegisterLibFunc(&cgColorSpaceRelease, cg, "CGColorSpaceRelease")
	if err := bindDatePreferences(cf); err != nil {
		return err
	}
	purego.RegisterLibFunc(&nsAccessibilityPostNotification, appKit, "NSAccessibilityPostNotification")
	purego.RegisterLibFunc(&nsAccessibilityPostNotificationWithUserInfo, appKit, "NSAccessibilityPostNotificationWithUserInfo")
	purego.RegisterLibFunc(&nsBeep, appKit, "NSBeep")

	if kCFRunLoopDefaultMode, err = loadPointer(cf, "kCFRunLoopDefaultMode"); err != nil {
		return err
	}
	if kCFRunLoopCommonModes, err = loadPointer(cf, "kCFRunLoopCommonModes"); err != nil {
		return err
	}
	if kCGColorSpaceSRGB, err = loadPointer(cg, "kCGColorSpaceSRGB"); err != nil {
		return err
	}
	p, err := loadPointer(foundation, "NSRunLoopCommonModes")
	if err != nil {
		return err
	}
	nsRunLoopCommonModes = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPasteboardTypeString"); err != nil {
		return err
	}
	nsPasteboardTypeString = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPasteboardTypeHTML"); err != nil {
		return err
	}
	nsPasteboardTypeHTML = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPasteboardTypePNG"); err != nil {
		return err
	}
	nsPasteboardTypePNG = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPasteboardTypeTIFF"); err != nil {
		return err
	}
	nsPasteboardTypeTIFF = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPasteboardTypeFileURL"); err != nil {
		return err
	}
	nsPasteboardTypeFileURL = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPasteboardTypeURL"); err != nil {
		return err
	}
	nsPasteboardTypeURL = objc.ID(p)
	if p, err = loadPointer(appKit, "NSAppearanceNameAqua"); err != nil {
		return err
	}
	nsAppearanceNameAqua = objc.ID(p)
	if p, err = loadPointer(appKit, "NSAppearanceNameDarkAqua"); err != nil {
		return err
	}
	nsAppearanceNameDarkAqua = objc.ID(p)
	if p, err = loadPointer(appKit, "NSPreferredScrollerStyleDidChangeNotification"); err != nil {
		return err
	}
	nsPreferredScrollerStyleDidChange = objc.ID(p)
	if p, err = loadPointer(foundation, "NSCurrentLocaleDidChangeNotification"); err != nil {
		return err
	}
	nsCurrentLocaleDidChange = objc.ID(p)
	if p, err = loadPointer(appKit, "NSAccessibilityAnnouncementRequestedNotification"); err != nil {
		return err
	}
	nsAccessibilityAnnouncementRequestedNotification = objc.ID(p)
	if p, err = loadPointer(appKit, "NSAccessibilityAnnouncementKey"); err != nil {
		return err
	}
	nsAccessibilityAnnouncementKey = objc.ID(p)
	if p, err = loadPointer(appKit, "NSAccessibilityPriorityKey"); err != nil {
		return err
	}
	nsAccessibilityPriorityKey = objc.ID(p)
	withPool(func() {
		nsKeyScreenNumber = send(nsString("NSScreenNumber"), "retain")
	})
	return nil
}

// loadPointer reads an exported pointer-sized constant (for example an
// NSString* global). The copy goes through memcpy so no uintptr is converted
// to an unsafe.Pointer on the Go side.
func loadPointer(lib uintptr, name string) (uintptr, error) {
	addr, err := purego.Dlsym(lib, name)
	if err != nil {
		return 0, fmt.Errorf("darwin: %s: %w", name, err)
	}
	var v uintptr
	memcpyFn(unsafe.Pointer(&v), addr, unsafe.Sizeof(v))
	if v == 0 {
		return 0, fmt.Errorf("darwin: %s is nil", name)
	}
	return v, nil
}

// objcBlockInvokeOffset is the byte offset of the invoke function pointer in
// Apple's Block_literal_1 ABI on 64-bit Darwin (isa, flags, reserved, invoke).
const objcBlockInvokeOffset = 2 * unsafe.Sizeof(uintptr(0))

// foreignBlockInvoke reads the invoke function pointer from an Objective-C
// block created outside Go (such as a WebKit or UserNotifications completion
// handler). It returns 0 when the block is nil, memcpy is unavailable, or the
// block carries a nil invoke pointer.
func foreignBlockInvoke(block uintptr) uintptr {
	if block == 0 || memcpyFn == nil {
		return 0
	}
	var invoke uintptr
	memcpyFn(unsafe.Pointer(&invoke), block+objcBlockInvokeOffset, unsafe.Sizeof(invoke))
	return invoke
}

// invokeForeignBlock calls a foreign Objective-C block with zero or more
// pointer-sized arguments. It returns false without calling into native code if
// the block or its invoke pointer is nil.
func invokeForeignBlock(block uintptr, args ...uintptr) bool {
	invoke := foreignBlockInvoke(block)
	if invoke == 0 {
		return false
	}
	switch len(args) {
	case 0:
		_, _, _ = purego.SyscallN(invoke, block)
	case 1:
		_, _, _ = purego.SyscallN(invoke, block, args[0])
	default:
		callArgs := make([]uintptr, 1+len(args))
		callArgs[0] = block
		copy(callArgs[1:], args)
		_, _, _ = purego.SyscallN(invoke, callArgs...)
	}
	return true
}

// isMainThread reports whether the caller runs on the process main thread.
func isMainThread() bool {
	main, _, _ := purego.SyscallN(pthreadMainNP)
	return int32(main) != 0
}

// assertMain panics when a UI-thread-only operation is called elsewhere.
// AppKit corrupts state silently in that case, so fail loudly instead.
func assertMain(op string) {
	if !isMainThread() {
		panic("darwin: " + op + " must be called on the main (UI) thread")
	}
}

// Selector cache: sel_registerName takes the runtime lock, so resolve each
// name once.
var selCache sync.Map

func sel(name string) objc.SEL {
	if v, ok := selCache.Load(name); ok {
		return v.(objc.SEL)
	}
	s := objc.RegisterName(name)
	selCache.Store(name, s)
	return s
}

// send sends a message whose result is an object, integer, or void.
func send(id objc.ID, name string, args ...any) objc.ID { return id.Send(sel(name), args...) }

// sendBool sends a message returning BOOL; only the low byte is defined.
func sendBool(id objc.ID, name string, args ...any) bool {
	return uint8(id.Send(sel(name), args...)) != 0
}

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

// withPool runs fn inside a fresh autorelease pool. Locking the goroutine to
// its OS thread guarantees that NSAutoreleasePool new and drain execute on the
// same thread even when called from non-main goroutines (LockOSThread nests
// safely on the already-locked main thread). The pool is drained only on normal
// return when no fatal FFI panic is active so Go panic unwinding never invokes
// ObjC deallocators on partially torn-down state.
func withPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	fn()
	if !platform.ActiveFFITripped() {
		send(pool, "drain")
	}
}

// nsString returns an autoreleased NSString with exactly the UTF-8 bytes of
// s (minus NUL characters, which AppKit text cannot carry). Unlike
// stringWithUTF8String: it never truncates.
func nsString(s string) objc.ID {
	s = stripNUL(s)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	b := []byte(s)
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	str := send(send(class("NSString"), "alloc"), "initWithBytes:length:encoding:", p, uint64(len(b)), nsUTF8Encoding)
	runtime.KeepAlive(b)
	if str == 0 {
		return send(class("NSString"), "string")
	}
	return send(str, "autorelease")
}

// nsStringUTF16 returns an autoreleased NSString of s whose UTF-16 indexes
// are the ones utf16Index computes: NUL characters stay and every invalid
// UTF-8 byte is one U+FFFD (nsString strips and merges them).
func nsStringUTF16(s string) objc.ID {
	u := utf16.Encode([]rune(s))
	var p unsafe.Pointer
	if len(u) > 0 {
		p = unsafe.Pointer(&u[0])
	}
	str := send(send(class("NSString"), "alloc"), "initWithCharacters:length:", p, uint64(len(u)))
	runtime.KeepAlive(u)
	return send(str, "autorelease")
}

// goString copies an NSString into Go, preserving embedded NUL characters.
func goString(str objc.ID) string {
	if str == 0 {
		return ""
	}
	n := uint64(send(str, "lengthOfBytesUsingEncoding:", nsUTF8Encoding))
	if n == 0 {
		return ""
	}
	if n > maxStringLength {
		n = maxStringLength
	}
	p := msgPtr(str, sel("UTF8String"))
	if p == nil {
		return ""
	}
	return string(unsafe.Slice((*byte)(p), n))
}

// applicationDefinedEvent returns an autoreleased NSEventTypeApplicationDefined
// event, used to make -[NSApplication run] notice -stop:.
func applicationDefinedEvent() objc.ID {
	return send(class("NSEvent"), "otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:",
		uint64(15), nsPoint{}, uint64(0), float64(0), int64(0), objc.ID(0), int16(0), int64(0), int64(0))
}
