//go:build ambi_metrics && darwin && !ios

package ui

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	darwinTIDOnce sync.Once
	darwinTIDSym  uintptr
)

func currentOSThreadID() uint64 {
	darwinTIDOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		sym, err := purego.Dlsym(lib, "pthread_threadid_np")
		if err != nil {
			return
		}
		darwinTIDSym = sym
	})
	if darwinTIDSym == 0 {
		return 0
	}
	var tid uint64
	rc, _, _ := purego.SyscallN(darwinTIDSym, 0, uintptr(unsafe.Pointer(&tid)))
	runtime.KeepAlive(&tid)
	if int32(rc) != 0 {
		return 0
	}
	return tid
}
