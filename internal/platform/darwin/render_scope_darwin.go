//go:build darwin && !ios && arm64

package darwin

import (
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

var (
	poolOnce     sync.Once
	objcPoolPush func() uintptr
	objcPoolPop  func(uintptr)
)

func loadAutoreleasePool() {
	poolOnce.Do(func() {
		lib, err := purego.Dlopen(pathObjC, purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		if _, err := purego.Dlsym(lib, "objc_autoreleasePoolPush"); err == nil {
			purego.RegisterLibFunc(&objcPoolPush, lib, "objc_autoreleasePoolPush")
		}
		if _, err := purego.Dlsym(lib, "objc_autoreleasePoolPop"); err == nil {
			purego.RegisterLibFunc(&objcPoolPop, lib, "objc_autoreleasePoolPop")
		}
	})
}

// WithAutoreleasePool runs fn inside a thread-local Objective-C autorelease
// pool without requiring AppKit initialization or main-thread state.
func WithAutoreleasePool(fn func()) {
	if fn == nil {
		return
	}
	loadAutoreleasePool()
	if objcPoolPush == nil || objcPoolPop == nil {
		fn()
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objcPoolPush()
	defer objcPoolPop(pool)
	fn()
}

// WithMetalConfigureTransaction wraps a CAMetalLayer surface configuration call
// in an explicit disabled-actions CATransaction committed and flushed before
// returning, preventing un-flushed implicit transactions on non-main threads.
func WithMetalConfigureTransaction(fn func() error) error {
	if fn == nil {
		return nil
	}
	ca := class("CATransaction")
	if ca == 0 {
		return fn()
	}
	send(ca, "begin")
	send(ca, "setDisableActions:", true)
	err := fn()
	send(ca, "commit")
	send(ca, "flush")
	return err
}

// FlushPendingTransaction flushes any leftover thread-local implicit
// CATransaction on the caller's thread (e.g. after internal surface recovery).
func FlushPendingTransaction() {
	ca := class("CATransaction")
	if ca == 0 {
		return
	}
	if uintptr(send(ca, "currentState")) != 0 {
		send(ca, "flush")
	}
}
