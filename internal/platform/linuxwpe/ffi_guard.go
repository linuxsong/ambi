package linuxwpe

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func guardedWPE(fn func() uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	return fn()
}

func clearPreeditOutputs(outTextPtr, outUnderlinesPtr, outCursorPtr uintptr) {
	if outTextPtr != 0 {
		*(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&outTextPtr))) = 0
	}
	if outUnderlinesPtr != 0 {
		*(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&outUnderlinesPtr))) = 0
	}
	if outCursorPtr != 0 {
		*(*uint32)(*(*unsafe.Pointer)(unsafe.Pointer(&outCursorPtr))) = 0
	}
}

func guardedGetPreedit(outTextPtr, outUnderlinesPtr, outCursorPtr uintptr, fn func()) {
	clearPreeditOutputs(outTextPtr, outUnderlinesPtr, outCursorPtr)
	if platform.ActiveFFITripped() {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			clearPreeditOutputs(outTextPtr, outUnderlinesPtr, outCursorPtr)
			platform.CatchActiveFFIPanic(r)
		}
	}()
	fn()
}
