//go:build ambi_metrics && darwin && !ios && arm64

package darwin

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	threadIDOnce   sync.Once
	threadIDSym    uintptr
	threadIDDlopen = purego.Dlopen
	threadIDDlsym  = purego.Dlsym
	threadIDQuery  = callPthreadThreadID
)

func callPthreadThreadID(sym uintptr, tid *uint64) int32 {
	rc, _, _ := purego.SyscallN(sym, 0, uintptr(unsafe.Pointer(tid)))
	runtime.KeepAlive(tid)
	return int32(rc)
}

// CurrentOSThreadID returns the macOS Mach/pthread numeric thread ID for the
// calling OS thread via pthread_threadid_np, or 0 if unavailable.
func CurrentOSThreadID() uint64 {
	threadIDOnce.Do(func() {
		lib, err := threadIDDlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		sym, err := threadIDDlsym(lib, "pthread_threadid_np")
		if err != nil {
			return
		}
		threadIDSym = sym
	})
	if threadIDSym == 0 {
		return 0
	}
	var tid uint64
	if threadIDQuery(threadIDSym, &tid) != 0 {
		return 0
	}
	return tid
}
