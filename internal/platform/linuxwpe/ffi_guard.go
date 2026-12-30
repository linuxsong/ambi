package linuxwpe

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func guardedWPE(fn func() uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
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
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	fn()
}
