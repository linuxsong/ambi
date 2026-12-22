//go:build !wasm && !android && !ios

package accesskit

import "github.com/linuxsong/ambi/internal/platform"

func minimalUpdateOnAbort(l *Library) uintptr {
	if l == nil || l.common.updateNew == nil {
		return 0
	}
	return l.common.minimalUpdate()
}

func guardedFactory(l *Library, token uintptr, fn func(uintptr) uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return minimalUpdateOnAbort(l)
	}
	defer func() {
		if r := recover(); r != nil {
			ret = minimalUpdateOnAbort(l)
			platform.CatchActiveFFIPanic(r)
		}
	}()
	return fn(token)
}

func guardedUintptrCallback(token uintptr, fn func(uintptr) uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	return fn(token)
}

func guardedVoidCallback(token uintptr, fn func(uintptr)) {
	if platform.ActiveFFITripped() {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	fn(token)
}

func guardedVoidAction(request *nativeActionRequest, token uintptr, fn func(*nativeActionRequest, uintptr)) {
	if platform.ActiveFFITripped() {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	fn(request, token)
}

func guardedUintptrAction(request *nativeActionRequest, token uintptr, fn func(*nativeActionRequest, uintptr) uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	return fn(request, token)
}
