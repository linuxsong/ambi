//go:build darwin && !ios && arm64

package runlooptrace

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type testPoint struct{ X, Y float64 }

var (
	testTargetOnce sync.Once
	testTarget     objc.Class
	testTargetErr  error
	testFired      int
	testSent       int
	selTestFire    = objc.RegisterName("fire:")
)

// testTargetClass registers, once per process, a class whose fire: and
// sendEvent: count their calls.
func testTargetClass() (objc.Class, error) {
	testTargetOnce.Do(func() {
		testTarget, testTargetErr = objc.RegisterClass("RunLoopTraceTestTarget", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: selTestFire, Fn: func(objc.ID, objc.SEL, objc.ID) { testFired++ }},
			{Cmd: selSendEvent, Fn: func(objc.ID, objc.SEL, objc.ID) { testSent++ }},
		})
	})
	return testTarget, testTargetErr
}

func TestStartRollsBackPartialObservers(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := load(); err != nil {
		t.Fatal(err)
	}
	create, release := observerCreate, cfRelease
	defer func() { observerCreate, cfRelease = create, release }()
	path := filepath.Join(t.TempDir(), "runloop.trace")
	for _, fail := range []int{1, 2} {
		calls := 0
		var released []uintptr
		observerCreate = func(uintptr, uint64, bool, int64, uintptr, uintptr) uintptr {
			calls++
			if calls == fail {
				return 0
			}
			return uintptr(calls)
		}
		cfRelease = func(o uintptr) { released = append(released, o) }
		if err := Start(path); err == nil || !strings.Contains(err.Error(), "CFRunLoopObserverCreate") {
			t.Fatalf("failure %d: Start returned %v", fail, err)
		}
		if Active() || loop != 0 || observers != [2]uintptr{} {
			t.Fatalf("failure %d published trace state", fail)
		}
		if err := Stop(); err != nil || !slices.Equal(released, []uintptr{uintptr(3 - fail)}) {
			t.Fatalf("failure %d: Stop = %v, released %v", fail, err, released)
		}
	}
	observerCreate, cfRelease = create, release
	if err := Start(path); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err := Stop(); err != nil {
		t.Fatal(err)
	}
}

// TestStartObservesRunLoop runs one pass of a real run loop on this thread,
// woken by a delayed perform, and checks the observer records and the
// sendEvent: interception against a real NSEvent.
func TestStartObservesRunLoop(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		t.Fatal(err)
	}
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))

	cls, err := testTargetClass()
	if err != nil {
		t.Fatal(err)
	}
	testFired, testSent = 0, 0
	target := objc.ID(cls).Send(objc.RegisterName("new"))
	defer target.Send(objc.RegisterName("release"))

	path := filepath.Join(t.TempDir(), "runloop.trace")
	if err := Start(path); err != nil {
		t.Fatal(err)
	}
	if err := Start(path); err == nil {
		t.Error("second Start succeeded")
	}
	if !Active() {
		t.Fatal("not active after Start")
	}

	target.Send(objc.RegisterName("performSelector:withObject:afterDelay:"), selTestFire, objc.ID(0), 0.02)
	mode := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), "kCFRunLoopDefaultMode")
	until := objc.ID(objc.GetClass("NSDate")).Send(objc.RegisterName("dateWithTimeIntervalSinceNow:"), 0.2)
	start := time.Now()
	objc.ID(objc.GetClass("NSRunLoop")).Send(objc.RegisterName("currentRunLoop")).
		Send(objc.RegisterName("runMode:beforeDate:"), mode, until)
	if testFired != 1 {
		t.Fatalf("delayed perform fired %d times after %v", testFired, time.Since(start))
	}

	orig := target.Class()
	if err := InterceptSendEvent(target); err != nil {
		t.Fatal(err)
	}
	if target.Class() == orig {
		t.Fatal("InterceptSendEvent left the class alone")
	}
	if err := InterceptSendEvent(target); err != nil {
		t.Fatal(err)
	}
	event := objc.ID(objc.GetClass("NSEvent")).Send(
		objc.RegisterName("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
		uint64(15), testPoint{}, uint64(0), 123.5, int64(0), objc.ID(0), int16(0), int64(0), int64(0))
	target.Send(selSendEvent, event)
	if testSent != 1 {
		t.Fatalf("original sendEvent: ran %d times, want once", testSent)
	}
	// KVO moves target to its own subclass of the interception class, as
	// observing NSApp.effectiveAppearance does to ambi's NSApp; the override
	// must still reach the original sendEvent: once.
	observer := objc.ID(objc.GetClass("NSObject")).Send(objc.RegisterName("new"))
	defer observer.Send(objc.RegisterName("release"))
	key := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), "hash")
	intercepted := target.Class()
	target.Send(objc.RegisterName("addObserver:forKeyPath:options:context:"), observer, key, uint64(0), uintptr(0))
	if target.Class() == intercepted {
		t.Fatal("KVO left the class alone")
	}
	target.Send(selSendEvent, event)
	target.Send(objc.RegisterName("removeObserver:forKeyPath:"), observer, key)
	if testSent != 2 {
		t.Fatalf("original sendEvent: ran %d times in all under KVO, want twice", testSent)
	}
	Add(Mark, 1, 2)
	if err := Stop(); err != nil {
		t.Fatal(err)
	}
	if Active() {
		t.Error("active after Stop")
	}
	target.Send(selSendEvent, event) // records nothing now
	if testSent != 3 {
		t.Fatalf("original sendEvent: ran %d times after Stop, want three times", testSent)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := Read(f)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Dropped != 0 {
		t.Errorf("%d dropped", tr.Dropped)
	}
	if _, ok := tr.HostTime(time.Now()); !ok {
		t.Error("no clock record")
	}
	// The pass enters, sleeps until the perform's timer, runs it and exits.
	want := []Kind{Entry, Timers, Sources, Wait0, Wait1, Wake, Exit, Send, Mark}
	i := 0
	var last float64
	for _, r := range tr.Records {
		if r.T < last {
			t.Errorf("time goes back at %+v", r)
		}
		last = r.T
		if i < len(want) && r.Kind == want[i] {
			if r.Kind <= Exit && tr.ModeName(r.Aux) != "kCFRunLoopDefaultMode" {
				t.Errorf("%v in mode %q", r.Kind, tr.ModeName(r.Aux))
			}
			i++
		}
	}
	if i < len(want) {
		t.Fatalf("records lack %v after the first %d of %v:\n%+v", want[i], i, want, tr.Records)
	}
	if len(tr.Modes) != 1 {
		t.Errorf("modes %q, want the default mode once", tr.Modes)
	}
	for _, r := range tr.Records {
		switch r.Kind {
		case Send:
			if r.Arg != 123.5 || r.Aux != 15 {
				t.Errorf("send record %+v, want timestamp 123.5 and type 15", r)
			}
		case Mark:
			if r.Arg != 1 || r.Aux != 2 {
				t.Errorf("mark record %+v", r)
			}
		}
	}
	if s := tr.Records; s[len(s)-1].Kind != Mark {
		t.Errorf("records after Stop: last is %+v", s[len(s)-1])
	}
}

func TestSetPanicGuardCapturesAndSuppresses(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := load(); err != nil {
		t.Fatal(err)
	}
	origClock := caCurrentMediaTime
	origActive := active
	defer func() {
		caCurrentMediaTime = origClock
		active = origActive
		SetPanicGuard(nil, nil)
	}()

	var tripped bool
	var caught []any
	var clockCalls int
	SetPanicGuard(
		func() bool { return tripped },
		func(v any) {
			if !tripped {
				tripped = true
				caught = append(caught, v)
			}
		},
	)
	caCurrentMediaTime = func() float64 {
		clockCalls++
		panic("trace-boom")
	}
	active = &Recorder{}

	// firstCB catches panic and sets tripped.
	purego.SyscallN(firstCB, 0, activityEntry, 0)
	if !tripped || len(caught) != 1 || caught[0] != "trace-boom" || clockCalls != 1 {
		t.Fatalf("after firstCB: tripped=%v caught=%v clockCalls=%d", tripped, caught, clockCalls)
	}

	// Subsequent observer callbacks must short-circuit when tripped.
	purego.SyscallN(firstCB, 0, activityEntry, 0)
	purego.SyscallN(lastCB, 0, 0, 0)
	if clockCalls != 1 {
		t.Fatalf("observer ran after tripped: clockCalls=%d", clockCalls)
	}

	// sendEvent: skips Event(Send, event) when tripped but still forwards to super.
	cls, err := testTargetClass()
	if err != nil {
		t.Fatal(err)
	}
	obj := objc.ID(cls).Send(objc.RegisterName("new"))
	defer obj.Send(objc.RegisterName("release"))
	if err := InterceptSendEvent(obj); err != nil {
		t.Fatal(err)
	}
	testSent = 0
	obj.Send(selSendEvent, objc.ID(0))
	if testSent != 1 || clockCalls != 1 {
		t.Fatalf("tripped sendEvent: testSent=%d clockCalls=%d, want 1/1", testSent, clockCalls)
	}

	// Reset tripped and confirm sendEvent: captures Event panic while still forwarding to super.
	tripped = false
	caught = nil
	clockCalls = 0
	testSent = 0
	obj.Send(selSendEvent, objc.ID(0))
	if !tripped || len(caught) != 1 || caught[0] != "trace-boom" || testSent != 1 {
		t.Fatalf("panicking sendEvent: tripped=%v caught=%v testSent=%d", tripped, caught, testSent)
	}
}

func TestUnscopedGuardCatchPrintsAndExits(t *testing.T) {
	origWrite, origExit := traceWriteStderr, traceExit
	defer func() {
		traceWriteStderr, traceExit = origWrite, origExit
		SetPanicGuard(nil, nil)
	}()

	var gotMsg string
	var gotCode int
	traceWriteStderr = func(msg string) { gotMsg = msg }
	traceExit = func(code int) { gotCode = code }
	SetPanicGuard(nil, nil)

	guardCatch("standalone-boom")
	if gotCode != 2 {
		t.Fatalf("exit code = %d, want 2", gotCode)
	}
	if !strings.Contains(gotMsg, "standalone-boom") || !strings.Contains(gotMsg, "TestUnscopedGuardCatchPrintsAndExits") {
		t.Fatalf("stderr missing panic value or stack:\n%s", gotMsg)
	}
}
