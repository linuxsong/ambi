//go:build darwin && !ios && arm64

package runlooptrace

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// CFRunLoopActivity bits.
const (
	activityEntry         = 1 << 0
	activityBeforeTimers  = 1 << 1
	activityBeforeSources = 1 << 2
	activityBeforeWaiting = 1 << 5
	activityAfterWaiting  = 1 << 6
	activityExit          = 1 << 7
)

const kCFStringEncodingUTF8 = 0x08000100

var (
	loadOnce sync.Once
	loadErr  error

	caCurrentMediaTime  func() float64
	msgF64              func(objc.ID, objc.SEL) float64
	msgSuperID          func(*objcSuper, objc.SEL, objc.ID)
	objectSetClass      func(objc.ID, objc.Class) objc.Class
	runLoopGetCurrent   func() uintptr
	runLoopCopyMode     func(uintptr) uintptr
	runLoopAddObserver  func(loop, observer, mode uintptr)
	observerCreate      func(alloc uintptr, activities uint64, repeats bool, order int64, callout, ctx uintptr) uintptr
	observerInvalidate  func(uintptr)
	cfRelease           func(uintptr)
	cfStringGetCString  func(s uintptr, buf *byte, size int64, encoding uint32) bool
	memcpy              func(dst unsafe.Pointer, src uintptr, n uintptr)
	commonModes         uintptr
	firstCB, lastCB     uintptr
	selTimestamp        = objc.RegisterName("timestamp")
	selType             = objc.RegisterName("type")
	selPhase            = objc.RegisterName("phase")
	selMomentumPhase    = objc.RegisterName("momentumPhase")
	selSendEvent        = objc.RegisterName("sendEvent:")
	sendEventSubclasses = map[objc.Class]objc.Class{}
	modeNameBuf         [256]byte
	ffiPanicHandler     atomic.Pointer[func(any)]
	traceFatalClaimed   atomic.Bool
	traceWriteStderr    = func(msg string) { _, _ = os.Stderr.WriteString(msg) }
	traceExit           = os.Exit
	traceHangOnLoser    = true
	traceFormatTimeout  = 250 * time.Millisecond
)

// SetPanicGuard installs a callback invoked when a panic is recovered inside
// run-loop observer or sendEvent: trampolines without creating a reverse
// dependency on internal/platform. Passing nil restores default stderr+exit(2).
func SetPanicGuard(catch func(any)) {
	if catch == nil {
		ffiPanicHandler.Store(nil)
		return
	}
	ffiPanicHandler.Store(&catch)
}

func guardCatch(val any) {
	if ptr := ffiPanicHandler.Load(); ptr != nil && *ptr != nil {
		(*ptr)(val)
		return
	}
	if !traceFatalClaimed.CompareAndSwap(false, true) {
		if traceHangOnLoser {
			select {}
		}
		return
	}
	// Write the fixed header and raw stack BEFORE formatting val so that a
	// panicking, re-entrant, or blocking Error()/String() method cannot prevent
	// the stack trace from reaching stderr or deadlock termination.
	traceWriteStderr("ambi: fatal panic in runlooptrace callback\n" + string(debug.Stack()))
	traceWriteStderr(formatTraceFatalValueBounded(val))
	traceExit(2)
}

func formatTraceFatalValueBounded(val any) string {
	ch := make(chan string, 1)
	go func() {
		ch <- formatTraceFatalValue(val)
	}()
	timer := time.NewTimer(traceFormatTimeout)
	defer timer.Stop()
	select {
	case msg := <-ch:
		return msg
	case <-timer.C:
		return "panic value: <formatting timed out>\n"
	}
}

func formatTraceFatalValue(val any) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Sprintf("panic value: <formatting failed: %T>\n", val)
		}
	}()
	return fmt.Sprintf("panic value: %v\n", val)
}

// objcSuper is struct objc_super for objc_msgSendSuper2: lookup starts at
// the superclass of class. The overriding class is passed explicitly, as in
// internal/platform/darwin, because the receiver's dynamic class changes
// when KVO subclasses it, and lookup from there would find the override
// again.
type objcSuper struct {
	receiver objc.ID
	class    objc.Class
}

// The trace in progress, touched on the traced thread only.
var (
	active    *Recorder
	loop      uintptr
	observers [2]uintptr
)

func load() error {
	loadOnce.Do(func() { loadErr = loadLibs() })
	return loadErr
}

func loadLibs() error {
	open := func(path string) (uintptr, error) {
		return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	}
	cf, err := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	if err != nil {
		return err
	}
	qc, err := open("/System/Library/Frameworks/QuartzCore.framework/QuartzCore")
	if err != nil {
		return err
	}
	libobjc, err := open("/usr/lib/libobjc.A.dylib")
	if err != nil {
		return err
	}
	libc, err := open("/usr/lib/libSystem.B.dylib")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&caCurrentMediaTime, qc, "CACurrentMediaTime")
	purego.RegisterLibFunc(&objectSetClass, libobjc, "object_setClass")
	purego.RegisterLibFunc(&runLoopGetCurrent, cf, "CFRunLoopGetCurrent")
	purego.RegisterLibFunc(&runLoopCopyMode, cf, "CFRunLoopCopyCurrentMode")
	purego.RegisterLibFunc(&runLoopAddObserver, cf, "CFRunLoopAddObserver")
	purego.RegisterLibFunc(&observerCreate, cf, "CFRunLoopObserverCreate")
	purego.RegisterLibFunc(&observerInvalidate, cf, "CFRunLoopObserverInvalidate")
	purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
	purego.RegisterLibFunc(&cfStringGetCString, cf, "CFStringGetCString")
	purego.RegisterLibFunc(&memcpy, libc, "memcpy")
	msgSend, err := purego.Dlsym(libobjc, "objc_msgSend")
	if err != nil {
		return err
	}
	purego.RegisterFunc(&msgF64, msgSend)
	msgSendSuper2, err := purego.Dlsym(libobjc, "objc_msgSendSuper2")
	if err != nil {
		return err
	}
	purego.RegisterFunc(&msgSuperID, msgSendSuper2)
	addr, err := purego.Dlsym(cf, "kCFRunLoopCommonModes")
	if err != nil {
		return err
	}
	// Copy the CFStringRef out through memcpy so that no uintptr becomes an
	// unsafe.Pointer on the Go side.
	memcpy(unsafe.Pointer(&commonModes), addr, unsafe.Sizeof(commonModes))
	if commonModes == 0 {
		return errors.New("runlooptrace: kCFRunLoopCommonModes is nil")
	}
	firstCB = purego.NewCallback(func(_ uintptr, activity uint64, _ uintptr) {
		defer func() {
			if r := recover(); r != nil {
				guardCatch(r)
			}
		}()
		r := active
		if r == nil {
			return
		}
		t := caCurrentMediaTime()
		var k Kind
		switch activity {
		case activityEntry:
			k = Entry
		case activityBeforeTimers:
			k = Timers
		case activityBeforeSources:
			k = Sources
		case activityBeforeWaiting:
			k = Wait0
		case activityAfterWaiting:
			k = Wake
		case activityExit:
			k = Exit
		default:
			return
		}
		r.Add(t, k, 0, currentMode(r))
	})
	lastCB = purego.NewCallback(func(_ uintptr, _ uint64, _ uintptr) {
		defer func() {
			if r := recover(); r != nil {
				guardCatch(r)
			}
		}()
		if r := active; r != nil {
			r.Add(caCurrentMediaTime(), Wait1, 0, currentMode(r))
		}
	})
	return nil
}

// currentMode numbers the traced run loop's current mode, keyed by the
// mode name's CFString, which the run loop keeps for the mode's lifetime.
func currentMode(r *Recorder) uint32 {
	m := runLoopCopyMode(loop)
	if m == 0 {
		return 0
	}
	n := r.Mode(m, func() string {
		if !cfStringGetCString(m, &modeNameBuf[0], int64(len(modeNameBuf)), kCFStringEncodingUTF8) {
			return "?"
		}
		for i, c := range modeNameBuf {
			if c == 0 {
				return string(modeNameBuf[:i])
			}
		}
		return string(modeNameBuf[:])
	})
	cfRelease(m)
	return n
}

// Start traces the calling thread's run loop, the main thread's, into a new
// file at path: it adds observers to the run loop's common modes. Call Add,
// Event, InterceptSendEvent and Stop on the same thread.
func Start(path string) error {
	if err := load(); err != nil {
		return fmt.Errorf("runlooptrace: %w", err)
	}
	if active != nil {
		return errors.New("runlooptrace: already started")
	}
	r, err := Create(path)
	if err != nil {
		return err
	}
	current := runLoopGetCurrent()
	// The first observer runs before every other one, the second after
	// every other BeforeWaiting observer, including Core Animation's
	// transaction commit (order 2000000) and the autorelease pool's
	// (order 2147483647).
	var created [2]uintptr
	created[0] = observerCreate(0, activityEntry|activityBeforeTimers|activityBeforeSources|
		activityBeforeWaiting|activityAfterWaiting|activityExit, true, math.MinInt64, firstCB, 0)
	created[1] = observerCreate(0, activityBeforeWaiting, true, math.MaxInt64, lastCB, 0)
	if created[0] == 0 || created[1] == 0 {
		for _, o := range created {
			if o != 0 {
				cfRelease(o)
			}
		}
		return errors.Join(errors.New("runlooptrace: CFRunLoopObserverCreate failed"), r.Close())
	}
	for _, o := range created {
		runLoopAddObserver(current, o, commonModes)
	}
	loop, observers, active = current, created, r
	r.Add(caCurrentMediaTime(), Clock, float64(time.Now().UnixNano())/1e9, 0)
	return nil
}

// Stop removes the observers and closes the trace.
func Stop() error {
	r := active
	if r == nil {
		return nil
	}
	active = nil
	for i, o := range observers {
		observerInvalidate(o)
		cfRelease(o)
		observers[i] = 0
	}
	loop = 0
	return r.Close()
}

// Active reports whether a trace is in progress.
func Active() bool { return active != nil }

// Add records k now; it does nothing without a trace in progress.
func Add(k Kind, arg float64, aux uint32) {
	if r := active; r != nil {
		r.Add(caCurrentMediaTime(), k, arg, aux)
	}
}

// Event records k, Send or Scroll, for an NSEvent now, with the event's
// timestamp, and its type or its phases.
func Event(k Kind, event objc.ID) {
	r := active
	if r == nil {
		return
	}
	t := caCurrentMediaTime()
	var aux uint32
	if k == Scroll {
		aux = uint32(event.Send(selPhase)&0xff) | uint32(event.Send(selMomentumPhase)&0xff)<<8
	} else {
		aux = uint32(event.Send(selType))
	}
	r.Add(t, k, msgF64(event, selTimestamp), aux)
}

// InterceptSendEvent makes obj, normally the NSApplication, record a Send
// record whenever its sendEvent: begins. It moves obj to a subclass of its
// class that overrides sendEvent: and calls the class's own; the override
// stays after Stop and records nothing then.
func InterceptSendEvent(obj objc.ID) error {
	if err := load(); err != nil {
		return fmt.Errorf("runlooptrace: %w", err)
	}
	orig := obj.Class()
	for _, sub := range sendEventSubclasses {
		if sub == orig {
			return nil // already intercepted
		}
	}
	sub, ok := sendEventSubclasses[orig]
	if !ok {
		var defined objc.Class // sub, once registered
		var err error
		sub, err = objc.RegisterClass(fmt.Sprintf("RunLoopTraceSendEvent%d", len(sendEventSubclasses)+1), orig, nil, nil,
			[]objc.MethodDef{{Cmd: selSendEvent, Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
				func() {
					defer func() {
						if r := recover(); r != nil {
							guardCatch(r)
						}
					}()
					Event(Send, event)
				}()
				// Always forward sendEvent: to AppKit's original implementation.
				msgSuperID(&objcSuper{receiver: self, class: defined}, cmd, event)
			}}})
		if err != nil {
			return fmt.Errorf("runlooptrace: %w", err)
		}
		defined = sub
		sendEventSubclasses[orig] = sub
	}
	objectSetClass(obj, sub)
	return nil
}
