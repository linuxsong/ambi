//go:build !wasm && !android && !ios

package accesskit

import "github.com/linuxsong/ambi/internal/platform"

func guardedUintptrCallback(token uintptr, fn func(uintptr) uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	return fn(token)
}

func guardedVoidCallback(token uintptr, fn func(uintptr)) {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	fn(token)
}

func guardedVoidAction(request *nativeActionRequest, token uintptr, fn func(*nativeActionRequest, uintptr)) {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	fn(request, token)
}

func guardedUintptrAction(request *nativeActionRequest, token uintptr, fn func(*nativeActionRequest, uintptr) uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	return fn(request, token)
}
