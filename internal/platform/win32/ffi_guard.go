package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	ffiHRNoInterface uintptr = 0x80004002 // E_NOINTERFACE
	hrFail           uintptr = 0x80004005 // E_FAIL
)

func clearCOMOutPtr(out uintptr) {
	if out != 0 {
		*(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&out))) = 0
	}
}

func guardedQueryInterface(out uintptr, fn func() uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		clearCOMOutPtr(out)
		return ffiHRNoInterface
	}
	defer func() {
		if r := recover(); r != nil {
			clearCOMOutPtr(out)
			platform.CatchActiveFFIPanic(r)
			ret = ffiHRNoInterface
		}
	}()
	return fn()
}

func guardedHRESULT(fn func() uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return hrFail
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
			ret = hrFail
		}
	}()
	return fn()
}

func guardedUintptr(fallback uintptr, fn func() uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return fallback
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
			ret = fallback
		}
	}()
	return fn()
}
