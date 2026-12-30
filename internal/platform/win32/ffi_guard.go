package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func clearCOMOutPtr(out uintptr) {
	if out != 0 {
		*(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&out))) = 0
	}
}

func guardedQueryInterface(out uintptr, fn func() uintptr) uintptr {
	clearCOMOutPtr(out)
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	return fn()
}

func guardedHRESULT(fn func() uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	return fn()
}

func guardedUintptr(fn func() uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	return fn()
}
